package ui

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

type transcriptHistoryClient struct {
	client.Client
	earlier []client.Item
}

func (c transcriptHistoryClient) LoadEarlierItems(context.Context, client.SessionKey) ([]client.Item, bool, error) {
	return c.earlier, false, nil
}

func TestTranscriptPaginationKeepsExpandedActivity(t *testing.T) {
	for _, test := range []struct{ name, turnID string }{{"identified turn", "turn"}, {"legacy items", ""}} {
		t.Run(test.name, func(t *testing.T) {
			tail := client.Item{ID: "tail", TurnID: test.turnID, Kind: client.ItemThinking, Markdown: "Last thought"}
			first := client.Item{ID: "first", TurnID: test.turnID, Kind: client.ItemThinking, Markdown: "First thought"}
			app := NewApp(transcriptHistoryClient{
				Client:  client.NewMockClient(client.MockOptions{}),
				earlier: []client.Item{first},
			}, Options{Lang: LangEN})
			key := app.activeKey.Peek()
			app.setTranscriptRows(nil)
			app.applyEvent(client.Event{Kind: client.EventItemAdded, HostID: key.HostID, SessionID: key.SessionID, Item: &tail})
			tailRow := app.rowByID[tail.ID]
			if tailRow.group == nil {
				t.Fatal("activity header missing")
			}
			header := tailRow.group.header
			tailRow.group.choice.Set(activityExpanded)
			app.loadEarlierItems()
			rows := app.displayRows()
			if tailRow.group.header != header || !slices.Contains(rows, header) || !slices.Contains(rows, app.rowByID[first.ID]) {
				t.Fatal("loading earlier items replaced the expanded activity header")
			}
		})
	}
}

func TestTranscriptApprovalDoesNotCollapseCurrentActivity(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN})
	key := app.activeKey.Peek()
	apply := func(event client.Event) {
		event.HostID, event.SessionID = key.HostID, key.SessionID
		app.applyEvent(event)
	}
	sess := app.activeSess.Peek()
	sess.ActiveTurnID = "live-turn"
	sess.State = client.SessionRunning
	apply(client.Event{Kind: client.EventSessionUpdated, Session: &sess})
	item := client.Item{ID: "live-thought", TurnID: "live-turn", Kind: client.ItemThinking, Markdown: "Approval context", Streaming: true}
	apply(client.Event{Kind: client.EventItemAdded, Item: &item})
	liveThought := app.rowByID[item.ID]
	start := app.turnObservedAt.Peek().Add(-time.Second)
	app.turnObservedAt.Set(start)
	sess.State = client.SessionWaitingApproval
	apply(client.Event{Kind: client.EventSessionUpdated, Session: &sess})
	rows := app.displayRows()
	if !slices.Contains(rows, liveThought) || liveThought.done.Peek() || slices.Contains(rows, app.pendingThinkRow) {
		t.Fatal("awaiting approval must keep the active thought visible and pause the progress indicator")
	}
	sess.State = client.SessionRunning
	apply(client.Event{Kind: client.EventSessionUpdated, Session: &sess})
	if app.turnObservedAt.Peek() != start {
		t.Fatal("resuming after an approval reset the turn clock")
	}
	sess.ActiveTurnID = "next-turn"
	apply(client.Event{Kind: client.EventSessionUpdated, Session: &sess})
	if rows := app.displayRows(); slices.Contains(rows, liveThought) || rows[len(rows)-1] != app.pendingThinkRow || !app.turnObservedAt.Peek().After(start) {
		t.Fatal("accepting a new turn before its user message must start a fresh clock and leave older activities folded")
	}
}

func TestTranscriptDisclosureKeepsScrollPosition(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Theme: ThemeLight, Lang: LangEN})
	app.setActiveSession(client.Session{State: client.SessionIdle})
	rows := make([]*transcriptRow, 0, 40)
	for i := range 24 {
		rows = append(rows, newTranscriptRow(client.Item{
			ID: fmt.Sprintf("history-%d", i), Kind: client.ItemAssistantMessage, Markdown: "An earlier reply.",
		}))
	}
	for i := range 12 {
		rows = append(rows, newTranscriptRow(client.Item{
			ID: fmt.Sprintf("thought-%d", i), TurnID: "last", Kind: client.ItemThinking,
			Markdown: "A thought recorded while preparing the latest response.",
		}))
	}
	missing := newTranscriptRow(client.Item{ID: "missing-tool", TurnID: "last", Kind: client.ItemToolCall})
	rows = append(rows, missing, newTranscriptRow(client.Item{
		ID: "answer", TurnID: "last", Kind: client.ItemAssistantMessage, Markdown: "Latest reply.",
	}))
	app.setTranscriptRows(rows)
	tt := newUITester(t, app.View, 1040, 620)
	defer tt.Close()
	tt.Frame()
	app.listEl.ScrollToEnd()
	tt.Frame()

	const label = "Thought 12 times"
	before, ok := tt.Find(label)
	if !ok || !app.listEl.AtEnd() {
		t.Fatal("the latest activity header should be visible at the end")
	}
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	tt.Advance(250 * time.Millisecond)
	after, ok := tt.Find(label)
	if !ok || after.Y < before.Y-1 || after.Y > before.Y+1 || app.listEl.AtEnd() {
		t.Fatalf("expanding changed the header position from %v to %v", before, after)
	}
	if slices.Contains(app.displayRows(), missing) {
		t.Fatal("tool item without a payload should not mount an empty activity row")
	}
}

func TestTranscriptDisclosureUnifiedUpwardCollapseAtBottom(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Theme: ThemeLight, Lang: LangEN})
	app.activeKey.Set(client.SessionKey{HostID: "local", SessionID: "sess-fold"})
	app.setActiveSession(client.Session{HostID: "local", ID: "sess-fold", State: client.SessionIdle})
	rows := make([]*transcriptRow, 0, 32)
	for i := range 22 {
		rows = append(rows, newTranscriptRow(client.Item{
			ID: fmt.Sprintf("hist-%d", i), TurnID: fmt.Sprintf("t-%d", i),
			Kind: client.ItemAssistantMessage, Markdown: fmt.Sprintf("Earlier message %d.", i),
		}))
	}
	thought := newTranscriptRow(client.Item{
		ID: "last-thought", TurnID: "last-turn", Kind: client.ItemThinking,
		Markdown: "The user is testing once more and wants just \"OK\" as the reply.\nNo need for anything elaborate here.\nAdding another line so the disclosure height is unmistakably visible.",
	})
	toolRow := newTranscriptRow(client.Item{
		ID: "last-tool", TurnID: "last-turn", Kind: client.ItemToolCall,
		Tool: &client.ToolCall{
			Name:     "bash",
			Summary:  "echo hi",
			Command:  "echo hi",
			Output:   "line 1\nline 2\nline 3\nline 4\nline 5",
			Status:   client.ToolDone,
			Duration: "10ms",
		},
	})
	reply := newTranscriptRow(client.Item{
		ID: "last-reply", TurnID: "last-turn", Kind: client.ItemAssistantMessage, Markdown: "Final OK reply.",
	})
	rows = append(rows, thought, toolRow, reply)
	app.setTranscriptRows(rows)
	thought.group.choice.Set(activityExpanded)

	tt := newUITester(t, app.View, 1040, 620)
	defer tt.Close()
	settleFrames(tt)
	app.listEl.ScrollToEnd()
	settleFrames(tt)

	const headerLabel = "Ran 1 command · Thought 1 time"
	const replyLabel = "Final OK reply."
	headerBefore, ok := tt.Find(headerLabel)
	if !ok || !app.listEl.AtEnd() {
		t.Fatalf("expected expanded header visible at end: ok=%v atEnd=%v", ok, app.listEl.AtEnd())
	}
	replyBefore, ok := tt.Find(replyLabel)
	if !ok {
		t.Fatal("expected final reply visible at end")
	}

	// 1. Collapse at the very bottom: header must stay pinned and reply must pull UPWARD on every frame.
	if err := tt.Click(headerLabel); err != nil {
		t.Fatal(err)
	}
	prevReplyY := replyBefore.Y
	for step := range 16 {
		tt.Advance(16 * time.Millisecond)
		h, hok := tt.Find(headerLabel)
		r, rok := tt.Find(replyLabel)
		if !hok || !rok {
			t.Fatalf("frame %d: header(%v) or reply(%v) missing during collapse", step, hok, rok)
		}
		if math.Abs(float64(h.Y-headerBefore.Y)) > 1.5 {
			t.Fatalf("frame %d: collapse at bottom shifted header downward/upward from %.2f to %.2f", step, headerBefore.Y, h.Y)
		}
		if r.Y > prevReplyY+0.5 {
			t.Fatalf("frame %d: reply moved downward (%.2f -> %.2f) instead of collapsing upward", step, prevReplyY, r.Y)
		}
		if !app.listEl.AtEnd() {
			t.Fatalf("frame %d: AtEnd() flickered false during bottom collapse", step)
		}
		prevReplyY = r.Y
	}
	replyCollapsed, _ := tt.Find(replyLabel)
	if replyCollapsed.Y >= replyBefore.Y-20 {
		t.Fatalf("expected reply to pull upward on collapse: before=%.2f after=%.2f", replyBefore.Y, replyCollapsed.Y)
	}

	// 2. Re-expand immediately: header stays pinned, reply glides DOWNWARD back to its original Y, tail cushion clears.
	if err := tt.Click(headerLabel); err != nil {
		t.Fatal(err)
	}
	prevReplyY = replyCollapsed.Y
	for step := range 16 {
		tt.Advance(16 * time.Millisecond)
		h, hok := tt.Find(headerLabel)
		r, rok := tt.Find(replyLabel)
		if !hok || !rok {
			t.Fatalf("frame %d: header(%v) or reply(%v) missing during re-expand", step, hok, rok)
		}
		if math.Abs(float64(h.Y-headerBefore.Y)) > 1.5 {
			t.Fatalf("frame %d: re-expand shifted header from %.2f to %.2f", step, headerBefore.Y, h.Y)
		}
		if r.Y < prevReplyY-0.5 {
			t.Fatalf("frame %d: reply moved upward (%.2f -> %.2f) instead of expanding downward", step, prevReplyY, r.Y)
		}
		prevReplyY = r.Y
	}
	settleFrames(tt)
	replyReexpanded, _ := tt.Find(replyLabel)
	if math.Abs(float64(replyReexpanded.Y-replyBefore.Y)) > 2 {
		t.Fatalf("expected reply to return to %.2f after re-expand, got %.2f", replyBefore.Y, replyReexpanded.Y)
	}
	if app.foldTailActive.Peek() {
		t.Fatal("expected fold tail cushion to clear after re-expanding to original height")
	}

	// 3. Rapid double-click mid-collapse reverses cleanly without shifting header.
	if err := tt.Click(headerLabel); err != nil {
		t.Fatal(err)
	}
	tt.Advance(80 * time.Millisecond)
	if err := tt.Click(headerLabel); err != nil {
		t.Fatal(err)
	}
	tt.Advance(260 * time.Millisecond)
	settleFrames(tt)
	headerAfterDouble, _ := tt.Find(headerLabel)
	replyAfterDouble, _ := tt.Find(replyLabel)
	if math.Abs(float64(headerAfterDouble.Y-headerBefore.Y)) > 2 || math.Abs(float64(replyAfterDouble.Y-replyBefore.Y)) > 2 {
		t.Fatalf("mid-collapse reversal drifted: header %.2f->%.2f reply %.2f->%.2f", headerBefore.Y, headerAfterDouble.Y, replyBefore.Y, replyAfterDouble.Y)
	}

	// 4. Tool detail collapse at the bottom also keeps trigger pinned and pulls reply upward.
	const toolLabel = "bash echo hi"
	if err := tt.Click(toolLabel); err != nil {
		t.Fatal(err)
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	app.listEl.ScrollToEnd()
	settleFrames(tt)
	toolBefore, ok := tt.Find(toolLabel)
	if !ok {
		t.Fatal("expected tool trigger visible")
	}
	replyToolBefore, ok := tt.Find(replyLabel)
	if !ok {
		t.Fatal("expected reply visible below expanded tool")
	}
	if err := tt.Click(toolLabel); err != nil {
		t.Fatal(err)
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	toolAfter, _ := tt.Find(toolLabel)
	replyToolAfter, _ := tt.Find(replyLabel)
	if math.Abs(float64(toolAfter.Y-toolBefore.Y)) > 2 {
		t.Fatalf("tool collapse at bottom shifted trigger from %.2f to %.2f", toolBefore.Y, toolAfter.Y)
	}
	if replyToolAfter.Y >= replyToolBefore.Y-20 {
		t.Fatalf("expected reply to pull upward on tool collapse: before=%.2f after=%.2f", replyToolBefore.Y, replyToolAfter.Y)
	}

	// 5. Scrolling up silently absorbs any leftover tail cushion so no blank gap lingers at the end.
	if err := tt.Click(headerLabel); err != nil {
		t.Fatal(err)
	}
	tt.Advance(260 * time.Millisecond)
	settleFrames(tt)
	if !app.foldTailActive.Peek() {
		t.Fatal("expected fold tail cushion active right after bottom collapse")
	}
	for range 6 {
		app.listEl.ScrollBy(-60)
		tt.Frame()
	}
	settleFrames(tt)
	if app.foldTailActive.Peek() {
		t.Fatal("expected scrolling up to silently absorb and clear the fold tail cushion")
	}

	// 6. Consecutive collapses of two different disclosures within 40ms (mid-flight) must not
	// drift the first header downward (P1 regression).
	toolB := newTranscriptRow(client.Item{
		ID: "last-tool-b", TurnID: "last-turn", Kind: client.ItemToolCall,
		Tool: &client.ToolCall{
			Name:     "bash",
			Summary:  "echo second",
			Command:  "echo second",
			Output:   "b1\nb2\nb3\nb4\nb5",
			Status:   client.ToolDone,
			Duration: "12ms",
		},
	})
	rowsWithTwo := append(slices.Clone(rows[:len(rows)-1]), toolB, reply)
	app.setTranscriptRows(rowsWithTwo)
	thought.group.choice.Set(activityExpanded)
	toolRow.expanded.Set(true)
	toolB.expanded.Set(true)
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	app.listEl.ScrollToEnd()
	settleFrames(tt)

	toolABefore, okA := tt.Find(toolLabel)
	const toolBLabel = "bash echo second"
	if !okA {
		t.Fatal("expected first tool visible before consecutive collapse")
	}
	if err := tt.Click(toolLabel); err != nil {
		t.Fatal(err)
	}
	tt.Advance(40 * time.Millisecond)
	if err := tt.Click(toolBLabel); err != nil {
		t.Fatal(err)
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	toolAAfter, okA := tt.Find(toolLabel)
	if !okA || math.Abs(float64(toolAAfter.Y-toolABefore.Y)) > 2.5 {
		t.Fatalf("consecutive dual collapse shifted first tool from %.2f to %.2f (ok=%v)", toolABefore.Y, toolAAfter.Y, okA)
	}

	// 7. New assistant replies arriving at the bottom while foldTail is active must absorb
	// the tail cushion instead of leaving an empty band below the new reply.
	if !app.foldTailActive.Peek() {
		t.Fatal("expected fold tail cushion active after dual bottom collapse")
	}
	for i := range 6 {
		app.applyEvent(client.Event{
			Kind:      client.EventItemAdded,
			HostID:    "local",
			SessionID: "sess-fold",
			Item: &client.Item{
				ID:       fmt.Sprintf("stream-after-%d", i),
				TurnID:   "next-turn",
				Kind:     client.ItemAssistantMessage,
				Markdown: fmt.Sprintf("Fresh reply paragraph %d with enough text to absorb the temporary fold cushion cleanly.", i),
			},
		})
		settleFrames(tt)
	}
	if app.foldTailActive.Peek() {
		t.Fatal("expected new content arriving at the end to absorb and clear foldTailActive")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestMobileDraftBackToHome(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, app.View, 390, 844)
	defer tt.Close()
	for _, label := range []string{"新建会话", "返回"} {
		settleFrames(tt)
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	settleFrames(tt)
	if app.router.Path() != "/hosts" || !tt.HasText("设置") {
		t.Fatalf("draft back: %s", app.router.Path())
	}
}

func TestMobileNewSessionOpensDraftComposer(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{InstantStreaming: true}), Options{Theme: ThemeLight, Lang: LangZH})
	tt := newUITester(t, app.View, 390, 760)
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("新建会话"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if app.router.Path() != "/draft" {
		t.Fatalf("mobile draft route = %q", app.router.Path())
	}
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Type("移动端新建测试")
	tt.Frame()
	if err := tt.Click("发送"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 2*time.Second, "created conversation route", func() bool {
		return strings.HasPrefix(app.router.Path(), "/session/")
	})
}

func TestDesktopSendToolApprovalAndDiffFlow(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mock, Options{Theme: ThemeLight, Lang: LangZH})

	tt := newUITester(t, app.View, 1280, 1024)
	defer tt.Close()
	tt.Frame()

	if !tt.HasText("macOS") {
		t.Fatalf("expected active host in sidebar; texts=%q", tt.Texts())
	}
	if !tt.HasText("请求编辑文件") {
		t.Fatalf("expected structured approval dock; texts=%q", tt.Texts())
	}
	if !tt.HasText("需谨慎") {
		t.Fatalf("expected explicit risk badge on approval dock; texts=%q", tt.Texts())
	}

	// Open the right-hand Diff panel via the borderless panel icon and verify Diff file shows.
	if err := tt.Click("右侧边栏"); err != nil {
		t.Fatalf("toggle diff inspector: %v", err)
	}
	tt.Frame()
	if !tt.HasText("internal/ui/theme.go") {
		t.Fatalf("expected Diff inspector file entry; texts=%q", tt.Texts())
	}

	// The tool row is available while the turn is waiting for approval.
	if err := tt.Click("Read docs/05-ui-ux.md · 84 lines"); err != nil {
		t.Fatalf("click tool disclosure: %v", err)
	}
	tt.Frame()
	if !tt.HasText("docs/05-ui-ux.md") {
		t.Fatalf("expected expanded tool detail; texts=%q", tt.Texts())
	}

	// The confirmed scope remains in the transcript.
	if err := tt.Click("确认允许一次"); err != nil {
		t.Fatalf("click approve: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "pending approval cleared after click", func() bool {
		return app.pendingApprovalPeek() == nil
	})
	settleFrames(tt)
	if !tt.HasText("已允许一次") || tt.HasText("确认允许一次") {
		t.Fatalf("approved permission entry missing from transcript; texts=%q", tt.Texts())
	}

	// Type into composer and submit.
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("focus composer: %v", err)
	}
	tt.Type("检查无框极简界面与流式渲染")
	tt.Frame()
	if err := tt.Click("发送"); err != nil {
		t.Fatalf("click send: %v", err)
	}
	tt.Frame()
	if !tt.HasText("检查无框极简界面与流式渲染") {
		t.Fatalf("sent user message missing; texts=%q", tt.Texts())
	}
	if !tt.HasText("初步方案") {
		t.Fatalf("assistant reply missing; texts=%q", tt.Texts())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", u)
	}
}

func TestMultiHostSwitchAndOfflineRecovery(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mock, Options{Theme: ThemeDark, Lang: LangZH})

	tt := newUITester(t, app.View, 1280, 800)
	defer tt.Close()
	tt.Frame()

	// Select session directly under remote host homelab-nas in the grouped sidebar.
	if err := tt.Click("WSS 证书轮换与断线补齐 · codex · 空闲"); err != nil {
		t.Fatalf("select remote session: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "remote host/workspace context", func() bool {
		return tt.HasText("homelab-nas  ›  edge-gateway")
	})
	settleFrames(tt)

	// Simulate remote host going offline and verify quiet inline reconnect control (zero top banner) + draft preservation.
	if err := mock.SetHostConnState("nas-linux", client.ConnOffline, "network unreachable"); err != nil {
		t.Fatalf("SetHostConnState: %v", err)
	}
	tt.Frame()
	if tt.HasText("显示缓存快照") {
		t.Fatalf("top alert banner must never be shown")
	}
	if !tt.HasText("已断开") || !tt.HasText("重新连接") {
		t.Fatalf("expected inline offline status + reconnect control; texts=%q", tt.Texts())
	}
	if got := app.draft.Peek(); got == "" {
		t.Fatalf("expected remote session draft to remain preserved while offline")
	}

	if err := tt.Click("重新连接"); err != nil {
		t.Fatalf("click reconnect: %v", err)
	}
	tt.Frame()
	if tt.HasText("重新连接") {
		t.Fatalf("inline offline reconnect control should clear after reconnect")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", u)
	}
}

func TestResponsiveMobileRouterAndSafeArea(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mock, Options{Theme: ThemeDark, Lang: LangZH})

	tt := newUITester(t, app.View, 390, 844)
	defer tt.Close()
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()

	if app.router.SystemStack || !tt.HasText("Shoal") || slices.Index(tt.Texts(), "搜索") != 1 || slices.Index(tt.Texts(), "新建会话") != 3 {
		t.Fatalf("expected one custom mobile header with app icon: %v", tt.Texts())
	}
	if !tt.HasText("原生界面主题与自适应布局") {
		t.Fatalf("expected mobile session list on /hosts; texts=%q", tt.Texts())
	}

	if err := tt.Click("原生界面主题与自适应布局 · claude · 待审批"); err != nil {
		t.Fatalf("tap session on mobile: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "approval dock on mobile session detail", func() bool {
		return tt.HasText("请求编辑文件")
	})

	// Simulate soft keyboard opening.
	tt.SetInsets(59, 0, 336, 0)
	tt.Frame()

	// Navigate back via circular back button.
	if err := tt.Click("返回"); err != nil {
		t.Fatalf("tap Back: %v", err)
	}
	tt.Frame()
	if !tt.HasText("WSS 证书轮换与断线补齐") {
		t.Fatalf("expected /hosts feed after Back; texts=%q", tt.Texts())
	}

	// Resize dynamically across mobile -> tablet -> desktop breakpoints.
	tt.SetInsets(0, 0, 0, 0)
	tt.Resize(780, 844)
	tt.Frame()
	tt.Resize(1280, 844)
	tt.Frame()
	if !tt.HasText("新建对话") {
		t.Fatalf("expected desktop sidebar after resizing to 1280; texts=%q", tt.Texts())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", u)
	}
}

func TestChineseIMECompositionDoesNotPrematurelySubmit(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mock, Options{Theme: ThemeLight, Lang: LangZH})

	tt := newUITester(t, app.View, 1180, 760)
	defer tt.Close()
	tt.Frame()

	// Switch to an idle session so sending is enabled once IME commits.
	if err := tt.Click("WSS 证书轮换与断线补齐 · codex · 空闲"); err != nil {
		t.Fatalf("select idle session: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "idle session mounted", func() bool {
		return app.activeKey.Peek().SessionID == "sess-remote-edge"
	})
	settleFrames(tt)

	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("focus composer: %v", err)
	}
	beforeCount := len(app.rows.Peek())

	tt.Compose("zhongwen", 8)
	tt.Frame()
	tt.Key(0, myui.KeyEnter)
	tt.Frame()
	if got := len(app.rows.Peek()); got != beforeCount {
		t.Fatalf("message submitted during active IME composition: before=%d after=%d", beforeCount, got)
	}

	tt.Compose("", 0)
	tt.Type("第一行")
	tt.Frame()
	// With default EnterToSend=true, Cmd/Ctrl+Enter inserts a newline instead of sending.
	tt.Key(myui.Cmd, myui.KeyEnter)
	tt.Frame()
	if got := len(app.rows.Peek()); got != beforeCount {
		t.Fatalf("Cmd/Ctrl+Enter should insert newline when EnterToSend=true, not submit")
	}
	tt.Type("中文输入法确认后发送")
	tt.Frame()
	// Plain Enter submits when not IME-composing.
	tt.Key(0, myui.KeyEnter)
	tt.Frame()
	if !tt.HasText("第一行\n中文输入法确认后发送") {
		t.Fatalf("committed multiline Chinese text was not sent via Enter; texts=%q", tt.Texts())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", u)
	}
}

func TestLongSession1000ItemsVirtualization(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mock, Options{Theme: ThemeLight, Lang: LangZH})

	tt := newUITester(t, app.View, 1280, 800)
	defer tt.Close()
	tt.Frame()

	if err := tt.Click("1000 条长会话虚拟化样本 · claude · 空闲"); err != nil {
		t.Fatalf("select 1000-item session: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "1000 rows loaded", func() bool {
		return len(app.rows.Peek()) == 1000
	})
	settleFrames(tt)
	if !tt.HasText("1000") {
		t.Fatalf("expected tail of 1000-item session in view; texts=%q", tt.Texts())
	}

	tt.Scroll(myui.Point{X: 600, Y: 400}, 0, -1800)
	tt.Frame()
	if !tt.HasText("回到底部") {
		t.Fatalf("expected Jump-to-latest pill after scrolling up; texts=%q", tt.Texts())
	}
	if err := tt.Click("回到底部"); err != nil {
		t.Fatalf("click Jump-to-latest: %v", err)
	}
	tt.Frame()
	if !tt.HasText("1000") {
		t.Fatalf("expected tail item back in view after jumping to latest")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", u)
	}
}

func TestSettingsThemeAndLanguageSwitch(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mock, Options{Theme: ThemeLight, Lang: LangZH})

	tt := newUITester(t, app.View, 1280, 800)
	defer tt.Close()
	tt.Frame()

	if err := tt.Click("设置"); err != nil {
		t.Fatalf("open settings: %v", err)
	}
	tt.Frame()
	if err := tt.Click("English"); err != nil {
		t.Fatalf("switch language to English: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Appearance") {
		t.Fatalf("expected English settings labels; texts=%q", tt.Texts())
	}
	if err := tt.Click("Dark"); err != nil {
		t.Fatalf("switch theme to Dark: %v", err)
	}
	tt.Frame()
	if app.themeMode.Peek() != ThemeDark {
		t.Fatalf("expected ThemeDark, got %v", app.themeMode.Peek())
	}
	if err := tt.Click("Back"); err != nil {
		t.Fatalf("return from settings: %v", err)
	}
	tt.Frame()
	if !tt.HasText("New chat") {
		t.Fatalf("expected sidebar visible after returning from settings; texts=%q", tt.Texts())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", u)
	}
}

func TestUnfocusedWindowShortcutsAndApprovalScope(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mock, Options{Theme: ThemeDark, Lang: LangZH})

	tt := newUITester(t, app.View, 1280, 800)
	defer tt.Close()
	tt.Frame()

	// Zero focus at startup: Cmd+B must still toggle sidebar via window-level Shortcut.
	tt.Key(myui.Cmd, myui.KeyB)
	tt.Frame()
	if app.sidebarOpen.Peek() {
		t.Fatalf("expected Cmd+B to close sidebar without focused element")
	}
	tt.Key(myui.Cmd, myui.KeyB)
	tt.Frame()
	if !app.sidebarOpen.Peek() {
		t.Fatalf("expected second Cmd+B to reopen sidebar")
	}

	// Open settings with Cmd+, and press deny shortcut: hidden approval must NOT be resolved.
	tt.Key(myui.Cmd, myui.KeyComma)
	tt.Frame()
	if !app.settingsOpen.Peek() {
		t.Fatalf("expected Cmd+, to open settings without focus")
	}
	tt.Key(myui.Cmd|myui.Shift, myui.Key2)
	tt.Frame()
	if app.pendingApprovalPeek() == nil {
		t.Fatalf("approval shortcut Cmd+Shift+2 should be blocked while settings overlay is open")
	}

	// Close settings: unfocused plain '2' must NOT deny, while global Cmd+Shift+2 denies the visible approval.
	tt.Key(myui.Cmd, myui.KeyComma)
	tt.Frame()
	tt.Key(0, myui.Key2)
	tt.Frame()
	if app.pendingApprovalPeek() == nil {
		t.Fatalf("unfocused plain '2' must not deny pending approval")
	}
	tt.Key(myui.Cmd|myui.Shift, myui.Key2)
	waitForUI(t, tt, 2*time.Second, "shortcut Cmd+Shift+2 denies visible pending approval", func() bool {
		return app.pendingApprovalPeek() == nil && tt.HasText("已拒绝")
	})
	settleFrames(tt)

	// Cmd+N with no focus enters ephemeral draft-compose mode without prematurely persisting an empty session.
	beforeSessions := len(mock.Sessions("local-mac", ""))
	tt.Key(myui.Cmd, myui.KeyN)
	tt.Frame()
	if got := len(mock.Sessions("local-mac", "")); got != beforeSessions {
		t.Fatalf("expected Cmd+N to enter lazy draft mode without creating empty session: before=%d after=%d", beforeSessions, got)
	}
	if app.activeKey.Peek().SessionID != "" || app.draftWorkspaceID.Peek() == "" {
		t.Fatalf("expected activeKey cleared and draftWorkspaceID set after Cmd+N")
	}
	// Typing and sending lazily creates and persists the session on first message.
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("focus draft composer: %v", err)
	}
	tt.Type("首次发送才落盘会话")
	tt.Frame()
	if err := tt.Click("发送"); err != nil {
		t.Fatalf("send first message in draft session: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "created session mounted", func() bool {
		return app.activeKey.Peek().SessionID != ""
	})
	settleFrames(tt)
	if got := len(mock.Sessions("local-mac", "")); got != beforeSessions+1 {
		t.Fatalf("expected session persisted on first send: before=%d after=%d", beforeSessions, got)
	}
	createdKey := app.activeKey.Peek()
	app.deleteSession(createdKey)
	waitForUI(t, tt, time.Second, "created session deletion", func() bool {
		return len(mock.Sessions("local-mac", "")) == beforeSessions
	})

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", u)
	}
}

func TestDesktopToMobileResizePreservesSelectedSessionAndDraft(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mock, Options{Theme: ThemeDark, Lang: LangZH})

	// Start in mobile width and enter local session A so mobile router holds /session/local-mac/sess-shoal-ui.
	tt := newUITester(t, app.View, 390, 844)
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("原生界面主题与自适应布局 · claude · 待审批"); err != nil {
		t.Fatalf("open session A on mobile: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "session A on mobile", func() bool {
		return app.activeKey.Peek().SessionID == "sess-shoal-ui" && app.router.Path() != "/hosts"
	})
	settleFrames(tt)

	// Expand to desktop, type draft in A, then switch to remote session B.
	tt.Resize(1280, 844)
	tt.Frame()
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("focus composer on A: %v", err)
	}
	tt.Type("本地草稿保留验证")
	tt.Frame()

	if err := tt.Click("WSS 证书轮换与断线补齐 · codex · 空闲"); err != nil {
		t.Fatalf("switch to remote session B on desktop: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "session B context on desktop", func() bool {
		return app.activeKey.Peek().SessionID == "sess-remote-edge" && tt.HasText("homelab-nas  ›  edge-gateway")
	})
	settleFrames(tt)

	// Shrink back to mobile: active session MUST remain B, never silently reverting to A.
	tt.Resize(390, 844)
	tt.Frame()
	if got := app.activeKey.Peek(); got.HostID != "nas-linux" || got.SessionID != "sess-remote-edge" {
		t.Fatalf("desktop->mobile resize reverted active session to %+v", got)
	}
	if !tt.HasText("edge-gateway @ homelab-nas") {
		t.Fatalf("expected session B header after shrinking to mobile; texts=%q", tt.Texts())
	}

	// Return to desktop and switch back to A: verify UI draft survived the round-trip.
	tt.Resize(1280, 844)
	tt.Frame()
	if err := tt.Click("原生界面主题与自适应布局 · claude · 待审批"); err != nil {
		t.Fatalf("switch back to session A: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "switch back to session A", func() bool {
		return app.activeKey.Peek().SessionID == "sess-shoal-ui"
	})
	settleFrames(tt)
	if got := app.draft.Peek(); got != "本地草稿保留验证" {
		t.Fatalf("expected session A draft preserved across switch, got %q", got)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", u)
	}
}

func TestToolFileName(t *testing.T) {
	for _, file := range []string{`C:\Repo\topic`, "/repo/topic"} {
		if got := toolFileName(file); got != "topic" {
			t.Errorf("toolFileName(%q) = %q", file, got)
		}
	}
}

func TestZeronPaletteModelSelectorAndSeparatedSettings(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	engPrefs := client.DefaultLocalEnginePrefs()
	app := NewApp(mock, Options{
		Theme: ThemeDark,
		Lang:  LangZH,
		GetLocalEnginePrefs: func() client.LocalEnginePrefs {
			return engPrefs
		},
		SetLocalEnginePrefs: func(next client.LocalEnginePrefs) error {
			engPrefs = next
			return nil
		},
	})

	tt := newUITester(t, app.View, 1280, 800)
	defer tt.Close()
	tt.Frame()

	// 1. Open Zeron-style tabbed & searchable Model Selector popover:
	// Claude tab shows only Claude models and hides unsupported reasoning effort slider.
	if err := tt.Click("Model"); err != nil {
		t.Fatalf("click Model trigger: %v", err)
	}
	tt.Frame()
	if tt.HasText("推理强度") || !tt.HasText("claude-opus-4.6") || tt.HasText("gpt-5.4") {
		t.Fatalf("expected Claude tab to isolate Claude models and hide reasoning effort; texts=%q", tt.Texts())
	}
	// Switch to Codex tab -> isolates Codex models, supports live search & starring into Favorites.
	if err := tt.Click("Codex"); err != nil {
		t.Fatalf("switch to Codex tab in model picker: %v", err)
	}
	tt.Frame()
	if !tt.HasText("gpt-5.4") || !tt.HasText("gpt-5.4-mini") || tt.HasText("claude-opus-4.6") {
		t.Fatalf("expected Codex tab to list only Codex models; texts=%q", tt.Texts())
	}
	if err := tt.Focus("搜索 Codex 模型…"); err != nil {
		t.Fatalf("focus Search models input: %v", err)
	}
	tt.Type("mini")
	tt.Advance(searchDebounceDelay)
	tt.Frame()
	if !tt.HasText("gpt-5.4-mini") || slices.Contains(tt.Texts(), "Favorite gpt-5.4") {
		t.Fatalf("expected model search 'mini' to filter list; texts=%q", tt.Texts())
	}
	app.modelSearchQuery.Set("")
	tt.Frame()
	if err := tt.Click("Favorite gpt-5.4"); err != nil {
		t.Fatalf("star gpt-5.4 favorite: %v", err)
	}
	tt.Frame()
	if err := tt.Click("收藏"); err != nil {
		t.Fatalf("open Favorites tab: %v", err)
	}
	tt.Frame()
	if !tt.HasText("gpt-5.4") || tt.HasText("gpt-5.4-mini") {
		t.Fatalf("expected Favorites tab to show starred gpt-5.4 only; texts=%q", tt.Texts())
	}
	if err := tt.Click("gpt-5.4"); err != nil {
		t.Fatalf("switch to Codex gpt-5.4: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Model"); err != nil {
		t.Fatalf("reopen Model trigger for Codex: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if !tt.HasText("推理强度") {
		t.Fatalf("expected Codex to show reasoning effort slider; texts=%q", tt.Texts())
	}
	if err := tt.Focus("Reasoning effort slider"); err != nil {
		t.Fatalf("focus reasoning effort slider: %v", err)
	}
	tt.Key(0, myui.KeyRight)
	tt.Frame()
	effortIndex := func() int {
		levels := app.effortLevelsFor(app.chatTargetHostPeek(), client.Provider(app.provider.Peek()), app.model.Peek())
		return effortIndexForLevels(app.reasoningEffort.Peek(), levels)
	}
	if got := effortIndex(); got != 3 {
		t.Fatalf("expected reasoningEffort=3 (Max) after KeyRight, got %d", got)
	}
	// Verify changing effort across Max -> High -> Medium -> Low never shifts the popover or slider rect.
	sliderRect, ok := tt.Find("Reasoning effort slider")
	if !ok {
		t.Fatalf("expected Reasoning effort slider rect")
	}
	for _, wantLvl := range []int{2, 1, 0} {
		tt.Key(0, myui.KeyLeft)
		tt.Frame()
		if got := effortIndex(); got != wantLvl {
			t.Fatalf("expected reasoningEffort=%d after KeyLeft, got %d", wantLvl, got)
		}
		curRect, ok := tt.Find("Reasoning effort slider")
		if !ok {
			t.Fatalf("missing slider rect at level %d", wantLvl)
		}
		if curRect.X != sliderRect.X || curRect.Y != sliderRect.Y || curRect.W != sliderRect.W {
			t.Fatalf("model selector shifted at effort=%d: before=%+v after=%+v", wantLvl, sliderRect, curRect)
		}
	}
	// Pointer-drag smoothly from Low to Max and back to Low and verify release ease settles cleanly.
	midY := sliderRect.Y + sliderRect.H/2
	tt.Drag(
		myui.Point{X: sliderRect.X + 10, Y: midY},
		myui.Point{X: sliderRect.X + sliderRect.W - 10, Y: midY},
	)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	if got := effortIndex(); got != 3 {
		t.Fatalf("expected reasoningEffort=3 (Max) after pointer drag right, got %d", got)
	}
	tt.Drag(
		myui.Point{X: sliderRect.X + sliderRect.W - 10, Y: midY},
		myui.Point{X: sliderRect.X + 10, Y: midY},
	)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	if got := effortIndex(); got != 0 {
		t.Fatalf("expected reasoningEffort=0 (Low) after pointer drag left, got %d", got)
	}
	if err := tt.Click("Claude Code"); err != nil {
		t.Fatalf("switch back to Claude Code tab: %v", err)
	}
	tt.Frame()
	if err := tt.Click("claude-opus-4.6"); err != nil {
		t.Fatalf("pick model: %v", err)
	}
	tt.Frame()
	if got := app.model.Peek(); got != "claude-opus-4.6" {
		t.Fatalf("expected model switched to claude-opus-4.6, got %q", got)
	}

	// 2. Open Cmd+K global Search/Command Palette, jump directly to Settings: Providers and verify catalog + copy command.
	tt.Key(myui.Cmd, myui.KeyK)
	tt.Frame()
	if !app.paletteOpen.Peek() || app.paletteMode.Peek() != 0 {
		t.Fatalf("expected Cmd+K to open search palette")
	}
	if !tt.HasText("操作") {
		t.Fatalf("expected command palette groups; texts=%q", tt.Texts())
	}
	if err := tt.Click("设置 11"); err != nil {
		t.Fatalf("click Settings scope tab in palette: %v", err)
	}
	tt.Frame()
	if err := tt.Click("设置: Agent"); err != nil {
		t.Fatalf("click Settings: Agent in palette: %v", err)
	}
	tt.Frame()
	if !app.settingsOpen.Peek() || app.settingsSection.Peek() != settingsSecProviders {
		t.Fatalf("expected palette to open dedicated Agent settings page (open=%v sec=%d)", app.settingsOpen.Peek(), app.settingsSection.Peek())
	}
	if !tt.HasText("Codex") || !tt.HasText("Claude Code") {
		t.Fatalf("expected supported agents on Agent page; texts=%q", tt.Texts())
	}

	// Toggle Codex disable switch -> marks Disabled & hides Codex models from Composer Model Selector.
	if err := tt.Click("Codex"); err != nil {
		t.Fatalf("toggle Codex switch off: %v", err)
	}
	tt.Frame()
	if !tt.HasText("已停用") || app.agentPrefs.Peek().IsProviderEnabled(client.ProviderCodex) {
		t.Fatalf("expected Codex disabled after switch toggle; texts=%q", tt.Texts())
	}
	// Re-enable Codex and open its centered Agent Config modal via sliders button.
	if err := tt.Click("Codex"); err != nil {
		t.Fatalf("toggle Codex switch back on: %v", err)
	}
	tt.Frame()
	if err := tt.Click("配置 Codex"); err != nil {
		t.Fatalf("open Codex config modal: %v", err)
	}
	tt.Frame()
	if !tt.HasText("可执行文件路径") || !tt.HasText("gpt-5.4") || !tt.HasText("gpt-5.4-mini") {
		t.Fatalf("expected Agent config modal with path and model switches; texts=%q", tt.Texts())
	}
	// Toggle gpt-5.4-mini off and add a custom model ID.
	if err := tt.Click("gpt-5.4-mini"); err != nil {
		t.Fatalf("toggle gpt-5.4-mini switch off: %v", err)
	}
	tt.Frame()
	if app.agentPrefs.Peek().IsModelEnabled(client.ProviderCodex, "gpt-5.4-mini") {
		t.Fatalf("expected gpt-5.4-mini disabled in AgentPrefs")
	}
	app.configNewModel.Set("gpt-5.4-codex")
	tt.Frame()
	if err := tt.Click("添加"); err != nil {
		t.Fatalf("click add custom model: %v", err)
	}
	tt.Frame()
	if !tt.HasText("gpt-5.4-codex") {
		t.Fatalf("expected custom model gpt-5.4-codex in modal; texts=%q", tt.Texts())
	}
	tt.Key(0, myui.KeyEscape)
	tt.Frame()
	if app.configProviderID.Peek() != "" {
		t.Fatalf("expected Escape to dismiss Agent config modal")
	}

	// Verify T3-style Settings-only host switcher pill updates settingsHost WITHOUT mutating activeHost/chat routing.
	chatHostBefore := app.activeHost.Peek()
	if err := tt.Click("macOS"); err != nil {
		t.Fatalf("open Settings host switcher pill: %v", err)
	}
	tt.Frame()
	if err := tt.Click("homelab-nas"); err != nil {
		t.Fatalf("switch Settings host to homelab-nas: %v", err)
	}
	tt.Frame()
	if got := app.settingsHost.Peek(); got != "nas-linux" {
		t.Fatalf("expected settingsHost switched to nas-linux via Settings switcher, got %q", got)
	}
	if got := app.activeHost.Peek(); got != chatHostBefore {
		t.Fatalf("expected Settings host switcher to leave chat activeHost=%q unchanged, got %q", chatHostBefore, got)
	}

	// Return to chat and verify Composer Model Selector reflects disabled + custom models.
	if err := tt.Click("返回对话"); err != nil {
		t.Fatalf("return to chat: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Model"); err != nil {
		t.Fatalf("open Model popover after Agent prefs update: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Codex"); err != nil {
		t.Fatalf("switch to Codex tab after Agent prefs update: %v", err)
	}
	tt.Frame()
	if !tt.HasText("gpt-5.4-codex") || tt.HasText("gpt-5.4-mini") {
		t.Fatalf("expected Model Selector to include custom model and hide disabled model; texts=%q", tt.Texts())
	}
	tt.Key(0, myui.KeyEscape)
	tt.Frame()
	if err := tt.Click("设置"); err != nil {
		t.Fatalf("re-open Settings: %v", err)
	}
	tt.Frame()
	// Switch back to macOS for the rename & project picker checks below.
	if err := tt.Click("homelab-nas"); err != nil {
		t.Fatalf("reopen Settings host switcher pill: %v", err)
	}
	tt.Frame()
	if err := tt.Click("macOS"); err != nil {
		t.Fatalf("switch Settings host back to macOS: %v", err)
	}
	tt.Frame()

	// Verify renaming a host inside Settings -> 主机 updates display name immediately.
	if err := tt.Click("主机"); err != nil {
		t.Fatalf("open Settings Hosts section: %v", err)
	}
	tt.Frame()
	if err := tt.Click("重命名 macOS"); err != nil {
		t.Fatalf("click rename macOS button: %v", err)
	}
	tt.Frame()
	app.renameHostDraft.Set("M4 Studio")
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatalf("save renamed host: %v", err)
	}
	tt.Frame()
	if !tt.HasText("M4 Studio") {
		t.Fatalf("expected renamed host 'M4 Studio' visible; texts=%q", tt.Texts())
	}
	// Verify Local Engine lifecycle switches in Settings -> 主机 update persisted prefs cleanly.
	if err := tt.Click("关闭客户端时退出"); err != nil {
		t.Fatalf("toggle StopOnExit switch: %v", err)
	}
	tt.Frame()
	if engPrefs.StopOnExit {
		t.Fatalf("expected StopOnExit toggled to false, got %+v", engPrefs)
	}
	if err := tt.Click("启动客户端时启动"); err != nil {
		t.Fatalf("toggle AutoStartOnLaunch switch: %v", err)
	}
	tt.Frame()
	if engPrefs.AutoStartOnLaunch {
		t.Fatalf("expected AutoStartOnLaunch toggled to false, got %+v", engPrefs)
	}

	// 3. Leave Settings and open in-app Project Picker via Cmd+Shift+N, select local host, verify directory browser renders.
	app.leaveSettings()
	tt.Frame()
	tt.Key(myui.Cmd|myui.Shift, myui.KeyN)
	tt.Frame()
	if !app.paletteOpen.Peek() || app.paletteMode.Peek() != 1 {
		t.Fatalf("expected Cmd+Shift+N to open project picker palette")
	}
	for _, name := range []string{"M4 Studio", "个人文件夹"} {
		settleFrames(tt)
		if err := tt.Click(name); err != nil {
			t.Fatalf("open %s: %v %v", name, err, tt.Texts())
		}
	}
	waitForUI(t, tt, 4*time.Second, "home directory", func() bool { return tt.HasText("添加此文件夹") })
	for range 3 {
		tt.Key(0, myui.KeyEscape)
		settleFrames(tt)
	}
	if app.paletteOpen.Peek() {
		t.Fatal("picker did not close")
	}

	// 4. Verify transient errors render via native bottom-right floating Toast (never a top alert banner).
	app.ctx.CloseToast("")
	tt.Frame()
	app.setClientErr(errors.New("demo transient toast"))
	tt.Frame()
	if !tt.HasText(copyZH.ErrUnexpected) || tt.HasText("demo transient toast") {
		t.Fatalf("expected floating toast text for transient error; texts=%q", tt.Texts())
	}
	if err := tt.Click("Dismiss notice"); err != nil {
		t.Fatalf("dismiss floating toast: %v", err)
	}
	tt.Frame()
	if tt.HasText(copyZH.ErrUnexpected) {
		t.Fatalf("expected floating toast dismissed after close click")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", u)
	}
}

func TestSettingsEnterToSendToggleSwapsSubmitAndNewline(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	saved := client.DefaultInputPrefs()
	app := NewApp(mock, Options{
		Theme:         ThemeLight,
		Lang:          LangZH,
		GetInputPrefs: func() client.InputPrefs { return saved },
		SetInputPrefs: func(p client.InputPrefs) error { saved = p; return nil },
	})

	tt := newUITester(t, app.View, 1180, 760)
	defer tt.Close()
	tt.Frame()

	// Select an idle session first.
	if err := tt.Click("WSS 证书轮换与断线补齐 · codex · 空闲"); err != nil {
		t.Fatalf("select idle session: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "idle session mounted", func() bool {
		return app.activeKey.Peek().SessionID == "sess-remote-edge"
	})
	settleFrames(tt)

	// Open Settings -> Shortcuts and disable Enter-to-send.
	tt.Key(myui.Cmd, myui.KeyComma)
	tt.Frame()
	if err := tt.Click("快捷键"); err != nil {
		t.Fatalf("open Shortcuts settings: %v", err)
	}
	tt.Frame()
	if err := tt.Click("回车发送"); err != nil {
		t.Fatalf("toggle Enter-to-send switch: %v", err)
	}
	tt.Frame()
	if saved.EnterToSend {
		t.Fatalf("expected EnterToSend persisted as false")
	}

	// Return to chat and verify plain Enter inserts newline while Cmd/Ctrl+Enter sends.
	if err := tt.Click("返回对话"); err != nil {
		t.Fatalf("return to chat: %v", err)
	}
	tt.Frame()
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("focus composer: %v", err)
	}
	beforeCount := len(app.rows.Peek())
	tt.Type("line1")
	tt.Frame()
	tt.Key(0, myui.KeyEnter)
	tt.Frame()
	if got := len(app.rows.Peek()); got != beforeCount {
		t.Fatalf("plain Enter should insert newline when EnterToSend=false, not send")
	}
	tt.Type("line2")
	tt.Frame()
	tt.Key(myui.Cmd, myui.KeyEnter)
	tt.Frame()
	if !tt.HasText("line1\nline2") {
		t.Fatalf("expected Cmd/Ctrl+Enter to send multiline text when EnterToSend=false; texts=%q", tt.Texts())
	}
}

func TestThinkingRowStreamingAndCollapsibleThoughtProcess(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mock, Options{Theme: ThemeLight, Lang: LangZH})

	tt := newUITester(t, app.View, 1180, 760)
	defer tt.Close()
	tt.Frame()

	if err := tt.Click("WSS 证书轮换与断线补齐 · codex · 空闲"); err != nil {
		t.Fatalf("select idle session: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "idle session mounted", func() bool {
		return app.activeKey.Peek().SessionID == "sess-remote-edge"
	})
	settleFrames(tt)

	key := app.activeKey.Peek()
	// Simulate active turn with a streaming ItemThinking row.
	sess := app.activeSess.Peek()
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "think-turn"
	app.applyEvent(client.Event{
		Kind:      client.EventSessionUpdated,
		HostID:    key.HostID,
		SessionID: key.SessionID,
		Session:   &sess,
	})
	app.applyEvent(client.Event{
		Kind:      client.EventItemAdded,
		HostID:    key.HostID,
		SessionID: key.SessionID,
		Seq:       app.activeSeq + 1,
		ItemID:    "think-1",
		Item: &client.Item{
			ID:        "think-1",
			SessionID: key.SessionID,
			TurnID:    sess.ActiveTurnID,
			Kind:      client.ItemThinking,
			Markdown:  "Checking repository layout before editing.",
			Streaming: true,
		},
	})
	tt.Frame()

	if !tt.HasText("Checking repository layout before editing.") || !tt.HasText("思考了 1 次") {
		t.Fatal("live activity must show its summary and thought together")
	}
	if rows := app.displayRows(); rows[len(rows)-1] != app.pendingThinkRow {
		t.Fatal("missing turn progress")
	}
	// Complete the thinking block and turn -> the header takes the thought's time and
	// collapses to Zeron's "思考了 2秒" row.
	app.applyEvent(client.Event{
		Kind:      client.EventItemCompleted,
		HostID:    key.HostID,
		SessionID: key.SessionID,
		Seq:       app.activeSeq + 1,
		ItemID:    "think-1",
		Item: &client.Item{
			ID:         "think-1",
			SessionID:  key.SessionID,
			Kind:       client.ItemThinking,
			Markdown:   "Checking repository layout before editing.",
			DurationMS: 2100,
			Streaming:  false,
		},
	})
	sess.State = client.SessionIdle
	sess.ActiveTurnID = ""
	app.applyEvent(client.Event{
		Kind:      client.EventSessionUpdated,
		HostID:    key.HostID,
		SessionID: key.SessionID,
		Session:   &sess,
	})
	tt.Frame()

	if !tt.HasText("思考了 2秒") || tt.HasText("思考了 1 次") {
		t.Fatalf("expected completed thinking row '思考了 2秒'; texts=%q", tt.Texts())
	}
	if !tt.HasText("Checking repository layout before editing.") {
		t.Fatal("fold removed the thought before its exit animation")
	}
	tt.Advance(activityFoldTime)
	settleFrames(tt)
	if tt.HasText("Checking repository layout before editing.") {
		t.Fatalf("expected thought process content collapsed by default")
	}
	if err := tt.Click("思考了 2秒"); err != nil {
		t.Fatalf("click thought process disclosure: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Checking repository layout before editing.") {
		t.Fatalf("expected thought process content visible after expanding; texts=%q", tt.Texts())
	}
	for range 2 {
		if err := tt.Click("思考了 2秒"); err != nil {
			t.Fatal(err)
		}
		tt.Advance(55 * time.Millisecond)
	}
	tt.Advance(300 * time.Millisecond)
	if !tt.HasText("Checking repository layout before editing.") {
		t.Fatal("stale fold timer removed reopened activity")
	}
}

func TestJumpToLatestPillNeverOverlapsComposerControls(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mock, Options{Theme: ThemeLight, Lang: LangZH})

	tt := newUITester(t, app.View, 1180, 760)
	defer tt.Close()
	tt.Frame()

	// Select the 1000-item session and scroll upward so the "回到底部" pill appears.
	if err := tt.Click("1000 条长会话虚拟化样本 · claude · 空闲"); err != nil {
		t.Fatalf("select 1000-item session: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "1000-item session mounted", func() bool {
		return len(app.rows.Peek()) == 1000
	})
	settleFrames(tt)
	app.listEl.ScrollTo(100, s.Start)
	tt.Frame()

	jumpRect, ok := tt.Find("回到底部")
	if !ok {
		t.Fatalf("expected Jump-to-latest pill visible when scrolled up; texts=%q", tt.Texts())
	}
	composerRect, ok := tt.Find("Message composer")
	if !ok {
		t.Fatalf("expected Message composer rect")
	}
	modelRect, ok := tt.Find("Model")
	if !ok {
		t.Fatalf("expected Model trigger rect")
	}
	if jumpRect.Y+jumpRect.H > composerRect.Y {
		t.Fatalf("Jump-to-latest pill overlaps composer: jump=%+v composer=%+v", jumpRect, composerRect)
	}
	if jumpRect.Y+jumpRect.H > modelRect.Y {
		t.Fatalf("Jump-to-latest pill overlaps model selector: jump=%+v model=%+v", jumpRect, modelRect)
	}
}

// The jump-to-latest pill names what a scroll back returns to: the live phase while
// the turn runs, what waits for the user or stopped the turn, and the action at rest.
func TestJumpToLatestPillFollowsTurnState(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	a := NewApp(mc, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)
	if err := tt.Click("1000 条长会话虚拟化样本 · claude · 空闲"); err != nil {
		t.Fatalf("select long session: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "1000-item session mounted", func() bool {
		return len(a.rows.Peek()) == 1000
	})
	settleFrames(tt)
	away := func() {
		t.Helper()
		listRect := a.listEl.Bounds()
		tt.Scroll(myui.Point{X: listRect.X + listRect.W/2, Y: listRect.Y + listRect.H/2}, 0, -600)
		tt.Advance(500 * time.Millisecond)
		settleFrames(tt)
		if a.listEl.AtEnd() {
			t.Fatal("expected the scroll to leave the end")
		}
	}
	away()
	if !tt.HasExactText("回到底部") {
		t.Fatalf("idle pill should read 回到底部: %v", tt.Texts())
	}

	// Running two commands: the phase is the pill's text, and its label adds the action.
	sess := a.activeSess.Peek()
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "turn-jump"
	a.applyEvent(client.Event{Kind: client.EventSessionUpdated, HostID: sess.HostID, SessionID: sess.ID, Session: &sess})
	for _, cmd := range []struct{ id, command string }{
		{"jump-cmd-1", "go test ./internal/ui"},
		{"jump-cmd-2", "go vet ./..."},
	} {
		a.applyEvent(client.Event{
			Kind: client.EventItemAdded, HostID: sess.HostID, SessionID: sess.ID, ItemID: cmd.id,
			Item: &client.Item{ID: cmd.id, SessionID: sess.ID, TurnID: sess.ActiveTurnID, Kind: client.ItemToolCall,
				Tool: &client.ToolCall{Name: "Bash", Category: "execute", Command: cmd.command, Status: client.ToolRunning}},
		})
	}
	settleFrames(tt)
	if !tt.HasExactText("正在运行 2 条命令 · 回到底部") {
		t.Fatalf("running pill should be labeled 正在运行 2 条命令 · 回到底部: %v", tt.Texts())
	}
	if text, label := a.jumpToLatestCopy(false); text != "正在运行 2 条命令" || label != "正在运行 2 条命令 · 回到底部" {
		t.Fatalf("running copy = (%q, %q)", text, label)
	}

	// An approval waiting above names itself before the action.
	a.applyEvent(client.Event{
		Kind: client.EventItemAdded, HostID: sess.HostID, SessionID: sess.ID, ItemID: "jump-apr",
		Item: &client.Item{ID: "jump-apr", SessionID: sess.ID, TurnID: sess.ActiveTurnID, Kind: client.ItemApproval,
			Approval: &client.Approval{ID: "jump-apr", ToolName: "Bash", Command: "rm -rf build", Risk: client.RiskHigh, Decision: client.ApprovalPending}},
	})
	settleFrames(tt)
	if !tt.HasExactText("等待你的授权 · 回到底部") {
		t.Fatalf("approval pill should read 等待你的授权 · 回到底部: %v", tt.Texts())
	}
	if text, label := a.jumpToLatestCopy(true); text != "等待你的授权" || label != "等待你的授权 · 回到底部" {
		t.Fatalf("short approval copy = (%q, %q)", text, label)
	}

	// Back at rest the pill is the action alone, and still returns to the end.
	a.applyEvent(client.Event{
		Kind: client.EventApprovalUpdate, HostID: sess.HostID, SessionID: sess.ID, ItemID: "jump-apr",
		Item: &client.Item{ID: "jump-apr", SessionID: sess.ID, TurnID: sess.ActiveTurnID, Kind: client.ItemApproval,
			Approval: &client.Approval{ID: "jump-apr", ToolName: "Bash", Command: "rm -rf build", Risk: client.RiskHigh, Decision: client.ApprovalDenied}},
	})
	sess.State = client.SessionIdle
	sess.ActiveTurnID = ""
	a.applyEvent(client.Event{Kind: client.EventSessionUpdated, HostID: sess.HostID, SessionID: sess.ID, Session: &sess})
	settleFrames(tt)
	if !tt.HasExactText("回到底部") || tt.HasText("· 回到底部") {
		t.Fatalf("idle pill should read 回到底部 alone: %v", tt.Texts())
	}
	if err := tt.Click("回到底部"); err != nil {
		t.Fatalf("click jump-to-latest: %v", err)
	}
	tt.Advance(500 * time.Millisecond)
	settleFrames(tt)
	if !a.listEl.AtEnd() {
		t.Fatal("clicking jump-to-latest did not return list to end")
	}

	// A turn that stopped on an error says so. The event path acknowledges a failure on the
	// visible session at once, so the state is set as a failure seen while away leaves it.
	failed := sess
	failed.State = client.SessionError
	a.setActiveSession(failed)
	settleFrames(tt)
	if text, label := a.jumpToLatestCopy(false); text != "出错停止 · 回到底部" || label != text {
		t.Fatalf("error copy = (%q, %q)", text, label)
	}
	if text, label := a.jumpToLatestCopy(true); text != "出错停止" || label != "出错停止 · 回到底部" {
		t.Fatalf("short error copy = (%q, %q)", text, label)
	}
	away()
	if !tt.HasExactText("出错停止 · 回到底部") {
		t.Fatalf("error pill should read 出错停止 · 回到底部: %v", tt.Texts())
	}

	// Phones keep a running pill to the phase; the label still names the action.
	a.setActiveSession(sess)
	for _, id := range []string{"jump-cmd-1", "jump-cmd-2"} {
		a.applyEvent(client.Event{
			Kind: client.EventItemCompleted, HostID: sess.HostID, SessionID: sess.ID, ItemID: id,
			Item: &client.Item{ID: id, SessionID: sess.ID, TurnID: "turn-jump", Kind: client.ItemToolCall,
				Tool: &client.ToolCall{Name: "Bash", Category: "execute", Command: "done", Status: client.ToolDone}},
		})
	}
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "turn-jump-2"
	a.setActiveSession(sess)
	if text, label := a.jumpToLatestCopy(true); text != "正在思考" || label != "正在思考 · 回到底部" {
		t.Fatalf("short running copy = (%q, %q)", text, label)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

// proModel lists a finer reasoning level set than the seeded Codex models, so a level
// re-resolved for it differs from a slider index that was merely kept.
var proModel = client.ModelInfo{
	ID: "gpt-5.4-pro", DisplayName: "gpt-5.4-pro",
	SupportedReasoningEffort: []string{"minimal", "low", "medium", "high", "max"}, DefaultReasoningEffort: "high",
}

// proCatalogClient is a MockClient whose Codex catalog also lists proModel
// and optionally signals when async UpdateSession calls finish.
type proCatalogClient struct {
	*client.MockClient
	updated chan client.SessionKey
}

func (c *proCatalogClient) Hosts() []client.Host {
	hosts := c.MockClient.Hosts()
	for i := range hosts {
		caps := slices.Clone(hosts[i].Providers)
		for j := range caps {
			if caps[j].Provider == client.ProviderCodex {
				caps[j].ModelCatalog = append(caps[j].ModelCatalog.Clone(), proModel)
			}
		}
		hosts[i].Providers = caps
	}
	return hosts
}

func (c *proCatalogClient) UpdateSession(ctx context.Context, key client.SessionKey, params protocol.SessionUpdateParams) error {
	err := c.MockClient.UpdateSession(ctx, key, params)
	if c.updated != nil {
		c.updated <- key
	}
	return err
}

func TestComposerSettingsPersistPerSession(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	hostID := mock.Hosts()[0].ID
	wss := mock.Workspaces(hostID)
	ctx := context.Background()
	create := func() client.Session {
		t.Helper()
		sess, err := mock.CreateSession(ctx, hostID, wss[0].ID, client.ProviderCodex, "gpt-5.4")
		if err != nil {
			t.Fatal(err)
		}
		return sess
	}
	sessA, sessB := create(), create()
	updated := make(chan client.SessionKey, 8)
	app := NewApp(&proCatalogClient{MockClient: mock, updated: updated}, Options{Lang: LangZH, Theme: ThemeDark})
	tt := newUITester(t, app.View, 1280, 800)
	defer tt.Close()
	tt.Frame()

	effortIndex := func() int {
		levels := app.effortLevelsFor(app.chatTargetHostPeek(), client.Provider(app.provider.Peek()), app.model.Peek())
		return effortIndexForLevels(app.reasoningEffort.Peek(), levels)
	}
	stored := func(key client.SessionKey) client.Session {
		t.Helper()
		sess, _, _, err := mock.SessionDetail(key)
		if err != nil {
			t.Fatal(err)
		}
		return sess
	}
	open := func(key client.SessionKey) {
		t.Helper()
		selectSessionAndWait(t, tt, app, key, false)
	}
	waitUpdated := func(want client.SessionKey) {
		t.Helper()
		select {
		case got := <-updated:
			if got != want {
				t.Fatalf("UpdateSession key = %+v, want %+v", got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for UpdateSession on %+v", want)
		}
		settleFrames(tt)
	}

	// A session without a stored level opens at the model default.
	open(sessA.Key())
	if got := effortIndex(); got != 2 {
		t.Fatalf("session A opened at effort %d, want the gpt-5.4 default High", got)
	}

	// Raising A to Max stores it on A only.
	app.modelMenuOpen.Set(true)
	settleFrames(tt)
	if err := tt.Focus("Reasoning effort slider"); err != nil {
		t.Fatalf("focus reasoning effort slider: %v", err)
	}
	tt.Key(0, myui.KeyRight)
	tt.Frame()
	app.modelMenuOpen.Set(false)
	waitUpdated(sessA.Key())
	if got := stored(sessA.Key()).ReasoningEffort; got != "max" {
		t.Fatalf("session A stored effort %q, want max", got)
	}
	if got := stored(sessB.Key()).ReasoningEffort; got != "" {
		t.Fatalf("session B effort changed to %q without being touched", got)
	}

	// Switching restores each session's own level; nothing was sent.
	open(sessB.Key())
	if got := effortIndex(); got != 2 {
		t.Fatalf("session B restored effort %d, want its own High", got)
	}
	open(sessA.Key())
	if got := effortIndex(); got != 3 {
		t.Fatalf("session A restored effort %d, want Max", got)
	}

	// A model picked without sending is stored with it, and its name keeps the level.
	app.modelMenuOpen.Set(true)
	app.modelPickerTab.Set(string(client.ProviderCodex))
	settleFrames(tt)
	if err := tt.Click("gpt-5.4-mini"); err != nil {
		t.Fatalf("pick gpt-5.4-mini: %v", err)
	}
	waitUpdated(sessA.Key())
	if got := stored(sessA.Key()); got.Model != "gpt-5.4-mini" || got.ReasoningEffort != "max" {
		t.Fatalf("session A stored %+v, want gpt-5.4-mini at max", got)
	}
	open(sessB.Key())
	if got := app.model.Peek(); got != "gpt-5.4" {
		t.Fatalf("session B model %q, want gpt-5.4", got)
	}
	open(sessA.Key())
	if got := app.model.Peek(); got != "gpt-5.4-mini" {
		t.Fatalf("session A model %q after switching back, want gpt-5.4-mini", got)
	}
	if got := effortIndex(); got != 3 {
		t.Fatalf("session A effort %d after switching back, want Max", got)
	}

	// A permission mode picked without sending is stored too.
	app.permMenuOpen.Set(true)
	settleFrames(tt)
	if err := tt.Click("自动接受编辑"); err != nil {
		t.Fatalf("pick workspace-write: %v", err)
	}
	waitUpdated(sessA.Key())
	if got := stored(sessA.Key()).PermissionMode; got != client.PermWorkspaceWrite {
		t.Fatalf("session A stored permission %q, want workspace-write", got)
	}
	open(sessB.Key())
	if got := app.permission.Peek(); got != string(client.PermAsk) {
		t.Fatalf("session B permission %q, want ask", got)
	}
	open(sessA.Key())
	if got := app.permission.Peek(); got != string(client.PermWorkspaceWrite) {
		t.Fatalf("session A permission %q after switching back, want workspace-write", got)
	}

	// A level another device stores for the open session moves the slider.
	low := "low"
	if err := mock.UpdateSession(ctx, sessA.Key(), protocol.SessionUpdateParams{ReasoningEffort: &low}); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	if got := effortIndex(); got != 0 {
		t.Fatalf("effort %d after another device stored low, want Low", got)
	}

	// A model picked on another device of the same provider replaces the composer's model, and
	// the slider re-resolves the stored level against that model's levels.
	pro := "gpt-5.4-pro"
	if err := mock.UpdateSession(ctx, sessA.Key(), protocol.SessionUpdateParams{Model: &pro}); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	if got := app.model.Peek(); got != pro {
		t.Fatalf("model %q after another device picked %s on the open session", got, pro)
	}
	// gpt-5.4-pro lists minimal, low, medium, high, max: low is the second step.
	if got := effortIndex(); got != 1 {
		t.Fatalf("effort %d after another device switched the open session to %s, want Low at 1", got, pro)
	}

	// A session still at its model default follows a level another device stores.
	open(sessB.Key())
	if got := effortIndex(); got != 2 {
		t.Fatalf("session B opened at effort %d, want the default High", got)
	}
	if err := mock.UpdateSession(ctx, sessB.Key(), protocol.SessionUpdateParams{ReasoningEffort: &low}); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	if got := effortIndex(); got != 0 {
		t.Fatalf("effort %d after another device stored low for a session at its default, want Low", got)
	}

	// A model picked locally from another provider is saved only with the next turn; it keeps
	// its level when another device updates the session meanwhile, even where the slider's step
	// still reads as the session's old level.
	sessC := create()
	open(sessC.Key())
	medium := "medium"
	if err := mock.UpdateSession(ctx, sessC.Key(), protocol.SessionUpdateParams{ReasoningEffort: &medium}); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	if got := effortIndex(); got != 1 {
		t.Fatalf("session C effort %d after another device stored medium, want Medium", got)
	}
	app.modelMenuOpen.Set(true)
	app.modelPickerTab.Set(string(client.ProviderPi))
	settleFrames(tt)
	if err := tt.Click("GLM-5.4"); err != nil {
		t.Fatalf("pick GLM-5.4: %v", err)
	}
	settleFrames(tt)
	// GLM-5.4 has no medium, so the pick lands on its default high: step 1, the step the
	// session's medium occupies on gpt-5.4.
	if got := app.provider.Peek(); got != string(client.ProviderPi) {
		t.Fatalf("provider %q after picking GLM-5.4", got)
	}
	if got := effortIndex(); got != 1 {
		t.Fatalf("effort %d after picking GLM-5.4 at medium, want its default High at 1", got)
	}
	mini := "gpt-5.4-mini"
	if err := mock.UpdateSession(ctx, sessC.Key(), protocol.SessionUpdateParams{Model: &mini, ReasoningEffort: &low}); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	if got := app.provider.Peek(); got != string(client.ProviderPi) || app.model.Peek() != "magpie/nas/zhipu/glm-5.4" {
		t.Fatalf("composer %s/%s after another device updated the session, want the local GLM-5.4 pick", got, app.model.Peek())
	}
	if got := effortIndex(); got != 1 {
		t.Fatalf("effort %d after another device updated the session under a local pick, want the pick's High at 1", got)
	}
}

func TestModelCatalogReasoningEffortDefaultsAndUnsupportedModel(t *testing.T) {
	// Verify name-preserving effort resolution & default fallback.
	if got := resolveEffortIndexForModel([]string{"low", "medium", "high"}, "ultra", "medium"); got != 1 {
		t.Fatalf("expected fallback to model default 'medium' (idx 1), got %d", got)
	}
	if got := resolveEffortIndexForModel([]string{"low", "medium", "high", "max"}, "max", "low"); got != 3 {
		t.Fatalf("expected preserved 'max' (idx 3), got %d", got)
	}

	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mock, Options{Theme: ThemeLight, Lang: LangZH})
	h := client.Host{
		ID: "h1",
		Providers: []client.ProviderCapability{{
			Provider:        client.ProviderPi,
			Available:       true,
			ReasoningEffort: true,
			ModelCatalog: []client.ModelInfo{
				{ID: "pi/plain", DisplayName: "Plain", SupportedReasoningEffort: nil},
				{ID: "pi/reasoner", DisplayName: "Reasoner", SupportedReasoningEffort: []string{"low", "high"}, DefaultReasoningEffort: "low"},
			},
		}},
	}
	if app.modelSupportsEffort(h, client.ProviderPi, "pi/plain") {
		t.Fatalf("expected catalog model with empty SupportedReasoningEffort to report modelSupportsEffort=false")
	}
	if lvls := app.effortLevelsFor(h, client.ProviderPi, "pi/plain"); len(lvls) != 0 {
		t.Fatalf("expected nil effort levels for non-reasoning catalog model, got %v", lvls)
	}
	if !app.modelSupportsEffort(h, client.ProviderPi, "pi/reasoner") {
		t.Fatalf("expected catalog model with SupportedReasoningEffort to report modelSupportsEffort=true")
	}
}

func TestActivityProjectionKeepsTurnOrderAndDisclosure(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN})
	items := []client.Item{
		{ID: "old", TurnID: "t1", Kind: client.ItemThinking},
		{ID: "user", TurnID: "t2", Kind: client.ItemUserMessage},
		{ID: "thought", TurnID: "t2", Kind: client.ItemThinking},
		{ID: "progress", TurnID: "t2", Kind: client.ItemAssistantMessage},
		{ID: "run", TurnID: "t2", Kind: client.ItemToolCall, Tool: &client.ToolCall{Name: "Shell", Status: client.ToolRunning}},
		{ID: "approval", TurnID: "t2", Kind: client.ItemApproval, Approval: &client.Approval{ID: "ap-1", Command: "git status", Decision: client.ApprovalPending}},
	}
	var rows []*transcriptRow
	for _, item := range items {
		rows = append(rows, newTranscriptRow(item))
	}
	app.setTranscriptRows(rows)
	app.setActiveSession(client.Session{State: client.SessionRunning, ActiveTurnID: "t2"})
	check := func(want string) {
		t.Helper()
		var ids []string
		for _, r := range app.displayRows() {
			ids = append(ids, r.id)
		}
		if got := strings.Join(ids, " "); got != want {
			t.Fatalf("projection = %q, want %q", got, want)
		}
	}
	// Pending approval stays outside the collapsed activity group so it remains immediately visible.
	check("activity-turn:t1 user activity-turn:t2 thought progress run approval __thinking_pending__")
	app.setActiveSession(client.Session{State: client.SessionIdle})
	check("activity-turn:t1 user activity-turn:t2 progress approval")
	rows[2].group.choice.Set(activityExpanded)
	check("activity-turn:t1 user activity-turn:t2 thought progress run approval")
	// Resolving the approval folds it into the turn's activity group and summary.
	rows[2].group.choice.Set(activityCollapsed)
	app.applyApprovalUpdate(rows[5], client.ApprovalApproved)
	check("activity-turn:t1 user activity-turn:t2 progress")
	rows[2].group.choice.Set(activityExpanded)
	check("activity-turn:t1 user activity-turn:t2 thought progress run approval")
	app.applyApprovalUpdate(rows[5], client.ApprovalDenied)
	check("activity-turn:t1 user activity-turn:t2 thought progress run approval")
	if got := activitySummary(rows[2:], panelTarget{}, LangEN); got != "Ran 1 command · Thought 1 time · 1 resolved approval" {
		t.Fatal(got)
	}
}

func TestSubagentActivityReplacesSuccessfulToolRow(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN})
	tool := newTranscriptRow(client.Item{
		ID: "call", TurnID: "turn", Kind: client.ItemToolCall, Tool: &client.ToolCall{
			Name: "Search", Summary: "shoal_subagents_start", Status: client.ToolDone,
		},
	})
	child := newTranscriptRow(client.Item{
		ID: "child", TurnID: "turn", Kind: client.ItemStatusNotice, Notice: &client.StatusNotice{
			ChildSessionID: "subagent", Title: "Inspect tests", Detail: "running", Provider: client.ProviderCodex,
		},
	})
	sess := app.activeSess.Peek()
	sess.ActiveTurnID = ""
	sess.State = client.SessionWaitingSubagents
	app.setActiveSession(sess)
	app.setTranscriptRows([]*transcriptRow{tool, child})
	rows := app.displayRows()
	if child.delGroup == nil {
		t.Fatal("expected delegation notice to form a standalone delegationGroup")
	}
	if slices.Contains(rows, tool) || !slices.Contains(rows, child.delGroup.header) || slices.Contains(rows, app.pendingThinkRow) {
		t.Fatal("waiting parent should show the standalone delegation block without a duplicate tool call or waiting placeholder")
	}
	if got := delegationGroupSummary(1, 1, 0, LangEN); got != "Delegated to a subagent · 1 running" {
		t.Fatalf("unexpected EN delegation summary %q", got)
	}
	if got := delegationGroupSummary(2, 1, 0, LangZH); got != "已委派给 2 个子代理 · 1 个运行中" {
		t.Fatalf("unexpected ZH delegation summary %q", got)
	}
}

func TestApprovalDigitsInComposer(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{InstantStreaming: true}), Options{Lang: LangZH})
	tt := newUITester(t, app.View, 1280, 800)
	defer tt.Close()
	tt.Frame()
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, key := range []myui.Key{myui.Key1, myui.Key2} {
		tt.Key(0, key)
		tt.Frame()
		if app.pendingApprovalPeek() == nil {
			t.Fatal("editing resolved approval")
		}
	}
	tt.Type("deepseek v4.12")
	tt.Frame()
	if got := app.draft.Peek(); got != "deepseek v4.12" {
		t.Fatalf("draft=%q", got)
	}
}

func TestToolDisclosureRequiresDetails(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN})
	tc := client.ToolCall{Name: "shoal_subagents_start", Summary: "Pi", Status: client.ToolFailed}
	row := newTranscriptRow(client.Item{ID: "call", Kind: client.ItemToolCall, Tool: &tc})
	tt := newUITester(t, func() { app.renderToolActivity(row) }, 680, 240)
	defer tt.Close()
	tt.Frame()
	_ = tt.Click("shoal_subagents_start Pi")
	tt.Frame()
	if row.expanded.Peek() {
		t.Fatal("empty failure expanded")
	}
	tc.Output = "permission denied"
	row.tool.Set(tc)
	tt.Frame()
	if err := tt.Click("shoal_subagents_start Pi"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(tc.Output) {
		t.Fatalf("missing failure details: %v", tt.Texts())
	}
}

// A cold Engine populates the session directory only after the handshake.
type startingHostClient struct{ *client.MockClient }

func (c startingHostClient) Sessions(hostID, workspaceID string) []client.Session {
	for _, h := range c.Hosts() {
		if h.ID == hostID && h.ConnState != client.ConnConnected {
			return nil
		}
	}
	return c.MockClient.Sessions(hostID, workspaceID)
}

func TestHostHandshakeBeforeFirstFrame(t *testing.T) {
	for _, state := range []client.ConnState{client.ConnConnected, client.ConnOffline} {
		t.Run(string(state), func(t *testing.T) {
			c := startingHostClient{client.NewMockClient(client.MockOptions{})}
			const id = "local-mac"
			if err := c.SetHostConnState(id, client.ConnConnecting, ""); err != nil {
				t.Fatal(err)
			}
			app := NewApp(c, Options{Lang: LangZH})
			if err := c.SetHostConnState(id, state, ""); err != nil {
				t.Fatal(err)
			}
			tt := newUITester(t, app.View, 1200, 800)
			defer tt.Close()
			tt.Frame()
			if got := app.hostByIDPeek(id).ConnState; got != state {
				t.Fatalf("first frame: host=%s, client=%s", got, state)
			}
			if state == client.ConnConnected {
				wantKey := c.Sessions(id, "")[0].Key()
				waitForUI(t, tt, 2*time.Second, "startup session directory", func() bool {
					return app.activeKey.Peek() == wantKey
				})
			}
		})
	}
}

func TestSubagentDockDisclosure(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH, Theme: ThemeLight})
	sess := app.activeSess.Peek()
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "turn"
	app.setActiveSession(sess)
	child := newTranscriptRow(client.Item{ID: "task", TurnID: "turn", CreatedAt: time.Now().Add(-17 * time.Second), Kind: client.ItemStatusNotice, Notice: &client.StatusNotice{ChildSessionID: "child", Title: "子代理自检", Detail: "running", Provider: client.ProviderPi}})
	app.setTranscriptRows([]*transcriptRow{child})
	tt := newUITester(t, app.View, 1160, 720)
	defer tt.Close()
	tt.Frame()
	before, ok := tt.Find("子代理")
	if !ok {
		t.Fatal("missing subagent pill")
	}
	if err := tt.Click("子代理"); err != nil {
		t.Fatal(err)
	}
	for range 24 {
		tt.Frame()
	}
	after, ok := tt.Find("子代理")
	if !ok || after.W <= before.W {
		t.Fatalf("dock did not expand: %v -> %v", before, after)
	}
	if err := tt.Click("子代理"); err != nil {
		t.Fatal(err)
	}
	for range 24 {
		tt.Frame()
	}
	n := child.notice.Peek()
	n.Detail = "awaiting_user"
	n.ChildApprovalID = "approval"
	n.ChildCommand = "write example.txt"
	child.notice.Set(n)
	for range 24 {
		tt.Frame()
	}
	if !tt.HasText("允许一次") || !tt.HasText("write example.txt") {
		t.Fatal("approval not revealed")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
}

func TestApprovalShortcutDisabledInDialogsAndSubagentLiveStatePrecedence(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{InstantStreaming: true}), Options{Lang: LangZH})
	tt := newUITester(t, app.View, 1280, 800)
	defer tt.Close()
	tt.Frame()

	app.inspectorOpen.Set(true)
	app.inspectorExpanded.Set(true)
	settlePanelAnim(tt)
	tt.Key(0, myui.Key1)
	tt.Key(myui.Cmd|myui.Shift, myui.Key1)
	settleFrames(tt)
	if app.pendingApprovalPeek() == nil {
		t.Fatal("approved hidden conversation")
	}
	app.inspectorExpanded.Set(false)
	app.inspectorOpen.Set(false)
	settlePanelAnim(tt)

	// Opening remoteAddFormOpen (mounted outside root) must disable approval shortcuts.
	app.remoteAddFormOpen.Set(true)
	tt.Frame()
	for _, key := range []myui.Key{myui.Key1, myui.Key2} {
		tt.Key(0, key)
		tt.Key(myui.Cmd|myui.Shift, key)
		tt.Frame()
		if app.pendingApprovalPeek() == nil {
			t.Fatalf("key %v resolved approval while remoteAddFormOpen was open", key)
		}
	}
	app.remoteAddFormOpen.Set(false)
	app.permMenuOpen.Set(true)
	tt.Frame()
	tt.Key(0, myui.Key1)
	tt.Key(myui.Cmd|myui.Shift, myui.Key1)
	tt.Frame()
	if app.pendingApprovalPeek() == nil {
		t.Fatal("key 1 resolved approval while permMenuOpen was open")
	}
	app.permMenuOpen.Set(false)

	ws := app.currentWorkspace()
	app.openProjectIconPicker(app.activeKey.Peek().HostID, ws)
	settleFrames(tt)
	if app.iconPickingProject.Peek().WorkspaceID == "" {
		t.Fatal("expected icon dialog")
	}
	for _, key := range []myui.Key{myui.Key1, myui.Key2} {
		tt.Key(0, key)
		tt.Key(myui.Cmd|myui.Shift, key)
		tt.Frame()
		if app.pendingApprovalPeek() == nil {
			t.Fatalf("key %v resolved approval behind project icon dialog", key)
		}
	}
	app.iconPickingProject.Set(projectIconTarget{})

	// Live running/approval child session state takes precedence over older "completed" notice detail.
	if got := subagentState("completed", client.SessionRunning); got != client.SessionRunning {
		t.Fatalf("subagentState(completed, running) = %v, want running", got)
	}
	if got := subagentState("completed", client.SessionWaitingApproval); got != client.SessionWaitingApproval {
		t.Fatalf("subagentState(completed, awaiting_user) = %v, want awaiting_user", got)
	}
	if got := subagentState("running", client.SessionIdle); got != client.SessionRunning {
		t.Fatalf("subagentState(running, idle) = %v, want running", got)
	}

	// Matching Zeron: waiting on background subagents does NOT show a Stop button or block sending a new message.
	if ap := app.pendingApprovalPeek(); ap != nil && ap.approval != nil {
		app.resolveApproval(ap.approval.ID, true)
		waitForUI(t, tt, 2*time.Second, "pending approval resolved", func() bool {
			return app.pendingApprovalPeek() == nil
		})
		settleFrames(tt)
	}
	sess := app.activeSess.Peek()
	sess.State = client.SessionWaitingSubagents
	app.setActiveSession(sess)
	app.draft.Set("follow-up while waiting")
	app.sendMessage()
	if app.draft.Peek() != "" {
		t.Fatalf("sendMessage should allow sending while SessionWaitingSubagents (matching Zeron): draft=%q", app.draft.Peek())
	}

	// sameLocationPath handles symlinked paths cleanly.
	realDir := t.TempDir()
	linkDir := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(realDir, linkDir); err == nil {
		if !sameLocationPath(realDir, linkDir) {
			t.Fatalf("sameLocationPath failed to match symlink %q -> %q", linkDir, realDir)
		}
	}
}

func rectsOverlap(a, b myui.Rect) bool {
	return a.X < b.X+b.W && a.X+a.W > b.X && a.Y < b.Y+b.H && a.Y+a.H > b.Y
}

func assertNoFloatingOwnedWrites(t *testing.T, tt *myui.Tester) {
	t.Helper()
	for _, w := range tt.OwnedWrites() {
		if strings.Contains(w, "transcript.go") || strings.Contains(w, "composer.go") || strings.Contains(w, "delegation.go") || strings.Contains(w, "state.go") ||
			strings.Contains(w, "composer_completion.go") || strings.Contains(w, "composer_cargo.go") || strings.Contains(w, "composer_tokens.go") || strings.Contains(w, "chat_mentions.go") ||
			strings.Contains(w, "panel_git.go") || strings.Contains(w, "panel_git_patch.go") {
			t.Fatalf("unexpected owned write in floating composer/transcript/git files: %s", w)
		}
	}
}

func settleFrames(tt *myui.Tester) {
	// Advance enough layout/afterFrame passes for Element.Size() watchers and transitions to settle.
	for range 6 {
		tt.Frame()
	}
}

// jumpPillLabel is what the jump-to-latest pill is called now, for tests that
// look for it while the active session runs or waits rather than rests.
func jumpPillLabel(a *App, short bool) string {
	_, label := a.jumpToLatestCopy(short)
	return label
}

func TestFloatingComposerOverlayDoesNotClipTranscriptAndPassesScrollThrough(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH, Theme: ThemeLight})
	parentSess := app.activeSess.Peek()
	parentSess.State = client.SessionRunning
	parentSess.ActiveTurnID = "turn-scroll"
	app.setActiveSession(parentSess)

	childSess := client.Session{
		ID:              "child-1",
		HostID:          parentSess.HostID,
		ParentSessionID: parentSess.ID,
		Title:           "子代理任务",
		Provider:        client.ProviderPi,
		State:           client.SessionRunning,
		UpdatedAt:       time.Now(),
	}
	byH := map[string][]client.Session{
		parentSess.HostID: {parentSess, childSess},
	}
	app.sessionsByH.Set(byH)

	rows := make([]*transcriptRow, 0, 28)
	for i := range 22 {
		rows = append(rows, newTranscriptRow(client.Item{
			ID:       fmt.Sprintf("msg-%02d", i),
			TurnID:   "turn-scroll",
			Kind:     client.ItemAssistantMessage,
			Markdown: fmt.Sprintf("Line block %02d\n\n```go\npackage example%02d\nfunc fn%02d() {}\n```", i, i, i),
		}))
	}
	// Place clickable subagent notice rows near the bottom so scrolling positions them inside
	// the opaque bottom fade band behind the footer bar.
	for i := range 4 {
		rows = append(rows, newTranscriptRow(client.Item{
			ID:        fmt.Sprintf("sub-%d", i),
			TurnID:    "turn-scroll",
			CreatedAt: time.Now().Add(-5 * time.Second),
			Kind:      client.ItemStatusNotice,
			Notice: &client.StatusNotice{
				ChildSessionID: childSess.ID,
				Title:          "子代理任务",
				Detail:         "running",
				Provider:       client.ProviderPi,
			},
		}))
	}
	app.setTranscriptRows(rows)

	tt := newUITester(t, app.View, 1160, 760)
	defer tt.Close()
	settleFrames(tt)

	if app.listEl == nil || !app.listEl.Valid() {
		t.Fatal("missing transcript list")
	}
	listRect := app.listEl.Bounds()
	pillRect, ok := tt.Find("子代理")
	if !ok {
		t.Fatal("missing subagent pill")
	}
	// 1. The transcript list must extend behind the floating composer & subagent pill to the pane bottom.
	if listRect.Y+listRect.H <= pillRect.Y+pillRect.H+40 {
		t.Fatalf("transcript list clipped above composer: list=%+v pill=%+v", listRect, pillRect)
	}
	if !app.listEl.AtEnd() {
		t.Fatal("expected list to start at end")
	}

	// 2. Scrolling over the open margin beside the collapsed Subagents pill passes through to the list.
	openMarginPt := myui.Point{X: pillRect.X - 80, Y: pillRect.Y + pillRect.H/2}
	tt.MoveTo(openMarginPt)
	tt.Scroll(openMarginPt, 0, -240)
	settleFrames(tt)
	if app.listEl.AtEnd() {
		t.Fatalf("wheel scroll beside collapsed subagent pill was blocked (pt=%+v)", openMarginPt)
	}

	// 3. Collapsed Subagents pill and Jump-to-latest pill must share the exact same height and vertical baseline,
	// and pair symmetrically centered around the transcript pane center with an 8pt gap (matching Zeron).
	// Advance past the 220ms horizontal pairing transition before asserting geometry.
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	pillRect, ok = tt.Find("子代理")
	if !ok {
		t.Fatal("missing subagent pill after scroll")
	}
	jumpRect, ok := tt.Find(jumpPillLabel(app, false))
	if !ok {
		t.Fatal("missing jump-to-latest pill after scrolling up")
	}
	if math.Abs(float64(pillRect.H-jumpRect.H)) > 0.5 || math.Abs(float64(pillRect.Y-jumpRect.Y)) > 0.5 {
		t.Fatalf("collapsed subagent pill and jump-to-latest pill misaligned: subagent=%+v jump=%+v", pillRect, jumpRect)
	}
	if rectsOverlap(pillRect, jumpRect) {
		t.Fatalf("wide desktop pills unexpectedly overlap: subagent=%+v jump=%+v", pillRect, jumpRect)
	}
	pairCenter := (jumpRect.X + pillRect.X + pillRect.W) / 2
	paneCenter := listRect.X + listRect.W/2
	if math.Abs(float64(pairCenter-paneCenter)) > 2.5 {
		t.Fatalf("paired floating pills not centered: pairCenter=%.1f paneCenter=%.1f jump=%+v sub=%+v", pairCenter, paneCenter, jumpRect, pillRect)
	}
	if gap := pillRect.X - (jumpRect.X + jumpRect.W); math.Abs(float64(gap-composerDockGap)) > 2.5 {
		t.Fatalf("paired floating pill gap = %.1f, want %.1f (jump=%+v sub=%+v)", gap, composerDockGap, jumpRect, pillRect)
	}

	// 4. Scrolling over the empty middle of the footer metadata bar forwards scroll to the transcript list.
	footerPt := myui.Point{X: pillRect.X + pillRect.W/2, Y: listRect.Y + listRect.H - 22}
	tt.MoveTo(footerPt)
	tt.Scroll(footerPt, 0, 600)
	settleFrames(tt)
	if !app.listEl.AtEnd() {
		t.Fatalf("wheel scroll over composer footer bar did not scroll transcript back to end (pt=%+v)", footerPt)
	}

	// 5. Clicking inside the 100% opaque bottom fade band must NOT leak through to hidden subagentLink rows.
	tt.Scroll(openMarginPt, 0, -110)
	settleFrames(tt)
	// Click across the opaque bottom strip (padding below footer and gap above footer) where hidden rows lie.
	for _, y := range []float32{listRect.Y + listRect.H - 6, listRect.Y + listRect.H - 36} {
		pt := myui.Point{X: pillRect.X + pillRect.W/2, Y: y}
		tt.ClickAt(pt)
		tt.Frame()
		if got := app.activeKey.Peek().SessionID; got != parentSess.ID {
			t.Fatalf("click at %+v inside opaque bottom band leaked to hidden subagent row (active session changed to %q)", pt, got)
		}
	}

	// 6. Switching to dark theme repaints cleanly without untracked reads or owned writes.
	app.themeMode.Set(ThemeDark)
	settleFrames(tt)

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestFloatingComposerNarrowAndStackedPillCollisionAvoidance(t *testing.T) {
	makeApp := func(withParent bool) *App {
		app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH, Theme: ThemeLight})
		sess := app.activeSess.Peek()
		sess.State = client.SessionRunning
		sess.ActiveTurnID = "turn-narrow"
		if withParent {
			sess.ParentSessionID = "parent-sess"
		}
		app.setActiveSession(sess)

		rows := make([]*transcriptRow, 0, 22)
		for i := range 20 {
			rows = append(rows, newTranscriptRow(client.Item{
				ID:       fmt.Sprintf("nmsg-%02d", i),
				TurnID:   "turn-narrow",
				Kind:     client.ItemAssistantMessage,
				Markdown: fmt.Sprintf("Narrow viewport message %02d\n\nDetails line for scrolling.", i),
			}))
		}
		rows = append(rows, newTranscriptRow(client.Item{
			ID:        "nsub-1",
			TurnID:    "turn-narrow",
			CreatedAt: time.Now().Add(-3 * time.Second),
			Kind:      client.ItemStatusNotice,
			Notice: &client.StatusNotice{
				ChildSessionID: "nchild-1",
				Title:          "子任务",
				Detail:         "running",
				Provider:       client.ProviderPi,
			},
		}))
		app.setTranscriptRows(rows)
		return app
	}

	cases := []struct {
		name       string
		w, h       float32
		withParent bool
		expectGap  float32
		expectWrap bool
	}{
		{name: "mobile_390", w: 390, h: 760, withParent: false, expectGap: composerMobilePillGap, expectWrap: false},
		{name: "mobile_390_wrapped_three_pills", w: 390, h: 760, withParent: true, expectGap: composerMobilePillGap, expectWrap: true},
		{name: "narrow_desktop_with_sidebar", w: 720, h: 760, withParent: false, expectGap: composerDockGap, expectWrap: false},
		{name: "ultra_narrow_tablet_same_row", w: 640, h: 760, withParent: false, expectGap: composerDockGap, expectWrap: false},
		{name: "wide_desktop_parent_and_subagent_same_row", w: 1160, h: 760, withParent: true, expectGap: composerDockGap, expectWrap: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := makeApp(tc.withParent)
			sess := app.activeSess.Peek()
			if tc.w < 640 {
				app.router.Replace(fmt.Sprintf("/session/%s/%s", sess.HostID, sess.ID))
			}
			tt := newUITester(t, app.View, tc.w, tc.h)
			defer tt.Close()
			settleFrames(tt)

			listRect := app.listEl.Bounds()
			tt.Scroll(myui.Point{X: listRect.X + listRect.W/2, Y: listRect.Y + listRect.H/2}, 0, -280)
			tt.Advance(300 * time.Millisecond)
			settleFrames(tt)

			if app.listEl.AtEnd() {
				t.Fatal("expected list to scroll away from end")
			}
			jumpRect, ok := tt.Find(jumpPillLabel(app, tc.w < 640))
			if !ok {
				t.Fatal("missing jump-to-latest pill")
			}
			subRect, ok := tt.Find("子代理")
			if !ok {
				t.Fatal("missing subagent pill")
			}
			if rectsOverlap(jumpRect, subRect) {
				t.Fatalf("jump-to-latest pill overlaps subagent pill: jump=%+v sub=%+v", jumpRect, subRect)
			}
			paneCenter := listRect.X + listRect.W/2
			if tc.withParent {
				parentRect, ok := tt.Find("返回主会话")
				if !ok {
					t.Fatal("missing parent conversation pill")
				}
				if rectsOverlap(jumpRect, parentRect) || rectsOverlap(parentRect, subRect) {
					t.Fatalf("parent conversation pill overlaps sibling pills: jump=%+v parent=%+v sub=%+v", jumpRect, parentRect, subRect)
				}
				if tc.expectWrap {
					// On 390px mobile with 3 pills, check all pills fit inside viewport without overlap.
					for _, rc := range []myui.Rect{jumpRect, parentRect, subRect} {
						if rc.X < 0 || rc.X+rc.W > tc.w+0.5 {
							t.Fatalf("pill overflows narrow viewport %.0f: rect=%+v", tc.w, rc)
						}
					}
				} else {
					if math.Abs(float64(jumpRect.Y-parentRect.Y)) > 1 || math.Abs(float64(parentRect.Y-subRect.Y)) > 1 {
						t.Fatalf("expected all 3 pills on same row on %s: jump=%+v parent=%+v sub=%+v", tc.name, jumpRect, parentRect, subRect)
					}
					rowCenter := (jumpRect.X + subRect.X + subRect.W) / 2
					if math.Abs(float64(rowCenter-paneCenter)) > 2.5 {
						t.Fatalf("3-pill row not centered on %s: rowCenter=%.1f paneCenter=%.1f", tc.name, rowCenter, paneCenter)
					}
					if gap1 := parentRect.X - (jumpRect.X + jumpRect.W); math.Abs(float64(gap1-tc.expectGap)) > 2.5 {
						t.Fatalf("jump->parent gap on %s = %.1f, want %.1f", tc.name, gap1, tc.expectGap)
					}
					if gap2 := subRect.X - (parentRect.X + parentRect.W); math.Abs(float64(gap2-tc.expectGap)) > 2.5 {
						t.Fatalf("parent->subagent gap on %s = %.1f, want %.1f", tc.name, gap2, tc.expectGap)
					}
				}
			} else {
				if math.Abs(float64(jumpRect.Y-subRect.Y)) > 1 {
					t.Fatalf("expected 2 pills on same row on %s: jump=%+v sub=%+v", tc.name, jumpRect, subRect)
				}
				pairCenter := (jumpRect.X + subRect.X + subRect.W) / 2
				if math.Abs(float64(pairCenter-paneCenter)) > 2.5 {
					t.Fatalf("paired pills not centered on %s: pairCenter=%.1f paneCenter=%.1f", tc.name, pairCenter, paneCenter)
				}
				if gap := subRect.X - (jumpRect.X + jumpRect.W); math.Abs(float64(gap-tc.expectGap)) > 2.5 {
					t.Fatalf("paired pill gap on %s = %.1f, want %.1f", tc.name, gap, tc.expectGap)
				}
			}
			// Jump-to-latest must be unobscured and clickable.
			if err := tt.Click(jumpPillLabel(app, tc.w < 640)); err != nil {
				t.Fatalf("click jump-to-latest failed: %v", err)
			}
			settleFrames(tt)
			if !app.listEl.AtEnd() {
				t.Fatal("clicking jump-to-latest did not return list to end")
			}
			if u := tt.Untracked(); len(u) > 0 {
				t.Fatalf("unexpected untracked reads: %v", u)
			}
			assertNoFloatingOwnedWrites(t, tt)
		})
	}
}

func TestFloatingComposerShortWindowAndExpandedDockKeepAtEndAlive(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH, Theme: ThemeLight})
	sess := app.activeSess.Peek()
	sess.State = client.SessionWaitingApproval
	sess.ActiveTurnID = "turn-short"
	app.setActiveSession(sess)
	app.draft.Set("line 1\nline 2\nline 3\nline 4\nline 5\nline 6")

	rows := make([]*transcriptRow, 0, 25)
	for i := range 20 {
		rows = append(rows, newTranscriptRow(client.Item{
			ID:       fmt.Sprintf("smsg-%02d", i),
			TurnID:   "turn-short",
			Kind:     client.ItemAssistantMessage,
			Markdown: fmt.Sprintf("Short window item %02d", i),
		}))
	}
	rows = append(rows, newTranscriptRow(client.Item{
		ID:     "appr-short",
		TurnID: "turn-short",
		Kind:   client.ItemApproval,
		Approval: &client.Approval{
			ID:        "appr-short",
			SessionID: sess.ID,
			HostID:    sess.HostID,
			ToolName:  "bash",
			Command:   "go test ./...",
			Reason:    "Run test suite",
			Risk:      client.RiskMedium,
			Decision:  client.ApprovalPending,
		},
	}))
	rows = append(rows, newTranscriptRow(client.Item{
		ID:        "ssub-1",
		TurnID:    "turn-short",
		CreatedAt: time.Now().Add(-2 * time.Second),
		Kind:      client.ItemStatusNotice,
		Notice: &client.StatusNotice{
			ChildSessionID: "schild-1",
			Title:          "审批子代理",
			Detail:         "awaiting_user",
			Provider:       client.ProviderPi,
		},
	}))
	app.setTranscriptRows(rows)

	// Simulate a short window / mobile viewport with soft keyboard where dockHeight > paneHeight.
	app.router.Replace(fmt.Sprintf("/session/%s/%s", sess.HostID, sess.ID))
	tt := newUITester(t, app.View, 390, 300)
	defer tt.Close()
	settleFrames(tt)

	if app.listEl == nil || !app.listEl.Valid() {
		t.Fatal("missing transcript list")
	}
	if !app.listEl.AtEnd() {
		t.Fatal("AtEnd collapsed to false on short viewport with tall dock + approval + multiline input")
	}

	// Scroll up and jump back to end to confirm clamped logical viewport remains positive and interactive
	// even when the dock exceeds the short viewport height.
	if !app.listEl.ScrollBy(-200) {
		t.Fatal("expected list ScrollBy to move on short viewport with clamped bottom padding")
	}
	settleFrames(tt)
	if app.listEl.AtEnd() {
		t.Fatal("expected list to scroll up on short viewport")
	}
	app.listEl.ScrollToEnd()
	settleFrames(tt)
	if !app.listEl.AtEnd() {
		t.Fatal("ScrollToEnd failed to restore AtEnd on short viewport")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestSubagentDockVisibilityMatchesZeron(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH, Theme: ThemeLight})
	sess := app.activeSess.Peek()
	sess.State = client.SessionIdle
	sess.ActiveTurnID = "turn-vis"
	app.setActiveSession(sess)

	done1 := newTranscriptRow(client.Item{
		ID: "done-1", TurnID: "turn-vis", CreatedAt: time.Now().Add(-30 * time.Second),
		Kind: client.ItemStatusNotice,
		Notice: &client.StatusNotice{
			ChildSessionID: "c-done-1", Title: "已完成任务一", Detail: "completed", Provider: client.ProviderPi,
		},
	})
	done2 := newTranscriptRow(client.Item{
		ID: "done-2", TurnID: "turn-vis", CreatedAt: time.Now().Add(-20 * time.Second),
		Kind: client.ItemStatusNotice,
		Notice: &client.StatusNotice{
			ChildSessionID: "c-done-2", Title: "失败任务二", Detail: "failed", Provider: client.ProviderCodex,
		},
	})
	app.setTranscriptRows([]*transcriptRow{done1, done2})

	tt := newUITester(t, app.View, 1160, 760)
	defer tt.Close()
	settleFrames(tt)

	// 1. When all subagents are already finished and tray is collapsed, Zeron hides the Subagents pill completely.
	if _, ok := tt.Find("子代理"); ok {
		t.Fatal("expected Subagents pill to be hidden when all subagents are finished")
	}

	// 2. Adding an active subagent shows the pill with active count (1, not total 3),
	// and folds the 2 finished subagents behind a collapsible "已完成 2" toggle when expanded.
	activeRow := newTranscriptRow(client.Item{
		ID: "run-1", TurnID: "turn-vis", CreatedAt: time.Now().Add(-5 * time.Second),
		Kind: client.ItemStatusNotice,
		Notice: &client.StatusNotice{
			ChildSessionID: "c-run-1", Title: "运行中任务", Detail: "running", Provider: client.ProviderPi,
		},
	})
	app.setTranscriptRows([]*transcriptRow{done1, done2, activeRow})
	settleFrames(tt)

	if _, ok := tt.Find("子代理"); !ok {
		t.Fatal("expected Subagents pill to appear while a subagent is running")
	}
	if err := tt.Click("子代理"); err != nil {
		t.Fatalf("expand subagent dock failed: %v", err)
	}
	for range 20 {
		tt.Frame()
	}
	if !tt.HasText("已完成 2") {
		t.Fatalf("expected folded finished-subagents toggle '已完成 2', texts=%v", tt.Texts())
	}
	if err := tt.Click("已完成 2"); err != nil {
		t.Fatalf("clicking finished toggle failed: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText("已完成任务一") {
		t.Fatal("expected finished subagent row to appear after expanding finished toggle")
	}

	// 3. When the last running subagent finishes while the tray is open, keep the tray open until collapsed;
	// collapsing it must immediately hide the Subagents pill.
	n := activeRow.notice.Peek()
	n.Detail = "completed"
	activeRow.notice.Set(n)
	settleFrames(tt)

	if _, ok := tt.Find("子代理"); !ok {
		t.Fatal("expected expanded Subagents tray to remain open after last active subagent finishes")
	}
	if err := tt.Click("子代理"); err != nil {
		t.Fatalf("collapse subagent dock failed: %v", err)
	}
	for range 20 {
		tt.Frame()
	}
	if _, ok := tt.Find("子代理"); ok {
		t.Fatal("expected Subagents pill to disappear immediately after collapsing when all subagents are finished")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestSubagentSessionsHiddenFromSidebarMobileAndPalette(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH, Theme: ThemeLight})
	parent := app.activeSess.Peek()
	parent.Title = "主会话任务"
	app.setActiveSession(parent)

	runningChild := client.Session{
		ID:              "child-hidden-run",
		HostID:          parent.HostID,
		ParentSessionID: parent.ID,
		Title:           "隐藏子代理运行中",
		Provider:        client.ProviderPi,
		State:           client.SessionRunning,
		UpdatedAt:       time.Now(),
	}
	doneChild := client.Session{
		ID:              "child-hidden-done",
		HostID:          parent.HostID,
		ParentSessionID: parent.ID,
		Title:           "隐藏子代理已完成",
		Provider:        client.ProviderCodex,
		State:           client.SessionIdle,
		UpdatedAt:       time.Now().Add(-time.Minute),
	}

	// Put child sessions first to also verify firstTopLevelSession skips them.
	all := []client.Session{runningChild, doneChild, parent}
	first, ok := firstTopLevelSession(all)
	if !ok || first.ID != parent.ID {
		t.Fatalf("firstTopLevelSession picked %+v (ok=%v), want parent %q", first, ok, parent.ID)
	}

	app.sessionsByH.Set(map[string][]client.Session{parent.HostID: all})
	app.setTranscriptRows(nil)

	// 1. Desktop sidebar must show only top-level sessions and never show child subagent sessions.
	tt := newUITester(t, app.View, 1200, 760)
	defer tt.Close()
	settleFrames(tt)

	if !tt.HasText("主会话任务") {
		t.Fatal("expected parent session in desktop sidebar")
	}
	if tt.HasText("隐藏子代理运行中") || tt.HasText("隐藏子代理已完成") {
		t.Fatalf("subagent session leaked into desktop sidebar: %v", tt.Texts())
	}
	// Parent session row displays active subagent count badge ("1").
	if !tt.HasText("1") {
		t.Fatalf("expected active subagent count badge on parent sidebar row, texts=%v", tt.Texts())
	}

	// Deleting a parent while viewing its child session must navigate away cleanly (not stay on orphaned child).
	mock := client.NewMockClient(client.MockOptions{})
	delApp := NewApp(mock, Options{Lang: LangZH, Theme: ThemeLight})
	delParent := delApp.activeSess.Peek()
	if ap := delApp.pendingApprovalPeek(); ap != nil && ap.approval != nil {
		delApp.resolveApproval(ap.approval.ID, true)
	}
	delChild := client.Session{
		ID:              "orphan-child",
		HostID:          delParent.HostID,
		ParentSessionID: delParent.ID,
		Title:           "已完成子会话",
		Provider:        client.ProviderPi,
		State:           client.SessionIdle,
	}
	delApp.setActiveSession(delChild)
	delApp.deleteSession(delParent.Key())
	if delApp.activeKey.Peek().SessionID == delChild.ID {
		t.Fatal("deleting parent session left active view stranded on orphaned child session")
	}

	// 2. Command/search palette must also hide subagent sessions.
	app.openSearchPalette()
	settleFrames(tt)
	if tt.HasText("隐藏子代理运行中") || tt.HasText("隐藏子代理已完成") {
		t.Fatalf("subagent session leaked into command palette: %v", tt.Texts())
	}
	app.paletteOpen.Set(false)
	tt.Frame()

	// 3. Mobile home feed must hide subagent sessions as well.
	app.router.Replace("/hosts")
	ttMobile := newUITester(t, app.View, 390, 760)
	defer ttMobile.Close()
	settleFrames(ttMobile)

	if !ttMobile.HasText("主会话任务") {
		t.Fatal("expected parent session in mobile home list")
	}
	if ttMobile.HasText("隐藏子代理运行中") || ttMobile.HasText("隐藏子代理已完成") {
		t.Fatalf("subagent session leaked into mobile home list: %v", ttMobile.Texts())
	}
}

func TestWaitingSubagentsComposerButtonAndCenteredJumpAndLoadEarlierRow(t *testing.T) {
	earlier := make([]client.Item, 0, 12)
	for i := range 12 {
		earlier = append(earlier, client.Item{
			ID:       fmt.Sprintf("older-%02d", i),
			TurnID:   "turn-older",
			Kind:     client.ItemAssistantMessage,
			Markdown: fmt.Sprintf("Older historical message %02d\n\nExtra line to occupy height.", i),
		})
	}
	hc := transcriptHistoryClient{Client: client.NewMockClient(client.MockOptions{}), earlier: earlier}
	app := NewApp(hc, Options{Lang: LangZH, Theme: ThemeLight})
	sess := app.activeSess.Peek()
	sess.State = client.SessionWaitingSubagents
	sess.ActiveTurnID = ""
	app.setActiveSession(sess)
	app.hasMoreItems.Set(true)

	rows := make([]*transcriptRow, 0, 20)
	for i := range 20 {
		rows = append(rows, newTranscriptRow(client.Item{
			ID:       fmt.Sprintf("wmsg-%02d", i),
			TurnID:   "turn-w",
			Kind:     client.ItemAssistantMessage,
			Markdown: fmt.Sprintf("Conversation message %02d with enough text to scroll.", i),
		}))
	}
	app.setTranscriptRows(rows)

	tt := newUITester(t, app.View, 1160, 760)
	defer tt.Close()
	settleFrames(tt)

	// 1. Waiting for subagents must NOT render "等待子代理" in transcript, and composer button must be Send (not Stop).
	if tt.HasText("等待子代理") {
		t.Fatal("transcript should not show '等待子代理' placeholder row")
	}
	if _, ok := tt.Find("停止"); ok {
		t.Fatal("composer button must be Send (not Stop) when session is only waiting on background subagents")
	}
	if _, ok := tt.Find("发送"); !ok {
		t.Fatal("expected Send button in composer while waiting on background subagents")
	}

	// 1b. While parent turn is actively running or awaiting approval, typing draft text MUST keep Stop clickable.
	sess.State = client.SessionRunning
	app.setActiveSession(sess)
	app.draft.Set("draft typed while running")
	settleFrames(tt)
	if _, ok := tt.Find("停止"); !ok {
		t.Fatal("Stop button disappeared when draft was non-empty during SessionRunning")
	}
	sess.State = client.SessionWaitingApproval
	app.setActiveSession(sess)
	settleFrames(tt)
	if _, ok := tt.Find("停止"); !ok {
		t.Fatal("Stop button disappeared when draft was non-empty during SessionWaitingApproval")
	}
	app.draft.Set("")
	sess.State = client.SessionWaitingSubagents
	app.setActiveSession(sess)
	settleFrames(tt)

	// 2. When no subagent pill is shown, scrolling up centers the jump-to-latest pill dead-center in the transcript pane.
	listRect := app.listEl.Bounds()
	tt.Scroll(myui.Point{X: listRect.X + listRect.W/2, Y: listRect.Y + listRect.H/2}, 0, -260)
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)

	jumpRect, ok := tt.Find(jumpPillLabel(app, false))
	if !ok {
		t.Fatal("missing centered jump-to-latest pill")
	}
	jumpCenter := jumpRect.X + jumpRect.W/2
	paneCenter := listRect.X + listRect.W/2
	if math.Abs(float64(jumpCenter-paneCenter)) > 2.5 {
		t.Fatalf("alone jump-to-latest pill not centered: jumpCenter=%.1f paneCenter=%.1f rect=%+v list=%+v", jumpCenter, paneCenter, jumpRect, listRect)
	}

	// 3. "加载更早消息" lives at the top of the transcript list, and clicking it keeps the previously first
	// visible real message ("Conversation message 00") anchored in view instead of jumping to "Older historical message 00".
	app.listEl.ScrollTo(0, s.Start)
	settleFrames(tt)
	loadRect, ok := tt.Find("加载更早消息")
	if !ok {
		t.Fatal("missing '加载更早消息' pill at top of transcript list")
	}
	if loadRect.Y < listRect.Y {
		t.Fatalf("'加载更早消息' rendered outside transcript list above top edge: load=%+v list=%+v", loadRect, listRect)
	}
	loadCenter := loadRect.X + loadRect.W/2
	if math.Abs(float64(loadCenter-paneCenter)) > 2.5 {
		t.Fatalf("'加载更早消息' pill not centered: loadCenter=%.1f paneCenter=%.1f", loadCenter, paneCenter)
	}
	if err := tt.Click("加载更早消息"); err != nil {
		t.Fatalf("clicking '加载更早消息' failed: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "earlier items prepended", func() bool {
		return !app.loadingEarlier.Peek() && !app.hasMoreItems.Peek()
	})
	settleFrames(tt)
	firstVisible, _ := app.listEl.Visible()
	if firstVisible < len(earlier)-1 {
		t.Fatalf("loading earlier items lost scroll anchor: firstVisible=%d (jumped into oldest prepended items, want around %d)", firstVisible, len(earlier))
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestSendMessageClearsViewportAndRisesPromptToTop(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	app := NewApp(mock, Options{Lang: LangZH, Theme: ThemeLight})
	if ap := app.pendingApprovalPeek(); ap != nil && ap.approval != nil {
		app.resolveApproval(ap.approval.ID, true)
	}
	sess := app.activeSess.Peek()
	sess.State = client.SessionIdle
	app.setActiveSession(sess)

	// 0. Stale-snapshot EventSessionReloaded race: a reload sampled before sendMessage() created the
	// new prompt must NOT consume pendingRiseKey or trigger rise on an older trailing user message.
	_, existingItems, _, err := mock.SessionDetail(sess.Key())
	if err != nil {
		t.Fatalf("SessionDetail: %v", err)
	}
	var prevUserID string
	for i := len(existingItems) - 1; i >= 0; i-- {
		if existingItems[i].Kind == client.ItemUserMessage {
			prevUserID = existingItems[i].ID
			break
		}
	}
	if prevUserID == "" {
		t.Fatal("expected mock session to contain an existing user message")
	}
	app.pendingRiseKey = sess.Key()
	app.pendingRisePrevUserID = prevUserID
	app.applyEvent(client.Event{
		Kind:      client.EventSessionReloaded,
		HostID:    sess.HostID,
		SessionID: sess.ID,
	})
	if app.pendingRiseKey != sess.Key() {
		t.Fatalf("stale EventSessionReloaded must not consume pendingRiseKey, got %q", app.pendingRiseKey)
	}
	if app.risenPromptID.Peek() != "" {
		t.Fatalf("stale EventSessionReloaded must not trigger rise on old user message, got %q", app.risenPromptID.Peek())
	}
	app.pendingRiseKey = client.SessionKey{}
	app.pendingRisePrevUserID = ""

	// Seed a long conversation so the viewport is completely filled with older messages.
	history := make([]*transcriptRow, 0, 20)
	for i := range 20 {
		history = append(history, newTranscriptRow(client.Item{
			ID:       fmt.Sprintf("hist-%02d", i),
			TurnID:   fmt.Sprintf("turn-%02d", i),
			Kind:     client.ItemAssistantMessage,
			Markdown: fmt.Sprintf("Earlier history message %02d\n\nSecond paragraph of older turn %02d.", i, i),
		}))
	}
	app.setTranscriptRows(history)

	tt := newUITester(t, app.View, 1160, 760)
	defer tt.Close()
	settleFrames(tt)

	listRect := app.listEl.Bounds()
	if !app.listEl.AtEnd() {
		t.Fatal("expected initial transcript at end")
	}

	// 1. Send a new user message in real Engine event order (SessionRunning BEFORE ItemUserMessage,
	// so pendingThinkRow is already mounted and measured before startRise runs).
	prompt1Text := "把这条消息滚到最顶部"
	app.pendingRiseKey = sess.Key()
	app.pendingRisePrevUserID = app.lastUserRowIDPeek()

	// Real Engine emits SessionRunning first (mounting pendingThinkRow), then ItemUserMessage.
	runningSess := sess
	runningSess.State = client.SessionRunning
	runningSess.ActiveTurnID = "turn-rise-1"
	app.applyEvent(client.Event{
		Kind:      client.EventSessionUpdated,
		HostID:    sess.HostID,
		SessionID: sess.ID,
		Session:   &runningSess,
	})
	settleFrames(tt)

	app.applyEvent(client.Event{
		Kind:      client.EventItemAdded,
		HostID:    sess.HostID,
		SessionID: sess.ID,
		Item: &client.Item{
			ID:       "user-rise-1",
			TurnID:   "turn-rise-1",
			Kind:     client.ItemUserMessage,
			Markdown: prompt1Text,
		},
	})
	// Mid-glide check (t = 100ms): rise glide is in flight; no spurious jump-to-latest pill or unseen counter.
	tt.Frame()
	tt.Frame()
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	// Every jump-to-latest pill copy ends in the action, so any of them shows these words.
	if tt.HasText("回到底部") {
		t.Fatal("spurious jump-to-latest pill shown mid-glide")
	}
	if app.unseenSinceScroll.Peek() != 0 {
		t.Fatalf("expected unseenSinceScroll==0 mid-glide, got %d", app.unseenSinceScroll.Peek())
	}

	// Complete the 280ms glide and settle.
	tt.Advance(350 * time.Millisecond)
	settleFrames(tt)

	prompt1Rect, ok := tt.Find(prompt1Text)
	if !ok {
		t.Fatalf("newly sent prompt %q not visible", prompt1Text)
	}
	// Row sits at listRect.Y + 12 (PaddingTop) and user bubble has 10pt top padding -> bubble Y ≈ listRect.Y + 22.
	wantBubbleY := listRect.Y + 12 + 10
	if math.Abs(float64(prompt1Rect.Y-wantBubbleY)) > 4 {
		t.Fatalf("sent prompt did not rise to top of viewport: got Y=%.1f want ≈%.1f (list=%+v prompt=%+v)", prompt1Rect.Y, wantBubbleY, listRect, prompt1Rect)
	}
	if !app.listEl.AtEnd() {
		t.Fatal("expected AtEnd()==true after rising sent prompt with pre-measured pendingThinkRow")
	}
	if tt.HasText("回到底部") {
		t.Fatal("spurious jump-to-latest pill shown right after sending message")
	}
	// Earlier history should have been swept above the viewport top edge.
	if oldRect, ok := tt.Find("Earlier history message 15"); ok && oldRect.Y+oldRect.H > listRect.Y+1 {
		t.Fatalf("earlier history still visible inside viewport after send: old=%+v list=%+v", oldRect, listRect)
	}

	// A one-frame jump disappears before a settled-layout assertion can see it.
	checkPinned := func(stage string, frames int) {
		t.Helper()
		for frame := range frames {
			tt.Advance(16 * time.Millisecond)
			pos, visible := tt.Find(prompt1Text)
			if !visible || math.Abs(float64(pos.Y-prompt1Rect.Y)) > 1 {
				t.Fatalf("%s frame %d: prompt y=%.1f want %.1f", stage, frame, pos.Y, prompt1Rect.Y)
			}
		}
	}

	thought := client.Item{ID: "thought-rise", Kind: client.ItemThinking, TurnID: runningSess.ActiveTurnID, Streaming: true, Markdown: "正在分析"}
	emitThought := func(kind client.EventKind) {
		app.applyEvent(client.Event{Kind: kind, HostID: sess.HostID, SessionID: sess.ID, ItemID: thought.ID, Item: &thought})
	}
	emitThought(client.EventItemAdded)
	checkPinned("first thought", 26)
	for range 16 {
		thought.Markdown += " 在检查代码输出时的文字换行。"
		emitThought(client.EventItemDelta)
		checkPinned("thinking", 18)
	}
	if !tt.HasText(app.strPeek().ShowMoreLines) {
		t.Fatal("long thought did not fold")
	}
	if err := tt.Click(app.strPeek().ShowMoreLines); err != nil {
		t.Fatal(err)
	}
	checkPinned("expand thought", 20)
	thought.Markdown += "\n这段文字在展开后继续输出。"
	emitThought(client.EventItemDelta)
	checkPinned("expanded thought", 20)
	for _, stage := range []string{"collapse group", "expand group"} {
		if err := tt.Click("思考了 1 次"); err != nil {
			t.Fatal(err)
		}
		checkPinned(stage, 22)
	}
	thought.Streaming = false
	emitThought(client.EventItemCompleted)
	// 2. As an assistant reply grows below the prompt, the runway shrinks by the same amount so
	// the sent prompt stays pinned at the top of the viewport without drifting.
	app.applyEvent(client.Event{
		Kind:      client.EventItemAdded,
		HostID:    sess.HostID,
		SessionID: sess.ID,
		Item: &client.Item{
			ID:        "asst-rise-1",
			TurnID:    "turn-rise-1",
			Kind:      client.ItemAssistantMessage,
			Markdown:  "Streaming reply paragraph 1.\n\nStreaming reply paragraph 2.\n\nStreaming reply paragraph 3.",
			Streaming: true,
		},
	})
	checkPinned("first text", 32)
	reply := app.rowByID["asst-rise-1"]
	initialHeight := reply.measuredH
	for range 25 {
		app.applyEvent(client.Event{
			Kind: client.EventItemDelta, HostID: sess.HostID, SessionID: sess.ID, ItemID: reply.id,
			Item: &client.Item{ID: reply.id, Kind: reply.kind, TurnID: reply.turnID, Streaming: true,
				Markdown: reply.text.Peek() + " 中文输出的一段文本。"},
		})
		checkPinned("wrap", 4)
	}
	if reply.measuredH <= initialHeight+40 {
		t.Fatal("stream did not wrap across multiple lines")
	}
	if !app.listEl.AtEnd() {
		t.Fatal("expected AtEnd()==true while short streaming reply fits in runway")
	}
	reply.done.Set(true)
	checkPinned("complete", 10)

	// 3. Sending another message inside a batched ctx.Post while scrolled UP reading older history
	// must flush List bindings before ScrollToEnd and land the second prompt at the very top with AtEnd()==true.
	idleSess := sess
	idleSess.State = client.SessionIdle
	idleSess.ActiveTurnID = ""
	app.applyEvent(client.Event{
		Kind:      client.EventSessionUpdated,
		HostID:    sess.HostID,
		SessionID: sess.ID,
		Session:   &idleSess,
	})
	tt.Scroll(myui.Point{X: listRect.X + listRect.W/2, Y: listRect.Y + listRect.H/2}, 0, -400)
	settleFrames(tt)
	if app.listEl.AtEnd() {
		t.Fatal("expected scroll up to leave end before sending second message")
	}

	prompt2Text := "从历史位置发送的第二条消息"
	app.ctx.Post(func() {
		app.pendingRiseKey = sess.Key()
		app.pendingRisePrevUserID = app.lastUserRowIDPeek()
		app.applyEvent(client.Event{
			Kind:      client.EventItemAdded,
			HostID:    sess.HostID,
			SessionID: sess.ID,
			Item: &client.Item{
				ID:       "user-rise-2",
				TurnID:   "turn-rise-2",
				Kind:     client.ItemUserMessage,
				Markdown: prompt2Text,
			},
		})
	})
	tt.Frame()
	// 3b. Verify an assistant reply arriving mid-glide (50ms after send) does NOT cancel the rise or mark unseen.
	tt.Advance(50 * time.Millisecond)
	app.applyEvent(client.Event{
		Kind:      client.EventItemAdded,
		HostID:    sess.HostID,
		SessionID: sess.ID,
		Item: &client.Item{
			ID:        "asst-rise-2",
			TurnID:    "turn-rise-2",
			Kind:      client.ItemAssistantMessage,
			Markdown:  "Fast immediate reply arriving mid-glide.",
			Streaming: true,
		},
	})
	settleFrames(tt)
	tt.Advance(500 * time.Millisecond)
	settleFrames(tt)

	prompt2Rect, ok := tt.Find(prompt2Text)
	if !ok {
		t.Fatalf("second sent prompt %q not visible", prompt2Text)
	}
	if math.Abs(float64(prompt2Rect.Y-wantBubbleY)) > 4 {
		t.Fatalf("second sent prompt did not rise to top from scrolled-up batched send: got Y=%.1f want ≈%.1f", prompt2Rect.Y, wantBubbleY)
	}
	if !app.listEl.AtEnd() {
		t.Fatal("expected AtEnd()==true after sending from scrolled-up state")
	}
	if app.unseenSinceScroll.Peek() != 0 {
		t.Fatalf("expected unseenSinceScroll==0 after mid-glide reply, got %d", app.unseenSinceScroll.Peek())
	}

	// 4. Once a completed turn fills >= 1 viewport height, risenPromptID auto-clears so idle sessions
	// don't keep an unnecessary 0-height runway state around.
	var longReply strings.Builder
	for i := range 24 {
		fmt.Fprintf(&longReply, "Long reply paragraph %02d with enough text to easily exceed one full viewport.\n\n", i)
	}
	app.applyEvent(client.Event{
		Kind:      client.EventItemCompleted,
		HostID:    sess.HostID,
		SessionID: sess.ID,
		ItemID:    "asst-rise-2",
		Item: &client.Item{
			ID:        "asst-rise-2",
			TurnID:    "turn-rise-2",
			Kind:      client.ItemAssistantMessage,
			Markdown:  longReply.String(),
			Streaming: false,
		},
	})
	app.applyEvent(client.Event{
		Kind:      client.EventSessionUpdated,
		HostID:    sess.HostID,
		SessionID: sess.ID,
		Session:   &idleSess,
	})
	settleFrames(tt)
	tt.Advance(500 * time.Millisecond)
	settleFrames(tt)
	if app.risenPromptID.Peek() != "" {
		t.Fatalf("expected risenPromptID auto-cleared after long reply filled viewport, got %q", app.risenPromptID.Peek())
	}

	// 5. Switching sessions clears any active rise runway; brand-new empty session's 1st message skips runway.
	app.clearActiveSession()
	if app.risenPromptID.Peek() != "" {
		t.Fatalf("expected risenPromptID cleared on session switch, got %q", app.risenPromptID.Peek())
	}
	app.setActiveSession(idleSess)
	app.setTranscriptRows(nil)
	settleFrames(tt)
	app.pendingRiseKey = idleSess.Key()
	app.pendingRisePrevUserID = ""
	app.applyEvent(client.Event{
		Kind:      client.EventItemAdded,
		HostID:    idleSess.HostID,
		SessionID: idleSess.ID,
		Item: &client.Item{
			ID:       "first-empty-user",
			TurnID:   "turn-first",
			Kind:     client.ItemUserMessage,
			Markdown: "First message in empty session",
		},
	})
	settleFrames(tt)
	if app.risenPromptID.Peek() != "" {
		t.Fatalf("expected no runway on first message of empty session, got %q", app.risenPromptID.Peek())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestMessageActionStripTimestampAndCopy(t *testing.T) {
	now := time.Date(2026, 12, 12, 16, 0, 0, 0, time.Local)
	sameYear := time.Date(2026, 12, 12, 15, 9, 0, 0, time.Local)
	prevYear := time.Date(2025, 12, 12, 15, 9, 0, 0, time.Local)

	if got := formatMessageTimestamp(sameYear, now, LangEN); got != "Dec 12, 3:09 PM" {
		t.Fatalf("EN same-year timestamp = %q, want %q", got, "Dec 12, 3:09 PM")
	}
	if got := formatMessageTimestamp(prevYear, now, LangEN); got != "Dec 12, 2025, 3:09 PM" {
		t.Fatalf("EN prev-year timestamp = %q, want %q", got, "Dec 12, 2025, 3:09 PM")
	}
	if got := formatMessageTimestamp(sameYear, now, LangZH); got != "12月12日 15:09" {
		t.Fatalf("ZH same-year timestamp = %q, want %q", got, "12月12日 15:09")
	}
	if got := formatMessageTimestamp(prevYear, now, LangZH); got != "2025年12月12日 15:09" {
		t.Fatalf("ZH prev-year timestamp = %q, want %q", got, "2025年12月12日 15:09")
	}
	if got := formatMessageTimestamp(time.Time{}, now, LangEN); got != "" {
		t.Fatalf("zero timestamp = %q, want empty", got)
	}

	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN, Theme: ThemeLight})
	sess := app.activeSess.Peek()
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "t-strip"
	app.setActiveSession(sess)

	msgTime := time.Date(time.Now().Year(), 12, 12, 15, 9, 0, 0, time.Local)
	wantStamp := formatMessageTimestamp(msgTime, time.Now(), LangEN)

	streamingRow := newTranscriptRow(client.Item{
		ID:        "asst-stream",
		TurnID:    "t-strip",
		Kind:      client.ItemAssistantMessage,
		Markdown:  "Still streaming response...",
		Streaming: true,
		CreatedAt: msgTime,
	})
	completedRow := newTranscriptRow(client.Item{
		ID:        "asst-done",
		TurnID:    "t-strip-done",
		Kind:      client.ItemAssistantMessage,
		Markdown:  "Completed assistant reply body to copy.",
		Streaming: false,
		CreatedAt: msgTime,
	})
	zeroTimeRow := newTranscriptRow(client.Item{
		ID:        "asst-zero-time",
		TurnID:    "t-strip-zero",
		Kind:      client.ItemAssistantMessage,
		Markdown:  "Message with zero timestamp.",
		Streaming: false,
	})
	userRow := newTranscriptRow(client.Item{
		ID:        "user-done",
		TurnID:    "t-strip",
		Kind:      client.ItemUserMessage,
		Markdown:  "User question text",
		CreatedAt: msgTime,
	})
	app.setTranscriptRows([]*transcriptRow{userRow, streamingRow, completedRow, zeroTimeRow})

	tt := newUITester(t, app.View, 1160, 760)
	defer tt.Close()
	settleFrames(tt)
	// Allow ByWord reveal to finish on completed rows.
	tt.Advance(500 * time.Millisecond)
	settleFrames(tt)

	// 1. Desktop hides timestamp & copy strip until hovered.
	if tt.HasText(wantStamp) {
		t.Fatalf("expected timestamp %q hidden before hover on desktop", wantStamp)
	}

	// 2. Hovering a streaming message keeps the action strip hidden.
	streamRect, ok := tt.Find("Still streaming response...")
	if !ok {
		t.Fatal("missing streaming assistant message")
	}
	tt.MoveTo(streamRect.Center())
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if tt.HasText(wantStamp) {
		t.Fatalf("timestamp %q should remain hidden while message is streaming", wantStamp)
	}

	// 2b. When a turn ends via SessionIdle (e.g. cancelled/failed turn without final ItemUpdated),
	// streaming assistant rows converge to done=true and reveal timestamp + Copy on hover.
	idleSess := sess
	idleSess.State = client.SessionIdle
	idleSess.ActiveTurnID = ""
	app.applyEvent(client.Event{
		Kind:      client.EventSessionUpdated,
		HostID:    sess.HostID,
		SessionID: sess.ID,
		Session:   &idleSess,
	})
	tt.Advance(500 * time.Millisecond)
	settleFrames(tt)
	if !streamingRow.done.Peek() {
		t.Fatal("expected streaming assistant row done=true after SessionIdle convergence")
	}
	if !tt.HasText(wantStamp) {
		t.Fatalf("expected timestamp %q on hovered cancelled/ended assistant row", wantStamp)
	}

	copyBtnBelow := func(anchor myui.Rect, label string) (myui.Rect, bool) {
		var best myui.Rect
		found := false
		for _, n := range tt.AccessAll() {
			if n.Name != label || n.Bounds.Y < anchor.Y {
				continue
			}
			if !found || n.Bounds.Y < best.Y {
				best = n.Bounds
				found = true
			}
		}
		return best, found
	}

	// 3. Hovering a completed assistant message reveals timestamp + Copy turn reply button; clicking copies full text
	// and resets its Copied feedback cleanly via ctx.After (virtual clock, no stray goroutine timer).
	doneRect, ok := tt.Find("Completed assistant reply body to copy.")
	if !ok {
		t.Fatal("missing completed assistant message")
	}
	tt.MoveTo(doneRect.Center())
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if !tt.HasText(wantStamp) {
		t.Fatalf("expected timestamp %q on hover of completed assistant message, texts=%v", wantStamp, tt.Texts())
	}
	doneCopyRect, ok := copyBtnBelow(doneRect, "Copy turn reply")
	if !ok {
		t.Fatal("missing Copy turn reply button under hovered completed assistant message")
	}
	tt.ClickAt(doneCopyRect.Center())
	settleFrames(tt)
	if got := tt.Clipboard(); got != "Completed assistant reply body to copy." {
		t.Fatalf("clipboard = %q, want completed assistant reply", got)
	}
	tt.Advance(1250 * time.Millisecond)
	settleFrames(tt)

	// 4. Hovering a user message reveals right-aligned timestamp + Copy message button; clicking copies user text.
	userRect, ok := tt.Find("User question text")
	if !ok {
		t.Fatal("missing user message")
	}
	tt.MoveTo(userRect.Center())
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	copyRect, ok := copyBtnBelow(userRect, "Copy message")
	if !ok {
		t.Fatal("missing Copy message button under hovered user message")
	}
	if copyRect.X < userRect.X {
		t.Fatalf("expected user message action strip right-aligned under bubble: copy=%+v user=%+v", copyRect, userRect)
	}
	tt.ClickAt(copyRect.Center())
	settleFrames(tt)
	if got := tt.Clipboard(); got != "User question text" {
		t.Fatalf("clipboard = %q, want user question text", got)
	}

	// 5. Hovering a zero-timestamp message still shows Copy turn reply button without rendering a timestamp.
	zeroRect, ok := tt.Find("Message with zero timestamp.")
	if !ok {
		t.Fatal("missing zero-timestamp assistant message")
	}
	tt.MoveTo(zeroRect.Center())
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if _, ok := copyBtnBelow(zeroRect, "Copy turn reply"); !ok {
		t.Fatal("missing Copy turn reply button on zero-timestamp message")
	}

	// 6. Tablet / iPadOS width (760pt -> layoutTablet) always shows action strip without requiring hover.
	tt.Resize(760, 900)
	tt.MoveTo(myui.Point{X: 2, Y: 2})
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if !tt.HasText(wantStamp) {
		t.Fatalf("expected timestamp %q always visible in tablet layout without hover", wantStamp)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestAssistantFooterOnlyAtTurnEndAndSelectionQuote(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH, Theme: ThemeLight})
	sess := app.activeSess.Peek()
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "turn-multi"
	app.setActiveSession(sess)

	now := time.Now()
	t1 := time.Date(now.Year(), 12, 12, 14, 10, 0, 0, time.Local)
	t2 := t1.Add(30 * time.Second)
	t3 := t1.Add(65 * time.Second)
	tSingle := t1.Add(-5 * time.Minute)
	stamp1 := formatMessageTimestamp(t1, now, LangZH)
	stamp2 := formatMessageTimestamp(t2, now, LangZH)
	stamp3 := formatMessageTimestamp(t3, now, LangZH)
	stampSingle := formatMessageTimestamp(tSingle, now, LangZH)

	rows := []*transcriptRow{
		newTranscriptRow(client.Item{ID: "u-single", TurnID: "turn-single", Kind: client.ItemUserMessage, Markdown: "单段提问", CreatedAt: tSingle}),
		newTranscriptRow(client.Item{ID: "a-single", TurnID: "turn-single", Kind: client.ItemAssistantMessage, Markdown: "单段最终回复内容。", CreatedAt: tSingle}),
		newTranscriptRow(client.Item{ID: "u-multi", TurnID: "turn-multi", Kind: client.ItemUserMessage, Markdown: "排查测试并修复", CreatedAt: t1}),
		newTranscriptRow(client.Item{ID: "think-1", TurnID: "turn-multi", Kind: client.ItemThinking, Markdown: "内部推理内容不应被复制", CreatedAt: t1}),
		newTranscriptRow(client.Item{ID: "a-mid-1", TurnID: "turn-multi", Kind: client.ItemAssistantMessage, Markdown: "第一段中间进度：先检查构建脚本与依赖。", CreatedAt: t1}),
		newTranscriptRow(client.Item{ID: "tool-1", TurnID: "turn-multi", Kind: client.ItemToolCall, Tool: &client.ToolCall{Name: "Bash", Command: "go test ./internal/ui", Status: client.ToolDone}, CreatedAt: t2}),
		newTranscriptRow(client.Item{ID: "ap-1", TurnID: "turn-multi", Kind: client.ItemApproval, Approval: &client.Approval{ID: "ap-1", ToolName: "Bash", Command: "rm -rf /tmp/x", Decision: client.ApprovalApproved}, CreatedAt: t2}),
		newTranscriptRow(client.Item{ID: "a-mid-2", TurnID: "turn-multi", Kind: client.ItemAssistantMessage, Markdown: "第二段中间进度：测试定位完毕，正在验证修复。\n\n- 已核对用例", CreatedAt: t2}),
		newTranscriptRow(client.Item{ID: "a-final", TurnID: "turn-multi", Kind: client.ItemAssistantMessage, Markdown: "最终答复：所有单元测试均已通过。", CreatedAt: t3}),
	}
	app.setTranscriptRows(rows)

	tt := newUITester(t, app.View, 1160, 820)
	defer tt.Close()
	settleFrames(tt)
	tt.Advance(500 * time.Millisecond)
	settleFrames(tt)

	buttonsNamed := func(name string) []myui.AccessInfo {
		var out []myui.AccessInfo
		for _, n := range tt.AccessAll() {
			if n.Role == myui.RoleButton && n.Name == name {
				out = append(out, n)
			}
		}
		return out
	}

	// While turn-multi is still active, none of its assistant messages mount a footer.
	// User messages keep CopyMessage ("复制消息"); the single finished assistant turn mounts CopyTurnReply ("复制本轮回复").
	if got := len(buttonsNamed(app.strPeek().CopyMessage)); got != 2 {
		t.Fatalf("while turn-multi active, user copy button count = %d, want 2", got)
	}
	if got := len(buttonsNamed(app.strPeek().CopyTurnReply)); got != 1 {
		t.Fatalf("while turn-multi active, assistant turn copy button count = %d, want 1 (finished single turn)", got)
	}
	for _, midText := range []string{"第一段中间进度：先检查构建脚本与依赖。", "第二段中间进度：测试定位完毕，正在验证修复。", "最终答复：所有单元测试均已通过。"} {
		r, ok := tt.Find(midText)
		if !ok {
			t.Fatalf("missing %q", midText)
		}
		tt.MoveTo(r.Center())
		tt.Advance(200 * time.Millisecond)
		settleFrames(tt)
		if tt.HasText(stamp1) || tt.HasText(stamp2) || tt.HasText(stamp3) {
			t.Fatalf("active turn assistant reply %q must not reveal timestamp", midText)
		}
	}

	// Finish turn-multi: only the final assistant reply gains timestamp + CopyTurnReply.
	idleSess := sess
	idleSess.State = client.SessionIdle
	idleSess.ActiveTurnID = ""
	app.setActiveSession(idleSess)
	tt.Advance(500 * time.Millisecond)
	settleFrames(tt)

	if got := len(buttonsNamed(app.strPeek().CopyMessage)); got != 2 {
		t.Fatalf("after turn-multi ends, user copy button count = %d, want 2", got)
	}
	if got := len(buttonsNamed(app.strPeek().CopyTurnReply)); got != 2 {
		t.Fatalf("after turn-multi ends, assistant turn copy button count = %d, want 2 (2 turn-end assistant replies)", got)
	}
	if _, ok := tt.Find("引用回复"); ok {
		t.Fatal("whole-reply 引用回复 button must not be rendered")
	}

	// Hovering either intermediate progress paragraph shows no timestamp or action bar.
	for _, tc := range []struct {
		text  string
		stamp string
	}{
		{"第一段中间进度：先检查构建脚本与依赖。", stamp1},
		{"第二段中间进度：测试定位完毕，正在验证修复。", stamp2},
	} {
		r, ok := tt.Find(tc.text)
		if !ok {
			t.Fatalf("missing intermediate reply %q", tc.text)
		}
		tt.MoveTo(r.Center())
		tt.Advance(200 * time.Millisecond)
		settleFrames(tt)
		if tt.HasText(tc.stamp) {
			t.Fatalf("hovering intermediate reply %q must not show timestamp %q", tc.text, tc.stamp)
		}
	}

	// Hovering the final reply reveals its timestamp and CopyTurnReply copies all visible
	// assistant paragraphs in turn-multi in display order (excluding thinking, tool, approval, and other turns).
	finalRect, ok := tt.Find("最终答复：所有单元测试均已通过。")
	if !ok {
		t.Fatal("missing final reply")
	}
	tt.MoveTo(finalRect.Center())
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if !tt.HasText(stamp3) {
		t.Fatalf("expected final reply timestamp %q on hover, texts=%v", stamp3, tt.Texts())
	}
	var finalCopy myui.Rect
	foundFinalCopy := false
	for _, b := range buttonsNamed(app.strPeek().CopyTurnReply) {
		if b.Bounds.Y >= finalRect.Y {
			finalCopy = b.Bounds
			foundFinalCopy = true
			break
		}
	}
	if !foundFinalCopy {
		t.Fatal("missing CopyTurnReply button under final reply")
	}
	tt.ClickAt(finalCopy.Center())
	settleFrames(tt)
	wantTurnMulti := "第一段中间进度：先检查构建脚本与依赖。\n\n第二段中间进度：测试定位完毕，正在验证修复。\n\n- 已核对用例\n\n最终答复：所有单元测试均已通过。"
	if got := tt.Clipboard(); got != wantTurnMulti {
		t.Fatalf("clipboard = %q, want full turn reply %q", got, wantTurnMulti)
	}

	// Single-message finished turn displays its footer on hover and copies only that turn.
	singleRect, ok := tt.Find("单段最终回复内容。")
	if !ok {
		t.Fatal("missing single-message reply")
	}
	tt.MoveTo(singleRect.Center())
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if !tt.HasText(stampSingle) {
		t.Fatalf("expected single-message reply timestamp %q on hover", stampSingle)
	}
	var singleCopy myui.Rect
	foundSingleCopy := false
	for _, b := range buttonsNamed(app.strPeek().CopyTurnReply) {
		if b.Bounds.Y >= singleRect.Y && b.Bounds.Y < finalRect.Y {
			singleCopy = b.Bounds
			foundSingleCopy = true
			break
		}
	}
	if !foundSingleCopy {
		t.Fatal("missing CopyTurnReply button under single-message reply")
	}
	tt.ClickAt(singleCopy.Center())
	settleFrames(tt)
	if got := tt.Clipboard(); got != "单段最终回复内容。" {
		t.Fatalf("single-turn clipboard = %q, want %q", got, "单段最终回复内容。")
	}

	// User message copy button still copies only that user message.
	userMultiRect, ok := tt.Find("排查测试并修复")
	if !ok {
		t.Fatal("missing user message")
	}
	tt.MoveTo(userMultiRect.Center())
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	var userCopy myui.Rect
	foundUserCopy := false
	for _, b := range buttonsNamed(app.strPeek().CopyMessage) {
		if b.Bounds.Y >= userMultiRect.Y {
			userCopy = b.Bounds
			foundUserCopy = true
			break
		}
	}
	if !foundUserCopy {
		t.Fatal("missing CopyMessage button under user message")
	}
	tt.ClickAt(userCopy.Center())
	settleFrames(tt)
	if got := tt.Clipboard(); got != "排查测试并修复" {
		t.Fatalf("user clipboard = %q, want %q", got, "排查测试并修复")
	}

	// Text selection quoting still works on intermediate progress paragraphs (#104).
	dragSelectParagraph(t, tt, "第一段中间进度：先检查构建脚本与依赖。")
	waitForUI(t, tt, 2*time.Second, "selection quote popover on intermediate reply", func() bool {
		return tt.HasText("引用") && tt.HasText("回复")
	})
	if err := tt.Click("引用"); err != nil {
		t.Fatalf("click 引用: %v", err)
	}
	settleFrames(tt)
	qs := app.compose.quotes.Peek()
	if len(qs) != 1 || qs[0].sourceRow != "a-mid-1" || strings.TrimSpace(qs[0].text) == "" {
		t.Fatalf("expected partial selection quote from intermediate row a-mid-1, got %+v", qs)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestTurnTimingDisplayAndLayout(t *testing.T) {
	created := time.Date(2026, 12, 12, 14, 29, 47, 0, time.Local)
	completed := created.Add(2*time.Minute + 13*time.Second) // 14:32:00
	timing := func(state protocol.TurnState) client.TurnTiming {
		return client.TurnTiming{State: state, CreatedAt: created, CompletedAt: completed}
	}
	// The clock alone on the turn's own day; the date joins once the day has passed,
	// with the year in front when it differs from the viewer's.
	sameDay := time.Date(2026, 12, 12, 16, 0, 0, 0, time.Local)
	nextDay := time.Date(2026, 12, 13, 9, 0, 0, 0, time.Local)
	nextYear := time.Date(2027, 1, 1, 9, 0, 0, 0, time.Local)

	for _, tc := range []struct {
		state  protocol.TurnState
		now    time.Time
		zh, en string
	}{
		{protocol.TurnCompleted, sameDay, "2分13秒 · 完成于 14:32", "2m 13s · finished at 2:32 PM"},
		{protocol.TurnCompleted, nextDay, "2分13秒 · 完成于 12月12日 14:32", "2m 13s · finished at Dec 12, 2:32 PM"},
		{protocol.TurnCompleted, nextYear, "2分13秒 · 完成于 2026年12月12日 14:32", "2m 13s · finished at Dec 12, 2026, 2:32 PM"},
		{protocol.TurnCancelled, sameDay, "2分13秒 · 取消于 14:32", "2m 13s · cancelled at 2:32 PM"},
		{protocol.TurnCancelled, nextDay, "2分13秒 · 取消于 12月12日 14:32", "2m 13s · cancelled at Dec 12, 2:32 PM"},
		{protocol.TurnFailed, sameDay, "2分13秒 · 失败于 14:32", "2m 13s · failed at 2:32 PM"},
		{protocol.TurnFailed, nextDay, "2分13秒 · 失败于 12月12日 14:32", "2m 13s · failed at Dec 12, 2:32 PM"},
		{protocol.TurnInterrupted, sameDay, "2分13秒 · 中断于 14:32", "2m 13s · interrupted at 2:32 PM"},
		{protocol.TurnInterrupted, nextYear, "2分13秒 · 中断于 2026年12月12日 14:32", "2m 13s · interrupted at Dec 12, 2026, 2:32 PM"},
	} {
		if got := formatTurnTiming(timing(tc.state), tc.now, LangZH); got != tc.zh {
			t.Errorf("ZH timing (%v, now %s) = %q, want %q", tc.state, tc.now.Format("2006-01-02"), got, tc.zh)
		}
		if got := formatTurnTiming(timing(tc.state), tc.now, LangEN); got != tc.en {
			t.Errorf("EN timing (%v, now %s) = %q, want %q", tc.state, tc.now.Format("2006-01-02"), got, tc.en)
		}
	}

	// Build a multi-turn session:
	// - turn-done: 2 assistant replies (only the final assistant reply should show timing)
	// - turn-cancel: cancelled turn with partial assistant reply
	// - turn-fail: failed turn with no assistant reply (only status notice)
	// - turn-active: currently running turn (must NOT show finish time)
	now := time.Now()
	doneStart := time.Date(now.Year(), 12, 12, 14, 29, 47, 0, time.Local)
	doneEnd := doneStart.Add(2*time.Minute + 13*time.Second)
	cancelStart := doneEnd.Add(1 * time.Minute)
	cancelEnd := cancelStart.Add(42 * time.Second)
	failStart := cancelEnd.Add(1 * time.Minute)
	failEnd := failStart.Add(19 * time.Second)

	wantDoneEN := formatTurnTiming(client.TurnTiming{State: protocol.TurnCompleted, CreatedAt: doneStart, CompletedAt: doneEnd}, now, LangEN)
	wantCancelEN := formatTurnTiming(client.TurnTiming{State: protocol.TurnCancelled, CreatedAt: cancelStart, CompletedAt: cancelEnd}, now, LangEN)
	wantFailEN := formatTurnTiming(client.TurnTiming{State: protocol.TurnFailed, CreatedAt: failStart, CompletedAt: failEnd}, now, LangEN)
	wantStampEN := formatMessageTimestamp(doneEnd, now, LangEN)

	makeRows := func() []*transcriptRow {
		return []*transcriptRow{
			newTranscriptRow(client.Item{ID: "u1", TurnID: "turn-done", Kind: client.ItemUserMessage, Markdown: "First question", CreatedAt: doneStart}),
			newTranscriptRow(client.Item{ID: "a1-first", TurnID: "turn-done", Kind: client.ItemAssistantMessage, Markdown: "Intermediate assistant note", CreatedAt: doneStart.Add(10 * time.Second)}),
			newTranscriptRow(client.Item{ID: "a1-final", TurnID: "turn-done", Kind: client.ItemAssistantMessage, Markdown: "Final completed answer", CreatedAt: doneEnd}),
			newTranscriptRow(client.Item{ID: "u2", TurnID: "turn-cancel", Kind: client.ItemUserMessage, Markdown: "Second question", CreatedAt: cancelStart}),
			newTranscriptRow(client.Item{ID: "a2-cancel", TurnID: "turn-cancel", Kind: client.ItemAssistantMessage, Markdown: "Partial cancelled reply", CreatedAt: cancelEnd}),
			newTranscriptRow(client.Item{ID: "n2-cancel", TurnID: "turn-cancel", Kind: client.ItemStatusNotice, Notice: &client.StatusNotice{Title: "Turn cancelled", Detail: "Stopped by user"}, CreatedAt: cancelEnd}),
			newTranscriptRow(client.Item{ID: "u3", TurnID: "turn-fail", Kind: client.ItemUserMessage, Markdown: "Third question", CreatedAt: failStart}),
			newTranscriptRow(client.Item{ID: "n3-fail", TurnID: "turn-fail", Kind: client.ItemStatusNotice, Notice: &client.StatusNotice{Title: "Turn failed", Detail: "Provider exited", IsError: true}, CreatedAt: failEnd}),
			newTranscriptRow(client.Item{ID: "u4", TurnID: "turn-active", Kind: client.ItemUserMessage, Markdown: "Active question", CreatedAt: failEnd.Add(5 * time.Second)}),
		}
	}

	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN, Theme: ThemeLight})
	sess := app.activeSess.Peek()
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "turn-active"
	sess.TurnTimings = map[string]client.TurnTiming{
		"turn-done":   {State: protocol.TurnCompleted, CreatedAt: doneStart, CompletedAt: doneEnd},
		"turn-cancel": {State: protocol.TurnCancelled, CreatedAt: cancelStart, CompletedAt: cancelEnd},
		"turn-fail":   {State: protocol.TurnFailed, CreatedAt: failStart, CompletedAt: failEnd},
		// Guard: even if stale timing existed for the active turn, running turn must hide finish time.
		"turn-active": {State: protocol.TurnCompleted, CreatedAt: failEnd, CompletedAt: failEnd.Add(10 * time.Second)},
	}
	app.setActiveSession(sess)
	app.setTranscriptRows(makeRows())

	tt := newUITester(t, func() { app.transcriptPane(layoutDesktop) }, 960, 1200)
	defer tt.Close()
	settleFrames(tt)
	tt.Advance(500 * time.Millisecond)
	settleFrames(tt)

	// 1. Finished turns show timing immediately (even without hover), including cancelled and failed turns.
	for _, want := range []string{wantDoneEN, wantCancelEN, wantFailEN} {
		if !tt.HasText(want) {
			t.Fatalf("expected finished turn timing %q in transcript, texts=%v", want, tt.Texts())
		}
	}
	// Verify turn-done timing appears only once (on the final assistant reply, not on a1-first).
	doneCount := 0
	for _, txt := range tt.Texts() {
		if txt == wantDoneEN {
			doneCount++
		}
	}
	if doneCount != 1 {
		t.Fatalf("expected %q exactly once on final assistant reply, got %d", wantDoneEN, doneCount)
	}
	// Active turn shows live progress elapsed ("0s") and does NOT show a finish time.
	activeFinish := formatTurnTiming(sess.TurnTimings["turn-active"], now, LangEN)
	if tt.HasText(activeFinish) {
		t.Fatalf("active running turn must not display finish time %q", activeFinish)
	}
	if !tt.HasText("0s") {
		t.Fatalf("expected live turn progress elapsed while running, texts=%v", tt.Texts())
	}

	// 2. Hovering the final completed assistant message keeps the turn timing as the lane's only
	// absolute time: its own timestamp, the same minute, is not repeated after it, and Copy remains.
	finalRect, ok := tt.Find("Final completed answer")
	if !ok {
		t.Fatal("missing final completed assistant message")
	}
	tt.MoveTo(finalRect.Center())
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if !tt.HasExactText(wantDoneEN) {
		t.Fatalf("expected turn timing %q on hover, texts=%v", wantDoneEN, tt.Texts())
	}
	if tt.HasExactText(wantStampEN) {
		t.Fatalf("final reply repeated its timestamp %q beside the turn timing, texts=%v", wantStampEN, tt.Texts())
	}
	clock := doneEnd.Format("3:04 PM")
	clocks := 0
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, clock) {
			clocks++
		}
	}
	if clocks != 1 {
		t.Fatalf("expected the %s clock once on the hovered final reply, got %d: %v", clock, clocks, tt.Texts())
	}
	if _, ok := tt.Find(app.strPeek().CopyTurnReply); !ok {
		t.Fatalf("missing Copy turn reply button on the final reply with turn timing, texts=%v", tt.Texts())
	}

	// 3. Narrow mobile and dark theme checks on the longest line (a turn from an earlier year):
	// single line, no overflow beyond viewport bounds, and no second time after the finish time.
	for _, tc := range []struct {
		name  string
		lang  Lang
		theme ThemeMode
		w, h  float32
	}{
		{name: "mobile-390-zh-light", lang: LangZH, theme: ThemeLight, w: 390, h: 1200},
		{name: "mobile-320-en-dark", lang: LangEN, theme: ThemeDark, w: 320, h: 1200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pastStart := time.Date(time.Now().Year()-1, 12, 12, 14, 29, 47, 0, time.Local)
			pastEnd := pastStart.Add(2*time.Minute + 13*time.Second)
			mApp := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: tc.lang, Theme: tc.theme})
			ms := mApp.activeSess.Peek()
			ms.State = client.SessionIdle
			ms.ActiveTurnID = ""
			ms.TurnTimings = map[string]client.TurnTiming{
				"turn-done": {State: protocol.TurnCompleted, CreatedAt: pastStart, CompletedAt: pastEnd},
			}
			mApp.setActiveSession(ms)
			mApp.setTranscriptRows([]*transcriptRow{
				newTranscriptRow(client.Item{ID: "u1", TurnID: "turn-done", Kind: client.ItemUserMessage, Markdown: "Question", CreatedAt: pastStart}),
				newTranscriptRow(client.Item{ID: "a1", TurnID: "turn-done", Kind: client.ItemAssistantMessage, Markdown: "Completed reply", CreatedAt: pastEnd}),
			})
			mtt := newUITester(t, func() { mApp.transcriptPane(layoutMobile) }, tc.w, tc.h)
			defer mtt.Close()
			settleFrames(mtt)
			mtt.Advance(500 * time.Millisecond)
			settleFrames(mtt)

			wantTiming := formatTurnTiming(ms.TurnTimings["turn-done"], time.Now(), tc.lang)
			timingRect, ok := mtt.Find(wantTiming)
			if !ok {
				t.Fatalf("missing turn timing %q in %s, texts=%v", wantTiming, tc.name, mtt.Texts())
			}
			if timingRect.X < 0 || timingRect.X+timingRect.W > tc.w+0.5 {
				t.Fatalf("turn timing overflowed viewport %.0f: rect=%+v", tc.w, timingRect)
			}
			if timingRect.H > 24 {
				t.Fatalf("turn timing wrapped onto multiple lines: rect=%+v", timingRect)
			}
			if mtt.HasExactText(formatMessageTimestamp(pastEnd, time.Now(), tc.lang)) {
				t.Fatalf("final reply repeated its timestamp beside turn timing in %s, texts=%v", tc.name, mtt.Texts())
			}
			copyRect, ok := mtt.Find(mApp.strPeek().CopyTurnReply)
			if !ok {
				t.Fatalf("missing copy turn reply button in %s", tc.name)
			}
			if copyRect.X+copyRect.W > tc.w+0.5 {
				t.Fatalf("copy button overflowed viewport %.0f: rect=%+v", tc.w, copyRect)
			}
			if u := mtt.Untracked(); len(u) > 0 {
				t.Fatalf("unexpected untracked reads in %s: %v", tc.name, u)
			}
			assertNoFloatingOwnedWrites(t, mtt)
		})
	}

	// 4. End-to-end MockClient turn completion & cancellation via live events.
	t.Run("mock-live-complete-and-cancel", func(t *testing.T) {
		hasSubstr := func(tester *myui.Tester, sub string) bool {
			for _, txt := range tester.Texts() {
				if strings.Contains(txt, sub) {
					return true
				}
			}
			return false
		}
		mc := client.NewMockClient(client.MockOptions{StreamInterval: 10 * time.Millisecond})
		mApp := NewApp(mc, Options{Lang: LangEN, Theme: ThemeLight})
		mtt := newUITester(t, mApp.View, 1160, 760)
		defer mtt.Close()
		settleFrames(mtt)

		// Open the completed Codex mock session: its seeded 2m 13s turn timing should be visible immediately.
		selectSessionAndWait(t, mtt, mApp, client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}, false)
		mtt.Advance(500 * time.Millisecond)
		settleFrames(mtt)
		if !hasSubstr(mtt, "2m 13s · finished at ") {
			t.Fatalf("expected seeded 2m 13s turn timing on sess-codex-stream, texts=%v", mtt.Texts())
		}

		// Start a new turn: once completed, finish time appears on its reply.
		key := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
		if err := mc.SendMessage(context.Background(), key, "Live timing check", client.SendOptions{}); err != nil {
			t.Fatalf("SendMessage: %v", err)
		}
		waitForUI(t, mtt, 2*time.Second, "mock turn completes", func() bool {
			return mApp.activeSess.Peek().State == client.SessionIdle && len(mApp.activeSess.Peek().TurnTimings) >= 2
		})
		mtt.Advance(600 * time.Millisecond)
		settleFrames(mtt)
		if !hasSubstr(mtt, " · finished at ") {
			t.Fatalf("expected completed live mock turn timing, texts=%v", mtt.Texts())
		}

		// Start another turn and cancel mid-stream: cancelled timing must appear.
		if err := mc.SendMessage(context.Background(), key, "Cancel timing check", client.SendOptions{}); err != nil {
			t.Fatalf("SendMessage cancel: %v", err)
		}
		waitForUI(t, mtt, 2*time.Second, "mock turn enters running state", func() bool {
			return mApp.activeSess.Peek().State == client.SessionRunning && mApp.activeSess.Peek().ActiveTurnID != ""
		})
		if err := mc.CancelTurn(context.Background(), key); err != nil {
			t.Fatalf("CancelTurn: %v", err)
		}
		waitForUI(t, mtt, 2*time.Second, "mock turn cancels with timing", func() bool {
			s := mApp.activeSess.Peek()
			if s.State != client.SessionIdle {
				return false
			}
			for _, tm := range s.TurnTimings {
				if tm.State == protocol.TurnCancelled {
					return true
				}
			}
			return false
		})
		mtt.Advance(600 * time.Millisecond)
		settleFrames(mtt)
		if !hasSubstr(mtt, " · cancelled at ") {
			t.Fatalf("expected cancelled mock turn timing, texts=%v", mtt.Texts())
		}
		if u := mtt.Untracked(); len(u) > 0 {
			t.Fatalf("unexpected untracked reads: %v", u)
		}
		assertNoFloatingOwnedWrites(t, mtt)
	})

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestPerProviderPermissionModesAndDowngradeInComposer(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{InstantStreaming: true}), Options{Lang: LangZH, Theme: ThemeLight})
	const windowHeight = 820
	tt := newUITester(t, app.View, 1180, windowHeight)
	defer tt.Close()
	settleFrames(tt)

	// Start a fresh draft on local-mac so provider switching is clean.
	app.createSession("local-mac", "ws-shoal", false)
	settleFrames(tt)

	// 1. Codex exposes all 4 T3 modes (需审批 / 自动接受编辑 / 自动 / 完全访问).
	app.provider.Set(string(client.ProviderCodex))
	app.model.Set("gpt-5.4")
	app.permission.Set(string(client.PermAuto))
	app.permMenuOpen.Set(true)
	settleFrames(tt)
	for _, want := range []string{"需审批", "自动接受编辑", "自动", "完全访问"} {
		if !tt.HasText(want) {
			t.Fatalf("expected Codex permission popover to include %q", want)
		}
	}
	if tt.HasText("只读") {
		t.Fatal("top-level Codex permission popover should not show 只读")
	}

	// 2. Switching from Codex(auto) -> Pi downgrades to 自动接受编辑 and exposes 3 modes (no 自动).
	app.permMenuOpen.Set(false)
	settleFrames(tt)
	app.modelMenuOpen.Set(true)
	app.modelPickerTab.Set(string(client.ProviderPi))
	settleFrames(tt)
	if err := tt.Click("GLM-5.4"); err != nil {
		t.Fatalf("click Pi model GLM-5.4 failed: %v", err)
	}
	settleFrames(tt)
	if got := app.permission.Peek(); got != string(client.PermWorkspaceWrite) {
		t.Fatalf("switching Codex(auto) -> Pi: permission = %q, want %q", got, client.PermWorkspaceWrite)
	}
	app.permMenuOpen.Set(true)
	settleFrames(tt)
	for _, want := range []string{"需审批", "自动接受编辑", "完全访问"} {
		if !tt.HasText(want) {
			t.Fatalf("expected Pi permission popover to include %q", want)
		}
	}
	if tt.HasText("沙箱内自动审核并批准常规操作。") {
		t.Fatal("Pi permission popover must not show 自动 mode")
	}

	// 3. Switching to Claude ACP downgrades to 需审批 and exposes 1 mode.
	app.permMenuOpen.Set(false)
	settleFrames(tt)
	app.modelMenuOpen.Set(true)
	app.modelPickerTab.Set(string(client.ProviderClaude))
	settleFrames(tt)
	if err := tt.Click("claude-sonnet-4.6"); err != nil {
		t.Fatalf("click Claude model failed: %v", err)
	}
	settleFrames(tt)
	if got := app.permission.Peek(); got != string(client.PermAsk) {
		t.Fatalf("switching Pi(workspace-write) -> Claude: permission = %q, want %q", got, client.PermAsk)
	}
	app.permMenuOpen.Set(true)
	settleFrames(tt)
	if !tt.HasText("执行命令和修改文件前询问。") {
		t.Fatal("expected Claude permission popover to include 需审批")
	}
	if tt.HasText("自动批准编辑，其他操作前询问。") || tt.HasText("允许执行命令和编辑，无需确认。") {
		t.Fatal("Claude ACP permission popover must only expose 需审批")
	}

	// 4. Subagent ceiling: Codex child in workspace-write cannot see 自动 or 完全访问, but can narrow to 只读.
	app.permMenuOpen.Set(false)
	app.provider.Set(string(client.ProviderCodex))
	app.permission.Set(string(client.PermWorkspaceWrite))
	app.setActiveSession(client.Session{
		ID:              "child-1",
		HostID:          "local-mac",
		ParentSessionID: "parent-1",
		Provider:        client.ProviderCodex,
		PermissionMode:  client.PermWorkspaceWrite,
	})
	app.permMenuOpen.Set(true)
	settleFrames(tt)
	for _, want := range []string{"只读", "需审批", "自动接受编辑"} {
		if !tt.HasText(want) {
			t.Fatalf("expected Codex child permission popover to include %q", want)
		}
	}
	if tt.HasText("沙箱内自动审核并批准常规操作。") || tt.HasText("允许执行命令和编辑，无需确认。") {
		t.Fatal("Codex child in workspace-write must not expose 自动 or 完全访问")
	}

	// 5. H1: Narrowing a child session to 只读 and switching to Claude MUST NOT silently escalate to 需审批.
	app.permission.Set(string(client.PermReadOnly))
	app.permMenuOpen.Set(false)
	settleFrames(tt)
	app.modelMenuOpen.Set(true)
	app.modelPickerTab.Set(string(client.ProviderClaude))
	settleFrames(tt)
	if err := tt.Click("claude-sonnet-4.6"); err != nil {
		t.Fatalf("click Claude from read-only child failed: %v", err)
	}
	settleFrames(tt)
	if got := app.permission.Peek(); got != string(client.PermReadOnly) {
		t.Fatalf("switching read-only child to Claude silently escalated permission to %q", got)
	}
	if opts := app.composerSendOptions("local-mac"); opts.PermissionMode != client.PermReadOnly {
		t.Fatalf("composerSendOptions escalated read-only child to %q", opts.PermissionMode)
	}

	// 6. M1: Legacy top-level read-only session switching to Claude must NOT show 只读 in Claude's menu.
	app.setActiveSession(client.Session{
		ID:             "legacy-ro",
		HostID:         "local-mac",
		Provider:       client.ProviderCodex,
		PermissionMode: client.PermReadOnly,
	})
	app.provider.Set(string(client.ProviderClaude))
	if modes := app.availablePermissionModes(app.hostByIDPeek("local-mac"), client.ProviderClaude, app.activeSess.Peek()); slices.Contains(modes, client.PermReadOnly) {
		t.Fatalf("Claude top-level menu leaked PermReadOnly: %v", modes)
	}

	// 7. M2: EventSessionUpdated for same-provider permission update (e.g. sendAtLocation ask -> auto) syncs a.permission.
	app.activeKey.Set(client.SessionKey{HostID: "local-mac", SessionID: "wt-sess"})
	app.setActiveSession(client.Session{
		ID:             "wt-sess",
		HostID:         "local-mac",
		Provider:       client.ProviderCodex,
		PermissionMode: client.PermAsk,
	})
	app.provider.Set(string(client.ProviderCodex))
	app.permission.Set(string(client.PermAsk))
	app.applyEvent(client.Event{
		Kind:      client.EventSessionUpdated,
		HostID:    "local-mac",
		SessionID: "wt-sess",
		Session: &client.Session{
			ID:             "wt-sess",
			HostID:         "local-mac",
			Provider:       client.ProviderCodex,
			PermissionMode: client.PermAuto,
		},
	})
	settleFrames(tt)
	if got := app.permission.Peek(); got != string(client.PermAuto) {
		t.Fatalf("EventSessionUpdated failed to sync same-provider permission change: got %q, want %q", got, client.PermAuto)
	}

	// 8. M2: Disabling Codex in prefs auto-switches provider and downgrades PermAuto -> PermWorkspaceWrite / PermAsk.
	prefs := app.agentPrefs.Peek()
	prefs.DisabledProviders[string(client.ProviderCodex)] = true
	app.agentPrefs.Set(prefs)
	app.syncActiveModelAfterPrefChange()
	settleFrames(tt)
	if got := app.permission.Peek(); got == string(client.PermAuto) {
		t.Fatalf("syncActiveModelAfterPrefChange left unsupported PermAuto after disabling Codex (provider=%s)", app.provider.Peek())
	}

	// 9. H3: Oversized 4000-char Pi toolInputSummary in approvalDock stays bounded and does not overflow window.
	longReason := strings.Repeat("{\"content\": \"line of json payload\"}\n", 120)
	app.setTranscriptRows([]*transcriptRow{
		newTranscriptRow(client.Item{
			ID:        "apr-long-1",
			SessionID: "wt-sess",
			Kind:      client.ItemApproval,
			Approval: &client.Approval{
				ID:            "apr-long",
				SessionID:     "wt-sess",
				HostID:        "local-mac",
				HostName:      "macOS",
				WorkspaceName: "Shoal",
				ToolName:      "write",
				Command:       "write: large.go",
				Reason:        longReason,
				Risk:          client.RiskHigh,
				Decision:      client.ApprovalPending,
			},
		}),
	})
	settleFrames(tt)
	eyebrowRect, ok := tt.Find("命令权限确认")
	if !ok {
		t.Fatal("approval dock header not found for oversized Pi approval reason")
	}
	approveRect, ok := tt.Find("允许一次")
	if !ok {
		t.Fatal("approval choice button not found for oversized Pi approval reason")
	}
	// With an oversized reason the dock still fits the window.
	if eyebrowRect.Y < 0 || approveRect.Y+approveRect.H > windowHeight {
		t.Fatalf("approvalDock overflowed window with long reason: eyebrowRect=%+v approveRect=%+v", eyebrowRect, approveRect)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestProviderSwitchCaptionAndRise(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{})
	key := a.activeKey.Peek()
	hosts := slices.Clone(a.hosts.Peek())
	for i := range hosts {
		if hosts[i].ID == key.HostID {
			hosts[i].Providers = []client.ProviderCapability{
				{
					Provider:  client.ProviderPi,
					Available: true,
					ModelCatalog: []client.ModelInfo{
						{ID: "magpie/nas/zhipu/glm-5.3-flash", DisplayName: "GLM-5.3-Flash"},
					},
				},
				{
					Provider:  client.ProviderCodex,
					Available: true,
					ModelCatalog: []client.ModelInfo{
						{ID: "gpt-5.4", DisplayName: "gpt-5.4"},
					},
				},
			}
		}
	}
	a.hosts.Set(hosts)

	// Seed a prior history item so startRise does not depend on mock defaults having prior rows.
	appSeed := newTranscriptRow(client.Item{ID: "prior-msg", TurnID: "turn-0", Kind: client.ItemAssistantMessage, Markdown: "Earlier"})
	a.setTranscriptRows([]*transcriptRow{appSeed})
	a.pendingRiseKey = key
	for _, it := range []client.Item{
		{
			ID: "switch", TurnID: "turn-switch", Kind: client.ItemStatusNotice,
			Notice: &client.StatusNotice{
				Title:        "Agent switched",
				Detail:       "pi → codex",
				FromProvider: client.ProviderPi,
				FromModel:    "magpie/nas/zhipu/glm-5.3-flash",
				ToProvider:   client.ProviderCodex,
				ToModel:      "gpt-5.4",
			},
		},
		{ID: "continue", TurnID: "turn-switch", Kind: client.ItemUserMessage, Markdown: "继续"},
	} {
		a.applyEvent(client.Event{Kind: client.EventItemAdded, HostID: key.HostID, SessionID: key.SessionID, Item: &it})
	}
	if a.risenPromptID.Peek() != "switch" {
		t.Fatal("caption scrolled above the new turn")
	}
	tt := newUITester(t, func() { a.renderTranscriptRow(a.rowByID["switch"], nil, layoutDesktop) }, 500, 160)
	defer tt.Close()
	settleFrames(tt)
	fromRect, okFrom := tt.Find("GLM-5.3-Flash")
	toRect, okTo := tt.Find("gpt-5.4")
	// One line, from before to.
	if !okFrom || !okTo || toRect.X < fromRect.X+fromRect.W || math.Abs(float64(toRect.Y-fromRect.Y)) > 1 || tt.HasText("Agent switched") {
		t.Fatalf("unexpected model switch layout: %v %v %v", fromRect, toRect, tt.Texts())
	}

	// Providers can select their default models.
	defaults := newTranscriptRow(client.Item{
		ID: "switch-defaults", TurnID: "turn-defaults", Kind: client.ItemStatusNotice,
		Notice: &client.StatusNotice{FromProvider: client.ProviderPi, ToProvider: client.ProviderCodex},
	})
	ttDefaults := newUITester(t, func() { a.renderTranscriptRow(defaults, nil, layoutDesktop) }, 500, 160)
	defer ttDefaults.Close()
	settleFrames(ttDefaults)
	pi, p := ttDefaults.Find("Pi")
	codex, c := ttDefaults.Find("Codex")
	if !p || !c || codex.X < pi.X+pi.W || math.Abs(float64(codex.Y-pi.Y)) > 1 || ttDefaults.HasText("Agent switched") {
		t.Fatalf("unexpected defaults switch layout: %v %v %v", pi, codex, ttDefaults.Texts())
	}
	plain := newTranscriptRow(client.Item{ID: "plain", Kind: client.ItemStatusNotice, Notice: &client.StatusNotice{Title: "Agent switched", Detail: "pi → codex"}})
	if _, _, ok := plain.providerSwitch(); ok {
		t.Fatal("plain notice interpreted as a provider change")
	}

}

func TestCommandCopyButtonsShowCheckmarkAndReset(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	row := newTranscriptRow(client.Item{
		ID: "cmd-1", TurnID: "t-1", Kind: client.ItemToolCall,
		Tool: &client.ToolCall{
			Name:    "Bash",
			Command: "echo hello-shoal",
			Output:  "hello-shoal\n",
			Status:  client.ToolDone,
		},
	})
	row.expanded.Set(true)
	tt := newUITester(t, func() { app.renderToolActivity(row) }, 680, 320)
	defer tt.Close()
	settleFrames(tt)

	// 1. Click command header "复制命令" -> copies command without collapsing, flips icon+tooltip to "已复制", then resets after 1.2s.
	if err := tt.Click("复制命令"); err != nil {
		t.Fatalf("click copy command: %v", err)
	}
	if !row.expanded.Peek() {
		t.Fatal("clicking Copy command must not collapse the expanded command block")
	}
	if got := tt.Clipboard(); got != "echo hello-shoal" {
		t.Fatalf("clipboard after command copy = %q, want %q", got, "echo hello-shoal")
	}
	tt.MoveTo(myui.Point{X: 2, Y: 2})
	tt.Frame()
	if err := tt.Hover("复制命令"); err != nil {
		t.Fatalf("hover copy command: %v", err)
	}
	tt.Advance(650 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("已复制") {
		t.Fatalf("expected Copy command tooltip to show '已复制', texts=%v", tt.Texts())
	}
	tt.Advance(700 * time.Millisecond)
	tt.Frame()
	if tt.HasText("已复制") {
		t.Fatalf("expected Copy command feedback to reset after 1.2s, texts=%v", tt.Texts())
	}

	// 2. Click output footer "复制输出" -> copies output, flips button text to "已复制", rapid re-click extends timer, then resets to "复制".
	if err := tt.Click("复制输出"); err != nil {
		t.Fatalf("click copy output: %v", err)
	}
	if got := tt.Clipboard(); got != "hello-shoal\n" {
		t.Fatalf("clipboard after output copy = %q, want %q", got, "hello-shoal\\n")
	}
	if !tt.HasText("已复制") {
		t.Fatalf("expected Copy output button text to flip to '已复制', texts=%v", tt.Texts())
	}
	tt.Advance(800 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("已复制") {
		t.Fatalf("expected Copy output feedback to stay active at 800ms, texts=%v", tt.Texts())
	}
	// Rapid second click must cancel the first 1.2s timer and restart a fresh 1.2s window.
	if err := tt.Click("复制输出"); err != nil {
		t.Fatalf("second click copy output: %v", err)
	}
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("已复制") {
		t.Fatalf("expected rapid re-click to extend feedback past original 1.2s deadline, texts=%v", tt.Texts())
	}
	tt.Advance(700 * time.Millisecond)
	tt.Frame()
	if tt.HasText("已复制") || !tt.HasText("复制") {
		t.Fatalf("expected Copy output button text to reset to '复制', texts=%v", tt.Texts())
	}

	// 3. Unmounting a copyFeedback widget before its 1.2s timer fires cleans up cleanly without panic.
	mounted := myui.NewSignal(true)
	var copiedSig *myui.Signal[bool]
	ttClean := newUITester(t, func() {
		myui.Show(mounted.Get, func() {
			copied, trigger := newCopyFeedback(func() string { return "Copied" })
			copiedSig = copied
			myui.Button("CopyTemp").OnClick(func() { trigger("temp") })
		})
	}, 240, 80)
	defer ttClean.Close()
	settleFrames(ttClean)
	if err := ttClean.Click("CopyTemp"); err != nil {
		t.Fatalf("click CopyTemp: %v", err)
	}
	if !copiedSig.Peek() {
		t.Fatal("expected copied signal true after CopyTemp click")
	}
	mounted.Set(false)
	settleFrames(ttClean)
	ttClean.Advance(1500 * time.Millisecond)
	settleFrames(ttClean)
	if !copiedSig.Peek() {
		t.Fatal("expected OnCleanup to cancel pending reset timer on unmount")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
	if u := ttClean.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
	assertNoFloatingOwnedWrites(t, tt)
	assertNoFloatingOwnedWrites(t, ttClean)
}

func TestSidebarToggleKeepsMainPaneAndComposerMounted(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, app.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	origList := app.listEl
	origComposer := app.composerEl
	if origList == nil || origComposer == nil {
		t.Fatal("expected mounted transcript list and composer")
	}
	origKey := app.activeKey.Peek()
	origTitle := app.activeSess.Peek().Title

	// Drag sidebar divider and double-click to reset to default width.
	dividerRect, ok := tt.Find("调整侧栏宽度")
	if !ok {
		t.Fatal("expected sidebar resize divider to be accessible")
	}
	cx := dividerRect.X + dividerRect.W/2
	cy := dividerRect.Y + dividerRect.H/2
	tt.Press(myui.Point{X: cx, Y: cy}, 0)
	tt.MoveTo(myui.Point{X: cx + 25, Y: cy})
	tt.Release(myui.Point{X: cx + 25, Y: cy})
	settleFrames(tt)
	if got := app.sidebarWidth.Peek(); math.Abs(float64(got-(sidebarDefaultWidth+25))) > 1.5 {
		t.Fatalf("sidebarWidth after drag = %v, want ~%v", got, sidebarDefaultWidth+25)
	}
	// Reset via Enter key on focused splitter (and double-click also resets).
	if err := tt.Click("调整侧栏宽度"); err != nil {
		t.Fatalf("focus divider: %v", err)
	}
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if got := app.sidebarWidth.Peek(); got != sidebarDefaultWidth {
		t.Fatalf("sidebarWidth after Enter reset = %v, want %v", got, sidebarDefaultWidth)
	}

	// Starting an inline rename and collapsing sidebar cancels it without committing.
	app.startSessionRename(origKey, origTitle)
	app.sessionRenameDraft.Set("ShouldNotCommitOnCollapse")
	settleFrames(tt)

	// Collapse sidebar -> main transcript list and composer must stay mounted (no remount / flash).
	if err := tt.Click("左侧边栏"); err != nil {
		t.Fatalf("click collapse sidebar: %v", err)
	}
	tt.Advance(260 * time.Millisecond)
	settleFrames(tt)
	if app.sidebarOpen.Peek() {
		t.Fatal("expected sidebarOpen false after collapse")
	}
	if app.listEl != origList || app.composerEl != origComposer {
		t.Fatal("collapsing sidebar remounted main transcript list or composer")
	}
	if app.sessionRenaming.Peek().SessionID != "" || app.activeSess.Peek().Title != origTitle {
		t.Fatalf("expected collapse to cancel inline rename without committing, renaming=%+v title=%q", app.sessionRenaming.Peek(), app.activeSess.Peek().Title)
	}

	// Re-expand sidebar -> main transcript list and composer still stay mounted.
	if err := tt.Click("左侧边栏"); err != nil {
		t.Fatalf("click expand sidebar: %v", err)
	}
	tt.Advance(260 * time.Millisecond)
	settleFrames(tt)
	if !app.sidebarOpen.Peek() {
		t.Fatal("expected sidebarOpen true after re-expand")
	}
	if app.listEl != origList || app.composerEl != origComposer {
		t.Fatal("expanding sidebar remounted main transcript list or composer")
	}

	// Measure chat splitter X so we can verify Settings rail is pixel-aligned.
	chatDivRect, ok := tt.Find("调整侧栏宽度")
	if !ok {
		t.Fatal("expected chat divider rect")
	}

	// Entering Settings must cancel in-progress rename & close transient popovers before hiding workbench.
	app.startSessionRename(origKey, origTitle)
	app.sessionRenameDraft.Set("ShouldNotCommitOnSettings")
	app.modelMenuOpen.Set(true)
	app.permMenuOpen.Set(true)
	app.locationMenuOpen.Set(true)
	settleFrames(tt)

	app.visitSettings(settingsSecAppearance)
	settleFrames(tt)
	if !app.settingsOpen.Peek() {
		t.Fatal("expected settingsOpen true")
	}
	if app.sessionRenaming.Peek().SessionID != "" || app.activeSess.Peek().Title != origTitle {
		t.Fatalf("expected visitSettings to cancel inline rename without committing, renaming=%+v title=%q", app.sessionRenaming.Peek(), app.activeSess.Peek().Title)
	}
	if app.modelMenuOpen.Peek() || app.permMenuOpen.Peek() || app.locationMenuOpen.Peek() {
		t.Fatal("expected visitSettings to dismiss open workbench popovers")
	}
	settingsDivRect, ok := tt.Find("调整侧栏宽度")
	if !ok {
		t.Fatal("expected settings divider rect")
	}
	if math.Abs(float64(settingsDivRect.X-chatDivRect.X)) > 0.5 || math.Abs(float64(settingsDivRect.W-chatDivRect.W)) > 0.5 {
		t.Fatalf("settings divider misaligned with chat divider: settings=%+v chat=%+v", settingsDivRect, chatDivRect)
	}

	if err := tt.Click("返回"); err != nil {
		t.Fatalf("click settings back: %v", err)
	}
	settleFrames(tt)
	if app.settingsOpen.Peek() {
		t.Fatal("expected settingsOpen false after clicking back")
	}
	if app.listEl != origList || app.composerEl != origComposer {
		t.Fatal("returning from Settings remounted main transcript list or composer")
	}

	// Tablet layout (800x720) must also keep main pane & composer mounted across sidebar toggle and Settings return.
	tabletApp := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	ttTablet := newUITester(t, tabletApp.View, 800, 720)
	defer ttTablet.Close()
	settleFrames(ttTablet)
	tList := tabletApp.listEl
	tComposer := tabletApp.composerEl
	if tList == nil || tComposer == nil {
		t.Fatal("expected mounted tablet transcript list and composer")
	}
	if err := ttTablet.Click("左侧边栏"); err != nil {
		t.Fatalf("tablet collapse sidebar: %v", err)
	}
	ttTablet.Advance(260 * time.Millisecond)
	settleFrames(ttTablet)
	if tabletApp.listEl != tList || tabletApp.composerEl != tComposer {
		t.Fatal("tablet sidebar collapse remounted transcript list or composer")
	}
	tabletApp.visitSettings(settingsSecAppearance)
	settleFrames(ttTablet)
	if err := ttTablet.Click("返回"); err != nil {
		t.Fatalf("tablet click settings back: %v", err)
	}
	settleFrames(ttTablet)
	if tabletApp.listEl != tList || tabletApp.composerEl != tComposer {
		t.Fatal("tablet returning from Settings remounted transcript list or composer")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
	if u := ttTablet.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
	assertNoFloatingOwnedWrites(t, tt)
	assertNoFloatingOwnedWrites(t, ttTablet)
}

type blockingRemoteHistoryClient struct {
	client.Client
	hosts    []client.Host
	started  chan client.SessionKey
	finished chan client.SessionKey
	releases map[client.SessionKey]chan struct{}
	earlier  map[client.SessionKey][]client.Item
}

func (c *blockingRemoteHistoryClient) Hosts() []client.Host {
	return c.hosts
}

func (c *blockingRemoteHistoryClient) LoadEarlierItems(ctx context.Context, key client.SessionKey) ([]client.Item, bool, error) {
	c.started <- key
	select {
	case <-c.releases[key]:
		c.finished <- key
		return c.earlier[key], false, nil
	case <-ctx.Done():
		return nil, false, ctx.Err()
	}
}

func TestLoadEarlierRemoteSessionSwitchClearsAndIgnoresStaleResponse(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	hosts := mock.Hosts()
	if len(hosts) == 0 {
		t.Fatal("expected mock host")
	}
	hostID := hosts[0].ID
	remoteHosts := slices.Clone(hosts)
	remoteHosts[0].Kind = client.HostRemote

	wss := mock.Workspaces(hostID)
	if len(wss) == 0 {
		t.Fatal("expected mock workspace")
	}
	sessA, err := mock.CreateSession(context.Background(), hostID, wss[0].ID, client.ProviderPi, "")
	if err != nil {
		t.Fatalf("create session A: %v", err)
	}
	sessB, err := mock.CreateSession(context.Background(), hostID, wss[0].ID, client.ProviderPi, "")
	if err != nil {
		t.Fatalf("create session B: %v", err)
	}

	relA := make(chan struct{})
	relB := make(chan struct{})
	rc := &blockingRemoteHistoryClient{
		Client:   mock,
		hosts:    remoteHosts,
		started:  make(chan client.SessionKey, 4),
		finished: make(chan client.SessionKey, 4),
		releases: map[client.SessionKey]chan struct{}{
			sessA.Key(): relA,
			sessB.Key(): relB,
		},
		earlier: map[client.SessionKey][]client.Item{
			sessA.Key(): {{ID: "earlier-a", TurnID: "ta", Kind: client.ItemUserMessage, Markdown: "Old A"}},
			sessB.Key(): {{ID: "earlier-b", TurnID: "tb", Kind: client.ItemUserMessage, Markdown: "Old B"}},
		},
	}

	app := NewApp(rc, Options{Lang: LangZH})
	tt := newUITester(t, app.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	selectSessionAndWait(t, tt, app, sessA.Key(), false)
	app.hasMoreItems.Set(true)
	settleFrames(tt)

	// Start async load on session A.
	app.loadEarlierItems()
	select {
	case got := <-rc.started:
		if got != sessA.Key() {
			t.Fatalf("started key = %+v, want A", got)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for session A LoadEarlierItems start")
	}
	if !app.loadingEarlier.Peek() {
		t.Fatal("expected loadingEarlier true while session A request is in flight")
	}

	// Switch to session B while A is still in flight -> loadingEarlier must reset immediately.
	selectSessionAndWait(t, tt, app, sessB.Key(), false)
	app.hasMoreItems.Set(true)
	settleFrames(tt)
	if app.loadingEarlier.Peek() {
		t.Fatal("expected switching to session B to reset loadingEarlier")
	}

	// Start async load on session B.
	app.loadEarlierItems()
	select {
	case got := <-rc.started:
		if got != sessB.Key() {
			t.Fatalf("started key = %+v, want B", got)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for session B LoadEarlierItems start")
	}
	if !app.loadingEarlier.Peek() {
		t.Fatal("expected loadingEarlier true for session B request")
	}

	// Complete stale session A request first -> must NOT clear session B's loadingEarlier or prepend A's item!
	close(relA)
	select {
	case got := <-rc.finished:
		if got != sessA.Key() {
			t.Fatalf("finished key = %+v, want A", got)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for session A LoadEarlierItems to return")
	}
	settleFrames(tt)
	if !app.loadingEarlier.Peek() {
		t.Fatal("stale session A response prematurely cleared session B's loadingEarlier")
	}
	if _, leaked := app.rowByID["earlier-a"]; leaked {
		t.Fatal("stale session A item leaked into session B")
	}

	// Complete session B request -> clears loadingEarlier and prepends B's item.
	close(relB)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		settleFrames(tt)
		if !app.loadingEarlier.Peek() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if app.loadingEarlier.Peek() {
		t.Fatal("expected loadingEarlier false after session B request completed")
	}
	if _, ok := app.rowByID["earlier-b"]; !ok {
		t.Fatal("expected session B's earlier item to be prepended")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

type asyncStartupClient struct {
	*client.MockClient
	mu       sync.Mutex
	hosts    []client.Host
	sessions map[string][]client.Session
	details  map[client.SessionKey]client.Session
	subs     map[int]func(client.Event)
	nextSub  int
}

func newAsyncStartupClient(hosts []client.Host, sessions map[string][]client.Session) *asyncStartupClient {
	details := make(map[client.SessionKey]client.Session)
	for _, list := range sessions {
		for _, s := range list {
			details[s.Key()] = s
		}
	}
	return &asyncStartupClient{
		MockClient: client.NewMockClient(client.MockOptions{}),
		hosts:      slices.Clone(hosts),
		sessions:   sessions,
		details:    details,
		subs:       make(map[int]func(client.Event)),
	}
}

func (c *asyncStartupClient) Hosts() []client.Host {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.hosts)
}

func (c *asyncStartupClient) Workspaces(hostID string) []client.Workspace {
	return []client.Workspace{{ID: "ws-" + hostID, HostID: hostID, Name: "Proj", RootPath: "/tmp/" + hostID}}
}

func (c *asyncStartupClient) Sessions(hostID, workspaceID string) []client.Session {
	c.mu.Lock()
	defer c.mu.Unlock()
	list := c.sessions[hostID]
	out := make([]client.Session, 0, len(list))
	for _, s := range list {
		if workspaceID == "" || s.WorkspaceID == workspaceID {
			out = append(out, s)
		}
	}
	return out
}

func (c *asyncStartupClient) SessionDetail(key client.SessionKey) (client.Session, []client.Item, []client.DiffFile, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, ok := c.details[key]
	if !ok {
		return client.Session{}, nil, nil, client.ErrSessionNotFound
	}
	return s, nil, nil, nil
}

func (c *asyncStartupClient) Subscribe(fn func(client.Event)) func() {
	c.mu.Lock()
	id := c.nextSub
	c.nextSub++
	c.subs[id] = fn
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		delete(c.subs, id)
		c.mu.Unlock()
	}
}

func (c *asyncStartupClient) SendMessage(_ context.Context, _ client.SessionKey, _ string, _ client.SendOptions) error {
	return nil
}

func (c *asyncStartupClient) ResolveApproval(_ context.Context, _ client.SessionKey, _ string, _ bool) error {
	return nil
}

func (c *asyncStartupClient) CancelTurn(_ context.Context, _ client.SessionKey) error {
	return nil
}

func (c *asyncStartupClient) DismissInterruptedNotice(_ context.Context, _ client.SessionKey, _ string) error {
	return nil
}

func (c *asyncStartupClient) DeleteSession(_ context.Context, key client.SessionKey) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	list := c.sessions[key.HostID]
	kept := list[:0]
	for _, s := range list {
		if s.ID == key.SessionID || s.ParentSessionID == key.SessionID || s.SideParentSessionID == key.SessionID {
			delete(c.details, s.Key())
			continue
		}
		kept = append(kept, s)
	}
	c.sessions[key.HostID] = kept
	return nil
}

func (c *asyncStartupClient) AddRemoteHost(_ context.Context, _ client.RemoteHostRequest) (client.Host, error) {
	return client.Host{}, nil
}

func (c *asyncStartupClient) RemoveHost(_ context.Context, hostID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	kept := c.hosts[:0]
	for _, h := range c.hosts {
		if h.ID != hostID {
			kept = append(kept, h)
		}
	}
	c.hosts = kept
	delete(c.sessions, hostID)
	for k := range c.details {
		if k.HostID == hostID {
			delete(c.details, k)
		}
	}
	return nil
}

func (c *asyncStartupClient) UpdateHostCertPin(_ context.Context, _, _ string) error { return nil }
func (c *asyncStartupClient) ResumeAllHosts(_ context.Context)                       {}

func (c *asyncStartupClient) addOrConnectHost(h client.Host, sessions []client.Session) {
	c.mu.Lock()
	found := false
	for i := range c.hosts {
		if c.hosts[i].ID == h.ID {
			c.hosts[i] = h
			found = true
			break
		}
	}
	if !found {
		c.hosts = append(c.hosts, h)
	}
	c.sessions[h.ID] = slices.Clone(sessions)
	for _, s := range sessions {
		c.details[s.Key()] = s
	}
	subs := make([]func(client.Event), 0, len(c.subs))
	for _, fn := range c.subs {
		subs = append(subs, fn)
	}
	c.mu.Unlock()
	hCopy := h
	for _, fn := range subs {
		fn(client.Event{Kind: client.EventHostChanged, HostID: h.ID, Host: &hCopy})
	}
}

func (c *asyncStartupClient) connectHost(hostID string, sessions []client.Session) {
	c.mu.Lock()
	var updated client.Host
	for i := range c.hosts {
		if c.hosts[i].ID == hostID {
			c.hosts[i].ConnState = client.ConnConnected
			updated = c.hosts[i]
			break
		}
	}
	c.sessions[hostID] = slices.Clone(sessions)
	for _, s := range sessions {
		c.details[s.Key()] = s
	}
	subs := make([]func(client.Event), 0, len(c.subs))
	for _, fn := range c.subs {
		subs = append(subs, fn)
	}
	c.mu.Unlock()
	for _, fn := range subs {
		fn(client.Event{Kind: client.EventHostChanged, HostID: hostID, Host: &updated})
	}
}

func TestStartupHostReconciliationWritesOutsideView(t *testing.T) {
	for _, width := range []float32{1280, 390} {
		for _, localFallback := range []bool{false, true} {
			t.Run(fmt.Sprintf("width=%g/local=%t", width, localFallback), func(t *testing.T) {
				newest := client.Session{ID: "r-new", HostID: "remote", WorkspaceID: "ws-remote", Provider: client.ProviderCodex, Title: "Remote Newest"}
				older := client.Session{ID: "r-old", HostID: "remote", WorkspaceID: "ws-remote", Provider: client.ProviderCodex, Title: "Remote Older"}
				hosts := []client.Host{{ID: "remote", Name: "Remote", Kind: client.HostRemote, ConnState: client.ConnConnecting}}
				sessions := make(map[string][]client.Session)
				if localFallback {
					hosts = append(hosts, client.Host{ID: "local", Name: "Local", Kind: client.HostLocal, ConnState: client.ConnConnected})
					sessions["local"] = []client.Session{{ID: "l-new", HostID: "local", WorkspaceID: "ws-local", Provider: client.ProviderCodex, Title: "Local Newest"}}
				}
				c := newAsyncStartupClient(hosts, sessions)
				app := NewApp(c, Options{Lang: LangZH, GetLastSession: func() client.SessionKey { return older.Key() }})
				// Connect after the app takes its snapshot, before the view can subscribe.
				c.connectHost("remote", []client.Session{newest, older})
				tt := newUITester(t, app.View, width, 800)
				defer tt.Close()
				waitForUI(t, tt, 2*time.Second, "restored session", func() bool {
					return app.activeKey.Peek() == older.Key() && app.activeSess.Peek().Title == older.Title
				})
				settleFrames(tt)
				if got := app.hostByIDPeek("remote").ConnState; got != client.ConnConnected {
					t.Fatalf("host state = %v", got)
				}
				// Subsequent host events must keep using the same legal UI update phase.
				c.connectHost("remote", []client.Session{newest, older})
				settleFrames(tt)
				if writes := tt.OwnedWrites(); len(writes) > 0 {
					t.Fatalf("signals written while building or computing the view: %v", writes)
				}
			})
		}
	}
}

func TestStartupRestoresLastOpenedSession(t *testing.T) {
	dir := t.TempDir()
	store := client.NewPrefsStore(dir)
	mc := client.NewMockClient(client.MockOptions{})
	hosts := mc.Hosts()
	if len(hosts) < 2 {
		t.Fatalf("expected at least 2 mock hosts, got %d", len(hosts))
	}
	localSessions := mc.Sessions(hosts[0].ID, "")
	if len(localSessions) < 2 {
		t.Fatalf("expected at least 2 sessions on %s, got %d", hosts[0].ID, len(localSessions))
	}
	newest := localSessions[0].Key()
	older := localSessions[len(localSessions)-1].Key()
	if newest == older {
		t.Fatal("expected distinct newest and older sessions")
	}

	// First run: startup defaults to newest, user switches to older session and closes app.
	app1 := NewApp(mc, Options{
		Lang:           LangZH,
		GetLastSession: store.LoadLastSession,
		SetLastSession: store.SaveLastSession,
	})
	tt1 := newUITester(t, app1.View, 1280, 800)
	settleFrames(tt1)
	if got := app1.activeKey.Peek(); got != newest {
		t.Fatalf("first launch activeKey = %+v, want newest %+v", got, newest)
	}

	selectSessionAndWait(t, tt1, app1, older, false)

	// Entering an unsent New Session draft before closing must not erase the last real session.
	app1.createSession(hosts[0].ID, "", false)
	settleFrames(tt1)
	tt1.Close()

	if saved := client.NewPrefsStore(dir).LoadLastSession(); saved != older {
		t.Fatalf("persisted last session after close = %+v, want %+v", saved, older)
	}

	// Second run: fresh PrefsStore + App opens the last opened session instead of newest,
	// without polluting navigation back history.
	store2 := client.NewPrefsStore(dir)
	app2 := NewApp(mc, Options{
		Lang:           LangZH,
		GetLastSession: store2.LoadLastSession,
		SetLastSession: store2.SaveLastSession,
	})
	if got := app2.activeKey.Peek(); got != older {
		t.Fatalf("relaunch activeKey = %+v, want last opened %+v (newest was %+v)", got, older, newest)
	}
	if len(app2.sidebarBack) != 0 {
		t.Fatalf("expected empty sidebarBack after restore, got %d entries", len(app2.sidebarBack))
	}

	// Selecting a session on a second host persists and restores across hosts.
	remoteSessions := mc.Sessions(hosts[1].ID, "")
	if len(remoteSessions) == 0 {
		t.Fatalf("expected sessions on second host %s", hosts[1].ID)
	}
	remoteKey := remoteSessions[len(remoteSessions)-1].Key()
	app2.selectSession(remoteKey, false)
	app2.Flush()

	store3 := client.NewPrefsStore(dir)
	app3 := NewApp(mc, Options{
		Lang:           LangZH,
		GetLastSession: store3.LoadLastSession,
		SetLastSession: store3.SaveLastSession,
	})
	if got := app3.activeKey.Peek(); got != remoteKey {
		t.Fatalf("cross-host relaunch activeKey = %+v, want %+v", got, remoteKey)
	}

	// Opening a side-chat session in main persists its parent session so next launch can find it.
	sideSess := client.Session{
		ID:                  "side-in-main",
		HostID:              older.HostID,
		SideParentSessionID: older.SessionID,
		Provider:            client.ProviderCodex,
		Title:               "Side Chat",
	}
	if got := persistableSessionKey(sideSess); got != older {
		t.Fatalf("persistableSessionKey(sideSess) = %+v, want parent %+v", got, older)
	}

	// Deleting the active session updates persisted last session to the fallback.
	app3.deleteSession(remoteKey)
	app3.Flush()
	if saved := client.NewPrefsStore(dir).LoadLastSession(); saved == remoteKey {
		t.Fatalf("deleted session remained persisted as last session: %+v", saved)
	}
}

func TestStartupRestoresLastOpenedSessionAsyncMultiHost(t *testing.T) {
	localNewest := client.Session{ID: "l-new", HostID: "local", WorkspaceID: "ws-local", Provider: client.ProviderCodex, Title: "Local Newest"}
	localOlder := client.Session{ID: "l-old", HostID: "local", WorkspaceID: "ws-local", Provider: client.ProviderCodex, Title: "Local Older"}
	remoteNewest := client.Session{ID: "r-new", HostID: "remote", WorkspaceID: "ws-remote", Provider: client.ProviderCodex, Title: "Remote Newest"}
	remoteOlder := client.Session{ID: "r-old", HostID: "remote", WorkspaceID: "ws-remote", Provider: client.ProviderCodex, Title: "Remote Older"}

	t.Run("restores remote last session after local temporary fallback", func(t *testing.T) {
		dir := t.TempDir()
		store := client.NewPrefsStore(dir)
		if err := store.SaveLastSession(remoteOlder.Key()); err != nil {
			t.Fatal(err)
		}

		c := newAsyncStartupClient(
			[]client.Host{
				{ID: "local", Name: "Local", Kind: client.HostLocal, ConnState: client.ConnConnected},
				{ID: "remote", Name: "Remote", Kind: client.HostRemote, ConnState: client.ConnConnecting},
			},
			map[string][]client.Session{
				"local": {localNewest, localOlder},
			},
		)

		app := NewApp(c, Options{
			Lang:           LangZH,
			GetLastSession: store.LoadLastSession,
			SetLastSession: store.SaveLastSession,
		})
		tt := newUITester(t, app.View, 1280, 800)
		defer tt.Close()
		settleFrames(tt)

		// Local connects first: temporary fallback is shown, but persisted remote last session is NOT clobbered.
		if got := app.activeKey.Peek(); got != localNewest.Key() {
			t.Fatalf("temporary fallback activeKey = %+v, want %+v", got, localNewest.Key())
		}
		app.Flush()
		if saved := client.NewPrefsStore(dir).LoadLastSession(); saved != remoteOlder.Key() {
			t.Fatalf("temporary fallback clobbered persisted last session: got %+v, want %+v", saved, remoteOlder.Key())
		}

		// Remote finishes connecting: pending last session is restored automatically.
		c.connectHost("remote", []client.Session{remoteNewest, remoteOlder})
		waitForUI(t, tt, time.Second, "restore remote last session", func() bool {
			return app.activeKey.Peek() == remoteOlder.Key()
		})
		if len(app.sidebarBack) != 0 {
			t.Fatalf("expected empty sidebarBack after async restore, got %d entries", len(app.sidebarBack))
		}
	})

	t.Run("manual user selection cancels pending async restore", func(t *testing.T) {
		dir := t.TempDir()
		store := client.NewPrefsStore(dir)
		if err := store.SaveLastSession(remoteOlder.Key()); err != nil {
			t.Fatal(err)
		}

		c := newAsyncStartupClient(
			[]client.Host{
				{ID: "local", Name: "Local", Kind: client.HostLocal, ConnState: client.ConnConnected},
				{ID: "remote", Name: "Remote", Kind: client.HostRemote, ConnState: client.ConnConnecting},
			},
			map[string][]client.Session{
				"local": {localNewest, localOlder},
			},
		)

		app := NewApp(c, Options{
			Lang:           LangZH,
			GetLastSession: store.LoadLastSession,
			SetLastSession: store.SaveLastSession,
		})
		tt := newUITester(t, app.View, 1280, 800)
		defer tt.Close()
		settleFrames(tt)

		// User manually picks localOlder before remote connects.
		selectSessionAndWait(t, tt, app, localOlder.Key(), false)

		c.connectHost("remote", []client.Session{remoteNewest, remoteOlder})
		settleFrames(tt)
		if got := app.activeKey.Peek(); got != localOlder.Key() {
			t.Fatalf("remote connect hijacked manual selection: got %+v, want %+v", got, localOlder.Key())
		}
		app.Flush()
		if saved := client.NewPrefsStore(dir).LoadLastSession(); saved != localOlder.Key() {
			t.Fatalf("persisted last session = %+v, want %+v", saved, localOlder.Key())
		}
	})

	t.Run("missing saved session falls back cleanly after async connect", func(t *testing.T) {
		dir := t.TempDir()
		store := client.NewPrefsStore(dir)
		if err := store.SaveLastSession(client.SessionKey{HostID: "remote", SessionID: "deleted-sess"}); err != nil {
			t.Fatal(err)
		}

		c := newAsyncStartupClient(
			[]client.Host{
				{ID: "remote", Name: "Remote", Kind: client.HostRemote, ConnState: client.ConnConnecting},
			},
			map[string][]client.Session{},
		)

		app := NewApp(c, Options{
			Lang:           LangZH,
			GetLastSession: store.LoadLastSession,
			SetLastSession: store.SaveLastSession,
		})
		tt := newUITester(t, app.View, 1280, 800)
		defer tt.Close()
		settleFrames(tt)

		c.connectHost("remote", []client.Session{remoteNewest, remoteOlder})
		waitForUI(t, tt, time.Second, "fallback to newest when saved session missing", func() bool {
			return app.activeKey.Peek() == remoteNewest.Key()
		})
		app.Flush()
		if saved := client.NewPrefsStore(dir).LoadLastSession(); saved != remoteNewest.Key() {
			t.Fatalf("persisted fallback session = %+v, want %+v", saved, remoteNewest.Key())
		}
	})

	t.Run("sending or approving in temporary fallback cancels pending restore", func(t *testing.T) {
		dir := t.TempDir()
		store := client.NewPrefsStore(dir)
		if err := store.SaveLastSession(remoteOlder.Key()); err != nil {
			t.Fatal(err)
		}

		c := newAsyncStartupClient(
			[]client.Host{
				{
					ID:        "local",
					Name:      "Local",
					Kind:      client.HostLocal,
					ConnState: client.ConnConnected,
					Providers: []client.ProviderCapability{{
						Provider:     client.ProviderCodex,
						Available:    true,
						ModelCatalog: []client.ModelInfo{{ID: "gpt-5.4", IsDefault: true}},
					}},
				},
				{ID: "remote", Name: "Remote", Kind: client.HostRemote, ConnState: client.ConnConnecting},
			},
			map[string][]client.Session{
				"local": {localNewest, localOlder},
			},
		)

		app := NewApp(c, Options{
			Lang:           LangZH,
			GetLastSession: store.LoadLastSession,
			SetLastSession: store.SaveLastSession,
		})
		tt := newUITester(t, app.View, 1280, 800)
		defer tt.Close()
		settleFrames(tt)

		// Send a message directly inside the temporary fallback session (draft clears after send).
		app.draft.Set("continue working here")
		app.sendMessage()
		settleFrames(tt)
		if app.draft.Peek() != "" {
			t.Fatalf("expected draft cleared after send, got %q", app.draft.Peek())
		}

		// Delayed remote connect must NOT hijack the session the user just sent a turn in.
		c.connectHost("remote", []client.Session{remoteNewest, remoteOlder})
		settleFrames(tt)
		if got := app.activeKey.Peek(); got != localNewest.Key() {
			t.Fatalf("remote connect hijacked session after sendMessage: got %+v, want %+v", got, localNewest.Key())
		}
		app.Flush()
		if saved := client.NewPrefsStore(dir).LoadLastSession(); saved != localNewest.Key() {
			t.Fatalf("persisted last session after send = %+v, want %+v", saved, localNewest.Key())
		}

		// Chat @-mention alone also counts as a user draft modification blocking hijack.
		app.pendingRestore = remoteOlder.Key()
		app.compose.chats.Set([]chatMention{{key: localOlder.Key(), token: "@Local Older"}})
		if !app.userDraftModified(app.activeKey.Peek()) {
			t.Fatal("expected chat mention to mark userDraftModified true")
		}
		app.compose.chats.Set(nil)

		// Resolving an approval in a fallback session also commits it and cancels pendingRestore.
		app.pendingRestore = remoteOlder.Key()
		app.resolveApproval("ap-1", true)
		if app.pendingRestore != (client.SessionKey{}) {
			t.Fatalf("expected resolveApproval to clear pendingRestore, got %+v", app.pendingRestore)
		}
	})

	t.Run("async restore preserves open settings without premature error ack", func(t *testing.T) {
		dir := t.TempDir()
		store := client.NewPrefsStore(dir)
		errRemoteOlder := remoteOlder
		errRemoteOlder.State = client.SessionError
		errRemoteOlder.ErrorSeq = 7
		errRemoteOlder.ErrorMessage = "boom"
		if err := store.SaveLastSession(errRemoteOlder.Key()); err != nil {
			t.Fatal(err)
		}

		c := newAsyncStartupClient(
			[]client.Host{
				{ID: "remote", Name: "Remote", Kind: client.HostRemote, ConnState: client.ConnConnecting},
			},
			map[string][]client.Session{},
		)

		app := NewApp(c, Options{
			Lang:           LangZH,
			GetLastSession: store.LoadLastSession,
			SetLastSession: store.SaveLastSession,
		})
		tt := newUITester(t, app.View, 1280, 800)
		defer tt.Close()
		settleFrames(tt)

		// User opens Settings while no session is loaded yet.
		app.visitSettings(settingsSecHosts)
		settleFrames(tt)
		if !app.settingsOpen.Peek() {
			t.Fatal("expected settingsOpen true")
		}

		// Remote connects while Settings is open -> mounts behind Settings without closing Settings.
		c.connectHost("remote", []client.Session{remoteNewest, errRemoteOlder})
		waitForUI(t, tt, time.Second, "restore behind settings", func() bool {
			return app.activeKey.Peek() == errRemoteOlder.Key()
		})
		if !app.settingsOpen.Peek() {
			t.Fatal("async restore forcibly closed Settings")
		}
		if app.activeSess.Peek().State != client.SessionError {
			t.Fatalf("expected error state preserved until user leaves Settings, got %v", app.activeSess.Peek().State)
		}

		// Leaving Settings reveals the restored session and acknowledges its error.
		app.leaveSettings()
		settleFrames(tt)
		if app.settingsOpen.Peek() {
			t.Fatal("expected settingsOpen false after leaveSettings")
		}
		if app.activeKey.Peek() != errRemoteOlder.Key() {
			t.Fatalf("activeKey after leaveSettings = %+v, want %+v", app.activeKey.Peek(), errRemoteOlder.Key())
		}
		if app.activeSess.Peek().State == client.SessionError {
			t.Fatal("expected leaving Settings to acknowledge active session error")
		}
	})

	t.Run("visitSettings with local fallback still restores remote and startLocalEngine restores local", func(t *testing.T) {
		dir := t.TempDir()
		store := client.NewPrefsStore(dir)
		if err := store.SaveLastSession(localOlder.Key()); err != nil {
			t.Fatal(err)
		}

		// Simulate AutoStartOnLaunch=false: only remote is registered initially; local starts on demand.
		c := newAsyncStartupClient(
			[]client.Host{
				{ID: "remote", Name: "Remote", Kind: client.HostRemote, ConnState: client.ConnConnected},
			},
			map[string][]client.Session{
				"remote": {remoteNewest, remoteOlder},
			},
		)
		app := NewApp(c, Options{
			Lang:           LangZH,
			GetLastSession: store.LoadLastSession,
			SetLastSession: store.SaveLastSession,
			StartLocalEngine: func(_ context.Context) error {
				c.addOrConnectHost(
					client.Host{ID: "local", Name: "Local", Kind: client.HostLocal, ConnState: client.ConnConnected},
					[]client.Session{localNewest, localOlder},
				)
				return nil
			},
		})
		tt := newUITester(t, app.View, 1280, 800)
		defer tt.Close()
		settleFrames(tt)

		// Opening Settings must not discard pendingRestore for local.
		app.visitSettings(settingsSecHosts)
		settleFrames(tt)
		app.startLocalEngineNow()
		waitForUI(t, tt, time.Second, "startLocalEngineNow restores localOlder", func() bool {
			return app.activeKey.Peek() == localOlder.Key()
		})
		if !app.settingsOpen.Peek() {
			t.Fatal("startLocalEngineNow from Settings should keep Settings open until user leaves")
		}
		app.leaveSettings()
		settleFrames(tt)
		app.Flush()
		if saved := client.NewPrefsStore(dir).LoadLastSession(); saved != localOlder.Key() {
			t.Fatalf("persisted last session = %+v, want %+v", saved, localOlder.Key())
		}
	})

	t.Run("deleting fallback session preserves cross-host pendingRestore and persistence", func(t *testing.T) {
		dir := t.TempDir()
		store := client.NewPrefsStore(dir)
		if err := store.SaveLastSession(remoteOlder.Key()); err != nil {
			t.Fatal(err)
		}

		c := newAsyncStartupClient(
			[]client.Host{
				{ID: "local", Name: "Local", Kind: client.HostLocal, ConnState: client.ConnConnected},
				{ID: "remote", Name: "Remote", Kind: client.HostRemote, ConnState: client.ConnConnecting},
			},
			map[string][]client.Session{
				"local": {localNewest},
			},
		)

		app := NewApp(c, Options{
			Lang:           LangZH,
			GetLastSession: store.LoadLastSession,
			SetLastSession: store.SaveLastSession,
		})
		tt := newUITester(t, app.View, 1280, 800)
		defer tt.Close()
		settleFrames(tt)

		// Delete the sole local temporary fallback session before remote connects.
		app.deleteSession(localNewest.Key())
		waitForUI(t, tt, time.Second, "local fallback deletion", func() bool {
			return len(c.Sessions("local", "")) == 0 && !app.sessionDeletePending(localNewest.Key())
		})
		app.Flush()
		if saved := client.NewPrefsStore(dir).LoadLastSession(); saved != remoteOlder.Key() {
			t.Fatalf("deleting local fallback wiped remote last_session: got %+v, want %+v", saved, remoteOlder.Key())
		}

		// Remote connects and still restores remoteOlder.
		c.connectHost("remote", []client.Session{remoteNewest, remoteOlder})
		waitForUI(t, tt, time.Second, "restore remoteOlder after deleting local fallback", func() bool {
			return app.activeKey.Peek() == remoteOlder.Key()
		})
	})

	t.Run("stopLocalEngineNow and removeRemoteHost update bootstrap and persistence cleanly", func(t *testing.T) {
		dir := t.TempDir()
		store := client.NewPrefsStore(dir)
		if err := store.SaveLastSession(remoteOlder.Key()); err != nil {
			t.Fatal(err)
		}

		c := newAsyncStartupClient(
			[]client.Host{
				{ID: "local", Name: "Local", Kind: client.HostLocal, ConnState: client.ConnConnected},
				{ID: "remote", Name: "Remote", Kind: client.HostRemote, ConnState: client.ConnConnected},
			},
			map[string][]client.Session{
				"local":  {localNewest},
				"remote": {remoteNewest, remoteOlder},
			},
		)
		// Pretend local is active while remoteOlder is pending restore; stopping local uses pickBootstrapSession.
		app := NewApp(c, Options{
			Lang:           LangZH,
			GetLastSession: store.LoadLastSession,
			SetLastSession: store.SaveLastSession,
			StopLocalEngine: func(_ context.Context) error {
				return c.RemoveHost(context.Background(), "local")
			},
		})
		app.selectSession(localNewest.Key(), false)
		app.pendingRestore = remoteOlder.Key()
		app.stopLocalEngineNow()
		if got := app.activeKey.Peek(); got != remoteOlder.Key() {
			t.Fatalf("stopLocalEngineNow activeKey = %+v, want %+v", got, remoteOlder.Key())
		}
		app.Flush()
		if saved := client.NewPrefsStore(dir).LoadLastSession(); saved != remoteOlder.Key() {
			t.Fatalf("persisted last session after stopLocalEngineNow = %+v, want %+v", saved, remoteOlder.Key())
		}

		// Removing the remaining remote host clears persisted last_session cleanly.
		app.removeRemoteHost("remote")
		app.Flush()
		if saved := client.NewPrefsStore(dir).LoadLastSession(); saved != (client.SessionKey{}) {
			t.Fatalf("expected cleared last_session after removing last host, got %+v", saved)
		}
	})

	t.Run("ghost saved host clears pendingRestore and second connected host provides fallback", func(t *testing.T) {
		dir := t.TempDir()
		store := client.NewPrefsStore(dir)
		if err := store.SaveLastSession(client.SessionKey{HostID: "ghost-remote", SessionID: "s-1"}); err != nil {
			t.Fatal(err)
		}

		c := newAsyncStartupClient(
			[]client.Host{
				{ID: "local", Name: "Local", Kind: client.HostLocal, ConnState: client.ConnOffline},
				{ID: "remote", Name: "Remote", Kind: client.HostRemote, ConnState: client.ConnConnected},
			},
			map[string][]client.Session{
				"remote": {remoteNewest, remoteOlder},
			},
		)

		app := NewApp(c, Options{
			Lang:           LangZH,
			GetLastSession: store.LoadLastSession,
			SetLastSession: store.SaveLastSession,
		})
		if got := app.activeKey.Peek(); got != remoteNewest.Key() {
			t.Fatalf("fallback from second connected host = %+v, want %+v", got, remoteNewest.Key())
		}
		if app.pendingRestore != (client.SessionKey{}) {
			t.Fatalf("expected ghost host pendingRestore cleared, got %+v", app.pendingRestore)
		}
		app.Flush()
		if saved := client.NewPrefsStore(dir).LoadLastSession(); saved != remoteNewest.Key() {
			t.Fatalf("persisted fallback session = %+v, want %+v", saved, remoteNewest.Key())
		}
	})

	t.Run("restoring archived session unfolds sidebar, mobile stays on /hosts, rapid switches coalesce on Flush", func(t *testing.T) {
		dir := t.TempDir()
		store := client.NewPrefsStore(dir)
		if err := store.SaveLastSession(localOlder.Key()); err != nil {
			t.Fatal(err)
		}

		c := newAsyncStartupClient(
			[]client.Host{
				{ID: "local", Name: "Local", Kind: client.HostLocal, ConnState: client.ConnConnected},
			},
			map[string][]client.Session{
				"local": {localNewest, localOlder},
			},
		)

		// Desktop restore opens the archived drawer so the restored session row is visible in the sidebar.
		app := NewApp(&receiptClient{Client: c, archived: []string{localOlder.ID}, calls: make(chan int64, 10)}, Options{
			Lang:           LangZH,
			SidebarStore:   store,
			GetLastSession: store.LoadLastSession,
			SetLastSession: store.SaveLastSession,
		})
		tt := newUITester(t, app.View, 1280, 800)
		settleFrames(tt)
		if got := app.activeKey.Peek(); got != localOlder.Key() {
			t.Fatalf("restored activeKey = %+v, want %+v", got, localOlder.Key())
		}
		if !slices.Contains(app.sidebarPrefs.Peek().OpenShelves, "archived") {
			t.Fatalf("expected archived shelf opened when restoring archived session, openShelves=%v", app.sidebarPrefs.Peek().OpenShelves)
		}
		if !tt.HasText("Local Older") {
			t.Fatalf("expected restored archived session visible in sidebar; texts=%q", tt.Texts())
		}

		// Side-chat opened in main persists its parent session through mountSession.
		sideSess := client.Session{
			ID:                  "side-1",
			HostID:              "local",
			WorkspaceID:         "ws-local",
			SideParentSessionID: localOlder.ID,
			Provider:            client.ProviderCodex,
			Title:               "Side In Main",
		}
		c.mu.Lock()
		c.details[sideSess.Key()] = sideSess
		c.mu.Unlock()
		app.selectSession(sideSess.Key(), false)
		app.Flush()
		if saved := client.NewPrefsStore(dir).LoadLastSession(); saved != localOlder.Key() {
			t.Fatalf("side-chat in main saved %+v, want parent %+v", saved, localOlder.Key())
		}

		// Rapid session switches coalesce cleanly to the final selection on Flush().
		app.selectSession(localNewest.Key(), false)
		app.selectSession(localOlder.Key(), false)
		app.selectSession(localNewest.Key(), false)
		app.selectSession(localOlder.Key(), false)
		tt.Close()
		app.Flush()
		if saved := client.NewPrefsStore(dir).LoadLastSession(); saved != localOlder.Key() {
			t.Fatalf("coalesced final last_session = %+v, want %+v", saved, localOlder.Key())
		}

		// Mobile cold launch keeps /hosts feed while priming activeKey to the restored session.
		appMob := NewApp(c, Options{
			Lang:           LangZH,
			GetLastSession: store.LoadLastSession,
			SetLastSession: store.SaveLastSession,
		})
		ttMob := newUITester(t, appMob.View, 390, 844)
		defer ttMob.Close()
		settleFrames(ttMob)
		if appMob.router.Path() != "/hosts" {
			t.Fatalf("mobile cold launch router.Path() = %q, want /hosts", appMob.router.Path())
		}
		if got := appMob.activeKey.Peek(); got != localOlder.Key() {
			t.Fatalf("mobile primed activeKey = %+v, want %+v", got, localOlder.Key())
		}
	})
}

func TestTabletSafeAreaAppliedOnce(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{InstantStreaming: true}), Options{Lang: LangZH})
	tt := newUITester(t, app.View, 1194, 834)
	defer tt.Close()
	tt.Frame()
	y := func(label string) float32 {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing %s", label)
		}
		return r.Y
	}
	top, bottom := y("新建对话"), y("设置")
	tt.SetInsets(24, 0, 20, 0)
	tt.Frame()
	if dt, db := y("新建对话")-top, bottom-y("设置"); dt != 24 || db != 8 {
		t.Fatalf("sidebar moved by %v at top and %v at bottom, want 24 and 8", dt, db)
	}
	tt.SetInsets(24, 0, 320, 0)
	tt.Frame()
	if db := bottom - y("设置"); db != 320 {
		t.Fatalf("keyboard moved footer by %v", db)
	}

}

func TestDraftModelFollowsHostCatalog(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{})
	h := client.Host{ID: "other", Providers: []client.ProviderCapability{{Provider: client.ProviderPi, Available: true, ModelCatalog: []client.ModelInfo{{ID: "first"}, {ID: "preferred", IsDefault: true}}}}}
	if h.Capability(client.ProviderClaude).Available {
		t.Error("absent provider reported as installed")
	}
	a.provider.Set(string(client.ProviderPi))
	a.model.Set("another-host")
	a.syncDefaultProviderForHost(h)
	if got := a.model.Peek(); got != "preferred" {
		t.Fatal(got)
	}
	prefs := client.DefaultAgentPrefs()
	prefs.DisabledModels[client.ModelPrefKey(client.ProviderPi, "preferred")] = true
	a.agentPrefs.Set(prefs)
	a.syncDefaultProviderForHost(h)
	if got := a.model.Peek(); got != "first" {
		t.Fatalf("disabled default selected: %q", got)
	}
	h.Providers[0].ModelCatalog = nil
	a.syncDefaultProviderForHost(h)
	if got := a.model.Peek(); got != "" {
		t.Fatalf("retained foreign model %q", got)
	}
}

type interruptedRecoverySpyClient struct {
	*client.MockClient
	mu             sync.Mutex
	sentTexts      []string
	sentOpts       []client.SendOptions
	dismissedItems []string
	dismissCh      chan string
}

func (c *interruptedRecoverySpyClient) SendMessage(ctx context.Context, key client.SessionKey, content string, opts client.SendOptions) error {
	c.mu.Lock()
	c.sentTexts = append(c.sentTexts, content)
	c.sentOpts = append(c.sentOpts, opts)
	c.mu.Unlock()
	return c.MockClient.SendMessage(ctx, key, content, opts)
}

func (c *interruptedRecoverySpyClient) DismissInterruptedNotice(ctx context.Context, key client.SessionKey, itemID string) error {
	c.mu.Lock()
	c.dismissedItems = append(c.dismissedItems, itemID)
	c.mu.Unlock()
	err := c.MockClient.DismissInterruptedNotice(ctx, key, itemID)
	if c.dismissCh != nil {
		select {
		case c.dismissCh <- itemID:
		default:
		}
	}
	return err
}

func TestInterruptedTurnRecoveryBar(t *testing.T) {
	base := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	spy := &interruptedRecoverySpyClient{
		MockClient: base,
		dismissCh:  make(chan string, 4),
	}

	app := NewApp(spy, Options{Lang: LangEN})
	tt := newUITester(t, app.View, 1200, 820)
	defer tt.Close()
	settleFrames(tt)

	// Default mock session has a pending approval; injecting an interrupted notice must stay hidden behind approvalDock.
	approvalKey := app.activeKey.Peek()
	if approvalKey.SessionID == "" {
		t.Fatal("expected an active session")
	}
	suppressedRow := newTranscriptRow(client.Item{
		ID:        "item-int-suppressed",
		SessionID: approvalKey.SessionID,
		TurnID:    "turn-int-suppressed",
		Kind:      client.ItemStatusNotice,
		Notice: &client.StatusNotice{
			Title:       "Turn interrupted",
			Detail:      "Engine restarted while this turn was active.",
			IsError:     true,
			Interrupted: true,
		},
	})
	app.rowByID[suppressedRow.id] = suppressedRow
	app.setTranscriptRows(append(slices.Clone(app.rows.Peek()), suppressedRow))
	settleFrames(tt)
	if tt.HasText("Previous turn interrupted") {
		t.Fatal("expected interrupted recovery bar hidden while approval dock is active")
	}

	// Select an idle session to verify the recovery bar lifecycle.
	var idleKey client.SessionKey
	for _, h := range base.Hosts() {
		for _, s := range base.Sessions(h.ID, "") {
			if s.State == client.SessionIdle && s.ActiveTurnID == "" {
				idleKey = s.Key()
				break
			}
		}
		if idleKey.SessionID != "" {
			break
		}
	}
	if idleKey.SessionID == "" {
		t.Fatal("expected an idle mock session")
	}
	selectSessionAndWait(t, tt, app, idleKey, false)
	key := app.activeKey.Peek()

	// Inject an undismissed interrupted turn notice at the end of the transcript.
	noticeRow := newTranscriptRow(client.Item{
		ID:        "item-int-1",
		SessionID: key.SessionID,
		TurnID:    "turn-int-1",
		Kind:      client.ItemStatusNotice,
		Notice: &client.StatusNotice{
			Title:       "Turn interrupted",
			Detail:      "Engine restarted while this turn was active.",
			IsError:     true,
			Interrupted: true,
		},
	})
	rows := append(slices.Clone(app.rows.Peek()), noticeRow)
	app.rowByID[noticeRow.id] = noticeRow
	app.setTranscriptRows(rows)
	settleFrames(tt)

	if !tt.HasText("Previous turn interrupted") || !tt.HasText("Continue") || !tt.HasText("Dismiss") {
		t.Fatalf("expected interrupted recovery bar to render; texts=%v", tt.Texts())
	}

	// Hide when host is offline, show again when reconnected.
	if err := base.SetHostConnState(key.HostID, client.ConnOffline, "network down"); err != nil {
		t.Fatalf("SetHostConnState offline: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "interrupted recovery bar hidden while host is offline", func() bool {
		return !tt.HasText("Previous turn interrupted")
	})
	settleFrames(tt)
	if err := base.SetHostConnState(key.HostID, client.ConnConnected, ""); err != nil {
		t.Fatalf("SetHostConnState online: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "interrupted recovery bar visible again when host reconnects", func() bool {
		return tt.HasText("Previous turn interrupted")
	})
	settleFrames(tt)

	// Hide when project trust dock is active.
	app.projectTrustAsk.Set(projectTrustAsk{HostID: key.HostID, WorkspaceID: "ws-1", Name: "proj", Path: "/tmp/proj"})
	settleFrames(tt)
	if tt.HasText("Previous turn interrupted") {
		t.Fatal("expected interrupted recovery bar hidden while project trust dock is active")
	}
	app.projectTrustAsk.Set(projectTrustAsk{})
	settleFrames(tt)

	// Clicking Continue sends a resume prompt with PreserveDraft=true and keeps unsent composer draft intact.
	app.draft.Set("my unsent follow-up draft")
	settleFrames(tt)
	if err := tt.Click("Continue"); err != nil {
		t.Fatalf("Continue button click failed: %v", err)
	}
	// A new turn was appended after Continue, so the recovery bar must hide and the instant turn settle back to Idle.
	waitForUI(t, tt, 2*time.Second, "Continue turn to hide recovery bar and settle idle", func() bool {
		sess := app.activeSess.Peek()
		return !tt.HasText("Previous turn interrupted") && sess.State == client.SessionIdle && sess.ActiveTurnID == ""
	})
	settleFrames(tt)

	if got := app.draft.Peek(); got != "my unsent follow-up draft" {
		t.Fatalf("Continue overwrote unsent composer draft: got %q", got)
	}
	spy.mu.Lock()
	sentCount := len(spy.sentTexts)
	var sentText string
	var sentOpt client.SendOptions
	if sentCount > 0 {
		sentText = spy.sentTexts[0]
		sentOpt = spy.sentOpts[0]
	}
	spy.mu.Unlock()
	if sentCount != 1 || sentText != app.strPeek().ContinuePrompt || !sentOpt.PreserveDraft {
		t.Fatalf("unexpected Continue dispatch: count=%d text=%q opts=%+v", sentCount, sentText, sentOpt)
	}

	// Legacy notice (lacking Interrupted=true, matching Title=="Turn interrupted") is also recoverable,
	// and clicking Dismiss hides the bar while keeping the passive transcript notice as history.
	legacyRow := newTranscriptRow(client.Item{
		ID:        "item-int-legacy",
		SessionID: key.SessionID,
		TurnID:    "turn-int-legacy",
		Kind:      client.ItemStatusNotice,
		Notice: &client.StatusNotice{
			Title:   "Turn interrupted",
			Detail:  "Engine restarted while this turn was active.",
			IsError: true,
		},
	})
	rows = append(slices.Clone(app.rows.Peek()), legacyRow)
	app.rowByID[legacyRow.id] = legacyRow
	app.setTranscriptRows(rows)
	settleFrames(tt)

	if !tt.HasText("Previous turn interrupted") {
		t.Fatal("expected legacy Turn interrupted notice to show recovery bar")
	}

	if err := tt.Click("Dismiss"); err != nil {
		t.Fatalf("Dismiss button click failed: %v", err)
	}
	select {
	case gotID := <-spy.dismissCh:
		if gotID != legacyRow.id {
			t.Fatalf("DismissInterruptedNotice itemID = %q, want %q", gotID, legacyRow.id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for DismissInterruptedNotice call")
	}
	// Simulate Engine's EventItemCompleted updating the notice payload to Dismissed=true.
	n := legacyRow.notice.Peek()
	n.Interrupted = true
	n.Dismissed = true
	legacyRow.notice.Set(n)
	settleFrames(tt)

	if tt.HasText("Previous turn interrupted") {
		t.Fatal("expected interrupted recovery bar hidden after Dismiss")
	}
	if !tt.HasText("Turn interrupted") {
		t.Fatal("expected passive Turn interrupted notice to remain in transcript history")
	}
}
