package transport

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/engine"
	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/rpcclient"
)

func TestTurnSteerRPC(t *testing.T) {
	eng, err := engine.Open(engine.Config{
		DataDir:  t.TempDir(),
		Adapters: []harness.Adapter{stubAdapter{steer: true}, stubAdapter{provider: protocol.ProviderPi}},
	})
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer eng.Close()

	tokens := NewTokenStore()
	tok, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	tokens.AddHash("test-cli", "test-cli", HashToken(tok))
	srv := NewServer(eng, tokens, ServerOptions{LoopbackOnly: true})
	wsURL, err := srv.Start("127.0.0.1:0")
	if err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	defer srv.Close(context.Background())

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := rpcclient.Dial(ctx, wsURL, tok)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer c.Close()
	hello, err := c.Hello(ctx, protocol.HelloParams{ClientName: "shoal-test"})
	if err != nil {
		t.Fatalf("Hello: %v", err)
	}
	var steerCaps = map[protocol.Provider]bool{}
	for _, caps := range hello.Providers {
		steerCaps[caps.Provider] = caps.Steer
	}
	if !steerCaps[protocol.ProviderCodex] || steerCaps[protocol.ProviderPi] {
		t.Fatalf("hello must advertise steer per adapter: %+v", hello.Providers)
	}

	ws, err := c.AddWorkspace(ctx, protocol.WorkspaceAddParams{Name: "Shoal", RootPath: t.TempDir()})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := c.CreateSession(ctx, protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderCodex})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, err := c.Subscribe(ctx, sess.ID, 0); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	if _, err := c.StartTurn(ctx, protocol.TurnStartParams{SessionID: sess.ID, Input: protocol.TurnInput{Text: "echo ok"}}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	var turnID string
	for ev := range c.Events() {
		if ev.Kind == protocol.EventApprovalRequested {
			turnID = ev.TurnID
			break
		}
	}
	if turnID == "" {
		t.Fatal("turn did not reach its approval")
	}

	var rpcErr *protocol.RPCError
	if _, err := c.SteerTurn(ctx, protocol.TurnSteerParams{SessionID: sess.ID, Text: "  "}); !errors.As(err, &rpcErr) || rpcErr.Code != protocol.ErrCodeInvalidParams {
		t.Fatalf("empty steer: %v", err)
	}
	if _, err := c.SteerTurn(ctx, protocol.TurnSteerParams{SessionID: sess.ID, TurnID: "turn-other", Text: "x"}); !errors.As(err, &rpcErr) || rpcErr.Code != protocol.ErrCodeNotFound {
		t.Fatalf("steer naming another turn: %v", err)
	}
	if err := c.Call(ctx, protocol.MethodTurnSteer, json.RawMessage(`{"session_id": 5}`), nil); !errors.As(err, &rpcErr) || rpcErr.Code != protocol.ErrCodeInvalidParams || !strings.Contains(rpcErr.Message, "turn.steer") {
		t.Fatalf("malformed steer params: %v", err)
	}

	res, err := c.SteerTurn(ctx, protocol.TurnSteerParams{SessionID: sess.ID, TurnID: turnID, Text: "别改测试，只改实现"})
	if err != nil {
		t.Fatalf("SteerTurn: %v", err)
	}
	if res.Item.Kind != protocol.ItemSteerMessage || res.Item.TurnID != turnID {
		t.Fatalf("steer result = %+v", res)
	}
	var created *protocol.SessionEvent
	for created == nil {
		select {
		case ev := <-c.Events():
			if ev.Kind == protocol.EventMessageCreated && ev.ItemID == res.Item.ID {
				created = &ev
			}
		case <-ctx.Done():
			t.Fatal("subscription never carried the steer message")
		}
	}
	if created.Seq != res.LastSeq || created.TurnID != turnID {
		t.Fatalf("message.created = %+v, want seq %d", *created, res.LastSeq)
	}
	snap, err := c.GetSession(ctx, protocol.SessionGetParams{SessionID: sess.ID})
	if err != nil || snap.Items[len(snap.Items)-1].ID != res.Item.ID {
		t.Fatalf("snapshot lacks the steer item: %v %+v", err, snap.Items)
	}

	// A session whose provider cannot steer is refused by name, before anything is journaled.
	pi, err := c.CreateSession(ctx, protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi})
	if err != nil {
		t.Fatalf("CreateSession pi: %v", err)
	}
	if _, err := c.SteerTurn(ctx, protocol.TurnSteerParams{SessionID: pi.ID, Text: "x"}); !errors.As(err, &rpcErr) || rpcErr.Code != protocol.ErrCodeNotFound {
		t.Fatalf("steer without a turn: %v", err)
	}
	if _, err := c.StartTurn(ctx, protocol.TurnStartParams{SessionID: pi.ID, Input: protocol.TurnInput{Text: "echo ok"}}); err != nil {
		t.Fatalf("StartTurn pi: %v", err)
	}
	for ev := range c.Events() {
		if ev.Kind == protocol.EventApprovalRequested && ev.SessionID == pi.ID {
			break
		}
	}
	if _, err := c.SteerTurn(ctx, protocol.TurnSteerParams{SessionID: pi.ID, Text: "x"}); !errors.As(err, &rpcErr) || rpcErr.Code != protocol.ErrCodeInvalidParams || !strings.Contains(rpcErr.Message, "steer") {
		t.Fatalf("steer of a provider without the capability: %v", err)
	}
	piSnap, err := c.GetSession(ctx, protocol.SessionGetParams{SessionID: pi.ID})
	if err != nil {
		t.Fatalf("GetSession pi: %v", err)
	}
	for _, it := range piSnap.Items {
		if it.Kind == protocol.ItemSteerMessage {
			t.Fatal("a refused steer was journaled")
		}
	}
}
