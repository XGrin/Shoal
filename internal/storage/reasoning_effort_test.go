package storage

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XGrin/Shoal/internal/protocol"
)

func TestReasoningEffortPersistsPerSession(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ws, err := db.AddWorkspace("test", t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	create := func(model string) protocol.Session {
		t.Helper()
		sess, err := db.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi, Model: model})
		if err != nil {
			t.Fatal(err)
		}
		return sess
	}
	a, b := create("one"), create("two")

	// turn.start stores the level it was sent with; the other session keeps its own.
	res, _, events, _, err := db.StartUserTurn("c1", protocol.TurnStartParams{SessionID: a.ID, Input: protocol.TurnInput{Text: "hi"}, ReasoningEffort: "max"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(events[0].Payload), `"reasoning_effort":"max"`) {
		t.Fatalf("turn.accepted payload lacks the stored level: %s", events[0].Payload)
	}
	if _, err := db.TransitionTurnTx(a.ID, res.Turn.ID, protocol.TurnRunning, "", protocol.EventTurnStarted); err != nil {
		t.Fatal(err)
	}
	if _, err := db.FinishTurnTx(a.ID, res.Turn.ID, protocol.TurnCompleted, "", protocol.EventTurnFinished); err != nil {
		t.Fatal(err)
	}

	// session.update stores a composer change made without a turn.
	low := "low"
	updated, events, err := db.UpdateSessionValidated(protocol.SessionUpdateParams{SessionID: b.ID, ReasoningEffort: &low}, nil)
	if err != nil || updated.ReasoningEffort != "low" || len(events) != 1 || events[0].Kind != protocol.EventSessionUpdated {
		t.Fatalf("UpdateSessionValidated: got %+v %v %v", updated, events, err)
	}
	if !strings.Contains(string(events[0].Payload), `"reasoning_effort":"low"`) {
		t.Fatalf("session.updated payload lacks the stored level: %s", events[0].Payload)
	}

	// A turn from a client that sends no level keeps the stored one.
	res, _, _, _, err = db.StartUserTurn("c1", protocol.TurnStartParams{SessionID: b.ID, Input: protocol.TurnInput{Text: "hi"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.TransitionTurnTx(b.ID, res.Turn.ID, protocol.TurnRunning, "", protocol.EventTurnStarted); err != nil {
		t.Fatal(err)
	}
	if _, err := db.FinishTurnTx(b.ID, res.Turn.ID, protocol.TurnCompleted, "", protocol.EventTurnFinished); err != nil {
		t.Fatal(err)
	}
	if got, err := db.GetSession(b.ID); err != nil || got.ReasoningEffort != "low" {
		t.Fatalf("level lost across a turn without one: got %+v %v", got, err)
	}

	// An empty value clears it; an oversized one is rejected without changing the row.
	empty := ""
	if updated, _, err := db.UpdateSessionValidated(protocol.SessionUpdateParams{SessionID: b.ID, ReasoningEffort: &empty}, nil); err != nil || updated.ReasoningEffort != "" {
		t.Fatalf("clearing the level: got %+v %v", updated, err)
	}
	toolong := strings.Repeat("x", protocol.MaxReasoningEffortLen+1)
	if _, _, err := db.UpdateSessionValidated(protocol.SessionUpdateParams{SessionID: a.ID, ReasoningEffort: &toolong}, nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for an oversized level, got %v", err)
	}

	// Both paths survive a restart, in the directory listing and the single read.
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	list, err := reopened.ListSessionsByParams(protocol.SessionListParams{WorkspaceID: ws.ID})
	if err != nil || len(list) != 2 {
		t.Fatalf("ListSessionsByParams: %v %v", list, err)
	}
	for _, sess := range list {
		want := "max"
		if sess.ID == b.ID {
			want = ""
		}
		if sess.ReasoningEffort != want {
			t.Fatalf("session %s restored level %q, want %q", sess.ID, sess.ReasoningEffort, want)
		}
	}
	if got, err := reopened.GetSession(a.ID); err != nil || got.ReasoningEffort != "max" {
		t.Fatalf("GetSession after restart: got %+v %v", got, err)
	}
}
