package ui

import (
	"context"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/engine"
	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/transport"
	myui "github.com/egoist/mygo/ui"
)

// A message sent from the composer while a turn runs reaches the provider through the
// same turn.steer request on every form factor, and shows up in the transcript on its own.
func TestDesktopSteerReachesRunningTurnThroughEngine(t *testing.T) {
	started := make(chan *uiFakeSession, 2)
	ad := &uiFakeAdapter{
		provider: protocol.ProviderPi,
		onPrompt: func(s *uiFakeSession, _ string) {
			s.emit(harness.Event{Kind: harness.EventMessageDelta, ItemID: "a1", Text: "working"})
			s.emit(harness.Event{Kind: harness.EventApprovalRequested, Approval: &harness.ApprovalRequest{
				CorrelationID: "c1", ToolName: "Run", Command: "sleep 100", Risk: "medium",
			}})
			started <- s
			if !<-s.approval {
				s.emit(harness.Event{Kind: harness.EventTurnCancelled})
				return
			}
			s.emit(harness.Event{Kind: harness.EventMessageCompleted, ItemID: "a1", Text: "done"})
			s.emit(harness.Event{Kind: harness.EventTurnCompleted})
		},
	}
	eng, err := engine.Open(engine.Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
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

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ec := client.NewEngineClient(client.EngineClientOptions{PageSize: 20, DeltaCoalesce: -1})
	defer ec.Close()
	ec.AddHost(client.HostConfig{ID: "local", Name: "Local · Test", Kind: client.HostLocal, URL: wsURL, Token: tok})
	if err := ec.ConnectHost(ctx, "local"); err != nil {
		t.Fatalf("ConnectHost: %v", err)
	}
	ws, err := ec.AddWorkspace(ctx, "local", "repo", t.TempDir())
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	app := NewApp(ec, Options{Lang: LangZH})
	tt := newUITester(t, app.View, 1280, 800)
	defer tt.Close()
	tt.Frame()
	settleFrames(tt)
	// The draft composer opens the conversation inside this project.
	app.draftWorkspaceID.Set(ws.ID)

	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("focus composer: %v", err)
	}
	tt.Type("开始")
	tt.Frame()
	if err := tt.Click("发送"); err != nil {
		t.Fatalf("click Send: %v", err)
	}
	waitForUI(t, tt, 5*time.Second, "turn waiting for approval", func() bool {
		sess := app.activeSess.Peek()
		return sess.State == client.SessionWaitingApproval && sess.ActiveTurnID != ""
	})
	var provider *uiFakeSession
	select {
	case provider = <-started:
	case <-ctx.Done():
		t.Fatal("provider never ran the turn")
	}
	turnID := app.activeSess.Peek().ActiveTurnID

	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("focus composer while running: %v", err)
	}
	tt.Type("别改测试，只改实现")
	settleFrames(tt)
	if app.draft.Peek() != "别改测试，只改实现" {
		t.Fatalf("draft = %q", app.draft.Peek())
	}
	if label, ok := tt.Find("引导当前回合"); !ok || label.W == 0 {
		t.Fatalf("the running composer must offer steering: %q", tt.Texts())
	}
	tt.Key(0, myui.KeyEnter)
	waitForUI(t, tt, 5*time.Second, "steer message in the transcript", func() bool {
		return tt.HasText("别改测试，只改实现")
	})
	if tt.HasText("立即发送") || tt.HasText("发送下一条") {
		t.Fatalf("a steered message must not appear in the queue: %q", tt.Texts())
	}
	provider.closeMu.Lock()
	steers := append([]string(nil), provider.steers...)
	provider.closeMu.Unlock()
	if len(steers) != 1 || steers[0] != "别改测试，只改实现" {
		t.Fatalf("provider steers = %q", steers)
	}
	key := app.activeKey.Peek()
	sess, items, _, err := ec.SessionDetail(key)
	if err != nil {
		t.Fatalf("SessionDetail: %v", err)
	}
	var steerItem *client.Item
	for i := range items {
		if items[i].Kind == client.ItemSteerMessage {
			steerItem = &items[i]
		}
	}
	if steerItem == nil || steerItem.TurnID != turnID || steerItem.Markdown != "别改测试，只改实现" || sess.ActiveTurnID != turnID {
		t.Fatalf("steer item = %+v, session = %+v", steerItem, sess)
	}
	if tt.HasText(queuedAfterTurnToast[LangZH]) || tt.HasText(steerUnsupportedToast[LangZH]) {
		t.Fatalf("a delivered steer needs no queue notice: %q", tt.Texts())
	}

	// The turn goes on to its normal end.
	snap, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: key.SessionID})
	if err != nil || len(snap.PendingApprovals) != 1 {
		t.Fatalf("pending approvals = %+v (%v)", snap.PendingApprovals, err)
	}
	if err := ec.ResolveApproval(ctx, key, snap.PendingApprovals[0].ID, true); err != nil {
		t.Fatalf("ResolveApproval: %v", err)
	}
	waitForUI(t, tt, 5*time.Second, "turn finished", func() bool { return app.activeSess.Peek().State == client.SessionIdle && tt.HasText("done") })
}
