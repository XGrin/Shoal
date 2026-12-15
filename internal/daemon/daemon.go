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
	RemoteListen    string // Optional explicit WSS listener (e.g. "0.0.0.0:8443" or "100.64.0.5:8443"); disabled by default.
	RemoteAdvertise string // Optional client-reachable host[:port] advertised when RemoteListen binds a wildcard (0.0.0.0 / ::).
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
	startRemoteLocked := func(listenAddr, advertise string, autoDetectLAN, persist bool) (protocol.RemoteAccessStatus, error) {
		if remoteSrv != nil {
			return protocol.RemoteAccessStatus{
				Enabled:         true,
				RemoteURL:       remoteURL,
				CertFingerprint: certFingerprint,
			}, nil
		}
		addr := strings.TrimSpace(listenAddr)
		if addr == "" {
			addr = "0.0.0.0:8443"
		}
		extraHosts := append([]string{addr}, opts.TLSHosts...)
		if autoDetectLAN {
			if lanIP := detectPreferredLANIP(); lanIP != "" {
				extraHosts = append(extraHosts, lanIP)
			}
		}
		cert, fp, err := transport.LoadOrGenerateTLS(opts.DataDir, opts.TLSCert, opts.TLSKey, extraHosts)
		if err != nil {
			return protocol.RemoteAccessStatus{}, fmt.Errorf("configure remote TLS: %w", err)
		}
		srv := transport.NewServer(eng, tokens, transport.ServerOptions{
			LoopbackOnly: false,
		})
		boundURL, err := srv.StartTLS(addr, cert)
		if err != nil && listenAddr == "" {
			// Port 8443 busy: fall back to an ephemeral port automatically so UI toggle always succeeds.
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
		adv := advertise
		if host, _, _ := net.SplitHostPort(addr); adv == "" && autoDetectLAN && (host == "" || net.ParseIP(host).IsUnspecified()) {
			adv = detectPreferredLANIP()
		}
		remoteSrv = srv
		remoteURL = formatAdvertisedRemoteURL(boundURL, adv)
		certFingerprint = fp
		if localWSURL != "" {
			_ = writeDiscLocked(localWSURL)
		}
		return protocol.RemoteAccessStatus{
			Enabled:         true,
			RemoteURL:       remoteURL,
			CertFingerprint: certFingerprint,
		}, nil
	}

	var restoreError string
	localSrv := transport.NewServer(eng, tokens, transport.ServerOptions{
		LoopbackOnly: true,
		OnShutdown:   runCancel,
		RemoteStatus: func() protocol.RemoteAccessStatus {
			remoteMu.Lock()
			defer remoteMu.Unlock()
			return protocol.RemoteAccessStatus{
				RestoreError: restoreError, Enabled: remoteSrv != nil,
				RemoteURL:       remoteURL,
				CertFingerprint: certFingerprint,
			}
		},
		SetRemoteAccess: func(callCtx context.Context, enabled bool, listenAddr string) (protocol.RemoteAccessStatus, error) {
			remoteMu.Lock()
			defer remoteMu.Unlock()
			if enabled {
				st, err := startRemoteLocked(listenAddr, opts.RemoteAdvertise, true, true)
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
				remoteURL = ""
				certFingerprint = ""
				if localWSURL != "" {
					_ = writeDiscLocked(localWSURL)
				}
			}
			return protocol.RemoteAccessStatus{Enabled: false}, nil
		},
	})
	wsURL, err := localSrv.Start(opts.Listen)
	if err != nil {
		_ = eng.Close()
		return fmt.Errorf("listen %s: %w", opts.Listen, err)
	}
	remoteMu.Lock()
	localWSURL = wsURL
	addr := strings.TrimSpace(opts.RemoteListen)
	restoring := addr == ""
	if restoring {
		addr = restore
	}
	if addr != "" {
		if _, err := startRemoteLocked(addr, opts.RemoteAdvertise, restoring, false); err != nil && restoring {
			restoreError = err.Error()
		} else if err != nil {
			remoteMu.Unlock()
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = localSrv.Close(shutdownCtx)
			cancel()
			_ = eng.Close()
			return err
		}
	}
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

func formatAdvertisedRemoteURL(boundURL, advertise string) string {
	u, err := url.Parse(boundURL)
	if err != nil {
		return boundURL
	}
	adv := strings.TrimSpace(advertise)
	if adv != "" {
		if _, _, err := net.SplitHostPort(adv); err != nil {
			if port := u.Port(); port != "" {
				adv = net.JoinHostPort(strings.Trim(adv, "[]"), port)
			}
		}
		u.Host = adv
		return u.String()
	}
	// Do not advertise unconnectable wildcard bind addresses (0.0.0.0 / ::) as a client URL.
	if ip := net.ParseIP(u.Hostname()); ip != nil && ip.IsUnspecified() {
		return ""
	}
	return u.String()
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

// detectPreferredLANIP picks the best reachable non-loopback IPv4 address for pairing codes,
// preferring Tailscale CGNAT (100.64.0.0/10) and private LAN interfaces over link-local addresses.
func detectPreferredLANIP() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	var tailscaleIP, privateIP, fallbackIP string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
				continue
			}
			if ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 && tailscaleIP == "" {
				tailscaleIP = ip4.String()
			} else if ip4.IsPrivate() && privateIP == "" {
				privateIP = ip4.String()
			} else if fallbackIP == "" {
				fallbackIP = ip4.String()
			}
		}
	}
	if tailscaleIP != "" {
		return tailscaleIP
	}
	if privateIP != "" {
		return privateIP
	}
	return fallbackIP
}
