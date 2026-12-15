package client

import (
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

// HostKind distinguishes the local desktop Engine from a remote Engine reached
// over the user's private network.
type HostKind string

const (
	HostLocal  HostKind = "local"
	HostRemote HostKind = "remote"
)

// ConnState models transport connectivity independently of Agent turn states.
type ConnState string

const (
	ConnConnected       ConnState = "connected"
	ConnConnecting      ConnState = "connecting"
	ConnReconnecting    ConnState = "reconnecting"
	ConnOffline         ConnState = "offline"
	ConnAuthFailed      ConnState = "auth_failed"
	ConnTLSFailed       ConnState = "tls_failed"
	ConnVersionMismatch ConnState = "version_mismatch"
)

// ModelInfo describes a model advertised dynamically by a Host Engine provider.
type ModelInfo struct {
	ID                       string
	DisplayName              string
	Provider                 string
	IsDefault                bool
	SupportedReasoningEffort []string
	DefaultReasoningEffort   string
}

// ProviderCapability advertises an Agent backend registered on a Host Engine.
type ProviderCapability struct {
	Provider        Provider
	Available       bool
	Version         string
	BinaryPath      string
	Resume          bool
	Cancel          bool
	Approvals       bool
	FullAccess      bool
	PermissionModes []PermissionMode
	Streaming       bool
	ReasoningEffort bool
	Models          []string
	ModelCatalog    []ModelInfo
	Detail          string
}

// EffectivePermissionModes returns the provider's supported interactive permission modes,
// falling back to provider/FullAccess-derived modes when talking to an older remote Engine.
func (c ProviderCapability) EffectivePermissionModes() []PermissionMode {
	if len(c.PermissionModes) > 0 {
		out := make([]PermissionMode, len(c.PermissionModes))
		copy(out, c.PermissionModes)
		return out
	}
	if c.Provider == ProviderClaude {
		return []PermissionMode{PermAsk}
	}
	raw := protocol.DefaultPermissionModes(c.FullAccess)
	out := make([]PermissionMode, len(raw))
	for i, m := range raw {
		out[i] = PermissionMode(m)
	}
	return out
}

// Host represents a single Engine instance. Every Engine owns its own data;
// Client Core isolates all state by Host.ID.
type Host struct {
	ID                       string
	EngineID                 string
	Name                     string
	Kind                     HostKind
	Address                  string
	OS                       string
	ConnState                ConnState
	EngineVersion            string
	SupportsProviderSwitch   bool
	SupportsSessionLocations bool
	SupportsDelegation       bool
	SupportsComposer         bool
	SupportsPanel            bool
	SupportsWorktreeCleanup  bool
	LatencyMS                int
	ErrorMessage             string
	LastSyncedAt             time.Time
	Providers                []ProviderCapability
	CertFingerprint          string
	ObservedCertFingerprint  string
	SessionOnlyToken         bool
}

// RemoteHostRequest specifies parameters to pair and connect a remote WSS Engine.
type RemoteHostRequest struct {
	Name            string
	URL             string
	Token           string
	CertFingerprint string
}

// Workspace represents a project directory managed on a specific Host.
type Workspace struct {
	ID            string
	HostID        string
	Name          string
	RootPath      string
	Icon          string
	Branch        string
	DirtyCount    int
	WorktreeCount int
	PiTrust       protocol.ProjectTrust
}

// Provider identifies an Agent backend supported by Shoal.
type Provider string

const (
	ProviderClaude Provider = "claude"
	ProviderCodex  Provider = "codex"
	ProviderPi     Provider = "pi"
)

// PermissionMode controls how the Agent requests approval on the target Host.
type PermissionMode string

const (
	PermAsk            PermissionMode = "ask"
	PermWorkspaceWrite PermissionMode = "workspace-write"
	PermAuto           PermissionMode = "auto"
	PermReadOnly       PermissionMode = "read-only"
	PermFullAccess     PermissionMode = "full-access"
)

// AllowsChild reports whether child is within this permission ceiling (monotonic rank).
func (m PermissionMode) AllowsChild(child PermissionMode) bool {
	return protocol.PermissionMode(m).AllowsChild(protocol.PermissionMode(child))
}

// DowngradePermissionMode resolves mode against a provider's supported modes without
// ever escalating privileges. Returns ("", false) when no supported mode is <= mode.Rank().
func DowngradePermissionMode(mode PermissionMode, supported []PermissionMode) (PermissionMode, bool) {
	raw := make([]protocol.PermissionMode, len(supported))
	for i, s := range supported {
		raw[i] = protocol.PermissionMode(s)
	}
	next, ok := protocol.DowngradePermissionMode(protocol.PermissionMode(mode), raw)
	return PermissionMode(next), ok
}

// NormalizePermissionMode resolves mode against a provider's supported modes, preferring
// the highest-ranked supported mode <= mode.Rank(), and falling back to the lowest-ranked
// supported mode when mode is empty/invalid or narrower than all supported modes.
func NormalizePermissionMode(mode PermissionMode, supported []PermissionMode) PermissionMode {
	raw := make([]protocol.PermissionMode, len(supported))
	for i, s := range supported {
		raw[i] = protocol.PermissionMode(s)
	}
	return PermissionMode(protocol.NormalizePermissionMode(protocol.PermissionMode(mode), raw))
}

// SessionState tracks the authoritative runtime state of a Session.
type SessionState string

const (
	SessionIdle             SessionState = "idle"
	SessionRunning          SessionState = "running"
	SessionWaitingApproval  SessionState = "waiting_approval"
	SessionWaitingSubagents SessionState = "waiting_subagents"
	SessionError            SessionState = "error"
)

// SessionKey uniquely addresses a session across multiple hosts.
type SessionKey struct {
	HostID    string
	SessionID string
}

// Session summarizes an Agent conversation owned by a Host and Workspace.
type Session struct {
	GitHub              []string
	Usage               protocol.ContextUsage
	ID                  string
	HostID              string
	WorkspaceID         string
	CWD                 string
	Branch              string
	ParentSessionID     string
	SideParentSessionID string
	Title               string
	Provider            Provider
	Model               string
	PermissionMode      PermissionMode
	State               SessionState
	ActiveTurnID        string
	ElapsedLabel        string
	CreatedAt           time.Time
	UpdatedAt           time.Time
	Draft               string
	ErrorMessage        string
	ErrorSeq            int64
}

// Key returns the composite multi-host identifier for the session.
func (s Session) Key() SessionKey {
	return SessionKey{HostID: s.HostID, SessionID: s.ID}
}

// ItemKind identifies the type of timeline entry rendered in a transcript.
type ItemKind string

const (
	ItemUserMessage      ItemKind = "user_message"
	ItemAssistantMessage ItemKind = "assistant_message"
	ItemThinking         ItemKind = "thinking"
	ItemToolCall         ItemKind = "tool_call"
	ItemApproval         ItemKind = "approval"
	ItemStatusNotice     ItemKind = "status_notice"
)

// ToolStatus represents the lifecycle of a single tool invocation.
type ToolStatus string

const (
	ToolRunning ToolStatus = "running"
	ToolDone    ToolStatus = "done"
	ToolFailed  ToolStatus = "failed"
)

// ToolCall holds collapsible structured details for an Agent tool execution.
type ToolCall struct {
	AddedLines *int
	Name       string
	Summary    string
	Status     ToolStatus
	Duration   string
	Command    string
	FilePath   string
	Output     string
}

// ApprovalRisk indicates the severity of a pending Agent action.
type ApprovalRisk string

const (
	RiskMedium ApprovalRisk = "medium"
	RiskHigh   ApprovalRisk = "high"
)

// ApprovalDecision records the lifecycle state of an approval request.
type ApprovalDecision string

const (
	ApprovalPending  ApprovalDecision = "pending"
	ApprovalApproved ApprovalDecision = "approved"
	ApprovalDenied   ApprovalDecision = "denied"
	ApprovalExpired  ApprovalDecision = "expired"
)

// Approval describes an explicit user permission gate before a host action runs.
type Approval struct {
	ID            string
	SessionID     string
	HostID        string
	HostName      string
	WorkspaceName string
	WorkspacePath string
	ToolName      string
	Command       string
	Reason        string
	Risk          ApprovalRisk
	Decision      ApprovalDecision
}

// StatusNotice communicates non-chat lifecycle notes (e.g. turn cancelled, catch-up).
type StatusNotice struct {
	Provider        Provider
	FromProvider    Provider
	FromModel       string
	ToProvider      Provider
	ToModel         string
	ChildApprovalID string
	ChildCommand    string
	Title           string
	Detail          string
	IsError         bool
	ChildSessionID  string
}

// Item is a single entry in a session's transcript.
type Item struct {
	ID         string
	SessionID  string
	TurnID     string
	Kind       ItemKind
	Markdown   string
	DurationMS int64
	Streaming  bool
	// Attachments names the files of a user message in order, when it carried any.
	Attachments []string
	Tool        *ToolCall
	Approval    *Approval
	Notice      *StatusNotice
	CreatedAt   time.Time
}

// DiffFile represents a modified file in the session's workspace for native Diff inspection.
type DiffFile struct {
	Path      string
	Status    string // "M", "A", "D"
	Additions int
	Deletions int
	OldText   string
	NewText   string
}

// SendOptions carries per-turn Agent overrides chosen in the composer.
type SendOptions struct {
	// OnStarted identifies the accepted turn even when its item event arrived first.
	OnStarted       func(SessionKey, string)
	PreserveDraft   bool // A queued turn does not own the current editor draft.
	Attachments     []protocol.Attachment
	Provider        Provider
	Model           string
	PermissionMode  PermissionMode
	ReasoningEffort string
	RequestID       string // Stable across retries of the same turn.start request.
}

// EventKind identifies asynchronous updates pushed from Client Core to the UI.
type EventKind string

const (
	EventHostChanged     EventKind = "host_changed"
	EventSessionUpdated  EventKind = "session_updated"
	EventSessionReloaded EventKind = "session_reloaded"
	EventItemAdded       EventKind = "item_added"
	EventItemDelta       EventKind = "item_delta"
	EventItemCompleted   EventKind = "item_completed"
	EventApprovalUpdate  EventKind = "approval_update"
)

// Event is an asynchronous state notification scoped to a specific Host (and optionally Session).
// EventItemDelta carries the updated authoritative Item snapshot in Item (Delta is informational).
type Event struct {
	Kind      EventKind
	HostID    string
	SessionID string
	Seq       int64
	ItemID    string
	Delta     string
	Host      *Host
	Session   *Session
	Item      *Item
}

func cloneItem(it *Item) Item {
	cp := *it
	if it.Tool != nil {
		t := *it.Tool
		if t.AddedLines != nil {
			n := *t.AddedLines
			t.AddedLines = &n
		}
		cp.Tool = &t
	}
	if it.Approval != nil {
		a := *it.Approval
		cp.Approval = &a
	}
	if it.Notice != nil {
		n := *it.Notice
		cp.Notice = &n
	}
	return cp
}
