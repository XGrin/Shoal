package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/storage"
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
	lockKey := canonicalPathKey(path)
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Lstat(path); os.IsNotExist(err) {
			// The directory disappears before branch deletion. Once removal has
			// started, acquiring this worktree's path lock waits for the rest of
			// its cleanup pass.
			unlock := eng.worktreeLocks.lockKey(lockKey)
			unlock()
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
	eng.cleanupDeletedSessionCWDs([]string{dirtySess.CWD}, true)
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
	eng.cleanupDeletedSessionCWDs([]string{shared1.CWD}, true)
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
	eng.cleanupDeletedSessionCWDs([]string{extDir}, true)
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
	eng.cleanupDeletedSessionCWDs([]string{nonEmptyScratch.CWD}, true)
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

func TestDeleteSessionWorktreeDisposition(t *testing.T) {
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
	newManaged := func() protocol.Session {
		t.Helper()
		sess, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi, NewWorktree: true})
		if err != nil {
			t.Fatalf("CreateSession: %v", err)
		}
		return sess
	}
	makeDirty := func(dir, name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte("uncommitted"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	branchOf := func(dir string) string {
		t.Helper()
		return runGitIn(t, dir, "symbolic-ref", "--short", "HEAD")
	}
	exists := func(path string) bool {
		_, err := os.Stat(path)
		return err == nil
	}
	oneRemoval := func(res protocol.SessionDeleteResult, path string) protocol.WorktreeRemoval {
		t.Helper()
		if !res.Deleted || res.Worktree == nil || len(res.OtherWorktrees) != 0 {
			t.Fatalf("result = %+v, want one chosen worktree and no others", res)
		}
		return *res.Worktree
	}

	// keep: the worktree stays with its changes and is reported kept, and neither
	// cleanup pass removes it afterwards, even with the rules set to discard dirty worktrees.
	kept := newManaged()
	makeDirty(kept.CWD, "draft.txt")
	res, err := eng.DeleteSessionTree(kept.ID, kept.CWD, protocol.WorktreeKeep)
	if err != nil {
		t.Fatalf("DeleteSessionTree keep: %v", err)
	}
	if r := oneRemoval(res, kept.CWD); !r.Kept || r.Removed || r.Path != kept.CWD {
		t.Fatalf("keep result = %+v", r)
	}
	cfg := protocol.DefaultWorktreeCleanupSettings()
	cfg.KeepDirtyWorktrees = false
	if _, err := eng.SetWorktreeCleanupSettings(cfg); err != nil {
		t.Fatalf("SetWorktreeCleanupSettings: %v", err)
	}
	eng.cleanupDeletedSessionCWDs([]string{kept.CWD}, true)
	if out, err := eng.runWorktreeCleanupAt(context.Background(), time.Now(), true); err != nil || out.Removed != 0 {
		t.Fatalf("sweep after keep = %+v, %v", out, err)
	}
	if !exists(kept.CWD) || !exists(filepath.Join(kept.CWD, "draft.txt")) {
		t.Fatal("kept worktree was removed by a cleanup pass")
	}

	// remove: the dirty worktree goes with its changes and its merged Shoal branch.
	removed := newManaged()
	makeDirty(removed.CWD, "draft.txt")
	removedBranch := branchOf(removed.CWD)
	res, err = eng.DeleteSessionTree(removed.ID, removed.CWD, protocol.WorktreeRemove)
	if err != nil {
		t.Fatalf("DeleteSessionTree remove: %v", err)
	}
	if r := oneRemoval(res, removed.CWD); !r.Removed || !r.BranchDeleted || r.Kept || r.Branch != removedBranch || r.Error != "" || r.Skipped != "" {
		t.Fatalf("removal = %+v", r)
	}
	if exists(removed.CWD) {
		t.Fatal("dirty worktree was not removed")
	}
	if out := runGitIn(t, repo, "branch", "--list", removedBranch); out != "" {
		t.Fatalf("merged branch %q still listed", removedBranch)
	}

	// remove: a branch with unmerged commits stays, as git branch -d refuses it.
	unmerged := newManaged()
	unmergedBranch := branchOf(unmerged.CWD)
	makeDirty(unmerged.CWD, "draft.txt")
	runGitIn(t, unmerged.CWD, "add", "draft.txt")
	runGitIn(t, unmerged.CWD, "commit", "-m", "unmerged work")
	res, err = eng.DeleteSessionTree(unmerged.ID, unmerged.CWD, protocol.WorktreeRemove)
	if err != nil {
		t.Fatalf("DeleteSessionTree unmerged: %v", err)
	}
	if r := oneRemoval(res, unmerged.CWD); !r.Removed || r.BranchDeleted {
		t.Fatalf("unmerged removal = %+v", r)
	}
	if exists(unmerged.CWD) || runGitIn(t, repo, "branch", "--list", unmergedBranch) == "" {
		t.Fatal("unmerged branch should survive its worktree's removal")
	}

	// remove_keep_branch: a clean worktree goes, its merged branch stays.
	keptBranch := newManaged()
	keptBranchName := branchOf(keptBranch.CWD)
	res, err = eng.DeleteSessionTree(keptBranch.ID, keptBranch.CWD, protocol.WorktreeRemoveKeepBranch)
	if err != nil {
		t.Fatalf("DeleteSessionTree remove_keep_branch: %v", err)
	}
	if r := oneRemoval(res, keptBranch.CWD); !r.Removed || r.BranchDeleted {
		t.Fatalf("keep-branch removal = %+v", r)
	}
	if exists(keptBranch.CWD) || runGitIn(t, repo, "branch", "--list", keptBranchName) == "" {
		t.Fatal("branch should stay when asked")
	}

	// A subagent's own worktree was never shown to the user: removing the parent's
	// worktree keeps it, changes and branch included, and says so.
	parent := newManaged()
	makeDirty(parent.CWD, "parent.txt")
	head := strings.TrimSpace(runGitIn(t, parent.CWD, "rev-parse", "HEAD"))
	child, err := eng.CreateSession(protocol.SessionCreateParams{
		ParentSessionID: parent.ID, WorkspaceID: ws.ID, Provider: protocol.ProviderPi,
		NewWorktree: true, WorktreeBase: head,
	})
	if err != nil {
		t.Fatalf("CreateSession child: %v", err)
	}
	if child.CWD == parent.CWD {
		t.Fatalf("child cwd %q should be its own worktree", child.CWD)
	}
	makeDirty(child.CWD, "child.txt")
	childBranch := strings.TrimSpace(runGitIn(t, child.CWD, "branch", "--show-current"))
	childHead := strings.TrimSpace(runGitIn(t, child.CWD, "rev-parse", "HEAD"))
	res, err = eng.DeleteSessionTree(parent.ID, parent.CWD, protocol.WorktreeRemove)
	if err != nil {
		t.Fatalf("DeleteSessionTree parent remove: %v", err)
	}
	if !res.Deleted || res.Worktree == nil || len(res.OtherWorktrees) != 1 {
		t.Fatalf("result = %+v, want the removed parent worktree and the kept child worktree", res)
	}
	if r := res.Worktree; r.Path != parent.CWD || !r.Removed {
		t.Fatalf("parent removal = %+v", *r)
	}
	if r := res.OtherWorktrees[0]; r.Path != child.CWD || !r.Kept || r.Removed {
		t.Fatalf("child worktree outcome = %+v", r)
	}
	if exists(parent.CWD) {
		t.Fatal("parent worktree not removed")
	}
	if !exists(filepath.Join(child.CWD, "child.txt")) {
		t.Fatal("subagent worktree or its uncommitted file lost with the parent's")
	}
	if childBranch != "" && runGitIn(t, repo, "branch", "--list", childBranch) == "" {
		t.Fatalf("subagent branch %q lost with the parent's worktree", childBranch)
	}
	registered, err := worktrees(context.Background(), repo)
	if err != nil {
		t.Fatalf("worktrees: %v", err)
	}
	if !slices.ContainsFunc(registered, func(wt protocol.Worktree) bool {
		return canonicalPathKey(wt.Path) == canonicalPathKey(child.CWD) && wt.Head == childHead
	}) {
		t.Fatalf("subagent worktree %q no longer registered at %s: %+v", child.CWD, childHead, registered)
	}
	if _, err := eng.store.GetSession(child.ID); err == nil {
		t.Fatal("child session survived the deletion of its tree")
	}
	eng.cleanupDeletedSessionCWDs([]string{child.CWD}, true)
	if out, err := eng.runWorktreeCleanupAt(context.Background(), time.Now(), true); err != nil || out.Removed != 0 || !exists(filepath.Join(child.CWD, "child.txt")) {
		t.Fatalf("kept subagent worktree removed by a cleanup pass: %+v %v", out, err)
	}

	// shared: a worktree another session still works in stays, and is reported.
	shared1 := newManaged()
	shared2, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi, WorktreePath: shared1.CWD})
	if err != nil {
		t.Fatalf("CreateSession shared2: %v", err)
	}
	res, err = eng.DeleteSessionTree(shared1.ID, shared1.CWD, protocol.WorktreeRemove)
	if err != nil {
		t.Fatalf("DeleteSessionTree shared1: %v", err)
	}
	if r := oneRemoval(res, shared1.CWD); r.Removed || r.Skipped != protocol.WorktreeSkipShared {
		t.Fatalf("shared removal = %+v", r)
	}
	if !exists(shared1.CWD) {
		t.Fatal("shared worktree removed while shared2 uses it")
	}
	if res, err := eng.DeleteSessionTree(shared2.ID, shared1.CWD, protocol.WorktreeKeep); err != nil || !res.Deleted || res.Worktree == nil || !res.Worktree.Kept || len(res.OtherWorktrees) != 0 {
		t.Fatalf("DeleteSessionTree shared2 keep: %v %+v", err, res)
	}
	eng.cleanupDeletedSessionCWDs([]string{shared1.CWD}, true)
	if !exists(shared1.CWD) {
		t.Fatal("clean worktree kept by choice was removed by the settings pass")
	}

	// A session that starts working in the worktree while the deletion is under way
	// keeps it: the references are read again right before the removal.
	raced := newManaged()
	makeDirty(raced.CWD, "raced.txt")
	if _, _, _, err := eng.removeSessionTree(raced.ID, nil); err != nil {
		t.Fatalf("removeSessionTree: %v", err)
	}
	if _, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi, WorktreePath: raced.CWD}); err != nil {
		t.Fatalf("CreateSession raced: %v", err)
	}
	if r := eng.removeDeletedWorktree(context.Background(), ws.RootPath, raced.CWD, false); r.Removed || r.Skipped != protocol.WorktreeSkipShared {
		t.Fatalf("removal with a new reference = %+v", r)
	}
	if !exists(filepath.Join(raced.CWD, "raced.txt")) {
		t.Fatal("worktree removed although a session had just started working in it")
	}

	// external worktrees: remove deletes the checkout and leaves the user's branch; keep leaves it alone.
	extDir := filepath.Join(t.TempDir(), "user-wt")
	runGitIn(t, repo, "worktree", "add", "-b", "user-feature", extDir, "main")
	ext, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi, WorktreePath: extDir})
	if err != nil {
		t.Fatalf("CreateSession external: %v", err)
	}
	res, err = eng.DeleteSessionTree(ext.ID, extDir, protocol.WorktreeRemove)
	if err != nil {
		t.Fatalf("DeleteSessionTree external remove: %v", err)
	}
	if r := oneRemoval(res, extDir); !r.Removed || r.BranchDeleted || r.Branch != "user-feature" {
		t.Fatalf("external removal = %+v", r)
	}
	if exists(extDir) || runGitIn(t, repo, "branch", "--list", "user-feature") == "" {
		t.Fatal("external removal should delete the checkout and keep the branch")
	}
	extKeepDir := filepath.Join(t.TempDir(), "user-wt-keep")
	runGitIn(t, repo, "worktree", "add", "-b", "user-keep", extKeepDir, "main")
	extKeep, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi, WorktreePath: extKeepDir})
	if err != nil {
		t.Fatalf("CreateSession external keep: %v", err)
	}
	// An external worktree is kept by being left alone, and the chosen path is
	// answered for like any other.
	res, err = eng.DeleteSessionTree(extKeep.ID, extKeepDir, protocol.WorktreeKeep)
	if err != nil || !res.Deleted || res.Worktree == nil || !res.Worktree.Kept || res.Worktree.Error != "" || len(res.OtherWorktrees) != 0 {
		t.Fatalf("DeleteSessionTree external keep: %v %+v", err, res)
	}
	if r := res.Worktree; canonicalPathKey(r.Path) != canonicalPathKey(extKeepDir) {
		t.Fatalf("kept external worktree reported as %s, want %s", r.Path, extKeepDir)
	}
	eng.cleanupDeletedSessionCWDs([]string{extKeepDir}, true)
	if !exists(extKeepDir) {
		t.Fatal("external worktree kept by choice was removed")
	}

	// An unknown disposition, or a removal without the worktree it is about, changes nothing.
	alive := newManaged()
	if _, err := eng.DeleteSessionTree(alive.ID, alive.CWD, "purge"); err == nil {
		t.Fatal("unknown disposition accepted")
	}
	if _, err := eng.DeleteSessionTree(alive.ID, "", protocol.WorktreeRemove); err == nil {
		t.Fatal("removal without a worktree accepted")
	}
	if _, err := eng.Store().GetSession(alive.ID); err != nil {
		t.Fatalf("session lost after a rejected disposition: %v", err)
	}
}

// The keep decision is recorded before anything is deleted, under the same lock
// the cleanup sweeps take, so a sweep can never catch the worktree in between;
// and a decision that cannot be recorded fails the delete with the tree intact.
func TestDeleteSessionWorktreeKeepOutrunsCleanup(t *testing.T) {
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
	cfg := protocol.DefaultWorktreeCleanupSettings()
	cfg.KeepDirtyWorktrees = false
	if _, err := eng.SetWorktreeCleanupSettings(cfg); err != nil {
		t.Fatalf("SetWorktreeCleanupSettings: %v", err)
	}
	newManaged := func() protocol.Session {
		t.Helper()
		sess, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi, NewWorktree: true})
		if err != nil {
			t.Fatalf("CreateSession: %v", err)
		}
		if err := os.WriteFile(filepath.Join(sess.CWD, "draft.txt"), []byte("uncommitted"), 0o644); err != nil {
			t.Fatal(err)
		}
		return sess
	}
	exists := func(path string) bool {
		_, err := os.Stat(path)
		return err == nil
	}

	// Manual sweeps run while sessions are deleted with their worktrees kept. A manual
	// sweep skips the grace period, so one landing between the delete and the recorded
	// decision would remove the dirty worktree.
	const n = 8
	sessions := make([]protocol.Session, 0, n)
	for i := 0; i < n; i++ {
		sessions = append(sessions, newManaged())
	}
	stop := make(chan struct{})
	swept := make(chan int, 1)
	go func() {
		removed := 0
		for {
			select {
			case <-stop:
				swept <- removed
				return
			default:
			}
			out, err := eng.runWorktreeCleanupAt(context.Background(), time.Now(), true)
			if err != nil {
				t.Errorf("sweep: %v", err)
				swept <- removed
				return
			}
			removed += out.Removed
		}
	}()
	for _, sess := range sessions {
		res, err := eng.DeleteSessionTree(sess.ID, sess.CWD, protocol.WorktreeKeep)
		if err != nil || !res.Deleted || res.Worktree == nil || !res.Worktree.Kept || len(res.OtherWorktrees) != 0 {
			t.Fatalf("DeleteSessionTree keep: %v %+v", err, res)
		}
	}
	close(stop)
	if removed := <-swept; removed != 0 {
		t.Fatalf("sweeps running alongside the deletes removed %d kept worktrees", removed)
	}
	for _, sess := range sessions {
		if !exists(filepath.Join(sess.CWD, "draft.txt")) {
			t.Fatalf("kept worktree %s lost its file", sess.CWD)
		}
	}
}

// The path a choice names has to be a checkout of the session tree being deleted,
// as the Engine sees it. Anything else is refused before a single mark is written:
// another session's worktree, whatever the user was shown, stays untouched, and
// the user is told to confirm again.
func TestDeleteSessionWorktreeTargetMustBeInTheTree(t *testing.T) {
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
	newManaged := func() protocol.Session {
		t.Helper()
		sess, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi, NewWorktree: true})
		if err != nil {
			t.Fatalf("CreateSession: %v", err)
		}
		if err := os.WriteFile(filepath.Join(sess.CWD, "draft.txt"), []byte("uncommitted"), 0o644); err != nil {
			t.Fatal(err)
		}
		return sess
	}
	exists := func(path string) bool {
		_, err := os.Stat(path)
		return err == nil
	}
	alive := func(id string) {
		t.Helper()
		if _, err := eng.Store().GetSession(id); err != nil {
			t.Fatalf("session %s lost: %v", id, err)
		}
	}

	victim, other := newManaged(), newManaged()
	for _, disposition := range []protocol.WorktreeDisposition{protocol.WorktreeRemove, protocol.WorktreeKeep} {
		res, err := eng.DeleteSessionTree(victim.ID, other.CWD, disposition)
		if !errors.Is(err, ErrWorktreeNotInTree) || res.Deleted {
			t.Fatalf("DeleteSessionTree(%s) naming another tree's worktree = %+v, %v; want ErrWorktreeNotInTree", disposition, res, err)
		}
		alive(victim.ID)
		alive(other.ID)
		if !exists(filepath.Join(other.CWD, "draft.txt")) || !exists(filepath.Join(victim.CWD, "draft.txt")) {
			t.Fatal("a refused choice must leave every worktree untouched")
		}
	}
	// A directory that is nobody's worktree is refused the same way.
	if _, err := eng.DeleteSessionTree(victim.ID, filepath.Join(t.TempDir(), "elsewhere"), protocol.WorktreeRemove); !errors.Is(err, ErrWorktreeNotInTree) {
		t.Fatalf("unrelated path: %v, want ErrWorktreeNotInTree", err)
	}
	// The same checkout under another name is the Engine's to recognize.
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(victim.CWD, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	res, err := eng.DeleteSessionTree(victim.ID, alias, protocol.WorktreeRemove)
	if err != nil || !res.Deleted || res.Worktree == nil || !res.Worktree.Removed {
		t.Fatalf("DeleteSessionTree through a symlink = %+v, %v", res, err)
	}
	if exists(victim.CWD) || !exists(filepath.Join(other.CWD, "draft.txt")) {
		t.Fatal("the named worktree should be gone and the other untouched")
	}
}

// A tree's session may work in the project root while a subagent was given a
// worktree of its own. The cleanup rules would remove that worktree once the tree
// is deleted, whatever a confirmation promised; a keep for the whole tree is what
// makes the Engine keep it.
func TestDeleteSessionWorktreeKeepAllFromProjectRoot(t *testing.T) {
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
	cfg := protocol.DefaultWorktreeCleanupSettings()
	cfg.KeepDirtyWorktrees = false
	if _, err := eng.SetWorktreeCleanupSettings(cfg); err != nil {
		t.Fatalf("SetWorktreeCleanupSettings: %v", err)
	}
	exists := func(path string) bool {
		_, err := os.Stat(path)
		return err == nil
	}
	// A root session in the project root with a subagent in a worktree of its own.
	newTree := func() (protocol.Session, protocol.Session) {
		t.Helper()
		root, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi, WorktreePath: repo})
		if err != nil {
			t.Fatalf("CreateSession root: %v", err)
		}
		if canonicalPathKey(root.CWD) != canonicalPathKey(repo) {
			t.Fatalf("root cwd = %s, want the project root %s", root.CWD, repo)
		}
		child, err := eng.CreateSession(protocol.SessionCreateParams{
			ParentSessionID: root.ID, WorkspaceID: ws.ID, Provider: protocol.ProviderPi, NewWorktree: true,
		})
		if err != nil {
			t.Fatalf("CreateSession child: %v", err)
		}
		if err := os.WriteFile(filepath.Join(child.CWD, "subagent.txt"), []byte("uncommitted"), 0o644); err != nil {
			t.Fatal(err)
		}
		return root, child
	}

	// By the rules alone, the subagent's uncommitted work goes with the tree.
	byRules, rulesChild := newTree()
	if res, err := eng.DeleteSessionTree(byRules.ID, "", protocol.WorktreeBySettings); err != nil || !res.Deleted {
		t.Fatalf("DeleteSessionTree by rules: %v %+v", err, res)
	}
	eng.cleanupDeletedSessionCWDs([]string{rulesChild.CWD}, true)
	if exists(filepath.Join(rulesChild.CWD, "subagent.txt")) {
		t.Fatal("the rules remove a deleted tree's dirty worktree; the keep below has something to prevent")
	}

	kept, keptChild := newTree()
	res, err := eng.DeleteSessionTree(kept.ID, "", protocol.WorktreeKeep)
	if err != nil || !res.Deleted || res.Worktree != nil {
		t.Fatalf("DeleteSessionTree keep all: %v %+v", err, res)
	}
	if len(res.OtherWorktrees) != 1 || !res.OtherWorktrees[0].Kept || canonicalPathKey(res.OtherWorktrees[0].Path) != canonicalPathKey(keptChild.CWD) {
		t.Fatalf("other worktrees = %+v, want the subagent's kept", res.OtherWorktrees)
	}
	if out, err := eng.runWorktreeCleanupAt(context.Background(), time.Now(), true); err != nil || out.Removed != 0 {
		t.Fatalf("sweep after keep all = %+v, %v", out, err)
	}
	if !exists(keptChild.CWD) || !exists(filepath.Join(keptChild.CWD, "subagent.txt")) {
		t.Fatal("the subagent's worktree and its uncommitted file were lost although the tree was kept")
	}
}

// The tree is deleted only while its working directories are what they were when
// the choice was checked: a stale snapshot is refused with nothing changed.
func TestDeleteSessionTreeCheckedRefusesAChangedTree(t *testing.T) {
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
	sess, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi, NewWorktree: true})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	cwds, err := eng.Store().SessionTreeCWDs(sess.ID)
	if err != nil || len(cwds) != 1 {
		t.Fatalf("SessionTreeCWDs = %v, %v", cwds, err)
	}
	for _, stale := range [][]string{{}, {sess.CWD, filepath.Join(repo, "elsewhere")}, {filepath.Join(repo, "elsewhere")}} {
		if _, _, _, err := eng.removeSessionTree(sess.ID, stale); !errors.Is(err, storage.ErrSessionTreeChanged) {
			t.Fatalf("removeSessionTree with expect %v = %v, want ErrSessionTreeChanged", stale, err)
		}
		if _, err := eng.Store().GetSession(sess.ID); err != nil {
			t.Fatalf("session lost after a stale snapshot was refused: %v", err)
		}
	}
	if _, _, _, err := eng.removeSessionTree(sess.ID, cwds); err != nil {
		t.Fatalf("removeSessionTree with the tree's own directories: %v", err)
	}
	if _, err := eng.Store().GetSession(sess.ID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("session should be deleted once the snapshot matches: %v", err)
	}
}

// denyFileRead makes a file unreadable where the platform's permission model lets
// it, and reports whether it did: on Windows, or as root, chmod does not deny
// access, and the caller skips a scenario that needs it.
func denyFileRead(t *testing.T, path string) (restore func(), denied bool) {
	t.Helper()
	restore = func() { _ = os.Chmod(path, 0o644) }
	t.Cleanup(restore)
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if f, err := os.Open(path); err == nil {
		_ = f.Close()
		restore()
		return restore, false
	}
	return restore, true
}

// denyDirTraverse makes a directory impossible to look into, where the platform
// lets it; see denyFileRead.
func denyDirTraverse(t *testing.T, dir string) (restore func(), denied bool) {
	t.Helper()
	restore = func() { _ = os.Chmod(dir, 0o755) }
	t.Cleanup(restore)
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(dir); err == nil {
		_ = entries
		restore()
		return restore, false
	}
	return restore, true
}

// denyDirWrite makes a directory impossible to write to, where the platform lets
// it; see denyFileRead.
func denyDirWrite(t *testing.T, dir string) (restore func(), denied bool) {
	t.Helper()
	restore = func() { _ = os.Chmod(dir, 0o755) }
	t.Cleanup(restore)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(dir, ".shoal-write-probe")
	if err := os.WriteFile(probe, nil, 0o644); err == nil {
		_ = os.Remove(probe)
		restore()
		return restore, false
	}
	return restore, true
}

// keepTestEngine is an Engine on a Git repository whose cleanup rules are set to
// discard uncommitted work with a deleted session, so that only a recorded keep
// stands between a worktree's files and a sweep.
func keepTestEngine(t *testing.T) (*Engine, protocol.Workspace) {
	t.Helper()
	repo := initCleanupTestRepo(t)
	eng, err := Open(Config{
		DataDir:                 t.TempDir(),
		Adapters:                []harness.Adapter{&fakeAdapter{provider: protocol.ProviderPi}},
		WorktreeCleanupInterval: time.Hour,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "Repo", RootPath: repo})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	cfg := protocol.DefaultWorktreeCleanupSettings()
	cfg.KeepDirtyWorktrees = false
	if _, err := eng.SetWorktreeCleanupSettings(cfg); err != nil {
		t.Fatalf("SetWorktreeCleanupSettings: %v", err)
	}
	return eng, ws
}

// keptWorktree is a session in a new managed worktree holding an uncommitted file.
func keptWorktree(t *testing.T, eng *Engine, ws protocol.Workspace) protocol.Session {
	t.Helper()
	sess, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi, NewWorktree: true})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if err := os.WriteFile(filepath.Join(sess.CWD, "draft.txt"), []byte("uncommitted"), 0o644); err != nil {
		t.Fatal(err)
	}
	return sess
}

// keptTree is a root session in the project root with a subagent in a worktree
// of its own holding an uncommitted file.
func keptTree(t *testing.T, eng *Engine, ws protocol.Workspace) (protocol.Session, protocol.Session) {
	t.Helper()
	root, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi, WorktreePath: ws.RootPath})
	if err != nil {
		t.Fatalf("CreateSession root: %v", err)
	}
	child, err := eng.CreateSession(protocol.SessionCreateParams{ParentSessionID: root.ID, WorkspaceID: ws.ID, Provider: protocol.ProviderPi, NewWorktree: true})
	if err != nil {
		t.Fatalf("CreateSession child: %v", err)
	}
	if err := os.WriteFile(filepath.Join(child.CWD, "subagent.txt"), []byte("uncommitted"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root, child
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// sessionsLive fails when any of the sessions is gone from the Engine.
func sessionsLive(t *testing.T, eng *Engine, ids ...string) {
	t.Helper()
	for _, id := range ids {
		if _, err := eng.Store().GetSession(id); err != nil {
			t.Fatalf("session %s was lost: %v", id, err)
		}
	}
}

// sweepsHonourKeeps runs the post-delete pass, a manual sweep and a periodic one,
// and wants every file still there.
func sweepsHonourKeeps(t *testing.T, eng *Engine, cwds []string, files ...string) {
	t.Helper()
	eng.cleanupDeletedSessionCWDs(cwds, true)
	for _, manual := range []bool{true, false} {
		if out, err := eng.runWorktreeCleanupAt(context.Background(), time.Now(), manual); err != nil || out.Removed != 0 {
			t.Fatalf("sweep (manual %v) = %+v, %v; want nothing removed", manual, out, err)
		}
	}
	for _, file := range files {
		if !pathExists(file) {
			t.Fatalf("%s was lost although its worktree was kept", file)
		}
	}
}

// A keep is recorded before the session goes and reported as such, for the chosen
// worktree and for a whole tree, and every cleanup afterwards honours it.
func TestDeleteSessionWorktreeKeepIsRecordedAndHonoured(t *testing.T) {
	eng, ws := keepTestEngine(t)
	chosen := keptWorktree(t, eng, ws)
	root, child := keptTree(t, eng, ws)

	res, err := eng.DeleteSessionTree(chosen.ID, chosen.CWD, protocol.WorktreeKeep)
	if err != nil || !res.Deleted || res.Worktree == nil || !res.Worktree.Kept || len(res.OtherWorktrees) != 0 {
		t.Fatalf("keep the chosen worktree = %+v, %v", res, err)
	}
	res, err = eng.DeleteSessionTree(root.ID, "", protocol.WorktreeKeep)
	if err != nil || !res.Deleted || res.Worktree != nil || len(res.OtherWorktrees) != 1 || !res.OtherWorktrees[0].Kept {
		t.Fatalf("keep the whole tree = %+v, %v", res, err)
	}
	sweepsHonourKeeps(t, eng, []string{chosen.CWD, child.CWD}, filepath.Join(chosen.CWD, "draft.txt"), filepath.Join(child.CWD, "subagent.txt"))
}

// A keep asked for through a link to the worktree protects the worktree, not the
// link: the keep is written to the checkout the session recorded, and the sweeps,
// which never follow links inside the managed root, leave its files alone.
func TestDeleteSessionWorktreeKeepThroughAnAlias(t *testing.T) {
	eng, ws := keepTestEngine(t)
	chosen := keptWorktree(t, eng, ws)
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(chosen.CWD, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, _, state := eng.managedWorktreeState(alias); state != worktreeUnmanaged {
		t.Fatalf("a link is not a managed worktree in its own right: %v", state)
	}
	res, err := eng.DeleteSessionTree(chosen.ID, alias, protocol.WorktreeKeep)
	if err != nil || !res.Deleted || res.Worktree == nil || !res.Worktree.Kept || res.Worktree.Error != "" {
		t.Fatalf("keep through a link = %+v, %v", res, err)
	}
	if canonicalPathKey(res.Worktree.Path) != canonicalPathKey(chosen.CWD) {
		t.Fatalf("the keep answered for %s, want the worktree %s", res.Worktree.Path, chosen.CWD)
	}
	sweepsHonourKeeps(t, eng, []string{chosen.CWD}, filepath.Join(chosen.CWD, "draft.txt"))
}

// A keep that cannot be recorded is not promised: the delete fails before the
// session goes, the worktree's files stay, and once the obstacle is gone the
// delete goes through and every cleanup honours the keep. Each obstacle needs the
// platform to deny access the way POSIX does; where it does not, as on Windows
// or as root, that scenario is skipped, and the keep itself is still covered by
// the test above.
func TestDeleteSessionWorktreeKeepFailsWhenItCannotBeRecorded(t *testing.T) {
	refused := func(t *testing.T, eng *Engine, res protocol.SessionDeleteResult, err error) {
		t.Helper()
		if err == nil || res.Deleted {
			t.Fatalf("keep that could not be recorded = %+v, %v; want the delete refused", res, err)
		}
	}

	t.Run("Git cannot read the worktree", func(t *testing.T) {
		eng, ws := keepTestEngine(t)
		chosen := keptWorktree(t, eng, ws)
		restore, denied := denyFileRead(t, filepath.Join(chosen.CWD, ".git"))
		if !denied {
			t.Skip("chmod does not deny reading a file on this platform")
		}
		res, err := eng.DeleteSessionTree(chosen.ID, chosen.CWD, protocol.WorktreeKeep)
		refused(t, eng, res, err)
		sessionsLive(t, eng, chosen.ID)
		restore()
		if !pathExists(filepath.Join(chosen.CWD, "draft.txt")) {
			t.Fatal("the refused keep lost the uncommitted file")
		}
		res, err = eng.DeleteSessionTree(chosen.ID, chosen.CWD, protocol.WorktreeKeep)
		if err != nil || !res.Deleted || res.Worktree == nil || !res.Worktree.Kept {
			t.Fatalf("keep once Git reads the worktree again = %+v, %v", res, err)
		}

		root, child := keptTree(t, eng, ws)
		restore, denied = denyFileRead(t, filepath.Join(child.CWD, ".git"))
		if !denied {
			t.Skip("chmod does not deny reading a file on this platform")
		}
		res, err = eng.DeleteSessionTree(root.ID, "", protocol.WorktreeKeep)
		refused(t, eng, res, err)
		sessionsLive(t, eng, root.ID, child.ID)
		restore()
		res, err = eng.DeleteSessionTree(root.ID, "", protocol.WorktreeKeep)
		if err != nil || !res.Deleted || len(res.OtherWorktrees) != 1 || !res.OtherWorktrees[0].Kept {
			t.Fatalf("keep all once Git reads the worktree again = %+v, %v", res, err)
		}
		sweepsHonourKeeps(t, eng, []string{chosen.CWD, child.CWD}, filepath.Join(chosen.CWD, "draft.txt"), filepath.Join(child.CWD, "subagent.txt"))
	})

	t.Run("the worktree cannot be entered", func(t *testing.T) {
		eng, ws := keepTestEngine(t)
		chosen := keptWorktree(t, eng, ws)
		restore, denied := denyDirTraverse(t, chosen.CWD)
		if !denied {
			t.Skip("chmod does not deny entering a directory on this platform")
		}
		// The worktree is still known to be managed by its path; what cannot be done
		// is looking inside it for the .git file, which is not the same as its absence.
		if _, _, managed := eng.managedWorktreeDir(chosen.CWD); !managed {
			t.Fatal("the Engine should still recognize the worktree as managed")
		}
		if _, err := os.Lstat(filepath.Join(chosen.CWD, ".git")); err == nil || errors.Is(err, os.ErrNotExist) {
			t.Fatalf("looking into the inaccessible worktree = %v; want a permission error", err)
		}
		res, err := eng.DeleteSessionTree(chosen.ID, chosen.CWD, protocol.WorktreeKeep)
		refused(t, eng, res, err)
		sessionsLive(t, eng, chosen.ID)
		restore()
		if !pathExists(filepath.Join(chosen.CWD, "draft.txt")) {
			t.Fatal("the refused keep lost the uncommitted file")
		}
		res, err = eng.DeleteSessionTree(chosen.ID, chosen.CWD, protocol.WorktreeKeep)
		if err != nil || !res.Deleted || res.Worktree == nil || !res.Worktree.Kept {
			t.Fatalf("keep once the worktree can be entered again = %+v, %v", res, err)
		}

		root, child := keptTree(t, eng, ws)
		restore, denied = denyDirTraverse(t, child.CWD)
		if !denied {
			t.Skip("chmod does not deny entering a directory on this platform")
		}
		res, err = eng.DeleteSessionTree(root.ID, "", protocol.WorktreeKeep)
		refused(t, eng, res, err)
		sessionsLive(t, eng, root.ID, child.ID)
		restore()
		res, err = eng.DeleteSessionTree(root.ID, "", protocol.WorktreeKeep)
		if err != nil || !res.Deleted || len(res.OtherWorktrees) != 1 || !res.OtherWorktrees[0].Kept {
			t.Fatalf("keep all once the worktree can be entered again = %+v, %v", res, err)
		}
		sweepsHonourKeeps(t, eng, []string{chosen.CWD, child.CWD}, filepath.Join(chosen.CWD, "draft.txt"), filepath.Join(child.CWD, "subagent.txt"))
	})

	t.Run("the managed worktrees' root cannot be entered", func(t *testing.T) {
		eng, ws := keepTestEngine(t)
		root := filepath.Join(eng.dataDir, "worktrees")
		chosen := keptWorktree(t, eng, ws)
		tree, child := keptTree(t, eng, ws)
		restore, denied := denyDirTraverse(t, root)
		if !denied {
			t.Skip("chmod does not deny entering a directory on this platform")
		}
		for _, cwd := range []string{chosen.CWD, child.CWD} {
			if _, _, state := eng.managedWorktreeState(cwd); state != worktreeUnknown {
				t.Fatalf("managedWorktreeState(%s) under an inaccessible root = %v, want worktreeUnknown", cwd, state)
			}
		}
		res, err := eng.DeleteSessionTree(chosen.ID, chosen.CWD, protocol.WorktreeKeep)
		refused(t, eng, res, err)
		res, err = eng.DeleteSessionTree(tree.ID, "", protocol.WorktreeKeep)
		refused(t, eng, res, err)
		sessionsLive(t, eng, chosen.ID, tree.ID, child.ID)
		restore()
		if !pathExists(filepath.Join(chosen.CWD, "draft.txt")) || !pathExists(filepath.Join(child.CWD, "subagent.txt")) {
			t.Fatal("the refused keeps lost uncommitted files")
		}
		// With the sessions still there, nothing is orphaned; the retries go through.
		res, err = eng.DeleteSessionTree(chosen.ID, chosen.CWD, protocol.WorktreeKeep)
		if err != nil || !res.Deleted || res.Worktree == nil || !res.Worktree.Kept {
			t.Fatalf("keep once the root can be entered again = %+v, %v", res, err)
		}
		res, err = eng.DeleteSessionTree(tree.ID, "", protocol.WorktreeKeep)
		if err != nil || !res.Deleted || len(res.OtherWorktrees) != 1 || !res.OtherWorktrees[0].Kept {
			t.Fatalf("keep all once the root can be entered again = %+v, %v", res, err)
		}
		sweepsHonourKeeps(t, eng, []string{chosen.CWD, child.CWD}, filepath.Join(chosen.CWD, "draft.txt"), filepath.Join(child.CWD, "subagent.txt"))
	})

	t.Run("the mark cannot be written", func(t *testing.T) {
		eng, ws := keepTestEngine(t)
		chosen := keptWorktree(t, eng, ws)
		gitDir := strings.TrimSpace(runGitIn(t, chosen.CWD, "rev-parse", "--absolute-git-dir"))
		restore, denied := denyDirWrite(t, gitDir)
		if !denied {
			t.Skip("chmod does not deny writing to a directory on this platform")
		}
		res, err := eng.DeleteSessionTree(chosen.ID, chosen.CWD, protocol.WorktreeKeep)
		refused(t, eng, res, err)
		sessionsLive(t, eng, chosen.ID)
		restore()
		if !pathExists(filepath.Join(chosen.CWD, "draft.txt")) {
			t.Fatal("the refused keep lost the uncommitted file")
		}
		res, err = eng.DeleteSessionTree(chosen.ID, chosen.CWD, protocol.WorktreeKeep)
		if err != nil || !res.Deleted || res.Worktree == nil || !res.Worktree.Kept {
			t.Fatalf("keep once the mark can be written = %+v, %v", res, err)
		}
		sweepsHonourKeeps(t, eng, []string{chosen.CWD}, filepath.Join(chosen.CWD, "draft.txt"))
	})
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

func TestWorktreeLockTableEvictionAndOrdering(t *testing.T) {
	var table worktreeLockTable
	dirA := filepath.Join(t.TempDir(), "wt-a")
	dirB := filepath.Join(t.TempDir(), "wt-b")
	dirC := filepath.Join(t.TempDir(), "wt-c")

	var wg sync.WaitGroup
	orders := [][]string{
		{dirA, dirB, dirC},
		{dirC, dirB, dirA},
		{dirB, dirA, dirC, dirA},
		{dirC, dirA},
	}
	for _, order := range orders {
		wg.Add(1)
		go func(paths []string) {
			defer wg.Done()
			for range 50 {
				unlock := table.lockPaths(paths)
				unlock()
				// Idempotent double unlock must not corrupt refcounts.
				unlock()
			}
		}(order)
	}
	wg.Wait()

	table.mu.Lock()
	remaining := len(table.entries)
	table.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected all lock entries evicted after release, got %d remaining", remaining)
	}
}

func TestWorktreeCleanupDoesNotBlockUnrelatedOperations(t *testing.T) {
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

	if _, err := eng.SetWorktreeCleanupSettings(protocol.WorktreeCleanupSettings{
		DeleteOnSessionDelete: true,
		DeleteMerged:          true,
		DeleteInactive:        false,
		InactiveDays:          14,
		KeepDirtyWorktrees:    true,
	}); err != nil {
		t.Fatalf("SetWorktreeCleanupSettings: %v", err)
	}

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "Repo", RootPath: repo})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}

	sessA, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderPi,
		Title:       "Worktree A",
		NewWorktree: true,
	})
	if err != nil {
		t.Fatalf("CreateSession A: %v", err)
	}
	sessB, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderPi,
		Title:       "Worktree B",
		NewWorktree: true,
	})
	if err != nil {
		t.Fatalf("CreateSession B: %v", err)
	}
	sessC, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderPi,
		Title:       "Worktree C",
		NewWorktree: true,
	})
	if err != nil {
		t.Fatalf("CreateSession C: %v", err)
	}

	// Remove worktree B's directory on disk so ensureManagedWorktreeReady must acquire
	// its per-worktree path lock and restore it.
	runGitIn(t, repo, "worktree", "remove", "--force", "--", sessB.CWD)
	if _, err := os.Lstat(sessB.CWD); !os.IsNotExist(err) {
		t.Fatalf("expected worktree B to be removed before restore, got err=%v", err)
	}

	inWorktreeA := make(chan struct{})
	releaseWorktreeA := make(chan struct{})
	var enteredOnce sync.Once
	keyA := canonicalPathKey(sessA.CWD)
	eng.onCleanupWorktree = func(canonicalDir string) {
		if canonicalPathKey(canonicalDir) == keyA {
			enteredOnce.Do(func() { close(inWorktreeA) })
			<-releaseWorktreeA
		}
	}

	sweepDone := make(chan error, 1)
	go func() {
		_, err := eng.RunWorktreeCleanup(context.Background())
		sweepDone <- err
	}()

	select {
	case <-inWorktreeA:
	case <-time.After(5 * time.Second):
		close(releaseWorktreeA)
		t.Fatalf("timed out waiting for cleanup sweep to enter worktree A")
	}
	defer func() {
		select {
		case <-releaseWorktreeA:
		default:
			close(releaseWorktreeA)
		}
		if err := <-sweepDone; err != nil {
			t.Errorf("RunWorktreeCleanup: %v", err)
		}
	}()

	// 1. Overlapping RunWorktreeCleanup must return immediately without blocking.
	overlapDone := make(chan error, 1)
	go func() {
		_, err := eng.RunWorktreeCleanup(context.Background())
		overlapDone <- err
	}()
	select {
	case err := <-overlapDone:
		if err != nil {
			t.Fatalf("overlapping RunWorktreeCleanup: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("overlapping RunWorktreeCleanup blocked on active sweep")
	}

	// 2. ensureManagedWorktreeReady on unrelated worktree B completes immediately.
	readyDone := make(chan error, 1)
	go func() {
		readyDone <- eng.ensureManagedWorktreeReady(context.Background(), repo, sessB)
	}()
	select {
	case err := <-readyDone:
		if err != nil {
			t.Fatalf("ensureManagedWorktreeReady(B): %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("ensureManagedWorktreeReady(B) stalled while sweep was blocked in worktree A")
	}
	if _, err := os.Stat(sessB.CWD); err != nil {
		t.Fatalf("expected worktree B to be restored, got %v", err)
	}

	// 3. DeleteSessionTree with explicit worktree choice on unrelated worktree C completes immediately.
	delDone := make(chan error, 1)
	go func() {
		res, err := eng.DeleteSessionTree(sessC.ID, sessC.CWD, protocol.WorktreeKeep)
		if err == nil && (res.Worktree == nil || !res.Worktree.Kept) {
			err = fmt.Errorf("expected worktree C kept, got %+v", res)
		}
		delDone <- err
	}()
	select {
	case err := <-delDone:
		if err != nil {
			t.Fatalf("DeleteSessionTree(C): %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("DeleteSessionTree(C) stalled while sweep was blocked in worktree A")
	}
}

func TestConcurrentDeleteSessionTreeOverlappingWorktrees(t *testing.T) {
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

	for round := range 5 {
		root1, err := eng.CreateSession(protocol.SessionCreateParams{
			WorkspaceID: ws.ID,
			Provider:    protocol.ProviderPi,
			Title:       fmt.Sprintf("root1-%d", round),
			NewWorktree: true,
		})
		if err != nil {
			t.Fatalf("CreateSession root1: %v", err)
		}
		root2, err := eng.CreateSession(protocol.SessionCreateParams{
			WorkspaceID: ws.ID,
			Provider:    protocol.ProviderPi,
			Title:       fmt.Sprintf("root2-%d", round),
			NewWorktree: true,
		})
		if err != nil {
			t.Fatalf("CreateSession root2: %v", err)
		}

		// Attach child sessions in opposite worktree order so both trees overlap on {wt1, wt2}.
		if _, err := eng.CreateSession(protocol.SessionCreateParams{
			WorkspaceID:     ws.ID,
			ParentSessionID: root1.ID,
			Provider:        protocol.ProviderPi,
			Title:           fmt.Sprintf("child1-%d", round),
			WorktreePath:    root2.CWD,
		}); err != nil {
			t.Fatalf("CreateSession child1: %v", err)
		}
		if _, err := eng.CreateSession(protocol.SessionCreateParams{
			WorkspaceID:     ws.ID,
			ParentSessionID: root2.ID,
			Provider:        protocol.ProviderPi,
			Title:           fmt.Sprintf("child2-%d", round),
			WorktreePath:    root1.CWD,
		}); err != nil {
			t.Fatalf("CreateSession child2: %v", err)
		}

		start := make(chan struct{})
		errs := make(chan error, 2)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, err := eng.DeleteSessionTree(root1.ID, root1.CWD, protocol.WorktreeKeep)
			errs <- err
		}()
		go func() {
			defer wg.Done()
			<-start
			_, err := eng.DeleteSessionTree(root2.ID, root2.CWD, protocol.WorktreeKeep)
			errs <- err
		}()
		close(start)

		done := make(chan struct{})
		go func() {
			wg.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatalf("round %d: concurrent DeleteSessionTree deadlocked", round)
		}
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("round %d: concurrent DeleteSessionTree error: %v", round, err)
			}
		}
	}
}

func TestWorktreeCleanupQueryCountAndDefaultBranchCache(t *testing.T) {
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

	if _, err := eng.SetWorktreeCleanupSettings(protocol.WorktreeCleanupSettings{
		DeleteOnSessionDelete: true,
		DeleteMerged:          true,
		DeleteInactive:        false,
		InactiveDays:          14,
		KeepDirtyWorktrees:    true,
	}); err != nil {
		t.Fatalf("SetWorktreeCleanupSettings: %v", err)
	}

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "Repo", RootPath: repo})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}

	// Create unrelated sessions to verify targeted lookups avoid O(W * S) full scans.
	for i := range 10 {
		if _, err := eng.CreateSession(protocol.SessionCreateParams{
			WorkspaceID: ws.ID,
			Provider:    protocol.ProviderPi,
			Title:       fmt.Sprintf("unrelated-%d", i),
		}); err != nil {
			t.Fatalf("CreateSession unrelated %d: %v", i, err)
		}
	}

	// Create 5 managed worktrees sharing the same repo, each with a merged commit.
	const numMerged = 5
	for i := range numMerged {
		sess, err := eng.CreateSession(protocol.SessionCreateParams{
			WorkspaceID: ws.ID,
			Provider:    protocol.ProviderPi,
			Title:       fmt.Sprintf("merged-%d", i),
			NewWorktree: true,
		})
		if err != nil {
			t.Fatalf("CreateSession merged %d: %v", i, err)
		}
		branch := runGitIn(t, sess.CWD, "symbolic-ref", "--short", "HEAD")
		file := filepath.Join(sess.CWD, fmt.Sprintf("merged-%d.txt", i))
		if err := os.WriteFile(file, []byte("ok\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGitIn(t, sess.CWD, "add", ".")
		runGitIn(t, sess.CWD, "commit", "-m", fmt.Sprintf("commit-%d", i))
		runGitIn(t, repo, "merge", "--no-ff", branch, "-m", fmt.Sprintf("merge-%d", i))
	}

	fullBefore := eng.cleanupFullRefScans.Load()
	targetedBefore := eng.cleanupTargetedRefScans.Load()
	defaultBranchBefore := eng.cleanupDefaultBranchLookups.Load()

	res, err := eng.runWorktreeCleanupAt(context.Background(), time.Now(), true)
	if err != nil {
		t.Fatalf("runWorktreeCleanupAt: %v", err)
	}
	if res.Removed != numMerged {
		t.Fatalf("Removed = %d, want %d (result=%+v)", res.Removed, numMerged, res)
	}

	fullDelta := eng.cleanupFullRefScans.Load() - fullBefore
	targetedDelta := eng.cleanupTargetedRefScans.Load() - targetedBefore
	defaultBranchDelta := eng.cleanupDefaultBranchLookups.Load() - defaultBranchBefore

	if fullDelta != 1 {
		t.Fatalf("full ListSessionLocationRefs scans = %d, want 1", fullDelta)
	}
	if targetedDelta != numMerged {
		t.Fatalf("targeted ListSessionLocationRefsByCWDs scans = %d, want %d", targetedDelta, numMerged)
	}
	if defaultBranchDelta != 1 {
		t.Fatalf("defaultBranchRef lookups for 1 shared repo = %d, want 1", defaultBranchDelta)
	}
}
