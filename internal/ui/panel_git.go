package ui

import (
	"context"
	"fmt"
	"path"
	"runtime"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type gitDiffTarget struct {
	path   string
	staged bool
	scope  string
	rev    string
}

type panelGitState struct {
	scope          *myui.Signal[string] // "working" or "branch"
	status         *myui.Signal[*protocol.RepositoryResult]
	filter         *myui.Signal[string]
	commitMsg      *myui.Signal[string]
	busy           *myui.Signal[bool]
	selected       *myui.Signal[gitDiffTarget]
	narrowInDiff   *myui.Signal[bool]
	diffLoading    *myui.Signal[bool]
	diffBefore     *myui.Signal[string]
	diffAfter      *myui.Signal[string]
	diffErr        *myui.Signal[string]
	branches       *myui.Signal[[]string]
	branchMenuOpen *myui.Signal[bool]
	branchFilter   *myui.Signal[string]
	newBranchName  *myui.Signal[string]
	moreMenuOpen   *myui.Signal[bool]
	commitMenuOpen *myui.Signal[bool]
	discardTarget  *myui.Signal[string] // "" = closed, "*" = discard all, else file path
	discardOpen    *myui.Signal[bool]
	collapsedDirs  map[string]*myui.Signal[bool]
	statusSeq      uint64
	diffSeq        uint64
	loadedOnce     bool
}

func newPanelGitState() *panelGitState {
	return &panelGitState{
		scope:          myui.NewSignal("working"),
		status:         myui.NewSignal[*protocol.RepositoryResult](nil),
		filter:         myui.NewSignal(""),
		commitMsg:      myui.NewSignal(""),
		busy:           myui.NewSignal(false),
		selected:       myui.NewSignal(gitDiffTarget{}),
		narrowInDiff:   myui.NewSignal(false),
		diffLoading:    myui.NewSignal(false),
		diffBefore:     myui.NewSignal(""),
		diffAfter:      myui.NewSignal(""),
		diffErr:        myui.NewSignal(""),
		branches:       myui.NewSignalFunc([]string(nil), nil),
		branchMenuOpen: myui.NewSignal(false),
		branchFilter:   myui.NewSignal(""),
		newBranchName:  myui.NewSignal(""),
		moreMenuOpen:   myui.NewSignal(false),
		commitMenuOpen: myui.NewSignal(false),
		discardTarget:  myui.NewSignal(""),
		discardOpen:    myui.NewSignal(false),
		collapsedDirs:  make(map[string]*myui.Signal[bool]),
	}
}

func (g *panelGitState) dirExpandedSignal(key string) *myui.Signal[bool] {
	sig, ok := g.collapsedDirs[key]
	if !ok {
		sig = myui.NewSignal(true)
		g.collapsedDirs[key] = sig
	}
	return sig
}

type panelHistoryState struct {
	commits      *myui.Signal[[]protocol.Revision]
	filter       *myui.Signal[string]
	busy         *myui.Signal[bool]
	selectedRev  *myui.Signal[string]
	revDetail    *myui.Signal[*protocol.RepositoryResult]
	revLoading   *myui.Signal[bool]
	selectedFile *myui.Signal[string]
	narrowInDiff *myui.Signal[bool]
	diffLoading  *myui.Signal[bool]
	diffBefore   *myui.Signal[string]
	diffAfter    *myui.Signal[string]
	diffErr      *myui.Signal[string]
	historySeq   uint64
	revSeq       uint64
	diffSeq      uint64
	loadedOnce   bool
}

func newPanelHistoryState() *panelHistoryState {
	return &panelHistoryState{
		commits:      myui.NewSignalFunc([]protocol.Revision(nil), nil),
		filter:       myui.NewSignal(""),
		busy:         myui.NewSignal(false),
		selectedRev:  myui.NewSignal(""),
		revDetail:    myui.NewSignal[*protocol.RepositoryResult](nil),
		revLoading:   myui.NewSignal(false),
		selectedFile: myui.NewSignal(""),
		narrowInDiff: myui.NewSignal(false),
		diffLoading:  myui.NewSignal(false),
		diffBefore:   myui.NewSignal(""),
		diffAfter:    myui.NewSignal(""),
		diffErr:      myui.NewSignal(""),
	}
}

func changeStatusColor(status string) s.Color {
	switch status {
	case "A":
		return s.Palette.Success
	case "D":
		return s.Palette.Danger
	case "M", "R":
		return s.Palette.Warning
	default:
		return colTextSecondary
	}
}

func formatRelativeCommitTime(ts int64, fallbackDate string, lang Lang) string {
	if ts <= 0 {
		return fallbackDate
	}
	t := time.Unix(ts, 0)
	d := time.Since(t)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		if lang == LangZH {
			return "刚刚"
		}
		return "now"
	case d < time.Hour:
		m := int(d / time.Minute)
		if lang == LangZH {
			return fmt.Sprintf("%d分钟前", m)
		}
		return fmt.Sprintf("%dm", m)
	case d < 24*time.Hour:
		h := int(d / time.Hour)
		if lang == LangZH {
			return fmt.Sprintf("%d小时前", h)
		}
		return fmt.Sprintf("%dh", h)
	case d < 7*24*time.Hour:
		days := int(d / (24 * time.Hour))
		if lang == LangZH {
			return fmt.Sprintf("%d天前", days)
		}
		return fmt.Sprintf("%dd", days)
	default:
		if t.Year() == time.Now().Year() {
			return t.Format("Jan 2")
		}
		return t.Format("Jan 2, 2006")
	}
}

// gitCheckbox renders a compact Zeron-style square checkbox (14x14) for staging/unstaging files.
func gitCheckbox(checked, mixed bool, label string, onClick func()) {
	box := myui.Row().Style(
		s.Width(15), s.Height(15), s.Radius(4), s.NoShrink(true),
		s.Align(s.Center), s.Justify(s.Center),
		s.When(checked || mixed, s.Background(colPrimaryBg), s.BorderWidth(1), s.BorderColor(colPrimaryBg)),
		s.When(!checked && !mixed, s.Background(s.Transparent), s.BorderWidth(1), s.BorderColor(colHairlineFirm)),
		s.Cursor(s.CursorPointer),
	).Role(myui.RoleButton).Label(label).OnClick(onClick)
	box.Children(func() {
		if checked {
			glyph(icCheck, 10, colPrimaryInk)
		} else if mixed {
			glyph(icMinus, 10, colPrimaryInk)
		}
	})
}

func (p *workspacePanel) gitChangesView() {
	if p.workspace == "" {
		panelEmptyCenter(icPanelChanges, stringsFor(p.panelTarget.lang).NoProject)
		return
	}
	g := p.state.git
	needsRefresh := false

	var loadStatus func()
	var loadDiff func(target gitDiffTarget)

	loadDiff = func(target gitDiffTarget) {
		g.diffSeq++
		seq := g.diffSeq
		if target.path == "" {
			g.diffBefore.Set("")
			g.diffAfter.Set("")
			g.diffErr.Set("")
			g.diffLoading.Set(false)
			return
		}
		g.diffLoading.Set(true)
		g.diffErr.Set("")
		req := protocol.RepositoryRequest{
			WorkspaceID: p.workspace,
			Checkout:    p.dir,
			Action:      "diff",
			Path:        target.path,
			Staged:      target.staged,
			Scope:       target.scope,
			Revision:    target.rev,
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			r, err := p.client.(repositoryClient).Repository(ctx, p.host, req)
			p.postUI(func() {
				if seq != g.diffSeq {
					return
				}
				g.diffLoading.Set(false)
				if err != nil {
					g.diffBefore.Set("")
					g.diffAfter.Set("")
					g.diffErr.Set(err.Error())
					return
				}
				g.diffBefore.Set(r.Before)
				g.diffAfter.Set(r.After)
			})
		}()
	}

	loadStatus = func() {
		g.statusSeq++
		seq := g.statusSeq
		g.busy.Set(true)
		scope := g.scope.Peek()
		req := protocol.RepositoryRequest{
			WorkspaceID: p.workspace,
			Checkout:    p.dir,
			Action:      "status",
			Scope:       scope,
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			defer cancel()
			r, err := p.client.(repositoryClient).Repository(ctx, p.host, req)
			p.postUI(func() {
				if seq != g.statusSeq {
					return
				}
				g.busy.Set(false)
				if err != nil {
					p.setClientErr(err)
					return
				}
				if scope == "branch" && r.BaseBranch == "" {
					g.scope.Set("working")
					loadStatus()
					return
				}
				g.status.Set(&r)
				p.state.branch.Set(r.Branch)
				if scope == "working" {
					p.state.dirtyCount.Set(len(r.Changes))
				}
				p.state.ahead.Set(r.Ahead)
				p.state.behind.Set(r.Behind)

				// Keep current selection if still present, otherwise auto-select first change for wide split view.
				cur := g.selected.Peek()
				stillPresent := false
				for _, ch := range r.Changes {
					if ch.Path == cur.path && ch.Staged == cur.staged && cur.scope == scope {
						stillPresent = true
						break
					}
				}
				if stillPresent {
					loadDiff(cur)
				} else if len(r.Changes) > 0 {
					first := gitDiffTarget{path: r.Changes[0].Path, staged: r.Changes[0].Staged, scope: scope}
					g.selected.Set(first)
					loadDiff(first)
				} else {
					g.selected.Set(gitDiffTarget{})
					g.narrowInDiff.Set(false)
					loadDiff(gitDiffTarget{})
				}

				if needsRefresh {
					needsRefresh = false
					loadStatus()
				}
			})
		}()
	}

	loadBranches := func() {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			r, err := p.client.(repositoryClient).Repository(ctx, p.host, protocol.RepositoryRequest{
				WorkspaceID: p.workspace,
				Checkout:    p.dir,
				Action:      "branches",
			})
			if err != nil {
				return
			}
			p.postUI(func() {
				g.branches.Set(r.Branches)
			})
		}()
	}

	var runActionWith func(req protocol.RepositoryRequest, after func() bool)
	runActionWith = func(req protocol.RepositoryRequest, after func() bool) {
		if g.busy.Peek() {
			return
		}
		req.WorkspaceID = p.workspace
		req.Checkout = p.dir
		g.busy.Set(true)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			_, err := p.client.(repositoryClient).Repository(ctx, p.host, req)
			p.postUI(func() {
				g.busy.Set(false)
				if err != nil {
					p.setClientErr(err)
					return
				}
				if after != nil && after() {
					return
				}
				loadStatus()
			})
		}()
	}
	runAction := func(req protocol.RepositoryRequest, after func()) {
		runActionWith(req, func() bool {
			if after != nil {
				after()
			}
			return false
		})
	}

	doCommit := func(andPush, amend bool) {
		msg := strings.TrimSpace(g.commitMsg.Peek())
		if msg == "" {
			p.notifyToast(p.tr("请输入提交信息", "Enter a commit message"), "info")
			return
		}
		st := g.status.Peek()
		hasStaged := false
		if st != nil {
			for _, c := range st.Changes {
				if c.Staged {
					hasStaged = true
					break
				}
			}
		}
		req := protocol.RepositoryRequest{
			Action:  "commit",
			Message: msg,
			Amend:   amend,
			All:     !hasStaged && !amend,
		}
		runActionWith(req, func() bool {
			g.commitMsg.Set("")
			p.notifyToast(p.tr("已提交更改", "Changes committed"), "info")
			if andPush {
				runAction(protocol.RepositoryRequest{Action: "push"}, func() {
					p.notifyToast(p.tr("已推送到远程", "Pushed to remote"), "info")
				})
				return true
			}
			return false
		})
	}

	// Auto-refresh when the parent session's active turn finishes.
	running := p.activeSess.Peek().State == client.SessionRunning
	unsub := p.subscribePanelEvents(func(ev client.Event) {
		if ev.Kind != client.EventSessionUpdated || ev.HostID != p.host || ev.SessionID != p.parent || ev.Session == nil {
			return
		}
		was := running
		running = ev.Session.State == client.SessionRunning
		if was && !running {
			if g.busy.Peek() {
				needsRefresh = true
			} else {
				loadStatus()
			}
		}
	})
	myui.OnCleanup(unsub)

	if !g.loadedOnce {
		g.loadedOnce = true
		loadStatus()
	}

	// Discard confirmation dialog (native modal, never deletes without confirmation).
	myui.Dialog(g.discardOpen, func(panel myui.Element) {
		target := g.discardTarget.Peek()
		panel.Style(
			s.Width(360), s.Padding(18), s.Radius(14), s.Gap(12),
			s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
			s.Shadow(colMenuShadow),
		).Children(func() {
			title := p.tr("丢弃更改？", "Discard changes?")
			body := fmt.Sprintf(p.tr("确定要丢弃 %s 的未暂存更改吗？此操作无法撤销。", "Discard unstaged changes to %s? This cannot be undone."), target)
			if target == "*" {
				title = p.tr("丢弃全部未暂存更改？", "Discard all unstaged changes?")
				body = p.tr("确定要丢弃当前工作区中所有未暂存的修改和未跟踪文件吗？此操作无法撤销。", "Discard all unstaged modifications and untracked files in this repository? This cannot be undone.")
			}
			myui.Text(title).Style(s.FontSize(14.5), s.FontWeight(s.Semibold))
			myui.Text(body).Style(s.FontSize(12.5), s.TextColor(colTextSecondary))
			myui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8), s.Padding(4, 0, 0, 0)).Children(func() {
				quietActionPill(p.tr("取消", "Cancel"), false, func() { g.discardOpen.Set(false) })
				myui.Row().Style(
					s.Padding(5, 12), s.Radius(7), s.Background(s.Palette.Danger),
					s.Hover(s.Opacity(0.9)), s.Pressed(s.Opacity(0.78)),
					s.Cursor(s.CursorPointer), s.NoShrink(true),
				).Focusable().Role(myui.RoleButton).Label(p.tr("丢弃", "Discard")).OnClick(func() {
					tgt := g.discardTarget.Peek()
					g.discardOpen.Set(false)
					if tgt == "*" {
						runAction(protocol.RepositoryRequest{Action: "discard", All: true}, nil)
					} else if tgt != "" {
						runAction(protocol.RepositoryRequest{Action: "discard", Path: tgt}, nil)
					}
				}).Children(func() {
					myui.Text(p.tr("丢弃", "Discard")).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Hex("#ffffff")))
				})
			})
		})
	})

	renderTopToolbar := func() {
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.Height(38), s.Padding(0, 8), s.Gap(6), s.NoShrink(true),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
		).Children(func() {
			// Left: Scope chips + Branch switcher popover trigger
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.Grow(1), s.MinWidth(0)).Children(func() {
				branchAnchor := myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5),
					s.Height(26), s.Padding(0, 7), s.Radius(6),
					s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
					s.Cursor(s.CursorPointer), s.MinWidth(0), s.MaxWidth(150),
				).Focusable().Role(myui.RoleButton).Label(p.tr("切换分支", "Switch branch")).OnClick(func() {
					next := !g.branchMenuOpen.Peek()
					g.branchMenuOpen.Set(next)
					if next {
						g.branchFilter.Set("")
						g.newBranchName.Set("")
						loadBranches()
					}
				})
				branchAnchor.Children(func() {
					glyph(icGitBranch, 13, colBarInk)
					myui.Text(func() string {
						if st := g.status.Get(); st != nil && st.Branch != "" {
							return st.Branch
						}
						if br := p.state.branch.Get(); br != "" {
							return br
						}
						return "…"
					}).Style(s.FontSize(12), s.FontWeight(s.Medium), s.MaxLines(1), s.MinWidth(0))
					glyph(icChevDown, 11, colTextTertiary)
				})

				myui.Popover(branchAnchor, g.branchMenuOpen, func(panel myui.Element) {
					panel.Style(
						s.Width(250), s.Padding(8), s.Radius(10), s.Gap(6),
						s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
						s.Shadow(colMenuShadow),
					).Children(func() {
						myui.TextInput(g.branchFilter).Placeholder(p.tr("筛选分支…", "Filter branches…")).
							Style(s.Width(s.Fill), s.FontSize(12))
						myui.ScrollView().Style(s.MaxHeight(190), s.Width(s.Fill)).Children(func() {
							myui.Dynamic(func() {
								q := strings.ToLower(strings.TrimSpace(g.branchFilter.Get()))
								curBranch := ""
								if st := g.status.Get(); st != nil {
									curBranch = st.Branch
								}
								branches := g.branches.Get()
								myui.Column().Style(s.Gap(1), s.Width(s.Fill)).Children(func() {
									for _, br := range branches {
										br := br
										if q != "" && !strings.Contains(strings.ToLower(br), q) {
											continue
										}
										isCur := br == curBranch
										myui.Row().Style(
											s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7),
											s.Height(28), s.Padding(0, 8), s.Radius(6),
											s.When(isCur, s.Background(colRowSelected)),
											s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer),
										).Role(myui.RoleButton).Label(br).OnClick(func() {
											g.branchMenuOpen.Set(false)
											if br != curBranch {
												runAction(protocol.RepositoryRequest{Action: "switch", Branch: br}, nil)
											}
										}).Children(func() {
											glyph(icGitBranch, 12, colTextSecondary)
											myui.Text(br).Style(s.FontSize(12), s.MaxLines(1), s.Grow(1), s.MinWidth(0))
											if isCur {
												glyph(icCheck, 12, s.Palette.Text)
											}
										})
									}
								})
							})
						})
						myui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(colHairline))
						myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.Width(s.Fill)).Children(func() {
							myui.TextInput(g.newBranchName).Placeholder(p.tr("新分支名…", "New branch…")).
								OnSubmit(func() {
									name := strings.TrimSpace(g.newBranchName.Peek())
									if name != "" {
										g.branchMenuOpen.Set(false)
										runAction(protocol.RepositoryRequest{Action: "switch", Branch: name, CreateBranch: true}, nil)
									}
								}).Style(s.Grow(1), s.MinWidth(0), s.FontSize(12))
							quietActionPill(p.tr("创建", "Create"), false, func() {
								name := strings.TrimSpace(g.newBranchName.Peek())
								if name != "" {
									g.branchMenuOpen.Set(false)
									runAction(protocol.RepositoryRequest{Action: "switch", Branch: name, CreateBranch: true}, nil)
								}
							})
						})
					})
				}, myui.Placement{Side: myui.SideBottom, Align: s.Start, Offset: 4})

				// Scope pill toggle (Working / Branch) when repository has a base branch
				myui.Show(func() bool {
					st := g.status.Get()
					return st != nil && st.BaseBranch != ""
				}, func() {
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2), s.NoShrink(true)).Children(func() {
						quietTab(func() string { return p.tr("工作区", "Working") }, func() bool { return g.scope.Get() == "working" }, func() {
							if g.scope.Peek() != "working" {
								g.scope.Set("working")
								loadStatus()
							}
						})
						quietTab(func() string { return p.tr("分支", "Branch") }, func() bool { return g.scope.Get() == "branch" }, func() {
							if g.scope.Peek() != "branch" {
								g.scope.Set("branch")
								loadStatus()
							}
						})
					})
				})
			})

			// Right: Refresh (with live spinner while busy) + overflow "..." menu
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2), s.NoShrink(true)).Children(func() {
				myui.Dynamic(func() {
					if g.busy.Get() {
						myui.Row().Style(s.Width(28), s.Height(28), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
							thinkingSpinnerSized(13)
						})
					} else {
						iconBtn(icRefresh, p.tr("刷新", "Refresh"), loadStatus)
					}
				})
				moreAnchor := iconBtn(icMoreHoriz, p.tr("更多操作", "More actions"), func() {
					g.moreMenuOpen.Update(func(v bool) bool { return !v })
				})
				myui.Popover(moreAnchor, g.moreMenuOpen, func(panel myui.Element) {
					panel.Style(
						s.Width(188), s.Padding(4), s.Radius(10), s.Gap(1),
						s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
						s.Shadow(colMenuShadow),
					).Children(func() {
						gitMenuRow(icRefresh, p.tr("获取远程 (Fetch)", "Fetch"), false, func() {
							g.moreMenuOpen.Set(false)
							runAction(protocol.RepositoryRequest{Action: "fetch"}, func() {
								p.notifyToast(p.tr("已同步远程状态", "Fetched from remote"), "info")
							})
						})
						gitMenuRow(icDownload, p.tr("拉取 (Pull)", "Pull"), false, func() {
							g.moreMenuOpen.Set(false)
							runAction(protocol.RepositoryRequest{Action: "pull"}, func() {
								p.notifyToast(p.tr("已拉取最新提交", "Pulled latest changes"), "info")
							})
						})
						gitMenuRow(icUpload, p.tr("推送 (Push)", "Push"), false, func() {
							g.moreMenuOpen.Set(false)
							runAction(protocol.RepositoryRequest{Action: "push"}, func() {
								p.notifyToast(p.tr("已推送到远程", "Pushed to remote"), "info")
							})
						})
						myui.Box().Style(s.Height(1), s.Width(s.Fill), s.Margin(3, 0), s.Background(colHairline))
						gitMenuRow(icDiscard, p.tr("丢弃全部未暂存更改", "Discard all unstaged"), true, func() {
							g.moreMenuOpen.Set(false)
							g.discardTarget.Set("*")
							g.discardOpen.Set(true)
						})
					})
				}, myui.Placement{Side: myui.SideBottom, Align: s.End, Offset: 4})
			})
		})
	}

	renderFileListPane := func(wide bool) {
		myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			renderTopToolbar()

			// Compact file filter bar (shown when changes exist)
			myui.Show(func() bool {
				st := g.status.Get()
				return st != nil && len(st.Changes) > 0
			}, func() {
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
					s.Padding(6, 8), s.NoShrink(true),
					s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
				).Children(func() {
					glyph(icSearch, 13, colTextTertiary)
					myui.TextInput(g.filter).Placeholder(p.tr("筛选文件…", "Filter files…")).
						Style(s.Grow(1), s.MinWidth(0), s.FontSize(12))
					myui.Show(func() bool { return g.filter.Get() != "" }, func() {
						iconBtn(icClose, p.tr("清除筛选", "Clear filter"), func() { g.filter.Set("") })
					})
				})
			})

			// Scrollable staged/unstaged file tree
			myui.ScrollView().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Children(func() {
				myui.Dynamic(func() {
					st := g.status.Get()
					scope := g.scope.Get()
					q := strings.ToLower(strings.TrimSpace(g.filter.Get()))
					sel := g.selected.Get()

					if st == nil {
						if g.busy.Get() {
							panelEmptyCenter(icPanelChanges, p.tr("正在检查仓库状态…", "Checking repository…"))
						} else {
							panelEmptyCenter(icPanelChanges, p.tr("未检测到 Git 仓库", "Not a Git repository"))
						}
						return
					}
					if len(st.Changes) == 0 {
						msg := p.tr("工作区干净，没有未提交更改", "Working tree clean")
						if scope == "branch" {
							msg = p.tr("当前分支相对基线没有差异", "No changes compared to base branch")
						}
						panelEmptyCenter(icStatusDone, msg)
						return
					}

					filtered := make([]protocol.Change, 0, len(st.Changes))
					for _, c := range st.Changes {
						if q == "" || strings.Contains(strings.ToLower(c.Path), q) {
							filtered = append(filtered, c)
						}
					}
					if len(filtered) == 0 {
						panelEmptyCenter(icSearch, p.tr("没有匹配的文件", "No matching files"))
						return
					}

					myui.Column().Style(s.Padding(6, 6, 12, 6), s.Gap(4), s.Width(s.Fill)).Children(func() {
						if scope == "branch" {
							p.renderChangeGroup(g, p.tr("分支更改", "Branch changes"), filtered, false, false, sel, func(ch protocol.Change) {
								t := gitDiffTarget{path: ch.Path, scope: "branch"}
								g.selected.Set(t)
								if !wide {
									g.narrowInDiff.Set(true)
								}
								loadDiff(t)
							}, nil, nil, nil)
							return
						}

						var staged, unstaged []protocol.Change
						for _, c := range filtered {
							if c.Staged {
								staged = append(staged, c)
							} else {
								unstaged = append(unstaged, c)
							}
						}
						if len(staged) > 0 {
							p.renderChangeGroup(g, p.tr("已暂存", "Staged"), staged, true, true, sel,
								func(ch protocol.Change) {
									t := gitDiffTarget{path: ch.Path, staged: true, scope: "working"}
									g.selected.Set(t)
									if !wide {
										g.narrowInDiff.Set(true)
									}
									loadDiff(t)
								},
								func(ch protocol.Change) {
									runAction(protocol.RepositoryRequest{Action: "unstage", Path: ch.Path}, nil)
								},
								func() {
									if q != "" {
										paths := make([]string, 0, len(staged))
										for _, ch := range staged {
											paths = append(paths, ch.Path)
										}
										runAction(protocol.RepositoryRequest{Action: "unstage", Paths: paths}, nil)
									} else {
										runAction(protocol.RepositoryRequest{Action: "unstage", All: true}, nil)
									}
								},
								nil,
							)
						}
						if len(unstaged) > 0 {
							p.renderChangeGroup(g, p.tr("未暂存", "Unstaged"), unstaged, true, false, sel,
								func(ch protocol.Change) {
									t := gitDiffTarget{path: ch.Path, staged: false, scope: "working"}
									g.selected.Set(t)
									if !wide {
										g.narrowInDiff.Set(true)
									}
									loadDiff(t)
								},
								func(ch protocol.Change) {
									runAction(protocol.RepositoryRequest{Action: "stage", Path: ch.Path}, nil)
								},
								func() {
									if q != "" {
										paths := make([]string, 0, len(unstaged))
										for _, ch := range unstaged {
											paths = append(paths, ch.Path)
										}
										runAction(protocol.RepositoryRequest{Action: "stage", Paths: paths}, nil)
									} else {
										runAction(protocol.RepositoryRequest{Action: "stage", All: true}, nil)
									}
								},
								func(ch protocol.Change) {
									g.discardTarget.Set(ch.Path)
									g.discardOpen.Set(true)
								},
							)
						}
					})
				})
			})

			// Bottom-docked Zeron Commit Card (working scope only)
			myui.Show(func() bool { return g.scope.Get() == "working" }, func() {
				myui.Column().Style(
					s.Padding(10), s.Gap(8), s.NoShrink(true),
					s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
					s.Background(colCanvasBg),
				).Children(func() {
					myui.Column().Style(
						s.Radius(10), s.Padding(8, 10),
						s.Background(colComposerBg), s.BorderWidth(1), s.BorderColor(colComposerEdge),
					).Children(func() {
						commitShortcut := "Ctrl+Enter"
						if runtime.GOOS == "darwin" {
							commitShortcut = "⌘Enter"
						}
						ta := myui.TextArea(g.commitMsg).
							Placeholder(p.tr("提交信息… ("+commitShortcut+" 提交)", "Commit message… ("+commitShortcut+" to commit)")).
							Disabled(g.busy.Get).
							Style(s.Width(s.Fill), s.MinHeight(46), s.MaxHeight(120), s.FontSize(12.5))
						ta.OnKey(func(ev myui.KeyEvent) bool {
							if ev.Key == myui.KeyEnter && (ev.Mods == myui.Cmd || ev.Mods == myui.Ctrl) {
								doCommit(false, false)
								return true
							}
							return false
						})
					})

					// Footer: Ahead/Behind sync buttons + Split Commit action
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
						s.Gap(6), s.Width(s.Fill),
					).Children(func() {
						myui.Dynamic(func() {
							st := g.status.Get()
							myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4)).Children(func() {
								if st != nil && st.Behind > 0 {
									quietActionPill(fmt.Sprintf("↓ %s %d", p.tr("拉取", "Pull"), st.Behind), false, func() {
										runAction(protocol.RepositoryRequest{Action: "pull"}, func() {
											p.notifyToast(p.tr("已拉取最新提交", "Pulled latest changes"), "info")
										})
									})
								}
								if st != nil && (st.Ahead > 0 || (st.Upstream == "" && st.Branch != "")) {
									lbl := fmt.Sprintf("↑ %s", p.tr("推送", "Push"))
									if st.Ahead > 0 {
										lbl = fmt.Sprintf("↑ %s %d", p.tr("推送", "Push"), st.Ahead)
									}
									quietActionPill(lbl, false, func() {
										runAction(protocol.RepositoryRequest{Action: "push"}, func() {
											p.notifyToast(p.tr("已推送到远程", "Pushed to remote"), "info")
										})
									})
								}
							})
						})

						// Split Primary Commit button + menu
						myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.NoShrink(true)).Children(func() {
							commitLabel := func() string {
								st := g.status.Get()
								if st == nil || len(st.Changes) == 0 {
									return p.tr("提交", "Commit")
								}
								stagedN := 0
								for _, c := range st.Changes {
									if c.Staged {
										stagedN++
									}
								}
								n := stagedN
								if n == 0 {
									n = len(st.Changes)
								}
								return fmt.Sprintf("%s (%d)", p.tr("提交", "Commit"), n)
							}
							canCommit := func() bool {
								return !g.busy.Get() && strings.TrimSpace(g.commitMsg.Get()) != ""
							}
							commitDisabled := func() bool { return !canCommit() }

							myui.Row().Style(
								s.Height(28), s.Padding(0, 10), s.Align(s.Center),
								s.Radius(7, 0, 0, 7), s.Background(colPrimaryBg),
								s.Hover(s.Background(colPrimaryHover)), s.Pressed(s.Opacity(0.8)),
								s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)),
								s.Cursor(s.CursorPointer), s.NoShrink(true),
							).Disabled(commitDisabled).Focusable().Role(myui.RoleButton).Label(commitLabel).OnClick(func() {
								doCommit(false, false)
							}).Children(func() {
								myui.Text(commitLabel).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colPrimaryInk), s.NoWrap(true))
							})

							menuTrigger := myui.Row().Style(
								s.Height(28), s.Width(24), s.Align(s.Center), s.Justify(s.Center),
								s.Radius(0, 7, 7, 0), s.Background(colPrimaryBg),
								s.Hover(s.Background(colPrimaryHover)), s.Pressed(s.Opacity(0.8)),
								s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)),
								s.BorderWidth(0, 0, 0, 1), s.BorderColor(s.RGBA(255, 255, 255, 0.16)),
								s.Cursor(s.CursorPointer), s.NoShrink(true),
							).Disabled(commitDisabled).Focusable().Role(myui.RoleButton).Label(p.tr("提交选项", "Commit options")).OnClick(func() {
								g.commitMenuOpen.Update(func(v bool) bool { return !v })
							})
							menuTrigger.Children(func() {
								glyph(icChevDown, 11, colPrimaryInk)
							})

							myui.Popover(menuTrigger, g.commitMenuOpen, func(panel myui.Element) {
								panel.Style(
									s.Width(176), s.Padding(4), s.Radius(10), s.Gap(1),
									s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
									s.Shadow(colMenuShadow),
								).Children(func() {
									gitMenuRow(icUpload, p.tr("提交并推送", "Commit & Push"), false, func() {
										g.commitMenuOpen.Set(false)
										doCommit(true, false)
									})
									gitMenuRow(icPencil, p.tr("修正上次提交 (Amend)", "Amend last commit"), false, func() {
										g.commitMenuOpen.Set(false)
										doCommit(false, true)
									})
								})
							}, myui.Placement{Side: myui.SideTop, Align: s.End, Offset: 4})
						})
					})
				})
			})
		})
	}

	renderDiffPane := func(showBack bool) {
		myui.Column().Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
			myui.Dynamic(func() {
				sel := g.selected.Get()
				if sel.path == "" {
					panelEmptyCenter(icPanelChanges, p.tr("选择一个文件以查看差异", "Select a file to inspect diff"))
					return
				}

				myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
					s.Height(38), s.Padding(0, 8), s.Gap(6), s.NoShrink(true),
					s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
				).Children(func() {
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.Grow(1), s.MinWidth(0)).Children(func() {
						if showBack {
							iconBtn(icArrowLeft, p.tr("返回", "Back"), func() { g.narrowInDiff.Set(false) })
						}
						myui.Text(sel.path).Style(s.Font("monospace"), s.FontSize(12), s.FontWeight(s.Medium), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
					})
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
						if sel.scope == "working" {
							if sel.staged {
								quietTab(func() string { return p.tr("取消暂存", "Unstage") }, func() bool { return false }, func() {
									runAction(protocol.RepositoryRequest{Action: "unstage", Path: sel.path}, nil)
								})
							} else {
								quietTab(func() string { return p.tr("暂存", "Stage") }, func() bool { return false }, func() {
									runAction(protocol.RepositoryRequest{Action: "stage", Path: sel.path}, nil)
								})
							}
						}
						quietTab(func() string { return p.str().DiffUnified }, func() bool { return p.diffLayout.Get() == 0 }, func() { p.setDiffLayout(0) })
						quietTab(func() string { return p.str().DiffSplit }, func() bool { return p.diffLayout.Get() == 1 }, func() { p.setDiffLayout(1) })
					})
				})

				if g.diffLoading.Get() {
					panelEmptyCenter(icPanelChanges, p.tr("正在加载差异…", "Loading diff…"))
					return
				}
				if errMsg := g.diffErr.Get(); errMsg != "" {
					panelEmptyCenter(icAlert, errMsg)
					return
				}
				before := g.diffBefore.Get()
				after := g.diffAfter.Get()
				layout := p.diffLayout.Get()
				entry := buildDiffEntry(client.DiffFile{Path: sel.path, OldText: before, NewText: after}, layout)
				editor.DiffView(entry.state).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0))
			})
		})
	}

	myui.Dynamic(func() {
		if p.isWide() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
				myui.Column().Style(
					s.Width(340), s.NoShrink(true), s.Height(s.Fill),
					s.BorderWidth(0, 1, 0, 0), s.BorderColor(colHairline),
				).Children(func() { renderFileListPane(true) })
				renderDiffPane(false)
			})
			return
		}
		if g.narrowInDiff.Get() && g.selected.Get().path != "" {
			renderDiffPane(true)
			return
		}
		renderFileListPane(false)
	})
}

func (p *workspacePanel) renderChangeGroup(
	g *panelGitState,
	title string,
	files []protocol.Change,
	allowStage bool,
	isStaged bool,
	sel gitDiffTarget,
	onSelect func(protocol.Change),
	onToggleStage func(protocol.Change),
	onToggleAll func(),
	onDiscard func(protocol.Change),
) {
	// Section header with Stage All / Unstage All checkbox and count
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
		s.Height(28), s.Padding(0, 6), s.Gap(6), s.NoShrink(true),
	).Children(func() {
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
			if allowStage && onToggleAll != nil {
				lbl := p.tr("全部暂存", "Stage all")
				if isStaged {
					lbl = p.tr("全部取消暂存", "Unstage all")
				}
				gitCheckbox(isStaged, false, lbl, onToggleAll)
			}
			myui.Text(fmt.Sprintf("%s (%d)", title, len(files))).Style(
				s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(colTextSecondary),
			)
		})
	})

	dirs := map[string][]protocol.Change{}
	var order []string
	for _, f := range files {
		dir := path.Dir(f.Path)
		if _, ok := dirs[dir]; !ok {
			order = append(order, dir)
		}
		dirs[dir] = append(dirs[dir], f)
	}

	prefix := "u|"
	if isStaged {
		prefix = "s|"
	}

	for _, dir := range order {
		dir := dir
		expanded := g.dirExpandedSignal(prefix + dir)
		if dir != "." {
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
				s.Height(26), s.Width(s.Fill), s.NoShrink(true), s.Padding(0, 6), s.Radius(6),
				s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer),
			).Role(myui.RoleButton).Label(dir).OnClick(func() {
				expanded.Set(!expanded.Peek())
			}).Children(func() {
				foldChevron(expanded.Get, 11, colTextTertiary)
				glyph(icFolder, 13, colTextSecondary)
				myui.Text(dir).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
				myui.Text(fmt.Sprintf("%d", len(dirs[dir]))).Style(s.FontSize(11), s.TextColor(colTextTertiary), s.NoShrink(true))
			})
		}

		myui.Show(expanded.Get, func() {
			myui.Column().Style(s.Width(s.Fill), s.When(dir != ".", s.Padding(0, 0, 0, 14)), s.Gap(1)).Children(func() {
				for _, f := range dirs[dir] {
					f := f
					hovered := myui.NewSignal(false)
					isSelected := sel.path == f.Path && (!allowStage || sel.staged == f.Staged)
					row := myui.Row().Style(s.Dynamic(func() s.Attr {
						bg := s.Transparent
						if isSelected {
							bg = colRowSelected
						} else if hovered.Get() {
							bg = colRowHover
						}
						return s.Of(
							s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7),
							s.Height(29), s.Padding(0, 6), s.Radius(6),
							s.Background(bg), s.Cursor(s.CursorPointer), s.Width(s.Fill),
						)
					})).OnHover(func(in bool) { hovered.Set(in) })

					row.Children(func() {
						if allowStage && onToggleStage != nil {
							lbl := p.tr("暂存", "Stage")
							if f.Staged {
								lbl = p.tr("取消暂存", "Unstage")
							}
							gitCheckbox(f.Staged, false, lbl+" "+f.Path, func() { onToggleStage(f) })
						}
						// Main clickable file target
						myui.Row().Style(
							s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
							s.Grow(1), s.MinWidth(0), s.Height(s.Fill),
						).Role(myui.RoleButton).Label(f.Path).OnClick(func() {
							onSelect(f)
						}).Children(func() {
							myui.Text(f.Status).Style(
								s.Font("monospace"), s.FontSize(11), s.FontWeight(s.Semibold),
								s.TextColor(changeStatusColor(f.Status)), s.Width(12), s.NoShrink(true),
							)
							myui.Text(path.Base(f.Path)).Style(
								s.FontSize(12.5), s.MaxLines(1), s.MinWidth(0), s.Grow(1),
							)
						})

						// Diff stats
						if f.Added > 0 || f.Deleted > 0 {
							myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
								if f.Added > 0 {
									myui.Text(fmt.Sprintf("+%d", f.Added)).Style(s.Font("monospace"), s.FontSize(11), s.TextColor(s.Palette.Success))
								}
								if f.Deleted > 0 {
									myui.Text(fmt.Sprintf("−%d", f.Deleted)).Style(s.Font("monospace"), s.FontSize(11), s.TextColor(s.Palette.Danger))
								}
							})
						}

						// Hover discard button for unstaged files
						if onDiscard != nil {
							myui.Show(hovered.Get, func() {
								myui.Row().Style(
									s.Width(20), s.Height(20), s.Radius(4), s.NoShrink(true),
									s.Align(s.Center), s.Justify(s.Center),
									s.Hover(s.Background(colBarPressed)), s.Cursor(s.CursorPointer),
								).Role(myui.RoleButton).Label(p.tr("丢弃更改", "Discard") + " " + f.Path).OnClick(func() {
									onDiscard(f)
								}).Children(func() {
									glyph(icDiscard, 12, colTextSecondary)
								})
							})
						}
					})
				}
			})
		})
	}
}

func gitMenuRow(ic *myui.SVG, label string, danger bool, onClick func()) {
	col := s.Palette.Text
	iconCol := colBarInk
	if danger {
		col = s.Palette.Danger
		iconCol = s.Palette.Danger
	}
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8),
		s.Height(30), s.Padding(0, 8), s.Radius(6),
		s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer), s.Width(s.Fill),
	).Focusable().Role(myui.RoleButton).Label(label).OnClick(onClick).Children(func() {
		glyph(ic, 13, iconCol)
		myui.Text(label).Style(s.FontSize(12), s.TextColor(col), s.MaxLines(1), s.Grow(1))
	})
}

// gitHistoryView renders Zeron's commit history with ref badges, timeline dots,
// relative dates, short SHAs, and wide two-pane commit detail + live diff preview.
func (p *workspacePanel) gitHistoryView() {
	if p.workspace == "" {
		panelEmptyCenter(icPanelHistory, stringsFor(p.panelTarget.lang).NoProject)
		return
	}
	h := p.state.history

	loadDiff := func(rev, file string) {
		h.diffSeq++
		seq := h.diffSeq
		if rev == "" || file == "" {
			h.diffBefore.Set("")
			h.diffAfter.Set("")
			h.diffErr.Set("")
			h.diffLoading.Set(false)
			return
		}
		h.diffLoading.Set(true)
		h.diffErr.Set("")
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			r, err := p.client.(repositoryClient).Repository(ctx, p.host, protocol.RepositoryRequest{
				WorkspaceID: p.workspace,
				Checkout:    p.dir,
				Action:      "diff",
				Revision:    rev,
				Path:        file,
			})
			p.postUI(func() {
				if seq != h.diffSeq {
					return
				}
				h.diffLoading.Set(false)
				if err != nil {
					h.diffErr.Set(err.Error())
					return
				}
				h.diffBefore.Set(r.Before)
				h.diffAfter.Set(r.After)
			})
		}()
	}

	loadRevision := func(revID string) {
		h.selectedRev.Set(revID)
		h.revSeq++
		seq := h.revSeq
		if revID == "" {
			h.revDetail.Set(nil)
			h.selectedFile.Set("")
			h.revLoading.Set(false)
			return
		}
		h.revLoading.Set(true)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			r, err := p.client.(repositoryClient).Repository(ctx, p.host, protocol.RepositoryRequest{
				WorkspaceID: p.workspace,
				Checkout:    p.dir,
				Action:      "revision",
				Revision:    revID,
			})
			p.postUI(func() {
				if seq != h.revSeq {
					return
				}
				h.revLoading.Set(false)
				if err != nil {
					p.setClientErr(err)
					return
				}
				h.revDetail.Set(&r)
				if len(r.Changes) > 0 {
					h.selectedFile.Set(r.Changes[0].Path)
					loadDiff(revID, r.Changes[0].Path)
				} else {
					h.selectedFile.Set("")
					loadDiff("", "")
				}
			})
		}()
	}

	loadHistory := func() {
		h.historySeq++
		seq := h.historySeq
		h.busy.Set(true)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			defer cancel()
			r, err := p.client.(repositoryClient).Repository(ctx, p.host, protocol.RepositoryRequest{
				WorkspaceID: p.workspace,
				Checkout:    p.dir,
				Action:      "history",
			})
			p.postUI(func() {
				if seq != h.historySeq {
					return
				}
				h.busy.Set(false)
				if err != nil {
					p.setClientErr(err)
					return
				}
				h.commits.Set(r.History)
				if h.selectedRev.Peek() == "" && len(r.History) > 0 && p.isWidePeek() {
					loadRevision(r.History[0].ID)
				}
			})
		}()
	}

	if !h.loadedOnce {
		h.loadedOnce = true
		loadHistory()
	}

	renderCommitList := func() {
		myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			// Search + refresh header
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
				s.Height(38), s.Padding(0, 8), s.NoShrink(true),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
			).Children(func() {
				glyph(icSearch, 13, colTextTertiary)
				myui.TextInput(h.filter).Placeholder(p.tr("搜索提交、作者或 SHA…", "Search commits…")).
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(12))
				myui.Show(func() bool { return h.filter.Get() != "" }, func() {
					iconBtn(icClose, p.tr("清除", "Clear"), func() { h.filter.Set("") })
				})
				myui.DynamicOn(h.busy.Get, func(busy bool) {
					if busy {
						myui.Row().Style(s.Width(28), s.Height(28), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
							thinkingSpinnerSized(13)
						})
					} else {
						iconBtn(icRefresh, p.tr("刷新", "Refresh"), loadHistory)
					}
				})
			})

			myui.ScrollView().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Children(func() {
				myui.Dynamic(func() {
					commits := h.commits.Get()
					q := strings.ToLower(strings.TrimSpace(h.filter.Get()))
					selRev := h.selectedRev.Get()
					if len(commits) == 0 {
						if h.busy.Get() {
							panelEmptyCenter(icPanelHistory, p.tr("正在加载提交历史…", "Loading history…"))
						} else {
							panelEmptyCenter(icPanelHistory, p.tr("暂无提交记录", "No commits yet"))
						}
						return
					}

					var filtered []protocol.Revision
					for _, c := range commits {
						if q == "" || strings.Contains(strings.ToLower(c.Title), q) ||
							strings.Contains(strings.ToLower(c.Author), q) ||
							strings.Contains(strings.ToLower(c.ID), q) {
							filtered = append(filtered, c)
						}
					}
					if len(filtered) == 0 {
						panelEmptyCenter(icSearch, p.tr("没有匹配的提交", "No matching commits"))
						return
					}

					myui.Column().Style(s.Padding(6), s.Gap(2), s.Width(s.Fill)).Children(func() {
						for i, c := range filtered {
							c := c
							shortSHA := c.ID
							if len(shortSHA) > 7 {
								shortSHA = shortSHA[:7]
							}
							isSel := c.ID == selRev
							isHead := false
							for _, ref := range c.Refs {
								if ref == "HEAD" || strings.HasPrefix(ref, "HEAD -> ") {
									isHead = true
									break
								}
							}
							bg := s.Transparent
							if isSel {
								bg = colRowSelected
							}

							myui.Row().Style(
								s.Direction(s.Horizontal), s.Align(s.Start), s.Gap(8),
								s.Padding(7, 8), s.Radius(7), s.Background(bg),
								s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer), s.Width(s.Fill),
							).Focusable().Role(myui.RoleButton).Label(c.Title).OnClick(func() {
								h.narrowInDiff.Set(false)
								loadRevision(c.ID)
							}).Children(func() {
								// Minimalist timeline dot
								myui.Column().Style(s.Width(12), s.Align(s.Center), s.Padding(5, 0, 0, 0), s.NoShrink(true)).Children(func() {
									dotCol := colTextTertiary
									if isHead || i == 0 {
										dotCol = colAccentTint
									}
									myui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.Background(dotCol))
								})

								myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
									myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.Width(s.Fill)).Children(func() {
										myui.Text(c.Title).Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
										myui.Text(shortSHA).Style(s.Font("monospace"), s.FontSize(10.5), s.TextColor(colTextTertiary), s.NoShrink(true))
									})
									// Optional ref chips (HEAD / branch / tag)
									if len(c.Refs) > 0 {
										myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.Wrap(true)).Children(func() {
											for idx, ref := range c.Refs {
												if idx >= 3 {
													break
												}
												renderRefChip(ref)
											}
										})
									}
									myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(6)).Children(func() {
										myui.Text(c.Author).Style(s.FontSize(11), s.TextColor(colTextSecondary), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
										myui.Text(formatRelativeCommitTime(c.Timestamp, c.Date, p.panelTarget.lang)).Style(s.FontSize(11), s.TextColor(colTextTertiary), s.NoShrink(true))
									})
								})
							})
						}
					})
				})
			})
		})
	}

	renderDetailPane := func(narrow bool) {
		myui.Column().Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
			myui.Dynamic(func() {
				revID := h.selectedRev.Get()
				if revID == "" {
					panelEmptyCenter(icPanelHistory, p.tr("选择一个提交以查看详情", "Select a commit to inspect"))
					return
				}
				if h.revLoading.Get() {
					panelEmptyCenter(icPanelHistory, p.tr("正在加载提交详情…", "Loading commit…"))
					return
				}
				det := h.revDetail.Get()
				if det == nil {
					return
				}

				if narrow && h.narrowInDiff.Get() && h.selectedFile.Get() != "" {
					selFile := h.selectedFile.Get()
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
						s.Height(38), s.Padding(0, 8), s.Gap(6), s.NoShrink(true),
						s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
					).Children(func() {
						myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.Grow(1), s.MinWidth(0)).Children(func() {
							iconBtn(icArrowLeft, p.tr("返回", "Back"), func() { h.narrowInDiff.Set(false) })
							myui.Text(selFile).Style(s.Font("monospace"), s.FontSize(12), s.FontWeight(s.Medium), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
						})
						myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2), s.NoShrink(true)).Children(func() {
							quietTab(func() string { return p.str().DiffUnified }, func() bool { return p.diffLayout.Get() == 0 }, func() { p.setDiffLayout(0) })
							quietTab(func() string { return p.str().DiffSplit }, func() bool { return p.diffLayout.Get() == 1 }, func() { p.setDiffLayout(1) })
						})
					})
					if h.diffLoading.Get() {
						panelEmptyCenter(icPanelChanges, p.tr("正在加载差异…", "Loading diff…"))
						return
					}
					if errMsg := h.diffErr.Get(); errMsg != "" {
						panelEmptyCenter(icAlert, errMsg)
						return
					}
					entry := buildDiffEntry(client.DiffFile{Path: selFile, OldText: h.diffBefore.Get(), NewText: h.diffAfter.Get()}, p.diffLayout.Get())
					editor.DiffView(entry.state).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0))
					return
				}

				// Commit metadata header
				myui.Column().Style(
					s.Padding(10, 12), s.Gap(6), s.NoShrink(true),
					s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
				).Children(func() {
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(6)).Children(func() {
						myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.Grow(1), s.MinWidth(0)).Children(func() {
							if narrow {
								iconBtn(icArrowLeft, p.tr("返回", "Back"), func() { h.selectedRev.Set("") })
							}
							title := revID
							if det.Revision != nil && det.Revision.Title != "" {
								title = det.Revision.Title
							}
							myui.Text(title).Style(s.FontSize(13.5), s.FontWeight(s.Semibold), s.MaxLines(2), s.MinWidth(0), s.Grow(1))
						})
						short := revID
						if len(short) > 8 {
							short = short[:8]
						}
						copiedSHA, copySHA := newCopyFeedback()
						shaBtn := myui.Row().Style(
							s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5),
							s.Padding(5, 10), s.Radius(7), s.NoShrink(true),
							s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
							s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
							s.Cursor(s.CursorPointer),
						).Focusable().Role(myui.RoleButton).Label(short).Tooltip(func() string {
							if copiedSHA.Get() {
								return p.tr("已复制", "Copied")
							}
							return p.tr("复制提交 SHA", "Copy commit SHA")
						}).OnClick(func() { copySHA(revID) })
						shaBtn.Children(func() {
							myui.DynamicOn(copiedSHA.Get, func(isCopied bool) {
								if isCopied {
									glyph(icCheck, 12, s.Palette.Text)
								} else {
									glyph(icCopy, 12, colTextTertiary)
								}
							})
							myui.Text(short).Style(s.Font("monospace"), s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text))
						})
					})
					if det.Revision != nil {
						if det.Revision.Body != "" {
							myui.Text(det.Revision.Body).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.MaxLines(4))
						}
						myui.Text(fmt.Sprintf("%s · %s · %d %s",
							det.Revision.Author, det.Revision.Date, len(det.Changes), p.tr("个文件", "files"),
						)).Style(s.FontSize(11.5), s.TextColor(colTextTertiary))
					}
				})

				// Changed files strip/list
				selFile := h.selectedFile.Get()
				myui.ScrollView().Style(
					s.When(!narrow, s.MaxHeight(160)), s.When(narrow, s.Grow(1)),
					s.Width(s.Fill), s.MinHeight(0),
					s.When(!narrow, s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline)),
				).Children(func() {
					myui.Column().Style(s.Padding(6), s.Gap(1), s.Width(s.Fill)).Children(func() {
						for _, ch := range det.Changes {
							ch := ch
							isSel := ch.Path == selFile
							bg := s.Transparent
							if isSel {
								bg = colRowSelected
							}
							myui.Row().Style(
								s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7),
								s.Height(28), s.Padding(0, 8), s.Radius(6),
								s.Background(bg), s.Hover(s.Background(colRowHover)),
								s.Cursor(s.CursorPointer), s.Width(s.Fill),
							).Role(myui.RoleButton).Label(ch.Path).OnClick(func() {
								h.selectedFile.Set(ch.Path)
								if narrow {
									h.narrowInDiff.Set(true)
								}
								loadDiff(revID, ch.Path)
							}).Children(func() {
								myui.Text(ch.Status).Style(
									s.Font("monospace"), s.FontSize(11), s.FontWeight(s.Semibold),
									s.TextColor(changeStatusColor(ch.Status)), s.Width(12), s.NoShrink(true),
								)
								myui.Text(ch.Path).Style(s.Font("monospace"), s.FontSize(12), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
								if ch.Added > 0 {
									myui.Text(fmt.Sprintf("+%d", ch.Added)).Style(s.Font("monospace"), s.FontSize(11), s.TextColor(s.Palette.Success), s.NoShrink(true))
								}
								if ch.Deleted > 0 {
									myui.Text(fmt.Sprintf("−%d", ch.Deleted)).Style(s.Font("monospace"), s.FontSize(11), s.TextColor(s.Palette.Danger), s.NoShrink(true))
								}
							})
						}
					})
				})

				// Inline diff viewer in wide mode
				if !narrow && h.selectedFile.Get() != "" {
					selFile := h.selectedFile.Get()
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
						s.Height(32), s.Padding(0, 10), s.Gap(6), s.NoShrink(true),
						s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
					).Children(func() {
						myui.Text(selFile).Style(s.Font("monospace"), s.FontSize(11.5), s.TextColor(colTextSecondary), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
						myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2), s.NoShrink(true)).Children(func() {
							quietTab(func() string { return p.str().DiffUnified }, func() bool { return p.diffLayout.Get() == 0 }, func() { p.setDiffLayout(0) })
							quietTab(func() string { return p.str().DiffSplit }, func() bool { return p.diffLayout.Get() == 1 }, func() { p.setDiffLayout(1) })
						})
					})
					if h.diffLoading.Get() {
						panelEmptyCenter(icPanelChanges, p.tr("正在加载差异…", "Loading diff…"))
						return
					}
					if errMsg := h.diffErr.Get(); errMsg != "" {
						panelEmptyCenter(icAlert, errMsg)
						return
					}
					entry := buildDiffEntry(client.DiffFile{Path: selFile, OldText: h.diffBefore.Get(), NewText: h.diffAfter.Get()}, p.diffLayout.Get())
					editor.DiffView(entry.state).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0))
				}
			})
		})
	}

	myui.Dynamic(func() {
		if p.isWide() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
				myui.Column().Style(
					s.Width(340), s.NoShrink(true), s.Height(s.Fill),
					s.BorderWidth(0, 1, 0, 0), s.BorderColor(colHairline),
				).Children(renderCommitList)
				renderDetailPane(false)
			})
			return
		}
		if h.selectedRev.Get() != "" {
			renderDetailPane(true)
			return
		}
		renderCommitList()
	})
}

func renderRefChip(raw string) {
	label := raw
	ic := icGitBranch
	bg := colSurfaceSubtle
	fg := colTextSecondary
	if head, ok := strings.CutPrefix(raw, "HEAD -> "); ok {
		label = head
		bg = colRowSelected
		fg = s.Palette.Text
	} else if tag, ok := strings.CutPrefix(raw, "tag: "); ok {
		label = tag
		ic = icTag
		bg = colWarnWash
		fg = s.Palette.Warning
	} else if strings.Contains(raw, "/") {
		ic = icCloud
	}
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(3),
		s.Padding(1, 5), s.Radius(4), s.Background(bg), s.NoShrink(true),
	).Children(func() {
		glyph(ic, 10, fg)
		myui.Text(label).Style(s.FontSize(10.5), s.FontWeight(s.Medium), s.TextColor(fg), s.NoWrap(true))
	})
}
