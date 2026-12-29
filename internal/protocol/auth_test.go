package protocol

import "testing"

func TestAuthStateNormalizedAndNeedsAuth(t *testing.T) {
	cases := []struct {
		in        AuthState
		wantNorm  AuthState
		needsAuth bool
	}{
		{"", AuthUnknown, false},
		{AuthUnknown, AuthUnknown, false},
		{AuthState("bogus"), AuthUnknown, false},
		{AuthAuthenticated, AuthAuthenticated, false},
		{AuthUnauthenticated, AuthUnauthenticated, true},
		{AuthUnconfigured, AuthUnconfigured, true},
		{AuthExpired, AuthExpired, true},
	}
	for _, tc := range cases {
		if got := tc.in.Normalized(); got != tc.wantNorm {
			t.Errorf("AuthState(%q).Normalized() = %q, want %q", tc.in, got, tc.wantNorm)
		}
		if got := tc.in.NeedsAuth(); got != tc.needsAuth {
			t.Errorf("AuthState(%q).NeedsAuth() = %v, want %v", tc.in, got, tc.needsAuth)
		}
	}
}

func TestCompareSemverAndUpdateAvailable(t *testing.T) {
	cases := []struct {
		installed   string
		recommended string
		wantUpdate  bool
	}{
		{"v0.42.0", "v0.45.0", true},
		{"0.174.0", "v0.177.0", true},
		{"v0.177.0", "v0.177.0", false},
		{"v0.178.0", "v0.177.0", false},
		{"v1.0.0-beta.1", "v1.0.0", true},
		{"v1.0.0", "v1.0.0-beta.1", false},
		{"", "v0.177.0", false},
		{"dev", "v0.177.0", false},
	}
	for _, tc := range cases {
		if got := IsUpdateAvailable(tc.installed, tc.recommended); got != tc.wantUpdate {
			t.Errorf("IsUpdateAvailable(%q, %q) = %v, want %v", tc.installed, tc.recommended, got, tc.wantUpdate)
		}
	}
}

func TestSanitizeAuthLabelRejectsSecretsAndEmails(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"ChatGPT", "ChatGPT"},
		{"chatgpt", "ChatGPT"},
		{"claude.ai", "Claude"},
		{"account", "Claude"},
		{"api_key", "API key"},
		{"anthropic-api-key", "API key"},
		{"gateway", "Gateway"},
		{"external", "External"},
		{"alice@example.com", ""},
		{"sk-ant-api03-secret-token-value", ""},
		{"Bearer eyJhbGciOiJIUzI1NiJ9.payload.sig", ""},
	}
	for _, tc := range cases {
		if got := SanitizeAuthLabel(tc.in); got != tc.want {
			t.Errorf("SanitizeAuthLabel(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestIsAuthFailureError(t *testing.T) {
	positive := []string{
		"401 Unauthorized: token expired",
		"HTTP 401: invalid credentials",
		"status code: 401 authentication_error",
		"Error: invalid_api_key provided",
		"Codex CLI: not logged in. Run codex login.",
		"OAuth token has expired, please sign in again",
		"API returned unauthenticated",
		"session expired — please re-authenticate",
	}
	for _, msg := range positive {
		if !IsAuthFailureError(msg) {
			t.Errorf("expected IsAuthFailureError(%q) == true", msg)
		}
	}

	negative := []string{
		"",
		"exit status 1",
		"syntax error at line 401",
		"HTTP 429 Too Many Requests: rate limit exceeded",
		"connection refused",
		"context deadline exceeded",
		"file not found: 401.txt",
	}
	for _, msg := range negative {
		if IsAuthFailureError(msg) {
			t.Errorf("expected IsAuthFailureError(%q) == false", msg)
		}
	}
}
