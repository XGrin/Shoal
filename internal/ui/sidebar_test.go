package ui

import (
	"context"
	"fmt"
	"image/png"
	"maps"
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

type blockingDeleteClient struct {
	client.Client
	started chan struct{}
	release chan struct{}
	once    sync.Once
	err     error
}

type singleSessionDeleteClient struct {
	*blockingDeleteClient
	key client.SessionKey
}

func (c *singleSessionDeleteClient) Sessions(hostID, workspaceID string) []client.Session {
	if hostID != c.key.HostID {
		return nil
	}
	for _, sess := range c.Client.Sessions(hostID, workspaceID) {
		if sess.Key() == c.key {
			return []client.Session{sess}
		}
	}
	return nil
}

type childSessionDeleteClient struct {
	client.Client
	child      client.Session
	children   []client.Session
	started    chan struct{}
	release    chan struct{}
	once       sync.Once
	mu         sync.Mutex
	childAlive bool
	nextSub    uint64
	subs       map[uint64]func(client.Event)
}

type mainSideDeleteClient struct {
	client.Client
	side    client.Session
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (c *mainSideDeleteClient) parentAlive() bool {
	for _, sess := range c.Client.Sessions(c.side.HostID, "") {
		if sess.ID == c.side.SideParentSessionID {
			return true
		}
	}
	return false
}

func (c *mainSideDeleteClient) SessionDetail(key client.SessionKey) (client.Session, []client.Item, []client.DiffFile, error) {
	if key == c.side.Key() {
		if !c.parentAlive() {
			return client.Session{}, nil, nil, client.ErrSessionNotFound
		}
		return c.side, nil, nil, nil
	}
	return c.Client.SessionDetail(key)
}

func (*mainSideDeleteClient) CreateSessionAt(context.Context, string, string, client.Provider, string, client.SessionLocation) (client.Session, error) {
	return client.Session{}, client.ErrSessionNotFound
}

func (*mainSideDeleteClient) Worktrees(context.Context, string, string) ([]client.Worktree, error) {
	return nil, nil
}

func (*mainSideDeleteClient) ListSideChats(context.Context, client.SessionKey) ([]client.Session, error) {
	return nil, nil
}

func (c *mainSideDeleteClient) PanelDetail(key client.SessionKey) (client.Session, []client.Item, error) {
	sess, items, _, err := c.SessionDetail(key)
	return sess, items, err
}

func (c *mainSideDeleteClient) PanelSnapshot(key client.SessionKey) (client.Session, []client.Item, []client.DiffFile, error) {
	return c.SessionDetail(key)
}

func (c *mainSideDeleteClient) DeleteSession(ctx context.Context, key client.SessionKey) error {
	c.once.Do(func() { close(c.started) })
	select {
	case <-c.release:
		return c.Client.DeleteSession(ctx, key)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func newChildSessionDeleteClient(base client.Client, child client.Session) *childSessionDeleteClient {
	c := &childSessionDeleteClient{Client: base, child: child, children: []client.Session{child}, childAlive: true, subs: make(map[uint64]func(client.Event)), started: make(chan struct{}), release: make(chan struct{})}
	base.Subscribe(func(ev client.Event) {
		c.mu.Lock()
		if ev.Kind == client.EventHostChanged && ev.HostID == child.HostID {
			c.childAlive = false
		}
		callbacks := make([]func(client.Event), 0, len(c.subs))
		for _, fn := range c.subs {
			callbacks = append(callbacks, fn)
		}
		c.mu.Unlock()
		for _, fn := range callbacks {
			fn(ev)
		}
	})
	return c
}

func (c *childSessionDeleteClient) Hosts() []client.Host { return c.Client.Hosts() }

func (c *childSessionDeleteClient) Sessions(hostID, workspaceID string) []client.Session {
	list := c.Client.Sessions(hostID, workspaceID)
	c.mu.Lock()
	childAlive := c.childAlive
	c.mu.Unlock()
	if childAlive && hostID == c.child.HostID && (workspaceID == "" || workspaceID == c.child.WorkspaceID) {
		list = append(list, c.children...)
	}
	return list
}

func (c *childSessionDeleteClient) SessionDetail(key client.SessionKey) (client.Session, []client.Item, []client.DiffFile, error) {
	for _, child := range c.children {
		if key == child.Key() {
			return child, nil, nil, nil
		}
	}
	return c.Client.SessionDetail(key)
}

func (c *childSessionDeleteClient) Subscribe(fn func(client.Event)) func() {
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

func (c *childSessionDeleteClient) DeleteSession(ctx context.Context, key client.SessionKey) error {
	c.once.Do(func() { close(c.started) })
	select {
	case <-c.release:
		return c.Client.DeleteSession(ctx, key)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *blockingDeleteClient) DeleteSession(ctx context.Context, key client.SessionKey) error {
	c.once.Do(func() { close(c.started) })
	select {
	case <-c.release:
		if c.err != nil {
			return c.err
		}
		return c.Client.DeleteSession(ctx, key)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestSidebarDeleteKeepsUIResponsiveWhileRPCIsPending(t *testing.T) {
	base := client.NewMockClient(client.MockOptions{})
	before := len(base.Sessions("nas-linux", ""))
	c := &blockingDeleteClient{Client: base, started: make(chan struct{}), release: make(chan struct{})}
	a := NewApp(c, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	const row = "WSS 证书轮换与断线补齐 · codex · 空闲"
	if err := tt.RightClick(row); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	if err := tt.Click("删除…"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	if !tt.HasText("确定删除此会话？") {
		t.Fatal("delete confirmation did not open")
	}
	if err := tt.Click("删除会话"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-c.started:
	case <-time.After(time.Second):
		t.Fatal("DeleteSession did not start in the background")
	}
	tt.Frame()
	if tt.HasText("确定删除此会话？") {
		t.Fatal("delete confirmation remained open while RPC was pending")
	}
	if !tt.HasText("删除中…") {
		t.Fatal("sidebar did not mark the session as deleting")
	}

	if err := tt.Click("侧边栏显示选项"); err != nil {
		t.Fatal("sidebar interaction blocked by DeleteSession: ", err)
	}
	settleFrames(tt)
	close(c.release)
	waitForUI(t, tt, time.Second, "DeleteSession cleanup", func() bool {
		return len(base.Sessions("nas-linux", "")) < before && !tt.HasText("删除中…")
	})
}

func TestSidebarDeleteActiveSessionRestoresSelection(t *testing.T) {
	base := client.NewMockClient(client.MockOptions{})
	c := &blockingDeleteClient{Client: base, started: make(chan struct{}), release: make(chan struct{})}
	a := NewApp(c, Options{Lang: LangZH})
	target := client.SessionKey{HostID: "local-mac", SessionID: "sess-long-history"}
	a.selectSession(target, false)
	sess := a.activeSess.Peek()
	sess.Draft = ""
	a.activeSess.Set(sess)
	a.draft.Set("未发送的文字")
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	a.deleteSession(target)
	select {
	case <-c.started:
	case <-time.After(time.Second):
		t.Fatal("DeleteSession did not start in the background")
	}
	if a.activeKey.Peek() != target || a.draft.Peek() != "未发送的文字" {
		t.Fatalf("active session changed before DeleteSession completed: key=%+v draft=%q", a.activeKey.Peek(), a.draft.Peek())
	}
	close(c.release)
	waitForUI(t, tt, time.Second, "active session deletion cleanup", func() bool {
		return a.activeKey.Peek().SessionID == "sess-shoal-ui" && a.draft.Peek() == ""
	})
	if got, want := a.permission.Peek(), string(a.activeSess.Peek().PermissionMode); got != want {
		t.Fatalf("permission after fallback = %q, want %q", got, want)
	}
}

func TestSidebarDeleteParentKeepsActiveChildUntilFallback(t *testing.T) {
	base := client.NewMockClient(client.MockOptions{})
	parent := client.SessionKey{HostID: "local-mac", SessionID: "sess-long-history"}
	child := client.Session{ID: "probe-child", HostID: parent.HostID, WorkspaceID: "ws-shoal", ParentSessionID: parent.SessionID, Provider: client.ProviderCodex, State: client.SessionIdle, Title: "子会话"}
	c := newChildSessionDeleteClient(base, child)
	var savedMu sync.Mutex
	var saved []client.SessionKey
	a := NewApp(c, Options{Lang: LangZH, SetLastSession: func(key client.SessionKey) error {
		savedMu.Lock()
		saved = append(saved, key)
		savedMu.Unlock()
		return nil
	}})
	a.selectSession(child.Key(), false)
	sess := a.activeSess.Peek()
	sess.Draft = ""
	a.activeSess.Set(sess)
	a.draft.Set("未发送的文字")
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	a.deleteSession(parent)
	select {
	case <-c.started:
	case <-time.After(time.Second):
		t.Fatal("DeleteSession did not start in the background")
	}
	close(c.release)
	waitForUI(t, tt, time.Second, "child session deletion cleanup", func() bool {
		savedMu.Lock()
		lastSaved := len(saved) > 0 && saved[len(saved)-1] == (client.SessionKey{HostID: "local-mac", SessionID: "sess-shoal-ui"})
		savedMu.Unlock()
		return a.activeKey.Peek().SessionID == "sess-shoal-ui" && a.draft.Peek() == "" && lastSaved
	})
}

func TestSidebarDeleteMainWindowSideChatKeepsActiveUntilFallback(t *testing.T) {
	base := client.NewMockClient(client.MockOptions{})
	parent := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
	side := client.Session{ID: "probe-main-side", HostID: parent.HostID, WorkspaceID: "ws-shoal", SideParentSessionID: parent.SessionID, Provider: client.ProviderCodex, State: client.SessionIdle, Title: "主窗口 side chat"}
	c := &mainSideDeleteClient{Client: base, side: side, started: make(chan struct{}), release: make(chan struct{})}
	var savedMu sync.Mutex
	var saved []client.SessionKey
	a := NewApp(c, Options{Lang: LangZH, SetLastSession: func(key client.SessionKey) error {
		savedMu.Lock()
		saved = append(saved, key)
		savedMu.Unlock()
		return nil
	}})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)
	selectSessionAndWait(t, tt, a, side.Key(), false)
	sess := a.activeSess.Peek()
	sess.Draft = ""
	a.activeSess.Set(sess)
	a.draft.Set("未发送的文字")
	tt.Frame()

	a.deleteSession(parent)
	select {
	case <-c.started:
	case <-time.After(time.Second):
		t.Fatal("DeleteSession did not start in the background")
	}
	close(c.release)
	waitForUI(t, tt, time.Second, "main side chat deletion cleanup", func() bool {
		savedMu.Lock()
		lastSaved := len(saved) > 0 && saved[len(saved)-1] == (client.SessionKey{HostID: "local-mac", SessionID: "sess-shoal-ui"})
		savedMu.Unlock()
		return a.activeKey.Peek().SessionID == "sess-shoal-ui" && a.draft.Peek() == "" && lastSaved
	})
}

func TestSidebarDeleteGrandchildDoesNotRemainActive(t *testing.T) {
	for _, typed := range []string{"", "未发送的文字"} {
		t.Run(typed, func(t *testing.T) {
			base := client.NewMockClient(client.MockOptions{})
			parent := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
			child := client.Session{ID: "probe-child", HostID: parent.HostID, WorkspaceID: "ws-shoal", ParentSessionID: parent.SessionID, Provider: client.ProviderCodex, State: client.SessionIdle, Title: "子会话"}
			grandchild := client.Session{ID: "probe-grandchild", HostID: parent.HostID, WorkspaceID: "ws-shoal", ParentSessionID: child.ID, Provider: client.ProviderCodex, State: client.SessionIdle, Title: "孙子会话"}
			c := newChildSessionDeleteClient(base, child)
			c.children = append(c.children, grandchild)
			a := NewApp(c, Options{Lang: LangZH})
			a.selectSession(grandchild.Key(), false)
			sess := a.activeSess.Peek()
			sess.Draft = ""
			a.activeSess.Set(sess)
			a.draft.Set(typed)
			tt := newUITester(t, a.View, 1280, 800)
			defer tt.Close()
			settleFrames(tt)

			a.deleteSession(parent)
			select {
			case <-c.started:
			case <-time.After(time.Second):
				t.Fatal("DeleteSession did not start in the background")
			}
			close(c.release)
			waitForUI(t, tt, time.Second, "grandchild deletion cleanup", func() bool {
				if typed == "" {
					return a.activeKey.Peek().SessionID == "sess-shoal-ui" && a.draft.Peek() == ""
				}
				return a.activeKey.Peek().SessionID == "" && a.draft.Peek() == typed
			})
			if a.activeKey.Peek().SessionID == grandchild.ID {
				t.Fatal("deleted grandchild remained active")
			}
		})
	}
}

func TestSidebarDeleteLastSessionRestoresDraftPage(t *testing.T) {
	base := client.NewMockClient(client.MockOptions{})
	target := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
	blocking := &blockingDeleteClient{Client: base, started: make(chan struct{}), release: make(chan struct{})}
	c := &singleSessionDeleteClient{blockingDeleteClient: blocking, key: target}
	a := NewApp(c, Options{Lang: LangZH})
	a.draft.Set("未发送的文字")
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	a.deleteSession(target)
	select {
	case <-blocking.started:
	case <-time.After(time.Second):
		t.Fatal("DeleteSession did not start in the background")
	}
	close(blocking.release)
	waitForUI(t, tt, time.Second, "last session deletion cleanup", func() bool {
		return a.activeKey.Peek().SessionID == "" && a.draft.Peek() == "" && a.draftWorkspaceID.Peek() == "ws-shoal"
	})
}

func TestSidebarDeleteFailureClearsPendingState(t *testing.T) {
	base := client.NewMockClient(client.MockOptions{})
	c := &blockingDeleteClient{Client: base, started: make(chan struct{}), release: make(chan struct{}), err: client.ErrHostOffline}
	a := NewApp(c, Options{Lang: LangZH})
	target := client.SessionKey{HostID: "nas-linux", SessionID: "sess-remote-edge"}
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	a.deleteSession(target)
	select {
	case <-c.started:
	case <-time.After(time.Second):
		t.Fatal("DeleteSession did not start in the background")
	}
	close(c.release)
	waitForUI(t, tt, time.Second, "failed DeleteSession cleanup", func() bool {
		return a.bannerErr.Peek() != "" && !a.sessionDeletePending(target)
	})
}

func TestSidebarProjectOrder(t *testing.T) {
	sessions := []client.Session{{ID: "older", WorkspaceID: "one"}, {ID: "recent", WorkspaceID: "one", UpdatedAt: time.Unix(20, 0)}, {ID: "free", UpdatedAt: time.Unix(10, 0)}}
	groups := sidebarGroups("host", []client.Workspace{{ID: "empty"}, {ID: "one", Name: "Project"}}, sessions, "Chats")
	if len(groups) != 2 || groups[0].name != "Project" || len(groups[0].sessions) != 2 || groups[0].sessions[0].ID != "recent" || groups[1].name != "Chats" {
		t.Fatalf("groups %+v", groups)
	}
}

func TestSidebarProjectNavigation(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		settleFrames(tt)
	}
	const title = "WSS 证书轮换与断线补齐"
	click("侧边栏显示选项")
	click("分组")
	tt.Key(0, myui.KeyEscape)
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	click("edge-gateway")
	tt.Advance(350 * time.Millisecond)
	if tt.HasText(title) {
		t.Fatal("collapsed project still shows sessions")
	}
	click("侧边栏显示选项")
	click("动态")
	tt.Key(0, myui.KeyEscape)
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if !tt.HasText(title) {
		t.Fatal("missing remote session")
	}
	click("侧边栏显示选项")
	click("分组")
	tt.Key(0, myui.KeyEscape)
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if tt.HasText(title) {
		t.Fatal("lost collapse state")
	}
	click("新建会话 · edge-gateway")
	if a.draftWorkspaceID.Peek() != "ws-edge" || a.activeKey.Peek().SessionID != "" || !tt.HasText(title) {
		t.Fatal("wrong project draft or collapsed group")
	}
}

func TestSidebarMenuAndRestoration(t *testing.T) {
	dir := t.TempDir()
	store := client.NewPrefsStore(dir)
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH, SidebarStore: store})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()

	settleFrames(tt)
	const title = "WSS 证书轮换与断线补齐"
	action := func(name string) {
		t.Helper()
		if err := tt.RightClick(title + " · codex · 空闲"); err != nil {
			t.Fatal(err)
		}
		settleFrames(tt)
		if err := tt.Click(name); err != nil {
			t.Fatal(err)
		}
		settleFrames(tt)
	}
	action("置顶")
	if !tt.HasText("已置顶") {
		t.Fatal("missing pinned group")
	}
	action("归档")
	if tt.HasText(title) {
		t.Fatal("archived session visible")
	}
	if err := tt.Click("侧边栏显示选项"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	if err := tt.Click("分组"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, myui.KeyEscape)
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if tt.HasText(title) || !tt.HasText("已归档") {
		t.Fatal("missing archived session")
	}
	if err := tt.Click("已归档"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(350 * time.Millisecond)
	action("取消归档")
	if err := tt.Click("edge-gateway"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	a.flushSidebar()
	if err := store.SaveInputPrefs(client.InputPrefs{EnterToSend: false}); err != nil {
		t.Fatal(err)
	}
	p := client.NewPrefsStore(dir).LoadSidebar()
	if len(p.Archived) != 0 || len(p.Pinned) != 0 || !p.ShowArchived || len(p.OpenShelves) != 1 || len(p.Folded) != 1 || p.Folded[0].Workspace != "ws-edge" {
		t.Fatalf("restored %+v", p)
	}
}

func TestSidebarPlacementIsolation(t *testing.T) {
	session := client.Session{ID: "same", HostID: "a", Title: "same"}
	p := client.SidebarPrefs{Archived: []client.SessionKey{session.Key()}}
	groups := func() []sidebarGroup {
		return buildSidebar([]client.Host{{ID: session.HostID}}, nil, map[string][]client.Session{session.HostID: {session}}, p, LangZH, time.Now()).groups
	}
	if len(groups()) != 0 {
		t.Fatal("archive ignored")
	}
	session.HostID = "b"
	if len(groups()) != 1 {
		t.Fatal("another host affected")
	}
	session.HostID = "a"
	session.State = client.SessionWaitingApproval
	if len(groups()) != 1 {
		t.Fatal("approval hidden")
	}
}

func TestSidebarPinDrag(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	a.placeSession(a.activeKey.Peek(), "pinned")
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)
	point := func(title string) myui.Point {
		rect, ok := tt.Find(title)
		if !ok {
			t.Fatal(title)
		}
		return rect.Center()
	}
	from, to := point("Codex 流式输出与取消验证"), point("原生界面主题与自适应布局 · claude · 待审批")
	tt.Press(from, 0)
	tt.MoveTo(to)
	tt.Frame()
	tt.Advance(65 * time.Millisecond)
	mid := point("原生界面主题与自适应布局 · claude · 待审批")
	tt.Advance(160 * time.Millisecond)
	end := point("原生界面主题与自适应布局 · claude · 待审批")
	if !(to.Y < mid.Y && mid.Y < end.Y) {
		t.Fatalf("gap: %v %v %v", to, mid, end)
	}
	tt.Release(to)
	tt.Advance(260 * time.Millisecond)
	settleFrames(tt)
	pins := a.sidebarPrefs.Peek().Pinned
	if len(pins) != 2 || pins[0].SessionID != "sess-codex-stream" {
		t.Fatalf("pins %+v", pins)
	}
	before := point("Codex 流式输出与取消验证")
	tt.Drag(before, point("原生界面主题与自适应布局 · claude · 待审批"))
	tt.Advance(70 * time.Millisecond)
	moving := point("Codex 流式输出与取消验证")
	tt.Advance(240 * time.Millisecond)
	after := point("Codex 流式输出与取消验证")
	if !(before.Y < moving.Y && moving.Y < after.Y) {
		t.Fatalf("reorder: %v %v %v", before, moving, after)
	}
	settleFrames(tt)
	if a.sidebarPrefs.Peek().Pinned[1] != pins[0] {
		t.Fatal("reorder failed")
	}
}

func TestSidebarSectionAndSnooze(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		settleFrames(tt)
	}
	click("侧边栏显示选项")
	if tt.HasText("创建分区") {
		t.Fatal("activity offered section creation")
	}
	click("分组")
	click("创建分区")
	tt.Type("评")
	// Simulate a background session update while typing; the inline editor must preserve input.
	a.sessionsByH.Set(a.sessionsByH.Peek())
	settleFrames(tt)
	tt.Type("审")
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if !tt.HasText("评审") || !tt.HasText("将会话拖到此处") {
		t.Fatal("section or empty drop hint missing")
	}
	const title = "Codex 流式输出与取消验证"
	row, _ := tt.Find(title)
	dropHint, _ := tt.Find("将会话拖到此处")
	tt.Drag(row.Center(), dropHint.Center())
	tt.Advance(65 * time.Millisecond)
	middle, found := tt.Find(title)
	tt.Advance(250 * time.Millisecond)
	dest, ok := tt.Find(title)
	if !found || !ok || middle.Y <= min(row.Y, dest.Y) || middle.Y >= max(row.Y, dest.Y) {
		t.Fatalf("section move: %v %v %v", row, middle, dest)
	}
	settleFrames(tt)
	if len(a.sidebarPrefs.Peek().Sections[0].Sessions) != 1 || tt.HasText("将会话拖到此处") {
		t.Fatal("section drop failed")
	}
	key := a.sidebarPrefs.Peek().Sections[0].Sessions[0]
	click("侧边栏显示选项")
	click("动态")
	tt.Key(0, myui.KeyEscape)
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if tt.HasText("评审") || !tt.HasText(title) {
		t.Fatal("activity must flatten sections")
	}
	click("侧边栏显示选项")
	click("分组")
	tt.Key(0, myui.KeyEscape)
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if !tt.HasText("评审") || a.sidebarPrefs.Peek().Sections[0].Sessions[0] != key {
		t.Fatal("lost section membership")
	}
	click("项目")
	tt.Advance(350 * time.Millisecond)
	row, _ = tt.Find(title)
	main, _ := tt.Find("项目")
	tt.Drag(row.Center(), main.Center())
	tt.Advance(350 * time.Millisecond)
	if len(a.sidebarPrefs.Peek().Sections[0].Sessions) != 0 || !tt.HasText(title) || !tt.HasText("将会话拖到此处") {
		t.Fatal("drag back did not reveal original project or empty section hint")
	}
	a.assignSection(key, "评审")
	settleFrames(tt)
	tt.Advance(300 * time.Millisecond)
	// Dropping onto empty space below the main list inside the sidebar ScrollView also returns it to its original group.
	row, _ = tt.Find(title)
	tt.Drag(row.Center(), myui.Point{X: row.Center().X, Y: 700})
	tt.Advance(350 * time.Millisecond)
	settleFrames(tt)
	if inSidebarSection(a.sidebarPrefs.Peek(), key) || !tt.HasText(title) {
		t.Fatal("drag to empty sidebar space did not return session from section")
	}
	// Dragging a pinned session onto the main list unpins it back to its original place.
	a.placeSession(key, "pinned")
	settleFrames(tt)
	tt.Advance(300 * time.Millisecond)
	row, _ = tt.Find(title)
	main, _ = tt.Find("项目")
	tt.Drag(row.Center(), main.Center())
	tt.Advance(350 * time.Millisecond)
	settleFrames(tt)
	if slices.Contains(a.sidebarPrefs.Peek().Pinned, key) || !tt.HasText(title) {
		t.Fatal("drag pinned session to main list did not unpin it")
	}
	a.snooze(key, time.Now().Add(time.Hour))
	settleFrames(tt)
	if tt.HasText(title) || !tt.HasText("休眠") {
		t.Fatal("snoozed conversation still in feed")
	}
	a.snooze(key, time.Time{})
	settleFrames(tt)
	if !tt.HasText(title) {
		t.Fatal("did not restore conversation")
	}
}

func TestSidebarMoveClearsSnooze(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{})
	x := client.SessionKey{HostID: "h", SessionID: "one"}
	y := client.SessionKey{HostID: "h", SessionID: "two"}
	a.saveSidebar(client.SidebarPrefs{Sections: []client.SidebarSection{{Host: x.HostID, Name: "team"}}, Pinned: []client.SessionKey{x, x, y}})
	a.snooze(x, time.Now().Add(time.Hour))
	a.movePin(x, y)
	p := a.sidebarPrefs.Peek()
	if len(p.Snoozed) != 0 || len(p.Pinned) != 2 || p.Pinned[1] != x {
		t.Fatalf("pins %+v", p)
	}
	a.snooze(x, time.Now().Add(time.Hour))
	a.assignSection(x, "team")
	if len(a.sidebarPrefs.Peek().Snoozed) != 0 {
		t.Fatal("section item still snoozed")
	}
}

func TestSidebarRemovedWorkspaceFilter(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{})
	a.saveSidebar(client.SidebarPrefs{ShowFilter: true, Filter: client.SidebarGroupKey{Host: "local-mac", Workspace: "ws-infra"}})
	a.removeWorkspace("local-mac", "ws-infra")
	if a.sidebarPrefs.Peek().Filter.Host != "" {
		t.Fatal("stale filter")
	}
}

func TestSidebarGlobalFeedAndPins(t *testing.T) {
	hosts := []client.Host{{ID: "a"}, {ID: "b"}}
	first := client.Session{HostID: "a", ID: "one", UpdatedAt: time.Unix(1, 0), CreatedAt: time.Unix(4, 0)}
	second := client.Session{HostID: "b", ID: "one", UpdatedAt: time.Unix(3, 0), CreatedAt: time.Unix(2, 0)}
	sessions := map[string][]client.Session{"a": {first}, "b": {second}}
	p := client.SidebarPrefs{Recent: true}
	check := func(want client.SessionKey) {
		t.Helper()
		v := buildSidebar(hosts, nil, sessions, p, LangZH, time.Now())
		if len(v.groups) != 1 || len(v.groups[0].sessions) != 2 || v.groups[0].sessions[0].Key() != want {
			t.Fatalf("groups %+v", v.groups)
		}
	}
	check(second.Key())
	p.ByCreated = true
	check(second.Key())
	p.Recent = false
	p.SkipProject = true
	check(first.Key())
	p.Pinned = []client.SessionKey{second.Key(), first.Key()}
	check(second.Key())
	p.Pinned = nil
	p.Sections = []client.SidebarSection{{Name: "Team", Sessions: []client.SessionKey{second.Key(), first.Key()}}}
	check(first.Key())
}

func TestSidebarScrollSurvivesRefresh(t *testing.T) {
	const height = 720
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1120, height)
	defer tt.Close()
	settleFrames(tt)
	host := a.activeHost.Peek()
	rows := make([]client.Session, 100)
	for i := range rows {
		id := fmt.Sprintf("side-%03d", i)
		rows[i] = client.Session{HostID: host, ID: id, Title: id, State: client.SessionIdle}
	}
	a.sessionsByH.Set(map[string][]client.Session{host: rows})
	settleFrames(tt)
	first, ok := tt.Find("side-000")
	if !ok {
		t.Fatal("missing first row")
	}
	tt.Scroll(first.Center(), 0, 480)
	settleFrames(tt)
	anchor, ok := tt.Find("side-020")
	if !ok || anchor.Y < 0 || anchor.Y+anchor.H > height {
		t.Fatalf("scroll did not bring side-020 into view: %v", anchor)
	}
	rows = slices.Clone(rows)
	rows[70].Title = "updated"
	a.sessionsByH.Set(map[string][]client.Session{host: rows})
	settleFrames(tt)
	if after, ok := tt.Find("side-020"); !ok || after.Y != anchor.Y {
		t.Fatalf("lost scroll %v -> %v", anchor, after)
	}
}

func TestSidebarPersistenceFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{SidebarStore: client.NewPrefsStore(path)})
	tt := newUITester(t, a.View, 1100, 750)
	defer tt.Close()
	settleFrames(tt)
	a.placeSession(a.activeKey.Peek(), "pinned")
	waitForUI(t, tt, time.Second, "failed save", func() bool { return a.sidebarWrite == nil })
	if len(a.sidebarPrefs.Peek().Pinned) > 0 {
		t.Fatal("failed write remained visible")
	}
}

func TestSidebarHistory(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{})
	initial := a.activeKey.Peek()
	other := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
	a.selectSession(other, false)
	a.sidebarBack = append(a.sidebarBack, sidebarRoute{key: client.SessionKey{HostID: "missing", SessionID: "missing"}})
	a.stepSidebar(&a.sidebarBack, &a.sidebarForward)
	if a.activeKey.Peek() != initial {
		t.Fatal("back failed")
	}
	a.stepSidebar(&a.sidebarForward, &a.sidebarBack)
	if a.activeKey.Peek() != other {
		t.Fatal("forward failed")
	}
}

func TestSidebarBackDoesNotRestorePhantomBootstrapDraftOrUnavailableProvider(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	initial := a.activeKey.Peek()
	if initial.SessionID == "" {
		t.Fatal("expected initial session on startup")
	}
	// Startup auto-selection must not push an unvisited pre-bootstrap draft onto sidebarBack.
	if len(a.sidebarBack) != 0 {
		t.Fatalf("expected empty sidebarBack after startup bootstrap, got %d entries", len(a.sidebarBack))
	}
	a.stepSidebar(&a.sidebarBack, &a.sidebarForward)
	if a.activeKey.Peek() != initial {
		t.Fatalf("pressing back on fresh app left initial session: got %+v want %+v", a.activeKey.Peek(), initial)
	}

	// Simulate a host where Claude Code is NOT installed (only Codex is available).
	hosts := slices.Clone(a.hosts.Peek())
	for i := range hosts {
		if hosts[i].ID == initial.HostID {
			hosts[i].Providers = []client.ProviderCapability{
				{Provider: client.ProviderClaude, Available: false},
				{Provider: client.ProviderCodex, Available: true, ModelCatalog: []client.ModelInfo{{ID: "gpt-5.4"}}},
			}
		}
	}
	a.hosts.Set(hosts)

	// Even if a real draft route saved an unavailable provider/model (e.g. before uninstall/disable),
	// stepping back to that draft must reconcile to an available provider instead of selecting claude-sonnet-4.6.
	a.sidebarBack = append(a.sidebarBack, sidebarRoute{
		key: client.SessionKey{HostID: initial.HostID},
		draft: &homeDraft{
			provider: string(client.ProviderClaude),
			model:    "claude-sonnet-4.6",
			text:     "草稿内容",
		},
	})
	a.stepSidebar(&a.sidebarBack, &a.sidebarForward)
	if a.draft.Peek() != "草稿内容" {
		t.Fatalf("expected draft text restored, got %q", a.draft.Peek())
	}
	if a.provider.Peek() != string(client.ProviderCodex) || a.model.Peek() != "gpt-5.4" {
		t.Fatalf("expected unavailable claude draft reconciled to codex/gpt-5.4, got %s/%s", a.provider.Peek(), a.model.Peek())
	}
}

func TestSidebarCopyLinkAndShortcut(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1100, 740)
	defer tt.Close()
	settleFrames(tt)
	key := a.activeKey.Peek()
	tt.Key(myui.Cmd, myui.KeyB)
	settleFrames(tt)
	tt.Key(myui.Cmd|myui.Shift, myui.KeyP)
	settleFrames(tt)
	if !slices.Contains(a.sidebarPrefs.Peek().Pinned, key) {
		t.Fatal("shortcut failed with hidden sidebar")
	}
	link := sessionLink(key, " 标题\n [测试] ")
	match := chatLink.FindStringSubmatch(link)
	if len(match) != 4 || unescapeChat.Replace(match[1]) != "标题 [测试]" || match[2] != key.SessionID || match[3] == "" {
		t.Fatal(link)
	}
}

func TestSidebarSnoozeExpiry(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1100, 740)
	defer tt.Close()
	settleFrames(tt)
	a.snooze(a.activeKey.Peek(), time.Now().Add(time.Hour))
	if len(a.sidebarPrefs.Peek().Snoozed) != 0 {
		t.Fatal("pending approval snoozed")
	}
	key := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
	a.snooze(key, time.Now().Add(100*time.Millisecond))
	tt.Frame()
	waitForUI(t, tt, time.Second, "wake snoozed session", func() bool { tt.Advance(30 * time.Millisecond); return len(a.sidebarPrefs.Peek().Snoozed) == 0 })
}

func TestSidebarOrganizeLevels(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		settleFrames(tt)
	}
	menu := func(label string) {
		t.Helper()
		click("侧边栏显示选项")
		click(label)
		tt.Key(0, myui.KeyEscape)
		tt.Advance(200 * time.Millisecond)
		settleFrames(tt)
	}
	menu("分组")
	// Default grouped mode is flat top-level projects without device tree wrapper.
	if !tt.HasText("项目") || !tt.HasText("Shoal") || !tt.HasText("edge-gateway") {
		t.Fatalf("expected default flat project grouping, got %v", tt.Texts())
	}
	if tt.HasExactText("设备") {
		t.Fatalf("unexpected legacy device heading in flat project grouping: %v", tt.Texts())
	}
	click("项目")
	tt.Advance(350 * time.Millisecond)
	if tt.HasText("edge-gateway") {
		t.Fatal("heading did not fold")
	}
	click("项目")
	tt.Advance(350 * time.Millisecond)
	menu("无")
	if !tt.HasText("会话") {
		t.Fatal("flat sessions mode expected")
	}
	menu("按项目")
	if !tt.HasText("项目") || !tt.HasText("edge-gateway") {
		t.Fatal("project grouping not restored")
	}
	menu("动态")
	menu("分组")
	if !tt.HasText("项目") {
		t.Fatal("lost project grouping after switching back from activity")
	}
	click("侧边栏显示选项")
	click("创建分区")
	tt.Type("更改")
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)
	if !tt.HasText("新建分区") {
		t.Fatal("escape failed")
	}
}

func TestSidebarFlatProjectGroupingStructure(t *testing.T) {
	now := time.Now()
	hosts := []client.Host{
		{ID: "mac", Name: "MacBook", Kind: client.HostLocal},
		{ID: "nas", Name: "HomeNAS", Kind: client.HostRemote},
	}
	workspaces := map[string][]client.Workspace{
		"mac": {
			{ID: "ws-a", HostID: "mac", Name: "Alpha"},
			{ID: "ws-empty", HostID: "mac", Name: "EmptyProj"},
		},
		"nas": {
			{ID: "ws-b", HostID: "nas", Name: "Beta"},
		},
	}
	sessions := map[string][]client.Session{
		"mac": {
			{HostID: "mac", ID: "s1", WorkspaceID: "ws-a", Title: "Mac Session", UpdatedAt: now},
		},
		"nas": {
			{HostID: "nas", ID: "s2", WorkspaceID: "ws-b", Title: "NAS Session", UpdatedAt: now.Add(-time.Minute)},
		},
	}

	p := client.DefaultSidebarPrefs()
	p.Recent = false
	p.ShowEmpty = true
	v := buildSidebar(hosts, workspaces, sessions, p, LangZH, now)
	if !v.multiHost || v.hostKinds["mac"] != client.HostLocal || v.hostKinds["nas"] != client.HostRemote {
		t.Fatalf("unexpected host metadata: multi=%v kinds=%+v", v.multiHost, v.hostKinds)
	}
	if len(v.groups) != 3 {
		t.Fatalf("expected 3 flat project groups, got %d: %+v", len(v.groups), v.groups)
	}
	if v.groups[0].key != (client.SidebarGroupKey{Host: "mac", Workspace: "ws-a"}) ||
		v.groups[1].key != (client.SidebarGroupKey{Host: "mac", Workspace: "ws-empty"}) ||
		v.groups[2].key != (client.SidebarGroupKey{Host: "nas", Workspace: "ws-b"}) {
		t.Fatalf("unexpected flat project groups: %+v", v.groups)
	}

	// SkipProject produces a single flat group.
	p.SkipProject = true
	vFlat := buildSidebar(hosts, workspaces, sessions, p, LangZH, now)
	if len(vFlat.groups) != 1 || vFlat.groups[0].key != (client.SidebarGroupKey{}) || len(vFlat.groups[0].sessions) != 2 {
		t.Fatalf("unexpected flat sessions group: %+v", vFlat.groups)
	}
}

func TestSidebarRevealMotion(t *testing.T) {
	for _, together := range []bool{true, false} {
		open := myui.NewSignal(true)
		tt := newUITester(t, func() {
			myui.Column().Style(s.Width(200)).Children(func() {
				sidebarHeading("项目", 2, open.Get, func() { open.Set(!open.Peek()) })
				animatedReveal(open.Get, together, func() { myui.Text("内容").Style(s.Height(100)) }, nil)
				myui.Text("下一组")
			})
		}, 300, 400)
		defer tt.Close()
		settleFrames(tt)
		y := func() float32 {
			r, ok := tt.Find("下一组")
			if !ok {
				t.Fatal("missing adjacent row")
			}
			return r.Y
		}
		full := y()
		open.Set(false)
		tt.Frame()
		if frame1 := y(); frame1 < full-20 {
			t.Fatalf("collapse flickered on frame 1 (together=%v full=%v frame1=%v)", together, full, frame1)
		}
		tt.Advance(155 * time.Millisecond)
		mid := y()
		if !tt.HasText("2") || mid >= full {
			t.Fatalf("closing together=%v full=%v mid=%v", together, full, mid)
		}
		open.Set(true)
		tt.Frame()
		tt.Advance(400 * time.Millisecond)
		if y() != full || tt.HasText("2") {
			t.Fatal("reverse")
		}
		open.Set(false)
		tt.Frame()
		tt.Advance(400 * time.Millisecond)
		if y() >= mid || tt.HasText("内容") {
			t.Fatalf("closed=%v mid=%v", y(), mid)
		}
	}
}

func TestActivitySettingsAndBehavior(t *testing.T) {
	dir := t.TempDir()
	store := client.NewPrefsStore(dir)
	// Device settings exclude the Engine archive policy.
	if err := os.WriteFile(filepath.Join(dir, "prefs.json"), []byte(`{"sidebar":{"recent":true,"archiveAfterDays":-3}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded := store.LoadSidebar()
	if !loaded.Recent || !loaded.WorkingShelf || loaded.ArchiveAfterDays != 0 {
		t.Fatalf("device sidebar defaults = %+v", loaded)
	}

	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH, SidebarStore: store})
	tt := newUITester(t, a.View, 1280, 820)
	defer tt.Close()
	settleFrames(tt)

	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q: %v", label, err)
		}
		settleFrames(tt)
	}

	// 1. Open Activity settings from the sidebar "..." menu.
	click("侧边栏显示选项")
	click("动态设置…")
	if !a.settingsOpen.Peek() || a.settingsSection.Peek() != settingsSecActivity {
		t.Fatalf("expected Activity settings open, got open=%v sec=%d", a.settingsOpen.Peek(), a.settingsSection.Peek())
	}
	for _, want := range []string{"动态侧边栏", "将进行中的会话收进“进行中”", "休眠", "归档闲置会话", "从不"} {
		if !tt.HasText(want) {
			t.Fatalf("missing Activity settings text %q", want)
		}
	}

	// 2. Select "7 天后" in auto-archive dropdown and verify persistence.
	click("归档闲置会话")
	click("7 天后")
	if got := a.sidebarPrefs.Peek().ArchiveAfterDays; got != 7 {
		t.Fatalf("ArchiveAfterDays = %d, want 7", got)
	}

	// 3. Toggle WorkingShelf off and back on via Settings switch.
	click("将进行中的会话收进“进行中”")
	if a.sidebarPrefs.Peek().WorkingShelf {
		t.Fatal("expected WorkingShelf false after switch toggle")
	}
	click("将进行中的会话收进“进行中”")
	if !a.sidebarPrefs.Peek().WorkingShelf {
		t.Fatal("expected WorkingShelf true after second toggle")
	}

	// 4. Toggle Activity sidebar master switch off -> sub-controls disabled; toggle back on.
	click("动态侧边栏")
	if a.sidebarPrefs.Peek().Recent {
		t.Fatal("expected Recent false after master switch toggle")
	}
	click("动态侧边栏")
	if !a.sidebarPrefs.Peek().Recent {
		t.Fatal("expected Recent true after re-enabling master switch")
	}
	a.flushSidebar()
	persisted := client.NewPrefsStore(dir).LoadSidebar()
	if !persisted.Recent || !persisted.WorkingShelf || persisted.ArchiveAfterDays != 0 || a.sidebarPrefs.Peek().ArchiveAfterDays != 7 {
		t.Fatalf("persisted activity prefs = %+v", persisted)
	}

	// 5. Working shelf folds running / waiting_subagents sessions while keeping approval / error at top.
	a.settingsOpen.Set(false)
	settleFrames(tt)
	now := time.Now()
	host := "local-mac"
	sessions := []client.Session{
		{ID: "s-run", HostID: host, WorkspaceID: "ws-shoal", Title: "正在运行会话", State: client.SessionRunning, UpdatedAt: now},
		{ID: "s-wait-sub", HostID: host, WorkspaceID: "ws-shoal", Title: "等待子代理会话", State: client.SessionWaitingSubagents, UpdatedAt: now.Add(-time.Minute)},
		{ID: "s-apr", HostID: host, WorkspaceID: "ws-shoal", Title: "待审批会话", State: client.SessionWaitingApproval, UpdatedAt: now.Add(-2 * time.Minute)},
		{ID: "s-err", HostID: host, WorkspaceID: "ws-shoal", Title: "出错会话", State: client.SessionError, UpdatedAt: now.Add(-3 * time.Minute)},
		{ID: "s-old-idle", HostID: host, WorkspaceID: "ws-shoal", Title: "十天前闲置", State: client.SessionIdle, UpdatedAt: now.Add(-10 * 24 * time.Hour)},
		{ID: "s-old-pinned", HostID: host, WorkspaceID: "ws-shoal", Title: "十天前置顶", State: client.SessionIdle, UpdatedAt: now.Add(-10 * 24 * time.Hour)},
		{ID: "s-old-open", HostID: host, WorkspaceID: "ws-shoal", Title: "十天前当前打开", State: client.SessionIdle, UpdatedAt: now.Add(-10 * 24 * time.Hour)},
		{ID: "s-old-snoozed", HostID: host, WorkspaceID: "ws-shoal", Title: "十天前休眠", State: client.SessionIdle, UpdatedAt: now.Add(-10 * 24 * time.Hour)},
		{ID: "s-fresh-idle", HostID: host, WorkspaceID: "ws-shoal", Title: "两天前闲置", State: client.SessionIdle, UpdatedAt: now.Add(-2 * 24 * time.Hour)},
	}
	a.sessionsByH.Set(map[string][]client.Session{host: sessions})
	a.activeKey.Set(client.SessionKey{HostID: host, SessionID: "s-old-open"})
	a.setActiveSession(sessions[6])
	p := a.sidebarPrefs.Peek()
	p.Pinned = []client.SessionKey{{HostID: host, SessionID: "s-old-pinned"}}
	p.Snoozed = []client.SidebarSnooze{{Key: client.SessionKey{HostID: host, SessionID: "s-old-snoozed"}, Until: now.Add(time.Hour)}}
	a.saveSidebar(p)
	settleFrames(tt)

	// Running + waiting_subagents are folded under "进行中"; approval + error remain visible at top.
	if !tt.HasText("进行中") || tt.HasText("正在运行会话") || tt.HasText("等待子代理会话") {
		t.Fatal("expected running and waiting_subagents sessions folded into 进行中 shelf")
	}
	if !tt.HasText("待审批会话") || !tt.HasText("出错会话") {
		t.Fatal("expected approval and error sessions visible at top of Activity feed")
	}
	// Expand "进行中" shelf to reveal folded working sessions.
	click("进行中")
	tt.Advance(350 * time.Millisecond)
	if !tt.HasText("正在运行会话") || !tt.HasText("等待子代理会话") {
		t.Fatal("expanding 进行中 shelf did not show working sessions")
	}
	// Disabling WorkingShelf moves working sessions back to main Activity list.
	p = a.sidebarPrefs.Peek()
	p.WorkingShelf = false
	a.saveSidebar(p)
	settleFrames(tt)
	if tt.HasText("进行中") || !tt.HasText("正在运行会话") {
		t.Fatal("disabling WorkingShelf should unfold working sessions into main list")
	}

	// 6. Auto-archive sweep archives ONLY s-old-idle; pinned/open/snoozed/working/needs-you/fresh stay.
	if !a.sweepAutoArchive(now) {
		t.Fatal("expected sweepAutoArchive to archive s-old-idle")
	}
	archived := a.sidebarPrefs.Peek().Archived
	wantKey := client.SessionKey{HostID: host, SessionID: "s-old-idle"}
	if len(archived) != 1 || archived[0] != wantKey {
		t.Fatalf("archived = %+v, want [%+v]", archived, wantKey)
	}
	// Unarchiving s-old-idle records unarchive grace timestamp so immediate re-sweep does not re-archive it.
	a.placeSession(wantKey, "")
	if a.sweepAutoArchive(now) {
		t.Fatal("recently unarchived session was immediately re-archived")
	}
	// Disconnected remote hosts must not have their Unarchived grace entries pruned during sweeps.
	offlineKey := client.SessionKey{HostID: "offline-remote", SessionID: "s-remote-old"}
	p = a.sidebarPrefs.Peek()
	p.Unarchived = append(slices.Clone(p.Unarchived), client.SidebarUnarchived{Key: offlineKey, At: now})
	a.saveSidebar(p)
	a.hosts.Set(append(slices.Clone(a.hosts.Peek()), client.Host{ID: "offline-remote", Name: "Offline", ConnState: client.ConnOffline}))
	a.sweepAutoArchive(now)
	if !slices.ContainsFunc(a.sidebarPrefs.Peek().Unarchived, func(u client.SidebarUnarchived) bool { return u.Key == offlineKey }) {
		t.Fatalf("offline host Unarchived grace entry was pruned: %+v", a.sidebarPrefs.Peek().Unarchived)
	}

	// Errored session cannot be snoozed while it requires user attention.
	a.snooze(client.SessionKey{HostID: host, SessionID: "s-err"}, now.Add(time.Hour))
	if slices.ContainsFunc(a.sidebarPrefs.Peek().Snoozed, func(s client.SidebarSnooze) bool { return s.Key.SessionID == "s-err" }) {
		t.Fatalf("errored session should not be snoozable: %+v", a.sidebarPrefs.Peek().Snoozed)
	}

	// 7. Snoozed session wakes early when entering waiting_approval or error.
	snoozedKey := client.SessionKey{HostID: host, SessionID: "s-old-snoozed"}
	a.applyEvent(client.Event{
		Kind:      client.EventSessionUpdated,
		HostID:    host,
		SessionID: "s-old-snoozed",
		Session: &client.Session{
			ID:        "s-old-snoozed",
			HostID:    host,
			State:     client.SessionWaitingApproval,
			UpdatedAt: now,
		},
	})
	if len(a.sidebarPrefs.Peek().Snoozed) != 0 {
		t.Fatalf("snoozed session did not wake early on approval: %+v", a.sidebarPrefs.Peek().Snoozed)
	}
	// Child subagent entering approval also wakes snoozed parent early.
	a.snooze(snoozedKey, now.Add(time.Hour))
	if len(a.sidebarPrefs.Peek().Snoozed) != 1 {
		t.Fatalf("expected idle session to snooze, got %+v", a.sidebarPrefs.Peek().Snoozed)
	}
	a.applyEvent(client.Event{
		Kind:      client.EventSessionUpdated,
		HostID:    host,
		SessionID: "child-1",
		Session: &client.Session{
			ID:              "child-1",
			HostID:          host,
			ParentSessionID: "s-old-snoozed",
			State:           client.SessionWaitingApproval,
			UpdatedAt:       now,
		},
	})
	if len(a.sidebarPrefs.Peek().Snoozed) != 0 {
		t.Fatalf("snoozed parent did not wake early when child needed approval: %+v", a.sidebarPrefs.Peek().Snoozed)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestSidebarAgentStatusReplacesTrailingTime(t *testing.T) {
	// Verify status priority matches Zeron (approval/childApproval > error > working/subagents > idle).
	if got := sidebarRowStatus(client.Session{State: client.SessionRunning}, 1, true); got != client.SessionWaitingApproval {
		t.Fatalf("child approval should take precedence over running, got %q", got)
	}
	if got := sidebarRowStatus(client.Session{State: client.SessionError}, 0, false); got != client.SessionError {
		t.Fatalf("error state = %q, want %q", got, client.SessionError)
	}
	if got := sidebarRowStatus(client.Session{State: client.SessionWaitingSubagents}, 0, false); got != client.SessionWaitingSubagents {
		t.Fatalf("waiting subagents state = %q, want %q", got, client.SessionWaitingSubagents)
	}
	if got := sidebarRowStatus(client.Session{State: client.SessionIdle}, 2, false); got != client.SessionRunning {
		t.Fatalf("active subagents should show running status, got %q", got)
	}
	if got := sidebarRowStatus(client.Session{State: client.SessionIdle}, 0, false); got != client.SessionIdle {
		t.Fatalf("idle state = %q, want %q", got, client.SessionIdle)
	}

	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	now := time.Now()
	host := "local-mac"
	p := a.sidebarPrefs.Peek()
	p.WorkingShelf = false // keep running row visible directly in main Activity feed
	a.saveSidebar(p)
	a.sessionsByH.Set(map[string][]client.Session{
		host: {
			{ID: "st-run", HostID: host, WorkspaceID: "ws-shoal", Title: "运行测试", State: client.SessionRunning, UpdatedAt: now.Add(-21*time.Minute - 30*time.Second)},
			{ID: "st-apr", HostID: host, WorkspaceID: "ws-shoal", Title: "审批测试", State: client.SessionWaitingApproval, UpdatedAt: now.Add(-25*time.Minute - 30*time.Second)},
			{ID: "st-err", HostID: host, WorkspaceID: "ws-shoal", Title: "失败测试", State: client.SessionError, UpdatedAt: now.Add(-31*time.Minute - 30*time.Second)},
			{ID: "st-idle", HostID: host, WorkspaceID: "ws-shoal", Title: "空闲测试", State: client.SessionIdle, UpdatedAt: now.Add(-45*time.Minute - 30*time.Second)},
		},
	})
	settleFrames(tt)

	// Active/approval/error rows render Zeron trailing status icons instead of elapsed labels; idle row keeps elapsed label.
	for _, hiddenTime := range []string{"21分", "25分", "31分"} {
		if tt.HasText(hiddenTime) {
			t.Fatalf("expected active/attention row to show trailing status icon instead of %q", hiddenTime)
		}
	}
	if !tt.HasText("45分") {
		t.Fatal("expected idle row to keep trailing elapsed time")
	}
	// Verify live relative elapsed formatting across buckets.
	for _, tc := range []struct {
		age  time.Duration
		lang Lang
		want string
	}{
		{20 * time.Second, LangZH, "刚刚"},
		{20 * time.Second, LangEN, "now"},
		{5 * time.Minute, LangZH, "5分"},
		{5 * time.Minute, LangEN, "5m"},
		{2 * time.Hour, LangZH, "2时"},
		{2 * time.Hour, LangEN, "2h"},
		{72 * time.Hour, LangZH, "3天"},
		{72 * time.Hour, LangEN, "3d"},
	} {
		if got := formatSessionElapsed(client.Session{UpdatedAt: now.Add(-tc.age)}, now, tc.lang); got != tc.want {
			t.Fatalf("formatSessionElapsed(%v, %d) = %q, want %q", tc.age, tc.lang, got, tc.want)
		}
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestSidebarErrorBadgeClearsOnViewAndSurvivesOtherSessionActivity(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	clearMockDrafts(mock)
	a := NewApp(mock, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	host := "local-mac"
	sessions := mock.Sessions(host, "")
	if len(sessions) < 2 {
		t.Fatalf("expected at least 2 mock sessions, got %d", len(sessions))
	}
	sessA := sessions[1]
	sessB := sessions[0]
	a.selectSession(sessB.Key(), false)
	settleFrames(tt)

	// 1. Session A fails in the background -> sidebar shows red error icon instead of elapsed time.
	now := time.Now()
	failedA := sessA
	failedA.State = client.SessionError
	failedA.ErrorSeq = 11
	failedA.ErrorMessage = "boom"
	failedA.UpdatedAt = now.Add(-31*time.Minute - 30*time.Second)

	idleB := sessB
	idleB.State = client.SessionIdle
	idleB.UpdatedAt = now.Add(-45*time.Minute - 30*time.Second)

	a.sessionsByH.Set(map[string][]client.Session{host: {idleB, failedA}})
	settleFrames(tt)
	if tt.HasText("31分") {
		t.Fatalf("expected background failed session A to display error badge instead of elapsed time")
	}

	// 2. Updating/refreshing session B does NOT clear session A's unseen error badge.
	idleB.UpdatedAt = now
	a.sessionsByH.Set(map[string][]client.Session{
		host: {
			a.normalizeVisibleSessionError(idleB),
			a.normalizeVisibleSessionError(failedA),
		},
	})
	settleFrames(tt)
	if tt.HasText("31分") {
		t.Fatalf("expected other-session activity to preserve unseen error badge on session A")
	}

	// 3. Clicking/opening session A acknowledges the error immediately without needing a retry.
	selectSessionAndWait(t, tt, a, sessA.Key(), false)
	if !tt.HasText("31分") {
		t.Fatalf("expected viewing failed session A to clear its error badge and restore elapsed time; texts=%q", tt.Texts())
	}

	// 4. Switching back to session B keeps the acknowledged error cleared.
	selectSessionAndWait(t, tt, a, sessB.Key(), false)
	a.sessionsByH.Set(map[string][]client.Session{
		host: {
			a.normalizeVisibleSessionError(idleB),
			a.normalizeVisibleSessionError(failedA),
		},
	})
	settleFrames(tt)
	if !tt.HasText("31分") {
		t.Fatalf("expected acknowledged error on session A to stay cleared after switching away")
	}

	// 5. A new failure (higher ErrorSeq) on session A while viewing session B shows the badge again.
	failedA.ErrorSeq = 19
	a.sessionsByH.Set(map[string][]client.Session{
		host: {
			a.normalizeVisibleSessionError(idleB),
			a.normalizeVisibleSessionError(failedA),
		},
	})
	settleFrames(tt)
	if tt.HasText("31分") {
		t.Fatalf("expected new background failure on session A to show error badge again")
	}
}

func TestBackFromSettingsAcknowledgesSessionFailure(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{})
	sess := a.activeSess.Peek()
	a.visitSettings(settingsSecProviders)
	sess.State = client.SessionError
	sess.ErrorSeq = 42
	a.setActiveSession(sess)
	a.sessionsByH.Set(map[string][]client.Session{sess.HostID: {sess}})
	a.stepSidebar(&a.sidebarBack, &a.sidebarForward)
	if a.settingsOpen.Peek() || a.activeSess.Peek().State != client.SessionIdle || a.normalizeVisibleSessionError(sess).State != client.SessionIdle {
		t.Fatal("back did not acknowledge the visible failure")
	}
}

func TestSidebarRevealOnMentionAndNavigation(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	// Pick an idle non-active top-level session on a remote host (e.g. "WSS 证书轮换与断线补齐").
	activeBefore := a.activeKey.Peek()
	var target client.Session
	for _, h := range a.hosts.Peek() {
		if h.ID == activeBefore.HostID {
			continue
		}
		for _, sess := range a.sessionsByH.Peek()[h.ID] {
			if sess.ParentSessionID == "" && sess.State == client.SessionIdle && sess.WorkspaceID != "" {
				target = sess
				break
			}
		}
		if target.ID != "" {
			break
		}
	}
	if target.ID == "" {
		t.Fatal("missing idle remote session in mock client")
	}

	// 1. Archive target and ensure "已归档" shelf is collapsed; target row should be hidden in sidebar.
	a.placeSession(target.Key(), "archived")
	settleFrames(tt)
	if tt.HasText(target.Title) {
		t.Fatalf("expected archived target %q to be hidden while shelf is collapsed", target.Title)
	}

	// Inject a user message containing a clickable shoal-chat mention chip pointing to target.
	chipLabel := "引用归档会话"
	msgRow := newTranscriptRow(client.Item{
		ID:       "mention-archived-row",
		Kind:     client.ItemUserMessage,
		Markdown: sessionLink(target.Key(), chipLabel) + " 现在再看看?",
	})
	a.setTranscriptRows(append(slices.Clone(a.rows.Peek()), msgRow))
	settleFrames(tt)

	if err := tt.Click(chipLabel); err != nil {
		t.Fatalf("click mention chip: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "mention target selected", func() bool {
		return a.activeKey.Peek() == target.Key()
	})
	tt.Advance(350 * time.Millisecond)
	settleFrames(tt)

	if a.activeKey.Peek() != target.Key() {
		t.Fatalf("activeKey = %+v, want %+v", a.activeKey.Peek(), target.Key())
	}
	if !slices.Contains(a.sidebarPrefs.Peek().OpenShelves, "archived") {
		t.Fatalf("expected archived shelf to auto-open, got OpenShelves=%v", a.sidebarPrefs.Peek().OpenShelves)
	}
	if !tt.HasText(target.Title) {
		t.Fatalf("expected archived target %q to become visible in sidebar after clicking mention", target.Title)
	}

	// 2. Non-Activity mode with ShowArchived=false and collapsed archived shelf -> enables ShowArchived and opens shelf.
	selectSessionAndWait(t, tt, a, activeBefore, false)
	p := a.sidebarPrefs.Peek()
	p.Recent = false
	p.ShowArchived = false
	p.OpenShelves = nil
	a.saveSidebar(p)
	tt.Advance(350 * time.Millisecond)
	settleFrames(tt)
	if tt.HasText(target.Title) {
		t.Fatalf("expected target %q hidden when ShowArchived=false", target.Title)
	}
	a.openAndRevealSession(target.Key(), false)
	waitForUI(t, tt, 2*time.Second, "reveal archived target", func() bool {
		return a.activeKey.Peek() == target.Key()
	})
	tt.Advance(350 * time.Millisecond)
	settleFrames(tt)
	p = a.sidebarPrefs.Peek()
	if !p.ShowArchived || !slices.Contains(p.OpenShelves, "archived") {
		t.Fatalf("expected ShowArchived=true and archived shelf open, got %+v", p)
	}
	if !tt.HasText(target.Title) {
		t.Fatalf("expected target %q visible in non-Activity archived shelf", target.Title)
	}

	// 3. Snoozed session with collapsed "已休眠" shelf -> auto-opens "sleep" shelf.
	selectSessionAndWait(t, tt, a, activeBefore, false)
	a.placeSession(target.Key(), "")
	a.snooze(target.Key(), time.Now().Add(time.Hour))
	p = a.sidebarPrefs.Peek()
	p.Recent = true
	p.OpenShelves = nil
	a.saveSidebar(p)
	tt.Advance(350 * time.Millisecond)
	settleFrames(tt)
	if tt.HasText(target.Title) {
		t.Fatalf("expected snoozed target %q hidden while sleep shelf is collapsed", target.Title)
	}
	a.openAndRevealSession(target.Key(), false)
	waitForUI(t, tt, 2*time.Second, "reveal snoozed target", func() bool {
		return a.activeKey.Peek() == target.Key()
	})
	tt.Advance(350 * time.Millisecond)
	settleFrames(tt)
	if !slices.Contains(a.sidebarPrefs.Peek().OpenShelves, "sleep") {
		t.Fatalf("expected sleep shelf to auto-open, got OpenShelves=%v", a.sidebarPrefs.Peek().OpenShelves)
	}
	if !tt.HasText(target.Title) {
		t.Fatalf("expected snoozed target %q visible after reveal", target.Title)
	}

	// 4. Grouped mode (flat projects): folded heading + folded project + mismatched project filter -> clears filter and unfolds all ancestors.
	selectSessionAndWait(t, tt, a, activeBefore, false)
	a.snooze(target.Key(), time.Time{})
	p = a.sidebarPrefs.Peek()
	p.Recent = false
	p.SkipProject = false
	p.ShowFilter = true
	p.Filter = client.SidebarGroupKey{Host: "local-mac", Workspace: "ws-shoal"}
	p.Folded = []client.SidebarGroupKey{
		{Section: "heading:projects"},
		{Host: target.HostID, Workspace: target.WorkspaceID},
	}
	a.saveSidebar(p)
	tt.Advance(350 * time.Millisecond)
	settleFrames(tt)
	if tt.HasText(target.Title) {
		t.Fatalf("expected filtered/folded target %q to be hidden", target.Title)
	}
	a.openAndRevealSession(target.Key(), false)
	waitForUI(t, tt, 2*time.Second, "reveal grouped target", func() bool {
		return a.activeKey.Peek() == target.Key()
	})
	tt.Advance(350 * time.Millisecond)
	settleFrames(tt)
	p = a.sidebarPrefs.Peek()
	if p.Filter != (client.SidebarGroupKey{}) {
		t.Fatalf("expected mismatched project filter to be cleared, got %+v", p.Filter)
	}
	if len(p.Folded) != 0 {
		t.Fatalf("expected all ancestor fold keys to be unfolded, remaining Folded=%+v", p.Folded)
	}
	if !tt.HasText(target.Title) {
		t.Fatalf("expected grouped target %q visible after reveal", target.Title)
	}

	// 5. Folded custom section and folded pinned group -> unfolds them.
	selectSessionAndWait(t, tt, a, activeBefore, false)
	p = a.sidebarPrefs.Peek()
	p.ShowFilter = false
	p.Sections = []client.SidebarSection{{Name: "评审", Sessions: []client.SessionKey{target.Key()}}}
	p.Folded = []client.SidebarGroupKey{{Section: "custom:评审"}}
	a.saveSidebar(p)
	tt.Advance(350 * time.Millisecond)
	settleFrames(tt)
	if tt.HasText(target.Title) {
		t.Fatalf("expected custom-section target %q hidden while folded", target.Title)
	}
	a.openAndRevealSession(target.Key(), false)
	waitForUI(t, tt, 2*time.Second, "reveal custom-section target", func() bool {
		return a.activeKey.Peek() == target.Key()
	})
	tt.Advance(350 * time.Millisecond)
	settleFrames(tt)
	if slices.Contains(a.sidebarPrefs.Peek().Folded, client.SidebarGroupKey{Section: "custom:评审"}) {
		t.Fatalf("expected custom section to unfold, Folded=%+v", a.sidebarPrefs.Peek().Folded)
	}
	if !tt.HasText(target.Title) {
		t.Fatalf("expected custom-section target %q visible after reveal", target.Title)
	}

	// 6. Working shelf in Activity mode: collapsed "进行中" shelf -> auto-opens "working" shelf.
	selectSessionAndWait(t, tt, a, activeBefore, false)
	byHost := make(map[string][]client.Session, len(a.sessionsByH.Peek()))
	for hID, list := range a.sessionsByH.Peek() {
		cloned := slices.Clone(list)
		if hID == target.HostID {
			for i := range cloned {
				if cloned[i].ID == target.ID {
					cloned[i].State = client.SessionRunning
				}
			}
		}
		byHost[hID] = cloned
	}
	a.sessionsByH.Set(byHost)
	p = a.sidebarPrefs.Peek()
	p.Recent = true
	p.WorkingShelf = true
	p.ShowFilter = false
	p.Sections = nil
	p.Folded = nil
	p.OpenShelves = nil
	a.saveSidebar(p)
	tt.Advance(350 * time.Millisecond)
	settleFrames(tt)
	if tt.HasText(target.Title) {
		t.Fatalf("expected working target %q hidden while working shelf is collapsed", target.Title)
	}
	a.openAndRevealSession(target.Key(), false)
	waitForUI(t, tt, 2*time.Second, "reveal working target", func() bool {
		return a.activeKey.Peek() == target.Key()
	})
	tt.Advance(350 * time.Millisecond)
	settleFrames(tt)
	if !slices.Contains(a.sidebarPrefs.Peek().OpenShelves, "working") {
		t.Fatalf("expected working shelf to auto-open, got OpenShelves=%v", a.sidebarPrefs.Peek().OpenShelves)
	}
	if !tt.HasText(target.Title) {
		t.Fatalf("expected working target %q visible after reveal", target.Title)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

type renameMockClient struct {
	client.Client
	mu      sync.Mutex
	renames []struct {
		key   client.SessionKey
		title string
	}
}

func (c *renameMockClient) RenameSession(_ context.Context, key client.SessionKey, title string) error {
	c.mu.Lock()
	c.renames = append(c.renames, struct {
		key   client.SessionKey
		title string
	}{key: key, title: title})
	c.mu.Unlock()
	return nil
}

func (c *renameMockClient) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.renames)
}

func (c *renameMockClient) last() (client.SessionKey, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := len(c.renames)
	if n == 0 {
		return client.SessionKey{}, ""
	}
	return c.renames[n-1].key, c.renames[n-1].title
}

func TestSidebarInlineSessionRename(t *testing.T) {
	mc := &renameMockClient{Client: client.NewMockClient(client.MockOptions{})}
	a := NewApp(mc, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	const title = "Codex 流式输出与取消验证"
	rowLabel := title + " · codex · 空闲"
	var targetKey client.SessionKey
	for _, h := range a.hosts.Peek() {
		for _, sess := range a.sessionsByH.Peek()[h.ID] {
			if sess.Title == title {
				targetKey = sess.Key()
				break
			}
		}
	}
	if targetKey.SessionID == "" {
		t.Fatal("missing target session")
	}

	// 1. Right-click -> 重命名 opens inline editor (no modal dialog with 保存/取消 buttons).
	if err := tt.RightClick(rowLabel); err != nil {
		t.Fatalf("right-click session: %v", err)
	}
	settleFrames(tt)
	if err := tt.Click("重命名"); err != nil {
		t.Fatalf("click rename: %v", err)
	}
	settleFrames(tt)
	if a.sessionRenaming.Peek() != targetKey {
		t.Fatalf("sessionRenaming = %+v, want %+v", a.sessionRenaming.Peek(), targetKey)
	}
	if tt.HasText("重命名会话") {
		t.Fatal("expected inline rename without modal dialog")
	}

	// 2. Typing across a background directory refresh preserves draft and Enter commits.
	tt.Type("行内新")
	a.sessionsByH.Set(a.sessionsByH.Peek())
	settleFrames(tt)
	tt.Type("标题")
	tt.Key(0, myui.KeyEnter)
	waitForUI(t, tt, time.Second, "rename commit", func() bool { return mc.count() == 1 })
	if gotKey, gotTitle := mc.last(); gotKey != targetKey || gotTitle != "行内新标题" {
		t.Fatalf("rename = (%+v, %q), want (%+v, %q)", gotKey, gotTitle, targetKey, "行内新标题")
	}
	if a.sessionRenaming.Peek() != (client.SessionKey{}) {
		t.Fatalf("expected sessionRenaming cleared after Enter, got %+v", a.sessionRenaming.Peek())
	}

	// 3. Escape cancels without calling RenameSession.
	a.startSessionRename(targetKey, title)
	settleFrames(tt)
	tt.Type("不保存")
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)
	if a.sessionRenaming.Peek() != (client.SessionKey{}) {
		t.Fatalf("expected sessionRenaming cleared after Escape, got %+v", a.sessionRenaming.Peek())
	}
	if mc.count() != 1 {
		t.Fatalf("escape should not rename, got count=%d", mc.count())
	}

	// 4. Blur commits the inline rename.
	a.startSessionRename(targetKey, title)
	settleFrames(tt)
	tt.Type("失焦提交")
	if err := tt.Click("搜索"); err != nil {
		t.Fatalf("click outside to blur: %v", err)
	}
	waitForUI(t, tt, time.Second, "blur rename commit", func() bool { return mc.count() == 2 })
	if _, gotTitle := mc.last(); gotTitle != "失焦提交" {
		t.Fatalf("blur rename title = %q, want %q", gotTitle, "失焦提交")
	}
	// Close palette opened by clicking "搜索".
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)

	// 5. Double-clicking the session row opens inline rename on PointerRelease and commits on Enter.
	rowRect, ok := tt.Find(rowLabel)
	if !ok {
		t.Fatalf("missing session row %q for double-click", rowLabel)
	}
	tt.ClickCount(rowRect.Center(), 1)
	tt.ClickCount(rowRect.Center(), 2)
	settleFrames(tt)
	if a.sessionRenaming.Peek() != targetKey {
		t.Fatalf("double-click did not enter inline rename, got %+v", a.sessionRenaming.Peek())
	}
	tt.Type("双击标题")
	tt.Key(0, myui.KeyEnter)
	waitForUI(t, tt, time.Second, "double-click rename commit", func() bool { return mc.count() == 3 })
	if _, gotTitle := mc.last(); gotTitle != "双击标题" {
		t.Fatalf("double-click rename title = %q, want %q", gotTitle, "双击标题")
	}

	// 6. Hiding the sidebar clears active inline rename so reopening does not resurrect it.
	a.startSessionRename(targetKey, title)
	settleFrames(tt)
	a.sidebarOpen.Set(false)
	settleFrames(tt)
	if a.sessionRenaming.Peek() != (client.SessionKey{}) {
		t.Fatalf("hiding sidebar left stale sessionRenaming: %+v", a.sessionRenaming.Peek())
	}
	a.sidebarOpen.Set(true)
	settleFrames(tt)

	// 7. Expired snooze entry in Activity mode must not erase hidden section membership on returnSessionToMain.
	p := a.sidebarPrefs.Peek()
	p.Recent = true
	p.Sections = []client.SidebarSection{{Name: "保留分区", Sessions: []client.SessionKey{targetKey}}}
	p.Snoozed = []client.SidebarSnooze{{Key: targetKey, Until: time.Now().Add(-time.Minute)}}
	a.saveSidebar(p)
	a.returnSessionToMain(targetKey)
	if !inSidebarSection(a.sidebarPrefs.Peek(), targetKey) {
		t.Fatal("expired snooze entry caused returnSessionToMain to strip hidden custom section in Activity mode")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestHistoryRestoresDraftSettingsAndBranches(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1100, 740)
	defer tt.Close()
	settleFrames(tt)
	first := a.activeKey.Peek()
	a.createSession(first.HostID, "", false)
	a.draft.Set("待发送的消息")
	a.visitSettings(settingsSecActivity)
	a.visitSettings(settingsSecAppearance)
	settleFrames(tt)
	back := func() { tt.Key(myui.Cmd, myui.KeyBracketLeft); settleFrames(tt) }
	back()
	if !a.settingsOpen.Peek() || a.settingsSection.Peek() != settingsSecActivity {
		t.Fatal("settings history")
	}
	back()
	if a.settingsOpen.Peek() || a.draft.Peek() != "待发送的消息" {
		t.Fatal("draft lost")
	}
	back()
	waitForUI(t, tt, 2*time.Second, "session restored via Back", func() bool {
		return a.activeKey.Peek() == first
	})
	settleFrames(tt)
	if err := tt.Click("前进"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	if a.draft.Peek() != "待发送的消息" {
		t.Fatal("forward lost draft")
	}
	selectSessionAndWait(t, tt, a, first, false)
	if len(a.sidebarForward) != 0 {
		t.Fatal("forward branch retained")
	}
}

func TestHistorySkipsDuplicateAndRestoresDraftShortcut(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1100, 740)
	defer tt.Close()
	settleFrames(tt)
	first := a.activeKey.Peek()
	a.createSession(first.HostID, "", false)
	a.draft.Set("第一份草稿")
	// The host keeps one new-session draft, so entering it again shows the same text.
	a.createSession(first.HostID, "", false)
	if a.draft.Peek() != "第一份草稿" {
		t.Fatalf("re-entering the draft lost its text: %q", a.draft.Peek())
	}
	a.draft.Set("第二份草稿")
	tt.Key(myui.Cmd, myui.KeyComma)
	settleFrames(tt)
	if !a.settingsOpen.Peek() {
		t.Fatal("settings shortcut")
	}
	back := func() { tt.Key(myui.Cmd, myui.KeyBracketLeft); settleFrames(tt) }
	back()
	if a.settingsOpen.Peek() || a.draft.Peek() != "第二份草稿" {
		t.Fatal("settings history lost draft")
	}
	a.sidebarBack = append(a.sidebarBack, a.currentRoute())
	back()
	waitForUI(t, tt, 2*time.Second, "session behind duplicate draft", func() bool {
		return a.activeKey.Peek() == first
	})
	settleFrames(tt)
	a.createSession(first.HostID, "", false)
	if a.draft.Peek() != "第二份草稿" {
		t.Fatalf("draft not restored after leaving settings history: %q", a.draft.Peek())
	}
	a.locationMenuOpen.Set(true)
	back()
	waitForUI(t, tt, 2*time.Second, "session restored without draft location picker", func() bool {
		return a.activeKey.Peek() == first
	})
	if a.locationMenuOpen.Peek() {
		t.Fatal("session restored with draft location picker")
	}
}

func TestNewSessionDraftRestoredOnReenter(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)
	first := a.activeKey.Peek()
	a.createSession(first.HostID, "", false)
	a.draft.Set("未发送的内容")
	a.compose.files.Set([]protocol.Attachment{{Name: "notes.txt", MIME: protocol.FileMIME, Data: []byte("notes")}})
	a.compose.chats.Set([]chatMention{{key: client.SessionKey{HostID: first.HostID, SessionID: "sess-codex-stream"}, token: "@Codex"}})
	a.provider.Set(string(client.ProviderCodex))
	a.model.Set("gpt-5.4-mini")
	a.permission.Set(string(client.PermWorkspaceWrite))
	a.reasoningEffort.Set(1)
	selectSessionAndWait(t, tt, a, first, false)
	if a.draft.Peek() != "" || len(a.compose.files.Peek()) != 0 || len(a.compose.chats.Peek()) != 0 {
		t.Fatal("leaving the draft left it in the session's composer")
	}
	a.createSession(first.HostID, "", false)
	if a.draft.Peek() != "未发送的内容" || len(a.compose.files.Peek()) != 1 || len(a.compose.chats.Peek()) != 1 {
		t.Fatalf("draft not restored: text=%q files=%d chats=%d", a.draft.Peek(), len(a.compose.files.Peek()), len(a.compose.chats.Peek()))
	}
	if p, m, perm, effort := a.provider.Peek(), a.model.Peek(), a.permission.Peek(), a.reasoningEffort.Peek(); p != string(client.ProviderCodex) || m != "gpt-5.4-mini" || perm != string(client.PermWorkspaceWrite) || effort != 1 {
		t.Fatalf("composer selections not restored: %s/%s %q effort=%v", p, m, perm, effort)
	}
	// The re-entered draft is the one already in history, so one back reaches the session.
	a.stepSidebar(&a.sidebarBack, &a.sidebarForward)
	waitForUI(t, tt, 2*time.Second, "back from re-entered draft", func() bool {
		return a.activeKey.Peek() == first
	})
}

func TestNewSessionDraftKeptPerHost(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	first := a.activeKey.Peek()
	local, remote := first.HostID, "nas-linux"
	a.createSession(local, "", false)
	a.draft.Set("本机草稿")
	a.selectSession(first, false)
	a.createSession(remote, "", false)
	if a.draft.Peek() != "" {
		t.Fatalf("local draft shown on the remote host: %q", a.draft.Peek())
	}
	a.draft.Set("远程草稿")
	a.selectSession(first, false)
	a.createSession(local, "", false)
	if a.draft.Peek() != "本机草稿" {
		t.Fatalf("local draft lost after visiting the remote host: %q", a.draft.Peek())
	}
	a.selectSession(first, false)
	a.createSession(remote, "", false)
	if a.draft.Peek() != "远程草稿" {
		t.Fatalf("remote draft lost after visiting the local host: %q", a.draft.Peek())
	}
	if got := a.homeDrafts[local]; got == nil || got.text != "本机草稿" {
		t.Fatalf("local draft not kept: %+v", got)
	}
}

func TestNewSessionDraftDroppedWhenClearedOrSent(t *testing.T) {
	for _, tc := range []struct {
		name  string
		clear func(a *App)
	}{
		{"cleared", func(a *App) {
			a.draft.Set("")
			a.compose.files.Set(nil)
		}},
		{"sent", func(a *App) {
			a.sendMessage()
			if a.activeKey.Peek().SessionID == "" {
				t.Fatal("sending from the draft did not create a session")
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := NewApp(client.NewMockClient(client.MockOptions{InstantStreaming: true}), Options{Lang: LangZH})
			first := a.activeKey.Peek()
			a.createSession(first.HostID, "", false)
			a.draft.Set("草稿内容")
			tc.clear(a)
			a.selectSession(first, false)
			a.createSession(first.HostID, "", false)
			if a.draft.Peek() != "" {
				t.Fatalf("%s draft came back: %q", tc.name, a.draft.Peek())
			}
		})
	}
}

// Removing a host drops only its own data: the next host's kept draft comes back intact.
func TestNewSessionDraftSurvivesRemovingOtherHost(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)
	first := a.activeKey.Peek()
	local, remote := first.HostID, "nas-linux"
	a.createSession(local, "", false)
	a.draft.Set("本机草稿")
	a.compose.files.Set([]protocol.Attachment{{Name: "local.txt", MIME: protocol.FileMIME, Data: []byte("local")}})
	a.selectSession(first, false)
	a.createSession(remote, "", false)
	a.draft.Set("远程草稿")
	a.hosts.Set(slices.DeleteFunc(slices.Clone(a.hosts.Peek()), func(h client.Host) bool { return h.ID == remote }))
	workspaces := maps.Clone(a.workspacesByH.Peek())
	delete(workspaces, remote)
	a.workspacesByH.Set(workspaces)
	sessions := maps.Clone(a.sessionsByH.Peek())
	delete(sessions, remote)
	a.sessionsByH.Set(sessions)
	delete(a.homeDrafts, remote)
	a.selectFallbackHostAfterRemoval(remote, false)
	settleFrames(tt)
	a.createSession(local, "", false)
	if files := a.compose.files.Peek(); a.draft.Peek() != "本机草稿" || len(files) != 1 || files[0].Name != "local.txt" {
		t.Fatalf("local draft replaced by the removed host's: text=%q files=%d", a.draft.Peek(), len(files))
	}
}

// A project group's + targets that project and the no-project group's + targets no project,
// each with the host's kept text; the generic entry returns the draft to its own target.
func TestNewSessionDraftHonorsExplicitTarget(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	first := a.activeKey.Peek()
	host, other := first.HostID, "ws-infra"
	a.createSession(host, "", false)
	a.draft.Set("草稿")
	a.draftLocation.Set(client.SessionLocation{NewWorktree: true})
	a.selectSession(first, false)
	a.createSession(host, other, false)
	if ws, loc := a.draftWorkspaceID.Peek(), a.draftLocation.Peek(); ws != other || loc.NewWorktree || a.draft.Peek() != "草稿" {
		t.Fatalf("project + targeted %q %+v with text %q, want %s at its default with the kept text", ws, loc, a.draft.Peek(), other)
	}
	a.draftWithoutProject(host, false)
	if ws, loc := a.draftWorkspaceID.Peek(), a.draftLocation.Peek(); ws != "" || !loc.NoProject || a.draft.Peek() != "草稿" {
		t.Fatalf("no-project + targeted %q %+v, want no project with the kept text", ws, loc)
	}
	a.selectSession(first, false)
	a.createSession(host, "", false)
	if ws, loc := a.draftWorkspaceID.Peek(), a.draftLocation.Peek(); ws != "" || !loc.NoProject || a.draft.Peek() != "草稿" {
		t.Fatalf("generic entry lost the draft's own target: %q %+v text %q", ws, loc, a.draft.Peek())
	}
	a.createSession(host, other, false)
	a.draftLocation.Set(client.SessionLocation{NewWorktree: true})
	a.selectSession(first, false)
	a.createSession(host, other, false)
	if ws, loc := a.draftWorkspaceID.Peek(), a.draftLocation.Peek(); ws != other || !loc.NewWorktree || a.draft.Peek() != "草稿" {
		t.Fatalf("+ on the draft's own project dropped its location: %q %+v text %q", ws, loc, a.draft.Peek())
	}
}

// The generic entry resolves the kept draft's project and location from its latest state in
// one go, after the open page retargeted it.
func TestGenericEntryUsesLatestDraftTarget(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	first := a.activeKey.Peek()
	host, other := first.HostID, "ws-infra"
	a.createSession(host, "", false)
	a.draft.Set("草稿")
	a.compose.files.Set([]protocol.Attachment{{Name: "mine.txt", MIME: protocol.FileMIME, Data: []byte("mine")}})
	a.selectSession(first, false)
	a.createSession(host, other, false)
	a.draftLocation.Set(client.SessionLocation{WorktreePath: "/infra/worktree"})
	a.createSession(host, "", false)
	if gotHost, ws, loc := a.draftTargetPeek(); gotHost != host || ws != other || loc.WorktreePath != "/infra/worktree" {
		t.Fatalf("generic entry mixed targets: %s %q %+v, want %s %s /infra/worktree", gotHost, ws, loc, host, other)
	}
	if files := a.compose.files.Peek(); a.draft.Peek() != "草稿" || len(files) != 1 {
		t.Fatalf("draft content lost: text=%q files=%d", a.draft.Peek(), len(files))
	}
}

// A host without projects still returns its kept no-project draft from the generic entry.
func TestGenericEntryRestoresNoProjectDraftWithoutProjects(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	first := a.activeKey.Peek()
	host := first.HostID
	a.draftWithoutProject(host, false)
	a.draft.Set("无项目草稿")
	a.compose.files.Set([]protocol.Attachment{{Name: "mine.txt", MIME: protocol.FileMIME, Data: []byte("mine")}})
	a.compose.chats.Set([]chatMention{{key: client.SessionKey{HostID: host, SessionID: "sess-codex-stream"}, token: "@Codex"}})
	a.selectSession(first, false)
	workspaces := maps.Clone(a.workspacesByH.Peek())
	workspaces[host] = nil
	a.workspacesByH.Set(workspaces)
	a.createSession(host, "", false)
	if a.paletteOpen.Peek() || a.activeKey.Peek().SessionID != "" {
		t.Fatalf("project picker opened instead of the kept no-project draft: palette=%v active=%+v", a.paletteOpen.Peek(), a.activeKey.Peek())
	}
	if loc := a.draftLocation.Peek(); !loc.NoProject || a.draftWorkspaceID.Peek() != "" || a.draft.Peek() != "无项目草稿" || len(a.compose.files.Peek()) != 1 || len(a.compose.chats.Peek()) != 1 {
		t.Fatalf("no-project draft not restored: workspace=%q location=%+v text=%q files=%d chats=%d", a.draftWorkspaceID.Peek(), loc, a.draft.Peek(), len(a.compose.files.Peek()), len(a.compose.chats.Peek()))
	}
}

func TestDragSessionIntoEmptyArchive(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)
	from, ok := tt.Find("Codex 流式输出与取消验证")
	if !ok {
		t.Fatal("missing source")
	}
	tt.Press(from.Center(), 0)
	// Any movement starts the drag, which is what reveals the empty archive shelf.
	tt.MoveTo(myui.Point{X: from.Center().X, Y: from.Y + 2*from.H})
	settleFrames(tt)
	target, ok := tt.Find("已归档")
	if !ok {
		t.Fatal("empty archive not available during drag")
	}
	tt.MoveTo(target.Center())
	tt.Frame()
	tt.Release(target.Center())
	settleFrames(tt)
	if !slices.Contains(a.sidebarPrefs.Peek().Archived, client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}) {
		t.Fatal("archive drop failed")
	}
}

func TestLocationBranchPickerDetached(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	a.createSession("local-mac", "", false)
	ws := a.currentWorkspace()
	list := myui.NewSignalFunc([]client.Worktree{{Path: ws.RootPath, Head: "112233445566"}, {Path: "/private/independent-checkout", Head: "abcdef334455"}}, nil)
	tt := newUITester(t, func() {
		a.locationPicker(myui.NewSignal(branchesReady), myui.NewSignal(""), list, func() []locationBranch {
			return locationBranches(locationPaths{}, ws.RootPath, list.Get(), a.draftLocation.Get().NewWorktree)
		}, nil, nil)
	}, 350, 500)
	defer tt.Close()
	settleFrames(tt)
	if !tt.HasText("没有分支") || tt.HasText(ws.RootPath) || tt.HasText("/private/independent-checkout") {
		t.Fatalf("unexpected branch list %v", tt.Texts())
	}
	list.Set([]client.Worktree{{Path: ws.RootPath, Branch: "main", Branches: []string{"main", "feature"}}, {Path: "/other", Branch: "topic"}})
	settleFrames(tt)
	if err := tt.Click("topic"); err != nil {
		t.Fatal(err)
	}
	if got := a.draftLocation.Peek(); got.NewWorktree || got.WorktreePath != "/other" {
		t.Fatalf("branch choice changed checkout mode: %+v", got)
	}
	settleFrames(tt)
	if err := tt.Click("topic"); err != nil {
		t.Fatal(err)
	}
	if got := a.draftLocation.Peek(); got != (client.SessionLocation{WorktreePath: "/other"}) {
		t.Fatalf("reselected checkout: %+v", got)
	}
	settleFrames(tt)
	if err := tt.Click("feature"); err != nil {
		t.Fatal(err)
	}
	if got := a.draftLocation.Peek(); got != (client.SessionLocation{WorktreeBase: "refs/heads/feature"}) {
		t.Fatalf("local branch: %+v", got)
	}
	a.draftLocation.Set(client.SessionLocation{NewWorktree: true})
	settleFrames(tt)
	if err := tt.Click("main"); err != nil {
		t.Fatal(err)
	}
	if got := a.draftLocation.Peek(); !got.NewWorktree || got.WorktreeBase != "refs/heads/main" {
		t.Fatalf("wrong base %+v", got)
	}
}

type delayedLocationClient struct {
	client.Client
	client.SessionLocationManager
	reply chan []client.Worktree
}

func (c *delayedLocationClient) Worktrees(ctx context.Context, host, workspace string) ([]client.Worktree, error) {
	select {
	case result := <-c.reply:
		return result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestLocationMenuStaysAnchoredDuringLoad(t *testing.T) {
	c := &delayedLocationClient{Client: client.NewMockClient(client.MockOptions{}), reply: make(chan []client.Worktree, 1)}
	defer close(c.reply)
	a := NewApp(c, Options{Lang: LangZH})
	a.createSession("local-mac", "", false)
	ws := a.currentWorkspace()
	tt := newUITester(t, func() {
		a.ctx = myui.Current()
		myui.Column().Style(s.Width(420)).Children(func() {
			myui.Box().Style(s.Height(450))
			a.composerLocationButton()
		})
	}, 800, 800)
	defer tt.Close()
	settleFrames(tt)
	trigger := locationTriggerRect(t, tt)
	tt.Press(trigger.Center(), 0)
	tt.Release(trigger.Center())
	settleFrames(tt)
	header := func() myui.Rect {
		t.Helper()
		r, ok := tt.Find("工作位置")
		if !ok {
			t.Fatalf("missing picker %v", tt.Texts())
		}
		return r
	}
	before := header()
	c.reply <- []client.Worktree{{Path: ws.RootPath, Branch: "main", Branches: []string{"main", "feature", "b", "c", "d", "e", "f", "g"}}}
	waitForUI(t, tt, 2*time.Second, "branches", func() bool { return tt.HasText("feature") })
	settleFrames(tt)
	if !tt.HasText("feature") {
		t.Fatalf("missing branches %v", tt.Texts())
	}
	if after := header(); before.Y >= trigger.Y || after.Y >= trigger.Y {
		t.Fatalf("picker must stay above the trigger, loading y=%v ready y=%v", before.Y, after.Y)
	}

	if err := tt.Click("搜索分支"); err != nil {
		t.Fatal(err)
	}
	tt.Type("fea")
	tt.Advance(searchDebounceDelay)
	settleFrames(tt)
	if header().Y >= trigger.Y || slices.Contains(tt.Texts(), "main") || !tt.HasText("feature") {
		t.Fatalf("filtered %v", tt.Texts())
	}
	tt.Type("ture")
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if a.locationMenuOpen.Peek() || a.draftLocation.Peek().NewWorktree || a.draftLocation.Peek().WorktreeBase != "refs/heads/feature" {
		t.Fatalf("keyboard selection %+v", a.draftLocation.Peek())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked branch selection: %v", u)
	}
	tt.Advance(200 * time.Millisecond)
	tt.Resize(800, 1000)
	settleFrames(tt)
	trigger = locationTriggerRect(t, tt)
	tt.Press(trigger.Center(), 0)
	tt.Release(trigger.Center())
	settleFrames(tt)
	if !slices.Contains(tt.Texts(), "feature") || !slices.Contains(tt.Texts(), "main") {
		t.Fatalf("reopen lost cached branches: %v", tt.Texts())
	}
	if below := header(); below.Y < trigger.Y+trigger.H {
		t.Fatal("roomy window should open below")
	}
	changeMode := func(from, to string, wantTree bool) {
		t.Helper()
		if err := tt.Click(from); err != nil {
			t.Fatal(err)
		}
		tt.Advance(200 * time.Millisecond)
		settleFrames(tt)
		if err := tt.Click(to); err != nil {
			t.Fatal(err)
		}
		settleFrames(tt)
		if got := a.draftLocation.Peek(); got.NewWorktree != wantTree || got.WorktreeBase != "refs/heads/feature" {
			t.Fatalf("mode %s: %+v", to, got)
		}
		tt.Advance(200 * time.Millisecond)
		tt.ClickAt(locationTriggerRect(t, tt).Center())
		tt.Advance(200 * time.Millisecond)
		settleFrames(tt)
	}
	changeMode("本地检出", "工作树", true)
	changeMode("工作树", "本地检出", false)
	if err := tt.Click("搜索分支"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, myui.KeyUp)
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if got := a.draftLocation.Peek(); got != (client.SessionLocation{}) {
		t.Fatalf("up from feature selected %+v", got)
	}
}

func TestLocationRemoteBranchesSearchAndModes(t *testing.T) {
	c := &delayedLocationClient{Client: client.NewMockClient(client.MockOptions{}), reply: make(chan []client.Worktree, 1)}
	defer close(c.reply)
	a := NewApp(c, Options{Lang: LangZH})
	a.createSession("local-mac", "", false)
	ws := a.currentWorkspace()
	tt := newUITester(t, func() {
		a.ctx = myui.Current()
		myui.Column().Style(s.Width(420)).Children(func() {
			a.composerLocationButton()
		})
	}, 800, 800)
	defer tt.Close()
	settleFrames(tt)
	c.reply <- []client.Worktree{{
		Path:           ws.RootPath,
		Branch:         "main",
		Branches:       []string{"main", "feature/local"},
		RemoteBranches: []string{"origin/main", "upstream/main", "origin/feature/demo", "upstream/feature/demo", "origin/feature/HEAD"},
	}}

	openPicker := func() {
		t.Helper()
		tt.ClickAt(locationTriggerRect(t, tt).Center())
		tt.Advance(200 * time.Millisecond)
		settleFrames(tt)
		waitForUI(t, tt, 2*time.Second, "location menu open", func() bool { return tt.HasText("工作位置") })
	}

	switchMode := func(from, to string, wantTree bool) {
		t.Helper()
		openPicker()
		if err := tt.Click(from); err != nil {
			t.Fatal(err)
		}
		tt.Advance(200 * time.Millisecond)
		settleFrames(tt)
		if err := tt.Click(to); err != nil {
			t.Fatal(err)
		}
		tt.Advance(200 * time.Millisecond)
		settleFrames(tt)
		if got := a.draftLocation.Peek(); got.NewWorktree != wantTree || got.WorktreeBase != "" {
			t.Fatalf("mode %s: %+v", to, got)
		}
	}
	openPicker()
	waitForUI(t, tt, 2*time.Second, "local branches", func() bool { return tt.HasText("feature/local") })
	if tt.HasText("origin/main") || !tt.HasText("main") {
		t.Fatal(tt.Texts())
	}
	if err := tt.Click("搜索分支"); err != nil {
		t.Fatal(err)
	}
	tt.Type("origin/main")
	tt.Key(0, myui.KeyEnter)
	tt.Advance(searchDebounceDelay)
	settleFrames(tt)
	if a.draftLocation.Peek() != (client.SessionLocation{}) || !tt.HasText(branchNoMatches[LangZH]) {
		t.Fatalf("local search: %+v %v", a.draftLocation.Peek(), tt.Texts())
	}
	tt.Key(0, myui.KeyEscape)
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	switchMode("本地检出", "工作树", true)

	openPicker()
	waitForUI(t, tt, 2*time.Second, "remote branches loaded", func() bool {
		return tt.HasText("origin/feature/demo")
	})
	settleFrames(tt)
	if !tt.HasText("origin/main") || !tt.HasText("upstream/main") || !tt.HasText("origin/feature/demo") || !tt.HasText("upstream/feature/demo") || !tt.HasText("origin/feature/HEAD") {
		t.Fatalf("expected all remote branches visible, texts=%v", tt.Texts())
	}
	if err := tt.Click("搜索分支"); err != nil {
		t.Fatal(err)
	}
	tt.Type("origin/feature/demo")
	tt.Advance(searchDebounceDelay)
	settleFrames(tt)
	if !tt.HasText("origin/feature/demo") || tt.HasText("upstream/feature/demo") || tt.HasText("feature/local") {
		t.Fatalf("remote search filter unexpected texts=%v", tt.Texts())
	}

	if err := tt.Click("origin/feature/demo"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if got := a.draftLocation.Peek(); !got.NewWorktree || got.WorktreeBase != "refs/remotes/origin/feature/demo" {
		t.Fatalf("worktree remote branch pick = %+v", got)
	}
	if !tt.HasText(a.chatTargetHostPeek().Name + "  ›  " + ws.Name + "  ›  工作树 · origin/feature/demo") {
		t.Fatalf("worktree trigger label missing remote branch, texts=%v", tt.Texts())
	}

	switchMode("工作树", "本地检出", false)
	switchMode("本地检出", "工作树", true)
	// Selecting upstream/feature/demo while in Worktree mode targets upstream explicitly.
	openPicker()
	if err := tt.Click("搜索分支"); err != nil {
		t.Fatal(err)
	}
	tt.Type("upstream/feature/demo")
	tt.Advance(searchDebounceDelay)
	settleFrames(tt)
	if err := tt.Click("upstream/feature/demo"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if got := a.draftLocation.Peek(); !got.NewWorktree || got.WorktreeBase != "refs/remotes/upstream/feature/demo" {
		t.Fatalf("worktree upstream pick = %+v", got)
	}
	if !tt.HasText(a.chatTargetHostPeek().Name + "  ›  " + ws.Name + "  ›  工作树 · upstream/feature/demo") {
		t.Fatalf("worktree trigger label missing upstream branch, texts=%v", tt.Texts())
	}

	// Nested remote branch origin/feature/HEAD is searchable and selectable in Work location.
	openPicker()
	if err := tt.Click("搜索分支"); err != nil {
		t.Fatal(err)
	}
	tt.Type("origin/feature/HEAD")
	tt.Advance(searchDebounceDelay)
	settleFrames(tt)
	if !tt.HasText("origin/feature/HEAD") || tt.HasText("origin/feature/demo") {
		t.Fatalf("expected origin/feature/HEAD matched, texts=%v", tt.Texts())
	}
	if err := tt.Click("origin/feature/HEAD"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if got := a.draftLocation.Peek(); !got.NewWorktree || got.WorktreeBase != "refs/remotes/origin/feature/HEAD" {
		t.Fatalf("worktree origin/feature/HEAD pick = %+v", got)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestAddedProjectKeepsEmptyDraftOnHostRefresh(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	first := a.activeKey.Peek()
	if first.SessionID == "" {
		t.Fatal("expected an existing conversation")
	}
	path := t.TempDir()
	a.addWorkspacePath(first.HostID, path, true, false)
	for _, h := range a.hosts.Peek() {
		a.applyEvent(client.Event{Kind: client.EventHostChanged, HostID: h.ID, Host: &h})
		if a.activeKey.Peek().SessionID != "" || a.currentWorkspace().RootPath != path {
			t.Fatalf("refresh selected %v in %v", a.activeKey.Peek(), a.currentWorkspace())
		}
	}
	a.draft.Set("保留草稿")
	a.draftLocation.Set(client.SessionLocation{WorktreeBase: "refs/heads/main"})
	a.removeWorkspace(first.HostID, a.currentWorkspace().ID)
	if a.draftWorkspaceID.Peek() != "" || a.draftLocation.Peek() != (client.SessionLocation{NoProject: true}) || a.draft.Peek() != "保留草稿" {
		t.Fatal("removed project left stale draft target or lost text")
	}
	a.draftWithoutProject(first.HostID, false)
	a.applyEvent(client.Event{Kind: client.EventHostChanged, HostID: first.HostID})
	if a.activeKey.Peek().SessionID != "" || !a.draftLocation.Peek().NoProject {
		t.Fatal("lost projectless draft")
	}
}

func TestExistingSessionShowsFixedLocation(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	first := a.activeKey.Peek()
	tt := newUITester(t, func() { a.ctx = myui.Current(); a.composerLocationButton() }, 800, 600)
	defer tt.Close()
	settleFrames(tt)
	tt.ClickAt(locationTriggerRect(t, tt).Center())
	settleFrames(tt)
	if !tt.HasText("工作位置") || !tt.HasText("本地检出") || tt.HasText("搜索分支") || a.paletteOpen.Peek() {
		t.Fatalf("expected fixed checkout details: %v", tt.Texts())
	}
	if r, ok := tt.Find("本地检出"); ok {
		tt.ClickAt(r.Center())
		settleFrames(tt)
	}
	if a.activeKey.Peek() != first || a.paletteOpen.Peek() || tt.HasText("工作树") {
		t.Fatalf("checkout changed: %v", tt.Texts())
	}
}

func (a *App) removeWorkspace(hostID, workspaceID string) {
	if err := a.client.RemoveWorkspace(context.Background(), hostID, workspaceID); err != nil {
		a.setClientErr(err)
		return
	}
	a.bannerErr.Set("")
	a.forgetSidebarScope(hostID, workspaceID)
	a.refreshDirectory()
}

func TestSidebarReclickPreservesCurrentTranscript(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1300, 780)
	defer tt.Close()
	settleFrames(tt)
	key := a.activeKey.Peek()
	rows := make([]*transcriptRow, 0, 40)
	for i := range 40 {
		rows = append(rows, newTranscriptRow(client.Item{ID: fmt.Sprint(i), Kind: client.ItemAssistantMessage, Markdown: "已经输出的回复"}))
	}
	child := newTranscriptRow(client.Item{ID: "delegate", TurnID: "turn", Kind: client.ItemStatusNotice, Notice: &client.StatusNotice{ChildSessionID: "child", Title: "子会话连通性测试", Detail: "completed"}})
	a.setTranscriptRows(append(rows, child))
	settleFrames(tt)
	a.listEl.ScrollTo(8, s.Start)
	settleFrames(tt)
	group := child.delGroup
	row := a.sidebarRows[key]
	if !row.Valid() || group == nil || a.listEl.AtEnd() {
		t.Fatal("missing sidebar row, delegation or scroll history")
	}
	tt.ClickAt(row.Bounds().Center())
	settleFrames(tt)
	if !slices.Equal(a.rows.Peek(), append(rows, child)) || child.delGroup != group || a.listEl.AtEnd() {
		t.Fatal("reselecting current conversation replaced the transcript or reset its scroll")
	}
}

func TestSessionElapsedYearBoundary(t *testing.T) {
	now := time.Date(2026, 1, 10, 12, 0, 0, 0, time.Local)
	for _, tc := range []struct {
		at   time.Time
		want string
	}{
		{now.AddDate(0, 0, -7), "01/03"},
		{now.AddDate(0, 0, -8), "01/02"},
		{now.AddDate(0, 0, -10), "2025/12/31"},
		{now.AddDate(-2, 0, 0), "2024/01/10"},
	} {
		if got := formatSessionElapsed(client.Session{UpdatedAt: tc.at}, now, LangZH); got != tc.want {
			t.Errorf("%v: got %q want %q", tc.at, got, tc.want)
		}
	}
	if got := formatSessionElapsed(client.Session{UpdatedAt: now.AddDate(0, 0, -10)}, now.AddDate(0, 0, -9), LangZH); got != "1天" {
		t.Errorf("New Year: got %q", got)
	}
}

// Hiding the project removes the leading tile and gap under Compact (when provider
// is also hidden, otherwise falls back to the 14pt agent mark), and omits the project
// row segment in non-compact card mode while keeping the title's left edge fixed.
func TestSidebarHideProjectRemovesTileAndGap(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, app.View, 900, 520)
	defer tt.Close()
	settleFrames(tt)
	const title = "WSS 证书轮换与断线补齐"
	settle := func() {
		settleFrames(tt)
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)
	}
	// Compact: hiding both project and provider removes the leading 16pt tile + 6pt gap.
	prefs := app.sidebarPrefs.Peek()
	prefs.Expanded, prefs.HideProject, prefs.HideProvider = false, false, true
	app.setSidebarPrefs(prefs)
	settle()
	shown, ok := tt.Find(title)
	if !ok {
		t.Fatalf("compact: %q not shown", title)
	}
	prefs.HideProject = true
	app.setSidebarPrefs(prefs)
	settle()
	hidden, ok := tt.Find(title)
	if !ok {
		t.Fatalf("compact: %q not shown with project hidden", title)
	}
	if d := shown.X - hidden.X; d < 20 || d > 24 {
		t.Fatalf("Compact: hiding the project moved the title %.1fpt, want the 16pt tile and its 6pt gap", d)
	}

	// Non-compact card: project badge sits on Row 2 below the title; hiding project
	// removes it while keeping the title's left edge unchanged.
	prefs.Expanded, prefs.HideProject, prefs.HideProvider = true, false, false
	app.setSidebarPrefs(prefs)
	settle()
	cardShown, ok := tt.Find(title)
	if !ok || !tt.HasExactText("edge-gateway") {
		t.Fatalf("non-compact: expected title and project row, ok=%v texts=%v", ok, tt.Texts())
	}
	prefs.HideProject = true
	app.setSidebarPrefs(prefs)
	settle()
	cardHidden, ok := tt.Find(title)
	if !ok {
		t.Fatalf("non-compact: %q not shown with project hidden", title)
	}
	if tt.HasExactText("edge-gateway") {
		t.Fatalf("non-compact: project label should be hidden when HideProject=true")
	}
	if absFloat32(cardShown.X-cardHidden.X) > 0.5 {
		t.Fatalf("non-compact: hiding project shifted title X from %.1f to %.1f, want unchanged", cardShown.X, cardHidden.X)
	}
}

// Resting on a session row shows its card, as Zeron's: the title, then when it was
// active, the host, the project and the branch. It goes as the pointer leaves.
func TestSidebarSessionCard(t *testing.T) {
	const width = 900
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, app.View, width, 560)
	defer tt.Close()
	settleFrames(tt)
	prefs := app.sidebarPrefs.Peek()
	prefs.Recent = false
	app.setSidebarPrefs(prefs)
	settleFrames(tt)
	tt.Advance(700 * time.Millisecond)
	settleFrames(tt)
	r, ok := tt.Find("WSS 证书轮换与断线补齐")
	if !ok {
		t.Fatal("row not shown")
	}
	tt.MoveTo(r.Center())
	tt.Advance(100 * time.Millisecond)
	if _, ok := tt.Find("release/2.4"); ok {
		t.Fatal("card shows before the pointer rests")
	}
	tt.Advance(1200 * time.Millisecond)
	settleFrames(tt)
	var branch myui.Rect
	for _, want := range []string{"release/2.4", "homelab-nas", "edge-gateway"} {
		// The project header carries its name too; the card's line sits beside the sidebar.
		line, ok := tt.Find(want)
		if !ok || line.X < r.X+r.W {
			t.Fatalf("card line %q missing or not beside the row: ok=%v rect=%+v", want, ok, line)
		}
		if want == "release/2.4" {
			branch = line
		}
	}
	// Into the card, across the gap: it waits for the pointer and stays.
	tt.MoveTo(branch.Center())
	tt.Advance(50 * time.Millisecond)
	settleFrames(tt)
	if _, ok := tt.Find("release/2.4"); !ok {
		t.Fatal("card goes as the pointer moves into it")
	}
	tt.Advance(1200 * time.Millisecond)
	settleFrames(tt)
	if _, ok := tt.Find("release/2.4"); !ok {
		t.Fatal("card goes while the pointer rests in it")
	}
	// Window corner: off the row and its card.
	tt.MoveTo(myui.Point{X: width - 10, Y: 10})
	tt.Advance(700 * time.Millisecond)
	settleFrames(tt)
	if _, ok := tt.Find("release/2.4"); ok {
		t.Fatal("card stays after the pointer leaves")
	}
}

// The branch option of the sidebar menu takes the branch off the second line and puts it
// back. The line shows where the session is checked out, which is not always the project
// root.
func TestSidebarBranchOption(t *testing.T) {
	const width = 900
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, app.View, width, 560)
	defer tt.Close()
	settleFrames(tt)
	prefs := app.sidebarPrefs.Peek()
	prefs.Recent, prefs.Expanded = false, true
	app.setSidebarPrefs(prefs)
	settleFrames(tt)
	tt.Advance(700 * time.Millisecond)
	settleFrames(tt)
	// Inside a project group, the second line is deduplicated to show only the branch (no repeated project/host).
	if !tt.HasText("feat/ui") {
		t.Fatal("the second line does not show the branch of the session's checkout")
	}
	if tt.HasText("infra-tools · macOS · feat/ui") {
		t.Fatal("project-grouped second line should not repeat project and host names")
	}
	toggle := func() {
		t.Helper()
		if err := tt.Click("侧边栏显示选项"); err != nil {
			t.Fatal(err)
		}
		settleFrames(tt)
		if err := tt.Click("分支"); err != nil {
			t.Fatal(err)
		}
		tt.Key(0, myui.KeyEscape)
		settleFrames(tt)
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)
	}
	toggle()
	if tt.HasText("feat/ui") {
		t.Fatal("the branch option off left the branch on the row")
	}
	row, ok := tt.Find("1000 条长会话虚拟化样本")
	if !ok {
		t.Fatal("row not shown")
	}
	tt.MoveTo(row.Center())
	tt.Advance(1200 * time.Millisecond)
	settleFrames(tt)
	if line, ok := tt.Find("feat/ui"); !ok || line.X < row.X+row.W {
		t.Fatalf("the card does not show the branch: ok=%v rect=%+v", ok, line)
	}
	tt.MoveTo(myui.Point{X: width - 10, Y: 10})
	tt.Advance(400 * time.Millisecond)
	toggle()
	if !tt.HasText("feat/ui") {
		t.Fatal("the branch option on did not bring the branch back")
	}
}

func TestSectionHostFollowsConversation(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)
	chat := a.activeKey.Peek()
	const other = "nas-linux"
	if chat.HostID == "" || chat.HostID == other {
		t.Fatal(chat)
	}
	a.settingsHost.Set(other)
	a.saveSidebar(client.SidebarPrefs{Sections: []client.SidebarSection{{Host: other, Name: "新建分区"}, {Host: other, Name: "评审"}}})
	settleFrames(tt)
	a.createSidebarSection()
	settleFrames(tt)
	got := a.sidebarPrefs.Peek().Sections
	if len(got) != 3 || got[2].Host != chat.HostID || got[2].Name != "新建分区" {
		t.Fatalf("new section: %+v", got)
	}
	tt.Type("评审")
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	a.assignSection(chat, "评审")
	got = a.sidebarPrefs.Peek().Sections
	if got[2].Name != "评审" || !slices.Equal(got[2].Sessions, []client.SessionKey{chat}) || len(got[1].Sessions) != 0 {
		t.Fatalf("rename and assign: %+v", got)
	}
	a.createSidebarSection()
	settleFrames(tt)
	tt.Type("评审")
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	got = a.sidebarPrefs.Peek().Sections
	if len(got) != 4 || got[3].Name != "新建分区" || got[3].Host != chat.HostID {
		t.Fatalf("duplicate rename on same host: %+v", got)
	}
}

func TestMissingHostDoesNotRedirect(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{})
	a.activeKey.Set(client.SessionKey{HostID: "gone", SessionID: "same"})
	a.settingsHost.Set("gone")
	if a.chatTargetHostPeek().ID != "" || a.settingsTargetHostPeek().ID != "" {
		t.Error("missing selection redirected to another host")
	}
	a.createSidebarSection()
	if len(a.sidebarPrefs.Peek().Sections) != 0 {
		t.Error("created a section on another host")
	}
	a.activeKey.Set(client.SessionKey{})
	a.activeHost.Set("nas-linux")
	if got := a.chatTargetHostPeek().ID; got != "nas-linux" {
		t.Fatal(got)
	}
}

func TestDraftWorkspaceIsScopedToHost(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{})
	const remote = "nas-linux"
	a.draftWorkspaceID.Set("same")
	a.workspacesByH.Set(map[string][]client.Workspace{
		a.activeHost.Peek(): {{ID: "same"}},
		remote:              {{ID: "first", HostID: remote}, {ID: "same", HostID: remote}},
	})
	a.createSession(remote, "", false)
	if got := a.draftWorkspaceID.Peek(); got != "first" {
		t.Errorf("inherited a different host's workspace: %q", got)
	}
	a.draftWorkspaceID.Set("gone")
	if ws := a.currentWorkspace(); ws.ID != "" {
		t.Errorf("missing workspace resolved to %s", ws.ID)
	}
	a.draftWithoutProject("gone", false)
	if a.activeHost.Peek() != remote {
		t.Error("switched draft to missing host")
	}
}

func TestForgetSectionScope(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{})
	a.saveSidebar(client.SidebarPrefs{Sections: []client.SidebarSection{{Host: "a", Name: "work"}, {Host: "b", Name: "work"}}})
	a.forgetSidebarScope("a", "")
	if got := a.sidebarPrefs.Peek().Sections; len(got) != 1 || got[0].Host != "b" {
		t.Fatalf("sections after removing a: %+v", got)
	}
}

func countTextOccurrences(texts []string, want string) int {
	n := 0
	for _, txt := range texts {
		if txt == want {
			n++
		}
	}
	return n
}

func clearMockDrafts(mc *client.MockClient) {
	for _, h := range mc.Hosts() {
		for _, sess := range mc.Sessions(h.ID, "") {
			if sess.Draft != "" {
				mc.SaveDraft(sess.Key(), "")
			}
		}
	}
}

func rectInside(inner, outer myui.Rect) bool {
	return inner.W > 0 && inner.H > 0 &&
		inner.X >= outer.X-1 && inner.X+inner.W <= outer.X+outer.W+1 &&
		inner.Y >= outer.Y-1 && inner.Y+inner.H <= outer.Y+outer.H+1
}

func TestSidebarDraftBadgeLifecycle(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	clearMockDrafts(mc)
	a := NewApp(mc, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	const (
		approvalRowLabel = "原生界面主题与自适应布局 · claude · 待审批"
		firstIdleLabel   = "Codex 流式输出与取消验证 · codex · 空闲"
		secondIdleLabel  = "1000 条长会话虚拟化样本 · claude · 空闲"
	)

	if countTextOccurrences(tt.Texts(), "草稿") != 0 {
		t.Fatalf("unexpected draft badge on clean startup: %v", tt.Texts())
	}

	// Waiting-approval status badge takes precedence over draft in the trailing slot.
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("focus composer on approval session: %v", err)
	}
	tt.Type("待审批会话的草稿")
	settleFrames(tt)
	if countTextOccurrences(tt.Texts(), "草稿") != 0 {
		t.Fatalf("approval status badge must take precedence over draft badge: %v", tt.Texts())
	}
	a.draft.Set("")
	settleFrames(tt)

	// Switch to an idle session (marking it read) to verify draft lifecycle in the trailing time slot.
	if err := tt.Click(firstIdleLabel); err != nil {
		t.Fatalf("open first idle session: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "first idle session mounted", func() bool {
		return a.activeKey.Peek().SessionID == "sess-codex-stream"
	})
	tt.MoveTo(myui.Point{X: 800, Y: 400})
	settleFrames(tt)
	firstIdleKey := a.activeKey.Peek()

	// Whitespace-only input must not trigger the draft badge.
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("focus composer: %v", err)
	}
	tt.Type("   ")
	settleFrames(tt)
	if countTextOccurrences(tt.Texts(), "草稿") != 0 {
		t.Fatalf("whitespace-only draft should not show badge: %v", tt.Texts())
	}

	// Typing in the active idle session replaces elapsed time with the draft badge in the same trailing slot.
	tt.Type("半句话")
	settleFrames(tt)
	if got := countTextOccurrences(tt.Texts(), "草稿"); got != 1 {
		t.Fatalf("expected 1 draft badge while typing in active idle session, got %d", got)
	}
	if tt.HasExactText("14分") {
		t.Fatal("draft badge should replace elapsed time in the trailing slot")
	}
	firstRow, ok := tt.Find(firstIdleLabel)
	if !ok {
		t.Fatalf("missing first idle session row %q", firstIdleLabel)
	}
	badgeRect, ok := tt.Find("草稿")
	if !ok || !rectInside(badgeRect, firstRow) {
		t.Fatalf("draft badge %+v not inside first idle row %+v", badgeRect, firstRow)
	}
	if diff := absFloat32(badgeRect.Center().Y - firstRow.Center().Y); diff > 1.5 {
		t.Fatalf("draft badge %+v is not vertically centered in row %+v", badgeRect, firstRow)
	}

	// Switching to another idle session keeps the draft badge on the first idle row.
	if err := tt.Click(secondIdleLabel); err != nil {
		t.Fatalf("click second idle session: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "second idle session mounted", func() bool {
		return a.activeKey.Peek() != firstIdleKey
	})
	tt.MoveTo(myui.Point{X: 800, Y: 400})
	settleFrames(tt)
	if got := countTextOccurrences(tt.Texts(), "草稿"); got != 1 {
		t.Fatalf("expected 1 draft badge on inactive first idle row after switch, got %d", got)
	}
	firstRow, _ = tt.Find(firstIdleLabel)
	badgeRect, ok = tt.Find("草稿")
	if !ok || !rectInside(badgeRect, firstRow) {
		t.Fatalf("expected draft badge %+v to stay on first idle row %+v", badgeRect, firstRow)
	}

	// Typing in the second idle session shows badges on both rows; sending clears only the second.
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("focus composer on second idle session: %v", err)
	}
	tt.Type("准备发送的消息")
	settleFrames(tt)
	if got := countTextOccurrences(tt.Texts(), "草稿"); got != 2 {
		t.Fatalf("expected 2 draft badges across two idle sessions, got %d", got)
	}
	a.sendMessage()
	settleFrames(tt)
	if got := countTextOccurrences(tt.Texts(), "草稿"); got != 1 {
		t.Fatalf("expected 1 draft badge after sending second session message, got %d", got)
	}

	// Returning to the first idle session and clearing the text removes its badge and restores elapsed time.
	if err := tt.Click(firstIdleLabel); err != nil {
		t.Fatalf("click first idle session back: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "first idle session restored", func() bool {
		return a.activeKey.Peek() == firstIdleKey
	})
	tt.MoveTo(myui.Point{X: 800, Y: 400})
	settleFrames(tt)
	a.draft.Set("")
	settleFrames(tt)
	if got := countTextOccurrences(tt.Texts(), "草稿"); got != 0 {
		t.Fatalf("expected draft badge cleared after emptying text, got %d", got)
	}
	if !tt.HasExactText("14分") {
		t.Fatalf("expected elapsed time restored after clearing draft, texts=%v", tt.Texts())
	}

	// Attachment-only draft appears live, survives switching away, and clears when removed.
	a.compose.files.Set([]protocol.Attachment{{Name: "notes.txt", MIME: protocol.FileMIME, Data: []byte("abc")}})
	settleFrames(tt)
	if got := countTextOccurrences(tt.Texts(), "草稿"); got != 1 {
		t.Fatalf("expected attachment-only draft badge, got %d", got)
	}
	if err := tt.Click(secondIdleLabel); err != nil {
		t.Fatalf("switch away with attachment draft: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "switched away with attachment draft", func() bool {
		return a.activeKey.Peek() != firstIdleKey
	})
	tt.MoveTo(myui.Point{X: 800, Y: 400})
	settleFrames(tt)
	if got := countTextOccurrences(tt.Texts(), "草稿"); got != 1 {
		t.Fatalf("expected attachment-only draft badge preserved while inactive, got %d", got)
	}
	if err := tt.Click(firstIdleLabel); err != nil {
		t.Fatalf("switch back to clear attachment draft: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "switch back to clear attachment draft", func() bool {
		return a.activeKey.Peek() == firstIdleKey
	})
	tt.MoveTo(myui.Point{X: 800, Y: 400})
	settleFrames(tt)
	a.compose.files.Set(nil)
	settleFrames(tt)
	if got := countTextOccurrences(tt.Texts(), "草稿"); got != 0 {
		t.Fatalf("expected attachment draft badge cleared, got %d", got)
	}

	// Chat-mention-only draft appears live, survives switching away, and clears when removed.
	a.compose.chats.Set([]chatMention{{key: client.SessionKey{HostID: "local-mac", SessionID: "sess-long-history"}, token: "@「长会话」"}})
	settleFrames(tt)
	if got := countTextOccurrences(tt.Texts(), "草稿"); got != 1 {
		t.Fatalf("expected chat-mention draft badge, got %d", got)
	}
	if err := tt.Click(approvalRowLabel); err != nil {
		t.Fatalf("switch away to approval row with chat-mention draft: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "switch away to approval row", func() bool {
		return a.activeKey.Peek() != firstIdleKey
	})
	tt.MoveTo(myui.Point{X: 800, Y: 400})
	settleFrames(tt)
	if got := countTextOccurrences(tt.Texts(), "草稿"); got != 1 {
		t.Fatalf("expected chat-mention draft badge preserved while inactive, got %d", got)
	}
	// Switching UI language updates the badge label.
	a.lang.Set(LangEN)
	settleFrames(tt)
	if got := countTextOccurrences(tt.Texts(), "Draft"); got != 1 {
		t.Fatalf("expected English Draft badge, got %d", got)
	}
	a.lang.Set(LangZH)
	settleFrames(tt)

	if err := tt.Click(firstIdleLabel); err != nil {
		t.Fatalf("switch back to clear chat-mention draft: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "switch back to clear chat-mention draft", func() bool {
		return a.activeKey.Peek() == firstIdleKey
	})
	tt.MoveTo(myui.Point{X: 800, Y: 400})
	settleFrames(tt)
	a.compose.chats.Set(nil)
	settleFrames(tt)
	if got := countTextOccurrences(tt.Texts(), "草稿"); got != 0 {
		t.Fatalf("expected chat-mention draft badge cleared, got %d", got)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
}

func TestSidebarDraftBadgePreloadedAndAsyncClear(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	clearMockDrafts(mc)
	preloadedKey := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
	mc.SaveDraft(preloadedKey, "预置草稿")

	c := &deferredComposerClient{Client: mc}
	a := NewApp(c, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1200, 800)
	defer tt.Close()
	settleFrames(tt)

	// While the session is unread, the unread blue dot takes precedence over the preloaded draft.
	if !hasUnreadDot(tt, LangZH, "Codex 流式输出与取消验证") || countTextOccurrences(tt.Texts(), "草稿") != 0 {
		t.Fatalf("expected unread dot to take precedence over preloaded draft on startup")
	}
	// Once marked read, the preloaded draft badge renders immediately in the trailing slot.
	codexSess, _ := findSessionInList(a.sessionsByH.Peek()[preloadedKey.HostID], preloadedKey.SessionID)
	a.markSessionRead(preloadedKey, codexSess)
	settleFrames(tt)
	if got := countTextOccurrences(tt.Texts(), "草稿"); got != 1 {
		t.Fatalf("expected preloaded inactive draft badge after read, got %d", got)
	}

	// Clearing the preloaded draft and switching away must not fall back to stale sessionsByH.
	selectSessionAndWait(t, tt, a, preloadedKey, false)
	a.draft.Set("")
	settleFrames(tt)
	firstKey := client.SessionKey{HostID: "local-mac", SessionID: "sess-shoal-ui"}
	selectSessionAndWait(t, tt, a, firstKey, false)
	if got := countTextOccurrences(tt.Texts(), "草稿"); got != 0 {
		t.Fatalf("cleared preloaded draft reappeared after switching away: got %d", got)
	}

	// Async send completion while on another session clears the original row's draft badge.
	selectSessionAndWait(t, tt, a, preloadedKey, false)
	a.draft.Set("异步发送中的草稿")
	settleFrames(tt)
	a.sendMessage()
	settleFrames(tt)
	if c.sendDone == nil {
		t.Fatal("expected deferred async send")
	}
	selectSessionAndWait(t, tt, a, firstKey, false)
	if got := countTextOccurrences(tt.Texts(), "草稿"); got != 1 {
		t.Fatalf("expected draft badge while async send in flight, got %d", got)
	}
	c.sendDone(nil)
	waitForUI(t, tt, 2*time.Second, "async send clears inactive draft badge", func() bool {
		return countTextOccurrences(tt.Texts(), "草稿") == 0
	})
	settleFrames(tt)

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
}

func TestSidebarDraftBadgeNarrowAndMobileLayout(t *testing.T) {
	t.Run("narrow sidebar puts draft in trailing slot and prioritizes approval badge", func(t *testing.T) {
		mc := client.NewMockClient(client.MockOptions{})
		clearMockDrafts(mc)
		targetKey := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
		mc.SaveDraft(targetKey, "窄侧栏草稿")
		a := NewApp(mc, Options{Lang: LangZH})
		// Minimum desktop sidebar width (210 DIP).
		a.sidebarWidth.Set(210)
		codexSess, _ := findSessionInList(a.sessionsByH.Peek()[targetKey.HostID], targetKey.SessionID)
		a.markSessionRead(targetKey, codexSess)

		tt := newUITester(t, a.View, 1024, 760)
		defer tt.Close()
		settleFrames(tt)

		const (
			title    = "Codex 流式输出与取消验证"
			rowLabel = "Codex 流式输出与取消验证 · codex · 空闲"
		)
		row, ok := tt.Find(rowLabel)
		if !ok {
			t.Fatalf("missing row %q", rowLabel)
		}
		badge, ok := tt.Find("草稿")
		if !ok || !rectInside(badge, row) {
			t.Fatalf("draft badge %+v not inside narrow row %+v", badge, row)
		}
		titleRect, ok := tt.Find(title)
		if !ok || !rectInside(titleRect, row) {
			t.Fatalf("title %q %+v not inside narrow row %+v", title, titleRect, row)
		}
		if titleRect.W < 40 {
			t.Fatalf("title crushed in narrow sidebar: title=%+v badge=%+v row=%+v", titleRect, badge, row)
		}
		if titleRect.X+titleRect.W > badge.X+1 {
			t.Fatalf("title overlaps draft badge: title=%+v badge=%+v", titleRect, badge)
		}
		if diff := absFloat32(badge.Center().Y - row.Center().Y); diff > 1.5 {
			t.Fatalf("narrow draft badge not vertically centered: badge=%+v row=%+v", badge, row)
		}

		// Waiting-approval session with a draft keeps its approval status badge instead of "草稿".
		a.draft.Set("待审批会话草稿")
		settleFrames(tt)
		if got := countTextOccurrences(tt.Texts(), "草稿"); got != 1 {
			t.Fatalf("expected approval badge to take precedence over draft on waiting-approval row, got %d draft badges", got)
		}
		if u := tt.Untracked(); len(u) > 0 {
			t.Fatalf("unexpected untracked reads: %v", u)
		}
		if w := tt.OwnedWrites(); len(w) > 0 {
			t.Fatalf("unexpected owned writes: %v", w)
		}
	})

	t.Run("mobile home renders draft badge on meta line without squeezing title", func(t *testing.T) {
		mc := client.NewMockClient(client.MockOptions{})
		clearMockDrafts(mc)
		a := NewApp(mc, Options{Lang: LangZH})

		tt := newUITester(t, a.View, 390, 844)
		defer tt.Close()
		tt.SetInsets(59, 0, 34, 0)
		settleFrames(tt)

		const (
			title    = "WSS 证书轮换与断线补齐"
			rowLabel = "WSS 证书轮换与断线补齐 · codex · 空闲"
		)
		if err := tt.Click(rowLabel); err != nil {
			t.Fatalf("open mobile session: %v", err)
		}
		waitForUI(t, tt, 2*time.Second, "mobile session opened", func() bool {
			return a.router.Path() != "/hosts"
		})
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)

		a.draft.Set("手机端草稿")
		settleFrames(tt)

		if err := tt.Click("返回"); err != nil {
			t.Fatalf("return to mobile home: %v", err)
		}
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)

		row, ok := tt.Find(rowLabel)
		if !ok {
			t.Fatalf("missing mobile row %q", rowLabel)
		}
		badge, ok := tt.Find("草稿")
		if !ok || !rectInside(badge, row) {
			t.Fatalf("draft badge %+v not inside mobile row %+v", badge, row)
		}
		titleRect, ok := tt.Find(title)
		if !ok || !rectInside(titleRect, row) {
			t.Fatalf("mobile session title %q %+v not inside row %+v", title, titleRect, row)
		}
		if absFloat32(badge.Center().Y-titleRect.Center().Y) > 3 || badge.X < titleRect.X+titleRect.W-1 {
			t.Fatalf("expected mobile draft badge aligned trailing on Row 1 beside title: title=%+v badge=%+v", titleRect, badge)
		}
		if badge.X+badge.W > 390 {
			t.Fatalf("mobile draft badge overflows viewport: %+v", badge)
		}
		if tt.HasExactText("6分") {
			t.Fatal("mobile draft badge should replace elapsed time in the trailing slot")
		}
		// Waiting-approval session with a saved draft keeps its approval status badge instead of "草稿".
		a.saveSessionDraft(client.SessionKey{HostID: "local-mac", SessionID: "sess-shoal-ui"}, "待审批手机草稿")
		settleFrames(tt)
		if got := countTextOccurrences(tt.Texts(), "草稿"); got != 1 {
			t.Fatalf("expected approval badge to win over draft on mobile home, got %d draft badges", got)
		}
		a.saveSessionDraft(client.SessionKey{HostID: "local-mac", SessionID: "sess-shoal-ui"}, "")
		settleFrames(tt)

		// Re-open, clear draft, return: badge must disappear.
		if err := tt.Click(rowLabel); err != nil {
			t.Fatalf("reopen mobile session: %v", err)
		}
		waitForUI(t, tt, 2*time.Second, "mobile session reopened", func() bool {
			return a.router.Path() != "/hosts"
		})
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)
		a.draft.Set("")
		settleFrames(tt)
		if err := tt.Click("返回"); err != nil {
			t.Fatalf("return to mobile home after clear: %v", err)
		}
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)
		if countTextOccurrences(tt.Texts(), "草稿") != 0 {
			t.Fatalf("expected mobile draft badge cleared, texts=%v", tt.Texts())
		}
		if u := tt.Untracked(); len(u) > 0 {
			t.Fatalf("unexpected untracked reads: %v", u)
		}
		if w := tt.OwnedWrites(); len(w) > 0 {
			t.Fatalf("unexpected owned writes: %v", w)
		}
	})
}

func TestResumeCommand(t *testing.T) {
	cases := []struct {
		name     string
		provider client.Provider
		id       string
		want     string
		wantOK   bool
	}{
		{name: "codex", provider: client.ProviderCodex, id: "th-123", want: "codex resume th-123", wantOK: true},
		{name: "claude", provider: client.ProviderClaude, id: "cl-456", want: "claude --resume cl-456", wantOK: true},
		{name: "pi", provider: client.ProviderPi, id: "/tmp/pi-sess-1.jsonl", want: "pi --session /tmp/pi-sess-1.jsonl", wantOK: true},
		{name: "pi with spaces", provider: client.ProviderPi, id: "/Users/dev/Application Support/pi/sess 1.jsonl", want: "pi --session '/Users/dev/Application Support/pi/sess 1.jsonl'", wantOK: true},
		{name: "acp unsupported", provider: client.ProviderACP, id: "acp-1", want: "", wantOK: false},
		{name: "empty id", provider: client.ProviderCodex, id: "   ", want: "", wantOK: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := resumeCommand(tc.provider, tc.id)
			if ok != tc.wantOK || got != tc.want {
				t.Fatalf("resumeCommand(%q, %q) = (%q, %v), want (%q, %v)", tc.provider, tc.id, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestSidebarCopySessionIDAndResumeCommand(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	a := NewApp(mc, Options{Lang: LangZH})

	// Add Pi, unstarted Codex, and ACP sessions on local-mac to exercise every provider and disabled state.
	now := time.Now()
	extra := []client.Session{
		{
			ID:                "sess-pi-run",
			HostID:            "local-mac",
			WorkspaceID:       "ws-shoal",
			Title:             "Pi 会话验证",
			Provider:          client.ProviderPi,
			ProviderSessionID: "/tmp/pi-sess-42.jsonl",
			State:             client.SessionIdle,
			CreatedAt:         now.Add(-3 * time.Minute),
			UpdatedAt:         now.Add(-3 * time.Minute),
		},
		{
			ID:          "sess-unstarted",
			HostID:      "local-mac",
			WorkspaceID: "ws-shoal",
			Title:       "尚未启动的会话",
			Provider:    client.ProviderCodex,
			State:       client.SessionIdle,
			CreatedAt:   now.Add(-4 * time.Minute),
			UpdatedAt:   now.Add(-4 * time.Minute),
		},
		{
			ID:                "sess-acp-generic",
			HostID:            "local-mac",
			WorkspaceID:       "ws-shoal",
			Title:             "通用 ACP 会话",
			Provider:          client.ProviderACP,
			ProviderSessionID: "acp-99",
			State:             client.SessionIdle,
			CreatedAt:         now.Add(-5 * time.Minute),
			UpdatedAt:         now.Add(-5 * time.Minute),
		},
	}
	byH := a.sessionsByH.Peek()
	merged := make(map[string][]client.Session, len(byH))
	for h, list := range byH {
		merged[h] = slices.Clone(list)
	}
	merged["local-mac"] = append(merged["local-mac"], extra...)
	a.sessionsByH.Set(merged)

	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	openCopySubmenu := func(rowLabel string, lang Lang) {
		t.Helper()
		if err := tt.RightClick(rowLabel); err != nil {
			t.Fatalf("right click %q: %v", rowLabel, err)
		}
		settleFrames(tt)
		copyRect, ok := tt.Find(sideCopy[lang])
		if !ok {
			t.Fatalf("missing copy menu item %q: %v", sideCopy[lang], tt.Texts())
		}
		tt.MoveTo(copyRect.Center())
		tt.Advance(250 * time.Millisecond)
		settleFrames(tt)
	}

	// 1. Copy Shoal Session ID + Claude resume command.
	claudeRow := "原生界面主题与自适应布局 · claude · 待审批"
	openCopySubmenu(claudeRow, LangZH)
	if err := tt.Click("会话 ID"); err != nil {
		t.Fatalf("click Session ID: %v", err)
	}
	settleFrames(tt)
	if got := tt.Clipboard(); got != "sess-shoal-ui" {
		t.Fatalf("clipboard session ID = %q, want %q", got, "sess-shoal-ui")
	}
	if !tt.HasText(a.strPeek().Copied) {
		t.Fatalf("expected copied toast %q, texts=%v", a.strPeek().Copied, tt.Texts())
	}

	openCopySubmenu(claudeRow, LangZH)
	if err := tt.Click(sideResumeCommand[LangZH]); err != nil {
		t.Fatalf("click Claude resume command: %v", err)
	}
	settleFrames(tt)
	if got := tt.Clipboard(); got != "claude --resume claude-sess-shoal-ui" {
		t.Fatalf("clipboard Claude resume = %q", got)
	}

	// 2. Codex resume command.
	codexRow := "Codex 流式输出与取消验证 · codex · 空闲"
	openCopySubmenu(codexRow, LangZH)
	if err := tt.Click(sideResumeCommand[LangZH]); err != nil {
		t.Fatalf("click Codex resume command: %v", err)
	}
	settleFrames(tt)
	if got := tt.Clipboard(); got != "codex resume thread_codex_stream" {
		t.Fatalf("clipboard Codex resume = %q", got)
	}

	// 3. Pi resume command.
	piRow := "Pi 会话验证 · pi · 空闲"
	openCopySubmenu(piRow, LangZH)
	if err := tt.Click(sideResumeCommand[LangZH]); err != nil {
		t.Fatalf("click Pi resume command: %v", err)
	}
	settleFrames(tt)
	if got := tt.Clipboard(); got != "pi --session /tmp/pi-sess-42.jsonl" {
		t.Fatalf("clipboard Pi resume = %q", got)
	}

	// 4. Unstarted session (empty ProviderSessionID): disabled; click does not overwrite clipboard.
	tt.SetClipboard("sentinel-unstarted")
	openCopySubmenu("尚未启动的会话 · codex · 空闲", LangZH)
	r, ok := tt.Find(sideResumeCommand[LangZH])
	if !ok {
		t.Fatalf("missing disabled %q item: %v", sideResumeCommand[LangZH], tt.Texts())
	}
	tt.ClickAt(r.Center())
	settleFrames(tt)
	if got := tt.Clipboard(); got != "sentinel-unstarted" {
		t.Fatalf("disabled unstarted item mutated clipboard to %q", got)
	}
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)

	// 5. Generic ACP session: disabled; click does not overwrite clipboard.
	tt.SetClipboard("sentinel-acp")
	openCopySubmenu("通用 ACP 会话 · acp · 空闲", LangZH)
	r, ok = tt.Find(sideResumeCommand[LangZH])
	if !ok {
		t.Fatalf("missing disabled %q item: %v", sideResumeCommand[LangZH], tt.Texts())
	}
	tt.ClickAt(r.Center())
	settleFrames(tt)
	if got := tt.Clipboard(); got != "sentinel-acp" {
		t.Fatalf("disabled ACP item mutated clipboard to %q", got)
	}
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)

	// 6. Archived session: copy Session ID and resume command remain available.
	codexKey := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
	a.placeSession(codexKey, "archived")
	p := a.sidebarPrefs.Peek()
	p.ShowArchived = true
	if !slices.Contains(p.OpenShelves, "archived") {
		p.OpenShelves = append(slices.Clone(p.OpenShelves), "archived")
	}
	a.saveSidebar(p)
	tt.Advance(350 * time.Millisecond)
	settleFrames(tt)

	tt.SetClipboard("")
	openCopySubmenu(codexRow, LangZH)
	if err := tt.Click(sideResumeCommand[LangZH]); err != nil {
		t.Fatalf("click archived resume command: %v", err)
	}
	settleFrames(tt)
	if got := tt.Clipboard(); got != "codex resume thread_codex_stream" {
		t.Fatalf("archived clipboard resume = %q", got)
	}

	// 7. English locale labels and disabled items.
	a.lang.Set(LangEN)
	settleFrames(tt)
	tt.SetClipboard("sentinel-en-unstarted")
	openCopySubmenu("尚未启动的会话 · codex · Idle", LangEN)
	r, ok = tt.Find(sideResumeCommand[LangEN])
	if !tt.HasText("Session ID") || !ok {
		t.Fatalf("missing English copy submenu labels: %v", tt.Texts())
	}
	tt.ClickAt(r.Center())
	settleFrames(tt)
	if got := tt.Clipboard(); got != "sentinel-en-unstarted" {
		t.Fatalf("disabled English unstarted item mutated clipboard to %q", got)
	}
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)

	tt.SetClipboard("sentinel-en-acp")
	openCopySubmenu("通用 ACP 会话 · acp · Idle", LangEN)
	r, ok = tt.Find(sideResumeCommand[LangEN])
	if !ok {
		t.Fatalf("missing English ACP resume item: %v", tt.Texts())
	}
	tt.ClickAt(r.Center())
	settleFrames(tt)
	if got := tt.Clipboard(); got != "sentinel-en-acp" {
		t.Fatalf("disabled English ACP item mutated clipboard to %q", got)
	}
}

func findUnreadDotInRow(tt *myui.Tester, lang Lang, title string, row myui.Rect) (myui.Rect, bool) {
	r, ok := tt.Find(sidebarUnreadDotLabel(lang, title))
	if !ok || !rectInside(r, row) {
		return myui.Rect{}, false
	}
	return r, true
}

func hasUnreadDot(tt *myui.Tester, lang Lang, title string) bool {
	_, ok := tt.Find(sidebarUnreadDotLabel(lang, title))
	return ok
}

func absFloat32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

func TestSidebarUnreadLifecycleAndMenus(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	a := NewApp(mc, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	const (
		titleCodex = "Codex 流式输出与取消验证"
		titleLong  = "1000 条长会话虚拟化样本"
		titleEdge  = "WSS 证书轮换与断线补齐"
		rowCodex   = "Codex 流式输出与取消验证 · codex · 空闲"
		rowLong    = "1000 条长会话虚拟化样本 · claude · 空闲"
		rowEdge    = "WSS 证书轮换与断线补齐 · codex · 空闲"
	)
	keyCodex := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
	keyLong := client.SessionKey{HostID: "local-mac", SessionID: "sess-long-history"}
	keyEdge := client.SessionKey{HostID: "nas-linux", SessionID: "sess-remote-edge"}

	// Startup: idle mock sessions with completed turns show unread dots in place of elapsed times.
	for _, title := range []string{titleCodex, titleLong, titleEdge} {
		if !hasUnreadDot(tt, LangZH, title) {
			t.Fatalf("expected initial unread dot for completed session %q", title)
		}
	}
	codexRect, ok := tt.Find(rowCodex)
	if !ok {
		t.Fatalf("missing row %q", rowCodex)
	}
	codexDot, ok := findUnreadDotInRow(tt, LangZH, titleCodex, codexRect)
	if !ok {
		t.Fatalf("expected unread dot inside %q", rowCodex)
	}
	if tt.HasExactText("14分") {
		t.Fatalf("unread row %q should replace elapsed time with unread dot", rowCodex)
	}
	// Unread blue dot shares the trailing slot with draft and takes precedence while unread.
	if countTextOccurrences(tt.Texts(), "草稿") != 0 {
		t.Fatalf("expected unread dot to take precedence over preloaded draft badges on startup: %v", tt.Texts())
	}
	if diff := absFloat32(codexDot.Center().Y - codexRect.Center().Y); diff > 1.5 {
		t.Fatalf("unread dot %+v is not vertically centered in row %+v (dy=%.2f)", codexDot, codexRect, diff)
	}
	// Trailing unread dot sits at the far right edge of the row (inside sidebarRowFlatPadX).
	wantCenterX := codexRect.X + codexRect.W - sidebarRowFlatPadX - 8
	if diff := absFloat32(codexDot.Center().X - wantCenterX); diff > 1.5 {
		t.Fatalf("unread dot center X=%.2f, want %.2f (row=%+v, dot=%+v)", codexDot.Center().X, wantCenterX, codexRect, codexDot)
	}

	// Opening Codex (which has a preloaded draft) marks it read: unread dot gives way to draft badge in the same slot.
	if err := tt.Click(rowCodex); err != nil {
		t.Fatalf("open codex session: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "codex session opened", func() bool {
		return a.activeKey.Peek().SessionID == "sess-codex-stream"
	})
	tt.MoveTo(myui.Point{X: 800, Y: 400})
	settleFrames(tt)
	if hasUnreadDot(tt, LangZH, titleCodex) {
		t.Fatalf("expected unread dot cleared after opening %q", rowCodex)
	}
	codexRect, _ = tt.Find(rowCodex)
	codexDraft, ok := tt.Find("草稿")
	if !ok || !rectInside(codexDraft, codexRect) {
		t.Fatalf("expected draft badge in trailing slot after reading %q, got %+v inside %+v", rowCodex, codexDraft, codexRect)
	}
	if tt.HasExactText("14分") {
		t.Fatalf("draft badge should still occupy the time slot for %q", rowCodex)
	}
	// Clearing the draft restores elapsed time in the same trailing slot.
	a.draft.Set("")
	settleFrames(tt)
	if countTextOccurrences(tt.Texts(), "草稿") != 0 {
		t.Fatalf("expected draft badge cleared after emptying draft")
	}
	if !tt.HasExactText("14分") {
		t.Fatalf("expected elapsed time restored after clearing draft on %q, texts=%v", rowCodex, tt.Texts())
	}

	// Opening Long marks it read; completing a turn while Long is open and foreground keeps it read.
	if err := tt.Click(rowLong); err != nil {
		t.Fatalf("open long session: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "long session opened", func() bool {
		return a.activeKey.Peek() == keyLong
	})
	tt.MoveTo(myui.Point{X: 800, Y: 400})
	settleFrames(tt)
	if hasUnreadDot(tt, LangZH, titleLong) {
		t.Fatalf("expected long session read after click")
	}
	prevTurns := len(a.activeSess.Peek().TurnTimings)
	if err := mc.SendMessage(context.Background(), keyLong, "前台完成验证", client.SendOptions{}); err != nil {
		t.Fatalf("send foreground message: %v", err)
	}
	waitForUI(t, tt, 3*time.Second, "foreground turn finished", func() bool {
		s := a.activeSess.Peek()
		return s.Key() == keyLong && s.State == client.SessionIdle && len(s.TurnTimings) > prevTurns
	})
	settleFrames(tt)
	if hasUnreadDot(tt, LangZH, titleLong) {
		t.Fatalf("turn finished while session open in foreground must not mark unread")
	}

	// Switching away to Codex and finishing a turn on Long makes Long unread again.
	if err := tt.Click(rowCodex); err != nil {
		t.Fatalf("switch to codex: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "switch to codex", func() bool {
		return a.activeKey.Peek().SessionID == "sess-codex-stream"
	})
	settleFrames(tt)
	longBefore, _ := findSessionInList(a.sessionsByH.Peek()[keyLong.HostID], keyLong.SessionID)
	bgTurns := len(longBefore.TurnTimings)
	if err := mc.SendMessage(context.Background(), keyLong, "后台完成验证", client.SendOptions{}); err != nil {
		t.Fatalf("send background message: %v", err)
	}
	waitForUI(t, tt, 3*time.Second, "background turn finished on A while viewing B", func() bool {
		s, ok := findSessionInList(a.sessionsByH.Peek()[keyLong.HostID], keyLong.SessionID)
		return ok && s.State == client.SessionIdle && len(s.TurnTimings) > bgTurns
	})
	settleFrames(tt)
	longRect, ok := tt.Find(rowLong)
	if !ok {
		t.Fatalf("missing row %q after background finish", rowLong)
	}
	if _, ok := findUnreadDotInRow(tt, LangZH, titleLong, longRect); !ok {
		t.Fatalf("expected unread dot on %q after background turn completion", rowLong)
	}

	// Switching back to Long clears its unread dot.
	if err := tt.Click(rowLong); err != nil {
		t.Fatalf("switch back to long: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "switch back to long", func() bool {
		return a.activeKey.Peek() == keyLong
	})
	tt.MoveTo(myui.Point{X: 800, Y: 400})
	settleFrames(tt)
	if hasUnreadDot(tt, LangZH, titleLong) {
		t.Fatalf("expected unread dot cleared after switching back to %q", rowLong)
	}

	// Turn finishing on the active session while the window is inactive marks it unread until window regains focus.
	tt.SetWindowActive(false)
	settleFrames(tt)
	inactiveTurns := len(a.activeSess.Peek().TurnTimings)
	if err := mc.SendMessage(context.Background(), keyLong, "失焦窗口完成验证", client.SendOptions{}); err != nil {
		t.Fatalf("send message while window inactive: %v", err)
	}
	waitForUI(t, tt, 3*time.Second, "inactive window turn finished", func() bool {
		s := a.activeSess.Peek()
		return s.Key() == keyLong && s.State == client.SessionIdle && len(s.TurnTimings) > inactiveTurns
	})
	settleFrames(tt)
	if !hasUnreadDot(tt, LangZH, titleLong) {
		t.Fatalf("expected unread dot while window is inactive")
	}
	tt.SetWindowActive(true)
	settleFrames(tt)
	if hasUnreadDot(tt, LangZH, titleLong) {
		t.Fatalf("expected unread dot cleared when window returns to foreground")
	}

	// Right-click menu toggles "标为未读" / "标为已读" based on current state.
	if err := tt.RightClick(rowCodex); err != nil {
		t.Fatalf("right click read session: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText(sideMarkUnread[LangZH]) || tt.HasText(sideMarkRead[LangZH]) {
		t.Fatalf("expected %q for read session menu, texts=%v", sideMarkUnread[LangZH], tt.Texts())
	}
	if err := tt.Click(sideMarkUnread[LangZH]); err != nil {
		t.Fatalf("click mark unread: %v", err)
	}
	tt.MoveTo(myui.Point{X: 800, Y: 400})
	settleFrames(tt)
	codexRect, _ = tt.Find(rowCodex)
	if _, ok := findUnreadDotInRow(tt, LangZH, titleCodex, codexRect); !ok {
		t.Fatalf("expected unread dot after manual mark unread")
	}
	if tt.HasExactText("14分") {
		t.Fatal("manual unread should replace elapsed time with blue dot")
	}

	if err := tt.RightClick(rowCodex); err != nil {
		t.Fatalf("right click unread session: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText(sideMarkRead[LangZH]) || tt.HasText(sideMarkUnread[LangZH]) {
		t.Fatalf("expected %q for unread session menu, texts=%v", sideMarkRead[LangZH], tt.Texts())
	}
	if err := tt.Click(sideMarkRead[LangZH]); err != nil {
		t.Fatalf("click mark read: %v", err)
	}
	tt.MoveTo(myui.Point{X: 800, Y: 400})
	settleFrames(tt)
	if hasUnreadDot(tt, LangZH, titleCodex) {
		t.Fatalf("expected unread dot cleared after manual mark read")
	}

	// Right-clicking the currently active session to mark it unread keeps the dot visible.
	if err := tt.RightClick(rowLong); err != nil {
		t.Fatalf("right click active session: %v", err)
	}
	settleFrames(tt)
	if err := tt.Click(sideMarkUnread[LangZH]); err != nil {
		t.Fatalf("mark active session unread: %v", err)
	}
	tt.MoveTo(myui.Point{X: 800, Y: 400})
	settleFrames(tt)
	if !hasUnreadDot(tt, LangZH, titleLong) {
		t.Fatalf("expected active session to stay unread after manual mark")
	}

	// Sidebar view menu "全部已读" clears all unread dots (Long + Edge = 2) and shows count toast.
	if !hasUnreadDot(tt, LangZH, titleLong) || !hasUnreadDot(tt, LangZH, titleEdge) || hasUnreadDot(tt, LangZH, titleCodex) {
		t.Fatalf("expected exactly Long and Edge unread before mark-all-read")
	}
	if err := tt.Click(sideSidebarViewOptions[LangZH]); err != nil {
		t.Fatalf("open sidebar view menu: %v", err)
	}
	settleFrames(tt)
	if err := tt.Click(sideMarkAllRead[LangZH]); err != nil {
		t.Fatalf("click mark all read: %v", err)
	}
	settleFrames(tt)
	for _, title := range []string{titleCodex, titleLong, titleEdge} {
		if hasUnreadDot(tt, LangZH, title) {
			t.Fatalf("expected unread dot cleared for %q after mark all read", title)
		}
	}
	if !tt.HasText("已将 2 个会话标为已读") {
		t.Fatalf("expected mark-all-read count toast, texts=%v", tt.Texts())
	}
	if a.isUnreadPeek(client.Session{HostID: keyEdge.HostID, ID: keyEdge.SessionID}) || a.isUnreadPeek(client.Session{HostID: keyCodex.HostID, ID: keyCodex.SessionID}) {
		t.Fatal("expected all sessions read after mark-all-read")
	}

	// Clicking "全部已读" again when none are unread shows empty-count toast.
	if err := tt.Click(sideSidebarViewOptions[LangZH]); err != nil {
		t.Fatalf("reopen sidebar view menu: %v", err)
	}
	settleFrames(tt)
	if err := tt.Click(sideMarkAllRead[LangZH]); err != nil {
		t.Fatalf("click mark all read with 0 unread: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText(sideNoUnreadChats[LangZH]) {
		t.Fatalf("expected %q toast when no unread chats, texts=%v", sideNoUnreadChats[LangZH], tt.Texts())
	}

	// English labels and singular count toast.
	a.lang.Set(LangEN)
	a.markSessionUnread(keyEdge)
	settleFrames(tt)
	edgeRect, ok := tt.Find("WSS 证书轮换与断线补齐 · codex · Idle")
	if !ok {
		t.Fatalf("missing English edge row, texts=%v", tt.Texts())
	}
	if _, ok := findUnreadDotInRow(tt, LangEN, titleEdge, edgeRect); !ok {
		t.Fatalf("expected English Unread dot on edge row")
	}
	if err := tt.Click(sideSidebarViewOptions[LangEN]); err != nil {
		t.Fatalf("open English sidebar view menu: %v", err)
	}
	settleFrames(tt)
	if err := tt.Click(sideMarkAllRead[LangEN]); err != nil {
		t.Fatalf("click English mark all read: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText("Marked 1 chat as read") {
		t.Fatalf("expected English singular toast, texts=%v", tt.Texts())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
}

func TestSidebarUnreadPreservedAcrossPlacementAndClearedOnDelete(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	a := NewApp(mc, Options{Lang: LangZH})

	keyCodex := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
	keyLong := client.SessionKey{HostID: "local-mac", SessionID: "sess-long-history"}
	codexSess, ok := findSessionInList(a.sessionsByH.Peek()[keyCodex.HostID], keyCodex.SessionID)
	if !ok {
		t.Fatal("missing codex session")
	}
	longSess, ok := findSessionInList(a.sessionsByH.Peek()[keyLong.HostID], keyLong.SessionID)
	if !ok {
		t.Fatal("missing long session")
	}

	// Make Codex read and keep Long unread (also mark manually unread to test both ReadAt and Unread).
	a.markSessionRead(keyCodex, codexSess)
	a.markSessionUnread(keyLong)
	if a.isUnreadPeek(codexSess) || !a.isUnreadPeek(longSess) {
		t.Fatalf("unexpected initial read states: codexUnread=%v longUnread=%v", a.isUnreadPeek(codexSess), a.isUnreadPeek(longSess))
	}

	// Pin, unpin, snooze, wake, archive, unarchive must NOT alter read/unread state.
	for _, fn := range []func(){
		func() { a.placeSession(keyCodex, "pinned") },
		func() { a.placeSession(keyCodex, "") },
		func() { a.snooze(keyCodex, time.Now().Add(time.Hour)) },
		func() { a.snooze(keyCodex, time.Time{}) },
		func() { a.placeSession(keyCodex, "archived") },
		func() { a.placeSession(keyCodex, "") },
		func() { a.placeSession(keyLong, "pinned") },
		func() { a.placeSession(keyLong, "") },
		func() { a.snooze(keyLong, time.Now().Add(time.Hour)) },
		func() { a.snooze(keyLong, time.Time{}) },
		func() { a.placeSession(keyLong, "archived") },
		func() { a.placeSession(keyLong, "") },
	} {
		fn()
		if a.isUnreadPeek(codexSess) {
			t.Fatal("placement change unexpectedly turned read session unread")
		}
		if !a.isUnreadPeek(longSess) {
			t.Fatal("placement change unexpectedly cleared unread session")
		}
	}

	// Deleting a session cleans up its ReadAt and Unread entries.
	a.deleteSession(keyCodex)
	a.deleteSession(keyLong)
	p := a.sidebarPrefs.Peek()
	if slices.ContainsFunc(p.ReadAt, func(r client.SidebarRead) bool { return r.Key == keyCodex || r.Key == keyLong }) {
		t.Fatalf("deleted sessions still present in ReadAt: %+v", p.ReadAt)
	}
	if slices.Contains(p.Unread, keyCodex) || slices.Contains(p.Unread, keyLong) {
		t.Fatalf("deleted sessions still present in Unread: %+v", p.Unread)
	}

	// Device-side ReadAt/Unread also survive Engine organization projections and clear on delete.
	orgClient := &receiptClient{Client: client.NewMockClient(client.MockOptions{}), calls: make(chan int64, 4)}
	store := client.NewPrefsStore(t.TempDir())
	aOrg := NewApp(orgClient, Options{SidebarStore: store, Lang: LangZH})
	aOrg.organizations = map[string]*organizationState{
		"local-mac": {current: protocol.Organization{Revision: 1}},
	}
	aOrg.markSessionRead(keyCodex, codexSess)
	aOrg.markSessionUnread(keyLong)
	aOrg.projectOrganizations()
	if aOrg.isUnreadPeek(codexSess) || !aOrg.isUnreadPeek(longSess) {
		t.Fatalf("projectOrganizations clobbered device-side read state: %+v", aOrg.sidebarPrefs.Peek())
	}
	aOrg.deleteSession(keyCodex)
	aOrg.deleteSession(keyLong)
	pOrg := aOrg.sidebarPrefs.Peek()
	if slices.ContainsFunc(pOrg.ReadAt, func(r client.SidebarRead) bool { return r.Key == keyCodex || r.Key == keyLong }) {
		t.Fatalf("org client delete left ReadAt behind: %+v", pOrg.ReadAt)
	}
	if slices.Contains(pOrg.Unread, keyCodex) || slices.Contains(pOrg.Unread, keyLong) {
		t.Fatalf("org client delete left Unread behind: %+v", pOrg.Unread)
	}
}

func TestSidebarUnreadNarrowAndMobileLayout(t *testing.T) {
	t.Run("narrow sidebar aligns unread dot and transitions to draft in trailing slot", func(t *testing.T) {
		mc := client.NewMockClient(client.MockOptions{})
		clearMockDrafts(mc)
		targetKey := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
		mc.SaveDraft(targetKey, "窄侧栏草稿")
		a := NewApp(mc, Options{Lang: LangZH})
		a.sidebarWidth.Set(210)

		tt := newUITester(t, a.View, 1024, 760)
		defer tt.Close()
		settleFrames(tt)

		const (
			title    = "Codex 流式输出与取消验证"
			rowLabel = "Codex 流式输出与取消验证 · codex · 空闲"
		)
		row, ok := tt.Find(rowLabel)
		if !ok {
			t.Fatalf("missing narrow row %q", rowLabel)
		}
		dot, ok := findUnreadDotInRow(tt, LangZH, title, row)
		if !ok {
			t.Fatalf("expected unread dot in narrow row %q", rowLabel)
		}
		titleRect, ok := tt.Find(title)
		if !ok || !rectInside(titleRect, row) {
			t.Fatalf("title %q %+v not inside narrow row %+v", title, titleRect, row)
		}
		if titleRect.W < 40 {
			t.Fatalf("title crushed in narrow sidebar: title=%+v dot=%+v row=%+v", titleRect, dot, row)
		}
		if titleRect.X+titleRect.W > dot.X+1 {
			t.Fatalf("narrow row title overlaps unread dot: title=%+v dot=%+v", titleRect, dot)
		}
		if diff := absFloat32(dot.Center().Y - row.Center().Y); diff > 1.5 {
			t.Fatalf("narrow unread dot not vertically centered: dot=%+v row=%+v", dot, row)
		}
		// Marking the row read replaces the unread dot with the draft badge in the same trailing slot.
		codexSess, _ := findSessionInList(a.sessionsByH.Peek()[targetKey.HostID], targetKey.SessionID)
		a.markSessionRead(targetKey, codexSess)
		settleFrames(tt)
		if hasUnreadDot(tt, LangZH, title) {
			t.Fatalf("expected unread dot cleared after mark read in narrow row")
		}
		draftRect, ok := tt.Find("草稿")
		if !ok || !rectInside(draftRect, row) {
			t.Fatalf("expected draft badge in trailing slot after reading narrow row %q (got %+v)", rowLabel, draftRect)
		}
		titleRect, ok = tt.Find(title)
		if !ok || !rectInside(titleRect, row) {
			t.Fatalf("title %q %+v not inside narrow row %+v after draft badge transition", title, titleRect, row)
		}
		if titleRect.W < 40 {
			t.Fatalf("title crushed in narrow sidebar after draft transition: title=%+v draft=%+v row=%+v", titleRect, draftRect, row)
		}
		if titleRect.X+titleRect.W > draftRect.X+1 {
			t.Fatalf("narrow row title overlaps draft badge: title=%+v draft=%+v", titleRect, draftRect)
		}
		if diff := absFloat32(draftRect.Center().Y - row.Center().Y); diff > 1.5 {
			t.Fatalf("narrow draft badge not vertically centered: draft=%+v row=%+v", draftRect, row)
		}
		if u := tt.Untracked(); len(u) > 0 {
			t.Fatalf("unexpected untracked reads: %v", u)
		}
		if w := tt.OwnedWrites(); len(w) > 0 {
			t.Fatalf("unexpected owned writes: %v", w)
		}
	})

	t.Run("mobile home renders unread dot, clears on open, and supports mark unread", func(t *testing.T) {
		mc := client.NewMockClient(client.MockOptions{})
		a := NewApp(mc, Options{Lang: LangZH})

		tt := newUITester(t, a.View, 390, 844)
		defer tt.Close()
		tt.SetInsets(59, 0, 34, 0)
		settleFrames(tt)

		const (
			title    = "WSS 证书轮换与断线补齐"
			rowLabel = "WSS 证书轮换与断线补齐 · codex · 空闲"
		)
		row, ok := tt.Find(rowLabel)
		if !ok {
			t.Fatalf("missing mobile row %q", rowLabel)
		}
		dot, ok := findUnreadDotInRow(tt, LangZH, title, row)
		if !ok {
			t.Fatalf("expected unread dot on mobile row %q", rowLabel)
		}
		if dot.X+dot.W > 390 {
			t.Fatalf("mobile unread dot overflows viewport: %+v", dot)
		}
		titleRect, ok := tt.Find(title)
		if !ok || !rectInside(titleRect, row) {
			t.Fatalf("mobile title %q %+v not inside row %+v", title, titleRect, row)
		}
		if absFloat32(dot.Center().Y-titleRect.Center().Y) > 3 || dot.X < titleRect.X+titleRect.W-1 {
			t.Fatalf("expected mobile unread dot aligned trailing on Row 1 beside title: title=%+v dot=%+v", titleRect, dot)
		}

		// Opening the session marks it read; returning to mobile home removes the dot.
		if err := tt.Click(rowLabel); err != nil {
			t.Fatalf("open mobile session: %v", err)
		}
		waitForUI(t, tt, 2*time.Second, "mobile session opened", func() bool {
			return a.router.Path() != "/hosts"
		})
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)
		if err := tt.Click("返回"); err != nil {
			t.Fatalf("return to mobile home: %v", err)
		}
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)

		if hasUnreadDot(tt, LangZH, title) {
			t.Fatalf("expected mobile unread dot cleared after opening session")
		}

		// Long-press action sheet offers "标为未读" and restores the dot on mobile home.
		row, ok = tt.Find(rowLabel)
		if !ok {
			t.Fatalf("missing mobile row after return")
		}
		tt.FingerDown(row.Center())
		tt.Advance(700 * time.Millisecond)
		tt.FingerUp(row.Center())
		tt.Advance(20 * time.Millisecond)
		tt.Advance(500 * time.Millisecond)
		settleFrames(tt)
		if err := tt.Click(sideMarkUnread[LangZH]); err != nil {
			t.Fatalf("tap mobile mark unread: %v", err)
		}
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)
		row, _ = tt.Find(rowLabel)
		if _, ok := findUnreadDotInRow(tt, LangZH, title, row); !ok {
			t.Fatalf("expected mobile unread dot restored via action sheet")
		}

		if u := tt.Untracked(); len(u) > 0 {
			t.Fatalf("unexpected untracked reads: %v", u)
		}
		if w := tt.OwnedWrites(); len(w) > 0 {
			t.Fatalf("unexpected owned writes: %v", w)
		}
	})
}

func TestSidebarGroupSummary(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	clearMockDrafts(mc)
	a := NewApp(mc, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)
	// Project headers exist outside Activity mode only.
	p := a.sidebarPrefs.Peek()
	p.Recent = false
	a.saveSidebar(p)
	settleFrames(tt)

	host := "local-mac"
	now := time.Now()
	inShoal := func(sess client.Session) client.Session {
		sess.HostID, sess.WorkspaceID, sess.UpdatedAt = host, "ws-shoal", now
		return sess
	}
	inInfra := func(sess client.Session) client.Session {
		sess.HostID, sess.WorkspaceID, sess.UpdatedAt = host, "ws-infra", now
		return sess
	}
	approval := inShoal(client.Session{ID: "sum-apr", Title: "审批", State: client.SessionWaitingApproval})
	running := inShoal(client.Session{ID: "sum-run", Title: "运行", State: client.SessionRunning})
	fresh := inShoal(client.Session{ID: "sum-new", Title: "未读", State: client.SessionIdle})
	draft := inShoal(client.Session{ID: "sum-draft", Title: "草稿", State: client.SessionIdle, Draft: "半句话"})
	idle := inShoal(client.Session{ID: "sum-idle", Title: "闲置", State: client.SessionIdle})
	set := func(sessions ...client.Session) {
		t.Helper()
		a.sessionsByH.Set(map[string][]client.Session{host: sessions})
		settleFrames(tt)
	}

	// Nothing to summarize: the name stands alone.
	set(idle)
	for _, noun := range []string{"个等待确认", "个运行中", "个未读", "个草稿"} {
		if tt.HasText(noun) {
			t.Fatalf("idle project shows %q: %v", noun, tt.Texts())
		}
	}

	// One waiting, one running, one unread: compact semantic count badges (no middle-dot sentence) inside Shoal header.
	set(approval, running, fresh)
	a.markSessionUnread(fresh.Key())
	settleFrames(tt)
	shoalRow, ok := tt.Find("Shoal")
	if !ok {
		t.Fatal("missing Shoal header")
	}
	for _, want := range []string{"1 个等待确认", "1 个运行中", "1 个未读"} {
		badgeRect, ok := tt.Find(want)
		if !ok || !rectInside(badgeRect, shoalRow) {
			t.Fatalf("badge %q (%+v) not inside the Shoal header %+v: texts=%v", want, badgeRect, shoalRow, tt.Texts())
		}
	}

	// A draft badge appears beside the unread badge.
	set(approval, running, fresh, draft)
	if !tt.HasExactText("1 个草稿") {
		t.Fatalf("missing draft badge: %v", tt.Texts())
	}

	// Child sessions count where their parent sits, once, and get no row of their own.
	set(approval, running, fresh, draft,
		inInfra(client.Session{ID: "sum-parent-run", Title: "子任务", State: client.SessionIdle}),
		inInfra(client.Session{ID: "sum-child-run", Title: "运行中的子代理", State: client.SessionRunning, ParentSessionID: "sum-parent-run"}),
		inInfra(client.Session{ID: "sum-parent-apr", Title: "子审批", State: client.SessionIdle}),
		inInfra(client.Session{ID: "sum-child-apr", Title: "等待授权的子代理", State: client.SessionWaitingApproval, ParentSessionID: "sum-parent-apr"}),
	)
	if got := countTextOccurrences(tt.Texts(), "1 个等待确认"); got != 2 {
		t.Fatalf("waiting badge shown %d times, want 2 (Shoal + infra-tools): %v", got, tt.Texts())
	}
	if got := countTextOccurrences(tt.Texts(), "1 个运行中"); got != 2 {
		t.Fatalf("running badge shown %d times, want 2 (Shoal + infra-tools): %v", got, tt.Texts())
	}
	for _, child := range []string{"运行中的子代理", "等待授权的子代理"} {
		if tt.HasText(child) {
			t.Fatalf("child session %q got a row of its own", child)
		}
	}

	// A folded group keeps its summary badges.
	if err := tt.Click("infra-tools"); err != nil {
		t.Fatalf("fold infra-tools: %v", err)
	}
	tt.Advance(350 * time.Millisecond)
	settleFrames(tt)
	if got := countTextOccurrences(tt.Texts(), "1 个等待确认"); got != 2 {
		t.Fatalf("folded group lost its waiting summary badge: %v", tt.Texts())
	}
	if err := tt.Click("infra-tools"); err != nil {
		t.Fatalf("unfold infra-tools: %v", err)
	}
	tt.Advance(350 * time.Millisecond)
	settleFrames(tt)

	// Hovering a project header gives the summary badges' room to its "+".
	shoalRow, _ = tt.Find("Shoal")
	if err := tt.Hover("Shoal"); err != nil {
		t.Fatalf("hover Shoal header: %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if r, ok := tt.Find("1 个草稿"); !ok || (r.W > 0.5 && rectInside(r, shoalRow)) {
		t.Fatalf("summary badge %+v did not give way on hover (header=%+v)", r, shoalRow)
	}
	tt.MoveTo(myui.Point{X: 800, Y: 400})
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if r, ok := tt.Find("1 个草稿"); !ok || r.W < 14 || !rectInside(r, shoalRow) {
		t.Fatalf("summary badge %+v did not return inside header %+v after hover", r, shoalRow)
	}

	// A narrow sidebar shows only the waiting and unread dots (omitting draft/running counts).
	a.sidebarWidth.Set(210)
	settleFrames(tt)
	for _, text := range []string{"1 个草稿", "1 个运行中"} {
		if tt.HasText(text) {
			t.Fatalf("narrow sidebar still shows %q: %v", text, tt.Texts())
		}
	}
	if got := countTextOccurrences(tt.Texts(), "1 个等待确认"); got != 2 {
		t.Fatalf("waiting dot labels shown %d times, want one per project: %v", got, tt.Texts())
	}
	if !tt.HasExactText("1 个未读") {
		t.Fatalf("missing unread dot label: %v", tt.Texts())
	}
	shoalRow, _ = tt.Find("Shoal")
	if dot, ok := tt.Find("1 个等待确认"); !ok || !rectInside(dot, shoalRow) {
		t.Fatalf("waiting dot %+v not inside the Shoal header %+v", dot, shoalRow)
	}

	// English copy follows the language, drafts plural.
	a.sidebarWidth.Set(sidebarDefaultWidth)
	a.lang.Set(LangEN)
	settleFrames(tt)
	for _, want := range []string{"1 awaiting approval", "1 running", "1 unread", "1 draft"} {
		if !tt.HasExactText(want) {
			t.Fatalf("missing English summary badge %q: %v", want, tt.Texts())
		}
	}
	set(approval, running, fresh, draft, inShoal(client.Session{ID: "sum-draft-2", Title: "草稿二", State: client.SessionIdle, Draft: "另半句"}))
	if !tt.HasExactText("2 drafts") {
		t.Fatalf("missing plural drafts summary badge: %v", tt.Texts())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
}

type benchSidebarClient struct {
	client.Client
	hostID   string
	sessions []client.Session
}

func (c *benchSidebarClient) Sessions(hostID, workspaceID string) []client.Session {
	if hostID != c.hostID {
		return c.Client.Sessions(hostID, workspaceID)
	}
	if workspaceID == "" {
		return slices.Clone(c.sessions)
	}
	var out []client.Session
	for _, s := range c.sessions {
		if s.WorkspaceID == workspaceID {
			out = append(out, s)
		}
	}
	return out
}

func captureButtonPixels(t *testing.T, tt *myui.Tester, label string) []uint8 {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("button %q not found", label)
	}
	img := tt.Image()
	b := img.Bounds()
	x0 := max(b.Min.X, int(r.X))
	y0 := max(b.Min.Y, int(r.Y))
	x1 := min(b.Max.X, int(r.X+r.W))
	y1 := min(b.Max.Y, int(r.Y+r.H))
	if x1 <= x0 || y1 <= y0 {
		t.Fatalf("button %q has empty rect %+v", label, r)
	}
	out := make([]uint8, 0, (x1-x0)*(y1-y0)*4)
	for y := y0; y < y1; y++ {
		off := img.PixOffset(x0, y)
		out = append(out, img.Pix[off:off+(x1-x0)*4]...)
	}
	return out
}

func TestSidebarIncrementalUpdatePreservesRowsAndScroll(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	hosts := mock.Hosts()
	hostID := hosts[0].ID
	workspaces := mock.Workspaces(hostID)
	wsIDs := make([]string, 0, len(workspaces))
	for _, ws := range workspaces {
		wsIDs = append(wsIDs, ws.ID)
	}
	if len(wsIDs) == 0 {
		wsIDs = []string{""}
	}

	const total = 220
	base := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	sessions := make([]client.Session, total)
	for i := range sessions {
		id := fmt.Sprintf("inc-sess-%03d", i)
		sessions[i] = client.Session{
			HostID:      hostID,
			ID:          id,
			WorkspaceID: wsIDs[i%len(wsIDs)],
			Title:       fmt.Sprintf("Incremental Session %03d", i),
			Provider:    client.ProviderCodex,
			State:       client.SessionIdle,
			CreatedAt:   base.Add(time.Duration(i) * time.Minute),
			UpdatedAt:   base.Add(time.Duration(i) * time.Minute),
		}
	}
	bc := &benchSidebarClient{Client: mock, hostID: hostID, sessions: sessions}
	a := NewApp(bc, Options{Lang: LangEN})
	p := a.sidebarPrefs.Peek()
	p.Recent = false
	a.saveSidebar(p)

	var hostsNotified, workspacesNotified int
	tt := newUITester(t, func() {
		myui.Watch(func() int {
			_ = a.hosts.Get()
			hostsNotified++
			return hostsNotified
		}, func(_, _ int) {})
		myui.Watch(func() int {
			_ = a.workspacesByH.Get()
			workspacesNotified++
			return workspacesNotified
		}, func(_, _ int) {})
		a.View()
	}, 1280, 720)
	defer tt.Close()
	settleFrames(tt)

	// Scroll down into the list.
	firstTitle := fmt.Sprintf("Incremental Session %03d", total-1)
	first, ok := tt.Find(firstTitle)
	if !ok {
		t.Fatalf("missing top row %q", firstTitle)
	}
	tt.Scroll(first.Center(), 0, 480)
	settleFrames(tt)

	// Find an anchor row currently visible inside the viewport.
	var anchorTitle string
	var anchorRect myui.Rect
	for i := total - 1; i >= 0; i-- {
		title := fmt.Sprintf("Incremental Session %03d", i)
		if r, found := tt.Find(title); found && r.Y >= 80 && r.Y+r.H <= 640 {
			anchorTitle = title
			anchorRect = r
			break
		}
	}
	if anchorTitle == "" {
		t.Fatal("could not find visible scrolled anchor row")
	}

	// Snapshot element identities for all rendered rows and reset directory write counters.
	beforeRows := make(map[client.SessionKey]myui.Element, len(a.sidebarRows))
	for k, el := range a.sidebarRows {
		beforeRows[k] = el
	}
	if len(beforeRows) < total {
		t.Fatalf("expected at least %d rendered sidebar rows, got %d", total, len(beforeRows))
	}
	hostsBefore, wsBefore := hostsNotified, workspacesNotified

	// Dispatch single-session EventSessionUpdated changing both title and status.
	targetIdx := total / 2
	updated := sessions[targetIdx]
	updated.Title = "Incremental Target Updated"
	updated.State = client.SessionRunning
	bc.sessions[targetIdx] = updated
	sessCopy := updated
	a.applyEvent(client.Event{
		Kind:      client.EventSessionUpdated,
		HostID:    hostID,
		SessionID: updated.ID,
		Session:   &sessCopy,
	})
	settleFrames(tt)

	if !tt.HasText("Incremental Target Updated") {
		t.Fatalf("updated session title not rendered")
	}
	if hostsNotified != hostsBefore {
		t.Fatalf("a.hosts was unexpectedly notified on EventSessionUpdated (%d -> %d)", hostsBefore, hostsNotified)
	}
	if workspacesNotified != wsBefore {
		t.Fatalf("a.workspacesByH was unexpectedly notified on EventSessionUpdated (%d -> %d)", wsBefore, workspacesNotified)
	}

	// Verify untouched rows (and the updated row itself) kept exact myui.Element identity.
	for k, prevEl := range beforeRows {
		curEl, exists := a.sidebarRows[k]
		if !exists {
			t.Fatalf("row %v disappeared from a.sidebarRows after single-session update", k)
		}
		if curEl != prevEl {
			t.Fatalf("row %v was recreated instead of preserved incrementally", k)
		}
	}

	// Verify scroll offset was preserved.
	if afterRect, found := tt.Find(anchorTitle); !found || afterRect.Y != anchorRect.Y {
		t.Fatalf("scroll offset changed for %q: %v -> %v", anchorTitle, anchorRect, afterRect)
	}

	// Also verify refreshDirectory skips unchanged hosts/workspacesByH writes.
	a.refreshDirectory()
	settleFrames(tt)
	if hostsNotified != hostsBefore {
		t.Fatalf("refreshDirectory rewrote unchanged a.hosts (%d -> %d)", hostsBefore, hostsNotified)
	}
	if workspacesNotified != wsBefore {
		t.Fatalf("refreshDirectory rewrote unchanged a.workspacesByH (%d -> %d)", wsBefore, workspacesNotified)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
}

func TestSidebarIncrementalEdgeCases(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	hosts := mock.Hosts()
	hostID := hosts[0].ID
	workspaces := mock.Workspaces(hostID)
	wsID := ""
	if len(workspaces) > 0 {
		wsID = workspaces[0].ID
	}

	base := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	s1 := client.Session{HostID: hostID, ID: "edge-1", WorkspaceID: wsID, Title: "Alpha", Provider: client.ProviderCodex, State: client.SessionIdle, CreatedAt: base, UpdatedAt: base.Add(3 * time.Minute)}
	s2 := client.Session{HostID: hostID, ID: "edge-2", WorkspaceID: wsID, Title: "Beta", Provider: client.ProviderCodex, State: client.SessionIdle, CreatedAt: base, UpdatedAt: base.Add(2 * time.Minute)}
	s3 := client.Session{HostID: hostID, ID: "edge-3", WorkspaceID: wsID, Title: "Gamma", Provider: client.ProviderCodex, State: client.SessionIdle, CreatedAt: base, UpdatedAt: base.Add(1 * time.Minute)}
	child := client.Session{HostID: hostID, ID: "edge-child", ParentSessionID: "edge-1", WorkspaceID: wsID, Title: "Subagent", Provider: client.ProviderCodex, State: client.SessionIdle, CreatedAt: base, UpdatedAt: base}

	bc := &benchSidebarClient{Client: mock, hostID: hostID, sessions: []client.Session{s1, s2, s3, child}}
	a := NewApp(bc, Options{Lang: LangEN})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	// 1. Reorder on UpdatedAt change preserves element identity for all rows while moving s3 above s1.
	el1 := a.sidebarRows[s1.Key()]
	el2 := a.sidebarRows[s2.Key()]
	el3 := a.sidebarRows[s3.Key()]
	if !el1.Valid() || !el2.Valid() || !el3.Valid() {
		t.Fatal("expected initial rows to be valid")
	}
	s3.UpdatedAt = base.Add(10 * time.Minute)
	bc.sessions[2] = s3
	s3Copy := s3
	a.applyEvent(client.Event{Kind: client.EventSessionUpdated, HostID: hostID, SessionID: s3.ID, Session: &s3Copy})
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)

	if a.sidebarRows[s1.Key()] != el1 || a.sidebarRows[s2.Key()] != el2 || a.sidebarRows[s3.Key()] != el3 {
		t.Fatal("reordering within same group should preserve keyed row element identity")
	}
	r3, ok3 := tt.Find("Gamma")
	r1, ok1 := tt.Find("Alpha")
	if !ok3 || !ok1 || !(r3.Y < r1.Y) {
		t.Fatalf("expected Gamma above Alpha after UpdatedAt bump: Gamma=%v Alpha=%v", r3, r1)
	}

	// 2. Subagent state update propagates to parent approval state and badge.
	child.State = client.SessionWaitingApproval
	bc.sessions[3] = child
	childCopy := child
	a.applyEvent(client.Event{Kind: client.EventSessionUpdated, HostID: hostID, SessionID: child.ID, Session: &childCopy})
	settleFrames(tt)
	if !tt.HasText("Alpha · codex · Approval") {
		t.Fatalf("parent row label did not reflect child waiting approval: %v", tt.Texts())
	}
	child.State = client.SessionIdle
	bc.sessions[3] = child
	childCopy = child
	a.applyEvent(client.Event{Kind: client.EventSessionUpdated, HostID: hostID, SessionID: child.ID, Session: &childCopy})
	settleFrames(tt)
	if !tt.HasText("Alpha · codex · Idle") {
		t.Fatalf("parent row label did not return to idle after child finished: %v", tt.Texts())
	}

	// 3. Shelf movement in Activity + WorkingShelf mode.
	p := a.sidebarPrefs.Peek()
	p.Recent = true
	p.WorkingShelf = true
	p.OpenShelves = []string{"working"}
	a.saveSidebar(p)
	settleFrames(tt)

	s2.State = client.SessionRunning
	bc.sessions[1] = s2
	s2Copy := s2
	a.applyEvent(client.Event{Kind: client.EventSessionUpdated, HostID: hostID, SessionID: s2.ID, Session: &s2Copy})
	settleFrames(tt)
	if !tt.HasText("Working") || !tt.HasText("Beta · codex · Working") {
		t.Fatalf("expected Beta in Working shelf: %v", tt.Texts())
	}

	// 4. Removing a session prunes its stale per-session signal from a.sidebarSessions.
	removedKey := s3.Key()
	if _, ok := a.sidebarSessions[removedKey]; !ok {
		t.Fatalf("expected %v in a.sidebarSessions before removal", removedKey)
	}
	bc.sessions = []client.Session{s1, s2, child}
	a.refreshDirectory()
	settleFrames(tt)
	if _, ok := a.sidebarSessions[removedKey]; ok {
		t.Fatalf("stale signal for removed session %v leaked in a.sidebarSessions", removedKey)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
}

func BenchmarkSidebarSingleSessionUpdate200(b *testing.B) {
	mock := client.NewMockClient(client.MockOptions{})
	hosts := mock.Hosts()
	hostID := hosts[0].ID
	workspaces := mock.Workspaces(hostID)
	wsIDs := make([]string, 0, len(workspaces))
	for _, ws := range workspaces {
		wsIDs = append(wsIDs, ws.ID)
	}
	if len(wsIDs) == 0 {
		wsIDs = []string{""}
	}

	const total = 220
	base := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	sessions := make([]client.Session, total)
	for i := range sessions {
		id := fmt.Sprintf("bench-sess-%03d", i)
		sessions[i] = client.Session{
			HostID:      hostID,
			ID:          id,
			WorkspaceID: wsIDs[i%len(wsIDs)],
			Title:       fmt.Sprintf("Bench Session %03d", i),
			Provider:    client.ProviderCodex,
			State:       client.SessionIdle,
			CreatedAt:   base.Add(time.Duration(i) * time.Minute),
			UpdatedAt:   base.Add(time.Duration(i) * time.Minute),
		}
	}
	bc := &benchSidebarClient{Client: mock, hostID: hostID, sessions: sessions}
	a := NewApp(bc, Options{Lang: LangEN})
	tt := newUITester(b, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	targetIdx := total / 2
	target := sessions[targetIdx]

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if i%2 == 0 {
			target.State = client.SessionRunning
			target.Title = fmt.Sprintf("Bench Session %03d (run %d)", targetIdx, i)
		} else {
			target.State = client.SessionIdle
			target.Title = fmt.Sprintf("Bench Session %03d (idle %d)", targetIdx, i)
		}
		bc.sessions[targetIdx] = target
		sessCopy := target
		a.applyEvent(client.Event{
			Kind:      client.EventSessionUpdated,
			HostID:    hostID,
			SessionID: target.ID,
			Session:   &sessCopy,
		})
		tt.Frame()
		tt.Frame()
	}
}

func TestSidebarThemeToggle(t *testing.T) {
	// Reference button pixels for explicit dark (icSun) and light (icMoon) themes.
	refPixels := func(mode ThemeMode, label string) []uint8 {
		mc := client.NewMockClient(client.MockOptions{})
		a := NewApp(mc, Options{Theme: mode, Lang: LangZH})
		tt := newUITester(t, a.View, 1280, 800)
		defer tt.Close()
		settleFrames(tt)
		return captureButtonPixels(t, tt, label)
	}
	wantDarkBtn := refPixels(ThemeDark, "切换到浅色模式")
	wantLightBtn := refPixels(ThemeLight, "切换到深色模式")
	if slices.Equal(wantDarkBtn, wantLightBtn) {
		t.Fatal("expected dark and light theme toggle buttons to render differently")
	}

	t.Run("ThemeSystem on dark OS", func(t *testing.T) {
		var saved []string
		mc := client.NewMockClient(client.MockOptions{})
		a := NewApp(mc, Options{
			Theme: ThemeSystem,
			Lang:  LangZH,
			SetAppPrefs: func(p client.AppPrefs) error {
				saved = append(saved, p.Theme)
				return nil
			},
		})
		tt := newUITester(t, a.View, 1280, 800)
		defer tt.Close()
		tt.SetDark(true)
		settleFrames(tt)

		if a.themeMode.Peek() != ThemeSystem {
			t.Fatalf("initial themeMode = %v, want ThemeSystem", a.themeMode.Peek())
		}
		if a.ctx == nil || a.ctx.Theme() == nil || !a.ctx.Theme().Dark {
			t.Fatalf("expected resolved dark theme on dark OS")
		}
		if _, ok := tt.AccessByRole(myui.RoleButton, "切换到浅色模式"); !ok {
			t.Fatalf("expected initial label %q on dark OS", "切换到浅色模式")
		}
		if got := captureButtonPixels(t, tt, "切换到浅色模式"); !slices.Equal(got, wantDarkBtn) {
			t.Fatal("expected ThemeSystem on dark OS to render icSun matching ThemeDark")
		}

		// First click flips immediately to light and persists via setAppPrefs.
		if err := tt.Click("切换到浅色模式"); err != nil {
			t.Fatalf("first click on theme toggle: %v", err)
		}
		settleFrames(tt)

		if a.themeMode.Peek() != ThemeLight {
			t.Fatalf("after first click themeMode = %v, want ThemeLight", a.themeMode.Peek())
		}
		if a.ctx.Theme().Dark {
			t.Fatal("after first click expected light resolved theme")
		}
		if _, ok := tt.AccessByRole(myui.RoleButton, "切换到深色模式"); !ok {
			t.Fatalf("expected label %q after switching to light", "切换到深色模式")
		}
		tt.ClickAt(myui.Point{X: 800, Y: 400})
		settleFrames(tt)
		if got := captureButtonPixels(t, tt, "切换到深色模式"); !slices.Equal(got, wantLightBtn) {
			t.Fatal("expected icMoon after switching to light")
		}
		if !slices.Equal(saved, []string{"light"}) {
			t.Fatalf("saved themes = %v, want [light]", saved)
		}

		// Second click flips back to dark and persists.
		if err := tt.Click("切换到深色模式"); err != nil {
			t.Fatalf("second click on theme toggle: %v", err)
		}
		settleFrames(tt)

		if a.themeMode.Peek() != ThemeDark || !a.ctx.Theme().Dark {
			t.Fatalf("after second click themeMode=%v dark=%v, want ThemeDark/true", a.themeMode.Peek(), a.ctx.Theme().Dark)
		}
		if !slices.Equal(saved, []string{"light", "dark"}) {
			t.Fatalf("saved themes = %v, want [light dark]", saved)
		}
		if u := tt.Untracked(); len(u) > 0 {
			t.Fatalf("unexpected untracked reads: %v", u)
		}
		if w := tt.OwnedWrites(); len(w) > 0 {
			t.Fatalf("unexpected owned writes: %v", w)
		}
	})

	t.Run("ThemeSystem on light OS", func(t *testing.T) {
		var saved []string
		mc := client.NewMockClient(client.MockOptions{})
		a := NewApp(mc, Options{
			Theme: ThemeSystem,
			Lang:  LangZH,
			SetAppPrefs: func(p client.AppPrefs) error {
				saved = append(saved, p.Theme)
				return nil
			},
		})
		tt := newUITester(t, a.View, 1280, 800)
		defer tt.Close()
		tt.SetDark(false)
		settleFrames(tt)

		if a.themeMode.Peek() != ThemeSystem || a.ctx.Theme().Dark {
			t.Fatalf("expected ThemeSystem with light resolved theme, got mode=%v dark=%v", a.themeMode.Peek(), a.ctx.Theme().Dark)
		}
		if _, ok := tt.AccessByRole(myui.RoleButton, "切换到深色模式"); !ok {
			t.Fatalf("expected initial label %q on light OS", "切换到深色模式")
		}
		if got := captureButtonPixels(t, tt, "切换到深色模式"); !slices.Equal(got, wantLightBtn) {
			t.Fatal("expected ThemeSystem on light OS to render icMoon matching ThemeLight")
		}

		// OS appearance flips while in ThemeSystem: label and icon update reactively.
		tt.SetDark(true)
		settleFrames(tt)
		if _, ok := tt.AccessByRole(myui.RoleButton, "切换到浅色模式"); !ok {
			t.Fatalf("expected label to reactively update to %q when OS turns dark", "切换到浅色模式")
		}
		if got := captureButtonPixels(t, tt, "切换到浅色模式"); !slices.Equal(got, wantDarkBtn) {
			t.Fatal("expected icon to reactively update to icSun when OS turns dark")
		}
		tt.SetDark(false)
		settleFrames(tt)
		if _, ok := tt.AccessByRole(myui.RoleButton, "切换到深色模式"); !ok {
			t.Fatalf("expected label to reactively return to %q when OS turns light", "切换到深色模式")
		}

		// First click flips immediately to dark and persists via setAppPrefs.
		if err := tt.Click("切换到深色模式"); err != nil {
			t.Fatalf("first click on theme toggle: %v", err)
		}
		settleFrames(tt)

		if a.themeMode.Peek() != ThemeDark || !a.ctx.Theme().Dark {
			t.Fatalf("after first click themeMode=%v dark=%v, want ThemeDark/true", a.themeMode.Peek(), a.ctx.Theme().Dark)
		}
		if _, ok := tt.AccessByRole(myui.RoleButton, "切换到浅色模式"); !ok {
			t.Fatalf("expected label %q after switching to dark", "切换到浅色模式")
		}
		if !slices.Equal(saved, []string{"dark"}) {
			t.Fatalf("saved themes = %v, want [dark]", saved)
		}

		// English labels follow resolved theme as well.
		a.lang.Set(LangEN)
		settleFrames(tt)
		if _, ok := tt.AccessByRole(myui.RoleButton, "Switch to light mode"); !ok {
			t.Fatalf("expected English label %q in dark mode", "Switch to light mode")
		}
		if err := tt.Click("Switch to light mode"); err != nil {
			t.Fatalf("click English theme toggle: %v", err)
		}
		settleFrames(tt)
		if _, ok := tt.AccessByRole(myui.RoleButton, "Switch to dark mode"); !ok {
			t.Fatalf("expected English label %q in light mode", "Switch to dark mode")
		}
		if !slices.Equal(saved, []string{"dark", "light"}) {
			t.Fatalf("saved themes = %v, want [dark light]", saved)
		}

		if u := tt.Untracked(); len(u) > 0 {
			t.Fatalf("unexpected untracked reads: %v", u)
		}
		if w := tt.OwnedWrites(); len(w) > 0 {
			t.Fatalf("unexpected owned writes: %v", w)
		}
	})
}

func pixelsHaveVariation(px []uint8) bool {
	if len(px) < 8 {
		return false
	}
	r0, g0, b0, a0 := px[0], px[1], px[2], px[3]
	for i := 4; i+3 < len(px); i += 4 {
		if px[i] != r0 || px[i+1] != g0 || px[i+2] != b0 || px[i+3] != a0 {
			return true
		}
	}
	return false
}

func TestSidebarNoHoverTouchActions(t *testing.T) {
	now := time.Now()
	const hostID = "local-mac"
	inShoal := func(sess client.Session) client.Session {
		sess.HostID = hostID
		sess.WorkspaceID = "ws-shoal"
		sess.Provider = client.ProviderCodex
		if sess.UpdatedAt.IsZero() {
			sess.UpdatedAt = now
		}
		return sess
	}
	inInfra := func(sess client.Session) client.Session {
		sess.HostID = hostID
		sess.WorkspaceID = "ws-infra"
		sess.Provider = client.ProviderCodex
		if sess.UpdatedAt.IsZero() {
			sess.UpdatedAt = now
		}
		return sess
	}

	activeIdle := inShoal(client.Session{ID: "nh-active", Title: "Active Idle Session", State: client.SessionIdle, UpdatedAt: now})
	otherIdle := inShoal(client.Session{ID: "nh-other-idle", Title: "Archive Target Session", State: client.SessionIdle, UpdatedAt: now.Add(-time.Minute)})
	running := inShoal(client.Session{ID: "nh-running", Title: "Running Session", State: client.SessionRunning, UpdatedAt: now.Add(-2 * time.Minute)})
	approval := inShoal(client.Session{ID: "nh-approval", Title: "Approval Session", State: client.SessionWaitingApproval, UpdatedAt: now.Add(-3 * time.Minute)})
	errored := inShoal(client.Session{ID: "nh-error", Title: "Error Session", State: client.SessionError, UpdatedAt: now.Add(-4 * time.Minute)})
	unread := inShoal(client.Session{ID: "nh-unread", Title: "Unread Session", State: client.SessionIdle, UpdatedAt: now.Add(-5 * time.Minute)})
	draftSess := inShoal(client.Session{ID: "nh-draft", Title: "Draft Session", State: client.SessionIdle, Draft: "unsent text", UpdatedAt: now.Add(-6 * time.Minute)})
	sleeping := inShoal(client.Session{ID: "nh-sleep", Title: "Sleeping Session", State: client.SessionIdle, UpdatedAt: now.Add(-7 * time.Minute)})
	archived := inShoal(client.Session{ID: "nh-archived", Title: "Archived Session", State: client.SessionIdle, UpdatedAt: now.Add(-8 * time.Minute)})
	infraSess := inInfra(client.Session{ID: "nh-infra", Title: "Infra Session", State: client.SessionIdle, UpdatedAt: now.Add(-9 * time.Minute)})

	base := client.NewMockClient(client.MockOptions{})
	c := &benchSidebarClient{
		Client:   base,
		hostID:   hostID,
		sessions: []client.Session{activeIdle, otherIdle, running, approval, errored, unread, draftSess, sleeping, archived, infraSess},
	}
	a := NewApp(c, Options{Lang: LangEN})
	a.sidebarPrefs.Set(client.SidebarPrefs{
		ShowArchived: true,
		OpenShelves:  []string{"sleep", "archived"},
		Unread:       []client.SessionKey{unread.Key()},
		Snoozed:      []client.SidebarSnooze{{Key: sleeping.Key(), Until: now.Add(time.Hour)}},
		Archived:     []client.SessionKey{archived.Key()},
		Folded:       []client.SidebarGroupKey{{Host: hostID, Workspace: "ws-infra"}},
	})
	a.selectSession(activeIdle.Key(), false)

	// Tablet split-view width (640-959 DIP) with NoHover enabled.
	tt := newUITester(t, a.View, 820, 800)
	defer tt.Close()
	tt.SetPreferences(myui.Preferences{NoHover: true})
	settleFrames(tt)

	// 1. Project header height is 40 DIP, '+' button is >= 36x36 DIP and visibly rendered without hover,
	//    and compact summary dots stay visible beside '+' (instead of text summary).
	shoalHeader, ok := tt.Find("Shoal")
	if !ok {
		t.Fatal("missing Shoal project header")
	}
	if shoalHeader.H != 40 {
		t.Fatalf("Shoal header height = %.1f, want 40", shoalHeader.H)
	}
	shoalPlus, ok := tt.Find("New session · Shoal")
	if !ok {
		t.Fatal("missing Shoal '+' button")
	}
	if shoalPlus.W < 36 || shoalPlus.H < 36 {
		t.Fatalf("Shoal '+' bounds = %+v, want >= 36x36", shoalPlus)
	}
	if !pixelsHaveVariation(captureButtonPixels(t, tt, "New session · Shoal")) {
		t.Fatal("Shoal '+' button appears invisible under NoHover (expected opacity 1)")
	}
	if dot, ok := tt.Find("2 awaiting approval"); !ok || !rectInside(dot, shoalHeader) {
		t.Fatalf("expected compact awaiting-approval dot inside Shoal header, got ok=%v rect=%+v header=%+v", ok, dot, shoalHeader)
	}
	if dot, ok := tt.Find("1 unread"); !ok || !rectInside(dot, shoalHeader) {
		t.Fatalf("expected compact unread dot inside Shoal header, got ok=%v rect=%+v header=%+v", ok, dot, shoalHeader)
	}
	if tt.HasText("1 awaiting approval · 1 running") {
		t.Fatalf("NoHover header should show compact dots instead of text summary: %v", tt.Texts())
	}

	// 2. Clicking '+' on a folded project unfolds it and starts a new session without re-folding.
	infraKey := client.SidebarGroupKey{Host: hostID, Workspace: "ws-infra"}
	if !slices.Contains(a.sidebarPrefs.Peek().Folded, infraKey) {
		t.Fatal("expected infra-tools to start folded")
	}
	infraPlus, ok := tt.Find("New session · infra-tools")
	if !ok {
		t.Fatal("missing infra-tools '+' button")
	}
	if infraPlus.W < 36 || infraPlus.H < 36 {
		t.Fatalf("infra-tools '+' bounds = %+v, want >= 36x36", infraPlus)
	}
	tt.ClickAt(infraPlus.Center())
	settleFrames(tt)
	if slices.Contains(a.sidebarPrefs.Peek().Folded, infraKey) {
		t.Fatal("clicking '+' on folded project re-folded or left it folded")
	}
	if got := a.draftWorkspaceID.Peek(); got != "ws-infra" {
		t.Fatalf("draftWorkspaceID after clicking infra '+' = %q, want ws-infra", got)
	}

	// Re-select activeIdle so we can verify archive/unarchive do not switch active session.
	a.activeKey.Set(activeIdle.Key())
	a.activeSess.Set(activeIdle)
	settleFrames(tt)

	// 3. Eligible session rows have height >= 44 DIP and persistently show 36x36 Archive button
	//    side-by-side with status icons, unread dot, and draft badge.
	eligibleRows := []struct {
		rowLabel   string
		title      string
		checkExtra func(t *testing.T, rowBounds myui.Rect)
	}{
		{
			rowLabel: "Running Session · codex · Working",
			title:    "Running Session",
		},
		{
			rowLabel: "Approval Session · codex · Approval",
			title:    "Approval Session",
		},
		{
			rowLabel: "Error Session · codex · Error",
			title:    "Error Session",
		},
		{
			rowLabel: "Unread Session · codex · Idle",
			title:    "Unread Session",
			checkExtra: func(t *testing.T, rowBounds myui.Rect) {
				if dot, ok := tt.Find(sidebarUnreadDotLabel(LangEN, "Unread Session")); !ok || !rectInside(dot, rowBounds) {
					t.Fatalf("unread dot missing beside archive button: ok=%v dot=%+v row=%+v", ok, dot, rowBounds)
				}
			},
		},
		{
			rowLabel: "Draft Session · codex · Idle",
			title:    "Draft Session",
			checkExtra: func(t *testing.T, rowBounds myui.Rect) {
				if badge, ok := tt.Find("Draft"); !ok || !rectInside(badge, rowBounds) {
					t.Fatalf("draft badge missing beside archive button: ok=%v badge=%+v row=%+v", ok, badge, rowBounds)
				}
			},
		},
	}
	for _, tc := range eligibleRows {
		rowBounds, ok := tt.Find(tc.rowLabel)
		if !ok {
			t.Fatalf("missing session row %q", tc.rowLabel)
		}
		if rowBounds.H < 44 {
			t.Fatalf("row %q height = %.1f, want >= 44", tc.rowLabel, rowBounds.H)
		}
		btnLabel := "Archive · " + tc.title
		btnBounds, ok := tt.Find(btnLabel)
		if !ok || !rectInside(btnBounds, rowBounds) {
			t.Fatalf("row %q missing visible Archive button %q: ok=%v btn=%+v row=%+v", tc.rowLabel, btnLabel, ok, btnBounds, rowBounds)
		}
		if btnBounds.W < 36 || btnBounds.H < 36 {
			t.Fatalf("row %q Archive button bounds = %+v, want >= 36x36", tc.rowLabel, btnBounds)
		}
		if tc.checkExtra != nil {
			tc.checkExtra(t, rowBounds)
		}
	}

	// 4. Clicking Archive on a non-active idle session archives it without switching active session.
	targetBtn, ok := tt.Find("Archive · Archive Target Session")
	if !ok {
		t.Fatal("missing Archive Target Session archive button")
	}
	tt.ClickAt(targetBtn.Center())
	settleFrames(tt)
	if !slices.Contains(a.sidebarPrefs.Peek().Archived, otherIdle.Key()) {
		t.Fatal("clicking Archive button did not archive target session")
	}
	if got := a.activeKey.Peek(); got != activeIdle.Key() {
		t.Fatalf("activeKey changed to %+v after clicking Archive, want %+v", got, activeIdle.Key())
	}

	// 5. Archived shelf rows show 36x36 Unarchive button, and clicking restores without switching active session.
	archivedRow, ok := tt.Find("Archived Session · codex · Idle")
	if !ok {
		t.Fatal("missing Archived Session row")
	}
	if archivedRow.H < 44 {
		t.Fatalf("Archived Session row height = %.1f, want >= 44", archivedRow.H)
	}
	unarchiveBtn, ok := tt.Find("Unarchive · Archived Session")
	if !ok || !rectInside(unarchiveBtn, archivedRow) {
		t.Fatalf("Archived Session missing Unarchive button: ok=%v btn=%+v row=%+v", ok, unarchiveBtn, archivedRow)
	}
	if unarchiveBtn.W < 36 || unarchiveBtn.H < 36 {
		t.Fatalf("Unarchive button bounds = %+v, want >= 36x36", unarchiveBtn)
	}
	tt.ClickAt(unarchiveBtn.Center())
	settleFrames(tt)
	if slices.Contains(a.sidebarPrefs.Peek().Archived, archived.Key()) {
		t.Fatal("clicking Unarchive button did not restore archived session")
	}
	if got := a.activeKey.Peek(); got != activeIdle.Key() {
		t.Fatalf("activeKey changed to %+v after clicking Unarchive, want %+v", got, activeIdle.Key())
	}

	// 6. Sleeping, deleting, and stopping rows must NOT render Archive buttons.
	if _, ok := tt.Find("Sleeping Session · codex · Idle"); !ok {
		t.Fatal("missing Sleeping Session row")
	}
	if _, ok := tt.Find("Archive · Sleeping Session"); ok {
		t.Fatal("sleeping session should not render Archive button")
	}

	a.deletingSignal.Set(map[client.SessionKey]struct{}{draftSess.Key(): {}})
	settleFrames(tt)
	if _, ok := tt.Find("Archive · Draft Session"); ok {
		t.Fatal("deleting session should not render Archive button")
	}
	a.deletingSignal.Set(map[client.SessionKey]struct{}{})

	a.stoppingSignal.Set(map[client.SessionKey]struct{}{draftSess.Key(): {}})
	settleFrames(tt)
	if _, ok := tt.Find("Archive · Draft Session"); ok {
		t.Fatal("stopping session should not render Archive button")
	}
	a.stoppingSignal.Set(map[client.SessionKey]struct{}{})
	settleFrames(tt)

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
}

func TestSidebarHoverPreservedWhenNoHoverFalse(t *testing.T) {
	now := time.Now()
	const hostID = "local-mac"
	sess := client.Session{
		ID:          "desk-idle",
		HostID:      hostID,
		WorkspaceID: "ws-shoal",
		Provider:    client.ProviderCodex,
		State:       client.SessionIdle,
		Title:       "Desktop Idle Session",
		UpdatedAt:   now,
	}
	base := client.NewMockClient(client.MockOptions{})
	c := &benchSidebarClient{Client: base, hostID: hostID, sessions: []client.Session{sess}}
	a := NewApp(c, Options{Lang: LangEN})
	a.sidebarPrefs.Set(client.SidebarPrefs{})

	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	tt.SetPreferences(myui.Preferences{NoHover: false})
	settleFrames(tt)

	// Header remains 30 DIP with 24x24 hit-target '+' button invisible until hovered.
	shoalHeader, ok := tt.Find("Shoal")
	if !ok {
		t.Fatal("missing Shoal header")
	}
	if shoalHeader.H != 30 {
		t.Fatalf("desktop Shoal header height = %.1f, want 30", shoalHeader.H)
	}
	shoalPlus, ok := tt.Find("New session · Shoal")
	if !ok {
		t.Fatal("missing Shoal '+' button")
	}
	if shoalPlus.W != minTargetSize || shoalPlus.H != minTargetSize {
		t.Fatalf("desktop Shoal '+' bounds = %+v, want %dx%d", shoalPlus, minTargetSize, minTargetSize)
	}
	if pixelsHaveVariation(captureButtonPixels(t, tt, "New session · Shoal")) {
		t.Fatal("desktop Shoal '+' button should be hidden (opacity 0) before hover")
	}

	// Compact session row remains 30 DIP and keeps 24x24 hit-target Archive button in the focus tree (opacity 0 until hovered/focused).
	rowLabel := "Desktop Idle Session · codex · Idle"
	rowBounds, ok := tt.Find(rowLabel)
	if !ok {
		t.Fatal("missing desktop session row")
	}
	if rowBounds.H != 30 {
		t.Fatalf("desktop compact session row height = %.1f, want 30", rowBounds.H)
	}
	archiveBtn, ok := tt.Find("Archive · Desktop Idle Session")
	if !ok || !rectInside(archiveBtn, rowBounds) {
		t.Fatalf("desktop session row should keep Archive button mounted in focus tree: ok=%v btn=%+v row=%+v", ok, archiveBtn, rowBounds)
	}
	if archiveBtn.W != minTargetSize || archiveBtn.H != minTargetSize {
		t.Fatalf("desktop Archive button bounds = %+v, want %dx%d", archiveBtn, minTargetSize, minTargetSize)
	}
	idleArchivePixels := captureButtonPixels(t, tt, "Archive · Desktop Idle Session")

	// Hovering session row reveals 24x24 hit-target Archive button.
	if err := tt.Hover(rowLabel); err != nil {
		t.Fatalf("hover desktop session row: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	archiveBtn, ok = tt.Find("Archive · Desktop Idle Session")
	if !ok || !rectInside(archiveBtn, rowBounds) {
		t.Fatalf("hovered desktop session row missing Archive button: ok=%v btn=%+v row=%+v", ok, archiveBtn, rowBounds)
	}
	if archiveBtn.W != minTargetSize || archiveBtn.H != minTargetSize {
		t.Fatalf("desktop hovered Archive button bounds = %+v, want %dx%d", archiveBtn, minTargetSize, minTargetSize)
	}
	if slices.Equal(idleArchivePixels, captureButtonPixels(t, tt, "Archive · Desktop Idle Session")) {
		t.Fatal("desktop Archive button pixels did not change on hover")
	}

	// Hovering project header reveals '+' button.
	if err := tt.Hover("Shoal"); err != nil {
		t.Fatalf("hover Shoal header: %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if !pixelsHaveVariation(captureButtonPixels(t, tt, "New session · Shoal")) {
		t.Fatal("desktop Shoal '+' button should become visible on hover")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
}

func TestSidebarNoHoverDropGap(t *testing.T) {
	now := time.Now()
	const hostID = "local-mac"
	pinnedSess := client.Session{
		ID:          "nh-pin-target",
		HostID:      hostID,
		WorkspaceID: "ws-shoal",
		Provider:    client.ProviderCodex,
		State:       client.SessionIdle,
		Title:       "Pinned Touch Session",
		UpdatedAt:   now,
	}
	dragSess := client.Session{
		ID:          "nh-pin-source",
		HostID:      hostID,
		WorkspaceID: "ws-shoal",
		Provider:    client.ProviderCodex,
		State:       client.SessionIdle,
		Title:       "Dragged Touch Session",
		UpdatedAt:   now.Add(-time.Minute),
	}
	base := client.NewMockClient(client.MockOptions{})
	c := &benchSidebarClient{Client: base, hostID: hostID, sessions: []client.Session{pinnedSess, dragSess}}
	a := NewApp(c, Options{Lang: LangEN})
	a.sidebarPrefs.Set(client.SidebarPrefs{
		Pinned: []client.SessionKey{pinnedSess.Key()},
	})

	tt := newUITester(t, a.View, 820, 800)
	defer tt.Close()
	tt.SetPreferences(myui.Preferences{NoHover: true})
	settleFrames(tt)

	// Measure the settled row after the touch header changes the slot position.
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	pinnedLabel := "Pinned Touch Session · codex · Idle"
	dragLabel := "Dragged Touch Session · codex · Idle"
	beforeRect, ok := tt.Find(pinnedLabel)
	if !ok {
		t.Fatalf("missing pinned row %q", pinnedLabel)
	}
	if beforeRect.H != 44 {
		t.Fatalf("pinned row height = %.1f, want 44", beforeRect.H)
	}
	fromRect, ok := tt.Find(dragLabel)
	if !ok {
		t.Fatalf("missing source row %q", dragLabel)
	}

	tt.Press(fromRect.Center(), 0)
	tt.MoveTo(beforeRect.Center())
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)

	afterRect, ok := tt.Find(pinnedLabel)
	if !ok {
		t.Fatalf("missing pinned row %q during drag", pinnedLabel)
	}
	gap := afterRect.Y - beforeRect.Y
	if gap < 45.5 || gap > 46.5 {
		t.Fatalf("NoHover compact drop gap = %.1f, want 46 (44 + 2)", gap)
	}

	tt.Release(beforeRect.Center())
	tt.Advance(260 * time.Millisecond)
	settleFrames(tt)

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
}

func TestDesktopViewOptionsPopoverActivityAndContinuousToggles(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	a := NewApp(mc, Options{Lang: LangZH})

	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	// Default SidebarPrefs starts in Activity mode (Recent: true).
	if !a.sidebarPrefs.Peek().Recent {
		t.Fatal("expected default sidebar prefs to start in Activity mode")
	}

	if err := tt.Click(sideSidebarViewOptions[LangZH]); err != nil {
		t.Fatalf("open desktop view options popover: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)

	if !a.desktopViewOptions.Peek() {
		t.Fatal("expected desktopViewOptions popover to be open")
	}

	// Activity mode shows only relevant controls and 0 Grouped-only / disabled placeholders.
	for _, want := range []string{
		sideActivity[LangZH], sideGrouped[LangZH], sideShow[LangZH],
		sideBranch[LangZH], sideProvider[LangZH], sideProjectIcon[LangZH],
		sideLocation[LangZH], sideProjectFilter[LangZH], sideCompact[LangZH],
		sideActivitySettings[LangZH], sideAddProject[LangZH], sideMarkAllRead[LangZH],
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected Activity popover to contain %q, texts=%v", want, tt.Texts())
		}
	}
	for _, hidden := range []string{
		sideSort[LangZH], sideOrganize[LangZH], sideArchived[LangZH],
		sideEmptyProjects[LangZH], sideKeepActiveChatsVisible[LangZH], sideCreateSection[LangZH],
	} {
		if tt.HasText(hidden) {
			t.Fatalf("expected Activity popover to omit Grouped-only item %q", hidden)
		}
	}

	// Verify compact height in Activity mode (significantly below old 700px+ menu).
	topRect, okTop := tt.Find(sideActivity[LangZH])
	botRect, okBot := tt.Find(sideMarkAllRead[LangZH])
	if !okTop || !okBot {
		t.Fatal("expected top and bottom items in Activity popover")
	}
	if span := (botRect.Y + botRect.H) - topRect.Y; span >= 460 {
		t.Fatalf("expected compact Activity popover height < 460 DIP, got %.1f", span)
	}

	// Continuously click display switches; popover must remain open and update prefs immediately.
	toggles := []struct {
		label string
		check func(client.SidebarPrefs) bool
	}{
		{sideBranch[LangZH], func(p client.SidebarPrefs) bool { return p.HideBranch }},
		{sideProvider[LangZH], func(p client.SidebarPrefs) bool { return p.HideProvider }},
		{sideProjectIcon[LangZH], func(p client.SidebarPrefs) bool { return p.HideProject }},
		{sideLocation[LangZH], func(p client.SidebarPrefs) bool { return p.HideLocation }},
		{sideCompact[LangZH], func(p client.SidebarPrefs) bool { return p.Expanded }},
	}
	for _, tc := range toggles {
		if err := tt.Click(tc.label); err != nil {
			t.Fatalf("toggle %q: %v", tc.label, err)
		}
		settleFrames(tt)
		if !a.desktopViewOptions.Peek() {
			t.Fatalf("expected popover to remain open after toggling %q", tc.label)
		}
		if !tc.check(a.sidebarPrefs.Peek()) {
			t.Fatalf("expected sidebarPrefs to update after toggling %q", tc.label)
		}
	}

	// Escape dismisses the popover.
	tt.Key(0, myui.KeyEscape)
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if a.desktopViewOptions.Peek() {
		t.Fatal("expected Escape to close desktopViewOptions popover")
	}

	// Reopen and verify clicking outside dismisses the popover.
	if err := tt.Click(sideSidebarViewOptions[LangZH]); err != nil {
		t.Fatalf("reopen desktop view options popover: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if !a.desktopViewOptions.Peek() {
		t.Fatal("expected desktopViewOptions popover to reopen")
	}
	tt.ClickAt(myui.Point{X: 900, Y: 500})
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if a.desktopViewOptions.Peek() {
		t.Fatal("expected outside click to close desktopViewOptions popover")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
}

func TestDesktopViewOptionsPopoverGroupedModeAndKeyboardHierarchy(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	a := NewApp(mc, Options{Lang: LangEN})

	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	if err := tt.Click(sideSidebarViewOptions[LangEN]); err != nil {
		t.Fatalf("open desktop view options popover: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)

	// Switch from Activity to Grouped mode in place without closing popover.
	if err := tt.Click(sideGrouped[LangEN]); err != nil {
		t.Fatalf("switch to Grouped mode: %v", err)
	}
	settleFrames(tt)
	if !a.desktopViewOptions.Peek() {
		t.Fatal("expected popover to remain open when switching to Grouped mode")
	}
	if a.sidebarPrefs.Peek().Recent {
		t.Fatal("expected Recent=false after switching to Grouped mode")
	}

	// Grouped-only sections and switches are now visible (flat project grouping, no legacy device-tree switches).
	for _, want := range []string{
		sideSort[LangEN], sideLastUpdated[LangEN], sideCreated[LangEN], sideTitle[LangEN],
		sideOrganize[LangEN], sideByProject[LangEN], sideNone[LangEN],
		sideArchived[LangEN], sideEmptyProjects[LangEN],
		sideKeepActiveChatsVisible[LangEN], sideCreateSection[LangEN],
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected Grouped popover to contain %q, texts=%v", want, tt.Texts())
		}
	}
	if tt.HasText(sideActivitySettings[LangEN]) {
		t.Fatal("expected Activity settings action to be hidden in Grouped mode")
	}

	// Sort segmented choices update prefs without closing popover.
	if err := tt.Click(sideCreated[LangEN]); err != nil {
		t.Fatalf("select Created sort: %v", err)
	}
	settleFrames(tt)
	if !a.desktopViewOptions.Peek() || !a.sidebarPrefs.Peek().ByCreated || a.sidebarPrefs.Peek().ByTitle {
		t.Fatalf("unexpected state after Created sort: open=%v prefs=%+v", a.desktopViewOptions.Peek(), a.sidebarPrefs.Peek())
	}
	if err := tt.Click(sideTitle[LangEN]); err != nil {
		t.Fatalf("select Title sort: %v", err)
	}
	settleFrames(tt)
	if !a.desktopViewOptions.Peek() || !a.sidebarPrefs.Peek().ByTitle || a.sidebarPrefs.Peek().ByCreated {
		t.Fatalf("unexpected state after Title sort: open=%v prefs=%+v", a.desktopViewOptions.Peek(), a.sidebarPrefs.Peek())
	}
	if err := tt.Click(sideLastUpdated[LangEN]); err != nil {
		t.Fatalf("select Last updated sort: %v", err)
	}
	settleFrames(tt)
	if !a.desktopViewOptions.Peek() || a.sidebarPrefs.Peek().ByTitle || a.sidebarPrefs.Peek().ByCreated {
		t.Fatalf("unexpected state after Last updated sort: open=%v prefs=%+v", a.desktopViewOptions.Peek(), a.sidebarPrefs.Peek())
	}

	// Keyboard focus + Enter selects None (flat) while keeping popover open; Space on By project restores project grouping.
	if err := tt.Focus(sideNone[LangEN]); err != nil {
		t.Fatalf("focus None organize option: %v", err)
	}
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if !a.desktopViewOptions.Peek() || !a.sidebarPrefs.Peek().SkipProject {
		t.Fatalf("expected SkipProject=true after Enter on None, open=%v prefs=%+v", a.desktopViewOptions.Peek(), a.sidebarPrefs.Peek())
	}

	if err := tt.Focus(sideByProject[LangEN]); err != nil {
		t.Fatalf("focus By project organize option: %v", err)
	}
	tt.Key(0, myui.KeySpace)
	settleFrames(tt)
	if !a.desktopViewOptions.Peek() || a.sidebarPrefs.Peek().SkipProject {
		t.Fatalf("expected SkipProject=false after Space on By project, open=%v prefs=%+v", a.desktopViewOptions.Peek(), a.sidebarPrefs.Peek())
	}

	// Clicking None disables project grouping while keeping popover open.
	if err := tt.Click(sideNone[LangEN]); err != nil {
		t.Fatalf("click None organize option: %v", err)
	}
	settleFrames(tt)
	if !a.desktopViewOptions.Peek() || !a.sidebarPrefs.Peek().SkipProject {
		t.Fatalf("expected SkipProject=true after None, open=%v prefs=%+v", a.desktopViewOptions.Peek(), a.sidebarPrefs.Peek())
	}

	// Switching back to Activity mode updates Recent=true and keeps popover open.
	if err := tt.Click(sideActivity[LangEN]); err != nil {
		t.Fatalf("switch back to Activity mode: %v", err)
	}
	settleFrames(tt)
	if !a.desktopViewOptions.Peek() || !a.sidebarPrefs.Peek().Recent {
		t.Fatalf("expected Activity mode active and popover open, open=%v recent=%v", a.desktopViewOptions.Peek(), a.sidebarPrefs.Peek().Recent)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
}

func TestDesktopViewOptionsPopoverOneShotActionsAndGuards(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	a := NewApp(mc, Options{Lang: LangEN})

	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	// 1. Open popover and verify overlay / approvalKey guards.
	if err := tt.Click(sideSidebarViewOptions[LangEN]); err != nil {
		t.Fatalf("open popover: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if !a.hasBlockingOverlay() {
		t.Fatal("expected hasBlockingOverlay() to be true while desktopViewOptions is open")
	}
	if a.approveAction(true) {
		t.Fatal("expected approveAction(true) to be blocked while desktopViewOptions is open")
	}
	tt.Key(myui.Cmd|myui.Shift, myui.Key1)
	settleFrames(tt)
	if a.pendingApprovalPeek() == nil {
		t.Fatal("expected Cmd+Shift+1 to be blocked while desktopViewOptions is open")
	}

	// 2. Activity settings closes popover and opens Settings -> Activity.
	if err := tt.Click(sideActivitySettings[LangEN]); err != nil {
		t.Fatalf("click Activity settings: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if a.desktopViewOptions.Peek() {
		t.Fatal("expected popover to close after clicking Activity settings")
	}
	if !a.settingsOpen.Peek() || a.settingsSection.Peek() != settingsSecActivity {
		t.Fatalf("expected Activity settings open, open=%v sec=%d", a.settingsOpen.Peek(), a.settingsSection.Peek())
	}
	a.leaveSettings()
	settleFrames(tt)

	// 3. Add project closes popover and opens project picker palette.
	if err := tt.Click(sideSidebarViewOptions[LangEN]); err != nil {
		t.Fatalf("reopen popover for Add project: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if err := tt.Click(sideAddProject[LangEN]); err != nil {
		t.Fatalf("click Add project: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if a.desktopViewOptions.Peek() {
		t.Fatal("expected popover to close after clicking Add project")
	}
	if !a.paletteOpen.Peek() {
		t.Fatal("expected project picker palette to open")
	}
	a.paletteOpen.Set(false)
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)

	// 4. Create section (in Grouped mode) closes popover and creates a section.
	if err := tt.Click(sideSidebarViewOptions[LangEN]); err != nil {
		t.Fatalf("reopen popover for Create section: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if err := tt.Click(sideGrouped[LangEN]); err != nil {
		t.Fatalf("switch to Grouped mode: %v", err)
	}
	settleFrames(tt)
	if err := tt.Click(sideCreateSection[LangEN]); err != nil {
		t.Fatalf("click Create section: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if a.desktopViewOptions.Peek() {
		t.Fatal("expected popover to close after clicking Create section")
	}
	if len(a.sidebarPrefs.Peek().Sections) == 0 {
		t.Fatal("expected Create section to add a sidebar section")
	}

	// 5. Constrained window height keeps popover scrollable within viewport bounds.
	ttShort := newUITester(t, a.View, 1100, 500)
	defer ttShort.Close()
	settleFrames(ttShort)
	if err := ttShort.Click(sideSidebarViewOptions[LangEN]); err != nil {
		t.Fatalf("open popover on constrained window: %v", err)
	}
	ttShort.Advance(200 * time.Millisecond)
	settleFrames(ttShort)
	if !a.desktopViewOptions.Peek() {
		t.Fatal("expected popover to open on constrained window height")
	}
	if !ttShort.HasText(sideSort[LangEN]) {
		t.Fatalf("expected Grouped controls visible on constrained window, texts=%v", ttShort.Texts())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
	if u := ttShort.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads (short): %v", u)
	}
	if w := ttShort.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes (short): %v", w)
	}
}

func TestDesktopViewOptionsVisualScreenshots(t *testing.T) {
	outDir := os.Getenv("SHOAL_VIEW_OPTIONS_SHOT_DIR")
	if outDir == "" {
		return
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	saveShot := func(name string, tt *myui.Tester) {
		t.Helper()
		f, err := os.Create(filepath.Join(outDir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Light theme, Activity mode (ZH)
	mc := client.NewMockClient(client.MockOptions{})
	aLight := NewApp(mc, Options{Lang: LangZH, Theme: ThemeLight})
	ttLight := newUITester(t, aLight.View, 1280, 820)
	defer ttLight.Close()
	settleFrames(ttLight)
	if err := ttLight.Click(sideSidebarViewOptions[LangZH]); err != nil {
		t.Fatal(err)
	}
	ttLight.Advance(220 * time.Millisecond)
	settleFrames(ttLight)
	saveShot("desktop_view_options_activity_light_zh.png", ttLight)

	// 2. Light theme, Grouped mode (ZH)
	if err := ttLight.Click(sideGrouped[LangZH]); err != nil {
		t.Fatal(err)
	}
	ttLight.Advance(320 * time.Millisecond)
	settleFrames(ttLight)
	saveShot("desktop_view_options_grouped_light_zh.png", ttLight)

	// 2b. Light theme, Grouped compact (popover closed so full sidebar is visible)
	ttLight.Key(0, myui.KeyEscape)
	ttLight.Advance(400 * time.Millisecond)
	settleFrames(ttLight)
	saveShot("desktop_sidebar_grouped_compact_light_zh.png", ttLight)

	// 2c. Light theme, Hover detail card on compact grouped row
	if r, ok := ttLight.Find("WSS 证书轮换与断线补齐"); ok {
		ttLight.MoveTo(r.Center())
		ttLight.Advance(1200 * time.Millisecond)
		settleFrames(ttLight)
		saveShot("desktop_sidebar_hover_card_light_zh.png", ttLight)
		ttLight.MoveTo(myui.Point{X: 900, Y: 400})
		ttLight.Advance(400 * time.Millisecond)
		settleFrames(ttLight)
	}

	// 2d. Light theme, Grouped non-compact (popover closed)
	pLight := aLight.sidebarPrefs.Peek()
	pLight.Recent = false
	pLight.Expanded = true
	aLight.setSidebarPrefs(pLight)
	ttLight.Advance(400 * time.Millisecond)
	settleFrames(ttLight)
	saveShot("desktop_sidebar_grouped_expanded_light_zh.png", ttLight)

	// 2e. Light theme, Activity non-compact (popover closed)
	pLight.Recent = true
	pLight.Expanded = true
	aLight.setSidebarPrefs(pLight)
	ttLight.Advance(400 * time.Millisecond)
	settleFrames(ttLight)
	saveShot("desktop_sidebar_activity_expanded_light_zh.png", ttLight)

	// 3. Dark theme, Grouped non-compact (EN, popover closed)
	aDark := NewApp(mc, Options{Lang: LangEN, Theme: ThemeDark})
	p := aDark.sidebarPrefs.Peek()
	p.Recent = false
	p.Expanded = true
	aDark.sidebarPrefs.Set(p)
	ttDark := newUITester(t, aDark.View, 1280, 820)
	defer ttDark.Close()
	ttDark.Advance(400 * time.Millisecond)
	settleFrames(ttDark)
	saveShot("desktop_sidebar_grouped_expanded_dark_en.png", ttDark)

	if err := ttDark.Click(sideSidebarViewOptions[LangEN]); err != nil {
		t.Fatal(err)
	}
	ttDark.Advance(220 * time.Millisecond)
	settleFrames(ttDark)
	saveShot("desktop_view_options_grouped_dark_en.png", ttDark)
}

type forkCall struct {
	hostID      string
	workspaceID string
	provider    client.Provider
	model       string
	location    client.SessionLocation
}

type forkRecordingClient struct {
	client.Client
	mu      sync.Mutex
	calls   []forkCall
	created []client.Session
	gate    chan struct{}
}

func (c *forkRecordingClient) CreateSessionAt(ctx context.Context, hostID, workspaceID string, provider client.Provider, model string, location client.SessionLocation) (client.Session, error) {
	c.mu.Lock()
	c.calls = append(c.calls, forkCall{
		hostID:      hostID,
		workspaceID: workspaceID,
		provider:    provider,
		model:       model,
		location:    location,
	})
	gate := c.gate
	c.mu.Unlock()
	if gate != nil {
		<-gate
	}

	ws := workspaceID
	if ws == "" {
		if workspaces := c.Client.Workspaces(hostID); len(workspaces) > 0 {
			ws = workspaces[0].ID
		}
	}
	sess, err := c.Client.CreateSession(ctx, hostID, ws, provider, model)
	if err != nil {
		return client.Session{}, err
	}
	c.mu.Lock()
	c.created = append(c.created, sess)
	c.mu.Unlock()
	return sess, nil
}

func (*forkRecordingClient) Worktrees(context.Context, string, string) ([]client.Worktree, error) {
	return nil, nil
}

func (c *forkRecordingClient) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.calls)
}

func (c *forkRecordingClient) createdCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.created)
}

func (c *forkRecordingClient) lastCall() (forkCall, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.calls) == 0 {
		return forkCall{}, false
	}
	return c.calls[len(c.calls)-1], true
}

func (c *forkRecordingClient) lastCreated() (client.Session, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.created) == 0 {
		return client.Session{}, false
	}
	return c.created[len(c.created)-1], true
}

func selectIdleTopSession(t *testing.T, a *App, tt *myui.Tester) client.Session {
	t.Helper()
	for _, list := range a.sessionsByH.Peek() {
		for _, sess := range list {
			if canForkSession(sess) && !sessionIsStreaming(sess) && sess.State == client.SessionIdle {
				key := sess.Key()
				a.selectSession(key, false)
				waitForUI(t, tt, 2*time.Second, "idle session mounted", func() bool {
					return a.activeKey.Peek() == key
				})
				settleFrames(tt)
				return a.activeSess.Peek()
			}
		}
	}
	t.Fatal("expected an idle top-level session")
	return client.Session{}
}

func TestSessionForkLocationsAndGuards(t *testing.T) {
	// 1. Client without SessionLocationManager shows an error toast.
	plain := client.NewMockClient(client.MockOptions{})
	aPlain := NewApp(plain, Options{Lang: LangZH})
	ttPlain := newUITester(t, aPlain.View, 1280, 820)
	defer ttPlain.Close()
	settleFrames(ttPlain)

	orig := selectIdleTopSession(t, aPlain, ttPlain)
	aPlain.forkSession(orig, false)
	settleFrames(ttPlain)
	if !ttPlain.HasText(sideForkUnavailable[LangZH]) {
		t.Fatalf("expected unavailable toast %q, texts=%v", sideForkUnavailable[LangZH], ttPlain.Texts())
	}

	// 2. Client with SessionLocationManager forwards ForkFrom, WorktreePath, and NoProject.
	fc := &forkRecordingClient{Client: client.NewMockClient(client.MockOptions{})}
	a := NewApp(fc, Options{Lang: LangEN})
	tt := newUITester(t, a.View, 1280, 820)
	defer tt.Close()
	settleFrames(tt)
	idleSess := selectIdleTopSession(t, a, tt)

	// Subagent and side-chat sessions cannot be forked.
	subSess := idleSess
	subSess.ParentSessionID = "parent-1"
	a.forkSession(subSess, false)
	sideSess := idleSess
	sideSess.SideParentSessionID = "parent-1"
	a.forkSession(sideSess, false)
	// Streaming and waiting-for-subagents sessions cannot be forked and show warning toast.
	streamSess := idleSess
	streamSess.ActiveTurnID = "turn-1"
	a.forkSession(streamSess, false)
	waitingSubSess := idleSess
	waitingSubSess.ActiveTurnID = ""
	waitingSubSess.State = client.SessionWaitingSubagents
	a.forkSession(waitingSubSess, false)
	settleFrames(tt)
	if fc.callCount() != 0 {
		t.Fatalf("expected 0 fork calls for guarded sessions, got %d", fc.callCount())
	}
	if !tt.HasText(sideForkStreamingHint[LangEN]) {
		t.Fatalf("expected streaming hint toast %q, texts=%v", sideForkStreamingHint[LangEN], tt.Texts())
	}

	// Project session with CWD sets WorktreePath and NoProject=false.
	projSess := idleSess
	projSess.WorkspaceID = "ws-1"
	projSess.CWD = "/tmp/repo-worktree"
	a.forkSession(projSess, false)
	waitForUI(t, tt, 2*time.Second, "project session forked", func() bool {
		created, ok := fc.lastCreated()
		return ok && fc.createdCount() == 1 && !a.sessionForkingPeek(projSess.Key()) && a.activeKey.Peek() == created.Key()
	})
	settleFrames(tt)
	call, ok := fc.lastCall()
	if !ok {
		t.Fatal("expected recorded fork call")
	}
	if call.location.ForkFrom != projSess.ID || call.location.NoProject || call.location.WorktreePath != "/tmp/repo-worktree" {
		t.Fatalf("unexpected project fork location: %+v", call.location)
	}

	// No-project session sets NoProject=true and empty WorktreePath.
	noProjSess := a.activeSess.Peek()
	noProjSess.WorkspaceID = ""
	noProjSess.CWD = "/tmp/scratch-chat"
	a.forkSession(noProjSess, false)
	waitForUI(t, tt, 2*time.Second, "no-project session forked", func() bool {
		created, ok := fc.lastCreated()
		return ok && fc.createdCount() == 2 && !a.sessionForkingPeek(noProjSess.Key()) && a.activeKey.Peek() == created.Key()
	})
	settleFrames(tt)
	call2, ok := fc.lastCall()
	if !ok {
		t.Fatal("expected second recorded fork call")
	}
	if call2.location.ForkFrom != noProjSess.ID || !call2.location.NoProject || call2.location.WorktreePath != "" {
		t.Fatalf("unexpected no-project fork location: %+v", call2.location)
	}

	// In-flight deduplication: rapid double fork on the same session triggers only one CreateSessionAt call.
	dedupSess := a.activeSess.Peek()
	gate := make(chan struct{})
	fc.mu.Lock()
	fc.gate = gate
	fc.mu.Unlock()
	a.forkSession(dedupSess, false)
	if !a.sessionForkingPeek(dedupSess.Key()) {
		t.Fatal("expected sessionForkingPeek true while fork is in flight")
	}
	a.forkSession(dedupSess, false)
	waitForUI(t, tt, 2*time.Second, "gated fork call recorded", func() bool {
		return fc.callCount() == 3
	})
	close(gate)
	fc.mu.Lock()
	fc.gate = nil
	fc.mu.Unlock()
	waitForUI(t, tt, 2*time.Second, "deduplicated fork completed", func() bool {
		created, ok := fc.lastCreated()
		return ok && fc.createdCount() == 3 && !a.sessionForkingPeek(dedupSess.Key()) && a.activeKey.Peek() == created.Key()
	})
	settleFrames(tt)
	if fc.callCount() != 3 {
		t.Fatalf("expected rapid duplicate fork to be deduplicated (3 calls total), got %d", fc.callCount())
	}

	// Split-pane lane fork: forking from a focused secondary split pane opens the forked session
	// in that pane while keeping the primary pane intact and showing the new session in the sidebar.
	primaryKey := a.activeKey.Peek()
	var splitTarget client.Session
	for _, list := range a.sessionsByH.Peek() {
		for _, s := range list {
			if s.Key() != primaryKey && canForkSession(s) && !sessionForkBlocked(s) {
				splitTarget = s
				break
			}
		}
		if splitTarget.ID != "" {
			break
		}
	}
	if splitTarget.ID == "" {
		t.Fatal("expected a second idle top-level session for split-pane fork test")
	}
	if !a.openSessionInSplit(splitTarget.Key(), client.SplitRow) {
		t.Fatal("openSessionInSplit failed")
	}
	waitForUI(t, tt, 2*time.Second, "secondary split pane mounted", func() bool {
		focused := a.focusedConversationPeek()
		return focused != nil && focused.lane != nil && focused.lane.splitPane != nil && focused.activeKey.Peek() == splitTarget.Key()
	})
	settleFrames(tt)
	focusedSplit := a.focusedConversationPeek()
	splitSource := focusedSplit.activeSess.Peek()
	focusedSplit.forkSession(splitSource, false)
	waitForUI(t, tt, 2*time.Second, "split-pane fork opened in secondary pane", func() bool {
		created, ok := fc.lastCreated()
		return ok && fc.createdCount() == 4 && !a.sessionForkingPeek(splitSource.Key()) && focusedSplit.activeKey.Peek() == created.Key()
	})
	settleFrames(tt)
	forkedInSplit, _ := fc.lastCreated()
	if a.activeKey.Peek() != primaryKey {
		t.Fatalf("primary pane changed after split-pane fork: got %v, want %v", a.activeKey.Peek(), primaryKey)
	}
	foundInSidebar := false
	for _, s := range a.sessionsByH.Peek()[forkedInSplit.HostID] {
		if s.ID == forkedInSplit.ID {
			foundInSidebar = true
			break
		}
	}
	if !foundInSidebar {
		t.Fatalf("expected forked split-pane session %q in sidebar directory", forkedInSplit.ID)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
}

func TestSidebarMenuAndPaletteForkSession(t *testing.T) {
	fc := &forkRecordingClient{Client: client.NewMockClient(client.MockOptions{})}
	a := NewApp(fc, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1280, 820)
	defer tt.Close()
	settleFrames(tt)

	orig := selectIdleTopSession(t, a, tt)

	// Sidebar sessionActions includes enabled Fork session with icGitBranch for idle top-level session.
	findAction := func(actions []pickerAction, label string) (pickerAction, bool) {
		for _, act := range actions {
			if act.label == label {
				return act, true
			}
		}
		return pickerAction{}, false
	}

	idleActions := a.sessionActions(orig, false, false, LangZH)
	forkAct, ok := findAction(idleActions, sideForkSession[LangZH])
	if !ok {
		t.Fatalf("expected %q in sidebar sessionActions", sideForkSession[LangZH])
	}
	if forkAct.icon != icGitBranch || forkAct.disabled {
		t.Fatalf("unexpected fork action state: iconMatch=%v disabled=%v", forkAct.icon == icGitBranch, forkAct.disabled)
	}

	// Busy or streaming session disables the sidebar fork action.
	busyAct, ok := findAction(a.sessionActions(orig, true, false, LangZH), sideForkSession[LangZH])
	if !ok || !busyAct.disabled {
		t.Fatalf("expected fork action disabled when busy: ok=%v disabled=%v", ok, busyAct.disabled)
	}
	streaming := orig
	streaming.ActiveTurnID = "turn-live"
	streamAct, ok := findAction(a.sessionActions(streaming, false, false, LangZH), sideForkSession[LangZH])
	if !ok || !streamAct.disabled {
		t.Fatalf("expected fork action disabled when streaming: ok=%v disabled=%v", ok, streamAct.disabled)
	}
	waitingSub := orig
	waitingSub.ActiveTurnID = ""
	waitingSub.State = client.SessionWaitingSubagents
	waitAct, ok := findAction(a.sessionActions(waitingSub, false, false, LangZH), sideForkSession[LangZH])
	if !ok || !waitAct.disabled {
		t.Fatalf("expected fork action disabled when waiting for subagents: ok=%v disabled=%v", ok, waitAct.disabled)
	}

	// Subagent and side-chat sessions omit the fork action.
	sub := orig
	sub.ParentSessionID = "parent-x"
	if _, ok := findAction(a.sessionActions(sub, false, false, LangZH), sideForkSession[LangZH]); ok {
		t.Fatal("subagent session should not expose fork action")
	}
	side := orig
	side.SideParentSessionID = "parent-x"
	if _, ok := findAction(a.sessionActions(side, false, false, LangZH), sideForkSession[LangZH]); ok {
		t.Fatal("side chat session should not expose fork action")
	}

	// Trigger fork from sidebar action.
	forkAct.run()
	waitForUI(t, tt, 2*time.Second, "sidebar fork completed", func() bool {
		created, ok := fc.lastCreated()
		return ok && fc.createdCount() == 1 && !a.sessionForkingPeek(orig.Key()) && a.activeKey.Peek() == created.Key()
	})
	settleFrames(tt)
	if call, ok := fc.lastCall(); !ok || call.location.ForkFrom != orig.ID {
		t.Fatalf("expected sidebar fork from %q, got %+v", orig.ID, call)
	}

	// Command palette includes Fork session for an active idle top-level session.
	current := a.activeSess.Peek()
	cmds, _, _, _ := a.buildPaletteLists("", a.strPeek(), LangZH, a.appPrefs.Peek(), a.hosts.Peek(), a.workspacesByH.Peek(), a.sessionsByH.Peek(), true, false)
	var palFork *paletteItem
	for i := range cmds {
		if cmds[i].title == sideForkSession[LangZH] {
			palFork = &cmds[i]
			break
		}
	}
	if palFork == nil {
		t.Fatalf("expected %q in palette commands", sideForkSession[LangZH])
	}
	a.paletteOpen.Set(true)
	settleFrames(tt)
	palFork.run()
	waitForUI(t, tt, 2*time.Second, "palette fork completed", func() bool {
		created, ok := fc.lastCreated()
		return ok && fc.createdCount() == 2 && !a.paletteOpen.Peek() && !a.sessionForkingPeek(current.Key()) && a.activeKey.Peek() == created.Key()
	})
	settleFrames(tt)
	if call, ok := fc.lastCall(); !ok || call.location.ForkFrom != current.ID {
		t.Fatalf("expected palette fork from %q, got %+v", current.ID, call)
	}

	// Command palette omits Fork session when active session is streaming, waiting for subagents, a subagent, or a draft.
	for name, sess := range map[string]client.Session{
		"streaming":        {HostID: current.HostID, ID: current.ID, ActiveTurnID: "turn-1"},
		"waitingSubagents": {HostID: current.HostID, ID: current.ID, State: client.SessionWaitingSubagents},
		"subagent":         {HostID: current.HostID, ID: "child-1", ParentSessionID: current.ID},
		"draft":            {},
	} {
		a.activeSess.Set(sess)
		cmds, _, _, _ := a.buildPaletteLists("", a.strPeek(), LangZH, a.appPrefs.Peek(), a.hosts.Peek(), a.workspacesByH.Peek(), a.sessionsByH.Peek(), true, false)
		for _, cmd := range cmds {
			if cmd.title == sideForkSession[LangZH] {
				t.Fatalf("palette should omit fork command for %s session", name)
			}
		}
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
}

func TestPinnedBusyRowDuringFold(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	p := a.sidebarPrefs.Peek()
	p.Pinned = []client.SessionKey{{HostID: "nas-linux", SessionID: "sess-remote-edge"}, a.activeKey.Peek()}
	a.setSidebarPrefs(p)
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)
	pos := func() float32 {
		r, ok := tt.Find("原生界面主题与自适应布局 · claude · 待审批")
		if !ok {
			t.Fatal("busy row disappeared")
		}
		return r.Y
	}
	for _, fold := range []bool{true, false} {
		before := pos()
		a.toggleFold(client.SidebarGroupKey{Section: "pinned"}, fold)
		var middle float32
		for i := 0; i < 40; i++ {
			tt.Frame()
			y := pos()
			if i == 6 {
				middle = y
			}
		}
		after := pos()
		if !(min(before, after) < middle && middle < max(before, after)) {
			t.Fatalf("fold %v: %v %v %v", fold, before, middle, after)
		}
	}
	// Folding pinned keeps busy row visible while hiding idle rows (no tree connectors).
	p.Pinned = []client.SessionKey{p.Pinned[1], p.Pinned[0]}
	a.setSidebarPrefs(p)
	tt.Advance(time.Second)
	settleFrames(tt)
	tt.SetReduceMotion(true)
	a.toggleFold(client.SidebarGroupKey{Section: "pinned"}, true)
	settleFrames(tt)
	pos()
	if tt.HasText("WSS 证书轮换与断线补齐") {
		t.Fatal("idle row still shown")
	}
	if !tt.HasText("原生界面主题与自适应布局") {
		t.Fatal("busy pinned row hidden during fold")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestSidebarRowSubtitleDeduplicationMatrix(t *testing.T) {
	ws := client.Workspace{ID: "ws-shoal", HostID: "h1", Name: "Shoal"}
	sessBranch := client.Session{ID: "s1", HostID: "h1", WorkspaceID: ws.ID, Branch: "feat/sidebar-grid"}
	sessNoBranch := client.Session{ID: "s2", HostID: "h1", WorkspaceID: ws.ID}
	sessWT := client.Session{
		ID:            "s3",
		HostID:        "h1",
		WorkspaceID:   ws.ID,
		Branch:        "feat/wt",
		WorktreeSetup: &protocol.WorktreeSetup{Status: protocol.WorktreeSetupRunning},
	}

	cases := []struct {
		name string
		in   sidebarSubtitleInput
		want sidebarRowMeta
	}{
		{
			name: "in_project_group_keeps_branch_only",
			in:   sidebarSubtitleInput{inProjectGroup: true, session: sessBranch, ws: ws, lang: LangZH},
			want: sidebarRowMeta{branch: "feat/sidebar-grid"},
		},
		{
			name: "in_project_group_no_branch_returns_empty",
			in:   sidebarSubtitleInput{inProjectGroup: true, session: sessNoBranch, ws: ws, lang: LangZH},
			want: sidebarRowMeta{},
		},
		{
			name: "in_project_group_hide_branch_returns_empty",
			in:   sidebarSubtitleInput{inProjectGroup: true, prefs: client.SidebarPrefs{HideBranch: true}, session: sessBranch, ws: ws, lang: LangZH},
			want: sidebarRowMeta{},
		},
		{
			name: "in_project_group_worktree_running_even_when_branch_hidden",
			in:   sidebarSubtitleInput{inProjectGroup: true, prefs: client.SidebarPrefs{HideBranch: true}, session: sessWT, ws: ws, lang: LangZH},
			want: sidebarRowMeta{worktreeSetup: wtSetupSidebarSubtitle[LangZH]},
		},
		{
			name: "activity_keeps_project_and_branch",
			in:   sidebarSubtitleInput{inProjectGroup: false, session: sessBranch, ws: ws, lang: LangZH},
			want: sidebarRowMeta{project: "Shoal", branch: "feat/sidebar-grid"},
		},
		{
			name: "activity_respects_hide_project",
			in:   sidebarSubtitleInput{inProjectGroup: false, prefs: client.SidebarPrefs{HideProject: true}, session: sessBranch, ws: ws, lang: LangZH},
			want: sidebarRowMeta{branch: "feat/sidebar-grid"},
		},
		{
			name: "activity_respects_hide_branch",
			in:   sidebarSubtitleInput{inProjectGroup: false, prefs: client.SidebarPrefs{HideBranch: true}, session: sessBranch, ws: ws, lang: LangZH},
			want: sidebarRowMeta{project: "Shoal"},
		},
		{
			name: "activity_worktree_running_keeps_project_and_status",
			in:   sidebarSubtitleInput{inProjectGroup: false, session: sessWT, ws: ws, lang: LangEN},
			want: sidebarRowMeta{project: "Shoal", worktreeSetup: wtSetupSidebarSubtitle[LangEN]},
		},
		{
			name: "archived_all_hidden_returns_empty",
			in:   sidebarSubtitleInput{section: "archived", inProjectGroup: false, prefs: client.SidebarPrefs{HideProject: true, HideBranch: true}, session: sessBranch, ws: ws, lang: LangZH},
			want: sidebarRowMeta{},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := computeSidebarRowMeta(tc.in)
			if got != tc.want {
				t.Fatalf("computeSidebarRowMeta() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestSidebarTopActionRowsAndTitleBarViewOptions(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	a := NewApp(mc, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	// Sidebar top area stacks New chat, Search, and Pull requests as full-width action rows.
	newChatRect, okNew := tt.Find(sideNewChat[LangZH])
	searchRect, okSearch := tt.Find(a.strPeek().Search)
	prRect, okPR := tt.Find(sidePullRequests[LangZH])
	optsRect, okOpts := tt.Find(sideSidebarViewOptions[LangZH])
	if !okNew || !okSearch || !okPR || !okOpts {
		t.Fatalf("missing top controls: newChat=%v search=%v pr=%v opts=%v", okNew, okSearch, okPR, okOpts)
	}
	if !(optsRect.Y < newChatRect.Y && newChatRect.Y < searchRect.Y && searchRect.Y < prRect.Y) {
		t.Fatalf("expected titlebar viewOptions above stacked sidebar rows: opts=%+v newChat=%+v search=%+v pr=%+v", optsRect, newChatRect, searchRect, prRect)
	}
	if n := countTextOccurrences(tt.Texts(), sideSidebarViewOptions[LangZH]); n != 1 {
		t.Fatalf("expected exactly 1 view options button, got %d", n)
	}
}

func TestSidebarGridAlignmentAndDualRightAnchors(t *testing.T) {
	now := time.Now()
	base := client.NewMockClient(client.MockOptions{})
	shoalA := client.Session{
		ID: "grid-shoal-a", HostID: "local-mac", WorkspaceID: "ws-shoal",
		Provider: client.ProviderClaude, State: client.SessionIdle,
		Title: "Selected With Branch", Branch: "feat/grid-align", UpdatedAt: now,
	}
	shoalB := client.Session{
		ID: "grid-shoal-b", HostID: "local-mac", WorkspaceID: "ws-shoal",
		Provider: client.ProviderCodex, State: client.SessionIdle,
		Title: "No Branch Session", UpdatedAt: now.Add(-2 * time.Hour),
	}
	infraA := client.Session{
		ID: "grid-infra-a", HostID: "local-mac", WorkspaceID: "ws-infra",
		Provider: client.ProviderClaude, State: client.SessionIdle,
		Title: "Other Project Session", Branch: "fix/other", UpdatedAt: now.Add(-4 * time.Hour),
	}
	pinnedA := client.Session{
		ID: "grid-pin-a", HostID: "local-mac", WorkspaceID: "ws-infra",
		Provider: client.ProviderCodex, State: client.SessionIdle,
		Title: "Pinned Grid Session", Branch: "main", UpdatedAt: now.Add(-6 * time.Hour),
	}

	c := &benchSidebarClient{
		Client:   base,
		hostID:   "local-mac",
		sessions: []client.Session{shoalA, shoalB, infraA, pinnedA},
	}
	a := NewApp(c, Options{Lang: LangEN})
	a.sidebarPrefs.Set(client.SidebarPrefs{
		Recent:   false,
		Expanded: false,
		Pinned:   []client.SessionKey{pinnedA.Key()},
		Unread:   []client.SessionKey{shoalB.Key(), infraA.Key(), pinnedA.Key()},
	})
	a.selectSession(shoalA.Key(), false)

	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	tt.Advance(350 * time.Millisecond)
	settleFrames(tt)

	// 1. Compact mode: all project-grouped session titles share one crisp vertical left axis,
	//    and all rows use the uniform 30 DIP single-line height.
	titleShoalA, ok1 := tt.Find(shoalA.Title)
	titleShoalB, ok2 := tt.Find(shoalB.Title)
	titleInfraA, ok3 := tt.Find(infraA.Title)
	if !ok1 || !ok2 || !ok3 {
		t.Fatalf("missing session titles: %v %v %v", ok1, ok2, ok3)
	}
	if absFloat32(titleShoalA.X-titleShoalB.X) > 1 || absFloat32(titleShoalA.X-titleInfraA.X) > 1 {
		t.Fatalf("project-grouped titles not aligned on single left axis: shoalA=%.1f shoalB=%.1f infraA=%.1f", titleShoalA.X, titleShoalB.X, titleInfraA.X)
	}
	rowShoalA, _ := tt.Find(shoalA.Title + " · claude · Idle")
	if rowShoalA.H != 30 {
		t.Fatalf("compact row height = %.1f, want 30", rowShoalA.H)
	}

	// 2. Compact mode: right dual anchors align across Pinned, active highlighted project group, and inactive group.
	dotShoalB, okDS := tt.Find(sidebarUnreadDotLabel(LangEN, shoalB.Title))
	dotInfraA, okDI := tt.Find(sidebarUnreadDotLabel(LangEN, infraA.Title))
	dotPinned, okDP := tt.Find(sidebarUnreadDotLabel(LangEN, pinnedA.Title))
	if !okDS || !okDI || !okDP {
		t.Fatalf("missing unread dots: %v %v %v", okDS, okDI, okDP)
	}
	if absFloat32(dotShoalB.Center().X-dotInfraA.Center().X) > 1.5 || absFloat32(dotShoalB.Center().X-dotPinned.Center().X) > 1.5 {
		t.Fatalf("right status anchor misaligned across groups: shoalB=%.1f infraA=%.1f pinned=%.1f", dotShoalB.Center().X, dotInfraA.Center().X, dotPinned.Center().X)
	}

	// 3. Compact mode: hovering a row swaps status for Archive in place with zero horizontal jitter.
	archBefore, okArch := tt.Find("Archive · " + shoalA.Title)
	if !okArch {
		t.Fatal("missing archive button for shoalA")
	}
	titleBefore := titleShoalA
	if err := tt.Hover(shoalA.Title + " · claude · Idle"); err != nil {
		t.Fatalf("hover shoalA: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	archAfter, _ := tt.Find("Archive · " + shoalA.Title)
	titleAfter, _ := tt.Find(shoalA.Title)
	if absFloat32(archAfter.X-archBefore.X) > 0.5 || absFloat32(titleAfter.W-titleBefore.W) > 0.5 {
		t.Fatalf("hover caused horizontal jitter: arch %+v->%+v title %+v->%+v", archBefore, archAfter, titleBefore, titleAfter)
	}

	// 4. Compact mode: hiding provider collapses the leading 14px agent slot + 6px gap inside
	//    project groups while keeping the far-right status anchor fixed in place across all groups.
	dotBeforeX := dotShoalB.Center().X
	titleShoalBBeforeX := titleShoalB.X
	prefs := a.sidebarPrefs.Peek()
	prefs.HideProvider = true
	a.setSidebarPrefs(prefs)
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	dotShoalBAfter, _ := tt.Find(sidebarUnreadDotLabel(LangEN, shoalB.Title))
	dotInfraAAfter, _ := tt.Find(sidebarUnreadDotLabel(LangEN, infraA.Title))
	dotPinnedAfter, _ := tt.Find(sidebarUnreadDotLabel(LangEN, pinnedA.Title))
	titleShoalBAfter, _ := tt.Find(shoalB.Title)
	if absFloat32(dotShoalBAfter.Center().X-dotBeforeX) > 0.5 {
		t.Fatalf("hiding provider moved far-right status anchor from %.1f to %.1f, want fixed", dotBeforeX, dotShoalBAfter.Center().X)
	}
	if leftShift := titleShoalBBeforeX - titleShoalBAfter.X; leftShift < 18 || leftShift > 22 {
		t.Fatalf("hiding provider shifted grouped title left by %.1f, want ~20 (14 + 6)", leftShift)
	}
	if absFloat32(dotShoalBAfter.Center().X-dotInfraAAfter.Center().X) > 1.5 || absFloat32(dotShoalBAfter.Center().X-dotPinnedAfter.Center().X) > 1.5 {
		t.Fatalf("right status anchor misaligned after HideProvider: shoalB=%.1f infraA=%.1f pinned=%.1f", dotShoalBAfter.Center().X, dotInfraAAfter.Center().X, dotPinnedAfter.Center().X)
	}

	// 5. Non-compact structured card mode:
	//    - Row 1 keeps the session title on the left and agent icon at the far right.
	//    - Project-grouped Row 2 places branch on the left and status/archive at the far right.
	//    - Cross-project Row 2 places project + device on the left and status at the far right,
	//      and Row 3 places branch on the left and Git badges at the far right.
	prefs = a.sidebarPrefs.Peek()
	prefs.Expanded = true
	prefs.HideProvider = false
	a.setSidebarPrefs(prefs)
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)

	expTitleA, okEA := tt.Find(shoalA.Title)
	expArchA, okEArch := tt.Find("Archive · " + shoalA.Title)
	expBranchA, okEBr := tt.Find("feat/grid-align")
	if !okEA || !okEArch || !okEBr {
		t.Fatalf("missing expanded grouped elements: title=%v arch=%v branch=%v", okEA, okEArch, okEBr)
	}
	if expBranchA.Y <= expTitleA.Y+10 {
		t.Fatalf("grouped card branch should sit on line 2 below title: title=%+v branch=%+v", expTitleA, expBranchA)
	}
	if absFloat32(expArchA.Center().Y-expTitleA.Center().Y) > 2 {
		t.Fatalf("grouped card trailing status/archive Y=%.1f not aligned with Row 1 title Y=%.1f", expArchA.Center().Y, expTitleA.Center().Y)
	}
	// Far-right status anchor aligns uniformly across Pinned, active project group, and inactive project group.
	expDotB, _ := tt.Find(sidebarUnreadDotLabel(LangEN, shoalB.Title))
	expDotInfra, _ := tt.Find(sidebarUnreadDotLabel(LangEN, infraA.Title))
	expDotPin, _ := tt.Find(sidebarUnreadDotLabel(LangEN, pinnedA.Title))
	if absFloat32(expDotB.Center().X-expDotInfra.Center().X) > 1.5 || absFloat32(expDotB.Center().X-expDotPin.Center().X) > 1.5 {
		t.Fatalf("non-compact right status anchor misaligned across groups: shoalB=%.1f infraA=%.1f pinned=%.1f", expDotB.Center().X, expDotInfra.Center().X, expDotPin.Center().X)
	}
	// Cross-project Pinned card aligns status on Row 1 with title, and places branch on Row 3 below.
	expPinTitle, _ := tt.Find(pinnedA.Title)
	expPinBranch, _ := tt.Find("main")
	if absFloat32(expDotPin.Center().Y-expPinTitle.Center().Y) > 2 || expPinBranch.Y <= expPinTitle.Y+20 {
		t.Fatalf("pinned card expected Row 1 title+status above Row 3 branch: title=%+v dot=%+v branch=%+v", expPinTitle, expDotPin, expPinBranch)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
}

func TestSidebarDeviceScopeSwitcherAndStructuredExpandedCards(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	a := NewApp(mc, Options{Lang: LangZH})
	p := a.sidebarPrefs.Peek()
	p.Recent = true
	p.Expanded = true
	a.setSidebarPrefs(p)

	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)

	// 1. Multi-host section heading ("动态") shows the device switcher aligned on its right edge,
	//    leaving the sidebar footer clean (Settings left, Theme right).
	headingRect, okHead := tt.Find(sideActivity[LangZH])
	scopeRect, okScope := tt.Find(sideDeviceScope[LangZH])
	if !okHead || !okScope {
		t.Fatalf("missing section header controls: heading=%v scope=%v texts=%v", okHead, okScope, tt.Texts())
	}
	if absFloat32(headingRect.Center().Y-scopeRect.Center().Y) > 3 || scopeRect.X <= headingRect.X {
		t.Fatalf("expected device switcher aligned right on Activity section heading: heading=%+v scope=%+v", headingRect, scopeRect)
	}
	if !tt.HasExactText(sideAllDevices[LangZH]) {
		t.Fatalf("expected default All devices label in section header switcher, texts=%v", tt.Texts())
	}

	// 2. Activity + non-compact uses a structured 3-row card:
	//    Row 1: Title | Status; Row 2: Project + Device | Agent; Row 3: Branch | Git badges.
	edgeRow, okRow := tt.Find("WSS 证书轮换与断线补齐 · codex · 空闲")
	edgeProj, okProj := tt.Find("edge-gateway")
	edgeHost, okHost := tt.Find("homelab-nas")
	edgeTitle, okTitle := tt.Find("WSS 证书轮换与断线补齐")
	edgeBranch, okBr := tt.Find("release/2.4")
	if !okRow || !okProj || !okHost || !okTitle || !okBr {
		t.Fatalf("missing edge card elements: row=%v proj=%v host=%v title=%v branch=%v", okRow, okProj, okHost, okTitle, okBr)
	}
	if !(edgeTitle.Y < edgeProj.Y && edgeProj.Y < edgeBranch.Y) {
		t.Fatalf("expected 3-row card order title < project < branch: title=%+v proj=%+v branch=%+v", edgeTitle, edgeProj, edgeBranch)
	}
	if absFloat32(edgeProj.Center().Y-edgeHost.Center().Y) > 2 || edgeHost.X <= edgeProj.X+edgeProj.W {
		t.Fatalf("expected device badge beside project on Row 2: proj=%+v host=%+v", edgeProj, edgeHost)
	}
	if edgeRow.H < 66 || edgeRow.H > 84 {
		t.Fatalf("3-row activity non-compact card height = %.1f, want 66..84", edgeRow.H)
	}

	// 2b. Compact mode omits host device badges completely from rows (hover card reveals full details).
	pCompact := a.sidebarPrefs.Peek()
	pCompact.Expanded = false
	a.setSidebarPrefs(pCompact)
	tt.Advance(350 * time.Millisecond)
	settleFrames(tt)
	if tt.HasExactText("homelab-nas") {
		t.Fatalf("compact mode should omit device labels from session rows, texts=%v", tt.Texts())
	}
	pCompact.Expanded = true
	a.setSidebarPrefs(pCompact)
	tt.Advance(350 * time.Millisecond)
	settleFrames(tt)

	// 3. Switching device scope via footer menu filters sessions to that host.
	if err := tt.Click(sideDeviceScope[LangZH]); err != nil {
		t.Fatalf("open device scope menu: %v", err)
	}
	settleFrames(tt)
	if err := tt.Click("homelab-nas"); err != nil {
		t.Fatalf("select homelab-nas: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if a.sidebarPrefs.Peek().HostFilter != "nas-linux" {
		t.Fatalf("HostFilter = %q, want nas-linux", a.sidebarPrefs.Peek().HostFilter)
	}
	if !tt.HasText("WSS 证书轮换与断线补齐") || tt.HasText("1000 条长会话虚拟化样本") {
		t.Fatalf("expected only homelab-nas sessions visible when scoped, texts=%v", tt.Texts())
	}

	// 4. Revealing a session on another host clears HostFilter back to All devices.
	localTarget := client.SessionKey{HostID: "local-mac", SessionID: "sess-long-history"}
	a.openAndRevealSession(localTarget, false)
	waitForUI(t, tt, 2*time.Second, "reveal cross-host session clears HostFilter", func() bool {
		return a.sidebarPrefs.Peek().HostFilter == "" && tt.HasText("1000 条长会话虚拟化样本")
	})

	// 5. Grouped mode renders compact pencil icon + count draft badge in header summary.
	p = a.sidebarPrefs.Peek()
	p.Recent = false
	a.setSidebarPrefs(p)
	tt.Advance(350 * time.Millisecond)
	settleFrames(tt)
	wantDraft := fmt.Sprintf("%d %s", 1, sideSummaryDraft[LangZH])
	if _, ok := tt.Find(wantDraft); !ok {
		t.Fatalf("expected pencil draft summary badge %q in group header, texts=%v", wantDraft, tt.Texts())
	}

	// 6. Single-host setup hides the footer device switcher automatically.
	a.hosts.Set(a.hosts.Peek()[:1])
	settleFrames(tt)
	if _, ok := tt.Find(sideDeviceScope[LangZH]); ok {
		t.Fatal("expected device switcher to hide when only one host exists")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
}

func TestSidebarShowcaseTimeLinkedGitHubAndWrappedGroups(t *testing.T) {
	mc := client.WithMockSidebarShowcase(client.NewMockClient(client.MockOptions{IncludeSidebarShowcaseFixtures: true}))
	a := NewApp(mc, Options{Lang: LangZH})
	p := a.sidebarPrefs.Peek()
	p.Recent = true
	p.Expanded = true
	a.setSidebarPrefs(p)

	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)

	// 1. Showcase fixtures include idle time-only sessions and status-resolved PR/Issue pills
	//    across both active and non-active sidebar sessions (OPEN, MERGED, CLOSED, COMPLETED).
	waitForUI(t, tt, 2*time.Second, "sidebar linked GitHub statuses resolved", func() bool {
		return tt.HasText("Issue #231 · 开放中") &&
			tt.HasText("PR #119 · 已合并") &&
			tt.HasText("PR #229 · 开放中") &&
			tt.HasText("PR #214 · 已关闭") &&
			tt.HasText("Issue #208 · 已完成")
	})
	for _, want := range []string{"35分", "2时", "#231", "#119", "#229", "#214", "#208"} {
		if !tt.HasText(want) {
			t.Fatalf("expected showcase text %q in expanded activity sidebar, texts=%v", want, tt.Texts())
		}
	}

	// 2. Hovering a sidebar PR/Issue pill opens its native GitHub preview card with status & title.
	pr229Rect, okPR := tt.Find("PR #229 · 开放中")
	if !okPR {
		t.Fatalf("missing PR #229 pill, texts=%v", tt.Texts())
	}
	tt.MoveTo(pr229Rect.Center())
	tt.Advance(githubPreviewOpenDelay + 120*time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "PR #229 hover preview card loaded", func() bool {
		return tt.HasText("feat(ui): 侧边栏分组卡片与关联 PR 徽标") && tt.HasText("xgrin/shoal #229") && tt.HasText("开放中")
	})
	tt.MoveTo(myui.Point{X: 5, Y: 5})
	tt.Advance(githubPreviewCloseDelay + 150*time.Millisecond)
	settleFrames(tt)

	// 3. Clicking a linked PR pill on a non-active sidebar card selects that session and opens
	//    the PR detail tab in the workspace inspector.
	if err := tt.Click("PR #229 · 开放中"); err != nil {
		t.Fatalf("click PR #229 pill: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "clicking PR #229 opens session and inspector tab", func() bool {
		if !a.inspectorOpen.Peek() || a.activeKey.Peek().SessionID != "sess-showcase-pr-time" {
			return false
		}
		st := a.panelSessionFor((panelTarget{host: "local-mac", parent: "sess-showcase-pr-time"}).scopeKey())
		return st.activeTabID.Peek() == "https://github.com/xgrin/shoal/pull/229"
	})
	a.inspectorOpen.Set(false)
	settleFrames(tt)

	// 4. Non-compact Row 1 places the Agent icon ahead of the title (hiding provider shifts title left).
	titleWithProvider, okTitle := tt.Find("优化长列表虚拟化滚动帧率")
	if !okTitle {
		t.Fatalf("missing showcase time-only session title, texts=%v", tt.Texts())
	}
	pHide := a.sidebarPrefs.Peek()
	pHide.HideProvider = true
	a.setSidebarPrefs(pHide)
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	titleWithoutProvider, okTitle2 := tt.Find("优化长列表虚拟化滚动帧率")
	if !okTitle2 {
		t.Fatal("missing showcase title after HideProvider")
	}
	if titleWithProvider.X <= titleWithoutProvider.X+10 {
		t.Fatalf("expected leading Agent icon ahead of title: withProvider.X=%.1f withoutProvider.X=%.1f", titleWithProvider.X, titleWithoutProvider.X)
	}
	pHide.HideProvider = false
	a.setSidebarPrefs(pHide)
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)

	// 5. Cross-project Row 2 splits Project (left) and Device pill (far right).
	edgeRow, okRow := tt.Find("WSS 证书轮换与断线补齐 · codex · 空闲")
	edgeProj, okProj := tt.Find("edge-gateway")
	edgeHost, okHost := tt.Find("homelab-nas")
	if !okRow || !okProj || !okHost {
		t.Fatalf("missing edge card row/proj/host: row=%v proj=%v host=%v", okRow, okProj, okHost)
	}
	if absFloat32(edgeProj.Center().Y-edgeHost.Center().Y) > 2 {
		t.Fatalf("expected project and device on same Row 2: proj=%+v host=%+v", edgeProj, edgeHost)
	}
	if edgeHost.X <= edgeProj.X+edgeProj.W+12 {
		t.Fatalf("expected device pill right-anchored away from project on Row 2: row=%+v proj=%+v host=%+v", edgeRow, edgeProj, edgeHost)
	}

	// 6. Grouped mode keeps project headers, wrapped sessions, elapsed time, and status-colored marks intact.
	pGrouped := a.sidebarPrefs.Peek()
	pGrouped.Recent = false
	pGrouped.Expanded = true
	a.setSidebarPrefs(pGrouped)
	tt.Advance(350 * time.Millisecond)
	settleFrames(tt)
	for _, want := range []string{"Shoal", "infra-tools", "edge-gateway", "35分", "2时", "Issue #231 · 开放中", "PR #229 · 开放中"} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q in grouped wrapped-card sidebar, texts=%v", want, tt.Texts())
		}
	}

	// 7. Device scope picker aligns host status dots on the exact same vertical column regardless of host name length.
	if err := tt.Click(sideDeviceScope[LangZH]); err != nil {
		t.Fatalf("open device scope menu: %v", err)
	}
	settleFrames(tt)
	dotMac, okMac := tt.Find("macOS · 已连接")
	dotNAS, okNAS := tt.Find("homelab-nas · 已连接")
	if !okMac || !okNAS {
		t.Fatalf("missing host status dots in device scope menu: mac=%v nas=%v texts=%v", okMac, okNAS, tt.Texts())
	}
	if absFloat32(dotMac.Center().X-dotNAS.Center().X) > 1 {
		t.Fatalf("host status dots must align vertically regardless of name length: mac=%+v nas=%+v", dotMac, dotNAS)
	}
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
}

func TestSidebarHideLocationPreferenceToggleAndRestart(t *testing.T) {
	dir := t.TempDir()
	store := client.NewPrefsStore(dir)
	seedPrefs := client.DefaultSidebarPrefs()
	seedPrefs.Recent = true
	seedPrefs.Expanded = true
	seedPrefs.HideLocation = true
	seedPrefs.Pinned = []client.SessionKey{{HostID: "nas-linux", SessionID: "sess-remote-edge"}}
	seedPrefs.Archived = []client.SessionKey{{HostID: "local-mac", SessionID: "sess-codex-stream"}}
	seedPrefs.OpenShelves = []string{"archived"}
	if err := store.SaveSidebar(seedPrefs); err != nil {
		t.Fatalf("seed legacy HideLocation prefs: %v", err)
	}

	// 1. Desktop loads persisted HideLocation=true: keeps all multi-host sessions visible
	//    across Activity, Pinned, and Archived shelf while hiding device pills on cards.
	mc := client.NewMockClient(client.MockOptions{})
	a := NewApp(mc, Options{Lang: LangZH, SidebarStore: store})
	defer a.Flush()
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	tt.Advance(350 * time.Millisecond)
	settleFrames(tt)

	if !a.sidebarPrefs.Peek().HideLocation {
		t.Fatal("expected persisted HideLocation=true on startup")
	}
	for _, title := range []string{"原生界面主题与自适应布局", "WSS 证书轮换与断线补齐", "Codex 流式输出与取消验证"} {
		if !tt.HasText(title) {
			t.Fatalf("HideLocation must keep session %q visible across all hosts, texts=%v", title, tt.Texts())
		}
	}
	if tt.HasExactText("homelab-nas") {
		t.Fatalf("expected host badge hidden when HideLocation=true, texts=%v", tt.Texts())
	}

	// 2. Toggling sideLocation in desktop view options reveals host badges live, then hides again.
	if err := tt.Click(sideSidebarViewOptions[LangZH]); err != nil {
		t.Fatalf("open view options: %v", err)
	}
	settleFrames(tt)
	if err := tt.Click(sideLocation[LangZH]); err != nil {
		t.Fatalf("toggle location on: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if a.sidebarPrefs.Peek().HideLocation {
		t.Fatal("expected HideLocation=false after toggling on")
	}
	if !tt.HasExactText("homelab-nas") {
		t.Fatalf("expected homelab-nas device pill visible after enabling location, texts=%v", tt.Texts())
	}
	if err := tt.Click(sideLocation[LangZH]); err != nil {
		t.Fatalf("toggle location off: %v", err)
	}
	tt.Key(0, myui.KeyEscape)
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if !a.sidebarPrefs.Peek().HideLocation || tt.HasExactText("homelab-nas") {
		t.Fatalf("expected HideLocation=true and host badge hidden again, pref=%v texts=%v", a.sidebarPrefs.Peek().HideLocation, tt.Texts())
	}
	a.Flush()

	// 3. Restart on narrow/mobile home restores HideLocation=true: keeps all hosts' sessions, hides host badges.
	a2 := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH, SidebarStore: client.NewPrefsStore(dir)})
	defer a2.Flush()
	tt2 := newUITester(t, a2.View, 390, 844)
	defer tt2.Close()
	tt2.SetPreferences(myui.Preferences{NoHover: true})
	tt2.Advance(350 * time.Millisecond)
	settleFrames(tt2)

	if !a2.sidebarPrefs.Peek().HideLocation {
		t.Fatal("expected HideLocation=true persisted across restart")
	}
	if !tt2.HasText("WSS 证书轮换与断线补齐") || !tt2.HasText("原生界面主题与自适应布局") {
		t.Fatalf("mobile home must retain all hosts' sessions when HideLocation=true, texts=%v", tt2.Texts())
	}
	if tt2.HasExactText("homelab-nas") {
		t.Fatalf("mobile home must hide host pill when HideLocation=true, texts=%v", tt2.Texts())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("desktop untracked reads: %v", u)
	}
	if u := tt2.Untracked(); len(u) > 0 {
		t.Fatalf("mobile untracked reads: %v", u)
	}
}

func TestMobileHomeTouchGitHubTargetsIndependent44DIP(t *testing.T) {
	mc := client.WithMockSidebarShowcase(client.NewMockClient(client.MockOptions{IncludeSidebarShowcaseFixtures: true}))
	a := NewApp(mc, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 390, 844)
	defer tt.Close()
	tt.SetPreferences(myui.Preferences{NoHover: true})
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)

	waitForUI(t, tt, 2*time.Second, "mobile home adjacent PR/Issue pills resolved", func() bool {
		return tt.HasText("PR #214 · 已关闭") && tt.HasText("Issue #208 · 已完成")
	})

	r214, ok214 := tt.Find("PR #214 · 已关闭")
	r208, ok208 := tt.Find("Issue #208 · 已完成")
	if !ok214 || !ok208 {
		t.Fatalf("missing adjacent pills: pr214=%v issue208=%v", ok214, ok208)
	}
	if r214.W < mobileTouchTarget || r214.H < mobileTouchTarget {
		t.Fatalf("PR #214 touch target too small: %+v (want >= %d×%d)", r214, mobileTouchTarget, mobileTouchTarget)
	}
	if r208.W < mobileTouchTarget || r208.H < mobileTouchTarget {
		t.Fatalf("Issue #208 touch target too small: %+v (want >= %d×%d)", r208, mobileTouchTarget, mobileTouchTarget)
	}
	if r214.X+r214.W > r208.X+0.5 {
		t.Fatalf("adjacent PR/Issue touch targets must not overlap: r214=%+v r208=%+v", r214, r208)
	}

	// 1. Edge click on PR #214 enters sess-remote-edge and opens PR #214 in mobile inspector.
	tt.ClickAt(myui.Point{X: r214.X + 2, Y: r214.Y + 2})
	waitForUI(t, tt, 2*time.Second, "edge click PR #214 opens PR tab", func() bool {
		if !a.mobileInspector.Peek() || a.activeKey.Peek().SessionID != "sess-remote-edge" {
			return false
		}
		st := a.panelSessionFor((panelTarget{host: "nas-linux", parent: "sess-remote-edge"}).scopeKey())
		return st.activeTabID.Peek() == "https://github.com/xgrin/shoal/pull/214"
	})

	// Return to home list and settle sheet/route exit transitions.
	a.mobileInspector.Set(false)
	a.router.Replace("/hosts")
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	r208, ok208 = tt.Find("Issue #208 · 已完成")
	if !ok208 {
		t.Fatal("missing Issue #208 after returning home")
	}

	// 2. Opposite-edge click on Issue #208 opens Issue #208 without hitting PR #214.
	tt.ClickAt(myui.Point{X: r208.X + r208.W - 2, Y: r208.Y + r208.H - 2})
	waitForUI(t, tt, 2*time.Second, "edge click Issue #208 opens Issue tab", func() bool {
		if !a.mobileInspector.Peek() || a.activeKey.Peek().SessionID != "sess-remote-edge" {
			return false
		}
		st := a.panelSessionFor((panelTarget{host: "nas-linux", parent: "sess-remote-edge"}).scopeKey())
		return st.activeTabID.Peek() == "https://github.com/xgrin/shoal/issues/208"
	})

	// 3. Returning home and clicking the parent card opens conversation without opening inspector.
	a.mobileInspector.Set(false)
	a.router.Replace("/hosts")
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	if err := tt.Click("WSS 证书轮换与断线补齐"); err != nil {
		t.Fatalf("click parent card title: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "parent card click opens chat", func() bool {
		return a.router.Path() == "/session/nas-linux/sess-remote-edge" && a.activeKey.Peek().SessionID == "sess-remote-edge"
	})
	if a.mobileInspector.Peek() {
		t.Fatal("parent card click must not open mobile inspector")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}

type scriptedSidebarGitHubClient struct {
	*client.MockClient
	mu        sync.Mutex
	states    map[string]string // url -> state (OPEN, MERGED, CLOSED)
	reqCounts map[string]int    // sessionID -> count
	blockSess string
	blockedCh chan struct{}
	releaseCh chan struct{}
	blockOnce bool
}

func (c *scriptedSidebarGitHubClient) Repository(_ context.Context, _ string, p protocol.RepositoryRequest) (protocol.RepositoryResult, error) {
	if p.Action != "github.status" {
		return protocol.RepositoryResult{}, nil
	}
	var release <-chan struct{}
	c.mu.Lock()
	if c.reqCounts == nil {
		c.reqCounts = make(map[string]int)
	}
	c.reqCounts[p.SessionID]++
	// Snapshot states at request start so a delayed response returns the stale value captured before release.
	var refs []protocol.GitHubReference
	for u, st := range c.states {
		refs = append(refs, protocol.GitHubReference{
			URL:   u,
			Title: "Item " + u[strings.LastIndex(u, "/")+1:],
			State: st,
		})
	}
	if p.SessionID == c.blockSess && !c.blockOnce {
		c.blockOnce = true
		if c.blockedCh != nil {
			close(c.blockedCh)
		}
		release = c.releaseCh
	}
	c.mu.Unlock()

	if release != nil {
		<-release
	}
	return protocol.RepositoryResult{GitHubRefs: refs}, nil
}

func TestSidebarLinkedStatusesBatchingURLSwapHostSwitchAndStaleDiscard(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	sc := &scriptedSidebarGitHubClient{
		MockClient: mc,
		states:     make(map[string]string),
		reqCounts:  make(map[string]int),
	}
	a := NewApp(sc, Options{Lang: LangZH})

	// Build 20 linked sessions on local-mac (> 16 batch cap) plus 1 linked session on nas-linux.
	now := time.Now()
	localSessions := make([]client.Session, 0, 20)
	for i := 1; i <= 20; i++ {
		u := fmt.Sprintf("https://github.com/xgrin/shoal/issues/%d", 100+i)
		sc.states[u] = "OPEN"
		localSessions = append(localSessions, client.Session{
			ID:          fmt.Sprintf("sess-batch-%02d", i),
			HostID:      "local-mac",
			WorkspaceID: "ws-shoal",
			Branch:      "main",
			Title:       fmt.Sprintf("批量会话 %02d", i),
			Provider:    client.ProviderClaude,
			State:       client.SessionIdle,
			GitHub:      []string{u},
			CreatedAt:   now.Add(-time.Duration(i) * time.Minute),
			UpdatedAt:   now.Add(-time.Duration(i) * time.Minute),
		})
	}
	nasURL := "https://github.com/xgrin/shoal/pull/701"
	sc.states[nasURL] = "MERGED"
	nasSession := client.Session{
		ID:          "sess-nas-linked",
		HostID:      "nas-linux",
		WorkspaceID: "ws-edge",
		Branch:      "release/2.4",
		Title:       "远端关联会话",
		Provider:    client.ProviderCodex,
		State:       client.SessionIdle,
		GitHub:      []string{nasURL},
		CreatedAt:   now.Add(-5 * time.Minute),
		UpdatedAt:   now.Add(-5 * time.Minute),
	}

	// Start scoped to local-mac only so nas-linux is hidden initially.
	p := a.sidebarPrefs.Peek()
	p.Recent = true
	p.Expanded = true
	p.HostFilter = "local-mac"
	a.setSidebarPrefs(p)

	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	a.sessionsByH.Set(map[string][]client.Session{
		"local-mac": localSessions,
		"nas-linux": {nasSession},
	})
	a.setActiveSession(localSessions[0])
	a.activeKey.Set(localSessions[0].Key())
	settleFrames(tt)

	// 1. All 20 local-mac sessions (including #17..#20 past the 16-item batch size) resolve.
	waitForUI(t, tt, 3*time.Second, "all 20 visible linked sessions resolved across batches", func() bool {
		for i := 1; i <= 20; i++ {
			id := fmt.Sprintf("sess-batch-%02d", i)
			u := fmt.Sprintf("https://github.com/xgrin/shoal/issues/%d", 100+i)
			st := a.panelSessionFor((panelTarget{host: "local-mac", parent: id}).scopeKey())
			if st.githubStates.Peek()[u] != "OPEN" {
				return false
			}
		}
		return true
	})
	sc.mu.Lock()
	nasReqsWhileHidden := sc.reqCounts["sess-nas-linked"]
	sc.mu.Unlock()
	if nasReqsWhileHidden != 0 {
		t.Fatalf("hidden host session should not be probed while filtered out, got %d requests", nasReqsWhileHidden)
	}

	// 2. Same-count URL replacement (length stays 1) triggers immediate re-fetch for new URL.
	swapURL := "https://github.com/xgrin/shoal/pull/902"
	sc.mu.Lock()
	sc.states[swapURL] = "CLOSED"
	sc.mu.Unlock()
	updatedLocal := slices.Clone(localSessions)
	updatedLocal[1].GitHub = []string{swapURL}
	a.sessionsByH.Set(map[string][]client.Session{
		"local-mac": updatedLocal,
		"nas-linux": {nasSession},
	})
	settleFrames(tt)
	waitForUI(t, tt, 2*time.Second, "same-count URL replacement resolves new link", func() bool {
		st := a.panelSessionFor((panelTarget{host: "local-mac", parent: "sess-batch-02"}).scopeKey())
		return st.githubStates.Peek()[swapURL] == "CLOSED"
	})

	// 3. Switching device filter to nas-linux triggers fetch for newly visible nas-linux session.
	p2 := a.sidebarPrefs.Peek()
	p2.HostFilter = "nas-linux"
	a.setSidebarPrefs(p2)
	settleFrames(tt)
	waitForUI(t, tt, 2*time.Second, "switching device scope resolves newly visible host session", func() bool {
		st := a.panelSessionFor((panelTarget{host: "nas-linux", parent: "sess-nas-linked"}).scopeKey())
		return st.githubStates.Peek()[nasURL] == "MERGED"
	})

	// 4. Stale background response is discarded if the session becomes active and receives fresher state.
	staleURL := "https://github.com/xgrin/shoal/pull/888"
	sc.mu.Lock()
	sc.states[staleURL] = "OPEN"
	sc.blockSess = "sess-nas-delayed"
	sc.blockedCh = make(chan struct{})
	sc.releaseCh = make(chan struct{})
	sc.blockOnce = false
	sc.mu.Unlock()
	delayedSess := client.Session{
		ID:          "sess-nas-delayed",
		HostID:      "nas-linux",
		WorkspaceID: "ws-edge",
		Branch:      "feat/delayed",
		Title:       "延迟响应校验",
		Provider:    client.ProviderCodex,
		State:       client.SessionIdle,
		GitHub:      []string{staleURL},
		CreatedAt:   now.Add(-2 * time.Minute),
		UpdatedAt:   now.Add(-2 * time.Minute),
	}
	a.sessionsByH.Set(map[string][]client.Session{
		"local-mac": updatedLocal,
		"nas-linux": {nasSession, delayedSess},
	})
	settleFrames(tt)
	select {
	case <-sc.blockedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for background github.status request to start")
	}

	// Session becomes active while background request is still blocked, and active watcher gets MERGED.
	sc.mu.Lock()
	sc.states[staleURL] = "MERGED"
	sc.mu.Unlock()
	a.setActiveSession(delayedSess)
	a.activeKey.Set(delayedSess.Key())
	settleFrames(tt)
	waitForUI(t, tt, 2*time.Second, "active watcher receives fresh MERGED state", func() bool {
		st := a.panelSessionFor((panelTarget{host: "nas-linux", parent: "sess-nas-delayed"}).scopeKey())
		return st.githubStates.Peek()[staleURL] == "MERGED"
	})

	// Release the older background request (returning OPEN); wait for its UI callback to finish,
	// verify it releases its in-flight slot without overwriting MERGED, and confirm that after
	// expiring cache and switching away from delayedSess the same URL refreshes to CLOSED.
	close(sc.releaseCh)
	waitForUI(t, tt, 2*time.Second, "stale background request releases sidebar in-flight slot", func() bool {
		_, stillLoading := a.sidebarGitHubLoading[delayedSess.Key()]
		return !stillLoading && len(a.sidebarGitHubLoading) == 0
	})
	stDelayed := a.panelSessionFor((panelTarget{host: "nas-linux", parent: "sess-nas-delayed"}).scopeKey())
	if got := stDelayed.githubStates.Peek()[staleURL]; got != "MERGED" {
		t.Fatalf("stale background response overwrote fresher active status: got %q, want MERGED", got)
	}

	sc.mu.Lock()
	sc.states[staleURL] = "CLOSED"
	sc.mu.Unlock()
	stDelayed.linkedAt = time.Now().Add(-2 * time.Minute)
	a.setActiveSession(nasSession)
	a.activeKey.Set(nasSession.Key())
	settleFrames(tt)
	waitForUI(t, tt, 2*time.Second, "switching away refreshes same URL to CLOSED after cache expiry", func() bool {
		return stDelayed.githubStates.Peek()[staleURL] == "CLOSED"
	})
}
