package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/XGrin/Shoal/internal/engine"
	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/harness/acp"
	"github.com/XGrin/Shoal/internal/harness/codex"
	"github.com/XGrin/Shoal/internal/transport"
)

type discoveryInfo struct {
	EngineID  string `json:"engine_id"`
	URL       string `json:"url"`
	PID       int    `json:"pid"`
	StartedAt string `json:"started_at"`
}

func defaultDataDir() string {
	if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
		return filepath.Join(cfgDir, "shoal")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".shoal")
	}
	return ".shoal"
}

func main() {
	var (
		dataDir   = flag.String("data-dir", defaultDataDir(), "Engine data directory (holds SQLite DB, lock, discovery metadata)")
		listen    = flag.String("listen", "127.0.0.1:0", "WebSocket RPC listen address (default loopback ephemeral port)")
		tokenFile = flag.String("token-file", "", "Path to 0600 bearer token file (default <data-dir>/engine.token)")
		codexBin  = flag.String("codex-bin", "", "Optional explicit path to codex executable")
		acpBin    = flag.String("acp-bin", "", "Optional explicit path to claude-agent-acp executable")
	)
	flag.Parse()

	if !transport.IsLoopbackAddr(*listen) {
		fmt.Fprintf(os.Stderr, "shoald: refusing non-loopback plaintext ws:// listener %q (WSS remote mode arrives in Phase 4)\n", *listen)
		os.Exit(2)
	}

	if err := os.MkdirAll(*dataDir, 0o700); err != nil {
		fmt.Fprintf(os.Stderr, "shoald: create data dir: %v\n", err)
		os.Exit(1)
	}
	tokPath := *tokenFile
	if tokPath == "" {
		tokPath = filepath.Join(*dataDir, "engine.token")
	}
	tok, err := transport.LoadOrCreateTokenFile(tokPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "shoald: load/create token: %v\n", err)
		os.Exit(1)
	}

	eng, err := engine.Open(engine.Config{
		DataDir: *dataDir,
		Adapters: []harness.Adapter{
			codex.NewAdapter(codex.Config{Binary: *codexBin}),
			acp.NewClaudeAdapter(*acpBin),
		},
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "shoald: open engine: %v\n", err)
		os.Exit(1)
	}

	tokens := transport.NewTokenStore()
	tokens.AddToken("local-default", tok)

	srv := transport.NewServer(eng, tokens, transport.ServerOptions{
		LoopbackOnly: true,
	})
	wsURL, err := srv.Start(*listen)
	if err != nil {
		_ = eng.Close()
		fmt.Fprintf(os.Stderr, "shoald: listen %s: %v\n", *listen, err)
		os.Exit(1)
	}

	info := discoveryInfo{
		EngineID:  eng.EngineID(),
		URL:       wsURL,
		PID:       os.Getpid(),
		StartedAt: time.Now().UTC().Format(time.RFC3339),
	}
	discPath := filepath.Join(*dataDir, "engine.json")
	if b, err := json.MarshalIndent(info, "", "  "); err == nil {
		_ = os.WriteFile(discPath, b, 0o600)
	}
	defer os.Remove(discPath)

	// Print safe discovery metadata only (never log bearer tokens).
	out, _ := json.Marshal(info)
	fmt.Fprintln(os.Stdout, string(out))

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	<-sigCh

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Close(shutdownCtx)
	_ = eng.Close()
}
