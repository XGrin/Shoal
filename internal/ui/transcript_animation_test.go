package ui

import (
	"fmt"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

// remountFromTop mounts the transcript in a virtual list, scrolls the top rows out
// of the window and returns, so they are rebuilt the way fast scrolling rebuilds them.
func remountFromTop(t *testing.T, app *App) *myui.Tester {
	t.Helper()
	rows := app.rows.Peek()
	var list *myui.ListElement[*transcriptRow, string]
	tt := newUITester(t, func() {
		list = myui.List(rows, func(r *transcriptRow) string { return r.id }, func(r *transcriptRow, _ myui.ListRow) {
			app.renderTranscriptRow(r, nil, layoutDesktop)
		}).Overscan(2).Style(s.Width(600), s.Height(400))
	}, 600, 400)
	t.Cleanup(tt.Close)
	tt.Advance(700 * time.Millisecond)
	settleFrames(tt)
	list.ScrollToEnd()
	tt.Advance(700 * time.Millisecond)
	settleFrames(tt)
	list.ScrollTo(0, s.Start)
	settleFrames(tt)
	return tt
}

func TestTerminalHistoryDoesNotRevealOnVirtualRemount(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	sess := app.activeSess.Peek()
	sess.State = client.SessionIdle
	app.setActiveSession(sess)
	earlier := make([]client.Item, 80)
	for i := range earlier {
		earlier[i] = client.Item{
			ID:        fmt.Sprint(i),
			Kind:      client.ItemAssistantMessage,
			Markdown:  fmt.Sprintf("历史回复 %d 已完整输出。", i),
			Streaming: true,
		}
	}
	app.prependEarlierItems(earlier, false)
	if tt := remountFromTop(t, app); !tt.HasText("历史回复 0 已完整输出。") {
		t.Fatal("terminal history restarted its Markdown reveal after virtual remount")
	}
	for _, row := range app.rows.Peek() {
		if !row.done.Peek() {
			t.Fatalf("terminal history row %s remained streaming", row.id)
		}
	}
}

// A reply stopped by the user keeps its streaming status on the Engine. Once a later
// turn is running, the session is no longer terminal, so the row must settle by turn.
func TestStoppedReplyFromEarlierTurnDoesNotReveal(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	sess := app.activeSess.Peek()
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "t-live"
	const stopped = "这一轮回复被用户中止，内容停在中途。"
	items := []client.Item{{ID: "stopped", TurnID: "t-stopped", Kind: client.ItemAssistantMessage, Markdown: stopped, Streaming: true}}
	for i := range 78 {
		items = append(items, client.Item{ID: fmt.Sprint(i), TurnID: "t-done", Kind: client.ItemAssistantMessage, Markdown: fmt.Sprintf("历史回复 %d。", i)})
	}
	items = append(items, client.Item{ID: "live", TurnID: "t-live", Kind: client.ItemAssistantMessage, Markdown: "仍在输出。", Streaming: true})
	app.mountSession(app.activeKey.Peek(), sess, items, nil, false)

	if tt := remountFromTop(t, app); !tt.HasText(stopped) {
		t.Fatal("stopped reply from an earlier turn restarted its Markdown reveal after virtual remount")
	}
	if !app.rowByID["stopped"].done.Peek() {
		t.Fatal("stopped reply from an earlier turn remained streaming")
	}
	if app.rowByID["live"].done.Peek() {
		t.Fatal("reply of the running turn was marked complete")
	}
}

func TestAssistantMarkdownRevealOnlyWhileStreaming(t *testing.T) {
	const text = "一份已经完整显示在历史会话中的助手回复。"
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	historical := newTranscriptRow(client.Item{ID: "history", Kind: client.ItemAssistantMessage, Markdown: text})
	tt := newUITester(t, func() { app.renderTranscriptRow(historical, nil, layoutDesktop) }, 700, 400)
	defer tt.Close()
	if !tt.HasText(text) || tt.Animating() {
		t.Fatal("completed historical assistant reply did not render at rest immediately")
	}

	streaming := newTranscriptRow(client.Item{ID: "stream", Kind: client.ItemAssistantMessage, Markdown: text, Streaming: true})
	live := newUITester(t, func() { app.renderTranscriptRow(streaming, nil, layoutDesktop) }, 700, 400)
	defer live.Close()
	if live.HasText(text) {
		t.Fatal("streaming assistant reply skipped its reveal animation")
	}
	live.Advance(700 * time.Millisecond)
	settleFrames(live)
	if !live.HasText(text) {
		t.Fatal("streaming assistant reply did not finish revealing")
	}
}
