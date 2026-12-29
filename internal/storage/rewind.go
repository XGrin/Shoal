package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

type History struct {
	Session  protocol.Session
	Turns    []string
	Children []protocol.Session
	Point    protocol.Rewind
}

func rewindPoint(tx *sql.Tx, id string) (*protocol.Rewind, error) {
	var raw string
	err := tx.QueryRow("SELECT state FROM rewind_points WHERE session_id=?", id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p protocol.Rewind
	if err = json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *Store) History(id, turn string) (History, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return History{}, err
	}
	defer tx.Rollback()
	return history(tx, id, turn)
}

func history(tx *sql.Tx, id, turn string) (h History, err error) {
	ss, err := getSessionTx(tx, id)
	if err != nil {
		return h, err
	}
	if ss.ParentSessionID != "" || ss.SideParentSessionID != "" || ss.Status != protocol.SessionReady {
		return h, ErrNotFound
	}
	h.Session = ss
	point, err := rewindPoint(tx, id)
	if err != nil {
		return h, err
	}
	if point != nil {
		h.Point = *point
		h.Children, err = activeDescendants(tx, id)
		return h, err
	}
	var raw string
	err = tx.QueryRow("SELECT payload FROM visible_items WHERE session_id=? AND turn_id=? AND kind=? ORDER BY seq_order LIMIT 1", id, turn, protocol.ItemUserMessage).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return h, ErrNotFound
	}
	if err != nil {
		return h, err
	}
	if err = json.Unmarshal([]byte(raw), &h.Point.Message); err != nil {
		return h, err
	}
	rows, err := tx.Query(`SELECT id FROM turns WHERE session_id=? AND rowid >= (SELECT rowid FROM turns WHERE id=?) AND NOT EXISTS(SELECT 1 FROM hidden_turns WHERE turn_id=turns.id) ORDER BY rowid DESC`, id, turn)
	if err != nil {
		return h, err
	}
	h.Turns, err = stringRows(rows)
	if err != nil {
		return h, err
	}
	h.Children, err = activeDescendants(tx, id)
	if err != nil {
		return h, err
	}
	// A fresh native prefix is a hint only. No adapter reports a cache hit before sending.
	if time.Since(ss.UpdatedAt) < 5*time.Minute {
		err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM native_turns n JOIN turns t ON t.id=n.turn_id WHERE t.provider=? AND n.turn_id=? AND thread=? AND seen>0 AND EXISTS(SELECT 1 FROM visible_items WHERE session_id=? AND kind='user_message' AND seq_order<=n.seen))`, ss.Provider, turn, ss.ProviderSessionID, id).Scan(&h.Point.MayReuse)
		if err != nil {
			return h, err
		}
	}
	h.Point.Count = len(h.Turns)
	h.Point.TurnID = turn
	h.Point.Tasks = len(h.Children)
	h.Point.Running = ss.ActiveTurnID != ""
	var version int64
	if err = tx.QueryRow("SELECT COALESCE(MAX(seq),0) FROM history_versions WHERE session_id=?", id).Scan(&version); err != nil {
		return h, err
	}
	// Streaming deltas do not change what the user is agreeing to stop.
	active := []string{}
	for _, child := range h.Children {
		active = append(active, child.ID, child.ActiveTurnID)
	}
	h.Point.Token = hashRequest([]any{id, version, h.Turns, ss.ActiveTurnID, ss.WaitingForSubagents, active, ss.CWD, ss.Provider, ss.Model})
	return h, nil
}

func stringRows(rows *sql.Rows) (out []string, err error) {
	defer rows.Close()
	for rows.Next() {
		var v string
		if err = rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) ChangeHistory(h History, restore bool, swap func() error) ([]protocol.SessionEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	id := h.Session.ID
	cur, err := history(tx, id, h.Point.TurnID)
	if err != nil {
		return nil, err
	}
	if cur.Session.LastSeq != h.Session.LastSeq || cur.Session.ActiveTurnID != "" || cur.Session.WaitingForSubagents || len(cur.Children) > 0 || cur.Point.Token != h.Point.Token || restore != (len(cur.Turns) == 0) {
		return nil, ErrSessionBusy
	}
	if restore {
		if _, err = tx.Exec("DELETE FROM hidden_turns WHERE pending=1 AND turn_id IN (SELECT id FROM turns WHERE session_id=?)", id); err != nil {
			return nil, err
		}
		_, err = tx.Exec("DELETE FROM rewind_points WHERE session_id=?", id)
	} else {
		for _, tid := range cur.Turns {
			if _, err = tx.Exec("INSERT INTO hidden_turns VALUES(?,1)", tid); err != nil {
				return nil, err
			}
		}
		raw, x := json.Marshal(h.Point)
		if x != nil {
			return nil, x
		}
		_, err = tx.Exec("INSERT INTO rewind_points VALUES(?,?)", id, string(raw))
	}
	if err != nil {
		return nil, err
	}
	ev, err := appendEventTx(tx, id, "", "", protocol.EventHistoryChanged, json.RawMessage("{}"), time.Now().UTC())
	if err != nil {
		return nil, err
	}
	if _, err = tx.Exec("INSERT OR REPLACE INTO history_versions VALUES(?,?)", id, ev.Seq); err != nil {
		return nil, err
	}
	if swap != nil {
		if err = swap(); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return []protocol.SessionEvent{ev}, nil
}

func finalizeHistory(tx *sql.Tx, ss protocol.Session, turn protocol.Turn, wake bool) error {
	id := ss.ID
	p, err := rewindPoint(tx, id)
	if err != nil || p == nil {
		return err
	}
	if wake {
		return ErrSessionBusy
	}
	if ss.Provider == turn.Provider {
		if _, err = tx.Exec(`UPDATE native_turns SET replacement=? WHERE turn_id=? AND thread=? AND seen>0 AND EXISTS(SELECT 1 FROM visible_items WHERE session_id=? AND kind='user_message' AND seq_order<=native_turns.seen)`, turn.ID, p.TurnID, ss.ProviderSessionID, id); err != nil {
			return err
		}
	}
	for _, q := range []string{
		"UPDATE hidden_turns SET pending=0 WHERE pending=1 AND turn_id IN (SELECT id FROM turns WHERE session_id=?)",
		"DELETE FROM rewind_points WHERE session_id=?",
		"DELETE FROM provider_threads WHERE session_id=?",
		"UPDATE sessions SET provider_session_id='',context_tokens=NULL,context_window=0,context_detail='',cache_tokens=NULL,cache_touched_at=NULL WHERE id=?",
	} {
		if _, err = tx.Exec(q, id); err != nil {
			return err
		}
	}
	return nil
}

type NativeCut struct {
	Thread, Cursor string
	Seen           int64
}

func (s *Store) RecordTurnCursor(turn, thread, cursor string, seen int64) error {
	if thread == "" || cursor == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec("INSERT INTO native_turns(turn_id,thread,cursor,seen) VALUES(?,?,?,?)", turn, thread, cursor, seen)
	return err
}

func (s *Store) NativeCut(turn string, provider protocol.Provider) (cut NativeCut, err error) {
	if turn == "" || provider != protocol.ProviderPi && provider != protocol.ProviderCodex {
		return cut, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	err = s.db.QueryRow("SELECT thread,cursor,seen FROM native_turns n JOIN turns t ON n.turn_id=t.id WHERE replacement=? AND t.provider=?", turn, provider).Scan(&cut.Thread, &cut.Cursor, &cut.Seen)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return cut, err
}

func activeDescendants(tx *sql.Tx, id string) (children []protocol.Session, err error) {
	rows, err := tx.Query(`WITH RECURSIVE tree(id) AS (SELECT ? UNION SELECT s.id FROM sessions s JOIN tree t ON s.parent_session_id=t.id OR s.side_parent_session_id=t.id) SELECT id FROM tree WHERE id<>? ORDER BY id`, id, id)
	if err != nil {
		return nil, err
	}
	ids, err := stringRows(rows)
	if err != nil {
		return nil, err
	}
	for _, child := range ids {
		cs, x := getSessionTx(tx, child)
		if x != nil {
			return nil, x
		}
		if cs.ActiveTurnID != "" || cs.WaitingForSubagents {
			children = append(children, cs)
		}
	}

	return children, nil
}
