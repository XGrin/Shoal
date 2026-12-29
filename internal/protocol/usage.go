package protocol

import (
	"slices"
	"time"
)

const (
	// FeatureUsageBreakdown advertises extended context occupancy breakdowns
	// (last-call token split, cache_tokens, cache_touched_at, definitions estimate)
	// and persistent per-turn cumulative token usage (Turn.Usage + EventTurnUsageUpdated).
	FeatureUsageBreakdown = "session.usage_breakdown"

	// EventTurnUsageUpdated updates cumulative token usage for a turn.
	EventTurnUsageUpdated EventKind = "turn.usage"
)

// TokenBreakdown holds normalized, non-overlapping token counts:
//   - Input is ALWAYS non-cached input tokens (never includes CacheRead or CacheWrite).
//   - Output is non-reasoning output tokens when Reasoning is separately reported,
//     so Input + CacheRead + CacheWrite + Output + Reasoning == Total across providers.
//   - Nil pointer fields mean the provider did not report that metric (distinct from 0).
type TokenBreakdown struct {
	Input      *int64 `json:"input,omitempty"`
	CacheRead  *int64 `json:"cache_read,omitempty"`
	CacheWrite *int64 `json:"cache_write,omitempty"`
	Output     *int64 `json:"output,omitempty"`
	Reasoning  *int64 `json:"reasoning,omitempty"`
	Total      *int64 `json:"total,omitempty"`
}

func cloneInt64Ptr(p *int64) *int64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneTimePtr(p *time.Time) *time.Time {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func int64PtrEqual(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func timePtrEqual(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

// Int64Ptr allocates a pointer to v.
func Int64Ptr(v int64) *int64 { return &v }

// Clone returns a deep copy of TokenBreakdown, or nil when b is nil.
func (b *TokenBreakdown) Clone() *TokenBreakdown {
	if b == nil {
		return nil
	}
	cp := b.CloneValue()
	return &cp
}

// CloneValue returns a deep copy of b by value.
func (b TokenBreakdown) CloneValue() TokenBreakdown {
	return TokenBreakdown{
		Input:      cloneInt64Ptr(b.Input),
		CacheRead:  cloneInt64Ptr(b.CacheRead),
		CacheWrite: cloneInt64Ptr(b.CacheWrite),
		Output:     cloneInt64Ptr(b.Output),
		Reasoning:  cloneInt64Ptr(b.Reasoning),
		Total:      cloneInt64Ptr(b.Total),
	}
}

// Equal reports whether a and b contain identical token counts and presence flags.
func (b TokenBreakdown) Equal(other TokenBreakdown) bool {
	return int64PtrEqual(b.Input, other.Input) &&
		int64PtrEqual(b.CacheRead, other.CacheRead) &&
		int64PtrEqual(b.CacheWrite, other.CacheWrite) &&
		int64PtrEqual(b.Output, other.Output) &&
		int64PtrEqual(b.Reasoning, other.Reasoning) &&
		int64PtrEqual(b.Total, other.Total)
}

// HasBreakdown reports whether at least one component metric was reported.
func (b TokenBreakdown) HasBreakdown() bool {
	return b.Input != nil || b.CacheRead != nil || b.CacheWrite != nil || b.Output != nil || b.Reasoning != nil
}

// HasData reports whether any token metric (component or total) is present.
func (b TokenBreakdown) HasData() bool {
	return b.Total != nil || b.HasBreakdown()
}

// TotalTokens returns the reported total, or the sum of non-nil components when Total is omitted.
func (b TokenBreakdown) TotalTokens() (int64, bool) {
	if b.Total != nil && *b.Total >= 0 {
		return *b.Total, true
	}
	if !b.HasBreakdown() {
		return 0, false
	}
	var sum int64
	for _, p := range []*int64{b.Input, b.CacheRead, b.CacheWrite, b.Output, b.Reasoning} {
		if p != nil && *p > 0 {
			sum += *p
		}
	}
	return sum, true
}

// CacheHitRate returns cacheRead / (input + cacheRead + cacheWrite) in [0, 1]
// when cacheRead is reported and total input tokens > 0.
func (b TokenBreakdown) CacheHitRate() (float64, bool) {
	if b.CacheRead == nil || *b.CacheRead < 0 {
		return 0, false
	}
	var input, cw int64
	if b.Input != nil && *b.Input > 0 {
		input = *b.Input
	}
	if b.CacheWrite != nil && *b.CacheWrite > 0 {
		cw = *b.CacheWrite
	}
	denom := input + *b.CacheRead + cw
	if denom <= 0 {
		return 0, false
	}
	rate := float64(*b.CacheRead) / float64(denom)
	return min(1, max(0, rate)), true
}

// CacheActiveTokens returns cacheRead + cacheWrite when either is > 0.
func (b TokenBreakdown) CacheActiveTokens() (int64, bool) {
	var total int64
	if b.CacheRead != nil && *b.CacheRead > 0 {
		total += *b.CacheRead
	}
	if b.CacheWrite != nil && *b.CacheWrite > 0 {
		total += *b.CacheWrite
	}
	if total <= 0 {
		return 0, false
	}
	return total, true
}

// Add accumulates delta into b while keeping unreported (nil) fields nil.
func (b *TokenBreakdown) Add(delta TokenBreakdown) {
	addInt64Ptr(&b.Input, delta.Input)
	addInt64Ptr(&b.CacheRead, delta.CacheRead)
	addInt64Ptr(&b.CacheWrite, delta.CacheWrite)
	addInt64Ptr(&b.Output, delta.Output)
	addInt64Ptr(&b.Reasoning, delta.Reasoning)
	if delta.Total != nil {
		addInt64Ptr(&b.Total, delta.Total)
	} else if t, ok := delta.TotalTokens(); ok {
		addInt64Ptr(&b.Total, &t)
	}
}

func addInt64Ptr(dst **int64, src *int64) {
	if src == nil {
		return
	}
	v := max(int64(0), *src)
	if *dst == nil {
		*dst = &v
		return
	}
	sum := **dst + v
	*dst = &sum
}

// DefinitionsEstimate captures a lightweight estimate of loadable skill catalog
// and MCP server definitions attached to the session context.
type DefinitionsEstimate struct {
	EstimatedTokens int64 `json:"estimated_tokens"`
	SkillCount      int   `json:"skill_count,omitempty"`
	MCPServerCount  int   `json:"mcp_server_count,omitempty"`
}

// Clone returns a deep copy of DefinitionsEstimate, or nil when d is nil.
func (d *DefinitionsEstimate) Clone() *DefinitionsEstimate {
	if d == nil {
		return nil
	}
	cp := *d
	return &cp
}

// Equal reports whether d and other hold identical estimates.
func (d *DefinitionsEstimate) Equal(other *DefinitionsEstimate) bool {
	if d == nil || other == nil {
		return d == other
	}
	return *d == *other
}

// Clone returns a deep copy of ContextUsage.
func (u ContextUsage) Clone() ContextUsage {
	return ContextUsage{
		Tokens:         cloneInt64Ptr(u.Tokens),
		Window:         u.Window,
		LastCall:       u.LastCall.Clone(),
		CacheTokens:    cloneInt64Ptr(u.CacheTokens),
		CacheTouchedAt: cloneTimePtr(u.CacheTouchedAt),
		Definitions:    u.Definitions.Clone(),
	}
}

// Equal reports whether u and other carry identical context usage data.
func (u ContextUsage) Equal(other ContextUsage) bool {
	if u.Window != other.Window || !int64PtrEqual(u.Tokens, other.Tokens) {
		return false
	}
	if !int64PtrEqual(u.CacheTokens, other.CacheTokens) || !timePtrEqual(u.CacheTouchedAt, other.CacheTouchedAt) {
		return false
	}
	if !u.Definitions.Equal(other.Definitions) {
		return false
	}
	if u.LastCall == nil || other.LastCall == nil {
		return u.LastCall == other.LastCall
	}
	return u.LastCall.Equal(*other.LastCall)
}

// ModelUsage records cumulative token usage for a single model in a turn.
type ModelUsage struct {
	Model  string         `json:"model"`
	Role   string         `json:"role,omitempty"` // "primary", "subagent", "auxiliary"
	Calls  int            `json:"calls,omitempty"`
	Tokens TokenBreakdown `json:"tokens"`
}

// Clone returns a deep copy of ModelUsage.
func (m ModelUsage) Clone() ModelUsage {
	return ModelUsage{
		Model:  m.Model,
		Role:   m.Role,
		Calls:  m.Calls,
		Tokens: m.Tokens.CloneValue(),
	}
}

// Equal reports whether m and other are identical.
func (m ModelUsage) Equal(other ModelUsage) bool {
	return m.Model == other.Model &&
		m.Role == other.Role &&
		m.Calls == other.Calls &&
		m.Tokens.Equal(other.Tokens)
}

// TurnUsage records cumulative token usage across all model calls in one turn.
type TurnUsage struct {
	Calls  int            `json:"calls,omitempty"`
	Tokens TokenBreakdown `json:"tokens"`
	Models []ModelUsage   `json:"models,omitempty"`
}

// HasData reports whether the turn recorded any meaningful token usage.
func (u TurnUsage) HasData() bool {
	if u.Tokens.HasData() {
		return true
	}
	for _, m := range u.Models {
		if m.Tokens.HasData() {
			return true
		}
	}
	return false
}

// Clone returns a deep copy of TurnUsage, or nil when u is nil.
func (u *TurnUsage) Clone() *TurnUsage {
	if u == nil {
		return nil
	}
	cp := u.CloneValue()
	return &cp
}

// CloneValue returns a deep copy of TurnUsage by value.
func (u TurnUsage) CloneValue() TurnUsage {
	var models []ModelUsage
	if len(u.Models) > 0 {
		models = make([]ModelUsage, len(u.Models))
		for i, m := range u.Models {
			models[i] = m.Clone()
		}
	}
	return TurnUsage{
		Calls:  u.Calls,
		Tokens: u.Tokens.CloneValue(),
		Models: models,
	}
}

// Equal reports whether u and other carry identical turn usage data.
func (u TurnUsage) Equal(other TurnUsage) bool {
	return u.Calls == other.Calls &&
		u.Tokens.Equal(other.Tokens) &&
		slices.EqualFunc(u.Models, other.Models, func(a, b ModelUsage) bool { return a.Equal(b) })
}
