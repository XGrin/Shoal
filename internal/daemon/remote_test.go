package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/engine"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/rpcclient"
)

// enableRemoteOnNonEphemeralPort binds a loopback port outside the OS ephemeral port ranges
// (Linux 32768-60999, macOS/Windows 49152-65535) so releasing and rebinding the port across
// restarts cannot collide with ephemeral binds, outbound client dials, or Linux TCP self-connect.
func enableRemoteOnNonEphemeralPort(t *testing.T, ctx context.Context, rpc *rpcclient.Client) protocol.RemoteAccessStatus {
	t.Helper()
	const (
		portMin  = 20000
		portSpan = 12000 // [20000, 32000)
		attempts = 32
	)
	var lastErr error
	for range attempts {
		addr := fmt.Sprintf("127.0.0.1:%d", portMin+rand.IntN(portSpan))
		st, err := rpc.SetRemoteAccess(ctx, true, addr)
		if err == nil {
			return st
		}
		lastErr = err
	}
	t.Fatalf("enable remote access on non-ephemeral loopback port after %d attempts: %v", attempts, lastErr)
	return protocol.RemoteAccessStatus{}
}

func startTestDaemon(t *testing.T, dir string) (context.Context, DiscoveryInfo, *rpcclient.Client, func()) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	done := make(chan error, 1)
	go func() { done <- Run(ctx, Options{DataDir: dir}) }()
	stopDaemon := func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}

	var info DiscoveryInfo
	for {
		data, _ := os.ReadFile(filepath.Join(dir, "engine.json"))
		if json.Unmarshal(data, &info) == nil {
			break
		}
		if ctx.Err() != nil {
			stopDaemon()
			t.Fatal(ctx.Err())
		}
		time.Sleep(10 * time.Millisecond)
	}
	token, err := os.ReadFile(filepath.Join(dir, "engine.token"))
	if err != nil {
		stopDaemon()
		t.Fatal(err)
	}
	rpc, err := rpcclient.Dial(ctx, info.URL, strings.TrimSpace(string(token)))
	if err != nil {
		stopDaemon()
		t.Fatal(err)
	}
	if _, err = rpc.Hello(ctx, protocol.HelloParams{ProtocolMajor: protocol.ProtocolMajor, ProtocolMinor: protocol.ProtocolMinor}); err != nil {
		_ = rpc.Close()
		stopDaemon()
		t.Fatal(err)
	}
	return ctx, info, rpc, func() {
		_ = rpc.Close()
		stopDaemon()
	}
}

func TestRemoteRestart(t *testing.T) {
	dir := t.TempDir()
	var first protocol.RemoteAccessStatus
	pad := client.NewEngineClient(client.EngineClientOptions{})
	defer pad.Close()
	var connected time.Time
	for i := 0; i < 4; i++ {
		func() {
			if i == 1 {
				u, err := url.Parse(first.RemoteURL)
				if err != nil {
					t.Fatal(err)
				}
				l, err := net.Listen("tcp", u.Host)
				if err != nil {
					t.Fatal(err)
				}
				defer l.Close()
			}
			ctx, info, rpc, stop := startTestDaemon(t, dir)
			defer stop()

			st, err := rpc.RemoteAccessStatus(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if i == 1 && (st.Enabled || st.RestoreError == "") {
				t.Fatalf("missing listener error: enabled=%v restoreError=%q remoteURL=%q certFP=%q",
					st.Enabled, st.RestoreError, st.RemoteURL, st.CertFingerprint)
			}
			if i == 2 {
				if !st.Enabled || st.RemoteURL != first.RemoteURL || st.CertFingerprint != first.CertFingerprint {
					t.Fatalf("remote listener not restored: enabled=%v restoreError=%q gotURL=%q wantURL=%q gotFP=%q wantFP=%q",
						st.Enabled, st.RestoreError, st.RemoteURL, first.RemoteURL, st.CertFingerprint, first.CertFingerprint)
				}
				for !pad.Hosts()[0].LastSyncedAt.After(connected) || pad.Hosts()[0].ConnState != client.ConnConnected {
					if ctx.Err() != nil {
						h := pad.Hosts()[0]
						t.Fatalf("paired client did not reconnect: state=%v err=%q lastSyncedAt=%v connected=%v",
							h.ConnState, h.ErrorMessage, h.LastSyncedAt, connected)
					}
					time.Sleep(20 * time.Millisecond)
				}
				if _, err = rpc.SetRemoteAccess(ctx, false, ""); err != nil {
					t.Fatal(err)
				}
			} else if st.Enabled {
				t.Fatalf("unexpected listener on restart %d: enabled=%v restoreError=%q remoteURL=%q certFP=%q",
					i, st.Enabled, st.RestoreError, st.RemoteURL, st.CertFingerprint)
			}
			if i == 0 {
				first = enableRemoteOnNonEphemeralPort(t, ctx, rpc)
				created, err := rpc.CreateToken(ctx, "ipad")
				if err != nil {
					t.Fatal(err)
				}
				pad.AddHost(client.HostConfig{Kind: client.HostRemote, ID: "ipad", URL: first.RemoteURL, CertFingerprint: first.CertFingerprint, ExpectedEngineID: info.EngineID, Token: created.Token})
				if err = pad.ConnectHost(ctx, "ipad"); err != nil {
					t.Fatal(err)
				}
				connected = pad.Hosts()[0].LastSyncedAt
			}
		}()
	}
}

func TestRemoteEphemeralListenPersistsBoundPort(t *testing.T) {
	dir := t.TempDir()
	var boundHost string
	func() {
		ctx, _, rpc, stop := startTestDaemon(t, dir)
		defer stop()

		st, err := rpc.SetRemoteAccess(ctx, true, "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		if !st.Enabled || st.RemoteURL == "" {
			t.Fatalf("expected enabled remote status, got %+v", st)
		}
		u, err := url.Parse(st.RemoteURL)
		if err != nil {
			t.Fatal(err)
		}
		_, port, err := net.SplitHostPort(u.Host)
		if err != nil || port == "" || port == "0" {
			t.Fatalf("expected concrete bound port in %q", st.RemoteURL)
		}
		boundHost = u.Host
	}()

	eng, err := engine.Open(engine.Config{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	got, err := eng.Store().GetHostMeta("remote.listen")
	if err != nil {
		t.Fatal(err)
	}
	if got != boundHost {
		t.Fatalf("persisted remote.listen = %q, want %q", got, boundHost)
	}
}

func TestRunClosesRemoteListenerWhenLocalListenFails(t *testing.T) {
	dir := t.TempDir()
	const (
		portMin  = 20000
		portSpan = 12000
	)
	var remoteAddr string
	for range 32 {
		candidate := fmt.Sprintf("127.0.0.1:%d", portMin+rand.IntN(portSpan))
		ln, err := net.Listen("tcp", candidate)
		if err == nil {
			_ = ln.Close()
			remoteAddr = candidate
			break
		}
	}
	if remoteAddr == "" {
		t.Fatal("failed to find free non-ephemeral loopback port")
	}

	// Using the same address for both RemoteListen and Listen forces localSrv.Start to fail
	// after the remote listener has bound; Run must fail and release remoteAddr cleanly.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := Run(ctx, Options{
		DataDir:      dir,
		Listen:       remoteAddr,
		RemoteListen: remoteAddr,
	})
	if err == nil {
		t.Fatalf("expected Run to fail when local listen collides with remote listen %s", remoteAddr)
	}
	if !strings.Contains(err.Error(), "listen "+remoteAddr) {
		t.Fatalf("expected local listen error after remote listener bound first, got: %v", err)
	}

	ln, err := net.Listen("tcp", remoteAddr)
	if err != nil {
		t.Fatalf("remote listener %s was not closed after local listen failure: %v", remoteAddr, err)
	}
	_ = ln.Close()
}
