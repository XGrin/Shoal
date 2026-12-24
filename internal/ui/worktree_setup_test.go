package ui

import (
	"context"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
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
