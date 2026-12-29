package protocol

import (
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// FeatureCompaction advertises durable context compaction timeline items and live
	// compacting status across Codex, Claude ACP, and Pi.
	FeatureCompaction = "session.compaction"

	// FeatureModelRetry advertises transient model wait/retry status broadcasts
	// (attempt counts, backoff countdown, and sanitized error summary).
	FeatureModelRetry = "turn.retry"

	// FeatureGitEvents advertises durable structured Git milestone items
	// (commit, push, switch, pr_create) verified against the workspace checkout.
	FeatureGitEvents = "session.git_events"
)

// Additional structured timeline item kinds for conversation milestones.
const (
	ItemCompaction ItemKind = "compaction"
	ItemGitEvent   ItemKind = "git_event"
)

// Additional session events for compaction, transient model retries, and Git milestones.
const (
	EventCompactionUpdated EventKind = "compaction.updated"
	EventModelRetryUpdated EventKind = "turn.retry"
	EventGitEventRecorded  EventKind = "git.event"
)

// CompactionStatus describes the lifecycle of a context compaction milestone.
type CompactionStatus string

const (
	CompactionRunning   CompactionStatus = "running"
	CompactionCompleted CompactionStatus = "completed"
	CompactionFailed    CompactionStatus = "failed"
	CompactionCancelled CompactionStatus = "cancelled"
)

// CompactionPayload is the structured payload persisted on ItemCompaction records.
type CompactionPayload struct {
	CompactionID string           `json:"compaction_id,omitempty"`
	Status       CompactionStatus `json:"status"`
	Reason       string           `json:"reason,omitempty"` // manual, threshold, overflow
	Summary      string           `json:"summary,omitempty"`
	TokensBefore *int64           `json:"tokens_before,omitempty"`
	TokensAfter  *int64           `json:"tokens_after,omitempty"`
	Error        string           `json:"error,omitempty"`
}

// Clone returns a deep copy of CompactionPayload.
func (c *CompactionPayload) Clone() *CompactionPayload {
	if c == nil {
		return nil
	}
	cp := *c
	if c.TokensBefore != nil {
		v := *c.TokensBefore
		cp.TokensBefore = &v
	}
	if c.TokensAfter != nil {
		v := *c.TokensAfter
		cp.TokensAfter = &v
	}
	return &cp
}

// ModelRetryStatus is transient runtime state broadcast while an active turn is
// waiting on upstream provider backoff/retries. It is never persisted to SQLite.
type ModelRetryStatus struct {
	SessionID   string    `json:"session_id"`
	TurnID      string    `json:"turn_id,omitempty"`
	Active      bool      `json:"active"`
	Attempt     int       `json:"attempt,omitempty"`
	MaxAttempts int       `json:"max_attempts,omitempty"`
	NextRetryAt time.Time `json:"next_retry_at,omitempty"`
	StartedAt   time.Time `json:"started_at,omitempty"`
	LastError   string    `json:"last_error,omitempty"`
	Revision    uint64    `json:"revision"`
}

// Clone returns a copy of ModelRetryStatus, or nil when s is nil.
func (s *ModelRetryStatus) Clone() *ModelRetryStatus {
	if s == nil {
		return nil
	}
	cp := *s
	return &cp
}

// GitEventAction identifies a verified Git milestone recorded in a conversation.
type GitEventAction string

const (
	GitEventCommit   GitEventAction = "commit"
	GitEventPush     GitEventAction = "push"
	GitEventSwitch   GitEventAction = "switch"
	GitEventPRCreate GitEventAction = "pr_create"
)

// GitEventPayload is the structured payload persisted on ItemGitEvent records.
type GitEventPayload struct {
	Action        GitEventAction `json:"action"`
	CommitSHA     string         `json:"commit_sha,omitempty"`
	ShortSHA      string         `json:"short_sha,omitempty"`
	CommitMessage string         `json:"commit_message,omitempty"`
	Branch        string         `json:"branch,omitempty"`
	CreatedBranch bool           `json:"created_branch,omitempty"`
	Remote        string         `json:"remote,omitempty"`
	PushCount     *int           `json:"push_count,omitempty"`
	PRNumber      int            `json:"pr_number,omitempty"`
	PRTitle       string         `json:"pr_title,omitempty"`
	PRURL         string         `json:"pr_url,omitempty"`
	ToolCallID    string         `json:"tool_call_id,omitempty"`
}

// Clone returns a deep copy of GitEventPayload.
func (g *GitEventPayload) Clone() *GitEventPayload {
	if g == nil {
		return nil
	}
	cp := *g
	if g.PushCount != nil {
		v := *g.PushCount
		cp.PushCount = &v
	}
	return &cp
}

const maxRetryErrorRunes = 1024

var (
	authHeaderSecretRe = regexp.MustCompile(`(?i)\b(authorization\s*[:=]\s*(?:bearer|basic|token)\s+)([^\s,;'"}\]]+)`)
	bearerSecretRe     = regexp.MustCompile(`(?i)\b(bearer\s+)([A-Za-z0-9._~+/=-]{8,})`)
	kvSecretRe         = regexp.MustCompile(`(?i)\b((?:api[_-]?key|access[_-]?token|refresh[_-]?token|auth[_-]?token|secret[_-]?key|x-api-key|token)\s*[:=]\s*["']?)([^\s,;'"}\]]{6,})`)
	prefixedTokenRe    = regexp.MustCompile(`\b(?:sk-(?:ant-|proj-|live-|test-)?[A-Za-z0-9_-]{12,}|gh[pousr]_[A-Za-z0-9_]{16,}|github_pat_[A-Za-z0-9_]{16,}|xox[baprs]-[A-Za-z0-9-]{12,}|AIza[0-9A-Za-z_-]{20,})\b`)
)

// SanitizeRetryError removes credentials and tokens from provider error messages
// and caps length so transient retry notices are safe to broadcast and display.
func SanitizeRetryError(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = authHeaderSecretRe.ReplaceAllString(s, `${1}[REDACTED]`)
	s = bearerSecretRe.ReplaceAllString(s, `${1}[REDACTED]`)
	s = kvSecretRe.ReplaceAllString(s, `${1}[REDACTED]`)
	s = prefixedTokenRe.ReplaceAllString(s, `[REDACTED]`)
	if utf8.RuneCountInString(s) > maxRetryErrorRunes {
		runes := []rune(s)
		s = string(runes[:maxRetryErrorRunes]) + "…"
	}
	return strings.TrimSpace(s)
}
