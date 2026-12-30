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
const MaxTurnFrameBytes = MaxFrameBytes + protocol.MaxEncodedAttachmentBytes

// ErrAuthFailed indicates the Engine rejected the bearer token or origin during handshake.
var ErrAuthFailed = errors.New("engine authentication failed")

// Client is a pure-Go WebSocket JSON-RPC 2.0 client for talking to any local or remote shoald Engine.
// It intentionally depends only on internal/protocol and coder/websocket so mobile clients never pull Engine code.
type Client struct {
	ws      *websocket.Conn
	writeMu sync.Mutex
	nextID  atomic.Int64

	mu      sync.Mutex
	pending map[int64]pendingCall
	closed  bool

	events chan protocol.SessionEvent
	terms  chan protocol.TerminalNotification
	done   chan struct{}
	ctx    context.Context
	cancel context.CancelFunc
}

type pendingCall struct {
	ch      chan rpcResult
	onReply func(connCtx context.Context, raw json.RawMessage, err error)
}

type rpcResult struct {
	raw json.RawMessage
	err error
}

// Dial connects to a shoald WebSocket endpoint using Authorization: Bearer <token>.
func Dial(ctx context.Context, wsURL, token string) (*Client, error) {
	return DialWithOptions(ctx, wsURL, DialOptions{Token: token})
}

// DialWithOptions connects to a local loopback ws:// or remote wss:// shoald Engine with strict
// TLS verification (standard CA chain or explicit SHA-256 certificate fingerprint pinning).
func DialWithOptions(ctx context.Context, wsURL string, opts DialOptions) (*Client, error) {
	cleanURL, httpClient, err := validateAndBuildHTTPClient(wsURL, opts)
	if err != nil {
		return nil, err
	}
	hdr := http.Header{}
	if opts.Token != "" {
		hdr.Set("Authorization", "Bearer "+opts.Token)
	}
	ws, resp, err := websocket.Dial(ctx, cleanURL, &websocket.DialOptions{
		HTTPClient: httpClient,
		HTTPHeader: hdr,
	})
	if err != nil {
		return nil, classifyDialError(err, resp)
	}
	ws.SetReadLimit(MaxFrameBytes)
	return newClient(ws), nil
}

// newClient wraps an authenticated WebSocket with the Client's readers and channels.
func newClient(ws *websocket.Conn) *Client {
	connCtx, cancel := context.WithCancel(context.Background())
	c := &Client{
		ws:      ws,
		pending: make(map[int64]pendingCall),
		events:  make(chan protocol.SessionEvent, 256),
		terms:   make(chan protocol.TerminalNotification, 256),
		done:    make(chan struct{}),
		ctx:     connCtx,
		cancel:  cancel,
	}
	go c.readLoop()
	return c
}

// Events returns the channel of incoming session.event notifications.
func (c *Client) Events() <-chan protocol.SessionEvent {
	return c.events
}

// TerminalEvents returns the channel of terminal.output and terminal.exited notifications for
// every terminal this client opened or reattached to. They are transient and not part of Events.
func (c *Client) TerminalEvents() <-chan protocol.TerminalNotification {
	return c.terms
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
	return c.call(ctx, method, params, out, nil)
}

func (c *Client) call(ctx context.Context, method string, params, out any, onReply func(connCtx context.Context, raw json.RawMessage, err error)) error {
	id := c.nextID.Add(1)
	ch := make(chan rpcResult, 1)

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errors.New("rpc client closed")
	}
	c.pending[id] = pendingCall{ch: ch, onReply: onReply}
	c.mu.Unlock()

	// Marshal the request once so large attachments do not require a second base64 buffer.
	frame, err := json.Marshal(struct {
		JSONRPC string `json:"jsonrpc"`
		ID      int64  `json:"id"`
		Method  string `json:"method"`
		Params  any    `json:"params,omitempty"`
	}{protocol.JSONRPCVersion, id, method, params})
	if err != nil {
		c.deletePending(id)
		return err
	}

	limit := MaxFrameBytes
	if method == protocol.MethodTurnStart || method == protocol.MethodTurnSteer {
		limit = MaxTurnFrameBytes
	}
	if len(frame) > limit {
		c.deletePending(id)
		return fmt.Errorf("message exceeds %d byte transport limit", limit)
	}
	// The write takes the call's deadline but not its cancellation: a context
	// ended mid-write closes the connection every call shares.
	writeCtx, cancelWrite := c.writeContext(ctx)
	defer cancelWrite()
	c.writeMu.Lock()
	writeErr := c.ws.Write(writeCtx, websocket.MessageText, frame)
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

// writeContext bounds a frame's write by the connection, within the call's
// deadline when it has one.
func (c *Client) writeContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if deadline, ok := ctx.Deadline(); ok {
		return context.WithDeadline(c.ctx, deadline)
	}
	return c.ctx, func() {}
}

func (c *Client) Hello(ctx context.Context, params protocol.HelloParams) (protocol.HelloResult, error) {
	if params.ProtocolMajor == 0 {
		params.ProtocolMajor = protocol.ProtocolMajor
		params.ProtocolMinor = protocol.ProtocolMinor
	}
	var out protocol.HelloResult
	err := c.Call(ctx, protocol.MethodSystemHello, params, &out)
	if err != nil {
		var rpcErr *protocol.RPCError
		if errors.As(err, &rpcErr) && rpcErr.Code == protocol.ErrCodeVersionMismatch {
			return out, fmt.Errorf("%w: %w", ErrVersionMismatch, rpcErr)
		}
		return out, err
	}
	if out.ProtocolMajor != protocol.ProtocolMajor || out.ProtocolMinor != protocol.ProtocolMinor {
		return out, fmt.Errorf("%w: engine=%d.%d client=%d.%d", ErrVersionMismatch, out.ProtocolMajor, out.ProtocolMinor, protocol.ProtocolMajor, protocol.ProtocolMinor)
	}
	return out, nil
}

func (c *Client) Shutdown(ctx context.Context) error {
	return c.Call(ctx, protocol.MethodSystemShutdown, nil, nil)
}

func (c *Client) RemoteAccessStatus(ctx context.Context) (protocol.RemoteAccessStatus, error) {
	var out protocol.RemoteAccessStatus
	err := c.Call(ctx, protocol.MethodRemoteAccessStatus, nil, &out)
	return out, err
}

func (c *Client) SetRemoteAccess(ctx context.Context, enabled bool, listenAddr string) (protocol.RemoteAccessStatus, error) {
	var out protocol.RemoteAccessStatus
	err := c.Call(ctx, protocol.MethodRemoteAccessSet, protocol.RemoteAccessSetParams{
		Enabled:    enabled,
		ListenAddr: listenAddr,
	}, &out)
	return out, err
}

func (c *Client) CreateToken(ctx context.Context, label string) (protocol.TokenCreateResult, error) {
	var out protocol.TokenCreateResult
	err := c.Call(ctx, protocol.MethodAuthTokenCreate, protocol.TokenCreateParams{Label: label}, &out)
	return out, err
}

func (c *Client) ListTokens(ctx context.Context) ([]protocol.Credential, error) {
	var out protocol.TokenListResult
	err := c.Call(ctx, protocol.MethodAuthTokenList, nil, &out)
	return out.Credentials, err
}

func (c *Client) RevokeToken(ctx context.Context, credentialID string) error {
	return c.Call(ctx, protocol.MethodAuthTokenRevoke, protocol.TokenRevokeParams{CredentialID: credentialID}, nil)
}

// SetCredentialTerminal grants or withdraws a paired device's right to open terminals.
func (c *Client) SetCredentialTerminal(ctx context.Context, credentialID string, enabled bool) (protocol.Credential, error) {
	var out protocol.Credential
	err := c.Call(ctx, protocol.MethodAuthCredentialTerminalSet, protocol.CredentialTerminalSetParams{
		CredentialID: credentialID,
		Enabled:      enabled,
	}, &out)
	return out, err
}

// OpenTerminal starts an Engine-hosted terminal, or with params.TerminalID set reattaches to
// one this credential opened before. Output and exit arrive on TerminalEvents.
func (c *Client) OpenTerminal(ctx context.Context, params protocol.TerminalOpenParams) (protocol.TerminalOpenResult, error) {
	var out protocol.TerminalOpenResult
	err := c.Call(ctx, protocol.MethodTerminalOpen, params, &out)
	return out, err
}

// OpenTerminalWithHook is OpenTerminal with a callback invoked on the reader loop as soon as
// the reply frame is read, before any subsequent WebSocket frame is read. This lets the
// caller synchronize TerminalEvents notifications that arrived before the reply with those
// that arrive after it.
func (c *Client) OpenTerminalWithHook(ctx context.Context, params protocol.TerminalOpenParams, onReply func(connCtx context.Context, res protocol.TerminalOpenResult, err error)) (protocol.TerminalOpenResult, error) {
	var out protocol.TerminalOpenResult
	var hook func(context.Context, json.RawMessage, error)
	if onReply != nil {
		hook = func(connCtx context.Context, raw json.RawMessage, err error) {
			var res protocol.TerminalOpenResult
			if err == nil && len(raw) > 0 {
				err = json.Unmarshal(raw, &res)
			}
			onReply(connCtx, res, err)
		}
	}
	err := c.call(ctx, protocol.MethodTerminalOpen, params, &out, hook)
	return out, err
}

func (c *Client) WriteTerminal(ctx context.Context, terminalID string, data []byte) error {
	return c.Call(ctx, protocol.MethodTerminalInput, protocol.TerminalInputParams{TerminalID: terminalID, Data: data}, nil)
}

func (c *Client) ResizeTerminal(ctx context.Context, terminalID string, cols, rows uint16) error {
	return c.Call(ctx, protocol.MethodTerminalResize, protocol.TerminalResizeParams{TerminalID: terminalID, Cols: cols, Rows: rows}, nil)
}

func (c *Client) CloseTerminal(ctx context.Context, terminalID string) error {
	return c.Call(ctx, protocol.MethodTerminalClose, protocol.TerminalCloseParams{TerminalID: terminalID}, nil)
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

func (c *Client) UpdateWorkspace(ctx context.Context, params protocol.WorkspaceUpdateParams) (protocol.Workspace, error) {
	var out protocol.Workspace
	err := c.Call(ctx, protocol.MethodWorkspaceUpdate, params, &out)
	return out, err
}

func (c *Client) RenameWorkspace(ctx context.Context, workspaceID, name string) (protocol.Workspace, error) {
	return c.UpdateWorkspace(ctx, protocol.WorkspaceUpdateParams{
		WorkspaceID: workspaceID,
		Name:        &name,
	})
}

func (c *Client) SetWorkspaceIcon(ctx context.Context, workspaceID, icon string) (protocol.Workspace, error) {
	return c.UpdateWorkspace(ctx, protocol.WorkspaceUpdateParams{
		WorkspaceID: workspaceID,
		Icon:        &icon,
	})
}

func (c *Client) RemoveWorkspace(ctx context.Context, workspaceID string) error {
	return c.Call(ctx, protocol.MethodWorkspaceRemove, protocol.WorkspaceRemoveParams{
		WorkspaceID: workspaceID,
	}, nil)
}

func (c *Client) ListProviders(ctx context.Context) ([]protocol.Capabilities, error) {
	var out protocol.ProviderListResult
	err := c.Call(ctx, protocol.MethodProviderList, nil, &out)
	return out.Providers, err
}

func (c *Client) RefreshProviders(ctx context.Context) ([]protocol.Capabilities, error) {
	var out protocol.ProviderListResult
	err := c.Call(ctx, protocol.MethodProviderList, protocol.ProviderListParams{Refresh: true}, &out)
	return out.Providers, err
}

func (c *Client) ConfigureProvider(ctx context.Context, provider protocol.Provider, binaryPath string) (protocol.Capabilities, error) {
	var out protocol.Capabilities
	err := c.Call(ctx, protocol.MethodProviderConfigure, protocol.ProviderConfigureParams{
		Provider:   provider,
		BinaryPath: binaryPath,
	}, &out)
	return out, err
}

func (c *Client) InstallProvider(ctx context.Context, provider protocol.Provider) (protocol.Capabilities, error) {
	var out protocol.Capabilities
	err := c.Call(ctx, protocol.MethodProviderInstall, protocol.ProviderInstallParams{
		Provider: provider,
	}, &out)
	return out, err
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

func (c *Client) RegenerateSessionTitle(ctx context.Context, params protocol.SessionRegenerateTitleParams) (protocol.SessionRegenerateTitleResult, error) {
	var out protocol.SessionRegenerateTitleResult
	err := c.Call(ctx, protocol.MethodSessionRegenerateTitle, params, &out)
	return out, err
}

func (c *Client) DeleteSession(ctx context.Context, sessionID string) error {
	return c.Call(ctx, protocol.MethodSessionDelete, protocol.SessionDeleteParams{SessionID: sessionID}, nil)
}

// DeleteSessionTree deletes a session tree, handling the worktree at worktreePath
// as worktree says, and reports what became of it. The Engine must advertise
// protocol.FeatureSessionDeleteWorktree; an older one ignores both fields.
func (c *Client) DeleteSessionTree(ctx context.Context, sessionID, worktreePath string, worktree protocol.WorktreeDisposition) (protocol.SessionDeleteResult, error) {
	var result protocol.SessionDeleteResult
	err := c.Call(ctx, protocol.MethodSessionDelete, protocol.SessionDeleteParams{SessionID: sessionID, WorktreePath: worktreePath, Worktree: worktree}, &result)
	return result, err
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

func (c *Client) SteerTurn(ctx context.Context, params protocol.TurnSteerParams) (protocol.TurnSteerResult, error) {
	var out protocol.TurnSteerResult
	err := c.Call(ctx, protocol.MethodTurnSteer, params, &out)
	return out, err
}

func (c *Client) CancelTurn(ctx context.Context, params protocol.TurnCancelParams) (protocol.TurnCancelResult, error) {
	var out protocol.TurnCancelResult
	err := c.Call(ctx, protocol.MethodTurnCancel, params, &out)
	return out, err
}

func (c *Client) DismissInterruptedNotice(ctx context.Context, params protocol.TurnDismissInterruptedParams) error {
	return c.Call(ctx, protocol.MethodTurnDismissInterrupted, params, nil)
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
	c.pending = make(map[int64]pendingCall)
	c.mu.Unlock()
	for _, p := range pending {
		p.ch <- rpcResult{err: err}
	}
}

func (c *Client) readLoop() {
	defer close(c.done)
	defer close(c.events)
	defer close(c.terms)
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
		if n, ok := terminalNotification(msg); ok {
			select {
			case c.terms <- n:
			case <-c.ctx.Done():
				return
			}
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
				p, ok := c.pending[id]
				delete(c.pending, id)
				c.mu.Unlock()
				if ok {
					var replyErr error
					if msg.Error != nil {
						replyErr = msg.Error
					}
					if p.onReply != nil {
						p.onReply(c.ctx, msg.Result, replyErr)
					}
					if replyErr != nil {
						p.ch <- rpcResult{err: replyErr}
					} else {
						p.ch <- rpcResult{raw: msg.Result}
					}
				}
			}
		}
	}
}

// terminalNotification decodes a terminal.output or terminal.exited notification. A frame of
// either method that does not decode is dropped: it has no id to answer.
func terminalNotification(msg protocol.RPCMessage) (protocol.TerminalNotification, bool) {
	switch msg.Method {
	case protocol.MethodTerminalOutput:
		var out protocol.TerminalOutput
		if err := json.Unmarshal(msg.Params, &out); err != nil {
			return nil, false
		}
		return out, true
	case protocol.MethodTerminalExited:
		var ev protocol.TerminalExited
		if err := json.Unmarshal(msg.Params, &ev); err != nil {
			return nil, false
		}
		return ev, true
	}
	return nil, false
}
