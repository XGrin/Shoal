package rpcclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/coder/websocket"
)

// answeringServer is a websocket JSON-RPC server. It reports on receiving once
// it has read a megabyte of its first request, holds the rest until drain
// closes, and from then on answers each request with an empty result.
func answeringServer(receiving chan<- struct{}, drain <-chan struct{}) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		c.SetReadLimit(MaxTurnFrameBytes)
		defer c.Close(websocket.StatusNormalClosure, "")
		_, first, err := c.Reader(r.Context())
		if err != nil {
			return
		}
		if _, err := io.CopyN(io.Discard, first, 1<<20); err != nil {
			return
		}
		receiving <- struct{}{}
		<-drain
		_, _ = io.Copy(io.Discard, first)
		for {
			var req protocol.RPCMessage
			_, raw, err := c.Read(r.Context())
			if err != nil || json.Unmarshal(raw, &req) != nil {
				return
			}
			if len(req.ID) > 0 {
				reply, _ := json.Marshal(protocol.RPCMessage{JSONRPC: protocol.JSONRPCVersion, ID: req.ID, Result: json.RawMessage("{}")})
				if c.Write(r.Context(), websocket.MessageText, reply) != nil {
					return
				}
			}
		}
	}))
}

// A call cancelled while its frame is written must not close the connection
// every call shares: the UI cancels attachment reads as rows unmount.
func TestCallCancelledMidWriteKeepsConnection(t *testing.T) {
	receiving := make(chan struct{}, 1)
	drain := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(drain) }) }
	srv := answeringServer(receiving, drain)
	t.Cleanup(srv.Close)
	t.Cleanup(release)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	c, err := DialWithOptions(ctx, "ws://"+srv.Listener.Addr().String(), DialOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })

	// The frame is far larger than the socket buffers, so its write is still
	// under way, held by the server, when the call is cancelled.
	blocked, cancelBlocked := context.WithTimeout(ctx, 30*time.Second)
	done := make(chan error, 1)
	go func() {
		done <- c.Call(blocked, protocol.MethodTurnStart, map[string][]byte{"data": bytes.Repeat([]byte("x"), 24<<20)}, nil)
	}()
	select {
	case <-receiving:
	case <-time.After(30 * time.Second):
		t.Fatal("server received nothing of the request")
	}
	cancelBlocked()
	select {
	case <-c.Done():
		t.Fatal("cancelling a call mid-write closed the connection")
	case <-time.After(100 * time.Millisecond):
	}
	release()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled call: %v", err)
	}
	if err := c.Call(ctx, protocol.MethodSystemHello, nil, nil); err != nil {
		t.Fatalf("connection did not survive a call cancelled mid-write: %v", err)
	}
}
