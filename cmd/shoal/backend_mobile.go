//go:build ios || android

package main

import (
	"github.com/XGrin/Shoal/internal/client"
	shoalui "github.com/XGrin/Shoal/internal/ui"
)

type backendFlags struct{}

func maybeRunEngineDaemon() {}

func registerBackendFlags() backendFlags { return backendFlags{} }

// Mobile clients never bundle Engine, SQLite, PTY, or local Agent subprocesses.
// Phase 4 populates remote WSS hosts via user pairing; start cleanly with an empty client.
func initClient(_ backendFlags, _ *shoalui.Options) (client.Client, func()) {
	ec := client.NewEngineClient(client.EngineClientOptions{
		ClientName:    "shoal-mobile",
		ClientVersion: "0.1.0",
	})
	return ec, func() { _ = ec.Close() }
}
