package transport

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/XGrin/Shoal/internal/engine"
	"github.com/XGrin/Shoal/internal/projectdir"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/rpcclient"
	"github.com/XGrin/Shoal/internal/storage"
	"github.com/coder/websocket"
)

const (
	MaxFrameBytes       = rpcclient.MaxFrameBytes
	ClientSendQueueSize = 256
	// ClientTerminalQueueSize is how many terminal notifications a connection queues apart
	// from its control plane, each up to one chunk of output. Full, the terminal's output
	// waits, which is a shell's flow control; the control plane's queue is never theirs to
	// fill, so a shell's output cannot make the connection a slow consumer.
	ClientTerminalQueueSize = 64
	MaxSubscriptionsPerConn = 32
	DefaultMaxConnections   = 64
	PingInterval            = 30 * time.Second
)

// Server exposes an Engine over authenticated JSON-RPC 2.0 WebSocket (loopback ws:// or remote wss://).
type Server struct {
	eng             *engine.Engine
	tokens          *TokenStore
	loopbackOnly    bool
	onShutdown      func()
	remoteStatus    func() protocol.RemoteAccessStatus
	setRemoteAccess func(ctx context.Context, enabled bool, listenAddr string) (protocol.RemoteAccessStatus, error)
	maxConns        int
	authLimiter     *AuthRateLimiter

	mu          sync.Mutex
	closing     bool
	activeConns int
	conns       map[*clientConn]struct{}

	httpSrv       *http.Server
	ln            net.Listener
	serveDone     chan struct{}
	unregRevoke   func()
	unregHost     func()
	unregPresence func()
	serveErrCh    chan error

	// subscribeRegistered, when set, runs after the Engine has registered a session.subscribe
	// subscription and before the connection records it. Only tests set it, to publish
	// lifecycle events inside that window deterministically.
	subscribeRegistered func()
}

// ServerOptions configures the WebSocket RPC server.
type ServerOptions struct {
	LoopbackOnly bool
	// OnShutdown is invoked on authenticated local loopback system.shutdown requests.
	OnShutdown func()
	// RemoteStatus / SetRemoteAccess optionally let local loopback admins toggle remote WSS access live.
	RemoteStatus    func() protocol.RemoteAccessStatus
	SetRemoteAccess func(ctx context.Context, enabled bool, listenAddr string) (protocol.RemoteAccessStatus, error)
	// MaxConnections caps concurrent WebSocket RPC clients (defaults to DefaultMaxConnections).
	MaxConnections int
	// AuthFailLimit caps auth failures per IP per minute (defaults to 10; <0 disables).
	AuthFailLimit int
}

// NewServer constructs a WebSocket JSON-RPC server backed by eng and tokens.
func NewServer(eng *engine.Engine, tokens *TokenStore, opts ServerOptions) *Server {
	maxConns := opts.MaxConnections
	if maxConns <= 0 {
		maxConns = DefaultMaxConnections
	}
	var limiter *AuthRateLimiter
	if opts.AuthFailLimit >= 0 {
		limit := opts.AuthFailLimit
		if limit == 0 {
			limit = 10
		}
		limiter = NewAuthRateLimiter(limit, time.Minute)
	}
	s := &Server{
		eng:             eng,
		tokens:          tokens,
		loopbackOnly:    opts.LoopbackOnly,
		onShutdown:      opts.OnShutdown,
		remoteStatus:    opts.RemoteStatus,
		setRemoteAccess: opts.SetRemoteAccess,
		maxConns:        maxConns,
		authLimiter:     limiter,
		conns:           make(map[*clientConn]struct{}),
		serveErrCh:      make(chan error, 1),
	}
	return s
}

// Start listens on addr (e.g. "127.0.0.1:0") and serves plaintext WebSocket RPC at /rpc.
// Plaintext Start is strictly restricted to loopback addresses.
func (s *Server) Start(addr string) (string, error) {
	if !IsLoopbackAddr(addr) {
		return "", fmt.Errorf("refusing plaintext ws:// listener on non-loopback address %q (use StartTLS for remote WSS)", addr)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return "", err
	}
	return s.serveListener(ln, "ws")
}

// StartTLS listens on addr over TLS 1.2+ and serves authenticated WSS RPC at /rpc.
func (s *Server) StartTLS(addr string, cert tls.Certificate) (string, error) {
	rawLn, err := net.Listen("tcp", addr)
	if err != nil {
		return "", err
	}
	tlsCfg := &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{cert},
	}
	tlsLn := tls.NewListener(rawLn, tlsCfg)
	return s.serveListener(tlsLn, "wss")
}

func (s *Server) serveListener(ln net.Listener, scheme string) (string, error) {
	mux := http.NewServeMux()
	mux.HandleFunc("/rpc", s.handleRPC)

	s.mu.Lock()
	if s.unregRevoke == nil && s.tokens != nil {
		s.unregRevoke = s.tokens.AddRevokeHook(s.disconnectClient)
	}
	if s.unregHost == nil && s.eng != nil {
		s.unregHost = s.eng.AddHostHook(s.broadcastHostEvent)
	}
	// Device management lives on the loopback listener, so only it reports device presence.
	if s.unregPresence == nil && s.tokens != nil && s.loopbackOnly {
		s.unregPresence = s.tokens.AddPresenceHook(s.broadcastCredentialsChanged)
	}
	s.ln = ln
	s.httpSrv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	s.serveDone = make(chan struct{})
	s.mu.Unlock()
	go func() {
		defer close(s.serveDone)
		err := s.httpSrv.Serve(ln)
		if err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
			select {
			case s.serveErrCh <- err:
			default:
			}
		}
	}()
	u := &url.URL{
		Scheme: scheme,
		Host:   ln.Addr().String(),
		Path:   "/rpc",
	}
	return u.String(), nil
}

// ServeErr receives an error if the underlying HTTP/TLS listener terminates unexpectedly.
func (s *Server) ServeErr() <-chan error {
	return s.serveErrCh
}

// Addr returns the bound listener address, or empty if not started.
func (s *Server) Addr() string {
	if s.ln == nil {
		return ""
	}
	return s.ln.Addr().String()
}

// Close stops accepting RPC connections, closes active WebSocket clients, and drains the
// HTTP server cleanly within ctx. Shutdown closes the listener itself: closing it here
// first would come back as net.ErrClosed from Shutdown whenever its Serve goroutine has not
// untracked the listener yet. Close then waits for Serve to return, because a Serve goroutine
// that had not registered the listener yet is not seen by Shutdown and closes it on its way out.
func (s *Server) Close(ctx context.Context) error {
	s.mu.Lock()
	s.closing = true
	unreg := s.unregRevoke
	s.unregRevoke = nil
	unregHostHook := s.unregHost
	s.unregHost = nil
	unregPresence := s.unregPresence
	s.unregPresence = nil
	serveDone := s.serveDone
	active := make([]*clientConn, 0, len(s.conns))
	for cc := range s.conns {
		active = append(active, cc)
	}
	s.mu.Unlock()

	if unreg != nil {
		unreg()
	}
	if unregHostHook != nil {
		unregHostHook()
	}
	if unregPresence != nil {
		unregPresence()
	}
	for _, cc := range active {
		cc.close(websocket.StatusGoingAway, "engine shutting down")
	}
	if s.httpSrv != nil {
		if err := s.httpSrv.Shutdown(ctx); err != nil {
			return err
		}
		select {
		case <-serveDone:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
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
	// A revoked device's shells on this host end with its access, not at the idle timeout.
	// After its connections: the client learns the connection ended, which is how a
	// terminal it had there ends for it.
	s.eng.CloseOwnerTerminals(clientID)
}

func (s *Server) broadcastHostEvent(ev protocol.SessionEvent) {
	raw, err := json.Marshal(ev)
	if err != nil {
		return
	}
	msg := protocol.RPCMessage{
		JSONRPC: protocol.JSONRPCVersion,
		Method:  protocol.MethodSessionEvent,
		Params:  raw,
	}
	s.mu.Lock()
	targets := make([]*clientConn, 0, len(s.conns))
	for cc := range s.conns {
		targets = append(targets, cc)
	}
	s.mu.Unlock()
	// Lifecycle events also travel on every subscription of their session, in sequence
	// order. A connection whose subscription carries the event is skipped: the direct copy can
	// overtake the subscription's backlog and the client reads the gap as lost events.
	lifecycle := protocol.IsLifecycleEvent(ev.Kind)
	for _, cc := range targets {
		if lifecycle && cc.subscriptionCarries(ev.SessionID, ev.Seq) {
			continue
		}
		cc.enqueue(msg)
	}
}

// broadcastCredentialsChanged tells loopback admins to reload the device list; paired devices
// never learn about each other.
func (s *Server) broadcastCredentialsChanged() {
	raw, err := json.Marshal(protocol.SessionEvent{Kind: protocol.EventCredentialsChanged})
	if err != nil {
		return
	}
	msg := protocol.RPCMessage{JSONRPC: protocol.JSONRPCVersion, Method: protocol.MethodSessionEvent, Params: raw}
	s.mu.Lock()
	var targets []*clientConn
	for cc := range s.conns {
		if cc.isAdmin {
			targets = append(targets, cc)
		}
	}
	s.mu.Unlock()
	for _, cc := range targets {
		cc.enqueue(msg)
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
	remoteIP := remoteHostIP(r.RemoteAddr)
	if !s.authLimiter.Allow(remoteIP) {
		http.Error(w, "too many authentication failures", http.StatusTooManyRequests)
		return
	}
	authHeader := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if !strings.HasPrefix(authHeader, prefix) {
		s.authLimiter.RecordFailure(remoteIP)
		http.Error(w, "missing bearer token", http.StatusUnauthorized)
		return
	}
	clientID, isAdmin, ok := s.tokens.VerifyForListener(strings.TrimSpace(strings.TrimPrefix(authHeader, prefix)), s.loopbackOnly)
	if !ok {
		s.authLimiter.RecordFailure(remoteIP)
		http.Error(w, "invalid bearer token", http.StatusUnauthorized)
		return
	}
	s.authLimiter.Reset(remoteIP)

	// Atomically check closing state and reserve a connection slot before upgrading.
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		http.Error(w, "engine shutting down", http.StatusServiceUnavailable)
		return
	}
	if s.activeConns >= s.maxConns {
		s.mu.Unlock()
		http.Error(w, "connection limit reached", http.StatusServiceUnavailable)
		return
	}
	s.activeConns++
	s.mu.Unlock()

	slotReleased := false
	releaseSlot := func() {
		if slotReleased {
			return
		}
		slotReleased = true
		s.mu.Lock()
		s.activeConns--
		s.mu.Unlock()
	}
	defer releaseSlot()

	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		// Origin was explicitly rejected above.
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	ws.SetReadLimit(rpcclient.MaxTurnFrameBytes)

	connCtx, connCancel := context.WithCancel(context.Background())
	cc := &clientConn{
		srv:         s,
		clientID:    clientID,
		isAdmin:     isAdmin,
		ws:          ws,
		ctx:         connCtx,
		cancel:      connCancel,
		sendCh:      make(chan []byte, ClientSendQueueSize),
		termCh:      make(chan []byte, ClientTerminalQueueSize),
		subs:        make(map[string]*engine.Subscription),
		subscribing: make(map[uint64]pendingSubscribe),
	}

	// Re-verify closing state and token revocation under s.mu before registering cc so a
	// revoke/shutdown racing with websocket.Accept can never miss this connection.
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		connCancel()
		_ = ws.Close(websocket.StatusGoingAway, "engine shutting down")
		return
	}
	if !s.tokens.IsActive(clientID) {
		s.mu.Unlock()
		connCancel()
		_ = ws.Close(websocket.StatusPolicyViolation, "token revoked")
		return
	}
	s.conns[cc] = struct{}{}
	s.mu.Unlock()
	// Presence tracks paired devices; the local admin's own connections are not devices.
	detach := func() {}
	if !isAdmin {
		detach = s.tokens.Attach(clientID)
	}

	defer func() {
		cc.cleanup()
		s.mu.Lock()
		delete(s.conns, cc)
		s.mu.Unlock()
		detach()
	}()

	cc.asyncPool = newAsyncPool(connCtx, maxAsyncRPCsPerConn, maxAsyncRPCQueuePerConn)
	go cc.writeLoop()
	go cc.pingLoop()
	cc.readLoop()
}

const (
	maxAsyncRPCsPerConn     = 8
	maxAsyncRPCQueuePerConn = 32
)

// asyncPool runs blocking RPC handlers on a fixed per-connection worker pool fed by a
// bounded non-blocking queue. readLoop submits work without waiting so Pong frames,
// terminal input, and turn cancellation never stall behind slow probes or disk I/O.
type asyncPool struct {
	ctx   context.Context
	queue chan func()
	wg    sync.WaitGroup
}

func newAsyncPool(ctx context.Context, workers, queueSize int) *asyncPool {
	p := &asyncPool{
		ctx:   ctx,
		queue: make(chan func(), queueSize),
	}
	p.wg.Add(workers)
	for range workers {
		go p.worker()
	}
	return p
}

func (p *asyncPool) worker() {
	defer p.wg.Done()
	for {
		select {
		case <-p.ctx.Done():
			return
		case fn := <-p.queue:
			if p.ctx.Err() != nil {
				return
			}
			fn()
		}
	}
}

// submit enqueues fn without blocking and reports whether it was accepted.
func (p *asyncPool) submit(fn func()) bool {
	if p.ctx.Err() != nil {
		return false
	}
	select {
	case p.queue <- fn:
		return true
	default:
		return false
	}
}

type pendingSubscribe struct {
	sessionID string
	afterSeq  int64
}

type clientConn struct {
	srv       *Server
	clientID  string
	isAdmin   bool
	ws        *websocket.Conn
	ctx       context.Context
	cancel    context.CancelFunc
	sendCh    chan []byte // RPC results and session events
	termCh    chan []byte // terminal notifications, flow controlled on their own
	asyncPool *asyncPool

	subMu       sync.Mutex
	subClosed   bool
	nextSubSeq  uint64
	subs        map[string]*engine.Subscription
	subscribing map[uint64]pendingSubscribe // in-flight session.subscribe requests

	completeMu     sync.Mutex
	completeSeq    uint64
	completeCancel context.CancelFunc

	closeOnce sync.Once
}

func (c *clientConn) beginAtCompletion() (context.Context, func()) {
	c.completeMu.Lock()
	if c.completeCancel != nil {
		c.completeCancel()
	}
	c.completeSeq++
	seq := c.completeSeq
	reqCtx, cancel := context.WithCancel(c.ctx)
	c.completeCancel = cancel
	c.completeMu.Unlock()
	return reqCtx, func() {
		cancel()
		c.completeMu.Lock()
		if c.completeSeq == seq {
			c.completeCancel = nil
		}
		c.completeMu.Unlock()
	}
}

func (c *clientConn) sendAtCompletionError(id json.RawMessage, reqCtx context.Context, err error) {
	if errors.Is(err, context.Canceled) && reqCtx.Err() != nil {
		c.sendError(id, protocol.ErrCodeRequestSuperseded, "request superseded")
		return
	}
	c.sendMappedError(id, err)
}

func (c *clientConn) runAsync(reqID json.RawMessage, fn func()) bool {
	if !c.asyncPool.submit(fn) {
		if c.ctx.Err() == nil {
			c.sendError(reqID, protocol.ErrCodeInternal, "too many concurrent requests on this connection")
		}
		return false
	}
	return true
}

func (c *clientConn) close(code websocket.StatusCode, reason string) {
	c.closeOnce.Do(func() {
		c.cancel()
		_ = c.ws.Close(code, reason)
	})
}

func (c *clientConn) cleanup() {
	c.cancel()
	c.completeMu.Lock()
	if c.completeCancel != nil {
		c.completeCancel()
		c.completeCancel = nil
	}
	c.completeMu.Unlock()
	c.subMu.Lock()
	c.subClosed = true
	for _, sub := range c.subs {
		sub.Close()
	}
	c.subs = make(map[string]*engine.Subscription)
	c.subMu.Unlock()
	_ = c.ws.Close(websocket.StatusNormalClosure, "")
}

// subscriptionCarries reports whether a subscription of this connection delivers the event
// itself, so a direct copy could only overtake the subscription's backlog. A subscription
// carries the events above its cursor only. An event at or below the cursor is already part of
// the client's snapshot, which omits failure details, so it must still be sent directly.
func (c *clientConn) subscriptionCarries(sessionID string, seq int64) bool {
	c.subMu.Lock()
	defer c.subMu.Unlock()
	// A session being subscribed to counts as well: the Engine registers the subscription's live
	// queue before replaying, so from that point on the subscription carries every event and a
	// direct copy could only overtake the replay.
	for _, p := range c.subscribing {
		if p.sessionID == sessionID && seq > p.afterSeq {
			return true
		}
	}
	for _, sub := range c.subs {
		if sub.SessionID == sessionID && seq > sub.AfterSeq {
			return true
		}
	}
	return false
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

// sendWait queues a message however long the connection's write side takes, for a stream
// whose producer is flow controlled by this wait rather than evicted: terminal output. It
// has a queue of its own, so waiting here never fills the one the control plane is evicted
// from, and a terminal's backlog holds up that terminal alone.
func (c *clientConn) sendWait(msg protocol.RPCMessage) {
	b, err := json.Marshal(msg)
	if err != nil {
		return
	}
	select {
	case c.termCh <- b:
	case <-c.ctx.Done():
	}
}

// terminalSink delivers a terminal's notifications to one connection over its terminal queue.
// Output waits for room instead of having the connection closed as a slow consumer: a shell's
// output backs up in its tty until the network catches up, as in any terminal, while the
// connection's subscriptions, results and other terminals go on.
type terminalSink struct{ cc *clientConn }

func (s terminalSink) TerminalOutput(out protocol.TerminalOutput) {
	s.cc.notifyTerminal(protocol.MethodTerminalOutput, out)
}

func (s terminalSink) TerminalExited(ev protocol.TerminalExited) {
	s.cc.notifyTerminal(protocol.MethodTerminalExited, ev)
}

func (c *clientConn) notifyTerminal(method string, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		return
	}
	c.sendWait(protocol.RPCMessage{JSONRPC: protocol.JSONRPCVersion, Method: method, Params: raw})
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

// writeLoop writes what the connection queues, the control plane first when both have
// something: a result or a session event never waits behind a terminal's output, while a
// terminal's own notifications keep their order on the one queue they share.
func (c *clientConn) writeLoop() {
	for {
		var data []byte
		select {
		case <-c.ctx.Done():
			return
		case data = <-c.sendCh:
		default:
			select {
			case <-c.ctx.Done():
				return
			case data = <-c.sendCh:
			case data = <-c.termCh:
			}
		}
		writeCtx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
		err := c.ws.Write(writeCtx, websocket.MessageText, data)
		cancel()
		if err != nil {
			c.close(websocket.StatusInternalError, "write failed")
			return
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
		if len(data) > MaxFrameBytes && ((req.Method != protocol.MethodTurnStart && req.Method != protocol.MethodTurnSteer) || len(data)-len(req.Params) > MaxFrameBytes) {
			c.sendError(json.RawMessage("null"), protocol.ErrCodeInvalidRequest, "request exceeds transport limit")
			continue
		}
		if req.JSONRPC != protocol.JSONRPCVersion || req.Method == "" {
			if len(req.ID) > 0 {
				c.sendError(req.ID, protocol.ErrCodeInvalidRequest, "invalid JSON-RPC 2.0 request")
			}
			continue
		}
		c.dispatch(req, len(data))
	}
}

func (c *clientConn) dispatch(req protocol.RPCMessage, frameBytes int) {
	if !c.srv.tokens.IsActive(c.clientID) {
		c.close(websocket.StatusPolicyViolation, "token revoked")
		return
	}
	switch req.Method {
	case protocol.MethodSystemHello:
		var p protocol.HelloParams
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &p); err != nil {
				c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid hello params")
				return
			}
		}
		if p.ProtocolMajor != protocol.ProtocolMajor || p.ProtocolMinor != protocol.ProtocolMinor {
			c.sendError(req.ID, protocol.ErrCodeVersionMismatch,
				fmt.Sprintf("unsupported protocol %d.%d (engine supports %d.%d)", p.ProtocolMajor, p.ProtocolMinor, protocol.ProtocolMajor, protocol.ProtocolMinor))
			return
		}
		c.sendResult(req.ID, c.srv.eng.Hello())

	case protocol.MethodSystemShutdown:
		if !c.srv.loopbackOnly || !c.isAdmin || c.srv.onShutdown == nil {
			c.sendError(req.ID, protocol.ErrCodeUnauthorized, "shutdown requires local loopback admin credentials")
			return
		}
		c.sendResult(req.ID, map[string]bool{"ok": true})
		go func() {
			// Give writeLoop a brief moment to flush the RPC response before tearing down listener.
			time.Sleep(30 * time.Millisecond)
			c.srv.onShutdown()
		}()

	case protocol.MethodRemoteAccessStatus:
		if !c.srv.loopbackOnly || !c.isAdmin {
			c.sendError(req.ID, protocol.ErrCodeUnauthorized, "remote access management requires local loopback admin credentials")
			return
		}
		var st protocol.RemoteAccessStatus
		if c.srv.remoteStatus != nil {
			st = c.srv.remoteStatus()
		}
		c.sendResult(req.ID, st)

	case protocol.MethodRemoteAccessSet:
		if !c.srv.loopbackOnly || !c.isAdmin {
			c.sendError(req.ID, protocol.ErrCodeUnauthorized, "remote access management requires local loopback admin credentials")
			return
		}
		if c.srv.setRemoteAccess == nil {
			c.sendError(req.ID, protocol.ErrCodeInternal, "runtime remote access toggle unavailable")
			return
		}
		var p protocol.RemoteAccessSetParams
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &p); err != nil {
				c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid system.remote.set params")
				return
			}
		}
		st, err := c.srv.setRemoteAccess(c.ctx, p.Enabled, p.ListenAddr)
		if err != nil {
			c.sendMappedError(req.ID, err)
			return
		}
		c.sendResult(req.ID, st)

	case protocol.MethodAuthTokenCreate:
		if !c.srv.loopbackOnly || !c.isAdmin {
			c.sendError(req.ID, protocol.ErrCodeUnauthorized, "token management requires local loopback admin credentials")
			return
		}
		var p protocol.TokenCreateParams
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &p); err != nil {
				c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid auth.token.create params")
				return
			}
		}
		cred, plaintext, err := c.srv.tokens.CreatePersisted(c.srv.eng.Store(), p.Label)
		if err != nil {
			c.sendMappedError(req.ID, err)
			return
		}
		c.sendResult(req.ID, protocol.TokenCreateResult{
			Credential: cred,
			Token:      plaintext,
		})

	case protocol.MethodAuthTokenList:
		if !c.srv.loopbackOnly || !c.isAdmin {
			c.sendError(req.ID, protocol.ErrCodeUnauthorized, "token management requires local loopback admin credentials")
			return
		}
		creds, err := c.srv.eng.Store().ListCredentials()
		if err != nil {
			c.sendMappedError(req.ID, err)
			return
		}
		for i := range creds {
			creds[i].Online = c.srv.tokens.Online(creds[i].ID)
		}
		c.sendResult(req.ID, protocol.TokenListResult{Credentials: creds})

	case protocol.MethodAuthTokenRevoke:
		if !c.srv.loopbackOnly || !c.isAdmin {
			c.sendError(req.ID, protocol.ErrCodeUnauthorized, "token management requires local loopback admin credentials")
			return
		}
		var p protocol.TokenRevokeParams
		if err := json.Unmarshal(req.Params, &p); err != nil || strings.TrimSpace(p.CredentialID) == "" {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid auth.token.revoke params")
			return
		}
		if err := c.srv.tokens.RevokePersisted(c.srv.eng.Store(), p.CredentialID); err != nil {
			c.sendMappedError(req.ID, err)
			return
		}
		c.sendResult(req.ID, map[string]bool{"revoked": true})

	case protocol.MethodAuthCredentialTerminalSet:
		if !c.srv.loopbackOnly || !c.isAdmin {
			c.sendError(req.ID, protocol.ErrCodeUnauthorized, "device management requires local loopback admin credentials")
			return
		}
		var p protocol.CredentialTerminalSetParams
		if err := json.Unmarshal(req.Params, &p); err != nil || strings.TrimSpace(p.CredentialID) == "" {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid auth.credential.terminal.set params")
			return
		}
		cred, err := c.srv.tokens.SetTerminalEnabledPersisted(c.srv.eng.Store(), p.CredentialID, p.Enabled)
		if err != nil {
			c.sendMappedError(req.ID, err)
			return
		}
		cred.Online = c.srv.tokens.Online(cred.ID)
		c.sendResult(req.ID, cred)

	case protocol.MethodTerminalOpen:
		var p protocol.TerminalOpenParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid terminal.open params")
			return
		}
		if !c.srv.tokens.TerminalEnabled(c.clientID) {
			c.sendError(req.ID, protocol.ErrCodeUnauthorized, "this device is not allowed to open terminals")
			return
		}
		reqID := req.ID
		params := p
		c.runAsync(reqID, func() {
			var res protocol.TerminalOpenResult
			var err error
			if params.TerminalID != "" {
				res, err = c.srv.eng.AttachTerminal(params.TerminalID, c.clientID, terminalSink{c}, c.ctx.Done())
			} else {
				res, err = c.srv.eng.OpenTerminal(engine.TerminalOpenRequest{
					Owner:     c.clientID,
					SessionID: params.SessionID,
					CWD:       params.CWD,
					Cols:      params.Cols,
					Rows:      params.Rows,
					Sink:      terminalSink{c},
					Done:      c.ctx.Done(),
				})
			}
			if err != nil {
				c.sendMappedError(reqID, err)
				return
			}
			c.sendResult(reqID, res)
		})

	case protocol.MethodTerminalInput:
		var p protocol.TerminalInputParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid terminal.input params")
			return
		}
		if err := c.srv.eng.WriteTerminal(p.TerminalID, c.clientID, p.Data); err != nil {
			c.sendMappedError(req.ID, err)
			return
		}
		c.sendResult(req.ID, map[string]bool{"ok": true})

	case protocol.MethodTerminalResize:
		var p protocol.TerminalResizeParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid terminal.resize params")
			return
		}
		if err := c.srv.eng.ResizeTerminal(p.TerminalID, c.clientID, p.Cols, p.Rows); err != nil {
			c.sendMappedError(req.ID, err)
			return
		}
		c.sendResult(req.ID, map[string]bool{"ok": true})

	case protocol.MethodTerminalClose:
		var p protocol.TerminalCloseParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid terminal.close params")
			return
		}
		// The close waits for the shell to end, up to the kill grace for one that ignores
		// the hangup; it is not what the connection's other requests wait behind.
		c.runAsync(req.ID, func() {
			if err := c.srv.eng.CloseTerminal(p.TerminalID, c.clientID); err != nil {
				c.sendMappedError(req.ID, err)
				return
			}
			c.sendResult(req.ID, map[string]bool{"ok": true})
		})

	case protocol.MethodWorktreeCleanupGet:
		cfg, err := c.srv.eng.WorktreeCleanupSettings()
		if err != nil {
			c.sendMappedError(req.ID, err)
			return
		}
		c.sendResult(req.ID, cfg)

	case protocol.MethodWorktreeCleanupSet:
		var p protocol.WorktreeCleanupSettings
		if err := json.Unmarshal(req.Params, &p); err != nil {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid system.worktree_cleanup.set params")
			return
		}
		cfg, err := c.srv.eng.SetWorktreeCleanupSettings(p)
		if err != nil {
			c.sendMappedError(req.ID, err)
			return
		}
		c.sendResult(req.ID, cfg)

	case protocol.MethodWorktreeCleanupRun:
		reqID := req.ID
		c.runAsync(reqID, func() {
			res, err := c.srv.eng.RunWorktreeCleanup(c.ctx)
			if err != nil {
				c.sendMappedError(reqID, err)
				return
			}
			c.sendResult(reqID, res)
		})

	case protocol.MethodWorkspaceWorktreeSettingsGet:
		var p protocol.WorkspaceWorktreeSettingsGetParams
		if err := json.Unmarshal(req.Params, &p); err != nil || strings.TrimSpace(p.WorkspaceID) == "" {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid workspace.worktree_settings.get params")
			return
		}
		reqID := req.ID
		wsID := p.WorkspaceID
		c.runAsync(reqID, func() {
			res, err := c.srv.eng.WorkspaceWorktreeSettings(wsID)
			if err != nil {
				c.sendMappedError(reqID, err)
				return
			}
			c.sendResult(reqID, res)
		})

	case protocol.MethodWorkspaceWorktreeSettingsSet:
		var p protocol.WorkspaceWorktreeSettingsSetParams
		if err := json.Unmarshal(req.Params, &p); err != nil || strings.TrimSpace(p.WorkspaceID) == "" {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid workspace.worktree_settings.set params")
			return
		}
		reqID := req.ID
		params := p
		c.runAsync(reqID, func() {
			res, err := c.srv.eng.SetWorkspaceWorktreeSettings(params)
			if err != nil {
				c.sendMappedError(reqID, err)
				return
			}
			c.sendResult(reqID, res)
		})

	case protocol.MethodWorktreeSetupRetry:
		var p protocol.WorktreeSetupActionParams
		if err := json.Unmarshal(req.Params, &p); err != nil || strings.TrimSpace(p.SessionID) == "" {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid session.worktree_setup.retry params")
			return
		}
		reqID := req.ID
		sessID := p.SessionID
		c.runAsync(reqID, func() {
			res, err := c.srv.eng.RetryWorktreeSetup(sessID)
			if err != nil {
				c.sendMappedError(reqID, err)
				return
			}
			c.sendResult(reqID, res)
		})

	case protocol.MethodWorktreeSetupSkip:
		var p protocol.WorktreeSetupActionParams
		if err := json.Unmarshal(req.Params, &p); err != nil || strings.TrimSpace(p.SessionID) == "" {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid session.worktree_setup.skip params")
			return
		}
		reqID := req.ID
		sessID := p.SessionID
		c.runAsync(reqID, func() {
			res, err := c.srv.eng.SkipWorktreeSetup(sessID)
			if err != nil {
				c.sendMappedError(reqID, err)
				return
			}
			c.sendResult(reqID, res)
		})

	case protocol.MethodWorkspaceFolders:
		var q *protocol.FolderQuery
		if json.Unmarshal(req.Params, &q) != nil || q == nil || len(q.After) > 4096 {
			c.sendMappedError(req.ID, storage.ErrInvalidInput)
			return
		}
		id := req.ID
		c.runAsync(id, func() {
			page, err := projectdir.List(c.ctx, *q)
			if err != nil {
				c.sendError(id, protocol.ErrCodeInvalidParams, "cannot read folder")
				return
			}
			c.sendResult(id, page)
		})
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

	case protocol.MethodWorkspaceUpdate:
		var p protocol.WorkspaceUpdateParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid workspace.update params")
			return
		}
		ws, err := c.srv.eng.UpdateWorkspace(p)
		if err != nil {
			c.sendMappedError(req.ID, err)
			return
		}
		c.sendResult(req.ID, ws)

	case protocol.MethodProjectTrustCheck:
		var p protocol.ProjectTrustCheckParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid project.trust_check params")
			return
		}
		st, err := c.srv.eng.ProjectTrustCheck(p)
		if err != nil {
			c.sendMappedError(req.ID, err)
			return
		}
		c.sendResult(req.ID, st)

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

	case protocol.MethodProviderList:
		var p protocol.ProviderListParams
		if len(req.Params) > 0 {
			_ = json.Unmarshal(req.Params, &p)
		}
		reqID := req.ID
		refresh := p.Refresh
		c.runAsync(reqID, func() {
			var providers []protocol.Capabilities
			if refresh {
				providers = c.srv.eng.RefreshProviders()
			} else {
				providers = c.srv.eng.ListProviders()
			}
			c.sendResult(reqID, protocol.ProviderListResult{
				Providers: providers,
			})
		})

	case protocol.MethodProviderConfigure:
		if !c.srv.loopbackOnly || !c.isAdmin {
			c.sendError(req.ID, protocol.ErrCodeUnauthorized, "provider configuration requires local loopback admin credentials")
			return
		}
		var p protocol.ProviderConfigureParams
		if err := json.Unmarshal(req.Params, &p); err != nil || strings.TrimSpace(string(p.Provider)) == "" {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid provider.configure params")
			return
		}
		reqID := req.ID
		params := p
		c.runAsync(reqID, func() {
			cap, err := c.srv.eng.ConfigureProvider(params)
			if err != nil {
				c.sendMappedError(reqID, err)
				return
			}
			c.sendResult(reqID, cap)
		})

	case protocol.MethodProviderInstall:
		if !c.srv.loopbackOnly || !c.isAdmin {
			c.sendError(req.ID, protocol.ErrCodeUnauthorized, "provider installation requires local loopback admin credentials")
			return
		}
		var p protocol.ProviderInstallParams
		if err := json.Unmarshal(req.Params, &p); err != nil || strings.TrimSpace(string(p.Provider)) == "" {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid provider.install params")
			return
		}
		// Run long-running package installation asynchronously so this RPC connection stays responsive.
		reqID := req.ID
		prov := p.Provider
		go func() {
			cap, err := c.srv.eng.InstallProvider(c.ctx, prov)
			if err != nil {
				c.sendMappedError(reqID, err)
				return
			}
			c.sendResult(reqID, cap)
		}()

	case protocol.MethodOrganizationRead:
		var receipt protocol.ReadReceipt
		if json.Unmarshal(req.Params, &receipt) != nil {
			c.sendMappedError(req.ID, storage.ErrInvalidInput)
			return
		}
		id := req.ID
		c.runAsync(id, func() {
			result, err := c.srv.eng.MarkRead(receipt)
			if err != nil {
				c.sendMappedError(id, err)
				return
			}
			c.sendResult(id, result.Revision)
		})
	case protocol.MethodOrganizationGet, protocol.MethodOrganizationSet:
		var o protocol.Organization
		write := req.Method == protocol.MethodOrganizationSet
		if write && (len(req.Params) > 1<<20 || json.Unmarshal(req.Params, &o) != nil || string(req.Params) == "null") {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid organization")
			return
		}
		id := req.ID
		c.runAsync(id, func() {
			var err error
			if write {
				o, err = c.srv.eng.SetOrganization(o)
			} else {
				o, err = c.srv.eng.Organization()
			}
			if err != nil {
				c.sendMappedError(id, err)
				return
			}
			c.sendResult(id, o)
		})
	case protocol.MethodAttachmentRead:
		var p protocol.AttachmentReadParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid attachment.read params")
			return
		}
		reqID := req.ID
		c.runAsync(reqID, func() {
			chunk, err := c.srv.eng.Store().ReadAttachment(p)
			if err != nil {
				c.sendMappedError(reqID, err)
				return
			}
			c.sendResult(reqID, chunk)
		})

	case protocol.MethodComposerComplete:
		var p protocol.CompletionParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid completion params")
			return
		}
		reqID := req.ID
		if p.Trigger == "@" || p.Trigger == "#" {
			reqCtx, finish := c.beginAtCompletion()
			if !c.runAsync(reqID, func() {
				defer finish()
				if reqCtx.Err() != nil {
					c.sendAtCompletionError(reqID, reqCtx, reqCtx.Err())
					return
				}
				list, err := c.srv.eng.Complete(reqCtx, p)
				if err != nil {
					c.sendAtCompletionError(reqID, reqCtx, err)
					return
				}
				c.sendResult(reqID, list)
			}) {
				finish()
			}
			return
		}
		c.runAsync(reqID, func() {
			list, err := c.srv.eng.Complete(c.ctx, p)
			if err != nil {
				c.sendMappedError(reqID, err)
				return
			}
			c.sendResult(reqID, list)
		})
	case protocol.MethodRepository:
		var p protocol.RepositoryRequest
		if json.Unmarshal(req.Params, &p) != nil || p.WorkspaceID == "" {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid repository params")
			return
		}
		reqID := req.ID
		c.runAsync(reqID, func() {
			r, err := c.srv.eng.Repository(c.ctx, p)
			if err != nil {
				c.sendMappedError(reqID, err)
				return
			}
			c.sendResult(reqID, r)
		})
	case protocol.MethodWorkspaceWorktrees:
		var p struct {
			WorkspaceID string `json:"workspace_id"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil || p.WorkspaceID == "" {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid workspace.worktrees params")
			return
		}
		// Run Git worktree/branch queries asynchronously so readLoop keeps processing Pongs and sibling RPCs.
		reqID := req.ID
		wsID := p.WorkspaceID
		c.runAsync(reqID, func() {
			list, err := c.srv.eng.Worktrees(c.ctx, wsID)
			if err != nil {
				c.sendMappedError(reqID, err)
				return
			}
			c.sendResult(reqID, list)
		})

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
		// Run session creation asynchronously because NewWorktree invokes git worktree add.
		reqID := req.ID
		params := p
		c.runAsync(reqID, func() {
			sess, err := c.srv.eng.CreateSession(params)
			if err != nil {
				c.sendMappedError(reqID, err)
				return
			}
			c.sendResult(reqID, sess)
		})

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

	case protocol.MethodSessionRegenerateTitle:
		var p protocol.SessionRegenerateTitleParams
		if err := json.Unmarshal(req.Params, &p); err != nil || strings.TrimSpace(p.SessionID) == "" {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid session.regenerate_title params")
			return
		}
		reqID := req.ID
		sessionID := p.SessionID
		c.runAsync(reqID, func() {
			res, err := c.srv.eng.RegenerateSessionTitle(c.ctx, sessionID)
			if err != nil {
				c.sendMappedError(reqID, err)
				return
			}
			c.sendResult(reqID, res)
		})

	case protocol.MethodSessionDelete:
		var p protocol.SessionDeleteParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid session.delete params")
			return
		}
		// Run asynchronously because session deletion may remove a Git worktree.
		reqID := req.ID
		params := p
		c.runAsync(reqID, func() {
			result, err := c.srv.eng.DeleteSessionTree(params.SessionID, params.WorktreePath, params.Worktree)
			if err != nil {
				c.sendMappedError(reqID, err)
				return
			}
			c.sendResult(reqID, result)
		})

	case protocol.MethodSessionDelegate:
		var p protocol.DelegateParams
		if err := json.Unmarshal(req.Params, &p); err != nil || p.ParentSessionID == "" || strings.TrimSpace(p.Task) == "" {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid session.delegate params")
			return
		}
		// Run delegation asynchronously because it may probe provider capabilities and create a Git worktree.
		reqID := req.ID
		params := p
		c.runAsync(reqID, func() {
			sess, err := c.srv.eng.Delegate(c.ctx, c.clientID, params)
			if err != nil {
				c.sendMappedError(reqID, err)
				return
			}
			c.sendResult(reqID, sess)
		})

	case protocol.FeatureRewind:
		var p protocol.RewindRequest
		if json.Unmarshal(req.Params, &p) != nil || p.SessionID == "" || p.TurnID == "" {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid rewind request")
			return
		}
		result, err := c.srv.eng.Rewind(c.ctx, p)
		if err != nil {
			c.sendMappedError(req.ID, err)
			return
		}
		c.sendResult(req.ID, result)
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
		// Only encoded file bodies may consume the additional frame budget.
		metadataBytes := frameBytes
		for _, f := range p.Input.Attachments {
			metadataBytes -= base64.StdEncoding.EncodedLen(len(f.Data))
		}
		if metadataBytes > MaxFrameBytes {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "turn metadata exceeds transport limit")
			return
		}
		reqID := req.ID
		params := p
		c.runAsync(reqID, func() {
			res, err := c.srv.eng.StartTurn(c.ctx, c.clientID, params)
			if err != nil {
				c.sendMappedError(reqID, err)
				return
			}
			c.sendResult(reqID, res)
		})

	case protocol.MethodTurnSteer:
		var p protocol.TurnSteerParams
		if err := json.Unmarshal(req.Params, &p); err != nil || p.SessionID == "" {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid turn.steer params")
			return
		}
		metadataBytes := frameBytes
		for _, f := range p.Input.Attachments {
			metadataBytes -= base64.StdEncoding.EncodedLen(len(f.Data))
		}
		if metadataBytes > MaxFrameBytes {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "turn metadata exceeds transport limit")
			return
		}
		reqID := req.ID
		params := p
		c.runAsync(reqID, func() {
			res, err := c.srv.eng.SteerTurn(c.ctx, c.clientID, params)
			if err != nil {
				c.sendMappedError(reqID, err)
				return
			}
			c.sendResult(reqID, res)
		})

	case protocol.MethodTurnDismissInterrupted:
		var p protocol.TurnDismissInterruptedParams
		if err := json.Unmarshal(req.Params, &p); err != nil || p.SessionID == "" {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid turn.dismiss_interrupted params")
			return
		}
		if err := c.srv.eng.DismissInterruptedNotice(c.ctx, p.SessionID, p.ItemID); err != nil {
			c.sendMappedError(req.ID, err)
			return
		}
		c.sendResult(req.ID, struct{}{})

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

	case protocol.MethodQuestionRespond:
		var p protocol.QuestionResponse
		if json.Unmarshal(req.Params, &p) != nil || p.ID == "" || p.SessionID == "" {
			c.sendError(req.ID, protocol.ErrCodeInvalidParams, "invalid question response")
			return
		}
		q, err := c.srv.eng.RespondQuestion(c.clientID, p)
		if err != nil {
			c.sendMappedError(req.ID, err)
			return
		}
		c.sendResult(req.ID, q)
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
		reqID := req.ID
		params := p
		c.runAsync(reqID, func() {
			c.subMu.Lock()
			if c.subClosed {
				c.subMu.Unlock()
				return
			}
			tooMany := len(c.subs)+len(c.subscribing) >= MaxSubscriptionsPerConn
			var token uint64
			if !tooMany {
				c.nextSubSeq++
				token = c.nextSubSeq
				c.subscribing[token] = pendingSubscribe{sessionID: params.SessionID, afterSeq: params.AfterSeq}
			}
			c.subMu.Unlock()
			if tooMany {
				c.sendError(reqID, protocol.ErrCodeInvalidRequest, "too many active subscriptions on connection")
				return
			}
			sub, err := c.srv.eng.Subscribe(params.SessionID, params.AfterSeq)
			if c.srv.subscribeRegistered != nil {
				c.srv.subscribeRegistered()
			}
			// Hand over from subscribing to subscribed under one lock, so a lifecycle broadcast never
			// finds the connection in neither state.
			c.subMu.Lock()
			delete(c.subscribing, token)
			closed := c.subClosed
			if err == nil && !closed {
				c.subs[sub.ID] = sub
			}
			c.subMu.Unlock()
			if err != nil {
				c.sendMappedError(reqID, err)
				return
			}
			if closed {
				sub.Close()
				return
			}

			c.sendResult(reqID, protocol.SessionSubscribeResult{
				SubscriptionID: sub.ID,
				SessionID:      params.SessionID,
				StartAfterSeq:  params.AfterSeq,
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
		})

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
	case errors.Is(err, storage.ErrNotFound), errors.Is(err, engine.ErrNoActiveTurn), errors.Is(err, engine.ErrWorkspaceRemoved), errors.Is(err, engine.ErrTerminalNotFound):
		c.sendError(id, protocol.ErrCodeNotFound, err.Error())
	case errors.Is(err, engine.ErrTerminalBusy):
		c.sendError(id, protocol.ErrCodeTerminalBusy, err.Error())
	case errors.Is(err, engine.ErrTerminalLimit):
		c.sendError(id, protocol.ErrCodeTerminalLimit, err.Error())
	case errors.Is(err, engine.ErrTerminalInput):
		c.sendError(id, protocol.ErrCodeTerminalInput, err.Error())
	case errors.Is(err, storage.ErrSessionBusy):
		c.sendError(id, protocol.ErrCodeSessionBusy, err.Error())
	case errors.Is(err, engine.ErrOrganizationConflict):
		c.sendError(id, protocol.ErrCodeOrganizationConflict, err.Error())
	case errors.Is(err, storage.ErrIdempotencyConflict):
		c.sendError(id, protocol.ErrCodeIdempotencyConflict, err.Error())
	case errors.Is(err, storage.ErrApprovalConflict):
		c.sendError(id, protocol.ErrCodeApprovalConflict, err.Error())
	case errors.Is(err, storage.ErrCursorExpired):
		c.sendError(id, protocol.ErrCodeCursorExpired, err.Error())
	case errors.Is(err, engine.ErrProviderUnavailable):
		c.sendError(id, protocol.ErrCodeProviderUnavailable, err.Error())
	case errors.Is(err, engine.ErrProviderAuth):
		c.sendError(id, protocol.ErrCodeProviderAuth, err.Error())
	case errors.Is(err, engine.ErrEmptyConversation):
		c.sendError(id, protocol.ErrCodeEmptyConversation, err.Error())
	case errors.Is(err, engine.ErrTitleRegenerateFailed):
		c.sendError(id, protocol.ErrCodeTitleRegenerateFailed, err.Error())
	case errors.Is(err, context.DeadlineExceeded):
		c.sendError(id, protocol.ErrCodeTimeout, "operation timed out")
	case errors.Is(err, storage.ErrSessionTreeChanged):
		c.sendError(id, protocol.ErrCodeSessionChanged, "the session tree changed since it was confirmed; confirm again")
	case errors.Is(err, engine.ErrWorktreeNotInTree):
		c.sendError(id, protocol.ErrCodeWorktreeNotInTree, "worktree_path is not a worktree of the deleted session tree")
	case errors.Is(err, engine.ErrSteerUnavailable):
		c.sendError(id, protocol.ErrCodeSteerUnavailable, err.Error())
	case errors.Is(err, engine.ErrFileConflict):
		c.sendError(id, protocol.ErrCodeFileConflict, err.Error())
	case errors.Is(err, engine.ErrPermissionMode), errors.Is(err, engine.ErrSessionLocation), errors.Is(err, engine.ErrSteerUnsupported), errors.Is(err, storage.ErrDelegationPermission), errors.Is(err, storage.ErrInvalidInput), errors.Is(err, protocol.ErrQuestion):
		c.sendError(id, protocol.ErrCodeInvalidParams, err.Error())
	default:
		// Never leak raw OS paths, subprocess stderr, or internal stack traces over RPC.
		c.sendError(id, protocol.ErrCodeInternal, "internal engine error")
	}
}

// IsLoopbackAddr reports whether hostport targets a loopback address (127.0.0.1, ::1, localhost).
func IsLoopbackAddr(hostport string) bool {
	return isLoopbackHost(hostport)
}

func remoteHostIP(remoteAddr string) string {
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil {
		return h
	}
	return remoteAddr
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
