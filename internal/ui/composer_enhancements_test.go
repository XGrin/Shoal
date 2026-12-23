package ui

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
)

func makeTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			img.Set(x, y, color.RGBA{R: 37, G: 99, B: 235, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func TestPendingPermissionDuringActiveTurn(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{StreamInterval: 120 * time.Millisecond})
	app := NewApp(mock, Options{Lang: LangZH, Theme: ThemeLight})
	tt := newUITester(t, app.View, 1180, 820)
	defer tt.Close()
	settleFrames(tt)

	// Pick a Codex idle session (supports all permission modes) and another session on the primary host.
	hosts := mock.Hosts()
	sessions := mock.Sessions(hosts[0].ID, "")
	var sessA, sessB client.Session
	for _, s := range sessions {
		if s.Provider == client.ProviderCodex && s.State == client.SessionIdle && sessA.ID == "" {
			sessA = s
		} else if sessB.ID == "" {
			sessB = s
		}
	}
	if sessA.ID == "" || sessB.ID == "" {
		t.Fatalf("expected an idle Codex session and a second session, got %d sessions", len(sessions))
	}
	selectSessionAndWait(t, tt, app, sessA.Key(), false)

	// 1. Without an active turn, switching permission takes effect immediately without pending notice.
	if err := tt.Click("Permission"); err != nil {
		t.Fatalf("open permission picker (idle): %v", err)
	}
	settleFrames(tt)
	if err := tt.Click("需审批"); err != nil {
		t.Fatalf("select PermAsk (idle): %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "idle switch to PermAsk persisted", func() bool {
		return app.activeSess.Peek().PermissionMode == client.PermAsk && app.permission.Peek() == string(client.PermAsk)
	})
	settleFrames(tt)
	if tt.HasText("本轮结束后将切换为") || tt.HasText("本轮结束后") {
		t.Fatalf("idle switch must not show pending dock or suffix; texts=%q", tt.Texts())
	}

	// 2. Start a real running turn on sessA, then switch permission -> queued as pending without changing active mode.
	app.draft.Set("运行一轮长任务")
	app.sendMessage()
	waitForUI(t, tt, 2*time.Second, "active turn started", func() bool {
		return app.activeSess.Peek().ActiveTurnID != ""
	})
	settleFrames(tt)

	if err := tt.Click("Permission"); err != nil {
		t.Fatalf("open permission picker (running): %v", err)
	}
	settleFrames(tt)
	if err := tt.Click("自动"); err != nil {
		t.Fatalf("select PermAuto (running): %v", err)
	}
	settleFrames(tt)
	if got := app.permission.Peek(); got != string(client.PermAsk) {
		t.Fatalf("running switch changed active permission immediately: got %q, want %q", got, client.PermAsk)
	}
	if !tt.HasText("自动 · 本轮结束后") {
		t.Fatalf("permission trigger missing pending label; texts=%q", tt.Texts())
	}
	if !tt.HasText("本轮结束后将切换为 自动") {
		t.Fatalf("missing pending permission dock; texts=%q", tt.Texts())
	}

	// 3. Clicking Cancel restores original label and dismisses the dock.
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click cancel pending permission: %v", err)
	}
	settleFrames(tt)
	if tt.HasText("本轮结束后将切换为") || tt.HasText("本轮结束后") {
		t.Fatalf("cancel did not clear pending permission UI; texts=%q", tt.Texts())
	}
	if got := app.permission.Peek(); got != string(client.PermAsk) {
		t.Fatalf("after cancel permission = %q, want %q", got, client.PermAsk)
	}

	// 4. Per-session state survives switching to another session and back while sessA is still running.
	if err := tt.Click("Permission"); err != nil {
		t.Fatalf("reopen permission picker: %v", err)
	}
	settleFrames(tt)
	if err := tt.Click("自动"); err != nil {
		t.Fatalf("reselect PermAuto: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText("本轮结束后将切换为 自动") {
		t.Fatalf("expected pending dock after reselecting PermAuto")
	}

	selectSessionAndWait(t, tt, app, sessB.Key(), false)
	if tt.HasText("本轮结束后将切换为") {
		t.Fatalf("pending permission leaked into another session; texts=%q", tt.Texts())
	}

	selectSessionAndWait(t, tt, app, sessA.Key(), false)
	if app.activeSess.Peek().ActiveTurnID == "" {
		t.Fatalf("expected sessA turn to still be active on return")
	}
	if !tt.HasText("本轮结束后将切换为 自动") || !tt.HasText("自动 · 本轮结束后") {
		t.Fatalf("pending permission did not survive switching sessions; texts=%q", tt.Texts())
	}

	// 5. Turn ends (via cancel) -> pending mode applies automatically and dock disappears.
	app.cancelTurn()
	waitForUI(t, tt, 2*time.Second, "turn ended and pending permission applied", func() bool {
		return app.activeSess.Peek().ActiveTurnID == "" &&
			app.permission.Peek() == string(client.PermAuto) &&
			app.activeSess.Peek().PermissionMode == client.PermAuto
	})
	settleFrames(tt)
	if tt.HasText("本轮结束后将切换为") || tt.HasText("本轮结束后") {
		t.Fatalf("pending dock/suffix did not clear on turn end; texts=%q", tt.Texts())
	}

	// 6. Normalization on turn end: if provider does not support pending mode, normalizes and toasts actual mode.
	app.provider.Set(string(client.ProviderPi))
	app.permission.Set(string(client.PermAsk))
	piRun := app.activeSess.Peek()
	piRun.Provider = client.ProviderPi
	piRun.State = client.SessionRunning
	piRun.ActiveTurnID = "turn-perm-pi"
	piRun.PermissionMode = client.PermAsk
	app.setActiveSession(piRun)
	app.compose.setPendingPermission(sessA.Key(), client.PermAuto)
	settleFrames(tt)

	piDone := app.activeSess.Peek()
	piDone.State = client.SessionIdle
	piDone.ActiveTurnID = ""
	app.setActiveSession(piDone)
	settleFrames(tt)

	wantNorm := app.resolveComposerPermission(app.hostByIDPeek(sessA.HostID), client.ProviderPi, piDone, client.PermAuto)
	if wantNorm == client.PermAuto {
		t.Fatalf("expected ProviderPi to normalize PermAuto to a supported mode")
	}
	if got := app.permission.Peek(); got != string(wantNorm) {
		t.Fatalf("normalized permission = %q, want %q", got, wantNorm)
	}
	wantToast := permissionLabel(stringsFor(LangZH), string(wantNorm))
	if !tt.HasText("当前 Agent 不支持该权限模式，已切换为 " + wantToast) {
		t.Fatalf("missing normalization toast for %q; texts=%q", wantToast, tt.Texts())
	}

	// 7. English copy and narrow mobile dark layout wrap without overflow.
	mApp := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN, Theme: ThemeDark})
	mtt := newUITester(t, mApp.View, 390, 844)
	defer mtt.Close()
	settleFrames(mtt)
	msess := mApp.activeSess.Peek()
	selectSessionAndWait(t, mtt, mApp, msess.Key(), true)
	msess = mApp.activeSess.Peek()
	msess.State = client.SessionRunning
	msess.ActiveTurnID = "turn-mobile-1"
	mApp.setActiveSession(msess)
	mApp.compose.setPendingPermission(msess.Key(), client.PermWorkspaceWrite)
	settleFrames(mtt)

	if !mtt.HasText("Switching to Auto-accept edits after this turn") {
		t.Fatalf("missing English pending dock on mobile; texts=%q", mtt.Texts())
	}
	if r, ok := mtt.Find("Cancel"); !ok || r.X+r.W > 390 {
		t.Fatalf("mobile pending dock Cancel button missing or overflowing: ok=%v rect=%+v", ok, r)
	}
	assertNoReactiveViolations(t, tt)
	assertNoReactiveViolations(t, mtt)
}

func TestCompletionMenuKeyboardHint(t *testing.T) {
	// Desktop light: `/` shows generic hint, `@` includes Tab scope hint, Esc hides it, hint not selectable.
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH, Theme: ThemeLight})
	tt := newUITester(t, app.View, 1100, 800)
	defer tt.Close()
	settleFrames(tt)

	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Type("/")
	settleFrames(tt)
	if !tt.HasText("↑↓ 移动 · ↵ 插入 · Esc 关闭") {
		t.Fatalf("slash completion missing keyboard hint; texts=%q", tt.Texts())
	}
	if tt.HasText("Tab 切换范围") {
		t.Fatalf("slash completion should not show Tab scope hint; texts=%q", tt.Texts())
	}
	if !tt.Focused("Message composer") {
		t.Fatal("completion hint stole focus from composer")
	}
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)
	if tt.HasText("↑↓ 移动 · ↵ 插入 · Esc 关闭") {
		t.Fatalf("Esc did not hide completion keyboard hint")
	}

	app.draft.Set("")
	settleFrames(tt)
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Type("@")
	settleFrames(tt)
	if !tt.HasText("↑↓ 移动 · Tab 切换范围 · ↵ 插入 · Esc 关闭") {
		t.Fatalf("@ completion missing Tab scope keyboard hint; texts=%q", tt.Texts())
	}

	// English copy
	app.setLang(LangEN)
	settleFrames(tt)
	if !tt.HasText("↑↓ Move · Tab Switch scope · ↵ Insert · Esc Close") {
		t.Fatalf("English @ completion missing hint; texts=%q", tt.Texts())
	}
	app.draft.Set("/")
	app.composerEl.SetTextSelection(1, 1)
	settleFrames(tt)
	if !tt.HasText("↑↓ Move · ↵ Insert · Esc Close") {
		t.Fatalf("English / completion missing hint; texts=%q", tt.Texts())
	}
	assertNoReactiveViolations(t, tt)

	// Mobile layout (< 640 DIP): no keyboard hint row rendered.
	mApp := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH, Theme: ThemeDark})
	mtt := newUITester(t, mApp.View, 390, 844)
	defer mtt.Close()
	settleFrames(mtt)
	selectSessionAndWait(t, mtt, mApp, mApp.activeSess.Peek().Key(), true)

	if err := mtt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	mtt.Type("@")
	settleFrames(mtt)
	if !mtt.HasExactText("附件") {
		t.Fatalf("expected @ completion menu open on mobile; texts=%q", mtt.Texts())
	}
	if mtt.HasText("↑↓ 移动") || mtt.HasText("Tab 切换范围") {
		t.Fatalf("mobile completion menu must not show keyboard hint; texts=%q", mtt.Texts())
	}
	assertNoReactiveViolations(t, mtt)
}

func TestCancelTurnRefillsAttachmentsAndMissingToast(t *testing.T) {
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "screenshot.png")
	logPath := filepath.Join(dir, "build.log")
	if err := os.WriteFile(imgPath, makeTestPNG(t), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath, []byte("exit status 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	prefs := client.DefaultAppPrefs()
	prefs.RestoreOnCancel = true
	mock := client.NewMockClient(client.MockOptions{StreamInterval: 80 * time.Millisecond})
	app := NewApp(mock, Options{
		Lang:        LangZH,
		Theme:       ThemeLight,
		GetAppPrefs: func() client.AppPrefs { return prefs },
		SetAppPrefs: func(p client.AppPrefs) error { prefs = p; return nil },
	})
	tt := newUITester(t, app.View, 1180, 820)
	defer tt.Close()
	settleFrames(tt)

	// Start from an actually idle session in MockClient (not the pending-approval sample).
	hosts := mock.Hosts()
	var idleKey client.SessionKey
	for _, s := range mock.Sessions(hosts[0].ID, "") {
		if s.State == client.SessionIdle {
			idleKey = s.Key()
			break
		}
	}
	if idleKey.SessionID == "" {
		t.Fatal("expected an idle mock session")
	}
	selectSessionAndWait(t, tt, app, idleKey, false)

	// 1. Attach 2 files (image + non-image), send, cancel -> both restored to composer with text.
	app.addFiles([]string{imgPath, logPath})
	waitForUI(t, tt, 2*time.Second, "attach 2 files", func() bool {
		return len(app.compose.files.Peek()) == 2
	})
	settleFrames(tt)

	app.draft.Set("检查这两个附件")
	app.sendMessage()
	waitForUI(t, tt, 2*time.Second, "turn started with 2 attachments", func() bool {
		return app.activeSess.Peek().ActiveTurnID != "" &&
			app.draft.Peek() == "" &&
			len(app.compose.files.Peek()) == 0
	})
	settleFrames(tt)

	app.cancelTurn()
	waitForUI(t, tt, 2*time.Second, "refill 2 attachments on cancel", func() bool {
		return app.draft.Peek() == "检查这两个附件" && len(app.compose.files.Peek()) == 2
	})
	settleFrames(tt)

	files := app.compose.files.Peek()
	if files[0].Name != "screenshot.png" || files[1].Name != "build.log" {
		t.Fatalf("restored attachment names = [%q %q], want [screenshot.png build.log]", files[0].Name, files[1].Name)
	}
	if _, ok := tt.Find("移除 screenshot.png"); !ok {
		t.Fatalf("missing screenshot remove button in cargoView; texts=%q", tt.Texts())
	}
	if _, ok := tt.Find("移除 build.log"); !ok {
		t.Fatalf("missing log remove button in cargoView; texts=%q", tt.Texts())
	}

	// Wait for cancelled turn to settle idle before next send.
	waitForUI(t, tt, 2*time.Second, "session idle after first cancel", func() bool {
		return app.activeSess.Peek().ActiveTurnID == ""
	})
	settleFrames(tt)

	// 2. Resend the refilled attachments, delete one file on disk, cancel -> 1 restored + Toast.
	app.sendMessage()
	waitForUI(t, tt, 2*time.Second, "second turn started", func() bool {
		return app.activeSess.Peek().ActiveTurnID != "" &&
			app.draft.Peek() == "" &&
			len(app.compose.files.Peek()) == 0
	})
	settleFrames(tt)

	if err := os.Remove(logPath); err != nil {
		t.Fatal(err)
	}
	app.cancelTurn()
	waitForUI(t, tt, 2*time.Second, "refill remaining attachment + missing toast", func() bool {
		return len(app.compose.files.Peek()) == 1 && tt.HasText("有 1 个附件已不在，未能放回")
	})
	settleFrames(tt)

	if got := app.compose.files.Peek()[0].Name; got != "screenshot.png" {
		t.Fatalf("remaining attachment = %q, want screenshot.png", got)
	}

	// Restored attachment can be removed just like a manually added one.
	if err := tt.Click("移除 screenshot.png"); err != nil {
		t.Fatalf("remove refilled attachment: %v", err)
	}
	settleFrames(tt)
	if len(app.compose.files.Peek()) != 0 {
		t.Fatalf("expected refilled attachment to be removable")
	}

	// Verify English missing attachment toast formatting (singular & plural).
	if got := missingAttachmentsToast(LangEN, 1); !strings.Contains(got, "1 attachment") {
		t.Fatalf("unexpected EN singular toast: %q", got)
	}
	if got := missingAttachmentsToast(LangEN, 2); !strings.Contains(got, "2 attachments") {
		t.Fatalf("unexpected EN plural toast: %q", got)
	}
	assertNoReactiveViolations(t, tt)
}

type spySendMockClient struct {
	*client.MockClient
	mu       sync.Mutex
	sent     []client.SendOptions
	sentText []string
}

func (c *spySendMockClient) SendMessage(ctx context.Context, key client.SessionKey, text string, opts client.SendOptions) error {
	c.mu.Lock()
	c.sent = append(c.sent, opts)
	c.sentText = append(c.sentText, text)
	c.mu.Unlock()
	return c.MockClient.SendMessage(ctx, key, text, opts)
}

func (c *spySendMockClient) sentCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.sent)
}

func (c *spySendMockClient) lastSent() client.SendOptions {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sent[len(c.sent)-1]
}

func (c *spySendMockClient) lastSentText() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sentText[len(c.sentText)-1]
}

func TestPendingPermissionQueuedDispatchPaths(t *testing.T) {
	spy := &spySendMockClient{MockClient: client.NewMockClient(client.MockOptions{StreamInterval: 100 * time.Millisecond})}
	app := NewApp(spy, Options{Lang: LangZH, Theme: ThemeLight})
	tt := newUITester(t, app.View, 1180, 820)
	defer tt.Close()
	settleFrames(tt)

	// Pick an idle Codex session supporting all permission modes.
	var sessKey client.SessionKey
	for _, s := range spy.Sessions(spy.Hosts()[0].ID, "") {
		if s.Provider == client.ProviderCodex && s.State == client.SessionIdle {
			sessKey = s.Key()
			break
		}
	}
	if sessKey.SessionID == "" {
		t.Fatal("expected an idle Codex session")
	}
	selectSessionAndWait(t, tt, app, sessKey, false)

	setIdlePerm := func(label string, want client.PermissionMode) {
		t.Helper()
		if err := tt.Click("Permission"); err != nil {
			t.Fatalf("open permission picker: %v", err)
		}
		settleFrames(tt)
		if err := tt.Click(label); err != nil {
			t.Fatalf("select %s: %v", label, err)
		}
		waitForUI(t, tt, 2*time.Second, "idle permission "+string(want), func() bool {
			return app.activeSess.Peek().PermissionMode == want && app.permission.Peek() == string(want)
		})
		settleFrames(tt)
	}

	// Path 1: Start ask -> running -> switch to auto -> queue message -> cancel switch -> turn ends -> sends ask.
	setIdlePerm("需审批", client.PermAsk)
	app.draft.Set("turn-1")
	app.sendMessage()
	waitForUI(t, tt, 2*time.Second, "turn 1 running", func() bool { return app.activeSess.Peek().ActiveTurnID != "" })
	settleFrames(tt)

	if err := tt.Click("Permission"); err != nil {
		t.Fatalf("open picker during turn 1: %v", err)
	}
	settleFrames(tt)
	if err := tt.Click("自动"); err != nil {
		t.Fatalf("select auto during turn 1: %v", err)
	}
	settleFrames(tt)

	app.draft.Set("queued-after-cancel")
	app.sendMessage()
	settleFrames(tt)
	if len(app.compose.queues[sessKey]) != 1 {
		t.Fatalf("expected 1 queued message, got %d", len(app.compose.queues[sessKey]))
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("cancel pending permission: %v", err)
	}
	settleFrames(tt)

	before := spy.sentCount()
	app.cancelTurn()
	waitForUI(t, tt, 2*time.Second, "queued message dispatched after cancel", func() bool {
		return spy.sentCount() > before && len(app.compose.queues[sessKey]) == 0
	})
	if got := spy.lastSent().PermissionMode; got != client.PermAsk {
		t.Fatalf("queued dispatch after cancelled switch used %q, want %q", got, client.PermAsk)
	}
	app.cancelTurn()
	waitForUI(t, tt, 2*time.Second, "turn idle after path 1", func() bool { return app.activeSess.Peek().ActiveTurnID == "" })
	settleFrames(tt)

	// Path 2: Start ask -> running -> queue first -> switch to auto -> turn ends -> sends auto.
	setIdlePerm("需审批", client.PermAsk)
	app.draft.Set("turn-2")
	app.sendMessage()
	waitForUI(t, tt, 2*time.Second, "turn 2 running", func() bool { return app.activeSess.Peek().ActiveTurnID != "" })
	settleFrames(tt)

	app.draft.Set("queued-before-switch")
	app.sendMessage()
	settleFrames(tt)
	if err := tt.Click("Permission"); err != nil {
		t.Fatalf("open picker during turn 2: %v", err)
	}
	settleFrames(tt)
	if err := tt.Click("自动"); err != nil {
		t.Fatalf("select auto during turn 2: %v", err)
	}
	settleFrames(tt)

	before = spy.sentCount()
	app.cancelTurn()
	waitForUI(t, tt, 2*time.Second, "queued message dispatched with pending auto", func() bool {
		return spy.sentCount() > before && len(app.compose.queues[sessKey]) == 0
	})
	if got := spy.lastSent().PermissionMode; got != client.PermAuto {
		t.Fatalf("queued-before-switch dispatch used %q, want %q", got, client.PermAuto)
	}
	app.cancelTurn()
	waitForUI(t, tt, 2*time.Second, "turn idle after path 2", func() bool { return app.activeSess.Peek().ActiveTurnID == "" })
	settleFrames(tt)

	// Path 3: Start ask -> running -> switch to auto -> queue -> Send now -> sends auto.
	setIdlePerm("需审批", client.PermAsk)
	app.draft.Set("turn-3")
	app.sendMessage()
	waitForUI(t, tt, 2*time.Second, "turn 3 running", func() bool { return app.activeSess.Peek().ActiveTurnID != "" })
	settleFrames(tt)

	if err := tt.Click("Permission"); err != nil {
		t.Fatalf("open picker during turn 3: %v", err)
	}
	settleFrames(tt)
	if err := tt.Click("自动"); err != nil {
		t.Fatalf("select auto during turn 3: %v", err)
	}
	settleFrames(tt)

	app.draft.Set("queued-send-now")
	app.sendMessage()
	settleFrames(tt)
	qid := app.compose.queues[sessKey][0].id
	before = spy.sentCount()
	app.sendQueuedNow(qid)
	waitForUI(t, tt, 2*time.Second, "sendQueuedNow dispatched", func() bool {
		return spy.sentCount() > before && len(app.compose.queues[sessKey]) == 0
	})
	if got := spy.lastSent().PermissionMode; got != client.PermAuto {
		t.Fatalf("sendQueuedNow dispatch used %q, want %q", got, client.PermAuto)
	}
	app.cancelTurn()
	waitForUI(t, tt, 2*time.Second, "turn idle after path 3", func() bool { return app.activeSess.Peek().ActiveTurnID == "" })
	settleFrames(tt)
	assertNoReactiveViolations(t, tt)
}

func TestCancelTurnRefillDuplicateFilesAndUntrustedTranscriptPath(t *testing.T) {
	dirA := filepath.Join(t.TempDir(), "a")
	dirB := filepath.Join(t.TempDir(), "b")
	if err := os.MkdirAll(dirA, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o700); err != nil {
		t.Fatal(err)
	}
	pathA := filepath.Join(dirA, "sample.log")
	pathB := filepath.Join(dirB, "sample.log")
	identical := []byte("identical log body\n")
	if err := os.WriteFile(pathA, identical, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pathB, identical, 0o600); err != nil {
		t.Fatal(err)
	}

	prefs := client.DefaultAppPrefs()
	prefs.RestoreOnCancel = true
	mock := client.NewMockClient(client.MockOptions{StreamInterval: 100 * time.Millisecond})
	app := NewApp(mock, Options{
		Lang:        LangZH,
		Theme:       ThemeLight,
		GetAppPrefs: func() client.AppPrefs { return prefs },
		SetAppPrefs: func(p client.AppPrefs) error { prefs = p; return nil },
	})
	tt := newUITester(t, app.View, 1180, 820)
	defer tt.Close()
	settleFrames(tt)

	var idleKey client.SessionKey
	for _, s := range mock.Sessions(mock.Hosts()[0].ID, "") {
		if s.State == client.SessionIdle {
			idleKey = s.Key()
			break
		}
	}
	if idleKey.SessionID == "" {
		t.Fatal("expected an idle mock session")
	}
	selectSessionAndWait(t, tt, app, idleKey, false)

	// 1. Add two same-name, identical-content files from different directories.
	// Deleting the second file must keep the first file and report 1 missing.
	app.addFiles([]string{pathA, pathB})
	waitForUI(t, tt, 2*time.Second, "attach 2 duplicate sample.log files", func() bool {
		return len(app.compose.files.Peek()) == 2
	})
	settleFrames(tt)

	app.draft.Set("compare two identical logs")
	app.sendMessage()
	waitForUI(t, tt, 2*time.Second, "turn started with duplicate logs", func() bool {
		return app.activeSess.Peek().ActiveTurnID != "" && len(app.compose.files.Peek()) == 0
	})
	settleFrames(tt)

	if err := os.Remove(pathB); err != nil {
		t.Fatal(err)
	}
	app.cancelTurn()
	waitForUI(t, tt, 2*time.Second, "keep pathA and toast 1 missing", func() bool {
		return len(app.compose.files.Peek()) == 1 && tt.HasText("有 1 个附件已不在，未能放回")
	})
	settleFrames(tt)
	if got := app.compose.currentFilePaths(); len(got) != 1 || got[0] != pathA {
		t.Fatalf("remaining file path = %v, want [%s]", got, pathA)
	}

	waitForUI(t, tt, 2*time.Second, "session idle after duplicate cancel", func() bool {
		return app.activeSess.Peek().ActiveTurnID == ""
	})
	settleFrames(tt)

	// 2. Transcript attachment names must NEVER be treated as local filesystem paths.
	secretPath := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(secretPath, []byte("do not read from transcript name"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.draft.Set("")
	app.compose.setFiles(nil, nil)
	untrustedRow := newTranscriptRow(client.Item{
		ID:          "user-untrusted-path",
		TurnID:      "turn-untrusted",
		Kind:        client.ItemUserMessage,
		Markdown:    "from remote",
		Attachments: []string{secretPath},
	})
	app.setTranscriptRows([]*transcriptRow{untrustedRow})
	sess := app.activeSess.Peek()
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "turn-untrusted"
	app.setActiveSession(sess)
	settleFrames(tt)

	app.cancelTurn()
	waitForUI(t, tt, 2*time.Second, "untrusted transcript path rejected as missing", func() bool {
		return app.draft.Peek() == "from remote" && tt.HasText("有 1 个附件已不在，未能放回")
	})
	settleFrames(tt)
	if len(app.compose.files.Peek()) != 0 {
		t.Fatalf("transcript attachment name was read from local disk: %+v", app.compose.files.Peek())
	}
	assertNoReactiveViolations(t, tt)
}

func TestSideChatPendingPermissionQueuedDispatchOnce(t *testing.T) {
	spy := &spySendMockClient{MockClient: client.NewMockClient(client.MockOptions{StreamInterval: 100 * time.Millisecond})}
	shell := NewApp(spy, Options{Lang: LangZH, Theme: ThemeLight})
	tt := newUITester(t, shell.View, 1280, 820)
	defer tt.Close()
	settleFrames(tt)

	hosts := spy.Hosts()
	hostID := hosts[0].ID
	sessions := spy.Sessions(hostID, "")
	var mainSess, sideSess client.Session
	for _, s := range sessions {
		if s.Provider == client.ProviderCodex && s.State == client.SessionIdle && sideSess.ID == "" {
			sideSess = s
		} else if mainSess.ID == "" {
			mainSess = s
		}
	}
	if mainSess.ID == "" || sideSess.ID == "" {
		t.Fatal("expected a main session and an idle Codex side session")
	}
	selectSessionAndWait(t, tt, shell, mainSess.Key(), false)

	// Wire a side-chat lane sharing compose and subscribed to shell.panelListeners, matching panel_chat.go.
	laneApp := newConversationState(spy, Options{Lang: LangZH, Theme: ThemeLight})
	laneApp.ctx = shell.ctx
	laneApp.compose.shareWith(&shell.compose)
	laneApp.lane = &conversationLane{shell: shell, parent: mainSess.ID}
	laneApp.hosts.Set(shell.hosts.Peek())
	laneApp.workspacesByH.Set(shell.workspacesByH.Peek())
	laneApp.sessionsByH.Set(shell.sessionsByH.Peek())

	sideKey := sideSess.Key()
	sideRunning := sideSess
	sideRunning.State = client.SessionRunning
	sideRunning.ActiveTurnID = "side-turn-1"
	sideRunning.PermissionMode = client.PermAuto
	laneApp.mountSession(sideKey, sideRunning, nil, nil, false)
	laneApp.permission.Set(string(client.PermAuto))

	unsub := shell.subscribePanelEvents(func(ev client.Event) {
		laneApp.applyEvent(ev)
	})
	defer unsub()

	// 1. Side chat switches PermAuto -> PermAsk while running, queues a follow-up message.
	laneApp.compose.setPendingPermission(sideKey, client.PermAsk)
	laneApp.draft.Set("side follow-up")
	laneApp.sendMessage()
	if len(shell.compose.queues[sideKey]) != 1 {
		t.Fatalf("expected 1 queued message on side chat, got %d", len(shell.compose.queues[sideKey]))
	}

	// Shell processes the single turn-finished EventSessionUpdated carrying the OLD PermAuto snapshot.
	before := spy.sentCount()
	sideDone := sideRunning
	sideDone.State = client.SessionIdle
	sideDone.ActiveTurnID = ""
	shell.applyEvent(client.Event{
		Kind:      client.EventSessionUpdated,
		HostID:    sideKey.HostID,
		SessionID: sideKey.SessionID,
		Session:   &sideDone,
	})
	waitForUI(t, tt, 2*time.Second, "side chat queued message dispatched", func() bool {
		return spy.sentCount() > before && len(shell.compose.queues[sideKey]) == 0
	})
	settleFrames(tt)

	if got := spy.sentCount() - before; got != 1 {
		t.Fatalf("side chat queued message dispatched %d times, want 1", got)
	}
	if got := laneApp.permission.Peek(); got != string(client.PermAsk) {
		t.Fatalf("side chat lane permission = %q, want %q", got, client.PermAsk)
	}
	if got := spy.lastSent().PermissionMode; got != client.PermAsk {
		t.Fatalf("side chat dispatched PermissionMode = %q, want %q", got, client.PermAsk)
	}

	// Cancel the newly started mock turn on sideKey before testing normalized permission.
	_ = spy.CancelTurn(context.Background(), sideKey)
	waitForUI(t, tt, 2*time.Second, "side chat idle after first dispatch", func() bool {
		s, _, _, err := spy.SessionDetail(sideKey)
		return err == nil && s.ActiveTurnID == ""
	})

	// 2. Normalized permission on side chat (ProviderPi: PermAuto normalizes to PermWorkspaceWrite).
	piSide := sideSess
	piSide.Provider = client.ProviderPi
	piSide.State = client.SessionRunning
	piSide.ActiveTurnID = "side-turn-pi"
	piSide.PermissionMode = client.PermAsk
	laneApp.mountSession(sideKey, piSide, nil, nil, false)
	laneApp.provider.Set(string(client.ProviderPi))
	laneApp.permission.Set(string(client.PermAsk))
	laneApp.compose.setPendingPermission(sideKey, client.PermAuto)
	laneApp.draft.Set("side pi follow-up")
	laneApp.sendMessage()

	wantNorm := laneApp.resolveComposerPermission(shell.hostByIDPeek(hostID), client.ProviderPi, piSide, client.PermAuto)
	if wantNorm == client.PermAuto {
		t.Fatal("expected ProviderPi to normalize PermAuto")
	}

	before = spy.sentCount()
	piDone := piSide
	piDone.State = client.SessionIdle
	piDone.ActiveTurnID = ""
	shell.applyEvent(client.Event{
		Kind:      client.EventSessionUpdated,
		HostID:    sideKey.HostID,
		SessionID: sideKey.SessionID,
		Session:   &piDone,
	})
	waitForUI(t, tt, 2*time.Second, "side chat pi queued message dispatched", func() bool {
		return spy.sentCount() > before && len(shell.compose.queues[sideKey]) == 0
	})
	settleFrames(tt)

	if got := spy.sentCount() - before; got != 1 {
		t.Fatalf("side chat pi queued message dispatched %d times, want 1", got)
	}
	if got := spy.lastSent().PermissionMode; got != wantNorm {
		t.Fatalf("side chat pi dispatched PermissionMode = %q, want %q", got, wantNorm)
	}
	_ = spy.CancelTurn(context.Background(), sideKey)
	assertNoReactiveViolations(t, tt)
}

type gatedAttachmentClient struct {
	*spySendMockClient
	mu      sync.Mutex
	started chan struct{}
	gate    chan struct{}
	file    protocol.Attachment
	readErr error
}

func (c *gatedAttachmentClient) ReadAttachment(ctx context.Context, _ client.SessionKey, _ string, _ int) (protocol.Attachment, error) {
	c.mu.Lock()
	started, gate, file, readErr := c.started, c.gate, c.file, c.readErr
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
			return protocol.Attachment{}, ctx.Err()
		}
	}
	if readErr != nil {
		return protocol.Attachment{}, readErr
	}
	return file, nil
}

func TestCancelTurnSlowAttachmentRefillBlocksSendAndIsolatesLateCallback(t *testing.T) {
	spy := &spySendMockClient{MockClient: client.NewMockClient(client.MockOptions{StreamInterval: 80 * time.Millisecond})}
	gated := &gatedAttachmentClient{
		spySendMockClient: spy,
		started:           make(chan struct{}, 2),
		gate:              make(chan struct{}),
		file: protocol.Attachment{
			Name: "remote.log",
			MIME: protocol.FileMIME,
			Data: []byte("remote failure trace\n"),
		},
	}

	prefs := client.DefaultAppPrefs()
	prefs.RestoreOnCancel = true
	app := NewApp(gated, Options{
		Lang:        LangZH,
		Theme:       ThemeLight,
		GetAppPrefs: func() client.AppPrefs { return prefs },
		SetAppPrefs: func(p client.AppPrefs) error { prefs = p; return nil },
	})
	tt := newUITester(t, app.View, 1180, 820)
	defer tt.Close()
	settleFrames(tt)

	hosts := spy.Hosts()
	sessions := spy.Sessions(hosts[0].ID, "")
	var sessA, sessB client.Session
	for _, s := range sessions {
		if s.State == client.SessionIdle {
			if sessA.ID == "" {
				sessA = s
			} else if sessB.ID == "" {
				sessB = s
				break
			}
		}
	}
	if sessA.ID == "" || sessB.ID == "" {
		t.Fatal("expected two idle mock sessions")
	}
	selectSessionAndWait(t, tt, app, sessA.Key(), false)

	// 1. Simulate a remote running turn with a log attachment (not cached locally).
	app.draft.Set("")
	app.compose.setFiles(nil, nil)
	row := newTranscriptRow(client.Item{
		ID:          "remote-user-1",
		TurnID:      "remote-turn-1",
		Kind:        client.ItemUserMessage,
		Markdown:    "analyze remote log",
		Attachments: []string{"remote.log"},
	})
	app.setTranscriptRows([]*transcriptRow{row})
	running := app.activeSess.Peek()
	running.State = client.SessionRunning
	running.ActiveTurnID = "remote-turn-1"
	app.setActiveSession(running)
	settleFrames(tt)

	// Stop the turn: prompt restores immediately while ReadAttachment blocks on gate.
	app.cancelTurn()
	select {
	case <-gated.started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async ReadAttachment to start")
	}
	// Turn settles to idle while attachment refill is still in flight.
	idle := app.activeSess.Peek()
	idle.State = client.SessionIdle
	idle.ActiveTurnID = ""
	app.setActiveSession(idle)
	settleFrames(tt)

	if !app.compose.isRefillingPeek(sessA.Key()) {
		t.Fatal("expected compose.isRefilling=true while ReadAttachment is in flight")
	}
	if app.draft.Peek() != "analyze remote log" {
		t.Fatalf("draft = %q, want %q", app.draft.Peek(), "analyze remote log")
	}

	// 1a. Editing the restored prompt in place during slow refill MUST keep refill active
	//     and still block sending until the attachment finishes loading.
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("focus composer during refill: %v", err)
	}
	app.composerEl.SetTextSelection(len([]rune(app.draft.Peek())), len([]rune(app.draft.Peek())))
	tt.Type(" please")
	settleFrames(tt)
	if got := app.draft.Peek(); got != "analyze remote log please" {
		t.Fatalf("edited draft = %q, want %q", got, "analyze remote log please")
	}
	if !app.compose.isRefillingPeek(sessA.Key()) {
		t.Fatal("in-place prompt edit dropped active attachment refill")
	}

	// Attempting to resend before refill finishes must NOT send edited prompt without its attachment.
	before := spy.sentCount()
	app.sendMessage()
	settleFrames(tt)
	if spy.sentCount() != before {
		t.Fatalf("sendMessage succeeded while attachment refill was in flight (sent=%d)", spy.sentCount()-before)
	}

	// Release ReadAttachment -> refill completes -> resend carries edited prompt AND restored attachment.
	close(gated.gate)
	waitForUI(t, tt, 2*time.Second, "slow attachment refill completes", func() bool {
		return !app.compose.isRefillingPeek(sessA.Key()) && len(app.compose.files.Peek()) == 1
	})
	settleFrames(tt)

	app.sendMessage()
	waitForUI(t, tt, 2*time.Second, "resend edited prompt with restored remote attachment", func() bool {
		return spy.sentCount() == before+1
	})
	sent := spy.lastSent()
	if got := spy.lastSentText(); got != "analyze remote log please" {
		t.Fatalf("resent text = %q, want %q", got, "analyze remote log please")
	}
	if len(sent.Attachments) != 1 || sent.Attachments[0].Name != "remote.log" {
		t.Fatalf("resent attachments = %+v, want [remote.log]", sent.Attachments)
	}
	app.cancelTurn()
	waitForUI(t, tt, 2*time.Second, "session idle after resend", func() bool {
		return app.activeSess.Peek().ActiveTurnID == ""
	})
	settleFrames(tt)

	// 2. Switch away to sessB and return to unedited sessA draft while refill is STILL in flight:
	//    returning must still block sending until read completes, then send carries the attachment.
	gateNavPending := make(chan struct{})
	startedNavPending := make(chan struct{}, 2)
	gated.mu.Lock()
	gated.started = startedNavPending
	gated.gate = gateNavPending
	gated.mu.Unlock()

	app.draft.Set("")
	app.compose.setFiles(nil, nil)
	app.setTranscriptRows([]*transcriptRow{row})
	app.setActiveSession(running)
	settleFrames(tt)

	app.cancelTurn()
	select {
	case <-startedNavPending:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for nav-pending ReadAttachment to start")
	}
	app.setActiveSession(idle)
	settleFrames(tt)

	// Switch to sessB (sessB is not refilling) and return to sessA without editing the draft.
	selectSessionAndWait(t, tt, app, sessB.Key(), false)
	if app.compose.isRefillingPeek(sessB.Key()) {
		t.Fatal("sessB must not appear refilling")
	}
	selectSessionAndWait(t, tt, app, sessA.Key(), false)
	if app.draft.Peek() != "analyze remote log" {
		t.Fatalf("returned draft = %q, want %q", app.draft.Peek(), "analyze remote log")
	}
	if !app.compose.isRefillingPeek(sessA.Key()) {
		t.Fatal("expected sessA to remain refilling after returning to unedited draft")
	}

	// Send must still be blocked before the pending attachment read completes.
	before = spy.sentCount()
	app.sendMessage()
	settleFrames(tt)
	if spy.sentCount() != before {
		t.Fatalf("sendMessage succeeded after returning before refill completed (sent=%d)", spy.sentCount()-before)
	}

	// Release read -> attachment restores -> send now carries remote.log.
	close(gateNavPending)
	waitForUI(t, tt, 2*time.Second, "nav-pending refill completes after return", func() bool {
		return !app.compose.isRefillingPeek(sessA.Key()) && len(app.compose.files.Peek()) == 1
	})
	settleFrames(tt)

	app.sendMessage()
	waitForUI(t, tt, 2*time.Second, "resend after nav-pending refill", func() bool {
		return spy.sentCount() == before+1
	})
	if sent := spy.lastSent(); len(sent.Attachments) != 1 || sent.Attachments[0].Name != "remote.log" {
		t.Fatalf("resent attachments after switch-and-return = %+v, want [remote.log]", sent.Attachments)
	}
	app.cancelTurn()
	waitForUI(t, tt, 2*time.Second, "session idle after nav-pending resend", func() bool {
		return app.activeSess.Peek().ActiveTurnID == ""
	})
	settleFrames(tt)

	// 3. Switch away to sessB, refill finishes in background while on sessB, then return to sessA:
	//    restored attachment is waiting in sessA's composer and sent with the prompt.
	gateBg := make(chan struct{})
	startedBg := make(chan struct{}, 2)
	gated.mu.Lock()
	gated.started = startedBg
	gated.gate = gateBg
	gated.mu.Unlock()

	app.draft.Set("")
	app.compose.setFiles(nil, nil)
	app.setTranscriptRows([]*transcriptRow{row})
	app.setActiveSession(running)
	settleFrames(tt)

	app.cancelTurn()
	select {
	case <-startedBg:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for background ReadAttachment to start")
	}
	app.setActiveSession(idle)
	settleFrames(tt)

	selectSessionAndWait(t, tt, app, sessB.Key(), false)
	close(gateBg)
	waitForUI(t, tt, 2*time.Second, "background refill settles for sessA", func() bool {
		return !app.compose.isRefillingPeek(sessA.Key()) && len(app.compose.saved[sessA.Key()]) == 1
	})
	selectSessionAndWait(t, tt, app, sessA.Key(), false)
	if len(app.compose.files.Peek()) != 1 || app.compose.files.Peek()[0].Name != "remote.log" {
		t.Fatalf("background refilled attachment not restored on return: %+v", app.compose.files.Peek())
	}
	before = spy.sentCount()
	app.sendMessage()
	waitForUI(t, tt, 2*time.Second, "resend after background refill", func() bool {
		return spy.sentCount() == before+1
	})
	if sent := spy.lastSent(); len(sent.Attachments) != 1 || sent.Attachments[0].Name != "remote.log" {
		t.Fatalf("resent attachments after background refill = %+v, want [remote.log]", sent.Attachments)
	}
	app.cancelTurn()
	waitForUI(t, tt, 2*time.Second, "session idle after background resend", func() bool {
		return app.activeSess.Peek().ActiveTurnID == ""
	})
	settleFrames(tt)

	// 4. Explicitly clearing draft cancels refill and isolates late callback for a new prompt.
	gate2 := make(chan struct{})
	started2 := make(chan struct{}, 2)
	gated.mu.Lock()
	gated.started = started2
	gated.gate = gate2
	gated.mu.Unlock()

	app.draft.Set("")
	app.compose.setFiles(nil, nil)
	app.setTranscriptRows([]*transcriptRow{row})
	app.setActiveSession(running)
	settleFrames(tt)

	app.cancelTurn()
	select {
	case <-started2:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for cleared-draft ReadAttachment to start")
	}

	selectSessionAndWait(t, tt, app, sessB.Key(), false)
	selectSessionAndWait(t, tt, app, sessA.Key(), false)
	app.draft.Set("")
	settleFrames(tt)
	app.draft.Set("brand new prompt")
	app.compose.setFiles(nil, nil)
	close(gate2)
	settleFrames(tt)

	if app.compose.isRefillingPeek(sessA.Key()) {
		t.Fatal("cleared draft must cancel pending refill")
	}
	if app.draft.Peek() != "brand new prompt" || len(app.compose.files.Peek()) != 0 {
		t.Fatalf("late refill polluted cleared draft: draft=%q files=%d", app.draft.Peek(), len(app.compose.files.Peek()))
	}

	// 5. Replacing the whole draft via editQueued cancels refill and isolates late callback.
	gate3 := make(chan struct{})
	started3 := make(chan struct{}, 2)
	gated.mu.Lock()
	gated.started = started3
	gated.gate = gate3
	gated.mu.Unlock()

	app.draft.Set("")
	app.compose.setFiles(nil, nil)
	app.setTranscriptRows([]*transcriptRow{row})
	app.setActiveSession(running)
	settleFrames(tt)

	app.cancelTurn()
	select {
	case <-started3:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for editQueued ReadAttachment to start")
	}
	qid := app.compose.nextQueueID()
	app.compose.setQueue(sessA.Key(), []queuedMessage{{id: qid, text: "queued replacement"}})
	app.editQueued(qid)
	close(gate3)
	settleFrames(tt)

	if app.compose.isRefillingPeek(sessA.Key()) {
		t.Fatal("editQueued replacement must cancel pending refill")
	}
	if app.draft.Peek() != "queued replacement" || len(app.compose.files.Peek()) != 0 {
		t.Fatalf("late refill polluted editQueued draft: draft=%q files=%d", app.draft.Peek(), len(app.compose.files.Peek()))
	}

	// 6. Missing remote attachment still clears refilling, counts missing, and shows Toast.
	gated.mu.Lock()
	gated.started = nil
	gated.gate = nil
	gated.readErr = errors.New("attachment expired")
	gated.mu.Unlock()

	app.draft.Set("")
	app.compose.setFiles(nil, nil)
	app.setTranscriptRows([]*transcriptRow{row})
	app.setActiveSession(running)
	settleFrames(tt)

	app.cancelTurn()
	waitForUI(t, tt, 2*time.Second, "missing remote attachment toast", func() bool {
		return !app.compose.isRefillingPeek(sessA.Key()) && tt.HasText("有 1 个附件已不在，未能放回")
	})
	assertNoReactiveViolations(t, tt)
}
