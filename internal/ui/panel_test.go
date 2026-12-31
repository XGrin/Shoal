package ui

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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
	repoReqs     []protocol.RepositoryRequest
}

func newPanelTester(c client.Client) *panelTester {
	return &panelTester{Client: c, sideByParent: make(map[client.SessionKey][]client.Session)}
}

func (c *panelTester) Repository(_ context.Context, _ string, p protocol.RepositoryRequest) (protocol.RepositoryResult, error) {
	c.mu.Lock()
	c.repoReqs = append(c.repoReqs, p)
	c.mu.Unlock()
	if p.Scope == "turn" {
		return protocol.RepositoryResult{Branch: "main", TurnMissing: true}, nil
	}
	switch p.Action {
	case "probe":
		return protocol.RepositoryResult{GitState: protocol.GitReady}, nil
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
		return protocol.RepositoryResult{
			Branch:         "main",
			Branches:       []string{"main", "feat/ui"},
			RemoteBranches: []string{"origin/main", "origin/release"},
			BranchTags:     map[string]string{"feat/ui": "↑2"},
		}, nil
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
	case "diff":
		if p.Path == "Test.txt" {
			return protocol.RepositoryResult{}, nil
		}
		return protocol.RepositoryResult{
			Before: "package old\n",
			After:  "package new\n",
		}, nil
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

func (c *panelTester) DeleteSession(ctx context.Context, key client.SessionKey) error {
	if err := c.Client.DeleteSession(ctx, key); err != nil {
		return err
	}
	c.mu.Lock()
	for parent, list := range c.sideByParent {
		if parent.HostID != key.HostID {
			continue
		}
		var kept []client.Session
		for _, ss := range list {
			if ss.ID != key.SessionID {
				kept = append(kept, ss)
			}
		}
		c.sideByParent[parent] = kept
	}
	c.mu.Unlock()
	return nil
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
	tt := newUITester(t, a.View, 1400, 840)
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
		waitForUI(t, tt, 2*time.Second, label, func() bool { return tt.HasText(label) })
		settlePanelAnim(tt)
	}

	// Open right panel -> Panel Home
	click("右侧边栏")
	wait("侧边对话")
	if tt.HasText("分叉对话") {
		t.Fatal("Fork chat entry should be removed from panel home")
	}
	texts := tt.Texts()
	for _, hint := range []string{"F", "T", "C", "H"} {
		if slices.Contains(texts, hint) {
			t.Fatalf("panel home should not render shortcut hint %q; texts=%v", hint, texts)
		}
	}
	if err := tt.Focus("文件"); err != nil {
		t.Fatal(err)
	}
	for _, k := range []myui.Key{myui.KeyF, myui.KeyT, myui.KeyS, myui.KeyC, myui.KeyH} {
		tt.Key(0, k)
		settleFrames(tt)
	}
	key0 := a.activeKey.Peek()
	if got := len(a.panelSessionFor("sess|" + key0.HostID + "|" + key0.SessionID).tabs.Peek()); got != 0 {
		t.Fatalf("panel home single-key shortcuts should be disabled, opened %d tabs", got)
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

	// Narrow panels keep the file list and draft mounted while expanding a patch.
	key := a.activeKey.Peek()
	g := a.panelSessionFor("sess|" + key.HostID + "|" + key.SessionID).git
	click("src/demo.go")
	if !g.expanded["src/demo.go"].Peek() || !tt.HasText("demo.go") {
		t.Fatal("missing inline diff")
	}
	oldLayout := a.diffLayout.Peek()
	click(a.strPeek().DiffSplit)
	if a.diffLayout.Peek() == oldLayout {
		t.Fatal("split toggle ignored")
	}
	click("自动换行")
	if !g.wrap.Peek() {
		t.Fatal("wrap toggle ignored")
	}
	click("src/demo.go")
	if g.expanded["src/demo.go"].Peek() {
		t.Fatal("inline diff stayed open")
	}
	click("更改范围")
	wait("自上次提交以来，无论是否已暂存")
	wait("这个分支离开基准分支以来的全部更改")
	wait("这个对话上一轮所做的更改")
	click("上一轮")
	wait("还没有看到一轮")
	if _, ok := tt.AccessNamed("提交选项"); ok {
		t.Fatal("turn scope offers commit")
	}
	click("更改范围")
	click("分支")
	wait("origin/main")
	click("比较对象")
	wait("feat/ui")
	click("feat/ui")
	wait("demo.go")
	if g.base != "feat/ui" || g.scope.Peek() != "branch" {
		t.Fatal("base selection failed")
	}
	click("更改范围")
	click("工作区")
	wait("demo.go")

	// Expand panel -> smoothly fills full content pane beside sidebar (~1110px on 1400px window)
	// and automatically switches Git Changes into wide two-pane mode (file list + diff side-by-side)!
	splitWidth := a.listEl.LayoutBounds().W
	zoom := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		for range 8 {
			tt.Advance(20 * time.Millisecond)
			tt.Frame()
			if got := a.listEl.LayoutBounds().W; math.Abs(float64(got-splitWidth)) > 1 {
				t.Fatalf("%s reflowed transcript from %v to %v", label, splitWidth, got)
			}
		}
		settlePanelAnim(tt)
	}
	zoom("放大面板")
	if !a.inspectorExpanded.Peek() {
		t.Fatal("expected inspectorExpanded true after clicking expand")
	}
	wait("还原面板")
	wait("src/demo.go") // wide diff header
	if !tt.HasText("demo.go") {
		t.Fatal("expected file list to stay visible alongside diff in wide expanded mode")
	}
	tabRect, ok := tt.Find("新建标签页")
	expandedClose, found := tt.Find("关闭标签页")
	toolbarEnd, hasToolbar := tt.Find("更多操作")
	if !ok || !found || tabRect.X-expandedClose.X-expandedClose.W > 16 || !hasToolbar || toolbarEnd.X+toolbarEnd.W < 1200 {
		t.Fatalf("expected expanded panel to fill full right content area, new-tab rect=%+v close rect=%+v", tabRect, expandedClose)
	}

	// Restore panel back to split width
	zoom("还原面板")
	if a.inspectorExpanded.Peek() {
		t.Fatal("expected inspectorExpanded false after clicking restore")
	}

	// Multi-tab: click "+" to return to Panel Home while keeping Changes tab open
	click("新建标签页")
	wait("文件")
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
	wait("Hello side chat")
	var sides []client.Session
	var calls []client.SessionKey
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		pt.mu.Lock()
		sides = append([]client.Session(nil), pt.sideByParent[main]...)
		calls = append([]client.SessionKey(nil), pt.listCalls...)
		pt.mu.Unlock()
		if len(sides) == 1 {
			break
		}
		settleFrames(tt)
		time.Sleep(10 * time.Millisecond)
	}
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

	// The new draft is visible at the end of the strip. Scroll back to Changes.
	plus, found := tt.Find("新建标签页")
	if !found {
		t.Fatal("missing new tab button")
	}
	tt.Scroll(myui.Point{X: plus.X - 60, Y: plus.Center().Y}, 0, -400)
	settlePanelAnim(tt)
	click("更改")
	wait("main")

	// Open History tab via "+" -> Home -> History
	click("新建标签页")
	wait("历史")
	click("历史")
	wait("feat: panel overhaul")

	// Open File Viewer in wide mode and drill deep into nested folders -> verify breadcrumb never overlaps Refresh button!
	click("新建标签页")
	wait("文件")
	click("文件")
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

func TestSubagentDelegationTreePanelAndSenderCaption(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	pt := newPanelTester(mock)
	a := NewApp(pt, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	parent := a.activeSess.Peek()
	if parent.ID == "" {
		t.Fatal("expected active parent session")
	}

	// Create a real child session on mock client and tag it as a delegated subagent.
	childSess, err := mock.CreateSession(context.Background(), parent.HostID, parent.WorkspaceID, client.ProviderCodex, "gpt-5.3-codex")
	if err != nil {
		t.Fatalf("CreateSession child: %v", err)
	}
	if err := mock.SendMessage(context.Background(), childSess.Key(), "列出当前工作目录的文件名", client.SendOptions{Provider: client.ProviderCodex}); err != nil {
		t.Fatalf("SendMessage child: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		settleFrames(tt)
		if ss, _, _, err := mock.SessionDetail(childSess.Key()); err == nil && ss.State == client.SessionIdle {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	settleFrames(tt)
	childSess.ParentSessionID = parent.ID
	childSess.Title = "当前目录文件概览"
	childSess.State = client.SessionIdle

	curByH := a.sessionsByH.Peek()
	nextByH := make(map[string][]client.Session, len(curByH))
	for h, list := range curByH {
		nextByH[h] = append([]client.Session(nil), list...)
	}
	replaced := false
	for i, ss := range nextByH[parent.HostID] {
		if ss.ID == childSess.ID {
			nextByH[parent.HostID][i] = childSess
			replaced = true
			break
		}
	}
	if !replaced {
		nextByH[parent.HostID] = append(nextByH[parent.HostID], childSess)
	}
	a.sessionsByH.Set(nextByH)

	// Inject two delegation notices (one completed with live title, one failed) into the parent transcript.
	doneNotice := newTranscriptRow(client.Item{
		ID: "del-1", TurnID: "turn-del", Kind: client.ItemStatusNotice,
		Notice: &client.StatusNotice{
			ChildSessionID: childSess.ID,
			Title:          "旧临时标题",
			Detail:         "completed",
			Provider:       client.ProviderCodex,
		},
	})
	failNotice := newTranscriptRow(client.Item{
		ID: "del-2", TurnID: "turn-del", Kind: client.ItemStatusNotice,
		Notice: &client.StatusNotice{
			ChildSessionID: "sub-failed",
			Title:          "",
			Detail:         "failed",
		},
	})
	a.setTranscriptRows(append(a.rows.Peek(), doneNotice, failNotice))
	settleFrames(tt)

	// Verify standalone Zeron delegation block renders header, live suggested title, provider, and failed status.
	for _, want := range []string{"已委派给 2 个子代理", "当前目录文件概览", "Codex", "子代理", "失败"} {
		if !tt.HasText(want) {
			t.Fatalf("expected delegation tree text %q, got texts=%v", want, tt.Texts())
		}
	}

	// The open space to the right of the child title is part of the row.
	header := rowControlBounds(t, tt, "已委派给 2 个子代理")
	childRow := rowControlBounds(t, tt, "当前目录文件概览")
	failedRow := rowControlBounds(t, tt, "子代理")
	assertRowButtons(t, tt, failedRow, map[string]string{"子代理": "失败"})
	tt.ClickAt(myui.Point{X: header.X + header.W - 5, Y: childRow.Center().Y})
	settlePanelAnim(tt)
	if !a.inspectorOpen.Peek() {
		t.Fatal("expected clicking delegation child on desktop to open right-hand workspace panel")
	}
	scope := "sess|" + parent.HostID + "|" + parent.ID
	st := a.panelSessionFor(scope)
	tab := st.findSideChat(childSess.ID)
	if tab == nil || tab.kind != tabSideChat {
		t.Fatalf("expected child opened as interactive tabSideChat, got %+v", tab)
	}
	if st.activeTabID.Peek() != tab.id {
		t.Fatalf("expected child tab %q to be active, got %q", tab.id, st.activeTabID.Peek())
	}
	a.closeInspector()
	settlePanelAnim(tt)
	if err := tt.Click("当前目录文件概览"); err != nil {
		t.Fatal(err)
	}
	settlePanelAnim(tt)
	if !a.inspectorOpen.Peek() || st.activeTabID.Peek() != tab.id {
		t.Fatal("clicking the child label did not reopen its tab")
	}

	waitForUI(t, tt, 2*time.Second, "side conversation", func() bool {
		return tab.conversation != nil && tab.conversation.lane.ready.Peek()
	})
	side := tab.conversation
	side.setActiveSession(childSess)
	side.setTranscriptRows([]*transcriptRow{newTranscriptRow(client.Item{ID: "child-user", Kind: client.ItemUserMessage, Markdown: "子任务"})})
	history := []*transcriptRow{doneNotice, failNotice}
	for i := range 35 {
		history = append(history, newTranscriptRow(client.Item{ID: fmt.Sprint(i), Kind: client.ItemAssistantMessage, Markdown: "后续消息"}))
	}
	a.setTranscriptRows(history)
	doneNotice.delGroup.open.Set(false)
	settleFrames(tt)
	a.listEl.ScrollToEnd()
	settleFrames(tt)
	if tt.HasText("返回主会话") {
		t.Fatal("redundant parent action in panel")
	}
	mainRect, sideRect := a.listEl.LayoutBounds(), side.listEl.LayoutBounds()
	if err := tt.Click("放大面板"); err != nil {
		t.Fatal(err)
	}
	settlePanelAnim(tt)
	full := side.listEl.LayoutBounds()
	if math.Abs(float64(full.X-mainRect.X)) > 2 || math.Abs(float64(full.X+full.W-sideRect.X-sideRect.W)) > 2 {
		t.Fatalf("expanded side chat %v should span %v and %v", full, mainRect, sideRect)
	}
	if err := tt.Click("消息来自"); err != nil {
		t.Fatal(err)
	}
	settlePanelAnim(tt)
	if got := side.listEl.LayoutBounds(); math.Abs(float64(got.X-sideRect.X)) > 2 || math.Abs(float64(got.W-sideRect.W)) > 2 {
		t.Fatalf("restored %v want %v", got, sideRect)
	}
	if !doneNotice.delGroup.open.Peek() || a.listEl.AtEnd() || a.activeKey.Peek() != parent.Key() || st.activeTabID.Peek() != tab.id {
		t.Fatal("sender click failed to reveal parent delegation in place")
	}

	// Switch to Panel Home ("+") -> subagent must appear inside unified "侧边对话" section, with NO separate "子智能体" section!
	if err := tt.Click("新建标签页"); err != nil {
		t.Fatalf("click new tab failed: %v", err)
	}
	settlePanelAnim(tt)
	if tt.HasText("子智能体") {
		t.Fatalf("subagents should be unified under 侧边对话, not a separate 子智能体 section: texts=%v", tt.Texts())
	}
	if !tt.HasText("侧边对话") || !tt.HasText("当前目录文件概览") {
		t.Fatalf("expected subagent inside Panel Home 侧边对话 list, texts=%v", tt.Texts())
	}

	// Verify delegated sender caption ("消息来自 <ParentTitle>") renders above the delegated subagent's first user message.
	subCaptionApp := NewApp(mock, Options{Lang: LangZH})
	subCaptionApp.sessionsByH.Set(nextByH)
	subCaptionApp.setActiveSession(childSess)
	subCaptionApp.setTranscriptRows([]*transcriptRow{
		newTranscriptRow(client.Item{ID: "u-1", TurnID: "t-1", Kind: client.ItemUserMessage, Markdown: "列出当前工作目录的文件名"}),
	})
	ttCap := newUITester(t, subCaptionApp.View, 1100, 760)
	defer ttCap.Close()
	settleFrames(ttCap)
	if !ttCap.HasText("消息来自") || !ttCap.HasText(parent.Title) {
		t.Fatalf("expected delegated sender caption '消息来自' + parent title %q, got texts=%v", parent.Title, ttCap.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
	if u := ttCap.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
}

// Hold the reply so both surfaces see the same running-before-user event order.
type heldPanelClient struct {
	*panelTester
	sent client.SessionKey
}

func (c *heldPanelClient) SendMessage(_ context.Context, k client.SessionKey, _ string, _ client.SendOptions) error {
	c.sent = k
	return nil
}

func TestPanelConversationRisesAndKeepsProgressInTranscript(t *testing.T) {
	c := &heldPanelClient{panelTester: newPanelTester(client.NewMockClient(client.MockOptions{}))}
	shell := NewApp(c, Options{Lang: LangZH})
	tt := newUITester(t, shell.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)
	parent := shell.activeKey.Peek()
	shell.draft.Set("独立的主窗口草稿")
	shell.inspectorOpen.Set(true)
	settlePanelAnim(tt)
	if err := tt.Click("侧边对话"); err != nil {
		t.Fatal(err)
	}
	settlePanelAnim(tt)
	st := shell.panelSessionFor("sess|" + parent.HostID + "|" + parent.SessionID)
	tab := st.findSideChat("")
	if tab == nil || tab.conversation == nil {
		t.Fatal("missing lane")
	}
	a := tab.conversation
	a.draft.Set("第一轮")
	a.sendMessage()
	waitForUI(t, tt, 2*time.Second, "side chat send", func() bool { return c.sent.SessionID != "" })
	key := c.sent
	if key == parent {
		t.Fatal("incorrect destination", key)
	}
	var history []*transcriptRow
	for i := range 25 {
		history = append(history, newTranscriptRow(client.Item{ID: fmt.Sprint(i), Kind: client.ItemAssistantMessage, Markdown: "上一轮的历史记录\n\n第二段"}))
	}
	a.setTranscriptRows(history)
	settleFrames(tt)
	a.draft.Set("侧边消息置顶")
	a.sendMessage()
	ss := a.activeSess.Peek()
	ss.State = client.SessionRunning
	ss.ActiveTurnID = "next"
	shell.applyEvent(client.Event{Kind: client.EventSessionUpdated, HostID: key.HostID, SessionID: key.SessionID, Session: &ss})
	settleFrames(tt)
	shell.applyEvent(client.Event{Kind: client.EventItemAdded, HostID: key.HostID, SessionID: key.SessionID, Item: &client.Item{ID: "next-user", TurnID: "next", Kind: client.ItemUserMessage, Markdown: "侧边消息置顶"}})
	settleFrames(tt)
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	prompt, ok := tt.Find("侧边消息置顶")
	if !ok || math.Abs(float64(prompt.Y-a.listEl.Bounds().Y-22)) > 4 {
		t.Fatalf("prompt=%v list=%v", prompt, a.listEl.Bounds())
	}
	progress, ok := tt.Find(phaseText(phaseThinking, 0, LangZH))
	if !ok || progress.Y <= prompt.Y || progress.Y > prompt.Y+120 {
		t.Fatalf("progress=%v prompt=%v", progress, prompt)
	}
	if shell.draft.Peek() != "独立的主窗口草稿" || shell.risenPromptID.Peek() != "" || shell.activeKey.Peek() != parent {
		t.Fatal("side send affected main conversation")
	}
	a.draft.Set("切换标签后继续发送")
	a.sendMessage()
	if len(a.compose.queues[key]) != 1 {
		t.Fatal("message not queued")
	}
	st.activeTabID.Set("")
	settleFrames(tt)
	c.sent = client.SessionKey{}
	ss.State, ss.ActiveTurnID = client.SessionIdle, ""
	shell.applyEvent(client.Event{Kind: client.EventSessionUpdated, HostID: key.HostID, SessionID: key.SessionID, Session: &ss})
	settleFrames(tt)
	if c.sent != key || len(a.compose.queues[key]) != 0 {
		t.Fatal("background send", c.sent)
	}
	st.activeTabID.Set(tab.id)
	settleFrames(tt)
	if tab.conversation != a || shell.draft.Peek() != "独立的主窗口草稿" {
		t.Fatal("lost conversation state")
	}
	if !a.openChildInPanel(client.SessionKey{HostID: key.HostID, SessionID: "nested"}) || st.activeTabID.Peek() != "side-nested" {
		t.Fatal("nested child did not open in the visible panel")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestPanelTabOverflow(t *testing.T) {
	st := newPanelSessionState(false)
	p := &workspacePanel{state: st, panelTarget: panelTarget{lang: LangZH}}
	tt := newUITester(t, p.tabStrip, 320, 50)
	defer tt.Close()
	for i := range 6 {
		name := fmt.Sprintf("终端测试窗口%d", i)
		st.addOrFocus(&panelTab{id: name, kind: tabTerminal, title: myui.NewSignal(name)})
		settlePanelAnim(tt)
	}
	check := func(name string) {
		t.Helper()
		r, ok := tt.Find(name)
		plus, found := tt.Find("新建标签页")
		if !ok || !found || r.X < 5 || r.X+r.W > plus.X {
			t.Fatalf("%s at %v, plus %v", name, r, plus)
		}
	}
	check("终端测试窗口5")
	// Scroll with the pointer on a tab that is visible, wherever the strip was laid out.
	scrollTabs := func(on string, dx, dy float32) {
		t.Helper()
		r, ok := tt.Find(on)
		if !ok {
			t.Fatalf("tab %q not visible before scrolling", on)
		}
		tt.Scroll(r.Center(), dx, dy)
		settlePanelAnim(tt)
	}
	scrollTabs("终端测试窗口5", 0, -900)
	check("终端测试窗口0")
	if err := tt.Click("终端测试窗口0"); err != nil {
		t.Fatal(err)
	}
	st.activeTabID.Set("终端测试窗口5")
	settlePanelAnim(tt)
	check("终端测试窗口5")

	scrollTabs("终端测试窗口5", -900, 0)
	check("终端测试窗口0")
	scrollTabs("终端测试窗口0", 0, 900)
	check("终端测试窗口5")
	tt.Resize(760, 50)
	settlePanelAnim(tt)
	tt.Resize(320, 50)
	settlePanelAnim(tt)
	check("终端测试窗口5")
	st.closeTab("终端测试窗口5")
	settlePanelAnim(tt)
	check("终端测试窗口4")
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
}

func TestReviewFixesPanelApprovalQueuePruningAndOfflineNarrow(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	pt := newPanelTester(mock)
	a := NewApp(pt, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	mainKey := a.activeKey.Peek()
	if mainKey.SessionID == "" || a.pendingApprovalPeek() == nil {
		t.Fatal("expected initial mock main session with pending approval")
	}

	// Create a side chat attached to main and open it in the right-hand panel.
	side, err := pt.CreateSessionAt(context.Background(), mainKey.HostID, a.activeSess.Peek().WorkspaceID, client.ProviderCodex, "gpt-5.3-codex", client.SessionLocation{SideParentSessionID: mainKey.SessionID})
	if err != nil {
		t.Fatalf("CreateSessionAt side: %v", err)
	}
	if !a.openChildInPanel(side.Key()) {
		t.Fatal("expected openChildInPanel to open side chat")
	}
	settlePanelAnim(tt)

	scope := "sess|" + mainKey.HostID + "|" + mainKey.SessionID
	st := a.panelSessionFor(scope)
	tab := st.findSideChat(side.ID)
	if tab == nil || tab.conversation == nil {
		t.Fatalf("expected mounted side chat tab, got %+v", tab)
	}
	lane := tab.conversation
	// Wait for lane ready.
	waitForUI(t, tt, 2*time.Second, "side chat lane", func() bool { return lane.lane.ready.Peek() })

	// 1. Shared queue between shell & panel lane: queuing on lane writes into shell's shared queue store.
	laneSess := lane.activeSess.Peek()
	laneSess.State = client.SessionRunning
	lane.setActiveSession(laneSess)
	lane.draft.Set("queued from panel")
	lane.sendMessage()
	if q := a.compose.queues[side.Key()]; len(q) != 1 || q[0].text != "queued from panel" {
		t.Fatalf("expected panel queued message in shared shell queue, got %+v", q)
	}
	laneSess.State = client.SessionIdle
	lane.setActiveSession(laneSess)

	// 2. Expanded panel approval shortcut approves ONLY the visible expanded lane, NEVER the hidden main pane!
	a.inspectorExpanded.Set(true)
	settlePanelAnim(tt)
	tt.Key(0, myui.Key1)
	tt.Key(myui.Cmd|myui.Shift, myui.Key1)
	settleFrames(tt)
	if a.pendingApprovalPeek() == nil {
		t.Fatal("approval shortcut while panel expanded must NOT approve the hidden main session's pending approval")
	}
	a.inspectorExpanded.Set(false)
	settlePanelAnim(tt)

	// Non-expanded panel: focus inside the lane pane routes global approval shortcut to the lane,
	// never approving the main session; moving focus back to main approves the main session.
	lane.composerEl.Focus()
	settleFrames(tt)
	tt.Key(myui.Cmd|myui.Shift, myui.Key1)
	settleFrames(tt)
	if a.pendingApprovalPeek() == nil {
		t.Fatal("approval shortcut while focus is in non-expanded panel lane must NOT approve main session")
	}
	a.composerEl.Focus()
	settleFrames(tt)
	tt.Key(myui.Cmd|myui.Shift, myui.Key1)
	waitForUI(t, tt, 2*time.Second, "main approval resolved when main pane focused", func() bool {
		return a.pendingApprovalPeek() == nil
	})

	// 3. Cross-scope deletion prunes side chat tab & list entry even after main switches away.
	a.selectSession(side.Key(), false)
	settleFrames(tt)
	a.deleteSession(side.Key())
	waitForUI(t, tt, time.Second, "side chat deletion cleanup", func() bool {
		if st.findSideChat(side.ID) != nil {
			return false
		}
		for _, s := range st.sideChats.Peek() {
			if s.ID == side.ID {
				return false
			}
		}
		return true
	})
	if st.findSideChat(side.ID) != nil {
		t.Fatal("expected deleting side chat from main scope to prune its tab from parent panelSessionState")
	}
	for _, s := range st.sideChats.Peek() {
		if s.ID == side.ID {
			t.Fatal("expected deleting side chat to remove it from parent panelSessionState.sideChats")
		}
	}

	// 4. Narrow 320px offline composer footer keeps Reconnect clickable and context meter inside bounds.
	narrowMock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	narrowApp := NewApp(narrowMock, Options{Lang: LangZH})
	ttN := newUITester(t, func() {
		narrowApp.ctx = myui.Current()
		narrowApp.transcriptPane(layoutDesktop)
	}, 320, 640)
	defer ttN.Close()
	settleFrames(ttN)
	h := narrowApp.chatTargetHostPeek()
	if err := narrowMock.SetHostConnState(h.ID, client.ConnOffline, "offline"); err != nil {
		t.Fatalf("SetHostConnState: %v", err)
	}
	narrowApp.refreshDirectory()
	settleFrames(ttN)
	recRect, ok := ttN.Find("重新连接")
	if model, found := ttN.Find("Model"); !found || recRect.X+recRect.W > model.X {
		t.Fatalf("offline controls overlap: reconnect=%v model=%v", recRect, model)
	}
	if !ok || recRect.W <= 0 || recRect.X+recRect.W > 320.5 {
		t.Fatalf("narrow offline reconnect button out of bounds: ok=%v rect=%+v texts=%v", ok, recRect, ttN.Texts())
	}
	if err := ttN.Click("重新连接"); err != nil {
		t.Fatalf("narrow offline reconnect click failed (rect=%+v): %v", recRect, err)
	}
	meterRect, mOK := ttN.Find("上下文窗口")
	if !mOK || meterRect.X+meterRect.W > 320.5 {
		t.Fatalf("narrow offline context meter overflowed 320px width: ok=%v rect=%+v", mOK, meterRect)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
	if u := ttN.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
}

func TestGitCommitButtonsDisabledWhenMessageEmpty(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	pt := newPanelTester(mock)
	a := NewApp(pt, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	a.inspectorOpen.Set(true)
	settlePanelAnim(tt)
	if err := tt.Click("更改"); err != nil {
		t.Fatalf("open Changes tab: %v", err)
	}
	settleFrames(tt)

	mainKey := a.activeKey.Peek()
	st := a.panelSessionFor("sess|" + mainKey.HostID + "|" + mainKey.SessionID)
	waitForUI(t, tt, 2*time.Second, "Git status before commit controls", func() bool { return st.git.status.Peek() != nil })
	st.git.commitMsg.Set("")
	settleFrames(tt)

	// With empty commit message, both primary Commit and Commit options buttons must be truly disabled.
	assertDisabled := func(label string, want bool) {
		t.Helper()
		info, ok := tt.AccessNamed(label)
		if !ok {
			t.Fatalf("button %q not found in accessibility tree", label)
		}
		if info.Disabled != want {
			t.Fatalf("button %q Disabled=%v, want %v", label, info.Disabled, want)
		}
	}
	assertDisabled("提交", true)
	assertDisabled("提交选项", true)
	st.git.status.Set(&protocol.RepositoryResult{Branch: "main", Upstream: "origin/main", Behind: 38})
	settleFrames(tt)
	if tt.HasExactText("拉取 38") {
		t.Fatal("unexpected second pull control in commit dock")
	}
	if _, found := tt.AccessNamed("拉取"); !found {
		t.Fatal("expected context strip pull action when behind upstream")
	}
	// Clean working tree collapses the commit form and shows the quiet empty state + 36 DIP sync bar.
	if _, hasInput := tt.AccessNamed("提交信息"); hasInput {
		t.Fatal("commit input should be collapsed when working tree has no changes")
	}
	if !tt.HasText("没有未提交的更改") {
		t.Fatalf("expected clean empty state title, texts=%v", tt.Texts())
	}
	if err := tt.Click("更多操作"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	assertDisabled("拉取", false)
	assertDisabled("放弃所有更改", true)
	st.git.status.Set(&protocol.RepositoryResult{Detached: true})
	settleFrames(tt)
	assertDisabled("拉取", true)
	st.git.moreMenuOpen.Set(false)
	settleFrames(tt)

	// Restore an uncommitted file so the commit dock is expanded, then verify typing
	// expands the commit viewport smoothly from 1 line to a fixed 3-line scrollable box
	// upward without shifting the file list above.
	st.git.status.Set(&protocol.RepositoryResult{Branch: "main", Author: "xgrin", Changes: []protocol.Change{{Path: "demo.go", Status: "M"}}})
	settleFrames(tt)
	fileBeforeType, ok := tt.Find("demo.go")
	if !ok {
		t.Fatal("demo.go row not found")
	}
	emptyInputRect, ok := tt.Find("提交信息")
	if !ok {
		t.Fatal("commit message input not found")
	}
	if math.Abs(float64(emptyInputRect.H-18)) > 1 {
		t.Fatalf("expected 1-line empty commit input height ~18, got %+v", emptyInputRect)
	}
	start := emptyInputRect.H
	st.git.commitMsg.Set("feat: add test")
	tt.Advance(60 * time.Millisecond)
	tt.Frame()
	midRect, ok := tt.Find("提交信息")
	settlePanelAnim(tt)
	oneLineTypedRect, settled := tt.Find("提交信息")
	if !ok || !settled {
		t.Fatal("commit message input missing while typing")
	}
	// Mid-animation the box is strictly between its one-line and three-line heights.
	if midRect.H <= start+0.5 || midRect.H >= oneLineTypedRect.H-0.5 {
		t.Fatalf("expected commit input to animate smoothly between %v and %v, got %+v", start, oneLineTypedRect.H, midRect)
	}
	if math.Abs(float64(oneLineTypedRect.H-54)) > 1 {
		t.Fatalf("expected 3-line expanded commit input height ~54, got %+v", oneLineTypedRect)
	}
	st.git.commitMsg.Set("feat: add test\n\nline 2\nline 3\nline 4\nline 5\nline 6")
	settleFrames(tt)
	fileAfterType, ok := tt.Find("demo.go")
	if !ok {
		t.Fatal("demo.go row missing after multi-line typing")
	}
	if math.Abs(float64(fileAfterType.Y-fileBeforeType.Y)) > 0.5 {
		t.Fatalf("expanded commit input moved file list above: before=%+v after=%+v", fileBeforeType, fileAfterType)
	}
	// Verify the commit box viewport stays fixed at 3 lines while scrolling content cleanly.
	if multiInputRect, ok := tt.Find("提交信息"); !ok || multiInputRect.H <= 54 {
		t.Fatalf("expected inner multi-line commit content taller than 3-line viewport for scrolling, got %+v", multiInputRect)
	}
	// A message alone must never implicitly stage files.
	st.git.commitMsg.Set("feat: add test")
	settleFrames(tt)
	assertDisabled("提交", true)
	assertDisabled("提交选项", true)
	staged := protocol.RepositoryResult{Branch: "main", Author: "xgrin", Changes: []protocol.Change{{Path: "a", Staged: true}}}
	st.git.status.Set(&staged)
	settleFrames(tt)
	if !tt.HasExactText("X") {
		t.Fatalf("expected author monogram initial X, texts=%v", tt.Texts())
	}
	// Conflicts hide the commit form and show the conflict sync footer notice.
	conflicted := staged
	conflicted.Conflicts = 1
	st.git.status.Set(&conflicted)
	settleFrames(tt)
	if _, hasInput := tt.AccessNamed("提交信息"); hasInput {
		t.Fatal("commit input should be hidden while conflicts exist")
	}
	if !tt.HasText("需要处理冲突后方可提交") {
		t.Fatalf("expected conflict footer notice, texts=%v", tt.Texts())
	}
	// Branch and turn scopes must omit author info from the bottom dock.
	st.git.scope.Set("branch")
	settleFrames(tt)
	if tt.HasText("xgrin") || tt.HasExactText("X") {
		t.Fatalf("branch scope should not display author info, texts=%v", tt.Texts())
	}
	st.git.scope.Set("turn")
	settleFrames(tt)
	if tt.HasText("xgrin") || tt.HasExactText("X") {
		t.Fatalf("turn scope should not display author info, texts=%v", tt.Texts())
	}
	st.git.scope.Set("working")
	settleFrames(tt)
	// Empty newly added file hides +0/-0 stats and shows compact "空文件" notice when expanded.
	st.git.status.Set(&protocol.RepositoryResult{Branch: "main", Author: "xgrin", Changes: []protocol.Change{{Path: "Test.txt", Status: "?"}}})
	settleFrames(tt)
	if tt.HasText("+0") || tt.HasText("−0") {
		t.Fatalf("empty file should not render +0/-0 stats, texts=%v", tt.Texts())
	}
	fileBefore, ok := tt.Find("Test.txt")
	if !ok {
		t.Fatal("Test.txt row not found before expand")
	}
	if err := tt.Click("Test.txt"); err != nil {
		t.Fatalf("expand empty file: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "空文件", func() bool { return tt.HasText("空文件") })
	settlePanelAnim(tt)
	if !tt.HasText("空文件") {
		t.Fatalf("expected compact 空文件 notice for empty added file, texts=%v", tt.Texts())
	}
	fileAfter, ok := tt.Find("Test.txt")
	if !ok {
		t.Fatal("Test.txt row not found after expand")
	}
	if math.Abs(float64(fileAfter.X-fileBefore.X)) > 0.1 || math.Abs(float64(fileAfter.Y-fileBefore.Y)) > 0.1 {
		t.Fatalf("expanding file row shifted filename position: before=%+v after=%+v", fileBefore, fileAfter)
	}
	// H2: Status refresh (e.g. toggling stage or 60s poll changing Tree) must keep the expanded
	// inline diff mounted without flashing "正在加载差异…".
	st.git.status.Set(&protocol.RepositoryResult{Branch: "main", Author: "xgrin", Tree: "new-tree-hash", Changes: []protocol.Change{{Path: "Test.txt", Status: "A", Staged: true}}})
	settleFrames(tt)
	if !tt.HasText("空文件") || tt.HasText("正在加载差异…") {
		t.Fatalf("status refresh tore down expanded inline diff, texts=%v", tt.Texts())
	}
	st.git.status.Set(&staged)
	settleFrames(tt)
	assertDisabled("提交 1 个文件", false)
	assertDisabled("提交选项", false)
	if err := tt.Click("提交选项"); err != nil {
		t.Fatalf("click enabled commit options: %v", err)
	}
	settleFrames(tt)
	if !st.git.commitMenuOpen.Peek() {
		t.Fatal("expected Commit options popover to open when commit message is non-empty")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestClosingLastPanelTabCollapsesInspector(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	pt := newPanelTester(mock)
	a := NewApp(pt, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	// 1. Open right panel and launch two tabs: Changes and History (History active).
	a.inspectorOpen.Set(true)
	settlePanelAnim(tt)
	if err := tt.Click("更改"); err != nil {
		t.Fatalf("open Changes tab: %v", err)
	}
	settleFrames(tt)
	if err := tt.Click("新建标签页"); err != nil {
		t.Fatalf("open Panel Home: %v", err)
	}
	settleFrames(tt)
	if err := tt.Click("历史"); err != nil {
		t.Fatalf("open History tab: %v", err)
	}
	settleFrames(tt)

	mainKey := a.activeKey.Peek()
	st := a.panelSessionFor("sess|" + mainKey.HostID + "|" + mainKey.SessionID)
	if got := len(st.tabs.Peek()); got != 2 {
		t.Fatalf("expected 2 open panel tabs, got %d", got)
	}

	// Closing one of two tabs keeps the panel open.
	if err := tt.Click("关闭标签页"); err != nil {
		t.Fatalf("close first tab: %v", err)
	}
	settlePanelAnim(tt)
	if !a.inspectorOpen.Peek() {
		t.Fatal("expected panel to stay open while another tab remains")
	}
	if got := len(st.tabs.Peek()); got != 1 {
		t.Fatalf("expected 1 open panel tab remaining, got %d", got)
	}

	// Expanding the panel and closing the last active tab collapses both inspectorOpen and inspectorExpanded.
	a.inspectorExpanded.Set(true)
	settlePanelAnim(tt)
	if err := tt.Click("关闭标签页"); err != nil {
		t.Fatalf("close last active tab: %v", err)
	}
	settlePanelAnim(tt)
	if a.inspectorOpen.Peek() || a.inspectorExpanded.Peek() {
		t.Fatalf("closing last active tab should collapse panel: open=%v expanded=%v", a.inspectorOpen.Peek(), a.inspectorExpanded.Peek())
	}
	if got := len(st.tabs.Peek()); got != 0 {
		t.Fatalf("expected 0 panel tabs after closing last tab, got %d", got)
	}

	// Reopening the panel starts cleanly on Panel Home.
	a.inspectorOpen.Set(true)
	settlePanelAnim(tt)
	if !tt.HasText("文件") || !tt.HasText("侧边对话") {
		t.Fatalf("expected reopened panel to show Panel Home, texts=%v", tt.Texts())
	}

	// 2. Deleting a side chat while on Panel Home (with 0 tabs or 1 background tab) must NOT collapse Panel Home.
	wsID := a.activeSess.Peek().WorkspaceID
	sideHome, err := pt.CreateSessionAt(context.Background(), mainKey.HostID, wsID, client.ProviderCodex, "gpt-5.3-codex", client.SessionLocation{SideParentSessionID: mainKey.SessionID})
	if err != nil {
		t.Fatalf("CreateSessionAt sideHome: %v", err)
	}
	if !a.openChildInPanel(sideHome.Key()) {
		t.Fatal("expected openChildInPanel sideHome")
	}
	settlePanelAnim(tt)
	// Switch to Panel Home ("+") while sideHome stays open in the tab strip.
	st.activeTabID.Set("")
	settleFrames(tt)
	a.pruneSessionFromPanels(sideHome.Key())
	settlePanelAnim(tt)
	if !a.inspectorOpen.Peek() {
		t.Fatal("deleting a background tab while on Panel Home must not collapse Panel Home")
	}
	if got := len(st.tabs.Peek()); got != 0 {
		t.Fatalf("expected 0 tabs after pruning sideHome, got %d", got)
	}
	// Deleting a side chat when Panel Home already has 0 tabs also keeps Panel Home open.
	sideZero, err := pt.CreateSessionAt(context.Background(), mainKey.HostID, wsID, client.ProviderCodex, "gpt-5.3-codex", client.SessionLocation{SideParentSessionID: mainKey.SessionID})
	if err != nil {
		t.Fatalf("CreateSessionAt sideZero: %v", err)
	}
	a.pruneSessionFromPanels(sideZero.Key())
	settlePanelAnim(tt)
	if !a.inspectorOpen.Peek() {
		t.Fatal("deleting an unopened side chat from Panel Home must not collapse Panel Home")
	}

	// 3. Deleting the sole active side-chat tab collapses the panel.
	sideActive, err := pt.CreateSessionAt(context.Background(), mainKey.HostID, wsID, client.ProviderCodex, "gpt-5.3-codex", client.SessionLocation{SideParentSessionID: mainKey.SessionID})
	if err != nil {
		t.Fatalf("CreateSessionAt sideActive: %v", err)
	}
	if !a.openChildInPanel(sideActive.Key()) {
		t.Fatal("expected openChildInPanel sideActive")
	}
	settlePanelAnim(tt)
	a.pruneSessionFromPanels(sideActive.Key())
	settlePanelAnim(tt)
	if a.inspectorOpen.Peek() || a.inspectorExpanded.Peek() {
		t.Fatalf("deleting sole active side-chat tab should collapse panel: open=%v expanded=%v", a.inspectorOpen.Peek(), a.inspectorExpanded.Peek())
	}

	// 4. Pruning the sole active side-chat tab in a non-active (background) session scope must NOT collapse the active session's panel.
	otherMain, err := mock.CreateSession(context.Background(), mainKey.HostID, wsID, client.ProviderPi, "")
	if err != nil {
		t.Fatalf("CreateSession otherMain: %v", err)
	}
	sideOther, err := pt.CreateSessionAt(context.Background(), mainKey.HostID, wsID, client.ProviderCodex, "gpt-5.3-codex", client.SessionLocation{SideParentSessionID: mainKey.SessionID})
	if err != nil {
		t.Fatalf("CreateSessionAt sideOther: %v", err)
	}
	if !a.openChildInPanel(sideOther.Key()) {
		t.Fatal("expected openChildInPanel sideOther")
	}
	settlePanelAnim(tt)
	// Switch main session to otherMain and keep panel open on otherMain.
	selectSessionAndWait(t, tt, a, otherMain.Key(), false)
	a.inspectorOpen.Set(true)
	settlePanelAnim(tt)
	a.pruneSessionFromPanels(sideOther.Key())
	settlePanelAnim(tt)
	if !a.inspectorOpen.Peek() {
		t.Fatal("pruning a tab from an inactive session scope must not collapse the active session's panel")
	}

	// 5. Async loadSideChats() cleanup after same-scope panelTarget rebuild (p.mounted == false) still collapses the active panel.
	selectSessionAndWait(t, tt, a, mainKey, false)
	sideAsync, err := pt.CreateSessionAt(context.Background(), mainKey.HostID, wsID, client.ProviderCodex, "gpt-5.3-codex", client.SessionLocation{SideParentSessionID: mainKey.SessionID})
	if err != nil {
		t.Fatalf("CreateSessionAt sideAsync: %v", err)
	}
	if !a.openChildInPanel(sideAsync.Key()) {
		t.Fatal("expected openChildInPanel sideAsync")
	}
	settlePanelAnim(tt)
	asyncTab := st.findSideChat(sideAsync.ID)
	if asyncTab == nil {
		t.Fatalf("expected sideAsync tab %q in panel (active=%+v sameSt=%v tabs=%d)", sideAsync.ID, a.activeKey.Peek(), a.panelSessionFor("sess|"+mainKey.HostID+"|"+mainKey.SessionID) == st, len(st.tabs.Peek()))
	}
	stalePanel := &workspacePanel{
		App:         a,
		panelTarget: myui.Untrack(a.currentPanelTarget),
		state:       st,
		mounted:     false, // simulates DynamicOn rebuild while ListSideChats was in flight
	}
	stalePanel.closeTab(asyncTab.id)
	settlePanelAnim(tt)
	if a.inspectorOpen.Peek() {
		t.Fatal("closing sole active tab from rebuilt same-scope workspacePanel should collapse panel")
	}

	// 6. Tablet/mobile sheet (mobileInspector) collapses when closing the last active tab.
	tabletMock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	tabletApp := NewApp(newPanelTester(tabletMock), Options{Lang: LangZH})
	ttTablet := newUITester(t, tabletApp.View, 800, 720)
	defer ttTablet.Close()
	settleFrames(ttTablet)
	tabletApp.mobileInspector.Set(true)
	settleFrames(ttTablet)
	if err := ttTablet.Click("更改"); err != nil {
		t.Fatalf("tablet open Changes tab: %v", err)
	}
	settleFrames(ttTablet)
	if err := ttTablet.Click("关闭标签页"); err != nil {
		t.Fatalf("tablet close last active tab: %v", err)
	}
	settleFrames(ttTablet)
	if tabletApp.mobileInspector.Peek() {
		t.Fatal("closing last active tab in tablet/mobile sheet should set mobileInspector false")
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

func TestSideChatTitleSyncsWhilePanelCollapsed(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	pt := newPanelTester(mock)
	a := NewApp(pt, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	mainKey := a.activeKey.Peek()
	wsID := a.activeSess.Peek().WorkspaceID
	side, err := pt.CreateSessionAt(context.Background(), mainKey.HostID, wsID, client.ProviderCodex, "gpt-5.3-codex", client.SessionLocation{SideParentSessionID: mainKey.SessionID})
	if err != nil {
		t.Fatalf("CreateSessionAt side: %v", err)
	}
	if !a.openChildInPanel(side.Key()) {
		t.Fatal("expected openChildInPanel side")
	}
	settlePanelAnim(tt)

	st := a.panelSessionFor("sess|" + mainKey.HostID + "|" + mainKey.SessionID)
	tab := st.findSideChat(side.ID)
	if tab == nil || tab.conversation == nil || tab.conversation.lane == nil {
		t.Fatal("expected mounted side chat tab with conversationLane")
	}
	waitForUI(t, tt, 2*time.Second, "side chat lane", func() bool { return tab.conversation.lane.ready.Peek() })

	// Collapse right panel so inspectorView's unsubSide is unmounted; conversationLane stays subscribed.
	a.inspectorOpen.Set(false)
	settlePanelAnim(tt)

	updated := side
	updated.Title = "架构报错分析"
	pt.mu.Lock()
	for i := range pt.sideByParent[mainKey] {
		if pt.sideByParent[mainKey][i].ID == side.ID {
			pt.sideByParent[mainKey][i].Title = updated.Title
		}
	}
	pt.mu.Unlock()
	a.applyEvent(client.Event{
		Kind:      client.EventSessionUpdated,
		HostID:    side.HostID,
		SessionID: side.ID,
		Session:   &updated,
	})
	settleFrames(tt)

	if got := tab.title.Peek(); got != "架构报错分析" {
		t.Fatalf("tab title while panel collapsed = %q, want %q", got, "架构报错分析")
	}
	foundInList := false
	for _, s := range st.sideChats.Peek() {
		if s.ID == side.ID && s.Title == "架构报错分析" {
			foundInList = true
			break
		}
	}
	if !foundInList {
		t.Fatalf("expected st.sideChats to reflect updated title while collapsed, got %+v", st.sideChats.Peek())
	}

	// Reopening panel displays the synced title on the tab strip immediately.
	a.inspectorOpen.Set(true)
	settlePanelAnim(tt)
	if !tt.HasText("架构报错分析") {
		t.Fatalf("expected reopened panel tab to display updated title, texts=%v", tt.Texts())
	}
	st.activeTabID.Set("")
	settlePanelAnim(tt)
	if err := tt.Click("侧边对话分组"); err != nil {
		t.Fatal(err)
	}
	settlePanelAnim(tt)
	st.activeTabID.Set(tab.id)
	settlePanelAnim(tt)
	st.activeTabID.Set("")
	settlePanelAnim(tt)
	a.inspectorOpen.Set(false)
	settlePanelAnim(tt)
	a.inspectorOpen.Set(true)
	settlePanelAnim(tt)
	if st.sideExpanded.Peek() || !tt.HasExactText("1") {
		t.Fatal("side section reopened after remount", tt.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestPanelSideListFold(t *testing.T) {
	const width = 320
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	st := newPanelSessionState(false)
	p := &workspacePanel{App: a, state: st, panelTarget: panelTarget{host: "test", name: "mac", lang: LangZH}}
	a.workspacesByH.Set(map[string][]client.Workspace{"test": {{ID: "ws", Name: "Shoal"}}})
	st.sideChats.Set([]client.Session{{ID: "one", Title: "测试任务"}, {ID: "two", WorkspaceID: "ws", Title: "独立任务"}})
	tt := newUITester(t, func() { myui.Column().Children(func() { p.sideList(); myui.Text("列表下沿") }) }, width, 600)
	defer tt.Close()
	settleFrames(tt)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		settleFrames(tt)
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)
	}
	click("Shoal")
	if tt.HasText("独立任务") || !tt.HasText("测试任务") {
		t.Fatal("project fold affected wrong sessions")
	}
	click("mac")
	if tt.HasText("测试任务") {
		t.Fatal("device fold left session visible")
	}
	click("无项目")
	if tt.HasText("mac") {
		t.Fatal("device visible under folded project")
	}
	click("无项目")
	if !tt.HasText("mac") || tt.HasText("测试任务") {
		t.Fatal("lost device fold")
	}
	click("mac")
	if !tt.HasText("测试任务") || tt.HasText("独立任务") {
		t.Fatal("device fold affected another project")
	}

	click("mac")
	click("Shoal")
	if !tt.HasText("独立任务") || tt.HasText("测试任务") {
		t.Fatal("same device shared fold across projects")
	}
	h, ok := tt.Find("侧边对话分组")
	if !ok || h.H < 22 {
		t.Fatal("heading hit area", h)
	}
	full, _ := tt.Find("列表下沿")
	tt.ClickAt(myui.Point{X: h.X + h.W - 5, Y: h.Y + 2})
	tt.Advance(120 * time.Millisecond)
	a.sessionsByH.Set(map[string][]client.Session{"other": {{ID: "unrelated"}}})
	a.sidebarPrefs.Set(a.sidebarPrefs.Peek())
	st.sideChats.Set(st.sideChats.Peek())
	tt.Frame()
	if mid, ok := tt.Find("列表下沿"); !ok || mid.Y >= full.Y || mid.Y <= h.Y+h.H+6 {
		t.Fatal("refresh interrupted collapse", mid, full, h)
	}
	click("侧边对话分组")
	if !tt.HasText("独立任务") {
		t.Fatal("failed to reverse collapse")
	}
	click("侧边对话分组")
	if !tt.HasText("2") || tt.HasText("Shoal") {
		t.Fatal("folded count missing")
	}
	if err := tt.Focus("侧边对话分组"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, myui.KeyEnter)
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	if !tt.HasText("独立任务") {
		t.Fatal("keyboard did not expand section")
	}
	short, ok := tt.Find("Shoal")
	if !ok {
		t.Fatal("missing project label before the rename")
	}
	longName := "VeryLongProjectNameWithoutSpacesVeryLongProjectNameWithoutSpaces"
	a.workspacesByH.Set(map[string][]client.Workspace{"test": {{ID: "ws", Name: longName}}})
	settleFrames(tt)
	// A long name truncates to the panel width and keeps the single-line label height.
	if r, ok := tt.Find(longName); !ok || r.X+r.W > width || r.H > short.H+0.5 {
		t.Fatal("project label overflow", r)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestPanelGitBranchSwitcher(t *testing.T) {
	pt := newPanelTester(client.NewMockClient(client.MockOptions{}))
	a := NewApp(pt, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	waitCond := func(desc string, fn func() bool) {
		t.Helper()
		waitForUI(t, tt, 3*time.Second, desc, fn)
		settlePanelAnim(tt)
	}

	if err := tt.Click("右侧边栏"); err != nil {
		t.Fatal(err)
	}
	settlePanelAnim(tt)
	if err := tt.Click("更改"); err != nil {
		t.Fatal(err)
	}
	waitCond("demo.go", func() bool { return tt.HasText("demo.go") })

	// Open branch switcher dropdown and verify local tags, full remote names (including same-name origin/main), and pinned footer.
	if err := tt.Click("切换分支"); err != nil {
		t.Fatal(err)
	}
	waitCond("branch list", func() bool {
		return tt.HasText("feat/ui") && tt.HasText("origin/main") && tt.HasText("origin/release") && tt.HasText("新建分支")
	})
	if !tt.HasText("当前") || !tt.HasText("↑2") {
		t.Fatalf("expected current/ahead tags in branch switcher, texts=%v", tt.Texts())
	}

	// Filter branches via full remote/branch search input.
	if err := tt.Focus("搜索分支"); err != nil {
		t.Fatal(err)
	}
	tt.Type("origin/release")
	settleFrames(tt)
	if !tt.HasText("origin/release") || tt.HasText("feat/ui") || tt.HasText("origin/main") {
		t.Fatalf("expected filter to keep only origin/release, texts=%v", tt.Texts())
	}

	// Clicking a remote branch issues a tracking switch request with short local name and TrackRef.
	if err := tt.Click("origin/release"); err != nil {
		t.Fatal(err)
	}
	waitCond("remote track switch", func() bool {
		if a.panelSessionFor(a.activePanelScopePeek()).git.busy.Peek() {
			return false
		}
		pt.mu.Lock()
		defer pt.mu.Unlock()
		for _, req := range pt.repoReqs {
			if req.Action == "switch" && req.Branch == "release" && req.TrackRef == "refs/remotes/origin/release" {
				return true
			}
		}
		return false
	})

	// Reopen branch switcher, verify empty search state, then open "新建分支" dialog.
	if err := tt.Click("切换分支"); err != nil {
		t.Fatal(err)
	}
	waitCond("new branch footer", func() bool { return tt.HasText("新建分支") })
	if err := tt.Focus("搜索分支"); err != nil {
		t.Fatal(err)
	}
	tt.Type("no-such-branch")
	settleFrames(tt)
	if !tt.HasText("没有匹配的分支") {
		t.Fatalf("expected empty branch filter message, texts=%v", tt.Texts())
	}

	if err := tt.Click("新建分支"); err != nil {
		t.Fatal(err)
	}
	waitCond("new branch dialog", func() bool { return tt.HasText("创建并切换") })
	if err := tt.Focus("分支名称"); err != nil {
		t.Fatal(err)
	}
	tt.Type("feat/new-branch")
	settleFrames(tt)
	if err := tt.Click("创建并切换"); err != nil {
		t.Fatal(err)
	}
	waitCond("create branch switch", func() bool {
		pt.mu.Lock()
		defer pt.mu.Unlock()
		for _, req := range pt.repoReqs {
			if req.Action == "switch" && req.Branch == "feat/new-branch" && req.CreateBranch {
				return true
			}
		}
		return false
	})

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

type multiRemoteBranchTester struct {
	*panelTester
	fetched bool
}

func (c *multiRemoteBranchTester) Repository(ctx context.Context, host string, p protocol.RepositoryRequest) (protocol.RepositoryResult, error) {
	c.mu.Lock()
	c.repoReqs = append(c.repoReqs, p)
	switch p.Action {
	case "branches":
		remotes := []string{"origin/main", "upstream/main", "origin/remote-only", "origin/feature/HEAD"}
		if c.fetched {
			remotes = append(remotes, "upstream/feat/fetched-now")
		}
		c.mu.Unlock()
		return protocol.RepositoryResult{
			Branch:         "main",
			Branches:       []string{"main", "feat/ui"},
			RemoteBranches: remotes,
		}, nil
	case "fetch":
		c.fetched = true
		c.mu.Unlock()
		return protocol.RepositoryResult{LastFetchedAt: time.Now().Unix()}, nil
	case "switch":
		c.mu.Unlock()
		if p.TrackRef == "refs/remotes/upstream/main" {
			return protocol.RepositoryResult{}, errors.New(`invalid conversation location: branch "main" already tracks "origin/main" (conflicts with "upstream/main")`)
		}
		return protocol.RepositoryResult{Branch: p.Branch}, nil
	}
	c.mu.Unlock()
	return c.panelTester.Repository(ctx, host, p)
}

func TestPanelGitMultiRemoteBranchSearchConflictAndFetch(t *testing.T) {
	mt := &multiRemoteBranchTester{
		panelTester: newPanelTester(client.NewMockClient(client.MockOptions{})),
	}
	a := NewApp(mt, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	if err := tt.Click("右侧边栏"); err != nil {
		t.Fatal(err)
	}
	settlePanelAnim(tt)
	if err := tt.Click("更改"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 3*time.Second, "demo.go", func() bool { return tt.HasText("demo.go") })

	// 1. Open switcher and verify main, origin/main, upstream/main, origin/remote-only, and origin/feature/HEAD all appear.
	if err := tt.Click("切换分支"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 3*time.Second, "multi-remote branches", func() bool {
		return tt.HasText("origin/main") && tt.HasText("upstream/main") && tt.HasText("origin/remote-only") && tt.HasText("origin/feature/HEAD")
	})

	// 2. Search "origin/feature/HEAD" and "origin/main" isolate each target; search "upstream/main" isolates upstream/main.
	if err := tt.Focus("搜索分支"); err != nil {
		t.Fatal(err)
	}
	tt.Type("origin/feature/HEAD")
	settleFrames(tt)
	if !tt.HasText("origin/feature/HEAD") || tt.HasText("origin/main") || tt.HasText("upstream/main") {
		t.Fatalf("search origin/feature/HEAD unexpected texts=%v", tt.Texts())
	}
	tt.Key(myui.Cmd, myui.KeyA)
	tt.Type("origin/main")
	settleFrames(tt)
	if !tt.HasText("origin/main") || tt.HasText("upstream/main") || tt.HasText("feat/ui") {
		t.Fatalf("search origin/main unexpected texts=%v", tt.Texts())
	}
	tt.Key(myui.Cmd, myui.KeyA)
	tt.Type("upstream/main")
	settleFrames(tt)
	if !tt.HasText("upstream/main") || tt.HasText("origin/main") {
		t.Fatalf("search upstream/main unexpected texts=%v", tt.Texts())
	}

	// 3. Selecting upstream/main while local main tracks origin/main sends TrackRef and displays conflict card.
	if err := tt.Click("upstream/main"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 3*time.Second, "branch tracking conflict card", func() bool {
		return !a.panelSessionFor(a.activePanelScopePeek()).git.busy.Peek() && tt.HasText("分支跟踪目标冲突")
	})
	if !tt.HasText("同名本地分支已存在且未跟踪所选远程分支，已保留现有分支和 upstream。") {
		t.Fatalf("missing conflict detail text, texts=%v", tt.Texts())
	}

	// 4. Trigger Fetch, then reopen branch switcher and search for newly fetched remote branch.
	if err := tt.Click("更多操作"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 2*time.Second, "fetch menu item", func() bool { return tt.HasText("获取") })
	if err := tt.Click("获取"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 3*time.Second, "fetch idle", func() bool {
		return !a.panelSessionFor(a.activePanelScopePeek()).git.busy.Peek() &&
			slices.Contains(a.panelSessionFor(a.activePanelScopePeek()).git.remoteBranches.Peek(), "upstream/feat/fetched-now")
	})
	if err := tt.Click("切换分支"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 2*time.Second, "fetched remote branch in switcher", func() bool {
		return tt.HasText("upstream/feat/fetched-now")
	})
	if err := tt.Focus("搜索分支"); err != nil {
		t.Fatal(err)
	}
	tt.Type("upstream/feat/fetched-now")
	settleFrames(tt)
	if !tt.HasText("upstream/feat/fetched-now") || tt.HasText("origin/main") {
		t.Fatalf("expected newly fetched remote branch matched, texts=%v", tt.Texts())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

type blockingSecondStatusTester struct {
	*panelTester
	statusCount int
	secondStart chan struct{}
	release     chan struct{}
}

func (c *blockingSecondStatusTester) Repository(ctx context.Context, host string, p protocol.RepositoryRequest) (protocol.RepositoryResult, error) {
	if p.Action == "status" && p.SessionID != "" {
		c.mu.Lock()
		c.statusCount++
		n := c.statusCount
		c.mu.Unlock()
		if n == 2 {
			select {
			case c.secondStart <- struct{}{}:
			default:
			}
			select {
			case <-c.release:
			case <-ctx.Done():
				return protocol.RepositoryResult{}, ctx.Err()
			}
		}
	}
	return c.panelTester.Repository(ctx, host, p)
}

func TestPanelGitChangesLoadsStatusOnceOnMountAndRefreshesOnFocus(t *testing.T) {
	pt := &blockingSecondStatusTester{
		panelTester: newPanelTester(client.NewMockClient(client.MockOptions{})),
		secondStart: make(chan struct{}, 1),
		release:     make(chan struct{}),
	}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(pt.release) }) }
	defer release()
	a := NewApp(pt, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	if err := tt.Click("右侧边栏"); err != nil {
		t.Fatal(err)
	}
	settlePanelAnim(tt)
	if err := tt.Click("更改"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 3*time.Second, "demo.go", func() bool { return tt.HasText("demo.go") })
	settlePanelAnim(tt)

	pt.mu.Lock()
	gotMount := pt.statusCount
	pt.mu.Unlock()
	if gotMount != 1 {
		t.Fatalf("expected 1 initial git status load on mount, got %d (busy=%v)", gotMount, a.panelSessionFor(a.activePanelScopePeek()).git.busy.Peek())
	}

	if err := tt.Click("切换分支"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 3*time.Second, "branch list", func() bool { return tt.HasText("feat/ui") && tt.HasText("新建分支") })

	// Regaining window focus refreshes git status.
	tt.SetWindowActive(false)
	tt.Frame()
	tt.SetWindowActive(true)
	tt.Frame()
	select {
	case <-pt.secondStart:
	case <-time.After(2 * time.Second):
		t.Fatal("expected git status refresh when window becomes active again")
	}
	release()
	waitForUI(t, tt, 2*time.Second, "focus refresh idle", func() bool {
		return !a.panelSessionFor(a.activePanelScopePeek()).git.busy.Peek()
	})

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

type gitFolderTester struct {
	*panelTester
	state protocol.GitState
}

func (c *gitFolderTester) Repository(ctx context.Context, host string, p protocol.RepositoryRequest) (protocol.RepositoryResult, error) {
	if p.Action != "probe" && p.Action != "init" {
		return c.panelTester.Repository(ctx, host, p)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if p.Action == "init" {
		c.state = protocol.GitReady
	}
	return protocol.RepositoryResult{GitState: c.state, GitRoot: "/repo"}, nil
}

func TestPanelGitEmpty(t *testing.T) {
	for _, tc := range []struct {
		tab    string
		state  protocol.GitState
		button string
	}{
		{"历史", protocol.GitUninitialized, "初始化 Git 仓库"},
		{"更改", protocol.GitUninitialized, "初始化 Git 仓库"},
		{"历史", protocol.GitUnavailable, "重新检测"},
		{"更改", protocol.GitSubdirectory, "打开仓库根目录"},
	} {
		t.Run(tc.tab+tc.button, func(t *testing.T) {
			pt := &gitFolderTester{newPanelTester(client.NewMockClient(client.MockOptions{})), tc.state}
			a := NewApp(pt, Options{Lang: LangZH})
			tt := newUITester(t, a.View, 1400, 840)
			defer tt.Close()
			settleFrames(tt)
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatal(err)
				}
				settlePanelAnim(tt)
			}
			wait := func(label string) {
				t.Helper()
				waitForUI(t, tt, 2*time.Second, label, func() bool { _, found := tt.Find(label); return found })
			}
			click("右侧边栏")
			click(tc.tab)
			wait(tc.button)
			if tt.HasText("暂无提交记录") || tt.HasText("搜索提交") {
				t.Fatal(tt.Texts())
			}
			if _, found := tt.Find("切换分支"); found {
				t.Fatal("branch toolbar visible")
			}
			switch tc.state {
			case protocol.GitUnavailable:
				pt.mu.Lock()
				pt.state = protocol.GitReady
				pt.mu.Unlock()
			case protocol.GitUninitialized:
				if !tt.HasText("当前项目未使用 Git") {
					t.Fatal(tt.Texts())
				}
			}
			click(tc.button)
			if tc.state == protocol.GitSubdirectory {
				if got := a.currentWorkspace().RootPath; got != filepath.FromSlash("/repo") {
					t.Fatalf("opened %q", got)
				}
			} else {
				wait("切换分支")
			}
			assertNoFloatingOwnedWrites(t, tt)
		})
	}
}

type delayedSummaryTester struct {
	*panelTester
	release chan struct{}
}

func (c *delayedSummaryTester) Repository(ctx context.Context, host string, p protocol.RepositoryRequest) (protocol.RepositoryResult, error) {
	if p.Action == "status" {
		select {
		case <-c.release:
		case <-ctx.Done():
			return protocol.RepositoryResult{}, ctx.Err()
		}
		c.mu.Lock()
		c.repoReqs = append(c.repoReqs, p)
		c.mu.Unlock()
		return protocol.RepositoryResult{Branch: "feature/panel-ready"}, nil
	}
	return c.panelTester.Repository(ctx, host, p)
}

func TestPanelBranchSummaryKeepsHomeLayout(t *testing.T) {
	pt := &delayedSummaryTester{newPanelTester(client.NewMockClient(client.MockOptions{})), make(chan struct{})}
	a := NewApp(pt, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)
	// Simulate a cold start without a project-level branch hint.
	workspaces := make(map[string][]client.Workspace)
	for host, list := range a.workspacesByH.Peek() {
		workspaces[host] = slices.Clone(list)
		for i := range list {
			workspaces[host][i].Branch = ""
		}
	}
	a.workspacesByH.Set(workspaces)
	settleFrames(tt)
	toggle := func() {
		if err := tt.Click("右侧边栏"); err != nil {
			t.Fatal(err)
		}
		settlePanelAnim(tt)
	}
	toggle()
	if slices.Contains(tt.Texts(), "Git") {
		t.Fatal("unexpected placeholder while waiting for branch")
	}
	before, ok := tt.Find("文件")
	if !ok {
		t.Fatal(tt.Texts())
	}
	close(pt.release)
	waitForUI(t, tt, 2*time.Second, "panel-ready branch", func() bool { return tt.HasText("feature/panel-ready") })
	settleFrames(tt)
	check := func() {
		t.Helper()
		after, ok := tt.Find("文件")
		if !ok || !tt.HasText("feature/panel-ready") || before.Y != after.Y {
			t.Fatalf("branch changed layout: %v -> %v, %v", before, after, tt.Texts())
		}
	}
	check()
	toggle()
	toggle()
	check()
	pt.mu.Lock()
	defer pt.mu.Unlock()
	if len(pt.repoReqs) != 1 {
		t.Fatalf("unexpected requests on reopen: %v", pt.repoReqs)
	}
}

func TestSideChatDeleteConfirmation(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	p := &workspacePanel{App: a, state: newPanelSessionState(false), panelTarget: panelTarget{host: "test", lang: LangZH}}
	ss := client.Session{HostID: "test", ID: "chat", Title: "待删除对话"}
	var removed client.SessionKey
	tt := newUITester(t, func() {
		a.confirmSessionAction(a.deleteConfirm, sessionDelete, func(sess client.Session, _ []client.Session, _ string, _ protocol.WorktreeDisposition) {
			removed = sess.Key()
		})
		myui.Column().Children(func() { p.sideSessionRow(ss, true) })
	}, 480, 350)
	defer tt.Close()
	for _, action := range []string{"取消", "删除会话"} {
		settleFrames(tt)
		if err := tt.RightClick(ss.Title); err != nil {
			t.Fatal(err)
		}
		settleFrames(tt)
		if err := tt.Click(sideDelete[LangZH]); err != nil {
			t.Fatal(err)
		}
		settleFrames(tt)
		if !tt.HasText(sideDeleteThisChat[LangZH]) || removed != (client.SessionKey{}) {
			t.Fatal("expected confirmation before deletion")
		}
		if err := tt.Click(action); err != nil {
			t.Fatal(err)
		}
		tt.Advance(250 * time.Millisecond)
	}
	if removed != ss.Key() {
		t.Fatalf("deleted %v, want %v", removed, ss.Key())
	}
}

func TestQuietActionPillDisabledBlocksClicks(t *testing.T) {
	busy := myui.NewSignal(false)
	var clicks atomic.Int32

	tt := newUITester(t, func() {
		myui.Row().Children(func() {
			quietActionPill("Retry", false, func() {
				clicks.Add(1)
			}).Disabled(busy.Get)
		})
	}, 320, 120)
	defer tt.Close()
	settleFrames(tt)

	if err := tt.Click("Retry"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	if got := clicks.Load(); got != 1 {
		t.Fatalf("enabled pill clicks=%d, want 1", got)
	}

	busy.Set(true)
	settleFrames(tt)
	info, ok := tt.AccessNamed("Retry")
	if !ok || !info.Disabled {
		t.Fatalf("disabled pill state: ok=%v disabled=%v", ok, info.Disabled)
	}
	_ = tt.Click("Retry")
	settleFrames(tt)
	if got := clicks.Load(); got != 1 {
		t.Fatalf("disabled pill click was not blocked: clicks=%d", got)
	}

	busy.Set(false)
	settleFrames(tt)
	info, ok = tt.AccessNamed("Retry")
	if !ok || info.Disabled {
		t.Fatalf("re-enabled pill state: ok=%v disabled=%v", ok, info.Disabled)
	}
	if err := tt.Click("Retry"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	if got := clicks.Load(); got != 2 {
		t.Fatalf("re-enabled pill clicks=%d, want 2", got)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", u)
	}
}

type gatedGitActionTester struct {
	*panelTester
	pullStarted chan struct{}
	pullRelease chan error
	pullCalls   atomic.Int32
	pushCalls   atomic.Int32
	pushErr     error
}

func (c *gatedGitActionTester) Repository(ctx context.Context, host string, p protocol.RepositoryRequest) (protocol.RepositoryResult, error) {
	switch p.Action {
	case "pull":
		c.pullCalls.Add(1)
		c.pullStarted <- struct{}{}
		if err := <-c.pullRelease; err != nil {
			return protocol.RepositoryResult{}, err
		}
		return protocol.RepositoryResult{
			Branch:     "main",
			BaseBranch: "origin/main",
			Upstream:   "origin/main",
			Ahead:      1,
			Changes:    []protocol.Change{{Path: "src/demo.go", Status: "M", Added: 1}},
		}, nil
	case "push":
		n := c.pushCalls.Add(1)
		if n == 1 && c.pushErr != nil {
			return protocol.RepositoryResult{}, c.pushErr
		}
		return protocol.RepositoryResult{
			Branch:     "main",
			BaseBranch: "origin/main",
			Upstream:   "origin/main",
			Ahead:      0,
			Changes:    []protocol.Change{{Path: "src/demo.go", Status: "M", Added: 1}},
		}, nil
	}
	return c.panelTester.Repository(ctx, host, p)
}

func TestGitQuietActionPillsDisabledWhileBusy(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	gt := &gatedGitActionTester{
		panelTester: newPanelTester(mock),
		pullStarted: make(chan struct{}, 2),
		pullRelease: make(chan error, 2),
		pushErr:     fmt.Errorf("non-fast-forward rejected"),
	}
	a := NewApp(gt, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	a.inspectorOpen.Set(true)
	settlePanelAnim(tt)
	if err := tt.Click("更改"); err != nil {
		t.Fatalf("open Changes tab: %v", err)
	}
	settleFrames(tt)

	mainKey := a.activeKey.Peek()
	st := a.panelSessionFor("sess|" + mainKey.HostID + "|" + mainKey.SessionID)
	waitForUI(t, tt, 2*time.Second, "Git status loaded", func() bool {
		return st.git.status.Peek() != nil && !st.git.busy.Peek()
	})
	settleFrames(tt)

	// Use a clean ahead branch so the top context strip renders the single "推送" action.
	st.git.status.Set(&protocol.RepositoryResult{
		Branch:     "main",
		BaseBranch: "origin/main",
		Remote:     "origin",
		Upstream:   "origin/main",
		Ahead:      1,
	})
	settleFrames(tt)

	// Push button disables and blocks clicks while g.busy is true.
	st.git.busy.Set(true)
	settleFrames(tt)
	info, ok := tt.AccessNamed("推送")
	if !ok || !info.Disabled {
		t.Fatalf("Push button while busy: ok=%v disabled=%v", ok, info.Disabled)
	}
	_ = tt.Click("推送")
	settleFrames(tt)
	if got := gt.pushCalls.Load(); got != 0 {
		t.Fatalf("busy Push button triggered request: calls=%d", got)
	}
	st.git.busy.Set(false)
	settleFrames(tt)

	// Trigger rejected push so Retry and Pull-then-push recovery buttons appear.
	if err := tt.Click("推送"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 2*time.Second, "push error shown", func() bool {
		return !st.git.busy.Peek() && st.git.opFailure.Peek() != nil
	})
	settleFrames(tt)

	for _, label := range []string{"重试", "先拉取，再推送"} {
		info, ok := tt.AccessNamed(label)
		if !ok || info.Disabled {
			t.Fatalf("pill %q before busy: ok=%v disabled=%v", label, ok, info.Disabled)
		}
	}

	// While another Git operation marks g.busy true, both error-recovery pills disable and block clicks.
	st.git.busy.Set(true)
	settleFrames(tt)
	for _, label := range []string{"重试", "先拉取，再推送"} {
		info, ok := tt.AccessNamed(label)
		if !ok || !info.Disabled {
			t.Fatalf("pill %q while busy: ok=%v disabled=%v", label, ok, info.Disabled)
		}
		_ = tt.Click(label)
	}
	settleFrames(tt)
	if gt.pullCalls.Load() != 0 || gt.pushCalls.Load() != 1 {
		t.Fatalf("busy clicks triggered duplicate actions: pull=%d push=%d", gt.pullCalls.Load(), gt.pushCalls.Load())
	}

	// Clearing g.busy re-enables both pills so Pull-then-push runs and succeeds.
	st.git.busy.Set(false)
	settleFrames(tt)
	if err := tt.Click("先拉取，再推送"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 2*time.Second, "pull started", func() bool {
		select {
		case <-gt.pullStarted:
			return true
		default:
			return false
		}
	})
	gt.pullRelease <- nil
	waitForUI(t, tt, 2*time.Second, "pull-then-push completed", func() bool {
		return !st.git.busy.Peek() && st.git.opFailure.Peek() == nil && gt.pushCalls.Load() == 2
	})
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", u)
	}
}

type forkPanelClient struct {
	*panelTester
	mu      sync.Mutex
	calls   []forkCall
	created []client.Session
}

func (c *forkPanelClient) CreateSessionAt(ctx context.Context, hostID, workspaceID string, provider client.Provider, model string, location client.SessionLocation) (client.Session, error) {
	c.mu.Lock()
	c.calls = append(c.calls, forkCall{
		hostID:      hostID,
		workspaceID: workspaceID,
		provider:    provider,
		model:       model,
		location:    location,
	})
	c.mu.Unlock()
	sess, err := c.panelTester.CreateSessionAt(ctx, hostID, workspaceID, provider, model, location)
	if err != nil {
		return client.Session{}, err
	}
	c.mu.Lock()
	c.created = append(c.created, sess)
	c.mu.Unlock()
	return sess, nil
}

func (c *forkPanelClient) lastCall() (forkCall, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.calls) == 0 {
		return forkCall{}, false
	}
	return c.calls[len(c.calls)-1], true
}

func (c *forkPanelClient) lastCreated() (client.Session, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.created) == 0 {
		return client.Session{}, false
	}
	return c.created[len(c.created)-1], true
}

func TestForkSessionTitleBarReplyButtonAndPanelHome(t *testing.T) {
	fc := &forkPanelClient{panelTester: newPanelTester(client.NewMockClient(client.MockOptions{}))}
	a := NewApp(fc, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	origSess := selectIdleTopSession(t, a, tt)
	origKey := origSess.Key()

	// 1. Desktop title bar no longer renders a duplicate Fork session icon beside the title (#207).
	// Only the last completed assistant reply's action bar exposes Fork session.
	titleBarHasFork := func() bool {
		for _, n := range tt.AccessAll() {
			if n.Name == sideForkSession[LangZH] && n.Bounds.Y < 48 {
				return true
			}
		}
		return false
	}
	if titleBarHasFork() {
		t.Fatal("desktop title bar must not render duplicate Fork session button")
	}
	lastReplyText := "最后一条已完成回复，可用于分叉。"
	lastAsst := newTranscriptRow(client.Item{
		ID:        "desk-fork-asst-1",
		TurnID:    "desk-fork-turn-1",
		Kind:      client.ItemAssistantMessage,
		Markdown:  lastReplyText,
		CreatedAt: time.Now(),
	})
	lastAsst.done.Set(true)
	a.rowByID = map[string]*transcriptRow{lastAsst.id: lastAsst}
	a.setTranscriptRows([]*transcriptRow{lastAsst})
	settleFrames(tt)
	tt.Advance(500 * time.Millisecond)
	settleFrames(tt)

	if titleBarHasFork() {
		t.Fatal("desktop title bar must remain free of Fork session button with completed assistant reply")
	}
	replyRect, ok := tt.Find(lastReplyText)
	if !ok {
		t.Fatalf("missing completed assistant reply %q", lastReplyText)
	}
	tt.MoveTo(replyRect.Center())
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	info, ok := tt.AccessNamed(sideForkSession[LangZH])
	if !ok || info.Disabled || info.Bounds.Y < 48 {
		t.Fatalf("expected enabled reply action bar fork button %q below title bar, ok=%v disabled=%v bounds=%+v", sideForkSession[LangZH], ok, info.Disabled, info.Bounds)
	}
	if err := tt.Click(sideForkSession[LangZH]); err != nil {
		t.Fatalf("click reply action bar fork button failed: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "reply fork opened new session", func() bool {
		created, ok := fc.lastCreated()
		return ok && a.activeKey.Peek() == created.Key()
	})
	settleFrames(tt)
	if call, ok := fc.lastCall(); !ok || call.location.ForkFrom != origKey.SessionID {
		t.Fatalf("expected reply fork from %q, got %+v", origKey.SessionID, call)
	}

	// 2. While streaming or waiting for subagents, neither title bar nor reply bar renders Fork session.
	streaming := a.activeSess.Peek()
	streaming.ActiveTurnID = "turn-streaming"
	a.activeSess.Set(streaming)
	settleFrames(tt)
	if _, ok := tt.Find(sideForkSession[LangZH]); ok {
		t.Fatal("expected no fork button while streaming")
	}
	waitingSub := streaming
	waitingSub.ActiveTurnID = ""
	waitingSub.State = client.SessionWaitingSubagents
	a.activeSess.Set(waitingSub)
	settleFrames(tt)
	if _, ok := tt.Find(sideForkSession[LangZH]); ok {
		t.Fatal("expected no fork button while waiting for subagents")
	}

	// 3. Subagent sessions also show no fork button.
	sub := streaming
	sub.ActiveTurnID = ""
	sub.ParentSessionID = origKey.SessionID
	a.activeSess.Set(sub)
	settleFrames(tt)
	if _, ok := tt.Find(sideForkSession[LangZH]); ok {
		t.Fatal("expected fork button hidden for subagent session")
	}

	// 4. Panel home still does not include the removed "分叉对话" entry.
	a.selectSession(origKey, false)
	waitForUI(t, tt, 2*time.Second, "orig session remounted", func() bool {
		return a.activeKey.Peek() == origKey
	})
	settleFrames(tt)
	if err := tt.Click("右侧边栏"); err != nil {
		t.Fatalf("open right panel failed: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "panel home opened", func() bool {
		return tt.HasText("侧边对话")
	})
	settlePanelAnim(tt)
	if tt.HasText("分叉对话") {
		t.Fatal("Fork chat entry should remain removed from panel home")
	}

	// 5. Only the last completed assistant reply shows the fork button next to Copy message
	// (mobile always-visible strip, no desktop title bar), and mobile Back() returns to the source session.
	fcMob := &forkRecordingClient{Client: client.NewMockClient(client.MockOptions{})}
	aMob := NewApp(fcMob, Options{Lang: LangEN})
	ttMob := newUITester(t, aMob.View, 420, 840)
	defer ttMob.Close()
	settleFrames(ttMob)

	var mobSess client.Session
	for _, list := range aMob.sessionsByH.Peek() {
		for _, sess := range list {
			if canForkSession(sess) && !sessionForkBlocked(sess) && sess.State == client.SessionIdle {
				key := sess.Key()
				aMob.selectSession(key, true)
				waitForUI(t, ttMob, 2*time.Second, "mobile idle session mounted", func() bool {
					return aMob.activeKey.Peek() == key
				})
				ttMob.Advance(300 * time.Millisecond)
				settleFrames(ttMob)
				mobSess = aMob.activeSess.Peek()
				break
			}
		}
		if mobSess.ID != "" {
			break
		}
	}
	if mobSess.ID == "" {
		t.Fatal("expected an idle session on mobile")
	}
	earlierReply := newTranscriptRow(client.Item{
		ID:        "asst-fork-1",
		Kind:      client.ItemAssistantMessage,
		Markdown:  "Earlier completed assistant reply.",
		CreatedAt: time.Now().Add(-time.Minute),
	})
	earlierReply.done.Set(true)
	lastReply := newTranscriptRow(client.Item{
		ID:        "asst-fork-2",
		Kind:      client.ItemAssistantMessage,
		Markdown:  "Latest completed assistant reply ready to fork.",
		CreatedAt: time.Now(),
	})
	lastReply.done.Set(true)
	aMob.rowByID = map[string]*transcriptRow{earlierReply.id: earlierReply, lastReply.id: lastReply}
	aMob.setTranscriptRows([]*transcriptRow{earlierReply, lastReply})
	settleFrames(ttMob)

	var copyRects, forkRects []myui.Rect
	for _, n := range ttMob.AccessAll() {
		switch n.Name {
		case aMob.strPeek().CopyTurnReply:
			copyRects = append(copyRects, n.Bounds)
		case sideForkSession[LangEN]:
			forkRects = append(forkRects, n.Bounds)
		}
	}
	if len(copyRects) != 2 || len(forkRects) != 1 {
		t.Fatalf("expected 2 copy buttons and 1 fork button (last assistant reply only), got copy=%d fork=%d", len(copyRects), len(forkRects))
	}
	lastCopyRect := copyRects[len(copyRects)-1]
	if copyRects[0].Y > lastCopyRect.Y {
		lastCopyRect = copyRects[0]
	}
	forkRect := forkRects[0]
	if dy := forkRect.Y - lastCopyRect.Y; dy < -2 || dy > 2 {
		t.Fatalf("assistant reply fork button not aligned with last reply's copy button: lastCopy=%+v fork=%+v", lastCopyRect, forkRect)
	}
	if err := ttMob.Click(sideForkSession[LangEN]); err != nil {
		t.Fatalf("click assistant reply fork button failed: %v", err)
	}
	waitForUI(t, ttMob, 2*time.Second, "assistant reply fork completed", func() bool {
		created, ok := fcMob.lastCreated()
		return ok && aMob.activeKey.Peek() == created.Key()
	})
	ttMob.Advance(300 * time.Millisecond)
	settleFrames(ttMob)
	if call, ok := fcMob.lastCall(); !ok || call.location.ForkFrom != mobSess.ID {
		t.Fatalf("expected assistant reply fork from %q, got %+v", mobSess.ID, call)
	}
	// Mobile Back() after reply-bar fork should return to the source session rather than /hosts.
	aMob.router.Back()
	ttMob.Advance(300 * time.Millisecond)
	settleFrames(ttMob)
	if gotPath := aMob.router.Path(); !strings.Contains(gotPath, mobSess.ID) {
		t.Fatalf("expected mobile Back() after reply-bar fork to return to source session %q, got path %q", mobSess.ID, gotPath)
	}

	// User messages alone do not render the reply fork button.
	userRow := newTranscriptRow(client.Item{
		ID:        "user-only-1",
		Kind:      client.ItemUserMessage,
		Markdown:  "User prompt only",
		CreatedAt: time.Now(),
	})
	userRow.done.Set(true)
	aMob.rowByID = map[string]*transcriptRow{userRow.id: userRow}
	aMob.setTranscriptRows([]*transcriptRow{userRow})
	settleFrames(ttMob)
	if _, ok := ttMob.Find(aMob.strPeek().CopyMessage); !ok {
		t.Fatal("expected copy button on completed user message")
	}
	if _, ok := ttMob.Find(sideForkSession[LangEN]); ok {
		t.Fatal("user message action strip should not render fork button")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads (desktop): %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes (desktop): %v", w)
	}
	if u := ttMob.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads (tablet): %v", u)
	}
	if w := ttMob.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes (tablet): %v", w)
	}
}
