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

type gitJourneyStageID uint8

const (
	stageUncommitted gitJourneyStageID = iota
	stageConflicts
	stageUnpushed
	stageToPull
	stagePushed
	stagePR
	stageMergeable
	stageMerged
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

type gitJourneyStepStatus uint8

const (
	stepPending gitJourneyStepStatus = iota
	stepActive
	stepDone
	stepWarn
	stepDanger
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

type gitJourneyStep struct {
	ID       gitJourneyStageID
	Label    string
	Status   gitJourneyStepStatus
	Count    int
	HasCount bool
	Active   bool
}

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

// gitJourneySnapshot is the single source of truth for the Git change-to-merge
// journey bar, title bar status chip, sidebar worktree indicator, and next-step CTA.
type gitJourneySnapshot struct {
	State           gitJourneyState
	Tone            gitJourneyTone
	ActiveStage     gitJourneyStageID
	Steps           [8]gitJourneyStep
	TitleBadge      string
	SidebarKind     sidebarJourneyKind
	SidebarBadge    string
	CardBadge       string
	Summary         string
	HighlightSuffix string
	MobileHint      string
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
}

// computeGitJourney evaluates repository status and optional PR metadata into a
// deterministic journey snapshot. Precedence for coexisting conditions:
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
	onDefaultBranch := defaultBranch != "" && st.Branch != "" && st.Branch == defaultBranch

	snap := gitJourneySnapshot{
		PR:            pr,
		PRProbeState:  prProbeState,
		LastFetchedAt: st.LastFetchedAt,
		Branch:        st.Branch,
		DefaultBranch: defaultBranch,
		Upstream:      upstreamRef,
		Remote:        remote,
		GitHubOrigin:  st.GitHubOrigin,
		HasRemote:     hasRemote,
		PRUnavailable: prProbeState == "unavailable" && pr == nil,
	}

	// Build base labels for all 8 stages.
	prStageLabel := "PR"
	if pr != nil && pr.Number > 0 {
		switch {
		case pr.State == "MERGED":
			prStageLabel = fmt.Sprintf("PR #%d", pr.Number)
		case pr.ChecksTotal > 0:
			prStageLabel = fmt.Sprintf("PR #%d · %d/%d", pr.Number, pr.ChecksPassed, pr.ChecksTotal)
		case pr.IsDraft:
			prStageLabel = fmt.Sprintf(tr("PR #%d 草稿", "PR #%d Draft"), pr.Number)
		default:
			prStageLabel = fmt.Sprintf("PR #%d", pr.Number)
		}
	}

	snap.Steps = [8]gitJourneyStep{
		{ID: stageUncommitted, Label: tr(fmt.Sprintf("未提交 %d", uncommitted), fmt.Sprintf("Uncommitted %d", uncommitted)), Count: uncommitted, HasCount: true},
		{ID: stageConflicts, Label: tr(fmt.Sprintf("冲突 %d", conflicts), fmt.Sprintf("Conflicts %d", conflicts)), Count: conflicts, HasCount: true},
		{ID: stageUnpushed, Label: tr(fmt.Sprintf("未推送 %d", ahead), fmt.Sprintf("Unpushed %d", ahead)), Count: ahead, HasCount: true},
		{ID: stageToPull, Label: tr(fmt.Sprintf("待拉取 %d", behind), fmt.Sprintf("To pull %d", behind)), Count: behind, HasCount: true},
		{ID: stagePushed, Label: tr("已推送", "Pushed")},
		{ID: stagePR, Label: prStageLabel},
		{ID: stageMergeable, Label: tr("可合并", "Mergeable")},
		{ID: stageMerged, Label: tr("已合并", "Merged")},
	}

	// Determine state, tone, active stage, copy, sidebar indicator, and single next action.
	switch {
	case st.Detached:
		snap.State = journeyDetached
		snap.Tone = journeyToneWarn
		snap.ActiveStage = stageUncommitted
		snap.TitleBadge = tr("分离头指针", "Detached HEAD")
		snap.CardBadge = tr("分离头指针", "Detached HEAD")
		snap.Summary = tr("当前未在分支上，建议新建分支以保存并推送更改", "Not on a branch. Create a branch to commit and push")
		snap.NextAction = gitJourneyAction{
			Kind:  journeyActNewBranch,
			Label: tr("新建分支", "New branch"),
		}

	case conflicts > 0:
		snap.State = journeyConflict
		snap.Tone = journeyToneDanger
		snap.ActiveStage = stageConflicts
		snap.TitleBadge = tr(fmt.Sprintf("冲突 %d", conflicts), gitPlural(conflicts, "conflict", "conflicts"))
		snap.CardBadge = tr(fmt.Sprintf("发现 %d 个合并冲突", conflicts), fmt.Sprintf("%s detected", gitPlural(conflicts, "merge conflict", "merge conflicts")))
		snap.Summary = tr("存在未解决的合并冲突 · 点击后交由 Agent 处理", "Unresolved merge conflicts · Agent acts only on click")
		snap.MobileHint = tr("Shoal 不会自动合并 · 点击后交由 Agent 解决", "Shoal never merges automatically · Tap to ask Agent")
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
		snap.ActiveStage = stageUnpushed
		snap.TitleBadge = tr(fmt.Sprintf("已分叉 ↑%d ↓%d", ahead, behind), fmt.Sprintf("Diverged ↑%d ↓%d", ahead, behind))
		snap.CardBadge = tr(fmt.Sprintf("已分叉：%d 待推 · %d 待拉", ahead, behind), fmt.Sprintf("Diverged: %d ahead · %d behind", ahead, behind))
		snap.Summary = tr(
			fmt.Sprintf("与 %s 分叉：%d 待推 %d 待拉", remote, ahead, behind),
			fmt.Sprintf("Diverged from %s: %d ahead, %d behind", remote, ahead, behind),
		)
		snap.MobileHint = tr(
			fmt.Sprintf("与 %s 分叉 · 仅在点击后交由 Agent 处理", upstreamRef),
			fmt.Sprintf("Diverged from %s · Agent runs only on tap", upstreamRef),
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
		snap.ActiveStage = stageUncommitted
		snap.TitleBadge = tr(fmt.Sprintf("未提交 %d", uncommitted), fmt.Sprintf("%d uncommitted", uncommitted))
		// Uncommitted files are normal working state; keep sidebar rows calm and uncluttered.
		snap.CardBadge = tr(fmt.Sprintf("未提交 %d 个文件", uncommitted), gitPlural(uncommitted, "uncommitted file", "uncommitted files"))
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
		snap.ActiveStage = stageToPull
		snap.TitleBadge = tr(fmt.Sprintf("↓%d 待拉取", behind), fmt.Sprintf("↓%d to pull", behind))
		snap.CardBadge = tr(fmt.Sprintf("待拉取 %d 个提交", behind), fmt.Sprintf("%s to pull", gitPlural(behind, "commit", "commits")))
		snap.Summary = tr(
			fmt.Sprintf("落后 %s %d 个提交", upstreamRef, behind),
			fmt.Sprintf("%s behind %s", gitPlural(behind, "commit", "commits"), upstreamRef),
		)
		snap.NextAction = gitJourneyAction{
			Kind:     journeyActPull,
			Label:    tr(fmt.Sprintf("从 %s 拉取最新提交", remote), fmt.Sprintf("Pull latest from %s", remote)),
			Branch:   st.Branch,
			Remote:   remote,
			Upstream: upstreamRef,
		}

	case ahead > 0 || st.CanPublish:
		snap.State = journeyUnpushed
		snap.Tone = journeyTonePrimary
		snap.ActiveStage = stageUnpushed
		if ahead > 0 {
			snap.TitleBadge = tr(fmt.Sprintf("↑%d 未推送", ahead), fmt.Sprintf("↑%d unpushed", ahead))
			snap.CardBadge = tr(fmt.Sprintf("↑%d 未推送", ahead), fmt.Sprintf("↑%d unpushed", ahead))
			snap.Summary = tr(
				fmt.Sprintf("领先 %s %d 个提交", remote, ahead),
				fmt.Sprintf("%s ahead of %s", gitPlural(ahead, "commit", "commits"), remote),
			)
			snap.NextAction = gitJourneyAction{
				Kind:   journeyActPush,
				Label:  tr(fmt.Sprintf("推送 %d 个提交到 %s", ahead, remote), fmt.Sprintf("Push %s to %s", gitPlural(ahead, "commit", "commits"), remote)),
				Branch: st.Branch,
				Remote: remote,
			}
		} else {
			snap.TitleBadge = tr("待发布", "Unpublished")
			snap.CardBadge = tr("分支尚未推送到远端", "Branch not yet published")
			snap.Summary = tr(
				fmt.Sprintf("分支 %s 尚未在 %s 上发布", st.Branch, remote),
				fmt.Sprintf("Branch %s has not been published to %s", st.Branch, remote),
			)
			snap.NextAction = gitJourneyAction{
				Kind:   journeyActPush,
				Label:  tr(fmt.Sprintf("推送分支到 %s", remote), fmt.Sprintf("Push branch to %s", remote)),
				Branch: st.Branch,
				Remote: remote,
			}
		}

	case !hasRemote:
		snap.State = journeyNoRemote
		snap.Tone = journeyToneNeutral
		snap.ActiveStage = stagePushed
		snap.TitleBadge = tr("仅本地", "Local only")
		snap.CardBadge = tr("本地仓库 · 未配置远端", "Local repo · No remote")
		snap.Summary = tr("尚未配置远程仓库，提交仅保存在本地", "No remote configured; commits stay local")

	case pr != nil && pr.State == "MERGED":
		snap.State = journeyMerged
		snap.Tone = journeyToneAccent
		snap.ActiveStage = stageMerged
		snap.TitleBadge = tr("已合并", "Merged")
		snap.SidebarKind = sideMarkPRMerged
		snap.SidebarBadge = tr(fmt.Sprintf("PR #%d 已合并", pr.Number), fmt.Sprintf("PR #%d merged", pr.Number))
		snap.CardBadge = tr(fmt.Sprintf("PR #%d 已合并", pr.Number), fmt.Sprintf("PR #%d merged", pr.Number))
		if defaultBranch != "" && !onDefaultBranch {
			snap.Summary = tr(
				fmt.Sprintf("PR #%d 已合入 %s，可切回 %s 继续开发", pr.Number, defaultBranch, defaultBranch),
				fmt.Sprintf("PR #%d merged into %s; switch back to %s", pr.Number, defaultBranch, defaultBranch),
			)
			snap.NextAction = gitJourneyAction{
				Kind:          journeyActSwitchDefault,
				Label:         tr(fmt.Sprintf("切回 %s", defaultBranch), fmt.Sprintf("Switch to %s", defaultBranch)),
				DefaultBranch: defaultBranch,
				PRURL:         pr.URL,
				PRNumber:      pr.Number,
			}
		} else {
			snap.Summary = tr(fmt.Sprintf("PR #%d 已合并", pr.Number), fmt.Sprintf("PR #%d has been merged", pr.Number))
			snap.NextAction = gitJourneyAction{
				Kind:     journeyActOpenPR,
				Label:    tr(fmt.Sprintf("查看 PR #%d", pr.Number), fmt.Sprintf("View PR #%d", pr.Number)),
				PRURL:    pr.URL,
				PRNumber: pr.Number,
			}
		}

	case pr != nil && pr.State == "OPEN" && pr.Mergeable == "CONFLICTING":
		snap.State = journeyPRConflict
		snap.Tone = journeyToneDanger
		snap.ActiveStage = stagePR
		snap.TitleBadge = tr("PR 冲突", "PR conflict")
		snap.SidebarKind = sideMarkPRFailed
		snap.SidebarBadge = tr(fmt.Sprintf("PR #%d 存在合并冲突", pr.Number), fmt.Sprintf("PR #%d has merge conflicts", pr.Number))
		snap.CardBadge = tr(fmt.Sprintf("PR #%d 存在合并冲突", pr.Number), fmt.Sprintf("PR #%d has merge conflicts", pr.Number))
		snap.Summary = tr(
			fmt.Sprintf("PR #%d 与目标分支存在合并冲突", pr.Number),
			fmt.Sprintf("PR #%d has conflicts with the base branch", pr.Number),
		)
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
		snap.ActiveStage = stagePR
		if pr.ChecksTotal > 0 {
			snap.TitleBadge = tr(
				fmt.Sprintf("PR 检查失败 %d/%d", pr.ChecksFailed, pr.ChecksTotal),
				fmt.Sprintf("PR checks failed %d/%d", pr.ChecksFailed, pr.ChecksTotal),
			)
		} else {
			snap.TitleBadge = tr(fmt.Sprintf("PR 检查失败 %d", pr.ChecksFailed), fmt.Sprintf("%d PR checks failed", pr.ChecksFailed))
		}
		snap.SidebarKind = sideMarkPRFailed
		snap.SidebarBadge = tr(
			fmt.Sprintf("PR #%d · %d 项检查失败", pr.Number, pr.ChecksFailed),
			fmt.Sprintf("PR #%d · %d checks failed", pr.Number, pr.ChecksFailed),
		)
		snap.CardBadge = tr(
			fmt.Sprintf("PR #%d · %d 项失败", pr.Number, pr.ChecksFailed),
			fmt.Sprintf("PR #%d · %d failed", pr.Number, pr.ChecksFailed),
		)
		baseSummary := tr(
			fmt.Sprintf("检查 %d/%d 通过", pr.ChecksPassed, pr.ChecksTotal),
			fmt.Sprintf("%d/%d checks passed", pr.ChecksPassed, pr.ChecksTotal),
		)
		if len(pr.FailedChecks) > 0 {
			snap.Summary = baseSummary
			snap.HighlightSuffix = tr(
				fmt.Sprintf("%s 失败", strings.Join(pr.FailedChecks[:min(2, len(pr.FailedChecks))], ", ")),
				fmt.Sprintf("%s failed", strings.Join(pr.FailedChecks[:min(2, len(pr.FailedChecks))], ", ")),
			)
		} else {
			snap.Summary = baseSummary
		}
		snap.NextAction = gitJourneyAction{
			Kind:         journeyActAskAgentFixChecks,
			Label:        tr("让 Agent 修复失败的检查", "Ask Agent to fix failed checks"),
			UsesAgent:    true,
			Branch:       st.Branch,
			PRURL:        pr.URL,
			PRNumber:     pr.Number,
			FailedChecks: pr.FailedChecks,
		}

	case pr != nil && pr.State == "OPEN" && pr.ChecksPending > 0:
		snap.State = journeyPRChecksPending
		snap.Tone = journeyToneInfo
		snap.ActiveStage = stagePR
		snap.TitleBadge = tr(
			fmt.Sprintf("PR 检查中 %d/%d", pr.ChecksPassed, pr.ChecksTotal),
			fmt.Sprintf("PR checks %d/%d", pr.ChecksPassed, pr.ChecksTotal),
		)
		snap.SidebarKind = sideMarkPRPending
		snap.SidebarBadge = tr(
			fmt.Sprintf("PR #%d · 检查进行中 (%d/%d)", pr.Number, pr.ChecksPassed, pr.ChecksTotal),
			fmt.Sprintf("PR #%d · checks running (%d/%d)", pr.Number, pr.ChecksPassed, pr.ChecksTotal),
		)
		snap.CardBadge = tr(
			fmt.Sprintf("PR #%d · 检查进行中 (%d/%d)", pr.Number, pr.ChecksPassed, pr.ChecksTotal),
			fmt.Sprintf("PR #%d · Checks running (%d/%d)", pr.Number, pr.ChecksPassed, pr.ChecksTotal),
		)
		snap.Summary = tr(
			fmt.Sprintf("与 %s 同步 · %d 项检查进行中", upstreamRef, pr.ChecksPending),
			fmt.Sprintf("Synced with %s · %s running", upstreamRef, gitPlural(pr.ChecksPending, "check", "checks")),
		)
		snap.NextAction = gitJourneyAction{
			Kind:     journeyActOpenPR,
			Label:    tr(fmt.Sprintf("查看 PR #%d", pr.Number), fmt.Sprintf("View PR #%d", pr.Number)),
			PRURL:    pr.URL,
			PRNumber: pr.Number,
		}

	case pr != nil && pr.State == "OPEN" && pr.IsDraft:
		snap.State = journeyPRDraft
		snap.Tone = journeyToneNeutral
		snap.ActiveStage = stagePR
		snap.TitleBadge = tr(fmt.Sprintf("PR #%d 草稿", pr.Number), fmt.Sprintf("PR #%d draft", pr.Number))
		snap.SidebarKind = sideMarkPRDraft
		snap.SidebarBadge = tr(fmt.Sprintf("PR #%d 草稿", pr.Number), fmt.Sprintf("PR #%d draft", pr.Number))
		snap.CardBadge = tr(fmt.Sprintf("PR #%d 草稿", pr.Number), fmt.Sprintf("PR #%d draft", pr.Number))
		snap.Summary = tr(
			fmt.Sprintf("PR #%d 当前为草稿状态，准备好后可在 GitHub 标记就绪", pr.Number),
			fmt.Sprintf("PR #%d is a draft; mark ready for review on GitHub", pr.Number),
		)
		snap.NextAction = gitJourneyAction{
			Kind:     journeyActOpenPR,
			Label:    tr(fmt.Sprintf("查看 PR #%d", pr.Number), fmt.Sprintf("View PR #%d", pr.Number)),
			PRURL:    pr.URL,
			PRNumber: pr.Number,
		}

	case pr != nil && pr.State == "OPEN":
		snap.State = journeyMergeable
		snap.Tone = journeyToneSuccess
		snap.ActiveStage = stageMergeable
		snap.TitleBadge = tr("可合并", "Mergeable")
		snap.SidebarKind = sideMarkPRMergeable
		snap.SidebarBadge = tr(fmt.Sprintf("PR #%d 可合并", pr.Number), fmt.Sprintf("PR #%d ready to merge", pr.Number))
		snap.CardBadge = tr(fmt.Sprintf("PR #%d 可合并", pr.Number), fmt.Sprintf("PR #%d ready to merge", pr.Number))
		var parts []string
		if pr.ChecksTotal > 0 {
			parts = append(parts, tr(
				fmt.Sprintf("全部 %d 项检查通过", pr.ChecksTotal),
				fmt.Sprintf("All %d checks passed", pr.ChecksTotal),
			))
		}
		parts = append(parts, tr("无冲突", "No conflicts"))
		if remote != "" {
			parts = append(parts, tr(fmt.Sprintf("与 %s 同步", remote), fmt.Sprintf("Synced with %s", remote)))
		}
		snap.Summary = strings.Join(parts, " · ")
		snap.NextAction = gitJourneyAction{
			Kind:          journeyActMergeOnGitHub,
			Label:         tr("在 GitHub 上合并", "Merge on GitHub"),
			PRURL:         pr.URL,
			PRNumber:      pr.Number,
			DefaultBranch: defaultBranch,
		}

	case !onDefaultBranch:
		snap.State = journeyPushed
		snap.Tone = journeyToneSuccess
		snap.ActiveStage = stagePushed
		snap.TitleBadge = tr("已推送", "Pushed")
		snap.CardBadge = tr("已推送 · 尚未创建 PR", "Pushed · No PR yet")
		if snap.PRUnavailable {
			snap.Summary = tr(
				fmt.Sprintf("与 %s 同步 · 未检测到 GitHub PR 状态", upstreamRef),
				fmt.Sprintf("Synced with %s · GitHub PR status unavailable", upstreamRef),
			)
		} else {
			snap.Summary = tr(
				fmt.Sprintf("与 %s 同步 · 尚未创建 Pull Request", upstreamRef),
				fmt.Sprintf("Synced with %s · Ready to open a Pull Request", upstreamRef),
			)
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
		snap.ActiveStage = stagePushed
		snap.TitleBadge = tr("已同步", "Synced")
		snap.CardBadge = tr("工作区干净 · 已同步", "Clean · Synced")
		if upstreamRef != "" {
			snap.Summary = tr(fmt.Sprintf("与 %s 同步", upstreamRef), fmt.Sprintf("Synced with %s", upstreamRef))
		} else {
			snap.Summary = tr("工作区干净", "Working tree clean")
		}
	}

	// Assign per-step visual statuses from the adjudicated state.
	for i := range snap.Steps {
		id := snap.Steps[i].ID
		switch {
		case snap.State == journeyMerged:
			if id == stageMerged {
				snap.Steps[i].Status = stepActive
				snap.Steps[i].Active = true
			} else {
				snap.Steps[i].Status = stepDone
			}
		case snap.State == journeyDiverged:
			switch id {
			case stageUncommitted, stageConflicts:
				snap.Steps[i].Status = stepDone
			case stageUnpushed, stageToPull:
				snap.Steps[i].Status = stepWarn
				snap.Steps[i].Active = true
			default:
				snap.Steps[i].Status = stepPending
			}
		case id < snap.ActiveStage:
			snap.Steps[i].Status = stepDone
		case id == snap.ActiveStage:
			snap.Steps[i].Active = true
			switch snap.Tone {
			case journeyToneDanger:
				snap.Steps[i].Status = stepDanger
			case journeyToneWarn:
				snap.Steps[i].Status = stepWarn
			default:
				snap.Steps[i].Status = stepActive
			}
		default:
			snap.Steps[i].Status = stepPending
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
		return rel + "抓取"
	}
	if rel == "now" {
		return "Fetched just now"
	}
	return fmt.Sprintf("Fetched %s ago", rel)
}

func journeyToneColors(tone gitJourneyTone) (fg, bg, border, dot s.Color) {
	switch tone {
	case journeyToneDanger:
		return s.Palette.Danger, colDangerWash, s.Palette.Danger.Alpha(0.24), s.Palette.Danger
	case journeyToneWarn:
		return s.Palette.Warning, colWarnWash, s.Palette.Warning.Alpha(0.24), s.Palette.Warning
	case journeyToneSuccess:
		return s.Palette.Success, colSuccessWash, s.Palette.Success.Alpha(0.24), s.Palette.Success
	case journeyToneAccent:
		return colAccentTint, colAccentTint.Alpha(0.11), colAccentTint.Alpha(0.24), colAccentTint
	case journeyToneInfo:
		return colSpinner, colSpinner.Alpha(0.11), colSpinner.Alpha(0.24), colSpinner
	case journeyTonePrimary:
		return colTextSecondary, colSurfaceSubtle, colHairline, colTextSecondary
	default:
		return colTextSecondary, colSurfaceSubtle, colHairline, colTextTertiary
	}
}

func journeyStateIcon(snap gitJourneySnapshot) *myui.SVG {
	switch snap.State {
	case journeyConflict, journeyPRConflict:
		return icAlert
	case journeyDiverged:
		return icGitBranch
	case journeyUncommitted:
		return icPencil
	case journeyToPull:
		return icArrowDown
	case journeyUnpushed:
		return icUpload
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

func journeyActionIcon(kind gitJourneyActionKind) *myui.SVG {
	switch kind {
	case journeyActPush:
		return icUpload
	case journeyActPull:
		return icArrowDown
	case journeyActCreatePR, journeyActOpenPR:
		return icPull
	case journeyActMergeOnGitHub:
		return icExternal
	case journeyActAskAgentConflict, journeyActAskAgentRebase, journeyActAskAgentFixChecks:
		return icSparkles
	case journeyActSwitchDefault, journeyActNewBranch:
		return icGitBranch
	case journeyActCommit:
		return icCheck
	default:
		return nil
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

// renderJourneyActionButton renders the single next-step action button.
// When primary is false (e.g. uncommitted working tree where the bottom commit
// box already owns the primary commit CTA), it renders as a quiet secondary pill
// so the panel never shows two competing primary black buttons at once.
func (p *workspacePanel) renderJourneyActionButton(
	act gitJourneyAction,
	g *panelGitState,
	height float32,
	fillWidth, primary bool,
	runAction func(protocol.RepositoryRequest, func()),
	push func(),
	openNewBranch func(),
) {
	if act.Kind == journeyActNone || act.Label == "" {
		return
	}
	if act.Kind == journeyActCreatePR && !p.hasRepositoryPRFeature() {
		return
	}
	ic := journeyActionIcon(act.Kind)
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
	radius := rheaRadiusKeycap + 2
	if height >= 40 {
		radius = rheaRadiusField
	}
	bg, ink, edge, hover := colPrimaryBg, colPrimaryInk, colPrimaryBg, colPrimaryHover
	pressed := s.Pressed(s.Opacity(0.82))
	if !primary {
		bg = colSurfaceSubtle
		ink = s.Palette.Text
		edge = colHairlineFirm
		hover = colRowHover
		pressed = s.Pressed(s.Background(colBarPressed))
	}
	st := []s.Attr{
		s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center), s.Gap(5),
		s.Height(height), s.Padding(0, 10), s.Radius(radius),
		s.Background(bg), s.BorderWidth(1), s.BorderColor(edge),
		s.Hover(s.Background(hover)),
		pressed,
		s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)),
		s.Cursor(s.CursorPointer),
	}
	if fillWidth {
		st = append(st, s.Width(s.Fill))
	} else {
		st = append(st, s.NoShrink(true))
	}
	btn := myui.Row().Style(st...).
		Focusable().Role(myui.RoleButton).Label(act.Label).Tooltip(tip).
		Disabled(disabled).
		OnClick(func() {
			p.executeJourneyAction(act, g, runAction, push, openNewBranch)
		})
	btn.Children(func() {
		if ic != nil {
			glyph(ic, 12.5, ink)
		}
		fontSize := float32(11.5)
		if height >= 40 {
			fontSize = 13.5
		}
		myui.Text(act.Label).Style(s.FontSize(fontSize), s.FontWeight(s.Medium), s.TextColor(ink), s.NoWrap(true))
	})
}

// renderJourneyStepItem draws one step of the 8-stage horizontal chain.
// Only the active step carries a soft pill surface; completed and pending steps
// stay borderless to eliminate visual clutter.
func renderJourneyStepItem(step gitJourneyStep, tone gitJourneyTone) {
	switch step.Status {
	case stepDone:
		fg := colTextSecondary
		if tone == journeyToneSuccess || tone == journeyToneAccent {
			fg = s.Palette.Success
		}
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(3.5),
			s.Height(22), s.Padding(0, 4), s.NoShrink(true),
		).Children(func() {
			glyph(icCheck, 10, fg)
			myui.Text(step.Label).Style(s.FontSize(11), s.TextColor(fg), s.NoWrap(true))
		})
	case stepActive, stepWarn, stepDanger:
		fg, bg, border, dotCol := colTextSecondary, colSurfaceSubtle, colHairlineFirm, s.Palette.Text
		switch {
		case step.Status == stepDanger:
			fg, bg, border, dotCol = s.Palette.Danger, colDangerWash, s.Palette.Danger.Alpha(0.28), s.Palette.Danger
		case step.Status == stepWarn:
			fg, bg, border, dotCol = s.Palette.Warning, colWarnWash, s.Palette.Warning.Alpha(0.28), s.Palette.Warning
		case tone == journeyToneSuccess:
			fg, bg, border, dotCol = s.Palette.Success, colSuccessWash, s.Palette.Success.Alpha(0.28), s.Palette.Success
		case tone == journeyToneAccent:
			fg, bg, border, dotCol = colAccentTint, colAccentTint.Alpha(0.12), colAccentTint.Alpha(0.28), colAccentTint
		case tone == journeyToneInfo:
			fg, bg, border, dotCol = colSpinner, colSpinner.Alpha(0.12), colSpinner.Alpha(0.28), colSpinner
		default:
			fg, bg, border, dotCol = s.Palette.Text, colRowSelected, colHairlineFirm, s.Palette.Text
		}
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4.5),
			s.Height(22), s.Padding(0, 7.5), s.Radius(rheaRadiusKeycap+1),
			s.Background(bg), s.BorderWidth(1), s.BorderColor(border),
			s.NoShrink(true),
		).Children(func() {
			statusDot(dotCol, 5)
			myui.Text(step.Label).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(fg), s.NoWrap(true))
		})
	default:
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center),
			s.Height(22), s.Padding(0, 3.5), s.NoShrink(true),
		).Children(func() {
			myui.Text(step.Label).Style(s.FontSize(11), s.TextColor(colTextTertiary), s.NoWrap(true))
		})
	}
}

func journeySegmentColor(step gitJourneyStep, tone gitJourneyTone) s.Color {
	switch step.Status {
	case stepDone:
		return s.Palette.Success.Alpha(0.75)
	case stepDanger:
		return s.Palette.Danger
	case stepWarn:
		return s.Palette.Warning
	case stepActive:
		switch tone {
		case journeyToneSuccess:
			return s.Palette.Success
		case journeyToneAccent:
			return colAccentTint
		case journeyToneInfo:
			return colSpinner
		default:
			return colTextSecondary
		}
	default:
		return colHairline
	}
}

func (p *workspacePanel) renderGitJourneyBar(
	g *panelGitState,
	refreshAll func(),
	runAction func(protocol.RepositoryRequest, func()),
	push func(),
	openNewBranch func(),
) {
	chainMenuOpen := myui.NewSignal(false)
	myui.OnCleanup(func() { chainMenuOpen.Set(false) })

	myui.Dynamic(func() {
		st := g.status.Get()
		scope := g.scope.Get()
		pr := p.state.branchPR.Get()
		prProbe := p.state.prProbeState.Get()
		fetchedAt := p.state.lastFetchedAt.Get()
		_ = p.state.journeyClock.Get() // tick to keep relative fetch time fresh

		if st == nil {
			if g.refreshing.Get() || g.busy.Get() {
				myui.Column().Style(s.Width(s.Fill), s.Padding(0, 9, 6, 9), s.NoShrink(true)).Children(func() {
					myui.Column().Style(groupCard(), s.Padding(8, 10), s.Gap(6)).Children(func() {
						rheaSkeletonBar(0, 18)
						rheaSkeletonBar(140, 10)
					})
				})
			}
			return
		}

		// Merge freshest known fetch timestamp from status or explicit fetch.
		effectiveFetch := max(st.LastFetchedAt, fetchedAt)
		snap := computeGitJourney(st, pr, prProbe, p.panelTarget.lang)
		snap.LastFetchedAt = effectiveFetch
		now := time.Now()
		wide := p.isWide()
		mobile := p.isMobileViewport()
		// When the working-tree commit box below already provides the primary commit
		// control, keep the journey's "Commit" action secondary so the two never compete.
		actionPrimary := !(scope == "working" && snap.State == journeyUncommitted)

		myui.Column().Style(s.Width(s.Fill), s.Padding(0, 9, 6, 9), s.NoShrink(true)).Children(func() {
			if wide {
				p.renderWideJourneyBar(snap, g, now, actionPrimary, refreshAll, runAction, push, openNewBranch)
			} else if mobile {
				p.renderMobileJourneyCard(snap, g, now, refreshAll, runAction, push, openNewBranch)
			} else {
				p.renderNarrowJourneyStrip(snap, g, now, actionPrimary, chainMenuOpen, refreshAll, runAction, push, openNewBranch)
			}
		})
	})
}

func (p *workspacePanel) renderWideJourneyBar(
	snap gitJourneySnapshot,
	g *panelGitState,
	now time.Time,
	actionPrimary bool,
	refreshAll func(),
	runAction func(protocol.RepositoryRequest, func()),
	push func(),
	openNewBranch func(),
) {
	refreshBusy := func() bool { return g.busy.Get() || g.refreshing.Get() || p.state.prLoading.Get() }
	myui.Column().Style(groupCard(), s.Padding(8, 11), s.Gap(5), s.NoShrink(true)).Children(func() {
		// Row 1: quiet borderless 8-stage stepper (only active stage tinted) + single Next-Step CTA.
		myui.Row().Style(s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
			myui.ScrollView().Scrollbars(false).Style(
				s.Direction(s.Horizontal), s.Align(s.Center),
				s.Grow(1), s.MinWidth(0), s.Overflow(s.ScrollX),
			).Children(func() {
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2), s.NoShrink(true)).Children(func() {
					for i, step := range snap.Steps {
						if i > 0 {
							glyph(icChevRight, 10, colTextTertiary.Alpha(0.55))
						}
						renderJourneyStepItem(step, snap.Tone)
					}
				})
			})
			p.renderJourneyActionButton(snap.NextAction, g, 26, false, actionPrimary, runAction, push, openNewBranch)
		})

		// Row 2: single concise metadata line + quiet refresh button.
		myui.Row().Style(s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.Grow(1), s.MinWidth(0)).Children(func() {
				fetched := formatLastFetchedLabel(snap.LastFetchedAt, now, p.panelTarget.lang, false)
				line := snap.Summary
				if snap.HighlightSuffix != "" {
					myui.Text(line+" ·").Style(s.FontSize(11), s.TextColor(colTextTertiary), s.MaxLines(1), s.NoShrink(true))
					myui.Text(snap.HighlightSuffix).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(s.Palette.Danger), s.MaxLines(1), s.MinWidth(0))
					if fetched != "" {
						myui.Text("· "+fetched).Style(s.FontSize(11), s.TextColor(colTextTertiary), s.MaxLines(1), s.NoShrink(true))
					}
				} else {
					if fetched != "" && line != "" {
						line += " · " + fetched
					} else if fetched != "" {
						line = fetched
					}
					myui.Text(line).Style(s.FontSize(11), s.TextColor(colTextTertiary), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
				}
			})
			iconBtn(icRefresh, p.tr("刷新同步状态", "Refresh sync status"), refreshAll).
				Disabled(refreshBusy).
				Style(s.Width(20), s.Height(20), s.Radius(rheaRadiusKeycap), s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)))
		})
	})
}

func (p *workspacePanel) renderNarrowJourneyStrip(
	snap gitJourneySnapshot,
	g *panelGitState,
	now time.Time,
	actionPrimary bool,
	chainMenuOpen *myui.Signal[bool],
	refreshAll func(),
	runAction func(protocol.RepositoryRequest, func()),
	push func(),
	openNewBranch func(),
) {
	fg, _, _, _ := journeyToneColors(snap.Tone)
	titleCol := s.Palette.Text
	if snap.Tone == journeyToneDanger || snap.Tone == journeyToneWarn || snap.Tone == journeyToneSuccess || snap.Tone == journeyToneAccent {
		titleCol = fg
	}
	refreshBusy := func() bool { return g.busy.Get() || g.refreshing.Get() || p.state.prLoading.Get() }
	leadIcon := journeyStateIcon(snap)

	myui.Column().Style(groupCard(), s.Padding(8, 10), s.Gap(6), s.NoShrink(true)).Children(func() {
		// Row 1: quiet icon + status title on left; fetch time + refresh + full-chain popover on right.
		myui.Row().Style(s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(6)).Children(func() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5), s.MinWidth(0), s.Grow(1)).Children(func() {
				glyph(leadIcon, 13, fg)
				myui.Text(snap.CardBadge).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(titleCol), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
			})
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(3), s.NoShrink(true)).Children(func() {
				if fetched := formatLastFetchedLabel(snap.LastFetchedAt, now, p.panelTarget.lang, true); fetched != "" {
					myui.Text(fetched).Style(s.FontSize(10.5), s.TextColor(colTextTertiary), s.NoWrap(true))
				}
				iconBtn(icRefresh, p.tr("刷新同步状态", "Refresh sync status"), refreshAll).
					Disabled(refreshBusy).
					Style(s.Width(20), s.Height(20), s.Radius(rheaRadiusKeycap), s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)))
				expandBtn := iconBtn(icChevDown, p.tr("查看完整 Git 旅程", "Show full Git journey"), func() {
					chainMenuOpen.Update(func(v bool) bool { return !v })
				}).Style(s.Width(20), s.Height(20), s.Radius(rheaRadiusKeycap))
				adaptivePicker(expandBtn, chainMenuOpen, p.tr("Git 旅程", "Git journey"), sheetActions, p.panelTarget.lang, func(panel myui.Element) {
					panel.Style(menuSurface(), s.Width(248), s.Padding(10), s.Gap(5)).Children(func() {
						myui.Text(p.tr("从更改到合并", "Change to merge")).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
						for _, step := range snap.Steps {
							myui.Row().Style(s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.Padding(2, 0)).Children(func() {
								renderJourneyStepItem(step, snap.Tone)
								stateText := p.tr("待完成", "Pending")
								switch step.Status {
								case stepDone:
									stateText = p.tr("已完成", "Done")
								case stepActive:
									stateText = p.tr("当前", "Current")
								case stepWarn:
									stateText = p.tr("需处理", "Attention")
								case stepDanger:
									stateText = p.tr("阻塞", "Blocked")
								}
								myui.Text(stateText).Style(s.FontSize(10.5), s.TextColor(colTextTertiary), s.NoWrap(true))
							})
						}
					})
				}, myui.Placement{Side: myui.SideBottom, Align: s.End, Offset: 4})
			})
		})

		// Slim 3px 8-segment progress hairline.
		myui.Row().Style(s.Direction(s.Horizontal), s.Width(s.Fill), s.Gap(3), s.NoShrink(true)).Children(func() {
			for _, step := range snap.Steps {
				myui.Box().Style(
					s.Grow(1), s.Height(3), s.Radius(1.5),
					s.Background(journeySegmentColor(step, snap.Tone)),
				)
			}
		})

		// Row 2: concise summary on left + compact auto-sized Next-Step button on right.
		myui.Row().Style(s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.Wrap(true)).Children(func() {
			if snap.Summary != "" {
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.Grow(1), s.MinWidth(110)).Children(func() {
					if snap.HighlightSuffix != "" {
						myui.Text(snap.Summary+" ·").Style(s.FontSize(11), s.TextColor(colTextSecondary), s.NoWrap(true))
						myui.Text(snap.HighlightSuffix).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(s.Palette.Danger), s.MaxLines(1), s.MinWidth(0))
					} else {
						myui.Text(snap.Summary).Style(s.FontSize(11), s.TextColor(colTextSecondary), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
					}
				})
			}
			p.renderJourneyActionButton(snap.NextAction, g, 26, false, actionPrimary, runAction, push, openNewBranch)
		})
	})
}

func (p *workspacePanel) renderMobileJourneyCard(
	snap gitJourneySnapshot,
	g *panelGitState,
	now time.Time,
	refreshAll func(),
	runAction func(protocol.RepositoryRequest, func()),
	push func(),
	openNewBranch func(),
) {
	fg, bg, border, _ := journeyToneColors(snap.Tone)
	refreshBusy := func() bool { return g.busy.Get() || g.refreshing.Get() || p.state.prLoading.Get() }
	leadIcon := journeyStateIcon(snap)

	myui.Column().Style(groupCard(), s.Padding(12), s.Gap(10), s.NoShrink(true)).Children(func() {
		// Row 1: status pill + fetch time + touch-sized refresh button.
		myui.Row().Style(s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
			rheaPillBadge(snap.CardBadge, leadIcon, fg, bg, border).Style(s.Height(26), s.Padding(0, 9), s.Radius(13), s.MinWidth(0), s.Shrink(1))
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
				if fetched := formatLastFetchedLabel(snap.LastFetchedAt, now, p.panelTarget.lang, false); fetched != "" {
					myui.Text(fetched).Style(s.FontSize(11.5), s.TextColor(colTextSecondary), s.NoWrap(true))
				}
				iconBtn(icRefresh, p.tr("刷新同步状态", "Refresh sync status"), refreshAll).
					Disabled(refreshBusy).
					Style(
						s.Width(36), s.Height(36), s.Radius(rheaRadiusControl),
						s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
						s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)),
					)
			})
		})

		// Row 2: horizontal scrollable 8-stage stepper.
		myui.ScrollView().Scrollbars(false).Style(
			s.Direction(s.Horizontal), s.Width(s.Fill), s.Overflow(s.ScrollX),
		).Children(func() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(3), s.NoShrink(true)).Children(func() {
				for i, step := range snap.Steps {
					if i > 0 {
						glyph(icChevRight, 10, colTextTertiary.Alpha(0.55))
					}
					renderJourneyStepItem(step, snap.Tone)
				}
			})
		})

		// Row 3: full-width 44 DIP touch primary action button.
		p.renderJourneyActionButton(snap.NextAction, g, 44, true, true, runAction, push, openNewBranch)

		// Row 4: centered explanatory footer note.
		hint := snap.MobileHint
		if hint == "" {
			hint = snap.Summary
		}
		if hint != "" {
			myui.Text(hint).Style(s.FontSize(11.5), s.TextColor(colTextSecondary), s.TextAlign(s.Center), s.Width(s.Fill))
		}
	})
}

// gitJourneyTitlePill renders a quiet, restrained status chip in the desktop/tablet
// title bar that jumps directly to the Changes tab on click.
func (a *App) gitJourneyTitlePill(ss client.Session, mode layoutMode) {
	if ss.ID == "" || ss.WorkspaceID == "" {
		return
	}
	if _, ok := a.client.(repositoryClient); !ok {
		return
	}
	st := a.panelSessionFor((panelTarget{host: ss.HostID, parent: ss.ID}).scopeKey())
	myui.Dynamic(func() {
		repoSt := st.git.status.Get()
		if repoSt == nil {
			repoSt = st.summaryStatus.Get()
		}
		if repoSt == nil {
			return
		}
		pr := st.branchPR.Get()
		probe := st.prProbeState.Get()
		lang := a.lang.Get()
		snap := computeGitJourney(repoSt, pr, probe, lang)
		if snap.TitleBadge == "" || snap.State == journeyLoading {
			return
		}
		fg, bg, border, _ := journeyToneColors(snap.Tone)
		ic := journeyStateIcon(snap)
		label := snap.TitleBadge
		tip := snap.Summary
		if tip == "" {
			tip = label
		}
		el := myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4.5),
			s.Height(24), s.Padding(0, 7.5), s.Radius(rheaRadiusKeycap),
			s.Background(bg), s.BorderWidth(1), s.BorderColor(border),
			s.Hover(s.Background(colRowHover)),
			s.Pressed(s.Background(colBarPressed)),
			s.Cursor(s.CursorPointer), s.NoShrink(true),
		).Focusable().Role(myui.RoleButton).Label(label).Tooltip(tip).OnClick(func() {
			a.openDiffInspector(mode)
		})
		el.Children(func() {
			glyph(ic, 12, fg)
			myui.Text(label).Style(s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(fg), s.NoWrap(true))
		})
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
	if snap.Summary != "" {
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
