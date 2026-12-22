package client

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/rpcclient"
)

func (c *EngineClient) unsubscribeWithTimeout(parent context.Context, rpc *rpcclient.Client, subID string) {
	if rpc == nil || subID == "" {
		return
	}
	unsubCtx, cancel := context.WithTimeout(parent, 2*time.Second)
	_ = rpc.Unsubscribe(unsubCtx, subID)
	cancel()
}

func (c *EngineClient) commitSubscription(hostID, sessionID string, rpc *rpcclient.Client, subID string) {
	var redundantSubID string
	c.mu.Lock()
	if hc, ok := c.hosts[hostID]; ok && hc.rpc == rpc {
		if existing := hc.subs[sessionID]; existing != "" && existing != subID {
			// Another concurrent reloadAndSubscribe won first; unsubscribe the superseded ID cleanly.
			redundantSubID = existing
		}
		hc.subs[sessionID] = subID
	} else {
		redundantSubID = subID
	}
	c.mu.Unlock()

	c.unsubscribeWithTimeout(c.baseCtx, rpc, redundantSubID)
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

	c.unsubscribeWithTimeout(ctx, rpc, oldSubID)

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

	c.commitSubscription(hostID, sessionID, rpc, subRes.SubscriptionID)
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
	c.commitSubscription(hostID, sessionID, rpc, subRes.SubscriptionID)
	return nil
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
				// Guard against emitting a coalesced stale delta after a newer snapshot/completion,
				// and materialize the authoritative Item.Markdown from the per-item builder once per flush.
				c.mu.Lock()
				stale := true
				if hc, ok := c.hosts[hostID]; ok && hc == targetHC && hc.rpc == rpc {
					if sc, ok := hc.sessions[k.sessionID]; ok {
						if ev.Seq == 0 || ev.Seq >= sc.lastAppliedSeq {
							if cur, ok := sc.itemByID[k.itemID]; ok && cur.Streaming {
								sc.materializeStreamingItem(k.itemID, cur)
								cp := cloneItem(cur)
								ev.Item = &cp
								stale = false
							}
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

func (hc *hostConn) claimIdleSubscriptionLocked(sessionID string) string {
	if sessionID == "" || hc.activeSessionID == sessionID || hc.panelWatched[sessionID] > 0 {
		return ""
	}
	sc := hc.sessions[sessionID]
	if sc == nil || sessionHasBackgroundWork(sc.session) {
		return ""
	}
	subscription := hc.subs[sessionID]
	delete(hc.subs, sessionID)
	return subscription
}

func (c *EngineClient) claimIdleSubscription(hostID, sessionID string, rpc *rpcclient.Client) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if hc := c.hosts[hostID]; hc != nil && hc.rpc == rpc {
		return hc.claimIdleSubscriptionLocked(sessionID)
	}
	return ""
}
