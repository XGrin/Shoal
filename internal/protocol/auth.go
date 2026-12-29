package protocol

import (
	"regexp"
	"strconv"
	"strings"
)

// FeatureProviderAuth advertises that provider capabilities include structured
// authentication state, non-sensitive auth labels, login commands, and update
// hints, and that Engine refreshes provider auth state on live updates or 401s.
const FeatureProviderAuth = "provider.auth"

// AuthState describes whether a provider CLI is authenticated/configured on its host.
// Unknown (or empty from older Engines) must never block the user from starting a turn.
type AuthState string

const (
	AuthUnknown         AuthState = "unknown"
	AuthAuthenticated   AuthState = "authenticated"
	AuthUnauthenticated AuthState = "unauthenticated"
	AuthUnconfigured    AuthState = "unconfigured"
	AuthExpired         AuthState = "expired"
)

// Normalized treats empty or unrecognized states as AuthUnknown so older Engines
// remain non-blocking.
func (s AuthState) Normalized() AuthState {
	switch s {
	case AuthAuthenticated, AuthUnauthenticated, AuthUnconfigured, AuthExpired, AuthUnknown:
		return s
	default:
		return AuthUnknown
	}
}

// NeedsAuth reports whether the provider is explicitly known to need login or
// provider configuration before it can handle prompts.
func (s AuthState) NeedsAuth() bool {
	switch s {
	case AuthUnauthenticated, AuthUnconfigured, AuthExpired:
		return true
	default:
		return false
	}
}

// ProviderSpec holds canonical recommended install metadata and non-sensitive
// CLI login/logout hints shared across Engine, Harness, and UI.
type ProviderSpec struct {
	RecommendedVersion string
	NPMPackages        []string
	InstallCommand     string
	LoginCommand       string
	LogoutCommand      string
	DeviceLoginCommand string
}

// ProviderDefaults returns canonical version, installer, and CLI auth commands
// for a supported Shoal provider.
func ProviderDefaults(p Provider) ProviderSpec {
	switch p {
	case ProviderCodex:
		return ProviderSpec{
			RecommendedVersion: "v0.177.0",
			NPMPackages:        []string{"@openai/codex@0.177.0"},
			InstallCommand:     "npm install -g @openai/codex@0.177.0",
			LoginCommand:       "codex login",
			LogoutCommand:      "codex logout",
			DeviceLoginCommand: "codex login --device-auth",
		}
	case ProviderClaude:
		return ProviderSpec{
			RecommendedVersion: "v0.116.0",
			NPMPackages:        []string{"@anthropic-ai/claude-code@2.1.337", "@agentclientprotocol/claude-agent-acp@0.116.0"},
			InstallCommand:     "npm install -g @anthropic-ai/claude-code@2.1.337 @agentclientprotocol/claude-agent-acp@0.116.0",
			LoginCommand:       "claude auth login",
			LogoutCommand:      "claude auth logout",
		}
	case ProviderPi:
		return ProviderSpec{
			RecommendedVersion: "v1.9.1",
			NPMPackages:        []string{"@earendil-works/pi-coding-agent@1.9.1"},
			InstallCommand:     "npm install -g @earendil-works/pi-coding-agent@1.9.1",
			LoginCommand:       "pi /login",
		}
	default:
		return ProviderSpec{}
	}
}

var semverPartsRe = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?$`)

// CompareSemver compares two semantic versions (e.g. "v0.42.0" and "v0.45.0").
// Returns (-1, true) when a < b, (0, true) when equal, (1, true) when a > b,
// or (0, false) if either string is not a valid semver.
func CompareSemver(a, b string) (int, bool) {
	ma := semverPartsRe.FindStringSubmatch(strings.TrimSpace(a))
	mb := semverPartsRe.FindStringSubmatch(strings.TrimSpace(b))
	if ma == nil || mb == nil {
		return 0, false
	}
	for i := 1; i <= 3; i++ {
		va, errA := strconv.Atoi(ma[i])
		vb, errB := strconv.Atoi(mb[i])
		if errA != nil || errB != nil {
			return 0, false
		}
		if va < vb {
			return -1, true
		}
		if va > vb {
			return 1, true
		}
	}
	// Pre-release has lower precedence than the corresponding release.
	preA, preB := ma[4], mb[4]
	switch {
	case preA == "" && preB == "":
		return 0, true
	case preA == "":
		return 1, true
	case preB == "":
		return -1, true
	case preA < preB:
		return -1, true
	case preA > preB:
		return 1, true
	default:
		return 0, true
	}
}

// IsUpdateAvailable reports whether installed is a valid semver strictly older
// than recommended.
func IsUpdateAvailable(installed, recommended string) bool {
	cmp, ok := CompareSemver(installed, recommended)
	return ok && cmp < 0
}

// SanitizeAuthLabel normalizes a raw auth method string into a short,
// non-sensitive display label (never returning emails, tokens, or raw keys).
func SanitizeAuthLabel(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" || strings.Contains(s, "@") || len(s) > 64 {
		return ""
	}
	switch {
	case strings.Contains(s, "chatgpt"):
		return "ChatGPT"
	case s == "claude" || s == "claude.ai" || s == "claudeai" || s == "account":
		return "Claude"
	case strings.Contains(s, "api_key") || strings.Contains(s, "api-key") || strings.Contains(s, "apikey") || strings.Contains(s, "api key"):
		return "API key"
	case strings.Contains(s, "bedrock"):
		return "Bedrock"
	case strings.Contains(s, "vertex"):
		return "Vertex"
	case strings.Contains(s, "foundry"):
		return "Foundry"
	case strings.Contains(s, "gateway"):
		return "Gateway"
	case strings.Contains(s, "external"):
		return "External"
	case strings.Contains(s, "oauth"):
		return "OAuth"
	default:
		return ""
	}
}

var http401Re = regexp.MustCompile(`(?i)\b(?:http(?:/[0-9.]+)?\s+)?401\b|\bstatus(?:\s+code)?[:=\s]+401\b`)

// IsAuthFailureError reports whether a turn error message indicates an explicit
// authentication or expired-credential failure (401 / unauthorized / not logged in).
func IsAuthFailureError(msg string) bool {
	s := strings.TrimSpace(msg)
	if s == "" {
		return false
	}
	low := strings.ToLower(s)
	if http401Re.MatchString(low) && (strings.Contains(low, "unauth") ||
		strings.Contains(low, "auth") ||
		strings.Contains(low, "token") ||
		strings.Contains(low, "login") ||
		strings.Contains(low, "key") ||
		strings.Contains(low, "credential") ||
		strings.Contains(low, "expired") ||
		strings.Contains(low, "http") ||
		strings.Contains(low, "status")) {
		return true
	}
	for _, needle := range []string{
		"401 unauthorized",
		"authentication_error",
		"authentication failed",
		"authentication required",
		"invalid_api_key",
		"invalid api key",
		"invalid x-api-key",
		"not logged in",
		"login required",
		"please log in",
		"please sign in",
		"re-authenticate",
		"reauthenticate",
		"token expired",
		"oauth token has expired",
		"session expired",
		"credentials expired",
		"credentials have expired",
		"expired token",
		"invalid_grant",
		"unauthenticated",
		"unauthorized:",
	} {
		if strings.Contains(low, needle) {
			return true
		}
	}
	return false
}
