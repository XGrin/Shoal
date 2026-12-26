package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/google/uuid"
)

// CreateApprovalTx persists a pending approval, creates its transcript item, moves the turn
// to awaiting_user, and appends an approval.requested event in one transaction.
func (s *Store) CreateApprovalTx(ap protocol.Approval) (protocol.Approval, protocol.SessionEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return protocol.Approval{}, protocol.SessionEvent{}, err
	}
	defer tx.Rollback()

	now := time.Now().UTC()
	if ap.ID == "" {
		ap.ID = "apr-" + uuid.NewString()[:8]
	}
	if ap.Risk == "" {
		ap.Risk = "medium"
	}
	ap.Status = protocol.ApprovalPending
	ap.CreatedAt = now

	if _, err := tx.Exec(`
INSERT INTO approvals(id, session_id, turn_id, provider_correlation, tool_name, command, reason, risk, status, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ap.ID, ap.SessionID, ap.TurnID, ap.ProviderCorrelation, ap.ToolName, ap.Command, ap.Reason, ap.Risk, string(ap.Status), now.UnixMilli(),
	); err != nil {
		return protocol.Approval{}, protocol.SessionEvent{}, err
	}
	if _, err := tx.Exec(
		`UPDATE turns SET state = ?, updated_at = ? WHERE id = ? AND session_id = ?`,
		string(protocol.TurnAwaitingUser), now.UnixMilli(), ap.TurnID, ap.SessionID,
	); err != nil {
		return protocol.Approval{}, protocol.SessionEvent{}, err
	}

	apPayload, _ := json.Marshal(ap)
	item := protocol.Item{
		ID:        "item-" + ap.ID,
		SessionID: ap.SessionID,
		TurnID:    ap.TurnID,
		Kind:      protocol.ItemApproval,
		Status:    string(ap.Status),
		Payload:   apPayload,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if _, err := insertItemTx(tx, item); err != nil {
		return protocol.Approval{}, protocol.SessionEvent{}, err
	}

	ev, err := appendEventTx(tx, ap.SessionID, ap.TurnID, item.ID, protocol.EventApprovalRequested, apPayload, now)
	if err != nil {
		return protocol.Approval{}, protocol.SessionEvent{}, err
	}
	if err := tx.Commit(); err != nil {
		return protocol.Approval{}, protocol.SessionEvent{}, err
	}
	return ap, ev, nil
}

// ResolveApprovalTx atomically resolves a pending approval (CAS on status='pending') so concurrent
// clients can never double-resolve the same approval. Optional (clientID, requestID) enables idempotent retries.
func (s *Store) ResolveApprovalTx(clientID, requestID, sessionID, approvalID string, approve bool) (protocol.Approval, protocol.SessionEvent, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return protocol.Approval{}, protocol.SessionEvent{}, false, err
	}
	defer tx.Rollback()

	reqHash := hashRequest(map[string]any{"session_id": sessionID, "approval_id": approvalID, "approve": approve})
	if requestID != "" {
		var existingHash, resultJSON string
		err := tx.QueryRow(
			`SELECT request_hash, result_json FROM request_dedup WHERE client_id = ? AND request_id = ?`,
			clientID, requestID,
		).Scan(&existingHash, &resultJSON)
		if err == nil {
			if existingHash != reqHash {
				return protocol.Approval{}, protocol.SessionEvent{}, false, ErrIdempotencyConflict
			}
			var cached protocol.Approval
			if err := json.Unmarshal([]byte(resultJSON), &cached); err != nil {
				return protocol.Approval{}, protocol.SessionEvent{}, false, err
			}
			return cached, protocol.SessionEvent{}, true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return protocol.Approval{}, protocol.SessionEvent{}, false, err
		}
	}

	var ap protocol.Approval
	var createdMS int64
	var resolvedMS sql.NullInt64
	err = tx.QueryRow(`
SELECT id, session_id, turn_id, provider_correlation, tool_name, command, reason, risk, status, created_at, resolved_at
FROM approvals WHERE id = ? AND session_id = ?`,
		approvalID, sessionID,
	).Scan(
		&ap.ID, &ap.SessionID, &ap.TurnID, &ap.ProviderCorrelation,
		&ap.ToolName, &ap.Command, &ap.Reason, &ap.Risk, &ap.Status,
		&createdMS, &resolvedMS,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return protocol.Approval{}, protocol.SessionEvent{}, false, ErrNotFound
	}
	if err != nil {
		return protocol.Approval{}, protocol.SessionEvent{}, false, err
	}
	if ap.Status != protocol.ApprovalPending {
		return protocol.Approval{}, protocol.SessionEvent{}, false, ErrApprovalConflict
	}

	now := time.Now().UTC()
	nowMS := now.UnixMilli()
	nextStatus := protocol.ApprovalDenied
	if approve {
		nextStatus = protocol.ApprovalApproved
	}
	res, err := tx.Exec(
		`UPDATE approvals SET status = ?, resolved_at = ? WHERE id = ? AND session_id = ? AND status = ?`,
		string(nextStatus), nowMS, approvalID, sessionID, string(protocol.ApprovalPending),
	)
	if err != nil {
		return protocol.Approval{}, protocol.SessionEvent{}, false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return protocol.Approval{}, protocol.SessionEvent{}, false, ErrApprovalConflict
	}

	ap.Status = nextStatus
	ap.CreatedAt = time.UnixMilli(createdMS).UTC()
	ap.ResolvedAt = &now

	apPayload, _ := json.Marshal(ap)
	itemID := "item-" + ap.ID
	if _, err := tx.Exec(
		`UPDATE items SET status = ?, payload = ?, updated_at = ? WHERE id = ?`,
		string(ap.Status), string(apPayload), nowMS, itemID,
	); err != nil {
		return protocol.Approval{}, protocol.SessionEvent{}, false, err
	}
	if err := resumeTurnAfterApprovalsTx(tx, ap.TurnID, nowMS); err != nil {
		return protocol.Approval{}, protocol.SessionEvent{}, false, err
	}

	ev, err := appendEventTx(tx, ap.SessionID, ap.TurnID, itemID, protocol.EventApprovalResolved, apPayload, now)
	if err != nil {
		return protocol.Approval{}, protocol.SessionEvent{}, false, err
	}
	if requestID != "" {
		if _, err := tx.Exec(
			`INSERT INTO request_dedup(client_id, request_id, request_hash, status, result_json, created_at) VALUES (?, ?, ?, 'resolved', ?, ?)`,
			clientID, requestID, reqHash, string(apPayload), nowMS,
		); err != nil {
			return protocol.Approval{}, protocol.SessionEvent{}, false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return protocol.Approval{}, protocol.SessionEvent{}, false, err
	}
	return ap, ev, false, nil
}

// ExpireTurnApprovalsTx marks any still-pending approvals for a turn as expired (e.g. on cancel/failure).
func (s *Store) ExpireTurnApprovalsTx(sessionID, turnID string) ([]protocol.SessionEvent, error) {
	return s.expireApprovalsTx(sessionID, turnID, "")
}

// ExpireApprovalTx expires one request without changing other requests' deadlines.
func (s *Store) ExpireApprovalTx(sessionID, turnID, approvalID string) ([]protocol.SessionEvent, error) {
	if approvalID == "" {
		return nil, ErrNotFound
	}
	return s.expireApprovalsTx(sessionID, turnID, approvalID)
}

func (s *Store) expireApprovalsTx(sessionID, turnID, approvalID string) ([]protocol.SessionEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	now := time.Now().UTC()
	events, err := expireTurnApprovalsTx(tx, sessionID, turnID, approvalID, now)
	if err != nil {
		return nil, err
	}
	if len(events) == 0 {
		return nil, nil
	}
	if err := resumeTurnAfterApprovalsTx(tx, turnID, now.UnixMilli()); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return events, nil
}

func resumeTurnAfterApprovalsTx(tx *sql.Tx, turnID string, nowMS int64) error {
	_, err := tx.Exec(`UPDATE turns SET state = ?, updated_at = ? WHERE id = ? AND state = ?
		AND NOT EXISTS (SELECT 1 FROM approvals WHERE turn_id = ? AND status = ?)`,
		string(protocol.TurnRunning), nowMS, turnID, string(protocol.TurnAwaitingUser), turnID, string(protocol.ApprovalPending))
	return err
}

// Keep the transcript payload in sync: snapshots decode it to restore approval actions.
func expireTurnApprovalsTx(tx *sql.Tx, sessionID, turnID, approvalID string, now time.Time) ([]protocol.SessionEvent, error) {
	query := `SELECT id FROM approvals WHERE session_id = ? AND turn_id = ? AND status = ?`
	args := []any{sessionID, turnID, string(protocol.ApprovalPending)}
	if approvalID != "" {
		query += ` AND id = ?`
		args = append(args, approvalID)
	}
	rows, err := tx.Query(query, args...)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	nowMS := now.UnixMilli()
	events := make([]protocol.SessionEvent, 0, len(ids))
	for _, id := range ids {
		if _, err := tx.Exec(`UPDATE approvals SET status = ?, resolved_at = ? WHERE id = ?`,
			string(protocol.ApprovalExpired), nowMS, id); err != nil {
			return nil, err
		}
		itemID := "item-" + id
		if _, err := tx.Exec(`UPDATE items SET status = ?,
			payload = json_set(payload, '$.status', ?, '$.resolved_at', ?), updated_at = ? WHERE id = ?`,
			string(protocol.ApprovalExpired), string(protocol.ApprovalExpired), now.Format(time.RFC3339Nano), nowMS, itemID); err != nil {
			return nil, err
		}
		payload, _ := json.Marshal(map[string]any{"approval_id": id, "status": protocol.ApprovalExpired})
		ev, err := appendEventTx(tx, sessionID, turnID, itemID, protocol.EventApprovalExpired, payload, now)
		if err != nil {
			return nil, err
		}
		events = append(events, ev)
	}
	return events, nil
}

// ListApprovals returns persisted approvals across all sessions ordered pending first,
// then newest first, up to limit.
func (s *Store) ListApprovals(limit int) ([]protocol.Approval, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := s.db.Query(`
SELECT id, session_id, turn_id, provider_correlation, tool_name, command, reason, risk, status, created_at, resolved_at
FROM approvals
ORDER BY CASE WHEN status = ? THEN 0 ELSE 1 END ASC, created_at DESC
LIMIT ?`,
		string(protocol.ApprovalPending), limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]protocol.Approval, 0)
	for rows.Next() {
		var ap protocol.Approval
		var createdMS int64
		var resolvedMS sql.NullInt64
		if err := rows.Scan(
			&ap.ID, &ap.SessionID, &ap.TurnID, &ap.ProviderCorrelation,
			&ap.ToolName, &ap.Command, &ap.Reason, &ap.Risk, &ap.Status,
			&createdMS, &resolvedMS,
		); err != nil {
			return nil, err
		}
		ap.CreatedAt = time.UnixMilli(createdMS).UTC()
		if resolvedMS.Valid {
			t := time.UnixMilli(resolvedMS.Int64).UTC()
			ap.ResolvedAt = &t
		}
		out = append(out, ap)
	}
	return out, rows.Err()
}

// ListLatestAssistantSnippets returns the latest assistant message markdown snippet
// per session for the given session IDs.
func (s *Store) ListLatestAssistantSnippets(sessionIDs []string) (map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make(map[string]string, len(sessionIDs))
	if len(sessionIDs) == 0 {
		return out, nil
	}

	stmt, err := s.db.Prepare(`
SELECT payload FROM items
WHERE session_id = ? AND kind = ?
ORDER BY seq_order DESC, created_at DESC
LIMIT 1`)
	if err != nil {
		return nil, err
	}
	defer stmt.Close()

	for _, sid := range sessionIDs {
		if sid == "" {
			continue
		}
		if _, seen := out[sid]; seen {
			continue
		}
		var payload string
		err := stmt.QueryRow(sid, string(protocol.ItemAssistantMessage)).Scan(&payload)
		if errors.Is(err, sql.ErrNoRows) {
			out[sid] = ""
			continue
		}
		if err != nil {
			return nil, err
		}
		var mp protocol.MessagePayload
		if json.Unmarshal([]byte(payload), &mp) == nil {
			out[sid] = mp.Text
		} else {
			out[sid] = ""
		}
	}
	return out, nil
}
