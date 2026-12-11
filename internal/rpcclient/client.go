package rpcclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/coder/websocket"
)

const MaxFrameBytes = 4 * 1024 * 1024

// ErrAuthFailed indicates the Engine rejected the bearer token or origin during handshake.
var ErrAuthFailed = errors.New("engine authentication failed")

// Client is a pure-Go WebSocket JSON-RPC 2.0 client for talking to any local or remote shoald Engine.
// It intentionally depends only on internal/protocol and coder/websocket so mobile clients never pull Engine code.
type Client struct {
	ws      *websocket.Conn
	writeMu sync.Mutex
	nextID  atomic.Int64

	mu      sync.Mutex
	pending map[int64]chan rpcResult
	closed  bool

	events chan protocol.SessionEvent
	done   chan struct{}
	ctx    context.Context
	cancel context.CancelFunc
}

type rpcResult struct {
	raw json.RawMessage
	err error
}

// Dial connects to a shoald WebSocket endpoint using Authorization: Bearer <token>.
func Dial(ctx context.Context, wsURL, token string) (*Client, error) {
	hdr := http.Header{}
	if token != "" {
		hdr.Set("Authorization", "Bearer "+token)
	}
	ws, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: hdr,
	})
	if err != nil {
		if resp != nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
			return nil, fmt.Errorf("%w: HTTP %d", ErrAuthFailed, resp.StatusCode)
		}
		return nil, err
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
	return c, nil
}

// Events returns the channel of incoming session.event notifications.
func (c *Client) Events() <-chan protocol.SessionEvent {
	return c.events
}

// Done is closed when the underlying WebSocket connection terminates.
func (c *Client) Done() <-chan struct{} {
	return c.done
}

// Close closes the WebSocket connection cleanly.
func (c *Client) Close() error {
	c.cancel()
	return c.ws.Close(websocket.StatusNormalClosure, "client closing")
}

// Call invokes any JSON-RPC 2.0 method and decodes its result into out (if non-nil).
func (c *Client) Call(ctx context.Context, method string, params, out any) error {
	id := c.nextID.Add(1)
	ch := make(chan rpcResult, 1)

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errors.New("rpc client closed")
	}
	c.pending[id] = ch
	c.mu.Unlock()

	var rawParams json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			c.deletePending(id)
			return err
		}
		rawParams = b
	}
	idRaw, _ := json.Marshal(id)
	frame, err := json.Marshal(protocol.RPCMessage{
		JSONRPC: protocol.JSONRPCVersion,
		ID:      idRaw,
		Method:  method,
		Params:  rawParams,
	})
	if err != nil {
		c.deletePending(id)
		return err
	}

	c.writeMu.Lock()
	writeErr := c.ws.Write(ctx, websocket.MessageText, frame)
	c.writeMu.Unlock()
	if writeErr != nil {
		c.deletePending(id)
		return writeErr
	}

	select {
	case res := <-ch:
		if res.err != nil {
			return res.err
		}
		if out != nil && len(res.raw) > 0 {
			return json.Unmarshal(res.raw, out)
		}
		return nil
	case <-ctx.Done():
		c.deletePending(id)
		return ctx.Err()
	}
}

func (c *Client) Hello(ctx context.Context, params protocol.HelloParams) (protocol.HelloResult, error) {
	if params.ProtocolMajor == 0 {
		params.ProtocolMajor = protocol.ProtocolMajor
		params.ProtocolMinor = protocol.ProtocolMinor
	}
	var out protocol.HelloResult
	err := c.Call(ctx, protocol.MethodSystemHello, params, &out)
	return out, err
}

func (c *Client) Shutdown(ctx context.Context) error {
	return c.Call(ctx, protocol.MethodSystemShutdown, nil, nil)
}

func (c *Client) AddWorkspace(ctx context.Context, params protocol.WorkspaceAddParams) (protocol.Workspace, error) {
	var out protocol.Workspace
	err := c.Call(ctx, protocol.MethodWorkspaceAdd, params, &out)
	return out, err
}

func (c *Client) ListWorkspaces(ctx context.Context) ([]protocol.Workspace, error) {
	var out protocol.WorkspaceListResult
	err := c.Call(ctx, protocol.MethodWorkspaceList, nil, &out)
	return out.Workspaces, err
}

func (c *Client) RemoveWorkspace(ctx context.Context, workspaceID string) error {
	return c.Call(ctx, protocol.MethodWorkspaceRemove, protocol.WorkspaceRemoveParams{
		WorkspaceID: workspaceID,
	}, nil)
}

func (c *Client) CreateSession(ctx context.Context, params protocol.SessionCreateParams) (protocol.Session, error) {
	var out protocol.Session
	err := c.Call(ctx, protocol.MethodSessionCreate, params, &out)
	return out, err
}

func (c *Client) UpdateSession(ctx context.Context, params protocol.SessionUpdateParams) (protocol.Session, error) {
	var out protocol.Session
	err := c.Call(ctx, protocol.MethodSessionUpdate, params, &out)
	return out, err
}

func (c *Client) ListSessions(ctx context.Context, params protocol.SessionListParams) ([]protocol.Session, error) {
	var out protocol.SessionListResult
	err := c.Call(ctx, protocol.MethodSessionList, params, &out)
	return out.Sessions, err
}

func (c *Client) GetSession(ctx context.Context, params protocol.SessionGetParams) (protocol.SessionSnapshot, error) {
	var out protocol.SessionSnapshot
	err := c.Call(ctx, protocol.MethodSessionGet, params, &out)
	return out, err
}

func (c *Client) StartTurn(ctx context.Context, params protocol.TurnStartParams) (protocol.TurnStartResult, error) {
	var out protocol.TurnStartResult
	err := c.Call(ctx, protocol.MethodTurnStart, params, &out)
	return out, err
}

func (c *Client) CancelTurn(ctx context.Context, params protocol.TurnCancelParams) (protocol.TurnCancelResult, error) {
	var out protocol.TurnCancelResult
	err := c.Call(ctx, protocol.MethodTurnCancel, params, &out)
	return out, err
}

func (c *Client) RespondApproval(ctx context.Context, params protocol.ApprovalRespondParams) (protocol.ApprovalRespondResult, error) {
	var out protocol.ApprovalRespondResult
	err := c.Call(ctx, protocol.MethodApprovalRespond, params, &out)
	return out, err
}

func (c *Client) Subscribe(ctx context.Context, sessionID string, afterSeq int64) (protocol.SessionSubscribeResult, error) {
	var out protocol.SessionSubscribeResult
	err := c.Call(ctx, protocol.MethodSessionSubscribe, protocol.SessionSubscribeParams{
		SessionID: sessionID,
		AfterSeq:  afterSeq,
	}, &out)
	return out, err
}

func (c *Client) Unsubscribe(ctx context.Context, subID string) error {
	return c.Call(ctx, protocol.MethodSessionUnsubscribe, protocol.SessionUnsubscribeParams{
		SubscriptionID: subID,
	}, nil)
}

func (c *Client) deletePending(id int64) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

func (c *Client) failAll(err error) {
	c.mu.Lock()
	c.closed = true
	pending := c.pending
	c.pending = make(map[int64]chan rpcResult)
	c.mu.Unlock()
	for _, ch := range pending {
		ch <- rpcResult{err: err}
	}
}

func (c *Client) readLoop() {
	defer close(c.done)
	defer close(c.events)
	for {
		_, data, err := c.ws.Read(c.ctx)
		if err != nil {
			c.failAll(fmt.Errorf("connection closed: %w", err))
			return
		}
		var msg protocol.RPCMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}
		if msg.Method == protocol.MethodSessionEvent {
			var ev protocol.SessionEvent
			if err := json.Unmarshal(msg.Params, &ev); err == nil {
				select {
				case c.events <- ev:
				case <-c.ctx.Done():
					return
				}
			}
			continue
		}
		if len(msg.ID) > 0 {
			var id int64
			if err := json.Unmarshal(msg.ID, &id); err == nil {
				c.mu.Lock()
				ch, ok := c.pending[id]
				delete(c.pending, id)
				c.mu.Unlock()
				if ok {
					if msg.Error != nil {
						ch <- rpcResult{err: msg.Error}
					} else {
						ch <- rpcResult{raw: msg.Result}
					}
				}
			}
		}
	}
}
