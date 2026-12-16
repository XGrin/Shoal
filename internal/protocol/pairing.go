package protocol

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
)

const (
	PairingCodePrefix = "shoal-pair:"

	// DefaultRemotePort is where the remote WSS listener binds when no address is
	// given. It is unassigned in the IANA registry and outside the ephemeral
	// ranges of Linux and macOS, so it rarely collides with another service.
	DefaultRemotePort = 28123
)

// PairingPayload carries the credentials encoded into a copyable pairing code (analogous to
// T3 Code's pairing code). The Engine listens on every address, so the code carries the
// listener port and the connecting device supplies the address it reaches the host through;
// URL is set only when the host advertises one. Decoded strictly in client memory and never
// sent in HTTP URLs or logs.
type PairingPayload struct {
	Name            string `json:"n,omitempty"`
	URL             string `json:"u,omitempty"`
	Port            int    `json:"p,omitempty"`
	Token           string `json:"t"`
	CertFingerprint string `json:"f,omitempty"`
}

// ErrPairingAddressRequired reports a pairing code without an advertised URL used without an address.
var ErrPairingAddressRequired = errors.New("pairing address required")

// RemoteURL returns the wss:// URL to dial: address (a host or IP, host:port, or wss:// URL) on
// the code's port, or the advertised URL when address is empty.
func (p PairingPayload) RemoteURL(address string) (string, error) {
	base := p.URL
	if base == "" {
		base = "wss://" + net.JoinHostPort("0.0.0.0", strconv.Itoa(p.Port)) + "/rpc"
	}
	if strings.TrimSpace(address) == "" {
		if p.URL == "" {
			return "", ErrPairingAddressRequired
		}
		return p.URL, nil
	}
	return RemoteURLWithHost(base, address)
}

func (p *PairingPayload) normalize() error {
	p.URL = strings.TrimSpace(p.URL)
	p.Token = strings.TrimSpace(p.Token)
	p.Name = strings.TrimSpace(p.Name)
	p.CertFingerprint = strings.TrimSpace(p.CertFingerprint)
	if p.Token == "" || (p.URL == "" && (p.Port <= 0 || p.Port > 65535)) {
		return errors.New("pairing code missing address or token")
	}
	return nil
}

// EncodePairingCode encodes p into a single copyable shoal-pair:<base64url> token string.
func EncodePairingCode(p PairingPayload) (string, error) {
	if err := p.normalize(); err != nil {
		return "", err
	}
	b, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return PairingCodePrefix + base64.RawURLEncoding.EncodeToString(b), nil
}

// ErrInvalidPairingAddress reports an address that is not a host, host:port, or wss:// URL.
var ErrInvalidPairingAddress = errors.New("invalid pairing address")

// RemoteURLWithHost points base (a remote wss:// URL) at address, which may be a complete
// wss:// URL, host:port, or a bare host or IP that keeps base's port and path.
func RemoteURLWithHost(base, address string) (string, error) {
	addr := strings.TrimSpace(address)
	if addr == "" {
		return "", ErrInvalidPairingAddress
	}
	b, err := url.Parse(strings.TrimSpace(base))
	if err != nil || b.Scheme != "wss" || b.Host == "" {
		return "", errors.New("invalid remote url")
	}
	if strings.Contains(addr, "://") {
		u, err := url.Parse(addr)
		if err != nil || u.Scheme != "wss" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || !validPairingPort(u) {
			return "", ErrInvalidPairingAddress
		}
		if u.Path == "" {
			u.Path = b.Path
		}
		return u.String(), nil
	}
	if ip := net.ParseIP(strings.Trim(addr, "[]")); ip != nil && ip.To4() == nil {
		addr = "[" + ip.String() + "]"
	}
	if _, _, err := net.SplitHostPort(addr); err != nil && b.Port() != "" {
		addr = net.JoinHostPort(strings.Trim(addr, "[]"), b.Port())
	}
	u, err := url.Parse("wss://" + addr)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || !validPairingPort(u) {
		return "", ErrInvalidPairingAddress
	}
	b.Host = u.Host
	return b.String(), nil
}

// url.Parse accepts a bare trailing colon ("host:") as an empty port and any
// digits as a port, so the range is checked here rather than by Port() alone.
func validPairingPort(u *url.URL) bool {
	if strings.HasSuffix(u.Host, ":") {
		return false
	}
	p := u.Port()
	if p == "" {
		return true
	}
	n, err := strconv.Atoi(p)
	return err == nil && n >= 1 && n <= 65535
}

// DecodePairingCode parses a shoal-pair:<base64url> code without echoing secrets in errors.
func DecodePairingCode(code string) (PairingPayload, error) {
	s := strings.TrimSpace(code)
	if !strings.HasPrefix(s, PairingCodePrefix) {
		return PairingPayload{}, errors.New("invalid pairing code format")
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(strings.TrimPrefix(s, PairingCodePrefix)))
	if err != nil {
		return PairingPayload{}, errors.New("invalid pairing code encoding")
	}
	var p PairingPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return PairingPayload{}, errors.New("invalid pairing code payload")
	}
	if err := p.normalize(); err != nil {
		return PairingPayload{}, err
	}
	return p, nil
}
