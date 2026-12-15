package ui

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
)

type failingCleanupClient struct {
	*client.MockClient
	mu       sync.Mutex
	failLoad bool
	failSave bool
}

func (f *failingCleanupClient) WorktreeCleanupSettings(ctx context.Context, hostID string) (client.WorktreeCleanupSettings, error) {
	f.mu.Lock()
	fail := f.failLoad
	f.mu.Unlock()
	if fail {
		return client.WorktreeCleanupSettings{}, errors.New("temporary load error")
	}
	return f.MockClient.WorktreeCleanupSettings(ctx, hostID)
}

func (f *failingCleanupClient) SetWorktreeCleanupSettings(ctx context.Context, hostID string, settings client.WorktreeCleanupSettings) (client.WorktreeCleanupSettings, error) {
	f.mu.Lock()
	fail := f.failSave
	f.mu.Unlock()
	if fail {
		return client.WorktreeCleanupSettings{}, errors.New("temporary save error")
	}
	return f.MockClient.SetWorktreeCleanupSettings(ctx, hostID, settings)
}

func TestSettingsCleanupSection(t *testing.T) {
	mc := &failingCleanupClient{MockClient: client.NewMockClient(client.MockOptions{})}
	app := NewApp(mc, Options{Lang: LangZH})
	app.visitSettings(settingsSecWorktrees)

	tt := newUITester(t, app.View, 1180, 820)
	defer tt.Close()
	for i := 0; i < 60 && !tt.HasText("8 天"); i++ {
		time.Sleep(time.Millisecond)
		tt.Frame()
	}
	settleFrames(tt)

	for _, want := range []string{
		"工作树",
		"清理",
		"删除会话时删除工作树",
		"删除已合并的工作树",
		"删除不活跃的工作树",
		"8 天",
		"高级",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing expected cleanup UI text %q in %v", want, tt.Texts())
		}
	}

	// Increment and decrement inactive days stepper: 8 -> 9 -> 8
	hostID := app.settingsTargetHostPeek().ID
	if err := tt.Click("增加天数"); err != nil {
		t.Fatalf("click increase days: %v", err)
	}
	waitForUI(t, tt, time.Second, "persisted inactive days = 9", func() bool {
		saved, err := mc.WorktreeCleanupSettings(context.Background(), hostID)
		return err == nil && saved.InactiveDays == 9 && tt.HasText("9 天")
	})
	settleFrames(tt)
	saved, err := mc.WorktreeCleanupSettings(context.Background(), hostID)
	if err != nil || saved.InactiveDays != 9 {
		t.Fatalf("expected persisted InactiveDays=9, got %+v err=%v", saved, err)
	}

	if err := tt.Click("减少天数"); err != nil {
		t.Fatalf("click decrease days: %v", err)
	}
	waitForUI(t, tt, time.Second, "persisted inactive days = 8", func() bool {
		saved, err := mc.WorktreeCleanupSettings(context.Background(), hostID)
		return err == nil && saved.InactiveDays == 8 && tt.HasText("8 天")
	})
	settleFrames(tt)
	saved, err = mc.WorktreeCleanupSettings(context.Background(), hostID)
	if err != nil || saved.InactiveDays != 8 {
		t.Fatalf("expected persisted InactiveDays=8 after decrement, got %+v err=%v", saved, err)
	}

	// Save failure must roll back UI to last confirmed server value (8 天).
	mc.mu.Lock()
	mc.failSave = true
	mc.mu.Unlock()
	if err := tt.Click("增加天数"); err != nil {
		t.Fatalf("click increase days during failure: %v", err)
	}
	for i := 0; i < 80 && !tt.HasText("无法保存清理设置: temporary save error"); i++ {
		time.Sleep(time.Millisecond)
		tt.Frame()
	}
	settleFrames(tt)
	if !tt.HasText("8 天") {
		t.Fatalf("expected failed save to roll back to confirmed 8 天, got %v", tt.Texts())
	}
	mc.mu.Lock()
	mc.failSave = false
	mc.mu.Unlock()

	// Expand Advanced section and toggle KeepDirtyWorktrees
	if err := tt.Click("高级"); err != nil {
		t.Fatalf("click advanced: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText("保留有本地更改的工作树") || !tt.HasText("立即清理") {
		t.Fatalf("expected advanced cleanup controls visible, got %v", tt.Texts())
	}
	if err := tt.Click("保留有本地更改的工作树"); err != nil {
		t.Fatalf("toggle keep dirty: %v", err)
	}
	for i := 0; i < 60; i++ {
		cfg, _ := mc.WorktreeCleanupSettings(context.Background(), hostID)
		if !cfg.KeepDirtyWorktrees {
			break
		}
		time.Sleep(time.Millisecond)
		tt.Frame()
	}
	settleFrames(tt)
	cfg, err := mc.WorktreeCleanupSettings(context.Background(), hostID)
	if err != nil || cfg.KeepDirtyWorktrees {
		t.Fatalf("expected KeepDirtyWorktrees=false persisted, got %+v err=%v", cfg, err)
	}
	if !tt.HasText("删除活跃或已归档会话时，移除不再使用的工作树。包括有本地更改的工作树。") {
		t.Fatalf("expected subtitle to reflect KeepDirtyWorktrees=false, got %v", tt.Texts())
	}

	// Run manual cleanup now
	if err := tt.Click("立即清理"); err != nil {
		t.Fatalf("click clean now: %v", err)
	}
	for i := 0; i < 60 && !tt.HasText("没有需要清理的内容"); i++ {
		time.Sleep(time.Millisecond)
		tt.Frame()
	}
	settleFrames(tt)
	if !tt.HasText("没有需要清理的内容") {
		t.Fatalf("expected cleanup toast after running cleanup, got %v", tt.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
}

func TestSettingsCleanupLoadRetryAndUnsupportedHost(t *testing.T) {
	mc := &failingCleanupClient{MockClient: client.NewMockClient(client.MockOptions{}), failLoad: true}
	app := NewApp(mc, Options{Lang: LangZH})
	app.visitSettings(settingsSecWorktrees)

	tt := newUITester(t, app.View, 1180, 820)
	defer tt.Close()
	for i := 0; i < 60 && !tt.HasText("重试"); i++ {
		time.Sleep(time.Millisecond)
		tt.Frame()
	}
	settleFrames(tt)
	if !tt.HasText("重试") {
		t.Fatalf("expected retry button after load error, got %v", tt.Texts())
	}

	// Recover on retry
	mc.mu.Lock()
	mc.failLoad = false
	mc.mu.Unlock()
	if err := tt.Click("重试"); err != nil {
		t.Fatalf("click retry: %v", err)
	}
	for i := 0; i < 60 && tt.HasText("重试"); i++ {
		time.Sleep(time.Millisecond)
		tt.Frame()
	}
	settleFrames(tt)
	if tt.HasText("重试") {
		t.Fatalf("expected retry button cleared after recovery, got %v", tt.Texts())
	}

	// Unsupported Engine version shows quiet upgrade notice without firing RPC errors
	hosts := slices.Clone(app.hosts.Peek())
	for i := range hosts {
		hosts[i].SupportsWorktreeCleanup = false
	}
	app.hosts.Set(hosts)
	settleFrames(tt)
	if !tt.HasText("当前设备的 Engine 版本过低，请更新后配置工作树清理。") {
		t.Fatalf("expected upgrade notice for older Engine, got %v", tt.Texts())
	}
}
