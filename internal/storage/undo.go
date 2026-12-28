package storage

import (
	"encoding/json"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

func (s *Store) TurnTools(session, turn string) ([]protocol.Item, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query("SELECT seq_order,id,session_id,turn_id,kind,status,payload,created_at,updated_at FROM visible_items WHERE session_id=? AND turn_id=? AND kind=? ORDER BY seq_order", session, turn, protocol.ItemToolCall)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []protocol.Item
	for rows.Next() {
		pi, err := scanPositionedItem(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, pi.Item)
	}
	return items, rows.Err()
}

// CommitUndo serializes the final file swap with turn admission and deletion.
// The caller retains file backups until the transaction has committed.
func (s *Store) CommitUndo(sess protocol.Session, items []protocol.Item, swap func() error) ([]protocol.SessionEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	cur, err := getSessionTx(tx, sess.ID)
	if err != nil {
		return nil, err
	}
	if cur.ActiveTurnID != "" || cur.WaitingForSubagents || cur.LastSeq != sess.LastSeq || cur.CWD != sess.CWD {
		return nil, ErrSessionBusy
	}
	now := time.Now().UTC()
	var events []protocol.SessionEvent
	for _, it := range items {
		var payload map[string]json.RawMessage
		if err = json.Unmarshal(it.Payload, &payload); err != nil {
			return nil, err
		}
		payload["undone"] = json.RawMessage("true")
		it.Payload, err = json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		it.UpdatedAt = now
		if _, err = tx.Exec("UPDATE items SET payload=?,updated_at=? WHERE id=? AND session_id=?", string(it.Payload), now.UnixMilli(), it.ID, sess.ID); err != nil {
			return nil, err
		}
		ev, err := s.appendEventPreparedTx(tx, sess.ID, it.TurnID, it.ID, protocol.EventToolUpdated, marshalItem(it), now)
		if err != nil {
			return nil, err
		}
		events = append(events, ev)
	}
	if err = swap(); err != nil {
		return nil, err
	}
	return events, tx.Commit()
}
