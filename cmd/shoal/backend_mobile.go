//go:build ios || android

package main

import (
	"context"
	"sync"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	shoalui "github.com/XGrin/Shoal/internal/ui"
	"github.com/egoist/mygo"
)

type backendFlags struct{}

func maybeRunEngineDaemon() {}

func registerBackendFlags() backendFlags { return backendFlags{} }

func wireDesktopWindowHooks(*shoalui.Options, *sync.Mutex, **mygo.Window, *bool, func() *shoalui.App) func(*mygo.Window) {
	return func(*mygo.Window) {}
}

// Mobile clients never bundle Engine, SQLite, PTY, or local Agent subprocesses.
// Saved remote WSS hosts are restored from PathUserData + OS Keychain/Keystore and connected asynchronously.
func initClient(_ backendFlags, opts *shoalui.Options) (client.Client, func()) {
	opts.PictureStore = client.NewPictureStore(platformAppDataDir())
	opts.DataDir = platformAppDataDir()
	opts.PickFiles = pickAttachmentPaths
	prefsStore := newPlatformPrefsStore()
	if opts != nil {
		opts.SidebarStore = prefsStore
		opts.GetInputPrefs = prefsStore.LoadInputPrefs
		opts.SetInputPrefs = prefsStore.SaveInputPrefs
		opts.GetLastSession = prefsStore.LoadLastSession
		opts.SetLastSession = prefsStore.SaveLastSession
		opts.GetAppPrefs = prefsStore.LoadAppPrefs
		opts.SetAppPrefs = prefsStore.SaveAppPrefs
	}
	ec := client.NewEngineClient(client.EngineClientOptions{
		ClientName:    "shoal-mobile",
		ClientVersion: "0.1.0",
		HostStore:     newPlatformHostStore(),
	})
	savedIDs, _ := ec.LoadSavedHosts()
	for _, rid := range savedIDs {
		rid := rid
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			_ = ec.ConnectHost(ctx, rid)
		}()
	}
	return ec, func() { _ = ec.Close() }
}
