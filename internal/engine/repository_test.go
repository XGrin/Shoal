package engine

import (
	"os"
	"os/exec"
	"testing"

	"github.com/XGrin/Shoal/internal/protocol"
)

func TestRepositoryPanel(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	git("init", "-b", "main")
	git("config", "user.name", "Test")
	git("config", "user.email", "test@example.invalid")
	remote := t.TempDir()
	git("init", "--bare", remote)
	git("remote", "add", "origin", remote)
	e, err := Open(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	w, err := e.AddWorkspace(protocol.WorkspaceAddParams{Name: "test", RootPath: root})
	if err != nil {
		t.Fatal(err)
	}
	p := protocol.RepositoryRequest{WorkspaceID: w.ID, Path: "a [1]"}
	run := func(action string) protocol.RepositoryResult {
		t.Helper()
		p.Action = action
		r, err := e.Repository(t.Context(), p)
		if err != nil {
			t.Fatal(action, err)
		}
		return r
	}
	write := func(s string) {
		if err := os.WriteFile(root+"/"+p.Path, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("one\n")
	if len(run("status").Changes) != 1 || run("diff").After != "one\n" {
		t.Fatal("untracked")
	}
	run("stage")
	run("unstage")
	run("stage")
	p.Message = "initial"
	run("commit")
	git("push", "-u", "origin", "main")
	write("two\n")
	run("stage")
	write("three\n")
	if r := run("status"); len(r.Changes) != 2 || r.Changes[0].Added != 1 || run("diff").Before != "two\n" {
		t.Fatal(r)
	}
	p.Staged = true
	if run("diff").Before != "one\n" {
		t.Fatal("index")
	}
	run("commit")
	run("push")
	run("pull")
	p.Revision = run("history").History[1].ID
	if len(run("revision").Changes) != 1 || run("diff").After != "one\n" {
		t.Fatal("root commit")
	}
	tree := t.TempDir() + "/checkout"
	git("worktree", "add", "-b", "panel-test", tree)
	p.Checkout = tree
	if got := run("status"); got.Branch != "panel-test" || len(got.Changes) != 0 {
		t.Fatal(got)
	}
	if got := run("read"); got.After != "two\n" {
		t.Fatal("read outside selected tree")
	}
	p.Checkout = t.TempDir()
	if _, err = e.Repository(t.Context(), p); err == nil {
		t.Fatal("unregistered checkout")
	}
	p.Checkout = ""
	p.Path = "../outside"
	p.Action = "read"
	if _, err = e.Repository(t.Context(), p); err == nil {
		t.Fatal("escaped workspace")
	}

	// Extended Git actions: branches, switch, ahead/behind, discard, amend, branch scope, rich history.
	p = protocol.RepositoryRequest{WorkspaceID: w.ID}
	p.Action = "branches"
	br, err := e.Repository(t.Context(), p)
	if err != nil || br.Branch != "main" || len(br.Branches) < 2 {
		t.Fatalf("branches: %+v err=%v", br, err)
	}

	p.Action = "switch"
	p.Branch = "feature-x"
	p.CreateBranch = true
	if _, err := e.Repository(t.Context(), p); err != nil {
		t.Fatalf("switch -c: %v", err)
	}
	p.CreateBranch = false
	p.Branch = ""

	if err := os.WriteFile(root+"/feature.txt", []byte("line1\nline2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	st := run("status")
	if st.Branch != "feature-x" || st.BaseBranch == "" || len(st.Changes) != 2 || st.Changes[1].Added != 2 {
		t.Fatalf("status untracked count & base branch: %+v", st)
	}

	// Discard tracked change + untracked file
	p.Path = "feature.txt"
	run("discard")
	p.Path = "a [1]"
	run("discard")
	p.Path = ""
	if st := run("status"); len(st.Changes) != 0 {
		t.Fatalf("expected clean after discard, got %+v", st.Changes)
	}

	// Stage all, commit, amend, check branch scope diff
	if err := os.WriteFile(root+"/feature.txt", []byte("v1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	p.All = true
	run("stage")
	p.All = false
	p.Message = "feat: first"
	run("commit")
	p.Message = "feat: amended"
	p.Amend = true
	run("commit")
	p.Amend = false
	p.Message = ""

	hist := run("history")
	if len(hist.History) == 0 || hist.History[0].Title != "feat: amended" || hist.History[0].Timestamp == 0 {
		t.Fatalf("history amend check failed: %+v", hist.History)
	}

	p.Scope = "branch"
	bst := run("status")
	if len(bst.Changes) != 1 || bst.Changes[0].Path != "feature.txt" {
		t.Fatalf("branch scope status failed: %+v", bst.Changes)
	}
	p.Path = "feature.txt"
	bdiff := run("diff")
	if bdiff.Before != "" || bdiff.After != "v1\n" {
		t.Fatalf("branch scope diff failed: %+v", bdiff)
	}
	p.Scope = ""
	p.Path = ""

	// Reject invalid branch names including flags and @ / HEAD
	for _, bad := range []string{"-bad", "@", "HEAD", "@{-1}"} {
		p.Action = "switch"
		p.Branch = bad
		if _, err := e.Repository(t.Context(), p); err == nil {
			t.Fatalf("expected invalid branch error for %q", bad)
		}
	}

	// Reject symlinks pointing to .git for read, files, and discard
	if err := os.Symlink(".git", root+"/gitlink"); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(root + "/gitlink")
	for _, req := range []protocol.RepositoryRequest{
		{WorkspaceID: w.ID, Action: "read", Path: "gitlink/config"},
		{WorkspaceID: w.ID, Action: "files", Path: "gitlink"},
		{WorkspaceID: w.ID, Action: "discard", Path: "gitlink/config"},
		{WorkspaceID: w.ID, Action: "diff", Paths: []string{"feature.txt"}},
	} {
		if _, err := e.Repository(t.Context(), req); err == nil {
			t.Fatalf("expected rejection for %+v", req)
		}
	}
	if _, err := os.Stat(root + "/.git/config"); err != nil {
		t.Fatalf(".git/config should remain untouched: %v", err)
	}
}
