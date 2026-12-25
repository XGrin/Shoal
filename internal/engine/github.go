package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/XGrin/Shoal/internal/protocol"
)

func buildGHPRCreateArgs(baseBranch, headBranch, title, body string, draft bool) ([]string, error) {
	baseBranch = strings.TrimSpace(baseBranch)
	headBranch = strings.TrimSpace(headBranch)
	if baseBranch == "" || strings.HasPrefix(baseBranch, "-") || baseBranch == "@" || baseBranch == "HEAD" {
		return nil, panelError("无效目标分支")
	}
	if headBranch == "" || strings.HasPrefix(headBranch, "-") || headBranch == "@" || headBranch == "HEAD" {
		return nil, panelError("无效源分支")
	}
	if headBranch == baseBranch {
		return nil, panelError(fmt.Sprintf("源分支与目标分支均为 %s，无法直接创建 PR", headBranch))
	}
	title = strings.TrimSpace(title)
	if title == "" || utf8.RuneCountInString(title) > 256 || strings.ContainsAny(title, "\r\n") || strings.IndexFunc(title, unicode.IsControl) >= 0 {
		return nil, panelError("请输入有效的 PR 标题")
	}
	if len(body) > 65536 {
		return nil, panelError("PR 描述过长")
	}
	args := []string{
		"pr", "create",
		"--base", baseBranch,
		"--head", headBranch,
		"--title", title,
		"--body-file", "-",
	}
	if draft {
		args = append(args, "--draft")
	}
	return args, nil
}

func (c *githubHistoryCache) githubRequest(ctx context.Context, p protocol.RepositoryRequest) (r protocol.RepositoryResult, err error) {
	if p.Action == "github.create_pr" {
		args, err := buildGHPRCreateArgs(p.Base, p.Branch, p.Title, p.Body, p.Draft)
		if err != nil {
			return r, err
		}
		out, err := runGHInDir(ctx, p.Checkout, p.Body, args...)
		if err != nil {
			return r, err
		}
		r.Branch = strings.TrimSpace(p.Branch)
		r.BaseBranch = strings.TrimSpace(p.Base)
		r.PullURL, r.PullNumber = parsePullURLAndNumber(string(out))
		return r, nil
	}
	u, err := protocol.GitHubURL(p.GitHubURL)
	if err != nil {
		return r, err
	}
	pr := strings.Contains(u, "/pull/")
	var args []string
	switch p.Action {
	case "github.view":
		item, original, err := readGitHubItem(ctx, u)
		if err != nil {
			return r, err
		}
		r.GitHub = item
		if e := c.githubTimeline(ctx, original, &r); e != nil {
			item.TimelineError = e.Error()
		}
		return r, nil
	case "github.diff":
		if !pr {
			return r, panelError("需要 PR")
		}
		args = []string{"pr", "diff", u, "--color", "never"}
	case "github.comment":
		kind := "issue"
		if pr {
			kind = "pr"
		}
		args = []string{kind, "comment", u, "--body-file", "-"}
	case "github.review":
		if !pr || (p.Scope != "approve" && p.Scope != "request-changes" && p.Scope != "comment") {
			return r, panelError("无效的审查操作")
		}
		args = []string{"pr", "review", u, "--" + p.Scope, "--body-file", "-"}
	default:
		return r, panelError("无效操作")
	}
	write := p.Action == "github.comment" || p.Action == "github.review"
	if write && (strings.TrimSpace(p.Message) == "" || len(p.Message) > 65536) {
		return r, panelError("请填写有效评论")
	}
	input := ""
	if write {
		input = p.Message
	}
	b, err := runGH(ctx, input, args...)
	if err != nil {
		return r, err
	}
	if p.Action == "github.diff" {
		r.After = string(b)
	}
	return r, err
}

func readGitHubItem(ctx context.Context, u string) (*protocol.GitHubItem, string, error) {
	pr := strings.Contains(u, "/pull/")
	kind := "issue"
	fields := "url,title,body,author,state,createdAt,labels,comments,assignees"
	if pr {
		kind = "pr"
		fields += ",isDraft,headRefName,baseRefName,changedFiles,additions,deletions,reviews,statusCheckRollup,mergedAt,mergedBy"
	} else {
		fields += ",closedAt,stateReason"
	}
	b, err := runGH(ctx, "", kind, "view", u, "--json", fields)
	if err != nil {
		return nil, "", err
	}
	var detail struct {
		protocol.GitHubItem
		URL string
	}
	if err := json.Unmarshal(b, &detail); err != nil {
		return nil, "", panelError("无法解析 GitHub 详情")
	}
	// GraphQL resource(url:) requires the repository's original casing.
	canonical, err := protocol.GitHubURL(detail.URL)
	if err == nil && canonical != u {
		return nil, "", panelError("GitHub 条目可能已转移，请核对新地址并重新关联：" + canonical)
	}
	if err != nil {
		return nil, "", panelError("GitHub 详情地址与请求不符")
	}
	return &detail.GitHubItem, detail.URL, nil
}

func runGH(ctx context.Context, input string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GH_HOST=github.com", "GH_PAGER=cat", "GH_NO_UPDATE_NOTIFIER=1")
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, panelError("无法启动 GitHub CLI")
	}
	b, readErr := io.ReadAll(io.LimitReader(pipe, panelLimit+1))
	if readErr != nil || len(b) > panelLimit {
		_ = pipe.Close()
		_ = cmd.Wait()
		if readErr != nil {
			return nil, readErr
		}
		return nil, panelError("GitHub 响应超过 1 MB")
	}
	if err = cmd.Wait(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// GraphQL can return valid results alongside errors for inaccessible items.
		return b, panelError("GitHub CLI 请求失败，请检查登录、访问权限和链接")
	}
	return b, nil
}
func githubOrigin(remote string) string {
	raw := strings.TrimSuffix(strings.TrimSpace(remote), ".git")
	for _, prefix := range []string{"https://github.com/", "git@github.com:", "ssh://git@github.com/"} {
		if repo, ok := strings.CutPrefix(raw, prefix); ok {
			u, err := protocol.GitHubURL("https://github.com/" + repo + "/pull/1")
			if err == nil {
				return strings.TrimSuffix(u, "/pull/1")
			}
		}
	}
	return ""
}

// Query by owner and name because resource(url:) is case sensitive and stored
// links are normalized. Only request fields needed by the linked-items list.
func githubLinkedStatuses(ctx context.Context, links []string) ([]protocol.GitHubReference, error) {
	if len(links) == 0 {
		return nil, nil
	}
	var q strings.Builder
	q.WriteString("query {")
	for i, raw := range links {
		u, err := protocol.GitHubURL(raw)
		if err != nil {
			return nil, panelError("无效的 GitHub 关联地址")
		}
		parts := strings.Split(strings.TrimPrefix(u, "https://github.com/"), "/")
		kind, field := "Issue", "stateReason"
		if parts[2] == "pull" {
			kind, field = "PullRequest", "isDraft"
		}
		fmt.Fprintf(&q, " r%d:repository(owner:%q,name:%q){item:issueOrPullRequest(number:%s){... on %s{state %s}}}", i, parts[0], parts[1], parts[3], kind, field)
	}
	q.WriteString("}")
	data, err := runGH(ctx, "", "api", "graphql", "-f", "query="+q.String())
	if err != nil && len(data) == 0 {
		return nil, err
	}
	var reply struct {
		Data   map[string]struct{ Item protocol.GitHubReference }
		Errors []struct{ Type string }
	}
	if json.Unmarshal(data, &reply) != nil || reply.Data == nil {
		return nil, panelError("无法读取 GitHub 关联状态")
	}
	if err != nil && len(reply.Errors) == 0 {
		return nil, err
	}
	for _, problem := range reply.Errors {
		if problem.Type != "NOT_FOUND" {
			return nil, panelError("无法读取 GitHub 关联状态")
		}
	}
	refs := make([]protocol.GitHubReference, 0, len(links))
	for i, u := range links {
		entry, ok := reply.Data[fmt.Sprintf("r%d", i)]
		if !ok {
			return nil, panelError("GitHub 返回的关联状态不完整")
		}
		ref := entry.Item
		if ref.State != "" {
			ref.URL = u
			refs = append(refs, ref)
		}
	}

	return refs, nil
}
