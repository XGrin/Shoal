package ui

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
)

func TestWorktreeSetupDockRunningAndSkip(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{IncludeWorktreeSetupFixtures: true})
	app := NewApp(mc, Options{Lang: LangZH})
	tt := newUITester(t, app.View, 1200, 820)
	defer tt.Close()

	key := client.SessionKey{HostID: "local-mac", SessionID: "sess-wt-setup-running"}
	selectSessionAndWait(t, tt, app, key, false)

	for _, want := range []string{
		"正在准备新工作树…",
		"feat/auth-timeout",
		"建立 Git 工作树",
		"基于 main",
		"复制项目文件 (.worktreeinclude)",
		"已复制 2 项 · .env.local, .npmrc",
		"运行初始化命令",
		"npm ci",
		"第一条消息会等工作树准备好再发",
		"等待工作树就绪",
		"跳过并继续",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing expected running worktree setup text %q in %v", want, tt.Texts())
		}
	}

	// Suppresses pendingThinkRow while setup holds the first message.
	for _, r := range app.displayRows() {
		if r == app.pendingThinkRow {
			t.Fatal("expected pendingThinkRow suppressed while worktree setup blocks first turn")
		}
	}

	// Clicking "跳过并继续" skips setup and auto-collapses into a dismissible summary.
	if err := tt.Click("跳过并继续"); err != nil {
		t.Fatalf("click skip: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "skipped summary", func() bool {
		return tt.HasText("已跳过工作树初始化") && !tt.HasText("第一条消息会等工作树准备好再发")
	})
	settleFrames(tt)

	if err := tt.Click("关闭工作树准备摘要"); err != nil {
		t.Fatalf("click dismiss: %v", err)
	}
	settleFrames(tt)
	if tt.HasText("已跳过工作树初始化") {
		t.Fatal("expected dismissed worktree setup summary to hide")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}

func TestWorktreeSetupDockFailedMobileAndRetry(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{IncludeWorktreeSetupFixtures: true})
	app := NewApp(mc, Options{Lang: LangZH})
	tt := newUITester(t, app.View, 390, 844)
	defer tt.Close()

	key := client.SessionKey{HostID: "local-mac", SessionID: "sess-wt-setup-failed"}
	selectSessionAndWait(t, tt, app, key, true)

	for _, want := range []string{
		"工作树准备失败",
		"退出码 1",
		"首条消息尚未发出",
		"可修复环境后重试，或跳过初始化直接发送第一条消息。",
		"跳过并继续",
		"重试",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing expected mobile failed setup text %q in %v", want, tt.Texts())
		}
	}

	if err := tt.Click("重试"); err != nil {
		t.Fatalf("click retry: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "ready summary", func() bool {
		return tt.HasText("工作树已就绪") && !tt.HasText("工作树准备失败")
	})
	settleFrames(tt)
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}

func TestSettingsWorktreeProjectConfigAndDefaultMode(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	app := NewApp(mc, Options{Lang: LangZH})
	app.visitSettings(settingsSecWorktrees)

	tt := newUITester(t, app.View, 1180, 900)
	defer tt.Close()
	waitForUI(t, tt, 2*time.Second, "project settings loaded", func() bool {
		return tt.HasText("已检测到 .worktreeinclude · 2 项")
	})
	settleFrames(tt)

	for _, want := range []string{
		"按项目配置",
		"新建会话默认工作区",
		"跟随全局",
		"本地目录",
		"新工作树",
		"分支名模板",
		"示例：feat/auth-timeout/103",
		"要复制的文件",
		"已检测到 .worktreeinclude · 2 项",
		"初始化命令",
		"在 Engine 主机运行",
		"第一条消息等待工作树准备好",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing expected project worktree settings text %q in %v", want, tt.Texts())
		}
	}

	// Switch default workspace to "新工作树", verify dirty state, then Reset.
	if err := tt.Click("新工作树"); err != nil {
		t.Fatalf("click 新工作树: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText("已修改 · 仅作用于此项目") {
		t.Fatalf("expected dirty footer text, got %v", tt.Texts())
	}
	if err := tt.Click("重置"); err != nil {
		t.Fatalf("click 重置: %v", err)
	}
	settleFrames(tt)
	if tt.HasText("已修改 · 仅作用于此项目") {
		t.Fatalf("expected reset to clear dirty footer, got %v", tt.Texts())
	}

	// Switch to "新工作树" again and Save.
	if err := tt.Click("新工作树"); err != nil {
		t.Fatalf("click 新工作树 again: %v", err)
	}
	settleFrames(tt)
	if err := tt.Click("保存"); err != nil {
		t.Fatalf("click 保存: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "saved toast", func() bool {
		return tt.HasText("已保存工作树项目配置")
	})
	settleFrames(tt)

	res, err := mc.WorkspaceWorktreeSettings(context.Background(), "local-mac", "ws-shoal")
	if err != nil {
		t.Fatalf("WorkspaceWorktreeSettings: %v", err)
	}
	if res.Settings.DefaultWorkspace != protocol.WorktreeDefaultWorktree {
		t.Fatalf("expected DefaultWorkspace=worktree persisted, got %+v", res.Settings)
	}

	// Verify per-project default overrides global "local" preference.
	loc := app.defaultLocationForWorkspace("local-mac", "ws-shoal")
	if !loc.NewWorktree {
		t.Fatalf("expected defaultLocationForWorkspace to use per-project worktree mode, got %+v", loc)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}

type controllableWorktreeClient struct {
	*client.MockClient
	mu             sync.Mutex
	settingsGate   chan struct{}
	settingsErr    error
	retryGate      chan struct{}
	skipGate       chan struct{}
	retryStartedCh chan struct{}
	skipStartedCh  chan struct{}
}

func (c *controllableWorktreeClient) WorkspaceWorktreeSettings(ctx context.Context, hostID, workspaceID string) (protocol.WorkspaceWorktreeSettingsResult, error) {
	c.mu.Lock()
	gate := c.settingsGate
	err := c.settingsErr
	c.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return protocol.WorkspaceWorktreeSettingsResult{}, ctx.Err()
		}
	}
	if err != nil {
		return protocol.WorkspaceWorktreeSettingsResult{}, err
	}
	return c.MockClient.WorkspaceWorktreeSettings(ctx, hostID, workspaceID)
}

func (c *controllableWorktreeClient) RetryWorktreeSetup(ctx context.Context, key client.SessionKey) (protocol.WorktreeSetup, error) {
	c.mu.Lock()
	gate := c.retryGate
	started := c.retryStartedCh
	c.mu.Unlock()
	if started != nil {
		select {
		case started <- struct{}{}:
		default:
		}
	}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return protocol.WorktreeSetup{}, ctx.Err()
		}
	}
	return c.MockClient.RetryWorktreeSetup(ctx, key)
}

func (c *controllableWorktreeClient) SkipWorktreeSetup(ctx context.Context, key client.SessionKey) (protocol.WorktreeSetup, error) {
	c.mu.Lock()
	gate := c.skipGate
	started := c.skipStartedCh
	c.mu.Unlock()
	if started != nil {
		select {
		case started <- struct{}{}:
		default:
		}
	}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return protocol.WorktreeSetup{}, ctx.Err()
		}
	}
	return c.MockClient.SkipWorktreeSetup(ctx, key)
}

func TestWorktreeSetupCopyTextIncludesError(t *testing.T) {
	st := &protocol.WorktreeSetup{
		Output: "line 1\nline 2\n",
		Error:  "command timed out after 10m0s",
	}
	got := worktreeSetupCopyText(st)
	if !strings.Contains(got, "line 1\nline 2") || !strings.Contains(got, "command timed out after 10m0s") {
		t.Fatalf("worktreeSetupCopyText = %q, want both output and error", got)
	}
	if onlyErr := worktreeSetupCopyText(&protocol.WorktreeSetup{Error: "boom"}); onlyErr != "boom" {
		t.Fatalf("worktreeSetupCopyText(error only) = %q, want boom", onlyErr)
	}
}

func TestWorktreeSetupErrorBannerTruncationLongCmdAndSettingsShortcut(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{IncludeWorktreeSetupFixtures: true})
	app := NewApp(mc, Options{Lang: LangZH})
	tt := newUITester(t, app.View, 1200, 820)
	defer tt.Close()

	key := client.SessionKey{HostID: "local-mac", SessionID: "sess-wt-setup-failed"}
	selectSessionAndWait(t, tt, app, key, false)

	// Inject non-empty output + timeout error + OutputTruncated + very long command.
	sess := app.activeSess.Peek()
	exit124 := 124
	stCopy := *sess.WorktreeSetup
	stCopy.ExitCode = &exit124
	stCopy.Error = "command timed out after 10m0s"
	stCopy.OutputTruncated = true
	stCopy.Output = "added 842 packages in 4m12s\n> prisma generate\nDownloading Prisma engines...\n"
	stCopy.Steps = []protocol.WorktreeSetupStep{
		{Kind: protocol.WorktreeStepCreate, Status: protocol.WorktreeStepDone, Detail: "origin/main"},
		{Kind: protocol.WorktreeStepCopy, Status: protocol.WorktreeStepDone, HasIncludeFile: true, CopiedFiles: []string{".env.local", "config/local.json"}},
		{Kind: protocol.WorktreeStepCommand, Status: protocol.WorktreeStepFailed, Command: "npm ci && npx prisma generate && ./scripts/bootstrap-dev-env.sh --verbose --with-seed-data"},
	}
	sess.WorktreeSetup = &stCopy
	app.activeSess.Set(sess)
	settleFrames(tt)

	for _, want := range []string{
		"command timed out after 10m0s",
		"输出过长，仅保留最新部分日志",
		"Downloading Prisma engines...",
		"项目工作树设置",
		"跳过并继续",
		"重试",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing expected text %q in %v", want, tt.Texts())
		}
	}

	// Click "项目工作树设置" on desktop and verify navigation & preselection.
	if err := tt.Click("项目工作树设置"); err != nil {
		t.Fatalf("click 项目工作树设置: %v", err)
	}
	settleFrames(tt)
	if !app.settingsOpen.Peek() {
		t.Fatal("expected settingsOpen=true after clicking 项目工作树设置")
	}
	if got := app.settingsSection.Peek(); got != settingsSecWorktrees {
		t.Fatalf("expected settingsSection=%d (worktrees), got %d", settingsSecWorktrees, got)
	}
	if got := app.settingsHost.Peek(); got != "local-mac" {
		t.Fatalf("expected settingsHost=local-mac, got %q", got)
	}
	if got := app.settingsWorktreeProjectID.Peek(); got != "ws-shoal" {
		t.Fatalf("expected settingsWorktreeProjectID=ws-shoal, got %q", got)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}

	// Verify right-side step status "失败" stays visible on mobile narrow width with long command.
	mobApp := NewApp(mc, Options{Lang: LangZH})
	mobTT := newUITester(t, mobApp.View, 390, 844)
	defer mobTT.Close()
	selectSessionAndWait(t, mobTT, mobApp, key, true)
	mobSess := mobApp.activeSess.Peek()
	mobSess.WorktreeSetup = &stCopy
	mobApp.activeSess.Set(mobSess)
	settleFrames(mobTT)
	bounds, ok := mobTT.Find("失败")
	if !ok {
		t.Fatalf("missing step status 失败 on mobile width; texts=%v", mobTT.Texts())
	}
	if bounds.X+bounds.W > 390 {
		t.Fatalf("expected step status 失败 inside 390px viewport, got bounds %+v", bounds)
	}
	if u := mobTT.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads on mobile: %v", u)
	}
}

func TestWorktreeSetupActionBusyFeedback(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{IncludeWorktreeSetupFixtures: true})
	cc := &controllableWorktreeClient{
		MockClient:     mc,
		retryGate:      make(chan struct{}),
		skipGate:       make(chan struct{}),
		retryStartedCh: make(chan struct{}, 1),
		skipStartedCh:  make(chan struct{}, 1),
	}
	app := NewApp(cc, Options{Lang: LangZH})
	tt := newUITester(t, app.View, 1200, 820)
	defer tt.Close()

	// 1. Retry busy feedback on failed session.
	failKey := client.SessionKey{HostID: "local-mac", SessionID: "sess-wt-setup-failed"}
	selectSessionAndWait(t, tt, app, failKey, false)
	if err := tt.Click("重试"); err != nil {
		t.Fatalf("click 重试: %v", err)
	}
	select {
	case <-cc.retryStartedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for RetryWorktreeSetup call")
	}
	settleFrames(tt)
	if !tt.HasText("正在重试…") {
		t.Fatalf("expected 正在重试… while retry RPC is in flight, got %v", tt.Texts())
	}
	close(cc.retryGate)
	waitForUI(t, tt, 2*time.Second, "retry completed", func() bool {
		return tt.HasText("工作树已就绪")
	})

	// 2. Skip busy feedback on running session.
	runKey := client.SessionKey{HostID: "local-mac", SessionID: "sess-wt-setup-running"}
	selectSessionAndWait(t, tt, app, runKey, false)
	if err := tt.Click("跳过并继续"); err != nil {
		t.Fatalf("click 跳过并继续: %v", err)
	}
	select {
	case <-cc.skipStartedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SkipWorktreeSetup call")
	}
	settleFrames(tt)
	if !tt.HasText("正在跳过…") {
		t.Fatalf("expected 正在跳过… while skip RPC is in flight, got %v", tt.Texts())
	}
	close(cc.skipGate)
	waitForUI(t, tt, 2*time.Second, "skip completed", func() bool {
		return tt.HasText("已跳过工作树初始化")
	})
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}

func TestWorktreeSetupFailedComposerPlaceholderAndTurnPhase(t *testing.T) {
	// Unit-level turnPhase + composerPlaceholder derivation.
	failedSess := client.Session{
		State: client.SessionRunning,
		WorktreeSetup: &protocol.WorktreeSetup{
			Status:       protocol.WorktreeSetupFailed,
			WaitForSetup: true,
		},
	}
	phase := turnPhase(failedSess, nil, nil, queueAfterTurn)
	if phase.kind != phaseWorktreeSetupFailed {
		t.Fatalf("expected phaseWorktreeSetupFailed, got %+v", phase)
	}
	if got := composerPlaceholder(phase, false, LangZH); got != wtSetupComposerFailed[LangZH] {
		t.Fatalf("ZH desktop placeholder = %q, want %q", got, wtSetupComposerFailed[LangZH])
	}
	if got := composerPlaceholder(phase, true, LangZH); got != wtSetupComposerFailedMob[LangZH] {
		t.Fatalf("ZH mobile placeholder = %q, want %q", got, wtSetupComposerFailedMob[LangZH])
	}
	if got := composerPlaceholder(phase, false, LangEN); got != wtSetupComposerFailed[LangEN] {
		t.Fatalf("EN desktop placeholder = %q, want %q", got, wtSetupComposerFailed[LangEN])
	}

	// End-to-end UI test with RunningSend="steer" enabled to ensure steer copy never leaks.
	mc := client.NewMockClient(client.MockOptions{IncludeWorktreeSetupFixtures: true})
	app := NewApp(mc, Options{Lang: LangZH})
	prefs := app.appPrefs.Peek()
	prefs.RunningSend = "steer"
	app.appPrefs.Set(prefs)

	tt := newUITester(t, app.View, 1200, 820)
	defer tt.Close()

	key := client.SessionKey{HostID: "local-mac", SessionID: "sess-wt-setup-failed"}
	selectSessionAndWait(t, tt, app, key, false)

	gotDesktop := composerPlaceholderOf(t, tt)
	if gotDesktop != wtSetupComposerFailed[LangZH] {
		t.Fatalf("desktop failed setup placeholder = %q, want %q", gotDesktop, wtSetupComposerFailed[LangZH])
	}
	if strings.Contains(gotDesktop, "引导当前回合") || strings.Contains(gotDesktop, "排队一条消息") {
		t.Fatalf("failed setup placeholder leaked active turn copy: %q", gotDesktop)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}

	// Mobile layout should show the compact failed setup placeholder.
	mobApp := NewApp(mc, Options{Lang: LangZH})
	mobPrefs := mobApp.appPrefs.Peek()
	mobPrefs.RunningSend = "steer"
	mobApp.appPrefs.Set(mobPrefs)
	mobTT := newUITester(t, mobApp.View, 390, 844)
	defer mobTT.Close()
	selectSessionAndWait(t, mobTT, mobApp, key, true)
	gotMobile := composerPlaceholderOf(t, mobTT)
	if gotMobile != wtSetupComposerFailedMob[LangZH] {
		t.Fatalf("mobile failed setup placeholder = %q, want %q", gotMobile, wtSetupComposerFailedMob[LangZH])
	}
	if u := mobTT.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads on mobile: %v", u)
	}
}

func TestSettingsWorktreeProjectDirtyGuardAndLoadStates(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	gate := make(chan struct{})
	cc := &controllableWorktreeClient{
		MockClient:   mc,
		settingsGate: gate,
		settingsErr:  errors.New("engine unreachable"),
	}
	app := NewApp(cc, Options{Lang: LangZH})
	app.visitSettings(settingsSecWorktrees)

	tt := newUITester(t, app.View, 1180, 900)
	defer tt.Close()
	settleFrames(tt)

	// 1. Loading state visible while WorkspaceWorktreeSettings is in flight.
	if !tt.HasText("正在加载项目工作树配置…") {
		t.Fatalf("expected loading message while fetching project worktree settings, got %v", tt.Texts())
	}

	// 2. Release with error -> persistent inline error bar + Retry button.
	close(gate)
	waitForUI(t, tt, 2*time.Second, "load error banner", func() bool {
		return tt.HasText("无法加载工作树项目配置") && tt.HasText(copyZH.ErrUnexpected)
	})
	settleFrames(tt)

	// 3. Configure next load to succeed and click Retry.
	cc.mu.Lock()
	cc.settingsGate = nil
	cc.settingsErr = nil
	cc.mu.Unlock()
	if err := tt.Click("重试"); err != nil {
		t.Fatalf("click 重试: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "loaded after retry", func() bool {
		return tt.HasText("已检测到 .worktreeinclude · 2 项") && !tt.HasExactText("重试")
	})
	settleFrames(tt)

	// 4. Make form dirty, try switching project -> confirmation dialog appears; Cancel retains edits.
	if err := tt.Click("新工作树"); err != nil {
		t.Fatalf("click 新工作树: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText("已修改 · 仅作用于此项目") {
		t.Fatalf("expected dirty footer text, got %v", tt.Texts())
	}

	if err := tt.Click("选择项目 · Shoal"); err != nil {
		t.Fatalf("open project picker: %v", err)
	}
	settleFrames(tt)
	if err := tt.Click("infra-tools"); err != nil {
		t.Fatalf("click infra-tools: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText("放弃未保存的更改？") {
		t.Fatalf("expected unsaved changes confirmation dialog on project switch, got %v", tt.Texts())
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	settleFrames(tt)
	if tt.HasText("放弃未保存的更改？") {
		t.Fatal("expected confirmation dialog closed after 取消")
	}
	if !tt.HasText("已修改 · 仅作用于此项目") {
		t.Fatalf("expected unsaved edits retained after 取消, got %v", tt.Texts())
	}

	// 5. Try switching project again and confirm "放弃并切换".
	if err := tt.Click("选择项目 · Shoal"); err != nil {
		t.Fatalf("reopen project picker: %v", err)
	}
	settleFrames(tt)
	if err := tt.Click("infra-tools"); err != nil {
		t.Fatalf("click infra-tools again: %v", err)
	}
	settleFrames(tt)
	if err := tt.Click("放弃并切换"); err != nil {
		t.Fatalf("click 放弃并切换: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "switched to infra-tools and loaded settings", func() bool {
		return app.settingsWorktreeProjectID.Peek() == "ws-infra" &&
			tt.HasExactText("仅作用于此项目") &&
			!tt.HasText("正在加载项目工作树配置…")
	})
	settleFrames(tt)

	// 6. Make form dirty again and try switching host -> confirmation dialog appears; Cancel keeps host, Discard switches host.
	if err := tt.Click("本地目录"); err != nil {
		t.Fatalf("click 本地目录: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText("已修改 · 仅作用于此项目") {
		t.Fatalf("expected dirty footer text before host switch, got %v", tt.Texts())
	}
	if err := tt.Click("macOS"); err != nil {
		t.Fatalf("open host switcher: %v", err)
	}
	settleFrames(tt)
	if err := tt.Click("homelab-nas"); err != nil {
		t.Fatalf("click homelab-nas: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText("放弃未保存的更改？") {
		t.Fatalf("expected unsaved changes confirmation dialog on host switch, got %v", tt.Texts())
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消 on host switch: %v", err)
	}
	settleFrames(tt)
	if got := app.settingsTargetHostPeek().ID; got != "local-mac" {
		t.Fatalf("expected host unchanged after 取消, got %q", got)
	}
	if !tt.HasText("已修改 · 仅作用于此项目") {
		t.Fatalf("expected dirty state preserved after canceling host switch, got %v", tt.Texts())
	}

	if err := tt.Click("macOS"); err != nil {
		t.Fatalf("reopen host switcher: %v", err)
	}
	settleFrames(tt)
	if err := tt.Click("homelab-nas"); err != nil {
		t.Fatalf("click homelab-nas again: %v", err)
	}
	settleFrames(tt)
	if err := tt.Click("放弃并切换"); err != nil {
		t.Fatalf("click 放弃并切换 on host switch: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "switched host to nas-linux", func() bool {
		return app.settingsTargetHostPeek().ID == "nas-linux" && !tt.HasText("正在加载项目工作树配置…")
	})
	settleFrames(tt)
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}

func TestSettingsWorktreeProjectLeaveGuardDesktop(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	app := NewApp(mc, Options{Lang: LangZH})

	tt := newUITester(t, app.View, 1180, 900)
	defer tt.Close()
	settleFrames(tt)

	openWorktrees := func() {
		t.Helper()
		app.visitSettings(settingsSecWorktrees)
		waitForUI(t, tt, 2*time.Second, "worktree project settings loaded", func() bool {
			return app.settingsOpen.Peek() &&
				app.settingsSection.Peek() == settingsSecWorktrees &&
				tt.HasExactText("仅作用于此项目") &&
				!tt.HasText("正在加载项目工作树配置…")
		})
		settleFrames(tt)
	}

	makeDirty := func() {
		t.Helper()
		if err := tt.Click("新工作树"); err != nil {
			t.Fatalf("click 新工作树: %v", err)
		}
		settleFrames(tt)
		if !tt.HasText("已修改 · 仅作用于此项目") {
			t.Fatalf("expected dirty footer text, got %v", tt.Texts())
		}
	}

	expectGuardDialog := func(context string) {
		t.Helper()
		settleFrames(tt)
		if !tt.HasText("放弃未保存的更改？") || !tt.HasText("放弃并离开") {
			t.Fatalf("%s: expected leave confirmation dialog, got %v", context, tt.Texts())
		}
	}

	cancelGuard := func(context string) {
		t.Helper()
		if err := tt.Click("取消"); err != nil {
			t.Fatalf("%s: click 取消: %v", context, err)
		}
		settleFrames(tt)
		if tt.HasText("放弃未保存的更改？") {
			t.Fatalf("%s: expected confirmation dialog closed after 取消", context)
		}
		if !app.settingsOpen.Peek() || app.settingsSection.Peek() != settingsSecWorktrees {
			t.Fatalf("%s: expected to remain on Worktrees settings after 取消 (open=%v sec=%d)",
				context, app.settingsOpen.Peek(), app.settingsSection.Peek())
		}
		if !tt.HasText("已修改 · 仅作用于此项目") {
			t.Fatalf("%s: expected dirty edits retained after 取消, got %v", context, tt.Texts())
		}
	}

	confirmLeave := func(context string) {
		t.Helper()
		if err := tt.Click("放弃并离开"); err != nil {
			t.Fatalf("%s: click 放弃并离开: %v", context, err)
		}
		settleFrames(tt)
		if tt.HasText("放弃未保存的更改？") {
			t.Fatalf("%s: expected confirmation dialog closed after 放弃并离开", context)
		}
	}

	// 1. Switching settings tab while dirty prompts; Cancel keeps edits; Confirm switches tab.
	openWorktrees()
	makeDirty()
	if err := tt.Click("外观"); err != nil {
		t.Fatalf("click 外观: %v", err)
	}
	expectGuardDialog("switch settings tab")
	cancelGuard("switch settings tab")

	if err := tt.Click("外观"); err != nil {
		t.Fatalf("click 外观 again: %v", err)
	}
	expectGuardDialog("switch settings tab confirm")
	confirmLeave("switch settings tab confirm")
	if !app.settingsOpen.Peek() || app.settingsSection.Peek() != settingsSecAppearance {
		t.Fatalf("expected Appearance section after confirm, got open=%v sec=%d",
			app.settingsOpen.Peek(), app.settingsSection.Peek())
	}

	// 2. Clicking "返回对话" while dirty prompts; Cancel keeps edits; Confirm closes settings.
	openWorktrees()
	makeDirty()
	if err := tt.Click("返回对话"); err != nil {
		t.Fatalf("click 返回对话: %v", err)
	}
	expectGuardDialog("back to chat")
	cancelGuard("back to chat")

	if err := tt.Click("返回对话"); err != nil {
		t.Fatalf("click 返回对话 again: %v", err)
	}
	expectGuardDialog("back to chat confirm")
	confirmLeave("back to chat confirm")
	if app.settingsOpen.Peek() {
		t.Fatal("expected settings closed after confirming 返回对话")
	}

	// 3. Pressing shortcutSettings (Cmd+,) while dirty prompts; Cancel keeps edits; Confirm closes settings.
	openWorktrees()
	makeDirty()
	tt.Key(myui.Cmd, myui.KeyComma)
	expectGuardDialog("shortcutSettings")
	cancelGuard("shortcutSettings")

	tt.Key(myui.Cmd, myui.KeyComma)
	expectGuardDialog("shortcutSettings confirm")
	confirmLeave("shortcutSettings confirm")
	if app.settingsOpen.Peek() {
		t.Fatal("expected settings closed after confirming shortcutSettings")
	}

	// 4. History back (stepSidebar) while dirty prompts without mutating history; Confirm steps back.
	app.visitSettings(settingsSecAppearance)
	settleFrames(tt)
	openWorktrees()
	makeDirty()
	backLen := len(app.sidebarBack)
	fwdLen := len(app.sidebarForward)
	app.stepSidebar(&app.sidebarBack, &app.sidebarForward)
	expectGuardDialog("stepSidebar back")
	if len(app.sidebarBack) != backLen || len(app.sidebarForward) != fwdLen {
		t.Fatalf("expected history stacks unchanged while guarded: back %d->%d fwd %d->%d",
			backLen, len(app.sidebarBack), fwdLen, len(app.sidebarForward))
	}
	cancelGuard("stepSidebar back")

	app.stepSidebar(&app.sidebarBack, &app.sidebarForward)
	expectGuardDialog("stepSidebar back confirm")
	confirmLeave("stepSidebar back confirm")
	if !app.settingsOpen.Peek() || app.settingsSection.Peek() != settingsSecAppearance {
		t.Fatalf("expected stepSidebar back to land on Appearance, got open=%v sec=%d",
			app.settingsOpen.Peek(), app.settingsSection.Peek())
	}

	// 5. Titlebar inspector toggle button while dirty defers toggling inspector until confirmed.
	openWorktrees()
	makeDirty()
	inspectorBefore := app.inspectorOpen.Peek()
	if err := tt.Click(app.strPeek().InspectorToggle); err != nil {
		t.Fatalf("click inspector toggle: %v", err)
	}
	expectGuardDialog("inspector toggle")
	if app.inspectorOpen.Peek() != inspectorBefore {
		t.Fatalf("expected inspectorOpen unchanged (%v) while guarded", inspectorBefore)
	}
	cancelGuard("inspector toggle")
	if app.inspectorOpen.Peek() != inspectorBefore {
		t.Fatalf("expected inspectorOpen unchanged (%v) after 取消", inspectorBefore)
	}

	if err := tt.Click(app.strPeek().InspectorToggle); err != nil {
		t.Fatalf("click inspector toggle again: %v", err)
	}
	expectGuardDialog("inspector toggle confirm")
	confirmLeave("inspector toggle confirm")
	if app.settingsOpen.Peek() {
		t.Fatal("expected settings closed after confirming inspector toggle")
	}
	if app.inspectorOpen.Peek() == inspectorBefore {
		t.Fatal("expected inspectorOpen toggled after confirming inspector toggle")
	}

	// 6. Clean form and saved form allow all leave paths directly without dialog.
	openWorktrees()
	if err := tt.Click("外观"); err != nil {
		t.Fatalf("clean click 外观: %v", err)
	}
	settleFrames(tt)
	if tt.HasText("放弃未保存的更改？") || app.settingsSection.Peek() != settingsSecAppearance {
		t.Fatalf("expected clean tab switch without dialog, sec=%d", app.settingsSection.Peek())
	}

	openWorktrees()
	makeDirty()
	if err := tt.Click("保存"); err != nil {
		t.Fatalf("click 保存: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "saved worktree settings", func() bool {
		return tt.HasExactText("仅作用于此项目")
	})
	settleFrames(tt)
	if err := tt.Click("返回对话"); err != nil {
		t.Fatalf("click 返回对话 after save: %v", err)
	}
	settleFrames(tt)
	if tt.HasText("放弃未保存的更改？") || app.settingsOpen.Peek() {
		t.Fatalf("expected saved settings to close without dialog, open=%v", app.settingsOpen.Peek())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}

func TestSettingsWorktreeProjectLeaveGuardMobile(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	app := NewApp(mc, Options{Lang: LangZH})

	tt := newUITester(t, app.View, 390, 844)
	defer tt.Close()
	settleFrames(tt)

	openMobileWorktrees := func() {
		t.Helper()
		app.visitSettings(settingsSecWorktrees)
		tt.Advance(400 * time.Millisecond)
		waitForUI(t, tt, 2*time.Second, "mobile worktree project settings loaded", func() bool {
			return app.mobileSettings.Peek() &&
				app.mobileSettingsSection.Peek() == settingsSecWorktrees &&
				tt.HasExactText("仅作用于此项目") &&
				!tt.HasText("正在加载项目工作树配置…")
		})
		settleFrames(tt)
	}

	makeDirty := func() {
		t.Helper()
		if err := tt.Click("新工作树"); err != nil {
			t.Fatalf("click 新工作树: %v", err)
		}
		settleFrames(tt)
		if !tt.HasText("已修改 · 仅作用于此项目") {
			t.Fatalf("expected dirty footer text on mobile, got %v", tt.Texts())
		}
	}

	expectGuardDialog := func(context string) {
		t.Helper()
		settleFrames(tt)
		if !tt.HasText("放弃未保存的更改？") || !tt.HasText("放弃并离开") {
			t.Fatalf("%s: expected leave confirmation dialog on mobile, got %v", context, tt.Texts())
		}
	}

	cancelGuard := func(context string) {
		t.Helper()
		if err := tt.Click("取消"); err != nil {
			t.Fatalf("%s: click 取消: %v", context, err)
		}
		tt.Advance(50 * time.Millisecond)
		settleFrames(tt)
		if tt.HasText("放弃未保存的更改？") {
			t.Fatalf("%s: expected confirmation dialog closed after 取消", context)
		}
		if !app.mobileSettings.Peek() || app.mobileSettingsSection.Peek() != settingsSecWorktrees {
			t.Fatalf("%s: expected mobile settings to stay on Worktrees after 取消 (open=%v sec=%d)",
				context, app.mobileSettings.Peek(), app.mobileSettingsSection.Peek())
		}
		if !tt.HasText("已修改 · 仅作用于此项目") {
			t.Fatalf("%s: expected dirty edits retained on mobile after 取消, got %v", context, tt.Texts())
		}
	}

	confirmLeave := func(context string) {
		t.Helper()
		if err := tt.Click("放弃并离开"); err != nil {
			t.Fatalf("%s: click 放弃并离开: %v", context, err)
		}
		tt.Advance(450 * time.Millisecond)
		settleFrames(tt)
		if tt.HasText("放弃未保存的更改？") {
			t.Fatalf("%s: expected confirmation dialog closed after 放弃并离开", context)
		}
	}

	// 1. Mobile Back button while dirty prompts; Cancel retains edits; Confirm pops to index.
	openMobileWorktrees()
	makeDirty()
	if err := tt.Click(app.strPeek().Back); err != nil {
		t.Fatalf("click mobile Back: %v", err)
	}
	expectGuardDialog("mobile Back button")
	cancelGuard("mobile Back button")

	if err := tt.Click(app.strPeek().Back); err != nil {
		t.Fatalf("click mobile Back again: %v", err)
	}
	expectGuardDialog("mobile Back confirm")
	confirmLeave("mobile Back confirm")
	if !app.mobileSettings.Peek() || app.mobileSettingsSection.Peek() != mobileSettingsIndex {
		t.Fatalf("expected mobile settings index after Back confirm, got open=%v sec=%d",
			app.mobileSettings.Peek(), app.mobileSettingsSection.Peek())
	}

	// 2. Pressing Escape in mobile detail view while dirty prompts; Cancel keeps edits; Confirm pops to index.
	openMobileWorktrees()
	makeDirty()
	tt.Key(0, myui.KeyEscape)
	expectGuardDialog("mobile Escape")
	cancelGuard("mobile Escape")

	tt.Key(0, myui.KeyEscape)
	expectGuardDialog("mobile Escape confirm")
	confirmLeave("mobile Escape confirm")
	if !app.mobileSettings.Peek() || app.mobileSettingsSection.Peek() != mobileSettingsIndex {
		t.Fatalf("expected mobile settings index after Escape confirm, got open=%v sec=%d",
			app.mobileSettings.Peek(), app.mobileSettingsSection.Peek())
	}

	// 3. Dismissing mobile settings bottom sheet (tapping backdrop above sheet) while dirty prompts;
	// Cancel keeps sheet open and dirty edits intact; Confirm closes sheet.
	openMobileWorktrees()
	makeDirty()
	tt.ClickAt(myui.Point{X: 20, Y: 20})
	expectGuardDialog("mobile sheet backdrop dismiss")
	if !app.mobileSettings.Peek() || app.mobileSettingsSection.Peek() != settingsSecWorktrees {
		t.Fatalf("expected mobile sheet still open while guarded (open=%v sec=%d)",
			app.mobileSettings.Peek(), app.mobileSettingsSection.Peek())
	}
	cancelGuard("mobile sheet backdrop dismiss")

	tt.ClickAt(myui.Point{X: 20, Y: 20})
	expectGuardDialog("mobile sheet backdrop dismiss confirm")
	confirmLeave("mobile sheet backdrop dismiss confirm")
	if app.mobileSettings.Peek() {
		t.Fatal("expected mobile settings sheet closed after confirming backdrop dismiss")
	}

	// 4. Dragging the mobile sheet grabber row downward while dirty prompts;
	// Cancel keeps sheet open and dirty edits intact; Confirm closes sheet.
	openMobileWorktrees()
	makeDirty()
	dragGrabberDown := func(context string) {
		t.Helper()
		sheetR, ok := tt.Find(app.strPeek().Settings)
		if !ok {
			t.Fatalf("%s: mobile settings sheet not found", context)
		}
		tt.Drag(myui.Point{X: 195, Y: sheetR.Y + 22}, myui.Point{X: 195, Y: sheetR.Y + 422})
	}
	dragGrabberDown("mobile sheet grabber drag")
	expectGuardDialog("mobile sheet grabber drag")
	if !app.mobileSettings.Peek() || app.mobileSettingsSection.Peek() != settingsSecWorktrees {
		t.Fatalf("expected mobile sheet still open after guarded grabber drag (open=%v sec=%d)",
			app.mobileSettings.Peek(), app.mobileSettingsSection.Peek())
	}
	cancelGuard("mobile sheet grabber drag")

	dragGrabberDown("mobile sheet grabber drag confirm")
	expectGuardDialog("mobile sheet grabber drag confirm")
	confirmLeave("mobile sheet grabber drag confirm")
	if app.mobileSettings.Peek() {
		t.Fatal("expected mobile settings sheet closed after confirming grabber drag")
	}

	// 5. Clean mobile Worktrees allows Back, Escape, and backdrop dismiss directly without dialog.
	openMobileWorktrees()
	if err := tt.Click(app.strPeek().Back); err != nil {
		t.Fatalf("clean mobile Back: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if tt.HasText("放弃未保存的更改？") || app.mobileSettingsSection.Peek() != mobileSettingsIndex {
		t.Fatalf("expected clean mobile Back without dialog, sec=%d", app.mobileSettingsSection.Peek())
	}

	openMobileWorktrees()
	tt.ClickAt(myui.Point{X: 20, Y: 20})
	tt.Advance(450 * time.Millisecond)
	settleFrames(tt)
	if tt.HasText("放弃未保存的更改？") || app.mobileSettings.Peek() {
		t.Fatalf("expected clean mobile sheet dismiss without dialog, open=%v", app.mobileSettings.Peek())
	}

	assertNoReactiveViolations(t, tt)
}
