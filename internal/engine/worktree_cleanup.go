package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/storage"
)

const (
	worktreeCleanupMetaKey       = "worktree_cleanup_settings"
	defaultWorktreeSweepInitial  = 2 * time.Minute
	defaultWorktreeSweepInterval = 6 * time.Hour
	orphanWorktreeGracePeriod    = 5 * time.Minute
	liveSessionCloseWait         = 2 * time.Second
)

// WorktreeCleanupSettings returns this Engine's persisted worktree cleanup policy,
// falling back to safe defaults when none has been saved yet.
func (e *Engine) WorktreeCleanupSettings() (protocol.WorktreeCleanupSettings, error) {
	raw, err := e.store.GetHostMeta(worktreeCleanupMetaKey)
	if err != nil {
		return protocol.WorktreeCleanupSettings{}, err
	}
	if strings.TrimSpace(raw) == "" {
		return protocol.DefaultWorktreeCleanupSettings(), nil
	}
	cfg := protocol.DefaultWorktreeCleanupSettings()
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return protocol.DefaultWorktreeCleanupSettings(), nil
	}
	return cfg.Normalize(), nil
}

// SetWorktreeCleanupSettings validates and persists this Engine's worktree cleanup policy.
func (e *Engine) SetWorktreeCleanupSettings(cfg protocol.WorktreeCleanupSettings) (protocol.WorktreeCleanupSettings, error) {
	cfg = cfg.Normalize()
	data, err := json.Marshal(cfg)
	if err != nil {
		return protocol.WorktreeCleanupSettings{}, err
	}
	if err := e.store.SetHostMeta(worktreeCleanupMetaKey, string(data)); err != nil {
		return protocol.WorktreeCleanupSettings{}, err
	}
	return cfg, nil
}

// RunWorktreeCleanup scans Shoal-managed worktrees under dataDir/worktrees and removes
// eligible orphaned, merged, or inactive worktrees according to the Engine's cleanup settings.
func (e *Engine) RunWorktreeCleanup(ctx context.Context) (protocol.WorktreeCleanupResult, error) {
	if e.baseCtx.Err() != nil {
		return protocol.WorktreeCleanupResult{}, fmt.Errorf("engine is shutting down")
	}
	e.wg.Add(1)
	defer e.wg.Done()

	runCtx, cancel := context.WithTimeout(e.baseCtx, 2*time.Minute)
	defer cancel()
	stopCancel := context.AfterFunc(ctx, cancel)
	defer stopCancel()

	return e.runWorktreeCleanupAt(runCtx, time.Now(), true)
}

func (e *Engine) pinWorktreePath(dir string) func() {
	key := canonicalPathKey(dir)
	if key == "" {
		return func() {}
	}
	e.pinMu.Lock()
	e.inFlightWorktrees[key]++
	e.pinMu.Unlock()
	unpinned := false
	return func() {
		if unpinned {
			return
		}
		unpinned = true
		e.pinMu.Lock()
		if n := e.inFlightWorktrees[key] - 1; n <= 0 {
			delete(e.inFlightWorktrees, key)
		} else {
			e.inFlightWorktrees[key] = n
		}
		e.pinMu.Unlock()
	}
}

func (e *Engine) isWorktreePinned(dir string) bool {
	key := canonicalPathKey(dir)
	if key == "" {
		return false
	}
	e.pinMu.Lock()
	defer e.pinMu.Unlock()
	return e.inFlightWorktrees[key] > 0
}

func (e *Engine) runWorktreeCleanupLoop() {
	defer e.wg.Done()
	initial := defaultWorktreeSweepInitial
	interval := e.worktreeSweepInterval
	if interval <= 0 {
		interval = defaultWorktreeSweepInterval
	}
	if interval < initial {
		initial = interval
	}
	timer := time.NewTimer(initial)
	defer timer.Stop()

	for {
		select {
		case <-e.baseCtx.Done():
			return
		case <-timer.C:
			sweepCtx, cancel := context.WithTimeout(e.baseCtx, 2*time.Minute)
			if _, err := e.runWorktreeCleanupAt(sweepCtx, time.Now(), false); err != nil && e.baseCtx.Err() == nil {
				slog.Warn("periodic worktree cleanup failed", "error", err)
			}
			cancel()
			timer.Reset(interval)
		}
	}
}

type cleanupReason uint8

const (
	cleanupNone cleanupReason = iota
	cleanupOrphaned
	cleanupMerged
	cleanupInactive
)

func (e *Engine) runWorktreeCleanupAt(ctx context.Context, now time.Time, manual bool) (protocol.WorktreeCleanupResult, error) {
	e.cleanupMu.Lock()
	defer e.cleanupMu.Unlock()

	if e.baseCtx.Err() != nil {
		return protocol.WorktreeCleanupResult{}, e.baseCtx.Err()
	}
	cfg, err := e.WorktreeCleanupSettings()
	if err != nil {
		return protocol.WorktreeCleanupResult{}, err
	}
	if !cfg.DeleteOnSessionDelete && !cfg.DeleteMerged && !cfg.DeleteInactive {
		return protocol.WorktreeCleanupResult{}, nil
	}

	root := filepath.Join(e.dataDir, "worktrees")
	entries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return protocol.WorktreeCleanupResult{}, nil
		}
		return protocol.WorktreeCleanupResult{}, err
	}

	refs, err := e.store.ListSessionLocationRefs()
	if err != nil {
		return protocol.WorktreeCleanupResult{}, err
	}
	refsByPath := indexSessionLocationRefs(refs)

	var result protocol.WorktreeCleanupResult
	prunedRepos := make(map[string]struct{})
	inactiveCutoff := now.Add(-time.Duration(cfg.InactiveDays) * 24 * time.Hour)

	for _, entry := range entries {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		if entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() {
			continue
		}
		candidate := filepath.Join(root, entry.Name())
		canonicalDir, wtName, ok := e.managedWorktreeDir(candidate)
		if !ok {
			continue
		}
		if e.isWorktreePinned(canonicalDir) {
			continue
		}

		dirKey := canonicalPathKey(canonicalDir)
		linked := refsByPath[dirKey]

		commonDir, gitDir, head, branch, gitOK := e.worktreeGitInfo(ctx, canonicalDir)
		if !gitOK {
			// Never recursively delete an unrecognized directory; only reap if already empty.
			if len(linked) == 0 && cfg.DeleteOnSessionDelete && !e.isWorktreePinned(canonicalDir) {
				if freshRefs, err := e.store.ListSessionLocationRefs(); err == nil && len(indexSessionLocationRefs(freshRefs)[dirKey]) == 0 {
					if os.Remove(canonicalDir) == nil {
						result.Removed++
					}
				}
			}
			continue
		}

		reason := cleanupNone
		switch {
		case len(linked) == 0 && cfg.DeleteOnSessionDelete:
			if !manual {
				if info, statErr := entry.Info(); statErr == nil && now.Sub(info.ModTime()) < orphanWorktreeGracePeriod {
					continue
				}
			}
			reason = cleanupOrphaned
		case cfg.DeleteMerged && e.isWorktreeMergedIntoDefault(ctx, commonDir, head, branch):
			reason = cleanupMerged
		case len(linked) > 0 && cfg.DeleteInactive:
			// Only remove inactive worktrees that are still on their managed shoal/<name> branch
			// or detached HEAD so a custom branch switched to in the Git panel is never silently dropped.
			if branch == "" || branch == "shoal/"+wtName {
				latest := latestSessionActivity(linked)
				if !latest.IsZero() && latest.Before(inactiveCutoff) {
					reason = cleanupInactive
				}
			}
		}
		if reason == cleanupNone {
			continue
		}

		// Re-query DB right before removal and close any idle hot subprocesses to prevent TOCTOU
		// races with concurrent CreateSession / StartTurn and avoid Windows directory handle locks.
		if e.isWorktreePinned(canonicalDir) {
			result.SkippedActive++
			continue
		}
		freshAll, err := e.store.ListSessionLocationRefs()
		if err != nil {
			return result, err
		}
		freshLinked := indexSessionLocationRefs(freshAll)[dirKey]
		if reason == cleanupOrphaned && len(freshLinked) > 0 {
			continue
		}
		if reason == cleanupInactive {
			latest := latestSessionActivity(freshLinked)
			if latest.IsZero() || !latest.Before(inactiveCutoff) {
				continue
			}
		}
		if hasActiveTurnRef(freshLinked) {
			result.SkippedActive++
			continue
		}

		dirty := e.isWorktreeDirty(ctx, canonicalDir, gitDir)
		// Never silently discard uncommitted work on merged/inactive sweeps;
		// KeepDirtyWorktrees=false only relaxes the guard for orphaned/deleted sessions.
		if dirty && (cfg.KeepDirtyWorktrees || reason != cleanupOrphaned) {
			result.SkippedDirty++
			continue
		}

		// Close any idle warm subprocesses bound to this worktree before removing the directory.
		if hadActive := e.closeIdleLiveSessions(sessionIDsOf(freshLinked)); hadActive {
			result.SkippedActive++
			continue
		}
		// Final pin check after releasing liveMu in case StartTurn/CreateSession raced in.
		if e.isWorktreePinned(canonicalDir) {
			result.SkippedActive++
			continue
		}

		if err := e.removeManagedWorktree(ctx, commonDir, canonicalDir, branch, head, reason); err != nil {
			slog.Warn("worktree cleanup removal skipped", "error", err)
			continue
		}
		prunedRepos[commonDir] = struct{}{}
		result.Removed++
	}

	for commonDir := range prunedRepos {
		e.pruneRepoWorktrees(ctx, commonDir)
	}
	return result, nil
}

// scheduleDeletedSessionCleanup removes Shoal-managed worktrees (and empty scratch dirs) belonging
// to a deleted session tree asynchronously under e.wg so DeleteSession never blocks UI or RPCs.
func (e *Engine) scheduleDeletedSessionCleanup(cwds []string, closedSessions []*liveSession) {
	if len(cwds) == 0 {
		return
	}
	hasCandidate := false
	for _, raw := range cwds {
		if raw == "" {
			continue
		}
		if _, _, ok := e.managedWorktreeDir(raw); ok {
			hasCandidate = true
			break
		}
		if _, ok := e.managedScratchDir(raw); ok {
			hasCandidate = true
			break
		}
	}
	if !hasCandidate {
		return
	}
	if e.baseCtx.Err() != nil {
		return
	}
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		waitLiveSessionsDone(closedSessions, liveSessionCloseWait)
		e.cleanupDeletedSessionCWDs(cwds)
	}()
}

// cleanupDeletedSessionCWDs removes Shoal-managed worktrees (and empty scratch dirs) that belonged
// to a deleted session tree and are no longer referenced by any remaining session.
func (e *Engine) cleanupDeletedSessionCWDs(cwds []string) {
	if len(cwds) == 0 || e.baseCtx.Err() != nil {
		return
	}
	e.cleanupMu.Lock()
	defer e.cleanupMu.Unlock()

	if e.baseCtx.Err() != nil {
		return
	}
	cfg, err := e.WorktreeCleanupSettings()
	if err != nil {
		return
	}
	refs, err := e.store.ListSessionLocationRefs()
	if err != nil {
		return
	}
	refsByPath := indexSessionLocationRefs(refs)

	ctx, cancel := context.WithTimeout(e.baseCtx, 15*time.Second)
	defer cancel()

	prunedRepos := make(map[string]struct{})
	seen := make(map[string]struct{}, len(cwds))
	for _, raw := range cwds {
		if raw == "" {
			continue
		}
		if canonicalScratch, ok := e.managedScratchDir(raw); ok {
			key := canonicalPathKey(canonicalScratch)
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			if len(refsByPath[key]) == 0 {
				// Only removes empty scratch directories; never deletes user files.
				_ = os.Remove(canonicalScratch)
			}
			continue
		}

		if !cfg.DeleteOnSessionDelete {
			continue
		}
		canonicalDir, _, ok := e.managedWorktreeDir(raw)
		if !ok {
			continue
		}
		key := canonicalPathKey(canonicalDir)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		if e.isWorktreePinned(canonicalDir) || len(refsByPath[key]) > 0 {
			continue
		}

		commonDir, gitDir, head, branch, gitOK := e.worktreeGitInfo(ctx, canonicalDir)
		if !gitOK {
			_ = os.Remove(canonicalDir)
			continue
		}
		if cfg.KeepDirtyWorktrees && e.isWorktreeDirty(ctx, canonicalDir, gitDir) {
			continue
		}
		// Re-check refs and pins right before removal.
		if e.isWorktreePinned(canonicalDir) {
			continue
		}
		if freshRefs, err := e.store.ListSessionLocationRefs(); err != nil || len(indexSessionLocationRefs(freshRefs)[key]) > 0 {
			continue
		}
		if err := e.removeManagedWorktree(ctx, commonDir, canonicalDir, branch, head, cleanupOrphaned); err != nil {
			slog.Warn("delete-session worktree cleanup skipped", "error", err)
			continue
		}
		prunedRepos[commonDir] = struct{}{}
	}
	for commonDir := range prunedRepos {
		e.pruneRepoWorktrees(ctx, commonDir)
	}
}

// ensureManagedWorktreeReady restores an inactive Shoal-managed worktree from its preserved
// branch (or detached HEAD for read-only/ask subagents) if the directory was previously cleaned up.
func (e *Engine) ensureManagedWorktreeReady(ctx context.Context, workspaceRoot string, sess protocol.Session) error {
	cwd := strings.TrimSpace(sess.CWD)
	if cwd == "" || strings.TrimSpace(workspaceRoot) == "" {
		return nil
	}
	cleanCWD := filepath.Clean(cwd)
	if info, err := os.Lstat(cleanCWD); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: session working directory cannot be a symlink", ErrSessionLocation)
		}
		if info.IsDir() {
			return nil
		}
		return fmt.Errorf("%w: session working directory is not a directory", ErrSessionLocation)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	name, targetDir, ok := e.managedWorktreeTarget(cleanCWD)
	if !ok {
		return nil
	}

	e.cleanupMu.Lock()
	defer e.cleanupMu.Unlock()

	if info, err := os.Lstat(targetDir); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("%w: invalid managed worktree path", ErrSessionLocation)
		}
		return nil
	}
	hooks, err := e.emptyHooksDir()
	if err != nil {
		return err
	}
	gitCmd := func(args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", workspaceRoot, "-c", "core.hooksPath=" + hooks, "-c", "core.fsmonitor=false"}, args...)...)
		cmd.Env = append(os.Environ(), "LC_ALL=C")
		return cmd
	}
	if err := os.MkdirAll(filepath.Dir(targetDir), 0o700); err != nil {
		return err
	}
	_ = gitCmd("worktree", "prune").Run()

	// Preserve read-only/approval-gated subagent isolation: never create or mutate refs/heads/.
	if sess.ParentSessionID != "" && (sess.PermissionMode == protocol.PermReadOnly || sess.PermissionMode == protocol.PermAsk) {
		headOut, err := gitCmd("rev-parse", "--verify", "HEAD^{commit}").Output()
		if err != nil {
			return fmt.Errorf("%w: worktree was cleaned up and repository HEAD is unavailable", ErrSessionLocation)
		}
		if err := gitCmd("worktree", "add", "--detach", "--", targetDir, strings.TrimSpace(string(headOut))).Run(); err != nil {
			return fmt.Errorf("%w: failed to recreate detached subagent worktree", ErrSessionLocation)
		}
		return nil
	}

	branch := "shoal/" + name
	ref := "refs/heads/" + branch
	if gitCmd("show-ref", "--verify", "--quiet", ref).Run() == nil {
		if err := gitCmd("worktree", "add", "--", targetDir, branch).Run(); err != nil {
			return fmt.Errorf("%w: failed to restore worktree for branch %s", ErrSessionLocation, branch)
		}
		return nil
	}
	// Branch was already merged and deleted: recreate a fresh checkout from HEAD so
	// the user can continue chatting in the existing session seamlessly.
	headOut, err := gitCmd("rev-parse", "--verify", "HEAD^{commit}").Output()
	if err != nil {
		return fmt.Errorf("%w: worktree was cleaned up and repository HEAD is unavailable", ErrSessionLocation)
	}
	baseCommit := strings.TrimSpace(string(headOut))
	if err := gitCmd("worktree", "add", "-b", branch, "--", targetDir, baseCommit).Run(); err != nil {
		return fmt.Errorf("%w: failed to recreate worktree from HEAD", ErrSessionLocation)
	}
	if baseCommit != "" {
		if err := gitCmd("config", "--local", "branch."+branch+".shoalBase", baseCommit).Run(); err != nil {
			slog.Warn("failed to record shoalBase for restored worktree", "branch", branch, "error", err)
		}
	}
	return nil
}

func (e *Engine) managedWorktreeTarget(dir string) (name, target string, ok bool) {
	clean := filepath.Clean(dir)
	parent := filepath.Dir(clean)
	base := filepath.Base(clean)
	if base == "" || base == "." || base == ".." || strings.ContainsAny(base, `/\`) {
		return "", "", false
	}
	canonicalDataDir, err := filepath.EvalSymlinks(e.dataDir)
	if err != nil {
		canonicalDataDir = filepath.Clean(e.dataDir)
	}
	expectedRoot := filepath.Join(canonicalDataDir, "worktrees")
	if resolvedRoot, err := filepath.EvalSymlinks(expectedRoot); err == nil {
		expectedRoot = resolvedRoot
	}
	canonicalParent := parent
	if resolvedParent, err := filepath.EvalSymlinks(parent); err == nil {
		canonicalParent = resolvedParent
	} else {
		// Parent may not exist yet if worktrees/ was removed; resolve its parent (dataDir) instead.
		if resolvedGrand, err2 := filepath.EvalSymlinks(filepath.Dir(parent)); err2 == nil {
			canonicalParent = filepath.Join(resolvedGrand, filepath.Base(parent))
		}
	}
	if !sameHostPath(canonicalParent, expectedRoot) {
		return "", "", false
	}
	return base, filepath.Join(expectedRoot, base), true
}

func (e *Engine) managedWorktreeDir(dir string) (canonicalDir, name string, ok bool) {
	clean := filepath.Clean(dir)
	root := filepath.Join(e.dataDir, "worktrees")
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", "", false
	}
	info, err := os.Lstat(clean)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", "", false
	}
	canonicalDir, err = filepath.EvalSymlinks(clean)
	if err != nil {
		return "", "", false
	}
	if !sameHostPath(filepath.Dir(canonicalDir), canonicalRoot) {
		return "", "", false
	}
	base := filepath.Base(canonicalDir)
	if base == "" || base == "." || base == ".." || strings.ContainsAny(base, `/\`) {
		return "", "", false
	}
	return canonicalDir, base, true
}

func (e *Engine) managedScratchDir(dir string) (string, bool) {
	clean := filepath.Clean(dir)
	root := filepath.Join(e.dataDir, "scratch")
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", false
	}
	info, err := os.Lstat(clean)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", false
	}
	canonicalDir, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return "", false
	}
	if !sameHostPath(filepath.Dir(canonicalDir), canonicalRoot) {
		return "", false
	}
	base := filepath.Base(canonicalDir)
	if !strings.HasPrefix(base, "chat-") || strings.ContainsAny(base, `/\`) {
		return "", false
	}
	return canonicalDir, true
}

func (e *Engine) safeGitCmd(ctx context.Context, args ...string) (*exec.Cmd, error) {
	hooks, err := e.emptyHooksDir()
	if err != nil {
		return nil, err
	}
	full := append([]string{"-c", "core.hooksPath=" + hooks, "-c", "core.fsmonitor=false"}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	return cmd, nil
}

func (e *Engine) worktreeGitInfo(ctx context.Context, wtDir string) (commonDir, gitDir, head, branch string, ok bool) {
	// A linked Git worktree always has a regular .git gitfile (never a directory or missing).
	dotGitInfo, err := os.Lstat(filepath.Join(wtDir, ".git"))
	if err != nil || !dotGitInfo.Mode().IsRegular() {
		return "", "", "", "", false
	}
	ceiling := "GIT_CEILING_DIRECTORIES=" + filepath.Dir(wtDir)
	gitWithCeiling := func(args ...string) (*exec.Cmd, error) {
		cmd, err := e.safeGitCmd(ctx, args...)
		if err != nil {
			return nil, err
		}
		cmd.Env = append(cmd.Env, ceiling)
		return cmd, nil
	}

	resolveRevParse := func(flag string) (string, bool) {
		cmd, err := gitWithCeiling("-C", wtDir, "rev-parse", "--path-format=absolute", flag)
		if err != nil {
			return "", false
		}
		out, err := cmd.Output()
		if err != nil {
			// Older Git fallback (< 2.31) without --path-format=absolute.
			cmd2, err2 := gitWithCeiling("-C", wtDir, "rev-parse", flag)
			if err2 != nil {
				return "", false
			}
			out, err = cmd2.Output()
			if err != nil {
				return "", false
			}
		}
		val := strings.TrimSpace(string(out))
		if val == "" {
			return "", false
		}
		if !filepath.IsAbs(val) {
			val = filepath.Join(wtDir, val)
		}
		return filepath.Clean(val), true
	}

	topLevel, ok := resolveRevParse("--show-toplevel")
	if !ok || canonicalPathKey(topLevel) != canonicalPathKey(wtDir) {
		return "", "", "", "", false
	}
	gitDir, ok = resolveRevParse("--git-dir")
	if !ok {
		return "", "", "", "", false
	}
	commonDir, ok = resolveRevParse("--git-common-dir")
	if !ok {
		return "", "", "", "", false
	}
	// Linked worktree git-dir (.git/worktrees/<name>) must be distinct from git-common-dir (.git).
	if canonicalPathKey(gitDir) == canonicalPathKey(commonDir) {
		return "", "", "", "", false
	}
	if info, err := os.Stat(commonDir); err != nil || !info.IsDir() {
		return "", "", "", "", false
	}

	if headCmd, err := gitWithCeiling("-C", wtDir, "rev-parse", "--verify", "HEAD"); err == nil {
		if hOut, err := headCmd.Output(); err == nil {
			head = strings.TrimSpace(string(hOut))
		}
	}
	if brCmd, err := gitWithCeiling("-C", wtDir, "symbolic-ref", "--quiet", "--short", "HEAD"); err == nil {
		if bOut, err := brCmd.Output(); err == nil {
			branch = strings.TrimSpace(string(bOut))
		}
	}
	return commonDir, gitDir, head, branch, true
}

func (e *Engine) isWorktreeDirty(ctx context.Context, wtDir, gitDir string) bool {
	// Treat in-progress merge, rebase, cherry-pick, or revert operations as dirty.
	for _, marker := range []string{"MERGE_HEAD", "REBASE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply"} {
		if _, err := os.Lstat(filepath.Join(gitDir, marker)); err == nil {
			return true
		}
	}
	cmd, err := e.safeGitCmd(ctx, "-C", wtDir, "status", "--porcelain=v1", "--untracked-files=normal", "--ignore-submodules=none")
	if err != nil {
		return true
	}
	out, err := cmd.Output()
	if err != nil {
		// Fail-safe: treat unreadable Git status as dirty so local changes are never destroyed.
		return true
	}
	return len(bytes.TrimSpace(out)) > 0
}

func (e *Engine) defaultBranchRef(ctx context.Context, commonDir string) (ref, short string) {
	if cmd, err := e.safeGitCmd(ctx, "--git-dir", commonDir, "symbolic-ref", "--quiet", "refs/remotes/origin/HEAD"); err == nil {
		if out, err := cmd.Output(); err == nil {
			if r := strings.TrimSpace(string(out)); r != "" {
				if verify, err2 := e.safeGitCmd(ctx, "--git-dir", commonDir, "show-ref", "--verify", "--quiet", r); err2 == nil && verify.Run() == nil {
					return r, strings.TrimPrefix(r, "refs/remotes/origin/")
				}
			}
		}
	}
	candidates := []struct{ ref, short string }{
		{"refs/remotes/origin/main", "main"},
		{"refs/remotes/origin/master", "master"},
		{"refs/heads/main", "main"},
		{"refs/heads/master", "master"},
	}
	for _, c := range candidates {
		if cmd, err := e.safeGitCmd(ctx, "--git-dir", commonDir, "show-ref", "--verify", "--quiet", c.ref); err == nil && cmd.Run() == nil {
			return c.ref, c.short
		}
	}
	return "", ""
}

func (e *Engine) recordedShoalBase(ctx context.Context, commonDir, branch string) string {
	if branch == "" {
		return ""
	}
	cmd, err := e.safeGitCmd(ctx, "--git-dir", commonDir, "config", "--local", "--get", "branch."+branch+".shoalBase")
	if err != nil {
		return ""
	}
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func (e *Engine) isWorktreeMergedIntoDefault(ctx context.Context, commonDir, head, branch string) bool {
	// Strictly fail-closed: only Shoal-managed branches with a recorded base commit and at least
	// one new commit since creation can be considered merged into the default branch.
	if head == "" || !strings.HasPrefix(branch, "shoal/") {
		return false
	}
	base := e.recordedShoalBase(ctx, commonDir, branch)
	if base == "" || base == head {
		return false
	}
	defaultRef, defaultShort := e.defaultBranchRef(ctx, commonDir)
	if defaultRef == "" || branch == defaultShort {
		return false
	}
	cmd, err := e.safeGitCmd(ctx, "--git-dir", commonDir, "merge-base", "--is-ancestor", "--", head, defaultRef)
	if err != nil {
		return false
	}
	return cmd.Run() == nil
}

func (e *Engine) removeManagedWorktree(ctx context.Context, commonDir, wtDir, branch, verifiedHead string, reason cleanupReason) error {
	rmCmd, err := e.safeGitCmd(ctx, "--git-dir", commonDir, "worktree", "remove", "--force", "--", wtDir)
	if err != nil {
		return err
	}
	if out, err := rmCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git worktree remove failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	if reason == cleanupInactive || !strings.HasPrefix(branch, "shoal/") {
		return nil
	}
	if reason == cleanupMerged && verifiedHead != "" {
		// Re-verify the branch still points at the verified-merged commit before deleting with -D
		// (handles detached/JJ main checkouts where `branch -d` only checks against main HEAD).
		if tipCmd, err := e.safeGitCmd(ctx, "--git-dir", commonDir, "rev-parse", "--verify", "refs/heads/"+branch); err == nil {
			if out, err := tipCmd.Output(); err == nil && strings.TrimSpace(string(out)) == verifiedHead {
				if brCmd, err := e.safeGitCmd(ctx, "--git-dir", commonDir, "branch", "-D", "--", branch); err == nil {
					_ = brCmd.Run()
				}
				return nil
			}
		}
	}
	// Safe delete (-d): removes merged/unmodified Shoal branches while preserving any unmerged commits.
	if brCmd, err := e.safeGitCmd(ctx, "--git-dir", commonDir, "branch", "-d", "--", branch); err == nil {
		_ = brCmd.Run()
	}
	return nil
}

func (e *Engine) pruneRepoWorktrees(ctx context.Context, commonDir string) {
	if cmd, err := e.safeGitCmd(ctx, "--git-dir", commonDir, "worktree", "prune"); err == nil {
		_ = cmd.Run()
	}
}

// closeIdleLiveSessions detaches and closes warm idle provider subprocesses for sessionIDs.
// If any listed session currently has an active turn, nothing is closed and hadActive is true.
func (e *Engine) closeIdleLiveSessions(sessionIDs []string) (hadActive bool) {
	if len(sessionIDs) == 0 {
		return false
	}
	var toClose []*liveSession
	e.liveMu.Lock()
	for _, id := range sessionIDs {
		ls := e.live[id]
		if ls == nil {
			continue
		}
		ls.mu.Lock()
		active := ls.activeTurnID != ""
		ls.mu.Unlock()
		if active {
			e.liveMu.Unlock()
			return true
		}
		toClose = append(toClose, ls)
	}
	for _, ls := range toClose {
		delete(e.live, ls.sessionID)
	}
	e.liveMu.Unlock()

	for _, ls := range toClose {
		if ls.providerSess != nil {
			_ = ls.providerSess.Close()
		}
	}
	waitLiveSessionsDone(toClose, liveSessionCloseWait)
	return false
}

func waitLiveSessionsDone(sessions []*liveSession, timeout time.Duration) {
	if len(sessions) == 0 {
		return
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for _, ls := range sessions {
		if ls == nil || ls.done == nil {
			continue
		}
		select {
		case <-ls.done:
		case <-timer.C:
			return
		}
	}
}

func sameHostPath(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

func canonicalPathKey(p string) string {
	clean := filepath.Clean(strings.TrimSpace(p))
	if clean == "" || clean == "." {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		clean = resolved
	}
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return strings.ToLower(clean)
	}
	return clean
}

func indexSessionLocationRefs(refs []storage.SessionLocationRef) map[string][]storage.SessionLocationRef {
	byPath := make(map[string][]storage.SessionLocationRef, len(refs))
	for _, r := range refs {
		k := canonicalPathKey(r.CWD)
		if k == "" {
			continue
		}
		byPath[k] = append(byPath[k], r)
	}
	return byPath
}

func hasActiveTurnRef(refs []storage.SessionLocationRef) bool {
	for _, r := range refs {
		if r.Active {
			return true
		}
	}
	return false
}

func sessionIDsOf(refs []storage.SessionLocationRef) []string {
	ids := make([]string, 0, len(refs))
	for _, r := range refs {
		ids = append(ids, r.SessionID)
	}
	return ids
}

func latestSessionActivity(refs []storage.SessionLocationRef) time.Time {
	var latest time.Time
	for _, r := range refs {
		if r.UpdatedAt.After(latest) {
			latest = r.UpdatedAt
		}
	}
	return latest
}
