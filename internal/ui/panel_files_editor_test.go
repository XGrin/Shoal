package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func makeTestOpenTab(rel string, dirty, conflict, saving, readOnly bool) *openFileTab {
	tab := newOpenFileTab(rel, editor.Pos{})
	tab.loading.Set(false)
	tab.readOnly.Set(readOnly)
	tab.diskConflict.Set(conflict)
	tab.saving.Set(saving)
	tab.preview = newFileEditor(rel, "package main\n", editor.Pos{}, readOnly, false)
	if dirty {
		editFileTabText(tab, "// edited\n")
	}
	return tab
}

func TestPartitionClosableTabs(t *testing.T) {
	tCleanLeft := makeTestOpenTab("a.go", false, false, false, false)
	tTarget := makeTestOpenTab("b.go", false, false, false, false)
	tCleanRight := makeTestOpenTab("c.go", false, false, false, false)
	tReadOnly := makeTestOpenTab("legacy.txt", false, false, false, true)
	tDirty := makeTestOpenTab("dirty.go", true, false, false, false)
	tConflict := makeTestOpenTab("conflict.go", true, true, false, false)
	tSaving := makeTestOpenTab("saving.go", true, true, true, false)

	tabs := []*openFileTab{tCleanLeft, tTarget, tCleanRight, tReadOnly, tDirty, tConflict, tSaving}

	// 1. Close others relative to target (b.go).
	closable, blocked := partitionClosableTabs(tabs, "b.go", tabCloseOthers)
	if len(closable) != 3 || closable[0].path != "a.go" || closable[1].path != "c.go" || closable[2].path != "legacy.txt" {
		t.Fatalf("closeOthers closable = %v, want [a.go c.go legacy.txt]", closable)
	}
	if len(blocked) != 3 {
		t.Fatalf("closeOthers blocked = %v, want 3 entries", blocked)
	}
	wantBlocked := []blockedFileTab{
		{path: "dirty.go", reason: tabBlockDirty},
		{path: "conflict.go", reason: tabBlockConflict},
		{path: "saving.go", reason: tabBlockSaving},
	}
	for i, w := range wantBlocked {
		if blocked[i] != w {
			t.Fatalf("blocked[%d] = %+v, want %+v", i, blocked[i], w)
		}
	}

	// 2. Close right relative to target (b.go): left tab a.go stays untouched.
	closableRight, blockedRight := partitionClosableTabs(tabs, "b.go", tabCloseRight)
	if len(closableRight) != 2 || closableRight[0].path != "c.go" || closableRight[1].path != "legacy.txt" {
		t.Fatalf("closeRight closable = %v, want [c.go legacy.txt]", closableRight)
	}
	if len(blockedRight) != 3 || blockedRight[0] != wantBlocked[0] || blockedRight[1] != wantBlocked[1] || blockedRight[2] != wantBlocked[2] {
		t.Fatalf("closeRight blocked = %+v, want %+v", blockedRight, wantBlocked)
	}

	// 3. Edge cases: rightmost tab has no right targets, single tab has neither, missing target has neither.
	if hasBatchCloseTargets(tabs, "saving.go", tabCloseRight) {
		t.Fatal("rightmost tab must not have close-right targets")
	}
	if !hasBatchCloseTargets(tabs, "saving.go", tabCloseOthers) {
		t.Fatal("rightmost tab must still have close-other targets")
	}
	single := []*openFileTab{tTarget}
	if hasBatchCloseTargets(single, "b.go", tabCloseOthers) || hasBatchCloseTargets(single, "b.go", tabCloseRight) {
		t.Fatal("single tab must have neither close-other nor close-right targets")
	}
	if c, b := partitionClosableTabs(tabs, "missing.go", tabCloseOthers); len(c) != 0 || len(b) != 0 {
		t.Fatalf("unknown target should return empty results, got closable=%v blocked=%v", c, b)
	}
}

func TestFileEditorFindShortcutFocusRouting(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	ec := newEditableFilesClient(mc, map[string]*editableRepoFile{
		"demo.go": {content: "package demo\n\nfunc alpha() {\n\talpha()\n}\n"},
	})
	a := NewApp(ec, Options{Lang: LangZH, Theme: ThemeLight})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q: %v\ntexts=%v", label, err, tt.Texts())
		}
		settlePanelAnim(tt)
	}

	// 1. Open Files tab and load demo.go.
	click("右侧边栏")
	click("文件")
	waitForUI(t, tt, 2*time.Second, "demo.go in list", func() bool { return tt.HasText("demo.go") })
	click("demo.go")
	st := a.panelSessionFor(a.activePanelScopePeek())
	waitForUI(t, tt, 2*time.Second, "demo.go loaded", func() bool {
		tab := st.files.tabByPath("demo.go")
		return tab != nil && !tab.loading.Peek() && tab.preview != nil && st.files.editorEl.Valid()
	})
	settleFrames(tt)

	// 2. Focus in composer -> Cmd+F opens conversation find bar, NOT file editor find bar.
	if a.composerEl == nil || !a.composerEl.Valid() {
		t.Fatal("expected valid composer element")
	}
	a.composerEl.Focus()
	settleFrames(tt)
	tt.Key(myui.Cmd, myui.KeyF)
	settleFrames(tt)
	if !a.find.open.Peek() {
		t.Fatal("expected Cmd+F from composer to open conversation find bar")
	}
	if tt.HasText("区分大小写") {
		t.Fatalf("file editor find bar should stay closed while composer is focused; texts=%v", tt.Texts())
	}
	a.closeFindBar(false)
	settleFrames(tt)

	// 3. Focus in file editor -> Cmd+F opens file editor find bar, NOT conversation find bar.
	st.files.editorEl.Focus()
	settleFrames(tt)
	tt.Key(myui.Cmd, myui.KeyF)
	settleFrames(tt)
	if a.find.open.Peek() {
		t.Fatal("conversation find bar must not open when file editor holds focus")
	}
	if _, ok := tt.Find("区分大小写"); !ok {
		t.Fatalf("expected file editor find bar to open on Cmd+F; texts=%v", tt.Texts())
	}

	// 4. Focus is now inside the file editor's find bar input -> pressing Cmd+F again
	//    (and custom shortcutFind) stays in the file editor find bar without opening conversation find.
	if !myui.Untrack(st.files.editorEl.FocusWithin) {
		t.Fatal("expected editor FocusWithin to remain true while find bar input is focused")
	}
	tt.Key(myui.Cmd, myui.KeyF)
	settleFrames(tt)
	if a.find.open.Peek() {
		t.Fatal("Cmd+F inside file editor find bar must not open conversation find bar")
	}

	// Custom shortcutFind (Cmd+Shift+F) while editor holds focus routes to file editor find.
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)
	if _, ok := tt.Find("区分大小写"); ok {
		t.Fatal("expected Escape to close file editor find bar")
	}
	a.setShortcutOverride(shortcutFind, shortcutBinding{Mods: myui.Cmd | myui.Shift, Key: myui.KeyF})
	settleFrames(tt)
	st.files.editorEl.Focus()
	settleFrames(tt)
	tt.Key(myui.Cmd|myui.Shift, myui.KeyF)
	settleFrames(tt)
	if a.find.open.Peek() {
		t.Fatal("custom shortcutFind while file editor focused must not open conversation find bar")
	}
	if _, ok := tt.Find("区分大小写"); !ok {
		t.Fatalf("expected custom shortcutFind to open file editor find bar; texts=%v", tt.Texts())
	}

	// 5. Expanded panel on Files tab: FocusWithin is strictly required.
	//    When focus leaves the editor (e.g., opening More menu then Esc), neither
	//    default Cmd+F nor custom shortcutFind may hijack into the file editor.
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)
	a.inspectorExpanded.Set(true)
	settleFrames(tt)
	click("更多文件操作")
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)
	if myui.Untrack(st.files.editorEl.FocusWithin) {
		t.Fatal("expected editor FocusWithin to be false after closing More menu with Escape")
	}
	tt.Key(myui.Cmd|myui.Shift, myui.KeyF)
	settleFrames(tt)
	if _, ok := tt.Find("区分大小写"); ok {
		t.Fatalf("custom shortcutFind must not open file editor find when FocusWithin is false; texts=%v", tt.Texts())
	}
	a.resetShortcut(shortcutFind)
	settleFrames(tt)
	tt.Key(myui.Cmd, myui.KeyF)
	settleFrames(tt)
	if _, ok := tt.Find("区分大小写"); ok {
		t.Fatalf("default Cmd+F must not open file editor find when FocusWithin is false; texts=%v", tt.Texts())
	}
	// Refocusing the editor in expanded mode allows both default Cmd+F and custom shortcutFind.
	st.files.editorEl.Focus()
	settleFrames(tt)
	tt.Key(myui.Cmd, myui.KeyF)
	settleFrames(tt)
	if _, ok := tt.Find("区分大小写"); !ok {
		t.Fatalf("expected default Cmd+F with editor FocusWithin in expanded panel to open file find; texts=%v", tt.Texts())
	}
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)
	a.setShortcutOverride(shortcutFind, shortcutBinding{Mods: myui.Cmd | myui.Shift, Key: myui.KeyF})
	settleFrames(tt)
	st.files.editorEl.Focus()
	settleFrames(tt)
	tt.Key(myui.Cmd|myui.Shift, myui.KeyF)
	settleFrames(tt)
	if _, ok := tt.Find("区分大小写"); !ok {
		t.Fatalf("expected custom shortcutFind with editor FocusWithin in expanded panel to open file find; texts=%v", tt.Texts())
	}

	assertNoReactiveViolations(t, tt)
}

func TestFileEditorFindReplaceGoToLineAndFolding(t *testing.T) {
	goSrc := strings.Join([]string{
		"package sample",
		"",
		"import (",
		"\t\"fmt\"",
		"\t\"strings\"",
		")",
		"",
		"func Alpha() string {",
		"\tword := \"alpha\"",
		"\talphaWord := \"Alpha\"",
		"\treturn fmt.Sprintf(\"%s %s\", word, strings.ToLower(alphaWord))",
		"}",
		"",
		"func Beta() int {",
		"\treturn 42",
		"}",
	}, "\n") + "\n"
	gbkSrc := strings.Join([]string{
		"section:",
		"    item_one = alpha",
		"    item_two = alpha",
		"footer = end",
	}, "\n") + "\n"

	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	ec := newEditableFilesClient(mc, map[string]*editableRepoFile{
		"sample.go":  {content: goSrc, encoding: "utf-8"},
		"legacy.txt": {content: gbkSrc, encoding: "gb18030", readOnly: true},
	})
	// Use a remote host session as well to verify parity with remote files.
	a := NewApp(ec, Options{Lang: LangZH, Theme: ThemeLight})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q: %v\ntexts=%v", label, err, tt.Texts())
		}
		settlePanelAnim(tt)
	}

	click("右侧边栏")
	click("放大面板")
	click("文件")
	waitForUI(t, tt, 2*time.Second, "sample.go listed", func() bool { return tt.HasText("sample.go") })
	click("sample.go")

	st := a.panelSessionFor(a.activePanelScopePeek())
	waitForUI(t, tt, 2*time.Second, "sample.go loaded", func() bool {
		tab := st.files.tabByPath("sample.go")
		return tab != nil && !tab.loading.Peek() && tab.preview != nil
	})
	settleFrames(tt)
	tab := st.files.tabByPath("sample.go")

	// 1. Explicit toolbar "查找" button opens find bar and focuses query input; type "alpha".
	click("查找")
	waitForUI(t, tt, 2*time.Second, "find bar visible", func() bool {
		_, ok := tt.Find("区分大小写")
		return ok
	})
	tt.Type("alpha")
	settleFrames(tt)
	if cnt, cur := tab.preview.FindMatches(); cnt != 5 || cur != 0 {
		t.Fatalf("case-insensitive 'alpha' matches = (%d, %d), want (5, 0)", cnt, cur)
	}
	if !tt.HasText("1/5") {
		t.Fatalf("expected 1/5 match count badge; texts=%v", tt.Texts())
	}

	// Verify Next / Previous match navigation (1/5 -> 2/5 -> 1/5).
	click("下一个匹配")
	if _, afterNext := tab.preview.FindMatches(); afterNext != 1 {
		t.Fatalf("Next match index = %d, want 1", afterNext)
	}
	if !tt.HasText("2/5") {
		t.Fatalf("expected 2/5 after Next; texts=%v", tt.Texts())
	}
	click("上一个匹配")
	if _, afterPrev := tab.preview.FindMatches(); afterPrev != 0 {
		t.Fatalf("Previous match index = %d, want 0", afterPrev)
	}
	if !tt.HasText("1/5") {
		t.Fatalf("expected 1/5 after Previous; texts=%v", tt.Texts())
	}

	// Toggle Match Case (Aa): lowercase "alpha" appears 3 times ("alpha", alphaWord, alphaWord).
	click("区分大小写")
	if cnt, _ := tab.preview.FindMatches(); cnt != 3 {
		t.Fatalf("case-sensitive 'alpha' matches = %d, want 3", cnt)
	}

	// Toggle Whole Word (ab): only standalone "alpha" -> 1 match.
	click("全词匹配")
	if cnt, _ := tab.preview.FindMatches(); cnt != 1 {
		t.Fatalf("case-sensitive whole-word 'alpha' matches = %d, want 1", cnt)
	}

	// Turn off Aa + ab, enable Regexp (.*) with an invalid pattern -> shows "正则无效".
	click("区分大小写")
	click("全词匹配")
	click("使用正则表达式")
	tab.preview.SetFindQuery(editor.FindQuery{Text: "[unclosed", Regexp: true})
	tab.preview.Refresh()
	settleFrames(tt)
	if !tt.HasText("正则无效") {
		t.Fatalf("expected invalid regex status text; texts=%v", tt.Texts())
	}

	// Valid regex + Replace all via expanded replace row.
	tab.preview.SetFindQuery(editor.FindQuery{Text: `Beta\(\)`, Regexp: true})
	tab.preview.Refresh()
	settleFrames(tt)
	click("切换替换")
	waitForUI(t, tt, 2*time.Second, "replace input visible", func() bool {
		_, ok := tt.Find("替换内容")
		return ok
	})
	if err := tt.Click("替换内容"); err != nil {
		t.Fatalf("focus replace input: %v", err)
	}
	tt.Type("Gamma()")
	settleFrames(tt)
	click("全部替换")
	if !strings.Contains(tab.preview.Buffer.String(), "func Gamma() int") {
		t.Fatalf("expected Replace all to update buffer, got:\n%s", tab.preview.Buffer.String())
	}
	if !tab.isDirtyPeek() {
		t.Fatal("expected tab to be dirty after replace")
	}

	// Close find bar.
	click("关闭查找")
	if _, ok := tt.Find("区分大小写"); ok {
		t.Fatal("expected find bar to close after clicking 关闭查找")
	}

	// 2. Go to line via More menu; verify mutual exclusion with Find bar even after panel expand/collapse remount.
	click("更多文件操作")
	waitForUI(t, tt, 2*time.Second, "more menu open", func() bool { return tt.HasText("跳转到行…") })
	click("跳转到行…")
	waitForUI(t, tt, 2*time.Second, "go to line bar open", func() bool {
		_, ok := tt.Find("行号")
		return ok
	})
	// Collapse and re-expand the panel so editor.View remounts while GoToLine is open, then open Find.
	a.inspectorExpanded.Set(false)
	settleFrames(tt)
	click("查找")
	settleFrames(tt)
	if _, ok := tt.Find("行号"); ok {
		t.Fatalf("expected GoToLine bar to close when Find opens after panel remount; texts=%v", tt.Texts())
	}
	if _, ok := tt.Find("区分大小写"); !ok {
		t.Fatalf("expected Find bar visible in narrow panel; texts=%v", tt.Texts())
	}
	a.inspectorExpanded.Set(true)
	settleFrames(tt)
	click("更多文件操作")
	waitForUI(t, tt, 2*time.Second, "more menu open again", func() bool { return tt.HasText("跳转到行…") })
	click("跳转到行…")
	waitForUI(t, tt, 2*time.Second, "go to line bar reopened", func() bool {
		_, ok := tt.Find("行号")
		return ok
	})
	if _, ok := tt.Find("区分大小写"); ok {
		t.Fatalf("expected Find bar to close when GoToLine opens; texts=%v", tt.Texts())
	}
	tt.Type("14")
	settleFrames(tt)
	click("跳转")
	if got := tab.preview.CursorPos().Line; got != 13 {
		t.Fatalf("cursor line after GoToLine 14 = %d (0-based), want 13", got)
	}

	// 3. Code folding via More menu: FoldAll, UnfoldAll, ToggleFold.
	click("更多文件操作")
	waitForUI(t, tt, 2*time.Second, "fold all item", func() bool { return tt.HasText("全部折叠") })
	click("全部折叠")
	if folded := tab.preview.Folded(); len(folded) == 0 {
		t.Fatal("expected FoldAll to fold code blocks in sample.go")
	}
	click("更多文件操作")
	waitForUI(t, tt, 2*time.Second, "unfold all item", func() bool { return tt.HasText("全部展开") })
	click("全部展开")
	if folded := tab.preview.Folded(); len(folded) != 0 {
		t.Fatalf("expected UnfoldAll to clear folds, got %v", folded)
	}
	// Move caret into Alpha() body (line 9, 0-based 8) and toggle fold via menu and via the displayed chord shortcut (Cmd+K Cmd+L / Ctrl+K Ctrl+L).
	tab.preview.GoTo(editor.Pos{Line: 8, Col: 0})
	settleFrames(tt)
	click("更多文件操作")
	waitForUI(t, tt, 2*time.Second, "toggle fold item", func() bool { return tt.HasText("折叠 / 展开当前块") })
	click("折叠 / 展开当前块")
	if folded := tab.preview.Folded(); len(folded) != 1 || folded[0] != 7 {
		t.Fatalf("expected ToggleFold inside Alpha() to fold line 7, got %v", folded)
	}
	click("更多文件操作")
	waitForUI(t, tt, 2*time.Second, "toggle fold item again", func() bool { return tt.HasText("折叠 / 展开当前块") })
	click("折叠 / 展开当前块")
	if folded := tab.preview.Folded(); len(folded) != 0 {
		t.Fatalf("expected second ToggleFold to unfold Alpha(), got %v", folded)
	}
	// Verify the displayed ToggleFold chord shortcut (Cmd+K Cmd+L / Ctrl+K Ctrl+L) both folds and unfolds.
	tab.preview.GoTo(editor.Pos{Line: 8, Col: 0})
	st.files.editorEl.Focus()
	settleFrames(tt)
	tt.Key(myui.Cmd, myui.KeyK)
	tt.Key(myui.Cmd, myui.KeyL)
	settleFrames(tt)
	if folded := tab.preview.Folded(); len(folded) != 1 || folded[0] != 7 {
		t.Fatalf("expected %s chord to fold line 7, got %v", editorToggleFoldKeycap(), folded)
	}
	tt.Key(myui.Cmd, myui.KeyK)
	tt.Key(myui.Cmd, myui.KeyL)
	settleFrames(tt)
	if folded := tab.preview.Folded(); len(folded) != 0 {
		t.Fatalf("expected %s chord to unfold folded line 7, got %v", editorToggleFoldKeycap(), folded)
	}

	// 4. Read-only non-UTF-8 file: find allowed, replace hidden/disabled, folding works on indented text.
	click("legacy.txt")
	waitForUI(t, tt, 2*time.Second, "legacy.txt loaded", func() bool {
		rt := st.files.tabByPath("legacy.txt")
		return rt != nil && !rt.loading.Peek() && rt.preview != nil
	})
	settleFrames(tt)
	roTab := st.files.tabByPath("legacy.txt")
	if !roTab.readOnly.Peek() {
		t.Fatal("expected legacy.txt to be read-only")
	}
	// Even calling FindReplace on read-only tab must stay find-only without replace UI.
	runFileEditorCommand(roTab, editor.FindReplace)
	settleFrames(tt)
	if _, ok := tt.Find("区分大小写"); !ok {
		t.Fatalf("expected find bar on read-only file; texts=%v", tt.Texts())
	}
	if _, ok := tt.Find("切换替换"); ok {
		t.Fatal("read-only file must not show replace toggle")
	}
	if _, ok := tt.Find("替换内容"); ok {
		t.Fatal("read-only file must not show replace input")
	}
	click("关闭查找")

	// Folding works on read-only indented plain text.
	runFileEditorCommand(roTab, editor.FoldAll)
	settleFrames(tt)
	if folded := roTab.preview.Folded(); len(folded) == 0 {
		t.Fatal("expected FoldAll to fold indented block in read-only text file")
	}
	runFileEditorCommand(roTab, editor.UnfoldAll)
	settleFrames(tt)

	// 5. Switch to EN + Dark theme and verify localized find bar + clean reactive graph.
	a.lang.Set(LangEN)
	a.themeMode.Set(ThemeDark)
	settleFrames(tt)
	click("Find")
	waitForUI(t, tt, 2*time.Second, "EN find bar", func() bool {
		_, ok := tt.Find("Match case")
		return ok
	})
	assertNoReactiveViolations(t, tt)
}

func TestFileTabsBatchCloseAndBlockedReasonsModal(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	ec := newEditableFilesClient(mc, map[string]*editableRepoFile{
		"clean_left.go":  {content: "package a\n"},
		"target.go":      {content: "package b\n"},
		"clean_right.go": {content: "package c\n"},
		"dirty.go":       {content: "package d\n"},
		"conflict.go":    {content: "package e\n"},
		"saving.go":      {content: "package f\n"},
	})
	ec.writeGate = make(chan struct{})
	ec.writeStart = make(chan protocol.RepositoryRequest, 2)

	a := NewApp(ec, Options{Lang: LangZH, Theme: ThemeDark})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q: %v\ntexts=%v", label, err, tt.Texts())
		}
		settlePanelAnim(tt)
	}

	click("右侧边栏")
	click("放大面板")
	click("文件")
	waitForUI(t, tt, 2*time.Second, "files listed", func() bool { return tt.HasText("target.go") })

	st := a.panelSessionFor(a.activePanelScopePeek())
	openOrder := []string{"clean_left.go", "target.go", "clean_right.go", "dirty.go", "conflict.go", "saving.go"}
	for _, name := range openOrder {
		click(name)
		waitForUI(t, tt, 2*time.Second, name+" loaded", func() bool {
			tb := st.files.tabByPath(name)
			return tb != nil && !tb.loading.Peek() && tb.preview != nil
		})
	}
	settleFrames(tt)

	// Mark dirty.go dirty, conflict.go conflicted, and start an in-flight save on saving.go.
	editFileTabText(st.files.tabByPath("dirty.go"), "// local edit\n")
	conflictTab := st.files.tabByPath("conflict.go")
	editFileTabText(conflictTab, "// conflict edit\n")
	conflictTab.diskConflict.Set(true)
	savingTab := st.files.tabByPath("saving.go")
	editFileTabText(savingTab, "// saving edit\n")
	settleFrames(tt)
	// Active tab is currently saving.go; trigger Save to hold it in-flight.
	click("保存")
	select {
	case req := <-ec.writeStart:
		if req.Path != "saving.go" {
			t.Fatalf("unexpected write req path %q", req.Path)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for saving.go write start")
	}
	settleFrames(tt)

	// Switch to target.go and trigger "关闭右侧标签页" via More menu.
	click("target.go")
	click("更多文件操作")
	waitForUI(t, tt, 2*time.Second, "batch close right item", func() bool { return tt.HasText("关闭右侧标签页") })
	click("关闭右侧标签页")

	// clean_right.go should be closed; clean_left.go + target.go + 3 blocked tabs remain.
	waitForUI(t, tt, 2*time.Second, "blocked modal open", func() bool {
		return st.files.blockedCloseOpen.Peek() && tt.HasText("部分标签页无法关闭")
	})
	if st.files.tabByPath("clean_right.go") != nil {
		t.Fatal("expected clean_right.go to be closed")
	}
	for _, keep := range []string{"clean_left.go", "target.go", "dirty.go", "conflict.go", "saving.go"} {
		if st.files.tabByPath(keep) == nil {
			t.Fatalf("expected %s to remain open", keep)
		}
	}
	for _, wantReason := range []string{"有未保存的更改", "存在磁盘冲突，请先处理", "正在保存中"} {
		if !tt.HasText(wantReason) {
			t.Fatalf("blocked modal missing reason %q; texts=%v", wantReason, tt.Texts())
		}
	}

	// Clicking a blocked row switches directly to that tab and closes the modal.
	click("conflict.go · 存在磁盘冲突，请先处理")
	if st.files.blockedCloseOpen.Peek() {
		t.Fatal("expected blocked modal to close after clicking an item")
	}
	if got := st.files.selected.Peek(); got != "conflict.go" {
		t.Fatalf("selected tab after clicking blocked item = %q, want conflict.go", got)
	}

	// Switch back to target.go and trigger "关闭其他标签页" via overflow switcher -> closes clean_left.go,
	// keeps dirty/conflict/saving, and clicking "知道了" dismisses modal.
	click("target.go")
	click("已打开的文件")
	waitForUI(t, tt, 2*time.Second, "overflow batch close", func() bool { return tt.HasText("关闭其他标签页") })
	click("关闭其他标签页")
	waitForUI(t, tt, 2*time.Second, "blocked modal reopen", func() bool {
		return st.files.blockedCloseOpen.Peek() && tt.HasText("部分标签页无法关闭")
	})
	if st.files.tabByPath("clean_left.go") != nil {
		t.Fatal("expected clean_left.go to be closed by Close other tabs")
	}
	click("知道了")
	if st.files.blockedCloseOpen.Peek() {
		t.Fatal("expected 知道了 button to dismiss blocked modal")
	}

	// Release write gate and wait for saving.go save to finish cleanly.
	close(ec.writeGate)
	waitForUI(t, tt, 2*time.Second, "saving finished", func() bool {
		return !savingTab.saving.Peek() && !savingTab.isDirtyPeek()
	})

	assertNoReactiveViolations(t, tt)
}

func TestFileEditorMobileTouchTargetsAndActionSheet(t *testing.T) {
	goSrc := strings.Join([]string{
		"package mobile",
		"",
		"func Run() {",
		"\tprintln(\"hello\")",
		"\tprintln(\"hello\")",
		"}",
	}, "\n") + "\n"

	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	ec := newEditableFilesClient(mc, map[string]*editableRepoFile{
		"main.go":  {content: goSrc, encoding: "utf-8"},
		"extra.go": {content: "package mobile\n", encoding: "utf-8"},
	})
	a := NewApp(ec, Options{Lang: LangZH, Theme: ThemeLight})
	tt := newUITester(t, a.View, 390, 780)
	defer tt.Close()
	settleFrames(tt)

	a.mobileInspector.Set(true)
	settleFrames(tt)
	if err := tt.Click("文件"); err != nil {
		t.Fatalf("click 文件: %v", err)
	}
	settlePanelAnim(tt)
	waitForUI(t, tt, 2*time.Second, "main.go listed", func() bool { return tt.HasText("main.go") })
	if err := tt.Click("main.go"); err != nil {
		t.Fatalf("click main.go: %v", err)
	}
	st := a.panelSessionFor(a.activePanelScopePeek())
	waitForUI(t, tt, 2*time.Second, "main.go loaded", func() bool {
		tb := st.files.tabByPath("main.go")
		return tb != nil && !tb.loading.Peek() && tb.preview != nil
	})
	settleFrames(tt)

	// Verify mobile sub-toolbar Find and More touch targets >= 44 DIP.
	for _, lbl := range []string{"查找", "更多文件操作"} {
		r, ok := tt.Find(lbl)
		if !ok {
			t.Fatalf("mobile sub-toolbar missing %q; texts=%v", lbl, tt.Texts())
		}
		if r.W < 44 || r.H < 44 {
			t.Fatalf("mobile button %q rect = %.1fx%.1f, want >= 44x44", lbl, r.W, r.H)
		}
	}

	// Open mobile Find bar and verify all touch targets are >= 44x44 DIP with no horizontal overflow.
	if err := tt.Click("查找"); err != nil {
		t.Fatalf("click 查找: %v", err)
	}
	settleFrames(tt)
	assertMobileTouch := func(viewportW float32, labels ...string) {
		t.Helper()
		for _, lbl := range labels {
			r, ok := tt.Find(lbl)
			if !ok {
				t.Fatalf("mobile find bar (w=%.0f) missing %q; texts=%v", viewportW, lbl, tt.Texts())
			}
			if r.W < 44 || r.H < 44 {
				t.Fatalf("mobile find bar control %q (w=%.0f) rect = %.1fx%.1f, want >= 44x44", lbl, viewportW, r.W, r.H)
			}
			if r.X < 0 || r.X+r.W > viewportW {
				t.Fatalf("mobile find bar control %q overflows viewport %.0f: x=%.1f w=%.1f", lbl, viewportW, r.X, r.W)
			}
		}
	}
	assertMobileTouch(390, "上一个匹配", "下一个匹配", "关闭查找", "区分大小写", "全词匹配", "使用正则表达式", "替换…")
	if err := tt.Click("替换…"); err != nil {
		t.Fatalf("click 替换…: %v", err)
	}
	settleFrames(tt)
	assertMobileTouch(390, "区分大小写", "全词匹配", "使用正则表达式", "收起替换", "替换", "全部替换")
	// Also verify zero overflow at narrower 360px phone width.
	tt.Resize(360, 780)
	settleFrames(tt)
	assertMobileTouch(360, "上一个匹配", "下一个匹配", "关闭查找", "区分大小写", "全词匹配", "使用正则表达式", "收起替换", "替换", "全部替换")
	tt.Resize(390, 780)
	settleFrames(tt)
	if err := tt.Click("关闭查找"); err != nil {
		t.Fatalf("click 关闭查找: %v", err)
	}
	settleFrames(tt)

	// Open mobile More action sheet and invoke 全部折叠.
	if err := tt.Click("更多文件操作"); err != nil {
		t.Fatalf("click 更多文件操作: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "mobile action sheet open", func() bool {
		return tt.HasText("文件与标签页操作") && tt.HasText("全部折叠")
	})
	if r, ok := tt.Find("全部折叠"); !ok || r.H < 44 {
		t.Fatalf("mobile sheet 全部折叠 rect = %+v (ok=%v), want height >= 44", r, ok)
	}
	if err := tt.Click("全部折叠"); err != nil {
		t.Fatalf("click 全部折叠: %v", err)
	}
	settleFrames(tt)
	if folded := st.files.tabByPath("main.go").preview.Folded(); len(folded) == 0 {
		t.Fatal("expected mobile sheet 全部折叠 to fold main.go")
	}

	assertNoReactiveViolations(t, tt)
}

func TestFileEditorRemoteHostAndNonActiveBatchCloseFallback(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	ec := newEditableFilesClient(mc, map[string]*editableRepoFile{
		"remote_a.go": {content: "package remote\n\nfunc Hello() {\n\tprintln(\"hi\")\n}\n"},
		"remote_b.go": {content: "package remote\n"},
	})
	a := NewApp(ec, Options{Lang: LangEN, Theme: ThemeLight})
	// Select a remote-host session from MockClient (homelab-nas).
	a.selectSession(client.SessionKey{HostID: "homelab-nas", SessionID: "sess-remote-1"}, false)
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q: %v\ntexts=%v", label, err, tt.Texts())
		}
		settlePanelAnim(tt)
	}

	click("Right sidebar")
	click("Expand panel")
	click("Files")
	waitForUI(t, tt, 2*time.Second, "remote_a.go listed", func() bool { return tt.HasText("remote_a.go") })
	click("remote_a.go")
	st := a.panelSessionFor(a.activePanelScopePeek())
	waitForUI(t, tt, 2*time.Second, "remote_a.go loaded", func() bool {
		tb := st.files.tabByPath("remote_a.go")
		return tb != nil && !tb.loading.Peek() && tb.preview != nil
	})
	click("remote_b.go")
	waitForUI(t, tt, 2*time.Second, "remote_b.go loaded", func() bool {
		tb := st.files.tabByPath("remote_b.go")
		return tb != nil && !tb.loading.Peek() && tb.preview != nil
	})
	settleFrames(tt)

	// Active tab is remote_b.go; batch close others relative to non-active remote_a.go via removeTabsNow fallback.
	closable, blocked := partitionClosableTabs(st.files.tabs.Peek(), "remote_a.go", tabCloseOthers)
	if len(closable) != 1 || closable[0].path != "remote_b.go" || len(blocked) != 0 {
		t.Fatalf("unexpected partition: closable=%v blocked=%v", closable, blocked)
	}
	st.files.removeTabsNow(map[string]bool{"remote_b.go": true}, "remote_a.go")
	settleFrames(tt)
	if got := st.files.selected.Peek(); got != "remote_a.go" {
		t.Fatalf("selected after closing active tab via non-active target = %q, want remote_a.go", got)
	}

	// Verify Find & Fold work identically on remote host files.
	click("Find")
	waitForUI(t, tt, 2*time.Second, "EN find bar on remote file", func() bool {
		_, ok := tt.Find("Match case")
		return ok
	})
	click("Close find")
	runFileEditorCommand(st.files.tabByPath("remote_a.go"), editor.FoldAll)
	settleFrames(tt)
	if len(st.files.tabByPath("remote_a.go").preview.Folded()) == 0 {
		t.Fatal("expected FoldAll to work on remote host file")
	}

	assertNoReactiveViolations(t, tt)
}
