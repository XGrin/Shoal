package pi

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

type piRawUsage struct {
	Input       *int64 `json:"input"`
	Output      *int64 `json:"output"`
	CacheRead   *int64 `json:"cacheRead"`
	CacheWrite  *int64 `json:"cacheWrite"`
	Reasoning   *int64 `json:"reasoning"`
	Thinking    *int64 `json:"thinking"`
	TotalTokens *int64 `json:"totalTokens"`
	Total       *int64 `json:"total"`
}

func (r piRawUsage) hasAny() bool {
	return r.Input != nil || r.Output != nil || r.CacheRead != nil || r.CacheWrite != nil ||
		r.Reasoning != nil || r.Thinking != nil || r.TotalTokens != nil || r.Total != nil
}

// normalizePiBreakdown converts Pi's message_end / get_session_stats token object
// into Shoal's normalized TokenBreakdown. In Pi (@mariozechner/pi-ai), input is
// already non-cached input tokens (separate from cacheRead and cacheWrite).
func normalizePiBreakdown(r piRawUsage) protocol.TokenBreakdown {
	var out protocol.TokenBreakdown
	if r.Input != nil {
		out.Input = protocol.Int64Ptr(max(int64(0), *r.Input))
	}
	if r.CacheRead != nil {
		out.CacheRead = protocol.Int64Ptr(max(int64(0), *r.CacheRead))
	}
	if r.CacheWrite != nil {
		out.CacheWrite = protocol.Int64Ptr(max(int64(0), *r.CacheWrite))
	}
	rawReason := r.Reasoning
	if rawReason == nil {
		rawReason = r.Thinking
	}
	if rawReason != nil {
		out.Reasoning = protocol.Int64Ptr(max(int64(0), *rawReason))
	}
	rawTotal := r.TotalTokens
	if rawTotal == nil {
		rawTotal = r.Total
	}
	if r.Output != nil {
		outVal := max(int64(0), *r.Output)
		if out.Reasoning != nil && rawTotal != nil {
			var inSum int64
			if out.Input != nil {
				inSum += *out.Input
			}
			if out.CacheRead != nil {
				inSum += *out.CacheRead
			}
			if out.CacheWrite != nil {
				inSum += *out.CacheWrite
			}
			if inSum+outVal == *rawTotal && outVal >= *out.Reasoning {
				outVal -= *out.Reasoning
			}
		}
		out.Output = protocol.Int64Ptr(outVal)
	}
	if rawTotal != nil {
		out.Total = protocol.Int64Ptr(max(int64(0), *rawTotal))
	} else if sum, ok := out.TotalTokens(); ok {
		out.Total = protocol.Int64Ptr(sum)
	}
	return out
}

func subtractPiBreakdown(cur, base protocol.TokenBreakdown) protocol.TokenBreakdown {
	sub := func(a, b *int64) *int64 {
		if a == nil {
			return nil
		}
		var bv int64
		if b != nil {
			bv = *b
		}
		return protocol.Int64Ptr(max(int64(0), *a-bv))
	}
	out := protocol.TokenBreakdown{
		Input:      sub(cur.Input, base.Input),
		CacheRead:  sub(cur.CacheRead, base.CacheRead),
		CacheWrite: sub(cur.CacheWrite, base.CacheWrite),
		Output:     sub(cur.Output, base.Output),
		Reasoning:  sub(cur.Reasoning, base.Reasoning),
		Total:      sub(cur.Total, base.Total),
	}
	if out.Total == nil {
		if sum, ok := out.TotalTokens(); ok {
			out.Total = protocol.Int64Ptr(sum)
		}
	}
	return out
}

type piStatsKind uint8

const (
	piStatsToolUse piStatsKind = iota
	piStatsAgentEnd
	piStatsCompaction
)

type piStatsRequest struct {
	turnID string
	kind   piStatsKind
}

type piTurnStats struct {
	turnID         string
	model          string
	baselineKnown  bool
	baselineTokens *protocol.TokenBreakdown
	byMsg          bool
	ended          bool
	settled        bool
	invalidated    bool
}

type piModelAcc struct {
	model  string
	calls  int
	tokens protocol.TokenBreakdown
}

func (s *session) finishPendingFinalStatsLocked() {
	if s.pendingFinalStatsCount > 0 {
		s.pendingFinalStatsCount--
	}
	if s.pendingFinalStatsCount == 0 && s.pendingFinalStats != nil {
		close(s.pendingFinalStats)
		s.pendingFinalStats = nil
	}
}

func (s *session) beginTurnStatsLocked(turnID string) {
	if s.turnStats == nil {
		s.turnStats = make(map[string]*piTurnStats)
	}
	// Any prior turn whose final stats have not settled before this turn begins
	// can no longer produce a clean turn-boundary snapshot from Pi's session-cumulative
	// get_session_stats: invalidate it, abort its in-flight RPC, and require a fresh
	// settled snapshot before attributing subsequent turns via stats delta.
	hasUnsettledPrev := false
	for _, prevID := range s.turnStatsOrder {
		if prevID == turnID {
			continue
		}
		if prev := s.turnStats[prevID]; prev != nil && !prev.settled {
			prev.invalidated = true
			hasUnsettledPrev = true
		}
	}
	if hasUnsettledPrev {
		s.statsBaselineKnown = false
		s.lastStatsTokens = nil
		if s.activeStatsCancel != nil && s.activeStatsTurnID != turnID {
			s.activeStatsCancel()
		}
	} else if s.activeStatsCancel != nil && s.activeStatsKind == piStatsToolUse && s.activeStatsTurnID != turnID {
		s.activeStatsCancel()
	}

	ts := &piTurnStats{
		turnID: turnID,
		model:  s.activeModel,
	}
	if !hasUnsettledPrev && s.statsBaselineKnown {
		ts.baselineKnown = true
		ts.baselineTokens = s.lastStatsTokens.Clone()
	}
	s.turnStats[turnID] = ts
	s.turnStatsOrder = append(s.turnStatsOrder, turnID)
	s.lastStartedTurnID = turnID
	if len(s.turnStatsOrder) > 64 {
		evict := s.turnStatsOrder[0]
		s.turnStatsOrder = s.turnStatsOrder[1:]
		if evict != turnID {
			delete(s.turnStats, evict)
		}
	}
}

func (s *session) skipStaleStatsRequestLocked(req piStatsRequest) bool {
	ts := s.turnStats[req.turnID]
	switch req.kind {
	case piStatsToolUse:
		if req.turnID != "" && s.lastStartedTurnID != "" && req.turnID != s.lastStartedTurnID {
			return true
		}
		if req.turnID != "" && s.usageTurnID != "" && req.turnID != s.usageTurnID {
			return true
		}
		return ts != nil && (ts.ended || ts.invalidated)
	case piStatsAgentEnd:
		if (ts != nil && ts.invalidated) || (req.turnID != "" && s.lastStartedTurnID != "" && req.turnID != s.lastStartedTurnID) {
			if ts != nil {
				ts.settled = true
				ts.invalidated = true
			}
			return true
		}
		return false
	case piStatsCompaction:
		if req.turnID != "" && s.lastStartedTurnID != "" && req.turnID != s.lastStartedTurnID {
			s.statsBaselineKnown = false
			s.lastStatsTokens = nil
			if cur := s.turnStats[s.lastStartedTurnID]; cur != nil {
				cur.baselineKnown = false
				cur.baselineTokens = nil
			}
			return true
		}
		return false
	default:
		return false
	}
}

func (s *session) handleFailedSessionStatsLocked(req piStatsRequest) {
	switch req.kind {
	case piStatsAgentEnd:
		if ts := s.turnStats[req.turnID]; ts != nil {
			ts.settled = true
		}
		// Only invalidate the live session baseline if no newer turn has already
		// superseded this turn.
		if req.turnID == "" || req.turnID == s.lastStartedTurnID {
			s.statsBaselineKnown = false
			s.lastStatsTokens = nil
		}
	case piStatsCompaction:
		if req.turnID == "" || req.turnID == s.lastStartedTurnID {
			s.statsBaselineKnown = false
			s.lastStatsTokens = nil
		}
	}
}

func (s *session) applySessionStatsLocked(req piStatsRequest, rawStats struct {
	Usage  protocol.ContextUsage `json:"contextUsage"`
	Tokens *piRawUsage           `json:"tokens"`
}) (ctxUsage protocol.ContextUsage, fallbackTurnUsage *protocol.TurnUsage) {
	ts := s.turnStats[req.turnID]
	// Discard late responses once a newer turn has started or this turn was invalidated:
	// Pi's get_session_stats is session-cumulative, so a late snapshot can include tokens
	// from the newer turn and must neither pollute the ended turn nor seed a baseline.
	if s.skipStaleStatsRequestLocked(req) {
		return protocol.ContextUsage{}, nil
	}

	sameModel := ts == nil || ts.model == "" || strings.EqualFold(ts.model, s.activeModel)
	ctxUsage = rawStats.Usage.Clone()
	if sameModel {
		if s.lastCall != nil {
			ctxUsage.LastCall = s.lastCall.Clone()
		}
		if s.lastCacheTokens != nil {
			v := *s.lastCacheTokens
			ctxUsage.CacheTokens = &v
		}
		if s.lastCacheTouched != nil {
			ts := *s.lastCacheTouched
			ctxUsage.CacheTouchedAt = &ts
		}
	}

	if rawStats.Tokens == nil || !rawStats.Tokens.hasAny() {
		s.handleFailedSessionStatsLocked(req)
		return ctxUsage, nil
	}

	curTokens := normalizePiBreakdown(*rawStats.Tokens)

	if req.kind == piStatsCompaction {
		// Compaction stats include compaction summary generation across the session;
		// advance baseline for future turns without rewriting the completed turn's usage.
		if s.lastStartedTurnID == "" || s.lastStartedTurnID == req.turnID {
			s.lastStatsTokens = curTokens.Clone()
			s.statsBaselineKnown = true
		}
		return ctxUsage, nil
	}

	if ts != nil && !ts.byMsg && ts.baselineKnown {
		var baseTokens protocol.TokenBreakdown
		if ts.baselineTokens != nil {
			baseTokens = *ts.baselineTokens
		}
		deltaTokens := subtractPiBreakdown(curTokens, baseTokens)
		if deltaTokens.HasData() {
			tu := protocol.TurnUsage{
				Tokens: deltaTokens,
			}
			if ts.model != "" {
				tu.Models = []protocol.ModelUsage{{
					Model:  ts.model,
					Role:   "primary",
					Tokens: deltaTokens.CloneValue(),
				}}
			}
			fallbackTurnUsage = &tu
		}
	}

	// Only a settled turn-boundary (agent_end) snapshot for the latest started turn
	// can establish or advance the session baseline; mid-turn toolUse refreshes never
	// establish a turn boundary.
	if req.kind == piStatsAgentEnd {
		if ts != nil {
			ts.settled = true
		}
		if req.turnID == "" || req.turnID == s.lastStartedTurnID {
			s.lastStatsTokens = curTokens.Clone()
			s.statsBaselineKnown = true
		}
	}

	return ctxUsage, fallbackTurnUsage
}

func (s *session) recordMessageEndUsage(raw json.RawMessage) (*protocol.TurnUsage, string) {
	var msg struct {
		Message struct {
			Role     string      `json:"role"`
			Model    string      `json:"model"`
			Provider string      `json:"provider"`
			Usage    *piRawUsage `json:"usage"`
		} `json:"message"`
	}
	if json.Unmarshal(raw, &msg) != nil || msg.Message.Usage == nil {
		return nil, ""
	}
	if msg.Message.Role != "" && msg.Message.Role != "assistant" {
		return nil, ""
	}
	if !msg.Message.Usage.hasAny() {
		return nil, ""
	}

	norm := normalizePiBreakdown(*msg.Message.Usage)
	if !norm.HasData() {
		return nil, ""
	}
	modelID := strings.TrimSpace(msg.Message.Model)
	if modelID != "" && strings.TrimSpace(msg.Message.Provider) != "" && !strings.Contains(modelID, "/") {
		modelID = formatPiModelID(msg.Message.Provider, modelID)
	}
	now := time.Now().UTC()

	s.mu.Lock()
	defer s.mu.Unlock()
	if modelID == "" {
		modelID = s.activeModel
	}
	if norm.HasBreakdown() {
		s.lastCall = norm.Clone()
	}
	if ct, ok := norm.CacheActiveTokens(); ok {
		s.lastCacheTokens = protocol.Int64Ptr(ct)
		ts := now
		s.lastCacheTouched = &ts
	}
	s.turnUsageByMsg = true
	if ts := s.turnStats[s.usageTurnID]; ts != nil {
		ts.byMsg = true
	}
	s.turnUsageCalls++
	s.turnUsageTokens.Add(norm)
	if modelID != "" {
		if s.turnUsageModels == nil {
			s.turnUsageModels = make(map[string]*piModelAcc)
		}
		acc, ok := s.turnUsageModels[modelID]
		if !ok {
			acc = &piModelAcc{model: modelID}
			s.turnUsageModels[modelID] = acc
			s.turnUsageModelOrder = append(s.turnUsageModelOrder, modelID)
		}
		acc.calls++
		acc.tokens.Add(norm)
	}
	tu := s.snapshotTurnUsageLocked()
	return &tu, s.usageTurnID
}

func (s *session) snapshotTurnUsageLocked() protocol.TurnUsage {
	tu := protocol.TurnUsage{
		Calls:  s.turnUsageCalls,
		Tokens: s.turnUsageTokens.CloneValue(),
	}
	if len(s.turnUsageModelOrder) > 0 {
		models := make([]protocol.ModelUsage, 0, len(s.turnUsageModelOrder))
		for _, id := range s.turnUsageModelOrder {
			acc := s.turnUsageModels[id]
			if acc == nil {
				continue
			}
			models = append(models, protocol.ModelUsage{
				Model:  acc.model,
				Calls:  acc.calls,
				Tokens: acc.tokens.CloneValue(),
			})
		}
		slices.SortFunc(models, func(a, b protocol.ModelUsage) int {
			aPri := s.activeModel != "" && strings.EqualFold(a.Model, s.activeModel)
			bPri := s.activeModel != "" && strings.EqualFold(b.Model, s.activeModel)
			if aPri != bPri {
				if aPri {
					return -1
				}
				return 1
			}
			at, _ := a.Tokens.TotalTokens()
			bt, _ := b.Tokens.TotalTokens()
			if at != bt {
				if at > bt {
					return -1
				}
				return 1
			}
			return strings.Compare(a.Model, b.Model)
		})
		for i := range models {
			if s.activeModel != "" && strings.EqualFold(models[i].Model, s.activeModel) {
				models[i].Role = "primary"
			}
		}
		tu.Models = models
	}
	return tu
}
