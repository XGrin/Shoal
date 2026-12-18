package engine

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/storage"
)

// lastFakeSession returns the newest session an adapter started.
func lastFakeSession(t *testing.T, ad *fakeAdapter) *fakeSession {
	t.Helper()
	ad.mu.Lock()
	defer ad.mu.Unlock()
	if len(ad.sessions) == 0 {
		t.Fatal("adapter started no session")
	}
	return ad.sessions[len(ad.sessions)-1]
}

func fakeSteers(s *fakeSession) []string {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	return slices.Clone(s.steers)
}

// nextEvent reads one journal event off sub, checking it follows lastSeq without a gap.
func nextEvent(t *testing.T, sub *Subscription, lastSeq int64) protocol.SessionEvent {
	t.Helper()
	select {
	case ev := <-sub.Events:
		if ev.Seq != lastSeq+1 {
			t.Fatalf("event gap: prev=%d got=%d", lastSeq, ev.Seq)
		}
		return ev
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for the event after %d", lastSeq)
		return protocol.SessionEvent{}
	}
}

// waitForEvent drains sub until an event of kind arrives.
func waitForEvent(t *testing.T, sub *Subscription, kind protocol.EventKind, lastSeq int64) protocol.SessionEvent {
	t.Helper()
	for {
		ev := nextEvent(t, sub, lastSeq)
		if ev.Kind == kind {
			return ev
		}
		lastSeq = ev.Seq
	}
}

func steerItems(items []protocol.Item) []protocol.Item {
	var out []protocol.Item
	for _, it := range items {
		if it.Kind == protocol.ItemSteerMessage {
			out = append(out, it)
		}
	}
	return out
}

func TestEngineSteerTurnRoutesByCapabilityAndJournalsMessage(t *testing.T) {
	ctx := context.Background()
	steerable := &fakeAdapter{provider: protocol.ProviderPi, steer: true}
	plain := &fakeAdapter{provider: protocol.ProviderCodex}
	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{steerable, plain}})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()
	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "Shoal", RootPath: t.TempDir()})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	newSession := func(provider protocol.Provider) protocol.Session {
		sess, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: provider})
		if err != nil {
			t.Fatalf("CreateSession: %v", err)
		}
		return sess
	}
	snapshotItems := func(sessionID string) []protocol.Item {
		snap, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sessionID})
		if err != nil {
			t.Fatalf("GetSessionSnapshot: %v", err)
		}
		return snap.Items
	}

	sess := newSession(protocol.ProviderPi)
	sub, err := eng.Subscribe(sess.ID, 0)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Close()
	turn, err := eng.StartTurn(ctx, "client", protocol.TurnStartParams{SessionID: sess.ID, Input: protocol.TurnInput{Text: "approve-flow"}})
	if err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	if _, err := eng.SteerTurn(ctx, protocol.TurnSteerParams{SessionID: sess.ID, Text: "  "}); !errors.Is(err, storage.ErrInvalidInput) {
		t.Fatalf("empty steer: got %v", err)
	}
	if _, err := eng.SteerTurn(ctx, protocol.TurnSteerParams{SessionID: sess.ID, TurnID: "turn-other", Text: "x"}); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("steer naming another turn: got %v", err)
	}

	// The provider is mid-turn, waiting for its approval, when the message arrives.
	approval := waitForEvent(t, sub, protocol.EventApprovalRequested, 0)
	res, err := eng.SteerTurn(ctx, protocol.TurnSteerParams{SessionID: sess.ID, TurnID: turn.Turn.ID, Text: " 别改测试，只改实现 "})
	if err != nil {
		t.Fatalf("SteerTurn: %v", err)
	}
	piSession := lastFakeSession(t, steerable)
	if steers := fakeSteers(piSession); len(steers) != 1 || steers[0] != "别改测试，只改实现" {
		t.Fatalf("provider steers = %q", steers)
	}
	items := snapshotItems(sess.ID)
	steered := steerItems(items)
	if len(steered) != 1 || steered[0].TurnID != turn.Turn.ID || steered[0].Status != "completed" {
		t.Fatalf("steer item missing from the turn: %+v", items)
	}
	var payload protocol.MessagePayload
	if err := json.Unmarshal(steered[0].Payload, &payload); err != nil || payload.Text != "别改测试，只改实现" {
		t.Fatalf("steer item payload = %s (%v)", steered[0].Payload, err)
	}
	if items[0].Kind != protocol.ItemUserMessage || items[len(items)-1].ID != steered[0].ID {
		t.Fatalf("the steer item must sit after the prompt at the point it was sent: %+v", items)
	}
	if res.Item.ID != steered[0].ID || res.Item.Kind != protocol.ItemSteerMessage {
		t.Fatalf("result item = %+v, want the journaled steer item", res.Item)
	}
	created := waitForEvent(t, sub, protocol.EventMessageCreated, approval.Seq)
	if created.ItemID != steered[0].ID || created.TurnID != turn.Turn.ID || created.Seq != res.LastSeq {
		t.Fatalf("message.created = %+v, result seq %d", created, res.LastSeq)
	}

	// A provider without the capability refuses before its session is asked.
	codex := newSession(protocol.ProviderCodex)
	codexSub, err := eng.Subscribe(codex.ID, 0)
	if err != nil {
		t.Fatalf("Subscribe codex: %v", err)
	}
	defer codexSub.Close()
	if _, err := eng.StartTurn(ctx, "client", protocol.TurnStartParams{SessionID: codex.ID, Input: protocol.TurnInput{Text: "approve-flow"}}); err != nil {
		t.Fatalf("StartTurn codex: %v", err)
	}
	waitForEvent(t, codexSub, protocol.EventApprovalRequested, 0)
	if _, err := eng.SteerTurn(ctx, protocol.TurnSteerParams{SessionID: codex.ID, Text: "x"}); !errors.Is(err, harness.ErrSteerUnsupported) {
		t.Fatalf("expected ErrSteerUnsupported, got %v", err)
	}
	if steers := fakeSteers(lastFakeSession(t, plain)); len(steers) != 0 {
		t.Fatalf("the codex session was asked to steer: %q", steers)
	}

	// A turn accepted but not yet running on its agent cannot take the message.
	pending := newSession(protocol.ProviderPi)
	if _, _, _, _, err := eng.store.StartUserTurn("client", protocol.TurnStartParams{SessionID: pending.ID, Input: protocol.TurnInput{Text: "later"}}); err != nil {
		t.Fatalf("StartUserTurn: %v", err)
	}
	if _, err := eng.SteerTurn(ctx, protocol.TurnSteerParams{SessionID: pending.ID, Text: "x"}); !errors.Is(err, ErrTurnNotStarted) {
		t.Fatalf("expected ErrTurnNotStarted, got %v", err)
	}

	// A delivery the provider refuses leaves nothing in the transcript.
	piSession.closeMu.Lock()
	piSession.steerErr = errors.New("pi steer failed")
	piSession.closeMu.Unlock()
	before := len(snapshotItems(sess.ID))
	if _, err := eng.SteerTurn(ctx, protocol.TurnSteerParams{SessionID: sess.ID, Text: "lost"}); err == nil || !strings.Contains(err.Error(), "pi steer failed") {
		t.Fatalf("expected the provider's refusal, got %v", err)
	}
	if got := len(snapshotItems(sess.ID)); got != before {
		t.Fatalf("a refused steer was journaled: %d items, want %d", got, before)
	}

	// A cancel on its way ends the turn the message would go into.
	eng.liveMu.Lock()
	eng.cancelPending[turn.Turn.ID] = true
	eng.liveMu.Unlock()
	if _, err := eng.SteerTurn(ctx, protocol.TurnSteerParams{SessionID: sess.ID, Text: "x"}); !errors.Is(err, ErrTurnCancelling) {
		t.Fatalf("expected ErrTurnCancelling, got %v", err)
	}
	eng.liveMu.Lock()
	delete(eng.cancelPending, turn.Turn.ID)
	eng.liveMu.Unlock()

	// Once the turn is over there is nothing to steer.
	snap, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID})
	if err != nil || len(snap.PendingApprovals) != 1 {
		t.Fatalf("pending approvals = %+v (%v)", snap.PendingApprovals, err)
	}
	if _, err := eng.RespondApproval(ctx, "client", protocol.ApprovalRespondParams{SessionID: sess.ID, ApprovalID: snap.PendingApprovals[0].ID, Approve: true}); err != nil {
		t.Fatalf("RespondApproval: %v", err)
	}
	waitForEvent(t, sub, protocol.EventTurnFinished, created.Seq)
	if _, err := eng.SteerTurn(ctx, protocol.TurnSteerParams{SessionID: sess.ID, Text: "x"}); !errors.Is(err, ErrNoActiveTurn) {
		t.Fatalf("expected ErrNoActiveTurn, got %v", err)
	}
	if _, err := eng.SteerTurn(ctx, protocol.TurnSteerParams{SessionID: "sess-missing", Text: "x"}); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("unknown session: got %v", err)
	}
}
