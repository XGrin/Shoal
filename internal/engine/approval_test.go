package engine

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

type approvalReply struct {
	correlation string
	approve     bool
}
type deadlineSession struct {
	*scriptSession
	replies  chan approvalReply
	replyErr error
}

func (s *deadlineSession) RespondApproval(_ context.Context, correlation string, approve bool) error {
	s.replies <- approvalReply{correlation, approve}
	return s.replyErr
}

func deadlineEngine(t *testing.T) (*Engine, *liveSession, *deadlineSession, protocol.Approval, protocol.Approval) {
	t.Helper()
	e, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{&fakeAdapter{provider: protocol.ProviderCodex}}, ApprovalTimeout: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	ws, err := e.store.AddWorkspace("Repo", t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	sess, err := e.store.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderCodex})
	if err != nil {
		t.Fatal(err)
	}
	turn, _, _, _, err := e.store.StartUserTurn("client", protocol.TurnStartParams{SessionID: sess.ID, Input: protocol.TurnInput{Text: "inspect"}})
	if err != nil {
		t.Fatal(err)
	}
	first, _, err := e.store.CreateApprovalTx(protocol.Approval{SessionID: sess.ID, TurnID: turn.Turn.ID, ProviderCorrelation: "first"})
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := e.store.CreateApprovalTx(protocol.Approval{SessionID: sess.ID, TurnID: turn.Turn.ID, ProviderCorrelation: "second"})
	if err != nil {
		t.Fatal(err)
	}
	ps := &deadlineSession{scriptSession: &scriptSession{events: make(chan harness.Event)}, replies: make(chan approvalReply, 4)}
	ls := &liveSession{sessionID: sess.ID, activeTurnID: turn.Turn.ID, providerSess: ps, approvalCorr: map[string]string{first.ID: "first", second.ID: "second"}}
	e.liveMu.Lock()
	e.live[sess.ID] = ls
	e.liveMu.Unlock()
	return e, ls, ps, first, second
}

func TestApprovalDeadlinesRejectEachRequest(t *testing.T) {
	e, ls, ps, first, second := deadlineEngine(t)
	e.armApprovalDeadline(ls, ps, first.TurnID, first.ID, "first")
	e.armApprovalDeadline(ls, ps, second.TurnID, second.ID, "second")
	want := map[string]bool{"first": true, "second": true}
	for range 2 {
		select {
		case reply := <-ps.replies:
			if !want[reply.correlation] || reply.approve {
				t.Fatalf("unexpected deadline reply: %+v", reply)
			}
			delete(want, reply.correlation)
		case <-time.After(time.Second):
			t.Fatalf("provider is still waiting for: %v", want)
		}
	}
	snap, err := e.store.GetSessionSnapshotWithParams(protocol.SessionGetParams{SessionID: first.SessionID, ItemLimit: 50})
	if err != nil || len(snap.PendingApprovals) != 0 || snap.ActiveTurn == nil || snap.ActiveTurn.State != protocol.TurnRunning {
		t.Fatalf("expired snapshot: %+v err=%v", snap, err)
	}
}

func TestApprovalDeadlineClosesProviderOnDeliveryError(t *testing.T) {
	e, ls, ps, first, _ := deadlineEngine(t)
	ps.replyErr = errors.New("delivery failed")
	e.armApprovalDeadline(ls, ps, first.TurnID, first.ID, "first")
	select {
	case _, open := <-ps.Events():
		if open {
			t.Fatal("provider emitted an event instead of closing")
		}
	case <-time.After(time.Second):
		t.Fatal("provider remained blocked after failed rejection")
	}
}

func TestApprovalDeadlinePreservesOtherRequests(t *testing.T) {
	e, ls, ps, first, second := deadlineEngine(t)
	// Only the first request has reached its deadline; the second still has time.
	e.armApprovalDeadline(ls, ps, first.TurnID, first.ID, "first")
	e.armApprovalDeadline(ls, ps, first.TurnID, first.ID, "first")
	select {
	case reply := <-ps.replies:
		if reply.correlation != "first" || reply.approve {
			t.Fatalf("deadline reply: %+v", reply)
		}
	case <-time.After(time.Second):
		t.Fatal("deadline never rejected the first request")
	}
	snap, err := e.store.GetSessionSnapshotWithParams(protocol.SessionGetParams{SessionID: first.SessionID, ItemLimit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.PendingApprovals) != 1 || snap.PendingApprovals[0].ID != second.ID || snap.ActiveTurn == nil || snap.ActiveTurn.State != protocol.TurnAwaitingUser {
		t.Fatalf("deadline expired another request: %+v", snap)
	}
	if _, err := e.RespondApproval(context.Background(), "client", protocol.ApprovalRespondParams{SessionID: first.SessionID, ApprovalID: second.ID, Approve: true}); err != nil {
		t.Fatal(err)
	}
	select {
	case reply := <-ps.replies:
		if reply.correlation != "second" || !reply.approve {
			t.Fatalf("second reply: %+v", reply)
		}
	case <-time.After(time.Second):
		t.Fatal("second decision never reached provider")
	}
	snap, err = e.store.GetSessionSnapshotWithParams(protocol.SessionGetParams{SessionID: first.SessionID, ItemLimit: 50})
	if err != nil || len(snap.PendingApprovals) != 0 || snap.ActiveTurn == nil || snap.ActiveTurn.State != protocol.TurnRunning {
		t.Fatalf("resolved snapshot: %+v err=%v", snap, err)
	}
}
