package client

import (
	"encoding/json"
	"strings"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/rpcclient"
)

func (sc *sessionCache) appendNoticeItem(hostID string, ev protocol.SessionEvent, host Host, ws Workspace, pit *protocol.Item) (Event, bool) {
	if pit == nil || pit.ID == "" {
		return Event{}, false
	}
	if _, exists := sc.itemByID[pit.ID]; exists {
		return Event{}, false
	}
	em := sc.appendItem(convertProtocolItem(*pit, host, ws))
	return Event{Kind: EventItemAdded, HostID: hostID, SessionID: ev.SessionID, Seq: ev.Seq, ItemID: em.ID, Item: &em}, true
}

func (sc *sessionCache) streamBuilder(itemID, seed string) *strings.Builder {
	if sc.streamBuilders == nil {
		sc.streamBuilders = make(map[string]*strings.Builder)
	}
	b := sc.streamBuilders[itemID]
	if b == nil {
		b = &strings.Builder{}
		if seed != "" {
			b.WriteString(seed)
		}
		sc.streamBuilders[itemID] = b
	}
	return b
}

func (sc *sessionCache) materializeStreamingItem(itemID string, it *Item) {
	if it == nil || sc.streamBuilders == nil {
		return
	}
	if b := sc.streamBuilders[itemID]; b != nil {
		it.Markdown = b.String()
	}
}

func (sc *sessionCache) applyStreamingDelta(hostID string, ev protocol.SessionEvent, kind ItemKind) (Event, bool) {
	return sc.applyStreamingDeltaMode(hostID, ev, kind, true)
}

func (sc *sessionCache) applyStreamingDeltaMode(hostID string, ev protocol.SessionEvent, kind ItemKind, materialize bool) (Event, bool) {
	var p struct {
		Delta string `json:"delta"`
		Text  string `json:"text"`
	}
	if json.Unmarshal(ev.Payload, &p) != nil || ev.ItemID == "" {
		return Event{}, false
	}
	if existing, ok := sc.itemByID[ev.ItemID]; ok {
		b := sc.streamBuilder(ev.ItemID, existing.Markdown)
		if p.Text != "" {
			b.Reset()
			b.WriteString(p.Text)
		} else {
			b.WriteString(p.Delta)
		}
		existing.Streaming = true
		if !materialize {
			return Event{Kind: EventItemDelta, HostID: hostID, SessionID: ev.SessionID, Seq: ev.Seq, ItemID: ev.ItemID, Delta: p.Delta}, true
		}
		existing.Markdown = b.String()
		cp := cloneItem(existing)
		return Event{Kind: EventItemDelta, HostID: hostID, SessionID: ev.SessionID, Seq: ev.Seq, ItemID: ev.ItemID, Delta: p.Delta, Item: &cp}, true
	}
	text := p.Text
	if text == "" {
		text = p.Delta
	}
	cp := sc.appendItem(Item{
		ID:        ev.ItemID,
		SessionID: ev.SessionID,
		TurnID:    ev.TurnID,
		Kind:      kind,
		Markdown:  text,
		Streaming: true,
		CreatedAt: ev.Timestamp,
	})
	b := sc.streamBuilder(ev.ItemID, "")
	b.Reset()
	b.WriteString(text)
	return Event{Kind: EventItemAdded, HostID: hostID, SessionID: ev.SessionID, ItemID: cp.ID, Item: &cp}, true
}

func (sc *sessionCache) applyProtocolItem(hostID string, ev protocol.SessionEvent, host Host, ws Workspace, forceComplete bool, update func(existing *Item, next Item)) (Item, Event, bool) {
	var pit protocol.Item
	if json.Unmarshal(ev.Payload, &pit) != nil || pit.ID == "" {
		return Item{}, Event{}, false
	}
	ci := convertProtocolItem(pit, host, ws)
	if forceComplete {
		ci.Streaming = false
	}
	if existing, ok := sc.itemByID[ci.ID]; ok {
		delete(sc.streamBuilders, ci.ID)
		update(existing, ci)
		cp := cloneItem(existing)
		return ci, Event{Kind: EventItemCompleted, HostID: hostID, SessionID: ev.SessionID, ItemID: ci.ID, Item: &cp}, true
	}
	em := sc.appendItem(ci)
	return ci, Event{Kind: EventItemAdded, HostID: hostID, SessionID: ev.SessionID, ItemID: ci.ID, Item: &em}, true
}

func (sc *sessionCache) resumeAfterRequests() {
	if len(sc.pendingRequests) == 0 {
		if sc.session.ActiveTurnID != "" {
			sc.session.State = SessionRunning
		} else {
			sc.session.State = SessionIdle
		}
	}
}

func (sc *sessionCache) settleApproval(hostID string, ev protocol.SessionEvent, approvalID string, decision ApprovalDecision) []Event {
	delete(sc.pendingRequests, approvalID)
	itemID := ev.ItemID
	if itemID == "" {
		itemID = "item-" + approvalID
	}
	var out []Event
	if existing, ok := sc.itemByID[itemID]; ok && existing.Approval != nil {
		var info struct {
			protocol.ApprovalAnswer
			Delivery  string `json:"delivery"`
			EndReason string `json:"end_reason"`
		}
		if json.Unmarshal(ev.Payload, &info) == nil {
			existing.Approval.ApprovalAnswer = info.ApprovalAnswer
			existing.Approval.Delivery = info.Delivery
			existing.Approval.EndReason = info.EndReason
		}
		existing.Approval.Decision = decision
		cp := cloneItem(existing)
		out = append(out, Event{Kind: EventApprovalUpdate, HostID: hostID, SessionID: ev.SessionID, ItemID: itemID, Item: &cp})
	}
	sc.resumeAfterRequests()
	sCopy := sc.session
	out = append(out, Event{Kind: EventSessionUpdated, HostID: hostID, SessionID: ev.SessionID, Session: &sCopy})
	return out
}

func mergeModelRetry(existing, incoming *protocol.ModelRetryStatus) *protocol.ModelRetryStatus {
	if incoming == nil {
		return existing.Clone()
	}
	if !incoming.Active {
		if existing != nil && incoming.Revision > 0 && incoming.Revision < existing.Revision {
			return existing.Clone()
		}
		return nil
	}
	if existing != nil && incoming.Revision > 0 && incoming.Revision < existing.Revision {
		return existing.Clone()
	}
	return incoming.Clone()
}

func (c *EngineClient) applyProtocolEvent(hostID string, rpc *rpcclient.Client, ev protocol.SessionEvent) ([]Event, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	hc, ok := c.hosts[hostID]
	if !ok || hc.rpc != rpc {
		return nil, false
	}
	if ev.Kind == protocol.EventModelRetryUpdated {
		var retry protocol.ModelRetryStatus
		if json.Unmarshal(ev.Payload, &retry) != nil || retry.SessionID == "" {
			return nil, false
		}
		sc, ok := hc.sessions[retry.SessionID]
		if !ok {
			return nil, false
		}
		if sc.session.ModelRetry != nil && retry.Revision > 0 && retry.Revision < sc.session.ModelRetry.Revision {
			return nil, false
		}
		if retry.Active {
			sc.session.ModelRetry = retry.Clone()
		} else {
			sc.session.ModelRetry = nil
		}
		sCopy := sc.session
		sCopy.Plan = sc.session.Plan.Clone()
		sCopy.WorktreeSetup = sc.session.WorktreeSetup.Clone()
		sCopy.ModelRetry = sc.session.ModelRetry.Clone()
		return []Event{{Kind: EventSessionUpdated, HostID: hostID, SessionID: retry.SessionID, Session: &sCopy}}, false
	}
	if ev.Kind == protocol.EventWorktreeSetupUpdated {
		var setup protocol.WorktreeSetup
		if json.Unmarshal(ev.Payload, &setup) != nil || setup.SessionID == "" {
			return nil, false
		}
		sc, ok := hc.sessions[setup.SessionID]
		if !ok {
			return nil, false
		}
		if sc.session.WorktreeSetup != nil && setup.Revision < sc.session.WorktreeSetup.Revision {
			return nil, false
		}
		sc.session.WorktreeSetup = setup.Clone()
		if setup.Branch != "" {
			sc.session.Branch = setup.Branch
		}
		sCopy := sc.session
		sCopy.Plan = sc.session.Plan.Clone()
		sCopy.WorktreeSetup = sc.session.WorktreeSetup.Clone()
		return []Event{{Kind: EventSessionUpdated, HostID: hostID, SessionID: setup.SessionID, Session: &sCopy}}, false
	}
	// Session summaries carry host-wide metadata updates without advancing lastAppliedSeq,
	// so subscribed transcript streams keep strict causal ordering for lifecycle & item events.
	if ev.Kind == protocol.EventSessionSummary {
		var ps protocol.Session
		if json.Unmarshal(ev.Payload, &ps) != nil || ps.ID == "" || ps.ID != ev.SessionID {
			return nil, false
		}
		// Side chats stay scoped to a known parent session and never enter main sessionOrder.
		if ps.SideParentSessionID != "" && hc.sessions[ps.SideParentSessionID] == nil {
			return nil, false
		}
		sc := hc.sessions[ps.ID]
		if sc == nil {
			sc = &sessionCache{session: convertProtocolSession(hostID, ps), itemByID: map[string]*Item{}, pendingRequests: map[string]bool{}}
			hc.sessions[ps.ID] = sc
			if ps.SideParentSessionID == "" {
				hc.sessionOrder = append([]string{ps.ID}, hc.sessionOrder...)
			}
		} else if ev.Seq <= sc.titleSeq || ev.Seq <= sc.lastAppliedSeq {
			// RecordProviderThread publishes a host summary without advancing last_seq,
			// so accept a newer ProviderSessionID for the active provider without
			// regressing title/model/usage fields.
			if ps.ProviderSessionID != "" &&
				ps.ProviderSessionID != sc.session.ProviderSessionID &&
				(ps.Provider == "" || ps.Provider == sc.session.Provider) &&
				ev.Seq >= sc.providerSeq {
				sc.session.ProviderSessionID = ps.ProviderSessionID
				sc.providerSeq = ev.Seq
				copy := sc.session
				return []Event{{Kind: EventSessionUpdated, HostID: hostID, SessionID: ps.ID, Session: &copy}}, false
			}
			return nil, false
		}
		sc.titleSeq = ev.Seq
		sc.session.Title = ps.Title
		sc.session.GitHub = ps.GitHub
		if ps.Provider != "" {
			if sc.session.Provider != ps.Provider {
				sc.session.ProviderSessionID = ""
				sc.providerSeq = max(sc.providerSeq, ev.Seq)
			}
			sc.session.Provider = ps.Provider
		}
		if ps.ProviderSessionID != "" && ev.Seq >= sc.providerSeq {
			sc.session.ProviderSessionID = ps.ProviderSessionID
			sc.providerSeq = ev.Seq
		}
		sc.session.Model = ps.Model
		if ps.PermissionMode != "" {
			sc.session.PermissionMode = ps.PermissionMode
		}
		sc.session.ReasoningEffort = ps.ReasoningEffort
		sc.session.Branch = ps.Branch
		if ps.HasMessages {
			sc.session.HasMessages = true
		}
		sc.session.Usage = ps.Usage.Clone()
		sc.session.Compacting = ps.Compacting
		sc.session.ModelRetry = mergeModelRetry(sc.session.ModelRetry, ps.ModelRetry)
		sc.session.WorktreeSetup = mergeWorktreeSetup(sc.session.WorktreeSetup, ps.WorktreeSetup)
		if ps.UpdatedAt.After(sc.session.UpdatedAt) {
			sc.session.UpdatedAt = ps.UpdatedAt
			sc.session.ElapsedLabel = formatElapsed(ps.UpdatedAt)
		}
		copy := sc.session
		copy.WorktreeSetup = sc.session.WorktreeSetup.Clone()
		copy.ModelRetry = sc.session.ModelRetry.Clone()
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
	// Engine always broadcasts the full provider list so capability replacements stay consistent
	// with hello.Providers and provider.list without leaving stale entries behind.
	if ev.Kind == protocol.EventProvidersUpdated {
		var res protocol.ProviderListResult
		if json.Unmarshal(ev.Payload, &res) != nil {
			return nil, false
		}
		hc.host.Providers = cloneProviders(res.Providers)
		hCopy := cloneHost(hc.host)
		return []Event{{Kind: EventHostChanged, HostID: hostID, Host: &hCopy}}, false
	}
	if ev.Kind == protocol.EventWorkspaceUpdated {
		var pws protocol.Workspace
		if json.Unmarshal(ev.Payload, &pws) != nil || pws.ID == "" {
			return nil, false
		}
		c.upsertWorkspaceLocked(hc, convertProtocolWorkspace(hostID, pws))
		hCopy := cloneHost(hc.host)
		return []Event{{Kind: EventHostChanged, HostID: hostID, Host: &hCopy}}, false
	}
	if ev.Kind == protocol.EventWorkspaceRemoved {
		var p struct {
			WorkspaceID string `json:"workspace_id"`
		}
		if json.Unmarshal(ev.Payload, &p) != nil || p.WorkspaceID == "" {
			return nil, false
		}
		if !c.removeWorkspaceLocked(hc, p.WorkspaceID) {
			return nil, false
		}
		hCopy := cloneHost(hc.host)
		return []Event{{Kind: EventHostChanged, HostID: hostID, Host: &hCopy}}, false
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
	if ev.Kind == protocol.EventHistoryChanged {
		return nil, true
	}
	sc.lastAppliedSeq = ev.Seq
	if ev.Kind != protocol.EventContextUsage && ev.Kind != protocol.EventTurnUsageUpdated && ev.Kind != protocol.EventPlanUpdated {
		sc.session.UpdatedAt = ev.Timestamp
		sc.session.ElapsedLabel = formatElapsed(ev.Timestamp)
	}

	ws := hc.workspaces[sc.session.WorkspaceID]
	var out []Event

	switch ev.Kind {
	case protocol.EventContextUsage:
		var u protocol.ContextUsage
		if json.Unmarshal(ev.Payload, &u) == nil && (u.Valid() || u == (protocol.ContextUsage{})) {
			sc.session.Usage = u.Clone()
			if sc.failedSeq > 0 && ev.Seq > sc.failedUpTo {
				sc.failedUpTo = ev.Seq
			}
			copy := sc.session
			copy.Usage = sc.session.Usage.Clone()
			copy.TurnUsages = cloneTurnUsages(sc.session.TurnUsages)
			copy.Plan = sc.session.Plan.Clone()
			out = append(out, Event{Kind: EventSessionUpdated, HostID: hostID, SessionID: ev.SessionID, Session: &copy})
		}

	case protocol.EventTurnUsageUpdated:
		var u protocol.TurnUsage
		if ev.TurnID != "" && json.Unmarshal(ev.Payload, &u) == nil && u.HasData() {
			sc.session.TurnUsages = withTurnUsage(sc.session.TurnUsages, ev.TurnID, u)
			if sc.failedSeq > 0 && ev.Seq > sc.failedUpTo {
				sc.failedUpTo = ev.Seq
			}
			copy := sc.session
			copy.Usage = sc.session.Usage.Clone()
			copy.TurnUsages = cloneTurnUsages(sc.session.TurnUsages)
			copy.Plan = sc.session.Plan.Clone()
			out = append(out, Event{Kind: EventSessionUpdated, HostID: hostID, SessionID: ev.SessionID, Session: &copy})
		}

	case protocol.EventPlanUpdated:
		var p protocol.Plan
		if json.Unmarshal(ev.Payload, &p) == nil {
			sc.session.Plan = p.Clone()
			if sc.failedSeq > 0 && ev.Seq > sc.failedUpTo {
				sc.failedUpTo = ev.Seq
			}
			sCopy := sc.session
			sCopy.Plan = sc.session.Plan.Clone()
			out = append(out, Event{Kind: EventSessionUpdated, HostID: hostID, SessionID: ev.SessionID, Session: &sCopy})
		}

	case protocol.EventTurnAccepted:
		sc.session.Rewind = nil
		var p struct {
			Turn            protocol.Turn           `json:"turn"`
			Title           string                  `json:"title"`
			Model           string                  `json:"model"`
			PermissionMode  protocol.PermissionMode `json:"permission_mode"`
			ReasoningEffort string                  `json:"reasoning_effort"`
		}
		if json.Unmarshal(ev.Payload, &p) == nil && ev.Seq >= sc.titleSeq {
			if (p.Turn.Provider != "" && sc.session.Provider != p.Turn.Provider) || (p.Model != "" && p.Model != sc.session.Model) {
				sc.session.Usage = protocol.ContextUsage{}
			}
			if p.Turn.Provider != "" {
				if sc.session.Provider != p.Turn.Provider {
					sc.session.Model = p.Model
					sc.session.ProviderSessionID = ""
					sc.providerSeq = max(sc.providerSeq, ev.Seq)
				}
				sc.session.Provider = p.Turn.Provider
			}
			if p.Title != "" {
				sc.session.Title = p.Title
			}
			if p.Model != "" {
				sc.session.Model = p.Model
			}
			if p.PermissionMode != "" {
				sc.session.PermissionMode = p.PermissionMode
			}
			if p.ReasoningEffort != "" {
				sc.session.ReasoningEffort = p.ReasoningEffort
			}
		}
		sc.session.ActiveTurnID = ev.TurnID
		if sc.session.ActiveTurnID == "" {
			sc.session.ActiveTurnID = p.Turn.ID
		}
		sc.session.State = SessionRunning
		sc.session.HasMessages = true
		sc.session.ErrorMessage = ""
		sc.clearFailure()
		sCopy := sc.session
		out = append(out, Event{Kind: EventSessionUpdated, HostID: hostID, SessionID: ev.SessionID, Session: &sCopy})

	case protocol.EventTurnStarted:
		if ev.TurnID != "" {
			sc.session.ActiveTurnID = ev.TurnID
		}
		if len(sc.pendingRequests) == 0 {
			sc.session.State = SessionRunning
		}
		sc.clearFailure()
		sCopy := sc.session
		out = append(out, Event{Kind: EventSessionUpdated, HostID: hostID, SessionID: ev.SessionID, Session: &sCopy})

	case protocol.EventTurnFinished, protocol.EventTurnCancelled, protocol.EventTurnInterrupted:
		var p struct {
			Turn                *protocol.Turn `json:"turn"`
			NoticeItem          *protocol.Item `json:"notice_item"`
			WaitingForSubagents bool           `json:"waiting_for_subagents"`
		}
		_ = json.Unmarshal(ev.Payload, &p)
		if p.Turn != nil {
			sc.session.TurnTimings = withTurnTiming(sc.session.TurnTimings, *p.Turn)
			if p.Turn.Usage != nil && p.Turn.Usage.HasData() {
				sc.session.TurnUsages = withTurnUsage(sc.session.TurnUsages, p.Turn.ID, *p.Turn.Usage)
			}
		}
		sc.session.ActiveTurnID = ""
		sc.session.Compacting = false
		sc.session.ModelRetry = nil
		sc.pendingRequests = make(map[string]bool)
		sc.session.State = SessionIdle
		if p.WaitingForSubagents {
			sc.session.State = SessionWaitingSubagents
		}
		sc.session.ErrorMessage = ""
		sc.clearFailure()
		if noticeEv, ok := sc.appendNoticeItem(hostID, ev, hc.host, ws, p.NoticeItem); ok {
			out = append(out, noticeEv)
		}
		sCopy := sc.session
		out = append(out, Event{Kind: EventSessionUpdated, HostID: hostID, SessionID: ev.SessionID, Seq: ev.Seq, Session: &sCopy})

	case protocol.EventTurnFailed:
		var p struct {
			Turn                *protocol.Turn `json:"turn"`
			Error               string         `json:"error"`
			NoticeItem          *protocol.Item `json:"notice_item"`
			WaitingForSubagents bool           `json:"waiting_for_subagents"`
		}
		_ = json.Unmarshal(ev.Payload, &p)
		if p.Turn != nil {
			sc.session.TurnTimings = withTurnTiming(sc.session.TurnTimings, *p.Turn)
			if p.Turn.Usage != nil && p.Turn.Usage.HasData() {
				sc.session.TurnUsages = withTurnUsage(sc.session.TurnUsages, p.Turn.ID, *p.Turn.Usage)
			}
		}
		sc.session.ActiveTurnID = ""
		sc.session.Compacting = false
		sc.session.ModelRetry = nil
		sc.pendingRequests = make(map[string]bool)
		sc.session.State = SessionError
		sc.session.ErrorMessage = p.Error
		if p.WaitingForSubagents {
			sc.session.State = SessionWaitingSubagents
			sc.clearFailure()
		} else {
			sc.session.ErrorSeq = ev.Seq
			sc.failedSeq = ev.Seq
			sc.failedUpTo = ev.Seq
			sc.failedErr = p.Error
		}
		if noticeEv, ok := sc.appendNoticeItem(hostID, ev, hc.host, ws, p.NoticeItem); ok {
			out = append(out, noticeEv)
		}
		sCopy := sc.session
		out = append(out, Event{Kind: EventSessionUpdated, HostID: hostID, SessionID: ev.SessionID, Seq: ev.Seq, Session: &sCopy})

	case protocol.EventMessageCreated:
		if ci, itemEv, ok := sc.applyProtocolItem(hostID, ev, hc.host, ws, false, func(existing *Item, next Item) {
			*existing = next
		}); ok {
			if ci.Kind == ItemUserMessage || ci.Kind == ItemAssistantMessage {
				sc.session.HasMessages = true
			}
			out = append(out, itemEv)
		}

	case protocol.EventThinkingDelta:
		var (
			deltaEv Event
			ok      bool
		)
		if c.opts.DeltaCoalesce <= 0 {
			deltaEv, ok = sc.applyStreamingDelta(hostID, ev, ItemThinking)
		} else {
			deltaEv, ok = sc.applyStreamingDeltaMode(hostID, ev, ItemThinking, false)
		}
		if ok {
			out = append(out, deltaEv)
		}

	case protocol.EventThinkingCompleted:
		if _, itemEv, ok := sc.applyProtocolItem(hostID, ev, hc.host, ws, true, func(existing *Item, next Item) {
			existing.Markdown = next.Markdown
			existing.DurationMS = next.DurationMS
			existing.Streaming = false
		}); ok {
			out = append(out, itemEv)
		}

	case protocol.EventMessageDelta:
		var (
			deltaEv Event
			ok      bool
		)
		if c.opts.DeltaCoalesce <= 0 {
			deltaEv, ok = sc.applyStreamingDelta(hostID, ev, ItemAssistantMessage)
		} else {
			deltaEv, ok = sc.applyStreamingDeltaMode(hostID, ev, ItemAssistantMessage, false)
		}
		if ok {
			out = append(out, deltaEv)
		}

	case protocol.EventMessageCompleted:
		if _, itemEv, ok := sc.applyProtocolItem(hostID, ev, hc.host, ws, true, func(existing *Item, next Item) {
			existing.Markdown = next.Markdown
			existing.Streaming = false
		}); ok {
			out = append(out, itemEv)
		}

	case protocol.EventToolStarted, protocol.EventToolUpdated, protocol.EventToolFinished:
		if _, itemEv, ok := sc.applyProtocolItem(hostID, ev, hc.host, ws, false, func(existing *Item, next Item) {
			existing.Tool = next.Tool
			existing.Streaming = next.Streaming
		}); ok {
			out = append(out, itemEv)
		}

	case protocol.EventCompactionUpdated:
		var pit protocol.Item
		if json.Unmarshal(ev.Payload, &pit) == nil && pit.ID != "" {
			ci := convertProtocolItem(pit, hc.host, ws)
			compacting := ci.Compaction != nil && ci.Compaction.Status == protocol.CompactionRunning
			sc.session.Compacting = compacting
			if sc.loaded {
				if existing, ok := sc.itemByID[ci.ID]; ok {
					existing.Compaction = ci.Compaction.Clone()
					existing.Streaming = ci.Streaming
					cp := cloneItem(existing)
					out = append(out, Event{Kind: EventItemCompleted, HostID: hostID, SessionID: ev.SessionID, ItemID: ci.ID, Item: &cp})
				} else {
					em := sc.appendItem(ci)
					out = append(out, Event{Kind: EventItemAdded, HostID: hostID, SessionID: ev.SessionID, ItemID: ci.ID, Item: &em})
				}
			}
			sCopy := sc.session
			sCopy.Plan = sc.session.Plan.Clone()
			sCopy.WorktreeSetup = sc.session.WorktreeSetup.Clone()
			sCopy.ModelRetry = sc.session.ModelRetry.Clone()
			out = append(out, Event{Kind: EventSessionUpdated, HostID: hostID, SessionID: ev.SessionID, Session: &sCopy})
		}

	case protocol.EventGitEventRecorded:
		if _, itemEv, ok := sc.applyProtocolItem(hostID, ev, hc.host, ws, true, func(existing *Item, next Item) {
			existing.GitEvent = next.GitEvent.Clone()
			existing.Streaming = false
		}); ok {
			out = append(out, itemEv)
		}

	case protocol.EventQuestionRequested, protocol.EventQuestionResolved, protocol.EventQuestionExpired:
		var q protocol.UserQuestion
		if json.Unmarshal(ev.Payload, &q) != nil || q.ID != ev.ItemID {
			break
		}
		if q.Status == "pending" {
			sc.pendingRequests[q.ID] = true
			sc.session.State = SessionWaitingApproval
		} else {
			delete(sc.pendingRequests, q.ID)
			if sc.session.State == SessionWaitingApproval {
				sc.resumeAfterRequests()
			}
		}
		kind := EventItemAdded
		it := sc.itemByID[q.ID]
		if it == nil {
			sc.appendItem(Item{ID: q.ID, TurnID: ev.TurnID, SessionID: ev.SessionID, CreatedAt: ev.Timestamp, Kind: ItemQuestion, Question: &q})
			it = sc.itemByID[q.ID]
		} else {
			it.Question = &q
			kind = EventItemCompleted
		}
		cp := cloneItem(it)
		sess := sc.session
		out = append(out, Event{Kind: kind, HostID: hostID, SessionID: ev.SessionID, ItemID: q.ID, Item: &cp}, Event{Kind: EventSessionUpdated, HostID: hostID, SessionID: ev.SessionID, Session: &sess})
	case protocol.EventApprovalRequested:
		var ap protocol.Approval
		if json.Unmarshal(ev.Payload, &ap) == nil && ap.ID != "" {
			itemID := ev.ItemID
			if itemID == "" {
				itemID = "item-" + ap.ID
			}
			capVal := convertProtocolApproval(ap, hc.host, ws)
			sc.pendingRequests[ap.ID] = true
			sc.session.State = SessionWaitingApproval

			if existing, ok := sc.itemByID[itemID]; ok {
				existing.Approval = &capVal
				cp := cloneItem(existing)
				out = append(out, Event{Kind: EventApprovalUpdate, HostID: hostID, SessionID: ev.SessionID, ItemID: itemID, Item: &cp})
			} else {
				cp := sc.appendItem(Item{
					ID:        itemID,
					SessionID: ev.SessionID,
					TurnID:    ev.TurnID,
					Kind:      ItemApproval,
					Approval:  &capVal,
					CreatedAt: ev.Timestamp,
				})
				out = append(out, Event{Kind: EventItemAdded, HostID: hostID, SessionID: ev.SessionID, ItemID: cp.ID, Item: &cp})
			}
			sCopy := sc.session
			out = append(out, Event{Kind: EventSessionUpdated, HostID: hostID, SessionID: ev.SessionID, Session: &sCopy})
		}

	case protocol.EventApprovalResolved:
		var ap protocol.Approval
		if json.Unmarshal(ev.Payload, &ap) == nil && ap.ID != "" {
			out = append(out, sc.settleApproval(hostID, ev, ap.ID, convertApprovalStatus(ap.Status))...)
		}

	case protocol.EventApprovalExpired:
		var p struct {
			ApprovalID string `json:"approval_id"`
		}
		if json.Unmarshal(ev.Payload, &p) == nil && p.ApprovalID != "" {
			out = append(out, sc.settleApproval(hostID, ev, p.ApprovalID, ApprovalExpired)...)
		}

	case protocol.EventSessionUpdated:
		if ev.ItemID != "" {
			if sc.failedSeq > 0 && ev.Seq > sc.failedUpTo {
				sc.failedUpTo = ev.Seq
			}
			if ci, itemEv, ok := sc.applyProtocolItem(hostID, ev, hc.host, ws, false, func(existing *Item, next Item) {
				existing.Notice = next.Notice
			}); ok {
				out = append(out, itemEv)
				if ci.Notice != nil && ci.Notice.ChildSessionID != "" && !protocol.IsPlaceholderTitle(ci.Notice.Title) {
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
				updated := sc.preserveNewerMeta(convertProtocolSession(hostID, ps), ev.Seq)
				updated.Draft = sc.session.Draft
				updated.TurnTimings = sc.session.TurnTimings
				updated.TurnUsages = cloneTurnUsages(sc.session.TurnUsages)
				updated.Plan = sc.session.Plan.Clone()
				updated.ModelRetry = mergeModelRetry(sc.session.ModelRetry, updated.ModelRetry)
				updated.WorktreeSetup = mergeWorktreeSetup(sc.session.WorktreeSetup, updated.WorktreeSetup)
				if sc.failedSeq > 0 && updated.State == SessionIdle {
					if ev.Seq > sc.failedUpTo {
						sc.failedUpTo = ev.Seq
					}
					updated.State = SessionError
					updated.ErrorSeq = sc.failedSeq
					updated.ErrorMessage = sc.failedErr
				} else if updated.State != SessionIdle {
					sc.clearFailure()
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
