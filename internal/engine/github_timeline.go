package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/XGrin/Shoal/internal/protocol"
)

// The CLI view fields omit cross-references and assignment history.
func timelineQuery(pr bool) string {
	kind, related, source := "Issue", "closedByPullRequestsReferences", "PullRequest"
	extraType, extraFields := "", ""
	if pr {
		kind, related, source = "PullRequest", "closingIssuesReferences", "Issue"
		extraType = ",MERGED_EVENT"
		extraFields = "... on MergedEvent {actor{login} createdAt}"
	}
	return fmt.Sprintf(`query($url:URI!){
 resource(url:$url){
 ... on %s {
 author{avatarUrl(size:40)}
 related:%s(first:50){nodes{title url state}}
 timelineItems(last:100,itemTypes:[CROSS_REFERENCED_EVENT,ASSIGNED_EVENT,UNASSIGNED_EVENT,CLOSED_EVENT,REOPENED_EVENT%s]){
 nodes{
 kind:__typename
 ... on CrossReferencedEvent {actor{login} createdAt willCloseTarget source{... on %s{url title state}}}
 ... on AssignedEvent {actor{login} createdAt assignee{... on User{login}}}
 ... on UnassignedEvent {actor{login} createdAt assignee{... on User{login}}}
 ... on ClosedEvent {actor{login} createdAt}
 ... on ReopenedEvent {actor{login} createdAt}
 %s
 }
 }
 }
 }
}`, kind, related, extraType, source, extraFields)
}

func githubTimeline(ctx context.Context, url string, v *protocol.GitHubItem) error {
	b, err := runGH(ctx, "", "api", "graphql", "-f", "query="+timelineQuery(strings.Contains(url, "/pull/")), "-f", "url="+url)
	if err != nil {
		return err
	}
	var reply struct {
		Data struct {
			Resource *struct {
				Author        struct{ AvatarURL string }
				Related       struct{ Nodes []protocol.GitHubReference }
				TimelineItems struct{ Nodes []protocol.GitHubEvent }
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
	for _, event := range res.TimelineItems.Nodes {
		if event.Kind == "CrossReferencedEvent" {
			u, err := protocol.GitHubURL(event.Source.URL)
			if err != nil {
				continue
			}
			event.Source.URL = u
			add(event.Source, event.WillCloseTarget)
		}
		v.Events = append(v.Events, event)
	}
	if u := res.Author.AvatarURL; strings.HasPrefix(u, "https://avatars.githubusercontent.com/") {
		v.AuthorAvatar, err = githubAvatar(ctx, u)
		if err != nil {
			return panelError("GitHub 作者头像加载失败")
		}
	}
	return nil
}
