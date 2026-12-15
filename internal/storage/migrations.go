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
	apply   func(*sql.Tx) error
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
	{
		version: 2,
		name:    "provider_threads",
		sql: `
ALTER TABLE turns ADD COLUMN provider TEXT NOT NULL DEFAULT '';
UPDATE turns SET provider = (SELECT provider FROM sessions WHERE id = turns.session_id);
CREATE TABLE provider_threads (
	session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	provider TEXT NOT NULL,
	native_id TEXT NOT NULL,
	seen_order INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (session_id, provider)
);
INSERT INTO provider_threads(session_id, provider, native_id, seen_order)
SELECT id, provider, provider_session_id,
       (SELECT COALESCE(MAX(seq_order), 0) FROM items WHERE session_id = sessions.id)
FROM sessions WHERE provider_session_id <> '';
`,
	},
	{
		version: 3,
		name:    "session_location",
		sql:     `ALTER TABLE sessions ADD COLUMN cwd TEXT NOT NULL DEFAULT '';`,
	},
	{
		version: 4,
		name:    "session_delegation",
		sql:     `ALTER TABLE sessions ADD COLUMN parent_session_id TEXT REFERENCES sessions(id) ON DELETE SET NULL;`,
	},
	{
		version: 5,
		name:    "delegation_context_checkpoints",
		sql: `
ALTER TABLE turns ADD COLUMN context_before_order INTEGER NOT NULL DEFAULT 0;
ALTER TABLE provider_threads ADD COLUMN seen_delegations INTEGER NOT NULL DEFAULT 0;`,
	},
	{
		version: 6,
		name:    "subagent_tasks",
		sql: `
ALTER TABLE turns ADD COLUMN subagents_stopped INTEGER NOT NULL DEFAULT 0;
` + subagentSchema,
	},
	{version: 7, name: "subagent_stop_and_history", apply: upgradeSubagentTasks},
	{version: 8, name: "session_context_usage", sql: `ALTER TABLE sessions ADD COLUMN context_tokens INTEGER;
	ALTER TABLE sessions ADD COLUMN context_window INTEGER NOT NULL DEFAULT 0;`},
	{version: 9, name: "workspace_icon", sql: `ALTER TABLE workspaces ADD COLUMN icon TEXT NOT NULL DEFAULT '';`},
	{
		version: 10,
		name:    "session_side_parent",
		sql: `
ALTER TABLE sessions ADD COLUMN side_parent_session_id TEXT REFERENCES sessions(id) ON DELETE SET NULL;
CREATE INDEX idx_sessions_side_parent ON sessions(side_parent_session_id, updated_at DESC);`,
	},
	{version: 11, name: "session_parent_index", sql: `CREATE INDEX idx_sessions_parent ON sessions(parent_session_id, updated_at DESC);`},
	{version: 12, name: "session_github", sql: `ALTER TABLE sessions ADD COLUMN github TEXT NOT NULL DEFAULT '[]';`},
	{version: 13, name: "message_attachments", sql: `CREATE TABLE attachments (
		turn_id TEXT NOT NULL REFERENCES turns(id) ON DELETE CASCADE,
		position INTEGER NOT NULL,
		name TEXT NOT NULL,
		mime TEXT NOT NULL,
		data BLOB NOT NULL,
		PRIMARY KEY (turn_id, position)
	);`},
	{version: 14, name: "bounded_attachment_chunks", sql: `
 ALTER TABLE attachments ADD COLUMN size INTEGER NOT NULL DEFAULT 0;
 UPDATE attachments SET size=length(data);
 CREATE TABLE attachment_chunks(
 turn_id TEXT NOT NULL,position INTEGER NOT NULL,part INTEGER NOT NULL,data BLOB NOT NULL,
 PRIMARY KEY(turn_id,position,part),
 FOREIGN KEY(turn_id,position) REFERENCES attachments(turn_id,position) ON DELETE CASCADE
 ) WITHOUT ROWID;
 WITH RECURSIVE parts(turn_id,position,part,size) AS (
 SELECT turn_id,position,0,size FROM attachments WHERE size>0
 UNION ALL SELECT turn_id,position,part+1,size FROM parts WHERE (part+1)*262144<size)
 INSERT INTO attachment_chunks SELECT p.turn_id,p.position,p.part,substr(a.data,p.part*262144+1,262144)
 FROM parts p JOIN attachments a USING(turn_id,position);
 ALTER TABLE attachments DROP COLUMN data;`},
	{version: 15, name: "workspace_pi_trust", sql: `ALTER TABLE workspaces ADD COLUMN pi_trust TEXT NOT NULL DEFAULT '';`},
}

const subagentSchema = `CREATE TABLE subagent_tasks (
	child_session_id TEXT PRIMARY KEY,
	child_turn_id TEXT NOT NULL,
	parent_session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	parent_turn_id TEXT NOT NULL REFERENCES turns(id) ON DELETE CASCADE,
	item_id TEXT NOT NULL REFERENCES items(id) ON DELETE CASCADE,
	outcome TEXT NOT NULL DEFAULT '',
	reply TEXT NOT NULL DEFAULT '',
	delivered_turn_id TEXT,
	dismissed INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX idx_subagent_tasks_parent ON subagent_tasks(parent_session_id, dismissed, delivered_turn_id);
CREATE UNIQUE INDEX idx_subagent_tasks_child_turn ON subagent_tasks(child_turn_id);
`

// Early v6 databases predate the stop flag and cascaded child turn deletion
// into the parent's task history. Keep existing stop decisions intact.
func upgradeSubagentTasks(tx *sql.Tx) error {
	var hasStop, childFK bool
	err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('turns') WHERE name='subagents_stopped'),
 EXISTS(SELECT 1 FROM pragma_foreign_key_list('subagent_tasks') WHERE "from"='child_turn_id')`).Scan(&hasStop, &childFK)
	if err != nil {
		return err
	}
	if !hasStop {
		if _, err := tx.Exec("ALTER TABLE turns ADD COLUMN subagents_stopped INTEGER NOT NULL DEFAULT 0"); err != nil {
			return err
		}
	}
	if childFK {
		_, err = tx.Exec(`ALTER TABLE subagent_tasks RENAME TO subagent_tasks_v6;
 DROP INDEX IF EXISTS idx_subagent_tasks_parent;
 DROP INDEX IF EXISTS idx_subagent_tasks_child_turn;` + subagentSchema + `
 INSERT INTO subagent_tasks(child_session_id,child_turn_id,parent_session_id,parent_turn_id,item_id,outcome,reply,delivered_turn_id,dismissed)
 SELECT child_session_id,child_turn_id,parent_session_id,parent_turn_id,item_id,outcome,reply,delivered_turn_id,dismissed FROM subagent_tasks_v6;
 DROP TABLE subagent_tasks_v6;`)
		return err
	}
	_, err = tx.Exec("CREATE UNIQUE INDEX IF NOT EXISTS idx_subagent_tasks_child_turn ON subagent_tasks(child_turn_id)")
	return err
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
		if m.apply != nil {
			err = m.apply(tx)
		} else {
			_, err = tx.Exec(m.sql)
		}
		if err != nil {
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
