package ui

import (
	"context"
	"fmt"
	"image"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
)

func TestMarkdownPlainTextStripsSyntax(t *testing.T) {
	cases := []struct {
		name      string
		src       string
		streaming bool
		want      []string
		unwant    []string
	}{
		{
			name:   "emphasis and links strip markup and destinations",
			src:    "检查 **超时重试** 与 ~~旧逻辑~~，见 [部署文档](https://secret.example.invalid/hidden-path)。",
			want:   []string{"超时重试", "旧逻辑", "部署文档"},
			unwant: []string{"**", "~~", "secret.example.invalid", "hidden-path"},
		},
		{
			name:   "autolink keeps visible address",
			src:    "访问 <https://docs.example.com/guide> 查看详情",
			want:   []string{"https://docs.example.com/guide", "查看详情"},
			unwant: []string{"<", ">"},
		},
		{
			name:   "inline code and fenced code block keep code body and strip fence",
			src:    "运行 `go test ./...` 或：\n```bash\nshoalctl status --json\n```",
			want:   []string{"go test ./...", "shoalctl status --json"},
			unwant: []string{"```", "```bash"},
		},
		{
			name:   "headings quotes lists and tables",
			src:    "### 故障排查\n\n> 第一条结论\n\n- 列表项 A\n- 列表项 B\n\n| 列一 | 列二 |\n| --- | --- |\n| 单元格甲 | 单元格乙 |",
			want:   []string{"故障排查", "第一条结论", "列表项 A", "单元格甲", "单元格乙"},
			unwant: []string{"###", "---", "|"},
		},
		{
			name:      "streaming unclosed emphasis strips opening markers",
			src:       "正在分析 **网络抖动原因",
			streaming: true,
			want:      []string{"正在分析", "网络抖动原因"},
			unwant:    []string{"**"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := markdownPlainText(tc.src, tc.streaming)
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Errorf("markdownPlainText(%q) = %q, expected to contain %q", tc.src, got, w)
				}
			}
			for _, u := range tc.unwant {
				if strings.Contains(got, u) {
					t.Errorf("markdownPlainText(%q) = %q, should not contain %q", tc.src, got, u)
				}
			}
		})
	}
}

func seedFindConversation(t *testing.T, lang Lang) (*App, *client.MockClient, client.SessionKey, [3]string) {
	t.Helper()
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mc, Options{Lang: lang, Theme: ThemeLight})
	key := app.activeKey.Peek()
	if key.SessionID == "" {
		t.Fatal("expected an active session in mock client")
	}

	var items []client.Item
	hitIDs := [3]string{"find-hit-1", "find-hit-2", "find-hit-3"}

	items = append(items, client.Item{
		ID:       hitIDs[0],
		TurnID:   "ft-1",
		Kind:     client.ItemUserMessage,
		Markdown: "请排查第一个 **超时重试** 问题，参考 [工单说明](https://hidden.example.invalid/only-in-url)。",
	})
	items = append(items, client.Item{
		ID:       "find-think-ignored",
		TurnID:   "ft-1",
		Kind:     client.ItemThinking,
		Markdown: "内部思考：这里也提到了 超时重试 和 TimeoutError，但不应该被搜到。",
	})
	items = append(items, client.Item{
		ID:     "find-tool-ignored",
		TurnID: "ft-1",
		Kind:   client.ItemToolCall,
		Tool: &client.ToolCall{
			Name:    "bash",
			Summary: "grep 超时重试",
			Command: "grep 超时重试 app.log",
			Output:  "TimeoutError 超时重试",
			Status:  client.ToolDone,
		},
	})
	for i := 1; i <= 18; i++ {
		items = append(items, client.Item{
			ID:       fmt.Sprintf("find-filler-a-%02d", i),
			TurnID:   fmt.Sprintf("ft-fa-%d", i),
			Kind:     client.ItemAssistantMessage,
			Markdown: fmt.Sprintf("中间普通说明段落 #%d，用于撑开对话高度以测试虚拟列表滚动定位。", i),
		})
	}
	items = append(items, client.Item{
		ID:       hitIDs[1],
		TurnID:   "ft-2",
		Kind:     client.ItemAssistantMessage,
		Markdown: "第二处结论：触发了 `TimeoutError`，建议增加 **超时重试** 退避间隔。",
	})
	for i := 1; i <= 18; i++ {
		items = append(items, client.Item{
			ID:       fmt.Sprintf("find-filler-b-%02d", i),
			TurnID:   fmt.Sprintf("ft-fb-%d", i),
			Kind:     client.ItemAssistantMessage,
			Markdown: fmt.Sprintf("后续普通说明段落 #%d，继续拉远两条命中消息之间的滚动距离。", i),
		})
	}
	items = append(items, client.Item{
		ID:       hitIDs[2],
		TurnID:   "ft-3",
		Kind:     client.ItemAssistantMessage,
		Markdown: "第三处命令示例：\n```sh\nshoalctl retry --reason 超时重试 --code timeouterror\n```",
	})

	sess := app.activeSess.Peek()
	app.mountSession(key, sess, items, nil, false)
	return app, mc, key, hitIDs
}

func rowVisibleInList(app *App, rowID string) bool {
	if app.listEl == nil || !app.listEl.Valid() {
		return false
	}
	first, last := app.listEl.Visible()
	display := myui.Untrack(app.displayRows)
	for i, r := range display {
		if r != nil && r.id == rowID {
			return i >= first && i <= last
		}
	}
	return false
}

func TestFindBarWorkflowAndNavigation(t *testing.T) {
	app, _, _, hitIDs := seedFindConversation(t, LangZH)
	tt := newUITester(t, app.View, 1200, 760)
	defer tt.Close()
	settleFrames(tt)

	// Open find bar via Cmd+F (Ctrl+F on Windows/Linux).
	tt.Key(myui.Cmd, myui.KeyF)
	waitForUI(t, tt, 2*time.Second, "find bar opened and indexed", func() bool {
		return app.find.open.Peek() && !app.find.indexing.Peek() && app.find.inputEl != nil && app.find.inputEl.Focused()
	})
	settleFrames(tt)

	// 1 ASCII character shows the short-query hint and does not search (Prev/Next stay disabled).
	tt.Type("a")
	settleFrames(tt)
	if len(app.find.matches.Peek()) != 0 || app.find.activeRowID.Peek() != "" {
		t.Fatalf("1 ASCII character should not trigger search; matches=%v active=%q", app.find.matches.Peek(), app.find.activeRowID.Peek())
	}
	if !slices.Contains(tt.Texts(), "至少输入 2 个字符") {
		t.Fatalf("1 ASCII character should show ZH short-query hint; texts=%v", tt.Texts())
	}
	app.lang.Set(LangEN)
	settleFrames(tt)
	if !slices.Contains(tt.Texts(), "Type 2+ chars") {
		t.Fatalf("1 ASCII character should show EN short-query hint; texts=%v", tt.Texts())
	}
	app.lang.Set(LangZH)
	settleFrames(tt)
	// Clicking disabled Next/Prev must be a no-op.
	_ = tt.Click("下一个")
	settleFrames(tt)
	if app.find.activeRowID.Peek() != "" {
		t.Fatalf("clicking disabled Next should not select a match; active=%q", app.find.activeRowID.Peek())
	}

	// 1 CJK character immediately triggers search, updates count to 1 / 3, and enables navigation.
	app.find.query.Set("")
	settleFrames(tt)
	tt.Key(myui.Cmd, myui.KeyF)
	settleFrames(tt)
	tt.Type("超")
	waitForUI(t, tt, 2*time.Second, "1-rune CJK match count 1 / 3", func() bool {
		return slices.Contains(tt.Texts(), "1 / 3")
	})
	settleFrames(tt)
	if got := app.find.activeRowID.Peek(); got != hitIDs[0] {
		t.Fatalf("1-rune CJK first match activeRowID = %q, want %q", got, hitIDs[0])
	}

	// Complete the 2-character Chinese query "超时" -> 3 hits (tool card & thinking block excluded).
	tt.Type("时")
	waitForUI(t, tt, 2*time.Second, "match count 1 / 3", func() bool {
		return slices.Contains(tt.Texts(), "1 / 3")
	})
	settleFrames(tt)
	if got := app.find.activeRowID.Peek(); got != hitIDs[0] {
		t.Fatalf("first match activeRowID = %q, want %q", got, hitIDs[0])
	}
	if !rowVisibleInList(app, hitIDs[0]) {
		t.Fatalf("expected first match %q to scroll into view", hitIDs[0])
	}

	// Enter advances to 2 / 3, then 3 / 3, then wraps to 1 / 3.
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if !slices.Contains(tt.Texts(), "2 / 3") || app.find.activeRowID.Peek() != hitIDs[1] {
		t.Fatalf("after Enter expected 2 / 3 on %q, got active=%q texts=%v", hitIDs[1], app.find.activeRowID.Peek(), tt.Texts())
	}
	if !rowVisibleInList(app, hitIDs[1]) {
		t.Fatalf("expected second match %q to scroll into view", hitIDs[1])
	}

	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if !slices.Contains(tt.Texts(), "3 / 3") || app.find.activeRowID.Peek() != hitIDs[2] {
		t.Fatalf("after 2nd Enter expected 3 / 3 on %q, got active=%q", hitIDs[2], app.find.activeRowID.Peek())
	}
	if !rowVisibleInList(app, hitIDs[2]) {
		t.Fatalf("expected third match %q to scroll into view", hitIDs[2])
	}

	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if !slices.Contains(tt.Texts(), "1 / 3") || app.find.activeRowID.Peek() != hitIDs[0] {
		t.Fatalf("after wrapping Enter expected 1 / 3 on %q, got active=%q", hitIDs[0], app.find.activeRowID.Peek())
	}

	// Shift+Enter steps backward and wraps from 1 / 3 to 3 / 3.
	tt.Key(myui.Shift, myui.KeyEnter)
	settleFrames(tt)
	if !slices.Contains(tt.Texts(), "3 / 3") || app.find.activeRowID.Peek() != hitIDs[2] {
		t.Fatalf("after Shift+Enter expected 3 / 3 on %q, got active=%q", hitIDs[2], app.find.activeRowID.Peek())
	}

	// Clicking the "上一个" and "下一个" buttons navigates matches as well.
	if err := tt.Click("上一个"); err != nil {
		t.Fatalf("failed to click 上一个 button: %v", err)
	}
	settleFrames(tt)
	if !slices.Contains(tt.Texts(), "2 / 3") || app.find.activeRowID.Peek() != hitIDs[1] {
		t.Fatalf("after clicking 上一个 expected 2 / 3 on %q, got active=%q", hitIDs[1], app.find.activeRowID.Peek())
	}
	if err := tt.Click("下一个"); err != nil {
		t.Fatalf("failed to click 下一个 button: %v", err)
	}
	settleFrames(tt)
	if !slices.Contains(tt.Texts(), "3 / 3") || app.find.activeRowID.Peek() != hitIDs[2] {
		t.Fatalf("after clicking 下一个 expected 3 / 3 on %q, got active=%q", hitIDs[2], app.find.activeRowID.Peek())
	}

	// Case-insensitive search matches both "TimeoutError" and "timeouterror", excluding thinking & tool rows.
	// Current active row (hitIDs[2]) also contains "timeouterror", so refining stays on it (2 / 2) without jumping,
	// and Enter wraps cleanly to 1 / 2 (hitIDs[1]).
	app.find.query.Set("TIMEOUTERROR")
	settleFrames(tt)
	if !slices.Contains(tt.Texts(), "2 / 2") || app.find.activeRowID.Peek() != hitIDs[2] {
		t.Fatalf("case-insensitive query expected 2 / 2 on %q, got active=%q texts=%v", hitIDs[2], app.find.activeRowID.Peek(), tt.Texts())
	}
	tt.Key(myui.Cmd, myui.KeyF)
	settleFrames(tt)
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if !slices.Contains(tt.Texts(), "1 / 2") || app.find.activeRowID.Peek() != hitIDs[1] {
		t.Fatalf("case-insensitive query after Enter expected 1 / 2 on %q, got active=%q texts=%v", hitIDs[1], app.find.activeRowID.Peek(), tt.Texts())
	}

	// Markdown syntax and link URLs must NOT match.
	app.find.query.Set("only-in-url")
	settleFrames(tt)
	if !slices.Contains(tt.Texts(), "没有找到") || app.find.activeRowID.Peek() != "" {
		t.Fatalf("hidden link URL should report 没有找到; active=%q texts=%v", app.find.activeRowID.Peek(), tt.Texts())
	}

	// English locale copy for no matches.
	app.lang.Set(LangEN)
	settleFrames(tt)
	if !slices.Contains(tt.Texts(), "No matches") {
		t.Fatalf("expected English no-match copy 'No matches'; texts=%v", tt.Texts())
	}
	app.lang.Set(LangZH)
	settleFrames(tt)

	// Re-select a match, then press Esc -> closes find bar, clears highlight, focuses composer.
	app.find.query.Set("超时")
	settleFrames(tt)
	if app.find.activeRowID.Peek() == "" {
		t.Fatal("expected active match before Esc")
	}
	tt.Key(myui.Cmd, myui.KeyF) // refocus find input
	settleFrames(tt)
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)
	if app.find.open.Peek() {
		t.Fatal("expected Esc to close find bar")
	}
	if app.find.activeRowID.Peek() != "" || len(app.find.matches.Peek()) != 0 {
		t.Fatalf("expected Esc to clear highlights; active=%q matches=%v", app.find.activeRowID.Peek(), app.find.matches.Peek())
	}
	if app.composerEl == nil || !app.composerEl.Focused() {
		t.Fatal("expected Esc to return focus to composer")
	}

	// Reopen with Cmd+F (query preserved and selected), focus "下一个" button, and verify Esc on bar still closes.
	tt.Key(myui.Cmd, myui.KeyF)
	settleFrames(tt)
	if !app.find.open.Peek() || !slices.Contains(tt.Texts(), "1 / 3") {
		t.Fatalf("expected reopening Cmd+F to restore matches; open=%v texts=%v", app.find.open.Peek(), tt.Texts())
	}
	if err := tt.Focus("下一个"); err != nil {
		t.Fatalf("focus 下一个: %v", err)
	}
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)
	if app.find.open.Peek() || app.find.activeRowID.Peek() != "" {
		t.Fatalf("expected Esc while button focused to close find bar; open=%v active=%q", app.find.open.Peek(), app.find.activeRowID.Peek())
	}
	if app.composerEl == nil || !app.composerEl.Focused() {
		t.Fatal("expected Esc from bar button to return focus to composer")
	}

	// Reopen and close via the 关闭 button.
	tt.Key(myui.Cmd, myui.KeyF)
	settleFrames(tt)
	if err := tt.Click("关闭"); err != nil {
		t.Fatalf("click 关闭: %v", err)
	}
	settleFrames(tt)
	if app.find.open.Peek() || app.find.activeRowID.Peek() != "" {
		t.Fatalf("expected 关闭 button to close find bar and clear highlight; open=%v active=%q", app.find.open.Peek(), app.find.activeRowID.Peek())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", u)
	}
}

func TestFindBarBackgroundIndexingNotice(t *testing.T) {
	app, _, _, _ := seedFindConversation(t, LangZH)
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	app.find.beforeIndexBatch = func() {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
	}

	tt := newUITester(t, app.View, 1100, 720)
	defer tt.Close()
	settleFrames(tt)

	tt.Key(myui.Cmd, myui.KeyF)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("background indexing goroutine did not start")
	}
	settleFrames(tt)
	if !slices.Contains(tt.Texts(), "正在为对话建立索引，结果可能不全") {
		t.Fatalf("expected ZH indexing notice while indexing is running; texts=%v", tt.Texts())
	}
	app.lang.Set(LangEN)
	settleFrames(tt)
	if !slices.Contains(tt.Texts(), "Indexing conversation, results may be incomplete") {
		t.Fatalf("expected EN indexing notice while indexing is running; texts=%v", tt.Texts())
	}
	app.lang.Set(LangZH)
	app.find.query.Set("超时")
	settleFrames(tt)

	close(release)
	waitForUI(t, tt, 2*time.Second, "indexing finishes and populates matches", func() bool {
		return !app.find.indexing.Peek() && slices.Contains(tt.Texts(), "1 / 3")
	})
	settleFrames(tt)
	if slices.Contains(tt.Texts(), "正在为对话建立索引，结果可能不全") {
		t.Fatalf("indexing notice should hide after indexing completes; texts=%v", tt.Texts())
	}
}

func TestFindBarStreamingLastRow(t *testing.T) {
	app, _, key, _ := seedFindConversation(t, LangZH)
	tt := newUITester(t, app.View, 1100, 720)
	defer tt.Close()
	settleFrames(tt)

	tt.Key(myui.Cmd, myui.KeyF)
	waitForUI(t, tt, 2*time.Second, "initial indexing done", func() bool {
		return app.find.open.Peek() && !app.find.indexing.Peek()
	})
	app.find.query.Set("流式命中")
	settleFrames(tt)
	if !slices.Contains(tt.Texts(), "没有找到") {
		t.Fatalf("expected no match before streaming text arrives; texts=%v", tt.Texts())
	}

	// Add a streaming assistant message and deliver deltas.
	streamItem := client.Item{
		ID:        "stream-tail",
		TurnID:    "ft-stream",
		Kind:      client.ItemAssistantMessage,
		Markdown:  "正在输出 ",
		Streaming: true,
	}
	app.applyEvent(client.Event{Kind: client.EventItemAdded, HostID: key.HostID, SessionID: key.SessionID, ItemID: streamItem.ID, Item: &streamItem})
	streamDelta := streamItem
	streamDelta.Markdown = "正在输出 **流式命中"
	app.applyEvent(client.Event{Kind: client.EventItemDelta, HostID: key.HostID, SessionID: key.SessionID, ItemID: streamItem.ID, Item: &streamDelta})

	waitForUI(t, tt, 2*time.Second, "streaming row matched", func() bool {
		return slices.Contains(tt.Texts(), "1 / 1") && app.find.activeRowID.Peek() == "stream-tail"
	})

	streamDone := streamDelta
	streamDone.Markdown = "正在输出 **流式命中** 完成。"
	streamDone.Streaming = false
	app.applyEvent(client.Event{Kind: client.EventItemCompleted, HostID: key.HostID, SessionID: key.SessionID, ItemID: streamItem.ID, Item: &streamDone})
	waitForUI(t, tt, 2*time.Second, "completed streaming row remains matched", func() bool {
		return !app.find.buildRunning && app.find.activeRowID.Peek() == "stream-tail" && slices.Contains(tt.Texts(), "1 / 1")
	})
}

func TestFindBarSessionSwitchAndMobileDisabled(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mc, Options{Lang: LangZH, Theme: ThemeLight})
	sessions := mc.Sessions("local-mac", "")
	if len(sessions) < 2 {
		t.Fatal("expected at least 2 sessions in mock client")
	}

	tt := newUITester(t, app.View, 1100, 720)
	defer tt.Close()
	settleFrames(tt)

	tt.Key(myui.Cmd, myui.KeyF)
	waitForUI(t, tt, 2*time.Second, "find bar open", func() bool {
		return app.find.open.Peek() && !app.find.indexing.Peek()
	})
	app.find.query.Set("Shoal")
	settleFrames(tt)

	// Switch to another session -> find bar closes and clears query & highlight.
	var other client.SessionKey
	cur := app.activeKey.Peek()
	for _, s := range sessions {
		if s.Key() != cur && s.ParentSessionID == "" {
			other = s.Key()
			break
		}
	}
	if other.SessionID == "" {
		t.Fatal("could not find a second top-level session")
	}
	selectSessionAndWait(t, tt, app, other, false)
	if app.find.open.Peek() || app.find.query.Peek() != "" || app.find.activeRowID.Peek() != "" {
		t.Fatalf("expected session switch to close and reset find bar; open=%v query=%q active=%q",
			app.find.open.Peek(), app.find.query.Peek(), app.find.activeRowID.Peek())
	}

	// Mobile width (< 640 DIP): Cmd+F must not open find bar.
	mobApp := NewApp(mc, Options{Lang: LangZH, Theme: ThemeLight})
	mtt := newUITester(t, mobApp.View, 390, 844)
	defer mtt.Close()
	settleFrames(mtt)
	mtt.Key(myui.Cmd, myui.KeyF)
	settleFrames(mtt)
	if mobApp.find.open.Peek() {
		t.Fatal("expected Cmd+F to be disabled on mobile layout")
	}
}

func TestFindBarNarrowWindowThemesAndThousandMessagePerf(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mc, Options{Lang: LangZH, Theme: ThemeDark})
	app.selectSession(client.SessionKey{HostID: "local-mac", SessionID: "sess-long-history"}, false)

	// Narrow desktop/tablet window (680x720) in Dark theme.
	tt := newUITester(t, app.View, 680, 720)
	defer tt.Close()
	settleFrames(tt)

	indexStart := time.Now()
	tt.Key(myui.Cmd, myui.KeyF)
	waitForUI(t, tt, 5*time.Second, "1000-message index build completes", func() bool {
		return app.find.open.Peek() && !app.find.indexing.Peek() && len(app.find.cache) == 1000
	})
	indexElapsed := time.Since(indexStart)

	queryStart := time.Now()
	app.find.query.Set("第 200 条")
	tt.Frame()
	queryElapsed := time.Since(queryStart)
	settleFrames(tt)
	t.Logf("1000-message mock: background index=%v, query-to-result=%v", indexElapsed, queryElapsed)

	if !slices.Contains(tt.Texts(), "1 / 1") || app.find.activeRowID.Peek() != "long-0200" {
		t.Fatalf("expected 1 / 1 match on long-0200; active=%q texts=%v", app.find.activeRowID.Peek(), tt.Texts())
	}
	if !rowVisibleInList(app, "long-0200") {
		t.Fatal("expected long-0200 to scroll into view in 1000-message list")
	}
	if queryElapsed > 250*time.Millisecond {
		t.Fatalf("query-to-result took %v, expected < 250ms", queryElapsed)
	}

	// Verify narrow window keeps all find bar action buttons inside viewport bounds in both themes.
	for _, theme := range []ThemeMode{ThemeDark, ThemeLight} {
		app.themeMode.Set(theme)
		settleFrames(tt)
		for _, label := range []string{"上一个", "下一个", "关闭"} {
			rc, ok := tt.Find(label)
			if !ok {
				t.Fatalf("theme %v: missing find bar control %q", theme, label)
			}
			if rc.X < 0 || rc.X+rc.W > 680 {
				t.Fatalf("theme %v: find bar control %q clipped outside 680px window: %+v", theme, label, rc)
			}
		}
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", u)
	}
}

func countWarmHighlightDeltaPixels(base, img *image.RGBA, rc myui.Rect) int {
	b := base.Bounds().Intersect(img.Bounds())
	x0 := max(b.Min.X, int(rc.X))
	y0 := max(b.Min.Y, int(rc.Y))
	x1 := min(b.Max.X, int(rc.X+rc.W))
	y1 := min(b.Max.Y, int(rc.Y+rc.H))
	n := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			bc := base.RGBAAt(x, y)
			c := img.RGBAAt(x, y)
			if c == bc {
				continue
			}
			// Amber/yellow inline marks tint pixels distinctly warmer than the unhighlighted
			// baseline, filtering out static ClearType subpixel fringes on unchanged glyphs.
			cRB := int(c.R) - int(c.B)
			cGB := int(c.G) - int(c.B)
			dRB := cRB - (int(bc.R) - int(bc.B))
			dGB := cGB - (int(bc.G) - int(bc.B))
			if cRB >= 25 && cGB >= 12 && dRB >= 25 && dGB >= 12 {
				n++
			}
		}
	}
	return n
}

func TestFindBarInlineHighlightOnly(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mc, Options{Lang: LangZH, Theme: ThemeLight})
	key := app.activeKey.Peek()
	sess := app.activeSess.Peek()

	// Mount non-matching lead-in messages first so the floating top-right find bar never overlaps
	// userRect (otherwise find bar input/counter text updates add Windows ClearType subpixel deltas
	// inside userRect). Use an explicit newline so the unmatched first line never depends on
	// platform font metrics or CJK line wrapping.
	userText := "这是一段非常长的前置说明文字用来确保整条消息行不会被涂满底色。\n第二行末尾出现 靶心词。"
	asstText := "这是一段非常长的助手回复前缀说明文字用来验证只有搜索词本身高亮，末尾出现 **靶心词**。"
	app.mountSession(key, sess, []client.Item{
		{ID: "hl-pad-user", TurnID: "t-0", Kind: client.ItemUserMessage, Markdown: "前置占位消息一，用于把待测消息移出右上角悬浮查找栏的覆盖区域。"},
		{ID: "hl-pad-asst", TurnID: "t-0", Kind: client.ItemAssistantMessage, Markdown: "前置占位回复一，确保后续待测气泡与顶部悬浮查找栏在纵向上完全分离。"},
		{ID: "hl-user", TurnID: "t-1", Kind: client.ItemUserMessage, Markdown: userText},
		{ID: "hl-asst", TurnID: "t-1", Kind: client.ItemAssistantMessage, Markdown: asstText},
	}, nil, false)

	tt := newUITester(t, app.View, 1100, 720)
	defer tt.Close()
	settleFrames(tt)
	imgBeforeOpen := tt.Image()

	tt.Key(myui.Cmd, myui.KeyF)
	waitForUI(t, tt, 2*time.Second, "find bar indexed", func() bool {
		return app.find.open.Peek() && !app.find.indexing.Peek()
	})
	// Let the find bar enter transition settle before capturing the unhighlighted baseline.
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	asstRectBase, okABase := tt.Find("这是一段非常长的助手回复前缀说明文字用来验证只有搜索词本身高亮，末尾出现 靶心词。")
	if !okABase {
		t.Fatalf("expected assistant message before search; texts=%v", tt.Texts())
	}
	imgBase := tt.Image()

	app.find.query.Set("靶心词")
	settleFrames(tt)
	// Advance once more for TextHighlight post-layout paint pass.
	tt.Advance(20 * time.Millisecond)
	settleFrames(tt)

	if !slices.Contains(tt.Texts(), "1 / 2") {
		t.Fatalf("expected 1 / 2 matches; texts=%v", tt.Texts())
	}
	if app.rowByID["hl-user"].expanded.Peek() {
		t.Fatalf("short non-truncated user message must not be marked expanded on find; texts=%v", tt.Texts())
	}
	if tt.HasText(app.str().ShowFewerLines) {
		t.Fatalf("short non-truncated user message must not show %q button on find; texts=%v", app.str().ShowFewerLines, tt.Texts())
	}

	userRect, okU := tt.Find(userText)
	asstRect, okA := tt.Find("这是一段非常长的助手回复前缀说明文字用来验证只有搜索词本身高亮，末尾出现 靶心词。")
	closeRect, okC := tt.Find("关闭")
	if !okU || !okA || !okC {
		t.Fatalf("expected both message texts and find bar close button in tester; okU=%v okA=%v okC=%v texts=%v", okU, okA, okC, tt.Texts())
	}
	if asstRect.Y != asstRectBase.Y {
		t.Fatalf("expected assistant message Y to stay at %v after highlighting short user message, got %v (delta=%v)", asstRectBase.Y, asstRect.Y, asstRect.Y-asstRectBase.Y)
	}
	if closeRect.Y+closeRect.H+16 >= userRect.Y {
		t.Fatalf("expected user message %+v strictly below floating find bar close button %+v", userRect, closeRect)
	}

	img := tt.Image()
	userHL := countWarmHighlightDeltaPixels(imgBase, img, userRect)
	asstHL := countWarmHighlightDeltaPixels(imgBase, img, asstRect)
	if userHL == 0 {
		t.Fatalf("expected inline highlight pixels inside user message rect %+v, got 0", userRect)
	}
	if asstHL == 0 {
		t.Fatalf("expected inline highlight pixels inside assistant message rect %+v, got 0", asstRect)
	}

	// Verify only the short searched term is highlighted (small fraction of each message rect,
	// and 0 highlight pixels on the unmatched first line), never the full conversation row.
	userArea := int(userRect.W * userRect.H)
	asstArea := int(asstRect.W * asstRect.H)
	t.Logf("inline highlight delta pixels: user=%d/%d (%.2f%%) asst=%d/%d (%.2f%%)",
		userHL, userArea, float64(userHL)*100/float64(userArea),
		asstHL, asstArea, float64(asstHL)*100/float64(asstArea))
	if userHL*5 >= userArea {
		t.Fatalf("user highlight covers too much area (%d / %d px); expected inline term only", userHL, userArea)
	}
	if asstHL*5 >= asstArea {
		t.Fatalf("assistant highlight covers too much area (%d / %d px); expected inline term only", asstHL, asstArea)
	}
	// Keep safe vertical clearance above the second line's rounded highlight pill.
	userTopLine := myui.Rect{X: userRect.X, Y: userRect.Y, W: userRect.W, H: userRect.H * 0.35}
	asstLeftHalf := myui.Rect{X: asstRect.X, Y: asstRect.Y, W: asstRect.W * 0.45, H: asstRect.H * 0.4}
	if got := countWarmHighlightDeltaPixels(imgBase, img, userTopLine); got != 0 {
		t.Fatalf("expected 0 highlight pixels on unmatched user first line %+v, got %d", userTopLine, got)
	}
	if got := countWarmHighlightDeltaPixels(imgBase, img, asstLeftHalf); got != 0 {
		t.Fatalf("expected 0 highlight pixels on unmatched assistant prefix %+v, got %d", asstLeftHalf, got)
	}
	// Also verify the empty canvas margin to the left of the right-aligned user bubble is untouched.
	rowLeftMargin := myui.Rect{X: asstRect.X, Y: userRect.Y, W: max(0, userRect.X-asstRect.X-8), H: userRect.H}
	if rowLeftMargin.W > 10 {
		if got := countWarmHighlightDeltaPixels(imgBase, img, rowLeftMargin); got != 0 {
			t.Fatalf("expected 0 highlight pixels in empty margin left of user bubble %+v, got %d", rowLeftMargin, got)
		}
	}

	// Closing the find bar must clear all inline highlight pixels.
	tt.Key(myui.Cmd, myui.KeyF)
	settleFrames(tt)
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)

	imgClosed := tt.Image()
	if got := countWarmHighlightDeltaPixels(imgBeforeOpen, imgClosed, userRect); got != 0 {
		t.Fatalf("expected 0 highlight pixels in user message after closing find bar, got %d", got)
	}
	if got := countWarmHighlightDeltaPixels(imgBeforeOpen, imgClosed, asstRect); got != 0 {
		t.Fatalf("expected 0 highlight pixels in assistant message after closing find bar, got %d", got)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", u)
	}
}

func TestIsFindQueryActiveScripts(t *testing.T) {
	cases := []struct {
		query string
		want  bool
	}{
		{"", false},
		{"   ", false},
		{"a", false},
		{"1", false},
		{"a ", false},
		{"ab", true},
		{"12", true},
		{"超", true},
		{"超 ", true},
		{"あ", true},
		{"ア", true},
		{"한", true},
		{"超时", true},
	}
	for _, tc := range cases {
		got := isFindQueryActive(normalizeFindQuery(tc.query))
		if got != tc.want {
			t.Errorf("isFindQueryActive(normalizeFindQuery(%q)) = %v, want %v", tc.query, got, tc.want)
		}
	}
}

func TestFindBarAutoExpandsFoldedUserMessage(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mc, Options{Lang: LangZH, Theme: ThemeLight})
	key := app.activeKey.Peek()
	sess := app.activeSess.Peek()

	longUserLog := strings.Join([]string{
		"line 01: connecting to wss://api.shoal.dev/v1/stream",
		"line 02: handshake complete (101 Switching Protocols)",
		"line 03: heartbeat ping sent (seq=14)",
		"line 04: heartbeat ping sent (seq=15)",
		"line 05: warn: pong timeout exceeded (10000ms)",
		"line 06: closing socket code=1006 reason=\"abnormal closure\"",
		"line 07: retry_error: 连接超时 (attempt=1, backoff=1000ms)",
		"line 08: scheduling reconnect in 1000ms...",
		"line 09: reconnect backoff jitter applied",
		"line 10: awaiting next heartbeat",
	}, "\n")

	app.mountSession(key, sess, []client.Item{
		{ID: "folded-user-1", TurnID: "t-1", Kind: client.ItemUserMessage, Markdown: longUserLog},
		{ID: "asst-1", TurnID: "t-1", Kind: client.ItemAssistantMessage, Markdown: "收到日志，我来检查重连退避逻辑。"},
	}, nil, false)

	tt := newUITester(t, app.View, 1100, 720)
	defer tt.Close()
	settleFrames(tt)

	userRow := app.rowByID["folded-user-1"]
	if userRow == nil {
		t.Fatal("expected folded-user-1 row")
	}
	if userRow.expanded.Peek() {
		t.Fatal("expected long user message to start collapsed")
	}

	tt.Key(myui.Cmd, myui.KeyF)
	waitForUI(t, tt, 2*time.Second, "find bar opened and indexed", func() bool {
		return app.find.open.Peek() && !app.find.indexing.Peek()
	})
	tt.Type("超")
	waitForUI(t, tt, 2*time.Second, "1-rune CJK match expands folded user message", func() bool {
		return slices.Contains(tt.Texts(), "1 / 1") && app.find.activeRowID.Peek() == "folded-user-1"
	})
	settleFrames(tt)

	if !userRow.expanded.Peek() {
		t.Fatal("expected scrollToFindRow to auto-expand folded user message")
	}
	if !rowVisibleInList(app, "folded-user-1") {
		t.Fatal("expected expanded user message row to be visible in list")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", u)
	}
}

func TestFindBarDeferredExpandOffscreenUserMessageRecenters(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mc, Options{Lang: LangZH, Theme: ThemeLight})
	key := app.activeKey.Peek()
	sess := app.activeSess.Peek()

	var lines []string
	for i := 1; i <= 40; i++ {
		if i == 35 {
			lines = append(lines, fmt.Sprintf("line %02d: 唯一命中 靶心词 位于折叠线下方深处", i))
		} else {
			lines = append(lines, fmt.Sprintf("line %02d: ordinary log entry payload seq=%d", i, i))
		}
	}
	longUserLog := strings.Join(lines, "\n")

	var items []client.Item
	// Add lead-in replies before the folded user message so ScrollTo(i, s.Center) places the
	// collapsed bubble near mid-viewport instead of clamping to scrollTop=0 (without re-centering,
	// expanding downward would push line 35 below the 720px viewport).
	for i := 1; i <= 20; i++ {
		items = append(items, client.Item{
			ID:       fmt.Sprintf("lead-asst-%02d", i),
			TurnID:   fmt.Sprintf("t-lead-%d", i),
			Kind:     client.ItemAssistantMessage,
			Markdown: fmt.Sprintf("第 %d 条前置占位回复。", i),
		})
	}
	items = append(items, client.Item{
		ID:       "offscreen-folded-user",
		TurnID:   "t-target",
		Kind:     client.ItemUserMessage,
		Markdown: longUserLog,
	})
	// Append enough replies after the folded user message to push it past visible rows + myui.List's
	// Overscan(16) so it is unmounted (bodyTruncated == nil) before find scrolls to it.
	for i := 1; i <= 40; i++ {
		items = append(items, client.Item{
			ID:       fmt.Sprintf("filler-asst-%02d", i),
			TurnID:   fmt.Sprintf("t-%d", i),
			Kind:     client.ItemAssistantMessage,
			Markdown: fmt.Sprintf("第 %d 条占位回复，确保最早的折叠用户消息初始处于视口与 Overscan 之外。", i),
		})
	}
	app.mountSession(key, sess, items, nil, false)

	tt := newUITester(t, app.View, 1100, 720)
	defer tt.Close()
	settleFrames(tt)

	userRow := app.rowByID["offscreen-folded-user"]
	if userRow == nil {
		t.Fatal("expected offscreen-folded-user row")
	}
	if userRow.expanded.Peek() {
		t.Fatal("expected off-screen folded user message to start collapsed")
	}
	if userRow.bodyTruncated != nil {
		t.Fatal("expected off-screen folded user message to be unmounted (bodyTruncated == nil) before find")
	}

	tt.Key(myui.Cmd, myui.KeyF)
	waitForUI(t, tt, 2*time.Second, "find bar opened and indexed", func() bool {
		return app.find.open.Peek() && !app.find.indexing.Peek()
	})
	tt.Type("靶心词")
	waitForUI(t, tt, 2*time.Second, "deferred expand triggers on off-screen folded user message", func() bool {
		return slices.Contains(tt.Texts(), "1 / 1") &&
			app.find.activeRowID.Peek() == "offscreen-folded-user" &&
			userRow.expanded.Peek()
	})
	// Advance past the deferred recenter timer (1ms) and foldMotionAnim (260ms).
	tt.Advance(320 * time.Millisecond)
	settleFrames(tt)

	if !tt.HasText(app.str().ShowFewerLines) {
		t.Fatalf("expected %q button after deferred auto-expand; texts=%v", app.str().ShowFewerLines, tt.Texts())
	}
	if !rowVisibleInList(app, "offscreen-folded-user") {
		t.Fatal("expected expanded off-screen user message row to be visible in list")
	}

	imgHighlighted := tt.Image()

	// Close the find bar without moving scroll position to capture an unhighlighted baseline.
	app.closeFindBar(false)
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	imgUnhighlighted := tt.Image()

	userRect, okU := tt.Find(longUserLog)
	if !okU {
		t.Fatalf("expected expanded user message in tester; texts=%v", tt.Texts())
	}
	// Intersect userRect with the 1100x720 viewport to verify the match on line 35 is visible on screen.
	vx0 := max(float32(0), userRect.X)
	vy0 := max(float32(0), userRect.Y)
	vx1 := min(float32(1100), userRect.X+userRect.W)
	vy1 := min(float32(720), userRect.Y+userRect.H)
	visibleUserRect := myui.Rect{X: vx0, Y: vy0, W: max(0, vx1-vx0), H: max(0, vy1-vy0)}
	hlPixels := countWarmHighlightDeltaPixels(imgUnhighlighted, imgHighlighted, visibleUserRect)
	t.Logf("off-screen deferred expand: userRect=%+v visibleUserRect=%+v hlPixels=%d", userRect, visibleUserRect, hlPixels)
	if hlPixels == 0 {
		t.Fatalf("expected visible inline highlight pixels for line-35 match inside viewport %+v (userRect=%+v), got 0", visibleUserRect, userRect)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", u)
	}
}

func TestFindBarTitleBarAndSplitHeaderTriggers(t *testing.T) {
	app, _, _, _ := seedFindConversation(t, LangEN)
	tt := newUITester(t, app.View, 1200, 760)
	defer tt.Close()
	settleFrames(tt)

	// Single-pane desktop: title bar Find button is visible and opens & focuses find bar.
	if _, ok := tt.Find(findTitleCopy[LangEN]); !ok {
		t.Fatalf("expected title bar %q button in single-pane desktop", findTitleCopy[LangEN])
	}
	if err := tt.Click(findTitleCopy[LangEN]); err != nil {
		t.Fatalf("click title bar Find button: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "find bar opened via title bar button", func() bool {
		return app.find.open.Peek() && app.find.inputEl != nil && app.find.inputEl.Focused()
	})
	app.closeFindBar(false)
	settleFrames(tt)

	// When settings are open, title bar Find button must be hidden.
	app.visitSettings(mobileSettingsIndex)
	settleFrames(tt)
	if _, ok := tt.Find(findTitleCopy[LangEN]); ok {
		t.Fatalf("expected title bar %q button hidden while settings are open", findTitleCopy[LangEN])
	}
	app.leaveSettings()
	settleFrames(tt)

	// When conversation has no rows (draft), title bar Find button must be hidden.
	origRows := app.rows.Peek()
	app.setTranscriptRows(nil)
	settleFrames(tt)
	if _, ok := tt.Find(findTitleCopy[LangEN]); ok {
		t.Fatalf("expected title bar %q button hidden when conversation has no rows", findTitleCopy[LangEN])
	}
	app.setTranscriptRows(origRows)
	settleFrames(tt)

	// Multi-pane split: each pane header has a Find button that opens that pane's find bar.
	app.splitFocusedPane(client.SplitRow)
	waitForUI(t, tt, 2*time.Second, "split pane ready", func() bool {
		if app.splitRoot == nil || splitLeafCount(app.splitRoot.Peek()) != 2 {
			return false
		}
		for id, rt := range app.splitPanes {
			if id != app.splitPrimaryID && rt != nil && rt.ready.Peek() {
				return true
			}
		}
		return false
	})
	settleFrames(tt)

	var secondaryID string
	var secondaryApp *App
	for id, rt := range app.splitPanes {
		if id != app.splitPrimaryID && rt != nil {
			secondaryID = id
			secondaryApp = rt.app
			break
		}
	}
	if secondaryApp == nil {
		t.Fatal("expected secondary split pane app")
	}
	// Focus primary pane so secondary pane is unfocused.
	app.activateSplitPane(app.splitPrimaryID)
	settleFrames(tt)

	// Find all "Find in conversation" buttons; the right-most one in the split headers belongs to the right split pane.
	var rects []myui.Rect
	for _, info := range tt.AccessAll() {
		if info.Role == myui.RoleButton && info.Name == findTitleCopy[LangEN] {
			rects = append(rects, info.Bounds)
		}
	}
	if len(rects) < 3 {
		t.Fatalf("expected title bar + 2 split pane header Find buttons, got %d: %+v", len(rects), rects)
	}
	// Split pane headers sit below the 35-40px title bar; pick the right-most split header Find button.
	var rightMost myui.Rect
	foundHeader := false
	for _, rc := range rects {
		if rc.Y > 36 && (!foundHeader || rc.X > rightMost.X) {
			rightMost = rc
			foundHeader = true
		}
	}
	if !foundHeader {
		t.Fatalf("expected split pane header Find buttons below title bar, got %+v", rects)
	}
	tt.ClickAt(myui.Point{X: rightMost.X + rightMost.W/2, Y: rightMost.Y + rightMost.H/2})
	waitForUI(t, tt, 2*time.Second, "secondary pane find bar opened via split header button", func() bool {
		return app.splitFocusedID.Peek() == secondaryID &&
			secondaryApp.find.open.Peek() &&
			secondaryApp.find.inputEl != nil &&
			secondaryApp.find.inputEl.Focused()
	})
	if app.find.open.Peek() {
		t.Fatal("primary pane find bar should remain closed when clicking secondary pane header Find button")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", u)
	}

	// Tablet width (800 DIP): title bar Find button also opens & focuses find bar.
	tabApp, _, _, _ := seedFindConversation(t, LangZH)
	ttt := newUITester(t, tabApp.View, 800, 760)
	defer ttt.Close()
	settleFrames(ttt)
	if err := ttt.Click(findTitleCopy[LangZH]); err != nil {
		t.Fatalf("click tablet title bar Find button: %v", err)
	}
	waitForUI(t, ttt, 2*time.Second, "tablet find bar opened via title bar button", func() bool {
		return tabApp.find.open.Peek() && tabApp.find.inputEl != nil && tabApp.find.inputEl.Focused()
	})
}

type findBarEarlierClient struct {
	client.Client
	started chan struct{}
	release chan struct{}
	earlier []client.Item
	hasMore bool
}

func (c *findBarEarlierClient) LoadEarlierItems(ctx context.Context, key client.SessionKey) ([]client.Item, bool, error) {
	select {
	case c.started <- struct{}{}:
	default:
	}
	select {
	case <-c.release:
	case <-ctx.Done():
		return nil, false, ctx.Err()
	}
	return c.earlier, c.hasMore, nil
}

func TestFindBarInlineLoadEarlier(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	stub := &findBarEarlierClient{
		Client:  mc,
		started: make(chan struct{}, 1),
		release: make(chan struct{}),
		earlier: []client.Item{
			{
				ID:       "earlier-hit-1",
				TurnID:   "t-old",
				Kind:     client.ItemUserMessage,
				Markdown: "更早一页的报错：连接超时导致重试失败。",
			},
		},
		hasMore: false,
	}
	app := NewApp(stub, Options{Lang: LangZH, Theme: ThemeLight})
	key := app.activeKey.Peek()
	sess := app.activeSess.Peek()
	app.mountSession(key, sess, []client.Item{
		{ID: "recent-1", TurnID: "t-1", Kind: client.ItemUserMessage, Markdown: "当前页普通消息一。"},
		{ID: "recent-2", TurnID: "t-1", Kind: client.ItemAssistantMessage, Markdown: "当前页普通回复二。"},
	}, nil, false)
	app.hasMoreItems.Set(true)

	tt := newUITester(t, app.View, 1100, 720)
	defer tt.Close()
	settleFrames(tt)

	tt.Key(myui.Cmd, myui.KeyF)
	waitForUI(t, tt, 2*time.Second, "find bar opened", func() bool {
		return app.find.open.Peek() && !app.find.indexing.Peek()
	})
	settleFrames(tt)

	// Empty query or 1-rune ASCII query must NOT show the unloaded-history footer strip.
	if slices.Contains(tt.Texts(), "仅搜索已加载消息") {
		t.Fatalf("did not expect unloaded-history strip before query is active; texts=%v", tt.Texts())
	}
	tt.Type("a")
	settleFrames(tt)
	if slices.Contains(tt.Texts(), "仅搜索已加载消息") {
		t.Fatalf("did not expect unloaded-history strip for inactive 1-rune ASCII query; texts=%v", tt.Texts())
	}

	// Active query with 0 matches in loaded page shows "仅搜索已加载消息" + "加载更早" (and English equivalents).
	app.find.query.Set("超时")
	settleFrames(tt)
	if !slices.Contains(tt.Texts(), "没有找到") || !slices.Contains(tt.Texts(), "仅搜索已加载消息") || !slices.Contains(tt.Texts(), "加载更早") {
		t.Fatalf("expected no-match + ZH unloaded-history strip; texts=%v", tt.Texts())
	}
	app.lang.Set(LangEN)
	settleFrames(tt)
	if !slices.Contains(tt.Texts(), "Only loaded messages searched") || !slices.Contains(tt.Texts(), "Load earlier") {
		t.Fatalf("expected EN unloaded-history strip; texts=%v", tt.Texts())
	}
	app.lang.Set(LangZH)
	settleFrames(tt)

	// Clicking "加载更早" starts loading and shows loading state.
	if err := tt.Click("加载更早"); err != nil {
		t.Fatalf("click 加载更早: %v", err)
	}
	select {
	case <-stub.started:
	case <-time.After(2 * time.Second):
		t.Fatal("LoadEarlierItems did not start")
	}
	settleFrames(tt)
	if !app.loadingEarlier.Peek() || !slices.Contains(tt.Texts(), "正在加载…") {
		t.Fatalf("expected loading indicator while loading earlier items; loading=%v texts=%v", app.loadingEarlier.Peek(), tt.Texts())
	}

	// Release earlier page -> prepends row, re-indexes in place, finds 1 / 1, and hides strip since hasMore=false.
	close(stub.release)
	waitForUI(t, tt, 2*time.Second, "earlier page prepended and indexed", func() bool {
		return !app.loadingEarlier.Peek() && !app.hasMoreItems.Peek() && slices.Contains(tt.Texts(), "1 / 1")
	})
	settleFrames(tt)
	if got := app.find.activeRowID.Peek(); got != "earlier-hit-1" {
		t.Fatalf("expected activeRowID = earlier-hit-1 after loading earlier items, got %q", got)
	}
	if slices.Contains(tt.Texts(), "仅搜索已加载消息") {
		t.Fatalf("expected unloaded-history strip to hide once hasMoreItems is false; texts=%v", tt.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", u)
	}
}

func TestFindBarScreenReaderAnnouncements(t *testing.T) {
	t.Run("match counts stepping no-matches and reopen", func(t *testing.T) {
		app, _, _, _ := seedFindConversation(t, LangZH)
		tt := newUITester(t, app.View, 1200, 760)
		defer tt.Close()
		tt.UseScreenReader()
		settleFrames(tt)
		_ = tt.Announcements()

		// Open find bar and wait for initial indexing to finish; empty query produces no match count announcement.
		tt.Key(myui.Cmd, myui.KeyF)
		waitForUI(t, tt, 2*time.Second, "find bar opened and indexed", func() bool {
			return app.find.open.Peek() && !app.find.indexing.Peek() && app.find.inputEl != nil && app.find.inputEl.Focused()
		})
		settleFrames(tt)
		_ = tt.Announcements()

		// Typing a matching query politely announces "1 / 3" via RoleStatus without stealing focus.
		tt.Type("超时")
		waitForUI(t, tt, 2*time.Second, "match count 1 / 3", func() bool {
			_, ok := tt.AccessByRole(myui.RoleStatus, "1 / 3")
			return ok
		})
		settleFrames(tt)
		if got := tt.Announcements(); !slices.Contains(got, "1 / 3") {
			t.Fatalf("expected polite announcement %q after typing query, got %v", "1 / 3", got)
		}
		if app.find.inputEl == nil || !app.find.inputEl.Focused() {
			t.Fatal("expected focus to remain on find input after status announcement")
		}
		// Subsequent idle frames must not repeat the same status announcement.
		settleFrames(tt)
		if got := tt.Announcements(); len(got) != 0 {
			t.Fatalf("expected no duplicate announcements on idle frames, got %v", got)
		}

		// Stepping forward and backward announces each new match index once.
		tt.Key(0, myui.KeyEnter)
		settleFrames(tt)
		if _, ok := tt.AccessByRole(myui.RoleStatus, "2 / 3"); !ok {
			t.Fatal("expected RoleStatus node with name '2 / 3'")
		}
		if got := tt.Announcements(); !slices.Equal(got, []string{"2 / 3"}) {
			t.Fatalf("expected single announcement [\"2 / 3\"] after Enter, got %v", got)
		}

		tt.Key(myui.Shift, myui.KeyEnter)
		settleFrames(tt)
		if _, ok := tt.AccessByRole(myui.RoleStatus, "1 / 3"); !ok {
			t.Fatal("expected RoleStatus node with name '1 / 3'")
		}
		if got := tt.Announcements(); !slices.Equal(got, []string{"1 / 3"}) {
			t.Fatalf("expected single announcement [\"1 / 3\"] after Shift+Enter, got %v", got)
		}

		// No-match state announces in ZH and EN via RoleStatus.
		app.find.query.Set("不存在的词")
		settleFrames(tt)
		if _, ok := tt.AccessByRole(myui.RoleStatus, findNoMatchesCopy[LangZH]); !ok {
			t.Fatalf("expected RoleStatus node with name %q", findNoMatchesCopy[LangZH])
		}
		if got := tt.Announcements(); !slices.Equal(got, []string{findNoMatchesCopy[LangZH]}) {
			t.Fatalf("expected single ZH no-match announcement, got %v", got)
		}

		app.lang.Set(LangEN)
		settleFrames(tt)
		if _, ok := tt.AccessByRole(myui.RoleStatus, findNoMatchesCopy[LangEN]); !ok {
			t.Fatalf("expected RoleStatus node with name %q", findNoMatchesCopy[LangEN])
		}
		if got := tt.Announcements(); !slices.Equal(got, []string{findNoMatchesCopy[LangEN]}) {
			t.Fatalf("expected single EN no-match announcement, got %v", got)
		}

		// Closing and reopening with a preserved query announces the restored status once on mount.
		app.find.query.Set("超时")
		settleFrames(tt)
		_ = tt.Announcements()
		app.closeFindBar(true)
		settleFrames(tt)
		_ = tt.Announcements()

		tt.Key(myui.Cmd, myui.KeyF)
		waitForUI(t, tt, 2*time.Second, "find bar reopened with preserved query", func() bool {
			_, ok := tt.AccessByRole(myui.RoleStatus, "1 / 3")
			return app.find.open.Peek() && ok
		})
		settleFrames(tt)
		if got := tt.Announcements(); !slices.Equal(got, []string{"1 / 3"}) {
			t.Fatalf("expected single mount-time announcement [\"1 / 3\"] on reopen, got %v", got)
		}

		if u := tt.Untracked(); len(u) > 0 {
			t.Fatalf("unexpected untracked signal reads: %v", u)
		}
	})

	t.Run("background indexing notice", func(t *testing.T) {
		app, _, _, _ := seedFindConversation(t, LangZH)
		release := make(chan struct{})
		started := make(chan struct{}, 1)
		app.find.beforeIndexBatch = func() {
			select {
			case started <- struct{}{}:
			default:
			}
			<-release
		}

		tt := newUITester(t, app.View, 1100, 720)
		defer tt.Close()
		tt.UseScreenReader()
		settleFrames(tt)
		_ = tt.Announcements()

		tt.Key(myui.Cmd, myui.KeyF)
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("background indexing goroutine did not start")
		}
		settleFrames(tt)

		if _, ok := tt.AccessByRole(myui.RoleStatus, findIndexingCopy[LangZH]); !ok {
			t.Fatalf("expected RoleStatus node for ZH indexing notice %q", findIndexingCopy[LangZH])
		}
		if got := tt.Announcements(); !slices.Equal(got, []string{findIndexingCopy[LangZH]}) {
			t.Fatalf("expected single ZH indexing announcement on open, got %v", got)
		}

		// Switching locale while indexing updates RoleStatus and announces EN copy.
		app.lang.Set(LangEN)
		settleFrames(tt)
		if _, ok := tt.AccessByRole(myui.RoleStatus, findIndexingCopy[LangEN]); !ok {
			t.Fatalf("expected RoleStatus node for EN indexing notice %q", findIndexingCopy[LangEN])
		}
		if got := tt.Announcements(); !slices.Equal(got, []string{findIndexingCopy[LangEN]}) {
			t.Fatalf("expected single EN indexing announcement after locale switch, got %v", got)
		}

		// Typing a query while indexing stays silent until indexing finishes and populates matches.
		app.find.query.Set("超时")
		settleFrames(tt)
		if got := tt.Announcements(); len(got) != 0 {
			t.Fatalf("expected no match-count announcement while indexing has 0 matches yet, got %v", got)
		}

		close(release)
		waitForUI(t, tt, 2*time.Second, "indexing finishes and populates 1 / 3", func() bool {
			_, ok := tt.AccessByRole(myui.RoleStatus, "1 / 3")
			return !app.find.indexing.Peek() && ok
		})
		settleFrames(tt)
		if got := tt.Announcements(); !slices.Equal(got, []string{"1 / 3"}) {
			t.Fatalf("expected single match-count announcement [\"1 / 3\"] after indexing completes, got %v", got)
		}

		if u := tt.Untracked(); len(u) > 0 {
			t.Fatalf("unexpected untracked signal reads: %v", u)
		}
	})

	t.Run("loaded-only history notice", func(t *testing.T) {
		app, _, _, _ := seedFindConversation(t, LangZH)
		app.hasMoreItems.Set(true)
		tt := newUITester(t, app.View, 1100, 720)
		defer tt.Close()
		tt.UseScreenReader()
		settleFrames(tt)
		_ = tt.Announcements()

		tt.Key(myui.Cmd, myui.KeyF)
		waitForUI(t, tt, 2*time.Second, "find bar opened and indexed", func() bool {
			return app.find.open.Peek() && !app.find.indexing.Peek()
		})
		settleFrames(tt)
		_ = tt.Announcements()

		// Typing an active query when hasMoreItems is true mounts the loaded-only
		// RoleStatus notice and announces it alongside the match count.
		app.find.query.Set("超时")
		waitForUI(t, tt, 2*time.Second, "loaded-only RoleStatus shown", func() bool {
			_, ok := tt.AccessByRole(myui.RoleStatus, findLoadedOnlyCopy[LangZH])
			return ok
		})
		settleFrames(tt)
		got := tt.Announcements()
		if !slices.Contains(got, findLoadedOnlyCopy[LangZH]) {
			t.Fatalf("expected loaded-only announcement %q, got %v", findLoadedOnlyCopy[LangZH], got)
		}
		if !slices.Contains(got, "1 / 3") {
			t.Fatalf("expected match count announcement %q alongside loaded-only notice, got %v", "1 / 3", got)
		}

		// Stepping through matches must not repeat the loaded-only notice.
		tt.Key(0, myui.KeyEnter)
		settleFrames(tt)
		if got := tt.Announcements(); !slices.Equal(got, []string{"2 / 3"}) {
			t.Fatalf("expected only [\"2 / 3\"] on step, got %v", got)
		}

		// Switching locale updates the mounted RoleStatus node and announces EN copy.
		app.lang.Set(LangEN)
		settleFrames(tt)
		if _, ok := tt.AccessByRole(myui.RoleStatus, findLoadedOnlyCopy[LangEN]); !ok {
			t.Fatalf("expected RoleStatus node for EN loaded-only notice %q", findLoadedOnlyCopy[LangEN])
		}
		if got := tt.Announcements(); !slices.Contains(got, findLoadedOnlyCopy[LangEN]) {
			t.Fatalf("expected EN loaded-only announcement %q on locale switch, got %v", findLoadedOnlyCopy[LangEN], got)
		}

		if u := tt.Untracked(); len(u) > 0 {
			t.Fatalf("unexpected untracked signal reads: %v", u)
		}
	})
}

func wcagRelativeLuminance(c s.Color) float64 {
	linearize := func(v uint8) float64 {
		f := float64(v) / 255.0
		if f <= 0.04045 {
			return f / 12.92
		}
		return math.Pow((f+0.055)/1.055, 2.4)
	}
	return 0.2126*linearize(c.R) + 0.7152*linearize(c.G) + 0.0722*linearize(c.B)
}

func wcagContrastRatio(a, b s.Color) float64 {
	l1 := wcagRelativeLuminance(a)
	l2 := wcagRelativeLuminance(b)
	if l1 < l2 {
		l1, l2 = l2, l1
	}
	return (l1 + 0.05) / (l2 + 0.05)
}

func resolveThemeColor(t *testing.T, c s.Color, dark bool) s.Color {
	t.Helper()
	lightCol, darkCol, ok := c.Pair()
	if !ok {
		return c
	}
	if dark {
		return darkCol
	}
	return lightCol
}

func tokenKindName(kind editor.TokenKind) string {
	switch kind {
	case editor.TokenText:
		return "Text"
	case editor.TokenKeyword:
		return "Keyword"
	case editor.TokenType:
		return "Type"
	case editor.TokenFunction:
		return "Function"
	case editor.TokenVariable:
		return "Variable"
	case editor.TokenProperty:
		return "Property"
	case editor.TokenConstant:
		return "Constant"
	case editor.TokenNumber:
		return "Number"
	case editor.TokenString:
		return "String"
	case editor.TokenEscape:
		return "Escape"
	case editor.TokenRegexp:
		return "Regexp"
	case editor.TokenComment:
		return "Comment"
	case editor.TokenOperator:
		return "Operator"
	case editor.TokenPunctuation:
		return "Punctuation"
	case editor.TokenTag:
		return "Tag"
	case editor.TokenAttribute:
		return "Attribute"
	case editor.TokenMeta:
		return "Meta"
	case editor.TokenHeading:
		return "Heading"
	case editor.TokenEmphasis:
		return "Emphasis"
	case editor.TokenStrong:
		return "Strong"
	case editor.TokenLink:
		return "Link"
	case editor.TokenCode:
		return "Code"
	case editor.TokenInserted:
		return "Inserted"
	case editor.TokenDeleted:
		return "Deleted"
	case editor.TokenInvalid:
		return "Invalid"
	default:
		return fmt.Sprintf("TokenKind(%d)", kind)
	}
}

func TestFindBarHighlightAndStatusContrast(t *testing.T) {
	codeColors := markdown.DefaultCodeColors()

	for _, tc := range []struct {
		name  string
		dark  bool
		theme *myui.Theme
	}{
		{name: "light", dark: false, theme: LightTheme()},
		{name: "dark", dark: true, theme: DarkTheme()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			canvas := resolveThemeColor(t, colCanvasBg, tc.dark)
			subtle := resolveThemeColor(t, colSurfaceSubtle, tc.dark)
			raised := resolveThemeColor(t, colSurfaceRaised, tc.dark)
			secText := resolveThemeColor(t, colTextSecondary, tc.dark)

			// WCAG 2.2 SC 1.4.3: find bar status text (match count, no-match, short-query hint) >= 4.5:1 on colSurfaceRaised.
			if ratio := wcagContrastRatio(secText.Over(raised), raised); ratio < 4.5 {
				t.Errorf("colTextSecondary on colSurfaceRaised contrast = %.2f:1, want >= 4.5:1", ratio)
			}

			// Inline find highlights paint behind body text (Theme.Text), blockquotes
			// (Theme.TextMuted), and fenced code blocks (markdown.DefaultCodeColors)
			// without recoloring glyphs. Primary text must meet WCAG 2.2 SC 1.4.3
			// (>= 4.5:1). Muted and syntax-token floors below are baseline regression
			// guardrails (rounded to clean values with headroom for minor palette
			// tweaks) to catch regressions back into the unreadable 1.3-1.9:1 range.
			for _, hl := range []struct {
				name  string
				color s.Color
			}{
				{name: "colFindMatchBg", color: colFindMatchBg},
				{name: "colFindCurrentBg", color: colFindCurrentBg},
			} {
				raw := resolveThemeColor(t, hl.color, tc.dark)
				onCanvas := raw.Over(canvas)
				onSubtle := raw.Over(subtle)
				if ratio := wcagContrastRatio(tc.theme.Text, onCanvas); ratio < 4.5 {
					t.Errorf("Theme.Text on %s (canvas) contrast = %.2f:1, want >= 4.5:1", hl.name, ratio)
				}
				if ratio := wcagContrastRatio(tc.theme.Text, onSubtle); ratio < 4.5 {
					t.Errorf("Theme.Text on %s (subtle) contrast = %.2f:1, want >= 4.5:1", hl.name, ratio)
				}
				if ratio := wcagContrastRatio(tc.theme.TextMuted, onCanvas); ratio < 3.0 {
					t.Errorf("Theme.TextMuted on %s (canvas) contrast = %.2f:1, want >= 3.0:1", hl.name, ratio)
				}
				if ratio := wcagContrastRatio(tc.theme.TextMuted, onSubtle); ratio < 2.5 {
					t.Errorf("Theme.TextMuted on %s (subtle) contrast = %.2f:1, want >= 2.5:1", hl.name, ratio)
				}
				for kind, tok := range codeColors.Tokens {
					if tok.Color.A == 0 {
						continue
					}
					tokCol := resolveThemeColor(t, tok.Color, tc.dark)
					name := tokenKindName(editor.TokenKind(kind))
					if ratio := wcagContrastRatio(tokCol, onCanvas); ratio < 2.5 {
						t.Errorf("markdown code token %s on %s (canvas) contrast = %.2f:1, want >= 2.5:1", name, hl.name, ratio)
					}
					if ratio := wcagContrastRatio(tokCol, onSubtle); ratio < 2.0 {
						t.Errorf("markdown code token %s on %s (subtle) contrast = %.2f:1, want >= 2.0:1", name, hl.name, ratio)
					}
				}
			}

			// File preview line-jump highlight (panel_files.go) must keep all
			// editor.DefaultTheme syntax tokens legible (>= 3.0:1) and plain text >= 4.5:1.
			edTheme := editor.DefaultTheme(tc.theme)
			previewBg := resolveThemeColor(t, colPreviewLineHighlight, tc.dark).Over(edTheme.Background)
			if ratio := wcagContrastRatio(edTheme.Text, previewBg); ratio < 4.5 {
				t.Errorf("editor.Text on colPreviewLineHighlight contrast = %.2f:1, want >= 4.5:1", ratio)
			}
			for kind, tok := range edTheme.Tokens {
				if tok.Color.A == 0 {
					continue
				}
				name := tokenKindName(editor.TokenKind(kind))
				if ratio := wcagContrastRatio(tok.Color, previewBg); ratio < 3.0 {
					t.Errorf("editor token %s on colPreviewLineHighlight contrast = %.2f:1, want >= 3.0:1", name, ratio)
				}
			}
		})
	}
}
