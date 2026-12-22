package client

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/rpcclient"
)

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
	hc.gen++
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
	hc.connecting = false
	hc.connectCancel = nil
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

	hc.host.ConnState = ConnConnected
	hc.host.LatencyMS = latencyMS
	hc.host.ErrorMessage = ""
	hc.host.ObservedCertFingerprint = ""
	hc.host.LastSyncedAt = now
	hc.host.Providers = hello.Providers
	hc.host.Features = hello.Features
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
	hc.termCtl = make(chan termCtl)
	termCtl := hc.termCtl
	// Register readEventsLoop and readTerminalsLoop under c.mu so Close()'s wg.Wait cannot race.
	c.wg.Add(2)
	c.mu.Unlock()

	if prevRPC != nil && prevRPC != rpc {
		_ = prevRPC.Close()
	}
	if persistIdentity && c.opts.HostStore != nil {
		// Re-check host identity/pin before writing so a removed or re-paired host is never overwritten.
		c.mu.Lock()
		stillSame := c.hosts[hostID] == targetHC &&
			targetHC.expectedEngineID == savedRemote.ExpectedEngineID &&
			targetHC.cfg.CertFingerprint == savedRemote.CertFingerprint
		if stillSame {
			savedRemote.Name = targetHC.host.Name
		}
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
	// And its terminal notifications, which the session events must not queue behind.
	go c.readTerminalsLoop(rpc, termCtl)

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
	// Clear connecting atomically with the failure state before unlocking/emitting
	// so callers reacting immediately to the failure state are never dropped.
	hc.connecting = false
	hc.connectCancel = nil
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

func (c *EngineClient) ReconnectHost(ctx context.Context, hostID string) error {
	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()
	return c.ConnectHost(callCtx, hostID)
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
		c.wg.Add(1)
	}
	hCopy := cloneHost(hc.host)
	c.mu.Unlock()

	c.emit(Event{Kind: EventHostChanged, HostID: hostID, Host: &hCopy})

	if shouldStartLoop {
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
		if !hc.connecting {
			hc.host.ConnState = ConnReconnecting
		}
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
	if hc, ok := c.hosts[hostID]; ok && hc == targetHC && !c.closed && !hc.connecting && hc.host.ConnState != ConnConnected && !isTerminalConnState(hc.host.ConnState) {
		hc.host.ConnState = ConnOffline
		hCopy = cloneHost(hc.host)
		notify = true
	}
	c.mu.Unlock()
	if notify {
		c.emit(Event{Kind: EventHostChanged, HostID: hostID, Host: &hCopy})
	}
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
