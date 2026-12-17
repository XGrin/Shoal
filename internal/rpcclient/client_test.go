package rpcclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/coder/websocket"
)

// smallBufferListener keeps each accepted connection's receive buffer small, so
// a frame larger than the socket buffers blocks its writer until the server reads.
type smallBufferListener struct{ net.Listener }

func (l smallBufferListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		_ = c.(*net.TCPConn).SetReadBuffer(4096)
	}
	return c, err
}

// answeringServer is a websocket JSON-RPC server that reads nothing until drain
// closes, then answers each request with an empty result.
func answeringServer(drain <-chan struct{}) *httptest.Server {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		c.SetReadLimit(MaxTurnFrameBytes)
		defer c.Close(websocket.StatusNormalClosure, "")
		<-drain
		for {
			var req protocol.RPCMessage
			_, raw, err := c.Read(context.Background())
			if err != nil || json.Unmarshal(raw, &req) != nil {
				return
			}
			if len(req.ID) > 0 {
				reply, _ := json.Marshal(protocol.RPCMessage{JSONRPC: protocol.JSONRPCVersion, ID: req.ID, Result: json.RawMessage("{}")})
				if c.Write(context.Background(), websocket.MessageText, reply) != nil {
					return
				}
			}
		}
	}))
	srv.Listener = smallBufferListener{srv.Listener}
	srv.Start()
	return srv
}

// A call cancelled while its frame is written must not close the connection
// every call shares: the UI cancels attachment reads as rows unmount.
func TestCallCancelledMidWriteKeepsConnection(t *testing.T) {
	drain := make(chan struct{})
	srv := answeringServer(drain)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c, err := DialWithOptions(ctx, "ws://"+srv.Listener.Addr().String(), DialOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	// The frame is larger than the socket buffers, so its write waits for the
	// server to read, which it does only once the call has been cancelled.
	blocked, cancelBlocked := context.WithTimeout(ctx, 10*time.Second)
	done := make(chan error, 1)
	go func() {
		done <- c.Call(blocked, protocol.MethodTurnStart, map[string][]byte{"data": bytes.Repeat([]byte("x"), 8<<20)}, nil)
	}()
	time.Sleep(300 * time.Millisecond)
	cancelBlocked()
	close(drain)
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled call: %v", err)
	}
	if err := c.Call(ctx, protocol.MethodSystemHello, nil, nil); err != nil {
		t.Fatalf("connection did not survive a call cancelled mid-write: %v", err)
	}
}
