package pi

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/storage"
)

func TestPiMessageEndMultiModelNormalization(t *testing.T) {
	// Pi input is already non-cached.
	norm := normalizePiBreakdown(piRawUsage{
		Input:       protocol.Int64Ptr(1420),
		CacheRead:   protocol.Int64Ptr(8960),
		CacheWrite:  protocol.Int64Ptr(540),
		Output:      protocol.Int64Ptr(1100),
		TotalTokens: protocol.Int64Ptr(12020),
	})
	if *norm.Input != 1420 || *norm.CacheRead != 8960 || *norm.CacheWrite != 540 || *norm.Output != 1100 || *norm.Total != 12020 {
		t.Fatalf("unexpected pi breakdown: %+v", norm)
	}
	if norm.Reasoning != nil {
		t.Fatalf("expected unreported reasoning nil, got %v", norm.Reasoning)
	}

	s := &session{
		activeModel: "anthropic/claude-sonnet-4-5",
		usageTurnID: "turn-pi-1",
	}

	msg1, _ := json.Marshal(map[string]any{
		"type": "message_end",
		"message": map[string]any{
			"role":       "assistant",
			"provider":   "anthropic",
			"model":      "claude-sonnet-4-5",
			"stopReason": "toolUse",
			"usage": map[string]any{
				"input":       1000,
				"cacheRead":   8000,
				"cacheWrite":  500,
				"output":      700,
				"totalTokens": 10200,
			},
		},
	})
	msg2, _ := json.Marshal(map[string]any{
		"type": "message_end",
		"message": map[string]any{
			"role":       "assistant",
			"provider":   "anthropic",
			"model":      "claude-haiku-4-5",
			"stopReason": "stop",
			"usage": map[string]any{
				"input":       420,
				"cacheRead":   960,
				"cacheWrite":  40,
				"output":      400,
				"totalTokens": 1820,
			},
		},
	})

	if tu1, tid := s.recordMessageEndUsage(msg1); tu1 == nil || tid != "turn-pi-1" || tu1.Calls != 1 {
		t.Fatalf("unexpected first message_end usage: %+v tid=%q", tu1, tid)
	}
	tu2, tid := s.recordMessageEndUsage(msg2)
	if tu2 == nil || tid != "turn-pi-1" || tu2.Calls != 2 {
		t.Fatalf("unexpected second message_end usage: %+v tid=%q", tu2, tid)
	}
	if *tu2.Tokens.Input != 1420 || *tu2.Tokens.CacheRead != 8960 || *tu2.Tokens.CacheWrite != 540 || *tu2.Tokens.Output != 1100 || *tu2.Tokens.Total != 12020 {
		t.Fatalf("unexpected accumulated pi tokens: %+v", tu2.Tokens)
	}
	// Primary model matching activeModel is labeled "primary"; non-primary models reported
	// without an upstream role keep Role="" (never guessed as "subagent").
	if len(tu2.Models) != 2 || tu2.Models[0].Model != "anthropic/claude-sonnet-4-5" || tu2.Models[0].Role != "primary" || tu2.Models[1].Model != "anthropic/claude-haiku-4-5" || tu2.Models[1].Role != "" {
		t.Fatalf("unexpected pi model split: %+v", tu2.Models)
	}
	if s.lastCall == nil || *s.lastCall.Input != 420 || s.lastCacheTokens == nil || *s.lastCacheTokens != 1000 || s.lastCacheTouched == nil {
		t.Fatalf("expected lastCall & cache tracking updated, got lastCall=%+v cache=%v touched=%v", s.lastCall, s.lastCacheTokens, s.lastCacheTouched)
	}

	// When activeModel does not match any model reported in message_end, no role is fabricated.
	sUnmatched := &session{
		activeModel: "anthropic/claude-opus-4-6",
		usageTurnID: "turn-pi-unmatched",
	}
	sUnmatched.recordMessageEndUsage(msg1)
	tuUnmatched, _ := sUnmatched.recordMessageEndUsage(msg2)
	if len(tuUnmatched.Models) != 2 {
		t.Fatalf("expected 2 models, got %+v", tuUnmatched.Models)
	}
	for _, m := range tuUnmatched.Models {
		if m.Role != "" {
			t.Fatalf("expected unmatched model %q to keep empty Role, got %q", m.Model, m.Role)
		}
	}
	if tuUnmatched.Models[0].Model != "anthropic/claude-sonnet-4-5" || *tuUnmatched.Models[0].Tokens.Total != 10200 {
		t.Fatalf("expected descending token order preserved, got %+v", tuUnmatched.Models)
	}
}

// TestPiStatsOnlyResumedSessionBaseline verifies that:
//  1. A resumed session seeded with prior cumulative stats only attributes the new turn's delta;
//  2. A resumed session whose baseline was NOT known omits the first turn's fallback delta
//     rather than attributing the entire historical session to turn 1, then accurately records turn 2;
//  3. Mid-turn toolUse refreshes never prematurely establish a turn-boundary baseline.
func TestPiStatsOnlyResumedSessionBaseline(t *testing.T) {
	makeStats := func(in, out, cr, cw, tot int64) (raw struct {
		Usage  protocol.ContextUsage `json:"contextUsage"`
		Tokens *piRawUsage           `json:"tokens"`
	}) {
		raw.Usage = protocol.ContextUsage{Tokens: protocol.Int64Ptr(in + out), Window: 200000}
		raw.Tokens = &piRawUsage{
			Input:      protocol.Int64Ptr(in),
			Output:     protocol.Int64Ptr(out),
			CacheRead:  protocol.Int64Ptr(cr),
			CacheWrite: protocol.Int64Ptr(cw),
			Total:      protocol.Int64Ptr(tot),
		}
		return raw
	}

	// Case A: Resumed session seeded at init with historical 50,000 tokens.
	sSeeded := &session{
		activeModel:        "anthropic/claude-sonnet-4-5",
		statsBaselineKnown: true,
		lastStatsTokens: &protocol.TokenBreakdown{
			Input:      protocol.Int64Ptr(10000),
			Output:     protocol.Int64Ptr(5000),
			CacheRead:  protocol.Int64Ptr(30000),
			CacheWrite: protocol.Int64Ptr(5000),
			Total:      protocol.Int64Ptr(50000),
		},
	}
	sSeeded.beginTurnStatsLocked("turn-resumed-1")
	_, tu := sSeeded.applySessionStatsLocked(
		piStatsRequest{turnID: "turn-resumed-1", kind: piStatsAgentEnd},
		makeStats(11000, 5500, 32000, 5500, 54000),
	)
	if tu == nil || *tu.Tokens.Input != 1000 || *tu.Tokens.Output != 500 || *tu.Tokens.CacheRead != 2000 || *tu.Tokens.CacheWrite != 500 || *tu.Tokens.Total != 4000 {
		t.Fatalf("seeded resumed turn delta mismatch: %+v", tu)
	}

	// Case B: Resumed session where init seed failed (statsBaselineKnown == false).
	sUnseeded := &session{
		activeModel:        "anthropic/claude-sonnet-4-5",
		statsBaselineKnown: false,
	}
	sUnseeded.beginTurnStatsLocked("turn-unseeded-1")
	// A mid-turn toolUse refresh must NOT establish statsBaselineKnown.
	_, tuMid := sUnseeded.applySessionStatsLocked(
		piStatsRequest{turnID: "turn-unseeded-1", kind: piStatsToolUse},
		makeStats(49000, 9000, 39000, 5000, 102000),
	)
	if tuMid != nil || sUnseeded.statsBaselineKnown {
		t.Fatalf("mid-turn toolUse refresh must not emit delta or establish baseline: tu=%+v known=%v", tuMid, sUnseeded.statsBaselineKnown)
	}
	_, tu1 := sUnseeded.applySessionStatsLocked(
		piStatsRequest{turnID: "turn-unseeded-1", kind: piStatsAgentEnd},
		makeStats(50000, 10000, 40000, 5000, 105000),
	)
	if tu1 != nil {
		t.Fatalf("unseeded resumed turn must not attribute entire history, got %+v", tu1)
	}
	// Turn 2 now has the exact baseline from turn 1's settled agent_end stats response.
	sUnseeded.beginTurnStatsLocked("turn-unseeded-2")
	_, tu2 := sUnseeded.applySessionStatsLocked(
		piStatsRequest{turnID: "turn-unseeded-2", kind: piStatsAgentEnd},
		makeStats(51000, 10400, 43000, 5000, 109400),
	)
	if tu2 == nil || *tu2.Tokens.Input != 1000 || *tu2.Tokens.Output != 400 || *tu2.Tokens.CacheRead != 3000 || *tu2.Tokens.Total != 4400 {
		t.Fatalf("turn 2 delta after unseeded turn 1 mismatch: %+v", tu2)
	}
}

// TestPiStatsLateResponseAfterNextTurnStartsDiscarded verifies that once Turn 2 starts
// before Turn 1's final get_session_stats returns, Turn 1's late session-cumulative snapshot
// is discarded (neither polluting Turn 1 nor seeding Turn 2's baseline), Turn 2 omits fallback
// usage while restoring a clean baseline, and Turn 3 receives only its own delta.
func TestPiStatsLateResponseAfterNextTurnStartsDiscarded(t *testing.T) {
	makeStats := func(in, out, tot int64) (raw struct {
		Usage  protocol.ContextUsage `json:"contextUsage"`
		Tokens *piRawUsage           `json:"tokens"`
	}) {
		raw.Usage = protocol.ContextUsage{Tokens: protocol.Int64Ptr(tot), Window: 200000}
		raw.Tokens = &piRawUsage{
			Input:  protocol.Int64Ptr(in),
			Output: protocol.Int64Ptr(out),
			Total:  protocol.Int64Ptr(tot),
		}
		return raw
	}

	s := &session{
		activeModel:        "anthropic/claude-sonnet-4-5",
		statsBaselineKnown: true,
	}

	// Turn 1 starts and Turn 2 begins before Turn 1's async get_session_stats returns.
	s.usageTurnID = "turn-1"
	s.beginTurnStatsLocked("turn-1")

	s.usageTurnID = "turn-2"
	s.beginTurnStatsLocked("turn-2")

	// Late contaminated response for turn-1 arrives carrying Turn 1 + Turn 2 (3,500 tokens):
	// must be discarded completely so it neither pollutes turn-1 nor seeds turn-2.
	ctx1, tu1 := s.applySessionStatsLocked(
		piStatsRequest{turnID: "turn-1", kind: piStatsAgentEnd},
		makeStats(2500, 1000, 3500),
	)
	if ctx1.Valid() || tu1 != nil {
		t.Fatalf("late turn-1 stats after turn-2 started must be discarded, got ctx=%+v tu=%+v", ctx1, tu1)
	}
	if s.statsBaselineKnown {
		t.Fatal("late invalidated turn-1 stats must not mark statsBaselineKnown")
	}

	// Turn 2's own clean post-turn snapshot (3,500) omits fallback TurnUsage (baseline unknown)
	// and restores statsBaselineKnown=true at 3,500 for Turn 3.
	_, tu2 := s.applySessionStatsLocked(
		piStatsRequest{turnID: "turn-2", kind: piStatsAgentEnd},
		makeStats(2500, 1000, 3500),
	)
	if tu2 != nil {
		t.Fatalf("turn-2 must omit fallback TurnUsage when start baseline was unknown, got %+v", tu2)
	}
	if !s.statsBaselineKnown {
		t.Fatal("turn-2 clean post-turn stats should restore statsBaselineKnown")
	}

	// Turn 3 starts with confirmed baseline 3,500 and receives exact delta 1,200.
	s.usageTurnID = "turn-3"
	s.beginTurnStatsLocked("turn-3")
	_, tu3 := s.applySessionStatsLocked(
		piStatsRequest{turnID: "turn-3", kind: piStatsAgentEnd},
		makeStats(3300, 1400, 4700),
	)
	if tu3 == nil || *tu3.Tokens.Input != 800 || *tu3.Tokens.Output != 400 || *tu3.Tokens.Total != 1200 {
		t.Fatalf("turn-3 expected exact delta 1200, got %+v", tu3)
	}
}

// TestPiStatsToolUseBacklogAndWaitBudgetExhausted exercises the real Prompt + consumeLoop +
// stdio JSON-RPC path against fake Pi for three concurrency/queue scenarios:
//  1. tooluse-backlog: two hung mid-turn toolUse stats queries are aborted/skipped on agent_end
//     so Turn 1 gets exact 1,500 and Turn 2 gets exact 2,000 without cross-turn leakage;
//  2. late-final-after-turn2: when Prompt's wait budget exhausts before Turn 1's final stats
//     returns, Turn 2 proceeds promptly, Turn 1's late contaminated snapshot (3,500) is dropped,
//     Turn 2 omits fallback usage while re-establishing baseline (3,500), and Turn 3 gets 1,200;
//  3. late-final-with-msg-usage: same delayed stats past wait budget, while independent per-call
//     message_end usage continues reporting Turn 1=1,500 and Turn 2=2,000 accurately.
func TestPiStatsToolUseBacklogAndWaitBudgetExhausted(t *testing.T) {
	runScenario := func(t *testing.T, mode string, waitOverride time.Duration, turns []struct {
		id   string
		text string
	}) map[string][]*protocol.TurnUsage {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		ad := fakePiAdapter(t)
		rawSess, err := ad.Start(ctx, harness.StartOptions{
			CWD:            t.TempDir(),
			PermissionMode: protocol.PermAsk,
			ExtraEnv:       []string{"GO_WANT_FAKE_PI=1", "FAKE_PI_STATS_MODE=" + mode},
		})
		if err != nil {
			t.Fatalf("Start(%s): %v", mode, err)
		}
		defer rawSess.Close()

		ps := rawSess.(*session)
		if waitOverride > 0 {
			ps.mu.Lock()
			ps.statsWaitTimeoutOverride = waitOverride
			ps.mu.Unlock()
		}

		for {
			select {
			case ev := <-rawSess.Events():
				if ev.Kind == harness.EventSessionReady {
					goto ready
				}
			case <-ctx.Done():
				t.Fatal("timed out waiting for EventSessionReady")
			}
		}
	ready:
		got := make(map[string][]*protocol.TurnUsage)
		collectUntilDone := func(turnID string) {
			for {
				select {
				case ev := <-rawSess.Events():
					if ev.Kind == harness.EventTurnUsage && ev.TurnUsage != nil {
						got[ev.UsageTurnID] = append(got[ev.UsageTurnID], ev.TurnUsage)
					}
					if ev.Kind == harness.EventTurnCompleted {
						return
					}
				case <-ctx.Done():
					t.Fatalf("timed out waiting for turn %s completion", turnID)
				}
			}
		}

		for _, tr := range turns {
			if err := rawSess.Prompt(ctx, harness.PromptInput{
				TurnID: tr.id,
				Text:   tr.text,
			}); err != nil {
				t.Fatalf("Prompt(%s): %v", tr.id, err)
			}
			collectUntilDone(tr.id)
		}

		// Wait for any final pending stats of the last turn and drain queued events.
		ps.mu.Lock()
		waitCh := ps.pendingFinalStats
		ps.mu.Unlock()
		if waitCh != nil {
			select {
			case <-waitCh:
			case <-ctx.Done():
				t.Fatal("timed out waiting for final stats settle")
			}
		}
		drain := time.NewTimer(80 * time.Millisecond)
		defer drain.Stop()
		for {
			select {
			case ev := <-rawSess.Events():
				if ev.Kind == harness.EventTurnUsage && ev.TurnUsage != nil {
					got[ev.UsageTurnID] = append(got[ev.UsageTurnID], ev.TurnUsage)
				}
			case <-drain.C:
				return got
			}
		}
	}

	t.Run("tooluse-backlog", func(t *testing.T) {
		got := runScenario(t, "tooluse-backlog", 0, []struct{ id, text string }{
			{id: "t-1", text: "backlog-turn1"},
			{id: "t-2", text: "backlog-turn2"},
		})
		if len(got["t-1"]) == 0 {
			t.Fatalf("expected t-1 TurnUsage, got %+v", got)
		}
		t1 := got["t-1"][len(got["t-1"])-1]
		if t1.Tokens.Total == nil || *t1.Tokens.Total != 1500 || *t1.Tokens.Input != 1000 || *t1.Tokens.Output != 500 {
			t.Fatalf("t-1 expected exact 1500 (not contaminated with t-2), got %+v", t1.Tokens)
		}
		if len(got["t-2"]) == 0 {
			t.Fatalf("expected t-2 TurnUsage, got %+v", got)
		}
		t2 := got["t-2"][len(got["t-2"])-1]
		if t2.Tokens.Total == nil || *t2.Tokens.Total != 2000 || *t2.Tokens.Input != 1500 || *t2.Tokens.Output != 500 {
			t.Fatalf("t-2 expected exact 2000, got %+v", t2.Tokens)
		}
	})

	t.Run("late-final-after-turn2", func(t *testing.T) {
		got := runScenario(t, "late-final-after-turn2", 80*time.Millisecond, []struct{ id, text string }{
			{id: "t-1", text: "live-turn-1500"},
			{id: "t-2", text: "live-turn-2000"},
			{id: "t-3", text: "live-turn-1200"},
		})
		if len(got["t-1"]) != 0 {
			t.Fatalf("t-1 late contaminated stats must be omitted, got %+v", got["t-1"])
		}
		if len(got["t-2"]) != 0 {
			t.Fatalf("t-2 must omit fallback TurnUsage when t-1 boundary was lost, got %+v", got["t-2"])
		}
		if len(got["t-3"]) == 0 {
			t.Fatalf("expected t-3 TurnUsage after t-2 restored baseline, got %+v", got)
		}
		t3 := got["t-3"][len(got["t-3"])-1]
		if t3.Tokens.Total == nil || *t3.Tokens.Total != 1200 || *t3.Tokens.Input != 800 || *t3.Tokens.Output != 400 {
			t.Fatalf("t-3 expected exact delta 1200, got %+v", t3.Tokens)
		}
	})

	t.Run("late-final-with-msg-usage", func(t *testing.T) {
		got := runScenario(t, "late-final-with-msg-usage", 80*time.Millisecond, []struct{ id, text string }{
			{id: "t-1", text: "msg-turn-1500"},
			{id: "t-2", text: "msg-turn-2000"},
		})
		if len(got["t-1"]) == 0 {
			t.Fatalf("expected t-1 per-call message_end TurnUsage, got %+v", got)
		}
		t1 := got["t-1"][len(got["t-1"])-1]
		if t1.Calls != 1 || t1.Tokens.Total == nil || *t1.Tokens.Total != 1500 {
			t.Fatalf("t-1 per-call TurnUsage mismatch: %+v", t1)
		}
		if len(got["t-2"]) == 0 {
			t.Fatalf("expected t-2 per-call message_end TurnUsage, got %+v", got)
		}
		t2 := got["t-2"][len(got["t-2"])-1]
		if t2.Calls != 1 || t2.Tokens.Total == nil || *t2.Tokens.Total != 2000 {
			t.Fatalf("t-2 per-call TurnUsage mismatch: %+v", t2)
		}
	})
}

// TestPiMissingOrTimedOutFinalStatsInvalidatesBaseline exercises the full Prompt + RPC path
// against the fake Pi subprocess for both failure modes:
//   - missing-tokens: Turn 1's final get_session_stats returns contextUsage without tokens;
//   - timeout-first: Turn 1's final get_session_stats times out.
//
// In both cases Turn 2 must NOT subtract an older pre-Turn-1 baseline (must omit fallback TurnUsage
// while re-establishing a trusted baseline from Turn 2's snapshot), and Turn 3 must report only its
// own 1,200-token delta.
func TestPiMissingOrTimedOutFinalStatsInvalidatesBaseline(t *testing.T) {
	for _, mode := range []string{"missing-tokens", "timeout-first"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			ad := fakePiAdapter(t)
			rawSess, err := ad.Start(ctx, harness.StartOptions{
				CWD:            t.TempDir(),
				PermissionMode: protocol.PermAsk,
				ExtraEnv:       []string{"GO_WANT_FAKE_PI=1", "FAKE_PI_STATS_MODE=" + mode},
			})
			if err != nil {
				t.Fatalf("Start: %v", err)
			}
			defer rawSess.Close()

			ps := rawSess.(*session)
			if mode == "timeout-first" {
				ps.mu.Lock()
				ps.statsTimeoutOverride = 120 * time.Millisecond
				ps.mu.Unlock()
			}

			waitReady := func() {
				for {
					select {
					case ev := <-rawSess.Events():
						if ev.Kind == harness.EventSessionReady {
							return
						}
					case <-ctx.Done():
						t.Fatal("timed out waiting for EventSessionReady")
					}
				}
			}
			waitReady()

			runTurn := func(turnID string, expectCtx, expectTurn bool) (ctxEvs []protocol.ContextUsage, turnEvs []*protocol.TurnUsage) {
				if err := rawSess.Prompt(ctx, harness.PromptInput{
					TurnID: turnID,
					Text:   "usage-basic",
				}); err != nil {
					t.Fatalf("Prompt(%s): %v", turnID, err)
				}
				sawDone := false
				for !sawDone {
					select {
					case ev := <-rawSess.Events():
						switch ev.Kind {
						case harness.EventContextUsage:
							if ev.UsageTurnID == turnID {
								ctxEvs = append(ctxEvs, ev.Usage)
							}
						case harness.EventTurnUsage:
							if ev.UsageTurnID == turnID && ev.TurnUsage != nil {
								turnEvs = append(turnEvs, ev.TurnUsage)
							}
						case harness.EventTurnCompleted:
							sawDone = true
						}
					case <-ctx.Done():
						t.Fatalf("timed out waiting for turn %s completion", turnID)
					}
				}
				// Wait for the asynchronous get_session_stats request of this turn to settle.
				ps.mu.Lock()
				waitCh := ps.pendingFinalStats
				ps.mu.Unlock()
				if waitCh != nil {
					select {
					case <-waitCh:
					case <-ctx.Done():
						t.Fatalf("timed out waiting for %s stats settle", turnID)
					}
				}
				// Drain any events queued by usageLoop right before/after closing pendingFinalStats.
				drainDeadline := time.NewTimer(50 * time.Millisecond)
				defer drainDeadline.Stop()
				for {
					select {
					case ev := <-rawSess.Events():
						switch ev.Kind {
						case harness.EventContextUsage:
							if ev.UsageTurnID == turnID {
								ctxEvs = append(ctxEvs, ev.Usage)
							}
						case harness.EventTurnUsage:
							if ev.UsageTurnID == turnID && ev.TurnUsage != nil {
								turnEvs = append(turnEvs, ev.TurnUsage)
							}
						}
					case <-drainDeadline.C:
						if expectCtx && len(ctxEvs) == 0 {
							t.Fatalf("turn %s: expected ContextUsage event, got none", turnID)
						}
						if expectTurn && len(turnEvs) == 0 {
							t.Fatalf("turn %s: expected TurnUsage event, got none", turnID)
						}
						return ctxEvs, turnEvs
					}
				}
			}

			// Turn 1: final stats missing tokens or timed out -> must NOT emit TurnUsage.
			_, tu1 := runTurn("t-1", mode == "missing-tokens", false)
			if len(tu1) != 0 {
				t.Fatalf("turn 1 should not emit TurnUsage, got %+v", tu1)
			}

			// Turn 2: cumulative stats returns 3,500 -> because Turn 1's end baseline is unknown,
			// Turn 2 MUST omit fallback TurnUsage instead of attributing 3,500 to Turn 2.
			ctx2, tu2 := runTurn("t-2", true, false)
			if len(ctx2) == 0 {
				t.Fatal("turn 2 expected ContextUsage")
			}
			if len(tu2) != 0 {
				t.Fatalf("turn 2 must omit fallback TurnUsage across missing boundary, got %+v", tu2)
			}

			// Turn 3: cumulative stats returns 4,700 -> baseline was restored at 3,500 by Turn 2,
			// so Turn 3 receives ONLY its 1,200-token delta (input=800, output=400).
			_, tu3 := runTurn("t-3", true, true)
			last := tu3[len(tu3)-1]
			if last.Tokens.Total == nil || *last.Tokens.Total != 1200 ||
				last.Tokens.Input == nil || *last.Tokens.Input != 800 ||
				last.Tokens.Output == nil || *last.Tokens.Output != 400 {
				t.Fatalf("turn 3 expected exact delta 1200 (800 in + 400 out), got %+v", last.Tokens)
			}
		})
	}
}

// TestPiModelSwitchClearsStaleCacheAndPersistsCleanly verifies the full Pi Prompt + set_model +
// SQLite persistence + store reopen lifecycle:
//   - Model A hits cache (1000) -> event, snapshot, and reopened DB record CacheTokens=1000;
//   - Same-model basic refresh on Model A preserves CacheTokens=1000;
//   - Switch to Model B via set_model: first basic stats AND non-cached message_end MUST NOT carry
//     Model A's LastCall, CacheTokens, or CacheTouchedAt in events, snapshot, or reopened DB;
//   - Once Model B hits cache (600), Model B's own cache touch is persisted and preserved on refresh.
func TestPiModelSwitchClearsStaleCacheAndPersistsCleanly(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	dbPath := filepath.Join(t.TempDir(), "shoal.db")
	st, err := storage.Open(dbPath)
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer st.Close()

	ws, err := st.AddWorkspace("repo", t.TempDir(), "")
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	const modelA = "magpie/nas/codex/gpt-6.2-sol"
	const modelB = "magpie/nas/zhipu/glm-5.4"
	sessRow, err := st.CreateSession(protocol.SessionCreateParams{
		WorkspaceID:    ws.ID,
		Provider:       protocol.ProviderPi,
		Model:          modelA,
		PermissionMode: protocol.PermAsk,
		Title:          "Pi model switch cache",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	ad := fakePiAdapter(t)
	rawSess, err := ad.Start(ctx, harness.StartOptions{
		CWD:            ws.RootPath,
		Model:          modelA,
		PermissionMode: protocol.PermAsk,
		ExtraEnv:       []string{"GO_WANT_FAKE_PI=1"},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer rawSess.Close()
	ps := rawSess.(*session)

	for {
		ev := <-rawSess.Events()
		if ev.Kind == harness.EventSessionReady {
			break
		}
	}

	reopenUsage := func() protocol.ContextUsage {
		reopened, err := storage.Open(dbPath)
		if err != nil {
			t.Fatalf("reopen storage: %v", err)
		}
		defer reopened.Close()
		snap, err := reopened.GetSessionSnapshotWithParams(protocol.SessionGetParams{SessionID: sessRow.ID})
		if err != nil {
			t.Fatalf("reopened GetSessionSnapshot: %v", err)
		}
		return snap.Session.Usage
	}

	runTurn := func(model, promptText string) (lastCtx protocol.ContextUsage, snapUsage protocol.ContextUsage) {
		started, _, _, _, err := st.StartUserTurn("cli-pi", protocol.TurnStartParams{
			SessionID:      sessRow.ID,
			Provider:       protocol.ProviderPi,
			Model:          model,
			PermissionMode: protocol.PermAsk,
			Input:          protocol.TurnInput{Text: promptText},
		})
		if err != nil {
			t.Fatalf("StartUserTurn(%s, %s): %v", model, promptText, err)
		}
		turnID := started.Turn.ID
		if err := rawSess.Prompt(ctx, harness.PromptInput{
			TurnID: turnID,
			Model:  model,
			Text:   promptText,
		}); err != nil {
			t.Fatalf("Prompt(%s, %s): %v", model, promptText, err)
		}

		var sawDone, sawCtx bool
		applyEv := func(ev harness.Event) {
			switch ev.Kind {
			case harness.EventContextUsage:
				if ev.UsageTurnID == turnID {
					lastCtx = ev.Usage
					sawCtx = true
					if _, err := st.RecordContextUsage(sessRow.ID, turnID, model, ev.Usage); err != nil {
						t.Fatalf("RecordContextUsage(%s): %v", promptText, err)
					}
				}
			case harness.EventTurnCompleted:
				sawDone = true
			}
		}
		for !sawDone {
			select {
			case ev := <-rawSess.Events():
				applyEv(ev)
			case <-ctx.Done():
				t.Fatalf("timed out waiting for %s completion", promptText)
			}
		}
		ps.mu.Lock()
		waitCh := ps.pendingFinalStats
		ps.mu.Unlock()
		if waitCh != nil {
			select {
			case <-waitCh:
			case <-ctx.Done():
				t.Fatalf("timed out waiting for %s stats settle", promptText)
			}
		}
		deadline := time.NewTimer(60 * time.Millisecond)
		defer deadline.Stop()
		for !sawCtx {
			select {
			case ev := <-rawSess.Events():
				applyEv(ev)
			case <-deadline.C:
				t.Fatalf("expected EventContextUsage for %s", promptText)
			}
		}
		if _, err := st.FinishTurnTx(sessRow.ID, turnID, protocol.TurnCompleted, "", protocol.EventTurnFinished); err != nil {
			t.Fatalf("FinishTurnTx: %v", err)
		}
		snap, err := st.GetSessionSnapshotWithParams(protocol.SessionGetParams{SessionID: sessRow.ID})
		if err != nil {
			t.Fatalf("GetSessionSnapshot: %v", err)
		}
		return lastCtx, snap.Session.Usage
	}

	// 1. Model A hits cache (1000).
	ev1, snap1 := runTurn(modelA, "usage-cache-hit")
	re1 := reopenUsage()
	for name, u := range map[string]protocol.ContextUsage{"event": ev1, "snapshot": snap1, "reopened": re1} {
		if u.CacheTokens == nil || *u.CacheTokens != 1000 || u.CacheTouchedAt == nil || u.LastCall == nil {
			t.Fatalf("Model A cache hit (%s): want CacheTokens=1000 + CacheTouchedAt + LastCall, got %+v", name, u)
		}
	}

	// 2. Same-model refresh on Model A with basic contextUsage only -> preserves Model A's cache touch.
	ev2, snap2 := runTurn(modelA, "usage-basic")
	re2 := reopenUsage()
	for name, u := range map[string]protocol.ContextUsage{"event": ev2, "snapshot": snap2, "reopened": re2} {
		if u.CacheTokens == nil || *u.CacheTokens != 1000 || u.CacheTouchedAt == nil {
			t.Fatalf("Model A same-model refresh (%s): must preserve CacheTokens=1000, got %+v", name, u)
		}
	}

	// 3. Switch to Model B via set_model; first stats has basic window data ONLY -> NO stale LastCall or cache touch!
	ev3, snap3 := runTurn(modelB, "usage-basic")
	re3 := reopenUsage()
	for name, u := range map[string]protocol.ContextUsage{"event": ev3, "snapshot": snap3, "reopened": re3} {
		if u.LastCall != nil || u.CacheTokens != nil || u.CacheTouchedAt != nil {
			t.Fatalf("Model B first basic stats (%s) leaked Model A state: %+v", name, u)
		}
	}

	// 4. Model B call with NO cache read/write -> has Model B LastCall, still NO cache touch!
	ev4, snap4 := runTurn(modelB, "usage-no-cache")
	re4 := reopenUsage()
	for name, u := range map[string]protocol.ContextUsage{"event": ev4, "snapshot": snap4, "reopened": re4} {
		if u.LastCall == nil || u.LastCall.Input == nil || *u.LastCall.Input != 500 {
			t.Fatalf("Model B non-cached call (%s) missing LastCall: %+v", name, u)
		}
		if u.CacheTokens != nil || u.CacheTouchedAt != nil {
			t.Fatalf("Model B non-cached call (%s) must not write stale cache touch: %+v", name, u)
		}
	}

	// 5. Model B hits cache (600) -> writes Model B's own cache touch.
	ev5, snap5 := runTurn(modelB, "usage-cache-hit-b")
	re5 := reopenUsage()
	for name, u := range map[string]protocol.ContextUsage{"event": ev5, "snapshot": snap5, "reopened": re5} {
		if u.CacheTokens == nil || *u.CacheTokens != 600 || u.CacheTouchedAt == nil {
			t.Fatalf("Model B cache hit (%s): want CacheTokens=600 + CacheTouchedAt, got %+v", name, u)
		}
	}

	// 6. Same-model refresh on Model B preserves Model B's 600 cache touch.
	ev6, snap6 := runTurn(modelB, "usage-basic")
	re6 := reopenUsage()
	for name, u := range map[string]protocol.ContextUsage{"event": ev6, "snapshot": snap6, "reopened": re6} {
		if u.CacheTokens == nil || *u.CacheTokens != 600 || u.CacheTouchedAt == nil {
			t.Fatalf("Model B same-model refresh (%s): must preserve CacheTokens=600, got %+v", name, u)
		}
	}
}
