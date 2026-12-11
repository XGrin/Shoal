package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/rpcclient"
	"github.com/google/uuid"
)

const (
	defaultPageSize       = 100
	defaultRPCTimeout     = 10 * time.Second
	defaultDeltaCoalesce  = 20 * time.Millisecond
	maxBackgroundSubs     = 8
	maxReconnectAttempts  = 6
	reconnectInitialDelay = 250 * time.Millisecond
	reconnectMaxDelay     = 8 * time.Second
)

// HostConfig registers a local or remote Shoal Engine target with EngineClient.
type HostConfig struct {
	ID   string
	Name string
	Kind HostKind
	// Static endpoint fields (used when ResolveEndpoint is nil).
	URL   string
	Token string
	// ResolveEndpoint dynamically locates or launches the target Engine (e.g. localengine.EnsureRunning).
	// Invoked on initial connect and reconnect so ephemeral loopback ports are re-discovered safely.
	ResolveEndpoint func(ctx context.Context) (wsURL string, token string, err error)
}

// EngineClientOptions tunes pagination, timeouts, and delta coalescing on EngineClient.
type EngineClientOptions struct {
	PageSize      int
	RPCTimeout    time.Duration
	DeltaCoalesce time.Duration
	ClientName    string
	ClientVersion string
}

type sessionCache struct {
	session          Session
	items            []*Item
	itemByID         map[string]*Item
	loaded           bool
	lastAppliedSeq   int64
	oldestOrder      int64
	hasMoreBefore    bool
	activeTurnID     string
	pendingApprovals map[string]bool
}

type hostConn struct {
	cfg              HostConfig
	hasCustomName    bool
	host             Host
	expectedEngineID string
	rpc              *rpcclient.Client
	workspaces       map[string]Workspace
	workspaceOrder   []string
	sessions         map[string]*sessionCache
	sessionOrder     []string
	activeSessionID  string
	subs             map[string]string // sessionID -> subscriptionID
	connecting       bool
	reconnecting     bool
}

// EngineClient is the production UI-free Client Core implementation talking to one or
// more shoald Engines over authenticated JSON-RPC 2.0 WebSockets.
type EngineClient struct {
	opts EngineClientOptions

	baseCtx    context.Context
	baseCancel context.CancelFunc

	mu        sync.Mutex
	closed    bool
	hosts     map[string]*hostConn
	hostOrder []string
	subs      map[uint64]func(Event)
	nextSub   uint64

	wg sync.WaitGroup
}

// NewEngineClient constructs a multi-host EngineClient configured with opts.
// Call AddHost / ConnectHost to connect to local or remote Engines.
func NewEngineClient(opts EngineClientOptions) *EngineClient {
	if opts.PageSize <= 0 {
		opts.PageSize = defaultPageSize
	}
	if opts.RPCTimeout <= 0 {
		opts.RPCTimeout = defaultRPCTimeout
	}
	if opts.DeltaCoalesce < 0 {
		opts.DeltaCoalesce = 0
	} else if opts.DeltaCoalesce == 0 {
		opts.DeltaCoalesce = defaultDeltaCoalesce
	}
	if opts.ClientName == "" {
		opts.ClientName = "shoal-client"
	}
	if opts.ClientVersion == "" {
		opts.ClientVersion = "0.1.0"
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &EngineClient{
		opts:       opts,
		baseCtx:    ctx,
		baseCancel: cancel,
		hosts:      make(map[string]*hostConn),
		subs:       make(map[uint64]func(Event)),
	}
}

// Close closes all WebSocket connections and cancels background reconnect loops.
// Closing EngineClient NEVER terminates any local or remote shoald Engine process.
func (c *EngineClient) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.baseCancel()
	var conns []*rpcclient.Client
	for _, hc := range c.hosts {
		if hc.rpc != nil {
			conns = append(conns, hc.rpc)
			hc.rpc = nil
		}
	}
	c.mu.Unlock()

	for _, rpc := range conns {
		_ = rpc.Close()
	}
	c.wg.Wait()
	return nil
}

// AddHost registers a host configuration without blocking on network I/O.
func (c *EngineClient) AddHost(cfg HostConfig) {
	if cfg.ID == "" {
		cfg.ID = "host-" + uuid.NewString()[:8]
	}
	hasCustomName := strings.TrimSpace(cfg.Name) != ""
	if !hasCustomName {
		if cfg.Kind == HostLocal {
			cfg.Name = defaultLocalHostName()
		} else {
			cfg.Name = cfg.ID
		}
	}

	c.mu.Lock()
	if _, exists := c.hosts[cfg.ID]; !exists {
		c.hostOrder = append(c.hostOrder, cfg.ID)
	}
	c.hosts[cfg.ID] = &hostConn{
		cfg:           cfg,
		hasCustomName: hasCustomName,
		host: Host{
			ID:        cfg.ID,
			Name:      cfg.Name,
			Kind:      cfg.Kind,
			Address:   cfg.URL,
			OS:        runtime.GOOS + "/" + runtime.GOARCH,
			ConnState: ConnConnecting,
		},
		workspaces: make(map[string]Workspace),
		sessions:   make(map[string]*sessionCache),
		subs:       make(map[string]string),
	}
	hCopy := cloneHost(c.hosts[cfg.ID].host)
	c.mu.Unlock()

	c.emit(Event{Kind: EventHostChanged, HostID: cfg.ID, Host: &hCopy})
}

// ResetHostIdentity clears the remembered Engine UUID for hostID so an explicit user re-pair
// can accept a recreated Engine identity.
func (c *EngineClient) ResetHostIdentity(hostID string) {
	c.mu.Lock()
	if hc, ok := c.hosts[hostID]; ok {
		hc.expectedEngineID = ""
		if hc.host.ConnState == ConnAuthFailed {
			hc.host.ConnState = ConnOffline
			hc.host.ErrorMessage = ""
		}
	}
	c.mu.Unlock()
}

// ConnectHost resolves the host endpoint, performs authenticated system.hello, loads
// workspaces & sessions, and starts the live event stream for hostID.
// Non-auth connection failures automatically schedule bounded exponential-backoff retries.
func (c *EngineClient) ConnectHost(ctx context.Context, hostID string) error {
	return c.connectHost(ctx, hostID, true)
}

func (c *EngineClient) connectHost(ctx context.Context, hostID string, scheduleRetryOnErr bool) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errors.New("client closed")
	}
	hc, ok := c.hosts[hostID]
	if !ok {
		c.mu.Unlock()
		return ErrHostNotFound
	}
	if hc.connecting {
		c.mu.Unlock()
		return nil
	}
	hc.connecting = true
	cfg := hc.cfg
	oldRPC := hc.rpc
	hc.rpc = nil
	hc.subs = make(map[string]string)
	expectedEngineID := hc.expectedEngineID
	if hc.host.ConnState != ConnReconnecting {
		hc.host.ConnState = ConnConnecting
	}
	hc.host.ErrorMessage = ""
	hConnecting := cloneHost(hc.host)
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		if hc, ok := c.hosts[hostID]; ok {
			hc.connecting = false
		}
		c.mu.Unlock()
	}()

	c.emit(Event{Kind: EventHostChanged, HostID: hostID, Host: &hConnecting})

	if oldRPC != nil {
		_ = oldRPC.Close()
	}

	wsURL, token := cfg.URL, cfg.Token
	if cfg.ResolveEndpoint != nil {
		var err error
		wsURL, token, err = cfg.ResolveEndpoint(ctx)
		if err != nil {
			c.markConnectFailure(hostID, err, scheduleRetryOnErr)
			return err
		}
	}
	if strings.TrimSpace(wsURL) == "" {
		err := errors.New("engine endpoint URL is empty")
		c.markConnectFailure(hostID, err, scheduleRetryOnErr)
		return err
	}

	start := time.Now()
	rpc, err := rpcclient.Dial(ctx, wsURL, token)
	if err != nil {
		c.markConnectFailure(hostID, err, scheduleRetryOnErr)
		return err
	}

	hello, err := rpc.Hello(ctx, protocol.HelloParams{
		ProtocolMajor: protocol.ProtocolMajor,
		ProtocolMinor: protocol.ProtocolMinor,
		ClientName:    c.opts.ClientName,
		ClientVersion: c.opts.ClientVersion,
	})
	if err != nil {
		_ = rpc.Close()
		c.markConnectFailure(hostID, err, scheduleRetryOnErr)
		return err
	}
	if hello.ProtocolMajor != protocol.ProtocolMajor {
		_ = rpc.Close()
		err := fmt.Errorf("protocol major mismatch: engine=%d client=%d", hello.ProtocolMajor, protocol.ProtocolMajor)
		c.markConnectFailure(hostID, err, false)
		return err
	}
	if expectedEngineID != "" && hello.EngineID != "" && expectedEngineID != hello.EngineID {
		_ = rpc.Close()
		err := fmt.Errorf("%w (%s -> %s)", ErrEngineIdentityChanged, expectedEngineID, hello.EngineID)
		c.markConnectFailure(hostID, err, false)
		return err
	}

	wss, err := rpc.ListWorkspaces(ctx)
	if err != nil {
		_ = rpc.Close()
		c.markConnectFailure(hostID, err, scheduleRetryOnErr)
		return err
	}
	sessList, err := rpc.ListSessions(ctx, protocol.SessionListParams{Limit: 200})
	if err != nil {
		_ = rpc.Close()
		c.markConnectFailure(hostID, err, scheduleRetryOnErr)
		return err
	}

	latencyMS := int(time.Since(start).Milliseconds())
	now := time.Now()

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		_ = rpc.Close()
		return errors.New("client closed")
	}
	hc, ok = c.hosts[hostID]
	if !ok {
		c.mu.Unlock()
		_ = rpc.Close()
		return ErrHostNotFound
	}
	prevRPC := hc.rpc
	hc.rpc = rpc
	hc.subs = make(map[string]string)
	if hello.EngineID != "" {
		hc.expectedEngineID = hello.EngineID
	}
	hc.host.EngineID = hello.EngineID
	hc.host.Address = wsURL
	hc.host.OS = formatHostOS(hello.OS, hello.Arch)
	hc.host.EngineVersion = fmt.Sprintf("v%d.%d", hello.ProtocolMajor, hello.ProtocolMinor)
	hc.host.ConnState = ConnConnected
	hc.host.LatencyMS = latencyMS
	hc.host.ErrorMessage = ""
	hc.host.LastSyncedAt = now
	hc.host.Providers = convertCapabilities(hello.Providers)
	if !hc.hasCustomName && hc.cfg.Kind == HostRemote && hello.Hostname != "" {
		hc.host.Name = hello.Hostname
	}

	c.replaceWorkspacesLocked(hc, wss)
	c.mergeSessionsLocked(hc, sessList)

	activeSessID := hc.activeSessionID
	var activeTurnSessIDs []string
	for _, sid := range hc.sessionOrder {
		if sc := hc.sessions[sid]; sc != nil && sc.activeTurnID != "" && sid != activeSessID {
			activeTurnSessIDs = append(activeTurnSessIDs, sid)
			if len(activeTurnSessIDs) >= maxBackgroundSubs {
				break
			}
		}
	}
	hConnected := cloneHost(hc.host)
	c.mu.Unlock()

	if prevRPC != nil && prevRPC != rpc {
		_ = prevRPC.Close()
	}

	// Start reading session.event notifications for this connection.
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		c.readEventsLoop(hostID, rpc)
	}()

	c.emit(Event{Kind: EventHostChanged, HostID: hostID, Host: &hConnected})

	// Resync active session and re-subscribe background active turns cleanly.
	if activeSessID != "" {
		if err := c.reloadAndSubscribe(ctx, hostID, activeSessID, rpc); err == nil {
			c.emit(Event{Kind: EventSessionReloaded, HostID: hostID, SessionID: activeSessID})
		}
	}
	for _, sid := range activeTurnSessIDs {
		_ = c.subscribeSessionLockedRPC(ctx, hostID, sid, rpc)
	}
	return nil
}

func (c *EngineClient) markConnectFailure(hostID string, err error, scheduleRetry bool) {
	c.mu.Lock()
	hc, ok := c.hosts[hostID]
	if !ok {
		c.mu.Unlock()
		return
	}
	isAuthOrIdentity := errors.Is(err, rpcclient.ErrAuthFailed) || errors.Is(err, ErrEngineIdentityChanged)
	shouldStartLoop := false
	if isAuthOrIdentity {
		hc.host.ConnState = ConnAuthFailed
	} else if scheduleRetry && !c.closed {
		hc.host.ConnState = ConnReconnecting
		if !hc.reconnecting {
			hc.reconnecting = true
			shouldStartLoop = true
		}
	} else {
		hc.host.ConnState = ConnOffline
	}
	hc.host.ErrorMessage = err.Error()
	hCopy := cloneHost(hc.host)
	c.mu.Unlock()

	c.emit(Event{Kind: EventHostChanged, HostID: hostID, Host: &hCopy})
	if shouldStartLoop {
		c.wg.Add(1)
		go func() {
			defer c.wg.Done()
			c.reconnectLoop(hostID)
		}()
	}
}

func (c *EngineClient) Hosts() []Host {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Host, 0, len(c.hostOrder))
	for _, id := range c.hostOrder {
		if hc, ok := c.hosts[id]; ok {
			out = append(out, cloneHost(hc.host))
		}
	}
	return out
}

func (c *EngineClient) Workspaces(hostID string) []Workspace {
	c.mu.Lock()
	defer c.mu.Unlock()
	hc, ok := c.hosts[hostID]
	if !ok {
		return nil
	}
	out := make([]Workspace, 0, len(hc.workspaceOrder))
	for _, id := range hc.workspaceOrder {
		if ws, ok := hc.workspaces[id]; ok {
			out = append(out, ws)
		}
	}
	return out
}

func (c *EngineClient) Sessions(hostID, workspaceID string) []Session {
	c.mu.Lock()
	defer c.mu.Unlock()
	hc, ok := c.hosts[hostID]
	if !ok {
		return nil
	}
	out := make([]Session, 0, len(hc.sessionOrder))
	for _, id := range hc.sessionOrder {
		sc, ok := hc.sessions[id]
		if !ok {
			continue
		}
		if workspaceID != "" && sc.session.WorkspaceID != workspaceID {
			continue
		}
		s := sc.session
		s.ElapsedLabel = formatElapsed(s.UpdatedAt)
		out = append(out, s)
	}
	return out
}

func (c *EngineClient) SessionSeq(key SessionKey) int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	hc, ok := c.hosts[key.HostID]
	if !ok {
		return 0
	}
	sc, ok := hc.sessions[key.SessionID]
	if !ok {
		return 0
	}
	return sc.lastAppliedSeq
}

func (c *EngineClient) SessionHasMore(key SessionKey) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	hc, ok := c.hosts[key.HostID]
	if !ok {
		return false
	}
	sc, ok := hc.sessions[key.SessionID]
	if !ok {
		return false
	}
	return sc.hasMoreBefore
}

func (c *EngineClient) SessionDetail(key SessionKey) (Session, []Item, []DiffFile, error) {
	c.mu.Lock()
	hc, ok := c.hosts[key.HostID]
	if !ok {
		c.mu.Unlock()
		return Session{}, nil, nil, ErrHostNotFound
	}
	sc, ok := hc.sessions[key.SessionID]
	if !ok {
		c.mu.Unlock()
		return Session{}, nil, nil, ErrSessionNotFound
	}
	prevActive := hc.activeSessionID
	prevSubID := ""
	if prevActive != "" && prevActive != key.SessionID {
		if prevSC := hc.sessions[prevActive]; prevSC != nil && prevSC.activeTurnID == "" {
			prevSubID = hc.subs[prevActive]
			delete(hc.subs, prevActive)
		}
	}
	hc.activeSessionID = key.SessionID
	rpc := hc.rpc
	connected := hc.host.ConnState == ConnConnected && rpc != nil
	needsLoad := !sc.loaded || hc.subs[key.SessionID] == ""
	c.mu.Unlock()

	if connected && prevSubID != "" {
		unsubCtx, cancel := context.WithTimeout(c.baseCtx, 2*time.Second)
		_ = rpc.Unsubscribe(unsubCtx, prevSubID)
		cancel()
	}

	if connected && needsLoad {
		loadCtx, cancel := context.WithTimeout(c.baseCtx, c.opts.RPCTimeout)
		err := c.reloadAndSubscribe(loadCtx, key.HostID, key.SessionID, rpc)
		cancel()
		if err != nil {
			// Only fall back to cached snapshot when the host is no longer connected;
			// while connected, surface subscribe/load errors rather than silently losing live updates.
			c.mu.Lock()
			stillConnected := hc.host.ConnState == ConnConnected && hc.rpc == rpc
			hasCache := sc.loaded
			c.mu.Unlock()
			if stillConnected || !hasCache {
				return Session{}, nil, nil, mapRPCError(err)
			}
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	hc, ok = c.hosts[key.HostID]
	if !ok {
		return Session{}, nil, nil, ErrHostNotFound
	}
	sc, ok = hc.sessions[key.SessionID]
	if !ok {
		return Session{}, nil, nil, ErrSessionNotFound
	}
	items := make([]Item, len(sc.items))
	for i, it := range sc.items {
		items[i] = cloneItem(it)
	}
	s := sc.session
	s.ElapsedLabel = formatElapsed(s.UpdatedAt)
	return s, items, nil, nil
}

func (c *EngineClient) LoadEarlierItems(ctx context.Context, key SessionKey) ([]Item, bool, error) {
	c.mu.Lock()
	hc, ok := c.hosts[key.HostID]
	if !ok {
		c.mu.Unlock()
		return nil, false, ErrHostNotFound
	}
	if hc.host.ConnState != ConnConnected || hc.rpc == nil {
		c.mu.Unlock()
		return nil, false, ErrHostOffline
	}
	sc, ok := hc.sessions[key.SessionID]
	if !ok {
		c.mu.Unlock()
		return nil, false, ErrSessionNotFound
	}
	if !sc.hasMoreBefore || sc.oldestOrder <= 0 {
		c.mu.Unlock()
		return nil, false, nil
	}
	rpc := hc.rpc
	beforeOrder := sc.oldestOrder
	ws := hc.workspaces[sc.session.WorkspaceID]
	hostInfo := hc.host
	c.mu.Unlock()

	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()

	snap, err := rpc.GetSession(callCtx, protocol.SessionGetParams{
		SessionID:   key.SessionID,
		ItemLimit:   c.opts.PageSize,
		BeforeOrder: beforeOrder,
	})
	if err != nil {
		return nil, false, mapRPCError(err)
	}

	c.mu.Lock()
	hc, ok = c.hosts[key.HostID]
	if !ok {
		c.mu.Unlock()
		return nil, false, ErrHostNotFound
	}
	sc, ok = hc.sessions[key.SessionID]
	if !ok {
		c.mu.Unlock()
		return nil, false, ErrSessionNotFound
	}
	prepended := make([]*Item, 0, len(snap.Items))
	out := make([]Item, 0, len(snap.Items))
	for _, pit := range snap.Items {
		if _, dup := sc.itemByID[pit.ID]; dup {
			continue
		}
		ci := convertProtocolItem(pit, hostInfo, ws)
		cp := ci
		sc.itemByID[ci.ID] = &cp
		prepended = append(prepended, &cp)
		out = append(out, cloneItem(&cp))
	}
	if len(prepended) > 0 {
		sc.items = append(prepended, sc.items...)
	}
	if snap.OldestOrder > 0 && (sc.oldestOrder == 0 || snap.OldestOrder < sc.oldestOrder) {
		sc.oldestOrder = snap.OldestOrder
	}
	sc.hasMoreBefore = snap.HasMoreBefore
	hasMore := sc.hasMoreBefore
	c.mu.Unlock()

	return out, hasMore, nil
}

func (c *EngineClient) AddWorkspace(ctx context.Context, hostID, name, rootPath string) (Workspace, error) {
	rpc, err := c.connectedRPC(hostID)
	if err != nil {
		return Workspace{}, err
	}
	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()

	pws, err := rpc.AddWorkspace(callCtx, protocol.WorkspaceAddParams{
		Name:     name,
		RootPath: rootPath,
	})
	if err != nil {
		return Workspace{}, mapRPCError(err)
	}

	wss, listErr := rpc.ListWorkspaces(callCtx)
	c.mu.Lock()
	hc, ok := c.hosts[hostID]
	var hCopy Host
	if ok {
		if listErr == nil {
			c.replaceWorkspacesLocked(hc, wss)
		} else {
			ws := convertProtocolWorkspace(hostID, pws)
			if _, exists := hc.workspaces[ws.ID]; !exists {
				hc.workspaceOrder = append([]string{ws.ID}, hc.workspaceOrder...)
			}
			hc.workspaces[ws.ID] = ws
		}
		hCopy = cloneHost(hc.host)
	}
	c.mu.Unlock()

	if ok {
		c.emit(Event{Kind: EventHostChanged, HostID: hostID, Host: &hCopy})
	}
	return convertProtocolWorkspace(hostID, pws), nil
}

func (c *EngineClient) RemoveWorkspace(ctx context.Context, hostID, workspaceID string) error {
	rpc, err := c.connectedRPC(hostID)
	if err != nil {
		return err
	}
	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()

	if err := rpc.RemoveWorkspace(callCtx, workspaceID); err != nil {
		return mapRPCError(err)
	}
	wss, listErr := rpc.ListWorkspaces(callCtx)

	c.mu.Lock()
	hc, ok := c.hosts[hostID]
	var hCopy Host
	if ok {
		if listErr == nil {
			c.replaceWorkspacesLocked(hc, wss)
		} else {
			delete(hc.workspaces, workspaceID)
			next := make([]string, 0, len(hc.workspaceOrder))
			for _, id := range hc.workspaceOrder {
				if id != workspaceID {
					next = append(next, id)
				}
			}
			hc.workspaceOrder = next
		}
		hCopy = cloneHost(hc.host)
	}
	c.mu.Unlock()

	if ok {
		c.emit(Event{Kind: EventHostChanged, HostID: hostID, Host: &hCopy})
	}
	return nil
}

func (c *EngineClient) CreateSession(ctx context.Context, hostID, workspaceID string, provider Provider, model string) (Session, error) {
	c.mu.Lock()
	hc, ok := c.hosts[hostID]
	if !ok {
		c.mu.Unlock()
		return Session{}, ErrHostNotFound
	}
	if hc.host.ConnState != ConnConnected || hc.rpc == nil {
		c.mu.Unlock()
		return Session{}, ErrHostOffline
	}
	rpc := hc.rpc
	if workspaceID == "" && len(hc.workspaceOrder) > 0 {
		workspaceID = hc.workspaceOrder[0]
	}
	if provider == "" {
		provider = pickDefaultProvider(hc.host.Providers)
	}
	c.mu.Unlock()

	if workspaceID == "" {
		return Session{}, ErrWorkspaceRequired
	}

	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()

	psess, err := rpc.CreateSession(callCtx, protocol.SessionCreateParams{
		WorkspaceID: workspaceID,
		Provider:    protocol.Provider(provider),
		Model:       model,
	})
	if err != nil {
		return Session{}, mapRPCError(err)
	}

	sess := convertProtocolSession(hostID, psess)
	c.mu.Lock()
	if hc, ok := c.hosts[hostID]; ok {
		if _, exists := hc.sessions[sess.ID]; !exists {
			hc.sessionOrder = append([]string{sess.ID}, hc.sessionOrder...)
		}
		hc.sessions[sess.ID] = &sessionCache{
			session:          sess,
			itemByID:         make(map[string]*Item),
			loaded:           true,
			lastAppliedSeq:   psess.LastSeq,
			pendingApprovals: make(map[string]bool),
		}
	}
	c.mu.Unlock()

	sCopy := sess
	c.emit(Event{Kind: EventSessionUpdated, HostID: hostID, SessionID: sess.ID, Session: &sCopy})
	return sess, nil
}

func (c *EngineClient) SendMessage(ctx context.Context, key SessionKey, content string, opts SendOptions) error {
	content = strings.TrimSpace(content)
	if content == "" {
		return nil
	}
	rpc, err := c.connectedRPC(key.HostID)
	if err != nil {
		return err
	}

	c.mu.Lock()
	hc := c.hosts[key.HostID]
	if hc == nil {
		c.mu.Unlock()
		return ErrHostNotFound
	}
	sc := hc.sessions[key.SessionID]
	if sc == nil {
		c.mu.Unlock()
		return ErrSessionNotFound
	}
	if sc.session.State == SessionRunning || sc.session.State == SessionWaitingApproval || len(sc.pendingApprovals) > 0 {
		c.mu.Unlock()
		return ErrSessionBusy
	}
	needSub := hc.subs[key.SessionID] == ""
	c.mu.Unlock()

	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()

	if needSub {
		if err := c.reloadAndSubscribe(callCtx, key.HostID, key.SessionID, rpc); err != nil {
			return mapRPCError(err)
		}
	}

	_, err = rpc.StartTurn(callCtx, protocol.TurnStartParams{
		SessionID:      key.SessionID,
		RequestID:      "req-" + uuid.NewString(),
		Input:          protocol.TurnInput{Text: content},
		Model:          opts.Model,
		PermissionMode: protocol.PermissionMode(opts.PermissionMode),
	})
	if err != nil {
		return mapRPCError(err)
	}

	c.mu.Lock()
	if hc, ok := c.hosts[key.HostID]; ok {
		if sc, ok := hc.sessions[key.SessionID]; ok {
			sc.session.Draft = ""
		}
	}
	c.mu.Unlock()
	return nil
}

func (c *EngineClient) CancelTurn(ctx context.Context, key SessionKey) error {
	rpc, err := c.connectedRPC(key.HostID)
	if err != nil {
		return err
	}
	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()

	_, err = rpc.CancelTurn(callCtx, protocol.TurnCancelParams{
		SessionID: key.SessionID,
	})
	return mapRPCError(err)
}

func (c *EngineClient) ResolveApproval(ctx context.Context, key SessionKey, approvalID string, approve bool) error {
	rpc, err := c.connectedRPC(key.HostID)
	if err != nil {
		return err
	}
	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()

	_, err = rpc.RespondApproval(callCtx, protocol.ApprovalRespondParams{
		SessionID:  key.SessionID,
		ApprovalID: approvalID,
		Approve:    approve,
		RequestID:  "apr-" + uuid.NewString(),
	})
	return mapRPCError(err)
}

func (c *EngineClient) SaveDraft(key SessionKey, draft string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if hc, ok := c.hosts[key.HostID]; ok {
		if sc, ok := hc.sessions[key.SessionID]; ok {
			sc.session.Draft = draft
		}
	}
}

func (c *EngineClient) ReconnectHost(ctx context.Context, hostID string) error {
	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()
	return c.ConnectHost(callCtx, hostID)
}

func (c *EngineClient) SetHostConnState(_ string, _ ConnState, _ string) error {
	return errors.New("connection state simulation is not supported on live EngineClient")
}

func (c *EngineClient) Subscribe(fn func(Event)) func() {
	c.mu.Lock()
	c.nextSub++
	id := c.nextSub
	c.subs[id] = fn
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		delete(c.subs, id)
		c.mu.Unlock()
	}
}

func (c *EngineClient) emit(ev Event) {
	c.mu.Lock()
	fns := make([]func(Event), 0, len(c.subs))
	for _, fn := range c.subs {
		fns = append(fns, fn)
	}
	c.mu.Unlock()
	for _, fn := range fns {
		fn(ev)
	}
}

func (c *EngineClient) connectedRPC(hostID string) (*rpcclient.Client, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	hc, ok := c.hosts[hostID]
	if !ok {
		return nil, ErrHostNotFound
	}
	if hc.host.ConnState != ConnConnected || hc.rpc == nil {
		return nil, ErrHostOffline
	}
	return hc.rpc, nil
}

func (c *EngineClient) reloadAndSubscribe(ctx context.Context, hostID, sessionID string, rpc *rpcclient.Client) error {
	snap, err := rpc.GetSession(ctx, protocol.SessionGetParams{
		SessionID: sessionID,
		ItemLimit: c.opts.PageSize,
		Tail:      true,
	})
	if err != nil {
		return err
	}

	c.mu.Lock()
	hc, ok := c.hosts[hostID]
	if !ok || hc.rpc != rpc {
		c.mu.Unlock()
		return errors.New("host connection superseded")
	}
	oldSubID := hc.subs[sessionID]
	delete(hc.subs, sessionID)
	c.applySnapshotLocked(hc, snap)
	c.mu.Unlock()

	if oldSubID != "" {
		unsubCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_ = rpc.Unsubscribe(unsubCtx, oldSubID)
		cancel()
	}

	subRes, err := rpc.Subscribe(ctx, sessionID, snap.LastSeq)
	if err != nil {
		// If cursor expired between snapshot and subscribe, retry once from fresh snapshot.
		var rpcErr *protocol.RPCError
		if errors.As(err, &rpcErr) && rpcErr.Code == protocol.ErrCodeCursorExpired {
			snap2, err2 := rpc.GetSession(ctx, protocol.SessionGetParams{
				SessionID: sessionID,
				ItemLimit: c.opts.PageSize,
				Tail:      true,
			})
			if err2 != nil {
				return err2
			}
			c.mu.Lock()
			if hc2, ok := c.hosts[hostID]; ok && hc2.rpc == rpc {
				c.applySnapshotLocked(hc2, snap2)
			}
			c.mu.Unlock()
			subRes, err = rpc.Subscribe(ctx, sessionID, snap2.LastSeq)
		}
		if err != nil {
			return err
		}
	}

	var redundantSubID string
	c.mu.Lock()
	if hc, ok := c.hosts[hostID]; ok && hc.rpc == rpc {
		if existing := hc.subs[sessionID]; existing != "" && existing != subRes.SubscriptionID {
			// Another concurrent reloadAndSubscribe won first; unsubscribe the superseded ID cleanly.
			redundantSubID = existing
		}
		hc.subs[sessionID] = subRes.SubscriptionID
	} else {
		redundantSubID = subRes.SubscriptionID
	}
	c.mu.Unlock()

	if redundantSubID != "" {
		unsubCtx, cancel := context.WithTimeout(c.baseCtx, 2*time.Second)
		_ = rpc.Unsubscribe(unsubCtx, redundantSubID)
		cancel()
	}
	return nil
}

func (c *EngineClient) subscribeSessionLockedRPC(ctx context.Context, hostID, sessionID string, rpc *rpcclient.Client) error {
	c.mu.Lock()
	hc, ok := c.hosts[hostID]
	if !ok || hc.rpc != rpc {
		c.mu.Unlock()
		return nil
	}
	if hc.subs[sessionID] != "" {
		c.mu.Unlock()
		return nil
	}
	var afterSeq int64
	if sc := hc.sessions[sessionID]; sc != nil {
		afterSeq = sc.lastAppliedSeq
	}
	c.mu.Unlock()

	subRes, err := rpc.Subscribe(ctx, sessionID, afterSeq)
	if err != nil {
		return err
	}
	var redundantSubID string
	c.mu.Lock()
	if hc, ok := c.hosts[hostID]; ok && hc.rpc == rpc {
		if existing := hc.subs[sessionID]; existing != "" && existing != subRes.SubscriptionID {
			// Another concurrent reloadAndSubscribe won first; unsubscribe the superseded ID cleanly.
			redundantSubID = existing
		}
		hc.subs[sessionID] = subRes.SubscriptionID
	} else {
		redundantSubID = subRes.SubscriptionID
	}
	c.mu.Unlock()

	if redundantSubID != "" {
		unsubCtx, cancel := context.WithTimeout(c.baseCtx, 2*time.Second)
		_ = rpc.Unsubscribe(unsubCtx, redundantSubID)
		cancel()
	}
	return nil
}

func (c *EngineClient) applySnapshotLocked(hc *hostConn, snap protocol.SessionSnapshot) {
	var (
		prevDraft   string
		prevItems   []*Item
		prevOldest  int64
		prevHasMore bool
		hadEarlier  bool
	)
	if existing, ok := hc.sessions[snap.Session.ID]; ok {
		prevDraft = existing.session.Draft
		if existing.loaded && existing.oldestOrder > 0 && snap.OldestOrder > existing.oldestOrder {
			prevItems = existing.items
			prevOldest = existing.oldestOrder
			prevHasMore = existing.hasMoreBefore
			hadEarlier = true
		}
	} else {
		hc.sessionOrder = append([]string{snap.Session.ID}, hc.sessionOrder...)
	}

	sess := convertProtocolSession(hc.host.ID, snap.Session)
	sess.Draft = prevDraft
	if snap.ActiveTurn != nil && snap.ActiveTurn.Error != "" {
		sess.ErrorMessage = snap.ActiveTurn.Error
	}

	ws := hc.workspaces[sess.WorkspaceID]
	tailIDs := make(map[string]struct{}, len(snap.Items))
	tailItems := make([]*Item, 0, len(snap.Items))
	for _, pit := range snap.Items {
		ci := convertProtocolItem(pit, hc.host, ws)
		cp := ci
		tailItems = append(tailItems, &cp)
		tailIDs[ci.ID] = struct{}{}
	}

	// Preserve already-paginated earlier history on reconnect/resync so users keep their scroll context.
	items := make([]*Item, 0, len(prevItems)+len(tailItems))
	byID := make(map[string]*Item, len(prevItems)+len(tailItems))
	if hadEarlier {
		for _, oldIt := range prevItems {
			if _, inTail := tailIDs[oldIt.ID]; inTail {
				continue
			}
			cp := cloneItem(oldIt)
			items = append(items, &cp)
			byID[cp.ID] = &cp
		}
	}
	for _, ti := range tailItems {
		items = append(items, ti)
		byID[ti.ID] = ti
	}

	oldestOrder := snap.OldestOrder
	hasMoreBefore := snap.HasMoreBefore
	if hadEarlier && prevOldest < oldestOrder {
		oldestOrder = prevOldest
		hasMoreBefore = prevHasMore
	}

	pending := make(map[string]bool, len(snap.PendingApprovals))
	for _, ap := range snap.PendingApprovals {
		if ap.Status == protocol.ApprovalPending {
			pending[ap.ID] = true
		}
	}
	if len(pending) > 0 {
		sess.State = SessionWaitingApproval
	}

	hc.sessions[sess.ID] = &sessionCache{
		session:          sess,
		items:            items,
		itemByID:         byID,
		loaded:           true,
		lastAppliedSeq:   snap.LastSeq,
		oldestOrder:      oldestOrder,
		hasMoreBefore:    hasMoreBefore,
		activeTurnID:     snap.Session.ActiveTurnID,
		pendingApprovals: pending,
	}
}

type pendingDeltaKey struct {
	sessionID string
	itemID    string
}

func (c *EngineClient) readEventsLoop(hostID string, rpc *rpcclient.Client) {
	coalesce := c.opts.DeltaCoalesce
	pendingDeltas := make(map[pendingDeltaKey]Event)
	var flushTimer *time.Timer
	var flushC <-chan time.Time

	flushSession := func(sessionID string) {
		var toEmit []Event
		for k, ev := range pendingDeltas {
			if sessionID == "" || k.sessionID == sessionID {
				delete(pendingDeltas, k)
				// Guard against emitting a coalesced stale delta after a newer snapshot/completion.
				c.mu.Lock()
				stale := false
				if hc, ok := c.hosts[hostID]; ok && hc.rpc == rpc {
					if sc, ok := hc.sessions[k.sessionID]; ok {
						if ev.Seq > 0 && ev.Seq < sc.lastAppliedSeq {
							stale = true
						} else if cur, ok := sc.itemByID[k.itemID]; !ok || !cur.Streaming {
							stale = true
						}
					}
				}
				c.mu.Unlock()
				if !stale {
					toEmit = append(toEmit, ev)
				}
			}
		}
		if len(pendingDeltas) == 0 && flushTimer != nil {
			flushTimer.Stop()
			flushC = nil
		}
		for _, ev := range toEmit {
			c.emit(ev)
		}
	}

	defer func() {
		flushSession("")
		if flushTimer != nil {
			flushTimer.Stop()
		}
	}()

	for {
		select {
		case <-c.baseCtx.Done():
			return
		case <-flushC:
			flushSession("")
		case ev, ok := <-rpc.Events():
			if !ok {
				flushSession("")
				c.handleDisconnect(hostID, rpc)
				return
			}
			emitted, needResync := c.applyProtocolEvent(hostID, rpc, ev)
			if needResync {
				flushSession(ev.SessionID)
				resyncCtx, cancel := context.WithTimeout(c.baseCtx, c.opts.RPCTimeout)
				if err := c.reloadAndSubscribe(resyncCtx, hostID, ev.SessionID, rpc); err == nil {
					c.emit(Event{Kind: EventSessionReloaded, HostID: hostID, SessionID: ev.SessionID})
				}
				cancel()
				continue
			}
			for _, ce := range emitted {
				if ce.Kind == EventItemDelta && coalesce > 0 {
					pendingDeltas[pendingDeltaKey{sessionID: ce.SessionID, itemID: ce.ItemID}] = ce
					if flushTimer == nil {
						flushTimer = time.NewTimer(coalesce)
					} else {
						flushTimer.Reset(coalesce)
					}
					flushC = flushTimer.C
					continue
				}
				// Preserve strict causality: flush buffered deltas before any non-delta event for this session.
				flushSession(ce.SessionID)
				c.emit(ce)
			}
		}
	}
}

func (c *EngineClient) handleDisconnect(hostID string, dropped *rpcclient.Client) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	hc, ok := c.hosts[hostID]
	if !ok || hc.rpc != dropped {
		c.mu.Unlock()
		return
	}
	hc.rpc = nil
	hc.subs = make(map[string]string)
	if hc.host.ConnState == ConnAuthFailed {
		c.mu.Unlock()
		return
	}
	hc.host.ConnState = ConnReconnecting
	hc.host.ErrorMessage = "connection lost"
	shouldStartLoop := !hc.reconnecting
	if shouldStartLoop {
		hc.reconnecting = true
	}
	hCopy := cloneHost(hc.host)
	c.mu.Unlock()

	c.emit(Event{Kind: EventHostChanged, HostID: hostID, Host: &hCopy})

	if shouldStartLoop {
		c.wg.Add(1)
		go func() {
			defer c.wg.Done()
			c.reconnectLoop(hostID)
		}()
	}
}

func (c *EngineClient) reconnectLoop(hostID string) {
	defer func() {
		c.mu.Lock()
		if hc, ok := c.hosts[hostID]; ok {
			hc.reconnecting = false
		}
		c.mu.Unlock()
	}()

	delay := reconnectInitialDelay
	for attempt := 1; attempt <= maxReconnectAttempts; attempt++ {
		jitter := time.Duration(rand.Int64N(int64(delay/3) + 1))
		timer := time.NewTimer(delay + jitter)
		select {
		case <-c.baseCtx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}

		c.mu.Lock()
		hc, ok := c.hosts[hostID]
		if c.closed || !ok || hc.host.ConnState == ConnConnected || hc.host.ConnState == ConnAuthFailed {
			c.mu.Unlock()
			return
		}
		hc.host.ConnState = ConnReconnecting
		c.mu.Unlock()

		attemptCtx, cancel := context.WithTimeout(c.baseCtx, c.opts.RPCTimeout)
		err := c.connectHost(attemptCtx, hostID, false)
		cancel()
		if err == nil || errors.Is(err, rpcclient.ErrAuthFailed) || errors.Is(err, ErrEngineIdentityChanged) {
			return
		}

		delay *= 2
		if delay > reconnectMaxDelay {
			delay = reconnectMaxDelay
		}
	}

	// Stop retrying after bounded attempts so a broken local DB never loops spawning shoald infinitely.
	c.mu.Lock()
	var hCopy Host
	notify := false
	if hc, ok := c.hosts[hostID]; ok && !c.closed && hc.host.ConnState != ConnConnected && hc.host.ConnState != ConnAuthFailed {
		hc.host.ConnState = ConnOffline
		hCopy = cloneHost(hc.host)
		notify = true
	}
	c.mu.Unlock()
	if notify {
		c.emit(Event{Kind: EventHostChanged, HostID: hostID, Host: &hCopy})
	}
}

func (c *EngineClient) applyProtocolEvent(hostID string, rpc *rpcclient.Client, ev protocol.SessionEvent) ([]Event, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	hc, ok := c.hosts[hostID]
	if !ok || hc.rpc != rpc {
		return nil, false
	}
	sc, ok := hc.sessions[ev.SessionID]
	if !ok {
		return nil, false
	}

	// Enforce strict contiguous seq application: ignore duplicates, resync on gap.
	if ev.Seq <= sc.lastAppliedSeq {
		return nil, false
	}
	if sc.loaded && ev.Seq > sc.lastAppliedSeq+1 {
		return nil, true
	}
	sc.lastAppliedSeq = ev.Seq
	sc.session.UpdatedAt = ev.Timestamp
	sc.session.ElapsedLabel = formatElapsed(ev.Timestamp)

	ws := hc.workspaces[sc.session.WorkspaceID]
	var out []Event

	switch ev.Kind {
	case protocol.EventTurnAccepted:
		var p struct {
			Turn           protocol.Turn           `json:"turn"`
			Title          string                  `json:"title"`
			Model          string                  `json:"model"`
			PermissionMode protocol.PermissionMode `json:"permission_mode"`
		}
		if json.Unmarshal(ev.Payload, &p) == nil {
			if p.Turn.ID != "" {
				sc.activeTurnID = p.Turn.ID
			}
			if p.Title != "" {
				sc.session.Title = p.Title
			}
			if p.Model != "" {
				sc.session.Model = p.Model
			}
			if p.PermissionMode != "" {
				sc.session.PermissionMode = PermissionMode(p.PermissionMode)
			}
		}
		sc.session.State = SessionRunning
		sc.session.ErrorMessage = ""
		sCopy := sc.session
		out = append(out, Event{Kind: EventSessionUpdated, HostID: hostID, SessionID: ev.SessionID, Session: &sCopy})

	case protocol.EventTurnStarted:
		if ev.TurnID != "" {
			sc.activeTurnID = ev.TurnID
		}
		if len(sc.pendingApprovals) == 0 {
			sc.session.State = SessionRunning
		}
		sCopy := sc.session
		out = append(out, Event{Kind: EventSessionUpdated, HostID: hostID, SessionID: ev.SessionID, Session: &sCopy})

	case protocol.EventTurnFinished, protocol.EventTurnCancelled, protocol.EventTurnInterrupted:
		var p struct {
			NoticeItem *protocol.Item `json:"notice_item"`
		}
		_ = json.Unmarshal(ev.Payload, &p)
		sc.activeTurnID = ""
		sc.pendingApprovals = make(map[string]bool)
		sc.session.State = SessionIdle
		sc.session.ErrorMessage = ""
		if p.NoticeItem != nil && p.NoticeItem.ID != "" {
			if _, exists := sc.itemByID[p.NoticeItem.ID]; !exists {
				ci := convertProtocolItem(*p.NoticeItem, hc.host, ws)
				cp := ci
				sc.items = append(sc.items, &cp)
				sc.itemByID[cp.ID] = &cp
				em := cloneItem(&cp)
				out = append(out, Event{Kind: EventItemAdded, HostID: hostID, SessionID: ev.SessionID, Seq: ev.Seq, ItemID: cp.ID, Item: &em})
			}
		}
		sCopy := sc.session
		out = append(out, Event{Kind: EventSessionUpdated, HostID: hostID, SessionID: ev.SessionID, Seq: ev.Seq, Session: &sCopy})

	case protocol.EventTurnFailed:
		var p struct {
			Error      string         `json:"error"`
			NoticeItem *protocol.Item `json:"notice_item"`
		}
		_ = json.Unmarshal(ev.Payload, &p)
		sc.activeTurnID = ""
		sc.pendingApprovals = make(map[string]bool)
		sc.session.State = SessionError
		sc.session.ErrorMessage = p.Error
		if p.NoticeItem != nil && p.NoticeItem.ID != "" {
			if _, exists := sc.itemByID[p.NoticeItem.ID]; !exists {
				ci := convertProtocolItem(*p.NoticeItem, hc.host, ws)
				cp := ci
				sc.items = append(sc.items, &cp)
				sc.itemByID[cp.ID] = &cp
				em := cloneItem(&cp)
				out = append(out, Event{Kind: EventItemAdded, HostID: hostID, SessionID: ev.SessionID, Seq: ev.Seq, ItemID: cp.ID, Item: &em})
			}
		}
		sCopy := sc.session
		out = append(out, Event{Kind: EventSessionUpdated, HostID: hostID, SessionID: ev.SessionID, Seq: ev.Seq, Session: &sCopy})

	case protocol.EventMessageCreated:
		var pit protocol.Item
		if json.Unmarshal(ev.Payload, &pit) == nil && pit.ID != "" {
			ci := convertProtocolItem(pit, hc.host, ws)
			if existing, ok := sc.itemByID[ci.ID]; ok {
				*existing = ci
				cp := cloneItem(existing)
				out = append(out, Event{Kind: EventItemCompleted, HostID: hostID, SessionID: ev.SessionID, ItemID: ci.ID, Item: &cp})
			} else {
				cp := ci
				sc.items = append(sc.items, &cp)
				sc.itemByID[ci.ID] = &cp
				em := cloneItem(&cp)
				out = append(out, Event{Kind: EventItemAdded, HostID: hostID, SessionID: ev.SessionID, ItemID: ci.ID, Item: &em})
			}
		}

	case protocol.EventMessageDelta:
		var p struct {
			Delta string `json:"delta"`
			Text  string `json:"text"`
		}
		if json.Unmarshal(ev.Payload, &p) == nil && ev.ItemID != "" {
			if existing, ok := sc.itemByID[ev.ItemID]; ok {
				if p.Text != "" {
					existing.Markdown = p.Text
				} else {
					existing.Markdown += p.Delta
				}
				existing.Streaming = true
				cp := cloneItem(existing)
				out = append(out, Event{Kind: EventItemDelta, HostID: hostID, SessionID: ev.SessionID, Seq: ev.Seq, ItemID: ev.ItemID, Delta: p.Delta, Item: &cp})
			} else {
				text := p.Text
				if text == "" {
					text = p.Delta
				}
				it := &Item{
					ID:        ev.ItemID,
					SessionID: ev.SessionID,
					TurnID:    ev.TurnID,
					Kind:      ItemAssistantMessage,
					Markdown:  text,
					Streaming: true,
					CreatedAt: ev.Timestamp,
				}
				sc.items = append(sc.items, it)
				sc.itemByID[it.ID] = it
				cp := cloneItem(it)
				out = append(out, Event{Kind: EventItemAdded, HostID: hostID, SessionID: ev.SessionID, ItemID: it.ID, Item: &cp})
			}
		}

	case protocol.EventMessageCompleted:
		var pit protocol.Item
		if json.Unmarshal(ev.Payload, &pit) == nil && pit.ID != "" {
			ci := convertProtocolItem(pit, hc.host, ws)
			ci.Streaming = false
			if existing, ok := sc.itemByID[ci.ID]; ok {
				existing.Markdown = ci.Markdown
				existing.Streaming = false
				cp := cloneItem(existing)
				out = append(out, Event{Kind: EventItemCompleted, HostID: hostID, SessionID: ev.SessionID, ItemID: ci.ID, Item: &cp})
			} else {
				cp := ci
				sc.items = append(sc.items, &cp)
				sc.itemByID[ci.ID] = &cp
				em := cloneItem(&cp)
				out = append(out, Event{Kind: EventItemAdded, HostID: hostID, SessionID: ev.SessionID, ItemID: ci.ID, Item: &em})
			}
		}

	case protocol.EventToolStarted, protocol.EventToolUpdated, protocol.EventToolFinished:
		var pit protocol.Item
		if json.Unmarshal(ev.Payload, &pit) == nil && pit.ID != "" {
			ci := convertProtocolItem(pit, hc.host, ws)
			if existing, ok := sc.itemByID[ci.ID]; ok {
				existing.Tool = ci.Tool
				existing.Streaming = ci.Streaming
				cp := cloneItem(existing)
				out = append(out, Event{Kind: EventItemCompleted, HostID: hostID, SessionID: ev.SessionID, ItemID: ci.ID, Item: &cp})
			} else {
				cp := ci
				sc.items = append(sc.items, &cp)
				sc.itemByID[ci.ID] = &cp
				em := cloneItem(&cp)
				out = append(out, Event{Kind: EventItemAdded, HostID: hostID, SessionID: ev.SessionID, ItemID: ci.ID, Item: &em})
			}
		}

	case protocol.EventApprovalRequested:
		var ap protocol.Approval
		if json.Unmarshal(ev.Payload, &ap) == nil && ap.ID != "" {
			itemID := ev.ItemID
			if itemID == "" {
				itemID = "item-" + ap.ID
			}
			capVal := convertProtocolApproval(ap, hc.host, ws)
			sc.pendingApprovals[ap.ID] = true
			sc.session.State = SessionWaitingApproval

			if existing, ok := sc.itemByID[itemID]; ok {
				existing.Approval = &capVal
				cp := cloneItem(existing)
				out = append(out, Event{Kind: EventApprovalUpdate, HostID: hostID, SessionID: ev.SessionID, ItemID: itemID, Item: &cp})
			} else {
				it := &Item{
					ID:        itemID,
					SessionID: ev.SessionID,
					TurnID:    ev.TurnID,
					Kind:      ItemApproval,
					Approval:  &capVal,
					CreatedAt: ev.Timestamp,
				}
				sc.items = append(sc.items, it)
				sc.itemByID[it.ID] = it
				cp := cloneItem(it)
				out = append(out, Event{Kind: EventItemAdded, HostID: hostID, SessionID: ev.SessionID, ItemID: it.ID, Item: &cp})
			}
			sCopy := sc.session
			out = append(out, Event{Kind: EventSessionUpdated, HostID: hostID, SessionID: ev.SessionID, Session: &sCopy})
		}

	case protocol.EventApprovalResolved:
		var ap protocol.Approval
		if json.Unmarshal(ev.Payload, &ap) == nil && ap.ID != "" {
			delete(sc.pendingApprovals, ap.ID)
			itemID := ev.ItemID
			if itemID == "" {
				itemID = "item-" + ap.ID
			}
			if existing, ok := sc.itemByID[itemID]; ok && existing.Approval != nil {
				existing.Approval.Decision = convertApprovalStatus(ap.Status)
				cp := cloneItem(existing)
				out = append(out, Event{Kind: EventApprovalUpdate, HostID: hostID, SessionID: ev.SessionID, ItemID: itemID, Item: &cp})
			}
			if len(sc.pendingApprovals) == 0 && sc.activeTurnID != "" {
				sc.session.State = SessionRunning
			} else if len(sc.pendingApprovals) == 0 {
				sc.session.State = SessionIdle
			}
			sCopy := sc.session
			out = append(out, Event{Kind: EventSessionUpdated, HostID: hostID, SessionID: ev.SessionID, Session: &sCopy})
		}

	case protocol.EventApprovalExpired:
		var p struct {
			ApprovalID string `json:"approval_id"`
		}
		if json.Unmarshal(ev.Payload, &p) == nil && p.ApprovalID != "" {
			delete(sc.pendingApprovals, p.ApprovalID)
			itemID := ev.ItemID
			if itemID == "" {
				itemID = "item-" + p.ApprovalID
			}
			if existing, ok := sc.itemByID[itemID]; ok && existing.Approval != nil {
				existing.Approval.Decision = ApprovalExpired
				cp := cloneItem(existing)
				out = append(out, Event{Kind: EventApprovalUpdate, HostID: hostID, SessionID: ev.SessionID, ItemID: itemID, Item: &cp})
			}
			if len(sc.pendingApprovals) == 0 && sc.activeTurnID != "" {
				sc.session.State = SessionRunning
			} else if len(sc.pendingApprovals) == 0 {
				sc.session.State = SessionIdle
			}
			sCopy := sc.session
			out = append(out, Event{Kind: EventSessionUpdated, HostID: hostID, SessionID: ev.SessionID, Session: &sCopy})
		}

	case protocol.EventSessionUpdated:
		if ev.ItemID != "" {
			var pit protocol.Item
			if json.Unmarshal(ev.Payload, &pit) == nil && pit.ID != "" {
				ci := convertProtocolItem(pit, hc.host, ws)
				if _, exists := sc.itemByID[ci.ID]; !exists {
					cp := ci
					sc.items = append(sc.items, &cp)
					sc.itemByID[ci.ID] = &cp
					em := cloneItem(&cp)
					out = append(out, Event{Kind: EventItemAdded, HostID: hostID, SessionID: ev.SessionID, ItemID: ci.ID, Item: &em})
				}
			}
		} else {
			var ps protocol.Session
			if json.Unmarshal(ev.Payload, &ps) == nil && ps.ID != "" {
				updated := convertProtocolSession(hostID, ps)
				updated.Draft = sc.session.Draft
				sc.session = updated
				sCopy := sc.session
				out = append(out, Event{Kind: EventSessionUpdated, HostID: hostID, SessionID: ev.SessionID, Session: &sCopy})
			}
		}
	}

	for i := range out {
		if out[i].Seq == 0 {
			out[i].Seq = ev.Seq
		}
	}
	return out, false
}

func (c *EngineClient) replaceWorkspacesLocked(hc *hostConn, list []protocol.Workspace) {
	hc.workspaces = make(map[string]Workspace, len(list))
	hc.workspaceOrder = make([]string, 0, len(list))
	for _, pws := range list {
		ws := convertProtocolWorkspace(hc.host.ID, pws)
		hc.workspaces[ws.ID] = ws
		hc.workspaceOrder = append(hc.workspaceOrder, ws.ID)
	}
}

func (c *EngineClient) mergeSessionsLocked(hc *hostConn, list []protocol.Session) {
	nextMap := make(map[string]*sessionCache, len(list))
	nextOrder := make([]string, 0, len(list))
	for _, ps := range list {
		sess := convertProtocolSession(hc.host.ID, ps)
		if existing, ok := hc.sessions[ps.ID]; ok {
			sess.Draft = existing.session.Draft
			existing.session = sess
			existing.activeTurnID = ps.ActiveTurnID
			nextMap[ps.ID] = existing
		} else {
			nextMap[ps.ID] = &sessionCache{
				session:          sess,
				itemByID:         make(map[string]*Item),
				lastAppliedSeq:   ps.LastSeq,
				activeTurnID:     ps.ActiveTurnID,
				pendingApprovals: make(map[string]bool),
			}
		}
		nextOrder = append(nextOrder, ps.ID)
	}
	hc.sessions = nextMap
	hc.sessionOrder = nextOrder
}

// Conversion & helper functions

func convertCapabilities(in []protocol.Capabilities) []ProviderCapability {
	out := make([]ProviderCapability, len(in))
	for i, cap := range in {
		models := append([]string(nil), cap.Models...)
		out[i] = ProviderCapability{
			Provider:  Provider(cap.Provider),
			Available: cap.Available,
			Resume:    cap.Resume,
			Cancel:    cap.Cancel,
			Approvals: cap.Approvals,
			Streaming: cap.Streaming,
			Models:    models,
			Detail:    cap.Detail,
		}
	}
	return out
}

func convertProtocolWorkspace(hostID string, ws protocol.Workspace) Workspace {
	return Workspace{
		ID:       ws.ID,
		HostID:   hostID,
		Name:     ws.Name,
		RootPath: ws.RootPath,
	}
}

func convertProtocolSession(hostID string, ps protocol.Session) Session {
	state := SessionIdle
	switch ps.ActiveTurnState {
	case protocol.TurnAwaitingUser:
		state = SessionWaitingApproval
	case protocol.TurnAccepted, protocol.TurnRunning:
		state = SessionRunning
	}
	return Session{
		ID:             ps.ID,
		HostID:         hostID,
		WorkspaceID:    ps.WorkspaceID,
		Title:          ps.Title,
		Provider:       Provider(ps.Provider),
		Model:          ps.Model,
		PermissionMode: PermissionMode(ps.PermissionMode),
		State:          state,
		ElapsedLabel:   formatElapsed(ps.UpdatedAt),
		UpdatedAt:      ps.UpdatedAt,
	}
}

func convertProtocolItem(pit protocol.Item, host Host, ws Workspace) Item {
	it := Item{
		ID:        pit.ID,
		SessionID: pit.SessionID,
		TurnID:    pit.TurnID,
		Kind:      ItemKind(pit.Kind),
		Streaming: pit.Status == "streaming",
		CreatedAt: pit.CreatedAt,
	}
	switch pit.Kind {
	case protocol.ItemUserMessage, protocol.ItemAssistantMessage:
		var mp protocol.MessagePayload
		if json.Unmarshal(pit.Payload, &mp) == nil {
			it.Markdown = mp.Text
		}
	case protocol.ItemToolCall:
		var tp protocol.ToolPayload
		if json.Unmarshal(pit.Payload, &tp) == nil {
			status := ToolRunning
			switch strings.ToLower(tp.Status) {
			case "completed", "done", "ok", "succeeded":
				status = ToolDone
			case "failed", "error", "cancelled":
				status = ToolFailed
			}
			name := tp.Name
			if name == "" {
				name = tp.Title
			}
			if name == "" {
				name = "Tool"
			}
			summary := tp.Summary
			if summary == "" {
				summary = tp.Title
			}
			if summary == "" && tp.Command != "" {
				summary = tp.Command
			}
			if summary == "" && tp.FilePath != "" {
				summary = tp.FilePath
			}
			it.Tool = &ToolCall{
				Name:     name,
				Summary:  summary,
				Status:   status,
				Command:  tp.Command,
				FilePath: tp.FilePath,
				Output:   tp.Output,
			}
		}
	case protocol.ItemApproval:
		var ap protocol.Approval
		if json.Unmarshal(pit.Payload, &ap) == nil {
			capVal := convertProtocolApproval(ap, host, ws)
			it.Approval = &capVal
		}
	case protocol.ItemStatusNotice:
		var np protocol.NoticePayload
		if json.Unmarshal(pit.Payload, &np) == nil {
			it.Notice = &StatusNotice{
				Title:   np.Title,
				Detail:  np.Detail,
				IsError: np.IsError,
			}
		}
	}
	return it
}

func convertProtocolApproval(ap protocol.Approval, host Host, ws Workspace) Approval {
	risk := RiskMedium
	if strings.EqualFold(ap.Risk, "high") {
		risk = RiskHigh
	}
	wsName := ws.Name
	if wsName == "" {
		wsName = "workspace"
	}
	return Approval{
		ID:            ap.ID,
		SessionID:     ap.SessionID,
		HostID:        host.ID,
		HostName:      host.Name,
		WorkspaceName: wsName,
		WorkspacePath: ws.RootPath,
		ToolName:      ap.ToolName,
		Command:       ap.Command,
		Reason:        ap.Reason,
		Risk:          risk,
		Decision:      convertApprovalStatus(ap.Status),
	}
}

func convertApprovalStatus(st protocol.ApprovalStatus) ApprovalDecision {
	switch st {
	case protocol.ApprovalApproved:
		return ApprovalApproved
	case protocol.ApprovalDenied:
		return ApprovalDenied
	case protocol.ApprovalExpired:
		return ApprovalExpired
	default:
		return ApprovalPending
	}
}

func mapRPCError(err error) error {
	if err == nil {
		return nil
	}
	var rpcErr *protocol.RPCError
	if errors.As(err, &rpcErr) {
		switch rpcErr.Code {
		case protocol.ErrCodeSessionBusy:
			return fmt.Errorf("%w: %s", ErrSessionBusy, rpcErr.Message)
		case protocol.ErrCodeNotFound:
			return fmt.Errorf("%w: %s", ErrSessionNotFound, rpcErr.Message)
		case protocol.ErrCodeApprovalConflict:
			return fmt.Errorf("%w: %s", ErrApprovalMissing, rpcErr.Message)
		case protocol.ErrCodeProviderUnavailable:
			return fmt.Errorf("%w: %s", ErrProviderUnavailable, rpcErr.Message)
		}
	}
	return err
}

func pickDefaultProvider(caps []ProviderCapability) Provider {
	for _, cap := range caps {
		if cap.Available {
			return cap.Provider
		}
	}
	if len(caps) > 0 {
		return caps[0].Provider
	}
	return ProviderCodex
}

func cloneHost(h Host) Host {
	cp := h
	if len(h.Providers) > 0 {
		cp.Providers = make([]ProviderCapability, len(h.Providers))
		for i, p := range h.Providers {
			p.Models = append([]string(nil), p.Models...)
			cp.Providers[i] = p
		}
	}
	return cp
}

func withDefaultTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if ctx == nil {
		return context.WithTimeout(context.Background(), d)
	}
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, d)
}

func formatHostOS(osName, arch string) string {
	switch osName {
	case "darwin":
		return "macOS " + arch
	case "windows":
		return "Windows " + arch
	case "linux":
		return "Linux " + arch
	default:
		if arch != "" {
			return osName + " " + arch
		}
		return osName
	}
}

func defaultLocalHostName() string {
	switch runtime.GOOS {
	case "darwin":
		return "Local · macOS"
	case "windows":
		return "Local · Windows"
	default:
		return "Local · Linux"
	}
}

func formatElapsed(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}
