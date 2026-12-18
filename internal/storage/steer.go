package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/google/uuid"
)

// SteerRecorded returns the outcome the Engine already reached for params.RequestID, with
// ok=true when there is one: a request sent again gets that answer rather than another
// delivery. Params differing from the recorded ones are ErrIdempotencyConflict.
func (s *Store) SteerRecorded(clientID string, params protocol.TurnSteerParams) (res protocol.TurnSteerResult, ok bool, err error) {
	if params.RequestID == "" {
		return res, false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return res, false, err
	}
	defer tx.Rollback()
	return recordedSteerTx(tx, clientID, params)
}

// recordedSteerTx is SteerRecorded inside tx.
func recordedSteerTx(tx *sql.Tx, clientID string, params protocol.TurnSteerParams) (res protocol.TurnSteerResult, ok bool, err error) {
	var existingHash, resultJSON string
	err = tx.QueryRow(
		`SELECT request_hash, result_json FROM request_dedup WHERE client_id = ? AND request_id = ?`,
		clientID, params.RequestID,
	).Scan(&existingHash, &resultJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return res, false, nil
	}
	if err != nil {
		return res, false, err
	}
	if existingHash != hashRequest(params) {
		return res, false, ErrIdempotencyConflict
	}
	if err := json.Unmarshal([]byte(resultJSON), &res); err != nil {
		return res, false, err
	}
	return res, true, nil
}

// BeginSteerTx records a steering message for turnID as pending delivery, before it is sent
// to the agent: whatever happens next, the transcript keeps what the user sent. A repeated
// RequestID replays the outcome recorded for it instead of starting another delivery, and
// reports replay=true; then res carries that outcome's item and status.
func (s *Store) BeginSteerTx(clientID string, params protocol.TurnSteerParams, turnID string) (res protocol.TurnSteerResult, replay bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return res, false, err
	}
	defer tx.Rollback()

	if res, replay, err = recordedSteerTx(tx, clientID, params); err != nil || replay {
		return res, replay, err
	}

	now := time.Now().UTC()
	item := protocol.Item{
		ID:        "item-" + uuid.NewString()[:8],
		SessionID: params.SessionID,
		TurnID:    turnID,
		Kind:      protocol.ItemSteerMessage,
		Status:    protocol.SteerStatusPending,
		Payload:   marshalMessagePayload(params.Text),
		CreatedAt: now,
		UpdatedAt: now,
	}
	if _, err := insertItemTx(tx, item); err != nil {
		return res, false, err
	}
	var lastSeq int64
	if err := tx.QueryRow(`SELECT last_seq FROM sessions WHERE id = ?`, params.SessionID).Scan(&lastSeq); err != nil {
		return res, false, err
	}
	res = protocol.TurnSteerResult{Item: item, LastSeq: lastSeq}
	if params.RequestID != "" {
		resBytes, _ := json.Marshal(res)
		if _, err := tx.Exec(
			`INSERT INTO request_dedup(client_id, request_id, request_hash, status, result_json, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			clientID, params.RequestID, hashRequest(params), protocol.SteerStatusPending, string(resBytes), now.UnixMilli(),
		); err != nil {
			return res, false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return res, false, err
	}
	return res, false, nil
}

// CompleteSteerTx marks the pending steering message delivered and journals it as
// message.created, the event subscribers learn the message from.
func (s *Store) CompleteSteerTx(item protocol.Item, clientID, requestID string) (protocol.SessionEvent, protocol.TurnSteerResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return protocol.SessionEvent{}, protocol.TurnSteerResult{}, err
	}
	defer tx.Rollback()

	now := time.Now().UTC()
	if _, err := tx.Exec(`UPDATE items SET status = ?, updated_at = ? WHERE id = ?`, protocol.SteerStatusCompleted, now.UnixMilli(), item.ID); err != nil {
		return protocol.SessionEvent{}, protocol.TurnSteerResult{}, err
	}
	item.Status = protocol.SteerStatusCompleted
	item.UpdatedAt = now
	ev, err := appendEventTx(tx, item.SessionID, item.TurnID, item.ID, protocol.EventMessageCreated, marshalItem(item), now)
	if err != nil {
		return protocol.SessionEvent{}, protocol.TurnSteerResult{}, err
	}
	res := protocol.TurnSteerResult{Item: item, LastSeq: ev.Seq}
	if requestID != "" {
		resBytes, _ := json.Marshal(res)
		if _, err := tx.Exec(
			`UPDATE request_dedup SET status = ?, result_json = ? WHERE client_id = ? AND request_id = ?`,
			protocol.SteerStatusCompleted, string(resBytes), clientID, requestID,
		); err != nil {
			return protocol.SessionEvent{}, protocol.TurnSteerResult{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return protocol.SessionEvent{}, protocol.TurnSteerResult{}, err
	}
	return ev, res, nil
}

// DiscardSteerTx removes a pending steering message the agent refused, and with it the
// record of its request, so the transcript holds only messages that reached the agent or
// whose delivery is unconfirmed.
func (s *Store) DiscardSteerTx(sessionID, itemID, clientID, requestID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM items WHERE id = ? AND session_id = ? AND kind = ? AND status = ?`, itemID, sessionID, protocol.ItemSteerMessage, protocol.SteerStatusPending); err != nil {
		return err
	}
	if requestID != "" {
		if _, err := tx.Exec(`DELETE FROM request_dedup WHERE client_id = ? AND request_id = ?`, clientID, requestID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func marshalMessagePayload(text string) json.RawMessage {
	payload, _ := json.Marshal(protocol.MessagePayload{Text: text})
	return payload
}
