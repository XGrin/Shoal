package ui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

type gitJourneyState uint8

const (
	journeyLoading gitJourneyState = iota
	journeyDetached
	journeyNoRemote
	journeyConflict
	journeyDiverged
	journeyUncommitted
	journeyToPull
	journeyUnpushed
	journeyPushed
	journeyPRChecksFailed
	journeyPRChecksPending
	journeyPRConflict
	journeyPRDraft
	journeyMergeable
	journeyMerged
	journeySynced
)

type gitJourneyTone uint8

const (
	journeyToneNeutral gitJourneyTone = iota
	journeyTonePrimary
	journeyToneInfo
	journeyToneWarn
	journeyToneDanger
	journeyToneSuccess
	journeyToneAccent
)

type gitJourneyActionKind uint8

const (
	journeyActNone gitJourneyActionKind = iota
	journeyActCommit
	journeyActPush
	journeyActPull
	journeyActCreatePR
	journeyActAskAgentConflict
	journeyActAskAgentRebase
	journeyActAskAgentFixChecks
	journeyActMergeOnGitHub
	journeyActOpenPR
	journeyActSwitchDefault
	journeyActNewBranch
)

type sidebarJourneyKind uint8

const (
	sideMarkNone sidebarJourneyKind = iota
	sideMarkPRFailed
	sideMarkPRPending
	sideMarkPRDraft
	sideMarkPRMergeable
	sideMarkPRMerged
)

type gitJourneyAction struct {
	Kind          gitJourneyActionKind
	Label         string
	UsesAgent     bool
	Branch        string
	Remote        string
	Upstream      string
	DefaultBranch string
	PRURL         string
	PRNumber      int
	ConflictPaths []string
	FailedChecks  []string
}

// gitJourneySnapshot is the single source of truth for the Git Changes panel
// context strip, bottom sync micro-bar, sidebar PR indicator, and next-step CTA.
type gitJourneySnapshot struct {
	State           gitJourneyState
	Tone            gitJourneyTone
	SidebarKind     sidebarJourneyKind
	SidebarBadge    string
	StripTitle      string
	StripSubtitle   string
	Summary         string
	HighlightSuffix string
	NextAction      gitJourneyAction
	PR              *protocol.BranchPRSummary
	PRProbeState    string
	LastFetchedAt   int64
	Branch          string
	DefaultBranch   string
	Upstream        string
	Remote          string
	GitHubOrigin    string
	HasRemote       bool
	PRUnavailable   bool
	OnDefaultBranch bool
	Ahead           int
	Behind          int
	CanPublish      bool
	Conflicts       int
}

// isDefaultRepoBranch reports whether the repository is currently checked out
// on its default branch (falling back to main/master when DefaultBranch is unset).
func isDefaultRepoBranch(st *protocol.RepositoryResult) bool {
	if st == nil || st.Detached || st.Branch == "" {
		return false
	}
	def := st.DefaultBranch
	if def == "" && st.BaseBranch != "" {
		def = normalizeBaseShortName(st.BaseBranch, st.Remote)
	}
	if def != "" {
		return st.Branch == def
	}
	return st.Branch == "main" || st.Branch == "master"
}

// computeGitJourney evaluates repository status and optional PR metadata into a
// deterministic snapshot. Precedence for coexisting conditions:
// Conflict > Diverged > Uncommitted > ToPull > Unpushed > PR(Merged/Conflict/Failed/Pending/Draft/Mergeable) > Pushed > Synced.
func computeGitJourney(st *protocol.RepositoryResult, pr *protocol.BranchPRSummary, prProbeState string, lang Lang) gitJourneySnapshot {
	tr := func(zh, en string) string {
		if lang == LangZH {
			return zh
		}
		return en
	}
	if st == nil {
		return gitJourneySnapshot{State: journeyLoading, Tone: journeyToneNeutral}
	}

	if pr == nil && st.BranchPR != nil {
		pr = st.BranchPR
	}
	if prProbeState == "" && st.PRProbeState != "" {
		prProbeState = st.PRProbeState
	}

	remote := st.Remote
	if remote == "" {
		remote = "origin"
	}
	hasRemote := st.Remote != "" || st.Upstream != ""
	upstreamRef := st.Upstream
	if upstreamRef == "" && st.Branch != "" && hasRemote {
		upstreamRef = remote + "/" + st.Branch
	}

	conflicts := st.Conflicts
	var conflictPaths []string
	uncommitted := 0
	for _, c := range st.Changes {
		if c.Status == "U" {
			conflictPaths = append(conflictPaths, c.Path)
			continue
		}
		uncommitted++
	}
	if conflicts == 0 {
		conflicts = len(conflictPaths)
	}

	ahead := st.Ahead
	behind := st.Behind
	defaultBranch := st.DefaultBranch
	if defaultBranch == "" && st.BaseBranch != "" {
		defaultBranch = normalizeBaseShortName(st.BaseBranch, st.Remote)
	}
	onDefaultBranch := isDefaultRepoBranch(st)

	snap := gitJourneySnapshot{
		PR:              pr,
		PRProbeState:    prProbeState,
		LastFetchedAt:   st.LastFetchedAt,
		Branch:          st.Branch,
		DefaultBranch:   defaultBranch,
		Upstream:        upstreamRef,
		Remote:          remote,
		GitHubOrigin:    st.GitHubOrigin,
		HasRemote:       hasRemote,
		PRUnavailable:   prProbeState == "unavailable" && pr == nil,
		OnDefaultBranch: onDefaultBranch,
		Ahead:           ahead,
		Behind:          behind,
		CanPublish:      st.CanPublish,
		Conflicts:       conflicts,
	}

	switch {
	case st.Detached:
		snap.State = journeyDetached
		snap.Tone = journeyToneWarn
		snap.StripTitle = tr("分离头指针", "Detached HEAD")
		snap.StripSubtitle = tr("新建分支以保存并推送更改", "Create a branch to commit and push")
		snap.Summary = snap.StripSubtitle
		snap.NextAction = gitJourneyAction{
			Kind:  journeyActNewBranch,
			Label: tr("新建分支", "New branch"),
		}

	case conflicts > 0:
		snap.State = journeyConflict
		snap.Tone = journeyToneDanger
		snap.StripTitle = tr(fmt.Sprintf("%d 个文件存在冲突", conflicts), fmt.Sprintf("%s detected", gitPlural(conflicts, "merge conflict", "merge conflicts")))
		snap.StripSubtitle = tr("Shoal 不替你合并 · 点击交由 Agent 解决", "Shoal does not merge for you · Ask Agent to resolve")
		snap.Summary = snap.StripSubtitle
		snap.NextAction = gitJourneyAction{
			Kind:          journeyActAskAgentConflict,
			Label:         tr("让 Agent 解决冲突", "Ask Agent to resolve conflicts"),
			UsesAgent:     true,
			Branch:        st.Branch,
			ConflictPaths: conflictPaths,
		}

	case ahead > 0 && behind > 0:
		snap.State = journeyDiverged
		snap.Tone = journeyToneWarn
		snap.StripTitle = tr(fmt.Sprintf("分支已分叉（↑%d ↓%d）", ahead, behind), fmt.Sprintf("Diverged (↑%d ↓%d)", ahead, behind))
		snap.StripSubtitle = tr(
			fmt.Sprintf("与 %s 存在分叉提交", upstreamRef),
			fmt.Sprintf("Diverged from %s", upstreamRef),
		)
		snap.Summary = tr(
			fmt.Sprintf("与 %s 分叉：%d 待推 %d 待拉", remote, ahead, behind),
			fmt.Sprintf("Diverged from %s: %d ahead, %d behind", remote, ahead, behind),
		)
		snap.NextAction = gitJourneyAction{
			Kind:      journeyActAskAgentRebase,
			Label:     tr("让 Agent 变基", "Ask Agent to rebase"),
			UsesAgent: true,
			Branch:    st.Branch,
			Upstream:  upstreamRef,
		}

	case uncommitted > 0:
		snap.State = journeyUncommitted
		snap.Tone = journeyTonePrimary
		snap.Summary = tr(
			fmt.Sprintf("%s 有 %d 个未提交的更改", st.Branch, uncommitted),
			fmt.Sprintf("%s on %s", gitPlural(uncommitted, "uncommitted change", "uncommitted changes"), st.Branch),
		)
		snap.NextAction = gitJourneyAction{
			Kind:   journeyActCommit,
			Label:  tr(fmt.Sprintf("提交 %d 个更改", uncommitted), fmt.Sprintf("Commit %s", gitPlural(uncommitted, "change", "changes"))),
			Branch: st.Branch,
		}

	case behind > 0:
		snap.State = journeyToPull
		snap.Tone = journeyToneWarn
		snap.StripTitle = tr(fmt.Sprintf("%d 个提交待拉取", behind), fmt.Sprintf("%s to pull", gitPlural(behind, "commit", "commits")))
		snap.StripSubtitle = tr(
			fmt.Sprintf("落后 %s", upstreamRef),
			fmt.Sprintf("Behind %s", upstreamRef),
		)
		snap.Summary = tr(
			fmt.Sprintf("落后 %s %d 个提交", upstreamRef, behind),
			fmt.Sprintf("%s behind %s", gitPlural(behind, "commit", "commits"), upstreamRef),
		)
		snap.NextAction = gitJourneyAction{
			Kind:     journeyActPull,
			Label:    tr("拉取", "Pull"),
			Branch:   st.Branch,
			Remote:   remote,
			Upstream: upstreamRef,
		}

	case ahead > 0 || st.CanPublish:
		snap.State = journeyUnpushed
		snap.Tone = journeyTonePrimary
		if ahead > 0 {
			snap.StripTitle = tr(fmt.Sprintf("%d 个提交待推送", ahead), fmt.Sprintf("%s to push", gitPlural(ahead, "commit", "commits")))
			snap.StripSubtitle = fmt.Sprintf("%s → %s", st.Branch, remote)
			snap.Summary = tr(
				fmt.Sprintf("领先 %s %d 个提交", upstreamRef, ahead),
				fmt.Sprintf("%s ahead of %s", gitPlural(ahead, "commit", "commits"), upstreamRef),
			)
			snap.NextAction = gitJourneyAction{
				Kind:   journeyActPush,
				Label:  tr("推送", "Push"),
				Branch: st.Branch,
				Remote: remote,
			}
		} else {
			snap.StripTitle = tr("分支尚未发布", "Branch not published")
			snap.StripSubtitle = fmt.Sprintf("%s → %s", st.Branch, remote)
			snap.Summary = tr(
				fmt.Sprintf("分支 %s 尚未发布到 %s", st.Branch, remote),
				fmt.Sprintf("Branch %s not yet published to %s", st.Branch, remote),
			)
			snap.NextAction = gitJourneyAction{
				Kind:   journeyActPush,
				Label:  tr("发布分支", "Publish branch"),
				Branch: st.Branch,
				Remote: remote,
			}
		}

	case !hasRemote:
		snap.State = journeyNoRemote
		snap.Tone = journeyToneNeutral
		snap.Summary = tr("仅本地 · 未配置远端", "Local only · No remote")

	case pr != nil && pr.State == "MERGED":
		snap.State = journeyMerged
		snap.Tone = journeyToneAccent
		snap.SidebarKind = sideMarkPRMerged
		snap.SidebarBadge = tr(fmt.Sprintf("PR #%d 已合并", pr.Number), fmt.Sprintf("PR #%d merged", pr.Number))
		snap.StripTitle = snap.SidebarBadge
		if defaultBranch != "" && !onDefaultBranch {
			snap.StripSubtitle = tr(fmt.Sprintf("已合入 %s", defaultBranch), fmt.Sprintf("Merged into %s", defaultBranch))
			snap.Summary = tr(
				fmt.Sprintf("PR #%d 已合入 %s", pr.Number, defaultBranch),
				fmt.Sprintf("PR #%d merged into %s", pr.Number, defaultBranch),
			)
			snap.NextAction = gitJourneyAction{
				Kind:          journeyActSwitchDefault,
				Label:         tr(fmt.Sprintf("切回 %s", defaultBranch), fmt.Sprintf("Switch to %s", defaultBranch)),
				DefaultBranch: defaultBranch,
				PRURL:         pr.URL,
				PRNumber:      pr.Number,
			}
		} else {
			snap.StripSubtitle = tr("已在 GitHub 合并", "Merged on GitHub")
			snap.Summary = snap.SidebarBadge
			snap.NextAction = gitJourneyAction{
				Kind:     journeyActOpenPR,
				Label:    tr("查看 PR", "View PR"),
				PRURL:    pr.URL,
				PRNumber: pr.Number,
			}
		}

	case pr != nil && pr.State == "OPEN" && pr.Mergeable == "CONFLICTING":
		snap.State = journeyPRConflict
		snap.Tone = journeyToneDanger
		snap.SidebarKind = sideMarkPRFailed
		snap.SidebarBadge = tr(fmt.Sprintf("PR #%d 存在合并冲突", pr.Number), fmt.Sprintf("PR #%d has merge conflicts", pr.Number))
		snap.StripTitle = snap.SidebarBadge
		snap.StripSubtitle = tr("与目标分支存在合并冲突", "Conflicts with base branch")
		snap.Summary = snap.SidebarBadge
		snap.NextAction = gitJourneyAction{
			Kind:      journeyActAskAgentRebase,
			Label:     tr("让 Agent 变基", "Ask Agent to rebase"),
			UsesAgent: true,
			Branch:    st.Branch,
			Upstream:  defaultBranch,
			PRURL:     pr.URL,
			PRNumber:  pr.Number,
		}

	case pr != nil && pr.State == "OPEN" && pr.ChecksFailed > 0:
		snap.State = journeyPRChecksFailed
		snap.Tone = journeyToneDanger
		snap.SidebarKind = sideMarkPRFailed
		snap.SidebarBadge = tr(
			fmt.Sprintf("PR #%d · %d 项检查失败", pr.Number, pr.ChecksFailed),
			fmt.Sprintf("PR #%d · %d checks failed", pr.Number, pr.ChecksFailed),
		)
		snap.StripTitle = tr(fmt.Sprintf("PR #%d 检查失败", pr.Number), fmt.Sprintf("PR #%d checks failed", pr.Number))
		baseSummary := tr(
			fmt.Sprintf("检查 %d/%d 通过", pr.ChecksPassed, pr.ChecksTotal),
			fmt.Sprintf("%d/%d checks passed", pr.ChecksPassed, pr.ChecksTotal),
		)
		if len(pr.FailedChecks) > 0 {
			failedList := strings.Join(pr.FailedChecks[:min(2, len(pr.FailedChecks))], ", ")
			snap.StripSubtitle = failedList
			snap.Summary = baseSummary
			snap.HighlightSuffix = tr(
				fmt.Sprintf("%s 失败", failedList),
				fmt.Sprintf("%s failed", failedList),
			)
		} else {
			snap.StripSubtitle = baseSummary
			snap.Summary = baseSummary
		}
		snap.NextAction = gitJourneyAction{
			Kind:         journeyActAskAgentFixChecks,
			Label:        tr("让 Agent 修复", "Ask Agent to fix"),
			UsesAgent:    true,
			Branch:       st.Branch,
			PRURL:        pr.URL,
			PRNumber:     pr.Number,
			FailedChecks: pr.FailedChecks,
		}

	case pr != nil && pr.State == "OPEN" && pr.ChecksPending > 0:
		snap.State = journeyPRChecksPending
		snap.Tone = journeyToneInfo
		snap.SidebarKind = sideMarkPRPending
		snap.SidebarBadge = tr(
			fmt.Sprintf("PR #%d · 检查进行中 (%d/%d)", pr.Number, pr.ChecksPassed, pr.ChecksTotal),
			fmt.Sprintf("PR #%d · checks running (%d/%d)", pr.Number, pr.ChecksPassed, pr.ChecksTotal),
		)
		snap.StripTitle = tr(
			fmt.Sprintf("PR #%d 检查中 (%d/%d)", pr.Number, pr.ChecksPassed, pr.ChecksTotal),
			fmt.Sprintf("PR #%d checks (%d/%d)", pr.Number, pr.ChecksPassed, pr.ChecksTotal),
		)
		snap.StripSubtitle = tr(
			fmt.Sprintf("%d 项检查进行中", pr.ChecksPending),
			fmt.Sprintf("%s running", gitPlural(pr.ChecksPending, "check", "checks")),
		)
		snap.Summary = snap.SidebarBadge
		snap.NextAction = gitJourneyAction{
			Kind:     journeyActOpenPR,
			Label:    tr("查看 PR", "View PR"),
			PRURL:    pr.URL,
			PRNumber: pr.Number,
		}

	case pr != nil && pr.State == "OPEN" && pr.IsDraft:
		snap.State = journeyPRDraft
		snap.Tone = journeyToneNeutral
		snap.SidebarKind = sideMarkPRDraft
		snap.SidebarBadge = tr(fmt.Sprintf("PR #%d 草稿", pr.Number), fmt.Sprintf("PR #%d draft", pr.Number))
		snap.StripTitle = snap.SidebarBadge
		snap.StripSubtitle = tr("可在 GitHub 标记就绪", "Mark ready for review on GitHub")
		snap.Summary = snap.SidebarBadge
		snap.NextAction = gitJourneyAction{
			Kind:     journeyActOpenPR,
			Label:    tr("查看 PR", "View PR"),
			PRURL:    pr.URL,
			PRNumber: pr.Number,
		}

	case pr != nil && pr.State == "OPEN":
		snap.State = journeyMergeable
		snap.Tone = journeyToneSuccess
		snap.SidebarKind = sideMarkPRMergeable
		snap.SidebarBadge = tr(fmt.Sprintf("PR #%d 可合并", pr.Number), fmt.Sprintf("PR #%d ready to merge", pr.Number))
		snap.StripTitle = snap.SidebarBadge
		var parts []string
		if pr.ChecksTotal > 0 {
			parts = append(parts, tr(
				fmt.Sprintf("全部 %d 项检查通过", pr.ChecksTotal),
				fmt.Sprintf("All %d checks passed", pr.ChecksTotal),
			))
		}
		parts = append(parts, tr("无冲突", "No conflicts"))
		snap.StripSubtitle = strings.Join(parts, " · ")
		snap.Summary = snap.SidebarBadge
		snap.NextAction = gitJourneyAction{
			Kind:          journeyActMergeOnGitHub,
			Label:         tr("在 GitHub 合并", "Merge on GitHub"),
			PRURL:         pr.URL,
			PRNumber:      pr.Number,
			DefaultBranch: defaultBranch,
		}

	case !onDefaultBranch:
		snap.State = journeyPushed
		snap.Tone = journeyToneSuccess
		if upstreamRef != "" {
			snap.Summary = tr(fmt.Sprintf("与 %s 已同步", upstreamRef), fmt.Sprintf("Synced with %s", upstreamRef))
		} else {
			snap.Summary = tr("已推送", "Pushed")
		}
		snap.NextAction = gitJourneyAction{
			Kind:          journeyActCreatePR,
			Label:         tr("创建 PR", "Create PR"),
			Branch:        st.Branch,
			DefaultBranch: defaultBranch,
		}

	default:
		snap.State = journeySynced
		snap.Tone = journeyToneSuccess
		if upstreamRef != "" {
			snap.Summary = tr(fmt.Sprintf("与 %s 已同步", upstreamRef), fmt.Sprintf("Synced with %s", upstreamRef))
		} else {
			snap.Summary = tr("工作区干净", "Working tree clean")
		}
	}

	return snap
}

func formatLastFetchedLabel(ts int64, now time.Time, lang Lang, compact bool) string {
	if ts <= 0 {
		return ""
	}
	rel := relativeTimeLabel(ts, "", now, lang, false)
	if rel == "" {
		return ""
	}
	if compact {
		return rel
	}
	if lang == LangZH {
		return rel
	}
	if rel == "now" {
		return "just now"
	}
	return rel + " ago"
}

func journeyStripColors(tone gitJourneyTone) (iconCol, bg, border, dot s.Color) {
	switch tone {
	case journeyToneDanger:
		return s.Palette.Danger, colDangerWash, colDangerBorder, s.Palette.Danger
	case journeyToneWarn:
		return s.Palette.Warning, colWarnWash, s.Palette.Warning.Alpha(0.24), s.Palette.Warning
	case journeyToneSuccess:
		return s.Palette.Success, colCanvasSubtle, colHairline, s.Palette.Success
	case journeyToneAccent:
		return colAccentTint, colCanvasSubtle, colHairline, colAccentTint
	case journeyToneInfo:
		return colSpinner, colCanvasSubtle, colHairline, colSpinner
	default:
		return colTextSecondary, colCanvasSubtle, colHairline, colTextTertiary
	}
}

func journeyStateIcon(snap gitJourneySnapshot) *myui.SVG {
	switch snap.State {
	case journeyConflict, journeyPRConflict, journeyDetached:
		return icAlert
	case journeyDiverged:
		return icGitBranch
	case journeyUncommitted:
		return icPencil
	case journeyToPull:
		return icArrowDown
	case journeyUnpushed:
		return icArrowUp
	case journeyPRChecksFailed:
		return icStatusFailed
	case journeyPRChecksPending:
		return icClock
	case journeyPRDraft:
		return pullDraftIcon
	case journeyMergeable:
		return icCheck
	case journeyMerged:
		return pullMergedIcon
	case journeyPushed, journeySynced:
		return icCheck
	default:
		return icGitBranch
	}
}

func (p *workspacePanel) hasRepositoryJourneyFeature() bool {
	h := p.hostByIDPeek(p.host)
	if h.ID == "" {
		return true
	}
	return slices.Contains(h.Features, protocol.FeatureRepositoryJourney)
}

func (p *workspacePanel) askAgentFixFailedChecks(branch string, pr *protocol.BranchPRSummary) {
	var prompt strings.Builder
	if p.panelTarget.lang == LangEN {
		fmt.Fprintf(&prompt, "The CI checks on PR #%d (branch %q) are failing.", pr.Number, branch)
		if pr.URL != "" {
			fmt.Fprintf(&prompt, " PR: %s.", pr.URL)
		}
		if len(pr.FailedChecks) > 0 {
			fmt.Fprintf(&prompt, " Failing checks: %s.", strings.Join(pr.FailedChecks, ", "))
		}
		prompt.WriteString(" Please inspect the failure logs, fix the root cause, verify the relevant build/tests pass locally, and do not push automatically.")
	} else {
		fmt.Fprintf(&prompt, "当前分支 %q 的 PR #%d 存在失败的检查。", branch, pr.Number)
		if pr.URL != "" {
			fmt.Fprintf(&prompt, " PR 链接：%s。", pr.URL)
		}
		if len(pr.FailedChecks) > 0 {
			fmt.Fprintf(&prompt, " 失败项：%s。", strings.Join(pr.FailedChecks, "、"))
		}
		prompt.WriteString(" 请帮我排查失败日志并修复根因，在本地验证相关构建和测试通过，不要自动推送。")
	}
	p.dispatchAgentGitPrompt(
		prompt.String(),
		fmt.Sprintf("已请 Agent 修复 PR #%d 失败的检查", pr.Number),
		fmt.Sprintf("Asked Agent to fix failing checks on PR #%d", pr.Number),
	)
}

func (p *workspacePanel) executeJourneyAction(
	act gitJourneyAction,
	g *panelGitState,
	runAction func(protocol.RepositoryRequest, func()),
	push func(),
	openNewBranch func(),
) {
	switch act.Kind {
	case journeyActCommit:
		g.requestCommitDialog(commitModeCommit, nil)
	case journeyActPush:
		push()
	case journeyActPull:
		runAction(protocol.RepositoryRequest{Action: "pull"}, func() {
			if p.mounted {
				p.notifyToast(p.tr("已拉取最新提交", "Pulled latest changes"), "info")
			}
		})
	case journeyActCreatePR:
		g.requestCommitDialog(commitModePR, nil)
	case journeyActAskAgentConflict:
		p.askAgentResolveConflicts(act.ConflictPaths)
	case journeyActAskAgentRebase:
		p.askAgentResolveDivergence(act.Branch, act.Upstream)
	case journeyActAskAgentFixChecks:
		pr := p.state.branchPR.Peek()
		if pr == nil {
			pr = &protocol.BranchPRSummary{
				Number:       act.PRNumber,
				URL:          act.PRURL,
				FailedChecks: act.FailedChecks,
			}
		}
		p.askAgentFixFailedChecks(act.Branch, pr)
	case journeyActMergeOnGitHub:
		if act.PRURL == "" {
			return
		}
		p.ctx.OpenURLThen(act.PRURL, func(err error) {
			if err != nil && p.mounted {
				p.notifyToast(p.tr("无法打开 GitHub 链接", "Unable to open GitHub URL"), "error")
			}
		})
	case journeyActOpenPR:
		if act.PRURL != "" {
			p.state.openGitHub(act.PRURL)
		}
	case journeyActSwitchDefault:
		if act.DefaultBranch == "" {
			return
		}
		target := act.DefaultBranch
		runAction(protocol.RepositoryRequest{Action: "switch", Branch: target}, func() {
			if p.mounted {
				p.notifyToast(fmt.Sprintf(p.tr("已切回 %s", "Switched to %s"), target), "info")
			}
		})
	case journeyActNewBranch:
		if openNewBranch != nil {
			openNewBranch()
		}
	}
}

func (p *workspacePanel) agentRunningForJourney() bool {
	if p.parent == "" {
		return false
	}
	sess := p.focusedConversation().activeSess.Get()
	if sess.ID != p.parent || sess.HostID != p.host {
		return false
	}
	return sess.State != client.SessionIdle || sess.ActiveTurnID != ""
}

func shouldShowContextStrip(snap gitJourneySnapshot) bool {
	switch snap.State {
	case journeyConflict, journeyDiverged, journeyDetached, journeyToPull,
		journeyUnpushed, journeyPRChecksFailed, journeyPRConflict,
		journeyPRChecksPending, journeyPRDraft, journeyMergeable, journeyMerged:
		return snap.StripTitle != ""
	default:
		return false
	}
}

// renderGitContextStrip renders a single restrained Linear × macOS context strip
// above the Changes content only for actionable sync states (ahead/unpublished/behind)
// and blocking alerts (conflict/diverged/PR checks failed). Clean synced and normal
// uncommitted states render nothing here.
func (p *workspacePanel) renderGitContextStrip(
	g *panelGitState,
	runAction func(protocol.RepositoryRequest, func()),
	push func(),
	openNewBranch func(),
) {
	myui.Dynamic(func() {
		st := g.status.Get()
		if st == nil {
			return
		}
		pr := p.state.branchPR.Get()
		prProbe := p.state.prProbeState.Get()
		fetchedAt := p.state.lastFetchedAt.Get()
		_ = p.state.journeyClock.Get()

		snap := computeGitJourney(st, pr, prProbe, p.panelTarget.lang)
		snap.LastFetchedAt = max(st.LastFetchedAt, fetchedAt)
		if !shouldShowContextStrip(snap) {
			return
		}

		iconCol, bg, border, _ := journeyStripColors(snap.Tone)
		leadIcon := journeyStateIcon(snap)
		subtitle := snap.StripSubtitle
		if snap.State == journeyPRChecksFailed {
			if fetched := formatLastFetchedLabel(snap.LastFetchedAt, time.Now(), p.panelTarget.lang, false); fetched != "" {
				if subtitle != "" {
					subtitle += " · " + fetched
				} else {
					subtitle = fetched
				}
			}
		}

		btnH := pickerDimension(26, 44)
		act := snap.NextAction
		showAction := act.Kind != journeyActNone && act.Label != "" && (act.Kind != journeyActCreatePR || p.hasRepositoryPRFeature())

		myui.Column().Style(s.Width(s.Fill), s.Padding(8, 10, 0, 10), s.NoShrink(true)).Children(func() {
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween),
				s.Padding(8, 10), s.Gap(8), s.Wrap(true),
				s.Radius(rheaRadiusField),
				s.Background(bg), s.BorderWidth(1), s.BorderColor(border),
				s.NoShrink(true),
			).Children(func() {
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Grow(1), s.MinWidth(140)).Children(func() {
					glyph(leadIcon, 14, iconCol)
					myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
						myui.Text(snap.StripTitle).Style(
							s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.MaxLines(1),
						)
						if subtitle != "" {
							myui.Text(subtitle).Style(
								s.FontSize(11), s.TextColor(colTextSecondary), s.MaxLines(1),
							)
						}
					})
				})
				if showAction {
					disabled := func() bool {
						if g.busy.Get() {
							return true
						}
						if act.UsesAgent && p.agentRunningForJourney() {
							return true
						}
						return false
					}
					tip := func() string {
						if act.UsesAgent && p.agentRunningForJourney() {
							return p.tr("当前 Agent 正在运行，请等待完成或停止后再试", "Agent is running; wait for it to finish or stop it first")
						}
						return act.Label
					}
					btn := sizedActionBtn(act.Label, btnH, false, func() {
						p.executeJourneyAction(act, g, runAction, push, openNewBranch)
					})
					btn.Tooltip(tip).Disabled(disabled)
				}
			})
		})
	})
}

// renderGitSyncFooterBar renders the slim 36 DIP colCanvasSubtle footer bar used
// whenever the Changes panel is clean or blocked by conflicts (replacing the full
// commit form so the workspace stays calm and proportional).
func (p *workspacePanel) renderGitSyncFooterBar(
	g *panelGitState,
	st *protocol.RepositoryResult,
	refreshAll func(),
) {
	pr := p.state.branchPR.Get()
	prProbe := p.state.prProbeState.Get()
	fetchedAt := p.state.lastFetchedAt.Get()
	_ = p.state.journeyClock.Get()

	snap := computeGitJourney(st, pr, prProbe, p.panelTarget.lang)
	snap.LastFetchedAt = max(st.LastFetchedAt, fetchedAt)

	_, _, _, dotCol := journeyStripColors(snap.Tone)
	text := snap.Summary
	if snap.State == journeyConflict {
		text = p.tr("需要处理冲突后方可提交", "Resolve conflicts before committing")
	} else if snap.State == journeySynced || snap.State == journeyPushed {
		if fetched := formatLastFetchedLabel(snap.LastFetchedAt, time.Now(), p.panelTarget.lang, false); fetched != "" && text != "" {
			text += " · " + fetched
		}
	}
	if text == "" {
		text = p.tr("工作区干净", "Working tree clean")
	}
	refreshBusy := func() bool { return g.busy.Get() || g.refreshing.Get() || p.state.prLoading.Get() }

	myui.Row().Style(
		s.Direction(s.Horizontal), s.Width(s.Fill), s.Height(36),
		s.Align(s.Center), s.Justify(s.SpaceBetween),
		s.Padding(0, 12), s.Gap(8), s.NoShrink(true),
	).Children(func() {
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7), s.Grow(1), s.MinWidth(0)).Children(func() {
			statusDot(dotCol, 6)
			myui.Text(text).Style(
				s.FontSize(11.5), s.TextColor(colTextSecondary), s.MaxLines(1), s.MinWidth(0), s.Grow(1),
			)
		})
		iconBtn(icRefresh, p.tr("刷新同步状态", "Refresh sync status"), refreshAll).
			Disabled(refreshBusy).
			Style(s.Width(minTargetSize), s.Height(minTargetSize), s.Radius(rheaRadiusKeycap), s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)))
	})
}

type sidebarJourneyInfo struct {
	kind  sidebarJourneyKind
	label string
	tip   string
}

func (a *App) sidebarJourneySignal(key client.SessionKey) *myui.Signal[sidebarJourneyInfo] {
	if a.sessionJourney == nil {
		a.sessionJourney = make(map[client.SessionKey]*myui.Signal[sidebarJourneyInfo])
	}
	sig, ok := a.sessionJourney[key]
	if !ok {
		sig = myui.NewSignal(sidebarJourneyInfo{})
		a.sessionJourney[key] = sig
	}
	return sig
}

func (a *App) updateSessionJourneyBadge(key client.SessionKey, repoSt *protocol.RepositoryResult, pr *protocol.BranchPRSummary, prProbe string) {
	if key.HostID == "" || key.SessionID == "" || repoSt == nil {
		return
	}
	snap := computeGitJourney(repoSt, pr, prProbe, a.lang.Peek())
	tip := snap.SidebarBadge
	if snap.Summary != "" && snap.Summary != tip {
		if tip != "" {
			tip += " · " + snap.Summary
		} else {
			tip = snap.Summary
		}
	}
	if snap.HighlightSuffix != "" {
		tip += " · " + snap.HighlightSuffix
	}
	a.sidebarJourneySignal(key).Set(sidebarJourneyInfo{
		kind:  snap.SidebarKind,
		label: snap.SidebarBadge,
		tip:   tip,
	})
}

// renderSidebarJourneyMark renders a single restrained PR icon on sidebar rows
// (matching Kettu's PrBadge), keeping non-PR local sync states out of the sidebar.
func renderSidebarJourneyMark(info sidebarJourneyInfo) {
	if info.kind == sideMarkNone {
		return
	}
	switch info.kind {
	case sideMarkPRFailed:
		myui.Row().Style(
			s.Position(s.Relative), s.Width(15), s.Height(15),
			s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		).Role(myui.RoleImage).Label(info.label).Tooltip(info.tip).Children(func() {
			glyph(icPull, 13, colTextSecondary)
			myui.Box().Style(
				s.Position(s.Absolute), s.Top(0), s.Right(0),
				s.Width(5), s.Height(5), s.Radius(2.5),
				s.Background(s.Palette.Danger),
			)
		})
	case sideMarkPRPending:
		myui.Row().Style(
			s.Position(s.Relative), s.Width(15), s.Height(15),
			s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		).Role(myui.RoleImage).Label(info.label).Tooltip(info.tip).Children(func() {
			glyph(icPull, 13, colTextSecondary)
			myui.Box().Style(
				s.Position(s.Absolute), s.Top(0), s.Right(0),
				s.Width(5), s.Height(5), s.Radius(2.5),
				s.Background(s.Palette.Warning),
			)
		})
	case sideMarkPRDraft:
		myui.Row().Style(
			s.Width(15), s.Height(15), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		).Role(myui.RoleImage).Label(info.label).Tooltip(info.tip).Children(func() {
			glyph(pullDraftIcon, 13, colTextTertiary)
		})
	case sideMarkPRMergeable:
		myui.Row().Style(
			s.Width(15), s.Height(15), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		).Role(myui.RoleImage).Label(info.label).Tooltip(info.tip).Children(func() {
			glyph(icPull, 13, s.Palette.Success)
		})
	case sideMarkPRMerged:
		myui.Row().Style(
			s.Width(15), s.Height(15), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		).Role(myui.RoleImage).Label(info.label).Tooltip(info.tip).Children(func() {
			glyph(pullMergedIcon, 13, colAccentTint)
		})
	}
}
