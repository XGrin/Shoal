package ui

import (
	"errors"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	myui "github.com/egoist/mygo/ui"
)

func TestDesktopSendToolApprovalAndDiffFlow(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mock, Options{Theme: ThemeLight, Lang: LangZH})

	tt := myui.NewTester(app.View, 1280, 800)
	defer tt.Close()
	tt.Frame()

	if !tt.HasText("macOS") {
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
	if !tt.HasText("homelab-nas  ›  edge-gateway") {
		t.Fatalf("expected remote host/workspace context; texts=%q", tt.Texts())
	}

	// Simulate remote host going offline and verify quiet inline reconnect control (zero top banner) + draft preservation.
	if err := mock.SetHostConnState("nas-linux", client.ConnOffline, "network unreachable"); err != nil {
		t.Fatalf("SetHostConnState: %v", err)
	}
	tt.Frame()
	if tt.HasText("显示缓存快照") {
		t.Fatalf("top alert banner must never be shown")
	}
	if !tt.HasText("已断开") || !tt.HasText("重新连接") {
		t.Fatalf("expected inline offline status + reconnect control; texts=%q", tt.Texts())
	}
	if got := app.draft.Peek(); got == "" {
		t.Fatalf("expected remote session draft to remain preserved while offline")
	}

	if err := tt.Click("重新连接"); err != nil {
		t.Fatalf("click reconnect: %v", err)
	}
	tt.Frame()
	if tt.HasText("重新连接") {
		t.Fatalf("inline offline reconnect control should clear after reconnect")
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
	if !tt.HasText("新建会话") {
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
	if !tt.HasText("New session") {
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

	// Cmd+N with no focus enters ephemeral draft-compose mode without prematurely persisting an empty session.
	beforeSessions := len(mock.Sessions("local-mac", ""))
	tt.Key(myui.Cmd, myui.KeyN)
	tt.Frame()
	if got := len(mock.Sessions("local-mac", "")); got != beforeSessions {
		t.Fatalf("expected Cmd+N to enter lazy draft mode without creating empty session: before=%d after=%d", beforeSessions, got)
	}
	if app.activeKey.Peek().SessionID != "" || app.draftWorkspaceID.Peek() == "" {
		t.Fatalf("expected activeKey cleared and draftWorkspaceID set after Cmd+N")
	}
	// Typing and sending lazily creates and persists the session on first message.
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("focus draft composer: %v", err)
	}
	tt.Type("首次发送才落盘会话")
	tt.Frame()
	if err := tt.Click("发送"); err != nil {
		t.Fatalf("send first message in draft session: %v", err)
	}
	tt.Frame()
	if got := len(mock.Sessions("local-mac", "")); got != beforeSessions+1 {
		t.Fatalf("expected session persisted on first send: before=%d after=%d", beforeSessions, got)
	}
	createdKey := app.activeKey.Peek()
	app.deleteSession(createdKey)
	tt.Frame()
	if got := len(mock.Sessions("local-mac", "")); got != beforeSessions {
		t.Fatalf("expected deleted session removed from host list: before=%d after=%d", beforeSessions, got)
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
	if !tt.HasText("homelab-nas  ›  edge-gateway") {
		t.Fatalf("expected session B context on desktop; texts=%q", tt.Texts())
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

func TestZeronPaletteModelSelectorAndSeparatedSettings(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	engPrefs := client.DefaultLocalEnginePrefs()
	app := NewApp(mock, Options{
		Theme: ThemeDark,
		Lang:  LangZH,
		GetLocalEnginePrefs: func() client.LocalEnginePrefs {
			return engPrefs
		},
		SetLocalEnginePrefs: func(next client.LocalEnginePrefs) error {
			engPrefs = next
			return nil
		},
	})

	tt := myui.NewTester(app.View, 1280, 800)
	defer tt.Close()
	tt.Frame()

	// 1. Open redesigned Model Selector popover: Claude hides Reasoning Effort; switching to Codex shows it and supports keyboard/drag.
	if err := tt.Click("Model"); err != nil {
		t.Fatalf("click Model trigger: %v", err)
	}
	tt.Frame()
	if tt.HasText("推理强度") || !tt.HasText("claude-opus-4.6") || !tt.HasText("gpt-5.4") {
		t.Fatalf("expected Claude to hide unsupported reasoning effort slider while listing models; texts=%q", tt.Texts())
	}
	if err := tt.Click("gpt-5.4"); err != nil {
		t.Fatalf("switch to Codex gpt-5.4: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Model"); err != nil {
		t.Fatalf("reopen Model trigger for Codex: %v", err)
	}
	tt.Frame()
	if !tt.HasText("推理强度") {
		t.Fatalf("expected Codex to show reasoning effort slider; texts=%q", tt.Texts())
	}
	if err := tt.Focus("Reasoning effort slider"); err != nil {
		t.Fatalf("focus reasoning effort slider: %v", err)
	}
	tt.Key(0, myui.KeyRight)
	tt.Frame()
	if got := effortIndex(app.reasoningEffort.Peek()); got != 3 {
		t.Fatalf("expected reasoningEffort=3 (Max) after KeyRight, got %d", got)
	}
	// Verify changing effort across Max -> High -> Medium -> Low never shifts the popover or slider rect.
	sliderRect, ok := tt.Find("Reasoning effort slider")
	if !ok {
		t.Fatalf("expected Reasoning effort slider rect")
	}
	for _, wantLvl := range []int{2, 1, 0} {
		tt.Key(0, myui.KeyLeft)
		tt.Frame()
		if got := effortIndex(app.reasoningEffort.Peek()); got != wantLvl {
			t.Fatalf("expected reasoningEffort=%d after KeyLeft, got %d", wantLvl, got)
		}
		curRect, ok := tt.Find("Reasoning effort slider")
		if !ok {
			t.Fatalf("missing slider rect at level %d", wantLvl)
		}
		if curRect.X != sliderRect.X || curRect.Y != sliderRect.Y || curRect.W != sliderRect.W {
			t.Fatalf("model selector shifted at effort=%d: before=%+v after=%+v", wantLvl, sliderRect, curRect)
		}
	}
	// Pointer-drag smoothly from Low to Max and back to Low and verify release ease settles cleanly.
	midY := sliderRect.Y + sliderRect.H/2
	tt.Drag(
		myui.Point{X: sliderRect.X + 10, Y: midY},
		myui.Point{X: sliderRect.X + sliderRect.W - 10, Y: midY},
	)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	if got := effortIndex(app.reasoningEffort.Peek()); got != 3 {
		t.Fatalf("expected reasoningEffort=3 (Max) after pointer drag right, got %d", got)
	}
	tt.Drag(
		myui.Point{X: sliderRect.X + sliderRect.W - 10, Y: midY},
		myui.Point{X: sliderRect.X + 10, Y: midY},
	)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	if got := effortIndex(app.reasoningEffort.Peek()); got != 0 {
		t.Fatalf("expected reasoningEffort=0 (Low) after pointer drag left, got %d", got)
	}
	if err := tt.Click("claude-opus-4.6"); err != nil {
		t.Fatalf("pick model: %v", err)
	}
	tt.Frame()
	if got := app.model.Peek(); got != "claude-opus-4.6" {
		t.Fatalf("expected model switched to claude-opus-4.6, got %q", got)
	}

	// 2. Open Cmd+K global Search/Command Palette, jump directly to Settings: Providers and verify catalog + copy command.
	tt.Key(myui.Cmd, myui.KeyK)
	tt.Frame()
	if !app.paletteOpen.Peek() || app.paletteMode.Peek() != 0 {
		t.Fatalf("expected Cmd+K to open search palette")
	}
	if !tt.HasText("操作") {
		t.Fatalf("expected command palette groups; texts=%q", tt.Texts())
	}
	if err := tt.Click("设置 5"); err != nil {
		t.Fatalf("click Settings scope tab in palette: %v", err)
	}
	tt.Frame()
	if err := tt.Click("设置: Agent"); err != nil {
		t.Fatalf("click Settings: Agent in palette: %v", err)
	}
	tt.Frame()
	if !app.settingsOpen.Peek() || app.settingsSection.Peek() != settingsSecProviders {
		t.Fatalf("expected palette to open dedicated Agent settings page (open=%v sec=%d)", app.settingsOpen.Peek(), app.settingsSection.Peek())
	}
	if !tt.HasText("Codex") || !tt.HasText("Claude Code") {
		t.Fatalf("expected supported agents on Agent page; texts=%q", tt.Texts())
	}

	// Toggle Codex disable switch -> marks Disabled & hides Codex models from Composer Model Selector.
	if err := tt.Click("Codex"); err != nil {
		t.Fatalf("toggle Codex switch off: %v", err)
	}
	tt.Frame()
	if !tt.HasText("已停用") || app.agentPrefs.Peek().IsProviderEnabled(client.ProviderCodex) {
		t.Fatalf("expected Codex disabled after switch toggle; texts=%q", tt.Texts())
	}
	// Re-enable Codex and open its centered Agent Config modal via sliders button.
	if err := tt.Click("Codex"); err != nil {
		t.Fatalf("toggle Codex switch back on: %v", err)
	}
	tt.Frame()
	if err := tt.Click("配置 Codex"); err != nil {
		t.Fatalf("open Codex config modal: %v", err)
	}
	tt.Frame()
	if !tt.HasText("可执行文件路径") || !tt.HasText("gpt-5.4") || !tt.HasText("gpt-5.4-mini") {
		t.Fatalf("expected Agent config modal with path and model switches; texts=%q", tt.Texts())
	}
	// Toggle gpt-5.4-mini off and add a custom model ID.
	if err := tt.Click("gpt-5.4-mini"); err != nil {
		t.Fatalf("toggle gpt-5.4-mini switch off: %v", err)
	}
	tt.Frame()
	if app.agentPrefs.Peek().IsModelEnabled(client.ProviderCodex, "gpt-5.4-mini") {
		t.Fatalf("expected gpt-5.4-mini disabled in AgentPrefs")
	}
	app.configNewModel.Set("gpt-5.4-codex")
	tt.Frame()
	if err := tt.Click("+ 添加"); err != nil {
		t.Fatalf("click add custom model: %v", err)
	}
	tt.Frame()
	if !tt.HasText("gpt-5.4-codex") {
		t.Fatalf("expected custom model gpt-5.4-codex in modal; texts=%q", tt.Texts())
	}
	tt.Key(0, myui.KeyEscape)
	tt.Frame()
	if app.configProviderID.Peek() != "" {
		t.Fatalf("expected Escape to dismiss Agent config modal")
	}

	// Verify T3-style Settings-only host switcher pill updates settingsHost WITHOUT mutating activeHost/chat routing.
	chatHostBefore := app.activeHost.Peek()
	if err := tt.Click("macOS"); err != nil {
		t.Fatalf("open Settings host switcher pill: %v", err)
	}
	tt.Frame()
	if err := tt.Click("homelab-nas"); err != nil {
		t.Fatalf("switch Settings host to homelab-nas: %v", err)
	}
	tt.Frame()
	if got := app.settingsHost.Peek(); got != "nas-linux" {
		t.Fatalf("expected settingsHost switched to nas-linux via Settings switcher, got %q", got)
	}
	if got := app.activeHost.Peek(); got != chatHostBefore {
		t.Fatalf("expected Settings host switcher to leave chat activeHost=%q unchanged, got %q", chatHostBefore, got)
	}

	// Return to chat and verify Composer Model Selector reflects disabled + custom models.
	if err := tt.Click("返回对话"); err != nil {
		t.Fatalf("return to chat: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Model"); err != nil {
		t.Fatalf("open Model popover after Agent prefs update: %v", err)
	}
	tt.Frame()
	if !tt.HasText("gpt-5.4-codex") || tt.HasText("gpt-5.4-mini") {
		t.Fatalf("expected Model Selector to include custom model and hide disabled model; texts=%q", tt.Texts())
	}
	tt.Key(0, myui.KeyEscape)
	tt.Frame()
	if err := tt.Click("设置"); err != nil {
		t.Fatalf("re-open Settings: %v", err)
	}
	tt.Frame()
	// Switch back to macOS for the rename & project picker checks below.
	if err := tt.Click("homelab-nas"); err != nil {
		t.Fatalf("reopen Settings host switcher pill: %v", err)
	}
	tt.Frame()
	if err := tt.Click("macOS"); err != nil {
		t.Fatalf("switch Settings host back to macOS: %v", err)
	}
	tt.Frame()

	// Verify renaming a host inside Settings -> 主机 updates display name immediately.
	if err := tt.Click("主机"); err != nil {
		t.Fatalf("open Settings Hosts section: %v", err)
	}
	tt.Frame()
	if err := tt.Click("重命名 macOS"); err != nil {
		t.Fatalf("click rename macOS button: %v", err)
	}
	tt.Frame()
	app.renameHostDraft.Set("M4 Studio")
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatalf("save renamed host: %v", err)
	}
	tt.Frame()
	if !tt.HasText("M4 Studio") {
		t.Fatalf("expected renamed host 'M4 Studio' visible; texts=%q", tt.Texts())
	}
	// Verify Local Engine lifecycle switches in Settings -> 主机 update persisted prefs cleanly.
	if err := tt.Click("关闭客户端时退出"); err != nil {
		t.Fatalf("toggle StopOnExit switch: %v", err)
	}
	tt.Frame()
	if engPrefs.StopOnExit {
		t.Fatalf("expected StopOnExit toggled to false, got %+v", engPrefs)
	}
	if err := tt.Click("启动客户端时启动"); err != nil {
		t.Fatalf("toggle AutoStartOnLaunch switch: %v", err)
	}
	tt.Frame()
	if engPrefs.AutoStartOnLaunch {
		t.Fatalf("expected AutoStartOnLaunch toggled to false, got %+v", engPrefs)
	}

	// 3. Open in-app Project Picker via Cmd+Shift+N, select local host, verify directory browser renders.
	tt.Key(myui.Cmd|myui.Shift, myui.KeyN)
	tt.Frame()
	if !app.paletteOpen.Peek() || app.paletteMode.Peek() != 1 {
		t.Fatalf("expected Cmd+Shift+N to open project picker palette")
	}
	if app.pickerStep.Peek() == 0 {
		if err := tt.Click("M4 Studio"); err != nil {
			t.Fatalf("select local host in project picker: %v", err)
		}
		tt.Frame()
	}
	if !tt.HasText("添加此目录") {
		t.Fatalf("expected local directory browser with AddCurrentDir button; texts=%q", tt.Texts())
	}
	tt.Key(0, myui.KeyEscape)
	tt.Frame()

	// 4. Verify transient errors render via native bottom-right floating Toast (never a top alert banner).
	app.ctx.CloseToast("")
	tt.Frame()
	app.setClientErr(errors.New("demo transient toast"))
	tt.Frame()
	if !tt.HasText("demo transient toast") {
		t.Fatalf("expected floating toast text for transient error; texts=%q", tt.Texts())
	}
	if err := tt.Click("Dismiss notice"); err != nil {
		t.Fatalf("dismiss floating toast: %v", err)
	}
	tt.Frame()
	if tt.HasText("demo transient toast") {
		t.Fatalf("expected floating toast dismissed after close click")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", u)
	}
}
