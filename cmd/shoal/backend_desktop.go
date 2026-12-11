//go:build !ios && !android

package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/daemon"
	"github.com/XGrin/Shoal/internal/localengine"
	shoalui "github.com/XGrin/Shoal/internal/ui"
	"github.com/egoist/mygo"
)

type backendFlags struct {
	mockMode  *bool
	dataDir   *string
	shoaldBin *string
	codexBin  *string
	acpBin    *string
	workspace *string
}

func maybeRunEngineDaemon() {
	if len(os.Args) <= 1 || os.Args[1] != "--shoal-engine-daemon" {
		return
	}
	fs := flag.NewFlagSet("shoald", flag.ExitOnError)
	dataDir := fs.String("data-dir", daemon.DefaultDataDir(), "Engine data directory")
	listen := fs.String("listen", "127.0.0.1:0", "Loopback WebSocket RPC listen address")
	tokenFile := fs.String("token-file", "", "Path to bearer token file")
	codexBin := fs.String("codex-bin", "", "Optional explicit path to codex executable")
	acpBin := fs.String("acp-bin", "", "Optional explicit path to claude-agent-acp executable")
	_ = fs.Parse(os.Args[2:])

	if err := daemon.Run(context.Background(), daemon.Options{
		DataDir:   *dataDir,
		Listen:    *listen,
		TokenFile: *tokenFile,
		CodexBin:  *codexBin,
		ACPBin:    *acpBin,
	}); err != nil {
		fmt.Fprintf(os.Stderr, "shoal engine daemon: %v\n", err)
		os.Exit(1)
	}
	os.Exit(0)
}

func registerBackendFlags() backendFlags {
	return backendFlags{
		mockMode:  flag.Bool("mock", false, "run with Phase 1 mock client instead of local shoald Engine"),
		dataDir:   flag.String("data-dir", localengine.DefaultDataDir(), "local Engine data directory"),
		shoaldBin: flag.String("shoald", "", "optional explicit path to standalone shoald binary"),
		codexBin:  flag.String("codex-bin", "", "optional explicit path to codex executable"),
		acpBin:    flag.String("acp-bin", "", "optional explicit path to claude-agent-acp executable"),
		workspace: flag.String("workspace", "", "optional workspace folder path to register on startup"),
	}
}

func initClient(bf backendFlags, opts *shoalui.Options) (client.Client, func()) {
	if *bf.mockMode {
		return client.NewMockClient(client.MockOptions{}), nil
	}

	opts.PickDirectory = func() (string, error) {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Title:             "Select Project Folder",
			Directory:         true,
			CreateDirectories: true,
		})
		if err != nil || len(paths) == 0 {
			return "", err
		}
		return paths[0], nil
	}

	engCfg := localengine.Config{
		DataDir:         *bf.dataDir,
		ShoaldPath:      *bf.shoaldBin,
		CodexBin:        *bf.codexBin,
		ACPBin:          *bf.acpBin,
		AllowSelfDaemon: true,
		ReadyTimeout:    10 * time.Second,
	}

	ec := client.NewEngineClient(client.EngineClientOptions{
		ClientName:    "shoal-desktop",
		ClientVersion: "0.1.0",
		HostStore:     newPlatformHostStore(),
	})
	ec.AddHost(client.HostConfig{
		ID:   "local",
		Kind: client.HostLocal,
		ResolveEndpoint: func(ctx context.Context) (string, string, error) {
			ep, _, err := localengine.EnsureRunning(ctx, engCfg)
			if err != nil {
				return "", "", err
			}
			return ep.URL, ep.Token, nil
		},
	})

	// Restore any previously paired remote WSS hosts (tokens loaded from OS credential store).
	savedRemoteIDs, _ := ec.LoadSavedHosts()
	for _, rid := range savedRemoteIDs {
		rid := rid
		go func() {
			rctx, rcancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer rcancel()
			_ = ec.ConnectHost(rctx, rid)
		}()
	}

	// Connect off the main thread with budget exceeding EnsureRunning's worst-case startup (lock wait + spawn + probe),
	// waiting briefly (up to 1.5s) so warm already-running daemons paint with zero flash while slow cold starts
	// never block the native window from appearing.
	wsFlag := strings.TrimSpace(*bf.workspace)
	ready := make(chan struct{})
	go func() {
		defer close(ready)
		connCtx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
		defer cancel()
		if err := ec.ConnectHost(connCtx, "local"); err != nil {
			fmt.Fprintf(os.Stderr, "shoal: initial local engine connect failed (auto-retrying): %v\n", err)
			return
		}
		if wsFlag != "" {
			if _, err := ec.AddWorkspace(connCtx, "local", "", wsFlag); err != nil {
				fmt.Fprintf(os.Stderr, "shoal: add startup workspace %q: %v\n", wsFlag, err)
			}
		}
	}()
	select {
	case <-ready:
	case <-time.After(1500 * time.Millisecond):
	}

	// Closing desktop UI only disconnects WebSocket RPC; shoald keeps running independently.
	cleanup := func() {
		_ = ec.Close()
	}
	return ec, cleanup
}
