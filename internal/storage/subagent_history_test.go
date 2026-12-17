package storage

import (
	"path/filepath"
	"testing"

	"github.com/XGrin/Shoal/internal/protocol"
)

func TestSubagentHistoryAndStopAcrossReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ws, err := st.AddWorkspace("test", t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	parent, err := st.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderCodex})
	if err != nil {
		t.Fatal(err)
	}
	turn, _, _, _, err := st.StartUserTurn("test", protocol.TurnStartParams{SessionID: parent.ID, Input: protocol.TurnInput{Text: "parent"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.TransitionTurnTx(parent.ID, turn.Turn.ID, protocol.TurnRunning, "", protocol.EventTurnStarted); err != nil {
		t.Fatal(err)
	}
	preChild, err := st.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, ParentSessionID: parent.ID, Provider: protocol.ProviderPi})
	if err != nil {
		t.Fatal(err)
	}
	preTurn, _, _, err := st.StartSubagentTurnTx("test", turn.Turn.ID, protocol.TurnStartParams{SessionID: preChild.ID, Input: protocol.TurnInput{Text: "pre-existing child"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertItemAndEventTx(protocol.Item{
		ID: "reply", SessionID: preChild.ID, TurnID: preTurn.Turn.ID, Kind: protocol.ItemAssistantMessage,
		Status: "completed", Payload: []byte(`{"text":"preserved reply"}`),
	}, protocol.EventMessageCompleted, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := st.FinishTurnTx(preChild.ID, preTurn.Turn.ID, protocol.TurnCompleted, "", protocol.EventTurnFinished); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.DeleteSessionTreeWithCWDs(preChild.ID); err != nil {
		t.Fatal(err)
	}
	child, err := st.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, ParentSessionID: parent.ID, Provider: protocol.ProviderPi})
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, err = st.StartSubagentTurnTx("test", turn.Turn.ID, protocol.TurnStartParams{SessionID: child.ID, Input: protocol.TurnInput{Text: "child"}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := st.StopSubagentsTx(parent.ID, turn.Turn.ID)
	if err != nil || len(result.ChildIDs) != 1 || result.ChildIDs[0] != child.ID {
		t.Fatalf("stop: %v %v", result.ChildIDs, err)
	}

	if err = st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var stopped bool
	if err = st.db.QueryRow("SELECT subagents_stopped FROM turns WHERE id=?", turn.Turn.ID).Scan(&stopped); err != nil || !stopped {
		t.Fatalf("stopped=%v err=%v", stopped, err)
	}
	var outcome, reply string
	if err = st.db.QueryRow("SELECT outcome, reply FROM subagent_tasks WHERE child_session_id=?", preChild.ID).Scan(&outcome, &reply); err != nil || outcome != "completed" || reply != "preserved reply" {
		t.Fatalf("history: %q %q %v", outcome, reply, err)
	}
}
