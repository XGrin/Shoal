package ui

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
)

type authStubClient struct {
	*client.MockClient
	mu             sync.Mutex
	refreshHook    func(hostID string) ([]client.ProviderCapability, error)
	installHook    func(hostID string, p client.Provider) (client.ProviderCapability, error)
	sendCalls      atomic.Int32
	lastSentPrompt string
}

func (c *authStubClient) RefreshProviders(_ context.Context, hostID string) ([]client.ProviderCapability, error) {
	c.mu.Lock()
	hook := c.refreshHook
	c.mu.Unlock()
	if hook != nil {
		return hook(hostID)
	}
	for _, h := range c.Hosts() {
		if h.ID == hostID {
			return h.Providers, nil
		}
	}
	return nil, nil
}

func (c *authStubClient) ConfigureProvider(context.Context, string, client.Provider, string) (client.ProviderCapability, error) {
	return client.ProviderCapability{}, nil
}

func (c *authStubClient) InstallProvider(_ context.Context, hostID string, p client.Provider) (client.ProviderCapability, error) {
	c.mu.Lock()
	hook := c.installHook
	c.mu.Unlock()
	if hook != nil {
		return hook(hostID, p)
	}
	return client.ProviderCapability{Provider: p, Available: true, AuthState: protocol.AuthAuthenticated}, nil
}

func (c *authStubClient) SendMessage(ctx context.Context, key client.SessionKey, content string, opts client.SendOptions) error {
	c.sendCalls.Add(1)
	c.mu.Lock()
	c.lastSentPrompt = content
	c.mu.Unlock()
	return c.MockClient.SendMessage(ctx, key, content, opts)
}

func TestSidebarAuthNoticeVisibilityAndUnknownNonBlocking(t *testing.T) {
	t.Run("hidden when all agents ready or unknown and unknown allows send", func(t *testing.T) {
		mc := client.NewMockClient(client.MockOptions{})
		app := NewApp(mc, Options{Theme: ThemeLight, Lang: LangZH})
		// Mark Claude Code as AuthUnknown (must NOT trigger login notice or block sending).
		hosts := append([]client.Host(nil), app.hosts.Peek()...)
		for i := range hosts {
			provs := append([]client.ProviderCapability(nil), hosts[i].Providers...)
			for j := range provs {
				provs[j].AuthState = protocol.AuthUnknown
			}
			hosts[i].Providers = provs
		}
		app.hosts.Set(hosts)

		tt := newUITester(t, app.View, 1240, 800)
		defer tt.Close()
		settleFrames(tt)

		if tt.HasText("需要登录") {
			t.Fatalf("unexpected sidebar login reminder when all providers are unknown; texts=%q", tt.Texts())
		}
		if !app.chatTargetHostHasReadyAgentPeek() {
			t.Fatal("expected AuthUnknown providers to remain ready (non-blocking)")
		}
		assertNoReactiveViolations(t, tt)
	})

	t.Run("shown when enabled agents need login and navigates to Settings Agents", func(t *testing.T) {
		mc := client.NewMockClient(client.MockOptions{IncludeAuthFixtures: true})
		app := NewApp(mc, Options{Theme: ThemeLight, Lang: LangZH})
		tt := newUITester(t, app.View, 1240, 800)
		defer tt.Close()
		settleFrames(tt)

		wantReminder := "Claude Code、Pi 需要登录"
		if !tt.HasText(wantReminder) {
			t.Fatalf("expected sidebar login reminder %q; texts=%q", wantReminder, tt.Texts())
		}
		if err := tt.Click(wantReminder); err != nil {
			t.Fatalf("click sidebar reminder: %v", err)
		}
		settleFrames(tt)

		if !app.settingsOpen.Peek() || app.settingsSection.Peek() != settingsSecProviders {
			t.Fatalf("expected Settings -> Agents open, got open=%v sec=%v", app.settingsOpen.Peek(), app.settingsSection.Peek())
		}
		// Settings -> Agents shows Kettu-style statuses for all three providers.
		if !tt.HasText("ChatGPT · 可更新至 v0.177.0") {
			t.Fatalf("expected Codex update status; texts=%q", tt.Texts())
		}
		if !tt.HasText("需登录 · 尚未登录账号") {
			t.Fatalf("expected Claude Code login-required status; texts=%q", tt.Texts())
		}
		if !tt.HasText("未配置厂商 · 未检测到可用模型") {
			t.Fatalf("expected Pi unconfigured status; texts=%q", tt.Texts())
		}
		assertNoReactiveViolations(t, tt)
	})
}

func TestAgentPickerLeftRailAndAuthGuide(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{IncludeAuthFixtures: true})
	app := NewApp(mc, Options{Theme: ThemeLight, Lang: LangZH})
	tt := newUITester(t, app.View, 1240, 800)
	defer tt.Close()
	settleFrames(tt)

	// Open model/agent picker popover.
	if err := tt.Click("Model"); err != nil {
		t.Fatalf("click Model trigger: %v", err)
	}
	settleFrames(tt)

	// Switch to Claude Code in the left icon rail -> renders inline login guide.
	if err := tt.Click("Claude Code"); err != nil {
		t.Fatalf("click Claude Code rail tab: %v; texts=%q", err, tt.Texts())
	}
	settleFrames(tt)

	for _, want := range []string{
		"Claude Code · 需登录",
		"登录 Claude Code 以开始使用",
		"Shoal 不会获取你的凭据",
		"claude auth login",
		"重新检测",
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q in Claude Code picker guide; texts=%q", want, tt.Texts())
		}
	}

	// Switch to Pi in the left icon rail -> renders unconfigured provider guide.
	if err := tt.Click("Pi"); err != nil {
		t.Fatalf("click Pi rail tab: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText("Pi · 未配置厂商") || !tt.HasText("pi /login") {
		t.Fatalf("expected Pi unconfigured guide in picker; texts=%q", tt.Texts())
	}

	// Switch to Codex -> shows model list and effort slider.
	if err := tt.Click("Codex"); err != nil {
		t.Fatalf("click Codex rail tab: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText("gpt-5.4") {
		t.Fatalf("expected Codex models after switching rail tab; texts=%q", tt.Texts())
	}
	assertNoReactiveViolations(t, tt)
}

func TestDesktopLoginGuideDialogAndRecheckFlow(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{IncludeAuthFixtures: true})
	stub := &authStubClient{MockClient: mc}
	app := NewApp(stub, Options{Theme: ThemeDark, Lang: LangZH})
	app.visitSettings(settingsSecProviders)

	tt := newUITester(t, app.View, 1240, 800)
	defer tt.Close()
	settleFrames(tt)

	// Click "登录" on Claude Code row to open Desktop Login Guide Dialog.
	if err := tt.Click("登录"); err != nil {
		t.Fatalf("click 登录 button: %v; texts=%q", err, tt.Texts())
	}
	settleFrames(tt)

	for _, want := range []string{
		"登录 Claude Code",
		"Shoal 不会获取或存储你的凭据",
		"claude auth login",
		"claude auth logout",
		"我已登录，重新检测",
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q in desktop login dialog; texts=%q", want, tt.Texts())
		}
	}

	// First re-check still reports unauthenticated -> stays open with inline hint.
	var recheckCalls atomic.Int32
	stub.refreshHook = func(hostID string) ([]client.ProviderCapability, error) {
		n := recheckCalls.Add(1)
		hosts := append([]client.Host(nil), app.hosts.Peek()...)
		for i := range hosts {
			if hosts[i].ID != hostID {
				continue
			}
			provs := append([]client.ProviderCapability(nil), hosts[i].Providers...)
			if n >= 2 {
				for j := range provs {
					if provs[j].Provider == client.ProviderClaude {
						provs[j].AuthState = protocol.AuthAuthenticated
						provs[j].AuthLabel = "Claude"
					}
				}
				hosts[i].Providers = provs
				app.postUI(func() { app.hosts.Set(hosts) })
			}
			return provs, nil
		}
		return nil, nil
	}

	if err := tt.Click("我已登录，重新检测"); err != nil {
		t.Fatalf("click first re-check: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "still unauthenticated hint", func() bool {
		return !app.refreshingProviders.Peek() && tt.HasText("仍未检测到登录")
	})
	if !app.loginGuideOpen.Peek() {
		t.Fatal("expected login guide dialog to stay open when still unauthenticated")
	}

	// Second re-check returns authenticated -> auto-closes dialog and shows success toast.
	if err := tt.Click("我已登录，重新检测"); err != nil {
		t.Fatalf("click second re-check: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "dialog closes on auth success", func() bool {
		return !app.refreshingProviders.Peek() && !app.loginGuideOpen.Peek()
	})
	if !tt.HasText("Claude Code 已就绪") {
		t.Fatalf("expected ready toast after successful auth recheck; texts=%q", tt.Texts())
	}
	assertNoReactiveViolations(t, tt)
}

func TestMobileRemoteLoginSheetHasNoLocalTerminalButton(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{IncludeAuthFixtures: true})
	app := NewApp(mc, Options{Theme: ThemeLight, Lang: LangZH})

	tt := newUITester(t, app.View, 390, 844)
	defer tt.Close()
	tt.SetInsets(59, 0, 34, 0)
	settleFrames(tt)

	app.openLoginGuide("nas-linux", client.ProviderCodex, false)
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)

	for _, want := range []string{
		"登录 Codex",
		"homelab-nas · 远程主机",
		"移动端不包含本地 Agent CLI",
		"codex login",
		"codex login --device-auth",
		"复制登录命令",
		"我已登录，重新检测",
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q in mobile remote login sheet; texts=%q", want, tt.Texts())
		}
	}
	if tt.HasText("在终端中打开") {
		t.Fatalf("mobile login sheet must not show local terminal button; texts=%q", tt.Texts())
	}
	assertNoReactiveViolations(t, tt)
}

func TestAuthFailure401NoticeCardAndRetry(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{IncludeAuthFixtures: true, InstantStreaming: true})
	stub := &authStubClient{MockClient: mc}
	app := NewApp(stub, Options{Theme: ThemeLight, Lang: LangZH})
	tt := newUITester(t, app.View, 1240, 800)
	defer tt.Close()
	settleFrames(tt)

	selectSessionAndWait(t, tt, app, client.SessionKey{HostID: "local-mac", SessionID: "sess-auth-expired"}, false)
	settleFrames(tt)

	for _, want := range []string{
		"Codex 认证已失效",
		"codex logout",
		"登录引导",
		"重新检测",
		"重试本回合",
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q in 401 notice card; texts=%q", want, tt.Texts())
		}
	}

	// Clicking 登录引导 opens the Login Guide dialog for Codex.
	if err := tt.Click("登录引导"); err != nil {
		t.Fatalf("click 登录引导: %v", err)
	}
	settleFrames(tt)
	if !app.loginGuideOpen.Peek() || app.loginGuideTarget.Peek().provider != client.ProviderCodex {
		t.Fatalf("expected Codex login guide open, got open=%v target=%+v", app.loginGuideOpen.Peek(), app.loginGuideTarget.Peek())
	}
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)

	// Clicking 重试本回合 re-dispatches the failed turn's user prompt.
	if err := tt.Click("重试本回合"); err != nil {
		t.Fatalf("click 重试本回合: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "retry turn send", func() bool {
		return stub.sendCalls.Load() == 1
	})
	stub.mu.Lock()
	gotPrompt := stub.lastSentPrompt
	stub.mu.Unlock()
	if gotPrompt == "" {
		t.Fatal("expected non-empty prompt resent on retry")
	}
	assertNoReactiveViolations(t, tt)
}

func TestSettingsNoAgentsEmptyGuideAndInstallRetry(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	stub := &authStubClient{
		MockClient: mc,
		installHook: func(_ string, _ client.Provider) (client.ProviderCapability, error) {
			return client.ProviderCapability{}, errors.New("network unreachable")
		},
	}
	app := NewApp(stub, Options{Theme: ThemeLight, Lang: LangZH})
	// Mark all providers uninstalled on local-mac.
	hosts := append([]client.Host(nil), app.hosts.Peek()...)
	for i := range hosts {
		provs := append([]client.ProviderCapability(nil), hosts[i].Providers...)
		for j := range provs {
			provs[j].Available = false
		}
		hosts[i].Providers = provs
	}
	app.hosts.Set(hosts)
	app.visitSettings(settingsSecProviders)

	tt := newUITester(t, app.View, 1240, 800)
	defer tt.Close()
	settleFrames(tt)

	for _, want := range []string{
		"还没有智能体",
		"装一个就能开始",
		"OpenAI 终端编程智能体",
		"Anthropic 代码协作智能体",
		"轻量多厂商编程智能体",
		"已在终端自行安装或登录？",
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q on empty Agents settings page; texts=%q", want, tt.Texts())
		}
	}

	// Trigger failed install -> row shows 安装失败 and 重试安装.
	app.installProviderNow(client.ProviderCodex)
	waitForUI(t, tt, 2*time.Second, "install failed state", func() bool {
		return app.installingProvider.Peek() == "" && tt.HasText("重试安装")
	})
	if !tt.HasText("安装失败") {
		t.Fatalf("expected 安装失败 status after failed install; texts=%q", tt.Texts())
	}
	assertNoReactiveViolations(t, tt)
}
