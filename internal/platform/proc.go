package platform

import (
	"os"
	"strings"
)

// inheritedSessionMarkers mirror nested agent runtime variables that must not leak
// into child agent subprocesses (matching Zeron's owned-process hygiene).
var inheritedSessionMarkers = map[string]struct{}{
	"CLAUDECODE":                   {},
	"CLAUDE_CODE_SESSION_ID":       {},
	"CLAUDE_CODE_CHILD_SESSION":    {},
	"CLAUDE_CODE_SESSION_ATTENDED": {},
	"CLAUDE_CODE_MESSAGING_SOCKET": {},
	"CLAUDE_CODE_MESSAGING_TOKEN":  {},
	"CLAUDE_CODE_EXECPATH":         {},
	"CLAUDE_CODE_SSE_PORT":         {},
	"CLAUDE_PID":                   {},
	"CLAUDE_EFFORT":                {},
	"CLAUDE_AGENT_SDK_VERSION":     {},
}

// SanitizedEnv builds a child subprocess environment from base (defaulting to os.Environ()),
// removing nested agent session markers and SHOAL_* secrets while preserving provider auth
// variables (e.g. ANTHROPIC_API_KEY, CODEX_HOME, CLAUDE_CONFIG_DIR) and extra overrides.
func SanitizedEnv(base []string, extra []string) []string {
	if base == nil {
		base = os.Environ()
	}
	out := make([]string, 0, len(base)+len(extra)+1)
	for _, kv := range base {
		key, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(key)
		if _, strip := inheritedSessionMarkers[upper]; strip {
			continue
		}
		if strings.HasPrefix(upper, "SHOAL_") {
			continue
		}
		if upper == "CLAUDE_CODE_ENTRYPOINT" {
			continue
		}
		out = append(out, kv)
	}
	out = append(out, "CLAUDE_CODE_ENTRYPOINT=shoal")
	out = append(out, extra...)
	return out
}
