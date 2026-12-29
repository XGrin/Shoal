package codex

import (
	"context"
	"os/exec"
	"strings"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/platform"
	"github.com/XGrin/Shoal/internal/protocol"
)

// probeCodexAuth runs `codex login status` with a bounded timeout and parses its
// output without ever capturing credentials, emails, or tokens. Ambiguous output,
// unsupported subcommands, or timeouts degrade to protocol.AuthUnknown.
func probeCodexAuth(ctx context.Context, bin string) harness.AuthProbeResult {
	if strings.TrimSpace(bin) == "" {
		return harness.AuthProbeResult{State: protocol.AuthUnknown}
	}
	cmd := exec.CommandContext(ctx, bin, "login", "status")
	cmd.Env = platform.SanitizedEnv(nil, nil)
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return harness.AuthProbeResult{State: protocol.AuthUnknown}
	}
	return parseCodexLoginStatus(string(out), err == nil)
}

func parseCodexLoginStatus(raw string, exitOK bool) harness.AuthProbeResult {
	low := strings.ToLower(strings.TrimSpace(raw))
	if low == "" {
		return harness.AuthProbeResult{State: protocol.AuthUnknown}
	}
	// Old or non-standard CLI rejecting the subcommand must degrade to unknown.
	for _, unsupported := range []string{
		"unrecognized subcommand",
		"unknown command",
		"unknown subcommand",
		"unexpected argument",
		"invalid choice",
		"usage:",
	} {
		if strings.Contains(low, unsupported) {
			return harness.AuthProbeResult{State: protocol.AuthUnknown}
		}
	}
	// Explicit unauthenticated signals (checked before "logged in" because "not logged in" contains "logged in").
	for _, unauth := range []string{
		"not logged in",
		"logged out",
		"unauthenticated",
		"no credentials",
		"login required",
		"not authenticated",
	} {
		if strings.Contains(low, unauth) {
			return harness.AuthProbeResult{State: protocol.AuthUnauthenticated}
		}
	}
	if strings.Contains(low, "logged in") {
		label := ""
		switch {
		case strings.Contains(low, "chatgpt"):
			label = "ChatGPT"
		case strings.Contains(low, "api key") || strings.Contains(low, "api_key") || strings.Contains(low, "apikey"):
			label = "API key"
		case strings.Contains(low, "oauth"):
			label = "OAuth"
		}
		return harness.AuthProbeResult{
			State: protocol.AuthAuthenticated,
			Label: protocol.SanitizeAuthLabel(label),
		}
	}
	if !exitOK && (strings.Contains(low, "unauthorized") || strings.Contains(low, "401")) {
		return harness.AuthProbeResult{State: protocol.AuthUnauthenticated}
	}
	return harness.AuthProbeResult{State: protocol.AuthUnknown}
}
