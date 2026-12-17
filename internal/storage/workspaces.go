package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/google/uuid"
)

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
