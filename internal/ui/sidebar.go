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
	sidebarTreeFunc(el, pad, func() bool { return last })
}

func sidebarTreeFunc(el myui.Element, pad float32, isLast func() bool) {
	el.DrawOver(func(p *myui.Painter, r myui.Rect) {
		x, y := r.X+pad-14, r.Y+r.H/2
		var line myui.Path
		line.MoveTo(x, r.Y-1).LineTo(x, y-6)
		line.QuadTo(x, y, x+6, y).LineTo(x+10, y)
		if isLast == nil || !isLast() {
			line.MoveTo(x, y-6).LineTo(x, r.Y+r.H+1)
		}
		p.StrokePath(&line, 1, colHairline)
	})
}

func sidebarTreeTrunkFunc(el myui.Element, pad float32, isLast func() bool) {
	el.DrawOver(func(p *myui.Painter, r myui.Rect) {
		if r.H <= 0 || (isLast != nil && isLast()) {
			return
		}
		x := r.X + pad - 14
		var line myui.Path
		line.MoveTo(x, r.Y-1).LineTo(x, r.Y+r.H+1)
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

func (a *App) noHover() bool {
	return a.ctx != nil && a.ctx.Preferences().NoHover
}

func (a *App) sidebarGroupHeader(g sidebarGroupLayout, ws client.Workspace, prefs client.SidebarPrefs, counts myui.Reader[groupCounts], folded bool, depth int, isLast func() bool) {
	pad := float32(5 + depth*21)
	if strings.HasPrefix(g.key.Section, "custom:") && a.sectionEditing.Get() == g.key {
		a.sectionEditor(g.key, g.name)
		return
	}
	displayName := g.name
	removedProject := g.key.Section == "" && g.key.Workspace != "" && ws.ID == ""
	if removedProject {
		displayName = projRemovedLabel[a.lang.Peek()]
	}
	over := myui.NewSignal(false)
	row := menuTriggerRow().Style(
		s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Padding(0, 4, 0, pad), s.Radius(rheaRadiusControl),
		s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer),
		s.Dynamic(func() s.Attr {
			if a.noHover() {
				return s.Height(40)
			}
			return s.Height(30)
		}),
	).Focusable().Role(myui.RoleButton).Expanded(!folded).Label(displayName).OnHover(over.Set).OnClick(func() { a.toggleFold(g.key, !folded) })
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
		sidebarTreeFunc(row, pad, isLast)
	}
	row.Children(func() {
		if g.key.Section == "device" {
			myui.Box().Style(s.Width(16), s.Height(16), s.Radius(rheaRadiusKeycap), s.Align(s.Center), s.Justify(s.Center), s.Background(colRowSelected)).Children(func() { glyph(icLaptop, 12, colTextSecondary) })
		} else if g.key.Section == "pinned" {
			glyph(icPin, 16, colTextSecondary)
		} else if strings.HasPrefix(g.key.Section, "custom:") {
			myui.Box().Style(s.Width(16), s.Height(16), s.Radius(rheaRadiusKeycap), s.Align(s.Center), s.Justify(s.Center), s.Background(colRowSelected), s.NoShrink(true)).Children(func() { glyph(icProjLayers, 10.5, colTextSecondary) })
		} else {
			sidebarProjectIcon(prefs, ws)
		}
		newSession := g.key.Section == "" && !removedProject
		revealed := hoverFocusReveal(row, over.Get, nil)
		myui.Text(displayName).Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.MaxLines(1), s.MinWidth(0), s.Dynamic(func() s.Attr {
			// Beside a text summary the name keeps its width up to half the header, so the
			// summary yields first; alone, in NoHover (compact dots), or under hover/focus
			// as the summary gives way to the "+", it takes the remaining room.
			if !a.noHover() && counts.Get() != (groupCounts{}) && !(newSession && revealed()) {
				return s.Of(s.NoShrink(true), s.MaxWidth(s.Percent(50)))
			}
			return s.Grow(1)
		}))
		var actionFade *myui.Animated
		if newSession {
			actionFade = sidebarTween(revealed, sidebarHoverMotion.Duration)
		}
		groupSummaryView(row, counts, actionFade, revealed, a.noHover, a.lang.Peek())
		if newSession {
			label := a.strPeek().NewSession + " · " + displayName
			hitTarget(label, func() {
				if folded {
					a.toggleFold(g.key, false)
				}
				if g.key.Workspace == "" {
					a.draftWithoutProject(g.key.Host, false)
				} else {
					a.createSession(g.key.Host, g.key.Workspace, false)
				}
			}, func() {
				myui.Row().Style(
					s.Width(22), s.Height(22), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				).Children(func() {
					glyph(icPlus, 15, colBarInk)
				})
			}).Tooltip(label).Style(
				s.Dynamic(func() s.Attr {
					if a.noHover() {
						return s.Of(s.Width(36), s.Height(36), s.Radius(rheaRadiusControl))
					}
					return s.Of(s.Width(minTargetSize), s.Height(minTargetSize), s.Radius(rheaRadiusControl))
				}),
				s.Opacity(func() float32 {
					if a.noHover() {
						return 1
					}
					return actionFade.Get()
				}),
				s.FocusVisible(s.Opacity(1)),
			)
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
// Where the header has a "+" that appears on hover, the summary gives way to it;
// under NoHover, compact dots stay visible beside the persistent "+".
func groupSummaryView(row myui.Element, counts myui.Reader[groupCounts], actionFade *myui.Animated, over func() bool, noHover func() bool, lang Lang) {
	width := row.Size()
	narrow := myui.NewMemo(func() bool { return width.Get().Width > 0 && width.Get().Width < sidebarSummaryNarrowWidth })
	myui.Dynamic(func() {
		c := counts.Get()
		if c == (groupCounts{}) {
			return
		}
		touch := noHover()
		dots := narrow.Get() || touch
		if touch && c.needs == 0 && c.unread == 0 {
			return
		}
		attrs := []s.Attr{s.Grow(1), s.MinWidth(0), s.Justify(s.End), s.Align(s.Center), s.Gap(4)}
		if touch {
			attrs = []s.Attr{s.NoShrink(true), s.Justify(s.End), s.Align(s.Center), s.Gap(4)}
		} else if actionFade != nil {
			attrs = append(attrs,
				s.Collapse(over),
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

func sidebarSessionRowHeight(expanded float32, noHover bool) float32 {
	h := 30 + 16*expanded
	if noHover {
		return max(h, 44)
	}
	return h
}

// Keep the gap inside the drop target so moving a row never uncovers the pointer.
func sidebarDropGap(target myui.Element, expanded *myui.Animated, noHover func() bool, direction func(client.SessionKey) int) {
	gap := myui.NewAnimated(0, myui.Animation{})
	target.OnDragOver(func(source client.SessionKey, over bool) {
		var to float32
		if over {
			to = (sidebarSessionRowHeight(expanded.Peek(), myui.Untrack(noHover)) + 2) * float32(direction(source))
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

	// Keep per-session sidebar signals synced even when callers mutate a.sessionsByH directly.
	lastObservedSyncGen := a.sidebarSessionsSyncGen
	var sessionsRev uint64
	myui.Watch(func() uint64 {
		_ = a.sessionsByH.Get()
		sessionsRev++
		return sessionsRev
	}, func(_, _ uint64) {
		if a.sidebarSessionsSyncGen != lastObservedSyncGen {
			lastObservedSyncGen = a.sidebarSessionsSyncGen
			return
		}
		a.syncAllSidebarSessions(a.sessionsByH.Peek())
	})

	myui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(colShellBg),
	).Children(func() {
		// Compact Rhea sidebar top actions with keyboard shortcut chips.

		myui.Column().Style(s.Padding(6, 6, 14, 6), s.Gap(2), s.NoShrink(true)).Children(func() {
			sidebarActionRow(icPlus, func() string { return sideNewChat[a.lang.Get()] }, func() string { return a.effectiveShortcutKeycaps(shortcutNewSession) }, func() { a.createSession("", "", false) })
			sidebarActionRow(icSearch, func() string { return a.str().Search }, func() string { return a.effectiveShortcutKeycaps(shortcutSearch) }, a.openSearchPalette)
			sidebarActionRow(icPull, func() string { return sidePullRequests[a.lang.Get()] }, nil, func() {
				a.openProjectReviews()
			})
			myui.Show(func() bool { return len(a.workspacesByH.Get()[a.chatTargetHost().ID]) == 0 }, func() {
				sidebarActionRow(icFolderPlus, func() string { return a.str().AddProject }, func() string { return a.effectiveShortcutKeycaps(shortcutAddProject) }, func() { a.openProjectPicker("", true, false) })
			})
		})
		// Unified session feed across all hosts (T3-style: no sidebar host switcher; host management lives in Settings)
		selectedKey := myui.NewMemo(func() client.SessionKey {
			if a.settingsOpen.Get() {
				return client.SessionKey{}
			}
			focused := a.focusedConversation()
			curKey := focused.activeKey.Get()
			if parentID := focused.activeSess.Get().ParentSessionID; parentID != "" && curKey.HostID != "" {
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
		layout := myui.NewMemoFunc(func() sidebarLayout {
			p := listPrefs.Get()
			v := buildSidebar(a.hosts.Get(), a.workspacesByH.Get(), a.sessionsByH.Get(), p, a.lang.Get(), time.Now())
			v.slideDuration = 180 * time.Millisecond
			if !slices.Equal(previous.Pinned, p.Pinned) || !reflect.DeepEqual(previous.Sections, p.Sections) {
				v.slideDuration = 150 * time.Millisecond
			}
			previous = p
			return toSidebarLayout(v)
		}, sidebarLayoutEqual)
		archiveDrag := myui.NewSignal(false)
		render := func(sKey client.SessionKey, section string, depth int, isLast func() bool) {
			rowData := a.sidebarSessionSignal(sKey)
			hover := myui.NewSignal(false)
			editing := myui.NewMemo(func() bool { return canRename && a.sessionRenaming.Get() == sKey })
			pad := 8 + float32(depth)*21
			rowProvider := myui.NewMemo(func() client.Provider { return rowData.Get().session.Provider })
			wsMemo := myui.NewMemo(func() client.Workspace {
				d := rowData.Get().session
				return a.workspaceFor(d.HostID, d.WorkspaceID)
			})
			looseMemo := myui.NewMemo(func() bool {
				prefs := listPrefs.Get()
				return section != "" || prefs.Recent || (prefs.SkipProject && prefs.HideDevice)
			})
			row := menuTriggerRow().Style(
				myui.Animate(&myui.Transition{Position: true, Match: sidebarMatch(sKey), Animation: myui.Animation{Duration: layout.Peek().slideDuration, Ease: myui.CubicBezier(.25, .1, .25, 1)}}),
				s.Dynamic(func() s.Attr {
					touch := a.noHover()
					rowHeight := sidebarSessionRowHeight(expanded.Get(), touch)
					rightPad := float32(8)
					if touch {
						rightPad = 4
					}
					return s.Of(s.Width(s.Fill), s.Height(rowHeight), s.Padding(0, rightPad, 0, pad), s.Radius(rheaRadiusControl), s.Align(s.Center), s.Gap(7), selectableRow(selectedKey.Get() == sKey), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer))
				}),
			).Focusable().Role(myui.RoleButton).Label(func() string {
				d := rowData.Get()
				cp := a.str()
				effState := sidebarRowStatus(d.session, d.subs, d.needsApproval)
				return fmt.Sprintf("%s · %s · %s", displaySessionTitle(cp, d.session.Title), d.session.Provider, sessionStatusText(cp, effState))
			}).DragFrom(func() any {
				if a.sessionRenaming.Peek() == sKey {
					return nil
				}
				return sKey
			}).OnDragging(func(on bool) {
				d := rowData.Peek()
				busy := sidebarBusy(d.session, d.subs) || a.sessionBusyPeek(sKey)
				archiveDrag.Set(on && !busy && section != "archived")
			}).OnHover(hover.Set).OnClick(func() {
				if a.sessionRenaming.Peek() == sKey {
					return
				}
				// A standalone child also highlights its parent; compare the actual session.
				if a.focusedConversationPeek().activeKey.Peek() == sKey && !a.settingsOpen.Peek() {
					return
				}
				a.selectSessionInFocusedPane(sKey, false)
			}).PopoverMenu(func(m *myui.Menu) {
				styleActionMenu(m)
				d := rowData.Peek()
				sess := d.session
				lang := a.lang.Peek()
				cp := stringsFor(lang)
				_, deleting := a.deletingSignal.Peek()[sKey]
				stopping := a.sessionStoppingPeek(sKey)
				busy := sidebarBusy(sess, d.subs) || deleting || stopping
				needsUser := sidebarNeedsUser(sess, d.needsApproval)
				if a.ctx == nil || classifyWidth(a.ctx.Size().Peek().Width) == layoutDesktop {
					atMax := splitLeafCount(a.splitRoot.Peek()) >= maxSplitPanes
					m.Item(splitOpenRightCopy[lang]).Icon(sidebarIcons[icSplitRight]).Disabled(atMax || deleting).OnClick(func() {
						a.openSessionInSplit(sKey, client.SplitRow)
					})
					m.Item(splitOpenBelowCopy[lang]).Icon(sidebarIcons[icSplitDown]).Disabled(atMax || deleting).OnClick(func() {
						a.openSessionInSplit(sKey, client.SplitCol)
					})
					m.Separator()
				}
				if canRename {
					m.Item(cp.RenameHost).Icon(sidebarIcons[icPencil]).OnClick(func() { a.startSessionRename(sKey, sess.Title) })
				}
				if section == "sleep" {
					m.Item(sideWake[lang]).OnClick(func() { a.snooze(sKey, time.Time{}) })
					actionMenu(m, []pickerAction{a.sessionReadAction(sess, lang)})
				} else {
					actionMenu(m, a.sessionActions(sess, busy, needsUser, lang))
				}
				m.Item(sideDelete[lang]).Icon(sidebarIcons[icTrash]).Danger().Disabled(deleting || stopping).OnClick(func() {
					copySess := sess
					a.deleteConfirm.Set(&copySess)
				})
			})
			if canRename {
				row.OnPointer(func(e myui.PointerEvent) {
					if e.Kind == myui.PointerRelease && e.Button == 0 && e.Clicks == 2 && e.Mods&myui.Shift == 0 && a.sessionRenaming.Peek() != sKey {
						a.startSessionRename(sKey, rowData.Peek().session.Title)
					}
				})
			}

			if depth > 0 {
				sidebarTreeFunc(row, pad, isLast)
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
					prov := rowProvider.Get()
					myui.Row().Style(s.Overflow(s.Clip), s.NoShrink(true), s.Dynamic(func() s.Attr {
						return s.Of(s.Width(14*provider.Get()), s.Margin(0, 6*(provider.Get()-1), 0, 0), s.Opacity(provider.Get()))
					})).Children(func() {
						agentMark(prov, 14)
					})
				})
				myui.Dynamic(func() {
					prefs := listPrefs.Get()
					loose := looseMemo.Get()
					ws := wsMemo.Get()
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
				})
				myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
					myui.Dynamic(func() {
						if !editing.Get() {
							myui.Text(func() string {
								return displaySessionTitle(a.str(), rowData.Get().session.Title)
							}).Style(s.Dynamic(func() s.Attr {
								return s.Of(s.FontSize(13), s.FontWeight(s.Regular), s.TextColor(s.Palette.Text), s.MaxLines(1), s.When(selectedKey.Get() == sKey, s.FontWeight(s.Medium)))
							}))
							return
						}
						a.sessionTitleEditor(renamer, sKey, rowData.Peek().session.Title)
					})
					myui.Dynamic(func() {
						if !detailsMounted.Get() {
							return
						}
						prefs := listPrefs.Get()
						loose := looseMemo.Get()
						ws := wsMemo.Get()
						d := rowData.Get().session
						hostName := layout.Get().names[d.HostID]
						if hostName == "" {
							hostName = a.hostByIDPeek(d.HostID).Name
						}
						details := make([]string, 0, 4)
						if ws.Name != "" && !prefs.HideProject {
							details = append(details, ws.Name)
						}
						if worktreeSetupRunning(d) {
							details = append(details, wtSetupSidebarSubtitle[a.lang.Get()])
						} else {
							if !prefs.HideLocation {
								details = append(details, hostName)
							}
							if !prefs.HideBranch && d.Branch != "" {
								details = append(details, d.Branch)
							}
						}
						detailsText := strings.Join(details, " · ")
						myui.Row().Style(s.Gap(4), s.Align(s.Center), s.Dynamic(func() s.Attr { return s.Of(s.Opacity(expanded.Get()), s.Height(15*expanded.Get())) })).Children(func() {
							if loose && ws.ID != "" && !prefs.HideProject {
								projectTile(ws, 14)
							}
							myui.Text(detailsText).Style(s.FontSize(11), s.TextColor(colTextTertiary), s.MaxLines(1), s.MinWidth(0))
						})
					})
				})
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
					myui.DynamicOn(func() int { return rowData.Get().subs }, func(subs int) {
						if subs > 0 {
							sidebarSubagentBadge(subs)
						}
					})
					myui.Dynamic(func() {
						if info := a.sidebarJourneySignal(sKey).Get(); info.kind != sideMarkNone {
							renderSidebarJourneyMark(info)
						}
					})
					archiveRevealed := hoverFocusReveal(row, hover.Get, nil)
					myui.Dynamic(func() {
						d := rowData.Get()
						sess := d.session
						lang := a.lang.Get()
						cp := stringsFor(lang)
						deleting := a.sessionDeletePending(sKey)
						touch := a.noHover()
						canArchive := !deleting && !a.sessionStopping(sKey) && section != "sleep" && !editing.Get()
						renderArchiveBtn := func(visualSize, targetSize, radius float32, extra ...s.Attr) {
							tip := sideArchive[lang]
							onClick := func() { a.archiveSession(rowData.Peek().session) }
							if section == "archived" {
								tip = sideUnarchive[lang]
								onClick = func() { a.placeSession(sKey, "") }
							}
							label := tip + " · " + displaySessionTitle(cp, sess.Title)
							attrs := []s.Attr{s.Width(targetSize), s.Height(targetSize), s.Radius(radius)}
							attrs = append(attrs, extra...)
							hitTarget(label, onClick, func() {
								myui.Row().Style(
									s.Width(visualSize), s.Height(visualSize), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
								).Children(func() {
									glyph(icArchive, 15, colBarInk)
								})
							}).Tooltip(tip).Style(attrs...)
						}
						if deleting {
							myui.Text(sideDeleting[lang]).Style(s.FontSize(11), s.TextColor(colTextTertiary), s.NoShrink(true))
							return
						}
						effState := sidebarRowStatus(sess, d.subs, d.needsApproval)
						statusText, statusState := a.sidebarRowTooltipStatus(sKey, effState, cp, lang)
						liveSummary, liveRetry, liveCompacting := sidebarSessionLiveSummary(sess, lang)
						renderStatus := func() {
							switch {
							case effState == client.SessionRunning && liveRetry:
								shortRetry := sidebarRetryShortLabel(sess.ModelRetry, lang)
								myui.Row().Style(
									s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4),
									s.Padding(2, 6), s.Radius(rheaRadiusKeycap),
									s.Background(colWarnWash), s.BorderWidth(1), s.BorderColor(s.Palette.Warning.Alpha(0.22)),
									s.NoShrink(true),
								).Tooltip(liveSummary).Children(func() {
									glyph(icAlert, 11.5, s.Palette.Warning)
									myui.Text(shortRetry).Style(
										s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(s.Palette.Warning), s.NoWrap(true),
									)
								})
							case effState == client.SessionRunning && liveCompacting:
								myui.Row().Style(
									s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.NoShrink(true),
								).Tooltip(liveSummary).Children(func() {
									agentStatusIcon(client.SessionRunning, 13)
									myui.Text(liveSummary).Style(
										s.FontSize(11), s.TextColor(colTextSecondary), s.NoWrap(true),
									)
								})
							case statusState != client.SessionIdle:
								myui.Row().Style(s.Width(16), s.Height(16), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
									Tooltip(statusText).
									Children(func() {
										agentStatusIcon(statusState, 14)
									})
							case a.isUnread(sess):
								sidebarUnreadDot(lang, displaySessionTitle(cp, sess.Title))
							case !editing.Get() && a.hasDraft(sKey):
								sidebarDraftBadge(lang)
							default:
								myui.Text(func() string {
									return formatSessionElapsed(rowData.Get().session, elapsedClock.Get(), a.lang.Get())
								}).Style(s.FontSize(11), s.TextColor(colTextTertiary), s.NoShrink(true))
							}
						}
						if !touch && canArchive {
							myui.Row().Style(
								s.Position(s.Relative), s.Height(minTargetSize), s.Align(s.Center), s.Justify(s.End), s.NoShrink(true),
								s.MinWidth(func() float32 {
									if archiveRevealed() {
										return minTargetSize
									}
									return 0
								}),
							).Children(func() {
								myui.Row().Style(
									s.Align(s.Center), s.Justify(s.End), s.NoShrink(true),
									hoverFadeMotion(),
									s.Opacity(func() float32 {
										if archiveRevealed() {
											return 0
										}
										return 1
									}),
								).Children(renderStatus)
								renderArchiveBtn(20, minTargetSize, rheaRadiusKeycap, s.Position(s.Absolute), s.Right(0), s.Top(0), focusRevealOpacity(archiveRevealed))
							})
							return
						}
						renderStatus()
						if touch && canArchive {
							renderArchiveBtn(36, 36, rheaRadiusControl)
						}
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
				d := rowData.Peek().session
				ws := a.workspaceForPeek(d.HostID, d.WorkspaceID)
				host := a.hostByIDPeek(d.HostID)
				a.sessionCard(panel, d, ws, host, elapsedClock.Get)
			}, myui.PreviewCardOptions{Placement: myui.Placement{Side: myui.SideRight, Offset: 8}})
		}
		sectionSlot := func(gk client.SidebarGroupKey, groupMemo *myui.Memo[sidebarGroupLayout], body func()) {
			sectionName := strings.TrimPrefix(gk.Section, "custom:")
			slot := myui.Column().Style(s.Width(s.Fill), s.NoShrink(true)).OnDrop(func(key client.SessionKey, _ myui.Point) {
				if gk.Host == key.HostID {
					a.assignSection(key, sectionName)
				}
			})
			sidebarDropGap(slot, expanded, a.noHover, func(source client.SessionKey) int {
				if source.HostID != gk.Host || slices.Contains(groupMemo.Peek().sessions, source) {
					return 0
				}
				return 1
			})
			slot.Children(body)
		}
		renderRows := func(keys *myui.Memo[[]client.SessionKey], gk client.SidebarGroupKey, groupMemo *myui.Memo[sidebarGroupLayout], section string, depth int) {
			myui.For(keys.Get, func(k client.SessionKey) client.SessionKey { return k }, func(sKey client.SessionKey) {
				isLast := func() bool {
					list := keys.Peek()
					return len(list) > 0 && list[len(list)-1] == sKey
				}
				drawRow := func() { render(sKey, section, depth, isLast) }
				if strings.HasPrefix(section, "custom:") {
					sectionSlot(gk, groupMemo, drawRow)
					return
				}
				if section != "pinned" {
					drawRow()
					return
				}
				slot := myui.Column().Style(
					s.Width(s.Fill), s.NoShrink(true),
					myui.Animate(&myui.Transition{Position: true, Animation: myui.Animation{Duration: 150 * time.Millisecond, Ease: myui.CubicBezier(.25, .1, .25, 1)}}),
				).OnDrop(func(source client.SessionKey, _ myui.Point) {
					if source.HostID != sKey.HostID && !slices.Contains(a.sidebarPrefs.Peek().Pinned, source) {
						a.placeSession(source, "pinned")
						return
					}
					a.movePin(source, sKey)
				})
				sidebarDropGap(slot, expanded, a.noHover, func(source client.SessionKey) int {
					if source == sKey || source.HostID != sKey.HostID {
						return 0
					}
					pinned := a.sidebarPrefs.Peek().Pinned
					if from := slices.Index(pinned, source); from >= 0 && from < slices.Index(pinned, sKey) {
						return 1
					}
					return -1
				})
				slot.Children(drawRow)
			})
		}
		var drawGroup func(*myui.Memo[sidebarGroupLayout], client.SidebarGroupKey, int, func() bool)
		drawGroup = func(groupMemo *myui.Memo[sidebarGroupLayout], gk client.SidebarGroupKey, depth int, isLast func() bool) {
			section := gk.Section
			if section == "device" {
				section = ""
			}
			sessionKeys := myui.NewMemoFunc(func() []client.SessionKey {
				return groupMemo.Get().sessions
			}, slices.Equal[[]client.SessionKey])
			if gk == (client.SidebarGroupKey{}) {
				renderRows(sessionKeys, gk, groupMemo, section, depth)
				return
			}
			open := myui.NewMemo(func() bool { return !slices.Contains(a.sidebarPrefs.Get().Folded, gk) })
			counts := myui.NewMemo(func() groupCounts {
				// A device header nested under a project repeats the project's sessions,
				// and an expanded device header with project children delegates counts to those projects.
				if gk.Section == "device" && (depth > 0 || (open.Get() && len(groupMemo.Get().children) > 0)) {
					return groupCounts{}
				}
				return a.groupSummaryKeys(sessionKeys.Get())
			})
			header := func() {
				myui.Dynamic(func() {
					g := groupMemo.Get()
					l := layout.Get()
					a.sidebarGroupHeader(g, l.ws[gk], l.prefs, counts, !open.Get(), depth, isLast)
				})
			}
			if strings.HasPrefix(gk.Section, "custom:") {
				sectionSlot(gk, groupMemo, header)
			} else {
				header()
			}
			childKeys := myui.NewMemoFunc(func() []client.SidebarGroupKey {
				children := groupMemo.Get().children
				if len(children) == 0 {
					return nil
				}
				out := make([]client.SidebarGroupKey, len(children))
				for i, c := range children {
					out[i] = c.key
				}
				return out
			}, slices.Equal[[]client.SidebarGroupKey])
			activeKeys := myui.NewMemoFunc(func() []client.SessionKey {
				if listPrefs.Get().HideActive {
					return nil
				}
				keys := sessionKeys.Get()
				var active []client.SessionKey
				for _, k := range keys {
					d := a.sidebarSessionSignal(k).Get()
					if sidebarBusy(d.session, d.subs) {
						active = append(active, k)
					}
				}
				return active
			}, slices.Equal[[]client.SessionKey])
			revealBody := func() {
				animatedReveal(open.Get, false, func() {
					myui.Show(func() bool { return len(childKeys.Get()) == 0 }, func() {
						if strings.HasPrefix(gk.Section, "custom:") {
							myui.Show(func() bool { return len(sessionKeys.Get()) == 0 }, func() {
								myui.Row().Style(s.Width(s.Fill), s.Height(40), s.NoShrink(true), s.Padding(0, 8), s.Align(s.Center)).Children(func() {
									myui.Text(func() string { return sideDropSessions[a.lang.Get()] }).Style(s.FontSize(12), s.TextColor(colTextTertiary))
								})
							})
						}
						renderRows(sessionKeys, gk, groupMemo, section, depth+1)
					}, func() {
						myui.For(childKeys.Get, func(k client.SidebarGroupKey) client.SidebarGroupKey { return k }, func(ck client.SidebarGroupKey) {
							childMemo := myui.NewMemoFunc(func() sidebarGroupLayout {
								g, _ := findGroupLayout(groupMemo.Get().children, ck)
								return g
							}, sidebarGroupLayoutEqual)
							childLast := func() bool {
								list := childKeys.Peek()
								return len(list) > 0 && list[len(list)-1] == ck
							}
							drawGroup(childMemo, ck, depth+1, childLast)
						})
					})
				}, func() {
					renderRows(activeKeys, gk, groupMemo, section, depth+1)
				})
			}
			if depth > 0 {
				branch := myui.Column().Style(s.Width(s.Fill), s.NoShrink(true))
				sidebarTreeTrunkFunc(branch, float32(5+depth*21), isLast)
				branch.Children(revealBody)
			} else {
				revealBody()
			}
		}
		topGroupKeys := myui.NewMemoFunc(func() []client.SidebarGroupKey {
			groups := layout.Get().topGroups
			if len(groups) == 0 {
				return nil
			}
			out := make([]client.SidebarGroupKey, len(groups))
			for i, g := range groups {
				out[i] = g.key
			}
			return out
		}, slices.Equal[[]client.SidebarGroupKey])
		mainGroupKeys := myui.NewMemoFunc(func() []client.SidebarGroupKey {
			groups := layout.Get().mainGroups
			if len(groups) == 0 {
				return nil
			}
			out := make([]client.SidebarGroupKey, len(groups))
			for i, g := range groups {
				out[i] = g.key
			}
			return out
		}, slices.Equal[[]client.SidebarGroupKey])
		type mainHeadingInfo struct {
			id    string
			title string
			count int
		}
		mainHeading := myui.NewMemo(func() mainHeadingInfo {
			l := layout.Get()
			id := sidebarMainHeadingID(l.prefs)
			title := sideProjects[l.lang]
			switch id {
			case "activity":
				title = sideActivity[l.lang]
			case "sessions":
				title = [2]string{"会话", "Sessions"}[l.lang]
			case "devices":
				title = [2]string{"设备", "Devices"}[l.lang]
			}
			count := len(l.mainGroups)
			if count == 1 && l.mainGroups[0].name == "" {
				count = len(l.mainGroups[0].sessions)
			}
			return mainHeadingInfo{id: id, title: title, count: count}
		})
		mainOpen := myui.NewMemo(func() bool {
			key := client.SidebarGroupKey{Section: "heading:" + mainHeading.Get().id}
			return !slices.Contains(a.sidebarPrefs.Get().Folded, key)
		})
		myui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).OnDrop(func(source client.SessionKey, _ myui.Point) {
			a.returnSessionToMain(source)
		}).Children(func() {
			myui.Column().Style(s.Padding(0, 6, 8, 6), s.Gap(2)).Children(func() {
				myui.For(topGroupKeys.Get, func(k client.SidebarGroupKey) client.SidebarGroupKey { return k }, func(gk client.SidebarGroupKey) {
					groupMemo := myui.NewMemoFunc(func() sidebarGroupLayout {
						g, _ := findGroupLayout(layout.Get().topGroups, gk)
						return g
					}, sidebarGroupLayoutEqual)
					wrap := myui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(2))
					if gk.Section == "pinned" {
						wrap.OnDrop(func(source client.SessionKey, _ myui.Point) {
							if !slices.Contains(a.sidebarPrefs.Peek().Pinned, source) {
								a.placeSession(source, "pinned")
							}
						})
					} else {
						sectionName := strings.TrimPrefix(gk.Section, "custom:")
						wrap.OnDrop(func(source client.SessionKey, _ myui.Point) {
							if gk.Host == source.HostID {
								a.assignSection(source, sectionName)
							}
						})
					}
					wrap.Children(func() { drawGroup(groupMemo, gk, 0, func() bool { return true }) })
				})
				myui.Dynamic(func() {
					h := mainHeading.Get()
					key := client.SidebarGroupKey{Section: "heading:" + h.id}
					sidebarHeading(h.title, h.count, mainOpen.Get, func() { a.toggleFold(key, mainOpen.Peek()) })
				})
				animatedReveal(mainOpen.Get, true, func() {
					myui.For(mainGroupKeys.Get, func(k client.SidebarGroupKey) client.SidebarGroupKey { return k }, func(gk client.SidebarGroupKey) {
						groupMemo := myui.NewMemoFunc(func() sidebarGroupLayout {
							g, _ := findGroupLayout(layout.Get().mainGroups, gk)
							return g
						}, sidebarGroupLayoutEqual)
						drawGroup(groupMemo, gk, 0, func() bool { return true })
					})
					myui.Show(func() bool { return len(mainGroupKeys.Get()) == 0 }, func() {
						myui.Text(func() string { return a.str().NoSessionsYetHint }).Style(s.FontSize(12), s.TextColor(colTextTertiary), s.Padding(8, 10))
					})
				}, nil)
			})
		})
		for _, id := range []string{"working", "sleep", "archived"} {
			id := id
			shelfKeys := myui.NewMemoFunc(func() []client.SessionKey {
				l := layout.Get()
				switch id {
				case "working":
					return l.working
				case "sleep":
					return l.sleeping
				default:
					return l.archive
				}
			}, slices.Equal[[]client.SessionKey])
			myui.Show(func() bool {
				return len(shelfKeys.Get()) > 0 || id == "archived" && archiveDrag.Get() && (a.sidebarPrefs.Get().Recent || a.sidebarPrefs.Get().ShowArchived)
			}, func() {
				shelf := myui.Column().Style(s.Width(s.Fill), s.NoShrink(true))
				if id == "archived" {
					over := myui.NewSignal(false)
					eligible := func(key client.SessionKey) bool {
						sess, ok := findSessionInList(a.sessionsByH.Peek()[key.HostID], key.SessionID)
						return ok && sess.ParentSessionID == "" && !sidebarBusy(sess, a.sidebarSessionSignal(key).Peek().subs) && !slices.Contains(a.sidebarPrefs.Peek().Archived, key)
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
						lang := a.lang.Get()
						count := len(shelfKeys.Get())
						title := sideArchived[lang]
						switch id {
						case "working":
							title = sideWorking[lang]
						case "sleep":
							title = sideSnoozed[lang]
						}
						myui.Column().Style(s.Padding(0, 8), s.Width(s.Fill)).Children(func() {
							sidebarHeading(title, count, expanded, func() {
								a.toggleShelf(id)
							})
						})
					})
					animatedReveal(expanded, false, func() {
						myui.ScrollView().Style(s.MaxHeight(func() float32 { return min(180, a.ctx.Size().Get().Height*.17) }), s.Width(s.Fill)).Children(func() {
							myui.Column().Style(s.Padding(0, 8), s.Gap(2)).Children(func() {
								myui.For(shelfKeys.Get, func(k client.SessionKey) client.SessionKey { return k }, func(sKey client.SessionKey) {
									render(sKey, id, 0, nil)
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

func sidebarActionRow(ic *myui.SVG, label func() string, shortcut func() string, onClick func()) {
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
		if shortcut != nil {
			myui.DynamicOn(shortcut, func(ks string) {
				if ks != "" {
					rheaKbd(ks, false)
				}
			})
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

type mobileRowMode int

const (
	mobileRowFull mobileRowMode = iota
	mobileRowInProject
	mobileRowInDevice
)

func hostDeviceIcon(kind client.HostKind) *myui.SVG {
	if kind == client.HostLocal {
		return icLaptop
	}
	return icServer
}

// mobileHomeView renders Shoal's Rhea mobile home list with floating action capsule.
func (a *App) mobileHomeView() {
	showActions := a.actionSheet(myui.NewSignal(false))
	renamer, canRename := a.client.(sessionRenamer)
	renameOpen := myui.NewSignal(false)
	renameTarget := myui.NewSignal(client.SessionKey{})
	renameOriginal := myui.NewSignal("")
	if canRename {
		myui.DynamicOn(a.lang.Get, func(lang Lang) {
			cp := stringsFor(lang)
			pickerSheet(renameOpen, cp.RenameHost, sheetActions, lang, func(panel myui.Element) {
				panel.Style(s.Padding(4, 4, 8, 4), s.Gap(14))
				commitRename := func() {
					// MyGo keeps the closing sheet mounted for its exit animation.
					if !renameOpen.Peek() {
						return
					}
					key := renameTarget.Peek()
					value := strings.TrimSpace(a.sessionRenameDraft.Peek())
					if key.SessionID == "" || value == "" {
						return
					}
					orig := strings.TrimSpace(renameOriginal.Peek())
					renameOpen.Set(false)
					if value == orig {
						return
					}
					a.renameSession(renamer, key, value)
				}
				cancelRename := func() {
					if !renameOpen.Peek() {
						return
					}
					renameOpen.Set(false)
				}
				myui.Text(cp.RenameHost).Style(s.FontSize(16), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
				field := myui.TextInput(a.sessionRenameDraft).
					Placeholder(cp.FieldName).
					OnSubmit(commitRename).
					OnTextKey(func(k myui.TextKey) bool {
						if k.Key != myui.KeyEscape {
							return false
						}
						cancelRename()
						return true
					})
				field.Label(cp.FieldName).AutoFocus().Style(s.Width(s.Fill), formField(), s.Height(mobileTouchTarget))
				myui.Row().Style(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.End), s.Gap(8)).Children(func() {
					sizedActionBtn(cp.Cancel, mobileTouchTarget, false, cancelRename)
					sizedActionBtn(cp.Save, mobileTouchTarget, true, commitRename).Disabled(func() bool {
						return strings.TrimSpace(a.sessionRenameDraft.Get()) == ""
					})
				})
			})
		})
	}
	groupedSurface := myui.NewMemo(func() bool {
		p := a.sidebarPrefs.Get()
		return !p.Recent && (!p.SkipProject || !p.HideDevice)
	})

	myui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(colCanvasBg),
	).Children(func() {
		// Unified header strip (all hosts' sessions shown together; host management in Settings)
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8),
			s.Padding(10, 14, 9, 14), s.NoShrink(true),
			s.Background(colCanvasBg),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
		).Children(func() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.MinWidth(0)).Children(func() {
				myui.Image(mobileAppIcon()).Fit(myui.Contain).Style(s.Width(26), s.Height(26), s.Radius(rheaRadiusKeycap), s.NoShrink(true))
				myui.Text("Shoal").Style(s.FontSize(16), s.FontWeight(s.Semibold), s.MaxLines(1), s.NoWrap(true))
			})

			// Right grouped action pill: [ search | view options | + | settings ]
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4),
				s.Height(mobileTouchTarget), s.Padding(0, 4), s.Radius(mobileTouchTarget/2), s.NoShrink(true),
				s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
				s.Shadow(colTabShadow),
			).Children(func() {
				mobileIconBtn(icSearch, func() string { return a.str().Search }, a.openSearchPalette)
				mobileIconBtn(icPalette, func() string { return sideSidebarViewOptions[a.lang.Get()] }, func() {
					a.mobileViewOptions.Set(true)
				}).Style(s.When(a.mobileViewOptions.Get, s.Background(colRowSelected)))
				mobileIconBtn(icPlus, func() string { return a.str().NewSession }, func() {
					a.createSession("", "", true)
				})
				mobileIconBtn(icSettings, func() string { return a.str().Settings }, func() {
					a.visitSettingsForMode(mobileSettingsIndex, true)
				})
			})
		})

		// Clean Rhea mobile session feed (all hosts unified)
		mobileElapsedClock := intervalClock(30 * time.Second)
		myui.ScrollView().Style(
			s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
			s.Dynamic(func() s.Attr {
				if groupedSurface.Get() {
					return s.Background(colGroupedCanvasBg)
				}
				return s.Background(colCanvasBg)
			}),
		).Children(func() {
			myui.Dynamic(func() {
				hosts := a.hosts.Get()
				sessMap := a.sessionsByH.Get()
				lang := a.lang.Get()
				p := a.sidebarPrefs.Get()
				v := buildSidebar(hosts, a.workspacesByH.Get(), sessMap, p, lang, mobileElapsedClock.Get())
				cp := stringsFor(lang)
				hostByID := make(map[string]client.Host, len(hosts))
				for _, h := range hosts {
					hostByID[h.ID] = h
				}
				isGroupedCards := !p.Recent && (!p.SkipProject || !p.HideDevice)
				outerPad := s.Padding(8, 12, 24, 12)
				outerGap := s.Gap(2)
				if isGroupedCards {
					outerPad = s.Padding(12, 14, 28, 14)
					outerGap = s.Gap(12)
				}

				myui.Column().Style(outerPad, outerGap).Children(func() {
					if len(hosts) == 0 {
						myui.Column().Style(
							s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center),
							s.Padding(64, 18), s.Gap(10),
						).Children(func() {
							emptyMessage(icServer, cp.MobileNoHostsTitle, cp.MobileNoHostsBody)
							quietActionPill(cp.AddRemoteHost, false, func() {
								a.visitSettingsForMode(settingsSecHosts, true)
							}).Style(s.MinHeight(pickerDimension(32, mobileTouchTarget)), s.Padding(6, 16))
						})
						return
					}
					if mobileSidebarSessionCount(v) == 0 {
						totalTopLevel := 0
						for _, h := range hosts {
							top, _ := partitionSidebarSessions(sessMap[h.ID])
							totalTopLevel += len(top)
						}
						myui.Column().Style(
							s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center),
							s.Padding(64, 18), s.Gap(10),
						).Children(func() {
							if totalTopLevel == 0 {
								emptyMessage(icInbox, cp.NoSessionsTitle, cp.NoSessionsBody)
								quietActionPill(cp.NewSession, false, func() {
									a.createSession("", "", true)
								}).Style(s.MinHeight(pickerDimension(32, mobileTouchTarget)), s.Padding(6, 16))
							} else {
								emptyMessage(icSearch, cp.MobileFilteredEmptyTitle, cp.MobileFilteredEmptyBody)
								quietActionPill(cp.ResetFilters, false, a.resetMobileSidebarFilters).Style(s.MinHeight(pickerDimension(32, mobileTouchTarget)), s.Padding(6, 16))
							}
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

					renderStatusTrailing := func(sess client.Session, sKey client.SessionKey, title string, activeSubs int, effState client.SessionState, pillStatus bool) {
						liveSummary, liveRetry, liveCompacting := sidebarSessionLiveSummary(sess, lang)
						myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
							if activeSubs > 0 {
								sidebarSubagentBadge(activeSubs)
							}
							switch {
							case effState == client.SessionWaitingApproval && pillStatus:
								rheaPillBadge(sessionStatusText(cp, effState), icStatusApproval, s.Palette.Warning, colWarnWash, s.Palette.Warning.Alpha(0.22))
							case effState == client.SessionError && pillStatus:
								rheaPillBadge(sessionStatusText(cp, effState), icStatusFailed, s.Palette.Danger, colDangerWash, colDangerBorder)
							case effState == client.SessionRunning && liveRetry:
								rheaPillBadge(liveSummary, icAlert, s.Palette.Warning, colWarnWash, s.Palette.Warning.Alpha(0.22))
							case effState == client.SessionRunning && liveCompacting:
								myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
									agentStatusIcon(effState, 14)
									myui.Text(liveSummary).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colSpinner))
								})
							case effState != client.SessionIdle:
								myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
									agentStatusIcon(effState, 14)
									col := colSpinner
									if effState == client.SessionWaitingApproval {
										col = s.Palette.Warning
									} else if effState == client.SessionError {
										col = s.Palette.Danger
									}
									myui.Text(sessionStatusText(cp, effState)).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(col))
								})
							default:
								myui.Dynamic(func() {
									if a.isUnread(sess) {
										sidebarUnreadDot(lang, title)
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
					}

					renderMobileRows := func(id string, rows []client.Session, mode mobileRowMode) {
						for i, sess := range rows {
							sess := sess
							sKey := sess.Key()
							h := hostByID[sess.HostID]
							activeSubs := v.subs[sKey]
							effState := sidebarRowStatus(sess, activeSubs, v.needsApproval[sKey])
							title := displaySessionTitle(cp, sess.Title)
							ws := v.ws[client.SidebarGroupKey{Host: h.ID, Workspace: sess.WorkspaceID}]
							wsLabel := ws.Name
							if wsLabel == "" {
								if sess.WorkspaceID != "" && h.ConnState == client.ConnConnected {
									wsLabel = projRemovedLabel[lang]
								} else {
									wsLabel = cp.NoProject
								}
							}
							actions := func() []pickerAction {
								var out []pickerAction
								if canRename {
									out = append(out, pickerAction{
										label: cp.RenameHost,
										icon:  icPencil,
										run: func() {
											a.sessionRenameDraft.Set(sess.Title)
											renameTarget.Set(sess.Key())
											renameOriginal.Set(sess.Title)
											renameOpen.Set(true)
										},
									})
								}
								if id == "sleep" {
									return append(out,
										pickerAction{label: sideWake[lang], run: func() { a.snooze(sess.Key(), time.Time{}) }},
										a.sessionReadAction(sess, lang),
									)
								}
								busy := sidebarBusy(sess, activeSubs) || a.sessionStoppingPeek(sess.Key())
								out = append(out, a.sessionActions(sess, busy, sidebarNeedsUser(sess, v.needsApproval[sess.Key()]), lang)...)
								return append(out, pickerAction{}, a.sessionDeleteAction(sess, lang))
							}
							rowAttrs := []s.Attr{
								s.Grow(1), s.MinWidth(0),
								s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
								s.Cursor(s.CursorPointer),
							}
							outerPad := s.Padding(0, 4, 0, 0)
							if mode == mobileRowFull {
								rowAttrs = append(rowAttrs, s.Padding(11, 4, 11, 10), s.Gap(4), s.Radius(rheaRadiusControl))
								outerPad = s.Padding(0, 2, 0, 0)
							} else {
								rowAttrs = append(rowAttrs, s.Padding(11, 4, 11, 14), s.Gap(5), s.MinHeight(56))
							}
							moreLabel := fmt.Sprintf("%s · %s", [2]string{"更多操作", "More actions"}[lang], title)
							myui.Row().Style(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2), outerPad).Children(func() {
								row := myui.Column().Style(rowAttrs...).Focusable().Role(myui.RoleButton).
									Label(fmt.Sprintf("%s · %s · %s", title, sess.Provider, sessionStatusText(cp, effState))).
									OnClick(func() { a.selectSession(sess.Key(), true) }).
									PopoverMenu(func(m *myui.Menu) {
										styleActionMenu(m)
										actionMenu(m, actions())
									}).OnLongPress(func() { showActions(actions()) })

								row.Children(func() {
									if mode == mobileRowFull {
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
											renderStatusTrailing(sess, sKey, title, activeSubs, effState, false)
										})

										// Line 2: crisp session title
										myui.Text(title).Style(s.FontSize(15.5), s.FontWeight(s.Medium), s.MaxLines(1))
									} else {
										// Compact 2-line card row: title + status/unread/elapsed on line 1.
										myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
											myui.Text(title).Style(
												s.FontSize(15), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text),
												s.MaxLines(1), s.MinWidth(0), s.Grow(1),
											)
											renderStatusTrailing(sess, sKey, title, activeSubs, effState, true)
										})
									}

									// Metadata line: agent mark + optional project (device-only mode) + git branch / worktree setup + journey badge
									myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6)).Children(func() {
										agentMark(sess.Provider, 13)
										if mode == mobileRowInDevice && wsLabel != "" {
											if ws.ID != "" && !p.HideProject {
												projectTile(ws, 13)
											}
											myui.Text(wsLabel).Style(s.FontSize(12), s.TextColor(colTextTertiary), s.MaxLines(1), s.MinWidth(0), s.Shrink(1))
										}
										if worktreeSetupRunning(sess) {
											glyph(icWorktree, 12, colTextTertiary)
											myui.Text(wtSetupSidebarSubtitle[lang]).Style(s.FontSize(12), s.TextColor(colTextTertiary), s.MaxLines(1), s.MinWidth(0), s.Shrink(1))
										} else if !p.HideBranch && sess.Branch != "" {
											glyph(icGitBranch, 12, colTextTertiary)
											myui.Text(sess.Branch).Style(s.FontSize(12), s.TextColor(colTextTertiary), s.MaxLines(1), s.MinWidth(0), s.Shrink(1))
										}
										myui.Dynamic(func() {
											if info := a.sidebarJourneySignal(sKey).Get(); info.kind != sideMarkNone {
												renderSidebarJourneyMark(info)
											}
										})
									})
								})
								mobileIconBtn(icMoreHoriz, moreLabel, func() { showActions(actions()) })
							})
							if i < len(rows)-1 {
								inset := float32(10)
								if mode != mobileRowFull {
									inset = 14
								}
								myui.Box().Style(s.Width(s.Fill), s.Padding(0, inset)).Children(func() {
									myui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(colHairline))
								})
							}
						}
					}

					renderFoldSummary := func(sessions []client.Session) {
						keys := sessionKeysOf(sessions)
						myui.Dynamic(func() {
							c := a.groupSummaryKeys(keys)
							if c == (groupCounts{}) {
								return
							}
							myui.Text(groupSummaryText(c, lang)).Style(
								s.FontSize(11.5), s.TextColor(colTextTertiary), s.MaxLines(1), s.NoShrink(true),
							)
						})
					}

					renderDeviceHeader := func(g sidebarGroup, folded bool) {
						h := hostByID[g.key.Host]
						chev := icChevDown
						if folded {
							chev = icChevRight
						}
						myui.Row().Style(
							s.Width(s.Fill), s.MinHeight(34), s.Padding(2, 4),
							s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8),
							s.Radius(rheaRadiusControl),
							s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
							s.Cursor(s.CursorPointer),
						).Focusable().Role(myui.RoleButton).Label(g.name).OnClick(func() {
							a.toggleFold(g.key, !folded)
						}).Children(func() {
							myui.Row().Style(s.Align(s.Center), s.Gap(6), s.MinWidth(0), s.Grow(1)).Children(func() {
								glyph(hostDeviceIcon(h.Kind), 13, colTextTertiary)
								myui.Text(g.name).Style(
									s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(colTextSecondary),
									s.MaxLines(1), s.MinWidth(0),
								)
							})
							myui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
								if folded {
									renderFoldSummary(g.sessions)
								}
								glyph(chev, 13, colTextTertiary)
							})
						})
					}

					renderProjectCard := func(proj sidebarGroup, showHostSuffix bool) {
						ws := v.ws[proj.key]
						removedProject := proj.key.Section == "" && proj.key.Workspace != "" && ws.ID == ""
						displayName := proj.name
						if removedProject {
							displayName = projRemovedLabel[lang]
						}
						projFolded := slices.Contains(p.Folded, proj.key)
						chev := icChevDown
						if projFolded {
							chev = icChevRight
						}
						rows := proj.sessions
						if len(rows) == 0 {
							for _, child := range proj.children {
								rows = append(rows, child.sessions...)
							}
						}
						myui.Column().Style(groupCard()).Children(func() {
							myui.Row().Style(
								s.Width(s.Fill), s.MinHeight(46), s.Padding(0, 4, 0, 12),
								s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(6),
							).Children(func() {
								myui.Row().Style(
									s.Grow(1), s.MinWidth(0), s.MinHeight(44), s.Align(s.Center), s.Gap(8),
									s.Radius(rheaRadiusControl), s.Cursor(s.CursorPointer),
								).Focusable().Role(myui.RoleButton).Label(displayName).OnClick(func() {
									a.toggleFold(proj.key, !projFolded)
								}).Children(func() {
									if !p.HideProject {
										if ws.ID != "" {
											projectTile(ws, 18)
										} else {
											myui.Box().Style(
												s.Width(18), s.Height(18), s.Radius(rheaRadiusKeycap),
												s.Align(s.Center), s.Justify(s.Center),
												s.Background(colRowSelected), s.NoShrink(true),
											).Children(func() { glyph(icFolder, 11, colTextSecondary) })
										}
									}
									myui.Text(displayName).Style(
										s.FontSize(14), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text),
										s.MaxLines(1), s.MinWidth(0),
									)
									if showHostSuffix {
										if hostName := hostByID[proj.key.Host].Name; hostName != "" {
											myui.Text("· "+hostName).Style(
												s.FontSize(12), s.TextColor(colTextTertiary), s.MaxLines(1), s.NoShrink(true),
											)
										}
									}
									glyph(chev, 12, colTextTertiary)
								})
								myui.Row().Style(s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
									if projFolded {
										renderFoldSummary(rows)
									}
									if !removedProject {
										newLabel := cp.NewSession + " · " + displayName
										mobileIconBtn(icPlus, newLabel, func() {
											if projFolded {
												a.toggleFold(proj.key, false)
											}
											if proj.key.Workspace == "" {
												a.draftWithoutProject(proj.key.Host, true)
											} else {
												a.createSession(proj.key.Host, proj.key.Workspace, true)
											}
										})
									}
								})
							})
							if !projFolded {
								myui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(colHairline))
								if len(rows) == 0 {
									myui.Text(cp.NoSessionsYetHint).Style(
										s.FontSize(12.5), s.TextColor(colTextTertiary), s.Padding(12, 14),
									)
								} else {
									renderMobileRows("", rows, mobileRowInProject)
								}
							}
						})
					}

					for _, g := range groups {
						g := g
						id := g.key.Section
						if id == "working" || id == "sleep" || id == "archived" {
							open := slices.Contains(p.OpenShelves, id)
							myui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
								sidebarHeading(g.name, len(g.sessions), func() bool { return open }, func() { a.toggleShelf(id) })
								if open {
									if isGroupedCards {
										myui.Column().Style(groupCard()).Children(func() {
											renderMobileRows(id, g.sessions, mobileRowFull)
										})
									} else {
										renderMobileRows(id, g.sessions, mobileRowFull)
									}
								}
							})
							continue
						}
						if id == "device" {
							deviceFolded := slices.Contains(p.Folded, g.key)
							myui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
								if g.name != "" {
									renderDeviceHeader(g, deviceFolded)
								}
								if !deviceFolded {
									if len(g.children) > 0 {
										myui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
											for _, child := range g.children {
												renderProjectCard(child, false)
											}
										})
									} else if len(g.sessions) > 0 {
										myui.Column().Style(groupCard()).Children(func() {
											renderMobileRows("", g.sessions, mobileRowInDevice)
										})
									}
								}
							})
							continue
						}
						if isGroupedCards && id == "" && g.name != "" {
							renderProjectCard(g, !p.HideDevice)
							continue
						}
						if g.name != "" {
							myui.Text(g.name).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextTertiary), s.Padding(10, 8, 4, 8))
						}
						rows := g.sessions
						if len(rows) == 0 {
							for _, child := range g.children {
								rows = append(rows, child.sessions...)
							}
						}
						if len(rows) == 0 {
							if g.name != "" {
								myui.Text(cp.NoSessionsYetHint).Style(s.FontSize(12), s.TextColor(colTextTertiary), s.Padding(2, 10, 8, 10))
							}
							continue
						}
						if isGroupedCards {
							myui.Column().Style(groupCard()).Children(func() {
								renderMobileRows(id, rows, mobileRowFull)
							})
						} else {
							renderMobileRows(id, rows, mobileRowFull)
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
	rheaPillBadge(sideDraft[lang], nil, s.Palette.Warning, colWarnWash, s.Palette.Warning.Alpha(0.20))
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

func (a *App) sectionEditor(key client.SidebarGroupKey, name string) {
	unmounted := false
	myui.OnCleanup(func() { unmounted = true })
	finish := func(keep bool) {
		if a.sectionEditing.Peek() != key {
			return
		}
		a.sectionEditing.Set(client.SidebarGroupKey{})
		a.sectionEditFresh = false
		value := strings.TrimSpace(a.sectionEditName.Peek())
		if !keep || value == "" || value == name {
			return
		}
		p := a.sidebarPrefs.Peek()
		if sectionIndex(p.Sections, key.Host, value) >= 0 {
			a.notifyToast(sideSectionAlreadyExists[a.lang.Peek()], "error")
			return
		}
		i := sectionIndex(p.Sections, key.Host, name)
		if i < 0 {
			return
		}
		p.Sections = slices.Clone(p.Sections)
		p.Sections[i].Name = value
		if j := slices.Index(p.Folded, key); j >= 0 {
			p.Folded = slices.Clone(p.Folded)
			p.Folded[j] = sectionKey(key.Host, value)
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
	myui.Row().Style(s.Width(s.Fill), s.Height(24), s.Align(s.Center), s.Padding(0, 8), s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Expanded(open).Label(title).OnClick(toggle).Children(func() {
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
		h := toolRevealCollapseAnim
		h.Delay = 90 * time.Millisecond
		o := myui.Animation{Duration: 90 * time.Millisecond}
		if on {
			target = 1
			h = toolRevealExpandAnim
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
