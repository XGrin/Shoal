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

var (
	icDots       = parseIcon(`<path stroke-width="2.8" d="M4 12h.1M12 12h.1M20 12h.1"/>`)
	icPull       = parseIcon(`<circle cx="5" cy="5" r="3"/><circle cx="5" cy="19" r="3"/><circle cx="19" cy="19" r="3"/><path d="M5 8v8M19 16V8q0-3-3-3h-4m3-3-3 3 3 3"/>`)
	icPointer    = parseIcon(`<path d="M4 3 21 10 13 13 10 21Z"/>`)
	icPin        = parseIcon(`<path d="M8 3h8l-1 8 4 4H5l4-4zM12 15v7"/>`)
	icTrash      = parseIcon(`<path d="M3 6h18M9 6V3h6v3M6 6l1 15h10l1-15M10 10v7M14 10v7"/>`)
	icBack       = parseIcon(`<path d="M3 12h18M11 4l-8 8 8 8"/>`)
	icNext       = parseIcon(`<path d="M3 12h18M13 4l8 8-8 8"/>`)
	sidebarIcons = func() map[*myui.SVG]*mygo.MenuIcon {
		out := make(map[*myui.SVG]*mygo.MenuIcon)
		for _, svg := range []*myui.SVG{icPencil, icPin, icCopy, icMoon, icArchive, icTrash, icFolder, icLaptop, icPlus, icSettings, icGitBranch, icCpu, icEye, icGlobe, icArrowDown, icPointer, icPull} {
			icon, err := mygo.NewMenuIconSVG(svg, true)
			if err != nil {
				panic(err)
			}
			out[svg] = icon
		}
		return out
	}()
)

func sidebarProjectIcon() {
	myui.Box().Style(s.Width(16), s.Height(16), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.Background(colRowSelected), s.NoShrink(true)).Children(func() { glyph(icPointer, 10, colTextSecondary) })
}

func (a *App) stepSidebar(from, to *[]client.SessionKey) {
	for len(*from) > 0 {
		i := len(*from) - 1
		key := (*from)[i]
		*from = (*from)[:i]
		cur := a.activeKey.Peek()
		if cur == key || !slices.ContainsFunc(a.sessionsByH.Peek()[key.HostID], func(sess client.Session) bool { return sess.Key() == key }) {
			continue
		}
		a.sidebarStepping = true
		a.selectSession(key, false)
		a.sidebarStepping = false
		if a.activeKey.Peek() == key && cur.SessionID != "" {
			*to = append(*to, cur)
		}
		return
	}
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
	creating := myui.NewSignal(false)
	myui.DialogBase(creating, func(backdrop, panel myui.Element) {
		backdrop.Style(s.Background(s.RGBA(0, 0, 0, .12)))
		panel.Style(s.Width(320), s.Radius(14), s.Padding(18), s.Gap(14), s.Background(colSurfaceRaised), s.Shadow(colMenuShadow))
		name := myui.NewSignal("")
		save := func() {
			value := strings.TrimSpace(name.Peek())
			if value == "" {
				return
			}
			p := a.sidebarPrefs.Peek()
			if slices.ContainsFunc(p.Sections, func(sec client.SidebarSection) bool { return sec.Name == value }) {
				a.notifyToast(sideSectionAlreadyExists[a.lang.Peek()], "error")
				return
			}
			p.Sections = append(slices.Clone(p.Sections), client.SidebarSection{Name: value})
			a.saveSidebar(p)
			creating.Set(false)
		}
		cp := a.strPeek()
		myui.Text(sideCreateSection[a.lang.Peek()]).Style(s.FontSize(15), s.FontWeight(s.Semibold))
		myui.TextInput(name).OnSubmit(save).Label(cp.FieldName).Style(s.Width(s.Fill), s.Height(34), s.Padding(0, 10), s.Radius(8), s.Background(colSurfaceSubtle))
		myui.Row().Style(s.Justify(s.End), s.Gap(8)).Children(func() {
			hostActionBtn(cp.Cancel, false, func() { creating.Set(false) })
			hostActionBtn(cp.Save, true, save)
		})
	})

	iconBtn(icBack, func() string { return sideBack[a.lang.Get()] }, func() { a.stepSidebar(&a.sidebarBack, &a.sidebarForward) }).Style(s.Width(24))
	iconBtn(icNext, func() string { return sideForward[a.lang.Get()] }, func() { a.stepSidebar(&a.sidebarForward, &a.sidebarBack) }).Style(s.Width(24))
	myui.Row().Style(s.Width(24), s.Height(24), s.Align(s.Center), s.Justify(s.Center), s.Radius(6), s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Label(func() string { return sideSidebarViewOptions[a.lang.Get()] }).PopoverMenuButton(func(m *myui.Menu) {
		lang := a.lang.Peek()
		p := a.sidebarPrefs.Peek()
		item := func(text [2]string, ic *myui.SVG) *myui.MenuItem {
			return m.Item(text[lang]).Icon(sidebarIcons[ic])
		}
		toggle := func(text [2]string, ic *myui.SVG, v *bool, invert bool) {
			item(text, ic).Trailing(checkMark(*v != invert)).OnClick(func() { p = a.sidebarPrefs.Peek(); *v = !*v; a.saveSidebar(p) })
		}
		heading := func(text [2]string) { m.Separator(); m.Item(text[lang]).Disabled(true) }
		styleSidebarMenu(m)
		item(sideActivity, icArchive).Trailing(checkMark(p.Recent)).OnClick(func() { p = a.sidebarPrefs.Peek(); p.Recent = true; a.saveSidebar(p) })
		item(sideAddProject, icPlus).OnClick(func() { a.openProjectPicker("", true, false) })
		heading(sideOrganize)
		item(sideByProject, icFolder).Trailing(checkMark(!p.Recent)).OnClick(func() { p = a.sidebarPrefs.Peek(); p.Recent = !p.Recent; a.saveSidebar(p) })
		toggle(sideByDevice, icLaptop, &p.HideDevice, true)
		item(sideNone, icArrowDown).Trailing(checkMark(p.Recent && p.HideDevice)).OnClick(func() { p = a.sidebarPrefs.Peek(); p.Recent = true; p.HideDevice = true; a.saveSidebar(p) })
		heading(sideSort)
		item(sideLastUpdated, icArrowDown).Trailing(checkMark(!p.ByCreated && !p.ByTitle)).OnClick(func() { p = a.sidebarPrefs.Peek(); p.ByCreated = false; p.ByTitle = false; a.saveSidebar(p) })
		item(sideCreated, icPlus).Trailing(checkMark(p.ByCreated)).OnClick(func() { p = a.sidebarPrefs.Peek(); p.ByCreated = true; p.ByTitle = false; a.saveSidebar(p) })
		item(sideTitle, icPencil).Trailing(checkMark(p.ByTitle)).OnClick(func() { p = a.sidebarPrefs.Peek(); p.ByTitle = true; p.ByCreated = false; a.saveSidebar(p) })
		heading(sideShow)
		toggle(sideBranch, icGitBranch, &p.HideBranch, true)
		toggle(sideProvider, icCpu, &p.HideProvider, true)
		toggle(sideProjectIcon, icPointer, &p.HideProject, true)
		toggle(sideLocation, icGlobe, &p.HideLocation, true)
		toggle(sideKeepActiveChatsVisible, icEye, &p.HideActive, true)
		toggle(sideProjectFilter, icFolder, &p.ShowFilter, false)
		toggle(sideArchived, icArchive, &p.ShowArchived, false)
		toggle(sideEmptyProjects, icFolder, &p.ShowEmpty, false)
		m.Separator()
		toggle(sideCompact, icArrowDown, &p.Expanded, true)
		item(sideCreateSection, icPlus).OnClick(func() { creating.Set(true) })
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

func (a *App) snooze(key client.SessionKey, until time.Time) {
	p := a.sidebarPrefs.Peek()
	now := time.Now()
	if !until.IsZero() {
		for _, sess := range a.sessionsByH.Peek()[key.HostID] {
			if sess.Key() == key && sidebarBusy(sess, 0) || sess.ParentSessionID == key.SessionID && isSubagentActive(sess.State) {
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
		p.Snoozed = append(p.Snoozed, client.SidebarSnooze{Key: key, Until: until})
	}
	a.saveSidebar(p)
}

func (a *App) sidebarCopyMenu(m *myui.Menu, sess client.Session, lang Lang, disabled bool) {
	m.Submenu(sideCopy[lang], func(sub *myui.Menu) {
		for _, entry := range [][3]string{{"标题", "Title", sess.Title}, {"会话 ID", "Session ID", sess.ID}, {"会话链接", "Chat link", sessionLink(sess.Key(), sess.Title)}, {"工作目录", "Working directory", sess.CWD}} {
			if entry[2] != "" {
				sub.Item(entry[lang]).OnClick(func() { a.ctx.Clipboard().SetText(entry[2]) })
			}
		}
	}).Icon(sidebarIcons[icCopy])
	m.Submenu(sideSnooze[lang], func(sub *myui.Menu) {
		for i, d := range []time.Duration{time.Hour, 4 * time.Hour, 24 * time.Hour, 7 * 24 * time.Hour} {
			sub.Item([2][]string{{"1 小时", "4 小时", "1 天", "1 周"}, {"1 hour", "4 hours", "1 day", "1 week"}}[lang][i]).OnClick(func() { a.snooze(sess.Key(), time.Now().Add(d)) })
		}
	}).Icon(sidebarIcons[icMoon]).Disabled(disabled)
}

func checkMark(on bool) string {
	if on {
		return "✓"
	}
	return ""
}
func styleSidebarMenu(m *myui.Menu) {
	m.MaxWidth(230).Style(s.Width(230), s.Padding(4), s.Radius(9), s.Background(s.LightDark(s.Hex("#fafafa"), s.Hex("#303034")))).ItemStyle(s.Height(30), s.Padding(0, 9), s.FontSize(13))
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
