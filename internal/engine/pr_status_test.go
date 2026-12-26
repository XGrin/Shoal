package engine

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

func TestEngineHelloAdvertisesRepositoryJourneyFeature(t *testing.T) {
	e, err := Open(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()

	hello := e.Hello()
	if !slices.Contains(hello.Features, protocol.FeatureRepositoryJourney) {
		t.Fatalf("Hello().Features = %v, want %q", hello.Features, protocol.FeatureRepositoryJourney)
	}
}

func TestSelectBranchPRAndCheckSummary(t *testing.T) {
	items := []ghBranchPRItem{
		{
			URL:       "https://github.com/XGrin/Shoal/pull/101",
			Number:    101,
			Title:     "old closed",
			State:     "CLOSED",
			UpdatedAt: "2026-01-01T10:00:00Z",
		},
		{
			URL:       "https://github.com/XGrin/Shoal/pull/110",
			Number:    110,
			Title:     "older merged",
			State:     "MERGED",
			UpdatedAt: "2026-01-02T10:00:00Z",
		},
		{
			URL:            "https://github.com/XGrin/Shoal/pull/118",
			Number:         118,
			Title:          "active PR",
			State:          "OPEN",
			Mergeable:      "MERGEABLE",
			ReviewDecision: "APPROVED",
			UpdatedAt:      "2026-01-03T10:00:00Z",
			StatusCheckRollup: []protocol.GitHubCheck{
				{Name: "ci/build", Conclusion: "SUCCESS"},
				{Name: "ci/test", Conclusion: "SUCCESS"},
				{Name: "ci/lint", Conclusion: "FAILURE"},
				{Name: "ci/lint", Conclusion: "FAILURE"},
				{Context: "ci/deploy", Status: "IN_PROGRESS"},
				{Name: "ci/optional", Conclusion: "SKIPPED"},
			},
		},
	}

	got, state := selectBranchPR(items)
	if state != "found" || got == nil {
		t.Fatalf("selectBranchPR = (%+v, %q), want found", got, state)
	}
	if got.Number != 118 || got.URL != "https://github.com/xgrin/shoal/pull/118" || got.State != "OPEN" {
		t.Fatalf("unexpected chosen PR: %+v", got)
	}
	if got.ChecksTotal != 5 || got.ChecksPassed != 2 || got.ChecksFailed != 2 || got.ChecksPending != 1 {
		t.Fatalf("unexpected check counts: %+v", got)
	}
	if !slices.Equal(got.FailedChecks, []string{"ci/lint"}) {
		t.Fatalf("FailedChecks = %v, want [ci/lint]", got.FailedChecks)
	}

	// Only closed -> none; merged without open -> merged.
	if pr, st := selectBranchPR(items[:1]); pr != nil || st != "none" {
		t.Fatalf("closed-only PR = (%+v, %q), want (nil, none)", pr, st)
	}
	if pr, st := selectBranchPR(items[:2]); st != "found" || pr == nil || pr.Number != 110 || pr.State != "MERGED" {
		t.Fatalf("merged PR = (%+v, %q), want #110 MERGED", pr, st)
	}
}

func TestReadLastFetchedAtStandardAndWorktree(t *testing.T) {
	repoDir, _ := initTestRepoWithOrigin(t)
	wantTime := time.Now().Add(-3 * time.Minute).Truncate(time.Second)

	fetchHead := filepath.Join(repoDir, ".git", "FETCH_HEAD")
	if err := os.WriteFile(fetchHead, []byte("deadbeef\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(fetchHead, wantTime, wantTime); err != nil {
		t.Fatal(err)
	}
	if got := readLastFetchedAt(repoDir); got != wantTime.Unix() {
		t.Fatalf("standard repo readLastFetchedAt = %d, want %d", got, wantTime.Unix())
	}

	// Linked worktree resolves FETCH_HEAD via gitdir / commondir.
	wtDir := filepath.Join(t.TempDir(), "wt")
	cmd := exec.Command("git", "worktree", "add", "-b", "feat/wt-fetch", wtDir)
	cmd.Dir = repoDir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add failed: %v\n%s", err, out)
	}
	if got := readLastFetchedAt(wtDir); got != wantTime.Unix() {
		t.Fatalf("worktree readLastFetchedAt = %d, want %d", got, wantTime.Unix())
	}
}

func TestEngineRepositoryPRStatusAndCache(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX sh stub for gh CLI")
	}
	repoDir, _ := initTestRepoWithOrigin(t)
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=tester@example.com",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=tester@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	run("checkout", "-b", "feat/journey-pr")
	run("remote", "set-url", "origin", "https://github.com/XGrin/Shoal.git")

	e, err := Open(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	w, err := e.AddWorkspace(protocol.WorkspaceAddParams{Name: "Shoal", RootPath: repoDir})
	if err != nil {
		t.Fatal(err)
	}

	binDir := t.TempDir()
	callsFile := filepath.Join(binDir, "calls.txt")
	payloadFile := filepath.Join(binDir, "payload.json")
	writePayload := func(raw string) {
		t.Helper()
		if err := os.WriteFile(payloadFile, []byte(raw), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writePayload(`[{"url":"https://github.com/XGrin/Shoal/pull/118","number":118,"title":"Fix checks","state":"OPEN","isDraft":false,"mergeable":"MERGEABLE","updatedAt":"2026-01-03T10:00:00Z","statusCheckRollup":[{"name":"ci/test","conclusion":"SUCCESS"},{"name":"ci/lint","conclusion":"FAILURE"}]}]`)

	ghScript := "#!/bin/sh\n" +
		"echo call >> '" + callsFile + "'\n" +
		"if [ \"$GH_FAIL\" = \"1\" ]; then\n" +
		"  echo 'not logged in' >&2\n" +
		"  exit 1\n" +
		"fi\n" +
		"cat '" + payloadFile + "'\n"
	if err := os.WriteFile(filepath.Join(binDir, "gh"), []byte(ghScript), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	res, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID,
		Action:      "pr.status",
	})
	if err != nil {
		t.Fatalf("pr.status failed: %v", err)
	}
	if res.PRProbeState != "found" || res.BranchPR == nil || res.BranchPR.Number != 118 || res.BranchPR.ChecksFailed != 1 || !slices.Equal(res.BranchPR.FailedChecks, []string{"ci/lint"}) {
		t.Fatalf("unexpected pr.status result: %+v", res)
	}

	// Second call hits in-memory cache without re-invoking gh.
	if _, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID,
		Action:      "pr.status",
	}); err != nil {
		t.Fatalf("cached pr.status failed: %v", err)
	}
	callsRaw, _ := os.ReadFile(callsFile)
	if gotCalls := len(strings.Fields(string(callsRaw))); gotCalls != 1 {
		t.Fatalf("expected 1 gh invocation with cache hit, got %d", gotCalls)
	}

	// Working-tree status reuses cached BranchPR and reports GitHubOrigin.
	stRes, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID,
		Action:      "status",
		Scope:       "working",
	})
	if err != nil {
		t.Fatalf("status failed: %v", err)
	}
	if stRes.GitHubOrigin != "https://github.com/xgrin/shoal" || stRes.BranchPR == nil || stRes.BranchPR.Number != 118 {
		t.Fatalf("expected status to include GitHubOrigin and cached BranchPR, got %+v", stRes)
	}

	// RefreshGitHub=true bypasses cache and picks up merged state.
	writePayload(`[{"url":"https://github.com/XGrin/Shoal/pull/118","number":118,"title":"Fix checks","state":"MERGED","updatedAt":"2026-01-04T10:00:00Z"}]`)
	res, err = e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID:   w.ID,
		Action:        "pr.status",
		RefreshGitHub: true,
	})
	if err != nil {
		t.Fatalf("forced pr.status failed: %v", err)
	}
	if res.BranchPR == nil || res.BranchPR.State != "MERGED" {
		t.Fatalf("expected MERGED PR after force refresh, got %+v", res)
	}

	// Degraded gh failure returns unavailable rather than a hard RPC error.
	t.Setenv("GH_FAIL", "1")
	res, err = e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID:   w.ID,
		Action:        "pr.status",
		RefreshGitHub: true,
	})
	if err != nil {
		t.Fatalf("expected graceful degradation on gh error, got %v", err)
	}
	if res.PRProbeState != "unavailable" || res.BranchPR != nil {
		t.Fatalf("expected unavailable probe state on gh failure, got %+v", res)
	}
}
