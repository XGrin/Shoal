package client

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/rpcclient"
	"github.com/google/uuid"
)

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
		workspaces:  make(map[string]Workspace),
		sessions:    make(map[string]*sessionCache),
		subs:        make(map[string]string),
		termOpenSem: make(chan struct{}, 1),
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

func (c *EngineClient) unlinkHostLocked(hostID string) (context.CancelFunc, *rpcclient.Client) {
	hc := c.hosts[hostID]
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
	return cancelDial, oldRPC
}

func closeHostHandles(cancelDial context.CancelFunc, oldRPC *rpcclient.Client) {
	if cancelDial != nil {
		cancelDial()
	}
	if oldRPC != nil {
		_ = oldRPC.Close()
	}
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
	cancelDial, oldRPC := c.unlinkHostLocked(hostID)
	c.mu.Unlock()

	closeHostHandles(cancelDial, oldRPC)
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
	cancelDial, oldRPC := c.unlinkHostLocked(hostID)
	c.mu.Unlock()

	closeHostHandles(cancelDial, oldRPC)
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

// FingerprintsMatch compares two SHA-256 certificate fingerprints using canonical validation.
func FingerprintsMatch(a, b string) bool {
	na, errA := rpcclient.NormalizeFingerprint(a)
	nb, errB := rpcclient.NormalizeFingerprint(b)
	return errA == nil && errB == nil && na != "" && na == nb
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
		ID:              cr.ID,
		Label:           cr.Label,
		CreatedAt:       cr.CreatedAt,
		RevokedAt:       cr.RevokedAt,
		TerminalEnabled: cr.TerminalEnabled,
		Online:          cr.Online,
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

// SetPairedCredentialTerminal grants or withdraws a paired device's right to open terminals
// on the host, for a connected device at once, and returns the credential as stored.
func (c *EngineClient) SetPairedCredentialTerminal(ctx context.Context, hostID, credentialID string, enabled bool) (PairedCredential, error) {
	rpc, _, err := c.localRPCFor(hostID)
	if err != nil {
		return PairedCredential{}, err
	}
	cred, err := rpc.SetCredentialTerminal(ctx, credentialID, enabled)
	if err != nil {
		return PairedCredential{}, err
	}
	return pairedCredential(cred), nil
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
	var cancelDial context.CancelFunc
	if hc, ok := c.hosts[hostID]; ok {
		hc.expectedEngineID = ""
		if hc.connecting {
			hc.gen++
			cancelDial = hc.connectCancel
			hc.connectCancel = nil
			hc.connecting = false
		}
		if hc.host.ConnState == ConnAuthFailed || (cancelDial != nil && hc.host.ConnState == ConnConnecting) {
			hc.host.ConnState = ConnOffline
			hc.host.ErrorMessage = ""
		}
	}
	c.mu.Unlock()
	if cancelDial != nil {
		cancelDial()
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
