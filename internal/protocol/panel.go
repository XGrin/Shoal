package protocol

const MethodRepository = "workspace.repository"

// FeatureRepositoryPR advertises workspace.repository actions for AI-assisted PR
// drafting ("pr.draft") and GitHub PR creation ("pr.create").
const FeatureRepositoryPR = "repository.pr"

// FeatureRepositoryStash advertises workspace.repository Git stash lifecycle actions
// ("stash.list", "stash.push", "stash.apply", "stash.pop", "stash.drop").
const FeatureRepositoryStash = "repository.stash"

// FeatureRepositoryCommitDraft advertises workspace.repository AI commit message
// drafting ("git.draft_commit").
const FeatureRepositoryCommitDraft = "repository.commit_draft"

// FeatureRepositoryJourney advertises workspace.repository Git journey metadata
// (LastFetchedAt, BranchPR, PRProbeState) and the "pr.status" action.
const FeatureRepositoryJourney = "repository.journey"

const FeatureTurnUndo = "turn.undo_edits"

type UndoFile struct {
	Path     string `json:"path"`
	Action   string `json:"action,omitempty"`
	Conflict string `json:"conflict,omitempty"`
}
type RepositoryRequest struct {
	TurnID           string   `json:"turn_id,omitempty"`
	RefreshGitHub    bool     `json:"refresh_github,omitempty"`
	GitHubURL        string   `json:"github_url,omitempty"`
	SessionID        string   `json:"session_id,omitempty"`
	WorkspaceID      string   `json:"workspace_id"`
	Checkout         string   `json:"checkout,omitempty"`
	Action           string   `json:"action"`
	Path             string   `json:"path,omitempty"`
	Paths            []string `json:"paths,omitempty"`
	Revision         string   `json:"revision,omitempty"`
	Message          string   `json:"message,omitempty"`
	Scope            string   `json:"scope,omitempty"` // "working" (default) / "branch" / "turn"
	Branch           string   `json:"branch,omitempty"`
	TrackRef         string   `json:"track_ref,omitempty"`
	CreateBranch     bool     `json:"create_branch,omitempty"`
	Amend            bool     `json:"amend,omitempty"`
	All              bool     `json:"all,omitempty"`
	IncludeUntracked bool     `json:"include_untracked,omitempty"`
	Content          string   `json:"content,omitempty"`
	ExpectedHash     string   `json:"expected_hash,omitempty"`
	Force            bool     `json:"force,omitempty"`
	Title            string   `json:"title,omitempty"`
	Body             string   `json:"body,omitempty"`
	Base             string   `json:"base,omitempty"`
	Draft            bool     `json:"draft,omitempty"`
	Language         string   `json:"language,omitempty"`
}

type StashEntry struct {
	Index     int    `json:"index"`
	Ref       string `json:"ref"`
	OID       string `json:"oid"`
	Message   string `json:"message"`
	Branch    string `json:"branch,omitempty"`
	Date      string `json:"date,omitempty"`
	Timestamp int64  `json:"timestamp,omitempty"`
}

type Change struct {
	Path    string `json:"path"`
	Status  string `json:"status"`
	Partial bool   `json:"partial,omitempty"`
	Staged  bool   `json:"staged,omitempty"`
	Added   int    `json:"added,omitempty"`
	Deleted int    `json:"deleted,omitempty"`
}

type Revision struct {
	GitHubCached bool     `json:"github_cached,omitempty"`
	PullURL      string   `json:"pull_url,omitempty"`
	Avatar       string   `json:"avatar,omitempty"`
	ID           string   `json:"id"`
	Title        string   `json:"title"`
	Body         string   `json:"body,omitempty"`
	Author       string   `json:"author"`
	Date         string   `json:"date"`
	Timestamp    int64    `json:"timestamp,omitempty"`
	Parents      []string `json:"parents,omitempty"`
	Refs         []string `json:"refs,omitempty"`
}

type GitState string

const (
	GitReady         GitState = "ready"
	GitUninitialized GitState = "uninitialized"
	GitSubdirectory  GitState = "subdirectory"
	GitUnavailable   GitState = "unavailable"
)

type BranchPRSummary struct {
	URL           string   `json:"url,omitempty"`
	Number        int      `json:"number,omitempty"`
	Title         string   `json:"title,omitempty"`
	State         string   `json:"state,omitempty"` // OPEN, MERGED, CLOSED
	IsDraft       bool     `json:"is_draft,omitempty"`
	Mergeable     string   `json:"mergeable,omitempty"`       // MERGEABLE, CONFLICTING, UNKNOWN
	ReviewState   string   `json:"review_decision,omitempty"` // APPROVED, CHANGES_REQUESTED, REVIEW_REQUIRED
	ChecksTotal   int      `json:"checks_total,omitempty"`
	ChecksPassed  int      `json:"checks_passed,omitempty"`
	ChecksFailed  int      `json:"checks_failed,omitempty"`
	ChecksPending int      `json:"checks_pending,omitempty"`
	FailedChecks  []string `json:"failed_checks,omitempty"`
}

type RepositoryResult struct {
	UndoFiles      []UndoFile        `json:"undo_files,omitempty"`
	UndoToken      string            `json:"undo_token,omitempty"`
	Undone         bool              `json:"undone,omitempty"`
	GitHubRefs     []GitHubReference `json:"github_refs,omitempty"`
	GitState       GitState          `json:"git_state,omitempty"`
	GitRoot        string            `json:"git_root,omitempty"`
	Avatars        map[string][]byte `json:"avatars,omitempty"`
	AvatarErrors   int               `json:"avatar_errors,omitempty"`
	GitHub         *GitHubItem       `json:"github,omitempty"`
	GitHubOrigin   string            `json:"github_origin,omitempty"`
	BranchTags     map[string]string `json:"branch_tags,omitempty"`
	RemoteBranches []string          `json:"remote_branches,omitempty"`
	Tree           string            `json:"tree,omitempty"`
	TurnMissing    bool              `json:"turn_missing,omitempty"`
	Branch         string            `json:"branch,omitempty"`
	Detached       bool              `json:"detached,omitempty"`
	CanPublish     bool              `json:"can_publish,omitempty"`
	Conflicts      int               `json:"conflicts,omitempty"`
	Upstream       string            `json:"upstream,omitempty"`
	Ahead          int               `json:"ahead,omitempty"`
	Behind         int               `json:"behind,omitempty"`
	Author         string            `json:"author,omitempty"`
	Remote         string            `json:"remote,omitempty"`
	BaseBranch     string            `json:"base_branch,omitempty"`
	DefaultBranch  string            `json:"default_branch,omitempty"`
	LastFetchedAt  int64             `json:"last_fetched_at,omitempty"`
	BranchPR       *BranchPRSummary  `json:"branch_pr,omitempty"`
	PRProbeState   string            `json:"pr_probe_state,omitempty"` // "", "found", "none", "unavailable"
	Branches       []string          `json:"branches,omitempty"`
	Before         string            `json:"before,omitempty"`
	After          string            `json:"after,omitempty"`
	FileHash       string            `json:"file_hash,omitempty"`
	FileHashes     map[string]string `json:"file_hashes,omitempty"`
	ReadOnly       bool              `json:"read_only,omitempty"`
	Encoding       string            `json:"encoding,omitempty"`
	ModTime        int64             `json:"mod_time,omitempty"`
	Revision       *Revision         `json:"revision,omitempty"`
	Changes        []Change          `json:"changes,omitempty"`
	History        []Revision        `json:"history,omitempty"`
	PullURL        string            `json:"pull_url,omitempty"`
	PullNumber     int               `json:"pull_number,omitempty"`
	PRTitle        string            `json:"pr_title,omitempty"`
	PRBody         string            `json:"pr_body,omitempty"`
	CommitMessage  string            `json:"commit_message,omitempty"`
	DraftSource    string            `json:"draft_source,omitempty"` // "ai" or "commits"
	Stashes        []StashEntry      `json:"stashes,omitempty"`
	StashCount     int               `json:"stash_count,omitempty"`
}
