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

type quitGuardApp interface {
	ShouldConfirmQuit() bool
	UnsavedFileCount() int
	ActiveRunningCount() int
	CurrentLang() shoalui.Lang
}

type desktopQuitGuard struct {
	mu        sync.Mutex
	confirmed bool
	prompt    func(parent *mygo.Window, title, msg, detail string, buttons []string) bool
}

func (g *desktopQuitGuard) handleBeforeQuit(app quitGuardApp, parent *mygo.Window, sessionEnding bool) bool {
	if sessionEnding {
		g.mu.Lock()
		g.confirmed = true
		g.mu.Unlock()
		return false
	}
	return g.confirmOrPrevent(app, parent)
}

func (g *desktopQuitGuard) handleWindowClose(app quitGuardApp, win *mygo.Window) bool {
	return g.confirmOrPrevent(app, win)
}

func (g *desktopQuitGuard) reset() {
	g.mu.Lock()
	g.confirmed = false
	g.mu.Unlock()
}

func (g *desktopQuitGuard) confirmOrPrevent(app quitGuardApp, parent *mygo.Window) bool {
	g.mu.Lock()
	alreadyConfirmed := g.confirmed
	g.mu.Unlock()
	if alreadyConfirmed || app == nil {
		return false
	}
	unsaved := app.UnsavedFileCount()
	if !app.ShouldConfirmQuit() && unsaved == 0 {
		return false
	}
	title, msg, detail, buttons := quitConfirmPrompt(app.CurrentLang(), app.ActiveRunningCount(), unsaved)
	if !g.prompt(parent, title, msg, detail, buttons) {
		return true
	}
	g.mu.Lock()
	g.confirmed = true
	g.mu.Unlock()
	return false
}

func wireDesktopWindowHooks(opts *shoalui.Options, winMu *sync.Mutex, mainWin **mygo.Window, pendingAlwaysOnTop *bool, getApp func() *shoalui.App) func(*mygo.Window) {
	opts.SetAlwaysOnTop = func(on bool) {
		winMu.Lock()
		*pendingAlwaysOnTop = on
		w := *mainWin
		winMu.Unlock()
		if w != nil {
			w.SetAlwaysOnTop(on)
		}
	}
	guard := &desktopQuitGuard{
		prompt: func(parent *mygo.Window, title, msg, detail string, buttons []string) bool {
			res, err := mygo.Dialog.Message(mygo.MessageOptions{
				Parent:        parent,
				Title:         title,
				Message:       msg,
				Detail:        detail,
				Buttons:       buttons,
				DefaultButton: 1,
				CancelButton:  1,
			})
			return err == nil && res.Button == 0
		},
	}
	mygo.App.OnQuitCanceled(guard.reset)
	mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
		var app quitGuardApp
		if a := getApp(); a != nil {
			app = a
		}
		winMu.Lock()
		parent := *mainWin
		winMu.Unlock()
		if guard.handleBeforeQuit(app, parent, e.SessionEnding) {
			e.PreventDefault()
		}
	})
	return func(w *mygo.Window) {
		if w == nil {
			return
		}
		w.OnClose(func(e *mygo.CloseEvent) {
			var app quitGuardApp
			if a := getApp(); a != nil {
				app = a
			}
			if guard.handleWindowClose(app, e.Window) {
				e.PreventDefault()
			}
		})
	}
}

func quitConfirmPrompt(lang shoalui.Lang, running, unsaved int) (title, msg, detail string, buttons []string) {
	var details []string
	if lang == shoalui.LangEN {
		title = "Quit Shoal?"
		msg = "Are you sure you want to quit Shoal?"
		buttons = []string{"Quit", "Cancel"}
		if running > 0 {
			details = append(details, fmt.Sprintf("%d active session(s) are still running.", running))
		}
		if unsaved == 1 {
			details = append(details, "1 unsaved file has changes that will be lost.")
		} else if unsaved > 1 {
			details = append(details, fmt.Sprintf("%d unsaved files have changes that will be lost.", unsaved))
		}
		return title, msg, strings.Join(details, "\n"), buttons
	}
	title = "退出 Shoal？"
	msg = "确定要退出 Shoal 吗？"
	buttons = []string{"退出", "取消"}
	if running > 0 {
		details = append(details, fmt.Sprintf("当前有 %d 个活跃会话仍在运行。", running))
	}
	if unsaved > 0 {
		details = append(details, fmt.Sprintf("当前有 %d 个未保存的文件编辑，退出后将会丢失。", unsaved))
	}
	return title, msg, strings.Join(details, "\n"), buttons
}

func initClient(bf backendFlags, opts *shoalui.Options) (client.Client, func()) {
	if *bf.mockMode {
		opts.DataDir = platformAppDataDir()
		mockOpenAtLogin := false
		opts.GetOpenAtLogin = func() bool { return mockOpenAtLogin }
		opts.SetOpenAtLogin = func(on bool) error { mockOpenAtLogin = on; return nil }
		opts.SetKeepAwake = func(bool) {}
		mockOpts := client.MockOptions{
			IncludeResumeFixtures:          os.Getenv("SHOAL_MOCK_RESUME_STATES") == "1",
			IncludeWorktreeSetupFixtures:   os.Getenv("SHOAL_MOCK_WORKTREE_SETUP") == "1",
			IncludePlanFixtures:            os.Getenv("SHOAL_MOCK_PLAN") == "1",
			IncludeMilestoneFixtures:       os.Getenv("SHOAL_MOCK_MILESTONES") == "1",
			IncludeAuthFixtures:            os.Getenv("SHOAL_MOCK_AUTH") == "1",
			IncludeSidebarShowcaseFixtures: os.Getenv("SHOAL_MOCK_SIDEBAR_SHOWCASE") == "1",
		}
		if os.Getenv("SHOAL_MOCK_GIT_PR") == "1" {
			return client.NewMockGitPRClient(mockOpts), nil
		}
		mc := client.NewMockClient(mockOpts)
		if os.Getenv("SHOAL_MOCK_FILES") == "1" {
			return client.WithMockRepository(mc, os.Getenv("SHOAL_MOCK_FILES_CONFLICT") == "1"), nil
		}
		if mockOpts.IncludeSidebarShowcaseFixtures {
			return client.WithMockSidebarShowcase(mc), nil
		}
		return mc, nil
	}

	opts.PickFiles = pickAttachmentPaths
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
	opts.DataDir = platformAppDataDir()
	prefsStore := newPlatformPrefsStore()
	opts.GetLocalEnginePrefs = prefsStore.Load
	opts.SetLocalEnginePrefs = prefsStore.Save
	opts.SidebarStore = prefsStore
	opts.GetInputPrefs = prefsStore.LoadInputPrefs
	opts.SetInputPrefs = prefsStore.SaveInputPrefs
	opts.GetLastSession = prefsStore.LoadLastSession
	opts.SetLastSession = prefsStore.SaveLastSession
	opts.GetAppPrefs = prefsStore.LoadAppPrefs
	opts.SetAppPrefs = prefsStore.SaveAppPrefs
	opts.GetOpenAtLogin = mygo.App.OpenAtLogin
	opts.SetOpenAtLogin = mygo.App.SetOpenAtLogin
	var keepAwakeMu sync.Mutex
	var releaseKeepAwake func()
	opts.SetKeepAwake = func(on bool) {
		keepAwakeMu.Lock()
		defer keepAwakeMu.Unlock()
		if on {
			if releaseKeepAwake == nil {
				releaseKeepAwake = mygo.Power.KeepAwake("Shoal active session", false)
			}
			return
		}
		if releaseKeepAwake != nil {
			releaseKeepAwake()
			releaseKeepAwake = nil
		}
	}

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
		keepAwakeMu.Lock()
		if releaseKeepAwake != nil {
			releaseKeepAwake()
			releaseKeepAwake = nil
		}
		keepAwakeMu.Unlock()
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
