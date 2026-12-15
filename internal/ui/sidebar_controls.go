package ui

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

type sidebarLevel bool

var (
	icGrip       = parseIcon(`<path stroke-width="3" d="M9 5h.1M15 5h.1M9 12h.1M15 12h.1M9 19h.1M15 19h.1"/>`)
	icDots       = parseIcon(`<path stroke-width="2.8" d="M4 12h.1M12 12h.1M20 12h.1"/>`)
	icPull       = parseIcon(`<circle cx="5" cy="5" r="3"/><circle cx="5" cy="19" r="3"/><circle cx="19" cy="19" r="3"/><path d="M5 8v8M19 16V8q0-3-3-3h-4m3-3-3 3 3 3"/>`)
	icPointer    = parseIcon(`<path d="M4 3 21 10 13 13 10 21Z"/>`)
	icPin        = parseIcon(`<path d="M8 3h8l-1 8 4 4H5l4-4zM12 15v7"/>`)
	icTrash      = parseIcon(`<path d="M3 6h18M9 6V3h6v3M6 6l1 15h10l1-15M10 10v7M14 10v7"/>`)
	icBack       = icArrowLeft
	icNext       = parseIcon(`<path d="M5 12h14M13 6l6 6-6 6"/>`)
	sidebarIcons = func() map[*myui.SVG]*mygo.MenuIcon {
		out := make(map[*myui.SVG]*mygo.MenuIcon)
		for _, svg := range []*myui.SVG{icGrip, icPencil, icPin, icCopy, icMoon, settingsIcons[settingsSecActivity], icFolderPlus, icArchive, icTrash, icFolder, icLaptop, icPlus, icSettings, icGitBranch, icCpu, icEye, icArrowDown, icPointer, icPull, icProjPalette, icExternal, icClose, icMinus, icShieldCheck, icShieldOff} {
			icon, err := mygo.NewMenuIconSVG(svg, true)
			if err != nil {
				panic(err)
			}
			out[svg] = icon
		}
		return out
	}()
)

func sidebarProjectIcon(p client.SidebarPrefs, ws client.Workspace) {
	if p.HideProject {
		return
	}
	if ws.ID != "" {
		projectTile(ws, 16)
		return
	}
	myui.Box().Style(s.Width(16), s.Height(16), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.Background(colRowSelected), s.NoShrink(true)).Children(func() { glyph(icFolder, 10, colTextSecondary) })
}

func (a *App) sidebarControls() {
	myui.Shortcut(myui.Cmd|myui.Shift, myui.KeyP, func() {
		key := a.activeKey.Peek()
		if key.SessionID == "" || a.activeSess.Peek().ParentSessionID != "" {
			return
		}
		if slices.Contains(a.sidebarPrefs.Peek().Pinned, key) {
			a.placeSession(key, "")
		} else {
			a.placeSession(key, "pinned")
		}
	})
	menuTriggerRow().Style(s.Width(compactControl), s.Height(compactControl), s.Align(s.Center), s.Justify(s.Center), s.Radius(6), s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Label(func() string { return sideSidebarViewOptions[a.lang.Get()] }).PopoverMenuButton(func(m *myui.Menu) {
		lang := a.lang.Peek()
		p := a.sidebarPrefs.Peek()
		item := func(text [2]string, ic *myui.SVG) *myui.MenuItem {
			return m.Item(text[lang]).Icon(sidebarIcons[ic])
		}
		toggle := func(text [2]string, ic *myui.SVG, v *bool, invert bool) *myui.MenuItem {
			return item(text, ic).Content(menuChoice(text[lang], *v != invert)).OnClick(func() { p = a.sidebarPrefs.Peek(); *v = !*v; a.saveSidebar(p) })
		}
		heading := func(text [2]string) { m.Separator(); m.Item(text[lang]).Disabled(true) }
		styleActionMenu(m)
		item(sideActivity, settingsIcons[settingsSecActivity]).Content(menuChoice(sideActivity[lang], p.Recent)).OnClick(func() {
			next := a.sidebarPrefs.Peek()
			next.Recent = !next.Recent
			a.saveSidebar(next)
			if next.Recent {
				a.sweepAutoArchive(time.Now())
			}
		})
		item(sideActivitySettings, icSettings).OnClick(func() {
			a.visitSettings(settingsSecActivity)
		})
		item(sideAddProject, icFolderPlus).OnClick(func() { a.openProjectPicker("", true, false) })
		heading(sideOrganize)
		for _, device := range []bool{p.DeviceFirst, !p.DeviceFirst} {
			label, icon, hidden := sideByProject, icFolder, p.SkipProject
			if device {
				label, icon, hidden = sideByDevice, icLaptop, p.HideDevice
			}
			if !p.Recent {
				icon = icGrip
			}
			entry := item(label, icon).Content(menuChoice(label[lang], !hidden)).Disabled(p.Recent).OnClick(func() {
				next := a.sidebarPrefs.Peek()
				if device {
					next.HideDevice = !next.HideDevice
				} else {
					next.SkipProject = !next.SkipProject
				}
				a.saveSidebar(next)
			})
			if !p.Recent {
				entry.Content(func(myui.MenuItemContent) {
					myui.Row().Style(s.Width(s.Fill), s.Height(28), s.Align(s.Center)).Drag(sidebarLevel(device)).OnDrop(func(from sidebarLevel, _ myui.Point) {
						if bool(from) != device {
							next := a.sidebarPrefs.Peek()
							next.DeviceFirst = !next.DeviceFirst
							a.saveSidebar(next)
						}
					}).Children(func() { choiceLabel(label[lang], !hidden) })
				})
			}
		}
		item(sideNone, icArrowDown).Content(menuChoice(sideNone[lang], p.SkipProject && p.HideDevice)).Disabled(p.Recent).OnClick(func() { p = a.sidebarPrefs.Peek(); p.SkipProject = true; p.HideDevice = true; a.saveSidebar(p) })
		heading(sideSort)
		item(sideLastUpdated, icArrowDown).Content(menuChoice(sideLastUpdated[lang], !p.ByCreated && !p.ByTitle)).Disabled(p.Recent).OnClick(func() { p = a.sidebarPrefs.Peek(); p.ByCreated = false; p.ByTitle = false; a.saveSidebar(p) })
		item(sideCreated, icPlus).Content(menuChoice(sideCreated[lang], p.ByCreated)).Disabled(p.Recent).OnClick(func() { p = a.sidebarPrefs.Peek(); p.ByCreated = true; p.ByTitle = false; a.saveSidebar(p) })
		item(sideTitle, icPencil).Content(menuChoice(sideTitle[lang], p.ByTitle)).Disabled(p.Recent).OnClick(func() { p = a.sidebarPrefs.Peek(); p.ByTitle = true; p.ByCreated = false; a.saveSidebar(p) })
		heading(sideShow)
		toggle(sideBranch, icGitBranch, &p.HideBranch, true)
		toggle(sideProvider, icCpu, &p.HideProvider, true)
		toggle(sideProjectIcon, icPointer, &p.HideProject, true)
		toggle(sideLocation, icLaptop, &p.HideLocation, true)
		toggle(sideKeepActiveChatsVisible, icEye, &p.HideActive, true).Disabled(p.Recent)
		toggle(sideProjectFilter, icFolder, &p.ShowFilter, false)
		if p.Recent {
			item(sideArchived, icArchive).Content(menuChoice(sideArchived[lang], true)).Disabled(true)
		} else {
			toggle(sideArchived, icArchive, &p.ShowArchived, false)
		}
		toggle(sideEmptyProjects, icFolder, &p.ShowEmpty, false).Disabled(p.Recent)
		m.Separator()
		toggle(sideCompact, icArrowDown, &p.Expanded, true)
		if !p.Recent {
			item(sideCreateSection, icPlus).OnClick(a.createSidebarSection)
		}
	}).Children(func() { glyph(icDots, 15, colTextSecondary) })
}

func sidebarElapsed(raw string, lang Lang) string {
	if lang != LangZH {
		return raw
	}
	if raw == "now" {
		return "刚刚"
	}
	for _, unit := range [][2]string{{"h", "时"}, {"m", "分"}, {"d", "天"}} {
		if strings.HasSuffix(raw, unit[0]) {
			return strings.TrimSuffix(raw, unit[0]) + unit[1]
		}
	}
	return raw
}

func formatSessionElapsed(sess client.Session, now time.Time, lang Lang) string {
	if sess.UpdatedAt.IsZero() {
		return sidebarElapsed(sess.ElapsedLabel, lang)
	}
	return relativeTimeLabel(sess.UpdatedAt.Unix(), "", now, lang, true)
}

func (a *App) snooze(key client.SessionKey, until time.Time) {
	p := a.sidebarPrefs.Peek()
	now := time.Now()
	if !until.IsZero() {
		sessions := a.sessionsByH.Peek()[key.HostID]
		childApproval := parentNeedsApprovalMap(sessions)[key.SessionID]
		for _, sess := range sessions {
			if sess.Key() == key && (sidebarBusy(sess, 0) || sidebarNeedsUser(sess, childApproval)) ||
				sess.ParentSessionID == key.SessionID && isSubagentActive(sess.State) {
				return
			}
		}
	}
	before := len(p.Snoozed)
	p.Snoozed = slices.DeleteFunc(slices.Clone(p.Snoozed), func(v client.SidebarSnooze) bool { return v.Key == key || !v.Until.After(now) })
	if until.IsZero() && before == len(p.Snoozed) {
		return
	}
	if !until.IsZero() {
		a.clearSessionRename(key)
		p.Snoozed = append(p.Snoozed, client.SidebarSnooze{Key: key, Until: until})
	}
	a.saveSidebar(p)
}

func (a *App) sidebarCopyMenu(m *myui.Menu, sess client.Session, lang Lang, disabled bool) {
	m.Submenu(sideCopy[lang], func(sub *myui.Menu) {
		for _, entry := range [][3]string{{"标题", "Title", sess.Title}, {"会话 ID", "Session ID", sess.ID}, {"会话链接", "Chat link", sessionLink(sess.Key(), sess.Title)}, {"工作目录", "Working directory", sess.CWD}} {
			if entry[2] != "" {
				val := entry[2]
				sub.Item(entry[lang]).OnClick(func() {
					a.ctx.Clipboard().SetText(val)
					a.notifyToast(a.strPeek().Copied, "success")
				})
			}
		}
	}).Icon(sidebarIcons[icCopy])
	m.Submenu(sideSnooze[lang], func(sub *myui.Menu) {
		for i, d := range []time.Duration{time.Hour, 4 * time.Hour, 24 * time.Hour, 7 * 24 * time.Hour} {
			sub.Item([2][]string{{"1 小时", "4 小时", "1 天", "1 周"}, {"1 hour", "4 hours", "1 day", "1 week"}}[lang][i]).OnClick(func() { a.snooze(sess.Key(), time.Now().Add(d)) })
		}
	}).Icon(sidebarIcons[icMoon]).Disabled(disabled)
}

func choiceLabel(label string, checked bool) {
	myui.Text(label).Style(s.FontSize(13), s.Grow(1), s.MinWidth(0), s.MaxLines(1))
	if checked {
		myui.Icon(icCheck).Style(s.Width(14), s.Height(14), s.NoShrink(true))
	}
}

func menuChoice(label string, checked bool) func(myui.MenuItemContent) {
	return func(myui.MenuItemContent) {
		myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() { choiceLabel(label, checked) })
	}
}

func styleActionMenu(m *myui.Menu) {
	m.MaxWidth(230).Style(menuSurface(), s.Width(230)).ItemStyle(actionRowStyle())
}

func (a *App) openProjectReviews() {
	host := a.chatTargetHostPeek().ID
	ws := myui.Untrack(a.currentWorkspace).ID
	manager, ok := a.client.(client.SessionLocationManager)
	unavailable := func() {
		a.notifyToast(sideReviewsUnavailable[a.lang.Peek()], "error")
	}
	if !ok || ws == "" {
		unavailable()
		return
	}
	ctx := a.ctx
	go func() {
		trees, err := manager.Worktrees(context.Background(), host, ws)
		ctx.Post(func() {
			if host != a.chatTargetHostPeek().ID || ws != myui.Untrack(a.currentWorkspace).ID {
				return
			}
			if err != nil {
				a.setClientErr(err)
				return
			}
			if len(trees) == 0 {
				unavailable()
				return
			}
			link := protocol.ReviewURL(trees[0].Repository)
			if link == "" {
				unavailable()
				return
			}
			ctx.OpenURLThen(link, func(err error) {
				if err != nil {
					a.setClientErr(err)
				}
			})
		})
	}()
}
