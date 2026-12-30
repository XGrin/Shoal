package protocol

import (
	"errors"
	"regexp"
	"strings"
)

type LinkChange struct {
	URL    string `json:"url"`
	Remove bool   `json:"remove,omitempty"`
}

var githubItem = regexp.MustCompile(`^https://github\.com/[a-z0-9][a-z0-9-]{0,38}/[a-z0-9_.-]{1,100}/(issues|pull)/[1-9][0-9]{0,9}$`)

var (
	githubOwnerRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}$`)
	githubRepoRe  = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)
)

// ParseGitHubRepo validates an "owner/repo" string against strict GitHub naming
// rules and rejects traversal or flag-like repository names.
func ParseGitHubRepo(raw string) (owner, name string, ok bool) {
	owner, name, found := strings.Cut(strings.TrimSpace(raw), "/")
	if !found || strings.Contains(name, "/") {
		return "", "", false
	}
	if !githubOwnerRe.MatchString(owner) || !githubRepoRe.MatchString(name) {
		return "", "", false
	}
	if name == "." || name == ".." || strings.HasPrefix(name, "-") {
		return "", "", false
	}
	return owner, name, true
}

func GitHubURL(raw string) (string, error) {
	u := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), "/")
	if !githubItem.MatchString(u) || strings.Contains(u, "/../") || strings.Contains(u, "/./") {
		return "", errors.New("invalid GitHub issue or pull request URL")
	}
	return u, nil
}

type GitHubActor struct{ Login string }
type GitHubActivity struct {
	Author                              GitHubActor
	Body, State, CreatedAt, SubmittedAt string
}
type GitHubCheck struct{ Name, Context, Conclusion, State, Status string }

type GitHubItem struct {
	IsDraft                                                           bool
	StateReason                                                       string
	AvatarKeys                                                        map[string]string
	Assignees                                                         []GitHubActor
	Related                                                           []GitHubReference
	Events                                                            []GitHubEvent
	TimelineError                                                     string
	ClosedAt                                                          string
	Title, Body, State, HeadRefName, BaseRefName, CreatedAt, MergedAt string
	Author, MergedBy                                                  GitHubActor
	ChangedFiles, Additions, Deletions                                int
	Comments, Reviews                                                 []GitHubActivity
	Labels                                                            []struct{ Name string }
	StatusCheckRollup                                                 []GitHubCheck
}

type GitHubReference struct {
	URL, Title, State, StateReason string
	IsDraft                        bool
	Closing                        bool
}
type GitHubEvent struct {
	Kind, CreatedAt string
	Actor, Assignee GitHubActor
	Source          GitHubReference
	WillCloseTarget bool
}
