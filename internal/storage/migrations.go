package storage

import (
	"database/sql"
	"fmt"
	"time"
)

type migration struct {
	version int
	name    string
	sql     string
}

var migrations = []migration{
	{
		version: 1,
		name:    "initial_engine_schema",
		sql: `
CREATE TABLE IF NOT EXISTS host_meta (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS workspaces (
	id         TEXT PRIMARY KEY,
	name       TEXT NOT NULL,
	root_path  TEXT NOT NULL UNIQUE,
	repo_meta  TEXT NOT NULL DEFAULT '',
	removed_at INTEGER,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS sessions (
	id                   TEXT PRIMARY KEY,
	workspace_id         TEXT NOT NULL REFERENCES workspaces(id) ON DELETE RESTRICT,
	provider             TEXT NOT NULL,
	provider_session_id  TEXT NOT NULL DEFAULT '',
	model                TEXT NOT NULL DEFAULT '',
	permission_mode      TEXT NOT NULL DEFAULT 'ask',
	title                TEXT NOT NULL,
	status               TEXT NOT NULL DEFAULT 'ready',
	last_seq             INTEGER NOT NULL DEFAULT 0,
	compacted_before_seq INTEGER NOT NULL DEFAULT 0,
	created_at           INTEGER NOT NULL,
	updated_at           INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sessions_workspace_updated ON sessions(workspace_id, updated_at DESC);

CREATE TABLE IF NOT EXISTS turns (
	id           TEXT PRIMARY KEY,
	session_id   TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	state        TEXT NOT NULL,
	request_id   TEXT NOT NULL DEFAULT '',
	error        TEXT NOT NULL DEFAULT '',
	created_at   INTEGER NOT NULL,
	updated_at   INTEGER NOT NULL,
	completed_at INTEGER
);
CREATE INDEX IF NOT EXISTS idx_turns_session_created ON turns(session_id, created_at DESC);

CREATE TABLE IF NOT EXISTS items (
	id         TEXT PRIMARY KEY,
	session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	turn_id    TEXT NOT NULL DEFAULT '',
	kind       TEXT NOT NULL,
	status     TEXT NOT NULL DEFAULT '',
	payload    TEXT NOT NULL,
	seq_order  INTEGER NOT NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_items_session_order ON items(session_id, seq_order ASC);

CREATE TABLE IF NOT EXISTS events (
	session_id     TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	seq            INTEGER NOT NULL,
	turn_id        TEXT NOT NULL DEFAULT '',
	item_id        TEXT NOT NULL DEFAULT '',
	kind           TEXT NOT NULL,
	payload        TEXT NOT NULL,
	schema_version INTEGER NOT NULL,
	created_at     INTEGER NOT NULL,
	PRIMARY KEY (session_id, seq)
);

CREATE TABLE IF NOT EXISTS approvals (
	id                   TEXT PRIMARY KEY,
	session_id           TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	turn_id              TEXT NOT NULL REFERENCES turns(id) ON DELETE CASCADE,
	provider_correlation TEXT NOT NULL DEFAULT '',
	tool_name            TEXT NOT NULL DEFAULT '',
	command              TEXT NOT NULL DEFAULT '',
	reason               TEXT NOT NULL DEFAULT '',
	risk                 TEXT NOT NULL DEFAULT 'medium',
	status               TEXT NOT NULL DEFAULT 'pending',
	created_at           INTEGER NOT NULL,
	resolved_at          INTEGER
);
CREATE INDEX IF NOT EXISTS idx_approvals_session_status ON approvals(session_id, status);

CREATE TABLE IF NOT EXISTS request_dedup (
	client_id    TEXT NOT NULL,
	request_id   TEXT NOT NULL,
	request_hash TEXT NOT NULL,
	status       TEXT NOT NULL,
	result_json  TEXT NOT NULL DEFAULT '',
	created_at   INTEGER NOT NULL,
	PRIMARY KEY (client_id, request_id)
);

CREATE TABLE IF NOT EXISTS credentials (
	id         TEXT PRIMARY KEY,
	label      TEXT NOT NULL,
	token_hash TEXT NOT NULL UNIQUE,
	revoked_at INTEGER,
	created_at INTEGER NOT NULL
);
`,
	},
}

func runMigrations(db *sql.DB) error {
	if _, err := db.Exec(`
CREATE TABLE IF NOT EXISTS schema_migrations (
	version    INTEGER PRIMARY KEY,
	name       TEXT NOT NULL,
	applied_at INTEGER NOT NULL
);`); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}

	for _, m := range migrations {
		var exists int
		err := db.QueryRow(`SELECT 1 FROM schema_migrations WHERE version = ?`, m.version).Scan(&exists)
		if err == nil {
			continue
		}
		if err != sql.ErrNoRows {
			return fmt.Errorf("check migration %d: %w", m.version, err)
		}

		tx, err := db.Begin()
		if err != nil {
			return fmt.Errorf("begin migration %d: %w", m.version, err)
		}
		if _, err := tx.Exec(m.sql); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("apply migration %d (%s): %w", m.version, m.name, err)
		}
		if _, err := tx.Exec(
			`INSERT INTO schema_migrations(version, name, applied_at) VALUES (?, ?, ?)`,
			m.version, m.name, time.Now().UnixMilli(),
		); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("record migration %d: %w", m.version, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit migration %d: %w", m.version, err)
		}
	}
	return nil
}
