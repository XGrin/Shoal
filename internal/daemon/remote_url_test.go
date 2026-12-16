package daemon

import "testing"

func TestAdvertisedRemoteURL(t *testing.T) {
	cases := []struct{ bound, advertise, want string }{
		{"wss://0.0.0.0:8443/rpc", "", ""},
		{"wss://[::]:8443/rpc", "", ""},
		{"wss://127.0.0.1:9443/rpc", "", "wss://127.0.0.1:9443/rpc"},
		{"wss://[::]:8443/rpc", "nas.example.com", "wss://nas.example.com:8443/rpc"},
		{"wss://0.0.0.0:8443/rpc", "203.0.113.7:443", "wss://203.0.113.7:443/rpc"},
	}
	for _, c := range cases {
		if got := advertisedRemoteURL(c.bound, c.advertise); got != c.want {
			t.Errorf("advertisedRemoteURL(%q, %q) = %q; want %q", c.bound, c.advertise, got, c.want)
		}
	}
}
