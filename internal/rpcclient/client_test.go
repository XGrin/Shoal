package rpcclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/coder/websocket"
)

// oneConnListener serves conn, then holds Accept until Close.
type oneConnListener struct {
	conn   net.Conn
	closed chan struct{}
	once   sync.Once
}

func (l *oneConnListener) Accept() (net.Conn, error) {
	if l.conn != nil {
		c := l.conn
		l.conn = nil
		return c, nil
	}
	<-l.closed
	return nil, net.ErrClosed
}

func (l *oneConnListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *oneConnListener) Addr() net.Addr { return pipeAddr{} }

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "pipe" }

// pipedClient returns a Client whose websocket runs over a pipe to the returned
// server side, so a frame's write completes only as the server reads it, whatever
// the host's socket buffers hold. The Client is made as DialWithOptions makes one.
func pipedClient(t *testing.T) (*Client, *websocket.Conn) {
	t.Helper()
	clientEnd, serverEnd := net.Pipe()
	accepted := make(chan *websocket.Conn, 1)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := websocket.Accept(w, r, nil); err == nil {
			accepted <- c
		}
	})}
	go srv.Serve(&oneConnListener{conn: serverEnd, closed: make(chan struct{})})
	t.Cleanup(func() { _ = srv.Close() })
	overPipe := &http.Client{Transport: &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) { return clientEnd, nil }}}
	ws, _, err := websocket.Dial(context.Background(), "ws://shoal.test/", &websocket.DialOptions{HTTPClient: overPipe})
	if err != nil {
		t.Fatal(err)
	}
	ws.SetReadLimit(MaxFrameBytes)
	connCtx, cancel := context.WithCancel(context.Background())
	c := &Client{
		ws:      ws,
		pending: make(map[int64]chan rpcResult),
		events:  make(chan protocol.SessionEvent, 256),
		done:    make(chan struct{}),
		ctx:     connCtx,
		cancel:  cancel,
	}
	go c.readLoop()
	server := <-accepted
	server.SetReadLimit(MaxTurnFrameBytes)
	return c, server
}

// A call cancelled while its frame is written must not close the connection
// every call shares: the UI cancels attachment reads as rows unmount.
func TestCallCancelledMidWriteKeepsConnection(t *testing.T) {
	c, server := pipedClient(t)
	t.Cleanup(func() { _ = c.Close() })
	receiving := make(chan struct{}, 1)
	drain := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(drain) }) }
	t.Cleanup(release)
	go func() {
		defer server.Close(websocket.StatusNormalClosure, "")
		// The first request is held after its first kilobyte until drain closes.
		_, first, err := server.Reader(context.Background())
		if err != nil {
			return
		}
		if _, err := io.CopyN(io.Discard, first, 1<<10); err != nil {
			return
		}
		receiving <- struct{}{}
		<-drain
		_, _ = io.Copy(io.Discard, first)
		for {
			var req protocol.RPCMessage
			_, raw, err := server.Read(context.Background())
			if err != nil || json.Unmarshal(raw, &req) != nil {
				return
			}
			if len(req.ID) > 0 {
				reply, _ := json.Marshal(protocol.RPCMessage{JSONRPC: protocol.JSONRPCVersion, ID: req.ID, Result: json.RawMessage("{}")})
				if server.Write(context.Background(), websocket.MessageText, reply) != nil {
					return
				}
			}
		}
	}()
	blocked, cancelBlocked := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- c.Call(blocked, protocol.MethodTurnStart, map[string][]byte{"data": bytes.Repeat([]byte("x"), 64<<10)}, nil)
	}()
	select {
	case <-receiving:
	case <-time.After(10 * time.Second):
		t.Fatal("server received nothing of the request")
	}
	// Over the pipe the rest of the frame cannot have left the client: the
	// call is cancelled with its frame still being written.
	select {
	case err := <-done:
		t.Fatalf("the call ended before its frame was read: %v", err)
	default:
	}
	cancelBlocked()
	select {
	case <-c.Done():
		t.Fatal("cancelling a call mid-write closed the connection")
	case <-time.After(100 * time.Millisecond):
	}
	release()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled call: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the cancelled call did not return once its frame was read")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.Call(ctx, protocol.MethodSystemHello, nil, nil); err != nil {
		t.Fatalf("connection did not survive a call cancelled mid-write: %v", err)
	}
}
