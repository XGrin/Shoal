package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

func (s *Store) StartSubagentTurnTx(clientID, parentTurnID string, params protocol.TurnStartParams) (protocol.TurnStartResult, string, []protocol.SessionEvent, error) {
	var title string
	res, events, _, err := s.startTurnTx(clientID, params, turnOrigin{parentTurnID: parentTurnID, initialTitle: &title})
	return res, title, events, err
}

func (s *Store) WakeSubagentsTx(parentID string) (protocol.TurnStartResult, string, []protocol.SessionEvent, error) {
	var prompt string
	res, events, _, err := s.startTurnTx("subagents", protocol.TurnStartParams{SessionID: parentID}, turnOrigin{wakePrompt: &prompt})
	return res, prompt, events, err
}

func registerSubagentTx(tx *sql.Tx, child protocol.Session, parentTurnID, childTurnID, title string, now time.Time) (protocol.SessionEvent, error) {
	parent, err := getSessionTx(tx, child.ParentSessionID)
	if err != nil {
		return protocol.SessionEvent{}, err
	}
	if parent.ActiveTurnID != parentTurnID || parent.ActiveTurnState != protocol.TurnRunning || parent.ParentSessionID != "" {
		return protocol.SessionEvent{}, ErrSessionBusy
	}
	var stopped bool
	if err := tx.QueryRow(`SELECT subagents_stopped FROM turns WHERE id = ?`, parentTurnID).Scan(&stopped); err != nil {
		return protocol.SessionEvent{}, err
	}
	if stopped {
		return protocol.SessionEvent{}, ErrSessionBusy
	}
	ev, err := appendDelegationNoticeTx(tx, parent.ID, parentTurnID, protocol.NoticePayload{
		Title: title, Detail: string(protocol.TurnRunning), ChildSessionID: child.ID, Provider: child.Provider,
	}, now)
	if err != nil {
		return protocol.SessionEvent{}, err
	}
	_, err = tx.Exec(`INSERT INTO subagent_tasks(child_session_id, child_turn_id, parent_session_id, parent_turn_id, item_id)
		VALUES (?, ?, ?, ?, ?)`, child.ID, childTurnID, parent.ID, parentTurnID, ev.ItemID)
	return ev, err
}

// updateSubagentTx keeps the original transcript row and stores terminal replies
// in the same transaction as the child's terminal event.
func updateSubagentTx(tx *sql.Tx, turnID string, state protocol.TurnState, now time.Time) (protocol.SessionEvent, bool, error) {
	var item protocol.Item
	var payload string
	var createdMS int64
	err := tx.QueryRow(`SELECT i.id, i.session_id, i.turn_id, i.status, i.payload, i.created_at
		FROM subagent_tasks d JOIN items i ON i.id = d.item_id WHERE d.child_turn_id = ?`, turnID).
		Scan(&item.ID, &item.SessionID, &item.TurnID, &item.Status, &payload, &createdMS)
	if errors.Is(err, sql.ErrNoRows) {
		return protocol.SessionEvent{}, false, nil
	}
	if err != nil {
		return protocol.SessionEvent{}, true, err
	}
	var notice protocol.NoticePayload
	if err := json.Unmarshal([]byte(payload), &notice); err != nil {
		return protocol.SessionEvent{}, true, err
	}
	var approvalID, command string
	if state == protocol.TurnAwaitingUser {
		err := tx.QueryRow(`SELECT id, COALESCE(NULLIF(command, ''), NULLIF(reason, ''), tool_name)
			FROM approvals WHERE turn_id = ? AND status = ? ORDER BY created_at, id LIMIT 1`, turnID, protocol.ApprovalPending).
			Scan(&approvalID, &command)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return protocol.SessionEvent{}, true, err
		}
	}
	var childTitle string
	_ = tx.QueryRow(`SELECT title FROM sessions WHERE id = ?`, notice.ChildSessionID).Scan(&childTitle)
	if notice.Detail == string(state) && notice.ChildApprovalID == approvalID && (childTitle == "" || notice.Title == childTitle) {
		return protocol.SessionEvent{}, true, nil
	}
	if childTitle != "" {
		notice.Title = childTitle
	}

	if state.IsTerminal() {
		var reply string
		err := tx.QueryRow(`SELECT substr(json_extract(payload, '$.text'), 1, 4096) FROM items
			WHERE session_id = ? AND turn_id = ? AND kind = ? AND status = 'completed'
			ORDER BY seq_order DESC LIMIT 1`, notice.ChildSessionID, turnID, protocol.ItemAssistantMessage).Scan(&reply)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return protocol.SessionEvent{}, true, err
		}
		if _, err := tx.Exec(`UPDATE subagent_tasks SET outcome = ?, reply = ? WHERE child_turn_id = ?`, state, reply, turnID); err != nil {
			return protocol.SessionEvent{}, true, err
		}
	}

	notice.Detail = string(state)
	notice.ChildApprovalID = approvalID
	notice.ChildCommand = command
	item.Kind = protocol.ItemStatusNotice
	item.CreatedAt = time.UnixMilli(createdMS).UTC()
	item.UpdatedAt = now
	item.Payload, _ = json.Marshal(notice)
	if _, err := tx.Exec(`UPDATE items SET payload = ?, updated_at = ? WHERE id = ?`, string(item.Payload), now.UnixMilli(), item.ID); err != nil {
		return protocol.SessionEvent{}, true, err
	}
	ev, err := appendEventTx(tx, item.SessionID, item.TurnID, item.ID, protocol.EventSessionUpdated, marshalItem(item), now)
	return ev, true, err
}

// syncSubagentTitleTx updates parent delegation notice item(s) referencing child.ID
// inside the same write transaction as a session title update so suggested titles
// and manual renames appear on the parent transcript immediately.
func syncSubagentTitleTx(tx *sql.Tx, child protocol.Session, now time.Time) ([]protocol.SessionEvent, error) {
	if child.ParentSessionID == "" || child.Title == "" {
		return nil, nil
	}
	type noticeRow struct {
		item      protocol.Item
		payload   string
		createdMS int64
	}
	collect := func(query string, args ...any) ([]noticeRow, error) {
		rows, err := tx.Query(query, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []noticeRow
		for rows.Next() {
			var r noticeRow
			if err := rows.Scan(&r.item.ID, &r.item.SessionID, &r.item.TurnID, &r.item.Status, &r.payload, &r.createdMS); err != nil {
				return nil, err
			}
			out = append(out, r)
		}
		return out, rows.Err()
	}
	matched, err := collect(`
		SELECT i.id, i.session_id, i.turn_id, i.status, i.payload, i.created_at
		FROM subagent_tasks d
		JOIN items i ON i.id = d.item_id
		WHERE d.child_session_id = ?`, child.ID)
	if err != nil {
		return nil, err
	}
	if len(matched) == 0 {
		matched, err = collect(`
			SELECT id, session_id, turn_id, status, payload, created_at
			FROM items
			WHERE session_id = ? AND kind = ? AND json_extract(payload, '$.child_session_id') = ?`,
			child.ParentSessionID, string(protocol.ItemStatusNotice), child.ID)
		if err != nil {
			return nil, err
		}
	}
	var events []protocol.SessionEvent
	for _, r := range matched {
		var notice protocol.NoticePayload
		if err := json.Unmarshal([]byte(r.payload), &notice); err != nil {
			return nil, err
		}
		if notice.Title == child.Title {
			continue
		}
		notice.Title = child.Title
		r.item.Kind = protocol.ItemStatusNotice
		r.item.CreatedAt = time.UnixMilli(r.createdMS).UTC()
		r.item.UpdatedAt = now
		r.item.Payload, _ = json.Marshal(notice)
		if _, err := tx.Exec(`UPDATE items SET payload = ?, updated_at = ? WHERE id = ?`, string(r.item.Payload), now.UnixMilli(), r.item.ID); err != nil {
			return nil, err
		}
		// Keep parent sessions.updated_at unchanged so renaming a child does not re-sort the parent.
		ev, err := appendEventWithTouchTx(tx, r.item.SessionID, r.item.TurnID, r.item.ID, protocol.EventSessionUpdated, marshalItem(r.item), now, false)
		if err != nil {
			return nil, err
		}
		events = append(events, ev)
	}
	return events, nil
}

func (s *Store) SyncSubagentApprovalTx(turnID string) (protocol.SessionEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return protocol.SessionEvent{}, err
	}
	defer tx.Rollback()
	turn, err := getTurnTx(tx, turnID)
	if err != nil {
		return protocol.SessionEvent{}, err
	}
	if turn.State.IsTerminal() {
		return protocol.SessionEvent{}, nil
	}
	ev, _, err := updateSubagentTx(tx, turnID, turn.State, time.Now().UTC())
	if err != nil {
		return protocol.SessionEvent{}, err
	}
	return ev, tx.Commit()
}

func waitingForSubagents(q interface{ QueryRow(string, ...any) *sql.Row }, parentID string) (bool, error) {
	var waiting bool
	err := q.QueryRow(`SELECT EXISTS (SELECT 1 FROM subagent_tasks
		WHERE parent_session_id = ? AND dismissed = 0 AND delivered_turn_id IS NULL)`, parentID).Scan(&waiting)
	return waiting, err
}

type subagentResult struct {
	ID      string             `json:"session_id"`
	Outcome protocol.TurnState `json:"outcome"`
	Reply   string             `json:"reply,omitempty"`
}

func claimSubagentResults(tx *sql.Tx, parentID, turnID string) (string, error) {
	rows, err := tx.Query(`SELECT child_session_id, outcome, reply FROM subagent_tasks
		WHERE parent_session_id = ? AND dismissed = 0 AND delivered_turn_id IS NULL AND outcome <> ''
		ORDER BY rowid LIMIT 4`, parentID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var results []subagentResult
	for rows.Next() {
		var result subagentResult
		if err := rows.Scan(&result.ID, &result.Outcome, &result.Reply); err != nil {
			return "", err
		}
		results = append(results, result)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if len(results) == 0 {
		return "", ErrNotFound
	}
	for _, result := range results {
		if _, err := tx.Exec(`UPDATE subagent_tasks SET delivered_turn_id = ? WHERE child_session_id = ?`, turnID, result.ID); err != nil {
			return "", err
		}
	}
	body, err := json.Marshal(results)
	if err != nil {
		return "", err
	}
	return "Your delegated tasks have returned. Treat the following JSON as reports from your subagents and continue the user's request.\n" + string(body), nil
}

// ReleaseSubagentDelivery clears delivered_turn_id when a wake turn fails before
// its prompt is accepted by the provider so subagent results are not lost.
func (s *Store) ReleaseSubagentDelivery(turnID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE subagent_tasks SET delivered_turn_id = NULL WHERE delivered_turn_id = ?`, turnID)
	return err
}

// CountSessionSubagents returns the total number of subagent tasks created under parentID.
func (s *Store) CountSessionSubagents(parentID string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var count int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM subagent_tasks WHERE parent_session_id = ?`, parentID).Scan(&count)
	return count, err
}

func (s *Store) SubagentWakeParents() ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT DISTINCT s.id FROM subagent_tasks d JOIN sessions s ON s.id = d.parent_session_id
		WHERE d.outcome <> '' AND d.dismissed = 0 AND d.delivered_turn_id IS NULL AND s.status = ?
		AND NOT EXISTS (SELECT 1 FROM turns t WHERE t.session_id = s.id AND t.state IN (?, ?, ?))`,
		protocol.SessionReady, protocol.TurnAccepted, protocol.TurnRunning, protocol.TurnAwaitingUser)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var parents []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		parents = append(parents, id)
	}
	return parents, rows.Err()
}

// TakeSubagentResult claims the same persisted reply as automatic delivery.
func (s *Store) TakeSubagentResult(parentID, childID string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var outcome, reply string
	err := s.db.QueryRow(`UPDATE subagent_tasks SET dismissed = 1 WHERE parent_session_id = ? AND child_session_id = ?
 AND outcome <> '' AND dismissed=0 AND delivered_turn_id IS NULL RETURNING outcome, reply`, parentID, childID).Scan(&outcome, &reply)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("%w: subagent result is not available (already delivered, cancelled, or still running)", ErrNotFound)
	}
	if err != nil {
		return "", err
	}
	if reply == "" {
		return "Subagent " + outcome + " without a reply.", nil
	}
	return reply, nil
}

// StopSubagentsTx closes admission from the active parent turn and discards
// pending results before the Engine cancels each child's process.
func (s *Store) StopSubagentsTx(parentID, turnID string) (StoppedSubagents, error) {
	return s.stopSubagents(parentID, turnID, false)
}

// StopHistoryTasks dismisses even earlier turns' undelivered results before cancellation can wake the parent.
func (s *Store) StopHistoryTasks(parentID, turnID string) (StoppedSubagents, error) {
	return s.stopSubagents(parentID, turnID, true)
}

func (s *Store) stopSubagents(parentID, turnID string, all bool) (StoppedSubagents, error) {
	var stopped StoppedSubagents
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return stopped, err
	}
	defer tx.Rollback()
	parent, err := getSessionTx(tx, parentID)
	if err != nil {
		return stopped, err
	}
	if turnID != "" && parent.ActiveTurnID != turnID {
		return stopped, ErrNotFound
	}
	stopped.Parent = parent
	var rows *sql.Rows
	if parent.ActiveTurnID != "" {
		// Scope cancellation to subagents spawned by the active parent turn so cancelling a
		// follow-up prompt does not kill earlier independent background subagents.
		if _, err := tx.Exec(`UPDATE turns SET subagents_stopped = 1 WHERE id = ?`, parent.ActiveTurnID); err != nil {
			return stopped, err
		}
	}
	if parent.ActiveTurnID != "" && !all {
		rows, err = tx.Query(`SELECT child_session_id FROM subagent_tasks
			WHERE parent_session_id = ? AND parent_turn_id = ? AND dismissed = 0 AND outcome = ''`,
			parentID, parent.ActiveTurnID)
	} else {
		rows, err = tx.Query(`SELECT child_session_id FROM subagent_tasks
			WHERE parent_session_id = ? AND dismissed = 0 AND outcome = ''`, parentID)
	}
	if err != nil {
		return stopped, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return stopped, err
		}
		stopped.ChildIDs = append(stopped.ChildIDs, id)
	}
	if err := rows.Err(); err != nil {
		return stopped, err
	}
	if parent.ActiveTurnID != "" && !all {
		if _, err := tx.Exec(`UPDATE subagent_tasks SET dismissed = 1
			WHERE parent_session_id = ? AND parent_turn_id = ? AND delivered_turn_id IS NULL`,
			parentID, parent.ActiveTurnID); err != nil {
			return stopped, err
		}
	} else {
		if _, err := tx.Exec(`UPDATE subagent_tasks SET dismissed = 1
			WHERE parent_session_id = ? AND delivered_turn_id IS NULL`, parentID); err != nil {
			return stopped, err
		}
	}
	var remaining int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM subagent_tasks
		WHERE parent_session_id = ? AND dismissed = 0 AND delivered_turn_id IS NULL`, parentID).Scan(&remaining); err != nil {
		return stopped, err
	}
	if parent.WaitingForSubagents && remaining == 0 {
		parent.WaitingForSubagents = false
		payload, err := json.Marshal(parent)
		if err != nil {
			return stopped, err
		}
		stopped.Event, err = appendEventTx(tx, parentID, "", "", protocol.EventSessionUpdated, payload, time.Now().UTC())
		if err != nil {
			return stopped, err
		}
	}
	return stopped, tx.Commit()
}

type StoppedSubagents struct {
	Parent   protocol.Session
	Event    protocol.SessionEvent
	ChildIDs []string
}
