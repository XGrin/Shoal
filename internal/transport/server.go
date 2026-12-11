package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/XGrin/Shoal/internal/engine"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/rpcclient"
	"github.com/XGrin/Shoal/internal/storage"
	"github.com/coder/websocket"
)

const (
	MaxFrameBytes           = rpcclient.MaxFrameBytes
	ClientSendQueueSize     = 256
	MaxSubscriptionsPerConn = 32
	PingInterval            = 30 * time.Second
)

// Server exposes an Engine over authenticated JSON-RPC 2.0 WebSocket.
type Server struct {
	eng          *engine.Engine
	tokens       *TokenStore
	loopbackOnly bool
	onShutdown   func()

	mu    sync.Mutex
	conns map[*clientConn]struct{}

	httpSrv *http.Server
	ln      net.Listener
}

// ServerOptions configures the WebSocket RPC server.
type ServerOptions struct {
	LoopbackOnly bool
	// OnShutdown is invoked on authenticated local loopback system.shutdown requests.
	OnShutdown func()
}

// NewServer constructs a WebSocket JSON-RPC server backed by eng and tokens.
func NewServer(eng *engine.Engine, tokens *TokenStore, opts ServerOptions) *Server {
	s := &Server{
		eng:          eng,
		tokens:       tokens,
		loopbackOnly: opts.LoopbackOnly,
		onShutdown:   opts.OnShutdown,
		conns:        make(map[*clientConn]struct{}),
	}
	tokens.SetRevokeHook(s.disconnectClient)
	return s
}

// Start listens on addr (e.g. "127.0.0.1:0") and serves WebSocket RPC at /rpc.
func (s *Server) Start(addr string) (string, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return "", err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/rpc", s.handleRPC)

	s.ln = ln
	s.httpSrv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		_ = s.httpSrv.Serve(ln)
	}()
	return "ws://" + ln.Addr().String() + "/rpc", nil
}

// Addr returns the bound listener address, or empty if not started.
func (s *Server) Addr() string {
	if s.ln == nil {
		return ""
	}
	return s.ln.Addr().String()
}

// Close stops accepting new connections and closes active RPC sessions cleanly.
func (s *Server) Close(ctx context.Context) error {
	s.mu.Lock()
	active := make([]*clientConn, 0, len(s.conns))
	for cc := range s.conns {
		active = append(active, cc)
	}
	s.mu.Unlock()
	for _, cc := range active {
		cc.close(websocket.StatusGoingAway, "engine shutting down")
	}
	if s.httpSrv != nil {
		return s.httpSrv.Shutdown(ctx)
	}
	return nil
}

func (s *Server) disconnectClient(clientID string) {
	s.mu.Lock()
	var targets []*clientConn
	for cc := range s.conns {
		if cc.clientID == clientID {
			targets = append(targets, cc)
		}
	}
	s.mu.Unlock()
	for _, cc := range targets {
		cc.close(websocket.StatusPolicyViolation, "token revoked")
	}
}

func (s *Server) handleRPC(w http.ResponseWriter, r *http.Request) {
	// Reject any browser Origin header so web pages cannot reach local/remote RPC.
	if strings.TrimSpace(r.Header.Get("Origin")) != "" {
		http.Error(w, "cross-origin requests are not allowed", http.StatusForbidden)
		return
	}
	// Protect loopback listeners against DNS rebinding via Host header check.
	if s.loopbackOnly && !isLoopbackHost(r.Host) {
		http.Error(w, "invalid Host header for loopback listener", http.StatusForbidden)
		return
	}

	// Authenticate strictly via Authorization: Bearer header (never query string).
	authHeader := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if !strings.HasPrefix(authHeader, prefix) {
		http.Error(w, "missing bearer token", http.StatusUnauthorized)
		return
	}
	clientID, ok := s.tokens.Verify(strings.TrimSpace(strings.TrimPrefix(authHeader, prefix)))
	if !ok {
		http.Error(w, "invalid bearer token", http.StatusUnauthorized)
		return
	}

	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		// Origin was explicitly rejected above.
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	ws.SetReadLimit(MaxFrameBytes)

	connCtx, connCancel := context.WithCancel(context.Background())
	cc := &clientConn{
		srv:      s,
		clientID: clientID,
		ws:       ws,
		ctx:      connCtx,
		cancel:   connCancel,
		sendCh:   make(chan []byte, ClientSendQueueSize),
		subs:     make(map[string]*engine.Subscription),
	}

	s.mu.Lock()
	s.conns[cc] = struct{}{}
	s.mu.Unlock()

	defer func() {
		cc.cleanup()
		s.mu.Lock()
		delete(s.conns, cc)
		s.mu.Unlock()
	}()

	go cc.writeLoop()
	go cc.pingLoop()
	cc.readLoop()
}

type clientConn struct {
	srv      *Server
	clientID string
	ws       *websocket.Conn
	ctx      context.Context
	cancel   context.CancelFunc
	sendCh   chan []byte

	subMu     sync.Mutex
	subs      map[string]*engine.Subscription
	closeOnce sync.Once
}

func (c *clientConn) close(code websocket.StatusCode, reason string) {
	c.closeOnce.Do(func() {
		c.cancel()
		_ = c.ws.Close(code, reason)
	})
}

func (c *clientConn) cleanup() {
	c.cancel()
	c.subMu.Lock()
	for _, sub := range c.subs {
		sub.Close()
	}
	c.subs = make(map[string]*engine.Subscription)
	c.subMu.Unlock()
	_ = c.ws.Close(websocket.StatusNormalClosure, "")
}

func (c *clientConn) enqueue(msg protocol.RPCMessage) bool {
	b, err := json.Marshal(msg)
	if err != nil {
		return false
	}
	select {
	case c.sendCh <- b:
		return true
	case <-c.ctx.Done():
		return false
	default:
		// Slow client: disconnect rather than blocking Engine fanout.
		c.close(websocket.StatusPolicyViolation, "slow consumer")
		return false
	}
}

func (c *clientConn) pingLoop() {
	ticker := time.NewTicker(PingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
			pingCtx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
			err := c.ws.Ping(pingCtx)
			cancel()
			if err != nil {
				c.close(websocket.StatusGoingAway, "ping timeout")
				return
			}
		}
	}
}

func (c *clientConn) writeLoop() {
	for {
		select {
		case <-c.ctx.Done():
			return
		case data := <-c.sendCh:
			writeCtx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
			err := c.ws.Write(writeCtx, websocket.MessageText, data)
			cancel()
			if err != nil {
				c.close(websocket.StatusInternalError, "write failed")
				return
			}
		}
	}
}

func (c *clientConn) readLoop() {
	for {
		typ, data, err := c.ws.Read(c.ctx)
		if err != nil {
			return
		}
		if typ != websocket.MessageText {
			continue
		}
		var req protocol.RPCMessage
		if err := json.Unmarshal(data, &req); err != nil {
			c.sendError(json.RawMessage("null"), protocol.ErrCodeParseError, "invalid JSON")
			continue
		}
		if req.JSONRPC != protocol.JSONRPCVersion || req.Method == "" {
			if len(req.ID) > 0 {
				c.sendError(req.ID, protocol.ErrCodeInvalidRequest, "invalid JSON-RPC 2.0 request")
			}
			continue
		}
		c.dispatch(req)
	}
}

func (c *clientConn) dispatch(req protocol.RPCMessage) {
	switch req.Method {
	case protocol.MethodSystemHello:
		var p protocol.HelloParams
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &p); err != nil {
				c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid hello params")
				return
			}
		}
		if p.ProtocolMajor != 0 && p.ProtocolMajor != protocol.ProtocolMajor {
			c.sendError(req.ID, protocol.ErrCodeVersionMismatch,
				fmt.Sprintf("unsupported protocol major %d (engine supports %d)", p.ProtocolMajor, protocol.ProtocolMajor))
			return
		}
		c.sendResult(req.ID, c.srv.eng.Hello())

	case protocol.MethodSystemShutdown:
		if !c.srv.loopbackOnly || c.srv.onShutdown == nil {
			c.sendError(req.ID, protocol.ErrCodeUnauthorized, "shutdown is only available on local loopback engines")
			return
		}
		c.sendResult(req.ID, map[string]bool{"ok": true})
		go func() {
			// Give writeLoop a brief moment to flush the RPC response before tearing down listener.
			time.Sleep(30 * time.Millisecond)
			c.srv.onShutdown()
		}()

	case protocol.MethodWorkspaceList:
		list, err := c.srv.eng.ListWorkspaces()
		if err != nil {
			c.sendMappedError(req.ID, err)
			return
		}
		c.sendResult(req.ID, protocol.WorkspaceListResult{Workspaces: list})

	case protocol.MethodWorkspaceAdd:
		var p protocol.WorkspaceAddParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid workspace.add params")
			return
		}
		ws, err := c.srv.eng.AddWorkspace(p)
		if err != nil {
			c.sendMappedError(req.ID, err)
			return
		}
		c.sendResult(req.ID, ws)

	case protocol.MethodWorkspaceRemove:
		var p protocol.WorkspaceRemoveParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid workspace.remove params")
			return
		}
		if err := c.srv.eng.RemoveWorkspace(p.WorkspaceID); err != nil {
			c.sendMappedError(req.ID, err)
			return
		}
		c.sendResult(req.ID, map[string]bool{"ok": true})

	case protocol.MethodSessionList:
		var p protocol.SessionListParams
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &p); err != nil {
				c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid session.list params")
				return
			}
		}
		list, err := c.srv.eng.ListSessions(p)
		if err != nil {
			c.sendMappedError(req.ID, err)
			return
		}
		c.sendResult(req.ID, protocol.SessionListResult{Sessions: list})

	case protocol.MethodSessionCreate:
		var p protocol.SessionCreateParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid session.create params")
			return
		}
		sess, err := c.srv.eng.CreateSession(p)
		if err != nil {
			c.sendMappedError(req.ID, err)
			return
		}
		c.sendResult(req.ID, sess)

	case protocol.MethodSessionUpdate:
		var p protocol.SessionUpdateParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid session.update params")
			return
		}
		sess, err := c.srv.eng.UpdateSession(p)
		if err != nil {
			c.sendMappedError(req.ID, err)
			return
		}
		c.sendResult(req.ID, sess)

	case protocol.MethodSessionGet:
		var p protocol.SessionGetParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid session.get params")
			return
		}
		snap, err := c.srv.eng.GetSessionSnapshot(p)
		if err != nil {
			c.sendMappedError(req.ID, err)
			return
		}
		c.sendResult(req.ID, snap)

	case protocol.MethodTurnStart:
		var p protocol.TurnStartParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid turn.start params")
			return
		}
		res, err := c.srv.eng.StartTurn(c.ctx, c.clientID, p)
		if err != nil {
			c.sendMappedError(req.ID, err)
			return
		}
		c.sendResult(req.ID, res)

	case protocol.MethodTurnCancel:
		var p protocol.TurnCancelParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid turn.cancel params")
			return
		}
		// Run CancelTurn asynchronously so slow provider interrupt does not block sibling RPCs.
		go func(id json.RawMessage, params protocol.TurnCancelParams) {
			res, err := c.srv.eng.CancelTurn(c.ctx, params.SessionID, params.TurnID)
			if err != nil {
				c.sendMappedError(id, err)
				return
			}
			c.sendResult(id, res)
		}(req.ID, p)

	case protocol.MethodApprovalRespond:
		var p protocol.ApprovalRespondParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid approval.respond params")
			return
		}
		ap, err := c.srv.eng.RespondApproval(c.ctx, c.clientID, p)
		if err != nil {
			c.sendMappedError(req.ID, err)
			return
		}
		c.sendResult(req.ID, protocol.ApprovalRespondResult{Approval: ap})

	case protocol.MethodSessionSubscribe:
		var p protocol.SessionSubscribeParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid session.subscribe params")
			return
		}
		c.subMu.Lock()
		tooMany := len(c.subs) >= MaxSubscriptionsPerConn
		c.subMu.Unlock()
		if tooMany {
			c.sendError(req.ID, protocol.ErrCodeInvalidRequest, "too many active subscriptions on connection")
			return
		}
		sub, err := c.srv.eng.Subscribe(p.SessionID, p.AfterSeq)
		if err != nil {
			c.sendMappedError(req.ID, err)
			return
		}
		c.subMu.Lock()
		c.subs[sub.ID] = sub
		c.subMu.Unlock()

		c.sendResult(req.ID, protocol.SessionSubscribeResult{
			SubscriptionID: sub.ID,
			SessionID:      p.SessionID,
			StartAfterSeq:  p.AfterSeq,
		})

		go func() {
			defer func() {
				c.subMu.Lock()
				delete(c.subs, sub.ID)
				c.subMu.Unlock()
			}()
			for ev := range sub.Events {
				raw, err := json.Marshal(ev)
				if err != nil {
					continue
				}
				if !c.enqueue(protocol.RPCMessage{
					JSONRPC: protocol.JSONRPCVersion,
					Method:  protocol.MethodSessionEvent,
					Params:  raw,
				}) {
					sub.Close()
					return
				}
			}
			if sub.Evicted() {
				// Per protocol spec: disconnect slow subscriber so it reconnects and catches up.
				c.close(websocket.StatusPolicyViolation, "slow consumer; reconnect and catch up")
			}
		}()

	case protocol.MethodSessionUnsubscribe:
		var p protocol.SessionUnsubscribeParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid session.unsubscribe params")
			return
		}
		c.subMu.Lock()
		sub, ok := c.subs[p.SubscriptionID]
		delete(c.subs, p.SubscriptionID)
		c.subMu.Unlock()
		if ok {
			sub.Close()
		}
		c.sendResult(req.ID, map[string]bool{"ok": true})

	default:
		c.sendError(req.ID, protocol.ErrCodeMethodNotFound, "unknown method: "+req.Method)
	}
}

func (c *clientConn) sendResult(id json.RawMessage, v any) {
	if len(id) == 0 {
		return
	}
	raw, err := json.Marshal(v)
	if err != nil {
		c.sendError(id, protocol.ErrCodeInternal, "marshal result failed")
		return
	}
	c.enqueue(protocol.RPCMessage{
		JSONRPC: protocol.JSONRPCVersion,
		ID:      id,
		Result:  raw,
	})
}

func (c *clientConn) sendError(id json.RawMessage, code int, message string) {
	if len(id) == 0 {
		return
	}
	c.enqueue(protocol.RPCMessage{
		JSONRPC: protocol.JSONRPCVersion,
		ID:      id,
		Error: &protocol.RPCError{
			Code:    code,
			Message: message,
		},
	})
}

func (c *clientConn) sendMappedError(id json.RawMessage, err error) {
	switch {
	case errors.Is(err, storage.ErrNotFound), errors.Is(err, engine.ErrNoActiveTurn):
		c.sendError(id, protocol.ErrCodeNotFound, err.Error())
	case errors.Is(err, storage.ErrSessionBusy):
		c.sendError(id, protocol.ErrCodeSessionBusy, err.Error())
	case errors.Is(err, storage.ErrIdempotencyConflict):
		c.sendError(id, protocol.ErrCodeIdempotencyConflict, err.Error())
	case errors.Is(err, storage.ErrApprovalConflict):
		c.sendError(id, protocol.ErrCodeApprovalConflict, err.Error())
	case errors.Is(err, storage.ErrCursorExpired):
		c.sendError(id, protocol.ErrCodeCursorExpired, err.Error())
	case errors.Is(err, engine.ErrProviderUnavailable):
		c.sendError(id, protocol.ErrCodeProviderUnavailable, err.Error())
	default:
		// Never leak raw OS paths, subprocess stderr, or internal stack traces over RPC.
		c.sendError(id, protocol.ErrCodeInternal, "internal engine error")
	}
}

// IsLoopbackAddr reports whether hostport targets a loopback address (127.0.0.1, ::1, localhost).
func IsLoopbackAddr(hostport string) bool {
	return isLoopbackHost(hostport)
}

func isLoopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
