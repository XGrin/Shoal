package storage

import (
	"sync"
	"testing"

	"github.com/XGrin/Shoal/internal/protocol"
)

func TestQuestionsAndApprovalShareWait(t *testing.T) {
	st, sid, tid := approvalStore(t)
	if _, err := st.TransitionTurnTx(sid, tid, protocol.TurnRunning, "", protocol.EventTurnStarted); err != nil {
		t.Fatal(err)
	}
	fields := []protocol.Question{{ID: "f", Text: "Framework", Options: []protocol.QuestionOption{{Label: "Vue"}}}}
	if _, err := st.Ask(sid, tid, "question", fields); err != nil {
		t.Fatal(err)
	}
	ap, _, err := st.CreateApprovalTx(protocol.Approval{SessionID: sid, TurnID: tid})
	if err != nil {
		t.Fatal(err)
	}
	snap, err := st.GetSessionSnapshotWithParams(protocol.SessionGetParams{SessionID: sid, Tail: true, ItemLimit: 1})
	if err != nil || len(snap.Items) < 2 || snap.Items[0].ID != "question" {
		t.Fatalf("lost pending request: %+v %v", snap, err)
	}
	if _, _, _, err := st.ResolveApprovalTx("a", "", sid, ap.ID, true); err != nil {
		t.Fatal(err)
	}
	if state, err := st.ApprovalTurnState(ap); err != nil || state != protocol.TurnAwaitingUser {
		t.Fatal(state, err)
	}
	p := protocol.QuestionResponse{ID: "question", SessionID: sid, RequestID: "send", Answers: map[string]protocol.Answer{"f": {Picks: []string{"Vue"}}}}
	var wg sync.WaitGroup
	winners := make(chan string, 2)
	for _, client := range []string{"a", "b"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, ev, err := st.Answer(client, p, "resolved"); err == nil && ev.Kind == protocol.EventQuestionResolved {
				winners <- client
			}
		}()
	}
	wg.Wait()
	if len(winners) != 1 {
		t.Fatalf("winners %d", len(winners))
	}
	winner := <-winners
	if _, ev, err := st.Answer(winner, p, "resolved"); err != nil || ev.Seq != 0 {
		t.Fatal(err, ev)
	}
	if state, err := st.ApprovalTurnState(ap); err != nil || state != protocol.TurnRunning {
		t.Fatal(state, err)
	}
	p.Answers = nil
	if _, _, err := st.Answer(winner, p, "resolved"); err != ErrIdempotencyConflict {
		t.Fatal(err)
	}
}
