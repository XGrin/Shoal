package client_test

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

type steerableClientAdapter struct {
	provider protocol.Provider
	mu       sync.Mutex
	sess     *steerableClientSession
}

func (a *steerableClientAdapter) Provider() protocol.Provider { return a.provider }
func (a *steerableClientAdapter) Capabilities() protocol.Capabilities {
	return protocol.Capabilities{
		Provider:        a.provider,
		Available:       true,
		Resume:          true,
		Cancel:          true,
		Streaming:       true,
		Steering:        true,
		PermissionModes: []protocol.PermissionMode{protocol.PermAsk, protocol.PermWorkspaceWrite},
		ModelCatalog:    protocol.ModelCatalog{{ID: "gpt-5.4"}},
	}
}
func (a *steerableClientAdapter) Start(_ context.Context, _ harness.StartOptions) (harness.Session, error) {
	s := &steerableClientSession{
		events:  make(chan harness.Event, 32),
		promptC: make(chan string, 4),
		steerC:  make(chan string, 4),
	}
	a.mu.Lock()
	a.sess = s
	a.mu.Unlock()
	return s, nil
}
func (a *steerableClientAdapter) Resume(ctx context.Context, opts harness.ResumeOptions) (harness.Session, error) {
	return a.Start(ctx, opts.StartOptions)
}

type steerableClientSession struct {
	events  chan harness.Event
	promptC chan string
	steerC  chan string

	mu     sync.Mutex
	closed bool
}

func (s *steerableClientSession) ProviderSessionID() string { return "codex-steer-e2e" }
func (s *steerableClientSession) Prompt(_ context.Context, input harness.PromptInput) error {
	s.promptC <- input.Text
	return nil
}
func (s *steerableClientSession) Cancel(_ context.Context) error { return nil }
func (s *steerableClientSession) RespondApproval(_ context.Context, _ string, _ bool) error {
	return nil
}
func (s *steerableClientSession) Events() <-chan harness.Event { return s.events }
func (s *steerableClientSession) Close() error {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.events)
	}
	s.mu.Unlock()
	return nil
}
func (s *steerableClientSession) Steer(_ context.Context, input harness.PromptInput) (harness.SteerOutcome, error) {
	s.steerC <- input.Text
	return harness.SteerInjected, nil
}

func TestEngineClientSteerTurnEndToEnd(t *testing.T) {
	ad := &steerableClientAdapter{provider: protocol.ProviderCodex}
	_, _, wsURL, tok := startTestEngineServer(t, ad)

	ec := client.NewEngineClient(client.EngineClientOptions{RPCTimeout: 5 * time.Second})
	defer ec.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ec.AddHost(client.HostConfig{
		ID:    "local",
		Name:  "Local",
		Kind:  client.HostLocal,
		URL:   wsURL,
		Token: tok,
	})
	if err := ec.ConnectHost(ctx, "local"); err != nil {
		t.Fatalf("ConnectHost: %v", err)
	}

	hosts := ec.Hosts()
	if len(hosts) != 1 || !slices.Contains(hosts[0].Features, protocol.FeatureTurnSteer) {
		t.Fatalf("expected FeatureTurnSteer on connected host, got %+v", hosts)
	}
	if !hosts[0].Capability(client.ProviderCodex).Steering {
		t.Fatalf("expected Codex Capability.Steering == true, got %+v", hosts[0].Capability(client.ProviderCodex))
	}

	ws, err := ec.AddWorkspace(ctx, "local", "repo", t.TempDir())
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := ec.CreateSession(ctx, "local", ws.ID, client.ProviderCodex, "gpt-5.4")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	key := sess.Key()

	// Idle steer returns prompt_required over WebSocket RPC.
	idleCh := make(chan struct {
		res protocol.TurnSteerResult
		err error
	}, 1)
	ec.SteerTurnAsync(ctx, key, "redirect while idle", client.SendOptions{RequestID: "req-e2e-1"}, func(res protocol.TurnSteerResult, err error) {
		idleCh <- struct {
			res protocol.TurnSteerResult
			err error
		}{res, err}
	})
	idleOut := <-idleCh
	if idleOut.err != nil || idleOut.res.Outcome != protocol.SteerOutcomePromptRequired {
		t.Fatalf("SteerTurnAsync(idle) = (%+v, %v), want prompt_required", idleOut.res, idleOut.err)
	}

	// Start a real turn with the same RequestID.
	if err := ec.SendMessage(ctx, key, "start work", client.SendOptions{RequestID: "req-e2e-1"}); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		ad.mu.Lock()
		ps := ad.sess
		ad.mu.Unlock()
		if ps != nil {
			select {
			case <-ps.promptC:
				goto active
			case <-time.After(10 * time.Millisecond):
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for provider Prompt")
		}
		time.Sleep(10 * time.Millisecond)
	}
active:
	// Steer the running turn over WebSocket RPC.
	steerCh := make(chan struct {
		res protocol.TurnSteerResult
		err error
	}, 1)
	ec.SteerTurnAsync(ctx, key, "switch to steer test", client.SendOptions{RequestID: "req-e2e-steer"}, func(res protocol.TurnSteerResult, err error) {
		steerCh <- struct {
			res protocol.TurnSteerResult
			err error
		}{res, err}
	})
	steerOut := <-steerCh
	if steerOut.err != nil || steerOut.res.Outcome != protocol.SteerOutcomeInjected {
		t.Fatalf("SteerTurnAsync(active) = (%+v, %v), want injected", steerOut.res, steerOut.err)
	}

	select {
	case got := <-ad.sess.steerC:
		if got != "switch to steer test" {
			t.Fatalf("provider received steer %q, want %q", got, "switch to steer test")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for provider Steer call")
	}
}
