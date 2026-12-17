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
