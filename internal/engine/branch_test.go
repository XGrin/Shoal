package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

func gitAt(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// Sessions and workspaces say what their checkout has checked out. It is read from the
// HEAD file of the repository, so a switch made anywhere shows at the next listing;
// Git runs only for a detached HEAD, whose short hash is Git's to choose.
func TestBranchOfCheckouts(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	gitAt(t, repo, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "README"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitAt(t, repo, "add", "README")
	gitAt(t, repo, "commit", "-m", "init")

	ad := &captureAdapter{provider: protocol.ProviderPi}
	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "repo", RootPath: repo})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := eng.CreateSession(protocol.SessionCreateParams{Provider: protocol.ProviderPi, WorkspaceID: ws.ID})
	// A session in the project root has no directory of its own.
	if err != nil || sess.CWD != "" || sess.Branch != "main" {
		t.Fatalf("session in the project root: %+v err=%v", sess, err)
	}
	plain, err := eng.CreateSession(protocol.SessionCreateParams{Provider: protocol.ProviderPi})
	if err != nil || plain.Branch != "" {
		t.Fatalf("session outside a repository reports branch %q, want none: %v", plain.Branch, err)
	}
	branchOf := func(id string) string {
		t.Helper()
		listed, err := eng.ListSessions(protocol.SessionListParams{})
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(listed, func(s protocol.Session) bool { return s.ID == id })
		if i < 0 {
			t.Fatalf("session %s not listed", id)
		}
		return listed[i].Branch
	}
	if branchOf(sess.ID) != "main" || branchOf(plain.ID) != "" {
		t.Fatalf("listed branches: %q, %q", branchOf(sess.ID), branchOf(plain.ID))
	}
	if workspaces, err := eng.ListWorkspaces(); err != nil || len(workspaces) != 1 || workspaces[0].Branch != "main" {
		t.Fatalf("workspace branches: %+v err=%v", workspaces, err)
	}

	// A switch made outside Shoal shows at the next listing.
	gitAt(t, repo, "checkout", "-q", "-b", "feature")
	if branchOf(sess.ID) != "feature" {
		t.Fatalf("after a switch outside Shoal: %q", branchOf(sess.ID))
	}
	if workspaces, _ := eng.ListWorkspaces(); workspaces[0].Branch != "feature" {
		t.Fatalf("workspace still reports %q after a switch", workspaces[0].Branch)
	}

	// A linked worktree reads the HEAD file Git keeps for it, and a directory below the
	// checkout belongs to the same repository.
	worktree := filepath.Join(t.TempDir(), "wt")
	gitAt(t, repo, "worktree", "add", "-q", worktree, "-b", "wt-branch")
	linked, err := eng.CreateSession(protocol.SessionCreateParams{Provider: protocol.ProviderPi, WorkspaceID: ws.ID, WorktreePath: worktree})
	if err != nil || linked.Branch != "wt-branch" {
		t.Fatalf("session in a linked worktree: cwd=%q branch=%q err=%v", linked.CWD, linked.Branch, err)
	}
	if branchOf(linked.ID) != "wt-branch" {
		t.Fatalf("listed worktree branch: %q", branchOf(linked.ID))
	}
	below := filepath.Join(repo, "doc")
	if err := os.MkdirAll(below, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := eng.withBranch(protocol.Session{CWD: below}).Branch; got != "feature" {
		t.Fatalf("directory below the checkout reports %q", got)
	}

	// A detached HEAD shows the short hash Git prints. One Git failed to name, for want
	// of Git, is named once it answers again, the HEAD file unchanged.
	gitAt(t, repo, "checkout", "-q", "--detach")
	if short := gitAt(t, repo, "rev-parse", "--short", "HEAD"); branchOf(sess.ID) != short {
		t.Fatalf("detached: %q, want %q", branchOf(sess.ID), short)
	}
	gitAt(t, repo, "checkout", "-q", "feature")
	gitAt(t, repo, "commit", "-q", "--allow-empty", "-m", "second")
	second := gitAt(t, repo, "rev-parse", "HEAD") + "\n"
	path := os.Getenv("PATH")
	t.Setenv("PATH", t.TempDir())
	if err := os.WriteFile(filepath.Join(repo, ".git", "HEAD"), []byte(second), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := branchOf(sess.ID); got != "" {
		t.Fatalf("without Git, a detached HEAD reports %q, want none", got)
	}
	t.Setenv("PATH", path)
	if short := gitAt(t, repo, "rev-parse", "--short", "HEAD"); branchOf(sess.ID) != short {
		t.Fatalf("once Git answers again: %q, want %q", branchOf(sess.ID), short)
	}
	gitAt(t, repo, "checkout", "-q", "feature")

	// What a turn did to the checkout shows after it.
	snapshot, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID})
	if err != nil {
		t.Fatal(err)
	}
	ad.onPrompt = func(harness.PromptInput) { gitAt(t, repo, "checkout", "-q", "-b", "during-turn") }
	if _, err := eng.StartTurn(context.Background(), "rpc", protocol.TurnStartParams{SessionID: sess.ID, Input: protocol.TurnInput{Text: "switch it"}}); err != nil {
		t.Fatal(err)
	}
	if snapshot, err = eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID}); err != nil || snapshot.Session.ActiveTurnID == "" {
		t.Fatalf("turn not started: %+v err=%v", snapshot.Session, err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for snapshot.Session.ActiveTurnID != "" {
		if time.Now().After(deadline) {
			t.Fatal("turn did not finish")
		}
		time.Sleep(5 * time.Millisecond)
		if snapshot, err = eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID}); err != nil {
			t.Fatal(err)
		}
	}
	if got := branchOf(sess.ID); got != "during-turn" {
		t.Fatalf("after the turn: %q", got)
	}

	// The branch is read from the HEAD file: with Git gone, one rewritten by hand shows.
	t.Setenv("PATH", t.TempDir())
	if err := os.WriteFile(filepath.Join(repo, ".git", "HEAD"), []byte("ref: refs/heads/by-hand\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := branchOf(sess.ID); got != "by-hand" {
		t.Fatalf("without Git, a rewritten HEAD reports %q", got)
	}
}

// A session kept after its project was removed has no checkout to read: not the
// directory the Engine itself runs in.
func TestBranchOfSessionWithoutProject(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	gitAt(t, repo, "init", "-b", "project")
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.MkdirAll(elsewhere, 0o755); err != nil {
		t.Fatal(err)
	}
	gitAt(t, elsewhere, "init", "-b", "engine-cwd")

	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{&captureAdapter{provider: protocol.ProviderPi}}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "repo", RootPath: repo})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := eng.CreateSession(protocol.SessionCreateParams{Provider: protocol.ProviderPi, WorkspaceID: ws.ID})
	if err != nil || sess.Branch != "project" {
		t.Fatalf("session: %+v err=%v", sess, err)
	}
	if err := eng.RemoveWorkspace(ws.ID); err != nil {
		t.Fatal(err)
	}
	t.Chdir(elsewhere)
	sessions, err := eng.ListSessions(protocol.SessionListParams{})
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(sessions, func(s protocol.Session) bool { return s.ID == sess.ID }); i < 0 || sessions[i].CWD != "" || sessions[i].Branch != "" {
		t.Fatalf("session without its project: %+v (found=%v) err=%v", sessions, i >= 0, err)
	}
}
