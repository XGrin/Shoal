package ui

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	myui "github.com/egoist/mygo/ui"
)

func TestSettingsAllNewSectionsNavigateSearchAndMobile(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	var revealed string
	app := NewApp(mc, Options{
		Lang:           LangZH,
		Theme:          ThemeLight,
		DataDir:        "/tmp/shoal-data",
		AppVersion:     "0.1.0",
		RevealPath:     func(p string) { revealed = p },
		SetAlwaysOnTop: func(bool) {},
		GetOpenAtLogin: func() bool { return false },
		SetOpenAtLogin: func(bool) error { return nil },
		SetKeepAwake:   func(bool) {},
	})
	app.visitSettings(settingsSecAppearance)

	tt := newUITester(t, app.View, 1240, 800)
	defer tt.Close()
	settleFrames(tt)

	// Visit every new and existing section in ZH
	for _, sec := range []struct {
		nav  string
		want string
	}{
		{"外观", "缩放与文字"},
		{"通用", "启动时恢复上次的会话"},
		{"对话", "运行中发送消息"},
		{"通知", "通知触发时机"},
		{"动态", "动态侧边栏"},
		{"快捷键", "回车发送"},
		{"主机", "homelab-nas"},
		{"Agent", "Codex"},
		{"项目", "添加项目"},
		{"工作树", "删除会话时删除工作树"},
		{"终端与差异", "默认 Diff 视图"},
	} {
		if err := tt.Click(sec.nav); err != nil {
			t.Fatalf("click settings nav %q: %v", sec.nav, err)
		}
		settleFrames(tt)
		if !tt.HasText(sec.want) {
			t.Fatalf("section %q missing %q; texts=%q", sec.nav, sec.want, tt.Texts())
		}
	}

	// Open data folder action in General
	if err := tt.Click("通用"); err != nil {
		t.Fatalf("open general: %v", err)
	}
	settleFrames(tt)
	if err := tt.Click("打开文件夹"); err != nil {
		t.Fatalf("click open data folder: %v", err)
	}
	settleFrames(tt)
	if revealed != "/tmp/shoal-data" {
		t.Fatalf("RevealPath got %q, want /tmp/shoal-data", revealed)
	}

	// Search filters left rail accurately to new sections
	app.settingsSearch.Set("通知")
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if !tt.HasText("通知") {
		t.Fatalf("settings search did not keep Notifications section")
	}
	app.settingsSearch.Set("")
	settleFrames(tt)

	// Switch to English and verify new section labels render
	app.setLang(LangEN)
	settleFrames(tt)
	for _, want := range []string{"General", "Conversation", "Notifications", "Terminal & Diff"} {
		if !tt.HasText(want) {
			t.Fatalf("English nav missing %q; texts=%q", want, tt.Texts())
		}
	}
	assertNoReactiveViolations(t, tt)

	// Mobile sheet renders new settings cleanly without reactive violations
	mApp := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH, Theme: ThemeDark})
	mtt := newUITester(t, mApp.View, 390, 844)
	defer mtt.Close()
	mApp.mobileSettings.Set(true)
	mtt.Advance(400 * time.Millisecond)
	settleFrames(mtt)
	if !mtt.HasText("对话") || !mtt.HasText("通知") || !mtt.HasText("通用") {
		t.Fatalf("mobile settings missing new sections; texts=%q", mtt.Texts())
	}
	assertNoReactiveViolations(t, mtt)
}

func TestSettingsAppearancePersistenceZoomTextMotionAndAlwaysOnTop(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	saved := client.DefaultAppPrefs()
	var onTopState bool
	app := NewApp(mc, Options{
		Lang:           LangZH,
		Theme:          ThemeLight,
		GetAppPrefs:    func() client.AppPrefs { return saved },
		SetAppPrefs:    func(p client.AppPrefs) error { saved = p; return nil },
		SetAlwaysOnTop: func(on bool) { onTopState = on },
	})
	app.visitSettings(settingsSecAppearance)

	tt := newUITester(t, app.View, 1240, 900)
	defer tt.Close()
	settleFrames(tt)

	// Theme & Language persist via AppPrefs
	if err := tt.Click("深色"); err != nil {
		t.Fatalf("click dark theme: %v", err)
	}
	settleFrames(tt)
	if saved.Theme != "dark" {
		t.Fatalf("expected persisted theme=dark, got %q", saved.Theme)
	}

	// Always-on-top switch animates cleanly and invokes platform hook
	assertSwitchAnimates(t, tt, "窗口置顶")
	if !saved.AlwaysOnTop || !onTopState {
		t.Fatalf("expected AlwaysOnTop=true (saved=%v hook=%v)", saved.AlwaysOnTop, onTopState)
	}

	// Text size, Code size, Reduce motion, and Zoom update runtime state
	beforeRev := app.mdRevision.Peek()
	app.updateAppPrefs(func(p *client.AppPrefs) {
		p.Zoom = 1.25
		p.TextSize = "large"
		p.CodeSize = "small"
		p.ReduceMotion = "always"
	})
	settleFrames(tt)
	if app.ctx.Zoom() != 1.25 {
		t.Fatalf("expected zoom=1.25, got %v", app.ctx.Zoom())
	}
	if app.mdOpts.Theme.FontSize != 15.5 || app.mdOpts.Theme.CodeSize != 0.80 {
		t.Fatalf("unexpected markdown theme sizes: font=%v code=%v", app.mdOpts.Theme.FontSize, app.mdOpts.Theme.CodeSize)
	}
	if app.mdRevision.Peek() <= beforeRev {
		t.Fatalf("expected mdRevision to increment on text/code size change")
	}
	assertNoReactiveViolations(t, tt)
}

func TestSettingsGeneralStartupSleepConfirmQuitAndLoginRollback(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	saved := client.DefaultAppPrefs()
	var awakeCalls []bool
	failLogin := false
	loginVal := false

	app := NewApp(mc, Options{
		Lang:           LangZH,
		GetAppPrefs:    func() client.AppPrefs { return saved },
		SetAppPrefs:    func(p client.AppPrefs) error { saved = p; return nil },
		GetOpenAtLogin: func() bool { return loginVal },
		SetOpenAtLogin: func(on bool) error {
			if failLogin {
				return errors.New("login denied")
			}
			loginVal = on
			return nil
		},
		SetKeepAwake: func(on bool) { awakeCalls = append(awakeCalls, on) },
	})
	app.visitSettings(settingsSecGeneral)

	tt := newUITester(t, app.View, 1240, 800)
	defer tt.Close()
	settleFrames(tt)

	// Toggle Restore last session off (with smooth animation)
	assertSwitchAnimates(t, tt, "启动时恢复上次的会话")
	if saved.RestoreLastSession {
		t.Fatalf("expected RestoreLastSession=false")
	}

	// Toggle Open at login on, then verify error rollback
	assertSwitchAnimates(t, tt, "开机自启动")
	if !loginVal {
		t.Fatalf("expected openAtLogin=true")
	}
	failLogin = true
	if err := tt.Click("开机自启动"); err != nil {
		t.Fatalf("click open at login for rollback: %v", err)
	}
	settleFrames(tt)
	if !app.openAtLoginSig.Peek() {
		t.Fatalf("expected openAtLoginSig to roll back to true on error")
	}

	// Toggle Ask before quitting
	assertSwitchAnimates(t, tt, "退出前先询问")
	if !app.ShouldConfirmQuit() {
		t.Fatalf("expected ShouldConfirmQuit=true")
	}

	// Prevent sleep -> Always invokes keep-awake hook
	if err := tt.Click("始终"); err != nil {
		t.Fatalf("click prevent sleep always: %v", err)
	}
	settleFrames(tt)
	if len(awakeCalls) == 0 || !awakeCalls[len(awakeCalls)-1] {
		t.Fatalf("expected SetKeepAwake(true), calls=%v", awakeCalls)
	}
	if err := tt.Click("关闭"); err != nil {
		t.Fatalf("click prevent sleep off: %v", err)
	}
	settleFrames(tt)
	if awakeCalls[len(awakeCalls)-1] {
		t.Fatalf("expected SetKeepAwake(false), calls=%v", awakeCalls)
	}
	assertNoReactiveViolations(t, tt)

	// Verify RestoreLastSession=false prevents restoring GetLastSession on cold start
	hosts := mc.Hosts()
	sessions := mc.Sessions(hosts[0].ID, "")
	if len(sessions) < 2 {
		t.Fatalf("expected at least 2 mock sessions")
	}
	older := sessions[len(sessions)-1].Key()
	noRestorePrefs := client.DefaultAppPrefs()
	noRestorePrefs.RestoreLastSession = false
	app2 := NewApp(mc, Options{
		Lang:           LangZH,
		GetAppPrefs:    func() client.AppPrefs { return noRestorePrefs },
		GetLastSession: func() client.SessionKey { return older },
	})
	if app2.activeKey.Peek() == older {
		t.Fatalf("expected RestoreLastSession=false to skip restoring saved older session %+v", older)
	}
}

type cancelSpyClient struct {
	*client.MockClient
	cancels atomic.Int32
}

func (c *cancelSpyClient) CancelTurn(ctx context.Context, key client.SessionKey) error {
	c.cancels.Add(1)
	return c.MockClient.CancelTurn(ctx, key)
}

func TestSettingsConversationBehaviors(t *testing.T) {
	spy := &cancelSpyClient{MockClient: client.NewMockClient(client.MockOptions{})}
	saved := client.DefaultAppPrefs()
	app := NewApp(spy, Options{
		Lang:        LangZH,
		GetAppPrefs: func() client.AppPrefs { return saved },
		SetAppPrefs: func(p client.AppPrefs) error { saved = p; return nil },
	})
	app.visitSettings(settingsSecConversation)

	tt := newUITester(t, app.View, 1240, 960)
	defer tt.Close()
	settleFrames(tt)

	// 1. Conversation width wide -> 860 DIP
	if err := tt.Click("宽版"); err != nil {
		t.Fatalf("click wide conversation width: %v", err)
	}
	settleFrames(tt)
	if got := app.conversationMaxWidth(); got != 860 {
		t.Fatalf("expected conversationMaxWidth=860, got %v", got)
	}

	// 2. Switches animate smoothly without remounting
	assertSwitchAnimates(t, tt, "打断输出后回填上一条提示词")
	assertSwitchAnimates(t, tt, "代码块默认自动换行")
	assertSwitchAnimates(t, tt, "回合完成后自动折叠中间步骤")
	if !saved.RestoreOnCancel || saved.WrapCodeBlocks || saved.AutoCollapseSteps {
		t.Fatalf("unexpected conversation switch prefs: %+v", saved)
	}

	// 3. RunningSend=steer interrupts running turn via CancelTurn on non-steerable client
	if err := tt.Click(convRunningSteer[LangZH]); err != nil {
		t.Fatalf("click steer mode: %v", err)
	}
	settleFrames(tt)
	if saved.RunningSend != "steer" {
		t.Fatalf("expected RunningSend=steer, got %q", saved.RunningSend)
	}

	// Leave settings and test steer + restore-on-cancel on a running session
	app.leaveSettings()
	settleFrames(tt)
	sess := app.activeSess.Peek()
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "turn-live"
	app.setActiveSession(sess)
	promptRow := newTranscriptRow(client.Item{ID: "u-live", TurnID: "turn-live", Kind: client.ItemUserMessage, Markdown: "original prompt"})
	thinkRow := newTranscriptRow(client.Item{ID: "th-1", TurnID: "turn-old", Kind: client.ItemThinking, Markdown: "thinking..."})
	failTool := newTranscriptRow(client.Item{ID: "tl-1", TurnID: "turn-old", Kind: client.ItemToolCall, Tool: &client.ToolCall{Name: "Bash", Status: client.ToolFailed, Output: "boom"}})
	app.setTranscriptRows([]*transcriptRow{thinkRow, failTool, promptRow})
	settleFrames(tt)

	// Steer sends while running -> triggers CancelTurn without restoring old prompt into draft
	app.draft.Set("urgent follow-up")
	app.sendMessage()
	waitForUI(t, tt, 2*time.Second, "steer cancels running turn", func() bool {
		return spy.cancels.Load() > 0
	})
	if got := app.draft.Peek(); got != "" {
		t.Fatalf("steer interrupt should keep draft empty, got %q", got)
	}

	// User-initiated Stop restores last user prompt into empty draft when RestoreOnCancel=true
	app.compose.setWaiting(sess.Key(), queueAfterTurn)
	app.draft.Set("")
	app.cancelTurn()
	if got := app.draft.Peek(); got != "original prompt" {
		t.Fatalf("expected RestoreOnCancel to restore last prompt, got %q", got)
	}

	// 4. ThinkingDefault=expanded and AutoExpandTools=failed apply immediately
	app.updateAppPrefs(func(p *client.AppPrefs) {
		p.ThinkingDefault = "expanded"
		p.AutoExpandTools = "failed"
	})
	if !thinkRow.expanded.Peek() {
		t.Fatalf("expected ThinkingDefault=expanded to expand thinking row")
	}
	if !failTool.expanded.Peek() {
		t.Fatalf("expected AutoExpandTools=failed to expand failed tool row")
	}

	// 5. AutoCollapseSteps=false keeps completed turn activity group open
	for _, g := range app.activityGroups {
		if !g.open(client.Session{ID: sess.ID, State: client.SessionIdle}, false) {
			t.Fatalf("expected AutoCollapseSteps=false to keep completed activity group open")
		}
	}

	// 6. DefaultAgent, DefaultPermission, and DefaultWorkspace=worktree apply to new draft
	app.updateAppPrefs(func(p *client.AppPrefs) {
		p.DefaultAgent = string(client.ProviderCodex)
		p.DefaultPermission = string(client.PermWorkspaceWrite)
		p.DefaultWorkspace = "worktree"
	})
	hosts := spy.Hosts()
	wss := spy.Workspaces(hosts[0].ID)
	app.createSession(hosts[0].ID, wss[0].ID, false)
	if app.provider.Peek() != string(client.ProviderCodex) {
		t.Fatalf("expected DefaultAgent=codex on new draft, got %q", app.provider.Peek())
	}
	if app.permission.Peek() != string(client.PermWorkspaceWrite) {
		t.Fatalf("expected DefaultPermission=workspace-write on new draft, got %q", app.permission.Peek())
	}
	if !app.draftLocation.Peek().NewWorktree {
		t.Fatalf("expected DefaultWorkspace=worktree to set NewWorktree=true")
	}
	assertNoReactiveViolations(t, tt)
}

func TestSettingsNotificationsEventsAndBadge(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	saved := client.DefaultAppPrefs()
	type sentNotif struct {
		title, body string
		silent      bool
	}
	var sent []sentNotif
	active := false
	badge := -1

	app := NewApp(mc, Options{
		Lang:             LangZH,
		GetAppPrefs:      func() client.AppPrefs { return saved },
		SetAppPrefs:      func(p client.AppPrefs) error { saved = p; return nil },
		IsAppActive:      func() bool { return active },
		SetBadgeCount:    func(n int) { badge = n },
		SendNotification: func(title, _, body string, silent bool) { sent = append(sent, sentNotif{title, body, silent}) },
	})
	app.visitSettings(settingsSecNotifications)

	tt := newUITester(t, app.View, 1240, 860)
	defer tt.Close()
	settleFrames(tt)

	// Test notification button fires SendNotification
	if err := tt.Click("发送测试"); err != nil {
		t.Fatalf("click test notification: %v", err)
	}
	settleFrames(tt)
	if len(sent) != 1 || sent[0].silent {
		t.Fatalf("unexpected test notification: %+v", sent)
	}

	// Switches animate cleanly
	assertSwitchAnimates(t, tt, "播放提示音")
	if saved.NotifySound {
		t.Fatalf("expected NotifySound=false")
	}
	assertSwitchAnimates(t, tt, "本轮对话已完成")
	if saved.NotifyTurnFinished {
		t.Fatalf("expected NotifyTurnFinished=false")
	}

	// Session state transitions respect NotifyTiming & event toggles & silent flag
	sent = nil
	prev := client.Session{ID: "s1", HostID: "mac", Title: "Demo", State: client.SessionRunning}
	app.maybeNotifySessionTransition(prev, client.Session{ID: "s1", HostID: "mac", Title: "Demo", State: client.SessionIdle})
	if len(sent) != 0 {
		t.Fatalf("NotifyTurnFinished=false should suppress finished notification, got %+v", sent)
	}
	app.maybeNotifySessionTransition(prev, client.Session{ID: "s1", HostID: "mac", Title: "Demo", State: client.SessionWaitingApproval})
	if len(sent) != 1 || !sent[0].silent || sent[0].title != "需要审批" {
		t.Fatalf("expected silent approval notification, got %+v", sent)
	}

	// When NotifyTiming=background and app is active, notifications are suppressed
	sent = nil
	active = true
	app.maybeNotifySessionTransition(prev, client.Session{ID: "s1", HostID: "mac", Title: "Demo", State: client.SessionError})
	if len(sent) != 0 {
		t.Fatalf("expected background timing to suppress notification while active, got %+v", sent)
	}

	// When NotifyTiming=always, notifications fire even while active
	if err := tt.Click("始终"); err != nil {
		t.Fatalf("click notify always: %v", err)
	}
	settleFrames(tt)
	app.maybeNotifySessionTransition(prev, client.Session{ID: "s1", HostID: "mac", Title: "Demo", State: client.SessionError})
	if len(sent) != 1 || sent[0].title != "会话出现错误" {
		t.Fatalf("expected always timing to send error notification, got %+v", sent)
	}

	// Dock badge toggles off -> sets badge count 0
	if badge < 0 {
		t.Fatalf("expected initial SetBadgeCount call")
	}
	assertSwitchAnimates(t, tt, "在应用图标上显示角标")
	if badge != 0 {
		t.Fatalf("expected badge=0 when NotifyDockBadge disabled, got %d", badge)
	}
	assertNoReactiveViolations(t, tt)
}

func TestSettingsDevToolsTerminalAndDiff(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	saved := client.DefaultAppPrefs()
	app := NewApp(mc, Options{
		Lang:        LangZH,
		GetAppPrefs: func() client.AppPrefs { return saved },
		SetAppPrefs: func(p client.AppPrefs) error { saved = p; return nil },
	})
	app.visitSettings(settingsSecDevTools)

	tt := newUITester(t, app.View, 1240, 860)
	defer tt.Close()
	settleFrames(tt)

	// Terminal size stepper + copy-on-select + option-as-alt (desktop)
	if err := tt.Click("增大终端字号"); err != nil {
		t.Fatalf("click increase terminal font size: %v", err)
	}
	settleFrames(tt)
	if saved.TerminalFontSize != 14 {
		t.Fatalf("expected TerminalFontSize=14, got %v", saved.TerminalFontSize)
	}
	assertSwitchAnimates(t, tt, "选中即复制")
	if saved.TerminalCopySelect {
		t.Fatalf("expected TerminalCopySelect=false")
	}
	if runtime.GOOS == "darwin" {
		assertSwitchAnimates(t, tt, "将 Option 键作为 Alt")
		if saved.TerminalOptionAlt {
			t.Fatalf("expected TerminalOptionAlt=false")
		}
	}

	// Terminal font family save
	app.termFontDraft.Set("JetBrains Mono")
	if err := tt.Click("保存"); err != nil {
		t.Fatalf("click save terminal font: %v", err)
	}
	settleFrames(tt)
	if saved.TerminalFontFamily != "JetBrains Mono" {
		t.Fatalf("expected TerminalFontFamily='JetBrains Mono', got %q", saved.TerminalFontFamily)
	}

	// Default diff layout -> split updates a.diffLayout immediately
	if err := tt.Click("双栏"); err != nil {
		t.Fatalf("click split diff layout: %v", err)
	}
	settleFrames(tt)
	if saved.DefaultDiffLayout != "split" || app.diffLayout.Peek() != 1 {
		t.Fatalf("expected split diff layout (saved=%q layout=%d)", saved.DefaultDiffLayout, app.diffLayout.Peek())
	}

	// Diff wrap lines switch animates and persists
	assertSwitchAnimates(t, tt, "Diff 自动换行")
	if !saved.DiffWrapLines {
		t.Fatalf("expected DiffWrapLines=true")
	}
	assertNoReactiveViolations(t, tt)
}

func TestSettingsGeneralAboutLinksAndDevBuild(t *testing.T) {
	saved := client.DefaultAppPrefs()
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{
		Lang:        LangZH,
		Theme:       ThemeLight,
		GetAppPrefs: func() client.AppPrefs { return saved },
		SetAppPrefs: func(p client.AppPrefs) error { saved = p; return nil },
	})
	app.visitSettings(settingsSecGeneral)

	tt := newUITester(t, app.View, 1240, 840)
	defer tt.Close()
	settleFrames(tt)

	// Missing AppVersion (and Go "(devel)" build info) renders "开发构建" (ZH) and "Dev build" (EN).
	if got := formatAppVersionBadge("(devel)", LangZH); got != "开发构建" {
		t.Fatalf("formatAppVersionBadge((devel), ZH) = %q, want 开发构建", got)
	}
	if got := formatAppVersionBadge("(devel)", LangEN); got != "Dev build" {
		t.Fatalf("formatAppVersionBadge((devel), EN) = %q, want Dev build", got)
	}
	if !tt.HasText("开发构建") {
		t.Fatalf("expected dev build badge when AppVersion is empty; texts=%q", tt.Texts())
	}
	for _, want := range []string{"快捷键一览", "更新内容", "文档", "报告问题"} {
		if !tt.HasText(want) {
			t.Fatalf("General section missing %q; texts=%q", want, tt.Texts())
		}
	}

	// Clicking "快捷键一览" navigates to the Shortcuts section.
	if err := tt.Click("快捷键一览"); err != nil {
		t.Fatalf("click shortcuts link: %v", err)
	}
	settleFrames(tt)
	if app.settingsSection.Peek() != settingsSecShortcuts || !tt.HasText("回车发送") {
		t.Fatalf("expected shortcuts section active (sec=%d); texts=%q", app.settingsSection.Peek(), tt.Texts())
	}

	// Return to General and verify all three external links go through web-link confirmation -> openExternalURL.
	app.visitSettings(settingsSecGeneral)
	settleFrames(tt)
	linkCases := []struct {
		label string
		url   string
	}{
		{"更新内容", shoalReleasesURL},
		{"文档", shoalDocsURL},
		{"报告问题", shoalIssuesURL},
	}
	var wantOpened []string
	for _, tc := range linkCases {
		if err := tt.Click(tc.label); err != nil {
			t.Fatalf("click %q: %v", tc.label, err)
		}
		settleFrames(tt)
		if !tt.HasText("打开链接？") || !tt.HasText(tc.url) {
			t.Fatalf("expected link confirmation for %q (%s); texts=%q", tc.label, tc.url, tt.Texts())
		}
		if err := tt.Click("打开"); err != nil {
			t.Fatalf("confirm open for %q: %v", tc.label, err)
		}
		settleFrames(tt)
		wantOpened = append(wantOpened, tc.url)
		if !slices.Equal(tt.OpenedURLs(), wantOpened) {
			t.Fatalf("OpenedURLs after %q = %v, want %v", tc.label, tt.OpenedURLs(), wantOpened)
		}
	}

	// English labels and explicit AppVersion badge.
	app.setLang(LangEN)
	settleFrames(tt)
	for _, want := range []string{"Dev build", "Keyboard shortcuts", "Release notes", "Documentation", "Report an issue"} {
		if !tt.HasText(want) {
			t.Fatalf("English General section missing %q; texts=%q", want, tt.Texts())
		}
	}
	assertNoReactiveViolations(t, tt)

	verApp := NewApp(client.NewMockClient(client.MockOptions{}), Options{
		Lang:       LangZH,
		Theme:      ThemeDark,
		AppVersion: "0.2.3",
	})
	verApp.visitSettings(settingsSecGeneral)
	vtt := newUITester(t, verApp.View, 1240, 840)
	defer vtt.Close()
	settleFrames(vtt)
	if !vtt.HasText("v0.2.3") {
		t.Fatalf("expected version badge v0.2.3; texts=%q", vtt.Texts())
	}
	assertNoReactiveViolations(t, vtt)

	// Mobile settings sheet navigates from index -> General -> Keyboard shortcuts and back to index.
	mApp := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH, Theme: ThemeDark})
	mtt := newUITester(t, mApp.View, 390, 844)
	defer mtt.Close()
	mApp.mobileSettings.Set(true)
	mtt.Advance(400 * time.Millisecond)
	settleFrames(mtt)

	scrollPt := myui.Point{X: 195, Y: 520}
	clickedGeneral := false
	for range 12 {
		if err := mtt.Click("通用"); err == nil {
			clickedGeneral = true
			break
		}
		mtt.Scroll(scrollPt, 0, 240)
		settleFrames(mtt)
	}
	if !clickedGeneral {
		t.Fatalf("could not reach 通用 in mobile settings index; texts=%q", mtt.Texts())
	}
	mtt.Advance(400 * time.Millisecond)
	settleFrames(mtt)

	clickedShortcuts := false
	for range 20 {
		if err := mtt.Click("快捷键一览"); err == nil {
			clickedShortcuts = true
			break
		}
		mtt.Scroll(scrollPt, 0, 240)
		settleFrames(mtt)
	}
	if !clickedShortcuts {
		t.Fatalf("could not reach 快捷键一览 in mobile General section; texts=%q", mtt.Texts())
	}
	mtt.Advance(400 * time.Millisecond)
	settleFrames(mtt)
	if mApp.settingsSection.Peek() != settingsSecShortcuts || mApp.mobileSettingsSection.Peek() != settingsSecShortcuts || !mtt.HasText("回车发送") {
		t.Fatalf("mobile shortcuts detail view missing shortcuts content (sec=%d mobileSec=%d); texts=%q",
			mApp.settingsSection.Peek(), mApp.mobileSettingsSection.Peek(), mtt.Texts())
	}
	if mApp.settingsOpen.Peek() {
		t.Fatalf("expected desktop settingsOpen=false on mobile")
	}
	if err := mtt.Click("返回"); err != nil {
		t.Fatalf("return from mobile shortcuts detail view: %v", err)
	}
	mtt.Advance(400 * time.Millisecond)
	settleFrames(mtt)
	if mApp.mobileSettingsSection.Peek() != mobileSettingsIndex {
		t.Fatalf("expected mobileSettingsSection=index (%d) after tapping back, got %d", mobileSettingsIndex, mApp.mobileSettingsSection.Peek())
	}
	assertNoReactiveViolations(t, mtt)
}
