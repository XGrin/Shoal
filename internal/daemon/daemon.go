package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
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

// DiscoveryInfo is persisted atomically at <data-dir>/engine.json so local clients
// can locate the active loopback RPC endpoint and verify its Engine UUID.
type DiscoveryInfo struct {
	EngineID  string `json:"engine_id"`
	URL       string `json:"url"`
	PID       int    `json:"pid"`
	StartedAt string `json:"started_at"`
}

// Options configures a standalone or detached local shoald Engine daemon.
type Options struct {
	DataDir        string
	Listen         string
	TokenFile      string
	CodexBin       string
	ACPBin         string
	Adapters       []harness.Adapter
	Stdout         io.Writer
	PrintDiscovery bool
}

// DefaultDataDir returns the platform-conventional Engine data directory.
func DefaultDataDir() string {
	if env := os.Getenv("SHOAL_DATA_DIR"); env != "" {
		return env
	}
	if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
		return filepath.Join(cfgDir, "shoal")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".shoal")
	}
	return ".shoal"
}

// Run starts the Headless Engine + loopback WebSocket RPC server and blocks until
// ctx is canceled, SIGINT/SIGTERM is received, or a loopback system.shutdown RPC arrives.
func Run(ctx context.Context, opts Options) error {
	if opts.DataDir == "" {
		opts.DataDir = DefaultDataDir()
	}
	if opts.Listen == "" {
		opts.Listen = "127.0.0.1:0"
	}
	if !transport.IsLoopbackAddr(opts.Listen) {
		return fmt.Errorf("refusing non-loopback plaintext ws:// listener %q (WSS remote mode arrives in Phase 4)", opts.Listen)
	}
	if err := os.MkdirAll(opts.DataDir, 0o700); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}

	adapters := opts.Adapters
	if len(adapters) == 0 {
		adapters = []harness.Adapter{
			codex.NewAdapter(codex.Config{Binary: opts.CodexBin}),
			acp.NewClaudeAdapter(opts.ACPBin),
		}
	}

	// Acquire the data-dir instance lock BEFORE creating/loading the bearer token file
	// so two racing startups can never overwrite each other's token on disk.
	eng, err := engine.Open(engine.Config{
		DataDir:  opts.DataDir,
		Adapters: adapters,
	})
	if err != nil {
		return fmt.Errorf("open engine: %w", err)
	}

	tokPath := opts.TokenFile
	if tokPath == "" {
		tokPath = filepath.Join(opts.DataDir, "engine.token")
	}
	tok, err := transport.LoadOrCreateTokenFile(tokPath)
	if err != nil {
		_ = eng.Close()
		return fmt.Errorf("load/create token: %w", err)
	}

	tokens := transport.NewTokenStore()
	tokens.AddToken("local-default", tok)

	runCtx, runCancel := context.WithCancel(ctx)
	defer runCancel()

	srv := transport.NewServer(eng, tokens, transport.ServerOptions{
		LoopbackOnly: true,
		OnShutdown:   runCancel,
	})
	wsURL, err := srv.Start(opts.Listen)
	if err != nil {
		_ = eng.Close()
		return fmt.Errorf("listen %s: %w", opts.Listen, err)
	}

	info := DiscoveryInfo{
		EngineID:  eng.EngineID(),
		URL:       wsURL,
		PID:       os.Getpid(),
		StartedAt: time.Now().UTC().Format(time.RFC3339),
	}
	discPath := filepath.Join(opts.DataDir, "engine.json")
	if err := writeDiscoveryAtomic(discPath, info); err != nil {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = srv.Close(shutdownCtx)
		cancel()
		_ = eng.Close()
		return fmt.Errorf("write discovery metadata: %w", err)
	}
	defer removeDiscoveryIfOwned(discPath, info.PID)

	if opts.PrintDiscovery {
		w := opts.Stdout
		if w == nil {
			w = os.Stdout
		}
		// Never print bearer tokens; only safe discovery metadata.
		out, _ := json.Marshal(info)
		_, _ = fmt.Fprintln(w, string(out))
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	select {
	case <-runCtx.Done():
	case <-sigCh:
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Close(shutdownCtx)
	return eng.Close()
}

func writeDiscoveryAtomic(path string, info DiscoveryInfo) error {
	b, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	var renameErr error
	for attempt := 0; attempt < 10; attempt++ {
		renameErr = os.Rename(tmp, path)
		if renameErr == nil {
			return nil
		}
		time.Sleep(25 * time.Millisecond)
	}
	_ = os.Remove(tmp)
	return renameErr
}

func removeDiscoveryIfOwned(path string, pid int) {
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var cur DiscoveryInfo
	if json.Unmarshal(b, &cur) == nil && cur.PID == pid {
		_ = os.Remove(path)
	}
}
