package engine

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/storage"
)

type prDraftFakeAdapter struct {
	provider  protocol.Provider
	available bool
	reply     string
	lastPerm  protocol.PermissionMode
}

func (a *prDraftFakeAdapter) Provider() protocol.Provider { return a.provider }

func (a *prDraftFakeAdapter) Capabilities() protocol.Capabilities {
	return protocol.Capabilities{
		Provider:        a.provider,
		Available:       a.available,
		PermissionModes: []protocol.PermissionMode{protocol.PermReadOnly, protocol.PermAsk},
	}
}

func (a *prDraftFakeAdapter) Start(_ context.Context, opts harness.StartOptions) (harness.Session, error) {
	a.lastPerm = opts.PermissionMode
	return &prDraftFakeSession{reply: a.reply, events: make(chan harness.Event, 4)}, nil
}

func (a *prDraftFakeAdapter) Resume(context.Context, harness.ResumeOptions) (harness.Session, error) {
	return nil, harness.ErrResumeUnsupported
}

type prDraftFakeSession struct {
	reply  string
	events chan harness.Event
}

func (s *prDraftFakeSession) ProviderSessionID() string { return "fake-pr-draft" }
func (s *prDraftFakeSession) Prompt(_ context.Context, _ harness.PromptInput) error {
	s.events <- harness.Event{Kind: harness.EventMessageCompleted, Text: s.reply}
	s.events <- harness.Event{Kind: harness.EventTurnCompleted}
	return nil
}
func (s *prDraftFakeSession) Cancel(context.Context) error                        { return nil }
func (s *prDraftFakeSession) RespondApproval(context.Context, string, bool) error { return nil }
func (s *prDraftFakeSession) Events() <-chan harness.Event                        { return s.events }
func (s *prDraftFakeSession) Close() error                                        { return nil }

func initTestRepoWithOrigin(t *testing.T) (repoDir, bareDir string) {
	t.Helper()
	bareDir = filepath.Join(t.TempDir(), "origin.git")
	repoDir = filepath.Join(t.TempDir(), "repo")
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=tester@example.com",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=tester@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, out)
		}
	}
	if err := os.MkdirAll(bareDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	run(bareDir, "init", "--bare", "--initial-branch=main")
	run(repoDir, "init", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# Demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(repoDir, "add", "README.md")
	run(repoDir, "commit", "-m", "chore: initial commit")
	run(repoDir, "remote", "add", "origin", bareDir)
	run(repoDir, "push", "-u", "origin", "main")
	return repoDir, bareDir
}

func TestEngineHelloAdvertisesRepositoryPRFeature(t *testing.T) {
	e, err := Open(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	hello := e.Hello()
	if !slices.Contains(hello.Features, protocol.FeatureRepositoryPR) {
		t.Fatalf("Hello().Features = %v, want %q", hello.Features, protocol.FeatureRepositoryPR)
	}
}

func TestCompactGitDiagnosticRedactsCredentialsAndKeepsKeyLines(t *testing.T) {
	raw := "To https://alice:super-secret-token@github.com/org/repo.git\n ! [rejected]        feat/x -> feat/x (non-fast-forward)\nerror: failed to push some refs to 'https://alice:super-secret-token@github.com/org/repo.git'\n"
	got := compactGitDiagnostic(raw)
	if strings.Contains(got, "super-secret-token") {
		t.Fatalf("credential leaked in diagnostic: %q", got)
	}
	if !strings.Contains(got, "https://***@github.com/org/repo.git") {
		t.Fatalf("expected redacted URL in diagnostic: %q", got)
	}
	if !strings.Contains(got, "[rejected]") || !strings.Contains(got, "non-fast-forward") {
		t.Fatalf("expected rejected/non-fast-forward preserved in diagnostic: %q", got)
	}
}

func TestRepositoryStatusReportsRemoteAndDefaultBranchOnMain(t *testing.T) {
	repoDir, _ := initTestRepoWithOrigin(t)
	e, err := Open(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	w, err := e.AddWorkspace(protocol.WorkspaceAddParams{Name: "demo", RootPath: repoDir})
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID,
		Action:      "status",
		Scope:       "working",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Branch != "main" || res.Remote != "origin" || res.DefaultBranch != "main" {
		t.Fatalf("unexpected status metadata: branch=%q remote=%q default=%q", res.Branch, res.Remote, res.DefaultBranch)
	}
}

func TestRepositoryPRCreateGuardsAndGHInvocation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX stub executable for gh")
	}
	repoDir, _ := initTestRepoWithOrigin(t)
	e, err := Open(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	w, err := e.AddWorkspace(protocol.WorkspaceAddParams{Name: "demo", RootPath: repoDir})
	if err != nil {
		t.Fatal(err)
	}

	// Same-branch guard must reject creating PR when head == base ("main" == "main").
	if _, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID,
		Action:      "pr.create",
		Base:        "main",
		Title:       "feat: blocked on main",
	}); err == nil || !errors.Is(err, ErrSessionLocation) || !strings.Contains(err.Error(), "main") {
		t.Fatalf("expected same-branch guard error, got %v", err)
	}

	// Switch to a feature branch for valid PR creation tests.
	if _, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID:  w.ID,
		Action:       "switch",
		Branch:       "feat/pr-test",
		CreateBranch: true,
	}); err != nil {
		t.Fatal(err)
	}

	// Invalid base flag-like value must be rejected before invoking gh.
	if _, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID,
		Action:      "pr.create",
		Base:        "--draft",
		Title:       "feat: invalid base",
	}); err == nil || !errors.Is(err, ErrSessionLocation) {
		t.Fatalf("expected invalid base error, got %v", err)
	}

	// Stub gh CLI that captures argv and stdin.
	binDir := t.TempDir()
	argsFile := filepath.Join(binDir, "args.txt")
	bodyFile := filepath.Join(binDir, "body.txt")
	ghScript := "#!/bin/sh\n" +
		"if [ \"$GH_FAIL_AUTH\" = \"1\" ]; then\n" +
		"  echo 'You are not logged into any GitHub hosts. To log in, run: gh auth login' >&2\n" +
		"  exit 1\n" +
		"fi\n" +
		"printf '%s\\n' \"$@\" > '" + argsFile + "'\n" +
		"cat > '" + bodyFile + "'\n" +
		"echo 'https://github.com/XGrin/Shoal/pull/245'\n"
	if err := os.WriteFile(filepath.Join(binDir, "gh"), []byte(ghScript), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	// Create draft PR.
	res, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID,
		Action:      "pr.create",
		Base:        "origin/main",
		Title:       "feat(git): create draft PR",
		Body:        "- line 1\n- line 2",
		Draft:       true,
	})
	if err != nil {
		t.Fatalf("pr.create failed: %v", err)
	}
	if res.PullURL != "https://github.com/xgrin/shoal/pull/245" || res.PullNumber != 245 || res.Branch != "feat/pr-test" || res.BaseBranch != "main" {
		t.Fatalf("unexpected pr.create result: %+v", res)
	}
	gotArgsBytes, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	gotArgs := strings.Split(strings.TrimSpace(string(gotArgsBytes)), "\n")
	wantArgs := []string{"pr", "create", "--base", "main", "--head", "feat/pr-test", "--title", "feat(git): create draft PR", "--body-file", "-", "--draft"}
	if !slices.Equal(gotArgs, wantArgs) {
		t.Fatalf("gh args = %v, want %v", gotArgs, wantArgs)
	}
	gotBody, err := os.ReadFile(bodyFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotBody) != "- line 1\n- line 2" {
		t.Fatalf("gh stdin body = %q", string(gotBody))
	}

	// Auth failure stderr must propagate cleanly so UI maps it to "Authentication failed".
	t.Setenv("GH_FAIL_AUTH", "1")
	if _, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID,
		Action:      "pr.create",
		Base:        "main",
		Title:       "feat: auth failure",
	}); err == nil || !strings.Contains(err.Error(), "gh auth login") {
		t.Fatalf("expected auth diagnostic error, got %v", err)
	}

	// Concurrent checkout lock must reject pr.create with storage.ErrSessionBusy.
	release, err := e.Store().BeginCheckoutAt(w.ID, repoDir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID,
		Action:      "pr.create",
		Base:        "main",
		Title:       "feat: busy",
	}); !errors.Is(err, storage.ErrSessionBusy) {
		t.Fatalf("expected ErrSessionBusy while checkout locked, got %v", err)
	}
}

func TestRepositoryPRDraftAIAndCommitsFallback(t *testing.T) {
	repoDir, _ := initTestRepoWithOrigin(t)
	if err := os.WriteFile(filepath.Join(repoDir, "feature.go"), []byte("package demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Case 1: AI adapter available -> returns DraftSource "ai" using read-only permission mode.
	fake := &prDraftFakeAdapter{
		provider:  protocol.ProviderClaude,
		available: true,
		reply:     "```json\n{\"title\":\"feat(git): add PR drafting\",\"body\":\"- Wire pr.draft and pr.create\"}\n```",
	}
	eAI, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{fake}})
	if err != nil {
		t.Fatal(err)
	}
	defer eAI.Close()
	wAI, err := eAI.AddWorkspace(protocol.WorkspaceAddParams{Name: "demo", RootPath: repoDir})
	if err != nil {
		t.Fatal(err)
	}
	resAI, err := eAI.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: wAI.ID,
		Action:      "pr.draft",
		Base:        "main",
		Message:     "feat: wire commit dialog",
		Paths:       []string{"feature.go"},
		Language:    "zh",
	})
	if err != nil {
		t.Fatal(err)
	}
	if resAI.DraftSource != "ai" || resAI.PRTitle != "feat(git): add PR drafting" || resAI.PRBody != "- Wire pr.draft and pr.create" {
		t.Fatalf("unexpected AI draft result: %+v", resAI)
	}
	if fake.lastPerm != protocol.PermReadOnly {
		t.Fatalf("AI draft adapter permission mode = %q, want %q", fake.lastPerm, protocol.PermReadOnly)
	}

	// Case 2: No available adapter -> deterministic commit/diff fallback with DraftSource "commits".
	eFallback, err := Open(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer eFallback.Close()
	wFB, err := eFallback.AddWorkspace(protocol.WorkspaceAddParams{Name: "demo", RootPath: repoDir})
	if err != nil {
		t.Fatal(err)
	}
	resFB, err := eFallback.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: wFB.ID,
		Action:      "pr.draft",
		Base:        "main",
		Message:     "fix(git): handle rejected push",
		Paths:       []string{"feature.go"},
		Language:    "en",
	})
	if err != nil {
		t.Fatal(err)
	}
	if resFB.DraftSource != "commits" || resFB.PRTitle != "fix(git): handle rejected push" || !strings.Contains(resFB.PRBody, "feature.go") {
		t.Fatalf("unexpected fallback draft result: %+v", resFB)
	}
}
