package client

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

func TestSessionCacheStreamingAndCompletion(t *testing.T) {
	sc := &sessionCache{
		session:         Session{ID: "s1", HostID: "h1", State: SessionRunning, ActiveTurnID: "t1"},
		itemByID:        map[string]*Item{},
		pendingRequests: map[string]bool{},
	}
	now := time.Now().UTC()

	// Thinking delta: initial add, delta append, full text overwrite, then completion preserving DurationMS.
	ev1, ok := sc.applyStreamingDelta("h1", protocol.SessionEvent{
		SessionID: "s1", TurnID: "t1", ItemID: "th1", Seq: 1, Timestamp: now,
		Payload: json.RawMessage(`{"delta":"step 1"}`),
	}, ItemThinking)
	if !ok || ev1.Kind != EventItemAdded || ev1.Item.Kind != ItemThinking || ev1.Item.Markdown != "step 1" || !ev1.Item.Streaming {
		t.Fatalf("unexpected initial thinking event: %+v ok=%v", ev1, ok)
	}

	ev2, ok := sc.applyStreamingDelta("h1", protocol.SessionEvent{
		SessionID: "s1", TurnID: "t1", ItemID: "th1", Seq: 2, Timestamp: now,
		Payload: json.RawMessage(`{"delta":" + step 2"}`),
	}, ItemThinking)
	if !ok || ev2.Kind != EventItemDelta || ev2.Item.Markdown != "step 1 + step 2" || !ev2.Item.Streaming {
		t.Fatalf("unexpected appended thinking delta: %+v ok=%v", ev2, ok)
	}

	ev3, ok := sc.applyStreamingDelta("h1", protocol.SessionEvent{
		SessionID: "s1", TurnID: "t1", ItemID: "th1", Seq: 3, Timestamp: now,
		Payload: json.RawMessage(`{"text":"rewritten thought"}`),
	}, ItemThinking)
	if !ok || ev3.Kind != EventItemDelta || ev3.Item.Markdown != "rewritten thought" {
		t.Fatalf("unexpected text-overwrite thinking delta: %+v ok=%v", ev3, ok)
	}

	thinkMsg, _ := json.Marshal(protocol.MessagePayload{Text: "final thought", DurationMS: 420})
	thinkCompletedPayload, _ := json.Marshal(protocol.Item{
		ID: "th1", SessionID: "s1", TurnID: "t1", Kind: protocol.ItemThinking,
		Payload: thinkMsg,
	})
	_, ev4, ok := sc.applyProtocolItem("h1", protocol.SessionEvent{
		SessionID: "s1", TurnID: "t1", ItemID: "th1", Seq: 4, Timestamp: now,
		Payload: thinkCompletedPayload,
	}, Host{ID: "h1"}, Workspace{}, true, func(existing *Item, next Item) {
		existing.Markdown = next.Markdown
		existing.DurationMS = next.DurationMS
		existing.Streaming = false
	})
	if !ok || ev4.Kind != EventItemCompleted || ev4.Item.Streaming || ev4.Item.DurationMS != 420 || ev4.Item.Markdown != "final thought" {
		t.Fatalf("unexpected thinking completion: %+v ok=%v", ev4, ok)
	}

	// Assistant message delta and completion share the same path with ItemAssistantMessage.
	msgEv, ok := sc.applyStreamingDelta("h1", protocol.SessionEvent{
		SessionID: "s1", TurnID: "t1", ItemID: "m1", Seq: 5, Timestamp: now,
		Payload: json.RawMessage(`{"delta":"hello"}`),
	}, ItemAssistantMessage)
	if !ok || msgEv.Kind != EventItemAdded || msgEv.Item.Kind != ItemAssistantMessage || msgEv.Item.Markdown != "hello" {
		t.Fatalf("unexpected assistant message delta: %+v ok=%v", msgEv, ok)
	}
}

func TestSessionCacheDeferredDeltaMaterializationAndPanelSnapshot(t *testing.T) {
	c := NewEngineClient(EngineClientOptions{DeltaCoalesce: 20 * time.Millisecond})
	defer c.Close()

	c.AddHost(HostConfig{ID: "h1", Name: "H1", Kind: HostLocal})
	c.mu.Lock()
	hc := c.hosts["h1"]
	hc.sessions["s1"] = &sessionCache{
		session:         Session{ID: "s1", HostID: "h1", State: SessionRunning, ActiveTurnID: "t1"},
		itemByID:        map[string]*Item{},
		pendingRequests: map[string]bool{},
		loaded:          true,
	}
	c.mu.Unlock()

	now := time.Now().UTC()
	// First delta creates the item and emits EventItemAdded with initial text.
	evs, resync := c.applyProtocolEvent("h1", nil, protocol.SessionEvent{
		Kind: protocol.EventMessageDelta, SessionID: "s1", TurnID: "t1", ItemID: "m1", Seq: 1, Timestamp: now,
		Payload: json.RawMessage(`{"delta":"chunk-1 "}`),
	})
	if resync || len(evs) != 1 || evs[0].Kind != EventItemAdded || evs[0].Item == nil || evs[0].Item.Markdown != "chunk-1 " {
		t.Fatalf("unexpected initial delta event: evs=%+v resync=%v", evs, resync)
	}

	// Subsequent deltas under coalescing must append into strings.Builder without cloning Item per chunk.
	for i, chunk := range []string{"chunk-2 ", "chunk-3"} {
		evs, resync = c.applyProtocolEvent("h1", nil, protocol.SessionEvent{
			Kind: protocol.EventMessageDelta, SessionID: "s1", TurnID: "t1", ItemID: "m1", Seq: int64(i + 2), Timestamp: now,
			Payload: json.RawMessage(`{"delta":"` + chunk + `"}`),
		})
		if resync || len(evs) != 1 || evs[0].Kind != EventItemDelta {
			t.Fatalf("unexpected coalesced delta %d: evs=%+v resync=%v", i, evs, resync)
		}
		if evs[0].Item != nil {
			t.Fatalf("expected deferred materialization (Item == nil) for uncoalesced delta %d, got %+v", i, evs[0].Item)
		}
	}

	// PanelSnapshot must materialize the buffered builder text immediately.
	_, items, _, err := c.PanelSnapshot(SessionKey{HostID: "h1", SessionID: "s1"})
	if err != nil || len(items) != 1 || items[0].Markdown != "chunk-1 chunk-2 chunk-3" {
		t.Fatalf("PanelSnapshot did not materialize buffered deltas: items=%+v err=%v", items, err)
	}

	// Backward compatibility: explicit "text" payload replaces builder contents.
	evs, resync = c.applyProtocolEvent("h1", nil, protocol.SessionEvent{
		Kind: protocol.EventMessageDelta, SessionID: "s1", TurnID: "t1", ItemID: "m1", Seq: 4, Timestamp: now,
		Payload: json.RawMessage(`{"text":"rewritten"}`),
	})
	if resync || len(evs) != 1 || evs[0].Kind != EventItemDelta || evs[0].Item != nil {
		t.Fatalf("unexpected rewrite delta: evs=%+v resync=%v", evs, resync)
	}
	_, items, _, err = c.PanelSnapshot(SessionKey{HostID: "h1", SessionID: "s1"})
	if err != nil || len(items) != 1 || items[0].Markdown != "rewritten" {
		t.Fatalf("PanelSnapshot after rewrite: items=%+v err=%v", items, err)
	}

	// Completion clears the per-item streamBuilder and sets authoritative text.
	msgPayload, _ := json.Marshal(protocol.MessagePayload{Text: "final text"})
	itemPayload, _ := json.Marshal(protocol.Item{
		ID: "m1", SessionID: "s1", TurnID: "t1", Kind: protocol.ItemAssistantMessage, Status: "completed", Payload: msgPayload,
	})
	evs, resync = c.applyProtocolEvent("h1", nil, protocol.SessionEvent{
		Kind: protocol.EventMessageCompleted, SessionID: "s1", TurnID: "t1", ItemID: "m1", Seq: 5, Timestamp: now,
		Payload: itemPayload,
	})
	if resync || len(evs) != 1 || evs[0].Kind != EventItemCompleted || evs[0].Item.Markdown != "final text" || evs[0].Item.Streaming {
		t.Fatalf("unexpected completion event: evs=%+v resync=%v", evs, resync)
	}
	c.mu.Lock()
	_, builderStillPresent := c.hosts["h1"].sessions["s1"].streamBuilders["m1"]
	c.mu.Unlock()
	if builderStillPresent {
		t.Fatal("expected streamBuilder to be cleaned up on item completion")
	}
}

func TestSessionCacheMergeDirectoryAndApprovalSettlement(t *testing.T) {
	sc := &sessionCache{
		session: Session{
			ID:           "s1",
			HostID:       "h1",
			Title:        "Newer Title",
			Draft:        "unsent draft",
			GitHub:       []string{"https://github.com/org/repo/pull/1"},
			State:        SessionError,
			ErrorSeq:     10,
			ErrorMessage: "boom",
		},
		titleSeq:        12,
		failedSeq:       10,
		failedUpTo:      11,
		failedErr:       "boom",
		itemByID:        map[string]*Item{},
		pendingRequests: map[string]bool{"ap1": true},
	}

	// Older seq preserves newer title/GitHub, draft, and sticky failure state.
	merged := sc.mergeDirectorySession(Session{ID: "s1", HostID: "h1", Title: "Stale Title", State: SessionIdle}, 11)
	if merged.Title != "Newer Title" || len(merged.GitHub) != 1 || merged.Draft != "unsent draft" {
		t.Fatalf("stale directory overwrote metadata/draft: %+v", merged)
	}
	if merged.State != SessionError || merged.ErrorSeq != 10 || merged.ErrorMessage != "boom" {
		t.Fatalf("expected sticky failure preserved at seq 11, got %+v", merged)
	}

	// Newer seq advances titleSeq and clears stale failure.
	merged2 := sc.mergeDirectorySession(Session{ID: "s1", HostID: "h1", Title: "Confirmed Title", State: SessionIdle}, 15)
	if merged2.Title != "Confirmed Title" || sc.titleSeq != 15 || merged2.State != SessionIdle || sc.failedSeq != 0 {
		t.Fatalf("newer directory should advance title and clear failure: %+v sc=%+v", merged2, sc)
	}

	// Approval settlement transitions back to running when active turn exists.
	sc.session.ActiveTurnID = "t2"
	sc.session.State = SessionWaitingApproval
	sc.appendItem(Item{ID: "item-ap1", Kind: ItemApproval, Approval: &Approval{ID: "ap1", Decision: ApprovalPending}})
	evs := sc.settleApproval("h1", protocol.SessionEvent{SessionID: "s1", Seq: 16}, "ap1", ApprovalExpired)
	if len(evs) != 2 || evs[0].Kind != EventApprovalUpdate || evs[0].Item.Approval.Decision != ApprovalExpired {
		t.Fatalf("unexpected approval settlement events: %+v", evs)
	}
	if sc.session.State != SessionRunning {
		t.Fatalf("expected SessionRunning after clearing pending approvals with active turn, got %v", sc.session.State)
	}
}

func TestDetachLocalHostAndRemoveHostShareTeardown(t *testing.T) {
	c := NewEngineClient(EngineClientOptions{DeltaCoalesce: -1})
	defer c.Close()

	c.AddHost(HostConfig{ID: "local", Name: "Local", Kind: HostLocal})
	c.AddHost(HostConfig{ID: "remote", Name: "Remote", Kind: HostRemote, URL: "wss://example.invalid/ws"})

	localCtx, localCancel := context.WithCancel(context.Background())
	remoteCtx, remoteCancel := context.WithCancel(context.Background())
	c.mu.Lock()
	c.hosts["local"].connectCancel = localCancel
	c.hosts["remote"].connectCancel = remoteCancel
	c.mu.Unlock()

	if err := c.RemoveHost(context.Background(), "local"); err == nil {
		t.Fatal("expected RemoveHost on local host to fail")
	}
	c.DetachLocalHost("local")
	if localCtx.Err() == nil {
		t.Fatal("expected DetachLocalHost to cancel in-flight dial")
	}
	if err := c.RemoveHost(context.Background(), "remote"); err != nil {
		t.Fatalf("RemoveHost(remote): %v", err)
	}
	if remoteCtx.Err() == nil {
		t.Fatal("expected RemoveHost to cancel in-flight dial")
	}
	if len(c.Hosts()) != 0 {
		t.Fatalf("expected 0 hosts remaining, got %+v", c.Hosts())
	}
}

func TestSessionSummaryOrderingAndSideChatGuards(t *testing.T) {
	c := NewEngineClient(EngineClientOptions{DeltaCoalesce: -1})
	defer c.Close()
	c.AddHost(HostConfig{ID: "h1", Name: "H1", Kind: HostLocal})
	c.mu.Lock()
	hc := c.hosts["h1"]
	hc.sessions["s1"] = &sessionCache{
		session:         Session{ID: "s1", HostID: "h1", Provider: ProviderCodex, Model: "gpt-5.4", PermissionMode: PermAsk},
		itemByID:        map[string]*Item{},
		pendingRequests: map[string]bool{},
		lastAppliedSeq:  1,
	}
	c.mu.Unlock()

	// Newer summary (seq 3) updates model, permission, and usage.
	tokens := int64(1200)
	sumPayload, _ := json.Marshal(protocol.Session{
		ID:             "s1",
		Provider:       ProviderCodex,
		Model:          "gpt-5.5",
		PermissionMode: PermWorkspaceWrite,
		Title:          "Newer Title",
		Usage:          protocol.ContextUsage{Tokens: &tokens, Window: 100000},
	})
	evs, resync := c.applyProtocolEvent("h1", nil, protocol.SessionEvent{
		Kind: protocol.EventSessionSummary, SessionID: "s1", Seq: 3, Payload: sumPayload,
	})
	if resync || len(evs) != 1 || evs[0].Session.Model != "gpt-5.5" || evs[0].Session.PermissionMode != PermWorkspaceWrite {
		t.Fatalf("unexpected summary event result: evs=%+v resync=%v", evs, resync)
	}

	// Older turn.accepted (seq 2 < titleSeq 3) must NOT revert Model/PermissionMode/Usage,
	// while still advancing lifecycle state to SessionRunning.
	accPayload, _ := json.Marshal(map[string]any{
		"turn":            protocol.Turn{ID: "t1", Provider: ProviderCodex},
		"title":           "Old Title",
		"model":           "gpt-5.4",
		"permission_mode": PermAsk,
	})
	evs, resync = c.applyProtocolEvent("h1", nil, protocol.SessionEvent{
		Kind: protocol.EventTurnAccepted, SessionID: "s1", TurnID: "t1", Seq: 2, Payload: accPayload,
	})
	if resync || len(evs) != 1 {
		t.Fatalf("unexpected turn.accepted result: evs=%+v resync=%v", evs, resync)
	}
	got := evs[0].Session
	if got.State != SessionRunning || got.ActiveTurnID != "t1" {
		t.Fatalf("expected SessionRunning with ActiveTurnID=t1, got %+v", got)
	}
	if got.Model != "gpt-5.5" || got.PermissionMode != PermWorkspaceWrite || got.Title != "Newer Title" || got.Usage.Window != 100000 {
		t.Fatalf("older turn.accepted reverted newer summary metadata: %+v", got)
	}

	// Stale summary (seq 3 <= titleSeq 3) is ignored.
	stalePayload, _ := json.Marshal(protocol.Session{ID: "s1", Title: "Stale", Model: "old"})
	evs, resync = c.applyProtocolEvent("h1", nil, protocol.SessionEvent{
		Kind: protocol.EventSessionSummary, SessionID: "s1", Seq: 3, Payload: stalePayload,
	})
	if resync || len(evs) != 0 {
		t.Fatalf("expected stale summary ignored, got evs=%+v resync=%v", evs, resync)
	}

	// Side-chat summary for an unknown parent is ignored.
	orphanSide, _ := json.Marshal(protocol.Session{ID: "side-orphan", SideParentSessionID: "missing-parent", Title: "Orphan"})
	evs, resync = c.applyProtocolEvent("h1", nil, protocol.SessionEvent{
		Kind: protocol.EventSessionSummary, SessionID: "side-orphan", Seq: 0, Payload: orphanSide,
	})
	if resync || len(evs) != 0 {
		t.Fatalf("expected orphan side-chat summary ignored, got evs=%+v resync=%v", evs, resync)
	}
}

func TestReasoningEffortFollowsEventsAndSurvivesStaleDirectory(t *testing.T) {
	c := NewEngineClient(EngineClientOptions{DeltaCoalesce: -1})
	defer c.Close()
	c.AddHost(HostConfig{ID: "h1", Name: "H1", Kind: HostLocal})
	c.mu.Lock()
	hc := c.hosts["h1"]
	hc.sessions["s1"] = &sessionCache{
		session:         Session{ID: "s1", HostID: "h1", Provider: ProviderCodex, Model: "gpt-5.4", PermissionMode: PermAsk, ReasoningEffort: "high"},
		itemByID:        map[string]*Item{},
		pendingRequests: map[string]bool{},
		lastAppliedSeq:  1,
	}
	c.mu.Unlock()

	// The Engine's reply to another device's session.update reaches idle sessions as a summary.
	sumPayload, _ := json.Marshal(protocol.Session{ID: "s1", Provider: ProviderCodex, Model: "gpt-5.4", PermissionMode: PermAsk, ReasoningEffort: "low"})
	evs, resync := c.applyProtocolEvent("h1", nil, protocol.SessionEvent{Kind: protocol.EventSessionSummary, SessionID: "s1", Seq: 3, Payload: sumPayload})
	if resync || len(evs) != 1 || evs[0].Session.ReasoningEffort != "low" {
		t.Fatalf("summary did not carry the stored level: evs=%+v resync=%v", evs, resync)
	}
	// A directory listing that left before that reply keeps the newer selection.
	c.mu.Lock()
	hc.sessions["s1"].mergeDirectorySession(Session{ID: "s1", HostID: "h1", Provider: ProviderCodex, Model: "gpt-5.4", PermissionMode: PermAsk, ReasoningEffort: "high"}, 2)
	got := hc.sessions["s1"].session
	c.mu.Unlock()
	if got.ReasoningEffort != "low" {
		t.Fatalf("stale directory listing reverted the level to %q", got.ReasoningEffort)
	}

	// turn.accepted reports the level the accepted turn was sent with.
	accPayload, _ := json.Marshal(map[string]any{
		"turn": protocol.Turn{ID: "t1", Provider: ProviderCodex}, "model": "gpt-5.4", "permission_mode": PermAsk, "reasoning_effort": "max",
	})
	evs, resync = c.applyProtocolEvent("h1", nil, protocol.SessionEvent{Kind: protocol.EventTurnAccepted, SessionID: "s1", TurnID: "t1", Seq: 4, Payload: accPayload})
	if resync || len(evs) != 1 || evs[0].Session.ReasoningEffort != "max" {
		t.Fatalf("turn.accepted did not carry the sent level: evs=%+v resync=%v", evs, resync)
	}

	// session.updated delivers another device's composer change to subscribers.
	updPayload, _ := json.Marshal(protocol.Session{ID: "s1", Provider: ProviderCodex, Model: "gpt-5.4", PermissionMode: PermAsk, ReasoningEffort: "medium", Status: protocol.SessionReady})
	evs, resync = c.applyProtocolEvent("h1", nil, protocol.SessionEvent{Kind: protocol.EventSessionUpdated, SessionID: "s1", Seq: 5, Payload: updPayload})
	if resync || len(evs) != 1 || evs[0].Session.ReasoningEffort != "medium" {
		t.Fatalf("session.updated did not carry the stored level: evs=%+v resync=%v", evs, resync)
	}
}

func TestProviderSessionIDFollowsEventsAndProviderSwitch(t *testing.T) {
	c := NewEngineClient(EngineClientOptions{DeltaCoalesce: -1})
	defer c.Close()
	c.AddHost(HostConfig{ID: "h1", Name: "H1", Kind: HostLocal})
	c.mu.Lock()
	hc := c.hosts["h1"]
	hc.sessions["s1"] = &sessionCache{
		session:         Session{ID: "s1", HostID: "h1", Provider: ProviderCodex, Model: "gpt-5.4", Title: "Current Title"},
		itemByID:        map[string]*Item{},
		pendingRequests: map[string]bool{},
		lastAppliedSeq:  4,
		titleSeq:        4,
	}
	c.mu.Unlock()

	// RecordProviderThread publishes a summary at the turn's seq (<= lastAppliedSeq) without
	// advancing last_seq. It updates ProviderSessionID without regressing newer title/model.
	sumPayload, _ := json.Marshal(protocol.Session{
		ID:                "s1",
		Provider:          ProviderCodex,
		ProviderSessionID: "th-codex-1",
		Model:             "stale-model",
		Title:             "Stale Title",
	})
	evs, resync := c.applyProtocolEvent("h1", nil, protocol.SessionEvent{
		Kind: protocol.EventSessionSummary, SessionID: "s1", Seq: 3, Payload: sumPayload,
	})
	if resync || len(evs) != 1 {
		t.Fatalf("expected provider session summary update, got evs=%+v resync=%v", evs, resync)
	}
	if evs[0].Session.ProviderSessionID != "th-codex-1" || evs[0].Session.Title != "Current Title" || evs[0].Session.Model != "gpt-5.4" {
		t.Fatalf("unexpected session after provider summary: %+v", evs[0].Session)
	}

	// Stale directory listing (seq 2 < providerSeq 3) must not erase the recorded ProviderSessionID.
	c.mu.Lock()
	hc.sessions["s1"].mergeDirectorySession(Session{ID: "s1", HostID: "h1", Provider: ProviderCodex, Model: "gpt-5.4", Title: "Current Title"}, 2)
	got := hc.sessions["s1"].session
	c.mu.Unlock()
	if got.ProviderSessionID != "th-codex-1" {
		t.Fatalf("stale directory erased ProviderSessionID: %q", got.ProviderSessionID)
	}

	// Switching provider on turn.accepted clears the previous provider's session ID.
	accPayload, _ := json.Marshal(map[string]any{
		"turn": protocol.Turn{ID: "t2", Provider: ProviderClaude}, "model": "claude-sonnet-4.6",
	})
	evs, resync = c.applyProtocolEvent("h1", nil, protocol.SessionEvent{
		Kind: protocol.EventTurnAccepted, SessionID: "s1", TurnID: "t2", Seq: 5, Payload: accPayload,
	})
	if resync || len(evs) != 1 || evs[0].Session.Provider != ProviderClaude || evs[0].Session.ProviderSessionID != "" {
		t.Fatalf("provider switch did not clear previous ProviderSessionID: evs=%+v resync=%v", evs, resync)
	}

	// Late summary from the old provider (seq 3 < providerSeq 5) is ignored.
	evs, resync = c.applyProtocolEvent("h1", nil, protocol.SessionEvent{
		Kind: protocol.EventSessionSummary, SessionID: "s1", Seq: 3, Payload: sumPayload,
	})
	if resync || len(evs) != 0 {
		t.Fatalf("late old-provider summary should be ignored, got evs=%+v resync=%v", evs, resync)
	}

	// Summary from the new provider populates the new ProviderSessionID.
	claudeSum, _ := json.Marshal(protocol.Session{
		ID:                "s1",
		Provider:          ProviderClaude,
		ProviderSessionID: "claude-sess-2",
	})
	evs, resync = c.applyProtocolEvent("h1", nil, protocol.SessionEvent{
		Kind: protocol.EventSessionSummary, SessionID: "s1", Seq: 5, Payload: claudeSum,
	})
	if resync || len(evs) != 1 || evs[0].Session.ProviderSessionID != "claude-sess-2" {
		t.Fatalf("new provider summary failed: evs=%+v resync=%v", evs, resync)
	}
}

func TestTurnTimingsSurviveMetadataAndDirectoryUpdates(t *testing.T) {
	c := NewEngineClient(EngineClientOptions{})
	c.mu.Lock()
	hc := &hostConn{
		host:     Host{ID: "h1", ConnState: ConnConnected},
		sessions: map[string]*sessionCache{},
	}
	hc.sessions["s1"] = &sessionCache{
		session:         Session{ID: "s1", HostID: "h1", State: SessionRunning, ActiveTurnID: "t1"},
		itemByID:        map[string]*Item{},
		pendingRequests: map[string]bool{},
		loaded:          true,
		lastAppliedSeq:  1,
	}
	c.hosts["h1"] = hc
	c.mu.Unlock()

	start := time.Date(2026, 12, 12, 14, 30, 0, 0, time.UTC)
	done := start.Add(2*time.Minute + 13*time.Second)
	finPayload, _ := json.Marshal(map[string]any{
		"turn": protocol.Turn{
			ID:          "t1",
			SessionID:   "s1",
			State:       protocol.TurnCompleted,
			CreatedAt:   start,
			CompletedAt: &done,
		},
	})
	evs, resync := c.applyProtocolEvent("h1", nil, protocol.SessionEvent{
		Kind: protocol.EventTurnFinished, SessionID: "s1", TurnID: "t1", Seq: 2, Payload: finPayload,
	})
	if resync || len(evs) != 1 {
		t.Fatalf("expected turn.finished update, got evs=%+v resync=%v", evs, resync)
	}
	got, ok := evs[0].Session.TurnTimings["t1"]
	if !ok || got.State != protocol.TurnCompleted || !got.CreatedAt.Equal(start) || !got.CompletedAt.Equal(done) {
		t.Fatalf("unexpected TurnTimings after turn.finished: %+v", evs[0].Session.TurnTimings)
	}

	// Directory refreshes and session.updated metadata events must preserve TurnTimings.
	c.mu.Lock()
	merged := hc.sessions["s1"].mergeDirectorySession(Session{ID: "s1", HostID: "h1", Title: "Renamed", State: SessionIdle}, 2)
	c.mu.Unlock()
	if _, ok := merged.TurnTimings["t1"]; !ok {
		t.Fatalf("mergeDirectorySession dropped TurnTimings: %+v", merged.TurnTimings)
	}

	updPayload, _ := json.Marshal(protocol.Session{ID: "s1", Title: "Renamed Again"})
	evs, resync = c.applyProtocolEvent("h1", nil, protocol.SessionEvent{
		Kind: protocol.EventSessionUpdated, SessionID: "s1", Seq: 3, Payload: updPayload,
	})
	if resync || len(evs) != 1 {
		t.Fatalf("expected session.updated event, got evs=%+v resync=%v", evs, resync)
	}
	if _, ok := evs[0].Session.TurnTimings["t1"]; !ok {
		t.Fatalf("EventSessionUpdated dropped TurnTimings: %+v", evs[0].Session.TurnTimings)
	}
}

func TestPlanUpdatesAndPreservationAcrossMerges(t *testing.T) {
	c := NewEngineClient(EngineClientOptions{DeltaCoalesce: -1})
	defer c.Close()
	c.AddHost(HostConfig{ID: "h1", Name: "H1", Kind: HostLocal})
	c.mu.Lock()
	hc := c.hosts["h1"]
	hc.sessions["s1"] = &sessionCache{
		session:         Session{ID: "s1", HostID: "h1", Provider: ProviderCodex, Title: "Plan Chat"},
		itemByID:        map[string]*Item{},
		pendingRequests: map[string]bool{},
		loaded:          true,
		lastAppliedSeq:  1,
	}
	c.mu.Unlock()

	planPayload, _ := json.Marshal(protocol.Plan{
		Explanation: "Working",
		Steps: []protocol.PlanStep{
			{Step: "Step 1", Status: protocol.PlanStepCompleted},
			{Step: "Step 2", Status: protocol.PlanStepInProgress},
		},
	})
	evs, resync := c.applyProtocolEvent("h1", nil, protocol.SessionEvent{
		Kind: protocol.EventPlanUpdated, SessionID: "s1", Seq: 2, Payload: planPayload,
	})
	if resync || len(evs) != 1 || evs[0].Session.Plan == nil || len(evs[0].Session.Plan.Steps) != 2 {
		t.Fatalf("expected EventPlanUpdated to update session.Plan: evs=%+v resync=%v", evs, resync)
	}

	// Directory merges and session.updated metadata must preserve the live plan.
	c.mu.Lock()
	merged := hc.sessions["s1"].mergeDirectorySession(Session{ID: "s1", HostID: "h1", Title: "Renamed"}, 2)
	c.mu.Unlock()
	if merged.Plan == nil || len(merged.Plan.Steps) != 2 {
		t.Fatalf("mergeDirectorySession dropped Plan: %+v", merged.Plan)
	}

	updPayload, _ := json.Marshal(protocol.Session{ID: "s1", Title: "Renamed Again"})
	evs, resync = c.applyProtocolEvent("h1", nil, protocol.SessionEvent{
		Kind: protocol.EventSessionUpdated, SessionID: "s1", Seq: 3, Payload: updPayload,
	})
	if resync || len(evs) != 1 || evs[0].Session.Plan == nil || len(evs[0].Session.Plan.Steps) != 2 {
		t.Fatalf("EventSessionUpdated dropped Plan: evs=%+v resync=%v", evs, resync)
	}

	// Clearing plan with empty steps sets Plan to nil.
	emptyPayload, _ := json.Marshal(protocol.Plan{})
	evs, resync = c.applyProtocolEvent("h1", nil, protocol.SessionEvent{
		Kind: protocol.EventPlanUpdated, SessionID: "s1", Seq: 4, Payload: emptyPayload,
	})
	if resync || len(evs) != 1 || evs[0].Session.Plan != nil {
		t.Fatalf("expected empty plan update to clear Plan: evs=%+v resync=%v", evs, resync)
	}

	// Snapshot hydration restores Plan on session switch.
	c.mu.Lock()
	c.applySnapshotLocked(hc, protocol.SessionSnapshot{
		Session: protocol.Session{ID: "s1", Provider: ProviderCodex, Title: "Plan Chat"},
		LastSeq: 5,
		Plan: &protocol.Plan{
			Steps: []protocol.PlanStep{{Step: "Restored step", Status: protocol.PlanStepPending}},
		},
	})
	restored := hc.sessions["s1"].session.Plan.Clone()
	c.mu.Unlock()
	if restored == nil || len(restored.Steps) != 1 || restored.Steps[0].Step != "Restored step" {
		t.Fatalf("applySnapshotLocked did not restore Plan: %+v", restored)
	}
}

func TestRememberCreatedSessionPreservesNewerWorktreeSetup(t *testing.T) {
	c := NewEngineClient(EngineClientOptions{DeltaCoalesce: -1})
	defer c.Close()
	c.AddHost(HostConfig{ID: "h1", Name: "H1", Kind: HostLocal})

	initial := protocol.Session{
		ID:          "s-wt",
		WorkspaceID: "ws1",
		Provider:    protocol.ProviderCodex,
		WorktreeSetup: &protocol.WorktreeSetup{
			SessionID: "s-wt",
			Revision:  1,
			Status:    protocol.WorktreeSetupRunning,
		},
	}
	summaryPayload, err := json.Marshal(initial)
	if err != nil {
		t.Fatal(err)
	}
	if evs, resync := c.applyProtocolEvent("h1", nil, protocol.SessionEvent{
		Kind: protocol.EventSessionSummary, SessionID: "s-wt", Payload: summaryPayload,
	}); resync || len(evs) != 1 {
		t.Fatalf("expected summary insert, got evs=%+v resync=%v", evs, resync)
	}

	failedPayload, err := json.Marshal(protocol.WorktreeSetup{
		SessionID: "s-wt",
		Revision:  5,
		Status:    protocol.WorktreeSetupFailed,
		Error:     "exit status 7",
	})
	if err != nil {
		t.Fatal(err)
	}
	if evs, resync := c.applyProtocolEvent("h1", nil, protocol.SessionEvent{
		Kind: protocol.EventWorktreeSetupUpdated, SessionID: "s-wt", Payload: failedPayload,
	}); resync || len(evs) != 1 {
		t.Fatalf("expected worktree setup update, got evs=%+v resync=%v", evs, resync)
	}

	// RPC response arrives later with the initial Revision 1 snapshot; cache must not regress.
	got := c.rememberCreatedSession("h1", initial)
	if got.WorktreeSetup == nil || got.WorktreeSetup.Revision != 5 || got.WorktreeSetup.Status != protocol.WorktreeSetupFailed {
		t.Fatalf("rememberCreatedSession regressed WorktreeSetup: %+v", got.WorktreeSetup)
	}
	list := c.Sessions("h1", "ws1")
	if len(list) != 1 || list[0].WorktreeSetup == nil || list[0].WorktreeSetup.Status != protocol.WorktreeSetupFailed {
		t.Fatalf("cached session regressed WorktreeSetup: %+v", list)
	}
}

func TestQuestionReplayAfterApproval(t *testing.T) {
	c := NewEngineClient(EngineClientOptions{DeltaCoalesce: -1})
	defer c.Close()
	c.AddHost(HostConfig{ID: "host", Name: "Local", Kind: HostLocal})
	q := protocol.UserQuestion{QuestionResponse: protocol.QuestionResponse{ID: "q", SessionID: "s"}, Questions: []protocol.Question{{ID: "a", Text: "Platform"}}, Status: "pending"}
	payload, _ := json.Marshal(q)
	c.mu.Lock()
	hc := c.hosts["host"]
	c.applySnapshotLocked(hc, protocol.SessionSnapshot{Session: protocol.Session{ID: "s", ActiveTurnID: "t"}, ActiveTurn: &protocol.Turn{ID: "t", State: protocol.TurnAwaitingUser}, Items: []protocol.Item{{ID: "q", Kind: protocol.ItemQuestion, Payload: payload, SessionID: "s", TurnID: "t"}}, PendingApprovals: []protocol.Approval{{ID: "ap", Status: protocol.ApprovalPending}}, LastSeq: 1})
	c.mu.Unlock()
	evs, resync := c.applyProtocolEvent("host", nil, protocol.SessionEvent{SessionID: "s", TurnID: "t", Seq: 2, Kind: protocol.EventApprovalResolved, Payload: json.RawMessage(`{"id":"ap","status":"approved"}`)})
	if resync || len(evs) == 0 || evs[len(evs)-1].Session.State != SessionWaitingApproval {
		t.Fatal("lost waiting state", evs)
	}
	q.Status = "resolved"
	q.Answers = map[string]protocol.Answer{"a": {Custom: "macOS"}}
	payload, _ = json.Marshal(q)
	evs, resync = c.applyProtocolEvent("host", nil, protocol.SessionEvent{SessionID: "s", TurnID: "t", ItemID: "q", Seq: 3, Kind: protocol.EventQuestionResolved, Payload: payload})
	if resync || len(evs) != 2 || evs[0].Kind != EventItemCompleted || evs[0].Item.Question.Answers["a"].Custom != "macOS" || evs[1].Session.State != SessionRunning {
		t.Fatal("resolution", evs)
	}
}

func TestExpiredQuestionWithoutActiveTurn(t *testing.T) {
	c := NewEngineClient(EngineClientOptions{})
	defer c.Close()
	c.AddHost(HostConfig{ID: "h", Name: "Local", Kind: HostLocal})
	c.mu.Lock()
	c.hosts["h"].sessions["s"] = &sessionCache{loaded: true, session: Session{ID: "s", HostID: "h", State: SessionWaitingApproval}, itemByID: map[string]*Item{}, pendingRequests: map[string]bool{"q": true}}
	c.mu.Unlock()
	events, resync := c.applyProtocolEvent("h", nil, protocol.SessionEvent{SessionID: "s", ItemID: "q", Seq: 1, Kind: protocol.EventQuestionExpired, Payload: json.RawMessage(`{"question_id":"q","status":"expired"}`)})
	if resync || len(events) != 2 || events[1].Session.State != SessionIdle {
		t.Fatalf("expected idle after expiry: %v", events)
	}
}
