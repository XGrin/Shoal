package ui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

type commitDialogMode uint8

const (
	commitModeCommit commitDialogMode = iota
	commitModePush
	commitModePR
)

// canOpenCommitPR reports whether the conversation has a repository-capable client
// and a workspace checkout, enabling the "Commit & PR" action on turn edit cards.
func (a *App) canOpenCommitPR() bool {
	if _, ok := a.client.(repositoryClient); !ok {
		return false
	}
	return a.shellApp().currentPanelTarget().hasCheckout()
}

// openCommitPRFromTurnEdits opens the workspace panel on the Changes tab and launches
// the commit/push/PR dialog pre-configured for PR creation, optionally pre-selecting
// the edited files when nothing is staged yet.
func (a *App) openCommitPRFromTurnEdits(edits []fileEdit) {
	shell := a.shellApp()
	if _, ok := shell.client.(repositoryClient); !ok {
		return
	}
	target := myui.Untrack(shell.currentPanelTarget)
	if !target.hasCheckout() {
		return
	}
	var paths []string
	for _, e := range edits {
		if e.open && e.path != "" {
			paths = append(paths, e.path)
		}
	}
	st := shell.panelSessionFor(target.scopeKey())
	st.git.requestCommitDialog(commitModePR, paths)
	st.openChangesTab(target.lang)
	if shell.ctx != nil {
		shell.showInspector(classifyWidth(shell.ctx.Size().Peek().Width))
	} else {
		shell.inspectorOpen.Set(true)
	}
}

func (g *panelGitState) requestCommitDialog(mode commitDialogMode, preselect []string) {
	g.scope.Set("working")
	g.commitDialogMode.Set(mode)
	g.dialogPreselectHint = slices.Clone(preselect)
	g.dialogSelectionInit = false
	g.dialogAmend.Set(false)
	g.dialogCommitDone.Set(false)
	g.dialogPushDone.Set(false)
	g.dialogFailure.Set(nil)
	g.dialogFailureDetails.Set(false)
	g.dialogStageLabel.Set("")
	g.dialogNewBranchMode.Set(false)
	g.dialogNewBranchInput.Set("")
	g.dialogBaseMenuOpen.Set(false)
	g.dialogFilesExpanded.Set(false)
	g.dialogPRDirty = false
	if st := g.status.Peek(); st != nil {
		g.syncDialogSelection(st)
	}
	g.commitDialogOpen.Set(true)
}

func nonConflictChanges(st *protocol.RepositoryResult) []protocol.Change {
	if st == nil {
		return nil
	}
	out := make([]protocol.Change, 0, len(st.Changes))
	for _, c := range st.Changes {
		if c.Status != "U" {
			out = append(out, c)
		}
	}
	return out
}

func (g *panelGitState) syncDialogSelection(st *protocol.RepositoryResult) {
	if st == nil {
		return
	}
	// Initialize base branch from status if unset.
	if g.dialogBaseBranch.Peek() == "" {
		base := normalizeBaseShortName(st.DefaultBranch, st.Remote)
		if base == "" {
			base = normalizeBaseShortName(st.BaseBranch, st.Remote)
		}
		if base == "" && !st.Detached && st.Branch != "" {
			base = st.Branch
		}
		if base != "" {
			g.dialogBaseBranch.Set(base)
		}
	}

	changes := nonConflictChanges(st)
	validSet := make(map[string]bool, len(changes))
	var staged []string
	var allPaths []string
	for _, c := range changes {
		validSet[c.Path] = true
		allPaths = append(allPaths, c.Path)
		if c.Staged {
			staged = append(staged, c.Path)
		}
	}
	if !g.dialogSelectionInit {
		g.dialogSelectionInit = true
		switch {
		case len(staged) > 0:
			g.dialogSelectedPaths.Set(staged)
		case len(g.dialogPreselectHint) > 0:
			var matched []string
			for _, p := range g.dialogPreselectHint {
				if validSet[p] && !slices.Contains(matched, p) {
					matched = append(matched, p)
				}
			}
			if len(matched) > 0 {
				g.dialogSelectedPaths.Set(matched)
			} else {
				g.dialogSelectedPaths.Set(allPaths)
			}
		default:
			g.dialogSelectedPaths.Set(allPaths)
		}
		return
	}
	// Prune paths that no longer exist in status while keeping user choices intact.
	cur := g.dialogSelectedPaths.Peek()
	kept := make([]string, 0, len(cur))
	for _, p := range cur {
		if validSet[p] {
			kept = append(kept, p)
		}
	}
	g.dialogSelectedPaths.Set(kept)
}

func normalizeBaseShortName(ref, remote string) string {
	ref = strings.TrimSpace(ref)
	ref = strings.TrimPrefix(ref, "refs/remotes/")
	if remote != "" {
		ref = strings.TrimPrefix(ref, remote+"/")
	}
	ref = strings.TrimPrefix(ref, "origin/")
	return strings.TrimPrefix(ref, "refs/heads/")
}

func (p *workspacePanel) hasRepositoryPRFeature() bool {
	h := p.hostByIDPeek(p.host)
	if h.ID == "" {
		return true
	}
	return slices.Contains(h.Features, protocol.FeatureRepositoryPR)
}

func (p *workspacePanel) dispatchAgentGitPrompt(prompt, toastZH, toastEN string) {
	if p.parent == "" {
		p.notifyToast(p.tr("请先在对话中开始一个会话。", "Start a conversation first."), "info")
		return
	}
	conv := p.focusedConversation()
	key := client.SessionKey{HostID: p.host, SessionID: p.parent}
	if conv == nil || conv.activeKey.Peek() != key {
		p.notifyToast(p.tr("当前对话尚未就绪，请返回主对话重试。", "Return to the active conversation and try again."), "info")
		return
	}
	if conv.chatTargetHostPeek().ConnState != client.ConnConnected {
		p.notifyToast(p.strPeek().ErrHostOffline, "error")
		return
	}
	if conv.activeSessionProjectRemovedPeek() {
		p.notifyToast(projRemovedSendToast[p.panelTarget.lang], "error")
		return
	}
	if conv.sessionStoppingPeek(key) || conv.compose.isSending(key) {
		p.notifyToast(p.tr("当前会话正在发送或停止中，请稍候。", "The session is busy sending or stopping. Try again shortly."), "info")
		return
	}
	sess := conv.activeSess.Peek()
	if sess.State != client.SessionIdle || sess.ActiveTurnID != "" {
		p.notifyToast(p.tr("当前 Agent 正在运行，请等待完成或停止后再试。", "The Agent is currently running. Wait for it to finish or stop it first."), "info")
		return
	}
	conv.commitActiveSessionForInteraction()
	opts := conv.composerSendOptions(key.HostID)
	opts.Attachments = nil
	opts.OnStarted = nil
	opts.PreserveDraft = true
	if conv.dispatchMessage(key, prompt, "", opts, func(err error) {
		if err != nil {
			if conv.activeKey.Peek() == key {
				conv.setClientErr(err)
			}
			return
		}
		if conv.activeKey.Peek() == key {
			conv.bannerErr.Set("")
		}
		conv.unseenSinceScroll.Set(0)
	}) {
		p.mobileInspector.Set(false)
		p.notifyToast(p.tr(toastZH, toastEN), "info")
	}
}

func (p *workspacePanel) askAgentResolveConflicts(conflictPaths []string) {
	if len(conflictPaths) == 0 {
		return
	}
	var list strings.Builder
	for _, f := range conflictPaths {
		fmt.Fprintf(&list, "- %s\n", f)
	}
	var prompt string
	if p.panelTarget.lang == LangEN {
		prompt = fmt.Sprintf("Please resolve the Git merge conflicts in the following files. Inspect conflict markers carefully, preserve intended changes from both sides, verify the build/tests pass, and do not push automatically:\n%s", list.String())
	} else {
		prompt = fmt.Sprintf("请帮我解决以下文件的 Git 合并冲突。仔细查看冲突标记并保留双方合理改动，解决后验证编译和测试通过，不要自动推送：\n%s", list.String())
	}
	p.dispatchAgentGitPrompt(
		prompt,
		fmt.Sprintf("已请 Agent 解决 %d 个冲突文件", len(conflictPaths)),
		fmt.Sprintf("Asked Agent to resolve %s", gitPlural(len(conflictPaths), "conflicted file", "conflicted files")),
	)
}

func (p *workspacePanel) askAgentResolveDivergence(branch, upstream string) {
	target := upstream
	if target == "" {
		target = "origin/" + branch
	}
	var prompt string
	if p.panelTarget.lang == LangEN {
		prompt = fmt.Sprintf("Local branch %q has diverged from %q. Please inspect the commit differences, help reconcile the branch safely (rebase or merge after checking the diff), verify tests pass, and do not force-push.", branch, target)
	} else {
		prompt = fmt.Sprintf("本地分支 %q 与远端 %q 已分叉。请先查看双方提交差异，帮我安全整理分叉（如合适的 rebase 或 merge），验证测试通过，不要强制推送。", branch, target)
	}
	p.dispatchAgentGitPrompt(
		prompt,
		"已请 Agent 协助处理分支分叉",
		"Asked Agent to help reconcile diverged branches",
	)
}

// renderConflictBanner renders the warning card inside the Changes panel whenever
// merge conflicts exist: states the product boundary ("Shoal does not merge for you"),
// lists every conflicted file, and offers a one-click "Ask Agent to resolve conflicts" CTA.
func (p *workspacePanel) renderConflictBanner(g *panelGitState, st *protocol.RepositoryResult, wide bool, loadStatus func()) {
	if st == nil || st.Conflicts == 0 {
		return
	}
	var conflicts []protocol.Change
	var conflictPaths []string
	for _, c := range st.Changes {
		if c.Status == "U" {
			conflicts = append(conflicts, c)
			conflictPaths = append(conflictPaths, c.Path)
		}
	}
	if len(conflicts) == 0 {
		return
	}
	heading := p.tr(
		fmt.Sprintf("发现 %d 个合并冲突 · Shoal 不替你合并", len(conflicts)),
		fmt.Sprintf("%s · Shoal does not merge for you", gitPlural(len(conflicts), "merge conflict", "merge conflicts")),
	)
	subtitle := p.tr(
		"为保证代码安全，Shoal 不会自动执行合并。请手动处理或交由当前 Agent 解决。",
		"To keep your code safe, Shoal won't merge automatically. Resolve them manually or ask the active Agent.",
	)

	myui.Column().Style(
		s.Width(s.Fill), s.Padding(10, 10, 6, 10), s.NoShrink(true),
	).Children(func() {
		myui.Column().Style(
			s.Width(s.Fill), s.Padding(12), s.Gap(9),
			s.Radius(rheaRadiusField),
			s.Background(colWarnWash),
			s.BorderWidth(1), s.BorderColor(s.Palette.Warning.Alpha(0.28)),
		).Children(func() {
			myui.Row().Style(s.Width(s.Fill), s.Align(s.Start), s.Gap(8)).Children(func() {
				myui.Row().Style(s.Padding(2, 0, 0, 0), s.NoShrink(true)).Children(func() {
					glyph(icAlert, 15, s.Palette.Warning)
				})
				myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
					myui.Text(heading).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
					myui.Text(subtitle).Style(s.FontSize(11.5), s.LineHeight(1.38), s.TextColor(colTextSecondary))
				})
			})

			myui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
				for _, c := range conflicts {
					c := c
					myui.Row().Style(
						s.Width(s.Fill), s.Height(30), s.Padding(0, 9), s.Gap(8), s.Align(s.Center),
						s.Radius(rheaRadiusKeycap+2),
						s.Background(colCanvasBg),
						s.BorderWidth(1), s.BorderColor(colHairline),
						s.Hover(s.Background(colRowHover)),
						s.Cursor(s.CursorPointer),
					).Focusable().Role(myui.RoleButton).Label(c.Path).OnClick(func() {
						if wide {
							g.selected.Set(c.Path)
						} else if sig := g.expanded[c.Path]; sig != nil {
							sig.Set(true)
						}
					}).Children(func() {
						myui.Row().Style(
							s.Width(17), s.Height(17), s.Radius(4), s.Align(s.Center), s.Justify(s.Center),
							s.Background(colWarnWash), s.NoShrink(true),
						).Children(func() {
							myui.Text("U").Style(s.Font("monospace"), s.FontSize(10.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Warning))
						})
						myui.Text(c.Path).Style(s.Font("monospace"), s.FontSize(12), s.TextColor(s.Palette.Text), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
						myui.Text(p.tr("有冲突", "Conflict")).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(s.Palette.Warning), s.NoShrink(true))
					})
				}
			})

			myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
				btnH := pickerDimension(28, 36)
				resolveLabel := p.tr("让 Agent 解决冲突", "Ask Agent to resolve conflicts")
				myui.Row().Style(
					s.Height(btnH), s.Padding(0, 12), s.Gap(6), s.Radius(rheaRadiusKeycap+2),
					s.Align(s.Center), s.Justify(s.Center),
					s.Background(colPrimaryBg), s.Hover(s.Background(colPrimaryHover)), s.Pressed(s.Opacity(0.82)),
					s.Cursor(s.CursorPointer), s.NoShrink(true),
				).Focusable().Role(myui.RoleButton).Label(resolveLabel).OnClick(func() {
					p.askAgentResolveConflicts(conflictPaths)
				}).Children(func() {
					glyph(icSparkles, 13, colPrimaryInk)
					myui.Text(resolveLabel).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colPrimaryInk), s.NoWrap(true))
				})

				refreshLabel := p.tr("刷新状态", "Refresh status")
				myui.Row().Style(
					s.Height(btnH), s.Padding(0, 11), s.Radius(rheaRadiusKeycap+2),
					s.Align(s.Center), s.Justify(s.Center),
					s.Background(s.LightDark(s.Hex("#ffffff"), s.Hex("#262626"))),
					s.BorderWidth(1), s.BorderColor(colHairlineFirm),
					s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
					s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)),
					s.Cursor(s.CursorPointer), s.NoShrink(true),
				).Focusable().Role(myui.RoleButton).Label(refreshLabel).Disabled(func() bool {
					return g.busy.Get() || g.refreshing.Get()
				}).OnClick(loadStatus).Children(func() {
					myui.Text(refreshLabel).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.NoWrap(true))
				})
			})
		})
	})
}

func (p *workspacePanel) renderCommitPRDialog(g *panelGitState, viewCtx context.Context, loadStatus, loadBranches func()) {
	requestPRDraft := func(force bool) {
		if g.dialogDrafting.Peek() {
			return
		}
		if !force && (strings.TrimSpace(g.dialogPRTitle.Peek()) != "" || strings.TrimSpace(g.dialogPRBody.Peek()) != "") {
			return
		}
		if !p.hasRepositoryPRFeature() {
			return
		}
		g.dialogDraftSeq++
		seq := g.dialogDraftSeq
		g.dialogDrafting.Set(true)
		langStr := "zh"
		if p.panelTarget.lang == LangEN {
			langStr = "en"
		}
		req := protocol.RepositoryRequest{
			WorkspaceID: p.workspace,
			Checkout:    p.dir,
			SessionID:   p.parent,
			Action:      "pr.draft",
			Base:        g.dialogBaseBranch.Peek(),
			Message:     strings.TrimSpace(g.commitMsg.Peek()),
			Paths:       slices.Clone(g.dialogSelectedPaths.Peek()),
			Language:    langStr,
		}
		go func() {
			ctx, cancel := context.WithTimeout(viewCtx, 35*time.Second)
			defer cancel()
			res, err := p.client.(repositoryClient).Repository(ctx, p.host, req)
			p.postUI(func() {
				if seq != g.dialogDraftSeq || viewCtx.Err() != nil {
					return
				}
				g.dialogDrafting.Set(false)
				if err != nil {
					if force && p.mounted {
						p.notifyToast(classifyGitError(err, p.panelTarget.lang).title, "error")
					}
					return
				}
				if !force && g.dialogPRDirty {
					return
				}
				if res.PRTitle != "" {
					g.dialogPRTitle.Set(res.PRTitle)
				}
				if res.PRBody != "" || force {
					g.dialogPRBody.Set(res.PRBody)
				}
				g.dialogDraftSource.Set(res.DraftSource)
				g.dialogPRDirty = false
			})
		}()
	}

	// Trigger status/branches refresh and initial AI PR draft when the dialog opens
	// or switches into PR mode.
	openWatchReady := false
	myui.Watch(g.commitDialogOpen.Get, func(open, prev bool) {
		if !openWatchReady {
			openWatchReady = true
			if !open {
				return
			}
		}
		if open && !prev {
			if st := g.status.Peek(); st != nil {
				g.syncDialogSelection(st)
			}
			loadBranches()
			if g.status.Peek() == nil && !g.busy.Peek() && !g.refreshing.Peek() {
				loadStatus()
			}
			if g.commitDialogMode.Peek() == commitModePR {
				requestPRDraft(false)
			}
		}
	})
	modeWatchReady := false
	myui.Watch(g.commitDialogMode.Get, func(mode, prev commitDialogMode) {
		if !modeWatchReady {
			modeWatchReady = true
			return
		}
		if mode != prev && g.commitDialogOpen.Peek() && mode == commitModePR {
			requestPRDraft(false)
		}
	})

	createBranchInline := func() {
		name := strings.TrimSpace(g.dialogNewBranchInput.Peek())
		if name == "" || g.dialogRunning.Peek() || g.busy.Peek() {
			return
		}
		g.dialogRunning.Set(true)
		g.dialogFailure.Set(nil)
		g.dialogStageLabel.Set(p.tr("正在创建并切换分支…", "Creating and switching branch…"))
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			_, err := p.client.(repositoryClient).Repository(ctx, p.host, protocol.RepositoryRequest{
				WorkspaceID:  p.workspace,
				Checkout:     p.dir,
				Action:       "switch",
				Branch:       name,
				CreateBranch: true,
			})
			p.postUI(func() {
				g.dialogRunning.Set(false)
				g.dialogStageLabel.Set("")
				if err != nil {
					g.dialogFailure.Set(&gitOpFailure{action: "switch", err: err})
					return
				}
				g.dialogNewBranchMode.Set(false)
				g.dialogNewBranchInput.Set("")
				g.dialogCommitDone.Set(false)
				g.dialogPushDone.Set(false)
				if p.mounted {
					p.notifyToast(fmt.Sprintf(p.tr("已切换到新分支 %s", "Switched to new branch %s"), name), "info")
					loadStatus()
					loadBranches()
				}
			})
		}()
	}

	var runCommitPRFlow func()
	runCommitPRFlow = func() {
		if g.dialogRunning.Peek() {
			return
		}
		st := g.status.Peek()
		mode := g.commitDialogMode.Peek()
		amend := g.dialogAmend.Peek()
		msg := strings.TrimSpace(g.commitMsg.Peek())
		selected := slices.Clone(g.dialogSelectedPaths.Peek())
		changes := nonConflictChanges(st)

		if st != nil && st.Conflicts > 0 {
			p.notifyToast(p.tr("存在未解决的合并冲突，请先解决冲突。", "Resolve merge conflicts before continuing."), "error")
			return
		}

		needCommit := !g.dialogCommitDone.Peek() && (len(changes) > 0 || amend)
		if needCommit {
			if msg == "" {
				p.notifyToast(p.tr("请输入提交信息", "Enter a commit message"), "info")
				return
			}
			if !amend && len(selected) == 0 {
				p.notifyToast(p.tr("请至少勾选一个文件", "Select at least one file"), "info")
				return
			}
		}

		headBranch := ""
		remoteName := "origin"
		if st != nil {
			if !st.Detached {
				headBranch = st.Branch
			}
			if st.Remote != "" {
				remoteName = st.Remote
			}
		}
		baseBranch := strings.TrimSpace(g.dialogBaseBranch.Peek())
		if mode == commitModePR {
			if !p.hasRepositoryPRFeature() {
				g.dialogFailure.Set(&gitOpFailure{
					action: "pr.create",
					err:    fmt.Errorf("%s", p.tr("当前 Engine 版本不支持创建 PR，请升级 Engine 后重试。", "This Engine version does not support creating PRs. Upgrade the Engine and try again.")),
				})
				return
			}
			if headBranch == "" || baseBranch == "" || headBranch == baseBranch {
				return
			}
			if strings.TrimSpace(g.dialogPRTitle.Peek()) == "" {
				p.notifyToast(p.tr("请输入 PR 标题", "Enter a PR title"), "info")
				return
			}
		}

		// Snapshot whether staging differs from the user's dialog selection.
		needSyncStage := false
		needUnstageFirst := false
		if needCommit && len(changes) > 0 {
			selSet := make(map[string]bool, len(selected))
			for _, f := range selected {
				selSet[f] = true
			}
			for _, c := range changes {
				want := selSet[c.Path]
				if want && (!c.Staged || c.Partial) {
					needSyncStage = true
				}
				if !want && c.Staged {
					needSyncStage = true
					needUnstageFirst = true
				}
			}
		}
		stageAll := len(changes) > 0 && len(selected) == len(changes)
		prTitle := strings.TrimSpace(g.dialogPRTitle.Peek())
		prBody := g.dialogPRBody.Peek()
		prDraft := g.dialogPRDraft.Peek()
		needPush := (mode == commitModePush || mode == commitModePR) && !g.dialogPushDone.Peek()

		g.dialogRunning.Set(true)
		g.dialogFailure.Set(nil)
		g.dialogFailureDetails.Set(false)

		go func() {
			repo := p.client.(repositoryClient)
			call := func(req protocol.RepositoryRequest) (protocol.RepositoryResult, error) {
				ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
				defer cancel()
				req.WorkspaceID = p.workspace
				req.Checkout = p.dir
				return repo.Repository(ctx, p.host, req)
			}

			// Step 1: Commit
			if needCommit {
				p.postUI(func() {
					g.dialogStageLabel.Set(p.tr("正在提交更改…", "Committing changes…"))
				})
				if needSyncStage {
					if stageAll && !needUnstageFirst {
						if _, err := call(protocol.RepositoryRequest{Action: "stage", All: true}); err != nil {
							p.postUI(func() {
								g.dialogRunning.Set(false)
								g.dialogStageLabel.Set("")
								g.dialogFailure.Set(&gitOpFailure{action: "stage", err: err, retry: runCommitPRFlow})
							})
							return
						}
					} else {
						if needUnstageFirst {
							if _, err := call(protocol.RepositoryRequest{Action: "unstage", All: true}); err != nil {
								p.postUI(func() {
									g.dialogRunning.Set(false)
									g.dialogStageLabel.Set("")
									g.dialogFailure.Set(&gitOpFailure{action: "unstage", err: err, retry: runCommitPRFlow})
								})
								return
							}
						}
						if len(selected) > 0 {
							if _, err := call(protocol.RepositoryRequest{Action: "stage", Paths: selected}); err != nil {
								p.postUI(func() {
									g.dialogRunning.Set(false)
									g.dialogStageLabel.Set("")
									g.dialogFailure.Set(&gitOpFailure{action: "stage", err: err, retry: runCommitPRFlow})
								})
								return
							}
						}
					}
				}
				if _, err := call(protocol.RepositoryRequest{Action: "commit", Message: msg, Amend: amend}); err != nil {
					p.postUI(func() {
						g.dialogRunning.Set(false)
						g.dialogStageLabel.Set("")
						g.dialogFailure.Set(&gitOpFailure{action: "commit", err: err, retry: runCommitPRFlow})
						if p.mounted {
							loadStatus()
						}
					})
					return
				}
				p.postUI(func() {
					g.dialogCommitDone.Set(true)
					if strings.TrimSpace(g.commitMsg.Peek()) == msg {
						g.commitMsg.Set("")
					}
				})
			}

			// Step 2: Push
			if needPush {
				p.postUI(func() {
					target := remoteName
					if headBranch != "" {
						target = remoteName + "/" + headBranch
					}
					g.dialogStageLabel.Set(fmt.Sprintf(p.tr("正在推送到 %s…", "Pushing to %s…"), target))
				})
				if _, err := call(protocol.RepositoryRequest{Action: "push"}); err != nil {
					p.postUI(func() {
						g.dialogRunning.Set(false)
						g.dialogStageLabel.Set("")
						g.dialogFailure.Set(&gitOpFailure{action: "push", err: err, retry: runCommitPRFlow})
						if p.mounted {
							loadStatus()
						}
					})
					return
				}
				p.postUI(func() {
					g.dialogPushDone.Set(true)
				})
			}

			// Step 3: Create PR
			var created protocol.RepositoryResult
			if mode == commitModePR {
				p.postUI(func() {
					if prDraft {
						g.dialogStageLabel.Set(fmt.Sprintf(p.tr("正在创建草稿 PR → %s…", "Creating draft PR → %s…"), baseBranch))
					} else {
						g.dialogStageLabel.Set(fmt.Sprintf(p.tr("正在创建 PR → %s…", "Creating PR → %s…"), baseBranch))
					}
				})
				res, err := call(protocol.RepositoryRequest{
					Action:    "pr.create",
					SessionID: p.parent,
					Title:     prTitle,
					Body:      prBody,
					Base:      baseBranch,
					Draft:     prDraft,
				})
				if err != nil {
					p.postUI(func() {
						g.dialogRunning.Set(false)
						g.dialogStageLabel.Set("")
						g.dialogFailure.Set(&gitOpFailure{action: "pr.create", err: err, retry: runCommitPRFlow})
						if p.mounted {
							loadStatus()
						}
					})
					return
				}
				created = res
			}

			// All requested steps completed.
			p.postUI(func() {
				g.dialogRunning.Set(false)
				g.dialogStageLabel.Set("")
				g.dialogFailure.Set(nil)
				g.dialogCommitDone.Set(false)
				g.dialogPushDone.Set(false)
				g.commitDialogOpen.Set(false)
				if p.mounted {
					switch mode {
					case commitModeCommit:
						p.notifyToast(p.tr("已提交更改", "Changes committed"), "info")
					case commitModePush:
						p.notifyToast(p.tr("已提交并推送到远程", "Committed and pushed to remote"), "info")
					case commitModePR:
						if created.PullNumber > 0 {
							p.notifyToast(fmt.Sprintf(p.tr("已创建 PR #%d", "Created PR #%d"), created.PullNumber), "info")
						} else {
							p.notifyToast(p.tr("已创建 PR", "Pull request created"), "info")
						}
						if created.PullURL != "" {
							if canonical, err := protocol.GitHubURL(created.PullURL); err == nil {
								p.state.openGitHub(canonical)
							}
						}
						p.refreshJourneyPRStatus(viewCtx, created.Branch, true)
					}
					loadStatus()
				}
			})
		}()
	}

	pullThenResumeFlow := func() {
		if g.dialogRunning.Peek() {
			return
		}
		g.dialogRunning.Set(true)
		g.dialogFailure.Set(nil)
		g.dialogStageLabel.Set(p.tr("正在拉取远端提交…", "Pulling remote commits…"))
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			_, err := p.client.(repositoryClient).Repository(ctx, p.host, protocol.RepositoryRequest{
				WorkspaceID: p.workspace,
				Checkout:    p.dir,
				Action:      "pull",
			})
			p.postUI(func() {
				g.dialogRunning.Set(false)
				g.dialogStageLabel.Set("")
				if err != nil {
					g.dialogFailure.Set(&gitOpFailure{action: "pull", err: err, retry: runCommitPRFlow})
					if p.mounted {
						loadStatus()
					}
					return
				}
				runCommitPRFlow()
			})
		}()
	}

	pickerDialog(g.commitDialogOpen, p.tr("提交更改", "Commit changes"), p.panelTarget.lang, func(panel myui.Element) {
		compact := myui.Untrack(compactPicker())
		if compact {
			panel.Style(s.Padding(2, 2, 10, 2), s.Gap(12))
		} else {
			panel.Style(dialogSurface(540), s.MaxHeight(740))
		}
		panel.Children(func() {
			// Header: Title + Branch pill + Remote Host pill (only for remote hosts) + Close button
			myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
				myui.Text(func() string {
					if g.commitDialogMode.Get() == commitModePR && compact {
						return p.tr("提交并创建 PR", "Commit & create PR")
					}
					return p.tr("提交更改", "Commit changes")
				}).Style(s.FontSize(16), s.FontWeight(s.Semibold), s.NoShrink(true))

				myui.Dynamic(func() {
					st := g.status.Get()
					if st != nil && !st.Detached && st.Branch != "" {
						rheaPillBadge(st.Branch, icGitBranch, colTextSecondary, colSurfaceSubtle, colHairline)
					}
				})

				if !p.local && p.name != "" {
					rheaPillBadge(p.name+p.tr(" (远端)", " (Remote)"), nil, colTextSecondary, colSurfaceSubtle, colHairline)
				}

				myui.Box().Style(s.Grow(1))
				if !compact {
					iconBtn(icClose, p.tr("关闭", "Close"), func() {
						if !g.dialogRunning.Peek() {
							g.commitDialogOpen.Set(false)
						}
					}).Disabled(g.dialogRunning.Get)
				}
			})

			// Scrollable body for desktop (mobile pickerSheet already wraps body in a ScrollView).
			renderDialogBody := func() {
				// 1. Committed/pushed status notice.
				myui.Show(g.dialogCommitDone.Get, func() {
					myui.Row().Style(
						s.Width(s.Fill), s.Padding(8, 10), s.Gap(8), s.Align(s.Center),
						s.Radius(rheaRadiusField), s.Background(colSuccessWash),
						s.BorderWidth(1), s.BorderColor(s.Palette.Success.Alpha(0.28)),
					).Children(func() {
						glyph(icDone, 14, s.Palette.Success)
						myui.Text(func() string {
							if g.dialogPushDone.Get() {
								return p.tr("提交与推送已完成，继续操作将仅创建 PR。", "Commit and push succeeded; continuing will only create the PR.")
							}
							return p.tr("本地更改已提交，继续操作将跳过提交步骤。", "Changes are already committed; continuing will skip committing.")
						}).Style(s.FontSize(12), s.TextColor(s.Palette.Text), s.Grow(1), s.MinWidth(0))
					})
				})

				// 2. Clean working tree with existing ahead/publishable commits notice.
				myui.Show(func() bool {
					if g.dialogCommitDone.Get() {
						return false
					}
					st := g.status.Get()
					return len(nonConflictChanges(st)) == 0 && st != nil && (st.Ahead > 0 || st.CanPublish)
				}, func() {
					myui.Row().Style(
						s.Width(s.Fill), s.Padding(8, 10), s.Gap(8), s.Align(s.Center),
						s.Radius(rheaRadiusField), s.Background(colSurfaceSubtle),
						s.BorderWidth(1), s.BorderColor(colHairline),
					).Children(func() {
						glyph(icUpload, 14, colTextSecondary)
						myui.Text(func() string {
							ahead := 0
							if st := g.status.Get(); st != nil {
								ahead = st.Ahead
							}
							return p.tr(
								fmt.Sprintf("工作区没有待提交的文件，将直接推送已有提交（领先 %d 个提交）。", ahead),
								fmt.Sprintf("No uncommitted files; will push existing commits (%d ahead).", ahead),
							)
						}).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.Grow(1), s.MinWidth(0))
					})
				})

				// 3. File selection section: keep the compact Show(dialogFilesExpanded) wrapper
				// outside selection/status Dynamics so toggling checkboxes or refreshing status
				// never replays collapseRevealMotion.
				hasChanges := func() bool {
					if g.dialogCommitDone.Get() {
						return false
					}
					return len(nonConflictChanges(g.status.Get())) > 0
				}
				myui.Show(hasChanges, func() {
					type dialogSelStats struct {
						total, selected, added, deleted int
						all, mixed                      bool
					}
					selStats := myui.NewMemo(func() dialogSelStats {
						changes := nonConflictChanges(g.status.Get())
						selected := g.dialogSelectedPaths.Get()
						selSet := make(map[string]bool, len(selected))
						for _, pth := range selected {
							selSet[pth] = true
						}
						st := dialogSelStats{total: len(changes)}
						for _, c := range changes {
							if selSet[c.Path] {
								st.selected++
								st.added += c.Added
								st.deleted += c.Deleted
							}
						}
						st.all = st.selected == st.total && st.total > 0
						st.mixed = st.selected > 0 && st.selected < st.total
						return st
					})
					selSummaryFn := func() string {
						st := selStats.Get()
						return p.tr(
							fmt.Sprintf("已选 %d/%d 个文件", st.selected, st.total),
							fmt.Sprintf("%d/%d files selected", st.selected, st.total),
						)
					}
					toggleAll := func() {
						if g.dialogRunning.Peek() {
							return
						}
						changes := nonConflictChanges(g.status.Peek())
						selected := g.dialogSelectedPaths.Peek()
						selSet := make(map[string]bool, len(selected))
						for _, pth := range selected {
							selSet[pth] = true
						}
						selCount := 0
						for _, c := range changes {
							if selSet[c.Path] {
								selCount++
							}
						}
						if selCount == len(changes) && len(changes) > 0 {
							g.dialogSelectedPaths.Set(nil)
						} else {
							all := make([]string, 0, len(changes))
							for _, c := range changes {
								all = append(all, c.Path)
							}
							g.dialogSelectedPaths.Set(all)
						}
					}

					renderList := func() {
						listBody := func() {
							myui.Dynamic(func() {
								changes := nonConflictChanges(g.status.Get())
								myui.Column().Style(s.Width(s.Fill)).Children(func() {
									for i, c := range changes {
										c := c
										toggleFile := func() {
											if g.dialogRunning.Peek() {
												return
											}
											cur := slices.Clone(g.dialogSelectedPaths.Peek())
											if idx := slices.Index(cur, c.Path); idx >= 0 {
												cur = slices.Delete(cur, idx, idx+1)
											} else {
												cur = append(cur, c.Path)
											}
											g.dialogSelectedPaths.Set(cur)
										}
										stCode := c.Status
										if stCode == "?" {
											stCode = "A"
										}
										rowStyle := []s.Attr{
											s.Width(s.Fill), s.Height(pickerDimension(30, 44)), s.Padding(0, 10), s.Gap(8), s.Align(s.Center),
											s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer),
										}
										if i < len(changes)-1 {
											rowStyle = append(rowStyle, s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline))
										}
										myui.Row().Style(rowStyle...).Focusable().Role(myui.RoleButton).Label(p.tr("选择 ", "Select ") + c.Path).OnClick(toggleFile).Children(func() {
											myui.Dynamic(func() {
												gitCheckboxGlyph(slices.Contains(g.dialogSelectedPaths.Get(), c.Path), false)
											})
											myui.Text(stCode).Style(s.Font("monospace"), s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(changeStatusColor(stCode)), s.Width(13), s.NoShrink(true))
											myui.Text(c.Path).Style(s.Font("monospace"), s.FontSize(12), s.TextColor(s.Palette.Text), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
											gitStats(c.Added, c.Deleted)
										})
									}
								})
							})
						}
						if compact {
							myui.Column().Style(
								s.Width(s.Fill), s.Radius(rheaRadiusField), s.Overflow(s.Clip),
								s.Background(colCanvasBg), s.BorderWidth(1), s.BorderColor(colHairline),
							).Children(listBody)
						} else {
							myui.ScrollView().Style(
								s.Width(s.Fill), s.MaxHeight(124), s.Radius(rheaRadiusField), s.Overflow(s.Clip),
								s.Background(colCanvasBg), s.BorderWidth(1), s.BorderColor(colHairline),
							).Children(listBody)
						}
					}

					if compact {
						myui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
							myui.Row().Style(
								s.Width(s.Fill), s.MinHeight(44), s.Padding(0, 10), s.Gap(8), s.Align(s.Center),
								s.Radius(rheaRadiusField), s.Background(colSurfaceSubtle),
								s.BorderWidth(1), s.BorderColor(colHairline),
								s.Cursor(s.CursorPointer),
							).Focusable().Role(myui.RoleButton).Label(selSummaryFn).OnClick(func() {
								g.dialogFilesExpanded.Update(func(v bool) bool { return !v })
							}).Children(func() {
								glyph(icPanelChanges, 15, colTextSecondary)
								myui.Text(selSummaryFn).Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.Grow(1), s.MinWidth(0))
								myui.Dynamic(func() {
									st := selStats.Get()
									gitStats(st.added, st.deleted)
								})
								foldChevron(g.dialogFilesExpanded.Get, 13, colTextTertiary)
							})
							myui.Show(g.dialogFilesExpanded.Get, func() {
								myui.Column().Style(s.Width(s.Fill), s.Gap(6), collapseRevealMotion()).Children(func() {
									myui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Align(s.Center), s.Gap(6), s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Label(p.tr("全选", "Select all")).OnClick(toggleAll).Children(func() {
										myui.Dynamic(func() {
											st := selStats.Get()
											gitCheckboxGlyph(st.all, st.mixed)
										})
										myui.Text(p.tr("全选", "Select all")).Style(s.FontSize(12), s.TextColor(colTextSecondary))
									})
									renderList()
								})
							})
						})
						return
					}

					myui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
						myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
							myui.Text(selSummaryFn).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
							myui.Dynamic(func() {
								st := selStats.Get()
								gitStats(st.added, st.deleted)
							})
							myui.Box().Style(s.Grow(1))
							myui.Row().Style(s.Align(s.Center), s.Gap(6), s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Label(p.tr("全选", "Select all")).OnClick(toggleAll).Children(func() {
								myui.Dynamic(func() {
									st := selStats.Get()
									gitCheckboxGlyph(st.all, st.mixed)
								})
								myui.Text(p.tr("全选", "Select all")).Style(s.FontSize(12), s.TextColor(colTextSecondary))
							})
						})
						renderList()
					})
				})

				// Commit message & Amend section (shown when commit step is still pending and needed)
				myui.Show(func() bool {
					if g.dialogCommitDone.Get() {
						return false
					}
					st := g.status.Get()
					return len(nonConflictChanges(st)) > 0 || g.dialogAmend.Get()
				}, func() {
					myui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
						// Label rows share one height so the label-to-field gap matches the PR fields.
						myui.Row().Style(s.Width(s.Fill), s.Height(22), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
							myui.Text(p.tr("提交信息", "Commit message")).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
							myui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
								p.renderCommitDraftButton(g, viewCtx, func() bool {
									return g.dialogRunning.Get()
								})
								myui.Text(func() string {
									line, _, _ := strings.Cut(g.commitMsg.Get(), "\n")
									return fmt.Sprintf("%d/50", utf8.RuneCountInString(line))
								}).Style(s.FontSize(11), s.Dynamic(func() s.Attr {
									line, _, _ := strings.Cut(g.commitMsg.Get(), "\n")
									n := utf8.RuneCountInString(line)
									if n > 72 {
										return s.TextColor(s.Palette.Danger)
									}
									if n > 50 {
										return s.TextColor(s.Palette.Warning)
									}
									return s.TextColor(colTextTertiary)
								}))
							})
						})
						myui.TextAreaBase(g.commitMsg).Lines(1, 3).Placeholder(p.tr("改了什么，为什么", "What changed and why")).Disabled(g.dialogRunning.Get).OnChange(func() {
							if g.commitDrafting.Peek() {
								p.cancelCommitDraft(g)
							}
						}).Label(p.tr("提交对话框信息", "Dialog commit message")).Style(
							s.Width(s.Fill), s.Padding(8, 10), s.Radius(rheaRadiusField),
							s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
							s.FocusWithin(s.BorderColor(colFocusBorder)),
							s.FontSize(13), s.LineHeight(1.4),
						)
						amendLabel := p.tr("修改上一次提交 (Amend)", "Amend last commit")
						myui.Row().Style(s.Align(s.Center), s.Gap(7), s.Height(pickerDimension(24, 36)), s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Label(amendLabel).Disabled(g.dialogRunning.Get).OnClick(func() {
							g.dialogAmend.Update(func(v bool) bool { return !v })
						}).Children(func() {
							myui.Dynamic(func() {
								gitCheckboxGlyph(g.dialogAmend.Get(), false)
							})
							myui.Text(amendLabel).Style(s.FontSize(12), s.TextColor(colTextSecondary))
						})
					})
				})

				// 3-mode segmented selector: Commit / Commit & Push / Commit, Push & PR
				myui.Dynamic(func() {
					mode := g.commitDialogMode.Get()
					prTabLabel := p.tr("提交、推送并创建 PR", "Commit, Push & PR")
					if compact {
						prTabLabel = p.tr("提交并建 PR", "Commit & PR")
					}
					trackH := pickerDimension(32, 38)
					itemH := pickerDimension(24, 30)
					choice := func(label string, active bool, onClick func()) {
						st := s.Of(
							s.Height(itemH), s.Padding(0, 10), s.Radius(rheaRadiusControl-2),
							s.Align(s.Center), s.Justify(s.Center),
							s.Grow(1), s.MinWidth(0), s.Cursor(s.CursorPointer),
						)
						fg := colTextSecondary
						w := s.Regular
						if active {
							st = s.Of(st, s.Background(colTabActive), s.Shadow(colTabShadow))
							fg = s.Palette.Text
							w = s.Medium
						} else {
							st = s.Of(st, s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)))
						}
						myui.Row().Style(st).Focusable().Role(myui.RoleButton).Label(label).OnClick(onClick).Children(func() {
							myui.Text(label).Style(s.FontSize(12), s.FontWeight(w), s.TextColor(fg), s.NoWrap(true))
						})
					}
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2),
						s.Width(s.Fill), s.Height(trackH), s.Padding(3), s.Radius(rheaRadiusField),
						s.Background(colTabTrack), s.BorderWidth(1), s.BorderColor(colHairline), s.NoShrink(true),
					).Children(func() {
						choice(p.tr("提交", "Commit"), mode == commitModeCommit, func() {
							if !g.dialogRunning.Peek() {
								g.commitDialogMode.Set(commitModeCommit)
							}
						})
						choice(p.tr("提交并推送", "Commit & Push"), mode == commitModePush, func() {
							if !g.dialogRunning.Peek() {
								g.commitDialogMode.Set(commitModePush)
							}
						})
						choice(prTabLabel, mode == commitModePR, func() {
							if !g.dialogRunning.Peek() {
								g.commitDialogMode.Set(commitModePR)
							}
						})
					})
				})

				// PR configuration section, flat and full width under a hairline rule
				myui.Show(func() bool { return g.commitDialogMode.Get() == commitModePR }, func() {
					// Flat section on both layouts: a card here indents its fields past the
					// commit form above and leaves one dialog with two form columns.
					prSectionStyle := s.Of(
						s.Width(s.Fill), s.Padding(10, 0, 0, 0), s.Gap(10),
						s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
						collapseRevealMotion(),
					)
					myui.Column().Style(prSectionStyle).Children(func() {
						// Source -> Target branch row + AI redraft button
						myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
							myui.Dynamic(func() {
								head := ""
								if st := g.status.Get(); st != nil {
									head = st.Branch
								}
								if head == "" {
									head = p.tr("无分支", "Detached")
								}
								myui.Row().Style(
									s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5),
									s.Height(pickerDimension(26, 30)), s.Padding(0, 9), s.Radius(rheaRadiusKeycap+2),
									s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
									s.NoShrink(true),
								).Children(func() {
									glyph(icGitBranch, 12, colTextSecondary)
									myui.Text(head).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.NoWrap(true))
								})
							})
							myui.Text("→").Style(s.FontSize(12), s.TextColor(colTextTertiary), s.NoShrink(true))

							baseAnchor := myui.Row().Style(
								s.Height(pickerDimension(26, 30)), s.Padding(0, 9), s.Gap(5), s.Align(s.Center),
								s.Radius(rheaRadiusKeycap+2), s.Background(colSurfaceSubtle),
								s.BorderWidth(1), s.BorderColor(colHairlineFirm),
								s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer), s.NoShrink(true),
							).Focusable().Role(myui.RoleButton).Label(p.tr("目标分支", "Target branch")).Disabled(g.dialogRunning.Get).OnClick(func() {
								next := !g.dialogBaseMenuOpen.Peek()
								g.dialogBaseMenuOpen.Set(next)
								if next {
									g.dialogBaseFilter.Set("")
									loadBranches()
								}
							})
							baseAnchor.Children(func() {
								myui.Text(func() string {
									if b := g.dialogBaseBranch.Get(); b != "" {
										return b
									}
									return p.tr("选择目标分支", "Choose target")
								}).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.NoWrap(true))
								glyph(icChevDown, 11, colTextTertiary)
							})

							adaptivePicker(baseAnchor, g.dialogBaseMenuOpen, p.tr("选择目标分支", "Target branch"), sheetList, p.panelTarget.lang, func(menuPanel myui.Element) {
								locationPanel(menuPanel, 240)
								menuPanel.Style(s.Padding(0), s.Gap(0)).Children(func() {
									embeddedSearch(g.dialogBaseFilter, func() string { return p.tr("筛选分支", "Filter branches") }, p.panelTarget.lang, false)
									myui.ScrollView().Scrollbars(false).Style(s.MaxHeight(200), s.Width(s.Fill)).Children(func() {
										myui.Dynamic(func() {
											q := strings.ToLower(strings.TrimSpace(g.dialogBaseFilter.Get()))
											curBase := g.dialogBaseBranch.Get()
											st := g.status.Get()
											remoteName := ""
											if st != nil {
												remoteName = st.Remote
											}
											// Deduplicate candidate short names across default, local, and remote branches.
											var cands []string
											addCand := func(name string) {
												name = normalizeBaseShortName(name, remoteName)
												if name == "" || slices.Contains(cands, name) {
													return
												}
												cands = append(cands, name)
											}
											if st != nil {
												addCand(st.DefaultBranch)
												addCand(st.BaseBranch)
											}
											for _, b := range g.branches.Get() {
												addCand(b)
											}
											for _, rb := range g.remoteBranches.Get() {
												addCand(rb)
											}
											myui.Column().Style(s.Width(s.Fill), s.Padding(4), s.Gap(2)).Children(func() {
												for _, name := range cands {
													name := name
													if q != "" && !strings.Contains(strings.ToLower(name), q) {
														continue
													}
													sel := name == curBase
													myui.Row().Style(
														s.Width(s.Fill), s.Height(pickerDimension(30, 44)), s.Padding(0, 10), s.Gap(8), s.Align(s.Center),
														s.Radius(rheaRadiusControl), selectableRow(sel), s.Cursor(s.CursorPointer),
													).Focusable().Role(myui.RoleButton).Label(name).OnClick(func() {
														g.dialogBaseBranch.Set(name)
														g.dialogBaseMenuOpen.Set(false)
													}).Children(func() {
														glyph(icGitBranch, 13, colTextSecondary)
														myui.Text(name).Style(s.FontSize(12.5), s.Grow(1), s.MinWidth(0), s.MaxLines(1))
														if sel {
															glyph(icCheck, 13, colBarInk)
														}
													})
												}
											})
										})
									})
								})
							}, myui.Placement{Side: myui.SideBottom, Align: s.Start, Offset: 4})

							myui.Box().Style(s.Grow(1))

							draftBtnLabel := func() string {
								if g.dialogDrafting.Get() {
									return p.tr("起草中…", "Drafting…")
								}
								return p.tr("AI 重新起草", "AI Redraft")
							}
							myui.Row().Style(
								s.Height(pickerDimension(26, 30)), s.Padding(0, 8), s.Gap(5), s.Align(s.Center),
								s.Radius(rheaRadiusKeycap+2), s.Hover(s.Background(colRowHover)),
								s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)),
								s.Cursor(s.CursorPointer), s.NoShrink(true),
							).Focusable().Role(myui.RoleButton).Label(draftBtnLabel).Disabled(func() bool {
								return g.dialogDrafting.Get() || g.dialogRunning.Get()
							}).OnClick(func() {
								requestPRDraft(true)
							}).Children(func() {
								myui.Dynamic(func() {
									if g.dialogDrafting.Get() {
										myui.Spinner().Style(s.Width(12), s.Height(12))
									} else {
										glyph(icSparkles, 13, colAccentTint)
									}
								})
								myui.Text(draftBtnLabel).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.NoWrap(true))
							})
						})

						// Same-branch block warning card
						myui.Dynamic(func() {
							st := g.status.Get()
							head := ""
							if st != nil && !st.Detached {
								head = st.Branch
							}
							base := strings.TrimSpace(g.dialogBaseBranch.Get())
							if head == "" || base == "" || head != base {
								return
							}
							newBranchMode := g.dialogNewBranchMode.Get()
							myui.Column().Style(
								s.Width(s.Fill), s.Padding(10, 12), s.Gap(8),
								s.Radius(rheaRadiusField), s.Background(colWarnWash),
								s.BorderWidth(1), s.BorderColor(s.Palette.Warning.Alpha(0.35)),
							).Children(func() {
								myui.Row().Style(s.Width(s.Fill), s.Align(s.Start), s.Gap(8)).Children(func() {
									myui.Row().Style(s.Padding(2, 0, 0, 0), s.NoShrink(true)).Children(func() {
										glyph(icAlert, 15, s.Palette.Warning)
									})
									myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
										myui.Text(fmt.Sprintf(
											p.tr("源分支与目标分支均为 %s，无法直接创建 PR。", "Source and target branches are both %s; cannot create a PR."),
											head,
										)).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
										myui.Text(p.tr(
											"请切换目标分支，或先从当前更改新建功能分支。",
											"Choose a different target branch, or create a feature branch from your changes.",
										)).Style(s.FontSize(12), s.TextColor(colTextSecondary))
									})
								})
								if !newBranchMode {
									createBtnLabel := p.tr("+ 新建分支并继续", "+ Create branch & continue")
									// Line the button up under the warning copy, not the card edge.
									myui.Row().Style(s.Width(s.Fill), s.Padding(0, 0, 0, 24)).Children(func() {
										myui.Row().Style(
											s.Height(pickerDimension(28, 36)), s.Padding(0, 11), s.Radius(rheaRadiusKeycap+2),
											s.Align(s.Center), s.Justify(s.Center),
											s.Background(s.LightDark(s.Hex("#ffffff"), s.Hex("#262626"))),
											s.BorderWidth(1), s.BorderColor(colHairlineFirm),
											s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
											s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)),
											s.Cursor(s.CursorPointer), s.NoShrink(true),
										).Focusable().Role(myui.RoleButton).Label(createBtnLabel).Disabled(g.dialogRunning.Get).OnClick(func() {
											g.dialogNewBranchInput.Set("")
											g.dialogNewBranchMode.Set(true)
										}).Children(func() {
											myui.Text(createBtnLabel).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.NoWrap(true))
										})
									})
								} else {
									myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
										myui.TextInput(g.dialogNewBranchInput).Placeholder("feat/my-change").OnSubmit(createBranchInline).AutoFocus().Style(s.Grow(1), s.MinWidth(0), formField()).Label(p.tr("新分支名称", "New branch name"))
										sizedActionBtn(p.tr("创建并切换", "Create & switch"), pickerDimension(30, 38), true, createBranchInline).Disabled(func() bool {
											return g.dialogRunning.Get() || strings.TrimSpace(g.dialogNewBranchInput.Get()) == ""
										})
										sizedActionBtn(p.tr("取消", "Cancel"), pickerDimension(30, 38), false, func() {
											g.dialogNewBranchMode.Set(false)
										}).Disabled(g.dialogRunning.Get)
									})
								}
							})
						})

						// PR Title + Draft badge
						myui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
							myui.Row().Style(s.Height(18), s.Align(s.Center), s.Gap(7)).Children(func() {
								myui.Text(p.tr("PR 标题", "PR title")).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
								myui.Dynamic(func() {
									if g.dialogDrafting.Get() {
										rheaPillBadge(p.tr("AI 起草中…", "AI drafting…"), icSparkles, colAccentTint, colSurfaceRaised, colHairline)
										return
									}
									switch g.dialogDraftSource.Get() {
									case "ai":
										rheaPillBadge(p.tr("AI 已起草", "AI drafted"), icSparkles, colAccentTint, colSurfaceRaised, colHairline)
									case "commits":
										rheaPillBadge(p.tr("基于提交起草", "From commits"), nil, colTextSecondary, colSurfaceRaised, colHairline)
									}
								})
							})
							myui.TextInput(g.dialogPRTitle).Placeholder(p.tr("输入 PR 标题", "Enter PR title")).Disabled(g.dialogRunning.Get).OnChange(func() {
								g.dialogPRDirty = true
							}).Style(
								s.Width(s.Fill), s.Height(pickerDimension(34, 40)), s.Padding(0, 10), s.Radius(rheaRadiusField),
								s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
								s.FocusWithin(s.BorderColor(colFocusBorder)), s.FontSize(13),
							).Label(p.tr("PR 标题", "PR title"))
						})

						// PR Description
						myui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
							myui.Row().Style(s.Height(18), s.Align(s.Center)).Children(func() {
								myui.Text(p.tr("PR 描述", "PR description")).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
							})
							myui.TextAreaBase(g.dialogPRBody).Lines(3, 6).Placeholder(p.tr("补充改动摘要与验证说明", "Summary of changes and verification")).Disabled(g.dialogRunning.Get).OnChange(func() {
								g.dialogPRDirty = true
							}).Style(
								s.Width(s.Fill), s.Padding(9, 10), s.Radius(rheaRadiusField),
								s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
								s.FocusWithin(s.BorderColor(colFocusBorder)),
								s.FontSize(12.5), s.LineHeight(1.45),
							).Label(p.tr("PR 描述", "PR description"))
						})

						// Draft PR checkbox
						draftLabel := p.tr("作为草稿创建 (Draft PR)", "Create as draft PR")
						myui.Row().Style(s.Align(s.Center), s.Gap(7), s.Height(pickerDimension(24, 36)), s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Label(draftLabel).Disabled(g.dialogRunning.Get).OnClick(func() {
							g.dialogPRDraft.Update(func(v bool) bool { return !v })
						}).Children(func() {
							myui.Dynamic(func() {
								gitCheckboxGlyph(g.dialogPRDraft.Get(), false)
							})
							myui.Text(draftLabel).Style(s.FontSize(12.5), s.TextColor(s.Palette.Text))
						})
					})
				})

				// In-dialog running progress or human-readable failure card
				myui.Dynamic(func() {
					if g.dialogRunning.Get() {
						if stage := g.dialogStageLabel.Get(); stage != "" {
							myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Padding(6, 10), s.Radius(rheaRadiusField), s.Background(colSurfaceSubtle)).Children(func() {
								myui.Spinner().Style(s.Width(14), s.Height(14))
								myui.Text(stage).Style(s.FontSize(12), s.TextColor(colTextSecondary))
							})
						}
						return
					}
					fail := g.dialogFailure.Get()
					if fail == nil || fail.err == nil {
						return
					}
					fe := classifyGitError(fail.err, p.panelTarget.lang)
					renderGitErrorCard(fe, p.panelTarget.lang, g.dialogRunning.Get, g.dialogFailureDetails, gitErrorCardActions{
						onRetry:        runCommitPRFlow,
						onPullThenPush: pullThenResumeFlow,
						onAskAgent: func() {
							g.commitDialogOpen.Set(false)
							branch, upstream := "", ""
							if st := g.status.Peek(); st != nil {
								branch, upstream = st.Branch, st.Upstream
							}
							p.askAgentResolveDivergence(branch, upstream)
						},
						onClose: func() {
							g.dialogFailure.Set(nil)
							g.dialogFailureDetails.Set(false)
						},
					})
				})
			}

			if compact {
				myui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(renderDialogBody)
			} else {
				myui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
					myui.Column().Style(s.Width(s.Fill), s.Gap(10), s.Padding(0, 2, 2, 0)).Children(renderDialogBody)
				})
			}

			// Footer: Explicit remote/branch/draft target + Cancel & Primary CTA
			myui.Dynamic(func() {
				st := g.status.Get()
				mode := g.commitDialogMode.Get()
				changes := nonConflictChanges(st)
				selected := g.dialogSelectedPaths.Get()
				commitDone := g.dialogCommitDone.Get()
				pushDone := g.dialogPushDone.Get()
				amend := g.dialogAmend.Get()
				draft := g.dialogPRDraft.Get()
				msg := strings.TrimSpace(g.commitMsg.Get())
				prTitle := strings.TrimSpace(g.dialogPRTitle.Get())
				baseBranch := strings.TrimSpace(g.dialogBaseBranch.Get())
				headBranch := ""
				remoteName := "origin"
				hasConflicts := false
				detached := false
				if st != nil {
					detached = st.Detached
					if !st.Detached {
						headBranch = st.Branch
					}
					if st.Remote != "" {
						remoteName = st.Remote
					}
					hasConflicts = st.Conflicts > 0
				}

				needCommit := !commitDone && (len(changes) > 0 || amend)
				sameBranch := mode == commitModePR && headBranch != "" && baseBranch != "" && headBranch == baseBranch

				disabled := g.dialogRunning.Get() || hasConflicts || sameBranch
				if needCommit && (msg == "" || (!amend && len(selected) == 0)) {
					disabled = true
				}
				if mode == commitModeCommit && !needCommit {
					disabled = true
				}
				if (mode == commitModePush || mode == commitModePR) && detached {
					disabled = true
				}
				if mode == commitModePR && (prTitle == "" || baseBranch == "" || headBranch == "") {
					disabled = true
				}

				// Build explicit target & primary button label (always names remote/branch/draft).
				var targetHint, primaryLabel string
				switch mode {
				case commitModeCommit:
					if headBranch != "" {
						targetHint = fmt.Sprintf(p.tr("当前分支：%s", "Branch: %s"), headBranch)
					}
					if amend {
						primaryLabel = p.tr("修改上一次提交", "Amend commit")
					} else {
						primaryLabel = fmt.Sprintf(p.tr("提交 %d 个文件", "Commit %d files"), len(selected))
					}
				case commitModePush:
					pushDest := remoteName
					if headBranch != "" {
						pushDest = remoteName + "/" + headBranch
					}
					targetHint = fmt.Sprintf(p.tr("远端目标：%s", "Remote target: %s"), pushDest)
					if needCommit {
						primaryLabel = fmt.Sprintf(p.tr("提交并推送 → %s", "Commit & Push → %s"), pushDest)
					} else {
						primaryLabel = fmt.Sprintf(p.tr("推送 → %s", "Push → %s"), pushDest)
					}
				case commitModePR:
					prDest := baseBranch
					if prDest == "" {
						prDest = "…"
					}
					fullDest := remoteName + "/" + prDest
					targetHint = fmt.Sprintf(p.tr("远端目标：%s · %s", "Remote target: %s · %s"), remoteName, prDest)
					switch {
					case pushDone:
						if draft {
							primaryLabel = fmt.Sprintf(p.tr("创建草稿 PR → %s", "Create Draft PR → %s"), fullDest)
						} else {
							primaryLabel = fmt.Sprintf(p.tr("创建 PR → %s", "Create PR → %s"), fullDest)
						}
					case !needCommit:
						if draft {
							primaryLabel = fmt.Sprintf(p.tr("推送并创建草稿 PR → %s", "Push & Draft PR → %s"), fullDest)
						} else {
							primaryLabel = fmt.Sprintf(p.tr("推送并创建 PR → %s", "Push & Create PR → %s"), fullDest)
						}
					default:
						if compact {
							if draft {
								primaryLabel = fmt.Sprintf(p.tr("提交并建草稿 PR → %s", "Draft PR → %s"), fullDest)
							} else {
								primaryLabel = fmt.Sprintf(p.tr("提交并建 PR → %s", "Create PR → %s"), fullDest)
							}
						} else if draft {
							primaryLabel = fmt.Sprintf(p.tr("提交、推送并创建草稿 PR → %s", "Commit, Push & Draft PR → %s"), fullDest)
						} else {
							primaryLabel = fmt.Sprintf(p.tr("提交、推送并创建 PR → %s", "Commit, Push & PR → %s"), fullDest)
						}
					}
				}

				btnH := pickerDimension(32, 42)
				myui.Row().Style(
					s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10),
					s.Padding(12, 0, 0, 0), s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline), s.NoShrink(true),
				).Children(func() {
					if !compact && targetHint != "" {
						myui.Text(targetHint).Style(s.FontSize(11.5), s.TextColor(colTextSecondary), s.MaxLines(1), s.MinWidth(0), s.Shrink(1))
					}
					myui.Row().Style(s.Align(s.Center), s.Gap(8), s.When(func() bool { return compact }, s.Width(s.Fill))).Children(func() {
						sizedActionBtn(p.tr("取消", "Cancel"), btnH, false, func() {
							if !g.dialogRunning.Peek() {
								g.commitDialogOpen.Set(false)
							}
						}).Disabled(g.dialogRunning.Get)
						btn := sizedActionBtn(primaryLabel, btnH, true, runCommitPRFlow).Disabled(func() bool { return disabled })
						btn.Style(s.Padding(0, 14))
						if compact {
							btn.Style(s.Grow(1), s.MinWidth(0))
						}
					})
				})
			})
		})
	})
}
