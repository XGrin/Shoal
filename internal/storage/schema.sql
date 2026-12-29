CREATE TABLE host_meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

CREATE TABLE workspaces (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL,
    root_path  TEXT NOT NULL UNIQUE,
    repo_meta  TEXT NOT NULL DEFAULT '',
    removed_at INTEGER,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    icon TEXT NOT NULL DEFAULT '',
    pi_trust TEXT NOT NULL DEFAULT ''
);

CREATE TABLE sessions (
    id                   TEXT PRIMARY KEY,
    workspace_id         TEXT NOT NULL REFERENCES workspaces(id) ON DELETE RESTRICT,
    provider             TEXT NOT NULL,
    provider_session_id  TEXT NOT NULL DEFAULT '',
    model                TEXT NOT NULL DEFAULT '',
    permission_mode      TEXT NOT NULL DEFAULT 'ask',
    reasoning_effort     TEXT NOT NULL DEFAULT '',
    title                TEXT NOT NULL,
    status               TEXT NOT NULL DEFAULT 'ready',
    last_seq             INTEGER NOT NULL DEFAULT 0,
    compacted_before_seq INTEGER NOT NULL DEFAULT 0,
    created_at           INTEGER NOT NULL,
    updated_at           INTEGER NOT NULL,
    cwd TEXT NOT NULL DEFAULT '',
    parent_session_id TEXT REFERENCES sessions(id) ON DELETE SET NULL,
    context_tokens INTEGER,
    context_window INTEGER NOT NULL DEFAULT 0,
    context_detail TEXT NOT NULL DEFAULT '',
    cache_tokens INTEGER,
    cache_touched_at INTEGER,
    side_parent_session_id TEXT REFERENCES sessions(id) ON DELETE SET NULL,
    github TEXT NOT NULL DEFAULT '[]'
);
CREATE INDEX idx_sessions_workspace_updated ON sessions(workspace_id, updated_at DESC);

CREATE TABLE turns (
    id           TEXT PRIMARY KEY,
    session_id   TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    state        TEXT NOT NULL,
    request_id   TEXT NOT NULL DEFAULT '',
    error        TEXT NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL,
    completed_at INTEGER,
    provider TEXT NOT NULL DEFAULT '',
    context_before_order INTEGER NOT NULL DEFAULT 0,
    subagents_stopped INTEGER NOT NULL DEFAULT 0,
    usage_json TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_turns_session_created ON turns(session_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_turns_session_state_created ON turns(session_id, state, created_at DESC);

CREATE TABLE items (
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
CREATE INDEX idx_items_session_order ON items(session_id, seq_order ASC);
CREATE INDEX IF NOT EXISTS idx_items_session_turn_order ON items(session_id, turn_id, seq_order);

CREATE TABLE events (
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

CREATE TABLE approvals (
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
CREATE INDEX idx_approvals_session_status ON approvals(session_id, status);
CREATE INDEX IF NOT EXISTS idx_approvals_turn_status ON approvals(turn_id, status);

CREATE TABLE request_dedup (
    client_id    TEXT NOT NULL,
    request_id   TEXT NOT NULL,
    request_hash TEXT NOT NULL,
    status       TEXT NOT NULL,
    result_json  TEXT NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL,
    PRIMARY KEY (client_id, request_id)
);

CREATE TABLE credentials (
    id              TEXT PRIMARY KEY,
    label           TEXT NOT NULL,
    token_hash      TEXT NOT NULL UNIQUE,
    terminal_enabled INTEGER NOT NULL DEFAULT 0,
    revoked_at      INTEGER,
    created_at      INTEGER NOT NULL
);

CREATE TABLE provider_threads (
    session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    provider TEXT NOT NULL,
    native_id TEXT NOT NULL,
    seen_order INTEGER NOT NULL DEFAULT 0,
    seen_delegations INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (session_id, provider)
);

CREATE TABLE subagent_tasks (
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
CREATE INDEX idx_sessions_side_parent ON sessions(side_parent_session_id, updated_at DESC);
CREATE INDEX idx_sessions_parent ON sessions(parent_session_id, updated_at DESC);

CREATE TABLE attachments (
    turn_id TEXT NOT NULL REFERENCES turns(id) ON DELETE CASCADE,
    position INTEGER NOT NULL,
    name TEXT NOT NULL,
    mime TEXT NOT NULL,
    size INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (turn_id, position)
);

CREATE TABLE attachment_chunks (
    turn_id TEXT NOT NULL,
    position INTEGER NOT NULL,
    part INTEGER NOT NULL,
    data BLOB NOT NULL,
    PRIMARY KEY (turn_id, position, part),
    FOREIGN KEY (turn_id, position) REFERENCES attachments(turn_id, position) ON DELETE CASCADE
) WITHOUT ROWID;
