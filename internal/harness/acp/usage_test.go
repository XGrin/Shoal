package acp

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

// TestClaudeAgentACPLockedWireFormat validates the exact payload shape emitted by
// claude-agent-acp@0.116.0 (session-usage.ts + v1/acp-agent.ts):
//   - usage_update has used/size/cost and NO token_usage notification;
//   - PromptResponse.usage.inputTokens ALREADY excludes cachedReadTokens/cachedWriteTokens
//     (totalTokens = inputTokens + outputTokens + cachedReadTokens + cachedWriteTokens);
//   - _meta.quota.model_usage is an ARRAY [{model, token_count: {...}}] whose sum can be
//     broader than main-loop PromptResponse.usage (e.g. when subagent/haiku calls ran);
//   - When call-level token_usage is absent, ContextUsage.LastCall is omitted (never copying
//     turn-cumulative PromptResponse.usage into LastCall) and TurnUsage.Calls stays 0 (unknown).
func TestClaudeAgentACPLockedWireFormat(t *testing.T) {
	s := &session{
		provider:       protocol.ProviderClaude,
		sessionID:      "claude-acp-1",
		activeModel:    "claude-sonnet-4-6",
		turnActive:     true,
		activePromptID: 11,
		events:         make(chan harness.Event, 16),
	}

	// Mid-turn usage_update (only occupancy + window + session cost; no call breakdown).
	updateRaw, _ := json.Marshal(map[string]any{
		"sessionId": "claude-acp-1",
		"update": map[string]any{
			"sessionUpdate": "usage_update",
			"used":          64000,
			"size":          200000,
			"cost":          map[string]any{"amount": 0.041, "currency": "USD"},
			"_meta":         map[string]any{"_claude/model": "claude-sonnet-4-6"},
		},
	})
	s.handleSessionUpdate(updateRaw, false)

	// Locked claude-agent-acp@0.116.0 PromptResponse:
	// Main loop usage = 1020 non-cached input + 8000 cacheRead + 400 cacheWrite + 780 output = 10200 total.
	// _meta.quota.model_usage adds a haiku subtask (400 in + 1360 cacheRead + 140 cacheWrite + 240 out = 2140 total)
	// so multi-model sum = 12340 > 10200.
	promptResult, _ := json.Marshal(map[string]any{
		"stopReason": "end_turn",
		"usage": map[string]any{
			"inputTokens":       1020,
			"outputTokens":      780,
			"cachedReadTokens":  8000,
			"cachedWriteTokens": 400,
			"totalTokens":       10200,
		},
		"_meta": map[string]any{
			"quota": map[string]any{
				"token_count": map[string]any{
					"totalTokens":           10200,
					"inputTokens":           1020,
					"cachedInputTokens":     8000,
					"cachedWriteTokens":     400,
					"outputTokens":          780,
					"reasoningOutputTokens": 0,
				},
				"model_usage": []map[string]any{
					{
						"model": "claude-sonnet-4-6[1m]",
						"token_count": map[string]any{
							"totalTokens":           10200,
							"inputTokens":           1020,
							"cachedInputTokens":     8000,
							"cachedWriteTokens":     400,
							"outputTokens":          780,
							"reasoningOutputTokens": 0,
						},
					},
					{
						"model": "claude-haiku-4-5",
						"token_count": map[string]any{
							"totalTokens":           2140,
							"inputTokens":           400,
							"cachedInputTokens":     1360,
							"cachedWriteTokens":     140,
							"outputTokens":          240,
							"reasoningOutputTokens": 0,
						},
					},
				},
			},
		},
	})
	s.handlePromptResponse(harness.IncomingMsg{
		Kind:      harness.IncomingResponse,
		RequestID: 11,
		Result:    promptResult,
	})

	var ctxEvents []protocol.ContextUsage
	var turnEvents []*protocol.TurnUsage
	var sawCompleted bool
	for len(s.events) > 0 {
		ev := <-s.events
		switch ev.Kind {
		case harness.EventContextUsage:
			ctxEvents = append(ctxEvents, ev.Usage)
		case harness.EventTurnUsage:
			turnEvents = append(turnEvents, ev.TurnUsage)
		case harness.EventTurnCompleted:
			sawCompleted = true
		}
	}
	if !sawCompleted {
		t.Fatal("expected EventTurnCompleted")
	}
	// ContextUsage should come ONLY from usage_update and omit LastCall (no call-level breakdown).
	if len(ctxEvents) != 1 || ctxEvents[0].Tokens == nil || *ctxEvents[0].Tokens != 64000 || ctxEvents[0].Window != 200000 {
		t.Fatalf("unexpected context events: %+v", ctxEvents)
	}
	if ctxEvents[0].LastCall != nil {
		t.Fatalf("must omit LastCall when only turn-cumulative PromptResponse.usage was received, got %+v", ctxEvents[0].LastCall)
	}

	if len(turnEvents) != 1 || turnEvents[0] == nil {
		t.Fatalf("expected 1 TurnUsage event, got %+v", turnEvents)
	}
	tu := turnEvents[0]
	// Unknown call count stays 0 (not fabricated as 1).
	if tu.Calls != 0 {
		t.Fatalf("expected unknown Calls=0 when no per-call notifications arrived, got %d", tu.Calls)
	}
	// Fuller multi-model sum: Input=1420 (NOT zeroed by double-subtraction!), CacheRead=9360, CacheWrite=540, Output=1020, Total=12340.
	if *tu.Tokens.Input != 1420 || *tu.Tokens.CacheRead != 9360 || *tu.Tokens.CacheWrite != 540 || *tu.Tokens.Output != 1020 || *tu.Tokens.Total != 12340 {
		t.Fatalf("unexpected locked claude-agent-acp turn tokens: %+v", tu.Tokens)
	}
	// Claude's hardcoded reasoningOutputTokens=0 placeholder must be omitted (nil).
	if tu.Tokens.Reasoning != nil {
		t.Fatalf("expected Claude placeholder reasoningOutputTokens=0 to stay nil, got %v", *tu.Tokens.Reasoning)
	}
	rate, ok := tu.Tokens.CacheHitRate()
	wantRate := 9360.0 / (1420.0 + 9360.0 + 540.0)
	if !ok || math.Abs(rate-wantRate) > 1e-9 {
		t.Fatalf("CacheHitRate = (%v, %v), want (%v, true)", rate, ok, wantRate)
	}
	if len(tu.Models) != 2 {
		t.Fatalf("expected 2 model rows from array model_usage, got %+v", tu.Models)
	}
	if tu.Models[0].Model != "claude-sonnet-4-6[1m]" || tu.Models[0].Role != "primary" || *tu.Models[0].Tokens.Input != 1020 || *tu.Models[0].Tokens.CacheRead != 8000 {
		t.Fatalf("unexpected primary model row: %+v", tu.Models[0])
	}
	// Locked claude-agent-acp model_usage carries no role field (secondary entries may be
	// auxiliary internal calls or subagents), so unknown roles stay "" instead of guessing "subagent".
	if tu.Models[1].Model != "claude-haiku-4-5" || tu.Models[1].Role != "" || *tu.Models[1].Tokens.Input != 400 || *tu.Models[1].Tokens.CacheRead != 1360 {
		t.Fatalf("unexpected secondary model row: %+v", tu.Models[1])
	}
}

// TestACPModelRolesExplicitAndUnmatched verifies that:
//   - explicit upstream roles ("primary", "auxiliary", "subagent") are preserved;
//   - secondary models without an explicit role stay "" (not guessed as "subagent");
//   - when primaryModel matches none of the reported models and no roles are given,
//     all rows keep Role="" while preserving model names and token counts.
func TestACPModelRolesExplicitAndUnmatched(t *testing.T) {
	// Case 1: Explicit auxiliary + subagent roles alongside matched primary model.
	metaExplicit := map[string]any{
		"quota": map[string]any{
			"model_usage": []map[string]any{
				{
					"model": "claude-haiku-4-5",
					"role":  "auxiliary",
					"token_count": map[string]any{
						"inputTokens": 300, "outputTokens": 100, "totalTokens": 400,
					},
				},
				{
					"model": "claude-sonnet-4-6",
					"token_count": map[string]any{
						"inputTokens": 1000, "outputTokens": 500, "totalTokens": 1500,
					},
				},
				{
					"model": "claude-opus-4-6",
					"role":  "subagent",
					"token_count": map[string]any{
						"inputTokens": 600, "outputTokens": 200, "totalTokens": 800,
					},
				},
			},
		},
	}
	models := parseACPModelUsage(metaExplicit, protocol.ProviderClaude, "claude-sonnet-4-6")
	if len(models) != 3 {
		t.Fatalf("expected 3 models, got %+v", models)
	}
	if models[0].Model != "claude-sonnet-4-6" || models[0].Role != "primary" {
		t.Fatalf("expected matched primary first, got %+v", models[0])
	}
	if models[1].Model != "claude-opus-4-6" || models[1].Role != "subagent" {
		t.Fatalf("expected explicit subagent preserved, got %+v", models[1])
	}
	if models[2].Model != "claude-haiku-4-5" || models[2].Role != "auxiliary" {
		t.Fatalf("expected explicit auxiliary preserved, got %+v", models[2])
	}

	// Case 2: Primary model does not match any entry, and upstream provides no roles.
	metaUnmatched := map[string]any{
		"quota": map[string]any{
			"model_usage": []map[string]any{
				{
					"model": "claude-haiku-4-5",
					"token_count": map[string]any{
						"inputTokens": 300, "outputTokens": 100, "totalTokens": 400,
					},
				},
				{
					"model": "claude-sonnet-4-6",
					"token_count": map[string]any{
						"inputTokens": 1000, "outputTokens": 500, "totalTokens": 1500,
					},
				},
			},
		},
	}
	unmatched := parseACPModelUsage(metaUnmatched, protocol.ProviderClaude, "claude-opus-4-6")
	if len(unmatched) != 2 {
		t.Fatalf("expected 2 models, got %+v", unmatched)
	}
	for _, m := range unmatched {
		if m.Role != "" {
			t.Fatalf("unmatched model %q must keep Role=\"\", got %q", m.Model, m.Role)
		}
	}
	if unmatched[0].Model != "claude-sonnet-4-6" || *unmatched[0].Tokens.Total != 1500 ||
		unmatched[1].Model != "claude-haiku-4-5" || *unmatched[1].Tokens.Total != 400 {
		t.Fatalf("unmatched models should preserve names and counts in descending order: %+v", unmatched)
	}
}

// TestGenericACPCallLevelTokenUsageDoesNotDoubleCount validates standard ACP agents where:
//   - inputTokens INCLUDES cachedReadTokens + cachedWriteTokens (totalTokens = inputTokens + outputTokens + thoughtTokens);
//   - multiple call-level token_usage notifications arrive during a turn;
//   - PromptResponse.usage carries the turn total and MUST replace (not add onto) accumulated call totals.
func TestGenericACPCallLevelTokenUsageDoesNotDoubleCount(t *testing.T) {
	// Direct normalization check for standard ACP spec (inputTokens includes cache).
	acpNorm := normalizeACPUsage(acpRawUsage{
		InputTokens:       protocol.Int64Ptr(10920),
		CachedReadTokens:  protocol.Int64Ptr(8960),
		CachedWriteTokens: protocol.Int64Ptr(540),
		OutputTokens:      protocol.Int64Ptr(1100),
		ThoughtTokens:     protocol.Int64Ptr(320),
		TotalTokens:       protocol.Int64Ptr(12340),
	}, protocol.ProviderACP)
	if *acpNorm.Input != 1420 || *acpNorm.CacheRead != 8960 || *acpNorm.CacheWrite != 540 || *acpNorm.Output != 1100 || *acpNorm.Reasoning != 320 || *acpNorm.Total != 12340 {
		t.Fatalf("unexpected generic ACP normalized usage: %+v", acpNorm)
	}

	s := &session{
		provider:       protocol.ProviderACP,
		sessionID:      "acp-generic-1",
		activeModel:    "gemini-2.5-pro",
		turnActive:     true,
		activePromptID: 9,
		events:         make(chan harness.Event, 16),
	}

	emitTokenUsage := func(in, cr, cw, out, thought, total int64) {
		raw, _ := json.Marshal(map[string]any{
			"sessionId": "acp-generic-1",
			"update": map[string]any{
				"sessionUpdate": "token_usage",
				"size":          200000,
				"usage": map[string]any{
					"inputTokens":       in,
					"cachedReadTokens":  cr,
					"cachedWriteTokens": cw,
					"outputTokens":      out,
					"thoughtTokens":     thought,
					"totalTokens":       total,
				},
			},
		})
		s.handleSessionUpdate(raw, false)
	}

	// Call 1: 500 non-cached + 4000 cacheRead + 500 cacheWrite = 5000 inputTokens; 600 output + 100 thought -> 5700 total.
	emitTokenUsage(5000, 4000, 500, 600, 100, 5700)
	// Call 2: 920 non-cached + 4960 cacheRead + 40 cacheWrite = 5920 inputTokens; 500 output + 220 thought -> 6640 total.
	emitTokenUsage(5920, 4960, 40, 500, 220, 6640)

	// PromptResponse repeats the turn total (12340); must NOT double-add to 24680!
	promptResult, _ := json.Marshal(map[string]any{
		"stopReason": "end_turn",
		"usage": map[string]any{
			"inputTokens":       10920,
			"cachedReadTokens":  8960,
			"cachedWriteTokens": 540,
			"outputTokens":      1100,
			"thoughtTokens":     320,
			"totalTokens":       12340,
		},
	})
	s.handlePromptResponse(harness.IncomingMsg{
		Kind:      harness.IncomingResponse,
		RequestID: 9,
		Result:    promptResult,
	})

	var lastCtx protocol.ContextUsage
	var lastTurn *protocol.TurnUsage
	for len(s.events) > 0 {
		ev := <-s.events
		if ev.Kind == harness.EventContextUsage {
			lastCtx = ev.Usage
		}
		if ev.Kind == harness.EventTurnUsage {
			lastTurn = ev.TurnUsage
		}
	}

	// LastCall reflects call 2 (not cumulative turn total!).
	if lastCtx.LastCall == nil || *lastCtx.LastCall.Input != 920 || *lastCtx.LastCall.CacheRead != 4960 || *lastCtx.LastCall.Total != 6640 {
		t.Fatalf("unexpected LastCall after call 2: %+v", lastCtx.LastCall)
	}
	if lastCtx.CacheTokens == nil || *lastCtx.CacheTokens != 5000 || lastCtx.CacheTouchedAt == nil {
		t.Fatalf("expected call 2 cache_tokens=5000 and cache_touched_at, got %+v", lastCtx)
	}
	// Final turn usage has exact total 12340 (NOT doubled!) and real Calls=2.
	if lastTurn == nil || lastTurn.Calls != 2 || *lastTurn.Tokens.Input != 1420 || *lastTurn.Tokens.CacheRead != 8960 || *lastTurn.Tokens.Total != 12340 {
		t.Fatalf("unexpected final generic ACP turn usage: %+v", lastTurn)
	}
}
