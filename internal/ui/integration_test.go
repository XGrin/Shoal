package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/engine"
	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/transport"
	myui "github.com/egoist/mygo/ui"
)

type uiFakeAdapter struct {
	provider protocol.Provider
	onPrompt func(s *uiFakeSession, text string)
}

func (a *uiFakeAdapter) Provider() protocol.Provider { return a.provider }

func (a *uiFakeAdapter) Capabilities() protocol.Capabilities {
	return protocol.Capabilities{
		Provider:  a.provider,
		Available: true,
		Resume:    true,
		Cancel:    true,
		Approvals: true,
		Streaming: true,
		Models:    []string{"gpt-5.4"},
	}
}

func (a *uiFakeAdapter) Start(_ context.Context, _ harness.StartOptions) (harness.Session, error) {
	return &uiFakeSession{
		adapter:  a,
		events:   make(chan harness.Event, 32),
		approval: make(chan bool, 4),
	}, nil
}

func (a *uiFakeAdapter) Resume(ctx context.Context, opts harness.ResumeOptions) (harness.Session, error) {
	return a.Start(ctx, opts.StartOptions)
}

type uiFakeSession struct {
	adapter  *uiFakeAdapter
	events   chan harness.Event
	approval chan bool
	once     sync.Once
}

func (s *uiFakeSession) ProviderSessionID() string { return "ui-fake-thread" }
func (s *uiFakeSession) Prompt(_ context.Context, input harness.PromptInput) error {
	if s.adapter.onPrompt != nil {
		go s.adapter.onPrompt(s, input.Text)
	}
	return nil
}
func (s *uiFakeSession) Cancel(_ context.Context) error { return nil }
func (s *uiFakeSession) RespondApproval(_ context.Context, _ string, approve bool) error {
	s.approval <- approve
	return nil
}
func (s *uiFakeSession) Events() <-chan harness.Event { return s.events }
func (s *uiFakeSession) Close() error {
	s.once.Do(func() { close(s.events) })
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
			s.events <- harness.Event{
				Kind: harness.EventToolStarted,
				Tool: &harness.ToolInfo{
					ToolCallID: "t1",
					Name:       "Run",
					Summary:    "go test ./internal/client",
					Command:    "go test ./internal/client",
					Status:     "running",
				},
			}
			s.events <- harness.Event{
				Kind: harness.EventApprovalRequested,
				Approval: &harness.ApprovalRequest{
					CorrelationID: "c1",
					ToolName:      "Run",
					Command:       "go test ./internal/client",
					Reason:        "Run real engine tests",
					Risk:          "high",
				},
			}
			ok := <-s.approval
			if !ok {
				s.events <- harness.Event{Kind: harness.EventTurnCancelled}
				return
			}
			s.events <- harness.Event{
				Kind: harness.EventToolCompleted,
				Tool: &harness.ToolInfo{
					ToolCallID: "t1",
					Name:       "Run",
					Summary:    "go test ./internal/client",
					Command:    "go test ./internal/client",
					Output:     "ok github.com/XGrin/Shoal/internal/client",
					Status:     "completed",
				},
			}
			s.events <- harness.Event{Kind: harness.EventMessageDelta, ItemID: "a1", Text: "实时流式回复："}
			s.events <- harness.Event{Kind: harness.EventMessageDelta, ItemID: "a1", Text: "实时流式回复：全部通过"}
			s.events <- harness.Event{Kind: harness.EventMessageCompleted, ItemID: "a1", Text: "实时流式回复：全部通过"}
			s.events <- harness.Event{Kind: harness.EventTurnCompleted}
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
	ts.AddToken("desktop-ui-test", tok)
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
	app1 := NewApp(ec1, Options{
		Theme: ThemeDark,
		Lang:  LangZH,
		PickDirectory: func() (string, error) {
			return projDir, nil
		},
	})
	tt1 := myui.NewTester(app1.View, 1280, 800)
	defer tt1.Close()
	tt1.Frame()

	// Fresh Engine starts with zero workspaces and prompts user cleanly to add one.
	if !tt1.HasText("添加项目目录以开始") {
		t.Fatalf("expected empty workspace onboarding state; texts=%q", tt1.Texts())
	}

	// Click "添加项目目录": invokes PickDirectory -> AddWorkspace -> CreateSession.
	if err := tt1.Click("添加项目目录"); err != nil {
		t.Fatalf("click AddWorkspace: %v", err)
	}
	waitForUI(t, tt1, 4*time.Second, "workspace & initial session created", func() bool {
		return app1.activeKey.Peek().SessionID != "" && tt1.HasText("随时开始")
	})

	// Send real prompt through composer.
	if err := tt1.Focus("Message composer"); err != nil {
		t.Fatalf("focus composer: %v", err)
	}
	tt1.Type("运行客户端测试")
	tt1.Frame()
	if err := tt1.Click("发送"); err != nil {
		t.Fatalf("click Send: %v", err)
	}

	// Wait for structured high-risk approval dock to appear from real Engine event stream.
	waitForUI(t, tt1, 4*time.Second, "real approval dock", func() bool {
		return tt1.HasText("命令权限确认") && tt1.HasText("高风险") && tt1.HasText("go test ./internal/client")
	})

	// Approve and verify streaming assistant reply + live tool completion output.
	if err := tt1.Click("允许执行"); err != nil {
		t.Fatalf("click approve: %v", err)
	}
	waitForUI(t, tt1, 4*time.Second, "assistant completion", func() bool {
		return tt1.HasText("实时流式回复：全部通过") && app1.activeSess.Peek().State == client.SessionIdle
	})

	// Expand the completed tool row and confirm live output updated reactively.
	if err := tt1.Click("Run go test ./internal/client"); err != nil {
		t.Fatalf("expand tool row: %v", err)
	}
	tt1.Frame()
	if !tt1.HasText("ok github.com/XGrin/Shoal/internal/client") {
		t.Fatalf("expected live updated tool output; texts=%q", tt1.Texts())
	}

	// Verify real Engine host settings hides mock simulate controls and shows real Agent runtime.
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
	if !tt1.HasText("Agent 运行时") || !tt1.HasText("本地 Engine 独立运行") {
		t.Fatalf("expected real Engine agent runtime & lifecycle notice; texts=%q", tt1.Texts())
	}

	if u := tt1.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads in app1: %v", u)
	}

	// Seed 30 more items into the session so pagination kicks in when reopened with PageSize=20.
	sessID := app1.activeKey.Peek().SessionID
	for i := 1; i <= 30; i++ {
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
	if err := ec2.ConnectHost(ctx, "local"); err != nil {
		t.Fatalf("ConnectHost ec2: %v", err)
	}

	app2 := NewApp(ec2, Options{Theme: ThemeDark, Lang: LangZH})
	tt2 := myui.NewTester(app2.View, 1280, 800)
	defer tt2.Close()
	tt2.Frame()

	// Latest 20 items loaded + Load earlier pill visible.
	if got := len(app2.rows.Peek()); got != 20 {
		t.Fatalf("expected initial tail page of 20 items, got %d", got)
	}
	if !tt2.HasText("加载更早消息") || !tt2.HasText("历史条目-30") {
		t.Fatalf("expected Load earlier button and latest item; texts=%q", tt2.Texts())
	}

	// Click "加载更早消息" and verify earlier items (including original reply) prepend cleanly.
	if err := tt2.Click("加载更早消息"); err != nil {
		t.Fatalf("click Load earlier: %v", err)
	}
	tt2.Frame()
	if got := len(app2.rows.Peek()); got <= 20 {
		t.Fatalf("expected more than 20 rows after loading earlier page, got %d", got)
	}
	foundOriginal := false
	for _, r := range app2.rows.Peek() {
		if strings.Contains(r.text.Peek(), "实时流式回复：全部通过") {
			foundOriginal = true
			break
		}
	}
	if !foundOriginal {
		t.Fatalf("expected original persisted reply recovered after loading earlier page")
	}

	if u := tt2.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads in app2: %v", u)
	}
}
