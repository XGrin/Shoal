package engine

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

type authFakeAdapter struct {
	provider  protocol.Provider
	mu        sync.Mutex
	authState protocol.AuthState
	authLabel string
	sessions  []*authFakeSession
}

func (a *authFakeAdapter) Provider() protocol.Provider { return a.provider }

func (a *authFakeAdapter) Capabilities() protocol.Capabilities {
	a.mu.Lock()
	defer a.mu.Unlock()
	spec := protocol.ProviderDefaults(a.provider)
	return protocol.Capabilities{
		Provider:           a.provider,
		Available:          true,
		AuthState:          a.authState,
		AuthLabel:          a.authLabel,
		LoginCommand:       spec.LoginCommand,
		LogoutCommand:      spec.LogoutCommand,
		RecommendedVersion: spec.RecommendedVersion,
		PermissionModes:    []protocol.PermissionMode{protocol.PermAsk, protocol.PermWorkspaceWrite},
		Resume:             true,
		Cancel:             true,
		Streaming:          true,
	}
}

func (a *authFakeAdapter) InvalidateCache() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.authState == protocol.AuthExpired {
		a.authState = protocol.AuthAuthenticated
	}
}

func (a *authFakeAdapter) UpdateAuthState(state protocol.AuthState, label string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.authState = state.Normalized()
	a.authLabel = protocol.SanitizeAuthLabel(label)
}

func (a *authFakeAdapter) ClearExpiredAuth() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.authState == protocol.AuthExpired {
		a.authState = protocol.AuthAuthenticated
	}
}

func (a *authFakeAdapter) Start(_ context.Context, _ harness.StartOptions) (harness.Session, error) {
	s := &authFakeSession{id: "auth-sess-1", events: make(chan harness.Event, 16)}
	a.mu.Lock()
	a.sessions = append(a.sessions, s)
	a.mu.Unlock()
	return s, nil
}

func (a *authFakeAdapter) Resume(ctx context.Context, opts harness.ResumeOptions) (harness.Session, error) {
	return a.Start(ctx, opts.StartOptions)
}

type authFakeSession struct {
	id     string
	events chan harness.Event
	mu     sync.Mutex
	closed bool
}

func (s *authFakeSession) ProviderSessionID() string    { return s.id }
func (s *authFakeSession) Events() <-chan harness.Event { return s.events }
func (s *authFakeSession) Cancel(context.Context) error { return nil }
func (s *authFakeSession) RespondApproval(context.Context, string, bool) error {
	return nil
}
func (s *authFakeSession) emit(ev harness.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.events <- ev
	}
}
func (s *authFakeSession) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.closed = true
		close(s.events)
	}
	return nil
}
func (s *authFakeSession) Prompt(_ context.Context, input harness.PromptInput) error {
	go func() {
		switch input.Text {
		case "trigger-401":
			s.emit(harness.Event{Kind: harness.EventTurnFailed, Error: "401 Unauthorized: token expired"})
		case "trigger-auth-push":
			s.emit(harness.Event{
				Kind:      harness.EventAuthStatusUpdated,
				AuthState: protocol.AuthUnauthenticated,
			})
			s.emit(harness.Event{Kind: harness.EventTurnCompleted})
		default:
			s.emit(harness.Event{Kind: harness.EventMessageCompleted, ItemID: "m1", Text: "ok"})
			s.emit(harness.Event{Kind: harness.EventTurnCompleted})
		}
	}()
	return nil
}

func TestAuthFakeSessionDropsEventsEmittedAfterClose(t *testing.T) {
	for range 64 {
		s := &authFakeSession{id: "auth-sess-close", events: make(chan harness.Event, 16)}
		if err := s.Prompt(context.Background(), harness.PromptInput{Text: "trigger-auth-push"}); err != nil {
			t.Fatal(err)
		}
		_ = s.Close()
	}
}

func TestEngineHelloAdvertisesProviderAuthAndSyncsAuthUpdates(t *testing.T) {
	ad := &authFakeAdapter{
		provider:  protocol.ProviderCodex,
		authState: protocol.AuthAuthenticated,
		authLabel: "ChatGPT",
	}
	eng, err := Open(Config{
		DataDir:  t.TempDir(),
		Adapters: []harness.Adapter{ad},
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	hello := eng.Hello()
	if !slices.Contains(hello.Features, protocol.FeatureProviderAuth) {
		t.Fatalf("expected Hello.Features to include %q, got %v", protocol.FeatureProviderAuth, hello.Features)
	}

	updates := make(chan []protocol.Capabilities, 16)
	unsub := eng.AddHostHook(func(ev protocol.SessionEvent) {
		if ev.Kind == protocol.EventProvidersUpdated {
			var res protocol.ProviderListResult
			if json.Unmarshal(ev.Payload, &res) == nil {
				updates <- res.Providers
			}
		}
	})
	defer unsub()

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "proj", RootPath: t.TempDir()})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID:    ws.ID,
		Provider:       protocol.ProviderCodex,
		PermissionMode: protocol.PermAsk,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	waitAuthState := func(want protocol.AuthState) {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for {
			select {
			case list := <-updates:
				for _, c := range list {
					if c.Provider == protocol.ProviderCodex && c.AuthState == want {
						return
					}
				}
			case <-deadline:
				t.Fatalf("timed out waiting for EventProvidersUpdated with AuthState=%q", want)
			}
		}
	}

	// 1. Turn failing with 401 marks Codex AuthExpired and broadcasts EventProvidersUpdated.
	if _, err := eng.StartTurn(context.Background(), "test-client", protocol.TurnStartParams{
		SessionID: sess.ID,
		RequestID: "req-401",
		Input:     protocol.TurnInput{Text: "trigger-401"},
	}); err != nil {
		t.Fatalf("StartTurn 401: %v", err)
	}
	waitAuthState(protocol.AuthExpired)

	// Verify stored error notice carries provider attribution for the 401 card
	// and that turn persistence completed before EventProvidersUpdated was broadcast.
	snap, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID})
	if err != nil {
		t.Fatalf("GetSessionSnapshot: %v", err)
	}
	if snap.Session.ActiveTurnID != "" {
		t.Fatalf("expected ActiveTurnID cleared before AuthExpired broadcast, got %q", snap.Session.ActiveTurnID)
	}
	foundNotice := false
	for _, it := range snap.Items {
		if it.Kind != protocol.ItemStatusNotice {
			continue
		}
		var np protocol.NoticePayload
		if json.Unmarshal(it.Payload, &np) == nil && np.IsError && protocol.IsAuthFailureError(np.Detail) {
			if np.Provider != protocol.ProviderCodex {
				t.Fatalf("expected failed notice Provider=%q, got %q", protocol.ProviderCodex, np.Provider)
			}
			foundNotice = true
		}
	}
	if !foundNotice {
		t.Fatalf("expected persisted 401 error notice item in session snapshot")
	}

	// 2. Subsequent successful turn clears AuthExpired back to AuthAuthenticated.
	if _, err := eng.StartTurn(context.Background(), "test-client", protocol.TurnStartParams{
		SessionID: sess.ID,
		RequestID: "req-ok",
		Input:     protocol.TurnInput{Text: "ok"},
	}); err != nil {
		t.Fatalf("StartTurn ok: %v", err)
	}
	waitAuthState(protocol.AuthAuthenticated)

	// 3. Live EventAuthStatusUpdated from session broadcasts AuthUnauthenticated.
	if _, err := eng.StartTurn(context.Background(), "test-client", protocol.TurnStartParams{
		SessionID: sess.ID,
		RequestID: "req-push",
		Input:     protocol.TurnInput{Text: "trigger-auth-push"},
	}); err != nil {
		t.Fatalf("StartTurn push: %v", err)
	}
	waitAuthState(protocol.AuthUnauthenticated)
}
