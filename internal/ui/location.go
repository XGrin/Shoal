package ui

import (
	"context"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

type branchState uint8

const (
	branchesReady branchState = iota
	branchesLoading
	branchesOffline
	branchesFailed
)

type locationLoadKey struct {
	offline      bool
	hostID       string
	workspaceID  string
	root, branch string
	draft        bool
	paths        locationPaths
}

func sameLocationPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if ca == cb {
		return true
	}
	ra, errA := filepath.EvalSymlinks(ca)
	rb, errB := filepath.EvalSymlinks(cb)
	return errA == nil && errB == nil && ra == rb
}

type locationPaths struct{ remote, windows bool }

func pathsFor(h client.Host) locationPaths {
	return locationPaths{h.Kind == client.HostRemote, strings.EqualFold(h.OS, "windows")}
}
func (p locationPaths) same(a, b string) bool {
	if !p.remote {
		return sameLocationPath(a, b)
	}
	if a == "" || b == "" {
		return false
	}
	if p.windows {
		return strings.EqualFold(path.Clean(strings.ReplaceAll(a, `\`, "/")), path.Clean(strings.ReplaceAll(b, `\`, "/")))
	}
	return path.Clean(a) == path.Clean(b)
}
func checkoutRef(tree client.Worktree) string {
	if tree.Branch != "" {
		return tree.Branch
	}
	if tree.Head != "" {
		return "HEAD · " + tree.Head[:min(len(tree.Head), 8)]
	}
	return "HEAD"
}

func isNamedBranchRef(ref string) bool {
	return strings.HasPrefix(ref, "refs/heads/") || strings.HasPrefix(ref, "refs/remotes/")
}

func locationRef(paths locationPaths, ws client.Workspace, loc client.SessionLocation, trees []client.Worktree, lang Lang) string {
	if loc.NewWorktree {
		label := [2]string{"工作树", "Worktree"}[lang]
		if branch, ok := strings.CutPrefix(loc.WorktreeBase, "refs/heads/"); ok {
			return label + " · " + branch
		}
		if branch, ok := strings.CutPrefix(loc.WorktreeBase, "refs/remotes/"); ok {
			return label + " · " + branch
		}
		if loc.WorktreeBase != "" {
			return label + " · " + loc.WorktreeBase[:min(8, len(loc.WorktreeBase))]
		}
		for _, tree := range trees {
			if paths.same(tree.Path, ws.RootPath) && tree.Branch != "" {
				return label + " · " + tree.Branch
			}
		}
		return label
	}
	if branch, ok := strings.CutPrefix(loc.WorktreeBase, "refs/heads/"); ok {
		return branch
	}
	if branch, ok := strings.CutPrefix(loc.WorktreeBase, "refs/remotes/"); ok {
		return branch
	}
	path := loc.WorktreePath
	if path == "" {
		path = ws.RootPath
	}
	for _, tree := range trees {
		if paths.same(tree.Path, path) {
			if tree.Branch == "" && paths.same(tree.Path, ws.RootPath) {
				return [2]string{"无引用", "No ref"}[lang]
			}
			return checkoutRef(tree)
		}
	}
	if !paths.same(path, ws.RootPath) {
		return [2]string{"工作树", "Worktree"}[lang]
	}
	return ws.Branch
}

const (
	branchViewHeight  = 220
	branchEmptyHeight = 128
	locationOffset    = 6
	// Heading, three picker rows, search field, insets and dividers.
	locationChrome = 80 + 3*pickerRowHeight
)

type locationBranch struct {
	name, ref, path string
	current, remote bool
}

// A checked-out ref also appears in the repository's branch list. Prefer its checkout.
func locationBranches(paths locationPaths, root string, trees []client.Worktree) []locationBranch {
	var refs []locationBranch
	seen := make(map[string]bool)
	addLocal := func(name, path string, current bool) {
		if name == "" {
			return
		}
		ref := "refs/heads/" + name
		if seen[ref] {
			return
		}
		seen[ref] = true
		refs = append(refs, locationBranch{name: name, ref: ref, path: path, current: current})
	}
	for _, tree := range trees {
		if paths.same(tree.Path, root) {
			addLocal(tree.Branch, tree.Path, true)
		}
	}
	for _, tree := range trees {
		addLocal(tree.Branch, tree.Path, false)
	}
	if len(trees) > 0 {
		for _, name := range trees[0].Branches {
			addLocal(name, "", false)
		}
		for _, name := range trees[0].RemoteBranches {
			if name == "" || !strings.Contains(name, "/") {
				continue
			}
			ref := "refs/remotes/" + name
			if seen[ref] {
				continue
			}
			seen[ref] = true
			refs = append(refs, locationBranch{name: name, ref: ref, remote: true})
		}
	}
	return refs
}

func (a *App) locationTrigger(showLabels func() bool) {
	myui.DynamicOn(func() locationLoadKey {
		ws, h := a.currentWorkspace(), a.chatTargetHost()
		return locationLoadKey{paths: pathsFor(h), offline: h.ConnState != client.ConnConnected, hostID: h.ID, workspaceID: ws.ID, root: ws.RootPath, branch: ws.Branch, draft: a.activeKey.Get().SessionID == ""}
	}, func(key locationLoadKey) {
		manager, ok := a.client.(client.SessionLocationManager)
		canLoad := ok && key.workspaceID != "" && !key.offline
		initial := branchesReady
		if key.offline {
			initial = branchesOffline
		} else if canLoad {
			initial = branchesLoading
		}
		state := myui.NewSignal(initial)
		branchErr := myui.NewSignal("")
		trees := myui.NewSignalFunc[[]client.Worktree](nil, nil)
		refs := myui.NewMemoFunc(func() []locationBranch { return locationBranches(key.paths, key.root, trees.Get()) }, nil)
		mounted := true
		myui.OnCleanup(func() { mounted = false })
		var reqSeq uint64
		// A cancelled write can close the shared WebSocket. Ignore stale replies on the UI thread.
		fetch := func() {
			reqSeq++
			seq := reqSeq
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
				defer cancel()
				result, err := manager.Worktrees(ctx, key.hostID, key.workspaceID)
				a.postUI(func() {
					if !mounted || seq != reqSeq {
						return
					}
					trees.Set(result)
					if err != nil {
						branchErr.Set(formatClientErr(a.strPeek(), err))
						state.Set(branchesFailed)
					} else {
						branchErr.Set("")
						state.Set(branchesReady)
					}
				})
			}()
		}
		retry := func() {
			if !canLoad || state.Peek() == branchesLoading {
				return
			}
			state.Set(branchesLoading)
			branchErr.Set("")
			fetch()
		}
		if canLoad {
			fetch()
		}
		label := func() string {
			host, ws := a.chatTargetHost(), a.currentWorkspace()
			parts := []string{host.Name}
			if ws.ID == "" {
				if a.activeSessionProjectRemoved() {
					return strings.Join(append(parts, projRemovedLabel[a.lang.Get()]), "  ›  ")
				}
				return strings.Join(append(parts, a.str().NoProject), "  ›  ")
			}
			parts = append(parts, ws.Name)
			sess := a.activeSess.Get()
			loc := a.draftLocation.Get()
			if sess.ID != "" {
				loc = client.SessionLocation{WorktreePath: sess.CWD}
			}
			ref := locationRef(key.paths, ws, loc, trees.Get(), a.lang.Get())
			if ref != "" {
				parts = append(parts, ref)
			}
			return strings.Join(parts, "  ›  ")
		}
		ctx := myui.Current()
		side := myui.NewSignal(myui.SideBottom)
		button := myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
			s.Height(pickerDimension(26, 44)), s.Padding(0, 8), s.Radius(rheaRadiusControl), s.MinWidth(0),
			s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
			s.When(a.locationMenuOpen.Get, s.Background(colRowHover)),
			s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Label(label).Tooltip(func() string {
			if showLabels() {
				return ""
			}
			return label()
		})
		onActivate := suppressAutoFocusRing(button, a.locationMenuOpen)
		button.OnClick(func() {
			onActivate()
			h := a.chatTargetHostPeek()
			if key.draft && !ok {
				a.openProjectPicker(h.ID, true, false)
				return
			}
			if a.locationMenuOpen.Peek() {
				a.locationMenuOpen.Set(false)
				return
			}
			// Choose once against the full list so loading and filtering never flip the panel.
			bounds := button.Bounds()
			below := ctx.Size().Peek().Height - bounds.Y - bounds.H
			preferred := myui.SideBottom
			listHeight := branchViewHeight
			if state.Peek() == branchesReady {
				n := len(refs.Peek())
				// A search can replace a short list with the empty state.
				listHeight = min(branchViewHeight, max(branchEmptyHeight, n*pickerRowHeight))
			}
			if key.draft && key.workspaceID != "" && below < float32(locationChrome+listHeight+locationOffset+4) && bounds.Y > below {
				preferred = myui.SideTop
			}
			side.Set(preferred)
			if canLoad && state.Peek() == branchesFailed {
				retry()
			}
			a.locationMenuOpen.Set(true)
		})
		button.Children(func() {
			glyph(icFolder, 12, colTextSecondary)
			myui.Show(showLabels, func() {
				myui.Text(label).Style(s.FontSize(12), s.FontWeight(s.Medium), s.MaxLines(1), s.MinWidth(0), s.TextColor(colTextSecondary))
			})
		})
		myui.DynamicOn(side.Get, func(preferred myui.Side) {
			adaptivePicker(button, a.locationMenuOpen, [2]string{"工作位置", "Work location"}[a.lang.Peek()], sheetList, a.lang.Peek(), func(panel myui.Element) {
				render := func(push func(string, func())) { a.locationPicker(state, branchErr, trees, refs.Get, retry, push) }
				compact := myui.Untrack(compactPicker())
				if !compact {
					locationPanel(panel, 280)
				}
				in := ctx.SafeArea().Peek()
				left := button.Bounds().X - in.Left
				right := ctx.Size().Peek().Width - in.Left - in.Right - left - 280
				if compact || max(left, right) < 260+locationOffset+4 {
					pickerPages(a.strPeek().Back, render)
				} else {
					render(nil)
				}
			}, myui.Placement{Side: preferred, Align: s.Start, Offset: locationOffset})
		})
	})
}

// suppressAutoFocusRing prevents a popover's AutoFocus text field from flashing
// a keyboard focus ring on a pointer-clicked trigger when dismissed by pointer
// (e.g. clicking outside). Once closed, FocusRing(true) is restored and keyboard
// Escape dismissal reveals the focus ring on the trigger (WCAG 2.4.7).
// Callers must not attach another OnFocus handler to trigger because MyGo's
// Element.OnFocus replaces previous handlers.
// Follow-up: upstream MyGo popLayer should restore the trigger's pre-open focusVisible.
func suppressAutoFocusRing(trigger myui.Element, open *myui.Signal[bool]) func() {
	ctx := myui.Current()
	// Prime held-key tracking so KeyDown(KeyEscape) observes Escape dismissals.
	myui.Untrack(ctx.KeysDown)
	hidden := false
	mounted := true
	var cancel func()
	stop := func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
	}
	myui.OnCleanup(func() {
		mounted = false
		stop()
	})
	restore := func() {
		if hidden {
			hidden = false
			trigger.FocusRing(true)
		}
	}
	trigger.OnFocus(func(focused bool) {
		if !focused && !open.Peek() {
			restore()
		}
	})
	myui.Watch(open.Get, func(isOpen, prev bool) {
		stop()
		if !isOpen && prev {
			escaped := myui.Untrack(func() bool { return ctx.KeyDown(myui.KeyEscape) })
			if hidden || escaped {
				cancel = ctx.After(0, func() {
					cancel = nil
					if mounted && !open.Peek() {
						restore()
						if escaped {
							trigger.Focus(myui.FocusOptions{FocusVisible: true, PreventScroll: true})
						}
					}
				})
			}
		}
	})
	return func() {
		stop()
		if !trigger.FocusVisible() {
			hidden = true
			trigger.FocusRing(false)
		} else {
			restore()
		}
	}
}

func locationPanel(panel myui.Element, width float32) {
	panel.Style(s.Width(width), pickerSurface())
}

func locationRow(icon *myui.SVG, title, detail string, selected bool, action func()) myui.Element {
	return locationRowItem(icon, nil, title, detail, selected, action)
}

func locationProjectRow(ws client.Workspace, title, detail string, selected bool, action func()) myui.Element {
	return locationRowItem(nil, &ws, title, detail, selected, action)
}

func locationRowItem(icon *myui.SVG, ws *client.Workspace, title, detail string, selected bool, action func()) myui.Element {
	row := myui.Row().Style(s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Gap(8),
		s.MinHeight(pickerDimension(pickerRowHeight, 48)), s.NoShrink(true), s.Padding(4, 10), s.Radius(rheaRadiusControl))
	if action != nil {
		row.Style(s.Cursor(s.CursorPointer), s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed))).Focusable().Role(myui.RoleButton).Label(title).OnClick(action)
	} else {
		row.Style(s.Opacity(.5))
	}
	if detail != "" {
		row.Style(s.Padding(9, 10))
	}
	if selected {
		row.Style(s.Background(colRowSelected), s.Hover(s.Background(colRowSelected)))
	}
	row.Children(func() {
		if icon != nil {
			glyph(icon, 15, colTextSecondary)
		} else if ws != nil && ws.ID != "" {
			projectTile(*ws, 18)
		} else {
			projectTile(client.Workspace{Name: title}, 18)
		}
		myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
			myui.Text(title).Style(s.MaxLines(1), s.FontSize(13), s.TextColor(s.Palette.Text))
			if detail != "" {
				myui.Text(detail).Style(s.FontSize(12), s.TextColor(colTextSecondary))
			}
		})
	})
	if selected {
		row.Children(func() { glyph(icCheck, 14, colBarInk) })
	}
	return row
}

func (a *App) locationPicker(state *myui.Signal[branchState], branchErr *myui.Signal[string], trees *myui.Signal[[]client.Worktree], refs func() []locationBranch, retry func(), push func(string, func())) {
	lang := a.lang.Peek()

	query := myui.NewSignal("")
	choose := func(loc client.SessionLocation) {
		a.draftLocation.Set(loc)
		a.locationMenuOpen.Set(false)
	}
	myui.Text([2]string{"工作位置", "Work location"}[lang]).Style(s.FontSize(11), s.FontWeight(s.Medium),
		s.TextColor(colTextSecondary), s.Padding(5, 8, 6))
	myui.DynamicOn(func() client.Workspace { return a.currentWorkspace() }, func(ws client.Workspace) {
		h := a.chatTargetHostPeek()
		paths := pathsFor(h)
		local := [2]string{"本地检出", "Local checkout"}[lang]
		isolated := [2]string{"工作树", "Worktree"}[lang]
		if sess := a.activeSess.Peek(); sess.ID != "" {
			locationRow(icLaptop, h.Name, "", false, nil)
			if ws.ID == "" {
				lbl := a.strPeek().NoProject
				if sess.WorkspaceID != "" && h.ConnState == client.ConnConnected {
					lbl = projRemovedLabel[lang]
				}
				locationRow(icFolder, lbl, "", false, nil)
				return
			}
			locationProjectRow(ws, ws.Name, "", false, nil)
			if sess.CWD != "" && !paths.same(sess.CWD, ws.RootPath) {
				locationRow(icWorktree, isolated, "", false, nil)
			} else {
				locationRow(icFolder, local, "", false, nil)
			}
			return
		}
		var active *myui.Signal[bool]
		submenu := func(icon *myui.SVG, wsIcon *client.Workspace, title string, build func()) {
			if push != nil {
				row := locationRowItem(icon, wsIcon, title, "", false, func() { push(title, build) })
				row.Children(func() { glyph(icChevRight, 13, colTextSecondary) })
				return
			}
			open := myui.NewSignal(false)
			ctx := myui.Current()
			var cancel func()
			stop := func() {
				if cancel != nil {
					cancel()
					cancel = nil
				}
			}
			myui.OnCleanup(stop)
			// A tap ends hover as the finger lifts. Only hover-opened menus
			// need the delay for crossing the gap to the child panel.
			activated := false
			hover := func(over bool) {
				stop()
				if !over && !activated {
					cancel = ctx.After(180*time.Millisecond, func() { open.Set(false) })
				}
			}
			show := func() {
				if active != nil && active != open {
					active.Set(false)
				}
				active = open
				open.Set(true)
			}
			row := locationRowItem(icon, wsIcon, title, "", false, func() {
				stop()
				activated = true
				show()
			})
			row.OnHover(func(inside bool) {
				if inside {
					activated = false
				}
				hover(inside)
				if inside {
					show()
				}
			}).Style(s.When(open.Get, s.Background(colRowHover)))
			row.Children(func() { glyph(icChevRight, 13, colTextSecondary) })
			myui.PopoverBase(row, open, func(panel myui.Element) {
				panel.OnHover(hover)
				locationPanel(panel, 260)
				panel.Style(popoverMotionFor(myui.SideRight))
				build()
			}, myui.Placement{Side: myui.SideRight, Align: s.Start, Offset: 6})
		}
		submenu(icLaptop, nil, h.Name, func() {
			for _, host := range a.hosts.Peek() {
				if a.lane != nil && a.lane.panel != nil && host.ID != a.lane.panel.host {
					continue
				}
				locationRow(icLaptop, host.Name, "", host.ID == h.ID, func() {
					if host.ID == h.ID {
						a.locationMenuOpen.Set(false)
						return
					}
					a.locationMenuOpen.Set(false)
					draft := a.draft.Peek()
					if _, ok := a.client.(client.SessionLocationManager); ok && len(a.workspacesByH.Peek()[host.ID]) == 0 {
						a.draftWithoutProject(host.ID, false)
					} else {
						a.createSession(host.ID, "", false)
					}
					a.draft.Set(draft)
				}).Disabled(host.ConnState != client.ConnConnected)
			}
		})
		project := ws.Name
		var projectIcon *myui.SVG
		var projectWS *client.Workspace
		if project == "" {
			project = a.strPeek().NoProject
			projectIcon = icFolder
		} else {
			wsCopy := ws
			projectWS = &wsCopy
		}
		submenu(projectIcon, projectWS, project, func() {
			filter := myui.NewSignal("")
			debouncedFilter := debouncedString(filter, searchDebounceDelay)
			embeddedSearch(filter, func() string { return projFindPlaceholder[lang] }, lang, false)
			myui.ScrollView().Scrollbars(false).Style(s.Width(s.Fill), s.Gap(4), s.MaxHeight(180)).Children(func() {
				myui.Dynamic(func() {
					q := strings.ToLower(strings.TrimSpace(debouncedFilter.Get()))
					for _, target := range a.workspacesByH.Get()[h.ID] {
						if q == "" || strings.Contains(strings.ToLower(target.Name), q) {
							locationProjectRow(target, target.Name, "", target.ID == ws.ID, func() {
								a.draftWorkspaceID.Set(target.ID)
								choose(client.SessionLocation{})
							})
						}
					}
				})
			})
			locationRow(icClose, [2]string{"不在项目中工作", "Work without a project"}[lang], "", ws.ID == "", func() {
				a.draftWorkspaceID.Set("")
				choose(client.SessionLocation{NoProject: true})
			})
			locationRow(icPlus, a.strPeek().AddProject, "", false, func() {
				a.locationMenuOpen.Set(false)
				a.openProjectPicker(h.ID, true, false)
			})
		})
		if ws.ID == "" {
			return
		}
		loc := a.draftLocation.Peek()
		title, icon := local, icFolder
		if loc.NewWorktree || loc.WorktreePath != "" {
			title, icon = isolated, icWorktree
		}
		submenu(icon, nil, title, func() {
			setMode := func(newTree bool) {
				if !newTree && loc.WorktreePath != "" {
					choose(client.SessionLocation{})
					return
				}
				base := loc.WorktreeBase
				for _, tree := range trees.Peek() {
					if !newTree && tree.Branch != "" && base == "refs/heads/"+tree.Branch && !paths.same(tree.Path, ws.RootPath) {
						base = ""
						break
					}
					if paths.same(tree.Path, loc.WorktreePath) {
						base = tree.Head
						if tree.Branch != "" {
							base = "refs/heads/" + tree.Branch
						}
						break
					}
				}
				if !newTree && !isNamedBranchRef(base) {
					base = ""
				}
				choose(client.SessionLocation{NewWorktree: newTree, WorktreeBase: base})
			}
			locationRow(icFolder, local, [2]string{"在项目自己的文件夹中工作。", "Work in the project folder."}[lang],
				icon == icFolder, func() { setMode(false) })
			locationRow(icWorktree, isolated, [2]string{"拥有独立分支的隔离副本。", "An isolated copy with its own branch."}[lang],
				icon == icWorktree, func() { setMode(true) }).
				Disabled(func() bool { return state.Get() != branchesReady || len(trees.Get()) == 0 })
		})

		debouncedQuery := debouncedString(query, searchDebounceDelay)
		search := embeddedSearch(query, func() string { return branchSearchLabel[lang] }, lang, true)
		var rows []locationBranch
		var reveal func(int)
		pick := func(ref locationBranch) {
			loc := a.draftLocation.Peek()
			switch {
			case loc.NewWorktree:
				choose(client.SessionLocation{NewWorktree: true, WorktreeBase: ref.ref})
			case ref.current:
				choose(client.SessionLocation{})
			case ref.path != "":
				choose(client.SessionLocation{WorktreePath: ref.path})
			default:
				choose(client.SessionLocation{WorktreeBase: ref.ref})
			}
		}
		var cursor *myui.Signal[int]
		search.OnTextKey(func(k myui.TextKey) bool {
			if k.Mods != 0 {
				return false
			}
			if k.Key == myui.KeyEnter && query.Peek() != debouncedQuery.Peek() {
				filter := strings.ToLower(strings.TrimSpace(query.Peek()))
				for _, ref := range myui.Untrack(refs) {
					if strings.Contains(strings.ToLower(ref.name), filter) {
						pick(ref)
						return true
					}
				}
				return true
			}
			if len(rows) == 0 {
				return k.Key == myui.KeyEnter || k.Key == myui.KeyUp || k.Key == myui.KeyDown
			}
			i := cursor.Peek()
			switch k.Key {
			case myui.KeyDown:
				i = (i + 1) % len(rows)
			case myui.KeyUp:
				if i <= 0 {
					i = len(rows)
				}
				i--
			case myui.KeyEnter:
				pick(rows[i])
				return true
			default:
				return false
			}
			cursor.Set(i)
			reveal(i)
			return true
		})
		myui.Dynamic(func() {
			status := state.Get()
			errMsg := ""
			if branchErr != nil {
				errMsg = branchErr.Get()
			}
			list := refs()
			curLoc := a.draftLocation.Get()
			term := strings.TrimSpace(debouncedQuery.Get())
			filter := strings.ToLower(term)
			rows = nil
			selectedIndex := 0
			selectedRef := ""
			for _, ref := range list {
				if !strings.Contains(strings.ToLower(ref.name), filter) {
					continue
				}
				selected := curLoc.WorktreeBase == ref.ref ||
					(!ref.remote && paths.same(ref.path, curLoc.WorktreePath)) ||
					(ref.current && curLoc.WorktreePath == "" && curLoc.WorktreeBase == "")
				index := len(rows)
				if selected {
					selectedRef = ref.ref
					if filter == "" {
						selectedIndex = index
					}
				}
				rows = append(rows, ref)
			}
			cursor = myui.NewSignal(selectedIndex)
			if len(rows) > 0 {
				rowHeight := pickerDimension(pickerRowHeight, 48)
				list := myui.List(rows, func(r locationBranch) string { return r.ref }, func(ref locationBranch, r myui.ListRow) {
					icon := icGitBranch
					if ref.remote {
						icon = icCloud
					}
					row := locationRow(icon, ref.name, "", false, func() { pick(ref) })
					row.Style(s.Dynamic(func() s.Attr { return selectableRow(cursor.Get() == r.Index()) })).OnPointerMove(func(x, y float32) { cursor.Set(r.Index()) })
					if ref.ref == selectedRef {
						row.Children(func() { glyph(icCheck, 14, colBarInk) })
					}
					if ref.path != "" {
						tag := isolated
						if ref.current {
							tag = [2]string{"当前", "Current"}[lang]
						}
						row.Children(func() { myui.Text(tag).Style(s.FontSize(11), s.TextColor(colTextSecondary), s.NoShrink(true)) })
					}
				}).RowHeight(rowHeight).Style(s.Width(s.Fill), s.Height(min(branchViewHeight, float32(len(rows))*rowHeight)), s.Background(s.Transparent))
				list.Scrollbars(false)
				reveal = func(i int) { list.ScrollTo(i, 0) }
				reveal(selectedIndex)
			} else {
				myui.Column().Busy(func() bool { return state.Get() == branchesLoading }).Style(s.MinHeight(branchEmptyHeight), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
					title := [2]string{"没有分支", "No branches"}[lang]
					hint := [2]string{"此项目的文件夹中还没有分支。", "This project's folder has none yet."}[lang]
					switch status {
					case branchesLoading:
						loadingMessage([2]string{"正在加载分支…", "Loading branches…"}[lang])
						return
					case branchesOffline:
						title = [2]string{"设备离线", "Device offline"}[lang]
						hint = [2]string{"设备恢复连接后将显示其分支。", "Its branches show once it's back."}[lang]
					case branchesFailed:
						title = [2]string{"无法读取分支", "Couldn't read the branches"}[lang]
						hint = errMsg
						if hint == "" {
							hint = [2]string{"Git 未响应此项目的请求。", "Git didn't answer for this project."}[lang]
						}
						compactErrorState(title, hint, [2]string{"重试", "Retry"}[lang], func() bool { return state.Get() == branchesLoading }, retry)
						return
					default:
						if filter != "" {
							title = branchNoMatches[lang]
							hint = ""
						}
					}
					branchEmptyMessage(title, hint)
				})
			}
		})
	})
}

var branchNoMatches = [2]string{"没有匹配的分支", "No matching branches"}

func branchEmptyMessage(title, hint string) {
	liveStatus(myui.Column().Style(s.Align(s.Center), s.Gap(4))).Children(func() {
		myui.Text(title).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.TextAlign(s.Center))
		if hint != "" {
			myui.Text(hint).Style(s.FontSize(12), s.TextColor(colTextTertiary), s.MaxLines(1), s.MaxWidth(246))
		}
	})
}
