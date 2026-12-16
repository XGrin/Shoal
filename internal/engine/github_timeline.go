package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/XGrin/Shoal/internal/protocol"
)

// The CLI view fields omit cross-references and assignment history.
func timelineQuery(pr bool) string {
	kind, related, source, field := "Issue", "closedByPullRequestsReferences", "PullRequest", "isDraft"
	extraType, extraFields, reviews := "", "", ""
	if pr {
		kind, related, source, field = "PullRequest", "closingIssuesReferences", "Issue", "stateReason"
		extraType = ",MERGED_EVENT"
		reviews = "reviews(first:100){nodes{author{login avatarUrl(size:40)}}}"
		extraFields = "... on MergedEvent {actor{login avatarUrl(size:40)} createdAt}"
	}
	return fmt.Sprintf(`query($url:URI!){
 resource(url:$url){
 ... on %s {
 author{login avatarUrl(size:40)}
 comments(first:100){nodes{author{login avatarUrl(size:40)}}}
 %s
 related:%s(first:50){nodes{...Reference}}
 timelineItems(last:100,itemTypes:[CROSS_REFERENCED_EVENT,ASSIGNED_EVENT,UNASSIGNED_EVENT,CLOSED_EVENT,REOPENED_EVENT%s]){
 nodes{
 kind:__typename
 ... on CrossReferencedEvent {actor{login avatarUrl(size:40)} createdAt willCloseTarget source{...Reference}}
 ... on AssignedEvent {actor{login avatarUrl(size:40)} createdAt assignee{... on User{login}}}
 ... on UnassignedEvent {actor{login avatarUrl(size:40)} createdAt assignee{... on User{login}}}
 ... on ClosedEvent {actor{login avatarUrl(size:40)} createdAt}
 ... on ReopenedEvent {actor{login avatarUrl(size:40)} createdAt}
 %s
 }
 }
 }
 }
}
fragment Reference on %s {title url state %s}`, kind, reviews, related, extraType, extraFields, source, field)
}

func (c *githubHistoryCache) githubTimeline(ctx context.Context, url string, r *protocol.RepositoryResult) error {
	v := r.GitHub
	b, err := runGH(ctx, "", "api", "graphql", "-f", "query="+timelineQuery(strings.Contains(url, "/pull/")), "-f", "url="+url)
	if err != nil {
		return err
	}
	type actor struct{ Login, AvatarURL string }
	type activities struct{ Nodes []struct{ Author actor } }
	var reply struct {
		Data struct {
			Resource *struct {
				Author            actor
				Comments, Reviews activities
				Related           struct{ Nodes []protocol.GitHubReference }
				TimelineItems     struct {
					Nodes []struct {
						protocol.GitHubEvent
						Actor actor
					}
				}
			}
		}
	}
	if err = json.Unmarshal(b, &reply); err != nil {
		return err
	}
	res := reply.Data.Resource
	if res == nil {
		return panelError("无法加载 GitHub 活动")
	}
	seen := map[string]bool{}
	add := func(ref protocol.GitHubReference, closing bool) {
		u, err := protocol.GitHubURL(ref.URL)
		if err != nil || seen[u] || strings.Contains(u, "/pull/") == strings.Contains(url, "/pull/") {
			return
		}
		seen[u] = true
		ref.URL = u
		ref.Closing = closing
		v.Related = append(v.Related, ref)
	}
	for _, ref := range res.Related.Nodes {
		add(ref, true)
	}
	avatars := map[string]string{}
	var ordered []string
	collect := func(a actor) {
		if a.Login != "" && strings.HasPrefix(a.AvatarURL, "https://avatars.githubusercontent.com/") {
			if _, seen := avatars[a.AvatarURL]; !seen {
				ordered = append(ordered, a.AvatarURL)
			}
			avatars[a.AvatarURL] = a.Login
		}
	}
	collect(res.Author)
	for _, activity := range slices.Concat(res.Comments.Nodes, res.Reviews.Nodes) {
		collect(activity.Author)
	}
	for _, node := range res.TimelineItems.Nodes {
		event := node.GitHubEvent
		event.Actor.Login = node.Actor.Login
		if event.Kind == "CrossReferencedEvent" {
			u, err := protocol.GitHubURL(event.Source.URL)
			if err != nil {
				continue
			}
			event.Source.URL = u
			add(event.Source, event.WillCloseTarget)
		}
		collect(node.Actor)
		v.Events = append(v.Events, event)
	}
	v.AvatarKeys = make(map[string]string, len(avatars))
	return c.loadAvatars(ctx, r, ordered, func(u, key string) { v.AvatarKeys[avatars[u]] = key })
}
