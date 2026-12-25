package ui

import (
	"slices"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestGitPatchComment(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	a := NewApp(newPanelTester(mc), Options{Lang: LangZH})
	key := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
	a.selectSession(key, false)

	d := &editor.DiffState{Old: editor.NewBuffer("one\nold\n"), New: editor.NewBuffer("one\ntwo\nthree\n")}
	tt := newUITester(t, func() {
		a.ctx = myui.Current()
		p := &workspacePanel{App: a, panelTarget: myui.Untrack(a.currentPanelTarget)}
		p.renderDiffViewWithQuotePopover(d, "src/demo.go", s.Of(s.Width(s.Fill), s.Height(s.Fill)), true, func() bool {
			return p.activePanelScopePeek() == p.scopeKey()
		}, func() {
			p.inspectorExpanded.Set(false)
			p.mobileInspector.Set(false)
		})
	}, 680, 460)
	defer tt.Close()
	settleFrames(tt)

	a.draft.Set("draft")
	line2TopBefore := d.LineTop(editor.DiffNew, 2)
	// Dragging across gutter line numbers 2–3 (0-based 1..2) selects multiple lines and opens the floating popover on release.
	edRect, okEd := tt.Find("New text")
	if !okEd {
		t.Fatalf("missing New text editor in DiffView; texts=%v", tt.Texts())
	}
	gutterX := edRect.X + 24
	fromPt := myui.Point{X: gutterX, Y: edRect.Y + float32(d.LineTop(editor.DiffNew, 1)) + 8}
	toPt := myui.Point{X: gutterX, Y: edRect.Y + float32(d.LineTop(editor.DiffNew, 2)) + 8}
	tt.Drag(fromPt, toPt)
	waitForUI(t, tt, 2*time.Second, "multi-line diff popover after gutter drag", func() bool {
		return tt.HasText("src/demo.go:2-3 (new)") && tt.HasText("引用") && tt.HasText("加入")
	})
	settleFrames(tt)

	// Floating popover must not inject inline DiffAnnotations, push subsequent lines down, or show removed direct-send button.
	if len(d.Annotations) != 0 {
		t.Fatalf("diff comment card should float over code instead of injecting annotations: %+v", d.Annotations)
	}
	if line2TopAfter := d.LineTop(editor.DiffNew, 2); line2TopAfter != line2TopBefore {
		t.Fatalf("floating comment card shifted line 2 from %v to %v", line2TopBefore, line2TopAfter)
	}
	if tt.HasText("直接发送") {
		t.Fatalf("direct-send button should be removed to match reply comment card; texts=%v", tt.Texts())
	}

	// Empty note keeps "加入" disabled.
	_ = tt.Click("加入")
	settleFrames(tt)
	if len(a.compose.quotes.Peek()) != 0 {
		t.Fatalf("empty note must not submit quote, got %+v", a.compose.quotes.Peek())
	}

	// "引用" adds a multi-line quoteDiffLines chip without requiring a note and preserves draft.
	if err := tt.Click("引用"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	if got := a.draft.Peek(); got != "draft" {
		t.Fatalf("draft should remain untouched, got %q", got)
	}
	qs := a.compose.quotes.Peek()
	if len(qs) != 1 || qs[0].kind != quoteDiffLines || qs[0].sourceFile != "src/demo.go" ||
		qs[0].startLine != 2 || qs[0].endLine != 3 || qs[0].diffSide != "new" ||
		qs[0].text != "two\nthree" || qs[0].comment != "" {
		t.Fatalf("unexpected direct diff quote: %+v", qs)
	}

	// Re-open by dragging the gutter "+" button from line 1 down to line 3 (0-based 0..2),
	// verifying multi-line selection works via both line-number drag and "+" button drag.
	btnHover := myui.Point{X: edRect.X + 10, Y: edRect.Y + float32(d.LineTop(editor.DiffNew, 0)) + 8}
	tt.MoveTo(btnHover)
	settleFrames(tt)
	btnRect, okBtn := tt.Find("Line 1")
	if !okBtn {
		t.Fatalf("missing gutter + button after hover; texts=%v", tt.Texts())
	}
	tt.Drag(btnRect.Center(), myui.Point{X: btnRect.Center().X, Y: edRect.Y + float32(d.LineTop(editor.DiffNew, 2)) + 8})
	waitForUI(t, tt, 2*time.Second, "multi-line diff popover after + button drag", func() bool {
		return tt.HasText("src/demo.go:1-3 (new)") && tt.HasText("加入")
	})
	settleFrames(tt)
	tt.Type("review")
	settleFrames(tt)
	if err := tt.Click("加入"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	qs = a.compose.quotes.Peek()
	if len(qs) != 2 || qs[1].startLine != 1 || qs[1].endLine != 3 || qs[1].comment != "review" || qs[1].text != "one\ntwo\nthree" {
		t.Fatalf("expected multi-line commented diff quote chip from + drag, got %+v", qs)
	}

	// Verify buildDiffQuoteItem for old side.
	oldItem, ok := buildDiffQuoteItem(d, "demo", editor.DiffLineRange{Side: editor.DiffOld, Start: 1, End: 1}, "note")
	if !ok || oldItem.kind != quoteDiffLines || oldItem.sourceFile != "demo" || oldItem.startLine != 2 || oldItem.endLine != 2 || oldItem.diffSide != "old" || oldItem.text != "old" || oldItem.comment != "note" {
		t.Fatalf("unexpected buildDiffQuoteItem: ok=%v item=%+v", ok, oldItem)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestBasicInspectorDiffQuoteSharedTrayAndHistory(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	a := NewApp(mc, Options{Lang: LangZH, Theme: ThemeDark})
	key := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
	a.selectSession(key, false)
	a.draft.Set("")

	tt := newUITester(t, a.View, 1280, 780)
	defer tt.Close()
	settleFrames(tt)

	// Open basic inspector (MockClient has no repositoryClient, uses sessionInspector).
	a.inspectorOpen.Set(true)
	settlePanelAnim(tt)

	entries := a.diffs.Peek()
	if len(entries) == 0 || entries[0].state == nil || !entries[0].state.LineSelection || entries[0].state.OnGutterButton == nil || entries[0].state.OnLineSelection == nil {
		t.Fatalf("expected basic inspector DiffView to attach multi-line quote actions; entries=%+v", entries)
	}

	// Add a reply quote first so diff quote joins the shared multi-quote tray.
	a.addReplyQuote("it-202", "用户停留在列表底部时会自动跟随", false)
	settleFrames(tt)

	d := entries[0].state
	line2TopBefore := d.LineTop(editor.DiffNew, 2)
	// Drag across gutter line numbers 1–3 (0-based 0..2) in the real inspector DiffView.
	edRect, okEd := tt.Find("New text")
	if !okEd {
		t.Fatalf("missing New text editor in basic inspector; texts=%v", tt.Texts())
	}
	gutterX := edRect.X + 24
	fromPt := myui.Point{X: gutterX, Y: edRect.Y + float32(d.LineTop(editor.DiffNew, 0)) + 8}
	toPt := myui.Point{X: gutterX, Y: edRect.Y + float32(d.LineTop(editor.DiffNew, 2)) + 8}
	tt.Drag(fromPt, toPt)
	waitForUI(t, tt, 2*time.Second, "inspector multi-line diff popover", func() bool {
		return tt.HasText("internal/ui/transcript.go:1-3 (new)") && tt.HasText("引用") && tt.HasText("加入")
	})
	settleFrames(tt)

	// Floating popover leaves subsequent code lines untouched (zero vertical displacement) and has no direct-send button.
	if len(d.Annotations) != 0 {
		t.Fatalf("expected floating popover without inline DiffAnnotations, got %+v", d.Annotations)
	}
	if line2TopAfter := d.LineTop(editor.DiffNew, 2); line2TopAfter != line2TopBefore {
		t.Fatalf("floating diff comment card displaced line 2 from %v to %v", line2TopBefore, line2TopAfter)
	}
	if slices.Contains(tt.Texts(), "直接发送") {
		t.Fatalf("direct-send button should be absent; texts=%v", tt.Texts())
	}

	// Verify full-width input sits above right-aligned "加入" button and auto-expands for long notes.
	hdrRect, ok1 := tt.Find("internal/ui/transcript.go:1-3 (new)")
	quoteRect, ok2 := tt.Find("引用")
	inpRect, ok3 := tt.Find("备注内容")
	addRect, ok4 := tt.Find("加入")
	if !ok1 || !ok2 || !ok3 || !ok4 {
		t.Fatalf("missing diff card controls: hdr=%v quote=%v inp=%v add=%v", ok1, ok2, ok3, ok4)
	}
	if dy := hdrRect.Center().Y - quoteRect.Center().Y; dy < -3 || dy > 3 {
		t.Fatalf("header and quote button misaligned: hdr=%+v quote=%+v", hdrRect, quoteRect)
	}
	if inpRect.W < 290 {
		t.Fatalf("expected full-width input spanning the 340-DIP card, got inp=%+v", inpRect)
	}
	if addRect.Y < inpRect.Y+inpRect.H-2 {
		t.Fatalf("expected 加入 button placed below input row, got inp=%+v add=%+v", inpRect, addRect)
	}
	if addRect.X < inpRect.X+inpRect.W/2 {
		t.Fatalf("expected 加入 button right-aligned beneath input, got inp=%+v add=%+v", inpRect, addRect)
	}

	singleLineH := inpRect.H
	longNote := "这里保持 Overscan 为 4，同时确认长批注在浮层输入框里铺满整行并自动折行展开高度，按钮稳稳留在下方右侧。"
	tt.Type(longNote)
	settleFrames(tt)
	expandedRect, okExp := tt.Find("备注内容")
	addAfterRect, okAddAfter := tt.Find("加入")
	if !okExp || !okAddAfter || expandedRect.H <= singleLineH+10 {
		t.Fatalf("expected note input to auto-expand for long text: singleLineH=%v expanded=%+v (ok=%v)", singleLineH, expandedRect, okExp)
	}
	if addAfterRect.Y < expandedRect.Y+expandedRect.H-2 {
		t.Fatalf("expected 加入 button to stay below expanded multiline input: expanded=%+v add=%+v", expandedRect, addAfterRect)
	}
	if err := tt.Click("加入"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)

	if !tt.HasText("1 条引用、1 条评论 · 会和下面的话一起发出") || !tt.HasText("internal/ui/transcript.go:1-3") || !tt.HasText(longNote) {
		t.Fatalf("expected shared multi-quote tray with multi-line diff quote + reply quote, texts=%v", tt.Texts())
	}

	// Send combined message and verify historical bubble renders code quote badge and note.
	a.draft.Set("请按这两条调整")
	settleFrames(tt)
	a.sendMessage()
	waitForUI(t, tt, 2*time.Second, "combined diff+reply quote rendered in history", func() bool {
		return len(a.compose.quotes.Peek()) == 0 && tt.HasText("internal/ui/transcript.go:1-3 (new)") && tt.HasText("请按这两条调整")
	})
	settleFrames(tt)
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}
