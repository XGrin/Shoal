package engine

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/harness/acp"
	"github.com/XGrin/Shoal/internal/protocol"
)

type steerableTestAdapter struct {
	provider   protocol.Provider
	steerable  bool
	startBlock chan struct{}
	startHit   chan struct{}
	mu         sync.Mutex
	sess       *steerableTestSession
}

func (a *steerableTestAdapter) Provider() protocol.Provider { return a.provider }
func (a *steerableTestAdapter) Capabilities() protocol.Capabilities {
	return protocol.Capabilities{
		Provider:        a.provider,
		Available:       true,
		Cancel:          true,
		Streaming:       true,
		Steering:        a.steerable,
		PermissionModes: []protocol.PermissionMode{protocol.PermAsk, protocol.PermWorkspaceWrite},
	}
}
func (a *steerableTestAdapter) Start(ctx context.Context, _ harness.StartOptions) (harness.Session, error) {
	if a.startHit != nil {
		select {
		case a.startHit <- struct{}{}:
		default:
		}
	}
	if a.startBlock != nil {
		select {
		case <-a.startBlock:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	s := &steerableTestSession{
		events:  make(chan harness.Event, 16),
		promptC: make(chan harness.PromptInput, 4),
		outcome: harness.SteerInjected,
	}
	a.mu.Lock()
	a.sess = s
	a.mu.Unlock()
	if a.steerable {
		return s, nil
	}
	return nonSteerableWrapper{s}, nil
}
func (a *steerableTestAdapter) Resume(ctx context.Context, opts harness.ResumeOptions) (harness.Session, error) {
	return a.Start(ctx, opts.StartOptions)
}

type nonSteerableWrapper struct {
	inner *steerableTestSession
}

func (w nonSteerableWrapper) ProviderSessionID() string { return w.inner.ProviderSessionID() }
func (w nonSteerableWrapper) Prompt(ctx context.Context, in harness.PromptInput) error {
	return w.inner.Prompt(ctx, in)
}
func (w nonSteerableWrapper) Cancel(ctx context.Context) error { return w.inner.Cancel(ctx) }
func (w nonSteerableWrapper) RespondApproval(ctx context.Context, id string, ok bool) error {
	return w.inner.RespondApproval(ctx, id, ok)
}
func (w nonSteerableWrapper) Events() <-chan harness.Event { return w.inner.Events() }
func (w nonSteerableWrapper) Close() error                 { return w.inner.Close() }

type steerableTestSession struct {
	events  chan harness.Event
	promptC chan harness.PromptInput

	mu          sync.Mutex
	steers      []harness.PromptInput
	cancelCount int
	outcome     harness.SteerOutcome
	closed      bool
}

func (s *steerableTestSession) ProviderSessionID() string { return "prov-steer-1" }
func (s *steerableTestSession) Prompt(_ context.Context, in harness.PromptInput) error {
	s.promptC <- in
	return nil
}
func (s *steerableTestSession) Cancel(_ context.Context) error {
	s.mu.Lock()
	s.cancelCount++
	s.mu.Unlock()
	return nil
}
func (s *steerableTestSession) RespondApproval(_ context.Context, _ string, _ bool) error { return nil }
func (s *steerableTestSession) Events() <-chan harness.Event                              { return s.events }
func (s *steerableTestSession) Close() error {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.events)
	}
	s.mu.Unlock()
	return nil
}
func (s *steerableTestSession) Steer(_ context.Context, in harness.PromptInput) (harness.SteerOutcome, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.steers = append(s.steers, in)
	return s.outcome, nil
}

func TestSteerTurn(t *testing.T) {
	codexAd := &steerableTestAdapter{provider: protocol.ProviderCodex, steerable: true}
	acpAd := &steerableTestAdapter{provider: protocol.ProviderACP, steerable: false}

	eng, err := Open(Config{
		DataDir:  t.TempDir(),
		Adapters: []harness.Adapter{codexAd, acpAd},
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	hello := eng.Hello()
	if !slices.Contains(hello.Features, protocol.FeatureTurnSteer) {
		t.Fatalf("Hello().Features = %v, want %q", hello.Features, protocol.FeatureTurnSteer)
	}
	// Verify real Claude ACP adapter reports Steering == false.
	if acp.NewClaudeAdapter("").Capabilities().Steering {
		t.Fatal("Claude ACP adapter must report Steering == false")
	}

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "repo", RootPath: t.TempDir()})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderCodex,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Steering an idle session returns prompt_required.
	idleRes, err := eng.SteerTurn(ctx, "client-1", protocol.TurnSteerParams{
		SessionID: sess.ID,
		RequestID: "req-1",
		Input:     protocol.TurnInput{Text: "hello"},
	})
	if err != nil || idleRes.Outcome != protocol.SteerOutcomePromptRequired {
		t.Fatalf("SteerTurn(idle) = (%+v, %v), want prompt_required", idleRes, err)
	}

	sub, err := eng.Subscribe(sess.ID, 0)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Close()

	// Start a turn with the same request_id to verify prompt_required did not lock dedup.
	startRes, err := eng.StartTurn(ctx, "client-1", protocol.TurnStartParams{
		SessionID: sess.ID,
		RequestID: "req-1",
		Input:     protocol.TurnInput{Text: "initial prompt"},
	})
	if err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	// Wait until Prompt reaches the fake provider session so liveSession is active.
	deadline := time.Now().Add(3 * time.Second)
	for {
		codexAd.mu.Lock()
		ps := codexAd.sess
		codexAd.mu.Unlock()
		if ps != nil {
			select {
			case <-ps.promptC:
				goto running
			case <-time.After(10 * time.Millisecond):
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for provider Prompt")
		}
		time.Sleep(10 * time.Millisecond)
	}
running:
	steerParams := protocol.TurnSteerParams{
		SessionID: sess.ID,
		RequestID: "req-steer-1",
		Input:     protocol.TurnInput{Text: "use storage package instead"},
	}
	steerRes, err := eng.SteerTurn(ctx, "client-1", steerParams)
	if err != nil {
		t.Fatalf("SteerTurn(active): %v", err)
	}
	if steerRes.Outcome != protocol.SteerOutcomeInjected || steerRes.TurnID != startRes.Turn.ID {
		t.Fatalf("SteerTurn(active) = %+v, want injected on %s", steerRes, startRes.Turn.ID)
	}

	// Retry with the same request_id must deduplicate without calling Steer twice.
	replayRes, err := eng.SteerTurn(ctx, "client-1", steerParams)
	if err != nil || replayRes != steerRes {
		t.Fatalf("SteerTurn(replay) = (%+v, %v), want %+v", replayRes, err, steerRes)
	}

	codexAd.sess.mu.Lock()
	steerCount := len(codexAd.sess.steers)
	cancelCount := codexAd.sess.cancelCount
	codexAd.sess.mu.Unlock()
	if steerCount != 1 || cancelCount != 0 {
		t.Fatalf("provider calls: steers=%d cancels=%d, want steers=1 cancels=0", steerCount, cancelCount)
	}

	// Verify message.created event was published for the steered message.
	foundSteerEv := false
	evDeadline := time.After(2 * time.Second)
	for !foundSteerEv {
		select {
		case ev := <-sub.Events:
			if ev.Kind == protocol.EventMessageCreated && ev.TurnID == startRes.Turn.ID {
				var item protocol.Item
				if json.Unmarshal(ev.Payload, &item) == nil && item.Kind == protocol.ItemUserMessage {
					var p protocol.MessagePayload
					if json.Unmarshal(item.Payload, &p) == nil && p.Text == "use storage package instead" {
						foundSteerEv = true
					}
				}
			}
		case <-evDeadline:
			t.Fatal("timed out waiting for steered message.created event")
		}
	}

	// When provider returns SteerPromptRequired while the store still has an active
	// turn, Engine returns ErrSteerUnavailable (not prompt_required) so callers do
	// not immediately hit ErrSessionBusy on turn.start.
	codexAd.sess.mu.Lock()
	codexAd.sess.outcome = harness.SteerPromptRequired
	codexAd.sess.mu.Unlock()
	if _, err := eng.SteerTurn(ctx, "client-1", protocol.TurnSteerParams{
		SessionID: sess.ID,
		RequestID: "req-steer-race",
		Input:     protocol.TurnInput{Text: "late steer"},
	}); !errors.Is(err, ErrSteerUnavailable) {
		t.Fatalf("SteerTurn(provider prompt_required while store active) error = %v, want ErrSteerUnavailable", err)
	}

	// When CancelTurn has been requested while the turn is still active in store,
	// SteerTurn must return ErrSteerUnavailable rather than prompt_required.
	if _, err := eng.CancelTurn(ctx, sess.ID, ""); err != nil {
		t.Fatalf("CancelTurn: %v", err)
	}
	if _, err := eng.SteerTurn(ctx, "client-1", protocol.TurnSteerParams{
		SessionID: sess.ID,
		RequestID: "req-steer-cancelling",
		Input:     protocol.TurnInput{Text: "steer during cancel"},
	}); !errors.Is(err, ErrSteerUnavailable) {
		t.Fatalf("SteerTurn(cancelling) error = %v, want ErrSteerUnavailable", err)
	}
	// Once the turn actually finishes in store, SteerTurn returns prompt_required.
	codexAd.sess.events <- harness.Event{Kind: harness.EventTurnCancelled}
	idleDeadline := time.Now().Add(3 * time.Second)
	for {
		cur, err := eng.store.GetSession(sess.ID)
		if err == nil && cur.ActiveTurnID == "" {
			break
		}
		if time.Now().After(idleDeadline) {
			t.Fatal("timed out waiting for turn cancellation to commit")
		}
		time.Sleep(10 * time.Millisecond)
	}
	afterCancelRes, err := eng.SteerTurn(ctx, "client-1", protocol.TurnSteerParams{
		SessionID: sess.ID,
		RequestID: "req-steer-cancelling",
		Input:     protocol.TurnInput{Text: "steer after cancel"},
	})
	if err != nil || afterCancelRes.Outcome != protocol.SteerOutcomePromptRequired {
		t.Fatalf("SteerTurn(after cancel) = (%+v, %v), want prompt_required", afterCancelRes, err)
	}

	// Non-steerable provider (ACP) returns ErrSteerUnsupported.
	acpSess, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderACP,
	})
	if err != nil {
		t.Fatalf("CreateSession(ACP): %v", err)
	}
	if _, err := eng.StartTurn(ctx, "client-1", protocol.TurnStartParams{
		SessionID: acpSess.ID,
		Input:     protocol.TurnInput{Text: "acp prompt"},
	}); err != nil {
		t.Fatalf("StartTurn(ACP): %v", err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for {
		acpAd.mu.Lock()
		ps := acpAd.sess
		acpAd.mu.Unlock()
		if ps != nil {
			select {
			case <-ps.promptC:
				goto acpRunning
			case <-time.After(10 * time.Millisecond):
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for ACP provider Prompt")
		}
		time.Sleep(10 * time.Millisecond)
	}
acpRunning:
	if _, err := eng.SteerTurn(ctx, "client-1", protocol.TurnSteerParams{
		SessionID: acpSess.ID,
		Input:     protocol.TurnInput{Text: "try steer"},
	}); !errors.Is(err, ErrSteerUnsupported) {
		t.Fatalf("SteerTurn(ACP) error = %v, want ErrSteerUnsupported", err)
	}
}

func TestSteerTurnDuringProviderInitReturnsUnavailable(t *testing.T) {
	codexAd := &steerableTestAdapter{
		provider:   protocol.ProviderCodex,
		steerable:  true,
		startBlock: make(chan struct{}),
		startHit:   make(chan struct{}, 1),
	}
	eng, err := Open(Config{
		DataDir:  t.TempDir(),
		Adapters: []harness.Adapter{codexAd},
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() {
		select {
		case <-codexAd.startBlock:
		default:
			close(codexAd.startBlock)
		}
		_ = eng.Close()
	}()

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "repo", RootPath: t.TempDir()})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderCodex,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, err := eng.StartTurn(ctx, "client-1", protocol.TurnStartParams{
		SessionID: sess.ID,
		RequestID: "req-init-start",
		Input:     protocol.TurnInput{Text: "cold start prompt"},
	}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	select {
	case <-codexAd.startHit:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for provider Start to block")
	}

	// While provider Start is still initializing, SteerTurn must return
	// ErrSteerUnavailable (not ErrSteerUnsupported) so UI falls back to cancel-and-resend.
	_, err = eng.SteerTurn(ctx, "client-1", protocol.TurnSteerParams{
		SessionID: sess.ID,
		RequestID: "req-init-steer",
		Input:     protocol.TurnInput{Text: "steer during cold start"},
	})
	if !errors.Is(err, ErrSteerUnavailable) {
		t.Fatalf("SteerTurn(during provider init) error = %v, want ErrSteerUnavailable", err)
	}
	if errors.Is(err, ErrSteerUnsupported) {
		t.Fatalf("SteerTurn(during provider init) must not return ErrSteerUnsupported: %v", err)
	}
}
