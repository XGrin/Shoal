package engine

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/storage"
)

func TestEngineConversationLocations(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
	}
	git("init")
	if trees, err := worktrees(context.Background(), root); err != nil || len(trees) != 0 {
		t.Fatalf("unborn checkout: %v %v", trees, err)
	}
	git("-c", "user.email=test@example.invalid", "-c", "user.name=Shoal Test", "commit", "--allow-empty", "-m", "base")
	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{&fakeAdapter{provider: protocol.ProviderPi}}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	scratch, err := eng.CreateSession(protocol.SessionCreateParams{Provider: protocol.ProviderPi})
	if err != nil || scratch.WorkspaceID != "" || !filepath.IsAbs(scratch.CWD) {
		t.Fatalf("projectless session=%+v err=%v", scratch, err)
	}
	if workspaces, err := eng.ListWorkspaces(); err != nil || len(workspaces) != 0 {
		t.Fatalf("scratch is not a registered project: %v %v", workspaces, err)
	}
	if info, err := os.Stat(scratch.CWD); err != nil || !info.IsDir() {
		t.Fatalf("missing scratch directory: %v", err)
	}

	workspace, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "Repository", RootPath: root})
	if err != nil {
		t.Fatal(err)
	}
	git("branch", "feature/checkout")
	isolated, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: workspace.ID, Provider: protocol.ProviderPi, NewWorktree: true, WorktreeBase: "refs/heads/feature/checkout"})
	if err != nil || isolated.CWD == "" || isolated.CWD == root {
		t.Fatalf("isolated session=%+v err=%v", isolated, err)
	}
	checkouts, err := eng.Worktrees(context.Background(), workspace.ID)
	if err != nil || len(checkouts) != 2 || !slices.Contains(checkouts[0].Branches, "feature/checkout") {
		t.Fatalf("worktrees=%+v err=%v", checkouts, err)
	}
	parent, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: workspace.ID, Provider: protocol.ProviderPi, PermissionMode: protocol.PermReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	child, err := eng.Delegate(context.Background(), "test", protocol.DelegateParams{ParentSessionID: parent.ID, Provider: protocol.ProviderPi, NewWorktree: true, Task: "Inspect the checkout"})
	if err != nil {
		t.Fatal(err)
	}
	if child.PermissionMode != protocol.PermReadOnly || child.CWD == parent.CWD || child.CWD == "" {
		t.Fatal("child must have a separate read-only checkout")
	}
	if branch, err := exec.Command("git", "-C", child.CWD, "branch", "--show-current").Output(); err != nil || len(branch) != 0 {
		t.Fatalf("expected detached checkout: %s %v", branch, err)
	}
	attached, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: workspace.ID, Provider: protocol.ProviderPi, WorktreePath: isolated.CWD})
	if err != nil || attached.CWD != isolated.CWD {
		t.Fatalf("attached session=%+v err=%v", attached, err)
	}
	got, err := eng.Store().GetSession(isolated.ID)
	if err != nil || got.CWD != isolated.CWD || got.WorkspaceID != workspace.ID {
		t.Fatalf("persisted session=%+v err=%v", got, err)
	}
}

func TestReviewRepository(t *testing.T) {
	for remote, want := range map[string]string{
		"git@github.com:owner/repo.git":             "github.com/owner/repo",
		"https://user@example.org/project/repo.git": "",
		"https://user@github.com/org/repo.git":      "github.com/org/repo",
		"https://github.com.evil.invalid/org/repo":  "",
		"ssh://git@gitlab.com/team/sub/repo.git":    "gitlab.com/team/sub/repo",
		"https://github.com/../project":             "",
		"file:///tmp/project":                       "",
	} {
		if got := reviewRepository(remote); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
}

func TestLocalBranchSession(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-b", "main")
	git("config", "user.name", "Test")
	git("config", "user.email", "test@example.invalid")
	file := filepath.Join(root, "tracked")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("base")
	git("add", "tracked")
	git("commit", "-m", "base")
	git("switch", "-c", "feature/test")
	write("feature")
	git("commit", "-am", "feature")
	git("switch", "main")
	e, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{&fakeAdapter{provider: protocol.ProviderPi}}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ws, err := e.AddWorkspace(protocol.WorkspaceAddParams{Name: "test", RootPath: root})
	if err != nil {
		t.Fatal(err)
	}
	p := protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi, WorktreeBase: "refs/heads/feature/test"}
	write("draft")
	if _, err = e.CreateSession(p); !errors.Is(err, ErrSessionLocation) {
		t.Fatalf("conflict: %v", err)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "draft" || git("branch", "--show-current") != "main" {
		t.Fatal("local changes lost")
	}
	write("base")
	p.NewWorktree = true
	isolated, err := e.CreateSession(p)
	if err != nil || git("branch", "--show-current") != "main" || git("rev-parse", "feature/test") != git("-C", isolated.CWD, "rev-parse", "HEAD") {
		t.Fatalf("isolated checkout: %v", err)
	}
	p.NewWorktree = false
	local, err := e.CreateSession(p)
	if err != nil || git("branch", "--show-current") != "feature/test" || local.WorkspaceID != ws.ID {
		t.Fatalf("local switch: %v", err)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "feature" {
		t.Fatal("wrong file content")
	}
	turn := protocol.TurnStartParams{SessionID: local.ID, Input: protocol.TurnInput{Text: "busy"}}
	release, err := e.store.BeginCheckout(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err = e.store.StartUserTurn("test", turn); !errors.Is(err, storage.ErrSessionBusy) {
		t.Fatalf("turn during switch: %v", err)
	}
	if _, err = e.CreateSession(p); !errors.Is(err, storage.ErrSessionBusy) {
		t.Fatalf("concurrent switch: %v", err)
	}
	release()
	git("worktree", "add", filepath.Join(t.TempDir(), "other"), "main")
	for _, ref := range []string{"refs/heads/main", "HEAD", "refs/tags/v1", "refs/heads/missing", "refs/heads/--detach", "refs/heads/-"} {
		p.WorktreeBase = ref
		if _, err = e.CreateSession(p); !errors.Is(err, ErrSessionLocation) || git("branch", "--show-current") != "feature/test" {
			t.Fatalf("unexpected switch for %q: %v", ref, err)
		}
	}
	git("branch", "free")
	if _, _, _, _, err = e.store.StartUserTurn("test", turn); err != nil {
		t.Fatal(err)
	}
	p.WorktreeBase = "refs/heads/free"
	if _, err = e.CreateSession(p); !errors.Is(err, storage.ErrSessionBusy) || git("branch", "--show-current") != "feature/test" {
		t.Fatalf("switch during turn: %v", err)
	}
}

func TestRemovedWorkspaceAndScratchSessionContinue(t *testing.T) {
	dataDir := t.TempDir()
	ad := &fakeAdapter{provider: protocol.ProviderCodex}
	eng, err := Open(Config{DataDir: dataDir, Adapters: []harness.Adapter{ad}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	waitDone := func(sessID string) {
		t.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			s, err := eng.Store().GetSession(sessID)
			if err == nil && s.ActiveTurnID == "" {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for turn in %s", sessID)
	}

	// 1. Removing a project must NOT silently detach its session into a scratch directory;
	// StartTurn must reject with ErrWorkspaceRemoved.
	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "TempProj", RootPath: t.TempDir()})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderCodex,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, err := eng.StartTurn(context.Background(), "test-client", protocol.TurnStartParams{
		SessionID: sess.ID,
		Input:     protocol.TurnInput{Text: "turn 1"},
	}); err != nil {
		t.Fatalf("StartTurn 1: %v", err)
	}
	waitDone(sess.ID)
	if err := eng.RemoveWorkspace(ws.ID); err != nil {
		t.Fatalf("RemoveWorkspace: %v", err)
	}
	if _, err := eng.StartTurn(context.Background(), "test-client", protocol.TurnStartParams{
		SessionID: sess.ID,
		Input:     protocol.TurnInput{Text: "turn 2 after workspace removal"},
	}); !errors.Is(err, ErrWorkspaceRemoved) {
		t.Fatalf("expected ErrWorkspaceRemoved after project removal, got %v", err)
	}
	snap, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID, ItemLimit: 20})
	if err != nil {
		t.Fatalf("GetSessionSnapshot: %v", err)
	}
	if snap.Session.WorkspaceID != ws.ID || snap.Session.CWD != "" {
		t.Fatalf("removed-workspace session must not be detached to scratch, got ws=%q cwd=%q", snap.Session.WorkspaceID, snap.Session.CWD)
	}

	// 2. Genuine no-project (scratch) session continues cleanly even if its scratch directory was deleted on disk.
	scratchSess, err := eng.CreateSession(protocol.SessionCreateParams{
		Provider: protocol.ProviderCodex,
	})
	if err != nil {
		t.Fatalf("CreateSession scratch: %v", err)
	}
	if err := os.RemoveAll(scratchSess.CWD); err != nil {
		t.Fatalf("RemoveAll scratch cwd: %v", err)
	}
	if _, err := eng.StartTurn(context.Background(), "test-client", protocol.TurnStartParams{
		SessionID: scratchSess.ID,
		Input:     protocol.TurnInput{Text: "turn in recreated scratch"},
	}); err != nil {
		t.Fatalf("StartTurn scratch: %v", err)
	}
	waitDone(scratchSess.ID)
	if info, err := os.Stat(scratchSess.CWD); err != nil || !info.IsDir() {
		t.Fatalf("expected genuine scratch dir recreated on turn: err=%v", err)
	}

	// 3. Symlink escape inside scratch/ and regular-file substitution must be rejected
	// without creating directories outside scratch or leaking raw host paths.
	outside := t.TempDir()
	scratchRoot := filepath.Join(dataDir, "scratch")
	escapeLink := filepath.Join(scratchRoot, "escape-link")
	if err := os.Symlink(outside, escapeLink); err != nil {
		t.Fatalf("Symlink: %v", err)
	}
	escapedSub := filepath.Join(escapeLink, "pwned")
	if err := eng.ensureExistingScratchDir(escapedSub); err == nil {
		t.Fatalf("expected symlink escape under scratch to be rejected")
	} else if strings.Contains(err.Error(), outside) || strings.Contains(err.Error(), escapeLink) {
		t.Fatalf("error must not leak host path: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(outside, "pwned")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("symlink escape created directory outside scratch: %v", statErr)
	}

	filePlaceholder := filepath.Join(scratchRoot, "chat-regular-file")
	if err := os.WriteFile(filePlaceholder, []byte("not-a-dir"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := eng.ensureExistingScratchDir(filePlaceholder); err == nil {
		t.Fatalf("expected regular file replacing scratch dir to be rejected")
	}
}

func TestRemoteBranchConversationLocations(t *testing.T) {
	originBare := t.TempDir()
	upstreamBare := t.TempDir()
	root := t.TempDir()
	runGit := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git -C %s %v: %v\n%s", dir, args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit(originBare, "init", "--bare")
	runGit(upstreamBare, "init", "--bare")
	runGit(root, "init", "-b", "main")
	runGit(root, "config", "user.name", "Shoal Test")
	runGit(root, "config", "user.email", "test@example.invalid")
	file := filepath.Join(root, "demo.txt")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("base\n")
	runGit(root, "add", "demo.txt")
	runGit(root, "commit", "-m", "base")
	runGit(root, "remote", "add", "origin", originBare)
	runGit(root, "remote", "add", "upstream", upstreamBare)
	runGit(root, "push", "-u", "origin", "main")
	runGit(root, "push", "upstream", "main")

	// Prepare distinct commits on origin/feature/demo and upstream/feature/demo with no local feature/demo.
	runGit(root, "switch", "-c", "feature/demo")
	write("from-origin\n")
	runGit(root, "commit", "-am", "origin demo")
	originDemoSHA := runGit(root, "rev-parse", "HEAD")
	runGit(root, "push", "origin", "feature/demo")

	write("from-upstream\n")
	runGit(root, "commit", "-am", "upstream demo")
	upstreamDemoSHA := runGit(root, "rev-parse", "HEAD")
	runGit(root, "push", "upstream", "feature/demo")

	// Also prepare a legitimate nested branch ending with /HEAD (feature/HEAD) on origin only.
	runGit(root, "switch", "main")
	runGit(root, "switch", "-c", "feature/HEAD")
	write("nested-head-branch\n")
	runGit(root, "commit", "-am", "nested feature/HEAD")
	nestedHeadSHA := runGit(root, "rev-parse", "HEAD")
	runGit(root, "push", "origin", "feature/HEAD")

	// Also prepare a branch that will exist locally without upstream and one checked out in another worktree.
	runGit(root, "switch", "main")
	runGit(root, "branch", "-D", "feature/demo", "feature/HEAD")
	runGit(root, "switch", "-c", "local-no-up")
	write("no-up\n")
	runGit(root, "commit", "-am", "no-up")
	runGit(root, "push", "origin", "local-no-up")
	runGit(root, "switch", "-c", "wt-busy")
	write("wt-busy\n")
	runGit(root, "commit", "-am", "wt-busy")
	runGit(root, "push", "-u", "origin", "wt-busy")
	runGit(root, "switch", "main")
	runGit(root, "fetch", "--all", "--prune")
	runGit(root, "remote", "set-head", "origin", "main")
	runGit(root, "remote", "set-head", "upstream", "main")
	otherWT := filepath.Join(t.TempDir(), "wt-busy-checkout")
	runGit(root, "worktree", "add", otherWT, "wt-busy")

	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{&fakeAdapter{provider: protocol.ProviderPi}}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "MultiRemote", RootPath: root})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Worktrees returns fetched remote branches across remotes (including nested feature/HEAD) and omits symbolic remote HEAD pointers.
	trees, err := eng.Worktrees(context.Background(), ws.ID)
	if err != nil || len(trees) == 0 {
		t.Fatalf("Worktrees: trees=%+v err=%v", trees, err)
	}
	for _, want := range []string{"origin/main", "upstream/main", "origin/feature/demo", "upstream/feature/demo", "origin/feature/HEAD"} {
		if !slices.Contains(trees[0].RemoteBranches, want) {
			t.Fatalf("missing %q in RemoteBranches: %+v", want, trees[0].RemoteBranches)
		}
	}
	for _, unwanted := range []string{"origin/HEAD", "upstream/HEAD"} {
		if slices.Contains(trees[0].RemoteBranches, unwanted) {
			t.Fatalf("unexpected symbolic HEAD %q in RemoteBranches: %+v", unwanted, trees[0].RemoteBranches)
		}
	}

	// 2. Worktree mode creates isolated checkouts from each remote ref's exact commit, leaving root on main.
	if got := eng.resolveWorktreeBaseLabel(ws.ID, "refs/remotes/origin/feature/demo"); got != "origin/feature/demo" {
		t.Fatalf("resolveWorktreeBaseLabel = %q, want origin/feature/demo", got)
	}
	wtOrigin, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID:  ws.ID,
		Provider:     protocol.ProviderPi,
		NewWorktree:  true,
		WorktreeBase: "refs/remotes/origin/feature/demo",
	})
	if err != nil {
		t.Fatalf("CreateSession worktree origin/feature/demo: %v", err)
	}
	if got := runGit(wtOrigin.CWD, "rev-parse", "HEAD"); got != originDemoSHA {
		t.Fatalf("origin worktree HEAD = %s, want %s", got, originDemoSHA)
	}
	if got := runGit(root, "branch", "--show-current"); got != "main" {
		t.Fatalf("root branch changed during worktree create: %q", got)
	}

	wtUpstream, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID:  ws.ID,
		Provider:     protocol.ProviderPi,
		NewWorktree:  true,
		WorktreeBase: "refs/remotes/upstream/feature/demo",
	})
	if err != nil {
		t.Fatalf("CreateSession worktree upstream/feature/demo: %v", err)
	}
	if got := runGit(wtUpstream.CWD, "rev-parse", "HEAD"); got != upstreamDemoSHA {
		t.Fatalf("upstream worktree HEAD = %s, want %s", got, upstreamDemoSHA)
	}
	if got := runGit(root, "branch", "--show-current"); got != "main" {
		t.Fatalf("root branch changed during upstream worktree create: %q", got)
	}

	// 3. Local checkout protects uncommitted edits and does not create a stray local branch.
	write("uncommitted-draft\n")
	if _, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID:  ws.ID,
		Provider:     protocol.ProviderPi,
		WorktreeBase: "refs/remotes/origin/feature/demo",
	}); !errors.Is(err, ErrSessionLocation) {
		t.Fatalf("expected dirty checkout error, got %v", err)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "uncommitted-draft\n" {
		t.Fatalf("local edits lost: %q %v", data, err)
	}
	if runGit(root, "branch", "--show-current") != "main" {
		t.Fatalf("expected root still on main after dirty failure")
	}
	if err := exec.Command("git", "-C", root, "show-ref", "--verify", "--quiet", "refs/heads/feature/demo").Run(); err == nil {
		t.Fatalf("dirty checkout must not leave a created feature/demo branch")
	}
	runGit(root, "checkout", "--", "demo.txt")

	// 4. Local checkout creates tracking branch from origin/feature/demo with upstream set.
	if _, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID:  ws.ID,
		Provider:     protocol.ProviderPi,
		WorktreeBase: "refs/remotes/origin/feature/demo",
	}); err != nil {
		t.Fatalf("local checkout origin/feature/demo: %v", err)
	}
	if got := runGit(root, "branch", "--show-current"); got != "feature/demo" {
		t.Fatalf("root branch = %q, want feature/demo", got)
	}
	if got := runGit(root, "rev-parse", "HEAD"); got != originDemoSHA {
		t.Fatalf("HEAD = %s, want %s", got, originDemoSHA)
	}
	if got := runGit(root, "for-each-ref", "--format=%(upstream)", "refs/heads/feature/demo"); got != "refs/remotes/origin/feature/demo" {
		t.Fatalf("upstream = %q, want refs/remotes/origin/feature/demo", got)
	}

	// 5. Same-name local branch tracking a DIFFERENT remote (upstream/feature/demo) is rejected with conflict,
	// preserving existing branch, commit, and upstream.
	if _, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID:  ws.ID,
		Provider:     protocol.ProviderPi,
		WorktreeBase: "refs/remotes/upstream/feature/demo",
	}); !errors.Is(err, ErrSessionLocation) || !strings.Contains(err.Error(), "already tracks") {
		t.Fatalf("expected tracking conflict error, got %v", err)
	}
	if got := runGit(root, "for-each-ref", "--format=%(upstream)", "refs/heads/feature/demo"); got != "refs/remotes/origin/feature/demo" {
		t.Fatalf("upstream altered on conflict: %q", got)
	}

	// 6. Same-name local branch already tracking the SAME remote is reused cleanly (including from another branch).
	runGit(root, "switch", "main")
	if _, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID:  ws.ID,
		Provider:     protocol.ProviderPi,
		WorktreeBase: "refs/remotes/origin/feature/demo",
	}); err != nil {
		t.Fatalf("reuse matching tracking branch: %v", err)
	}
	if got := runGit(root, "branch", "--show-current"); got != "feature/demo" {
		t.Fatalf("expected reused feature/demo, got %q", got)
	}

	// 7. Existing local branch without upstream is rejected without modifying it.
	if _, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID:  ws.ID,
		Provider:     protocol.ProviderPi,
		WorktreeBase: "refs/remotes/origin/local-no-up",
	}); !errors.Is(err, ErrSessionLocation) || !strings.Contains(err.Error(), "already exists without tracking") {
		t.Fatalf("expected no-upstream conflict error, got %v", err)
	}
	if got := runGit(root, "for-each-ref", "--format=%(upstream)", "refs/heads/local-no-up"); got != "" {
		t.Fatalf("expected local-no-up upstream to remain empty, got %q", got)
	}

	// 8. Branch already checked out in another worktree is rejected by Git protection.
	if _, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID:  ws.ID,
		Provider:     protocol.ProviderPi,
		WorktreeBase: "refs/remotes/origin/wt-busy",
	}); !errors.Is(err, ErrSessionLocation) {
		t.Fatalf("expected worktree-in-use error, got %v", err)
	}

	// 9. Deleting local feature/demo allows checking out upstream/feature/demo locally with upstream set.
	runGit(root, "switch", "main")
	runGit(root, "branch", "-D", "feature/demo")
	if _, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID:  ws.ID,
		Provider:     protocol.ProviderPi,
		WorktreeBase: "refs/remotes/upstream/feature/demo",
	}); err != nil {
		t.Fatalf("local checkout upstream/feature/demo: %v", err)
	}
	if got := runGit(root, "rev-parse", "HEAD"); got != upstreamDemoSHA {
		t.Fatalf("HEAD = %s, want %s", got, upstreamDemoSHA)
	}
	if got := runGit(root, "for-each-ref", "--format=%(upstream)", "refs/heads/feature/demo"); got != "refs/remotes/upstream/feature/demo" {
		t.Fatalf("upstream = %q, want refs/remotes/upstream/feature/demo", got)
	}

	// 10. Nested remote branch ending in /HEAD (origin/feature/HEAD) works in both worktree and local tracking checkout modes.
	runGit(root, "switch", "main")
	wtNestedHead, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID:  ws.ID,
		Provider:     protocol.ProviderPi,
		NewWorktree:  true,
		WorktreeBase: "refs/remotes/origin/feature/HEAD",
	})
	if err != nil {
		t.Fatalf("CreateSession worktree origin/feature/HEAD: %v", err)
	}
	if got := runGit(wtNestedHead.CWD, "rev-parse", "HEAD"); got != nestedHeadSHA {
		t.Fatalf("nested feature/HEAD worktree HEAD = %s, want %s", got, nestedHeadSHA)
	}
	if got := runGit(root, "branch", "--show-current"); got != "main" {
		t.Fatalf("root branch changed during nested feature/HEAD worktree create: %q", got)
	}
	if _, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID:  ws.ID,
		Provider:     protocol.ProviderPi,
		WorktreeBase: "refs/remotes/origin/feature/HEAD",
	}); err != nil {
		t.Fatalf("local checkout origin/feature/HEAD: %v", err)
	}
	if got := runGit(root, "branch", "--show-current"); got != "feature/HEAD" {
		t.Fatalf("root branch = %q, want feature/HEAD", got)
	}
	if got := runGit(root, "rev-parse", "HEAD"); got != nestedHeadSHA {
		t.Fatalf("HEAD = %s, want %s", got, nestedHeadSHA)
	}
	if got := runGit(root, "for-each-ref", "--format=%(upstream)", "refs/heads/feature/HEAD"); got != "refs/remotes/origin/feature/HEAD" {
		t.Fatalf("upstream = %q, want refs/remotes/origin/feature/HEAD", got)
	}

	// 11. Invalid remote refs (including symbolic origin/HEAD) are rejected cleanly.
	for _, bad := range []string{
		"refs/remotes/origin/HEAD",
		"refs/remotes/upstream/HEAD",
		"refs/remotes/origin",
		"refs/remotes/origin/does-not-exist",
		"refs/remotes/origin/--detach",
	} {
		if _, err := eng.CreateSession(protocol.SessionCreateParams{
			WorkspaceID:  ws.ID,
			Provider:     protocol.ProviderPi,
			WorktreeBase: bad,
		}); !errors.Is(err, ErrSessionLocation) {
			t.Fatalf("expected ErrSessionLocation for %q, got %v", bad, err)
		}
	}
}

func TestParseRemoteBranchesAndSplitRef(t *testing.T) {
	remotes := []string{"origin", "team/origin"}
	out := strings.Join([]string{
		"origin/HEAD\trefs/remotes/origin/main",
		"origin/main\t",
		"origin/feature/HEAD\t",
		"team/origin/HEAD\t",
		"team/origin/feature/HEAD\t",
		"stale/HEAD\t",
		"stale/nested/HEAD\t",
	}, "\n")
	got := parseRemoteBranches(out, remotes)
	want := []string{
		"origin/main",
		"origin/feature/HEAD",
		"team/origin/feature/HEAD",
		"stale/nested/HEAD",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("parseRemoteBranches = %+v, want %+v", got, want)
	}
	if r, b, ok := splitRemoteTrackingRef("refs/remotes/team/origin/feature/HEAD", remotes); !ok || r != "team/origin" || b != "feature/HEAD" {
		t.Fatalf("splitRemoteTrackingRef team/origin/feature/HEAD = (%q, %q, %v)", r, b, ok)
	}
	if _, _, ok := splitRemoteTrackingRef("refs/remotes/team/origin/HEAD", remotes); ok {
		t.Fatal("expected team/origin/HEAD rejected")
	}
}
