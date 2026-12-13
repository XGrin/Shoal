package ui

import (
	"context"
	"path/filepath"
	"slices"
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
	offline     bool
	hostID      string
	workspaceID string

	supportsLocs bool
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

func checkoutRef(tree client.Worktree) string {
	if tree.Branch != "" {
		return tree.Branch
	}
	if tree.Head != "" {
		return "HEAD · " + tree.Head[:min(len(tree.Head), 8)]
	}
	return "HEAD"
}

func locationRef(ws client.Workspace, loc client.SessionLocation, trees []client.Worktree, lang Lang) string {
	if loc.NewWorktree {
		label := [2]string{"工作树", "Worktree"}[lang]
		if branch, ok := strings.CutPrefix(loc.WorktreeBase, "refs/heads/"); ok {
			return label + " · " + branch
		}
		if loc.WorktreeBase != "" {
			return label + " · " + loc.WorktreeBase[:min(8, len(loc.WorktreeBase))]
		}
		for _, tree := range trees {
			if sameLocationPath(tree.Path, ws.RootPath) && tree.Branch != "" {
				return label + " · " + tree.Branch
			}
		}
		return label
	}
	path := loc.WorktreePath
	if path == "" {
		path = ws.RootPath
	}
	for _, tree := range trees {
		if sameLocationPath(tree.Path, path) {
			if tree.Branch == "" && sameLocationPath(tree.Path, ws.RootPath) {
				return [2]string{"无引用", "No ref"}[lang]
			}
			return checkoutRef(tree)
		}
	}
	if !sameLocationPath(path, ws.RootPath) {
		return [2]string{"工作树", "Worktree"}[lang]
	}
	return ws.Branch
}

func (a *App) composerLocationButton() {
	myui.DynamicOn(func() locationLoadKey {
		ws, h := a.currentWorkspace(), a.chatTargetHost()
		return locationLoadKey{offline: h.ConnState != client.ConnConnected, hostID: h.ID, workspaceID: ws.ID, supportsLocs: h.SupportsSessionLocations}
	}, func(key locationLoadKey) {
		manager, ok := a.client.(client.SessionLocationManager)
		canLoad := ok && key.supportsLocs && key.workspaceID != "" && !key.offline
		initial := branchesReady
		if key.offline {
			initial = branchesOffline
		} else if canLoad {
			initial = branchesLoading
		}
		state := myui.NewSignal(initial)
		trees := myui.NewSignalFunc[[]client.Worktree](nil, nil)
		mounted := true
		myui.OnCleanup(func() { mounted = false })
		// A cancelled write can close the shared WebSocket. Ignore stale replies on the UI thread.
		fetch := func() {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
				defer cancel()
				result, err := manager.Worktrees(ctx, key.hostID, key.workspaceID)
				a.postUI(func() {
					if !mounted {
						return
					}
					trees.Set(result)
					if err != nil {
						state.Set(branchesFailed)

					} else {
						state.Set(branchesReady)
					}
				})
			}()
		}
		if canLoad {
			fetch()
		}
		label := func() string {
			host, ws := a.chatTargetHost(), a.currentWorkspace()
			parts := []string{host.Name}
			if ws.ID == "" {
				return strings.Join(append(parts, a.str().NoProject), "  ›  ")
			}
			parts = append(parts, ws.Name)
			sess := a.activeSess.Get()
			loc := a.draftLocation.Get()
			if sess.ID != "" {
				loc = client.SessionLocation{WorktreePath: sess.CWD}
			}
			ref := locationRef(ws, loc, trees.Get(), a.lang.Get())
			if ref != "" {
				parts = append(parts, ref)
			}
			return strings.Join(parts, "  ›  ")
		}
		button := myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
			s.Height(24), s.Padding(0, 7), s.Radius(8), s.MinWidth(0),
			s.Hover(s.Background(colRowHover)), s.When(a.locationMenuOpen.Get, s.Background(colRowHover)),
			s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Label(label).OnClick(func() {
			h := a.chatTargetHostPeek()
			if !h.SupportsSessionLocations || a.activeKey.Peek().SessionID != "" {
				a.openProjectPicker(h.ID, true, false)
				return
			}
			if canLoad && state.Peek() != branchesLoading && !a.locationMenuOpen.Peek() {
				state.Set(branchesLoading)
				fetch()
			}
			a.locationMenuOpen.Set(!a.locationMenuOpen.Peek())
		})
		button.Children(func() {
			glyph(icFolder, 12, colTextSecondary)
			myui.Text(label).Style(s.FontSize(12), s.FontWeight(s.Medium), s.MaxLines(1), s.MinWidth(0), s.TextColor(colTextSecondary))
		})
		myui.PopoverBase(button, a.locationMenuOpen, func(panel myui.Element) {
			locationPanel(panel, 280)
			a.locationPicker(state, trees)
		}, myui.Placement{Side: myui.SideBottom, Align: s.Start, Offset: 7})
	})
}

func locationPanel(panel myui.Element, width float32) {
	panel.Style(s.Width(width), s.Padding(5), s.Gap(4), s.Radius(8), s.Background(colSurfaceRaised),
		s.BorderWidth(1), s.BorderColor(colHairlineFirm), s.Shadow(colMenuShadow),
		s.Enter(s.Opacity(0), s.Y(-3), s.Scale(.985)), s.Exit(s.Opacity(0)),
		myui.Animate(&myui.Transition{Animation: myui.Animation{Duration: 150 * time.Millisecond, Ease: myui.EaseOut}, ExitDuration: 100 * time.Millisecond}))
}

func locationRow(icon *myui.SVG, title, detail string, selected bool, action func()) myui.Element {
	row := myui.Row().Style(s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Gap(8),
		s.MinHeight(29), s.Padding(5, 8), s.Radius(5), s.Cursor(s.CursorPointer), s.Hover(s.Background(colRowHover)),
	).Focusable().Role(myui.RoleButton).Label(title).OnClick(action)
	if detail != "" {
		row.Style(s.Padding(9, 10))
	}
	if selected {
		row.Style(s.Background(colRowSelected), s.Hover(s.Background(colRowSelected)))
	}
	row.Children(func() {
		if icon != nil {
			glyph(icon, 15, colTextSecondary)
		} else {
			initial := ""
			for _, ch := range title {
				initial = strings.ToUpper(string(ch))
				break
			}
			myui.Box().Style(s.Width(18), s.Height(18), s.NoShrink(true), s.Background(s.Hex("#498afa")),
				s.Radius(4), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				myui.Text(initial).Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(s.Hex("#ffffff")))
			})
		}
		myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
			myui.Text(title).Style(s.MaxLines(1), s.FontSize(13), s.TextColor(s.Palette.Text))
			if detail != "" {
				myui.Text(detail).Style(s.FontSize(12), s.TextColor(colTextSecondary))
			}
		})
	})
	return row
}

func locationSearch(query *myui.Signal[string], label string) {
	myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Width(s.Fill), s.Height(37), s.Gap(7),
		s.Padding(0, 8), s.BorderWidth(1, 0, 1, 0), s.BorderColor(colHairline)).Children(func() {
		glyph(icSearch, 14, colTextSecondary)
		field := myui.TextInput(query).Placeholder(label)
		field.Label(label).AutoFocus().Style(s.Grow(1), s.MinWidth(0), s.Height(29), s.Padding(0), s.FontSize(13),
			s.Background(s.Transparent), s.BorderWidth(0))
	})
}

func (a *App) locationPicker(state *myui.Signal[branchState], trees *myui.Signal[[]client.Worktree]) {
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
		var active *myui.Signal[bool]
		submenu := func(icon *myui.SVG, title string, build func()) {
			open := myui.NewSignal(false)
			show := func() {
				if active != nil && active != open {
					active.Set(false)
				}
				active = open
				open.Set(true)
			}
			row := locationRow(icon, title, "", false, show)
			row.OnHover(func(inside bool) {
				if inside {
					show()
				}
			}).Style(s.When(open.Get, s.Background(colRowHover)))
			row.Children(func() { glyph(icChevRight, 13, colTextSecondary) })
			myui.PopoverBase(row, open, func(panel myui.Element) {
				locationPanel(panel, 260)
				build()
			}, myui.Placement{Side: myui.SideRight, Align: s.Start, Offset: 6})
		}
		submenu(icLaptop, h.Name, func() {
			for _, host := range a.hosts.Peek() {
				locationRow(icLaptop, host.Name, "", host.ID == h.ID, func() {
					if host.ID == h.ID {
						a.locationMenuOpen.Set(false)
						return
					}
					a.locationMenuOpen.Set(false)
					draft := a.draft.Peek()
					if len(a.workspacesByH.Peek()[host.ID]) == 0 && host.SupportsSessionLocations {
						a.draftWithoutProject(host.ID, false)
					} else {
						a.createSession(host.ID, "", false)
					}
					a.draft.Set(draft)
				}).Disabled(host.ConnState != client.ConnConnected)
			}
		})
		project := ws.Name
		if project == "" {
			project = a.strPeek().NoProject
		}
		submenu(nil, project, func() {
			filter := myui.NewSignal("")
			locationSearch(filter, [2]string{"搜索项目…", "Search projects…"}[lang])
			myui.ScrollView().Style(s.Width(s.Fill), s.Gap(4), s.MaxHeight(180)).Children(func() {
				myui.Dynamic(func() {
					for _, target := range a.workspacesByH.Get()[h.ID] {
						if strings.Contains(strings.ToLower(target.Name), strings.ToLower(filter.Get())) {
							locationRow(nil, target.Name, "", target.ID == ws.ID, func() {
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
			locationRow(icPlus, [2]string{"新建项目", "New project"}[lang], "", false, func() {
				a.locationMenuOpen.Set(false)
				a.openProjectPicker(h.ID, true, false)
			})
		})
		if ws.ID == "" {
			return
		}
		local := [2]string{"本地检出", "Local checkout"}[lang]
		isolated := [2]string{"工作树", "Worktree"}[lang]
		loc := a.draftLocation.Peek()
		title, icon := local, icFolder
		if loc.NewWorktree || loc.WorktreePath != "" {
			title, icon = isolated, icGitBranch
		}
		submenu(icon, title, func() {
			locationRow(icFolder, local, [2]string{"在项目自己的文件夹中工作。", "Work in the project folder."}[lang],
				icon == icFolder, func() { choose(client.SessionLocation{}) })
			locationRow(icGitBranch, isolated, [2]string{"拥有独立分支的隔离副本。", "An isolated copy with its own branch."}[lang],
				loc.NewWorktree, func() {
					base := loc.WorktreeBase
					for _, tree := range trees.Peek() {
						if sameLocationPath(tree.Path, loc.WorktreePath) {
							base = tree.Head
							if tree.Branch != "" {
								base = "refs/heads/" + tree.Branch
							}
						}
					}
					choose(client.SessionLocation{NewWorktree: true, WorktreeBase: base})
				}).
				Disabled(func() bool { return state.Get() != branchesReady || len(trees.Get()) == 0 })
			myui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(180)).Children(func() {
				myui.Dynamic(func() {
					for _, tree := range trees.Get() {
						if sameLocationPath(tree.Path, ws.RootPath) {
							continue
						}
						locationRow(icGitBranch, checkoutRef(tree), filepath.Base(tree.Path), sameLocationPath(tree.Path, loc.WorktreePath), func() { choose(client.SessionLocation{WorktreePath: tree.Path}) })
					}
				})
			})
		})
		locationSearch(query, [2]string{"搜索分支…", "Search branches…"}[lang])
		myui.ScrollView().Style(s.Width(s.Fill), s.Gap(4), s.MaxHeight(154)).Children(func() {
			myui.Dynamic(func() {
				status := state.Get()
				if status == branchesLoading {
					myui.Row().Style(s.Height(40), s.Align(s.Center), s.Justify(s.Center)).Children(thinkingSpinner)
					return
				}
				trees := trees.Get()
				curLoc := a.draftLocation.Get()
				term := strings.TrimSpace(query.Get())
				filter := strings.ToLower(term)
				count := 0
				for _, tree := range trees {
					isRoot := sameLocationPath(tree.Path, ws.RootPath)
					if tree.Branch == "" {
						continue
					}
					name := checkoutRef(tree)
					if !strings.Contains(strings.ToLower(name), filter) {
						continue
					}
					count++

					selected := (curLoc.WorktreePath != "" && sameLocationPath(tree.Path, curLoc.WorktreePath)) ||
						(curLoc.NewWorktree && tree.Branch != "" && curLoc.WorktreeBase == "refs/heads/"+tree.Branch) ||
						(curLoc.WorktreePath == "" && curLoc.WorktreeBase == "" && isRoot)
					tag := isolated
					if isRoot {
						tag = [2]string{"当前", "Current"}[lang]
					}
					row := locationRow(icGitBranch, name, "", selected, func() {
						if curLoc.NewWorktree {
							base := ""
							if tree.Branch != "" {
								base = "refs/heads/" + tree.Branch
							}
							choose(client.SessionLocation{NewWorktree: true, WorktreeBase: base})
						} else if isRoot {
							choose(client.SessionLocation{})
						} else {
							choose(client.SessionLocation{WorktreePath: tree.Path})
						}
					})
					row.Children(func() { myui.Text(tag).Style(s.FontSize(11), s.TextColor(colTextTertiary), s.NoShrink(true)) })
				}
				if len(trees) > 0 {
					for _, branch := range trees[0].Branches {
						if !strings.Contains(strings.ToLower(branch), filter) || slices.ContainsFunc(trees, func(tree client.Worktree) bool { return tree.Branch == branch }) {
							continue
						}
						count++
						base := "refs/heads/" + branch
						locationRow(icGitBranch, branch, isolated, curLoc.WorktreeBase == base, func() {
							choose(client.SessionLocation{NewWorktree: true, WorktreeBase: base})
						})
					}
				}
				if count == 0 {
					myui.Column().Style(s.Height(120), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Draw(branchLandscape).Children(func() {
						title := [2]string{"没有分支", "No branches"}[lang]
						hint := [2]string{"此项目的文件夹中还没有分支。", "This project's folder has none yet."}[lang]
						switch status {
						case branchesOffline:
							title = [2]string{"设备离线", "Device offline"}[lang]
							hint = [2]string{"设备恢复连接后将显示其分支。", "Its branches show once it's back."}[lang]
						case branchesFailed:
							title = [2]string{"无法读取分支", "Couldn't read the branches"}[lang]
							hint = [2]string{"Git 未响应此项目的请求。", "Git didn't answer for this project."}[lang]
						default:
							if filter != "" {
								title = [2]string{"无匹配项", "No matches"}[lang]
								hint = [2]string{"没有与“" + term + "”匹配的分支", "No branch matches “" + term + "”"}[lang]
							}
						}
						myui.Text(title).Style(s.FontSize(12), s.TextColor(colTextSecondary))
						myui.Text(hint).Style(s.FontSize(12), s.TextColor(colTextTertiary), s.MaxLines(1), s.MaxWidth(246))
					})
				}
			})
		})
	})
}

// Keep the middle clear for the two localized lines.
func branchLandscape(p *myui.Painter, r myui.Rect) {
	var marks myui.Path
	for i := 0; i < 44; i++ {
		x := r.X + 3 + float32(i)*(r.W-6)/43
		for j := 0; j < 15; j++ {
			n := (i*31 + j*17 + i*j*7) % 23
			if (j >= 3 && j <= 10 && i > 2 && i < 41) || n < 5 || (j < 3 && n < 13) {
				continue
			}
			y := r.Y + 5 + float32(j)*7.8
			marks.MoveTo(x-1.7, y).LineTo(x+1.7, y)
			if n > 17 {
				marks.MoveTo(x, y-1.7).LineTo(x, y+1.7)
			}
		}
	}
	p.StrokePath(&marks, 0.85, colHairlineFirm)
}
