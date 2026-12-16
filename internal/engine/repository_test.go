package engine

import (
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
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
