package engine

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/XGrin/Shoal/internal/protocol"
)

func githubRequest(ctx context.Context, p protocol.RepositoryRequest) (r protocol.RepositoryResult, err error) {
	u, err := protocol.GitHubURL(p.GitHubURL)
	if err != nil {
		return r, err
	}
	pr := strings.Contains(u, "/pull/")
	kind := "issue"
	fields := "title,body,author,state,createdAt,labels,comments,assignees"
	if pr {
		kind = "pr"
		fields += ",headRefName,baseRefName,additions,deletions,reviews,statusCheckRollup,mergedAt,mergedBy"
	} else {
		fields += ",closedAt,stateReason"
	}
	var args []string
	switch p.Action {
	case "github.view":
		args = []string{kind, "view", u, "--json", fields}
	case "github.diff":
		if !pr {
			return r, panelError("需要 PR")
		}
		args = []string{"pr", "diff", u, "--color", "never"}
	case "github.comment":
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
	if p.Action == "github.view" {
		r.GitHub = &protocol.GitHubItem{}
		err = json.Unmarshal(b, r.GitHub)
		if err == nil {
			if e := githubTimeline(ctx, u, r.GitHub); e != nil {
				r.GitHub.TimelineError = e.Error()
			}
		}
	} else if p.Action == "github.diff" {
		r.After = string(b)
	}
	return r, err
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
		return nil, errors.New("GitHub CLI 请求失败，请检查登录、访问权限和链接")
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
