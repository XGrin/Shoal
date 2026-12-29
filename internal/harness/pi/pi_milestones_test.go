package pi

import (
	"encoding/json"
	"testing"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

func newUnitPiSession() *session {
	return &session{
		events:           make(chan harness.Event, 32),
		done:             make(chan struct{}),
		pendingApprovals: make(map[string]struct{}),
		toolArgs:         make(map[string]map[string]any),
		startedBlocks:    make(map[string]bool),
	}
}

func TestPiCompactionEvents(t *testing.T) {
	s := newUnitPiSession()

	s.handleCompactionStart(json.RawMessage(`{"type":"compaction_start","reason":"threshold","tokensBefore":118000}`))
	ev1 := <-s.events
	if ev1.Kind != harness.EventCompactionStarted || ev1.Compaction == nil || ev1.Compaction.Reason != "threshold" {
		t.Fatalf("unexpected compaction start: %+v", ev1)
	}
	cid := ev1.Compaction.CompactionID

	s.handleCompactionEnd(json.RawMessage(`{"type":"compaction_end","result":{"summary":"Preserved auth race fix","tokensBefore":118000,"estimatedTokensAfter":24000}}`))
	ev2 := <-s.events
	if ev2.Kind != harness.EventCompactionCompleted || ev2.Compaction == nil || ev2.Compaction.CompactionID != cid || ev2.Compaction.Status != protocol.CompactionCompleted {
		t.Fatalf("unexpected compaction end: %+v", ev2)
	}
	if ev2.Compaction.Summary != "Preserved auth race fix" || ev2.Compaction.TokensAfter == nil || *ev2.Compaction.TokensAfter != 24000 {
		t.Fatalf("unexpected compaction payload: %+v", ev2.Compaction)
	}

	// Aborted compaction -> cancelled.
	s.handleCompactionStart(json.RawMessage(`{"type":"auto_compaction_start","reason":"overflow"}`))
	_ = <-s.events
	s.handleCompactionEnd(json.RawMessage(`{"type":"auto_compaction_end","aborted":true}`))
	ev3 := <-s.events
	if ev3.Kind != harness.EventCompactionCompleted || ev3.Compaction == nil || ev3.Compaction.Status != protocol.CompactionCancelled {
		t.Fatalf("expected cancelled compaction, got %+v", ev3)
	}

	// Error compaction -> failed.
	s.handleCompactionStart(json.RawMessage(`{"type":"compaction_start","reason":"manual"}`))
	_ = <-s.events
	s.handleCompactionEnd(json.RawMessage(`{"type":"compaction_end","errorMessage":"upstream timeout"}`))
	ev4 := <-s.events
	if ev4.Kind != harness.EventCompactionCompleted || ev4.Compaction == nil || ev4.Compaction.Status != protocol.CompactionFailed || ev4.Compaction.Error != "upstream timeout" {
		t.Fatalf("expected failed compaction, got %+v", ev4)
	}
}

func TestPiRetryEvents(t *testing.T) {
	s := newUnitPiSession()

	s.handleRetryStart(json.RawMessage(`{"type":"auto_retry_start","attempt":2,"maxAttempts":5,"delayMs":12000,"errorMessage":"429 Too Many Requests"}`))
	ev1 := <-s.events
	if ev1.Kind != harness.EventModelRetry || ev1.Retry == nil || ev1.Retry.Attempt != 2 || ev1.Retry.MaxAttempts != 5 || ev1.Retry.DelayMS != 12000 {
		t.Fatalf("unexpected auto_retry_start event: %+v", ev1)
	}

	s.handleRetryEnd(json.RawMessage(`{"type":"auto_retry_end","success":true,"attempt":2}`))
	ev2 := <-s.events
	if ev2.Kind != harness.EventModelRetryCleared {
		t.Fatalf("expected EventModelRetryCleared, got %+v", ev2)
	}

	// Summarization retry events map identically.
	s.handleRetryStart(json.RawMessage(`{"type":"summarization_retry_scheduled","attempt":1,"maxAttempts":3,"delayMs":4000,"errorMessage":"overloaded"}`))
	ev3 := <-s.events
	if ev3.Kind != harness.EventModelRetry || ev3.Retry == nil || ev3.Retry.Attempt != 1 || ev3.Retry.MaxAttempts != 3 {
		t.Fatalf("unexpected summarization retry event: %+v", ev3)
	}
	s.handleRetryEnd(json.RawMessage(`{"type":"summarization_retry_finished"}`))
	ev4 := <-s.events
	if ev4.Kind != harness.EventModelRetryCleared {
		t.Fatalf("expected EventModelRetryCleared for summarization retry, got %+v", ev4)
	}
}
