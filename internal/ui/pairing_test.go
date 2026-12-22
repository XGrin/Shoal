package ui

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/engine"
	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/transport"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

func TestPairingCodeChosenAddressAndDevicePresence(t *testing.T) {
	eng, err := engine.Open(engine.Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{&uiFakeAdapter{provider: protocol.ProviderCodex}}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	stop := func(srv *transport.Server) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Close(ctx)
		cancel()
	}

	tok, _ := transport.GenerateToken()
	ts := transport.NewTokenStore()
	ts.AddLocalOnlyToken("local-default", tok)
	cert, fp, err := transport.LoadOrGenerateTLS(t.TempDir(), "", "", []string{"127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	remote := transport.NewServer(eng, ts, transport.ServerOptions{})
	boundURL, err := remote.StartTLS("127.0.0.1:0", cert)
	if err != nil {
		t.Fatal(err)
	}
	defer stop(remote)
	// Report a wildcard bind with no advertised address, as the Engine does by default.
	listen, _ := url.Parse(boundURL)
	port, _ := strconv.Atoi(listen.Port())
	listen.Host = "0.0.0.0:" + listen.Port()
	local := transport.NewServer(eng, ts, transport.ServerOptions{
		LoopbackOnly: true,
		RemoteStatus: func() protocol.RemoteAccessStatus {
			return protocol.RemoteAccessStatus{Enabled: true, ListenURL: listen.String(), CertFingerprint: fp}
		},
	})
	wsURL, err := local.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer stop(local)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ec := client.NewEngineClient(client.EngineClientOptions{DeltaCoalesce: -1})
	defer ec.Close()
	ec.AddHost(client.HostConfig{ID: "local", Name: "Studio", Kind: client.HostLocal, URL: wsURL, Token: tok})
	if err := ec.ConnectHost(ctx, "local"); err != nil {
		t.Fatal(err)
	}
	app := NewApp(ec, Options{Theme: ThemeDark, Lang: LangZH})
	tt := newUITester(t, app.View, 1280, 800)
	defer tt.Close()
	tt.Frame()
	for _, label := range []string{"设置", "主机"} {
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %s: %v", label, err)
		}
		tt.Frame()
	}
	waitForUI(t, tt, 4*time.Second, "sharing state loaded", func() bool { return !app.sharingBusy.Peek() })
	if err := tt.Click("创建配对码"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("生成配对码"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 4*time.Second, "pairing code generated", func() bool { return app.sharingCode.Peek() != "" })
	code := tt.Clipboard()
	p, err := protocol.DecodePairingCode(code)
	if err != nil {
		t.Fatalf("clipboard is not a pairing code: %v", err)
	}
	if p.URL != "" || p.Port != port || p.CertFingerprint != fp || p.Name != "Studio" {
		t.Fatalf("pairing payload = %+v; want port %d and no address", p, port)
	}
	if err := tt.Click("完成"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("离线 · ") {
		t.Fatalf("new device should show as offline; texts=%q", tt.Texts())
	}

	// The other device pastes the code and chooses the address it reaches the host through.
	pad := client.NewEngineClient(client.EngineClientOptions{DeltaCoalesce: -1})
	padApp := NewApp(pad, Options{Theme: ThemeDark, Lang: LangZH})
	ptt := newUITester(t, padApp.View, 390, 844)
	defer ptt.Close()
	ptt.SetInsets(59, 0, 34, 0)
	ptt.Frame()
	if err := ptt.Click("添加远程主机"); err != nil {
		t.Fatal(err)
	}
	ptt.Frame()
	if err := ptt.Focus("Pairing code"); err != nil {
		t.Fatal(err)
	}
	ptt.Type(code)
	connect := func() {
		t.Helper()
		if err := ptt.Click("连接"); err != nil {
			t.Fatal(err)
		}
		waitForUI(t, ptt, 4*time.Second, "pairing attempt finished", func() bool { return !padApp.pairingBusy.Peek() })
	}
	connect()
	if !ptt.HasText("请填写地址") {
		t.Fatalf("expected address required; texts=%q", ptt.Texts())
	}
	padApp.pairingAddrDraft.Set("127.0.0.1/rpc")
	connect()
	if !ptt.HasText("地址无效") {
		t.Fatalf("expected invalid address; texts=%q", ptt.Texts())
	}
	if err := ptt.Focus("Pairing address"); err != nil {
		t.Fatal(err)
	}
	padApp.pairingAddrDraft.Set("127.0.0.1")
	connect()
	if hs := pad.Hosts(); len(hs) != 1 || hs[0].ConnState != client.ConnConnected || hs[0].Address != boundURL {
		t.Fatalf("paired hosts = %+v; want connected to %s", hs, boundURL)
	}
	if padApp.pairingAddrDraft.Peek() != "" || padApp.pairingCodeDraft.Peek() != "" {
		t.Fatal("pairing drafts should be cleared after pairing")
	}

	waitForUI(t, tt, 4*time.Second, "device online", func() bool { return tt.HasText("在线 · ") })
	pad.Close()
	waitForUI(t, tt, 4*time.Second, "device offline", func() bool { return tt.HasText("离线 · ") && !tt.HasText("在线 · ") })

	for _, x := range []interface{ Untracked() []string }{tt, ptt} {
		if u := x.Untracked(); len(u) > 0 {
			t.Errorf("unexpected untracked signal reads: %v", u)
		}
	}
}

type gatedRemoteHostClient struct {
	client.Client
	addStarted chan struct{}
	addRelease chan error
	addCalls   atomic.Int32
	pinStarted chan struct{}
	pinRelease chan error
	pinCalls   atomic.Int32
}

func (c *gatedRemoteHostClient) AddRemoteHost(_ context.Context, _ client.RemoteHostRequest) (client.Host, error) {
	c.addCalls.Add(1)
	c.addStarted <- struct{}{}
	err := <-c.addRelease
	return client.Host{}, err
}

func (c *gatedRemoteHostClient) RemoveHost(_ context.Context, _ string) error {
	return nil
}

func (c *gatedRemoteHostClient) UpdateHostCertPin(_ context.Context, _, _ string) error {
	c.pinCalls.Add(1)
	c.pinStarted <- struct{}{}
	return <-c.pinRelease
}

func (c *gatedRemoteHostClient) ResumeAllHosts(_ context.Context) {}

func TestPairingAndCertPinButtonsDisabledWhileBusy(t *testing.T) {
	stub := &gatedRemoteHostClient{
		Client:     client.NewMockClient(client.MockOptions{}),
		addStarted: make(chan struct{}, 2),
		addRelease: make(chan error, 2),
		pinStarted: make(chan struct{}, 2),
		pinRelease: make(chan error, 2),
	}

	t.Run("pairing submit button", func(t *testing.T) {
		a := NewApp(stub, Options{Theme: ThemeDark, Lang: LangEN})
		a.pairingMode.Set(1)
		a.remoteURL.Set("wss://127.0.0.1:9999/rpc")
		a.remoteToken.Set("secret-token")

		tt := newUITester(t, func() {
			a.ctx = myui.Current()
			myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				myui.Dynamic(func() {
					a.remotePairingFields(false)
				})
			})
		}, 640, 480)
		defer tt.Close()
		settleFrames(tt)

		cp := a.strPeek()
		info, ok := tt.AccessNamed(cp.ConnectHost)
		if !ok || info.Disabled {
			t.Fatalf("Connect button before click: ok=%v disabled=%v", ok, info.Disabled)
		}
		if err := tt.Click(cp.ConnectHost); err != nil {
			t.Fatal(err)
		}
		waitForUI(t, tt, 2*time.Second, "pairing request started", func() bool {
			select {
			case <-stub.addStarted:
				return true
			default:
				return false
			}
		})
		settleFrames(tt)

		info, ok = tt.AccessNamed(cp.Connecting)
		if !ok || !info.Disabled {
			t.Fatalf("Connecting button while busy: ok=%v disabled=%v", ok, info.Disabled)
		}
		_ = tt.Click(cp.Connecting)
		settleFrames(tt)
		if got := stub.addCalls.Load(); got != 1 {
			t.Fatalf("busy pairing click triggered duplicate request: calls=%d", got)
		}

		stub.addRelease <- errors.New("connection refused")
		waitForUI(t, tt, 2*time.Second, "pairing recovered after failure", func() bool {
			return !a.pairingBusy.Peek()
		})
		settleFrames(tt)

		info, ok = tt.AccessNamed(cp.ConnectHost)
		if !ok || info.Disabled {
			t.Fatalf("Connect button after completion: ok=%v disabled=%v", ok, info.Disabled)
		}
		if err := tt.Click(cp.ConnectHost); err != nil {
			t.Fatal(err)
		}
		waitForUI(t, tt, 2*time.Second, "second pairing request started", func() bool {
			select {
			case <-stub.addStarted:
				return true
			default:
				return false
			}
		})
		stub.addRelease <- errors.New("still refused")
		waitForUI(t, tt, 2*time.Second, "second pairing finished", func() bool {
			return !a.pairingBusy.Peek()
		})
		if got := stub.addCalls.Load(); got != 2 {
			t.Fatalf("expected 2 pairing calls after recovery, got %d", got)
		}
		if u := tt.Untracked(); len(u) > 0 {
			t.Errorf("unexpected untracked signal reads: %v", u)
		}
	})

	t.Run("cert pin confirm pill", func(t *testing.T) {
		fp := "sha256:" + strings.Repeat("b", 64)
		host := client.Host{
			ID:                      "remote-cert",
			Name:                    "Remote Box",
			Kind:                    client.HostRemote,
			ConnState:               client.ConnTLSFailed,
			ObservedCertFingerprint: fp,
		}
		a := NewApp(stub, Options{Theme: ThemeDark, Lang: LangEN})
		a.hosts.Set(append(a.hosts.Peek(), host))
		a.certPinDraftFor(host.ID).Set(fp)

		tt := newUITester(t, func() {
			a.ctx = myui.Current()
			myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				myui.Dynamic(func() {
					a.certMismatchPanel(host, false)
				})
			})
		}, 640, 320)
		defer tt.Close()
		settleFrames(tt)

		cp := a.strPeek()
		info, ok := tt.AccessNamed(cp.ConfirmCertPin)
		if !ok || info.Disabled {
			t.Fatalf("ConfirmCertPin pill before click: ok=%v disabled=%v", ok, info.Disabled)
		}
		if err := tt.Click(cp.ConfirmCertPin); err != nil {
			t.Fatal(err)
		}
		waitForUI(t, tt, 2*time.Second, "cert pin update started", func() bool {
			select {
			case <-stub.pinStarted:
				return true
			default:
				return false
			}
		})
		settleFrames(tt)

		info, ok = tt.AccessNamed(cp.ConfirmCertPin)
		if !ok || !info.Disabled {
			t.Fatalf("ConfirmCertPin pill while busy: ok=%v disabled=%v", ok, info.Disabled)
		}
		_ = tt.Click(cp.ConfirmCertPin)
		settleFrames(tt)
		if got := stub.pinCalls.Load(); got != 1 {
			t.Fatalf("busy cert pin click triggered duplicate request: calls=%d", got)
		}

		stub.pinRelease <- errors.New("temporary failure")
		waitForUI(t, tt, 2*time.Second, "cert pin recovered after error", func() bool {
			return !a.certPinBusyFor(host.ID).Peek()
		})
		settleFrames(tt)

		info, ok = tt.AccessNamed(cp.ConfirmCertPin)
		if !ok || info.Disabled {
			t.Fatalf("ConfirmCertPin pill after error: ok=%v disabled=%v", ok, info.Disabled)
		}
		if err := tt.Click(cp.ConfirmCertPin); err != nil {
			t.Fatal(err)
		}
		waitForUI(t, tt, 2*time.Second, "second cert pin update started", func() bool {
			select {
			case <-stub.pinStarted:
				return true
			default:
				return false
			}
		})
		stub.pinRelease <- nil
		waitForUI(t, tt, 2*time.Second, "second cert pin update finished", func() bool {
			return !a.certPinBusyFor(host.ID).Peek()
		})
		if got := stub.pinCalls.Load(); got != 2 {
			t.Fatalf("expected 2 cert pin calls after recovery, got %d", got)
		}

		a.removeRemoteHost(host.ID)
		if _, exists := a.certPinBusy[host.ID]; exists {
			t.Fatalf("removeRemoteHost leaked certPinBusy entry for %q", host.ID)
		}
		if u := tt.Untracked(); len(u) > 0 {
			t.Errorf("unexpected untracked signal reads: %v", u)
		}
	})
}
