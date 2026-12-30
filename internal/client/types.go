package client

import (
	"context"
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

type ModelInfo = protocol.ModelInfo
type ProviderCapability = protocol.Capabilities

// Host represents a single Engine instance. Every Engine owns its own data;
// Client Core isolates all state by Host.ID.
type Host struct {
	ID                      string
	EngineID                string
	Name                    string
	Kind                    HostKind
	Address                 string
	OS                      string
	ConnState               ConnState
	EngineVersion           string
	LatencyMS               int
	ErrorMessage            string
	LastSyncedAt            time.Time
	Providers               []ProviderCapability
	Features                []string
	CertFingerprint         string
	ObservedCertFingerprint string
	SessionOnlyToken        bool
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
	ID                  string
	HostID              string
	Name                string
	RootPath            string
	Icon                string
	Branch              string
	DirtyCount          int
	WorktreeCount       int
	PiTrust             protocol.ProjectTrust
	DefaultWorktreeMode protocol.WorktreeDefaultMode
}

func (h Host) Capability(provider Provider) ProviderCapability {
	for _, cap := range h.Providers {
		if cap.Provider == provider {
			return cap
		}
	}
	return ProviderCapability{Provider: provider}
}

// Provider identifies an Agent backend supported by Shoal.
type Provider = protocol.Provider

const (
	ProviderClaude = protocol.ProviderClaude
	ProviderCodex  = protocol.ProviderCodex
	ProviderPi     = protocol.ProviderPi
	ProviderACP    = protocol.ProviderACP
)

// PermissionMode controls how the Agent requests approval on the target Host.
type PermissionMode = protocol.PermissionMode

const (
	PermAsk            = protocol.PermAsk
	PermWorkspaceWrite = protocol.PermWorkspaceWrite
	PermAuto           = protocol.PermAuto
	PermReadOnly       = protocol.PermReadOnly
	PermFullAccess     = protocol.PermFullAccess
)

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

// TurnTiming records the Engine-authoritative start and completion timestamps
// of a finished turn (completed, cancelled, failed, or interrupted).
type TurnTiming struct {
	State       protocol.TurnState
	CreatedAt   time.Time
	CompletedAt time.Time
}

// Session summarizes an Agent conversation owned by a Host and Workspace.
type Session struct {
	Rewind              *protocol.Rewind
	GitHub              []string
	Usage               protocol.ContextUsage
	Plan                *protocol.Plan
	Compacting          bool
	ModelRetry          *protocol.ModelRetryStatus
	WorktreeSetup       *protocol.WorktreeSetup
	HasMessages         bool
	ID                  string
	HostID              string
	WorkspaceID         string
	CWD                 string
	Branch              string
	ParentSessionID     string
	SideParentSessionID string
	Title               string
	Provider            Provider
	ProviderSessionID   string
	Model               string
	PermissionMode      PermissionMode
	ReasoningEffort     string
	State               SessionState
	ActiveTurnID        string
	TurnTimings         map[string]TurnTiming
	TurnUsages          map[string]protocol.TurnUsage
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
	ItemQuestion         ItemKind = "question"
	ItemApproval         ItemKind = "approval"
	ItemStatusNotice     ItemKind = "status_notice"
	ItemCompaction       ItemKind = "compaction"
	ItemGitEvent         ItemKind = "git_event"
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
	Undone     bool
	AddedLines *int
	ExitCode   *int
	Name       string
	Category   string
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
const (
	RiskSafe        ApprovalRisk = protocol.RiskSafe
	RiskRisky       ApprovalRisk = protocol.RiskRisky
	RiskDestructive ApprovalRisk = protocol.RiskDestructive
)

type ApprovalResponder interface {
	ResolveScoped(context.Context, SessionKey, string, bool, protocol.ApprovalAnswer) error
}
type Approval struct {
	protocol.ApprovalOptions
	protocol.ApprovalAnswer
	Delivery, EndReason string
	ID                  string
	SessionID           string
	HostID              string
	HostName            string
	WorkspaceName       string
	WorkspacePath       string
	ToolName            string
	Command             string
	Reason              string
	Risk                ApprovalRisk
	Decision            ApprovalDecision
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
	Interrupted     bool
	Dismissed       bool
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
	Question    *protocol.UserQuestion
	Approval    *Approval
	Notice      *StatusNotice
	Compaction  *protocol.CompactionPayload
	GitEvent    *protocol.GitEventPayload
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
		if t.ExitCode != nil {
			n := *t.ExitCode
			t.ExitCode = &n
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
	if it.Compaction != nil {
		cp.Compaction = it.Compaction.Clone()
	}
	if it.GitEvent != nil {
		cp.GitEvent = it.GitEvent.Clone()
	}
	return cp
}
