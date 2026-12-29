package engine

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

func TestEngineUsageBreakdownAndDefinitionsEstimate(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, ".agents", "skills", "review")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: review\ndescription: Code review checklist for security and correctness\n---\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".mcp.json"), []byte(`{"mcpServers":{"github":{},"docs":{},"disabled_one":{"disabled":true}}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	ad := &scriptedAdapter{
		provider: protocol.ProviderClaude,
		run: func(_ context.Context, fs *scriptedSession, _ harness.PromptInput) {
			fs.emit(harness.Event{
				Kind: harness.EventContextUsage,
				Usage: protocol.ContextUsage{
					Tokens: protocol.Int64Ptr(128450),
					Window: 200000,
					LastCall: &protocol.TokenBreakdown{
						Input:      protocol.Int64Ptr(12400),
						CacheRead:  protocol.Int64Ptr(108200),
						CacheWrite: protocol.Int64Ptr(5120),
						Output:     protocol.Int64Ptr(2180),
						Reasoning:  protocol.Int64Ptr(550),
						Total:      protocol.Int64Ptr(128450),
					},
				},
			})
			fs.emit(harness.Event{
				Kind: harness.EventTurnUsage,
				TurnUsage: &protocol.TurnUsage{
					Calls: 3,
					Tokens: protocol.TokenBreakdown{
						Input:      protocol.Int64Ptr(1420),
						CacheRead:  protocol.Int64Ptr(8960),
						CacheWrite: protocol.Int64Ptr(540),
						Output:     protocol.Int64Ptr(1100),
						Reasoning:  protocol.Int64Ptr(320),
						Total:      protocol.Int64Ptr(12340),
					},
				},
			})
			fs.emit(harness.Event{Kind: harness.EventMessageCompleted, ItemID: "m1", Text: "Done."})
			fs.emit(harness.Event{Kind: harness.EventTurnCompleted})
		},
	}

	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	hello := eng.Hello()
	if !slices.Contains(hello.Features, protocol.FeatureUsageBreakdown) {
		t.Fatalf("expected FeatureUsageBreakdown in Hello.Features: %v", hello.Features)
	}

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "Repo", RootPath: root})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderClaude,
		Model:       "claude-sonnet-4-5",
		Title:       "Usage test",
	})
	if err != nil {
		t.Fatal(err)
	}

	res, err := eng.StartTurn(context.Background(), "cli-1", protocol.TurnStartParams{
		SessionID: sess.ID,
		Input:     protocol.TurnInput{Text: "check usage"},
	})
	if err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID, Tail: true})
		if err == nil && snap.Session.ActiveTurnID == "" && len(snap.Turns) == 1 {
			if snap.Session.Usage.LastCall == nil || *snap.Session.Usage.LastCall.CacheRead != 108200 {
				t.Fatalf("missing last_call breakdown: %+v", snap.Session.Usage)
			}
			if snap.Session.Usage.CacheTokens == nil || *snap.Session.Usage.CacheTokens != 113320 || snap.Session.Usage.CacheTouchedAt == nil {
				t.Fatalf("expected derived cache_tokens=113320 and cache_touched_at, got %+v", snap.Session.Usage)
			}
			if snap.Session.Usage.Definitions == nil || snap.Session.Usage.Definitions.SkillCount != 1 || snap.Session.Usage.Definitions.MCPServerCount != 2 || snap.Session.Usage.Definitions.EstimatedTokens <= 0 {
				t.Fatalf("unexpected definitions estimate: %+v", snap.Session.Usage.Definitions)
			}
			if snap.Turns[0].ID != res.Turn.ID || snap.Turns[0].Usage == nil || snap.Turns[0].Usage.Calls != 3 || *snap.Turns[0].Usage.Tokens.Total != 12340 {
				t.Fatalf("unexpected persisted turn usage: %+v", snap.Turns[0].Usage)
			}
			if len(snap.Turns[0].Usage.Models) != 1 || snap.Turns[0].Usage.Models[0].Model != "claude-sonnet-4-5" {
				t.Fatalf("expected fallback primary model populated, got %+v", snap.Turns[0].Usage.Models)
			}
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("timed out waiting for turn completion with usage")
}

func TestEstimateSessionDefinitionsOmitsEmptyWorkspace(t *testing.T) {
	if got := estimateSessionDefinitions(t.TempDir(), protocol.ProviderClaude); got != nil {
		t.Fatalf("expected nil definitions estimate for empty workspace, got %+v", got)
	}
}
