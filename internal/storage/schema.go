package storage

import (
	"database/sql"
	_ "embed"
	"fmt"
)

const schemaVersion = 21
const historySQL = `
CREATE TABLE history_versions(session_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE, seq INTEGER NOT NULL);
CREATE TABLE native_turns(turn_id TEXT PRIMARY KEY REFERENCES turns(id) ON DELETE CASCADE, thread TEXT NOT NULL, cursor TEXT NOT NULL, seen INTEGER NOT NULL, replacement TEXT UNIQUE REFERENCES turns(id) ON DELETE SET NULL);
CREATE TABLE rewind_points(session_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE, state TEXT NOT NULL);
CREATE TABLE hidden_turns(turn_id TEXT PRIMARY KEY REFERENCES turns(id) ON DELETE CASCADE, pending INTEGER NOT NULL);
CREATE VIEW visible_items AS SELECT * FROM items WHERE NOT EXISTS(SELECT 1 FROM hidden_turns WHERE hidden_turns.turn_id=items.turn_id);
`

const migrateV18ToV19SQL = `
CREATE INDEX IF NOT EXISTS idx_turns_session_state_created ON turns(session_id, state, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_items_session_turn_order ON items(session_id, turn_id, seq_order);
CREATE INDEX IF NOT EXISTS idx_approvals_turn_status ON approvals(turn_id, status);
`

const migrateV20ToV21SQL = `
ALTER TABLE sessions ADD COLUMN context_detail TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN cache_tokens INTEGER;
ALTER TABLE sessions ADD COLUMN cache_touched_at INTEGER;
ALTER TABLE turns ADD COLUMN usage_json TEXT NOT NULL DEFAULT '';
`

//go:embed schema.sql
var schemaSQL string

func prepareSchema(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin schema check: %w", err)
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	var empty bool
	if err := tx.QueryRow("SELECT NOT EXISTS (SELECT 1 FROM sqlite_schema)").Scan(&empty); err != nil {
		return fmt.Errorf("inspect schema: %w", err)
	}
	switch {
	case empty && version == 0:
		if _, err := tx.Exec(schemaSQL + historySQL); err != nil {
			return fmt.Errorf("create schema: %w", err)
		}
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", schemaVersion)); err != nil {
			return fmt.Errorf("set schema version: %w", err)
		}
	case !empty && (version == 18 || version == 19):
		if _, err := tx.Exec(migrateV18ToV19SQL + historySQL + migrateV20ToV21SQL); err != nil {
			return fmt.Errorf("migrate schema v%d to v%d: %w", version, schemaVersion, err)
		}
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", schemaVersion)); err != nil {
			return fmt.Errorf("set schema version: %w", err)
		}
	case !empty && version == 20:
		if _, err := tx.Exec(migrateV20ToV21SQL); err != nil {
			return fmt.Errorf("migrate schema v%d to v%d: %w", version, schemaVersion, err)
		}
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", schemaVersion)); err != nil {
			return fmt.Errorf("set schema version: %w", err)
		}
	case empty || version != schemaVersion:
		return fmt.Errorf("unsupported database schema version %d (expected %d); use a new data directory", version, schemaVersion)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit schema: %w", err)
	}
	// WAL is persistent. Only enable it after accepting the database.
	if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		return fmt.Errorf("enable WAL: %w", err)
	}
	return nil
}
