package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

var (
	wtSetupPreparingTitle    = [2]string{"正在准备新工作树…", "Preparing new worktree…"}
	wtSetupReadyTitle        = [2]string{"工作树已就绪", "Worktree ready"}
	wtSetupFailedTitle       = [2]string{"工作树准备失败", "Worktree setup failed"}
	wtSetupSkippedTitle      = [2]string{"已跳过工作树初始化", "Worktree setup skipped"}
	wtSetupStepCreate        = [2]string{"建立 Git 工作树", "Create Git worktree"}
	wtSetupStepCopy          = [2]string{"复制项目文件", "Copy project files"}
	wtSetupStepCopyInclude   = [2]string{"复制项目文件 (.worktreeinclude)", "Copy project files (.worktreeinclude)"}
	wtSetupStepCommand       = [2]string{"运行初始化命令", "Run setup commands"}
	wtSetupBasedOnFmt        = [2]string{"基于 %s", "Based on %s"}
	wtSetupCopiedItemsFmt    = [2]string{"已复制 %d 项", "Copied %d"}
	wtSetupCopiedShortFmt    = [2]string{"%d 项", "%d items"}
	wtSetupNoMatchFiles      = [2]string{"无匹配文件", "No matching files"}
	wtSetupStepPending       = [2]string{"等待中", "Pending"}
	wtSetupStepRunning       = [2]string{"执行中", "Running"}
	wtSetupStepCopying       = [2]string{"复制中", "Copying"}
	wtSetupStepDone          = [2]string{"已完成", "Done"}
	wtSetupStepSkipped       = [2]string{"已跳过", "Skipped"}
	wtSetupStepFailed        = [2]string{"失败", "Failed"}
	wtSetupWaitHint          = [2]string{"第一条消息会等工作树准备好再发", "First message waits until the worktree is ready"}
	wtSetupFailedHint        = [2]string{"可修复环境后重试，或跳过初始化直接发送第一条消息。", "Fix the environment and retry, or skip setup to send the first message now."}
	wtSetupOpenSettingsBtn   = [2]string{"项目工作树设置", "Project worktree settings"}
	wtSetupSkipBtn           = [2]string{"跳过并继续", "Skip & continue"}
	wtSetupSkippingBtn       = [2]string{"正在跳过…", "Skipping…"}
	wtSetupRetryBtn          = [2]string{"重试", "Retry"}
	wtSetupRetryingBtn       = [2]string{"正在重试…", "Retrying…"}
	wtSetupExitCodeFmt       = [2]string{"退出码 %d", "Exit code %d"}
	wtSetupWaitBubbleCap     = [2]string{"等待工作树就绪", "Waiting for worktree setup"}
	wtSetupUnsentBubbleCap   = [2]string{"首条消息尚未发出", "First message not sent yet"}
	wtSetupSidebarSubtitle   = [2]string{"准备工作树", "Preparing worktree"}
	wtSetupComposerHint      = [2]string{"工作树就绪后自动发送首条消息，可继续输入…", "First message sends once worktree is ready…"}
	wtSetupComposerHintMob   = [2]string{"等待工作树就绪…", "Waiting for worktree…"}
	wtSetupComposerFailed    = [2]string{"工作树准备失败，请在上方重试、调整配置或跳过…", "Worktree setup failed — retry, adjust settings, or skip above…"}
	wtSetupComposerFailedMob = [2]string{"工作树准备失败，请在上方处理…", "Worktree setup failed — resolve above…"}
	wtSetupOutputTruncated   = [2]string{"输出过长，仅保留最新部分日志", "Output truncated, showing latest logs only"}
	wtSetupCopyLogHint       = [2]string{"复制日志", "Copy log"}
	wtSetupToggleDetailHint  = [2]string{"展开或收起准备详情", "Toggle worktree setup details"}
	wtSetupDismissHint       = [2]string{"关闭工作树准备摘要", "Dismiss worktree setup summary"}
	wtSetupActionFailed      = [2]string{"操作工作树准备失败", "Worktree setup action failed"}
)

func worktreeSetupBlockingTurn(sess client.Session) bool {
	st := sess.WorktreeSetup
	if st == nil || !st.WaitForSetup {
		return false
	}
	return st.Status == protocol.WorktreeSetupRunning || st.Status == protocol.WorktreeSetupFailed
}

func worktreeSetupRunning(sess client.Session) bool {
	return sess.WorktreeSetup != nil && sess.WorktreeSetup.Status == protocol.WorktreeSetupRunning
}

func worktreeSetupFailed(sess client.Session) bool {
	return sess.WorktreeSetup != nil && sess.WorktreeSetup.Status == protocol.WorktreeSetupFailed
}

func worktreeSetupCopyText(st *protocol.WorktreeSetup) string {
	if st == nil {
		return ""
	}
	output := strings.TrimRight(st.Output, "\r\n")
	errText := strings.TrimSpace(st.Error)
	switch {
	case output != "" && errText != "":
		return output + "\n\nError: " + errText
	case output != "":
		return output
	default:
		return errText
	}
}

func worktreeSetupActionBtn(label string, height float32, primary, spinning bool, onClick func()) myui.Element {
	b, tier := actionButtonBase(label, height, primary, onClick)
	var leading func()
	if spinning {
		leading = func() {
			myui.Spinner().Label(label).Style(s.Width(12), s.Height(12))
		}
	}
	actionBtnChildren(b, tier, label, leading)
	return b
}

func worktreeSetupSignature(st *protocol.WorktreeSetup) string {
	if st == nil {
		return ""
	}
	return fmt.Sprintf("%s:%d:%s", st.SessionID, st.Revision, st.Status)
}

func (a *App) isWorktreeSetupDismissed(key client.SessionKey, st *protocol.WorktreeSetup) bool {
	if st == nil {
		return true
	}
	if st.Status == protocol.WorktreeSetupRunning || st.Status == protocol.WorktreeSetupFailed {
		return false
	}
	if a.worktreeSetupDismissed == nil {
		return false
	}
	return a.worktreeSetupDismissed[key] == worktreeSetupSignature(st)
}

func (a *App) dismissWorktreeSetup(key client.SessionKey, st *protocol.WorktreeSetup) {
	if st == nil {
		return
	}
	if a.worktreeSetupDismissed == nil {
		a.worktreeSetupDismissed = make(map[client.SessionKey]string)
	}
	a.worktreeSetupDismissed[key] = worktreeSetupSignature(st)
	a.worktreeSetupDismissRev.Set(a.worktreeSetupDismissRev.Peek() + 1)
}

func (a *App) activeWorktreeSetupVisible(sess client.Session) bool {
	if sess.WorktreeSetup == nil {
		return false
	}
	return !a.isWorktreeSetupDismissed(sess.Key(), sess.WorktreeSetup)
}

func formatWorktreeSetupElapsed(st *protocol.WorktreeSetup, now time.Time) string {
	if st == nil || st.StartedAt.IsZero() {
		return ""
	}
	end := now
	if st.FinishedAt != nil && !st.FinishedAt.IsZero() {
		end = *st.FinishedAt
	}
	d := end.Sub(st.StartedAt)
	if d < 0 {
		d = 0
	}
	secs := int(d.Round(time.Second) / time.Second)
	if secs < 60 {
		return fmt.Sprintf("%ds", secs)
	}
	mins := secs / 60
	rem := secs % 60
	if rem == 0 {
		return fmt.Sprintf("%dm", mins)
	}
	return fmt.Sprintf("%dm%ds", mins, rem)
}

func worktreeSetupStepMeta(step protocol.WorktreeSetupStep, st *protocol.WorktreeSetup, mobile bool, lang Lang) string {
	switch step.Kind {
	case protocol.WorktreeStepCreate:
		if mobile && st != nil && st.Branch != "" {
			return st.Branch
		}
		ref := step.Detail
		if ref == "" && st != nil {
			ref = st.BaseRef
		}
		if ref != "" {
			return fmt.Sprintf(wtSetupBasedOnFmt[lang], ref)
		}
		if st != nil && st.Branch != "" {
			return st.Branch
		}
		return wtSetupStepDone[lang]
	case protocol.WorktreeStepCopy:
		switch step.Status {
		case protocol.WorktreeStepPending:
			return wtSetupStepPending[lang]
		case protocol.WorktreeStepRunning:
			return wtSetupStepCopying[lang]
		case protocol.WorktreeStepSkipped:
			return wtSetupStepSkipped[lang]
		case protocol.WorktreeStepFailed:
			return wtSetupStepFailed[lang]
		default:
			n := len(step.CopiedFiles)
			if n == 0 {
				return wtSetupNoMatchFiles[lang]
			}
			if mobile {
				return fmt.Sprintf(wtSetupCopiedShortFmt[lang], n)
			}
			preview := step.CopiedFiles
			suffix := ""
			if len(preview) > 2 {
				preview = preview[:2]
				suffix = "…"
			}
			return fmt.Sprintf(wtSetupCopiedItemsFmt[lang], n) + " · " + strings.Join(preview, ", ") + suffix
		}
	case protocol.WorktreeStepCommand:
		switch step.Status {
		case protocol.WorktreeStepPending:
			return wtSetupStepPending[lang]
		case protocol.WorktreeStepRunning:
			return wtSetupStepRunning[lang]
		case protocol.WorktreeStepSkipped:
			return wtSetupStepSkipped[lang]
		case protocol.WorktreeStepFailed:
			return wtSetupStepFailed[lang]
		default:
			return wtSetupStepDone[lang]
		}
	default:
		return step.Detail
	}
}

func worktreeSetupStepLabel(step protocol.WorktreeSetupStep, mobile bool, lang Lang) string {
	switch step.Kind {
	case protocol.WorktreeStepCreate:
		return wtSetupStepCreate[lang]
	case protocol.WorktreeStepCopy:
		if step.HasIncludeFile && !mobile {
			return wtSetupStepCopyInclude[lang]
		}
		return wtSetupStepCopy[lang]
	case protocol.WorktreeStepCommand:
		return wtSetupStepCommand[lang]
	default:
		return string(step.Kind)
	}
}

func worktreeSetupStepIcon(status protocol.WorktreeSetupStepStatus) {
	switch status {
	case protocol.WorktreeStepDone:
		glyph(icStatusDone, 14, s.Palette.Success)
	case protocol.WorktreeStepRunning:
		thinkingSpinnerSized(14)
	case protocol.WorktreeStepFailed:
		glyph(icStatusFailed, 14, s.Palette.Danger)
	case protocol.WorktreeStepSkipped:
		glyph(icMinus, 13, colTextTertiary)
	default:
		planPendingDot()
	}
}

// worktreeSetupDock renders the worktree preparation card docked directly above
// the composer, showing 3-step progress, streaming initialization logs, first-message
// wait notice, and failure retry/skip recovery across desktop, tablet, and mobile.
func (a *App) worktreeSetupDock(mode layoutMode) {
	initialExpanded := false
	if initSetup := a.activeSess.Peek().WorktreeSetup; initSetup != nil {
		initialExpanded = initSetup.Status == protocol.WorktreeSetupRunning || initSetup.Status == protocol.WorktreeSetupFailed
	}
	expanded := myui.NewSignal(initialExpanded)
	busyAction := myui.NewSignal("")
	tick := myui.NewSignal(time.Now())
	logScroll := myui.NewScrollState()
	logAutoFollow := true

	ctx := myui.Current()
	mounted := true
	var cancelTick func()
	stopTick := func() {
		if cancelTick != nil {
			cancelTick()
			cancelTick = nil
		}
	}
	var scheduleTick func()
	scheduleTick = func() {
		stopTick()
		if !mounted || ctx == nil {
			return
		}
		st := a.activeSess.Peek().WorktreeSetup
		if st == nil || st.Status != protocol.WorktreeSetupRunning {
			return
		}
		cancelTick = ctx.After(time.Second, func() {
			cancelTick = nil
			if !mounted {
				return
			}
			tick.Set(time.Now())
			scheduleTick()
		})
	}
	myui.OnCleanup(func() {
		mounted = false
		stopTick()
	})

	type setupWatchKey struct {
		key    client.SessionKey
		status protocol.WorktreeSetupStatus
		has    bool
	}
	watchInit := false
	myui.Watch(func() setupWatchKey {
		sess := a.activeSess.Get()
		if sess.WorktreeSetup == nil {
			return setupWatchKey{key: sess.Key()}
		}
		return setupWatchKey{
			key:    sess.Key(),
			status: sess.WorktreeSetup.Status,
			has:    true,
		}
	}, func(cur, prev setupWatchKey) {
		if !watchInit {
			watchInit = true
			if cur.has && cur.status == protocol.WorktreeSetupRunning {
				scheduleTick()
			}
			return
		}
		if !cur.has {
			stopTick()
			busyAction.Set("")
			return
		}
		if cur.status == protocol.WorktreeSetupRunning {
			scheduleTick()
		} else {
			stopTick()
		}
		switch {
		case cur.key != prev.key:
			busyAction.Set("")
			logAutoFollow = true
			expanded.Set(cur.status == protocol.WorktreeSetupRunning || cur.status == protocol.WorktreeSetupFailed)
		case (cur.status == protocol.WorktreeSetupDone || cur.status == protocol.WorktreeSetupSkipped) &&
			(prev.status == protocol.WorktreeSetupRunning || prev.status == protocol.WorktreeSetupFailed):
			// Auto-collapse into a compact single-line summary once finished.
			expanded.Set(false)
		case cur.status == protocol.WorktreeSetupFailed && prev.status != protocol.WorktreeSetupFailed:
			logAutoFollow = true
			expanded.Set(true)
		case cur.status == protocol.WorktreeSetupRunning && prev.status != protocol.WorktreeSetupRunning:
			logAutoFollow = true
			expanded.Set(true)
		}
	})

	type logScrollSnap struct {
		y    float32
		maxY float32
	}
	myui.Watch(func() logScrollSnap {
		return logScrollSnap{y: logScroll.Y(), maxY: logScroll.MaxY()}
	}, func(cur, prev logScrollSnap) {
		if cur.maxY <= 0 {
			return
		}
		if cur.maxY > prev.maxY {
			if logAutoFollow {
				logScroll.ScrollTo(0, cur.maxY)
			}
			return
		}
		if cur.y != prev.y {
			logAutoFollow = cur.maxY-cur.y <= 8
		}
	})

	visible := func() bool {
		a.worktreeSetupDismissRev.Get()
		return a.activeWorktreeSetupVisible(a.activeSess.Get())
	}

	openProjectSettings := func() {
		sess := a.activeSess.Peek()
		hostID := sess.HostID
		if hostID == "" {
			hostID = a.activeKey.Peek().HostID
		}
		shell := a.shellApp()
		if hostID != "" {
			shell.settingsHost.Set(hostID)
		}
		if sess.WorkspaceID != "" {
			shell.settingsWorktreeProjectID.Set(sess.WorkspaceID)
		}
		a.visitSettings(settingsSecWorktrees)
	}

	runAction := func(retry bool) {
		mgr, ok := a.client.(client.WorktreeSetupManager)
		if !ok || busyAction.Peek() != "" {
			return
		}
		key := a.activeKey.Peek()
		if key.SessionID == "" {
			return
		}
		if retry {
			busyAction.Set("retry")
		} else {
			busyAction.Set("skip")
		}
		go func() {
			reqCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			var err error
			if retry {
				_, err = mgr.RetryWorktreeSetup(reqCtx, key)
			} else {
				_, err = mgr.SkipWorktreeSetup(reqCtx, key)
			}
			a.postUI(func() {
				if !mounted {
					return
				}
				busyAction.Set("")
				if err != nil {
					a.notifyToast(wtSetupActionFailed[a.lang.Peek()]+": "+formatClientErr(a.strPeek(), err), "error")
				}
			})
		}()
	}

	myui.Show(visible, func() {
		myui.Column().Style(s.Width(s.Fill), dockRevealMotion()).Children(func() {
			// Keep the card shell, header controls, and expanded Show wrapper outside Dynamic so
			// streaming setup progress or unrelated session summaries never replay Enter/Exit.
			myui.Column().Style(
				s.Width(s.Fill), s.Radius(rheaRadiusPane), s.Overflow(s.Clip),
				s.Background(colComposerBg),
				s.BorderWidth(1),
				s.Dynamic(func() s.Attr {
					if st := a.activeSess.Get().WorktreeSetup; st != nil && st.Status == protocol.WorktreeSetupFailed {
						return s.BorderColor(s.Palette.Danger.Alpha(0.32))
					}
					return s.BorderColor(colHairlineFirm)
				}),
				s.Shadow(colComposerLift),
			).Children(func() {
				// Card header row
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center),
					s.Justify(s.SpaceBetween), s.Gap(8),
					s.Dynamic(func() s.Attr {
						if expanded.Get() {
							return s.Padding(10, 14)
						}
						return s.Padding(8, 14)
					}),
				).Children(func() {
					// Left clickable toggle area
					toggleLabel := func() string { return wtSetupToggleDetailHint[a.lang.Get()] }
					toggleRow := myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8),
						s.Grow(1), s.MinWidth(0), s.Cursor(s.CursorPointer),
					).Focusable().Role(myui.RoleButton).Label(toggleLabel).OnClick(func() {
						expanded.Set(!expanded.Peek())
					})
					toggleRow.Children(func() {
						myui.Dynamic(func() {
							sess := a.activeSess.Get()
							st := sess.WorktreeSetup
							if st == nil {
								return
							}
							lang := a.lang.Get()
							mobile := mode == layoutMobile
							isFailed := st.Status == protocol.WorktreeSetupFailed

							headerTitle := wtSetupPreparingTitle[lang]
							switch st.Status {
							case protocol.WorktreeSetupDone:
								headerTitle = wtSetupReadyTitle[lang]
							case protocol.WorktreeSetupFailed:
								headerTitle = wtSetupFailedTitle[lang]
							case protocol.WorktreeSetupSkipped:
								headerTitle = wtSetupSkippedTitle[lang]
							}

							branchName := st.Branch
							if branchName == "" {
								branchName = sess.Branch
							}

							switch st.Status {
							case protocol.WorktreeSetupRunning:
								thinkingSpinnerSized(14)
							case protocol.WorktreeSetupDone:
								glyph(icStatusDone, 15, s.Palette.Success)
							case protocol.WorktreeSetupFailed:
								glyph(icStatusFailed, 15, s.Palette.Danger)
							default:
								glyph(icClock, 14, colTextSecondary)
							}
							myui.Text(headerTitle).Style(
								s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text),
								s.MaxLines(1), s.MinWidth(0),
							)
							if branchName != "" && !isFailed && !mobile {
								rheaPillBadge(branchName, nil, colTextSecondary, colSurfaceSubtle, colHairline)
							}
						})
					})

					// Right badges & controls
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
						myui.Dynamic(func() {
							st := a.activeSess.Get().WorktreeSetup
							if st == nil {
								return
							}
							lang := a.lang.Get()
							isFailed := st.Status == protocol.WorktreeSetupFailed
							if isFailed && st.ExitCode != nil {
								rheaPillBadge(
									fmt.Sprintf(wtSetupExitCodeFmt[lang], *st.ExitCode),
									nil, s.Palette.Danger, colDangerWash, s.Palette.Danger.Alpha(0.28),
								)
							} else if !isFailed {
								elapsedFn := func() string {
									now := tick.Get()
									return formatWorktreeSetupElapsed(st, now)
								}
								myui.Text(elapsedFn).Style(
									s.FontSize(11.5), s.TextColor(colTextTertiary), s.NoWrap(true),
								)
							}
						})
						toggleBtn := iconButtonBase(toggleLabel, func() {
							expanded.Set(!expanded.Peek())
						}).Style(s.Width(compactControl), s.Height(compactControl), s.Radius(rheaRadiusKeycap))
						toggleBtn.Children(func() {
							foldChevronDown(expanded.Get, 14, colBarInk)
						})
						myui.Dynamic(func() {
							sess := a.activeSess.Get()
							st := sess.WorktreeSetup
							if st == nil {
								return
							}
							if st.Status == protocol.WorktreeSetupDone || st.Status == protocol.WorktreeSetupSkipped {
								lang := a.lang.Get()
								iconBtn(icClose, wtSetupDismissHint[lang], func() {
									a.dismissWorktreeSetup(sess.Key(), st)
								}).Style(s.Width(compactControl), s.Height(compactControl), s.Radius(rheaRadiusKeycap))
							}
						})
					})
				})

				myui.Show(expanded.Get, func() {
					myui.Column().Style(s.Width(s.Fill), dockRevealMotion()).Children(func() {
						myui.Dynamic(func() {
							a.worktreeSetupDismissRev.Get()
							sess := a.activeSess.Get()
							st := sess.WorktreeSetup
							if st == nil || a.isWorktreeSetupDismissed(sess.Key(), st) {
								return
							}
							lang := a.lang.Get()
							cp := a.str()
							mobile := mode == layoutMobile
							isRunning := st.Status == protocol.WorktreeSetupRunning
							isFailed := st.Status == protocol.WorktreeSetupFailed
							offline := a.chatTargetHost().ConnState != client.ConnConnected
							_, hasMgr := a.client.(client.WorktreeSetupManager)
							busyAct := busyAction.Get()
							busy := busyAct != ""

							// Steps section
							myui.Column().Style(
								s.Width(s.Fill),
								s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
							).Children(func() {
								for i, step := range st.Steps {
									step := step
									bw := float32(0)
									if i < len(st.Steps)-1 {
										bw = 1
									}
									rowBg := s.Transparent
									if step.Status == protocol.WorktreeStepRunning {
										rowBg = colSurfaceSubtle.Alpha(0.55)
									}
									myui.Row().Style(
										s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center),
										s.Justify(s.SpaceBetween), s.Gap(10), s.Padding(8, 14),
										s.Background(rowBg),
										s.BorderWidth(0, 0, bw, 0), s.BorderColor(colHairline),
									).Children(func() {
										myui.Row().Style(
											s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8),
											s.Grow(1), s.MinWidth(0), s.Wrap(false),
										).Children(func() {
											worktreeSetupStepIcon(step.Status)
											labelStyle := s.Of(
												s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text),
												s.MaxLines(1), s.MinWidth(0),
											)
											if step.Kind == protocol.WorktreeStepCommand && step.Command != "" {
												labelStyle = s.Of(labelStyle, s.NoShrink(true))
											}
											myui.Text(worktreeSetupStepLabel(step, mobile, lang)).Style(labelStyle)
											if step.Kind == protocol.WorktreeStepCommand && step.Command != "" {
												cmdMaxW := float32(240)
												if mobile {
													cmdMaxW = 140
												}
												myui.Row().Style(
													s.Padding(2, 6), s.Radius(rheaRadiusKeycap),
													s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
													s.MinWidth(0), s.Shrink(1), s.MaxWidth(cmdMaxW), s.Overflow(s.Clip),
												).Children(func() {
													myui.Text(step.Command).TooltipTruncated().Style(
														s.Font("monospace"), s.FontSize(11.5), s.TextColor(colTextSecondary),
														s.MaxLines(1), s.MinWidth(0),
													)
												})
											}
										})
										meta := worktreeSetupStepMeta(step, st, mobile, lang)
										if meta != "" {
											myui.Text(meta).Style(
												s.FontSize(11.5), s.TextColor(colTextSecondary),
												s.MaxLines(1), s.NoShrink(true),
											)
										}
									})
								}
							})

							// Inline error summary bar + streaming/captured log box
							logText := strings.TrimRight(st.Output, "\r\n")
							errText := strings.TrimSpace(st.Error)
							copyText := worktreeSetupCopyText(st)
							showErrBar := isFailed && errText != ""
							if showErrBar || logText != "" {
								myui.Column().Style(
									s.Width(s.Fill), s.Padding(8, 14, 10, 14), s.Gap(8),
								).Children(func() {
									if showErrBar {
										myui.Row().Style(
											s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center),
											s.Justify(s.SpaceBetween), s.Gap(8), s.Padding(8, 12),
											s.Radius(rheaRadiusField), s.Background(colDangerWash),
											s.BorderWidth(1), s.BorderColor(s.Palette.Danger.Alpha(0.28)),
										).Children(func() {
											myui.Row().Style(
												s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8),
												s.Grow(1), s.MinWidth(0),
											).Children(func() {
												glyph(icAlert, 15, s.Palette.Danger)
												myui.Text(errText).Selectable().Style(
													s.Font("monospace"), s.FontSize(12), s.FontWeight(s.Medium),
													s.TextColor(s.Palette.Danger), s.Grow(1), s.MinWidth(0),
												)
											})
											if logText == "" {
												copyIconBtn(
													func() string { return wtSetupCopyLogHint[a.lang.Get()] },
													func() string { return cp.Copied },
													func() string { return copyText },
												).Style(s.Width(compactControl), s.Height(compactControl), s.Radius(rheaRadiusKeycap))
											}
										})
									}
									if logText != "" {
										myui.Column().Style(
											s.Width(s.Fill), s.Radius(rheaRadiusField), s.Overflow(s.Clip),
											s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
										).Children(func() {
											if st.OutputTruncated {
												myui.Row().Style(
													s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center),
													s.Padding(5, 12),
													s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
												).Children(func() {
													myui.Text(wtSetupOutputTruncated[lang]).Style(
														s.FontSize(11), s.TextColor(colTextTertiary), s.Grow(1), s.MinWidth(0),
													)
												})
											}
											myui.Box().Style(s.Width(s.Fill)).Children(func() {
												myui.ScrollView().TrackScroll(logScroll).Style(
													s.Width(s.Fill), s.MaxHeight(132), s.Padding(10, 38, 10, 12),
												).Children(func() {
													myui.Text(logText).Selectable().Style(
														s.Font("monospace"), s.FontSize(11.5), s.LineHeight(1.45),
														s.TextColor(colTextSecondary),
													)
												})
												myui.Row().Style(
													s.Position(s.Absolute), s.Top(6), s.Right(6),
												).Children(func() {
													copyIconBtn(
														func() string { return wtSetupCopyLogHint[a.lang.Get()] },
														func() string { return cp.Copied },
														func() string { return copyText },
													).Style(s.Width(compactControl), s.Height(compactControl), s.Radius(rheaRadiusKeycap))
												})
											})
										})
									}
								})
							}

							// Footer / recovery actions
							skipLabel := wtSetupSkipBtn[lang]
							if busyAct == "skip" {
								skipLabel = wtSetupSkippingBtn[lang]
							}
							retryLabel := wtSetupRetryBtn[lang]
							if busyAct == "retry" {
								retryLabel = wtSetupRetryingBtn[lang]
							}
							if isRunning {
								myui.Row().Style(
									s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center),
									s.Justify(s.SpaceBetween), s.Gap(10), s.Padding(9, 14), s.Wrap(true),
									s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
								).Children(func() {
									if st.WaitForSetup {
										myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.Grow(1), s.MinWidth(0)).Children(func() {
											glyph(icClock, 13, colTextSecondary)
											myui.Text(wtSetupWaitHint[lang]).Style(
												s.FontSize(12), s.TextColor(colTextSecondary), s.MinWidth(0), s.Grow(1),
											)
										})
									} else {
										myui.Box().Style(s.Grow(1))
									}
									if hasMgr {
										worktreeSetupActionBtn(skipLabel, pickerDimension(28, 36), false, busyAct == "skip", func() {
											runAction(false)
										}).Disabled(busy || offline)
									}
								})
							} else if isFailed {
								myui.Column().Style(
									s.Width(s.Fill), s.Gap(10), s.Padding(10, 14, 12, 14),
									s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
								).Children(func() {
									myui.Text(wtSetupFailedHint[lang]).Style(
										s.FontSize(12), s.TextColor(colTextSecondary),
									)
									if hasMgr {
										btnH := pickerDimension(30, 44)
										settingsBtn := func(grow bool) {
											b, tier := actionButtonBase(wtSetupOpenSettingsBtn[lang], btnH, false, openProjectSettings)
											if grow {
												b.Style(s.Width(s.Fill))
											}
											actionBtnChildren(b, tier, wtSetupOpenSettingsBtn[lang], func() {
												glyph(icSettings, 13, colTextSecondary)
											})
										}
										if mobile {
											myui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
												settingsBtn(true)
												myui.Row().Style(s.Direction(s.Horizontal), s.Width(s.Fill), s.Gap(10), s.Wrap(true)).Children(func() {
													worktreeSetupActionBtn(skipLabel, btnH, false, busyAct == "skip", func() {
														runAction(false)
													}).Style(s.Grow(1), s.MinWidth(0)).Disabled(busy || offline)
													worktreeSetupActionBtn(retryLabel, btnH, true, busyAct == "retry", func() {
														runAction(true)
													}).Style(s.Grow(1), s.MinWidth(0)).Disabled(busy || offline)
												})
											})
										} else {
											myui.Row().Style(s.Direction(s.Horizontal), s.Width(s.Fill), s.Justify(s.End), s.Gap(8), s.Wrap(true)).Children(func() {
												settingsBtn(false)
												worktreeSetupActionBtn(skipLabel, btnH, false, busyAct == "skip", func() {
													runAction(false)
												}).Disabled(busy || offline)
												worktreeSetupActionBtn(retryLabel, btnH, true, busyAct == "retry", func() {
													runAction(true)
												}).Disabled(busy || offline)
											})
										}
									}
								})
							}
						})
					})
				})
			})
		})
	})
}
