package codex

import (
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

type codexRawUsage struct {
	Total      *int64 `json:"totalTokens"`
	Input      *int64 `json:"inputTokens"`
	CacheRead  *int64 `json:"cachedInputTokens"`
	CacheWrite *int64 `json:"cacheWriteInputTokens"`
	Output     *int64 `json:"outputTokens"`
	Reasoning  *int64 `json:"reasoningOutputTokens"`
}

func (r codexRawUsage) hasAny() bool {
	return r.Total != nil || r.Input != nil || r.CacheRead != nil || r.CacheWrite != nil || r.Output != nil || r.Reasoning != nil
}

// normalizeCodexBreakdown converts Codex's OpenAI-style token usage into Shoal's
// canonical non-overlapping TokenBreakdown:
//   - Codex inputTokens includes cachedInputTokens (and cacheWriteInputTokens when present).
//   - Codex outputTokens includes reasoningOutputTokens.
//   - Unreported (nil) fields remain nil so the UI never fabricates zeros.
func normalizeCodexBreakdown(r codexRawUsage) protocol.TokenBreakdown {
	var out protocol.TokenBreakdown
	if r.CacheRead != nil {
		out.CacheRead = protocol.Int64Ptr(max(int64(0), *r.CacheRead))
	}
	if r.CacheWrite != nil {
		out.CacheWrite = protocol.Int64Ptr(max(int64(0), *r.CacheWrite))
	}
	if r.Input != nil {
		nonCached := *r.Input
		if out.CacheRead != nil {
			nonCached -= *out.CacheRead
		}
		if out.CacheWrite != nil {
			nonCached -= *out.CacheWrite
		}
		out.Input = protocol.Int64Ptr(max(int64(0), nonCached))
	}
	if r.Reasoning != nil {
		out.Reasoning = protocol.Int64Ptr(max(int64(0), *r.Reasoning))
	}
	if r.Output != nil {
		nonReasoning := *r.Output
		if out.Reasoning != nil {
			nonReasoning -= *out.Reasoning
		}
		out.Output = protocol.Int64Ptr(max(int64(0), nonReasoning))
	}
	if r.Total != nil {
		out.Total = protocol.Int64Ptr(max(int64(0), *r.Total))
	} else if sum, ok := out.TotalTokens(); ok {
		out.Total = protocol.Int64Ptr(sum)
	}
	return out
}

func subtractCodexPtr(cur, base *int64) *int64 {
	if cur == nil {
		return nil
	}
	var b int64
	if base != nil {
		b = *base
	}
	return protocol.Int64Ptr(max(int64(0), *cur-b))
}

func subtractCodexRaw(cur, base codexRawUsage) codexRawUsage {
	return codexRawUsage{
		Total:      subtractCodexPtr(cur.Total, base.Total),
		Input:      subtractCodexPtr(cur.Input, base.Input),
		CacheRead:  subtractCodexPtr(cur.CacheRead, base.CacheRead),
		CacheWrite: subtractCodexPtr(cur.CacheWrite, base.CacheWrite),
		Output:     subtractCodexPtr(cur.Output, base.Output),
		Reasoning:  subtractCodexPtr(cur.Reasoning, base.Reasoning),
	}
}

func buildCodexContextUsage(last codexRawUsage, window int64, now time.Time) protocol.ContextUsage {
	norm := normalizeCodexBreakdown(last)
	u := protocol.ContextUsage{
		Tokens: last.Total,
		Window: window,
	}
	if u.Tokens == nil && norm.Total != nil {
		u.Tokens = protocol.Int64Ptr(*norm.Total)
	}
	if norm.HasBreakdown() {
		u.LastCall = &norm
		if ct, ok := norm.CacheActiveTokens(); ok {
			u.CacheTokens = protocol.Int64Ptr(ct)
			ts := now.UTC()
			u.CacheTouchedAt = &ts
		}
	}
	return u
}
