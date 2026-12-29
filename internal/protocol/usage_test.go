package protocol

import (
	"math"
	"testing"
	"time"
)

func TestTokenBreakdownCacheHitRateAndAdd(t *testing.T) {
	b := TokenBreakdown{
		Input:      Int64Ptr(1420),
		CacheRead:  Int64Ptr(8960),
		CacheWrite: Int64Ptr(540),
		Output:     Int64Ptr(1100),
		Reasoning:  Int64Ptr(320),
		Total:      Int64Ptr(12340),
	}
	rate, ok := b.CacheHitRate()
	if !ok {
		t.Fatal("expected CacheHitRate ok")
	}
	wantRate := 8960.0 / (1420.0 + 8960.0 + 540.0)
	if math.Abs(rate-wantRate) > 1e-9 {
		t.Fatalf("CacheHitRate = %v, want %v", rate, wantRate)
	}
	if ct, ok := b.CacheActiveTokens(); !ok || ct != 9500 {
		t.Fatalf("CacheActiveTokens = %d, %v; want 9500, true", ct, ok)
	}

	// Unreported CacheRead returns ok=false instead of fabricating 0%.
	noCache := TokenBreakdown{Input: Int64Ptr(500), Output: Int64Ptr(200)}
	if _, ok := noCache.CacheHitRate(); ok {
		t.Fatal("expected ok=false when CacheRead is nil")
	}
	if _, ok := noCache.CacheActiveTokens(); ok {
		t.Fatal("expected CacheActiveTokens false when no cache tokens")
	}

	// Add preserves nil fields when neither operand reported them.
	var acc TokenBreakdown
	acc.Add(TokenBreakdown{Input: Int64Ptr(100), Output: Int64Ptr(50)})
	acc.Add(TokenBreakdown{Input: Int64Ptr(200), CacheRead: Int64Ptr(300), Output: Int64Ptr(25)})
	if acc.Input == nil || *acc.Input != 300 || acc.CacheRead == nil || *acc.CacheRead != 300 || acc.Output == nil || *acc.Output != 75 {
		t.Fatalf("unexpected accumulated breakdown: %+v", acc)
	}
	if acc.CacheWrite != nil || acc.Reasoning != nil {
		t.Fatalf("unreported metrics should remain nil, got cw=%v reasoning=%v", acc.CacheWrite, acc.Reasoning)
	}
	if tot, ok := acc.TotalTokens(); !ok || tot != 675 {
		t.Fatalf("TotalTokens = %d, %v; want 675, true", tot, ok)
	}
}

func TestContextUsageAndTurnUsageCloneEqual(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Millisecond)
	u := ContextUsage{
		Tokens: Int64Ptr(128450),
		Window: 200000,
		LastCall: &TokenBreakdown{
			Input:      Int64Ptr(12400),
			CacheRead:  Int64Ptr(108200),
			CacheWrite: Int64Ptr(5120),
			Output:     Int64Ptr(2180),
			Reasoning:  Int64Ptr(550),
			Total:      Int64Ptr(128450),
		},
		CacheTokens:    Int64Ptr(113320),
		CacheTouchedAt: &now,
		Definitions: &DefinitionsEstimate{
			EstimatedTokens: 8400,
			SkillCount:      4,
			MCPServerCount:  3,
		},
	}
	cp := u.Clone()
	if !u.Equal(cp) {
		t.Fatal("clone should equal original")
	}
	*cp.Tokens = 99
	*cp.LastCall.Input = 1
	cp.Definitions.SkillCount = 99
	if u.Equal(cp) || *u.Tokens != 128450 || *u.LastCall.Input != 12400 || u.Definitions.SkillCount != 4 {
		t.Fatal("mutating clone aliased original ContextUsage")
	}

	tu := TurnUsage{
		Calls: 2,
		Tokens: TokenBreakdown{
			Input:  Int64Ptr(1000),
			Output: Int64Ptr(500),
			Total:  Int64Ptr(1500),
		},
		Models: []ModelUsage{
			{Model: "claude-sonnet-4-5", Role: "primary", Calls: 2, Tokens: TokenBreakdown{Input: Int64Ptr(1000), Output: Int64Ptr(500)}},
		},
	}
	tuCopy := tu.Clone()
	if !tu.Equal(*tuCopy) {
		t.Fatal("TurnUsage clone should equal original")
	}
	*tuCopy.Tokens.Input = 999
	*tuCopy.Models[0].Tokens.Output = 888
	if tu.Equal(*tuCopy) || *tu.Tokens.Input != 1000 || *tu.Models[0].Tokens.Output != 500 {
		t.Fatal("mutating TurnUsage clone aliased original")
	}
}
