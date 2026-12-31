package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type titleRPCAdapter struct {
	provider protocol.Provider
	models   protocol.ModelCatalog
	mu       sync.Mutex
	failMini bool
	reply    string
}

func (a *titleRPCAdapter) Provider() protocol.Provider { return a.provider }
func (a *titleRPCAdapter) Capabilities() protocol.Capabilities {
	return protocol.Capabilities{
		Provider:        a.provider,
		Available:       true,
		Streaming:       true,
		PermissionModes: []protocol.PermissionMode{protocol.PermReadOnly, protocol.PermAsk},
		ModelCatalog:    a.models,
	}
}
func (a *titleRPCAdapter) Start(_ context.Context, opts harness.StartOptions) (harness.Session, error) {
	a.mu.Lock()
	failMini := a.failMini
	reply := a.reply
	a.mu.Unlock()
	return &titleRPCSession{
		model:    opts.Model,
		failMini: failMini,
		reply:    reply,
		events:   make(chan harness.Event, 8),
	}, nil
}
func (a *titleRPCAdapter) Resume(ctx context.Context, opts harness.ResumeOptions) (harness.Session, error) {
	return a.Start(ctx, opts.StartOptions)
}

type titleRPCSession struct {
	model    string
	failMini bool
	reply    string
	events   chan harness.Event
	mu       sync.Mutex
	closed   bool
}

func (s *titleRPCSession) sendEvent(ev harness.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.events <- ev
}

func (s *titleRPCSession) ProviderSessionID() string { return "title-rpc-prov" }
func (s *titleRPCSession) Prompt(_ context.Context, in harness.PromptInput) error {
	go func() {
		if in.TurnID == "title-regen" && s.failMini && strings.Contains(s.model, "mini") {
			s.sendEvent(harness.Event{Kind: harness.EventTurnFailed, Error: "lightweight model overloaded"})
			return
		}
		text := "Reply: " + in.Text
		if in.TurnID == "title-regen" {
			text = s.reply
		}
		s.sendEvent(harness.Event{Kind: harness.EventMessageCompleted, Text: text})
		s.sendEvent(harness.Event{Kind: harness.EventTurnCompleted})
	}()
	return nil
}
func (s *titleRPCSession) Cancel(context.Context) error                              { return nil }
func (s *titleRPCSession) RespondApproval(_ context.Context, _ string, _ bool) error { return nil }
func (s *titleRPCSession) Events() <-chan harness.Event                              { return s.events }
func (s *titleRPCSession) Close() error {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.events)
	}
	s.mu.Unlock()
	return nil
}

func TestEngineClientRegenerateSessionTitleBroadcastAndFallback(t *testing.T) {
	ad := &titleRPCAdapter{
		provider: protocol.ProviderCodex,
		models: protocol.ModelCatalog{
			{ID: "gpt-5.4"},
			{ID: "gpt-5-mini"},
		},
		reply: "重构标题生成工作流",
	}
	_, _, wsURL, tok := startTestEngineServer(t, ad)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	ecA := client.NewEngineClient(client.EngineClientOptions{RPCTimeout: 5 * time.Second})
	defer ecA.Close()
	ecB := client.NewEngineClient(client.EngineClientOptions{RPCTimeout: 5 * time.Second})
	defer ecB.Close()

	for _, ec := range []*client.EngineClient{ecA, ecB} {
		ec.AddHost(client.HostConfig{
			ID:    "h1",
			Name:  "Engine",
			Kind:  client.HostLocal,
			URL:   wsURL,
			Token: tok,
		})
		if err := ec.ConnectHost(ctx, "h1"); err != nil {
			t.Fatalf("ConnectHost: %v", err)
		}
	}

	hosts := ecA.Hosts()
	if len(hosts) != 1 || !slices.Contains(hosts[0].Features, protocol.FeatureSessionRegenerateTitle) {
		t.Fatalf("expected FeatureSessionRegenerateTitle in Hello features, got %+v", hosts)
	}

	ws, err := ecA.AddWorkspace(ctx, "h1", "repo", t.TempDir())
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := ecA.CreateSession(ctx, "h1", ws.ID, client.ProviderCodex, "gpt-5.4")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if sess.HasMessages {
		t.Fatal("expected newly created session to report HasMessages=false")
	}

	// Empty session returns client.ErrEmptyConversation over RPC.
	if _, err := ecA.RegenerateSessionTitle(ctx, sess.Key()); !errors.Is(err, client.ErrEmptyConversation) {
		t.Fatalf("expected ErrEmptyConversation for empty session, got %v", err)
	}

	// Subscribe client B to observe cross-client session summary broadcast.
	bTitles := make(chan string, 8)
	unsubB := ecB.Subscribe(func(ev client.Event) {
		if ev.Kind == client.EventSessionUpdated && ev.SessionID == sess.ID && ev.Session != nil {
			select {
			case bTitles <- ev.Session.Title:
			default:
			}
		}
	})
	defer unsubB()

	// Send one message and wait for turn completion on ecA.
	aIdle := make(chan struct{}, 1)
	unsubA := ecA.Subscribe(func(ev client.Event) {
		if ev.Kind == client.EventSessionUpdated && ev.SessionID == sess.ID && ev.Session != nil &&
			ev.Session.State == client.SessionIdle && ev.Session.ActiveTurnID == "" && ev.Session.HasMessages {
			select {
			case aIdle <- struct{}{}:
			default:
			}
		}
	})
	defer unsubA()

	if err := ecA.SendMessage(ctx, sess.Key(), "帮我重构标题生成工作流", client.SendOptions{}); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	select {
	case <-aIdle:
	case <-ctx.Done():
		t.Fatal("timed out waiting for first turn to finish on ecA")
	}

	// 1. Lightweight model succeeds.
	res, err := ecA.RegenerateSessionTitle(ctx, sess.Key())
	if err != nil {
		t.Fatalf("RegenerateSessionTitle (lightweight): %v", err)
	}
	if !res.Updated || res.UsedFallback || res.Title != "重构标题生成工作流" {
		t.Fatalf("unexpected lightweight regen result: %+v", res)
	}

	// Verify remote client B receives the updated title via session summary broadcast.
	waitTitle := func(want string) {
		t.Helper()
		deadline := time.After(4 * time.Second)
		for {
			for _, s := range ecB.Sessions("h1", "") {
				if s.ID == sess.ID && s.Title == want {
					return
				}
			}
			select {
			case got := <-bTitles:
				if got == want {
					return
				}
			case <-deadline:
				t.Fatalf("client B did not receive title %q", want)
			}
		}
	}
	waitTitle("重构标题生成工作流")

	// 2. Lightweight model fails -> falls back to session model and sets UsedFallback=true.
	ad.mu.Lock()
	ad.failMini = true
	ad.reply = "回退模型生成的新标题"
	ad.mu.Unlock()

	res2, err := ecA.RegenerateSessionTitle(ctx, sess.Key())
	if err != nil {
		t.Fatalf("RegenerateSessionTitle (fallback): %v", err)
	}
	if !res2.Updated || !res2.UsedFallback || res2.Title != "回退模型生成的新标题" {
		t.Fatalf("unexpected fallback regen result: %+v", res2)
	}
	waitTitle("回退模型生成的新标题")

	// 3. Configure an explicit title model via SetOrganization, verify it survives a fresh client reconnect
	// and is used for title regeneration without changing the session's regular model.
	ad.mu.Lock()
	ad.failMini = false
	ad.reply = "指定模型生成的新标题"
	ad.mu.Unlock()

	org := ecA.Organization("h1")
	org.Agents.TitleModel = &protocol.TitleModelChoice{Provider: string(protocol.ProviderCodex), Model: "gpt-5.4"}
	if _, err := ecA.SetOrganization(ctx, "h1", org); err != nil {
		t.Fatalf("SetOrganization (title model): %v", err)
	}

	ecC := client.NewEngineClient(client.EngineClientOptions{RPCTimeout: 5 * time.Second})
	defer ecC.Close()
	ecC.AddHost(client.HostConfig{ID: "h1", Name: "Engine", Kind: client.HostLocal, URL: wsURL, Token: tok})
	if err := ecC.ConnectHost(ctx, "h1"); err != nil {
		t.Fatalf("ConnectHost C: %v", err)
	}
	if gotProv, gotMdl := client.AgentPrefs(ecC.Organization("h1").Agents).TitleModelChoice(); gotProv != client.ProviderCodex || gotMdl != "gpt-5.4" {
		t.Fatalf("reconnected client lost TitleModelChoice: got (%q, %q)", gotProv, gotMdl)
	}
	res3, err := ecC.RegenerateSessionTitle(ctx, sess.Key())
	if err != nil {
		t.Fatalf("RegenerateSessionTitle (configured): %v", err)
	}
	if !res3.Updated || res3.UsedFallback || res3.Model != "gpt-5.4" || res3.Title != "指定模型生成的新标题" {
		t.Fatalf("unexpected configured regen result: %+v", res3)
	}
	waitTitle("指定模型生成的新标题")
}

func TestEngineClientRegenerateSessionTitleOldEngineRejected(t *testing.T) {
	calledRegen := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		for {
			var req protocol.RPCMessage
			if err := wsjson.Read(r.Context(), conn, &req); err != nil {
				return
			}
			resp := protocol.RPCMessage{JSONRPC: protocol.JSONRPCVersion, ID: req.ID}
			switch req.Method {
			case protocol.MethodSystemHello:
				hello := protocol.HelloResult{
					EngineID:      "old-engine",
					Hostname:      "old",
					OS:            "darwin",
					Arch:          "arm64",
					PathSeparator: "/",
					ProtocolMajor: protocol.ProtocolMajor,
					ProtocolMinor: protocol.ProtocolMinor,
				}
				resp.Result, _ = json.Marshal(hello)
			case protocol.MethodWorkspaceList:
				resp.Result = json.RawMessage(`{"workspaces":[]}`)
			case protocol.MethodSessionList:
				resp.Result = json.RawMessage(`{"sessions":[]}`)
			case protocol.MethodOrganizationGet:
				resp.Result = json.RawMessage(`{}`)
			case protocol.MethodSessionRegenerateTitle:
				calledRegen = true
				resp.Error = &protocol.RPCError{Code: protocol.ErrCodeMethodNotFound, Message: "unknown method"}
			default:
				resp.Error = &protocol.RPCError{Code: protocol.ErrCodeMethodNotFound, Message: "unknown"}
			}
			_ = wsjson.Write(r.Context(), conn, resp)
		}
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	ec := client.NewEngineClient(client.EngineClientOptions{RPCTimeout: 5 * time.Second})
	defer ec.Close()
	ec.AddHost(client.HostConfig{ID: "old", Name: "Old", Kind: client.HostRemote, URL: wsURL, Token: "tok"})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := ec.ConnectHost(ctx, "old"); err != nil {
		t.Fatalf("ConnectHost: %v", err)
	}
	if _, err := ec.RegenerateSessionTitle(ctx, client.SessionKey{HostID: "old", SessionID: "s1"}); !errors.Is(err, client.ErrTitleRegenerateUnsupported) {
		t.Fatalf("expected ErrTitleRegenerateUnsupported, got %v", err)
	}
	if calledRegen {
		t.Fatal("client should not send session.regenerate_title to an Engine that did not advertise it")
	}
}
