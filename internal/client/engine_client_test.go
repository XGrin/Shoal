package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/engine"
	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/storage"
	"github.com/XGrin/Shoal/internal/transport"
	"github.com/coder/websocket"
)

// fakeAdapter drives deterministic streaming, tool calls, approvals, and long-running turns
// without invoking external agent binaries or cloud APIs.
type fakeAdapter struct {
	provider protocol.Provider
	mu       sync.Mutex
	models   []protocol.ModelInfo
	onPrompt func(ctx context.Context, s *fakeSession, text string)
	onResume func(string)
}

func (a *fakeAdapter) Provider() protocol.Provider { return a.provider }

func (a *fakeAdapter) Capabilities() protocol.Capabilities {
	a.mu.Lock()
	catalog := protocol.ModelCatalog(a.models).Clone()
	a.mu.Unlock()
	if len(catalog) == 0 {
		catalog = protocol.ModelCatalog{{ID: "gpt-5.4"}}
	}
	return protocol.Capabilities{
		PermissionModes: []protocol.PermissionMode{protocol.PermReadOnly, protocol.PermAsk, protocol.PermWorkspaceWrite},
		Provider:        a.provider,
		Available:       true,
		Resume:          true,
		Cancel:          true,
		Approvals:       true,
		Streaming:       true,
		ModelCatalog:    catalog,
	}
}

func (a *fakeAdapter) Start(_ context.Context, _ harness.StartOptions) (harness.Session, error) {
	return &fakeSession{
		adapter:  a,
		events:   make(chan harness.Event, 64),
		approval: make(chan bool, 4),
		cancelCh: make(chan struct{}, 4),
		id:       string(a.provider) + "-thread",
	}, nil
}

func (a *fakeAdapter) Resume(ctx context.Context, opts harness.ResumeOptions) (harness.Session, error) {
	if a.onResume != nil {
		a.onResume(opts.ProviderSessionID)
	}
	return a.Start(ctx, opts.StartOptions)
}

type fakeSession struct {
	adapter  *fakeAdapter
	id       string
	events   chan harness.Event
	approval chan bool
	cancelCh chan struct{}
	closeMu  sync.Mutex
	closed   bool
}

func (s *fakeSession) ProviderSessionID() string { return s.id }

func (s *fakeSession) Prompt(ctx context.Context, input harness.PromptInput) error {
	s.adapter.mu.Lock()
	fn := s.adapter.onPrompt
	s.adapter.mu.Unlock()
	if fn != nil {
		go fn(ctx, s, input.Text)
	}
	return nil
}

func (s *fakeSession) Cancel(_ context.Context) error {
	select {
	case s.cancelCh <- struct{}{}:
	default:
	}
	return nil
}

func (s *fakeSession) RespondApproval(_ context.Context, _ string, approve bool) error {
	select {
	case s.approval <- approve:
	default:
	}
	return nil
}

func (s *fakeSession) Events() <-chan harness.Event { return s.events }

// emit sends an event while the session is open. A prompt's goroutine can still
// be emitting when the engine closes the session, as real processes are still
// writing when they are torn down; its remaining events are dropped.
func (s *fakeSession) emit(ev harness.Event) {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	if !s.closed {
		s.events <- ev
	}
}

func (s *fakeSession) Close() error {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	if !s.closed {
		s.closed = true
		close(s.events)
	}
	return nil
}

func startTestEngineServer(t *testing.T, adapters ...harness.Adapter) (*engine.Engine, *transport.Server, string, string) {
	t.Helper()
	eng, err := engine.Open(engine.Config{
		DataDir:  t.TempDir(),
		Adapters: adapters,
	})
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	tok, err := transport.GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	ts := transport.NewTokenStore()
	ts.AddHash("test-desktop", "test-desktop", transport.HashToken(tok))
	srv := transport.NewServer(eng, ts, transport.ServerOptions{LoopbackOnly: true})
	wsURL, err := srv.Start("127.0.0.1:0")
	if err != nil {
		_ = eng.Close()
		t.Fatalf("srv.Start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = srv.Close(ctx)
		cancel()
		_ = eng.Close()
	})
	return eng, srv, wsURL, tok
}

func waitFor(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestEngineClientSwitchesProviderInOneConversation(t *testing.T) {
	type prompt struct {
		provider protocol.Provider
		text     string
	}
	prompts := make(chan prompt, 4)
	resumed := make(chan string, 2)
	adapter := func(provider protocol.Provider) *fakeAdapter {
		return &fakeAdapter{provider: provider, onResume: func(id string) { resumed <- id }, onPrompt: func(_ context.Context, s *fakeSession, text string) {
			prompts <- prompt{provider, text}
			if provider == protocol.ProviderPi {
				s.emit(harness.Event{Kind: harness.EventContextUsage, Usage: protocol.ContextUsage{Window: 400000}})
				s.emit(harness.Event{Kind: harness.EventToolCompleted, ItemID: "read", Tool: &harness.ToolInfo{
					ToolCallID: "read", Name: "Read", Output: "RAW_TOOL_OUTPUT", Status: "completed",
				}})
				s.emit(harness.Event{Kind: harness.EventThinkingCompleted, ItemID: "thought", Text: "RAW_REASONING"})
			}
			s.emit(harness.Event{Kind: harness.EventMessageCompleted, ItemID: "answer", Text: "reply from " + string(provider)})
			s.emit(harness.Event{Kind: harness.EventTurnCompleted})
		}}
	}
	eng, _, url, token := startTestEngineServer(t, adapter(protocol.ProviderPi), adapter(protocol.ProviderCodex))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c := client.NewEngineClient(client.EngineClientOptions{DeltaCoalesce: -1})
	defer c.Close()
	c.AddHost(client.HostConfig{ID: "local", Name: "Test", Kind: client.HostLocal, URL: url, Token: token})
	if err := c.ConnectHost(ctx, "local"); err != nil {
		t.Fatal(err)
	}
	ws, err := c.AddWorkspace(ctx, "local", "test", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	session, err := c.CreateSession(ctx, "local", ws.ID, client.ProviderPi, "")
	if err != nil {
		t.Fatal(err)
	}
	key := session.Key()
	send := func(provider client.Provider, text string, count int) string {
		t.Helper()
		if err := c.SendMessage(ctx, key, text, client.SendOptions{Provider: provider}); err != nil {
			t.Fatal(err)
		}
		var got prompt
		select {
		case got = <-prompts:
		case <-ctx.Done():
			t.Fatal("target Agent did not receive the prompt")
		}
		if client.Provider(got.provider) != provider {
			t.Fatalf("prompt went to %s, want %s", got.provider, provider)
		}
		waitFor(t, 2*time.Second, "completed provider turn", func() bool {
			sess, items, _, err := c.SessionDetail(key)
			if err != nil || sess.State != client.SessionIdle || sess.Provider != provider {
				return false
			}
			n := 0
			for _, item := range items {
				if item.Kind == client.ItemUserMessage {
					n++
				}
			}
			return n == count
		})
		if current, _, _, err := c.SessionDetail(key); err != nil || current.Usage.Valid() != (provider == client.ProviderPi) {
			t.Fatalf("usage crossed provider boundary: %v", err)
		}
		return got.text
	}
	if got := send(client.ProviderPi, "first user message", 1); got != "first user message" {
		t.Fatal("an empty conversation should start without extra context")
	}
	got := send(client.ProviderCodex, "question for Codex", 2)
	if !strings.Contains(got, "first user message") || !strings.Contains(got, "reply from pi") ||
		strings.Contains(got, "RAW_TOOL_OUTPUT") || strings.Contains(got, "RAW_REASONING") {
		t.Fatalf("unexpected handoff to Codex: %q", got)
	}
	got = send(client.ProviderPi, "question for Pi", 3)
	if !strings.Contains(got, "question for Codex") || !strings.Contains(got, "reply from codex") ||
		strings.Contains(got, "first user message") {
		t.Fatalf("unexpected catch-up on return to Pi: %q", got)
	}
	select {
	case id := <-resumed:
		if id != "pi-thread" {
			t.Fatalf("resumed native thread %q, want Pi thread", id)
		}
	default:
		t.Fatal("Pi did not resume its previous thread")
	}
	if id, seen, err := eng.Store().ProviderThread(key.SessionID, protocol.ProviderCodex); err != nil || id != "codex-thread" || seen == 0 {
		t.Fatalf("Codex thread not retained: id=%q seen=%d err=%v", id, seen, err)
	}
	if sessions := c.Sessions("local", ws.ID); len(sessions) != 1 || sessions[0].ID != key.SessionID {
		t.Fatalf("provider switch changed the conversation: %+v", sessions)
	}
	child, err := c.Delegate(ctx, key, client.DelegationOptions{
		Provider: client.ProviderCodex, Task: "Summarize the workspace", PermissionMode: client.PermReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	if child.ParentSessionID != key.SessionID || child.PermissionMode != client.PermReadOnly {
		t.Fatalf("unexpected delegated conversation: %+v", child)
	}
	select {
	case turn := <-prompts:
		if turn.provider != protocol.ProviderCodex || !strings.Contains(turn.text, "question for Pi") ||
			!strings.HasSuffix(turn.text, "Summarize the workspace") {
			t.Fatalf("unexpected delegated prompt: %+v", turn)
		}
	case <-ctx.Done():
		t.Fatal("delegated prompt did not reach the child runtime")
	}
	waitFor(t, 2*time.Second, "delegation completion in parent", func() bool {
		_, items, _, err := c.SessionDetail(key)
		if err != nil {
			return false
		}
		for _, item := range items {
			if item.Notice != nil && item.Notice.ChildSessionID == child.ID && item.Notice.Detail == "completed" {
				return true
			}
		}
		return false
	})
	if sessions := c.Sessions("local", ws.ID); len(sessions) != 2 {
		t.Fatalf("expected one parent and one child directory entry, got %+v", sessions)
	}
	if got := send(client.ProviderPi, "Use the delegated result", 4); !strings.Contains(got, "Delegated task") {
		t.Fatalf("parent's next turn did not receive the delegated result: %q", got)
	}
}

func TestEngineClientStreamingApprovalAndSurvivesUIClose(t *testing.T) {
	continueAfterClose := make(chan struct{})
	turnStarted := make(chan struct{}, 2)

	ad := &fakeAdapter{
		provider: protocol.ProviderCodex,
		onPrompt: func(_ context.Context, s *fakeSession, text string) {
			if strings.Contains(text, "approval-flow") {
				s.emit(harness.Event{
					Kind: harness.EventToolStarted,
					Tool: &harness.ToolInfo{
						ToolCallID: "tool-1",
						Name:       "Run",
						Summary:    "go test ./...",
						Command:    "go test ./...",
						Status:     "running",
					},
				})
				s.emit(harness.Event{
					Kind: harness.EventApprovalRequested,
					Approval: &harness.ApprovalRequest{
						CorrelationID: "corr-1",
						ToolName:      "Run",
						Command:       "go test ./...",
						Reason:        "Verify workspace tests",
						Risk:          "high",
					},
				})
				approved := <-s.approval
				if !approved {
					s.emit(harness.Event{Kind: harness.EventTurnCancelled})
					return
				}
				exitZero := 0
				s.emit(harness.Event{
					Kind: harness.EventToolCompleted,
					Tool: &harness.ToolInfo{
						ToolCallID: "tool-1",
						Name:       "Run",
						Summary:    "go test ./...",
						Command:    "go test ./...",
						Output:     "PASS ok 1.2s",
						Status:     "completed",
						ExitCode:   &exitZero,
					},
				})
				s.emit(harness.Event{Kind: harness.EventMessageDelta, ItemID: "m1", Text: "Hello "})
				s.emit(harness.Event{Kind: harness.EventMessageDelta, ItemID: "m1", Text: "world!"})
				s.emit(harness.Event{Kind: harness.EventMessageCompleted, ItemID: "m1", Text: "Hello world!"})
				s.emit(harness.Event{Kind: harness.EventTurnCompleted})
				return
			}

			// Long-running turn that finishes AFTER the first UI client closes.
			turnStarted <- struct{}{}
			<-continueAfterClose
			s.emit(harness.Event{Kind: harness.EventMessageDelta, ItemID: "m2", Text: "Completed while UI was closed."})
			s.emit(harness.Event{Kind: harness.EventMessageCompleted, ItemID: "m2", Text: "Completed while UI was closed."})
			s.emit(harness.Event{Kind: harness.EventTurnCompleted})
		},
	}

	_, _, wsURL, tok := startTestEngineServer(t, ad)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Client 1: connect, add workspace, create session, run streaming + tool + approval turn.
	c1 := client.NewEngineClient(client.EngineClientOptions{
		PageSize:      50,
		DeltaCoalesce: -1, // immediate delivery for deterministic assertions
	})
	c1.AddHost(client.HostConfig{
		ID:    "local",
		Name:  "Local Test",
		Kind:  client.HostLocal,
		URL:   wsURL,
		Token: tok,
	})
	if err := c1.ConnectHost(ctx, "local"); err != nil {
		t.Fatalf("ConnectHost c1: %v", err)
	}

	hosts := c1.Hosts()
	if len(hosts) != 1 || hosts[0].ConnState != client.ConnConnected || len(hosts[0].Providers) != 1 || !hosts[0].Providers[0].Available {
		t.Fatalf("unexpected connected host metadata: %+v", hosts)
	}

	ws, err := c1.AddWorkspace(ctx, "local", "shoal", t.TempDir())
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := c1.CreateSession(ctx, "local", ws.ID, client.ProviderCodex, "gpt-5.4")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	key := sess.Key()

	if _, _, _, err := c1.SessionDetail(key); err != nil {
		t.Fatalf("SessionDetail: %v", err)
	}
	if err := c1.SendMessage(ctx, key, "run approval-flow", client.SendOptions{
		Provider:       client.ProviderCodex,
		Model:          "gpt-5.4",
		PermissionMode: client.PermAsk,
	}); err != nil {
		t.Fatalf("SendMessage 1: %v", err)
	}

	// Wait for pending approval to arrive.
	var approvalID string
	waitFor(t, 4*time.Second, "pending approval", func() bool {
		s, items, _, err := c1.SessionDetail(key)
		if err != nil || s.State != client.SessionWaitingApproval {
			return false
		}
		for _, it := range items {
			if it.Kind == client.ItemApproval && it.Approval != nil && it.Approval.Decision == client.ApprovalPending {
				approvalID = it.Approval.ID
				return true
			}
		}
		return false
	})

	// Approve command and verify tool output + assistant reply complete cleanly.
	if err := c1.ResolveApproval(ctx, key, approvalID, true); err != nil {
		t.Fatalf("ResolveApproval: %v", err)
	}

	waitFor(t, 4*time.Second, "turn 1 completed", func() bool {
		s, items, _, err := c1.SessionDetail(key)
		if err != nil || s.State != client.SessionIdle {
			return false
		}
		var sawToolOutput, sawAssistant bool
		for _, it := range items {
			if it.Kind == client.ItemToolCall && it.Tool != nil && it.Tool.Output == "PASS ok 1.2s" && it.Tool.Status == client.ToolDone && it.Tool.ExitCode != nil && *it.Tool.ExitCode == 0 {
				sawToolOutput = true
			}
			if it.Kind == client.ItemAssistantMessage && it.Markdown == "Hello world!" && !it.Streaming {
				sawAssistant = true
			}
		}
		return sawToolOutput && sawAssistant
	})

	// Start turn 2, then CLOSE Client 1 (simulating closing the desktop app window).
	if err := c1.SendMessage(ctx, key, "background-after-close", client.SendOptions{Provider: client.ProviderCodex}); err != nil {
		t.Fatalf("SendMessage 2: %v", err)
	}
	<-turnStarted
	if err := c1.Close(); err != nil {
		t.Fatalf("c1.Close: %v", err)
	}

	// Engine MUST keep running after UI closed and finish turn 2 cleanly.
	close(continueAfterClose)

	// Reopen a fresh Client 2 against the same running Engine and verify all history is intact.
	c2 := client.NewEngineClient(client.EngineClientOptions{PageSize: 50, DeltaCoalesce: -1})
	defer c2.Close()
	c2.AddHost(client.HostConfig{
		ID:    "local",
		Name:  "Local Test",
		Kind:  client.HostLocal,
		URL:   wsURL,
		Token: tok,
	})
	if err := c2.ConnectHost(ctx, "local"); err != nil {
		t.Fatalf("ConnectHost c2: %v", err)
	}

	waitFor(t, 4*time.Second, "reopened client sees background turn completion", func() bool {
		s, items, _, err := c2.SessionDetail(key)
		if err != nil || s.State != client.SessionIdle {
			return false
		}
		for _, it := range items {
			if it.Kind == client.ItemAssistantMessage && it.Markdown == "Completed while UI was closed." {
				return true
			}
		}
		return false
	})
}

func TestEngineClientPaginationAndAutoReconnect(t *testing.T) {
	ad := &fakeAdapter{provider: protocol.ProviderCodex}
	eng, srv1, wsURL1, tok := startTestEngineServer(t, ad)

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "big", RootPath: t.TempDir()})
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

	// Seed 120 persisted items into SQLite.
	for i := 1; i <= 120; i++ {
		payload, _ := json.Marshal(protocol.MessagePayload{Text: fmt.Sprintf("entry-%03d", i)})
		if _, err := eng.Store().UpsertItemAndEventTx(protocol.Item{
			ID:        fmt.Sprintf("item-%03d", i),
			SessionID: sess.ID,
			Kind:      protocol.ItemAssistantMessage,
			Status:    "completed",
			Payload:   payload,
		}, protocol.EventMessageCompleted, nil); err != nil {
			t.Fatalf("seed item %d: %v", i, err)
		}
	}

	var mu sync.Mutex
	currentURL := wsURL1

	c := client.NewEngineClient(client.EngineClientOptions{PageSize: 50, DeltaCoalesce: -1})
	defer c.Close()
	c.AddHost(client.HostConfig{
		ID:   "local",
		Name: "Local",
		Kind: client.HostLocal,
		ResolveEndpoint: func(_ context.Context) (string, string, error) {
			mu.Lock()
			u := currentURL
			mu.Unlock()
			return u, tok, nil
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.ConnectHost(ctx, "local"); err != nil {
		t.Fatalf("ConnectHost: %v", err)
	}

	key := client.SessionKey{HostID: "local", SessionID: sess.ID}
	c.SaveDraft(key, "preserve-this-draft")

	// Initial SessionDetail loads the latest 50 items (71..120) and marks HasMore=true.
	_, items, _, err := c.SessionDetail(key)
	if err != nil {
		t.Fatalf("SessionDetail: %v", err)
	}
	if len(items) != 50 || !c.SessionHasMore(key) {
		t.Fatalf("expected 50 tail items with hasMore=true, got len=%d hasMore=%v", len(items), c.SessionHasMore(key))
	}
	if items[0].ID != "item-071" || items[49].ID != "item-120" {
		t.Fatalf("unexpected tail items range: %s..%s", items[0].ID, items[49].ID)
	}

	// Page backwards twice to load all 120 items cleanly with zero duplicates.
	p2, more2, err := c.LoadEarlierItems(ctx, key)
	if err != nil || len(p2) != 50 || !more2 || p2[0].ID != "item-021" {
		t.Fatalf("page 2 unexpected: len=%d more=%v err=%v", len(p2), more2, err)
	}
	p3, more3, err := c.LoadEarlierItems(ctx, key)
	if err != nil || len(p3) != 20 || more3 || p3[0].ID != "item-001" {
		t.Fatalf("page 3 unexpected: len=%d more=%v err=%v", len(p3), more3, err)
	}
	_, allItems, _, err := c.SessionDetail(key)
	if err != nil || len(allItems) != 120 {
		t.Fatalf("expected 120 merged items, got %d err=%v", len(allItems), err)
	}

	// Simulate transport drop and replacement listener on a new ephemeral port (same Engine UUID).
	ts2 := transport.NewTokenStore()
	ts2.AddHash("test-desktop", "test-desktop", transport.HashToken(tok))
	srv2 := transport.NewServer(eng, ts2, transport.ServerOptions{LoopbackOnly: true})
	wsURL2, err := srv2.Start("127.0.0.1:0")
	if err != nil {
		t.Fatalf("srv2.Start: %v", err)
	}
	defer func() {
		sctx, scancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv2.Close(sctx)
		scancel()
	}()

	mu.Lock()
	currentURL = wsURL2
	mu.Unlock()

	closeCtx, closeCancel := context.WithTimeout(context.Background(), 2*time.Second)
	_ = srv1.Close(closeCtx)
	closeCancel()

	// EngineClient must automatically reconnect to wsURL2 and preserve the session's draft.
	waitFor(t, 5*time.Second, "automatic reconnect to new ephemeral endpoint", func() bool {
		hs := c.Hosts()
		return len(hs) == 1 && hs[0].ConnState == client.ConnConnected && hs[0].Address == wsURL2
	})
	sAfter, _, _, err := c.SessionDetail(key)
	if err != nil {
		t.Fatalf("SessionDetail after reconnect: %v", err)
	}
	if sAfter.Draft != "preserve-this-draft" {
		t.Fatalf("expected draft preserved across reconnect, got %q", sAfter.Draft)
	}
	// Earlier paginated items (all 120) must survive reconnect resync rather than collapsing to 50.
	_, itemsAfterReconnect, _, err := c.SessionDetail(key)
	if err != nil || len(itemsAfterReconnect) != 120 {
		t.Fatalf("expected 120 paginated items preserved across reconnect, got %d err=%v", len(itemsAfterReconnect), err)
	}
}

func TestEngineClientFailedTurnPersistsAndIdentityRepairFlow(t *testing.T) {
	ad := &fakeAdapter{
		provider: protocol.ProviderCodex,
		onPrompt: func(_ context.Context, s *fakeSession, _ string) {
			s.emit(harness.Event{Kind: harness.EventTurnFailed, Error: "simulated sandbox refusal"})
		},
	}
	_, srv1, wsURL1, tok1 := startTestEngineServer(t, ad)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Start with an unreachable port first -> ConnectHost fails AND schedules auto-reconnect (P2-1).
	var mu sync.Mutex
	url := "ws://127.0.0.1:1/rpc"
	tok := tok1

	c := client.NewEngineClient(client.EngineClientOptions{PageSize: 50, DeltaCoalesce: -1})
	defer c.Close()
	c.AddHost(client.HostConfig{
		ID:   "local",
		Name: "Local",
		Kind: client.HostLocal,
		ResolveEndpoint: func(_ context.Context) (string, string, error) {
			mu.Lock()
			u, tk := url, tok
			mu.Unlock()
			return u, tk, nil
		},
	})
	if err := c.ConnectHost(ctx, "local"); err == nil {
		t.Fatalf("expected initial connect to dead port to fail")
	}

	// Point resolver at real server; background reconnect loop should recover automatically.
	mu.Lock()
	url = wsURL1
	mu.Unlock()
	waitFor(t, 4*time.Second, "auto-reconnect after initial connect failure", func() bool {
		hs := c.Hosts()
		return len(hs) == 1 && hs[0].ConnState == client.ConnConnected
	})

	ws, err := c.AddWorkspace(ctx, "local", "err-repo", t.TempDir())
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := c.CreateSession(ctx, "local", ws.ID, client.ProviderCodex, "gpt-5.4")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	key := sess.Key()
	if _, _, _, err := c.SessionDetail(key); err != nil {
		t.Fatalf("SessionDetail: %v", err)
	}
	if err := c.SendMessage(ctx, key, "trigger failure", client.SendOptions{Provider: client.ProviderCodex}); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}

	waitFor(t, 4*time.Second, "failed turn notice persisted", func() bool {
		_, items, _, err := c.SessionDetail(key)
		if err != nil {
			return false
		}
		for _, it := range items {
			if it.Kind == client.ItemStatusNotice && it.Notice != nil && it.Notice.IsError && strings.Contains(it.Notice.Detail, "simulated sandbox refusal") {
				return true
			}
		}
		return false
	})

	// Fresh client opening same Engine must also see the persisted failure notice (P2-3).
	cCheck := client.NewEngineClient(client.EngineClientOptions{PageSize: 50, DeltaCoalesce: -1})
	defer cCheck.Close()
	cCheck.AddHost(client.HostConfig{ID: "local", Kind: client.HostLocal, URL: wsURL1, Token: tok1})
	if err := cCheck.ConnectHost(ctx, "local"); err != nil {
		t.Fatalf("ConnectHost cCheck: %v", err)
	}
	_, persistedItems, _, err := cCheck.SessionDetail(key)
	if err != nil {
		t.Fatalf("SessionDetail cCheck: %v", err)
	}
	foundNotice := false
	for _, it := range persistedItems {
		if it.Kind == client.ItemStatusNotice && it.Notice != nil && it.Notice.IsError && strings.Contains(it.Notice.Detail, "simulated sandbox refusal") {
			foundNotice = true
			break
		}
	}
	if !foundNotice {
		t.Fatalf("expected persisted turn failure notice on reopen, got %+v", persistedItems)
	}

	// Swap to a second Engine with a DIFFERENT UUID -> must refuse with ConnAuthFailed until ResetHostIdentity (P2-11).
	_, _, wsURL2, tok2 := startTestEngineServer(t, ad)
	mu.Lock()
	url = wsURL2
	tok = tok2
	mu.Unlock()
	closeCtx, closeCancel := context.WithTimeout(context.Background(), 2*time.Second)
	_ = srv1.Close(closeCtx)
	closeCancel()

	waitFor(t, 4*time.Second, "ConnAuthFailed on Engine UUID mismatch", func() bool {
		hs := c.Hosts()
		return len(hs) == 1 && hs[0].ConnState == client.ConnAuthFailed && strings.Contains(hs[0].ErrorMessage, "identity changed")
	})

	// Explicit user re-pair clears expected Engine UUID and connects cleanly.
	c.ResetHostIdentity("local")
	if err := c.ReconnectHost(ctx, "local"); err != nil {
		t.Fatalf("ReconnectHost after ResetHostIdentity: %v", err)
	}
	if hs := c.Hosts(); len(hs) != 1 || hs[0].ConnState != client.ConnConnected {
		t.Fatalf("expected ConnConnected after explicit re-pair, got %+v", hs)
	}
}

func TestEngineClientImmediateRepairOnAuthFailedEvent(t *testing.T) {
	ad := &fakeAdapter{provider: protocol.ProviderCodex}
	_, srv1, wsURL1, tok1 := startTestEngineServer(t, ad)
	_, _, wsURL2, tok2 := startTestEngineServer(t, ad)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var mu sync.Mutex
	url, tok := wsURL1, tok1

	c := client.NewEngineClient(client.EngineClientOptions{PageSize: 50, DeltaCoalesce: -1})
	defer c.Close()
	c.AddHost(client.HostConfig{
		ID:   "local",
		Name: "Local",
		Kind: client.HostLocal,
		ResolveEndpoint: func(_ context.Context) (string, string, error) {
			mu.Lock()
			u, tk := url, tok
			mu.Unlock()
			return u, tk, nil
		},
	})
	if err := c.ConnectHost(ctx, "local"); err != nil {
		t.Fatalf("ConnectHost: %v", err)
	}

	// Pause the failing connect attempt inside EventHostChanged(ConnAuthFailed)
	// before its deferred cleanup returns, deterministically exercising the
	// window between failure publication and immediate user re-pair.
	sawAuthFailed := make(chan struct{})
	repairDone := make(chan struct{})
	var once sync.Once
	unsub := c.Subscribe(func(ev client.Event) {
		if ev.Kind == client.EventHostChanged && ev.Host != nil && ev.Host.ConnState == client.ConnAuthFailed {
			once.Do(func() {
				close(sawAuthFailed)
				select {
				case <-repairDone:
				case <-ctx.Done():
				}
			})
		}
	})
	defer unsub()

	mu.Lock()
	url, tok = wsURL2, tok2
	mu.Unlock()
	closeCtx, closeCancel := context.WithTimeout(context.Background(), 2*time.Second)
	_ = srv1.Close(closeCtx)
	closeCancel()

	select {
	case <-sawAuthFailed:
	case <-ctx.Done():
		t.Fatal("timed out waiting for ConnAuthFailed event")
	}

	c.ResetHostIdentity("local")
	err := c.ReconnectHost(ctx, "local")
	close(repairDone)
	if err != nil {
		t.Fatalf("ReconnectHost while failed attempt still returning: %v", err)
	}
	hs := c.Hosts()
	if len(hs) != 1 || hs[0].ConnState != client.ConnConnected || hs[0].Address != wsURL2 {
		t.Fatalf("expected ConnConnected to %s after immediate re-pair, got %+v", wsURL2, hs)
	}
}

func TestEngineClientImmediateReconnectOnFailureEvent(t *testing.T) {
	ad := &fakeAdapter{provider: protocol.ProviderCodex}
	_, _, wsURL, tok := startTestEngineServer(t, ad)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var mu sync.Mutex
	endpoint := "ws://127.0.0.1:1/rpc"

	c := client.NewEngineClient(client.EngineClientOptions{PageSize: 50, DeltaCoalesce: -1})
	defer c.Close()
	c.AddHost(client.HostConfig{
		ID:   "local",
		Name: "Local",
		Kind: client.HostLocal,
		ResolveEndpoint: func(_ context.Context) (string, string, error) {
			mu.Lock()
			u := endpoint
			mu.Unlock()
			return u, tok, nil
		},
	})

	sawReconnecting := make(chan struct{})
	reconnectDone := make(chan struct{})
	var once sync.Once
	unsub := c.Subscribe(func(ev client.Event) {
		if ev.Kind == client.EventHostChanged && ev.Host != nil && ev.Host.ConnState == client.ConnReconnecting {
			once.Do(func() {
				close(sawReconnecting)
				select {
				case <-reconnectDone:
				case <-ctx.Done():
				}
			})
		}
	})
	defer unsub()

	initialDone := make(chan error, 1)
	go func() {
		initialDone <- c.ConnectHost(ctx, "local")
	}()

	select {
	case <-sawReconnecting:
	case <-ctx.Done():
		t.Fatal("timed out waiting for ConnReconnecting event")
	}

	mu.Lock()
	endpoint = wsURL
	mu.Unlock()

	err := c.ReconnectHost(ctx, "local")
	close(reconnectDone)
	if err != nil {
		t.Fatalf("ReconnectHost while failed attempt still emitting: %v", err)
	}
	select {
	case initialErr := <-initialDone:
		if initialErr == nil {
			t.Fatal("expected initial connect to dead port to fail")
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for initial connect goroutine")
	}
	hs := c.Hosts()
	if len(hs) != 1 || hs[0].ConnState != client.ConnConnected || hs[0].Address != wsURL {
		t.Fatalf("expected ConnConnected to %s after immediate reconnect, got %+v", wsURL, hs)
	}
}

func TestEngineClientAllowsSendWhileWaitingSubagents(t *testing.T) {
	gotPrompt := make(chan string, 4)
	ad := &fakeAdapter{
		provider: protocol.ProviderCodex,
		onPrompt: func(_ context.Context, s *fakeSession, text string) {
			s.emit(harness.Event{Kind: harness.EventMessageCompleted, ItemID: "reply-" + fmt.Sprint(time.Now().UnixNano()), Text: "ok"})
			s.emit(harness.Event{Kind: harness.EventTurnCompleted})
			gotPrompt <- text
		},
	}
	eng, _, wsURL, tok := startTestEngineServer(t, ad)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	c := client.NewEngineClient(client.EngineClientOptions{PageSize: 50, DeltaCoalesce: -1})
	defer c.Close()
	c.AddHost(client.HostConfig{ID: "local", Kind: client.HostLocal, URL: wsURL, Token: tok})
	if err := c.ConnectHost(ctx, "local"); err != nil {
		t.Fatalf("ConnectHost: %v", err)
	}
	ws, err := c.AddWorkspace(ctx, "local", "repo", t.TempDir())
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	parent, err := c.CreateSession(ctx, "local", ws.ID, client.ProviderCodex, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	// Set parent into WaitingForSubagents in store and reload detail on client.
	child, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID, ParentSessionID: parent.ID, Provider: protocol.ProviderCodex,
	})
	if err != nil {
		t.Fatalf("CreateSession child: %v", err)
	}
	pt, _, _, _, err := eng.Store().StartUserTurn("test", protocol.TurnStartParams{
		SessionID: parent.ID, Input: protocol.TurnInput{Text: "parent"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Store().TransitionTurnTx(parent.ID, pt.Turn.ID, protocol.TurnRunning, "", protocol.EventTurnStarted); err != nil {
		t.Fatal(err)
	}
	ct, _, _, err := eng.Store().StartSubagentTurnTx("test", pt.Turn.ID, protocol.TurnStartParams{
		SessionID: child.ID, Input: protocol.TurnInput{Text: "child"},
	})
	if err != nil {
		t.Fatal(err)
	}
	finished, err := eng.Store().FinishTurnTx(parent.ID, pt.Turn.ID, protocol.TurnCompleted, "", protocol.EventTurnFinished)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.ReconnectHost(ctx, "local"); err != nil {
		t.Fatal(err)
	}

	// Precondition: parent must be in SessionWaitingSubagents once the reconnect has replayed the
	// parent's journal; until turn.finished arrives the replayed turn.started shows it as running.
	for c.SessionSeq(parent.Key()) < finished[0].Seq {
		select {
		case <-ctx.Done():
			t.Fatalf("parent stuck at seq %d, want %d", c.SessionSeq(parent.Key()), finished[0].Seq)
		case <-time.After(10 * time.Millisecond):
		}
	}
	var parentState client.SessionState
	for _, s := range c.Sessions("local", "") {
		if s.ID == parent.ID {
			parentState = s.State
		}
	}
	if parentState != client.SessionWaitingSubagents {
		t.Fatalf("precondition failed: parent state = %q, want %q", parentState, client.SessionWaitingSubagents)
	}

	// Deleting parent while background subagent is active must fail with ErrSessionBusy.
	if err := c.DeleteSession(ctx, parent.Key()); !errors.Is(err, client.ErrSessionBusy) {
		t.Fatalf("expected ErrSessionBusy deleting parent with running subagent, got %v", err)
	}

	// Sending a follow-up prompt while waiting on background subagents must succeed.
	if err := c.SendMessage(ctx, parent.Key(), "follow up while subagent runs", client.SendOptions{}); err != nil {
		t.Fatalf("expected SendMessage to succeed while waiting for background subagents (matching Zeron), got %v", err)
	}
	select {
	case text := <-gotPrompt:
		if !strings.Contains(text, "follow up while subagent runs") {
			t.Fatalf("unexpected prompt delivered to adapter: %q", text)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for follow-up prompt to reach adapter")
	}

	// Complete the background child turn and verify Engine retains its result and wakes the parent.
	replyPayload, _ := json.Marshal(protocol.MessagePayload{Text: "child-result-42"})
	if _, err := eng.Store().UpsertItemAndEventTx(protocol.Item{
		ID: "child-reply-42", SessionID: child.ID, TurnID: ct.Turn.ID, Kind: protocol.ItemAssistantMessage,
		Status: "completed", Payload: replyPayload,
	}, protocol.EventMessageCompleted, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Store().FinishTurnTx(child.ID, ct.Turn.ID, protocol.TurnCompleted, "", protocol.EventTurnFinished); err != nil {
		t.Fatal(err)
	}
	// Trigger wake once follow-up turn settles.
	wakeDeadline := time.Now().Add(4 * time.Second)
	var wakePrompt string
	for time.Now().Before(wakeDeadline) {
		if _, prompt, _, err := eng.Store().WakeSubagentsTx(parent.ID); err == nil {
			wakePrompt = prompt
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !strings.Contains(wakePrompt, "child-result-42") {
		t.Fatalf("expected retained subagent result in wake prompt after follow-up turn, got %q", wakePrompt)
	}
	// Mark wake turn completed so parent + child can be cleanly deleted together.
	if s, err := eng.Store().GetSession(parent.ID); err == nil && s.ActiveTurnID != "" {
		if _, err := eng.Store().FinishTurnTx(parent.ID, s.ActiveTurnID, protocol.TurnCompleted, "", protocol.EventTurnFinished); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.DeleteSession(ctx, parent.Key()); err != nil {
		t.Fatalf("DeleteSession after subagents finished failed: %v", err)
	}
	for _, s := range c.Sessions("local", "") {
		if s.ID == parent.ID || s.ID == child.ID {
			t.Fatalf("deleted parent/child session %q still cached in EngineClient", s.ID)
		}
	}
}

func TestEngineClientPreservesFailedStateAcrossOtherSessionActivity(t *testing.T) {
	var failFirst atomic.Bool
	failFirst.Store(true)
	ad := &fakeAdapter{
		provider: protocol.ProviderCodex,
		onPrompt: func(_ context.Context, s *fakeSession, text string) {
			if strings.Contains(text, "fail-me") && failFirst.Load() {
				s.emit(harness.Event{Kind: harness.EventTurnFailed, Error: "boom"})
				return
			}
			s.emit(harness.Event{Kind: harness.EventMessageDelta, ItemID: "m1", Text: "ok"})
			s.emit(harness.Event{Kind: harness.EventMessageCompleted, ItemID: "m1", Text: "ok"})
			s.emit(harness.Event{Kind: harness.EventTurnCompleted})
		},
	}
	_, _, wsURL, tok := startTestEngineServer(t, ad)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	c := client.NewEngineClient(client.EngineClientOptions{PageSize: 50, DeltaCoalesce: -1})
	defer c.Close()
	c.AddHost(client.HostConfig{
		ID:   "local",
		Name: "Local",
		Kind: client.HostLocal,
		ResolveEndpoint: func(_ context.Context) (string, string, error) {
			return wsURL, tok, nil
		},
	})
	if err := c.ConnectHost(ctx, "local"); err != nil {
		t.Fatalf("ConnectHost: %v", err)
	}
	ws, err := c.AddWorkspace(ctx, "local", "repo", t.TempDir())
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sessA, err := c.CreateSession(ctx, "local", ws.ID, client.ProviderCodex, "gpt-5.4")
	if err != nil {
		t.Fatalf("CreateSession A: %v", err)
	}
	if err := c.SendMessage(ctx, sessA.Key(), "fail-me", client.SendOptions{Provider: client.ProviderCodex}); err != nil {
		t.Fatalf("SendMessage A: %v", err)
	}
	findSession := func(id string) client.Session {
		for _, s := range c.Sessions("local", "") {
			if s.ID == id {
				return s
			}
		}
		return client.Session{}
	}
	waitFor(t, 4*time.Second, "session A enters SessionError", func() bool {
		s := findSession(sessA.ID)
		return s.State == client.SessionError && s.ErrorSeq > 0
	})
	origErrSeq := findSession(sessA.ID).ErrorSeq

	// RenameSession on failed session A + activity in another session (ListSessions)
	// must NOT clear session A's SessionError state.
	if err := c.RenameSession(ctx, sessA.Key(), "Failed Session Renamed"); err != nil {
		t.Fatalf("RenameSession A: %v", err)
	}
	sessB, err := c.CreateSession(ctx, "local", ws.ID, client.ProviderCodex, "gpt-5.4")
	if err != nil {
		t.Fatalf("CreateSession B: %v", err)
	}
	if err := c.SendMessage(ctx, sessB.Key(), "hello B", client.SendOptions{Provider: client.ProviderCodex}); err != nil {
		t.Fatalf("SendMessage B: %v", err)
	}
	waitFor(t, 4*time.Second, "session B completes", func() bool {
		return findSession(sessB.ID).State == client.SessionIdle
	})
	afterB := findSession(sessA.ID)
	if afterB.State != client.SessionError || afterB.ErrorSeq != origErrSeq {
		t.Fatalf("other session activity cleared SessionError on A: got state=%q errSeq=%d want=%q/%d",
			afterB.State, afterB.ErrorSeq, client.SessionError, origErrSeq)
	}

	// Retrying session A itself clears SessionError once a new turn succeeds.
	failFirst.Store(false)
	if err := c.SendMessage(ctx, sessA.Key(), "retry ok", client.SendOptions{Provider: client.ProviderCodex}); err != nil {
		t.Fatalf("SendMessage A retry: %v", err)
	}
	waitFor(t, 4*time.Second, "session A recovers to idle", func() bool {
		s := findSession(sessA.ID)
		return s.State == client.SessionIdle && s.ErrorSeq == 0
	})
}

func TestEngineClientWorkspaceUpdateRPC(t *testing.T) {
	ad := &fakeAdapter{provider: protocol.ProviderCodex}
	_, _, wsURL, tok := startTestEngineServer(t, ad)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	c := client.NewEngineClient(client.EngineClientOptions{PageSize: 50, DeltaCoalesce: -1})
	defer c.Close()
	c.AddHost(client.HostConfig{
		ID:   "local",
		Name: "Local",
		Kind: client.HostLocal,
		ResolveEndpoint: func(_ context.Context) (string, string, error) {
			return wsURL, tok, nil
		},
	})
	if err := c.ConnectHost(ctx, "local"); err != nil {
		t.Fatalf("ConnectHost: %v", err)
	}
	ws, err := c.AddWorkspace(ctx, "local", "Orig", t.TempDir())
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	renamed, err := c.RenameWorkspace(ctx, "local", ws.ID, "Renamed")
	if err != nil || renamed.Name != "Renamed" {
		t.Fatalf("RenameWorkspace: ws=%+v err=%v", renamed, err)
	}
	withIcon, err := c.SetWorkspaceIcon(ctx, "local", ws.ID, "emoji:sky:🐟")
	if err != nil || withIcon.Icon != "emoji:sky:🐟" || withIcon.Name != "Renamed" {
		t.Fatalf("SetWorkspaceIcon: ws=%+v err=%v", withIcon, err)
	}
	if _, err := c.SetWorkspaceIcon(ctx, "local", ws.ID, "javascript:alert(1)"); err == nil {
		t.Fatalf("expected invalid workspace icon RPC to fail")
	}
	if err := c.RemoveWorkspace(ctx, "local", ws.ID); err != nil {
		t.Fatalf("RemoveWorkspace: %v", err)
	}
	if _, err := c.RenameWorkspace(ctx, "local", ws.ID, "AfterRemove"); err == nil {
		t.Fatalf("expected RenameWorkspace on removed workspace to fail")
	}
}

func TestPanelParallelSessions(t *testing.T) {
	prompts := make(chan string, 4)
	release := make(chan struct{})
	ad := &fakeAdapter{provider: protocol.ProviderPi, onPrompt: func(ctx context.Context, s *fakeSession, text string) {
		prompts <- text
		select {
		case <-release:
		case <-ctx.Done():
			return
		}
		s.emit(harness.Event{Kind: harness.EventMessageCompleted, ItemID: "answer", Text: "reply " + text})
		s.emit(harness.Event{Kind: harness.EventTurnCompleted})
	}}
	eng, _, url, token := startTestEngineServer(t, ad)
	c := client.NewEngineClient(client.EngineClientOptions{DeltaCoalesce: -1})
	defer c.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	c.AddHost(client.HostConfig{ID: "local", Name: "Test", Kind: client.HostLocal, URL: url, Token: token})
	if err := c.ConnectHost(ctx, "local"); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "file"), []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	ws, err := c.AddWorkspace(ctx, "local", "Test", root)
	if err != nil {
		t.Fatal(err)
	}
	r, err := c.Repository(ctx, "local", protocol.RepositoryRequest{WorkspaceID: ws.ID, Action: "read", Path: "file"})
	if err != nil || r.After != "sample" || r.FileHash == "" || r.ReadOnly {
		t.Fatal(r, err)
	}
	// Verify write, external conflict mapping (ErrFileConflict), and force overwrite over RPC.
	w1, err := c.Repository(ctx, "local", protocol.RepositoryRequest{
		WorkspaceID: ws.ID, Action: "write", Path: "file", Content: "edited", ExpectedHash: r.FileHash,
	})
	if err != nil || w1.FileHash == "" || w1.FileHash == r.FileHash {
		t.Fatalf("rpc write failed: %+v err=%v", w1, err)
	}
	if err := os.WriteFile(filepath.Join(root, "file"), []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Repository(ctx, "local", protocol.RepositoryRequest{
		WorkspaceID: ws.ID, Action: "write", Path: "file", Content: "mine", ExpectedHash: w1.FileHash,
	}); !errors.Is(err, client.ErrFileConflict) {
		t.Fatalf("expected client.ErrFileConflict over RPC, got %v", err)
	}
	if w2, err := c.Repository(ctx, "local", protocol.RepositoryRequest{
		WorkspaceID: ws.ID, Action: "write", Path: "file", Content: "mine", ExpectedHash: w1.FileHash, Force: true,
	}); err != nil || w2.FileHash == "" {
		t.Fatalf("rpc force write failed: %+v err=%v", w2, err)
	}
	create := func(from string) client.SessionKey {
		ss, err := c.CreateSessionAt(ctx, "local", ws.ID, client.ProviderPi, "", client.SessionLocation{ForkFrom: from})
		if err != nil {
			t.Fatal(err)
		}
		return ss.Key()
	}
	main, side := create(""), create("")
	if _, _, _, err = c.SessionDetail(main); err != nil {
		t.Fatal(err)
	}
	if _, _, err = c.PanelDetail(side); err != nil {
		t.Fatal(err)
	}
	for _, key := range []client.SessionKey{main, side} {
		if err = c.SendMessage(ctx, key, key.SessionID, client.SendOptions{}); err != nil {
			t.Fatal(err)
		}
		select {
		case <-prompts:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	close(release)
	for _, key := range []client.SessionKey{main, side} {
		waitFor(t, 4*time.Second, "independent reply", func() bool {
			ss, items, _, err := c.PanelSnapshot(key)
			return err == nil && ss.State != client.SessionRunning && len(items) >= 2 && strings.Contains(items[len(items)-1].Markdown, key.SessionID)
		})
	}
	fork := create(main.SessionID)
	_, items, err := c.PanelDetail(fork)
	if err != nil || len(items) < 2 {
		t.Fatal(items, err)
	}
	if err = c.SendMessage(ctx, fork, "continue", client.SendOptions{}); err != nil {
		t.Fatal(err)
	}
	select {
	case text := <-prompts:
		if !strings.Contains(text, main.SessionID) || strings.Contains(text, side.SessionID) {
			t.Fatal("wrong fork history")
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	waitFor(t, 4*time.Second, "fork completion", func() bool {
		ss, items, _, err := c.PanelSnapshot(fork)
		return err == nil && len(items) >= 4 && ss.State != client.SessionRunning
	})

	// Side chat attached via SideParentSessionID receives parent history on turn 1
	// and stays live-subscribed across turns while watched via WatchPanelSession.
	linked, err := c.CreateSessionAt(ctx, "local", ws.ID, client.ProviderPi, "", client.SessionLocation{SideParentSessionID: main.SessionID})
	if err != nil {
		t.Fatalf("CreateSessionAt side chat: %v", err)
	}
	unwatch := c.WatchPanelSession(linked.Key())
	defer unwatch()
	if err := c.SendMessage(ctx, linked.Key(), "first-side-q", client.SendOptions{}); err != nil {
		t.Fatalf("SendMessage side turn 1: %v", err)
	}
	select {
	case text := <-prompts:
		if !strings.Contains(text, "Continue this side conversation") || !strings.Contains(text, main.SessionID) {
			t.Fatalf("side chat turn 1 missing parent conversation context:\n%s", text)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	waitFor(t, 4*time.Second, "side turn 1 completion", func() bool {
		ss, items, _, err := c.PanelSnapshot(linked.Key())
		return err == nil && ss.State == client.SessionIdle && len(items) >= 2
	})
	for _, key := range []client.SessionKey{linked.Key(), main} {
		if _, _, _, err := c.SessionDetail(key); err != nil {
			t.Fatal(err)
		}
	}
	title := "updated remotely"
	if _, err := eng.UpdateSession(protocol.SessionUpdateParams{SessionID: linked.ID, Title: &title}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, "remote panel title after switching main session", func() bool {
		ss, _, _, err := c.PanelSnapshot(linked.Key())
		return err == nil && ss.Title == title
	})
	if err := c.SendMessage(ctx, linked.Key(), "second-side-q", client.SendOptions{}); err != nil {
		t.Fatalf("SendMessage side turn 2: %v", err)
	}
	select {
	case <-prompts:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	waitFor(t, 4*time.Second, "side turn 2 completion", func() bool {
		ss, items, _, err := c.PanelSnapshot(linked.Key())
		return err == nil && ss.State == client.SessionIdle && len(items) >= 4
	})

	// Subagent title update on Engine updates both parent notice and client's cached child session
	// even when the client is only viewing the parent session (not subscribed to the child).
	child, err := eng.Delegate(ctx, "test", protocol.DelegateParams{
		ParentSessionID: main.SessionID,
		Provider:        protocol.ProviderPi,
		Task:            "inspect-subagent-title-sync",
	})
	if err != nil {
		t.Fatalf("Delegate: %v", err)
	}
	select {
	case <-prompts:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	waitFor(t, 4*time.Second, "child turn completion", func() bool {
		ss, err := eng.Store().GetSession(child.ID)
		return err == nil && ss.ActiveTurnID == ""
	})
	// Populate child cache via ListSideChats (sets titleSeq = ps.LastSeq > lastAppliedSeq)
	// and keep parent subscribed while child is idle (unsubscribed).
	if _, _, _, err := c.SessionDetail(main); err != nil {
		t.Fatalf("SessionDetail main: %v", err)
	}
	if _, err := c.ListSideChats(ctx, main); err != nil {
		t.Fatalf("ListSideChats main: %v", err)
	}
	subTitle := "子代理自动命名结果"
	if _, err := eng.UpdateSession(protocol.SessionUpdateParams{SessionID: child.ID, Title: &subTitle}); err != nil {
		t.Fatalf("UpdateSession child title: %v", err)
	}
	waitFor(t, 3*time.Second, "parent notice and cached child title sync", func() bool {
		_, items, _, err := c.SessionDetail(main)
		if err != nil {
			return false
		}
		noticeOK := false
		for _, it := range items {
			if it.Notice != nil && it.Notice.ChildSessionID == child.ID && it.Notice.Title == subTitle {
				noticeOK = true
				break
			}
		}
		if !noticeOK {
			return false
		}
		for _, ss := range c.Sessions("local", "") {
			if ss.ID == child.ID && ss.Title == subTitle {
				return true
			}
		}
		return false
	})
}

func TestEngineClientWorktreeCleanupRPC(t *testing.T) {
	_, _, wsURL, tok := startTestEngineServer(t, &fakeAdapter{provider: protocol.ProviderCodex})
	c := client.NewEngineClient(client.EngineClientOptions{DeltaCoalesce: -1})
	defer c.Close()
	c.AddHost(client.HostConfig{ID: "local", Name: "Local", Kind: client.HostLocal, URL: wsURL, Token: tok})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.ConnectHost(ctx, "local"); err != nil {
		t.Fatalf("ConnectHost: %v", err)
	}

	got, err := c.WorktreeCleanupSettings(ctx, "local")
	if err != nil {
		t.Fatalf("WorktreeCleanupSettings: %v", err)
	}
	if got != client.DefaultWorktreeCleanupSettings() {
		t.Fatalf("defaults = %+v, want %+v", got, client.DefaultWorktreeCleanupSettings())
	}

	want := client.WorktreeCleanupSettings{
		DeleteOnSessionDelete: true,
		DeleteMerged:          false,
		DeleteInactive:        true,
		InactiveDays:          14,
		KeepDirtyWorktrees:    false,
	}
	saved, err := c.SetWorktreeCleanupSettings(ctx, "local", want)
	if err != nil {
		t.Fatalf("SetWorktreeCleanupSettings: %v", err)
	}
	if saved != want {
		t.Fatalf("saved = %+v, want %+v", saved, want)
	}

	reloaded, err := c.WorktreeCleanupSettings(ctx, "local")
	if err != nil || reloaded != want {
		t.Fatalf("reloaded = %+v err=%v, want %+v", reloaded, err, want)
	}

	res, err := c.RunWorktreeCleanup(ctx, "local")
	if err != nil {
		t.Fatalf("RunWorktreeCleanup: %v", err)
	}
	if res.Removed != 0 {
		t.Fatalf("expected 0 removed on empty engine, got %+v", res)
	}
}

func TestEngineClientSyncsWorkspacesAcrossClients(t *testing.T) {
	_, _, wsURL, tok := startTestEngineServer(t, &fakeAdapter{provider: protocol.ProviderCodex})
	mobile := client.NewEngineClient(client.EngineClientOptions{DeltaCoalesce: -1})
	defer mobile.Close()
	desktop := client.NewEngineClient(client.EngineClientOptions{DeltaCoalesce: -1})
	defer desktop.Close()

	mobile.AddHost(client.HostConfig{ID: "local", Name: "Local", Kind: client.HostLocal, URL: wsURL, Token: tok})
	desktop.AddHost(client.HostConfig{ID: "local", Name: "Local", Kind: client.HostLocal, URL: wsURL, Token: tok})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := mobile.ConnectHost(ctx, "local"); err != nil {
		t.Fatalf("mobile ConnectHost: %v", err)
	}
	if err := desktop.ConnectHost(ctx, "local"); err != nil {
		t.Fatalf("desktop ConnectHost: %v", err)
	}

	wsDir := t.TempDir()
	ws, err := mobile.AddWorkspace(ctx, "local", "Shoal", wsDir)
	if err != nil {
		t.Fatalf("mobile AddWorkspace: %v", err)
	}
	waitFor(t, 3*time.Second, "desktop receives added workspace", func() bool {
		list := desktop.Workspaces("local")
		return len(list) == 1 && list[0].ID == ws.ID && list[0].Name == "Shoal"
	})

	sess, err := mobile.CreateSession(ctx, "local", ws.ID, client.ProviderCodex, "")
	if err != nil {
		t.Fatalf("mobile CreateSession: %v", err)
	}
	waitFor(t, 3*time.Second, "desktop receives session in added workspace", func() bool {
		ss := desktop.Sessions("local", ws.ID)
		return len(ss) == 1 && ss[0].ID == sess.ID
	})

	if _, err := mobile.RenameWorkspace(ctx, "local", ws.ID, "Shoal Renamed"); err != nil {
		t.Fatalf("mobile RenameWorkspace: %v", err)
	}
	if _, err := mobile.SetWorkspaceIcon(ctx, "local", ws.ID, "color:blue"); err != nil {
		t.Fatalf("mobile SetWorkspaceIcon: %v", err)
	}
	waitFor(t, 3*time.Second, "desktop receives workspace rename and icon", func() bool {
		list := desktop.Workspaces("local")
		return len(list) == 1 && list[0].Name == "Shoal Renamed" && list[0].Icon == "color:blue"
	})

	if err := mobile.RemoveWorkspace(ctx, "local", ws.ID); err != nil {
		t.Fatalf("mobile RemoveWorkspace: %v", err)
	}
	waitFor(t, 3*time.Second, "desktop receives workspace removal", func() bool {
		return len(desktop.Workspaces("local")) == 0
	})

	// Re-adding the same root path resurrects the workspace and syncs it back to desktop.
	resurrected, err := mobile.AddWorkspace(ctx, "local", "Shoal Reborn", wsDir)
	if err != nil {
		t.Fatalf("mobile AddWorkspace resurrect: %v", err)
	}
	waitFor(t, 3*time.Second, "desktop receives resurrected workspace", func() bool {
		list := desktop.Workspaces("local")
		return len(list) == 1 && list[0].ID == resurrected.ID
	})
}

func TestEngineClientSyncsProvidersSideChatsAndSessionMetaAcrossClients(t *testing.T) {
	ad := &fakeAdapter{provider: protocol.ProviderCodex}
	eng, _, wsURL, tok := startTestEngineServer(t, ad)
	desktop := client.NewEngineClient(client.EngineClientOptions{DeltaCoalesce: -1})
	defer desktop.Close()
	mobile := client.NewEngineClient(client.EngineClientOptions{DeltaCoalesce: -1})
	defer mobile.Close()

	desktop.AddHost(client.HostConfig{ID: "local", Name: "Local", Kind: client.HostLocal, URL: wsURL, Token: tok})
	mobile.AddHost(client.HostConfig{ID: "local", Name: "Local", Kind: client.HostLocal, URL: wsURL, Token: tok})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := desktop.ConnectHost(ctx, "local"); err != nil {
		t.Fatalf("desktop ConnectHost: %v", err)
	}
	if err := mobile.ConnectHost(ctx, "local"); err != nil {
		t.Fatalf("mobile ConnectHost: %v", err)
	}

	// 1. Provider refresh on desktop broadcasts updated model catalog to mobile.
	ad.mu.Lock()
	ad.models = []protocol.ModelInfo{{ID: "gpt-5.4"}, {ID: "gpt-5.5"}}
	ad.mu.Unlock()
	if _, err := desktop.RefreshProviders(ctx, "local"); err != nil {
		t.Fatalf("RefreshProviders: %v", err)
	}
	waitFor(t, 3*time.Second, "mobile receives refreshed model catalog", func() bool {
		hosts := mobile.Hosts()
		if len(hosts) != 1 {
			return false
		}
		ids := hosts[0].Capability(client.ProviderCodex).ModelCatalog.IDs()
		return len(ids) == 2 && ids[1] == "gpt-5.5"
	})

	// 2. Side chat created on desktop broadcasts to mobile without polluting main Sessions list.
	ws, err := desktop.AddWorkspace(ctx, "local", "Shoal", t.TempDir())
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	mainSess, err := desktop.CreateSession(ctx, "local", ws.ID, client.ProviderCodex, "gpt-5.4")
	if err != nil {
		t.Fatalf("CreateSession main: %v", err)
	}
	waitFor(t, 3*time.Second, "mobile receives main session", func() bool {
		return len(mobile.Sessions("local", "")) == 1
	})

	sideSeen := make(chan client.Session, 4)
	unsub := mobile.Subscribe(func(ev client.Event) {
		if ev.Kind == client.EventSessionUpdated && ev.Session != nil && ev.Session.SideParentSessionID == mainSess.ID {
			select {
			case sideSeen <- *ev.Session:
			default:
			}
		}
	})
	defer unsub()

	sideSess, err := desktop.CreateSessionAt(ctx, "local", ws.ID, client.ProviderCodex, "gpt-5.4", client.SessionLocation{SideParentSessionID: mainSess.ID})
	if err != nil {
		t.Fatalf("CreateSessionAt side chat: %v", err)
	}
	select {
	case got := <-sideSeen:
		if got.ID != sideSess.ID {
			t.Fatalf("side chat event ID = %q, want %q", got.ID, sideSess.ID)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for side chat broadcast on mobile")
	}
	if len(mobile.Sessions("local", "")) != 1 {
		t.Fatalf("side chat polluted main Sessions list: %+v", mobile.Sessions("local", ""))
	}

	// Side-chat turn lifecycle (Running -> Idle) also syncs live to mobile without polluting main Sessions.
	ad.mu.Lock()
	ad.onPrompt = func(_ context.Context, s *fakeSession, _ string) {
		s.emit(harness.Event{Kind: harness.EventMessageDelta, Text: "pong"})
		s.emit(harness.Event{Kind: harness.EventTurnCompleted})
	}
	ad.mu.Unlock()
	sideRunning := make(chan struct{}, 1)
	sideDone := make(chan struct{}, 1)
	unsubLife := mobile.Subscribe(func(ev client.Event) {
		if ev.Kind == client.EventSessionUpdated && ev.SessionID == sideSess.ID && ev.Session != nil && ev.Seq > 0 {
			switch ev.Session.State {
			case client.SessionRunning:
				select {
				case sideRunning <- struct{}{}:
				default:
				}
			case client.SessionIdle:
				select {
				case sideDone <- struct{}{}:
				default:
				}
			}
		}
	})
	defer unsubLife()
	if err := desktop.SendMessage(ctx, sideSess.Key(), "side ping", client.SendOptions{}); err != nil {
		t.Fatalf("desktop SendMessage on side chat: %v", err)
	}
	select {
	case <-sideRunning:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for side chat turn running state on mobile")
	}
	select {
	case <-sideDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for side chat turn lifecycle completion on mobile")
	}
	if len(mobile.Sessions("local", "")) != 1 {
		t.Fatalf("side chat lifecycle polluted main Sessions list: %+v", mobile.Sessions("local", ""))
	}

	// 3. Session metadata update (including clearing model to empty + permission mode + reasoning effort + title) syncs to unopened session on mobile.
	newTitle := "Updated Title"
	emptyModel := ""
	newPerm := protocol.PermWorkspaceWrite
	newEffort := "max"
	if _, err := eng.UpdateSession(protocol.SessionUpdateParams{
		SessionID:       mainSess.ID,
		Title:           &newTitle,
		Model:           &emptyModel,
		PermissionMode:  &newPerm,
		ReasoningEffort: &newEffort,
	}); err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}
	waitFor(t, 3*time.Second, "mobile receives full session summary metadata including cleared model", func() bool {
		ss := mobile.Sessions("local", "")
		return len(ss) == 1 && ss[0].Title == newTitle && ss[0].Model == "" && ss[0].PermissionMode == newPerm && ss[0].ReasoningEffort == newEffort && ss[0].Usage == (protocol.ContextUsage{})
	})
}

func TestProviderSessionIDPublishedLiveOnFirstTurn(t *testing.T) {
	ad := &fakeAdapter{
		provider: protocol.ProviderCodex,
		onPrompt: func(_ context.Context, s *fakeSession, _ string) {
			s.emit(harness.Event{Kind: harness.EventMessageDelta, Text: "ok"})
			s.emit(harness.Event{Kind: harness.EventTurnCompleted})
		},
	}
	_, _, wsURL, tok := startTestEngineServer(t, ad)
	ec := client.NewEngineClient(client.EngineClientOptions{
		RPCTimeout:    3 * time.Second,
		DeltaCoalesce: -1,
	})
	defer ec.Close()
	ec.AddHost(client.HostConfig{ID: "local", Name: "Local", Kind: client.HostLocal, URL: wsURL, Token: tok})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := ec.ConnectHost(ctx, "local"); err != nil {
		t.Fatalf("ConnectHost: %v", err)
	}

	ws, err := ec.AddWorkspace(ctx, "local", "proj", t.TempDir())
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := ec.CreateSession(ctx, "local", ws.ID, client.ProviderCodex, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if sess.ProviderSessionID != "" {
		t.Fatalf("new session should start with empty ProviderSessionID, got %q", sess.ProviderSessionID)
	}

	if err := ec.SendMessage(ctx, sess.Key(), "hello", client.SendOptions{}); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	waitFor(t, 3*time.Second, "client receives live ProviderSessionID", func() bool {
		for _, s := range ec.Sessions("local", "") {
			if s.ID == sess.ID && s.ProviderSessionID != "" {
				return true
			}
		}
		return false
	})
}

func TestTurnTimingsConsistentAcrossLiveAndReopenedClients(t *testing.T) {
	cancelReady := make(chan struct{}, 1)
	var promptSeq atomic.Int32
	ad := &fakeAdapter{
		provider: protocol.ProviderCodex,
		onPrompt: func(_ context.Context, s *fakeSession, _ string) {
			switch promptSeq.Add(1) {
			case 1:
				time.Sleep(30 * time.Millisecond)
				s.emit(harness.Event{Kind: harness.EventMessageDelta, Text: "done reply"})
				s.emit(harness.Event{Kind: harness.EventMessageCompleted, Text: "done reply"})
				s.emit(harness.Event{Kind: harness.EventTurnCompleted})
			case 2:
				s.emit(harness.Event{Kind: harness.EventMessageDelta, Text: "partial reply"})
				select {
				case cancelReady <- struct{}{}:
				default:
				}
				<-s.cancelCh
				s.emit(harness.Event{Kind: harness.EventTurnCancelled})
			case 3:
				time.Sleep(20 * time.Millisecond)
				s.emit(harness.Event{Kind: harness.EventTurnFailed, Error: "provider crashed"})
			}
		},
	}
	_, _, wsURL, tok := startTestEngineServer(t, ad)
	connectClient := func() *client.EngineClient {
		ec := client.NewEngineClient(client.EngineClientOptions{
			RPCTimeout:    3 * time.Second,
			DeltaCoalesce: -1,
		})
		t.Cleanup(func() { _ = ec.Close() })
		ec.AddHost(client.HostConfig{ID: "local", Name: "Local", Kind: client.HostLocal, URL: wsURL, Token: tok})
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := ec.ConnectHost(ctx, "local"); err != nil {
			t.Fatalf("ConnectHost: %v", err)
		}
		return ec
	}

	ec1 := connectClient()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, err := ec1.AddWorkspace(ctx, "local", "proj", t.TempDir())
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := ec1.CreateSession(ctx, "local", ws.ID, client.ProviderCodex, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, _, _, err := ec1.SessionDetail(sess.Key()); err != nil {
		t.Fatalf("SessionDetail initial: %v", err)
	}

	var turnIDs [3]string
	send := func(idx int, text string) {
		doneID := make(chan string, 1)
		if err := ec1.SendMessage(ctx, sess.Key(), text, client.SendOptions{
			OnStarted: func(_ client.SessionKey, tid string) { doneID <- tid },
		}); err != nil {
			t.Fatalf("SendMessage(%s): %v", text, err)
		}
		turnIDs[idx] = <-doneID
	}

	// 1. Completed turn.
	send(0, "complete-me")
	waitFor(t, 4*time.Second, "turn 1 completed timing", func() bool {
		s, _, _, err := ec1.PanelSnapshot(sess.Key())
		_, ok := s.TurnTimings[turnIDs[0]]
		return err == nil && s.State == client.SessionIdle && ok
	})

	// 2. Cancelled turn.
	send(1, "cancel-me")
	select {
	case <-cancelReady:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for cancel-me turn to start streaming")
	}
	if err := ec1.CancelTurn(ctx, sess.Key()); err != nil {
		t.Fatalf("CancelTurn: %v", err)
	}
	waitFor(t, 4*time.Second, "turn 2 cancelled timing", func() bool {
		s, _, _, err := ec1.PanelSnapshot(sess.Key())
		_, ok := s.TurnTimings[turnIDs[1]]
		return err == nil && s.State == client.SessionIdle && ok
	})

	// 3. Failed turn (no assistant reply).
	send(2, "fail-me")
	waitFor(t, 4*time.Second, "turn 3 failed timing", func() bool {
		s, _, _, err := ec1.PanelSnapshot(sess.Key())
		_, ok := s.TurnTimings[turnIDs[2]]
		return err == nil && s.State == client.SessionError && ok
	})

	liveSess, _, _, err := ec1.PanelSnapshot(sess.Key())
	if err != nil {
		t.Fatalf("PanelSnapshot ec1: %v", err)
	}

	// Second independent client (simulating app restart or another device) must get identical Engine timestamps.
	ec2 := connectClient()
	reopenedSess, _, _, err := ec2.SessionDetail(sess.Key())
	if err != nil {
		t.Fatalf("SessionDetail ec2: %v", err)
	}
	wantStates := []protocol.TurnState{protocol.TurnCompleted, protocol.TurnCancelled, protocol.TurnFailed}
	for i, tid := range turnIDs {
		liveT, ok1 := liveSess.TurnTimings[tid]
		reopenT, ok2 := reopenedSess.TurnTimings[tid]
		if !ok1 || !ok2 {
			t.Fatalf("turn %s missing timing: live=%v reopen=%v", tid, ok1, ok2)
		}
		if liveT.State != wantStates[i] || reopenT.State != wantStates[i] {
			t.Fatalf("turn %s state mismatch: live=%s reopen=%s want=%s", tid, liveT.State, reopenT.State, wantStates[i])
		}
		if !liveT.CreatedAt.Equal(reopenT.CreatedAt) || !liveT.CompletedAt.Equal(reopenT.CompletedAt) {
			t.Fatalf("turn %s timestamps differ across clients: live=%+v reopen=%+v", tid, liveT, reopenT)
		}
		if reopenT.CompletedAt.Before(reopenT.CreatedAt) {
			t.Fatalf("turn %s CompletedAt before CreatedAt: %+v", tid, reopenT)
		}
	}
}

type delayedMockEngine struct {
	url        string
	workspaces []protocol.Workspace
	sessions   []protocol.Session
	rpcDelay   time.Duration

	mu              sync.Mutex
	failMethod      string
	failMsg         string
	blockSiblings   bool
	blockTimeout    time.Duration
	metaInFlight    int64
	maxMetaInFlight int64
	subInFlight     int64
	maxSubInFlight  int64
	getCounts       map[string]int
	subCounts       map[string]int
	subSeq          atomic.Int64
}

func startDelayedMockEngine(t *testing.T, workspaces []protocol.Workspace, sessions []protocol.Session, rpcDelay time.Duration) *delayedMockEngine {
	t.Helper()
	m := &delayedMockEngine{
		workspaces: workspaces,
		sessions:   sessions,
		rpcDelay:   rpcDelay,
		getCounts:  make(map[string]int),
		subCounts:  make(map[string]int),
	}
	sessByID := make(map[string]protocol.Session, len(sessions))
	for _, s := range sessions {
		sessByID[s.ID] = s
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer ws.CloseNow()

		connCtx, connCancel := context.WithCancel(r.Context())
		defer connCancel()

		var writeMu sync.Mutex
		var handlerWG sync.WaitGroup
		defer handlerWG.Wait()

		for {
			_, data, err := ws.Read(connCtx)
			if err != nil {
				connCancel()
				return
			}
			var req protocol.RPCMessage
			if err := json.Unmarshal(data, &req); err != nil || len(req.ID) == 0 {
				continue
			}

			handlerWG.Add(1)
			go func(req protocol.RPCMessage) {
				defer handlerWG.Done()

				var finishInFlight func()
				var finishOnce sync.Once
				markDone := func() {
					finishOnce.Do(func() {
						if finishInFlight != nil {
							finishInFlight()
						}
					})
				}
				defer markDone()

				resp := protocol.RPCMessage{JSONRPC: protocol.JSONRPCVersion, ID: req.ID}
				switch req.Method {
				case protocol.MethodSystemHello:
					resp.Result, _ = json.Marshal(protocol.HelloResult{
						EngineID:      "delayed-mock-engine",
						Hostname:      "mock-host",
						OS:            "linux",
						Arch:          "amd64",
						PathSeparator: "/",
						ProtocolMajor: protocol.ProtocolMajor,
						ProtocolMinor: protocol.ProtocolMinor,
					})
				case protocol.MethodWorkspaceList, protocol.MethodSessionList, protocol.MethodOrganizationGet:
					m.mu.Lock()
					m.metaInFlight++
					if m.metaInFlight > m.maxMetaInFlight {
						m.maxMetaInFlight = m.metaInFlight
					}
					failMethod := m.failMethod
					failMsg := m.failMsg
					blockSiblings := m.blockSiblings
					blockTimeout := m.blockTimeout
					m.mu.Unlock()

					finishInFlight = func() {
						m.mu.Lock()
						m.metaInFlight--
						m.mu.Unlock()
					}

					if failMethod != "" && req.Method == failMethod {
						resp.Error = &protocol.RPCError{Code: -32000, Message: failMsg}
					} else if blockSiblings {
						if blockTimeout <= 0 {
							blockTimeout = 2 * time.Second
						}
						select {
						case <-connCtx.Done():
							return
						case <-time.After(blockTimeout):
						}
					} else if m.rpcDelay > 0 {
						select {
						case <-connCtx.Done():
							return
						case <-time.After(m.rpcDelay):
						}
					}

					if resp.Error == nil {
						switch req.Method {
						case protocol.MethodWorkspaceList:
							resp.Result, _ = json.Marshal(protocol.WorkspaceListResult{Workspaces: m.workspaces})
						case protocol.MethodSessionList:
							var p protocol.SessionListParams
							_ = json.Unmarshal(req.Params, &p)
							var page []protocol.Session
							if p.Offset < len(m.sessions) {
								end := len(m.sessions)
								if p.Limit > 0 && p.Offset+p.Limit < end {
									end = p.Offset + p.Limit
								}
								page = m.sessions[p.Offset:end]
							}
							resp.Result, _ = json.Marshal(protocol.SessionListResult{Sessions: page})
						case protocol.MethodOrganizationGet:
							resp.Result, _ = json.Marshal(protocol.Organization{})
						}
					}
				case protocol.MethodSessionGet:
					m.mu.Lock()
					m.subInFlight++
					if m.subInFlight > m.maxSubInFlight {
						m.maxSubInFlight = m.subInFlight
					}
					m.mu.Unlock()

					finishInFlight = func() {
						m.mu.Lock()
						m.subInFlight--
						m.mu.Unlock()
					}

					if m.rpcDelay > 0 {
						select {
						case <-connCtx.Done():
							return
						case <-time.After(m.rpcDelay):
						}
					}
					var p protocol.SessionGetParams
					_ = json.Unmarshal(req.Params, &p)
					m.mu.Lock()
					m.getCounts[p.SessionID]++
					m.mu.Unlock()
					sess := sessByID[p.SessionID]
					resp.Result, _ = json.Marshal(protocol.SessionSnapshot{
						Session: sess,
						LastSeq: sess.LastSeq,
					})
				case protocol.MethodSessionSubscribe:
					m.mu.Lock()
					m.subInFlight++
					if m.subInFlight > m.maxSubInFlight {
						m.maxSubInFlight = m.subInFlight
					}
					m.mu.Unlock()

					finishInFlight = func() {
						m.mu.Lock()
						m.subInFlight--
						m.mu.Unlock()
					}

					if m.rpcDelay > 0 {
						select {
						case <-connCtx.Done():
							return
						case <-time.After(m.rpcDelay):
						}
					}
					var p protocol.SessionSubscribeParams
					_ = json.Unmarshal(req.Params, &p)
					m.mu.Lock()
					m.subCounts[p.SessionID]++
					m.mu.Unlock()
					resp.Result, _ = json.Marshal(protocol.SessionSubscribeResult{
						SubscriptionID: fmt.Sprintf("sub-%d", m.subSeq.Add(1)),
						SessionID:      p.SessionID,
						StartAfterSeq:  p.AfterSeq,
					})
				case protocol.MethodSessionUnsubscribe:
					resp.Result, _ = json.Marshal(struct{}{})
				default:
					resp.Error = &protocol.RPCError{Code: protocol.ErrCodeMethodNotFound, Message: "unknown method: " + req.Method}
				}

				out, _ := json.Marshal(resp)
				// Decrement in-flight counters before writing the response so the client cannot
				// observe the reply and send a follow-up RPC while this handler's defer is pending.
				markDone()
				writeMu.Lock()
				_ = ws.Write(connCtx, websocket.MessageText, out)
				writeMu.Unlock()
			}(req)
		}
	}))
	t.Cleanup(srv.Close)
	m.url = "ws" + srv.URL[len("http"):]
	return m
}

func (m *delayedMockEngine) resetMetrics() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.maxMetaInFlight = 0
	m.maxSubInFlight = 0
	m.getCounts = make(map[string]int)
	m.subCounts = make(map[string]int)
}

func (m *delayedMockEngine) snapshotMetrics() (maxMeta, maxSub int64, gets, subs map[string]int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	gets = make(map[string]int, len(m.getCounts))
	for k, v := range m.getCounts {
		gets[k] = v
	}
	subs = make(map[string]int, len(m.subCounts))
	for k, v := range m.subCounts {
		subs[k] = v
	}
	return m.maxMetaInFlight, m.maxSubInFlight, gets, subs
}

func TestEngineClientParallelConnectAndReconnect(t *testing.T) {
	const rpcDelay = 50 * time.Millisecond

	workspaces := []protocol.Workspace{{ID: "ws-1", Name: "Shoal", RootPath: "/tmp/shoal"}}
	sessions := []protocol.Session{
		{ID: "sess-active", WorkspaceID: "ws-1", Provider: protocol.ProviderCodex, LastSeq: 5},
		// Watched panel that also has an active turn: must be deduplicated so it only reloads/subscribes once.
		{ID: "sess-panel-1", WorkspaceID: "ws-1", Provider: protocol.ProviderCodex, ActiveTurnID: "turn-p1", ActiveTurnState: protocol.TurnRunning, LastSeq: 6},
		{ID: "sess-panel-2", WorkspaceID: "ws-1", Provider: protocol.ProviderCodex, LastSeq: 7},
		{ID: "sess-panel-3", WorkspaceID: "ws-1", Provider: protocol.ProviderCodex, LastSeq: 8},
		{ID: "sess-bg-1", WorkspaceID: "ws-1", Provider: protocol.ProviderCodex, ActiveTurnID: "turn-1", ActiveTurnState: protocol.TurnRunning, LastSeq: 1},
		{ID: "sess-bg-2", WorkspaceID: "ws-1", Provider: protocol.ProviderCodex, ActiveTurnID: "turn-2", ActiveTurnState: protocol.TurnRunning, LastSeq: 2},
		{ID: "sess-bg-3", WorkspaceID: "ws-1", Provider: protocol.ProviderCodex, ActiveTurnID: "turn-3", ActiveTurnState: protocol.TurnRunning, LastSeq: 3},
		{ID: "sess-bg-4", WorkspaceID: "ws-1", Provider: protocol.ProviderCodex, WaitingForSubagents: true, LastSeq: 4},
		{ID: "sess-idle", WorkspaceID: "ws-1", Provider: protocol.ProviderCodex, LastSeq: 9},
	}

	mock := startDelayedMockEngine(t, workspaces, sessions, rpcDelay)
	c := client.NewEngineClient(client.EngineClientOptions{
		RPCTimeout:    5 * time.Second,
		DeltaCoalesce: -1,
	})
	defer c.Close()
	c.AddHost(client.HostConfig{
		ID:    "local",
		Name:  "Mock",
		Kind:  client.HostLocal,
		URL:   mock.url,
		Token: "test-token",
	})

	// Register 3 watched panels before initial ConnectHost.
	unwatch1 := c.WatchPanelSession(client.SessionKey{HostID: "local", SessionID: "sess-panel-1"})
	defer unwatch1()
	unwatch2 := c.WatchPanelSession(client.SessionKey{HostID: "local", SessionID: "sess-panel-2"})
	defer unwatch2()
	unwatch3 := c.WatchPanelSession(client.SessionKey{HostID: "local", SessionID: "sess-panel-3"})
	defer unwatch3()

	var reloadedMu sync.Mutex
	reloaded := make(map[string]int)
	unsub := c.Subscribe(func(ev client.Event) {
		if ev.Kind == client.EventSessionReloaded && ev.HostID == "local" {
			reloadedMu.Lock()
			reloaded[ev.SessionID]++
			reloadedMu.Unlock()
		}
	})
	defer unsub()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 1. Initial ConnectHost:
	// Serial round-trip sum = 3 metadata + 3*2 watched panels + 4 background turns = 13 * 50ms = 650ms.
	start := time.Now()
	if err := c.ConnectHost(ctx, "local"); err != nil {
		t.Fatalf("ConnectHost: %v", err)
	}
	connectElapsed := time.Since(start)
	connectSerialSum := 13 * rpcDelay
	if connectElapsed >= connectSerialSum {
		t.Fatalf("ConnectHost took %v, expected faster than serial sum %v", connectElapsed, connectSerialSum)
	}

	maxMeta, maxSub, gets, subs := mock.snapshotMetrics()
	if maxMeta < 2 {
		t.Fatalf("expected concurrent metadata fetches on ConnectHost, maxMetaInFlight=%d", maxMeta)
	}
	if maxSub < 2 || maxSub > 4 {
		t.Fatalf("expected bounded concurrent subscription recovery (2..4) on ConnectHost, maxSubInFlight=%d", maxSub)
	}
	for _, sid := range []string{"sess-panel-1", "sess-panel-2", "sess-panel-3"} {
		if gets[sid] != 1 || subs[sid] != 1 {
			t.Fatalf("ConnectHost watched panel %s: gets=%d subs=%d, want 1/1", sid, gets[sid], subs[sid])
		}
		reloadedMu.Lock()
		n := reloaded[sid]
		reloadedMu.Unlock()
		if n != 1 {
			t.Fatalf("ConnectHost EventSessionReloaded(%s) = %d, want 1", sid, n)
		}
	}
	for _, sid := range []string{"sess-bg-1", "sess-bg-2", "sess-bg-3", "sess-bg-4"} {
		if gets[sid] != 0 || subs[sid] != 1 {
			t.Fatalf("ConnectHost background session %s: gets=%d subs=%d, want 0/1", sid, gets[sid], subs[sid])
		}
	}
	if subs["sess-idle"] != 0 || gets["sess-idle"] != 0 {
		t.Fatalf("ConnectHost unexpectedly subscribed idle session: gets=%d subs=%d", gets["sess-idle"], subs["sess-idle"])
	}

	// 2. Activate a session and run ReconnectHost:
	// Serial round-trip sum = 3 metadata + 4*2 (active + 3 panels) + 4 background turns = 15 * 50ms = 750ms.
	c.ActivateSession(client.SessionKey{HostID: "local", SessionID: "sess-active"})
	mock.resetMetrics()
	reloadedMu.Lock()
	reloaded = make(map[string]int)
	reloadedMu.Unlock()

	start = time.Now()
	if err := c.ReconnectHost(ctx, "local"); err != nil {
		t.Fatalf("ReconnectHost: %v", err)
	}
	reconnectElapsed := time.Since(start)
	reconnectSerialSum := 15 * rpcDelay
	if reconnectElapsed >= reconnectSerialSum {
		t.Fatalf("ReconnectHost took %v, expected faster than serial sum %v", reconnectElapsed, reconnectSerialSum)
	}

	maxMeta, maxSub, gets, subs = mock.snapshotMetrics()
	if maxMeta < 2 {
		t.Fatalf("expected concurrent metadata fetches on ReconnectHost, maxMetaInFlight=%d", maxMeta)
	}
	if maxSub < 2 || maxSub > 4 {
		t.Fatalf("expected bounded concurrent subscription recovery (2..4) on ReconnectHost, maxSubInFlight=%d", maxSub)
	}
	for _, sid := range []string{"sess-active", "sess-panel-1", "sess-panel-2", "sess-panel-3"} {
		if gets[sid] != 1 || subs[sid] != 1 {
			t.Fatalf("ReconnectHost reloaded session %s: gets=%d subs=%d, want 1/1", sid, gets[sid], subs[sid])
		}
		reloadedMu.Lock()
		n := reloaded[sid]
		reloadedMu.Unlock()
		if n != 1 {
			t.Fatalf("ReconnectHost EventSessionReloaded(%s) = %d, want 1", sid, n)
		}
	}
	for _, sid := range []string{"sess-bg-1", "sess-bg-2", "sess-bg-3", "sess-bg-4"} {
		if gets[sid] != 0 || subs[sid] != 1 {
			t.Fatalf("ReconnectHost background session %s: gets=%d subs=%d, want 0/1", sid, gets[sid], subs[sid])
		}
	}
	if subs["sess-idle"] != 0 || gets["sess-idle"] != 0 {
		t.Fatalf("ReconnectHost unexpectedly subscribed idle session: gets=%d subs=%d", gets["sess-idle"], subs["sess-idle"])
	}
}

func TestEngineClientParallelMetadataFailureCancelsSiblings(t *testing.T) {
	methods := []string{
		protocol.MethodWorkspaceList,
		protocol.MethodSessionList,
		protocol.MethodOrganizationGet,
	}

	for _, failMethod := range methods {
		t.Run(failMethod, func(t *testing.T) {
			mock := startDelayedMockEngine(t, nil, nil, 0)
			wantMsg := "boom:" + failMethod
			mock.mu.Lock()
			mock.failMethod = failMethod
			mock.failMsg = wantMsg
			mock.blockSiblings = true
			mock.blockTimeout = 2 * time.Second
			mock.mu.Unlock()

			c := client.NewEngineClient(client.EngineClientOptions{
				RPCTimeout:    5 * time.Second,
				DeltaCoalesce: -1,
			})
			defer c.Close()
			c.AddHost(client.HostConfig{
				ID:    "local",
				Name:  "Mock",
				Kind:  client.HostLocal,
				URL:   mock.url,
				Token: "test-token",
			})

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			start := time.Now()
			err := c.ConnectHost(ctx, "local")
			elapsed := time.Since(start)
			if err == nil {
				t.Fatalf("ConnectHost(%s failure) succeeded, want error", failMethod)
			}
			if errors.Is(err, context.Canceled) {
				t.Fatalf("ConnectHost returned sibling cancellation instead of real failure: %v", err)
			}
			if !strings.Contains(err.Error(), wantMsg) {
				t.Fatalf("ConnectHost error = %q, want substring %q", err.Error(), wantMsg)
			}
			if elapsed >= time.Second {
				t.Fatalf("ConnectHost waited %v for blocked sibling RPCs instead of cancelling promptly", elapsed)
			}

			hosts := c.Hosts()
			if len(hosts) != 1 || hosts[0].ConnState != client.ConnReconnecting || !strings.Contains(hosts[0].ErrorMessage, wantMsg) {
				t.Fatalf("unexpected host state after metadata failure: %+v", hosts)
			}

			// Clear the fault and verify the host can immediately reconnect cleanly.
			mock.mu.Lock()
			mock.failMethod = ""
			mock.blockSiblings = false
			mock.mu.Unlock()

			if err := c.ReconnectHost(ctx, "local"); err != nil {
				t.Fatalf("ReconnectHost after clearing fault: %v", err)
			}
			waitFor(t, 3*time.Second, "host connected after fault cleared", func() bool {
				hs := c.Hosts()
				return len(hs) == 1 && hs[0].ConnState == client.ConnConnected
			})
		})
	}
}

func TestDismissInterruptedNoticeLiveAndPersisted(t *testing.T) {
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "engine.db")
	st, err := storage.Open(dbPath)
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	ws, err := st.AddWorkspace("proj", t.TempDir(), "")
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := st.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderCodex,
		Title:       "Interrupted session",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, _, _, _, err := st.StartUserTurn("c1", protocol.TurnStartParams{
		SessionID: sess.ID,
		RequestID: "req-crash-1",
		Input:     protocol.TurnInput{Text: "unfinished task"},
	}); err != nil {
		t.Fatalf("StartUserTurn: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("storage.Close: %v", err)
	}

	ad := &fakeAdapter{
		provider: protocol.ProviderCodex,
		onPrompt: func(_ context.Context, s *fakeSession, _ string) {
			s.emit(harness.Event{Kind: harness.EventMessageDelta, Text: "resumed"})
			s.emit(harness.Event{Kind: harness.EventMessageCompleted, Text: "resumed"})
			s.emit(harness.Event{Kind: harness.EventTurnCompleted})
		},
	}
	eng, err := engine.Open(engine.Config{
		DataDir:  dataDir,
		Adapters: []harness.Adapter{ad},
	})
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	tok, err := transport.GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	ts := transport.NewTokenStore()
	ts.AddHash("test-desktop", "test-desktop", transport.HashToken(tok))
	srv := transport.NewServer(eng, ts, transport.ServerOptions{LoopbackOnly: true})
	wsURL, err := srv.Start("127.0.0.1:0")
	if err != nil {
		_ = eng.Close()
		t.Fatalf("srv.Start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = srv.Close(ctx)
		cancel()
		_ = eng.Close()
	})

	connectClient := func() *client.EngineClient {
		ec := client.NewEngineClient(client.EngineClientOptions{
			RPCTimeout:    3 * time.Second,
			DeltaCoalesce: -1,
		})
		t.Cleanup(func() { _ = ec.Close() })
		ec.AddHost(client.HostConfig{ID: "local", Name: "Local", Kind: client.HostLocal, URL: wsURL, Token: tok})
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := ec.ConnectHost(ctx, "local"); err != nil {
			t.Fatalf("ConnectHost: %v", err)
		}
		return ec
	}

	ec1 := connectClient()
	ec2 := connectClient()
	key := client.SessionKey{HostID: "local", SessionID: sess.ID}

	_, items1, _, err := ec1.SessionDetail(key)
	if err != nil {
		t.Fatalf("ec1.SessionDetail: %v", err)
	}
	var noticeID string
	for _, it := range items1 {
		if it.Kind == client.ItemStatusNotice && it.Notice != nil && it.Notice.Interrupted {
			if it.Notice.Dismissed {
				t.Fatalf("expected undismissed interrupted notice, got %+v", it.Notice)
			}
			noticeID = it.ID
		}
	}
	if noticeID == "" {
		t.Fatalf("interrupted notice not found in SessionDetail items: %+v", items1)
	}

	// Load session on ec2 so it subscribes to live updates.
	if _, _, _, err := ec2.SessionDetail(key); err != nil {
		t.Fatalf("ec2.SessionDetail: %v", err)
	}
	dismissedCh := make(chan client.StatusNotice, 2)
	unsub := ec2.Subscribe(func(ev client.Event) {
		if ev.Kind == client.EventItemCompleted && ev.ItemID == noticeID && ev.Item != nil && ev.Item.Notice != nil {
			dismissedCh <- *ev.Item.Notice
		}
	})
	defer unsub()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := ec1.DismissInterruptedNotice(ctx, key, noticeID); err != nil {
		t.Fatalf("DismissInterruptedNotice: %v", err)
	}

	select {
	case got := <-dismissedCh:
		if !got.Interrupted || !got.Dismissed {
			t.Fatalf("live update missing dismissed flags: %+v", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for live dismissed notice event on ec2")
	}

	// Fresh client reload must observe Dismissed=true from SQLite.
	ec3 := connectClient()
	_, items3, _, err := ec3.SessionDetail(key)
	if err != nil {
		t.Fatalf("ec3.SessionDetail: %v", err)
	}
	var reloaded *client.StatusNotice
	for _, it := range items3 {
		if it.ID == noticeID {
			reloaded = it.Notice
			break
		}
	}
	if reloaded == nil || !reloaded.Interrupted || !reloaded.Dismissed {
		t.Fatalf("reloaded notice not dismissed: %+v", reloaded)
	}
}

func TestRewindAcrossClients(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	prompts := make(chan string, 3)
	ad := &fakeAdapter{provider: protocol.ProviderPi, onPrompt: func(_ context.Context, s *fakeSession, text string) {
		prompts <- text
		s.emit(harness.Event{Kind: harness.EventMessageCompleted, ItemID: "answer", Text: "reply"})
		s.emit(harness.Event{Kind: harness.EventTurnCompleted})
	}}
	_, _, url, token := startTestEngineServer(t, ad)
	connect := func() *client.EngineClient {
		c := client.NewEngineClient(client.EngineClientOptions{DeltaCoalesce: -1})
		t.Cleanup(func() { c.Close() })
		c.AddHost(client.HostConfig{ID: "local", Name: "test", Kind: client.HostLocal, URL: url, Token: token})
		if err := c.ConnectHost(ctx, "local"); err != nil {
			t.Fatal(err)
		}
		return c
	}
	c := connect()
	ws, err := c.AddWorkspace(ctx, "local", "test", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ss, err := c.CreateSession(ctx, "local", ws.ID, client.ProviderPi, "")
	if err != nil {
		t.Fatal(err)
	}
	key := ss.Key()
	if _, _, _, err = c.SessionDetail(key); err != nil {
		t.Fatal(err)
	}
	other := connect()
	if _, _, _, err = other.SessionDetail(key); err != nil {
		t.Fatal(err)
	}
	wait := func(n int, rewound bool) []client.Item {
		t.Helper()
		var items []client.Item
		waitFor(t, 4*time.Second, "remote history", func() bool {
			cs, crows, _, cx := c.PanelSnapshot(key)
			s, rows, _, x := other.PanelSnapshot(key)
			items = rows
			return cx == nil && len(crows) == n && cs.ActiveTurnID == "" && cs.State == client.SessionIdle && (cs.Rewind != nil) == rewound &&
				x == nil && len(rows) == n && s.ActiveTurnID == "" && s.State == client.SessionIdle && (s.Rewind != nil) == rewound
		})
		return items
	}
	send := func(text string) string {
		t.Helper()
		if err := c.SendMessage(ctx, key, text, client.SendOptions{}); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-prompts:
			return got
		case <-ctx.Done():
			t.Fatal(ctx.Err())
			return ""
		}
	}
	send("keep-prefix")
	wait(2, false)
	send("discard-suffix")
	rows := wait(4, false)
	p := protocol.RewindRequest{TurnID: rows[2].TurnID}
	call := func(action string) {
		t.Helper()
		p.Action = action
		r, x := c.Rewind(ctx, key, p)
		if x != nil {
			t.Fatal(action, x)
		}
		p.Token = r.Token
	}
	call("preview")
	call("apply")
	wait(2, true)
	call("restore")
	wait(4, false)
	call("preview")
	call("apply")
	wait(2, true)
	got := send("replacement")
	if strings.Contains(got, "discard-suffix") || !strings.Contains(got, "keep-prefix") {
		t.Fatal("incorrect handoff")
	}
	wait(4, false)
}

func TestEngineClientWorktreesRemoteBranches(t *testing.T) {
	originBare := t.TempDir()
	root := t.TempDir()
	runGit := func(dir string, args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git -C %s %v: %v\n%s", dir, args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit(originBare, "init", "--bare")
	runGit(root, "init", "-b", "main")
	runGit(root, "config", "user.name", "Test")
	runGit(root, "config", "user.email", "test@example.invalid")
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(root, "add", "a.txt")
	runGit(root, "commit", "-m", "init")
	runGit(root, "remote", "add", "origin", originBare)
	runGit(root, "push", "-u", "origin", "main")
	runGit(root, "switch", "-c", "feature/demo")
	runGit(root, "push", "origin", "feature/demo")
	runGit(root, "switch", "main")
	runGit(root, "branch", "-D", "feature/demo")
	runGit(root, "fetch", "--all", "--prune")

	_, _, url, token := startTestEngineServer(t, &fakeAdapter{provider: protocol.ProviderPi})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c := client.NewEngineClient(client.EngineClientOptions{DeltaCoalesce: -1})
	defer c.Close()
	c.AddHost(client.HostConfig{ID: "local", Name: "Test", Kind: client.HostLocal, URL: url, Token: token})
	if err := c.ConnectHost(ctx, "local"); err != nil {
		t.Fatal(err)
	}
	ws, err := c.AddWorkspace(ctx, "local", "test", root)
	if err != nil {
		t.Fatal(err)
	}
	trees, err := c.Worktrees(ctx, "local", ws.ID)
	if err != nil || len(trees) == 0 {
		t.Fatalf("Worktrees: trees=%+v err=%v", trees, err)
	}
	if !slices.Contains(trees[0].RemoteBranches, "origin/main") || !slices.Contains(trees[0].RemoteBranches, "origin/feature/demo") {
		t.Fatalf("expected RemoteBranches forwarded over RPC, got %+v", trees[0].RemoteBranches)
	}
}
