package protocol

import (
	"errors"
	"testing"
)

func TestPairingPayloadRemoteURL(t *testing.T) {
	portOnly := PairingPayload{Port: 8443, Token: "tok"}
	if _, err := portOnly.RemoteURL(" "); !errors.Is(err, ErrPairingAddressRequired) {
		t.Fatalf("empty address: %v", err)
	}
	for addr, want := range map[string]string{
		"100.100.1.2":            "wss://100.100.1.2:8443/rpc",
		"192.168.1.5":            "wss://192.168.1.5:8443/rpc",
		"nas.example.com:443":    "wss://nas.example.com:443/rpc",
		"fd7a:115c:a1e0::1":      "wss://[fd7a:115c:a1e0::1]:8443/rpc",
		"wss://nas.example.com/": "wss://nas.example.com/",
	} {
		if got, err := portOnly.RemoteURL(addr); err != nil || got != want {
			t.Errorf("RemoteURL(%q) = %q, %v; want %q", addr, got, err, want)
		}
	}
	advertised := PairingPayload{URL: "wss://nas.example.com:8443/rpc", Port: 8443, Token: "tok"}
	if got, err := advertised.RemoteURL(""); err != nil || got != advertised.URL {
		t.Fatalf("advertised URL = %q, %v", got, err)
	}
	if got, _ := advertised.RemoteURL("10.0.0.2"); got != "wss://10.0.0.2:8443/rpc" {
		t.Fatalf("address overrides advertised URL: %q", got)
	}

	code, err := EncodePairingCode(PairingPayload{Name: "Studio", Port: 8443, Token: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	if p, err := DecodePairingCode(code); err != nil || p.Port != 8443 || p.URL != "" {
		t.Fatalf("round trip = %+v, %v", p, err)
	}
	for _, p := range []PairingPayload{{Token: "tok"}, {Port: 70000, Token: "tok"}, {Port: 8443}} {
		if _, err := EncodePairingCode(p); err == nil {
			t.Errorf("EncodePairingCode(%+v) should fail", p)
		}
	}
}

func TestRemoteURLWithHost(t *testing.T) {
	const base = "wss://100.100.1.2:8443/rpc"
	ok := []struct{ addr, want string }{
		{"192.168.1.5", "wss://192.168.1.5:8443/rpc"},
		{" 203.0.113.7:9443 ", "wss://203.0.113.7:9443/rpc"},
		{"nas.example.com", "wss://nas.example.com:8443/rpc"},
		{"fd7a:115c:a1e0::1", "wss://[fd7a:115c:a1e0::1]:8443/rpc"},
		{"[fd7a:115c:a1e0::1]", "wss://[fd7a:115c:a1e0::1]:8443/rpc"},
		{"[fd7a:115c:a1e0::1]:443", "wss://[fd7a:115c:a1e0::1]:443/rpc"},
		{"wss://nas.example.com", "wss://nas.example.com/rpc"},
		{"wss://192.168.1.5:8443/rpc", "wss://192.168.1.5:8443/rpc"},
	}
	for _, c := range ok {
		got, err := RemoteURLWithHost(base, c.addr)
		if err != nil || got != c.want {
			t.Errorf("RemoteURLWithHost(%q) = %q, %v; want %q", c.addr, got, err, c.want)
		}
	}
	for _, addr := range []string{"", "  ", "ws://192.168.1.5:8443/rpc", "https://nas.example.com", "nas.example.com/rpc", "user@nas.example.com", "nas.example.com:port", "wss://u:p@nas.example.com", "nas?x=1",
		"nas.example.com:", "nas.example.com:0", "nas.example.com:99999", ":0", ":99999", "wss://nas.example.com:8443/rpc?", "wss://nas.example.com:", "wss://nas.example.com:0/rpc"} {
		if got, err := RemoteURLWithHost(base, addr); err == nil {
			t.Errorf("RemoteURLWithHost(%q) = %q; want error", addr, got)
		}
	}
	if _, err := RemoteURLWithHost("ws://127.0.0.1:1/rpc", "192.168.1.5"); err == nil {
		t.Error("plaintext base must be rejected")
	}
}
