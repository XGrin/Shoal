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
	"slices"
	"strings"
	"sync"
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

type worktreeLockEntry struct {
	mu   sync.Mutex
	refs int
}

// worktreeLockTable serializes cleanup and interactive operations per canonical
// worktree path without blocking unrelated worktrees. Unused entries are evicted
// when their reference count drops to zero.
type worktreeLockTable struct {
	mu      sync.Mutex
	entries map[string]*worktreeLockEntry
}

func (t *worktreeLockTable) lockKey(key string) func() {
	if key == "" {
		return func() {}
	}
	t.mu.Lock()
	if t.entries == nil {
		t.entries = make(map[string]*worktreeLockEntry)
	}
	entry := t.entries[key]
	if entry == nil {
		entry = &worktreeLockEntry{}
		t.entries[key] = entry
	}
	entry.refs++
	t.mu.Unlock()

	entry.mu.Lock()
	var once sync.Once
	return func() {
		once.Do(func() {
			entry.mu.Unlock()
			t.mu.Lock()
			entry.refs--
			if entry.refs == 0 {
				delete(t.entries, key)
			}
			t.mu.Unlock()
		})
	}
}

func (t *worktreeLockTable) lockPath(dir string) func() {
	return t.lockKey(canonicalPathKey(dir))
}

// lockPaths acquires per-path locks for all distinct canonical keys in
// deterministic lexicographical order to prevent deadlocks when multiple
// operations touch overlapping worktree sets.
func (t *worktreeLockTable) lockPaths(dirs []string) func() {
	keys := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		if key := canonicalPathKey(dir); key != "" {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return func() {}
	}
	slices.Sort(keys)
	keys = slices.Compact(keys)

	unlocks := make([]func(), 0, len(keys))
	for _, key := range keys {
		unlocks = append(unlocks, t.lockKey(key))
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			for i := len(unlocks) - 1; i >= 0; i-- {
				unlocks[i]()
			}
		})
	}
}

type cachedDefaultBranch struct {
	ref   string
	short string
}

func (e *Engine) listAllSessionLocationRefs() ([]storage.SessionLocationRef, error) {
	e.cleanupFullRefScans.Add(1)
	return e.store.ListSessionLocationRefs()
}

func (e *Engine) sessionLocationRefsForPath(canonicalDir string, aliases ...string) ([]storage.SessionLocationRef, error) {
	paths := make([]string, 0, 1+len(aliases))
	if trimmed := strings.TrimSpace(canonicalDir); trimmed != "" {
		paths = append(paths, trimmed)
		if clean := filepath.Clean(trimmed); clean != trimmed && clean != "." {
			paths = append(paths, clean)
		}
	}
	for _, alias := range aliases {
		if trimmed := strings.TrimSpace(alias); trimmed != "" {
			paths = append(paths, trimmed)
			if clean := filepath.Clean(trimmed); clean != trimmed && clean != "." {
				paths = append(paths, clean)
			}
		}
	}
	e.cleanupTargetedRefScans.Add(1)
	return e.store.ListSessionLocationRefsByCWDs(paths)
}

func (e *Engine) runWorktreeCleanupAt(ctx context.Context, now time.Time, manual bool) (protocol.WorktreeCleanupResult, error) {
	if !e.cleanupSweepMu.TryLock() {
		return protocol.WorktreeCleanupResult{}, nil
	}
	defer e.cleanupSweepMu.Unlock()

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

	refs, err := e.listAllSessionLocationRefs()
	if err != nil {
		return protocol.WorktreeCleanupResult{}, err
	}
	refsByPath := indexSessionLocationRefs(refs)

	var result protocol.WorktreeCleanupResult
	prunedRepos := make(map[string]struct{})
	defaultBranchCache := make(map[string]cachedDefaultBranch)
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

		prunedCommonDir, err := e.processWorktreeCleanupCandidate(
			ctx, now, manual, cfg, inactiveCutoff,
			entry, candidate, canonicalDir, wtName, linked,
			defaultBranchCache, &result,
		)
		if err != nil {
			return result, err
		}
		if prunedCommonDir != "" {
			prunedRepos[prunedCommonDir] = struct{}{}
		}
	}

	for commonDir := range prunedRepos {
		e.pruneRepoWorktrees(ctx, commonDir)
	}
	return result, nil
}

func (e *Engine) processWorktreeCleanupCandidate(
	ctx context.Context,
	now time.Time,
	manual bool,
	cfg protocol.WorktreeCleanupSettings,
	inactiveCutoff time.Time,
	entry os.DirEntry,
	candidate, canonicalDir, wtName string,
	linked []storage.SessionLocationRef,
	defaultBranchCache map[string]cachedDefaultBranch,
	result *protocol.WorktreeCleanupResult,
) (string, error) {
	unlock := e.worktreeLocks.lockPath(canonicalDir)
	defer unlock()

	if e.onCleanupWorktree != nil {
		e.onCleanupWorktree(canonicalDir)
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if e.isWorktreePinned(canonicalDir) {
		return "", nil
	}

	refAliases := make([]string, 0, 1+len(linked))
	refAliases = append(refAliases, candidate)
	for _, r := range linked {
		refAliases = append(refAliases, r.CWD)
	}

	commonDir, gitDir, head, branch, gitOK := e.worktreeGitInfo(ctx, canonicalDir)
	if !gitOK {
		// Never recursively delete an unrecognized directory; only reap if already empty.
		if len(linked) == 0 && cfg.DeleteOnSessionDelete && !e.isWorktreePinned(canonicalDir) {
			if freshRefs, err := e.sessionLocationRefsForPath(canonicalDir, refAliases...); err == nil && len(freshRefs) == 0 {
				if os.Remove(canonicalDir) == nil {
					result.Removed++
				}
			}
		}
		return "", nil
	}
	if e.isWorktreeKept(gitDir) {
		return "", nil
	}

	reason := cleanupNone
	switch {
	case len(linked) == 0 && cfg.DeleteOnSessionDelete:
		if !manual {
			if info, statErr := entry.Info(); statErr == nil && now.Sub(info.ModTime()) < orphanWorktreeGracePeriod {
				return "", nil
			}
		}
		reason = cleanupOrphaned
	case cfg.DeleteMerged && e.isWorktreeMergedIntoDefault(ctx, commonDir, head, branch, defaultBranchCache):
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
		return "", nil
	}

	// Re-query DB right before removal and close any idle hot subprocesses to prevent TOCTOU
	// races with concurrent CreateSession / StartTurn and avoid Windows directory handle locks.
	if e.isWorktreePinned(canonicalDir) {
		result.SkippedActive++
		return "", nil
	}
	freshLinked, err := e.sessionLocationRefsForPath(canonicalDir, refAliases...)
	if err != nil {
		return "", err
	}
	if reason == cleanupOrphaned && len(freshLinked) > 0 {
		return "", nil
	}
	if reason == cleanupInactive {
		latest := latestSessionActivity(freshLinked)
		if latest.IsZero() || !latest.Before(inactiveCutoff) {
			return "", nil
		}
	}
	if hasActiveTurnRef(freshLinked) {
		result.SkippedActive++
		return "", nil
	}

	dirty := e.isWorktreeDirty(ctx, canonicalDir, gitDir)
	// Never silently discard uncommitted work on merged/inactive sweeps;
	// KeepDirtyWorktrees=false only relaxes the guard for orphaned/deleted sessions.
	if dirty && (cfg.KeepDirtyWorktrees || reason != cleanupOrphaned) {
		result.SkippedDirty++
		return "", nil
	}

	// Close any idle warm subprocesses bound to this worktree before removing the directory.
	if hadActive := e.closeIdleLiveSessions(sessionIDsOf(freshLinked)); hadActive {
		result.SkippedActive++
		return "", nil
	}
	// Final pin check after releasing liveMu in case StartTurn/CreateSession raced in.
	if e.isWorktreePinned(canonicalDir) {
		result.SkippedActive++
		return "", nil
	}

	if err := e.removeManagedWorktree(ctx, commonDir, canonicalDir, branch, head, reason); err != nil {
		slog.Warn("worktree cleanup removal skipped", "error", err)
		return "", nil
	}
	result.Removed++
	return commonDir, nil
}

// scheduleDeletedSessionCleanup removes Shoal-managed worktrees (and empty scratch dirs) belonging
// to a deleted session tree asynchronously under e.wg so DeleteSession never blocks UI or RPCs.
// With worktrees false the worktrees were already handled as the user chose, and only
// empty scratch dirs are reaped.
func (e *Engine) scheduleDeletedSessionCleanup(cwds []string, closedSessions []*liveSession, worktrees bool) {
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
		e.cleanupDeletedSessionCWDs(cwds, worktrees)
	}()
}

// cleanupDeletedSessionCWDs removes Shoal-managed worktrees (and empty scratch dirs) that belonged
// to a deleted session tree and are no longer referenced by any remaining session, by the
// cleanup settings. With worktrees false it only reaps empty scratch dirs.
func (e *Engine) cleanupDeletedSessionCWDs(cwds []string, worktrees bool) {
	if len(cwds) == 0 || e.baseCtx.Err() != nil {
		return
	}
	cfg, err := e.WorktreeCleanupSettings()
	if err != nil {
		return
	}

	ctx, cancel := context.WithTimeout(e.baseCtx, 15*time.Second)
	defer cancel()

	prunedRepos := make(map[string]struct{})
	seen := make(map[string]struct{}, len(cwds))
	for _, raw := range cwds {
		if raw == "" || ctx.Err() != nil {
			continue
		}
		if canonicalScratch, ok := e.managedScratchDir(raw); ok {
			key := canonicalPathKey(canonicalScratch)
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			func() {
				unlock := e.worktreeLocks.lockKey(key)
				defer unlock()
				if refs, err := e.sessionLocationRefsForPath(canonicalScratch, raw); err == nil && len(refs) == 0 {
					// Only removes empty scratch directories; never deletes user files.
					_ = os.Remove(canonicalScratch)
				}
			}()
			continue
		}

		if !worktrees || !cfg.DeleteOnSessionDelete {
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
		if commonDir := e.cleanupDeletedWorktreeCandidate(ctx, cfg, key, canonicalDir, raw); commonDir != "" {
			prunedRepos[commonDir] = struct{}{}
		}
	}
	for commonDir := range prunedRepos {
		e.pruneRepoWorktrees(ctx, commonDir)
	}
}

func (e *Engine) cleanupDeletedWorktreeCandidate(ctx context.Context, cfg protocol.WorktreeCleanupSettings, key, canonicalDir, raw string) string {
	unlock := e.worktreeLocks.lockKey(key)
	defer unlock()

	if ctx.Err() != nil || e.isWorktreePinned(canonicalDir) {
		return ""
	}
	if refs, err := e.sessionLocationRefsForPath(canonicalDir, raw); err != nil || len(refs) > 0 {
		return ""
	}

	commonDir, gitDir, head, branch, gitOK := e.worktreeGitInfo(ctx, canonicalDir)
	if !gitOK {
		_ = os.Remove(canonicalDir)
		return ""
	}
	if e.isWorktreeKept(gitDir) {
		return ""
	}
	if cfg.KeepDirtyWorktrees && e.isWorktreeDirty(ctx, canonicalDir, gitDir) {
		return ""
	}
	// Re-check refs and pins right before removal.
	if e.isWorktreePinned(canonicalDir) {
		return ""
	}
	if freshRefs, err := e.sessionLocationRefsForPath(canonicalDir, raw); err != nil || len(freshRefs) > 0 {
		return ""
	}
	if err := e.removeManagedWorktree(ctx, commonDir, canonicalDir, branch, head, cleanupOrphaned); err != nil {
		slog.Warn("delete-session worktree cleanup skipped", "error", err)
		return ""
	}
	return commonDir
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

	unlock := e.worktreeLocks.lockPath(targetDir)
	defer unlock()
	if err := ctx.Err(); err != nil {
		return err
	}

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

// worktreeState is what the Engine could determine about a path as one of its
// managed worktrees. The sweeps only ever remove what they know to be managed, so
// a path that is certainly not managed is in no need of a keep; one that could not
// be determined may be, and is never promised anything.
type worktreeState uint8

const (
	worktreeUnmanaged worktreeState = iota // certainly not Shoal-managed: no cleanup touches it
	worktreeManaged                        // a Shoal-managed worktree
	worktreeUnknown                        // not determined: the path may still be managed
)

func (e *Engine) managedWorktreeDir(dir string) (canonicalDir, name string, ok bool) {
	canonicalDir, name, state := e.managedWorktreeState(dir)
	return canonicalDir, name, state == worktreeManaged
}

// managedWorktreeState tells whether dir is one of the Shoal-managed worktrees
// under the Engine's data directory. A missing path, a symlink, a file or a
// directory elsewhere is certainly not managed; a lookup that fails for any
// other reason, a directory that cannot be entered included, leaves the question
// open.
func (e *Engine) managedWorktreeState(dir string) (canonicalDir, name string, state worktreeState) {
	clean := filepath.Clean(dir)
	info, err := os.Lstat(clean)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", "", worktreeUnmanaged
		}
		return "", "", worktreeUnknown
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", "", worktreeUnmanaged
	}
	canonicalDir, err = filepath.EvalSymlinks(clean)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", "", worktreeUnmanaged
		}
		return "", "", worktreeUnknown
	}
	root := filepath.Join(e.dataDir, "worktrees")
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", "", worktreeUnmanaged
		}
		return "", "", worktreeUnknown
	}
	if !sameHostPath(filepath.Dir(canonicalDir), canonicalRoot) {
		return "", "", worktreeUnmanaged
	}
	base := filepath.Base(canonicalDir)
	if base == "" || base == "." || base == ".." || strings.ContainsAny(base, `/\`) {
		return "", "", worktreeUnmanaged
	}
	return canonicalDir, base, worktreeManaged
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

	resolveRevParsePaths := func() (topLevel, gitDir, commonDir string, ok bool) {
		parse := func(out []byte) (string, string, string, bool) {
			trimmed := strings.TrimRight(string(out), "\r\n")
			lines := strings.Split(trimmed, "\n")
			if len(lines) != 3 {
				return "", "", "", false
			}
			for i := range lines {
				val := strings.TrimRight(lines[i], "\r")
				if val == "" {
					return "", "", "", false
				}
				if !filepath.IsAbs(val) {
					val = filepath.Join(wtDir, val)
				}
				lines[i] = filepath.Clean(val)
			}
			return lines[0], lines[1], lines[2], true
		}

		cmd, err := gitWithCeiling("-C", wtDir, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-dir", "--git-common-dir")
		if err != nil {
			return "", "", "", false
		}
		out, err := cmd.Output()
		if err != nil {
			// Older Git fallback (< 2.31) without --path-format=absolute.
			cmd2, err2 := gitWithCeiling("-C", wtDir, "rev-parse", "--show-toplevel", "--git-dir", "--git-common-dir")
			if err2 != nil {
				return "", "", "", false
			}
			out, err = cmd2.Output()
			if err != nil {
				return "", "", "", false
			}
		}
		return parse(out)
	}

	var topLevel string
	topLevel, gitDir, commonDir, ok = resolveRevParsePaths()
	if !ok || canonicalPathKey(topLevel) != canonicalPathKey(wtDir) {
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
	e.cleanupDefaultBranchLookups.Add(1)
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

func (e *Engine) cachedDefaultBranchRef(ctx context.Context, commonDir string, cache map[string]cachedDefaultBranch) (ref, short string) {
	if cache == nil {
		return e.defaultBranchRef(ctx, commonDir)
	}
	key := canonicalPathKey(commonDir)
	if entry, ok := cache[key]; ok {
		return entry.ref, entry.short
	}
	ref, short = e.defaultBranchRef(ctx, commonDir)
	cache[key] = cachedDefaultBranch{ref: ref, short: short}
	return ref, short
}

func (e *Engine) isWorktreeMergedIntoDefault(ctx context.Context, commonDir, head, branch string, defaultBranchCache map[string]cachedDefaultBranch) bool {
	// Strictly fail-closed: only Shoal-managed branches with a recorded base commit and at least
	// one new commit since creation can be considered merged into the default branch.
	if head == "" || !strings.HasPrefix(branch, "shoal/") {
		return false
	}
	base := e.recordedShoalBase(ctx, commonDir, branch)
	if base == "" || base == head {
		return false
	}
	defaultRef, defaultShort := e.cachedDefaultBranchRef(ctx, commonDir, defaultBranchCache)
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
	if err := e.removeWorktreeDir(ctx, commonDir, wtDir); err != nil {
		return err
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
	e.deleteMergedBranch(ctx, commonDir, branch)
	return nil
}

// removeWorktreeDir runs git worktree remove --force: the caller has confirmed that the
// worktree's uncommitted changes go with it.
func (e *Engine) removeWorktreeDir(ctx context.Context, commonDir, wtDir string) error {
	rmCmd, err := e.safeGitCmd(ctx, "--git-dir", commonDir, "worktree", "remove", "--force", "--", wtDir)
	if err != nil {
		return err
	}
	if out, err := rmCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git worktree remove failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// deleteMergedBranch runs git branch -d, which refuses a branch holding unmerged
// commits, and reports whether the branch is gone.
func (e *Engine) deleteMergedBranch(ctx context.Context, commonDir, branch string) bool {
	brCmd, err := e.safeGitCmd(ctx, "--git-dir", commonDir, "branch", "-d", "--", branch)
	if err != nil {
		return false
	}
	return brCmd.Run() == nil
}

// worktreeKeepMarker names the file in a linked worktree's Git directory that marks
// it as kept: the user chose to keep it when deleting its session, so no cleanup
// pass removes it. It lives in the repository's metadata, not the working tree.
const worktreeKeepMarker = "shoal-keep"

func (e *Engine) isWorktreeKept(gitDir string) bool {
	_, err := os.Lstat(filepath.Join(gitDir, worktreeKeepMarker))
	return err == nil
}

// keepWorktrees marks the Shoal-managed worktrees among paths as kept and reports
// each one. It returns the marks it wrote so that a delete failing afterwards can
// take them back; the first mark that cannot be written fails the call, which the
// caller runs before anything is deleted. A kept worktree is only ever reported
// once its keep is recorded: a path that is certainly not Shoal-managed is in no
// need of a mark, and a directory that certainly has no .git file is no worktree,
// which a sweep reaps only when empty. Anything that could not be determined, a
// path that may be managed or a .git that cannot be looked at, and a worktree Git
// will not read, may hold anything: failing to record its keep fails the call.
func (e *Engine) keepWorktrees(ctx context.Context, paths []string) (marks []string, kept []protocol.WorktreeRemoval, err error) {
	seen := make(map[string]struct{}, len(paths))
	for _, raw := range paths {
		canonicalDir, _, state := e.managedWorktreeState(raw)
		switch state {
		case worktreeUnmanaged:
			continue
		case worktreeUnknown:
			return marks, kept, fmt.Errorf("worktree %s: it could not be determined whether Shoal manages it, so keeping it could not be recorded", filepath.Clean(raw))
		}
		key := canonicalPathKey(canonicalDir)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		_, gitDir, _, _, gitOK := e.worktreeGitInfo(ctx, canonicalDir)
		if !gitOK {
			// Only a .git that is certainly absent makes this no worktree. Any other
			// failure to look at it, a directory that cannot be entered included, leaves
			// a worktree that may hold anything with its keep unrecorded.
			if _, err := os.Lstat(filepath.Join(canonicalDir, ".git")); errors.Is(err, os.ErrNotExist) {
				continue
			} else if err != nil {
				return marks, kept, fmt.Errorf("worktree %s: its .git could not be examined, so keeping it could not be recorded: %w", canonicalDir, err)
			}
			return marks, kept, fmt.Errorf("worktree %s: Git could not read it, so keeping it could not be recorded", canonicalDir)
		}
		if !e.isWorktreeKept(gitDir) {
			mark := filepath.Join(gitDir, worktreeKeepMarker)
			if err := os.WriteFile(mark, []byte("kept\n"), 0o644); err != nil {
				return marks, kept, fmt.Errorf("record keeping worktree %s: %w", canonicalDir, err)
			}
			marks = append(marks, mark)
		}
		kept = append(kept, protocol.WorktreeRemoval{Path: canonicalDir, Kept: true})
	}
	return marks, kept, nil
}

// removeDeletedWorktree removes one worktree of a deleted session tree, uncommitted
// changes included, as the user confirmed, and deletes its fully merged shoal/
// branch unless keepBranch is set. The caller must hold the worktree path lock for
// target. The pins and references are read right before the removal, as the cleanup
// sweep does: a session that began working in the worktree meanwhile, or a turn
// pinning it, keeps it, and a worktree that is not a checkout of the tree's project
// stays as well. Each case is reported.
func (e *Engine) removeDeletedWorktree(ctx context.Context, root, target string, keepBranch bool) protocol.WorktreeRemoval {
	dir := filepath.Clean(target)
	canonicalDir, _, managed := e.managedWorktreeDir(dir)
	if !managed {
		registered, err := registeredCheckout(ctx, root, dir)
		if err != nil {
			return protocol.WorktreeRemoval{Path: dir, Skipped: protocol.WorktreeSkipUnrelated}
		}
		canonicalDir = registered
	}
	removal := protocol.WorktreeRemoval{Path: canonicalDir}
	commonDir, _, _, branch, gitOK := e.worktreeGitInfo(ctx, canonicalDir)
	if !gitOK {
		// Never recursively delete an unrecognized directory; only reap if already empty.
		if os.Remove(canonicalDir) != nil {
			removal.Error = "not a Git worktree"
		}
		return removal
	}
	removal.Branch = branch
	if e.isWorktreePinned(canonicalDir) {
		removal.Skipped = protocol.WorktreeSkipPinned
		return removal
	}
	refs, err := e.sessionLocationRefsForPath(canonicalDir, dir)
	if err != nil {
		removal.Error = err.Error()
		return removal
	}
	if len(refs) > 0 {
		removal.Skipped = protocol.WorktreeSkipShared
		return removal
	}
	if err := e.removeWorktreeDir(ctx, commonDir, canonicalDir); err != nil {
		removal.Error = err.Error()
		return removal
	}
	removal.Removed = true
	if managed && !keepBranch && strings.HasPrefix(branch, "shoal/") && e.deleteMergedBranch(ctx, commonDir, branch) {
		removal.BranchDeleted = true
	}
	e.pruneRepoWorktrees(ctx, commonDir)
	return removal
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
	} else if errors.Is(err, os.ErrNotExist) {
		if resolvedParent, pErr := filepath.EvalSymlinks(filepath.Dir(clean)); pErr == nil {
			clean = filepath.Join(resolvedParent, filepath.Base(clean))
		}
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
