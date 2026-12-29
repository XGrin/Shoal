package storage

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

func TestMigrateSchemaV20ToCurrent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine-v20.db")
	v20Schema := strings.ReplaceAll(schemaSQL, "\r\n", "\n")
	for _, stmt := range []string{
		"    context_detail TEXT NOT NULL DEFAULT '',\n",
		"    cache_tokens INTEGER,\n",
		"    cache_touched_at INTEGER,\n",
		",\n    usage_json TEXT NOT NULL DEFAULT ''",
	} {
		if !strings.Contains(v20Schema, stmt) {
			t.Fatalf("expected schema.sql to contain %q", stmt)
		}
		v20Schema = strings.ReplaceAll(v20Schema, stmt, "")
	}

	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	if _, err := raw.Exec(v20Schema + historySQL); err != nil {
		_ = raw.Close()
		t.Fatalf("exec v20 schema: %v", err)
	}
	if _, err := raw.Exec("PRAGMA user_version = 20"); err != nil {
		_ = raw.Close()
		t.Fatalf("set user_version=20: %v", err)
	}
	nowMS := time.Now().UTC().UnixMilli()
	if _, err := raw.Exec(`INSERT INTO workspaces(id, name, root_path, created_at, updated_at) VALUES ('ws-1', 'Repo', '/tmp/repo', ?, ?)`, nowMS, nowMS); err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	if _, err := raw.Exec(`INSERT INTO sessions(id, workspace_id, provider, title, created_at, updated_at) VALUES ('sess-1', 'ws-1', 'claude', 'Existing', ?, ?)`, nowMS, nowMS); err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open v20 db: %v", err)
	}
	defer st.Close()

	var version int
	if err := st.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != schemaVersion {
		t.Fatalf("user_version = %d, want %d", version, schemaVersion)
	}
	sess, err := st.GetSession("sess-1")
	if err != nil {
		t.Fatalf("GetSession after migration: %v", err)
	}
	if sess.ID != "sess-1" {
		t.Fatalf("unexpected session: %+v", sess)
	}
}

func TestContextUsageBreakdownCacheAndTurnUsagePersistence(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "engine.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	ws, err := st.AddWorkspace("Repo", t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	sess, err := st.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderClaude,
		Model:       "claude-sonnet-4-5",
		Title:       "Usage persistence",
	})
	if err != nil {
		t.Fatal(err)
	}
	started, _, _, _, err := st.StartUserTurn("cli-1", protocol.TurnStartParams{
		SessionID: sess.ID,
		Input:     protocol.TurnInput{Text: "analyze"},
	})
	if err != nil {
		t.Fatal(err)
	}

	touched := time.Now().UTC().Truncate(time.Millisecond)
	ctxUsage := protocol.ContextUsage{
		Tokens: protocol.Int64Ptr(128450),
		Window: 200000,
		LastCall: &protocol.TokenBreakdown{
			Input:      protocol.Int64Ptr(12400),
			CacheRead:  protocol.Int64Ptr(108200),
			CacheWrite: protocol.Int64Ptr(5120),
			Output:     protocol.Int64Ptr(2180),
			Reasoning:  protocol.Int64Ptr(550),
			Total:      protocol.Int64Ptr(128450),
		},
		CacheTokens:    protocol.Int64Ptr(113320),
		CacheTouchedAt: &touched,
		Definitions: &protocol.DefinitionsEstimate{
			EstimatedTokens: 8400,
			SkillCount:      4,
			MCPServerCount:  3,
		},
	}
	if _, err := st.RecordContextUsage(sess.ID, started.Turn.ID, sess.Model, ctxUsage); err != nil {
		t.Fatalf("RecordContextUsage: %v", err)
	}

	// A subsequent partial usage_update (tokens/window only) preserves cache_tokens and cache_touched_at.
	partial := protocol.ContextUsage{
		Tokens: protocol.Int64Ptr(130000),
		Window: 200000,
	}
	evPartial, err := st.RecordContextUsage(sess.ID, started.Turn.ID, sess.Model, partial)
	if err != nil {
		t.Fatalf("RecordContextUsage partial: %v", err)
	}
	if evPartial.Kind != protocol.EventContextUsage {
		t.Fatalf("unexpected event kind: %s", evPartial.Kind)
	}

	gotSess, err := st.GetSession(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotSess.Usage.Tokens == nil || *gotSess.Usage.Tokens != 130000 {
		t.Fatalf("expected tokens 130000, got %+v", gotSess.Usage)
	}
	if gotSess.Usage.CacheTokens == nil || *gotSess.Usage.CacheTokens != 113320 {
		t.Fatalf("expected preserved cache_tokens 113320, got %+v", gotSess.Usage.CacheTokens)
	}
	if gotSess.Usage.CacheTouchedAt == nil || !gotSess.Usage.CacheTouchedAt.Equal(touched) {
		t.Fatalf("expected preserved cache_touched_at %v, got %v", touched, gotSess.Usage.CacheTouchedAt)
	}

	// Re-record full breakdown and turn usage, then finish turn and reopen DB.
	if _, err := st.RecordContextUsage(sess.ID, started.Turn.ID, sess.Model, ctxUsage); err != nil {
		t.Fatal(err)
	}
	turnUsage := protocol.TurnUsage{
		Calls: 4,
		Tokens: protocol.TokenBreakdown{
			Input:      protocol.Int64Ptr(1420),
			CacheRead:  protocol.Int64Ptr(8960),
			CacheWrite: protocol.Int64Ptr(540),
			Output:     protocol.Int64Ptr(1100),
			Reasoning:  protocol.Int64Ptr(320),
			Total:      protocol.Int64Ptr(12340),
		},
		Models: []protocol.ModelUsage{
			{
				Model: "claude-sonnet-4-5",
				Role:  "primary",
				Calls: 3,
				Tokens: protocol.TokenBreakdown{
					Input:     protocol.Int64Ptr(1020),
					CacheRead: protocol.Int64Ptr(8000),
					Output:    protocol.Int64Ptr(780),
					Total:     protocol.Int64Ptr(9800),
				},
			},
			{
				Model: "claude-haiku-4-5",
				Role:  "subagent",
				Calls: 1,
				Tokens: protocol.TokenBreakdown{
					Input:     protocol.Int64Ptr(400),
					CacheRead: protocol.Int64Ptr(960),
					Output:    protocol.Int64Ptr(320),
					Total:     protocol.Int64Ptr(2540),
				},
			},
		},
	}
	tuEv, err := st.RecordTurnUsage(sess.ID, started.Turn.ID, turnUsage)
	if err != nil {
		t.Fatalf("RecordTurnUsage: %v", err)
	}
	if tuEv.Kind != protocol.EventTurnUsageUpdated || tuEv.TurnID != started.Turn.ID {
		t.Fatalf("unexpected turn usage event: %+v", tuEv)
	}
	if _, err := st.FinishTurnTx(sess.ID, started.Turn.ID, protocol.TurnCompleted, "", protocol.EventTurnFinished); err != nil {
		t.Fatalf("FinishTurnTx: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(dbPath)
	if err != nil {
		t.Fatalf("reopen db: %v", err)
	}
	defer reopened.Close()

	snap, err := reopened.GetSessionSnapshotWithParams(protocol.SessionGetParams{SessionID: sess.ID, Tail: true})
	if err != nil {
		t.Fatalf("GetSessionSnapshot: %v", err)
	}
	if !snap.Session.Usage.Equal(ctxUsage) {
		t.Fatalf("reopened context usage mismatch:\ngot:  %+v\nwant: %+v", snap.Session.Usage, ctxUsage)
	}
	if len(snap.Turns) != 1 || snap.Turns[0].Usage == nil || !snap.Turns[0].Usage.Equal(turnUsage) {
		t.Fatalf("reopened turn usage mismatch: %+v", snap.Turns)
	}

	// Explicit reset clears all context usage fields including cache_tokens / cache_touched_at.
	if _, err := reopened.RecordContextUsage(sess.ID, started.Turn.ID, sess.Model, protocol.ContextUsage{}); err != nil {
		t.Fatalf("reset context usage: %v", err)
	}
	afterReset, err := reopened.GetSession(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterReset.Usage != (protocol.ContextUsage{}) {
		t.Fatalf("expected empty ContextUsage after reset, got %+v", afterReset.Usage)
	}
}

func TestRewindReplacementClearsContextDetailAndCache(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "engine-rewind.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	ws, err := st.AddWorkspace("Repo", t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	sess, err := st.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderClaude,
		Model:       "claude-sonnet-4-6",
		Title:       "Rewind usage reset",
	})
	if err != nil {
		t.Fatal(err)
	}
	t1, _, _, _, err := st.StartUserTurn("cli-1", protocol.TurnStartParams{
		SessionID: sess.ID,
		Input:     protocol.TurnInput{Text: "first turn"},
	})
	if err != nil {
		t.Fatal(err)
	}
	touched := time.Now().UTC().Truncate(time.Millisecond)
	if _, err := st.RecordContextUsage(sess.ID, t1.Turn.ID, sess.Model, protocol.ContextUsage{
		Tokens: protocol.Int64Ptr(128450),
		Window: 200000,
		LastCall: &protocol.TokenBreakdown{
			Input:      protocol.Int64Ptr(12400),
			CacheRead:  protocol.Int64Ptr(108200),
			CacheWrite: protocol.Int64Ptr(5120),
			Output:     protocol.Int64Ptr(2180),
			Total:      protocol.Int64Ptr(128450),
		},
		CacheTokens:    protocol.Int64Ptr(113320),
		CacheTouchedAt: &touched,
		Definitions: &protocol.DefinitionsEstimate{
			EstimatedTokens: 8400,
			SkillCount:      4,
			MCPServerCount:  3,
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.FinishTurnTx(sess.ID, t1.Turn.ID, protocol.TurnCompleted, "", protocol.EventTurnFinished); err != nil {
		t.Fatal(err)
	}

	// Rewind to t1 and send a replacement turn (which runs finalizeHistory).
	h, err := st.History(sess.ID, t1.Turn.ID)
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if _, err := st.ChangeHistory(h, false, nil); err != nil {
		t.Fatalf("ChangeHistory: %v", err)
	}
	t2, _, _, _, err := st.StartUserTurn("cli-1", protocol.TurnStartParams{
		SessionID: sess.ID,
		Input:     protocol.TurnInput{Text: "replacement turn"},
	})
	if err != nil {
		t.Fatalf("StartUserTurn replacement: %v", err)
	}

	// Snapshot immediately after replacement must hold zero context detail or cache metadata.
	snap, err := st.GetSessionSnapshotWithParams(protocol.SessionGetParams{SessionID: sess.ID, Tail: true})
	if err != nil {
		t.Fatal(err)
	}
	if snap.Session.Usage != (protocol.ContextUsage{}) {
		t.Fatalf("expected empty ContextUsage after rewind replacement, got %+v", snap.Session.Usage)
	}

	// Reopen DB and verify recovery also has zero stale context detail or cache metadata.
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(dbPath)
	if err != nil {
		t.Fatalf("reopen db: %v", err)
	}
	defer reopened.Close()
	recovered, err := reopened.GetSession(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if recovered.Usage != (protocol.ContextUsage{}) {
		t.Fatalf("recovered session retained stale usage after rewind: %+v", recovered.Usage)
	}

	// A subsequent basic usage report (tokens/window only) must NOT inherit stale cache_tokens or cache_touched_at.
	if _, err := reopened.RecordContextUsage(sess.ID, t2.Turn.ID, sess.Model, protocol.ContextUsage{
		Tokens: protocol.Int64Ptr(4000),
		Window: 200000,
	}); err != nil {
		t.Fatalf("RecordContextUsage basic after rewind: %v", err)
	}
	afterBasic, err := reopened.GetSession(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterBasic.Usage.Tokens == nil || *afterBasic.Usage.Tokens != 4000 || afterBasic.Usage.Window != 200000 {
		t.Fatalf("unexpected basic usage after rewind: %+v", afterBasic.Usage)
	}
	if afterBasic.Usage.LastCall != nil || afterBasic.Usage.Definitions != nil || afterBasic.Usage.CacheTokens != nil || afterBasic.Usage.CacheTouchedAt != nil {
		t.Fatalf("basic usage after rewind inherited stale context detail or cache fields: %+v", afterBasic.Usage)
	}
}
