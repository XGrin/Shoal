package engine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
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
	if st, _ := eng.prepareWorktreeSetup(child, "main"); st != nil {
		t.Fatalf("expected subagent worktree to skip setup flow, got %+v", st)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("subagent worktree must not execute setup commands")
	}
	_ = storage.ErrInvalidInput
}

func TestWorktreeSetupRejectsDirectorySymlinkLoopAndDAG(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated privileges on Windows")
	}

	// 1. Directory symlink cycle (a/loop -> ..) via full Engine worktree setup.
	repo := initSetupTestGitRepo(t)
	if err := os.MkdirAll(filepath.Join(repo, "a"), 0o755); err != nil {
		t.Fatalf("MkdirAll a: %v", err)
	}
	writeFileForTest(t, filepath.Join(repo, ".worktreeinclude"), "a\n")
	writeFileForTest(t, filepath.Join(repo, "payload.txt"), "inert-marker\n")
	if err := os.Symlink("..", filepath.Join(repo, "a", "loop")); err != nil {
		t.Fatalf("Symlink loop: %v", err)
	}

	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{&setupProbeAdapter{}}, WorktreeCleanupInterval: time.Hour})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "LoopRepo", RootPath: repo})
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
	if !strings.Contains(failed.Error, "a/loop") || !strings.Contains(failed.Error, "symlink") {
		t.Fatalf("expected symlink error mentioning a/loop, got %+v", failed)
	}

	maxDepth := 0
	payloadCopies := 0
	if err := filepath.WalkDir(sess.CWD, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if p == sess.CWD {
			return nil
		}
		if d.Name() == ".git" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(sess.CWD, p)
		if err != nil {
			return err
		}
		if d.IsDir() {
			depth := len(strings.Split(filepath.ToSlash(rel), "/"))
			if depth > maxDepth {
				maxDepth = depth
			}
		} else if d.Name() == "payload.txt" {
			payloadCopies++
		}
		return nil
	}); err != nil {
		t.Fatalf("WalkDir worktree: %v", err)
	}
	if maxDepth > 2 {
		t.Fatalf("expected max directory depth <= 2, got %d", maxDepth)
	}
	if payloadCopies > 2 {
		t.Fatalf("expected payload.txt copies <= 2, got %d", payloadCopies)
	}

	// 2. Multi-level symlink DAG (d0/{l1,l2} -> ../d1, d1/{l1,l2} -> ../d2).
	dagRepo := t.TempDir()
	dagWT := t.TempDir()
	for _, d := range []string{"d0", "d1", "d2"} {
		if err := os.MkdirAll(filepath.Join(dagRepo, d), 0o755); err != nil {
			t.Fatalf("MkdirAll %s: %v", d, err)
		}
	}
	writeFileForTest(t, filepath.Join(dagRepo, "d2", "leaf.txt"), "payload\n")
	for _, name := range []string{"l1", "l2"} {
		if err := os.Symlink(filepath.Join("..", "d1"), filepath.Join(dagRepo, "d0", name)); err != nil {
			t.Fatalf("Symlink d0/%s: %v", name, err)
		}
		if err := os.Symlink(filepath.Join("..", "d2"), filepath.Join(dagRepo, "d1", name)); err != nil {
			t.Fatalf("Symlink d1/%s: %v", name, err)
		}
	}
	if _, err := copyWorktreeFiles(context.Background(), dagRepo, dagWT, []string{"d0"}); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected symlink DAG to be rejected, got err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(dagWT, "d0", "l1")); !os.IsNotExist(err) {
		t.Fatalf("expected d0/l1 not to be copied, stat err=%v", err)
	}

	// 3. Top-level directory symlink and directory via symlink parent are rejected.
	topRepo := t.TempDir()
	topWT := t.TempDir()
	writeFileForTest(t, filepath.Join(topRepo, "realdir", "sub", "f.txt"), "hello\n")
	writeFileForTest(t, filepath.Join(topRepo, ".env.real"), "KEY=val\n")
	if err := os.Symlink("realdir", filepath.Join(topRepo, "dirlink")); err != nil {
		t.Fatalf("Symlink dirlink: %v", err)
	}
	if err := os.Symlink(".env.real", filepath.Join(topRepo, ".env.link")); err != nil {
		t.Fatalf("Symlink .env.link: %v", err)
	}

	if _, err := copyWorktreeFiles(context.Background(), topRepo, topWT, []string{"dirlink"}); err == nil || !strings.Contains(err.Error(), "directory symlink") {
		t.Fatalf("expected top-level directory symlink to fail, got err=%v", err)
	}
	if _, err := copyWorktreeFiles(context.Background(), topRepo, topWT, []string{"dirlink/sub"}); err == nil || !strings.Contains(err.Error(), "directory symlink") {
		t.Fatalf("expected directory via symlink parent to fail, got err=%v", err)
	}

	// 4. Top-level regular-file symlink inside repo remains allowed.
	copied, err := copyWorktreeFiles(context.Background(), topRepo, topWT, []string{".env.link"})
	if err != nil {
		t.Fatalf("expected top-level in-repo file symlink to succeed, got %v", err)
	}
	if !slices.Equal(copied, []string{".env.link"}) {
		t.Fatalf("unexpected copied list: %v", copied)
	}
	dstEnv := filepath.Join(topWT, ".env.link")
	st, err := os.Lstat(dstEnv)
	if err != nil {
		t.Fatalf("Lstat copied file: %v", err)
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() {
		t.Fatalf("expected copied destination to be a regular file, got mode %v", st.Mode())
	}
	data, err := os.ReadFile(dstEnv)
	if err != nil || string(data) != "KEY=val\n" {
		t.Fatalf("unexpected copied content: %q, err=%v", string(data), err)
	}
}

func TestCopyWorktreeFilesEnforcesQuotasAndCleansPartialFiles(t *testing.T) {
	// 1. Max depth quota.
	depthRepo := t.TempDir()
	depthWT := t.TempDir()
	writeFileForTest(t, filepath.Join(depthRepo, "d0", "d1", "d2", "d3", "leaf.txt"), "deep")
	if _, err := copyWorktreeFilesWithLimits(context.Background(), depthRepo, depthWT, []string{"d0"}, worktreeCopyLimits{
		maxDepth:   2,
		maxEntries: 100,
		maxBytes:   1024 * 1024,
	}); err == nil || !strings.Contains(err.Error(), "copy depth exceeds limit") || !strings.Contains(err.Error(), "d0/d1/d2/d3:") || strings.Contains(err.Error(), "d0/d1:") {
		t.Fatalf("expected depth limit error with single leaf relative path, got %v", err)
	}

	// 2. Max entries quota.
	entriesRepo := t.TempDir()
	entriesWT := t.TempDir()
	for i := 0; i < 6; i++ {
		writeFileForTest(t, filepath.Join(entriesRepo, "items", fmt.Sprintf("f%d.txt", i)), "x")
	}
	if _, err := copyWorktreeFilesWithLimits(context.Background(), entriesRepo, entriesWT, []string{"items"}, worktreeCopyLimits{
		maxDepth:   16,
		maxEntries: 4,
		maxBytes:   1024 * 1024,
	}); err == nil || !strings.Contains(err.Error(), "copy entry count exceeds limit") {
		t.Fatalf("expected entry count limit error, got %v", err)
	}

	// 3. Max bytes quota across multiple files.
	bytesRepo := t.TempDir()
	bytesWT := t.TempDir()
	writeFileForTest(t, filepath.Join(bytesRepo, "blobs", "a.bin"), strings.Repeat("a", 60))
	writeFileForTest(t, filepath.Join(bytesRepo, "blobs", "b.bin"), strings.Repeat("b", 60))
	if _, err := copyWorktreeFilesWithLimits(context.Background(), bytesRepo, bytesWT, []string{"blobs"}, worktreeCopyLimits{
		maxDepth:   16,
		maxEntries: 100,
		maxBytes:   100,
	}); err == nil || !strings.Contains(err.Error(), "copy total size exceeds limit") || !strings.Contains(err.Error(), "blobs/b.bin:") {
		t.Fatalf("expected byte size limit error mentioning blobs/b.bin, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(bytesWT, "blobs", "b.bin")); !os.IsNotExist(err) {
		t.Fatalf("expected oversized file b.bin not to remain in destination, stat err=%v", err)
	}

	// 4. io.LimitReader enforcement and incomplete file cleanup when actual readable bytes exceed expectedSize.
	partialRepo := t.TempDir()
	partialWT := t.TempDir()
	srcFile := filepath.Join(partialRepo, "growing.bin")
	dstFile := filepath.Join(partialWT, "growing.bin")
	writeFileForTest(t, srcFile, strings.Repeat("z", 128))
	canonWT, err := filepath.EvalSymlinks(partialWT)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	state := newWorktreeCopyState(worktreeCopyLimits{maxDepth: 16, maxEntries: 100, maxBytes: 64})
	if err := copyRegularFile(context.Background(), srcFile, dstFile, canonWT, 0o600, 0, state); err == nil || !strings.Contains(err.Error(), "copy total size exceeds limit") {
		t.Fatalf("expected io.LimitReader size limit error, got %v", err)
	}
	if _, err := os.Stat(dstFile); !os.IsNotExist(err) {
		t.Fatalf("expected incomplete destination file to be removed, stat err=%v", err)
	}

	// 5. Context deadline exceeded aborts copy.
	expiredCtx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	if _, err := copyWorktreeFiles(expiredCtx, bytesRepo, t.TempDir(), []string{"blobs"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
}

func buildSyntheticLargeRepo(tb testing.TB) string {
	tb.Helper()
	root := tb.TempDir()
	write := func(rel, content string) {
		tb.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			tb.Fatalf("MkdirAll %s: %v", full, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			tb.Fatalf("WriteFile %s: %v", full, err)
		}
	}

	// 4 target files.
	write(".env.local", "SECRET=1\n")
	write(".env.test", "SECRET=2\n")
	write("config/local.json", `{"env":"local"}`)
	write("config/dev.json", `{"env":"dev"}`)

	// 25,000 unrelated files across 5 top-level dirs x 50 subdirs x 100 files
	// (25,004 files + 256 dirs = 25,260 entries).
	topDirs := []string{"target", "vendor", ".venv", "dist", "src"}
	payload := []byte("x\n")
	for _, top := range topDirs {
		for d := 0; d < 50; d++ {
			dirPath := filepath.Join(root, top, fmt.Sprintf("pkg%02d", d))
			if err := os.MkdirAll(dirPath, 0o755); err != nil {
				tb.Fatalf("MkdirAll %s: %v", dirPath, err)
			}
			for f := 0; f < 100; f++ {
				filePath := filepath.Join(dirPath, fmt.Sprintf("file%02d.txt", f))
				if err := os.WriteFile(filePath, payload, 0o600); err != nil {
					tb.Fatalf("WriteFile %s: %v", filePath, err)
				}
			}
		}
	}
	return root
}

func refMatchGlobSegments(pat, segs []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			for len(pat) > 1 && pat[1] == "**" {
				pat = pat[1:]
			}
			if len(pat) == 1 {
				return true
			}
			for i := 0; i <= len(segs); i++ {
				if refMatchGlobSegments(pat[1:], segs[i:]) {
					return true
				}
			}
			return false
		}
		if len(segs) == 0 {
			return false
		}
		ok, err := path.Match(pat[0], segs[0])
		if err != nil || !ok {
			return false
		}
		pat = pat[1:]
		segs = segs[1:]
	}
	return len(segs) == 0
}

func refCollectWorktreeGlobMatches(t *testing.T, canonRoot string, patterns []string) []string {
	t.Helper()
	wantNodeModules := false
	for _, g := range patterns {
		if strings.Contains(g, "node_modules") {
			wantNodeModules = true
			break
		}
	}
	matchedSet := make(map[string]struct{})
	err := filepath.WalkDir(canonRoot, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || p == canonRoot {
			return nil
		}
		name := d.Name()
		if name == ".git" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if name == "node_modules" && !wantNodeModules && d.IsDir() {
			return filepath.SkipDir
		}
		rel, err := filepath.Rel(canonRoot, p)
		if err != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		for _, g := range patterns {
			if refMatchGlobSegments(strings.Split(g, "/"), strings.Split(relSlash, "/")) {
				matchedSet[relSlash] = struct{}{}
				if d.IsDir() {
					return filepath.SkipDir
				}
				break
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("ref walk: %v", err)
	}
	out := make([]string, 0, len(matchedSet))
	for rel := range matchedSet {
		out = append(out, rel)
	}
	slices.Sort(out)
	return out
}

func TestCopyWorktreeFilesGlobEquivalence(t *testing.T) {
	repo := t.TempDir()
	files := []string{
		".git/config",
		".git/HEAD",
		"node_modules/pkg/index.js",
		"node_modules/pkg/.env.local",
		".env",
		".env.local",
		".env.prod",
		"config/local.json",
		"config/dev.json",
		"config/nested/deep.json",
		"packages/web/.env.local",
		"packages/api/.env.local",
		"packages/api/sub/.env.local",
		"services/auth/local.yaml",
		"services/auth/v2/local.yaml",
		"services/billing/local.yaml",
		"deep/a/b/c",
		"deep/a/x/b/c",
		"deep/a/x/b/y/c/file.txt",
		"dirmatch/sub/a.txt",
		"dirmatch/sub/nested/b.txt",
		"a/x.txt",
		"a-b/x.txt",
		"a/b/x.txt",
		"chars/a1.txt",
		"chars/b2.txt",
		"chars/c3.txt",
	}
	for _, rel := range files {
		writeFileForTest(t, filepath.Join(repo, filepath.FromSlash(rel)), rel)
	}

	canonRoot, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}

	cases := []struct {
		name     string
		patterns []string
	}{
		{name: "shallow_globs", patterns: []string{".env.*", "config/*.json"}},
		{name: "static_prefix", patterns: []string{"packages/*/.env.local"}},
		{name: "recursive_double_star", patterns: []string{"services/**/local.yaml"}},
		{name: "multi_double_star", patterns: []string{"**/a/**/b/**/c"}},
		{name: "consecutive_double_star", patterns: []string{"deep/**/**/a/**/**/c"}},
		{name: "dir_match_skipdir_trailing_star", patterns: []string{"dirmatch/*"}},
		{name: "dir_match_skipdir_double_star", patterns: []string{"dirmatch/**"}},
		{name: "ascii_sibling_and_child_prefixes", patterns: []string{"a/*.txt", "a-b/*.txt", "a/b/*.txt"}},
		{name: "char_class_and_qmark", patterns: []string{"chars/[a-b]?.txt"}},
		{name: "missing_static_prefix", patterns: []string{"does-not-exist/*.json", "packages/missing/*.env"}},
		{name: "skip_node_modules_by_default", patterns: []string{"**/.env.local"}},
		{name: "explicit_node_modules", patterns: []string{"node_modules/*/.env.local"}},
		{name: "invalid_glob_syntax", patterns: []string{"[bad", "config/[z-a].json", "config/a[.json"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := refCollectWorktreeGlobMatches(t, canonRoot, tc.patterns)
			wt := t.TempDir()
			got, err := copyWorktreeFiles(context.Background(), repo, wt, tc.patterns)
			if err != nil {
				t.Fatalf("copyWorktreeFiles(%v): %v", tc.patterns, err)
			}
			if !slices.Equal(got, want) {
				t.Fatalf("patterns %v:\n got: %v\nwant: %v", tc.patterns, got, want)
			}
		})
	}

	// Verify directory match copies nested subtree contents once.
	wtDir := t.TempDir()
	copied, err := copyWorktreeFiles(context.Background(), repo, wtDir, []string{"dirmatch/*"})
	if err != nil {
		t.Fatalf("copyWorktreeFiles dir match: %v", err)
	}
	if !slices.Equal(copied, []string{"dirmatch/sub"}) {
		t.Fatalf("expected [dirmatch/sub], got %v", copied)
	}
	if _, err := os.Stat(filepath.Join(wtDir, "dirmatch", "sub", "nested", "b.txt")); err != nil {
		t.Fatalf("expected nested file inside matched directory to be copied: %v", err)
	}
}

func TestCompiledWorktreeGlobMultiDoubleStarLinearTime(t *testing.T) {
	compiled := compileWorktreeGlobs([]string{"**/a/**/b/**/c/**/d/**/e"})
	if len(compiled) != 1 {
		t.Fatalf("expected 1 compiled glob, got %d", len(compiled))
	}
	g := compiled[0]

	// Deep non-matching path that triggers exponential backtracking in recursive matchers.
	nonMatch := make([]string, 0, 41)
	for i := 0; i < 10; i++ {
		nonMatch = append(nonMatch, "a", "b", "c", "d")
	}
	nonMatch = append(nonMatch, "z")

	start := time.Now()
	if g.match(nonMatch) {
		t.Fatal("expected non-matching deep path to return false")
	}
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Fatalf("multi-** match took too long (%v); expected linear time", elapsed)
	}

	matching := []string{"x", "a", "y", "b", "c", "z", "d", "w", "e"}
	if !g.match(matching) {
		t.Fatal("expected matching multi-** path to return true")
	}
}

func TestCopyWorktreeFilesPrunesVisitedEntries(t *testing.T) {
	repo := buildSyntheticLargeRepo(t)
	canonRoot, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}

	cases := []struct {
		name       string
		patterns   []string
		maxVisited int
		wantCount  int
	}{
		{
			name:       "two_shallow_patterns",
			patterns:   []string{".env.*", "config/*.json"},
			maxVisited: 15,
			wantCount:  4,
		},
		{
			name: "six_shallow_patterns",
			patterns: []string{
				".env.*",
				"config/*.json",
				".npmrc*",
				".tool-versions*",
				"local/*.yaml",
				"scripts/*.local.sh",
			},
			maxVisited: 15,
			wantCount:  4,
		},
		{
			name:       "static_prefix_only",
			patterns:   []string{"config/*.json"},
			maxVisited: 5,
			wantCount:  2,
		},
		{
			name:       "missing_static_prefix",
			patterns:   []string{"missing/sub/*.json"},
			maxVisited: 0,
			wantCount:  0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			visited := 0
			matched := make(map[string]struct{})
			err := collectWorktreeGlobMatches(context.Background(), canonRoot, tc.patterns, matched, func(string) {
				visited++
			})
			if err != nil {
				t.Fatalf("collectWorktreeGlobMatches: %v", err)
			}
			if len(matched) != tc.wantCount {
				t.Fatalf("matched %d entries, want %d (%v)", len(matched), tc.wantCount, matched)
			}
			if visited > tc.maxVisited {
				t.Fatalf("visited %d entries, want <= %d", visited, tc.maxVisited)
			}
		})
	}
}

func TestCopyWorktreeFilesGlobSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated privileges on Windows")
	}

	repo := t.TempDir()
	writeFileForTest(t, filepath.Join(repo, "shared", "base.env"), "OK=1\n")
	if err := os.MkdirAll(filepath.Join(repo, "links"), 0o755); err != nil {
		t.Fatalf("MkdirAll links: %v", err)
	}
	if err := os.Symlink(filepath.Join(repo, "shared", "base.env"), filepath.Join(repo, "links", "valid.env")); err != nil {
		t.Fatalf("Symlink valid: %v", err)
	}

	// Valid in-repo symlink matched by glob is copied.
	wt := t.TempDir()
	copied, err := copyWorktreeFiles(context.Background(), repo, wt, []string{"links/*.env"})
	if err != nil {
		t.Fatalf("copyWorktreeFiles valid symlink: %v", err)
	}
	if !slices.Equal(copied, []string{"links/valid.env"}) {
		t.Fatalf("expected [links/valid.env], got %v", copied)
	}
	data, err := os.ReadFile(filepath.Join(wt, "links", "valid.env"))
	if err != nil || string(data) != "OK=1\n" {
		t.Fatalf("unexpected copied symlink content: %q, err=%v", string(data), err)
	}

	// Escaping symlink matched by glob must be rejected.
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.env")
	writeFileForTest(t, outsideFile, "SECRET=bad\n")
	if err := os.MkdirAll(filepath.Join(repo, "escape"), 0o755); err != nil {
		t.Fatalf("MkdirAll escape: %v", err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(repo, "escape", "leak.env")); err != nil {
		t.Fatalf("Symlink escape: %v", err)
	}
	wtEscape := t.TempDir()
	if _, err := copyWorktreeFiles(context.Background(), repo, wtEscape, []string{"escape/*.env"}); err == nil || !strings.Contains(err.Error(), "escapes project root") {
		t.Fatalf("expected escapes project root error, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(wtEscape, "escape", "leak.env")); !os.IsNotExist(err) {
		t.Fatal("escaping symlink must not be copied")
	}

	// Symlinked intermediate directory in static prefix must not be traversed.
	writeFileForTest(t, filepath.Join(outsideDir, "sub", "outside.env"), "OUTSIDE=1\n")
	if err := os.Symlink(outsideDir, filepath.Join(repo, "symdir")); err != nil {
		t.Fatalf("Symlink symdir: %v", err)
	}
	wtSymDir := t.TempDir()
	copied, err = copyWorktreeFiles(context.Background(), repo, wtSymDir, []string{"symdir/sub/*.env"})
	if err != nil {
		t.Fatalf("copyWorktreeFiles symdir: %v", err)
	}
	if len(copied) != 0 {
		t.Fatalf("expected symlinked intermediate dir not to be traversed, got %v", copied)
	}

	// Symlinked final component of static prefix must not be followed by WalkDir.
	wtSymLeaf := t.TempDir()
	copied, err = copyWorktreeFiles(context.Background(), repo, wtSymLeaf, []string{"symdir/*.env"})
	if err != nil {
		t.Fatalf("copyWorktreeFiles symdir leaf: %v", err)
	}
	if len(copied) != 0 {
		t.Fatalf("expected symlinked static-prefix leaf dir not to be traversed, got %v", copied)
	}
}

func TestCopyWorktreeFilesContextCancel(t *testing.T) {
	repo := t.TempDir()
	writeFileForTest(t, filepath.Join(repo, ".env.local"), "A=1\n")
	writeFileForTest(t, filepath.Join(repo, "config", "a.json"), "{}")
	writeFileForTest(t, filepath.Join(repo, "config", "b.json"), "{}")

	// Already canceled context fails immediately with no copied files.
	canceledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	wt := t.TempDir()
	if _, err := copyWorktreeFiles(canceledCtx, repo, wt, []string{".env.*", "config/*.json"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	entries, err := os.ReadDir(wt)
	if err != nil || len(entries) != 0 {
		t.Fatalf("expected empty worktree after canceled copy, got %v (err=%v)", entries, err)
	}

	// Canceling mid-walk stops traversal promptly.
	canonRoot, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	midCtx, cancelMid := context.WithCancel(context.Background())
	visited := 0
	matched := make(map[string]struct{})
	err = collectWorktreeGlobMatches(midCtx, canonRoot, []string{".env.*", "config/*.json"}, matched, func(string) {
		visited++
		if visited == 1 {
			cancelMid()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled mid-walk, got %v", err)
	}
	if visited != 1 {
		t.Fatalf("expected walk to stop after first visit on cancel, visited %d", visited)
	}
}

func BenchmarkCopyWorktreeFiles(b *testing.B) {
	repo := buildSyntheticLargeRepo(b)

	cases := []struct {
		name     string
		patterns []string
		want     int
	}{
		{
			name:     "Direct4Files_NoGlob",
			patterns: []string{".env.local", ".env.test", "config/local.json", "config/dev.json"},
			want:     4,
		},
		{
			name:     "Glob2ShallowPatterns",
			patterns: []string{".env.*", "config/*.json"},
			want:     4,
		},
		{
			name: "Glob6ShallowPatterns",
			patterns: []string{
				".env.*",
				"config/*.json",
				".npmrc*",
				".tool-versions*",
				"local/*.yaml",
				"scripts/*.local.sh",
			},
			want: 4,
		},
		{
			name:     "GlobStaticPrefixOnly",
			patterns: []string{"config/*.json"},
			want:     2,
		},
	}

	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			wt := b.TempDir()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				copied, err := copyWorktreeFiles(context.Background(), repo, wt, tc.patterns)
				if err != nil {
					b.Fatalf("copyWorktreeFiles: %v", err)
				}
				if len(copied) != tc.want {
					b.Fatalf("copied %d files, want %d (%v)", len(copied), tc.want, copied)
				}
			}
		})
	}
}
