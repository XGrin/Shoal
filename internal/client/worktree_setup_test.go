package client_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
)

func initClientTestGitRepo(t *testing.T) string {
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
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("commit", "-m", "init")
	return dir
}

func waitCondition(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("timed out waiting for condition")
}

func TestEngineClientWorktreeSetupSyncAcrossTwoClients(t *testing.T) {
	repo := initClientTestGitRepo(t)
	if err := os.WriteFile(filepath.Join(repo, ".worktreeinclude"), []byte(".env.local\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".env.local"), []byte("KEY=val\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, _, wsURL, tok := startTestEngineServer(t, &fakeAdapter{provider: protocol.ProviderCodex})
	desktop := client.NewEngineClient(client.EngineClientOptions{DeltaCoalesce: -1})
	defer desktop.Close()
	mobile := client.NewEngineClient(client.EngineClientOptions{DeltaCoalesce: -1})
	defer mobile.Close()

	desktop.AddHost(client.HostConfig{ID: "eng", Name: "Desktop", Kind: client.HostLocal, URL: wsURL, Token: tok})
	mobile.AddHost(client.HostConfig{ID: "eng", Name: "Mobile", Kind: client.HostRemote, URL: wsURL, Token: tok})

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := desktop.ConnectHost(ctx, "eng"); err != nil {
		t.Fatalf("desktop ConnectHost: %v", err)
	}
	if err := mobile.ConnectHost(ctx, "eng"); err != nil {
		t.Fatalf("mobile ConnectHost: %v", err)
	}

	hosts := desktop.Hosts()
	if len(hosts) != 1 || !slices.Contains(hosts[0].Features, protocol.FeatureWorktreeSetup) {
		t.Fatalf("expected host feature %q, got %+v", protocol.FeatureWorktreeSetup, hosts)
	}

	ws, err := desktop.AddWorkspace(ctx, "eng", "Repo", repo)
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}

	got, err := desktop.WorkspaceWorktreeSettings(ctx, "eng", ws.ID)
	if err != nil {
		t.Fatalf("WorkspaceWorktreeSettings: %v", err)
	}
	if !got.IncludeFilePresent || !slices.Equal(got.IncludePatterns, []string{".env.local"}) {
		t.Fatalf("unexpected include detection: %+v", got)
	}

	gate := filepath.Join(t.TempDir(), "pass-gate")
	cmdStr := `test -f "` + gate + `" || (echo "need gate" >&2; exit 7)`
	if runtime.GOOS == "windows" {
		cmdStr = `if not exist "` + gate + `" (echo need gate 1>&2 & exit /b 7)`
	}

	saved, err := desktop.SetWorkspaceWorktreeSettings(ctx, "eng", ws.ID, protocol.WorkspaceWorktreeSettings{
		DefaultWorkspace: protocol.WorktreeDefaultWorktree,
		BranchTemplate:   "{type}/{slug}/{issue}",
		SetupCommands:    []string{cmdStr},
		WaitForSetup:     true,
	})
	if err != nil {
		t.Fatalf("SetWorkspaceWorktreeSettings: %v", err)
	}
	if saved.Settings.DefaultWorkspace != protocol.WorktreeDefaultWorktree {
		t.Fatalf("unexpected saved default_workspace: %+v", saved.Settings)
	}

	// Mobile client receives updated workspace DefaultWorktreeMode via EventWorkspaceUpdated.
	waitCondition(t, 5*time.Second, func() bool {
		for _, w := range mobile.Workspaces("eng") {
			if w.ID == ws.ID && w.DefaultWorktreeMode == protocol.WorktreeDefaultWorktree {
				return true
			}
		}
		return false
	})

	sess, err := desktop.CreateSessionAt(ctx, "eng", ws.ID, client.ProviderCodex, "", client.SessionLocation{
		NewWorktree: true,
		BranchHint:  "fix login timeout #103",
	})
	if err != nil {
		t.Fatalf("CreateSessionAt: %v", err)
	}

	// Both desktop and mobile observe the failed setup state and exit code 7.
	hasStatus := func(c *client.EngineClient, want protocol.WorktreeSetupStatus) bool {
		for _, s := range c.Sessions("eng", ws.ID) {
			if s.ID == sess.ID && s.WorktreeSetup != nil && s.WorktreeSetup.Status == want {
				return true
			}
		}
		return false
	}
	waitCondition(t, 10*time.Second, func() bool {
		return hasStatus(desktop, protocol.WorktreeSetupFailed) && hasStatus(mobile, protocol.WorktreeSetupFailed)
	})

	// Mobile triggers Retry after fixing the gate; both clients observe Done.
	if err := os.WriteFile(gate, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := mobile.RetryWorktreeSetup(ctx, sess.Key()); err != nil {
		t.Fatalf("mobile RetryWorktreeSetup: %v", err)
	}
	waitCondition(t, 10*time.Second, func() bool {
		return hasStatus(desktop, protocol.WorktreeSetupDone) && hasStatus(mobile, protocol.WorktreeSetupDone)
	})

	// Second session skipped from mobile while failed.
	_ = os.Remove(gate)
	sess2, err := desktop.CreateSessionAt(ctx, "eng", ws.ID, client.ProviderCodex, "", client.SessionLocation{
		NewWorktree: true,
	})
	if err != nil {
		t.Fatalf("CreateSessionAt 2: %v", err)
	}
	waitCondition(t, 10*time.Second, func() bool {
		for _, s := range mobile.Sessions("eng", ws.ID) {
			if s.ID == sess2.ID && s.WorktreeSetup != nil && s.WorktreeSetup.Status == protocol.WorktreeSetupFailed {
				return true
			}
		}
		return false
	})
	if _, err := mobile.SkipWorktreeSetup(ctx, sess2.Key()); err != nil {
		t.Fatalf("mobile SkipWorktreeSetup: %v", err)
	}
	waitCondition(t, 10*time.Second, func() bool {
		for _, s := range desktop.Sessions("eng", ws.ID) {
			if s.ID == sess2.ID && s.WorktreeSetup != nil && s.WorktreeSetup.Status == protocol.WorktreeSetupSkipped {
				return true
			}
		}
		return false
	})
}
