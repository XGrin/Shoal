package storage

import (
	"database/sql"
	_ "embed"
	"fmt"
)

const schemaVersion = 19

const migrateV18ToV19SQL = `
CREATE INDEX IF NOT EXISTS idx_turns_session_state_created ON turns(session_id, state, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_items_session_turn_order ON items(session_id, turn_id, seq_order);
CREATE INDEX IF NOT EXISTS idx_approvals_turn_status ON approvals(turn_id, status);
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
		if _, err := tx.Exec(schemaSQL); err != nil {
			return fmt.Errorf("create schema: %w", err)
		}
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", schemaVersion)); err != nil {
			return fmt.Errorf("set schema version: %w", err)
		}
	case !empty && version == 18:
		if _, err := tx.Exec(migrateV18ToV19SQL); err != nil {
			return fmt.Errorf("migrate schema v18 to v%d: %w", schemaVersion, err)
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
