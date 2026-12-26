package client

import (
	"context"
	"crypto/x509"
	"strings"
	"sync"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/rpcclient"
)

const (
	defaultPageSize          = 100
	defaultRPCTimeout        = 10 * time.Second
	defaultDeltaCoalesce     = 20 * time.Millisecond
	maxBackgroundSubs        = 8
	maxConnectSubConcurrency = 4
	maxReconnectAttempts     = 6
	reconnectInitialDelay    = 250 * time.Millisecond
	reconnectMaxDelay        = 8 * time.Second
)

// HostConfig registers a local or remote Shoal Engine target with EngineClient.
type HostConfig struct {
	ID   string
	Name string
	Kind HostKind
	// Static endpoint fields (used when ResolveEndpoint is nil).
	URL   string
	Token string
	// CertFingerprint optionally pins the remote server's leaf certificate SHA-256 fingerprint.
	CertFingerprint string
	// ExpectedEngineID optionally pins the expected persisted Engine UUID across restarts.
	ExpectedEngineID string
	// RootCAs optionally overrides system RootCAs (primarily for tests).
	RootCAs *x509.CertPool
	// SessionOnlyToken indicates the bearer token is kept in memory only (OS secret store unavailable).
	SessionOnlyToken bool
	// ResolveEndpoint dynamically locates or launches the target Engine (e.g. localengine.EnsureRunning).
	// Invoked on initial connect and reconnect so ephemeral loopback ports are re-discovered safely.
	ResolveEndpoint func(ctx context.Context) (wsURL string, token string, err error)
}

// EngineClientOptions tunes pagination, timeouts, persistence, and delta coalescing on EngineClient.
type EngineClientOptions struct {
	PageSize      int
	RPCTimeout    time.Duration
	DeltaCoalesce time.Duration
	ClientName    string
	ClientVersion string
	HostStore     *HostStore
}

type sessionCache struct {
	session          Session
	items            []*Item
	itemByID         map[string]*Item
	streamBuilders   map[string]*strings.Builder
	loaded           bool
	lastAppliedSeq   int64
	titleSeq         int64 // Metadata replies can arrive ahead of the ordered transcript stream.
	providerSeq      int64 // Highest seq tied to the cached ProviderSessionID or provider switch.
	failedSeq        int64 // EventTurnFailed seq so host refreshes preserve unread error state.
	failedUpTo       int64 // Highest seq (including metadata-only updates) still tied to failedSeq.
	failedErr        string
	oldestOrder      int64
	hasMoreBefore    bool
	pendingApprovals map[string]bool
}

type hostConn struct {
	organization     protocol.Organization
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
	panelWatched     map[string]int    // refcounted sessions kept live by open panel tabs
	subs             map[string]string // sessionID -> subscriptionID
	termCtl          chan termCtl      // this connection's terminal loop's inbox, set per connection
	termOpenSem      chan struct{}     // capacity-1 semaphore: one terminal.open in flight per host
	gen              uint64
	connectCancel    context.CancelFunc
	connecting       bool
	reconnecting     bool
	lastInbox        *protocol.InboxListResult
}

// EngineClient is the production UI-free Client Core implementation talking to one or
// more shoald Engines over authenticated JSON-RPC 2.0 WebSockets.
type EngineClient struct {
	opts EngineClientOptions

	baseCtx    context.Context
	baseCancel context.CancelFunc

	mu         sync.Mutex
	closed     bool
	lastResume time.Time
	hosts      map[string]*hostConn
	hostOrder  []string
	subs       map[uint64]func(Event)
	nextSub    uint64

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
		if hc.connectCancel != nil {
			hc.connectCancel()
			hc.connectCancel = nil
		}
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

func (c *EngineClient) Complete(ctx context.Context, hostID string, p protocol.CompletionParams) ([]protocol.Completion, error) {
	rpc, err := c.connectedRPC(hostID)
	if err != nil {
		return nil, err
	}
	ctx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()
	var results []protocol.Completion
	if err := rpc.Call(ctx, protocol.MethodComposerComplete, p, &results); err != nil {
		return nil, mapRPCError(err)
	}
	return results, nil
}

func (c *EngineClient) Repository(ctx context.Context, host string, p protocol.RepositoryRequest) (r protocol.RepositoryResult, err error) {
	rpc, err := c.connectedRPC(host)
	if err != nil {
		return r, err
	}
	if err = rpc.Call(ctx, protocol.MethodRepository, p, &r); err != nil {
		return r, mapRPCError(err)
	}
	return r, nil
}
