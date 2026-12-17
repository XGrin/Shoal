package transport

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/engine"
	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/rpcclient"
	"github.com/coder/websocket"
)

func TestRemoteWSSSecurityMatrixCredentialsRevocationAndRateLimit(t *testing.T) {
	dataDir := t.TempDir()
	eng, err := engine.Open(engine.Config{DataDir: dataDir})
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer eng.Close()

	localTok, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	tokens := NewTokenStore()
	tokens.AddLocalOnlyToken("local-default", localTok)

	localSrv := NewServer(eng, tokens, ServerOptions{LoopbackOnly: true})
	localURL, err := localSrv.Start("127.0.0.1:0")
	if err != nil {
		t.Fatalf("localSrv.Start: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = localSrv.Close(ctx)
		cancel()
	}()

	// Plaintext Start on non-loopback MUST be refused.
	badSrv := NewServer(eng, tokens, ServerOptions{LoopbackOnly: false})
	if _, err := badSrv.Start("0.0.0.0:0"); err == nil {
		t.Fatalf("expected plaintext Start on 0.0.0.0:0 to be refused")
	}

	// Non-loopback plaintext ws:// dial MUST be refused client-side too.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := rpcclient.DialWithOptions(ctx, "ws://192.0.2.10:8443/rpc", rpcclient.DialOptions{Token: localTok}); !errors.Is(err, rpcclient.ErrPlaintextRefused) {
		t.Fatalf("expected ErrPlaintextRefused for non-loopback ws://, got %v", err)
	}

	// Start remote WSS server with persistent auto-generated ECDSA cert.
	cert, fp, err := LoadOrGenerateTLS(dataDir, "", "", []string{"127.0.0.1", "::1"})
	if err != nil {
		t.Fatalf("LoadOrGenerateTLS: %v", err)
	}
	remoteSrv := NewServer(eng, tokens, ServerOptions{
		LoopbackOnly:  false,
		AuthFailLimit: 4,
	})
	remoteURL, err := remoteSrv.StartTLS("127.0.0.1:0", cert)
	if err != nil {
		t.Fatalf("remoteSrv.StartTLS: %v", err)
	}
	defer func() {
		sctx, scancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = remoteSrv.Close(sctx)
		scancel()
	}()

	// 0. Local-only admin token MUST be rejected on the remote WSS listener.
	if _, err := rpcclient.DialWithOptions(ctx, remoteURL, rpcclient.DialOptions{
		Token:           localTok,
		CertFingerprint: fp,
	}); !errors.Is(err, rpcclient.ErrAuthFailed) {
		t.Fatalf("expected local-only token rejected on remote WSS with ErrAuthFailed, got %v", err)
	}

	// 1. Create a per-device token via local loopback RPC.
	localClient, err := rpcclient.Dial(ctx, localURL, localTok)
	if err != nil {
		t.Fatalf("Dial local: %v", err)
	}
	defer localClient.Close()

	created, err := localClient.CreateToken(ctx, "iphone-16")
	if err != nil || created.Token == "" || created.Credential.ID == "" {
		t.Fatalf("CreateToken failed: %+v err=%v", created, err)
	}
	listed, err := localClient.ListTokens(ctx)
	if err != nil || len(listed) != 1 || listed[0].ID != created.Credential.ID {
		t.Fatalf("ListTokens unexpected: %+v err=%v", listed, err)
	}

	// 2. Unknown self-signed cert WITHOUT pin MUST be rejected with ErrTLSVerifyFailed.
	if _, err := rpcclient.DialWithOptions(ctx, remoteURL, rpcclient.DialOptions{
		Token: created.Token,
	}); !errors.Is(err, rpcclient.ErrTLSVerifyFailed) {
		t.Fatalf("expected ErrTLSVerifyFailed for unpinned self-signed cert, got %v", err)
	}

	// 3. Wrong pinned fingerprint MUST return CertMismatchError carrying Expected & Actual.
	wrongFP := "sha256:" + strings.Repeat("0", 64)
	_, err = rpcclient.DialWithOptions(ctx, remoteURL, rpcclient.DialOptions{
		Token:           created.Token,
		CertFingerprint: wrongFP,
	})
	var mismatch *rpcclient.CertMismatchError
	if !errors.As(err, &mismatch) || mismatch.Actual != fp || mismatch.Expected != wrongFP {
		t.Fatalf("expected CertMismatchError(expected=%s actual=%s), got %v", wrongFP, fp, err)
	}

	// 4. Correct pinned fingerprint + valid per-device token succeeds.
	remoteClient, err := rpcclient.DialWithOptions(ctx, remoteURL, rpcclient.DialOptions{
		Token:           created.Token,
		CertFingerprint: fp,
	})
	if err != nil {
		t.Fatalf("DialWithOptions valid WSS failed: %v", err)
	}
	hello, err := remoteClient.Hello(ctx, protocol.HelloParams{ClientName: "ios-test"})
	if err != nil || hello.EngineID != eng.EngineID() {
		t.Fatalf("remote Hello failed: %+v err=%v", hello, err)
	}

	// 5. Remote client MUST NOT be allowed to create tokens or shut down Engine.
	if _, err := remoteClient.CreateToken(ctx, "unauthorized"); err == nil {
		t.Fatalf("expected remote auth.token.create to be rejected")
	}
	if err := remoteClient.Shutdown(ctx); err == nil {
		t.Fatalf("expected remote system.shutdown to be rejected")
	}

	// 6. Protocol major version mismatch returns typed ErrVersionMismatch.
	if _, err := remoteClient.Hello(ctx, protocol.HelloParams{ProtocolMajor: 99}); !errors.Is(err, rpcclient.ErrVersionMismatch) {
		t.Fatalf("expected ErrVersionMismatch, got %v", err)
	}

	// 7. Browser cross-origin Origin header MUST be rejected on remote WSS.
	_, resp, oerr := websocket.Dial(ctx, remoteURL, &websocket.DialOptions{
		HTTPClient: &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					MinVersion:         tls.VersionTLS12,
					InsecureSkipVerify: true, // test-only to reach HTTP Origin rejection layer
				},
			},
		},
		HTTPHeader: http.Header{
			"Authorization": []string{"Bearer " + created.Token},
			"Origin":        []string{"https://evil.example"},
		},
	})
	if oerr == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected HTTP 403 for Origin header, got resp=%v err=%v", resp, oerr)
	}

	// 8. Revoking the device credential IMMEDIATELY disconnects active remoteClient AND rejects future dials.
	if err := localClient.RevokeToken(ctx, created.Credential.ID); err != nil {
		t.Fatalf("RevokeToken: %v", err)
	}
	select {
	case <-remoteClient.Done():
	case <-time.After(3 * time.Second):
		t.Fatalf("expected active remote connection to be kicked immediately upon revocation")
	}

	// 9. Repeated invalid/revoked auth attempts hit per-IP rate limiter (HTTP 429).
	var saw429 bool
	for i := 0; i < 6; i++ {
		_, rerr := rpcclient.DialWithOptions(ctx, remoteURL, rpcclient.DialOptions{
			Token:           created.Token,
			CertFingerprint: fp,
		})
		if errors.Is(rerr, rpcclient.ErrRateLimited) {
			saw429 = true
			break
		}
		if !errors.Is(rerr, rpcclient.ErrAuthFailed) {
			t.Fatalf("attempt %d: expected ErrAuthFailed or ErrRateLimited, got %v", i, rerr)
		}
	}
	if !saw429 {
		t.Fatalf("expected HTTP 429 rate limit after repeated auth failures")
	}

	// 10. Reloading credentials from SQLite after Engine restart preserves active tokens and excludes revoked ones.
	created2, err := localClient.CreateToken(ctx, "ipad-pro")
	if err != nil {
		t.Fatalf("CreateToken 2: %v", err)
	}
	reloaded := NewTokenStore()
	if err := reloaded.LoadFromStore(eng.Store()); err != nil {
		t.Fatalf("LoadFromStore: %v", err)
	}
	if _, _, ok := reloaded.VerifyForListener(created.Token, false); ok {
		t.Fatalf("revoked token should not verify after reload")
	}
	if cid, _, ok := reloaded.VerifyForListener(created2.Token, false); !ok || cid != created2.Credential.ID {
		t.Fatalf("active persisted token failed to verify after reload: cid=%q ok=%v", cid, ok)
	}

	// 11. Verify IPv6 [::1] WSS address formatting and dial if IPv6 loopback is available on host.
	if ln6, err := net.Listen("tcp", "[::1]:0"); err == nil {
		_ = ln6.Close()
		srv6 := NewServer(eng, reloaded, ServerOptions{LoopbackOnly: false})
		url6, err := srv6.StartTLS("[::1]:0", cert)
		if err != nil {
			t.Fatalf("StartTLS IPv6: %v", err)
		}
		defer func() {
			sctx, scancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = srv6.Close(sctx)
			scancel()
		}()
		c6, err := rpcclient.DialWithOptions(ctx, url6, rpcclient.DialOptions{
			Token:           created2.Token,
			CertFingerprint: fp,
		})
		if err != nil {
			t.Fatalf("Dial IPv6 WSS (%s) failed: %v", url6, err)
		}
		defer c6.Close()
		if _, err := c6.Hello(ctx, protocol.HelloParams{ClientName: "ipv6-test"}); err != nil {
			t.Fatalf("IPv6 Hello: %v", err)
		}
	}

	// Silence unused import check if hex helper needed in future assertions.
	_ = hex.EncodeToString
}

func TestSecurityRegressionsRedirectQueryAdminExpiryAndRateLimit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 1. P1-1: WSS -> HTTP redirect MUST be refused before following, never leaking Authorization.
	var plaintextHits atomic.Int32
	plainTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		plaintextHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer plainTarget.Close()

	cert, fp, err := LoadOrGenerateTLS(t.TempDir(), "", "", []string{"127.0.0.1"})
	if err != nil {
		t.Fatalf("LoadOrGenerateTLS: %v", err)
	}
	redirLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen redirector: %v", err)
	}
	redirTLS := tls.NewListener(redirLn, &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{cert},
	})
	redirSrv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, plainTarget.URL+"/rpc", http.StatusFound)
		}),
	}
	go func() { _ = redirSrv.Serve(redirTLS) }()
	defer redirSrv.Close()

	_, err = rpcclient.DialWithOptions(ctx, "wss://"+redirLn.Addr().String()+"/rpc", rpcclient.DialOptions{
		Token:           "never-leak-token",
		CertFingerprint: fp,
	})
	if !errors.Is(err, rpcclient.ErrRedirectRefused) {
		t.Fatalf("expected ErrRedirectRefused on WSS redirect, got %v", err)
	}
	if plaintextHits.Load() != 0 {
		t.Fatalf("SECURITY VIOLATION: redirect target received %d plaintext requests", plaintextHits.Load())
	}

	// 2. P1-4: URL with userinfo, query params, or fragment MUST be rejected without echoing secrets.
	badURLs := []struct {
		raw    string
		secret string
	}{
		{"wss://user:supersecret@127.0.0.1:8443/rpc", "supersecret"},
		{"wss://127.0.0.1:8443/rpc?token=toksecret99", "toksecret99"},
		{"wss://127.0.0.1:8443/rpc#fragsecret", "fragsecret"},
	}
	for _, tc := range badURLs {
		_, err := rpcclient.SanitizeAndValidateURL(tc.raw, true)
		if err == nil {
			t.Fatalf("expected SanitizeAndValidateURL to reject %q", tc.raw)
		}
		if strings.Contains(err.Error(), tc.secret) {
			t.Fatalf("error echoed secret %q: %v", tc.secret, err)
		}
	}

	// 3. P2-4: Non-admin per-device token MUST be rejected for admin RPCs even on local loopback listener.
	dataDir := t.TempDir()
	eng, err := engine.Open(engine.Config{DataDir: dataDir})
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer eng.Close()

	adminTok, _ := GenerateToken()
	tokens := NewTokenStore()
	tokens.AddLocalOnlyToken("local-admin", adminTok)
	localSrv := NewServer(eng, tokens, ServerOptions{LoopbackOnly: true})
	localURL, err := localSrv.Start("127.0.0.1:0")
	if err != nil {
		t.Fatalf("localSrv.Start: %v", err)
	}
	defer func() {
		sctx, scancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = localSrv.Close(sctx)
		scancel()
	}()

	adminClient, err := rpcclient.Dial(ctx, localURL, adminTok)
	if err != nil {
		t.Fatalf("Dial admin: %v", err)
	}
	defer adminClient.Close()
	devCred, err := adminClient.CreateToken(ctx, "forwarded-device")
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}

	devOnLocal, err := rpcclient.Dial(ctx, localURL, devCred.Token)
	if err != nil {
		t.Fatalf("Dial local with device token: %v", err)
	}
	defer devOnLocal.Close()
	if _, err := devOnLocal.CreateToken(ctx, "escalated"); err == nil {
		t.Fatalf("expected non-admin device token rejected for auth.token.create on loopback")
	}
	if _, err := devOnLocal.ListTokens(ctx); err == nil {
		t.Fatalf("expected non-admin device token rejected for auth.token.list on loopback")
	}
	if err := devOnLocal.RevokeToken(ctx, devCred.Credential.ID); err == nil {
		t.Fatalf("expected non-admin device token rejected for auth.token.revoke on loopback")
	}
	if err := devOnLocal.Shutdown(ctx); err == nil {
		t.Fatalf("expected non-admin device token rejected for system.shutdown on loopback")
	}

	// 4. Nit: Pinned certificate that has expired MUST be rejected with ErrTLSVerifyFailed.
	expiredCert, expiredFP := makeTestCert(t, time.Now().Add(-48*time.Hour), time.Now().Add(-2*time.Hour))
	expSrv := NewServer(eng, tokens, ServerOptions{LoopbackOnly: false})
	expURL, err := expSrv.StartTLS("127.0.0.1:0", expiredCert)
	if err != nil {
		t.Fatalf("StartTLS expired: %v", err)
	}
	defer func() {
		sctx, scancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = expSrv.Close(sctx)
		scancel()
	}()
	if _, err := rpcclient.DialWithOptions(ctx, expURL, rpcclient.DialOptions{
		Token:           devCred.Token,
		CertFingerprint: expiredFP,
	}); !errors.Is(err, rpcclient.ErrTLSVerifyFailed) {
		t.Fatalf("expected ErrTLSVerifyFailed for expired pinned cert, got %v", err)
	}

	// 5. P2-2: Rate limiter MUST preserve active blocks when table reaches capacity.
	rl := NewAuthRateLimiter(2, time.Minute)
	rl.RecordFailure("10.0.0.1")
	rl.RecordFailure("10.0.0.1")
	if rl.Allow("10.0.0.1") {
		t.Fatalf("expected 10.0.0.1 blocked after reaching limit")
	}
	for i := 0; i < 4200; i++ {
		rl.RecordFailure(fmt.Sprintf("10.%d.%d.%d", (i>>16)&0xff, (i>>8)&0xff, i&0xff))
	}
	if rl.Allow("10.0.0.1") {
		t.Fatalf("active block for 10.0.0.1 was evicted under table pressure")
	}

	// 6. P2-7: Scoped IPv6 host formatting produces a valid RFC 6874 URL.
	scoped := (&url.URL{Scheme: "wss", Host: "[fe80::1%en0]:8443", Path: "/rpc"}).String()
	parsed, err := url.Parse(scoped)
	if err != nil || !strings.Contains(scoped, "%25en0") {
		t.Fatalf("expected valid escaped scoped IPv6 URL, got %q err=%v parsed=%v", scoped, err, parsed)
	}
}

func makeTestCert(t *testing.T, notBefore, notAfter time.Time) (tls.Certificate, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "Shoal Expired Test"},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("ParseCertificate: %v", err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, CertFingerprint(der)
}

func TestRemoteProviderAdminGatesHookCleanupAndDeleteBroadcast(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	dataDir := t.TempDir()
	eng, err := engine.Open(engine.Config{
		DataDir:  dataDir,
		Adapters: []harness.Adapter{&stubAdapter{}},
	})
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer eng.Close()

	tokens := NewTokenStore()
	localTok, _ := GenerateToken()
	tokens.AddLocalOnlyToken("local-default", localTok)
	_, remoteTok, err := tokens.CreatePersisted(eng.Store(), "iphone")
	if err != nil {
		t.Fatalf("CreatePersisted: %v", err)
	}

	localSrv := NewServer(eng, tokens, ServerOptions{LoopbackOnly: true})
	localURL, err := localSrv.Start("127.0.0.1:0")
	if err != nil {
		t.Fatalf("localSrv.Start: %v", err)
	}
	defer localSrv.Close(context.Background())

	cert, fp, err := LoadOrGenerateTLS(dataDir, "", "", []string{"127.0.0.1"})
	if err != nil {
		t.Fatalf("LoadOrGenerateTLS: %v", err)
	}
	remoteSrv := NewServer(eng, tokens, ServerOptions{LoopbackOnly: false})
	remoteURL, err := remoteSrv.StartTLS("127.0.0.1:0", cert)
	if err != nil {
		t.Fatalf("remoteSrv.StartTLS: %v", err)
	}

	// 1. Remote paired device MUST be rejected from provider.configure and provider.install.
	rc, err := rpcclient.DialWithOptions(ctx, remoteURL, rpcclient.DialOptions{
		Token:           remoteTok,
		CertFingerprint: fp,
	})
	if err != nil {
		t.Fatalf("Dial remote: %v", err)
	}
	defer rc.Close()

	if _, err := rc.ConfigureProvider(ctx, protocol.ProviderCodex, "/bin/sh"); err == nil {
		t.Fatalf("expected remote paired credential rejected on provider.configure")
	}
	if _, err := rc.InstallProvider(ctx, protocol.ProviderCodex); err == nil {
		t.Fatalf("expected remote paired credential rejected on provider.install")
	}

	// 2. Deleting a session from local client broadcasts session.deleted to connected remote client.
	lc, err := rpcclient.Dial(ctx, localURL, localTok)
	if err != nil {
		t.Fatalf("Dial local: %v", err)
	}
	defer lc.Close()

	ws, err := lc.AddWorkspace(ctx, protocol.WorkspaceAddParams{Name: "Repo", RootPath: t.TempDir()})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := lc.CreateSession(ctx, protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderCodex})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, err := rc.Subscribe(ctx, sess.ID, 0); err != nil {
		t.Fatalf("remote Subscribe: %v", err)
	}
	if err := lc.DeleteSession(ctx, sess.ID); err != nil {
		t.Fatalf("local DeleteSession: %v", err)
	}

	gotDeleted := false
	deadline := time.After(3 * time.Second)
	for !gotDeleted {
		select {
		case ev, ok := <-rc.Events():
			if !ok {
				t.Fatalf("remote events closed before receiving session.deleted")
			}
			if ev.Kind == protocol.EventSessionDeleted && ev.SessionID == sess.ID {
				gotDeleted = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for session.deleted broadcast on remote client")
		}
	}

	// 3. Closing remoteSrv unregisters its TokenStore revoke hook (no leak across toggles).
	beforeHooks := len(tokens.revokeHooks)
	if err := remoteSrv.Close(context.Background()); err != nil {
		t.Fatalf("remoteSrv.Close: %v", err)
	}
	tokens.mu.RLock()
	afterHooks := len(tokens.revokeHooks)
	tokens.mu.RUnlock()
	if afterHooks != beforeHooks-1 {
		t.Fatalf("expected revokeHooks count to drop from %d to %d after Server.Close, got %d", beforeHooks, beforeHooks-1, afterHooks)
	}
}
