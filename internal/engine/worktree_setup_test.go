package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/storage"
)

type setupProbeAdapter struct {
	mu          sync.Mutex
	onPrompt    func(cwd string)
	promptCalls int
}

func (a *setupProbeAdapter) Provider() protocol.Provider { return protocol.ProviderCodex }
func (a *setupProbeAdapter) Capabilities() protocol.Capabilities {
	return protocol.Capabilities{
		Provider:        protocol.ProviderCodex,
		Available:       true,
		PermissionModes: []protocol.PermissionMode{protocol.PermAsk, protocol.PermAuto, protocol.PermReadOnly},
		Streaming:       true,
	}
}
func (a *setupProbeAdapter) Start(_ context.Context, opts harness.StartOptions) (harness.Session, error) {
	return &setupProbeSession{adapter: a, cwd: opts.CWD, events: make(chan harness.Event, 16)}, nil
}
func (a *setupProbeAdapter) Resume(ctx context.Context, opts harness.ResumeOptions) (harness.Session, error) {
	return a.Start(ctx, opts.StartOptions)
}

type setupProbeSession struct {
	adapter *setupProbeAdapter
	cwd     string
	events  chan harness.Event
	closeMu sync.Mutex
	closed  bool
}

func (s *setupProbeSession) ProviderSessionID() string { return "probe-thread" }
func (s *setupProbeSession) emit(ev harness.Event) {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	if !s.closed {
		s.events <- ev
	}
}
func (s *setupProbeSession) Prompt(_ context.Context, _ harness.PromptInput) error {
	s.adapter.mu.Lock()
	s.adapter.promptCalls++
	fn := s.adapter.onPrompt
	s.adapter.mu.Unlock()
	if fn != nil {
		fn(s.cwd)
	}
	go func() {
		s.emit(harness.Event{Kind: harness.EventMessageDelta, ItemID: "m1", Text: "ready"})
		s.emit(harness.Event{Kind: harness.EventMessageCompleted, ItemID: "m1", Text: "ready"})
		s.emit(harness.Event{Kind: harness.EventTurnCompleted})
	}()
	return nil
}
func (s *setupProbeSession) Cancel(context.Context) error { return nil }
func (s *setupProbeSession) RespondApproval(context.Context, string, bool) error {
	return nil
}
func (s *setupProbeSession) Events() <-chan harness.Event { return s.events }
func (s *setupProbeSession) Close() error {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	if !s.closed {
		s.closed = true
		close(s.events)
	}
	return nil
}

func initSetupTestGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Shoal Test",
			"GIT_AUTHOR_EMAIL=test@shoal.local",
			"GIT_COMMITTER_NAME=Shoal Test",
			"GIT_COMMITTER_EMAIL=test@shoal.local",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	run("init", "-b", "main")
	writeFileForTest(t, filepath.Join(dir, "README.md"), "hello\n")
	run("add", "README.md")
	run("commit", "-m", "init")
	return dir
}

func writeFileForTest(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile %s: %v", path, err)
	}
}

func waitForSetupTerminal(t *testing.T, eng *Engine, sessionID string, want protocol.WorktreeSetupStatus, timeout time.Duration) protocol.WorktreeSetup {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if st := eng.sessionWorktreeSetup(sessionID); st != nil && st.Status == want {
			return *st
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for worktree setup status %q, got %+v", want, eng.sessionWorktreeSetup(sessionID))
	return protocol.WorktreeSetup{}
}

func waitForNoActiveTurn(t *testing.T, eng *Engine, sessionID string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		snap, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sessionID})
		if err == nil && snap.ActiveTurn == nil {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for turn completion on %s", sessionID)
}

func TestWorkspaceWorktreeSettingsPersistenceAndIncludeDetection(t *testing.T) {
	repo := initSetupTestGitRepo(t)
	writeFileForTest(t, filepath.Join(repo, ".worktreeinclude"), "# local secrets\n.env.local\n.npmrc\n")

	dataDir := t.TempDir()
	eng, err := Open(Config{DataDir: dataDir, Adapters: []harness.Adapter{&setupProbeAdapter{}}, WorktreeCleanupInterval: time.Hour})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "App", RootPath: repo})
	if err != nil {
		eng.Close()
		t.Fatalf("AddWorkspace: %v", err)
	}

	got, err := eng.WorkspaceWorktreeSettings(ws.ID)
	if err != nil {
		eng.Close()
		t.Fatalf("WorkspaceWorktreeSettings: %v", err)
	}
	if !got.IncludeFilePresent || !slices.Equal(got.IncludePatterns, []string{".env.local", ".npmrc"}) {
		eng.Close()
		t.Fatalf("unexpected include detection: %+v", got)
	}
	if !got.Settings.WaitForSetup || got.Settings.DefaultWorkspace != protocol.WorktreeDefaultGlobal {
		eng.Close()
		t.Fatalf("unexpected defaults: %+v", got.Settings)
	}

	// Reject traversal patterns in CopyFiles.
	if _, err := eng.SetWorkspaceWorktreeSettings(protocol.WorkspaceWorktreeSettingsSetParams{
		WorkspaceID: ws.ID,
		Settings: protocol.WorkspaceWorktreeSettings{
			CopyFiles: []string{"../outside.env"},
		},
	}); err == nil {
		eng.Close()
		t.Fatal("expected traversal copy pattern to be rejected")
	}

	want := protocol.WorkspaceWorktreeSettings{
		DefaultWorkspace: protocol.WorktreeDefaultWorktree,
		BranchTemplate:   "{type}/{slug}/{issue}",
		CopyFiles:        []string{".env.test", "config/local.json"},
		SetupCommands:    []string{"echo ok"},
		WaitForSetup:     true,
	}
	saved, err := eng.SetWorkspaceWorktreeSettings(protocol.WorkspaceWorktreeSettingsSetParams{
		WorkspaceID: ws.ID,
		Settings:    want,
	})
	if err != nil {
		eng.Close()
		t.Fatalf("SetWorkspaceWorktreeSettings: %v", err)
	}
	if !saved.Settings.Equal(want) {
		eng.Close()
		t.Fatalf("saved = %+v, want %+v", saved.Settings, want)
	}

	// ListWorkspaces surfaces DefaultWorktreeMode.
	wss, err := eng.ListWorkspaces()
	if err != nil || len(wss) != 1 || wss[0].DefaultWorktreeMode != protocol.WorktreeDefaultWorktree {
		eng.Close()
		t.Fatalf("ListWorkspaces DefaultWorktreeMode = %+v, err=%v", wss, err)
	}

	_ = eng.Close()

	// Reopen and verify persistence.
	eng2, err := Open(Config{DataDir: dataDir, Adapters: []harness.Adapter{&setupProbeAdapter{}}, WorktreeCleanupInterval: time.Hour})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer eng2.Close()
	reloaded, err := eng2.WorkspaceWorktreeSettings(ws.ID)
	if err != nil {
		t.Fatalf("reloaded WorkspaceWorktreeSettings: %v", err)
	}
	if !reloaded.Settings.Equal(want) {
		t.Fatalf("reloaded = %+v, want %+v", reloaded.Settings, want)
	}
}

func TestWorktreeSetupCopyCommandsWaitAndBranchTemplate(t *testing.T) {
	repo := initSetupTestGitRepo(t)
	writeFileForTest(t, filepath.Join(repo, ".worktreeinclude"), ".env.local\npackages/*/.env.local\nmissing.optional\n")
	writeFileForTest(t, filepath.Join(repo, ".env.local"), "SECRET=1\n")
	writeFileForTest(t, filepath.Join(repo, "packages", "web", ".env.local"), "WEB=2\n")
	writeFileForTest(t, filepath.Join(repo, "config", "local.json"), `{"ok":true}`)

	var (
		mu              sync.Mutex
		sawSetupMarker  bool
		sawEnvCopied    bool
		sawConfigCopied bool
	)
	adapter := &setupProbeAdapter{
		onPrompt: func(cwd string) {
			mu.Lock()
			defer mu.Unlock()
			_, err1 := os.Stat(filepath.Join(cwd, "setup-marker.txt"))
			_, err2 := os.Stat(filepath.Join(cwd, ".env.local"))
			_, err3 := os.Stat(filepath.Join(cwd, "config", "local.json"))
			sawSetupMarker = err1 == nil
			sawEnvCopied = err2 == nil
			sawConfigCopied = err3 == nil
		},
	}

	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{adapter}, WorktreeCleanupInterval: time.Hour})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "Web", RootPath: repo})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}

	setupCmd := "sleep 0.2 && echo setup-done > setup-marker.txt && echo hello-setup"
	if runtime.GOOS == "windows" {
		setupCmd = "ping -n 2 127.0.0.1 > nul && echo setup-done > setup-marker.txt && echo hello-setup"
	}
	if _, err := eng.SetWorkspaceWorktreeSettings(protocol.WorkspaceWorktreeSettingsSetParams{
		WorkspaceID: ws.ID,
		Settings: protocol.WorkspaceWorktreeSettings{
			BranchTemplate: "{type}/{slug}/{issue}",
			CopyFiles:      []string{"config/local.json"},
			SetupCommands:  []string{setupCmd},
			WaitForSetup:   true,
		},
	}); err != nil {
		t.Fatalf("SetWorkspaceWorktreeSettings: %v", err)
	}

	sess, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		NewWorktree: true,
		BranchHint:  "fix auth timeout #103",
		Provider:    protocol.ProviderCodex,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if !strings.HasPrefix(sess.Branch, "fix/") || !strings.HasSuffix(sess.Branch, "/103") {
		t.Fatalf("expected templated branch fix/.../103, got %q", sess.Branch)
	}
	if sess.WorktreeSetup == nil {
		t.Fatal("expected initial WorktreeSetup on created session")
	}

	// Send first message immediately while setup is still running.
	if _, err := eng.StartTurn(context.Background(), "c1", protocol.TurnStartParams{
		SessionID: sess.ID,
		RequestID: "req-1",
		Input:     protocol.TurnInput{Text: "run tests"},
	}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}

	doneSetup := waitForSetupTerminal(t, eng, sess.ID, protocol.WorktreeSetupDone, 10*time.Second)
	waitForNoActiveTurn(t, eng, sess.ID, 10*time.Second)

	if !strings.Contains(doneSetup.Output, "hello-setup") {
		t.Fatalf("expected setup output to contain hello-setup, got %q", doneSetup.Output)
	}
	if len(doneSetup.Steps) != 3 || doneSetup.Steps[1].Status != protocol.WorktreeStepDone || len(doneSetup.Steps[1].CopiedFiles) != 3 {
		t.Fatalf("unexpected copy step: %+v", doneSetup.Steps)
	}
	if _, err := os.Stat(filepath.Join(sess.CWD, "packages", "web", ".env.local")); err != nil {
		t.Fatalf("expected glob copied file packages/web/.env.local: %v", err)
	}

	mu.Lock()
	okMarker, okEnv, okCfg := sawSetupMarker, sawEnvCopied, sawConfigCopied
	mu.Unlock()
	if !okMarker || !okEnv || !okCfg {
		t.Fatalf("provider ran before setup finished: marker=%v env=%v cfg=%v", okMarker, okEnv, okCfg)
	}

	// Creating a second worktree with the same hint must produce a unique branch name.
	sess2, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		NewWorktree: true,
		BranchHint:  "fix auth timeout #103",
		Provider:    protocol.ProviderCodex,
	})
	if err != nil {
		t.Fatalf("second CreateSession: %v", err)
	}
	if sess2.Branch == sess.Branch {
		t.Fatalf("expected unique branch for second worktree, both got %q", sess2.Branch)
	}
	waitForSetupTerminal(t, eng, sess2.ID, protocol.WorktreeSetupDone, 10*time.Second)
}

func TestWorktreeSetupFailureRetryAndSkipReleaseWaitingTurn(t *testing.T) {
	repo := initSetupTestGitRepo(t)
	adapter := &setupProbeAdapter{}
	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{adapter}, WorktreeCleanupInterval: time.Hour})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "App", RootPath: repo})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}

	gateFile := filepath.Join(t.TempDir(), "allow-pass")
	failThenPassCmd := `test -f "` + gateFile + `" || (echo "missing gate" >&2; exit 42)`
	if runtime.GOOS == "windows" {
		failThenPassCmd = `if not exist "` + gateFile + `" (echo missing gate 1>&2 & exit /b 42)`
	}
	if _, err := eng.SetWorkspaceWorktreeSettings(protocol.WorkspaceWorktreeSettingsSetParams{
		WorkspaceID: ws.ID,
		Settings: protocol.WorkspaceWorktreeSettings{
			SetupCommands: []string{failThenPassCmd},
			WaitForSetup:  true,
		},
	}); err != nil {
		t.Fatalf("SetWorkspaceWorktreeSettings: %v", err)
	}

	// 1. Failure holds the waiting first turn; fixing env + Retry releases it.
	sess1, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		NewWorktree: true,
		Provider:    protocol.ProviderCodex,
	})
	if err != nil {
		t.Fatalf("CreateSession 1: %v", err)
	}
	if _, err := eng.StartTurn(context.Background(), "c1", protocol.TurnStartParams{
		SessionID: sess1.ID,
		RequestID: "r1",
		Input:     protocol.TurnInput{Text: "first message"},
	}); err != nil {
		t.Fatalf("StartTurn 1: %v", err)
	}

	failed := waitForSetupTerminal(t, eng, sess1.ID, protocol.WorktreeSetupFailed, 10*time.Second)
	if failed.ExitCode == nil || *failed.ExitCode != 42 {
		t.Fatalf("expected exit code 42, got %+v", failed.ExitCode)
	}
	if !strings.Contains(failed.Output, "missing gate") {
		t.Fatalf("expected failure log to include stderr output, got %q", failed.Output)
	}
	adapter.mu.Lock()
	callsBeforeRetry := adapter.promptCalls
	adapter.mu.Unlock()
	if callsBeforeRetry != 0 {
		t.Fatalf("expected waiting turn not to reach provider while setup failed, got %d calls", callsBeforeRetry)
	}

	writeFileForTest(t, gateFile, "ok")
	if _, err := eng.RetryWorktreeSetup(sess1.ID); err != nil {
		t.Fatalf("RetryWorktreeSetup: %v", err)
	}
	waitForSetupTerminal(t, eng, sess1.ID, protocol.WorktreeSetupDone, 10*time.Second)
	waitForNoActiveTurn(t, eng, sess1.ID, 10*time.Second)
	adapter.mu.Lock()
	callsAfterRetry := adapter.promptCalls
	adapter.mu.Unlock()
	if callsAfterRetry != 1 {
		t.Fatalf("expected waiting turn to run after retry, got %d calls", callsAfterRetry)
	}

	// 2. Skip & continue cancels a failing/running setup and releases the waiting turn.
	_ = os.Remove(gateFile)
	sess2, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		NewWorktree: true,
		Provider:    protocol.ProviderCodex,
	})
	if err != nil {
		t.Fatalf("CreateSession 2: %v", err)
	}
	if _, err := eng.StartTurn(context.Background(), "c1", protocol.TurnStartParams{
		SessionID: sess2.ID,
		RequestID: "r2",
		Input:     protocol.TurnInput{Text: "skip setup message"},
	}); err != nil {
		t.Fatalf("StartTurn 2: %v", err)
	}
	waitForSetupTerminal(t, eng, sess2.ID, protocol.WorktreeSetupFailed, 10*time.Second)

	skipped, err := eng.SkipWorktreeSetup(sess2.ID)
	if err != nil {
		t.Fatalf("SkipWorktreeSetup: %v", err)
	}
	if skipped.Status != protocol.WorktreeSetupSkipped {
		t.Fatalf("expected skipped status, got %q", skipped.Status)
	}
	waitForNoActiveTurn(t, eng, sess2.ID, 10*time.Second)
	adapter.mu.Lock()
	callsAfterSkip := adapter.promptCalls
	adapter.mu.Unlock()
	if callsAfterSkip != 2 {
		t.Fatalf("expected waiting turn to run after skip, got %d calls", callsAfterSkip)
	}
}

func TestWorktreeSetupRejectsSymlinkEscapeAndSkipsSubagentCommands(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated privileges on Windows")
	}
	repo := initSetupTestGitRepo(t)
	outside := filepath.Join(t.TempDir(), "secret.txt")
	writeFileForTest(t, outside, "top-secret")
	if err := os.Symlink(outside, filepath.Join(repo, ".env.escape")); err != nil {
		t.Fatalf("Symlink: %v", err)
	}
	writeFileForTest(t, filepath.Join(repo, ".worktreeinclude"), ".env.escape\n")

	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{&setupProbeAdapter{}}, WorktreeCleanupInterval: time.Hour})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "Sec", RootPath: repo})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		NewWorktree: true,
		Provider:    protocol.ProviderCodex,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	failed := waitForSetupTerminal(t, eng, sess.ID, protocol.WorktreeSetupFailed, 10*time.Second)
	if !strings.Contains(failed.Error, "escapes project root") {
		t.Fatalf("expected symlink escape error, got %+v", failed)
	}
	if _, err := os.Stat(filepath.Join(sess.CWD, ".env.escape")); !os.IsNotExist(err) {
		t.Fatal("symlink target outside repo must not be copied")
	}

	// Subagent worktree sessions must never run user setup commands.
	marker := filepath.Join(t.TempDir(), "subagent-ran")
	if _, err := eng.SetWorkspaceWorktreeSettings(protocol.WorkspaceWorktreeSettingsSetParams{
		WorkspaceID: ws.ID,
		Settings: protocol.WorkspaceWorktreeSettings{
			SetupCommands: []string{"touch " + marker},
			WaitForSetup:  true,
		},
	}); err != nil {
		t.Fatalf("SetWorkspaceWorktreeSettings: %v", err)
	}
	parent, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID:    ws.ID,
		Provider:       protocol.ProviderCodex,
		PermissionMode: protocol.PermAuto,
	})
	if err != nil {
		t.Fatalf("CreateSession parent: %v", err)
	}
	child, _, err := eng.createSessionAt(protocol.SessionCreateParams{
		WorkspaceID:     ws.ID,
		ParentSessionID: parent.ID,
		NewWorktree:     true,
		Provider:        protocol.ProviderCodex,
		PermissionMode:  protocol.PermReadOnly,
	}, "")
	if err != nil {
		t.Fatalf("createSessionAt child: %v", err)
	}
	if st := eng.maybeStartWorktreeSetup(child, "main"); st != nil {
		t.Fatalf("expected subagent worktree to skip setup flow, got %+v", st)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("subagent worktree must not execute setup commands")
	}
	_ = storage.ErrInvalidInput
}
