package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/coder/websocket"
)

// oldEngine stands in for an Engine as it was before worktree choices: its hello
// names no features, and session.delete goes by the cleanup settings alone. It
// ignores fields it does not know and answers as if all had gone as asked. With
// advertise set it names the feature nonetheless, and still answers without a word
// about the worktree, the way a broken Engine would.
type oldEngine struct {
	url       string
	advertise bool

	mu      sync.Mutex
	deletes []protocol.SessionDeleteParams
}

func startOldEngine(t *testing.T, advertise bool) *oldEngine {
	t.Helper()
	e := &oldEngine{advertise: advertise}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer ws.CloseNow()
		ctx := r.Context()
		for {
			_, data, err := ws.Read(ctx)
			if err != nil {
				return
			}
			var req protocol.RPCMessage
			if err := json.Unmarshal(data, &req); err != nil {
				continue
			}
			if len(req.ID) == 0 {
				continue
			}
			resp := protocol.RPCMessage{JSONRPC: "2.0", ID: req.ID}
			switch req.Method {
			case protocol.MethodSystemHello:
				hello := protocol.HelloResult{EngineID: "old-engine", Hostname: "old", OS: "darwin", Arch: "arm64", PathSeparator: "/",
					ProtocolMajor: protocol.ProtocolMajor, ProtocolMinor: protocol.ProtocolMinor}
				if e.advertise {
					hello.Features = []string{protocol.FeatureSessionDeleteWorktree}
				}
				resp.Result, _ = json.Marshal(hello)
			case protocol.MethodWorkspaceList:
				resp.Result, _ = json.Marshal(protocol.WorkspaceListResult{})
			case protocol.MethodSessionList:
				resp.Result, _ = json.Marshal(protocol.SessionListResult{})
			case protocol.MethodOrganizationGet:
				resp.Result, _ = json.Marshal(protocol.Organization{})
			case protocol.MethodSessionDelete:
				var p protocol.SessionDeleteParams
				_ = json.Unmarshal(req.Params, &p)
				e.mu.Lock()
				e.deletes = append(e.deletes, p)
				e.mu.Unlock()
				// Whatever was asked of the worktree, the old Engine only says deleted.
				resp.Result, _ = json.Marshal(protocol.SessionDeleteResult{Deleted: true})
			default:
				resp.Error = &protocol.RPCError{Code: protocol.ErrCodeMethodNotFound, Message: "old engine: " + req.Method}
			}
			out, _ := json.Marshal(resp)
			if err := ws.Write(ctx, websocket.MessageText, out); err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	e.url = "ws" + srv.URL[len("http"):]
	return e
}

func (e *oldEngine) deleteCalls() []protocol.SessionDeleteParams {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]protocol.SessionDeleteParams(nil), e.deletes...)
}

// connectOldEngine connects a candidate client to the stand-in and waits for the host.
func connectOldEngine(t *testing.T, e *oldEngine) *client.EngineClient {
	t.Helper()
	c := client.NewEngineClient(client.EngineClientOptions{})
	c.AddHost(client.HostConfig{ID: "old", Name: "Old Engine", Kind: client.HostLocal, URL: e.url, Token: "test-token"})
	t.Cleanup(func() { _ = c.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.ConnectHost(ctx, "old"); err != nil {
		t.Fatalf("ConnectHost: %v", err)
	}
	return c
}

// A new client must never send a worktree choice to an Engine that cannot take
// it: the Engine would delete the session by its cleanup settings, remove a
// worktree the user chose to keep, and answer as if it had kept it.
func TestEngineClientWorktreeChoiceNeedsEngineFeature(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	key := client.SessionKey{HostID: "old", SessionID: "sess-1"}
	const worktree = "/engines/old/worktrees/feat-x"

	old := startOldEngine(t, false)
	c := connectOldEngine(t, old)
	if hosts := c.Hosts(); len(hosts) != 1 || len(hosts[0].Features) != 0 {
		t.Fatalf("old engine should name no features: %+v", c.Hosts())
	}
	for _, disposition := range []protocol.WorktreeDisposition{protocol.WorktreeKeep, protocol.WorktreeRemove, protocol.WorktreeRemoveKeepBranch} {
		_, err := c.DeleteSessionTree(ctx, key, worktree, disposition)
		if !errors.Is(err, client.ErrWorktreeChoiceUnsupported) {
			t.Fatalf("DeleteSessionTree(%s) = %v, want ErrWorktreeChoiceUnsupported", disposition, err)
		}
	}
	if calls := old.deleteCalls(); len(calls) != 0 {
		t.Fatalf("a worktree choice reached an Engine without the feature: %+v", calls)
	}

	// The plain delete is what the Engine always took; it still goes through.
	if err := c.DeleteSession(ctx, key); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	if calls := old.deleteCalls(); len(calls) != 1 || calls[0].SessionID != key.SessionID || calls[0].Worktree != protocol.WorktreeBySettings || calls[0].WorktreePath != "" {
		t.Fatalf("plain delete sent as %+v", calls)
	}
}

// An Engine that names the feature but answers without saying what became of the
// worktree is not reported as success: the tree is gone, and the choice's outcome
// is unknown.
func TestEngineClientWorktreeOutcomeMustBeReported(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	key := client.SessionKey{HostID: "old", SessionID: "sess-2"}

	old := startOldEngine(t, true)
	c := connectOldEngine(t, old)
	result, err := c.DeleteSessionTree(ctx, key, "/engines/old/worktrees/feat-x", protocol.WorktreeKeep)
	if !errors.Is(err, client.ErrWorktreeOutcomeUnreported) || !result.Deleted {
		t.Fatalf("DeleteSessionTree = %+v, %v; want Deleted with ErrWorktreeOutcomeUnreported", result, err)
	}
	if calls := old.deleteCalls(); len(calls) != 1 || calls[0].Worktree != protocol.WorktreeKeep || calls[0].WorktreePath != "/engines/old/worktrees/feat-x" {
		t.Fatalf("the choice should have been sent once, as asked: %+v", calls)
	}
}
