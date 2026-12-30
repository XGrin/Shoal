package client

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/rpcclient"
	"github.com/google/uuid"
)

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
		s.Usage = sc.session.Usage.Clone()
		s.TurnUsages = cloneTurnUsages(sc.session.TurnUsages)
		s.Plan = sc.session.Plan.Clone()
		s.ModelRetry = sc.session.ModelRetry.Clone()
		s.WorktreeSetup = sc.session.WorktreeSetup.Clone()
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
		hc.activeSessionID = key.SessionID
		if prev != "" && prev != key.SessionID {
			subID = hc.claimIdleSubscriptionLocked(prev)
			rpc = hc.rpc
		}
	}
	c.mu.Unlock()
	if rpc != nil && subID != "" {
		go c.unsubscribeWithTimeout(c.baseCtx, rpc, subID)
	}
}

func (c *EngineClient) SessionDetail(key SessionKey) (Session, []Item, []DiffFile, error) {
	return c.sessionDetail(key, true)
}
func (c *EngineClient) PanelDetail(key SessionKey) (Session, []Item, error) {
	sess, items, _, err := c.sessionDetail(key, false)
	if rpc, e := c.connectedRPC(key.HostID); e == nil {
		c.unsubscribeWithTimeout(c.baseCtx, rpc, c.claimIdleSubscription(key.HostID, key.SessionID, rpc))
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
				if hc.rpc != nil {
					subID = hc.claimIdleSubscriptionLocked(key.SessionID)
					rpc = hc.rpc
				}
			} else {
				hc.panelWatched[key.SessionID] = n - 1
			}
		}
		c.mu.Unlock()
		if rpc != nil && subID != "" {
			go c.unsubscribeWithTimeout(c.baseCtx, rpc, subID)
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
		if it.Streaming {
			sc.materializeStreamingItem(it.ID, it)
		}
		items[i] = cloneItem(it)
	}
	s := sc.session
	s.Usage = sc.session.Usage.Clone()
	s.TurnUsages = cloneTurnUsages(sc.session.TurnUsages)
	s.Plan = sc.session.Plan.Clone()
	s.ModelRetry = sc.session.ModelRetry.Clone()
	s.WorktreeSetup = sc.session.WorktreeSetup.Clone()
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
	if activate {
		hc.activeSessionID = key.SessionID
		if prevActive != "" && prevActive != key.SessionID {
			prevSubID = hc.claimIdleSubscriptionLocked(prevActive)
		}
	}
	rpc := hc.rpc
	connected := hc.host.ConnState == ConnConnected && rpc != nil
	needsLoad := !sc.loaded || hc.subs[key.SessionID] == ""
	c.mu.Unlock()

	if connected && prevSubID != "" {
		go c.unsubscribeWithTimeout(c.baseCtx, rpc, prevSubID)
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
	if sc.historySeq != snap.HistorySeq || hc.rpc != rpc {
		c.mu.Unlock()
		return nil, false, fmt.Errorf("session history changed")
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
	var updatedSess *Session
	timingsChanged := false
	if nextTimings, changed := mergeTurnTimings(sc.session.TurnTimings, snap.Turns); changed {
		sc.session.TurnTimings = nextTimings
		timingsChanged = true
	}
	usagesChanged := false
	if nextUsages, changed := mergeTurnUsages(sc.session.TurnUsages, snap.Turns); changed {
		sc.session.TurnUsages = nextUsages
		usagesChanged = true
	}
	if timingsChanged || usagesChanged {
		sCopy := sc.session
		sCopy.Usage = sc.session.Usage.Clone()
		sCopy.TurnUsages = cloneTurnUsages(sc.session.TurnUsages)
		updatedSess = &sCopy
	}
	c.mu.Unlock()

	if updatedSess != nil {
		c.emit(Event{Kind: EventSessionUpdated, HostID: key.HostID, SessionID: key.SessionID, Session: updatedSess})
	}

	return out, hasMore, nil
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
		Provider:            provider,
		Model:               model,
		NewWorktree:         location.NewWorktree,
		WorktreePath:        location.WorktreePath,
		WorktreeBase:        location.WorktreeBase,
		BranchHint:          location.BranchHint,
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
		if existing, ok := hc.sessions[ps.ID]; ok {
			sess = existing.mergeDirectorySession(sess, ps.LastSeq)
		} else {
			hc.sessions[ps.ID] = &sessionCache{
				session:         sess,
				itemByID:        make(map[string]*Item),
				lastAppliedSeq:  ps.LastSeq,
				titleSeq:        ps.LastSeq,
				pendingRequests: make(map[string]bool),
			}
			// Subagent children are listed with their parent's side chats. A child first
			// cached here joins the session order as a snapshot of an unknown session would
			// make it; a reload of the child still in flight finds the cache and skips that.
			if ps.SideParentSessionID == "" {
				hc.sessionOrder = append([]string{ps.ID}, hc.sessionOrder...)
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
	rpc := hc.rpc
	c.mu.Unlock()

	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()
	var child protocol.Session
	if err := rpc.Call(callCtx, protocol.MethodSessionDelegate, protocol.DelegateParams{
		PermissionMode: opts.PermissionMode, ParentSessionID: parent.SessionID, Provider: opts.Provider,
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
			current.session.WorktreeSetup = mergeWorktreeSetup(current.session.WorktreeSetup, sess.WorktreeSetup)
			sess = current.session
			sess.Plan = current.session.Plan.Clone()
			sess.WorktreeSetup = current.session.WorktreeSetup.Clone()
			c.mu.Unlock()
			return sess
		} else if current != nil {
			// Host broadcasts (session.summary + worktree.setup.updated) can arrive
			// before the CreateSession RPC response returns.
			sess.WorktreeSetup = mergeWorktreeSetup(current.session.WorktreeSetup, sess.WorktreeSetup)
			if current.session.Plan != nil && sess.Plan == nil {
				sess.Plan = current.session.Plan.Clone()
			}
		} else if sess.SideParentSessionID == "" {
			hc.sessionOrder = append([]string{sess.ID}, hc.sessionOrder...)
		}
		hc.sessions[sess.ID] = &sessionCache{
			session:         sess,
			itemByID:        make(map[string]*Item),
			loaded:          true,
			lastAppliedSeq:  psess.LastSeq,
			pendingRequests: make(map[string]bool),
		}
	}
	sCopy := sess
	sCopy.Plan = sess.Plan.Clone()
	sCopy.WorktreeSetup = sess.WorktreeSetup.Clone()
	c.mu.Unlock()

	c.emit(Event{Kind: EventSessionUpdated, HostID: hostID, SessionID: sess.ID, Session: &sCopy})
	ret := sCopy
	ret.Plan = sCopy.Plan.Clone()
	ret.WorktreeSetup = sCopy.WorktreeSetup.Clone()
	return ret
}

func (c *EngineClient) DeleteSession(ctx context.Context, key SessionKey) error {
	_, err := c.DeleteSessionTree(ctx, key, "", protocol.WorktreeBySettings)
	return err
}

// DeleteSessionTree deletes a session tree, handling the worktree at worktreePath
// as worktree says, then drops the tree from the cache as DeleteSession does.
// A choice for the worktree goes only to an Engine that advertises it: an older
// one would ignore the choice, delete by its cleanup settings and answer as if
// all had gone as asked. That is caught before anything is sent. An answer that
// says nothing of the chosen worktree is reported as such, with the deletion it
// confirmed: the session is gone either way, and only its worktree is unknown.
func (c *EngineClient) DeleteSessionTree(ctx context.Context, key SessionKey, worktreePath string, worktree protocol.WorktreeDisposition) (protocol.SessionDeleteResult, error) {
	result := protocol.SessionDeleteResult{}
	c.mu.Lock()
	hc, ok := c.hosts[key.HostID]
	if !ok {
		c.mu.Unlock()
		return result, ErrHostNotFound
	}
	if hc.host.ConnState != ConnConnected || hc.rpc == nil {
		c.mu.Unlock()
		return result, ErrHostOffline
	}
	if worktree != protocol.WorktreeBySettings && !hostSupportsWorktreeChoice(hc.host) {
		c.mu.Unlock()
		return result, ErrWorktreeChoiceUnsupported
	}
	rpc := hc.rpc
	subID := hc.subs[key.SessionID]
	c.mu.Unlock()

	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()

	result, err := rpc.DeleteSessionTree(callCtx, key.SessionID, worktreePath, worktree)
	if err != nil {
		return protocol.SessionDeleteResult{}, mapRPCError(err)
	}
	unreported := worktreePath != "" && result.Worktree == nil
	c.dropSessionTree(key, subID)
	if unreported {
		return result, ErrWorktreeOutcomeUnreported
	}
	return result, nil
}

// dropSessionTree forgets a session tree the Engine deleted, as its events would
// make the cache do in time, and releases its subscription.
func (c *EngineClient) dropSessionTree(key SessionKey, subID string) {
	c.mu.Lock()
	hc, ok := c.hosts[key.HostID]
	if !ok || hc.rpc == nil {
		c.mu.Unlock()
		return
	}
	rpc := hc.rpc
	c.mu.Unlock()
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
}

func (c *EngineClient) SendMessageAsync(ctx context.Context, key SessionKey, content string, opts SendOptions, done func(error)) {
	go func() {
		err := c.SendMessage(ctx, key, content, opts)
		if done != nil {
			done(err)
		}
	}()
}

func (c *EngineClient) SteerTurnAsync(ctx context.Context, key SessionKey, content string, opts SendOptions, done func(protocol.TurnSteerResult, error)) {
	go func() {
		res, err := c.SteerTurn(ctx, key, content, opts)
		if done != nil {
			done(res, err)
		}
	}()
}

func (c *EngineClient) prepareTurnRPC(
	ctx context.Context,
	key SessionKey,
	opts SendOptions,
	check func(hc *hostConn, sc *sessionCache) error,
) (*rpcclient.Client, context.Context, context.CancelFunc, string, error) {
	rpc, err := c.connectedRPC(key.HostID)
	if err != nil {
		return nil, nil, nil, "", err
	}

	c.mu.Lock()
	hc := c.hosts[key.HostID]
	if hc == nil {
		c.mu.Unlock()
		return nil, nil, nil, "", ErrHostNotFound
	}
	sc := hc.sessions[key.SessionID]
	if sc == nil {
		c.mu.Unlock()
		return nil, nil, nil, "", ErrSessionNotFound
	}
	if check != nil {
		if err := check(hc, sc); err != nil {
			c.mu.Unlock()
			return nil, nil, nil, "", err
		}
	}
	needSub := hc.subs[key.SessionID] == ""
	c.mu.Unlock()

	timeout := c.opts.RPCTimeout
	// Allow for upload time over a remote connection. Explicit caller deadlines still win.
	for _, f := range opts.Attachments {
		timeout += time.Duration(len(f.Data)) * time.Second / (512 << 10)
	}
	callCtx, cancel := withDefaultTimeout(ctx, timeout)
	if needSub {
		if err := c.reloadAndSubscribe(callCtx, key.HostID, key.SessionID, rpc); err != nil {
			cancel()
			return nil, nil, nil, "", mapRPCError(err)
		}
	}

	requestID := opts.RequestID
	if requestID == "" {
		requestID = "req-" + uuid.NewString()
	}
	return rpc, callCtx, cancel, requestID, nil
}

func (c *EngineClient) SteerTurn(ctx context.Context, key SessionKey, content string, opts SendOptions) (protocol.TurnSteerResult, error) {
	content = strings.TrimSpace(content)
	if content == "" && len(opts.Attachments) == 0 {
		return protocol.TurnSteerResult{}, nil
	}
	rpc, callCtx, cancel, requestID, err := c.prepareTurnRPC(ctx, key, opts, func(hc *hostConn, _ *sessionCache) error {
		if !slices.Contains(hc.host.Features, protocol.FeatureTurnSteer) {
			return fmt.Errorf("host %s does not support turn.steer", key.HostID)
		}
		return nil
	})
	if err != nil {
		return protocol.TurnSteerResult{}, err
	}
	defer cancel()

	res, err := rpc.SteerTurn(callCtx, protocol.TurnSteerParams{
		SessionID: key.SessionID,
		RequestID: requestID,
		Input: protocol.TurnInput{
			Text:        content,
			Attachments: opts.Attachments,
		},
	})
	if err != nil {
		return protocol.TurnSteerResult{}, mapRPCError(err)
	}
	return res, nil
}

func (c *EngineClient) SendMessage(ctx context.Context, key SessionKey, content string, opts SendOptions) error {
	content = strings.TrimSpace(content)
	if content == "" && len(opts.Attachments) == 0 {
		return nil
	}
	var provider protocol.Provider
	rpc, callCtx, cancel, requestID, err := c.prepareTurnRPC(ctx, key, opts, func(_ *hostConn, sc *sessionCache) error {
		// Waiting on background subagents does not block the user from starting a new parent turn.
		// A stable request ID may replay a request whose accepted response was lost;
		// let the Engine's deduplication check run before rejecting its busy session.
		if opts.RequestID == "" && (sc.session.State == SessionRunning || sc.session.State == SessionWaitingApproval || len(sc.pendingRequests) > 0) {
			return ErrSessionBusy
		}
		if opts.Provider != "" && opts.Provider != sc.session.Provider {
			provider = opts.Provider
		}
		return nil
	})
	if err != nil {
		return err
	}
	defer cancel()

	started, err := rpc.StartTurn(callCtx, protocol.TurnStartParams{
		SessionID:       key.SessionID,
		Provider:        provider,
		RequestID:       requestID,
		Input:           protocol.TurnInput{Text: content, Attachments: opts.Attachments},
		Model:           opts.Model,
		PermissionMode:  opts.PermissionMode,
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

func (c *EngineClient) DismissInterruptedNotice(ctx context.Context, key SessionKey, itemID string) error {
	rpc, err := c.connectedRPC(key.HostID)
	if err != nil {
		return err
	}
	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()

	err = rpc.DismissInterruptedNotice(callCtx, protocol.TurnDismissInterruptedParams{
		SessionID: key.SessionID,
		ItemID:    itemID,
	})
	return mapRPCError(err)
}

func (c *EngineClient) ResolveApproval(ctx context.Context, key SessionKey, approvalID string, approve bool) error {
	return c.ResolveScoped(ctx, key, approvalID, approve, protocol.ApprovalAnswer{})
}
func (c *EngineClient) ResolveScoped(ctx context.Context, key SessionKey, approvalID string, approve bool, answer protocol.ApprovalAnswer) error {
	rpc, err := c.connectedRPC(key.HostID)
	if err != nil {
		return err
	}
	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()

	answer = answer.Normalized()
	if answer != (protocol.ApprovalAnswer{}) {
		c.mu.Lock()
		hc := c.hosts[key.HostID]
		ok := hc != nil && hc.rpc == rpc && slices.Contains(hc.host.Features, protocol.FeatureApprovalOptions)
		c.mu.Unlock()
		if !ok {
			return fmt.Errorf("engine does not support scoped approvals")
		}
	}
	result, err := rpc.RespondApproval(callCtx, protocol.ApprovalRespondParams{ApprovalAnswer: answer,
		SessionID:  key.SessionID,
		ApprovalID: approvalID,
		Approve:    approve,
		RequestID:  "apr-" + uuid.NewString(),
	})
	if err == nil && answer != (protocol.ApprovalAnswer{}) && result.Approval.ApprovalAnswer != answer {
		return fmt.Errorf("engine did not confirm approval details")
	}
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

func (sc *sessionCache) clearFailure() {
	sc.session.ErrorSeq = 0
	sc.failedSeq = 0
	sc.failedUpTo = 0
	sc.failedErr = ""
}

func (sc *sessionCache) appendItem(it Item) Item {
	cp := it
	sc.items = append(sc.items, &cp)
	sc.itemByID[cp.ID] = &cp
	return cloneItem(&cp)
}

func (sc *sessionCache) mergeDirectorySession(sess Session, seq int64) Session {
	sess = sc.preserveNewerMeta(sess, seq)
	if seq >= sc.titleSeq {
		sc.titleSeq = seq
	}
	sess.Rewind = sc.session.Rewind
	sess.Draft = sc.session.Draft
	if sess.Plan == nil && sc.session.Plan != nil {
		sess.Plan = sc.session.Plan.Clone()
	}
	sess.ModelRetry = mergeModelRetry(sc.session.ModelRetry, sess.ModelRetry)
	sess.WorktreeSetup = mergeWorktreeSetup(sc.session.WorktreeSetup, sess.WorktreeSetup)
	if len(sess.TurnTimings) == 0 && len(sc.session.TurnTimings) > 0 {
		sess.TurnTimings = sc.session.TurnTimings
	}
	if len(sess.TurnUsages) == 0 && len(sc.session.TurnUsages) > 0 {
		sess.TurnUsages = cloneTurnUsages(sc.session.TurnUsages)
	}
	if sc.failedSeq > 0 && sess.State == SessionIdle && seq <= sc.failedUpTo {
		sess.State = SessionError
		sess.ErrorSeq = sc.failedSeq
		if sess.ErrorMessage == "" {
			sess.ErrorMessage = sc.failedErr
		}
	} else if sess.State != SessionIdle || seq > sc.failedUpTo {
		sc.clearFailure()
	}
	sc.session = sess
	return sess
}

// preserveNewerMeta keeps what a newer confirmed session.update wrote when next is an older
// view of the same session: a directory listing or snapshot that was already in flight.
func (sc *sessionCache) preserveNewerMeta(next Session, seq int64) Session {
	if seq < sc.titleSeq {
		next.Title = sc.session.Title
		next.GitHub = sc.session.GitHub
		next.Model = sc.session.Model
		next.PermissionMode = sc.session.PermissionMode
		next.ReasoningEffort = sc.session.ReasoningEffort
	}
	if seq < sc.providerSeq && next.Provider == sc.session.Provider && sc.session.ProviderSessionID != "" {
		next.ProviderSessionID = sc.session.ProviderSessionID
	}
	return next
}

func (c *EngineClient) applySnapshotLocked(hc *hostConn, snap protocol.SessionSnapshot) {
	// Events can advance the cache while the snapshot RPC is in flight.
	if existing := hc.sessions[snap.Session.ID]; existing != nil && existing.loaded && snap.LastSeq < existing.lastAppliedSeq {
		return
	}
	titleSeq := snap.LastSeq
	providerSeq := snap.LastSeq
	var (
		prevItems   []*Item
		prevOldest  int64
		prevHasMore bool
		hadEarlier  bool
	)
	sess := convertProtocolSession(hc.host.ID, snap.Session)
	if snap.ActiveTurn != nil && snap.ActiveTurn.Error != "" {
		sess.ErrorMessage = snap.ActiveTurn.Error
	}

	var failedSeq, failedUpTo int64
	var failedErr string
	existing := hc.sessions[snap.Session.ID]
	if existing != nil {
		if existing.loaded && existing.historySeq == snap.HistorySeq && existing.oldestOrder > 0 && snap.OldestOrder > existing.oldestOrder {
			prevItems = existing.items
			prevOldest = existing.oldestOrder
			prevHasMore = existing.hasMoreBefore
			hadEarlier = true
		}
		sess = existing.mergeDirectorySession(sess, snap.LastSeq)
		titleSeq = existing.titleSeq
		if existing.providerSeq > providerSeq {
			providerSeq = existing.providerSeq
		}
		failedSeq = existing.failedSeq
		failedUpTo = existing.failedUpTo
		failedErr = existing.failedErr
	} else if snap.Session.SideParentSessionID == "" {
		hc.sessionOrder = append([]string{snap.Session.ID}, hc.sessionOrder...)
	}
	sess.TurnTimings, _ = mergeTurnTimings(sess.TurnTimings, snap.Turns)
	sess.TurnUsages, _ = mergeTurnUsages(sess.TurnUsages, snap.Turns)
	sess.Rewind = snap.Rewind
	sess.Plan = snap.Plan.Clone()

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
	for _, it := range items {
		if it.Question != nil && it.Question.Status == "pending" {
			pending[it.ID] = true
		}
	}
	for _, ap := range snap.PendingApprovals {
		if ap.Status == protocol.ApprovalPending {
			pending[ap.ID] = true
		}
	}
	sc := &sessionCache{
		session:    sess,
		items:      items,
		itemByID:   byID,
		loaded:     true,
		historySeq: snap.HistorySeq, lastAppliedSeq: snap.LastSeq,
		titleSeq:        titleSeq,
		providerSeq:     providerSeq,
		failedSeq:       failedSeq,
		failedUpTo:      failedUpTo,
		failedErr:       failedErr,
		oldestOrder:     oldestOrder,
		hasMoreBefore:   hasMoreBefore,
		pendingRequests: pending,
	}
	if len(pending) > 0 {
		sc.session.State = SessionWaitingApproval
		sc.clearFailure()
	}
	hc.sessions[sess.ID] = sc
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
			existing.mergeDirectorySession(sess, ps.LastSeq)
			nextMap[ps.ID] = existing
		} else {
			nextMap[ps.ID] = &sessionCache{
				session:         sess,
				itemByID:        make(map[string]*Item),
				lastAppliedSeq:  ps.LastSeq,
				pendingRequests: make(map[string]bool),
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

func (c *EngineClient) RenameSession(ctx context.Context, key SessionKey, title string) error {
	return c.updateMetadata(ctx, key, protocol.SessionUpdateParams{SessionID: key.SessionID, Title: &title})
}

// RegenerateSessionTitle asks the session's Engine to regenerate its title from
// its conversation history via an isolated read-only turn.
func (c *EngineClient) RegenerateSessionTitle(ctx context.Context, key SessionKey) (protocol.SessionRegenerateTitleResult, error) {
	c.mu.Lock()
	hc, ok := c.hosts[key.HostID]
	if !ok {
		c.mu.Unlock()
		return protocol.SessionRegenerateTitleResult{}, ErrHostNotFound
	}
	if hc.rpc == nil || hc.host.ConnState != ConnConnected {
		c.mu.Unlock()
		return protocol.SessionRegenerateTitleResult{}, ErrHostOffline
	}
	if !slices.Contains(hc.host.Features, protocol.FeatureSessionRegenerateTitle) {
		c.mu.Unlock()
		return protocol.SessionRegenerateTitleResult{}, ErrTitleRegenerateUnsupported
	}
	rpc := hc.rpc
	c.mu.Unlock()

	timeout := max(c.opts.RPCTimeout, 45*time.Second)
	callCtx, cancel := withDefaultTimeout(ctx, timeout)
	defer cancel()

	res, err := rpc.RegenerateSessionTitle(callCtx, protocol.SessionRegenerateTitleParams{SessionID: key.SessionID})
	if err != nil {
		return protocol.SessionRegenerateTitleResult{}, mapRPCError(err)
	}
	if res.Updated && res.Session.ID != "" {
		c.mu.Lock()
		hc := c.hosts[key.HostID]
		if hc != nil && hc.rpc == rpc {
			if sc := hc.sessions[key.SessionID]; sc != nil && res.Session.LastSeq > max(sc.lastAppliedSeq, sc.titleSeq) {
				sc.titleSeq = res.Session.LastSeq
				sc.session.Title = res.Session.Title
				if sc.failedSeq > 0 && res.Session.LastSeq > sc.failedUpTo {
					sc.failedUpTo = res.Session.LastSeq
				}
				sess := sc.session
				c.mu.Unlock()
				c.emit(Event{Kind: EventSessionUpdated, HostID: key.HostID, SessionID: key.SessionID, Session: &sess})
				return res, nil
			}
		}
		c.mu.Unlock()
	}
	return res, nil
}
func (c *EngineClient) ChangeGitHubLink(ctx context.Context, key SessionKey, change protocol.LinkChange) error {
	return c.updateMetadata(ctx, key, protocol.SessionUpdateParams{SessionID: key.SessionID, GitHub: &change})
}

// UpdateSession persists the composer's selections (model, permission mode, reasoning effort)
// on an existing session without starting a turn, so switching sessions and other devices
// restore them. Nil params fields keep their stored value.
func (c *EngineClient) UpdateSession(ctx context.Context, key SessionKey, params protocol.SessionUpdateParams) error {
	params.SessionID = key.SessionID
	return c.updateMetadata(ctx, key, params)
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
	sc.session.Model = updated.Model
	sc.session.PermissionMode = updated.PermissionMode
	sc.session.ReasoningEffort = updated.ReasoningEffort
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

// hostSupportsWorktreeChoice reports whether the Engine behind host takes a
// worktree choice with a session delete; only an Engine that said so in its
// hello is asked.
func hostSupportsWorktreeChoice(host Host) bool {
	return slices.Contains(host.Features, protocol.FeatureSessionDeleteWorktree)
}
