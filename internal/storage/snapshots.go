package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

// GetSessionSnapshotWithParams returns a consistent read snapshot supporting either forward offset
// pagination (legacy/default) or cursor-based reverse-tail pagination (Tail=true or BeforeOrder>0)
// so live tail appends never shift page boundaries while loading earlier history.
func (s *Store) GetSessionSnapshotWithParams(params protocol.SessionGetParams) (protocol.SessionSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	itemLimit := params.ItemLimit
	if itemLimit <= 0 || itemLimit > 1000 {
		itemLimit = 200
	}
	itemOffset := params.ItemOffset
	if itemOffset < 0 {
		itemOffset = 0
	}

	tx, err := s.db.Begin()
	if err != nil {
		return protocol.SessionSnapshot{}, err
	}
	defer tx.Rollback()

	sess, err := getSessionTx(tx, params.SessionID)
	if err != nil {
		return protocol.SessionSnapshot{}, err
	}

	var activeTurn *protocol.Turn
	if sess.ActiveTurnID != "" {
		t, err := getTurnTx(tx, sess.ActiveTurnID)
		if err == nil {
			activeTurn = &t
		}
	}

	var totalItems int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM visible_items WHERE session_id = ?`, params.SessionID).Scan(&totalItems); err != nil {
		return protocol.SessionSnapshot{}, err
	}

	var (
		items         []protocol.Item
		hasMoreBefore bool
		oldestOrder   int64
	)
	if params.Tail || params.BeforeOrder > 0 {
		// Keep the active turn’s oldest unanswered prompt reachable on reconnect.
		if params.BeforeOrder == 0 && activeTurn != nil && activeTurn.State == protocol.TurnAwaitingUser {
			var pending sql.NullInt64
			if err := tx.QueryRow("SELECT MIN(seq_order) FROM visible_items WHERE session_id=? AND turn_id=? AND kind IN ('question','approval') AND status='pending'", params.SessionID, activeTurn.ID).Scan(&pending); err != nil {
				return protocol.SessionSnapshot{}, err
			}
			if pending.Valid {
				itemLimit = max(itemLimit, totalItems-int(pending.Int64)+1)
			}
		}
		var itemRows *sql.Rows
		if params.BeforeOrder > 0 {
			itemRows, err = tx.Query(`
SELECT id, session_id, turn_id, kind, status, payload, seq_order, created_at, updated_at
FROM visible_items WHERE session_id = ? AND seq_order < ? ORDER BY seq_order DESC LIMIT ?`,
				params.SessionID, params.BeforeOrder, itemLimit+1,
			)
		} else {
			itemRows, err = tx.Query(`
SELECT id, session_id, turn_id, kind, status, payload, seq_order, created_at, updated_at
FROM visible_items WHERE session_id = ? ORDER BY seq_order DESC LIMIT ?`,
				params.SessionID, itemLimit+1,
			)
		}
		if err != nil {
			return protocol.SessionSnapshot{}, err
		}
		type orderedItem struct {
			item  protocol.Item
			order int64
		}
		desc := make([]orderedItem, 0, itemLimit+1)
		for itemRows.Next() {
			var it protocol.Item
			var payload string
			var order, createdMS, updatedMS int64
			if err := itemRows.Scan(&it.ID, &it.SessionID, &it.TurnID, &it.Kind, &it.Status, &payload, &order, &createdMS, &updatedMS); err != nil {
				itemRows.Close()
				return protocol.SessionSnapshot{}, err
			}
			it.Payload = json.RawMessage(payload)
			it.CreatedAt = time.UnixMilli(createdMS).UTC()
			it.UpdatedAt = time.UnixMilli(updatedMS).UTC()
			desc = append(desc, orderedItem{item: it, order: order})
		}
		itemRows.Close()
		if err := itemRows.Err(); err != nil {
			return protocol.SessionSnapshot{}, err
		}
		if len(desc) > itemLimit {
			hasMoreBefore = true
			desc = desc[:itemLimit]
		}
		items = make([]protocol.Item, len(desc))
		for i := range desc {
			items[i] = desc[len(desc)-1-i].item
		}
		if len(desc) > 0 {
			oldestOrder = desc[len(desc)-1].order
		}
	} else {
		itemRows, err := tx.Query(`
SELECT id, session_id, turn_id, kind, status, payload, seq_order, created_at, updated_at
FROM visible_items WHERE session_id = ? ORDER BY seq_order ASC LIMIT ? OFFSET ?`,
			params.SessionID, itemLimit, itemOffset,
		)
		if err != nil {
			return protocol.SessionSnapshot{}, err
		}
		items = make([]protocol.Item, 0)
		first := true
		for itemRows.Next() {
			var it protocol.Item
			var payload string
			var order, createdMS, updatedMS int64
			if err := itemRows.Scan(&it.ID, &it.SessionID, &it.TurnID, &it.Kind, &it.Status, &payload, &order, &createdMS, &updatedMS); err != nil {
				itemRows.Close()
				return protocol.SessionSnapshot{}, err
			}
			it.Payload = json.RawMessage(payload)
			it.CreatedAt = time.UnixMilli(createdMS).UTC()
			it.UpdatedAt = time.UnixMilli(updatedMS).UTC()
			if first {
				oldestOrder = order
				first = false
			}
			items = append(items, it)
		}
		itemRows.Close()
		if err := itemRows.Err(); err != nil {
			return protocol.SessionSnapshot{}, err
		}
		hasMoreBefore = itemOffset > 0
	}

	// Reconstruct any streaming thinking/assistant items from their persisted delta events
	// so snapshots match sess.LastSeq even between periodic items.payload checkpoints.
	for i := range items {
		if items[i].Status != "streaming" {
			continue
		}
		var deltaKind protocol.EventKind
		switch items[i].Kind {
		case protocol.ItemThinking:
			deltaKind = protocol.EventThinkingDelta
		case protocol.ItemAssistantMessage:
			deltaKind = protocol.EventMessageDelta
		default:
			continue
		}
		rebuilt, ok, err := reconstructStreamingPayloadTx(tx, params.SessionID, items[i].ID, deltaKind, items[i].Payload)
		if err != nil {
			return protocol.SessionSnapshot{}, err
		}
		if ok {
			items[i].Payload = rebuilt
		}
	}

	apRows, err := tx.Query(`
SELECT (SELECT payload FROM visible_items WHERE id = 'item-' || approvals.id)
FROM approvals WHERE session_id = ? AND status = ? ORDER BY created_at ASC`,
		params.SessionID, string(protocol.ApprovalPending),
	)
	if err != nil {
		return protocol.SessionSnapshot{}, err
	}
	approvals := make([]protocol.Approval, 0)
	for apRows.Next() {
		var ap protocol.Approval
		var raw string
		if err := apRows.Scan(&raw); err != nil {
			apRows.Close()
			return protocol.SessionSnapshot{}, err
		}
		if err := json.Unmarshal([]byte(raw), &ap); err != nil {
			apRows.Close()
			return protocol.SessionSnapshot{}, err
		}
		approvals = append(approvals, ap)
	}
	apRows.Close()

	var turns []protocol.Turn
	if len(items) > 0 {
		seen := make(map[string]struct{})
		turnIDs := make([]any, 0, len(items))
		for _, it := range items {
			if it.TurnID == "" {
				continue
			}
			if _, ok := seen[it.TurnID]; ok {
				continue
			}
			seen[it.TurnID] = struct{}{}
			turnIDs = append(turnIDs, it.TurnID)
		}
		if len(turnIDs) > 0 {
			placeholders := strings.Repeat("?,", len(turnIDs))
			placeholders = placeholders[:len(placeholders)-1]
			args := make([]any, 0, len(turnIDs)+1)
			args = append(args, params.SessionID)
			args = append(args, turnIDs...)
			turnRows, err := tx.Query(`
SELECT id, session_id, provider, state, request_id, error, created_at, updated_at, completed_at, usage_json
FROM turns WHERE session_id = ? AND id IN (`+placeholders+`) AND completed_at IS NOT NULL
ORDER BY created_at ASC`,
				args...,
			)
			if err != nil {
				return protocol.SessionSnapshot{}, err
			}
			for turnRows.Next() {
				var t protocol.Turn
				var createdMS, updatedMS int64
				var completedMS sql.NullInt64
				var usageJSON string
				if err := turnRows.Scan(&t.ID, &t.SessionID, &t.Provider, &t.State, &t.RequestID, &t.Error, &createdMS, &updatedMS, &completedMS, &usageJSON); err != nil {
					turnRows.Close()
					return protocol.SessionSnapshot{}, err
				}
				t.CreatedAt = time.UnixMilli(createdMS).UTC()
				t.UpdatedAt = time.UnixMilli(updatedMS).UTC()
				if completedMS.Valid {
					ct := time.UnixMilli(completedMS.Int64).UTC()
					t.CompletedAt = &ct
				}
				if usageJSON != "" {
					var u protocol.TurnUsage
					if json.Unmarshal([]byte(usageJSON), &u) == nil && u.HasData() {
						t.Usage = &u
					}
				}
				turns = append(turns, t)
			}
			turnRows.Close()
			if err := turnRows.Err(); err != nil {
				return protocol.SessionSnapshot{}, err
			}
		}
	}

	var latestPlan *protocol.Plan
	var planRaw string
	if err := tx.QueryRow(`
SELECT payload FROM events
WHERE session_id = ? AND kind = ? AND NOT EXISTS (SELECT 1 FROM hidden_turns h WHERE h.turn_id=events.turn_id)
ORDER BY seq DESC LIMIT 1`,
		params.SessionID, string(protocol.EventPlanUpdated),
	).Scan(&planRaw); err == nil && planRaw != "" {
		var p protocol.Plan
		if json.Unmarshal([]byte(planRaw), &p) == nil && len(p.Steps) > 0 {
			latestPlan = &p
		}
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return protocol.SessionSnapshot{}, err
	}

	var version int64
	if err = tx.QueryRow("SELECT COALESCE(MAX(seq),0) FROM history_versions WHERE session_id=?", sess.ID).Scan(&version); err != nil {
		return protocol.SessionSnapshot{}, err
	}
	point, err := rewindPoint(tx, sess.ID)
	if err != nil {
		return protocol.SessionSnapshot{}, err
	}
	return protocol.SessionSnapshot{
		HistorySeq: version, Rewind: point,
		Session:          sess,
		ActiveTurn:       activeTurn,
		Turns:            turns,
		Items:            items,
		PendingApprovals: approvals,
		Plan:             latestPlan,
		LastSeq:          sess.LastSeq,
		TotalItems:       totalItems,
		HasMoreBefore:    hasMoreBefore,
		OldestOrder:      oldestOrder,
	}, nil
}

// ListEventsAfter returns persisted session events with seq > afterSeq in strictly ascending order.
// Returns ErrCursorExpired if events up to afterSeq were compacted.
func (s *Store) ListEventsAfter(sessionID string, afterSeq int64, limit int) ([]protocol.SessionEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if limit <= 0 || limit > 2000 {
		limit = 500
	}

	var compactedBefore int64
	err := s.db.QueryRow(`SELECT compacted_before_seq FROM sessions WHERE id = ?`, sessionID).Scan(&compactedBefore)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if afterSeq < compactedBefore {
		return nil, ErrCursorExpired
	}

	rows, err := s.db.Query(`
SELECT session_id, seq, turn_id, item_id, kind, payload, schema_version, created_at
FROM events WHERE session_id = ? AND seq > ? ORDER BY seq ASC LIMIT ?`,
		sessionID, afterSeq, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]protocol.SessionEvent, 0)
	for rows.Next() {
		var ev protocol.SessionEvent
		var payload string
		var createdMS int64
		if err := rows.Scan(&ev.SessionID, &ev.Seq, &ev.TurnID, &ev.ItemID, &ev.Kind, &payload, &ev.SchemaVersion, &createdMS); err != nil {
			return nil, err
		}
		ev.Payload = json.RawMessage(payload)
		ev.Timestamp = time.UnixMilli(createdMS).UTC()
		out = append(out, ev)
	}
	return out, rows.Err()
}

func reconstructStreamingPayloadTx(tx *sql.Tx, sessionID, itemID string, deltaKind protocol.EventKind, basePayload json.RawMessage) (json.RawMessage, bool, error) {
	rows, err := tx.Query(`
SELECT payload FROM events
WHERE session_id = ? AND item_id = ? AND kind = ?
ORDER BY seq ASC`,
		sessionID, itemID, string(deltaKind),
	)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()

	var (
		b        strings.Builder
		sawDelta bool
	)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, false, err
		}
		var p struct {
			Delta string `json:"delta"`
			Text  string `json:"text"`
		}
		if json.Unmarshal([]byte(raw), &p) != nil {
			continue
		}
		sawDelta = true
		if p.Text != "" {
			b.Reset()
			b.WriteString(p.Text)
		} else {
			b.WriteString(p.Delta)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if !sawDelta {
		return nil, false, nil
	}
	var mp protocol.MessagePayload
	if len(basePayload) > 0 {
		_ = json.Unmarshal(basePayload, &mp)
	}
	mp.Text = b.String()
	rebuilt, err := json.Marshal(mp)
	if err != nil {
		return nil, false, err
	}
	return rebuilt, true, nil
}
