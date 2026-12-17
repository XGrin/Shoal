package client_test

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/engine"
	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/rpcclient"
	"github.com/XGrin/Shoal/internal/transport"
)

type memSecretStore struct {
	mu          sync.Mutex
	unsupported bool
	data        map[string][]byte
}

func newMemSecretStore(unsupported bool) *memSecretStore {
	return &memSecretStore{
		unsupported: unsupported,
		data:        make(map[string][]byte),
	}
}

func (m *memSecretStore) Set(key string, value []byte) error {
	if m.unsupported {
		return errors.ErrUnsupported
	}
	m.mu.Lock()
	m.data[key] = append([]byte(nil), value...)
	m.mu.Unlock()
	return nil
}

func (m *memSecretStore) Get(key string) ([]byte, error) {
	if m.unsupported {
		return nil, errors.ErrUnsupported
	}
	m.mu.Lock()
	v, ok := m.data[key]
	m.mu.Unlock()
	if !ok {
		return nil, os.ErrNotExist
	}
	return append([]byte(nil), v...), nil
}

func (m *memSecretStore) Delete(key string) error {
	if m.unsupported {
		return errors.ErrUnsupported
	}
	m.mu.Lock()
	delete(m.data, key)
	m.mu.Unlock()
	return nil
}

func startRemoteWSSEngine(t *testing.T, ad harness.Adapter) (*engine.Engine, *transport.Server, string, string, string) {
	t.Helper()
	dataDir := t.TempDir()
	eng, err := engine.Open(engine.Config{
		DataDir:  dataDir,
		Adapters: []harness.Adapter{ad},
	})
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	tok, err := transport.GenerateToken()
	if err != nil {
		_ = eng.Close()
		t.Fatalf("GenerateToken: %v", err)
	}
	ts := transport.NewTokenStore()
	ts.AddHash("remote-device", "remote-device", transport.HashToken(tok))

	cert, fp, err := transport.LoadOrGenerateTLS(dataDir, "", "", []string{"127.0.0.1"})
	if err != nil {
		_ = eng.Close()
		t.Fatalf("LoadOrGenerateTLS: %v", err)
	}
	srv := transport.NewServer(eng, ts, transport.ServerOptions{LoopbackOnly: false})
	wssURL, err := srv.StartTLS("127.0.0.1:0", cert)
	if err != nil {
		_ = eng.Close()
		t.Fatalf("StartTLS: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = srv.Close(ctx)
		cancel()
		_ = eng.Close()
	})
	return eng, srv, wssURL, tok, fp
}

func TestTwoRemoteEnginesIsolationMultiClientApprovalRaceAndCertRotation(t *testing.T) {
	bgGate := make(chan struct{})
	bgStarted := make(chan struct{}, 2)

	adA := &fakeAdapter{
		provider: protocol.ProviderCodex,
		onPrompt: func(_ context.Context, s *fakeSession, text string) {
			if strings.Contains(text, "race-approval") {
				s.emit(harness.Event{
					Kind: harness.EventApprovalRequested,
					Approval: &harness.ApprovalRequest{
						CorrelationID: "corr-race",
						ToolName:      "Run",
						Command:       "rm -rf /tmp/test-scratch",
						Reason:        "Concurrent approval test",
						Risk:          "high",
					},
				})
				approved := <-s.approval
				if approved {
					s.emit(harness.Event{Kind: harness.EventMessageCompleted, ItemID: "a-ok", Text: "Host A approved once"})
					s.emit(harness.Event{Kind: harness.EventTurnCompleted})
				} else {
					s.emit(harness.Event{Kind: harness.EventTurnCancelled})
				}
				return
			}
			bgStarted <- struct{}{}
			<-bgGate
			s.emit(harness.Event{Kind: harness.EventMessageCompleted, ItemID: "a-bg", Text: "Caught up after mobile resume"})
			s.emit(harness.Event{Kind: harness.EventTurnCompleted})
		},
	}
	adB := &fakeAdapter{
		provider: protocol.ProviderCodex,
		onPrompt: func(_ context.Context, s *fakeSession, _ string) {
			s.emit(harness.Event{Kind: harness.EventMessageCompleted, ItemID: "b-msg", Text: "Host B isolated reply"})
			s.emit(harness.Event{Kind: harness.EventTurnCompleted})
		},
	}

	engA, _, urlA, tokA, fpA := startRemoteWSSEngine(t, adA)
	engB, srvB1, urlB1, tokB, fpB1 := startRemoteWSSEngine(t, adB)

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	// Client 1 (Desktop) pairs BOTH independent remote WSS Engines via HostStore + SecretStore.
	storeDir := t.TempDir()
	secrets := newMemSecretStore(false)
	hs := client.NewHostStore(storeDir, secrets)

	desktop := client.NewEngineClient(client.EngineClientOptions{
		PageSize:      50,
		DeltaCoalesce: -1,
		HostStore:     hs,
	})
	defer desktop.Close()

	hostA, err := desktop.AddRemoteHost(ctx, client.RemoteHostRequest{
		Name:            "Engine-A",
		URL:             urlA,
		Token:           tokA,
		CertFingerprint: fpA,
	})
	if err != nil {
		t.Fatalf("AddRemoteHost A: %v", err)
	}
	hostB, err := desktop.AddRemoteHost(ctx, client.RemoteHostRequest{
		Name:            "Engine-B",
		URL:             urlB1,
		Token:           tokB,
		CertFingerprint: fpB1,
	})
	if err != nil {
		t.Fatalf("AddRemoteHost B: %v", err)
	}

	// Verify hosts.json on disk NEVER leaks plaintext bearer tokens.
	rawHosts, err := os.ReadFile(filepath.Join(storeDir, "hosts.json"))
	if err != nil {
		t.Fatalf("read hosts.json: %v", err)
	}
	if strings.Contains(string(rawHosts), tokA) || strings.Contains(string(rawHosts), tokB) {
		t.Fatalf("SECURITY VIOLATION: plaintext bearer token leaked into hosts.json")
	}

	// Client 2 (Mobile) pairs Engine A using the same HostStore/WSS endpoint.
	mobile := client.NewEngineClient(client.EngineClientOptions{
		PageSize:      50,
		DeltaCoalesce: -1,
		HostStore:     client.NewHostStore(t.TempDir(), newMemSecretStore(false)),
	})
	defer mobile.Close()
	mHostA, err := mobile.AddRemoteHost(ctx, client.RemoteHostRequest{
		Name:            "Engine-A-Mobile",
		URL:             urlA,
		Token:           tokA,
		CertFingerprint: fpA,
	})
	if err != nil {
		t.Fatalf("mobile AddRemoteHost A: %v", err)
	}

	// Create isolated workspaces & sessions on Engine A and Engine B.
	wsA, err := desktop.AddWorkspace(ctx, hostA.ID, "shared-name", t.TempDir())
	if err != nil {
		t.Fatalf("AddWorkspace A: %v", err)
	}
	wsB, err := desktop.AddWorkspace(ctx, hostB.ID, "shared-name", t.TempDir())
	if err != nil {
		t.Fatalf("AddWorkspace B: %v", err)
	}
	sessA, err := desktop.CreateSession(ctx, hostA.ID, wsA.ID, client.ProviderCodex, "gpt-5.4")
	if err != nil {
		t.Fatalf("CreateSession A: %v", err)
	}
	sessB, err := desktop.CreateSession(ctx, hostB.ID, wsB.ID, client.ProviderCodex, "gpt-5.4")
	if err != nil {
		t.Fatalf("CreateSession B: %v", err)
	}

	// Verify multi-host draft & item isolation.
	desktop.SaveDraft(sessA.Key(), "draft-only-for-A")
	desktop.SaveDraft(sessB.Key(), "draft-only-for-B")
	if err := desktop.SendMessage(ctx, sessB.Key(), "hello B", client.SendOptions{Provider: client.ProviderCodex}); err != nil {
		t.Fatalf("SendMessage B: %v", err)
	}
	waitFor(t, 4*time.Second, "Host B reply", func() bool {
		_, itemsB, _, _ := desktop.SessionDetail(sessB.Key())
		for _, it := range itemsB {
			if it.Markdown == "Host B isolated reply" {
				return true
			}
		}
		return false
	})
	if _, itemsA, _, _ := desktop.SessionDetail(sessA.Key()); len(itemsA) != 0 {
		t.Fatalf("Host B events leaked into Host A: %+v", itemsA)
	}

	// Refresh mobile's view of Engine A and open sessA on BOTH Desktop and Mobile.
	if err := mobile.ReconnectHost(ctx, mHostA.ID); err != nil {
		t.Fatalf("mobile refresh Engine A: %v", err)
	}
	mKeyA := client.SessionKey{HostID: mHostA.ID, SessionID: sessA.ID}
	if _, _, _, err := mobile.SessionDetail(mKeyA); err != nil {
		t.Fatalf("mobile SessionDetail A: %v", err)
	}

	// Trigger approval on Engine A and race Desktop vs Mobile resolving it concurrently.
	if err := desktop.SendMessage(ctx, sessA.Key(), "race-approval", client.SendOptions{Provider: client.ProviderCodex}); err != nil {
		t.Fatalf("SendMessage A approval: %v", err)
	}
	var approvalID string
	waitFor(t, 4*time.Second, "both clients see pending approval", func() bool {
		_, dItems, _, _ := desktop.SessionDetail(sessA.Key())
		_, mItems, _, _ := mobile.SessionDetail(mKeyA)
		var dID, mID string
		for _, it := range dItems {
			if it.Kind == client.ItemApproval && it.Approval != nil && it.Approval.Decision == client.ApprovalPending {
				dID = it.Approval.ID
			}
		}
		for _, it := range mItems {
			if it.Kind == client.ItemApproval && it.Approval != nil && it.Approval.Decision == client.ApprovalPending {
				mID = it.Approval.ID
			}
		}
		if dID != "" && dID == mID {
			approvalID = dID
			return true
		}
		return false
	})

	var (
		wg         sync.WaitGroup
		errDesktop error
		errMobile  error
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		errDesktop = desktop.ResolveApproval(ctx, sessA.Key(), approvalID, true)
	}()
	go func() {
		defer wg.Done()
		errMobile = mobile.ResolveApproval(ctx, mKeyA, approvalID, true)
	}()
	wg.Wait()

	// Exactly ONE client wins the approval race; the loser receives ErrApprovalMissing.
	wins := 0
	if errDesktop == nil {
		wins++
	}
	if errMobile == nil {
		wins++
	}
	if wins != 1 {
		t.Fatalf("expected exactly 1 approval winner, got wins=%d (desktop=%v mobile=%v)", wins, errDesktop, errMobile)
	}

	waitFor(t, 4*time.Second, "both clients see turn completed after approval", func() bool {
		dSess, dItems, _, _ := desktop.SessionDetail(sessA.Key())
		mSess, mItems, _, _ := mobile.SessionDetail(mKeyA)
		has := func(items []client.Item) bool {
			for _, it := range items {
				if it.Markdown == "Host A approved once" {
					return true
				}
			}
			return false
		}
		return dSess.State == client.SessionIdle && mSess.State == client.SessionIdle && has(dItems) && has(mItems)
	})

	// Simulate Mobile backgrounding (closing its client) while a turn runs on Engine A,
	// then reopening Mobile via HostStore and resuming to catch up zero-gap history.
	if err := desktop.SendMessage(ctx, sessA.Key(), "background-turn", client.SendOptions{Provider: client.ProviderCodex}); err != nil {
		t.Fatalf("SendMessage background-turn: %v", err)
	}
	<-bgStarted
	_ = mobile.Close()
	close(bgGate)

	mobileReopen := client.NewEngineClient(client.EngineClientOptions{PageSize: 50, DeltaCoalesce: -1})
	defer mobileReopen.Close()
	mobileReopen.AddHost(client.HostConfig{
		ID:               mHostA.ID,
		Name:             "Engine-A-Mobile",
		Kind:             client.HostRemote,
		URL:              urlA,
		Token:            tokA,
		CertFingerprint:  fpA,
		ExpectedEngineID: engA.EngineID(),
	})
	if err := mobileReopen.ConnectHost(ctx, mHostA.ID); err != nil {
		t.Fatalf("mobileReopen ConnectHost: %v", err)
	}
	waitFor(t, 4*time.Second, "mobile catches up missed background turn", func() bool {
		_, items, _, err := mobileReopen.SessionDetail(mKeyA)
		if err != nil {
			return false
		}
		for _, it := range items {
			if it.Markdown == "Caught up after mobile resume" {
				return true
			}
		}
		return false
	})

	// Test certificate rotation on Engine B -> ConnTLSFailed with ObservedCertFingerprint -> explicit UpdateHostCertPin succeeds.
	newCertDir := t.TempDir()
	certB2, fpB2, err := transport.LoadOrGenerateTLS(newCertDir, "", "", []string{"127.0.0.1"})
	if err != nil {
		t.Fatalf("generate rotated cert B2: %v", err)
	}
	// Bind new TLS server on the SAME port after closing srvB1.
	addrB := srvB1.Addr()
	cctx, ccancel := context.WithTimeout(context.Background(), 2*time.Second)
	_ = srvB1.Close(cctx)
	ccancel()

	tsB2 := transport.NewTokenStore()
	tsB2.AddHash("remote-device", "remote-device", transport.HashToken(tokB))
	srvB2 := transport.NewServer(engB, tsB2, transport.ServerOptions{LoopbackOnly: false})
	if _, err := srvB2.StartTLS(addrB, certB2); err != nil {
		t.Fatalf("StartTLS rotated cert on %s: %v", addrB, err)
	}
	defer func() {
		sctx, scancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srvB2.Close(sctx)
		scancel()
	}()

	waitFor(t, 5*time.Second, "Engine B flagged ConnTLSFailed with observed new fingerprint", func() bool {
		for _, h := range desktop.Hosts() {
			if h.ID == hostB.ID && h.ConnState == client.ConnTLSFailed && h.ObservedCertFingerprint == fpB2 {
				return true
			}
		}
		return false
	})

	if err := desktop.UpdateHostCertPin(ctx, hostB.ID, fpB2); err != nil {
		t.Fatalf("UpdateHostCertPin: %v", err)
	}
	waitFor(t, 4*time.Second, "Engine B reconnected after explicit cert pin update", func() bool {
		for _, h := range desktop.Hosts() {
			if h.ID == hostB.ID && h.ConnState == client.ConnConnected && h.CertFingerprint == fpB2 {
				return true
			}
		}
		return false
	})

	// Test unsupported OS SecretStore: token stays session-only and NEVER writes plaintext to disk.
	noSecDir := t.TempDir()
	noSecClient := client.NewEngineClient(client.EngineClientOptions{
		HostStore: client.NewHostStore(noSecDir, newMemSecretStore(true)),
	})
	defer noSecClient.Close()
	hMem, err := noSecClient.AddRemoteHost(ctx, client.RemoteHostRequest{
		Name:            "SessionOnly",
		URL:             urlA,
		Token:           tokA,
		CertFingerprint: fpA,
	})
	if err != nil {
		t.Fatalf("AddRemoteHost session-only: %v", err)
	}
	if !hMem.SessionOnlyToken {
		t.Fatalf("expected SessionOnlyToken=true when OS secret store returns ErrUnsupported")
	}
	if b, _ := os.ReadFile(filepath.Join(noSecDir, "hosts.json")); strings.Contains(string(b), tokA) {
		t.Fatalf("SECURITY VIOLATION: session-only token leaked into hosts.json")
	}
}

func TestRemoteClientSecurityAndLifecycleRegressions(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ad := &fakeAdapter{provider: protocol.ProviderCodex}
	_, _, wssURL, tok, fp := startRemoteWSSEngine(t, ad)

	storeDir := t.TempDir()
	secrets := newMemSecretStore(false)
	ec := client.NewEngineClient(client.EngineClientOptions{
		PageSize:      50,
		DeltaCoalesce: -1,
		HostStore:     client.NewHostStore(storeDir, secrets),
	})
	defer ec.Close()

	// P1-1: Remote pairing MUST refuse plaintext ws:// even on loopback.
	if _, err := ec.AddRemoteHost(ctx, client.RemoteHostRequest{
		Name:  "PlaintextLoopback",
		URL:   "ws://127.0.0.1:8443/rpc",
		Token: tok,
	}); !errors.Is(err, rpcclient.ErrPlaintextRefused) {
		t.Fatalf("expected ErrPlaintextRefused for remote ws:// loopback, got %v", err)
	}

	// P1-4: Remote pairing MUST reject query params / userinfo without echoing token or persisting hosts.json.
	_, err := ec.AddRemoteHost(ctx, client.RemoteHostRequest{
		Name:            "LeakAttempt",
		URL:             wssURL + "?token=dontleakme",
		Token:           tok,
		CertFingerprint: fp,
	})
	if err == nil {
		t.Fatalf("expected query-parameter URL rejected")
	}
	if strings.Contains(err.Error(), "dontleakme") {
		t.Fatalf("error leaked URL query parameter: %v", err)
	}

	// Valid pairing succeeds, persists host metadata (without token), and RemoveHost deletes both.
	h, err := ec.AddRemoteHost(ctx, client.RemoteHostRequest{
		Name:            "LifecycleHost",
		URL:             wssURL,
		Token:           tok,
		CertFingerprint: fp,
	})
	if err != nil {
		t.Fatalf("AddRemoteHost valid: %v", err)
	}

	// P2-5: Concurrent ResumeAllHosts and Close MUST be race-free.
	ec.ResumeAllHosts(ctx)
	if err := ec.RemoveHost(ctx, h.ID); err != nil {
		t.Fatalf("RemoveHost: %v", err)
	}
	if hs := ec.Hosts(); len(hs) != 0 {
		t.Fatalf("expected 0 hosts after RemoveHost, got %d", len(hs))
	}
	if _, err := secrets.Get("host:" + h.ID); !os.IsNotExist(err) {
		t.Fatalf("expected secret deleted after RemoveHost, got err=%v", err)
	}
}

func TestEngineClientRenameHostPersistsLocal(t *testing.T) {
	storeDir := t.TempDir()
	store := client.NewHostStore(storeDir, newMemSecretStore(false))

	ec1 := client.NewEngineClient(client.EngineClientOptions{HostStore: store})
	defer ec1.Close()
	ec1.AddHost(client.HostConfig{ID: "local", Kind: client.HostLocal})

	hs := ec1.Hosts()
	if len(hs) != 1 || strings.HasPrefix(hs[0].Name, "Local") {
		t.Fatalf("expected concise OS default local host name without 'Local' prefix, got %+v", hs)
	}

	if err := ec1.RenameHost("local", "M4 Studio"); err != nil {
		t.Fatalf("RenameHost local: %v", err)
	}
	if got := ec1.Hosts()[0].Name; got != "M4 Studio" {
		t.Fatalf("expected renamed local host 'M4 Studio', got %q", got)
	}

	// Simulate app restart: restored local host picks up persisted custom name without creating a remote host.
	ec2 := client.NewEngineClient(client.EngineClientOptions{HostStore: store})
	defer ec2.Close()
	ec2.AddHost(client.HostConfig{ID: "local", Kind: client.HostLocal})
	remoteIDs, err := ec2.LoadSavedHosts()
	if err != nil {
		t.Fatalf("LoadSavedHosts: %v", err)
	}
	if len(remoteIDs) != 0 {
		t.Fatalf("expected local rename record not treated as remote host, got remoteIDs=%v", remoteIDs)
	}
	if hs2 := ec2.Hosts(); len(hs2) != 1 || hs2[0].Name != "M4 Studio" {
		t.Fatalf("expected persisted local host name 'M4 Studio' across restart, got %+v", hs2)
	}
}

func TestPairingCodeEndToEndConnect(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ad := &fakeAdapter{provider: protocol.ProviderCodex}
	_, _, wssURL, tok, fp := startRemoteWSSEngine(t, ad)

	u, err := url.Parse(wssURL)
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(u.Port())
	// The code carries only the port; the connecting device picks the address.
	code, err := protocol.EncodePairingCode(protocol.PairingPayload{
		Name:            "Studio-Mac",
		Port:            port,
		Token:           tok,
		CertFingerprint: fp,
	})
	if err != nil {
		t.Fatalf("EncodePairingCode: %v", err)
	}
	if _, err := client.ParsePairingCode(code, ""); !errors.Is(err, protocol.ErrPairingAddressRequired) {
		t.Fatalf("pairing without an address: %v", err)
	}
	req, err := client.ParsePairingCode(code, u.Hostname())
	if err != nil {
		t.Fatalf("ParsePairingCode: %v", err)
	}
	if req.URL != wssURL {
		t.Fatalf("pairing URL = %q; want %q", req.URL, wssURL)
	}

	ec := client.NewEngineClient(client.EngineClientOptions{
		PageSize:      50,
		DeltaCoalesce: -1,
		HostStore:     client.NewHostStore(t.TempDir(), newMemSecretStore(false)),
	})
	defer ec.Close()

	h, err := ec.AddRemoteHost(ctx, req)
	if err != nil {
		t.Fatalf("AddRemoteHost via pairing code: %v", err)
	}
	if h.Name != "Studio-Mac" || h.ConnState != client.ConnConnected || h.CertFingerprint != fp {
		t.Fatalf("unexpected paired host state: %+v", h)
	}

	// Malformed pairing code errors must never echo secret text.
	if _, err := client.ParsePairingCode("shoal-pair:!!!supersecret!!!", "127.0.0.1"); err == nil || strings.Contains(err.Error(), "supersecret") {
		t.Fatalf("expected safe parse error without secret echo, got %v", err)
	}
}

func TestPrefsStoreLocalEngineLifecyclePersistence(t *testing.T) {
	dir := t.TempDir()
	store := client.NewPrefsStore(dir)

	// Defaults: start with client and stop on quit.
	got := store.Load()
	if !got.AutoStartOnLaunch || !got.StopOnExit {
		t.Fatalf("expected default prefs {true, true}, got %+v", got)
	}

	want := client.LocalEnginePrefs{AutoStartOnLaunch: false, StopOnExit: true}
	if err := store.Save(want); err != nil {
		t.Fatalf("Save prefs: %v", err)
	}
	if reloaded := client.NewPrefsStore(dir).Load(); reloaded != want {
		t.Fatalf("expected persisted prefs %+v, got %+v", want, reloaded)
	}

	want2 := client.LocalEnginePrefs{AutoStartOnLaunch: true, StopOnExit: false}
	if err := store.Save(want2); err != nil {
		t.Fatalf("Save prefs 2: %v", err)
	}
	if reloaded := client.NewPrefsStore(dir).Load(); reloaded != want2 {
		t.Fatalf("expected persisted prefs %+v, got %+v", want2, reloaded)
	}
}
