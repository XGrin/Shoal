package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/XGrin/Shoal/internal/protocol"
)

// SessionSummary combines a persisted Session with its workspace metadata and item counts.
type SessionSummary struct {
	Session       protocol.Session
	WorkspaceName string
	WorkspacePath string
	ItemCount     int
	MessageCount  int
}

// SessionQuery filters and paginates sessions for Agent inspection tools.
type SessionQuery struct {
	WorkspaceID      string
	Project          string
	State            string // "", "idle", "running", "awaiting_user", "waiting_subagents"
	IncludeSubagents bool
	Limit            int
	Offset           int
}

// SessionReadQuery configures on-demand paginated reads of a session's timeline.
type SessionReadQuery struct {
	SessionID      string
	View           string // "messages" (default) or "activity"
	ItemID         string
	AfterPosition  *int
	BeforePosition *int
	Tail           bool
	Limit          int
}

// PositionedItem pairs a persisted Item with its canonical 0-based timeline position.
type PositionedItem struct {
	Position int
	Item     protocol.Item
}

// SessionReadPage holds a single consistent read of a session timeline.
type SessionReadPage struct {
	Summary       SessionSummary
	TotalItems    int
	ViewItems     int
	Items         []PositionedItem
	HasMore       bool
	HasMoreBefore bool
}

// SessionSearchQuery configures cross-session search over metadata and decoded message text.
type SessionSearchQuery struct {
	Query             string
	WorkspaceID       string
	Project           string
	IncludeSubagents  bool
	Limit             int
	MatchesPerSession int
}

// SessionSearchMatch identifies one matched message within a session.
type SessionSearchMatch struct {
	ItemID    string
	Position  int
	Kind      protocol.ItemKind
	Text      string
	CreatedAt time.Time
}

// SessionSearchHit aggregates metadata and message matches for a single session.
type SessionSearchHit struct {
	Summary       SessionSummary
	MatchedFields []string
	Matches       []SessionSearchMatch
}

// SessionStateLabel returns the normalized state label exposed to Agent tools.
func SessionStateLabel(sess protocol.Session) string {
	switch sess.ActiveTurnState {
	case protocol.TurnAccepted, protocol.TurnRunning:
		return "running"
	case protocol.TurnAwaitingUser:
		return "awaiting_user"
	}
	if sess.WaitingForSubagents {
		return "waiting_subagents"
	}
	return "idle"
}

// messageKinds lists the item kinds the session tools count, page, and search as messages:
// the user's prompts and mid-turn steering messages, and the assistant's replies.
const messageKinds = `'user_message', 'steer_message', 'assistant_message'`

// requestKinds lists the item kinds that carry what the user asked for: a prompt, and a
// steering message sent mid-turn.
const requestKinds = `'user_message', 'steer_message'`

const sessionSummarySelect = `
SELECT
	s.id, s.workspace_id, s.cwd, COALESCE(s.parent_session_id, ''), COALESCE(s.side_parent_session_id, ''), s.provider, s.provider_session_id,
	s.model, s.permission_mode, s.title, s.status, s.last_seq, s.created_at, s.updated_at,
	COALESCE((SELECT t.id FROM turns t WHERE t.session_id = s.id AND t.state IN (?, ?, ?) ORDER BY t.created_at DESC LIMIT 1), ''),
	COALESCE((SELECT t.state FROM turns t WHERE t.session_id = s.id AND t.state IN (?, ?, ?) ORDER BY t.created_at DESC LIMIT 1), ''),
	EXISTS (SELECT 1 FROM subagent_tasks d WHERE d.parent_session_id = s.id AND d.dismissed = 0 AND d.delivered_turn_id IS NULL),
	COALESCE(CASE WHEN w.id = ? THEN '' ELSE w.name END, ''),
	COALESCE(CASE WHEN w.id = ? THEN '' ELSE w.root_path END, ''),
	(SELECT COUNT(*) FROM items i WHERE i.session_id = s.id),
	(SELECT COUNT(*) FROM items i WHERE i.session_id = s.id AND i.kind IN (` + messageKinds + `))
FROM sessions s
LEFT JOIN workspaces w ON w.id = s.workspace_id`

func sessionSummaryArgs() []any {
	return []any{
		string(protocol.TurnAccepted),
		string(protocol.TurnRunning),
		string(protocol.TurnAwaitingUser),
		string(protocol.TurnAccepted),
		string(protocol.TurnRunning),
		string(protocol.TurnAwaitingUser),
		scratchWorkspaceID,
		scratchWorkspaceID,
	}
}

func scanSessionSummaryRow(scanner interface{ Scan(...any) error }) (SessionSummary, error) {
	var out SessionSummary
	var createdMS, updatedMS int64
	var activeTurnID, activeTurnState string
	var waiting bool
	if err := scanner.Scan(
		&out.Session.ID, &out.Session.WorkspaceID, &out.Session.CWD, &out.Session.ParentSessionID, &out.Session.SideParentSessionID,
		&out.Session.Provider, &out.Session.ProviderSessionID, &out.Session.Model, &out.Session.PermissionMode,
		&out.Session.Title, &out.Session.Status, &out.Session.LastSeq, &createdMS, &updatedMS,
		&activeTurnID, &activeTurnState, &waiting,
		&out.WorkspaceName, &out.WorkspacePath, &out.ItemCount, &out.MessageCount,
	); err != nil {
		return SessionSummary{}, err
	}
	if out.Session.WorkspaceID == scratchWorkspaceID {
		out.Session.WorkspaceID = ""
	}
	out.Session.CreatedAt = time.UnixMilli(createdMS).UTC()
	out.Session.UpdatedAt = time.UnixMilli(updatedMS).UTC()
	if activeTurnID != "" {
		out.Session.ActiveTurnID = activeTurnID
		out.Session.ActiveTurnState = protocol.TurnState(activeTurnState)
	} else {
		out.Session.WaitingForSubagents = waiting
	}
	return out, nil
}

func getSessionSummaryTx(tx *sql.Tx, sessionID string) (SessionSummary, error) {
	args := append(sessionSummaryArgs(), sessionID)
	row := tx.QueryRow(sessionSummarySelect+` WHERE s.id = ?`, args...)
	summary, err := scanSessionSummaryRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return SessionSummary{}, ErrNotFound
	}
	return summary, err
}

// GetSessionSummary returns a session with its workspace name/path and item counts.
func (s *Store) GetSessionSummary(sessionID string) (SessionSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return SessionSummary{}, err
	}
	defer tx.Rollback()
	return getSessionSummaryTx(tx, sessionID)
}

// QuerySessions lists sessions ordered by updated_at DESC with optional filters and pagination.
func (s *Store) QuerySessions(q SessionQuery) ([]SessionSummary, int, error) {
	if q.WorkspaceID == scratchWorkspaceID {
		return nil, 0, ErrNotFound
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	offset := max(0, q.Offset)
	projectNeedle := strings.ToLower(strings.TrimSpace(q.Project))
	stateFilter := strings.ToLower(strings.TrimSpace(q.State))

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()

	all, err := listSessionSummariesTx(tx, q.WorkspaceID, q.IncludeSubagents)
	if err != nil {
		return nil, 0, err
	}

	filtered := make([]SessionSummary, 0, len(all))
	for _, sum := range all {
		if projectNeedle != "" && !matchesProject(sum, projectNeedle) {
			continue
		}
		if stateFilter != "" && SessionStateLabel(sum.Session) != stateFilter {
			continue
		}
		filtered = append(filtered, sum)
	}

	total := len(filtered)
	if offset >= total {
		return []SessionSummary{}, total, nil
	}
	end := min(offset+limit, total)
	return filtered[offset:end], total, nil
}

func listSessionSummariesTx(tx *sql.Tx, workspaceID string, includeSubagents bool) ([]SessionSummary, error) {
	args := sessionSummaryArgs()
	var conds []string
	if workspaceID != "" {
		conds = append(conds, `s.workspace_id = ?`)
		args = append(args, workspaceID)
	}
	if !includeSubagents {
		conds = append(conds, `COALESCE(s.parent_session_id, '') = ''`)
	}
	query := sessionSummarySelect
	if len(conds) > 0 {
		query += ` WHERE ` + strings.Join(conds, ` AND `)
	}
	query += ` ORDER BY s.updated_at DESC, s.id ASC`

	rows, err := tx.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]SessionSummary, 0)
	for rows.Next() {
		sum, err := scanSessionSummaryRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sum)
	}
	return out, rows.Err()
}

func matchesProject(sum SessionSummary, needle string) bool {
	return strings.Contains(strings.ToLower(sum.WorkspaceName), needle) ||
		strings.Contains(strings.ToLower(sum.WorkspacePath), needle) ||
		strings.Contains(strings.ToLower(sum.Session.CWD), needle)
}

// ReadSessionItems returns a paginated slice of a session's timeline with canonical 0-based positions.
func (s *Store) ReadSessionItems(q SessionReadQuery) (SessionReadPage, error) {
	view := strings.ToLower(strings.TrimSpace(q.View))
	if view == "" {
		view = "messages"
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return SessionReadPage{}, err
	}
	defer tx.Rollback()

	summary, err := getSessionSummaryTx(tx, q.SessionID)
	if err != nil {
		return SessionReadPage{}, err
	}

	page := SessionReadPage{
		Summary:    summary,
		TotalItems: summary.ItemCount,
		ViewItems:  summary.MessageCount,
	}
	if view == "activity" {
		page.ViewItems = summary.ItemCount
	}

	const timelineCTE = `
WITH timeline AS (
	SELECT
		ROW_NUMBER() OVER (ORDER BY seq_order ASC, id ASC) - 1 AS pos,
		id, session_id, turn_id, kind, status, payload, created_at, updated_at
	FROM items
	WHERE session_id = ?
)`

	if itemID := strings.TrimSpace(q.ItemID); itemID != "" {
		row := tx.QueryRow(timelineCTE+`
SELECT pos, id, session_id, turn_id, kind, status, payload, created_at, updated_at
FROM timeline WHERE id = ?`, q.SessionID, itemID)
		pi, err := scanPositionedItem(row)
		if errors.Is(err, sql.ErrNoRows) {
			return SessionReadPage{}, ErrNotFound
		}
		if err != nil {
			return SessionReadPage{}, err
		}
		page.Items = []PositionedItem{pi}
		return page, nil
	}

	viewFilter := ""
	if view == "messages" {
		viewFilter = `kind IN (` + messageKinds + `)`
	}

	backward := q.Tail || q.BeforePosition != nil
	var (
		sqlStr string
		args   []any
	)
	args = append(args, q.SessionID)
	var where []string
	if viewFilter != "" {
		where = append(where, viewFilter)
	}
	if backward {
		if q.BeforePosition != nil {
			where = append(where, `pos < ?`)
			args = append(args, *q.BeforePosition)
		}
		sqlStr = timelineCTE + ` SELECT pos, id, session_id, turn_id, kind, status, payload, created_at, updated_at FROM timeline`
		if len(where) > 0 {
			sqlStr += ` WHERE ` + strings.Join(where, ` AND `)
		}
		sqlStr += ` ORDER BY pos DESC LIMIT ?`
		args = append(args, limit+1)
	} else {
		after := -1
		if q.AfterPosition != nil {
			after = *q.AfterPosition
		}
		where = append(where, `pos > ?`)
		args = append(args, after)
		sqlStr = timelineCTE + ` SELECT pos, id, session_id, turn_id, kind, status, payload, created_at, updated_at FROM timeline WHERE ` +
			strings.Join(where, ` AND `) + ` ORDER BY pos ASC LIMIT ?`
		args = append(args, limit+1)
	}

	rows, err := tx.Query(sqlStr, args...)
	if err != nil {
		return SessionReadPage{}, err
	}
	defer rows.Close()

	list := make([]PositionedItem, 0, limit+1)
	for rows.Next() {
		pi, err := scanPositionedItem(rows)
		if err != nil {
			return SessionReadPage{}, err
		}
		list = append(list, pi)
	}
	if err := rows.Err(); err != nil {
		return SessionReadPage{}, err
	}

	if backward {
		if len(list) > limit {
			page.HasMoreBefore = true
			list = list[:limit]
		}
		slices.Reverse(list)
		if len(list) > 0 {
			hasAfter, err := hasMatchingItemTx(tx, q.SessionID, viewFilter, list[len(list)-1].Position, true)
			if err != nil {
				return SessionReadPage{}, err
			}
			page.HasMore = hasAfter
		}
	} else {
		if len(list) > limit {
			page.HasMore = true
			list = list[:limit]
		}
		if len(list) > 0 {
			hasBefore, err := hasMatchingItemTx(tx, q.SessionID, viewFilter, list[0].Position, false)
			if err != nil {
				return SessionReadPage{}, err
			}
			page.HasMoreBefore = hasBefore
		}
	}
	page.Items = list
	return page, nil
}

func hasMatchingItemTx(tx *sql.Tx, sessionID, viewFilter string, pos int, after bool) (bool, error) {
	op := `<`
	if after {
		op = `>`
	}
	query := `
WITH timeline AS (
	SELECT ROW_NUMBER() OVER (ORDER BY seq_order ASC, id ASC) - 1 AS pos, kind
	FROM items WHERE session_id = ?
)
SELECT EXISTS(SELECT 1 FROM timeline WHERE pos ` + op + ` ?`
	if viewFilter != "" {
		query += ` AND ` + viewFilter
	}
	query += `)`
	var exists bool
	err := tx.QueryRow(query, sessionID, pos).Scan(&exists)
	return exists, err
}

func scanPositionedItem(scanner interface{ Scan(...any) error }) (PositionedItem, error) {
	var (
		pi                   PositionedItem
		payload              string
		createdMS, updatedMS int64
	)
	if err := scanner.Scan(
		&pi.Position,
		&pi.Item.ID, &pi.Item.SessionID, &pi.Item.TurnID, &pi.Item.Kind, &pi.Item.Status,
		&payload, &createdMS, &updatedMS,
	); err != nil {
		return PositionedItem{}, err
	}
	pi.Item.Payload = json.RawMessage(payload)
	pi.Item.CreatedAt = time.UnixMilli(createdMS).UTC()
	pi.Item.UpdatedAt = time.UnixMilli(updatedMS).UTC()
	return pi, nil
}

// SearchSessions searches titles, workspace metadata, and decoded user/assistant messages across sessions.
// Stops scanning as soon as limit+1 matching sessions are found to avoid holding the SQLite lock across full archives.
func (s *Store) SearchSessions(q SessionSearchQuery) ([]SessionSearchHit, bool, error) {
	if q.WorkspaceID == scratchWorkspaceID {
		return nil, false, ErrNotFound
	}
	terms := searchTerms(q.Query)
	if len(terms) == 0 {
		return []SessionSearchHit{}, false, nil
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	matchesPerSession := q.MatchesPerSession
	if matchesPerSession <= 0 {
		matchesPerSession = 3
	}
	if matchesPerSession > 10 {
		matchesPerSession = 10
	}
	projectNeedle := strings.ToLower(strings.TrimSpace(q.Project))

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()

	candidates, err := listSessionSummariesTx(tx, q.WorkspaceID, q.IncludeSubagents)
	if err != nil {
		return nil, false, err
	}

	hits := make([]SessionSearchHit, 0, min(limit, len(candidates)))
	hasMore := false

	for _, sum := range candidates {
		if projectNeedle != "" && !matchesProject(sum, projectNeedle) {
			continue
		}

		var fields []string
		if containsAllTerms(sum.Session.Title, terms) {
			fields = append(fields, "title")
		}
		if containsAllTerms(sum.WorkspaceName+" "+sum.WorkspacePath+" "+sum.Session.CWD, terms) {
			fields = append(fields, "workspace")
		}

		// Once limit hits are already collected, we only need to check if at least one more session matches.
		if len(hits) >= limit {
			if len(fields) > 0 {
				hasMore = true
				break
			}
			matches, err := searchSessionMessagesTx(tx, sum.Session.ID, terms, 1)
			if err != nil {
				return nil, false, err
			}
			if len(matches) > 0 {
				hasMore = true
				break
			}
			continue
		}

		matches, err := searchSessionMessagesTx(tx, sum.Session.ID, terms, matchesPerSession)
		if err != nil {
			return nil, false, err
		}
		if len(matches) > 0 {
			fields = append(fields, "messages")
		}
		if len(fields) == 0 {
			continue
		}

		hits = append(hits, SessionSearchHit{
			Summary:       sum,
			MatchedFields: fields,
			Matches:       matches,
		})
	}

	return hits, hasMore, nil
}

func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func searchSessionMessagesTx(tx *sql.Tx, sessionID string, terms []string, limit int) ([]SessionSearchMatch, error) {
	// SQLite LOWER() folds ASCII reliably; pre-filter pure-ASCII terms in SQL to avoid decoding
	// unrelated JSON payloads, then verify full Unicode case-insensitive matches on decoded text in Go.
	const maxMessagesScannedPerSession = 2000
	var where strings.Builder
	where.WriteString(`kind IN (` + messageKinds + `)`)
	args := []any{sessionID}
	for _, t := range terms {
		if isASCII(t) {
			where.WriteString(` AND INSTR(LOWER(payload), ?) > 0`)
			args = append(args, t)
		}
	}
	args = append(args, maxMessagesScannedPerSession)

	// Scan in reverse chronological order so the most recent matching messages are returned first,
	// then reverse back into chronological order for natural reading.
	rows, err := tx.Query(`
WITH timeline AS (
	SELECT
		ROW_NUMBER() OVER (ORDER BY seq_order ASC, id ASC) - 1 AS pos,
		id, kind, payload, created_at
	FROM items
	WHERE session_id = ?
)
SELECT pos, id, kind, payload, created_at
FROM timeline
WHERE `+where.String()+`
ORDER BY pos DESC
LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	matches := make([]SessionSearchMatch, 0, limit)
	for rows.Next() {
		var (
			pos       int
			id        string
			kind      protocol.ItemKind
			payload   string
			createdMS int64
		)
		if err := rows.Scan(&pos, &id, &kind, &payload, &createdMS); err != nil {
			return nil, err
		}
		var msg protocol.MessagePayload
		if json.Unmarshal([]byte(payload), &msg) != nil {
			continue
		}
		// Attachment names are message data too, so a message that only sent files stays findable.
		shown := strings.TrimSpace(msg.Text + "\n" + strings.Join(msg.Attachments, "\n"))
		if !containsAllTerms(shown, terms) {
			continue
		}
		matches = append(matches, SessionSearchMatch{
			ItemID:    id,
			Position:  pos,
			Kind:      kind,
			Text:      shown,
			CreatedAt: time.UnixMilli(createdMS).UTC(),
		})
		if len(matches) >= limit {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.Reverse(matches)
	return matches, nil
}

func searchTerms(query string) []string {
	raw := strings.FieldsFunc(strings.ToLower(strings.TrimSpace(query)), unicode.IsSpace)
	if len(raw) == 0 {
		return nil
	}
	terms := make([]string, 0, len(raw))
	for _, t := range raw {
		if t != "" && !slices.Contains(terms, t) {
			terms = append(terms, t)
		}
	}
	return terms
}

func containsAllTerms(text string, terms []string) bool {
	if len(terms) == 0 || text == "" {
		return false
	}
	lower := strings.ToLower(text)
	for _, t := range terms {
		if !strings.Contains(lower, t) {
			return false
		}
	}
	return true
}
