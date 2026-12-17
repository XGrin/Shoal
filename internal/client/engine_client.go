package client

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/url"
	"runtime"
	"strconv"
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
	loaded           bool
	lastAppliedSeq   int64
	titleSeq         int64 // Metadata replies can arrive ahead of the ordered transcript stream.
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
	gen              uint64
	connectCancel    context.CancelFunc
	connecting       bool
	reconnecting     bool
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

// AddHost registers a host configuration without blocking on network I/O.
func (c *EngineClient) AddHost(cfg HostConfig) {
	if cfg.ID == "" {
		cfg.ID = "host-" + uuid.NewString()[:8]
	}
	hasCustomName := strings.TrimSpace(cfg.Name) != ""
	if !hasCustomName && cfg.Kind == HostLocal && c.opts.HostStore != nil {
		if saved, err := c.opts.HostStore.List(); err == nil {
			for _, sh := range saved {
				if sh.Local && sh.ID == cfg.ID && strings.TrimSpace(sh.Name) != "" {
					cfg.Name = strings.TrimSpace(sh.Name)
					hasCustomName = true
					break
				}
			}
		}
	}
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
		cfg:              cfg,
		hasCustomName:    hasCustomName,
		expectedEngineID: cfg.ExpectedEngineID,
		host: Host{
			ID:               cfg.ID,
			EngineID:         cfg.ExpectedEngineID,
			Name:             cfg.Name,
			Kind:             cfg.Kind,
			Address:          cfg.URL,
			OS:               runtime.GOOS + "/" + runtime.GOARCH,
			ConnState:        ConnConnecting,
			CertFingerprint:  cfg.CertFingerprint,
			SessionOnlyToken: cfg.SessionOnlyToken,
		},
		workspaces: make(map[string]Workspace),
		sessions:   make(map[string]*sessionCache),
		subs:       make(map[string]string),
	}
	hCopy := cloneHost(c.hosts[cfg.ID].host)
	c.mu.Unlock()

	c.emit(Event{Kind: EventHostChanged, HostID: cfg.ID, Host: &hCopy})
}

// LoadSavedHosts restores persisted remote host profiles from HostStore and loads their
// bearer tokens from the OS SecretStore. Returns the list of loaded remote host IDs.
func (c *EngineClient) LoadSavedHosts() ([]string, error) {
	if c.opts.HostStore == nil {
		return nil, nil
	}
	saved, err := c.opts.HostStore.List()
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(saved))
	for _, sh := range saved {
		if sh.Local {
			if nm := strings.TrimSpace(sh.Name); nm != "" {
				c.mu.Lock()
				if hc, ok := c.hosts[sh.ID]; ok {
					hc.cfg.Name = nm
					hc.host.Name = nm
					hc.hasCustomName = true
					hCopy := cloneHost(hc.host)
					c.mu.Unlock()
					c.emit(Event{Kind: EventHostChanged, HostID: sh.ID, Host: &hCopy})
				} else {
					c.mu.Unlock()
				}
			}
			continue
		}
		cleanURL, uerr := rpcclient.SanitizeAndValidateURL(sh.URL, false)
		tok, terr := c.opts.HostStore.LoadToken(sh.ID)
		c.AddHost(HostConfig{
			ID:               sh.ID,
			Name:             sh.Name,
			Kind:             HostRemote,
			URL:              cleanURL,
			Token:            tok,
			CertFingerprint:  sh.CertFingerprint,
			ExpectedEngineID: sh.ExpectedEngineID,
		})
		if uerr != nil {
			c.mu.Lock()
			if hc, ok := c.hosts[sh.ID]; ok {
				hc.host.ConnState = ConnTLSFailed
				hc.host.ErrorMessage = uerr.Error()
				hCopy := cloneHost(hc.host)
				c.mu.Unlock()
				c.emit(Event{Kind: EventHostChanged, HostID: sh.ID, Host: &hCopy})
			} else {
				c.mu.Unlock()
			}
		} else if terr != nil || strings.TrimSpace(tok) == "" {
			c.mu.Lock()
			if hc, ok := c.hosts[sh.ID]; ok {
				hc.host.ConnState = ConnAuthFailed
				hc.host.ErrorMessage = "bearer token missing from OS credential store; re-pair required"
				hCopy := cloneHost(hc.host)
				c.mu.Unlock()
				c.emit(Event{Kind: EventHostChanged, HostID: sh.ID, Host: &hCopy})
			} else {
				c.mu.Unlock()
			}
		} else {
			ids = append(ids, sh.ID)
		}
	}
	return ids, nil
}

// AddRemoteHost validates a remote WSS Engine endpoint (strictly wss:// with no embedded
// userinfo, query parameters, or fragments), stores its bearer token strictly in the platform
// OS SecretStore (falling back to session-only memory if unsupported), persists non-secret
// host metadata, and initiates an authenticated WSS handshake.
func (c *EngineClient) AddRemoteHost(ctx context.Context, req RemoteHostRequest) (Host, error) {
	cleanURL, err := rpcclient.SanitizeAndValidateURL(req.URL, false)
	if err != nil {
		return Host{}, err
	}
	u, _ := url.Parse(cleanURL)

	token := strings.TrimSpace(req.Token)
	if token == "" {
		return Host{}, fmt.Errorf("bearer token is required")
	}
	pin, err := rpcclient.NormalizeFingerprint(req.CertFingerprint)
	if err != nil {
		return Host{}, err
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = u.Hostname()
	}
	hostID := "remote-" + uuid.NewString()[:8]

	sessionOnly := true
	if c.opts.HostStore != nil {
		var saveErr error
		sessionOnly, saveErr = c.opts.HostStore.SaveToken(hostID, token)
		if saveErr != nil {
			return Host{}, fmt.Errorf("store host token: %w", saveErr)
		}
	}

	c.AddHost(HostConfig{
		ID:               hostID,
		Name:             name,
		Kind:             HostRemote,
		URL:              cleanURL,
		Token:            token,
		CertFingerprint:  pin,
		SessionOnlyToken: sessionOnly,
	})

	connCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()
	connErr := c.connectHost(connCtx, hostID, false)

	c.mu.Lock()
	hc, ok := c.hosts[hostID]
	var h Host
	if ok {
		h = cloneHost(hc.host)
	}
	c.mu.Unlock()

	if connErr != nil {
		// Remove failed initial pairing from store/memory unless user explicitly retries.
		_ = c.RemoveHost(context.Background(), hostID)
		return Host{}, connErr
	}
	if !ok {
		return Host{}, ErrHostNotFound
	}

	if c.opts.HostStore != nil {
		// Verify host was not concurrently removed before writing hosts.json.
		c.mu.Lock()
		_, stillPresent := c.hosts[hostID]
		c.mu.Unlock()
		if !stillPresent {
			return Host{}, ErrHostNotFound
		}
		if err := c.opts.HostStore.Upsert(SavedHost{
			ID:               hostID,
			Name:             h.Name,
			URL:              cleanURL,
			CertFingerprint:  pin,
			ExpectedEngineID: h.EngineID,
		}); err != nil {
			_ = c.RemoveHost(context.Background(), hostID)
			return Host{}, fmt.Errorf("persist remote host profile: %w", err)
		}
	}
	return h, nil
}

// RemoveHost cancels any in-flight connect, disconnects, and removes a remote host profile
// along with its stored credential.
func (c *EngineClient) RemoveHost(_ context.Context, hostID string) error {
	c.mu.Lock()
	hc, ok := c.hosts[hostID]
	if !ok {
		c.mu.Unlock()
		return ErrHostNotFound
	}
	if hc.cfg.Kind == HostLocal {
		c.mu.Unlock()
		return errors.New("local host cannot be removed")
	}
	hc.gen++
	cancelDial := hc.connectCancel
	hc.connectCancel = nil
	oldRPC := hc.rpc
	hc.rpc = nil
	delete(c.hosts, hostID)
	nextOrder := make([]string, 0, len(c.hostOrder))
	for _, id := range c.hostOrder {
		if id != hostID {
			nextOrder = append(nextOrder, id)
		}
	}
	c.hostOrder = nextOrder
	c.mu.Unlock()

	if cancelDial != nil {
		cancelDial()
	}
	if oldRPC != nil {
		_ = oldRPC.Close()
	}
	var storeErr error
	if c.opts.HostStore != nil {
		storeErr = c.opts.HostStore.Delete(hostID)
	}
	c.emit(Event{Kind: EventHostChanged, HostID: hostID})
	return storeErr
}

// DetachLocalHost cancels any in-flight local dial, closes the local RPC connection, and
// removes the local host from the active host list without deleting persisted local rename metadata.
func (c *EngineClient) DetachLocalHost(hostID string) {
	c.mu.Lock()
	hc, ok := c.hosts[hostID]
	if !ok || hc.cfg.Kind != HostLocal {
		c.mu.Unlock()
		return
	}
	hc.gen++
	cancelDial := hc.connectCancel
	hc.connectCancel = nil
	oldRPC := hc.rpc
	hc.rpc = nil
	delete(c.hosts, hostID)
	nextOrder := make([]string, 0, len(c.hostOrder))
	for _, id := range c.hostOrder {
		if id != hostID {
			nextOrder = append(nextOrder, id)
		}
	}
	c.hostOrder = nextOrder
	c.mu.Unlock()

	if cancelDial != nil {
		cancelDial()
	}
	if oldRPC != nil {
		_ = oldRPC.Close()
	}
	c.emit(Event{Kind: EventHostChanged, HostID: hostID})
}

// UpdateHostCertPin updates a remote host's explicitly verified SHA-256 certificate fingerprint
// after out-of-band user confirmation, cancels any in-flight dial with the old pin, persists
// the new pin, and reconnects.
func (c *EngineClient) UpdateHostCertPin(ctx context.Context, hostID, newFingerprint string) error {
	pin, err := rpcclient.NormalizeFingerprint(newFingerprint)
	if err != nil {
		return err
	}
	if pin == "" {
		return errors.New("certificate fingerprint is required")
	}
	c.mu.Lock()
	hc, ok := c.hosts[hostID]
	if !ok {
		c.mu.Unlock()
		return ErrHostNotFound
	}
	hc.gen++
	cancelDial := hc.connectCancel
	hc.connectCancel = nil
	hc.connecting = false
	oldRPC := hc.rpc
	hc.rpc = nil
	hc.subs = make(map[string]string)

	hc.cfg.CertFingerprint = pin
	hc.host.CertFingerprint = pin
	hc.host.ObservedCertFingerprint = ""
	if hc.host.ConnState == ConnTLSFailed {
		hc.host.ConnState = ConnOffline
		hc.host.ErrorMessage = ""
	}
	sh := SavedHost{
		ID:               hostID,
		Name:             hc.host.Name,
		URL:              hc.cfg.URL,
		CertFingerprint:  pin,
		ExpectedEngineID: hc.expectedEngineID,
	}
	isRemote := hc.cfg.Kind == HostRemote
	c.mu.Unlock()

	if cancelDial != nil {
		cancelDial()
	}
	if oldRPC != nil {
		_ = oldRPC.Close()
	}
	if isRemote && c.opts.HostStore != nil {
		if err := c.opts.HostStore.Upsert(sh); err != nil {
			return fmt.Errorf("persist updated certificate pin: %w", err)
		}
	}
	return c.ReconnectHost(ctx, hostID)
}

// ResumeAllHosts checks every configured host after app foreground/wake (e.g. iOS background resume),
// reconnects dropped or stale sockets, and restores any missing active-session subscriptions without
// disturbing permanent auth/TLS/version errors.
func (c *EngineClient) ResumeAllHosts(ctx context.Context) {
	type hostSnap struct {
		id              string
		state           ConnState
		rpc             *rpcclient.Client
		activeSessionID string
		missingSub      bool
	}
	c.mu.Lock()
	if c.closed || time.Since(c.lastResume) < time.Second {
		c.mu.Unlock()
		return
	}
	c.lastResume = time.Now()
	snaps := make([]hostSnap, 0, len(c.hostOrder))
	for _, id := range c.hostOrder {
		if hc, ok := c.hosts[id]; ok {
			missingSub := hc.activeSessionID != "" && hc.subs[hc.activeSessionID] == ""
			snaps = append(snaps, hostSnap{
				id:              id,
				state:           hc.host.ConnState,
				rpc:             hc.rpc,
				activeSessionID: hc.activeSessionID,
				missingSub:      missingSub,
			})
		}
	}

	// Register all goroutines with c.wg BEFORE releasing c.mu so Close()'s wg.Wait cannot race.
	tasks := make([]func(), 0, len(snaps))
	for _, hs := range snaps {
		hs := hs
		switch hs.state {
		case ConnOffline, ConnReconnecting:
			c.wg.Add(1)
			tasks = append(tasks, func() {
				defer c.wg.Done()
				rctx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
				defer cancel()
				_ = c.ConnectHost(rctx, hs.id)
			})
		case ConnConnected:
			if hs.rpc == nil {
				continue
			}
			c.wg.Add(1)
			tasks = append(tasks, func() {
				defer c.wg.Done()
				pctx, cancel := context.WithTimeout(c.baseCtx, 2500*time.Millisecond)
				_, err := hs.rpc.Hello(pctx, protocol.HelloParams{
					ClientName:    c.opts.ClientName,
					ClientVersion: c.opts.ClientVersion,
				})
				cancel()
				if err != nil {
					_ = hs.rpc.Close()
					rctx, rcancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
					defer rcancel()
					_ = c.ConnectHost(rctx, hs.id)
					return
				}
				// Even when Hello succeeds, restore any active-session subscription lost earlier.
				if hs.missingSub && hs.activeSessionID != "" {
					sctx, scancel := context.WithTimeout(c.baseCtx, c.opts.RPCTimeout)
					if rerr := c.reloadAndSubscribe(sctx, hs.id, hs.activeSessionID, hs.rpc); rerr == nil {
						c.emit(Event{Kind: EventSessionReloaded, HostID: hs.id, SessionID: hs.activeSessionID})
					}
					scancel()
				}
			})
		}
	}
	c.mu.Unlock()

	for _, fn := range tasks {
		go fn()
	}
}

// ParsePairingCode decodes a shoal-pair:... code into a RemoteHostRequest ready for AddRemoteHost,
// dialing address (a host or IP, host:port, or wss:// URL) on the code's port. address may be
// empty only when the code carries the host's advertised URL.
func ParsePairingCode(code, address string) (RemoteHostRequest, error) {
	p, err := protocol.DecodePairingCode(code)
	if err != nil {
		return RemoteHostRequest{}, err
	}
	u, err := p.RemoteURL(address)
	if err != nil {
		return RemoteHostRequest{}, err
	}
	return RemoteHostRequest{
		Name:            p.Name,
		URL:             u,
		Token:           p.Token,
		CertFingerprint: p.CertFingerprint,
	}, nil
}

// RefreshProviders re-probes all registered Agent adapters on hostID and updates cached host capabilities.
func (c *EngineClient) RefreshProviders(ctx context.Context, hostID string) ([]ProviderCapability, error) {
	rpc, err := c.connectedRPC(hostID)
	if err != nil {
		return nil, err
	}
	raw, err := rpc.RefreshProviders(ctx)
	if err != nil {
		return nil, err
	}
	caps := convertCapabilities(raw)
	c.applyHostProviders(hostID, caps)
	return caps, nil
}

// ConfigureProvider updates a provider's executable path override on hostID, persists it on the Engine,
// and immediately updates cached host capabilities.
func (c *EngineClient) ConfigureProvider(ctx context.Context, hostID string, provider Provider, binaryPath string) (ProviderCapability, error) {
	rpc, err := c.connectedRPC(hostID)
	if err != nil {
		return ProviderCapability{}, err
	}
	raw, err := rpc.ConfigureProvider(ctx, protocol.Provider(provider), binaryPath)
	if err != nil {
		return ProviderCapability{}, err
	}
	cap := convertCapabilities([]protocol.Capabilities{raw})[0]
	c.upsertHostProvider(hostID, cap)
	return cap, nil
}

// InstallProvider triggers the curated runtime installer for provider on hostID and updates cached host capabilities.
func (c *EngineClient) InstallProvider(ctx context.Context, hostID string, provider Provider) (ProviderCapability, error) {
	rpc, err := c.connectedRPC(hostID)
	if err != nil {
		return ProviderCapability{}, err
	}
	raw, err := rpc.InstallProvider(ctx, protocol.Provider(provider))
	if err != nil {
		return ProviderCapability{}, err
	}
	cap := convertCapabilities([]protocol.Capabilities{raw})[0]
	c.upsertHostProvider(hostID, cap)
	return cap, nil
}

func (c *EngineClient) applyHostProviders(hostID string, caps []ProviderCapability) {
	c.mu.Lock()
	hc, ok := c.hosts[hostID]
	if !ok {
		c.mu.Unlock()
		return
	}
	hc.host.Providers = caps
	hCopy := cloneHost(hc.host)
	c.mu.Unlock()
	c.emit(Event{Kind: EventHostChanged, HostID: hostID, Host: &hCopy})
}

func (c *EngineClient) upsertHostProvider(hostID string, cap ProviderCapability) {
	c.mu.Lock()
	hc, ok := c.hosts[hostID]
	if !ok {
		c.mu.Unlock()
		return
	}
	updated := false
	next := make([]ProviderCapability, len(hc.host.Providers))
	copy(next, hc.host.Providers)
	for i := range next {
		if next[i].Provider == cap.Provider {
			next[i] = cap
			updated = true
			break
		}
	}
	if !updated {
		next = append(next, cap)
	}
	hc.host.Providers = next
	hCopy := cloneHost(hc.host)
	c.mu.Unlock()
	c.emit(Event{Kind: EventHostChanged, HostID: hostID, Host: &hCopy})
}

// RemoteAccessStatus queries whether the local host's remote WSS listener is active.
func (c *EngineClient) RemoteAccessStatus(ctx context.Context, hostID string) (RemoteAccessState, error) {
	rpc, _, err := c.localRPCFor(hostID)
	if err != nil {
		return RemoteAccessState{}, err
	}
	st, err := rpc.RemoteAccessStatus(ctx)
	if err != nil {
		return RemoteAccessState{}, err
	}
	if st.RestoreError != "" {
		return RemoteAccessState{}, errors.New(st.RestoreError)
	}
	return remoteAccessState(st), nil
}

func remoteAccessState(st protocol.RemoteAccessStatus) RemoteAccessState {
	return RemoteAccessState{
		Enabled:         st.Enabled,
		RemoteURL:       st.RemoteURL,
		CertFingerprint: st.CertFingerprint,
	}
}

// SetRemoteAccess enables or disables the local host's remote WSS listener live.
func (c *EngineClient) SetRemoteAccess(ctx context.Context, hostID string, enabled bool) (RemoteAccessState, error) {
	rpc, _, err := c.localRPCFor(hostID)
	if err != nil {
		return RemoteAccessState{}, err
	}
	st, err := rpc.SetRemoteAccess(ctx, enabled, "")
	if err != nil {
		return RemoteAccessState{}, err
	}
	return remoteAccessState(st), nil
}

// CreatePairingCode ensures remote WSS access is active on the local host, creates a revocable
// device token, and encodes {name, port, token, certFingerprint} into one copyable pairing code.
// The listener accepts every address, so the device using the code chooses which one to dial.
func (c *EngineClient) CreatePairingCode(ctx context.Context, hostID, label string) (PairingCodeResult, error) {
	rpc, hostName, err := c.localRPCFor(hostID)
	if err != nil {
		return PairingCodeResult{}, err
	}
	st, err := rpc.RemoteAccessStatus(ctx)
	if err != nil {
		return PairingCodeResult{}, err
	}
	if !st.Enabled {
		st, err = rpc.SetRemoteAccess(ctx, true, "")
		if err != nil {
			return PairingCodeResult{}, err
		}
	}
	listen, err := url.Parse(st.ListenURL)
	if err != nil || listen.Port() == "" {
		return PairingCodeResult{}, errors.New("remote access URL unavailable")
	}
	port, err := strconv.Atoi(listen.Port())
	if err != nil {
		return PairingCodeResult{}, errors.New("remote access URL unavailable")
	}
	if strings.TrimSpace(label) == "" {
		label = "device-" + time.Now().Format("0102-1504")
	}
	tokRes, err := rpc.CreateToken(ctx, label)
	if err != nil {
		return PairingCodeResult{}, err
	}
	code, err := protocol.EncodePairingCode(protocol.PairingPayload{
		Name:            hostName,
		URL:             st.RemoteURL,
		Port:            port,
		Token:           tokRes.Token,
		CertFingerprint: st.CertFingerprint,
	})
	if err != nil {
		return PairingCodeResult{}, err
	}
	return PairingCodeResult{Code: code, Credential: pairedCredential(tokRes.Credential)}, nil
}

func pairedCredential(cr protocol.Credential) PairedCredential {
	return PairedCredential{
		ID:        cr.ID,
		Label:     cr.Label,
		CreatedAt: cr.CreatedAt,
		RevokedAt: cr.RevokedAt,
		Online:    cr.Online,
	}
}

// ListPairedCredentials returns per-device credentials issued by the local host.
func (c *EngineClient) ListPairedCredentials(ctx context.Context, hostID string) ([]PairedCredential, error) {
	rpc, _, err := c.localRPCFor(hostID)
	if err != nil {
		return nil, err
	}
	creds, err := rpc.ListTokens(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]PairedCredential, 0, len(creds))
	for _, cr := range creds {
		out = append(out, pairedCredential(cr))
	}
	return out, nil
}

// RevokePairedCredential immediately revokes credentialID and disconnects any active clients using it.
func (c *EngineClient) RevokePairedCredential(ctx context.Context, hostID, credentialID string) error {
	rpc, _, err := c.localRPCFor(hostID)
	if err != nil {
		return err
	}
	return rpc.RevokeToken(ctx, credentialID)
}

func (c *EngineClient) localRPCFor(hostID string) (*rpcclient.Client, string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	hc, ok := c.hosts[hostID]
	if !ok {
		return nil, "", ErrHostNotFound
	}
	if hc.cfg.Kind != HostLocal {
		return nil, "", errors.New("sharing is only available on the local host")
	}
	if hc.rpc == nil || hc.host.ConnState != ConnConnected {
		return nil, "", ErrHostOffline
	}
	return hc.rpc, hc.host.Name, nil
}

// RenameHost updates a local or remote host's display name and persists it to HostStore.
func (c *EngineClient) RenameHost(hostID, name string) error {
	trimmed := strings.TrimSpace(name)

	c.mu.Lock()
	hc, ok := c.hosts[hostID]
	if !ok {
		c.mu.Unlock()
		return ErrHostNotFound
	}
	isLocal := hc.cfg.Kind == HostLocal
	if trimmed == "" {
		if !isLocal {
			c.mu.Unlock()
			return errors.New("host name cannot be empty")
		}
		trimmed = defaultLocalHostName()
	}
	saved := SavedHost{
		ID:               hostID,
		Name:             trimmed,
		Local:            isLocal,
		URL:              hc.cfg.URL,
		CertFingerprint:  hc.cfg.CertFingerprint,
		ExpectedEngineID: hc.expectedEngineID,
	}
	if isLocal {
		saved.URL = ""
		saved.CertFingerprint = ""
		saved.ExpectedEngineID = ""
	}
	store := c.opts.HostStore
	c.mu.Unlock()

	if store != nil {
		if err := store.Upsert(saved); err != nil {
			return fmt.Errorf("persist host rename: %w", err)
		}
	}

	c.mu.Lock()
	hc, ok = c.hosts[hostID]
	if !ok {
		c.mu.Unlock()
		return ErrHostNotFound
	}
	hc.cfg.Name = trimmed
	hc.host.Name = trimmed
	hc.hasCustomName = true
	hCopy := cloneHost(hc.host)
	c.mu.Unlock()

	c.emit(Event{Kind: EventHostChanged, HostID: hostID, Host: &hCopy})
	return nil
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
	return c.connectHostInstance(ctx, hostID, nil, scheduleRetryOnErr)
}

func (c *EngineClient) connectHostInstance(ctx context.Context, hostID string, expectedHC *hostConn, scheduleRetryOnErr bool) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errors.New("client closed")
	}
	hc, ok := c.hosts[hostID]
	if !ok || (expectedHC != nil && hc != expectedHC) {
		c.mu.Unlock()
		return ErrHostNotFound
	}
	if hc.connecting {
		c.mu.Unlock()
		// A manual dial may still fail. Keep the background retry loop alive
		// until the host actually transitions to connected or terminal.
		if expectedHC != nil {
			return errors.New("connection attempt in progress")
		}
		return nil
	}
	targetHC := hc
	dialCtx, dialCancel := context.WithCancel(ctx)
	myGen := hc.gen
	hc.connecting = true
	hc.connectCancel = dialCancel
	cfg := hc.cfg
	oldRPC := hc.rpc
	hc.rpc = nil
	hc.subs = make(map[string]string)
	expectedEngineID := hc.expectedEngineID
	if hc.host.ConnState != ConnReconnecting {
		hc.host.ConnState = ConnConnecting
	}
	if hc.host.ConnState != ConnReconnecting {
		hc.host.ErrorMessage = ""
	}
	hConnecting := cloneHost(hc.host)
	c.mu.Unlock()

	defer func() {
		dialCancel()
		c.mu.Lock()
		if cur, ok := c.hosts[hostID]; ok && cur == targetHC && cur.gen == myGen {
			cur.connecting = false
			cur.connectCancel = nil
		}
		c.mu.Unlock()
	}()

	if hConnecting.ConnState != ConnReconnecting {
		c.emit(Event{Kind: EventHostChanged, HostID: hostID, Host: &hConnecting})
	}

	if oldRPC != nil {
		_ = oldRPC.Close()
	}

	wsURL, token := cfg.URL, cfg.Token
	if cfg.ResolveEndpoint != nil {
		var err error
		wsURL, token, err = cfg.ResolveEndpoint(dialCtx)
		if err != nil {
			c.markConnectFailureGen(hostID, targetHC, myGen, err, scheduleRetryOnErr)
			return err
		}
	}
	if strings.TrimSpace(wsURL) == "" {
		err := errors.New("engine endpoint URL is empty")
		c.markConnectFailureGen(hostID, targetHC, myGen, err, scheduleRetryOnErr)
		return err
	}

	start := time.Now()
	rpc, err := rpcclient.DialWithOptions(dialCtx, wsURL, rpcclient.DialOptions{
		Token:           token,
		CertFingerprint: cfg.CertFingerprint,
		RootCAs:         cfg.RootCAs,
	})
	if err != nil {
		c.markConnectFailureGen(hostID, targetHC, myGen, err, scheduleRetryOnErr)
		return err
	}

	hello, err := rpc.Hello(dialCtx, protocol.HelloParams{
		ProtocolMajor: protocol.ProtocolMajor,
		ProtocolMinor: protocol.ProtocolMinor,
		ClientName:    c.opts.ClientName,
		ClientVersion: c.opts.ClientVersion,
	})
	if err != nil {
		_ = rpc.Close()
		c.markConnectFailureGen(hostID, targetHC, myGen, err, scheduleRetryOnErr)
		return err
	}
	if expectedEngineID != "" && hello.EngineID != "" && expectedEngineID != hello.EngineID {
		_ = rpc.Close()
		err := fmt.Errorf("%w (%s -> %s)", ErrEngineIdentityChanged, expectedEngineID, hello.EngineID)
		c.markConnectFailureGen(hostID, targetHC, myGen, err, false)
		return err
	}

	if hello.ProtocolMinor < protocol.ProtocolMinor {
		_ = rpc.Close()
		err = fmt.Errorf("%w: requires %d.%d", rpcclient.ErrVersionMismatch, protocol.ProtocolMajor, protocol.ProtocolMinor)
		c.markConnectFailureGen(hostID, targetHC, myGen, err, false)
		return err
	}
	wss, err := rpc.ListWorkspaces(dialCtx)
	if err != nil {
		_ = rpc.Close()
		c.markConnectFailureGen(hostID, targetHC, myGen, err, scheduleRetryOnErr)
		return err
	}
	var sessList []protocol.Session
	seenIDs := map[string]bool{}
	for offset := 0; ; offset += 200 {
		var page []protocol.Session
		page, err = rpc.ListSessions(dialCtx, protocol.SessionListParams{Limit: 200, Offset: offset})
		if err != nil {
			break
		}
		for _, s := range page {
			if !seenIDs[s.ID] {
				sessList = append(sessList, s)
				seenIDs[s.ID] = true
			}
		}
		if len(page) < 200 {
			break
		}
	}
	var organization protocol.Organization
	if err == nil {
		err = rpc.Call(dialCtx, protocol.MethodOrganizationGet, struct{}{}, &organization)
	}
	if err != nil {
		_ = rpc.Close()
		c.markConnectFailureGen(hostID, targetHC, myGen, err, scheduleRetryOnErr)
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
	if !ok || hc != targetHC || hc.gen != myGen {
		c.mu.Unlock()
		_ = rpc.Close()
		return context.Canceled
	}
	prevRPC := hc.rpc
	hc.rpc = rpc
	hc.subs = make(map[string]string)
	persistIdentity := false
	if hello.EngineID != "" {
		if hc.expectedEngineID == "" && hc.cfg.Kind == HostRemote {
			persistIdentity = true
		}
		hc.expectedEngineID = hello.EngineID
	}
	hc.organization = organization
	hc.host.EngineID = hello.EngineID
	hc.host.Address = wsURL
	hc.host.OS = formatHostOS(hello.OS, hello.Arch)
	hc.host.EngineVersion = fmt.Sprintf("v%d.%d", hello.ProtocolMajor, hello.ProtocolMinor)
	hc.host.SupportsComposer = hello.ProtocolMinor >= protocol.ComposerMinor
	hc.host.SupportsProviderSwitch = hello.ProtocolMinor >= protocol.ProviderSwitchMinor
	hc.host.SupportsPanel = hello.ProtocolMinor >= protocol.PanelMinor
	hc.host.SupportsWorktreeCleanup = hello.ProtocolMinor >= protocol.WorktreeCleanupMinor
	hc.host.SupportsSessionLocations = hello.ProtocolMinor >= protocol.SessionLocationMinor
	hc.host.SupportsDelegation = hello.ProtocolMinor >= protocol.DelegationMinor
	hc.host.ConnState = ConnConnected
	hc.host.LatencyMS = latencyMS
	hc.host.ErrorMessage = ""
	hc.host.ObservedCertFingerprint = ""
	hc.host.LastSyncedAt = now
	hc.host.Providers = convertCapabilities(hello.Providers)
	if !hc.hasCustomName && hc.cfg.Kind == HostRemote && hello.Hostname != "" {
		hc.host.Name = hello.Hostname
	}
	savedRemote := SavedHost{
		ID:               hostID,
		Name:             hc.host.Name,
		URL:              hc.cfg.URL,
		CertFingerprint:  hc.cfg.CertFingerprint,
		ExpectedEngineID: hc.expectedEngineID,
	}

	c.replaceWorkspacesLocked(hc, wss)
	c.mergeSessionsLocked(hc, sessList)

	activeSessID := hc.activeSessionID
	var watchedPanelIDs []string
	for sid, n := range hc.panelWatched {
		if n > 0 && sid != activeSessID {
			watchedPanelIDs = append(watchedPanelIDs, sid)
		}
	}
	var activeTurnSessIDs []string
	for _, sid := range hc.sessionOrder {
		if sc := hc.sessions[sid]; sc != nil && sessionHasBackgroundWork(sc.session) && sid != activeSessID {
			activeTurnSessIDs = append(activeTurnSessIDs, sid)
			if len(activeTurnSessIDs) >= maxBackgroundSubs {
				break
			}
		}
	}
	hConnected := cloneHost(hc.host)
	// Register readEventsLoop under c.mu so Close()'s wg.Wait cannot race.
	c.wg.Add(1)
	c.mu.Unlock()

	if prevRPC != nil && prevRPC != rpc {
		_ = prevRPC.Close()
	}
	if persistIdentity && c.opts.HostStore != nil {
		// Re-check instance + generation before writing so a removed host is never resurrected.
		c.mu.Lock()
		stillSame := c.hosts[hostID] == targetHC && targetHC.gen == myGen
		c.mu.Unlock()
		if stillSame {
			_ = c.opts.HostStore.Upsert(savedRemote)
		}
	}

	// Start reading session.event notifications for this connection.
	go func() {
		defer c.wg.Done()
		c.readEventsLoop(hostID, targetHC, rpc)
	}()

	c.emit(Event{Kind: EventHostChanged, HostID: hostID, Host: &hConnected})

	// Resync active session and re-subscribe background active turns with a fresh RPC timeout
	// so slow directory fetches never starve post-connect subscription recovery.
	if activeSessID != "" {
		subCtx, subCancel := context.WithTimeout(c.baseCtx, c.opts.RPCTimeout)
		if err := c.reloadAndSubscribe(subCtx, hostID, activeSessID, rpc); err == nil {
			c.emit(Event{Kind: EventSessionReloaded, HostID: hostID, SessionID: activeSessID})
		}
		subCancel()
	}
	for _, sid := range watchedPanelIDs {
		subCtx, subCancel := context.WithTimeout(c.baseCtx, c.opts.RPCTimeout)
		if err := c.reloadAndSubscribe(subCtx, hostID, sid, rpc); err == nil {
			c.emit(Event{Kind: EventSessionReloaded, HostID: hostID, SessionID: sid})
		}
		subCancel()
	}
	for _, sid := range activeTurnSessIDs {
		subCtx, subCancel := context.WithTimeout(c.baseCtx, c.opts.RPCTimeout)
		_ = c.subscribeSessionLockedRPC(subCtx, hostID, sid, rpc)
		subCancel()
	}
	return nil
}

func (c *EngineClient) markConnectFailureGen(hostID string, targetHC *hostConn, gen uint64, err error, scheduleRetry bool) {
	c.mu.Lock()
	hc, ok := c.hosts[hostID]
	if !ok || hc != targetHC || hc.gen != gen {
		c.mu.Unlock()
		return
	}
	prevState, prevError := hc.host.ConnState, hc.host.ErrorMessage
	shouldStartLoop := false
	hc.host.ObservedCertFingerprint = ""
	var mismatch *rpcclient.CertMismatchError
	switch {
	case errors.As(err, &mismatch):
		hc.host.ConnState = ConnTLSFailed
		hc.host.ObservedCertFingerprint = mismatch.Actual
	case errors.Is(err, rpcclient.ErrTLSVerifyFailed), errors.Is(err, rpcclient.ErrPlaintextRefused), errors.Is(err, rpcclient.ErrRedirectRefused):
		hc.host.ConnState = ConnTLSFailed
	case errors.Is(err, rpcclient.ErrVersionMismatch):
		hc.host.ConnState = ConnVersionMismatch
	case errors.Is(err, rpcclient.ErrAuthFailed), errors.Is(err, ErrEngineIdentityChanged):
		hc.host.ConnState = ConnAuthFailed
	case (scheduleRetry || hc.reconnecting) && !c.closed:
		// Includes transient network errors and HTTP 429 rate-limit cooldowns.
		hc.host.ConnState = ConnReconnecting
		if !hc.reconnecting {
			hc.reconnecting = true
			shouldStartLoop = true
			c.wg.Add(1)
		}
	default:
		hc.host.ConnState = ConnOffline
	}
	hc.host.ErrorMessage = err.Error()
	hCopy := cloneHost(hc.host)
	c.mu.Unlock()
	if prevState != hCopy.ConnState || prevError != hCopy.ErrorMessage {
		c.emit(Event{Kind: EventHostChanged, HostID: hostID, Host: &hCopy})
	}
	if shouldStartLoop {
		go func() {
			defer c.wg.Done()
			c.reconnectLoop(hostID, targetHC)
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

func (c *EngineClient) ActivateSession(key SessionKey) {
	var (
		rpc   *rpcclient.Client
		subID string
	)
	c.mu.Lock()
	if hc := c.hosts[key.HostID]; hc != nil && hc.sessions[key.SessionID] != nil {
		prev := hc.activeSessionID
		if prev != "" && prev != key.SessionID && hc.panelWatched[prev] == 0 {
			if sc := hc.sessions[prev]; sc != nil && !sessionHasBackgroundWork(sc.session) {
				subID = hc.subs[prev]
				delete(hc.subs, prev)
				rpc = hc.rpc
			}
		}
		hc.activeSessionID = key.SessionID
	}
	c.mu.Unlock()
	if rpc != nil && subID != "" {
		go func() {
			ctx, cancel := context.WithTimeout(c.baseCtx, 2*time.Second)
			defer cancel()
			_ = rpc.Unsubscribe(ctx, subID)
		}()
	}
}

func (c *EngineClient) SessionDetail(key SessionKey) (Session, []Item, []DiffFile, error) {
	return c.sessionDetail(key, true)
}
func (c *EngineClient) PanelDetail(key SessionKey) (Session, []Item, error) {
	sess, items, _, err := c.sessionDetail(key, false)
	if rpc, e := c.connectedRPC(key.HostID); e == nil {
		if sub := c.claimIdleSubscription(key.HostID, key.SessionID, rpc); sub != "" {
			ctx, cancel := context.WithTimeout(c.baseCtx, 2*time.Second)
			defer cancel()
			_ = rpc.Unsubscribe(ctx, sub)
		}
	}
	return sess, items, err
}

// WatchPanelSession keeps a side-chat or subagent session subscribed while open in a panel tab
// (mirroring Zeron's lanes.watch) and returns an idempotent cleanup that releases the watch.
func (c *EngineClient) WatchPanelSession(key SessionKey) func() {
	if key.HostID == "" || key.SessionID == "" {
		return func() {}
	}
	c.mu.Lock()
	if hc := c.hosts[key.HostID]; hc != nil {
		if hc.panelWatched == nil {
			hc.panelWatched = make(map[string]int)
		}
		hc.panelWatched[key.SessionID]++
	}
	c.mu.Unlock()

	released := false
	return func() {
		var (
			rpc   *rpcclient.Client
			subID string
		)
		c.mu.Lock()
		if released {
			c.mu.Unlock()
			return
		}
		released = true
		if hc := c.hosts[key.HostID]; hc != nil {
			if n := hc.panelWatched[key.SessionID]; n <= 1 {
				delete(hc.panelWatched, key.SessionID)
				if hc.rpc != nil && hc.activeSessionID != key.SessionID {
					if sc := hc.sessions[key.SessionID]; sc != nil && !sessionHasBackgroundWork(sc.session) {
						subID = hc.subs[key.SessionID]
						delete(hc.subs, key.SessionID)
						rpc = hc.rpc
					}
				}
			} else {
				hc.panelWatched[key.SessionID] = n - 1
			}
		}
		c.mu.Unlock()
		if rpc != nil && subID != "" {
			go func() {
				ctx, cancel := context.WithTimeout(c.baseCtx, 2*time.Second)
				defer cancel()
				_ = rpc.Unsubscribe(ctx, subID)
			}()
		}
	}
}
func (c *EngineClient) PanelSnapshot(key SessionKey) (Session, []Item, []DiffFile, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	hc, ok := c.hosts[key.HostID]
	if !ok {
		return Session{}, nil, nil, ErrHostNotFound
	}
	sc, ok := hc.sessions[key.SessionID]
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

func (c *EngineClient) sessionDetail(key SessionKey, activate bool) (Session, []Item, []DiffFile, error) {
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
	if activate && prevActive != "" && prevActive != key.SessionID {
		if prevSC := hc.sessions[prevActive]; prevSC != nil && hc.panelWatched[prevActive] == 0 && !sessionHasBackgroundWork(prevSC.session) {
			prevSubID = hc.subs[prevActive]
			delete(hc.subs, prevActive)
		}
	}
	if activate {
		hc.activeSessionID = key.SessionID
	}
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

	return c.PanelSnapshot(key)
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

func (c *EngineClient) RenameWorkspace(ctx context.Context, hostID, workspaceID, name string) (Workspace, error) {
	return c.updateWorkspace(ctx, hostID, protocol.WorkspaceUpdateParams{
		WorkspaceID: workspaceID,
		Name:        &name,
	})
}

func (c *EngineClient) SetWorkspaceIcon(ctx context.Context, hostID, workspaceID, icon string) (Workspace, error) {
	return c.updateWorkspace(ctx, hostID, protocol.WorkspaceUpdateParams{
		WorkspaceID: workspaceID,
		Icon:        &icon,
	})
}

func (c *EngineClient) SetWorkspacePiTrust(ctx context.Context, hostID, workspaceID string, trust protocol.ProjectTrust) (Workspace, error) {
	return c.updateWorkspace(ctx, hostID, protocol.WorkspaceUpdateParams{
		WorkspaceID: workspaceID,
		PiTrust:     &trust,
	})
}

func (c *EngineClient) ProjectTrustCheck(ctx context.Context, hostID string, params protocol.ProjectTrustCheckParams) (protocol.ProjectTrustStatus, error) {
	rpc, err := c.connectedRPC(hostID)
	if err != nil {
		return protocol.ProjectTrustStatus{}, err
	}
	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()
	var st protocol.ProjectTrustStatus
	if err := rpc.Call(callCtx, protocol.MethodProjectTrustCheck, params, &st); err != nil {
		return protocol.ProjectTrustStatus{}, mapRPCError(err)
	}
	return st, nil
}

func (c *EngineClient) updateWorkspace(ctx context.Context, hostID string, params protocol.WorkspaceUpdateParams) (Workspace, error) {
	rpc, err := c.connectedRPC(hostID)
	if err != nil {
		return Workspace{}, err
	}
	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()

	pws, err := rpc.UpdateWorkspace(callCtx, params)
	if err != nil {
		return Workspace{}, mapRPCError(err)
	}
	wss, listErr := rpc.ListWorkspaces(callCtx)

	c.mu.Lock()
	hc, ok := c.hosts[hostID]
	var hCopy Host
	ws := convertProtocolWorkspace(hostID, pws)
	if ok {
		if listErr == nil {
			c.replaceWorkspacesLocked(hc, wss)
		} else if existing, exists := hc.workspaces[params.WorkspaceID]; exists {
			existing.Name = ws.Name
			existing.Icon = ws.Icon
			existing.PiTrust = ws.PiTrust
			hc.workspaces[params.WorkspaceID] = existing
		}
		hCopy = cloneHost(hc.host)
	}
	c.mu.Unlock()

	if ok {
		c.emit(Event{Kind: EventHostChanged, HostID: hostID, Host: &hCopy})
	}
	return ws, nil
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

func (c *EngineClient) CreateSessionAsync(ctx context.Context, hostID, workspaceID string, provider Provider, model string, done func(Session, []Item, []DiffFile, error)) {
	c.CreateSessionAtAsync(ctx, hostID, workspaceID, provider, model, SessionLocation{}, done)
}

func (c *EngineClient) CreateSessionAtAsync(ctx context.Context, hostID, workspaceID string, provider Provider, model string, location SessionLocation, done func(Session, []Item, []DiffFile, error)) {
	go func() {
		sess, err := c.CreateSessionAt(ctx, hostID, workspaceID, provider, model, location)
		var items []Item
		var diffs []DiffFile
		if err == nil {
			var rpc *rpcclient.Client
			rpc, err = c.connectedRPC(hostID)
			if err == nil {
				loadCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
				err = c.reloadAndSubscribe(loadCtx, hostID, sess.ID, rpc)
				cancel()
			}
			if err == nil {
				sess, items, diffs, err = c.PanelSnapshot(sess.Key())
			}
		}
		if done != nil {
			done(sess, items, diffs, mapRPCError(err))
		}
	}()
}

func (c *EngineClient) CreateSession(ctx context.Context, hostID, workspaceID string, provider Provider, model string) (Session, error) {
	return c.CreateSessionAt(ctx, hostID, workspaceID, provider, model, SessionLocation{})
}

func (c *EngineClient) Worktrees(ctx context.Context, hostID, workspaceID string) ([]Worktree, error) {
	rpc, err := c.connectedRPC(hostID)
	if err != nil {
		return nil, err
	}
	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()
	var trees []protocol.Worktree
	if err := rpc.Call(callCtx, protocol.MethodWorkspaceWorktrees, map[string]string{"workspace_id": workspaceID}, &trees); err != nil {
		return nil, mapRPCError(err)
	}
	out := make([]Worktree, len(trees))
	for i, tree := range trees {
		out[i] = Worktree{Head: tree.Head, Repository: tree.Repository, Path: tree.Path, Branch: tree.Branch, Branches: tree.Branches}
	}
	return out, nil
}

func toClientCleanupSettings(in protocol.WorktreeCleanupSettings) WorktreeCleanupSettings {
	return WorktreeCleanupSettings{
		DeleteOnSessionDelete: in.DeleteOnSessionDelete,
		DeleteMerged:          in.DeleteMerged,
		DeleteInactive:        in.DeleteInactive,
		InactiveDays:          in.InactiveDays,
		KeepDirtyWorktrees:    in.KeepDirtyWorktrees,
	}
}

func toProtocolCleanupSettings(in WorktreeCleanupSettings) protocol.WorktreeCleanupSettings {
	return protocol.WorktreeCleanupSettings{
		DeleteOnSessionDelete: in.DeleteOnSessionDelete,
		DeleteMerged:          in.DeleteMerged,
		DeleteInactive:        in.DeleteInactive,
		InactiveDays:          in.InactiveDays,
		KeepDirtyWorktrees:    in.KeepDirtyWorktrees,
	}
}

func (c *EngineClient) WorktreeCleanupSettings(ctx context.Context, hostID string) (WorktreeCleanupSettings, error) {
	rpc, err := c.connectedRPC(hostID)
	if err != nil {
		return WorktreeCleanupSettings{}, err
	}
	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()
	var out protocol.WorktreeCleanupSettings
	if err := rpc.Call(callCtx, protocol.MethodWorktreeCleanupGet, nil, &out); err != nil {
		return WorktreeCleanupSettings{}, mapRPCError(err)
	}
	return toClientCleanupSettings(out), nil
}

func (c *EngineClient) SetWorktreeCleanupSettings(ctx context.Context, hostID string, settings WorktreeCleanupSettings) (WorktreeCleanupSettings, error) {
	rpc, err := c.connectedRPC(hostID)
	if err != nil {
		return WorktreeCleanupSettings{}, err
	}
	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()
	var out protocol.WorktreeCleanupSettings
	if err := rpc.Call(callCtx, protocol.MethodWorktreeCleanupSet, toProtocolCleanupSettings(settings), &out); err != nil {
		return WorktreeCleanupSettings{}, mapRPCError(err)
	}
	return toClientCleanupSettings(out), nil
}

func (c *EngineClient) RunWorktreeCleanup(ctx context.Context, hostID string) (WorktreeCleanupResult, error) {
	rpc, err := c.connectedRPC(hostID)
	if err != nil {
		return WorktreeCleanupResult{}, err
	}
	callCtx, cancel := withDefaultTimeout(ctx, 2*time.Minute)
	defer cancel()
	var out protocol.WorktreeCleanupResult
	if err := rpc.Call(callCtx, protocol.MethodWorktreeCleanupRun, nil, &out); err != nil {
		return WorktreeCleanupResult{}, mapRPCError(err)
	}
	return WorktreeCleanupResult{
		Removed:       out.Removed,
		SkippedDirty:  out.SkippedDirty,
		SkippedActive: out.SkippedActive,
	}, nil
}

func (c *EngineClient) CreateSessionAt(ctx context.Context, hostID, workspaceID string, provider Provider, model string, location SessionLocation) (Session, error) {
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
	if location.ForkFrom != "" && !hc.host.SupportsPanel {
		c.mu.Unlock()
		return Session{}, errors.New("update the Engine to fork conversations")
	}
	if location != (SessionLocation{}) && !hc.host.SupportsSessionLocations {
		c.mu.Unlock()
		return Session{}, errors.New("update the Engine to choose a conversation location")
	}
	if location.NoProject {
		workspaceID = ""
	} else if workspaceID == "" && len(hc.workspaceOrder) > 0 {
		workspaceID = hc.workspaceOrder[0]
	}
	if provider == "" {
		provider = pickDefaultProvider(hc.host.Providers)
	}
	c.mu.Unlock()

	if workspaceID == "" && !location.NoProject {
		return Session{}, ErrWorkspaceRequired
	}

	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()

	psess, err := rpc.CreateSession(callCtx, protocol.SessionCreateParams{
		WorkspaceID:         workspaceID,
		Provider:            protocol.Provider(provider),
		Model:               model,
		NewWorktree:         location.NewWorktree,
		WorktreePath:        location.WorktreePath,
		WorktreeBase:        location.WorktreeBase,
		ForkFrom:            location.ForkFrom,
		SideParentSessionID: location.SideParentSessionID,
	})
	if err != nil {
		return Session{}, mapRPCError(err)
	}

	return c.rememberCreatedSession(hostID, psess), nil
}

// ListSideChats queries side chats attached to parent on demand from the Engine
// and caches their metadata locally for live event updates without polluting the main sidebar list.
func (c *EngineClient) ListSideChats(ctx context.Context, parent SessionKey) ([]Session, error) {
	if parent.HostID == "" || parent.SessionID == "" {
		return nil, nil
	}
	rpc, err := c.connectedRPC(parent.HostID)
	if err != nil {
		return nil, err
	}
	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()
	const pageSize = 100
	var list []protocol.Session
	seen := make(map[string]bool)
	for offset := 0; ; offset += pageSize {
		page, err := rpc.ListSessions(callCtx, protocol.SessionListParams{SideParentSessionID: parent.SessionID, Limit: pageSize, Offset: offset})
		if err != nil {
			return nil, err
		}
		for _, item := range page {
			if !seen[item.ID] {
				seen[item.ID] = true
				list = append(list, item)
			}
		}
		if len(page) < pageSize {
			break
		}
	}
	// A paginated snapshot cannot establish deletion. Session deletion and
	// subscription teardown own removal, including concurrent creations.
	out := make([]Session, 0, len(list))
	c.mu.Lock()
	defer c.mu.Unlock()
	hc := c.hosts[parent.HostID]
	if hc == nil || hc.rpc != rpc {
		return nil, ErrHostOffline
	}
	for _, ps := range list {
		if cached := hc.sessions[ps.ID]; cached != nil && ps.LastSeq < cached.lastAppliedSeq {
			out = append(out, cached.session)
			continue
		}
		sess := convertProtocolSession(parent.HostID, ps)
		if hc != nil {
			if existing, ok := hc.sessions[ps.ID]; ok {
				sess.Draft = existing.session.Draft
				if ps.LastSeq < existing.titleSeq {
					sess.Title = existing.session.Title
					sess.GitHub = existing.session.GitHub
				} else {
					existing.titleSeq = ps.LastSeq
				}
				if existing.failedSeq > 0 && sess.State == SessionIdle && ps.LastSeq <= existing.failedUpTo {
					sess.State = SessionError
					sess.ErrorSeq = existing.failedSeq
					sess.ErrorMessage = existing.failedErr
				} else if sess.State != SessionIdle || ps.LastSeq > existing.failedUpTo {
					existing.failedSeq = 0
					existing.failedUpTo = 0
					existing.failedErr = ""
				}
				existing.session = sess
			} else {
				hc.sessions[ps.ID] = &sessionCache{
					session:          sess,
					itemByID:         make(map[string]*Item),
					lastAppliedSeq:   ps.LastSeq,
					titleSeq:         ps.LastSeq,
					pendingApprovals: make(map[string]bool),
				}
				// Subagent children are listed with their parent's side chats. A child first
				// cached here joins the session order as a snapshot of an unknown session would
				// make it; a reload of the child still in flight finds the cache and skips that.
				if ps.SideParentSessionID == "" {
					hc.sessionOrder = append([]string{ps.ID}, hc.sessionOrder...)
				}
			}
		}
		out = append(out, sess)
	}
	return out, nil
}

func (c *EngineClient) Delegate(ctx context.Context, parent SessionKey, opts DelegationOptions) (Session, error) {
	c.mu.Lock()
	hc, ok := c.hosts[parent.HostID]
	if !ok {
		c.mu.Unlock()
		return Session{}, ErrHostNotFound
	}
	if hc.host.ConnState != ConnConnected || hc.rpc == nil {
		c.mu.Unlock()
		return Session{}, ErrHostOffline
	}
	if !hc.host.SupportsDelegation {
		c.mu.Unlock()
		return Session{}, errors.New("update the Engine to delegate tasks")
	}
	rpc := hc.rpc
	c.mu.Unlock()

	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()
	var child protocol.Session
	if err := rpc.Call(callCtx, protocol.MethodSessionDelegate, protocol.DelegateParams{
		PermissionMode: protocol.PermissionMode(opts.PermissionMode), ParentSessionID: parent.SessionID, Provider: protocol.Provider(opts.Provider),
		Model: opts.Model, Task: opts.Task, NewWorktree: opts.NewWorktree,
	}, &child); err != nil {
		return Session{}, mapRPCError(err)
	}
	sess := c.rememberCreatedSession(parent.HostID, child)
	// Subscribe after creation so child updates are visible in the parent view.
	// SessionDetail and reconnect can reload the child if the host disconnects now.
	_ = c.reloadAndSubscribe(callCtx, parent.HostID, child.ID, rpc)
	return sess, nil
}

func (c *EngineClient) rememberCreatedSession(hostID string, psess protocol.Session) Session {
	sess := convertProtocolSession(hostID, psess)
	c.mu.Lock()
	if hc, ok := c.hosts[hostID]; ok {
		if current := hc.sessions[sess.ID]; current != nil && current.loaded && current.lastAppliedSeq >= psess.LastSeq {
			sess = current.session
			c.mu.Unlock()
			return sess
		} else if current == nil && sess.SideParentSessionID == "" {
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
	return sess
}

func (c *EngineClient) DeleteSession(ctx context.Context, key SessionKey) error {
	c.mu.Lock()
	hc, ok := c.hosts[key.HostID]
	if !ok {
		c.mu.Unlock()
		return ErrHostNotFound
	}
	if hc.host.ConnState != ConnConnected || hc.rpc == nil {
		c.mu.Unlock()
		return ErrHostOffline
	}
	rpc := hc.rpc
	subID := hc.subs[key.SessionID]
	c.mu.Unlock()

	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()

	if err := rpc.DeleteSession(callCtx, key.SessionID); err != nil {
		return mapRPCError(err)
	}
	if subID != "" {
		unsubCtx, unsubCancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = rpc.Unsubscribe(unsubCtx, subID)
		unsubCancel()
	}

	var hostCopy Host
	c.mu.Lock()
	if hc2, ok := c.hosts[key.HostID]; ok {
		removed := map[string]struct{}{key.SessionID: {}}
		for id, sc := range hc2.sessions {
			if sc != nil && (sc.session.ParentSessionID == key.SessionID || sc.session.SideParentSessionID == key.SessionID) {
				removed[id] = struct{}{}
			}
		}
		for id := range removed {
			delete(hc2.sessions, id)
			delete(hc2.subs, id)
			delete(hc2.panelWatched, id)
		}
		filtered := hc2.sessionOrder[:0]
		for _, id := range hc2.sessionOrder {
			if _, gone := removed[id]; !gone {
				filtered = append(filtered, id)
			}
		}
		hc2.sessionOrder = filtered
		hostCopy = cloneHost(hc2.host)
	}
	c.mu.Unlock()

	c.emit(Event{Kind: EventHostChanged, HostID: key.HostID, Host: &hostCopy})
	return nil
}

func (c *EngineClient) SendMessageAsync(ctx context.Context, key SessionKey, content string, opts SendOptions, done func(error)) {
	go func() {
		err := c.SendMessage(ctx, key, content, opts)
		if done != nil {
			done(err)
		}
	}()
}

func (c *EngineClient) SendMessage(ctx context.Context, key SessionKey, content string, opts SendOptions) error {
	content = strings.TrimSpace(content)
	if content == "" && len(opts.Attachments) == 0 {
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
	// Waiting on background subagents does not block the user from starting a new parent turn.
	// A stable request ID may replay a request whose accepted response was lost;
	// let the Engine's deduplication check run before rejecting its busy session.
	if opts.RequestID == "" && (sc.session.State == SessionRunning || sc.session.State == SessionWaitingApproval || len(sc.pendingApprovals) > 0) {
		c.mu.Unlock()
		return ErrSessionBusy
	}
	var provider protocol.Provider
	if opts.Provider != "" && opts.Provider != sc.session.Provider {
		if !hc.host.SupportsProviderSwitch {
			c.mu.Unlock()
			return errors.New("update the Engine to switch Agent providers in an existing conversation")
		}
		provider = protocol.Provider(opts.Provider)
	}
	if len(opts.Attachments) > 0 && !hc.host.SupportsComposer {
		c.mu.Unlock()
		return errors.New("update the Engine to send attachments")
	}
	needSub := hc.subs[key.SessionID] == ""
	c.mu.Unlock()
	timeout := c.opts.RPCTimeout
	// Allow for upload time over a remote connection. Explicit caller deadlines still win.
	for _, f := range opts.Attachments {
		timeout += time.Duration(len(f.Data)) * time.Second / (512 << 10)
	}
	callCtx, cancel := withDefaultTimeout(ctx, timeout)
	defer cancel()
	if needSub {
		if err := c.reloadAndSubscribe(callCtx, key.HostID, key.SessionID, rpc); err != nil {
			return mapRPCError(err)
		}
	}

	requestID := opts.RequestID
	if requestID == "" {
		requestID = "req-" + uuid.NewString()
	}
	started, err := rpc.StartTurn(callCtx, protocol.TurnStartParams{
		SessionID:       key.SessionID,
		Provider:        provider,
		RequestID:       requestID,
		Input:           protocol.TurnInput{Text: content, Attachments: opts.Attachments},
		Model:           opts.Model,
		PermissionMode:  protocol.PermissionMode(opts.PermissionMode),
		ReasoningEffort: opts.ReasoningEffort,
	})
	if err != nil {
		return mapRPCError(err)
	}

	c.mu.Lock()
	if hc, ok := c.hosts[key.HostID]; ok {
		if sc, ok := hc.sessions[key.SessionID]; ok {
			if !opts.PreserveDraft {
				sc.session.Draft = ""
			}
		}
	}
	c.mu.Unlock()
	if opts.OnStarted != nil {
		opts.OnStarted(key, started.Turn.ID)
	}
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

func (c *EngineClient) ClearDraftIfMatch(key SessionKey, expected string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	hc := c.hosts[key.HostID]
	if hc == nil {
		return false
	}
	sc := hc.sessions[key.SessionID]
	if sc == nil || sc.session.Draft != expected {
		return false
	}
	sc.session.Draft = ""
	return true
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
	// Events can advance the cache while the snapshot RPC is in flight.
	if existing := hc.sessions[snap.Session.ID]; existing != nil && existing.loaded && snap.LastSeq < existing.lastAppliedSeq {
		return
	}
	titleSeq := snap.LastSeq
	var (
		prevDraft   string
		prevItems   []*Item
		prevOldest  int64
		prevHasMore bool
		hadEarlier  bool
	)
	existing := hc.sessions[snap.Session.ID]
	if existing != nil {
		prevDraft = existing.session.Draft
		if snap.LastSeq < existing.titleSeq {
			snap.Session.Title = existing.session.Title
			snap.Session.GitHub = existing.session.GitHub
			titleSeq = existing.titleSeq
		}
		if existing.loaded && existing.oldestOrder > 0 && snap.OldestOrder > existing.oldestOrder {
			prevItems = existing.items
			prevOldest = existing.oldestOrder
			prevHasMore = existing.hasMoreBefore
			hadEarlier = true
		}
	} else if snap.Session.SideParentSessionID == "" {
		hc.sessionOrder = append([]string{snap.Session.ID}, hc.sessionOrder...)
	}

	sess := convertProtocolSession(hc.host.ID, snap.Session)
	sess.Draft = prevDraft
	if snap.ActiveTurn != nil && snap.ActiveTurn.Error != "" {
		sess.ErrorMessage = snap.ActiveTurn.Error
	}

	var failedSeq, failedUpTo int64
	var failedErr string
	if existing != nil && existing.failedSeq > 0 && sess.State == SessionIdle && snap.LastSeq <= existing.failedUpTo {
		failedSeq = existing.failedSeq
		failedUpTo = existing.failedUpTo
		failedErr = existing.failedErr
		sess.State = SessionError
		sess.ErrorSeq = failedSeq
		if sess.ErrorMessage == "" {
			sess.ErrorMessage = failedErr
		}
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
		sess.ErrorSeq = 0
		failedSeq = 0
		failedUpTo = 0
		failedErr = ""
	}

	hc.sessions[sess.ID] = &sessionCache{
		session:          sess,
		items:            items,
		itemByID:         byID,
		loaded:           true,
		lastAppliedSeq:   snap.LastSeq,
		titleSeq:         titleSeq,
		failedSeq:        failedSeq,
		failedUpTo:       failedUpTo,
		failedErr:        failedErr,
		oldestOrder:      oldestOrder,
		hasMoreBefore:    hasMoreBefore,
		pendingApprovals: pending,
	}
}

type pendingDeltaKey struct {
	sessionID string
	itemID    string
}

func (c *EngineClient) readEventsLoop(hostID string, targetHC *hostConn, rpc *rpcclient.Client) {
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
				if hc, ok := c.hosts[hostID]; ok && hc == targetHC && hc.rpc == rpc {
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

	// Offload follow-up RPCs (resync reloads, child subscriptions, idle unsubscribes)
	// to a dedicated worker so readEventsLoop always keeps draining rpc.Events() and
	// can never deadlock with rpcclient.Client.readLoop().
	workerCtx, workerCancel := context.WithCancel(c.baseCtx)
	var (
		workMu      sync.Mutex
		reloadSet   = make(map[string]struct{})
		reloadQueue []string
		unsubQueue  []string
		workNotify  = make(chan struct{}, 1)
	)
	notifyWorker := func() {
		select {
		case workNotify <- struct{}{}:
		default:
		}
	}
	enqueueReload := func(sessionID string) {
		if sessionID == "" {
			return
		}
		workMu.Lock()
		if _, exists := reloadSet[sessionID]; !exists {
			reloadSet[sessionID] = struct{}{}
			reloadQueue = append(reloadQueue, sessionID)
		}
		workMu.Unlock()
		notifyWorker()
	}
	enqueueUnsub := func(subID string) {
		if subID == "" {
			return
		}
		workMu.Lock()
		unsubQueue = append(unsubQueue, subID)
		workMu.Unlock()
		notifyWorker()
	}

	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		for {
			for {
				workMu.Lock()
				var reloadID, unsubID string
				if len(reloadQueue) > 0 {
					reloadID = reloadQueue[0]
					reloadQueue = reloadQueue[1:]
					delete(reloadSet, reloadID)
				} else if len(unsubQueue) > 0 {
					unsubID = unsubQueue[0]
					unsubQueue = unsubQueue[1:]
				}
				workMu.Unlock()

				if reloadID != "" {
					if workerCtx.Err() != nil {
						return
					}
					ctx, cancel := context.WithTimeout(workerCtx, c.opts.RPCTimeout)
					if err := c.reloadAndSubscribe(ctx, hostID, reloadID, rpc); err == nil {
						c.emit(Event{Kind: EventSessionReloaded, HostID: hostID, SessionID: reloadID})
					}
					cancel()
					continue
				}
				if unsubID != "" {
					if workerCtx.Err() != nil {
						return
					}
					ctx, cancel := context.WithTimeout(workerCtx, 2*time.Second)
					_ = rpc.Unsubscribe(ctx, unsubID)
					cancel()
					continue
				}
				break
			}
			select {
			case <-workerCtx.Done():
				return
			case <-workNotify:
			}
		}
	}()

	defer func() {
		workerCancel()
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
				c.handleDisconnect(hostID, targetHC, rpc)
				return
			}
			emitted, needResync := c.applyProtocolEvent(hostID, rpc, ev)
			if needResync {
				flushSession(ev.SessionID)
				enqueueReload(ev.SessionID)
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
				if ce.Kind == EventItemAdded && ce.Item != nil && ce.Item.Notice != nil &&
					ce.Item.Notice.ChildSessionID != "" && (ce.Item.Notice.Detail == "delegated" || ce.Item.Notice.Detail == "running") {
					enqueueReload(ce.Item.Notice.ChildSessionID)
				}
			}
			switch ev.Kind {
			case protocol.EventTurnFinished, protocol.EventTurnCancelled, protocol.EventTurnInterrupted, protocol.EventTurnFailed, protocol.EventSessionUpdated:
				if subID := c.claimIdleSubscription(hostID, ev.SessionID, rpc); subID != "" {
					enqueueUnsub(subID)
				}
			}
		}
	}
}

func sessionHasBackgroundWork(session Session) bool {
	return session.ActiveTurnID != "" || session.State == SessionWaitingSubagents
}

func (c *EngineClient) claimIdleSubscription(hostID, sessionID string, rpc *rpcclient.Client) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if hc := c.hosts[hostID]; hc != nil && hc.rpc == rpc && hc.activeSessionID != sessionID && hc.panelWatched[sessionID] == 0 {
		if sc := hc.sessions[sessionID]; sc != nil && !sessionHasBackgroundWork(sc.session) {
			subscription := hc.subs[sessionID]
			delete(hc.subs, sessionID)
			return subscription
		}
	}
	return ""
}

func (c *EngineClient) handleDisconnect(hostID string, targetHC *hostConn, dropped *rpcclient.Client) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	hc, ok := c.hosts[hostID]
	if !ok || hc != targetHC || hc.rpc != dropped {
		c.mu.Unlock()
		return
	}
	hc.rpc = nil
	hc.subs = make(map[string]string)
	if isTerminalConnState(hc.host.ConnState) {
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
			c.reconnectLoop(hostID, targetHC)
		}()
	}
}

func (c *EngineClient) reconnectLoop(hostID string, targetHC *hostConn) {
	defer func() {
		c.mu.Lock()
		if hc, ok := c.hosts[hostID]; ok && hc == targetHC {
			hc.reconnecting = false
		}
		c.mu.Unlock()
	}()

	delay := reconnectInitialDelay
	c.mu.Lock()
	remote := targetHC.cfg.Kind == HostRemote
	c.mu.Unlock()
	for attempt := 1; remote || attempt <= maxReconnectAttempts; attempt++ {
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
		if c.closed || !ok || hc != targetHC || hc.host.ConnState == ConnConnected || isTerminalConnState(hc.host.ConnState) {
			c.mu.Unlock()
			return
		}
		hc.host.ConnState = ConnReconnecting
		c.mu.Unlock()

		attemptCtx, cancel := context.WithTimeout(c.baseCtx, c.opts.RPCTimeout)
		err := c.connectHostInstance(attemptCtx, hostID, targetHC, false)
		cancel()
		if err == nil || isTerminalConnectErr(err) || errors.Is(err, ErrHostNotFound) {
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
	if hc, ok := c.hosts[hostID]; ok && hc == targetHC && !c.closed && hc.host.ConnState != ConnConnected && !isTerminalConnState(hc.host.ConnState) {
		hc.host.ConnState = ConnOffline
		hCopy = cloneHost(hc.host)
		notify = true
	}
	c.mu.Unlock()
	if notify {
		c.emit(Event{Kind: EventHostChanged, HostID: hostID, Host: &hCopy})
	}
}

func isPlaceholderTitle(title string) bool {
	t := strings.TrimSpace(title)
	return t == "" || strings.EqualFold(t, "New session") || t == "新会话"
}

func isTerminalConnState(st ConnState) bool {
	return st == ConnAuthFailed || st == ConnTLSFailed || st == ConnVersionMismatch
}

func isTerminalConnectErr(err error) bool {
	return errors.Is(err, rpcclient.ErrAuthFailed) ||
		errors.Is(err, ErrEngineIdentityChanged) ||
		errors.Is(err, rpcclient.ErrCertMismatch) ||
		errors.Is(err, rpcclient.ErrTLSVerifyFailed) ||
		errors.Is(err, rpcclient.ErrPlaintextRefused) ||
		errors.Is(err, rpcclient.ErrRedirectRefused) ||
		errors.Is(err, rpcclient.ErrVersionMismatch)
}

func (c *EngineClient) applyProtocolEvent(hostID string, rpc *rpcclient.Client, ev protocol.SessionEvent) ([]Event, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	hc, ok := c.hosts[hostID]
	if !ok || hc.rpc != rpc {
		return nil, false
	}
	if ev.Kind == protocol.EventSessionSummary {
		var ps protocol.Session
		if json.Unmarshal(ev.Payload, &ps) != nil || ps.ID == "" || ps.ID != ev.SessionID || ps.SideParentSessionID != "" {
			return nil, false
		}
		sc := hc.sessions[ps.ID]
		if sc == nil {
			sc = &sessionCache{session: convertProtocolSession(hostID, ps), itemByID: map[string]*Item{}, pendingApprovals: map[string]bool{}}
			hc.sessions[ps.ID] = sc
			hc.sessionOrder = append([]string{ps.ID}, hc.sessionOrder...)
		} else if ev.Seq <= sc.titleSeq || ev.Seq <= sc.lastAppliedSeq {
			return nil, false
		}
		sc.titleSeq = ev.Seq
		sc.session.Title = ps.Title
		sc.session.GitHub = ps.GitHub
		copy := sc.session
		return []Event{{Kind: EventSessionUpdated, HostID: hostID, SessionID: ps.ID, Session: &copy}}, false
	}
	if ev.Kind == protocol.EventReadThrough {
		var d protocol.ReadUpdate
		if json.Unmarshal(ev.Payload, &d) != nil || d.Revision <= hc.organization.Revision {
			return nil, false
		}
		if hc.organization.ReadThrough == nil {
			hc.organization.ReadThrough = map[string]int64{}
		}
		hc.organization.ReadThrough[d.SessionID] = max(hc.organization.ReadThrough[d.SessionID], d.Seq)
		hc.organization.Revision = d.Revision
		return []Event{{Kind: EventOrganizationChanged, HostID: hostID, SessionID: d.SessionID, Seq: d.Seq}}, false
	}
	if ev.Kind == protocol.EventCredentialsChanged {
		return []Event{{Kind: EventCredentialsChanged, HostID: hostID}}, false
	}
	if ev.Kind == protocol.EventOrganizationUpdated {
		var o protocol.Organization
		if json.Unmarshal(ev.Payload, &o) == nil && o.Revision > hc.organization.Revision {
			hc.organization = o
			return []Event{{Kind: EventOrganizationChanged, HostID: hostID}}, false
		}
		return nil, false
	}
	if ev.Kind == protocol.EventSessionDeleted {
		_, existed := hc.sessions[ev.SessionID]
		delete(hc.sessions, ev.SessionID)
		delete(hc.subs, ev.SessionID)
		delete(hc.panelWatched, ev.SessionID)
		if hc.activeSessionID == ev.SessionID {
			hc.activeSessionID = ""
		}
		if len(hc.sessionOrder) > 0 {
			next := hc.sessionOrder[:0]
			for _, id := range hc.sessionOrder {
				if id != ev.SessionID {
					next = append(next, id)
				}
			}
			hc.sessionOrder = next
		}
		if !existed {
			return nil, false
		}
		hCopy := cloneHost(hc.host)
		return []Event{{Kind: EventHostChanged, HostID: hostID, Host: &hCopy}}, false
	}
	sc, ok := hc.sessions[ev.SessionID]
	if !ok {
		// A lifecycle broadcast may be the first event for a conversation
		// created by another device (including an Agent-created child).
		return nil, true
	}

	// A completed snapshot has no active turn and omits the failure reason.
	// Its matching broadcast can still supply that detail exactly once.
	missingFailure := ev.Kind == protocol.EventTurnFailed && sc.session.State == SessionIdle && sc.failedSeq == 0
	if ev.Seq < sc.lastAppliedSeq || (ev.Seq == sc.lastAppliedSeq && !missingFailure) {
		return nil, false
	}
	if sc.loaded && ev.Seq > sc.lastAppliedSeq+1 {
		// The terminal failure broadcast can arrive before the missing transcript
		// events. Retain its error while resync loads the completed turn.
		if ev.Kind == protocol.EventTurnFailed {
			var p struct {
				Error               string `json:"error"`
				WaitingForSubagents bool   `json:"waiting_for_subagents"`
			}
			if json.Unmarshal(ev.Payload, &p) == nil && !p.WaitingForSubagents {
				sc.failedSeq = ev.Seq
				sc.failedUpTo = ev.Seq
				sc.failedErr = p.Error
			}
		}
		return nil, true
	}
	sc.lastAppliedSeq = ev.Seq
	if ev.Kind != protocol.EventContextUsage {
		sc.session.UpdatedAt = ev.Timestamp
		sc.session.ElapsedLabel = formatElapsed(ev.Timestamp)
	}

	ws := hc.workspaces[sc.session.WorkspaceID]
	var out []Event

	switch ev.Kind {
	case protocol.EventContextUsage:
		var u protocol.ContextUsage
		if json.Unmarshal(ev.Payload, &u) == nil && (u.Valid() || u == (protocol.ContextUsage{})) {
			sc.session.Usage = u
			if sc.failedSeq > 0 && ev.Seq > sc.failedUpTo {
				sc.failedUpTo = ev.Seq
			}
			copy := sc.session
			out = append(out, Event{Kind: EventSessionUpdated, HostID: hostID, SessionID: ev.SessionID, Session: &copy})
		}
	case protocol.EventTurnAccepted:
		var p struct {
			Turn           protocol.Turn           `json:"turn"`
			Title          string                  `json:"title"`
			Model          string                  `json:"model"`
			PermissionMode protocol.PermissionMode `json:"permission_mode"`
		}
		if json.Unmarshal(ev.Payload, &p) == nil {
			if (p.Turn.Provider != "" && sc.session.Provider != Provider(p.Turn.Provider)) || (p.Model != "" && p.Model != sc.session.Model) {
				sc.session.Usage = protocol.ContextUsage{}
			}
			if p.Turn.Provider != "" {
				if sc.session.Provider != Provider(p.Turn.Provider) {
					sc.session.Model = p.Model
				}
				sc.session.Provider = Provider(p.Turn.Provider)
			}
			if p.Title != "" && ev.Seq >= sc.titleSeq {
				sc.session.Title = p.Title
			}
			if p.Model != "" {
				sc.session.Model = p.Model
			}
			if p.PermissionMode != "" {
				sc.session.PermissionMode = PermissionMode(p.PermissionMode)
			}
		}
		sc.session.ActiveTurnID = ev.TurnID
		if sc.session.ActiveTurnID == "" {
			sc.session.ActiveTurnID = p.Turn.ID
		}
		sc.session.State = SessionRunning
		sc.session.ErrorMessage = ""
		sc.session.ErrorSeq = 0
		sc.failedSeq = 0
		sc.failedUpTo = 0
		sc.failedErr = ""
		sCopy := sc.session
		out = append(out, Event{Kind: EventSessionUpdated, HostID: hostID, SessionID: ev.SessionID, Session: &sCopy})

	case protocol.EventTurnStarted:
		if ev.TurnID != "" {
			sc.session.ActiveTurnID = ev.TurnID
		}
		if len(sc.pendingApprovals) == 0 {
			sc.session.State = SessionRunning
		}
		sc.session.ErrorSeq = 0
		sc.failedSeq = 0
		sc.failedUpTo = 0
		sc.failedErr = ""
		sCopy := sc.session
		out = append(out, Event{Kind: EventSessionUpdated, HostID: hostID, SessionID: ev.SessionID, Session: &sCopy})

	case protocol.EventTurnFinished, protocol.EventTurnCancelled, protocol.EventTurnInterrupted:
		var p struct {
			NoticeItem          *protocol.Item `json:"notice_item"`
			WaitingForSubagents bool           `json:"waiting_for_subagents"`
		}
		_ = json.Unmarshal(ev.Payload, &p)
		sc.session.ActiveTurnID = ""
		sc.pendingApprovals = make(map[string]bool)
		sc.session.State = SessionIdle
		if p.WaitingForSubagents {
			sc.session.State = SessionWaitingSubagents
		}
		sc.session.ErrorMessage = ""
		sc.session.ErrorSeq = 0
		sc.failedSeq = 0
		sc.failedUpTo = 0
		sc.failedErr = ""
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
			Error               string         `json:"error"`
			NoticeItem          *protocol.Item `json:"notice_item"`
			WaitingForSubagents bool           `json:"waiting_for_subagents"`
		}
		_ = json.Unmarshal(ev.Payload, &p)
		sc.session.ActiveTurnID = ""
		sc.pendingApprovals = make(map[string]bool)
		sc.session.State = SessionError
		sc.session.ErrorMessage = p.Error
		if p.WaitingForSubagents {
			sc.session.State = SessionWaitingSubagents
			sc.session.ErrorSeq = 0
			sc.failedSeq = 0
			sc.failedUpTo = 0
			sc.failedErr = ""
		} else {
			sc.session.ErrorSeq = ev.Seq
			sc.failedSeq = ev.Seq
			sc.failedUpTo = ev.Seq
			sc.failedErr = p.Error
		}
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

	case protocol.EventThinkingDelta:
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
					Kind:      ItemThinking,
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

	case protocol.EventThinkingCompleted:
		var pit protocol.Item
		if json.Unmarshal(ev.Payload, &pit) == nil && pit.ID != "" {
			ci := convertProtocolItem(pit, hc.host, ws)
			ci.Streaming = false
			if existing, ok := sc.itemByID[ci.ID]; ok {
				existing.Markdown = ci.Markdown
				existing.DurationMS = ci.DurationMS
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
			if len(sc.pendingApprovals) == 0 && sc.session.ActiveTurnID != "" {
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
			if len(sc.pendingApprovals) == 0 && sc.session.ActiveTurnID != "" {
				sc.session.State = SessionRunning
			} else if len(sc.pendingApprovals) == 0 {
				sc.session.State = SessionIdle
			}
			sCopy := sc.session
			out = append(out, Event{Kind: EventSessionUpdated, HostID: hostID, SessionID: ev.SessionID, Session: &sCopy})
		}

	case protocol.EventSessionUpdated:
		if ev.ItemID != "" {
			if sc.failedSeq > 0 && ev.Seq > sc.failedUpTo {
				sc.failedUpTo = ev.Seq
			}
			var pit protocol.Item
			if json.Unmarshal(ev.Payload, &pit) == nil && pit.ID != "" {
				ci := convertProtocolItem(pit, hc.host, ws)
				if existing, exists := sc.itemByID[ci.ID]; exists {
					existing.Notice = ci.Notice
					em := cloneItem(existing)
					out = append(out, Event{Kind: EventItemCompleted, HostID: hostID, SessionID: ev.SessionID, ItemID: ci.ID, Item: &em})
				} else {
					cp := ci
					sc.items = append(sc.items, &cp)
					sc.itemByID[ci.ID] = &cp
					em := cloneItem(&cp)
					out = append(out, Event{Kind: EventItemAdded, HostID: hostID, SessionID: ev.SessionID, ItemID: ci.ID, Item: &em})
				}
				if ci.Notice != nil && ci.Notice.ChildSessionID != "" && !isPlaceholderTitle(ci.Notice.Title) {
					if childSC := hc.sessions[ci.Notice.ChildSessionID]; childSC != nil && childSC.session.Title != ci.Notice.Title {
						childSC.session.Title = ci.Notice.Title
						sCopy := childSC.session
						out = append(out, Event{Kind: EventSessionUpdated, HostID: hostID, SessionID: ci.Notice.ChildSessionID, Session: &sCopy})
					}
				}
			}
		} else {
			var ps protocol.Session
			if json.Unmarshal(ev.Payload, &ps) == nil && ps.ID != "" {
				updated := convertProtocolSession(hostID, ps)
				updated.Draft = sc.session.Draft
				if ev.Seq < sc.titleSeq {
					updated.Title = sc.session.Title
					updated.GitHub = sc.session.GitHub
				}
				if sc.failedSeq > 0 && updated.State == SessionIdle {
					if ev.Seq > sc.failedUpTo {
						sc.failedUpTo = ev.Seq
					}
					updated.State = SessionError
					updated.ErrorSeq = sc.failedSeq
					updated.ErrorMessage = sc.failedErr
				} else if updated.State != SessionIdle {
					sc.failedSeq = 0
					sc.failedUpTo = 0
					sc.failedErr = ""
				}
				sc.session = updated
				sCopy := sc.session
				out = append(out, Event{Kind: EventSessionUpdated, HostID: hostID, SessionID: ev.SessionID, Session: &sCopy})
			}
		}
	}

	for i := range out {
		if out[i].Seq == 0 && out[i].SessionID == ev.SessionID {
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
		nextOrder = append(nextOrder, ps.ID)
		sess := convertProtocolSession(hc.host.ID, ps)
		if existing, ok := hc.sessions[ps.ID]; ok {
			// A directory request can finish after a newer lifecycle event.
			if ps.LastSeq < max(existing.lastAppliedSeq, existing.failedSeq) {
				nextMap[ps.ID] = existing
				continue
			}
			sess.Draft = existing.session.Draft
			if ps.LastSeq < existing.titleSeq {
				sess.Title = existing.session.Title
				sess.GitHub = existing.session.GitHub
			} else {
				existing.titleSeq = ps.LastSeq
			}
			if existing.failedSeq > 0 && sess.State == SessionIdle && ps.LastSeq <= existing.failedUpTo {
				sess.State = SessionError
				sess.ErrorSeq = existing.failedSeq
				sess.ErrorMessage = existing.failedErr
			} else if sess.State != SessionIdle || ps.LastSeq > existing.failedUpTo {
				existing.failedSeq = 0
				existing.failedUpTo = 0
				existing.failedErr = ""
			}
			existing.session = sess
			nextMap[ps.ID] = existing
		} else {
			nextMap[ps.ID] = &sessionCache{
				session:          sess,
				itemByID:         make(map[string]*Item),
				lastAppliedSeq:   ps.LastSeq,
				pendingApprovals: make(map[string]bool),
			}
		}
	}
	// Preserve cached on-demand side chats whose parent still exists across directory refreshes without adding them to main sessionOrder.
	for id, existing := range hc.sessions {
		if existing != nil && existing.session.SideParentSessionID != "" {
			if _, parentAlive := nextMap[existing.session.SideParentSessionID]; parentAlive {
				if _, ok := nextMap[id]; !ok {
					nextMap[id] = existing
				}
			}
		}
	}
	hc.sessions = nextMap
	hc.sessionOrder = nextOrder
}

// Conversion & helper functions

func convertCapabilities(in []protocol.Capabilities) []ProviderCapability {
	out := make([]ProviderCapability, len(in))
	for i, cap := range in {
		models := append([]string(nil), cap.Models...)
		var catalog []ModelInfo
		if len(cap.ModelCatalog) > 0 {
			catalog = make([]ModelInfo, len(cap.ModelCatalog))
			for j, m := range cap.ModelCatalog {
				catalog[j] = ModelInfo{
					ID:                       m.ID,
					DisplayName:              m.DisplayName,
					Provider:                 m.Provider,
					IsDefault:                m.IsDefault,
					SupportedReasoningEffort: append([]string(nil), m.SupportedReasoningEffort...),
					DefaultReasoningEffort:   m.DefaultReasoningEffort,
				}
			}
		}
		rawModes := cap.EffectivePermissionModes()
		permModes := make([]PermissionMode, len(rawModes))
		for j, m := range rawModes {
			permModes[j] = PermissionMode(m)
		}
		out[i] = ProviderCapability{
			Provider:        Provider(cap.Provider),
			Available:       cap.Available,
			Version:         cap.Version,
			BinaryPath:      cap.BinaryPath,
			Resume:          cap.Resume,
			Cancel:          cap.Cancel,
			Approvals:       cap.Approvals,
			FullAccess:      cap.FullAccess,
			PermissionModes: permModes,
			Streaming:       cap.Streaming,
			ReasoningEffort: cap.ReasoningEffort,
			Models:          models,
			ModelCatalog:    catalog,
			Detail:          cap.Detail,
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
		Branch:   ws.Branch,
		Icon:     ws.Icon,
		PiTrust:  ws.PiTrust,
	}
}

func convertProtocolSession(hostID string, ps protocol.Session) Session {
	state := SessionIdle
	if ps.WaitingForSubagents {
		state = SessionWaitingSubagents
	}
	switch ps.ActiveTurnState {
	case protocol.TurnAwaitingUser:
		state = SessionWaitingApproval
	case protocol.TurnAccepted, protocol.TurnRunning:
		state = SessionRunning
	}
	return Session{
		Usage:               ps.Usage,
		ID:                  ps.ID,
		HostID:              hostID,
		WorkspaceID:         ps.WorkspaceID,
		CWD:                 ps.CWD,
		Branch:              ps.Branch,
		ParentSessionID:     ps.ParentSessionID,
		SideParentSessionID: ps.SideParentSessionID,
		Title:               ps.Title,
		GitHub:              ps.GitHub,
		Provider:            Provider(ps.Provider),
		Model:               ps.Model,
		PermissionMode:      PermissionMode(ps.PermissionMode),
		State:               state,
		ActiveTurnID:        ps.ActiveTurnID,
		ElapsedLabel:        formatElapsed(ps.UpdatedAt),
		CreatedAt:           ps.CreatedAt,
		UpdatedAt:           ps.UpdatedAt,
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
	case protocol.ItemUserMessage, protocol.ItemAssistantMessage, protocol.ItemThinking:
		var mp protocol.MessagePayload
		if json.Unmarshal(pit.Payload, &mp) == nil {
			it.Markdown = mp.Text
			it.DurationMS = mp.DurationMS
			it.Attachments = mp.Attachments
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
			if strings.EqualFold(tp.Title, "write") {
				name = "Write"
			}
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
				AddedLines: tp.AddedLines,
				Name:       name,
				Summary:    summary,
				Status:     status,
				Command:    tp.Command,
				FilePath:   tp.FilePath,
				Output:     tp.Output,
			}
		}
	case protocol.ItemApproval:
		var ap protocol.Approval
		if json.Unmarshal(pit.Payload, &ap) == nil {
			ap.Status = protocol.ApprovalStatus(pit.Status)
			capVal := convertProtocolApproval(ap, host, ws)
			it.Approval = &capVal
		}
	case protocol.ItemStatusNotice:
		var np protocol.NoticePayload
		if json.Unmarshal(pit.Payload, &np) == nil {
			it.Notice = &StatusNotice{
				Provider:        Provider(np.Provider),
				FromProvider:    Provider(np.FromProvider),
				FromModel:       np.FromModel,
				ToProvider:      Provider(np.ToProvider),
				ToModel:         np.ToModel,
				ChildApprovalID: np.ChildApprovalID,
				ChildCommand:    np.ChildCommand,
				ChildSessionID:  np.ChildSessionID,
				Title:           np.Title,
				Detail:          np.Detail,
				IsError:         np.IsError,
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
			p.PermissionModes = append([]PermissionMode(nil), p.PermissionModes...)
			if len(p.ModelCatalog) > 0 {
				cat := make([]ModelInfo, len(p.ModelCatalog))
				for j, m := range p.ModelCatalog {
					m.SupportedReasoningEffort = append([]string(nil), m.SupportedReasoningEffort...)
					cat[j] = m
				}
				p.ModelCatalog = cat
			}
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
		return "macOS"
	case "windows":
		return "Windows"
	default:
		return "Linux"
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

func (c *EngineClient) RenameSession(ctx context.Context, key SessionKey, title string) error {
	return c.updateMetadata(ctx, key, protocol.SessionUpdateParams{SessionID: key.SessionID, Title: &title})
}
func (c *EngineClient) ChangeGitHubLink(ctx context.Context, key SessionKey, change protocol.LinkChange) error {
	return c.updateMetadata(ctx, key, protocol.SessionUpdateParams{SessionID: key.SessionID, GitHub: &change})
}
func (c *EngineClient) updateMetadata(ctx context.Context, key SessionKey, params protocol.SessionUpdateParams) error {
	rpc, err := c.connectedRPC(key.HostID)
	if err != nil {
		return err
	}
	ctx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()
	updated, err := rpc.UpdateSession(ctx, params)
	if err != nil {
		return mapRPCError(err)
	}
	// Idle sessions may have no subscription. Apply the confirmed metadata
	// without skipping any transcript events still in flight.
	c.mu.Lock()
	hc := c.hosts[key.HostID]
	if hc == nil || hc.rpc != rpc {
		c.mu.Unlock()
		return nil
	}
	sc := hc.sessions[key.SessionID]
	if sc == nil || updated.LastSeq <= max(sc.lastAppliedSeq, sc.titleSeq) {
		c.mu.Unlock()
		return nil
	}
	sc.titleSeq = updated.LastSeq
	sc.session.Title = updated.Title
	sc.session.GitHub = updated.GitHub
	if sc.failedSeq > 0 && updated.LastSeq > sc.failedUpTo {
		sc.failedUpTo = updated.LastSeq
	}
	if sc.session.UpdatedAt.IsZero() && !updated.UpdatedAt.IsZero() {
		sc.session.UpdatedAt = updated.UpdatedAt
		sc.session.ElapsedLabel = formatElapsed(updated.UpdatedAt)
	}
	sess := sc.session
	c.mu.Unlock()
	c.emit(Event{Kind: EventSessionUpdated, HostID: key.HostID, SessionID: key.SessionID, Session: &sess})
	return nil
}

func (c *EngineClient) Repository(ctx context.Context, host string, p protocol.RepositoryRequest) (r protocol.RepositoryResult, err error) {
	rpc, err := c.connectedRPC(host)
	if err != nil {
		return r, err
	}
	err = rpc.Call(ctx, protocol.MethodRepository, p, &r)
	return
}
