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
	case client.SessionRunning, client.SessionWaitingSubagents:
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
	case client.SessionWaitingSubagents:
		return cp.StateWaitingSubagents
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

// desktopSidebar renders Zeron-inspired quiet, dense, labeled navigation grouped by Host.
func (a *App) desktopSidebar() {
	myui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(colSidebarBg),
	).Children(func() {
		// Zeron-style labeled top actions with keyboard shortcut hints (zeron-06-project-empty.png).
		// Host switching lives cleanly in the bottom-left device bar, never cluttering the top nav.
		myui.Column().Style(s.Padding(10, 8, 8, 8), s.Gap(2), s.NoShrink(true)).Children(func() {
			sidebarActionRow(icPlus, func() string { return a.str().NewSession }, "⌘N", func() {
				a.createSession("", "", false)
			})
			sidebarActionRow(icSearch, func() string { return a.str().Search }, "⌘K", func() {
				a.openSearchPalette()
			})
			sidebarActionRow(icFolderPlus, func() string { return a.str().AddProject }, "⇧⌘N", func() {
				a.openProjectPicker("", true, false)
			})
		})

		// Unified session feed across all hosts (T3-style: no sidebar host switcher; host management lives in Settings)
		selectedKey := myui.NewMemo(func() client.SessionKey {
			if a.settingsOpen.Get() {
				return client.SessionKey{}
			}
			curKey := a.activeKey.Get()
			if parentID := a.activeSess.Get().ParentSessionID; parentID != "" && curKey.HostID != "" {
				return client.SessionKey{HostID: curKey.HostID, SessionID: parentID}
			}
			return curKey
		})
		myui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			myui.Dynamic(func() {
				hosts := a.hosts.Get()
				sessMap := a.sessionsByH.Get()
				cp := a.str()

				myui.Column().Style(s.Padding(2, 8, 16, 8), s.Gap(10)).Children(func() {
					totalShown := 0
					for _, h := range hosts {
						h := h
						sessions, runningSubs := partitionSidebarSessions(sessMap[h.ID])
						totalShown += len(sessions)
						if len(sessions) == 0 {
							continue
						}
						myui.Column().Style(s.Gap(2)).Children(func() {
							// Show subtle host label only when multiple hosts exist; single host stays ultra-clean
							if len(hosts) > 1 {
								myui.Row().Style(
									s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
									s.Padding(4, 8, 2, 8), s.Gap(6),
								).Children(func() {
									myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.MinWidth(0), s.Grow(1)).Children(func() {
										myui.Text(h.Name).Style(
											s.FontSize(11), s.FontWeight(s.Medium),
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
								})
							}

							// Single-line compact session rows with native right-click context menu
							for _, sess := range sessions {
								sess := sess
								sKey := sess.Key()
								activeSubs := runningSubs[sess.ID]
								sessTitle := displaySessionTitle(cp, sess.Title)
								row := myui.Row().Style(s.Dynamic(func() s.Attr {
									bg := s.Transparent
									if selectedKey.Get() == sKey {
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
									Label(fmt.Sprintf("%s · %s · %s", sessTitle, sess.Provider, sessionStatusText(cp, sess.State))).
									Drag(sKey).OnClick(func() { a.selectSession(sKey, false) }).
									ContextMenu(func(m *myui.Menu) {
										busy := sess.State == client.SessionRunning ||
											sess.State == client.SessionWaitingApproval ||
											sess.State == client.SessionWaitingSubagents ||
											activeSubs > 0
										it := m.Item(cp.DeleteSession).OnClick(func() {
											a.deleteSession(sKey)
										})
										if busy {
											it.Disabled(true)
										}
									})

								row.Children(func() {
									statusDot(sessionDotColor(sess.State), 5)
									agentMark(sess.Provider, 12.5)
									myui.Text(sessTitle).Style(s.Dynamic(func() s.Attr {
										col := colTextSecondary
										if selectedKey.Get() == sKey {
											col = s.Palette.Text
										}
										return s.Of(s.FontSize(13), s.TextColor(col), s.MaxLines(1), s.Grow(1), s.MinWidth(0))
									}))
									if activeSubs > 0 {
										sidebarSubagentBadge(activeSubs)
									}
									myui.Text(sess.ElapsedLabel).Style(
										s.FontSize(11), s.TextColor(colTextTertiary), s.NoShrink(true),
									)
								})
							}
						})
					}
					if totalShown == 0 {
						myui.Text(cp.NoSessionsYetHint).Style(
							s.FontSize(12), s.TextColor(colTextTertiary), s.Padding(8, 10),
						)
					}
				})
			})
		})

		// Quiet bottom footer bar: brand/status on left + Settings gear on right (no sidebar host switcher)
		a.sidebarFooterBar()
	})
}

// sidebarFooterBar renders a minimal bottom bar: Settings on the left (with a subtle status dot
// if any host is disconnected) and a quick Light/Dark toggle on the right.
func (a *App) sidebarFooterBar() {
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
		s.Height(42), s.Padding(0, 10), s.Gap(4), s.NoShrink(true),
		s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
	).Children(func() {
		// Left: single Settings icon (keeps Hosts / Agents / Workspaces cleanly inside Settings)
		settingsBtn := myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
			s.Width(28), s.Height(28), s.Radius(7), s.NoShrink(true),
			s.Position(s.Relative),
			s.Hover(s.Background(colBarHover)), s.Pressed(s.Background(colBarPressed)),
			s.Cursor(s.CursorPointer),
		).Focusable().Role(myui.RoleButton).
			Label(func() string { return a.str().Settings }).
			Tooltip(func() string { return a.str().Settings }).
			OnClick(func() { a.settingsOpen.Set(true) })
		settingsBtn.Children(func() {
			glyph(icSettings, 15, colBarInk)
			myui.Show(func() bool {
				for _, h := range a.hosts.Get() {
					if h.ConnState != client.ConnConnected {
						return true
					}
				}
				return false
			}, func() {
				myui.Box().Style(
					s.Position(s.Absolute), s.Top(5), s.Right(5),
					s.Width(5.5), s.Height(5.5), s.Radius(3),
					s.Background(s.Palette.Warning),
				)
			})
		})

		// Right: quick Light/Dark theme toggle
		themeBtn := myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
			s.Width(28), s.Height(28), s.Radius(14), s.NoShrink(true),
			s.Hover(s.Background(colBarHover)), s.Pressed(s.Background(colBarPressed)),
			s.Cursor(s.CursorPointer),
		).Focusable().Role(myui.RoleButton).
			Label(func() string { return a.str().Appearance }).
			Tooltip(func() string { return a.str().Appearance }).
			OnClick(func() {
				if a.themeMode.Peek() == ThemeDark {
					a.themeMode.Set(ThemeLight)
				} else {
					a.themeMode.Set(ThemeDark)
				}
			})
		themeBtn.Children(func() {
			myui.Dynamic(func() {
				if a.themeMode.Get() == ThemeDark {
					glyph(icSun, 14.5, colBarInk)
				} else {
					glyph(icMoon, 14.5, colBarInk)
				}
			})
		})
	})
}

func sidebarActionRow(ic *myui.SVG, label func() string, shortcut string, onClick func()) {
	r := myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
		s.Height(31), s.Padding(0, 8), s.Radius(7), s.Gap(8),
		s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
		s.Cursor(s.CursorPointer),
	).Focusable().Role(myui.RoleButton).Label(label).OnClick(onClick)
	r.Children(func() {
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(9), s.Grow(1), s.MinWidth(0)).Children(func() {
			glyph(ic, 14, colBarInk)
			myui.Text(label).Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.MaxLines(1))
		})
		if shortcut != "" {
			myui.Text(shortcut).Style(s.FontSize(11), s.TextColor(colTextTertiary), s.NoShrink(true))
		}
	})
}

// mobileHomeView renders Zeron's iOS-native borderless home list with floating pill chrome.
func (a *App) mobileHomeView() {
	myui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(colCanvasBg),
	).Children(func() {
		// Unified header strip (T3-style: all hosts' sessions shown together; host management in Settings)
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.Padding(10, 14, 8, 14), s.NoShrink(true),
		).Children(func() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
				myui.Row().Style(
					s.Width(22), s.Height(22), s.Radius(11), s.Align(s.Center), s.Justify(s.Center),
					s.Background(colPrimaryBg), s.NoShrink(true),
				).Children(func() {
					myui.Text("S").Style(s.FontSize(11), s.FontWeight(s.Bold), s.TextColor(colPrimaryInk))
				})
				myui.Text("Shoal").Style(s.FontSize(16), s.FontWeight(s.Semibold))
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

		// Clean borderless mobile session feed (all hosts unified)
		myui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			myui.Dynamic(func() {
				hosts := a.hosts.Get()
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
						h := h
						topSessions, runningSubs := partitionSidebarSessions(sessMap[h.ID])
						for _, sess := range topSessions {
							sess := sess
							activeSubs := runningSubs[sess.ID]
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
									if activeSubs > 0 {
										sidebarSubagentBadge(activeSubs)
									}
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

// partitionSidebarSessions hides delegated subagent sessions from top-level sidebar lists
// (matching Zeron) and aggregates active subagent counts per parent session.
func partitionSidebarSessions(sessions []client.Session) (topLevel []client.Session, runningByParent map[string]int) {
	if len(sessions) == 0 {
		return nil, nil
	}
	topLevel = make([]client.Session, 0, len(sessions))
	for _, sess := range sessions {
		if sess.ParentSessionID != "" {
			if isSubagentActive(sess.State) {
				if runningByParent == nil {
					runningByParent = make(map[string]int)
				}
				runningByParent[sess.ParentSessionID]++
			}
			continue
		}
		topLevel = append(topLevel, sess)
	}
	return topLevel, runningByParent
}

func firstTopLevelSession(sessions []client.Session) (client.Session, bool) {
	for _, sess := range sessions {
		if sess.ParentSessionID == "" {
			return sess, true
		}
	}
	return client.Session{}, false
}

func sidebarSubagentBadge(count int) {
	label := fmt.Sprint(count)
	if count > 99 {
		label = "99+"
	}
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4),
		s.Height(16), s.Padding(0, 5), s.Radius(8), s.NoShrink(true),
		s.Background(colAccentTint.Alpha(0.11)),
	).Children(func() {
		statusDot(colAccentTint, 5)
		myui.Text(label).Style(s.FontSize(10.5), s.FontWeight(s.Medium), s.TextColor(colAccentTint))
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
