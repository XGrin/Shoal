package codex

import (
	"testing"

	"github.com/XGrin/Shoal/internal/protocol"
)

func TestParseCodexLoginStatus(t *testing.T) {
	cases := []struct {
		name      string
		raw       string
		exitOK    bool
		wantState protocol.AuthState
		wantLabel string
	}{
		{
			name:      "chatgpt logged in",
			raw:       "Logged in using ChatGPT\n",
			exitOK:    true,
			wantState: protocol.AuthAuthenticated,
			wantLabel: "ChatGPT",
		},
		{
			name:      "api key logged in",
			raw:       "Logged in using an API key - sk-proj-SECRET123\n",
			exitOK:    true,
			wantState: protocol.AuthAuthenticated,
			wantLabel: "API key",
		},
		{
			name:      "never leaks email address",
			raw:       "Logged in as dev@example.com\n",
			exitOK:    true,
			wantState: protocol.AuthAuthenticated,
			wantLabel: "",
		},
		{
			name:      "explicitly not logged in",
			raw:       "Not logged in\n",
			exitOK:    false,
			wantState: protocol.AuthUnauthenticated,
			wantLabel: "",
		},
		{
			name:      "unrecognized subcommand degrades to unknown",
			raw:       "error: unrecognized subcommand 'login'\nUsage: codex [OPTIONS]\n",
			exitOK:    false,
			wantState: protocol.AuthUnknown,
			wantLabel: "",
		},
		{
			name:      "empty output degrades to unknown",
			raw:       "",
			exitOK:    false,
			wantState: protocol.AuthUnknown,
			wantLabel: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseCodexLoginStatus(tc.raw, tc.exitOK)
			if got.State != tc.wantState || got.Label != tc.wantLabel {
				t.Fatalf("parseCodexLoginStatus(%q, %v) = %+v, want {State:%q Label:%q}", tc.raw, tc.exitOK, got, tc.wantState, tc.wantLabel)
			}
		})
	}
}

func TestCodexAdapterStaticAndOverrideAuth(t *testing.T) {
	ad := NewAdapter(Config{Binary: "/nonexistent/codex-missing"})
	st := ad.StaticCapabilities()
	if st.AuthState != protocol.AuthUnknown {
		t.Fatalf("StaticCapabilities AuthState = %q, want unknown", st.AuthState)
	}
	if st.LoginCommand != "codex login" || st.LogoutCommand != "codex logout" || st.DeviceLoginCommand != "codex login --device-auth" {
		t.Fatalf("unexpected static commands: %+v", st)
	}
	if st.RecommendedVersion == "" {
		t.Fatalf("expected RecommendedVersion set")
	}

	// Override works and clears on InvalidateCache.
	ad.UpdateAuthState(protocol.AuthExpired, "")
	if ov, ok := ad.auth.Override(); !ok || ov.State != protocol.AuthExpired {
		t.Fatalf("expected AuthExpired override, got %+v ok=%v", ov, ok)
	}
	ad.ClearExpiredAuth()
	if _, ok := ad.auth.Override(); ok {
		t.Fatalf("expected ClearExpiredAuth to remove expired override")
	}
}
