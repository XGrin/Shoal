package client_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

func TestEngineClientSteersRunningTurn(t *testing.T) {
	prompted := make(chan *fakeSession, 4)
	// Every turn parks on an approval, so it stays open for the steering messages.
	park := func(_ context.Context, s *fakeSession, _ string) {
		s.emit(harness.Event{Kind: harness.EventApprovalRequested, Approval: &harness.ApprovalRequest{CorrelationID: "corr-1", ToolName: "Run", Risk: "medium"}})
		<-s.approval
		s.emit(harness.Event{Kind: harness.EventTurnCompleted})
	}
	pi := &fakeAdapter{provider: protocol.ProviderPi, steer: true, onPrompt: func(ctx context.Context, s *fakeSession, text string) {
		prompted <- s
		park(ctx, s, text)
	}}
	codex := &fakeAdapter{provider: protocol.ProviderCodex, onPrompt: park}
	_, _, wsURL, tok := startTestEngineServer(t, pi, codex)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	c := client.NewEngineClient(client.EngineClientOptions{PageSize: 50, DeltaCoalesce: -1})
	defer c.Close()
	c.AddHost(client.HostConfig{ID: "local", Kind: client.HostLocal, URL: wsURL, Token: tok})
	if err := c.ConnectHost(ctx, "local"); err != nil {
		t.Fatalf("ConnectHost: %v", err)
	}
	hosts := c.Hosts()
	if !hosts[0].Capability(client.ProviderPi).Steer || hosts[0].Capability(client.ProviderCodex).Steer {
		t.Fatalf("steer capability must follow the host's adapters: %+v", hosts[0].Providers)
	}

	events := make(chan client.Event, 64)
	unsubscribe := c.Subscribe(func(ev client.Event) { events <- ev })
	defer unsubscribe()

	ws, err := c.AddWorkspace(ctx, "local", "shoal", t.TempDir())
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	open := func(provider client.Provider) client.Session {
		sess, err := c.CreateSession(ctx, "local", ws.ID, provider, "")
		if err != nil {
			t.Fatalf("CreateSession: %v", err)
		}
		if _, _, _, err := c.SessionDetail(sess.Key()); err != nil {
			t.Fatalf("SessionDetail: %v", err)
		}
		if err := c.SendMessage(ctx, sess.Key(), "go", client.SendOptions{Provider: provider}); err != nil {
			t.Fatalf("SendMessage: %v", err)
		}
		waitFor(t, 5*time.Second, "turn waiting for approval", func() bool {
			cur, _, _, _ := c.SessionDetail(sess.Key())
			return cur.State == client.SessionWaitingApproval && cur.ActiveTurnID != ""
		})
		cur, _, _, _ := c.SessionDetail(sess.Key())
		return cur
	}
	steerItems := func(key client.SessionKey) []client.Item {
		_, items, _, _ := c.SessionDetail(key)
		var out []client.Item
		for _, it := range items {
			if it.Kind == client.ItemSteerMessage {
				out = append(out, it)
			}
		}
		return out
	}

	running := open(client.ProviderPi)
	if err := c.SteerTurn(ctx, running.Key(), "turn-other", "x", "steer-1"); !errors.Is(err, client.ErrSteerUndelivered) {
		t.Fatalf("steering another turn must be reported as undelivered, got %v", err)
	}
	if err := c.SteerTurn(ctx, running.Key(), running.ActiveTurnID, "别改测试，只改实现", "steer-2"); err != nil {
		t.Fatalf("SteerTurn: %v", err)
	}
	waitFor(t, 5*time.Second, "steer item", func() bool { return len(steerItems(running.Key())) == 1 })
	if items := steerItems(running.Key()); items[0].Markdown != "别改测试，只改实现" || items[0].TurnID != running.ActiveTurnID || items[0].Streaming {
		t.Fatalf("steer item = %+v", items[0])
	}
	var providerSession *fakeSession
	select {
	case providerSession = <-prompted:
	case <-ctx.Done():
		t.Fatal("the provider never ran the turn")
	}
	providerSession.closeMu.Lock()
	steers := append([]string(nil), providerSession.steers...)
	providerSession.closeMu.Unlock()
	if len(steers) != 1 || steers[0] != "别改测试，只改实现" {
		t.Fatalf("provider steers = %q", steers)
	}
	var sawAdded bool
	for !sawAdded {
		select {
		case ev := <-events:
			sawAdded = ev.Kind == client.EventItemAdded && ev.Item != nil && ev.Item.Kind == client.ItemSteerMessage && ev.Item.Markdown == "别改测试，只改实现"
		case <-ctx.Done():
			t.Fatal("no item_added event for the steer message")
		}
	}

	// An agent that refuses the message leaves nothing in the transcript, and the refusal
	// reaches the client as undelivered, without the agent's own reason.
	providerSession.closeMu.Lock()
	providerSession.steerErr = fmt.Errorf("%w: /Users/someone/secret: not now", harness.ErrSteerRefused)
	providerSession.closeMu.Unlock()
	err = c.SteerTurn(ctx, running.Key(), running.ActiveTurnID, "refused", "steer-3")
	providerSession.closeMu.Lock()
	providerSession.steerErr = nil
	providerSession.closeMu.Unlock()
	if !errors.Is(err, client.ErrSteerUndelivered) {
		t.Fatalf("a refusal must be reported as undelivered, got %v", err)
	}
	var rpcErr *protocol.RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != protocol.ErrCodeInvalidParams || rpcErr.Message != harness.ErrSteerRefused.Error() {
		t.Fatalf("unexpected refusal: %v", err)
	}
	if items := steerItems(running.Key()); len(items) != 1 {
		t.Fatalf("a refused steer reached the transcript: %+v", items)
	}

	// An answer that never comes back leaves the message recorded as pending. The Engine
	// announces no event for it, so the client puts the item in the transcript itself.
	providerSession.closeMu.Lock()
	providerSession.steerErr = errors.New("write: broken pipe")
	providerSession.closeMu.Unlock()
	err = c.SteerTurn(ctx, running.Key(), running.ActiveTurnID, "unconfirmed", "steer-4")
	providerSession.closeMu.Lock()
	providerSession.steerErr = nil
	providerSession.closeMu.Unlock()
	if !errors.Is(err, client.ErrSteerPending) {
		t.Fatalf("an unconfirmed steer must be reported as pending, got %v", err)
	}
	items := steerItems(running.Key())
	if len(items) != 2 || items[1].Markdown != "unconfirmed" || items[1].Streaming {
		t.Fatalf("the pending steer item = %+v", items)
	}
	// Asking the Engine again with the same request ID replays the pending record.
	if err := c.SteerTurn(ctx, running.Key(), running.ActiveTurnID, "unconfirmed", "steer-4"); !errors.Is(err, client.ErrSteerPending) {
		t.Fatalf("replaying the pending request: %v", err)
	}
	if items := steerItems(running.Key()); len(items) != 2 {
		t.Fatalf("a replayed request added another item: %+v", items)
	}

	// A provider without the capability refuses, and nothing reaches the transcript.
	plain := open(client.ProviderCodex)
	if err := c.SteerTurn(ctx, plain.Key(), plain.ActiveTurnID, "x", ""); !errors.Is(err, client.ErrSteerUndelivered) {
		var rpcErr *protocol.RPCError
		if !errors.As(err, &rpcErr) || rpcErr.Code != protocol.ErrCodeInvalidParams {
			t.Fatalf("steering a provider without the capability must fail: %v", err)
		}
	}
	if items := steerItems(plain.Key()); len(items) != 0 {
		t.Fatalf("a refused steer reached the transcript: %+v", items)
	}

	// Without a running turn there is nothing to steer.
	idle, err := c.CreateSession(ctx, "local", ws.ID, client.ProviderPi, "")
	if err != nil {
		t.Fatalf("CreateSession idle: %v", err)
	}
	if _, _, _, err := c.SessionDetail(idle.Key()); err != nil {
		t.Fatalf("SessionDetail idle: %v", err)
	}
	if err := c.SteerTurn(ctx, idle.Key(), "", "x", ""); !errors.Is(err, client.ErrSteerUndelivered) {
		t.Fatalf("steering an idle session must be reported as undelivered, got %v", err)
	}
	if err := c.SteerTurn(ctx, client.SessionKey{HostID: "local", SessionID: "sess-missing"}, "", "x", ""); !errors.Is(err, client.ErrSteerUndelivered) {
		t.Fatalf("steering an unknown session must be reported as undelivered, got %v", err)
	}
	// A host that cannot even be reached never got the message, and the report says so
	// apart from an Engine answer: a retry that cannot reach the Engine settles nothing.
	err = c.SteerTurn(ctx, client.SessionKey{HostID: "host-missing", SessionID: idle.ID}, "", "x", "")
	if !errors.Is(err, client.ErrSteerNotSent) || errors.Is(err, client.ErrSteerUndelivered) || !errors.Is(err, client.ErrHostNotFound) {
		t.Fatalf("steering through a missing host must be reported as not sent, got %v", err)
	}
}
