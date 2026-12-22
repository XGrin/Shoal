package engine

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

func runGitBench(b *testing.B, dir string, args ...string) {
	b.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"LC_ALL=C",
		"GIT_AUTHOR_NAME=Shoal Bench",
		"GIT_AUTHOR_EMAIL=bench@shoal.local",
		"GIT_COMMITTER_NAME=Shoal Bench",
		"GIT_COMMITTER_EMAIL=bench@shoal.local",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		b.Fatalf("git -C %s %v: %v\n%s", dir, args, err, out)
	}
}

func initBenchRepo(b *testing.B) string {
	b.Helper()
	dir := b.TempDir()
	runGitBench(b, dir, "init", "-b", "main")
	runGitBench(b, dir, "config", "core.autocrlf", "false")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		b.Fatal(err)
	}
	runGitBench(b, dir, "add", "README.md")
	runGitBench(b, dir, "commit", "-m", "initial")
	return dir
}

// BenchmarkWorktreeCleanupSweep20SharedRepo measures a cleanup sweep across 20
// managed worktrees sharing a single repository (each with a new commit so
// isWorktreeMergedIntoDefault evaluates defaultBranchRef and merge-base), alongside
// 50 unrelated sessions in SQLite.
func BenchmarkWorktreeCleanupSweep20SharedRepo(b *testing.B) {
	const (
		numWorktrees         = 20
		numUnrelatedSessions = 50
	)
	repo := initBenchRepo(b)
	eng, err := Open(Config{
		DataDir:                 b.TempDir(),
		Adapters:                []harness.Adapter{&fakeAdapter{provider: protocol.ProviderPi}},
		WorktreeCleanupInterval: time.Hour,
	})
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	if _, err := eng.SetWorktreeCleanupSettings(protocol.WorktreeCleanupSettings{
		DeleteOnSessionDelete: true,
		DeleteMerged:          true,
		DeleteInactive:        false,
		InactiveDays:          14,
		KeepDirtyWorktrees:    true,
	}); err != nil {
		b.Fatalf("SetWorktreeCleanupSettings: %v", err)
	}

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "BenchRepo", RootPath: repo})
	if err != nil {
		b.Fatalf("AddWorkspace: %v", err)
	}

	for i := range numUnrelatedSessions {
		if _, err := eng.CreateSession(protocol.SessionCreateParams{
			WorkspaceID: ws.ID,
			Provider:    protocol.ProviderPi,
			Title:       fmt.Sprintf("unrelated-%d", i),
		}); err != nil {
			b.Fatalf("CreateSession unrelated %d: %v", i, err)
		}
	}

	for i := range numWorktrees {
		sess, err := eng.CreateSession(protocol.SessionCreateParams{
			WorkspaceID: ws.ID,
			Provider:    protocol.ProviderPi,
			Title:       fmt.Sprintf("wt-%d", i),
			NewWorktree: true,
		})
		if err != nil {
			b.Fatalf("CreateSession worktree %d: %v", i, err)
		}
		file := filepath.Join(sess.CWD, fmt.Sprintf("change-%d.txt", i))
		if err := os.WriteFile(file, []byte("unmerged\n"), 0o644); err != nil {
			b.Fatal(err)
		}
		runGitBench(b, sess.CWD, "add", ".")
		runGitBench(b, sess.CWD, "commit", "-m", fmt.Sprintf("commit-%d", i))
	}

	ctx := context.Background()
	b.ResetTimer()
	for range b.N {
		if _, err := eng.runWorktreeCleanupAt(ctx, time.Now(), true); err != nil {
			b.Fatalf("runWorktreeCleanupAt: %v", err)
		}
	}
}

// BenchmarkUnrelatedWorktreeEnsureReadyDuringSweep measures the latency of
// ensureManagedWorktreeReady on an unrelated worktree while a cleanup sweep is
// actively holding the lock for another worktree.
func BenchmarkUnrelatedWorktreeEnsureReadyDuringSweep(b *testing.B) {
	repo := initBenchRepo(b)
	eng, err := Open(Config{
		DataDir:                 b.TempDir(),
		Adapters:                []harness.Adapter{&fakeAdapter{provider: protocol.ProviderPi}},
		WorktreeCleanupInterval: time.Hour,
	})
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "BenchRepo", RootPath: repo})
	if err != nil {
		b.Fatalf("AddWorkspace: %v", err)
	}
	sessA, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderPi,
		Title:       "wt-a",
		NewWorktree: true,
	})
	if err != nil {
		b.Fatalf("CreateSession A: %v", err)
	}
	sessB, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderPi,
		Title:       "wt-b",
		NewWorktree: true,
	})
	if err != nil {
		b.Fatalf("CreateSession B: %v", err)
	}

	// Simulate an active sweep holding worktree A's path lock.
	unlockA := eng.worktreeLocks.lockPath(sessA.CWD)
	defer unlockA()

	ctx := context.Background()
	b.ResetTimer()
	for range b.N {
		unlockB := eng.worktreeLocks.lockPath(sessB.CWD)
		unlockB()
		if err := eng.ensureManagedWorktreeReady(ctx, repo, sessB); err != nil {
			b.Fatalf("ensureManagedWorktreeReady: %v", err)
		}
	}
}
