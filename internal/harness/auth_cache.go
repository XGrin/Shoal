package harness

import (
	"context"
	"os"
	"sync"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

// AuthProbeResult holds the non-sensitive authentication status discovered for a provider CLI.
type AuthProbeResult struct {
	State protocol.AuthState
	Label string
}

// AuthStatusCache caches provider auth probes per adapter with bounded TTL and
// lock-free subprocess execution, plus optional live override (for ACP push
// updates or explicit 401 turn failures).
type AuthStatusCache struct {
	mu          sync.Mutex
	probing     chan struct{}
	bin         string
	modTime     time.Time
	expires     time.Time
	result      AuthProbeResult
	hasOverride bool
	override    AuthProbeResult
}

// Invalidate clears both cached probe results and any live auth override so the
// next Load runs a fresh probe.
func (c *AuthStatusCache) Invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.probing = nil
	c.result = AuthProbeResult{}
	c.expires = time.Time{}
	c.hasOverride = false
	c.override = AuthProbeResult{}
}

// SetOverride records an authoritative live status update (such as ACP
// _auth/status_update or an explicit 401 turn failure). Passing AuthUnknown
// clears the override.
func (c *AuthStatusCache) SetOverride(state protocol.AuthState, label string) {
	norm := state.Normalized()
	cleanLabel := protocol.SanitizeAuthLabel(label)
	c.mu.Lock()
	defer c.mu.Unlock()
	if norm == protocol.AuthUnknown {
		c.hasOverride = false
		c.override = AuthProbeResult{}
		return
	}
	c.hasOverride = true
	c.override = AuthProbeResult{State: norm, Label: cleanLabel}
}

// ClearExpiredOverride clears a live AuthExpired override (e.g. after a turn
// completes successfully) without discarding the cached probe.
func (c *AuthStatusCache) ClearExpiredOverride() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.hasOverride && c.override.State == protocol.AuthExpired {
		c.hasOverride = false
		c.override = AuthProbeResult{}
	}
}

// Override returns the active live auth override, if any.
func (c *AuthStatusCache) Override() (AuthProbeResult, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.hasOverride {
		return AuthProbeResult{}, false
	}
	return c.override, true
}

// Load returns the cached or freshly probed auth status for bin. Probe failures
// or timeouts always degrade to protocol.AuthUnknown so Shoal never blocks users
// on uncertain CLI behavior.
func (c *AuthStatusCache) Load(bin string, probe func(context.Context, string) AuthProbeResult) AuthProbeResult {
	for retried := false; ; {
		var modTime time.Time
		if st, err := os.Stat(bin); err == nil {
			modTime = st.ModTime()
		}
		c.mu.Lock()
		if c.hasOverride {
			out := c.override
			c.mu.Unlock()
			return out
		}
		if c.bin == bin && c.modTime.Equal(modTime) && time.Now().Before(c.expires) {
			out := c.result
			c.mu.Unlock()
			return out
		}
		if done := c.probing; done != nil {
			c.mu.Unlock()
			<-done
			continue
		}
		done := make(chan struct{})
		c.probing = done
		c.mu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		res := probe(ctx, bin)
		cancel()
		res.State = res.State.Normalized()
		res.Label = protocol.SanitizeAuthLabel(res.Label)

		c.mu.Lock()
		if c.probing != done {
			close(done)
			c.mu.Unlock()
			if !retried {
				retried = true
				continue
			}
			return AuthProbeResult{State: protocol.AuthUnknown}
		}
		c.probing = nil
		ttl := time.Minute
		if res.State == protocol.AuthUnknown {
			ttl = 15 * time.Second
		}
		c.bin, c.modTime, c.expires = bin, modTime, time.Now().Add(ttl)
		c.result = res
		out := res
		if c.hasOverride {
			out = c.override
		}
		close(done)
		c.mu.Unlock()
		return out
	}
}
