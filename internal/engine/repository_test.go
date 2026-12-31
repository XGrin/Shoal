package engine

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/storage"
	"golang.org/x/text/encoding/simplifiedchinese"
	unicodeenc "golang.org/x/text/encoding/unicode"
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
	git("config", "core.autocrlf", "false")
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
	sess, err := e.store.CreateSession(protocol.SessionCreateParams{WorkspaceID: w.ID, Provider: protocol.ProviderPi})
	if err != nil {
		t.Fatal(err)
	}
	p.Scope = "turn"
	p.SessionID = sess.ID
	if !run("status").TurnMissing {
		t.Fatal("missing baseline reported as a clean turn")
	}
	if err := e.captureTurnTree(t.Context(), sess.ID, root); err != nil {
		t.Fatal(err)
	}
	if got := run("status"); got.TurnMissing || len(got.Changes) > 0 {
		t.Fatalf("pre-existing changes leaked: %+v", got)
	}
	write("after turn\n")
	if got := run("status"); len(got.Changes) != 1 || got.Changes[0].Path != p.Path {
		t.Fatal(got)
	}
	if got := run("diff"); got.Before != "three\n" || got.After != "after turn\n" {
		t.Fatal(got)
	}
	write("three\n")
	// Empty scope defaults to working scope (single merged row per changed file).
	p.Scope = ""
	p.SessionID = ""
	if got := run("status"); len(got.Changes) != 1 || !got.Changes[0].Partial || !got.Changes[0].Staged || got.Changes[0].Added != 1 {
		t.Fatalf("default working scope: %+v", got)
	}
	if got := run("diff"); got.Before != "one\n" || got.After != "three\n" {
		t.Fatalf("default working diff: %+v", got)
	}
	p.Scope = "working"
	if got := run("status"); len(got.Changes) != 1 || !got.Changes[0].Partial || !got.Changes[0].Staged || got.Changes[0].Added != 1 {
		t.Fatalf("partial file: %+v", got)
	}
	if got := run("diff"); got.Before != "one\n" || got.After != "three\n" {
		t.Fatalf("working diff: %+v", got)
	}
	p.Scope = ""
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
	run("stage")
	write("new contents\n")
	run("discard")
	if _, err := os.Stat(root + "/feature.txt"); !os.IsNotExist(err) {
		t.Fatal("added file survived discard", err)
	}
	p.Path = "a [1]"
	run("stage")
	write("other contents\n")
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

	p.Branch = "main"
	mainHistory := run("history")
	if mainHistory.Branch != "main" || len(mainHistory.History) == 0 || mainHistory.History[0].Title == "feat: amended" {
		t.Fatal("wrong history branch")
	}
	p.Branch = ""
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
	p.Branch = "refs/remotes/origin/main"
	if got := run("status"); got.BaseBranch != "origin/main" || len(got.Changes) != 1 {
		t.Fatalf("remote comparison: %+v", got)
	}
	p.Branch = "feature-x"
	if got := run("status"); got.BaseBranch != "feature-x" || len(got.Changes) != 0 || !got.CanPublish {
		t.Fatalf("self comparison: %+v", got)
	}
	if got := run("diff"); got.Before != got.After {
		t.Fatal("diff ignored selected base")
	}
	p.Branch = "main"
	if got := run("status"); len(got.Changes) != 1 {
		t.Fatal("missing change against main")
	}
	p.Branch = ""
	p.Scope = ""
	p.Path = ""

	// Verify BranchTags (ahead/behind), RemoteBranches, and TrackRef remote branch checkout.
	git("push", "-u", "origin", "feature-x")
	if err := os.WriteFile(root+"/ahead.txt", []byte("ahead\n"), 0600); err != nil {
		t.Fatal(err)
	}
	p.All = true
	run("stage")
	p.All = false
	p.Message = "feat: ahead commit"
	run("commit")
	p.Message = ""
	br = run("branches")
	if h := run("history"); h.BaseBranch != "origin/main" || h.Ahead != 2 || h.Behind != 0 {
		t.Fatalf("wrong history base divergence: %s +%d -%d", h.BaseBranch, h.Ahead, h.Behind)
	}
	p.Branch = "main"
	if h := run("history"); h.BaseBranch != "origin/main" || h.Ahead != 0 || h.Behind != 0 {
		t.Fatalf("expected main synced with origin/main: %s +%d -%d", h.BaseBranch, h.Ahead, h.Behind)
	}
	// Create a private tool ref (like refs/t3/* or refs/jj/*) pointing to an orphan commit
	// and verify All-branches history excludes non-branch/tag namespaces.
	treeOut, err := exec.Command("git", "-C", root, "rev-parse", "HEAD^{tree}").Output()
	if err != nil {
		t.Fatal(err)
	}
	privateCommitOut, err := exec.Command("git", "-C", root, "commit-tree", strings.TrimSpace(string(treeOut)), "-m", "t3 checkpoint private").Output()
	if err != nil {
		t.Fatal(err)
	}
	git("update-ref", "refs/t3/checkpoint", strings.TrimSpace(string(privateCommitOut)))
	git("update-ref", "refs/jj/keep", "HEAD")

	p.All = true
	allHist := run("history")
	p.All = false
	p.Branch = ""
	if !slices.ContainsFunc(allHist.History, func(rev protocol.Revision) bool { return rev.Title == "feat: ahead commit" }) {
		t.Fatalf("expected all-branches history to include feature-x commits, got %+v", allHist.History)
	}
	if slices.ContainsFunc(allHist.History, func(rev protocol.Revision) bool { return rev.Title == "t3 checkpoint private" }) {
		t.Fatalf("expected all-branches history to exclude private refs/t3/* commits, got %+v", allHist.History)
	}
	for _, rev := range allHist.History {
		for _, ref := range rev.Refs {
			if strings.Contains(ref, "refs/t3") || strings.Contains(ref, "refs/jj") || strings.Contains(ref, "jj/keep") {
				t.Fatalf("expected private ref excluded from decoration, got %q", ref)
			}
		}
	}
	if br.BranchTags["feature-x"] != "↑1" {
		t.Fatalf("expected ↑1 tag for feature-x, got %+v", br.BranchTags)
	}
	// Create a remote-only branch by pushing feature-x to origin/release and verifying TrackRef switch.
	git("push", "origin", "feature-x:refs/heads/release")
	git("fetch", "origin")
	br = run("branches")
	foundRemote := false
	for _, rb := range br.RemoteBranches {
		if rb == "origin/release" {
			foundRemote = true
			break
		}
	}
	if !foundRemote {
		t.Fatalf("expected origin/release in RemoteBranches, got %+v", br.RemoteBranches)
	}
	p.Action = "switch"
	p.Branch = "release"
	p.TrackRef = "refs/remotes/origin/release"
	if _, err := e.Repository(t.Context(), p); err != nil {
		t.Fatalf("switch --track remote branch: %v", err)
	}
	p.TrackRef = ""
	p.Branch = ""
	if got := run("status"); got.Branch != "release" || got.Upstream != "origin/release" {
		t.Fatalf("expected tracking branch release -> origin/release, got %+v", got)
	}
	// Reject invalid TrackRef values.
	for _, badRef := range []string{"origin/release", "refs/heads/main", "refs/remotes/origin/does-not-exist"} {
		p.Action = "switch"
		p.Branch = "bad-track"
		p.TrackRef = badRef
		if _, err := e.Repository(t.Context(), p); err == nil {
			t.Fatalf("expected invalid TrackRef error for %q", badRef)
		}
	}
	p.TrackRef = ""
	p.Branch = ""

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

func TestRepositoryReviewHardening(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatal(err, string(out))
		}
		return string(out)
	}
	git("init", "-b", "main")
	git("config", "user.name", "Test")
	git("config", "user.email", "test@example.invalid")
	e, err := Open(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	w, err := e.AddWorkspace(protocol.WorkspaceAddParams{Name: "hardening", RootPath: root})
	if err != nil {
		t.Fatal(err)
	}

	// M6: Unborn HEAD AM file status line count must match working tree diff (5 lines, not just staged 2).
	if err := os.WriteFile(root+"/unborn.txt", []byte("1\n2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "unborn.txt")
	if err := os.WriteFile(root+"/unborn.txt", []byte("1\n2\n3\n4\n5\n"), 0600); err != nil {
		t.Fatal(err)
	}
	st, err := e.Repository(t.Context(), protocol.RepositoryRequest{WorkspaceID: w.ID, Action: "status", Scope: "working"})
	if err != nil || len(st.Changes) != 1 || st.Changes[0].Added != 5 {
		t.Fatalf("unborn AM count mismatch: %+v err=%v", st, err)
	}
	git("add", "unborn.txt")
	git("commit", "-m", "initial")

	// L4: `git rm --cached` yields both `D  unborn.txt` and `?? unborn.txt`, merged into one row.
	git("rm", "--cached", "unborn.txt")
	st, err = e.Repository(t.Context(), protocol.RepositoryRequest{WorkspaceID: w.ID, Action: "status", Scope: "working"})
	if err != nil || len(st.Changes) != 1 || !st.Changes[0].Partial {
		t.Fatalf("expected merged single row for rm --cached, got %+v err=%v", st, err)
	}
	git("add", "unborn.txt")

	// H1: Read-only working/branch/turn status must NOT write dangling objects to .git/objects.
	countLooseObjects := func() int {
		out := git("count-objects")
		var n int
		for _, part := range strings.Fields(out) {
			if v, err := strconv.Atoi(part); err == nil {
				n = v
				break
			}
		}
		return n
	}
	sess, err := e.store.CreateSession(protocol.SessionCreateParams{WorkspaceID: w.ID, Provider: protocol.ProviderPi})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.captureTurnTree(t.Context(), sess.ID, root); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(root+"/ephemeral.txt", []byte("never write to .git/objects\n"), 0600); err != nil {
		t.Fatal(err)
	}
	beforeObjs := countLooseObjects()
	for _, sc := range []string{"working", "branch", "turn"} {
		if _, err := e.Repository(t.Context(), protocol.RepositoryRequest{WorkspaceID: w.ID, SessionID: sess.ID, Action: "status", Scope: sc}); err != nil {
			t.Fatalf("status scope=%s: %v", sc, err)
		}
	}
	if afterObjs := countLooseObjects(); afterObjs != beforeObjs {
		t.Fatalf("read-only status polluted .git/objects: before=%d after=%d", beforeObjs, afterObjs)
	}

	// H3: Back-to-back captureTurnTree within <15s must still capture a fresh baseline.
	if err := e.captureTurnTree(t.Context(), sess.ID, root); err != nil {
		t.Fatal(err)
	}
	st, err = e.Repository(t.Context(), protocol.RepositoryRequest{WorkspaceID: w.ID, SessionID: sess.ID, Action: "status", Scope: "turn"})
	if err != nil || len(st.Changes) != 0 {
		t.Fatalf("second immediate captureTurnTree was skipped (stale 15s throttle): %+v err=%v", st, err)
	}

	// M1: Pruning dangling turnTree objects via git gc degrades gracefully to TurnMissing=true.
	git("gc", "--prune=now")
	st, err = e.Repository(t.Context(), protocol.RepositoryRequest{WorkspaceID: w.ID, SessionID: sess.ID, Action: "status", Scope: "turn"})
	if err != nil || !st.TurnMissing {
		t.Fatalf("expected graceful TurnMissing after git gc, got %+v err=%v", st, err)
	}
	// DeleteSession removes turnTrees entry cleanly.
	if err := e.captureTurnTree(t.Context(), sess.ID, root); err != nil {
		t.Fatal(err)
	}
	if err := e.DeleteSession(sess.ID); err != nil {
		t.Fatal(err)
	}
	trees, err := e.turnTrees()
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := trees[sess.ID]; exists {
		t.Fatalf("DeleteSession did not clean turnTrees entry for %s", sess.ID)
	}

	// M2: Discard tracked file replaced by symlink works, and nested untracked repo does not block discard All.
	if err := os.Remove(root + "/unborn.txt"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/hosts", root+"/unborn.txt"); err != nil {
		t.Fatal(err)
	}
	nested := root + "/nested-repo"
	if err := os.Mkdir(nested, 0700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", nested, "init", "-b", "main").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	if _, err := e.Repository(t.Context(), protocol.RepositoryRequest{WorkspaceID: w.ID, Action: "discard", All: true}); err != nil {
		t.Fatalf("discard All with symlink leaf + nested repo failed: %v", err)
	}
	if info, err := os.Lstat(root + "/unborn.txt"); err != nil || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("expected unborn.txt restored as regular file, got err=%v mode=%v", err, info.Mode())
	}
	if _, err := os.Stat(root + "/ephemeral.txt"); !os.IsNotExist(err) {
		t.Fatalf("expected ephemeral.txt removed by discard All, err=%v", err)
	}
}

func TestRepositoryProbeAndInit(t *testing.T) {
	e, err := Open(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	root := t.TempDir()
	check := func(t *testing.T, dir, action string) protocol.RepositoryResult {
		t.Helper()
		w, err := e.AddWorkspace(protocol.WorkspaceAddParams{RootPath: dir})
		if err != nil {
			t.Fatal(err)
		}
		r, err := e.Repository(t.Context(), protocol.RepositoryRequest{WorkspaceID: w.ID, Action: action})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if check(t, root, "probe").GitState != protocol.GitUninitialized {
		t.Fatal("plain folder")
	}
	if check(t, root, "init").GitState != protocol.GitReady || check(t, root, "probe").GitState != protocol.GitReady {
		t.Fatal("init")
	}
	if len(check(t, root, "history").History) != 0 || check(t, root, "status").Branch == "" {
		t.Fatal("unborn branch")
	}
	child := root + "/child"
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	check(t, other, "init")
	for _, scenario := range []string{"normal", "ceiling", "redirect"} {
		t.Run(scenario, func(t *testing.T) {
			switch scenario {
			case "ceiling":
				t.Setenv("GIT_CEILING_DIRECTORIES", root)
			case "redirect":
				t.Setenv("GIT_DIR", other+"/.git")
				t.Setenv("GIT_WORK_TREE", other)
			}
			for _, action := range []string{"probe", "init"} {
				r := check(t, child, action)
				info, err := os.Stat(r.GitRoot)
				base, _ := os.Stat(root)
				if err != nil || r.GitState != protocol.GitSubdirectory || !os.SameFile(info, base) {
					t.Fatalf("%s: state=%s parent=%q", action, r.GitState, r.GitRoot)
				}
			}
			if _, err := os.Lstat(child + "/.git"); !os.IsNotExist(err) {
				t.Fatal("nested repository created")
			}
		})
	}
	t.Setenv("PATH", t.TempDir())
	if check(t, root, "probe").GitState != protocol.GitUnavailable {
		t.Fatal("missing git")
	}
}

func TestRepositoryStatusSubprocessBudget(t *testing.T) {
	root := t.TempDir()
	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatal(err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	git(root, "init", "-b", "main")
	git(root, "config", "core.autocrlf", "false")
	git(root, "config", "user.name", "Budget Tester")
	git(root, "config", "user.email", "budget@example.invalid")

	e, err := Open(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	w, err := e.AddWorkspace(protocol.WorkspaceAddParams{Name: "budget", RootPath: root})
	if err != nil {
		t.Fatal(err)
	}

	measure := func(req protocol.RepositoryRequest) (protocol.RepositoryResult, []string, error) {
		t.Helper()
		var (
			mu   sync.Mutex
			cmds []string
		)
		obs := func(dir string, args []string) {
			if canonicalPathKey(dir) != canonicalPathKey(root) {
				return
			}
			mu.Lock()
			cmds = append(cmds, strings.Join(args, " "))
			mu.Unlock()
		}
		prev := panelGitObserver.Swap(&obs)
		defer panelGitObserver.Store(prev)
		res, err := e.Repository(t.Context(), req)
		return res, cmds, err
	}

	// 1. Unborn HEAD with staged+modified (AM) and untracked file: <= 3 subprocesses.
	if err := os.WriteFile(filepath.Join(root, "unborn.txt"), []byte("1\n2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(root, "add", "unborn.txt")
	if err := os.WriteFile(filepath.Join(root, "unborn.txt"), []byte("1\n2\n3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "extra.txt"), []byte("a\nb\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	st, cmds, err := measure(protocol.RepositoryRequest{WorkspaceID: w.ID, Action: "status", Scope: "working"})
	if err != nil {
		t.Fatal(err)
	}
	if len(cmds) > 3 {
		t.Fatalf("unborn status spawned %d git subprocesses (want <= 3): %v", len(cmds), cmds)
	}
	if st.Branch != "main" || st.BaseBranch != "" || st.CanPublish || st.Author != "Budget Tester" || len(st.Changes) != 2 {
		t.Fatalf("unexpected unborn status: %+v", st)
	}

	// Commit and push to bare remote.
	git(root, "add", "-A")
	git(root, "commit", "-m", "initial")
	remote := t.TempDir()
	git(remote, "init", "--bare", "-b", "main")
	git(root, "remote", "add", "origin", remote)
	git(root, "push", "-u", "origin", "main")

	// 2. Clean working-tree with upstream: <= 3 subprocesses.
	st, cmds, err = measure(protocol.RepositoryRequest{WorkspaceID: w.ID, Action: "status", Scope: "working"})
	if err != nil {
		t.Fatal(err)
	}
	if len(cmds) > 3 {
		t.Fatalf("clean working status spawned %d git subprocesses (want <= 3): %v", len(cmds), cmds)
	}
	if st.Branch != "main" || st.Upstream != "origin/main" || st.Ahead != 0 || st.Behind != 0 || st.BaseBranch != "origin/main" || st.CanPublish || len(st.Changes) != 0 || st.Tree != "" {
		t.Fatalf("unexpected clean status: %+v", st)
	}

	// 3. Clean working-tree on new local branch without upstream (CanPublish=true): <= 3 subprocesses.
	git(root, "checkout", "-b", "feat/publishable")
	st, cmds, err = measure(protocol.RepositoryRequest{WorkspaceID: w.ID, Action: "status", Scope: "working"})
	if err != nil {
		t.Fatal(err)
	}
	if len(cmds) > 3 {
		t.Fatalf("publishable clean status spawned %d git subprocesses (want <= 3): %v", len(cmds), cmds)
	}
	if st.Branch != "feat/publishable" || st.Upstream != "" || !st.CanPublish || st.BaseBranch != "origin/main" {
		t.Fatalf("unexpected publishable status: %+v", st)
	}

	// 4. Untracked-only working tree skips diff HEAD --numstat: <= 3 subprocesses.
	if err := os.WriteFile(filepath.Join(root, "only-untracked.txt"), []byte("line1\nline2\nline3"), 0o600); err != nil {
		t.Fatal(err)
	}
	st, cmds, err = measure(protocol.RepositoryRequest{WorkspaceID: w.ID, Action: "status", Scope: "working"})
	if err != nil {
		t.Fatal(err)
	}
	if len(cmds) > 3 {
		t.Fatalf("untracked-only status spawned %d git subprocesses (want <= 3): %v", len(cmds), cmds)
	}
	if len(st.Changes) != 1 || st.Changes[0].Status != "?" || st.Changes[0].Added != 3 || st.Tree == "" {
		t.Fatalf("unexpected untracked-only status: %+v", st)
	}

	// 5. Dirty working-tree with tracked + untracked changes: <= 4 subprocesses.
	if err := os.WriteFile(filepath.Join(root, "unborn.txt"), []byte("changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	st, cmds, err = measure(protocol.RepositoryRequest{WorkspaceID: w.ID, Action: "status", Scope: "working"})
	if err != nil {
		t.Fatal(err)
	}
	if len(cmds) > 4 {
		t.Fatalf("dirty working status spawned %d git subprocesses (want <= 4): %v", len(cmds), cmds)
	}
	if len(st.Changes) != 2 || st.Tree == "" {
		t.Fatalf("unexpected dirty status: %+v", st)
	}
	_ = os.Remove(filepath.Join(root, "only-untracked.txt"))
	git(root, "checkout", "--", "unborn.txt")

	// 6. Detached HEAD: <= 3 subprocesses, Detached=true, Branch=7-char short SHA, CanPublish=false.
	fullHead := git(root, "rev-parse", "HEAD")
	git(root, "checkout", "--detach", "HEAD")
	st, cmds, err = measure(protocol.RepositoryRequest{WorkspaceID: w.ID, Action: "status", Scope: "working"})
	if err != nil {
		t.Fatal(err)
	}
	if len(cmds) > 3 {
		t.Fatalf("detached HEAD status spawned %d git subprocesses (want <= 3): %v", len(cmds), cmds)
	}
	if !st.Detached || st.Branch != fullHead[:7] || st.CanPublish {
		t.Fatalf("unexpected detached status: %+v (head=%s)", st, fullHead)
	}

	// 7. Conflict detection (`u UU` record in porcelain v2).
	git(root, "checkout", "main")
	git(root, "checkout", "-b", "conflict-side")
	if err := os.WriteFile(filepath.Join(root, "unborn.txt"), []byte("side\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(root, "commit", "-am", "side")
	git(root, "checkout", "main")
	if err := os.WriteFile(filepath.Join(root, "unborn.txt"), []byte("main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(root, "commit", "-am", "main")
	_ = exec.Command("git", "-C", root, "merge", "conflict-side").Run()
	st, _, err = measure(protocol.RepositoryRequest{WorkspaceID: w.ID, Action: "status", Scope: "working"})
	if err != nil {
		t.Fatal(err)
	}
	if st.Conflicts != 1 || len(st.Changes) != 1 || st.Changes[0].Status != "U" {
		t.Fatalf("expected conflict U entry, got %+v", st)
	}
	git(root, "merge", "--abort")

	// 8. Subdirectory of a Git repo fails fast with 0 subprocesses.
	sub := filepath.Join(root, "subdir")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	subWS, err := e.AddWorkspace(protocol.WorkspaceAddParams{Name: "sub", RootPath: sub})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Repository(t.Context(), protocol.RepositoryRequest{WorkspaceID: subWS.ID, Action: "status"}); err == nil {
		t.Fatal("expected error for status in git subdirectory")
	}
}

func TestCountLinesStreaming(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	// 3-byte UTF-8 rune split across the 32 KiB chunk boundary.
	boundary3 := strings.Repeat("a", countLinesChunkSize-1) + "中\nsecond\n"
	// 4-byte UTF-8 rune split across the 32 KiB chunk boundary.
	boundary4 := strings.Repeat("b", countLinesChunkSize-2) + "🚀\nline2"
	// Invalid UTF-8 at chunk boundary.
	invalidUTF8 := strings.Repeat("c", countLinesChunkSize-1) + string([]byte{0xff, 0xfe}) + "\n"
	// Binary NUL byte past first chunk.
	withNul := strings.Repeat("d", countLinesChunkSize+10) + "\x00tail\n"
	// Truncated trailing UTF-8 at EOF.
	truncatedEOF := "hello\n" + string([]byte{0xe4, 0xb8})

	cases := []struct {
		name    string
		content []byte
		want    int
	}{
		{"empty", nil, 0},
		{"no_trailing_newline", []byte("one\ntwo"), 2},
		{"utf8_3byte_boundary", []byte(boundary3), 2},
		{"utf8_4byte_boundary", []byte(boundary4), 2},
		{"invalid_utf8_boundary", []byte(invalidUTF8), 0},
		{"nul_byte_second_chunk", []byte(withNul), 0},
		{"truncated_utf8_eof", []byte(truncatedEOF), 0},
		{"over_limit", make([]byte, panelLimit+1), 0},
	}

	buf := make([]byte, countLinesChunkSize+utf8.UTFMax)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(dir, tc.name), tc.content, 0o600); err != nil {
				t.Fatal(err)
			}
			if got := countLinesWithBuf(root, tc.name, buf); got != tc.want {
				t.Fatalf("countLinesWithBuf(%s) = %d, want %d", tc.name, got, tc.want)
			}
		})
	}
}

func TestRegisteredCheckoutCanonicalMatch(t *testing.T) {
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
	if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte("ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "f.txt")
	git("commit", "-m", "init")

	wt := filepath.Join(t.TempDir(), "wt-linked")
	git("worktree", "add", "-b", "wt-linked", wt)

	got, err := registeredCheckout(t.Context(), root, wt)
	if err != nil {
		t.Fatalf("registeredCheckout direct: %v", err)
	}
	if canonicalPathKey(got) != canonicalPathKey(wt) {
		t.Fatalf("got %q, want canonical %q", got, wt)
	}

	link := filepath.Join(t.TempDir(), "wt-alias")
	if err := os.Symlink(wt, link); err == nil {
		gotLink, err := registeredCheckout(t.Context(), root, link)
		if err != nil {
			t.Fatalf("registeredCheckout symlink: %v", err)
		}
		if canonicalPathKey(gotLink) != canonicalPathKey(wt) {
			t.Fatalf("symlink got %q, want canonical %q", gotLink, wt)
		}
	}

	if _, err := registeredCheckout(t.Context(), root, filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("expected error for missing checkout")
	}
}

func BenchmarkRepositoryStatus(b *testing.B) {
	root := b.TempDir()
	git := func(dir string, args ...string) {
		b.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			b.Fatal(err, string(out))
		}
	}
	git(root, "init", "-b", "main")
	git(root, "config", "core.autocrlf", "false")
	git(root, "config", "user.name", "Bench")
	git(root, "config", "user.email", "bench@example.invalid")

	remote := b.TempDir()
	git(remote, "init", "--bare", "-b", "main")
	git(root, "remote", "add", "origin", remote)

	for i := range 20 {
		name := "tracked-" + strconv.Itoa(i) + ".txt"
		if err := os.WriteFile(root+"/"+name, []byte(strings.Repeat("tracked line\n", 100)), 0o600); err != nil {
			b.Fatal(err)
		}
	}
	git(root, "add", "-A")
	git(root, "commit", "-m", "initial")
	git(root, "push", "-u", "origin", "main")

	// Create multiple linked worktrees to exercise registeredCheckout and multi-worktree repos.
	var lastWorktree string
	for i := range 5 {
		wt := b.TempDir() + "/wt-" + strconv.Itoa(i)
		git(root, "worktree", "add", "-b", "wt-"+strconv.Itoa(i), wt)
		lastWorktree = wt
	}

	// Make lastWorktree have a commit ahead of main for branch-scope benchmarking.
	if err := os.WriteFile(lastWorktree+"/feature.txt", []byte("feature line\n"), 0o600); err != nil {
		b.Fatal(err)
	}
	git(lastWorktree, "add", "feature.txt")
	git(lastWorktree, "commit", "-m", "feat: branch work")

	e, err := Open(Config{DataDir: b.TempDir()})
	if err != nil {
		b.Fatal(err)
	}
	defer e.Close()
	w, err := e.AddWorkspace(protocol.WorkspaceAddParams{Name: "bench", RootPath: root})
	if err != nil {
		b.Fatal(err)
	}

	b.Run("working-clean", func(b *testing.B) {
		req := protocol.RepositoryRequest{WorkspaceID: w.ID, Action: "status", Scope: "working"}
		b.ResetTimer()
		for range b.N {
			if _, err := e.Repository(b.Context(), req); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("working-dirty-untracked", func(b *testing.B) {
		// Modify 2 tracked files and create 20 untracked ~64 KiB files.
		payload := []byte(strings.Repeat("untracked benchmark line with utf8 内容\n", 1600))
		for i := range 20 {
			name := root + "/untracked-" + strconv.Itoa(i) + ".txt"
			if err := os.WriteFile(name, payload, 0o600); err != nil {
				b.Fatal(err)
			}
		}
		if err := os.WriteFile(root+"/tracked-0.txt", []byte("modified\n"), 0o600); err != nil {
			b.Fatal(err)
		}
		b.Cleanup(func() {
			for i := range 20 {
				_ = os.Remove(root + "/untracked-" + strconv.Itoa(i) + ".txt")
			}
			git(root, "checkout", "--", "tracked-0.txt")
		})
		req := protocol.RepositoryRequest{WorkspaceID: w.ID, Action: "status", Scope: "working"}
		b.ResetTimer()
		for range b.N {
			if _, err := e.Repository(b.Context(), req); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("working-worktree", func(b *testing.B) {
		req := protocol.RepositoryRequest{WorkspaceID: w.ID, Checkout: lastWorktree, Action: "status", Scope: "working"}
		b.ResetTimer()
		for range b.N {
			if _, err := e.Repository(b.Context(), req); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("branch-scope", func(b *testing.B) {
		req := protocol.RepositoryRequest{WorkspaceID: w.ID, Checkout: lastWorktree, Action: "status", Scope: "branch"}
		b.ResetTimer()
		for range b.N {
			if _, err := e.Repository(b.Context(), req); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func TestRepositoryReadWriteStatAndConflict(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	git("init", "-b", "main")
	git("config", "core.autocrlf", "false")
	git("config", "user.name", "Test")
	git("config", "user.email", "test@example.invalid")

	if err := os.WriteFile(filepath.Join(root, "hello.go"), []byte("package main\n\nfunc hello() {}\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	gbkText := "测试 GBK 中文内容\n第二行\n"
	gbkBytes, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte(gbkText))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "legacy_gbk.txt"), gbkBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	utf16Bytes, err := unicodeenc.UTF16(unicodeenc.LittleEndian, unicodeenc.UseBOM).NewEncoder().Bytes([]byte("hello utf16\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "legacy_utf16.txt"), utf16Bytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "binary.bin"), []byte{0x89, 'P', 'N', 'G', 0x00, 0x01, 0x02}, 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "hello.go")
	git("commit", "-m", "initial")

	e, err := Open(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if !slices.Contains(e.Hello().Features, protocol.FeatureRepositoryWrite) {
		t.Fatalf("Hello().Features missing %q: %v", protocol.FeatureRepositoryWrite, e.Hello().Features)
	}
	w, err := e.AddWorkspace(protocol.WorkspaceAddParams{Name: "repo-write", RootPath: root})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Read UTF-8 file: returns content, SHA-256 hash, utf-8 encoding, editable.
	readRes, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID, Action: "read", Path: "hello.go",
	})
	if err != nil {
		t.Fatalf("read hello.go: %v", err)
	}
	if readRes.ReadOnly || readRes.Encoding != "utf-8" || readRes.FileHash == "" || readRes.ModTime == 0 {
		t.Fatalf("unexpected utf-8 read metadata: %+v", readRes)
	}

	// 2. Write with matching ExpectedHash succeeds atomically and preserves file mode on Unix.
	updated := "package main\n\nfunc helloRenamed() {}\n"
	writeRes, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID, Action: "write", Path: "hello.go",
		Content: updated, ExpectedHash: readRes.FileHash,
	})
	if err != nil {
		t.Fatalf("write hello.go: %v", err)
	}
	if writeRes.FileHash == "" || writeRes.FileHash == readRes.FileHash || writeRes.Encoding != "utf-8" {
		t.Fatalf("unexpected write result: %+v", writeRes)
	}
	gotBytes, err := os.ReadFile(filepath.Join(root, "hello.go"))
	if err != nil || string(gotBytes) != updated {
		t.Fatalf("disk content mismatch: got=%q err=%v", string(gotBytes), err)
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(filepath.Join(root, "hello.go")); err != nil || info.Mode().Perm() != 0o640 {
			t.Fatalf("file mode not preserved: perm=%o err=%v", info.Mode().Perm(), err)
		}
	}
	// Verify no temporary save files left behind.
	entries, _ := os.ReadDir(root)
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".shoal-save-") {
			t.Fatalf("leftover temp file: %s", entry.Name())
		}
	}

	// 3. External modification -> write with stale ExpectedHash returns ErrFileConflict without overwriting.
	external := "package main\n\nfunc agentEdit() {}\n"
	if err := os.WriteFile(filepath.Join(root, "hello.go"), []byte(external), 0o640); err != nil {
		t.Fatal(err)
	}
	conflictRes, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID, Action: "write", Path: "hello.go",
		Content: "package main\n\nfunc userEdit() {}\n", ExpectedHash: writeRes.FileHash,
	})
	if !errors.Is(err, ErrFileConflict) {
		t.Fatalf("expected ErrFileConflict, got res=%+v err=%v", conflictRes, err)
	}
	if conflictRes.FileHash == "" || conflictRes.FileHash == writeRes.FileHash {
		t.Fatalf("expected conflict result to carry current disk hash, got %+v", conflictRes)
	}
	if diskNow, _ := os.ReadFile(filepath.Join(root, "hello.go")); string(diskNow) != external {
		t.Fatalf("conflicted write clobbered disk: %q", string(diskNow))
	}

	// 4. Force write ("Keep mine") overwrites external modification cleanly.
	keepMine := "package main\n\nfunc userWins() {}\n"
	forceRes, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID, Action: "write", Path: "hello.go",
		Content: keepMine, ExpectedHash: writeRes.FileHash, Force: true,
	})
	if err != nil {
		t.Fatalf("force write failed: %v", err)
	}
	if diskNow, _ := os.ReadFile(filepath.Join(root, "hello.go")); string(diskNow) != keepMine {
		t.Fatalf("force write did not persist: %q", string(diskNow))
	}

	// 5. Batch stat reports exact hashes and empty string for missing files.
	statRes, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID, Action: "stat", Paths: []string{"hello.go", "missing.go"},
	})
	if err != nil {
		t.Fatalf("stat failed: %v", err)
	}
	if statRes.FileHashes["hello.go"] != forceRes.FileHash || statRes.FileHashes["missing.go"] != "" {
		t.Fatalf("unexpected stat hashes: %+v want hello.go=%q", statRes.FileHashes, forceRes.FileHash)
	}

	// 6. Non-UTF-8 files (GBK & UTF-16) open read-only with decoded text; binary still errors.
	gbkRes, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID, Action: "read", Path: "legacy_gbk.txt",
	})
	if err != nil {
		t.Fatalf("read GBK file: %v", err)
	}
	if !gbkRes.ReadOnly || gbkRes.Encoding != "gb18030" || gbkRes.After != gbkText || gbkRes.FileHash == "" {
		t.Fatalf("unexpected GBK read: %+v", gbkRes)
	}
	if _, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID, Action: "write", Path: "legacy_gbk.txt",
		Content: "overwrite", ExpectedHash: gbkRes.FileHash,
	}); err == nil {
		t.Fatal("expected non-UTF-8 write without force to be rejected")
	}
	utf16Res, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID, Action: "read", Path: "legacy_utf16.txt",
	})
	if err != nil || !utf16Res.ReadOnly || utf16Res.Encoding != "utf-16" || utf16Res.After != "hello utf16\n" {
		t.Fatalf("unexpected UTF-16 read: %+v err=%v", utf16Res, err)
	}
	if _, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID, Action: "read", Path: "binary.bin",
	}); err == nil {
		t.Fatal("expected binary file with NUL bytes to be rejected")
	}

	// 7. Workspace containment & invalid write inputs.
	outside := filepath.Join(t.TempDir(), "escape.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Symlink(outside, filepath.Join(root, "escape_link.txt"))
	_ = os.Symlink(".git", filepath.Join(root, "gitlink"))
	for _, bad := range []protocol.RepositoryRequest{
		{WorkspaceID: w.ID, Action: "write", Path: "../outside.txt", Content: "x"},
		{WorkspaceID: w.ID, Action: "write", Path: ".git/config", Content: "x"},
		{WorkspaceID: w.ID, Action: "write", Path: "escape_link.txt", Content: "x"},
		{WorkspaceID: w.ID, Action: "write", Path: "gitlink/config", Content: "x"},
		{WorkspaceID: w.ID, Action: "write", Path: "hello.go", Content: "has\x00nul", Force: true},
		{WorkspaceID: w.ID, Action: "write", Path: "hello.go", Content: string([]byte{0xff, 0xfe}), Force: true},
		{WorkspaceID: w.ID, Action: "write", Path: "hello.go", Content: string(bytes.Repeat([]byte("a"), panelLimit+1)), Force: true},
	} {
		if _, err := e.Repository(t.Context(), bad); err == nil {
			t.Fatalf("expected write rejection for %+v", bad)
		}
	}
	if got, _ := os.ReadFile(outside); string(got) != "secret" {
		t.Fatalf("outside file modified: %q", string(got))
	}

	// 8. Worktree isolation: writing with Checkout writes inside the worktree only.
	wt := filepath.Join(t.TempDir(), "wt")
	git("worktree", "add", "-b", "wt-edit", wt)
	wtRead, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID, Checkout: wt, Action: "read", Path: "hello.go",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID, Checkout: wt, Action: "write", Path: "hello.go",
		Content: "package main\n\nfunc inWorktree() {}\n", ExpectedHash: wtRead.FileHash,
	}); err != nil {
		t.Fatalf("worktree write failed: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(wt, "hello.go")); !strings.Contains(string(got), "inWorktree") {
		t.Fatalf("worktree file not updated: %q", string(got))
	}
	if got, _ := os.ReadFile(filepath.Join(root, "hello.go")); strings.Contains(string(got), "inWorktree") {
		t.Fatalf("main root should not be modified by worktree write: %q", string(got))
	}
}

func TestRepositoryStashLifecycleAndOIDVerification(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	git("init", "-b", "main")
	git("config", "core.autocrlf", "false")
	git("config", "user.name", "Tester")
	git("config", "user.email", "tester@example.invalid")
	if err := os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "tracked.txt")
	git("commit", "-m", "chore: init")

	e, err := Open(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	w, err := e.AddWorkspace(protocol.WorkspaceAddParams{Name: "stash-test", RootPath: root})
	if err != nil {
		t.Fatal(err)
	}

	// Empty stash list initially.
	list0, err := e.Repository(t.Context(), protocol.RepositoryRequest{WorkspaceID: w.ID, Action: "stash.list"})
	if err != nil || len(list0.Stashes) != 0 || list0.StashCount != 0 {
		t.Fatalf("initial stash.list = %+v err=%v", list0, err)
	}

	// Push on clean working tree returns friendly error.
	if _, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID, Action: "stash.push", Message: "empty",
	}); !errors.Is(err, ErrSessionLocation) {
		t.Fatalf("expected clean-tree stash error, got %v", err)
	}

	// Modify tracked file and create untracked file; push with message + IncludeUntracked.
	if err := os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("v2-stashed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "untracked.txt"), []byte("hello untracked\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pushed1, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID:      w.ID,
		Action:           "stash.push",
		Message:          "wip: first stash",
		IncludeUntracked: true,
	})
	if err != nil {
		t.Fatalf("stash.push #1: %v", err)
	}
	if pushed1.StashCount != 1 || len(pushed1.Stashes) != 1 || pushed1.Stashes[0].Message != "wip: first stash" || pushed1.Stashes[0].Branch != "main" {
		t.Fatalf("unexpected stash.push #1 result: %+v", pushed1)
	}
	firstOID := pushed1.Stashes[0].OID

	// Working tree must be clean and untracked file removed.
	if _, err := os.Stat(filepath.Join(root, "untracked.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected untracked.txt stashed away, stat err=%v", err)
	}
	st1, err := e.Repository(t.Context(), protocol.RepositoryRequest{WorkspaceID: w.ID, Action: "status"})
	if err != nil || len(st1.Changes) != 0 || st1.StashCount != 1 {
		t.Fatalf("status after push #1 = %+v err=%v", st1, err)
	}

	// Push a second stash so firstOID shifts from stash@{0} to stash@{1}.
	if err := os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("v3-second\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pushed2, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID,
		Action:      "stash.push",
		Message:     "wip: second stash",
	})
	if err != nil || pushed2.StashCount != 2 {
		t.Fatalf("stash.push #2: %+v err=%v", pushed2, err)
	}
	secondOID := pushed2.Stashes[0].OID
	if pushed2.Stashes[1].OID != firstOID || pushed2.Stashes[1].Ref != "stash@{1}" {
		t.Fatalf("expected firstOID shifted to stash@{1}, got %+v", pushed2.Stashes)
	}

	// OID mismatch must be rejected before mutating anything.
	fakeOID := strings.Repeat("a", 40)
	for _, action := range []string{"stash.apply", "stash.pop", "stash.drop"} {
		if _, err := e.Repository(t.Context(), protocol.RepositoryRequest{
			WorkspaceID: w.ID, Action: action, Revision: fakeOID,
		}); !errors.Is(err, ErrSessionLocation) {
			t.Fatalf("%s with mismatched OID: expected ErrSessionLocation, got %v", action, err)
		}
	}

	// Apply firstOID (now at stash@{1}) by OID -> restores tracked.txt and untracked.txt while keeping both stashes.
	applied, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID, Action: "stash.apply", Revision: firstOID,
	})
	if err != nil || applied.StashCount != 2 {
		t.Fatalf("stash.apply firstOID: %+v err=%v", applied, err)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "tracked.txt")); string(got) != "v2-stashed\n" {
		t.Fatalf("tracked.txt after apply = %q", string(got))
	}
	if got, _ := os.ReadFile(filepath.Join(root, "untracked.txt")); string(got) != "hello untracked\n" {
		t.Fatalf("untracked.txt after apply = %q", string(got))
	}

	// Clean working tree and drop firstOID by OID.
	git("checkout", "--", "tracked.txt")
	_ = os.Remove(filepath.Join(root, "untracked.txt"))
	dropped, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID, Action: "stash.drop", Revision: firstOID,
	})
	if err != nil || dropped.StashCount != 1 || dropped.Stashes[0].OID != secondOID {
		t.Fatalf("stash.drop firstOID: %+v err=%v", dropped, err)
	}

	// Dropping the same OID again must fail (stale OID).
	if _, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID, Action: "stash.drop", Revision: firstOID,
	}); !errors.Is(err, ErrSessionLocation) {
		t.Fatalf("expected stale OID error on second drop, got %v", err)
	}

	// Pop remaining secondOID by OID.
	popped, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID, Action: "stash.pop", Revision: secondOID,
	})
	if err != nil || popped.StashCount != 0 || len(popped.Stashes) != 0 {
		t.Fatalf("stash.pop secondOID: %+v err=%v", popped, err)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "tracked.txt")); string(got) != "v3-second\n" {
		t.Fatalf("tracked.txt after pop = %q", string(got))
	}

	// Checkout lock must reject mutating stash actions with storage.ErrSessionBusy.
	release, err := e.Store().BeginCheckoutAt(w.ID, root)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID, Action: "stash.push", Message: "blocked",
	}); !errors.Is(err, storage.ErrSessionBusy) {
		t.Fatalf("expected ErrSessionBusy while checkout locked, got %v", err)
	}
}

type commitDraftTestAdapter struct {
	provider       protocol.Provider
	models         protocol.ModelCatalog
	reply          string
	sendApproval   bool
	lastModel      string
	lastPerm       protocol.PermissionMode
	lastPrompt     string
	approvalDenied bool
}

func (a *commitDraftTestAdapter) Provider() protocol.Provider { return a.provider }

func (a *commitDraftTestAdapter) Capabilities() protocol.Capabilities {
	return protocol.Capabilities{
		Provider:        a.provider,
		Available:       true,
		PermissionModes: []protocol.PermissionMode{protocol.PermReadOnly, protocol.PermAsk},
		ModelCatalog:    a.models,
	}
}

func (a *commitDraftTestAdapter) Start(_ context.Context, opts harness.StartOptions) (harness.Session, error) {
	a.lastModel = opts.Model
	a.lastPerm = opts.PermissionMode
	return &commitDraftTestSession{adapter: a, events: make(chan harness.Event, 6)}, nil
}

func (a *commitDraftTestAdapter) Resume(context.Context, harness.ResumeOptions) (harness.Session, error) {
	return nil, harness.ErrResumeUnsupported
}

type commitDraftTestSession struct {
	adapter *commitDraftTestAdapter
	events  chan harness.Event
}

func (s *commitDraftTestSession) ProviderSessionID() string { return "commit-draft-sess" }
func (s *commitDraftTestSession) Prompt(_ context.Context, in harness.PromptInput) error {
	s.adapter.lastPrompt = in.Text
	if s.adapter.sendApproval {
		s.events <- harness.Event{
			Kind:     harness.EventApprovalRequested,
			Approval: &harness.ApprovalRequest{CorrelationID: "c1", ToolName: "bash"},
		}
	}
	s.events <- harness.Event{Kind: harness.EventMessageCompleted, Text: s.adapter.reply}
	s.events <- harness.Event{Kind: harness.EventTurnCompleted}
	return nil
}
func (s *commitDraftTestSession) Cancel(context.Context) error { return nil }
func (s *commitDraftTestSession) RespondApproval(_ context.Context, _ string, approve bool) error {
	if !approve {
		s.adapter.approvalDenied = true
	}
	return nil
}
func (s *commitDraftTestSession) Events() <-chan harness.Event { return s.events }
func (s *commitDraftTestSession) Close() error                 { return nil }

func TestRepositoryCommitDraft(t *testing.T) {
	repoDir, _ := initTestRepoWithOrigin(t)
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# Demo\n\n"+strings.Repeat("x", 40*1024)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	adapter := &commitDraftTestAdapter{
		provider: protocol.ProviderClaude,
		models: protocol.ModelCatalog{
			{ID: "claude-sonnet-4-5"},
			{ID: "claude-3-5-haiku-latest"},
		},
		reply:        "```\nfeat(git): add stash actions and commit drafting\n```",
		sendApproval: true,
	}
	e, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{adapter}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	w, err := e.AddWorkspace(protocol.WorkspaceAddParams{Name: "draft-test", RootPath: repoDir})
	if err != nil {
		t.Fatal(err)
	}

	// Working tree fallback + 32 KiB diff truncation + lightweight model + approval auto-deny.
	res, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID,
		Action:      "git.draft_commit",
		Language:    "en",
	})
	if err != nil {
		t.Fatalf("git.draft_commit failed: %v", err)
	}
	if res.CommitMessage != "feat(git): add stash actions and commit drafting" || res.DraftSource != "ai" {
		t.Fatalf("unexpected commit draft result: %+v", res)
	}
	if adapter.lastModel != "claude-3-5-haiku-latest" {
		t.Fatalf("expected lightweight haiku model, got %q", adapter.lastModel)
	}
	if adapter.lastPerm != protocol.PermReadOnly {
		t.Fatalf("expected read-only permission mode, got %q", adapter.lastPerm)
	}
	if !adapter.approvalDenied {
		t.Fatal("expected tool approval request to be automatically denied")
	}
	if !strings.Contains(adapter.lastPrompt, "… [truncated]") || !strings.Contains(adapter.lastPrompt, "chore: initial commit") {
		t.Fatalf("expected truncated diff and recent commit subject in prompt")
	}

	// Session-scoped commit draft must NOT fall back across providers when the session's provider returns empty output.
	emptyClaude := &commitDraftTestAdapter{provider: protocol.ProviderClaude, reply: ""}
	otherCodex := &commitDraftTestAdapter{provider: protocol.ProviderCodex, reply: "feat: should not leak to codex"}
	eIsolated, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{emptyClaude, otherCodex}})
	if err != nil {
		t.Fatal(err)
	}
	defer eIsolated.Close()
	wIso, err := eIsolated.AddWorkspace(protocol.WorkspaceAddParams{Name: "iso-test", RootPath: repoDir})
	if err != nil {
		t.Fatal(err)
	}
	ssIso, err := eIsolated.Store().CreateSession(protocol.SessionCreateParams{WorkspaceID: wIso.ID, Provider: protocol.ProviderClaude})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eIsolated.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: wIso.ID,
		SessionID:   ssIso.ID,
		Action:      "git.draft_commit",
	}); !errors.Is(err, ErrSessionLocation) {
		t.Fatalf("expected ErrSessionLocation when session provider fails, got %v", err)
	}
	if otherCodex.lastPrompt != "" {
		t.Fatalf("raw diff leaked to non-session provider codex: %q", otherCodex.lastPrompt)
	}

	// No adapter configured returns friendly error.
	eNoAI, err := Open(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer eNoAI.Close()
	wNoAI, err := eNoAI.AddWorkspace(protocol.WorkspaceAddParams{Name: "no-ai", RootPath: repoDir})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eNoAI.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: wNoAI.ID,
		Action:      "git.draft_commit",
	}); !errors.Is(err, ErrSessionLocation) {
		t.Fatalf("expected ErrSessionLocation when no AI adapter available, got %v", err)
	}
}

func TestRepositoryStatusUnconfiguredUpstreamDetectsRemoteRef(t *testing.T) {
	root := t.TempDir()
	remote := t.TempDir()
	other := t.TempDir()
	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatal(err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	git(remote, "init", "--bare", "-b", "main")
	git(root, "init", "-b", "main")
	git(root, "config", "core.autocrlf", "false")
	git(root, "config", "user.name", "Tester")
	git(root, "config", "user.email", "tester@example.invalid")
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(root, "add", "-A")
	git(root, "commit", "-m", "initial")
	git(root, "remote", "add", "origin", remote)
	// Push without -u (simulates jj colocated or manual push without branch.main.merge).
	git(root, "push", "origin", "main")

	e, err := Open(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	w, err := e.AddWorkspace(protocol.WorkspaceAddParams{Name: "untracked-upstream", RootPath: root})
	if err != nil {
		t.Fatal(err)
	}

	measure := func(req protocol.RepositoryRequest) (protocol.RepositoryResult, []string, error) {
		t.Helper()
		var (
			mu   sync.Mutex
			cmds []string
		)
		obs := func(dir string, args []string) {
			if canonicalPathKey(dir) != canonicalPathKey(root) {
				return
			}
			mu.Lock()
			cmds = append(cmds, strings.Join(args, " "))
			mu.Unlock()
		}
		prev := panelGitObserver.Swap(&obs)
		defer panelGitObserver.Store(prev)
		res, err := e.Repository(t.Context(), req)
		return res, cmds, err
	}

	// 1. Synced without upstream config: refs/remotes/origin/main exists and matches HEAD -> CanPublish=false, Ahead=0, Behind=0, <= 3 subprocesses.
	st, cmds, err := measure(protocol.RepositoryRequest{WorkspaceID: w.ID, Action: "status", Scope: "working"})
	if err != nil {
		t.Fatal(err)
	}
	if len(cmds) > 3 {
		t.Fatalf("synced untracked upstream spawned %d subprocesses (want <= 3): %v", len(cmds), cmds)
	}
	if st.Branch != "main" || st.Upstream != "" || st.CanPublish || st.Ahead != 0 || st.Behind != 0 {
		t.Fatalf("expected synced untracked main with CanPublish=false, got %+v", st)
	}

	// 2. Local commit ahead of refs/remotes/origin/main without upstream config -> Ahead=1, Behind=0, CanPublish=false.
	if err := os.WriteFile(filepath.Join(root, "local.txt"), []byte("ahead\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(root, "add", "-A")
	git(root, "commit", "-m", "local ahead")
	st, _, err = measure(protocol.RepositoryRequest{WorkspaceID: w.ID, Action: "status", Scope: "working"})
	if err != nil {
		t.Fatal(err)
	}
	if st.CanPublish || st.Ahead != 1 || st.Behind != 0 {
		t.Fatalf("expected Ahead=1 Behind=0 CanPublish=false, got %+v", st)
	}

	// 3. Remote advances via another clone -> diverged (Ahead=1, Behind=1, CanPublish=false).
	git(other, "clone", remote, ".")
	git(other, "config", "user.name", "Other")
	git(other, "config", "user.email", "other@example.invalid")
	if err := os.WriteFile(filepath.Join(other, "remote.txt"), []byte("remote\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(other, "add", "-A")
	git(other, "commit", "-m", "remote commit")
	git(other, "push", "origin", "main")
	git(root, "fetch", "origin")

	st, _, err = measure(protocol.RepositoryRequest{WorkspaceID: w.ID, Action: "status", Scope: "working"})
	if err != nil {
		t.Fatal(err)
	}
	if st.CanPublish || st.Ahead != 1 || st.Behind != 1 {
		t.Fatalf("expected diverged Ahead=1 Behind=1 CanPublish=false, got %+v", st)
	}

	// 4. Reset local main back to initial commit -> Behind=1, Ahead=0, CanPublish=false, and pull succeeds.
	git(root, "reset", "--hard", "HEAD~1")
	st, _, err = measure(protocol.RepositoryRequest{WorkspaceID: w.ID, Action: "status", Scope: "working"})
	if err != nil {
		t.Fatal(err)
	}
	if st.CanPublish || st.Ahead != 0 || st.Behind != 1 {
		t.Fatalf("expected Behind=1 Ahead=0 CanPublish=false, got %+v", st)
	}
	if _, err := e.Repository(t.Context(), protocol.RepositoryRequest{WorkspaceID: w.ID, Action: "pull"}); err != nil {
		t.Fatalf("pull without configured upstream failed: %v", err)
	}
	st, _, err = measure(protocol.RepositoryRequest{WorkspaceID: w.ID, Action: "status", Scope: "working"})
	if err != nil {
		t.Fatal(err)
	}
	if st.CanPublish || st.Ahead != 0 || st.Behind != 0 {
		t.Fatalf("expected synced after pull, got %+v", st)
	}

	// 5. Genuinely new local branch not on origin -> CanPublish=true, <= 3 subprocesses.
	git(root, "checkout", "-b", "feat/unpublished-only")
	st, cmds, err = measure(protocol.RepositoryRequest{WorkspaceID: w.ID, Action: "status", Scope: "working"})
	if err != nil {
		t.Fatal(err)
	}
	if len(cmds) > 3 {
		t.Fatalf("unpublished branch spawned %d subprocesses (want <= 3): %v", len(cmds), cmds)
	}
	if !st.CanPublish || st.Ahead != 0 || st.Behind != 0 {
		t.Fatalf("expected CanPublish=true on genuinely unpublished branch, got %+v", st)
	}
}

func TestRepositoryMultiRemoteBranchesSwitchAndFetch(t *testing.T) {
	originBare := t.TempDir()
	upstreamBare := t.TempDir()
	root := t.TempDir()
	pusher := t.TempDir()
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
	runGit(root, "config", "user.name", "Test")
	runGit(root, "config", "user.email", "test@example.invalid")
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(root, "add", "a.txt")
	runGit(root, "commit", "-m", "init")
	runGit(root, "remote", "add", "origin", originBare)
	runGit(root, "remote", "add", "upstream", upstreamBare)
	runGit(root, "push", "-u", "origin", "main")
	runGit(root, "push", "upstream", "main")
	runGit(root, "switch", "-c", "local-no-up")
	runGit(root, "push", "origin", "local-no-up")
	runGit(root, "switch", "-c", "remote-only")
	runGit(root, "push", "origin", "remote-only")
	runGit(root, "switch", "-c", "feature/HEAD")
	if err := os.WriteFile(filepath.Join(root, "head-branch.txt"), []byte("head\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(root, "add", "head-branch.txt")
	runGit(root, "commit", "-m", "nested feature/HEAD")
	runGit(root, "push", "origin", "feature/HEAD")
	runGit(root, "switch", "main")
	runGit(root, "branch", "-D", "remote-only", "feature/HEAD")
	runGit(root, "fetch", "--all", "--prune")
	runGit(root, "remote", "set-head", "origin", "main")
	runGit(root, "remote", "set-head", "upstream", "main")

	e, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{&fakeAdapter{provider: protocol.ProviderPi}}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	w, err := e.AddWorkspace(protocol.WorkspaceAddParams{Name: "MultiRemoteRepo", RootPath: root})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Branches action returns all fetched remote branches (including origin/main, upstream/main, and nested origin/feature/HEAD)
	// while excluding symbolic remote HEAD pointers.
	br, err := e.Repository(t.Context(), protocol.RepositoryRequest{WorkspaceID: w.ID, Action: "branches"})
	if err != nil {
		t.Fatalf("branches: %v", err)
	}
	for _, want := range []string{"origin/main", "upstream/main", "origin/remote-only", "origin/feature/HEAD"} {
		if !slices.Contains(br.RemoteBranches, want) {
			t.Fatalf("missing %q in RemoteBranches: %+v", want, br.RemoteBranches)
		}
	}
	for _, unwanted := range []string{"origin/HEAD", "upstream/HEAD"} {
		if slices.Contains(br.RemoteBranches, unwanted) {
			t.Fatalf("unexpected symbolic HEAD %q in RemoteBranches: %+v", unwanted, br.RemoteBranches)
		}
	}

	// 2. Switching to origin/main when local main already tracks origin/main reuses local main.
	runGit(root, "switch", "local-no-up")
	res, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID,
		Action:      "switch",
		Branch:      "main",
		TrackRef:    "refs/remotes/origin/main",
	})
	if err != nil {
		t.Fatalf("reuse matching tracking branch origin/main: %v", err)
	}
	if res.Branch != "main" || runGit(root, "branch", "--show-current") != "main" {
		t.Fatalf("expected branch main, res=%+v current=%q", res, runGit(root, "branch", "--show-current"))
	}
	if got := runGit(root, "for-each-ref", "--format=%(upstream)", "refs/heads/main"); got != "refs/remotes/origin/main" {
		t.Fatalf("upstream changed unexpectedly: %q", got)
	}

	// 3. Switching to upstream/main when local main tracks origin/main fails with conflict and preserves main + upstream.
	if _, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID,
		Action:      "switch",
		Branch:      "main",
		TrackRef:    "refs/remotes/upstream/main",
	}); !errors.Is(err, ErrSessionLocation) || !strings.Contains(err.Error(), "already tracks") {
		t.Fatalf("expected upstream conflict error for upstream/main, got %v", err)
	}
	if got := runGit(root, "for-each-ref", "--format=%(upstream)", "refs/heads/main"); got != "refs/remotes/origin/main" {
		t.Fatalf("upstream altered after conflict: %q", got)
	}

	// 4. Switching to origin/local-no-up when local branch has no upstream fails with conflict and preserves it.
	if _, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID,
		Action:      "switch",
		Branch:      "local-no-up",
		TrackRef:    "refs/remotes/origin/local-no-up",
	}); !errors.Is(err, ErrSessionLocation) || !strings.Contains(err.Error(), "already exists without tracking") {
		t.Fatalf("expected no-upstream conflict error, got %v", err)
	}
	if got := runGit(root, "branch", "--show-current"); got != "main" {
		t.Fatalf("current branch changed after conflict: %q", got)
	}
	if got := runGit(root, "for-each-ref", "--format=%(upstream)", "refs/heads/local-no-up"); got != "" {
		t.Fatalf("local-no-up upstream altered: %q", got)
	}

	// 4b. Tracking checkout of nested remote branch origin/feature/HEAD succeeds and sets upstream,
	// while symbolic origin/HEAD remains rejected.
	res, err = e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID,
		Action:      "switch",
		Branch:      "feature/HEAD",
		TrackRef:    "refs/remotes/origin/feature/HEAD",
	})
	if err != nil {
		t.Fatalf("switch --track origin/feature/HEAD: %v", err)
	}
	if res.Branch != "feature/HEAD" || runGit(root, "branch", "--show-current") != "feature/HEAD" {
		t.Fatalf("expected branch feature/HEAD, res=%+v current=%q", res, runGit(root, "branch", "--show-current"))
	}
	if got := runGit(root, "for-each-ref", "--format=%(upstream)", "refs/heads/feature/HEAD"); got != "refs/remotes/origin/feature/HEAD" {
		t.Fatalf("feature/HEAD upstream = %q, want refs/remotes/origin/feature/HEAD", got)
	}
	if _, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID,
		Action:      "switch",
		Branch:      "HEAD",
		TrackRef:    "refs/remotes/origin/HEAD",
	}); !errors.Is(err, ErrSessionLocation) {
		t.Fatalf("expected symbolic origin/HEAD switch rejected, got %v", err)
	}
	runGit(root, "switch", "main")

	// 5. Push new branches to both origin and upstream, run fetch, and verify RemoteBranches matches local remote refs.
	runGit(pusher, "clone", originBare, ".")
	runGit(pusher, "config", "user.name", "Pusher")
	runGit(pusher, "config", "user.email", "pusher@example.invalid")
	runGit(pusher, "remote", "add", "upstream", upstreamBare)
	runGit(pusher, "switch", "-c", "feat/new-origin")
	if err := os.WriteFile(filepath.Join(pusher, "o.txt"), []byte("o\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(pusher, "add", "o.txt")
	runGit(pusher, "commit", "-m", "origin new")
	runGit(pusher, "push", "origin", "feat/new-origin")

	runGit(pusher, "switch", "-c", "feat/new-upstream")
	if err := os.WriteFile(filepath.Join(pusher, "u.txt"), []byte("u\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(pusher, "add", "u.txt")
	runGit(pusher, "commit", "-m", "upstream new")
	runGit(pusher, "push", "upstream", "feat/new-upstream")

	if _, err := e.Repository(t.Context(), protocol.RepositoryRequest{WorkspaceID: w.ID, Action: "fetch"}); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	br, err = e.Repository(t.Context(), protocol.RepositoryRequest{WorkspaceID: w.ID, Action: "branches"})
	if err != nil {
		t.Fatalf("branches after fetch: %v", err)
	}
	// Independently build the expected non-symbolic remote-tracking branch list from git without calling parseRemoteBranches.
	rawRefs := runGit(root, "for-each-ref", "--sort=-committerdate", "--format=%(refname:strip=2)\t%(symref)", "refs/remotes")
	var gitNonSymbolic []string
	for _, line := range strings.Split(rawRefs, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		name, sym, _ := strings.Cut(line, "\t")
		if strings.TrimSpace(sym) == "" {
			gitNonSymbolic = append(gitNonSymbolic, strings.TrimSpace(name))
		}
	}
	if !slices.Equal(br.RemoteBranches, gitNonSymbolic) {
		t.Fatalf("RemoteBranches after fetch = %+v, want %+v", br.RemoteBranches, gitNonSymbolic)
	}
	wantSet := []string{
		"origin/feat/new-origin",
		"origin/feature/HEAD",
		"origin/local-no-up",
		"origin/main",
		"origin/remote-only",
		"upstream/feat/new-upstream",
		"upstream/main",
	}
	gotSorted := slices.Clone(br.RemoteBranches)
	slices.Sort(gotSorted)
	if !slices.Equal(gotSorted, wantSet) {
		t.Fatalf("sorted RemoteBranches = %+v, want exact set %+v", gotSorted, wantSet)
	}
}

func TestRepositorySharedLightweightModel(t *testing.T) {
	dir, _ := initTestRepoWithOrigin(t)
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("change for draft\n"), 0600); err != nil {
		t.Fatal(err)
	}
	session := &commitDraftTestAdapter{provider: protocol.ProviderClaude, models: protocol.ModelCatalog{{ID: "claude-sonnet"}, {ID: "claude-haiku"}}}
	chosen := &commitDraftTestAdapter{provider: protocol.ProviderCodex, models: protocol.ModelCatalog{{ID: "codex-mini"}, {ID: "codex-selected"}}}
	e, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{session, chosen}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	w, err := e.AddWorkspace(protocol.WorkspaceAddParams{Name: "draft", RootPath: dir})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := e.CreateSession(protocol.SessionCreateParams{WorkspaceID: w.ID, Provider: session.provider, Model: "claude-sonnet", Title: "test"})
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"git.draft_commit", "pr.draft"} {
		reply := "feat: update README"
		if action == "pr.draft" {
			reply = `{"title":"Update README","body":"Documentation"}`
		}
		for _, tc := range []struct{ name, model, chosenReply, wantChosen, wantSession string }{
			{"selected", "codex-selected", reply, "codex-selected", ""},
			{"missing", "removed", reply, "", "claude-sonnet"},
			{"failed", "codex-selected", "", "codex-selected", "claude-sonnet"},
			{"auto", "", reply, "", "claude-haiku"},
		} {
			t.Run(action+"/"+tc.name, func(t *testing.T) {
				org, err := e.Organization()
				if err != nil {
					t.Fatal(err)
				}
				org.Agents.TitleModel = nil
				if tc.model != "" {
					org.Agents.TitleModel = &protocol.TitleModelChoice{Provider: string(chosen.provider), Model: tc.model}
				}
				if _, err := e.SetOrganization(org); err != nil {
					t.Fatal(err)
				}
				session.reply, chosen.reply = reply, tc.chosenReply
				session.lastModel, chosen.lastModel = "", ""
				res, err := e.Repository(t.Context(), protocol.RepositoryRequest{Action: action, WorkspaceID: w.ID, SessionID: sess.ID, Base: "main"})
				if err != nil || res.DraftSource != "ai" {
					t.Fatalf("source=%q, err=%v", res.DraftSource, err)
				}
				if chosen.lastModel != tc.wantChosen || session.lastModel != tc.wantSession {
					t.Fatalf("Codex=%q Claude=%q, want %q and %q", chosen.lastModel, session.lastModel, tc.wantChosen, tc.wantSession)
				}
			})
		}
	}
}
