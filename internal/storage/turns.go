package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/google/uuid"
)

// StartUserTurn atomically admits one active turn, persists its message and events,
// and returns the provisional title. Repeated request IDs replay the accepted result.
// An empty title means that this turn may not suggest a session name.
func (s *Store) StartUserTurn(clientID string, params protocol.TurnStartParams) (protocol.TurnStartResult, string, []protocol.SessionEvent, bool, error) {
	var title string
	res, events, dup, err := s.startTurnTx(clientID, params, turnOrigin{initialTitle: &title})
	return res, title, events, dup, err
}

func initialTitle(text, fallback string) string {
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#> "))
		if line == "" {
			continue
		}
		if runes := []rune(line); len(runes) > 36 {
			return string(runes[:36]) + "…"
		}
		return line
	}
	return fallback
}

type turnOrigin struct {
	initialTitle *string
	parentTurnID string
	wakePrompt   *string
}

func (s *Store) startTurnTx(
	clientID string,
	params protocol.TurnStartParams,
	origin turnOrigin,
) (res protocol.TurnStartResult, events []protocol.SessionEvent, duplicate bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return res, nil, false, err
	}
	defer tx.Rollback()

	reqHash := hashRequest(params)
	if params.RequestID != "" {
		var existingHash, resultJSON string
		err := tx.QueryRow(
			`SELECT request_hash, result_json FROM request_dedup WHERE client_id = ? AND request_id = ?`,
			clientID, params.RequestID,
		).Scan(&existingHash, &resultJSON)
		if err == nil {
			if existingHash != reqHash {
				return res, nil, false, ErrIdempotencyConflict
			}
			if err := json.Unmarshal([]byte(resultJSON), &res); err != nil {
				return res, nil, false, err
			}
			// Refresh Turn state from live DB so replays after restart reflect actual state (e.g. interrupted/completed).
			if liveTurn, terr := getTurnTx(tx, res.Turn.ID); terr == nil {
				res.Turn = liveTurn
			}
			return res, nil, true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return res, nil, false, err
		}
	}

	sess, err := getSessionTx(tx, params.SessionID)
	if err != nil {
		return res, nil, false, err
	}
	var wsRoot string
	if sess.WorkspaceID != "" {
		if err := tx.QueryRow(`SELECT root_path FROM workspaces WHERE id = ? AND removed_at IS NULL`, sess.WorkspaceID).Scan(&wsRoot); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return res, nil, false, ErrWorkspaceRemoved
			}
			return res, nil, false, err
		}
	}
	checkoutLocked := false
	if sess.WorkspaceID != "" {
		if sess.CWD == "" || filepath.Clean(sess.CWD) == filepath.Clean(wsRoot) {
			checkoutLocked = s.switching[sess.WorkspaceID]
		} else {
			checkoutLocked = s.switching[sess.WorkspaceID+"\x00"+filepath.Clean(sess.CWD)]
		}
	}
	if sess.ActiveTurnID != "" || checkoutLocked {
		return res, nil, false, ErrSessionBusy
	}

	if origin.wakePrompt != nil && sess.Status != protocol.SessionReady {
		return res, nil, false, ErrNotFound
	}

	now := time.Now().UTC()
	nowMS := now.UnixMilli()
	provider := sess.Provider
	if params.Provider != "" {
		provider = params.Provider
	}
	turn := protocol.Turn{
		ID:        "turn-" + uuid.NewString()[:8],
		SessionID: sess.ID,
		Provider:  provider,
		State:     protocol.TurnAccepted,
		RequestID: params.RequestID,
		CreatedAt: now,
		UpdatedAt: now,
	}

	if _, err := tx.Exec(
		`INSERT INTO turns(id, session_id, provider, state, request_id, error, created_at, updated_at, context_before_order)
		 VALUES (?, ?, ?, ?, ?, '', ?, ?, (SELECT COALESCE(MAX(seq_order), 0) FROM items WHERE session_id = ?))`,
		turn.ID, turn.SessionID, provider, string(turn.State), turn.RequestID, nowMS, nowMS, turn.SessionID,
	); err != nil {
		return res, nil, false, err
	}

	if err = finalizeHistory(tx, sess, turn, origin.wakePrompt != nil); err != nil {
		return res, nil, false, err
	}
	if origin.wakePrompt != nil {
		prompt, err := claimSubagentResults(tx, sess.ID, turn.ID)
		if err != nil {
			return res, nil, false, err
		}
		*origin.wakePrompt = prompt
	}

	newTitle := sess.Title
	if origin.wakePrompt == nil && protocol.IsPlaceholderTitle(sess.Title) {
		var prior bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM turns WHERE session_id=? AND id<>?)", sess.ID, turn.ID).Scan(&prior); err != nil {
			return res, nil, false, err
		}
		if !prior {
			newTitle = initialTitle(params.Input.Text, sess.Title)
			if origin.initialTitle != nil {
				*origin.initialTitle = newTitle
			}
		}
	}
	newModel := sess.Model
	if params.Model != "" || provider != sess.Provider {
		newModel = params.Model
	}
	newPerm := sess.PermissionMode
	if params.PermissionMode != "" {
		newPerm = params.PermissionMode
	} else if provider != sess.Provider && sess.ParentSessionID == "" {
		newPerm = protocol.PermAsk
	}
	if err := checkChildPermission(sess, newPerm); err != nil {
		return res, nil, false, err
	}
	// A client that sends no level keeps the one already stored for this session.
	newEffort := sess.ReasoningEffort
	if params.ReasoningEffort != "" {
		newEffort = params.ReasoningEffort
	}
	if _, err := tx.Exec(
		`UPDATE sessions SET title = ?, model = ?, permission_mode = ?, reasoning_effort = ?, updated_at = ?, provider = ?,
		 context_tokens=CASE WHEN provider=? AND model=? THEN context_tokens END,
		 context_window=CASE WHEN provider=? AND model=? THEN context_window ELSE 0 END,
		 context_detail=CASE WHEN provider=? AND model=? THEN context_detail ELSE '' END,
		 cache_tokens=CASE WHEN provider=? AND model=? THEN cache_tokens END,
		 cache_touched_at=CASE WHEN provider=? AND model=? THEN cache_touched_at END,
		 provider_session_id = COALESCE((SELECT native_id FROM provider_threads WHERE session_id = ? AND provider = ?), '')
		 WHERE id = ?`,
		newTitle, newModel, string(newPerm), newEffort, nowMS, provider,
		provider, newModel,
		provider, newModel,
		provider, newModel,
		provider, newModel,
		provider, newModel,
		sess.ID, provider, sess.ID,
	); err != nil {
		return res, nil, false, err
	}

	// Commit original bytes with the message so an accepted turn is downloadable
	// after completion and restart, without storing binary data in the journal.
	for i, file := range params.Input.Attachments {
		if _, err := tx.Exec(`INSERT INTO attachments(turn_id, position, name, mime, size) VALUES (?, ?, ?, ?, ?)`,
			turn.ID, i, file.Name, file.MIME, len(file.Data)); err != nil {
			return res, nil, false, err
		}
		part := 0
		for data := range slices.Chunk(file.Data, attachmentPartSize) {
			if _, err := tx.Exec("INSERT INTO attachment_chunks(turn_id,position,part,data) VALUES(?,?,?,?)", turn.ID, i, part, data); err != nil {
				return res, nil, false, err
			}
			part++
		}
	}
	msgPayload, _ := json.Marshal(protocol.MessagePayload{Text: params.Input.Text, Attachments: protocol.AttachmentNames(params.Input.Attachments)})
	var switchItem *protocol.Item
	if provider != sess.Provider {
		payload, _ := json.Marshal(protocol.NoticePayload{
			Title:        "Agent switched",
			Detail:       fmt.Sprintf("%s → %s", sess.Provider, provider),
			FromProvider: sess.Provider,
			FromModel:    sess.Model,
			ToProvider:   provider,
			ToModel:      newModel,
		})
		switchItem = &protocol.Item{
			ID: "item-" + uuid.NewString()[:8], SessionID: sess.ID, TurnID: turn.ID,
			Kind: protocol.ItemStatusNotice, Status: "info", Payload: payload, CreatedAt: now, UpdatedAt: now,
		}
		if _, err := insertItemTx(tx, *switchItem); err != nil {
			return res, nil, false, err
		}
	}
	userItem := protocol.Item{
		ID:        "item-" + uuid.NewString()[:8],
		SessionID: sess.ID,
		TurnID:    turn.ID,
		Kind:      protocol.ItemUserMessage,
		Status:    "completed",
		Payload:   msgPayload,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if origin.wakePrompt == nil {
		if _, err := insertItemTx(tx, userItem); err != nil {
			return res, nil, false, err
		}
	}

	acceptPayload, _ := json.Marshal(map[string]any{
		"turn":             turn,
		"title":            newTitle,
		"model":            newModel,
		"permission_mode":  newPerm,
		"reasoning_effort": newEffort,
	})
	ev1, err := appendEventTx(tx, sess.ID, turn.ID, "", protocol.EventTurnAccepted, acceptPayload, now)
	if err != nil {
		return res, nil, false, err
	}
	events = append(events, ev1)
	if switchItem != nil {
		ev, err := appendEventTx(tx, sess.ID, turn.ID, switchItem.ID, protocol.EventSessionUpdated, marshalItem(*switchItem), now)
		if err != nil {
			return res, nil, false, err
		}
		events = append(events, ev)
	}
	if origin.wakePrompt == nil {
		ev, err := appendEventTx(tx, sess.ID, turn.ID, userItem.ID, protocol.EventMessageCreated, marshalItem(userItem), now)
		if err != nil {
			return res, nil, false, err
		}
		events = append(events, ev)
	}
	dismissEvents, err := dismissInterruptedNoticesTx(tx, sess.ID, "", now)
	if err != nil {
		return res, nil, false, err
	}
	events = append(events, dismissEvents...)
	lastSeq := events[len(events)-1].Seq
	if origin.parentTurnID != "" {
		ev, err := registerSubagentTx(tx, sess, origin.parentTurnID, turn.ID, newTitle, now)
		if err != nil {
			return res, nil, false, err
		}
		events = append(events, ev)
	} else if origin.wakePrompt == nil && sess.ParentSessionID != "" && protocol.IsPlaceholderTitle(sess.Title) {
		parent, err := getSessionTx(tx, sess.ParentSessionID)
		if err != nil {
			return res, nil, false, err
		}
		ev, err := appendDelegationNoticeTx(tx, parent.ID, parent.ActiveTurnID, protocol.NoticePayload{
			Title: newTitle, Detail: "delegated", ChildSessionID: sess.ID, Provider: sess.Provider,
		}, now)
		if err != nil {
			return res, nil, false, err
		}
		events = append(events, ev)
	}
	res = protocol.TurnStartResult{
		Turn:    turn,
		LastSeq: lastSeq,
	}

	if params.RequestID != "" {
		resBytes, _ := json.Marshal(res)
		if _, err := tx.Exec(
			`INSERT INTO request_dedup(client_id, request_id, request_hash, status, result_json, created_at) VALUES (?, ?, ?, 'accepted', ?, ?)`,
			clientID, params.RequestID, reqHash, string(resBytes), nowMS,
		); err != nil {
			return res, nil, false, err
		}
	}

	if err := tx.Commit(); err != nil {
		return res, nil, false, err
	}
	return res, events, false, nil
}

// LookupSteerDedup checks whether (clientID, params.RequestID) was already
// committed in request_dedup so Engine.SteerTurn can replay the result without
// invoking the provider adapter a second time.
func (s *Store) LookupSteerDedup(clientID string, params protocol.TurnSteerParams) (protocol.TurnSteerResult, bool, error) {
	var res protocol.TurnSteerResult
	if params.RequestID == "" {
		return res, false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	reqHash := hashRequest(params)
	var existingHash, resultJSON string
	err := s.db.QueryRow(
		`SELECT request_hash, result_json FROM request_dedup WHERE client_id = ? AND request_id = ?`,
		clientID, params.RequestID,
	).Scan(&existingHash, &resultJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return res, false, nil
	}
	if err != nil {
		return res, false, err
	}
	if existingHash != reqHash {
		return res, false, ErrIdempotencyConflict
	}
	if err := json.Unmarshal([]byte(resultJSON), &res); err != nil {
		return res, false, err
	}
	return res, true, nil
}

// AppendSteerMessageTx persists a steered user message under the session's active
// turn (or targetTurnID when the provider already acknowledged injection and the
// turn completed before this transaction ran), stores any attachments at the next
// available positions on that turn, emits message.created, and honors request_id
// idempotency. If targetTurnID is empty and the session has no active turn, it
// returns outcome="prompt_required" without writing request_dedup so the caller
// can fall back to turn.start with the same request_id.
func (s *Store) AppendSteerMessageTx(
	clientID string,
	params protocol.TurnSteerParams,
	targetTurnID string,
) (res protocol.TurnSteerResult, ev protocol.SessionEvent, duplicate bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return res, ev, false, err
	}
	defer tx.Rollback()

	reqHash := hashRequest(params)
	if params.RequestID != "" {
		var existingHash, resultJSON string
		err := tx.QueryRow(
			`SELECT request_hash, result_json FROM request_dedup WHERE client_id = ? AND request_id = ?`,
			clientID, params.RequestID,
		).Scan(&existingHash, &resultJSON)
		if err == nil {
			if existingHash != reqHash {
				return res, ev, false, ErrIdempotencyConflict
			}
			if err := json.Unmarshal([]byte(resultJSON), &res); err != nil {
				return res, ev, false, err
			}
			return res, ev, true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return res, ev, false, err
		}
	}

	sess, err := getSessionTx(tx, params.SessionID)
	if err != nil {
		return res, ev, false, err
	}
	turnID := targetTurnID
	if turnID == "" {
		turnID = sess.ActiveTurnID
	}
	if turnID == "" {
		return protocol.TurnSteerResult{Outcome: protocol.SteerOutcomePromptRequired}, ev, false, nil
	}

	now := time.Now().UTC()
	nowMS := now.UnixMilli()

	var basePos int
	if len(params.Input.Attachments) > 0 {
		if err := tx.QueryRow(`SELECT COALESCE(MAX(position), -1) + 1 FROM attachments WHERE turn_id = ?`, turnID).Scan(&basePos); err != nil {
			return res, ev, false, err
		}
		for i, file := range params.Input.Attachments {
			pos := basePos + i
			if _, err := tx.Exec(`INSERT INTO attachments(turn_id, position, name, mime, size) VALUES (?, ?, ?, ?, ?)`,
				turnID, pos, file.Name, file.MIME, len(file.Data)); err != nil {
				return res, ev, false, err
			}
			part := 0
			for data := range slices.Chunk(file.Data, attachmentPartSize) {
				if _, err := tx.Exec("INSERT INTO attachment_chunks(turn_id,position,part,data) VALUES(?,?,?,?)", turnID, pos, part, data); err != nil {
					return res, ev, false, err
				}
				part++
			}
		}
	}

	msgPayload, _ := json.Marshal(protocol.MessagePayload{
		Text:        params.Input.Text,
		Attachments: protocol.AttachmentNames(params.Input.Attachments),
	})
	userItem := protocol.Item{
		ID:        "item-" + uuid.NewString()[:8],
		SessionID: sess.ID,
		TurnID:    turnID,
		Kind:      protocol.ItemUserMessage,
		Status:    "completed",
		Payload:   msgPayload,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if _, err := insertItemTx(tx, userItem); err != nil {
		return res, ev, false, err
	}
	if _, err := tx.Exec(`UPDATE sessions SET updated_at = ? WHERE id = ?`, nowMS, sess.ID); err != nil {
		return res, ev, false, err
	}
	ev, err = appendEventTx(tx, sess.ID, turnID, userItem.ID, protocol.EventMessageCreated, marshalItem(userItem), now)
	if err != nil {
		return res, ev, false, err
	}

	res = protocol.TurnSteerResult{
		TurnID:  turnID,
		Outcome: protocol.SteerOutcomeInjected,
		LastSeq: ev.Seq,
	}
	if params.RequestID != "" {
		resBytes, _ := json.Marshal(res)
		if _, err := tx.Exec(
			`INSERT INTO request_dedup(client_id, request_id, request_hash, status, result_json, created_at) VALUES (?, ?, ?, 'accepted', ?, ?)`,
			clientID, params.RequestID, reqHash, string(resBytes), nowMS,
		); err != nil {
			return res, ev, false, err
		}
	}

	if err := tx.Commit(); err != nil {
		return res, ev, false, err
	}
	return res, ev, false, nil
}

// TransitionTurnTx updates a turn's state and appends a corresponding journal event atomically.
func (s *Store) TransitionTurnTx(sessionID, turnID string, next protocol.TurnState, errMsg string, kind protocol.EventKind) (protocol.SessionEvent, error) {
	return s.transitionTurnTx(sessionID, turnID, next, errMsg, kind, nil)
}

// FinishTurnTx commits a terminal event and any parent result together.
func (s *Store) FinishTurnTx(sessionID, turnID string, next protocol.TurnState, errMsg string, kind protocol.EventKind) ([]protocol.SessionEvent, error) {
	var parent protocol.SessionEvent
	ev, err := s.transitionTurnTx(sessionID, turnID, next, errMsg, kind, &parent)
	if err != nil {
		return nil, err
	}
	events := []protocol.SessionEvent{ev}
	if parent.SessionID != "" {
		events = append(events, parent)
	}
	return events, nil
}

func (s *Store) transitionTurnTx(sessionID, turnID string, next protocol.TurnState, errMsg string, kind protocol.EventKind, parentEvent *protocol.SessionEvent) (protocol.SessionEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return protocol.SessionEvent{}, err
	}
	defer tx.Rollback()

	now := time.Now().UTC()
	nowMS := now.UnixMilli()

	var completedAt any
	if next.IsTerminal() {
		completedAt = nowMS
	}
	if next == protocol.TurnInterrupted || next == protocol.TurnFailed || next == protocol.TurnCancelled {
		if _, err := tx.Exec(`UPDATE subagent_tasks SET delivered_turn_id = NULL
			WHERE delivered_turn_id = ? AND EXISTS (SELECT 1 FROM turns WHERE id = ? AND state = ?)`,
			turnID, turnID, protocol.TurnAccepted); err != nil {
			return protocol.SessionEvent{}, err
		}
	}
	// Only transition non-terminal turns so a completed/failed/cancelled/interrupted turn
	// can never be overwritten or emit a duplicate terminal journal event.
	res, err := tx.Exec(
		`UPDATE turns SET state = ?, error = ?, updated_at = ?, completed_at = COALESCE(?, completed_at)
		 WHERE id = ? AND session_id = ? AND state IN (?, ?, ?)`,
		string(next), errMsg, nowMS, completedAt, turnID, sessionID,
		string(protocol.TurnAccepted), string(protocol.TurnRunning), string(protocol.TurnAwaitingUser),
	)
	if err != nil {
		return protocol.SessionEvent{}, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return protocol.SessionEvent{}, ErrNotFound
	}
	if next == protocol.TurnCompleted {
		if _, err := tx.Exec(`
UPDATE provider_threads
SET seen_order = (SELECT COALESCE(MAX(seq_order), seen_order) FROM items WHERE session_id = ? AND turn_id = ?),
	seen_delegations = MAX(seen_delegations, (SELECT context_before_order FROM turns WHERE id = ?))
WHERE session_id = ? AND provider = (SELECT provider FROM turns WHERE id = ?)`, sessionID, turnID, turnID, sessionID, turnID); err != nil {
			return protocol.SessionEvent{}, err
		}
	}

	payloadMap := map[string]any{
		"turn_id": turnID,
		"state":   next,
		"error":   errMsg,
	}
	var turnProvider protocol.Provider
	if next.IsTerminal() {
		if turn, err := getTurnTx(tx, turnID); err == nil {
			payloadMap["turn"] = turn
			turnProvider = turn.Provider
		}
		waiting, err := waitingForSubagents(tx, sessionID)
		if err != nil {
			return protocol.SessionEvent{}, err
		}
		if waiting {
			payloadMap["waiting_for_subagents"] = true
		}
	}
	itemID := ""
	if next == protocol.TurnFailed || next == protocol.TurnCancelled {
		np := protocol.NoticePayload{
			Title:   "Turn cancelled",
			Detail:  "Stopped by user",
			IsError: false,
		}
		if next == protocol.TurnFailed {
			np = protocol.NoticePayload{
				Provider: turnProvider,
				Title:    "Turn failed",
				Detail:   errMsg,
				IsError:  true,
			}
		}
		noticeBytes, _ := json.Marshal(np)
		itemID = "item-" + uuid.NewString()[:8]
		noticeItem := protocol.Item{
			ID:        itemID,
			SessionID: sessionID,
			TurnID:    turnID,
			Kind:      protocol.ItemStatusNotice,
			Status:    string(next),
			Payload:   noticeBytes,
			CreatedAt: now,
			UpdatedAt: now,
		}
		if _, err := insertItemTx(tx, noticeItem); err != nil {
			return protocol.SessionEvent{}, err
		}
		payloadMap["notice_item"] = noticeItem
	}

	payload, _ := json.Marshal(payloadMap)
	ev, err := appendEventTx(tx, sessionID, turnID, itemID, kind, payload, now)
	if err != nil {
		return protocol.SessionEvent{}, err
	}
	if parentEvent != nil {
		var managed bool
		*parentEvent, managed, err = updateSubagentTx(tx, turnID, next, now)
		if err == nil && !managed {
			*parentEvent, err = delegationResultTx(tx, sessionID, turnID, next, now)
		}
		if err != nil {
			return protocol.SessionEvent{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return protocol.SessionEvent{}, err
	}
	return ev, nil
}

func delegationResultTx(tx *sql.Tx, childID, turnID string, state protocol.TurnState, now time.Time) (protocol.SessionEvent, error) {
	var parentID, title string
	if err := tx.QueryRow(`SELECT COALESCE(parent_session_id, ''), title FROM sessions
		WHERE id = ? AND NOT EXISTS (SELECT 1 FROM subagent_tasks WHERE child_session_id = ?)`, childID, childID).Scan(&parentID, &title); errors.Is(err, sql.ErrNoRows) {
		return protocol.SessionEvent{}, nil
	} else if err != nil || parentID == "" {
		return protocol.SessionEvent{}, err
	}
	var payload string
	err := tx.QueryRow(`SELECT payload FROM items
		WHERE session_id = ? AND turn_id = ? AND kind = ? AND status = 'completed'
		ORDER BY seq_order DESC LIMIT 1`, childID, turnID, protocol.ItemAssistantMessage).Scan(&payload)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return protocol.SessionEvent{}, err
	}
	var message protocol.MessagePayload
	if payload != "" {
		_ = json.Unmarshal([]byte(payload), &message)
	}
	result := fmt.Sprintf("Delegated task %q ended with status %s.", title, state)
	if message.Text != "" {
		result += "\n" + message.Text
	}
	return appendDelegationNoticeTx(tx, parentID, "", protocol.NoticePayload{
		Title: title, Detail: string(state), ChildSessionID: childID, DelegationResult: result,
	}, now)
}

func appendDelegationNoticeTx(tx *sql.Tx, sessionID, turnID string, notice protocol.NoticePayload, now time.Time) (protocol.SessionEvent, error) {
	payload, _ := json.Marshal(notice)
	item := protocol.Item{
		ID: "item-" + uuid.NewString()[:8], SessionID: sessionID, TurnID: turnID, Kind: protocol.ItemStatusNotice,
		Status: "info", Payload: payload, CreatedAt: now, UpdatedAt: now,
	}
	if _, err := insertItemTx(tx, item); err != nil {
		return protocol.SessionEvent{}, err
	}
	return appendEventTx(tx, sessionID, turnID, item.ID, protocol.EventSessionUpdated, marshalItem(item), now)
}

// UpsertItemAndEventTx inserts or updates an item and appends its matching journal event in one transaction.
func (s *Store) UpsertItemAndEventTx(item protocol.Item, eventKind protocol.EventKind, eventPayload json.RawMessage) (protocol.SessionEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return protocol.SessionEvent{}, err
	}
	defer tx.Rollback()

	now := time.Now().UTC()
	if item.CreatedAt.IsZero() {
		item.CreatedAt = now
	}
	item.UpdatedAt = now

	var exists int
	err = tx.QueryRow(`SELECT 1 FROM items WHERE id = ?`, item.ID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		if _, err := insertItemTx(tx, item); err != nil {
			return protocol.SessionEvent{}, err
		}
	} else if err == nil {
		if _, err := tx.Exec(
			`UPDATE items SET status = ?, payload = ?, updated_at = ? WHERE id = ?`,
			item.Status, string(item.Payload), now.UnixMilli(), item.ID,
		); err != nil {
			return protocol.SessionEvent{}, err
		}
	} else {
		return protocol.SessionEvent{}, err
	}

	if len(eventPayload) == 0 {
		eventPayload = marshalItem(item)
	}
	ev, err := s.appendEventPreparedTx(tx, item.SessionID, item.TurnID, item.ID, eventKind, eventPayload, now)
	if err != nil {
		return protocol.SessionEvent{}, err
	}
	if err := tx.Commit(); err != nil {
		return protocol.SessionEvent{}, err
	}
	return ev, nil
}

// PendingEvent describes a single session journal event to persist in a batch transaction.
type PendingEvent struct {
	SessionID string
	TurnID    string
	ItemID    string
	Kind      protocol.EventKind
	Payload   json.RawMessage
}

// PersistStreamingBatchTx atomically commits an optional items.payload checkpoint alongside one or
// more delta events for a single session in one SQLite transaction, preserving strict monotonic
// per-session sequence ordering while minimizing Store.mu contention and WAL commit overhead.
func (s *Store) PersistStreamingBatchTx(checkpoint *protocol.Item, events []PendingEvent) ([]protocol.SessionEvent, error) {
	if len(events) == 0 {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	now := time.Now().UTC()
	nowMS := now.UnixMilli()

	if checkpoint != nil {
		item := *checkpoint
		if item.CreatedAt.IsZero() {
			item.CreatedAt = now
		}
		item.UpdatedAt = now

		var exists int
		err = tx.QueryRow(`SELECT 1 FROM items WHERE id = ?`, item.ID).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			if _, err := insertItemTx(tx, item); err != nil {
				return nil, err
			}
		} else if err == nil {
			if _, err := tx.Exec(
				`UPDATE items SET status = ?, payload = ?, updated_at = ? WHERE id = ?`,
				item.Status, string(item.Payload), nowMS, item.ID,
			); err != nil {
				return nil, err
			}
		} else {
			return nil, err
		}
	}

	sessionID := events[0].SessionID
	var endSeq int64
	bump := tx.Stmt(s.stmtBumpSeqBatch)
	err = bump.QueryRow(len(events), nowMS, sessionID).Scan(&endSeq)
	_ = bump.Close()
	if err != nil {
		return nil, err
	}

	startSeq := endSeq - int64(len(events))
	ins := tx.Stmt(s.stmtInsertEvent)
	defer ins.Close()

	committed := make([]protocol.SessionEvent, len(events))
	for i, pe := range events {
		payload := pe.Payload
		if len(payload) == 0 {
			payload = json.RawMessage(`{}`)
		}
		seq := startSeq + int64(i) + 1
		if _, err := ins.Exec(pe.SessionID, seq, pe.TurnID, pe.ItemID, string(pe.Kind), string(payload), protocol.EventSchemaV1, nowMS); err != nil {
			return nil, err
		}
		committed[i] = protocol.SessionEvent{
			SessionID:     pe.SessionID,
			Seq:           seq,
			TurnID:        pe.TurnID,
			ItemID:        pe.ItemID,
			Kind:          pe.Kind,
			Payload:       payload,
			SchemaVersion: protocol.EventSchemaV1,
			Timestamp:     now,
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return committed, nil
}

func getTurnTx(tx *sql.Tx, turnID string) (protocol.Turn, error) {
	var t protocol.Turn
	var createdMS, updatedMS int64
	var completedMS sql.NullInt64
	var usageJSON string
	err := tx.QueryRow(`
SELECT id, session_id, provider, state, request_id, error, created_at, updated_at, completed_at, usage_json
FROM turns WHERE id = ?`, turnID,
	).Scan(&t.ID, &t.SessionID, &t.Provider, &t.State, &t.RequestID, &t.Error, &createdMS, &updatedMS, &completedMS, &usageJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return protocol.Turn{}, ErrNotFound
	}
	if err != nil {
		return protocol.Turn{}, err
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
	return t, nil
}

// RecordContextUsage updates the session snapshot and event stream atomically
// without treating a measurement as user activity.
func (s *Store) RecordContextUsage(sessionID, turnID, model string, usage protocol.ContextUsage) (protocol.SessionEvent, error) {
	var zero protocol.SessionEvent
	isReset := usage == (protocol.ContextUsage{})
	if !usage.Valid() && !isReset {
		return zero, errors.New("invalid context usage")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return zero, err
	}
	defer tx.Rollback()

	effective := usage.Clone()
	if !isReset && effective.CacheTokens == nil && effective.CacheTouchedAt == nil {
		var prevCacheTokens, prevCacheTouchedMS sql.NullInt64
		if err := tx.QueryRow(`SELECT cache_tokens, cache_touched_at FROM sessions WHERE id = ?`, sessionID).Scan(&prevCacheTokens, &prevCacheTouchedMS); err == nil {
			if prevCacheTokens.Valid {
				v := prevCacheTokens.Int64
				effective.CacheTokens = &v
			}
			if prevCacheTouchedMS.Valid {
				ts := time.UnixMilli(prevCacheTouchedMS.Int64).UTC()
				effective.CacheTouchedAt = &ts
			}
		}
	}

	ctxDetail, cacheTokens, cacheTouchedMS := marshalContextUsageColumns(effective)
	// Pi can compact after completion. Only the newest turn of this model
	// may report, even when an older asynchronous request finishes later.
	res, err := tx.Exec(`UPDATE sessions SET context_tokens=?, context_window=?, context_detail=?, cache_tokens=?, cache_touched_at=?
	WHERE id=? AND model=? AND ? = (SELECT CASE WHEN provider=sessions.provider THEN id END
	FROM turns WHERE session_id=sessions.id ORDER BY rowid DESC LIMIT 1)`,
		effective.Tokens, effective.Window, ctxDetail, cacheTokens, cacheTouchedMS, sessionID, model, turnID)
	if err != nil {
		return zero, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return zero, err
	}
	if n == 0 {
		return zero, ErrNotFound
	}
	payload, err := json.Marshal(effective)
	if err != nil {
		return zero, err
	}
	ev, err := appendEventWithTouchTx(tx, sessionID, turnID, "", protocol.EventContextUsage, payload, time.Now().UTC(), false)
	if err != nil {
		return zero, err
	}
	return ev, tx.Commit()
}

// RecordTurnUsage persists cumulative billing usage on a turn and appends a turn.usage
// event without treating the measurement as user activity.
func (s *Store) RecordTurnUsage(sessionID, turnID string, usage protocol.TurnUsage) (protocol.SessionEvent, error) {
	var zero protocol.SessionEvent
	if sessionID == "" || turnID == "" || !usage.HasData() {
		return zero, ErrInvalidInput
	}
	payload, err := json.Marshal(usage)
	if err != nil {
		return zero, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return zero, err
	}
	defer tx.Rollback()

	res, err := tx.Exec(`UPDATE turns SET usage_json = ? WHERE id = ? AND session_id = ?`, string(payload), turnID, sessionID)
	if err != nil {
		return zero, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return zero, err
	}
	if n == 0 {
		return zero, ErrNotFound
	}
	ev, err := appendEventWithTouchTx(tx, sessionID, turnID, "", protocol.EventTurnUsageUpdated, payload, time.Now().UTC(), false)
	if err != nil {
		return zero, err
	}
	return ev, tx.Commit()
}

// RecordPlanUpdate persists a canonical plan snapshot in the session event journal atomically.
func (s *Store) RecordPlanUpdate(sessionID, turnID string, plan protocol.Plan) (protocol.SessionEvent, error) {
	var zero protocol.SessionEvent
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return zero, err
	}
	defer tx.Rollback()

	var exists int
	if err := tx.QueryRow(`SELECT 1 FROM sessions WHERE id = ?`, sessionID).Scan(&exists); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return zero, ErrNotFound
		}
		return zero, err
	}
	if turnID == "" {
		_ = tx.QueryRow(`SELECT id FROM turns WHERE session_id = ? AND state IN (?, ?, ?) ORDER BY +created_at DESC LIMIT 1`,
			sessionID, string(protocol.TurnAccepted), string(protocol.TurnRunning), string(protocol.TurnAwaitingUser),
		).Scan(&turnID)
	}
	normalized := protocol.Plan{
		Explanation: strings.TrimSpace(plan.Explanation),
		Steps:       make([]protocol.PlanStep, 0, len(plan.Steps)),
	}
	for _, st := range plan.Steps {
		label := strings.TrimSpace(st.Step)
		if label == "" {
			continue
		}
		normalized.Steps = append(normalized.Steps, protocol.PlanStep{
			Step:   label,
			Status: protocol.NormalizePlanStepStatus(string(st.Status)),
		})
	}
	payload, err := json.Marshal(normalized)
	if err != nil {
		return zero, err
	}
	ev, err := appendEventWithTouchTx(tx, sessionID, turnID, "", protocol.EventPlanUpdated, payload, time.Now().UTC(), false)
	if err != nil {
		return zero, err
	}
	return ev, tx.Commit()
}
