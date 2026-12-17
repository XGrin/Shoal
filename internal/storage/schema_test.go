package storage

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRejectOtherSchemaWithoutChangingFile(t *testing.T) {
	for _, ddl := range []string{"CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY, name TEXT, applied_at INTEGER); INSERT INTO schema_migrations VALUES (15,'existing',1)", "PRAGMA user_version=999"} {
		path := filepath.Join(t.TempDir(), "engine.db")
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(ddl); err != nil {
			t.Fatal(err)
		}
		if err = db.Close(); err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		st, err := Open(path)
		if err == nil {
			st.Close()
			t.Error("accepted incompatible database")
		} else if !strings.Contains(err.Error(), "schema version") {
			t.Error(err)
		}
		after, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(before, after) {
			t.Errorf("database changed: %v", err)
		}
	}
}
