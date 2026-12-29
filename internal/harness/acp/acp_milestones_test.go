package acp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

func newUnitACPSession() *session {
	return &session{
		sessionID:        "acp-s1",
		turnActive:       true,
		events:           make(chan harness.Event, 32),
		pendingApprovals: make(map[string]pendingPerm),
	}
}

func TestACPCompactionSchemaAndFallback(t *testing.T) {
	// 1. Replay updates are ignored.
	s := newUnitACPSession()
	s.handleSessionUpdate(json.RawMessage(`{"sessionId":"acp-s1","update":{"sessionUpdate":"compaction_update","status":"in_progress"}}`), true)
	select {
	case ev := <-s.events:
		t.Fatalf("expected replay compaction_update to be ignored, got %+v", ev)
	default:
	}

	// 2. ACP v1 schema streaming chunks (content: ContentBlock) followed by completed without summary field.
	s.handleSessionUpdate(json.RawMessage(`{"sessionId":"acp-s1","update":{"sessionUpdate":"compaction_update","status":"in_progress"}}`), false)
	ev := <-s.events
	if ev.Kind != harness.EventCompactionStarted || ev.Compaction == nil || ev.Compaction.Status != protocol.CompactionRunning {
		t.Fatalf("unexpected in_progress start event: %+v", ev)
	}
	cid := ev.Compaction.CompactionID

	s.handleSessionUpdate(json.RawMessage(`{"sessionId":"acp-s1","update":{"sessionUpdate":"compaction_summary_chunk","content":{"type":"text","text":"## Retained context\n- Auth fix "}}}`), false)
	ev = <-s.events
	if ev.Kind != harness.EventCompactionUpdated || ev.Compaction == nil || ev.Compaction.CompactionID != cid || ev.Compaction.SummaryDelta != "## Retained context\n- Auth fix " {
		t.Fatalf("unexpected chunk 1 event: %+v", ev)
	}

	s.handleSessionUpdate(json.RawMessage(`{"sessionId":"acp-s1","update":{"sessionUpdate":"compaction_summary_chunk","content":{"type":"text","text":"and tests."}}}`), false)
	_ = <-s.events

	s.handleSessionUpdate(json.RawMessage(`{"sessionId":"acp-s1","update":{"sessionUpdate":"compaction_update","status":"completed"}}`), false)
	ev = <-s.events
	if ev.Kind != harness.EventCompactionCompleted || ev.Compaction == nil || ev.Compaction.Status != protocol.CompactionCompleted || ev.Compaction.Summary != "## Retained context\n- Auth fix and tests." {
		t.Fatalf("unexpected completed event after streamed chunks: %+v", ev)
	}

	// 3. ACP v1 schema one-shot terminal summary as ContentBlock[] array (e.g. claude-agent-acp).
	s.handleSessionUpdate(json.RawMessage(`{"sessionId":"acp-s1","update":{"sessionUpdate":"compaction_update","status":"in_progress"}}`), false)
	_ = <-s.events
	s.handleSessionUpdate(json.RawMessage(`{"sessionId":"acp-s1","update":{"sessionUpdate":"compaction_update","status":"completed","summary":[{"type":"text","text":"## Retained context"},{"type":"text","text":"- Kept auth lock and unit tests"}]}}`), false)
	ev = <-s.events
	wantSummary := "## Retained context\n- Kept auth lock and unit tests"
	if ev.Kind != harness.EventCompactionCompleted || ev.Compaction == nil || ev.Compaction.Status != protocol.CompactionCompleted || ev.Compaction.Summary != wantSummary {
		t.Fatalf("expected ContentBlock[] summary %q, got %+v", wantSummary, ev.Compaction)
	}

	// 4. Explicit summary: null or [] clears buffered text rather than leaking stale chunks.
	s.handleSessionUpdate(json.RawMessage(`{"sessionId":"acp-s1","update":{"sessionUpdate":"compaction_update","status":"in_progress"}}`), false)
	_ = <-s.events
	s.handleSessionUpdate(json.RawMessage(`{"sessionId":"acp-s1","update":{"sessionUpdate":"compaction_summary_chunk","content":{"type":"text","text":"partial"}}}`), false)
	_ = <-s.events
	s.handleSessionUpdate(json.RawMessage(`{"sessionId":"acp-s1","update":{"sessionUpdate":"compaction_update","status":"completed","summary":null}}`), false)
	ev = <-s.events
	if ev.Kind != harness.EventCompactionCompleted || ev.Compaction == nil || ev.Compaction.Summary != "" {
		t.Fatalf("expected explicit summary:null to clear summary, got %+v", ev.Compaction)
	}

	s.handleSessionUpdate(json.RawMessage(`{"sessionId":"acp-s1","update":{"sessionUpdate":"compaction_update","status":"in_progress"}}`), false)
	_ = <-s.events
	s.handleSessionUpdate(json.RawMessage(`{"sessionId":"acp-s1","update":{"sessionUpdate":"compaction_summary_chunk","content":{"type":"text","text":"partial"}}}`), false)
	_ = <-s.events
	s.handleSessionUpdate(json.RawMessage(`{"sessionId":"acp-s1","update":{"sessionUpdate":"compaction_update","status":"completed","summary":[]}}`), false)
	ev = <-s.events
	if ev.Kind != harness.EventCompactionCompleted || ev.Compaction == nil || ev.Compaction.Summary != "" {
		t.Fatalf("expected explicit summary:[] to clear summary, got %+v", ev.Compaction)
	}

	// 5. Failed compaction status.
	s.handleSessionUpdate(json.RawMessage(`{"sessionId":"acp-s1","update":{"sessionUpdate":"compaction_update","status":"failed","error":"context summary timed out"}}`), false)
	ev = <-s.events
	if ev.Kind != harness.EventCompactionCompleted || ev.Compaction == nil || ev.Compaction.Status != protocol.CompactionFailed || ev.Compaction.Error != "context summary timed out" {
		t.Fatalf("expected failed compaction event, got %+v", ev)
	}

	// 6. Legacy server fallback without native compaction: "Compact conversation" tool call maps to compaction events.
	s2 := newUnitACPSession()
	s2.handleSessionUpdate(json.RawMessage(`{"sessionId":"acp-s1","update":{"sessionUpdate":"tool_call","toolCallId":"tc-cmp","title":"Compact conversation","status":"in_progress"}}`), false)
	ev = <-s2.events
	if ev.Kind != harness.EventCompactionStarted || ev.Compaction == nil || ev.Compaction.CompactionID != "tc-cmp" {
		t.Fatalf("expected synthetic compaction start, got %+v", ev)
	}
	s2.handleSessionUpdate(json.RawMessage(`{"sessionId":"acp-s1","update":{"sessionUpdate":"tool_call_update","toolCallId":"tc-cmp","title":"Compact conversation","status":"completed","content":[{"type":"text","text":"Fallback summary"}]}}`), false)
	ev = <-s2.events
	if ev.Kind != harness.EventCompactionCompleted || ev.Compaction == nil || ev.Compaction.Summary != "Fallback summary" {
		t.Fatalf("expected synthetic compaction completion, got %+v", ev)
	}
}

func TestACPNoticeSchemaAndAliasRetry(t *testing.T) {
	s := newUnitACPSession()

	// 1. ACP v1 schema Notice {severity, title, description}: preserves both title and description.
	s.handleSessionUpdate(json.RawMessage(`{"sessionId":"acp-s1","update":{"sessionUpdate":"notice","severity":"warning","title":"Rate limit hit","description":"HTTP 429 Too Many Requests — backing off"}}`), false)
	ev := <-s.events
	if ev.Kind != harness.EventModelRetry || ev.Retry == nil || ev.Retry.Attempt != 1 {
		t.Fatalf("expected schema warning notice to emit retry attempt 1, got %+v", ev)
	}
	if !strings.Contains(ev.Retry.Error, "Rate limit hit") || !strings.Contains(ev.Retry.Error, "HTTP 429 Too Many Requests") {
		t.Fatalf("expected Retry.Error to keep title and description, got %q", ev.Retry.Error)
	}

	// 2. ACP v1 schema Notice where retry keyword is ONLY in description (not title).
	s.handleSessionUpdate(json.RawMessage(`{"sessionId":"acp-s1","update":{"sessionUpdate":"notice","severity":"error","title":"Upstream request failed","description":"429 Too Many Requests; will retry"}}`), false)
	ev = <-s.events
	if ev.Kind != harness.EventModelRetry || ev.Retry == nil || ev.Retry.Attempt != 2 {
		t.Fatalf("expected schema error notice with description retry keyword to emit retry attempt 2, got %+v", ev)
	}
	if !strings.Contains(ev.Retry.Error, "Upstream request failed") || !strings.Contains(ev.Retry.Error, "429 Too Many Requests") {
		t.Fatalf("expected Retry.Error to include description, got %q", ev.Retry.Error)
	}

	// 3. Regular info notice does not trigger retry.
	s.handleSessionUpdate(json.RawMessage(`{"sessionId":"acp-s1","update":{"sessionUpdate":"notice","severity":"info","title":"Model switched","description":"Using claude-sonnet-4.6"}}`), false)
	select {
	case extra := <-s.events:
		t.Fatalf("expected non-retry info notice to be ignored, got %+v", extra)
	default:
	}

	// 4. Next text chunk clears retry state.
	s.handleSessionUpdate(json.RawMessage(`{"sessionId":"acp-s1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"resumed"}}}`), false)
	ev1 := <-s.events
	ev2 := <-s.events
	if ev1.Kind != harness.EventModelRetryCleared || ev2.Kind != harness.EventMessageDelta {
		t.Fatalf("expected retry cleared then message delta, got %+v, %+v", ev1, ev2)
	}

	// 5. Compatibility alias fields (kind/attempt/maxAttempts/delayMs/message) continue to work.
	s.handleSessionUpdate(json.RawMessage(`{"sessionId":"acp-s1","update":{"sessionUpdate":"notice","kind":"rate_limit","attempt":2,"maxAttempts":5,"delayMs":8000,"message":"HTTP 429 rate limit"}}`), false)
	ev = <-s.events
	if ev.Kind != harness.EventModelRetry || ev.Retry == nil || ev.Retry.Attempt != 2 || ev.Retry.MaxAttempts != 5 || ev.Retry.DelayMS != 8000 {
		t.Fatalf("unexpected compatibility alias retry event: %+v", ev)
	}
}
