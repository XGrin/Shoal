package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

func TestQuerySearchAndReadSessionItems(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "engine.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer store.Close()

	wsAlpha, err := store.AddWorkspace("Alpha", filepath.Join(t.TempDir(), "alpha"), "")
	if err != nil {
		t.Fatalf("AddWorkspace alpha: %v", err)
	}
	wsBeta, err := store.AddWorkspace("Beta", filepath.Join(t.TempDir(), "beta"), "")
	if err != nil {
		t.Fatalf("AddWorkspace beta: %v", err)
	}

	s1, err := store.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: wsAlpha.ID,
		Provider:    protocol.ProviderPi,
		Title:       "Auth refactor plan",
	})
	if err != nil {
		t.Fatalf("CreateSession s1: %v", err)
	}
	s2, err := store.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: wsBeta.ID,
		Provider:    protocol.ProviderCodex,
		Title:       "Database migration notes",
	})
	if err != nil {
		t.Fatalf("CreateSession s2: %v", err)
	}
	child, err := store.CreateSession(protocol.SessionCreateParams{
		WorkspaceID:     wsAlpha.ID,
		ParentSessionID: s1.ID,
		Provider:        protocol.ProviderPi,
		Title:           "Subagent auth audit",
	})
	if err != nil {
		t.Fatalf("CreateSession child: %v", err)
	}

	appendMsg := func(sessionID, id string, kind protocol.ItemKind, text string) {
		t.Helper()
		payload, _ := json.Marshal(protocol.MessagePayload{Text: text})
		if _, err := store.UpsertItemAndEventTx(protocol.Item{
			ID:        id,
			SessionID: sessionID,
			Kind:      kind,
			Status:    "completed",
			Payload:   payload,
		}, protocol.EventMessageCompleted, nil); err != nil {
			t.Fatalf("append %s: %v", id, err)
		}
	}
	appendTool := func(sessionID, id, name, output string) {
		t.Helper()
		payload, _ := json.Marshal(protocol.ToolPayload{
			ToolCallID: id,
			Name:       name,
			Status:     "completed",
			Output:     output,
		})
		if _, err := store.UpsertItemAndEventTx(protocol.Item{
			ID:        id,
			SessionID: sessionID,
			Kind:      protocol.ItemToolCall,
			Status:    "completed",
			Payload:   payload,
		}, protocol.EventToolFinished, nil); err != nil {
			t.Fatalf("append tool %s: %v", id, err)
		}
	}

	// s1 timeline: pos 0=user, 1=tool, 2=assistant, 3=user, 4=assistant
	filesPayload, _ := json.Marshal(protocol.MessagePayload{Attachments: []string{"quarterly-report-Q3.pdf"}})
	appendMsg(s1.ID, "m0", protocol.ItemUserMessage, "How should we rotate JWT signing keys?")
	appendTool(s1.ID, "t1", "Read", "secret-tool-only-token")
	appendMsg(s1.ID, "m2", protocol.ItemAssistantMessage, "Use dual-key JWKS rollover with 24h overlap.")
	appendMsg(s1.ID, "m3", protocol.ItemUserMessage, "Any SQLite lock caveats?")
	appendMsg(s1.ID, "m4", protocol.ItemAssistantMessage, "Keep WAL mode enabled and keep write transactions short.")
	appendMsg(s2.ID, "b0", protocol.ItemUserMessage, "Check migration version 7")
	if _, err := store.UpsertItemAndEventTx(protocol.Item{
		ID: "b1", SessionID: s2.ID, Kind: protocol.ItemUserMessage, Status: "completed", Payload: filesPayload,
	}, protocol.EventMessageCompleted, nil); err != nil {
		t.Fatalf("append files-only message: %v", err)
	}
	appendMsg(child.ID, "c0", protocol.ItemAssistantMessage, "Subagent checked JWKS rotation.")

	// 1. QuerySessions excludes subagents by default and filters by project/workspace.
	sums, total, err := store.QuerySessions(SessionQuery{})
	if err != nil {
		t.Fatalf("QuerySessions: %v", err)
	}
	if total != 2 || len(sums) != 2 {
		t.Fatalf("expected 2 top-level sessions, got total=%d len=%d", total, len(sums))
	}
	allSums, allTotal, err := store.QuerySessions(SessionQuery{IncludeSubagents: true})
	if err != nil || allTotal != 3 || len(allSums) != 3 {
		t.Fatalf("IncludeSubagents expected 3, got total=%d len=%d err=%v", allTotal, len(allSums), err)
	}
	alphaSums, alphaTotal, err := store.QuerySessions(SessionQuery{Project: "alp"})
	if err != nil || alphaTotal != 1 || alphaSums[0].Session.ID != s1.ID || alphaSums[0].ItemCount != 5 || alphaSums[0].MessageCount != 4 {
		t.Fatalf("project filter mismatch: total=%d sums=%+v err=%v", alphaTotal, alphaSums, err)
	}

	// 2. SearchSessions matches decoded message text (not raw JSON keys or tool-only outputs).
	hits, hasMoreHits, err := store.SearchSessions(SessionSearchQuery{Query: "JWKS rollover"})
	if err != nil {
		t.Fatalf("SearchSessions: %v", err)
	}
	if hasMoreHits || len(hits) != 1 || hits[0].Summary.Session.ID != s1.ID {
		t.Fatalf("expected s1 hit for JWKS rollover, got hasMore=%v hits=%+v", hasMoreHits, hits)
	}
	if len(hits[0].Matches) != 1 || hits[0].Matches[0].ItemID != "m2" || hits[0].Matches[0].Position != 2 {
		t.Fatalf("expected canonical position 2 for m2, got %+v", hits[0].Matches)
	}
	// Early stop with has_more=true when limit=1 and multiple sessions match.
	limHits, limMore, err := store.SearchSessions(SessionSearchQuery{Query: "a", Limit: 1})
	if err != nil || len(limHits) != 1 || !limMore {
		t.Fatalf("expected limit=1 with hasMore=true, got len=%d hasMore=%v err=%v", len(limHits), limMore, err)
	}
	if toolHits, _, err := store.SearchSessions(SessionSearchQuery{Query: "secret-tool-only-token"}); err != nil || len(toolHits) != 0 {
		t.Fatalf("tool output should not match message search: hits=%+v err=%v", toolHits, err)
	}
	if jsonKeyHits, _, err := store.SearchSessions(SessionSearchQuery{Query: "user_message"}); err != nil || len(jsonKeyHits) != 0 {
		t.Fatalf("raw JSON/column values should not match message search: hits=%+v err=%v", jsonKeyHits, err)
	}

	// Attachment names are message data: a files-only message is found by its file name.
	if fileHits, _, err := store.SearchSessions(SessionSearchQuery{Query: "quarterly-report"}); err != nil || len(fileHits) != 1 || fileHits[0].Summary.Session.ID != s2.ID || len(fileHits[0].Matches) != 1 || fileHits[0].Matches[0].Text != "quarterly-report-Q3.pdf" {
		t.Fatalf("files-only message should match by attachment name: hits=%+v err=%v", fileHits, err)
	}

	// 3. ReadSessionItems: canonical positions in messages view vs activity view, forward + backward + tail + item_id.
	page1, err := store.ReadSessionItems(SessionReadQuery{SessionID: s1.ID, View: "messages", Limit: 2})
	if err != nil {
		t.Fatalf("ReadSessionItems page1: %v", err)
	}
	if page1.TotalItems != 5 || page1.ViewItems != 4 || !page1.HasMore || page1.HasMoreBefore {
		t.Fatalf("page1 metadata mismatch: %+v", page1)
	}
	if len(page1.Items) != 2 || page1.Items[0].Item.ID != "m0" || page1.Items[0].Position != 0 || page1.Items[1].Item.ID != "m2" || page1.Items[1].Position != 2 {
		t.Fatalf("page1 items mismatch: %+v", page1.Items)
	}

	after := page1.Items[1].Position
	page2, err := store.ReadSessionItems(SessionReadQuery{SessionID: s1.ID, View: "messages", AfterPosition: &after, Limit: 2})
	if err != nil {
		t.Fatalf("ReadSessionItems page2: %v", err)
	}
	if page2.HasMore || !page2.HasMoreBefore || len(page2.Items) != 2 || page2.Items[0].Item.ID != "m3" || page2.Items[1].Item.ID != "m4" {
		t.Fatalf("page2 mismatch: %+v", page2)
	}

	tailPage, err := store.ReadSessionItems(SessionReadQuery{SessionID: s1.ID, View: "messages", Tail: true, Limit: 2})
	if err != nil {
		t.Fatalf("ReadSessionItems tail: %v", err)
	}
	if tailPage.HasMore || !tailPage.HasMoreBefore || len(tailPage.Items) != 2 || tailPage.Items[0].Item.ID != "m3" || tailPage.Items[1].Item.ID != "m4" {
		t.Fatalf("tail mismatch: %+v", tailPage)
	}

	before := tailPage.Items[0].Position
	prevPage, err := store.ReadSessionItems(SessionReadQuery{SessionID: s1.ID, View: "messages", BeforePosition: &before, Limit: 2})
	if err != nil {
		t.Fatalf("ReadSessionItems before: %v", err)
	}
	if !prevPage.HasMore || prevPage.HasMoreBefore || len(prevPage.Items) != 2 || prevPage.Items[0].Item.ID != "m0" || prevPage.Items[1].Item.ID != "m2" {
		t.Fatalf("prevPage mismatch: %+v", prevPage)
	}

	// Activity view includes tool t1 at position 1, and item_id fetches it directly.
	actPage, err := store.ReadSessionItems(SessionReadQuery{SessionID: s1.ID, View: "activity", Limit: 10})
	if err != nil || len(actPage.Items) != 5 || actPage.Items[1].Item.ID != "t1" || actPage.Items[1].Position != 1 {
		t.Fatalf("activity view mismatch: %+v err=%v", actPage, err)
	}
	single, err := store.ReadSessionItems(SessionReadQuery{SessionID: s1.ID, ItemID: "t1"})
	if err != nil || len(single.Items) != 1 || single.Items[0].Position != 1 || single.Items[0].Item.Kind != protocol.ItemToolCall {
		t.Fatalf("item_id read mismatch: %+v err=%v", single, err)
	}
}

func TestQuerySessionsSQLFiltersAndPagination(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "engine.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer store.Close()

	wsAlpha, err := store.AddWorkspace("Alpha-Service", filepath.Join(t.TempDir(), "alpha-root"), "")
	if err != nil {
		t.Fatalf("AddWorkspace alpha: %v", err)
	}
	wsMunich, err := store.AddWorkspace("München-Core", filepath.Join(t.TempDir(), "munich-root"), "")
	if err != nil {
		t.Fatalf("AddWorkspace munich: %v", err)
	}

	sIdle, err := store.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: wsAlpha.ID, Provider: protocol.ProviderCodex, Title: "Idle session",
	})
	if err != nil {
		t.Fatalf("CreateSession idle: %v", err)
	}
	sRunning, err := store.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: wsAlpha.ID, Provider: protocol.ProviderCodex, Title: "Running session",
	})
	if err != nil {
		t.Fatalf("CreateSession running: %v", err)
	}
	sAwaiting, err := store.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: wsMunich.ID, Provider: protocol.ProviderPi, Title: "Awaiting user session",
	})
	if err != nil {
		t.Fatalf("CreateSession awaiting: %v", err)
	}
	sWaitingSub, err := store.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: wsMunich.ID, Provider: protocol.ProviderPi, Title: "Waiting subagents session",
	})
	if err != nil {
		t.Fatalf("CreateSession waiting_subagents: %v", err)
	}
	sScratch, err := store.CreateSessionAt(protocol.SessionCreateParams{
		Provider: protocol.ProviderPi, Title: "Scratch session",
	}, filepath.Join(t.TempDir(), "custom-cwd-dir"), filepath.Join(t.TempDir(), "scratch-root"))
	if err != nil {
		t.Fatalf("CreateSessionAt scratch: %v", err)
	}
	child, err := store.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: wsMunich.ID, ParentSessionID: sWaitingSub.ID, Provider: protocol.ProviderPi, Title: "Child subagent",
	})
	if err != nil {
		t.Fatalf("CreateSession child: %v", err)
	}

	// Deterministic updated_at timestamps (including a tie to verify id ASC tie-breaker).
	base := int64(1_700_000_000_000)
	ordered := []struct {
		id        string
		updatedAt int64
	}{
		{sIdle.ID, base + 1000},
		{sRunning.ID, base + 2000},
		{sAwaiting.ID, base + 3000},
		{sWaitingSub.ID, base + 3000}, // ties with sAwaiting; id ASC breaks ties
		{sScratch.ID, base + 4000},
		{child.ID, base + 5000},
	}
	for _, row := range ordered {
		if _, err := store.db.Exec(`UPDATE sessions SET updated_at = ? WHERE id = ?`, row.updatedAt, row.id); err != nil {
			t.Fatalf("set updated_at %s: %v", row.id, err)
		}
	}

	// Insert active turns for sRunning (latest is running over older accepted) and sAwaiting.
	if _, err := store.db.Exec(
		`INSERT INTO turns(id, session_id, state, created_at, updated_at) VALUES
		 ('turn-run-1', ?, 'accepted', ?, ?),
		 ('turn-run-2', ?, 'running', ?, ?),
		 ('turn-await', ?, 'awaiting_user', ?, ?),
		 ('turn-parent', ?, 'completed', ?, ?)`,
		sRunning.ID, base+10, base+10,
		sRunning.ID, base+20, base+20,
		sAwaiting.ID, base+30, base+30,
		sWaitingSub.ID, base+40, base+40,
	); err != nil {
		t.Fatalf("insert turns: %v", err)
	}
	// Insert pending subagent task for sWaitingSub.
	if _, err := store.db.Exec(
		`INSERT INTO items(id, session_id, turn_id, kind, status, payload, seq_order, created_at, updated_at)
		 VALUES ('sub-item', ?, 'turn-parent', 'tool_call', 'running', '{}', 1, ?, ?)`,
		sWaitingSub.ID, base+41, base+41,
	); err != nil {
		t.Fatalf("insert subagent item: %v", err)
	}
	if _, err := store.db.Exec(
		`INSERT INTO subagent_tasks(child_session_id, child_turn_id, parent_session_id, parent_turn_id, item_id, dismissed, delivered_turn_id)
		 VALUES (?, 'child-turn-1', ?, 'turn-parent', 'sub-item', 0, NULL)`,
		child.ID, sWaitingSub.ID,
	); err != nil {
		t.Fatalf("insert subagent_task: %v", err)
	}

	// 1. scratchWorkspaceID must return ErrNotFound.
	if _, _, err := store.QuerySessions(SessionQuery{WorkspaceID: scratchWorkspaceID}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for scratchWorkspaceID, got %v", err)
	}

	// 2. Pagination and ordering (updated_at DESC, id ASC).
	page1, total, err := store.QuerySessions(SessionQuery{Limit: 2, Offset: 0})
	if err != nil || total != 5 || len(page1) != 2 {
		t.Fatalf("page1 mismatch: total=%d len=%d err=%v", total, len(page1), err)
	}
	if page1[0].Session.ID != sScratch.ID || page1[0].Session.WorkspaceID != "" || page1[0].WorkspaceName != "" || page1[0].WorkspacePath != "" {
		t.Fatalf("expected scratch session first with masked workspace fields, got %+v", page1[0])
	}
	page2, total2, err := store.QuerySessions(SessionQuery{Limit: 2, Offset: 2})
	if err != nil || total2 != 5 || len(page2) != 2 {
		t.Fatalf("page2 mismatch: total=%d len=%d err=%v", total2, len(page2), err)
	}
	// Verify tie-breaking between sAwaiting and sWaitingSub.
	firstTie, secondTie := sAwaiting.ID, sWaitingSub.ID
	if secondTie < firstTie {
		firstTie, secondTie = secondTie, firstTie
	}
	if page1[1].Session.ID != firstTie || page2[0].Session.ID != secondTie {
		t.Fatalf("tie-breaker order mismatch: got %s then %s, want %s then %s", page1[1].Session.ID, page2[0].Session.ID, firstTie, secondTie)
	}
	if page2[1].Session.ID != sRunning.ID || page2[1].Session.ActiveTurnID != "turn-run-2" || page2[1].Session.ActiveTurnState != protocol.TurnRunning {
		t.Fatalf("expected sRunning with latest active turn-run-2, got %+v", page2[1])
	}
	// Out-of-range offset returns empty slice with accurate total.
	emptyPage, emptyTotal, err := store.QuerySessions(SessionQuery{Limit: 10, Offset: 50})
	if err != nil || emptyTotal != 5 || len(emptyPage) != 0 {
		t.Fatalf("out-of-range offset mismatch: total=%d len=%d err=%v", emptyTotal, len(emptyPage), err)
	}

	// 3. State filters pushed into SQL.
	for _, tc := range []struct {
		state string
		want  int
		id    string
	}{
		{"running", 1, sRunning.ID},
		{"awaiting_user", 1, sAwaiting.ID},
		{"waiting_subagents", 1, sWaitingSub.ID},
		{"idle", 2, sScratch.ID}, // sScratch + sIdle
		{"unknown_state", 0, ""},
	} {
		got, tot, err := store.QuerySessions(SessionQuery{State: tc.state})
		if err != nil || tot != tc.want || len(got) != tc.want {
			t.Fatalf("state=%q: got total=%d len=%d err=%v, want %d", tc.state, tot, len(got), err, tc.want)
		}
		if tc.id != "" && got[0].Session.ID != tc.id {
			t.Fatalf("state=%q: first session=%s, want %s", tc.state, got[0].Session.ID, tc.id)
		}
	}

	// 4. Project filters: ASCII (workspace name, path, CWD), scratch masking, and non-ASCII Unicode case-folding.
	if got, tot, err := store.QuerySessions(SessionQuery{Project: "ALPHA-SERVICE"}); err != nil || tot != 2 || len(got) != 2 {
		t.Fatalf("ASCII project name filter mismatch: total=%d len=%d err=%v", tot, len(got), err)
	}
	if got, tot, err := store.QuerySessions(SessionQuery{Project: "custom-cwd-dir"}); err != nil || tot != 1 || got[0].Session.ID != sScratch.ID {
		t.Fatalf("ASCII CWD filter mismatch: total=%d got=%+v err=%v", tot, got, err)
	}
	// Scratch workspace name ("Scratch") and root_path ("scratch-root") are masked, so Project="scratch" must not match sScratch.
	if got, tot, err := store.QuerySessions(SessionQuery{Project: "scratch"}); err != nil || tot != 0 || len(got) != 0 {
		t.Fatalf("masked scratch workspace should not match Project=scratch: total=%d got=%+v err=%v", tot, got, err)
	}
	// Non-ASCII project filter (Unicode case folding: "münchen" matches "München-Core").
	if got, tot, err := store.QuerySessions(SessionQuery{Project: "münchen", State: "awaiting_user"}); err != nil || tot != 1 || got[0].Session.ID != sAwaiting.ID {
		t.Fatalf("non-ASCII project+state filter mismatch: total=%d got=%+v err=%v", tot, got, err)
	}
	if got, tot, err := store.QuerySessions(SessionQuery{Project: "MÜNCHEN", Limit: 1, Offset: 1}); err != nil || tot != 2 || len(got) != 1 {
		t.Fatalf("non-ASCII project pagination mismatch: total=%d len=%d err=%v", tot, len(got), err)
	}
}

func TestSearchSessionsUnicodeAndEdgeCases(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "engine.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer store.Close()

	ws, err := store.AddWorkspace("Über-App", filepath.Join(t.TempDir(), "uber-app"), "")
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	s1, err := store.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID, Provider: protocol.ProviderCodex, Title: "Übersicht 部署计划",
	})
	if err != nil {
		t.Fatalf("CreateSession s1: %v", err)
	}
	s2, err := store.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID, Provider: protocol.ProviderCodex, Title: "General notes",
	})
	if err != nil {
		t.Fatalf("CreateSession s2: %v", err)
	}

	appendMsg := func(sessionID, id string, kind protocol.ItemKind, text string, attachments ...string) {
		t.Helper()
		payload, _ := json.Marshal(protocol.MessagePayload{Text: text, Attachments: attachments})
		if _, err := store.UpsertItemAndEventTx(protocol.Item{
			ID: id, SessionID: sessionID, Kind: kind, Status: "completed", Payload: payload,
		}, protocol.EventMessageCompleted, nil); err != nil {
			t.Fatalf("append %s: %v", id, err)
		}
	}
	appendTool := func(sessionID, id string) {
		t.Helper()
		payload, _ := json.Marshal(protocol.ToolPayload{ToolCallID: id, Name: "Read", Status: "completed", Output: "部署 über"})
		if _, err := store.UpsertItemAndEventTx(protocol.Item{
			ID: id, SessionID: sessionID, Kind: protocol.ItemToolCall, Status: "completed", Payload: payload,
		}, protocol.EventToolFinished, nil); err != nil {
			t.Fatalf("append tool %s: %v", id, err)
		}
	}

	// s2 timeline: 0=msg, 1=tool, 2=msg, 3=tool, 4=msg (all 3 messages match "部署")
	appendMsg(s2.ID, "u0", protocol.ItemUserMessage, "第一步部署检查")
	appendTool(s2.ID, "tool1")
	appendMsg(s2.ID, "u2", protocol.ItemAssistantMessage, "第二步部署验证 über-case")
	appendTool(s2.ID, "tool3")
	appendMsg(s2.ID, "u4", protocol.ItemUserMessage, "第三步部署完成", "Änderung-v2.pdf")

	// 1. scratchWorkspaceID returns ErrNotFound.
	if _, _, err := store.SearchSessions(SessionSearchQuery{Query: "部署", WorkspaceID: scratchWorkspaceID}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for scratchWorkspaceID, got %v", err)
	}

	// 2. Non-ASCII search term matches title (s1) and messages (s2), with MatchesPerSession=2 returning newest 2 in chronological order with canonical positions 2 and 4.
	hits, hasMore, err := store.SearchSessions(SessionSearchQuery{Query: "部署", MatchesPerSession: 2})
	if err != nil || hasMore || len(hits) != 2 {
		t.Fatalf("non-ASCII search mismatch: len=%d hasMore=%v err=%v", len(hits), hasMore, err)
	}
	var s1Hit, s2Hit *SessionSearchHit
	for i := range hits {
		switch hits[i].Summary.Session.ID {
		case s1.ID:
			s1Hit = &hits[i]
		case s2.ID:
			s2Hit = &hits[i]
		}
	}
	if s1Hit == nil || len(s1Hit.MatchedFields) != 1 || s1Hit.MatchedFields[0] != "title" {
		t.Fatalf("expected s1 title hit: %+v", s1Hit)
	}
	if s2Hit == nil {
		t.Fatalf("expected s2 in hits: %+v", hits)
	}
	if len(s2Hit.Matches) != 2 || s2Hit.Matches[0].ItemID != "u2" || s2Hit.Matches[0].Position != 2 || s2Hit.Matches[1].ItemID != "u4" || s2Hit.Matches[1].Position != 4 {
		t.Fatalf("expected canonical positions [2, 4] for [u2, u4], got %+v", s2Hit.Matches)
	}

	// 3. Unicode case-folding on attachment filename ("änderung" matches "Änderung-v2.pdf") and non-ASCII project filter ("über").
	attHits, _, err := store.SearchSessions(SessionSearchQuery{Query: "änderung", Project: "über"})
	if err != nil || len(attHits) != 1 || attHits[0].Summary.Session.ID != s2.ID || len(attHits[0].Matches) != 1 || attHits[0].Matches[0].Position != 4 {
		t.Fatalf("non-ASCII attachment+project search mismatch: hits=%+v err=%v", attHits, err)
	}
}

func TestSearchSessionsConcurrentWrites(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "concurrent.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer store.Close()

	ws, err := store.AddWorkspace("ConcurrentRepo", filepath.Join(t.TempDir(), "concurrent-repo"), "")
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}

	sessions := make([]protocol.Session, 25)
	for i := range sessions {
		sess, err := store.CreateSession(protocol.SessionCreateParams{
			WorkspaceID: ws.ID, Provider: protocol.ProviderCodex, Title: fmt.Sprintf("Session %d", i),
		})
		if err != nil {
			t.Fatalf("CreateSession %d: %v", i, err)
		}
		sessions[i] = sess
		payload, _ := json.Marshal(protocol.MessagePayload{Text: fmt.Sprintf("baseline message %d with concurrent-needle", i)})
		if _, err := store.UpsertItemAndEventTx(protocol.Item{
			ID: fmt.Sprintf("base-%d", i), SessionID: sess.ID, Kind: protocol.ItemUserMessage, Status: "completed", Payload: payload,
		}, protocol.EventMessageCompleted, nil); err != nil {
			t.Fatalf("seed item %d: %v", i, err)
		}
	}

	var stop atomic.Bool
	var writes atomic.Int64
	var wg sync.WaitGroup
	errCh := make(chan error, 4)

	// Concurrent writer appending messages while searches execute.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; !stop.Load() && i < 200; i++ {
			sess := sessions[i%len(sessions)]
			payload, _ := json.Marshal(protocol.MessagePayload{Text: fmt.Sprintf("live write %d concurrent-needle", i)})
			if _, err := store.UpsertItemAndEventTx(protocol.Item{
				ID: fmt.Sprintf("live-%d", i), SessionID: sess.ID, Kind: protocol.ItemAssistantMessage, Status: "completed", Payload: payload,
			}, protocol.EventMessageCompleted, nil); err != nil {
				errCh <- fmt.Errorf("writer %d: %w", i, err)
				return
			}
			writes.Add(1)
		}
	}()

	// Concurrent searches exercising both ASCII and non-ASCII paths.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 30 {
			hits, _, err := store.SearchSessions(SessionSearchQuery{Query: "concurrent-needle", Limit: 10})
			if err != nil {
				errCh <- fmt.Errorf("search: %w", err)
				return
			}
			if len(hits) == 0 {
				errCh <- errors.New("expected non-empty hits during concurrent writes")
				return
			}
			time.Sleep(time.Millisecond)
		}
		stop.Store(true)
	}()

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
	if writes.Load() == 0 {
		t.Fatal("expected concurrent writer to make progress during SearchSessions")
	}
}

func TestSessionToolsQueryPlans(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "plan.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer store.Close()

	explain := func(query string, args ...any) string {
		t.Helper()
		rows, err := store.db.Query("EXPLAIN QUERY PLAN "+query, args...)
		if err != nil {
			t.Fatalf("EXPLAIN QUERY PLAN failed: %v\nquery: %s", err, query)
		}
		defer rows.Close()
		var lines []string
		for rows.Next() {
			var id, parent, notused int
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
				t.Fatalf("scan plan: %v", err)
			}
			lines = append(lines, detail)
		}
		return strings.Join(lines, "\n")
	}

	// 1. Listing query uses idx_sessions_parent and idx_turns_session_created.
	listPlan := explain(sessionSummarySelect+` WHERE `+topLevelParentCond+` ORDER BY s.updated_at DESC, s.id ASC LIMIT 20 OFFSET 0`, sessionSummaryArgs()...)
	if !strings.Contains(listPlan, "idx_sessions_parent") {
		t.Fatalf("expected listing plan to use idx_sessions_parent, got:\n%s", listPlan)
	}
	if !strings.Contains(listPlan, "idx_turns_session_created") {
		t.Fatalf("expected listing plan to use idx_turns_session_created, got:\n%s", listPlan)
	}

	// 2. Search items batch query uses a session_id-leading index on items
	// (either idx_items_session_order or idx_items_session_turn_order) instead of scanning items.
	searchItemsPlan := explain(
		`SELECT session_id, id, kind, payload, seq_order, created_at FROM items WHERE session_id IN (?, ?) AND kind IN ('user_message', 'assistant_message') AND INSTR(LOWER(payload), ?) > 0 LIMIT 100`,
		"s1", "s2", "needle",
	)
	if strings.Contains(searchItemsPlan, "SCAN items") ||
		(!strings.Contains(searchItemsPlan, "idx_items_session_order") && !strings.Contains(searchItemsPlan, "idx_items_session_turn_order")) {
		t.Fatalf("expected search items plan to use idx_items_session_order or idx_items_session_turn_order, got:\n%s", searchItemsPlan)
	}

	// 3. Canonical position count uses idx_items_session_order.
	posPlan := explain(
		`SELECT (SELECT COUNT(*) FROM items WHERE session_id = ? AND seq_order < ?) + (SELECT COUNT(*) FROM items WHERE session_id = ? AND seq_order = ? AND id < ?)`,
		"s1", 10, "s1", 10, "item-10",
	)
	if !strings.Contains(posPlan, "idx_items_session_order") {
		t.Fatalf("expected canonical position plan to use idx_items_session_order, got:\n%s", posPlan)
	}
	t.Logf("listPlan:\n%s\nsearchItemsPlan:\n%s\nposPlan:\n%s", listPlan, searchItemsPlan, posPlan)
}

func BenchmarkSessionSearch200Sessions(b *testing.B) {
	store, err := Open(filepath.Join(b.TempDir(), "bench.db"))
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer store.Close()

	ws, err := store.AddWorkspace("BenchRepo", filepath.Join(b.TempDir(), "bench-repo"), "")
	if err != nil {
		b.Fatalf("AddWorkspace: %v", err)
	}

	const (
		numSessions     = 200
		itemsPerSession = 60
	)
	nowMS := int64(1_700_000_000_000)

	tx, err := store.db.Begin()
	if err != nil {
		b.Fatalf("begin seed tx: %v", err)
	}
	for sIdx := range numSessions {
		sessID := fmt.Sprintf("sess-%04d", sIdx)
		updated := nowMS + int64(sIdx*1000)
		if _, err := tx.Exec(
			`INSERT INTO sessions(id, workspace_id, provider, title, status, last_seq, created_at, updated_at, cwd)
			 VALUES (?, ?, ?, ?, 'ready', ?, ?, ?, ?)`,
			sessID, ws.ID, string(protocol.ProviderCodex), fmt.Sprintf("Session %03d", sIdx),
			itemsPerSession, updated, updated, ws.RootPath,
		); err != nil {
			b.Fatalf("insert session %d: %v", sIdx, err)
		}
		for iIdx := range itemsPerSession {
			itemID := fmt.Sprintf("item-%04d-%03d", sIdx, iIdx)
			kind := protocol.ItemUserMessage
			var payload []byte
			switch iIdx % 3 {
			case 0:
				kind = protocol.ItemUserMessage
				text := fmt.Sprintf("Routine discussion message %d in session %d about architecture and deployment", iIdx, sIdx)
				if sIdx%40 == 0 && iIdx == 45 {
					text = "Investigating needle-token-rollover latency regression in sqlite search"
				}
				payload, _ = json.Marshal(protocol.MessagePayload{Text: text})
			case 1:
				kind = protocol.ItemToolCall
				payload, _ = json.Marshal(protocol.ToolPayload{
					ToolCallID: itemID,
					Name:       "Bash",
					Status:     "completed",
					Output:     "command output with needle-token-rollover ignored for message search",
				})
			case 2:
				kind = protocol.ItemAssistantMessage
				payload, _ = json.Marshal(protocol.MessagePayload{
					Text: fmt.Sprintf("Assistant reply %d in session %d covering tests and build steps", iIdx, sIdx),
				})
			}
			if _, err := tx.Exec(
				`INSERT INTO items(id, session_id, turn_id, kind, status, payload, seq_order, created_at, updated_at)
				 VALUES (?, ?, '', ?, 'completed', ?, ?, ?, ?)`,
				itemID, sessID, string(kind), string(payload), iIdx+1, updated+int64(iIdx), updated+int64(iIdx),
			); err != nil {
				b.Fatalf("insert item %s: %v", itemID, err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		b.Fatalf("commit seed tx: %v", err)
	}

	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		hits, hasMore, err := store.SearchSessions(SessionSearchQuery{
			Query: "needle-token-rollover",
			Limit: 20,
		})
		if err != nil {
			b.Fatalf("SearchSessions: %v", err)
		}
		if hasMore || len(hits) != 5 {
			b.Fatalf("unexpected result: len=%d hasMore=%v", len(hits), hasMore)
		}
	}
}
