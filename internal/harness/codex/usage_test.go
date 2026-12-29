package codex

import (
	"encoding/json"
	"testing"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

func TestCodexNormalizationAndMultiTurnDelta(t *testing.T) {
	// Direct normalization check: inputTokens includes cached + cacheWrite, outputTokens includes reasoning.
	norm := normalizeCodexBreakdown(codexRawUsage{
		Total:      protocol.Int64Ptr(12340),
		Input:      protocol.Int64Ptr(10920),
		CacheRead:  protocol.Int64Ptr(8960),
		CacheWrite: protocol.Int64Ptr(540),
		Output:     protocol.Int64Ptr(1420),
		Reasoning:  protocol.Int64Ptr(320),
	})
	if *norm.Input != 1420 || *norm.CacheRead != 8960 || *norm.CacheWrite != 540 || *norm.Output != 1100 || *norm.Reasoning != 320 || *norm.Total != 12340 {
		t.Fatalf("unexpected codex normalized breakdown: %+v", norm)
	}

	// Unreported optional fields (cacheWrite, reasoning) stay nil.
	minimal := normalizeCodexBreakdown(codexRawUsage{
		Total:     protocol.Int64Ptr(1500),
		Input:     protocol.Int64Ptr(1000),
		CacheRead: protocol.Int64Ptr(600),
		Output:    protocol.Int64Ptr(500),
	})
	if *minimal.Input != 400 || *minimal.CacheRead != 600 || *minimal.Output != 500 {
		t.Fatalf("unexpected minimal codex breakdown: %+v", minimal)
	}
	if minimal.CacheWrite != nil || minimal.Reasoning != nil {
		t.Fatalf("expected unreported fields nil, got cw=%v r=%v", minimal.CacheWrite, minimal.Reasoning)
	}

	// Simulate two turns on one Codex session, including multi-call accumulation in turn 1 and delta in turn 2.
	s := &session{
		threadID:     "th-1",
		activeModel:  "gpt-5.4",
		activeTurnID: "turn-1",
		turnActive:   true,
		events:       make(chan harness.Event, 16),
	}

	emit := func(payload map[string]any) {
		raw, _ := json.Marshal(payload)
		s.handleNotification("thread/tokenUsage/updated", raw)
	}

	// Turn 1, call 1
	emit(map[string]any{
		"threadId": "th-1",
		"turnId":   "turn-1",
		"tokenUsage": map[string]any{
			"modelContextWindow": 200000,
			"last": map[string]any{
				"totalTokens":           6000,
				"inputTokens":           5000,
				"cachedInputTokens":     4000,
				"outputTokens":          1000,
				"reasoningOutputTokens": 200,
			},
			"total": map[string]any{
				"totalTokens":           6000,
				"inputTokens":           5000,
				"cachedInputTokens":     4000,
				"outputTokens":          1000,
				"reasoningOutputTokens": 200,
			},
		},
	})
	// Turn 1, call 2
	emit(map[string]any{
		"threadId": "th-1",
		"turnId":   "turn-1",
		"tokenUsage": map[string]any{
			"modelContextWindow": 200000,
			"last": map[string]any{
				"totalTokens":           8000,
				"inputTokens":           7000,
				"cachedInputTokens":     6000,
				"outputTokens":          1000,
				"reasoningOutputTokens": 100,
			},
			"total": map[string]any{
				"totalTokens":           14000,
				"inputTokens":           12000,
				"cachedInputTokens":     10000,
				"outputTokens":          2000,
				"reasoningOutputTokens": 300,
			},
		},
	})

	var lastCtx protocol.ContextUsage
	var lastTurn protocol.TurnUsage
	for len(s.events) > 0 {
		ev := <-s.events
		if ev.Kind == harness.EventContextUsage {
			lastCtx = ev.Usage
		}
		if ev.TurnUsage != nil {
			lastTurn = *ev.TurnUsage
		}
	}
	if lastCtx.Tokens == nil || *lastCtx.Tokens != 8000 || lastCtx.LastCall == nil || *lastCtx.LastCall.Input != 1000 || *lastCtx.LastCall.CacheRead != 6000 {
		t.Fatalf("turn 1 context usage mismatch: %+v", lastCtx)
	}
	if lastCtx.CacheTokens == nil || *lastCtx.CacheTokens != 6000 || lastCtx.CacheTouchedAt == nil {
		t.Fatalf("expected cache_tokens=6000 and cache_touched_at set, got %+v", lastCtx)
	}
	if lastTurn.Calls != 2 || *lastTurn.Tokens.Total != 14000 || *lastTurn.Tokens.Input != 2000 || *lastTurn.Tokens.CacheRead != 10000 || *lastTurn.Tokens.Output != 1700 || *lastTurn.Tokens.Reasoning != 300 {
		t.Fatalf("turn 1 cumulative usage mismatch: %+v", lastTurn)
	}

	// Start turn 2: snapshot baseline total.
	s.mu.Lock()
	s.activeTurnID = "turn-2"
	s.turnStartTotal = s.lastSeenTotal
	s.turnCalls = 0
	s.mu.Unlock()

	emit(map[string]any{
		"threadId": "th-1",
		"turnId":   "turn-2",
		"tokenUsage": map[string]any{
			"modelContextWindow": 200000,
			"last": map[string]any{
				"totalTokens":       9000,
				"inputTokens":       8500,
				"cachedInputTokens": 8000,
				"outputTokens":      500,
			},
			"total": map[string]any{
				"totalTokens":           23000,
				"inputTokens":           20500,
				"cachedInputTokens":     18000,
				"outputTokens":          2500,
				"reasoningOutputTokens": 300,
			},
		},
	})
	for len(s.events) > 0 {
		ev := <-s.events
		if ev.TurnUsage != nil {
			lastTurn = *ev.TurnUsage
		}
	}
	if lastTurn.Calls != 1 || *lastTurn.Tokens.Total != 9000 || *lastTurn.Tokens.Input != 500 || *lastTurn.Tokens.CacheRead != 8000 || *lastTurn.Tokens.Output != 500 {
		t.Fatalf("turn 2 delta mismatch: %+v", lastTurn)
	}
}

func TestCodexResumedThreadBaselineRecovery(t *testing.T) {
	s := &session{
		threadID:     "th-resumed",
		activeModel:  "gpt-5.4",
		activeTurnID: "turn-9",
		turnActive:   true,
		resumed:      true,
		events:       make(chan harness.Event, 8),
	}
	raw, _ := json.Marshal(map[string]any{
		"threadId": "th-resumed",
		"turnId":   "turn-9",
		"tokenUsage": map[string]any{
			"modelContextWindow": 200000,
			"last": map[string]any{
				"totalTokens":       3000,
				"inputTokens":       2500,
				"cachedInputTokens": 2000,
				"outputTokens":      500,
			},
			"total": map[string]any{
				"totalTokens":       53000,
				"inputTokens":       42500,
				"cachedInputTokens": 32000,
				"outputTokens":      10500,
			},
		},
	})
	s.handleNotification("thread/tokenUsage/updated", raw)

	var gotTurn *protocol.TurnUsage
	for len(s.events) > 0 {
		ev := <-s.events
		if ev.TurnUsage != nil {
			gotTurn = ev.TurnUsage
		}
	}
	if gotTurn == nil || *gotTurn.Tokens.Total != 3000 || *gotTurn.Tokens.Input != 500 || *gotTurn.Tokens.CacheRead != 2000 || *gotTurn.Tokens.Output != 500 {
		t.Fatalf("resumed thread should attribute only new turn delta (3000), got %+v", gotTurn)
	}
}
