package storage

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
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

func TestMigrateSchemaV18ToCurrent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine-v18.db")

	// Build a realistic v18 database by stripping the three v19 composite indexes and v21 columns from schemaSQL.
	v18Schema := strings.ReplaceAll(schemaSQL, "\r\n", "\n")
	for _, stmt := range []string{
		"CREATE INDEX IF NOT EXISTS idx_turns_session_state_created ON turns(session_id, state, created_at DESC);",
		"CREATE INDEX IF NOT EXISTS idx_items_session_turn_order ON items(session_id, turn_id, seq_order);",
		"CREATE INDEX IF NOT EXISTS idx_approvals_turn_status ON approvals(turn_id, status);",
		"    context_detail TEXT NOT NULL DEFAULT '',\n",
		"    cache_tokens INTEGER,\n",
		"    cache_touched_at INTEGER,\n",
		",\n    usage_json TEXT NOT NULL DEFAULT ''",
	} {
		if !strings.Contains(v18Schema, stmt) {
			t.Fatalf("expected schema.sql to contain %q", stmt)
		}
		v18Schema = strings.ReplaceAll(v18Schema, stmt, "")
	}

	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	if _, err := raw.Exec(v18Schema); err != nil {
		_ = raw.Close()
		t.Fatalf("exec v18 schema: %v", err)
	}
	if _, err := raw.Exec("PRAGMA user_version = 18"); err != nil {
		_ = raw.Close()
		t.Fatalf("set user_version=18: %v", err)
	}
	nowMS := time.Now().UTC().UnixMilli()
	if _, err := raw.Exec(`INSERT INTO workspaces(id, name, root_path, created_at, updated_at) VALUES ('ws-1', 'Repo', '/tmp/repo', ?, ?)`, nowMS, nowMS); err != nil {
		_ = raw.Close()
		t.Fatalf("seed workspace: %v", err)
	}
	if _, err := raw.Exec(`INSERT INTO sessions(id, workspace_id, provider, title, created_at, updated_at) VALUES ('sess-1', 'ws-1', 'codex', 'Existing', ?, ?)`, nowMS, nowMS); err != nil {
		_ = raw.Close()
		t.Fatalf("seed session: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close raw db: %v", err)
	}

	// Open migrates v18 -> v19 in place.
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open v18 db: %v", err)
	}

	var version int
	if err := st.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		_ = st.Close()
		t.Fatalf("read user_version: %v", err)
	}
	if version != schemaVersion {
		_ = st.Close()
		t.Fatalf("expected current schema version after migration, got %d", version)
	}

	expectedIndexes := []string{
		"idx_turns_session_created",
		"idx_turns_session_state_created",
		"idx_items_session_order",
		"idx_items_session_turn_order",
		"idx_approvals_session_status",
		"idx_approvals_turn_status",
	}
	for _, idx := range expectedIndexes {
		var name string
		err := st.db.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'index' AND name = ?`, idx).Scan(&name)
		if err != nil {
			_ = st.Close()
			t.Fatalf("expected index %q to exist after migration: %v", idx, err)
		}
	}

	sessions, err := st.ListSessionsByParams(protocol.SessionListParams{WorkspaceID: "ws-1"})
	if err != nil {
		_ = st.Close()
		t.Fatalf("ListSessionsByParams after migration: %v", err)
	}
	if len(sessions) != 1 || sessions[0].ID != "sess-1" || sessions[0].Title != "Existing" {
		_ = st.Close()
		t.Fatalf("expected existing session preserved, got %+v", sessions)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("close migrated store: %v", err)
	}

	// Reopening the migrated v19 database should succeed cleanly.
	st2, err := Open(path)
	if err != nil {
		t.Fatalf("reopen v19 db: %v", err)
	}
	_ = st2.Close()
}

func TestQueryPlansUseCompositeIndexes(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "plans.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	explain := func(query string, args ...any) []string {
		t.Helper()
		rows, err := st.db.Query("EXPLAIN QUERY PLAN "+query, args...)
		if err != nil {
			t.Fatalf("EXPLAIN QUERY PLAN failed: %v\nquery: %s", err, query)
		}
		defer rows.Close()
		var details []string
		for rows.Next() {
			var id, parent, notused int
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
				t.Fatalf("scan plan: %v", err)
			}
			details = append(details, detail)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("rows err: %v", err)
		}
		return details
	}

	const listSelectPrefix = `
SELECT
	s.id, s.workspace_id, s.cwd, COALESCE(s.parent_session_id, ''), COALESCE(s.side_parent_session_id, ''), s.provider, s.provider_session_id,
	s.model, s.permission_mode, s.reasoning_effort, s.title, s.status, s.last_seq, s.created_at, s.updated_at, s.context_tokens, s.context_window, s.github,
	COALESCE(t.id, ''),
	COALESCE(t.state, ''),
	EXISTS (SELECT 1 FROM subagent_tasks d WHERE d.parent_session_id = s.id AND d.dismissed = 0 AND d.delivered_turn_id IS NULL)
FROM sessions s
LEFT JOIN turns t ON t.id = (
	SELECT t2.id FROM turns t2
	WHERE t2.session_id = s.id AND t2.state IN (?, ?, ?)
	ORDER BY +t2.created_at DESC
	LIMIT 1
)`

	cases := []struct {
		name          string
		query         string
		args          []any
		wantIndex     string
		forbidScanTbl []string
	}{
		{
			name:          "ListSessionsByParams/workspace",
			query:         listSelectPrefix + ` WHERE s.workspace_id = ? AND s.side_parent_session_id IS NULL ORDER BY s.updated_at DESC LIMIT ? OFFSET ?`,
			args:          []any{"accepted", "running", "awaiting_user", "ws-1", 100, 0},
			wantIndex:     "idx_turns_session_state_created",
			forbidScanTbl: []string{"turns", "t", "t2", "approvals", "items"},
		},
		{
			name:          "ListSessionsByParams/side_parent",
			query:         listSelectPrefix + ` WHERE (s.side_parent_session_id = ? OR s.parent_session_id = ?) ORDER BY s.updated_at DESC, s.id DESC LIMIT ? OFFSET ?`,
			args:          []any{"accepted", "running", "awaiting_user", "sess-1", "sess-1", 100, 0},
			wantIndex:     "idx_turns_session_state_created",
			forbidScanTbl: []string{"turns", "t", "t2", "approvals", "items"},
		},
		{
			name:          "ListSessionsByParams/default",
			query:         listSelectPrefix + ` WHERE s.side_parent_session_id IS NULL ORDER BY s.updated_at DESC LIMIT ? OFFSET ?`,
			args:          []any{"accepted", "running", "awaiting_user", 100, 0},
			wantIndex:     "idx_turns_session_state_created",
			forbidScanTbl: []string{"turns", "t", "t2", "approvals", "items"},
		},
		{
			name: "getSessionTx/active_turn",
			query: `SELECT id, state FROM turns
				WHERE session_id = ? AND state IN (?, ?, ?)
				ORDER BY +created_at DESC LIMIT 1`,
			args:          []any{"sess-1", "accepted", "running", "awaiting_user"},
			wantIndex:     "idx_turns_session_state_created",
			forbidScanTbl: []string{"turns", "approvals", "items"},
		},
		{
			name: "resumeTurnAfterApprovalsTx",
			query: `UPDATE turns SET state = ?, updated_at = ? WHERE id = ? AND state = ?
				AND NOT EXISTS (SELECT 1 FROM approvals WHERE turn_id = ? AND status = ?)`,
			args:          []any{"running", int64(1), "turn-1", "awaiting_user", "turn-1", "pending"},
			wantIndex:     "idx_approvals_turn_status",
			forbidScanTbl: []string{"turns", "approvals", "items"},
		},
		{
			name: "updateSubagentTx/approvals",
			query: `SELECT id, COALESCE(NULLIF(command, ''), NULLIF(reason, ''), tool_name)
				FROM approvals WHERE turn_id = ? AND status = ? ORDER BY created_at, id LIMIT 1`,
			args:          []any{"turn-1", "pending"},
			wantIndex:     "idx_approvals_turn_status",
			forbidScanTbl: []string{"turns", "approvals", "items"},
		},
		{
			name: "updateSubagentTx/items",
			query: `SELECT substr(json_extract(payload, '$.text'), 1, 4096) FROM items
				WHERE session_id = ? AND turn_id = ? AND kind = ? AND status = 'completed'
				ORDER BY seq_order DESC LIMIT 1`,
			args:          []any{"sess-1", "turn-1", "assistant_message"},
			wantIndex:     "idx_items_session_turn_order",
			forbidScanTbl: []string{"turns", "approvals", "items"},
		},
		{
			name: "transitionTurnTx/completed_seen_order",
			query: `UPDATE provider_threads
				SET seen_order = (SELECT COALESCE(MAX(seq_order), seen_order) FROM items WHERE session_id = ? AND turn_id = ?),
					seen_delegations = MAX(seen_delegations, (SELECT context_before_order FROM turns WHERE id = ?))
				WHERE session_id = ? AND provider = (SELECT provider FROM turns WHERE id = ?)`,
			args:          []any{"sess-1", "turn-1", "turn-1", "sess-1", "turn-1"},
			wantIndex:     "idx_items_session_turn_order",
			forbidScanTbl: []string{"turns", "approvals", "items"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plan := explain(tc.query, tc.args...)
			joined := strings.Join(plan, "\n")
			if !strings.Contains(joined, tc.wantIndex) {
				t.Errorf("expected query plan to use index %q, got:\n%s", tc.wantIndex, joined)
			}
			for _, line := range plan {
				for _, tbl := range tc.forbidScanTbl {
					if strings.Contains(line, "SCAN "+tbl) {
						t.Errorf("unexpected SCAN on %q in query plan:\n%s", tbl, joined)
					}
				}
			}
		})
	}
}

func TestListSessionsByParamsActiveTurnAndIdleSemantics(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	ws, err := st.AddWorkspace("WS", "/tmp/ws-semantics", "git:main")
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	activeSess, err := st.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderCodex,
		Title:       "Active",
	})
	if err != nil {
		t.Fatalf("CreateSession active: %v", err)
	}
	idleSess, err := st.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderCodex,
		Title:       "Idle",
	})
	if err != nil {
		t.Fatalf("CreateSession idle: %v", err)
	}

	res, _, _, _, err := st.StartUserTurn("c1", protocol.TurnStartParams{
		SessionID: activeSess.ID,
		RequestID: "req-active",
		Input:     protocol.TurnInput{Text: "hello"},
	})
	if err != nil {
		t.Fatalf("StartUserTurn: %v", err)
	}
	if _, err := st.TransitionTurnTx(activeSess.ID, res.Turn.ID, protocol.TurnRunning, "", protocol.EventTurnStarted); err != nil {
		t.Fatalf("TransitionTurnTx: %v", err)
	}

	sessions, err := st.ListSessionsByParams(protocol.SessionListParams{WorkspaceID: ws.ID})
	if err != nil {
		t.Fatalf("ListSessionsByParams: %v", err)
	}
	if len(sessions) != 2 {
		t.Fatalf("expected 2 sessions, got %d", len(sessions))
	}
	byID := make(map[string]protocol.Session, len(sessions))
	for _, s := range sessions {
		byID[s.ID] = s
	}

	gotActive := byID[activeSess.ID]
	if gotActive.ActiveTurnID != res.Turn.ID || gotActive.ActiveTurnState != protocol.TurnRunning {
		t.Errorf("active session mismatch: got turn=%q state=%q, want turn=%q state=%q",
			gotActive.ActiveTurnID, gotActive.ActiveTurnState, res.Turn.ID, protocol.TurnRunning)
	}
	gotIdle := byID[idleSess.ID]
	if gotIdle.ActiveTurnID != "" || gotIdle.ActiveTurnState != "" || gotIdle.WaitingForSubagents {
		t.Errorf("idle session mismatch: got turn=%q state=%q waiting=%v",
			gotIdle.ActiveTurnID, gotIdle.ActiveTurnState, gotIdle.WaitingForSubagents)
	}
}

type seededBenchDB struct {
	store       *Store
	workspaceID string
	sessionID   string
	turnID      string
	approvalID  string
}

func seedMultiSessionBenchDB(b *testing.B) seededBenchDB {
	b.Helper()

	st, err := Open(filepath.Join(b.TempDir(), "bench.db"))
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	b.Cleanup(func() { _ = st.Close() })

	ws, err := st.AddWorkspace("BenchWS", "/tmp/bench-ws", "git:main")
	if err != nil {
		b.Fatalf("AddWorkspace: %v", err)
	}

	const (
		numSessions     = 50
		turnsPerSession = 40
		itemsPerTurn    = 10
		approvalsPerT   = 4
	)

	tx, err := st.db.Begin()
	if err != nil {
		b.Fatalf("begin seed tx: %v", err)
	}
	nowMS := time.Now().UTC().UnixMilli()

	var targetSessionID, targetTurnID, targetApprovalID string
	for sIdx := range numSessions {
		sessID := fmt.Sprintf("sess-%03d", sIdx)
		ts := nowMS + int64(sIdx)*1000
		if _, err := tx.Exec(`
INSERT INTO sessions(id, workspace_id, provider, title, status, last_seq, created_at, updated_at)
VALUES (?, ?, 'codex', ?, 'ready', 0, ?, ?)`,
			sessID, ws.ID, fmt.Sprintf("Session %d", sIdx), ts, ts,
		); err != nil {
			_ = tx.Rollback()
			b.Fatalf("insert session: %v", err)
		}
		if _, err := tx.Exec(`
INSERT INTO provider_threads(session_id, provider, native_id, seen_order, seen_delegations)
VALUES (?, 'codex', ?, 0, 0)`,
			sessID, fmt.Sprintf("native-%03d", sIdx),
		); err != nil {
			_ = tx.Rollback()
			b.Fatalf("insert provider_thread: %v", err)
		}

		seqOrder := 0
		for tIdx := range turnsPerSession {
			turnID := fmt.Sprintf("turn-%03d-%03d", sIdx, tIdx)
			turnTS := ts + int64(tIdx)*10
			state := string(protocol.TurnCompleted)
			var completedAt any = turnTS + 5
			if sIdx == numSessions-1 && tIdx == turnsPerSession-1 {
				state = string(protocol.TurnAwaitingUser)
				completedAt = nil
				targetSessionID = sessID
				targetTurnID = turnID
			}
			if _, err := tx.Exec(`
INSERT INTO turns(id, session_id, state, created_at, updated_at, completed_at, provider)
VALUES (?, ?, ?, ?, ?, ?, 'codex')`,
				turnID, sessID, state, turnTS, turnTS, completedAt,
			); err != nil {
				_ = tx.Rollback()
				b.Fatalf("insert turn: %v", err)
			}

			for iIdx := range itemsPerTurn {
				seqOrder++
				itemID := fmt.Sprintf("item-%03d-%03d-%02d", sIdx, tIdx, iIdx)
				if _, err := tx.Exec(`
INSERT INTO items(id, session_id, turn_id, kind, status, payload, seq_order, created_at, updated_at)
VALUES (?, ?, ?, 'assistant_message', 'completed', '{"text":"ok"}', ?, ?, ?)`,
					itemID, sessID, turnID, seqOrder, turnTS, turnTS,
				); err != nil {
					_ = tx.Rollback()
					b.Fatalf("insert item: %v", err)
				}
			}

			for aIdx := range approvalsPerT {
				apID := fmt.Sprintf("apr-%03d-%03d-%02d", sIdx, tIdx, aIdx)
				apStatus := string(protocol.ApprovalApproved)
				if sIdx == numSessions-1 && tIdx == turnsPerSession-1 && aIdx == approvalsPerT-1 {
					apStatus = string(protocol.ApprovalPending)
					targetApprovalID = apID
				}
				if _, err := tx.Exec(`
INSERT INTO approvals(id, session_id, turn_id, tool_name, command, status, created_at)
VALUES (?, ?, ?, 'bash', 'echo hi', ?, ?)`,
					apID, sessID, turnID, apStatus, turnTS,
				); err != nil {
					_ = tx.Rollback()
					b.Fatalf("insert approval: %v", err)
				}
				if apID == targetApprovalID {
					payload, err := json.Marshal(protocol.Approval{ID: apID, SessionID: sessID, TurnID: turnID, ToolName: "bash", Command: "echo hi", Risk: protocol.RiskRisky, Status: protocol.ApprovalPending, CreatedAt: time.UnixMilli(turnTS).UTC()})
					if err != nil {
						b.Fatal(err)
					}
					seqOrder++
					if _, err := tx.Exec(`
INSERT INTO items(id, session_id, turn_id, kind, status, payload, seq_order, created_at, updated_at)
VALUES (?, ?, ?, 'approval', 'pending', ?, ?, ?, ?)`,
						"item-"+apID, sessID, turnID, string(payload), seqOrder, turnTS, turnTS,
					); err != nil {
						_ = tx.Rollback()
						b.Fatalf("insert approval item: %v", err)
					}
				}
			}
		}
	}
	if err := tx.Commit(); err != nil {
		b.Fatalf("commit seed tx: %v", err)
	}

	return seededBenchDB{
		store:       st,
		workspaceID: ws.ID,
		sessionID:   targetSessionID,
		turnID:      targetTurnID,
		approvalID:  targetApprovalID,
	}
}

func BenchmarkListSessionsByParams(b *testing.B) {
	seeded := seedMultiSessionBenchDB(b)
	params := protocol.SessionListParams{
		WorkspaceID: seeded.workspaceID,
		Limit:       100,
	}

	b.ResetTimer()
	for b.Loop() {
		sessions, err := seeded.store.ListSessionsByParams(params)
		if err != nil {
			b.Fatalf("ListSessionsByParams: %v", err)
		}
		if len(sessions) != 50 {
			b.Fatalf("expected 50 sessions, got %d", len(sessions))
		}
	}
}

func BenchmarkResolveApprovalTx(b *testing.B) {
	seeded := seedMultiSessionBenchDB(b)
	itemID := "item-" + seeded.approvalID
	var pending string
	if err := seeded.store.db.QueryRow("SELECT payload FROM items WHERE id=?", itemID).Scan(&pending); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, _, err := seeded.store.ResolveApprovalTx("", "", seeded.sessionID, seeded.approvalID, true); err != nil {
			b.Fatalf("ResolveApprovalTx: %v", err)
		}
		b.StopTimer()
		if _, err := seeded.store.db.Exec(
			`UPDATE approvals SET status = ?, resolved_at = NULL WHERE id = ?`,
			string(protocol.ApprovalPending), seeded.approvalID,
		); err != nil {
			b.Fatalf("reset approval: %v", err)
		}
		if _, err := seeded.store.db.Exec("UPDATE items SET status=?,payload=? WHERE id=?", protocol.ApprovalPending, pending, itemID); err != nil {
			b.Fatal(err)
		}
		if _, err := seeded.store.db.Exec(
			`UPDATE turns SET state = ? WHERE id = ?`,
			string(protocol.TurnAwaitingUser), seeded.turnID,
		); err != nil {
			b.Fatalf("reset turn: %v", err)
		}
		b.StartTimer()
	}
}

func BenchmarkTransitionTurnTx(b *testing.B) {
	seeded := seedMultiSessionBenchDB(b)
	if _, err := seeded.store.db.Exec(
		`UPDATE turns SET state = ? WHERE id = ?`,
		string(protocol.TurnRunning), seeded.turnID,
	); err != nil {
		b.Fatalf("set turn running: %v", err)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := seeded.store.TransitionTurnTx(
			seeded.sessionID, seeded.turnID, protocol.TurnCompleted, "", protocol.EventTurnFinished,
		); err != nil {
			b.Fatalf("TransitionTurnTx: %v", err)
		}
		b.StopTimer()
		if _, err := seeded.store.db.Exec(
			`UPDATE turns SET state = ?, completed_at = NULL WHERE id = ?`,
			string(protocol.TurnRunning), seeded.turnID,
		); err != nil {
			b.Fatalf("reset turn: %v", err)
		}
		b.StartTimer()
	}
}
