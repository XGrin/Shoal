package ui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"path"
	"runtime"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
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
		a.rewindDialog(mode)
		// Main transcript or Zeron-style centered empty/new-chat canvas
		myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Position(s.Relative)).Children(func() {
			myui.Show(func() bool { return len(a.rows.Get()) == 0 && a.activeSess.Get().Rewind == nil }, func() {
				myui.Dynamic(func() {
					hosts := a.hosts.Get()
					h := a.chatTargetHost()
					wss := a.workspacesByH.Get()[h.ID]
					cp := a.str()

					// Thin-shell / zero-host state: calm centered actions to add a remote host or start bundled local Engine.
					if len(hosts) == 0 || h.ID == "" {
						myui.Column().Style(
							s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center),
							s.Padding(32), s.Gap(14),
						).Children(func() {
							myui.Row().Style(
								s.Width(44), s.Height(44), s.Radius(rheaRadiusField), s.Align(s.Center), s.Justify(s.Center),
								s.Background(colCanvasSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
							).Children(func() {
								glyph(icServer, 20, colTextSecondary)
							})
							myui.Text(cp.NoHostsConnected).Style(
								s.FontSize(15.5), s.FontWeight(s.Semibold),
							)
							myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
								if _, canManageRemote := a.client.(client.RemoteHostManager); canManageRemote {
									formAction(cp.AddRemoteHost, false, func() {
										a.clearPairingErr()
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
										btn, _ := buttonBase(buttonGhost, lbl, 28, a.startLocalEngineNow)
										btn.Style(s.Padding(0, 12)).Children(func() {
											myui.Text(lbl).Style(buttonTextAttr(buttonGhost, 12))
										})
									})
								}
							})
						})
						return
					}

					if h.ID != "" && len(wss) == 0 && !a.draftLocation.Get().NoProject && a.activeSess.Get().ID == "" {
						readyAgent := hostHasReadyAgent(h, a.agentsForHost(h.ID))
						myui.Column().Style(
							s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center),
							s.Padding(32), s.Gap(12),
						).Children(func() {
							myui.Row().Style(
								s.Width(44), s.Height(44), s.Radius(rheaRadiusField), s.Align(s.Center), s.Justify(s.Center),
								s.Background(colCanvasSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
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
								myui.Row().Style(
									s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
									s.Gap(8), s.Wrap(true), s.Margin(4, 0, 0, 0),
								).Children(func() {
									btnH := pickerDimension(32, mobileTouchTarget)
									addBtn, _ := buttonBase(buttonSecondary, cp.AddProject, btnH, func() {
										a.openProjectPicker(h.ID, true, mode == layoutMobile)
									})
									addBtn.Style(s.Gap(6), s.Padding(0, 14)).Children(func() {
										glyph(icFolderPlus, 13.5, colTextSecondary)
										myui.Text(cp.AddProject).Style(buttonTextAttr(buttonSecondary, 13))
									})

									quickBtn, _ := buttonBase(buttonGhost, cp.StartChatWithoutProject, btnH, func() {
										a.draftWithoutProject(h.ID, mode == layoutMobile)
									})
									quickBtn.Style(s.Gap(6), s.Padding(0, 12)).Children(func() {
										glyph(icChat, 13.5, colTextSecondary)
										myui.Text(cp.StartChatWithoutProject).Style(buttonTextAttr(buttonGhost, 13))
									})
								})
								if !readyAgent {
									a.agentReadinessNotice(h, cp, mode, true)
								}
							}
						})
						return
					}

					// Vertically centered draft / empty-session canvas with a scrollable wrapper so
					// short viewports, mobile keyboards, or tall multi-line drafts never push the
					// composer out of reach. Justify(Center) sits directly on ScrollView so the first
					// frame lays out centered without waiting for a post-present Size() readback.
					winSize := myui.Current().Size()
					outer := myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
					outerSize := outer.Size()
					viewportH := func() float32 {
						if h := outerSize.Get().Height; h > 0 {
							return h
						}
						return winSize.Get().Height
					}
					compact := func() bool {
						h := viewportH()
						return h > 0 && h < 380
					}
					hideSubtitle := func() bool {
						h := viewportH()
						return h > 0 && h < 240
					}
					outer.Children(func() {
						myui.ScrollView().Style(
							s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
							s.Align(s.Center), s.Justify(s.Center),
							s.Dynamic(func() s.Attr {
								if compact() {
									return s.Of(s.Padding(10, 0), s.Gap(12))
								}
								return s.Of(s.Padding(16, 0), s.Gap(20))
							}),
						).Children(func() {
							if !a.isSideChat() {
								myui.Show(func() bool { return a.activeSess.Get().ID == "" }, func() {
									a.newSessionGreetingView(mode, compact, hideSubtitle)
								})
							}
							a.composerView(mode, true, nil)
						})
					})
				})
			}, func() {
				// Full-height virtualized transcript with a floating Zeron-style composer overlay
				// and soft edge fades so scrolled content glides smoothly behind the composer
				// rather than stopping at a hard opaque blank band.
				pane := myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Position(s.Relative), s.Overflow(s.Clip)).OnKey(func(k myui.KeyEvent) bool {
					if k.Key == myui.KeyEscape && k.Mods == 0 && !k.Repeat && a.find.open.Peek() {
						if a.composerEl == nil || !a.composerEl.Valid() || !a.composerEl.Focused() {
							a.closeFindBar(true)
							return true
						}
					}
					return false
				})
				pane.Children(func() {
					padX := float32(28)
					defaultBase := composerBaseHeight(mode == layoutMobile)
					if mode == layoutMobile {
						padX = 14
					}
					metrics := &composerDockMetrics{
						dockHeight:   myui.NewSignal(defaultBase),
						baseHeight:   myui.NewSignal(defaultBase),
						footerHeight: myui.NewSignal(float32(36)),
						paneWidth:    myui.NewSignal(float32(0)),
						paneHeight:   myui.NewSignal(float32(0)),
						jumpVisible:  myui.NewSignal(false),
						dockOpen:     myui.NewSignal(a.hasPendingSubagentApproval()),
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
					paneCtx := myui.Current()
					// MyGo stretches a scroll container that ends at the bottom inset edge under the
					// inset after laying it out, so the list's view would alternate between the pane's
					// height and the stretched one from one frame to the next: the content jumps by
					// the inset on the first scroll, and the end counts as shown while it is still
					// under the keyboard. The phone transcript ends at that edge, so it takes the
					// inset itself: the list runs on under the edge, kept clear of the stretch, and
					// its bottom padding holds the end of the content above the composer.
					safe := paneCtx.SafeArea()
					underInset := func() float32 {
						if mode != layoutMobile {
							return 0
						}
						return safe.Get().Bottom
					}
					scroll := myui.NewScrollState()
					foldTailH := myui.NewSignal(float32(0))
					var foldBase float32
					var foldTracks []foldTrack
					foldCurrent := func() float32 {
						sum := foldBase
						for _, tr := range foldTracks {
							sum += tr.value()
						}
						return sum
					}
					currentRiseRunwayH := func() float32 {
						if a.risenPromptID.Get() == "" {
							return 0
						}
						paneH := metrics.paneHeight.Get()
						if paneH <= 0 {
							return 0
						}
						padBottom := transcriptBottomPadding(metrics.dockHeight.Get(), paneH)
						logicalH := max(paneH-12-padBottom, 0)
						return max(logicalH-a.risenContentH.Get()-1, 0)
					}
					// Reserve the unused viewport height on the growing row. A separate
					// spacer updates one frame after a wrap and lets FollowEnd jump.
					// Keep the progress indicator directly beneath streaming thoughts.
					a.displayCache.memoBufIdx = -1
					visibleRows := myui.NewMemoFunc(func() []*transcriptRow {
						rows := a.displayRows()
						if a.displayCache.memoBufIdx < 0 {
							a.displayCache.memoBufIdx = a.displayCache.activeBuf
						}
						return rows
					}, func(prev, next []*transcriptRow) bool {
						if displayRowsEqual(prev, next) {
							return true
						}
						a.displayCache.memoBufIdx = a.displayCache.activeBuf
						return false
					})
					stretchRow := myui.NewMemo(func() *transcriptRow {
						if a.risenPromptID.Get() == "" || a.foldTailActive.Get() {
							return nil
						}
						rows := visibleRows.Get()
						n := len(rows)
						if n < 2 || rows[n-1] != a.runwayRow {
							return nil
						}
						if n >= 3 && rows[n-2] == a.pendingThinkRow {
							prev := rows[n-3]
							if prev.kind == client.ItemAssistantMessage ||
								(prev.kind == client.ItemThinking && prev.group != nil && !prev.group.folding.Get()) {
								return prev
							}
						}
						if rows[n-2].kind != client.ItemAssistantMessage {
							return nil
						}
						return rows[n-2]
					})
					stretchWithProgress := myui.NewMemo(func() bool {
						if stretchRow.Get() == nil {
							return false
						}
						rows := visibleRows.Get()
						return len(rows) >= 3 && rows[len(rows)-2] == a.pendingThinkRow
					})
					metrics.riseRunwayH = func() float32 {
						if stretchRow.Get() != nil {
							return 0
						}
						return currentRiseRunwayH()
					}
					metrics.foldTail = foldTailH
					list := myui.List(visibleRows.Get, func(r *transcriptRow) string {
						if r.kind == client.ItemApproval && r.group != nil {
							return r.id + ":activity"
						}
						return r.id
					}, func(r *transcriptRow, _ myui.ListRow) {
						if r == a.pendingThinkRow {
							myui.Show(func() bool {
								return !stretchWithProgress.Get()
							}, func() { a.renderTranscriptRow(r, metrics, mode) })
						} else if r.kind == client.ItemAssistantMessage || r.kind == client.ItemThinking {
							myui.Column().Style(s.Width(s.Fill), s.MinHeight(func() float32 {
								if stretchRow.Get() != r {
									return 0
								}
								if space := currentRiseRunwayH(); space > 0 {
									if stretchWithProgress.Get() {
										return r.measuredH + a.pendingThinkRow.measuredH + space
									}
									return r.measuredH + space
								}
								return 0
							})).Children(func() {
								a.renderTranscriptRow(r, metrics, mode)
								myui.Show(func() bool { return stretchRow.Get() == r && stretchWithProgress.Get() }, func() { a.renderTranscriptRow(a.pendingThinkRow, metrics, mode) })
							})
						} else {
							a.renderTranscriptRow(r, metrics, mode)
						}
					}).
						FollowEnd().
						MoveAnimation(myui.Animation{Duration: 200 * time.Millisecond, Ease: myui.CubicBezier(.165, .84, .44, 1)}).
						Overscan(16).
						RowStyle(s.Padding(0, padX)).
						Style(
							s.Grow(1), s.Width(s.Fill), s.MarginBottom(func() float32 { return -underInset() }),
							s.PaddingTop(12),
							s.PaddingBottom(func() float32 {
								return transcriptBottomPadding(metrics.dockHeight.Get(), metrics.paneHeight.Get()) + underInset()
							}),
						)
					list.TrackScroll(scroll)
					foldLoop := myui.OnFrame(func(f myui.Frame) bool {
						if !list.Valid() || len(foldTracks) == 0 {
							foldTracks = nil
							return false
						}
						kept := foldTracks[:0]
						for _, tr := range foldTracks {
							tr.elapsed += f.Delta
							if tr.dur <= 0 || tr.elapsed >= tr.dur {
								foldBase += tr.amount
								continue
							}
							kept = append(kept, tr)
						}
						foldTracks = kept
						cur := foldCurrent()
						foldTailH.Set(cur)
						if len(foldTracks) == 0 {
							if cur <= 0.5 {
								foldBase = 0
								foldTailH.Set(0)
								a.foldTailActive.Set(false)
							}
							return false
						}
						return true
					})
					foldLoop.Stop()
					adjustFoldTail := func(delta float32, anim myui.Animation) {
						if !list.Valid() {
							return
						}
						if delta <= 0 {
							// Expanding (or reversing a mid-flight collapse): freeze any
							// in-flight tail growth right where it is so the scroll watcher
							// trims the cushion in exact lockstep with the actual measured
							// growth of the expanding rows, never 1 frame ahead of them.
							if len(foldTracks) > 0 {
								foldBase = foldCurrent()
								foldTracks = nil
								foldLoop.Stop()
								foldTailH.Set(foldBase)
							}
							return
						}
						pos := myui.Untrack(func() [2]float32 {
							return [2]float32{scroll.Y(), scroll.MaxY()}
						})
						y, maxY := pos[0], pos[1]
						riseH := myui.Untrack(currentRiseRunwayH)
						// Keep disclosures collapsing upward even when scrolled near the bottom:
						// adding matching tail slack prevents List's bottom-clamp from pulling
						// the clicked header downward.
						if y <= 0.5 {
							return
						}
						remainingBelow := max(maxY-y, 0)
						add := max(delta-remainingBelow, 0)
						if add <= 0.5 {
							return
						}
						if len(foldTracks) == 0 && riseH > foldBase {
							foldBase = riseH
						}
						a.foldTailActive.Set(true)
						reduceMotion := paneCtx != nil && myui.Untrack(func() bool { return paneCtx.Preferences().ReduceMotion })
						if anim.Duration <= 0 || reduceMotion {
							foldBase += add
							foldTailH.Set(foldCurrent())
							return
						}
						foldTracks = append(foldTracks, foldTrack{amount: add, dur: anim.Duration, ease: anim.Ease})
						foldTailH.Set(foldCurrent())
						foldLoop.Start()
					}
					clearFoldTail := func() {
						foldBase = 0
						foldTracks = nil
						foldLoop.Stop()
						foldTailH.Set(0)
						a.foldTailActive.Set(false)
					}
					var holdRemaining time.Duration
					holdLoop := myui.OnFrame(func(f myui.Frame) bool {
						if !list.Valid() || holdRemaining <= 0 {
							holdRemaining = 0
							return false
						}
						list.HoldPlace()
						holdRemaining -= f.Delta
						return holdRemaining > 0
					})
					holdLoop.Stop()
					paneOwner := new(struct{})
					a.foldTailOwner = paneOwner
					a.holdPlaceFor = func(d time.Duration) {
						if !list.Valid() {
							return
						}
						list.HoldPlace()
						if d > 0 {
							if d > holdRemaining {
								holdRemaining = d
							}
							holdLoop.Start()
						}
					}
					a.stopHoldPlace = func() {
						holdRemaining = 0
						holdLoop.Stop()
					}
					consumeFoldTail := func(growth float32) {
						if growth <= 0.5 || len(foldTracks) > 0 || foldBase <= 0.5 {
							return
						}
						next := max(foldBase-growth, 0)
						if next < 0.5 {
							next = 0
						}
						foldBase = next
						foldTailH.Set(next)
						if next == 0 {
							a.foldTailActive.Set(false)
						}
					}
					a.foldTailAdjust = adjustFoldTail
					a.foldTailConsume = consumeFoldTail
					a.foldTailClear = clearFoldTail
					myui.Watch(func() [3]float32 {
						return [3]float32{scroll.Y(), scroll.MaxY(), currentRiseRunwayH()}
					}, func(cur, _ [3]float32) {
						if len(foldTracks) > 0 {
							return
						}
						tail := foldBase
						if tail <= 0.5 {
							return
						}
						y, maxY, riseH := cur[0], cur[1], cur[2]
						if riseH >= tail-0.5 {
							foldBase = 0
							foldTailH.Set(0)
							a.foldTailActive.Set(false)
							return
						}
						if remaining := maxY - y; remaining > 0.5 {
							consumeFoldTail(remaining)
						}
					})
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
						if a.foldTailOwner == paneOwner {
							a.foldTailOwner = nil
							a.foldTailAdjust = nil
							a.foldTailConsume = nil
							a.foldTailClear = nil
							a.holdPlaceFor = nil
							a.stopHoldPlace = nil
							a.foldTailActive.Set(false)
						}
					})
					applyScrollbarInsets := func(baseH, paneH, under float32) {
						bottom := baseH + 4 + under
						if paneH > 0 {
							if maxInset := max(paneH+under-80, 18); bottom > maxInset {
								bottom = maxInset
							}
						}
						list.ScrollbarInsets(s.Pad(18, 0, bottom, 0))
					}
					applyScrollbarInsets(defaultBase, 0, 0)
					myui.Watch(func() [3]float32 {
						return [3]float32{metrics.baseHeight.Get(), metrics.paneHeight.Get(), underInset()}
					}, func(v, _ [3]float32) {
						applyScrollbarInsets(v[0], v[1], v[2])
					})
					a.listEl = list
					metrics.forwardScroll = func(ev myui.ScrollEvent) bool {
						if ev.DY == 0 {
							return false
						}
						return list.ScrollBy(ev.DY)
					}
					metrics.scrollToEnd = func() {
						a.unseenSinceScroll.Set(0)
						a.clearFoldTail()
						list.ScrollToEnd()
					}
					jumpWatchReady := false
					myui.Watch(func() [3]bool {
						return [3]bool{list.AtEnd(), a.riseGliding.Get(), a.foldTailActive.Get()}
					}, func(v, _ [3]bool) {
						atEnd, gliding, tailActive := v[0], v[1], v[2]
						if !jumpWatchReady {
							jumpWatchReady = true
							// Before the first layout pass, FollowEnd() lists report AtEnd() == false
							// as the zero value. Keep jumpVisible false until layout settles so the
							// jump pill never flashes on initial mount or mobile route push.
							if !atEnd {
								return
							}
						}
						metrics.jumpVisible.Set(!atEnd && !gliding && !tailActive)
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
					a.findBarView(mode)
					a.quoteSelectionPopover()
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
		// Zeron-style tail runway below a newly sent prompt, also hosting temporary
		// fold-collapse tail slack so disclosures near the bottom collapse upward
		// consistently without triggering List's bottom-clamp.
		myui.Box().IgnoreInput(true).Style(
			s.Width(s.Fill),
			s.Height(func() float32 {
				if metrics == nil {
					return 0
				}
				var riseH, tailH float32
				if metrics.riseRunwayH != nil {
					riseH = metrics.riseRunwayH()
				}
				if metrics.foldTail != nil {
					tailH = metrics.foldTail.Get()
				}
				return max(riseH, tailH)
			}),
		)
		return
	}
	rowEl := myui.Column().Style(s.Width(s.Fill), s.Align(s.Center))
	if g := r.group; g != nil && r != g.header {
		// Fold only the activity itself, excluding progress and reserved space.
		r.listRowEl = rowEl
		myui.OnCleanup(func() { r.listRowEl = myui.Element{} })
		attrs := []s.Attr{
			s.When(func() bool {
				return g.folding.Get() && !g.open(a.activeSess.Get(), a.shellApp().appPrefs.Get().AutoCollapseSteps)
			}, s.Collapse(true), s.Opacity(0)),
			myui.Animate(&myui.Transition{Opacity: true, Animation: activityFoldAnim}),
		}
		if g.animateEnter {
			attrs = append(attrs, s.Enter(s.Collapse(true), s.Opacity(0)))
		}
		rowEl.Style(attrs...)
	}
	if r != a.loadEarlierRow {
		ctx := myui.Current()
		rsz := rowEl.Size()
		myui.Watch(rsz.Get, func(sz, _ myui.Size) {
			if sz.Height <= 0 {
				return
			}
			if math.Abs(float64(sz.Height-r.measuredH)) > 0.005 {
				prevH := r.measuredH
				r.measuredH = sz.Height
				if a.isRowInRisenTurn(r) {
					a.syncRisenContentHeight()
				}
				if dh := sz.Height - prevH; dh > 0.5 && a.foldTailConsume != nil && a.foldTailActive.Peek() &&
					(r.kind == client.ItemAssistantMessage || r == a.pendingThinkRow) &&
					a.listEl != nil && myui.Untrack(a.listEl.AtEnd) {
					a.foldTailConsume(dh)
				}
			}
			if a.riseGlidePending == r.id {
				a.finishPendingRiseGlide(r.id, ctx)
			}
		})
	}
	rowEl.Children(func() {
		myui.Column().Style(s.Width(s.Fill), s.MaxWidth(a.conversationMaxWidth)).Children(func() {
			if r == a.loadEarlierRow {
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Width(s.Fill), s.Justify(s.Center),
					s.Padding(4, 0, 14, 0),
				).Children(func() {
					btn := myui.ButtonBase().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5),
						s.Height(28), s.Padding(0, 12), s.Radius(14),
						s.Background(colSecondaryBtnBg), s.BorderWidth(1), s.BorderColor(colSecondaryBtnBorder),
						s.Shadow(colSecondaryBtnShadow), s.Cursor(s.CursorPointer), colorMotion(),
						s.Hover(s.Background(colSecondaryBtnHover)),
						s.Pressed(s.Background(colSecondaryBtnPressed)),
					).Label(func() string { return a.str().LoadEarlier }).Disabled(a.loadingEarlier.Get).OnClick(a.loadEarlierItems)
					btn.Children(func() {
						myui.Show(a.loadingEarlier.Get, func() {
							myui.Spinner().Style(s.Width(12), s.Height(12))
						}, func() {
							glyph(icChevUp, 12, colTextTertiary)
						})
						myui.Text(func() string {
							if a.loadingEarlier.Get() {
								return [2]string{"正在加载…", "Loading…"}[a.lang.Get()]
							}
							return a.str().LoadEarlier
						}).Style(
							s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary),
						)
					})
				})
				return
			}
			if r == a.pendingThinkRow {
				a.renderTurnProgress(mode)
				return
			}
			if r.delGroup != nil && r == r.delGroup.header {
				a.renderDelegationGroup(r.delGroup, mode)
				return
			}
			if r.group != nil && r == r.group.header {
				a.renderActivityHeader(r.group)
				return
			}
			if r.isActivity() {
				inner := myui.Column().Style(s.Width(s.Fill), s.Position(s.Relative), s.Padding(1, 0, 1, 24))
				if r.group == nil || !r.group.animateEnter {
					inner.Style(s.Enter(s.Opacity(0), s.Y(-6)), myui.Animate(&myui.Transition{Animation: myui.Animation{Duration: 360 * time.Millisecond, Ease: myui.CubicBezier(.19, 1, .22, 1)}}))
				}
				inner.Children(func() {
					myui.Box().Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Bottom(0), s.Width(21)).Draw(func(p *myui.Painter, rc myui.Rect) {
						var line myui.Path
						x := rc.X + 8
						line.MoveTo(x, rc.Y).LineTo(x, rc.Y+rc.H)
						if r.kind == client.ItemToolCall || r.kind == client.ItemApproval {
							y := rc.Y + 15
							line.MoveTo(x, y-6).QuadTo(x, y, x+6, y).LineTo(x+12, y)
						}
						p.StrokePath(&line, 1, colHairlineFirm)
					})
					switch r.kind {
					case client.ItemThinking:
						a.renderThought(r)
					case client.ItemApproval:
						a.renderApprovalActivity(r)
					default:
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
					myui.Dynamic(func() {
						sess := a.activeSess.Get()
						if !worktreeSetupBlockingTurn(sess) || (sess.ActiveTurnID != "" && r.turnID != "" && r.turnID != sess.ActiveTurnID) {
							return
						}
						lang := a.lang.Get()
						capText := wtSetupWaitBubbleCap[lang]
						if worktreeSetupFailed(sess) {
							capText = wtSetupUnsentBubbleCap[lang]
						}
						myui.Row().Style(
							s.Direction(s.Horizontal), s.Width(s.Fill), s.Justify(s.End),
							s.Padding(4, 2, 0, 0),
						).Children(func() {
							myui.Text(capText).Style(s.FontSize(11.5), s.TextColor(colTextTertiary), s.NoWrap(true))
						})
					})
					a.renderMessageActionStrip(wrap, r, true, hovered, nil, mode)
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
					myui.DynamicOn(a.shellApp().mdRevision.Get, func(_ int) {
						var revealed myui.Reader[bool]
						mdCol := myui.Column().Style(
							s.Width(s.Fill), s.Padding(6, 0, 0, 0),
							s.When(func() bool { return !a.showAssistantTurnFooter(r) }, s.Padding(6, 0, 4, 0)),
						)
						mdCol.Children(func() {
							md := markdown.Stream(r.text, r.done, a.chatMarkdownOpts())
							a.attachFindHighlight(md.Element, r.id)
							a.attachQuoteHighlight(md.Element, r.id)
							a.attachQuoteSelection(mdCol, md.Element, r.id)
							revealed = md.Revealed()
						})
						myui.Show(func() bool { return a.showAssistantTurnFooter(r) }, func() {
							a.renderMessageActionStrip(wrap, r, false, hovered, revealed, mode)
						})
					})
					a.renderTurnEdits(r)
				})

			case client.ItemQuestion:
				a.questionRecord(r)
			case client.ItemApproval:
				a.renderApprovalRecord(r)
			case client.ItemCompaction:
				a.renderCompactionRow(r, mode)
			case client.ItemGitEvent:
				a.renderGitEventRow(r, mode)

			case client.ItemStatusNotice:
				if r.notice != nil {
					notice := r.notice.Peek()
					if from, to, ok := r.providerSwitch(); ok {
						a.renderProviderSwitch(from, to)
						return
					}
					if notice.IsError && protocol.IsAuthFailureError(notice.Detail) {
						a.renderAuthFailureNotice(r, notice, mode)
						return
					}
					textCol := colTextTertiary
					if notice.IsError {
						textCol = s.Palette.Danger
					}
					noticeTiming := myui.NewMemo(func() string {
						timing, ok := a.turnTimingForRow(r)
						if !ok {
							return ""
						}
						return formatTurnTiming(timing, time.Now(), a.lang.Get())
					})
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Width(s.Fill), s.MinWidth(0),
						s.Align(s.Center), s.Gap(6), s.Padding(2, 0), s.Wrap(mode != layoutDesktop),
					).Children(func() {
						myui.Text(notice.Title).Style(
							s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(textCol),
							s.MaxLines(1), s.NoShrink(true),
						)
						if notice.Detail != "" {
							myui.Text("· "+notice.Detail).Style(
								s.FontSize(12), s.TextColor(colTextTertiary),
								s.MaxLines(1), s.MinWidth(0), s.Shrink(2),
							)
						}
						myui.Show(func() bool { return noticeTiming.Get() != "" }, func() {
							myui.Text("·").Style(
								s.FontSize(11.5), s.TextColor(colTranscriptMeta), s.NoShrink(true),
							)
							myui.Text(noticeTiming.Get).Style(
								s.FontSize(11.5), s.FontWeight(s.Regular), s.TextColor(colTranscriptMeta),
								s.MaxLines(1), s.MinWidth(0), s.Shrink(1),
							)
						})
						a.renderTurnUsageFooterEntry(r, nil, func() bool { return true }, mode != layoutDesktop || runtime.GOOS == "ios" || runtime.GOOS == "android")
					})
				}
			}
		})
	})
}

type providerSwitchSide struct {
	provider client.Provider
	model    string
}

// Engine snapshots and live events carry the same switch notice.
func (r *transcriptRow) providerSwitch() (providerSwitchSide, providerSwitchSide, bool) {
	if r.kind != client.ItemStatusNotice || r.notice == nil {
		return providerSwitchSide{}, providerSwitchSide{}, false
	}
	n := r.notice.Peek()
	if n.IsError || n.ChildSessionID != "" {
		return providerSwitchSide{}, providerSwitchSide{}, false
	}
	if n.FromProvider != "" && n.ToProvider != "" && n.FromProvider != n.ToProvider {
		return providerSwitchSide{provider: n.FromProvider, model: n.FromModel},
			providerSwitchSide{provider: n.ToProvider, model: n.ToModel},
			true
	}
	return providerSwitchSide{}, providerSwitchSide{}, false
}

func (a *App) switchSideLabel(side providerSwitchSide) string {
	if side.model != "" {
		mi := a.modelInfoFor(a.chatTargetHost(), side.provider, side.model)
		if mi.DisplayName != "" {
			return mi.DisplayName
		}
		return side.model
	}
	return providerDisplayName(side.provider)
}

func (a *App) renderProviderSwitch(from, to providerSwitchSide) {
	side := func(part providerSwitchSide) {
		myui.Row().Style(s.Align(s.Center), s.Gap(5), s.MinWidth(0)).Children(func() {
			switch part.provider {
			case client.ProviderPi, client.ProviderCodex, client.ProviderClaude:
				agentMark(part.provider, 14)
			}
			myui.Text(func() string { return a.switchSideLabel(part) }).Style(
				s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.MinWidth(0), s.MaxLines(1),
			)
		})
	}
	// The following bubble supplies 10 points of inset. Leave six below the caption.
	myui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Align(s.Center), s.Gap(6), s.Padding(12, 0, 0, 0), s.Y(4)).Children(func() {
		side(from)
		glyph(icNext, 12, colTextSecondary).Style(s.Opacity(.7))
		side(to)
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

func (a *App) renderTurnProgress(mode layoutMode) {
	myui.DynamicOn(func() bool { return a.activeTurnPhase().kind == phaseWaitingModel }, func(waitingModel bool) {
		if waitingModel {
			a.renderModelWaitProgress(mode)
			return
		}
		now := secondClock()
		elapsed := func() int {
			start := a.turnObservedAt.Get()
			if start.IsZero() {
				return 0
			}
			return max(0, int(now.Get().Sub(start).Seconds()))
		}
		phaseLabel := func() string {
			p := a.activeTurnPhase()
			if text := phaseText(p.kind, p.count, a.lang.Get()); text != "" {
				return text
			}
			return phaseText(phaseThinking, 0, a.lang.Get())
		}
		myui.Row().Style(s.Width(s.Fill), s.Height(26), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.MinWidth(0)).Children(func() {
			myui.DynamicOn(func() bool { return a.activeTurnPhase().kind == phaseWaitingApproval }, func(waitingApproval bool) {
				if waitingApproval {
					glyph(icStatusApproval, 15, s.Palette.Warning)
					return
				}
				thinkingSpinner()
			})
			myui.DynamicOn(phaseLabel, func(label string) {
				myui.Text(label).Style(
					s.FontSize(13), s.TextColor(colTextSecondary),
					s.MaxLines(1), s.MinWidth(0), s.Shrink(1),
					s.Enter(s.Y(3), s.Opacity(0)),
					myui.Animate(&myui.Transition{Animation: myui.Animation{Duration: 220 * time.Millisecond, Ease: myui.CubicBezier(.22, 1, .36, 1)}}),
				)
			})
			myui.Text(func() string { return workingElapsed(elapsed(), a.lang.Get()) }).Style(
				s.FontSize(13), s.TextColor(colTextTertiary), s.NoShrink(true), s.MaxLines(1),
			)
		})
	})
}

var (
	foldMotionAnim = myui.Animation{Duration: 260 * time.Millisecond, Ease: myui.CubicBezier(.165, .84, .44, 1)}
	foldMotion     = myui.Animate(&myui.Transition{Height: true, Animation: foldMotionAnim})
)

func foldChevron(open func() bool, size float32, color s.Color) {
	glyph(icChevRight, size, color).Style(s.When(open, s.Rotate(90)), chatMotion)
}

func foldChevronDown(open func() bool, size float32, color s.Color) {
	glyph(icChevDown, size, color).Style(s.When(open, s.Rotate(180)), chatMotion)
}

func (a *App) renderThought(r *transcriptRow) {
	body := myui.Text(r.text).Selectable().Style(s.Width(s.Fill), s.Padding(4, 0, 4, 22), s.FontSize(a.messageFontSize), s.TextColor(colTextSecondary))
	a.foldMessage(body, r.expanded, 4, 22, 0)
}

func (a *App) foldMessage(body myui.Element, open *myui.Signal[bool], lines int, indent, bottom float32) {
	body.Style(s.When(func() bool { return !open.Get() }, s.MaxLines(lines)), foldMotion)
	var collapsedH, expandedH float32
	bsz := body.Size()
	myui.Watch(bsz.Get, func(sz, _ myui.Size) {
		if sz.Height <= 0 {
			return
		}
		if open.Peek() {
			expandedH = sz.Height
		} else {
			collapsedH = sz.Height
		}
	})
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
		const foldPadX float32 = 7
		myui.ButtonBase().Expanded(open.Get).Label(label).Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.AlignSelf(s.Start),
			s.Height(22), s.Padding(0, foldPadX),
			s.Margin(2, 0, bottom, max(indent-foldPadX, 0)),
			s.Radius(rheaRadiusKeycap), s.Cursor(s.CursorPointer), s.Hover(s.Background(colRowHover)),
			s.Pressed(s.Background(colBarPressed)),
		).OnClick(func() {
			a.toggleTranscriptFold(open, foldMotionAnim, foldMotionAnim, func() float32 {
				return expandedH - collapsedH
			})
		}).Children(func() {
			myui.Text(label).Style(s.FontSize(12), s.TextColor(colTextSecondary))
		})
	})
}

func (a *App) holdTranscriptPlaceFor(d time.Duration) {
	if a.holdPlaceFor != nil {
		a.holdPlaceFor(d)
		return
	}
	if a.listEl != nil {
		a.listEl.HoldPlace()
	}
}

type foldTrack struct {
	amount  float32
	elapsed time.Duration
	dur     time.Duration
	ease    myui.Easing
}

func (tr foldTrack) value() float32 {
	if tr.dur <= 0 || tr.elapsed >= tr.dur {
		return tr.amount
	}
	t := float32(tr.elapsed) / float32(tr.dur)
	if tr.ease != nil {
		t = tr.ease(t)
	}
	return tr.amount * t
}

const activityFoldTime = 200 * time.Millisecond

var (
	activityFoldAnim       = myui.Animation{Duration: activityFoldTime, Ease: myui.CubicBezier(.165, .84, .44, 1)}
	toolRevealExpandAnim   = myui.Animation{Duration: 260 * time.Millisecond, Ease: myui.CubicBezier(1.0/3, 1, 2.0/3, 1)}
	toolRevealCollapseAnim = myui.Animation{Duration: 240 * time.Millisecond, Ease: myui.CubicBezier(1.0/3, 1, 2.0/3, 1)}
)

// toggleTranscriptFold flips open while holding the transcript scroll anchor
// and absorbing the collapsed height delta over the matching animation duration.
func (a *App) toggleTranscriptFold(open *myui.Signal[bool], expandAnim, collapseAnim myui.Animation, collapseDelta func() float32) {
	wasOpen := open.Peek()
	anim := expandAnim
	if wasOpen {
		anim = collapseAnim
	}
	a.holdTranscriptPlaceFor(anim.Duration)
	if wasOpen {
		if delta := collapseDelta(); delta > 0.5 {
			a.absorbFoldDelta(delta, anim)
		}
	} else {
		a.absorbFoldDelta(0, anim)
	}
	open.Set(!wasOpen)
}

// revealToggle returns an OnClick handler for cards expanded with animatedReveal,
// keeping scroll-anchor timing synced with toolRevealExpandAnim/toolRevealCollapseAnim.
func (a *App) revealToggle(open *myui.Signal[bool], detailH *float32) func() {
	return func() {
		a.toggleTranscriptFold(open, toolRevealExpandAnim, toolRevealCollapseAnim, func() float32 {
			return *detailH
		})
	}
}

// trackElementHeight records the latest positive laid-out height of el into dst
// so revealToggle can absorb the exact collapse delta when hiding the panel.
func trackElementHeight(el myui.Element, dst *float32) {
	sz := el.Size()
	myui.Watch(sz.Get, func(cur, _ myui.Size) {
		if cur.Height > 0 {
			*dst = cur.Height
		}
	})
}

// Keep the virtual rows mounted just until their exit animation finishes.
// Reopening cancels the pending removal, including on a rapid double click.
func (g *activityGroup) startFold(ctx *myui.Context) {
	g.cancelEnter()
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

func (g *activityGroup) startEnter(ctx *myui.Context) {
	g.cancelEnter()
	if ctx == nil {
		return
	}
	g.animateEnter = true
	g.stopEnter = ctx.After(activityFoldTime, func() {
		g.stopEnter = nil
		g.animateEnter = false
	})
}

func (g *activityGroup) cancelEnter() {
	if g.stopEnter != nil {
		g.stopEnter()
		g.stopEnter = nil
	}
	g.animateEnter = false
}

func (a *App) visibleGroupHeight(group *activityGroup) float32 {
	if a.listEl == nil || !a.listEl.Valid() {
		return 0
	}
	first, _ := a.listEl.Visible()
	display := myui.Untrack(a.displayRows)
	var liveH float32
	for i, r := range display {
		if i < first || r.group != group || r == group.header {
			continue
		}
		if r.listRowEl.Valid() {
			if bh := r.listRowEl.Bounds().H; bh > 0 {
				liveH += bh
				continue
			}
		}
		liveH += r.measuredH
	}
	return liveH
}

func (a *App) collapseActivityGroup(group *activityGroup, ctx *myui.Context, userInitiated bool) {
	if liveH := a.visibleGroupHeight(group); liveH > 0 {
		a.absorbFoldDelta(liveH, activityFoldAnim)
	}
	group.startFold(ctx)
	if userInitiated {
		group.choice.Set(activityCollapsed)
	}
}

func (a *App) expandActivityGroup(group *activityGroup, ctx *myui.Context) {
	if !group.folding.Peek() {
		group.startEnter(ctx)
	}
	a.absorbFoldDelta(0, activityFoldAnim)
	group.cancelFold()
	group.choice.Set(activityExpanded)
}

func (a *App) renderActivityHeader(group *activityGroup) {
	summary := myui.NewMemo(func() string {
		return activitySummary(group.members.Get(), a.shellApp().currentPanelTarget(), a.lang.Get())
	})
	hovered := myui.NewSignal(false)
	myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Width(s.Fill), s.MinWidth(0), s.Height(26), s.Gap(7), s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Expanded(func() bool {
		return group.open(a.activeSess.Get(), a.shellApp().appPrefs.Get().AutoCollapseSteps)
	}).Label(summary.Get).OnHover(hovered.Set).OnClick(func() {
		a.holdTranscriptPlaceFor(activityFoldTime)
		if group.open(a.activeSess.Peek(), a.shellApp().appPrefs.Peek().AutoCollapseSteps) {
			a.collapseActivityGroup(group, myui.Current(), true)
		} else {
			a.expandActivityGroup(group, myui.Current())
		}
	}).Children(func() {
		myui.Show(func() bool {
			sess := a.activeSess.Get()
			return sess.State == client.SessionRunning && group.header.belongsToActiveTurn(sess)
		}, thinkingSpinner, func() {
			foldChevron(func() bool { return group.open(a.activeSess.Get(), a.shellApp().appPrefs.Get().AutoCollapseSteps) }, 12.5, colTranscriptMeta)
		})
		myui.Text(summary.Get).Style(
			s.FontSize(12.5), s.FontWeight(s.Regular),
			s.TextColor(colTranscriptMeta),
			s.When(hovered.Get, s.TextColor(colTextSecondary)),
			s.MaxLines(1), s.MinWidth(0), s.Shrink(1),
		)
	})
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
			p.StrokePath(&path, float32(unit*2), spinnerStroke(p.Theme(), stretch))
		}
	})
}

// spinnerStroke is the ink of one arc of the working indicator, stretched by
// stretch: the stretched arc brightens on the charcoal and deepens on the paper.
// Both colors resolve to plain ones before they mix, as a mix of two colors of
// LightDark makes another pair, and the pulse spends the 224 pairs a program
// tells apart within its first round: past them LightDark shows the light side,
// and the stretched arc dims in the dark appearance instead.
func spinnerStroke(theme *myui.Theme, stretch float64) s.Color {
	return theme.Resolve(colSpinner).Mix(theme.Resolve(colSpinnerPulse), float32(.6*stretch))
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
	case "shoal_github_read":
		return [2]string{"读取 GitHub", "Read GitHub"}[lang]
	case "shoal_github_unlink":
		return [2]string{"解除 GitHub 关联", "Unlink GitHub"}[lang]
	case "shoal_github_link":
		return [2]string{"关联 GitHub", "Link GitHub"}[lang]
	case "shoal_sessions_read":
		return [2]string{"读取会话", "Read session"}[lang]
	case "shoal_plan_update", "TodoWrite", "todo_write", "update_todos":
		return [2]string{"更新任务清单", "Update tasks"}[lang]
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

const commandOutputTailLines = 12

func toolEffectiveStatus(tc client.ToolCall) client.ToolStatus {
	if tc.Status == client.ToolFailed {
		return client.ToolFailed
	}
	if tc.Status == client.ToolDone && tc.ExitCode != nil && *tc.ExitCode != 0 {
		return client.ToolFailed
	}
	return tc.Status
}

func splitCommandOutput(output string) []string {
	if strings.TrimSpace(output) == "" {
		return nil
	}
	trimmed := strings.ReplaceAll(output, "\r\n", "\n")
	trimmed = strings.TrimSuffix(trimmed, "\n")
	return strings.Split(trimmed, "\n")
}

func visibleCommandOutput(lines []string, running, expanded bool) (string, int) {
	if len(lines) == 0 {
		return "", 0
	}
	if !running && !expanded && len(lines) > commandOutputTailLines {
		hidden := len(lines) - commandOutputTailLines
		return strings.Join(lines[hidden:], "\n"), hidden
	}
	return strings.Join(lines, "\n"), 0
}

func toolHasDetails(tc client.ToolCall) bool {
	return strings.TrimSpace(tc.Output) != "" ||
		strings.TrimSpace(tc.FilePath) != "" ||
		(tc.Command != "" && tc.Status != client.ToolRunning)
}

// renderToolActivity renders a collapsible tool row that expands into a unified Rhea card.
// All tool fields reactively update as real Agents stream output.
func (a *App) renderToolActivity(r *transcriptRow) {
	command := func() string { return r.tool.Get().Command }
	myui.Column().Style(s.Width(s.Fill), s.BorderWidth(1), s.BorderColor(s.RGBA(0, 0, 0, 0)), s.Radius(rheaRadiusField), s.Overflow(s.Clip), chatMotion,
		s.When(func() bool { return r.expanded.Get() && toolHasDetails(r.tool.Get()) },
			s.Background(colCanvasSubtle), s.BorderColor(colHairline)),
	).Children(func() {
		myui.DynamicOn(func() bool {
			return toolHasDetails(r.tool.Get())
		}, func(hasDetails bool) {
			var detailH float32
			var row myui.Element
			if hasDetails {
				co := myui.CollapsibleBase(r.expanded)
				row = co.Trigger.OnClick(a.revealToggle(r.expanded, &detailH)).Style(s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer))
			} else {
				row = myui.Row()
			}
			row.Label(func() string {
				tc := r.tool.Get()
				return fmt.Sprintf("%s %s", tc.Name, tc.Summary)
			}).
				Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7),
					s.Width(s.Fill), s.Height(26), s.Padding(0, 7), s.Radius(rheaRadiusControl), chatMotion,
					s.When(func() bool { return r.expanded.Get() && hasDetails },
						s.Background(colCanvasBg), s.Radius(0)),
				).Children(func() {
				myui.Dynamic(func() {
					tc := r.tool.Get()
					status := toolEffectiveStatus(tc)
					icCol := colTextTertiary
					if status == client.ToolFailed {
						icCol = s.Palette.Danger
					}
					sess := a.activeSess.Get()
					if status == client.ToolRunning && sess.State == client.SessionRunning && r.belongsToActiveTurn(sess) {
						thinkingSpinner()
					} else {
						glyph(toolGlyph(tc.Name), 16, icCol)
					}
				})
				myui.Text(func() string { tc := r.tool.Get(); return toolVerb(tc.Name, toolEffectiveStatus(tc), a.lang.Get()) }).Style(s.Dynamic(func() s.Attr {
					col := colTextSecondary
					if toolEffectiveStatus(r.tool.Get()) == client.ToolFailed {
						col = s.Palette.Danger
					}
					return s.Of(s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(col), s.NoShrink(true))
				}))
				myui.Show(func() bool { return command() != "" }, func() {
					myui.DynamicOn(r.expanded.Get, func(open bool) {
						paint := func() { myui.Spans(func() []myui.Span { return commandSpans(command()) }) }
						if open {
							myui.Row().Scrollbars(false).Style(s.Overflow(s.ScrollX), s.Grow(1), s.MinWidth(0), s.Height(24), s.Align(s.Center)).Children(func() {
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
						if tc.FilePath != "" && (tc.Undone || tc.FilePath == tc.Summary) {
							return toolFileName(tc.FilePath)
						}
						return tc.Summary
					}).Style(s.Font("monospace"), s.FontSize(12.5), s.TextColor(colTextSecondary), s.MaxLines(1), s.MinWidth(0))
				})
				myui.Show(func() bool { return !r.tool.Get().Undone && r.tool.Get().AddedLines != nil }, func() {
					myui.Text(func() string {
						n := r.tool.Get().AddedLines
						if n == nil {
							return ""
						}
						return fmt.Sprintf("+%d", *n)
					}).Style(s.Font("monospace"), s.TextColor(s.Palette.Success), s.FontSize(12), s.NoShrink(true), s.NoWrap(true))
				})
				myui.Box().Style(s.Grow(1), s.When(func() bool { return r.expanded.Get() && command() != "" }, s.Grow(0)))
				myui.Show(func() bool { return r.tool.Get().Undone }, func() { undoBadge(a) })
				myui.Show(func() bool { return a.canRunCommand(r) }, func() {
					// The predicate tracks the panel; the body is built untracked.
					p := myui.Untrack(a.commandPanel)
					iconBtn(icPlay, func() string { return a.str().RunInTerminal }, func() { p.runInTerminal(r.tool.Peek().Command) }).
						Tooltip(func() string { return a.str().RunInTerminalTip })
				})
				myui.Show(func() bool { return r.expanded.Get() && command() != "" }, func() {
					copyIconBtn(
						func() string { return a.str().CopyCommand },
						func() string { return a.str().Copied },
						func() string { return r.tool.Peek().Command },
					)
				})
				myui.Text(func() string {
					tc := r.tool.Get()
					status := toolEffectiveStatus(tc)
					if status == client.ToolRunning {
						return a.str().ToolRunning
					}
					if status == client.ToolFailed {
						return a.str().ToolFailed
					}
					return tc.Duration
				}).Style(s.Dynamic(func() s.Attr {
					col := colTranscriptMeta
					if toolEffectiveStatus(r.tool.Get()) == client.ToolFailed {
						col = s.Palette.Danger
					}
					return s.Of(s.FontSize(11.5), s.TextColor(col), s.NoShrink(true))
				}))
				if hasDetails {
					foldChevron(r.expanded.Get, 12, colTranscriptMeta)
				}

			})

			if !hasDetails {
				return
			}
			animatedReveal(r.expanded.Get, true, func() {
				panel := myui.Column()
				trackElementHeight(panel, &detailH)
				panel.Children(func() {
					panel.Style(
						s.Width(s.Fill), s.Margin(0), s.Padding(0), s.Gap(0),
						s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
					)
					myui.Dynamic(func() {
						tc := r.tool.Get()
						lang := a.lang.Get()
						outputExpanded := r.outputExpanded != nil && r.outputExpanded.Get()
						isCommand := tc.Command != ""
						hasLines := len(splitCommandOutput(tc.Output)) > 0
						hasOutput := hasLines || (isCommand && tc.Status != client.ToolRunning)
						if strings.TrimSpace(tc.FilePath) != "" {
							displayPath, openable := a.workspaceFileLink(tc.FilePath)
							a.renderToolFilePath(tc.FilePath, displayPath, openable, hasOutput)
						}
						if isCommand || hasLines {
							a.renderToolOutput(r, tc, lang, outputExpanded, isCommand)
						}
					})
				})
			}, nil)
		})
	})
}

func (a *App) workspaceFileLink(raw string) (string, bool) {
	shell := a.shellApp()
	if _, ok := shell.client.(repositoryClient); !ok {
		return raw, false
	}
	target := shell.currentPanelTarget()
	if !target.hasCheckout() {
		return raw, false
	}
	rel := workspaceLinkTarget(raw, target.dir).rel
	if rel == "" {
		return raw, false
	}
	return rel, true
}

func (a *App) renderToolFilePath(raw, displayPath string, openable, hasOutput bool) {
	if !openable {
		row := myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center),
			s.Width(s.Fill), s.Padding(6, 12),
		)
		if hasOutput {
			row.Style(s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline))
		}
		row.Children(func() {
			myui.Text(raw).Selectable().Style(
				s.Font("monospace"), s.FontSize(12), s.TextColor(colTextSecondary),
				s.MinWidth(0), s.Grow(1),
			)
		})
		return
	}
	row := myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7),
		s.Width(s.Fill), s.MinHeight(pickerDimension(28, 44)), s.Padding(4, 12),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
	).Focusable().Role(myui.RoleButton).Label(displayPath).OnClick(func() {
		a.openWorkspaceFile(raw)
	})
	if hasOutput {
		row.Style(s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline))
	}
	row.Children(func() {
		glyph(icFile, 13, colTextTertiary)
		myui.Text(displayPath).Style(
			s.Font("monospace"), s.FontSize(12), s.TextColor(colTextSecondary),
			s.MaxLines(1), s.MinWidth(0), s.Grow(1),
		)
		glyph(icExternal, 12, colTextTertiary)
	})
}

func (a *App) renderToolOutput(r *transcriptRow, tc client.ToolCall, lang Lang, outputExpanded, isCommand bool) {
	cp := stringsFor(lang)
	lines := splitCommandOutput(tc.Output)
	completed := tc.Status != client.ToolRunning
	if len(lines) > 0 {
		displayText, hidden := visibleCommandOutput(lines, !completed, outputExpanded)
		if hidden > 0 {
			label := formatEarlierLines(hidden, lang)
			myui.ButtonBase().Label(label).Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5),
				s.Width(s.Fill), s.MinHeight(pickerDimension(28, 44)), s.Padding(4, 12),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
				s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
				s.Cursor(s.CursorPointer),
			).OnClick(func() {
				a.holdTranscriptPlaceFor(0)
				if r.outputExpanded != nil {
					r.outputExpanded.Set(true)
				}
			}).Children(func() {
				glyph(icChevUp, 12, colTextTertiary)
				myui.Text(label).Style(s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
			})
		}
		myui.Text(displayText).Selectable().Style(
			s.Font("monospace"), s.FontSize(12.5), s.TextColor(s.Palette.Text),
			s.Padding(10, 12),
		)
	} else if isCommand && completed {
		myui.Text(cp.NoOutput).Style(
			s.FontSize(12), s.TextColor(colTextTertiary), s.Padding(10, 12),
		)
	}
	showExitCode := isCommand && completed && tc.ExitCode != nil
	if len(lines) > 0 || showExitCode {
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Wrap(true), s.Gap(6),
			s.Width(s.Fill), s.Padding(4, 10), s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
		).Children(func() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Wrap(true), s.Gap(6)).Children(func() {
				if showExitCode {
					code := *tc.ExitCode
					exitCol := colTextTertiary
					if code != 0 {
						exitCol = s.Palette.Danger
					}
					myui.Text(formatExitCode(code, lang)).Style(
						s.FontSize(11.5), s.TextColor(exitCol), s.NoShrink(true),
					)
				}
				if showExitCode && len(lines) > 0 {
					myui.Text("·").Style(s.FontSize(11.5), s.TextColor(colTextTertiary), s.NoShrink(true))
				}
				if len(lines) > 0 {
					myui.Text(formatOutputLines(len(lines), lang)).Style(
						s.FontSize(11.5), s.TextColor(colTextTertiary), s.NoShrink(true),
					)
				}
			})
			if len(lines) > 0 {
				copied, copyOutput := newCopyFeedback(func() string { return a.strPeek().Copied })
				copyButton := myui.ButtonBase().Label(cp.CopyOutput).Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.Padding(2, 6), s.Radius(rheaRadiusKeycap),
					s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
					s.Cursor(s.CursorPointer),
				).OnClick(func() { copyOutput(tc.Output) })
				copyButton.Children(func() {
					myui.DynamicOn(copied.Get, func(isCopied bool) {
						if isCopied {
							glyph(icCheck, 12, colTextSecondary)
							myui.Text(cp.Copied).Style(s.FontSize(11.5), s.TextColor(colTextSecondary))
						} else {
							glyph(icCopy, 12, colTextTertiary)
							myui.Text(cp.Copy).Style(s.FontSize(11.5), s.TextColor(colTextSecondary))
						}
					})
				})
			}
		})
	}
}

// canRunCommand reports whether a command card's command can run in a terminal from where
// this transcript shows it: the command is finished, its card expanded, and the
// conversation's panel has a terminal. The 「运行」 that leads 「复制命令」 in the card's
// header then has the panel's terminal run it, as the user typed it and Enter: the Agent is
// not told, and the conversation keeps no record.
func (a *App) canRunCommand(r *transcriptRow) bool {
	tc := r.tool.Get()
	if !r.expanded.Get() || tc.Command == "" || tc.Status == client.ToolRunning {
		return false
	}
	p := a.commandPanel()
	return p != nil && p.canOpenTerminal()
}

type approvalDecisionMeta struct {
	badge     string
	result    string
	scope     string
	risk      string
	rowIcon   *myui.SVG
	badgeIcon *myui.SVG
	fg        s.Color
	bg        s.Color
	border    s.Color
}

func approvalRiskText(risk client.ApprovalRisk, cp copySet, lang Lang) string {
	tr := lang.approvalText
	switch risk {
	case client.RiskSafe:
		return cp.RiskSafe
	case client.RiskDestructive:
		return tr("破坏性", "Destructive")
	case client.RiskHigh:
		return cp.RiskHigh
	case client.RiskRisky, client.RiskMedium:
		return cp.RiskMedium
	default:
		return ""
	}
}

func approvalScopeText(dec client.ApprovalDecision, info client.Approval, lang Lang) string {
	tr := lang.approvalText
	switch {
	case info.Scope == protocol.ScopeSession:
		return tr("本会话始终允许", "Allow for session")
	case info.Scope != "":
		return info.Scope
	case dec == client.ApprovalApproved && info.Turn:
		return tr("本回合允许", "Allow for turn")
	case dec == client.ApprovalApproved:
		return tr("仅本次操作", "Once")
	default:
		return ""
	}
}

func approvalDecisionInfo(dec client.ApprovalDecision, info client.Approval, cp copySet, lang Lang) approvalDecisionMeta {
	tr := lang.approvalText
	m := approvalDecisionMeta{
		risk:      approvalRiskText(info.Risk, cp, lang),
		scope:     approvalScopeText(dec, info, lang),
		rowIcon:   icShield,
		badgeIcon: icShield,
		fg:        colTextSecondary,
		bg:        colSurfaceRaised,
		border:    colHairline,
	}
	switch dec {
	case client.ApprovalApproved:
		m.rowIcon = icShieldCheck
		m.badgeIcon = icCheck
		m.fg, m.bg, m.border = s.Palette.Success, colSuccessWash, s.Palette.Success.Alpha(0.22)
		m.result = cp.Approved
		switch {
		case info.Scope == protocol.ScopeSession:
			m.badge = tr("已允许 · 本会话始终允许", "Allowed · Session")
		case info.Scope != "":
			m.badge = cp.Approved + " · " + info.Scope
		case info.Turn:
			m.badge = tr("已允许 · 本回合允许", "Allowed · Turn")
		default:
			m.badge = tr("已允许一次", "Allowed once")
		}
	case client.ApprovalDenied:
		m.rowIcon = icShieldOff
		m.badgeIcon = icClose
		m.fg, m.bg, m.border = s.Palette.Danger, colDangerWash, colDangerBorder
		suffix := ""
		switch info.Delivery {
		case "sent":
			suffix = tr(" · 说明已发送", " · Note sent")
		case "pending":
			suffix = tr(" · 说明待发送", " · Note pending")
		case "failed":
			suffix = tr(" · 说明发送失败", " · Note failed")
		}
		m.badge = cp.Denied + suffix
		m.result = m.badge
	case client.ApprovalExpired:
		m.rowIcon = icAlert
		m.badgeIcon = icAlert
		m.fg, m.bg, m.border = s.Palette.Danger, colDangerWash, colDangerBorder
		switch info.EndReason {
		case "cancelled":
			m.badge = tr("已取消（回合已结束）", "Cancelled (turn ended)")
		case "unneeded":
			m.badge = tr("已不再需要", "No longer needed")
		default:
			m.badge = cp.Expired
		}
		m.result = m.badge
	default:
		m.badge = cp.AwaitingDecision
		m.result = cp.AwaitingDecision
		switch info.Risk {
		case client.RiskSafe:
			m.fg, m.bg, m.border = s.Palette.Success, colSuccessWash, s.Palette.Success.Alpha(0.22)
		case client.RiskHigh, client.RiskDestructive:
			m.rowIcon = icAlert
			m.badgeIcon = icAlert
			m.fg, m.bg, m.border = s.Palette.Danger, colDangerWash, colDangerBorder
		default:
			m.fg, m.bg, m.border = s.Palette.Warning, colWarnWash, s.Palette.Warning.Alpha(0.22)
		}
	}
	return m
}

func formatApprovalRawJSON(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var buf bytes.Buffer
	if json.Indent(&buf, []byte(trimmed), "", "  ") == nil {
		return buf.String()
	}
	return trimmed
}

func (a *App) renderApprovalRawJSONSection(rawOpen *myui.Signal[bool], details func() string) {
	myui.Show(func() bool { return strings.TrimSpace(details()) != "" }, func() {
		var jsonH float32
		toggleJSON := a.revealToggle(rawOpen, &jsonH)
		label := func() string {
			tr := a.lang.Get().approvalText
			if rawOpen.Get() {
				return tr("隐藏原始请求 JSON", "Hide raw request JSON")
			}
			return tr("查看原始请求 JSON", "View raw request JSON")
		}
		myui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
				s.MinHeight(pickerDimension(24, 40)), s.Padding(2, 6),
				s.Radius(rheaRadiusControl), s.Cursor(s.CursorPointer),
				s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
			).Focusable().Role(myui.RoleButton).Expanded(rawOpen.Get).Label(label).OnClick(toggleJSON).Children(func() {
				foldChevron(rawOpen.Get, 11, colTextTertiary)
				myui.Text(label).Style(s.FontSize(12), s.TextColor(colTextSecondary))
			})
			animatedReveal(rawOpen.Get, true, func() {
				box := myui.Column().Style(
					s.Width(s.Fill), s.Padding(8, 10),
					s.Background(colSurfaceSubtle), s.Radius(rheaRadiusControl),
					s.BorderWidth(1), s.BorderColor(colHairline),
				)
				trackElementHeight(box, &jsonH)
				box.Children(func() {
					myui.Text(func() string { return formatApprovalRawJSON(details()) }).Selectable().Style(
						s.Width(s.Fill), s.MinWidth(0),
						s.Font("monospace"), s.FontSize(11.5), s.TextColor(colTextSecondary),
					)
				})
			}, nil)
		})
	})
}

// renderApprovalActivity renders a resolved approval inside a turn's activity group:
// a compact single-line summary row that expands into structured action, outcome,
// denial note, and an independent on-demand raw request JSON disclosure.
func (a *App) renderApprovalActivity(r *transcriptRow) {
	if r == nil || r.approval == nil {
		return
	}
	ap := r.approval
	open := r.expanded
	if open == nil {
		open = myui.NewSignal(false)
	}
	rawOpen := r.rawJSONExpanded
	if rawOpen == nil {
		rawOpen = myui.NewSignal(false)
	}
	compact := compactPicker()
	approvalInfo := func() client.Approval {
		if r.approvalDetail != nil {
			return r.approvalDetail.Get()
		}
		return *ap
	}
	decision := func() client.ApprovalDecision {
		if r.decision != nil {
			return r.decision.Get()
		}
		return ap.Decision
	}
	actionPreview := strings.TrimSpace(ap.Command)
	if actionPreview == "" {
		actionPreview = strings.TrimSpace(ap.ToolName)
	}
	rowLabel := func() string {
		prefix := a.lang.Get().approvalText("已处理审批", "Resolved approval")
		if actionPreview != "" {
			return prefix + " " + actionPreview
		}
		return prefix
	}

	var detailH float32
	toggleOpen := a.revealToggle(open, &detailH)

	myui.Column().Style(
		s.Width(s.Fill), s.BorderWidth(1), s.BorderColor(s.RGBA(0, 0, 0, 0)),
		s.Radius(rheaRadiusField), s.Overflow(s.Clip), chatMotion,
		s.When(open.Get, s.Background(colCanvasSubtle), s.BorderColor(colHairline)),
	).Children(func() {
		co := myui.CollapsibleBase(open)
		co.Trigger.OnClick(toggleOpen).Label(rowLabel).Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7),
			s.Width(s.Fill), s.MinHeight(pickerDimension(26, 44)), s.Padding(3, 7),
			s.Radius(rheaRadiusControl), s.Cursor(s.CursorPointer), chatMotion,
			s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
			s.When(open.Get, s.Background(colCanvasBg), s.Radius(0)),
		).Children(func() {
			myui.Dynamic(func() {
				meta := approvalDecisionInfo(decision(), approvalInfo(), a.str(), a.lang.Get())
				glyph(meta.rowIcon, 15, meta.fg)
			})
			myui.Show(func() bool { return !compact() }, func() {
				myui.Text(func() string {
					return a.lang.Get().approvalText("已处理审批", "Approval")
				}).Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.NoShrink(true))
			})
			if actionPreview != "" {
				myui.Text(actionPreview).Style(
					s.Font("monospace"), s.FontSize(12.5), s.TextColor(s.Palette.Text),
					s.MaxLines(1), s.MinWidth(0), s.Shrink(1),
				)
			}
			myui.Dynamic(func() {
				meta := approvalDecisionInfo(decision(), approvalInfo(), a.str(), a.lang.Get())
				rheaPillBadge(meta.badge, nil, meta.fg, meta.bg, meta.border)
			})
			myui.Box().Style(s.Grow(1), s.MinWidth(0))
			foldChevron(open.Get, 12, colTextTertiary)
		})

		animatedReveal(open.Get, true, func() {
			panel := myui.Column().Style(
				s.Width(s.Fill), s.Padding(10, 12), s.Gap(8),
				s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
			)
			trackElementHeight(panel, &detailH)
			panel.Children(func() {
				cmdText := strings.TrimSpace(ap.Command)
				toolText := strings.TrimSpace(ap.ToolName)
				if cmdText != "" || toolText != "" {
					myui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
						myui.Text(func() string {
							tr := a.lang.Get().approvalText
							if cmdText != "" {
								return tr("操作命令", "Command")
							}
							return tr("操作", "Action")
						}).Style(s.FontSize(11.5), s.TextColor(colTextTertiary))
						myui.Row().Style(
							s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8),
							s.Width(s.Fill), s.Padding(7, 10),
							s.Background(colSurfaceSubtle), s.Radius(rheaRadiusControl),
							s.BorderWidth(1), s.BorderColor(colHairline),
						).Children(func() {
							body := cmdText
							if body == "" {
								body = toolText
							}
							myui.Text(body).Selectable().Style(
								s.Font("monospace"), s.FontSize(12), s.TextColor(s.Palette.Text),
								s.Grow(1), s.MinWidth(0),
							)
							if cmdText != "" {
								copyIconBtn(
									func() string { return a.str().CopyCommand },
									func() string { return a.str().Copied },
									func() string { return ap.Command },
								)
							}
						})
					})
				}

				myui.Text(func() string {
					lang := a.lang.Get()
					tr := lang.approvalText
					info := approvalInfo()
					meta := approvalDecisionInfo(decision(), info, a.str(), lang)
					parts := []string{tr("结果：", "Result: ") + meta.result}
					if meta.scope != "" {
						parts = append(parts, tr("授权范围：", "Scope: ")+meta.scope)
					}
					if meta.risk != "" {
						parts = append(parts, tr("风险：", "Risk: ")+meta.risk)
					}
					if toolText != "" && cmdText != "" {
						parts = append(parts, tr("工具：", "Tool: ")+toolText)
					}
					return strings.Join(parts, " · ")
				}).Selectable().Style(s.Width(s.Fill), s.FontSize(12), s.TextColor(colTextSecondary))

				myui.Show(func() bool { return strings.TrimSpace(approvalInfo().Reason) != "" }, func() {
					myui.Text(func() string {
						tr := a.lang.Get().approvalText
						return tr("说明：", "Reason: ") + strings.TrimSpace(approvalInfo().Reason)
					}).Selectable().Style(s.Width(s.Fill), s.FontSize(12), s.TextColor(colTextSecondary))
				})

				myui.Show(func() bool { return strings.TrimSpace(approvalInfo().Note) != "" }, func() {
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Stretch), s.Width(s.Fill),
						s.Background(colSurfaceRaised), s.Radius(rheaRadiusControl),
						s.BorderWidth(1), s.BorderColor(colHairline), s.Overflow(s.Clip),
					).Children(func() {
						myui.Box().Style(s.Width(3), s.Background(s.Palette.Danger), s.NoShrink(true))
						myui.Text(func() string {
							tr := a.lang.Get().approvalText
							return tr("拒绝备注：", "Denial note: ") + strings.TrimSpace(approvalInfo().Note)
						}).Selectable().Style(
							s.Padding(7, 10), s.FontSize(12), s.TextColor(s.Palette.Text),
							s.Grow(1), s.MinWidth(0),
						)
					})
				})

				a.renderApprovalRawJSONSection(rawOpen, func() string { return approvalInfo().Details })
			})
		}, nil)
	})
}

// renderApprovalRecord renders a compact Rhea status pill in the transcript
// while pending actions live in the elevated approval dock above the composer.
func (a *App) renderApprovalRecord(r *transcriptRow) {
	if r.approval == nil {
		return
	}
	ap := r.approval
	open := r.expanded
	hasCommand := strings.TrimSpace(ap.Command) != "" || r.scopedApproval()
	riskLabel := func() string {
		cp := a.str()
		if r.scopedApproval() {
			risk := cp.RiskMedium
			if ap.Risk == client.RiskSafe {
				risk = cp.RiskSafe
			} else if ap.Risk == client.RiskDestructive {
				risk = cp.RiskDestructive
			}
			return risk + " · " + ap.ToolName
		}
		if ap.Risk == client.RiskHigh {
			return cp.ApprovalRequired + " · " + cp.RiskHigh
		}
		return cp.ApprovalRequired + " · " + cp.RiskMedium
	}
	renderBadge := func() {
		myui.Dynamic(func() {
			cp := a.str()
			dec := r.decision.Get()
			fg, bg, border := colTextSecondary, colSurfaceRaised, colHairline
			ic := icShield
			label := cp.AwaitingDecision
			switch dec {
			case client.ApprovalApproved:
				fg, bg, border = s.Palette.Success, colSuccessWash, s.Palette.Success.Alpha(0.22)
				ic = icCheck
				label = "→ " + cp.Approved
			case client.ApprovalDenied:
				fg, bg, border = s.Palette.Danger, colDangerWash, colDangerBorder
				ic = icClose
				label = "→ " + cp.Denied
			case client.ApprovalExpired:
				fg, bg, border = s.Palette.Danger, colDangerWash, colDangerBorder
				ic = icAlert
				label = "→ " + cp.Expired
			default:
				if ap.Risk == client.RiskHigh {
					fg, bg, border = s.Palette.Danger, colDangerWash, colDangerBorder
					ic = icAlert
				} else {
					fg, bg, border = s.Palette.Warning, colWarnWash, s.Palette.Warning.Alpha(0.22)
				}
			}
			if r.approvalDetail != nil {
				info := r.approvalDetail.Get()
				tr := a.lang.Get().approvalText
				switch dec {
				case client.ApprovalApproved:
					switch {
					case info.Scope == protocol.ScopeSession:
						label = tr("本会话已始终允许", "Allowed for session")
					case info.Scope != "":
						label = cp.Approved
					case info.Turn:
						label = tr("本回合已允许", "Allowed for turn")
					default:
						label = tr("已允许一次", "Allowed once")
					}
				case client.ApprovalDenied:
					switch info.Delivery {
					case "sent":
						label += tr(" · 说明已发送", " · Note sent")
					case "pending":
						label += tr(" · 说明待发送", " · Note pending")
					case "failed":
						label += tr(" · 说明发送失败", " · Note failed")
					}
				case client.ApprovalExpired:
					switch info.EndReason {
					case "cancelled":
						label = tr("已取消（回合已结束）", "Cancelled (turn ended)")
					case "unneeded":
						label = tr("已不再需要", "No longer needed")
					}
				case client.ApprovalPending:
					if ap.Risk == client.RiskSafe {
						fg, bg, border = s.Palette.Success, colSuccessWash, s.Palette.Success.Alpha(0.22)
					}
					if ap.Risk == client.RiskDestructive {
						fg, bg, border, ic = s.Palette.Danger, colDangerWash, colDangerBorder, icAlert
					}
				}
			}
			rheaPillBadge(label, ic, fg, bg, border)
		})
	}

	var detailH float32
	toggleOpen := a.revealToggle(open, &detailH)

	myui.Column().Style(
		s.Width(s.Fill), s.Margin(4, 0), s.Radius(rheaRadiusField), s.Overflow(s.Clip),
		s.Background(colCanvasSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
	).Children(func() {
		headerRow := myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
			s.Width(s.Fill), s.MinHeight(pickerDimension(36, 44)), s.Padding(6, 10),
		)
		if hasCommand {
			headerRow.Style(s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)))
			rowClickArea(headerRow, toggleOpen).Children(func() {
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Wrap(true), s.Gap(6),
					s.Grow(1), s.MinWidth(0), s.Cursor(s.CursorPointer),
				).Focusable().Role(myui.RoleButton).Expanded(open.Get).Label(riskLabel).OnClick(toggleOpen).Children(func() {
					renderBadge()
					myui.Text(riskLabel).Style(
						s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary),
						s.MaxWidth(s.Fill), s.NoShrink(true),
					)
					myui.Show(func() bool { return !open.Get() }, func() {
						myui.Text(ap.Command).Style(
							s.Font("monospace"), s.FontSize(11.5), s.TextColor(colTextTertiary),
							s.MaxLines(1), s.MinWidth(0), s.MaxWidth(s.Fill), s.Grow(1),
						)
					})
				})
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2), s.NoShrink(true)).Children(func() {
					copyIconBtn(
						func() string { return a.str().CopyCommand },
						func() string { return a.str().Copied },
						func() string { return ap.Command },
					)
					myui.Row().Style(s.Padding(0, 2), s.Align(s.Center), s.NoShrink(true)).Children(func() {
						foldChevronDown(open.Get, 12, colTextTertiary)
					})
				})
			})
			animatedReveal(open.Get, true, func() {
				panel := myui.Column().Style(
					s.Width(s.Fill), s.Padding(9, 12),
					s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
					s.Background(colSurfaceRaised),
				)
				trackElementHeight(panel, &detailH)
				panel.Children(func() {
					myui.Text(ap.Command).Selectable().Style(
						s.Font("monospace"), s.FontSize(12.5), s.TextColor(s.Palette.Text),
						s.Width(s.Fill), s.MinWidth(0),
					)
					if r.approvalDetail != nil {
						myui.Show(func() bool {
							info := r.approvalDetail.Get()
							return strings.TrimSpace(info.Note) != "" || strings.TrimSpace(info.Reason) != ""
						}, func() {
							myui.Text(func() string {
								info := r.approvalDetail.Get()
								return strings.TrimSpace(strings.Join([]string{info.Note, info.Reason}, "\n"))
							}).Selectable().Style(s.Width(s.Fill), s.FontSize(12), s.TextColor(colTextSecondary))
						})
						rawOpen := r.rawJSONExpanded
						if rawOpen == nil {
							rawOpen = myui.NewSignal(false)
						}
						a.renderApprovalRawJSONSection(rawOpen, func() string { return r.approvalDetail.Get().Details })
					}
				})
			}, nil)
		} else {
			headerRow.Style(s.Wrap(true)).Children(func() {
				renderBadge()
				myui.Text(riskLabel).Style(
					s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary),
					s.MaxWidth(s.Fill), s.NoShrink(true),
				)
			})
		}
	})
}

// turnTimingForRow returns the Engine-authoritative turn timing to display on r:
// the final assistant reply of a finished turn, or the final terminal status notice
// when a cancelled/failed/interrupted turn produced no assistant reply.
func (a *App) turnTimingForRow(r *transcriptRow) (client.TurnTiming, bool) {
	if r == nil || r.turnID == "" {
		return client.TurnTiming{}, false
	}
	sess := a.activeSess.Get()
	if r.turnID == sess.ActiveTurnID {
		return client.TurnTiming{}, false
	}
	timing, ok := sess.TurnTimings[r.turnID]
	if !ok || timing.CreatedAt.IsZero() || timing.CompletedAt.IsZero() {
		return client.TurnTiming{}, false
	}
	a.rows.Get()
	entry := a.transcriptIndex.turns[r.turnID]
	if entry == nil {
		return client.TurnTiming{}, false
	}
	switch r.kind {
	case client.ItemAssistantMessage:
		return timing, entry.lastAssistant == r
	case client.ItemStatusNotice:
		if r.delegation {
			return client.TurnTiming{}, false
		}
		if _, _, ok := r.providerSwitch(); ok {
			return client.TurnTiming{}, false
		}
		if entry.hasAssistant {
			return client.TurnTiming{}, false
		}
		return timing, entry.lastTerminalNotice == r
	default:
		return client.TurnTiming{}, false
	}
}

// showAssistantTurnFooter reports whether an assistant message owns its turn's
// footer strip: only after the turn finishes and only on its final assistant reply.
// Legacy messages without a turn ID retain their footer directly.
func (a *App) showAssistantTurnFooter(r *transcriptRow) bool {
	if r == nil {
		return false
	}
	if r.turnID == "" {
		return true
	}
	sess := a.activeSess.Get()
	if r.turnID == sess.ActiveTurnID {
		return false
	}
	a.rows.Get()
	entry := a.transcriptIndex.turns[r.turnID]
	return entry != nil && entry.lastAssistant == r
}

// assistantTurnCopyText joins all non-blank assistant messages in r's turn in
// display order, preserving Markdown formatting with clear paragraph breaks.
// Legacy assistant rows without a turn ID copy only that single row.
func (a *App) assistantTurnCopyText(r *transcriptRow) string {
	if r == nil {
		return ""
	}
	if r.turnID == "" {
		return r.text.Peek()
	}
	entry := a.transcriptIndex.turns[r.turnID]
	if entry == nil || len(entry.assistantRows) == 0 {
		return r.text.Peek()
	}
	var parts []string
	for _, row := range entry.assistantRows {
		if row == nil || row.text == nil {
			continue
		}
		if text := row.text.Peek(); strings.TrimSpace(text) != "" {
			parts = append(parts, text)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	if len(parts) == 1 {
		return parts[0]
	}
	var b strings.Builder
	for i, part := range parts {
		if i > 0 {
			part = strings.TrimLeft(part, "\r\n")
		}
		if i < len(parts)-1 {
			part = strings.TrimRight(part, "\r\n")
		}
		if i > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(part)
	}
	return b.String()
}

// assistantTurnHasCopyText reports whether r's turn has any non-blank assistant
// text to copy, subscribing to row and text signals for reactive visibility.
func (a *App) assistantTurnHasCopyText(r *transcriptRow) bool {
	if r == nil {
		return false
	}
	if r.turnID == "" {
		return strings.TrimSpace(r.text.Get()) != ""
	}
	a.rows.Get()
	entry := a.transcriptIndex.turns[r.turnID]
	if entry == nil || len(entry.assistantRows) == 0 {
		return strings.TrimSpace(r.text.Get()) != ""
	}
	for _, row := range entry.assistantRows {
		if row != nil && row.text != nil && strings.TrimSpace(row.text.Get()) != "" {
			return true
		}
	}
	return false
}

// renderMessageActionStrip renders Zeron's hover-revealed message footer lane (ds/transcript.luau `strip`):
// a fixed-height lane below user and assistant messages containing the muted timestamp (55% opacity)
// and a 24x24 copy button with 1.2s checkmark feedback, hidden while streaming to avoid layout shift.
// On the final assistant message of a finished turn, the Engine-authoritative duration and finish time
// remain visible at the start of the lane in place of the timestamp, followed by the copy action.
func (a *App) renderMessageActionStrip(wrap myui.Element, r *transcriptRow, alignEnd bool, hovered *myui.Signal[bool], revealed myui.Reader[bool], mode layoutMode) {
	copied, triggerCopy := newCopyFeedback(func() string { return a.strPeek().Copied })
	copyMessage := func() {
		var text string
		if alignEnd {
			text = r.text.Peek()
		} else {
			text = a.assistantTurnCopyText(r)
		}
		if strings.TrimSpace(text) == "" {
			return
		}
		triggerCopy(text)
	}

	// Touch devices (mobile, tablet/iPad split view, and iOS/Android builds) clear hover on tap-up,
	// so keep the compact action strip visible there; desktop reveals on hover or keyboard focus.
	alwaysVisible := mode != layoutDesktop || runtime.GOOS == "ios" || runtime.GOOS == "android"
	stripRevealed := hoverFocusReveal(wrap, hovered.Get, func() bool {
		return copied.Get() || alwaysVisible
	})

	justify := s.Start
	if alignEnd {
		justify = s.End
	}
	ready := func() bool {
		if !r.done.Get() {
			return false
		}
		return revealed == nil || revealed.Get()
	}
	turnTimingText := myui.NewMemo(func() string {
		if alignEnd || !ready() {
			return ""
		}
		timing, ok := a.turnTimingForRow(r)
		if !ok {
			return ""
		}
		return formatTurnTiming(timing, time.Now(), a.lang.Get())
	})
	hasTurnTiming := func() bool {
		return turnTimingText.Get() != ""
	}
	hasCopyableText := func() bool {
		if alignEnd {
			return strings.TrimSpace(r.text.Get()) != ""
		}
		return a.assistantTurnHasCopyText(r)
	}
	hasText := func() bool {
		return ready() && (hasCopyableText() || alignEnd && len(r.attachments) > 0)
	}
	stripHeight := float32(30)
	if alignEnd && alwaysVisible {
		stripHeight = 50
	}
	stripStyle := s.Of(
		s.Direction(s.Horizontal), s.Width(s.Fill), s.MinWidth(0),
		s.MinHeight(stripHeight), s.Padding(4, 0, 2, 0),
		s.Align(s.Center), s.Justify(justify), s.Gap(6),
	)
	if alwaysVisible && !alignEnd {
		stripStyle = s.Of(stripStyle, s.Wrap(true))
	} else {
		stripStyle = s.Of(stripStyle, s.Height(stripHeight), s.Overflow(s.Clip))
	}
	showTimestamp := func() bool {
		return ready() && !r.createdAt.IsZero() && !hasTurnTiming() && stripRevealed()
	}

	myui.Row().Style(stripStyle).Children(func() {
		myui.Show(hasTurnTiming, func() {
			myui.Text(turnTimingText.Get).Style(
				s.FontSize(11.5), s.FontWeight(s.Regular), s.TextColor(colTranscriptMeta),
				s.MaxLines(1), s.MinWidth(0), s.Shrink(1),
			)
		})
		if !alignEnd {
			a.renderTurnUsageFooterEntry(r, ready, hasTurnTiming, alwaysVisible)
		}
		myui.Show(showTimestamp, func() {
			myui.Text(func() string {
				return formatMessageTimestamp(r.createdAt, time.Now(), a.lang.Get())
			}).Style(
				s.FontSize(11.5), s.FontWeight(s.Regular), s.TextColor(colTranscriptMeta),
				s.MaxLines(1), s.MinWidth(0), s.Shrink(1),
				s.Enter(s.Opacity(0)), s.Exit(s.Opacity(0)),
				myui.Animate(&myui.Transition{
					Animation: myui.Animation{Duration: 150 * time.Millisecond},
					Opacity:   true,
				}),
			)
		})
		myui.Show(hasText, func() {
			actionBtnStyle := s.Of(
				focusRevealOpacity(stripRevealed),
				s.Width(compactControl), s.Height(compactControl), s.Radius(rheaRadiusControl),
				s.Align(s.Center), s.Justify(s.Center),
				s.Background(s.Transparent),
				s.Hover(s.Background(colRowHover)),
				s.Pressed(s.Background(colBarPressed)),
				s.Cursor(s.CursorPointer), s.NoShrink(true),
			)
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2), s.NoShrink(true),
			).Children(func() {
				copyLabel := func() string {
					if alignEnd {
						return a.str().CopyMessage
					}
					return a.str().CopyTurnReply
				}
				myui.Show(hasCopyableText, func() {
					btn := myui.ButtonBase().
						Label(copyLabel).
						Tooltip(func() string {
							if copied.Get() {
								return a.str().Copied
							}
							return copyLabel()
						}).
						OnClick(copyMessage).
						Style(actionBtnStyle)
					btn.Children(func() {
						myui.DynamicOn(copied.Get, func(isCopied bool) {
							if isCopied {
								glyph(icCheck, 14, colTextSecondary)
							} else {
								glyph(icCopy, 14, colTranscriptMeta)
							}
						})
					})
				})
				if alignEnd && r.turnID != "" {
					myui.Show(func() bool { return a.canRewind(r) }, func() {
						label := func() string { return rewindTitle[a.lang.Get()] }
						btn := myui.ButtonBase().Label(label).Tooltip(label).OnClick(func() { a.rewindTarget.Set(rewindTarget{a.activeKey.Peek(), r.turnID}) }).Style(actionBtnStyle)
						if alwaysVisible {
							btn.Style(s.Width(44), s.Height(44))
						}
						btn.Children(func() { glyph(icPencil, 14, colTranscriptMeta) })
					})
				}
				if !alignEnd {
					myui.Show(func() bool {
						a.rows.Get()
						if a.transcriptIndex.lastAssistant != r {
							return false
						}
						sess := a.activeSess.Get()
						return canForkSession(sess) && !a.forkBlocked(sess)
					}, func() {
						forkBtn := myui.ButtonBase().
							Label(func() string { return sideForkSession[a.lang.Get()] }).
							Tooltip(func() string { return sideForkSession[a.lang.Get()] }).
							OnClick(func() { a.forkSession(a.activeSess.Peek(), a.isMobileViewportPeek()) }).
							Style(actionBtnStyle)
						forkBtn.Children(func() {
							glyph(icGitBranch, 14, colTranscriptMeta)
						})
					})
				}
			})
		})
	})
}

// formatMessageTimestamp renders t as the message timestamp of a row without turn timing:
// its calendar date followed by the clock, so a transcript read later still places each reply.
func formatMessageTimestamp(t, now time.Time, lang Lang) string {
	if t.IsZero() {
		return ""
	}
	lt := t.Local()
	return stampDate(t, now, lang) + stampClock(lt, lang)
}

func toolFileName(filePath string) string {
	return path.Base(strings.ReplaceAll(filePath, "\\", "/"))
}
