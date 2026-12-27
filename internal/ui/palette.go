package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

func defaultLocalBrowseDir() string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return home
	}
	if wd, err := os.Getwd(); err == nil && wd != "" {
		return wd
	}
	return "/"
}

func expandUserPath(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				return home
			}
			return filepath.Join(home, strings.TrimPrefix(p, "~/"))
		}
	}
	return p
}

func shortenHomePath(p string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == home {
		return "~"
	}
	if strings.HasPrefix(p, home+string(filepath.Separator)) {
		return "~" + strings.TrimPrefix(p, home)
	}
	return p
}

func (a *App) paletteOverlay() {
	content := func(project bool) {
		if project {
			myui.Dynamic(a.renderProjectPickerContent)
		} else {
			a.renderSearchPaletteContent()
		}
	}
	myui.DynamicOn(pickerPresentation(a.paletteOpen), func(compact bool) {
		if compact {
			pickerSheet(a.paletteOpen, a.strPeek().Search, sheetList, a.lang.Peek(), func(panel myui.Element) {
				myui.DynamicOn(a.paletteMode.Get, func(mode int) {
					content(mode == 1)
				})
			})
			return
		}
		myui.DialogBase(a.paletteOpen, func(backdrop, panel myui.Element) {
			panel.Style(dialogMotion()).Label(func() string {
				if a.paletteMode.Get() == 1 {
					return a.str().AddProject
				}
				return [2]string{"命令面板", "Command palette"}[a.lang.Get()]
			})
			myui.DynamicOn(a.paletteMode.Get, func(mode int) {
				project := mode == 1
				width, top := float32(580), float32(68)
				if project {
					width, top = 640, 88
				}
				size := myui.Current().Size()
				backdrop.Style(
					s.Align(s.Center), s.Justify(s.Start),
					s.Dynamic(func() s.Attr { return s.Padding(max(4, min(top, size.Get().Height-156)), 12, 12, 12) }),
					s.Background(colBackdrop),
				)
				panel.Style(
					s.Width(func() float32 { return min(width, max(0, size.Get().Width-24)) }), s.MaxWidth(width), s.Radius(rheaRadiusPane), s.Overflow(s.Clip),
					s.Background(colSurfaceRaised),
					s.BorderWidth(1), s.BorderColor(colHairlineFirm),
					s.Shadow(colMenuShadow),
				)
				content(project)
			})
		})
	})
}

type paletteItem struct {
	icon      *myui.SVG
	workspace *client.Workspace
	provider  client.Provider
	useAgent  bool
	title     string
	subtitle  string
	shortcut  string
	run       func()
}

func (a *App) buildPaletteLists(rawQuery string, cp copySet, lang Lang, prefs client.AppPrefs, hosts []client.Host, wsMap map[string][]client.Workspace, sessMap map[string][]client.Session, desktop, multiPane bool) (cmds, sessions, projects, settingsItems []paletteItem) {
	q := strings.ToLower(strings.TrimSpace(rawQuery))
	match := func(parts ...string) bool {
		if q == "" {
			return true
		}
		for _, p := range parts {
			if strings.Contains(strings.ToLower(p), q) {
				return true
			}
		}
		return false
	}

	keycapFor := func(id string) string {
		return shortcutKeycaps(effectiveBindingFromPrefs(prefs, id))
	}
	isMobile := a.isMobileViewportPeek()
	openSettings := func(sec int) {
		a.paletteOpen.Set(false)
		a.visitSettingsForMode(sec, isMobile)
	}
	inspectMode := layoutDesktop
	if isMobile {
		inspectMode = layoutMobile
	}
	allCmds := []paletteItem{
		{icon: icPlus, title: cp.NewSession, shortcut: keycapFor(shortcutNewSession), run: func() { a.paletteOpen.Set(false); a.newSessionInFocusedPane(isMobile) }},
	}
	if focused := a.focusedConversationPeek(); focused != nil {
		if activeSess := focused.activeSess.Peek(); canForkSession(activeSess) && !focused.forkBlockedPeek(activeSess) {
			allCmds = append(allCmds, paletteItem{
				icon:  icGitBranch,
				title: sideForkSession[lang],
				run: func() {
					a.paletteOpen.Set(false)
					focused.forkSession(activeSess, isMobile)
				},
			})
		}
	}
	allCmds = append(allCmds,
		paletteItem{icon: icFolderPlus, title: cp.AddProject, shortcut: keycapFor(shortcutAddProject), run: func() { a.openProjectPicker("", true, isMobile) }},
	)
	if desktop {
		allCmds = append(allCmds,
			paletteItem{icon: icSplitRight, title: splitRightActionCopy[lang], shortcut: keycapFor(shortcutSplitRight), run: func() { a.paletteOpen.Set(false); a.splitFocusedPane(client.SplitRow) }},
			paletteItem{icon: icSplitDown, title: splitBelowActionCopy[lang], shortcut: keycapFor(shortcutSplitBelow), run: func() { a.paletteOpen.Set(false); a.splitFocusedPane(client.SplitCol) }},
		)
		if multiPane {
			allCmds = append(allCmds, paletteItem{
				icon: icClose, title: splitClosePaneCopy[lang], shortcut: keycapFor(shortcutCloseSplitPane),
				run: func() { a.paletteOpen.Set(false); a.closeFocusedSplitPane() },
			})
		}
	}
	allCmds = append(allCmds,
		paletteItem{icon: icPanelLeft, title: cp.SidebarToggle, shortcut: keycapFor(shortcutToggleSidebar), run: func() { a.paletteOpen.Set(false); a.sidebarOpen.Update(func(v bool) bool { return !v }) }},
		paletteItem{icon: icPanelRight, title: cp.InspectorToggle, shortcut: keycapFor(shortcutToggleInspector), run: func() { a.paletteOpen.Set(false); a.toggleInspector(inspectMode) }},
		paletteItem{icon: icSettings, title: cp.Settings, shortcut: keycapFor(shortcutSettings), run: func() { openSettings(mobileSettingsIndex) }},
	)
	for _, it := range allCmds {
		if match(it.title) {
			cmds = append(cmds, it)
		}
	}

	for _, h := range hosts {
		h := h
		for _, sess := range sessMap[h.ID] {
			if sess.ParentSessionID != "" {
				continue
			}
			sess := sess
			title := displaySessionTitle(cp, sess.Title)
			ws := a.workspaceFor(h.ID, sess.WorkspaceID)
			sub := h.Name
			if ws.Name != "" {
				sub = fmt.Sprintf("%s @ %s", ws.Name, h.Name)
			}
			if match(title, sub, string(sess.Provider)) {
				sessions = append(sessions, paletteItem{
					useAgent: true,
					provider: sess.Provider,
					title:    title,
					subtitle: sub,
					run: func() {
						a.paletteOpen.Set(false)
						a.selectSessionInFocusedPane(sess.Key(), isMobile)
						a.shellApp().revealSessionInSidebar(sess.Key())
					},
				})
			}
		}
	}

	for _, h := range hosts {
		h := h
		for _, ws := range wsMap[h.ID] {
			ws := ws
			sub := fmt.Sprintf("%s · %s", h.Name, ws.RootPath)
			if match(ws.Name, ws.RootPath, h.Name) {
				wsCopy := ws
				projects = append(projects, paletteItem{
					workspace: &wsCopy,
					title:     ws.Name,
					subtitle:  sub,
					run: func() {
						a.paletteOpen.Set(false)
						a.createSessionInFocusedPane(h.ID, ws.ID, isMobile)
					},
				})
			}
		}
	}

	allSettings := []struct {
		title string
		sec   int
	}{
		{cp.Settings + ": " + cp.Appearance, settingsSecAppearance},
		{cp.Settings + ": " + genPageTitle[lang], settingsSecGeneral},
		{cp.Settings + ": " + convPageTitle[lang], settingsSecConversation},
		{cp.Settings + ": " + notifPageTitle[lang], settingsSecNotifications},
		{cp.Settings + ": " + sideActivity[lang], settingsSecActivity},
		{cp.Settings + ": " + cp.Shortcuts, settingsSecShortcuts},
		{cp.Settings + ": " + cp.Devices, settingsSecHosts},
		{cp.Settings + ": " + cp.Agents, settingsSecProviders},
		{cp.Settings + ": " + cp.Workspaces, settingsSecWorkspaces},
		{cp.Settings + ": " + worktreesPageTitle[lang], settingsSecWorktrees},
		{cp.Settings + ": " + devToolsPageTitle[lang], settingsSecDevTools},
	}
	for _, st := range allSettings {
		st := st
		if match(st.title) {
			settingsItems = append(settingsItems, paletteItem{
				icon:  settingsIcons[st.sec],
				title: st.title,
				run: func() {
					openSettings(st.sec)
				},
			})
		}
	}
	return cmds, sessions, projects, settingsItems
}

func paletteFirstRun(scope int, cmds, sessions, projects, settingsItems []paletteItem) func() {
	lists := [][]paletteItem{cmds, sessions, projects, settingsItems}
	switch scope {
	case 1:
		lists = [][]paletteItem{sessions}
	case 2:
		lists = [][]paletteItem{projects}
	case 3:
		lists = [][]paletteItem{cmds}
	case 4:
		lists = [][]paletteItem{settingsItems}
	}
	for _, l := range lists {
		if len(l) > 0 {
			return l[0].run
		}
	}
	return nil
}

func (a *App) renderSearchPaletteContent() {
	debouncedQuery := debouncedString(a.paletteQuery, searchDebounceDelay)
	winSize := myui.Current().Size()

	// Top search bar (mounted outside Dynamic so debounced rebuilds keep input focus)
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8),
		s.Padding(12, 14),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
	).Children(func() {
		glyph(icSearch, 14, colTextTertiary)
		inp := myui.TextInput(a.paletteQuery).Placeholder(func() string {
			return a.str().SearchPaletteHint
		}).OnSubmit(func() {
			desktop := classifyWidth(winSize.Peek().Width) == layoutDesktop
			cmds, sessions, projects, settingsItems := a.buildPaletteLists(
				a.paletteQuery.Peek(), a.strPeek(), a.lang.Peek(), a.shellApp().appPrefs.Peek(),
				a.hosts.Peek(), a.workspacesByH.Peek(), a.sessionsByH.Peek(), desktop, a.isSplitMultiPanePeek(),
			)
			if run := paletteFirstRun(a.paletteScope.Peek(), cmds, sessions, projects, settingsItems); run != nil {
				run()
			}
		})
		clearSearch(a.paletteQuery, a.lang.Peek())
		inp.Label("Command palette search").Style(
			s.Grow(1), s.MinWidth(0), s.Height(pickerDimension(28, 44)),
			s.Background(s.Transparent), s.BorderWidth(0), s.Padding(0), s.FontSize(13),
		)
		if a.ctx != nil {
			a.ctx.Post(func() {
				if a.paletteOpen.Peek() && a.paletteMode.Peek() == 0 {
					inp.Focus()
				}
			})
		}
	})

	type paletteListsSnapshot struct {
		query         string
		cp            copySet
		lang          Lang
		scope         int
		cmds          []paletteItem
		sessions      []paletteItem
		projects      []paletteItem
		settingsItems []paletteItem
		shown         int
	}
	listsMemo := myui.NewMemo(func() *paletteListsSnapshot {
		rawQuery := debouncedQuery.Get()
		cp := a.str()
		lang := a.lang.Get()
		scope := a.paletteScope.Get()
		shell := a.shellApp()
		desktop := classifyWidth(winSize.Get().Width) == layoutDesktop
		multiPane := shell.splitRoot != nil && splitLeafCount(shell.splitRoot.Get()) > 1
		focused := a.focusedConversation()
		activeSess := focused.activeSess.Get()
		_ = focused.forkBlocked(activeSess)
		cmds, sessions, projects, settingsItems := a.buildPaletteLists(
			rawQuery, cp, lang, shell.appPrefs.Get(),
			a.hosts.Get(), a.workspacesByH.Get(), a.sessionsByH.Get(), desktop, multiPane,
		)
		return &paletteListsSnapshot{
			query:         strings.TrimSpace(rawQuery),
			cp:            cp,
			lang:          lang,
			scope:         scope,
			cmds:          cmds,
			sessions:      sessions,
			projects:      projects,
			settingsItems: settingsItems,
			shown:         paletteShownCount(cmds, sessions, projects, settingsItems, scope),
		}
	})

	announcer := newStatusAnnouncer(180 * time.Millisecond)
	type paletteStatusKey struct {
		query string
		scope int
		count int
		lang  Lang
	}
	watchReady := false
	myui.Watch(func() paletteStatusKey {
		snap := listsMemo.Get()
		return paletteStatusKey{query: snap.query, scope: snap.scope, count: snap.shown, lang: snap.lang}
	}, func(cur, _ paletteStatusKey) {
		if !watchReady {
			watchReady = true
			return
		}
		if cur.count == 0 {
			announcer.SayIfChanged(stringsFor(cur.lang).NoMatches)
			return
		}
		announcer.SayIfChanged(fmt.Sprintf([2]string{"%d 个结果", "%d results"}[cur.lang], cur.count))
	})

	myui.Dynamic(func() {
		snap := listsMemo.Get()
		cp := snap.cp
		scope := snap.scope
		cmds, sessions, projects, settingsItems := snap.cmds, snap.sessions, snap.projects, snap.settingsItems

		// Scope filter strip with counts
		total := len(cmds) + len(sessions) + len(projects) + len(settingsItems)
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4),
			s.Padding(8, 12), s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline), s.Wrap(true),
		).Children(func() {
			paletteScopeTab(fmt.Sprintf("%s %d", cp.ScopeAll, total), scope == 0, func() { a.paletteScope.Set(0) })
			paletteScopeTab(fmt.Sprintf("%s %d", cp.Sessions, len(sessions)), scope == 1, func() { a.paletteScope.Set(1) })
			paletteScopeTab(fmt.Sprintf("%s %d", cp.Workspaces, len(projects)), scope == 2, func() { a.paletteScope.Set(2) })
			paletteScopeTab(fmt.Sprintf("%s %d", cp.ScopeCommands, len(cmds)), scope == 3, func() { a.paletteScope.Set(3) })
			paletteScopeTab(fmt.Sprintf("%s %d", cp.Settings, len(settingsItems)), scope == 4, func() { a.paletteScope.Set(4) })
		})

		// Scrollable grouped results
		myui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(340)).Children(func() {
			myui.Column().Style(s.Padding(8, 10, 10, 10), s.Gap(10)).Children(func() {
				if (scope == 0 || scope == 3) && len(cmds) > 0 {
					paletteGroup(cp.ScopeCommands, cmds)
				}
				if (scope == 0 || scope == 1) && len(sessions) > 0 {
					paletteGroup(cp.Sessions, sessions)
				}
				if (scope == 0 || scope == 2) && len(projects) > 0 {
					paletteGroup(cp.Workspaces, projects)
				}
				if (scope == 0 || scope == 4) && len(settingsItems) > 0 {
					paletteGroup(cp.Settings, settingsItems)
				}
				if snap.shown == 0 {
					liveStatus(myui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(24, 12), s.Gap(6))).Children(func() {
						emptyMessage(icSearch, cp.NoMatches, "")
					})
				}
			})
		})

		// Footer hints
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.Padding(8, 14),
			s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
		).Children(func() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5)).Children(func() {
				keycapBadge("↵")
				myui.Text(cp.OpenDirHint).Style(s.FontSize(11.5), s.TextColor(colTextTertiary))
			})
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5)).Children(func() {
				keycapBadge("esc")
				myui.Text(cp.CloseHint).Style(s.FontSize(11.5), s.TextColor(colTextTertiary))
			})
		})
	})
}

func paletteShownCount(cmds, sessions, projects, settingsItems []paletteItem, scope int) int {
	shown := 0
	if scope == 0 || scope == 3 {
		shown += len(cmds)
	}
	if scope == 0 || scope == 1 {
		shown += len(sessions)
	}
	if scope == 0 || scope == 2 {
		shown += len(projects)
	}
	if scope == 0 || scope == 4 {
		shown += len(settingsItems)
	}
	return shown
}

func paletteScopeTab(label string, active bool, onClick func()) {

	col := colTextSecondary
	w := s.Regular
	if active {

		col = s.Palette.Text
		w = s.Medium
	}
	el := myui.Row().Style(
		s.Height(26), s.Padding(0, 9), s.Radius(rheaRadiusControl), s.Align(s.Center),
		selectableRow(active), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer),
	).Focusable().Role(myui.RoleButton).Label(label).OnClick(onClick)
	el.Children(func() {
		myui.Text(label).Style(s.FontSize(11.5), s.FontWeight(w), s.TextColor(col), s.NoWrap(true))
	})
}

func paletteGroup(title string, items []paletteItem) {
	myui.Column().Style(s.Gap(2)).Children(func() {
		myui.Text(title).Style(
			s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(colTextTertiary),
			s.Padding(2, 8, 4, 8),
		)
		for _, it := range items {
			it := it
			row := myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
				s.Padding(7, 10), s.Radius(rheaRadiusControl), s.Gap(10),
				s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer),
			).Focusable().Role(myui.RoleButton).Label(it.title).OnClick(it.run)
			row.Children(func() {
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(9), s.Grow(1), s.MinWidth(0)).Children(func() {
					if it.useAgent {
						agentMark(it.provider, 14)
					} else if it.workspace != nil {
						projectTile(*it.workspace, 18)
					} else if it.icon != nil {
						glyph(it.icon, 14, colTextSecondary)
					}
					myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
						myui.Text(it.title).Style(s.FontSize(13), s.FontWeight(s.Medium), s.MaxLines(1))
						if it.subtitle != "" {
							myui.Text(it.subtitle).Style(s.FontSize(11), s.TextColor(colTextTertiary), s.MaxLines(1))
						}
					})
				})
				if it.shortcut != "" {
					myui.Row().Style(s.Direction(s.Horizontal), s.Gap(4)).Children(func() {
						for _, k := range strings.Fields(it.shortcut) {
							keycapBadge(k)
						}
					})
				}
			})
		}
	})
}
