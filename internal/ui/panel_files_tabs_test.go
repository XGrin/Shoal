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
		c.fmu.Unlock()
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

	// Open from Diff view ("在文件查看器中打开") -> opens as a tab.
	click("右侧边栏")
	click("更改")
	wait("a.go")
	click("放大面板")
	wait("在文件查看器中打开")
	click("在文件查看器中打开")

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

	// Narrow viewport (390px) -> shows open-files count switcher pill and overflow popover.
	tt.Resize(390, 760)
	a.mobileInspector.Set(true)
	settleFrames(tt)
	wait("已打开的文件")
	click("已打开的文件")
	wait("关闭其他")
	if !tt.HasText("sub1/cfg.go") || !tt.HasText("sub2/cfg.go") {
		t.Fatalf("overflow popover missing open tabs; texts=%v", tt.Texts())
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

	// Click Revert -> restores original content and hides Save/Revert buttons again.
	click("撤销改动")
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

func TestFilesPanelCloseConfirmAndBatchBlockedReasons(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	ec := newEditableFilesClient(mc, map[string]*editableRepoFile{
		"keep.go":     {content: "package keep\n"},
		"clean1.go":   {content: "package clean1\n"},
		"dirty.go":    {content: "package dirty\n"},
		"saving.go":   {content: "package saving\n"},
		"conflict.go": {content: "package conflict\n"},
		"clean2.go":   {content: "package clean2\n"},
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

	for _, rel := range []string{"keep.go", "clean1.go", "dirty.go", "saving.go", "conflict.go", "clean2.go"} {
		a.openWorkspaceFile(rel)
	}
	a.inspectorExpanded.Set(true)
	fs := a.panelSessionFor(a.activePanelScopePeek()).files
	waitForUI(t, tt, 2*time.Second, "all 6 tabs loaded", func() bool {
		if len(fs.tabs.Peek()) != 6 {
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

	// 2. Single-tab close on dirty tab opens "要保存吗" dialog -> Cancel keeps, Don't Save closes.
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

	// Test Save in close-confirm dialog -> saves and closes tab.
	click("关闭 dirty.go")
	waitForUI(t, tt, 2*time.Second, "close confirm reopened", func() bool { return fs.closeConfirmOpen.Peek() })
	click("保存")
	waitForUI(t, tt, 2*time.Second, "dirty.go saved and closed", func() bool {
		return fs.tabByPath("dirty.go") == nil && strings.Contains(ec.diskContent("dirty.go"), "// unsaved")
	})

	// Re-open dirty.go and test Don't Save.
	a.openWorkspaceFile("dirty.go")
	waitForUI(t, tt, 2*time.Second, "dirty.go reopened", func() bool {
		tab := fs.tabByPath("dirty.go")
		return tab != nil && !tab.loading.Peek() && tab.preview != nil
	})
	editFileTabText(fs.tabByPath("dirty.go"), "// discard me\n")
	settleFrames(tt)

	// Mark saving.go as in-flight saving and conflict.go as diskConflict.
	fs.tabByPath("saving.go").saving.Set(true)
	fs.tabByPath("conflict.go").diskConflict.Set(true)

	// Switch to keep.go and trigger "关闭其他" via overflow menu.
	click("keep.go")
	click("已打开的文件")
	waitForUI(t, tt, 2*time.Second, "overflow close others", func() bool { return tt.HasText("关闭其他") })
	click("关闭其他")

	// clean2.go should be closed; saving.go, conflict.go, dirty.go must stay open with reason list dialog.
	waitForUI(t, tt, 2*time.Second, "batch blocked dialog", func() bool {
		return fs.batchBlockedOpen.Peek() &&
			tt.HasText("以下 3 个标签页无法关闭") &&
			tt.HasText("正在保存中") &&
			tt.HasText("存在磁盘冲突") &&
			tt.HasText("有未保存更改")
	})
	if fs.tabByPath("clean2.go") != nil {
		t.Fatal("clean2.go should have been closed by Close others")
	}
	if fs.tabByPath("saving.go") == nil || fs.tabByPath("conflict.go") == nil || fs.tabByPath("dirty.go") == nil {
		t.Fatal("blocked tabs should remain open")
	}

	// Click "定位到首个文件" -> closes dialog and focuses the first blocked tab.
	firstBlocked := fs.batchBlocked.Peek().items[0].path
	click("定位到首个文件")
	if fs.batchBlockedOpen.Peek() || fs.selected.Peek() != firstBlocked {
		t.Fatalf("Jump to first file failed: open=%v sel=%q want=%q", fs.batchBlockedOpen.Peek(), fs.selected.Peek(), firstBlocked)
	}

	// Test Don't Save on dirty.go -> closes without writing "// discard me".
	click("关闭 dirty.go")
	waitForUI(t, tt, 2*time.Second, "confirm discard dialog", func() bool { return fs.closeConfirmOpen.Peek() })
	click("不保存")
	if fs.tabByPath("dirty.go") != nil {
		t.Fatal("Don't Save did not close dirty.go")
	}
	if strings.Contains(ec.diskContent("dirty.go"), "// discard me") {
		t.Fatal("Don't Save should not write edits to disk")
	}

	// Clear saving flag so cleanup is tidy, and also verify "关闭右侧 / Close to the right".
	fs.tabByPath("saving.go").saving.Set(false)
	a.openWorkspaceFile("clean1.go")
	waitForUI(t, tt, 2*time.Second, "clean1.go reopened on right", func() bool {
		tab := fs.tabByPath("clean1.go")
		return tab != nil && !tab.loading.Peek()
	})
	// Tabs now: keep.go, saving.go (clean), conflict.go (conflict), clean1.go (clean).
	// Trigger "关闭右侧" from keep.go -> closes saving.go & clean1.go, blocks conflict.go.
	click("keep.go")
	click("已打开的文件")
	waitForUI(t, tt, 2*time.Second, "overflow close right", func() bool { return tt.HasText("关闭右侧") })
	click("关闭右侧")
	waitForUI(t, tt, 2*time.Second, "close right blocked dialog", func() bool {
		return fs.batchBlockedOpen.Peek() &&
			tt.HasText("以下 1 个标签页无法关闭") &&
			tt.HasText("存在磁盘冲突")
	})
	if fs.tabByPath("saving.go") != nil || fs.tabByPath("clean1.go") != nil {
		t.Fatal("clean tabs to the right should have closed")
	}
	if fs.tabByPath("keep.go") == nil || fs.tabByPath("conflict.go") == nil {
		t.Fatal("anchor tab and conflicted tab should remain open")
	}
	click("知道了")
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
