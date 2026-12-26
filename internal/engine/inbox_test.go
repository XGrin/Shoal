package engine

import (
	"context"
	"testing"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

func TestEngineListInboxAggregatesApprovalsAcrossSessions(t *testing.T) {
	e, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{&fakeAdapter{provider: protocol.ProviderCodex}}})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { e.Close() })
	ws, err := e.store.AddWorkspace("shoal", t.TempDir(), "")
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := e.store.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderCodex,
		Title:       "Sidebar refactor",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	turn, _, _, _, err := e.store.StartUserTurn("client", protocol.TurnStartParams{SessionID: sess.ID, Input: protocol.TurnInput{Text: "test"}})
	if err != nil {
		t.Fatalf("StartUserTurn: %v", err)
	}
	ap, _, err := e.store.CreateApprovalTx(protocol.Approval{
		SessionID: sess.ID,
		TurnID:    turn.Turn.ID,
		ToolName:  "bash",
		Command:   "go test ./internal/ui/...",
		Risk:      "safe",
	})
	if err != nil {
		t.Fatalf("CreateApprovalTx: %v", err)
	}

	res, err := e.ListInbox(context.Background(), protocol.InboxListParams{Limit: 50})
	if err != nil {
		t.Fatalf("ListInbox: %v", err)
	}
	if len(res.Approvals) != 1 {
		t.Fatalf("expected 1 inbox approval, got %d", len(res.Approvals))
	}
	got := res.Approvals[0]
	if got.ID != ap.ID || got.SessionTitle != "Sidebar refactor" || got.Provider != protocol.ProviderCodex || got.Risk != "safe" {
		t.Fatalf("unexpected inbox approval: %+v", got)
	}
}
