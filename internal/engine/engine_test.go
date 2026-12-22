package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/storage"
)

type fakeAdapter struct {
	provider protocol.Provider
	mu       sync.Mutex
	sessions []*fakeSession
	lastOpts harness.StartOptions
}

func (a *fakeAdapter) Provider() protocol.Provider { return a.provider }
func (a *fakeAdapter) Capabilities() protocol.Capabilities {
	return protocol.Capabilities{
		PermissionModes: []protocol.PermissionMode{protocol.PermReadOnly, protocol.PermAsk, protocol.PermWorkspaceWrite},
		Provider:        a.provider,
		Available:       true,
		Resume:          true,
		Cancel:          true,
		Approvals:       true,
		Streaming:       true,
	}
}
func (a *fakeAdapter) Start(_ context.Context, opts harness.StartOptions) (harness.Session, error) {
	s := &fakeSession{
		id:         "fake-prov-1",
		events:     make(chan harness.Event, 64),
		approvalCh: make(chan bool, 1),
		cancelCh:   make(chan struct{}, 1),
	}
	a.mu.Lock()
	a.sessions = append(a.sessions, s)
	a.lastOpts = opts
	a.mu.Unlock()
	return s, nil
}
func (a *fakeAdapter) Resume(ctx context.Context, opts harness.ResumeOptions) (harness.Session, error) {
	s, err := a.Start(ctx, opts.StartOptions)
	if err != nil {
		return nil, err
	}
	s.(*fakeSession).id = opts.ProviderSessionID
	return s, nil
}

type fakeSession struct {
	id         string
	events     chan harness.Event
	approvalCh chan bool
	cancelCh   chan struct{}
	closeMu    sync.Mutex
	closed     bool
}

func (s *fakeSession) ProviderSessionID() string    { return s.id }
func (s *fakeSession) Events() <-chan harness.Event { return s.events }

// emit sends while the session is open. A prompt goroutine can still be emitting when the
// engine closes the session, as real processes are still writing when they are torn down;
// its remaining events are dropped instead of panicking on the closed channel.
func (s *fakeSession) emit(ev harness.Event) {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	if !s.closed {
		s.events <- ev
	}
}
func (s *fakeSession) Prompt(_ context.Context, input harness.PromptInput) error {
	go func() {
		switch input.Text {
		case "thinking-idempotent":
			// Completed before delta + late delta + duplicate completion must not panic or revert to streaming.
			s.emit(harness.Event{Kind: harness.EventThinkingCompleted, ItemID: "th-idem", Text: "final thought"})
			s.emit(harness.Event{Kind: harness.EventThinkingDelta, ItemID: "th-idem", Text: "late delta"})
			s.emit(harness.Event{Kind: harness.EventThinkingCompleted, ItemID: "th-idem", Text: "dup thought"})
			s.emit(harness.Event{Kind: harness.EventTurnCompleted})
		case "thinking-eof-crash":
			// Emit streaming thinking delta then crash/close channel without EventThinkingCompleted or EventTurnFailed.
			s.emit(harness.Event{Kind: harness.EventThinkingDelta, ItemID: "th-crash", Text: "halfway thinking"})
			_ = s.Close()
		case "thinking-flow":
			s.emit(harness.Event{Kind: harness.EventThinkingDelta, ItemID: "th-1", Text: "Plan: "})
			s.emit(harness.Event{Kind: harness.EventThinkingDelta, ItemID: "th-1", Text: "remove test.txt"})
			s.emit(harness.Event{Kind: harness.EventThinkingCompleted, ItemID: "th-1", Text: "Plan: remove test.txt"})
			s.emit(harness.Event{Kind: harness.EventToolStarted, ItemID: "tc-1", Tool: &harness.ToolInfo{
				ToolCallID: "tc-1", Name: "Shell", Category: "Shell", Summary: "trash test.txt", Command: "trash test.txt", Status: "running",
			}})
			s.emit(harness.Event{Kind: harness.EventToolCompleted, ItemID: "tc-1", Tool: &harness.ToolInfo{
				ToolCallID: "tc-1", Name: "Shell", Category: "Shell", Summary: "trash test.txt", Command: "trash test.txt", Output: "ok", Status: "completed",
			}})
			s.emit(harness.Event{Kind: harness.EventMessageDelta, ItemID: "msg-after", Text: "Deleted test.txt."})
			s.emit(harness.Event{Kind: harness.EventMessageCompleted, ItemID: "msg-after", Text: "Deleted test.txt."})
			s.emit(harness.Event{Kind: harness.EventTurnCompleted})
		case "approve-flow":
			s.emit(harness.Event{
				Kind:   harness.EventToolStarted,
				ItemID: "t1",
				Tool:   &harness.ToolInfo{ToolCallID: "t1", Name: "Bash", Command: "go test ./...", Status: "running"},
			})
			s.emit(harness.Event{
				Kind: harness.EventApprovalRequested,
				Approval: &harness.ApprovalRequest{
					CorrelationID: "corr-1",
					ToolName:      "Bash",
					Command:       "go test ./...",
					Risk:          "high",
				},
			})
			select {
			case ok := <-s.approvalCh:
				status := "failed"
				msg := "denied"
				if ok {
					status = "completed"
					msg = "approved-and-done"
				}
				s.emit(harness.Event{
					Kind:   harness.EventToolCompleted,
					ItemID: "t1",
					Tool:   &harness.ToolInfo{ToolCallID: "t1", Name: "Bash", Command: "go test ./...", Status: status},
				})
				s.emit(harness.Event{Kind: harness.EventMessageDelta, ItemID: "m1", Text: msg})
				s.emit(harness.Event{Kind: harness.EventMessageCompleted, ItemID: "m1", Text: msg})
				s.emit(harness.Event{Kind: harness.EventTurnCompleted})
			case <-s.cancelCh:
				s.emit(harness.Event{Kind: harness.EventTurnCancelled})
			}
		default:
			s.emit(harness.Event{Kind: harness.EventMessageDelta, ItemID: "m1", Text: "echo:"})
			s.emit(harness.Event{Kind: harness.EventMessageDelta, ItemID: "m1", Text: input.Text})
			s.emit(harness.Event{Kind: harness.EventMessageCompleted, ItemID: "m1", Text: "echo:" + input.Text})
			s.emit(harness.Event{Kind: harness.EventTurnCompleted})
		}
	}()
	return nil
}
func (s *fakeSession) Cancel(_ context.Context) error {
	select {
	case s.cancelCh <- struct{}{}:
	default:
	}
	return nil
}
func (s *fakeSession) RespondApproval(_ context.Context, _ string, approve bool) error {
	select {
	case s.approvalCh <- approve:
	default:
	}
	return nil
}
func (s *fakeSession) Close() error {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	if !s.closed {
		s.closed = true
		close(s.events)
	}
	return nil
}

// Engine.Close closes provider sessions before waiting for turn goroutines, so a prompt
// goroutine can still be pending when its session closes; the fake must drop those events
// rather than take the whole test binary down with a send on a closed channel.
func TestFakeSessionDropsEventsEmittedAfterClose(t *testing.T) {
	s := &fakeSession{events: make(chan harness.Event, 64), approvalCh: make(chan bool, 1), cancelCh: make(chan struct{}, 1)}
	if err := s.Prompt(context.Background(), harness.PromptInput{Text: "x"}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	time.Sleep(10 * time.Millisecond)
}

func TestEngineLockTurnApprovalIdempotencyAndZeroGapReplay(t *testing.T) {
	dataDir := t.TempDir()
	ad := &fakeAdapter{provider: protocol.ProviderCodex}

	eng, err := Open(Config{DataDir: dataDir, Adapters: []harness.Adapter{ad}})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	// Second Engine on same dataDir must fail due to InstanceLock.
	if _, err := Open(Config{DataDir: dataDir, Adapters: []harness.Adapter{ad}}); err == nil {
		t.Fatalf("expected second Engine on same DataDir to fail instance lock")
	}

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "Shoal", RootPath: t.TempDir()})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderCodex,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	sub, err := eng.Subscribe(sess.ID, 0)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Close()

	ctx := context.Background()
	turnRes, err := eng.StartTurn(ctx, "client-1", protocol.TurnStartParams{
		SessionID: sess.ID,
		RequestID: "req-approve-1",
		Input:     protocol.TurnInput{Text: "approve-flow"},
	})
	if err != nil {
		t.Fatalf("StartTurn: %v", err)
	}

	// Idempotent duplicate request returns same turn.
	dupRes, err := eng.StartTurn(ctx, "client-1", protocol.TurnStartParams{
		SessionID: sess.ID,
		RequestID: "req-approve-1",
		Input:     protocol.TurnInput{Text: "approve-flow"},
	})
	if err != nil || dupRes.Turn.ID != turnRes.Turn.ID {
		t.Fatalf("idempotent replay failed: res=%+v err=%v", dupRes, err)
	}

	// Concurrent second turn while active must fail with ErrSessionBusy.
	if _, err := eng.StartTurn(ctx, "client-2", protocol.TurnStartParams{
		SessionID: sess.ID,
		RequestID: "req-other",
		Input:     protocol.TurnInput{Text: "overlap"},
	}); !errors.Is(err, storage.ErrSessionBusy) {
		t.Fatalf("expected ErrSessionBusy, got %v", err)
	}

	// Consume events until approval.requested, then race two clients approving -> exactly one wins.
	var lastSeq int64
	var approvalID string
	for approvalID == "" {
		select {
		case ev := <-sub.Events:
			if ev.Seq != lastSeq+1 {
				t.Fatalf("event gap: prev=%d got=%d", lastSeq, ev.Seq)
			}
			lastSeq = ev.Seq
			if ev.Kind == protocol.EventApprovalRequested {
				snap, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID})
				if err != nil || len(snap.PendingApprovals) != 1 {
					t.Fatalf("expected 1 pending approval in snapshot, got %+v err=%v", snap.PendingApprovals, err)
				}
				approvalID = snap.PendingApprovals[0].ID
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for approval.requested")
		}
	}

	var wg sync.WaitGroup
	var wins, conflicts int
	var resMu sync.Mutex
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(approve bool) {
			defer wg.Done()
			_, err := eng.RespondApproval(ctx, "client-race", protocol.ApprovalRespondParams{
				SessionID:  sess.ID,
				ApprovalID: approvalID,
				Approve:    approve,
			})
			resMu.Lock()
			if err == nil {
				wins++
			} else if errors.Is(err, storage.ErrApprovalConflict) {
				conflicts++
			}
			resMu.Unlock()
		}(true)
	}
	wg.Wait()
	if wins != 1 || conflicts != 1 {
		t.Fatalf("expected exactly 1 approval winner and 1 conflict, got wins=%d conflicts=%d", wins, conflicts)
	}

	// Wait for turn.finished with strictly continuous seq.
	finished := false
	for !finished {
		select {
		case ev := <-sub.Events:
			if ev.Seq != lastSeq+1 {
				t.Fatalf("event gap after approval: prev=%d got=%d", lastSeq, ev.Seq)
			}
			lastSeq = ev.Seq
			if ev.Kind == protocol.EventTurnFinished {
				finished = true
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for turn.finished")
		}
	}

	// Late subscriber catching up from afterSeq=2 must receive continuous seq 3..lastSeq with zero gaps.
	catchup, err := eng.Subscribe(sess.ID, 2)
	if err != nil {
		t.Fatalf("catchup Subscribe: %v", err)
	}
	defer catchup.Close()

	expected := int64(3)
	for expected <= lastSeq {
		select {
		case ev := <-catchup.Events:
			if ev.Seq != expected {
				t.Fatalf("catchup seq mismatch: want %d got %d", expected, ev.Seq)
			}
			expected++
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for catchup seq %d", expected)
		}
	}
}

type scriptAdapter struct {
	provider   protocol.Provider
	startDelay time.Duration
	promptErr  error
	wedge      bool
	prompted   chan struct{}
	opened     chan *scriptSession
	prompts    chan string
}

func (a *scriptAdapter) Provider() protocol.Provider { return a.provider }
func (a *scriptAdapter) Capabilities() protocol.Capabilities {
	return protocol.Capabilities{PermissionModes: []protocol.PermissionMode{protocol.PermAsk, protocol.PermWorkspaceWrite, protocol.PermReadOnly}, Provider: a.provider, Available: true, Cancel: true, Streaming: true}
}
func (a *scriptAdapter) Start(ctx context.Context, _ harness.StartOptions) (harness.Session, error) {
	if a.startDelay > 0 {
		select {
		case <-time.After(a.startDelay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	s := &scriptSession{
		events:    make(chan harness.Event, 32),
		promptErr: a.promptErr,
		wedge:     a.wedge,
		prompted:  a.prompted,
		prompts:   a.prompts,
	}
	if a.opened != nil {
		a.opened <- s
	}
	return s, nil
}
func (a *scriptAdapter) Resume(ctx context.Context, opts harness.ResumeOptions) (harness.Session, error) {
	return a.Start(ctx, opts.StartOptions)
}

type scriptSession struct {
	events    chan harness.Event
	promptErr error
	wedge     bool
	prompted  chan struct{}
	prompts   chan string
	once      sync.Once
}

func (s *scriptSession) ProviderSessionID() string    { return "script-1" }
func (s *scriptSession) Events() <-chan harness.Event { return s.events }
func (s *scriptSession) Prompt(_ context.Context, input harness.PromptInput) error {
	if s.prompts != nil {
		s.prompts <- input.Text
	}
	if s.prompted != nil {
		select {
		case s.prompted <- struct{}{}:
		default:
		}
	}
	if s.promptErr != nil {
		return s.promptErr
	}
	return nil
}
func (s *scriptSession) Cancel(_ context.Context) error {
	// If wedge == true, intentionally ignore cancel so watchdog must escalate!
	return nil
}
func (s *scriptSession) RespondApproval(_ context.Context, _ string, _ bool) error { return nil }
func (s *scriptSession) Close() error {
	s.once.Do(func() { close(s.events) })
	return nil
}

func TestEngineEarlyCancelWatchdogPromptErrorAndCloseInterrupt(t *testing.T) {
	ctx := context.Background()

	// 1. Early cancel before slow Start completes -> cancelled without calling Prompt.
	prompted := make(chan struct{}, 1)
	eng1, err := Open(Config{
		DataDir:  t.TempDir(),
		Adapters: []harness.Adapter{&scriptAdapter{provider: protocol.ProviderCodex, startDelay: 120 * time.Millisecond, prompted: prompted}},
	})
	if err != nil {
		t.Fatalf("Open eng1: %v", err)
	}
	defer eng1.Close()

	ws1, _ := eng1.AddWorkspace(protocol.WorkspaceAddParams{Name: "W1", RootPath: t.TempDir()})
	s1, _ := eng1.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws1.ID, Provider: protocol.ProviderCodex})
	sub1, _ := eng1.Subscribe(s1.ID, 0)
	defer sub1.Close()

	if _, err := eng1.StartTurn(ctx, "c1", protocol.TurnStartParams{SessionID: s1.ID, Input: protocol.TurnInput{Text: "slow start"}}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	if _, err := eng1.CancelTurn(ctx, s1.ID, ""); err != nil {
		t.Fatalf("early CancelTurn: %v", err)
	}
	for {
		select {
		case ev := <-sub1.Events:
			if ev.Kind == protocol.EventTurnCancelled {
				goto doneEarlyCancel
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for early cancel")
		}
	}
doneEarlyCancel:
	select {
	case <-prompted:
		t.Fatal("Prompt should not have been invoked after early cancel")
	default:
	}

	// 2. Cancel watchdog escalates when provider ignores Cancel().
	prompted2 := make(chan struct{}, 1)
	eng2, err := Open(Config{
		DataDir:     t.TempDir(),
		Adapters:    []harness.Adapter{&scriptAdapter{provider: protocol.ProviderCodex, wedge: true, prompted: prompted2}},
		CancelGrace: 80 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Open eng2: %v", err)
	}
	defer eng2.Close()

	ws2, _ := eng2.AddWorkspace(protocol.WorkspaceAddParams{Name: "W2", RootPath: t.TempDir()})
	s2, _ := eng2.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws2.ID, Provider: protocol.ProviderCodex})
	sub2, _ := eng2.Subscribe(s2.ID, 0)
	defer sub2.Close()

	if _, err := eng2.StartTurn(ctx, "c1", protocol.TurnStartParams{SessionID: s2.ID, Input: protocol.TurnInput{Text: "wedge"}}); err != nil {
		t.Fatalf("StartTurn wedge: %v", err)
	}
	<-prompted2
	if _, err := eng2.CancelTurn(ctx, s2.ID, ""); err != nil {
		t.Fatalf("CancelTurn wedge: %v", err)
	}
	for {
		select {
		case ev := <-sub2.Events:
			if ev.Kind == protocol.EventTurnCancelled {
				goto doneWatchdog
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for cancel watchdog escalation")
		}
	}
doneWatchdog:

	// 3. Synchronous Prompt error fails turn AND Engine.Close() returns promptly (no leaked goroutine).
	eng3, err := Open(Config{
		DataDir:  t.TempDir(),
		Adapters: []harness.Adapter{&scriptAdapter{provider: protocol.ProviderCodex, promptErr: errors.New("invalid model")}},
	})
	if err != nil {
		t.Fatalf("Open eng3: %v", err)
	}
	ws3, _ := eng3.AddWorkspace(protocol.WorkspaceAddParams{Name: "W3", RootPath: t.TempDir()})
	s3, _ := eng3.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws3.ID, Provider: protocol.ProviderCodex})
	sub3, _ := eng3.Subscribe(s3.ID, 0)
	if _, err := eng3.StartTurn(ctx, "c1", protocol.TurnStartParams{SessionID: s3.ID, Input: protocol.TurnInput{Text: "bad"}}); err != nil {
		t.Fatalf("StartTurn bad: %v", err)
	}
	for {
		select {
		case ev := <-sub3.Events:
			if ev.Kind == protocol.EventTurnFailed {
				goto donePromptErr
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for turn.failed on prompt error")
		}
	}
donePromptErr:
	sub3.Close()
	closeDone := make(chan error, 1)
	go func() { closeDone <- eng3.Close() }()
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("eng3.Close: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("eng3.Close hung after synchronous Prompt failure")
	}

	// 4. Engine.Close() during active turn marks turn interrupted cleanly.
	dataDir4 := t.TempDir()
	prompted4 := make(chan struct{}, 1)
	eng4, err := Open(Config{
		DataDir:  dataDir4,
		Adapters: []harness.Adapter{&scriptAdapter{provider: protocol.ProviderCodex, wedge: true, prompted: prompted4}},
	})
	if err != nil {
		t.Fatalf("Open eng4: %v", err)
	}
	ws4, _ := eng4.AddWorkspace(protocol.WorkspaceAddParams{Name: "W4", RootPath: t.TempDir()})
	s4, _ := eng4.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws4.ID, Provider: protocol.ProviderCodex})
	if _, err := eng4.StartTurn(ctx, "c1", protocol.TurnStartParams{SessionID: s4.ID, Input: protocol.TurnInput{Text: "run"}}); err != nil {
		t.Fatalf("StartTurn eng4: %v", err)
	}
	<-prompted4
	if err := eng4.Close(); err != nil {
		t.Fatalf("eng4.Close during active turn: %v", err)
	}
	eng4Reopen, err := Open(Config{DataDir: dataDir4})
	if err != nil {
		t.Fatalf("reopen eng4: %v", err)
	}
	defer eng4Reopen.Close()
	snap4, err := eng4Reopen.GetSessionSnapshot(protocol.SessionGetParams{SessionID: s4.ID})
	if err != nil {
		t.Fatalf("GetSessionSnapshot eng4: %v", err)
	}
	if snap4.ActiveTurn != nil {
		t.Fatalf("expected no active turn after graceful shutdown, got %+v", snap4.ActiveTurn)
	}
}

func TestEnginePaginatedReplayOver2000EventsAndSlowSubscriberEviction(t *testing.T) {
	eng, err := Open(Config{
		DataDir:  t.TempDir(),
		Adapters: []harness.Adapter{&fakeAdapter{provider: protocol.ProviderCodex}},
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	ws, _ := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "Big", RootPath: t.TempDir()})
	sess, _ := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderCodex})

	// Seed 2,150 persisted events (> 4 pages of replayPageSize=500).
	const totalEvents = 2150
	for i := 1; i <= totalEvents; i++ {
		ev, err := eng.Store().UpsertItemAndEventTx(protocol.Item{
			ID:        "item-bulk",
			SessionID: sess.ID,
			Kind:      protocol.ItemAssistantMessage,
			Status:    "streaming",
			Payload:   []byte(`{"text":"x"}`),
		}, protocol.EventMessageDelta, []byte(`{"delta":"x"}`))
		if err != nil || ev.Seq != int64(i) {
			t.Fatalf("seed event %d: ev=%+v err=%v", i, ev, err)
		}
	}

	sub, err := eng.Subscribe(sess.ID, 0)
	if err != nil {
		t.Fatalf("Subscribe bulk: %v", err)
	}
	defer sub.Close()

	for want := int64(1); want <= totalEvents; want++ {
		select {
		case ev, ok := <-sub.Events:
			if !ok {
				t.Fatalf("subscription closed early at seq %d (evicted=%v)", want, sub.Evicted())
			}
			if ev.Seq != want {
				t.Fatalf("paginated replay seq gap: want %d got %d", want, ev.Seq)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out reading paginated replay at seq %d", want)
		}
	}

	// Slow subscriber that never drains gets evicted without blocking a healthy subscriber.
	slow, err := eng.Subscribe(sess.ID, totalEvents)
	if err != nil {
		t.Fatalf("Subscribe slow: %v", err)
	}
	defer slow.Close()
	fast, err := eng.Subscribe(sess.ID, totalEvents)
	if err != nil {
		t.Fatalf("Subscribe fast: %v", err)
	}
	defer fast.Close()

	// Drain each burst before publishing the next so only the slow subscriber backs up.
	deadline := time.After(3 * time.Second)
	received := 0
	for i := 1; i <= 600; i++ {
		ev := protocol.SessionEvent{
			SessionID: sess.ID,
			Seq:       int64(totalEvents + i),
			Kind:      protocol.EventMessageDelta,
		}
		eng.publish(ev)
		if i%64 != 0 && i != 600 {
			continue
		}
		for received < i {
			select {
			case ev, ok := <-fast.Events:
				received++
				if !ok || ev.Seq != int64(totalEvents+received) {
					t.Fatalf("fast subscriber event %d: seq=%d open=%v", received, ev.Seq, ok)
				}
			case <-deadline:
				t.Fatalf("healthy subscriber stalled after %d events", received)
			}
		}
	}

	if !slow.Evicted() {
		t.Fatalf("expected slow subscriber Evicted() == true")
	}
}

func TestSubscribeOutOfOrderPublishReplaysGapWithoutDropping(t *testing.T) {
	eng, err := Open(Config{
		DataDir:  t.TempDir(),
		Adapters: []harness.Adapter{&fakeAdapter{provider: protocol.ProviderCodex}},
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "Order", RootPath: t.TempDir()})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderCodex})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	sub, err := eng.Subscribe(sess.ID, 0)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Close()

	ev1, err := eng.Store().RecordPlanUpdate(sess.ID, "", protocol.Plan{
		Steps: []protocol.PlanStep{{Step: "First", Status: protocol.PlanStepInProgress}},
	})
	if err != nil {
		t.Fatalf("RecordPlanUpdate: %v", err)
	}
	ev2, err := eng.Store().UpsertItemAndEventTx(protocol.Item{
		ID:        "item-after-plan",
		SessionID: sess.ID,
		Kind:      protocol.ItemAssistantMessage,
		Status:    "completed",
		Payload:   []byte(`{"text":"done"}`),
	}, protocol.EventMessageCompleted, nil)
	if err != nil {
		t.Fatalf("UpsertItemAndEventTx: %v", err)
	}
	ev3, err := eng.Store().RecordPlanUpdate(sess.ID, "", protocol.Plan{
		Steps: []protocol.PlanStep{{Step: "First", Status: protocol.PlanStepCompleted}},
	})
	if err != nil {
		t.Fatalf("RecordPlanUpdate 2: %v", err)
	}

	// Publish out of order: seq 2 arrives before seq 1, then seq 1, then seq 3.
	eng.publish(ev2)
	eng.publish(ev1)
	eng.publish(ev3)

	wantSeqs := []int64{ev1.Seq, ev2.Seq, ev3.Seq}
	wantKinds := []protocol.EventKind{protocol.EventPlanUpdated, protocol.EventMessageCompleted, protocol.EventPlanUpdated}
	for i := range wantSeqs {
		select {
		case got, ok := <-sub.Events:
			if !ok {
				t.Fatalf("subscription closed early at event %d (evicted=%v)", i, sub.Evicted())
			}
			if got.Seq != wantSeqs[i] || got.Kind != wantKinds[i] {
				t.Fatalf("event %d: got seq=%d kind=%s, want seq=%d kind=%s", i, got.Seq, got.Kind, wantSeqs[i], wantKinds[i])
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for event %d (want seq=%d kind=%s)", i, wantSeqs[i], wantKinds[i])
		}
	}
}

type configurableFakeAdapter struct {
	fakeAdapter
	bin string
}

func (a *configurableFakeAdapter) BinaryOverride() string        { return a.bin }
func (a *configurableFakeAdapter) SetBinaryOverride(path string) { a.bin = path }
func (a *configurableFakeAdapter) Capabilities() protocol.Capabilities {
	caps := a.fakeAdapter.Capabilities()
	caps.BinaryPath = a.bin
	caps.Available = a.bin != ""
	return caps
}

func TestEngineConfigureAndInstallProviderValidation(t *testing.T) {
	dataDir := t.TempDir()
	ad1 := &configurableFakeAdapter{fakeAdapter: fakeAdapter{provider: protocol.ProviderCodex}}
	eng, err := Open(Config{
		DataDir:  dataDir,
		Adapters: []harness.Adapter{ad1},
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	// Reject directory, nonexistent path, and non-executable file as executable path.
	if _, err := eng.ConfigureProvider(protocol.ProviderConfigureParams{
		Provider:   protocol.ProviderCodex,
		BinaryPath: dataDir,
	}); err == nil {
		t.Fatalf("expected error when configuring a directory as executable path")
	}
	if _, err := eng.ConfigureProvider(protocol.ProviderConfigureParams{
		Provider:   protocol.ProviderCodex,
		BinaryPath: filepath.Join(dataDir, "does-not-exist"),
	}); err == nil {
		t.Fatalf("expected error when configuring nonexistent executable path")
	}
	nonExec := filepath.Join(dataDir, "plain.txt")
	if err := os.WriteFile(nonExec, []byte("not-exec"), 0o600); err != nil {
		t.Fatalf("write nonExec: %v", err)
	}
	if _, err := eng.ConfigureProvider(protocol.ProviderConfigureParams{
		Provider:   protocol.ProviderCodex,
		BinaryPath: nonExec,
	}); err == nil {
		t.Fatalf("expected error when configuring non-executable file")
	}

	// Reject unknown provider on install.
	if _, err := eng.InstallProvider(context.Background(), protocol.Provider("evil-shell")); err == nil {
		t.Fatalf("expected InstallProvider to reject non-catalog provider")
	}

	// Persist valid executable path and verify restoration across Engine restart.
	customBin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cap, err := eng.ConfigureProvider(protocol.ProviderConfigureParams{
		Provider:   protocol.ProviderCodex,
		BinaryPath: customBin,
	})
	if err != nil {
		t.Fatalf("ConfigureProvider: %v", err)
	}
	if !cap.Available || cap.BinaryPath != customBin {
		t.Fatalf("unexpected capabilities after configure: %+v", cap)
	}

	// Verify DeleteSession closes active subscriptions and publishes the deletion.
	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "Del", RootPath: t.TempDir()})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderCodex})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	sub, err := eng.Subscribe(sess.ID, 0)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	deletedCh := make(chan string, 1)
	unreg := eng.AddHostHook(func(ev protocol.SessionEvent) {
		if ev.Kind == protocol.EventSessionDeleted {
			deletedCh <- ev.SessionID
		}
	})
	defer unreg()

	if err := eng.DeleteSession(sess.ID); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	select {
	case got := <-deletedCh:
		if got != sess.ID {
			t.Fatalf("deleted hook got %q, want %q", got, sess.ID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for session deleted hook")
	}
	select {
	case _, open := <-sub.Events:
		if open {
			t.Fatalf("expected subscription channel closed after DeleteSession")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for subscription to close after DeleteSession")
	}

	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	ad2 := &configurableFakeAdapter{fakeAdapter: fakeAdapter{provider: protocol.ProviderCodex}}
	eng2, err := Open(Config{
		DataDir:  dataDir,
		Adapters: []harness.Adapter{ad2},
	})
	if err != nil {
		t.Fatalf("Reopen: %v", err)
	}
	defer eng2.Close()

	list := eng2.ListProviders()
	if len(list) != 1 || list[0].BinaryPath != customBin {
		t.Fatalf("expected persisted custom binary path %q after reopen, got %+v", customBin, list)
	}
}

func TestEngineThinkingPersistenceAndOrder(t *testing.T) {
	ad := &fakeAdapter{provider: protocol.ProviderPi}

	eng, err := Open(Config{
		DataDir:  t.TempDir(),
		Adapters: []harness.Adapter{ad},
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{RootPath: t.TempDir()})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderPi,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	sub, err := eng.Subscribe(sess.ID, 0)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Close()

	if _, err := eng.StartTurn(context.Background(), "cli-1", protocol.TurnStartParams{
		SessionID: sess.ID,
		Input:     protocol.TurnInput{Text: "thinking-flow"},
	}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}

	var sawThinkDelta, sawThinkDone, sawTurnDone bool
	timeout := time.After(4 * time.Second)
	for !sawTurnDone {
		select {
		case ev := <-sub.Events:
			switch ev.Kind {
			case protocol.EventThinkingDelta:
				sawThinkDelta = true
			case protocol.EventThinkingCompleted:
				sawThinkDone = true
			case protocol.EventTurnFinished:
				sawTurnDone = true
			}
		case <-timeout:
			t.Fatal("timed out waiting for turn with thinking to finish")
		}
	}
	if !sawThinkDelta || !sawThinkDone {
		t.Fatalf("expected EventThinkingDelta and EventThinkingCompleted, got delta=%v done=%v", sawThinkDelta, sawThinkDone)
	}

	snap, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID})
	if err != nil {
		t.Fatalf("GetSessionSnapshot: %v", err)
	}
	if len(snap.Items) != 4 {
		t.Fatalf("expected 4 items (user, thinking, tool, assistant), got %d: %+v", len(snap.Items), snap.Items)
	}
	wantKinds := []protocol.ItemKind{
		protocol.ItemUserMessage,
		protocol.ItemThinking,
		protocol.ItemToolCall,
		protocol.ItemAssistantMessage,
	}
	for i, wk := range wantKinds {
		if snap.Items[i].Kind != wk {
			t.Fatalf("item[%d] kind=%s, want %s", i, snap.Items[i].Kind, wk)
		}
	}
	var mp protocol.MessagePayload
	if err := json.Unmarshal(snap.Items[1].Payload, &mp); err != nil || mp.Text != "Plan: remove test.txt" {
		t.Fatalf("unexpected thinking payload: %q err=%v", string(snap.Items[1].Payload), err)
	}
}

func TestEngineThinkingIdempotentCompletionAndEOFReconciliation(t *testing.T) {
	ad := &fakeAdapter{provider: protocol.ProviderPi}
	eng, err := Open(Config{
		DataDir:  t.TempDir(),
		Adapters: []harness.Adapter{ad},
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{RootPath: t.TempDir()})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderPi,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	sub, err := eng.Subscribe(sess.ID, 0)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Close()

	// 1. Completed thinking item absorbs late delta & duplicate completion without panic or reverting to streaming.
	if _, err := eng.StartTurn(context.Background(), "cli-1", protocol.TurnStartParams{
		SessionID: sess.ID,
		Input:     protocol.TurnInput{Text: "thinking-idempotent"},
	}); err != nil {
		t.Fatalf("StartTurn thinking-idempotent: %v", err)
	}
	for {
		select {
		case ev := <-sub.Events:
			if ev.Kind == protocol.EventTurnFinished {
				goto checkIdem
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timeout waiting for thinking-idempotent")
		}
	}
checkIdem:
	snap, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID})
	if err != nil {
		t.Fatalf("GetSessionSnapshot: %v", err)
	}
	var thinkItem protocol.Item
	for _, it := range snap.Items {
		if it.Kind == protocol.ItemThinking {
			thinkItem = it
		}
	}
	if thinkItem.Status != "completed" {
		t.Fatalf("expected completed thinking status, got %q", thinkItem.Status)
	}
	var mp protocol.MessagePayload
	if err := json.Unmarshal(thinkItem.Payload, &mp); err != nil || mp.Text != "final thought" {
		t.Fatalf("late delta or dup completion overwrote thinking text: %q", mp.Text)
	}

	// 2. Unexpected EOF mid-thinking must finalize open thinking item to "completed" (never stuck "streaming").
	if _, err := eng.StartTurn(context.Background(), "cli-1", protocol.TurnStartParams{
		SessionID: sess.ID,
		Input:     protocol.TurnInput{Text: "thinking-eof-crash"},
	}); err != nil {
		t.Fatalf("StartTurn thinking-eof-crash: %v", err)
	}
	for {
		select {
		case ev := <-sub.Events:
			if ev.Kind == protocol.EventTurnFailed {
				goto checkEOF
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timeout waiting for thinking-eof-crash")
		}
	}
checkEOF:
	snap2, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID})
	if err != nil {
		t.Fatalf("GetSessionSnapshot after EOF: %v", err)
	}
	for _, it := range snap2.Items {
		if it.Kind == protocol.ItemThinking && it.Status == "streaming" {
			t.Fatalf("thinking item %s left stuck in streaming after provider EOF", it.ID)
		}
	}
}

type expiredThreadAdapter struct{ *fakeAdapter }

func (*expiredThreadAdapter) Resume(context.Context, harness.ResumeOptions) (harness.Session, error) {
	return nil, errors.New("expired thread")
}

func TestFreshRuntimeResetsUsage(t *testing.T) {
	ad := &expiredThreadAdapter{&fakeAdapter{provider: protocol.ProviderPi}}
	e, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	root := t.TempDir()
	ws, err := e.store.AddWorkspace("test", root, "")
	if err != nil {
		t.Fatal(err)
	}
	sess, err := e.store.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi})
	if err != nil {
		t.Fatal(err)
	}
	tr, _, _, _, err := e.store.StartUserTurn("test", protocol.TurnStartParams{SessionID: sess.ID, Input: protocol.TurnInput{Text: "test"}})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.store.RecordProviderThread(sess.ID, sess.Provider, "expired", false); err != nil {
		t.Fatal(err)
	}
	if _, err = e.store.RecordContextUsage(sess.ID, tr.Turn.ID, sess.Model, protocol.ContextUsage{Window: 4096}); err != nil {
		t.Fatal(err)
	}
	sess, err = e.store.GetSession(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.ensureLiveSession(sess, root); err != nil {
		t.Fatal(err)
	}
	current, err := e.store.GetSession(sess.ID)
	if err != nil || current.Usage.Valid() {
		t.Fatalf("fresh runtime retained usage: %v", err)
	}
}
