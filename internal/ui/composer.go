package ui

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

type composerDockMetrics struct {
	dockHeight    *myui.Signal[float32]
	baseHeight    *myui.Signal[float32]
	footerHeight  *myui.Signal[float32]
	paneWidth     *myui.Signal[float32]
	paneHeight    *myui.Signal[float32]
	jumpVisible   *myui.Signal[bool]
	scrollToEnd   func()
	dockOpen      *myui.Signal[bool]
	forwardScroll func(myui.ScrollEvent) bool
	riseRunwayH   func() float32
	foldTail      *myui.Signal[float32]
}

func setFloatIfChanged(sig *myui.Signal[float32], v float32) {
	if math.Abs(float64(v-sig.Peek())) > 0.5 {
		sig.Set(v)
	}
}

// composerBaseHeight reserves the single-line card, footer and bottom padding
// before layout. The send button stays at the bottom as the card grows.
func composerBaseHeight(touch bool) float32 {
	if touch {
		return 128
	}
	return 94
}

// composerView renders Zeron-inspired approval prompt dock (when pending), the floating rounded
// composer card, and the quiet contextual metadata + selector strip directly underneath it.
func (a *App) composerView(mode layoutMode, centered bool, metrics *composerDockMetrics) {
	padX := float32(28)
	padBottom := float32(12)
	padTop := float32(0)
	if mode == layoutMobile {
		padX = 14
		padBottom = 10
	}
	if centered {
		padTop = 0
		padBottom = 0
	}

	floating := !centered && metrics != nil
	controlSize := pickerDimension(28, 44)
	controlInset := pickerDimension(9.5, 5.5)
	textInset := controlInset + controlSize + 8
	textPaddingY := pickerDimension(11.5, 15.5)
	footerPadding := controlInset + controlSize + 8.5
	outer := myui.Column().Style(
		s.Width(s.Fill), s.Align(s.Center), s.NoShrink(true),
		s.Padding(padTop, padX, padBottom, padX),
	)
	if floating {
		outer.PassThrough(true).Style(
			s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(0),
		)
	}
	outer.Children(func() {
		inner := myui.Column().Style(s.Width(s.Fill), s.MaxWidth(a.conversationMaxWidth), s.Gap(composerInnerGap))
		innerSize := inner.Size()
		if floating {
			inner.PassThrough(true)
		}
		inner.Children(func() {
			var open *myui.Signal[bool]
			if metrics != nil && metrics.dockOpen != nil {
				open = metrics.dockOpen
			} else {
				open = myui.NewSignal(false)
			}
			planSt := a.newPlanTrayState()
			subagentSt := a.newSubagentDockState(open, planSt.expanded)
			pillRowH := myui.NewSignal(float32(0))
			hasPersistentPill := func() bool {
				if a.parentPillID() != "" {
					return true
				}
				if subagentSt.visible() && !open.Get() {
					return true
				}
				// Intentionally omit !planSt.expanded.Get() here (unlike composerPillRow's planPillVisible):
				// planExpandedPanel floats above body, so reserving the pill-row slot keeps dockHeight
				// constant and prevents transcript messages from shifting when expanding/collapsing Tasks.
				return planSt.visible()
			}
			if !centered {
				a.composerPillRow(mode, metrics, subagentSt, planSt, pillRowH)
			}
			a.planExpandedPanel(planSt, mode)

			body := myui.Column().Style(s.Width(s.Fill), s.Gap(composerInnerGap))
			if floating {
				body.PassThrough(true)
			}
			body.Children(func() {
				a.rewindDock(mode)
				// Zeron-style structured approval dock (supervised-approval.png), and the
				// project trust question before a Pi conversation starts.
				myui.Show(func() bool { return a.projectTrustAsk.Get() != (projectTrustAsk{}) }, func() {
					myui.Column().Style(s.Width(s.Fill), dockRevealMotion()).Children(func() {
						a.projectTrustDock()
					})
				})
				myui.Show(func() bool { return a.pendingApproval() != nil }, func() {
					myui.Column().Style(s.Width(s.Fill), dockRevealMotion()).Children(func() {
						a.approvalDock()
					})
				})
				myui.Show(func() bool { return a.pendingInterruptedNotice() != nil }, func() {
					myui.Column().Style(s.Width(s.Fill), dockRevealMotion()).Children(func() {
						a.interruptedTurnDock()
					})
				})
				myui.Show(func() bool { return a.activePendingPermission() != "" }, func() {
					myui.Column().Style(s.Width(s.Fill), dockRevealMotion()).Children(func() {
						a.permissionPendingDock()
					})
				})
				a.worktreeSetupDock(mode)

				var cardEl, footerEl myui.Element
				subagentExpanded := func() bool { return subagentSt.visible() && open.Get() }
				stack := myui.Column().Style(
					s.Width(s.Fill), s.Gap(composerDockGap),
					s.When(subagentExpanded, s.Gap(0), s.Background(colComposerBg), s.Radius(rheaRadiusComposer), s.BorderWidth(1), s.BorderColor(colComposerEdge), s.Shadow(colComposerLift)),
				)
				if floating {
					stack.PassThrough(func() bool { return !subagentExpanded() })
				}
				stack.Children(func() {
					a.subagentExpandedDrawer(subagentSt, mode)
					a.queueView()
					myui.Show(func() bool { return a.chatTargetHost().ConnState != client.ConnConnected }, func() {
						announceStatus(myui.Current(), a.strPeek().OfflineComposerTip)
						liveStatus(myui.Text(func() string { return a.str().OfflineComposerTip })).Style(s.FontSize(11.5), s.TextColor(s.Palette.Warning), s.Padding(0, 2), dockRevealMotion())
					})
					a.composerAgentReadinessNotice(mode)
					expanded := myui.NewSignal(centered)
					// Both controls remain mounted while the field opens, preserving the IME and selection.
					trailing := myui.NewMemo(func() float32 {
						if a.parentRunning() && (strings.TrimSpace(a.draft.Get()) != "" || len(a.compose.files.Get()) > 0 || len(a.compose.quotes.Get()) > 0) {
							return controlSize + 6
						}
						return 0
					})
					progress := myui.AnimateTo(func() float32 {
						if expanded.Get() {
							return 1
						}
						return 0
					}, myui.Animation{Duration: 180 * time.Millisecond, Ease: myui.EaseOut})
					cardEl = myui.Column().Style(s.Width(s.Fill), s.Radius(rheaRadiusComposer), s.Background(colComposerBg), s.BorderWidth(1), s.BorderColor(colComposerEdge), s.FocusWithin(s.BorderColor(colFocusBorder)), s.Shadow(colComposerLift),
						s.Dynamic(func() s.Attr {
							if a.activeSessionProjectRemoved() {
								return s.Padding(12, 16)
							}
							v := progress.Get()
							return s.Padding(textPaddingY+(16-textPaddingY)*v, textInset+(16-textInset)*v+trailing.Get()*(1-v), textPaddingY+(footerPadding-textPaddingY)*v, textInset+(16-textInset)*v)
						}),
						s.When(subagentExpanded, s.Shadow([]s.BoxShadow(nil)), s.BorderWidth(0), s.Background(s.Transparent)))
					cardEl.OnFileDrop(func(paths []string) {
						if !a.activeSessionProjectRemovedPeek() {
							a.addFiles(paths)
						}
					})
					cardEl.OnDrop(func(key client.SessionKey, _ myui.Point) {
						if a.activeSessionProjectRemovedPeek() || a.composerEl == nil || !a.composerEl.Valid() || a.composerEl.Composing() {
							return
						}
						end := len([]rune(a.draft.Peek()))
						a.insertChat(a.composerEl, key, end, end)
					})
					var (
						composingJustEnded bool
						cancelComposeGuard func()
					)
					clearComposeGuard := func() {
						if cancelComposeGuard != nil {
							cancelComposeGuard()
							cancelComposeGuard = nil
						}
						composingJustEnded = false
					}
					myui.OnCleanup(clearComposeGuard)
					cardEl.OnKey(func(k myui.KeyEvent) bool {
						if k.Key == myui.KeyEscape && k.Mods == 0 && !k.Repeat && composingJustEnded &&
							a.composerEl != nil && a.composerEl.Valid() && a.composerEl.Focused() {
							clearComposeGuard()
							return true
						}
						return a.composerEscapeKey(k)
					})
					size := cardEl.Size()
					cardEl.Children(func() {
						myui.DynamicOn(a.activeSessionProjectRemoved, func(removed bool) {
							if removed {
								a.composerEl = nil
								myui.Dynamic(func() {
									lang := a.lang.Get()
									myui.Row().Style(
										s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
										s.Gap(8), s.Width(s.Fill),
									).Children(func() {
										glyph(icFolder, 14, colTextTertiary)
										myui.Text(projRemovedReadOnly[lang]).Style(s.FontSize(13), s.TextColor(colTextSecondary), s.MaxLines(1))
									})
								})
								return
							}
							a.composerQuotesView(mode)
							a.cargoView()
							area := myui.TextArea(a.draft).Lines(1, 12).Placeholder(func() string {
								short := mode == layoutMobile
								if !short {
									if w := size.Get().Width; w > 0 && w < 420 {
										short = true
									}
								}
								sess := a.activeSess.Get()
								if worktreeSetupBlockingTurn(sess) && worktreeSetupRunning(sess) {
									if short {
										return wtSetupComposerHintMob[a.lang.Get()]
									}
									return wtSetupComposerHint[a.lang.Get()]
								}
								return composerPlaceholder(a.activeTurnPhase(), short, a.lang.Get())
							})
							// Track the text inset on desktop/tablet; on mobile span the full composer card
							// so completion popovers align flush with the input box edges.
							anchor := myui.Box().IgnoreInput(true).Style(s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Right(0), s.Left(func() float32 {
								if mode == layoutMobile {
									return 0
								}
								return textInset + (16-textInset)*progress.Get()
							}))
							referenceKey := a.bindReferences(area)
							complete := a.completionMenu(area, anchor, centered)
							area.OnChange(func() {
								caret, selEnd := area.TextSelection()
								if caret != selEnd {
									caret = -1
								}
								a.compose.syncGitHubRefsForDraft(a.draft.Peek(), caret)
							})
							// Every paste (keyboard, menu, a held finger's edit menu) offers Paste for
							// an image too, which the composer attaches. Standalone GitHub Issue/PR URLs
							// are recognized immediately and shown as typed inline chips.
							area.OnPaste(func(pasted string) bool {
								if a.pasteClipboardImage() {
									return true
								}
								return a.pasteGitHubURLs(area, pasted)
							})
							area.OnTextKey(func(k myui.TextKey) bool {
								if complete(k) || referenceKey(k) {
									return true
								}
								if k.Key != myui.KeyEnter {
									return false
								}
								sendMods := myui.Cmd
								if a.enterToSend.Peek() {
									sendMods = 0
								}
								if k.Mods == sendMods {
									a.sendMessage()
									return true
								}
								if k.Mods == myui.Cmd || k.Mods == myui.Shift || k.Mods == 0 {
									start, end := area.TextSelection()
									area.ReplaceText(markdownBreak(k.Text(), start, end))
									return true
								}
								return false
							})
							area.Label("Message composer").Style(
								s.Width(s.Fill), s.MinHeight(func() float32 { return 24 + 32*progress.Get() }), s.MaxHeight(240),
								s.Background(s.Transparent), s.BorderWidth(0), s.Padding(2, 0), s.FontSize(14),
								s.When(func() bool { return len(a.compose.githubRefs.Get()) > 0 }, s.LineHeight(1.7)))
							a.composerEl = area
							ctx := myui.Current()
							myui.Watch(area.Composing, func(composing, prev bool) {
								if composing {
									clearComposeGuard()
									return
								}
								if prev {
									// On macOS, canceling IME composition can unmarkText before AppKit
									// re-dispatches the withheld Escape via doCommandBySelector:. Guard
									// that immediate post-composition Escape so it does not cancel the turn.
									clearComposeGuard()
									composingJustEnded = true
									cancelComposeGuard = ctx.After(imeEscapeGuardWindow, func() {
										cancelComposeGuard = nil
										composingJustEnded = false
									})
								}
							})
							myui.OnCleanup(clearComposeGuard)
							if a.lane != nil && a.lane.tab != nil && a.lane.tab.autoFocus {
								a.lane.tab.autoFocus = false
								area.Focus()
							}
							if a.pendingComposerFocus {
								a.pendingComposerFocus = false
								shell := a.shellApp()
								isFocusedPane := shell.splitFocusedID == nil ||
									(a.lane == nil && shell.splitFocusedID.Peek() == shell.splitPrimaryID) ||
									(a.lane != nil && a.lane.splitPane != nil && shell.splitFocusedID.Peek() == a.lane.splitPane.paneID)
								if isFocusedPane {
									area.Focus()
								}
							}
							myui.Watch(func() bool {
								text := a.draft.Get()
								width := size.Get().Width
								if centered || len(a.compose.files.Get()) > 0 || len(a.compose.quotes.Get()) > 0 || strings.Contains(text, "\n") {
									return true
								}
								if width <= 0 || text == "" {
									return false
								}
								room := width - 2*(textInset+1) - trailing.Get()
								if expanded.Peek() {
									room -= 32
								}
								chipExtra := composerReferencesExtraWidth(text, a.compose.githubRefs.Get())
								return myui.Current().ShapeText(text, s.FontSize(14), 0).Width+chipExtra > room
							}, func(v, _ bool) { expanded.Set(v) })
							addBtn := myui.Row().Style(s.Position(s.Absolute), s.Left(controlInset), s.Bottom(controlInset), s.Width(controlSize), s.Height(controlSize), s.Radius(controlSize/2), s.Align(s.Center), s.Justify(s.Center), s.Background(s.Transparent), s.Hover(s.Background(colBarHover)), s.Pressed(s.Background(colBarPressed)), s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)), s.Cursor(s.CursorPointer), colorMotion()).Focusable().Role(myui.RoleButton).Label(func() string { return [2]string{"添加附件", "Attach files"}[a.lang.Get()] }).Disabled(a.pickFiles == nil).OnClick(a.pickAttachments)
							addBtn.Children(func() { glyph(icPlus, 16, colBarInk) })
							myui.Row().Style(s.Position(s.Absolute), s.Right(controlInset), s.Bottom(controlInset), s.When(mode == layoutMobile, s.MaxWidth(s.Percent(80))), s.Gap(6), s.Align(s.Center)).Children(func() {
								if mode == layoutMobile && centered {
									myui.Show(func() bool { return a.activeKey.Get().SessionID == "" }, func() { a.modelTrigger() })
								}
								a.sendCircleButton()
							})
						})
					})
				})
				// Zeron-style quiet context & controls bar directly underneath the composer card:
				// [🔒 Permission]  [📁 Host › Project › Branch]  ..............  [✦ Model · High]
				// One width rule for every layout: below 420 the two left controls collapse to icons so
				// the model name keeps its place on the same row, and the footer never wraps.
				showLabels := myui.NewMemo(func() bool { return innerSize.Get().Width >= 420 }).Get
				if mode != layoutMobile {
					footerEl = myui.Row().Style(
						s.Width(s.Fill), s.Padding(0, 4), s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(6),
					)
					if floating {
						footerEl.PassThrough(true)
						if metrics.forwardScroll != nil {
							footerEl.OnScroll(metrics.forwardScroll)
						}
					}
					footerEl.Children(func() {
						leftGroup := myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.MinWidth(0), s.Grow(1))
						if floating {
							leftGroup.PassThrough(true)
						}
						leftGroup.Children(func() {
							myui.Show(func() bool { return !a.activeSessionProjectRemoved() }, func() { a.permissionTrigger(showLabels) })
							a.locationTrigger(showLabels)
							a.composerOfflineAction(mode, showLabels)
						})
						myui.Row().Style(s.Align(s.Center), s.MinWidth(0), s.Justify(s.End), s.When(showLabels, s.NoShrink(true))).Children(func() {
							myui.Show(func() bool { return !a.activeSessionProjectRemoved() }, func() {
								a.modelPickerButton(func() bool { return showLabels() || a.chatTargetHost().ConnState == client.ConnConnected })
							})
							myui.Show(func() bool { return a.activeKey.Get().SessionID != "" }, a.contextMeter)
						})
					})
				} else {
					footerEl = myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(6))
					if floating {
						footerEl.PassThrough(true)
						if metrics.forwardScroll != nil {
							footerEl.OnScroll(metrics.forwardScroll)
						}
					}
					footerEl.Children(func() {
						// Same grouping as the wider layouts: both left controls stay together while
						// SpaceBetween keeps the model at the trailing edge, on one row at any width.
						leftGroup := myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.MinWidth(0), s.Grow(1))
						if floating {
							leftGroup.PassThrough(true)
						}
						leftGroup.Children(func() {
							myui.Show(func() bool { return !a.activeSessionProjectRemoved() }, func() { a.permissionTrigger(showLabels) })
							a.locationTrigger(showLabels)
							a.composerOfflineAction(mode, showLabels)
						})
						myui.Show(func() bool { return a.activeKey.Get().SessionID != "" }, func() {
							myui.Row().Style(s.Align(s.Center), s.MinWidth(0), s.When(showLabels, s.NoShrink(true))).Children(func() {
								myui.Show(func() bool { return !a.activeSessionProjectRemoved() }, func() {
									a.modelPickerButton(func() bool { return showLabels() || a.chatTargetHost().ConnState == client.ConnConnected })
								})
								a.contextMeter()
							})
						})
					})
				}
				if floating {
					cardSize := cardEl.Size()
					footerSize := footerEl.Size()
					myui.Watch(func() [2]float32 {
						return [2]float32{cardSize.Get().Height, footerSize.Get().Height}
					}, func(v, _ [2]float32) {
						ch, fh := v[0], v[1]
						if fh > 0 {
							setFloatIfChanged(metrics.footerHeight, fh+padBottom)
						}
						if ch > 0 && fh > 0 {
							setFloatIfChanged(metrics.baseHeight, ch+fh+composerInnerGap+padBottom)
						}
					})
				}
			})
			if floating {
				bodySize := body.Size()
				var persistentPillH float32
				type dockMeasure struct {
					bodyH         float32
					pillH         float32
					hasPersistent bool
					jumpVis       bool
				}
				myui.Watch(func() dockMeasure {
					return dockMeasure{
						bodyH:         bodySize.Get().Height,
						pillH:         pillRowH.Get(),
						hasPersistent: hasPersistentPill(),
						jumpVis:       metrics.jumpVisible.Get(),
					}
				}, func(v, _ dockMeasure) {
					if v.bodyH <= 0 {
						return
					}
					if !v.hasPersistent {
						persistentPillH = 0
						setFloatIfChanged(metrics.dockHeight, v.bodyH+padBottom)
						return
					}
					if !v.jumpVis && v.pillH > 0 {
						persistentPillH = v.pillH
					}
					ph := persistentPillH
					if ph <= 0 {
						ph = floatingPillHeight
					}
					setFloatIfChanged(metrics.dockHeight, v.bodyH+padBottom+composerInnerGap+ph)
				})
			}
		})
	})
}

// composerPillRow renders all collapsed floating pills ("Jump to latest", "Return to parent chat",
// "Subagents", and "Tasks") in a single centered, wrapping flex row above the composer dock.
func (a *App) composerPillRow(mode layoutMode, metrics *composerDockMetrics, subagentSt *subagentDockState, planSt *planTrayState, rowHeight *myui.Signal[float32]) {
	jumpVisible := func() bool {
		return metrics != nil && metrics.jumpVisible != nil && metrics.jumpVisible.Get()
	}
	subagentPillVisible := func() bool {
		return subagentSt.visible() && !subagentSt.open.Get()
	}
	planPillVisible := func() bool {
		return planSt.visible() && !planSt.expanded.Get()
	}
	anyVisible := func() bool {
		return jumpVisible() || a.parentPillID() != "" || subagentPillVisible() || planPillVisible()
	}
	pillGap := composerDockGap
	if mode == layoutMobile {
		pillGap = composerMobilePillGap
	}
	myui.Show(anyVisible, func() {
		row := myui.Row().PassThrough(true).Style(
			s.Direction(s.Horizontal), s.Width(s.Fill),
			s.Justify(s.Center), s.Align(s.Center), s.Wrap(true),
			s.Gap(pillGap),
			pillEnterMotion(),
		)
		if rowHeight != nil {
			rsz := row.Size()
			myui.Watch(rsz.Get, func(sz, _ myui.Size) {
				if sz.Height > 0 {
					setFloatIfChanged(rowHeight, sz.Height)
				}
			})
		}
		row.Children(func() {
			myui.Show(jumpVisible, func() {
				pill := myui.Row().Style(
					dockPill(), s.Gap(5), s.NoShrink(true), s.MaxWidth(s.Fill),
					pillEnterMotion(),
				).Focusable().Role(myui.RoleButton).
					Label(func() string { _, label := a.jumpToLatestCopy(mode == layoutMobile); return label }).
					OnClick(func() {
						if metrics != nil && metrics.scrollToEnd != nil {
							metrics.scrollToEnd()
						}
					})
				pill.Children(func() {
					glyph(icArrowDown, 14, s.Palette.Text)
					myui.Show(func() bool { return a.unseenSinceScroll.Get() > 0 }, func() {
						statusDot(colAccentTint, 6)
					})
					myui.Text(func() string { text, _ := a.jumpToLatestCopy(mode == layoutMobile); return text }).Style(
						s.FontSize(12), s.FontWeight(s.Medium), s.NoWrap(true),
					)
				})
			})
			myui.DynamicOn(a.parentPillID, func(id string) {
				if id == "" {
					return
				}
				btn := myui.ButtonBase().Label(func() string { return a.str().ParentConversation }).
					OnClick(func() {
						a.openAndRevealSession(client.SessionKey{HostID: a.activeKey.Peek().HostID, SessionID: id}, false)
					}).
					Style(dockPill(), s.NoShrink(true), s.MaxWidth(s.Fill), pillEnterMotion())
				btn.Children(func() {
					glyph(icArrowLeft, 14, colTextSecondary)
					myui.Text(func() string { return a.str().ParentConversation }).Style(
						s.FontSize(12), s.FontWeight(s.Medium), s.NoWrap(true),
					)
				})
			})
			myui.Show(subagentPillVisible, func() {
				a.subagentCollapsedPill(subagentSt, planSt.expanded)
			})
			myui.Show(planPillVisible, func() {
				a.planCollapsedPill(planSt, subagentSt.open)
			})
		})
	})
}

// composerAgentReadinessNotice renders a quiet Rhea-Neutral inline prompt when the target
// host is connected but has no enabled, available coding agent with an enabled model.
func (a *App) composerAgentReadinessNotice(mode layoutMode) {
	showNotice := func() bool {
		if a.activeSessionProjectRemoved() {
			return false
		}
		h := a.chatTargetHost()
		return h.ID != "" && h.ConnState == client.ConnConnected && !hostHasReadyAgent(h, a.agentsForHost(h.ID))
	}
	myui.Show(showNotice, func() {
		myui.Column().Style(s.Width(s.Fill), dockRevealMotion()).Children(func() {
			myui.Dynamic(func() {
				a.agentReadinessNotice(a.chatTargetHost(), a.str(), mode, false)
			})
		})
	})
}

func (a *App) agentReadinessNotice(h client.Host, cp copySet, mode layoutMode, centeredMaxWidth bool) {
	lang := a.lang.Get()
	needingAuth := hostProvidersNeedingAuth(h, a.agentsForHost(h.ID))
	msg := cp.NoReadyAgent
	if len(needingAuth) > 0 {
		msg = sidebarAuthReminderLabel(needingAuth, lang)
	} else if name := strings.TrimSpace(h.Name); name != "" {
		msg = fmt.Sprintf(cp.NoReadyAgentOnHostFmt, name)
	}
	barStyle := s.Of(
		s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
		s.Gap(10), s.Wrap(true), s.Padding(7, 12), s.Radius(rheaRadiusField),
		s.Background(colCanvasSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
	)
	if centeredMaxWidth {
		barStyle = s.Of(barStyle, s.MaxWidth(420), s.Margin(8, 0, 0, 0))
	}
	myui.Row().Style(barStyle).Children(func() {
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7), s.MinWidth(0), s.Grow(1),
		).Children(func() {
			if len(needingAuth) > 0 {
				statusDot(s.Palette.Warning, 6)
			} else {
				glyph(icInfo, 14, colTextTertiary)
			}
			liveStatus(myui.Text(msg)).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.MaxLines(2))
		})
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
			if len(needingAuth) > 0 {
				first := needingAuth[0]
				cap := h.Capability(first.provider)
				btn, _ := buttonBase(buttonSecondary, authBtnLoginGuide[lang], pickerDimension(26, 36), func() {
					a.openLoginGuide(h.ID, first.provider, cap.AuthState.Normalized() == protocol.AuthExpired)
				})
				btn.Style(s.Padding(0, 10)).Children(func() {
					myui.Text(authBtnLoginGuide[lang]).Style(buttonTextAttr(buttonSecondary, 12))
				})
			}
			btn, _ := buttonBase(buttonSecondary, cp.OpenAgentSettings, pickerDimension(26, 36), func() {
				a.openAgentSettings(mode)
			})
			btn.Style(s.Padding(0, 10)).Children(func() {
				myui.Text(cp.OpenAgentSettings).Style(buttonTextAttr(buttonSecondary, 12))
			})
		})
	})
}

// composerOfflineAction shows a whisper-quiet inline reconnect control in the composer footer
// when the active session's host is disconnected (zero top alert banners).
func (a *App) composerOfflineAction(mode layoutMode, showLabels func() bool) {
	myui.Dynamic(func() {
		h := a.chatTargetHost()
		if h.ID == "" || h.ConnState == client.ConnConnected {
			return
		}
		cp := a.str()
		btnLabel := cp.Reconnect
		onClick := func() { a.reconnectHost(h.ID) }
		if h.ConnState == client.ConnTLSFailed && h.ObservedCertFingerprint != "" && !a.supportsConnSimulation() {
			btnLabel = cp.VerifyNewCert
			onClick = func() { a.openHostSettings(mode) }
		} else if h.ConnState == client.ConnAuthFailed && !a.supportsConnSimulation() {
			btnLabel = cp.RepairHost
			onClick = func() { a.repairHost(h.ID) }
		}
		busy := h.ConnState == client.ConnConnecting || h.ConnState == client.ConnReconnecting
		wide := showLabels()
		el := myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5),
			s.Height(pickerDimension(26, 44)), s.Padding(0, 8), s.Radius(rheaRadiusControl), s.NoShrink(true),
			s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
			s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)), s.Cursor(s.CursorPointer),
		).Focusable().Role(myui.RoleButton).Label(btnLabel).Tooltip(connLabel(cp, h.ConnState) + " · " + btnLabel).Disabled(busy).Busy(busy).OnClick(onClick)
		el.Children(func() {
			statusDot(connColor(h.ConnState), 5.5)
			if wide || busy {
				myui.Text(connLabel(cp, h.ConnState)).Style(s.FontSize(11.5), s.TextColor(colTextSecondary), s.NoWrap(true))
			}
			if !busy {
				txt := btnLabel
				if wide {
					txt = "· " + btnLabel
				}
				myui.Text(txt).Style(s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.NoWrap(true))
			}
		})
	})
}

func (a *App) approvalDock() {
	myui.Dynamic(func() {
		row := a.pendingApproval()
		if row != nil && row.question != nil {
			a.questionDock(row)
			return
		}
		if row == nil || row.approval == nil {
			return
		}
		ap := row.approval
		if row.scopedApproval() {
			a.scopedDock(row)
			return
		}
		cp := a.str()
		disabled := a.chatTargetHost().ConnState != client.ConnConnected || a.approvalResolving(a.activeKey.Get(), ap.ID)
		approveKeycaps := a.effectiveShortcutKeycaps(shortcutApproveAction)
		denyKeycaps := a.effectiveShortcutKeycaps(shortcutDenyAction)

		myui.Column().Style(
			s.Width(s.Fill), s.Padding(13, 15), s.Radius(rheaRadiusPane), s.Gap(10),
			s.Background(colComposerBg),
			s.BorderWidth(1), s.BorderColor(colHairlineFirm),
			s.Shadow(colComposerLift),
		).OnKey(a.localApprovalKey).Children(func() {
			liveAlert(myui.Row().Style(s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.Wrap(true))).Children(func() {
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Wrap(true), s.MaxWidth(s.Fill)).Children(func() {
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6)).Children(func() {
						statusDot(s.Palette.Warning, 6.5)
						myui.Text(cp.ApproveEyebrow).Style(
							s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text),
						)
					})
					riskBadge(cp, ap.Risk)
				})
				rheaWrappingPillBadge(fmt.Sprintf("%s @ %s", ap.WorkspaceName, ap.HostName), colTextSecondary, colCanvasSubtle, colHairline)
			})

			myui.Column().Style(
				s.Width(s.Fill), s.Radius(rheaRadiusField), s.Overflow(s.Clip),
				s.Background(colCanvasSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
			).Children(func() {
				myui.Row().Style(s.Width(s.Fill), s.Padding(9, 12)).Children(func() {
					myui.Text(ap.Command).Selectable().Style(
						s.Font("monospace"), s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text),
						s.MinWidth(0), s.Grow(1),
					)
				})
				if ap.Reason != "" {
					myui.ScrollView().Style(
						s.Width(s.Fill), s.MaxHeight(120), s.Padding(8, 12),
						s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
					).Children(func() {
						myui.Text(ap.Reason).Selectable().Style(
							s.FontSize(12), s.TextColor(colTextSecondary),
						)
					})
				}
			})

			myui.Column().Style(s.Gap(6)).Children(func() {
				approvalChoiceRow(cp.ApproveYes, approveKeycaps, true, disabled, func() {
					a.resolveApproval(ap.ID, true)
				})
				approvalChoiceRow(cp.ApproveNo, denyKeycaps, false, disabled, func() {
					a.resolveApproval(ap.ID, false)
				})
			})
		})
	})
}

func riskBadge(cp copySet, risk client.ApprovalRisk) {
	if risk == client.RiskSafe {
		rheaPillBadge(cp.RiskSafe, icShield, s.Palette.Success, colSuccessWash, s.Palette.Success.Alpha(0.22))
		return
	}
	if risk == client.RiskDestructive {
		rheaPillBadge(cp.RiskDestructive, icAlert, s.Palette.Danger, colDangerWash, colDangerBorder)
		return
	}
	if risk == client.RiskHigh {
		rheaPillBadge(cp.RiskHigh, icAlert, s.Palette.Danger, colDangerWash, colDangerBorder)
		return
	}
	rheaPillBadge(cp.RiskMedium, icShield, s.Palette.Warning, colWarnWash, s.Palette.Warning.Alpha(0.22))
}

func approvalChoiceRow(label, keycap string, primary, disabled bool, onClick func()) myui.Element {
	tier := buttonSecondary
	if primary {
		tier = buttonPrimary
	}
	r, _ := buttonBase(tier, label, pickerDimension(34, mobileTouchTarget), onClick)
	r.Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Gap(8), s.Padding(0, 12)).Disabled(disabled)
	r.Children(func() {
		myui.Text(label).Style(buttonTextAttr(tier, 12.5), s.MinWidth(0), s.MaxLines(1))
		rheaKbd(keycap, primary && !disabled)
	})
	return r
}

func (a *App) interruptedTurnDock() {
	myui.Dynamic(func() {
		row := a.pendingInterruptedNotice()
		if row == nil || row.notice == nil {
			return
		}
		cp := a.str()
		itemID := row.id

		myui.Row().Style(
			s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center),
			s.Justify(s.SpaceBetween), s.Gap(10), s.Wrap(true),
			s.Padding(10, 14), s.Radius(rheaRadiusPane),
			s.Background(colComposerBg),
			s.BorderWidth(1), s.BorderColor(colHairlineFirm),
			s.Shadow(colPaneShadow),
		).Children(func() {
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8),
				s.MinWidth(0), s.Grow(1),
			).Children(func() {
				statusDot(s.Palette.Warning, 6.5)
				liveAlert(myui.Column().Style(s.Gap(1), s.MinWidth(0), s.Grow(1))).Children(func() {
					myui.Text(cp.InterruptedTitle).Style(
						s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text),
						s.MaxLines(1),
					)
					myui.Text(cp.InterruptedDetail).Style(
						s.FontSize(11.5), s.TextColor(colTextSecondary),
						s.MaxLines(2),
					)
				})
			})
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
				interruptedActionButton(cp.Dismiss, buttonGhost, func() {
					a.dismissInterruptedNotice(itemID)
				})
				interruptedActionButton(cp.ContinueTurn, buttonSecondary, func() {
					a.continueInterruptedTurn()
				})
			})
		})
	})
}

func interruptedActionButton(label string, tier buttonTier, onClick func()) myui.Element {
	btn, _ := buttonBase(tier, label, pickerDimension(28, 36), onClick)
	btn.Style(s.Padding(0, 11)).Children(func() {
		myui.Text(label).Style(buttonTextAttr(tier, 12), s.MaxLines(1))
	})
	return btn
}

func keycapBadge(label string) {
	rheaKbd(label, false)
}

func permIconFor(mode string) *myui.SVG {
	switch client.PermissionMode(mode) {
	case client.PermWorkspaceWrite:
		return icPencil
	case client.PermAuto:
		return icShieldCheck
	case client.PermFullAccess:
		return icShieldOff
	case client.PermReadOnly:
		return icEye
	default:
		return icLock
	}
}

func permMeta(cp copySet, mode client.PermissionMode) (*myui.SVG, string, string) {
	switch mode {
	case client.PermWorkspaceWrite:
		return icPencil, cp.PermWrite, cp.PermWriteDesc
	case client.PermAuto:
		return icShieldCheck, cp.PermAuto, cp.PermAutoDesc
	case client.PermFullAccess:
		return icShieldOff, cp.PermFullAccess, cp.PermFullAccessDesc
	case client.PermReadOnly:
		return icEye, cp.PermReadOnly, cp.PermReadOnlyDesc
	default:
		return icLock, cp.PermAsk, cp.PermAskDesc
	}
}

func (a *App) availablePermissionModes(h client.Host, prov client.Provider, session client.Session) []client.PermissionMode {
	cap := h.Capability(prov)
	modes := make([]client.PermissionMode, 0, len(cap.PermissionModes))
	for _, mode := range cap.PermissionModes {
		if session.ParentSessionID != "" {
			if !session.PermissionMode.AllowsChild(mode) {
				continue
			}
		} else if mode == client.PermReadOnly && session.PermissionMode != client.PermReadOnly {
			continue
		}
		modes = append(modes, mode)
	}
	return modes
}

func (a *App) resolveComposerPermission(h client.Host, prov client.Provider, session client.Session, cur client.PermissionMode) client.PermissionMode {
	modes := a.availablePermissionModes(h, prov, session)
	if next, ok := protocol.DowngradePermissionMode(cur, modes); ok {
		return next
	}
	// Never silently escalate an active read-only selection (e.g., narrowed subagent)
	// when switching to a provider that cannot enforce read-only isolation.
	if cur == client.PermReadOnly && session.ID != "" {
		return cur
	}
	return protocol.NormalizePermissionMode(cur, modes)
}

func (a *App) normalizePermissionFor(h client.Host, prov client.Provider, session client.Session) {
	cur := client.PermissionMode(a.permission.Peek())
	next := a.resolveComposerPermission(h, prov, session, cur)
	if next != cur {
		a.permission.Set(string(next))
	}
}

var (
	permAfterTurnFmt       = [2]string{"%s · 本轮结束后", "%s · after turn"}
	permPendingDockFmt     = [2]string{"本轮结束后将切换为 %s", "Switching to %s after this turn"}
	permNormalizedToastFmt = [2]string{"当前 Agent 不支持该权限模式，已切换为 %s", "Mode adjusted for this Agent: switched to %s"}
)

func (a *App) activePendingPermission() client.PermissionMode {
	key := a.activeKey.Get()
	if key.SessionID == "" || a.activeSess.Get().ActiveTurnID == "" {
		return ""
	}
	return a.compose.pendingPermission(key)
}

func (a *App) cancelPendingPermission() {
	key := a.activeKey.Peek()
	if key.SessionID == "" {
		return
	}
	a.compose.setPendingPermission(key, "")
}

func (a *App) permissionPendingDock() {
	myui.Dynamic(func() {
		pending := a.activePendingPermission()
		if pending == "" {
			return
		}
		lang := a.lang.Get()
		cp := stringsFor(lang)
		modeLabel := permissionLabel(cp, string(pending))

		myui.Row().Style(
			s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center),
			s.Justify(s.SpaceBetween), s.Gap(10), s.Wrap(true),
			s.Padding(9, 14), s.Radius(rheaRadiusPane),
			s.Background(colComposerBg),
			s.BorderWidth(1), s.BorderColor(colHairlineFirm),
			s.Shadow(colPaneShadow),
		).Children(func() {
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8),
				s.MinWidth(0), s.Grow(1),
			).Children(func() {
				statusDot(s.Palette.Warning, 6.5)
				liveStatus(myui.Text(fmt.Sprintf(permPendingDockFmt[lang], modeLabel))).Style(
					s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text),
					s.MinWidth(0), s.Grow(1),
				)
			})
			interruptedActionButton(cp.Cancel, buttonSecondary, a.cancelPendingPermission)
		})
	})
}

func (a *App) permissionTrigger(showLabels func() bool) {
	height := pickerDimension(26, 44)
	displayLabel := func() string {
		lang := a.lang.Get()
		cp := stringsFor(lang)
		if pending := a.activePendingPermission(); pending != "" {
			return fmt.Sprintf(permAfterTurnFmt[lang], permissionLabel(cp, string(pending)))
		}
		return permissionLabel(cp, a.permission.Get())
	}
	anchor := myui.Row().Style(s.Dynamic(func() s.Attr {
		return s.Of(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5),
			s.Height(height), s.Padding(0, 8), s.Radius(rheaRadiusControl), s.NoShrink(true),
			selectableRow(a.permMenuOpen.Get()), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer),
		)
	})).Focusable().Role(myui.RoleButton).Label("Permission").
		Tooltip(func() string {
			if showLabels() {
				return ""
			}
			return displayLabel()
		}).
		OnClick(func() { a.permMenuOpen.Set(!a.permMenuOpen.Peek()) })

	anchor.Children(func() {
		myui.Dynamic(func() {
			pending := a.activePendingPermission()
			mode := a.permission.Get()
			if pending != "" {
				mode = string(pending)
			}
			if pending != "" && !showLabels() {
				myui.Box().Style(s.Position(s.Relative), s.Width(14), s.Height(14), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
					glyph(permIconFor(mode), 12.5, colTextTertiary)
					myui.Box().Style(
						s.Position(s.Absolute), s.Top(0), s.Right(0),
						s.Width(5), s.Height(5), s.Radius(2.5),
						s.Background(s.Palette.Warning),
					)
				})
				return
			}
			glyph(permIconFor(mode), 12.5, colTextTertiary)
		})
		myui.Show(showLabels, func() {
			myui.Text(displayLabel).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.NoWrap(true))
		})
	})

	adaptivePicker(anchor, a.permMenuOpen, permissionLabel(a.strPeek(), a.permission.Peek()), sheetActions, a.lang.Peek(), func(panel myui.Element) {
		panel.Style(pickerSurface(), s.Width(284))
		myui.Dynamic(func() {
			cp := a.str()
			h := a.chatTargetHost()
			prov := client.Provider(a.provider.Get())
			session := a.activeSess.Get()
			cur := client.PermissionMode(a.permission.Get())
			selected := a.activePendingPermission()
			if selected == "" {
				selected = cur
			}
			modes := a.availablePermissionModes(h, prov, session)
			for _, mode := range modes {
				mode := mode
				ic, title, desc := permMeta(cp, mode)
				zeronPermOption(ic, title, desc, selected == mode, func() {
					key := a.activeKey.Peek()
					sess := a.activeSess.Peek()
					if key.SessionID != "" && sess.ActiveTurnID != "" {
						if mode == client.PermissionMode(a.permission.Peek()) {
							a.compose.setPendingPermission(key, "")
						} else {
							a.compose.setPendingPermission(key, mode)
						}
						a.permMenuOpen.Set(false)
						return
					}
					a.compose.setPendingPermission(key, "")
					a.permission.Set(string(mode))
					a.permMenuOpen.Set(false)
					a.persistComposerSettings()
				})
			}
		})
	}, myui.Placement{Side: myui.SideTop, Offset: 8})
}

func zeronPermOption(ic *myui.SVG, title, subtitle string, active bool, onClick func()) {
	r := myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Start), s.Gap(10),
		s.MinHeight(pickerDimension(0, 60)), s.Padding(8, 10), s.Radius(rheaRadiusControl),
		selectableRow(active), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer),
	).Focusable().Role(myui.RoleButton).Label(title).OnClick(onClick)
	r.Children(func() {
		myui.Row().Style(s.Padding(2, 0, 0, 0), s.NoShrink(true)).Children(func() {
			glyph(ic, 14.5, colTextSecondary)
		})
		myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			myui.Text(title).Style(s.FontSize(13), s.FontWeight(s.Medium), s.MaxLines(1))
			myui.Text(subtitle).Style(s.FontSize(11.5), s.TextColor(colTextTertiary), s.MaxLines(3))
		})
		if active {
			myui.Row().Style(s.Padding(2, 0, 0, 0), s.NoShrink(true)).Children(func() {
				glyph(icCheck, 14, colBarInk)
			})
		}
	})
}

func (a *App) modelTrigger() {
	a.modelPickerButton(func() bool { return true })
}

func (a *App) modelPickerButton(showLabels func() bool) {
	height := pickerDimension(26, 44)
	anchor := myui.Row().Style(s.Dynamic(func() s.Attr {
		return s.Of(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
			s.Height(height), s.Padding(0, 8), s.Radius(rheaRadiusControl), s.MinWidth(0),
			selectableRow(a.modelMenuOpen.Get()), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer),
		)
	})).Focusable().Role(myui.RoleButton).Label("Model").
		OnClick(func() {
			nextOpen := !a.modelMenuOpen.Peek()
			if nextOpen {
				a.modelSearchQuery.Set("")
				a.modelPickerTab.Set(a.provider.Peek())
			}
			a.modelMenuOpen.Set(nextOpen)
		})

	supportsEffort := myui.NewMemo(func() bool {
		return a.modelSupportsEffort(a.chatTargetHost(), client.Provider(a.provider.Get()), a.model.Get())
	})
	effortLevelsSig := myui.NewMemo(func() string {
		levels := a.effortLevelsFor(a.chatTargetHost(), client.Provider(a.provider.Get()), a.model.Get())
		return strings.Join(levels, ",")
	})
	effortIdx := myui.NewMemo(func() int {
		levels := strings.Split(effortLevelsSig.Get(), ",")
		return effortIndexForLevels(a.reasoningEffort.Get(), levels)
	})

	anchor.Children(func() {
		myui.Dynamic(func() {
			prov := client.Provider(a.provider.Get())
			cap := a.chatTargetHost().Capability(prov)
			if providerNeedsAuth(cap) {
				statusDot(s.Palette.Warning, 6)
				return
			}
			agentMark(prov, 13.5)
		})
		myui.Show(showLabels, func() {
			myui.Text(func() string {
				prov := client.Provider(a.provider.Get())
				h := a.chatTargetHost()
				if providerNeedsAuth(h.Capability(prov)) {
					return providerDisplayName(prov)
				}
				m := a.model.Get()
				if m != "" {
					mi := a.modelInfoFor(h, prov, m)
					if mi.DisplayName != "" {
						return mi.DisplayName
					}
					return m
				}
				return providerDisplayName(prov)
			}).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.MaxLines(1), s.MinWidth(0))
			myui.Show(func() bool {
				prov := client.Provider(a.provider.Get())
				return !providerNeedsAuth(a.chatTargetHost().Capability(prov)) && supportsEffort.Get()
			}, func() {
				myui.Text(func() string {
					levels := strings.Split(effortLevelsSig.Get(), ",")
					return formatEffortName(effortValueAt(levels, float64(effortIdx.Get())))
				}).Style(s.FontSize(11.5), s.TextColor(colTextTertiary), s.NoWrap(true))
			})
		})
	})

	adaptivePicker(anchor, a.modelMenuOpen, [2]string{"选择模型", "Choose model"}[a.lang.Peek()], sheetModels, a.lang.Peek(), func(panel myui.Element) {
		isCompact := myui.Untrack(compactPicker())
		if isCompact {
			panel.Style(pickerSurface(), s.Padding(0), s.Gap(0), s.Overflow(s.Clip))
		} else {
			panel.Style(pickerSurface(), s.Width(364), s.Padding(0), s.Gap(0), s.Overflow(s.Clip))
		}

		resolveTab := func(tab string, groups []agentGroup) string {
			if tab == "favorites" {
				return "favorites"
			}
			for _, g := range groups {
				if string(g.spec.provider) == tab {
					return tab
				}
			}
			if len(groups) > 0 {
				return string(groups[0].spec.provider)
			}
			return "favorites"
		}

		selectedGroupNeedsAuth := myui.NewMemo(func() bool {
			h := a.chatTargetHost()
			prefs := a.agentsForHost(h.ID)
			groups := collectAgentGroups(h, prefs)
			if len(groups) == 0 {
				return false
			}
			tab := resolveTab(a.modelPickerTab.Get(), groups)
			for _, g := range groups {
				if string(g.spec.provider) == tab {
					return g.needsAuth
				}
			}
			return false
		})
		hasGroups := myui.NewMemo(func() bool {
			h := a.chatTargetHost()
			return len(collectAgentGroups(h, a.agentsForHost(h.ID))) > 0
		})

		debouncedModelQuery := debouncedString(a.modelSearchQuery, searchDebounceDelay)

		renderContentPane := func() {
			// Top contextual header when an Agent tab needing auth is selected.
			myui.Dynamic(func() {
				h := a.chatTargetHost()
				prefs := a.agentsForHost(h.ID)
				groups := collectAgentGroups(h, prefs)
				if len(groups) == 0 {
					return
				}
				tab := resolveTab(a.modelPickerTab.Get(), groups)
				lang := a.lang.Get()
				for _, g := range groups {
					if string(g.spec.provider) == tab && g.needsAuth {
						statusTag := authStatusNeedLogin[lang]
						if g.cap.AuthState.Normalized() == protocol.AuthUnconfigured {
							statusTag = authStatusUnconfigured[lang]
						}
						myui.Row().Style(
							s.Direction(s.Horizontal), s.Align(s.Center), s.Width(s.Fill),
							s.Padding(9, 12), s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
						).Children(func() {
							myui.Text(g.spec.name+" · "+statusTag).Style(
								s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.MaxLines(1),
							)
						})
						return
					}
				}
			})

			// Search bar stays mounted when browsing models so typing never loses focus.
			myui.Show(func() bool { return !selectedGroupNeedsAuth.Get() && hasGroups.Get() }, func() {
				embeddedSearch(a.modelSearchQuery, func() string {
					cp := a.str()
					groups := collectAgentGroups(a.chatTargetHost(), a.agentsForHost(a.chatTargetHost().ID))
					tab := resolveTab(a.modelPickerTab.Get(), groups)
					if tab == "favorites" {
						return cp.SearchFavModels
					}
					return fmt.Sprintf(cp.SearchModelsFmt, providerDisplayName(client.Provider(tab)))
				}, a.lang.Peek(), false)
			})

			// Main scrollable content: model list OR centered auth guide.
			listStyle := s.MaxHeight(264)
			if isCompact {
				listStyle = s.Of(s.Grow(1), s.MinHeight(48))
			}
			myui.ScrollView().Scrollbars(false).Style(s.Width(s.Fill), listStyle).Children(func() {
				myui.Dynamic(func() {
					curProv := client.Provider(a.provider.Get())
					curModel := a.model.Get()
					activeSess := a.activeSess.Get()
					h := a.chatTargetHost()
					prefs := a.agentsForHost(h.ID)
					lang := a.lang.Get()
					cp := stringsFor(lang)
					q := strings.ToLower(strings.TrimSpace(debouncedModelQuery.Get()))
					modelTab := a.modelPickerTab.Get()

					pickModel := func(prov client.Provider, mi client.ModelInfo) {
						prevLevels := a.effortLevelsFor(h, curProv, curModel)
						prevName := effortValueAt(prevLevels, a.reasoningEffort.Peek())
						a.provider.Set(string(prov))
						a.model.Set(mi.ID)
						if curProv != prov {
							curPerm := client.PermissionMode(a.permission.Peek())
							if nextPerm := a.resolveComposerPermission(h, prov, activeSess, curPerm); nextPerm != curPerm {
								a.permission.Set(string(nextPerm))
							}
						}
						nextLevels := a.effortLevelsFor(h, prov, mi.ID)
						if len(nextLevels) > 0 {
							idx := resolveEffortIndexForModel(nextLevels, prevName, mi.DefaultReasoningEffort)
							a.reasoningEffort.Set(float64(idx))
						}
						a.modelMenuOpen.Set(false)
						a.persistComposerSettings()
					}

					if len(h.Providers) == 0 && !a.supportsConnSimulation() {
						myui.Column().Style(s.Padding(6, 8), s.Gap(2)).Children(func() {
							label := providerDisplayName(curProv)
							if label == "" {
								label = cp.Agents
							}
							compactDisabledModelRow(curProv, label, connLabel(cp, h.ConnState))
						})
						return
					}

					groups := collectAgentGroups(h, prefs)
					if len(groups) == 0 {
						myui.Column().Style(s.Padding(6, 8), s.Gap(2)).Children(func() {
							compactModelRow(client.ProviderCodex, cp.OpenAgentSettings, "", false, false, func() {
								a.modelMenuOpen.Set(false)
								a.visitSettings(settingsSecProviders)
							}, nil)
						})
						return
					}

					activeTab := resolveTab(modelTab, groups)
					for _, g := range groups {
						if string(g.spec.provider) == activeTab && g.needsAuth {
							a.renderPickerAuthGuide(h, g.spec, g.cap, cp, lang)
							return
						}
					}

					myui.Column().Style(s.Padding(6, 8), s.Gap(2)).Children(func() {
						type rowEntry struct {
							prov client.Provider
							mi   client.ModelInfo
						}
						var visible []rowEntry
						for _, g := range groups {
							if g.needsAuth {
								continue
							}
							if activeTab != "favorites" && string(g.spec.provider) != activeTab {
								continue
							}
							for _, mi := range g.models {
								if activeTab == "favorites" && !prefs.IsModelFavorite(g.spec.provider, mi.ID) {
									continue
								}
								if q != "" {
									hay := strings.ToLower(mi.DisplayName + " " + mi.ID + " " + mi.Provider + " " + g.spec.name)
									if !strings.Contains(hay, q) {
										continue
									}
								}
								visible = append(visible, rowEntry{prov: g.spec.provider, mi: mi})
							}
						}

						if len(visible) == 0 {
							emptyTxt := cp.NoMatchingModels
							if activeTab == "favorites" && q == "" {
								emptyTxt = cp.NoFavoriteModels
							}
							myui.Row().Style(s.Width(s.Fill), s.Justify(s.Center), s.Padding(18, 8)).Children(func() {
								myui.Text(emptyTxt).Style(s.FontSize(12.5), s.TextColor(colTextTertiary))
							})
							return
						}

						for _, ent := range visible {
							ent := ent
							checked := curProv == ent.prov && curModel == ent.mi.ID
							title := ent.mi.DisplayName
							if title == "" {
								title = ent.mi.ID
							}
							subProv := formatSubProvider(ent.mi.Provider)
							fav := prefs.IsModelFavorite(ent.prov, ent.mi.ID)
							compactModelRow(ent.prov, title, subProv, checked, fav, func() {
								pickModel(ent.prov, ent.mi)
							}, func() {
								a.toggleFavoriteModel(ent.prov, ent.mi.ID)
							})
						}
					})
				})
			})

			// Reasoning effort slider (hidden when viewing an unauthenticated/unconfigured agent tab).
			myui.Show(func() bool { return supportsEffort.Get() && !selectedGroupNeedsAuth.Get() }, func() {
				a.reasoningEffortSection(a.reasoningEffort, effortIdx, effortLevelsSig)
			})
		}

		if isCompact {
			// Compact bottom sheet: top horizontal Agent tab bar with status dots so full width
			// stays available for model rows and the sheet grip handle sits directly above the tabs.
			myui.Dynamic(func() {
				h := a.chatTargetHost()
				prefs := a.agentsForHost(h.ID)
				cp := a.str()
				groups := collectAgentGroups(h, prefs)
				if len(groups) == 0 {
					return
				}
				activeTab := resolveTab(a.modelPickerTab.Get(), groups)
				tabBtn := func(tabID, label string, active bool, dotCol *s.Color, icon func()) {
					barCol := s.Transparent
					if active {
						barCol = s.Palette.Text
					}
					btn := myui.Column().Style(
						s.Width(48), s.Height(48), s.Align(s.Center), s.Justify(s.SpaceBetween),
						s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer), s.NoShrink(true),
					).Focusable().Role(myui.RoleButton).Label(label).OnClick(func() {
						a.modelPickerTab.Set(tabID)
					})
					btn.Children(func() {
						myui.Box().Style(s.Height(2))
						myui.Box().Style(s.Width(28), s.Height(28), s.Align(s.Center), s.Justify(s.Center), s.Position(s.Relative)).Children(func() {
							icon()
							if dotCol != nil {
								myui.Box().Style(
									s.Position(s.Absolute), s.Top(2), s.Right(2),
									s.Width(6), s.Height(6), s.Radius(3),
									s.Background(*dotCol),
								)
							}
						})
						myui.Box().Style(s.Width(22), s.Height(2), s.Radius(1), s.Background(barCol))
					})
				}
				myui.ScrollView().Scrollbars(false).Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2),
					s.Width(s.Fill), s.Height(48), s.NoShrink(true), s.Padding(0, 10),
					s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
				).Children(func() {
					tabBtn("favorites", cp.Favorites, activeTab == "favorites", nil, func() {
						col := colTextTertiary
						if activeTab == "favorites" {
							col = s.Palette.Text
						}
						glyph(icStar, 15.5, col)
					})
					for _, g := range groups {
						g := g
						id := string(g.spec.provider)
						dot := s.Palette.Success
						if g.needsAuth {
							dot = s.Palette.Warning
						}
						tabBtn(id, g.spec.name, activeTab == id, &dot, func() {
							agentMark(g.spec.provider, 16)
						})
					}
				})
			})
			renderContentPane()
			return
		}

		// Desktop/Tablet popover: Kettu-style narrow left Agent icon rail (48 DIP) + right content column.
		myui.Row().Style(s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Stretch)).Children(func() {
			myui.Show(hasGroups.Get, func() {
				myui.Column().Style(
					s.Width(48), s.Padding(8, 0), s.Gap(4), s.Align(s.Center), s.NoShrink(true),
					s.Background(colCanvasSubtle),
					s.BorderWidth(0, 1, 0, 0), s.BorderColor(colHairline),
				).Children(func() {
					myui.Dynamic(func() {
						h := a.chatTargetHost()
						prefs := a.agentsForHost(h.ID)
						cp := a.str()
						groups := collectAgentGroups(h, prefs)
						activeTab := resolveTab(a.modelPickerTab.Get(), groups)

						railBtn := func(tabID, label string, active bool, dotCol *s.Color, icon func()) {
							barCol := s.Transparent
							bg := s.Transparent
							if active {
								barCol = s.Palette.Text
								bg = colRowSelected
							}
							btn := myui.Row().Style(
								s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
								s.Width(s.Fill), s.Height(36), s.Position(s.Relative),
								s.Cursor(s.CursorPointer), s.NoShrink(true),
							).Focusable().Role(myui.RoleButton).Label(label).Tooltip(label).OnClick(func() {
								a.modelPickerTab.Set(tabID)
							})
							btn.Children(func() {
								myui.Box().Style(
									s.Position(s.Absolute), s.Left(0), s.Top(9), s.Width(2.5), s.Height(18), s.Radius(1.5),
									s.Background(barCol),
								)
								myui.Box().Style(
									s.Width(32), s.Height(32),
									s.Radius(rheaRadiusControl), s.Align(s.Center), s.Justify(s.Center),
									s.Position(s.Relative), s.Background(bg),
									s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
								).Children(func() {
									icon()
									if dotCol != nil {
										myui.Box().Style(
											s.Position(s.Absolute), s.Top(3), s.Right(3),
											s.Width(6), s.Height(6), s.Radius(3),
											s.Background(*dotCol),
										)
									}
								})
							})
						}

						favCol := colTextTertiary
						if activeTab == "favorites" {
							favCol = s.Palette.Text
						}
						railBtn("favorites", cp.Favorites, activeTab == "favorites", nil, func() {
							glyph(icStar, 15.5, favCol)
						})

						myui.Box().Style(s.Width(22), s.Height(1), s.Margin(3, 0), s.Background(colHairline))

						for _, g := range groups {
							g := g
							id := string(g.spec.provider)
							dot := s.Palette.Success
							if g.needsAuth {
								dot = s.Palette.Warning
							}
							railBtn(id, g.spec.name, activeTab == id, &dot, func() {
								agentMark(g.spec.provider, 16)
							})
						}
					})
				})
			})

			myui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(renderContentPane)
		})
	}, myui.Placement{Side: myui.SideTop, Align: s.End, Offset: 8})
}

func formatSubProvider(raw string) string {
	t := strings.TrimSpace(raw)
	if t == "" {
		return ""
	}
	return strings.ToUpper(t[:1]) + t[1:]
}

func providerDisplayName(p client.Provider) string {
	switch p {
	case client.ProviderCodex:
		return "Codex"
	case client.ProviderPi:
		return "Pi"
	case client.ProviderClaude:
		return "Claude Code"
	default:
		return string(p)
	}
}

func formatEffortName(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "off":
		return "Off"
	case "minimal":
		return "Minimal"
	case "low":
		return "Low"
	case "medium":
		return "Medium"
	case "high":
		return "High"
	case "xhigh":
		return "XHigh"
	case "max":
		return "Max"
	case "ultra":
		return "Ultra"
	default:
		if raw == "" {
			return "High"
		}
		return raw
	}
}

func compactModelRow(prov client.Provider, title, subProvider string, active, favorite bool, onClick, onToggleFav func()) {
	weight := s.Regular
	if active {
		weight = s.Medium
	}
	row := myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4),
		s.Height(pickerDimension(32, 48)), s.NoShrink(true), s.Padding(0, 6, 0, 10), s.Radius(rheaRadiusControl),
		selectableRow(active), s.Pressed(s.Background(colBarPressed)),
	)
	rowClickArea(row, onClick).Children(func() {
		body := myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8),
			s.Grow(1), s.MinWidth(0), s.Height(s.Fill),
		).Focusable().Role(myui.RoleButton).Label(title).Description(subProvider).OnClick(onClick)
		body.Children(func() {
			agentMark(prov, 14.5)
			myui.Text(title).Style(s.FontSize(13), s.FontWeight(weight), s.MaxLines(1), s.NoShrink(false))
			if subProvider != "" {
				myui.Text(subProvider).Style(s.FontSize(12), s.TextColor(colTextTertiary), s.MaxLines(1), s.MaxWidth(s.Percent(35)), s.NoShrink(true))
			}
			myui.Box().Style(s.Grow(1), s.MinWidth(0))
			if active {
				glyph(icCheck, 14, colBarInk)

			}
		})
		if onToggleFav != nil {
			starBtn := myui.Row().Style(
				s.Width(pickerDimension(24, 44)), s.Height(pickerDimension(24, 44)), s.Radius(rheaRadiusKeycap), s.Align(s.Center), s.Justify(s.Center),
				s.Hover(s.Background(colBarHover)), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer), s.NoShrink(true),
			).Focusable().Role(myui.RoleButton).Label("Favorite " + title).OnClick(onToggleFav)
			starBtn.Children(func() {
				if favorite {
					glyph(icStarFilled, 13, colAccentTint)
				} else {
					glyph(icStar, 13, colTextTertiary)
				}
			})
		}
	})
}

func compactDisabledModelRow(prov client.Provider, title, status string) {
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(9),
		s.Height(30), s.Padding(0, 9), s.Radius(rheaRadiusControl), s.Opacity(0.48),
	).Children(func() {
		agentMark(prov, 14)
		myui.Text(title).Style(s.FontSize(12.5), s.TextColor(colTextSecondary), s.MaxLines(1), s.Grow(1), s.MinWidth(0))
		myui.Text(status).Style(s.FontSize(11), s.TextColor(colTextTertiary), s.NoShrink(true))
	})
}

// reasoningEffortSection renders Zeron's smooth draggable effort slider using MyGo's official
// zero-Signal-during-drag GPU paint pattern (see mygo examples/effort-slider):
// pointer moves update local held state and call slider.Repaint() directly with zero reactive
// relayout overhead; releasing eases smoothly into the nearest stop via p.AnimationFrame().
func (a *App) reasoningEffortSection(effortSig *myui.Signal[float64], effortIdx *myui.Memo[int], effortLevelsSig *myui.Memo[string]) {
	getLevels := func() []string {
		raw := effortLevelsSig.Peek()
		if raw == "" {
			return []string{"low", "medium", "high", "max"}
		}
		return strings.Split(raw, ",")
	}
	levelsNow := func() []string {
		if raw := effortLevelsSig.Get(); raw != "" {
			return strings.Split(raw, ",")
		}
		return []string{"low", "medium", "high", "max"}
	}
	myui.Column().Style(
		s.Width(s.Fill), s.Padding(10, 14, 12, 14), s.Gap(8), s.NoShrink(true),
		s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
	).Children(func() {
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Padding(0, 4)).Children(func() {
			myui.Column().Style(s.Gap(1)).Children(func() {
				myui.Text(func() string { return a.str().ReasoningEffort }).Style(s.FontSize(11), s.TextColor(colTextTertiary))
				myui.Text(func() string {
					return formatEffortName(effortValueAt(levelsNow(), float64(effortIdx.Get())))
				}).Style(s.FontSize(13.5), s.FontWeight(s.Semibold))
			})
			glyph(icBolt, 14, colTextTertiary)
		})

		const easeDur = 220 * time.Millisecond
		const trackPadX = float32(8)

		nowTime := func() time.Time {
			if a.ctx != nil {
				return a.ctx.Now()
			}
			return time.Now()
		}

		level := effortIndexForLevels(effortSig.Peek(), getLevels())
		holding := false
		held := float64(level)
		from := float64(level)
		var movedAt time.Time
		lastW := float32(268)

		thumbAt := func(t time.Time) (float64, bool) {
			if holding {
				return held, false
			}
			if movedAt.IsZero() {
				return float64(level), false
			}
			k := float64(t.Sub(movedAt)) / float64(easeDur)
			if k >= 1 {
				return float64(level), false
			}
			u := 1 - max(k, 0)
			ease := 1 - u*u*u
			return from + (float64(level)-from)*ease, true
		}

		var slider myui.Element

		stepTo := func(next int) {
			maxIdx := max(len(getLevels())-1, 1)
			next = max(0, min(next, maxIdx))
			if next == level {
				return
			}
			t := nowTime()
			from, _ = thumbAt(t)
			level = next
			movedAt = t
			effortSig.Set(float64(next))
			slider.Repaint()
			a.persistComposerSettings()
		}

		// A drag stores its level once, when the pointer lets go.
		var pressValue float64

		slider = myui.Box().
			Focusable().Role(myui.RoleSlider).Label("Reasoning effort slider").
			Step(1).
			Value(func() string {
				return formatEffortName(effortValueAt(levelsNow(), float64(effortIdx.Get())))
			}).
			OnPointer(func(ev myui.PointerEvent) {
				levels := getLevels()
				maxIdx := max(len(levels)-1, 1)
				switch ev.Kind {
				case myui.PointerPress, myui.PointerMove:
					if ev.Button != 0 {
						return
					}
					if !holding {
						pressValue = effortSig.Peek()
					}
					usableW := max(lastW-trackPadX*2, 1)
					frac := float64(max(0, min((ev.X-trackPadX)/usableW, 1)))
					pos := frac * float64(maxIdx)
					holding = true
					held = pos
					lvl := effortIndexForLevels(pos, levels)
					if lvl != level {
						level = lvl
						effortSig.Set(float64(lvl))
					}
					slider.Repaint()
				case myui.PointerRelease, myui.PointerCancel:
					if holding {
						t := nowTime()
						holding = false
						from = held
						movedAt = t
						lvl := effortIndexForLevels(held, levels)
						if lvl != level {
							level = lvl
							effortSig.Set(float64(lvl))
						}
						slider.Repaint()
						if effortSig.Peek() != pressValue {
							a.persistComposerSettings()
						}
					}
				}
			}).
			OnKey(func(k myui.KeyEvent) bool {
				if k.Mods != 0 {
					return false
				}
				maxIdx := max(len(getLevels())-1, 1)
				switch k.Key {
				case myui.KeyLeft, myui.KeyDown:
					stepTo(level - 1)
					return true
				case myui.KeyRight, myui.KeyUp:
					stepTo(level + 1)
					return true
				case myui.KeyHome:
					stepTo(0)
					return true
				case myui.KeyEnd:
					stepTo(maxIdx)
					return true
				}
				return false
			}).
			Style(
				s.Width(s.Fill), s.Height(pickerDimension(28, 44)), s.Radius(rheaRadiusControl),
				s.Cursor(s.CursorPointer),
			)

		// Sync visual and accessible slider state when effort or model levels change.
		myui.Effect(func() {
			levels := levelsNow()
			ext := effortIdx.Get()
			maxIdx := max(len(levels)-1, 1)
			slider.Range(0, float64(maxIdx), float64(ext))
			if !holding && ext != level {
				t := nowTime()
				from, _ = thumbAt(t)
				level = ext
				movedAt = t
				slider.Repaint()
			}
		})

		slider.Draw(func(p *myui.Painter, r myui.Rect) {
			if r.W > 0 {
				lastW = r.W
			}
			levels := getLevels()
			maxIdx := max(len(levels)-1, 1)
			pos, moving := thumbAt(p.Now())
			if moving {
				p.AnimationFrame()
			}
			frac := float32(max(0.0, min(pos, float64(maxIdx))) / float64(maxIdx))

			trackBg := s.LightDark(s.Hex("#e8e8ed"), s.Hex("#16161a"))
			trackEdge := s.LightDark(s.RGBA(0, 0, 0, 0.08), s.RGBA(255, 255, 255, 0.09))
			tickCol := s.LightDark(s.RGBA(0, 0, 0, 0.16), s.RGBA(255, 255, 255, 0.22))
			gradFrom := s.LightDark(s.RGBA(116, 90, 246, 0.09), s.RGBA(116, 90, 246, 0.14))
			gradTo := s.LightDark(s.RGBA(116, 90, 246, 0.34), s.RGBA(162, 136, 255, 0.48))
			thumbBg := s.LightDark(s.Hex("#ffffff"), s.Hex("#f5f5f8"))
			thumbEdge := s.LightDark(s.RGBA(0, 0, 0, 0.18), s.RGBA(186, 166, 255, 0.58))
			thumbNotch := s.LightDark(s.RGBA(0, 0, 0, 0.34), s.Hex("#27272d"))

			// Recessed track + hairline border
			p.Fill(r, trackBg, 8)
			p.Border(r, trackEdge, 1, 8)

			inner := myui.Rect{X: r.X + 1, Y: r.Y + 1, W: max(r.W-2, 0), H: max(r.H-2, 0)}
			padX := trackPadX - 1
			usableW := max(inner.W-padX*2, 1)
			thumbCenterX := inner.X + padX + usableW*frac

			// Active Oklab gradient fill + 4 crisp detent ticks
			p.Clip(inner, 7, func() {
				fillW := max(thumbCenterX-inner.X, 0)
				if fillW > 1 {
					p.FillGradient(
						myui.Rect{X: inner.X, Y: inner.Y, W: fillW, H: inner.H},
						myui.LinearGradient{From: gradFrom, To: gradTo, Angle: 90, Oklab: true},
						0,
					)
				}
				for i := 0; i <= maxIdx; i++ {
					tx := inner.X + padX + usableW*(float32(i)/float32(maxIdx))
					p.Line(tx, inner.Y+inner.H*0.36, tx, inner.Y+inner.H*0.64, 1.15, tickCol)
				}
			})

			// Sleek Zeron vertical pill handle (expands subtly while held)
			thumbW := float32(12)
			thumbH := max(inner.H-4, 16)
			if holding {
				thumbH = max(inner.H-2, 18)
			}
			thumbRect := myui.Rect{
				X: thumbCenterX - thumbW/2,
				Y: inner.Y + (inner.H-thumbH)/2,
				W: thumbW,
				H: thumbH,
			}
			p.Shadow(thumbRect, 4.5, 0, 1, 4, 0, s.RGBA(0, 0, 0, 0.18))
			p.Fill(thumbRect, thumbBg, 4.5)
			p.Border(thumbRect, thumbEdge, 1, 4.5)
			p.Line(thumbCenterX, thumbRect.Y+4.5, thumbCenterX, thumbRect.Y+thumbRect.H-4.5, 1.2, thumbNotch)
		})
	})
}

func sendSpinner() {
	const size = 14
	myui.Box().Style(s.Width(size), s.Height(size), s.NoShrink(true)).Draw(func(p *myui.Painter, rc myui.Rect) {
		angle := 0.0
		if !p.ReduceMotion() {
			p.AnimationFrame()
			angle = float64(time.Now().UnixNano()%int64(800*time.Millisecond)) / float64(800*time.Millisecond) * 2 * math.Pi
		}

		radius := math.Min(float64(rc.W), float64(rc.H)) * 0.36
		var arc myui.Path
		arc.Cap(myui.RoundCap)
		for i := 0; i <= 24; i++ {
			theta := angle + math.Pi/4 + 1.45*math.Pi*float64(i)/24
			x := rc.X + rc.W/2 + float32(radius*math.Cos(theta))
			y := rc.Y + rc.H/2 + float32(radius*math.Sin(theta))
			if i == 0 {
				arc.MoveTo(x, y)
			} else {
				arc.LineTo(x, y)
			}
		}
		p.StrokePath(&arc, 1.5, colPrimaryInk)
	})
}

func (a *App) sendCircleButton() {
	size := pickerDimension(28, 44)
	isStopping := a.parentRunning
	hasContent := func() bool {
		return strings.TrimSpace(a.draft.Get()) != "" || len(a.compose.files.Get()) > 0 || len(a.compose.quotes.Get()) > 0
	}
	myui.Show(isStopping, func() {
		myui.Show(hasContent, func() {
			iconBtn(icArrowUp, func() string {
				if a.shellApp().appPrefs.Get().RunningSend == "steer" {
					key := a.activeKey.Get()
					sess := a.activeSess.Get()
					if sess.State == client.SessionRunning && a.canSteerSession(hostByID(a.hosts.Get(), key.HostID), sess.Provider) {
						return [2]string{"立即引导", "Steer now"}[a.lang.Get()]
					}
					return [2]string{"立即发送", "Send now"}[a.lang.Get()]
				}
				return [2]string{"加入队列", "Queue message"}[a.lang.Get()]
			}, a.sendMessage).Disabled(a.activeRefilling).Style(s.Width(size), s.Height(size))
		})
		btn := myui.Row().Style(
			s.Width(size), s.Height(size), s.Radius(size/2), s.Align(s.Center), s.Justify(s.Center),
			s.BorderWidth(1), s.Cursor(s.CursorPointer), s.NoShrink(true), colorMotion(),
			s.Dynamic(func() s.Attr {
				// Demote Stop to Elevated Secondary while an approval card holds the single Primary CTA.
				if a.pendingApproval() != nil {
					return s.Of(
						s.Background(colSecondaryBtnBg),
						s.BorderColor(colSecondaryBtnBorder),
						s.Shadow(colSecondaryBtnShadow),
						s.Hover(s.Background(colSecondaryBtnHover)),
						s.Pressed(s.Background(colSecondaryBtnPressed)),
					)
				}
				return s.Of(
					s.Background(colPrimaryBg),
					s.BorderColor(colPrimaryBg),
					s.Hover(s.Background(colPrimaryHover), s.BorderColor(colPrimaryHover)),
					s.Pressed(s.Opacity(0.82)),
				)
			}),
		).Focusable().Role(myui.RoleButton).
			Label(func() string { return a.str().Stop }).
			OnClick(a.cancelTurn)
		btn.Children(func() {
			myui.Box().Style(
				s.Width(10), s.Height(10), s.Radius(3),
				s.Dynamic(func() s.Attr {
					if a.pendingApproval() != nil {
						return s.Background(s.Palette.Text)
					}
					return s.Background(colPrimaryInk)
				}),
			)
		})
	}, func() {
		creatingDraft := a.creatingDraftSession
		canSend := func() bool {
			h := a.chatTargetHost()
			if h.ConnState != client.ConnConnected || !hostHasReadyAgent(h, a.agentsForHost(h.ID)) || !hasContent() || creatingDraft() || a.checkingProjectTrust() || a.projectTrustAsk.Get() != (projectTrustAsk{}) || a.pendingApproval() != nil || a.activeRefilling() || a.messageSending(a.activeKey.Get()) {
				return false
			}
			if a.activeKey.Get().SessionID == "" {
				return !a.preparingLocation.Get() && (a.draftLocation.Get().NoProject || a.currentWorkspace().ID != "")
			}
			st := a.activeSess.Get().State
			return st == client.SessionIdle || st == client.SessionError || st == client.SessionWaitingSubagents
		}
		waiting := func() bool {
			return creatingDraft() || a.checkingProjectTrust() || a.preparingLocation.Get() || a.activeRefilling() || a.messageSending(a.activeKey.Get())
		}
		btn := myui.Row().Style(
			s.Width(size), s.Height(size), s.Radius(size/2), s.Align(s.Center), s.Justify(s.Center),
			s.BorderWidth(1), s.Cursor(s.CursorPointer), s.NoShrink(true), colorMotion(),
			s.Dynamic(func() s.Attr {
				if !canSend() && !waiting() {
					return s.Of(
						s.Background(colPrimaryDisabledBg),
						s.BorderColor(colPrimaryDisabledBorder),
						s.Disabled(s.Opacity(1), s.Cursor(s.CursorDefault)),
					)
				}
				return s.Of(
					s.Background(colPrimaryBg),
					s.BorderColor(colPrimaryBg),
					s.Hover(s.Background(colPrimaryHover), s.BorderColor(colPrimaryHover)),
					s.Pressed(s.Opacity(0.82)),
					s.Disabled(s.Opacity(1), s.Cursor(s.CursorDefault)),
				)
			}),
		).Focusable().Role(myui.RoleButton).
			Label(func() string { return a.str().Send }).
			Disabled(func() bool { return !canSend() }).
			OnClick(a.sendMessage)
		btn.Children(func() {
			myui.Show(waiting, func() {
				sendSpinner()
			}, func() {
				glyph(icArrowUp, 14.5, colPrimaryInk).Style(s.Disabled(s.TextColor(colPrimaryDisabledInk)))
			})
		})
	})
}
