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
type GitHubItem struct {
	StateReason                                                       string
	AuthorAvatar                                                      []byte
	Assignees                                                         []GitHubActor
	Related                                                           []GitHubReference
	Events                                                            []GitHubEvent
	TimelineError                                                     string
	ClosedAt                                                          string
	Title, Body, State, HeadRefName, BaseRefName, CreatedAt, MergedAt string
	Author, MergedBy                                                  GitHubActor
	Additions, Deletions                                              int
	Comments, Reviews                                                 []GitHubActivity
	Labels                                                            []struct{ Name string }
	StatusCheckRollup                                                 []struct{ Name, Context, Conclusion, State, Status string }
}

type GitHubReference struct {
	URL, Title, State string
	Closing           bool
}
type GitHubEvent struct {
	Kind, CreatedAt string
	Actor, Assignee GitHubActor
	Source          GitHubReference
	WillCloseTarget bool
}
