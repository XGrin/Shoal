package ui

import (
	"fmt"
	"math"
	"path"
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
						MoveAnimation(myui.Animation{Duration: 200 * time.Millisecond, Ease: myui.CubicBezier(.165, .84, .44, 1)}).
						Overscan(4).
						RowStyle(s.Padding(0, padX)).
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

const conversationWidth = 680

func (a *App) renderTranscriptRow(r *transcriptRow) {
	myui.Column().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
		myui.Column().Style(s.Width(s.Fill), s.MaxWidth(conversationWidth)).Children(func() {
			if r == a.pendingThinkRow {
				a.renderTurnProgress()
				return
			}
			if r.group != nil && r == r.group.header {
				a.renderActivityHeader(r.group)
				return
			}
			if r.isActivity() {
				myui.Column().Style(s.Width(s.Fill), s.Position(s.Relative), s.Padding(1, 0, 1, 24), s.Enter(s.Opacity(0), s.Y(-6)), myui.Animate(&myui.Transition{Animation: myui.Animation{Duration: 360 * time.Millisecond}})).Children(func() {
					myui.Box().Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Bottom(0), s.Width(21)).Draw(func(p *myui.Painter, rc myui.Rect) {
						var line myui.Path
						x := rc.X + 8
						line.MoveTo(x, rc.Y).LineTo(x, rc.Y+rc.H)
						if r.kind == client.ItemToolCall {
							y := rc.Y + rc.H/2
							if r.expanded.Get() {
								y = rc.Y + 13
							}
							line.MoveTo(x, y-6).QuadTo(x, y, x+6, y).LineTo(x+12, y)
						}
						p.StrokePath(&line, 1, colHairlineFirm)
					})
					if r.kind == client.ItemThinking {
						a.renderThought(r)
					} else {
						a.renderToolActivity(r)
					}
				})
				return
			}
			switch r.kind {
			case client.ItemUserMessage:
				// Zeron-style neutral right-aligned pill (zero border, zero blue cast)
				myui.Row().Style(s.Direction(s.Horizontal), s.Width(s.Fill), s.Justify(s.End), s.Padding(10, 0)).Children(func() {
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

func (a *App) renderTurnProgress() {
	ctx := myui.Current()
	now := myui.NewSignal(time.Now())
	var cancel func()
	var tick func()
	tick = func() {
		now.Set(time.Now())
		cancel = ctx.After(time.Second, tick)
	}
	cancel = ctx.After(time.Second, tick)
	myui.OnCleanup(func() { cancel() })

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

func (a *App) renderThought(r *transcriptRow) {
	body := myui.Text(r.text).Selectable().Style(s.Width(s.Fill), s.Padding(4, 0, 4, 22), s.FontSize(14), s.TextColor(colTextSecondary), s.Dynamic(func() s.Attr {
		if r.expanded.Get() {
			return s.Of()
		}
		return s.MaxLines(4)
	}))
	cut := body.Truncated()
	myui.Effect(func() {
		if cut.Get() && !r.expanded.Get() {
			body.Mask(myui.Mask{Image: myui.LinearGradient{Angle: 180, From: s.RGB(0, 0, 0), To: s.Transparent, Start: .625, End: 1}})
		} else {
			body.Mask()
		}
	})
	myui.Show(func() bool { return cut.Get() || r.expanded.Get() }, func() {
		myui.Dynamic(func() {
			label := "展开全文"
			if a.lang.Get() == LangEN {
				label = "Show more"
			}
			if r.expanded.Get() {
				label = "收起"
				if a.lang.Get() == LangEN {
					label = "Show less"
				}
			}
			quietActionPill(label, false, func() {
				a.holdTranscriptPlace()
				r.expanded.Set(!r.expanded.Peek())
			})
		})
	})
}

func (a *App) holdTranscriptPlace() {
	if a.listEl != nil {
		a.listEl.HoldPlace()
	}
}

func (a *App) renderActivityHeader(group *activityGroup) {
	summary := myui.NewMemo(func() string { return activitySummary(group.members.Get(), a.lang.Get()) })
	myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Height(26), s.Gap(8), s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Label(summary.Get).OnClick(func() {
		a.holdTranscriptPlace()
		if group.open(a.activeSess.Peek()) {
			group.choice.Set(activityCollapsed)
		} else {
			group.choice.Set(activityExpanded)
		}
	}).Children(func() {
		myui.DynamicOn(func() *myui.SVG {
			sess := a.activeSess.Get()
			if sess.State == client.SessionRunning && group.header.belongsToActiveTurn(sess) {
				return nil
			}
			if group.open(sess) {
				return icChevDown
			}
			return icChevRight
		}, func(icon *myui.SVG) {
			if icon == nil {
				thinkingSpinner()
			} else {
				glyph(icon, 14, colTextSecondary)
			}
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
	}
	counts := make([]int, len(phrases))
	failed := 0
	for _, r := range rows {
		if !r.isActivity() {
			continue
		}
		index := 0
		if r.kind == client.ItemToolCall {
			index = 5
			if r.tool != nil {
				tool := r.tool.Get()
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
	myui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true)).Draw(func(p *myui.Painter, rc myui.Rect) {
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

func toolVerb(name string, status client.ToolStatus, lang Lang) string {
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

// renderToolActivity renders a borderless Zeron-style collapsible tree row
// instead of heavy bordered boxes. All tool fields reactively update as real Agents stream output.
func (a *App) renderToolActivity(r *transcriptRow) {
	myui.Column().Style(s.Width(s.Fill), s.Padding(1, 0)).Children(func() {
		co := myui.CollapsibleBase(r.expanded)
		co.Trigger.
			OnClick(func() {
				a.holdTranscriptPlace()
				r.expanded.Set(!r.expanded.Peek())
			}).
			Label(func() string {
				tc := r.tool.Get()
				return fmt.Sprintf("%s %s", tc.Name, tc.Summary)
			}).
			Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7),
				s.Width(s.Fill), s.MinHeight(26), s.Padding(4, 0), s.Radius(6),
				s.Hover(s.Background(colRowHover)),
				s.Cursor(s.CursorPointer),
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
			myui.Text(func() string {
				tc := r.tool.Get()
				if tc.FilePath != "" && tc.FilePath == tc.Summary {
					return path.Base(strings.ReplaceAll(tc.FilePath, "\\", "/"))
				}
				return tc.Summary
			}).Style(
				s.Font("monospace"), s.FontSize(12.5), s.TextColor(colTextSecondary), s.MaxLines(1), s.MinWidth(0),
			)
			myui.Show(func() bool { return r.tool.Get().AddedLines != nil }, func() {
				myui.Text(func() string {
					n := r.tool.Get().AddedLines
					if n == nil {
						return ""
					}
					return fmt.Sprintf("+%d", *n)
				}).Style(s.Font("monospace"), s.TextColor(s.Palette.Success), s.FontSize(12), s.NoShrink(true), s.NoWrap(true))
			})
			myui.Box().Style(s.Grow(1))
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
			myui.Dynamic(func() {
				if r.expanded.Get() {
					glyph(icChevDown, 12, colTextTertiary)
				} else {
					glyph(icChevRight, 12, colTextTertiary)
				}
			})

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
