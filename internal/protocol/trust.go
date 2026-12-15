package protocol

const MethodProjectTrustCheck = "project.trust_check"

// ProjectTrustCheckParams asks whether a Pi conversation still needs a trust
// decision before it starts: an existing conversation by SessionID, or a new
// one by its WorkspaceID and the worktree it will run in, if any.
type ProjectTrustCheckParams struct {
	SessionID    string   `json:"session_id,omitempty"`
	WorkspaceID  string   `json:"workspace_id,omitempty"`
	WorktreePath string   `json:"worktree_path,omitempty"`
	Provider     Provider `json:"provider,omitempty"`
}

// ProjectTrustStatus reports a pending decision, the project it concerns and
// the Pi resources found in the conversation's folder.
type ProjectTrustStatus struct {
	Required  bool      `json:"required"`
	Workspace Workspace `json:"workspace"`
	Resources []string  `json:"resources,omitempty"`
}
