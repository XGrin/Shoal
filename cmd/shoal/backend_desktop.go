//go:build !ios && !android

package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"sync"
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
	piBin     *string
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
	piBin := fs.String("pi-bin", "", "Optional explicit path to pi executable")
	_ = fs.Parse(os.Args[2:])

	if err := daemon.Run(context.Background(), daemon.Options{
		DataDir:   *dataDir,
		Listen:    *listen,
		TokenFile: *tokenFile,
		CodexBin:  *codexBin,
		ACPBin:    *acpBin,
		PiBin:     *piBin,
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
		piBin:     flag.String("pi-bin", "", "optional explicit path to pi executable"),
		workspace: flag.String("workspace", "", "optional workspace folder path to register on startup"),
	}
}

func initClient(bf backendFlags, opts *shoalui.Options) (client.Client, func()) {
	if *bf.mockMode {
		return client.NewMockClient(client.MockOptions{}), nil
	}

	opts.PickFiles = func() ([]string, error) { return mygo.Dialog.Open(mygo.OpenDialogOptions{Multiple: true}) }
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
		PiBin:           *bf.piBin,
		AllowSelfDaemon: true,
		ReadyTimeout:    10 * time.Second,
	}

	opts.PictureStore = client.NewPictureStore(platformAppDataDir())
	prefsStore := newPlatformPrefsStore()
	opts.GetLocalEnginePrefs = prefsStore.Load
	opts.SetLocalEnginePrefs = prefsStore.Save
	opts.GetAgentPrefs = prefsStore.LoadAgentPrefs
	opts.SetAgentPrefs = prefsStore.SaveAgentPrefs
	opts.SidebarStore = prefsStore
	opts.GetInputPrefs = prefsStore.LoadInputPrefs
	opts.SetInputPrefs = prefsStore.SaveInputPrefs
	opts.GetLastSession = prefsStore.LoadLastSession
	opts.SetLastSession = prefsStore.SaveLastSession

	ec := client.NewEngineClient(client.EngineClientOptions{
		ClientName:    "shoal-desktop",
		ClientVersion: "0.1.0",
		HostStore:     newPlatformHostStore(),
	})

	var (
		localMu      sync.Mutex
		startCancel  context.CancelFunc
		startDone    chan struct{}
		stopGen      uint64
		localStopped bool
	)

	localHostCfg := client.HostConfig{
		ID:   "local",
		Kind: client.HostLocal,
		ResolveEndpoint: func(ctx context.Context) (string, string, error) {
			localMu.Lock()
			if localStopped {
				localMu.Unlock()
				return "", "", context.Canceled
			}
			myGen := stopGen
			localMu.Unlock()
			ep, _, err := localengine.EnsureRunning(ctx, engCfg)
			if err != nil {
				return "", "", err
			}
			localMu.Lock()
			aborted := localStopped || stopGen != myGen
			localMu.Unlock()
			if aborted {
				// A Stop/Quit raced with EnsureRunning; do not hand back a stale endpoint.
				return "", "", context.Canceled
			}
			return ep.URL, ep.Token, nil
		},
	}
	ensureLocalRegistered := func() {
		for _, h := range ec.Hosts() {
			if h.ID == "local" {
				return
			}
		}
		ec.AddHost(localHostCfg)
	}

	cancelAndWaitStart := func() {
		localMu.Lock()
		localStopped = true
		stopGen++
		cancel := startCancel
		done := startDone
		localMu.Unlock()
		if cancel != nil {
			cancel()
		}
		if done != nil {
			<-done
		}
	}

	startLocalAsync := func(wsPath string) <-chan struct{} {
		localMu.Lock()
		if startDone != nil {
			prevCancel := startCancel
			prevDone := startDone
			localMu.Unlock()
			if prevCancel != nil {
				prevCancel()
			}
			<-prevDone
			localMu.Lock()
		}
		localStopped = false
		stopGen++
		runCtx, runCancel := context.WithTimeout(context.Background(), 18*time.Second)
		done := make(chan struct{})
		startCancel = runCancel
		startDone = done
		localMu.Unlock()

		ensureLocalRegistered()
		go func() {
			defer func() {
				runCancel()
				localMu.Lock()
				if startDone == done {
					startCancel = nil
					startDone = nil
				}
				localMu.Unlock()
				close(done)
			}()
			if err := ec.ConnectHost(runCtx, "local"); err != nil {
				if runCtx.Err() == nil {
					fmt.Fprintf(os.Stderr, "shoal: local engine connect failed: %v\n", err)
				}
				return
			}
			if wsPath != "" {
				if _, err := ec.AddWorkspace(runCtx, "local", "", wsPath); err != nil {
					fmt.Fprintf(os.Stderr, "shoal: add startup workspace %q: %v\n", wsPath, err)
				}
			}
		}()
		return done
	}

	opts.StartLocalEngine = func(ctx context.Context) error {
		localMu.Lock()
		if startDone != nil {
			prevDone := startDone
			localMu.Unlock()
			select {
			case <-prevDone:
			case <-ctx.Done():
				return ctx.Err()
			}
			localMu.Lock()
		}
		localStopped = false
		stopGen++
		runCtx, runCancel := context.WithCancel(ctx)
		done := make(chan struct{})
		startCancel = runCancel
		startDone = done
		localMu.Unlock()

		defer func() {
			runCancel()
			localMu.Lock()
			if startDone == done {
				startCancel = nil
				startDone = nil
			}
			localMu.Unlock()
			close(done)
		}()

		ensureLocalRegistered()
		return ec.ConnectHost(runCtx, "local")
	}
	opts.StopLocalEngine = func(ctx context.Context) error {
		cancelAndWaitStart()
		ec.DetachLocalHost("local")
		return localengine.Stop(ctx, engCfg.DataDir, engCfg.TokenFile)
	}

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

	wsFlag := strings.TrimSpace(*bf.workspace)
	launchPrefs := prefsStore.Load()
	if launchPrefs.AutoStartOnLaunch || wsFlag != "" {
		ready := startLocalAsync(wsFlag)
		select {
		case <-ready:
		case <-time.After(1500 * time.Millisecond):
		}
	}

	cleanup := func() {
		cancelAndWaitStart()
		_ = ec.Close()
		if prefsStore.Load().StopOnExit {
			shutCtx, cancel := context.WithTimeout(context.Background(), 4500*time.Millisecond)
			defer cancel()
			if err := localengine.Stop(shutCtx, engCfg.DataDir, engCfg.TokenFile); err != nil {
				fmt.Fprintf(os.Stderr, "shoal: stop local engine on exit: %v\n", err)
			}
		}
	}
	return ec, cleanup
}
