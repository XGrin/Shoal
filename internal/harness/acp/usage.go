package acp

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

type acpRawUsage struct {
	InputTokens              *int64 `json:"inputTokens"`
	InputTokensSnake         *int64 `json:"input_tokens"`
	OutputTokens             *int64 `json:"outputTokens"`
	OutputTokensSnake        *int64 `json:"output_tokens"`
	ThoughtTokens            *int64 `json:"thoughtTokens"`
	ThoughtTokensSnake       *int64 `json:"thought_tokens"`
	ReasoningTokens          *int64 `json:"reasoningTokens"`
	ReasoningTokensSnake     *int64 `json:"reasoning_tokens"`
	ReasoningOutputTokens    *int64 `json:"reasoningOutputTokens"`
	ReasoningOutputSnake     *int64 `json:"reasoning_output_tokens"`
	CachedReadTokens         *int64 `json:"cachedReadTokens"`
	CachedReadTokensSnake    *int64 `json:"cached_read_tokens"`
	CachedInputTokens        *int64 `json:"cachedInputTokens"`
	CachedInputTokensSnake   *int64 `json:"cached_input_tokens"`
	CachedWriteTokens        *int64 `json:"cachedWriteTokens"`
	CachedWriteTokensSnake   *int64 `json:"cached_write_tokens"`
	CacheReadInputTokens     *int64 `json:"cacheReadInputTokens"`
	CacheReadInputSnake      *int64 `json:"cache_read_input_tokens"`
	CacheCreationInputTokens *int64 `json:"cacheCreationInputTokens"`
	CacheCreationInputSnake  *int64 `json:"cache_creation_input_tokens"`
	TotalTokens              *int64 `json:"totalTokens"`
	TotalTokensSnake         *int64 `json:"total_tokens"`
}

func firstInt64Ptr(ptrs ...*int64) *int64 {
	for _, p := range ptrs {
		if p != nil {
			return p
		}
	}
	return nil
}

func (r acpRawUsage) hasAny() bool {
	return firstInt64Ptr(
		r.InputTokens, r.InputTokensSnake,
		r.OutputTokens, r.OutputTokensSnake,
		r.ThoughtTokens, r.ThoughtTokensSnake,
		r.ReasoningTokens, r.ReasoningTokensSnake,
		r.ReasoningOutputTokens, r.ReasoningOutputSnake,
		r.CachedReadTokens, r.CachedReadTokensSnake,
		r.CachedInputTokens, r.CachedInputTokensSnake,
		r.CachedWriteTokens, r.CachedWriteTokensSnake,
		r.CacheReadInputTokens, r.CacheReadInputSnake,
		r.CacheCreationInputTokens, r.CacheCreationInputSnake,
		r.TotalTokens, r.TotalTokensSnake,
	) != nil
}

// normalizeACPUsage normalizes an ACP Usage payload (from token_usage or promptResponse.usage).
// It distinguishes locked claude-agent-acp@0.116.0 (where inputTokens already excludes cache
// and totalTokens = inputTokens + outputTokens + cachedReadTokens + cachedWriteTokens) from
// generic ACP agents (where inputTokens includes cachedReadTokens + cachedWriteTokens and
// totalTokens = inputTokens + outputTokens [+ thoughtTokens]).
func normalizeACPUsage(r acpRawUsage, provider protocol.Provider) protocol.TokenBreakdown {
	defaultIncludesCache := provider != protocol.ProviderClaude
	return normalizeUsageAuto(r, defaultIncludesCache, false)
}

// normalizeQuotaTokenCount normalizes a _meta.quota.token_count or _meta.quota.model_usage[].token_count
// object from claude-agent-acp@0.116.0. In claude-agent-acp, inputTokens excludes cache counters and
// reasoningOutputTokens is a hardcoded 0 placeholder (Claude includes thinking inside outputTokens).
func normalizeQuotaTokenCount(r acpRawUsage, provider protocol.Provider) protocol.TokenBreakdown {
	suppressZeroReasoning := provider == protocol.ProviderClaude || (r.ReasoningOutputTokens != nil && *r.ReasoningOutputTokens == 0)
	return normalizeUsageAuto(r, false, suppressZeroReasoning)
}

// normalizeModelUsageEntry normalizes a per-model entry from a map-shaped model_usage object.
func normalizeModelUsageEntry(r acpRawUsage, provider protocol.Provider) protocol.TokenBreakdown {
	usesAnthropicKeys := r.CacheReadInputTokens != nil || r.CacheReadInputSnake != nil ||
		r.CacheCreationInputTokens != nil || r.CacheCreationInputSnake != nil
	usesACPKeys := r.CachedReadTokens != nil || r.CachedReadTokensSnake != nil ||
		r.CachedWriteTokens != nil || r.CachedWriteTokensSnake != nil
	defaultIncludesCache := usesACPKeys && !usesAnthropicKeys && provider != protocol.ProviderClaude
	return normalizeUsageAuto(r, defaultIncludesCache, false)
}

func normalizeUsageAuto(r acpRawUsage, defaultIncludesCache bool, suppressZeroReasoning bool) protocol.TokenBreakdown {
	var out protocol.TokenBreakdown
	rawIn := firstInt64Ptr(r.InputTokens, r.InputTokensSnake)
	rawOut := firstInt64Ptr(r.OutputTokens, r.OutputTokensSnake)
	rawReason := firstInt64Ptr(
		r.ThoughtTokens, r.ThoughtTokensSnake,
		r.ReasoningTokens, r.ReasoningTokensSnake,
		r.ReasoningOutputTokens, r.ReasoningOutputSnake,
	)
	rawCR := firstInt64Ptr(
		r.CachedReadTokens, r.CachedReadTokensSnake,
		r.CachedInputTokens, r.CachedInputTokensSnake,
		r.CacheReadInputTokens, r.CacheReadInputSnake,
	)
	rawCW := firstInt64Ptr(
		r.CachedWriteTokens, r.CachedWriteTokensSnake,
		r.CacheCreationInputTokens, r.CacheCreationInputSnake,
	)
	rawTotal := firstInt64Ptr(r.TotalTokens, r.TotalTokensSnake)

	if rawCR != nil {
		out.CacheRead = protocol.Int64Ptr(max(int64(0), *rawCR))
	}
	if rawCW != nil {
		out.CacheWrite = protocol.Int64Ptr(max(int64(0), *rawCW))
	}
	if rawReason != nil && !(suppressZeroReasoning && *rawReason == 0) {
		out.Reasoning = protocol.Int64Ptr(max(int64(0), *rawReason))
	}

	var cacheSum int64
	if out.CacheRead != nil {
		cacheSum += *out.CacheRead
	}
	if out.CacheWrite != nil {
		cacheSum += *out.CacheWrite
	}

	// Determine whether rawIn already excludes cache or includes cache using totalTokens when present.
	inputIncludesCache := defaultIncludesCache
	if rawIn != nil && cacheSum > 0 {
		inVal := max(int64(0), *rawIn)
		var outVal, reasonVal int64
		if rawOut != nil {
			outVal = max(int64(0), *rawOut)
		}
		if out.Reasoning != nil {
			reasonVal = *out.Reasoning
		}
		if rawTotal != nil && *rawTotal >= 0 {
			tot := *rawTotal
			matchesExcluded := tot == inVal+cacheSum+outVal || (reasonVal > 0 && tot == inVal+cacheSum+outVal+reasonVal)
			matchesIncluded := tot == inVal+outVal || (reasonVal > 0 && tot == inVal+outVal+reasonVal)
			switch {
			case matchesExcluded && !matchesIncluded:
				inputIncludesCache = false
			case matchesIncluded && !matchesExcluded:
				inputIncludesCache = true
			case inVal < cacheSum:
				inputIncludesCache = false
			}
		} else if inVal < cacheSum {
			inputIncludesCache = false
		}
	}

	if rawIn != nil {
		inVal := *rawIn
		if inputIncludesCache {
			inVal -= cacheSum
		}
		out.Input = protocol.Int64Ptr(max(int64(0), inVal))
	}

	if rawOut != nil {
		outVal := max(int64(0), *rawOut)
		if out.Reasoning != nil && rawTotal != nil && rawIn != nil {
			var inPlusCache int64
			if out.Input != nil {
				inPlusCache += *out.Input
			}
			inPlusCache += cacheSum
			if inPlusCache+outVal == *rawTotal && outVal >= *out.Reasoning {
				outVal -= *out.Reasoning
			}
		}
		out.Output = protocol.Int64Ptr(max(int64(0), outVal))
	}

	if rawTotal != nil {
		out.Total = protocol.Int64Ptr(max(int64(0), *rawTotal))
	} else if sum, ok := out.TotalTokens(); ok {
		out.Total = protocol.Int64Ptr(sum)
	}
	return out
}

type acpQuotaModelEntry struct {
	Model        string       `json:"model"`
	Role         string       `json:"role"`
	TokenCount   *acpRawUsage `json:"token_count"`
	TokenCountCC *acpRawUsage `json:"tokenCount"`
	Usage        *acpRawUsage `json:"usage"`
	acpRawUsage
	Calls int `json:"calls"`
}

func normalizeACPModelRole(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "primary":
		return "primary"
	case "subagent":
		return "subagent"
	case "auxiliary":
		return "auxiliary"
	default:
		return ""
	}
}

func parseACPQuotaTokenCount(meta map[string]any, provider protocol.Provider) (protocol.TokenBreakdown, bool) {
	if len(meta) == 0 {
		return protocol.TokenBreakdown{}, false
	}
	quota, ok := meta["quota"].(map[string]any)
	if !ok {
		return protocol.TokenBreakdown{}, false
	}
	candidate, ok := quota["token_count"]
	if !ok {
		candidate, ok = quota["tokenCount"]
	}
	if !ok || candidate == nil {
		return protocol.TokenBreakdown{}, false
	}
	b, err := json.Marshal(candidate)
	if err != nil {
		return protocol.TokenBreakdown{}, false
	}
	var raw acpRawUsage
	if json.Unmarshal(b, &raw) != nil || !raw.hasAny() {
		return protocol.TokenBreakdown{}, false
	}
	norm := normalizeQuotaTokenCount(raw, provider)
	return norm, norm.HasData()
}

// parseACPModelUsage decodes _meta.quota.model_usage in both the locked claude-agent-acp@0.116.0
// array format ([{model, token_count: {...}}]) and legacy map formats ({[model]: {...}}).
func parseACPModelUsage(meta map[string]any, provider protocol.Provider, primaryModel string) []protocol.ModelUsage {
	if len(meta) == 0 {
		return nil
	}
	var candidate any
	if quota, ok := meta["quota"].(map[string]any); ok {
		if mu, ok := quota["model_usage"]; ok {
			candidate = mu
		} else if mu, ok := quota["modelUsage"]; ok {
			candidate = mu
		}
	}
	if candidate == nil {
		if cc, ok := meta["claudeCode"].(map[string]any); ok {
			if mu, ok := cc["modelUsage"]; ok {
				candidate = mu
			} else if mu, ok := cc["model_usage"]; ok {
				candidate = mu
			}
		}
	}
	if candidate == nil {
		if mu, ok := meta["model_usage"]; ok {
			candidate = mu
		} else if mu, ok := meta["modelUsage"]; ok {
			candidate = mu
		}
	}
	if candidate == nil {
		return nil
	}
	b, err := json.Marshal(candidate)
	if err != nil {
		return nil
	}
	trimmed := bytes.TrimSpace(b)
	if len(trimmed) == 0 {
		return nil
	}

	type parsedRow struct {
		model  string
		role   string
		calls  int
		tokens protocol.TokenBreakdown
	}
	var rows []parsedRow

	switch trimmed[0] {
	case '[':
		var list []acpQuotaModelEntry
		if json.Unmarshal(trimmed, &list) != nil || len(list) == 0 {
			return nil
		}
		for _, item := range list {
			modelID := strings.TrimSpace(item.Model)
			if modelID == "" {
				continue
			}
			var norm protocol.TokenBreakdown
			switch {
			case item.TokenCount != nil && item.TokenCount.hasAny():
				norm = normalizeQuotaTokenCount(*item.TokenCount, provider)
			case item.TokenCountCC != nil && item.TokenCountCC.hasAny():
				norm = normalizeQuotaTokenCount(*item.TokenCountCC, provider)
			case item.Usage != nil && item.Usage.hasAny():
				norm = normalizeACPUsage(*item.Usage, provider)
			case item.acpRawUsage.hasAny():
				norm = normalizeModelUsageEntry(item.acpRawUsage, provider)
			}
			if !norm.HasData() {
				continue
			}
			rows = append(rows, parsedRow{model: modelID, role: normalizeACPModelRole(item.Role), calls: item.Calls, tokens: norm})
		}
	case '{':
		var m map[string]acpQuotaModelEntry
		if json.Unmarshal(trimmed, &m) != nil || len(m) == 0 {
			return nil
		}
		for name, item := range m {
			modelID := strings.TrimSpace(name)
			if modelID == "" {
				continue
			}
			var norm protocol.TokenBreakdown
			switch {
			case item.TokenCount != nil && item.TokenCount.hasAny():
				norm = normalizeQuotaTokenCount(*item.TokenCount, provider)
			case item.TokenCountCC != nil && item.TokenCountCC.hasAny():
				norm = normalizeQuotaTokenCount(*item.TokenCountCC, provider)
			case item.Usage != nil && item.Usage.hasAny():
				norm = normalizeACPUsage(*item.Usage, provider)
			case item.acpRawUsage.hasAny():
				norm = normalizeModelUsageEntry(item.acpRawUsage, provider)
			}
			if !norm.HasData() {
				continue
			}
			rows = append(rows, parsedRow{model: modelID, role: normalizeACPModelRole(item.Role), calls: item.Calls, tokens: norm})
		}
	default:
		return nil
	}

	if len(rows) == 0 {
		return nil
	}

	type accEntry struct {
		usage        protocol.ModelUsage
		roleConflict bool
		total        int64
	}
	byModel := make(map[string]*accEntry, len(rows))
	order := make([]string, 0, len(rows))
	for _, r := range rows {
		e, ok := byModel[r.model]
		if !ok {
			e = &accEntry{usage: protocol.ModelUsage{Model: r.model, Role: r.role}}
			byModel[r.model] = e
			order = append(order, r.model)
		} else if r.role != "" && !e.roleConflict {
			if e.usage.Role == "" {
				e.usage.Role = r.role
			} else if e.usage.Role != r.role {
				e.roleConflict = true
				e.usage.Role = ""
			}
		}
		e.usage.Calls += r.calls
		e.usage.Tokens.Add(r.tokens)
	}

	entries := make([]*accEntry, 0, len(order))
	for _, id := range order {
		e := byModel[id]
		e.total, _ = e.usage.Tokens.TotalTokens()
		entries = append(entries, e)
	}

	primaryNorm := strings.ToLower(strings.TrimSpace(primaryModel))
	if idx := strings.IndexByte(primaryNorm, '['); idx >= 0 {
		primaryNorm = primaryNorm[:idx]
	}
	matchesPrimary := func(model string) bool {
		if primaryNorm == "" {
			return false
		}
		m := strings.ToLower(strings.TrimSpace(model))
		if idx := strings.IndexByte(m, '['); idx >= 0 {
			m = m[:idx]
		}
		return m == primaryNorm || strings.ReplaceAll(m, ".", "-") == strings.ReplaceAll(primaryNorm, ".", "-")
	}
	slices.SortFunc(entries, func(a, b *accEntry) int {
		aPri := a.usage.Role == "primary" || (!a.roleConflict && a.usage.Role == "" && matchesPrimary(a.usage.Model))
		bPri := b.usage.Role == "primary" || (!b.roleConflict && b.usage.Role == "" && matchesPrimary(b.usage.Model))
		if aPri != bPri {
			if aPri {
				return -1
			}
			return 1
		}
		if a.total != b.total {
			if a.total > b.total {
				return -1
			}
			return 1
		}
		return strings.Compare(a.usage.Model, b.usage.Model)
	})

	models := make([]protocol.ModelUsage, len(entries))
	for i, e := range entries {
		if e.usage.Role == "" && !e.roleConflict && matchesPrimary(e.usage.Model) {
			e.usage.Role = "primary"
		}
		models[i] = e.usage
	}
	return models
}

func applyCacheFromBreakdown(u *protocol.ContextUsage, b protocol.TokenBreakdown, now time.Time) {
	if ct, ok := b.CacheActiveTokens(); ok {
		u.CacheTokens = protocol.Int64Ptr(ct)
		ts := now.UTC()
		u.CacheTouchedAt = &ts
	}
}
