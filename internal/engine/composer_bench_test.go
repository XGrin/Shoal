package engine

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/XGrin/Shoal/internal/protocol"
)

func initBenchGitRepo(tb testing.TB, distCount, targetCount, srcCount int) (*Engine, protocol.Workspace) {
	tb.Helper()
	root := tb.TempDir()

	writeFile := func(rel, content string) {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			tb.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			tb.Fatal(err)
		}
	}

	writeFile(".gitignore", "dist/\ntarget/\n")
	for i := range distCount {
		writeFile(fmt.Sprintf("dist/pkg_%02d/chunk_%05d.js", i%50, i), "x")
	}
	for i := range targetCount {
		writeFile(fmt.Sprintf("target/obj_%02d/artifact_%05d.o", i%50, i), "x")
	}
	for i := range srcCount {
		writeFile(fmt.Sprintf("src/pkg_%02d/file_%05d.go", i%50, i), "package p\n")
	}
	writeFile("zzz_app/needle_main.go", "package main\n")

	runGit := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		cmd.Env = append(os.Environ(),
			"LC_ALL=C",
			"GIT_AUTHOR_NAME=bench",
			"GIT_AUTHOR_EMAIL=bench@example.com",
			"GIT_COMMITTER_NAME=bench",
			"GIT_COMMITTER_EMAIL=bench@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			tb.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-q")
	runGit("add", ".gitignore", "src", "zzz_app")
	runGit("commit", "-q", "-m", "init")

	eng, err := Open(Config{DataDir: tb.TempDir()})
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = eng.Close() })

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "bench", RootPath: root})
	if err != nil {
		tb.Fatal(err)
	}
	return eng, ws
}

func hasNeedle(items []protocol.Completion) bool {
	for _, it := range items {
		if it.Value == "zzz_app/needle_main.go" {
			return true
		}
	}
	return false
}

func BenchmarkCompleteAtScaling(b *testing.B) {
	scenarios := []struct {
		name        string
		distCount   int
		targetCount int
		srcCount    int
	}{
		{name: "5k_src_only", distCount: 0, targetCount: 0, srcCount: 5000},
		{name: "20k_with_ignored_dist_target", distCount: 10000, targetCount: 5000, srcCount: 5000},
		{name: "35k_with_ignored_dist_target", distCount: 15000, targetCount: 15000, srcCount: 5000},
	}

	for _, sc := range scenarios {
		b.Run(sc.name, func(b *testing.B) {
			eng, ws := initBenchGitRepo(b, sc.distCount, sc.targetCount, sc.srcCount)
			params := protocol.CompletionParams{
				WorkspaceID: ws.ID,
				Provider:    protocol.ProviderCodex,
				Trigger:     "@",
				Query:       "needle_main.go",
			}
			// Warm-up call so cached path is measured consistently alongside needle recall.
			warm, err := eng.Complete(context.Background(), params)
			if err != nil {
				b.Fatal(err)
			}
			found := 0.0
			if hasNeedle(warm) {
				found = 1.0
			}
			b.ResetTimer()
			for b.Loop() {
				items, err := eng.Complete(context.Background(), params)
				if err != nil {
					b.Fatal(err)
				}
				if hasNeedle(items) {
					found = 1.0
				}
			}
			b.ReportMetric(found, "found_needle")
		})
	}

	b.Run("PROGRESSIVE_TYPING_5_PAUSES", func(b *testing.B) {
		eng, ws := initBenchGitRepo(b, 10000, 5000, 5000)
		queries := []string{"n", "ne", "nee", "need", "needle_main.go"}
		found := 0.0
		b.ResetTimer()
		for b.Loop() {
			for _, q := range queries {
				items, err := eng.Complete(context.Background(), protocol.CompletionParams{
					WorkspaceID: ws.ID,
					Provider:    protocol.ProviderCodex,
					Trigger:     "@",
					Query:       q,
				})
				if err != nil {
					b.Fatal(err)
				}
				if q == "needle_main.go" && hasNeedle(items) {
					found = 1.0
				}
			}
		}
		b.ReportMetric(found, "found_needle")
	})
}

func TestCompleteAtScalingRegression(t *testing.T) {
	eng, ws := initBenchGitRepo(t, 15000, 15000, 5000)

	var scans atomic.Int64
	origBuild := eng.composerIndex.buildFn
	eng.composerIndex.buildFn = func(ctx context.Context, root string, maxEntries int) ([]composerIndexEntry, error) {
		scans.Add(1)
		return origBuild(ctx, root, maxEntries)
	}

	queries := []string{"n", "ne", "nee", "need", "needle_main.go"}
	var foundNeedle bool
	for _, q := range queries {
		items, err := eng.Complete(context.Background(), protocol.CompletionParams{
			WorkspaceID: ws.ID,
			Provider:    protocol.ProviderCodex,
			Trigger:     "@",
			Query:       q,
		})
		if err != nil {
			t.Fatalf("Complete(%q): %v", q, err)
		}
		if q == "needle_main.go" {
			foundNeedle = hasNeedle(items)
		}
	}
	// Fails if .gitignore filtering is removed (35k files exceed the old 30k walk cap before zzz_app/).
	if !foundNeedle {
		t.Fatal("expected zzz_app/needle_main.go in 35k repo with ignored dist/ and target/")
	}
	// Fails if index caching is removed (5 progressive queries would trigger 5 scans).
	if got := scans.Load(); got != 1 {
		t.Fatalf("5 progressive @ queries triggered %d underlying scans, want 1", got)
	}
}
