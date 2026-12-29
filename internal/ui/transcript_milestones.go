package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

func formatCompactTokens(n int64) string {
	if n < 1000 {
		return fmt.Sprintf("%d", n)
	}
	if n < 100000 {
		v := float64(n) / 1000.0
		if n%1000 == 0 {
			return fmt.Sprintf("%dk", n/1000)
		}
		return fmt.Sprintf("%.1fk", v)
	}
	if n < 1000000 {
		return fmt.Sprintf("%dk", (n+500)/1000)
	}
	return fmt.Sprintf("%.1fM", float64(n)/1000000.0)
}

func formatCompactionTokenDelta(before, after *int64, compact bool) string {
	suffix := " tokens"
	if compact {
		suffix = ""
	}
	switch {
	case before != nil && after != nil:
		return fmt.Sprintf("%s → %s%s", formatCompactTokens(*before), formatCompactTokens(*after), suffix)
	case before != nil:
		return fmt.Sprintf("%s%s", formatCompactTokens(*before), suffix)
	case after != nil:
		return fmt.Sprintf("→ %s%s", formatCompactTokens(*after), suffix)
	default:
		return ""
	}
}

func formatRetryAttempt(attempt, maxAttempts int, lang Lang) string {
	n := max(1, attempt)
	if maxAttempts > 0 {
		if lang == LangEN {
			return fmt.Sprintf("Retry %d/%d", n, maxAttempts)
		}
		return fmt.Sprintf("第 %d/%d 次重试", n, maxAttempts)
	}
	if lang == LangEN {
		return fmt.Sprintf("Retry %d", n)
	}
	return fmt.Sprintf("第 %d 次重试", n)
}

func formatRetryCountdown(nextAt, now time.Time, lang Lang) string {
	if nextAt.IsZero() {
		return ""
	}
	rem := int(nextAt.Sub(now).Round(time.Second).Seconds())
	if rem <= 0 {
		return [2]string{"即将重试", "retrying now"}[lang]
	}
	if lang == LangEN {
		return fmt.Sprintf("retrying in %s", workingElapsed(rem, lang))
	}
	return fmt.Sprintf("%s 后重试", workingElapsed(rem, lang))
}

func formatWaitedDuration(seconds int, lang Lang) string {
	el := workingElapsed(max(0, seconds), lang)
	if lang == LangEN {
		return "waited " + el
	}
	return "已等待 " + el
}

func singleLineSummary(raw string) string {
	fields := strings.Fields(strings.TrimSpace(raw))
	return strings.Join(fields, " ")
}

// renderCompactionRow renders a durable context compaction milestone in the transcript.
// It is never grouped into collapsible intermediate tool activity.
func (a *App) renderCompactionRow(r *transcriptRow, mode layoutMode) {
	if r == nil || r.compaction == nil {
		return
	}
	myui.Dynamic(func() {
		cp := r.compaction.Get()
		lang := a.lang.Get()
		switch cp.Status {
		case protocol.CompactionRunning:
			a.renderCompactionRunning(r, cp, lang, mode)
		case protocol.CompactionFailed, protocol.CompactionCancelled:
			a.renderCompactionError(cp, lang)
		default:
			a.renderCompactionCompleted(r, cp, lang, mode)
		}
	})
}

func (a *App) renderCompactionRunning(r *transcriptRow, cp protocol.CompactionPayload, lang Lang, mode layoutMode) {
	now := secondClock()
	started := r.createdAt
	if started.IsZero() {
		started = time.Now()
	}
	title := [2]string{"正在压缩上下文…", "Compacting context…"}[lang]
	tokens := formatCompactionTokenDelta(cp.TokensBefore, cp.TokensAfter, mode == layoutMobile)
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Width(s.Fill),
		s.MinHeight(pickerDimension(36, mobileTouchTarget)), s.Padding(6, 12), s.Margin(4, 0),
		s.Radius(rheaRadiusField), s.Background(colCanvasSubtle),
		s.BorderWidth(1), s.BorderColor(colHairline), s.MinWidth(0),
	).Children(func() {
		thinkingSpinner()
		myui.Text(title).Style(
			s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(colTextSecondary),
			s.MaxLines(1), s.NoShrink(true),
		)
		if tokens != "" {
			myui.Text(tokens).Style(
				s.Font("monospace"), s.FontSize(11.5), s.TextColor(colTextTertiary),
				s.MaxLines(1), s.MinWidth(0), s.Shrink(1),
			)
		}
		myui.Box().Style(s.Grow(1))
		myui.Text(func() string {
			sec := max(0, int(now.Get().Sub(started).Seconds()))
			return workingElapsed(sec, lang)
		}).Style(s.FontSize(11.5), s.TextColor(colTextTertiary), s.NoShrink(true), s.MaxLines(1))
	})
}

func (a *App) renderCompactionError(cp protocol.CompactionPayload, lang Lang) {
	title := [2]string{"上下文压缩失败", "Context compaction failed"}[lang]
	if cp.Status == protocol.CompactionCancelled {
		title = [2]string{"上下文压缩已取消", "Context compaction cancelled"}[lang]
	}
	detail := singleLineSummary(cp.Error)
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Width(s.Fill),
		s.MinHeight(pickerDimension(36, mobileTouchTarget)), s.Padding(8, 12), s.Margin(4, 0),
		s.Radius(rheaRadiusField), s.Background(colCanvasSubtle),
		s.BorderWidth(1), s.BorderColor(colHairline), s.MinWidth(0),
	).Children(func() {
		glyph(icStatusFailed, 14, s.Palette.Danger)
		myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			myui.Text(title).Style(
				s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Danger), s.Width(s.Fill),
			)
			if detail != "" {
				myui.Text(detail).Selectable().Style(
					s.FontSize(12), s.TextColor(colTextSecondary), s.Width(s.Fill),
				)
			}
		})
	})
}

func (a *App) renderCompactionCompleted(r *transcriptRow, cp protocol.CompactionPayload, lang Lang, mode layoutMode) {
	title := [2]string{"上下文已压缩", "Context compacted"}[lang]
	tokens := formatCompactionTokenDelta(cp.TokensBefore, cp.TokensAfter, mode == layoutMobile)
	summary := strings.TrimSpace(cp.Summary)

	if summary == "" {
		// Centered structured timeline divider when no compaction summary was recorded.
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10), s.Width(s.Fill),
			s.MinHeight(pickerDimension(28, mobileTouchTarget)), s.Padding(6, 0), s.MinWidth(0),
		).Children(func() {
			myui.Box().Style(s.Grow(1), s.Height(1), s.Background(colHairline))
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
				glyph(icCompaction, 13, colTextTertiary)
				myui.Text(title).Style(
					s.FontSize(12), s.TextColor(colTextTertiary),
					s.MaxLines(1), s.NoShrink(true),
				)
				if tokens != "" {
					myui.Text(tokens).Style(
						s.Font("monospace"), s.FontSize(11.5), s.TextColor(colTextTertiary),
						s.MaxLines(1), s.NoWrap(true),
					)
				}
			})
			myui.Box().Style(s.Grow(1), s.Height(1), s.Background(colHairline))
		})
		return
	}

	open := r.compactionExpanded
	if open == nil {
		open = myui.NewSignal(false)
		r.compactionExpanded = open
	}
	toggle := func() { open.Set(!open.Peek()) }
	toggleLabel := func() string {
		if open.Get() {
			return [2]string{"收起摘要", "Hide summary"}[lang]
		}
		return [2]string{"查看摘要", "View summary"}[lang]
	}

	myui.Column().Style(s.Width(s.Fill), s.Padding(6, 0), s.Gap(8), s.MinWidth(0)).Children(func() {
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10), s.Width(s.Fill),
			s.MinHeight(pickerDimension(28, mobileTouchTarget)), s.MinWidth(0),
		).Children(func() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.MinWidth(0), s.Shrink(1)).Children(func() {
				glyph(icCompaction, 13.5, colTextTertiary)
				myui.Text(title).Style(
					s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary),
					s.MaxLines(1), s.NoShrink(true),
				)
				if tokens != "" {
					myui.Text(tokens).Style(
						s.Font("monospace"), s.FontSize(11.5), s.TextColor(colTextTertiary),
						s.MaxLines(1), s.MinWidth(0), s.Shrink(1),
					)
				}
			})
			myui.Box().Style(s.Grow(1), s.MinWidth(12), s.Height(1), s.Background(colHairline))
			btn, _ := buttonBase(buttonGhost, toggleLabel, pickerDimension(compactControl, mobileTouchTarget), toggle)
			btn.Expanded(open.Get).Style(s.Gap(4), s.Padding(0, 6), s.NoShrink(true)).Children(func() {
				myui.Text(toggleLabel).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.NoWrap(true))
				foldChevronDown(open.Get, 11.5, colTextTertiary)
			})
		})

		myui.Show(open.Get, func() {
			copiedLabel := func() string { return a.strPeek().Copied }
			copyLabel := func() string { return [2]string{"复制摘要", "Copy summary"}[lang] }
			copySize := pickerDimension(toolbarControl, mobileTouchTarget)
			myui.Column().Style(
				s.Width(s.Fill), s.Radius(rheaRadiusField),
				s.Background(colCanvasSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
				s.Overflow(s.Clip), s.MinWidth(0),
			).Children(func() {
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
					s.Width(s.Fill), s.MinHeight(pickerDimension(30, mobileTouchTarget)),
					s.Padding(4, 8, 4, 12), s.MinWidth(0),
				).Children(func() {
					myui.Text([2]string{"压缩摘要", "Compaction summary"}[lang]).Style(
						s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(colTextTertiary), s.NoWrap(true),
					)
					copyIconBtn(copyLabel, copiedLabel, func() string { return summary }).Style(
						s.Width(copySize), s.Height(copySize), s.NoShrink(true),
					)
				})
				myui.ScrollView().Style(
					s.Width(s.Fill), s.MinWidth(0), s.MaxHeight(260), s.Padding(0, 12, 10, 12),
				).Children(func() {
					myui.Text(summary).Selectable().Style(
						s.Width(s.Fill), s.FontSize(12.5), s.TextColor(colTextSecondary),
					)
				})
			})
		})
	})
}

// renderModelWaitProgress renders the bottom turn progress strip when the active
// turn is waiting on a silent model or an upstream provider backoff retry.
// The 1-second local clock only refreshes countdown/elapsed text nodes.
func (a *App) renderModelWaitProgress(mode layoutMode) {
	now := secondClock()
	detailOpen := myui.NewSignal(false)

	myui.Dynamic(func() {
		sess := a.activeSess.Get()
		lang := a.lang.Get()
		retry := sess.ModelRetry
		retrying := retry != nil && retry.Active
		baseLabel := phaseText(phaseWaitingModel, 0, lang)

		if !retrying {
			myui.Row().Style(
				s.Width(s.Fill), s.MinHeight(28), s.Direction(s.Horizontal),
				s.Align(s.Center), s.Gap(8), s.MinWidth(0),
			).Children(func() {
				thinkingSpinner()
				myui.Text(baseLabel).Style(
					s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(colTextSecondary),
					s.MaxLines(1), s.NoShrink(true),
				)
				myui.Text(func() string {
					start := a.lastTurnActivityAt.Get()
					if start.IsZero() {
						start = a.turnObservedAt.Get()
					}
					sec := 0
					if !start.IsZero() {
						sec = max(0, int(now.Get().Sub(start).Seconds()))
					}
					return "· " + formatWaitedDuration(sec, lang)
				}).Style(s.FontSize(12.5), s.TextColor(colTextTertiary), s.MaxLines(1), s.MinWidth(0), s.Shrink(1))
			})
			return
		}

		attemptText := formatRetryAttempt(retry.Attempt, retry.MaxAttempts, lang)
		retryStart := retry.StartedAt
		if retryStart.IsZero() {
			retryStart = a.turnObservedAt.Peek()
		}
		nextAt := retry.NextRetryAt
		errText := strings.TrimSpace(retry.LastError)
		errSummary := singleLineSummary(errText)

		myui.Column().Style(
			s.Width(s.Fill), s.Radius(rheaRadiusField),
			s.Background(colCanvasSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
			s.Overflow(s.Clip), s.MinWidth(0),
		).Children(func() {
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Width(s.Fill),
				s.Padding(9, 12), s.MinWidth(0),
			).Children(func() {
				myui.Row().Style(
					s.Width(20), s.Height(20), s.Radius(rheaRadiusKeycap),
					s.Background(colWarnWash), s.Align(s.Center), s.Justify(s.Center),
					s.NoShrink(true),
				).Children(func() {
					glyph(icRefresh, 12, s.Palette.Warning)
				})
				myui.Text(baseLabel).Style(
					s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text),
					s.MaxLines(1), s.NoShrink(true),
				)
				softStatusBadge(attemptText, nil, colTextSecondary, colSurfaceSubtle)
				myui.Box().Style(s.Grow(1), s.MinWidth(4))
				myui.Text(func() string {
					cd := formatRetryCountdown(nextAt, now.Get(), lang)
					var waited string
					if !retryStart.IsZero() {
						sec := max(0, int(now.Get().Sub(retryStart).Seconds()))
						waited = formatWaitedDuration(sec, lang)
					}
					if mode == layoutMobile {
						if cd != "" {
							return cd
						}
						return waited
					}
					switch {
					case cd != "" && waited != "":
						return cd + " · " + waited
					case cd != "":
						return cd
					default:
						return waited
					}
				}).Style(
					s.FontSize(11.5), s.TextColor(colTextTertiary),
					s.MaxLines(1), s.MinWidth(0), s.Shrink(1),
				)
			})

			if errSummary != "" {
				myui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(colHairline))
				detailBtnLabel := func() string {
					if detailOpen.Get() {
						return [2]string{"收起", "Hide"}[lang]
					}
					return [2]string{"详情", "Details"}[lang]
				}
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Width(s.Fill),
					s.MinHeight(pickerDimension(36, mobileTouchTarget)),
					s.Padding(4, 8, 4, 12), s.MinWidth(0),
				).Children(func() {
					myui.Text(errSummary).Tooltip(errText).Style(
						s.FontSize(12), s.TextColor(colTextSecondary),
						s.MaxLines(1), s.Grow(1), s.MinWidth(0), s.Shrink(1),
					)
					btn, _ := buttonBase(buttonGhost, detailBtnLabel, pickerDimension(compactControl, mobileTouchTarget), func() {
						detailOpen.Set(!detailOpen.Peek())
					})
					btn.Expanded(detailOpen.Get).Style(s.Gap(4), s.Padding(0, 6), s.NoShrink(true)).Children(func() {
						myui.Text(detailBtnLabel).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.NoWrap(true))
						foldChevronDown(detailOpen.Get, 11, colTextTertiary)
					})
				})

				myui.Show(detailOpen.Get, func() {
					copiedLabel := func() string { return a.strPeek().Copied }
					copyLabel := func() string { return [2]string{"复制错误详情", "Copy error details"}[lang] }
					copySize := pickerDimension(toolbarControl, mobileTouchTarget)
					myui.Row().Style(s.Width(s.Fill), s.Padding(0, 12, 10, 12), s.MinWidth(0)).Children(func() {
						myui.Row().Style(
							s.Direction(s.Horizontal), s.Align(s.Start), s.Gap(8), s.Width(s.Fill),
							s.Padding(8, 10), s.Radius(rheaRadiusControl),
							s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
							s.MinWidth(0),
						).Children(func() {
							myui.ScrollView().Style(s.Grow(1), s.MinWidth(0), s.MaxHeight(120)).Children(func() {
								myui.Text(errText).Selectable().Style(
									s.Font("monospace"), s.FontSize(11.5), s.TextColor(colTextSecondary), s.Width(s.Fill),
								)
							})
							copyIconBtn(copyLabel, copiedLabel, func() string { return errText }).Style(
								s.Width(copySize), s.Height(copySize), s.NoShrink(true),
							)
						})
					})
				})
			}
		})
	})
}

// renderGitEventRow renders a durable single-line Git milestone in the transcript
// (switch, commit, push, pr_create), never folded into intermediate tool groups.
func (a *App) renderGitEventRow(r *transcriptRow, mode layoutMode) {
	if r == nil || r.gitEvent == nil {
		return
	}
	myui.Dynamic(func() {
		ev := r.gitEvent.Get()
		lang := a.lang.Get()
		rowH := pickerDimension(28, mobileTouchTarget)
		trailingSize := pickerDimension(24, mobileTouchTarget)

		monoChip := func(text string, shrinkable bool) {
			attrs := []s.Attr{
				s.Direction(s.Horizontal), s.Align(s.Center), s.Padding(2, 6),
				s.Radius(rheaRadiusKeycap), s.Background(colSurfaceSubtle),
			}
			if shrinkable {
				attrs = append(attrs, s.MinWidth(0), s.Shrink(1))
			} else {
				attrs = append(attrs, s.NoShrink(true))
			}
			myui.Row().Style(attrs...).Children(func() {
				textAttrs := []s.Attr{
					s.Font("monospace"), s.FontSize(11.5), s.FontWeight(s.Medium),
					s.TextColor(s.Palette.Text),
				}
				if shrinkable {
					textAttrs = append(textAttrs, s.MaxLines(1), s.MinWidth(0), s.Shrink(1))
				} else {
					textAttrs = append(textAttrs, s.NoWrap(true))
				}
				myui.Text(text).Style(textAttrs...)
			})
		}

		prChip := func(text string) {
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Padding(2, 6),
				s.Radius(rheaRadiusKeycap), s.Background(colSurfaceSubtle),
				s.NoShrink(true),
			).Children(func() {
				myui.Text(text).Style(
					s.FontSize(11.5), s.FontWeight(s.Medium),
					s.TextColor(s.Palette.Text), s.NoWrap(true),
				)
			})
		}

		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7), s.Width(s.Fill),
			s.MinHeight(rowH), s.Padding(2, 2), s.MinWidth(0),
		).Children(func() {
			switch ev.Action {
			case protocol.GitEventSwitch:
				glyph(icGitBranch, 14, colTextSecondary)
				verb := [2]string{"已切换到", "Switched to"}[lang]
				myui.Text(verb).Style(s.FontSize(12.5), s.TextColor(colTextSecondary), s.NoShrink(true))
				if ev.Branch != "" {
					monoChip(ev.Branch, true)
				}
				if ev.CreatedBranch {
					softStatusBadge([2]string{"新建", "new"}[lang], nil, s.Palette.Success, colSuccessWash)
				}

			case protocol.GitEventCommit:
				glyph(icGitCommit, 14, colTextSecondary)
				verb := [2]string{"已提交", "Committed"}[lang]
				myui.Text(verb).Style(s.FontSize(12.5), s.TextColor(colTextSecondary), s.NoShrink(true))
				short := ev.ShortSHA
				if short == "" && len(ev.CommitSHA) > 0 {
					short = ev.CommitSHA[:min(7, len(ev.CommitSHA))]
				}
				fullSHA := ev.CommitSHA
				if fullSHA == "" {
					fullSHA = short
				}
				if short != "" {
					monoChip(short, false)
				}
				msg := strings.TrimSpace(ev.CommitMessage)
				canOpen := fullSHA != "" && a.canOpenWorkspaceCommit()
				if msg != "" {
					if canOpen {
						openLabel := [2]string{"查看提交详情 · " + msg, "View commit · " + msg}[lang]
						myui.Row().Style(
							s.Direction(s.Horizontal), s.Align(s.Center),
							s.MinHeight(pickerDimension(24, mobileTouchTarget)), s.Padding(0, 4),
							s.Radius(rheaRadiusKeycap), s.MinWidth(0), s.Shrink(1),
							s.Cursor(s.CursorPointer), s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
						).Focusable().Role(myui.RoleButton).Label(openLabel).OnClick(func() {
							a.openWorkspaceCommit(fullSHA, msg, mode)
						}).Children(func() {
							myui.Text(msg).Style(
								s.FontSize(12.5), s.TextColor(s.Palette.Text),
								s.MaxLines(1), s.MinWidth(0), s.Shrink(1),
							)
						})
					} else {
						myui.Text(msg).Style(
							s.FontSize(12.5), s.TextColor(s.Palette.Text),
							s.MaxLines(1), s.MinWidth(0), s.Shrink(1),
						)
					}
				}
				myui.Box().Style(s.Grow(1), s.MinWidth(0))
				if short != "" {
					copied, triggerCopy := newCopyFeedback(func() string { return a.strPeek().Copied })
					copyLabel := func() string {
						if copied.Get() {
							return [2]string{"已复制提交 ID", "Commit SHA copied"}[lang]
						}
						return [2]string{"复制提交 ID " + short, "Copy commit SHA " + short}[lang]
					}
					hitTarget(copyLabel, func() { triggerCopy(fullSHA) }, func() {
						myui.DynamicOn(copied.Get, func(isCopied bool) {
							if isCopied {
								glyph(icCheck, 13, s.Palette.Success)
							} else {
								glyph(icCopy, 13, colTextTertiary)
							}
						})
					}).Tooltip(copyLabel).Style(
						s.Width(trailingSize), s.Height(trailingSize), s.Radius(rheaRadiusKeycap), s.NoShrink(true),
					)
				}

			case protocol.GitEventPush:
				glyph(icUpload, 14, colTextSecondary)
				var verb string
				if ev.PushCount != nil && *ev.PushCount > 0 {
					if lang == LangEN {
						if *ev.PushCount == 1 {
							verb = "Pushed 1 commit to"
						} else {
							verb = fmt.Sprintf("Pushed %d commits to", *ev.PushCount)
						}
					} else {
						verb = fmt.Sprintf("已推送 %d 个提交到", *ev.PushCount)
					}
				} else {
					verb = [2]string{"已推送到", "Pushed to"}[lang]
				}
				myui.Text(verb).Style(s.FontSize(12.5), s.TextColor(colTextSecondary), s.NoShrink(true))
				target := ev.Remote
				if target == "" {
					target = ev.Branch
				}
				if target != "" {
					monoChip(target, true)
				}

			case protocol.GitEventPRCreate:
				glyph(icPull, 14, s.Palette.Success)
				verb := [2]string{"已创建", "Created"}[lang]
				myui.Text(verb).Style(s.FontSize(12.5), s.TextColor(colTextSecondary), s.NoShrink(true))
				prTag := fmt.Sprintf("PR #%d", ev.PRNumber)
				if ev.PRNumber <= 0 {
					prTag = "PR"
				}
				prTitle := strings.TrimSpace(ev.PRTitle)
				openLabel := prTag
				if prTitle != "" {
					openLabel += " " + prTitle
				}
				if ev.PRURL != "" {
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7),
						s.MinHeight(pickerDimension(24, mobileTouchTarget)), s.Padding(0, 0, 0, 2),
						s.Radius(rheaRadiusKeycap), s.Grow(1), s.MinWidth(0),
						s.Cursor(s.CursorPointer), s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
					).Focusable().Role(myui.RoleButton).Label(openLabel).Tooltip(ev.PRURL).OnClick(func() {
						a.openWorkspacePR(ev.PRURL, mode)
					}).Children(func() {
						prChip(prTag)
						if prTitle != "" {
							myui.Text(prTitle).Style(
								s.FontSize(12.5), s.TextColor(colTextSecondary),
								s.MaxLines(1), s.MinWidth(0), s.Shrink(1),
							)
						}
						myui.Box().Style(s.Grow(1), s.MinWidth(0))
						myui.Row().Style(
							s.Width(trailingSize), s.Height(trailingSize),
							s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
						).Children(func() {
							glyph(icChevRight, 12, colTextTertiary)
						})
					})
				} else {
					prChip(prTag)
					if prTitle != "" {
						myui.Text(prTitle).Style(
							s.FontSize(12.5), s.TextColor(colTextSecondary),
							s.MaxLines(1), s.MinWidth(0), s.Shrink(1),
						)
					}
				}
			}
		})
	})
}

func (a *App) canOpenWorkspaceCommit() bool {
	shell := a.shellApp()
	if _, ok := shell.client.(repositoryClient); !ok {
		return false
	}
	target := myui.Untrack(a.conversationPanelTarget)
	return target.hasCheckout()
}

func (a *App) openWorkspaceCommit(sha, title string, mode layoutMode) {
	if sha == "" {
		return
	}
	shell := a.shellApp()
	if _, ok := shell.client.(repositoryClient); !ok {
		return
	}
	target := myui.Untrack(a.conversationPanelTarget)
	if !target.hasCheckout() {
		return
	}
	st := shell.panelSessionFor(target.scopeKey())
	tabTitle := strings.TrimSpace(title)
	if tabTitle == "" {
		tabTitle = sha[:min(7, len(sha))]
	}
	st.addOrFocus(&panelTab{
		id:       "revision:" + sha,
		kind:     tabRevision,
		revision: sha,
		title:    myui.NewSignal(tabTitle),
		detail:   newPanelHistoryState(),
	})
	shell.showInspector(mode)
}

func (a *App) openWorkspacePR(prURL string, mode layoutMode) {
	if strings.TrimSpace(prURL) == "" {
		return
	}
	shell := a.shellApp()
	if _, ok := shell.client.(repositoryClient); ok {
		target := myui.Untrack(a.conversationPanelTarget)
		if target.host != "" {
			st := shell.panelSessionFor(target.scopeKey())
			st.openGitHub(prURL)
			shell.showInspector(mode)
			return
		}
	}
	if a.ctx != nil {
		a.ctx.OpenURLThen(prURL, func(err error) {
			if err != nil {
				a.setClientErr(err)
			}
		})
	}
}

func (a *App) refreshPanelGitForSession(key client.SessionKey) {
	if a == nil || key.HostID == "" || key.SessionID == "" {
		return
	}
	shell := a.shellApp()
	if shell.panelSessions == nil {
		return
	}
	scope := (panelTarget{host: key.HostID, parent: key.SessionID}).scopeKey()
	st := shell.panelSessions[scope]
	if st == nil {
		return
	}
	if st.git != nil && st.git.refreshTrigger != nil {
		st.git.refreshTrigger.Update(func(v uint64) uint64 { return v + 1 })
	}
	st.branchFetched = false
}

func (a *App) stopModelSilenceTimer() {
	if a.modelSilentCancel != nil {
		a.modelSilentCancel()
		a.modelSilentCancel = nil
	}
}

func (a *App) clearModelSilence() {
	a.stopModelSilenceTimer()
	if a.modelSilent != nil && a.modelSilent.Peek() {
		a.modelSilent.Set(false)
	}
}

func (a *App) noteTurnActivity() {
	now := time.Now()
	if a.lastTurnActivityAt != nil {
		a.lastTurnActivityAt.Set(now)
	}
	a.clearModelSilence()
	a.armModelSilenceTimer()
}

func (a *App) armModelSilenceTimer() {
	a.stopModelSilenceTimer()
	if a.ctx == nil || a.modelSilent == nil {
		return
	}
	sess := a.activeSess.Peek()
	if sess.State != client.SessionRunning || sess.ActiveTurnID == "" || worktreeSetupBlockingTurn(sess) {
		return
	}
	threshold := a.modelSilentThreshold
	if threshold <= 0 {
		threshold = defaultModelSilentThreshold
	}
	turnID := sess.ActiveTurnID
	key := sess.Key()
	a.modelSilentCancel = a.ctx.After(threshold, func() {
		a.modelSilentCancel = nil
		cur := a.activeSess.Peek()
		if cur.Key() != key || cur.State != client.SessionRunning || cur.ActiveTurnID != turnID {
			return
		}
		a.modelSilent.Set(true)
	})
}
