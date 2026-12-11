package ui

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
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
									lbl := cp.StartLocalEngine
									if a.localEngineBusy.Get() {
										lbl = cp.Connecting
									}
									hostActionBtn(lbl, false, a.startLocalEngineNow)
								}
							})
						})
						return
					}

					if h.ID != "" && len(wss) == 0 {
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
									glyph(icPlus, 13.5, colTextSecondary)
									myui.Text(cp.AddProject).Style(s.FontSize(13), s.FontWeight(s.Medium))
								})
							}
						})
						return
					}

					// Zeron-style vertically centered draft / empty-session composer (zeron-06-project-empty.png)
					myui.Column().Style(
						s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center),
						s.Gap(14),
					).Children(func() {
						myui.Text(cp.EmptySessionTitle).Style(
							s.FontSize(15), s.FontWeight(s.Medium), s.TextColor(colTextTertiary),
						)
						a.composerView(mode, true)
					})
				})
			}, func() {
				myui.Show(func() bool { return a.hasMoreItems.Get() }, func() {
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Width(s.Fill), s.Justify(s.Center),
						s.Padding(6, 16, 2, 16), s.NoShrink(true),
					).Children(func() {
						myui.Dynamic(func() {
							quietActionPill(a.str().LoadEarlier, false, a.loadEarlierItems)
						})
					})
				})

				// Keep the virtualized list and its floating "Jump to latest" pill in their own
				// relative container above the composer so the pill never overlaps composer controls.
				myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Position(s.Relative)).Children(func() {
					padX := float32(28)
					if mode == layoutMobile {
						padX = 14
					}
					list := myui.List(a.displayRows, func(r *transcriptRow) string { return r.id }, func(r *transcriptRow, _ myui.ListRow) {
						a.renderTranscriptRow(r)
					}).
						FollowEnd().
						Overscan(4).
						RowStyle(s.Padding(6, padX)).
						Style(s.Grow(1), s.Width(s.Fill))
					a.listEl = list

					// Subtle floating "Jump to latest" pill anchored cleanly above the composer
					myui.Show(func() bool { return !list.AtEnd() }, func() {
						myui.Row().Style(
							s.Position(s.Absolute), s.Bottom(10), s.Right(20),
						).Children(func() {
							pill := myui.Row().Style(
								s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5),
								s.Padding(6, 12), s.Radius(16),
								s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
								s.Shadow(colComposerLift), s.Hover(s.Background(colRowHover)),
								s.Cursor(s.CursorPointer),
							).Focusable().Role(myui.RoleButton).
								Label(func() string { return a.str().JumpToLatest }).
								OnClick(func() {
									a.unseenSinceScroll.Set(0)
									list.ScrollToEnd()
								})
							pill.Children(func() {
								myui.Text(func() string {
									cp := a.str()
									if n := a.unseenSinceScroll.Get(); n > 0 {
										return fmt.Sprintf("↓ %s (%d)", cp.JumpToLatest, n)
									}
									return "↓ " + cp.JumpToLatest
								}).Style(s.FontSize(12), s.FontWeight(s.Medium))
							})
						})
					})
				})

				a.composerView(mode, false)
			})
		})
	})
}

func (a *App) renderTranscriptRow(r *transcriptRow) {
	myui.Column().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
		myui.Column().Style(s.Width(s.Fill), s.MaxWidth(680)).Children(func() {
			switch r.kind {
			case client.ItemUserMessage:
				// Zeron-style neutral right-aligned pill (zero border, zero blue cast)
				myui.Row().Style(s.Direction(s.Horizontal), s.Width(s.Fill), s.Justify(s.End), s.Padding(4, 0)).Children(func() {
					myui.Text(r.text).Selectable().Style(
						s.Padding(9, 15), s.Radius(18),
						s.Background(colUserBubble),
						s.FontSize(14), s.MaxWidth(520),
					)
				})

			case client.ItemAssistantMessage:
				myui.Column().Style(s.Width(s.Fill), s.Padding(6, 0)).Children(func() {
					markdown.Stream(r.text, r.done, &a.mdOpts)
				})

			case client.ItemThinking:
				a.renderThinkingRow(r)

			case client.ItemToolCall:
				a.renderToolActivity(r)

			case client.ItemApproval:
				a.renderApprovalRecord(r)

			case client.ItemStatusNotice:
				if r.notice != nil {
					textCol := colTextTertiary
					if r.notice.IsError {
						textCol = s.Palette.Danger
					}
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.Padding(2, 0)).Children(func() {
						myui.Text(r.notice.Title).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(textCol))
						if r.notice.Detail != "" {
							myui.Text("· "+r.notice.Detail).Style(s.FontSize(12), s.TextColor(colTextTertiary))
						}
					})
				}
			}
		})
	})
}

// renderThinkingRow mirrors Zeron's thinking UX:
// while streaming, shows a smooth purple dashed rotating ring + "构思… 2秒" / "Thinking… 2s";
// once complete, collapses into a quiet disclosure row ("› 思考过程" / "› Thought process")
// that expands inline to reveal the model's reasoning text.
func (a *App) renderThinkingRow(r *transcriptRow) {
	if r.expanded == nil {
		r.expanded = myui.NewSignal(false)
	}
	myui.Column().Style(s.Width(s.Fill), s.Padding(2, 0)).Children(func() {
		co := myui.CollapsibleBase(r.expanded)
		co.Trigger.
			Label(func() string {
				cp := a.str()
				if !r.done.Get() && a.activeSess.Get().State == client.SessionRunning {
					return cp.ThinkingProgress
				}
				return cp.ThoughtProcess
			}).
			Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8),
				s.Padding(4, 2), s.Radius(6),
				s.Hover(s.Background(colRowHover)),
				s.Cursor(s.CursorPointer),
			).Children(func() {
			myui.Dynamic(func() {
				cp := a.str()
				streaming := !r.done.Get() && a.activeSess.Get().State == client.SessionRunning
				if streaming {
					// Read thinkingClock so elapsed seconds tick smoothly once per second.
					_ = a.thinkingClock.Get()
					sec := int(time.Since(r.startedAt).Seconds())
					if sec < 0 {
						sec = 0
					}
					thinkingSpinner()
					myui.Text(cp.ThinkingProgress).Style(
						s.FontSize(13.5), s.FontWeight(s.Regular), s.TextColor(colTextSecondary), s.NoWrap(true),
					)
					myui.Text(fmt.Sprintf("%d%s", sec, cp.SecondUnit)).Style(
						s.FontSize(13), s.FontWeight(s.Regular), s.TextColor(colTextTertiary), s.NoWrap(true),
					)
					return
				}
				if r.expanded.Get() {
					glyph(icChevDown, 12, colTextTertiary)
				} else {
					glyph(icChevRight, 12, colTextTertiary)
				}
				myui.Text(cp.ThoughtProcess).Style(
					s.FontSize(13), s.FontWeight(s.Regular), s.TextColor(colTextSecondary), s.NoWrap(true),
				)
			})
		})

		co.Panel(func(panel myui.Element) {
			panel.Style(
				s.Margin(2, 0, 6, 7), s.Padding(4, 0, 4, 14), s.Gap(4),
				s.BorderWidth(0, 0, 0, 1.5), s.BorderColor(colHairlineFirm),
			)
			myui.Dynamic(func() {
				txt := strings.TrimSpace(r.text.Get())
				if txt == "" {
					return
				}
				myui.Text(txt).Selectable().Style(
					s.FontSize(12.5), s.TextColor(colTextSecondary),
				)
			})
		})
	})
}

// thinkingSpinner paints Zeron's 6-segment dashed purple ring rotating smoothly on the GPU.
func thinkingSpinner() {
	myui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true)).Draw(func(p *myui.Painter, rc myui.Rect) {
		p.AnimationFrame()
		cx := rc.X + rc.W*0.5
		cy := rc.Y + rc.H*0.5
		rad := float32(math.Min(float64(rc.W), float64(rc.H)))*0.5 - 1.5
		phase := float64(time.Now().UnixNano()%int64(1800*time.Millisecond)) / float64(1800*time.Millisecond) * 2 * math.Pi

		const segs = 6
		const stepsPerSeg = 6
		const segSpan = (2 * math.Pi / segs) * 0.54
		for i := 0; i < segs; i++ {
			a0 := phase + float64(i)*(2*math.Pi/segs)
			var path myui.Path
			path.Cap(myui.RoundCap)
			for j := 0; j <= stepsPerSeg; j++ {
				ang := a0 + segSpan*float64(j)/float64(stepsPerSeg)
				x := cx + rad*float32(math.Cos(ang))
				y := cy + rad*float32(math.Sin(ang))
				if j == 0 {
					path.MoveTo(x, y)
				} else {
					path.LineTo(x, y)
				}
			}
			// Subtle trailing fade around the ring matching Zeron's dashed purple spinner.
			alpha := 0.35 + 0.65*float32(i+1)/float32(segs)
			p.StrokePath(&path, 1.8, colAccentTint.Alpha(alpha))
		}
	})
}

// renderToolActivity renders a borderless Zeron-style collapsible tree row
// instead of heavy bordered boxes. All tool fields reactively update as real Agents stream output.
func (a *App) renderToolActivity(r *transcriptRow) {
	if !r.hasTool || r.tool == nil {
		return
	}
	myui.Column().Style(s.Width(s.Fill), s.Padding(1, 0)).Children(func() {
		co := myui.CollapsibleBase(r.expanded)
		co.Trigger.
			Label(func() string {
				tc := r.tool.Get()
				return fmt.Sprintf("%s %s", tc.Name, tc.Summary)
			}).
			Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7),
				s.Padding(4, 4), s.Radius(6),
				s.Hover(s.Background(colRowHover)),
				s.Cursor(s.CursorPointer),
			).Children(func() {
			myui.Dynamic(func() {
				if r.expanded.Get() {
					glyph(icChevDown, 12, colTextTertiary)
				} else {
					glyph(icChevRight, 12, colTextTertiary)
				}
			})
			myui.Dynamic(func() {
				tc := r.tool.Get()
				icCol := colTextTertiary
				if tc.Status == client.ToolFailed {
					icCol = s.Palette.Danger
				}
				glyph(toolGlyph(tc.Name), 13, icCol)
			})
			myui.Text(func() string { return r.tool.Get().Name }).Style(s.Dynamic(func() s.Attr {
				col := colTextSecondary
				if r.tool.Get().Status == client.ToolFailed {
					col = s.Palette.Danger
				}
				return s.Of(s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(col), s.NoShrink(true))
			}))
			myui.Text(func() string { return r.tool.Get().Summary }).Style(
				s.FontSize(12.5), s.TextColor(colTextTertiary), s.MaxLines(1), s.MinWidth(0), s.Grow(1),
			)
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
		})

		// Vertical tree-line detail block (matches Zeron mobile-tools.png)
		co.Panel(func(panel myui.Element) {
			panel.Style(
				s.Margin(2, 0, 4, 10), s.Padding(4, 0, 4, 14), s.Gap(4),
				s.BorderWidth(0, 0, 0, 1), s.BorderColor(colHairlineFirm),
			)
			myui.Dynamic(func() {
				tc := r.tool.Get()
				if tc.Command != "" {
					myui.Text(tc.Command).Selectable().Style(
						s.Font("monospace"), s.FontSize(12), s.TextColor(colTextSecondary),
					)
				}
				if tc.FilePath != "" {
					myui.Text(tc.FilePath).Selectable().Style(
						s.Font("monospace"), s.FontSize(12), s.TextColor(colTextSecondary),
					)
				}
				if tc.Output != "" {
					myui.Text(tc.Output).Selectable().Style(
						s.Font("monospace"), s.FontSize(11.5), s.TextColor(colTextTertiary),
					)
				}
			})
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
