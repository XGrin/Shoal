package rpcclient

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var (
	// ErrRateLimited indicates the Engine rejected authentication due to too many recent failures (HTTP 429).
	ErrRateLimited = errors.New("too many authentication attempts; try again later")
	// ErrPlaintextRefused indicates a non-loopback ws:// URL was rejected (WSS is mandatory for remote hosts).
	ErrPlaintextRefused = errors.New("refusing plaintext ws:// connection to non-loopback host; use wss://")
	// ErrRedirectRefused indicates the server attempted an HTTP redirect during WebSocket upgrade.
	ErrRedirectRefused = errors.New("WebSocket handshake redirects are refused")
	// ErrTLSVerifyFailed indicates TLS handshake or X.509 certificate verification failed.
	ErrTLSVerifyFailed = errors.New("TLS certificate verification failed")
	// ErrCertMismatch indicates the server presented a certificate whose SHA-256 fingerprint does not match the pinned fingerprint.
	ErrCertMismatch = errors.New("server certificate fingerprint changed")
	// ErrVersionMismatch indicates the Engine protocol major version is incompatible with this client.
	ErrVersionMismatch = errors.New("engine protocol version mismatch")
)

// CertMismatchError carries both the expected pinned fingerprint and the actual certificate fingerprint
// presented by the remote Engine so the UI can show both and ask the user to verify out-of-band.
type CertMismatchError struct {
	Expected string
	Actual   string
}

func (e *CertMismatchError) Error() string {
	return fmt.Sprintf("%s (expected %s, got %s)", ErrCertMismatch.Error(), e.Expected, e.Actual)
}

func (e *CertMismatchError) Unwrap() error { return ErrCertMismatch }

// DialOptions configures authenticated local ws:// or remote wss:// WebSocket connections.
type DialOptions struct {
	Token string
	// CertFingerprint optionally pins the remote server's leaf certificate SHA-256 fingerprint
	// (e.g. "sha256:<64 hex chars>" or colon-separated hex). When empty on wss://, standard OS/RootCAs
	// certificate chain verification is strictly enforced.
	CertFingerprint string
	// RootCAs optionally overrides system root CAs for standard wss:// verification (useful in tests).
	RootCAs *x509.CertPool
}

// NormalizeFingerprint validates and canonicalizes a SHA-256 certificate fingerprint to "sha256:<64 lowercase hex>".
func NormalizeFingerprint(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	lower := strings.ToLower(s)
	lower = strings.TrimPrefix(lower, "sha256:")
	lower = strings.ReplaceAll(lower, ":", "")
	lower = strings.ReplaceAll(lower, " ", "")
	if len(lower) != 64 {
		return "", fmt.Errorf("invalid SHA-256 certificate fingerprint length (%d hex chars; expected 64)", len(lower))
	}
	if _, err := hex.DecodeString(lower); err != nil {
		return "", fmt.Errorf("invalid SHA-256 certificate fingerprint: %w", err)
	}
	return "sha256:" + lower, nil
}

// SanitizeAndValidateURL validates an Engine WebSocket URL without ever echoing sensitive
// query parameters or userinfo in error messages.
// When allowLoopbackWS is false (all remote hosts), only wss:// is accepted.
func SanitizeAndValidateURL(rawURL string, allowLoopbackWS bool) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", errors.New("engine WebSocket URL is required")
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return "", errors.New("invalid engine WebSocket URL format")
	}
	if u.User != nil {
		return "", errors.New("engine URL must not contain embedded userinfo credentials")
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", errors.New("engine URL must not contain query parameters or fragments")
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "wss":
		u.Scheme = "wss"
	case "ws":
		if !allowLoopbackWS || !isLoopbackHostname(u.Hostname()) {
			return "", ErrPlaintextRefused
		}
		u.Scheme = "ws"
	default:
		if allowLoopbackWS {
			return "", errors.New("unsupported WebSocket URL scheme (expected wss:// or loopback ws://)")
		}
		return "", errors.New("remote host URL must use wss://")
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = "/rpc"
	}
	return u.String(), nil
}

// IsLoopbackURL reports whether rawURL targets a loopback host (127.0.0.1, ::1, localhost).
func IsLoopbackURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	return isLoopbackHostname(u.Hostname())
}

func isLoopbackHostname(host string) bool {
	h := strings.Trim(strings.TrimSpace(host), "[]")
	if idx := strings.IndexByte(h, '%'); idx >= 0 {
		h = h[:idx]
	}
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func refuseRedirects(_ *http.Request, _ []*http.Request) error {
	return ErrRedirectRefused
}

func validateAndBuildHTTPClient(wsURL string, opts DialOptions) (string, *http.Client, error) {
	cleanURL, err := SanitizeAndValidateURL(wsURL, true)
	if err != nil {
		return "", nil, err
	}
	u, _ := url.Parse(cleanURL)
	baseDialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}

	switch u.Scheme {
	case "ws":
		// Verify the actual resolved TCP peer IP is loopback so /etc/hosts or DNS tricks
		// cannot route a plaintext ws:// connection off-host.
		loopbackDial := func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := baseDialer.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			if tcpAddr, ok := conn.RemoteAddr().(*net.TCPAddr); !ok || !tcpAddr.IP.IsLoopback() {
				_ = conn.Close()
				return nil, ErrPlaintextRefused
			}
			return conn, nil
		}
		return cleanURL, &http.Client{
			CheckRedirect: refuseRedirects,
			Transport: &http.Transport{
				Proxy:       nil,
				DialContext: loopbackDial,
			},
		}, nil

	case "wss":
		tlsCfg, err := buildTLSConfig(opts)
		if err != nil {
			return "", nil, err
		}
		return cleanURL, &http.Client{
			CheckRedirect: refuseRedirects,
			Transport: &http.Transport{
				Proxy:                 nil,
				DialContext:           baseDialer.DialContext,
				TLSClientConfig:       tlsCfg,
				TLSHandshakeTimeout:   10 * time.Second,
				ForceAttemptHTTP2:     false,
				DisableCompression:    false,
				ExpectContinueTimeout: 1 * time.Second,
			},
		}, nil

	default:
		return "", nil, errors.New("unsupported WebSocket URL scheme")
	}
}

func buildTLSConfig(opts DialOptions) (*tls.Config, error) {
	pin, err := NormalizeFingerprint(opts.CertFingerprint)
	if err != nil {
		return nil, err
	}
	if pin == "" {
		return &tls.Config{
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: false,
			RootCAs:            opts.RootCAs,
		}, nil
	}

	expectedHex := strings.TrimPrefix(pin, "sha256:")
	expectedBytes, err := hex.DecodeString(expectedHex)
	if err != nil || len(expectedBytes) != 32 {
		return nil, fmt.Errorf("invalid pinned fingerprint")
	}

	// Pinning mode bypasses public CA chain lookup ONLY to enforce an explicit constant-time
	// SHA-256 match and validity window check against the user-verified leaf certificate.
	return &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if cs.Version < tls.VersionTLS12 {
				return fmt.Errorf("%w: TLS version too old", ErrTLSVerifyFailed)
			}
			if len(cs.PeerCertificates) == 0 {
				return fmt.Errorf("%w: server presented no TLS certificate", ErrTLSVerifyFailed)
			}
			leaf := cs.PeerCertificates[0]
			sum := sha256.Sum256(leaf.Raw)
			if subtle.ConstantTimeCompare(sum[:], expectedBytes) != 1 {
				actual := "sha256:" + hex.EncodeToString(sum[:])
				return &CertMismatchError{
					Expected: pin,
					Actual:   actual,
				}
			}
			now := time.Now()
			if now.Before(leaf.NotBefore) || now.After(leaf.NotAfter) {
				return fmt.Errorf("%w: pinned certificate is expired or not yet valid", ErrTLSVerifyFailed)
			}
			return nil
		},
	}, nil
}

func classifyDialError(err error, resp *http.Response) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrRedirectRefused) {
		return ErrRedirectRefused
	}
	if errors.Is(err, ErrPlaintextRefused) {
		return ErrPlaintextRefused
	}
	if resp != nil {
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			return ErrRedirectRefused
		}
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			return fmt.Errorf("%w: HTTP %d", ErrAuthFailed, resp.StatusCode)
		case http.StatusTooManyRequests:
			return fmt.Errorf("%w: HTTP 429", ErrRateLimited)
		}
	}
	var mismatch *CertMismatchError
	if errors.As(err, &mismatch) {
		return mismatch
	}
	var (
		certVerErr *tls.CertificateVerificationError
		unkAuth    x509.UnknownAuthorityError
		hostErr    x509.HostnameError
		certInval  x509.CertificateInvalidError
		recHdr     tls.RecordHeaderError
		alertErr   tls.AlertError
	)
	if errors.As(err, &certVerErr) || errors.As(err, &unkAuth) || errors.As(err, &hostErr) ||
		errors.As(err, &certInval) || errors.As(err, &recHdr) || errors.As(err, &alertErr) ||
		errors.Is(err, ErrTLSVerifyFailed) {
		return fmt.Errorf("%w: %w", ErrTLSVerifyFailed, err)
	}
	return err
}
