package ui

import (
	"testing"

	"github.com/XGrin/Shoal/internal/client"
	myui "github.com/egoist/mygo/ui"
)

func TestDesktopSendToolApprovalAndDiffFlow(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mock, Options{Theme: ThemeLight, Lang: LangZH})

	tt := myui.NewTester(app.View, 1280, 800)
	defer tt.Close()
	tt.Frame()

	if !tt.HasText("Local · macOS") {
		t.Fatalf("expected active host in sidebar; texts=%q", tt.Texts())
	}
	if !tt.HasText("命令权限确认") {
		t.Fatalf("expected structured approval dock; texts=%q", tt.Texts())
	}
	if !tt.HasText("中风险") {
		t.Fatalf("expected explicit risk badge on approval dock; texts=%q", tt.Texts())
	}

	// Open the right-hand Diff panel via the borderless panel icon and verify Diff file shows.
	if err := tt.Click("切换变更面板"); err != nil {
		t.Fatalf("toggle diff inspector: %v", err)
	}
	tt.Frame()
	if !tt.HasText("internal/ui/theme.go") {
		t.Fatalf("expected Diff inspector file entry; texts=%q", tt.Texts())
	}

	// Expand a collapsed inline tool activity row and verify detail output.
	if err := tt.Click("Read docs/05-ui-ux.md · 84 lines"); err != nil {
		t.Fatalf("click tool disclosure: %v", err)
	}
	tt.Frame()
	if !tt.HasText("docs/05-ui-ux.md") {
		t.Fatalf("expected expanded tool detail; texts=%q", tt.Texts())
	}

	// Approve pending command via tactile option row.
	if err := tt.Click("允许执行"); err != nil {
		t.Fatalf("click approve: %v", err)
	}
	tt.Frame()
	if !tt.HasText("已允许") {
		t.Fatalf("expected approved state; texts=%q", tt.Texts())
	}

	// Type into composer and submit.
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("focus composer: %v", err)
	}
	tt.Type("检查无框极简界面与流式渲染")
	tt.Frame()
	if err := tt.Click("发送"); err != nil {
		t.Fatalf("click send: %v", err)
	}
	tt.Frame()
	if !tt.HasText("检查无框极简界面与流式渲染") {
		t.Fatalf("sent user message missing; texts=%q", tt.Texts())
	}
	if !tt.HasText("初步方案") {
		t.Fatalf("assistant reply missing; texts=%q", tt.Texts())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", u)
	}
}

func TestMultiHostSwitchAndOfflineRecovery(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mock, Options{Theme: ThemeDark, Lang: LangZH})

	tt := myui.NewTester(app.View, 1280, 800)
	defer tt.Close()
	tt.Frame()

	// Select session directly under remote host homelab-nas in the grouped sidebar.
	if err := tt.Click("WSS 证书轮换与断线补齐 · codex · 空闲"); err != nil {
		t.Fatalf("select remote session: %v", err)
	}
	tt.Frame()
	if !tt.HasText("edge-gateway @ homelab-nas") {
		t.Fatalf("expected remote host/workspace header; texts=%q", tt.Texts())
	}

	// Simulate remote host going offline and verify cached banner + draft preservation.
	if err := mock.SetHostConnState("nas-linux", client.ConnOffline, "network unreachable"); err != nil {
		t.Fatalf("SetHostConnState: %v", err)
	}
	tt.Frame()
	if !tt.HasText("显示缓存快照") {
		t.Fatalf("expected offline cached banner; texts=%q", tt.Texts())
	}
	if got := app.draft.Peek(); got == "" {
		t.Fatalf("expected remote session draft to remain preserved while offline")
	}

	if err := tt.Click("重新连接"); err != nil {
		t.Fatalf("click reconnect: %v", err)
	}
	tt.Frame()
	if tt.HasText("显示缓存快照") {
		t.Fatalf("offline banner should clear after reconnect")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", u)
	}
}

func TestResponsiveMobileRouterAndSafeArea(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mock, Options{Theme: ThemeDark, Lang: LangZH})

	tt := myui.NewTester(app.View, 390, 844)
	defer tt.Close()
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()

	if !tt.HasText("原生界面主题与自适应布局") {
		t.Fatalf("expected mobile session list on /hosts; texts=%q", tt.Texts())
	}

	if err := tt.Click("原生界面主题与自适应布局 · claude · 待审批"); err != nil {
		t.Fatalf("tap session on mobile: %v", err)
	}
	tt.Frame()
	if !tt.HasText("命令权限确认") {
		t.Fatalf("expected approval dock on mobile session detail; texts=%q", tt.Texts())
	}

	// Simulate soft keyboard opening.
	tt.SetInsets(59, 0, 336, 0)
	tt.Frame()

	// Navigate back via circular back button.
	if err := tt.Click("返回"); err != nil {
		t.Fatalf("tap Back: %v", err)
	}
	tt.Frame()
	if !tt.HasText("WSS 证书轮换与断线补齐") {
		t.Fatalf("expected /hosts feed after Back; texts=%q", tt.Texts())
	}

	// Resize dynamically across mobile -> tablet -> desktop breakpoints.
	tt.SetInsets(0, 0, 0, 0)
	tt.Resize(780, 844)
	tt.Frame()
	tt.Resize(1280, 844)
	tt.Frame()
	if !tt.HasText("全部主机") {
		t.Fatalf("expected desktop sidebar after resizing to 1280; texts=%q", tt.Texts())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", u)
	}
}

func TestChineseIMECompositionDoesNotPrematurelySubmit(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mock, Options{Theme: ThemeLight, Lang: LangZH})

	tt := myui.NewTester(app.View, 1180, 760)
	defer tt.Close()
	tt.Frame()

	// Switch to an idle session so sending is enabled once IME commits.
	if err := tt.Click("WSS 证书轮换与断线补齐 · codex · 空闲"); err != nil {
		t.Fatalf("select idle session: %v", err)
	}
	tt.Frame()

	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("focus composer: %v", err)
	}
	beforeCount := len(app.rows.Peek())

	tt.Compose("zhongwen", 8)
	tt.Frame()
	tt.Key(myui.Cmd, myui.KeyEnter)
	tt.Frame()
	if got := len(app.rows.Peek()); got != beforeCount {
		t.Fatalf("message submitted during active IME composition: before=%d after=%d", beforeCount, got)
	}

	tt.Compose("", 0)
	tt.Type("中文输入法确认后发送")
	tt.Frame()
	tt.Key(myui.Cmd, myui.KeyEnter)
	tt.Frame()
	if !tt.HasText("中文输入法确认后发送") {
		t.Fatalf("committed Chinese text was not sent; texts=%q", tt.Texts())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", u)
	}
}

func TestLongSession1000ItemsVirtualization(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mock, Options{Theme: ThemeLight, Lang: LangZH})

	tt := myui.NewTester(app.View, 1280, 800)
	defer tt.Close()
	tt.Frame()

	if err := tt.Click("1000 条长会话虚拟化样本 · claude · 空闲"); err != nil {
		t.Fatalf("select 1000-item session: %v", err)
	}
	tt.Frame()

	if got := len(app.rows.Peek()); got != 1000 {
		t.Fatalf("expected 1000 rows loaded, got %d", got)
	}
	if !tt.HasText("1000") {
		t.Fatalf("expected tail of 1000-item session in view; texts=%q", tt.Texts())
	}

	tt.Scroll(myui.Point{X: 600, Y: 400}, 0, -1800)
	tt.Frame()
	if !tt.HasText("回到底部") {
		t.Fatalf("expected Jump-to-latest pill after scrolling up; texts=%q", tt.Texts())
	}
	if err := tt.Click("回到底部"); err != nil {
		t.Fatalf("click Jump-to-latest: %v", err)
	}
	tt.Frame()
	if !tt.HasText("1000") {
		t.Fatalf("expected tail item back in view after jumping to latest")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", u)
	}
}

func TestSettingsThemeAndLanguageSwitch(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mock, Options{Theme: ThemeLight, Lang: LangZH})

	tt := myui.NewTester(app.View, 1280, 800)
	defer tt.Close()
	tt.Frame()

	if err := tt.Click("设置"); err != nil {
		t.Fatalf("open settings: %v", err)
	}
	tt.Frame()
	if err := tt.Click("English"); err != nil {
		t.Fatalf("switch language to English: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Appearance") {
		t.Fatalf("expected English settings labels; texts=%q", tt.Texts())
	}
	if err := tt.Click("Dark"); err != nil {
		t.Fatalf("switch theme to Dark: %v", err)
	}
	tt.Frame()
	if app.themeMode.Peek() != ThemeDark {
		t.Fatalf("expected ThemeDark, got %v", app.themeMode.Peek())
	}
	if err := tt.Click("Back"); err != nil {
		t.Fatalf("return from settings: %v", err)
	}
	tt.Frame()
	if !tt.HasText("All hosts") {
		t.Fatalf("expected sidebar visible after returning from settings; texts=%q", tt.Texts())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", u)
	}
}

func TestUnfocusedWindowShortcutsAndApprovalScope(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mock, Options{Theme: ThemeDark, Lang: LangZH})

	tt := myui.NewTester(app.View, 1280, 800)
	defer tt.Close()
	tt.Frame()

	// Zero focus at startup: Cmd+B must still toggle sidebar via window-level Shortcut.
	tt.Key(myui.Cmd, myui.KeyB)
	tt.Frame()
	if app.sidebarOpen.Peek() {
		t.Fatalf("expected Cmd+B to close sidebar without focused element")
	}
	tt.Key(myui.Cmd, myui.KeyB)
	tt.Frame()
	if !app.sidebarOpen.Peek() {
		t.Fatalf("expected second Cmd+B to reopen sidebar")
	}

	// Open settings with Cmd+, and press '2': hidden approval must NOT be resolved.
	tt.Key(myui.Cmd, myui.KeyComma)
	tt.Frame()
	if !app.settingsOpen.Peek() {
		t.Fatalf("expected Cmd+, to open settings without focus")
	}
	tt.Key(0, myui.Key2)
	tt.Frame()
	if app.pendingApprovalPeek() == nil {
		t.Fatalf("approval shortcut '2' should be blocked while settings overlay is open")
	}

	// Close settings, then press '2' with no focused input -> denies the visible approval.
	tt.Key(myui.Cmd, myui.KeyComma)
	tt.Frame()
	tt.Key(0, myui.Key2)
	tt.Frame()
	if app.pendingApprovalPeek() != nil {
		t.Fatalf("expected shortcut '2' to deny visible pending approval")
	}
	if !tt.HasText("已拒绝") {
		t.Fatalf("expected denied state text after pressing '2'; texts=%q", tt.Texts())
	}

	// Cmd+N with no focus creates a new session.
	beforeSessions := len(mock.Sessions("local-mac", ""))
	tt.Key(myui.Cmd, myui.KeyN)
	tt.Frame()
	if got := len(mock.Sessions("local-mac", "")); got != beforeSessions+1 {
		t.Fatalf("expected Cmd+N to create new session without focus: before=%d after=%d", beforeSessions, got)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", u)
	}
}

func TestDesktopToMobileResizePreservesSelectedSessionAndDraft(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mock, Options{Theme: ThemeDark, Lang: LangZH})

	// Start in mobile width and enter local session A so mobile router holds /session/local-mac/sess-shoal-ui.
	tt := myui.NewTester(app.View, 390, 844)
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("原生界面主题与自适应布局 · claude · 待审批"); err != nil {
		t.Fatalf("open session A on mobile: %v", err)
	}
	tt.Frame()

	// Expand to desktop, type draft in A, then switch to remote session B.
	tt.Resize(1280, 844)
	tt.Frame()
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("focus composer on A: %v", err)
	}
	tt.Type("本地草稿保留验证")
	tt.Frame()

	if err := tt.Click("WSS 证书轮换与断线补齐 · codex · 空闲"); err != nil {
		t.Fatalf("switch to remote session B on desktop: %v", err)
	}
	tt.Frame()
	if !tt.HasText("edge-gateway @ homelab-nas") {
		t.Fatalf("expected session B header on desktop; texts=%q", tt.Texts())
	}

	// Shrink back to mobile: active session MUST remain B, never silently reverting to A.
	tt.Resize(390, 844)
	tt.Frame()
	if got := app.activeKey.Peek(); got.HostID != "nas-linux" || got.SessionID != "sess-remote-edge" {
		t.Fatalf("desktop->mobile resize reverted active session to %+v", got)
	}
	if !tt.HasText("edge-gateway @ homelab-nas") {
		t.Fatalf("expected session B header after shrinking to mobile; texts=%q", tt.Texts())
	}

	// Return to desktop and switch back to A: verify UI draft survived the round-trip.
	tt.Resize(1280, 844)
	tt.Frame()
	if err := tt.Click("原生界面主题与自适应布局 · claude · 待审批"); err != nil {
		t.Fatalf("switch back to session A: %v", err)
	}
	tt.Frame()
	if got := app.draft.Peek(); got != "本地草稿保留验证" {
		t.Fatalf("expected session A draft preserved across switch, got %q", got)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", u)
	}
}
