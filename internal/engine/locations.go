package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/google/uuid"
)

var ErrSessionLocation = errors.New("invalid conversation location")

// Worktrees lists existing checkouts on the Engine that owns the repository.
func (e *Engine) Worktrees(ctx context.Context, workspaceID string) ([]protocol.Worktree, error) {
	workspace, err := e.store.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	trees, err := worktrees(ctx, workspace.RootPath)
	if err != nil || len(trees) == 0 {
		return trees, err
	}
	refs, err := exec.CommandContext(ctx, "git", "-C", workspace.RootPath,
		"for-each-ref", "--format=%(refname:strip=2)", "refs/heads/").Output()
	if err != nil {
		return nil, fmt.Errorf("%w: cannot read Git branches", ErrSessionLocation)
	}
	trees[0].Branches = strings.Fields(string(refs))
	// Repositories without an origin still have usable worktrees.
	if origin, err := exec.CommandContext(ctx, "git", "-C", workspace.RootPath, "remote", "get-url", "origin").Output(); err == nil {
		trees[0].Repository = reviewRepository(strings.TrimSpace(string(origin)))
	}
	return trees, nil
}

func worktrees(ctx context.Context, root string) ([]protocol.Worktree, error) {
	cmd := exec.CommandContext(ctx, "git", "-C", root, "worktree", "list", "--porcelain", "-z")
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && strings.Contains(string(exit.Stderr), "not a git repository") {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: unable to list Git worktrees", ErrSessionLocation)
	}
	var trees []protocol.Worktree
	for _, entry := range strings.Split(string(out), "\x00\x00") {
		var tree protocol.Worktree
		for _, field := range strings.Split(entry, "\x00") {
			if hash, ok := strings.CutPrefix(field, "HEAD "); ok && strings.Trim(hash, "0") != "" {
				tree.Head = hash
			}
			if value, ok := strings.CutPrefix(field, "worktree "); ok {
				tree.Path = filepath.FromSlash(value)
			}
			if value, ok := strings.CutPrefix(field, "branch refs/heads/"); ok {
				tree.Branch = value
			}
		}
		// An unborn branch is reported by git worktree list with an all-zero
		// HEAD even though no ref exists yet and no checkout can be based on it.
		if tree.Head == "" {
			continue
		}
		if tree.Path != "" {
			if info, err := os.Stat(tree.Path); err == nil && info.IsDir() {
				trees = append(trees, tree)
			}
		}
	}
	return trees, nil
}

func (e *Engine) emptyHooksDir() (string, error) {
	dir := filepath.Join(e.dataDir, "empty-hooks")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

// Only a named local ref may change the project checkout. Git protects
// conflicting edits, ignored files and branches in use by other worktrees.
func (e *Engine) switchLocalBranch(ctx context.Context, root, ref string) error {
	name, ok := strings.CutPrefix(ref, "refs/heads/")
	if !ok || name == "" || strings.HasPrefix(name, "-") || name == "HEAD" {
		return ErrSessionLocation
	}
	hooks, err := e.emptyHooksDir()
	if err != nil {
		return err
	}
	git := func(args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "git", append([]string{"-C", root, "-c", "core.hooksPath=" + hooks, "-c", "core.fsmonitor=false"}, args...)...)
	}
	if err := git("show-ref", "--verify", "--quiet", ref).Run(); err != nil {
		return fmt.Errorf("%w: local branch unavailable", ErrSessionLocation)
	}
	if head, err := git("symbolic-ref", "--quiet", "HEAD").Output(); err == nil && strings.TrimSpace(string(head)) == ref {
		return nil
	}
	if err := git("switch", "--no-guess", "--no-overwrite-ignore", "--no-recurse-submodules", "--", name).Run(); err != nil {
		return fmt.Errorf("%w: cannot switch branch; check local changes and other worktrees", ErrSessionLocation)
	}
	return nil
}

func (e *Engine) createSessionAt(params protocol.SessionCreateParams, sharedScratchDir string) (protocol.Session, func(), error) {
	ctx, cancel := context.WithTimeout(e.baseCtx, 30*time.Second)
	defer cancel()
	localSwitch := !params.NewWorktree && params.WorktreeBase != ""
	if (params.WorktreePath != "" && (params.NewWorktree || localSwitch)) || (localSwitch && (params.WorkspaceID == "" || params.ParentSessionID != "")) {
		return protocol.Session{}, nil, ErrSessionLocation
	}
	if params.WorkspaceID == "" {
		if params.NewWorktree || params.WorktreePath != "" {
			return protocol.Session{}, nil, ErrSessionLocation
		}
		root := filepath.Join(e.dataDir, "scratch")
		if err := os.MkdirAll(root, 0o700); err != nil {
			return protocol.Session{}, nil, err
		}
		if sharedScratchDir != "" {
			canonicalRoot, err := filepath.EvalSymlinks(root)
			if err != nil {
				return protocol.Session{}, nil, err
			}
			canonicalShared, err := filepath.EvalSymlinks(sharedScratchDir)
			if err != nil {
				return protocol.Session{}, nil, fmt.Errorf("%w: scratch directory no longer exists", ErrSessionLocation)
			}
			info, err := os.Stat(canonicalShared)
			if err != nil || !info.IsDir() {
				return protocol.Session{}, nil, fmt.Errorf("%w: scratch directory no longer exists", ErrSessionLocation)
			}
			rel, err := filepath.Rel(canonicalRoot, canonicalShared)
			if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return protocol.Session{}, nil, fmt.Errorf("%w: invalid scratch directory", ErrSessionLocation)
			}
			session, err := e.store.CreateSessionAt(params, canonicalShared, root)
			return session, nil, err
		}
		dir, err := os.MkdirTemp(root, "chat-")
		if err != nil {
			return protocol.Session{}, nil, err
		}
		cleanup := func() {
			_ = os.Remove(dir) // The folder is still empty before a turn starts.
		}
		session, err := e.store.CreateSessionAt(params, dir, root)
		if err != nil {
			cleanup()
			return protocol.Session{}, nil, err
		}
		return session, cleanup, nil
	}
	if !params.NewWorktree && params.WorktreePath == "" && !localSwitch {
		session, err := e.store.CreateSession(params)
		return session, nil, err
	}
	workspace, err := e.store.GetWorkspace(params.WorkspaceID)
	if err != nil {
		return protocol.Session{}, nil, err
	}
	if localSwitch {
		release, err := e.store.BeginCheckout(params.WorkspaceID)
		if err != nil {
			return protocol.Session{}, nil, err
		}
		defer release()
		if err := e.switchLocalBranch(ctx, workspace.RootPath, params.WorktreeBase); err != nil {
			return protocol.Session{}, nil, err
		}
		session, err := e.store.CreateSession(params)
		return session, nil, err
	}
	if params.WorktreePath != "" {
		unpin := e.pinWorktreePath(params.WorktreePath)
		defer unpin()
		path, err := registeredCheckout(ctx, workspace.RootPath, params.WorktreePath)
		if err != nil {
			return protocol.Session{}, nil, err
		}
		session, err := e.store.CreateSessionAt(params, path, "")
		return session, nil, err
	}

	base := params.WorktreeBase
	if base == "" {
		base = "HEAD"
	}
	commit, err := exec.CommandContext(ctx, "git", "-C", workspace.RootPath,
		"rev-parse", "--verify", "--end-of-options", base+"^{commit}").Output()
	if err != nil {
		return protocol.Session{}, nil, fmt.Errorf("%w: Git base must resolve to a commit", ErrSessionLocation)
	}
	root := filepath.Join(e.dataDir, "worktrees")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return protocol.Session{}, nil, err
	}
	name := uuid.NewString()
	dir := filepath.Join(root, name)
	unpin := e.pinWorktreePath(dir)
	defer unpin()
	branch := "shoal/" + name
	if params.ParentSessionID == "" {
		if cfg := e.loadWorkspaceWorktreeSettings(workspace.ID); cfg.BranchTemplate != "" {
			hint := strings.TrimSpace(params.BranchHint)
			if hint == "" {
				hint = params.Title
			}
			candidate := protocol.ExpandBranchTemplate(cfg.BranchTemplate, hint, name)
			if candidate != "" {
				branch = e.uniqueLocalBranch(ctx, workspace.RootPath, candidate, name)
			}
		}
	}
	var args []string
	var gitSafetyFlags []string
	if params.ParentSessionID != "" {
		hooksDir, err := e.emptyHooksDir()
		if err != nil {
			return protocol.Session{}, nil, err
		}
		// Never run untrusted repository hooks or fsmonitor during agent-initiated worktree creation.
		gitSafetyFlags = []string{"-c", "core.hooksPath=" + hooksDir, "-c", "core.fsmonitor=false"}
		args = append([]string{"-C", workspace.RootPath}, gitSafetyFlags...)
		// Read-only and approval-gated subagents get a detached checkout so they cannot
		// mutate refs/heads/ without explicit user approval.
		if params.PermissionMode == protocol.PermReadOnly || params.PermissionMode == protocol.PermAsk {
			branch = ""
			args = append(args, "worktree", "add", "--detach")
		} else {
			args = append(args, "worktree", "add", "-b", branch)
		}
	} else {
		args = []string{"-C", workspace.RootPath, "worktree", "add", "-b", branch}
	}
	cleanupWorktree := func() {
		cleanup, cancel := context.WithTimeout(e.baseCtx, 8*time.Second)
		defer cancel()
		rmArgs := append([]string{"-C", workspace.RootPath}, gitSafetyFlags...)
		rmArgs = append(rmArgs, "worktree", "remove", "--force", "--", dir)
		if exec.CommandContext(cleanup, "git", rmArgs...).Run() == nil && branch != "" {
			brArgs := append([]string{"-C", workspace.RootPath}, gitSafetyFlags...)
			brArgs = append(brArgs, "branch", "-d", "--", branch)
			_ = exec.CommandContext(cleanup, "git", brArgs...).Run()
		}
	}
	baseCommit := strings.TrimSpace(string(commit))
	args = append(args, "--", dir, baseCommit)
	if err := exec.CommandContext(ctx, "git", args...).Run(); err != nil {
		cleanupWorktree()
		return protocol.Session{}, nil, fmt.Errorf("%w: Git could not create the worktree", ErrSessionLocation)
	}
	if branch != "" && baseCommit != "" {
		cfgArgs := append([]string{"-C", workspace.RootPath}, gitSafetyFlags...)
		cfgArgs = append(cfgArgs, "config", "--local", "branch."+branch+".shoalBase", baseCommit)
		if err := exec.CommandContext(ctx, "git", cfgArgs...).Run(); err != nil {
			slog.Warn("failed to record shoalBase for worktree", "branch", branch, "error", err)
		}
	}
	canonicalDir, err := filepath.EvalSymlinks(dir)
	var session protocol.Session
	if err == nil {
		session, err = e.store.CreateSessionAt(params, canonicalDir, "")
	}
	if err != nil {
		cleanupWorktree()
		return protocol.Session{}, nil, err
	}
	return session, cleanupWorktree, nil
}

func (e *Engine) uniqueLocalBranch(ctx context.Context, repoRoot, candidate, fallbackID string) string {
	exists := func(name string) bool {
		return exec.CommandContext(ctx, "git", "-C", repoRoot, "show-ref", "--verify", "--quiet", "refs/heads/"+name).Run() == nil
	}
	if !exists(candidate) {
		return candidate
	}
	short := fallbackID
	if len(short) > 4 {
		short = short[:4]
	}
	suffixed := candidate + "-" + short
	if !exists(suffixed) {
		return suffixed
	}
	return "shoal/" + fallbackID
}

func (e *Engine) resolveWorktreeBaseLabel(workspaceID, worktreeBase string) string {
	if b, ok := strings.CutPrefix(worktreeBase, "refs/heads/"); ok && b != "" {
		return b
	}
	if worktreeBase != "" {
		if len(worktreeBase) > 8 {
			return worktreeBase[:8]
		}
		return worktreeBase
	}
	if ws, err := e.store.GetWorkspace(workspaceID); err == nil {
		if b := e.withBranch(protocol.Session{CWD: ws.RootPath}).Branch; b != "" {
			return b
		}
	}
	return "HEAD"
}

func (e *Engine) ensureSessionScratchDir(sessionID string) (string, error) {
	root := filepath.Join(e.dataDir, "scratch")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(root, "chat-")
	if err != nil {
		return "", err
	}
	if err := e.store.DetachSessionToScratch(sessionID, dir, root); err != nil {
		_ = os.Remove(dir)
		return "", err
	}
	return dir, nil
}

func (e *Engine) ensureExistingScratchDir(cwd string) error {
	root := filepath.Join(e.dataDir, "scratch")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return errors.New("scratch directory unavailable")
	}
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return errors.New("scratch directory unavailable")
	}
	within := func(base, target string) bool {
		rel, rerr := filepath.Rel(base, target)
		return rerr == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}

	cleanCWD := filepath.Clean(cwd)
	if info, statErr := os.Stat(cleanCWD); statErr == nil {
		if !info.IsDir() {
			return errors.New("scratch directory unavailable")
		}
		canonicalCWD, evalErr := filepath.EvalSymlinks(cleanCWD)
		if evalErr != nil || !within(canonicalRoot, canonicalCWD) {
			return errors.New("scratch directory unavailable")
		}
		return nil
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return errors.New("scratch directory unavailable")
	}

	// Only recreate missing directories whose resolved parent stays strictly inside
	// canonicalRoot (never follow a symlink inside scratch to create dirs outside).
	canonicalParent, pErr := filepath.EvalSymlinks(filepath.Dir(cleanCWD))
	if pErr != nil {
		return errors.New("scratch directory unavailable")
	}
	if canonicalParent != canonicalRoot && !within(canonicalRoot, canonicalParent) {
		return errors.New("scratch directory unavailable")
	}
	base := filepath.Base(cleanCWD)
	if base == "" || base == "." || base == ".." {
		return errors.New("scratch directory unavailable")
	}
	target := filepath.Join(canonicalParent, base)
	if !within(canonicalRoot, target) {
		return errors.New("scratch directory unavailable")
	}
	if _, lerr := os.Lstat(target); lerr == nil {
		return errors.New("scratch directory unavailable")
	}
	if err := os.Mkdir(target, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return errors.New("scratch directory unavailable")
	}
	return nil
}

func registeredCheckout(ctx context.Context, root, requested string) (string, error) {
	if !filepath.IsAbs(requested) {
		return "", fmt.Errorf("%w: checkout path must be absolute", ErrSessionLocation)
	}
	path, err := filepath.EvalSymlinks(requested)
	if err != nil || !filepath.IsAbs(path) {
		return "", fmt.Errorf("%w: checkout no longer exists", ErrSessionLocation)
	}
	checkouts, err := worktrees(ctx, root)
	if err != nil {
		return "", err
	}
	var targetKey string
	for _, checkout := range checkouts {
		if sameHostPath(checkout.Path, requested) || sameHostPath(checkout.Path, path) {
			return checkout.Path, nil
		}
		if targetKey == "" {
			targetKey = canonicalPathKey(path)
		}
		if canonicalPathKey(checkout.Path) == targetKey {
			return checkout.Path, nil
		}
	}
	return "", fmt.Errorf("%w: checkout no longer exists", ErrSessionLocation)
}

func reviewRepository(remote string) string {
	if strings.HasPrefix(remote, "git@") {
		remote = "ssh://" + strings.Replace(remote, ":", "/", 1)
	}
	u, err := url.Parse(remote)
	if err != nil || u.Scheme != "https" && u.Scheme != "ssh" || u.Port() != "" || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	repo := strings.ToLower(u.Hostname()) + strings.TrimSuffix(strings.TrimSuffix(u.Path, "/"), ".git")
	if protocol.ReviewURL(repo) == "" {
		return ""
	}
	return repo
}
