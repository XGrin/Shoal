package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

// steerAsks counts how often the provider session was asked to steer, whatever it answered.
func steerAsks(s *fakeSession) int {
	return len(slices.DeleteFunc(slices.Clone(fakeCommands(s)), func(c string) bool { return c != "steer" }))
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
	if _, err := eng.SteerTurn(ctx, "client", protocol.TurnSteerParams{SessionID: sess.ID, Text: "  "}); !errors.Is(err, storage.ErrInvalidInput) {
		t.Fatalf("empty steer: got %v", err)
	}
	if _, err := eng.SteerTurn(ctx, "client", protocol.TurnSteerParams{SessionID: sess.ID, TurnID: "turn-other", Text: "x"}); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("steer naming another turn: got %v", err)
	}

	// The provider is mid-turn, waiting for its approval, when the message arrives.
	approval := waitForEvent(t, sub, protocol.EventApprovalRequested, 0)
	res, err := eng.SteerTurn(ctx, "client", protocol.TurnSteerParams{SessionID: sess.ID, TurnID: turn.Turn.ID, RequestID: "steer-1", Text: " 别改测试，只改实现 "})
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
	// The same request again replays that delivery instead of asking the provider a second time.
	replay, err := eng.SteerTurn(ctx, "client", protocol.TurnSteerParams{SessionID: sess.ID, TurnID: turn.Turn.ID, RequestID: "steer-1", Text: " 别改测试，只改实现 "})
	if err != nil || replay.Item.ID != res.Item.ID || replay.LastSeq != res.LastSeq {
		t.Fatalf("replayed steer = %+v (%v), want %+v", replay, err, res)
	}
	if steers := fakeSteers(piSession); len(steers) != 1 {
		t.Fatalf("a replayed request steered again: %q", steers)
	}
	if _, err := eng.SteerTurn(ctx, "client", protocol.TurnSteerParams{SessionID: sess.ID, TurnID: turn.Turn.ID, RequestID: "steer-1", Text: "another text"}); !errors.Is(err, storage.ErrIdempotencyConflict) {
		t.Fatalf("reused request ID with another text: got %v", err)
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
	if _, err := eng.SteerTurn(ctx, "client", protocol.TurnSteerParams{SessionID: codex.ID, Text: "x"}); !errors.Is(err, harness.ErrSteerUnsupported) {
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
	if _, err := eng.SteerTurn(ctx, "client", protocol.TurnSteerParams{SessionID: pending.ID, Text: "x"}); !errors.Is(err, ErrTurnNotStarted) {
		t.Fatalf("expected ErrTurnNotStarted, got %v", err)
	}

	// A delivery the provider refuses leaves nothing in the transcript, nor a request record
	// that would answer a later attempt with that refusal.
	piSession.closeMu.Lock()
	piSession.steerErr = fmt.Errorf("%w: pi steer failed", harness.ErrSteerRefused)
	piSession.closeMu.Unlock()
	before := len(snapshotItems(sess.ID))
	if _, err := eng.SteerTurn(ctx, "client", protocol.TurnSteerParams{SessionID: sess.ID, RequestID: "steer-2", Text: "lost"}); !errors.Is(err, harness.ErrSteerRefused) || !strings.Contains(err.Error(), "pi steer failed") {
		t.Fatalf("expected the provider's refusal, got %v", err)
	}
	if got := len(snapshotItems(sess.ID)); got != before {
		t.Fatalf("a refused steer was journaled: %d items, want %d", got, before)
	}

	// A delivery the provider never answers for is open: the message stays recorded as
	// pending, which the result reports without an error and no event announces.
	piSession.closeMu.Lock()
	piSession.steerErr = errors.New("write: broken pipe")
	piSession.closeMu.Unlock()
	unconfirmed, err := eng.SteerTurn(ctx, "client", protocol.TurnSteerParams{SessionID: sess.ID, RequestID: "steer-3", Text: "unconfirmed"})
	if err != nil || unconfirmed.Item.Status != protocol.SteerStatusPending || unconfirmed.Item.Kind != protocol.ItemSteerMessage {
		t.Fatalf("unconfirmed steer = %+v (%v), want its pending record", unconfirmed, err)
	}
	if items := steerItems(snapshotItems(sess.ID)); len(items) != 2 || items[1].ID != unconfirmed.Item.ID || items[1].Status != protocol.SteerStatusPending {
		t.Fatalf("the pending steer item = %+v", items)
	}
	select {
	case ev := <-sub.Events:
		t.Fatalf("an unconfirmed steer was announced as %+v", ev.Kind)
	case <-time.After(100 * time.Millisecond):
	}
	if asks := steerAsks(piSession); asks != 3 {
		t.Fatalf("the provider was asked %d times, want one per new request", asks)
	}
	if steers := fakeSteers(piSession); len(steers) != 1 {
		t.Fatalf("provider steers = %q, want only the message it took", steers)
	}
	// Asking about it again replays the pending record; the provider is not asked twice.
	replayPending, err := eng.SteerTurn(ctx, "client", protocol.TurnSteerParams{SessionID: sess.ID, RequestID: "steer-3", Text: "unconfirmed"})
	if err != nil || replayPending.Item.ID != unconfirmed.Item.ID || replayPending.Item.Status != protocol.SteerStatusPending {
		t.Fatalf("replayed pending steer = %+v (%v)", replayPending, err)
	}
	if asks := steerAsks(piSession); asks != 3 {
		t.Fatalf("a replayed pending request asked the provider again: %d asks", asks)
	}
	piSession.closeMu.Lock()
	piSession.steerErr = nil
	piSession.closeMu.Unlock()

	// A cancel on its way ends the turn the message would go into.
	eng.liveMu.Lock()
	eng.cancelPending[turn.Turn.ID] = true
	eng.liveMu.Unlock()
	if _, err := eng.SteerTurn(ctx, "client", protocol.TurnSteerParams{SessionID: sess.ID, Text: "x"}); !errors.Is(err, ErrTurnCancelling) {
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
	if _, err := eng.SteerTurn(ctx, "client", protocol.TurnSteerParams{SessionID: sess.ID, Text: "x"}); !errors.Is(err, ErrNoActiveTurn) {
		t.Fatalf("expected ErrNoActiveTurn, got %v", err)
	}
	// The turn is over, but a request sent again still replays its recorded outcome rather
	// than failing as a new one would, which would have the message sent twice.
	afterTurn, err := eng.SteerTurn(ctx, "client", protocol.TurnSteerParams{SessionID: sess.ID, TurnID: turn.Turn.ID, RequestID: "steer-1", Text: " 别改测试，只改实现 "})
	if err != nil || afterTurn.Item.ID != res.Item.ID || afterTurn.LastSeq != res.LastSeq {
		t.Fatalf("replay after the turn = %+v (%v), want %+v", afterTurn, err, res)
	}
	if _, err := eng.SteerTurn(ctx, "client", protocol.TurnSteerParams{SessionID: "sess-missing", Text: "x"}); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("unknown session: got %v", err)
	}
}

func fakeCommands(s *fakeSession) []string {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	return slices.Clone(s.commands)
}

// openSteeredTurn starts an engine whose Pi adapter steers, with a Pi turn parked on an
// approval so its live session is mid-turn, and returns the provider session behind it.
func openSteeredTurn(t *testing.T) (*Engine, protocol.Session, protocol.TurnStartResult, *fakeSession) {
	t.Helper()
	steerable := &fakeAdapter{provider: protocol.ProviderPi, steer: true}
	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{steerable}})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { eng.Close() })
	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "Shoal", RootPath: t.TempDir()})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	sub, err := eng.Subscribe(sess.ID, 0)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	t.Cleanup(sub.Close)
	turn, err := eng.StartTurn(context.Background(), "client", protocol.TurnStartParams{SessionID: sess.ID, Input: protocol.TurnInput{Text: "approve-flow"}})
	if err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	waitForEvent(t, sub, protocol.EventApprovalRequested, 0)
	return eng, sess, turn, lastFakeSession(t, steerable)
}

// A steer that passed the Engine's checks is still on its way to the provider when the
// cancel arrives. The provider takes the steer first, so the cancel behind it clears the
// queue with that steer in it; the message is journaled ahead of the cancellation.
func TestEngineSteerOnItsWayIsClearedByTheCancelBehindIt(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	eng, sess, turn, ps := openSteeredTurn(t)
	hold, entered := make(chan struct{}), make(chan struct{})
	ps.closeMu.Lock()
	ps.steerHold, ps.steerEntered = hold, entered
	ps.closeMu.Unlock()

	steerErr := make(chan error, 1)
	go func() {
		_, err := eng.SteerTurn(ctx, "client", protocol.TurnSteerParams{SessionID: sess.ID, TurnID: turn.Turn.ID, Text: "late"})
		steerErr <- err
	}()
	<-entered
	cancelErr := make(chan error, 1)
	go func() {
		_, err := eng.CancelTurn(ctx, sess.ID, "")
		cancelErr <- err
	}()
	select {
	case err := <-cancelErr:
		t.Fatalf("the cancel overtook the steer on its way: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	if cmds := fakeCommands(ps); len(cmds) != 0 {
		t.Fatalf("the provider saw %q before the steer was written", cmds)
	}
	close(hold)
	if err := <-steerErr; err != nil {
		t.Fatalf("SteerTurn: %v", err)
	}
	if err := <-cancelErr; err != nil {
		t.Fatalf("CancelTurn: %v", err)
	}
	if cmds := fakeCommands(ps); !slices.Equal(cmds, []string{"steer", "cancel"}) {
		t.Fatalf("provider commands = %q, want the steer written before the cancel clears its queue", cmds)
	}
	snap, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID})
	if err != nil {
		t.Fatalf("GetSessionSnapshot: %v", err)
	}
	if items := steerItems(snap.Items); len(items) != 1 || items[0].TurnID != turn.Turn.ID {
		t.Fatalf("steer items = %+v", items)
	}
}

// A steer that arrives while the cancel is interrupting the provider waits for it and is
// then refused: nothing reaches the provider after its queue was cleared, and nothing is
// journaled.
func TestEngineSteerBehindACancelIsRefused(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	eng, sess, turn, ps := openSteeredTurn(t)
	hold, entered := make(chan struct{}), make(chan struct{})
	ps.closeMu.Lock()
	ps.cancelHold, ps.cancelEntered = hold, entered
	ps.closeMu.Unlock()

	cancelErr := make(chan error, 1)
	go func() {
		_, err := eng.CancelTurn(ctx, sess.ID, "")
		cancelErr <- err
	}()
	<-entered
	steerErr := make(chan error, 1)
	go func() {
		_, err := eng.SteerTurn(ctx, "client", protocol.TurnSteerParams{SessionID: sess.ID, TurnID: turn.Turn.ID, Text: "late"})
		steerErr <- err
	}()
	select {
	case err := <-steerErr:
		close(hold)
		t.Fatalf("the steer did not wait for the cancel: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	close(hold)
	if err := <-cancelErr; err != nil {
		t.Fatalf("CancelTurn: %v", err)
	}
	if err := <-steerErr; !errors.Is(err, ErrTurnCancelling) && !errors.Is(err, ErrTurnNotStarted) {
		t.Fatalf("steer behind a cancel: got %v", err)
	}
	if cmds := fakeCommands(ps); !slices.Equal(cmds, []string{"cancel"}) {
		t.Fatalf("provider commands = %q", cmds)
	}
	if steers := fakeSteers(ps); len(steers) != 0 {
		t.Fatalf("a steer followed the cancel: %q", steers)
	}
	snap, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID})
	if err != nil {
		t.Fatalf("GetSessionSnapshot: %v", err)
	}
	if items := steerItems(snap.Items); len(items) != 0 {
		t.Fatalf("a refused steer was journaled: %+v", items)
	}
}
