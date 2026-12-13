package ui

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
)

type panelTester struct {
	client.Client
	mu           sync.Mutex
	sideByParent map[client.SessionKey][]client.Session
	listCalls    []client.SessionKey
}

func newPanelTester(c client.Client) *panelTester {
	return &panelTester{Client: c, sideByParent: make(map[client.SessionKey][]client.Session)}
}

func (*panelTester) Repository(_ context.Context, _ string, p protocol.RepositoryRequest) (protocol.RepositoryResult, error) {
	switch p.Action {
	case "history":
		return protocol.RepositoryResult{
			History: []protocol.Revision{
				{ID: "1111111111111111111111111111111111111111", Title: "feat: panel overhaul", Author: "Alice", Date: "2026-12-13", Timestamp: time.Now().Add(-2 * time.Hour).Unix(), Refs: []string{"HEAD -> main"}},
			},
		}, nil
	case "revision":
		return protocol.RepositoryResult{
			Revision: &protocol.Revision{ID: p.Revision, Title: "feat: panel overhaul", Author: "Alice", Date: "2026-12-13"},
			Changes:  []protocol.Change{{Path: "src/demo.go", Status: "M", Added: 3, Deleted: 1}},
		}, nil
	case "branches":
		return protocol.RepositoryResult{Branch: "main", Branches: []string{"main", "feat/ui"}}, nil
	case "files":
		switch p.Path {
		case "":
			return protocol.RepositoryResult{
				Changes: []protocol.Change{{Path: ".agents", Status: "dir"}, {Path: "README.md", Status: "file"}},
			}, nil
		case ".agents":
			return protocol.RepositoryResult{
				Changes: []protocol.Change{{Path: "skills", Status: "dir"}},
			}, nil
		case ".agents/skills":
			return protocol.RepositoryResult{
				Changes: []protocol.Change{{Path: "jujutsu-workflow-extra-long-name", Status: "dir"}},
			}, nil
		default:
			return protocol.RepositoryResult{
				Changes: []protocol.Change{{Path: "SKILL.md", Status: "file"}},
			}, nil
		}
	case "read":
		return protocol.RepositoryResult{After: "# Shoal\n"}, nil
	default:
		return protocol.RepositoryResult{
			Branch:     "main",
			BaseBranch: "origin/main",
			Upstream:   "origin/main",
			Ahead:      1,
			Changes:    []protocol.Change{{Path: "src/demo.go", Status: "M", Added: 1}},
			Before:     "package old\n",
			After:      "package new\n",
		}, nil
	}
}

func (c *panelTester) CreateSessionAt(ctx context.Context, host, workspace string, provider client.Provider, _ string, loc client.SessionLocation) (client.Session, error) {
	ss, err := c.CreateSession(ctx, host, workspace, provider, "panel-model")
	if err != nil {
		return ss, err
	}
	ss.SideParentSessionID = loc.SideParentSessionID
	if loc.SideParentSessionID != "" {
		parentKey := client.SessionKey{HostID: host, SessionID: loc.SideParentSessionID}
		c.mu.Lock()
		c.sideByParent[parentKey] = append([]client.Session{ss}, c.sideByParent[parentKey]...)
		c.mu.Unlock()
	}
	return ss, nil
}

func (c *panelTester) ListSideChats(_ context.Context, parent client.SessionKey) ([]client.Session, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.listCalls = append(c.listCalls, parent)
	return append([]client.Session(nil), c.sideByParent[parent]...), nil
}

func (*panelTester) Worktrees(context.Context, string, string) ([]client.Worktree, error) {
	return nil, nil
}

func (c *panelTester) PanelDetail(k client.SessionKey) (client.Session, []client.Item, error) {
	ss, items, _, err := c.SessionDetail(k)
	return ss, items, err
}

func (c *panelTester) PanelSnapshot(k client.SessionKey) (client.Session, []client.Item, []client.DiffFile, error) {
	return c.SessionDetail(k)
}

func settlePanelAnim(tt *myui.Tester) {
	tt.Advance(260 * time.Millisecond)
	settleFrames(tt)
}

func TestWorkspacePanelNavigationAndExpand(t *testing.T) {
	pt := newPanelTester(client.NewMockClient(client.MockOptions{}))
	a := NewApp(pt, Options{Lang: LangZH})
	tt := myui.NewTester(a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	click := func(label string) {
		t.Helper()
		r, ok := tt.Find(label)
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q failed (found=%v rect=%+v): %v\ntexts=%v", label, ok, r, err, tt.Texts())
		}
		settlePanelAnim(tt)
	}
	wait := func(label string) {
		t.Helper()
		for i := 0; i < 100 && !tt.HasText(label); i++ {
			time.Sleep(time.Millisecond)
			tt.Frame()
		}
		if !tt.HasText(label) {
			t.Fatalf("timeout waiting for %q, texts=%v", label, tt.Texts())
		}
		settlePanelAnim(tt)
	}

	// Open right panel -> Panel Home
	click("切换变更面板")
	wait("侧边对话")
	if tt.HasText("分叉对话") {
		t.Fatal("Fork chat entry should be removed from panel home")
	}

	// Open Git Changes tab -> narrow mode file list
	click("更改")
	wait("main")
	wait("demo.go")

	// Verify tab pill is vertically centered with the "+" button inside the tab strip.
	chipRect, chipOK := tt.Find("更改")
	plusRect, plusOK := tt.Find("新建标签页")
	if !chipOK || !plusOK {
		t.Fatalf("missing tab strip elements: chip=%v plus=%v", chipOK, plusOK)
	}
	if dy := chipRect.Y - plusRect.Y; dy < -1.5 || dy > 1.5 {
		t.Fatalf("tab pill not vertically aligned with + button: chip=%+v plus=%+v", chipRect, plusRect)
	}

	// Fold & unfold directory
	click("src")
	if tt.HasText("demo.go") {
		t.Fatal("directory did not fold")
	}
	click("src")
	wait("demo.go")

	// Click file in narrow mode -> opens diff view with Unified/Split
	click("src/demo.go")
	wait(a.strPeek().DiffSplit)
	click(a.strPeek().DiffSplit)
	click("返回")
	wait("main")

	// Expand panel -> smoothly fills full content pane beside sidebar (~1110px on 1400px window)
	// and automatically switches Git Changes into wide two-pane mode (file list + diff side-by-side)!
	click("放大面板")
	if !a.inspectorExpanded.Peek() {
		t.Fatal("expected inspectorExpanded true after clicking expand")
	}
	wait("还原面板")
	wait(a.strPeek().DiffSplit) // diff pane visible simultaneously in wide mode!
	if !tt.HasText("demo.go") {
		t.Fatal("expected file list to stay visible alongside diff in wide expanded mode")
	}
	tabRect, ok := tt.Find("新建标签页")
	if !ok || tabRect.X < 1200 {
		t.Fatalf("expected expanded panel to fill full right content area, new-tab rect=%+v", tabRect)
	}

	// Restore panel back to split width
	click("还原面板")
	if a.inspectorExpanded.Peek() {
		t.Fatal("expected inspectorExpanded false after clicking restore")
	}

	// Multi-tab: click "+" to return to Panel Home while keeping Changes tab open
	click("新建标签页")
	wait("文件查看器")
	if !tt.HasText("更改") {
		t.Fatal("expected Changes tab to remain in tab strip on Panel Home")
	}

	// Open Side Chat tab -> stays an ephemeral draft until a message is actually sent!
	main := a.activeKey.Peek()
	click("侧边对话")
	if a.activeKey.Peek() != main {
		t.Fatal("side chat changed main selection")
	}
	pt.mu.Lock()
	beforeCount := len(pt.sideByParent[main])
	pt.mu.Unlock()
	if beforeCount != 0 {
		t.Fatalf("expected zero persisted side chats before sending a message, got %d", beforeCount)
	}
	// Type & send first message -> materializes side chat linked to parent session ID on demand
	for _, st := range a.panelSessions {
		for _, tab := range st.tabs.Peek() {
			if tab.kind == tabSideChat && tab.draftText != nil {
				tab.draftText.Set("Hello side chat")
			}
		}
	}
	settleFrames(tt)
	click("发送")
	wait("在主窗口打开")
	pt.mu.Lock()
	sides := append([]client.Session(nil), pt.sideByParent[main]...)
	calls := append([]client.SessionKey(nil), pt.listCalls...)
	pt.mu.Unlock()
	if a.activeKey.Peek() != main || len(sides) != 1 || sides[0].SideParentSessionID != main.SessionID {
		t.Fatalf("side chat did not link to parent session on send: sideByParent=%+v", sides)
	}
	if len(calls) == 0 || calls[0] != main {
		t.Fatalf("expected on-demand ListSideChats for parent %v, got %+v", main, calls)
	}

	// Opening a second side chat while the first is still open must create a new draft tab (no tab.id collision).
	click("新建标签页")
	wait("侧边对话")
	click("侧边对话")
	sideTabs := 0
	for _, st := range a.panelSessions {
		for _, tab := range st.tabs.Peek() {
			if tab.kind == tabSideChat {
				sideTabs++
			}
		}
	}
	if sideTabs != 2 {
		t.Fatalf("expected 2 side chat tabs (1 persisted + 1 new draft), got %d", sideTabs)
	}

	// Switch back to Changes tab directly via tab strip
	click("更改")
	wait("main")

	// Open History tab via "+" -> Home -> History
	click("新建标签页")
	wait("历史")
	click("历史")
	wait("feat: panel overhaul")

	// Open File Viewer in wide mode and drill deep into nested folders -> verify breadcrumb never overlaps Refresh button!
	click("新建标签页")
	wait("文件查看器")
	click("文件查看器")
	wait(".agents")
	click("放大面板")
	click(".agents")
	wait("skills")
	click("skills")
	wait("jujutsu-workflow-extra-long-name")
	click("jujutsu-workflow-extra-long-name")
	wait("SKILL.md")
	crumbRect, cOK := tt.Find("jujutsu-workflow-extra-long-name")
	refreshRect, rOK := tt.Find("刷新")
	if !cOK || !rOK {
		t.Fatalf("missing breadcrumb or refresh button: crumb=%v refresh=%v", cOK, rOK)
	}
	if crumbRect.X+crumbRect.W > refreshRect.X+1 {
		t.Fatalf("breadcrumb overlapped refresh button: crumb=%+v refresh=%+v", crumbRect, refreshRect)
	}

	// Closing an expanded panel via toggleInspector must reset inspectorExpanded.
	a.toggleInspector(layoutDesktop)
	settleFrames(tt)
	if a.inspectorOpen.Peek() || a.inspectorExpanded.Peek() {
		t.Fatalf("expected toggleInspector close to reset both open and expanded: open=%v expanded=%v", a.inspectorOpen.Peek(), a.inspectorExpanded.Peek())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}
