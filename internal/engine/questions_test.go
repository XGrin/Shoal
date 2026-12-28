package engine

import (
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

func TestQuestionTimeoutAndCancel(t *testing.T) {
	e, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{&fakeAdapter{provider: protocol.ProviderCodex}}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ws, err := e.AddWorkspace(protocol.WorkspaceAddParams{Name: "app", RootPath: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := e.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderCodex})
	if err != nil {
		t.Fatal(err)
	}
	turn, _, _, _, err := e.store.StartUserTurn("test", protocol.TurnStartParams{SessionID: sess.ID, Input: protocol.TurnInput{Text: "test"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.store.TransitionTurnTx(sess.ID, turn.Turn.ID, protocol.TurnRunning, "", protocol.EventTurnStarted); err != nil {
		t.Fatal(err)
	}
	// The current adapters cannot keep tool results out of model context.
	e.askQuestion(sess.ID, turn.Turn.ID, &harness.QuestionRequest{
		Questions: []protocol.Question{{ID: "private", Secret: true, Text: "private"}},
		Reply: func(q protocol.UserQuestion) error {
			if q.Status != "cancelled" || len(q.Answers) != 0 {
				t.Errorf("unexpected sensitive request result: %s", q.Status)
			}
			return nil
		},
	})
	snap, err := e.store.GetSessionSnapshotWithParams(protocol.SessionGetParams{SessionID: sess.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range snap.Items {
		if it.Kind == protocol.ItemQuestion {
			t.Fatal("unsupported question persisted")
		}
	}
	for _, want := range []string{"expired", "cancelled", "resolved"} {
		replies := make(chan protocol.UserQuestion, 2)
		req := &harness.QuestionRequest{Questions: []protocol.Question{{ID: "secret", Text: "secret", Secret: true}, {ID: "plain", Text: "plain"}}, Reply: func(q protocol.UserQuestion) error { replies <- q; return nil }}
		if want == "expired" {
			req.Timeout = 20 * time.Millisecond
		}
		e.askQuestion(sess.ID, turn.Turn.ID, req)
		if want == "cancelled" {
			e.cancelQuestions(turn.Turn.ID)
		}
		if want == "resolved" {
			snap, err := e.store.GetSessionSnapshotWithParams(protocol.SessionGetParams{SessionID: sess.ID})
			if err != nil {
				t.Fatal(err)
			}
			p := protocol.QuestionResponse{SessionID: sess.ID, ID: snap.Items[len(snap.Items)-1].ID, RequestID: "retry"}
			p.Answers = map[string]protocol.Answer{"secret": {Custom: "test-only"}}
			if _, err := e.RespondQuestion("a", p); err != protocol.ErrQuestion {
				t.Fatalf("unexpected field accepted: %v", err)
			}
			p.Answers = nil
			for range 2 {
				if _, err = e.RespondQuestion("a", p); err != nil {
					t.Fatal(err)
				}
			}
		}
		select {
		case q := <-replies:
			if q.Status != want || len(q.Questions) != 1 || q.Questions[0].ID != "plain" || len(replies) != 0 {
				t.Fatal(q)
			}
		case <-time.After(time.Second):
			t.Fatal("no response")
		}
	}
}
