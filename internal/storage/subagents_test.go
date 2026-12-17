package storage

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XGrin/Shoal/internal/protocol"
)

func TestSubagentWakeRecoversBeforeItStarts(t *testing.T) {
	db := filepath.Join(t.TempDir(), "engine.db")
	st, err := Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if st != nil {
			_ = st.Close()
		}
	}()
	workspace, err := st.AddWorkspace("Delegation recovery", t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	parent, err := st.CreateSession(protocol.SessionCreateParams{Provider: protocol.ProviderPi, WorkspaceID: workspace.ID})
	if err != nil {
		t.Fatal(err)
	}
	child, err := st.CreateSession(protocol.SessionCreateParams{Provider: protocol.ProviderCodex, ParentSessionID: parent.ID, WorkspaceID: workspace.ID})
	if err != nil {
		t.Fatal(err)
	}
	parentTurn, _, _, _, err := st.StartUserTurn("test", protocol.TurnStartParams{
		SessionID: parent.ID, Input: protocol.TurnInput{Text: "delegate"},
	})
	if err != nil {
		t.Fatal(err)
	}
	parentTurnID := parentTurn.Turn.ID
	if _, err := st.TransitionTurnTx(parent.ID, parentTurnID, protocol.TurnRunning, "", protocol.EventTurnStarted); err != nil {
		t.Fatal(err)
	}
	childTurn, _, _, err := st.StartSubagentTurnTx("test", parentTurnID, protocol.TurnStartParams{
		SessionID: child.ID, Input: protocol.TurnInput{Text: "subagent task"},
	})
	if err != nil {
		t.Fatal(err)
	}
	childTurnID := childTurn.Turn.ID
	payload, _ := json.Marshal(protocol.MessagePayload{Text: "persisted result"})
	if _, err := st.UpsertItemAndEventTx(protocol.Item{
		ID: "child-reply", SessionID: child.ID, TurnID: childTurnID, Kind: protocol.ItemAssistantMessage,
		Status: "completed", Payload: payload,
	}, protocol.EventMessageCompleted, nil); err != nil {
		t.Fatal(err)
	}
	for _, turn := range []protocol.Turn{parentTurn.Turn, childTurn.Turn} {
		if _, err := st.FinishTurnTx(turn.SessionID, turn.ID, protocol.TurnCompleted, "", protocol.EventTurnFinished); err != nil {
			t.Fatal(err)
		}
	}
	first, prompt, _, err := st.WakeSubagentsTx(parent.ID)
	if err != nil || !strings.Contains(prompt, "persisted result") {
		t.Fatalf("first delivery: %q (%v)", prompt, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = Open(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecoverInterruptedOnStartup(); err != nil {
		t.Fatal(err)
	}
	second, nextPrompt, _, err := st.WakeSubagentsTx(parent.ID)
	if err != nil || nextPrompt != prompt || second.Turn.ID == first.Turn.ID {
		t.Fatalf("recovered delivery: %q (%v)", nextPrompt, err)
	}
	if _, err := st.TransitionTurnTx(parent.ID, second.Turn.ID, protocol.TurnRunning, "", protocol.EventTurnStarted); err != nil {
		t.Fatal(err)
	}
	if _, err := st.FinishTurnTx(parent.ID, second.Turn.ID, protocol.TurnCompleted, "", protocol.EventTurnFinished); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := st.WakeSubagentsTx(parent.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("result was eligible for delivery again: %v", err)
	}
}

func TestSubagentWakeFailurePreservesDeliveryAndApprovalExpiryRestoresRunning(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "engine.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ws, err := st.AddWorkspace("Workspace", t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	// Reserved scratch workspace ID and removed workspaces must not be exposed via GetWorkspace / ListSessions.
	if _, err := st.GetWorkspace(scratchWorkspaceID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetWorkspace(scratch) = %v, want ErrNotFound", err)
	}
	if _, err := st.ListSessionsByParams(protocol.SessionListParams{WorkspaceID: scratchWorkspaceID, Limit: 50}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ListSessions(scratch) = %v, want ErrNotFound", err)
	}

	parent, err := st.CreateSession(protocol.SessionCreateParams{Provider: protocol.ProviderPi, WorkspaceID: ws.ID})
	if err != nil {
		t.Fatal(err)
	}
	child, err := st.CreateSession(protocol.SessionCreateParams{Provider: protocol.ProviderCodex, ParentSessionID: parent.ID, WorkspaceID: ws.ID})
	if err != nil {
		t.Fatal(err)
	}
	parentTurn, _, _, _, err := st.StartUserTurn("test", protocol.TurnStartParams{
		SessionID: parent.ID, Input: protocol.TurnInput{Text: "delegate"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.TransitionTurnTx(parent.ID, parentTurn.Turn.ID, protocol.TurnRunning, "", protocol.EventTurnStarted); err != nil {
		t.Fatal(err)
	}
	childTurn, _, _, err := st.StartSubagentTurnTx("test", parentTurn.Turn.ID, protocol.TurnStartParams{
		SessionID: child.ID, Input: protocol.TurnInput{Text: "subagent"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.TransitionTurnTx(child.ID, childTurn.Turn.ID, protocol.TurnRunning, "", protocol.EventTurnStarted); err != nil {
		t.Fatal(err)
	}
	// Request and then expire an approval on child turn: turn must return to running.
	if _, _, err := st.CreateApprovalTx(protocol.Approval{
		SessionID: child.ID, TurnID: childTurn.Turn.ID, ToolName: "Command", Command: "rm -rf /tmp/x",
	}); err != nil {
		t.Fatal(err)
	}
	if sess, err := st.GetSession(child.ID); err != nil || sess.ActiveTurnState != protocol.TurnAwaitingUser {
		t.Fatalf("expected awaiting_user, got %+v (%v)", sess, err)
	}
	if evs, err := st.ExpireTurnApprovalsTx(child.ID, childTurn.Turn.ID); err != nil || len(evs) != 1 {
		t.Fatalf("ExpireTurnApprovalsTx: evs=%d err=%v", len(evs), err)
	}
	if sess, err := st.GetSession(child.ID); err != nil || sess.ActiveTurnState != protocol.TurnRunning {
		t.Fatalf("expired approval should restore running state, got %+v (%v)", sess, err)
	}

	// Finish parent and child so subagent result is ready for wake delivery.
	payload, _ := json.Marshal(protocol.MessagePayload{Text: "important finding"})
	if _, err := st.UpsertItemAndEventTx(protocol.Item{
		ID: "child-reply", SessionID: child.ID, TurnID: childTurn.Turn.ID, Kind: protocol.ItemAssistantMessage,
		Status: "completed", Payload: payload,
	}, protocol.EventMessageCompleted, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := st.FinishTurnTx(parent.ID, parentTurn.Turn.ID, protocol.TurnCompleted, "", protocol.EventTurnFinished); err != nil {
		t.Fatal(err)
	}
	if _, err := st.FinishTurnTx(child.ID, childTurn.Turn.ID, protocol.TurnCompleted, "", protocol.EventTurnFinished); err != nil {
		t.Fatal(err)
	}

	// ListSessions single-query projection must report WaitingForSubagents=true on idle parent.
	listed, err := st.ListSessionsByParams(protocol.SessionListParams{WorkspaceID: ws.ID, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	foundWaiting := false
	for _, s := range listed {
		if s.ID == parent.ID {
			foundWaiting = s.WaitingForSubagents && s.ActiveTurnID == ""
		}
	}
	if !foundWaiting {
		t.Fatalf("ListSessions did not report parent waiting for subagents: %+v", listed)
	}

	// Wake turn fails while still TurnAccepted -> delivered_turn_id must reset so results are NOT lost.
	wake1, prompt1, _, err := st.WakeSubagentsTx(parent.ID)
	if err != nil || !strings.Contains(prompt1, "important finding") {
		t.Fatalf("WakeSubagentsTx #1: %q (%v)", prompt1, err)
	}
	if _, err := st.FinishTurnTx(parent.ID, wake1.Turn.ID, protocol.TurnFailed, "spawn failed", protocol.EventTurnFailed); err != nil {
		t.Fatal(err)
	}
	wake2, prompt2, _, err := st.WakeSubagentsTx(parent.ID)
	if err != nil || prompt2 != prompt1 || wake2.Turn.ID == wake1.Turn.ID {
		t.Fatalf("WakeSubagentsTx #2 after failure: %q (%v)", prompt2, err)
	}
	// ReleaseSubagentDelivery also allows recovery when ps.Prompt fails after TurnRunning.
	if _, err := st.TransitionTurnTx(parent.ID, wake2.Turn.ID, protocol.TurnRunning, "", protocol.EventTurnStarted); err != nil {
		t.Fatal(err)
	}
	if err := st.ReleaseSubagentDelivery(wake2.Turn.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.FinishTurnTx(parent.ID, wake2.Turn.ID, protocol.TurnFailed, "prompt failed", protocol.EventTurnFailed); err != nil {
		t.Fatal(err)
	}
	reply, err := st.TakeSubagentResult(parent.ID, child.ID)
	if err != nil || reply != "important finding" {
		t.Fatalf("TakeSubagentResult after release: %q (%v)", reply, err)
	}
	if _, err := st.TakeSubagentResult(parent.ID, child.ID); !errors.Is(err, ErrNotFound) || strings.Contains(err.Error(), "sql: no rows") {
		t.Fatalf("TakeSubagentResult duplicate should wrap ErrNotFound cleanly, got %v", err)
	}

	// RemoveWorkspace hides it from GetWorkspace.
	if err := st.RemoveWorkspace(ws.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetWorkspace(ws.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed workspace still returned by GetWorkspace: %v", err)
	}
}

func TestStopSubagentsScopedToActiveParentTurnAndDeleteProtection(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "engine.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ws, err := st.AddWorkspace("repo", t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	parent, err := st.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderCodex})
	if err != nil {
		t.Fatal(err)
	}
	child1, err := st.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, ParentSessionID: parent.ID, Provider: protocol.ProviderCodex})
	if err != nil {
		t.Fatal(err)
	}
	child2, err := st.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, ParentSessionID: parent.ID, Provider: protocol.ProviderCodex})
	if err != nil {
		t.Fatal(err)
	}

	// Turn 1 spawns child1 and finishes, leaving child1 running in the background.
	t1, _, _, _, err := st.StartUserTurn("cli", protocol.TurnStartParams{SessionID: parent.ID, Input: protocol.TurnInput{Text: "turn1"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.TransitionTurnTx(parent.ID, t1.Turn.ID, protocol.TurnRunning, "", protocol.EventTurnStarted); err != nil {
		t.Fatal(err)
	}
	ct1, _, _, err := st.StartSubagentTurnTx("cli", t1.Turn.ID, protocol.TurnStartParams{SessionID: child1.ID, Input: protocol.TurnInput{Text: "sub1"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.FinishTurnTx(parent.ID, t1.Turn.ID, protocol.TurnCompleted, "", protocol.EventTurnFinished); err != nil {
		t.Fatal(err)
	}

	// Parent cannot be deleted while child1 is still active.
	if _, _, err := st.DeleteSessionTreeWithCWDs(parent.ID); !errors.Is(err, ErrSessionBusy) {
		t.Fatalf("expected ErrSessionBusy deleting parent with active subagent, got %v", err)
	}

	// Follow-up Turn 2 spawns child2, then user cancels Turn 2.
	// StopSubagentsTx must ONLY stop child2 (spawned by Turn 2) and preserve child1 (spawned by Turn 1).
	t2, _, _, _, err := st.StartUserTurn("cli", protocol.TurnStartParams{SessionID: parent.ID, Input: protocol.TurnInput{Text: "turn2"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.TransitionTurnTx(parent.ID, t2.Turn.ID, protocol.TurnRunning, "", protocol.EventTurnStarted); err != nil {
		t.Fatal(err)
	}
	ct2, _, _, err := st.StartSubagentTurnTx("cli", t2.Turn.ID, protocol.TurnStartParams{SessionID: child2.ID, Input: protocol.TurnInput{Text: "sub2"}})
	if err != nil {
		t.Fatal(err)
	}
	stopped, err := st.StopSubagentsTx(parent.ID, t2.Turn.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(stopped.ChildIDs) != 1 || stopped.ChildIDs[0] != child2.ID {
		t.Fatalf("StopSubagentsTx stopped %v, want only [%s]", stopped.ChildIDs, child2.ID)
	}
	if _, err := st.FinishTurnTx(parent.ID, t2.Turn.ID, protocol.TurnCancelled, "", protocol.EventTurnCancelled); err != nil {
		t.Fatal(err)
	}
	if _, err := st.FinishTurnTx(child2.ID, ct2.Turn.ID, protocol.TurnCancelled, "", protocol.EventTurnCancelled); err != nil {
		t.Fatal(err)
	}

	// child1 finishes and must still be deliverable to parent.
	if _, err := st.FinishTurnTx(child1.ID, ct1.Turn.ID, protocol.TurnCompleted, "", protocol.EventTurnFinished); err != nil {
		t.Fatal(err)
	}
	if parents, err := st.SubagentWakeParents(); err != nil || len(parents) != 1 || parents[0] != parent.ID {
		t.Fatalf("expected parent %q still wakeable by child1, got %v (%v)", parent.ID, parents, err)
	}

	// Once all subagents are terminal, deleting parent removes parent and both finished children cleanly.
	deletedIDs, _, err := st.DeleteSessionTreeWithCWDs(parent.ID)
	if err != nil {
		t.Fatalf("DeleteSessionTree failed after subagents finished: %v", err)
	}
	if len(deletedIDs) != 3 {
		t.Fatalf("expected 3 deleted session IDs (parent + 2 children), got %v", deletedIDs)
	}
	for _, id := range []string{parent.ID, child1.ID, child2.ID} {
		if _, err := st.GetSession(id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("session %q still exists after DeleteSessionTree: %v", id, err)
		}
	}
}
