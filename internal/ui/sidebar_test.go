package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	myui "github.com/egoist/mygo/ui"
)

func TestSidebarProjectOrder(t *testing.T) {
	sessions := []client.Session{{ID: "older", WorkspaceID: "one"}, {ID: "recent", WorkspaceID: "one", UpdatedAt: time.Unix(20, 0)}, {ID: "free", UpdatedAt: time.Unix(10, 0)}}
	groups := sidebarGroups("host", []client.Workspace{{ID: "empty"}, {ID: "one", Name: "Project"}}, sessions, "Chats")
	if len(groups) != 2 || groups[0].name != "Project" || len(groups[0].sessions) != 2 || groups[0].sessions[0].ID != "recent" || groups[1].name != "Chats" {
		t.Fatalf("groups %+v", groups)
	}
}

func TestSidebarProjectNavigation(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := myui.NewTester(a.View, 1280, 800)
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
	click("按项目")
	click("edge-gateway")
	if tt.HasText(title) {
		t.Fatal("collapsed project still shows sessions")
	}
	click("侧边栏显示选项")
	click("动态")
	if !tt.HasText(title) {
		t.Fatal("missing remote session")
	}
	click("侧边栏显示选项")
	click("按项目")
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
	tt := myui.NewTester(a.View, 1280, 800)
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
	if err := tt.Click("按项目"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	if tt.HasText(title) || !tt.HasText("已归档") {
		t.Fatal("missing archived session")
	}
	if err := tt.Click("已归档"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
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
	tt := myui.NewTester(a.View, 1280, 800)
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
	tt.Drag(from, to)
	settleFrames(tt)
	pins := a.sidebarPrefs.Peek().Pinned
	if len(pins) != 2 || pins[0].SessionID != "sess-codex-stream" {
		t.Fatalf("pins %+v", pins)
	}
	tt.Drag(point("Codex 流式输出与取消验证"), point("原生界面主题与自适应布局 · claude · 待审批"))
	settleFrames(tt)
	if a.sidebarPrefs.Peek().Pinned[1] != pins[0] {
		t.Fatal("reorder failed")
	}
}

func TestSidebarSectionAndSnooze(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := myui.NewTester(a.View, 1280, 800)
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
	click("创建分区")
	click(a.strPeek().FieldName)
	tt.Type("评审")
	click(a.strPeek().Save)
	if !tt.HasText("评审") {
		t.Fatal("section missing")
	}
	const title = "Codex 流式输出与取消验证"
	row, _ := tt.Find(title)
	header, _ := tt.Find("评审")
	tt.Drag(row.Center(), header.Center())
	settleFrames(tt)
	if len(a.sidebarPrefs.Peek().Sections[0].Sessions) != 1 {
		t.Fatal("section drop failed")
	}
	key := a.sidebarPrefs.Peek().Sections[0].Sessions[0]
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
	a.saveSidebar(client.SidebarPrefs{Sections: []client.SidebarSection{{Name: "team"}}, Pinned: []client.SessionKey{x, x, y}})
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
	p := client.SidebarPrefs{Recent: true, HideDevice: true}
	check := func(want client.SessionKey) {
		t.Helper()
		v := buildSidebar(hosts, nil, sessions, p, LangZH, time.Now())
		if len(v.groups) != 1 || len(v.groups[0].sessions) != 2 || v.groups[0].sessions[0].Key() != want {
			t.Fatalf("groups %+v", v.groups)
		}
	}
	check(second.Key())
	p.ByCreated = true
	check(first.Key())
	p.Pinned = []client.SessionKey{second.Key(), first.Key()}
	check(second.Key())
	p.Pinned = nil
	p.Sections = []client.SidebarSection{{Name: "Team", Sessions: []client.SessionKey{second.Key(), first.Key()}}}
	check(first.Key())
}

func TestSidebarScrollSurvivesRefresh(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := myui.NewTester(a.View, 1120, 720)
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
	tt.Scroll(myui.Point{X: 110, Y: 360}, 0, 480)
	settleFrames(tt)
	anchor, ok := tt.Find("side-020")
	if !ok || anchor.Y > 680 || anchor.Y < 150 {
		t.Fatalf("scroll did not reach target: %v", anchor)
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
	tt := myui.NewTester(a.View, 1100, 750)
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
	a.sidebarBack = append(a.sidebarBack, client.SessionKey{HostID: "missing", SessionID: "missing"})
	a.stepSidebar(&a.sidebarBack, &a.sidebarForward)
	if a.activeKey.Peek() != initial {
		t.Fatal("back failed")
	}
	a.stepSidebar(&a.sidebarForward, &a.sidebarBack)
	if a.activeKey.Peek() != other {
		t.Fatal("forward failed")
	}
}

func TestSidebarCopyLinkAndShortcut(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := myui.NewTester(a.View, 1100, 740)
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
	tt := myui.NewTester(a.View, 1100, 740)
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
