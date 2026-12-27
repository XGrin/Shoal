package engine

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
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

type noteSession struct {
	*deadlineSession
	answers []protocol.ApprovalAnswer
}

func (s *noteSession) RespondScoped(_ context.Context, _ string, _ bool, answer protocol.ApprovalAnswer) error {
	s.answers = append(s.answers, answer)
	return nil
}

func TestApprovalNoteDeliveryAndReplay(t *testing.T) {
	e, ls, ps, first, _ := deadlineEngine(t)
	stub := &noteSession{deadlineSession: ps}
	ls.providerSess = stub
	ap, _, err := e.store.CreateApprovalTx(protocol.Approval{SessionID: first.SessionID, TurnID: first.TurnID, Command: "git reset --hard", ApprovalOptions: protocol.ApprovalOptions{Session: true, CanNote: true, NativeNote: true}})
	if err != nil {
		t.Fatal(err)
	}
	ls.approvalCorr[ap.ID] = "third"
	p := protocol.ApprovalRespondParams{SessionID: ap.SessionID, ApprovalID: ap.ID, Approve: true, RequestID: "answer", ApprovalAnswer: protocol.ApprovalAnswer{Scope: protocol.ScopeSession}}
	if _, err := e.RespondApproval(context.Background(), "client", p); err == nil {
		t.Fatal("destructive session grant accepted")
	}
	p.Approve = false
	p.ApprovalAnswer = protocol.ApprovalAnswer{Note: "先看差异"}
	for range 2 {
		if _, err := e.RespondApproval(context.Background(), "client", p); err != nil {
			t.Fatal(err)
		}
	}
	if len(stub.answers) != 1 || stub.answers[0] != p.ApprovalAnswer {
		t.Fatalf("deliveries: %+v", stub.answers)
	}
	snap, err := e.store.GetSessionSnapshotWithParams(protocol.SessionGetParams{SessionID: ap.SessionID})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range snap.Items {
		if it.ID == "item-"+ap.ID {
			var result protocol.Approval
			if err := json.Unmarshal(it.Payload, &result); err != nil || result.Delivery != "sent" || result.Note != p.Note {
				t.Fatalf("record=%+v err=%v", result, err)
			}
			return
		}
	}
	t.Fatal("missing approval")
}

type approvalFlowAdapter struct {
	*steerableTestAdapter
	session *approvalFlowSession
}
type approvalFlowSession struct{ *steerableTestSession }

func (a *approvalFlowAdapter) Start(context.Context, harness.StartOptions) (harness.Session, error) {
	return a.session, nil
}
func (*approvalFlowSession) RespondScoped(context.Context, string, bool, protocol.ApprovalAnswer) error {
	return nil
}

func TestApprovalFollowUpAndWithdrawal(t *testing.T) {
	for _, tc := range []struct {
		name, agent, note, delivery string
		outcome                     harness.SteerOutcome
		followUp, cancel, withdraw  bool
	}{
		{name: "ACP", note: "review", delivery: "sent", followUp: true},
		{name: "cancel", note: "review", delivery: "failed", cancel: true},
		{name: "injected", agent: "Codex", note: "review", outcome: harness.SteerInjected, delivery: "sent"},
		{name: "unavailable", agent: "Codex", note: "review", outcome: harness.SteerPromptRequired, delivery: "sent", followUp: true},
		{name: "whitespace", agent: "Codex", note: " \t　"},
		{name: "withdraw", withdraw: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := protocol.ProviderACP
			if tc.agent == "Codex" {
				provider = protocol.ProviderCodex
			}
			ps := &approvalFlowSession{&steerableTestSession{events: make(chan harness.Event, 8), promptC: make(chan harness.PromptInput, 4), outcome: tc.outcome}}
			adapter := &approvalFlowAdapter{&steerableTestAdapter{provider: provider, steerable: tc.agent == "Codex"}, ps}
			e, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{adapter}})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			ws, err := e.AddWorkspace(protocol.WorkspaceAddParams{Name: "repo", RootPath: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			sess, err := e.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: provider})
			if err != nil {
				t.Fatal(err)
			}
			sub, err := e.Subscribe(sess.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer sub.Close()
			wait := func(kind protocol.EventKind) protocol.SessionEvent {
				t.Helper()
				timeout := time.After(3 * time.Second)
				for {
					select {
					case ev, ok := <-sub.Events:
						if !ok {
							t.Fatal("event stream closed")
						}
						if ev.Kind == kind {
							return ev
						}
					case <-timeout:
						t.Fatalf("waiting for %s", kind)
					}
				}
			}
			prompt := func(want string) {
				t.Helper()
				select {
				case in := <-ps.promptC:
					if in.Text != want {
						t.Fatalf("prompt %q, want %q", in.Text, want)
					}
				case <-time.After(3 * time.Second):
					t.Fatalf("no prompt %q", want)
				}
			}
			start, err := e.StartTurn(t.Context(), "test", protocol.TurnStartParams{SessionID: sess.ID, Input: protocol.TurnInput{Text: "inspect"}})
			if err != nil {
				t.Fatal(err)
			}
			prompt("inspect")
			req := &harness.ApprovalRequest{CorrelationID: "ap", ApprovalOptions: protocol.ApprovalOptions{Agent: tc.agent, CanNote: true}}
			ps.events <- harness.Event{Kind: harness.EventApprovalRequested, Approval: req}
			var ap protocol.Approval
			if err := json.Unmarshal(wait(protocol.EventApprovalRequested).Payload, &ap); err != nil {
				t.Fatal(err)
			}
			record := func() protocol.Approval {
				t.Helper()
				snap, err := e.store.GetSessionSnapshotWithParams(protocol.SessionGetParams{SessionID: sess.ID})
				if err != nil {
					t.Fatal(err)
				}
				for _, it := range snap.Items {
					if it.ID == "item-"+ap.ID {
						var result protocol.Approval
						if err := json.Unmarshal(it.Payload, &result); err != nil {
							t.Fatal(err)
						}
						return result
					}
				}
				t.Fatal("missing record")
				return protocol.Approval{}
			}
			if tc.withdraw {
				ps.events <- harness.Event{Kind: harness.EventApprovalWithdrawn, Approval: req}
				wait(protocol.EventApprovalExpired)
				if got := record(); got.Status != protocol.ApprovalExpired || got.EndReason != "unneeded" {
					t.Fatalf("withdrawal: %+v", got)
				}
				return
			}
			p := protocol.ApprovalRespondParams{SessionID: sess.ID, ApprovalID: ap.ID, RequestID: "deny", ApprovalAnswer: protocol.ApprovalAnswer{Note: tc.note}}
			for range 2 {
				if _, err := e.RespondApproval(t.Context(), "test", p); err != nil {
					t.Fatal(err)
				}
			}
			before := tc.delivery
			if tc.followUp || tc.cancel {
				before = "pending"
			}
			if got := record(); got.Delivery != before || got.Note != strings.TrimSpace(tc.note) {
				t.Fatalf("before finish: %+v", got)
			}
			e.liveMu.Lock()
			ls := e.live[sess.ID]
			e.liveMu.Unlock()
			if tc.cancel {
				e.finishTurn(ls, start.Turn.ID, protocol.TurnCancelled, "", protocol.EventTurnCancelled)
			} else {
				e.finishTurn(ls, start.Turn.ID, protocol.TurnCompleted, "", protocol.EventTurnFinished)
			}
			if tc.followUp {
				prompt(tc.note)
			}
			if got := record(); got.Delivery != tc.delivery {
				t.Fatalf("after finish: %+v", got)
			}
			current, err := e.store.GetSession(sess.ID)
			if err != nil || (current.ActiveTurnID != "") != tc.followUp || len(ps.promptC) != 0 {
				t.Fatalf("unexpected follow-up: active=%q err=%v", current.ActiveTurnID, err)
			}
			ps.mu.Lock()
			defer ps.mu.Unlock()
			if tc.outcome != "" {
				if len(ps.steers) != 1 || ps.steers[0].Text != tc.note {
					t.Fatalf("steers: %+v", ps.steers)
				}
			} else if len(ps.steers) != 0 {
				t.Fatal("unexpected steer")
			}
		})
	}
}
