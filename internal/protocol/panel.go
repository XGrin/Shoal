package protocol

const MethodRepository = "workspace.repository"

type RepositoryRequest struct {
	WorkspaceID  string   `json:"workspace_id"`
	Checkout     string   `json:"checkout,omitempty"`
	Action       string   `json:"action"`
	Path         string   `json:"path,omitempty"`
	Paths        []string `json:"paths,omitempty"`
	Revision     string   `json:"revision,omitempty"`
	Message      string   `json:"message,omitempty"`
	Scope        string   `json:"scope,omitempty"` // "" / "working" or "branch"
	Branch       string   `json:"branch,omitempty"`
	CreateBranch bool     `json:"create_branch,omitempty"`
	Staged       bool     `json:"staged,omitempty"`
	Amend        bool     `json:"amend,omitempty"`
	All          bool     `json:"all,omitempty"`
}

type Change struct {
	Path    string `json:"path"`
	Status  string `json:"status"`
	Staged  bool   `json:"staged,omitempty"`
	Added   int    `json:"added,omitempty"`
	Deleted int    `json:"deleted,omitempty"`
}

type Revision struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	Body      string   `json:"body,omitempty"`
	Author    string   `json:"author"`
	Date      string   `json:"date"`
	Timestamp int64    `json:"timestamp,omitempty"`
	Parents   []string `json:"parents,omitempty"`
	Refs      []string `json:"refs,omitempty"`
}

type RepositoryResult struct {
	Branch     string     `json:"branch,omitempty"`
	Detached   bool       `json:"detached,omitempty"`
	Upstream   string     `json:"upstream,omitempty"`
	Ahead      int        `json:"ahead,omitempty"`
	Behind     int        `json:"behind,omitempty"`
	Author     string     `json:"author,omitempty"`
	BaseBranch string     `json:"base_branch,omitempty"`
	Branches   []string   `json:"branches,omitempty"`
	Before     string     `json:"before,omitempty"`
	After      string     `json:"after,omitempty"`
	Revision   *Revision  `json:"revision,omitempty"`
	Changes    []Change   `json:"changes,omitempty"`
	History    []Revision `json:"history,omitempty"`
}
