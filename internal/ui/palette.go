package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

type dirEntryItem struct {
	name  string
	path  string
	isGit bool
}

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

func listSubdirectories(dir, filter string) []dirEntryItem {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	q := strings.ToLower(strings.TrimSpace(filter))
	showDot := strings.HasPrefix(q, ".")
	out := make([]dirEntryItem, 0, len(entries))
	for _, de := range entries {
		name := de.Name()
		if !showDot && strings.HasPrefix(name, ".") {
			continue
		}
		full := filepath.Join(dir, name)
		isDir := de.IsDir()
		if !isDir && de.Type()&os.ModeSymlink != 0 {
			if fi, err := os.Stat(full); err == nil && fi.IsDir() {
				isDir = true
			}
		}
		if !isDir {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(name), q) {
			continue
		}
		isGit := false
		if _, err := os.Stat(filepath.Join(full, ".git")); err == nil {
			isGit = true
		} else if _, err := os.Stat(filepath.Join(full, ".jj")); err == nil {
			isGit = true
		}
		out = append(out, dirEntryItem{name: name, path: full, isGit: isGit})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].isGit != out[j].isGit {
			return out[i].isGit
		}
		return strings.ToLower(out[i].name) < strings.ToLower(out[j].name)
	})
	if len(out) > 80 {
		out = out[:80]
	}
	return out
}

func quickLocalDirs() []struct {
	label string
	path  string
} {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	candidates := []struct {
		label string
		path  string
	}{
		{"~", home},
		{"Desktop", filepath.Join(home, "Desktop")},
		{"Documents", filepath.Join(home, "Documents")},
		{"Projects", filepath.Join(home, "Projects")},
		{"Code", filepath.Join(home, "Code")},
		{"Developer", filepath.Join(home, "Developer")},
	}
	var out []struct {
		label string
		path  string
	}
	for _, c := range candidates {
		if fi, err := os.Stat(c.path); err == nil && fi.IsDir() {
			out = append(out, c)
		}
	}
	return out
}

// paletteOverlay renders Zeron's floating top-centered Command Palette (⌘K) and
// in-app Project Picker (⇧⌘N / "+ Add project") using MyGo's focus-trapped DialogBase.
func (a *App) paletteOverlay() {
	myui.DialogBase(a.paletteOpen, func(backdrop, panel myui.Element) {
		backdrop.Style(
			s.Align(s.Center), s.Justify(s.Start),
			s.Padding(68, 20, 20, 20),
			s.Background(colBackdrop),
		)
		panel.Style(
			s.Width(580), s.MaxWidth(580), s.Radius(14), s.Overflow(s.Clip),
			s.Background(colPaletteBg),
			s.BorderWidth(1), s.BorderColor(colHairlineFirm),
			s.Shadow(colMenuShadow),
		)
		myui.Dynamic(func() {
			if a.paletteMode.Get() == 1 {
				a.renderProjectPickerContent()
			} else {
				a.renderSearchPaletteContent()
			}
		})
	})
}

func (a *App) commitPickerPath(hostID, rawPath string) {
	p := expandUserPath(rawPath)
	if p == "" {
		return
	}
	h := a.hostByIDPeek(hostID)
	if h.Kind != client.HostRemote {
		fi, err := os.Stat(p)
		if err != nil || !fi.IsDir() {
			a.pickerErr.Set(a.strPeek().NoMatches)
			return
		}
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
	}
	a.pickerErr.Set("")
	a.paletteOpen.Set(false)
	a.addWorkspacePath(hostID, p, a.pickerAutoSession, a.pickerPushMobile)
}

func (a *App) renderProjectPickerContent() {
	cp := a.str()
	step := a.pickerStep.Get()
	hostID := a.pickerHostID.Get()
	host := a.hostByIDPeek(hostID)
	hosts := a.hosts.Get()

	// Top input row matching zeron-05-add-project.png
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8),
		s.Padding(12, 14),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
	).Children(func() {
		glyph(icSearch, 15, colTextTertiary)

		// Breadcrumb chip: "新建项目"
		myui.Row().Style(
			s.Padding(3, 8), s.Radius(6), s.Background(colSurfaceSubtle),
			s.BorderWidth(1), s.BorderColor(colHairline), s.NoShrink(true),
		).Children(func() {
			myui.Text(cp.AddProject).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
		})

		if step == 1 && host.ID != "" {
			chip := myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5),
				s.Padding(3, 8), s.Radius(6), s.Background(colSurfaceSubtle),
				s.BorderWidth(1), s.BorderColor(colHairline), s.NoShrink(true),
				s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer),
			).Focusable().Role(myui.RoleButton).Label(cp.SelectHostStep).
				OnClick(func() {
					a.pickerStep.Set(0)
					a.paletteQuery.Set("")
					a.pickerErr.Set("")
				})
			chip.Children(func() {
				glyph(icLaptop, 12, colTextSecondary)
				myui.Text(host.Name).Style(s.FontSize(12), s.TextColor(colTextSecondary))
			})
		}

		placeholder := cp.SearchHostHint
		if step == 1 {
			if host.Kind == client.HostRemote {
				placeholder = cp.RemoteDirHint
			} else {
				placeholder = cp.BrowseDirHint
			}
		}
		inp := myui.TextInput(a.paletteQuery).Placeholder(placeholder).OnSubmit(func() {
			a.handlePickerSubmit()
		})
		inp.Label("Project picker search").Style(
			s.Grow(1), s.MinWidth(0), s.Height(28),
			s.Background(s.Transparent), s.BorderWidth(0), s.Padding(0), s.FontSize(13.5),
		)
	})

	// Body
	if step == 0 {
		// Step 1: Host selection (exact zeron-05-add-project.png)
		q := strings.ToLower(strings.TrimSpace(a.paletteQuery.Get()))
		myui.Column().Style(s.Padding(8, 10, 10, 10), s.Gap(4)).Children(func() {
			myui.Text(cp.Devices).Style(
				s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(colTextTertiary),
				s.Padding(2, 8, 4, 8),
			)
			matched := 0
			for _, h := range hosts {
				h := h
				if h.ConnState != client.ConnConnected {
					continue
				}
				if q != "" && !strings.Contains(strings.ToLower(h.Name), q) && !strings.Contains(strings.ToLower(h.OS), q) {
					continue
				}
				matched++
				row := myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
					s.Padding(9, 10), s.Radius(8), s.Gap(10),
					s.Background(colSurfaceSubtle), s.Hover(s.Background(colRowHover)),
					s.Cursor(s.CursorPointer),
				).Focusable().Role(myui.RoleButton).Label(h.Name).
					OnClick(func() {
						a.pickerHostID.Set(h.ID)
						a.pickerStep.Set(1)
						a.paletteQuery.Set("")
						a.pickerErr.Set("")
						a.initPickerDirForHost(h.ID)
					})
				row.Children(func() {
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(9), s.Grow(1), s.MinWidth(0)).Children(func() {
						ic := icLaptop
						if h.Kind == client.HostRemote {
							ic = icServer
						}
						glyph(ic, 15, colTextSecondary)
						myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
							myui.Text(h.Name).Style(s.FontSize(13), s.FontWeight(s.Medium))
							if h.OS != "" {
								myui.Text(h.OS).Style(s.FontSize(11), s.TextColor(colTextTertiary))
							}
						})
					})
					glyph(icChevRight, 14, colTextTertiary)
				})
			}
			if matched == 0 {
				myui.Text(cp.NoMatches).Style(s.FontSize(12.5), s.TextColor(colTextTertiary), s.Padding(12, 8))
			}
		})
	} else if host.Kind == client.HostRemote {
		// Remote host: clean path entry
		myui.Column().Style(s.Padding(14, 16), s.Gap(10)).Children(func() {
			myui.Text(cp.RemoteDirHint).Style(s.FontSize(12), s.TextColor(colTextSecondary))
			myui.Show(func() bool { return a.pickerErr.Get() != "" }, func() {
				myui.Text(a.pickerErr).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
			})
			myui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End)).Children(func() {
				quietActionPill(cp.AddCurrentDir, true, func() {
					a.commitPickerPath(host.ID, a.paletteQuery.Peek())
				})
			})
		})
	} else {
		// Local host: live interactive directory browser + direct absolute path paste support
		curDir := a.pickerDir.Get()
		if curDir == "" {
			curDir = defaultLocalBrowseDir()
		}
		q := strings.TrimSpace(a.paletteQuery.Get())
		directPath := ""
		filterText := q
		if strings.HasPrefix(q, "/") || strings.HasPrefix(q, "~") {
			expanded := expandUserPath(q)
			if fi, err := os.Stat(expanded); err == nil && fi.IsDir() {
				directPath = expanded
				curDir = expanded
				filterText = ""
			} else {
				parent := filepath.Dir(expanded)
				if fi, err := os.Stat(parent); err == nil && fi.IsDir() {
					curDir = parent
					filterText = filepath.Base(expanded)
				}
			}
		}

		// Current directory header + quick-jump pills + "Add this folder" primary button
		myui.Column().Style(
			s.Padding(10, 14, 8, 14), s.Gap(8),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
		).Children(func() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.Grow(1), s.MinWidth(0)).Children(func() {
					glyph(icFolder, 14, colTextSecondary)
					myui.Text(shortenHomePath(curDir)).Style(
						s.Font("monospace"), s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text),
						s.MaxLines(1), s.MinWidth(0), s.Grow(1),
					)
				})
				targetPath := curDir
				if directPath != "" {
					targetPath = directPath
				}
				quietActionPill(cp.AddCurrentDir, true, func() {
					a.commitPickerPath(host.ID, targetPath)
				})
			})

			// Quick jump shortcuts (~, Desktop, Documents, Projects...)
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
				for _, qd := range quickLocalDirs() {
					qd := qd
					active := filepath.Clean(curDir) == filepath.Clean(qd.path)
					bg := colSurfaceSubtle
					if active {
						bg = colRowSelected
					}
					el := myui.Row().Style(
						s.Padding(3, 8), s.Radius(6), s.Background(bg),
						s.BorderWidth(1), s.BorderColor(colHairline),
						s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer),
					).Focusable().Role(myui.RoleButton).Label(qd.label).
						OnClick(func() {
							a.pickerDir.Set(qd.path)
							a.paletteQuery.Set("")
							a.pickerErr.Set("")
						})
					el.Children(func() {
						myui.Text(qd.label).Style(s.FontSize(11.5), s.TextColor(colTextSecondary))
					})
				}
			})
		})

		myui.Show(func() bool { return a.pickerErr.Get() != "" }, func() {
			myui.Text(a.pickerErr).Style(s.FontSize(12), s.TextColor(s.Palette.Danger), s.Padding(6, 14, 0, 14))
		})

		// Subdirectory list
		dirs := listSubdirectories(curDir, filterText)
		parentDir := filepath.Dir(curDir)
		canGoUp := parentDir != curDir

		myui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(280)).Children(func() {
			myui.Column().Style(s.Padding(6, 8, 8, 8), s.Gap(2)).Children(func() {
				if canGoUp {
					upRow := myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(9),
						s.Padding(7, 10), s.Radius(7),
						s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer),
					).Focusable().Role(myui.RoleButton).Label(cp.ParentDir).
						OnClick(func() {
							a.pickerDir.Set(parentDir)
							a.paletteQuery.Set("")
							a.pickerErr.Set("")
						})
					upRow.Children(func() {
						glyph(icArrowLeft, 13.5, colTextTertiary)
						myui.Text("..  "+cp.ParentDir).Style(s.FontSize(12.5), s.TextColor(colTextSecondary))
					})
				}

				for _, d := range dirs {
					d := d
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
						s.Padding(6, 10), s.Radius(7), s.Gap(8),
						s.Hover(s.Background(colRowHover)),
					).Children(func() {
						openRow := myui.Row().Style(
							s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(9),
							s.Grow(1), s.MinWidth(0), s.Cursor(s.CursorPointer),
						).Focusable().Role(myui.RoleButton).Label(d.name).
							OnClick(func() {
								a.pickerDir.Set(d.path)
								a.paletteQuery.Set("")
								a.pickerErr.Set("")
							})
						openRow.Children(func() {
							glyph(icFolder, 14, colTextSecondary)
							myui.Text(d.name).Style(s.FontSize(13), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
							if d.isGit {
								myui.Row().Style(
									s.Padding(1, 6), s.Radius(5), s.Background(colSurfaceSubtle),
									s.BorderWidth(1), s.BorderColor(colHairline), s.NoShrink(true),
								).Children(func() {
									myui.Text(cp.GitRepoBadge).Style(s.FontSize(10.5), s.TextColor(colTextTertiary))
								})
							}
						})
						addSub := myui.Row().Style(
							s.Padding(3, 8), s.Radius(6),
							s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
							s.Hover(s.Background(colRowSelected)), s.Cursor(s.CursorPointer), s.NoShrink(true),
						).Focusable().Role(myui.RoleButton).Label(cp.AddProject + " " + d.name).
							OnClick(func() { a.commitPickerPath(host.ID, d.path) })
						addSub.Children(func() {
							myui.Text("+ "+cp.AddProject).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
						})
					})
				}

				if len(dirs) == 0 && !canGoUp {
					myui.Text(cp.NoMatches).Style(s.FontSize(12.5), s.TextColor(colTextTertiary), s.Padding(14, 10))
				}
			})
		})
	}

	// Footer hint bar (matching zeron-05-add-project.png)
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
		s.Padding(8, 14), s.Gap(10),
		s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
	).Children(func() {
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(12)).Children(func() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5)).Children(func() {
				keycapBadge("↵")
				myui.Text(cp.OpenDirHint).Style(s.FontSize(11.5), s.TextColor(colTextTertiary))
			})
			if step == 1 && host.Kind != client.HostRemote && a.pickDirectory != nil {
				sysBtn := myui.Row().Style(
					s.Padding(2, 7), s.Radius(6),
					s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer),
				).Focusable().Role(myui.RoleButton).Label(cp.UseSystemPicker).
					OnClick(func() {
						a.paletteOpen.Set(false)
						a.pickAndAddWorkspace(host.ID, a.pickerAutoSession, a.pickerPushMobile)
					})
				sysBtn.Children(func() {
					myui.Text(cp.UseSystemPicker).Style(s.FontSize(11.5), s.TextColor(colTextSecondary))
				})
			}
		})
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5)).Children(func() {
			keycapBadge("esc")
			myui.Text(cp.CloseHint).Style(s.FontSize(11.5), s.TextColor(colTextTertiary))
		})
	})
}

func (a *App) handlePickerSubmit() {
	step := a.pickerStep.Peek()
	q := strings.TrimSpace(a.paletteQuery.Peek())
	if step == 0 {
		qLow := strings.ToLower(q)
		for _, h := range a.connectedHostsPeek() {
			if qLow == "" || strings.Contains(strings.ToLower(h.Name), qLow) {
				a.pickerHostID.Set(h.ID)
				a.pickerStep.Set(1)
				a.paletteQuery.Set("")
				a.pickerErr.Set("")
				a.initPickerDirForHost(h.ID)
				return
			}
		}
		return
	}
	hostID := a.pickerHostID.Peek()
	h := a.hostByIDPeek(hostID)
	if h.Kind == client.HostRemote {
		a.commitPickerPath(hostID, q)
		return
	}
	if strings.HasPrefix(q, "/") || strings.HasPrefix(q, "~") {
		a.commitPickerPath(hostID, q)
		return
	}
	curDir := a.pickerDir.Peek()
	if curDir == "" {
		curDir = defaultLocalBrowseDir()
	}
	if q != "" {
		dirs := listSubdirectories(curDir, q)
		if len(dirs) > 0 {
			a.pickerDir.Set(dirs[0].path)
			a.paletteQuery.Set("")
			a.pickerErr.Set("")
			return
		}
	}
	a.commitPickerPath(hostID, curDir)
}

type paletteItem struct {
	icon     *myui.SVG
	provider client.Provider
	useAgent bool
	title    string
	subtitle string
	shortcut string
	run      func()
}

func (a *App) renderSearchPaletteContent() {
	cp := a.str()
	q := strings.ToLower(strings.TrimSpace(a.paletteQuery.Get()))
	scope := a.paletteScope.Get()
	hosts := a.hosts.Get()
	wsMap := a.workspacesByH.Get()
	sessMap := a.sessionsByH.Get()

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

	var cmds []paletteItem
	allCmds := []paletteItem{
		{icon: icPlus, title: cp.NewSession, shortcut: "⌘ N", run: func() { a.paletteOpen.Set(false); a.createSession("", "", false) }},
		{icon: icFolderPlus, title: cp.AddProject, shortcut: "⇧ ⌘ N", run: func() { a.openProjectPicker("", true, false) }},
		{icon: icPanelLeft, title: cp.SidebarToggle, shortcut: "⌘ B", run: func() { a.paletteOpen.Set(false); a.sidebarOpen.Update(func(v bool) bool { return !v }) }},
		{icon: icPanelRight, title: cp.InspectorToggle, shortcut: "⌘ I", run: func() { a.paletteOpen.Set(false); a.inspectorOpen.Update(func(v bool) bool { return !v }) }},
		{icon: icSettings, title: cp.Settings, shortcut: "⌘ ,", run: func() { a.paletteOpen.Set(false); a.visitSettings(a.settingsSection.Peek()) }},
	}
	for _, it := range allCmds {
		if match(it.title) {
			cmds = append(cmds, it)
		}
	}

	var sessions []paletteItem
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
						a.openAndRevealSession(sess.Key(), false)
					},
				})
			}
		}
	}

	var projects []paletteItem
	for _, h := range hosts {
		h := h
		for _, ws := range wsMap[h.ID] {
			ws := ws
			sub := fmt.Sprintf("%s · %s", h.Name, ws.RootPath)
			if match(ws.Name, ws.RootPath, h.Name) {
				projects = append(projects, paletteItem{
					icon:     icFolder,
					title:    ws.Name,
					subtitle: sub,
					run: func() {
						a.paletteOpen.Set(false)
						a.createSession(h.ID, ws.ID, false)
					},
				})
			}
		}
	}

	var settingsItems []paletteItem
	allSettings := []struct {
		title string
		sec   int
	}{
		{cp.Settings + ": " + cp.Appearance, settingsSecAppearance},
		{cp.Settings + ": " + cp.Devices, settingsSecHosts},
		{cp.Settings + ": " + cp.Agents, settingsSecProviders},
		{cp.Settings + ": " + cp.Workspaces, settingsSecWorkspaces},
		{cp.Settings + ": " + cp.Shortcuts, settingsSecShortcuts},
		{cp.Settings + ": " + sideActivity[a.lang.Get()], settingsSecActivity},
	}
	for _, st := range allSettings {
		st := st
		if match(st.title) {
			settingsItems = append(settingsItems, paletteItem{
				icon:  settingsIcons[st.sec],
				title: st.title,
				run: func() {
					a.paletteOpen.Set(false)
					a.visitSettings(st.sec)
				},
			})
		}
	}

	firstRun := func() func() {
		lists := [][]paletteItem{cmds, sessions, projects, settingsItems}
		if scope == 1 {
			lists = [][]paletteItem{sessions}
		} else if scope == 2 {
			lists = [][]paletteItem{projects}
		} else if scope == 3 {
			lists = [][]paletteItem{cmds}
		} else if scope == 4 {
			lists = [][]paletteItem{settingsItems}
		}
		for _, l := range lists {
			if len(l) > 0 {
				return l[0].run
			}
		}
		return nil
	}()

	// Top search bar (matching zeron-12-search.png)
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(9),
		s.Padding(12, 14),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
	).Children(func() {
		glyph(icSearch, 15, colTextTertiary)
		inp := myui.TextInput(a.paletteQuery).Placeholder(cp.SearchPaletteHint).OnSubmit(func() {
			if firstRun != nil {
				firstRun()
			}
		})
		inp.Label("Command palette search").Style(
			s.Grow(1), s.MinWidth(0), s.Height(28),
			s.Background(s.Transparent), s.BorderWidth(0), s.Padding(0), s.FontSize(13.5),
		)
	})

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
			shown := 0
			if (scope == 0 || scope == 3) && len(cmds) > 0 {
				paletteGroup(cp.ScopeCommands, cmds)
				shown += len(cmds)
			}
			if (scope == 0 || scope == 1) && len(sessions) > 0 {
				paletteGroup(cp.Sessions, sessions)
				shown += len(sessions)
			}
			if (scope == 0 || scope == 2) && len(projects) > 0 {
				paletteGroup(cp.Workspaces, projects)
				shown += len(projects)
			}
			if (scope == 0 || scope == 4) && len(settingsItems) > 0 {
				paletteGroup(cp.Settings, settingsItems)
				shown += len(settingsItems)
			}
			if shown == 0 {
				myui.Text(cp.NoMatches).Style(s.FontSize(12.5), s.TextColor(colTextTertiary), s.Padding(16, 10))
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
}

func paletteScopeTab(label string, active bool, onClick func()) {
	bg := s.Transparent
	col := colTextSecondary
	w := s.Regular
	if active {
		bg = colRowSelected
		col = s.Palette.Text
		w = s.Medium
	}
	el := myui.Row().Style(
		s.Padding(4, 9), s.Radius(6),
		s.Background(bg), s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer),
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
				s.Padding(7, 10), s.Radius(8), s.Gap(10),
				s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer),
			).Focusable().Role(myui.RoleButton).Label(it.title).OnClick(it.run)
			row.Children(func() {
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(9), s.Grow(1), s.MinWidth(0)).Children(func() {
					if it.useAgent {
						agentMark(it.provider, 14)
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
