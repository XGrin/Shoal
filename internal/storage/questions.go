package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

// The transcript item is also the CAS row, so snapshots and event replay share one payload.
func (s *Store) Ask(session, turn, id string, fields []protocol.Question) (protocol.SessionEvent, error) {
	q := protocol.UserQuestion{QuestionResponse: protocol.QuestionResponse{SessionID: session, ID: id}, Questions: fields, Status: "pending"}
	if err := q.Validate(); err != nil {
		return protocol.SessionEvent{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var zero protocol.SessionEvent
	tx, err := s.db.Begin()
	if err != nil {
		return zero, err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	r, err := tx.Exec("UPDATE turns SET state=?,updated_at=? WHERE session_id=? AND id=? AND state IN (?,?)", protocol.TurnAwaitingUser, now.UnixMilli(), session, turn, protocol.TurnRunning, protocol.TurnAwaitingUser)
	if err != nil {
		return zero, err
	}
	if n, err := r.RowsAffected(); err != nil || n != 1 {
		return zero, ErrNotFound
	}
	raw, _ := json.Marshal(q)
	if _, err = insertItemTx(tx, protocol.Item{ID: id, SessionID: session, TurnID: turn, Kind: protocol.ItemQuestion, Status: q.Status, Payload: raw, CreatedAt: now, UpdatedAt: now}); err != nil {
		return zero, err
	}
	ev, err := appendEventTx(tx, session, turn, id, protocol.EventQuestionRequested, raw, now)
	if err != nil {
		return zero, err
	}
	return ev, tx.Commit()
}

func (s *Store) Answer(client string, p protocol.QuestionResponse, status string) (protocol.UserQuestion, protocol.SessionEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var q protocol.UserQuestion
	var ev protocol.SessionEvent
	tx, err := s.db.Begin()
	if err != nil {
		return q, ev, err
	}
	defer tx.Rollback()
	hash := hashRequest(p)
	if p.RequestID != "" {
		var old, body string
		err = tx.QueryRow("SELECT request_hash,result_json FROM request_dedup WHERE client_id=? AND request_id=?", client, p.RequestID).Scan(&old, &body)
		if err == nil {
			if old != hash {
				return q, ev, ErrIdempotencyConflict
			}
			err = json.Unmarshal([]byte(body), &q)
			return q, ev, err
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return q, ev, err
		}
	}
	now := time.Now().UTC()
	q, ev, err = resolveQuestion(tx, p, status, now)
	if err != nil {
		return q, ev, err
	}
	if err = resumeTurnAfterApprovalsTx(tx, ev.TurnID, now.UnixMilli()); err != nil {
		return q, ev, err
	}
	if p.RequestID != "" {
		if _, err = tx.Exec("INSERT INTO request_dedup(client_id,request_id,request_hash,status,result_json,created_at) VALUES(?,?,?,'resolved',?,?)", client, p.RequestID, hash, string(ev.Payload), now.UnixMilli()); err != nil {
			return q, ev, err
		}
	}
	return q, ev, tx.Commit()
}

func resolveQuestion(tx *sql.Tx, p protocol.QuestionResponse, status string, now time.Time) (protocol.UserQuestion, protocol.SessionEvent, error) {
	var q protocol.UserQuestion
	var ev protocol.SessionEvent
	var turn, raw string
	err := tx.QueryRow("SELECT turn_id,payload FROM items WHERE session_id=? AND id=? AND kind='question' AND status='pending'", p.SessionID, p.ID).Scan(&turn, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return q, ev, ErrNotFound
	}
	if err != nil {
		return q, ev, err
	}
	if err = json.Unmarshal([]byte(raw), &q); err != nil {
		return q, ev, err
	}
	q.Answers = p.Answers
	q.Status = status
	if err = q.Validate(); err != nil {
		return q, ev, err
	}
	data, _ := json.Marshal(q)
	r, err := tx.Exec("UPDATE items SET status=?,payload=?,updated_at=? WHERE id=? AND status='pending'", status, string(data), now.UnixMilli(), p.ID)
	if err != nil {
		return q, ev, err
	}
	if n, err := r.RowsAffected(); err != nil || n != 1 {
		return q, ev, ErrNotFound
	}
	kind := protocol.EventQuestionResolved
	if status != "resolved" {
		kind = protocol.EventQuestionExpired
	}
	ev, err = appendEventTx(tx, p.SessionID, turn, p.ID, kind, data, now)
	return q, ev, err
}

func expireQuestions(tx *sql.Tx, session, turn string, now time.Time) ([]protocol.SessionEvent, error) {
	rows, err := tx.Query("SELECT id FROM items WHERE session_id=? AND turn_id=? AND kind='question' AND status='pending'", session, turn)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	var events []protocol.SessionEvent
	for _, id := range ids {
		_, ev, err := resolveQuestion(tx, protocol.QuestionResponse{SessionID: session, ID: id}, "expired", now)
		if err != nil {
			return nil, err
		}
		events = append(events, ev)
	}
	return events, nil
}
