package codex

import (
	"encoding/json"
	"testing"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

func newUnitCodexSession() *session {
	return &session{
		threadID:         "thread-1",
		activeTurnID:     "turn-1",
		turnActive:       true,
		events:           make(chan harness.Event, 32),
		completedItems:   make(map[string]struct{}),
		completedTurns:   make(map[string]struct{}),
		startedThinking:  make(map[string]bool),
		pendingApprovals: make(map[string]pendingApproval),
	}
}

func TestCodexCompactionAndDeduplication(t *testing.T) {
	s := newUnitCodexSession()

	s.handleNotification("item/started", json.RawMessage(`{"item":{"id":"cmp-1","type":"contextCompaction"}}`))
	ev := <-s.events
	if ev.Kind != harness.EventCompactionStarted || ev.Compaction == nil || ev.Compaction.CompactionID != "cmp-1" || ev.Compaction.Status != protocol.CompactionRunning {
		t.Fatalf("unexpected start event: %+v", ev)
	}

	s.handleNotification("item/completed", json.RawMessage(`{"item":{"id":"cmp-1","type":"contextCompaction","status":"completed"}}`))
	ev = <-s.events
	if ev.Kind != harness.EventCompactionCompleted || ev.Compaction == nil || ev.Compaction.Status != protocol.CompactionCompleted || ev.Compaction.Summary != "" {
		t.Fatalf("unexpected complete event: %+v", ev)
	}

	// Legacy thread/compacted in the same turn must be deduplicated.
	s.handleNotification("thread/compacted", json.RawMessage(`{"threadId":"thread-1"}`))
	select {
	case dup := <-s.events:
		t.Fatalf("expected thread/compacted to be deduplicated, got %+v", dup)
	default:
	}

	// On a new turn without contextCompaction item, legacy thread/compacted emits completion.
	s.handleNotification("turn/started", json.RawMessage(`{"turn":{"id":"turn-2"}}`))
	s.handleNotification("thread/compacted", json.RawMessage(`{"threadId":"thread-1","tokensBefore":90000,"tokensAfter":18000}`))
	ev = <-s.events
	if ev.Kind != harness.EventCompactionCompleted || ev.Compaction == nil || ev.Compaction.TokensBefore == nil || *ev.Compaction.TokensBefore != 90000 || ev.Compaction.TokensAfter == nil || *ev.Compaction.TokensAfter != 18000 {
		t.Fatalf("unexpected legacy compaction event: %+v", ev)
	}
}

func TestCodexWillRetryIncrementsAndClearsOnDelta(t *testing.T) {
	s := newUnitCodexSession()

	s.handleNotification("error", json.RawMessage(`{"willRetry":true,"error":{"message":"429 Too Many Requests","additionalDetails":"rate limit"},"delayMs":12000}`))
	ev1 := <-s.events
	if ev1.Kind != harness.EventModelRetry || ev1.Retry == nil || ev1.Retry.Attempt != 1 || ev1.Retry.DelayMS != 12000 {
		t.Fatalf("unexpected first retry event: %+v", ev1)
	}
	if ev1.Retry.Error != "429 Too Many Requests — rate limit" {
		t.Fatalf("unexpected retry error: %q", ev1.Retry.Error)
	}

	s.handleNotification("error", json.RawMessage(`{"willRetry":true,"message":"upstream overloaded"}`))
	ev2 := <-s.events
	if ev2.Kind != harness.EventModelRetry || ev2.Retry == nil || ev2.Retry.Attempt != 2 {
		t.Fatalf("unexpected second retry event: %+v", ev2)
	}

	// Streaming output clears retry state and resets counter.
	s.handleNotification("item/agentMessage/delta", json.RawMessage(`{"itemId":"m1","delta":"ok"}`))
	ev3 := <-s.events
	if ev3.Kind != harness.EventModelRetryCleared {
		t.Fatalf("expected EventModelRetryCleared before delta, got %+v", ev3)
	}
	ev4 := <-s.events
	if ev4.Kind != harness.EventMessageDelta || ev4.Text != "ok" {
		t.Fatalf("expected EventMessageDelta, got %+v", ev4)
	}

	// Next retry starts from attempt 1 again.
	s.handleNotification("error", json.RawMessage(`{"willRetry":true,"message":"timeout"}`))
	ev5 := <-s.events
	if ev5.Kind != harness.EventModelRetry || ev5.Retry == nil || ev5.Retry.Attempt != 1 {
		t.Fatalf("expected attempt reset to 1, got %+v", ev5)
	}
}
