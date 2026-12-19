package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/XGrin/Shoal/internal/engine"
	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/harness/acp"
	"github.com/XGrin/Shoal/internal/harness/codex"
	"github.com/XGrin/Shoal/internal/harness/pi"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/transport"
)

// DiscoveryInfo is persisted atomically at <data-dir>/engine.json so local clients
// can locate the active loopback RPC endpoint and verify its Engine UUID.
// Plaintext bearer tokens are NEVER included here.
type DiscoveryInfo struct {
	EngineID        string `json:"engine_id"`
	URL             string `json:"url"`
	RemoteURL       string `json:"remote_url,omitempty"`
	CertFingerprint string `json:"cert_fingerprint,omitempty"`
	PID             int    `json:"pid"`
	StartedAt       string `json:"started_at"`
}

// Options configures a standalone or detached local shoald Engine daemon.
type Options struct {
	DataDir         string
	Listen          string
	RemoteListen    string // Optional explicit WSS listener "host:port"; disabled by default, and remote access toggled on without one binds protocol.DefaultRemotePort.
	RemoteAdvertise string // Optional client-reachable host[:port] offered as the preferred pairing address.
	TLSCert         string
	TLSKey          string
	TLSHosts        []string
	TokenFile       string
	CodexBin        string
	ACPBin          string
	PiBin           string
	Adapters        []harness.Adapter
	Stdout          io.Writer
	PrintDiscovery  bool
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

// Run starts the Headless Engine + loopback WebSocket RPC server (and optional explicit WSS
// remote listener) and blocks until ctx is canceled, SIGINT/SIGTERM arrives, or loopback
// system.shutdown is invoked.
func Run(ctx context.Context, opts Options) error {
	if opts.DataDir == "" {
		opts.DataDir = DefaultDataDir()
	}
	if opts.Listen == "" {
		opts.Listen = "127.0.0.1:0"
	}
	if !transport.IsLoopbackAddr(opts.Listen) {
		return fmt.Errorf("refusing non-loopback plaintext ws:// listener %q (use -remote-listen for explicit WSS)", opts.Listen)
	}
	if opts.RemoteAdvertise != "" {
		if _, err := protocol.RemoteURLWithHost(fmt.Sprintf("wss://127.0.0.1:%d/rpc", protocol.DefaultRemotePort), opts.RemoteAdvertise); err != nil {
			return fmt.Errorf("invalid remote advertise address %q: %w", opts.RemoteAdvertise, err)
		}
	}
	if err := os.MkdirAll(opts.DataDir, 0o700); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}

	adapters := opts.Adapters
	if len(adapters) == 0 {
		adapters = []harness.Adapter{
			codex.NewAdapter(codex.Config{Binary: opts.CodexBin}),
			acp.NewClaudeAdapter(opts.ACPBin),
			pi.NewAdapter(pi.Config{Binary: opts.PiBin}),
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
	// local-default engine.token is restricted strictly to the local loopback listener;
	// remote WSS clients must authenticate with revocable per-device tokens from `shoalctl token create`.
	tokens.AddLocalOnlyToken("local-default", tok)
	if err := tokens.LoadFromStore(eng.Store()); err != nil {
		_ = eng.Close()
		return fmt.Errorf("load persisted credentials: %w", err)
	}

	runCtx, runCancel := context.WithCancel(ctx)
	defer runCancel()

	var (
		remoteMu        sync.Mutex
		remoteSrv       *transport.Server
		remoteBoundURL  string
		remoteURL       string
		certFingerprint string
	)
	discPath := filepath.Join(opts.DataDir, "engine.json")
	startedAt := time.Now().UTC().Format(time.RFC3339)

	writeDiscLocked := func(wsURL string) error {
		info := DiscoveryInfo{
			EngineID:        eng.EngineID(),
			URL:             wsURL,
			RemoteURL:       remoteURL,
			CertFingerprint: certFingerprint,
			PID:             os.Getpid(),
			StartedAt:       startedAt,
		}
		return writeDiscoveryAtomic(discPath, info)
	}

	var localWSURL string

	const remoteKey = "remote.listen"
	restore, err := eng.Store().GetHostMeta(remoteKey)
	if err != nil {
		_ = eng.Close()
		return err
	}
	statusLocked := func() protocol.RemoteAccessStatus {
		if remoteSrv == nil {
			return protocol.RemoteAccessStatus{}
		}
		return protocol.RemoteAccessStatus{
			Enabled:         true,
			ListenURL:       remoteBoundURL,
			RemoteURL:       remoteURL,
			CertFingerprint: certFingerprint,
		}
	}
	startRemoteLocked := func(listenAddr string, persist bool) (protocol.RemoteAccessStatus, error) {
		if remoteSrv != nil {
			return statusLocked(), nil
		}
		addr := strings.TrimSpace(listenAddr)
		if addr == "" {
			addr = net.JoinHostPort("0.0.0.0", strconv.Itoa(protocol.DefaultRemotePort))
		}
		extraHosts := append([]string{addr}, opts.TLSHosts...)
		cert, fp, err := transport.LoadOrGenerateTLS(opts.DataDir, opts.TLSCert, opts.TLSKey, extraHosts)
		if err != nil {
			return protocol.RemoteAccessStatus{}, fmt.Errorf("configure remote TLS: %w", err)
		}
		srv := transport.NewServer(eng, tokens, transport.ServerOptions{
			LoopbackOnly: false,
		})
		boundURL, err := srv.StartTLS(addr, cert)
		if err != nil && listenAddr == "" {
			// Default port busy: fall back to an ephemeral port automatically so UI toggle always succeeds.
			boundURL, err = srv.StartTLS("0.0.0.0:0", cert)
		}
		if err != nil {
			return protocol.RemoteAccessStatus{}, fmt.Errorf("remote WSS listen %s: %w", addr, err)
		}
		if persist {
			host, _, _ := net.SplitHostPort(addr)
			_, port, _ := net.SplitHostPort(srv.Addr())
			if err := eng.Store().SetHostMeta(remoteKey, net.JoinHostPort(host, port)); err != nil {
				_ = srv.Close(runCtx)
				return protocol.RemoteAccessStatus{}, err
			}
		}
		remoteSrv = srv
		remoteBoundURL = boundURL
		remoteURL = advertisedRemoteURL(boundURL, opts.RemoteAdvertise)
		certFingerprint = fp
		if localWSURL != "" {
			_ = writeDiscLocked(localWSURL)
		}
		return statusLocked(), nil
	}

	var restoreError string
	localSrv := transport.NewServer(eng, tokens, transport.ServerOptions{
		LoopbackOnly: true,
		OnShutdown:   runCancel,
		RemoteStatus: func() protocol.RemoteAccessStatus {
			remoteMu.Lock()
			defer remoteMu.Unlock()
			st := statusLocked()
			st.RestoreError = restoreError
			return st
		},
		SetRemoteAccess: func(callCtx context.Context, enabled bool, listenAddr string) (protocol.RemoteAccessStatus, error) {
			remoteMu.Lock()
			defer remoteMu.Unlock()
			if enabled {
				st, err := startRemoteLocked(listenAddr, true)
				if err == nil {
					restoreError = ""
				}
				return st, err
			}
			if err := eng.Store().SetHostMeta(remoteKey, ""); err != nil {
				return protocol.RemoteAccessStatus{}, err
			}
			restoreError = ""
			if remoteSrv != nil {
				closeCtx, cancel := context.WithTimeout(callCtx, 3*time.Second)
				_ = remoteSrv.Close(closeCtx)
				cancel()
				remoteSrv = nil
				remoteBoundURL = ""
				remoteURL = ""
				certFingerprint = ""
				if localWSURL != "" {
					_ = writeDiscLocked(localWSURL)
				}
			}
			return protocol.RemoteAccessStatus{Enabled: false}, nil
		},
	})
	// Bind any explicit or persisted remote listener before the local loopback listener so an
	// ephemeral local Listen ("127.0.0.1:0") can never steal a persisted remote port.
	remoteMu.Lock()
	addr := strings.TrimSpace(opts.RemoteListen)
	restoring := addr == ""
	if restoring {
		addr = restore
	}
	if addr != "" {
		if _, err := startRemoteLocked(addr, false); err != nil && restoring {
			restoreError = err.Error()
		} else if err != nil {
			remoteMu.Unlock()
			_ = eng.Close()
			return err
		}
	}
	wsURL, err := localSrv.Start(opts.Listen)
	if err != nil {
		initialRemote := remoteSrv
		remoteSrv = nil
		remoteMu.Unlock()
		if initialRemote != nil {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = initialRemote.Close(shutdownCtx)
			cancel()
		}
		_ = eng.Close()
		return fmt.Errorf("listen %s: %w", opts.Listen, err)
	}
	localWSURL = wsURL
	info := DiscoveryInfo{
		EngineID:        eng.EngineID(),
		URL:             wsURL,
		RemoteURL:       remoteURL,
		CertFingerprint: certFingerprint,
		PID:             os.Getpid(),
		StartedAt:       startedAt,
	}
	discErr := writeDiscoveryAtomic(discPath, info)
	initialRemoteSrv := remoteSrv
	remoteMu.Unlock()
	if discErr != nil {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		if initialRemoteSrv != nil {
			_ = initialRemoteSrv.Close(shutdownCtx)
		}
		_ = localSrv.Close(shutdownCtx)
		cancel()
		_ = eng.Close()
		return fmt.Errorf("write discovery metadata: %w", discErr)
	}
	defer removeDiscoveryIfOwned(discPath, info.PID)

	if opts.PrintDiscovery {
		w := opts.Stdout
		if w == nil {
			w = os.Stdout
		}
		// Never print bearer tokens; only safe discovery metadata & cert fingerprint.
		out, _ := json.Marshal(info)
		_, _ = fmt.Fprintln(w, string(out))
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	var remoteErrCh <-chan error
	if initialRemoteSrv != nil {
		remoteErrCh = initialRemoteSrv.ServeErr()
	}

	var serveErr error
	select {
	case <-runCtx.Done():
	case <-sigCh:
	case serveErr = <-localSrv.ServeErr():
	case serveErr = <-remoteErrCh:
	}

	// Shut down both listeners concurrently within a shared deadline before closing Engine.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	remoteMu.Lock()
	activeRemoteSrv := remoteSrv
	remoteSrv = nil
	remoteMu.Unlock()
	var closeWG sync.WaitGroup
	if activeRemoteSrv != nil {
		closeWG.Add(1)
		go func() {
			defer closeWG.Done()
			_ = activeRemoteSrv.Close(shutdownCtx)
		}()
	}
	closeWG.Add(1)
	go func() {
		defer closeWG.Done()
		_ = localSrv.Close(shutdownCtx)
	}()
	closeWG.Wait()

	engErr := eng.Close()
	if serveErr != nil {
		return fmt.Errorf("rpc listener failed: %w", serveErr)
	}
	return engErr
}

// advertisedRemoteURL is the URL clients are told to dial: the advertised address, or the bound
// address unless it is a wildcard (0.0.0.0 / ::) nobody can dial.
func advertisedRemoteURL(boundURL, advertise string) string {
	if strings.TrimSpace(advertise) != "" {
		u, err := protocol.RemoteURLWithHost(boundURL, advertise)
		if err != nil {
			return ""
		}
		return u
	}
	u, err := url.Parse(boundURL)
	if err != nil {
		return ""
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil && ip.IsUnspecified() {
		return ""
	}
	return boundURL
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
