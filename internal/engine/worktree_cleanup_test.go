package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

func initCleanupTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"LC_ALL=C",
			"GIT_AUTHOR_NAME=Shoal Test",
			"GIT_AUTHOR_EMAIL=test@shoal.local",
			"GIT_COMMITTER_NAME=Shoal Test",
			"GIT_COMMITTER_EMAIL=test@shoal.local",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-b", "main")
	run("config", "core.autocrlf", "false")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("commit", "-m", "initial")
	return dir
}

func runGitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"LC_ALL=C",
		"GIT_AUTHOR_NAME=Shoal Test",
		"GIT_AUTHOR_EMAIL=test@shoal.local",
		"GIT_COMMITTER_NAME=Shoal Test",
		"GIT_COMMITTER_EMAIL=test@shoal.local",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git -C %s %v: %v\n%s", dir, args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func waitPathRemoved(t *testing.T, eng *Engine, path string) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Lstat(path); os.IsNotExist(err) {
			// The directory disappears before branch deletion. Once removal has
			// started, acquiring cleanupMu waits for the rest of this cleanup pass.
			eng.cleanupMu.Lock()
			eng.cleanupMu.Unlock()
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q to be removed", path)
}

func waitTurnIdle(t *testing.T, eng *Engine, sessID string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s, err := eng.Store().GetSession(sessID)
		if err == nil && s.ActiveTurnID == "" {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for turn in %s to finish", sessID)
}

func TestWorktreeCleanupSettingsPersistence(t *testing.T) {
	dataDir := t.TempDir()
	eng, err := Open(Config{DataDir: dataDir, WorktreeCleanupInterval: time.Hour})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	got, err := eng.WorktreeCleanupSettings()
	if err != nil {
		t.Fatalf("WorktreeCleanupSettings: %v", err)
	}
	if got != protocol.DefaultWorktreeCleanupSettings() {
		t.Fatalf("defaults = %+v, want %+v", got, protocol.DefaultWorktreeCleanupSettings())
	}

	saved, err := eng.SetWorktreeCleanupSettings(protocol.WorktreeCleanupSettings{
		DeleteOnSessionDelete: false,
		DeleteMerged:          true,
		DeleteInactive:        true,
		InactiveDays:          0, // should clamp to 1
		KeepDirtyWorktrees:    false,
	})
	if err != nil {
		t.Fatalf("SetWorktreeCleanupSettings: %v", err)
	}
	if saved.InactiveDays != 1 || saved.DeleteOnSessionDelete || saved.KeepDirtyWorktrees {
		t.Fatalf("unexpected saved settings: %+v", saved)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	eng2, err := Open(Config{DataDir: dataDir, WorktreeCleanupInterval: time.Hour})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer eng2.Close()
	reloaded, err := eng2.WorktreeCleanupSettings()
	if err != nil {
		t.Fatalf("reloaded WorktreeCleanupSettings: %v", err)
	}
	if reloaded != saved {
		t.Fatalf("reloaded = %+v, want %+v", reloaded, saved)
	}
}

func TestDeleteSessionWorktreeCleanup(t *testing.T) {
	repo := initCleanupTestRepo(t)
	eng, err := Open(Config{
		DataDir:                 t.TempDir(),
		Adapters:                []harness.Adapter{&fakeAdapter{provider: protocol.ProviderPi}},
		WorktreeCleanupInterval: time.Hour,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "Repo", RootPath: repo})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}

	// 1. Clean managed worktree is removed on DeleteSession (default DeleteOnSessionDelete=true).
	cleanSess, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderPi,
		NewWorktree: true,
	})
	if err != nil {
		t.Fatalf("CreateSession clean: %v", err)
	}
	cleanBranch := runGitIn(t, cleanSess.CWD, "symbolic-ref", "--short", "HEAD")
	if err := eng.DeleteSession(cleanSess.ID); err != nil {
		t.Fatalf("DeleteSession clean: %v", err)
	}
	waitPathRemoved(t, eng, cleanSess.CWD)
	if out := runGitIn(t, repo, "branch", "--list", cleanBranch); out != "" {
		t.Fatalf("expected clean Shoal branch %q removed, got %q", cleanBranch, out)
	}

	// 2. Dirty managed worktree is kept when KeepDirtyWorktrees=true.
	dirtySess, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderPi,
		NewWorktree: true,
	})
	if err != nil {
		t.Fatalf("CreateSession dirty: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dirtySess.CWD, "draft.txt"), []byte("uncommitted"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := eng.DeleteSession(dirtySess.ID); err != nil {
		t.Fatalf("DeleteSession dirty: %v", err)
	}
	// DeleteSession schedules the removal in the background; running that pass here makes
	// the "kept" assertions hold after it rather than after an arbitrary delay.
	eng.cleanupDeletedSessionCWDs([]string{dirtySess.CWD})
	if _, err := os.Stat(dirtySess.CWD); err != nil {
		t.Fatalf("expected dirty worktree kept while KeepDirtyWorktrees=true, stat err=%v", err)
	}

	// 3. Shared worktree is not deleted while another session still references it.
	shared1, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderPi,
		NewWorktree: true,
	})
	if err != nil {
		t.Fatalf("CreateSession shared1: %v", err)
	}
	shared2, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID:  ws.ID,
		Provider:     protocol.ProviderPi,
		WorktreePath: shared1.CWD,
	})
	if err != nil {
		t.Fatalf("CreateSession shared2: %v", err)
	}
	if err := eng.DeleteSession(shared1.ID); err != nil {
		t.Fatalf("DeleteSession shared1: %v", err)
	}
	eng.cleanupDeletedSessionCWDs([]string{shared1.CWD})
	if _, err := os.Stat(shared1.CWD); err != nil {
		t.Fatalf("expected shared worktree kept while shared2 exists, stat err=%v", err)
	}
	if err := eng.DeleteSession(shared2.ID); err != nil {
		t.Fatalf("DeleteSession shared2: %v", err)
	}
	waitPathRemoved(t, eng, shared1.CWD)

	// 4. External user-created worktree outside dataDir/worktrees is never deleted.
	extDir := filepath.Join(t.TempDir(), "user-wt")
	runGitIn(t, repo, "worktree", "add", "-b", "user-feature", extDir, "main")
	extSess, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID:  ws.ID,
		Provider:     protocol.ProviderPi,
		WorktreePath: extDir,
	})
	if err != nil {
		t.Fatalf("CreateSession external: %v", err)
	}
	if err := eng.DeleteSession(extSess.ID); err != nil {
		t.Fatalf("DeleteSession external: %v", err)
	}
	eng.cleanupDeletedSessionCWDs([]string{extDir})
	if _, err := os.Stat(extDir); err != nil {
		t.Fatalf("external user worktree must never be deleted, stat err=%v", err)
	}

	// 5. Scratch dirs: empty scratch dir removed on DeleteSession, non-empty preserved.
	emptyScratch, err := eng.CreateSession(protocol.SessionCreateParams{Provider: protocol.ProviderPi})
	if err != nil {
		t.Fatalf("CreateSession empty scratch: %v", err)
	}
	if err := eng.DeleteSession(emptyScratch.ID); err != nil {
		t.Fatalf("DeleteSession empty scratch: %v", err)
	}
	waitPathRemoved(t, eng, emptyScratch.CWD)

	nonEmptyScratch, err := eng.CreateSession(protocol.SessionCreateParams{Provider: protocol.ProviderPi})
	if err != nil {
		t.Fatalf("CreateSession non-empty scratch: %v", err)
	}
	if err := os.WriteFile(filepath.Join(nonEmptyScratch.CWD, "notes.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := eng.DeleteSession(nonEmptyScratch.ID); err != nil {
		t.Fatalf("DeleteSession non-empty scratch: %v", err)
	}
	eng.cleanupDeletedSessionCWDs([]string{nonEmptyScratch.CWD})
	if _, err := os.Stat(nonEmptyScratch.CWD); err != nil {
		t.Fatalf("non-empty scratch dir must be preserved, stat err=%v", err)
	}

	// 6. Turning KeepDirtyWorktrees off allows DeleteSession to remove dirty managed worktrees.
	cfg := protocol.DefaultWorktreeCleanupSettings()
	cfg.KeepDirtyWorktrees = false
	if _, err := eng.SetWorktreeCleanupSettings(cfg); err != nil {
		t.Fatalf("SetWorktreeCleanupSettings: %v", err)
	}
	dirtySess2, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderPi,
		NewWorktree: true,
	})
	if err != nil {
		t.Fatalf("CreateSession dirty2: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dirtySess2.CWD, "untracked.txt"), []byte("discard me"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := eng.DeleteSession(dirtySess2.ID); err != nil {
		t.Fatalf("DeleteSession dirty2: %v", err)
	}
	waitPathRemoved(t, eng, dirtySess2.CWD)
}

func TestRunWorktreeCleanupMergedInactiveLiveSessionAndResume(t *testing.T) {
	repo := initCleanupTestRepo(t)
	adapter := &fakeAdapter{provider: protocol.ProviderPi}
	eng, err := Open(Config{
		DataDir:                 t.TempDir(),
		Adapters:                []harness.Adapter{adapter},
		WorktreeCleanupInterval: time.Hour,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "Repo", RootPath: repo})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}

	// A. Fresh worktree (zero commits since creation) must NOT be deleted by DeleteMerged.
	freshSess, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderPi,
		NewWorktree: true,
	})
	if err != nil {
		t.Fatalf("CreateSession fresh: %v", err)
	}

	// B. Committed + merged worktree with a warm idle liveSession MUST still be deleted by DeleteMerged.
	mergedSess, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderPi,
		NewWorktree: true,
	})
	if err != nil {
		t.Fatalf("CreateSession merged: %v", err)
	}
	if _, err := eng.StartTurn(context.Background(), "test-client", protocol.TurnStartParams{
		SessionID: mergedSess.ID,
		Input:     protocol.TurnInput{Text: "warm up live session"},
	}); err != nil {
		t.Fatalf("StartTurn merged warm-up: %v", err)
	}
	waitTurnIdle(t, eng, mergedSess.ID)
	mergedBranch := runGitIn(t, mergedSess.CWD, "symbolic-ref", "--short", "HEAD")
	if err := os.WriteFile(filepath.Join(mergedSess.CWD, "feature.txt"), []byte("done\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitIn(t, mergedSess.CWD, "add", "feature.txt")
	runGitIn(t, mergedSess.CWD, "commit", "-m", "add feature")
	runGitIn(t, repo, "merge", "--no-ff", mergedBranch, "-m", "merge feature")

	// C. Inactive worktree with a warm idle liveSession MUST have its directory removed while
	// preserving its branch so resuming the session restores it seamlessly.
	inactiveSess, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderPi,
		NewWorktree: true,
	})
	if err != nil {
		t.Fatalf("CreateSession inactive: %v", err)
	}
	if _, err := eng.StartTurn(context.Background(), "test-client", protocol.TurnStartParams{
		SessionID: inactiveSess.ID,
		Input:     protocol.TurnInput{Text: "warm up inactive live session"},
	}); err != nil {
		t.Fatalf("StartTurn inactive warm-up: %v", err)
	}
	waitTurnIdle(t, eng, inactiveSess.ID)
	inactiveBranch := runGitIn(t, inactiveSess.CWD, "symbolic-ref", "--short", "HEAD")
	if err := os.WriteFile(filepath.Join(inactiveSess.CWD, "wip.txt"), []byte("saved commit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitIn(t, inactiveSess.CWD, "add", "wip.txt")
	runGitIn(t, inactiveSess.CWD, "commit", "-m", "wip commit")

	// First run at now: only mergedSess should be removed even though it had a warm idle liveSession.
	resNow, err := eng.runWorktreeCleanupAt(context.Background(), time.Now(), true)
	if err != nil {
		t.Fatalf("runWorktreeCleanupAt(now): %v", err)
	}
	if resNow.Removed != 1 {
		t.Fatalf("resNow = %+v, want Removed=1 (mergedSess only)", resNow)
	}
	if _, err := os.Stat(mergedSess.CWD); !os.IsNotExist(err) {
		t.Fatalf("expected merged worktree removed, stat err=%v", err)
	}
	if out := runGitIn(t, repo, "branch", "--list", mergedBranch); out != "" {
		t.Fatalf("expected merged branch %q removed, got %q", mergedBranch, out)
	}
	if _, err := os.Stat(freshSess.CWD); err != nil {
		t.Fatalf("fresh unmodified worktree must NOT be treated as merged, stat err=%v", err)
	}
	if _, err := os.Stat(inactiveSess.CWD); err != nil {
		t.Fatalf("recent inactiveSess must stay before InactiveDays elapse, stat err=%v", err)
	}

	// Simulate 10 days later (past default 8-day InactiveDays): inactiveSess worktree is removed,
	// its warm idle liveSession is closed, its branch is preserved, and resuming restores wip.txt!
	resLater, err := eng.runWorktreeCleanupAt(context.Background(), time.Now().Add(10*24*time.Hour), true)
	if err != nil {
		t.Fatalf("runWorktreeCleanupAt(+10d): %v", err)
	}
	if resLater.Removed != 2 {
		t.Fatalf("resLater = %+v, want Removed=2", resLater)
	}
	if _, err := os.Stat(inactiveSess.CWD); !os.IsNotExist(err) {
		t.Fatalf("expected inactive worktree removed, stat err=%v", err)
	}
	if out := runGitIn(t, repo, "branch", "--list", inactiveBranch); out == "" {
		t.Fatalf("expected inactive branch %q preserved after inactive cleanup", inactiveBranch)
	}

	if _, err := eng.StartTurn(context.Background(), "test-client", protocol.TurnStartParams{
		SessionID: inactiveSess.ID,
		Input:     protocol.TurnInput{Text: "continue work"},
	}); err != nil {
		t.Fatalf("StartTurn after inactive cleanup: %v", err)
	}
	waitTurnIdle(t, eng, inactiveSess.ID)
	data, err := os.ReadFile(filepath.Join(inactiveSess.CWD, "wip.txt"))
	if err != nil || string(data) != "saved commit\n" {
		t.Fatalf("expected restored worktree to contain preserved commit file, got data=%q err=%v", string(data), err)
	}
}

func TestWorktreeCleanupSafetyGuards(t *testing.T) {
	repo := initCleanupTestRepo(t)
	dataDir := t.TempDir()
	eng, err := Open(Config{
		DataDir:                 dataDir,
		Adapters:                []harness.Adapter{&fakeAdapter{provider: protocol.ProviderPi}},
		WorktreeCleanupInterval: time.Hour,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "Repo", RootPath: repo})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}

	// 1. Custom non-shoal branch switched inside a managed worktree must NOT be swept by DeleteMerged or DeleteInactive.
	customSess, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderPi,
		NewWorktree: true,
	})
	if err != nil {
		t.Fatalf("CreateSession custom: %v", err)
	}
	runGitIn(t, customSess.CWD, "switch", "-c", "feat/user-custom")

	// Advance main by one commit so customSess HEAD is strictly behind main.
	if err := os.WriteFile(filepath.Join(repo, "main-advance.txt"), []byte("advance\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitIn(t, repo, "add", "main-advance.txt")
	runGitIn(t, repo, "commit", "-m", "advance main")

	// 2. Dirty merged worktree must be kept even when KeepDirtyWorktrees=false.
	cfg := protocol.DefaultWorktreeCleanupSettings()
	cfg.KeepDirtyWorktrees = false
	if _, err := eng.SetWorktreeCleanupSettings(cfg); err != nil {
		t.Fatalf("SetWorktreeCleanupSettings: %v", err)
	}
	dirtyMergedSess, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderPi,
		NewWorktree: true,
	})
	if err != nil {
		t.Fatalf("CreateSession dirtyMerged: %v", err)
	}
	dmBranch := runGitIn(t, dirtyMergedSess.CWD, "symbolic-ref", "--short", "HEAD")
	if err := os.WriteFile(filepath.Join(dirtyMergedSess.CWD, "m.txt"), []byte("m\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitIn(t, dirtyMergedSess.CWD, "add", "m.txt")
	runGitIn(t, dirtyMergedSess.CWD, "commit", "-m", "m commit")
	runGitIn(t, repo, "merge", "--no-ff", dmBranch, "-m", "merge m")
	// Add uncommitted local change after merge.
	if err := os.WriteFile(filepath.Join(dirtyMergedSess.CWD, "local-edit.txt"), []byte("unsaved\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 3. Symlink inside dataDir/worktrees pointing to an external directory must never be touched.
	extTarget := t.TempDir()
	if err := os.WriteFile(filepath.Join(extTarget, "precious.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	wtRoot := filepath.Join(dataDir, "worktrees")
	if err := os.Symlink(extTarget, filepath.Join(wtRoot, "escape-link")); err != nil {
		t.Fatal(err)
	}

	res, err := eng.runWorktreeCleanupAt(context.Background(), time.Now().Add(10*24*time.Hour), true)
	if err != nil {
		t.Fatalf("runWorktreeCleanupAt: %v", err)
	}
	if res.Removed != 0 || res.SkippedDirty != 1 {
		t.Fatalf("unexpected safety sweep result: %+v (want Removed=0, SkippedDirty=1)", res)
	}
	if _, err := os.Stat(customSess.CWD); err != nil {
		t.Fatalf("custom branch worktree must not be removed: %v", err)
	}
	if _, err := os.Stat(dirtyMergedSess.CWD); err != nil {
		t.Fatalf("dirty merged worktree must not be removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(extTarget, "precious.txt")); err != nil {
		t.Fatalf("symlink target outside worktrees must never be touched: %v", err)
	}

	// 4. Read-only subagent worktree restored via ensureManagedWorktreeReady must remain detached
	// without creating any branch under refs/heads/.
	parentSess, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderPi,
	})
	if err != nil {
		t.Fatalf("CreateSession parent: %v", err)
	}
	subSess, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID:     ws.ID,
		ParentSessionID: parentSess.ID,
		Provider:        protocol.ProviderPi,
		PermissionMode:  protocol.PermReadOnly,
		NewWorktree:     true,
	})
	if err != nil {
		t.Fatalf("CreateSession read-only subagent: %v", err)
	}
	subName := filepath.Base(subSess.CWD)
	runGitIn(t, repo, "worktree", "remove", "--force", "--", subSess.CWD)
	if err := eng.ensureManagedWorktreeReady(context.Background(), repo, subSess); err != nil {
		t.Fatalf("ensureManagedWorktreeReady read-only subagent: %v", err)
	}
	if out := runGitIn(t, repo, "branch", "--list", "shoal/"+subName); out != "" {
		t.Fatalf("read-only subagent restore must stay detached without creating branch, got %q", out)
	}
}
