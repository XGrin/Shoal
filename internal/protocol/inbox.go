package protocol

import "time"

// MethodInboxList aggregates cross-session approvals and recent session digests on an Engine.
const MethodInboxList = "inbox.list"

// InboxListParams configures cross-session inbox retrieval.
type InboxListParams struct {
	Limit int `json:"limit,omitempty"`
}

// InboxApproval enriches a persisted Approval with its owning session metadata
// and latest assistant message snippet so clients can render the triage queue
// without issuing N per-session snapshot RPCs.
type InboxApproval struct {
	Approval
	SessionTitle  string   `json:"session_title,omitempty"`
	WorkspaceID   string   `json:"workspace_id,omitempty"`
	Provider      Provider `json:"provider,omitempty"`
	LastAssistant string   `json:"last_assistant,omitempty"`
}

// InboxSessionDigest provides compact latest-message metadata for a session.
type InboxSessionDigest struct {
	SessionID     string    `json:"session_id"`
	LastAssistant string    `json:"last_assistant,omitempty"`
	UpdatedAt     time.Time `json:"updated_at,omitempty"`
}

// InboxListResult returns cross-session approvals (pending and recently resolved)
// and recent session digests owned by this Engine.
type InboxListResult struct {
	Approvals []InboxApproval      `json:"approvals,omitempty"`
	Digests   []InboxSessionDigest `json:"digests,omitempty"`
}
