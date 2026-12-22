package client_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
)

// initGitRepo makes a repository with one commit on main, for worktrees.
func initGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"LC_ALL=C",
			"GIT_AUTHOR_NAME=Shoal Test",
			"GIT_AUTHOR_EMAIL=shoal@example.invalid",
			"GIT_COMMITTER_NAME=Shoal Test",
			"GIT_COMMITTER_EMAIL=shoal@example.invalid",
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
	run("commit", "-m", "init")
	return dir
}

func runGitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// Through the official client and a real Engine, a keep does what the
// confirmation said, checked on disk: the subagent's own worktree survives the
// deletion of a tree whose root works in the project root, under cleanup rules
// that would otherwise remove it, and an external worktree kept by choice is
// answered for as kept, with the deletion a success.
func TestEngineClientDeleteKeepsWorktreesThroughTheEngine(t *testing.T) {
	repo := initGitRepo(t)
	eng, _, wsURL, tok := startTestEngineServer(t, &fakeAdapter{provider: protocol.ProviderPi})
	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "Repo", RootPath: repo})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	cfg := protocol.DefaultWorktreeCleanupSettings()
	cfg.KeepDirtyWorktrees = false
	if _, err := eng.SetWorktreeCleanupSettings(cfg); err != nil {
		t.Fatalf("SetWorktreeCleanupSettings: %v", err)
	}
	rootInProject, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi, WorktreePath: repo})
	if err != nil {
		t.Fatalf("CreateSession root: %v", err)
	}
	child, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi, ParentSessionID: rootInProject.ID, NewWorktree: true})
	if err != nil {
		t.Fatalf("CreateSession child: %v", err)
	}
	childFile := filepath.Join(child.CWD, "subagent.txt")
	if err := os.WriteFile(childFile, []byte("uncommitted"), 0o644); err != nil {
		t.Fatal(err)
	}
	extDir := filepath.Join(t.TempDir(), "user-wt")
	runGitIn(t, repo, "worktree", "add", "-b", "user-feature", extDir, "main")
	extFile := filepath.Join(extDir, "notes.txt")
	if err := os.WriteFile(extFile, []byte("uncommitted"), 0o644); err != nil {
		t.Fatal(err)
	}
	external, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi, WorktreePath: extDir})
	if err != nil {
		t.Fatalf("CreateSession external: %v", err)
	}

	c := client.NewEngineClient(client.EngineClientOptions{DeltaCoalesce: -1})
	defer c.Close()
	c.AddHost(client.HostConfig{ID: "local", Name: "Local", Kind: client.HostLocal, URL: wsURL, Token: tok})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.ConnectHost(ctx, "local"); err != nil {
		t.Fatalf("ConnectHost: %v", err)
	}
	exists := func(path string) bool {
		_, err := os.Stat(path)
		return err == nil
	}
	gone := func(id string) bool {
		for _, sess := range c.Sessions("local", "") {
			if sess.ID == id {
				return false
			}
		}
		return true
	}

	// Keep the whole tree of a root in the project root: the subagent's worktree stays.
	res, err := c.DeleteSessionTree(ctx, client.SessionKey{HostID: "local", SessionID: rootInProject.ID}, "", protocol.WorktreeKeep)
	if err != nil || !res.Deleted || res.Worktree != nil {
		t.Fatalf("DeleteSessionTree keep all = %+v, %v", res, err)
	}
	if len(res.OtherWorktrees) != 1 || !res.OtherWorktrees[0].Kept || !samePath(res.OtherWorktrees[0].Path, child.CWD) {
		t.Fatalf("other worktrees = %+v, want the subagent's kept", res.OtherWorktrees)
	}
	if !exists(child.CWD) || !exists(childFile) {
		t.Fatal("the subagent's worktree or its uncommitted file was lost")
	}
	if !gone(rootInProject.ID) || !gone(child.ID) {
		t.Fatal("the deleted tree is still listed")
	}

	// Keep an external worktree: the deletion succeeds and the chosen path is answered for.
	res, err = c.DeleteSessionTree(ctx, client.SessionKey{HostID: "local", SessionID: external.ID}, extDir, protocol.WorktreeKeep)
	if err != nil || !res.Deleted || res.Worktree == nil || !res.Worktree.Kept || res.Worktree.Error != "" || len(res.OtherWorktrees) != 0 {
		t.Fatalf("DeleteSessionTree external keep = %+v, %v", res, err)
	}
	if !samePath(res.Worktree.Path, extDir) || !exists(extFile) {
		t.Fatalf("external worktree reported as %s; file exists: %v", res.Worktree.Path, exists(extFile))
	}
	if !gone(external.ID) {
		t.Fatal("the deleted session is still listed")
	}
}

// The Engine's refusal of a stale confirmation reaches the client as such, with
// nothing deleted.
func TestEngineClientReportsChangedTree(t *testing.T) {
	repo := initGitRepo(t)
	eng, _, wsURL, tok := startTestEngineServer(t, &fakeAdapter{provider: protocol.ProviderPi})
	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "Repo", RootPath: repo})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi, NewWorktree: true})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	c := client.NewEngineClient(client.EngineClientOptions{DeltaCoalesce: -1})
	defer c.Close()
	c.AddHost(client.HostConfig{ID: "local", Name: "Local", Kind: client.HostLocal, URL: wsURL, Token: tok})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.ConnectHost(ctx, "local"); err != nil {
		t.Fatalf("ConnectHost: %v", err)
	}
	key := client.SessionKey{HostID: "local", SessionID: sess.ID}

	// A path that is not the tree's is refused before anything changes.
	res, err := c.DeleteSessionTree(ctx, key, filepath.Join(t.TempDir(), "elsewhere"), protocol.WorktreeRemove)
	if !errors.Is(err, client.ErrWorktreeNotInTree) || res.Deleted {
		t.Fatalf("DeleteSessionTree naming another worktree = %+v, %v, want ErrWorktreeNotInTree", res, err)
	}
	if _, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID}); err != nil {
		t.Fatalf("session lost after a refused choice: %v", err)
	}
	for _, listed := range c.Sessions("local", "") {
		if listed.ID == sess.ID {
			return
		}
	}
	t.Fatal("the refused delete must leave the session listed")
}

func samePath(a, b string) bool {
	ea, erra := filepath.EvalSymlinks(a)
	eb, errb := filepath.EvalSymlinks(b)
	if erra == nil && errb == nil {
		return ea == eb
	}
	return filepath.Clean(a) == filepath.Clean(b)
}
