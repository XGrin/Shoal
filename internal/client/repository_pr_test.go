package client_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
)

func TestEngineClientRepositoryPRFeatureAndBusyMapping(t *testing.T) {
	eng, _, wsURL, tok := startTestEngineServer(t, nil)

	repoDir := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) {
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
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "README.md")
	runGit("commit", "-m", "init")

	ec := client.NewEngineClient(client.EngineClientOptions{RPCTimeout: 5 * time.Second})
	defer ec.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ec.AddHost(client.HostConfig{
		ID:    "remote-engine",
		Name:  "Remote Engine",
		Kind:  client.HostRemote,
		URL:   wsURL,
		Token: tok,
	})
	if err := ec.ConnectHost(ctx, "remote-engine"); err != nil {
		t.Fatalf("ConnectHost: %v", err)
	}
	hosts := ec.Hosts()
	if len(hosts) != 1 || !slices.Contains(hosts[0].Features, protocol.FeatureRepositoryPR) {
		t.Fatalf("expected %q in host features, got %+v", protocol.FeatureRepositoryPR, hosts)
	}

	ws, err := ec.AddWorkspace(ctx, "remote-engine", "repo", repoDir)
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}

	// Verify pr.draft succeeds over RPC on a remote Engine host.
	draft, err := ec.Repository(ctx, "remote-engine", protocol.RepositoryRequest{
		WorkspaceID: ws.ID,
		Action:      "pr.draft",
		Base:        "main",
		Message:     "feat: remote draft",
		Language:    "en",
	})
	if err != nil {
		t.Fatalf("Repository pr.draft over RPC: %v", err)
	}
	if draft.PRTitle != "feat: remote draft" || draft.DraftSource != "commits" {
		t.Fatalf("unexpected remote pr.draft result: %+v", draft)
	}

	// Lock the checkout and confirm Repository maps RPC ErrCodeSessionBusy to client.ErrSessionBusy.
	release, err := eng.Store().BeginCheckoutAt(ws.ID, repoDir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	_, err = ec.Repository(ctx, "remote-engine", protocol.RepositoryRequest{
		WorkspaceID: ws.ID,
		Action:      "pr.create",
		Base:        "main",
		Title:       "feat: blocked while busy",
	})
	if !errors.Is(err, client.ErrSessionBusy) {
		t.Fatalf("Repository error while busy = %v, want errors.Is(client.ErrSessionBusy)", err)
	}
}
