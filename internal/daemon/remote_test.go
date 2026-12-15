package daemon

import (
	"context"
	"encoding/json"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/rpcclient"
)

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
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			done := make(chan error, 1)
			go func() { done <- Run(ctx, Options{DataDir: dir}) }()
			defer func() {
				cancel()
				if err := <-done; err != nil {
					t.Error(err)
				}
			}()
			var info DiscoveryInfo
			for {
				data, _ := os.ReadFile(filepath.Join(dir, "engine.json"))
				if json.Unmarshal(data, &info) == nil {
					break
				}
				if ctx.Err() != nil {
					t.Fatal(ctx.Err())
				}
				time.Sleep(10 * time.Millisecond)
			}
			token, err := os.ReadFile(filepath.Join(dir, "engine.token"))
			if err != nil {
				t.Fatal(err)
			}
			rpc, err := rpcclient.Dial(ctx, info.URL, strings.TrimSpace(string(token)))
			if err != nil {
				t.Fatal(err)
			}
			defer rpc.Close()
			if _, err = rpc.Hello(ctx, protocol.HelloParams{ProtocolMajor: protocol.ProtocolMajor, ProtocolMinor: protocol.ProtocolMinor}); err != nil {
				t.Fatal(err)
			}
			st, err := rpc.RemoteAccessStatus(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if i == 1 && (st.Enabled || st.RestoreError == "") {
				t.Fatal("missing listener error")
			}
			if i == 2 {
				if !st.Enabled || st.RemoteURL != first.RemoteURL || st.CertFingerprint != first.CertFingerprint {
					t.Fatal("remote listener not restored")
				}
				for !pad.Hosts()[0].LastSyncedAt.After(connected) || pad.Hosts()[0].ConnState != client.ConnConnected {
					if ctx.Err() != nil {
						t.Fatal("paired client did not reconnect")
					}
					time.Sleep(20 * time.Millisecond)
				}
				if _, err = rpc.SetRemoteAccess(ctx, false, ""); err != nil {
					t.Fatal(err)
				}
			} else if st.Enabled {
				t.Fatal("unexpected listener")
			}
			if i == 0 {
				first, err = rpc.SetRemoteAccess(ctx, true, "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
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
