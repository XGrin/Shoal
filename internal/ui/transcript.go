package ui

import (
	"fmt"
	"math"
	"path"
	"runtime"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/syntax"
)

// transcriptPane renders Zeron-style empty states / centered new-session composer,
// editorial virtualized transcript, and floating composer dock (zero top alert banners).
func (a *App) transcriptPane(mode layoutMode) {
	myui.Column().Style(
		s.Grow(1), s.MinWidth(0), s.Height(s.Fill),
		s.Background(colCanvasBg),
	).Children(func() {
		// Main transcript or Zeron-style centered empty/new-chat canvas
		myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Position(s.Relative)).Children(func() {
			myui.Show(func() bool { return len(a.rows.Get()) == 0 }, func() {
				myui.Dynamic(func() {
					hosts := a.hosts.Get()
					h := a.currentHost()
					wss := a.workspacesByH.Get()[h.ID]
					cp := a.str()

					// Thin-shell / zero-host state: calm centered actions to add a remote host or start bundled local Engine.
					if len(hosts) == 0 || h.ID == "" {
						myui.Column().Style(
							s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center),
							s.Padding(32), s.Gap(14),
						).Children(func() {
							myui.Row().Style(
								s.Width(44), s.Height(44), s.Radius(12), s.Align(s.Center), s.Justify(s.Center),
								s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
							).Children(func() {
								glyph(icServer, 20, colTextSecondary)
							})
							myui.Text(cp.NoHostsConnected).Style(
								s.FontSize(15.5), s.FontWeight(s.Semibold),
							)
							myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
								if _, canManageRemote := a.client.(client.RemoteHostManager); canManageRemote {
									hostActionBtn(cp.AddRemoteHost, true, func() {
										a.pairingErr.Set("")
										a.showManualPin.Set(false)
										a.remoteAddFormOpen.Set(true)
									})
								}
								if a.startLocalEngine != nil {
									myui.Dynamic(func() {
										lbl := cp.StartLocalEngine
										if a.localEngineBusy.Get() {
											lbl = cp.Connecting
										}
										hostActionBtn(lbl, false, a.startLocalEngineNow)
									})
								}
							})
						})
						return
					}

					if h.ID != "" && len(wss) == 0 && !a.draftLocation.Get().NoProject && a.activeSess.Get().ID == "" {
						// Exact Zeron empty-workbench state (zeron-04-empty-workbench.png):
						// single calm focal action, no competing bottom composer.
						myui.Column().Style(
							s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center),
							s.Padding(32), s.Gap(12),
						).Children(func() {
							myui.Row().Style(
								s.Width(44), s.Height(44), s.Radius(12), s.Align(s.Center), s.Justify(s.Center),
								s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
							).Children(func() {
								glyph(icFolder, 20, colTextSecondary)
							})
							myui.Column().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
								myui.Text(cp.AddProjectTitle).Style(
									s.FontSize(15.5), s.FontWeight(s.Semibold),
								)
								myui.Text(cp.AddProjectBody).Style(
									s.FontSize(13), s.TextColor(colTextSecondary), s.TextAlign(s.Center), s.MaxWidth(360),
								)
							})
							if h.ConnState == client.ConnConnected {
								addBtn := myui.Row().Style(
									s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
									s.Margin(4, 0, 0, 0), s.Padding(7, 14), s.Radius(8),
									s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
									s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer),
								).Focusable().Role(myui.RoleButton).Label(cp.AddProject).
									OnClick(func() { a.openProjectPicker(h.ID, true, mode == layoutMobile) })
								addBtn.Children(func() {
									glyph(icFolderPlus, 13.5, colTextSecondary)
									myui.Text(cp.AddProject).Style(s.FontSize(13), s.FontWeight(s.Medium))
								})
								if h.SupportsSessionLocations {
									quietActionPill(cp.NoProject, false, func() { a.draftWithoutProject(h.ID, mode == layoutMobile) })
								}
							}
						})
						return
					}

					// Zeron-style vertically centered draft / empty-session composer (zeron-06-project-empty.png)
					myui.Column().Style(
						s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center),
						s.Gap(14),
					).Children(func() {
						a.composerView(mode, true, nil)
					})
				})
			}, func() {
				// Full-height virtualized transcript with a floating Zeron-style composer overlay
				// and soft edge fades so scrolled content glides smoothly behind the composer
				// rather than stopping at a hard opaque blank band.
				pane := myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Position(s.Relative), s.Overflow(s.Clip))
				pane.Children(func() {
					padX := float32(28)
					defaultBase := float32(94)
					if mode == layoutMobile {
						padX = 14
						defaultBase = 128
					}
					metrics := &composerDockMetrics{
						dockHeight:      myui.NewSignal(defaultBase),
						baseHeight:      myui.NewSignal(defaultBase),
						footerHeight:    myui.NewSignal(float32(36)),
						paneWidth:       myui.NewSignal(float32(0)),
						paneHeight:      myui.NewSignal(float32(0)),
						jumpVisible:     myui.NewSignal(false),
						jumpWidth:       myui.NewSignal(float32(0)),
						hasParentPill:   myui.NewSignal(a.activeSess.Peek().ParentSessionID != ""),
						parentPillWidth: myui.NewSignal(float32(0)),
						hasSubagentPill: myui.NewSignal(a.hasActiveSubagentPeek()),
						subagentPillW:   myui.NewSignal(float32(0)),
						dockOpen:        myui.NewSignal(a.hasPendingSubagentApproval()),
					}
					paneSize := pane.Size()
					myui.Watch(paneSize.Get, func(sz, _ myui.Size) {
						if sz.Width > 0 {
							setFloatIfChanged(metrics.paneWidth, sz.Width)
						}
						if sz.Height > 0 {
							setFloatIfChanged(metrics.paneHeight, sz.Height)
						}
					})
					list := myui.List(a.displayRows, func(r *transcriptRow) string { return r.id }, func(r *transcriptRow, _ myui.ListRow) {
						a.renderTranscriptRow(r, metrics, mode)
					}).
						FollowEnd().
						MoveAnimation(myui.Animation{Duration: 200 * time.Millisecond, Ease: myui.CubicBezier(.165, .84, .44, 1)}).
						Overscan(16).
						RowStyle(s.Padding(0, padX)).
						Style(
							s.Grow(1), s.Width(s.Fill),
							s.PaddingTop(12),
							s.PaddingBottom(func() float32 {
								return transcriptBottomPadding(metrics.dockHeight.Get(), metrics.paneHeight.Get())
							}),
						)
					myui.Watch(func() [2]float32 {
						return [2]float32{metrics.dockHeight.Get(), metrics.paneHeight.Get()}
					}, func(v, _ [2]float32) {
						if v[1] > 0 {
							a.lastLogicalH = max(v[1]-12-transcriptBottomPadding(v[0], v[1]), 0)
							a.maybeClearFilledRise(a.risenContentH.Peek())
						}
					})
					myui.Watch(a.risenTurnSignature, func(_, _ string) {
						a.syncRisenContentHeight()
					})
					myui.OnCleanup(func() {
						a.stopRiseGlideTimer()
					})
					applyScrollbarInsets := func(baseH, paneH float32) {
						bottom := baseH + 4
						if paneH > 0 {
							if maxInset := max(paneH-80, 18); bottom > maxInset {
								bottom = maxInset
							}
						}
						list.ScrollbarInsets(s.Pad(18, 0, bottom, 0))
					}
					applyScrollbarInsets(defaultBase, 0)
					myui.Watch(func() [2]float32 {
						return [2]float32{metrics.baseHeight.Get(), metrics.paneHeight.Get()}
					}, func(v, _ [2]float32) {
						applyScrollbarInsets(v[0], v[1])
					})
					a.listEl = list
					metrics.forwardScroll = func(ev myui.ScrollEvent) bool {
						if ev.DY == 0 {
							return false
						}
						return list.ScrollBy(ev.DY)
					}
					myui.Watch(func() [2]bool {
						return [2]bool{list.AtEnd(), a.riseGliding.Get()}
					}, func(v, _ [2]bool) {
						atEnd, gliding := v[0], v[1]
						metrics.jumpVisible.Set(!atEnd && !gliding)
						if atEnd {
							a.unseenSinceScroll.Set(0)
							if gliding && a.riseGlidePending == "" {
								a.stopRiseGlideTimer()
								a.riseGliding.Set(false)
							}
						}
					})

					// Top edge soft fade so scrolled code blocks never hard-clip at the top chrome.
					myui.Box().IgnoreInput(true).Style(
						s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Height(18),
					).Draw(func(p *myui.Painter, rc myui.Rect) {
						p.FillGradient(rc, myui.LinearGradient{
							From:  colCanvasBg,
							To:    colCanvasBgClear,
							Angle: 180,
						}, 0)
					})

					// Bottom soft fade covering only the composer pill + quiet footer bar;
					// starts right at the composer top edge so the area flanking the collapsed
					// Subagents pill stays completely open over the live transcript.
					fadeBox := myui.Box().IgnoreInput(true).Style(
						s.Position(s.Absolute), s.Bottom(0), s.Left(0), s.Right(0),
						s.Height(func() float32 { return metrics.baseHeight.Get() + 8 }),
					)
					fadeBox.Draw(func(p *myui.Painter, rc myui.Rect) {
						if rc.H <= 0 {
							return
						}
						footerStop := float32(1) - (metrics.footerHeight.Peek()+4)/rc.H
						if footerStop < 0.25 {
							footerStop = 0.25
						} else if footerStop > 0.9 {
							footerStop = 0.9
						}
						p.FillGradient(rc, myui.LinearGradient{
							Angle: 180,
							Stops: []myui.GradientStop{
								{Color: colCanvasBgClear, At: 0},
								{Color: colCanvasBgMidFade, At: footerStop * 0.58},
								{Color: colCanvasBg, At: footerStop},
								{Color: colCanvasBg, At: 1},
							},
						}, 0)
					})
					myui.Watch(metrics.footerHeight.Get, func(_, _ float32) {
						fadeBox.Repaint()
					})

					// Opaque-band input shield: blocks hover/clicks from leaking through the
					// 100% opaque bottom fade onto hidden transcript items, while forwarding
					// wheel/trackpad scrolling directly to the transcript list.
					myui.Box().Style(
						s.Position(s.Absolute), s.Bottom(0), s.Left(0), s.Right(0),
						s.Height(func() float32 { return metrics.footerHeight.Get() + 4 }),
					).OnScroll(metrics.forwardScroll)

					a.composerView(mode, false, metrics)

					// Subtle floating "Jump to latest" pill centered above the composer (matching Zeron):
					// sits dead-center when alone or above an expanded/approval/stacked dock, and pairs
					// symmetrically beside a single collapsed pill with an 8pt gap when viewport width permits.
					myui.Show(func() bool { return !list.AtEnd() && !a.riseGliding.Get() }, func() {
						myui.Row().PassThrough(true).Style(
							s.Position(s.Absolute),
							s.Bottom(func() float32 {
								if _, paired := pairedDockPillWidth(mode, metrics, a.pendingApproval() != nil); paired {
									return metrics.baseHeight.Get() + composerDockGap
								}
								return metrics.dockHeight.Get() + composerDockGap
							}),
							s.Left(0), s.Right(0),
							s.Direction(s.Horizontal), s.Justify(s.Center),
						).Children(func() {
							pill := myui.Row().Style(
								dockPill(),
								s.Gap(5),
								s.X(func() float32 {
									if pillW, paired := pairedDockPillWidth(mode, metrics, a.pendingApproval() != nil); paired {
										return -(pillW + composerDockGap) / 2
									}
									return 0
								}),
								s.Enter(s.Y(8), s.Opacity(0)), s.Exit(s.Y(8), s.Opacity(0)),
								myui.Animate(&myui.Transition{Animation: myui.Animation{Duration: 200 * time.Millisecond, Ease: myui.CubicBezier(.165, .84, .44, 1)}, ExitDuration: 120 * time.Millisecond}),
							).Focusable().Role(myui.RoleButton).
								Label(func() string { return a.str().JumpToLatest }).
								OnClick(func() {
									a.unseenSinceScroll.Set(0)
									list.ScrollToEnd()
								})
							psz := pill.Size()
							myui.Watch(psz.Get, func(sz, _ myui.Size) {
								if sz.Width > 0 {
									setFloatIfChanged(metrics.jumpWidth, sz.Width)
								}
							})
							pill.Children(func() {
								glyph(icArrowDown, 14, s.Palette.Text)
								myui.Show(func() bool { return a.unseenSinceScroll.Get() > 0 }, func() {
									statusDot(colAccentTint, 6)
								})
								myui.Text(func() string {
									cp := a.str()
									if a.unseenSinceScroll.Get() > 0 {
										return cp.NewReply
									}
									return cp.JumpToLatest
								}).Style(s.FontSize(12), s.FontWeight(s.Medium))

							})
						})
					})
				})
			})
		})
	})
}

const conversationWidth = 660

func transcriptBottomPadding(dockH, paneH float32) float32 {
	desired := dockH + 14
	if paneH <= 0 {
		return desired
	}
	// Preserve a positive logical viewport height so MyGo's List.AtEnd() and
	// scrollbar geometry never collapse to zero on short windows or mobile keyboards.
	minView := min(float32(96), paneH*0.4)
	maxPad := max(paneH-12-minView, 0)
	return min(desired, maxPad)
}

func (a *App) renderTranscriptRow(r *transcriptRow, metrics *composerDockMetrics, mode layoutMode) {
	if r == a.runwayRow {
		// Zeron-style tail runway below a newly sent prompt: fills the remainder of the logical
		// viewport (minus a 1 DIP safety margin so subpixel rounding never pushes bottom past
		// List.AtEnd()'s 0.01 DIP tolerance) so sending a message sweeps older history off the
		// top and pins the new prompt at y = PaddingTop, shrinking smoothly to 0 as the reply grows.
		myui.Box().IgnoreInput(true).Style(
			s.Width(s.Fill),
			s.Height(func() float32 {
				if metrics == nil {
					return 0
				}
				paneH := metrics.paneHeight.Get()
				if paneH <= 0 {
					return 0
				}
				padBottom := transcriptBottomPadding(metrics.dockHeight.Get(), paneH)
				logicalH := max(paneH-12-padBottom, 0)
				return max(logicalH-a.risenContentH.Get()-1, 0)
			}),
		)
		return
	}
	rowEl := myui.Column().Style(s.Width(s.Fill), s.Align(s.Center))
	if g := r.group; g != nil && r != g.header {
		rowEl.Style(s.When(func() bool { return g.folding.Get() && !g.open(a.activeSess.Get()) }, s.Height(0), s.Opacity(0), s.Overflow(s.Clip)),
			myui.Animate(&myui.Transition{Height: true, Opacity: true, Animation: myui.Animation{Duration: activityFoldTime, Ease: myui.CubicBezier(.165, .84, .44, 1)}}))
	}
	if r != a.loadEarlierRow {
		ctx := myui.Current()
		rsz := rowEl.Size()
		myui.Watch(rsz.Get, func(sz, _ myui.Size) {
			if sz.Height <= 0 {
				return
			}
			if math.Abs(float64(sz.Height-r.measuredH)) > 0.005 {
				r.measuredH = sz.Height
				if a.isRowInRisenTurn(r) {
					a.syncRisenContentHeight()
				}
			}
			if a.riseGlidePending == r.id {
				a.finishPendingRiseGlide(r.id, ctx)
			}
		})
	}
	rowEl.Children(func() {
		myui.Column().Style(s.Width(s.Fill), s.MaxWidth(conversationWidth)).Children(func() {
			if r == a.loadEarlierRow {
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Width(s.Fill), s.Justify(s.Center),
					s.Padding(4, 0, 14, 0),
				).Children(func() {
					btn := myui.ButtonBase().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5),
						s.Height(28), s.Padding(0, 12), s.Radius(14),
						s.Background(colComposerBg), s.BorderWidth(1), s.BorderColor(colHairline),
						s.Shadow(colComposerLift), s.Cursor(s.CursorPointer),
						s.Hover(s.Background(colSurfaceRaised), s.BorderColor(colHairlineFirm)),
					).Label(func() string { return a.str().LoadEarlier }).OnClick(a.loadEarlierItems)
					btn.Children(func() {
						glyph(icChevUp, 12, colTextTertiary)
						myui.Text(func() string { return a.str().LoadEarlier }).Style(
							s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary),
						)
					})
				})
				return
			}
			if r == a.pendingThinkRow {
				a.renderTurnProgress()
				return
			}
			if r.group != nil && r == r.group.header {
				a.renderActivityHeader(r.group)
				return
			}
			if r.isActivity() {
				myui.Column().Style(s.Width(s.Fill), s.Position(s.Relative), s.Padding(1, 0, 1, 24), s.Enter(s.Opacity(0), s.Y(-6)), myui.Animate(&myui.Transition{Animation: myui.Animation{Duration: 360 * time.Millisecond, Ease: myui.CubicBezier(.19, 1, .22, 1)}})).Children(func() {
					myui.Box().Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Bottom(0), s.Width(21)).Draw(func(p *myui.Painter, rc myui.Rect) {
						var line myui.Path
						x := rc.X + 8
						line.MoveTo(x, rc.Y).LineTo(x, rc.Y+rc.H)
						if r.kind == client.ItemToolCall || r.delegation {
							y := rc.Y + 15
							line.MoveTo(x, y-6).QuadTo(x, y, x+6, y).LineTo(x+12, y)
						}
						p.StrokePath(&line, 1, colHairlineFirm)
					})
					if r.kind == client.ItemThinking {
						a.renderThought(r)
					} else if r.delegation {
						a.renderDelegation(r)
					} else {
						a.renderToolActivity(r)
					}
				})
				return
			}
			switch r.kind {
			case client.ItemUserMessage:
				// Zeron-style neutral right-aligned pill (zero border, zero blue cast) with hover timestamp + copy strip.
				hovered := myui.NewSignal(false)
				wrap := myui.Column().Style(s.Width(s.Fill)).OnHover(func(inside bool) {
					hovered.Set(inside)
				})
				if r.live {
					r.live = false
					wrap.Style(s.Enter(s.Opacity(0), s.Y(7)), chatMotion)
				}
				wrap.Children(func() {
					a.userMessageBody(r)
					a.renderMessageActionStrip(r, true, hovered, nil, mode)
				})

			case client.ItemAssistantMessage:
				hovered := myui.NewSignal(false)
				wrap := myui.Column().Style(s.Width(s.Fill)).OnHover(func(inside bool) {
					hovered.Set(inside)
				})
				if r.live {
					r.live = false
					wrap.Style(s.Enter(s.Opacity(0), s.Y(7)), chatMotion)
				}
				wrap.Children(func() {
					var revealed myui.Reader[bool]
					myui.Column().Style(s.Width(s.Fill), s.Padding(6, 0, 0, 0)).Children(func() {
						md := markdown.Stream(r.text, r.done, &a.mdOpts)
						revealed = md.Revealed()
					})
					a.renderMessageActionStrip(r, false, hovered, revealed, mode)
				})

			case client.ItemApproval:
				a.renderApprovalRecord(r)

			case client.ItemStatusNotice:
				if r.notice != nil {
					notice := r.notice.Peek()
					if notice.ChildSessionID != "" {
						a.renderDelegation(r)
						return
					}
					textCol := colTextTertiary
					if notice.IsError {
						textCol = s.Palette.Danger
					}
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.Padding(2, 0)).Children(func() {
						myui.Text(notice.Title).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(textCol))
						if notice.Detail != "" {
							myui.Text("· "+notice.Detail).Style(s.FontSize(12), s.TextColor(colTextTertiary))
						}
					})
				}
			}
		})
	})
}

func intervalClock(d time.Duration) *myui.Signal[time.Time] {
	ctx := myui.Current()
	now := myui.NewSignal(time.Now())
	var cancel func()
	var tick func()
	tick = func() {
		now.Set(time.Now())
		cancel = ctx.After(d, tick)
	}
	cancel = ctx.After(d, tick)
	myui.OnCleanup(func() { cancel() })

	return now
}

func secondClock() *myui.Signal[time.Time] {
	return intervalClock(time.Second)
}

func (a *App) renderTurnProgress() {
	now := secondClock()
	elapsed := func() int {
		start := a.turnObservedAt.Get()
		if start.IsZero() {
			return 0
		}
		return max(0, int(now.Get().Sub(start).Seconds()))
	}
	myui.Row().Style(s.Height(26), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
		thinkingSpinner()
		myui.DynamicOn(func() string { return workingWord(elapsed(), a.lang.Get()) }, func(word string) {
			letters := []rune(word)
			myui.Row().Style(s.Direction(s.Horizontal), s.Overflow(s.Clip)).Label(word).Children(func() {
				for i, ch := range letters {
					delay := 165 * time.Millisecond * time.Duration(i) / time.Duration(max(1, len(letters)-1))
					myui.Text(string(ch)).Style(s.FontSize(13), s.TextColor(colTextSecondary), s.Enter(s.Y(4.55), s.Scale(.6), s.Opacity(0)), myui.Animate(&myui.Transition{Animation: myui.Animation{Duration: 550 * time.Millisecond, Delay: delay, Ease: myui.CubicBezier(.22, 1, .36, 1)}}))
				}
			})
		})
		myui.Text(func() string { return workingElapsed(elapsed(), a.lang.Get()) }).Style(s.FontSize(13), s.TextColor(colTextTertiary))
	})
}

var foldMotion = myui.Animate(&myui.Transition{Height: true, Animation: myui.Animation{Duration: 260 * time.Millisecond, Ease: myui.CubicBezier(.165, .84, .44, 1)}})

func foldChevron(open func() bool, size float32, color s.Color) {
	glyph(icChevRight, size, color).Style(s.When(open, s.Rotate(90)), chatMotion)
}

func (a *App) renderThought(r *transcriptRow) {
	body := myui.Text(r.text).Selectable().Style(s.Width(s.Fill), s.Padding(4, 0, 4, 22), s.FontSize(14), s.TextColor(colTextSecondary))
	a.foldMessage(body, r.expanded, 4, 22, 0)
}

func (a *App) foldMessage(body myui.Element, open *myui.Signal[bool], lines int, indent, bottom float32) {
	body.Style(s.When(func() bool { return !open.Get() }, s.MaxLines(lines)), foldMotion)
	cut := body.Truncated()
	myui.Effect(func() {
		if cut.Get() && !open.Get() {
			body.Mask(myui.Mask{Image: myui.LinearGradient{Angle: 180, From: s.RGB(0, 0, 0), To: s.Transparent, Start: 1 - 1.5/float32(lines), End: 1}})
		} else {
			body.Mask()
		}
	})
	myui.Show(func() bool { return cut.Get() || open.Get() }, func() {
		label := func() string {
			if open.Get() {
				return a.str().ShowFewerLines
			}
			return a.str().ShowMoreLines
		}
		myui.ButtonBase().Label(label).Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.AlignSelf(s.Start), s.Height(20), s.Margin(3, 0, bottom, indent), s.Radius(5), s.Hover(s.Background(colRowHover))).OnClick(func() {
			a.holdTranscriptPlace()
			open.Set(!open.Peek())
		}).Children(func() {
			myui.Text(label).Style(s.FontSize(12), s.TextColor(colTextSecondary))
			glyph(icChevDown, 12, colTextSecondary).Style(s.When(open.Get, s.Rotate(180)), chatMotion)
		})
	})
}

func (a *App) holdTranscriptPlace() {
	if a.listEl != nil {
		a.listEl.HoldPlace()
	}
}

const activityFoldTime = 200 * time.Millisecond

// Keep the virtual rows mounted just until their exit animation finishes.
// Reopening cancels the pending removal, including on a rapid double click.
func (g *activityGroup) startFold(ctx *myui.Context) {
	g.cancelFold()
	g.folding.Set(true)
	g.stopFold = ctx.After(activityFoldTime, func() {
		g.stopFold = nil
		g.folding.Set(false)
	})
}

func (g *activityGroup) cancelFold() {
	if g.stopFold != nil {
		g.stopFold()
		g.stopFold = nil
		g.folding.Set(false)
	}
}

func (a *App) renderActivityHeader(group *activityGroup) {
	summary := myui.NewMemo(func() string { return activitySummary(group.members.Get(), a.lang.Get()) })
	myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Height(26), s.Gap(8), s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Label(summary.Get).OnClick(func() {
		a.holdTranscriptPlace()
		if group.open(a.activeSess.Peek()) {
			group.startFold(myui.Current())
			group.choice.Set(activityCollapsed)
		} else {
			group.cancelFold()
			group.choice.Set(activityExpanded)
		}
	}).Children(func() {
		myui.Show(func() bool {
			sess := a.activeSess.Get()
			return sess.State == client.SessionRunning && group.header.belongsToActiveTurn(sess)
		}, thinkingSpinner, func() {
			foldChevron(func() bool { return group.open(a.activeSess.Get()) }, 14, colTextSecondary)
		})
		myui.Text(summary.Get).Style(s.FontSize(13), s.TextColor(colTextSecondary))
	})
}

type activityPhrase struct{ zh, one, many string }

func activitySummary(rows []*transcriptRow, lang Lang) string {
	phrases := []activityPhrase{
		{"思考 %d 次", "Thought %d time", "Thought %d times"},
		{"运行 %d 条命令", "Ran %d command", "Ran %d commands"},
		{"编辑 %d 次", "Edited %d file", "Edited %d files"},
		{"写入 %d 次", "Wrote %d file", "Wrote %d files"},
		{"读取 %d 次", "Read %d file", "Read %d files"},
		{"调用 %d 次工具", "Used %d tool", "Used %d tools"},
		{"启动 %d 个子代理", "Started %d subagent", "Started %d subagents"},
	}
	counts := make([]int, len(phrases))
	failed := 0
	hasDelegation := containsDelegation(rows)
	for _, r := range rows {
		if !r.isActivity() {
			continue
		}
		index := 0
		if r.delegation {
			index = 6
		}
		if r.kind == client.ItemToolCall {
			index = 5
			if r.tool != nil {
				tool := r.tool.Get()
				if hasDelegation && isCompletedDelegationCall(tool) {
					continue
				}
				if tool.Status == client.ToolFailed {
					failed++
				}
				switch strings.ToLower(tool.Name) {
				case "bash", "shell", "exec", "command", "run":
					index = 1
				case "edit":
					index = 2
				case "write":
					index = 3
				case "read":
					index = 4
				}
			}
		}
		counts[index]++
	}
	var parts []string
	for i, count := range counts {
		if count == 0 {
			continue
		}
		format := phrases[i].zh
		if lang == LangEN {
			format = phrases[i].one
			if count > 1 {
				format = phrases[i].many
			}
		}
		parts = append(parts, fmt.Sprintf(format, count))
	}
	if failed > 0 {
		format := "%d 次失败"
		if lang == LangEN {
			format = "%d failed"
		}
		parts = append(parts, fmt.Sprintf(format, failed))
	}
	return strings.Join(parts, " · ")
}

func thinkingSpinner() {
	thinkingSpinnerSized(16)
}

func thinkingSpinnerSized(size float32) {
	myui.Box().Style(s.Width(size), s.Height(size), s.NoShrink(true)).Draw(func(p *myui.Painter, rc myui.Rect) {
		phase := 0.0
		if !p.ReduceMotion() {
			p.AnimationFrame()
			phase = math.Min(3.9, float64(time.Now().UnixMilli()%4800)/1000)
		}
		t := phase / 3.9
		pull := 360*(1-math.Cos(math.Pi*t)) - 14*math.Sin(math.Pi*t)
		smooth := func(x float64) float64 { x = max(0, min(1, x)); return x * x * (3 - 2*x) }
		amp := smooth(phase/.55) * smooth((3.9-phase)/.75)
		unit := math.Min(float64(rc.W), float64(rc.H)) / 24
		for i := 0; i < 8; i++ {
			center := float64(45 * i)
			delta := math.Remainder(pull-center, 360)
			width := 40.0
			if delta < 0 {
				width = 26
			}
			stretch := amp * math.Exp(-delta*delta/(width*width))
			center += math.Copysign(9*stretch, delta)
			half := 10.95 * (1 + 1.3*stretch)
			var path myui.Path
			path.Cap(myui.RoundCap)
			for j := 0; j <= 8; j++ {
				angle := (center - half + 2*half*float64(j)/8) * math.Pi / 180
				x := rc.X + rc.W/2 + float32(10*unit*math.Sin(angle))
				y := rc.Y + rc.H/2 - float32(10*unit*math.Cos(angle))
				if j == 0 {
					path.MoveTo(x, y)
				} else {
					path.LineTo(x, y)
				}
			}
			p.StrokePath(&path, float32(unit*2), colAccentTint.Mix(s.LightDark(s.Hex("#000000"), s.Hex("#ffffff")), float32(.6*stretch)))
		}
	})
}

// agentStatusIcon renders Zeron's StatusIcon for active/attention agent states.
func agentStatusIcon(state client.SessionState, size float32) {
	switch state {
	case client.SessionRunning, client.SessionWaitingSubagents:
		thinkingSpinnerSized(size)
	case client.SessionWaitingApproval:
		glyph(icStatusApproval, size, s.Palette.Warning)
	case client.SessionError:
		glyph(icStatusFailed, size, s.Palette.Danger)
	}
}

func toolVerb(name string, status client.ToolStatus, lang Lang) string {
	switch name {
	case "shoal_models_list":
		return [2]string{"查看模型", "List models"}[lang]
	case "shoal_agents_list":
		return [2]string{"查看可用代理", "List agents"}[lang]
	case "shoal_sessions_list":
		return [2]string{"列出会话", "List sessions"}[lang]
	case "shoal_sessions_search":
		return [2]string{"搜索会话", "Search sessions"}[lang]
	case "shoal_sessions_read":
		return [2]string{"读取会话", "Read session"}[lang]
	case "Delegation", "shoal_subagents_start", "shoal_subagents_start_many":
		return [2]string{"委派子任务", "Delegate"}[lang]
	}
	if status != client.ToolDone {
		return name
	}
	switch name {
	case "Shell", "Run", "Bash":
		return [2]string{"已运行", "Ran"}[lang]
	case "Read":
		return [2]string{"已读取", "Read"}[lang]
	case "Write":
		return [2]string{"已写入", "Wrote"}[lang]
	case "Edit":
		return [2]string{"已编辑", "Edited"}[lang]
	}
	return name
}

func containsDelegation(rows []*transcriptRow) bool {
	for _, row := range rows {
		if row.delegation {
			return true
		}
	}
	return false
}

func isCompletedDelegationCall(tool client.ToolCall) bool {
	return tool.Status == client.ToolDone &&
		(tool.Name == "Delegation" ||
			tool.Name == "shoal_subagents_start" || tool.Name == "shoal_subagents_start_many" ||
			(tool.Name == "Search" && (tool.Summary == "shoal_subagents_start" || tool.Summary == "shoal_subagents_start_many")))
}

var (
	shellCommand      = s.LightDark(s.Hex("#8250df"), s.Hex("#d2a8ff"))
	shellOperator     = s.LightDark(s.Hex("#cf222e"), s.Hex("#ff7b72"))
	shellString       = s.LightDark(s.Hex("#0a3069"), s.Hex("#a5d6ff"))
	shellFlag         = s.LightDark(s.Hex("#0550ae"), s.Hex("#79c0ff"))
	commandLineBreaks = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ")
)

func commandSpans(command string) []myui.Span {
	command = commandLineBreaks.Replace(command)
	tokens, _ := syntax.LanguageNamed("shell").Tokenizer.Tokenize(command, 0, nil)
	spans := make([]myui.Span, 0, len(tokens))
	start := 0
	executable := true
	for _, tok := range tokens {
		part := command[start:tok.End]
		start = tok.End
		color := s.Palette.Text
		switch tok.Kind {
		case syntax.TokenOperator, syntax.TokenKeyword:
			color = shellOperator
			executable = strings.ContainsAny(part, ";&|") || part == "then" || part == "do"
		case syntax.TokenString:
			color = shellString
			executable = false
		case syntax.TokenNumber, syntax.TokenEscape:
			color = shellFlag
			executable = false
		case syntax.TokenComment:
			color = colTextTertiary
		default:
			// The generic shell lexer merges adjacent plain words and marks
			// builtins even inside paths. Only color names in command position.
			for part != "" {
				word := strings.TrimLeft(part, " \t")
				n := strings.IndexAny(word, " \t")
				if n < 0 {
					n = len(word)
				}
				width := len(part) - len(word) + n
				color = s.Palette.Text
				if n > 0 {
					if executable {
						color = shellCommand
					} else if strings.HasPrefix(word, "-") || strings.HasPrefix(word, "$") {
						color = shellFlag
					}
					executable = false
				}
				spans = append(spans, myui.Span{Text: part[:width], Style: s.TextColor(color)})
				part = part[width:]
			}
			continue
		}
		spans = append(spans, myui.Span{Text: part, Style: s.TextColor(color)})
	}
	return spans
}

// renderToolActivity renders a borderless Zeron-style collapsible tree row
// instead of heavy bordered boxes. All tool fields reactively update as real Agents stream output.
func (a *App) renderToolActivity(r *transcriptRow) {
	command := func() string { return r.tool.Get().Command }
	myui.Column().Style(s.Width(s.Fill), s.BorderWidth(1), s.BorderColor(s.RGBA(0, 0, 0, 0)), s.Radius(8), s.Overflow(s.Clip), chatMotion,
		s.When(func() bool { return r.expanded.Get() && command() != "" },
			s.Background(colSurfaceSubtle), s.BorderColor(colHairlineFirm)),
	).Children(func() {
		myui.DynamicOn(func() bool {
			tc := r.tool.Get()
			return strings.TrimSpace(tc.Output) != "" || strings.TrimSpace(tc.FilePath) != ""
		}, func(hasDetails bool) {
			var row myui.Element
			if hasDetails {
				co := myui.CollapsibleBase(r.expanded)
				row = co.Trigger.OnClick(func() {
					a.holdTranscriptPlace()
					r.expanded.Set(!r.expanded.Peek())
				}).Style(s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer))
			} else {
				row = myui.Row()
			}
			row.Label(func() string {
				tc := r.tool.Get()
				return fmt.Sprintf("%s %s", tc.Name, tc.Summary)
			}).
				Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7),
					s.Width(s.Fill), s.Height(26), s.Padding(0, 5), s.Radius(6), chatMotion,
					s.When(func() bool { return r.expanded.Get() && command() != "" },
						s.Background(colComposerBg), s.Radius(0)),
				).Children(func() {
				myui.Dynamic(func() {
					tc := r.tool.Get()
					icCol := colTextTertiary
					if tc.Status == client.ToolFailed {
						icCol = s.Palette.Danger
					}
					sess := a.activeSess.Get()
					if tc.Status == client.ToolRunning && sess.State == client.SessionRunning && r.belongsToActiveTurn(sess) {
						thinkingSpinner()
					} else {
						glyph(toolGlyph(tc.Name), 16, icCol)
					}
				})
				myui.Text(func() string { tc := r.tool.Get(); return toolVerb(tc.Name, tc.Status, a.lang.Get()) }).Style(s.Dynamic(func() s.Attr {
					col := colTextSecondary
					if r.tool.Get().Status == client.ToolFailed {
						col = s.Palette.Danger
					}
					return s.Of(s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(col), s.NoShrink(true))
				}))
				myui.Show(func() bool { return command() != "" }, func() {
					myui.DynamicOn(r.expanded.Get, func(open bool) {
						paint := func() { myui.Spans(func() []myui.Span { return commandSpans(command()) }) }
						if open {
							myui.Row().Style(s.Overflow(s.ScrollX), s.Grow(1), s.MinWidth(0), s.Height(24), s.Align(s.Center)).Children(func() {
								myui.RichText(paint).Selectable().Style(s.Font("monospace"), s.FontSize(12.5), s.NoWrap(true), s.NoShrink(true))
							})
						} else {
							myui.RichText(paint).Style(s.Font("monospace"), s.FontSize(12.5), s.MaxLines(1), s.MinWidth(0))
						}
					})
				}, func() {
					myui.Text(func() string {
						tc := r.tool.Get()
						if tc.Name == tc.Summary && strings.HasPrefix(tc.Name, "shoal_") {
							return ""
						}
						if tc.FilePath != "" && tc.FilePath == tc.Summary {
							return path.Base(strings.ReplaceAll(tc.FilePath, "\\", "/"))
						}
						return tc.Summary
					}).Style(s.Font("monospace"), s.FontSize(12.5), s.TextColor(colTextSecondary), s.MaxLines(1), s.MinWidth(0))
				})
				myui.Show(func() bool { return r.tool.Get().AddedLines != nil }, func() {
					myui.Text(func() string {
						n := r.tool.Get().AddedLines
						if n == nil {
							return ""
						}
						return fmt.Sprintf("+%d", *n)
					}).Style(s.Font("monospace"), s.TextColor(s.Palette.Success), s.FontSize(12), s.NoShrink(true), s.NoWrap(true))
				})
				myui.Box().Style(s.Grow(1), s.When(func() bool { return r.expanded.Get() && command() != "" }, s.Grow(0)))
				myui.Show(func() bool { return r.expanded.Get() && command() != "" }, func() {
					iconBtn(icCopy, func() string { return a.str().CopyCommand }, func() {
						myui.Current().WriteClipboard(r.tool.Peek().Command)
					})
				})
				myui.Text(func() string {
					tc := r.tool.Get()
					if tc.Status == client.ToolRunning {
						return a.str().ToolRunning
					}
					if tc.Status == client.ToolFailed {
						return a.str().ToolFailed
					}
					return tc.Duration
				}).Style(s.Dynamic(func() s.Attr {
					col := colTextTertiary
					if r.tool.Get().Status == client.ToolFailed {
						col = s.Palette.Danger
					}
					return s.Of(s.FontSize(11.5), s.TextColor(col), s.NoShrink(true))
				}))
				if hasDetails {
					foldChevron(r.expanded.Get, 12, colTextTertiary)
				}

			})

			if !hasDetails {
				return
			}
			// Vertical tree-line detail block (matches Zeron mobile-tools.png)
			animatedReveal(r.expanded.Get, true, func() {
				panel := myui.Column()
				panel.Children(func() {
					panel.Style(
						s.Margin(2, 0, 4, 10), s.Padding(4, 0, 4, 14), s.Gap(4),
						s.BorderWidth(0, 0, 0, 1), s.BorderColor(colHairlineFirm),
						s.When(func() bool { return command() != "" }, s.Margin(0), s.Padding(0), s.Gap(0), s.BorderWidth(1, 0, 0, 0), s.Width(s.Fill)),
					)
					myui.Dynamic(func() {
						tc := r.tool.Get()
						if tc.FilePath != "" {
							myui.Text(tc.FilePath).Selectable().Style(
								s.Font("monospace"), s.FontSize(12), s.TextColor(colTextSecondary),
							)
						}
						if tc.Output != "" {
							myui.Text(strings.TrimSuffix(tc.Output, "\n")).Selectable().Style(
								s.Font("monospace"), s.FontSize(12.5), s.TextColor(s.Palette.Text),
								s.When(func() bool { return tc.Command != "" }, s.Padding(10, 12)),
							)
							if tc.Command != "" {
								cp := a.str()
								n := strings.Count(strings.TrimSuffix(tc.Output, "\n"), "\n") + 1
								lines := fmt.Sprintf("%d 行", n)
								if a.lang.Get() == LangEN {
									lines = fmt.Sprintf("%d lines", n)
									if n == 1 {
										lines = "1 line"
									}
								}
								myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Width(s.Fill),
									s.Padding(4, 10), s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline)).Children(func() {
									myui.Text(lines).Style(s.FontSize(11.5), s.TextColor(colTextTertiary))
									copyButton := myui.ButtonBase().Label(cp.CopyOutput).Style(
										s.Direction(s.Horizontal), s.Gap(4), s.Padding(2, 4), s.Radius(5),
										s.Hover(s.Background(colRowHover)),
									).OnClick(func() { myui.Current().WriteClipboard(tc.Output) })
									copyButton.Children(func() {
										glyph(icCopy, 12, colTextTertiary)
										myui.Text(cp.Copy).Style(s.FontSize(11.5), s.TextColor(colTextSecondary))
									})
								})
							}
						}
					})
				})
			}, nil)
		})
	})
}

// renderApprovalRecord mirrors Zeron's quiet single-line transcript status pill
// ("Question Approve command → Yes") while pending actions live in the composer dock.
func (a *App) renderApprovalRecord(r *transcriptRow) {
	if r.approval == nil {
		return
	}
	ap := r.approval
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8),
		s.Margin(4, 0), s.Padding(8, 12), s.Radius(10),
		s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
	).Children(func() {
		if ap.Risk == client.RiskHigh {
			glyph(icAlert, 14, s.Palette.Danger)
		} else {
			glyph(icShield, 14, colTextSecondary)
		}
		myui.Text(func() string {
			cp := a.str()
			if ap.Risk == client.RiskHigh {
				return cp.ApprovalRequired + " · " + cp.RiskHigh
			}
			return cp.ApprovalRequired + " · " + cp.RiskMedium
		}).Style(
			s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.NoShrink(true),
		)
		myui.Text(func() string {
			cp := a.str()
			switch r.decision.Get() {
			case client.ApprovalApproved:
				return "→ " + cp.Approved
			case client.ApprovalDenied:
				return "→ " + cp.Denied
			case client.ApprovalExpired:
				return "→ " + cp.Expired
			default:
				return cp.AwaitingDecision
			}
		}).Style(s.Dynamic(func() s.Attr {
			col := colTextTertiary
			if r.decision.Get() == client.ApprovalDenied || r.decision.Get() == client.ApprovalExpired {
				col = s.Palette.Danger
			} else if r.decision.Get() == client.ApprovalApproved {
				col = s.Palette.Text
			}
			return s.Of(s.FontSize(12.5), s.TextColor(col), s.NoShrink(true))
		}))
		myui.Text(ap.Command).Style(
			s.Font("monospace"), s.FontSize(11.5), s.TextColor(colTextTertiary),
			s.MaxLines(1), s.MinWidth(0), s.Grow(1),
		)
	})
}

// renderMessageActionStrip renders Zeron's hover-revealed message footer lane (ds/transcript.luau `strip`):
// a fixed-height lane below user and assistant messages containing the muted timestamp (55% opacity)
// and a 24x24 copy button with 1.2s checkmark feedback, hidden while streaming to avoid layout shift.
func (a *App) renderMessageActionStrip(r *transcriptRow, alignEnd bool, hovered *myui.Signal[bool], revealed myui.Reader[bool], mode layoutMode) {
	ctx := myui.Current()
	copied := myui.NewSignal(false)
	var cancelReset func()
	myui.OnCleanup(func() {
		if cancelReset != nil {
			cancelReset()
			cancelReset = nil
		}
	})

	copyMessage := func() {
		text := r.text.Peek()
		if strings.TrimSpace(text) == "" {
			return
		}
		ctx.WriteClipboard(text)
		copied.Set(true)
		if cancelReset != nil {
			cancelReset()
		}
		cancelReset = ctx.After(1200*time.Millisecond, func() {
			cancelReset = nil
			copied.Set(false)
		})
	}

	// Touch devices (mobile, tablet/iPad split view, and iOS/Android builds) clear hover on tap-up,
	// so keep the compact action strip visible there; desktop uses clean hover reveal.
	alwaysVisible := mode != layoutDesktop || runtime.GOOS == "ios" || runtime.GOOS == "android"

	justify := s.Start
	if alignEnd {
		justify = s.End
	}
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Width(s.Fill),
		s.Height(30), s.Padding(6, 0, 0, 0),
		s.Align(s.Center), s.Justify(justify),
	).Children(func() {
		visible := func() bool {
			if !r.done.Get() {
				return false
			}
			if revealed != nil && !revealed.Get() {
				return false
			}
			if r.createdAt.IsZero() && strings.TrimSpace(r.text.Get()) == "" {
				return false
			}
			return hovered.Get() || copied.Get() || alwaysVisible
		}
		myui.Show(visible, func() {
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8),
				s.Enter(s.Opacity(0)), s.Exit(s.Opacity(0)),
				myui.Animate(&myui.Transition{
					Animation: myui.Animation{Duration: 150 * time.Millisecond},
					Opacity:   true,
				}),
			).Children(func() {
				if !r.createdAt.IsZero() {
					myui.Text(func() string {
						return formatMessageTimestamp(r.createdAt, time.Now(), a.lang.Get())
					}).Style(
						s.FontSize(12), s.TextColor(colTextSecondary), s.Opacity(0.55), s.NoShrink(true),
					)
				}
				myui.Show(func() bool { return strings.TrimSpace(r.text.Get()) != "" }, func() {
					btn := myui.ButtonBase().
						Label(func() string { return a.str().CopyMessage }).
						Tooltip(func() string {
							if copied.Get() {
								return a.str().Copied
							}
							return a.str().CopyMessage
						}).
						OnClick(copyMessage).
						Style(
							s.Width(24), s.Height(24), s.Radius(6),
							s.Align(s.Center), s.Justify(s.Center),
							s.Background(s.Transparent),
							s.Hover(s.Background(colRowHover)),
							s.Pressed(s.Background(colBarPressed)),
							s.Cursor(s.CursorPointer), s.NoShrink(true),
						)
					btn.Children(func() {
						myui.DynamicOn(copied.Get, func(isCopied bool) {
							if isCopied {
								glyph(icCheck, 14, colTextSecondary)
							} else {
								glyph(icCopy, 14, colTextSecondary)
							}
						})
					})
				})
			})
		})
	})
}

func formatMessageTimestamp(t, now time.Time, lang Lang) string {
	if t.IsZero() {
		return ""
	}
	lt := t.Local()
	sameYear := lt.Year() == now.Local().Year()
	if lang == LangZH {
		if sameYear {
			return lt.Format("1月2日 15:04")
		}
		return lt.Format("2006年1月2日 15:04")
	}
	if sameYear {
		return lt.Format("Jan 2, 3:04 PM")
	}
	return lt.Format("Jan 2, 2006, 3:04 PM")
}
