package acp

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/platform"
	"github.com/XGrin/Shoal/internal/protocol"
)

func resolveClaudeCLI() string {
	return harness.ResolveExecutable("", "CLAUDE_EXECUTABLE", "claude", harness.CommonBinPaths("claude"))
}

// probeClaudeAuth runs `claude auth status --json` (mirroring claude-agent-acp's
// 5s probe) and extracts only non-sensitive auth state and method label.
func probeClaudeAuth(ctx context.Context, claudeBin string) harness.AuthProbeResult {
	if strings.TrimSpace(claudeBin) == "" {
		return harness.AuthProbeResult{State: protocol.AuthUnknown}
	}
	cmd := exec.CommandContext(ctx, claudeBin, "auth", "status", "--json")
	cmd.Env = platform.SanitizedEnv(nil, nil)
	out, _ := cmd.Output()
	if ctx.Err() != nil {
		return harness.AuthProbeResult{State: protocol.AuthUnknown}
	}
	return parseClaudeAuthJSON(out)
}

// parseClaudeAuthJSON parses both `claude auth status --json` output and live
// ACP `_auth/status_update` / `auth/status_update` notification payloads.
func parseClaudeAuthJSON(raw []byte) harness.AuthProbeResult {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return harness.AuthProbeResult{State: protocol.AuthUnknown}
	}
	var payload struct {
		LoggedIn      *bool  `json:"loggedIn"`
		Authenticated *bool  `json:"authenticated"`
		AuthMethod    string `json:"authMethod"`
		AuthMethodSnk string `json:"auth_method"`
		Method        string `json:"method"`
		Status        string `json:"status"`
		State         string `json:"state"`
		APIProvider   string `json:"apiProvider"`
		APIProviderSn string `json:"api_provider"`
	}
	if err := json.Unmarshal([]byte(trimmed), &payload); err != nil {
		return harness.AuthProbeResult{State: protocol.AuthUnknown}
	}

	method := firstNonEmpty(payload.AuthMethod, payload.AuthMethodSnk, payload.Method)
	status := firstNonEmpty(payload.Status, payload.State)
	apiProv := firstNonEmpty(payload.APIProvider, payload.APIProviderSn)

	lowStatus := strings.ToLower(status)
	lowMethod := strings.ToLower(method)

	// Explicit negative signals first.
	if (payload.LoggedIn != nil && !*payload.LoggedIn) ||
		(payload.Authenticated != nil && !*payload.Authenticated) ||
		lowMethod == "none" ||
		lowStatus == "none" || lowStatus == "unauthenticated" || lowStatus == "logged_out" {
		return harness.AuthProbeResult{State: protocol.AuthUnauthenticated}
	}
	if lowStatus == "expired" {
		return harness.AuthProbeResult{State: protocol.AuthExpired}
	}

	// Explicit positive signals.
	isAuthed := (payload.LoggedIn != nil && *payload.LoggedIn) ||
		(payload.Authenticated != nil && *payload.Authenticated) ||
		lowStatus == "authenticated" || lowStatus == "account" || lowStatus == "api_key" ||
		lowStatus == "gateway" || lowStatus == "external" ||
		(lowMethod != "" && lowMethod != "unknown")
	if !isAuthed {
		return harness.AuthProbeResult{State: protocol.AuthUnknown}
	}

	label := claudeAuthLabel(method, status, apiProv)
	return harness.AuthProbeResult{
		State: protocol.AuthAuthenticated,
		Label: label,
	}
}

func claudeAuthLabel(method, status, apiProv string) string {
	for _, candidate := range []string{method, apiProv, status} {
		low := strings.ToLower(strings.TrimSpace(candidate))
		if low == "" {
			continue
		}
		if low == "firstparty" || low == "first_party" {
			return "Claude"
		}
		if lbl := protocol.SanitizeAuthLabel(candidate); lbl != "" {
			return lbl
		}
	}
	return "Claude"
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}
