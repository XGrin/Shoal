package storage

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/google/uuid"
	_ "modernc.org/sqlite"
)

var (
	ErrNotFound             = errors.New("not found")
	ErrWorkspaceRemoved     = errors.New("project has been removed")
	ErrInvalidInput         = errors.New("invalid input")
	ErrSessionBusy          = errors.New("session already has an active turn")
	ErrIdempotencyConflict  = errors.New("request_id reused with different payload")
	ErrApprovalConflict     = errors.New("approval is no longer pending")
	ErrCursorExpired        = errors.New("event cursor expired; reload snapshot")
	ErrDelegationPermission = errors.New("a delegated conversation cannot increase its permissions")
)

// Store owns the Engine's SQLite database and provides transactional state/event updates.
type Store struct {
	switching map[string]bool
	db        *sql.DB
	mu        sync.Mutex
}

// Open opens (or creates) the Engine SQLite database in WAL mode and runs versioned migrations.
func Open(dbPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}
	// Pass connection-level PRAGMAs in DSN so they remain enforced even if database/sql
	// opens a fresh underlying connection after driver.ErrBadConn.
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)", filepath.ToSlash(dbPath))
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// Serialize SQLite writes through one connection to avoid SQLITE_BUSY under concurrent goroutines.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping sqlite: %w", err)
	}
	if err := runMigrations(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

// Close closes the underlying SQLite connection.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// EnsureEngineUUID returns the persistent Engine UUID, generating and storing one on first run.
func (s *Store) EnsureEngineUUID() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var id string
	err := s.db.QueryRow(`SELECT value FROM host_meta WHERE key = 'engine_uuid'`).Scan(&id)
	if err == nil && id != "" {
		return id, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	id = uuid.NewString()
	if _, err := s.db.Exec(
		`INSERT OR REPLACE INTO host_meta(key, value) VALUES ('engine_uuid', ?)`, id,
	); err != nil {
		return "", err
	}
	return id, nil
}

// GetHostMeta reads a persisted key-value entry from host_meta (empty string when missing).
func (s *Store) GetHostMeta(key string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var val string
	err := s.db.QueryRow(`SELECT value FROM host_meta WHERE key = ?`, key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return val, err
}

// SetHostMeta writes or clears a persisted key-value entry in host_meta.
func (s *Store) SetHostMeta(key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(value) == "" {
		_, err := s.db.Exec(`DELETE FROM host_meta WHERE key = ?`, key)
		return err
	}
	_, err := s.db.Exec(`INSERT OR REPLACE INTO host_meta(key, value) VALUES (?, ?)`, key, value)
	return err
}

// RecoverInterruptedOnStartup marks any active turns and pending approvals left over from
// an unclean shutdown as interrupted/expired in a single transaction per session.
func (s *Store) RecoverInterruptedOnStartup() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	rows, err := tx.Query(`
SELECT id, session_id, state
FROM turns
WHERE state IN (?, ?, ?)`,
		string(protocol.TurnAccepted),
		string(protocol.TurnRunning),
		string(protocol.TurnAwaitingUser),
	)
	if err != nil {
		return 0, err
	}
	type staleTurn struct {
		id        string
		sessionID string
		state     string
	}
	var stale []staleTurn
	for rows.Next() {
		var st staleTurn
		if err := rows.Scan(&st.id, &st.sessionID, &st.state); err != nil {
			rows.Close()
			return 0, err
		}
		stale = append(stale, st)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	now := time.Now().UTC()
	nowMS := now.UnixMilli()

	for _, st := range stale {
		if _, err := expireTurnApprovalsTx(tx, st.sessionID, st.id, "", now); err != nil {
			return 0, err
		}

		if _, err := tx.Exec(
			`UPDATE turns SET state = ?, error = ?, updated_at = ?, completed_at = ? WHERE id = ?`,
			string(protocol.TurnInterrupted), "engine restarted while turn was active", nowMS, nowMS, st.id,
		); err != nil {
			return 0, err
		}

		noticePayload, _ := json.Marshal(protocol.NoticePayload{
			Title:   "Turn interrupted",
			Detail:  "Engine restarted while this turn was active.",
			IsError: true,
		})
		itemID := "item-" + uuid.NewString()[:8]
		if _, err := insertItemTx(tx, protocol.Item{
			ID:        itemID,
			SessionID: st.sessionID,
			TurnID:    st.id,
			Kind:      protocol.ItemStatusNotice,
			Status:    "interrupted",
			Payload:   noticePayload,
			CreatedAt: now,
			UpdatedAt: now,
		}); err != nil {
			return 0, err
		}

		evPayload, _ := json.Marshal(map[string]any{
			"turn_id": st.id,
			"state":   protocol.TurnInterrupted,
			"reason":  "engine restarted while turn was active",
		})
		if _, err := appendEventTx(tx, st.sessionID, st.id, itemID, protocol.EventTurnInterrupted, evPayload, now); err != nil {
			return 0, err
		}
		if st.state == string(protocol.TurnAccepted) {
			if _, err := tx.Exec(`UPDATE subagent_tasks SET delivered_turn_id = NULL WHERE delivered_turn_id = ?`, st.id); err != nil {
				return 0, err
			}
		}
		_, managed, err := updateSubagentTx(tx, st.id, protocol.TurnInterrupted, now)
		if err != nil {
			return 0, err
		}
		if !managed {
			if _, err := delegationResultTx(tx, st.sessionID, st.id, protocol.TurnInterrupted, now); err != nil {
				return 0, err
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(stale), nil
}

// AddWorkspace registers a host directory (or returns the existing record for the same root_path).
func (s *Store) AddWorkspace(name, rootPath, repoMeta string) (protocol.Workspace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	clean := filepath.Clean(strings.TrimSpace(rootPath))
	if clean == "" || clean == "." {
		return protocol.Workspace{}, fmt.Errorf("invalid root_path")
	}
	if strings.TrimSpace(name) == "" {
		name = filepath.Base(clean)
	}

	var existing protocol.Workspace
	var createdMS, updatedMS int64
	var removedMS sql.NullInt64
	err := s.db.QueryRow(
		`SELECT id, name, root_path, icon, repo_meta, pi_trust, removed_at, created_at, updated_at FROM workspaces WHERE root_path = ?`, clean,
	).Scan(&existing.ID, &existing.Name, &existing.RootPath, &existing.Icon, &existing.RepoMeta, &existing.PiTrust, &removedMS, &createdMS, &updatedMS)
	if err == nil {
		if removedMS.Valid {
			now := time.Now().UTC()
			if _, uerr := s.db.Exec(`UPDATE workspaces SET removed_at = NULL, name = ?, updated_at = ? WHERE id = ?`,
				strings.TrimSpace(name), now.UnixMilli(), existing.ID); uerr != nil {
				return protocol.Workspace{}, uerr
			}
			existing.Name = strings.TrimSpace(name)
			updatedMS = now.UnixMilli()
		}
		existing.CreatedAt = time.UnixMilli(createdMS).UTC()
		existing.UpdatedAt = time.UnixMilli(updatedMS).UTC()
		return existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return protocol.Workspace{}, err
	}

	now := time.Now().UTC()
	ws := protocol.Workspace{
		ID:        "ws-" + uuid.NewString()[:8],
		Name:      strings.TrimSpace(name),
		RootPath:  clean,
		RepoMeta:  repoMeta,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if _, err := s.db.Exec(
		`INSERT INTO workspaces(id, name, root_path, repo_meta, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		ws.ID, ws.Name, ws.RootPath, ws.RepoMeta, now.UnixMilli(), now.UnixMilli(),
	); err != nil {
		return protocol.Workspace{}, err
	}
	return ws, nil
}

// GetWorkspace fetches an active (non-removed) user workspace by ID.
func (s *Store) GetWorkspace(id string) (protocol.Workspace, error) {
	if id == "" || id == scratchWorkspaceID {
		return protocol.Workspace{}, ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	var ws protocol.Workspace
	var createdMS, updatedMS int64
	err := s.db.QueryRow(
		`SELECT id, name, root_path, icon, repo_meta, pi_trust, created_at, updated_at FROM workspaces WHERE id = ? AND removed_at IS NULL AND id <> ?`,
		id, scratchWorkspaceID,
	).Scan(&ws.ID, &ws.Name, &ws.RootPath, &ws.Icon, &ws.RepoMeta, &ws.PiTrust, &createdMS, &updatedMS)
	if errors.Is(err, sql.ErrNoRows) {
		return protocol.Workspace{}, ErrNotFound
	}
	if err != nil {
		return protocol.Workspace{}, err
	}
	ws.CreatedAt = time.UnixMilli(createdMS).UTC()
	ws.UpdatedAt = time.UnixMilli(updatedMS).UTC()
	return ws, nil
}

// ListWorkspaces returns all active (non-removed) workspaces ordered by most recently updated.
const scratchWorkspaceID = "shoal-internal-scratch"

func (s *Store) ListWorkspaces() ([]protocol.Workspace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rows, err := s.db.Query(`SELECT id, name, root_path, icon, repo_meta, pi_trust, created_at, updated_at FROM workspaces WHERE removed_at IS NULL AND id <> ? ORDER BY updated_at DESC`, scratchWorkspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]protocol.Workspace, 0)
	for rows.Next() {
		var ws protocol.Workspace
		var createdMS, updatedMS int64
		if err := rows.Scan(&ws.ID, &ws.Name, &ws.RootPath, &ws.Icon, &ws.RepoMeta, &ws.PiTrust, &createdMS, &updatedMS); err != nil {
			return nil, err
		}
		ws.CreatedAt = time.UnixMilli(createdMS).UTC()
		ws.UpdatedAt = time.UnixMilli(updatedMS).UTC()
		out = append(out, ws)
	}
	return out, rows.Err()
}

// BeginCheckout reserves the project directory under the same lock that
// accepts turns. Git runs outside the lock so unrelated work can continue.
func (s *Store) BeginCheckout(id string) (func(), error) {
	return s.BeginCheckoutAt(id, "")
}

// BeginCheckoutAt reserves a specific checkout (main workspace root when checkoutDir
// is empty or equals root_path, otherwise a linked worktree path) against active turns.
func (s *Store) BeginCheckoutAt(id, checkoutDir string) (func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var rootPath string
	if err := s.db.QueryRow(`SELECT root_path FROM workspaces WHERE id = ? AND removed_at IS NULL`, id).Scan(&rootPath); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	cleanRoot := filepath.Clean(rootPath)
	cleanDir := ""
	if strings.TrimSpace(checkoutDir) != "" {
		cleanDir = filepath.Clean(checkoutDir)
	}
	isMain := cleanDir == "" || cleanDir == cleanRoot
	key := id
	if !isMain {
		key = id + "\x00" + cleanDir
	}
	if s.switching[key] {
		return nil, ErrSessionBusy
	}
	var busy bool
	var err error
	if isMain {
		err = s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM sessions s
 JOIN turns t ON t.session_id=s.id JOIN workspaces w ON w.id=s.workspace_id
 WHERE s.workspace_id=? AND (s.cwd='' OR s.cwd=w.root_path)
 AND t.state IN (?,?,?))`, id, protocol.TurnAccepted, protocol.TurnRunning, protocol.TurnAwaitingUser).Scan(&busy)
	} else {
		err = s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM sessions s
 JOIN turns t ON t.session_id=s.id
 WHERE s.workspace_id=? AND (s.cwd=? OR s.cwd=?)
 AND t.state IN (?,?,?))`, id, checkoutDir, cleanDir, protocol.TurnAccepted, protocol.TurnRunning, protocol.TurnAwaitingUser).Scan(&busy)
	}
	if err != nil {
		return nil, err
	}
	if busy {
		return nil, ErrSessionBusy
	}
	if s.switching == nil {
		s.switching = make(map[string]bool)
	}
	s.switching[key] = true
	return func() { s.mu.Lock(); defer s.mu.Unlock(); delete(s.switching, key) }, nil
}

func (s *Store) workspaceHasActiveCheckoutLock(id string) bool {
	if s.switching[id] {
		return true
	}
	prefix := id + "\x00"
	for k := range s.switching {
		if strings.HasPrefix(k, prefix) {
			return true
		}
	}
	return false
}

// RenameWorkspace updates a workspace's display name without touching files on disk.
func (s *Store) RenameWorkspace(id, name string) (protocol.Workspace, error) {
	return s.UpdateWorkspace(id, &name, nil, nil)
}

// UpdateWorkspace updates a workspace's display name, icon and/or Pi project-trust
// decision without touching files on disk.
func (s *Store) UpdateWorkspace(id string, name, icon *string, piTrust *protocol.ProjectTrust) (protocol.Workspace, error) {
	if id == "" || id == scratchWorkspaceID {
		return protocol.Workspace{}, ErrNotFound
	}
	if name == nil && icon == nil && piTrust == nil {
		return protocol.Workspace{}, fmt.Errorf("%w: workspace update requires name, icon or pi_trust", ErrInvalidInput)
	}
	var setClauses []string
	var args []any
	if piTrust != nil {
		if !piTrust.Valid() {
			return protocol.Workspace{}, fmt.Errorf("%w: invalid project trust decision", ErrInvalidInput)
		}
		setClauses = append(setClauses, "pi_trust = ?")
		args = append(args, string(*piTrust))
	}
	if name != nil {
		trimmed := strings.TrimSpace(*name)
		if trimmed == "" {
			return protocol.Workspace{}, fmt.Errorf("%w: workspace name is required", ErrInvalidInput)
		}
		if len([]rune(trimmed)) > protocol.MaxWorkspaceNameRunes {
			return protocol.Workspace{}, fmt.Errorf("%w: workspace name is too long", ErrInvalidInput)
		}
		setClauses = append(setClauses, "name = ?")
		args = append(args, trimmed)
	}
	if icon != nil {
		trimmed := strings.TrimSpace(*icon)
		if !protocol.ValidWorkspaceIcon(trimmed) {
			return protocol.Workspace{}, fmt.Errorf("%w: invalid workspace icon", ErrInvalidInput)
		}
		setClauses = append(setClauses, "icon = ?")
		args = append(args, trimmed)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UTC()
	nowMS := now.UnixMilli()
	setClauses = append(setClauses, "updated_at = ?")
	args = append(args, nowMS, id)
	res, err := s.db.Exec(
		`UPDATE workspaces SET `+strings.Join(setClauses, ", ")+` WHERE id = ? AND removed_at IS NULL`,
		args...,
	)
	if err != nil {
		return protocol.Workspace{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return protocol.Workspace{}, ErrNotFound
	}
	var ws protocol.Workspace
	var createdMS, updatedMS int64
	if err := s.db.QueryRow(
		`SELECT id, name, root_path, icon, repo_meta, pi_trust, created_at, updated_at FROM workspaces WHERE id = ? AND removed_at IS NULL`,
		id,
	).Scan(&ws.ID, &ws.Name, &ws.RootPath, &ws.Icon, &ws.RepoMeta, &ws.PiTrust, &createdMS, &updatedMS); err != nil {
		return protocol.Workspace{}, err
	}
	ws.CreatedAt = time.UnixMilli(createdMS).UTC()
	ws.UpdatedAt = time.UnixMilli(updatedMS).UTC()
	return ws, nil
}

// RemoveWorkspace unlinks a workspace without deleting session history or files on disk.
// Returns ErrSessionBusy if any session in the workspace currently has an active turn.
func (s *Store) RemoveWorkspace(id string) error {
	if id == scratchWorkspaceID {
		return ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.workspaceHasActiveCheckoutLock(id) {
		return ErrSessionBusy
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var activeCount int
	if err := tx.QueryRow(`
SELECT COUNT(*) FROM turns t
JOIN sessions s ON s.id = t.session_id
WHERE s.workspace_id = ? AND t.state IN (?, ?, ?)`,
		id, string(protocol.TurnAccepted), string(protocol.TurnRunning), string(protocol.TurnAwaitingUser),
	).Scan(&activeCount); err != nil {
		return err
	}
	if activeCount > 0 {
		return ErrSessionBusy
	}

	nowMS := time.Now().UTC().UnixMilli()
	res, err := tx.Exec(`UPDATE workspaces SET removed_at = ?, updated_at = ? WHERE id = ? AND removed_at IS NULL`, nowMS, nowMS, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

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
		if _, err := tx.Exec(`INSERT INTO items(id,session_id,kind,status,payload,seq_order,created_at,updated_at)
 SELECT lower(hex(randomblob(16))),?,kind,status,json_object('text',json_extract(payload,'$.text')),
 row_number() OVER (ORDER BY seq_order),created_at,updated_at FROM items
 WHERE session_id=? AND status <> 'streaming' AND kind IN (?,?) AND json_type(payload,'$.text')='text'`,
			sess.ID, params.ForkFrom, protocol.ItemUserMessage, protocol.ItemAssistantMessage); err != nil {
			return protocol.Session{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return protocol.Session{}, err
	}
	return sess, nil
}

// DeleteSession permanently deletes an idle session and cascades to its turns, items, events, and approvals.
func (s *Store) DeleteSession(sessionID string) error {
	_, err := s.DeleteSessionTree(sessionID)
	return err
}

// DeleteSessionTree removes a session and any finished child subagent or side-chat sessions atomically.
// It returns ErrSessionBusy if the session itself or any of its child/side-chat sessions
// has an active turn or undelivered running subagent task.
func (s *Store) DeleteSessionTree(sessionID string) ([]string, error) {
	ids, _, err := s.DeleteSessionTreeWithCWDs(sessionID)
	return ids, err
}

// DeleteSessionTreeWithCWDs removes a session tree atomically and returns both the deleted
// session IDs and the distinct non-empty working directories previously used by those sessions.
func (s *Store) DeleteSessionTreeWithCWDs(sessionID string) ([]string, []string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()

	childRows, err := tx.Query(`
WITH RECURSIVE tree(id) AS (
	SELECT id FROM sessions WHERE parent_session_id = ? OR side_parent_session_id = ?
	UNION
	SELECT s.id FROM sessions s JOIN tree t ON s.parent_session_id = t.id OR s.side_parent_session_id = t.id
)
SELECT id FROM tree`, sessionID, sessionID)
	if err != nil {
		return nil, nil, err
	}
	var childIDs []string
	for childRows.Next() {
		var cid string
		if err := childRows.Scan(&cid); err != nil {
			childRows.Close()
			return nil, nil, err
		}
		if cid != sessionID {
			childIDs = append(childIDs, cid)
		}
	}
	if err := childRows.Err(); err != nil {
		childRows.Close()
		return nil, nil, err
	}
	childRows.Close()

	allIDs := append([]string{sessionID}, childIDs...)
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

	var cwds []string
	cwdSeen := make(map[string]struct{})
	cwdRows, err := tx.Query(`SELECT cwd FROM sessions WHERE id IN (`+placeholders+`) AND cwd <> ''`, subArgs...)
	if err != nil {
		return nil, nil, err
	}
	for cwdRows.Next() {
		var cwd string
		if err := cwdRows.Scan(&cwd); err != nil {
			cwdRows.Close()
			return nil, nil, err
		}
		if _, ok := cwdSeen[cwd]; !ok {
			cwdSeen[cwd] = struct{}{}
			cwds = append(cwds, cwd)
		}
	}
	if err := cwdRows.Err(); err != nil {
		cwdRows.Close()
		return nil, nil, err
	}
	cwdRows.Close()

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

func (s *Store) UpdateSession(params protocol.SessionUpdateParams) (protocol.Session, []protocol.SessionEvent, error) {
	return s.UpdateSessionValidated(params, nil)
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
	now := time.Now().UTC()
	metadataOnly := (params.Title != nil || params.GitHub != nil) && params.Status == nil && params.Model == nil && params.PermissionMode == nil
	if !metadataOnly {
		sess.UpdatedAt = now
	}

	if _, err := tx.Exec(
		`UPDATE sessions SET title = ?, status = ?, model = ?, permission_mode = ?, updated_at = ?, context_tokens = ?, context_window = ? WHERE id = ?`,
		sess.Title, string(sess.Status), sess.Model, string(sess.PermissionMode), sess.UpdatedAt.UnixMilli(), sess.Usage.Tokens, sess.Usage.Window, sess.ID,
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
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`
INSERT INTO provider_threads(session_id, provider, native_id) VALUES (?, ?, ?)
ON CONFLICT(session_id, provider) DO UPDATE SET native_id = excluded.native_id,
	seen_order = CASE WHEN ? OR provider_threads.native_id <> excluded.native_id THEN 0 ELSE provider_threads.seen_order END,
	seen_delegations = CASE WHEN ? OR provider_threads.native_id <> excluded.native_id THEN 0 ELSE provider_threads.seen_delegations END`,
		sessionID, provider, nativeID, fresh, fresh); err != nil {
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
FROM (SELECT id,kind,payload,seq_order, COALESCE(json_extract(payload, '$.text'), json_extract(payload, '$.delegation_result')) AS body FROM items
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
 FROM items WHERE session_id=? AND kind=? AND seq_order>? AND seq_order<(SELECT seq_order FROM items WHERE id=?)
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

// ListSessions returns paginated primary sessions optionally filtered by workspaceID
// (side chats are excluded here and queried on demand via ListSessionsByParams).
func (s *Store) ListSessions(workspaceID string, limit, offset int) ([]protocol.Session, error) {
	return s.ListSessionsByParams(protocol.SessionListParams{
		WorkspaceID: workspaceID,
		Limit:       limit,
		Offset:      offset,
	})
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
	s.model, s.permission_mode, s.title, s.status, s.last_seq, s.created_at, s.updated_at, s.context_tokens, s.context_window, s.github,
	COALESCE((SELECT t.id FROM turns t WHERE t.session_id = s.id AND t.state IN (?, ?, ?) ORDER BY t.created_at DESC LIMIT 1), ''),
	COALESCE((SELECT t.state FROM turns t WHERE t.session_id = s.id AND t.state IN (?, ?, ?) ORDER BY t.created_at DESC LIMIT 1), ''),
	EXISTS (SELECT 1 FROM subagent_tasks d WHERE d.parent_session_id = s.id AND d.dismissed = 0 AND d.delivered_turn_id IS NULL)
FROM sessions s`

	activeArgs := []any{
		string(protocol.TurnAccepted),
		string(protocol.TurnRunning),
		string(protocol.TurnAwaitingUser),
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

// StartTurnTx atomically verifies single active turn, enforces request_id idempotency,
// persists the accepted turn + user message item + journal events, and returns them.
// If duplicate is true, the request was already accepted and cached result is returned without new events.
func (s *Store) StartTurnTx(
	clientID string,
	params protocol.TurnStartParams,
) (protocol.TurnStartResult, protocol.Item, []protocol.SessionEvent, bool, error) {
	return s.startTurnTx(clientID, params, turnOrigin{})
}

// StartUserTurn returns the provisional title selected in the accepting transaction.
// An empty title means that this turn may not suggest a session name.
func (s *Store) StartUserTurn(clientID string, params protocol.TurnStartParams) (protocol.TurnStartResult, string, []protocol.SessionEvent, bool, error) {
	var title string
	res, _, events, dup, err := s.startTurnTx(clientID, params, turnOrigin{initialTitle: &title})
	return res, title, events, dup, err
}

func isPlaceholderTitle(title string) bool {
	t := strings.TrimSpace(title)
	return t == "" || t == "New session" || t == "新会话"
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
) (res protocol.TurnStartResult, userItem protocol.Item, events []protocol.SessionEvent, duplicate bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return res, userItem, nil, false, err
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
				return res, userItem, nil, false, ErrIdempotencyConflict
			}
			if err := json.Unmarshal([]byte(resultJSON), &res); err != nil {
				return res, userItem, nil, false, err
			}
			// Refresh Turn state from live DB so replays after restart reflect actual state (e.g. interrupted/completed).
			if liveTurn, terr := getTurnTx(tx, res.Turn.ID); terr == nil {
				res.Turn = liveTurn
			}
			return res, userItem, nil, true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return res, userItem, nil, false, err
		}
	}

	sess, err := getSessionTx(tx, params.SessionID)
	if err != nil {
		return res, userItem, nil, false, err
	}
	var wsRoot string
	if sess.WorkspaceID != "" {
		if err := tx.QueryRow(`SELECT root_path FROM workspaces WHERE id = ? AND removed_at IS NULL`, sess.WorkspaceID).Scan(&wsRoot); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return res, userItem, nil, false, ErrWorkspaceRemoved
			}
			return res, userItem, nil, false, err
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
		return res, userItem, nil, false, ErrSessionBusy
	}
	if origin.wakePrompt != nil && sess.Status != protocol.SessionReady {
		return res, userItem, nil, false, ErrNotFound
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
		return res, userItem, nil, false, err
	}

	if origin.wakePrompt != nil {
		prompt, err := claimSubagentResults(tx, sess.ID, turn.ID)
		if err != nil {
			return res, userItem, nil, false, err
		}
		*origin.wakePrompt = prompt
	}

	newTitle := sess.Title
	if origin.wakePrompt == nil && isPlaceholderTitle(sess.Title) {
		var prior bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM turns WHERE session_id=? AND id<>?)", sess.ID, turn.ID).Scan(&prior); err != nil {
			return res, userItem, nil, false, err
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
		return res, userItem, nil, false, err
	}
	if _, err := tx.Exec(
		`UPDATE sessions SET title = ?, model = ?, permission_mode = ?, updated_at = ?, provider = ?,
		 context_tokens=CASE WHEN provider=? AND model=? THEN context_tokens END,
		 context_window=CASE WHEN provider=? AND model=? THEN context_window ELSE 0 END,
		 provider_session_id = COALESCE((SELECT native_id FROM provider_threads WHERE session_id = ? AND provider = ?), '')
		 WHERE id = ?`,
		newTitle, newModel, string(newPerm), nowMS, provider, provider, newModel, provider, newModel, sess.ID, provider, sess.ID,
	); err != nil {
		return res, userItem, nil, false, err
	}

	// Commit original bytes with the message so an accepted turn is downloadable
	// after completion and restart, without storing binary data in the journal.
	for i, file := range params.Input.Attachments {
		if _, err := tx.Exec(`INSERT INTO attachments(turn_id, position, name, mime, size) VALUES (?, ?, ?, ?, ?)`,
			turn.ID, i, file.Name, file.MIME, len(file.Data)); err != nil {
			return res, userItem, nil, false, err
		}
		part := 0
		for data := range slices.Chunk(file.Data, attachmentPartSize) {
			if _, err := tx.Exec("INSERT INTO attachment_chunks(turn_id,position,part,data) VALUES(?,?,?,?)", turn.ID, i, part, data); err != nil {
				return res, userItem, nil, false, err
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
			return res, userItem, nil, false, err
		}
	}
	userItem = protocol.Item{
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
			return res, userItem, nil, false, err
		}
	}

	acceptPayload, _ := json.Marshal(map[string]any{
		"turn":            turn,
		"title":           newTitle,
		"model":           newModel,
		"permission_mode": newPerm,
	})
	ev1, err := appendEventTx(tx, sess.ID, turn.ID, "", protocol.EventTurnAccepted, acceptPayload, now)
	if err != nil {
		return res, userItem, nil, false, err
	}
	events = append(events, ev1)
	if switchItem != nil {
		ev, err := appendEventTx(tx, sess.ID, turn.ID, switchItem.ID, protocol.EventSessionUpdated, marshalItem(*switchItem), now)
		if err != nil {
			return res, userItem, nil, false, err
		}
		events = append(events, ev)
	}
	if origin.wakePrompt == nil {
		ev, err := appendEventTx(tx, sess.ID, turn.ID, userItem.ID, protocol.EventMessageCreated, marshalItem(userItem), now)
		if err != nil {
			return res, userItem, nil, false, err
		}
		events = append(events, ev)
	}
	lastSeq := events[len(events)-1].Seq
	if origin.parentTurnID != "" {
		ev, err := registerSubagentTx(tx, sess, origin.parentTurnID, turn.ID, newTitle, now)
		if err != nil {
			return res, userItem, nil, false, err
		}
		events = append(events, ev)
	} else if origin.wakePrompt == nil && sess.ParentSessionID != "" && isPlaceholderTitle(sess.Title) {
		parent, err := getSessionTx(tx, sess.ParentSessionID)
		if err != nil {
			return res, userItem, nil, false, err
		}
		ev, err := appendDelegationNoticeTx(tx, parent.ID, parent.ActiveTurnID, protocol.NoticePayload{
			Title: newTitle, Detail: "delegated", ChildSessionID: sess.ID, Provider: sess.Provider,
		}, now)
		if err != nil {
			return res, userItem, nil, false, err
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
			return res, userItem, nil, false, err
		}
	}

	if err := tx.Commit(); err != nil {
		return res, userItem, nil, false, err
	}
	return res, userItem, events, false, nil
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
	if next.IsTerminal() {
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
				Title:   "Turn failed",
				Detail:  errMsg,
				IsError: true,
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
	ev, err := appendEventTx(tx, item.SessionID, item.TurnID, item.ID, eventKind, eventPayload, now)
	if err != nil {
		return protocol.SessionEvent{}, err
	}
	if err := tx.Commit(); err != nil {
		return protocol.SessionEvent{}, err
	}
	return ev, nil
}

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

// GetSessionSnapshot returns a consistent read snapshot (session, active turn, paginated items,
// pending approvals, and authoritative last_seq) in a single transaction.
func (s *Store) GetSessionSnapshot(sessionID string, itemLimit, itemOffset int) (protocol.SessionSnapshot, error) {
	return s.GetSessionSnapshotWithParams(protocol.SessionGetParams{
		SessionID:  sessionID,
		ItemLimit:  itemLimit,
		ItemOffset: itemOffset,
	})
}

// GetSessionSnapshotWithParams returns a consistent read snapshot supporting either forward offset
// pagination (legacy/default) or cursor-based reverse-tail pagination (Tail=true or BeforeOrder>0)
// so live tail appends never shift page boundaries while loading earlier history.
func (s *Store) GetSessionSnapshotWithParams(params protocol.SessionGetParams) (protocol.SessionSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	itemLimit := params.ItemLimit
	if itemLimit <= 0 || itemLimit > 1000 {
		itemLimit = 200
	}
	itemOffset := params.ItemOffset
	if itemOffset < 0 {
		itemOffset = 0
	}

	tx, err := s.db.Begin()
	if err != nil {
		return protocol.SessionSnapshot{}, err
	}
	defer tx.Rollback()

	sess, err := getSessionTx(tx, params.SessionID)
	if err != nil {
		return protocol.SessionSnapshot{}, err
	}

	var activeTurn *protocol.Turn
	if sess.ActiveTurnID != "" {
		t, err := getTurnTx(tx, sess.ActiveTurnID)
		if err == nil {
			activeTurn = &t
		}
	}

	var totalItems int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM items WHERE session_id = ?`, params.SessionID).Scan(&totalItems); err != nil {
		return protocol.SessionSnapshot{}, err
	}

	var (
		items         []protocol.Item
		hasMoreBefore bool
		oldestOrder   int64
	)
	if params.Tail || params.BeforeOrder > 0 {
		var itemRows *sql.Rows
		if params.BeforeOrder > 0 {
			itemRows, err = tx.Query(`
SELECT id, session_id, turn_id, kind, status, payload, seq_order, created_at, updated_at
FROM items WHERE session_id = ? AND seq_order < ? ORDER BY seq_order DESC LIMIT ?`,
				params.SessionID, params.BeforeOrder, itemLimit+1,
			)
		} else {
			itemRows, err = tx.Query(`
SELECT id, session_id, turn_id, kind, status, payload, seq_order, created_at, updated_at
FROM items WHERE session_id = ? ORDER BY seq_order DESC LIMIT ?`,
				params.SessionID, itemLimit+1,
			)
		}
		if err != nil {
			return protocol.SessionSnapshot{}, err
		}
		type orderedItem struct {
			item  protocol.Item
			order int64
		}
		desc := make([]orderedItem, 0, itemLimit+1)
		for itemRows.Next() {
			var it protocol.Item
			var payload string
			var order, createdMS, updatedMS int64
			if err := itemRows.Scan(&it.ID, &it.SessionID, &it.TurnID, &it.Kind, &it.Status, &payload, &order, &createdMS, &updatedMS); err != nil {
				itemRows.Close()
				return protocol.SessionSnapshot{}, err
			}
			it.Payload = json.RawMessage(payload)
			it.CreatedAt = time.UnixMilli(createdMS).UTC()
			it.UpdatedAt = time.UnixMilli(updatedMS).UTC()
			desc = append(desc, orderedItem{item: it, order: order})
		}
		itemRows.Close()
		if err := itemRows.Err(); err != nil {
			return protocol.SessionSnapshot{}, err
		}
		if len(desc) > itemLimit {
			hasMoreBefore = true
			desc = desc[:itemLimit]
		}
		items = make([]protocol.Item, len(desc))
		for i := range desc {
			items[i] = desc[len(desc)-1-i].item
		}
		if len(desc) > 0 {
			oldestOrder = desc[len(desc)-1].order
		}
	} else {
		itemRows, err := tx.Query(`
SELECT id, session_id, turn_id, kind, status, payload, seq_order, created_at, updated_at
FROM items WHERE session_id = ? ORDER BY seq_order ASC LIMIT ? OFFSET ?`,
			params.SessionID, itemLimit, itemOffset,
		)
		if err != nil {
			return protocol.SessionSnapshot{}, err
		}
		items = make([]protocol.Item, 0)
		first := true
		for itemRows.Next() {
			var it protocol.Item
			var payload string
			var order, createdMS, updatedMS int64
			if err := itemRows.Scan(&it.ID, &it.SessionID, &it.TurnID, &it.Kind, &it.Status, &payload, &order, &createdMS, &updatedMS); err != nil {
				itemRows.Close()
				return protocol.SessionSnapshot{}, err
			}
			it.Payload = json.RawMessage(payload)
			it.CreatedAt = time.UnixMilli(createdMS).UTC()
			it.UpdatedAt = time.UnixMilli(updatedMS).UTC()
			if first {
				oldestOrder = order
				first = false
			}
			items = append(items, it)
		}
		itemRows.Close()
		if err := itemRows.Err(); err != nil {
			return protocol.SessionSnapshot{}, err
		}
		hasMoreBefore = itemOffset > 0
	}

	apRows, err := tx.Query(`
SELECT id, session_id, turn_id, provider_correlation, tool_name, command, reason, risk, status, created_at
FROM approvals WHERE session_id = ? AND status = ? ORDER BY created_at ASC`,
		params.SessionID, string(protocol.ApprovalPending),
	)
	if err != nil {
		return protocol.SessionSnapshot{}, err
	}
	approvals := make([]protocol.Approval, 0)
	for apRows.Next() {
		var ap protocol.Approval
		var createdMS int64
		if err := apRows.Scan(
			&ap.ID, &ap.SessionID, &ap.TurnID, &ap.ProviderCorrelation,
			&ap.ToolName, &ap.Command, &ap.Reason, &ap.Risk, &ap.Status, &createdMS,
		); err != nil {
			apRows.Close()
			return protocol.SessionSnapshot{}, err
		}
		ap.CreatedAt = time.UnixMilli(createdMS).UTC()
		approvals = append(approvals, ap)
	}
	apRows.Close()

	return protocol.SessionSnapshot{
		Session:          sess,
		ActiveTurn:       activeTurn,
		Items:            items,
		PendingApprovals: approvals,
		LastSeq:          sess.LastSeq,
		TotalItems:       totalItems,
		HasMoreBefore:    hasMoreBefore,
		OldestOrder:      oldestOrder,
	}, nil
}

// ListEventsAfter returns persisted session events with seq > afterSeq in strictly ascending order.
// Returns ErrCursorExpired if events up to afterSeq were compacted.
func (s *Store) ListEventsAfter(sessionID string, afterSeq int64, limit int) ([]protocol.SessionEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if limit <= 0 || limit > 2000 {
		limit = 500
	}

	var compactedBefore int64
	err := s.db.QueryRow(`SELECT compacted_before_seq FROM sessions WHERE id = ?`, sessionID).Scan(&compactedBefore)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if afterSeq < compactedBefore {
		return nil, ErrCursorExpired
	}

	rows, err := s.db.Query(`
SELECT session_id, seq, turn_id, item_id, kind, payload, schema_version, created_at
FROM events WHERE session_id = ? AND seq > ? ORDER BY seq ASC LIMIT ?`,
		sessionID, afterSeq, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]protocol.SessionEvent, 0)
	for rows.Next() {
		var ev protocol.SessionEvent
		var payload string
		var createdMS int64
		if err := rows.Scan(&ev.SessionID, &ev.Seq, &ev.TurnID, &ev.ItemID, &ev.Kind, &payload, &ev.SchemaVersion, &createdMS); err != nil {
			return nil, err
		}
		ev.Payload = json.RawMessage(payload)
		ev.Timestamp = time.UnixMilli(createdMS).UTC()
		out = append(out, ev)
	}
	return out, rows.Err()
}

// CompactEventsBefore deletes events with seq <= beforeSeq and records compacted_before_seq
// so stale cursors receive ErrCursorExpired cleanly.
func (s *Store) CompactEventsBefore(sessionID string, beforeSeq int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`DELETE FROM events WHERE session_id = ? AND seq <= ?`, sessionID, beforeSeq); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE sessions SET compacted_before_seq = MAX(compacted_before_seq, ?) WHERE id = ?`, beforeSeq, sessionID); err != nil {
		return err
	}
	return tx.Commit()
}

// Internal transaction helpers

func getSessionTx(tx *sql.Tx, sessionID string) (protocol.Session, error) {
	var sess protocol.Session
	var createdMS, updatedMS int64
	err := tx.QueryRow(`
SELECT id, workspace_id, cwd, COALESCE(parent_session_id, ''), COALESCE(side_parent_session_id, ''), provider, provider_session_id, model, permission_mode, title, status, last_seq, created_at, updated_at, context_tokens, context_window, github
FROM sessions WHERE id = ?`, sessionID,
	).Scan(
		&sess.ID, &sess.WorkspaceID, &sess.CWD, &sess.ParentSessionID, &sess.SideParentSessionID, &sess.Provider, &sess.ProviderSessionID,
		&sess.Model, &sess.PermissionMode, &sess.Title, &sess.Status,
		&sess.LastSeq, &createdMS, &updatedMS, &sess.Usage.Tokens, &sess.Usage.Window, (*linkList)(&sess.GitHub),
	)
	if errors.Is(err, sql.ErrNoRows) {
		return protocol.Session{}, ErrNotFound
	}
	if err != nil {
		return protocol.Session{}, err
	}
	if sess.WorkspaceID == scratchWorkspaceID {
		sess.WorkspaceID = ""
	}
	sess.CreatedAt = time.UnixMilli(createdMS).UTC()
	sess.UpdatedAt = time.UnixMilli(updatedMS).UTC()

	var tid, tstate string
	err = tx.QueryRow(`
SELECT id, state FROM turns
WHERE session_id = ? AND state IN (?, ?, ?)
ORDER BY created_at DESC LIMIT 1`,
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

func getTurnTx(tx *sql.Tx, turnID string) (protocol.Turn, error) {
	var t protocol.Turn
	var createdMS, updatedMS int64
	var completedMS sql.NullInt64
	err := tx.QueryRow(`
SELECT id, session_id, provider, state, request_id, error, created_at, updated_at, completed_at
FROM turns WHERE id = ?`, turnID,
	).Scan(&t.ID, &t.SessionID, &t.Provider, &t.State, &t.RequestID, &t.Error, &createdMS, &updatedMS, &completedMS)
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
	return t, nil
}

func scanSessionRow(rows *sql.Rows) (protocol.Session, error) {
	var sess protocol.Session
	var createdMS, updatedMS int64
	var activeTurnID, activeTurnState string
	var waiting bool
	if err := rows.Scan(
		&sess.ID, &sess.WorkspaceID, &sess.CWD, &sess.ParentSessionID, &sess.SideParentSessionID, &sess.Provider, &sess.ProviderSessionID,
		&sess.Model, &sess.PermissionMode, &sess.Title, &sess.Status,
		&sess.LastSeq, &createdMS, &updatedMS, &sess.Usage.Tokens, &sess.Usage.Window, (*linkList)(&sess.GitHub),
		&activeTurnID, &activeTurnState, &waiting,
	); err != nil {
		return protocol.Session{}, err
	}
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

func insertItemTx(tx *sql.Tx, it protocol.Item) (int64, error) {
	var maxOrder int64
	_ = tx.QueryRow(`SELECT COALESCE(MAX(seq_order), 0) FROM items WHERE session_id = ?`, it.SessionID).Scan(&maxOrder)
	nextOrder := maxOrder + 1
	_, err := tx.Exec(`
INSERT INTO items(id, session_id, turn_id, kind, status, payload, seq_order, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		it.ID, it.SessionID, it.TurnID, string(it.Kind), it.Status, string(it.Payload),
		nextOrder, it.CreatedAt.UnixMilli(), it.UpdatedAt.UnixMilli(),
	)
	return nextOrder, err
}

func appendEventTx(tx *sql.Tx, sessionID, turnID, itemID string, kind protocol.EventKind, payload json.RawMessage, now time.Time) (protocol.SessionEvent, error) {
	return appendEventWithTouchTx(tx, sessionID, turnID, itemID, kind, payload, now, true)
}

func appendEventWithTouchTx(tx *sql.Tx, sessionID, turnID, itemID string, kind protocol.EventKind, payload json.RawMessage, now time.Time, touchUpdatedAt bool) (protocol.SessionEvent, error) {
	var lastSeq int64
	if err := tx.QueryRow(`SELECT last_seq FROM sessions WHERE id = ?`, sessionID).Scan(&lastSeq); err != nil {
		return protocol.SessionEvent{}, err
	}
	nextSeq := lastSeq + 1
	if len(payload) == 0 {
		payload = json.RawMessage(`{}`)
	}
	if _, err := tx.Exec(
		`INSERT INTO events(session_id, seq, turn_id, item_id, kind, payload, schema_version, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		sessionID, nextSeq, turnID, itemID, string(kind), string(payload), protocol.EventSchemaV1, now.UnixMilli(),
	); err != nil {
		return protocol.SessionEvent{}, err
	}
	var updateErr error
	if touchUpdatedAt {
		_, updateErr = tx.Exec(
			`UPDATE sessions SET last_seq = ?, updated_at = ? WHERE id = ?`,
			nextSeq, now.UnixMilli(), sessionID,
		)
	} else {
		_, updateErr = tx.Exec(
			`UPDATE sessions SET last_seq = ? WHERE id = ?`,
			nextSeq, sessionID,
		)
	}
	if updateErr != nil {
		return protocol.SessionEvent{}, updateErr
	}
	return protocol.SessionEvent{
		SessionID:     sessionID,
		Seq:           nextSeq,
		TurnID:        turnID,
		ItemID:        itemID,
		Kind:          kind,
		Payload:       payload,
		SchemaVersion: protocol.EventSchemaV1,
		Timestamp:     now,
	}, nil
}

func marshalItem(it protocol.Item) json.RawMessage {
	b, _ := json.Marshal(it)
	return b
}

func hashRequest(v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// RecordContextUsage updates the session snapshot and event stream atomically
// without treating a measurement as user activity.
func (s *Store) RecordContextUsage(sessionID, turnID, model string, usage protocol.ContextUsage) (protocol.SessionEvent, error) {
	var zero protocol.SessionEvent
	if !usage.Valid() && usage != (protocol.ContextUsage{}) {
		return zero, errors.New("invalid context usage")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return zero, err
	}
	defer tx.Rollback()
	// Pi can compact after completion. Only the newest turn of this model
	// may report, even when an older asynchronous request finishes later.
	res, err := tx.Exec(`UPDATE sessions SET context_tokens=?, context_window=?
	WHERE id=? AND model=? AND ? = (SELECT CASE WHEN provider=sessions.provider THEN id END
	FROM turns WHERE session_id=sessions.id ORDER BY rowid DESC LIMIT 1)`,
		usage.Tokens, usage.Window, sessionID, model, turnID)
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
	payload, err := json.Marshal(usage)
	if err != nil {
		return zero, err
	}
	ev, err := appendEventWithTouchTx(tx, sessionID, turnID, "", protocol.EventContextUsage, payload, time.Now().UTC(), false)
	if err != nil {
		return zero, err
	}
	return ev, tx.Commit()
}
