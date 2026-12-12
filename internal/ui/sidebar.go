package ui

import (
	"fmt"
	"slices"
	"strings"
	"time"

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

var sidebarPiIcon = myui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 14 14" width="14" height="14"><path fill="#acbdd4" d="M3 3h2v8H3z"/><path fill="#efadaa" d="M5 3h4v2H5z"/><path fill="#efd287" d="M9 5h2v4H9z"/><path fill="#c6dcd6" d="M5 7h2v2H5z"/><path fill="#a3cae5" d="M9 9h2v2H9z"/></svg>`))
var icArchive = parseIcon(`<rect x="3" y="4" width="18" height="5" rx="1"/><path d="M5 9v11h14V9M10 13h4"/>`)

type sidebarGroup struct {
	key      client.SidebarGroupKey
	name     string
	sessions []client.Session
}

func sidebarGroups(host string, workspaces []client.Workspace, sessions []client.Session, noProject string) []sidebarGroup {
	slices.SortStableFunc(sessions, func(a, b client.Session) int { return b.UpdatedAt.Compare(a.UpdatedAt) })

	byID := make(map[string]client.Workspace, len(workspaces))
	for _, ws := range workspaces {
		byID[ws.ID] = ws
	}
	// First occurrence in the sorted feed sets the project's position.
	var groups []sidebarGroup
	indices := make(map[string]int)
	for _, sess := range sessions {
		id := sess.WorkspaceID
		i, ok := indices[id]
		if !ok {
			ws := byID[id]
			name := ws.Name
			if id == "" {
				name = noProject
			} else if name == "" {
				name = id
			}
			i = len(groups)
			indices[id] = i
			groups = append(groups, sidebarGroup{key: client.SidebarGroupKey{Host: host, Workspace: id}, name: name})
		}
		groups[i].sessions = append(groups[i].sessions, sess)
	}
	return groups
}

func sidebarTree(el myui.Element, pad float32, last bool) {
	el.DrawOver(func(p *myui.Painter, r myui.Rect) {
		x, y := r.X+pad-14, r.Y+r.H/2
		var line myui.Path
		line.MoveTo(x, r.Y-1).LineTo(x, y-6)
		line.QuadTo(x, y, x+6, y).LineTo(x+10, y)
		if !last {
			line.MoveTo(x, y-6).LineTo(x, r.Y+r.H+1)
		}
		p.StrokePath(&line, 1, colHairline)
	})
}

func (a *App) toggleFold(key client.SidebarGroupKey, value bool) {
	p := a.sidebarPrefs.Peek()
	p.Folded = withoutKey(p.Folded, key)
	if value {
		p.Folded = append(p.Folded, key)
	}
	a.saveSidebar(p)
}

func (a *App) sidebarGroupHeader(g sidebarGroup, folded bool) {
	pad := float32(5)
	if g.key.Section == "device" && !a.sidebarPrefs.Peek().Recent {
		pad += 22
	}
	over := myui.NewSignal(false)
	row := myui.Row().Style(s.Height(30), s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Padding(0, 4, 0, pad), s.Radius(7), s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Label(g.name).OnHover(over.Set).OnClick(func() { a.toggleFold(g.key, !folded) })
	if strings.HasPrefix(g.key.Section, "custom:") {
		row.OnDrop(func(key client.SessionKey, _ myui.Point) { a.assignSection(key, g.name) })
		row.PopoverMenu(func(m *myui.Menu) {
			styleSidebarMenu(m)
			m.Item(sideRemoveSection[a.lang.Peek()]).OnClick(func() {
				p := a.sidebarPrefs.Peek()
				p.Sections = slices.DeleteFunc(slices.Clone(p.Sections), func(sec client.SidebarSection) bool { return sec.Name == g.name })
				p.Folded = withoutKey(p.Folded, g.key)
				a.saveSidebar(p)
			})
		})
	}
	if pad > 5 {
		sidebarTree(row, pad, true)
	}
	row.Children(func() {
		myui.Dynamic(func() {
			if over.Get() || folded {
				icon := icChevDown
				if folded {
					icon = icChevRight
				}
				glyph(icon, 16, colTextSecondary)
			} else if g.key.Section == "device" {
				myui.Box().Style(s.Width(16), s.Height(16), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.Background(colRowSelected)).Children(func() { glyph(icLaptop, 12, colTextSecondary) })
			} else if g.key.Section == "pinned" {
				glyph(icPin, 16, colTextSecondary)
			} else {
				sidebarProjectIcon()
			}
		})
		myui.Text(g.name).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.MaxLines(1), s.Grow(1), s.MinWidth(0))
		if g.key.Section == "" {
			label := a.strPeek().NewSession + " · " + g.name
			iconBtn(icPlus, label, func() {
				if folded {
					a.toggleFold(g.key, false)
				}
				if g.key.Workspace == "" {
					a.settingsOpen.Set(false)
					a.draftWithoutProject(g.key.Host, false)
				} else {
					a.createSession(g.key.Host, g.key.Workspace, false)
				}
			}).Style(s.Width(22), s.Height(22), s.Opacity(func() float32 {
				if over.Get() {
					return 1
				}
				return 0
			})).Tooltip(label)
		}
	})
}

func (a *App) desktopSidebar() {
	deleting := myui.NewSignal(client.SessionKey{})
	myui.DialogFor(deleting, func(key client.SessionKey, panel myui.Element) {
		cp := a.strPeek()
		panel.Style(s.Width(320), s.Padding(18), s.Radius(14), s.Gap(16), s.Background(colSurfaceRaised), s.Shadow(colMenuShadow))
		myui.Text(sideDeleteThisChat[a.lang.Peek()]).Style(s.FontSize(15), s.FontWeight(s.Semibold))
		myui.Row().Style(s.Justify(s.End), s.Gap(8)).Children(func() {
			hostActionBtn(cp.Cancel, false, func() { deleting.Set(client.SessionKey{}) })
			hostActionBtn(cp.DeleteSession, true, func() { deleting.Set(client.SessionKey{}); a.deleteSession(key) })
		})
	})
	renaming := myui.NewSignal(client.SessionKey{})
	title := myui.NewSignal("")
	renamer, canRename := a.client.(sessionRenamer)
	myui.DialogFor(renaming, func(key client.SessionKey, panel myui.Element) {
		cp := a.strPeek()
		closeDialog := func() { renaming.Set(client.SessionKey{}) }
		save := func() {
			value := strings.TrimSpace(title.Peek())
			if value == "" {
				return
			}
			closeDialog()
			a.renameSession(renamer, key, value)
		}
		panel.Style(s.Width(360), s.Padding(18), s.Radius(14), s.Gap(14), s.Background(colSurfaceRaised), s.Shadow(colMenuShadow))
		myui.Text(sideRenameSession[a.lang.Peek()]).Style(s.FontSize(15), s.FontWeight(s.Semibold))
		myui.TextInput(title).OnSubmit(save).Label(cp.FieldName).Style(s.Width(s.Fill), s.Height(34), s.Padding(0, 10), s.Radius(8), s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairlineFirm), s.FontSize(13))
		myui.Row().Style(s.Justify(s.End), s.Gap(8)).Children(func() {
			hostActionBtn(cp.Cancel, false, closeDialog)
			hostActionBtn(cp.Save, true, save)
		})
	})

	myui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(colSidebarBg),
	).Children(func() {
		// Zeron-style labeled top actions with keyboard shortcut hints (zeron-06-project-empty.png).

		myui.Column().Style(s.Padding(8, 8, 17, 8), s.Gap(2), s.NoShrink(true)).Children(func() {
			sidebarActionRow(icPlus, func() string { return sideNewChat[a.lang.Get()] }, "⌘N", func() { a.createSession("", "", false) })
			sidebarActionRow(icSearch, func() string { return a.str().Search }, "⌘K", a.openSearchPalette)
			sidebarActionRow(icPull, func() string { return sidePullRequests[a.lang.Get()] }, "", func() {
				a.openProjectReviews()
			})
			myui.Show(func() bool { return len(a.workspacesByH.Get()[a.activeHost.Get()]) == 0 }, func() {
				sidebarActionRow(icFolderPlus, func() string { return a.str().AddProject }, "⇧⌘N", func() { a.openProjectPicker("", true, false) })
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
		myui.Dynamic(func() {
			prefs := a.sidebarPrefs.Get()
			hosts, workspaces, lang := a.hosts.Get(), a.workspacesByH.Get(), a.lang.Get()
			if prefs.ShowFilter {
				filterLabel := sideAllProjects[lang]
				if prefs.Filter.Host != "" {
					if name := a.workspaceFor(prefs.Filter.Host, prefs.Filter.Workspace).Name; name != "" {
						filterLabel = name
					}
				}
				myui.Row().Style(s.Height(30), s.Align(s.Center), s.Padding(0, 16), s.Gap(6), s.Cursor(s.CursorPointer)).Role(myui.RoleButton).Label(filterLabel).PopoverMenuButton(func(m *myui.Menu) {
					styleSidebarMenu(m)
					set := func(k client.SidebarGroupKey) { next := a.sidebarPrefs.Peek(); next.Filter = k; a.saveSidebar(next) }
					m.Item(sideAllProjects[lang]).OnClick(func() { set(client.SidebarGroupKey{}) })
					for _, h := range hosts {
						for _, ws := range workspaces[h.ID] {
							m.Item(ws.Name + " · " + h.Name).OnClick(func() { set(client.SidebarGroupKey{Host: h.ID, Workspace: ws.ID}) })
						}
					}
				}).Children(func() {
					glyph(icFolder, 13, colTextSecondary)
					myui.Text(filterLabel).Style(s.Grow(1), s.MaxLines(1), s.FontSize(12))
					glyph(icChevDown, 12, colTextSecondary)
				})
			}
		})
		myui.Dynamic(func() {
			now := time.Now()
			var wake time.Time
			for _, item := range a.sidebarPrefs.Get().Snoozed {
				if item.Until.After(now) && (wake.IsZero() || item.Until.Before(wake)) {
					wake = item.Until
				}
			}
			if wake.IsZero() {
				return
			}
			var cancel func()
			var tick func()
			tick = func() {
				if d := time.Until(wake); d > 0 {
					cancel = a.ctx.After(d, tick)
					return
				}
				a.snooze(client.SessionKey{}, time.Time{})
			}
			cancel = a.ctx.After(max(time.Millisecond, wake.Sub(now)), tick)
			myui.OnCleanup(func() { cancel() })
		})
		view := myui.NewMemoFunc(func() sidebarView {
			return buildSidebar(a.hosts.Get(), a.workspacesByH.Get(), a.sessionsByH.Get(), a.sidebarPrefs.Get(), a.lang.Get(), time.Now())
		}, nil)
		render := func(v sidebarView, sess client.Session, section string, depth int, last bool) {
			prefs, cp, lang, names, subs := v.prefs, v.cp, v.lang, v.names, v.subs
			sKey := sess.Key()
			busy := sidebarBusy(sess, subs[sKey])
			label := displaySessionTitle(cp, sess.Title)
			hover := myui.NewSignal(false)
			pad := 8 + float32(depth)*21
			row := myui.Row().Style(s.Dynamic(func() s.Attr {
				bg := s.Transparent
				if selectedKey.Get() == sKey {
					bg = colRowSelected
				}
				return s.Of(s.Width(s.Fill), s.Height(30), s.Padding(0, 8, 0, pad), s.Radius(7), s.Align(s.Center), s.Gap(6), s.Background(bg), s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer), s.When(prefs.Expanded, s.Height(46)))
			})).Focusable().Role(myui.RoleButton).Label(fmt.Sprintf("%s · %s · %s", label, sess.Provider, sessionStatusText(cp, sess.State))).Drag(sKey).OnHover(hover.Set).OnClick(func() { a.selectSession(sKey, false) }).PopoverMenu(func(m *myui.Menu) {
				styleSidebarMenu(m)
				if canRename {
					m.Item(cp.RenameHost).Icon(sidebarIcons[icPencil]).OnClick(func() { title.Set(sess.Title); renaming.Set(sKey) })
				}
				if section == "sleep" {
					m.Item(sideWake[lang]).OnClick(func() { a.snooze(sKey, time.Time{}) })
				} else {
					a.placementMenu(m, sess, busy, lang)
				}
				m.Item(sideDelete[lang]).Icon(sidebarIcons[icTrash]).Danger().Disabled(busy).OnClick(func() { deleting.Set(sKey) })
			})
			if section == "pinned" {
				row.OnDrop(func(source client.SessionKey, _ myui.Point) { a.movePin(source, sKey) })
			}
			if depth > 0 {
				sidebarTree(row, pad, last)
			}
			row.Children(func() {
				if sess.State != client.SessionIdle {
					statusDot(sessionDotColor(sess.State), 5)
				}
				if !prefs.HideProvider {
					if sess.Provider == client.ProviderPi {
						myui.Image(sidebarPiIcon).Style(s.Width(14), s.Height(14), s.NoShrink(true))
					} else if sess.Provider == client.ProviderCodex {
						glyph(icCodex, 14, colTextSecondary)
					} else {
						agentMark(sess.Provider, 14)
					}
				}
				if len(names) > 1 && (section != "" || prefs.HideDevice) {
					myui.Text(names[sess.HostID]).Style(s.MaxWidth(64), s.MaxLines(1), s.FontSize(10), s.TextColor(colTextTertiary))
				}
				if depth == 0 && !prefs.HideProject {
					sidebarProjectIcon()
				}
				myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
					myui.Text(label).Style(s.Dynamic(func() s.Attr {
						return s.Of(s.FontSize(13), s.TextColor(colTextSecondary), s.MaxLines(1), s.When(selectedKey.Get() == sKey, s.TextColor(s.Palette.Text), s.FontWeight(s.Semibold)))
					}))
					if prefs.Expanded {
						ws := v.ws[client.SidebarGroupKey{Host: sess.HostID, Workspace: sess.WorkspaceID}]
						details := []string{}
						if ws.Name != "" {
							details = append(details, ws.Name)
						}
						if !prefs.HideLocation {
							details = append(details, names[sess.HostID])
						}
						if !prefs.HideBranch && ws.Branch != "" {
							details = append(details, ws.Branch)
						}
						myui.Text(strings.Join(details, " · ")).Style(s.FontSize(11), s.TextColor(colTextTertiary), s.MaxLines(1))
					}
				})
				if subs[sKey] > 0 {
					sidebarSubagentBadge(subs[sKey])
				}
				myui.Dynamic(func() {
					if hover.Get() && !busy && section != "sleep" {
						tip := sideArchive[lang]
						dest := "archived"
						if section == "archived" {
							tip = sideUnarchive[lang]
							dest = ""
						}
						iconBtn(icArchive, tip, func() { a.placeSession(sKey, dest) }).Style(s.Width(20), s.Height(20), s.Radius(5)).Tooltip(tip)
					} else {
						myui.Text(sidebarElapsed(sess.ElapsedLabel, lang)).Style(s.FontSize(11), s.TextColor(colTextSecondary), s.NoShrink(true))
					}
				})
			})
		}
		heading := func(text string) {
			myui.Text(text).Style(s.Padding(5, 8), s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
		}
		myui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			myui.Dynamic(func() {
				v := view.Get()
				prefs, cp, lang, groups, subs, names := v.prefs, v.cp, v.lang, v.groups, v.subs, v.names
				myui.Column().Style(s.Padding(0, 8, 8, 8), s.Gap(2)).Children(func() {
					if prefs.Recent {
						heading(sideActivity[lang])
					} else {
						heading(sideProjects[lang])
					}
					for _, g := range groups {
						depth := 0
						folded := false
						if !prefs.Recent || g.key.Section != "" {
							folded = slices.Contains(prefs.Folded, g.key)
							a.sidebarGroupHeader(g, folded)
							depth = 1
						}
						if len(g.sessions) > 0 && g.key.Section == "" && !prefs.HideDevice && (!prefs.Recent || len(names) > 1) {
							host := g.key.Host
							if host == "" && len(g.sessions) > 0 {
								host = g.sessions[0].HostID
							}
							device := sidebarGroup{key: client.SidebarGroupKey{Host: host, Workspace: g.key.Workspace, Section: "device"}, name: names[host], sessions: g.sessions}
							if !folded {
								a.sidebarGroupHeader(device, slices.Contains(prefs.Folded, device.key))
								depth++
							}
							folded = folded || slices.Contains(prefs.Folded, device.key)
						}
						rows := g.sessions
						if folded {
							rows = nil
							if !prefs.HideActive {
								for _, sess := range g.sessions {
									if sidebarBusy(sess, subs[sess.Key()]) {
										rows = append(rows, sess)
									}
								}
							}
						}
						for i, sess := range rows {
							render(v, sess, g.key.Section, depth, i == len(rows)-1)
						}
					}
					if len(groups) == 0 {
						myui.Text(cp.NoSessionsYetHint).Style(s.FontSize(12), s.TextColor(colTextTertiary), s.Padding(8, 10))
					}
				})
			})
		})
		for _, id := range []string{"sleep", "archived"} {
			rows := func(v sidebarView) []client.Session {
				if id == "sleep" {
					return v.sleeping
				}
				return v.archive
			}
			myui.Show(func() bool { return len(rows(view.Get())) > 0 }, func() {
				expanded := func() bool { return slices.Contains(a.sidebarPrefs.Get().OpenShelves, id) }
				myui.Dynamic(func() {
					v := view.Get()
					title := sideArchived[v.lang]
					if id == "sleep" {
						title = sideSnoozed[v.lang]
					}
					open := expanded()
					myui.Row().Style(s.Height(30), s.Align(s.Center), s.Padding(0, 16), s.Gap(5), s.Cursor(s.CursorPointer), s.Hover(s.Background(colRowHover))).Focusable().Role(myui.RoleButton).Label(title).OnClick(func() {
						p := a.sidebarPrefs.Peek()
						p.OpenShelves = withoutKey(p.OpenShelves, id)
						if !open {
							p.OpenShelves = append(p.OpenShelves, id)
						}
						a.saveSidebar(p)
					}).Children(func() {
						icon := icChevRight
						if open {
							icon = icChevDown
						}
						glyph(icon, 11, colTextTertiary)
						myui.Text(title).Style(s.Grow(1), s.FontSize(11), s.TextColor(colTextSecondary))
						if !open {
							myui.Text(fmt.Sprint(len(rows(v)))).Style(s.FontSize(11), s.TextColor(colTextSecondary))
						}
					})
				})
				myui.Show(expanded, func() {
					myui.ScrollView().Style(s.MaxHeight(func() float32 { return min(180, a.ctx.Size().Get().Height*.17) }), s.Width(s.Fill)).Children(func() {
						myui.Dynamic(func() {
							v := view.Get()
							myui.Column().Style(s.Padding(0, 8), s.Gap(2)).Children(func() {
								for _, sess := range rows(v) {
									render(v, sess, id, 0, false)
								}
							})
						})
					})
				})
			})
		}
		a.sidebarFooterBar()
	})
}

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
		s.Height(30), s.Padding(0, 8), s.Radius(7), s.Gap(8),
		s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
		s.Cursor(s.CursorPointer),
	).Focusable().Role(myui.RoleButton).Label(label).OnClick(onClick)
	r.Children(func() {
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Grow(1), s.MinWidth(0)).Children(func() {
			glyph(ic, 14, colBarInk)
			myui.Text(label).Style(s.FontSize(13), s.When(ic == icPlus, s.FontWeight(s.Semibold)), s.TextColor(s.Palette.Text), s.MaxLines(1))
		})
		if shortcut != "" {
			myui.Text(shortcut).Style(s.FontSize(11), s.TextColor(colTextSecondary), s.NoShrink(true))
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
