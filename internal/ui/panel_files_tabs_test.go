package ui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type editableRepoFile struct {
	content  string
	readOnly bool
	encoding string
}

type editableFilesClient struct {
	*panelTester
	fmu         sync.Mutex
	files       map[string]*editableRepoFile
	writeGate   chan struct{}
	writeStart  chan protocol.RepositoryRequest
	statGate    chan struct{}
	statStart   chan protocol.RepositoryRequest
	writeReqs   []protocol.RepositoryRequest
	statusCount int
	writeErr    error
	stripFeat   bool
}

func newEditableFilesClient(mc *client.MockClient, files map[string]*editableRepoFile) *editableFilesClient {
	return &editableFilesClient{
		panelTester: newPanelTester(mc),
		files:       files,
	}
}

func testFileHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func (c *editableFilesClient) Hosts() []client.Host {
	hosts := c.panelTester.Hosts()
	if !c.stripFeat {
		return hosts
	}
	for i := range hosts {
		var kept []string
		for _, f := range hosts[i].Features {
			if f != protocol.FeatureRepositoryWrite {
				kept = append(kept, f)
			}
		}
		hosts[i].Features = kept
	}
	return hosts
}

func (c *editableFilesClient) setDiskFile(rel, content string) {
	c.fmu.Lock()
	defer c.fmu.Unlock()
	if f, ok := c.files[rel]; ok {
		f.content = content
	} else {
		c.files[rel] = &editableRepoFile{content: content, encoding: "utf-8"}
	}
}

func (c *editableFilesClient) diskContent(rel string) string {
	c.fmu.Lock()
	defer c.fmu.Unlock()
	if f, ok := c.files[rel]; ok {
		return f.content
	}
	return ""
}

func (c *editableFilesClient) writes() []protocol.RepositoryRequest {
	c.fmu.Lock()
	defer c.fmu.Unlock()
	return append([]protocol.RepositoryRequest(nil), c.writeReqs...)
}

func (c *editableFilesClient) statusCalls() int {
	c.fmu.Lock()
	defer c.fmu.Unlock()
	return c.statusCount
}

func (c *editableFilesClient) Repository(ctx context.Context, host string, p protocol.RepositoryRequest) (protocol.RepositoryResult, error) {
	c.mu.Lock()
	c.repoReqs = append(c.repoReqs, p)
	c.mu.Unlock()

	switch p.Action {
	case "status":
		c.fmu.Lock()
		c.statusCount++
		var changes []protocol.Change
		for rel := range c.files {
			changes = append(changes, protocol.Change{Path: rel, Status: "M", Added: 2, Deleted: 1})
		}
		c.fmu.Unlock()
		sort.Slice(changes, func(i, j int) bool { return changes[i].Path < changes[j].Path })
		return protocol.RepositoryResult{
			Branch:     "main",
			BaseBranch: "origin/main",
			Upstream:   "origin/main",
			Changes:    changes,
		}, nil
	case "files":
		c.fmu.Lock()
		prefix := strings.Trim(p.Path, "/")
		dirSet := make(map[string]bool)
		var names []string
		for rel := range c.files {
			rest := rel
			if prefix != "" {
				if !strings.HasPrefix(rel, prefix+"/") {
					continue
				}
				rest = strings.TrimPrefix(rel, prefix+"/")
			}
			if idx := strings.IndexByte(rest, '/'); idx >= 0 {
				dirSet[rest[:idx]] = true
			} else {
				names = append(names, rest)
			}
		}
		c.fmu.Unlock()
		var dirs []string
		for d := range dirSet {
			dirs = append(dirs, d)
		}
		sort.Strings(dirs)
		sort.Strings(names)
		var out []protocol.Change
		for _, d := range dirs {
			out = append(out, protocol.Change{Path: d, Status: "dir"})
		}
		for _, n := range names {
			out = append(out, protocol.Change{Path: n, Status: "file"})
		}
		return protocol.RepositoryResult{Changes: out}, nil
	case "read":
		c.fmu.Lock()
		f, ok := c.files[p.Path]
		var res protocol.RepositoryResult
		if ok {
			enc := f.encoding
			if enc == "" {
				enc = "utf-8"
			}
			res = protocol.RepositoryResult{
				After:    f.content,
				FileHash: testFileHash(f.content),
				ReadOnly: f.readOnly,
				Encoding: enc,
				ModTime:  time.Now().UnixNano(),
			}
		}
		c.fmu.Unlock()
		if !ok {
			return protocol.RepositoryResult{}, errors.New("file not found")
		}
		return res, nil
	case "stat":
		c.fmu.Lock()
		hashes := make(map[string]string, len(p.Paths))
		for _, rel := range p.Paths {
			if f, ok := c.files[rel]; ok {
				hashes[rel] = testFileHash(f.content)
			} else {
				hashes[rel] = ""
			}
		}
		gate := c.statGate
		started := c.statStart
		c.fmu.Unlock()
		if started != nil {
			started <- p
		}
		if gate != nil {
			select {
			case <-gate:
			case <-ctx.Done():
				return protocol.RepositoryResult{}, ctx.Err()
			}
		}
		return protocol.RepositoryResult{FileHashes: hashes}, nil
	case "write":
		c.fmu.Lock()
		c.writeReqs = append(c.writeReqs, p)
		gate := c.writeGate
		started := c.writeStart
		forcedErr := c.writeErr
		c.fmu.Unlock()
		if started != nil {
			started <- p
		}
		if gate != nil {
			select {
			case <-gate:
			case <-ctx.Done():
				return protocol.RepositoryResult{}, ctx.Err()
			}
		}
		if forcedErr != nil {
			return protocol.RepositoryResult{}, forcedErr
		}
		c.fmu.Lock()
		defer c.fmu.Unlock()
		f, ok := c.files[p.Path]
		if !ok {
			if !p.Force {
				return protocol.RepositoryResult{}, client.ErrFileConflict
			}
			f = &editableRepoFile{encoding: "utf-8"}
			c.files[p.Path] = f
		}
		curHash := testFileHash(f.content)
		if !p.Force && p.ExpectedHash != "" && curHash != p.ExpectedHash {
			return protocol.RepositoryResult{FileHash: curHash}, client.ErrFileConflict
		}
		f.content = p.Content
		f.readOnly = false
		f.encoding = "utf-8"
		return protocol.RepositoryResult{
			FileHash: testFileHash(f.content),
			Encoding: "utf-8",
			ModTime:  time.Now().UnixNano(),
		}, nil
	}
	return c.panelTester.Repository(ctx, host, p)
}

func editFileTabText(tab *openFileTab, appendText string) {
	buf := tab.preview.Buffer
	buf.Edit(editor.Edit{Start: buf.Len(), End: buf.Len(), Text: appendText})
	tab.preview.Refresh()
}

func TestFilesPanelMultiTabsEntriesDisambiguationAndSessionScope(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	ec := newEditableFilesClient(mc, map[string]*editableRepoFile{
		"a.go":        {content: "package a\n\nfunc A() {}\n"},
		"b.go":        {content: "package b\n\nfunc B() {}\n"},
		"sub1/cfg.go": {content: "package sub1\n"},
		"sub2/cfg.go": {content: "package sub2\n"},
	})
	a := NewApp(ec, Options{Lang: LangZH, Theme: ThemeLight})
	key1 := client.SessionKey{HostID: "local-mac", SessionID: "sess-shoal-ui"}
	key2 := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
	a.selectSession(key1, false)
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	waitForUI(t, tt, 2*time.Second, "session 1 ready", func() bool {
		return a.activeSess.Peek().ID == key1.SessionID
	})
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

	// Open from Diff view ("打开文件") -> opens as a tab.
	click("右侧边栏")
	click("更改")
	wait("a.go")
	click("放大面板")
	wait("打开文件")
	click("打开文件")

	fs1 := a.panelSessionFor(a.activePanelScopePeek()).files
	waitForUI(t, tt, 2*time.Second, "a.go opened from diff", func() bool {
		tab := fs1.tabByPath("a.go")
		return fs1.selected.Peek() == "a.go" && tab != nil && !tab.loading.Peek() && tab.preview != nil
	})
	settleFrames(tt)

	// Open second file from file tree.
	wait("b.go")
	click("b.go")
	waitForUI(t, tt, 2*time.Second, "b.go tab loaded", func() bool {
		tab := fs1.tabByPath("b.go")
		return fs1.selected.Peek() == "b.go" && tab != nil && !tab.loading.Peek() && tab.preview != nil
	})
	// Open duplicate-basename files via workspace link and quote range jump.
	if !a.openWorkspaceFile("sub1/cfg.go") {
		t.Fatal("openWorkspaceFile(sub1/cfg.go) failed")
	}
	if !a.openWorkspaceFileRange("sub2/cfg.go", 1, 1) {
		t.Fatal("openWorkspaceFileRange(sub2/cfg.go) failed")
	}
	waitForUI(t, tt, 2*time.Second, "4 tabs loaded", func() bool {
		return len(fs1.tabs.Peek()) == 4 && fs1.selected.Peek() == "sub2/cfg.go" && !fs1.tabByPath("sub2/cfg.go").loading.Peek()
	})
	settleFrames(tt)

	// Duplicate basenames disambiguate with parent directory.
	labels := fileTabDisplayLabels(fs1.tabs.Peek())
	if labels["sub1/cfg.go"] != "sub1/cfg.go" || labels["sub2/cfg.go"] != "sub2/cfg.go" || labels["a.go"] != "a.go" {
		t.Fatalf("unexpected disambiguated labels: %+v", labels)
	}

	// Edit a.go, switch to b.go, switch back to a.go -> edits & buffer instance preserved, no duplicate tab.
	aTab := fs1.tabByPath("a.go")
	aPreview := aTab.preview
	editFileTabText(aTab, "// local edit\n")
	if !a.openWorkspaceFile("a.go") {
		t.Fatal("re-opening a.go failed")
	}
	settleFrames(tt)
	if len(fs1.tabs.Peek()) != 4 || fs1.selected.Peek() != "a.go" || fs1.tabByPath("a.go").preview != aPreview {
		t.Fatalf("re-opening a.go duplicated or rebuilt tab: tabs=%d sel=%q", len(fs1.tabs.Peek()), fs1.selected.Peek())
	}
	if !strings.Contains(aTab.preview.Buffer.String(), "// local edit") {
		t.Fatal("unsaved edits lost on re-opening existing tab")
	}

	// Switch to a second session -> each session keeps its own independent file tabs.
	a.selectSession(key2, false)
	waitForUI(t, tt, 2*time.Second, "session 2 mounted", func() bool {
		return a.activeSess.Peek().ID == key2.SessionID
	})
	settleFrames(tt)
	fs2 := a.panelSessionFor(a.activePanelScopePeek()).files
	if len(fs2.tabs.Peek()) != 0 {
		t.Fatalf("session 2 should start with 0 file tabs, got %d (key1=%+v key2=%+v scope=%q)", len(fs2.tabs.Peek()), key1, key2, a.activePanelScopePeek())
	}
	if !a.openWorkspaceFile("b.go") {
		t.Fatal("open b.go in session 2 failed")
	}
	waitForUI(t, tt, 2*time.Second, "session 2 b.go loaded", func() bool {
		return len(fs2.tabs.Peek()) == 1 && fs2.selected.Peek() == "b.go"
	})
	a.selectSession(key1, false)
	waitForUI(t, tt, 2*time.Second, "session 1 remounted", func() bool {
		return a.activeSess.Peek().ID == key1.SessionID
	})
	settleFrames(tt)
	if got := len(a.panelSessionFor(a.activePanelScopePeek()).files.tabs.Peek()); got != 4 {
		t.Fatalf("session 1 should retain its 4 tabs after switching back, got %d", got)
	}

	// Open session 2 in split pane (automatically focused) -> panel follows focused pane's tabs!
	if !a.openSessionInSplit(key2, client.SplitRow) {
		t.Fatal("openSessionInSplit failed")
	}
	waitForUI(t, tt, 2*time.Second, "split pane 2 focused", func() bool {
		return a.focusedConversationPeek().activeSess.Peek().ID == key2.SessionID
	})
	settleFrames(tt)
	if got := len(a.panelSessionFor(a.activePanelScopePeek()).files.tabs.Peek()); got != 1 {
		t.Fatalf("focused split pane 2 should show its 1 file tab, got %d", got)
	}
	a.closeFocusedSplitPane()
	waitForUI(t, tt, 2*time.Second, "back to pane 1", func() bool {
		return a.focusedConversationPeek().activeSess.Peek().ID == key1.SessionID
	})
	settleFrames(tt)

	// Narrow viewport (390px) -> shows open-files count switcher pill and overflow sheet with batch close items.
	tt.Resize(390, 760)
	a.mobileInspector.Set(true)
	settleFrames(tt)
	wait("已打开的文件")
	click("已打开的文件")
	wait("sub1/cfg.go")
	if !tt.HasText("sub2/cfg.go") {
		t.Fatalf("overflow popover missing open tabs; texts=%v", tt.Texts())
	}
	if !tt.HasText("关闭其他标签页") || !tt.HasText("关闭右侧标签页") {
		t.Fatalf("overflow popover should render batch close items; texts=%v", tt.Texts())
	}

	// Switch to EN + Dark theme and verify clean rendering with zero untracked reads.
	a.lang.Set(LangEN)
	a.themeMode.Set(ThemeDark)
	settleFrames(tt)
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestFilesPanelEditSaveRevertInFlightAndGitRefresh(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	ec := newEditableFilesClient(mc, map[string]*editableRepoFile{
		"main.go": {content: "package main\n\nfunc main() {}\n"},
	})
	a := NewApp(ec, Options{Lang: LangZH, Theme: ThemeLight})
	// Select an idle session so SendMessage runs a turn cleanly.
	a.selectSession(client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}, false)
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

	// Open Changes tab first so Git panel is mounted and watches refreshTrigger.
	click("右侧边栏")
	click("更改")
	waitForUI(t, tt, 2*time.Second, "git status loaded", func() bool { return ec.statusCalls() >= 1 })
	click("放大面板")

	if !a.openWorkspaceFile("main.go") {
		t.Fatal("openWorkspaceFile(main.go) failed")
	}
	fs := a.panelSessionFor(a.activePanelScopePeek()).files
	waitForUI(t, tt, 2*time.Second, "main.go loaded", func() bool {
		tab := fs.tabByPath("main.go")
		return tab != nil && !tab.loading.Peek() && tab.preview != nil
	})
	settleFrames(tt)

	// Clean state: Revert & Save buttons MUST be hidden.
	if _, ok := tt.Find("保存"); ok {
		t.Fatal("Save button must be hidden when file has no unsaved edits")
	}
	if _, ok := tt.Find("撤销改动"); ok {
		t.Fatal("Revert button must be hidden when file has no unsaved edits")
	}

	// Edit buffer -> dirty badge + Revert & Save icon buttons appear.
	tab := fs.tabByPath("main.go")
	editFileTabText(tab, "// step 1\n")
	settleFrames(tt)
	if !tt.HasText("未保存") {
		t.Fatalf("expected 未保存 badge after edit; texts=%v", tt.Texts())
	}
	if _, ok := tt.Find("保存"); !ok {
		t.Fatal("expected Save button visible when dirty")
	}
	if _, ok := tt.Find("撤销改动"); !ok {
		t.Fatal("expected Revert button visible when dirty")
	}

	// Click Revert -> opens confirmation dialog; confirming restores original content and hides Save/Revert buttons again.
	click("撤销改动")
	waitForUI(t, tt, 2*time.Second, "revert confirm dialog", func() bool {
		return fs.revertConfirmOpen.Peek() && tt.HasText("撤销对“main.go”的改动？")
	})
	click("撤销")
	settleFrames(tt)
	if tab.isDirtyPeek() || strings.Contains(tab.preview.Buffer.String(), "// step 1") {
		t.Fatalf("Revert did not restore original content: %q", tab.preview.Buffer.String())
	}
	if _, ok := tt.Find("保存"); ok {
		t.Fatal("Save button must hide after revert")
	}

	// Edit again and gate the write RPC so we can verify in-flight saving state & re-entry guard.
	ec.fmu.Lock()
	ec.writeGate = make(chan struct{})
	ec.writeStart = make(chan protocol.RepositoryRequest, 2)
	ec.fmu.Unlock()
	statusBefore := ec.statusCalls()
	editFileTabText(tab, "// saved via button\n")
	settleFrames(tt)
	click("保存")

	select {
	case req := <-ec.writeStart:
		if req.Action != "write" || req.Path != "main.go" || req.Force {
			t.Fatalf("unexpected write req: %+v", req)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for write RPC")
	}
	settleFrames(tt)
	if !tab.saving.Peek() || !tt.HasText("保存中…") {
		t.Fatalf("expected saving state while write in flight; saving=%v texts=%v", tab.saving.Peek(), tt.Texts())
	}
	// Clicking Save again or pressing Cmd+S while saving must NOT trigger a second write.
	_ = tt.Click("保存")
	tt.Key(myui.Cmd, myui.KeyS)
	settleFrames(tt)
	if got := len(ec.writes()); got != 1 {
		t.Fatalf("expected 1 in-flight write, got %d", got)
	}

	// Release write -> clean, buttons hidden, disk updated, Git status refreshed.
	close(ec.writeGate)
	waitForUI(t, tt, 2*time.Second, "save completed", func() bool {
		return !tab.saving.Peek() && !tab.isDirtyPeek()
	})
	settleFrames(tt)
	if !strings.Contains(ec.diskContent("main.go"), "// saved via button") {
		t.Fatalf("disk content not updated: %q", ec.diskContent("main.go"))
	}
	if _, ok := tt.Find("保存"); ok {
		t.Fatal("Save button should hide after successful save")
	}
	waitForUI(t, tt, 2*time.Second, "git status refreshed after save", func() bool {
		return ec.statusCalls() > statusBefore
	})

	// Verify Cmd+S shortcut saves edits too.
	ec.fmu.Lock()
	ec.writeGate = nil
	ec.writeStart = nil
	ec.fmu.Unlock()
	editFileTabText(tab, "// saved via Cmd+S\n")
	settleFrames(tt)
	tt.Key(myui.Cmd, myui.KeyS)
	waitForUI(t, tt, 2*time.Second, "Cmd+S save completed", func() bool {
		return !tab.isDirtyPeek() && strings.Contains(ec.diskContent("main.go"), "// saved via Cmd+S")
	})

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestFilesPanelDiskConflictReloadKeepMineAndCleanAutoReload(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	ec := newEditableFilesClient(mc, map[string]*editableRepoFile{
		"a.go": {content: "package a\n// v1\n"},
		"b.go": {content: "package b\n// v1\n"},
		"c.go": {content: "package c\n// v1\n"},
	})
	a := NewApp(ec, Options{Lang: LangZH, Theme: ThemeLight})
	// Select an idle session so SendMessage runs a turn cleanly.
	a.selectSession(client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}, false)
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

	a.openWorkspaceFile("a.go")
	a.openWorkspaceFile("b.go")
	a.openWorkspaceFile("c.go")
	fs := a.panelSessionFor(a.activePanelScopePeek()).files
	waitForUI(t, tt, 2*time.Second, "all 3 files loaded", func() bool {
		return len(fs.tabs.Peek()) == 3 &&
			!fs.tabByPath("a.go").loading.Peek() &&
			!fs.tabByPath("b.go").loading.Peek() &&
			!fs.tabByPath("c.go").loading.Peek()
	})
	settleFrames(tt)

	// Make a.go dirty, leave c.go clean; external/Agent updates both on disk and finishes a turn.
	tabA := fs.tabByPath("a.go")
	tabB := fs.tabByPath("b.go")
	tabC := fs.tabByPath("c.go")
	editFileTabText(tabA, "// my unsaved edit\n")
	ec.setDiskFile("a.go", "package a\n// agent v2\n")
	ec.setDiskFile("c.go", "package c\n// agent v2\n")

	// Simulate Agent turn running -> idle via MockClient event stream.
	key := a.activeKey.Peek()
	if err := mc.SendMessage(context.Background(), key, "update files", client.SendOptions{}); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 2*time.Second, "conflict detected on a.go and auto-reload on c.go", func() bool {
		return tabA.diskConflict.Peek() && strings.Contains(tabC.preview.Buffer.String(), "// agent v2")
	})
	settleFrames(tt)
	if tabC.diskConflict.Peek() {
		t.Fatal("clean file c.go should auto-reload without showing conflict banner")
	}

	// Switch to a.go -> verify conflict bar & click 重新载入.
	click("a.go")
	waitForUI(t, tt, 2*time.Second, "conflict bar shown", func() bool {
		return tt.HasText("磁盘上的文件已更改") && tt.HasText("重新载入") && tt.HasText("保留我的")
	})
	click("重新载入")
	waitForUI(t, tt, 2*time.Second, "reloaded agent v2", func() bool {
		return !tabA.diskConflict.Peek() && !tabA.isDirtyPeek() && strings.Contains(tabA.preview.Buffer.String(), "// agent v2")
	})
	settleFrames(tt)

	// Switch to b.go -> edit, external process modifies disk before Save -> Save hits ErrFileConflict -> click 保留我的.
	click("b.go")
	editFileTabText(tabB, "// my b edit\n")
	ec.setDiskFile("b.go", "package b\n// external b edit\n")
	settleFrames(tt)
	click("保存")
	waitForUI(t, tt, 2*time.Second, "save conflict shown on b.go", func() bool {
		return tabB.diskConflict.Peek() && tt.HasText("保留我的")
	})
	settleFrames(tt)
	if !strings.Contains(ec.diskContent("b.go"), "// external b edit") {
		t.Fatal("conflicted save must not overwrite disk")
	}
	click("保留我的")
	waitForUI(t, tt, 2*time.Second, "keep mine force-saved b.go", func() bool {
		return !tabB.diskConflict.Peek() && !tabB.isDirtyPeek() && strings.Contains(ec.diskContent("b.go"), "// my b edit")
	})

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestFilesPanelCloseConfirmAndSavingGuard(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	ec := newEditableFilesClient(mc, map[string]*editableRepoFile{
		"keep.go":   {content: "package keep\n"},
		"clean1.go": {content: "package clean1\n"},
		"dirty.go":  {content: "package dirty\n"},
		"saving.go": {content: "package saving\n"},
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

	for _, rel := range []string{"keep.go", "clean1.go", "dirty.go", "saving.go"} {
		a.openWorkspaceFile(rel)
	}
	a.inspectorExpanded.Set(true)
	fs := a.panelSessionFor(a.activePanelScopePeek()).files
	waitForUI(t, tt, 2*time.Second, "all 4 tabs loaded", func() bool {
		if len(fs.tabs.Peek()) != 4 {
			return false
		}
		for _, t := range fs.tabs.Peek() {
			if t.loading.Peek() || t.preview == nil {
				return false
			}
		}
		return true
	})
	settleFrames(tt)

	// 1. Single-tab close on clean tab closes immediately with no dialog.
	click("关闭 clean1.go")
	if fs.tabByPath("clean1.go") != nil || fs.closeConfirmOpen.Peek() {
		t.Fatalf("clean tab did not close immediately: open=%v", fs.closeConfirmOpen.Peek())
	}

	// 2. Single-tab close on dirty tab opens "要保存吗" dialog -> Cancel keeps, Save saves & closes.
	dirtyTab := fs.tabByPath("dirty.go")
	editFileTabText(dirtyTab, "// unsaved\n")
	settleFrames(tt)
	click("关闭 dirty.go")
	waitForUI(t, tt, 2*time.Second, "close confirm dialog", func() bool {
		return fs.closeConfirmOpen.Peek() && tt.HasText("不保存") && tt.HasText("取消") && tt.HasText("保存")
	})
	click("取消")
	if fs.tabByPath("dirty.go") == nil || fs.closeConfirmOpen.Peek() {
		t.Fatal("Cancel should keep dirty tab open")
	}

	click("关闭 dirty.go")
	waitForUI(t, tt, 2*time.Second, "close confirm reopened", func() bool { return fs.closeConfirmOpen.Peek() })
	click("保存")
	waitForUI(t, tt, 2*time.Second, "dirty.go saved and closed", func() bool {
		return fs.tabByPath("dirty.go") == nil && strings.Contains(ec.diskContent("dirty.go"), "// unsaved")
	})

	// 3. Re-open dirty.go and verify Don't Save discards edits without writing to disk.
	a.openWorkspaceFile("dirty.go")
	waitForUI(t, tt, 2*time.Second, "dirty.go reopened", func() bool {
		tab := fs.tabByPath("dirty.go")
		return tab != nil && !tab.loading.Peek() && tab.preview != nil
	})
	editFileTabText(fs.tabByPath("dirty.go"), "// discard me\n")
	settleFrames(tt)
	click("关闭 dirty.go")
	waitForUI(t, tt, 2*time.Second, "confirm discard dialog", func() bool { return fs.closeConfirmOpen.Peek() })
	click("不保存")
	if fs.tabByPath("dirty.go") != nil {
		t.Fatal("Don't Save did not close dirty.go")
	}
	if strings.Contains(ec.diskContent("dirty.go"), "// discard me") {
		t.Fatal("Don't Save should not write edits to disk")
	}

	// 4. Attempting to close a tab while saving keeps it open and reports via toast.
	fs.tabByPath("saving.go").saving.Set(true)
	settleFrames(tt)
	click("关闭 saving.go")
	if fs.tabByPath("saving.go") == nil {
		t.Fatal("saving tab should remain open while save is in flight")
	}
	waitForUI(t, tt, 2*time.Second, "saving close guard toast", func() bool {
		return tt.HasText("文件正在保存中，请稍候再关闭")
	})
	fs.tabByPath("saving.go").saving.Set(false)

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestFilesPanelNonUTF8ReadOnlyAndUnsupportedEngine(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	ec := newEditableFilesClient(mc, map[string]*editableRepoFile{
		"testdata/legacy_gbk.txt": {
			content:  "传统 GBK 中文文本\n",
			readOnly: true,
			encoding: "gb18030",
		},
		"normal.go": {
			content:  "package normal\n",
			readOnly: false,
			encoding: "utf-8",
		},
	})
	a := NewApp(ec, Options{Lang: LangZH, Theme: ThemeDark})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	a.openWorkspaceFile("testdata/legacy_gbk.txt")
	fs := a.panelSessionFor(a.activePanelScopePeek()).files
	waitForUI(t, tt, 2*time.Second, "legacy_gbk loaded", func() bool {
		tab := fs.tabByPath("testdata/legacy_gbk.txt")
		return tab != nil && !tab.loading.Peek() && tab.preview != nil
	})
	settleFrames(tt)

	roTab := fs.tabByPath("testdata/legacy_gbk.txt")
	if !roTab.readOnly.Peek() || !roTab.preview.ReadOnly {
		t.Fatal("non-UTF-8 file must be read-only in editor")
	}
	if !tt.HasText("只读 · 非 UTF-8") || !tt.HasText("非 UTF-8 编码文件，当前以只读模式打开，无法编辑或保存。") {
		t.Fatalf("missing non-UTF-8 read-only badge/banner; texts=%v", tt.Texts())
	}
	if _, ok := tt.Find("保存"); ok {
		t.Fatal("Save button must be hidden for non-UTF-8 read-only file")
	}
	if _, ok := tt.Find("撤销改动"); ok {
		t.Fatal("Revert button must be hidden for non-UTF-8 read-only file")
	}
	tt.Key(myui.Cmd, myui.KeyS)
	settleFrames(tt)
	if len(ec.writes()) != 0 {
		t.Fatalf("Cmd+S on read-only file must not send write RPC, got %d", len(ec.writes()))
	}

	// Host without FeatureRepositoryWrite -> opens UTF-8 file read-only and never sends write.
	ecOld := newEditableFilesClient(client.NewMockClient(client.MockOptions{}), map[string]*editableRepoFile{
		"normal.go": {content: "package normal\n"},
	})
	ecOld.stripFeat = true
	aOld := NewApp(ecOld, Options{Lang: LangEN, Theme: ThemeLight})
	ttOld := newUITester(t, aOld.View, 1400, 840)
	defer ttOld.Close()
	settleFrames(ttOld)

	aOld.openWorkspaceFile("normal.go")
	fsOld := aOld.panelSessionFor(aOld.activePanelScopePeek()).files
	waitForUI(t, ttOld, 2*time.Second, "old engine normal.go loaded", func() bool {
		tab := fsOld.tabByPath("normal.go")
		return tab != nil && !tab.loading.Peek() && tab.preview != nil
	})
	settleFrames(ttOld)
	oldTab := fsOld.tabByPath("normal.go")
	if !oldTab.readOnly.Peek() || !oldTab.preview.ReadOnly {
		t.Fatal("file on Engine without FeatureRepositoryWrite must open read-only")
	}
	if !ttOld.HasText("Read-only") {
		t.Fatalf("expected Read-only badge on old Engine; texts=%v", ttOld.Texts())
	}
	ttOld.Key(myui.Cmd, myui.KeyS)
	settleFrames(ttOld)
	if len(ecOld.writes()) != 0 {
		t.Fatalf("old Engine must not receive write RPC, got %d", len(ecOld.writes()))
	}
}

func TestFilesPanelRevertConfirmCancelAndConfirm(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	ec := newEditableFilesClient(mc, map[string]*editableRepoFile{
		"note.go": {content: "package note\n\nfunc N() {}\n"},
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

	a.openWorkspaceFile("note.go")
	a.inspectorExpanded.Set(true)
	fs := a.panelSessionFor(a.activePanelScopePeek()).files
	waitForUI(t, tt, 2*time.Second, "note.go loaded", func() bool {
		tab := fs.tabByPath("note.go")
		return tab != nil && !tab.loading.Peek() && tab.preview != nil
	})
	settleFrames(tt)

	tab := fs.tabByPath("note.go")
	editFileTabText(tab, "// keep or revert\n")
	settleFrames(tt)

	// Clicking Revert opens confirmation dialog; Cancel preserves edits.
	click("撤销改动")
	waitForUI(t, tt, 2*time.Second, "revert confirm dialog shown", func() bool {
		return fs.revertConfirmOpen.Peek() &&
			tt.HasText("撤销对“note.go”的改动？") &&
			tt.HasText("文件将恢复到上次保存的内容，并清空撤销历史。此操作无法撤销。")
	})
	click("取消")
	settleFrames(tt)
	if fs.revertConfirmOpen.Peek() {
		t.Fatal("Cancel should close revert confirmation dialog")
	}
	if !tab.isDirtyPeek() || !strings.Contains(tab.preview.Buffer.String(), "// keep or revert") {
		t.Fatalf("Cancel must preserve unsaved edits: dirty=%v content=%q", tab.isDirtyPeek(), tab.preview.Buffer.String())
	}

	// Edge case: if tab enters saving state while dialog is open, confirming must safely close without reverting.
	click("撤销改动")
	waitForUI(t, tt, 2*time.Second, "revert confirm reopened", func() bool { return fs.revertConfirmOpen.Peek() })
	tab.saving.Set(true)
	settleFrames(tt)
	click("撤销")
	settleFrames(tt)
	if fs.revertConfirmOpen.Peek() {
		t.Fatal("confirming while saving should close dialog")
	}
	if !strings.Contains(tab.preview.Buffer.String(), "// keep or revert") {
		t.Fatalf("confirming while saving must not reset buffer: %q", tab.preview.Buffer.String())
	}
	tab.saving.Set(false)
	settleFrames(tt)

	// Confirming Revert when idle resets buffer to saved content and clears dirty state.
	click("撤销改动")
	waitForUI(t, tt, 2*time.Second, "revert confirm reopened for confirm", func() bool { return fs.revertConfirmOpen.Peek() })
	click("撤销")
	settleFrames(tt)
	if fs.revertConfirmOpen.Peek() {
		t.Fatal("confirming revert should close dialog")
	}
	if tab.isDirtyPeek() || strings.Contains(tab.preview.Buffer.String(), "// keep or revert") {
		t.Fatalf("confirming revert did not reset buffer: dirty=%v content=%q", tab.isDirtyPeek(), tab.preview.Buffer.String())
	}

	// Disk conflict scenario: revert confirmation warns that the disk version will be loaded,
	// and confirming reloads the external disk content.
	// Trigger conflict detection via the reload button so any in-flight stat from the prior revert
	// is superseded by a fresh stat against the updated disk file.
	editFileTabText(tab, "// conflicted local edit\n")
	ec.setDiskFile("note.go", "package note\n\n// external disk version\nfunc N() {}\n")
	settleFrames(tt)
	click("更多文件操作")
	click("重新加载文件")
	waitForUI(t, tt, 2*time.Second, "disk conflict detected on note.go", func() bool {
		return tab.diskConflict.Peek()
	})
	settleFrames(tt)

	click("撤销改动")
	waitForUI(t, tt, 2*time.Second, "conflict revert dialog copy shown", func() bool {
		return fs.revertConfirmOpen.Peek() &&
			tt.HasText("将放弃你的修改并载入磁盘上的版本，并清空撤销历史。此操作无法撤销。")
	})
	click("撤销")
	waitForUI(t, tt, 2*time.Second, "conflict revert reloads disk version", func() bool {
		return !tab.isDirtyPeek() &&
			!tab.diskConflict.Peek() &&
			strings.Contains(tab.preview.Buffer.String(), "// external disk version")
	})

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestFilesPanelStaleStatDoesNotClearSaveConflict(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	ec := newEditableFilesClient(mc, map[string]*editableRepoFile{
		"stale.go": {content: "package stale\n"},
		"other.go": {content: "package other\n"},
	})
	a := NewApp(ec, Options{Lang: LangZH, Theme: ThemeLight})
	// Select an idle session so SendMessage runs a turn cleanly.
	a.selectSession(client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}, false)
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

	a.openWorkspaceFile("other.go")
	a.openWorkspaceFile("stale.go")
	a.inspectorExpanded.Set(true)
	fs := a.panelSessionFor(a.activePanelScopePeek()).files
	waitForUI(t, tt, 2*time.Second, "files loaded", func() bool {
		t1, t2 := fs.tabByPath("stale.go"), fs.tabByPath("other.go")
		return t1 != nil && !t1.loading.Peek() && t1.preview != nil &&
			t2 != nil && !t2.loading.Peek() && t2.preview != nil
	})
	settleFrames(tt)

	tabStale := fs.tabByPath("stale.go")
	tabOther := fs.tabByPath("other.go")
	editFileTabText(tabStale, "// local edit\n")
	ec.setDiskFile("other.go", "package other\n// other v2\n")
	settleFrames(tt)

	// Start a batch stat that captures stale.go's pre-change hash and other.go's new hash,
	// then hold its response until after Save hits ErrFileConflict on stale.go.
	statGate := make(chan struct{})
	statStart := make(chan protocol.RepositoryRequest, 2)
	ec.fmu.Lock()
	ec.statGate = statGate
	ec.statStart = statStart
	ec.fmu.Unlock()

	if err := mc.SendMessage(context.Background(), a.activeKey.Peek(), "trigger stat", client.SendOptions{}); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 2*time.Second, "batch stat RPC started", func() bool {
		select {
		case <-statStart:
			return true
		default:
			return false
		}
	})

	ec.setDiskFile("stale.go", "package stale\n// external v2\n")
	click("保存")
	waitForUI(t, tt, 2*time.Second, "save conflict shown", func() bool {
		return tabStale.diskConflict.Peek() && tt.HasText("磁盘上的文件已更改")
	})

	// Release the stale stat; other.go's auto-reload proves the callback ran on the UI thread,
	// while stale.go's saveSeq guard must keep the newer save conflict intact.
	close(statGate)
	waitForUI(t, tt, 2*time.Second, "batch stat callback processed via other.go reload", func() bool {
		return strings.Contains(tabOther.preview.Buffer.String(), "// other v2")
	})
	settleFrames(tt)
	if !tabStale.diskConflict.Peek() || !tt.HasText("磁盘上的文件已更改") {
		t.Fatalf("stale stat cleared save conflict: diskConflict=%v texts=%v", tabStale.diskConflict.Peek(), tt.Texts())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestFilesPanelDiskConflictCloseConfirmOverwriteSave(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	ec := newEditableFilesClient(mc, map[string]*editableRepoFile{
		"conflict.go": {content: "package conflict\n// v1\n"},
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

	a.openWorkspaceFile("conflict.go")
	a.inspectorExpanded.Set(true)
	fs := a.panelSessionFor(a.activePanelScopePeek()).files
	waitForUI(t, tt, 2*time.Second, "conflict.go loaded", func() bool {
		tab := fs.tabByPath("conflict.go")
		return tab != nil && !tab.loading.Peek() && tab.preview != nil
	})
	settleFrames(tt)

	tab := fs.tabByPath("conflict.go")
	editFileTabText(tab, "// local edit\n")
	ec.setDiskFile("conflict.go", "package conflict\n// external v2\n")
	tab.diskConflict.Set(true)
	settleFrames(tt)

	// Closing a conflicted tab offers "覆盖保存" and force-saves + closes the tab.
	click("关闭 conflict.go")
	waitForUI(t, tt, 2*time.Second, "conflict close dialog shown", func() bool {
		return fs.closeConfirmOpen.Peek() && tt.HasText("覆盖保存") && tt.HasText("在磁盘上也发生了更改")
	})
	click("覆盖保存")
	waitForUI(t, tt, 2*time.Second, "conflict.go force-saved and closed", func() bool {
		return fs.tabByPath("conflict.go") == nil && strings.Contains(ec.diskContent("conflict.go"), "// local edit")
	})
	settleFrames(tt)
	if tt.HasText("已保存并保留当前编辑") {
		t.Fatalf("closing tab via overwrite save must not show conflict-banner toast; texts=%v", tt.Texts())
	}
	writes := ec.writes()
	if len(writes) != 1 || !writes[0].Force {
		t.Fatalf("expected single force write RPC, got %+v", writes)
	}

	// Verify EN label ("Overwrite & Save") as well.
	a.lang.Set(LangEN)
	a.openWorkspaceFile("conflict.go")
	waitForUI(t, tt, 2*time.Second, "conflict.go reopened", func() bool {
		tab := fs.tabByPath("conflict.go")
		return tab != nil && !tab.loading.Peek() && tab.preview != nil
	})
	tab = fs.tabByPath("conflict.go")
	editFileTabText(tab, "// en edit\n")
	ec.setDiskFile("conflict.go", "package conflict\n// external v3\n")
	tab.diskConflict.Set(true)
	settleFrames(tt)

	click("Close conflict.go")
	waitForUI(t, tt, 2*time.Second, "EN conflict close dialog", func() bool {
		return fs.closeConfirmOpen.Peek() && tt.HasText("Overwrite & Save")
	})
	click("Overwrite & Save")
	waitForUI(t, tt, 2*time.Second, "EN conflict.go force-saved and closed", func() bool {
		return fs.tabByPath("conflict.go") == nil && strings.Contains(ec.diskContent("conflict.go"), "// en edit")
	})
	settleFrames(tt)
	if tt.HasText("Saved and kept your edits") {
		t.Fatalf("closing tab via EN overwrite save must not show conflict-banner toast; texts=%v", tt.Texts())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestUnsavedFileCountAndDirtyFileCountForSession(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	ec := newEditableFilesClient(mc, map[string]*editableRepoFile{
		"a.go": {content: "package a\n"},
		"b.go": {content: "package b\n"},
		"c.go": {content: "package c\n"},
	})
	a := NewApp(ec, Options{Lang: LangZH, Theme: ThemeLight})
	key1 := client.SessionKey{HostID: "local-mac", SessionID: "sess-shoal-ui"}
	key2 := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
	a.selectSession(key1, false)
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	waitForUI(t, tt, 2*time.Second, "session 1 ready", func() bool {
		return a.activeSess.Peek().ID == key1.SessionID
	})
	settleFrames(tt)

	if a.UnsavedFileCount() != 0 || a.dirtyFileCountForSession(key1) != 0 || a.dirtyFileCountForSession(key2) != 0 {
		t.Fatalf("expected 0 unsaved files initially, got total=%d s1=%d s2=%d",
			a.UnsavedFileCount(), a.dirtyFileCountForSession(key1), a.dirtyFileCountForSession(key2))
	}

	a.openWorkspaceFile("a.go")
	a.openWorkspaceFile("b.go")
	a.openWorkspaceFile("c.go")
	fs1 := a.panelSessionFor("sess|" + key1.HostID + "|" + key1.SessionID).files
	waitForUI(t, tt, 2*time.Second, "session 1 files loaded", func() bool {
		return len(fs1.tabs.Peek()) == 3 &&
			fs1.tabByPath("a.go").preview != nil &&
			fs1.tabByPath("b.go").preview != nil &&
			fs1.tabByPath("c.go").preview != nil
	})
	editFileTabText(fs1.tabByPath("a.go"), "// dirty a\n")
	editFileTabText(fs1.tabByPath("b.go"), "// dirty b\n")
	settleFrames(tt)

	if got := a.dirtyFileCountForSession(key1); got != 2 {
		t.Fatalf("expected 2 dirty files in session 1, got %d", got)
	}
	if got := a.UnsavedFileCount(); got != 2 {
		t.Fatalf("expected 2 total unsaved files, got %d", got)
	}

	a.selectSession(key2, false)
	waitForUI(t, tt, 2*time.Second, "session 2 ready", func() bool {
		return a.activeSess.Peek().ID == key2.SessionID
	})
	a.openWorkspaceFile("c.go")
	fs2 := a.panelSessionFor("sess|" + key2.HostID + "|" + key2.SessionID).files
	waitForUI(t, tt, 2*time.Second, "session 2 c.go loaded", func() bool {
		tab := fs2.tabByPath("c.go")
		return tab != nil && tab.preview != nil
	})
	editFileTabText(fs2.tabByPath("c.go"), "// dirty c\n")
	settleFrames(tt)

	if got := a.dirtyFileCountForSession(key2); got != 1 {
		t.Fatalf("expected 1 dirty file in session 2, got %d", got)
	}
	if got := a.UnsavedFileCount(); got != 3 {
		t.Fatalf("expected 3 total unsaved files across sessions, got %d", got)
	}

	// Marking session 2 tab saved decrements both session and total counts.
	fs2.tabByPath("c.go").preview.Buffer.MarkSaved()
	if got := a.dirtyFileCountForSession(key2); got != 0 {
		t.Fatalf("expected 0 dirty files in session 2 after save, got %d", got)
	}
	if got := a.UnsavedFileCount(); got != 2 {
		t.Fatalf("expected 2 total unsaved files after save, got %d", got)
	}
}
