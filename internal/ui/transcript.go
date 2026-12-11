package ui

import (
	"fmt"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// transcriptPane renders the borderless chrome header, quiet connection banner,
// editorial virtualized transcript, and floating composer dock.
func (a *App) transcriptPane(mode layoutMode) {
	myui.Column().Style(
		s.Grow(1), s.MinWidth(0), s.Height(s.Fill),
		s.Background(colCanvasBg),
	).Children(func() {
		if mode != layoutMobile {
			a.desktopHeader(mode)
		}

		a.connectionBanner(mode)

		// Transient error / intercepted-link strip
		myui.Show(func() bool { return a.bannerErr.Get() != "" }, func() {
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
				s.Margin(4, 16, 0, 16), s.Padding(7, 12), s.Radius(9), s.Gap(10), s.NoShrink(true),
				s.Background(colDangerWash), s.BorderWidth(1), s.BorderColor(colHairline),
			).Children(func() {
				myui.Text(a.bannerErr).Style(
					s.FontSize(12), s.TextColor(s.Palette.Danger), s.Grow(1), s.MinWidth(0),
				)
				iconBtn(icClose, "Dismiss notice", func() { a.bannerErr.Set("") })
			})
		})

		// Virtualized message timeline
		myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Position(s.Relative)).Children(func() {
			myui.Show(func() bool { return len(a.rows.Get()) == 0 }, func() {
				myui.Dynamic(func() {
					h := a.currentHost()
					wss := a.workspacesByH.Get()[h.ID]
					hasSess := a.activeKey.Get().SessionID != ""
					cp := a.str()

					myui.Column().Style(
						s.Grow(1), s.Align(s.Center), s.Justify(s.Center),
						s.Padding(32), s.Gap(10),
					).Children(func() {
						switch {
						case h.ID != "" && len(wss) == 0:
							myui.Text(cp.NoWorkspacesTitle).Style(
								s.FontSize(16), s.FontWeight(s.Semibold),
							)
							myui.Text(cp.NoWorkspacesBody).Style(
								s.FontSize(13), s.TextColor(colTextSecondary), s.TextAlign(s.Center), s.MaxWidth(420),
							)
							if h.ConnState == client.ConnConnected {
								quietActionPill(cp.AddWorkspace, true, func() {
									a.pickAndAddWorkspace(h.ID, true, mode == layoutMobile)
								})
							}
						case !hasSess:
							myui.Text(cp.NoSessionsTitle).Style(
								s.FontSize(16), s.FontWeight(s.Semibold),
							)
							myui.Text(cp.NoSessionsBody).Style(
								s.FontSize(13), s.TextColor(colTextSecondary), s.TextAlign(s.Center),
							)
							if h.ConnState == client.ConnConnected {
								quietActionPill(cp.NewSession, true, func() {
									a.createSession(h.ID, "", mode == layoutMobile)
								})
							}
						default:
							myui.Text(cp.EmptySessionTitle).Style(
								s.FontSize(16), s.FontWeight(s.Semibold),
							)
							myui.Text(cp.EmptySessionBody).Style(
								s.FontSize(13), s.TextColor(colTextSecondary), s.TextAlign(s.Center),
							)
						}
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

				padX := float32(28)
				if mode == layoutMobile {
					padX = 14
				}
				list := myui.List(a.rows, func(r *transcriptRow) string { return r.id }, func(r *transcriptRow, _ myui.ListRow) {
					a.renderTranscriptRow(r)
				}).
					FollowEnd().
					Overscan(4).
					RowStyle(s.Padding(6, padX)).
					Style(s.Grow(1), s.Width(s.Fill))
				a.listEl = list

				// Subtle floating "Jump to latest" pill when scrolled up
				myui.Show(func() bool { return !list.AtEnd() }, func() {
					myui.Row().Style(
						s.Position(s.Absolute), s.Bottom(12), s.Right(20),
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
		})

		a.composerView(mode)
	})
}

// desktopHeader matches Zeron's chrome-free top bar: inline agent mark + session title +
// muted "workspace @ host", with a single borderless panel toggle icon on the right.
func (a *App) desktopHeader(mode layoutMode) {
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
		s.Height(42), s.Padding(0, 14), s.Gap(10), s.NoShrink(true),
	).Children(func() {
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.MinWidth(0), s.Grow(1)).Children(func() {
			myui.Show(func() bool { return !a.sidebarOpen.Get() }, func() {
				iconBtn(icPanelLeft, func() string { return a.str().SidebarToggle }, func() {
					a.sidebarOpen.Set(true)
				})
			})

			myui.Dynamic(func() {
				sess := a.activeSess.Get()
				agentMark(sess.Provider, 14)
			})

			myui.Text(func() string {
				if title := a.activeSess.Get().Title; title != "" {
					return title
				}
				return a.str().Sessions
			}).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.MaxLines(1), s.NoShrink(true))

			myui.Text(func() string {
				h := a.currentHost()
				ws := a.currentWorkspace()
				if h.Name == "" {
					return ""
				}
				if ws.Name == "" {
					return "@ " + h.Name
				}
				return fmt.Sprintf("%s @ %s", ws.Name, h.Name)
			}).Style(s.FontSize(12.5), s.TextColor(colTextTertiary), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
		})

		// Right-side quiet Diff/Host inspector toggle icon
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
			myui.Show(func() bool { return len(a.diffs.Get()) > 0 }, func() {
				myui.Text(func() string {
					return fmt.Sprintf("%d", len(a.diffs.Get()))
				}).Style(s.FontSize(11), s.TextColor(colTextTertiary))
			})
			iconBtn(icPanelRight, func() string { return a.str().InspectorToggle }, func() {
				if mode == layoutDesktop {
					a.inspectorOpen.Update(func(v bool) bool { return !v })
				} else {
					a.mobileInspector.Set(true)
				}
			})
		})
	})
}

func (a *App) connectionBanner(mode layoutMode) {
	myui.Show(func() bool {
		h := a.currentHost()
		return h.ID != "" && h.ConnState != client.ConnConnected
	}, func() {
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.Margin(2, 18, 4, 18), s.Padding(8, 12), s.Radius(10), s.Gap(12), s.NoShrink(true),
			s.Background(colWarnWash), s.BorderWidth(1), s.BorderColor(colHairline),
		).Children(func() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.MinWidth(0), s.Grow(1)).Children(func() {
				myui.Box().Style(s.Dynamic(func() s.Attr {
					return s.Of(s.Width(6), s.Height(6), s.Radius(3), s.Background(connColor(a.currentHost().ConnState)), s.NoShrink(true))
				}))
				myui.Column().Style(s.MinWidth(0), s.Grow(1), s.Gap(1)).Children(func() {
					myui.Text(func() string {
						h := a.currentHost()
						cp := a.str()
						msg := fmt.Sprintf("%s · %s", h.Name, connLabel(cp, h.ConnState))
						if h.ErrorMessage != "" {
							msg += " — " + h.ErrorMessage
						}
						return msg
					}).Style(s.FontSize(12.5), s.FontWeight(s.Medium))
					myui.Text(func() string { return a.str().CachedBanner }).Style(
						s.FontSize(11.5), s.TextColor(colTextSecondary),
					)
				})
			})
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
				myui.Show(func() bool {
					h := a.currentHost()
					return h.ConnState == client.ConnTLSFailed && h.ObservedCertFingerprint != "" && !a.supportsConnSimulation()
				}, func() {
					myui.Dynamic(func() {
						quietActionPill(a.str().VerifyNewCert, true, func() {
							a.openHostSettings(mode)
						})
					})
				})
				myui.Show(func() bool {
					h := a.currentHost()
					return h.ConnState == client.ConnAuthFailed && !a.supportsConnSimulation()
				}, func() {
					myui.Dynamic(func() {
						quietActionPill(a.str().RepairHost, false, func() {
							a.repairHost(a.activeHost.Peek())
						})
					})
				})
				busy := func() bool {
					st := a.currentHost().ConnState
					return st == client.ConnConnecting || st == client.ConnReconnecting
				}
				reBtn := myui.Row().Style(s.Dynamic(func() s.Attr {
					op := float32(1)
					if busy() {
						op = 0.45
					}
					return s.Of(
						s.Padding(5, 11), s.Radius(7), s.NoShrink(true),
						s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
						s.Hover(s.Background(colRowHover)), s.Opacity(op), s.Cursor(s.CursorPointer),
					)
				})).Focusable().Role(myui.RoleButton).
					Label(func() string { return a.str().Reconnect }).
					Disabled(busy).
					OnClick(func() { a.reconnectHost(a.activeHost.Peek()) })
				reBtn.Children(func() {
					myui.Text(func() string { return a.str().Reconnect }).Style(s.FontSize(12), s.FontWeight(s.Medium))
				})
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
