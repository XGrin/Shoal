package ui

import (
	"fmt"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

func connColor(st client.ConnState) s.Color {
	switch st {
	case client.ConnConnected:
		return s.Palette.Success
	case client.ConnConnecting, client.ConnReconnecting:
		return s.Palette.Warning
	case client.ConnAuthFailed, client.ConnTLSFailed, client.ConnVersionMismatch, client.ConnOffline:
		return s.Palette.Danger
	default:
		return colTextTertiary
	}
}

func connLabel(cp copySet, st client.ConnState) string {
	switch st {
	case client.ConnConnected:
		return cp.Connected
	case client.ConnConnecting:
		return cp.Connecting
	case client.ConnReconnecting:
		return cp.Reconnecting
	case client.ConnAuthFailed:
		return cp.AuthFailed
	case client.ConnTLSFailed:
		return cp.TLSFailed
	case client.ConnVersionMismatch:
		return cp.VersionMismatch
	default:
		return cp.Offline
	}
}

func sessionDotColor(st client.SessionState) s.Color {
	switch st {
	case client.SessionRunning:
		return colTextSecondary
	case client.SessionWaitingApproval:
		return s.Palette.Warning
	case client.SessionError:
		return s.Palette.Danger
	default:
		return colTextTertiary
	}
}

func sessionStatusText(cp copySet, st client.SessionState) string {
	switch st {
	case client.SessionRunning:
		return cp.StateRunning
	case client.SessionWaitingApproval:
		return cp.StateApproval
	case client.SessionError:
		return cp.StateError
	default:
		return cp.StateIdle
	}
}

func statusDot(col s.Color, size float32) {
	myui.Box().Style(
		s.Width(size), s.Height(size), s.Radius(size/2),
		s.Background(col), s.NoShrink(true),
	)
}

// desktopSidebar renders Zeron-inspired quiet, dense, borderless sidebar grouped by Host.
func (a *App) desktopSidebar() {
	myui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(colSidebarBg),
	).Children(func() {
		// Minimal top icon strip (zero boxed text buttons)
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.Height(42), s.Padding(0, 10), s.NoShrink(true),
		).Children(func() {
			iconBtn(icPanelLeft, func() string { return a.str().SidebarToggle }, func() {
				a.sidebarOpen.Set(false)
			})
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2)).Children(func() {
				iconBtn(icFolder, func() string { return a.str().AddWorkspace }, func() {
					a.pickAndAddWorkspace("", false, false)
				})
				iconBtn(icPlus, func() string { return a.str().NewSession }, func() {
					a.createSession("", "", false)
				})
			})
		})

		// Scope filter row: [folder] All hosts ▾
		a.hostFilterRow()

		// Grouped session rows (grouped by Host so local vs remote is immediately clear)
		myui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			myui.Dynamic(func() {
				hosts := a.hosts.Get()
				filter := a.hostFilter.Get()
				sessMap := a.sessionsByH.Get()
				cp := a.str()

				myui.Column().Style(s.Padding(4, 8, 16, 8), s.Gap(12)).Children(func() {
					for _, h := range hosts {
						if filter != "" && h.ID != filter {
							continue
						}
						h := h
						sessions := sessMap[h.ID]
						myui.Column().Style(s.Gap(2)).Children(func() {
							// Quiet host section header (no card box)
							myui.Row().Style(
								s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
								s.Padding(4, 8, 4, 8), s.Gap(6),
							).Children(func() {
								myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.MinWidth(0), s.Grow(1)).Children(func() {
									myui.Text(h.Name).Style(
										s.FontSize(11.5), s.FontWeight(s.Medium),
										s.TextColor(colTextTertiary), s.MaxLines(1),
									)
									if h.ConnState != client.ConnConnected {
										statusDot(connColor(h.ConnState), 5)
										myui.Text(connLabel(cp, h.ConnState)).Style(
											s.FontSize(10.5), s.TextColor(connColor(h.ConnState)),
										)
									} else if h.Kind == client.HostRemote {
										myui.Text(fmt.Sprintf("%dms", h.LatencyMS)).Style(
											s.FontSize(10.5), s.TextColor(colTextTertiary),
										)
									}
								})
								if h.ConnState == client.ConnConnected {
									plusEl := myui.Row().Style(
										s.Align(s.Center), s.Justify(s.Center),
										s.Width(20), s.Height(20), s.Radius(5),
										s.Hover(s.Background(colBarHover)), s.Cursor(s.CursorPointer),
									).Focusable().Role(myui.RoleButton).
										Label(cp.NewSession + " " + h.Name).
										OnClick(func() { a.createSession(h.ID, "", false) })
									plusEl.Children(func() { glyph(icPlus, 12, colTextTertiary) })
								}
							})

							// Single-line compact session rows (selection is reactive per row so focus stays intact)
							for _, sess := range sessions {
								sess := sess
								sKey := sess.Key()
								row := myui.Row().Style(s.Dynamic(func() s.Attr {
									bg := s.Transparent
									if a.activeKey.Get() == sKey && !a.settingsOpen.Get() {
										bg = colRowSelected
									}
									return s.Of(
										s.Direction(s.Horizontal), s.Align(s.Center),
										s.Height(30), s.Padding(0, 8), s.Radius(7), s.Gap(7),
										s.Background(bg),
										s.Hover(s.Background(colRowHover)),
										s.Cursor(s.CursorPointer),
									)
								})).Focusable().Role(myui.RoleButton).
									Label(fmt.Sprintf("%s · %s · %s", sess.Title, sess.Provider, sessionStatusText(cp, sess.State))).
									OnClick(func() { a.selectSession(sKey, false) })

								row.Children(func() {
									// Tiny 5px status dot (amber for approval, subtle gray for idle)
									statusDot(sessionDotColor(sess.State), 5)
									agentMark(sess.Provider, 12.5)
									myui.Text(sess.Title).Style(s.Dynamic(func() s.Attr {
										col := colTextSecondary
										if a.activeKey.Get() == sKey && !a.settingsOpen.Get() {
											col = s.Palette.Text
										}
										return s.Of(s.FontSize(13), s.TextColor(col), s.MaxLines(1), s.Grow(1), s.MinWidth(0))
									}))
									myui.Text(sess.ElapsedLabel).Style(
										s.FontSize(11), s.TextColor(colTextTertiary), s.NoShrink(true),
									)
								})
							}
						})
					}
				})
			})
		})

		// Quiet bottom footer bar (matches Zeron's bottom-left device/runtime + gear)
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.Height(44), s.Padding(0, 12), s.NoShrink(true),
			s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
		).Children(func() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(9), s.MinWidth(0), s.Grow(1)).Children(func() {
				// Monochrome circular emblem
				myui.Row().Style(
					s.Width(22), s.Height(22), s.Radius(11), s.Align(s.Center), s.Justify(s.Center),
					s.Background(colPrimaryBg), s.NoShrink(true),
				).Children(func() {
					myui.Text("S").Style(s.FontSize(11), s.FontWeight(s.Bold), s.TextColor(colPrimaryInk))
				})
				myui.Text(func() string {
					h := a.currentHost()
					if h.Name == "" {
						return "Shoal"
					}
					return h.Name
				}).Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.MaxLines(1))
			})
			iconBtn(icSettings, func() string { return a.str().Settings }, func() {
				a.settingsOpen.Set(true)
			})
		})
	})
}

func (a *App) hostFilterRow() {
	anchor := myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
		s.Margin(0, 8, 6, 8), s.Padding(6, 8), s.Radius(7), s.Gap(8), s.NoShrink(true),
		s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer),
	).Focusable().Role(myui.RoleButton).
		Label(func() string { return a.str().HostFilterTitle }).
		OnClick(func() { a.hostFilterOpen.Set(!a.hostFilterOpen.Peek()) })

	anchor.Children(func() {
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.MinWidth(0), s.Grow(1)).Children(func() {
			glyph(icFolder, 14, colBarInk)
			myui.Text(func() string {
				f := a.hostFilter.Get()
				if f == "" {
					return a.str().AllHosts
				}
				for _, h := range a.hosts.Get() {
					if h.ID == f {
						return h.Name
					}
				}
				return a.str().AllHosts
			}).Style(s.FontSize(13), s.FontWeight(s.Medium), s.MaxLines(1))
		})
		glyph(icChevDown, 13, colTextTertiary)
	})

	myui.Popover(anchor, a.hostFilterOpen, func(panel myui.Element) {
		panel.Style(
			s.MinWidth(216), s.Padding(4), s.Radius(10), s.Gap(2),
			s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
			s.Shadow(colMenuShadow),
		)
		cp := a.strPeek()
		cur := a.hostFilter.Peek()
		popOptionRow(cp.AllHosts, "", cur == "", func() {
			a.hostFilter.Set("")
			a.hostFilterOpen.Set(false)
		})
		for _, h := range a.hosts.Peek() {
			h := h
			sub := connLabel(cp, h.ConnState)
			if h.Kind == client.HostRemote && h.ConnState == client.ConnConnected {
				sub = fmt.Sprintf("%s · %dms", sub, h.LatencyMS)
			}
			popOptionRow(h.Name, sub, cur == h.ID, func() {
				a.hostFilter.Set(h.ID)
				a.hostFilterOpen.Set(false)
			})
		}
	})
}

// mobileHomeView renders Zeron's iOS-native borderless home list with floating pill chrome.
func (a *App) mobileHomeView() {
	myui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(colCanvasBg),
	).Children(func() {
		// Floating pill header strip (matches Zeron mobile-polish/home-glass.png)
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.Padding(10, 14, 8, 14), s.NoShrink(true),
		).Children(func() {
			// Left scope pill: All ▾
			scopePill := myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5),
				s.Height(34), s.Padding(0, 12), s.Radius(17),
				s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
				s.Hover(s.Background(colBarHover)), s.Cursor(s.CursorPointer),
			).Focusable().Role(myui.RoleButton).
				Label(func() string { return a.str().HostFilterTitle }).
				OnClick(func() { a.hostFilterOpen.Set(!a.hostFilterOpen.Peek()) })
			scopePill.Children(func() {
				myui.Text(func() string {
					f := a.hostFilter.Get()
					if f == "" {
						return a.str().AllHosts
					}
					for _, h := range a.hosts.Get() {
						if h.ID == f {
							return h.Name
						}
					}
					return a.str().AllHosts
				}).Style(s.FontSize(13.5), s.FontWeight(s.Medium))
				glyph(icChevDown, 13, colTextSecondary)
			})

			myui.Popover(scopePill, a.hostFilterOpen, func(panel myui.Element) {
				panel.Style(
					s.MinWidth(210), s.Padding(4), s.Radius(12), s.Gap(2),
					s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
					s.Shadow(colMenuShadow),
				)
				cp := a.strPeek()
				cur := a.hostFilter.Peek()
				popOptionRow(cp.AllHosts, "", cur == "", func() {
					a.hostFilter.Set("")
					a.hostFilterOpen.Set(false)
				})
				for _, h := range a.hosts.Peek() {
					h := h
					popOptionRow(h.Name, connLabel(cp, h.ConnState), cur == h.ID, func() {
						a.hostFilter.Set(h.ID)
						a.hostFilterOpen.Set(false)
					})
				}
			})

			// Right grouped action pill: [ +  |  ⚙ ]
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2),
				s.Height(34), s.Padding(0, 4), s.Radius(17),
				s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
			).Children(func() {
				iconBtn(icPlus, func() string { return a.str().NewSession }, func() {
					a.createSession("", "", true)
				})
				iconBtn(icSettings, func() string { return a.str().Settings }, func() {
					a.mobileSettings.Set(true)
				})
			})
		})

		// Clean borderless mobile session feed
		myui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			myui.Dynamic(func() {
				hosts := a.hosts.Get()
				filter := a.hostFilter.Get()
				sessMap := a.sessionsByH.Get()
				cp := a.str()

				myui.Column().Style(s.Padding(4, 16, 24, 16), s.Gap(2)).Children(func() {
					if len(hosts) == 0 {
						myui.Column().Style(
							s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center),
							s.Padding(64, 18), s.Gap(10),
						).Children(func() {
							myui.Text(cp.MobileNoHostsTitle).Style(s.FontSize(17), s.FontWeight(s.Semibold))
							myui.Text(cp.MobileNoHostsBody).Style(
								s.FontSize(13), s.TextColor(colTextSecondary), s.TextAlign(s.Center),
							)
							quietActionPill(cp.AddRemoteHost, true, func() {
								a.mobileSettings.Set(true)
							})
						})
						return
					}
					for _, h := range hosts {
						if filter != "" && h.ID != filter {
							continue
						}
						h := h
						for _, sess := range sessMap[h.ID] {
							sess := sess
							ws := a.workspaceFor(h.ID, sess.WorkspaceID)
							wsLabel := ws.Name
							if wsLabel == "" {
								wsLabel = "~"
							}
							row := myui.Column().Style(
								s.Padding(12, 2), s.Gap(4),
								s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
								s.Cursor(s.CursorPointer),
							).Focusable().Role(myui.RoleButton).
								Label(fmt.Sprintf("%s · %s · %s", sess.Title, sess.Provider, sessionStatusText(cp, sess.State))).
								OnClick(func() { a.selectSession(sess.Key(), true) })

							row.Children(func() {
								// Line 1: workspace @ host  ...  status / elapsed
								myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
									myui.Text(fmt.Sprintf("%s @ %s", wsLabel, h.Name)).Style(
										s.FontSize(12), s.TextColor(colTextTertiary), s.MaxLines(1), s.MinWidth(0), s.Grow(1),
									)
									if sess.State == client.SessionWaitingApproval {
										myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
											statusDot(s.Palette.Warning, 6)
											myui.Text(cp.StateApproval).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Warning))
										})
									} else if sess.State == client.SessionRunning {
										myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
											statusDot(colTextSecondary, 6)
											myui.Text(cp.StateRunning).Style(s.FontSize(12), s.TextColor(colTextSecondary))
										})
									} else {
										myui.Text(sess.ElapsedLabel).Style(s.FontSize(12), s.TextColor(colTextTertiary), s.NoShrink(true))
									}
								})

								// Line 2: crisp session title
								myui.Text(sess.Title).Style(s.FontSize(15.5), s.FontWeight(s.Medium), s.MaxLines(1))

								// Line 3: agent mark + git branch
								myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6)).Children(func() {
									agentMark(sess.Provider, 13)
									if ws.Branch != "" {
										glyph(icGitBranch, 12, colTextTertiary)
										myui.Text(ws.Branch).Style(s.FontSize(12), s.TextColor(colTextTertiary), s.MaxLines(1))
									}
								})
							})
						}
					}
				})
			})
		})
	})
}

func popOptionRow(title, subtitle string, checked bool, onClick func()) {
	r := myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
		s.Padding(7, 10), s.Radius(7), s.Gap(10),
		s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer),
	).Focusable().Role(myui.RoleButton).Label(title).OnClick(onClick)
	r.Children(func() {
		myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			myui.Text(title).Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.MaxLines(1))
			if subtitle != "" {
				myui.Text(subtitle).Style(s.FontSize(11), s.TextColor(colTextTertiary), s.MaxLines(2))
			}
		})
		if checked {
			glyph(icCheck, 13, s.Palette.Text)
		}
	})
}
