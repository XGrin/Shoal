//go:build !ios && !android

package localengine

import (
	"context"
	"encoding/json"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/daemon"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/rpcclient"
)

// TestMain allows the test binary itself to act as a detached shoald daemon when
// spawned with --shoal-engine-daemon, avoiding slow `go build` calls during unit tests.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "--shoal-engine-daemon" {
		fs := flag.NewFlagSet("shoald-test", flag.ExitOnError)
		dataDir := fs.String("data-dir", "", "")
		tokenFile := fs.String("token-file", "", "")
		codexBin := fs.String("codex-bin", "", "")
		acpBin := fs.String("acp-bin", "", "")
		_ = fs.Parse(os.Args[2:])
		if err := daemon.Run(context.Background(), daemon.Options{
			DataDir:   *dataDir,
			TokenFile: *tokenFile,
			CodexBin:  *codexBin,
			ACPBin:    *acpBin,
		}); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func terminatePID(pid int) {
	if pid <= 0 {
		return
	}
	if proc, err := os.FindProcess(pid); err == nil {
		if runtime.GOOS == "windows" {
			_ = proc.Kill()
		} else {
			_ = proc.Signal(syscall.SIGTERM)
		}
	}
}

func TestEnsureRunningSpawnsReusesAndReplacesStaleDiscovery(t *testing.T) {
	dataDir := t.TempDir()
	// Seed a stale engine.json pointing to a dead local port so EnsureRunning must detect and replace it.
	stale, _ := json.Marshal(DiscoveryInfo{
		EngineID: "stale-engine-id",
		URL:      "ws://127.0.0.1:1/rpc",
		PID:      999999,
	})
	if err := os.WriteFile(filepath.Join(dataDir, "engine.json"), stale, 0o600); err != nil {
		t.Fatalf("write stale engine.json: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	cfg := Config{
		DataDir:         dataDir,
		AllowSelfDaemon: true,
		ReadyTimeout:    8 * time.Second,
	}

	ep1, spawned, err := EnsureRunning(ctx, cfg)
	if err != nil {
		t.Fatalf("EnsureRunning (spawn): %v", err)
	}
	defer terminatePID(ep1.PID)

	if !spawned {
		t.Fatalf("expected first EnsureRunning to spawn a new daemon")
	}
	if ep1.EngineID == "" || ep1.EngineID == "stale-engine-id" || ep1.PID <= 0 {
		t.Fatalf("unexpected endpoint metadata: %+v", ep1)
	}

	// Persist a workspace through a client connection, then close the client (simulating UI close).
	c1, err := rpcclient.Dial(ctx, ep1.URL, ep1.Token)
	if err != nil {
		t.Fatalf("Dial c1: %v", err)
	}
	wsDir := t.TempDir()
	ws, err := c1.AddWorkspace(ctx, protocol.WorkspaceAddParams{Name: "proj-a", RootPath: wsDir})
	if err != nil {
		c1.Close()
		t.Fatalf("AddWorkspace: %v", err)
	}
	_ = c1.Close()

	// Second EnsureRunning must reuse the exact same running Engine without spawning another.
	ep2, spawned2, err := EnsureRunning(ctx, cfg)
	if err != nil {
		t.Fatalf("EnsureRunning (reuse): %v", err)
	}
	if spawned2 {
		t.Fatalf("expected second EnsureRunning to reuse existing daemon")
	}
	if ep2.PID != ep1.PID || ep2.EngineID != ep1.EngineID {
		t.Fatalf("expected same PID/EngineID across reconnect: got (%d,%s) want (%d,%s)", ep2.PID, ep2.EngineID, ep1.PID, ep1.EngineID)
	}

	// Reconnect and verify persisted workspace survived client close.
	c2, err := rpcclient.Dial(ctx, ep2.URL, ep2.Token)
	if err != nil {
		t.Fatalf("Dial c2: %v", err)
	}
	defer c2.Close()
	wss, err := c2.ListWorkspaces(ctx)
	if err != nil {
		t.Fatalf("ListWorkspaces: %v", err)
	}
	if len(wss) != 1 || wss[0].ID != ws.ID {
		t.Fatalf("expected workspace %s to survive client close, got %+v", ws.ID, wss)
	}

	// Verify graceful loopback system.shutdown stops the daemon cleanly and removes engine.json.
	if err := c2.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(filepath.Join(dataDir, "engine.json")); os.IsNotExist(err) {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "engine.json")); !os.IsNotExist(err) {
		t.Fatalf("expected engine.json removed after graceful shutdown")
	}
}

// Regression test for P1-1: stale engine.json pointing to an unrelated local HTTP server returning
// 401 Unauthorized must NOT be treated as a live auth failure when engine.lock is unheld.
func TestEnsureRunningRecoversFromStaleDiscoveryHitBy401Server(t *testing.T) {
	srv401 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unauthorized foreign service", http.StatusUnauthorized)
	}))
	defer srv401.Close()

	dataDir := t.TempDir()
	wsURL := "ws" + strings.TrimPrefix(srv401.URL, "http") + "/rpc"
	stale, _ := json.Marshal(DiscoveryInfo{
		EngineID: "dead-engine-id",
		URL:      wsURL,
		PID:      999998,
	})
	if err := os.WriteFile(filepath.Join(dataDir, "engine.json"), stale, 0o600); err != nil {
		t.Fatalf("write stale engine.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "engine.token"), []byte("stale-token-at-least-32-bytes-long-0000\n"), 0o600); err != nil {
		t.Fatalf("write stale engine.token: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	ep, spawned, err := EnsureRunning(ctx, Config{
		DataDir:         dataDir,
		AllowSelfDaemon: true,
		ReadyTimeout:    8 * time.Second,
	})
	if err != nil {
		t.Fatalf("EnsureRunning failed on stale 401 discovery: %v", err)
	}
	defer terminatePID(ep.PID)

	if !spawned || ep.EngineID == "dead-engine-id" || ep.URL == wsURL {
		t.Fatalf("expected fresh spawned daemon replacing stale 401 URL, got %+v spawned=%v", ep, spawned)
	}

	// Verify localengine.Stop shuts down the spawned daemon cleanly and releases engine.lock.
	if err := Stop(ctx, dataDir, ""); err != nil {
		t.Fatalf("Stop local engine: %v", err)
	}
	if _, err := Probe(ctx, dataDir, ""); err == nil {
		t.Fatalf("expected Probe to fail after Stop")
	}
}

func TestShouldRestartOutdatedLocal(t *testing.T) {
	dataDir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	ep, spawned, err := EnsureRunning(ctx, Config{
		DataDir:         dataDir,
		AllowSelfDaemon: true,
		ReadyTimeout:    8 * time.Second,
	})
	if err != nil || !spawned {
		t.Fatalf("EnsureRunning: spawned=%v err=%v", spawned, err)
	}
	defer func() {
		_ = Stop(context.Background(), dataDir, "")
		terminatePID(ep.PID)
	}()

	// 1. Current ProtocolMinor never triggers restart.
	if shouldRestartOutdatedLocal(ctx, Config{DataDir: dataDir, AllowSelfDaemon: true}, ep) {
		t.Fatal("expected current-version daemon not to restart")
	}

	// 2. Older ProtocolMinor with bundled self-daemon & idle sessions triggers restart.
	oldEP := ep
	oldEP.Hello.ProtocolMinor = protocol.ProtocolMinor - 1
	if !shouldRestartOutdatedLocal(ctx, Config{DataDir: dataDir, AllowSelfDaemon: true}, oldEP) {
		t.Fatal("expected idle outdated self-daemon to trigger restart")
	}

	// 3. Explicit external shoald binary path must not trigger self-daemon restart loop.
	fakeShoald := filepath.Join(t.TempDir(), "shoald")
	if err := os.WriteFile(fakeShoald, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if shouldRestartOutdatedLocal(ctx, Config{DataDir: dataDir, ShoaldPath: fakeShoald, AllowSelfDaemon: true}, oldEP) {
		t.Fatal("expected external shoald path not to trigger self-daemon restart")
	}
}
