package ui

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/resources"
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

var icArchive = parseIcon(`<rect x="3" y="4" width="18" height="5" rx="1"/><path d="M5 9v11h14V9M10 13h4"/>`)

type sidebarGroup struct {
	children []sidebarGroup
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

func (a *App) sidebarGroupHeader(g sidebarGroup, ws client.Workspace, prefs client.SidebarPrefs, counts myui.Reader[groupCounts], folded bool, depth int, last bool) {
	pad := float32(5 + depth*21)
	if strings.HasPrefix(g.key.Section, "custom:") && a.sectionEditing.Get() == g.key {
		a.sectionEditor(g)
		return
	}
	displayName := g.name
	removedProject := g.key.Section == "" && g.key.Workspace != "" && ws.ID == ""
	if removedProject {
		displayName = projRemovedLabel[a.lang.Peek()]
	}
	over := myui.NewSignal(false)
	row := menuTriggerRow().Style(s.Height(30), s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Padding(0, 4, 0, pad), s.Radius(rheaRadiusControl), s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Label(displayName).OnHover(over.Set).OnClick(func() { a.toggleFold(g.key, !folded) })
	if strings.HasPrefix(g.key.Section, "custom:") {
		row.PopoverMenu(func(m *myui.Menu) {
			styleActionMenu(m)
			m.Item(a.strPeek().RenameHost).Icon(sidebarIcons[icPencil]).OnClick(func() { a.startSectionEdit(g.key.Host, g.name) })
			m.Item(sideRemoveSection[a.lang.Peek()]).Icon(sidebarIcons[icTrash]).Danger().OnClick(func() {
				p := a.sidebarPrefs.Peek()
				p.Sections = slices.DeleteFunc(slices.Clone(p.Sections), func(sec client.SidebarSection) bool { return sec.Name == g.name && sec.Host == g.key.Host })
				p.Folded = withoutKey(p.Folded, g.key)
				a.saveSidebar(p)
			})
		})
	} else if g.key.Section == "" && ws.ID != "" {
		row.PopoverMenu(func(m *myui.Menu) {
			styleActionMenu(m)
			m.Item(projChangeIcon[a.lang.Peek()]).Icon(sidebarIcons[icProjPalette]).OnClick(func() {
				a.openProjectIconPicker(g.key.Host, ws)
			})
		})
	}
	if pad > 5 {
		sidebarTree(row, pad, last)
	}
	row.Children(func() {
		if g.key.Section == "device" {
			myui.Box().Style(s.Width(16), s.Height(16), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.Background(colRowSelected)).Children(func() { glyph(icLaptop, 12, colTextSecondary) })
		} else if g.key.Section == "pinned" {
			glyph(icPin, 16, colTextSecondary)
		} else if strings.HasPrefix(g.key.Section, "custom:") {
			myui.Box().Style(s.Width(16), s.Height(16), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.Background(colRowSelected), s.NoShrink(true)).Children(func() { glyph(icProjLayers, 10.5, colTextSecondary) })
		} else {
			sidebarProjectIcon(prefs, ws)
		}
		newSession := g.key.Section == "" && !removedProject
		myui.Text(displayName).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.MaxLines(1), s.MinWidth(0), s.Dynamic(func() s.Attr {
			// Beside a summary the name keeps its width up to half the header, so the
			// summary yields first; alone, or under the pointer as the summary gives
			// way to the "+", it takes the room as before.
			if counts.Get() != (groupCounts{}) && !(newSession && over.Get()) {
				return s.Of(s.NoShrink(true), s.MaxWidth(s.Percent(50)))
			}
			return s.Grow(1)
		}))
		var actionFade *myui.Animated
		if newSession {
			actionFade = sidebarTween(over.Get, sidebarHoverMotion.Duration)
		}
		groupSummaryView(row, counts, actionFade, over, a.lang.Peek())
		if newSession {
			label := a.strPeek().NewSession + " · " + displayName
			iconBtn(icPlus, label, func() {
				if folded {
					a.toggleFold(g.key, false)
				}
				if g.key.Workspace == "" {
					a.draftWithoutProject(g.key.Host, false)
				} else {
					a.createSession(g.key.Host, g.key.Workspace, false)
				}
			}).Style(s.Width(22), s.Height(22), s.Opacity(actionFade.Get)).Tooltip(label)
		}
	})
}

// sidebarHoverMotion times a project header's hover swap of its summary for the "+".
var sidebarHoverMotion = myui.Animation{Duration: 160 * time.Millisecond, Ease: myui.CubicBezier(1.0/3, 1, 2.0/3, 1)}

// Below this header width the text summary leaves no room for the name, so the
// header shows only the dots that ask for the user.
const sidebarSummaryNarrowWidth float32 = 240

// groupSummaryView shows a header's counts at the end of its name: a text line
// where the header has room for it, otherwise only the unread and waiting dots.
// Where the header has a "+" that appears on hover, the summary gives way to it.
func groupSummaryView(row myui.Element, counts myui.Reader[groupCounts], actionFade *myui.Animated, over *myui.Signal[bool], lang Lang) {
	width := row.Size()
	narrow := myui.NewMemo(func() bool { return width.Get().Width > 0 && width.Get().Width < sidebarSummaryNarrowWidth })
	myui.Dynamic(func() {
		c := counts.Get()
		if c == (groupCounts{}) {
			return
		}
		dots := narrow.Get()
		attrs := []s.Attr{s.Grow(1), s.MinWidth(0), s.Justify(s.End), s.Align(s.Center), s.Gap(4)}
		if actionFade != nil {
			attrs = append(attrs,
				s.Collapse(over.Get),
				s.Opacity(func() float32 { return 1 - actionFade.Get() }),
				myui.Animate(&myui.Transition{Animation: sidebarHoverMotion}),
			)
		}
		myui.Row().Style(attrs...).Children(func() {
			if dots {
				if c.needs > 0 {
					summaryDot(s.Palette.Warning, fmt.Sprintf("%d %s", c.needs, sideSummaryNeeds[lang]))
				}
				if c.unread > 0 {
					summaryDot(colUnreadDot, fmt.Sprintf("%d %s", c.unread, sideSummaryUnread[lang]))
				}
				return
			}
			myui.Text(groupSummaryText(c, lang)).Style(s.FontSize(11), s.TextColor(colTextTertiary), s.MaxLines(1), s.MinWidth(0))
		})
	})
}

func summaryDot(col s.Color, label string) {
	myui.Box().Style(s.Width(14), s.Height(14), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Role(myui.RoleImage).Label(label).Children(func() {
		statusDot(col, 7)
	})
}

type sidebarMatch client.SessionKey

// Keep the gap inside the drop target so moving a row never uncovers the pointer.
func sidebarDropGap(target myui.Element, expanded *myui.Animated, direction func(client.SessionKey) int) {
	gap := myui.NewAnimated(0, myui.Animation{})
	target.OnDragOver(func(source client.SessionKey, over bool) {
		var to float32
		if over {
			to = (32 + 16*expanded.Peek()) * float32(direction(source))
		}
		gap.Animate(to, myui.Animation{Duration: 150 * time.Millisecond, Ease: myui.CubicBezier(1.0/3, 1, 2.0/3, 1)})
	}).Style(s.Dynamic(func() s.Attr { v := gap.Get(); return s.Padding(max(0, -v), 0, max(0, v), 0) }))
}

func (a *App) desktopSidebar() {
	myui.OnCleanup(func() {
		a.cancelSidebarScroll()
		a.postUI(func() { a.clearSessionRename(client.SessionKey{}) })
	})
	elapsedClock := intervalClock(30 * time.Second)
	renamer, canRename := a.client.(sessionRenamer)

	myui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(colShellBg),
	).Children(func() {
		// Compact Rhea sidebar top actions with keyboard shortcut chips.

		myui.Column().Style(s.Padding(6, 6, 14, 6), s.Gap(2), s.NoShrink(true)).Children(func() {
			sidebarActionRow(icPlus, func() string { return sideNewChat[a.lang.Get()] }, primaryModKeycap()+" N", func() { a.createSession("", "", false) })
			sidebarActionRow(icSearch, func() string { return a.str().Search }, primaryModKeycap()+" K", a.openSearchPalette)
			sidebarActionRow(icPull, func() string { return sidePullRequests[a.lang.Get()] }, "", func() {
				a.openProjectReviews()
			})
			myui.Show(func() bool { return len(a.workspacesByH.Get()[a.chatTargetHost().ID]) == 0 }, func() {
				sidebarActionRow(icFolderPlus, func() string { return a.str().AddProject }, shiftedShortcut("N"), func() { a.openProjectPicker("", true, false) })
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
				var filterWS client.Workspace
				if prefs.Filter.Host != "" {
					if ws := a.workspaceFor(prefs.Filter.Host, prefs.Filter.Workspace); ws.Name != "" {
						filterLabel = ws.Name
						filterWS = ws
					}
				}
				menuTriggerRow().Style(s.Height(30), s.Align(s.Center), s.Padding(0, 16), s.Gap(6), s.Cursor(s.CursorPointer)).Role(myui.RoleButton).Label(filterLabel).PopoverMenuButton(func(m *myui.Menu) {
					styleActionMenu(m)
					set := func(k client.SidebarGroupKey) { next := a.sidebarPrefs.Peek(); next.Filter = k; a.saveSidebar(next) }
					m.Item(sideAllProjects[lang]).OnClick(func() { set(client.SidebarGroupKey{}) })
					for _, h := range hosts {
						for _, ws := range workspaces[h.ID] {
							m.Item(ws.Name + " · " + h.Name).OnClick(func() { set(client.SidebarGroupKey{Host: h.ID, Workspace: ws.ID}) })
						}
					}
				}).Children(func() {
					if filterWS.ID != "" {
						projectTile(filterWS, 15)
					} else {
						glyph(icFolder, 13, colTextSecondary)
					}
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
		autoArchiveOn := myui.NewMemo(func() bool {
			p := a.sidebarPrefs.Get()
			return p.Recent && p.ArchiveAfterDays > 0
		})
		myui.Dynamic(func() {
			if !autoArchiveOn.Get() {
				return
			}
			var cancel func()
			var tick func()
			tick = func() {
				a.sweepAutoArchive(time.Now())
				cancel = a.ctx.After(time.Minute, tick)
			}
			cancel = a.ctx.After(time.Minute, tick)
			myui.OnCleanup(func() { cancel() })
		})
		// Share layout progress across rows, including rows remounted during a refresh.
		expanded := sidebarTween(func() bool { return a.sidebarPrefs.Get().Expanded }, 260*time.Millisecond)
		provider := sidebarTween(func() bool { return !a.sidebarPrefs.Get().HideProvider }, 260*time.Millisecond)
		providerMounted := myui.NewMemo(func() bool { return provider.Get() > 0 })
		compactLead := myui.NewMemo(func() bool { return expanded.Get() < 1 })
		detailsMounted := myui.NewMemo(func() bool { return expanded.Get() > 0 })
		listPrefs := myui.NewMemoFunc(func() client.SidebarPrefs {
			p := a.sidebarPrefs.Get()
			p.Folded, p.OpenShelves, p.Unarchived = nil, nil, nil
			p.ReadAt, p.Unread = nil, nil
			p.Expanded, p.HideProvider = false, false
			return p
		}, func(a, b client.SidebarPrefs) bool { return reflect.DeepEqual(a, b) })
		previous := listPrefs.Peek()
		view := myui.NewMemoFunc(func() sidebarView {
			p := listPrefs.Get()
			v := buildSidebar(a.hosts.Get(), a.workspacesByH.Get(), a.sessionsByH.Get(), p, a.lang.Get(), time.Now())
			v.slideDuration = 180 * time.Millisecond
			if !slices.Equal(previous.Pinned, p.Pinned) || !reflect.DeepEqual(previous.Sections, p.Sections) {
				v.slideDuration = 150 * time.Millisecond
			}
			previous = p
			return v
		}, nil)
		archiveDrag := myui.NewSignal(false)
		render := func(v sidebarView, sess client.Session, section string, depth int, last bool) {
			prefs, cp, lang, names, subs := v.prefs, v.cp, v.lang, v.names, v.subs
			sKey := sess.Key()
			deleting := a.sessionDeletePending(sKey)
			busy := sidebarBusy(sess, subs[sKey]) || deleting || a.sessionStopping(sKey)
			needsUser := sidebarNeedsUser(sess, v.needsApproval[sKey])
			effState := sidebarRowStatus(sess, subs[sKey], v.needsApproval[sKey])
			label := displaySessionTitle(cp, sess.Title)
			hover := myui.NewSignal(false)
			host := client.Host{}
			for _, h := range a.hosts.Peek() {
				if h.ID == sess.HostID {
					host = h
				}
			}
			editing := myui.NewMemo(func() bool { return canRename && a.sessionRenaming.Get() == sKey })
			pad := 8 + float32(depth)*21
			// A row outside its project header (shelves, custom sections, the flat Activity and
			// session lists) has no group title to borrow device and project from. Like Zeron it
			// says where it lives on the second line; under Compact it keeps one line with the
			// project tile as its lead, and where it lives is on the second line and the card.
			ws := v.ws[client.SidebarGroupKey{Host: sess.HostID, Workspace: sess.WorkspaceID}]
			loose := section != "" || prefs.Recent || prefs.SkipProject && prefs.HideDevice
			// Where the session lives: the second line, and the hover card.
			details := []string{}
			if ws.Name != "" && !prefs.HideProject {
				details = append(details, ws.Name)
			}
			if !prefs.HideLocation {
				details = append(details, names[sess.HostID])
			}
			if !prefs.HideBranch && sess.Branch != "" {
				details = append(details, sess.Branch)
			}
			row := menuTriggerRow().Style(myui.Animate(&myui.Transition{Match: sidebarMatch(sKey), Animation: myui.Animation{Duration: v.slideDuration, Ease: myui.CubicBezier(.25, .1, .25, 1)}}), s.Dynamic(func() s.Attr {
				return s.Of(s.Width(s.Fill), s.Height(30+16*expanded.Get()), s.Padding(0, 8, 0, pad), s.Radius(rheaRadiusControl), s.Align(s.Center), s.Gap(7), selectableRow(selectedKey.Get() == sKey), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer))
			})).Focusable().Role(myui.RoleButton).Label(fmt.Sprintf("%s · %s · %s", label, sess.Provider, sessionStatusText(cp, effState))).DragFrom(func() any {
				if a.sessionRenaming.Peek() == sKey {
					return nil
				}
				return sKey
			}).OnDragging(func(on bool) { archiveDrag.Set(on && !busy && section != "archived") }).OnHover(hover.Set).OnClick(func() {
				if a.sessionRenaming.Peek() == sKey {
					return
				}
				// A standalone child also highlights its parent; compare the actual session.
				if a.activeKey.Peek() == sKey && !a.settingsOpen.Peek() {
					return
				}
				a.selectSession(sKey, false)
			}).PopoverMenu(func(m *myui.Menu) {
				styleActionMenu(m)
				if canRename {
					m.Item(cp.RenameHost).Icon(sidebarIcons[icPencil]).OnClick(func() { a.startSessionRename(sKey, sess.Title) })
				}
				if section == "sleep" {
					m.Item(sideWake[lang]).OnClick(func() { a.snooze(sKey, time.Time{}) })
					actionMenu(m, []pickerAction{a.sessionReadAction(sess, lang)})
				} else {
					actionMenu(m, a.sessionActions(sess, busy, needsUser, lang))
				}
				m.Item(sideDelete[lang]).Icon(sidebarIcons[icTrash]).Danger().Disabled(deleting || a.sessionStoppingPeek(sKey)).OnClick(func() { a.deleteConfirm.Set(&sess) })
			})
			if canRename {
				row.OnPointer(func(e myui.PointerEvent) {
					if e.Kind == myui.PointerRelease && e.Button == 0 && e.Clicks == 2 && e.Mods&myui.Shift == 0 && a.sessionRenaming.Peek() != sKey {
						a.startSessionRename(sKey, sess.Title)
					}
				})
			}

			if depth > 0 {
				sidebarTree(row, pad, last)
			}
			if a.sidebarRows == nil {
				a.sidebarRows = make(map[client.SessionKey]myui.Element)
			}
			a.sidebarRows[sKey] = row
			myui.OnCleanup(func() {
				if a.sidebarRows[sKey] == row {
					delete(a.sidebarRows, sKey)
				}
			})
			row.Children(func() {
				myui.Dynamic(func() {
					if !providerMounted.Get() {
						return
					}
					myui.Row().Style(s.Overflow(s.Clip), s.NoShrink(true), s.Dynamic(func() s.Attr {
						return s.Of(s.Width(14*provider.Get()), s.Margin(0, 6*(provider.Get()-1), 0, 0), s.Opacity(provider.Get()))
					})).Children(func() {
						agentMark(sess.Provider, 14)
					})
				})
				if !loose && (depth == 0 || prefs.SkipProject) {
					sidebarProjectIcon(prefs, ws)
				}
				if loose && !prefs.HideProject {
					// The tile gives way to the second line when Compact is off.
					myui.Dynamic(func() {
						if !compactLead.Get() {
							return
						}
						myui.Row().Style(s.Overflow(s.Clip), s.NoShrink(true), s.Dynamic(func() s.Attr {
							lead := 1 - expanded.Get()
							return s.Of(s.Width(16*lead), s.Margin(0, 6*(lead-1), 0, 0), s.Opacity(lead))
						})).Children(func() {
							sidebarProjectIcon(prefs, ws)
						})
					})
				}
				myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
					myui.Dynamic(func() {
						if !editing.Get() {
							myui.Text(label).Style(s.Dynamic(func() s.Attr {
								return s.Of(s.FontSize(13), s.TextColor(colTextSecondary), s.MaxLines(1), s.When(selectedKey.Get() == sKey, s.TextColor(s.Palette.Text), s.FontWeight(s.Semibold)))
							}))
							return
						}
						a.sessionTitleEditor(renamer, sKey, sess.Title)
					})
					myui.Dynamic(func() {
						if !detailsMounted.Get() {
							return
						}
						myui.Row().Style(s.Gap(4), s.Align(s.Center), s.Dynamic(func() s.Attr { return s.Of(s.Opacity(expanded.Get()), s.Height(15*expanded.Get())) })).Children(func() {
							if loose && ws.ID != "" && !prefs.HideProject {
								projectTile(ws, 14)
							}
							myui.Text(strings.Join(details, " · ")).Style(s.FontSize(11), s.TextColor(colTextTertiary), s.MaxLines(1), s.MinWidth(0))
						})
					})
				})
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
					if subs[sKey] > 0 {
						sidebarSubagentBadge(subs[sKey])
					}
					myui.Dynamic(func() {
						if deleting {
							myui.Text(sideDeleting[lang]).Style(s.FontSize(11), s.TextColor(colTextTertiary), s.NoShrink(true))
						} else if hover.Get() && !deleting && !a.sessionStopping(sKey) && section != "sleep" && !editing.Get() {
							tip := sideArchive[lang]
							if section == "archived" {
								tip = sideUnarchive[lang]
								iconBtn(icArchive, tip, func() { a.placeSession(sKey, "") }).Style(s.Width(20), s.Height(20), s.Radius(rheaRadiusKeycap)).Tooltip(tip)
								return
							}
							iconBtn(icArchive, tip, func() { a.archiveSession(sess) }).Style(s.Width(20), s.Height(20), s.Radius(rheaRadiusKeycap)).Tooltip(tip)
							return
						}
						statusText, statusState := a.sidebarRowTooltipStatus(sKey, effState, cp, lang)
						if statusState != client.SessionIdle {
							myui.Row().Style(s.Width(16), s.Height(16), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
								Tooltip(statusText).
								Children(func() {
									agentStatusIcon(statusState, 14)
								})
							return
						}
						if a.isUnread(sess) {
							sidebarUnreadDot(lang, label)
							return
						}
						if !editing.Get() && a.hasDraft(sKey) {
							sidebarDraftBadge(lang)
							return
						}
						myui.Text(func() string {
							return formatSessionElapsed(sess, elapsedClock.Get(), lang)
						}).Style(s.FontSize(11), s.TextColor(colTextSecondary), s.NoShrink(true))
					})
				})
			})
			if a.pendingSidebarScroll == sKey {
				a.pendingSidebarScroll = client.SessionKey{}
				if selectedKey.Peek() == sKey {
					row.ScrollIntoView(myui.ScrollIntoViewOptions{})
				}
			}
			// Where the session lives, for whoever rests on the row: a preview card, which
			// waits for the pointer on its way in and goes on a press elsewhere.
			myui.PreviewCardBase(row, func(panel myui.Element) {
				a.sessionCard(panel, sess, ws, host, elapsedClock.Get)
			}, myui.PreviewCardOptions{Placement: myui.Placement{Side: myui.SideRight, Offset: 8}})
		}
		myui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).OnDrop(func(source client.SessionKey, _ myui.Point) {
			a.returnSessionToMain(source)
		}).Children(func() {
			myui.Dynamic(func() {
				v := view.Get()

				sectionSlot := func(g sidebarGroup, body func()) {
					slot := myui.Column().Style(s.Width(s.Fill), s.NoShrink(true)).OnDrop(func(key client.SessionKey, _ myui.Point) {
						if g.key.Host == key.HostID {
							a.assignSection(key, g.name)
						}
					})
					sidebarDropGap(slot, expanded, func(source client.SessionKey) int {
						if source.HostID != g.key.Host || slices.ContainsFunc(g.sessions, func(sess client.Session) bool { return sess.Key() == source }) {
							return 0
						}
						return 1
					})
					slot.Children(body)
				}
				prefs, cp, lang, groups, subs := v.prefs, v.cp, v.lang, v.groups, v.subs
				myui.Column().Style(s.Padding(0, 6, 8, 6), s.Gap(2)).Children(func() {
					var draw func(sidebarGroup, int, bool)
					draw = func(g sidebarGroup, depth int, last bool) {
						renderRows := func(rows []client.Session, depth int) {
							section := g.key.Section
							if section == "device" {
								section = ""
							}
							for i, sess := range rows {
								drawRow := func() { render(v, sess, section, depth, i == len(rows)-1) }
								if strings.HasPrefix(section, "custom:") {
									sectionSlot(g, drawRow)
									continue
								}
								if section != "pinned" {
									drawRow()
									continue
								}
								key := sess.Key()
								slot := myui.Column().Style(s.Width(s.Fill), s.NoShrink(true)).OnDrop(func(source client.SessionKey, _ myui.Point) {
									if source.HostID != key.HostID && !slices.Contains(a.sidebarPrefs.Peek().Pinned, source) {
										a.placeSession(source, "pinned")
										return
									}
									a.movePin(source, key)
								})
								sidebarDropGap(slot, expanded, func(source client.SessionKey) int {
									if source == key || source.HostID != key.HostID {
										return 0
									}
									if from := slices.Index(prefs.Pinned, source); from >= 0 && from < slices.Index(prefs.Pinned, key) {
										return 1
									}
									return -1
								})
								slot.Children(drawRow)
							}
						}
						if g.name == "" {
							renderRows(g.sessions, depth)
							return
						}
						open := myui.NewMemo(func() bool { return !slices.Contains(a.sidebarPrefs.Get().Folded, g.key) })
						counts := myui.NewMemo(func() groupCounts {
							// A device header nested under a project repeats the project's sessions.
							if g.key.Section == "device" && depth > 0 {
								return groupCounts{}
							}
							return a.groupSummary(g, v)
						})
						header := func() {
							myui.Dynamic(func() { a.sidebarGroupHeader(g, v.ws[g.key], prefs, counts, !open.Get(), depth, last) })
						}
						if strings.HasPrefix(g.key.Section, "custom:") {
							sectionSlot(g, header)
						} else {
							header()
						}
						animatedReveal(open.Get, false, func() {
							if len(g.children) == 0 {
								if strings.HasPrefix(g.key.Section, "custom:") && len(g.sessions) == 0 {
									myui.Row().Style(s.Width(s.Fill), s.Height(40), s.NoShrink(true), s.Padding(0, 8), s.Align(s.Center)).Children(func() {
										myui.Text(sideDropSessions[lang]).Style(s.FontSize(12), s.TextColor(colTextTertiary))
									})
									return
								}
								renderRows(g.sessions, depth+1)
								return
							}
							for i, child := range g.children {
								draw(child, depth+1, i == len(g.children)-1)
							}
						}, func() {
							if prefs.HideActive {
								return
							}
							var active []client.Session
							for _, sess := range g.sessions {
								if sidebarBusy(sess, subs[sess.Key()]) {
									active = append(active, sess)
								}
							}
							renderRows(active, depth+1)
						})
					}
					for len(groups) > 0 && (groups[0].key.Section == "pinned" || strings.HasPrefix(groups[0].key.Section, "custom:")) {
						g := groups[0]
						wrap := myui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(2))
						if g.key.Section == "pinned" {
							wrap.OnDrop(func(source client.SessionKey, _ myui.Point) {
								if !slices.Contains(a.sidebarPrefs.Peek().Pinned, source) {
									a.placeSession(source, "pinned")
								}
							})
						} else {
							wrap.OnDrop(func(source client.SessionKey, _ myui.Point) {
								if g.key.Host == source.HostID {
									a.assignSection(source, g.name)
								}
							})
						}
						wrap.Children(func() { draw(g, 0, true) })
						groups = groups[1:]
					}
					id := sidebarMainHeadingID(prefs)
					title := sideProjects[lang]
					switch id {
					case "activity":
						title = sideActivity[lang]
					case "sessions":
						title = [2]string{"会话", "Sessions"}[lang]
					case "devices":
						title = [2]string{"设备", "Devices"}[lang]
					}
					key := client.SidebarGroupKey{Section: "heading:" + id}
					open := func() bool { return !slices.Contains(a.sidebarPrefs.Get().Folded, key) }
					count := len(groups)
					if count == 1 && groups[0].name == "" {
						count = len(groups[0].sessions)
					}
					sidebarHeading(title, count, open, func() { a.toggleFold(key, open()) })
					animatedReveal(open, true, func() {
						for _, g := range groups {
							draw(g, 0, true)
						}
						if len(groups) == 0 {
							myui.Text(cp.NoSessionsYetHint).Style(s.FontSize(12), s.TextColor(colTextTertiary), s.Padding(8, 10))
						}
					}, nil)
				})
			})
		})
		for _, id := range []string{"working", "sleep", "archived"} {
			id := id
			rows := func(v sidebarView) []client.Session {
				switch id {
				case "working":
					return v.working
				case "sleep":
					return v.sleeping
				default:
					return v.archive
				}
			}
			myui.Show(func() bool {
				return len(rows(view.Get())) > 0 || id == "archived" && archiveDrag.Get() && (a.sidebarPrefs.Get().Recent || a.sidebarPrefs.Get().ShowArchived)
			}, func() {
				shelf := myui.Column().Style(s.Width(s.Fill), s.NoShrink(true))
				if id == "archived" {
					over := myui.NewSignal(false)
					eligible := func(key client.SessionKey) bool {
						sess, ok := findSessionInList(a.sessionsByH.Peek()[key.HostID], key.SessionID)
						return ok && sess.ParentSessionID == "" && !sidebarBusy(sess, view.Peek().subs[key]) && !slices.Contains(a.sidebarPrefs.Peek().Archived, key)
					}
					shelf.Style(s.Radius(rheaRadiusControl), s.When(over.Get, s.Background(colRowSelected))).OnDragOver(func(key client.SessionKey, inside bool) { over.Set(inside && eligible(key)) }).OnDrop(func(key client.SessionKey, _ myui.Point) {
						over.Set(false)
						if eligible(key) {
							a.placeSession(key, "archived")
						}
					})
				}
				shelf.Children(func() {
					expanded := func() bool { return slices.Contains(a.sidebarPrefs.Get().OpenShelves, id) }
					myui.Dynamic(func() {
						v := view.Get()
						title := sideArchived[v.lang]
						switch id {
						case "working":
							title = sideWorking[v.lang]
						case "sleep":
							title = sideSnoozed[v.lang]
						}
						myui.Column().Style(s.Padding(0, 8), s.Width(s.Fill)).Children(func() {
							sidebarHeading(title, len(rows(v)), expanded, func() {
								a.toggleShelf(id)
							})
						})
					})
					animatedReveal(expanded, false, func() {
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
					}, nil)
				})
			})
		}
		a.sidebarFooterBar()
	})
}

func (a *App) sidebarFooterBar() {
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
		s.Height(42), s.Padding(0, 8), s.Gap(4), s.NoShrink(true),
		s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
	).Children(func() {
		// Left: single Settings icon (keeps Hosts / Agents / Workspaces cleanly inside Settings)
		settingsBtn := myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
			s.Width(28), s.Height(28), s.Radius(rheaRadiusControl), s.NoShrink(true),
			s.Position(s.Relative),
			s.Hover(s.Background(colBarHover)), s.Pressed(s.Background(colBarPressed)),
			s.Cursor(s.CursorPointer),
		).Focusable().Role(myui.RoleButton).
			Label(func() string { return a.str().Settings }).
			Tooltip(func() string { return a.str().Settings }).
			OnClick(func() { a.visitSettings(a.settingsSection.Peek()) })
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
		themeLabel := func() string {
			if a.resolvedDark() {
				return a.str().SwitchToLightMode
			}
			return a.str().SwitchToDarkMode
		}
		themeBtn := myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
			s.Width(28), s.Height(28), s.Radius(rheaRadiusControl), s.NoShrink(true),
			s.Hover(s.Background(colBarHover)), s.Pressed(s.Background(colBarPressed)),
			s.Cursor(s.CursorPointer),
		).Focusable().Role(myui.RoleButton).
			Label(themeLabel).
			Tooltip(themeLabel).
			OnClick(func() {
				if a.resolvedDarkPeek() {
					a.setThemeMode(ThemeLight)
				} else {
					a.setThemeMode(ThemeDark)
				}
			})
		themeBtn.Children(func() {
			myui.Dynamic(func() {
				if a.resolvedDark() {
					glyph(icSun, 14.5, colBarInk)
				} else {
					glyph(icMoon, 14.5, colBarInk)
				}
			})
		})
	})
}

func (a *App) resolvedDark() bool {
	if a.ctx != nil {
		if t := a.ctx.Theme(); t != nil {
			return t.Dark
		}
	}
	return a.themeMode.Get() == ThemeDark
}

func (a *App) resolvedDarkPeek() bool {
	if a.ctx != nil {
		if t := a.ctx.Theme(); t != nil {
			return t.Dark
		}
	}
	return a.themeMode.Peek() == ThemeDark
}

func sidebarActionRow(ic *myui.SVG, label func() string, shortcut string, onClick func()) {
	r := myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
		s.Height(30), s.Padding(0, 9), s.Radius(rheaRadiusControl), s.Gap(8),
		s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
		s.Cursor(s.CursorPointer),
	).Focusable().Role(myui.RoleButton).Label(label).OnClick(onClick)
	r.Children(func() {
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Grow(1), s.MinWidth(0)).Children(func() {
			glyph(ic, 14, colBarInk)
			myui.Text(label).Style(s.FontSize(13), s.When(ic == icPlus, s.FontWeight(s.Medium)), s.TextColor(s.Palette.Text), s.MaxLines(1))
		})
		if shortcut != "" {
			rheaKbd(shortcut, false)
		}
	})
}

var mobileAppIcon = sync.OnceValue(func() *myui.Bitmap {
	bm, err := myui.DecodeBitmapScaled(resources.Icon, 96)
	if err != nil {
		panic(fmt.Errorf("decode embedded Shoal icon: %w", err))
	}
	return bm
})

// mobileHomeView renders Shoal's Rhea mobile home list with floating action capsule.
func (a *App) mobileHomeView() {
	showActions := a.actionSheet(myui.NewSignal(false))

	myui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(colCanvasBg),
	).Children(func() {
		// Unified header strip (all hosts' sessions shown together; host management in Settings)
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.Padding(10, 14, 9, 14), s.NoShrink(true),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
		).Children(func() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
				myui.Image(mobileAppIcon()).Fit(myui.Contain).Style(s.Width(26), s.Height(26), s.Radius(rheaRadiusKeycap), s.NoShrink(true))
				myui.Text("Shoal").Style(s.FontSize(16), s.FontWeight(s.Semibold))
			})

			// Right grouped action pill: [ +  |  ⚙ ]
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2),
				s.Height(34), s.Padding(0, 4), s.Radius(17),
				s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
				s.Shadow(colTabShadow),
			).Children(func() {
				iconBtn(icPlus, func() string { return a.str().NewSession }, func() {
					a.createSession("", "", true)
				})
				iconBtn(icSettings, func() string { return a.str().Settings }, func() {
					a.mobileSettings.Set(true)
				})
			})
		})

		// Clean Rhea mobile session feed (all hosts unified)
		mobileElapsedClock := intervalClock(30 * time.Second)
		myui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			myui.Dynamic(func() {
				hosts := a.hosts.Get()
				sessMap := a.sessionsByH.Get()
				lang := a.lang.Get()
				p := a.sidebarPrefs.Get()
				v := buildSidebar(hosts, a.workspacesByH.Get(), sessMap, p, lang, mobileElapsedClock.Get())
				cp := stringsFor(lang)

				myui.Column().Style(s.Padding(8, 12, 24, 12), s.Gap(2)).Children(func() {
					if len(hosts) == 0 {
						myui.Column().Style(
							s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center),
							s.Padding(64, 18), s.Gap(10),
						).Children(func() {
							emptyMessage(icServer, cp.MobileNoHostsTitle, cp.MobileNoHostsBody)
							quietActionPill(cp.AddRemoteHost, true, func() {
								a.mobileSettings.Set(true)
							})
						})
						return
					}
					groups := v.groups
					for _, shelf := range []struct {
						id, name string
						rows     []client.Session
					}{{"working", sideWorking[lang], v.working}, {"sleep", sideSnoozed[lang], v.sleeping}, {"archived", sideArchived[lang], v.archive}} {
						if len(shelf.rows) > 0 {
							groups = append(groups, sidebarGroup{key: client.SidebarGroupKey{Section: shelf.id}, name: shelf.name, sessions: shelf.rows})
						}
					}
					for _, g := range groups {
						id := g.key.Section
						if id == "working" || id == "sleep" || id == "archived" {
							open := slices.Contains(p.OpenShelves, id)
							sidebarHeading(g.name, len(g.sessions), func() bool { return open }, func() { a.toggleShelf(id) })
							if !open {
								continue
							}
						} else if g.name != "" {
							myui.Text(g.name).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(colTextTertiary), s.Padding(10, 8, 4, 8))
						}
						rows := g.sessions
						if len(rows) == 0 {
							for _, child := range g.children {
								rows = append(rows, child.sessions...)
							}
						}
						for i, sess := range rows {
							sKey := sess.Key()
							h := a.hostByIDPeek(sess.HostID)
							activeSubs := v.subs[sKey]
							effState := sidebarRowStatus(sess, activeSubs, v.needsApproval[sKey])
							ws := a.workspaceFor(h.ID, sess.WorkspaceID)
							wsLabel := ws.Name
							if wsLabel == "" {
								if sess.WorkspaceID != "" && h.ConnState == client.ConnConnected {
									wsLabel = projRemovedLabel[lang]
								} else {
									wsLabel = cp.NoProject
								}
							}
							actions := func() []pickerAction {
								if id == "sleep" {
									return []pickerAction{
										{label: sideWake[lang], run: func() { a.snooze(sess.Key(), time.Time{}) }},
										a.sessionReadAction(sess, lang),
									}
								}
								busy := sidebarBusy(sess, activeSubs) || a.sessionStoppingPeek(sess.Key())
								return append(a.sessionActions(sess, busy, sidebarNeedsUser(sess, v.needsApproval[sess.Key()]), lang),
									pickerAction{}, a.sessionDeleteAction(sess, lang))
							}
							row := myui.Column().Style(
								s.Padding(11, 10), s.Gap(4), s.Radius(rheaRadiusControl),
								s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
								s.Cursor(s.CursorPointer),
							).Focusable().Role(myui.RoleButton).
								Label(fmt.Sprintf("%s · %s · %s", sess.Title, sess.Provider, sessionStatusText(cp, effState))).
								OnClick(func() { a.selectSession(sess.Key(), true) }).
								PopoverMenu(func(m *myui.Menu) {
									styleActionMenu(m)
									actionMenu(m, actions())
								}).OnLongPress(func() { showActions(actions()) })

							row.Children(func() {
								// Line 1: workspace @ host  ...  status / elapsed
								myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
									myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.MinWidth(0), s.Grow(1)).Children(func() {
										if ws.ID != "" {
											projectTile(ws, 14)
										}
										myui.Text(fmt.Sprintf("%s @ %s", wsLabel, h.Name)).Style(
											s.FontSize(12), s.TextColor(colTextTertiary), s.MaxLines(1), s.MinWidth(0), s.Grow(1),
										)
									})
									myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
										if activeSubs > 0 {
											sidebarSubagentBadge(activeSubs)
										}
										if effState != client.SessionIdle {
											myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
												agentStatusIcon(effState, 14)
												col := colAccentTint
												if effState == client.SessionWaitingApproval {
													col = s.Palette.Warning
												} else if effState == client.SessionError {
													col = s.Palette.Danger
												}
												myui.Text(sessionStatusText(cp, effState)).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(col))
											})
										} else {
											myui.Dynamic(func() {
												if a.isUnread(sess) {
													sidebarUnreadDot(lang, displaySessionTitle(cp, sess.Title))
												} else if a.hasDraft(sKey) {
													sidebarDraftBadge(lang)
												} else {
													myui.Text(func() string {
														return formatSessionElapsed(sess, mobileElapsedClock.Get(), a.lang.Get())
													}).Style(s.FontSize(12), s.TextColor(colTextTertiary), s.NoShrink(true))
												}
											})
										}
									})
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
							if i < len(rows)-1 {
								myui.Box().Style(s.Width(s.Fill), s.Height(1), s.Margin(0, 10), s.Background(colHairline))
							}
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

func sidebarDraftBadge(lang Lang) {
	rheaPillBadge(sideDraft[lang], nil, s.Palette.Warning, colWarnWash, s.Palette.Warning.Alpha(0.28))
}

func sidebarUnreadDotLabel(lang Lang, title string) string {
	return sideUnread[lang] + " · " + title
}

func sidebarUnreadDot(lang Lang, title string) {
	myui.Row().Style(
		s.Width(16), s.Height(16), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
	).Role(myui.RoleImage).Label(sidebarUnreadDotLabel(lang, title)).Tooltip(sideUnread[lang]).Children(func() {
		statusDot(colUnreadDot, 7)
	})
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
		s.MinHeight(pickerDimension(pickerRowHeight, 60)), s.Padding(7, 10), s.Radius(rheaRadiusControl), s.Gap(10), selectableRow(checked), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer),
	).Focusable().Role(myui.RoleButton).Label(title).OnClick(onClick)
	r.Children(func() {
		myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			myui.Text(title).Style(s.FontSize(13), s.FontWeight(s.Medium), s.MaxLines(1))
			if subtitle != "" {
				myui.Text(subtitle).Style(s.FontSize(12), s.TextColor(colTextTertiary), s.MaxLines(2))
			}
		})
		if checked {
			glyph(icCheck, 14, colBarInk)
		}
	})
}

func (a *App) startSessionRename(key client.SessionKey, currentTitle string) {
	a.sessionRenameDraft.Set(currentTitle)
	a.sessionRenameFresh = true
	a.sessionRenaming.Set(key)
}

func (a *App) clearSessionRename(key client.SessionKey) {
	cur := a.sessionRenaming.Peek()
	if cur == (client.SessionKey{}) {
		return
	}
	if key == (client.SessionKey{}) || cur == key {
		a.sessionRenaming.Set(client.SessionKey{})
		a.sessionRenameFresh = false
	}
}

func (a *App) sessionTitleEditor(renamer sessionRenamer, key client.SessionKey, original string) {
	unmounted := false
	myui.OnCleanup(func() { unmounted = true })
	finish := func(keep bool) {
		if a.sessionRenaming.Peek() != key {
			return
		}
		a.sessionRenaming.Set(client.SessionKey{})
		a.sessionRenameFresh = false
		value := strings.TrimSpace(a.sessionRenameDraft.Peek())
		if !keep || value == "" || value == original {
			return
		}
		a.renameSession(renamer, key, value)
	}
	field := myui.TextInputBase(a.sessionRenameDraft).OnSubmit(func() { finish(true) }).OnTextKey(func(k myui.TextKey) bool {
		if k.Key != myui.KeyEscape {
			return false
		}
		finish(false)
		return true
	})
	field.Label(a.strPeek().FieldName).AutoFocus().OnFocus(func(on bool) {
		if on {
			if a.sessionRenameFresh {
				a.sessionRenameFresh = false
				field.SetTextSelection(0, len([]rune(a.sessionRenameDraft.Peek())))
			}
		} else if !unmounted && field.Valid() {
			finish(true)
		}
	}).Style(
		s.Width(s.Fill), s.Height(20), s.Padding(0), s.BorderWidth(0),
		s.Background(s.Transparent), s.FontSize(13), s.FontWeight(s.Medium),
		s.TextColor(s.Palette.Text),
	)
}

func (a *App) startSectionEdit(host, name string) {
	a.sectionEditName.Set(name)
	a.sectionEditFresh = true
	a.sectionEditing.Set(sectionKey(host, name))
}

func sectionKey(host, name string) client.SidebarGroupKey {
	return client.SidebarGroupKey{Host: host, Section: "custom:" + name}
}

func sectionIndex(sections []client.SidebarSection, host, name string) int {
	return slices.IndexFunc(sections, func(sec client.SidebarSection) bool { return sec.Host == host && sec.Name == name })
}

func (a *App) createSidebarSection() {
	host := a.chatTargetHostPeek().ID
	if host == "" {
		a.setClientErr(client.ErrHostNotFound)
		return
	}
	p := a.sidebarPrefs.Peek()
	base := [2]string{"新建分区", "New section"}[a.lang.Peek()]
	name := base
	for n := 2; sectionIndex(p.Sections, host, name) >= 0; n++ {
		name = fmt.Sprintf("%s %d", base, n)
	}
	p.Sections = append(slices.Clone(p.Sections), client.SidebarSection{Name: name, Host: host})
	a.sidebarOpen.Set(true)
	a.startSectionEdit(host, name)
	a.saveSidebar(p)
}

func (a *App) sectionEditor(g sidebarGroup) {
	unmounted := false
	myui.OnCleanup(func() { unmounted = true })
	finish := func(keep bool) {
		if a.sectionEditing.Peek() != g.key {
			return
		}
		a.sectionEditing.Set(client.SidebarGroupKey{})
		a.sectionEditFresh = false
		value := strings.TrimSpace(a.sectionEditName.Peek())
		if !keep || value == "" || value == g.name {
			return
		}
		p := a.sidebarPrefs.Peek()
		if sectionIndex(p.Sections, g.key.Host, value) >= 0 {
			a.notifyToast(sideSectionAlreadyExists[a.lang.Peek()], "error")
			return
		}
		i := sectionIndex(p.Sections, g.key.Host, g.name)
		if i < 0 {
			return
		}
		p.Sections = slices.Clone(p.Sections)
		p.Sections[i].Name = value
		if j := slices.Index(p.Folded, g.key); j >= 0 {
			p.Folded = slices.Clone(p.Folded)
			p.Folded[j] = sectionKey(g.key.Host, value)
		}
		a.saveSidebar(p)
	}
	field := myui.TextInput(a.sectionEditName).OnSubmit(func() { finish(true) }).OnTextKey(func(k myui.TextKey) bool {
		if k.Key != myui.KeyEscape {
			return false
		}
		finish(false)
		return true
	})
	field.Label(a.strPeek().FieldName).AutoFocus().OnFocus(func(on bool) {
		if on {
			if a.sectionEditFresh {
				a.sectionEditFresh = false
				field.SetTextSelection(0, len([]rune(a.sectionEditName.Peek())))
			}
		} else if !unmounted && field.Valid() {
			finish(true)
		}
	}).Style(s.Width(s.Fill), s.Height(30), s.Padding(0, 8), s.Radius(rheaRadiusControl), s.FontSize(13), s.Background(colSurfaceSubtle))
}

func sidebarHeading(title string, count int, open func() bool, toggle func()) {
	myui.Row().Style(s.Width(s.Fill), s.Height(24), s.Align(s.Center), s.Padding(0, 8), s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Label(title).OnClick(toggle).Children(func() {
		myui.Text(title).Style(s.Grow(1), s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
		myui.Show(func() bool { return !open() }, func() { myui.Text(fmt.Sprint(count)).Style(s.FontSize(11), s.TextColor(colTextSecondary)) })
	})
}

func sidebarTween(on func() bool, duration time.Duration) *myui.Animated {
	return myui.AnimateTo(func() float32 {
		if on() {
			return 1
		}
		return 0
	}, myui.Animation{Duration: duration, Ease: myui.CubicBezier(1.0/3, 1, 2.0/3, 1)})
}

func animatedReveal(open func() bool, together bool, body, closed func()) {
	initial := float32(0)
	if myui.Untrack(open) {
		initial = 1
	}
	height := myui.NewAnimated(initial, myui.Animation{})
	opacity := myui.NewAnimated(initial, myui.Animation{})
	myui.Watch(open, func(on, _ bool) {
		target := float32(0)
		h := myui.Animation{Duration: 240 * time.Millisecond, Delay: 90 * time.Millisecond, Ease: myui.CubicBezier(1.0/3, 1, 2.0/3, 1)}
		o := myui.Animation{Duration: 90 * time.Millisecond}
		if on {
			target = 1
			h.Duration = 260 * time.Millisecond
			h.Delay = 0
			o.Duration = 180 * time.Millisecond
			o.Delay = 140 * time.Millisecond
		}
		if together {
			h.Delay = 0
			o.Duration = h.Duration
			o.Delay = 0
		}
		o.Ease = myui.CubicBezier(1.0/3, 1, 2.0/3, 1)
		height.Animate(target, h)
		opacity.Animate(target, o)
	})
	present := myui.NewMemo(func() bool { return open() || !height.Settled() || height.Get() > 0 })
	myui.Dynamic(func() {
		if !present.Get() {
			if closed != nil {
				closed()
			}
			return
		}
		outer := myui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Opacity(opacity.Get))
		var innerSize myui.Reader[myui.Size]
		outer.Children(func() {
			inner := myui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(2))
			inner.Children(body)
			innerSize = inner.Size()
		})
		outer.Style(s.Dynamic(func() s.Attr {
			if height.Get() >= 1 {
				return s.Of()
			}
			return s.Of(s.Overflow(s.Clip), s.Height(innerSize.Get().Height*height.Get()))
		}))
	})
}

func (a *App) toggleShelf(id string) {
	p := a.sidebarPrefs.Peek()
	if slices.Contains(p.OpenShelves, id) {
		p.OpenShelves = withoutKey(p.OpenShelves, id)
	} else {
		p.OpenShelves = append(slices.Clone(p.OpenShelves), id)
	}
	a.saveSidebar(p)
}
