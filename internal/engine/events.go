package engine

import (
	"maps"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/google/uuid"
)

// Subscription delivers ordered SessionEvents to one consumer with slow-client eviction signaling.
type Subscription struct {
	ID        string
	SessionID string
	// AfterSeq is the cursor the subscription was started from: it carries every event with a
	// higher seq and never one at or below it.
	AfterSeq int64
	Events   <-chan protocol.SessionEvent
	evicted  *atomic.Bool
	cancel   func()
}

// Evicted reports whether the Engine dropped this subscription due to slow-consumer overflow.
func (s *Subscription) Evicted() bool {
	return s != nil && s.evicted != nil && s.evicted.Load()
}

// Close detaches the subscription from the Engine.
func (s *Subscription) Close() {
	if s != nil && s.cancel != nil {
		s.cancel()
	}
}

type subscriber struct {
	id        string
	sessionID string
	live      chan protocol.SessionEvent
	out       chan protocol.SessionEvent
	done      chan struct{}
	evicted   atomic.Bool
	once      sync.Once
}

func (s *subscriber) stop() {
	s.once.Do(func() {
		close(s.done)
	})
}

func (s *subscriber) evict() {
	s.evicted.Store(true)
	s.stop()
}

func (e *Engine) publishHost(ev protocol.SessionEvent) {
	e.pubMu.Lock()
	hooks := slices.Collect(maps.Values(e.hostHooks))
	e.pubMu.Unlock()
	for _, fn := range hooks {
		fn(ev)
	}
}

// AddHostHook subscribes to changes that affect the directory independently of open transcripts.
func (e *Engine) AddHostHook(fn func(protocol.SessionEvent)) func() {
	if fn == nil {
		return func() {}
	}
	e.pubMu.Lock()
	if e.hostHooks == nil {
		e.hostHooks = make(map[uint64]func(protocol.SessionEvent))
	}
	e.nextHostHookID++
	id := e.nextHostHookID
	e.hostHooks[id] = fn
	e.pubMu.Unlock()
	return func() {
		e.pubMu.Lock()
		delete(e.hostHooks, id)
		e.pubMu.Unlock()
	}
}

// Subscribe attaches a bounded per-session subscriber and replays ALL persisted events with
// seq > afterSeq (paginated across any length) before switching seamlessly to live delivery.
// If the subscriber falls behind and overflows, it is evicted cleanly (Evicted() == true).
func (e *Engine) Subscribe(sessionID string, afterSeq int64) (*Subscription, error) {
	sub := &subscriber{
		id:        "sub-" + uuid.NewString()[:8],
		sessionID: sessionID,
		live:      make(chan protocol.SessionEvent, subscriberQueueCap),
		out:       make(chan protocol.SessionEvent, subscriberQueueCap),
		done:      make(chan struct{}),
	}

	// Register live channel BEFORE querying SQLite so any event committed during replay
	// is captured in sub.live and deduplicated by seq (zero-gap handoff).
	e.pubMu.Lock()
	if e.subs[sessionID] == nil {
		e.subs[sessionID] = make(map[string]*subscriber)
	}
	e.subs[sessionID][sub.id] = sub
	e.pubMu.Unlock()

	firstBatch, err := e.store.ListEventsAfter(sessionID, afterSeq, replayPageSize)
	if err != nil {
		e.detachSubscriber(sub)
		return nil, err
	}

	go func() {
		defer close(sub.out)
		defer e.detachSubscriber(sub)

		lastSent := afterSeq
		var liveBacklog []protocol.SessionEvent

		// Helper that emits ev to sub.out while continuously draining sub.live into liveBacklog
		// so a burst during paginated replay never fills sub.live and triggers premature eviction.
		emitWithDrain := func(ev protocol.SessionEvent) bool {
			if ev.Seq <= lastSent {
				return true
			}
			ev = e.withEventBranch(ev)
			for {
				select {
				case sub.out <- ev:
					lastSent = ev.Seq
					return true
				case liveEv := <-sub.live:
					if len(liveBacklog) >= maxLiveBacklog {
						sub.evict()
						return false
					}
					liveBacklog = append(liveBacklog, liveEv)
				case <-sub.done:
					return false
				}
			}
		}

		// Concurrent commit+publish paths on the same session can deliver a higher seq to sub.live
		// before a lower already-committed seq. Replay any (lastSent, targetSeq) gap from SQLite so
		// subscribers receive strict seq order without dropping the slower publisher's event.
		catchUpGap := func(targetSeq int64, emit func(protocol.SessionEvent) bool) bool {
			for targetSeq > lastSent+1 {
				select {
				case <-sub.done:
					return false
				default:
				}
				batch, err := e.store.ListEventsAfter(sessionID, lastSent, replayPageSize)
				if err != nil {
					select {
					case <-sub.done:
					default:
						sub.evict()
					}
					return false
				}
				if len(batch) == 0 {
					return true
				}
				progressed := false
				for _, missed := range batch {
					if missed.Seq >= targetSeq {
						return true
					}
					if missed.Seq <= lastSent {
						continue
					}
					if !emit(missed) {
						return false
					}
					progressed = true
				}
				if !progressed || len(batch) < replayPageSize {
					return true
				}
			}
			return true
		}

		// 1. Emit paginated historical replay until caught up with SQLite.
		batch := firstBatch
		for {
			for _, ev := range batch {
				if !emitWithDrain(ev) {
					return
				}
			}
			if len(batch) < replayPageSize {
				break
			}
			nextBatch, err := e.store.ListEventsAfter(sessionID, lastSent, replayPageSize)
			if err != nil {
				sub.evict()
				return
			}
			batch = nextBatch
		}

		// 2. Drain any live events buffered during replay in strict seq order.
		for i := 0; i < len(liveBacklog); i++ {
			ev := liveBacklog[i]
			if ev.Seq <= lastSent {
				continue
			}
			if ev.Seq > lastSent+1 && !catchUpGap(ev.Seq, emitWithDrain) {
				return
			}
			if !emitWithDrain(ev) {
				return
			}
		}
		liveBacklog = nil

		emitLive := func(ev protocol.SessionEvent) bool {
			if ev.Seq <= lastSent {
				return true
			}
			select {
			case sub.out <- ev:
				lastSent = ev.Seq
				return true
			case <-sub.done:
				return false
			default:
				sub.evict()
				return false
			}
		}
		emitLiveReplay := func(ev protocol.SessionEvent) bool {
			return emitLive(e.withEventBranch(ev))
		}

		// 3. Steady-state live forwarding (non-blocking eviction if consumer stops reading sub.out).
		for {
			select {
			case ev := <-sub.live:
				if ev.Seq <= lastSent {
					continue
				}
				if ev.Seq > lastSent+1 && !catchUpGap(ev.Seq, emitLiveReplay) {
					return
				}
				if !emitLive(ev) {
					return
				}
			case <-sub.done:
				return
			}
		}
	}()

	return &Subscription{
		ID:        sub.id,
		SessionID: sessionID,
		AfterSeq:  afterSeq,
		Events:    sub.out,
		evicted:   &sub.evicted,
		cancel:    sub.stop,
	}, nil
}

func (e *Engine) detachSubscriber(sub *subscriber) {
	sub.stop()
	e.pubMu.Lock()
	if group, ok := e.subs[sub.sessionID]; ok {
		delete(group, sub.id)
		if len(group) == 0 {
			delete(e.subs, sub.sessionID)
		}
	}
	e.pubMu.Unlock()
}

func (e *Engine) publish(ev protocol.SessionEvent) {
	ev = e.withEventBranch(ev)
	if ev.Kind == protocol.EventSessionUpdated && ev.ItemID == "" {
		summary := ev
		summary.Kind = protocol.EventSessionSummary
		e.publishHost(summary)
	}
	// Lifecycle changes must reach clients that never opened this conversation
	// (including side chats shown in an open parent panel) or exhausted their
	// background subscription budget. Transcript streaming remains subscription-scoped;
	// sequence gaps use the normal snapshot resync.
	if protocol.IsLifecycleEvent(ev.Kind) {
		e.publishHost(ev)
	}
	var dirs []string
	e.pubMu.Lock()
	switch ev.Kind {
	case protocol.EventTurnFinished, protocol.EventTurnCancelled, protocol.EventTurnFailed, protocol.EventTurnInterrupted:
		delete(e.pendingTitles, ev.TurnID)
		dirs = e.attachmentDirs[ev.TurnID]
		delete(e.attachmentDirs, ev.TurnID)
	}
	group := e.subs[ev.SessionID]
	targets := make([]*subscriber, 0, len(group))
	for _, sub := range group {
		targets = append(targets, sub)
	}
	e.pubMu.Unlock()
	for _, dir := range dirs {
		removeAttachmentDir(dir)
	}

	for _, sub := range targets {
		select {
		case <-sub.done:
			continue
		default:
		}
		select {
		case sub.live <- ev:
		default:
			sub.evict()
			e.detachSubscriber(sub)
		}
	}
}
