package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/engine"
	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/transport"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

type uiFakeAdapter struct {
	provider protocol.Provider
	onPrompt func(s *uiFakeSession, text string)
	// onInput sees the whole prompt instead of onPrompt; the session carries the
	// engine's delegation tools when the conversation may delegate.
	onInput func(ctx context.Context, s *uiFakeSession, input harness.PromptInput)
}

func (a *uiFakeAdapter) Provider() protocol.Provider { return a.provider }

func (a *uiFakeAdapter) Capabilities() protocol.Capabilities {
	return protocol.Capabilities{
		PermissionModes: []protocol.PermissionMode{protocol.PermReadOnly, protocol.PermAsk, protocol.PermWorkspaceWrite},
		Provider:        a.provider,
		Available:       true,
		Resume:          true,
		Cancel:          true,
		Approvals:       true,
		Streaming:       true,
		ModelCatalog:    []protocol.ModelInfo{{ID: "gpt-5.4"}},
	}
}

func (a *uiFakeAdapter) Start(_ context.Context, opts harness.StartOptions) (harness.Session, error) {
	return &uiFakeSession{
		adapter:    a,
		delegation: opts.Delegation,
		events:     make(chan harness.Event, 32),
		approval:   make(chan bool, 4),
	}, nil
}

func (a *uiFakeAdapter) Resume(ctx context.Context, opts harness.ResumeOptions) (harness.Session, error) {
	return a.Start(ctx, opts.StartOptions)
}

type uiFakeSession struct {
	adapter    *uiFakeAdapter
	delegation *harness.DelegationTools
	events     chan harness.Event
	approval   chan bool
	closeMu    sync.Mutex
	closed     bool
}

func (s *uiFakeSession) ProviderSessionID() string { return "ui-fake-thread" }
func (s *uiFakeSession) Prompt(ctx context.Context, input harness.PromptInput) error {
	if s.adapter.onInput != nil {
		go s.adapter.onInput(ctx, s, input)
		return nil
	}
	if s.adapter.onPrompt != nil {
		go s.adapter.onPrompt(s, input.Text)
	}
	return nil
}
func (s *uiFakeSession) Cancel(_ context.Context) error { s.approval <- false; return nil }
func (s *uiFakeSession) RespondApproval(_ context.Context, _ string, approve bool) error {
	s.approval <- approve
	return nil
}
func (s *uiFakeSession) Events() <-chan harness.Event { return s.events }

// emit sends while the session is open. A prompt goroutine can still be emitting when the
// engine closes the session, as real processes are still writing when they are torn down;
// its remaining events are dropped instead of panicking on the closed channel.
func (s *uiFakeSession) emit(ev harness.Event) {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	if !s.closed {
		s.events <- ev
	}
}
func (s *uiFakeSession) Close() error {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	if !s.closed {
		s.closed = true
		close(s.events)
	}
	return nil
}

func waitForUI(t *testing.T, tt *myui.Tester, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		tt.Frame()
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s; texts=%q", desc, tt.Texts())
}

func TestDesktopUIWithRealEngineFlowPaginationAndReopen(t *testing.T) {
	ad := &uiFakeAdapter{
		provider: protocol.ProviderCodex,
		onPrompt: func(s *uiFakeSession, text string) {
			s.emit(harness.Event{
				Kind: harness.EventToolStarted,
				Tool: &harness.ToolInfo{
					ToolCallID: "t1",
					Name:       "Run",
					Summary:    "go test ./internal/client",
					Command:    "go test ./internal/client",
					Status:     "running",
				},
			})
			s.emit(harness.Event{
				Kind: harness.EventApprovalRequested,
				Approval: &harness.ApprovalRequest{
					CorrelationID: "c1",
					ToolName:      "Run",
					Command:       "go test ./internal/client",
					Reason:        "Run real engine tests",
					Risk:          "high",
				},
			})
			ok := <-s.approval
			if !ok {
				s.emit(harness.Event{Kind: harness.EventTurnCancelled})
				return
			}
			s.emit(harness.Event{
				Kind: harness.EventToolCompleted,
				Tool: &harness.ToolInfo{
					ToolCallID: "t1",
					Name:       "Run",
					Summary:    "go test ./internal/client",
					Command:    "go test ./internal/client",
					Output:     "ok github.com/XGrin/Shoal/internal/client",
					Status:     "completed",
				},
			})
			addedLines := 0
			s.emit(harness.Event{
				Kind: harness.EventToolCompleted,
				Tool: &harness.ToolInfo{
					ToolCallID: "write",
					Name:       "Edit",
					Title:      "write",
					FilePath:   "empty.txt",
					Summary:    "empty.txt",
					Status:     "completed",
					AddedLines: &addedLines,
				},
			})
			s.emit(harness.Event{Kind: harness.EventMessageDelta, ItemID: "a1", Text: "实时流式回复："})
			s.emit(harness.Event{Kind: harness.EventMessageDelta, ItemID: "a1", Text: "实时流式回复：全部通过"})
			s.emit(harness.Event{Kind: harness.EventMessageCompleted, ItemID: "a1", Text: "实时流式回复：全部通过"})
			s.emit(harness.Event{Kind: harness.EventTurnCompleted})
		},
	}

	eng, err := engine.Open(engine.Config{
		DataDir:  t.TempDir(),
		Adapters: []harness.Adapter{ad},
	})
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer eng.Close()

	tok, _ := transport.GenerateToken()
	ts := transport.NewTokenStore()
	ts.AddHash("desktop-ui-test", "desktop-ui-test", transport.HashToken(tok))
	srv := transport.NewServer(eng, ts, transport.ServerOptions{LoopbackOnly: true})
	wsURL, err := srv.Start("127.0.0.1:0")
	if err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Close(ctx)
		cancel()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ec1 := client.NewEngineClient(client.EngineClientOptions{PageSize: 20, DeltaCoalesce: -1})
	ec1.AddHost(client.HostConfig{
		ID:    "local",
		Name:  "Local · Test",
		Kind:  client.HostLocal,
		URL:   wsURL,
		Token: tok,
	})
	if err := ec1.ConnectHost(ctx, "local"); err != nil {
		t.Fatalf("ConnectHost ec1: %v", err)
	}

	projDir := t.TempDir()
	pictureDir := t.TempDir()
	app1 := NewApp(ec1, Options{PictureStore: client.NewPictureStore(pictureDir),
		Theme: ThemeDark,
		Lang:  LangZH,
		PickDirectory: func() (string, error) {
			return projDir, nil
		},
	})
	tt1 := newUITester(t, app1.View, 1280, 800)
	defer tt1.Close()
	tt1.Frame()

	// Fresh Engine starts with zero workspaces and prompts user cleanly to add one (no competing composer).
	if !tt1.HasText("添加项目以开始使用") {
		t.Fatalf("expected empty workspace onboarding state; texts=%q", tt1.Texts())
	}

	// Click "添加项目": opens Zeron-style in-app Project Picker palette, navigate to projDir and add it.
	if err := tt1.Click("添加项目"); err != nil {
		t.Fatalf("click AddProject: %v", err)
	}
	tt1.Frame()
	if !app1.paletteOpen.Peek() || app1.paletteMode.Peek() != 1 {
		t.Fatalf("expected in-app project picker palette to open")
	}
	settleFrames(tt1)
	if !tt1.HasText("个人文件夹") {
		tt1.Key(0, myui.KeyEnter)
		settleFrames(tt1)
	}
	tt1.Type(projDir)
	tt1.Frame()
	tt1.Key(0, myui.KeyEnter)
	waitForUI(t, tt1, 4*time.Second, "open absolute path", func() bool { return tt1.HasText("添加此文件夹") })
	if err := tt1.Click("添加此文件夹"); err != nil {
		t.Fatalf("add current folder: %v", err)
	}
	waitForUI(t, tt1, 4*time.Second, "workspace added & draft composer ready without empty session", func() bool {
		_, ready := tt1.Find("Message composer")
		return len(ec1.Workspaces("local")) == 1 && ready
	})
	// Adding a project MUST NOT prematurely persist an empty session in SQLite.
	if got := len(ec1.Sessions("local", "")); got != 0 {
		t.Fatalf("expected 0 persisted sessions before first message, got %d", got)
	}

	// Send real prompt through draft composer -> lazily creates Engine session & runs turn.
	if err := tt1.Focus("Message composer"); err != nil {
		t.Fatalf("focus composer: %v", err)
	}
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 8, 6))); err != nil {
		t.Fatal(err)
	}
	if !app1.attach(protocol.Attachment{Name: "preview.png", Data: picture.Bytes(), MIME: "image/png"}) {
		t.Fatal("attach")
	}
	tt1.Type("运行客户端测试")
	tt1.Frame()
	if err := tt1.Click("发送"); err != nil {
		t.Fatalf("click Send: %v", err)
	}

	// Wait for structured high-risk approval dock to appear from real Engine event stream.
	waitForUI(t, tt1, 4*time.Second, "real approval dock", func() bool {
		sess := app1.activeSess.Peek()
		return sess.State == client.SessionWaitingApproval && sess.ActiveTurnID != "" &&
			tt1.HasText("请求运行命令") && tt1.HasText("破坏性 · 不可批量放行") && tt1.HasText("Run go test ./internal/client")
	})

	waitForUI(t, tt1, time.Second, "sent image tile", func() bool {
		_, ok := tt1.Find("preview.png")
		return ok && tt1.HasText("运行客户端测试") && !tt1.HasText("📎 preview.png")
	})
	if err := tt1.Click("preview.png"); err != nil {
		t.Fatal(err)
	}
	tt1.Key(0, myui.KeyEscape)
	tt1.Advance(350 * time.Millisecond)
	settleFrames(tt1)
	// Approve and verify streaming assistant reply + live tool completion output.
	if err := tt1.Click("允许一次"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt1)
	if err := tt1.Click("确认允许一次"); err != nil {
		t.Fatalf("click approve: %v", err)
	}
	waitForUI(t, tt1, 4*time.Second, "assistant completion", func() bool {
		return tt1.HasText("实时流式回复：全部通过") && app1.activeSess.Peek().State == client.SessionIdle
	})

	// Expand the completed tool row and confirm live output updated reactively.
	if err := tt1.Click("运行了 1 条命令 · 编辑了 1 个文件 · 1 条已处理审批"); err != nil {
		t.Fatal(err)
	}
	tt1.Advance(activityFoldTime)
	settleFrames(tt1)
	if err := tt1.Click("Run go test ./internal/client"); err != nil {
		t.Fatalf("expand tool row: %v", err)
	}
	tt1.Frame()
	if !tt1.HasText("ok github.com/XGrin/Shoal/internal/client") {
		t.Fatalf("expected live updated tool output; texts=%q", tt1.Texts())
	}
	if err := tt1.Click("复制命令"); err != nil {
		t.Fatal(err)
	}
	if got := tt1.Clipboard(); got != "go test ./internal/client" {
		t.Fatalf("copied command = %q", got)
	}
	tt1.Advance(350 * time.Millisecond)
	settleFrames(tt1)
	if err := tt1.Click("复制输出"); err != nil {
		t.Fatal(err)
	}
	if got := tt1.Clipboard(); got != "ok github.com/XGrin/Shoal/internal/client" {
		t.Fatalf("copied output = %q", got)
	}
	if !tt1.HasText("+0") {
		t.Fatal("an empty write should render a zero line count")
	}

	// Verify separated Settings pages: Hosts (lifecycle notice) and dedicated Agent Runtimes page.
	if err := tt1.Click("设置"); err != nil {
		t.Fatalf("open settings: %v", err)
	}
	tt1.Frame()
	if err := tt1.Click("主机"); err != nil {
		t.Fatalf("open Hosts settings section: %v", err)
	}
	tt1.Frame()
	if tt1.HasText("模拟断网") {
		t.Fatalf("real EngineClient should not display mock simulate-offline control")
	}
	if !tt1.HasText("重新连接") || !tt1.HasText("添加远程主机") {
		t.Fatalf("expected real Engine host controls in Hosts settings; texts=%q", tt1.Texts())
	}
	// Verify T3-style sharing & authorized devices cards directly on Hosts settings page.
	if !tt1.HasText("远程访问") || !tt1.HasText("已授权设备") || !tt1.HasText("此设备") || !tt1.HasText("创建配对码") {
		t.Fatalf("expected T3-style Sharing & Authorized Devices cards on Hosts settings page; texts=%q", tt1.Texts())
	}
	waitForUI(t, tt1, 4*time.Second, "host sharing settings loaded", func() bool {
		return !app1.sharingBusy.Peek()
	})
	if err := tt1.Click("创建配对码"); err != nil {
		t.Fatalf("open create pairing code modal: %v", err)
	}
	tt1.Frame()
	if !tt1.HasText("设备名称") || !tt1.HasText("生成配对码") {
		t.Fatalf("expected create pairing code modal with Device Name input; texts=%q", tt1.Texts())
	}
	tt1.Key(0, myui.KeyEscape)
	tt1.Frame()
	if tt1.HasText("手动") {
		t.Fatalf("pairing modal should stay closed until opened")
	}
	if err := tt1.Click("添加远程主机"); err != nil {
		t.Fatalf("open add remote host modal: %v", err)
	}
	tt1.Frame()
	if !tt1.HasText("配对码") || !tt1.HasText("手动") {
		t.Fatalf("expected add remote host modal dialog with Pairing Code / Manual tabs; texts=%q", tt1.Texts())
	}
	if err := tt1.Click("手动"); err != nil {
		t.Fatalf("switch to Manual tab: %v", err)
	}
	tt1.Frame()
	if !tt1.HasText("Token") || tt1.HasText("Bearer Token") || tt1.HasText("证书指纹") {
		t.Fatalf("expected clean Manual tab with Token (no Bearer Token, no upfront fingerprint); texts=%q", tt1.Texts())
	}
	tt1.Key(0, myui.KeyEscape)
	tt1.Frame()
	if tt1.HasText("手动") {
		t.Fatalf("expected Escape to dismiss add remote host modal dialog")
	}
	if err := tt1.Click("Agent"); err != nil {
		t.Fatalf("open Providers settings section: %v", err)
	}
	tt1.Frame()
	if !tt1.HasText("Codex") {
		t.Fatalf("expected real Codex runtime on dedicated Agent page; texts=%q", tt1.Texts())
	}

	if u := tt1.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads in app1: %v", u)
	}
	if writes := tt1.OwnedWrites(); len(writes) > 0 {
		t.Errorf("unexpected signal writes during view computation in app1: %v", writes)
	}

	// Leave the write and the reply on the latest page, with the first tool on the previous page.
	sessID := app1.activeKey.Peek().SessionID
	for i := 1; i <= 18; i++ {
		payload, _ := json.Marshal(protocol.MessagePayload{Text: fmt.Sprintf("历史条目-%02d", i)})
		if _, err := eng.Store().UpsertItemAndEventTx(protocol.Item{
			ID:        fmt.Sprintf("hist-%02d", i),
			SessionID: sessID,
			Kind:      protocol.ItemAssistantMessage,
			Status:    "completed",
			Payload:   payload,
		}, protocol.EventMessageCompleted, nil); err != nil {
			t.Fatalf("seed hist %d: %v", i, err)
		}
	}

	// Close UI + EngineClient 1 (Engine stays running).
	tt1.Close()
	_ = ec1.Close()

	// Reopen a brand new EngineClient + UI App against the SAME running Engine.
	ec2 := client.NewEngineClient(client.EngineClientOptions{PageSize: 20, DeltaCoalesce: -1})
	defer ec2.Close()
	ec2.AddHost(client.HostConfig{
		ID:    "local",
		Name:  "Local · Test",
		Kind:  client.HostLocal,
		URL:   wsURL,
		Token: tok,
	})
	// During a dev restart the handshake can finish before the first window mounts.
	app2 := NewApp(ec2, Options{PictureStore: client.NewPictureStore(pictureDir), Theme: ThemeDark, Lang: LangZH})
	if err := ec2.ConnectHost(ctx, "local"); err != nil {
		t.Fatalf("ConnectHost ec2: %v", err)
	}

	tt2 := newUITester(t, app2.View, 1280, 800)
	defer tt2.Close()
	waitForUI(t, tt2, 2*time.Second, "initial tail page of 20 items", func() bool {
		return len(app2.rows.Peek()) == 20
	})
	settleFrames(tt2)
	if !tt2.HasText("加载更早消息") || !tt2.HasText("历史条目-18") {
		t.Fatalf("expected Load earlier button and latest item; texts=%q", tt2.Texts())
	}
	app2.listEl.ScrollTo(0, s.Start)
	tt2.Frame()
	if err := tt2.Click("编辑了 1 个文件"); err != nil {
		t.Fatalf("expand partial history group: %v", err)
	}
	tt2.Frame()
	if !tt2.HasText("+0") {
		t.Fatal("reopening must restore the empty write's line count")
	}

	// The earlier page completes the group and shares its existing disclosure.
	if err := tt2.Click("加载更早消息"); err != nil {
		t.Fatalf("click Load earlier: %v", err)
	}
	waitForUI(t, tt2, 2*time.Second, "earlier page to load", func() bool {
		return len(app2.rows.Peek()) > 20 && !app2.loadingEarlier.Peek()
	})
	settleFrames(tt2)
	if !tt2.HasText("运行了 1 条命令 · 编辑了 1 个文件") || !tt2.HasText("+0") || !tt2.HasText("Run go test ./internal/client") {
		t.Fatalf("earlier history should complete the open group and preserve the line count; texts=%q", tt2.Texts())
	}

	app2.listEl.ScrollTo(0, s.Start)
	waitForUI(t, tt2, 2*time.Second, "reopened sent picture", func() bool { _, ok := tt2.Find("preview.png"); return ok })
	// Verify real Engine session.delete removes session cleanly from SQLite and UI.
	delKey := app2.activeKey.Peek()
	app2.deleteSession(delKey)
	waitForUI(t, tt2, 2*time.Second, "DeleteSession to complete", func() bool {
		return len(ec2.Sessions("local", "")) == 0
	})
	a := app2
	a.draftWithoutProject("local", false)
	tt2.Frame()
	if err := tt2.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt2.Type("无项目回归")
	tt2.Frame()
	if err := tt2.Click("发送"); err != nil {
		t.Fatalf("send in projectless draft: %v", err)
	}
	waitForUI(t, tt2, 10*time.Second, "projectless turn", func() bool {
		sess := a.activeSess.Peek()
		return sess.ID != "" && sess.WorkspaceID == "" && sess.CWD != "" &&
			sess.State == client.SessionWaitingApproval && a.pendingApprovalPeek() != nil
	})
	// Advance past approvalDock's dockRevealMotion (s.Enter(s.Collapse(true))) so hit-testing reaches "拒绝"
	// even when composerView mounted on an earlier frame than EventApprovalRequested.
	tt2.Advance(250 * time.Millisecond)
	settleFrames(tt2)
	if err := tt2.Click("确认拒绝"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt2, 4*time.Second, "projectless denial", func() bool { return a.activeSess.Peek().State == client.SessionIdle })
	if err := tt2.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt2.Type("停止审批中的对话")
	tt2.Frame()
	if err := tt2.Click("发送"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt2, 4*time.Second, "second approval", func() bool {
		return a.activeSess.Peek().State == client.SessionWaitingApproval && a.pendingApprovalPeek() != nil
	})
	if err := tt2.Click("停止"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt2, 4*time.Second, "projectless turn cancellation", func() bool {
		return a.activeSess.Peek().State == client.SessionIdle
	})

	if a.pendingApprovalPeek() != nil || tt2.HasText("命令权限确认") || tt2.HasText("允许一次") {
		t.Fatalf("cancelled turn left an actionable approval; texts=%q", tt2.Texts())
	}

	// Reload the cancelled conversation through a fresh client, using only its persisted snapshot.
	ec3 := client.NewEngineClient(client.EngineClientOptions{PageSize: 20, DeltaCoalesce: -1})
	defer ec3.Close()
	ec3.AddHost(client.HostConfig{ID: "local", Name: "Local · Test", Kind: client.HostLocal, URL: wsURL, Token: tok})
	if err := ec3.ConnectHost(ctx, "local"); err != nil {
		t.Fatal(err)
	}
	app3 := NewApp(ec3, Options{Theme: ThemeLight, Lang: LangZH})
	tt3 := newUITester(t, app3.View, 1280, 800)
	defer tt3.Close()
	waitForUI(t, tt3, 4*time.Second, "reopened cancelled turn", func() bool {
		return app3.activeKey.Peek() == a.activeKey.Peek() && tt3.HasText("Turn cancelled")
	})
	if app3.pendingApprovalPeek() != nil || tt3.HasText("命令权限确认") || tt3.HasText("允许一次") || !tt3.HasText("运行了 1 条命令 · 1 条已处理审批") {
		t.Fatalf("reopened cancelled turn left an actionable approval or missed resolved approval summary; texts=%q", tt3.Texts())
	}
	var lastActBtn myui.Rect
	foundLastAct := false
	for _, n := range tt3.AccessAll() {
		if n.Role == myui.RoleButton && n.Name == "运行了 1 条命令 · 1 条已处理审批" {
			lastActBtn = n.Bounds
			foundLastAct = true
		}
	}
	if !foundLastAct {
		t.Fatalf("missing reopened cancelled turn activity button; texts=%q", tt3.Texts())
	}
	tt3.ClickAt(lastActBtn.Center())
	tt3.Advance(activityFoldTime + 50*time.Millisecond)
	settleFrames(tt3)
	if !tt3.HasText("已取消（回合已结束）") {
		t.Fatalf("reopened cancelled turn missing expired approval record; texts=%q", tt3.Texts())
	}

	if u := tt2.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads in app2: %v", u)
	}
	if writes := tt2.OwnedWrites(); len(writes) > 0 {
		t.Errorf("unexpected signal writes during view computation in app2: %v", writes)
	}
	if writes := tt3.OwnedWrites(); len(writes) > 0 {
		t.Errorf("unexpected signal writes during view computation in app3: %v", writes)
	}
}

func TestMobileRemoteWSSPairingFlow(t *testing.T) {
	ad := &uiFakeAdapter{provider: protocol.ProviderCodex}
	eng, err := engine.Open(engine.Config{
		DataDir:  t.TempDir(),
		Adapters: []harness.Adapter{ad},
	})
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer eng.Close()

	tok, _ := transport.GenerateToken()
	ts := transport.NewTokenStore()
	ts.AddHash("mobile-test", "mobile-test", transport.HashToken(tok))

	cert, fp, err := transport.LoadOrGenerateTLS(t.TempDir(), "", "", []string{"127.0.0.1"})
	if err != nil {
		t.Fatalf("LoadOrGenerateTLS: %v", err)
	}
	srv := transport.NewServer(eng, ts, transport.ServerOptions{LoopbackOnly: false})
	wssURL, err := srv.StartTLS("127.0.0.1:0", cert)
	if err != nil {
		t.Fatalf("StartTLS: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Close(ctx)
		cancel()
	}()

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "nas-repo", RootPath: t.TempDir()})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	if _, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderCodex,
		Title:       "远程手机会话验证",
	}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// Fresh mobile EngineClient with zero hosts (mirrors iOS first launch).
	ec := client.NewEngineClient(client.EngineClientOptions{PageSize: 50, DeltaCoalesce: -1})
	defer ec.Close()

	app := NewApp(ec, Options{Theme: ThemeDark, Lang: LangZH})
	tt := newUITester(t, app.View, 390, 844)
	defer tt.Close()
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()

	if !tt.HasText("连接远程 Engine") {
		t.Fatalf("expected mobile zero-host onboarding view; texts=%q", tt.Texts())
	}

	// Open mobile settings sheet via empty-state CTA.
	if err := tt.Click("添加远程主机"); err != nil {
		t.Fatalf("click Add remote host: %v", err)
	}
	tt.Frame()

	// Paste a single self-contained pairing code (carries host name, WSS URL, token, and pinned SHA-256 fingerprint).
	code, err := protocol.EncodePairingCode(protocol.PairingPayload{
		Name:            "Homelab",
		URL:             wssURL,
		Token:           tok,
		CertFingerprint: fp,
	})
	if err != nil {
		t.Fatalf("EncodePairingCode: %v", err)
	}
	if err := tt.Focus("Pairing code"); err != nil {
		t.Fatalf("focus pairing code: %v", err)
	}
	tt.Type(code)
	tt.Frame()

	if err := tt.Click("连接"); err != nil {
		t.Fatalf("click Connect: %v", err)
	}

	waitForUI(t, tt, 4*time.Second, "mobile paired remote WSS host", func() bool {
		hs := ec.Hosts()
		return !app.pairingBusy.Peek() && len(hs) == 1 && hs[0].ConnState == client.ConnConnected
	})

	// Pairing code & token MUST be wiped from UI signals immediately after pairing.
	if got := app.pairingCodeDraft.Peek(); got != "" {
		t.Fatalf("expected pairingCodeDraft cleared from UI state after pairing, got %q", got)
	}
	if got := app.remoteToken.Peek(); got != "" {
		t.Fatalf("expected remoteToken cleared from UI state after pairing, got %q", got)
	}

	// Dismiss sheet and verify mobile feed lists the remote session from Engine.
	app.mobileSettings.Set(false)
	tt.Frame()
	if !tt.HasText("远程手机会话验证") {
		t.Fatalf("expected remote session listed on mobile home feed; texts=%q", tt.Texts())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads on mobile pairing flow: %v", u)
	}
}

func TestMobilePairingErrorsCertPinVerificationAndHostRemoval(t *testing.T) {
	ad := &uiFakeAdapter{provider: protocol.ProviderCodex}
	engA, err := engine.Open(engine.Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
	if err != nil {
		t.Fatalf("engine.Open A: %v", err)
	}
	defer engA.Close()
	engB, err := engine.Open(engine.Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
	if err != nil {
		t.Fatalf("engine.Open B: %v", err)
	}
	defer engB.Close()

	tokA, _ := transport.GenerateToken()
	tsA := transport.NewTokenStore()
	tsA.AddHash("dev-a", "dev-a", transport.HashToken(tokA))
	certA1, fpA1, err := transport.LoadOrGenerateTLS(t.TempDir(), "", "", []string{"127.0.0.1"})
	if err != nil {
		t.Fatalf("LoadOrGenerateTLS A1: %v", err)
	}
	srvA1 := transport.NewServer(engA, tsA, transport.ServerOptions{LoopbackOnly: false})
	urlA, err := srvA1.StartTLS("127.0.0.1:0", certA1)
	if err != nil {
		t.Fatalf("StartTLS A1: %v", err)
	}
	addrA := srvA1.Addr()

	tokB, _ := transport.GenerateToken()
	tsB := transport.NewTokenStore()
	tsB.AddHash("dev-b", "dev-b", transport.HashToken(tokB))
	certB, fpB, err := transport.LoadOrGenerateTLS(t.TempDir(), "", "", []string{"127.0.0.1"})
	if err != nil {
		t.Fatalf("LoadOrGenerateTLS B: %v", err)
	}
	srvB := transport.NewServer(engB, tsB, transport.ServerOptions{LoopbackOnly: false})
	urlB, err := srvB.StartTLS("127.0.0.1:0", certB)
	if err != nil {
		t.Fatalf("StartTLS B: %v", err)
	}
	defer func() {
		sctx, scancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srvB.Close(sctx)
		scancel()
	}()

	wsA, err := engA.AddWorkspace(protocol.WorkspaceAddParams{Name: "repo-a", RootPath: t.TempDir()})
	if err != nil {
		t.Fatalf("AddWorkspace A: %v", err)
	}
	if _, err := engA.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: wsA.ID,
		Provider:    protocol.ProviderCodex,
		Title:       "主机A唯一会话",
	}); err != nil {
		t.Fatalf("CreateSession A: %v", err)
	}

	ec := client.NewEngineClient(client.EngineClientOptions{PageSize: 50, DeltaCoalesce: -1})
	defer ec.Close()

	app := NewApp(ec, Options{Theme: ThemeDark, Lang: LangZH})
	tt := newUITester(t, app.View, 390, 844)
	defer tt.Close()
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()

	// P2-6: Open mobile settings sheet and submit an invalid plaintext URL -> inline pairing error shown inside sheet.
	if err := tt.Click("添加远程主机"); err != nil {
		t.Fatalf("open mobile settings: %v", err)
	}
	tt.Frame()
	app.remoteURL.Set("ws://127.0.0.1:8443/rpc")
	app.remoteToken.Set(tokA)
	tt.Frame()
	if err := tt.Click("连接"); err != nil {
		t.Fatalf("click Connect invalid URL: %v", err)
	}
	waitForUI(t, tt, 3*time.Second, "inline pairingErr displayed in sheet", func() bool {
		return !app.pairingBusy.Peek() && app.pairingErr.Peek() != "" && tt.HasText(app.pairingErr.Peek())
	})

	// Pair both Host A (has 1 session) and Host B (has 0 sessions).
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	hostA, err := ec.AddRemoteHost(ctx, client.RemoteHostRequest{
		Name:            "Host-A",
		URL:             urlA,
		Token:           tokA,
		CertFingerprint: fpA1,
	})
	if err != nil {
		t.Fatalf("AddRemoteHost A: %v", err)
	}
	hostB, err := ec.AddRemoteHost(ctx, client.RemoteHostRequest{
		Name:            "Host-B-Empty",
		URL:             urlB,
		Token:           tokB,
		CertFingerprint: fpB,
	})
	if err != nil {
		t.Fatalf("AddRemoteHost B: %v", err)
	}
	waitForUI(t, tt, 4*time.Second, "Host A session selected", func() bool {
		return app.activeKey.Peek().HostID == hostA.ID && app.activeKey.Peek().SessionID != ""
	})

	// P1-2: Rotate Host A's cert on the same port -> verify UI requires typing the console-verified fingerprint.
	certA2, fpA2, err := transport.LoadOrGenerateTLS(t.TempDir(), "", "", []string{"127.0.0.1"})
	if err != nil {
		t.Fatalf("LoadOrGenerateTLS A2: %v", err)
	}
	cctx, ccancel := context.WithTimeout(context.Background(), 2*time.Second)
	_ = srvA1.Close(cctx)
	ccancel()

	srvA2 := transport.NewServer(engA, tsA, transport.ServerOptions{LoopbackOnly: false})
	if _, err := srvA2.StartTLS(addrA, certA2); err != nil {
		t.Fatalf("StartTLS A2: %v", err)
	}
	defer func() {
		sctx, scancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srvA2.Close(sctx)
		scancel()
	}()

	waitForUI(t, tt, 5*time.Second, "Host A flagged ConnTLSFailed with pinned+observed fingerprints", func() bool {
		return tt.HasText(fpA1) && tt.HasText(fpA2) && tt.HasText("确认新指纹")
	})

	// Typing a mismatched fingerprint MUST be rejected and NOT update the pin.
	app.certPinDraftFor(hostA.ID).Set("sha256:" + strings.Repeat("a", 64))
	tt.Frame()
	if err := tt.Click("确认新指纹"); err != nil {
		t.Fatalf("click Confirm with wrong fingerprint: %v", err)
	}
	tt.Frame()
	if !tt.HasText("输入的指纹与对端当前证书不一致，已拒绝替换。") {
		t.Fatalf("expected fingerprint mismatch error shown; texts=%q", tt.Texts())
	}
	if h := app.hostByIDPeek(hostA.ID); h.ConnState != client.ConnTLSFailed {
		t.Fatalf("expected host A still ConnTLSFailed after wrong fingerprint, got %v", h.ConnState)
	}

	// Typing the verified fingerprint MUST update the pin and reconnect Host A.
	app.certPinDraftFor(hostA.ID).Set(fpA2)
	tt.Frame()
	if err := tt.Click("确认新指纹"); err != nil {
		t.Fatalf("click Confirm with verified fingerprint: %v", err)
	}
	waitForUI(t, tt, 4*time.Second, "Host A reconnected after verified pin confirmation", func() bool {
		h := app.hostByIDPeek(hostA.ID)
		return h.ConnState == client.ConnConnected && h.CertFingerprint == fpA2
	})

	// P2-6: Remove Host A while active session + hostFilter + draft + mobile session route point to it;
	// remaining Host B has 0 sessions, so all stale Host A UI state MUST be cleared.
	app.hostFilter.Set(hostA.ID)
	app.draft.Set("unsent draft on host A")
	app.router.Push("/session/" + hostA.ID + "/" + app.activeKey.Peek().SessionID)
	tt.Frame()

	for _, action := range []string{"取消", "移除主机"} {
		app.removingHostID.Set(hostA.ID)
		settleFrames(tt)
		if err := tt.Click(action); err != nil {
			t.Fatal(err)
		}
		tt.Advance(250 * time.Millisecond)
		settleFrames(tt)
		if action == "取消" && (app.hostByIDPeek(hostA.ID).ID == "" || app.draft.Peek() != "unsent draft on host A" || app.removingHostID.Peek() != "") {
			t.Fatal("cancelling host removal changed the active host or draft")
		}
	}
	if app.hostByIDPeek(hostA.ID).ID != "" || app.hostByIDPeek(hostB.ID).ID == "" {
		t.Fatal("expected only host A to be removed")
	}

	if got := app.hostFilter.Peek(); got != "" {
		t.Fatalf("expected hostFilter cleared after removing filtered host, got %q", got)
	}
	if got := app.activeKey.Peek(); got.SessionID != "" || got.HostID != "" {
		t.Fatalf("expected activeKey cleared when remaining host has 0 sessions, got %+v", got)
	}
	if got := app.activeSess.Peek().ID; got != "" {
		t.Fatalf("expected activeSess cleared, got %q", got)
	}
	if got := len(app.rows.Peek()); got != 0 {
		t.Fatalf("expected 0 transcript rows after removing active host, got %d", got)
	}
	if got := app.draft.Peek(); got != "" {
		t.Fatalf("expected draft cleared, got %q", got)
	}
	if got := app.router.Path(); got != "/hosts" {
		t.Fatalf("expected mobile router reset to /hosts, got %q", got)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", u)
	}
}

// What a checkout has on its HEAD reaches the sidebar through the Engine's RPC: a
// project says its root's branch, and a row its session's.
func TestBranchReachesTheSidebar(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-b", "main"}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--allow-empty", "-m", "init"}} {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	eng, err := engine.Open(engine.Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{&uiFakeAdapter{provider: protocol.ProviderCodex}}})
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer eng.Close()
	tok, _ := transport.GenerateToken()
	ts := transport.NewTokenStore()
	ts.AddHash("branch-test", "branch-test", transport.HashToken(tok))
	srv := transport.NewServer(eng, ts, transport.ServerOptions{LoopbackOnly: true})
	wsURL, err := srv.Start("127.0.0.1:0")
	if err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Close(ctx)
		cancel()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ec := client.NewEngineClient(client.EngineClientOptions{PageSize: 20, DeltaCoalesce: -1})
	ec.AddHost(client.HostConfig{ID: "local", Name: "Local · Test", Kind: client.HostLocal, URL: wsURL, Token: tok})
	if err := ec.ConnectHost(ctx, "local"); err != nil {
		t.Fatalf("ConnectHost: %v", err)
	}

	ws, err := ec.AddWorkspace(ctx, "local", "repo", repo)
	if err != nil || ws.Branch != "main" {
		t.Fatalf("workspace over RPC: %+v err=%v", ws, err)
	}
	if _, err := ec.CreateSession(ctx, "local", ws.ID, client.ProviderCodex, ""); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	sessions := ec.Sessions("local", "")
	if len(sessions) != 1 || sessions[0].Branch != "main" {
		t.Fatalf("session over RPC: %+v", sessions)
	}

	app := NewApp(ec, Options{Lang: LangZH})
	tt := newUITester(t, app.View, 900, 560)
	defer tt.Close()
	settleFrames(tt)
	prefs := app.sidebarPrefs.Peek()
	prefs.Expanded = true
	app.setSidebarPrefs(prefs)
	waitForUI(t, tt, 4*time.Second, "second line with the branch", func() bool {
		return tt.HasExactText("repo") && tt.HasExactText("main")
	})

	// A change to the session's details, heard over a subscription, keeps the branch on
	// the line: the event carries the whole session.
	key := client.SessionKey{HostID: "local", SessionID: sessions[0].ID}
	if _, _, _, err := ec.SessionDetail(key); err != nil {
		t.Fatalf("SessionDetail: %v", err)
	}
	if err := ec.RenameSession(ctx, key, "分支仍在"); err != nil {
		t.Fatalf("RenameSession: %v", err)
	}
	waitForUI(t, tt, 4*time.Second, "renamed session with its branch", func() bool {
		return tt.HasText("分支仍在") && tt.HasExactText("repo") && tt.HasExactText("main")
	})
}

func TestMultiDeviceWorkspaceSyncInUI(t *testing.T) {
	eng, err := engine.Open(engine.Config{
		DataDir:  t.TempDir(),
		Adapters: []harness.Adapter{&uiFakeAdapter{provider: protocol.ProviderCodex}},
	})
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer eng.Close()

	tok, _ := transport.GenerateToken()
	ts := transport.NewTokenStore()
	ts.AddHash("sync-test", "sync-test", transport.HashToken(tok))
	srv := transport.NewServer(eng, ts, transport.ServerOptions{LoopbackOnly: true})
	wsURL, err := srv.Start("127.0.0.1:0")
	if err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Close(ctx)
		cancel()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	desktopClient := client.NewEngineClient(client.EngineClientOptions{PageSize: 20, DeltaCoalesce: -1})
	defer desktopClient.Close()
	desktopClient.AddHost(client.HostConfig{ID: "local", Name: "macOS", Kind: client.HostLocal, URL: wsURL, Token: tok})
	if err := desktopClient.ConnectHost(ctx, "local"); err != nil {
		t.Fatalf("desktop ConnectHost: %v", err)
	}

	mobileClient := client.NewEngineClient(client.EngineClientOptions{PageSize: 20, DeltaCoalesce: -1})
	defer mobileClient.Close()
	mobileClient.AddHost(client.HostConfig{ID: "local", Name: "macOS", Kind: client.HostLocal, URL: wsURL, Token: tok})
	if err := mobileClient.ConnectHost(ctx, "local"); err != nil {
		t.Fatalf("mobile ConnectHost: %v", err)
	}

	desktopApp := NewApp(desktopClient, Options{Lang: LangZH})
	tt := newUITester(t, desktopApp.View, 1100, 720)
	defer tt.Close()
	settleFrames(tt)

	// Mobile creates a project and a session on the shared Engine.
	ws, err := mobileClient.AddWorkspace(ctx, "local", "Shoal", t.TempDir())
	if err != nil {
		t.Fatalf("mobile AddWorkspace: %v", err)
	}
	sess, err := mobileClient.CreateSession(ctx, "local", ws.ID, client.ProviderCodex, "")
	if err != nil {
		t.Fatalf("mobile CreateSession: %v", err)
	}

	waitForUI(t, tt, 4*time.Second, "desktop receives workspace and session from mobile", func() bool {
		return desktopApp.workspaceFor("local", ws.ID).Name == "Shoal" &&
			len(desktopApp.sessionsByH.Peek()["local"]) == 1
	})

	desktopApp.selectSession(sess.Key(), false)
	settleFrames(tt)
	if desktopApp.activeSessionProjectRemovedPeek() {
		t.Fatal("desktop reported project removed after mobile created workspace")
	}
	if tt.HasText("所属项目已移除，此会话仅可查看") {
		t.Fatalf("desktop showed removed-project banner unexpectedly; texts=%q", tt.Texts())
	}

	// Removing the project on mobile immediately marks the session's project as removed on desktop.
	if err := mobileClient.RemoveWorkspace(ctx, "local", ws.ID); err != nil {
		t.Fatalf("mobile RemoveWorkspace: %v", err)
	}
	waitForUI(t, tt, 4*time.Second, "desktop reflects workspace removal from mobile", func() bool {
		return desktopApp.activeSessionProjectRemovedPeek()
	})
}
