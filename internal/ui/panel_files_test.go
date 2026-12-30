package ui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
)

type filesPanel struct {
	tt    *myui.Tester
	click func(string)
	has   func(string) bool
	wait  func(string)
}

// openFilesPanelWide opens the file viewer in the wide layout with README.md previewed.
func openFilesPanelWide(t *testing.T, a *App) filesPanel {
	t.Helper()
	tt := newUITester(t, a.View, 1400, 840)
	t.Cleanup(tt.Close)
	settleFrames(tt)
	has := func(label string) bool {
		_, ok := tt.Find(label)
		return ok
	}
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q: %v\ntexts=%v", label, err, tt.Texts())
		}
		settlePanelAnim(tt)
	}
	wait := func(label string) {
		t.Helper()
		waitForUI(t, tt, 2*time.Second, label, func() bool { return has(label) })
		settlePanelAnim(tt)
	}
	click("右侧边栏")
	click("文件")
	wait("README.md")
	click("放大面板")
	wait("刷新")
	click("README.md")
	wait("隐藏文件列表")
	fs := a.panelSessionFor(a.activePanelScopePeek()).files
	waitForUI(t, tt, time.Second, "file preview", func() bool {
		return fs.selected.Peek() == "README.md" && !fs.loadingFile.Peek() && fs.fileContent.Peek() != ""
	})
	settleFrames(tt)
	return filesPanel{tt: tt, click: click, has: has, wait: wait}
}

func TestFilesPanelListToggleAndOpenMenu(t *testing.T) {
	var revealed, opened []string
	var openErr error
	a := NewApp(newPanelTester(client.NewMockClient(client.MockOptions{})), Options{Lang: LangZH,
		RevealPath: func(p string) { revealed = append(revealed, p) },
		OpenPath: func(p string) error {
			opened = append(opened, p)
			return openErr
		},
	})
	p := openFilesPanelWide(t, a)
	fs := a.panelSessionFor(a.activePanelScopePeek()).files
	previewShown := func() bool { return !p.has("选择一个文件以预览") && !p.has("正在加载…") }
	if !p.has("刷新") || !previewShown() {
		t.Fatal("wide layout should show the list beside the preview")
	}

	p.click("隐藏文件列表")
	if !fs.listHidden.Peek() || p.has("刷新") {
		t.Fatal("list stayed visible after hiding")
	}
	if !previewShown() || !p.has("显示文件列表") {
		t.Fatal("hiding the list lost the preview or its way back")
	}
	p.click("显示文件列表")
	if fs.listHidden.Peek() || !p.has("刷新") || !p.has("隐藏文件列表") {
		t.Fatal("list did not come back")
	}

	file := filepath.Join(a.currentPanelTarget().dir, "README.md")
	revealLabel := showInFileManagerLabel(LangZH)
	p.click("更多文件操作")
	p.wait("用默认应用打开")
	if !p.has(revealLabel) {
		t.Fatalf("open menu lacks %q", revealLabel)
	}
	p.click("用默认应用打开")
	if !slices.Equal(opened, []string{file}) {
		t.Fatalf("opened %v, want %q", opened, file)
	}
	// A default app that cannot open the file reports through a toast.
	openErr = errors.New("no default app")
	p.click("更多文件操作")
	p.click("用默认应用打开")
	p.wait(copyZH.ErrOpenDefaultApp)
	if p.has("no default app") {
		t.Fatal("raw openPath error leaked to toast")
	}
	if !slices.Equal(opened, []string{file, file}) {
		t.Fatalf("opened %v after the failed attempt", opened)
	}
	a.ctx.CloseToast("")
	p.click("更多文件操作")
	p.click(revealLabel)
	if !slices.Equal(revealed, []string{file}) {
		t.Fatalf("revealed %v, want %q", revealed, file)
	}

	// A hidden list stays hidden across files, but an empty preview brings it back.
	p.click("隐藏文件列表")
	p.click("还原面板")
	p.wait("返回")
	p.click("返回")
	p.wait("刷新")
	p.click("放大面板")
	p.wait("选择一个文件以预览")
	if !p.has("刷新") || !fs.listHidden.Peek() {
		t.Fatalf("empty wide preview must keep the list reachable (hidden=%v)", fs.listHidden.Peek())
	}
}

func TestFilesPanelWrapToggle(t *testing.T) {
	a := NewApp(newPanelTester(client.NewMockClient(client.MockOptions{})), Options{Lang: LangZH})
	p := openFilesPanelWide(t, a)
	fs := a.panelSessionFor(a.activePanelScopePeek()).files
	first := fs.preview
	if first == nil || first.SoftWrap {
		t.Fatalf("preview should start unwrapped: %+v", first)
	}
	p.click("更多文件操作")
	p.click("自动换行")
	if !fs.wrap.Peek() || !fs.preview.SoftWrap {
		t.Fatal("wrap toggle ignored")
	}
	if fs.preview != first {
		t.Fatal("wrap toggle rebuilt the preview instead of refreshing it")
	}
	p.click("更多文件操作")
	p.click("自动换行")
	if fs.preview.SoftWrap {
		t.Fatal("wrap toggle did not turn wrapping off")
	}

	// The choice carries over to the next file opened.
	p.click("更多文件操作")
	p.click("自动换行")
	p.click(".agents")
	p.wait("skills")
	p.click("skills")
	p.wait("jujutsu-workflow-extra-long-name")
	p.click("jujutsu-workflow-extra-long-name")
	p.wait("SKILL.md")
	p.click("SKILL.md")
	waitForUI(t, p.tt, time.Second, "second file preview", func() bool {
		return fs.selected.Peek() == ".agents/skills/jujutsu-workflow-extra-long-name/SKILL.md" && !fs.loadingFile.Peek() && fs.preview != first
	})
	if !fs.preview.SoftWrap {
		t.Fatal("next file did not inherit the wrap choice")
	}
}

type richFilePanelTester struct {
	*panelTester
	files map[string]string
}

func (c *richFilePanelTester) Repository(ctx context.Context, host string, p protocol.RepositoryRequest) (protocol.RepositoryResult, error) {
	c.mu.Lock()
	c.repoReqs = append(c.repoReqs, p)
	c.mu.Unlock()
	if p.Action == "files" && p.Path == "" {
		return protocol.RepositoryResult{
			Changes: []protocol.Change{
				{Path: "main.go", Status: "file"},
				{Path: "huge.txt", Status: "file"},
				{Path: "bin.dat", Status: "file"},
			},
		}, nil
	}
	if p.Action == "read" {
		c.mu.Lock()
		body, ok := c.files[p.Path]
		c.mu.Unlock()
		if ok {
			return protocol.RepositoryResult{After: body}, nil
		}
	}
	return c.panelTester.Repository(ctx, host, p)
}

func (c *richFilePanelTester) setFile(rel, body string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.files[rel] = body
}

func (c *richFilePanelTester) readCount(rel string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, r := range c.repoReqs {
		if r.Action == "read" && r.Path == rel {
			n++
		}
	}
	return n
}

func TestFilesPanelQuoteLinesNoteSendRemoteZeroRereadAndJumpBack(t *testing.T) {
	mainCode := strings.Join([]string{
		"package main",
		"",
		"import (",
		"\t\"context\"",
		"\t\"log\"",
		")",
		"",
		"func bootWorkspace(cfg Config) error {",
		"\tctx, cancel := context.WithCancel(context.Background())",
		"\tdefer cancel()",
		"\treturn run(ctx, cfg)",
		"}",
	}, "\n") + "\n"
	var hugeBuilder strings.Builder
	for i := 1; i <= maxQuoteSnippetLines+20; i++ {
		fmt.Fprintf(&hugeBuilder, "row %d\n", i)
	}

	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	rt := &richFilePanelTester{
		panelTester: newPanelTester(mc),
		files: map[string]string{
			"main.go":  mainCode,
			"huge.txt": hugeBuilder.String(),
			"bin.dat":  "ELF\x00\x01binary",
		},
	}
	a := NewApp(rt, Options{Lang: LangZH, Theme: ThemeLight})
	// Switch to remote Linux Engine session (nas-linux) to prove zero Engine re-read.
	remoteKey := client.SessionKey{HostID: "nas-linux", SessionID: "sess-remote-edge"}
	a.selectSession(remoteKey, false)
	a.draft.Set("远程草稿保留")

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
	wait := func(label string) {
		t.Helper()
		waitForUI(t, tt, 2*time.Second, label, func() bool { return tt.HasText(label) })
		settlePanelAnim(tt)
	}

	click("右侧边栏")
	click("文件")
	wait("main.go")
	click("放大面板")
	click("main.go")

	fs := a.panelSessionFor(a.activePanelScopePeek()).files
	waitForUI(t, tt, 2*time.Second, "main.go loaded", func() bool {
		return fs.selected.Peek() == "main.go" && !fs.loadingFile.Peek() && fs.preview != nil
	})
	settleFrames(tt)

	initialReads := rt.readCount("main.go")
	if initialReads != 1 {
		t.Fatalf("expected 1 initial read of main.go, got %d", initialReads)
	}

	// 1. Drag across gutter line numbers 8–12 (0-based 7..11) -> triggers real pointer selection
	// and floating Rhea popup automatically on pointer up.
	preview := fs.preview
	edRect, foundEd := tt.Find("Code editor")
	if !foundEd {
		t.Fatalf("could not find Code editor rect; texts=%v", tt.Texts())
	}
	gutterX := edRect.X + max(float32(8), preview.GutterWidth()/2)
	fromPt := myui.Point{X: gutterX, Y: edRect.Y + float32(preview.LineTop(7)) + 6}
	toPt := myui.Point{X: gutterX, Y: edRect.Y + float32(preview.LineTop(11)) + 6}
	tt.Drag(fromPt, toPt)
	waitForUI(t, tt, 2*time.Second, "file quote popup after gutter drag", func() bool {
		return tt.HasText("引用") && tt.HasText("评论")
	})
	settleFrames(tt)
	if tt.HasText("引用 L8–12") {
		t.Fatalf("redundant header toolbar pill 引用 L8–12 should be removed; texts=%v", tt.Texts())
	}

	qsel, ok := extractEditorQuoteSelection(preview, false)
	if !ok || !qsel.isLines || qsel.startLine != 8 || qsel.endLine != 12 {
		t.Fatalf("unexpected selection extraction after gutter drag: ok=%v qsel=%+v", ok, qsel)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked reads with file quote popup open: %v", u)
	}

	// Click "引用" -> chip enters composer, expanded panel restores, composer focuses, zero extra Engine read.
	click("引用")
	if a.inspectorExpanded.Peek() {
		t.Fatal("expected expanded panel to restore after quoting into composer")
	}
	if a.composerEl == nil || !a.composerEl.Focused() {
		t.Fatal("expected composer focused after quoting file lines")
	}
	qs := a.compose.quotes.Peek()
	if len(qs) != 1 || qs[0].kind != quoteFileLines || qs[0].sourceFile != "main.go" || qs[0].startLine != 8 || qs[0].endLine != 12 {
		t.Fatalf("unexpected file quote chip: %+v", qs)
	}
	if !tt.HasText("main.go:8-12") || !tt.HasText("来自文件 · 点击跳转") {
		t.Fatalf("expected single file quote chip in composer; texts=%v", tt.Texts())
	}
	if got := rt.readCount("main.go"); got != initialReads {
		t.Fatalf("remote quote must not re-read file from Engine: reads=%d want %d", got, initialReads)
	}

	// 2. Drag gutter again (narrow panel rebuilt preview) -> click "评论" -> verify empty comment disabled & IME Enter guard -> add comment & send via composer.
	preview = fs.preview
	edRect, foundEd = tt.Find("Code editor")
	if !foundEd {
		t.Fatalf("could not find Code editor rect after restore; texts=%v", tt.Texts())
	}
	gutterX = edRect.X + max(float32(8), preview.GutterWidth()/2)
	fromPt = myui.Point{X: gutterX, Y: edRect.Y + float32(preview.LineTop(7)) + 6}
	toPt = myui.Point{X: gutterX, Y: edRect.Y + float32(preview.LineTop(11)) + 6}
	tt.Drag(fromPt, toPt)
	waitForUI(t, tt, 2*time.Second, "file quote popup reopened", func() bool {
		return tt.HasText("评论")
	})
	settleFrames(tt)
	click("评论")
	if !tt.HasText("加入") || tt.HasText("直接发送") {
		t.Fatalf("expected comment card with only 加入 button; texts=%v", tt.Texts())
	}
	// Empty comment does not submit.
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if len(a.compose.quotes.Peek()) != 1 {
		t.Fatalf("empty comment submitted unexpectedly: %+v", a.compose.quotes.Peek())
	}
	// IME composition Enter does not submit prematurely.
	if err := tt.Focus("评论内容"); err != nil {
		t.Fatalf("focus comment input: %v", err)
	}
	settleFrames(tt)
	tt.Compose("beizhu", 6)
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if !preview.PopupShown() || len(a.compose.quotes.Peek()) != 1 {
		t.Fatalf("IME Enter should not submit file note: popupShown=%v quotes=%+v", preview.PopupShown(), a.compose.quotes.Peek())
	}
	tt.Compose("", 0)
	tt.Type("发给远程 Agent 检查")
	settleFrames(tt)
	click("加入")
	if qs := a.compose.quotes.Peek(); len(qs) != 1 || qs[0].comment != "发给远程 Agent 检查" {
		t.Fatalf("expected existing file quote chip upgraded in-place with comment, got %+v", qs)
	}
	if got := a.draft.Peek(); got != "远程草稿保留" {
		t.Fatalf("adding note quote modified existing draft: %q", got)
	}
	a.sendMessage()
	waitForUI(t, tt, 2*time.Second, "file quote reaches remote agent", func() bool {
		_, items, _, err := mc.SessionDetail(remoteKey)
		if err != nil {
			return false
		}
		for i := len(items) - 1; i >= 0; i-- {
			if items[i].Kind == client.ItemUserMessage && strings.Contains(items[i].Markdown, "发给远程 Agent 检查") {
				return true
			}
		}
		return false
	})
	settleFrames(tt)
	if got := rt.readCount("main.go"); got != initialReads {
		t.Fatalf("sending file quote re-read remote file: reads=%d want %d", got, initialReads)
	}
	if !tt.HasText("main.go:8-12") || !tt.HasText("发给远程 Agent 检查") {
		t.Fatalf("expected historical user bubble with file quote badge & note; texts=%v", tt.Texts())
	}

	// 3. Click historical badge to jump back to main.go lines 8–12 in place without re-reading Engine.
	click("main.go:8-12")
	if len(fs.preview.LineBackgrounds) != 1 || fs.preview.LineBackgrounds[0].First != 7 || fs.preview.LineBackgrounds[0].Last != 11 {
		t.Fatalf("expected jump-back highlight on lines 7..11 (0-based), got %+v", fs.preview.LineBackgrounds)
	}
	if got := rt.readCount("main.go"); got != initialReads {
		t.Fatalf("in-place jump-back should not re-read already open file: reads=%d want %d", got, initialReads)
	}

	// 3b. Regular file links (openWorkspaceFile / path:line) targeting the already-open file
	// must still reload from Engine so edits made after opening are reflected.
	updatedCode := strings.Replace(mainCode, "return run(ctx, cfg)", "return runUpdated(ctx, cfg)", 1)
	rt.setFile("main.go", updatedCode)
	if !a.openWorkspaceFile("main.go") {
		t.Fatal("openWorkspaceFile(main.go) returned false")
	}
	waitForUI(t, tt, 2*time.Second, "regular file link reloads updated content", func() bool {
		return rt.readCount("main.go") == initialReads+1 && !fs.loadingFile.Peek() &&
			fs.preview != nil && fs.preview.Buffer != nil && strings.Contains(fs.preview.Buffer.String(), "runUpdated(ctx, cfg)")
	})
	settleFrames(tt)
	updatedCode2 := strings.Replace(updatedCode, "runUpdated(ctx, cfg)", "runUpdatedV2(ctx, cfg)", 1)
	rt.setFile("main.go", updatedCode2)
	if !a.openWorkspaceFile("main.go:11") {
		t.Fatal("openWorkspaceFile(main.go:11) returned false")
	}
	waitForUI(t, tt, 2*time.Second, "path:line link reloads updated content", func() bool {
		return rt.readCount("main.go") == initialReads+2 && !fs.loadingFile.Peek() &&
			fs.preview != nil && fs.preview.Buffer != nil && strings.Contains(fs.preview.Buffer.String(), "runUpdatedV2(ctx, cfg)")
	})
	settleFrames(tt)

	// 4. Oversized snippet truncation and binary rejection.
	if !a.addCodeQuoteItem(quoteItem{kind: quoteFileLines, sourceFile: "huge.txt", startLine: 1, endLine: 140, text: hugeBuilder.String()}, false) {
		t.Fatal("expected oversized snippet to truncate and add")
	}
	settleFrames(tt)
	if !tt.HasText("选中片段过长") {
		t.Fatalf("expected truncation toast; texts=%v", tt.Texts())
	}
	if a.addCodeQuoteItem(quoteItem{kind: quoteFileLines, sourceFile: "bin.dat", startLine: 1, endLine: 1, text: "ELF\x00bin"}, false) {
		t.Fatal("binary snippet should be rejected")
	}
	settleFrames(tt)
	if !tt.HasText(quoteBinaryFileToast[LangZH]) {
		t.Fatalf("expected binary file toast; texts=%v", tt.Texts())
	}

	// 5. English copy check for floating popup.
	a.lang.Set(LangEN)
	settleFrames(tt)
	preview = fs.preview
	edRect, foundEd = tt.Find("Code editor")
	if !foundEd {
		t.Fatalf("could not find Code editor rect in EN mode; texts=%v", tt.Texts())
	}
	gutterX = edRect.X + max(float32(8), preview.GutterWidth()/2)
	fromPt = myui.Point{X: gutterX, Y: edRect.Y + float32(preview.LineTop(7)) + 6}
	toPt = myui.Point{X: gutterX, Y: edRect.Y + float32(preview.LineTop(11)) + 6}
	tt.Drag(fromPt, toPt)
	waitForUI(t, tt, 2*time.Second, "EN file quote popup", func() bool {
		return tt.HasText("Quote") && tt.HasText("Comment")
	})
	if tt.HasText("Quote L8–12") {
		t.Fatalf("redundant EN header toolbar pill Quote L8–12 should be removed; texts=%v", tt.Texts())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked signal reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestFilesPanelQuoteTargetsFocusedSplitPane(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	rt := &richFilePanelTester{
		panelTester: newPanelTester(mc),
		files:       map[string]string{"main.go": "package main\n\nfunc main() {}\n"},
	}
	a := NewApp(rt, Options{Lang: LangZH, Theme: ThemeDark})
	key1 := client.SessionKey{HostID: "local-mac", SessionID: "sess-shoal-ui"}
	key2 := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
	a.selectSession(key1, false)

	tt := newUITester(t, a.View, 1440, 860)
	defer tt.Close()
	settleFrames(tt)

	// Open second session in split right pane (automatically focused).
	if !a.openSessionInSplit(key2, client.SplitRow) {
		t.Fatal("failed to open split pane")
	}
	settleFrames(tt)
	focused := a.focusedConversationPeek()
	if focused == a {
		t.Fatal("expected secondary split pane to be focused")
	}
	waitForUI(t, tt, 2*time.Second, "split pane 2 ready", func() bool {
		return focused.activeKey.Peek() == key2
	})

	// Quote a file snippet from the panel -> must land in pane 2's composer, not pane 1's.
	ok := a.addCodeQuoteItem(quoteItem{
		kind:       quoteFileLines,
		sourceFile: "main.go",
		startLine:  3,
		endLine:    3,
		text:       "func main() {}",
	}, false)
	if !ok {
		t.Fatal("addCodeQuoteItem failed")
	}
	settleFrames(tt)
	if len(a.compose.quotes.Peek()) != 0 {
		t.Fatalf("pane 1 should not receive pane 2's quote, got %+v", a.compose.quotes.Peek())
	}
	if got := focused.compose.quotes.Peek(); len(got) != 1 || got[0].sourceFile != "main.go" || got[0].startLine != 3 {
		t.Fatalf("expected quote in focused split pane 2, got %+v", got)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked reads in split pane quote test: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestFileQuoteJumpHighlightsWhenPanelCollapsed(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	var mainLines []string
	for i := 1; i <= 24; i++ {
		mainLines = append(mainLines, fmt.Sprintf("line %02d: value := %d", i, i))
	}
	mainCode := strings.Join(mainLines, "\n") + "\n"
	rt := &richFilePanelTester{
		panelTester: newPanelTester(mc),
		files: map[string]string{
			"main.go":  mainCode,
			"other.go": "package main\n\nfunc other() {}\n",
		},
	}
	a := NewApp(rt, Options{Lang: LangZH, Theme: ThemeLight})
	key := client.SessionKey{HostID: "local-mac", SessionID: "sess-shoal-ui"}
	a.selectSession(key, false)

	tt := newUITester(t, a.View, 1440, 860)
	defer tt.Close()
	settleFrames(tt)

	// Attach a file quote chip in the composer while the right sidebar is collapsed.
	if !a.addCodeQuoteItem(quoteItem{
		kind:       quoteFileLines,
		sourceFile: "main.go",
		startLine:  8,
		endLine:    12,
		text:       "line 08: value := 8\nline 09: value := 9",
	}, false) {
		t.Fatal("addCodeQuoteItem failed")
	}
	settleFrames(tt)
	if a.inspectorOpen.Peek() {
		t.Fatal("expected right sidebar to start collapsed")
	}

	fs := a.panelSessionFor(a.activePanelScopePeek()).files

	// 1. Sidebar collapsed & file not yet loaded -> click quote chip -> opens sidebar, loads file, highlights lines 8–12.
	clickQuoteChipButton(t, tt, "main.go:8-12")
	waitForUI(t, tt, 2*time.Second, "collapsed panel opens and highlights freshly loaded file", func() bool {
		return a.inspectorOpen.Peek() &&
			fs.selected.Peek() == "main.go" &&
			!fs.loadingFile.Peek() &&
			fs.preview != nil &&
			len(fs.preview.LineBackgrounds) == 1
	})
	settlePanelAnim(tt)
	if len(fs.preview.LineBackgrounds) != 1 || fs.preview.LineBackgrounds[0].First != 7 || fs.preview.LineBackgrounds[0].Last != 11 {
		t.Fatalf("fresh collapsed jump highlight = %+v, want lines 7..11", fs.preview.LineBackgrounds)
	}
	readsAfterFirst := rt.readCount("main.go")
	if readsAfterFirst != 1 {
		t.Fatalf("expected 1 read of main.go, got %d", readsAfterFirst)
	}

	// 2. Collapse sidebar completely (unmounting inspectorView & filesView while fs.selected stays "main.go").
	a.closeInspector()
	settlePanelAnim(tt)
	if a.inspectorOpen.Peek() {
		t.Fatal("expected sidebar collapsed")
	}
	if fs.preview != nil {
		t.Fatal("expected fs.preview cleared after filesView unmount")
	}

	// Click quote chip again while collapsed -> opens sidebar and highlights already-cached file without re-reading.
	clickQuoteChipButton(t, tt, "main.go:8-12")
	waitForUI(t, tt, 2*time.Second, "reopened collapsed panel highlights cached file", func() bool {
		return a.inspectorOpen.Peek() &&
			fs.preview != nil &&
			len(fs.preview.LineBackgrounds) == 1
	})
	settlePanelAnim(tt)
	if len(fs.preview.LineBackgrounds) != 1 || fs.preview.LineBackgrounds[0].First != 7 || fs.preview.LineBackgrounds[0].Last != 11 {
		t.Fatalf("cached collapsed jump highlight = %+v, want lines 7..11", fs.preview.LineBackgrounds)
	}
	if gotLine := fs.preview.Buffer.Pos(fs.preview.Selection().Head).Line; gotLine != 7 {
		t.Fatalf("cached collapsed jump cursor line = %d, want 7 (1-based line 8)", gotLine)
	}
	if got := rt.readCount("main.go"); got != readsAfterFirst {
		t.Fatalf("cached collapsed jump should not re-read file: reads=%d want %d", got, readsAfterFirst)
	}

	// 3. Expanding the panel across panelWideBreakpoint during the highlight window must preserve the highlight.
	a.inspectorExpanded.Set(true)
	settlePanelAnim(tt)
	if fs.preview == nil || len(fs.preview.LineBackgrounds) != 1 || fs.preview.LineBackgrounds[0].First != 7 || fs.preview.LineBackgrounds[0].Last != 11 {
		t.Fatalf("highlight lost after expanding panel across wide breakpoint: preview=%v bgs=%+v", fs.preview != nil, fs.preview.LineBackgrounds)
	}
	a.inspectorExpanded.Set(false)
	settlePanelAnim(tt)

	// 4. Consecutive jump to a different line range in the same open file moves highlight & resets timer.
	tt.Advance(quoteJumpHighlightDuration / 2)
	settleFrames(tt)
	a.jumpToQuote(quoteItem{kind: quoteFileLines, sourceFile: "main.go", startLine: 18, endLine: 20, text: "line 18"})
	settleFrames(tt)
	if len(fs.preview.LineBackgrounds) != 1 || fs.preview.LineBackgrounds[0].First != 17 || fs.preview.LineBackgrounds[0].Last != 19 {
		t.Fatalf("consecutive jump highlight = %+v, want lines 17..19", fs.preview.LineBackgrounds)
	}
	if gotLine := fs.preview.Buffer.Pos(fs.preview.Selection().Head).Line; gotLine != 17 {
		t.Fatalf("consecutive jump cursor line = %d, want 17 (1-based line 18)", gotLine)
	}
	// Halfway through the original timer + a bit more: the reset timer must still keep the new highlight alive.
	tt.Advance(quoteJumpHighlightDuration/2 + 100*time.Millisecond)
	settleFrames(tt)
	if len(fs.preview.LineBackgrounds) != 1 || fs.preview.LineBackgrounds[0].First != 17 || fs.preview.LineBackgrounds[0].Last != 19 {
		t.Fatalf("reset timer expired too early: bgs=%+v", fs.preview.LineBackgrounds)
	}

	// 5. Switch to Changes tab (unmounting filesView) -> click quote chip -> switches back to Files tab and highlights.
	st := a.panelSessionFor(a.activePanelScopePeek())
	st.openChangesTab(LangZH)
	settleFrames(tt)
	clickQuoteChipButton(t, tt, "main.go:8-12")
	waitForUI(t, tt, 2*time.Second, "tab switch back to files highlights cached file", func() bool {
		return st.activeTabID.Peek() == "files" &&
			fs.preview != nil &&
			len(fs.preview.LineBackgrounds) == 1
	})
	if fs.preview.LineBackgrounds[0].First != 7 || fs.preview.LineBackgrounds[0].Last != 11 {
		t.Fatalf("tab-switch jump highlight = %+v, want lines 7..11", fs.preview.LineBackgrounds)
	}

	// 6. Regular file link (endLine == 0) reloads the file and clears the quote highlight.
	if !a.openWorkspaceFile("main.go:3") {
		t.Fatal("openWorkspaceFile(main.go:3) failed")
	}
	waitForUI(t, tt, 2*time.Second, "regular link reloads without highlight", func() bool {
		return rt.readCount("main.go") == readsAfterFirst+1 && !fs.loadingFile.Peek() && fs.preview != nil
	})
	settleFrames(tt)
	if len(fs.preview.LineBackgrounds) != 0 {
		t.Fatalf("regular file link should clear highlight, got %+v", fs.preview.LineBackgrounds)
	}

	// 7. Highlight clears cleanly after quoteJumpHighlightDuration elapses.
	clickQuoteChipButton(t, tt, "main.go:8-12")
	settleFrames(tt)
	if len(fs.preview.LineBackgrounds) != 1 {
		t.Fatalf("expected highlight active before timeout, got %+v", fs.preview.LineBackgrounds)
	}
	tt.Advance(quoteJumpHighlightDuration + 50*time.Millisecond)
	settleFrames(tt)
	if len(fs.preview.LineBackgrounds) != 0 {
		t.Fatalf("expected highlight to clear after timeout, got %+v", fs.preview.LineBackgrounds)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked signal reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}
