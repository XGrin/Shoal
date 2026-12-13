package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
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
