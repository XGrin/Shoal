package storage

import (
	"cmp"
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

const (
	topLevelParentCond = `(s.parent_session_id IS NULL OR s.parent_session_id = '')`
	waitingSubagentSQL = `EXISTS (SELECT 1 FROM subagent_tasks d WHERE d.parent_session_id = s.id AND d.dismissed = 0 AND d.delivered_turn_id IS NULL)`
	activeTurnJoin     = `LEFT JOIN turns at ON at.id = (
	SELECT t.id FROM turns t
	WHERE t.session_id = s.id AND t.state IN (?, ?, ?)
	ORDER BY t.created_at DESC
	LIMIT 1
)`
)

const sessionSummarySelect = `
SELECT
	s.id, s.workspace_id, s.cwd, COALESCE(s.parent_session_id, ''), COALESCE(s.side_parent_session_id, ''), s.provider, s.provider_session_id,
	s.model, s.permission_mode, s.title, s.status, s.last_seq, s.created_at, s.updated_at,
	COALESCE(at.id, ''),
	COALESCE(at.state, ''),
	` + waitingSubagentSQL + `,
	COALESCE(CASE WHEN w.id = ? THEN '' ELSE w.name END, ''),
	COALESCE(CASE WHEN w.id = ? THEN '' ELSE w.root_path END, ''),
	(SELECT COUNT(*) FROM visible_items i WHERE i.session_id = s.id),
	(SELECT COUNT(*) FROM visible_items i WHERE i.session_id = s.id AND i.kind IN ('user_message', 'assistant_message'))
FROM sessions s
LEFT JOIN workspaces w ON w.id = s.workspace_id
` + activeTurnJoin

func activeTurnArgs() []any {
	return []any{
		string(protocol.TurnAccepted),
		string(protocol.TurnRunning),
		string(protocol.TurnAwaitingUser),
	}
}

func sessionSummaryArgs() []any {
	return []any{
		scratchWorkspaceID,
		scratchWorkspaceID,
		string(protocol.TurnAccepted),
		string(protocol.TurnRunning),
		string(protocol.TurnAwaitingUser),
	}
}

func appendSessionWhere(conds []string, args []any, workspaceID string, includeSubagents bool, asciiProject, stateFilter string) ([]string, []any, bool) {
	if workspaceID != "" {
		conds = append(conds, `s.workspace_id = ?`)
		args = append(args, workspaceID)
	}
	if !includeSubagents {
		conds = append(conds, topLevelParentCond)
	}
	if asciiProject != "" {
		conds = append(conds, `(
			INSTR(LOWER(COALESCE(CASE WHEN w.id = ? THEN '' ELSE w.name END, '')), ?) > 0
			OR INSTR(LOWER(COALESCE(CASE WHEN w.id = ? THEN '' ELSE w.root_path END, '')), ?) > 0
			OR INSTR(LOWER(s.cwd), ?) > 0
		)`)
		args = append(args, scratchWorkspaceID, asciiProject, scratchWorkspaceID, asciiProject, asciiProject)
	}
	switch stateFilter {
	case "":
	case "running":
		conds = append(conds, `at.state IN (?, ?)`)
		args = append(args, string(protocol.TurnAccepted), string(protocol.TurnRunning))
	case "awaiting_user":
		conds = append(conds, `at.state = ?`)
		args = append(args, string(protocol.TurnAwaitingUser))
	case "waiting_subagents":
		conds = append(conds, `at.id IS NULL AND `+waitingSubagentSQL)
	case "idle":
		conds = append(conds, `at.id IS NULL AND NOT `+waitingSubagentSQL)
	default:
		return nil, nil, false
	}
	return conds, args, true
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
	switch stateFilter {
	case "", "idle", "running", "awaiting_user", "waiting_subagents":
	default:
		return []SessionSummary{}, 0, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()

	if projectNeedle != "" && !isASCII(projectNeedle) {
		return querySessionsNonASCIIProjectTx(tx, q.WorkspaceID, q.IncludeSubagents, projectNeedle, stateFilter, limit, offset)
	}

	// Compute total with a filtered COUNT(*) before hydrating only the paginated rows.
	var countArgs []any
	countQuery := `SELECT COUNT(*) FROM sessions s`
	if projectNeedle != "" {
		countQuery += ` LEFT JOIN workspaces w ON w.id = s.workspace_id`
	}
	if stateFilter != "" {
		countQuery += "\n" + activeTurnJoin
		countArgs = append(countArgs, activeTurnArgs()...)
	}
	conds, countArgs, ok := appendSessionWhere(nil, countArgs, q.WorkspaceID, q.IncludeSubagents, projectNeedle, stateFilter)
	if !ok {
		return []SessionSummary{}, 0, nil
	}
	if len(conds) > 0 {
		countQuery += ` WHERE ` + strings.Join(conds, ` AND `)
	}

	var total int
	if err := tx.QueryRow(countQuery, countArgs...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if total == 0 || offset >= total {
		return []SessionSummary{}, total, nil
	}

	// Paginate inside the CTE so item-count subqueries run only on the returned page.
	pageArgs := []any{scratchWorkspaceID, scratchWorkspaceID}
	pageArgs = append(pageArgs, activeTurnArgs()...)
	pageConds, pageArgs, _ := appendSessionWhere(nil, pageArgs, q.WorkspaceID, q.IncludeSubagents, projectNeedle, stateFilter)
	pageQuery := `
WITH page AS (
	SELECT
		s.id, s.workspace_id, s.cwd,
		COALESCE(s.parent_session_id, '') AS parent_session_id,
		COALESCE(s.side_parent_session_id, '') AS side_parent_session_id,
		s.provider, s.provider_session_id, s.model, s.permission_mode,
		s.title, s.status, s.last_seq, s.created_at, s.updated_at,
		COALESCE(at.id, '') AS active_turn_id,
		COALESCE(at.state, '') AS active_turn_state,
		COALESCE(CASE WHEN w.id = ? THEN '' ELSE w.name END, '') AS ws_name,
		COALESCE(CASE WHEN w.id = ? THEN '' ELSE w.root_path END, '') AS ws_path
	FROM sessions s
	LEFT JOIN workspaces w ON w.id = s.workspace_id
	` + activeTurnJoin
	if len(pageConds) > 0 {
		pageQuery += ` WHERE ` + strings.Join(pageConds, ` AND `)
	}
	pageQuery += `
	ORDER BY s.updated_at DESC, s.id ASC
	LIMIT ? OFFSET ?
)
SELECT
	p.id, p.workspace_id, p.cwd, p.parent_session_id, p.side_parent_session_id,
	p.provider, p.provider_session_id, p.model, p.permission_mode,
	p.title, p.status, p.last_seq, p.created_at, p.updated_at,
	p.active_turn_id, p.active_turn_state,
	EXISTS (SELECT 1 FROM subagent_tasks d WHERE d.parent_session_id = p.id AND d.dismissed = 0 AND d.delivered_turn_id IS NULL),
	p.ws_name, p.ws_path,
	(SELECT COUNT(*) FROM visible_items i WHERE i.session_id = p.id),
	(SELECT COUNT(*) FROM visible_items i WHERE i.session_id = p.id AND i.kind IN ('user_message', 'assistant_message'))
FROM page p
ORDER BY p.updated_at DESC, p.id ASC`
	pageArgs = append(pageArgs, limit, offset)

	rows, err := tx.Query(pageQuery, pageArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	out := make([]SessionSummary, 0, min(limit, total-offset))
	for rows.Next() {
		sum, err := scanSessionSummaryRow(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, sum)
	}
	return out, total, rows.Err()
}

func querySessionsNonASCIIProjectTx(tx *sql.Tx, workspaceID string, includeSubagents bool, projectNeedle, stateFilter string, limit, offset int) ([]SessionSummary, int, error) {
	args := []any{scratchWorkspaceID, scratchWorkspaceID}
	query := `
SELECT
	s.id,
	COALESCE(CASE WHEN w.id = ? THEN '' ELSE w.name END, ''),
	COALESCE(CASE WHEN w.id = ? THEN '' ELSE w.root_path END, ''),
	s.cwd
FROM sessions s
LEFT JOIN workspaces w ON w.id = s.workspace_id`
	if stateFilter != "" {
		query += "\n" + activeTurnJoin
		args = append(args, activeTurnArgs()...)
	}
	conds, args, ok := appendSessionWhere(nil, args, workspaceID, includeSubagents, "", stateFilter)
	if !ok {
		return []SessionSummary{}, 0, nil
	}
	if len(conds) > 0 {
		query += ` WHERE ` + strings.Join(conds, ` AND `)
	}
	query += ` ORDER BY s.updated_at DESC, s.id ASC`

	rows, err := tx.Query(query, args...)
	if err != nil {
		return nil, 0, err
	}
	var matchedIDs []string
	for rows.Next() {
		var id, wsName, wsPath, cwd string
		if err := rows.Scan(&id, &wsName, &wsPath, &cwd); err != nil {
			rows.Close()
			return nil, 0, err
		}
		if matchesProjectFields(wsName, wsPath, cwd, projectNeedle) {
			matchedIDs = append(matchedIDs, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}

	total := len(matchedIDs)
	if offset >= total {
		return []SessionSummary{}, total, nil
	}
	pageIDs := matchedIDs[offset:min(offset+limit, total)]
	out := make([]SessionSummary, 0, len(pageIDs))
	for _, id := range pageIDs {
		sum, err := getSessionSummaryTx(tx, id)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, sum)
	}
	return out, total, nil
}

func matchesProjectFields(workspaceName, workspacePath, cwd, needle string) bool {
	return strings.Contains(strings.ToLower(workspaceName), needle) ||
		strings.Contains(strings.ToLower(workspacePath), needle) ||
		strings.Contains(strings.ToLower(cwd), needle)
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
	FROM visible_items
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
		viewFilter = `kind IN ('user_message', 'assistant_message')`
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
	FROM visible_items WHERE session_id = ?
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

type searchCandidateSession struct {
	id            string
	title         string
	cwd           string
	workspaceName string
	workspacePath string
	metaFields    []string
}

type rawSearchItem struct {
	sessionID string
	id        string
	kind      protocol.ItemKind
	payload   string
	seqOrder  int64
	createdMS int64
}

type matchedSearchItem struct {
	id        string
	seqOrder  int64
	kind      protocol.ItemKind
	text      string
	createdAt time.Time
}

type pendingSearchHit struct {
	sessionID     string
	matchedFields []string
	matches       []matchedSearchItem
}

// SearchSessions searches titles, workspace metadata, and decoded user/assistant messages across sessions.
// Stops scanning as soon as limit+1 matching sessions are found and releases Store.mu between bounded SQL reads
// and Go-side JSON/Unicode decoding to avoid blocking concurrent writers.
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
	asciiProject := ""
	if projectNeedle != "" && isASCII(projectNeedle) {
		asciiProject = projectNeedle
	}

	// Step 1: Lightweight metadata scan under a short Store.mu lock.
	candidates, err := s.listSearchCandidates(q.WorkspaceID, q.IncludeSubagents, asciiProject)
	if err != nil {
		return nil, false, err
	}
	if len(candidates) == 0 {
		return []SessionSearchHit{}, false, nil
	}

	// Step 2: Filter non-ASCII projects and evaluate metadata matches lock-free in Go.
	filtered := candidates[:0]
	metaMatchCount := 0
	for _, cand := range candidates {
		if projectNeedle != "" && asciiProject == "" && !matchesProjectFields(cand.workspaceName, cand.workspacePath, cand.cwd, projectNeedle) {
			continue
		}
		var fields []string
		if containsAllTerms(cand.title, terms) {
			fields = append(fields, "title")
		}
		if containsAllTerms(cand.workspaceName+" "+cand.workspacePath+" "+cand.cwd, terms) {
			fields = append(fields, "workspace")
		}
		cand.metaFields = fields
		filtered = append(filtered, cand)
		if len(fields) > 0 {
			metaMatchCount++
			// No session after the (limit+1)-th metadata match can appear in hits or affect hasMore.
			if metaMatchCount > limit {
				break
			}
		}
	}
	candidates = filtered
	if len(candidates) == 0 {
		return []SessionSearchHit{}, false, nil
	}

	var asciiTerms []string
	for _, t := range terms {
		if isASCII(t) {
			asciiTerms = append(asciiTerms, t)
		}
	}

	// Step 3: Query candidate matching items in bounded batches, releasing Store.mu before JSON decoding.
	const (
		maxBatchRows                 = 4000
		maxMessagesScannedPerSession = 2000
	)
	batchSize := 50
	if len(asciiTerms) == 0 {
		batchSize = 16
	}

	pendingHits := make([]pendingSearchHit, 0, min(limit, len(candidates)))
	hasMore := false

	for i := 0; i < len(candidates); {
		if len(pendingHits) >= limit && len(candidates[i].metaFields) > 0 {
			hasMore = true
			break
		}

		end := min(i+batchSize, len(candidates))
		batchIDs := make([]string, end-i)
		for j, cand := range candidates[i:end] {
			batchIDs[j] = cand.id
		}

		var rawItems []rawSearchItem
		if len(batchIDs) == 1 {
			rawItems, err = s.querySearchItemsSingle(batchIDs[0], asciiTerms, maxMessagesScannedPerSession)
		} else {
			rawItems, err = s.querySearchItemsBatch(batchIDs, asciiTerms, maxBatchRows+1)
			if err == nil && len(rawItems) > maxBatchRows {
				batchSize = max(1, batchSize/4)
				continue
			}
		}
		if err != nil {
			return nil, false, err
		}

		var bySession map[string][]rawSearchItem
		if len(rawItems) > 0 {
			bySession = make(map[string][]rawSearchItem)
			for _, it := range rawItems {
				bySession[it.sessionID] = append(bySession[it.sessionID], it)
			}
		}

		for _, cand := range candidates[i:end] {
			if len(pendingHits) >= limit {
				if len(cand.metaFields) > 0 {
					hasMore = true
					break
				}
				if matched := decodeAndMatchItems(bySession[cand.id], terms, 1, len(batchIDs) == 1); len(matched) > 0 {
					hasMore = true
					break
				}
				continue
			}

			fields := slices.Clone(cand.metaFields)
			matched := decodeAndMatchItems(bySession[cand.id], terms, matchesPerSession, len(batchIDs) == 1)
			if len(matched) > 0 {
				fields = append(fields, "messages")
			}
			if len(fields) == 0 {
				continue
			}
			pendingHits = append(pendingHits, pendingSearchHit{
				sessionID:     cand.id,
				matchedFields: fields,
				matches:       matched,
			})
		}
		if hasMore {
			break
		}
		i = end
	}

	if len(pendingHits) == 0 {
		return []SessionSearchHit{}, hasMore, nil
	}

	// Step 4: Hydrate full SessionSummary and canonical 0-based positions only for verified hits.
	return s.hydrateSearchHits(pendingHits, hasMore)
}

func (s *Store) listSearchCandidates(workspaceID string, includeSubagents bool, asciiProject string) ([]searchCandidateSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	args := []any{scratchWorkspaceID, scratchWorkspaceID}
	query := `
SELECT
	s.id, s.title, s.cwd,
	COALESCE(CASE WHEN w.id = ? THEN '' ELSE w.name END, ''),
	COALESCE(CASE WHEN w.id = ? THEN '' ELSE w.root_path END, '')
FROM sessions s
LEFT JOIN workspaces w ON w.id = s.workspace_id`
	conds, args, _ := appendSessionWhere(nil, args, workspaceID, includeSubagents, asciiProject, "")
	if len(conds) > 0 {
		query += ` WHERE ` + strings.Join(conds, ` AND `)
	}
	query += ` ORDER BY s.updated_at DESC, s.id ASC`

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []searchCandidateSession
	for rows.Next() {
		var cand searchCandidateSession
		if err := rows.Scan(&cand.id, &cand.title, &cand.cwd, &cand.workspaceName, &cand.workspacePath); err != nil {
			return nil, err
		}
		out = append(out, cand)
	}
	return out, rows.Err()
}

func (s *Store) querySearchItemsBatch(sessionIDs []string, asciiTerms []string, rowLimit int) ([]rawSearchItem, error) {
	var q strings.Builder
	q.WriteString(`SELECT session_id, id, kind, payload, seq_order, created_at FROM visible_items WHERE session_id IN (`)
	args := make([]any, 0, len(sessionIDs)+len(asciiTerms)+1)
	for i, id := range sessionIDs {
		if i > 0 {
			q.WriteByte(',')
		}
		q.WriteByte('?')
		args = append(args, id)
	}
	q.WriteString(`) AND kind IN ('user_message', 'assistant_message')`)
	for _, t := range asciiTerms {
		q.WriteString(` AND INSTR(LOWER(payload), ?) > 0`)
		args = append(args, t)
	}
	q.WriteString(` LIMIT ?`)
	args = append(args, rowLimit)

	s.mu.Lock()
	defer s.mu.Unlock()

	return scanRawSearchItems(s.db, q.String(), args...)
}

func (s *Store) querySearchItemsSingle(sessionID string, asciiTerms []string, rowLimit int) ([]rawSearchItem, error) {
	var q strings.Builder
	q.WriteString(`SELECT session_id, id, kind, payload, seq_order, created_at FROM visible_items WHERE session_id = ? AND kind IN ('user_message', 'assistant_message')`)
	args := make([]any, 0, 2+len(asciiTerms))
	args = append(args, sessionID)
	for _, t := range asciiTerms {
		q.WriteString(` AND INSTR(LOWER(payload), ?) > 0`)
		args = append(args, t)
	}
	q.WriteString(` ORDER BY seq_order DESC, id DESC LIMIT ?`)
	args = append(args, rowLimit)

	s.mu.Lock()
	defer s.mu.Unlock()

	return scanRawSearchItems(s.db, q.String(), args...)
}

func scanRawSearchItems(db *sql.DB, query string, args ...any) ([]rawSearchItem, error) {
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []rawSearchItem
	for rows.Next() {
		var it rawSearchItem
		if err := rows.Scan(&it.sessionID, &it.id, &it.kind, &it.payload, &it.seqOrder, &it.createdMS); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func decodeAndMatchItems(items []rawSearchItem, terms []string, limit int, preSorted bool) []matchedSearchItem {
	if len(items) == 0 || limit <= 0 {
		return nil
	}
	if !preSorted && len(items) > 1 {
		slices.SortFunc(items, func(a, b rawSearchItem) int {
			if c := cmp.Compare(b.seqOrder, a.seqOrder); c != 0 {
				return c
			}
			return cmp.Compare(b.id, a.id)
		})
	}
	matches := make([]matchedSearchItem, 0, min(limit, len(items)))
	for _, it := range items {
		var msg protocol.MessagePayload
		if json.Unmarshal([]byte(it.payload), &msg) != nil {
			continue
		}
		// Attachment names are message data too, so a message that only sent files stays findable.
		shown := strings.TrimSpace(msg.Text + "\n" + strings.Join(msg.Attachments, "\n"))
		if !containsAllTerms(shown, terms) {
			continue
		}
		matches = append(matches, matchedSearchItem{
			id:        it.id,
			seqOrder:  it.seqOrder,
			kind:      it.kind,
			text:      shown,
			createdAt: time.UnixMilli(it.createdMS).UTC(),
		})
		if len(matches) >= limit {
			break
		}
	}
	slices.Reverse(matches)
	return matches
}

func (s *Store) hydrateSearchHits(pending []pendingSearchHit, hasMore bool) ([]SessionSearchHit, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()

	hits := make([]SessionSearchHit, 0, len(pending))
	for _, ph := range pending {
		sum, err := getSessionSummaryTx(tx, ph.sessionID)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, false, err
		}
		var matches []SessionSearchMatch
		if len(ph.matches) > 0 {
			matches = make([]SessionSearchMatch, 0, len(ph.matches))
			for _, m := range ph.matches {
				pos, err := itemCanonicalPositionTx(tx, ph.sessionID, m.seqOrder, m.id)
				if err != nil {
					return nil, false, err
				}
				matches = append(matches, SessionSearchMatch{
					ItemID:    m.id,
					Position:  pos,
					Kind:      m.kind,
					Text:      m.text,
					CreatedAt: m.createdAt,
				})
			}
		}
		hits = append(hits, SessionSearchHit{
			Summary:       sum,
			MatchedFields: ph.matchedFields,
			Matches:       matches,
		})
	}
	return hits, hasMore, nil
}

func itemCanonicalPositionTx(tx *sql.Tx, sessionID string, seqOrder int64, itemID string) (int, error) {
	var pos int
	err := tx.QueryRow(`
SELECT
	(SELECT COUNT(*) FROM visible_items WHERE session_id = ? AND seq_order < ?) +
	(SELECT COUNT(*) FROM visible_items WHERE session_id = ? AND seq_order = ? AND id < ?)`,
		sessionID, seqOrder, sessionID, seqOrder, itemID,
	).Scan(&pos)
	return pos, err
}

func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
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
