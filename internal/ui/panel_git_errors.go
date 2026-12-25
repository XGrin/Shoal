package ui

import (
	"context"
	"errors"
	"strings"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

type gitErrKind uint8

const (
	gitErrOther gitErrKind = iota
	gitErrRejected
	gitErrDiverged
	gitErrLocalOverwrite
	gitErrAuth
	gitErrRemoteNotFound
	gitErrTimeout
	gitErrBusy
)

type gitFriendlyError struct {
	kind   gitErrKind
	title  string
	detail string
	raw    string
}

type gitOpFailure struct {
	action string
	err    error
	retry  func()
}

// classifyGitError maps raw Git, GitHub CLI, and Engine RPC errors into one of
// the 7 human-readable failure categories while preserving the raw diagnostic
// for optional expansion.
func classifyGitError(err error, lang Lang) gitFriendlyError {
	if err == nil {
		return gitFriendlyError{}
	}
	raw := strings.TrimSpace(err.Error())
	lower := strings.ToLower(raw)
	tr := func(zh, en string) string {
		if lang == LangZH {
			return zh
		}
		return en
	}

	switch {
	case errors.Is(err, client.ErrSessionBusy) ||
		containsAny(lower,
			"index.lock",
			"another git process seems to be running",
			"session already has an active turn",
			"cannot lock ref",
			"unable to create '.git/",
			"unable to create \"",
		) && (strings.Contains(lower, ".lock") || strings.Contains(lower, "active turn") || strings.Contains(lower, "another git process") || strings.Contains(lower, "cannot lock ref")):
		return gitFriendlyError{
			kind:   gitErrBusy,
			title:  tr("正在执行另一操作", "Another operation is running"),
			detail: tr("当前工作树有活动回合或其他 Git 操作正在进行，请稍候重试。", "Another turn or Git operation is active on this checkout. Try again shortly."),
			raw:    raw,
		}

	case errors.Is(err, context.DeadlineExceeded) ||
		containsAny(lower,
			"context deadline exceeded",
			"operation timed out",
			"connection timed out",
			"timed out",
			"i/o timeout",
		):
		return gitFriendlyError{
			kind:   gitErrTimeout,
			title:  tr("耗时过长", "Operation timed out"),
			detail: tr("操作超过等待时间，请检查网络连接或远端服务响应后重试。", "The operation took too long. Check your network connection and try again."),
			raw:    raw,
		}

	case containsAny(lower,
		"not possible to fast-forward",
		"divergent branches",
		"cannot fast-forward",
		"need to specify how to reconcile divergent",
		"have diverged",
	):
		return gitFriendlyError{
			kind:   gitErrDiverged,
			title:  tr("已停止（分支已分叉）", "Stopped (branches diverged)"),
			detail: tr("本地与远端提交历史已分叉，Shoal 不会自动合并。请手动处理或交由 Agent 解决。", "Local and remote histories have diverged. Shoal does not merge automatically—resolve manually or ask the Agent."),
			raw:    raw,
		}

	case containsAny(lower,
		"would be overwritten by",
		"please commit your changes or stash them",
		"untracked working tree files would be overwritten",
		"local changes to the following files would be overwritten",
		"overwritten by merge",
		"overwritten by checkout",
	):
		return gitFriendlyError{
			kind:   gitErrLocalOverwrite,
			title:  tr("本地更改会被覆盖", "Local changes would be overwritten"),
			detail: tr("当前未提交的本地更改会与该操作冲突，已为你中止。请先提交或处理本地更改。", "Uncommitted local changes would be overwritten. Commit or resolve them first."),
			raw:    raw,
		}

	case containsAny(lower,
		"non-fast-forward",
		"fetch first",
		"[rejected]",
		"updates were rejected",
		"failed to push some refs",
	):
		return gitFriendlyError{
			kind:   gitErrRejected,
			title:  tr("推送被拒绝（远端有新提交）", "Push rejected (remote has new commits)"),
			detail: tr("远端分支包含本地尚未拉取的新提交。", "The remote branch contains commits you don't have locally."),
			raw:    raw,
		}

	case containsAny(lower,
		"authentication failed",
		"could not read username",
		"permission denied (publickey)",
		"permission denied",
		"terminal prompts disabled",
		"not logged into",
		"gh auth login",
		"bad credentials",
		"invalid username or token",
		"invalid username or password",
		"http 401",
		"http 403",
		"returned error: 401",
		"returned error: 403",
		"the requested url returned error: 403",
		"access denied",
		"token has expired",
		"gh_token",
	):
		return gitFriendlyError{
			kind:   gitErrAuth,
			title:  tr("无法登录", "Authentication failed"),
			detail: tr("Engine 主机上的 Git 或 GitHub 凭证无效、已过期或尚未登录（如 gh auth login / SSH 密钥）。", "Git or GitHub credentials on the Engine host are missing, expired, or unauthorized (check gh auth login or SSH keys)."),
			raw:    raw,
		}

	case (strings.Contains(lower, "repository") && strings.Contains(lower, "not found")) ||
		containsAny(lower,
			"repository not found",
			"does not appear to be a git repository",
			"could not read from remote",
			"no configured push destination",
			"no git remotes",
			"could not resolve to a repository",
			"no such remote",
			"does not exist",
			"could not resolve host",
			"no upstream branch",
			"remote origin",
			"not a git repository",
			"is not installed on the engine host",
		):
		if strings.Contains(lower, "is not installed on the engine host") {
			return gitFriendlyError{
				kind:   gitErrRemoteNotFound,
				title:  tr("找不到 GitHub CLI", "GitHub CLI not found"),
				detail: tr("Engine 主机未安装 gh CLI，请先在目标主机安装并登录 gh 后重试。", "GitHub CLI (gh) is not installed on the Engine host. Install and authenticate gh there first."),
				raw:    raw,
			}
		}
		return gitFriendlyError{
			kind:   gitErrRemoteNotFound,
			title:  tr("找不到远程", "Remote not found"),
			detail: tr("未配置远程仓库、远端地址不存在，或当前无法解析该远端主机。", "No remote is configured, the remote repository does not exist, or its host could not be resolved."),
			raw:    raw,
		}

	default:
		summary := raw
		if i := strings.IndexByte(summary, '\n'); i >= 0 {
			summary = strings.TrimSpace(summary[:i])
		}
		if summary == "" {
			summary = tr("请检查仓库状态后重试。", "Check repository state and try again.")
		}
		return gitFriendlyError{
			kind:   gitErrOther,
			title:  tr("操作失败", "Operation failed"),
			detail: summary,
			raw:    raw,
		}
	}
}

func containsAny(s string, patterns ...string) bool {
	for _, p := range patterns {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

type gitErrorCardActions struct {
	onRetry            func()
	onPullThenPush     func()
	onAskAgent         func()
	onStashAndContinue func()
	onOpenCommitModal  func()
	onClose            func()
}

func gitErrorActionBtn(label string, primary bool, busy func() bool, onClick func()) myui.Element {
	bg := s.LightDark(s.Hex("#ffffff"), s.Hex("#262626"))
	fg := s.Palette.Text
	edge := colHairlineFirm
	hover := colRowHover
	pressed := s.Pressed(s.Background(colBarPressed))
	if primary {
		bg = colPrimaryBg
		fg = colPrimaryInk
		edge = colPrimaryBg
		hover = colPrimaryHover
		pressed = s.Pressed(s.Opacity(0.82))
	}
	el := myui.Row().Style(
		s.Height(pickerDimension(26, 34)), s.Padding(0, 10), s.Radius(rheaRadiusKeycap+2),
		s.Align(s.Center), s.Justify(s.Center),
		s.Background(bg), s.BorderWidth(1), s.BorderColor(edge),
		s.Hover(s.Background(hover)), pressed,
		s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)),
		s.Cursor(s.CursorPointer), s.NoShrink(true),
	).Focusable().Role(myui.RoleButton).Label(label).Disabled(busy).OnClick(onClick)
	el.Children(func() {
		myui.Text(label).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(fg), s.NoWrap(true))
	})
	return el
}

func renderGitErrorCard(fe gitFriendlyError, lang Lang, busy func() bool, showDetails *myui.Signal[bool], act gitErrorCardActions) {
	tr := func(zh, en string) string {
		if lang == LangZH {
			return zh
		}
		return en
	}
	myui.Column().Style(
		s.Width(s.Fill), s.Padding(11, 12), s.Gap(9),
		s.Radius(rheaRadiusField),
		s.Background(colDangerWash),
		s.BorderWidth(1), s.BorderColor(s.Palette.Danger.Alpha(0.26)),
	).Children(func() {
		myui.Row().Style(s.Width(s.Fill), s.Align(s.Start), s.Gap(8)).Children(func() {
			myui.Row().Style(s.Padding(2, 0, 0, 0), s.NoShrink(true)).Children(func() {
				glyph(icAlert, 15, s.Palette.Danger)
			})
			myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
				myui.Text(fe.title).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
				if fe.detail != "" && fe.detail != fe.title {
					myui.Text(fe.detail).Style(s.FontSize(12), s.LineHeight(1.38), s.TextColor(colTextSecondary))
				}
			})
			if act.onClose != nil {
				iconBtn(icClose, tr("关闭", "Close"), act.onClose).Style(s.Width(22), s.Height(22), s.Radius(rheaRadiusKeycap))
			}
		})

		myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
			switch fe.kind {
			case gitErrRejected:
				if act.onPullThenPush != nil {
					gitErrorActionBtn(tr("先拉取，再推送", "Pull then push"), true, busy, act.onPullThenPush)
				}
			case gitErrDiverged:
				if act.onAskAgent != nil {
					gitErrorActionBtn(tr("让 Agent 解决", "Ask Agent to help"), true, busy, act.onAskAgent)
				}
			case gitErrLocalOverwrite:
				if act.onStashAndContinue != nil {
					gitErrorActionBtn(tr("一键 Stash 并继续", "Stash & continue"), true, busy, act.onStashAndContinue)
				}
				if act.onOpenCommitModal != nil {
					gitErrorActionBtn(tr("先提交更改", "Commit changes"), act.onStashAndContinue == nil, busy, act.onOpenCommitModal)
				}
			}
			if act.onRetry != nil {
				gitErrorActionBtn(tr("重试", "Retry"), false, busy, act.onRetry)
			}
			if fe.raw != "" && showDetails != nil {
				detailLabel := func() string {
					if showDetails.Get() {
						return tr("收起详情", "Hide details")
					}
					return tr("查看详情", "Show details")
				}
				myui.Row().Style(
					s.Height(pickerDimension(26, 34)), s.Padding(0, 8), s.Gap(4), s.Align(s.Center), s.Radius(rheaRadiusKeycap+2),
					s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
					s.Cursor(s.CursorPointer), s.NoShrink(true),
				).Focusable().Role(myui.RoleButton).Label(detailLabel).OnClick(func() {
					showDetails.Update(func(v bool) bool { return !v })
				}).Children(func() {
					myui.Text(detailLabel).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.NoWrap(true))
					foldChevron(showDetails.Get, 10, colTextTertiary)
				})
			}
		})

		if fe.raw != "" && showDetails != nil {
			myui.Show(showDetails.Get, func() {
				myui.Column().Style(
					s.Width(s.Fill), s.Padding(8, 10), s.Radius(rheaRadiusKeycap+2),
					s.Background(colCanvasBg),
					s.BorderWidth(1), s.BorderColor(colHairline),
					collapseRevealMotion(),
				).Children(func() {
					myui.Text(fe.raw).Style(s.Font("monospace"), s.FontSize(11), s.LineHeight(1.4), s.TextColor(colTextSecondary))
				})
			})
		}
	})
}
