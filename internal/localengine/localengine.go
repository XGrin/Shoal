//go:build !ios && !android

package localengine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/platform"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/rpcclient"
)

const (
	defaultReadyTimeout = 10 * time.Second
	probeTimeout        = 2500 * time.Millisecond
	lockWaitTimeout     = 4 * time.Second
	pollInterval        = 60 * time.Millisecond
)

// DiscoveryInfo mirrors <data-dir>/engine.json written atomically by shoald.
type DiscoveryInfo struct {
	EngineID  string `json:"engine_id"`
	URL       string `json:"url"`
	PID       int    `json:"pid"`
	StartedAt string `json:"started_at"`
}

// Endpoint is a verified local shoald Engine connection target.
type Endpoint struct {
	URL      string
	Token    string
	EngineID string
	PID      int
	DataDir  string
	Hello    protocol.HelloResult
}

// Config configures local Engine discovery and detached auto-launch.
type Config struct {
	DataDir         string
	TokenFile       string
	ShoaldPath      string
	CodexBin        string
	ACPBin          string
	PiBin           string
	AllowSelfDaemon bool
	ReadyTimeout    time.Duration
	// ExtraEnv is optionally appended to the spawned daemon environment (used by tests).
	ExtraEnv []string
}

// DefaultDataDir returns the platform-conventional local Engine data directory.
func DefaultDataDir() string {
	if env := strings.TrimSpace(os.Getenv("SHOAL_DATA_DIR")); env != "" {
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

// Probe reads <data-dir>/engine.json and engine.token, verifies that a live Engine holds the
// instance lock for dataDir (so stale discovery metadata pointing to a reused port can never
// masquerade as a live auth failure), validates loopback URL, dials with Bearer auth, and
// verifies Engine UUID + protocol major via system.hello.
func Probe(ctx context.Context, dataDir, tokenFile string) (Endpoint, error) {
	return probeLocked(ctx, dataDir, tokenFile, 0)
}

func probeLocked(ctx context.Context, dataDir, tokenFile string, expectedPID int) (Endpoint, error) {
	if dataDir == "" {
		dataDir = DefaultDataDir()
	}
	holderPID, held := platform.HolderPID(dataDir)
	if !held {
		return Endpoint{}, fmt.Errorf("no live engine holds instance lock in %s", dataDir)
	}

	info, err := readDiscovery(filepath.Join(dataDir, "engine.json"))
	if err != nil {
		return Endpoint{}, err
	}
	// If discovery PID does not match the live lock holder (when known), the file is stale.
	if holderPID != "" && holderPID != "unknown" && info.PID > 0 && strconv.Itoa(info.PID) != holderPID {
		return Endpoint{}, fmt.Errorf("stale discovery metadata: file pid=%d lock holder=%s", info.PID, holderPID)
	}
	// When waiting for a newly spawned daemon, ignore pre-existing discovery files from dead PIDs.
	if expectedPID > 0 && info.PID != expectedPID && (holderPID == "" || holderPID == "unknown" || strconv.Itoa(info.PID) != holderPID) {
		return Endpoint{}, fmt.Errorf("waiting for spawned daemon pid=%d (found pid=%d)", expectedPID, info.PID)
	}

	if !isLoopbackWSURL(info.URL) {
		return Endpoint{}, fmt.Errorf("refusing non-loopback local engine URL %q", info.URL)
	}
	tokPath := tokenFile
	if tokPath == "" {
		tokPath = filepath.Join(dataDir, "engine.token")
	}
	token, err := readToken(tokPath)
	if err != nil {
		return Endpoint{}, err
	}

	dialCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	c, err := rpcclient.Dial(dialCtx, info.URL, token)
	if err != nil {
		return Endpoint{}, err
	}
	defer c.Close()

	hello, err := c.Hello(dialCtx, protocol.HelloParams{
		ClientName:    "shoal-desktop",
		ClientVersion: "0.1.0",
	})
	if err != nil {
		return Endpoint{}, err
	}
	if hello.ProtocolMajor != protocol.ProtocolMajor {
		return Endpoint{}, fmt.Errorf("local engine protocol major %d incompatible with client %d", hello.ProtocolMajor, protocol.ProtocolMajor)
	}
	if info.EngineID != "" && hello.EngineID != info.EngineID {
		return Endpoint{}, fmt.Errorf("local engine identity mismatch: discovery=%s hello=%s", info.EngineID, hello.EngineID)
	}
	return Endpoint{
		URL:      info.URL,
		Token:    token,
		EngineID: hello.EngineID,
		PID:      info.PID,
		DataDir:  dataDir,
		Hello:    hello,
	}, nil
}

// EnsureRunning locates a healthy, authenticated local shoald Engine for cfg.DataDir,
// or spawns a detached one that survives after the desktop UI closes.
// Returns the verified Endpoint and whether this call spawned a new daemon.
func EnsureRunning(ctx context.Context, cfg Config) (Endpoint, bool, error) {
	if cfg.DataDir == "" {
		cfg.DataDir = DefaultDataDir()
	}
	if cfg.ReadyTimeout <= 0 {
		cfg.ReadyTimeout = defaultReadyTimeout
	}

	// 1. Check whether a live Engine currently holds the dataDir instance lock.
	if _, held := platform.HolderPID(cfg.DataDir); held {
		if ep, err := probeLocked(ctx, cfg.DataDir, cfg.TokenFile, 0); err == nil {
			if !shouldRestartOutdatedLocal(ctx, cfg, ep) {
				return ep, false, nil
			}
			// An older bundled self-daemon with no active turns is running; restart it cleanly so
			// newly added RPC methods match the current desktop binary.
			if stopErr := Stop(ctx, cfg.DataDir, cfg.TokenFile); stopErr != nil {
				return ep, false, nil
			}
		} else if errors.Is(err, rpcclient.ErrAuthFailed) {
			return Endpoint{}, false, fmt.Errorf("local engine rejected bearer token in %s: %w", cfg.DataDir, err)
		} else {
			// Lock is held by a starting Engine (e.g. running migrations); wait briefly for engine.json.
			waitCtx, cancel := context.WithTimeout(ctx, lockWaitTimeout)
			ep, err := pollUntilReady(waitCtx, cfg.DataDir, cfg.TokenFile, 0)
			cancel()
			if err == nil {
				if !shouldRestartOutdatedLocal(ctx, cfg, ep) {
					return ep, false, nil
				}
				if stopErr := Stop(ctx, cfg.DataDir, cfg.TokenFile); stopErr != nil {
					return ep, false, nil
				}
			} else if errors.Is(err, rpcclient.ErrAuthFailed) {
				return Endpoint{}, false, err
			} else if _, stillHeld := platform.HolderPID(cfg.DataDir); stillHeld {
				// If lock is STILL held after wait, do not spawn a guaranteed-to-fail duplicate.
				return Endpoint{}, false, fmt.Errorf("local engine holds lock in %s but is not responding: %w", cfg.DataDir, err)
			}
		}
	} else {
		// Lock is not held: any leftover engine.json is guaranteed stale (e.g. SIGKILL / TerminateProcess).
		_ = os.Remove(filepath.Join(cfg.DataDir, "engine.json"))
	}

	// 2. Resolve shoald command (standalone shoald preferred; self-daemon fallback for packaged desktop bundles).
	if err := ctx.Err(); err != nil {
		return Endpoint{}, false, err
	}
	bin, args, err := ResolveCommand(cfg)
	if err != nil {
		return Endpoint{}, false, err
	}

	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return Endpoint{}, false, fmt.Errorf("create engine data dir: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return Endpoint{}, false, err
	}
	logPath := filepath.Join(cfg.DataDir, "engine.log")
	childPID, err := spawnDetached(bin, args, cfg.ExtraEnv, logPath)
	if err != nil {
		return Endpoint{}, false, fmt.Errorf("launch local shoald: %w", err)
	}

	// 3. Poll until the spawned Engine acquires the lock, writes engine.json, and passes authenticated Hello.
	readyCtx, cancel := context.WithTimeout(ctx, cfg.ReadyTimeout)
	defer cancel()
	ep, err := pollUntilReady(readyCtx, cfg.DataDir, cfg.TokenFile, childPID)
	if err != nil {
		return Endpoint{}, false, fmt.Errorf("local shoald did not become ready within %s (check %s): %w", cfg.ReadyTimeout, logPath, err)
	}
	return ep, true, nil
}

// Stop gracefully shuts down the local shoald Engine for dataDir via authenticated loopback
// system.shutdown and waits briefly for it to release its instance lock. Returns nil if no
// Engine is currently running for dataDir.
func Stop(ctx context.Context, dataDir, tokenFile string) error {
	if dataDir == "" {
		dataDir = DefaultDataDir()
	}
	if _, held := platform.HolderPID(dataDir); !held {
		return nil
	}
	ep, err := Probe(ctx, dataDir, tokenFile)
	if err != nil {
		return err
	}
	c, err := rpcclient.Dial(ctx, ep.URL, ep.Token)
	if err != nil {
		return err
	}
	shutErr := c.Shutdown(ctx)
	_ = c.Close()

	// Wait for the daemon to exit and release its instance lock before reporting success.
	// Align with daemon shutdown (5s HTTP drain + 8s Engine CancelGrace).
	const stopLockTimeout = 15 * time.Second
	deadline := time.NewTimer(stopLockTimeout)
	defer deadline.Stop()
	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, held := platform.HolderPID(dataDir); !held {
			return nil
		}
		select {
		case <-ctx.Done():
			if shutErr != nil {
				return shutErr
			}
			return fmt.Errorf("local engine did not release lock before context cancelled: %w", ctx.Err())
		case <-deadline.C:
			if shutErr != nil {
				return shutErr
			}
			return fmt.Errorf("local engine did not release instance lock within %s", stopLockTimeout)
		case <-ticker.C:
		}
	}
}

// shouldRestartOutdatedLocal returns true only when the running local daemon has an older
// ProtocolMinor than this binary, ResolveCommand will launch our bundled self-daemon (guaranteeing
// an actual upgrade rather than respawning an outdated PATH shoald in a loop), and no turn is active.
func shouldRestartOutdatedLocal(ctx context.Context, cfg Config, ep Endpoint) bool {
	if ep.Hello.ProtocolMinor >= protocol.ProtocolMinor {
		return false
	}
	_, args, err := ResolveCommand(cfg)
	if err != nil {
		return false
	}
	selfDaemon := false
	for _, a := range args {
		if a == "--shoal-engine-daemon" {
			selfDaemon = true
			break
		}
	}
	if !selfDaemon {
		return false
	}
	checkCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	c, err := rpcclient.Dial(checkCtx, ep.URL, ep.Token)
	if err != nil {
		return false
	}
	defer c.Close()
	var res protocol.SessionListResult
	if err := c.Call(checkCtx, protocol.MethodSessionList, protocol.SessionListParams{Limit: 500}, &res); err != nil {
		return false
	}
	for _, sess := range res.Sessions {
		if sess.ActiveTurnID != "" || sess.WaitingForSubagents {
			return false
		}
	}
	return true
}

// ResolveCommand finds the local shoald executable and builds its startup argument vector.
func ResolveCommand(cfg Config) (string, []string, error) {
	dataDir := cfg.DataDir
	if dataDir == "" {
		dataDir = DefaultDataDir()
	}

	var args []string
	var bin string

	// Explicit config or environment override takes precedence.
	explicit := strings.TrimSpace(cfg.ShoaldPath)
	if explicit == "" {
		explicit = strings.TrimSpace(os.Getenv("SHOAL_ENGINE_BIN"))
	}
	if explicit != "" {
		if st, err := os.Stat(explicit); err == nil && !st.IsDir() {
			bin = explicit
		} else {
			return "", nil, fmt.Errorf("configured shoald binary not found: %s", explicit)
		}
	}

	// Next check sibling shoald next to the current desktop executable.
	if bin == "" {
		if exe, err := os.Executable(); err == nil && exe != "" {
			name := "shoald"
			if runtime.GOOS == "windows" {
				name = "shoald.exe"
			}
			sibling := filepath.Join(filepath.Dir(exe), name)
			if st, err := os.Stat(sibling); err == nil && !st.IsDir() {
				bin = sibling
			}
		}
	}

	// Next check PATH.
	if bin == "" {
		if p, err := exec.LookPath("shoald"); err == nil {
			bin = p
		}
	}

	// Packaged single-binary desktop fallback: re-exec self in pure headless daemon mode.
	if bin == "" && cfg.AllowSelfDaemon {
		exe, err := os.Executable()
		if err != nil {
			return "", nil, fmt.Errorf("resolve self executable for daemon fallback: %w", err)
		}
		bin = exe
		args = append(args, "--shoal-engine-daemon")
	}

	if bin == "" {
		return "", nil, fmt.Errorf("shoald executable not found (install shoald in PATH, place alongside shoal, or set SHOAL_ENGINE_BIN)")
	}

	args = append(args, "-data-dir", dataDir)
	if cfg.TokenFile != "" {
		args = append(args, "-token-file", cfg.TokenFile)
	}
	if cfg.CodexBin != "" {
		args = append(args, "-codex-bin", cfg.CodexBin)
	}
	if cfg.ACPBin != "" {
		args = append(args, "-acp-bin", cfg.ACPBin)
	}
	if cfg.PiBin != "" {
		args = append(args, "-pi-bin", cfg.PiBin)
	}
	return bin, args, nil
}

func pollUntilReady(ctx context.Context, dataDir, tokenFile string, expectedPID int) (Endpoint, error) {
	var lastErr error
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for {
		ep, err := probeLocked(ctx, dataDir, tokenFile, expectedPID)
		if err == nil {
			return ep, nil
		}
		if errors.Is(err, rpcclient.ErrAuthFailed) {
			return Endpoint{}, err
		}
		lastErr = err
		select {
		case <-ctx.Done():
			if lastErr != nil {
				return Endpoint{}, lastErr
			}
			return Endpoint{}, ctx.Err()
		case <-ticker.C:
		}
	}
}

func readDiscovery(path string) (DiscoveryInfo, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return DiscoveryInfo{}, err
	}
	var info DiscoveryInfo
	if err := json.Unmarshal(b, &info); err != nil {
		return DiscoveryInfo{}, fmt.Errorf("parse engine.json: %w", err)
	}
	if strings.TrimSpace(info.URL) == "" {
		return DiscoveryInfo{}, fmt.Errorf("engine.json missing url")
	}
	return info, nil
}

func readToken(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	tok := strings.TrimSpace(string(b))
	if tok == "" {
		return "", fmt.Errorf("empty engine token file")
	}
	return tok, nil
}

func isLoopbackWSURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if u.Scheme != "ws" && u.Scheme != "wss" {
		return false
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
