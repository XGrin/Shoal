package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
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
	click("动态")
	click("edge-gateway")
	tt.Advance(350 * time.Millisecond)
	if tt.HasText(title) {
		t.Fatal("collapsed project still shows sessions")
	}
	click("侧边栏显示选项")
	click("动态")
	if !tt.HasText(title) {
		t.Fatal("missing remote session")
	}
	click("侧边栏显示选项")
	click("动态")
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
	if err := tt.Click("动态"); err != nil {
		t.Fatal(err)
	}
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
	tt.Type("评")
	// Simulate a background session update while typing; the inline editor must preserve input.
	a.sessionsByH.Set(a.sessionsByH.Peek())
	settleFrames(tt)
	tt.Type("审")
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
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

func TestSidebarOrganizeLevels(t *testing.T) {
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
	menu := func(label string) { t.Helper(); click("侧边栏显示选项"); click(label) }
	menu("动态")
	click("项目")
	tt.Advance(350 * time.Millisecond)
	if tt.HasText("edge-gateway") {
		t.Fatal("heading did not fold")
	}
	click("项目")
	tt.Advance(350 * time.Millisecond)
	menu("按项目")
	if !tt.HasText("设备") || tt.HasText("edge-gateway") {
		t.Fatal("device only")
	}
	menu("按设备")
	if !tt.HasText("会话") {
		t.Fatal("flat")
	}
	menu("按项目")
	if !tt.HasText("项目") || !tt.HasText("edge-gateway") {
		t.Fatal("project only")
	}
	menu("按设备")
	click("侧边栏显示选项")
	x, _ := tt.Find("按项目")
	y, _ := tt.Find("按设备")
	tt.Drag(x.Center(), y.Center())
	settleFrames(tt)
	if !a.sidebarPrefs.Peek().DeviceFirst {
		t.Fatal("level drag failed")
	}
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)
	if !tt.HasText("设备") || !tt.HasText("edge-gateway") {
		t.Fatal("device first")
	}
	menu("动态")
	menu("动态")
	if !tt.HasText("设备") {
		t.Fatal("lost order")
	}
	menu("创建分区")
	tt.Type("更改")
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)
	if !tt.HasText("新建分区") {
		t.Fatal("escape failed")
	}
}

func TestSidebarRevealMotion(t *testing.T) {
	for _, together := range []bool{true, false} {
		open := myui.NewSignal(true)
		tt := myui.NewTester(func() {
			myui.Column().Style(s.Width(200)).Children(func() {
				sidebarHeading("项目", 2, open.Get, func() { open.Set(!open.Peek()) })
				sidebarReveal(open.Get, together, func() { myui.Text("内容").Style(s.Height(100)) }, nil)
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
	// Legacy JSON without workingShelf must default WorkingShelf=true and clamp negative ArchiveAfterDays.
	if err := os.WriteFile(filepath.Join(dir, "prefs.json"), []byte(`{"sidebar":{"recent":true,"archiveAfterDays":-3}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded := store.LoadSidebar()
	if !loaded.Recent || !loaded.WorkingShelf || loaded.ArchiveAfterDays != 0 {
		t.Fatalf("legacy sidebar defaults = %+v", loaded)
	}

	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH, SidebarStore: store})
	tt := myui.NewTester(a.View, 1280, 820)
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
	if !persisted.Recent || !persisted.WorkingShelf || persisted.ArchiveAfterDays != 7 {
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
	tt := myui.NewTester(a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	now := time.Now()
	host := "local-mac"
	p := a.sidebarPrefs.Peek()
	p.WorkingShelf = false // keep running row visible directly in main Activity feed
	a.saveSidebar(p)
	a.sessionsByH.Set(map[string][]client.Session{
		host: {
			{ID: "st-run", HostID: host, WorkspaceID: "ws-shoal", Title: "运行测试", State: client.SessionRunning, ElapsedLabel: "91m", UpdatedAt: now},
			{ID: "st-apr", HostID: host, WorkspaceID: "ws-shoal", Title: "审批测试", State: client.SessionWaitingApproval, ElapsedLabel: "92m", UpdatedAt: now.Add(-time.Minute)},
			{ID: "st-err", HostID: host, WorkspaceID: "ws-shoal", Title: "失败测试", State: client.SessionError, ElapsedLabel: "93m", UpdatedAt: now.Add(-2 * time.Minute)},
			{ID: "st-idle", HostID: host, WorkspaceID: "ws-shoal", Title: "空闲测试", State: client.SessionIdle, ElapsedLabel: "94m", UpdatedAt: now.Add(-3 * time.Minute)},
		},
	})
	settleFrames(tt)

	// Active/approval/error rows render Zeron trailing status icons instead of elapsed labels; idle row keeps elapsed label.
	for _, hiddenTime := range []string{"91分", "92分", "93分"} {
		if tt.HasText(hiddenTime) {
			t.Fatalf("expected active/attention row to show trailing status icon instead of %q", hiddenTime)
		}
	}
	if !tt.HasText("94分") {
		t.Fatal("expected idle row to keep trailing elapsed time")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestSidebarRevealOnMentionAndNavigation(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := myui.NewTester(a.View, 1280, 800)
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
	a.selectSession(activeBefore, false)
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
	a.selectSession(activeBefore, false)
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
	tt.Advance(350 * time.Millisecond)
	settleFrames(tt)
	if !slices.Contains(a.sidebarPrefs.Peek().OpenShelves, "sleep") {
		t.Fatalf("expected sleep shelf to auto-open, got OpenShelves=%v", a.sidebarPrefs.Peek().OpenShelves)
	}
	if !tt.HasText(target.Title) {
		t.Fatalf("expected snoozed target %q visible after reveal", target.Title)
	}

	// 4. Grouped mode: folded heading + folded project + folded device + mismatched project filter -> clears filter and unfolds all ancestors.
	a.selectSession(activeBefore, false)
	a.snooze(target.Key(), time.Time{})
	p = a.sidebarPrefs.Peek()
	p.Recent = false
	p.HideDevice = false
	p.DeviceFirst = false
	p.SkipProject = false
	p.ShowFilter = true
	p.Filter = client.SidebarGroupKey{Host: "local-mac", Workspace: "ws-shoal"}
	p.Folded = []client.SidebarGroupKey{
		{Section: "heading:projects"},
		{Host: target.HostID, Workspace: target.WorkspaceID},
		{Host: target.HostID, Workspace: target.WorkspaceID, Section: "device"},
	}
	a.saveSidebar(p)
	tt.Advance(350 * time.Millisecond)
	settleFrames(tt)
	if tt.HasText(target.Title) {
		t.Fatalf("expected filtered/folded target %q to be hidden", target.Title)
	}
	a.openAndRevealSession(target.Key(), false)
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
	a.selectSession(activeBefore, false)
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
	tt.Advance(350 * time.Millisecond)
	settleFrames(tt)
	if slices.Contains(a.sidebarPrefs.Peek().Folded, client.SidebarGroupKey{Section: "custom:评审"}) {
		t.Fatalf("expected custom section to unfold, Folded=%+v", a.sidebarPrefs.Peek().Folded)
	}
	if !tt.HasText(target.Title) {
		t.Fatalf("expected custom-section target %q visible after reveal", target.Title)
	}

	// 6. Working shelf in Activity mode: collapsed "进行中" shelf -> auto-opens "working" shelf.
	a.selectSession(activeBefore, false)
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
