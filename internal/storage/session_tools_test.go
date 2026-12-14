package storage

import (
	"encoding/json"
	"path/filepath"
	"testing"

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
