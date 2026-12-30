package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/google/uuid"
)

// DetachSessionToScratch rebinds a genuine no-project session (with empty or
// scratch workspace_id) to a persistent scratch directory so turns and subagents share a valid CWD.
func (s *Store) DetachSessionToScratch(sessionID, cwd, scratchRoot string) error {
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(cwd) == "" || strings.TrimSpace(scratchRoot) == "" {
		return fmt.Errorf("%w: scratch detach requires session, cwd, and root", ErrInvalidInput)
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	now := time.Now().UnixMilli()
	if _, err := tx.Exec(`INSERT INTO workspaces(id, name, root_path, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?) ON CONFLICT(id) DO NOTHING`, scratchWorkspaceID, "Scratch", scratchRoot, now, now); err != nil {
		return err
	}
	res, err := tx.Exec(
		`UPDATE sessions SET workspace_id = ?, cwd = ? WHERE id = ? AND (workspace_id = '' OR workspace_id = ?)`,
		scratchWorkspaceID, cwd, sessionID, scratchWorkspaceID,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

// CreateSession inserts a new durable session owned by workspaceID.
func (s *Store) CreateSession(params protocol.SessionCreateParams) (protocol.Session, error) {
	return s.CreateSessionAt(params, "", "")
}

// CreateSessionAt persists the Engine-selected directory with the conversation.
func (s *Store) CreateSessionAt(params protocol.SessionCreateParams, cwd, scratchRoot string) (protocol.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	workspaceID := params.WorkspaceID
	if workspaceID == scratchWorkspaceID {
		return protocol.Session{}, ErrNotFound
	}
	if workspaceID == "" && scratchRoot != "" {
		now := time.Now().UnixMilli()
		if _, err := s.db.Exec(`INSERT INTO workspaces(id, name, root_path, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?) ON CONFLICT(id) DO NOTHING`, scratchWorkspaceID, "Scratch", scratchRoot, now, now); err != nil {
			return protocol.Session{}, err
		}
		workspaceID = scratchWorkspaceID
	}

	var wsExists int
	if err := s.db.QueryRow(`SELECT 1 FROM workspaces WHERE id = ? AND removed_at IS NULL`, workspaceID).Scan(&wsExists); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return protocol.Session{}, ErrNotFound
		}
		return protocol.Session{}, err
	}

	perm := params.PermissionMode
	if perm == "" {
		perm = protocol.PermAsk
	}
	title := strings.TrimSpace(params.Title)
	if title == "" {
		title = "New session"
	}
	now := time.Now().UTC()
	if params.ParentSessionID != "" && params.SideParentSessionID != "" {
		return protocol.Session{}, fmt.Errorf("%w: session cannot have both parent and side parent", ErrInvalidInput)
	}
	sess := protocol.Session{
		ID:                  "sess-" + uuid.NewString()[:8],
		WorkspaceID:         params.WorkspaceID,
		CWD:                 cwd,
		ParentSessionID:     params.ParentSessionID,
		SideParentSessionID: params.SideParentSessionID,
		Provider:            params.Provider,
		Model:               params.Model,
		PermissionMode:      perm,
		Title:               title,
		Status:              protocol.SessionReady,
		CreatedAt:           now,
		UpdatedAt:           now,
	}
	tx, err := s.db.Begin()
	if err != nil {
		return protocol.Session{}, err
	}
	defer tx.Rollback()
	if params.SideParentSessionID != "" {
		var ok int
		if err := tx.QueryRow(`SELECT 1 FROM sessions WHERE id=? AND parent_session_id IS NULL AND side_parent_session_id IS NULL`, params.SideParentSessionID).Scan(&ok); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return protocol.Session{}, ErrNotFound
			}
			return protocol.Session{}, err
		}
	}
	if params.ForkFrom != "" {
		var ok int
		if err := tx.QueryRow(`SELECT 1 FROM sessions WHERE id=? AND workspace_id=?`, params.ForkFrom, workspaceID).Scan(&ok); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return protocol.Session{}, ErrNotFound
			}
			return protocol.Session{}, err
		}
	}
	if _, err := tx.Exec(`
INSERT INTO sessions(id, workspace_id, cwd, parent_session_id, side_parent_session_id, provider, provider_session_id, model, permission_mode, title, status, last_seq, compacted_before_seq, created_at, updated_at)
VALUES (?, ?, ?, NULLIF(?, ''), NULLIF(?, ''), ?, '', ?, ?, ?, ?, 0, 0, ?, ?)`,
		sess.ID, workspaceID, cwd, params.ParentSessionID, params.SideParentSessionID, string(sess.Provider), sess.Model, string(sess.PermissionMode),
		sess.Title, string(sess.Status), now.UnixMilli(), now.UnixMilli(),
	); err != nil {
		return protocol.Session{}, err
	}
	if params.ForkFrom != "" {
		// Freeze completed text at the fork point. Attachments and provider threads belong to the source.
		res, err := tx.Exec(`INSERT INTO items(id,session_id,kind,status,payload,seq_order,created_at,updated_at)
 SELECT lower(hex(randomblob(16))),?,kind,status,json_object('text',json_extract(payload,'$.text')),
 row_number() OVER (ORDER BY seq_order),created_at,updated_at FROM visible_items
 WHERE session_id=? AND status <> 'streaming' AND kind IN (?,?) AND json_type(payload,'$.text')='text'`,
			sess.ID, params.ForkFrom, protocol.ItemUserMessage, protocol.ItemAssistantMessage)
		if err != nil {
			return protocol.Session{}, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			sess.HasMessages = true
		}
	}
	if err := tx.Commit(); err != nil {
		return protocol.Session{}, err
	}
	return sess, nil
}

// DeleteSessionTreeWithCWDs removes a session tree atomically and returns both the deleted
// session IDs and the distinct non-empty working directories previously used by those sessions.
// Active turns and undelivered running subagent tasks block deletion with ErrSessionBusy.
// sessionTree lists the IDs of a session tree: sessionID first, then every
// descendant down either parent link.
func sessionTree(tx *sql.Tx, sessionID string) ([]string, error) {
	rows, err := tx.Query(`
WITH RECURSIVE tree(id) AS (
	SELECT id FROM sessions WHERE id = ?
	UNION
	SELECT s.id FROM sessions s JOIN tree t ON s.parent_session_id = t.id OR s.side_parent_session_id = t.id
)
SELECT id FROM tree WHERE id <> ?`, sessionID, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{sessionID}
	for rows.Next() {
		var cid string
		if err := rows.Scan(&cid); err != nil {
			return nil, err
		}
		ids = append(ids, cid)
	}
	return ids, rows.Err()
}

// sameStringSet reports whether a and b hold the same strings, whatever their order.
func sameStringSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	seen := make(map[string]int, len(a))
	for _, s := range a {
		seen[s]++
	}
	for _, s := range b {
		if seen[s] == 0 {
			return false
		}
		seen[s]--
	}
	return true
}

// SessionTreeCWDs lists the distinct non-empty working directories of a session
// tree without changing anything, for what must happen to them before the tree goes.
func (s *Store) SessionTreeCWDs(sessionID string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	ids, err := sessionTree(tx, sessionID)
	if err != nil {
		return nil, err
	}
	return treeCWDs(tx, ids)
}

// treeCWDs returns the distinct non-empty working directories of the given sessions.
func treeCWDs(tx *sql.Tx, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	placeholders := strings.Repeat("?,", len(ids))
	placeholders = placeholders[:len(placeholders)-1]
	args := make([]any, 0, len(ids))
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := tx.Query(`SELECT cwd FROM sessions WHERE id IN (`+placeholders+`) AND cwd <> ''`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cwds []string
	seen := make(map[string]struct{})
	for rows.Next() {
		var cwd string
		if err := rows.Scan(&cwd); err != nil {
			return nil, err
		}
		if _, ok := seen[cwd]; ok {
			continue
		}
		seen[cwd] = struct{}{}
		cwds = append(cwds, cwd)
	}
	return cwds, rows.Err()
}

func (s *Store) DeleteSessionTreeWithCWDs(sessionID string) ([]string, []string, error) {
	return s.deleteSessionTree(sessionID, nil)
}

// DeleteSessionTreeChecked removes a session tree as DeleteSessionTreeWithCWDs does,
// but only while its working directories still are expect, as SessionTreeCWDs
// listed them: a tree that changed in between is left alone with ErrSessionTreeChanged.
func (s *Store) DeleteSessionTreeChecked(sessionID string, expect []string) ([]string, []string, error) {
	return s.deleteSessionTree(sessionID, expect)
}

func (s *Store) deleteSessionTree(sessionID string, expect []string) ([]string, []string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()

	allIDs, err := sessionTree(tx, sessionID)
	if err != nil {
		return nil, nil, err
	}
	childIDs := allIDs[1:]
	placeholders := strings.Repeat("?,", len(allIDs))
	placeholders = placeholders[:len(placeholders)-1]

	turnArgs := make([]any, 0, len(allIDs)+3)
	for _, id := range allIDs {
		turnArgs = append(turnArgs, id)
	}
	turnArgs = append(turnArgs, string(protocol.TurnAccepted), string(protocol.TurnRunning), string(protocol.TurnAwaitingUser))
	var activeCount int
	if err := tx.QueryRow(
		`SELECT COUNT(*) FROM turns WHERE session_id IN (`+placeholders+`) AND state IN (?, ?, ?)`,
		turnArgs...,
	).Scan(&activeCount); err != nil {
		return nil, nil, err
	}
	if activeCount > 0 {
		return nil, nil, ErrSessionBusy
	}

	subArgs := make([]any, 0, len(allIDs))
	for _, id := range allIDs {
		subArgs = append(subArgs, id)
	}
	var activeSubagents int
	if err := tx.QueryRow(
		`SELECT COUNT(*) FROM subagent_tasks WHERE parent_session_id IN (`+placeholders+`) AND dismissed = 0 AND outcome = ''`,
		subArgs...,
	).Scan(&activeSubagents); err != nil {
		return nil, nil, err
	}
	if activeSubagents > 0 {
		return nil, nil, ErrSessionBusy
	}

	cwds, err := treeCWDs(tx, allIDs)
	if err != nil {
		return nil, nil, err
	}
	if expect != nil && !sameStringSet(cwds, expect) {
		return nil, nil, ErrSessionTreeChanged
	}

	if len(childIDs) > 0 {
		childPlaceholders := strings.Repeat("?,", len(childIDs))
		childPlaceholders = childPlaceholders[:len(childPlaceholders)-1]
		delArgs := make([]any, 0, len(childIDs))
		for _, id := range childIDs {
			delArgs = append(delArgs, id)
		}
		if _, err := tx.Exec(`DELETE FROM sessions WHERE id IN (`+childPlaceholders+`)`, delArgs...); err != nil {
			return nil, nil, err
		}
	}

	res, err := tx.Exec(`DELETE FROM sessions WHERE id = ?`, sessionID)
	if err != nil {
		return nil, nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, nil, ErrNotFound
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	return allIDs, cwds, nil
}

// SessionLocationRef summarizes a persisted session's working directory and activity state for cleanup checks.
type SessionLocationRef struct {
	SessionID   string
	WorkspaceID string
	CWD         string
	Active      bool
	UpdatedAt   time.Time
}

// ListSessionLocationRefs returns all sessions that have a non-empty CWD along with whether
// each session currently has an active turn or undelivered subagent task.
func (s *Store) ListSessionLocationRefs() ([]SessionLocationRef, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rows, err := s.db.Query(`
SELECT s.id, s.workspace_id, s.cwd, s.updated_at,
	EXISTS(SELECT 1 FROM turns t WHERE t.session_id = s.id AND t.state IN (?, ?, ?))
	OR EXISTS(SELECT 1 FROM subagent_tasks st WHERE (st.parent_session_id = s.id OR st.child_session_id = s.id) AND st.dismissed = 0 AND st.outcome = '')
FROM sessions s
WHERE s.cwd <> ''`,
		string(protocol.TurnAccepted), string(protocol.TurnRunning), string(protocol.TurnAwaitingUser),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return scanSessionLocationRefs(rows)
}

// ListSessionLocationRefsByCWDs returns sessions whose CWD matches any of cwds along with
// whether each session currently has an active turn or undelivered subagent task.
// Matching is case-insensitive on macOS and Windows to match host filesystem semantics.
func (s *Store) ListSessionLocationRefsByCWDs(cwds []string) ([]SessionLocationRef, error) {
	caseInsensitive := runtime.GOOS == "darwin" || runtime.GOOS == "windows"
	seen := make(map[string]struct{}, len(cwds))
	unique := make([]string, 0, len(cwds))
	for _, raw := range cwds {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		key := trimmed
		if caseInsensitive {
			key = strings.ToLower(trimmed)
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		unique = append(unique, key)
	}
	if len(unique) == 0 {
		return nil, nil
	}

	args := make([]any, 0, 3+len(unique))
	args = append(args, string(protocol.TurnAccepted), string(protocol.TurnRunning), string(protocol.TurnAwaitingUser))
	placeholders := make([]string, len(unique))
	for i, p := range unique {
		placeholders[i] = "?"
		args = append(args, p)
	}
	whereExpr := "s.cwd IN (" + strings.Join(placeholders, ",") + ")"
	if caseInsensitive {
		whereExpr = "LOWER(s.cwd) IN (" + strings.Join(placeholders, ",") + ")"
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	rows, err := s.db.Query(`
SELECT s.id, s.workspace_id, s.cwd, s.updated_at,
	EXISTS(SELECT 1 FROM turns t WHERE t.session_id = s.id AND t.state IN (?, ?, ?))
	OR EXISTS(SELECT 1 FROM subagent_tasks st WHERE (st.parent_session_id = s.id OR st.child_session_id = s.id) AND st.dismissed = 0 AND st.outcome = '')
FROM sessions s
WHERE `+whereExpr,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return scanSessionLocationRefs(rows)
}

func scanSessionLocationRefs(rows *sql.Rows) ([]SessionLocationRef, error) {
	var refs []SessionLocationRef
	for rows.Next() {
		var r SessionLocationRef
		var updatedMS int64
		var active int
		if err := rows.Scan(&r.SessionID, &r.WorkspaceID, &r.CWD, &updatedMS, &active); err != nil {
			return nil, err
		}
		if r.WorkspaceID == scratchWorkspaceID {
			r.WorkspaceID = ""
		}
		r.UpdatedAt = time.UnixMilli(updatedMS).UTC()
		r.Active = active != 0
		refs = append(refs, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return refs, nil
}

// UpdateSession updates mutable session fields and appends a session.updated event.
type linkList []string

func (l *linkList) Scan(src any) error {
	raw, ok := src.(string)
	if !ok {
		return errors.New("invalid session links")
	}
	return json.Unmarshal([]byte(raw), l)
}

func (s *Store) UpdateSessionValidated(params protocol.SessionUpdateParams, validate func(protocol.Session) error) (protocol.Session, []protocol.SessionEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return protocol.Session{}, nil, err
	}
	defer tx.Rollback()

	sess, err := getSessionTx(tx, params.SessionID)
	if err != nil {
		return protocol.Session{}, nil, err
	}
	if validate != nil {
		if err := validate(sess); err != nil {
			return protocol.Session{}, nil, err
		}
	}
	if change := params.GitHub; change != nil {
		u, err := protocol.GitHubURL(change.URL)
		if err != nil {
			return protocol.Session{}, nil, err
		}
		idx := slices.Index(sess.GitHub, u)
		if change.Remove && idx >= 0 {
			sess.GitHub = slices.Delete(sess.GitHub, idx, idx+1)
		}
		if !change.Remove && idx < 0 {
			if len(sess.GitHub) >= 64 {
				return protocol.Session{}, nil, errors.New("session link limit reached")
			}
			sess.GitHub = append(sess.GitHub, u)
		}
		data, err := json.Marshal(sess.GitHub)
		if err != nil {
			return protocol.Session{}, nil, err
		}
		if _, err = tx.Exec("UPDATE sessions SET github=? WHERE id=?", string(data), sess.ID); err != nil {
			return protocol.Session{}, nil, err
		}
	}
	if params.Title != nil {
		sess.Title = strings.TrimSpace(*params.Title)
	}
	if params.Status != nil {
		sess.Status = *params.Status
	}
	if params.Model != nil {
		if sess.Model != *params.Model {
			sess.Usage = protocol.ContextUsage{}
		}
		sess.Model = *params.Model
	}
	if params.PermissionMode != nil {
		if !(*params.PermissionMode).Valid() {
			return protocol.Session{}, nil, fmt.Errorf("invalid permission mode: %q", *params.PermissionMode)
		}
		if err := checkChildPermission(sess, *params.PermissionMode); err != nil {
			return protocol.Session{}, nil, err
		}
		sess.PermissionMode = *params.PermissionMode
	}
	if params.ReasoningEffort != nil {
		if len(*params.ReasoningEffort) > protocol.MaxReasoningEffortLen {
			return protocol.Session{}, nil, fmt.Errorf("%w: reasoning effort exceeds %d characters", ErrInvalidInput, protocol.MaxReasoningEffortLen)
		}
		sess.ReasoningEffort = *params.ReasoningEffort
	}
	now := time.Now().UTC()
	// Title, links and composer selections describe the conversation without advancing it,
	// so they keep the session's place in the directory; only a status change touches it.
	metadataOnly := params.Status == nil
	if !metadataOnly {
		sess.UpdatedAt = now
	}

	ctxDetail, cacheTokens, cacheTouchedMS := marshalContextUsageColumns(sess.Usage)
	if _, err := tx.Exec(
		`UPDATE sessions SET title = ?, status = ?, model = ?, permission_mode = ?, reasoning_effort = ?, updated_at = ?, context_tokens = ?, context_window = ?, context_detail = ?, cache_tokens = ?, cache_touched_at = ? WHERE id = ?`,
		sess.Title, string(sess.Status), sess.Model, string(sess.PermissionMode), sess.ReasoningEffort, sess.UpdatedAt.UnixMilli(), sess.Usage.Tokens, sess.Usage.Window, ctxDetail, cacheTokens, cacheTouchedMS, sess.ID,
	); err != nil {
		return protocol.Session{}, nil, err
	}
	payload, _ := json.Marshal(sess)
	ev, err := appendEventWithTouchTx(tx, sess.ID, "", "", protocol.EventSessionUpdated, payload, now, !metadataOnly)
	if err != nil {
		return protocol.Session{}, nil, err
	}
	sess.LastSeq = ev.Seq
	events := []protocol.SessionEvent{ev}
	if params.Title != nil && sess.ParentSessionID != "" {
		parentEvents, err := syncSubagentTitleTx(tx, sess, now)
		if err != nil {
			return protocol.Session{}, nil, err
		}
		events = append(events, parentEvents...)
	}
	if err := tx.Commit(); err != nil {
		return protocol.Session{}, nil, err
	}
	return sess, events, nil
}

// ProviderThread reads the resume reference and the transcript position already seen by it.
func (s *Store) ProviderThread(sessionID string, provider protocol.Provider) (nativeID string, seenOrder int64, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	err = s.db.QueryRow(`SELECT native_id, seen_order FROM provider_threads WHERE session_id = ? AND provider = ?`,
		sessionID, provider).Scan(&nativeID, &seenOrder)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return nativeID, seenOrder, err
}

// RecordProviderThread binds the adapter's native thread to its provider.
// Starting fresh resets its checkpoint even if the adapter has not supplied an ID yet.
func (s *Store) RecordProviderThread(sessionID string, provider protocol.Provider, nativeID string, fresh bool) error {
	return s.recordThread(sessionID, provider, nativeID, fresh, 0)
}
func (s *Store) RecordCutThread(sessionID string, provider protocol.Provider, nativeID string, seen int64) error {
	return s.recordThread(sessionID, provider, nativeID, true, seen)
}
func (s *Store) recordThread(sessionID string, provider protocol.Provider, nativeID string, fresh bool, seen int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`
INSERT INTO provider_threads(session_id, provider, native_id,seen_order,seen_delegations) VALUES (?, ?, ?,?,?)
ON CONFLICT(session_id, provider) DO UPDATE SET native_id = excluded.native_id,
	seen_order = CASE WHEN ? OR provider_threads.native_id <> excluded.native_id THEN excluded.seen_order ELSE provider_threads.seen_order END,
	seen_delegations = CASE WHEN ? OR provider_threads.native_id <> excluded.native_id THEN excluded.seen_delegations ELSE provider_threads.seen_delegations END`,
		sessionID, provider, nativeID, seen, seen, fresh, fresh); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE sessions SET provider_session_id = ? WHERE id = ? AND provider = ?`,
		nativeID, sessionID, provider); err != nil {
		return err
	}
	return tx.Commit()
}

// HandoffItems returns recent visible history in reverse order, excluding the prompt
// being sent. Reasoning, approvals, raw commands and tool output stay in the journal.
func (s *Store) HandoffItems(sessionID, turnID string, after int64, limit int) ([]protocol.Item, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`
SELECT id, kind, CASE WHEN kind = ? THEN json_object(
	'name', json_extract(payload, '$.name'),
	'status', json_extract(payload, '$.status'),
	'file_path', substr(json_extract(payload, '$.file_path'), 1, 512))
	ELSE json_object('text', substr(body,1,CASE WHEN length(body)>4096 THEN 3584 ELSE 4096 END), 'tail', CASE WHEN length(body)>4096 THEN substr(body,-512) END,
	'attachments', json_extract(payload, '$.attachments')) END
FROM (SELECT id,kind,payload,seq_order, COALESCE(json_extract(payload, '$.text'), json_extract(payload, '$.delegation_result')) AS body FROM visible_items
WHERE session_id = ? AND (? = '' OR turn_id <> ?)
  AND json_valid(payload) AND status <> 'streaming'
  AND ((kind IN (?, ?, ?) AND seq_order > ?) OR
       (kind = ? AND CASE WHEN json_valid(payload) THEN json_type(payload, '$.delegation_result') = 'text' END AND
        (? = '' OR (seq_order <= (SELECT context_before_order FROM turns WHERE id = ?) AND
         seq_order > COALESCE((SELECT pt.seen_delegations FROM turns t
           JOIN provider_threads pt ON pt.session_id = t.session_id AND pt.provider = t.provider
           WHERE t.id = ?), 0)))))
 ) ORDER BY seq_order DESC LIMIT ?`, protocol.ItemToolCall, sessionID, turnID, turnID,
		protocol.ItemUserMessage, protocol.ItemAssistantMessage, protocol.ItemToolCall, after, protocol.ItemStatusNotice,
		turnID, turnID, turnID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []protocol.Item
	for rows.Next() {
		var item protocol.Item
		var payload string
		if err := rows.Scan(&item.ID, &item.Kind, &payload); err != nil {
			return nil, err
		}
		item.SessionID = sessionID
		item.Payload = json.RawMessage(payload)
		items = append(items, item)
	}
	return items, rows.Err()
}

// EarlierRequests samples the user's goals when a burst of activity fills the recent window.
func (s *Store) EarlierRequests(sessionID, beforeID string, after int64) ([]protocol.Item, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT id,json_object('text',substr(json_extract(payload,'$.text'),1,240),'excerpt',length(json_extract(payload,'$.text'))>240)
 FROM visible_items WHERE session_id=? AND kind=? AND seq_order>? AND seq_order<(SELECT seq_order FROM visible_items WHERE id=?)
 AND status <> 'streaming' AND json_valid(payload) ORDER BY seq_order DESC LIMIT 4`, sessionID, protocol.ItemUserMessage, after, beforeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []protocol.Item
	for rows.Next() {
		it := protocol.Item{SessionID: sessionID, Kind: protocol.ItemUserMessage}
		var payload string
		if err := rows.Scan(&it.ID, &payload); err != nil {
			return nil, err
		}
		it.Payload = json.RawMessage(payload)
		out = append(out, it)
	}
	return out, rows.Err()
}

// GetSession returns the session metadata including any currently active turn summary.
func (s *Store) GetSession(sessionID string) (protocol.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return protocol.Session{}, err
	}
	defer tx.Rollback()
	return getSessionTx(tx, sessionID)
}

// ListSessionsByParams returns paginated sessions filtered by workspaceID or on-demand by SideParentSessionID.
func (s *Store) ListSessionsByParams(params protocol.SessionListParams) ([]protocol.Session, error) {
	if params.WorkspaceID == scratchWorkspaceID {
		return nil, ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	limit := params.Limit
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	offset := params.Offset
	if offset < 0 {
		offset = 0
	}

	const selectPrefix = `
SELECT
	s.id, s.workspace_id, s.cwd, COALESCE(s.parent_session_id, ''), COALESCE(s.side_parent_session_id, ''), s.provider, s.provider_session_id,
	s.model, s.permission_mode, s.reasoning_effort, s.title, s.status, s.last_seq, s.created_at, s.updated_at, s.context_tokens, s.context_window, s.context_detail, s.cache_tokens, s.cache_touched_at, s.github,
	COALESCE(t.id, ''),
	COALESCE(t.state, ''),
	EXISTS (SELECT 1 FROM subagent_tasks d WHERE d.parent_session_id = s.id AND d.dismissed = 0 AND d.delivered_turn_id IS NULL),
	EXISTS (SELECT 1 FROM visible_items vi WHERE vi.session_id = s.id AND vi.kind IN ('user_message', 'assistant_message'))
FROM sessions s
LEFT JOIN turns t ON t.id = (
	SELECT t2.id FROM turns t2
	WHERE t2.session_id = s.id AND t2.state IN (?, ?, ?)
	ORDER BY +t2.created_at DESC
	LIMIT 1
)`

	activeArgs := []any{
		string(protocol.TurnAccepted),
		string(protocol.TurnRunning),
		string(protocol.TurnAwaitingUser),
	}

	var (
		rows *sql.Rows
		err  error
	)
	switch {
	case params.SideParentSessionID != "":
		args := append(activeArgs, params.SideParentSessionID, params.SideParentSessionID, limit, offset)
		rows, err = s.db.Query(selectPrefix+` WHERE (s.side_parent_session_id = ? OR s.parent_session_id = ?) ORDER BY s.updated_at DESC, s.id DESC LIMIT ? OFFSET ?`, args...)
	case params.WorkspaceID != "":
		args := append(activeArgs, params.WorkspaceID, limit, offset)
		rows, err = s.db.Query(selectPrefix+` WHERE s.workspace_id = ? AND s.side_parent_session_id IS NULL ORDER BY s.updated_at DESC LIMIT ? OFFSET ?`, args...)
	default:
		args := append(activeArgs, limit, offset)
		rows, err = s.db.Query(selectPrefix+` WHERE s.side_parent_session_id IS NULL ORDER BY s.updated_at DESC LIMIT ? OFFSET ?`, args...)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]protocol.Session, 0)
	for rows.Next() {
		sess, err := scanSessionRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sess)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func getSessionTx(tx *sql.Tx, sessionID string) (protocol.Session, error) {
	var sess protocol.Session
	var createdMS, updatedMS int64
	var ctxDetail string
	var cacheTokens, cacheTouchedMS sql.NullInt64
	err := tx.QueryRow(`
SELECT id, workspace_id, cwd, COALESCE(parent_session_id, ''), COALESCE(side_parent_session_id, ''), provider, provider_session_id, model, permission_mode, reasoning_effort, title, status, last_seq, created_at, updated_at, context_tokens, context_window, context_detail, cache_tokens, cache_touched_at, github,
	EXISTS (SELECT 1 FROM visible_items vi WHERE vi.session_id = sessions.id AND vi.kind IN ('user_message', 'assistant_message'))
FROM sessions WHERE id = ?`, sessionID,
	).Scan(
		&sess.ID, &sess.WorkspaceID, &sess.CWD, &sess.ParentSessionID, &sess.SideParentSessionID, &sess.Provider, &sess.ProviderSessionID,
		&sess.Model, &sess.PermissionMode, &sess.ReasoningEffort, &sess.Title, &sess.Status,
		&sess.LastSeq, &createdMS, &updatedMS, &sess.Usage.Tokens, &sess.Usage.Window, &ctxDetail, &cacheTokens, &cacheTouchedMS, (*linkList)(&sess.GitHub),
		&sess.HasMessages,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return protocol.Session{}, ErrNotFound
	}
	if err != nil {
		return protocol.Session{}, err
	}
	applyContextUsageColumns(&sess.Usage, ctxDetail, cacheTokens, cacheTouchedMS)
	if sess.WorkspaceID == scratchWorkspaceID {
		sess.WorkspaceID = ""
	}
	sess.CreatedAt = time.UnixMilli(createdMS).UTC()
	sess.UpdatedAt = time.UnixMilli(updatedMS).UTC()

	var tid, tstate string
	err = tx.QueryRow(`
SELECT id, state FROM turns
WHERE session_id = ? AND state IN (?, ?, ?)
ORDER BY +created_at DESC LIMIT 1`,
		sess.ID,
		string(protocol.TurnAccepted),
		string(protocol.TurnRunning),
		string(protocol.TurnAwaitingUser),
	).Scan(&tid, &tstate)
	if err == nil {
		sess.ActiveTurnID = tid
		sess.ActiveTurnState = protocol.TurnState(tstate)
	} else if errors.Is(err, sql.ErrNoRows) {
		sess.WaitingForSubagents, err = waitingForSubagents(tx, sessionID)
	}
	return sess, err
}

func checkChildPermission(sess protocol.Session, mode protocol.PermissionMode) error {
	if sess.ParentSessionID != "" && !sess.PermissionMode.AllowsChild(mode) {
		return ErrDelegationPermission
	}
	return nil
}

func scanSessionRow(rows *sql.Rows) (protocol.Session, error) {
	var sess protocol.Session
	var createdMS, updatedMS int64
	var ctxDetail string
	var cacheTokens, cacheTouchedMS sql.NullInt64
	var activeTurnID, activeTurnState string
	var waiting bool
	if err := rows.Scan(
		&sess.ID, &sess.WorkspaceID, &sess.CWD, &sess.ParentSessionID, &sess.SideParentSessionID, &sess.Provider, &sess.ProviderSessionID,
		&sess.Model, &sess.PermissionMode, &sess.ReasoningEffort, &sess.Title, &sess.Status,
		&sess.LastSeq, &createdMS, &updatedMS, &sess.Usage.Tokens, &sess.Usage.Window, &ctxDetail, &cacheTokens, &cacheTouchedMS, (*linkList)(&sess.GitHub),
		&activeTurnID, &activeTurnState, &waiting, &sess.HasMessages,
	); err != nil {
		return protocol.Session{}, err
	}
	applyContextUsageColumns(&sess.Usage, ctxDetail, cacheTokens, cacheTouchedMS)
	if sess.WorkspaceID == scratchWorkspaceID {
		sess.WorkspaceID = ""
	}
	sess.CreatedAt = time.UnixMilli(createdMS).UTC()
	sess.UpdatedAt = time.UnixMilli(updatedMS).UTC()
	if activeTurnID != "" {
		sess.ActiveTurnID = activeTurnID
		sess.ActiveTurnState = protocol.TurnState(activeTurnState)
	} else {
		sess.WaitingForSubagents = waiting
	}
	return sess, nil
}

type persistedContextDetail struct {
	LastCall    *protocol.TokenBreakdown      `json:"last_call,omitempty"`
	Definitions *protocol.DefinitionsEstimate `json:"definitions,omitempty"`
}

func marshalContextUsageColumns(u protocol.ContextUsage) (detail string, cacheTokens any, cacheTouchedMS any) {
	if u.LastCall != nil || u.Definitions != nil {
		if raw, err := json.Marshal(persistedContextDetail{
			LastCall:    u.LastCall,
			Definitions: u.Definitions,
		}); err == nil {
			detail = string(raw)
		}
	}
	if u.CacheTokens != nil {
		cacheTokens = *u.CacheTokens
	}
	if u.CacheTouchedAt != nil && !u.CacheTouchedAt.IsZero() {
		cacheTouchedMS = u.CacheTouchedAt.UTC().UnixMilli()
	}
	return detail, cacheTokens, cacheTouchedMS
}

func applyContextUsageColumns(u *protocol.ContextUsage, detail string, cacheTokens, cacheTouchedMS sql.NullInt64) {
	if detail != "" {
		var d persistedContextDetail
		if json.Unmarshal([]byte(detail), &d) == nil {
			u.LastCall = d.LastCall
			u.Definitions = d.Definitions
		}
	}
	if cacheTokens.Valid {
		v := cacheTokens.Int64
		u.CacheTokens = &v
	}
	if cacheTouchedMS.Valid {
		ts := time.UnixMilli(cacheTouchedMS.Int64).UTC()
		u.CacheTouchedAt = &ts
	}
}
