package storage

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

func TestListApprovalsAndLatestAssistantSnippets(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "engine.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	ws, err := st.AddWorkspace("shoal", t.TempDir(), "")
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess1, err := st.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Title: "UI refactor", Provider: protocol.ProviderCodex})
	if err != nil {
		t.Fatalf("CreateSession 1: %v", err)
	}
	sess2, err := st.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Title: "Cache cleanup", Provider: protocol.ProviderClaude})
	if err != nil {
		t.Fatalf("CreateSession 2: %v", err)
	}

	turn1, _, _, _, err := st.StartUserTurn("client", protocol.TurnStartParams{SessionID: sess1.ID, Input: protocol.TurnInput{Text: "run tests"}})
	if err != nil {
		t.Fatalf("StartUserTurn 1: %v", err)
	}
	turn2, _, _, _, err := st.StartUserTurn("client", protocol.TurnStartParams{SessionID: sess2.ID, Input: protocol.TurnInput{Text: "clean cache"}})
	if err != nil {
		t.Fatalf("StartUserTurn 2: %v", err)
	}

	// Add an assistant message to sess1 so snippet lookup returns it.
	msgPayload, _ := json.Marshal(protocol.MessagePayload{Text: "Finished refactoring sidebar groups and ready to run tests."})
	if _, err := st.UpsertItemAndEventTx(protocol.Item{
		ID:        "msg-s1-1",
		SessionID: sess1.ID,
		TurnID:    turn1.Turn.ID,
		Kind:      protocol.ItemAssistantMessage,
		Status:    "completed",
		Payload:   msgPayload,
		CreatedAt: time.Now().UTC(),
		UpdatedAt: time.Now().UTC(),
	}, protocol.EventMessageCompleted, msgPayload); err != nil {
		t.Fatalf("UpsertItemAndEventTx: %v", err)
	}

	ap1, _, err := st.CreateApprovalTx(protocol.Approval{
		SessionID: sess1.ID,
		TurnID:    turn1.Turn.ID,
		ToolName:  "bash",
		Command:   "go test ./internal/ui/...",
		Risk:      "safe",
	})
	if err != nil {
		t.Fatalf("CreateApprovalTx 1: %v", err)
	}
	ap2, _, err := st.CreateApprovalTx(protocol.Approval{
		SessionID: sess2.ID,
		TurnID:    turn2.Turn.ID,
		ToolName:  "bash",
		Command:   "rm -rf ./build/cache",
		Risk:      "destructive",
	})
	if err != nil {
		t.Fatalf("CreateApprovalTx 2: %v", err)
	}
	// Resolve ap1 so we have one pending (ap2) and one resolved (ap1).
	if _, _, _, err := st.ResolveApprovalTx("c1", "req-1", sess1.ID, ap1.ID, true); err != nil {
		t.Fatalf("ResolveApprovalTx: %v", err)
	}

	list, err := st.ListApprovals(50)
	if err != nil {
		t.Fatalf("ListApprovals: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 approvals, got %d", len(list))
	}
	// Pending approval must be ordered before resolved approvals.
	if list[0].ID != ap2.ID || list[0].Status != protocol.ApprovalPending {
		t.Fatalf("expected first approval to be pending %s, got %+v", ap2.ID, list[0])
	}
	if list[1].ID != ap1.ID || list[1].Status != protocol.ApprovalApproved || list[1].ResolvedAt == nil {
		t.Fatalf("expected second approval to be approved %s with ResolvedAt, got %+v", ap1.ID, list[1])
	}

	snippets, err := st.ListLatestAssistantSnippets([]string{sess1.ID, sess2.ID})
	if err != nil {
		t.Fatalf("ListLatestAssistantSnippets: %v", err)
	}
	if snippets[sess1.ID] != "Finished refactoring sidebar groups and ready to run tests." {
		t.Fatalf("unexpected snippet for sess1: %q", snippets[sess1.ID])
	}
	if snippets[sess2.ID] != "" {
		t.Fatalf("expected empty snippet for sess2, got %q", snippets[sess2.ID])
	}
}
