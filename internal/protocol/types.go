package protocol

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	JSONRPCVersion = "2.0"
	ProtocolMajor  = 2
	ProtocolMinor  = 0
	EventSchemaV1  = 1
)

// RPC method names (Shoal wire contract, strictly separate from provider protocols).
const (
	MethodSystemHello               = "system.hello"
	MethodSystemShutdown            = "system.shutdown"
	MethodRemoteAccessStatus        = "system.remote.status"
	MethodRemoteAccessSet           = "system.remote.set"
	MethodWorktreeCleanupGet        = "system.worktree_cleanup.get"
	MethodWorktreeCleanupSet        = "system.worktree_cleanup.set"
	MethodWorktreeCleanupRun        = "system.worktree_cleanup.run"
	MethodAuthTokenCreate           = "auth.token.create"
	MethodAuthTokenList             = "auth.token.list"
	MethodAuthTokenRevoke           = "auth.token.revoke"
	MethodAuthCredentialTerminalSet = "auth.credential.terminal.set"
	MethodWorkspaceList             = "workspace.list"
	MethodComposerComplete          = "composer.complete"
	MethodAttachmentRead            = "attachment.read"
	MethodWorkspaceWorktrees        = "workspace.worktrees"
	MethodWorkspaceAdd              = "workspace.add"
	MethodWorkspaceUpdate           = "workspace.update"
	MethodWorkspaceRemove           = "workspace.remove"
	MethodProviderList              = "provider.list"
	MethodProviderConfigure         = "provider.configure"
	MethodProviderInstall           = "provider.install"
	MethodSessionList               = "session.list"
	MethodSessionGet                = "session.get"
	MethodSessionCreate             = "session.create"
	MethodSessionDelegate           = "session.delegate"
	MethodSessionUpdate             = "session.update"
	MethodSessionRegenerateTitle    = "session.regenerate_title"
	MethodSessionDelete             = "session.delete"
	MethodTurnStart                 = "turn.start"
	MethodTurnSteer                 = "turn.steer"
	MethodTurnCancel                = "turn.cancel"
	MethodTurnDismissInterrupted    = "turn.dismiss_interrupted"
	MethodApprovalRespond           = "approval.respond"
	MethodSessionSubscribe          = "session.subscribe"
	MethodSessionUnsubscribe        = "session.unsubscribe"

	// Server-to-client notification carrying a persisted session event.
	MethodSessionEvent = "session.event"
)

// Standard JSON-RPC 2.0 + Shoal stable application error codes.
const (
	ErrCodeParseError          = -32700
	ErrCodeInvalidRequest      = -32600
	ErrCodeMethodNotFound      = -32601
	ErrCodeInvalidParams       = -32602
	ErrCodeInternal            = -32603
	ErrCodeUnauthorized        = -32001
	ErrCodeVersionMismatch     = -32002
	ErrCodeNotFound            = -32003
	ErrCodeSessionBusy         = -32004
	ErrCodeIdempotencyConflict = -32005
	ErrCodeCursorExpired       = -32006
	ErrCodeApprovalConflict    = -32007
	ErrCodeProviderUnavailable = -32008
	// ErrCodeSessionChanged: the session tree is not as the caller read it when it
	// confirmed; nothing was changed, and the confirmation has to be made anew.
	ErrCodeSessionChanged = -32013
	// ErrCodeWorktreeNotInTree: the worktree a delete named is not one of the session
	// tree's, as the Engine sees it; nothing was changed.
	ErrCodeWorktreeNotInTree = -32014
	// ErrCodeSteerUnavailable: the session still has an active turn, but it cannot
	// accept a mid-turn steer right now (for example, while the provider subprocess
	// is still initializing or the turn is already cancelling). Callers can fall
	// back to cancel-and-resend instead of calling turn.start immediately.
	ErrCodeSteerUnavailable = -32015
	// ErrCodeFileConflict: workspace.repository write found the file on disk changed
	// since the caller last read or saved it; nothing was written.
	ErrCodeFileConflict = -32016
	// ErrCodeRequestSuperseded: the request was canceled on the server because a
	// newer request of the same kind on the connection superseded it.
	ErrCodeRequestSuperseded = -32017
	// ErrCodeProviderAuth: the selected provider is not signed in or its login expired.
	ErrCodeProviderAuth = -32018
	// ErrCodeEmptyConversation: the session has no messages available to summarize.
	ErrCodeEmptyConversation = -32019
	// ErrCodeTitleRegenerateFailed: the isolated AI turn could not produce a valid title.
	ErrCodeTitleRegenerateFailed = -32020
	// ErrCodeTimeout: the engine operation timed out before completing.
	ErrCodeTimeout = -32021
)

// RPCMessage is a JSON-RPC 2.0 envelope (request, response, or notification).
type RPCMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// RPCError carries a stable machine error code and safe human-readable summary.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// Provider identifies an Agent adapter registered on an Engine.
type Provider string

const (
	ProviderCodex  Provider = "codex"
	ProviderClaude Provider = "claude"
	ProviderPi     Provider = "pi"
	ProviderACP    Provider = "acp"
)

// PermissionMode controls how the Engine and provider gate host actions.
type PermissionMode string

const (
	PermAsk            PermissionMode = "ask"
	PermWorkspaceWrite PermissionMode = "workspace-write"
	PermAuto           PermissionMode = "auto"
	PermReadOnly       PermissionMode = "read-only"
	PermFullAccess     PermissionMode = "full-access"
)

func (m PermissionMode) Valid() bool {
	switch m {
	case PermAsk, PermWorkspaceWrite, PermAuto, PermReadOnly, PermFullAccess:
		return true
	default:
		return false
	}
}

// Rank returns the monotonic privilege order of a permission mode (matching T3 Code).
func (m PermissionMode) Rank() int {
	switch m {
	case PermReadOnly:
		return -1
	case PermAsk:
		return 0
	case PermWorkspaceWrite:
		return 1
	case PermAuto:
		return 2
	case PermFullAccess:
		return 3
	default:
		return -100
	}
}

// AllowsChild bounds explicit requests by the current parent session.
func (m PermissionMode) AllowsChild(child PermissionMode) bool {
	if !m.Valid() || !child.Valid() {
		return false
	}
	return child.Rank() <= m.Rank()
}

func lowestPermissionMode(supported []PermissionMode) PermissionMode {
	var lowest PermissionMode
	lowestRank := 1000
	for _, candidate := range supported {
		if !candidate.Valid() {
			continue
		}
		if r := candidate.Rank(); r < lowestRank {
			lowest = candidate
			lowestRank = r
		}
	}
	if lowest != "" {
		return lowest
	}
	return PermAsk
}

// DowngradePermissionMode resolves mode against a provider's supported modes without ever
// escalating privileges. Returns ("", false) if no supported mode has Rank() <= mode.Rank().
func DowngradePermissionMode(mode PermissionMode, supported []PermissionMode) (PermissionMode, bool) {
	if !mode.Valid() {
		return "", false
	}

	if slices.Contains(supported, mode) {
		return mode, true
	}
	var best PermissionMode
	bestRank := -1000
	for _, candidate := range supported {
		if !candidate.Valid() {
			continue
		}
		r := candidate.Rank()
		if r <= mode.Rank() && r > bestRank {
			best = candidate
			bestRank = r
		}
	}
	if best != "" {
		return best, true
	}
	return "", false
}

// NormalizePermissionMode resolves mode against a provider's supported modes, preferring
// the highest-ranked supported mode <= mode.Rank(), and falling back to the lowest-ranked
// supported mode if mode is empty/invalid or narrower than all supported modes.
func NormalizePermissionMode(mode PermissionMode, supported []PermissionMode) PermissionMode {
	if len(supported) == 0 {
		if mode.Valid() {
			return mode
		}
		return PermAsk
	}
	if next, ok := DowngradePermissionMode(mode, supported); ok {
		return next
	}
	return lowestPermissionMode(supported)
}

// SessionStatus represents the durable session lifecycle state.
type SessionStatus string

const (
	SessionReady       SessionStatus = "ready"
	SessionArchived    SessionStatus = "archived"
	SessionUnavailable SessionStatus = "unavailable"
)

// TurnState represents the explicit turn state machine.
type TurnState string

const (
	TurnAccepted     TurnState = "accepted"
	TurnRunning      TurnState = "running"
	TurnAwaitingUser TurnState = "awaiting_user"
	TurnCompleted    TurnState = "completed"
	TurnFailed       TurnState = "failed"
	TurnCancelled    TurnState = "cancelled"
	TurnInterrupted  TurnState = "interrupted"
)

// IsTerminal reports whether a turn state cannot transition further.
func (s TurnState) IsTerminal() bool {
	switch s {
	case TurnCompleted, TurnFailed, TurnCancelled, TurnInterrupted:
		return true
	default:
		return false
	}
}

// ApprovalStatus tracks the lifecycle of a pending user permission gate.
type ApprovalStatus string

const (
	ApprovalPending  ApprovalStatus = "pending"
	ApprovalApproved ApprovalStatus = "approved"
	ApprovalDenied   ApprovalStatus = "denied"
	ApprovalExpired  ApprovalStatus = "expired"
)

// ItemKind identifies structured transcript items persisted in SQLite.
type ItemKind string

const (
	ItemUserMessage      ItemKind = "user_message"
	ItemAssistantMessage ItemKind = "assistant_message"
	ItemThinking         ItemKind = "thinking"
	ItemToolCall         ItemKind = "tool_call"
	ItemApproval         ItemKind = "approval"
	ItemStatusNotice     ItemKind = "status_notice"
)

// EventKind identifies durable session journal events.
type EventKind string

const (
	EventContextUsage      EventKind = "context.usage"
	EventPlanUpdated       EventKind = "plan.updated"
	EventTurnAccepted      EventKind = "turn.accepted"
	EventTurnStarted       EventKind = "turn.started"
	EventTurnFinished      EventKind = "turn.finished"
	EventTurnFailed        EventKind = "turn.failed"
	EventTurnCancelled     EventKind = "turn.cancelled"
	EventTurnInterrupted   EventKind = "turn.interrupted"
	EventMessageCreated    EventKind = "message.created"
	EventMessageDelta      EventKind = "message.delta"
	EventMessageCompleted  EventKind = "message.completed"
	EventThinkingDelta     EventKind = "thinking.delta"
	EventThinkingCompleted EventKind = "thinking.completed"
	EventToolStarted       EventKind = "tool.started"
	EventToolUpdated       EventKind = "tool.updated"
	EventToolFinished      EventKind = "tool.finished"
	EventApprovalRequested EventKind = "approval.requested"
	EventApprovalResolved  EventKind = "approval.resolved"
	EventApprovalExpired   EventKind = "approval.expired"
	EventSessionUpdated    EventKind = "session.updated"
	EventSessionDeleted    EventKind = "session.deleted"
	EventWorkspaceUpdated  EventKind = "workspace.updated"
	EventWorkspaceRemoved  EventKind = "workspace.removed"
	EventProvidersUpdated  EventKind = "providers.updated"
)

// IsLifecycleEvent reports the journaled events the Engine also announces to every
// connection, so clients learn about turn state of conversations they never opened.
// Subscribers of the session receive the same events through their subscription.
func IsLifecycleEvent(kind EventKind) bool {
	switch kind {
	case EventHistoryChanged, EventTurnAccepted, EventTurnStarted, EventTurnFinished, EventTurnCancelled,
		EventTurnFailed, EventTurnInterrupted, EventQuestionRequested, EventQuestionResolved, EventQuestionExpired, EventApprovalRequested, EventApprovalResolved,
		EventApprovalExpired, EventCompactionUpdated:
		return true
	}
	return false
}

// ModelInfo describes a single model discovered dynamically from an Agent runtime.
type ModelInfo struct {
	ID                       string   `json:"id"`
	DisplayName              string   `json:"display_name,omitempty"`
	Provider                 string   `json:"provider,omitempty"`
	IsDefault                bool     `json:"is_default,omitempty"`
	SupportedReasoningEffort []string `json:"supported_reasoning_effort,omitempty"`
	DefaultReasoningEffort   string   `json:"default_reasoning_effort,omitempty"`
}

// Capabilities advertises what a provider adapter supports on this Engine.
type Capabilities struct {
	Provider           Provider         `json:"provider"`
	Available          bool             `json:"available"`
	Version            string           `json:"version,omitempty"`
	BinaryPath         string           `json:"binary_path,omitempty"`
	AuthState          AuthState        `json:"auth_state,omitempty"`
	AuthLabel          string           `json:"auth_label,omitempty"`
	LoginCommand       string           `json:"login_command,omitempty"`
	LogoutCommand      string           `json:"logout_command,omitempty"`
	DeviceLoginCommand string           `json:"device_login_command,omitempty"`
	RecommendedVersion string           `json:"recommended_version,omitempty"`
	UpdateAvailable    bool             `json:"update_available,omitempty"`
	Resume             bool             `json:"resume"`
	Cancel             bool             `json:"cancel"`
	UserQuestions      bool             `json:"user_questions"`
	SecretInput        bool             `json:"secret_input"`
	Approvals          bool             `json:"approvals"`
	PermissionModes    []PermissionMode `json:"permission_modes"`
	Streaming          bool             `json:"streaming"`
	Steering           bool             `json:"steering,omitempty"`
	ReasoningEffort    bool             `json:"reasoning_effort,omitempty"`
	ModelCatalog       ModelCatalog     `json:"model_catalog,omitempty"`
	Detail             string           `json:"detail,omitempty"`
}

// SupportsPermissionMode checks the adapter's explicit execution capabilities.
func (c Capabilities) SupportsPermissionMode(mode PermissionMode) bool {
	return mode.Valid() && slices.Contains(c.PermissionModes, mode)
}

// HelloParams is sent by clients on system.hello for protocol version negotiation.
type HelloParams struct {
	ProtocolMajor int    `json:"protocol_major"`
	ProtocolMinor int    `json:"protocol_minor"`
	ClientName    string `json:"client_name,omitempty"`
	ClientVersion string `json:"client_version,omitempty"`
}

// HelloResult identifies the Engine host, protocol version, and registered adapters.
type HelloResult struct {
	EngineID      string         `json:"engine_id"`
	Hostname      string         `json:"hostname"`
	OS            string         `json:"os"`
	Arch          string         `json:"arch"`
	PathSeparator string         `json:"path_separator"`
	ProtocolMajor int            `json:"protocol_major"`
	ProtocolMinor int            `json:"protocol_minor"`
	Providers     []Capabilities `json:"providers"`
	// Features names what this Engine can do beyond the protocol version, so a
	// client never asks an Engine for something it would silently ignore.
	Features []string `json:"features,omitempty"`
}

// FeatureSessionDeleteWorktree: session.delete takes worktree_path and worktree,
// and reports what became of the worktree. Without it the Engine handles a
// deleted session's worktrees by its cleanup settings alone.
const FeatureSessionDeleteWorktree = "session.delete_worktree"

// FeatureSessionRegenerateTitle: session.regenerate_title summarizes the
// conversation in a read-only, tool-free isolated turn (preferring a
// lightweight model and falling back to the session's own model) and updates
// the session title without overwriting concurrent manual renames.
const FeatureSessionRegenerateTitle = "session.regenerate_title"

// FeatureTurnSteer: turn.steer injects follow-up user input into an active turn
// without cancelling in-flight provider work, returning prompt_required if the
// turn ended before injection.
const FeatureTurnSteer = "turn.steer"

// FeatureRepositoryWrite: workspace.repository supports actions "write" (with
// optimistic expected_hash concurrency and force overwrite) and "stat", and
// reports file_hash / read_only / encoding on "read".
const FeatureRepositoryWrite = "repository.write"

// IsPlaceholderTitle reports whether a session title is still an unset default placeholder.
func IsPlaceholderTitle(title string) bool {
	t := strings.TrimSpace(title)
	return t == "" || strings.EqualFold(t, "New session") || t == "新会话"
}

// Workspace represents a host directory registered on an Engine.
type Workspace struct {
	ID                  string              `json:"id"`
	Name                string              `json:"name"`
	RootPath            string              `json:"root_path"`
	Branch              string              `json:"branch,omitempty"`
	Icon                string              `json:"icon,omitempty"`
	RepoMeta            string              `json:"repo_meta,omitempty"`
	PiTrust             ProjectTrust        `json:"pi_trust,omitempty"`
	DefaultWorktreeMode WorktreeDefaultMode `json:"default_worktree_mode,omitempty"`
	CreatedAt           time.Time           `json:"created_at"`
	UpdatedAt           time.Time           `json:"updated_at"`
}

// ProjectTrust is Shoal's decision on a project's Pi resources: the .pi
// settings, skills, prompt templates and MCP servers Pi only loads for a
// trusted folder. Undecided leaves the decision to Pi itself.
type ProjectTrust string

const (
	ProjectTrustUndecided ProjectTrust = ""
	ProjectTrustTrusted   ProjectTrust = "trusted"
	ProjectTrustDeclined  ProjectTrust = "declined"
)

func (t ProjectTrust) Valid() bool {
	return t == ProjectTrustUndecided || t == ProjectTrustTrusted || t == ProjectTrustDeclined
}

// MaxWorkspaceIconBytes bounds persisted workspace icon payloads (including
// downscaled 64x64 base64 PNG custom icons).
const (
	MaxWorkspaceIconBytes  = 64 * 1024
	MaxWorkspaceIconPNGDim = 256
	MaxWorkspaceIconEmojiB = 32
	MaxWorkspaceNameRunes  = 256
)

// ValidWorkspaceIcon reports whether icon uses one of the supported compact
// workspace icon encodings: empty (default), "color:<key>", "icon:<color>:<key>",
// "emoji:<color>:<grapheme>", or "data:image/png;base64,<png>".
func ValidWorkspaceIcon(icon string) bool {
	if icon == "" {
		return true
	}
	if len(icon) > MaxWorkspaceIconBytes || !utf8.ValidString(icon) {
		return false
	}
	switch {
	case strings.HasPrefix(icon, "color:"):
		key := strings.TrimPrefix(icon, "color:")
		return validIconToken(key)
	case strings.HasPrefix(icon, "icon:"):
		rest := strings.TrimPrefix(icon, "icon:")
		colorKey, name, ok := strings.Cut(rest, ":")
		return ok && validIconToken(colorKey) && validIconToken(name)
	case strings.HasPrefix(icon, "emoji:"):
		rest := strings.TrimPrefix(icon, "emoji:")
		colorKey, glyph, ok := strings.Cut(rest, ":")
		if !ok || !validIconToken(colorKey) {
			return false
		}
		if glyph == "" || strings.TrimSpace(glyph) != glyph || len(glyph) > MaxWorkspaceIconEmojiB {
			return false
		}
		for _, r := range glyph {
			if unicode.IsControl(r) {
				return false
			}
		}
		return true
	case strings.HasPrefix(icon, "data:image/png;base64,"):
		return DecodeWorkspaceIconPNG(icon) != nil
	default:
		return false
	}
}

// DecodeWorkspaceIconPNG verifies dimensions before decoding the complete PNG.
func DecodeWorkspaceIconPNG(icon string) image.Image {
	const prefix = "data:image/png;base64,"
	if len(icon) > MaxWorkspaceIconBytes || !strings.HasPrefix(icon, prefix) {
		return nil
	}
	raw, err := base64.StdEncoding.DecodeString(icon[len(prefix):])
	if err != nil {
		return nil
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > MaxWorkspaceIconPNGDim || cfg.Height > MaxWorkspaceIconPNGDim {
		return nil
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	return img
}

func validIconToken(s string) bool {
	if len(s) == 0 || len(s) > 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

type Worktree struct {
	Head           string   `json:"head,omitempty"`
	Repository     string   `json:"repository,omitempty"`
	Branches       []string `json:"branches,omitempty"`
	RemoteBranches []string `json:"remote_branches,omitempty"`
	Path           string   `json:"path"`
	Branch         string   `json:"branch,omitempty"`
}

// ContextUsage is the last reported occupancy, not cumulative billing usage.
// A nil token count is distinct from a reported empty context.
type ContextUsage struct {
	Tokens         *int64               `json:"tokens,omitempty"`
	Window         int64                `json:"contextWindow,omitempty"`
	LastCall       *TokenBreakdown      `json:"last_call,omitempty"`
	CacheTokens    *int64               `json:"cache_tokens,omitempty"`
	CacheTouchedAt *time.Time           `json:"cache_touched_at,omitempty"`
	Definitions    *DefinitionsEstimate `json:"definitions,omitempty"`
}

func (u ContextUsage) Valid() bool {
	return u.Window >= 0 && (u.Tokens != nil && *u.Tokens >= 0 || u.Tokens == nil && u.Window > 0)
}

// PlanStepStatus is the canonical lifecycle state of a single checklist step.
type PlanStepStatus string

const (
	PlanStepPending    PlanStepStatus = "pending"
	PlanStepInProgress PlanStepStatus = "in_progress"
	PlanStepCompleted  PlanStepStatus = "completed"
	PlanStepCancelled  PlanStepStatus = "cancelled"
)

// NormalizePlanStepStatus maps provider-specific step status strings to canonical values.
func NormalizePlanStepStatus(raw string) PlanStepStatus {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, "-", "_")
	s = strings.ReplaceAll(s, " ", "_")
	switch s {
	case "in_progress", "inprogress", "running", "active", "working", "started":
		return PlanStepInProgress
	case "completed", "complete", "done", "finished", "succeeded":
		return PlanStepCompleted
	case "cancelled", "canceled", "skipped", "aborted":
		return PlanStepCancelled
	default:
		return PlanStepPending
	}
}

// PlanStep is one ordered step in an agent's live task checklist.
type PlanStep struct {
	Step   string         `json:"step"`
	Status PlanStepStatus `json:"status"`
}

// Plan is the canonical cross-harness task checklist snapshot for a session.
type Plan struct {
	Explanation string     `json:"explanation,omitempty"`
	Steps       []PlanStep `json:"steps"`
}

// Clone returns a deep copy of the plan, or nil if p is nil or has no steps.
func (p *Plan) Clone() *Plan {
	if p == nil || len(p.Steps) == 0 {
		return nil
	}
	return &Plan{
		Explanation: p.Explanation,
		Steps:       slices.Clone(p.Steps),
	}
}

// Counts returns (completed, total) step counts.
func (p *Plan) Counts() (completed, total int) {
	if p == nil {
		return 0, 0
	}
	total = len(p.Steps)
	for _, st := range p.Steps {
		if st.Status == PlanStepCompleted {
			completed++
		}
	}
	return completed, total
}

// AllDone reports whether the plan has at least one step and every step is completed or cancelled.
func (p *Plan) AllDone() bool {
	if p == nil || len(p.Steps) == 0 {
		return false
	}
	for _, st := range p.Steps {
		if st.Status != PlanStepCompleted && st.Status != PlanStepCancelled {
			return false
		}
	}
	return true
}

// ActiveStep returns the first in_progress step, or the first pending step if none is active.
func (p *Plan) ActiveStep() (PlanStep, bool) {
	if p == nil || len(p.Steps) == 0 {
		return PlanStep{}, false
	}
	for _, st := range p.Steps {
		if st.Status == PlanStepInProgress {
			return st, true
		}
	}
	for _, st := range p.Steps {
		if st.Status == PlanStepPending {
			return st, true
		}
	}
	return p.Steps[len(p.Steps)-1], true
}

// Session represents a persisted conversation and its most recently selected provider,
// model, permission mode and reasoning effort (the level last picked for Model; an empty
// value means the model's default).
type Session struct {
	GitHub              []string          `json:"github,omitempty"`
	Usage               ContextUsage      `json:"context_usage,omitzero"`
	ID                  string            `json:"id"`
	WorkspaceID         string            `json:"workspace_id"`
	CWD                 string            `json:"cwd,omitempty"`
	Branch              string            `json:"branch,omitempty"`
	ParentSessionID     string            `json:"parent_session_id,omitempty"`
	SideParentSessionID string            `json:"side_parent_session_id,omitempty"`
	Provider            Provider          `json:"provider"`
	ProviderSessionID   string            `json:"provider_session_id,omitempty"`
	Model               string            `json:"model,omitempty"`
	PermissionMode      PermissionMode    `json:"permission_mode"`
	ReasoningEffort     string            `json:"reasoning_effort,omitempty"`
	Title               string            `json:"title"`
	Status              SessionStatus     `json:"status"`
	ActiveTurnID        string            `json:"active_turn_id,omitempty"`
	ActiveTurnState     TurnState         `json:"active_turn_state,omitempty"`
	WaitingForSubagents bool              `json:"waiting_for_subagents,omitempty"`
	Compacting          bool              `json:"compacting,omitempty"`
	ModelRetry          *ModelRetryStatus `json:"model_retry,omitempty"`
	WorktreeSetup       *WorktreeSetup    `json:"worktree_setup,omitempty"`
	HasMessages         bool              `json:"has_messages,omitempty"`
	LastSeq             int64             `json:"last_seq"`
	CreatedAt           time.Time         `json:"created_at"`
	UpdatedAt           time.Time         `json:"updated_at"`
}

// Turn records a single user-submitted execution lifecycle within a Session.
type Turn struct {
	ID          string     `json:"id"`
	SessionID   string     `json:"session_id"`
	Provider    Provider   `json:"provider,omitempty"`
	State       TurnState  `json:"state"`
	RequestID   string     `json:"request_id,omitempty"`
	Error       string     `json:"error,omitempty"`
	Usage       *TurnUsage `json:"usage,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
}

// Item is a structured timeline record stored in SQLite.
type Item struct {
	ID        string          `json:"id"`
	SessionID string          `json:"session_id"`
	TurnID    string          `json:"turn_id,omitempty"`
	Kind      ItemKind        `json:"kind"`
	Status    string          `json:"status"`
	Payload   json.RawMessage `json:"payload"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// MessagePayload is the structured payload for user_message, assistant_message, and thinking items.
type MessagePayload struct {
	Text       string `json:"text"`
	DurationMS int64  `json:"duration_ms,omitempty"`
	// Attachments names the files a user message carried, in order. They are data, not
	// text: nothing in Text is parsed to recover them.
	Attachments []string `json:"attachments,omitempty"`
}

// ToolPayload is the structured payload for tool_call items.
type ToolPayload struct {
	Undone     bool   `json:"undone,omitempty"`
	AddedLines *int   `json:"added_lines,omitempty"`
	ExitCode   *int   `json:"exit_code,omitempty"`
	ToolCallID string `json:"tool_call_id,omitempty"`
	Name       string `json:"name"`
	Category   string `json:"category,omitempty"`
	Title      string `json:"title,omitempty"`
	Summary    string `json:"summary,omitempty"`
	Command    string `json:"command,omitempty"`
	FilePath   string `json:"file_path,omitempty"`
	Output     string `json:"output,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
	Status     string `json:"status"`
}

// Approval represents an explicit user permission request persisted in SQLite.
type Approval struct {
	ApprovalOptions
	ApprovalAnswer
	EndReason           string         `json:"end_reason,omitempty"`
	Delivery            string         `json:"delivery,omitempty"`
	ID                  string         `json:"id"`
	SessionID           string         `json:"session_id"`
	TurnID              string         `json:"turn_id"`
	ProviderCorrelation string         `json:"provider_correlation,omitempty"`
	ToolName            string         `json:"tool_name,omitempty"`
	Command             string         `json:"command,omitempty"`
	Reason              string         `json:"reason,omitempty"`
	Risk                string         `json:"risk,omitempty"`
	Status              ApprovalStatus `json:"status"`
	CreatedAt           time.Time      `json:"created_at"`
	ResolvedAt          *time.Time     `json:"resolved_at,omitempty"`
}

// NoticePayload is the structured payload for status_notice items.
type NoticePayload struct {
	Provider         Provider `json:"provider,omitempty"`
	FromProvider     Provider `json:"from_provider,omitempty"`
	FromModel        string   `json:"from_model,omitempty"`
	ToProvider       Provider `json:"to_provider,omitempty"`
	ToModel          string   `json:"to_model,omitempty"`
	ChildApprovalID  string   `json:"child_approval_id,omitempty"`
	ChildCommand     string   `json:"child_command,omitempty"`
	Title            string   `json:"title"`
	Detail           string   `json:"detail,omitempty"`
	IsError          bool     `json:"is_error,omitempty"`
	Interrupted      bool     `json:"interrupted,omitempty"`
	Dismissed        bool     `json:"dismissed,omitempty"`
	ChildSessionID   string   `json:"child_session_id,omitempty"`
	DelegationResult string   `json:"delegation_result,omitempty"`
}

// SessionEvent is a persisted, strictly ordered per-session journal entry.
type SessionEvent struct {
	SessionID     string          `json:"session_id"`
	Seq           int64           `json:"seq"`
	TurnID        string          `json:"turn_id,omitempty"`
	ItemID        string          `json:"item_id,omitempty"`
	Kind          EventKind       `json:"kind"`
	Payload       json.RawMessage `json:"payload"`
	SchemaVersion int             `json:"schema_version"`
	Timestamp     time.Time       `json:"timestamp"`
}

// RPC parameter and result structs.

type WorkspaceAddParams struct {
	Name     string `json:"name,omitempty"`
	RootPath string `json:"root_path"`
}

type WorkspaceUpdateParams struct {
	WorkspaceID string        `json:"workspace_id"`
	Name        *string       `json:"name,omitempty"`
	Icon        *string       `json:"icon,omitempty"`
	PiTrust     *ProjectTrust `json:"pi_trust,omitempty"`
}

type WorkspaceRemoveParams struct {
	WorkspaceID string `json:"workspace_id"`
}

type WorkspaceListResult struct {
	Workspaces []Workspace `json:"workspaces"`
}

// WorktreeDisposition is what deleting a session tree does with one worktree of
// it, the one the user was shown and chose for. The tree's other worktrees are
// kept. The empty value leaves every worktree to the cleanup settings.
type WorktreeDisposition string

const (
	WorktreeBySettings       WorktreeDisposition = ""
	WorktreeKeep             WorktreeDisposition = "keep"               // kept, whatever the cleanup settings say
	WorktreeRemove           WorktreeDisposition = "remove"             // removed; a fully merged shoal/ branch goes with it
	WorktreeRemoveKeepBranch WorktreeDisposition = "remove_keep_branch" // removed; its branch stays
)

// WorktreeSkip names why a worktree stayed although its session asked for removal.
type WorktreeSkip string

const (
	WorktreeSkipShared    WorktreeSkip = "shared"    // another session still works in it
	WorktreeSkipPinned    WorktreeSkip = "pinned"    // a turn or a session creation is using it
	WorktreeSkipUnrelated WorktreeSkip = "unrelated" // not a worktree of the deleted tree's project
)

// WorktreeRemoval is what became of one worktree a deleted session tree worked in.
type WorktreeRemoval struct {
	Path          string       `json:"path"`
	Branch        string       `json:"branch,omitempty"`
	Removed       bool         `json:"removed"`
	BranchDeleted bool         `json:"branch_deleted,omitempty"`
	Kept          bool         `json:"kept,omitempty"`
	Skipped       WorktreeSkip `json:"skipped,omitempty"`
	Error         string       `json:"error,omitempty"`
}

// SessionDeleteParams deletes a session tree. WorktreePath with Worktree names
// one of its worktrees and what to do with it; the tree's other worktrees are
// kept. A keep without a path keeps every worktree of the tree. The path has to
// be a checkout of the tree as the Engine sees it, or nothing is deleted. Without
// Worktree the cleanup settings decide for all of them, as they always did.
type SessionDeleteParams struct {
	SessionID    string              `json:"session_id"`
	WorktreePath string              `json:"worktree_path,omitempty"`
	Worktree     WorktreeDisposition `json:"worktree,omitempty"`
}

// SessionDeleteResult reports a deleted session tree and, when the caller chose
// a disposition, what became of the worktree it named and of the tree's other
// worktrees. Worktree is set for every named path; OtherWorktrees lists the rest,
// kept. Without a choice both are empty: the cleanup settings decide.
type SessionDeleteResult struct {
	Deleted        bool              `json:"deleted"`
	Worktree       *WorktreeRemoval  `json:"worktree,omitempty"`
	OtherWorktrees []WorktreeRemoval `json:"other_worktrees,omitempty"`
}

type SessionListParams struct {
	WorkspaceID         string `json:"workspace_id,omitempty"`
	SideParentSessionID string `json:"side_parent_session_id,omitempty"`
	Limit               int    `json:"limit,omitempty"`
	Offset              int    `json:"offset,omitempty"`
}

type SessionListResult struct {
	Sessions []Session `json:"sessions"`
}

type SessionCreateParams struct {
	ForkFrom            string         `json:"fork_from,omitempty"`
	SideParentSessionID string         `json:"side_parent_session_id,omitempty"`
	WorkspaceID         string         `json:"workspace_id"`
	NewWorktree         bool           `json:"new_worktree,omitempty"`
	WorktreeBase        string         `json:"worktree_base,omitempty"`
	WorktreePath        string         `json:"worktree_path,omitempty"`
	BranchHint          string         `json:"branch_hint,omitempty"`
	Provider            Provider       `json:"provider"`
	Model               string         `json:"model,omitempty"`
	PermissionMode      PermissionMode `json:"permission_mode,omitempty"`
	Title               string         `json:"title,omitempty"`
	ParentSessionID     string         `json:"-"`
}

type DelegateParams struct {
	PermissionMode  PermissionMode `json:"permission_mode,omitempty"`
	ParentSessionID string         `json:"parent_session_id"`
	Provider        Provider       `json:"provider"`
	Model           string         `json:"model,omitempty"`
	Task            string         `json:"task"`
	NewWorktree     bool           `json:"new_worktree,omitempty"`
}

type SessionUpdateParams struct {
	GitHub          *LinkChange     `json:"github,omitempty"`
	SessionID       string          `json:"session_id"`
	Title           *string         `json:"title,omitempty"`
	Status          *SessionStatus  `json:"status,omitempty"`
	Model           *string         `json:"model,omitempty"`
	PermissionMode  *PermissionMode `json:"permission_mode,omitempty"`
	ReasoningEffort *string         `json:"reasoning_effort,omitempty"`
}

type SessionGetParams struct {
	SessionID   string `json:"session_id"`
	ItemLimit   int    `json:"item_limit,omitempty"`
	ItemOffset  int    `json:"item_offset,omitempty"`
	Tail        bool   `json:"tail,omitempty"`
	BeforeOrder int64  `json:"before_order,omitempty"`
}

type SessionSnapshot struct {
	HistorySeq       int64      `json:"history_seq,omitempty"`
	Rewind           *Rewind    `json:"rewind,omitempty"`
	Session          Session    `json:"session"`
	ActiveTurn       *Turn      `json:"active_turn,omitempty"`
	Turns            []Turn     `json:"turns,omitempty"`
	Items            []Item     `json:"items"`
	PendingApprovals []Approval `json:"pending_approvals"`
	Plan             *Plan      `json:"plan,omitempty"`
	LastSeq          int64      `json:"last_seq"`
	TotalItems       int        `json:"total_items,omitempty"`
	HasMoreBefore    bool       `json:"has_more_before,omitempty"`
	OldestOrder      int64      `json:"oldest_order,omitempty"`
}

type TurnInput struct {
	Attachments []Attachment `json:"attachments,omitempty"`
	Text        string       `json:"text"`
}

type TurnStartParams struct {
	SessionID       string         `json:"session_id"`
	Provider        Provider       `json:"provider,omitempty"`
	RequestID       string         `json:"request_id,omitempty"`
	Input           TurnInput      `json:"input"`
	Model           string         `json:"model,omitempty"`
	PermissionMode  PermissionMode `json:"permission_mode,omitempty"`
	ReasoningEffort string         `json:"reasoning_effort,omitempty"`
}

// MaxReasoningEffortLen bounds a reasoning effort name stored on a session.
const MaxReasoningEffortLen = 32

type TurnStartResult struct {
	Turn    Turn  `json:"turn"`
	LastSeq int64 `json:"last_seq"`
}

// SteerOutcome reports whether a turn.steer request was injected into an active
// turn or whether the turn already ended and requires a normal turn.start.
type SteerOutcome string

const (
	SteerOutcomeInjected       SteerOutcome = "injected"
	SteerOutcomePromptRequired SteerOutcome = "prompt_required"
)

type TurnSteerParams struct {
	SessionID string    `json:"session_id"`
	RequestID string    `json:"request_id,omitempty"`
	Input     TurnInput `json:"input"`
}

type TurnSteerResult struct {
	TurnID  string       `json:"turn_id,omitempty"`
	Outcome SteerOutcome `json:"outcome"`
	LastSeq int64        `json:"last_seq,omitempty"`
}

type TurnCancelParams struct {
	SessionID string `json:"session_id"`
	TurnID    string `json:"turn_id,omitempty"`
}

type TurnCancelResult struct {
	TurnID string    `json:"turn_id"`
	State  TurnState `json:"state"`
}

type TurnDismissInterruptedParams struct {
	SessionID string `json:"session_id"`
	ItemID    string `json:"item_id,omitempty"`
}

type ApprovalRespondParams struct {
	ApprovalAnswer
	SessionID  string `json:"session_id"`
	ApprovalID string `json:"approval_id"`
	Approve    bool   `json:"approve"`
	RequestID  string `json:"request_id,omitempty"`
}

type ApprovalRespondResult struct {
	Approval Approval `json:"approval"`
}

type SessionSubscribeParams struct {
	SessionID string `json:"session_id"`
	AfterSeq  int64  `json:"after_seq"`
}

type SessionSubscribeResult struct {
	SubscriptionID string `json:"subscription_id"`
	SessionID      string `json:"session_id"`
	StartAfterSeq  int64  `json:"start_after_seq"`
}

type SessionUnsubscribeParams struct {
	SubscriptionID string `json:"subscription_id"`
}

// Credential summarizes a persisted per-device bearer credential (never contains token or hash).
type Credential struct {
	ID        string     `json:"id"`
	Label     string     `json:"label"`
	CreatedAt time.Time  `json:"created_at"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
	// TerminalEnabled reports whether the device may open terminals on this Engine. A device
	// starts without it; the local admin grants it per device.
	TerminalEnabled bool `json:"terminal_enabled"`
	// Online reports an authenticated connection using this credential right now.
	Online bool `json:"online,omitempty"`
}

// EventCredentialsChanged tells local loopback admins that a paired device connected or disconnected.
const EventCredentialsChanged EventKind = "auth.credentials.changed"

type TokenCreateParams struct {
	Label string `json:"label"`
}

// TokenCreateResult returns the initial plaintext bearer token ONCE alongside credential metadata.
type TokenCreateResult struct {
	Credential Credential `json:"credential"`
	Token      string     `json:"token"`
}

type TokenListResult struct {
	Credentials []Credential `json:"credentials"`
}

type TokenRevokeParams struct {
	CredentialID string `json:"credential_id"`
}

// CredentialTerminalSetParams grants or withdraws a paired device's right to open terminals.
// Only the local loopback admin may set it; the local admin itself is always allowed.
type CredentialTerminalSetParams struct {
	CredentialID string `json:"credential_id"`
	Enabled      bool   `json:"enabled"`
}

// RemoteAccessStatus reports whether the Engine's remote WSS listener is active.
// ListenURL is the bound listener, whose host may be a wildcard; RemoteURL is the advertised
// client URL and stays empty until an address clients can dial is known.
type RemoteAccessStatus struct {
	RestoreError    string `json:"restore_error,omitempty"`
	Enabled         bool   `json:"enabled"`
	ListenURL       string `json:"listen_url,omitempty"`
	RemoteURL       string `json:"remote_url,omitempty"`
	CertFingerprint string `json:"cert_fingerprint,omitempty"`
}

type RemoteAccessSetParams struct {
	Enabled    bool   `json:"enabled"`
	ListenAddr string `json:"listen_addr,omitempty"`
}

type ProviderListParams struct {
	Refresh bool `json:"refresh,omitempty"`
}

type ProviderListResult struct {
	Providers []Capabilities `json:"providers"`
}

type ProviderConfigureParams struct {
	Provider   Provider `json:"provider"`
	BinaryPath string   `json:"binary_path"`
}

type ProviderInstallParams struct {
	Provider Provider `json:"provider"`
}

// WorktreeCleanupSettings controls Engine-side automatic cleanup of Shoal-managed Git worktrees.
type WorktreeCleanupSettings struct {
	DeleteOnSessionDelete bool `json:"delete_on_session_delete"`
	DeleteMerged          bool `json:"delete_merged"`
	DeleteInactive        bool `json:"delete_inactive"`
	InactiveDays          int  `json:"inactive_days"`
	KeepDirtyWorktrees    bool `json:"keep_dirty_worktrees"`
}

// DefaultWorktreeCleanupSettings returns Shoal's safe defaults for worktree cleanup.
func DefaultWorktreeCleanupSettings() WorktreeCleanupSettings {
	return WorktreeCleanupSettings{
		DeleteOnSessionDelete: true,
		DeleteMerged:          true,
		DeleteInactive:        true,
		InactiveDays:          8,
		KeepDirtyWorktrees:    true,
	}
}

// Normalize clamps user-supplied cleanup settings into valid bounds.
func (s WorktreeCleanupSettings) Normalize() WorktreeCleanupSettings {
	if s.InactiveDays < 1 {
		s.InactiveDays = 1
	} else if s.InactiveDays > 365 {
		s.InactiveDays = 365
	}
	return s
}

// WorktreeCleanupResult summarizes a completed worktree cleanup sweep.
type WorktreeCleanupResult struct {
	Removed       int `json:"removed"`
	SkippedDirty  int `json:"skipped_dirty,omitempty"`
	SkippedActive int `json:"skipped_active,omitempty"`
}

// SessionRegenerateTitleParams asks the Engine to regenerate a session's title
// from its existing conversation messages using an isolated read-only turn.
type SessionRegenerateTitleParams struct {
	SessionID string `json:"session_id"`
}

// SessionRegenerateTitleResult reports the outcome of session.regenerate_title.
// Updated is false when a concurrent manual rename or deletion occurred while
// generation was in flight so the user's change is preserved without error.
type SessionRegenerateTitleResult struct {
	Session      Session `json:"session"`
	Title        string  `json:"title"`
	Updated      bool    `json:"updated"`
	UsedFallback bool    `json:"used_fallback,omitempty"`
	Model        string  `json:"model,omitempty"`
}
