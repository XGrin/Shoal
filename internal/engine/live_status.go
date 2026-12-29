package engine

import (
	"encoding/json"
	"log/slog"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/google/uuid"
)

type activeCompaction struct {
	itemID       string
	compactionID string
	reason       string
	summary      strings.Builder
	checkpoint   streamCheckpoint
	persisted    bool
	tokensBefore *int64
	tokensAfter  *int64
	completed    bool
}

func (e *Engine) sessionModelRetry(sessionID string) *protocol.ModelRetryStatus {
	if sessionID == "" {
		return nil
	}
	e.retryMu.Lock()
	defer e.retryMu.Unlock()
	if st := e.modelRetries[sessionID]; st != nil && st.Active {
		return st.Clone()
	}
	return nil
}

func (e *Engine) sessionCompacting(sessionID string) bool {
	if sessionID == "" {
		return false
	}
	e.retryMu.Lock()
	defer e.retryMu.Unlock()
	return e.compacting[sessionID]
}

func (e *Engine) setCompacting(sessionID string, active bool) {
	if sessionID == "" {
		return
	}
	e.retryMu.Lock()
	if e.compacting == nil {
		e.compacting = make(map[string]bool)
	}
	if active {
		e.compacting[sessionID] = true
	} else {
		delete(e.compacting, sessionID)
	}
	e.retryMu.Unlock()
}

func (e *Engine) setModelRetry(sessionID, turnID string, info *harness.RetryInfo) {
	if sessionID == "" || info == nil {
		return
	}
	now := time.Now().UTC()
	var nextRetryAt time.Time
	if !info.RetryAt.IsZero() {
		nextRetryAt = info.RetryAt.UTC()
	} else if info.DelayMS > 0 {
		nextRetryAt = now.Add(time.Duration(info.DelayMS) * time.Millisecond)
	}
	sanitizedErr := protocol.SanitizeRetryError(info.Error)
	attempt := info.Attempt
	if attempt <= 0 {
		attempt = 1
	}

	e.retryMu.Lock()
	if e.modelRetries == nil {
		e.modelRetries = make(map[string]*protocol.ModelRetryStatus)
	}
	startedAt := now
	if prev := e.modelRetries[sessionID]; prev != nil && prev.Active && prev.TurnID == turnID && !prev.StartedAt.IsZero() {
		startedAt = prev.StartedAt
	}
	rev := e.retryRev.Add(1)
	st := &protocol.ModelRetryStatus{
		SessionID:   sessionID,
		TurnID:      turnID,
		Active:      true,
		Attempt:     attempt,
		MaxAttempts: info.MaxAttempts,
		NextRetryAt: nextRetryAt,
		StartedAt:   startedAt,
		LastError:   sanitizedErr,
		Revision:    rev,
	}
	e.modelRetries[sessionID] = st
	cp := st.Clone()
	e.retryMu.Unlock()

	if raw, err := json.Marshal(cp); err == nil {
		e.publishHost(protocol.SessionEvent{
			Kind:      protocol.EventModelRetryUpdated,
			SessionID: sessionID,
			TurnID:    turnID,
			Payload:   raw,
			Timestamp: now,
		})
	}
}

func (e *Engine) clearModelRetry(sessionID, turnID string) {
	if sessionID == "" {
		return
	}
	e.retryMu.Lock()
	prev := e.modelRetries[sessionID]
	if prev == nil || !prev.Active {
		e.retryMu.Unlock()
		return
	}
	if turnID != "" && prev.TurnID != "" && prev.TurnID != turnID {
		e.retryMu.Unlock()
		return
	}
	delete(e.modelRetries, sessionID)
	rev := e.retryRev.Add(1)
	cleared := &protocol.ModelRetryStatus{
		SessionID: sessionID,
		TurnID:    prev.TurnID,
		Active:    false,
		Revision:  rev,
	}
	e.retryMu.Unlock()

	if raw, err := json.Marshal(cleared); err == nil {
		e.publishHost(protocol.SessionEvent{
			Kind:      protocol.EventModelRetryUpdated,
			SessionID: sessionID,
			TurnID:    cleared.TurnID,
			Payload:   raw,
			Timestamp: time.Now().UTC(),
		})
	}
}

func (e *Engine) handleCompactionEvent(ls *liveSession, turnID string, ev harness.Event) {
	if ls == nil || ev.Compaction == nil {
		return
	}
	info := ev.Compaction
	key := strings.TrimSpace(info.CompactionID)
	if key == "" {
		key = strings.TrimSpace(ev.ItemID)
	}
	if key == "" {
		key = "compact-" + turnID
	}

	ls.mu.Lock()
	if ls.compactions == nil {
		ls.compactions = make(map[string]*activeCompaction)
	}
	ac := ls.compactions[key]
	if ac == nil {
		ac = &activeCompaction{
			itemID:       "item-" + uuid.NewString()[:8],
			compactionID: key,
		}
		ls.compactions[key] = ac
	}
	if info.Reason != "" {
		ac.reason = info.Reason
	}
	if info.TokensBefore != nil {
		v := *info.TokensBefore
		ac.tokensBefore = &v
	}
	if info.TokensAfter != nil {
		v := *info.TokensAfter
		ac.tokensAfter = &v
	}
	if info.SummaryDelta != "" {
		ac.summary.WriteString(info.SummaryDelta)
	} else if info.Summary != "" {
		ac.summary.Reset()
		ac.summary.WriteString(info.Summary)
	}
	status := info.Status
	shouldPersist := true
	now := time.Now()
	switch ev.Kind {
	case harness.EventCompactionStarted:
		if status == "" {
			status = protocol.CompactionRunning
		}
		ac.completed = false
		ac.persisted = true
		ac.checkpoint = streamCheckpoint{lastAt: now, lastBytes: ac.summary.Len()}
	case harness.EventCompactionUpdated:
		if status == "" {
			status = protocol.CompactionRunning
		}
		ac.completed = false
		firstWrite := !ac.persisted
		shouldPersist = e.shouldCheckpointStream(firstWrite, ac.summary.Len(), ac.checkpoint, now)
		if shouldPersist {
			ac.persisted = true
			ac.checkpoint = streamCheckpoint{lastAt: now, lastBytes: ac.summary.Len()}
		}
	case harness.EventCompactionCompleted:
		if status == "" || status == protocol.CompactionRunning {
			status = protocol.CompactionCompleted
		}
		ac.completed = true
		ac.persisted = true
		ac.checkpoint = streamCheckpoint{lastAt: now, lastBytes: ac.summary.Len()}
	}
	payloadStruct := protocol.CompactionPayload{
		CompactionID: ac.compactionID,
		Status:       status,
		Reason:       ac.reason,
		Summary:      strings.TrimSpace(ac.summary.String()),
		TokensBefore: ac.tokensBefore,
		TokensAfter:  ac.tokensAfter,
		Error:        strings.TrimSpace(info.Error),
	}
	itemID := ac.itemID
	hasRunning := false
	for _, entry := range ls.compactions {
		if entry != nil && !entry.completed {
			hasRunning = true
			break
		}
	}
	ls.mu.Unlock()

	e.setCompacting(ls.sessionID, hasRunning)

	if !shouldPersist {
		return
	}

	raw, err := json.Marshal(payloadStruct)
	if err != nil {
		return
	}
	if committed, err := e.store.UpsertItemAndEventTx(protocol.Item{
		ID:        itemID,
		SessionID: ls.sessionID,
		TurnID:    turnID,
		Kind:      protocol.ItemCompaction,
		Status:    string(status),
		Payload:   raw,
	}, protocol.EventCompactionUpdated, nil); err == nil {
		e.publish(committed)
	} else {
		slog.Warn("persist compaction item", "session", ls.sessionID, "error", err)
	}
}

func (e *Engine) finalizeOpenCompactions(ls *liveSession, turnID string, turnState protocol.TurnState, reason string) {
	if ls == nil || turnID == "" {
		return
	}
	type pendingCompact struct {
		itemID  string
		payload protocol.CompactionPayload
	}
	var pending []pendingCompact
	ls.mu.Lock()
	if ls.activeTurnID != turnID {
		ls.mu.Unlock()
		return
	}
	finalStatus := protocol.CompactionCancelled
	defaultReason := "Turn cancelled while compacting context."
	switch turnState {
	case protocol.TurnFailed:
		finalStatus = protocol.CompactionFailed
		defaultReason = "Turn failed while compacting context."
	case protocol.TurnInterrupted:
		finalStatus = protocol.CompactionCancelled
		defaultReason = "Turn interrupted while compacting context."
	case protocol.TurnCompleted:
		finalStatus = protocol.CompactionCompleted
		defaultReason = ""
	}
	if strings.TrimSpace(reason) != "" && finalStatus != protocol.CompactionCompleted {
		defaultReason = strings.TrimSpace(reason)
	}
	for _, ac := range ls.compactions {
		if ac == nil || ac.completed {
			continue
		}
		ac.completed = true
		pending = append(pending, pendingCompact{
			itemID: ac.itemID,
			payload: protocol.CompactionPayload{
				CompactionID: ac.compactionID,
				Status:       finalStatus,
				Reason:       ac.reason,
				Summary:      strings.TrimSpace(ac.summary.String()),
				TokensBefore: ac.tokensBefore,
				TokensAfter:  ac.tokensAfter,
				Error:        defaultReason,
			},
		})
	}
	ls.mu.Unlock()

	e.setCompacting(ls.sessionID, false)

	for _, pc := range pending {
		raw, err := json.Marshal(pc.payload)
		if err != nil {
			continue
		}
		if committed, err := e.store.UpsertItemAndEventTx(protocol.Item{
			ID:        pc.itemID,
			SessionID: ls.sessionID,
			TurnID:    turnID,
			Kind:      protocol.ItemCompaction,
			Status:    string(pc.payload.Status),
			Payload:   raw,
		}, protocol.EventCompactionUpdated, nil); err == nil {
			e.publish(committed)
		}
	}
}
