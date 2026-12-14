package ui

import (
	"context"
	"fmt"
	"path"
	"reflect"
	"slices"

	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type panelGitState struct {
	pushing             *myui.Signal[bool]
	pushError           *myui.Signal[string]
	remoteBranches      *myui.Signal[[]string]
	baseFilter          *myui.Signal[string]
	base                string
	scopeMenu, baseMenu *myui.Signal[bool]
	scope               *myui.Signal[string] // working, branch or turn
	status              *myui.Signal[*protocol.RepositoryResult]
	filter              *myui.Signal[string]
	commitMsg           *myui.Signal[string]
	busy                *myui.Signal[bool]
	selected            *myui.Signal[string]
	expanded            map[string]*myui.Signal[bool]
	branches            *myui.Signal[[]string]
	branchMenuOpen      *myui.Signal[bool]
	branchFilter        *myui.Signal[string]
	branchTags          *myui.Signal[map[string]string]
	newBranchName       *myui.Signal[string]
	moreMenuOpen        *myui.Signal[bool]
	commitMenuOpen      *myui.Signal[bool]
	discardTarget       *myui.Signal[string] // Empty selects all listed changes.
	discardOpen         *myui.Signal[bool]
	collapsedDirs       map[string]*myui.Signal[bool]
	statusSeq           uint64
	branchesSeq         uint64
	needsRefresh        bool

	wrap *myui.Signal[bool]
}

func newPanelGitState() *panelGitState {
	return &panelGitState{
		pushing:        myui.NewSignal(false),
		pushError:      myui.NewSignal(""),
		remoteBranches: myui.NewSignalFunc([]string(nil), slices.Equal[[]string]),
		baseFilter:     myui.NewSignal(""),
		scope:          myui.NewSignal("working"),
		scopeMenu:      myui.NewSignal(false),
		baseMenu:       myui.NewSignal(false),
		wrap:           myui.NewSignal(false),
		status:         myui.NewSignal[*protocol.RepositoryResult](nil),
		filter:         myui.NewSignal(""),
		commitMsg:      myui.NewSignal(""),
		busy:           myui.NewSignal(false),
		selected:       myui.NewSignal(""),
		expanded:       make(map[string]*myui.Signal[bool]),
		branches:       myui.NewSignalFunc([]string(nil), nil),
		branchMenuOpen: myui.NewSignal(false),
		branchFilter:   myui.NewSignal(""),
		branchTags:     myui.NewSignalFunc(map[string]string(nil), nil),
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

func stagedFiles(st *protocol.RepositoryResult) int {
	if st == nil || st.Conflicts > 0 {
		return 0
	}
	n := 0
	for _, c := range st.Changes {
		if c.Staged {
			n++
		}
	}
	return n
}

func (p *workspacePanel) gitScopePicker(g *panelGitState, choose func(string, string)) {
	type option struct {
		key          string
		icon         *myui.SVG
		label, about string
	}
	options := []option{
		{"working", icPencil, p.tr("工作区", "Working tree"), p.tr("自上次提交以来，无论是否已暂存", "Since the last commit, staged or not")},
		{"branch", icGitBranch, p.tr("分支", "Branch"), p.tr("这个分支离开基准分支以来的全部更改", "Changes since diverging from the base")},
		{"turn", icChat, p.tr("上一轮", "Last turn"), p.tr("这个对话上一轮所做的更改", "Changes made in this chat’s last turn")},
	}
	anchor := myui.Row().Style(s.Height(24), s.Padding(0, 6), s.Gap(6), s.Align(s.Center), s.Radius(6), s.When(g.scopeMenu.Get, s.Background(colRowSelected)), s.Hover(s.Background(colRowHover)), s.NoShrink(true), s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Label(p.tr("更改范围", "Change scope")).Disabled(g.busy.Get).OnClick(func() { g.scopeMenu.Set(!g.scopeMenu.Peek()) })
	anchor.Children(func() {
		myui.Dynamic(func() {
			current := g.scope.Get()
			for _, o := range options {
				if current == o.key {
					glyph(o.icon, 12, colBarInk)
					myui.Text(o.label).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
				}
			}
		})
	})
	myui.Popover(anchor, g.scopeMenu, func(panel myui.Element) {
		locationPanel(panel, 280)
		panel.Children(func() {
			for _, o := range options {
				myui.Column().Style(s.Height(52), s.Width(s.Fill), s.Padding(8, 10), s.Gap(2), s.Radius(4), s.Justify(s.Center), s.When(func() bool { return g.scope.Get() == o.key }, s.Background(colRowSelected)), s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Label(o.label).OnClick(func() { g.scopeMenu.Set(false); choose(o.key, "") }).Children(func() {
					myui.Row().Style(s.Align(s.Center), s.Gap(10)).Children(func() { glyph(o.icon, 14, colBarInk); myui.Text(o.label).Style(s.FontSize(13), s.FontWeight(s.Medium)) })
					myui.Text(o.about).Style(s.Margin(0, 0, 0, 24), s.FontSize(12), s.TextColor(colTextSecondary))
				})
			}
		})
	}, myui.Placement{Side: myui.SideBottom, Align: s.Start, Offset: 4})
}

func (p *workspacePanel) gitChangesView() {
	if p.workspace == "" {
		panelEmptyCenter(icPanelChanges, stringsFor(p.panelTarget.lang).NoProject)
		return
	}
	g := p.state.git
	viewCtx, cancelView := context.WithCancel(context.Background())

	var loadStatus func()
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
			Branch:      g.base,
			SessionID:   p.parent,
		}
		go func() {
			ctx, cancel := context.WithTimeout(viewCtx, 25*time.Second)
			defer cancel()
			r, err := p.client.(repositoryClient).Repository(ctx, p.host, req)
			p.postUI(func() {
				if seq != g.statusSeq {
					return
				}
				g.busy.Set(false)
				if err != nil {
					if viewCtx.Err() != nil {
						return
					}
					g.status.Set(nil)
					if p.mounted {
						p.setClientErr(err)
					}
					return
				}
				if !reflect.DeepEqual(g.status.Peek(), &r) {
					g.status.Set(&r)
				}
				p.state.branch.Set(r.Branch)
				if scope == "working" {
					p.state.dirtyCount.Set(len(r.Changes))
				}
				p.state.ahead.Set(r.Ahead)
				p.state.behind.Set(r.Behind)

				cur := g.selected.Peek()
				if !slices.ContainsFunc(r.Changes, func(c protocol.Change) bool { return c.Path == cur }) {
					if len(r.Changes) == 0 {
						g.selected.Set("")
					} else {
						g.selected.Set(r.Changes[0].Path)
					}
				}
				if g.needsRefresh && p.mounted {
					g.needsRefresh = false
					loadStatus()
				}
			})
		}()
	}

	loadBranches := func() {
		g.branchesSeq++
		seq := g.branchesSeq
		go func() {
			ctx, cancel := context.WithTimeout(viewCtx, 10*time.Second)
			defer cancel()
			r, err := p.client.(repositoryClient).Repository(ctx, p.host, protocol.RepositoryRequest{
				WorkspaceID: p.workspace,
				Checkout:    p.dir,
				Action:      "branches",
			})
			p.postUI(func() {
				if seq != g.branchesSeq || viewCtx.Err() != nil {
					return
				}
				if err != nil {
					if p.mounted {
						p.setClientErr(err)
					}
					return
				}
				g.branchTags.Set(r.BranchTags)
				g.branches.Set(r.Branches)
				g.remoteBranches.Set(r.RemoteBranches)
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
		g.pushError.Set("")
		g.pushing.Set(req.Action == "push")
		g.busy.Set(true)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			_, err := p.client.(repositoryClient).Repository(ctx, p.host, req)
			p.postUI(func() {
				g.busy.Set(false)
				g.pushing.Set(false)
				if err != nil {
					if req.Action == "push" {
						g.pushError.Set(err.Error())
					} else if p.mounted {
						p.setClientErr(err)
					}
					if p.mounted {
						loadStatus()
					}
					return
				}
				if after != nil && after() {
					return
				}
				if p.mounted {
					loadStatus()
				}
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

	push := func() {
		runAction(protocol.RepositoryRequest{Action: "push"}, func() {
			if p.mounted {
				p.notifyToast(p.tr("已推送到远程", "Pushed to remote"), "info")
			}
		})
	}
	doCommit := func(andPush, amend bool) {
		msg := strings.TrimSpace(g.commitMsg.Peek())
		if msg == "" {
			p.notifyToast(p.tr("请输入提交信息", "Enter a commit message"), "info")
			return
		}
		if g.scope.Peek() != "working" || stagedFiles(g.status.Peek()) == 0 {
			return
		}
		req := protocol.RepositoryRequest{
			Action:  "commit",
			Message: msg,
			Amend:   amend,
		}
		runActionWith(req, func() bool {
			if strings.TrimSpace(g.commitMsg.Peek()) == msg {
				g.commitMsg.Set("")
			}
			if p.mounted {
				p.notifyToast(p.tr("已提交更改", "Changes committed"), "info")
			}
			if andPush {
				push()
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
				g.needsRefresh = true
			} else {
				loadStatus()
			}
		}
	})
	// Defer the initial load outside the component render body to avoid owned writes.
	cancelInit := p.ctx.After(0, func() {
		if p.mounted && !g.busy.Peek() {
			loadStatus()
		}
	})
	active, hidden := p.ctx.WindowActive(), p.ctx.WindowHidden()
	myui.Watch(func() bool { return active.Get() && !hidden.Get() }, func(on, prev bool) {
		if on && !prev && !g.busy.Peek() && !g.discardOpen.Peek() {
			loadStatus()
		}
	})
	var cancelTick func()
	var refresh func()
	refresh = func() {
		if !myui.Untrack(hidden.Get) && !g.busy.Peek() && !g.discardOpen.Peek() && !g.commitMenuOpen.Peek() {
			loadStatus()
		}
		cancelTick = p.ctx.After(time.Minute, refresh)
	}
	cancelTick = p.ctx.After(time.Minute, refresh)
	myui.OnCleanup(func() {
		cancelView()
		cancelInit()
		cancelTick()
		unsub()
		g.branchMenuOpen.Set(false)
		g.baseMenu.Set(false)
		g.scopeMenu.Set(false)
		g.moreMenuOpen.Set(false)
		g.commitMenuOpen.Set(false)
	})

	// Discard confirmation dialog (native modal, never deletes without confirmation).
	myui.Dialog(g.discardOpen, func(panel myui.Element) {
		target := g.discardTarget.Peek()
		paths := []string{target}
		if target == "" {
			paths = nil
			if st := g.status.Peek(); st != nil {
				for _, c := range st.Changes {
					if c.Status != "U" {
						paths = append(paths, c.Path)
					}
				}
			}
		}
		panel.Style(
			s.Width(360), s.Padding(18), s.Radius(14), s.Gap(12),
			s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
			s.Shadow(colMenuShadow),
		).Children(func() {
			title := fmt.Sprintf(p.tr("放弃对 %d 个文件的更改？", "Discard changes to %d files?"), len(paths))
			if len(paths) == 1 {
				title = fmt.Sprintf(p.tr("放弃对 %s 的更改？", "Discard changes to %s?"), path.Base(paths[0]))
			}
			body := p.tr("它们会恢复到上一次提交的样子，新文件会被删除。此操作无法撤销。", "Files will be restored to the last commit and new files deleted. This cannot be undone.")
			myui.Text(title).Style(s.FontSize(14.5), s.FontWeight(s.Semibold))
			myui.Text(body).Style(s.FontSize(12.5), s.TextColor(colTextSecondary))
			myui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8), s.Padding(4, 0, 0, 0)).Children(func() {
				quietActionPill(p.tr("取消", "Cancel"), false, func() { g.discardOpen.Set(false) })
				myui.Row().Style(
					s.Padding(5, 12), s.Radius(7), s.Background(s.Palette.Danger),
					s.Hover(s.Opacity(0.9)), s.Pressed(s.Opacity(0.78)),
					s.Cursor(s.CursorPointer), s.NoShrink(true),
				).Focusable().Role(myui.RoleButton).Label(p.tr("放弃", "Discard")).OnClick(func() {
					g.discardOpen.Set(false)
					runAction(protocol.RepositoryRequest{Action: "discard", Paths: paths}, nil)
				}).Children(func() {
					myui.Text(p.tr("放弃", "Discard")).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Hex("#ffffff")))
				})
			})
		})
	})

	naming := myui.NewSignal(false)
	createBranch := func() {
		name := strings.TrimSpace(g.newBranchName.Peek())
		if name == "" || g.busy.Peek() {
			return
		}
		runAction(protocol.RepositoryRequest{Action: "switch", Branch: name, CreateBranch: true}, func() {
			naming.Set(false)
			g.newBranchName.Set("")
		})
	}
	myui.Dialog(naming, func(panel myui.Element) {
		panel.Style(s.Width(360), s.Padding(18), s.Gap(12), s.Radius(14), s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm), s.Shadow(colMenuShadow)).Children(func() {
			from := "HEAD"
			if st := g.status.Peek(); st != nil && !st.Detached && st.Branch != "" {
				from = st.Branch
			}
			myui.Text(p.tr("新建分支", "New branch")).Style(s.FontSize(15), s.FontWeight(s.Semibold))
			myui.Text(fmt.Sprintf(p.tr("从 %s 新建，并带上你的更改。", "Create from %s and carry your changes over."), from)).Style(s.FontSize(13), s.TextColor(colTextSecondary))
			myui.TextInput(g.newBranchName).Placeholder("feature/name").OnSubmit(createBranch).AutoFocus().Style(s.Width(s.Fill), s.FontSize(13)).Label(p.tr("分支名称", "Branch name"))
			myui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8)).Children(func() {
				quietActionPill(p.tr("取消", "Cancel"), false, func() { naming.Set(false) })
				canCreate := func() bool { return !g.busy.Get() && strings.TrimSpace(g.newBranchName.Get()) != "" }
				myui.Row().Style(
					s.Height(28), s.Padding(0, 12), s.Align(s.Center), s.Radius(7),
					s.Background(colPrimaryBg), s.Hover(s.Background(colPrimaryHover)), s.Pressed(s.Opacity(0.8)),
					s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)),
					s.Cursor(s.CursorPointer), s.NoShrink(true),
				).Disabled(func() bool { return !canCreate() }).Focusable().Role(myui.RoleButton).Label(p.tr("创建并切换", "Create and switch")).OnClick(createBranch).Children(func() {
					myui.Text(p.tr("创建并切换", "Create and switch")).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colPrimaryInk), s.NoWrap(true))
				})
			})
		})
	})
	branchList := func(panel myui.Element, compare bool, choose func(string, string)) {
		width, filter := float32(300), g.branchFilter
		if compare {
			width, filter = 280, g.baseFilter
		}
		locationPanel(panel, width)
		panel.Style(s.Padding(0), s.Gap(0)).Children(func() {
			myui.Row().Style(s.Height(37), s.Width(s.Fill), s.Padding(0, 12), s.Align(s.Center), s.Gap(8), s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline)).Children(func() {
				glyph(icSearch, 13, colTextSecondary)
				searchField := myui.TextInputBase(filter).Placeholder(p.tr("查找分支…", "Find a branch…"))
				searchField.Label(p.tr("查找分支", "Find a branch")).AutoFocus().Style(
					s.Grow(1), s.MinWidth(0), s.Height(29), s.Padding(0),
					s.FontSize(13), s.Background(s.Transparent), s.BorderWidth(0),
				)
			})
			myui.ScrollView().Scrollbars(false).Style(s.MaxHeight(220), s.Width(s.Fill)).Children(func() {
				myui.Dynamic(func() {
					query := strings.TrimSpace(filter.Get())
					q := strings.ToLower(query)
					cur, curBase := "", g.base
					if st := g.status.Get(); st != nil {
						if !st.Detached {
							cur = st.Branch
						}
						if curBase == "" {
							curBase = st.BaseBranch
						}
					}
					local, remote, tags := g.branches.Get(), g.remoteBranches.Get(), g.branchTags.Get()
					myui.Column().Style(s.Width(s.Fill), s.Padding(4), s.Gap(2)).Children(func() {
						count := 0
						show := func(name, ref, tag string, icon *myui.SVG) {
							if !strings.Contains(strings.ToLower(name), q) {
								return
							}
							count++
							selected := (!compare && ref == cur) || (compare && curBase != "" && (ref == curBase || name == curBase || strings.TrimPrefix(ref, "refs/remotes/") == curBase))
							myui.Row().Style(
								s.Width(s.Fill), s.Height(28), s.Align(s.Center), s.Gap(8), s.Padding(0, 8), s.Radius(6),
								s.When(selected, s.Background(colRowSelected)),
								s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
								s.Cursor(s.CursorPointer),
							).Focusable().Role(myui.RoleButton).Label(name).OnClick(func() { choose(name, ref) }).Children(func() {
								glyph(icon, 14, colTextSecondary)
								myui.Text(name).Style(s.FontSize(13), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
								if tag != "" {
									myui.Text(tag).Style(s.FontSize(11), s.TextColor(colTextSecondary), s.MaxLines(1), s.MaxWidth(85), s.NoShrink(true))
								}
							})
						}
						for _, br := range local {
							tag := tags[br]
							if br == cur {
								if compare {
									continue
								}
								tag = p.tr("当前", "Current")
							}
							show(br, br, tag, icGitBranch)
						}
						for _, br := range remote {
							origin, name, ok := strings.Cut(br, "/")
							if !ok {
								continue
							}
							if compare {
								name = br
								origin = ""
							} else if slices.Contains(local, name) {
								continue
							}
							show(name, "refs/remotes/"+br, origin, icCloud)
						}
						if count == 0 && query != "" {
							myui.Text(fmt.Sprintf(p.tr("没有匹配“%s”的分支", "No branches matching “%s”"), query)).Style(s.FontSize(12), s.Padding(12), s.TextColor(colTextSecondary), s.MaxLines(2))
						}
					})
				})
			})
			if !compare {
				myui.Column().Style(s.Width(s.Fill), s.Padding(4), s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline)).Children(func() {
					gitMenuRow(icPlus, p.tr("新建分支", "New branch"), false, func() {
						g.branchMenuOpen.Set(false)
						g.newBranchName.Set("")
						naming.Set(true)
					}).Style(s.Height(28), s.Radius(6), s.Padding(0, 8), s.Gap(8))
				})
			}
		})
	}
	renderBranch := func() {
		branchAnchor := myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5),
			s.Height(26), s.Padding(0, 6), s.Radius(6),
			s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
			s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)),
			s.Cursor(s.CursorPointer), s.MinWidth(38), s.MaxWidth(160), s.Shrink(1),
		).Disabled(g.busy.Get).Focusable().Role(myui.RoleButton).Label(p.tr("切换分支", "Switch branch"))
		onBranchActivate := suppressAutoFocusRing(branchAnchor, g.branchMenuOpen)
		branchAnchor.OnClick(func() {
			onBranchActivate()
			if g.busy.Peek() {
				return
			}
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
				if st := g.status.Get(); st != nil && (st.Detached || st.Branch == "") {
					return p.tr("没有分支", "No branch")
				} else if st != nil {
					return st.Branch
				}
				if br := p.state.branch.Get(); br != "" {
					return br
				}
				return "…"
			}).Style(s.FontSize(12), s.FontWeight(s.Medium), s.MaxLines(1), s.MinWidth(0))

		})

		myui.Popover(branchAnchor, g.branchMenuOpen, func(panel myui.Element) {
			branchList(panel, false, func(name, ref string) {
				g.branchMenuOpen.Set(false)
				if st := g.status.Peek(); st != nil && !st.Detached && st.Branch == name {
					return
				}
				req := protocol.RepositoryRequest{Action: "switch", Branch: name}
				if ref != name {
					req.TrackRef = ref
				}
				runAction(req, nil)
			})
		}, myui.Placement{Side: myui.SideBottom, Align: s.End, Offset: 4})

	}
	changeScope := func(scope, base string) {
		if g.busy.Peek() || (g.scope.Peek() == scope && g.base == base) {
			return
		}
		g.base = base
		g.scope.Set(scope)
		g.status.Set(nil)
		g.selected.Set("")
		loadStatus()
	}
	renderTopToolbar := func() {
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.Height(48), s.Padding(0, 10, 6, 10), s.Gap(6), s.NoShrink(true),
		).Children(func() {

			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.Grow(1), s.MinWidth(0)).Children(func() {

				p.gitScopePicker(g, changeScope)
				myui.Show(func() bool { return g.scope.Get() == "branch" }, func() {
					myui.Text(p.tr("对比", "Against")).Style(s.FontSize(11), s.TextColor(colTextSecondary), s.NoShrink(true))
					base := myui.Row().Style(
						s.MinWidth(0), s.Height(26), s.Align(s.Center), s.Gap(4), s.Padding(0, 6), s.Radius(6),
						s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer),
					).Focusable().Role(myui.RoleButton).Label(p.tr("比较对象", "Compare against")).Disabled(g.busy.Get)
					onBaseActivate := suppressAutoFocusRing(base, g.baseMenu)
					base.OnClick(func() {
						onBaseActivate()
						next := !g.baseMenu.Peek()
						g.baseMenu.Set(next)
						if next {
							g.baseFilter.Set("")
							loadBranches()
						}
					})
					base.Children(func() {
						myui.Text(func() string {
							if st := g.status.Get(); st != nil && st.BaseBranch != "" {
								return st.BaseBranch
							}
							return p.tr("选择一个分支", "Choose branch")
						}).Style(s.FontSize(12), s.MaxLines(1), s.MinWidth(0))
						glyph(icChevDown, 11, colTextTertiary)
					})
					myui.Popover(base, g.baseMenu, func(panel myui.Element) {
						branchList(panel, true, func(_, ref string) { g.baseMenu.Set(false); changeScope("branch", ref) })
					}, myui.Placement{Side: myui.SideBottom, Align: s.Start, Offset: 4})
				})
			})
			renderBranch()
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2), s.NoShrink(true)).Children(func() {
				moreAnchor := iconBtn(icMoreHoriz, p.tr("更多操作", "More actions"), func() {
					g.moreMenuOpen.Update(func(v bool) bool { return !v })
				})
				myui.Popover(moreAnchor, g.moreMenuOpen, func(panel myui.Element) {
					panel.Style(
						s.Width(232), s.Padding(4), s.Radius(9), s.Gap(1),
						s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm), s.Shadow(colMenuShadow),
					).Children(func() {
						gitMenuRow(icRefresh, p.tr("获取", "Fetch"), false, func() {
							g.moreMenuOpen.Set(false)
							runAction(protocol.RepositoryRequest{Action: "fetch"}, func() { p.notifyToast(p.tr("已同步远程状态", "Fetched from remote"), "info") })
						}).Disabled(g.busy.Get)
						gitMenuRow(icArrowDown, p.tr("拉取", "Pull"), false, func() {
							g.moreMenuOpen.Set(false)
							runAction(protocol.RepositoryRequest{Action: "pull"}, func() { p.notifyToast(p.tr("已拉取最新提交", "Pulled latest changes"), "info") })
						}).Disabled(func() bool { st := g.status.Get(); return g.busy.Get() || st == nil || st.Upstream == "" })
						gitMenuRow(icDiscard, p.tr("放弃所有更改", "Discard all changes"), true, func() {
							g.moreMenuOpen.Set(false)
							g.discardTarget.Set("")
							g.discardOpen.Set(true)
						}).Disabled(func() bool {
							st := g.status.Get()
							if g.busy.Get() || g.scope.Get() != "working" || st == nil || st.Conflicts > 0 {
								return true
							}
							for _, c := range st.Changes {
								if c.Status != "U" {
									return false
								}
							}
							return true
						})
					})
				}, myui.Placement{Side: myui.SideBottom, Align: s.End, Offset: 4})
			})
		})
	}

	renderFileListPane := func(wide bool) {
		myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Enter(s.Opacity(0)), myui.Animate(&myui.Transition{Animation: myui.Animation{Duration: 120 * time.Millisecond, Ease: myui.EaseOut}}), s.Radius(12), s.Background(s.LightDark(s.Hex("#fafafa"), s.Hex("#2b2b2f"))), s.BorderWidth(1), s.BorderColor(colHairline)).Children(func() {
			filtered := myui.NewMemoFunc(func() []protocol.Change {
				st := g.status.Get()
				if st == nil {
					return nil
				}
				q := strings.ToLower(strings.TrimSpace(g.filter.Get()))
				var rows []protocol.Change
				for _, c := range st.Changes {
					if strings.Contains(strings.ToLower(c.Path), q) {
						rows = append(rows, c)
					}
				}
				return rows
			}, slices.Equal[[]protocol.Change])
			myui.Dynamic(func() {
				matched := len(filtered.Get())
				filtering := strings.TrimSpace(g.filter.Get()) != ""
				st := g.status.Get()
				if st == nil {
					return
				}
				rows := st.Changes
				working := g.scope.Get() == "working"
				split, wrap := p.diffLayout.Get() == 1, g.wrap.Get()
				dirs := map[string]bool{}
				var paths []string
				add, del, staged, partial, conflicts := 0, 0, 0, false, 0
				for _, c := range rows {
					dirs[path.Dir(c.Path)] = true
					add += c.Added
					del += c.Deleted
					if c.Status == "U" {
						conflicts++
						continue
					}
					paths = append(paths, c.Path)
					if c.Staged {
						staged++
					}
					partial = partial || c.Partial
				}
				myui.Row().Style(s.Width(s.Fill), s.Height(41), s.NoShrink(true), s.Align(s.Center), s.Padding(0, 6, 0, 12), s.Gap(7), s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline)).Children(func() {
					if working && len(paths) > 0 {
						all := staged == len(paths) && !partial
						action, label := "stage", p.tr("全部暂存", "Stage all")
						if all {
							action, label = "unstage", p.tr("全部取消暂存", "Unstage all")
						}
						gitCheckbox(all, !all && staged > 0, label, func() { runAction(protocol.RepositoryRequest{Action: action, Paths: paths}, nil) })
					}
					summary := p.tr(fmt.Sprintf("%d 个文件", len(rows)), gitPlural(len(rows), "file", "files"))
					if len(dirs) > 1 {
						summary = p.tr(
							fmt.Sprintf("%d 个文件夹中的 %d 个文件", len(dirs), len(rows)),
							fmt.Sprintf("%s in %s", gitPlural(len(rows), "file", "files"), gitPlural(len(dirs), "folder", "folders")),
						)
					}
					if filtering {
						summary = p.tr(
							fmt.Sprintf("%d 个文件中有 %d 个匹配", len(rows), matched),
							fmt.Sprintf("%d of %s match", matched, gitPlural(len(rows), "file", "files")),
						)
					}
					if conflicts > 0 {
						summary = p.tr(fmt.Sprintf("%d 个文件有冲突", conflicts), gitPlural(conflicts, "conflict", "conflicts"))
					}
					myui.Text(summary).Style(s.Grow(1), s.MinWidth(0), s.MaxLines(1), s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
					gitStats(add, del)
					iconBtn(icGitSplit, p.str().DiffSplit, func() {
						if split {
							p.setDiffLayout(0)
						} else {
							p.setDiffLayout(1)
						}
					}).Style(s.When(split, s.Background(colRowSelected)))
					iconBtn(icGitWrap, p.tr("自动换行", "Wrap lines"), func() { g.wrap.Set(!wrap) }).Style(s.When(wrap, s.Background(colRowSelected)))
				})
			})
			myui.Row().Style(s.Height(37), s.NoShrink(true), s.Width(s.Fill), s.Align(s.Center), s.Gap(9), s.Padding(0, 12), s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline)).Children(func() {
				glyph(icSearch, 12, colTextSecondary)
				myui.TextInputBase(g.filter).Placeholder(p.tr("筛选文件", "Filter files")).Style(s.Grow(1), s.MinWidth(0), s.Height(30), s.FontSize(12))
				myui.Show(func() bool { return g.filter.Get() != "" }, func() { iconBtn(icClose, p.tr("清除筛选", "Clear filter"), func() { g.filter.Set("") }) })
			})
			myui.ScrollView().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Children(func() {
				myui.DynamicOn(func() bool { return len(filtered.Get()) > 0 }, func(hasRows bool) {
					if !hasRows {
						panelEmptyCenter(icSearch, p.tr("没有匹配的文件", "No matching files"))
						return
					}
					myui.Column().Style(s.Width(s.Fill), s.Padding(2, 6, 10, 6)).Children(func() {
						p.renderChangeGroup(g, filtered, wide, func(c protocol.Change) {
							g.selected.Set(c.Path)
						}, func(c protocol.Change) {
							action := "stage"
							if c.Staged && !c.Partial {
								action = "unstage"
							}
							runAction(protocol.RepositoryRequest{Action: action, Path: c.Path}, nil)
						}, func(c protocol.Change) { g.discardTarget.Set(c.Path); g.discardOpen.Set(true) })
					})
				})
			})
		})
	}
	renderDock := func() {
		myui.Column().Style(
			s.Position(s.Absolute), s.Bottom(0), s.Left(0), s.Right(0),
			s.Padding(10, 12, 12, 12), s.Gap(8),
			s.Background(colCanvasBg),
			s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
		).Children(func() {
			myui.Dynamic(func() {
				if g.pushing.Get() {
					st := g.status.Get()
					if st == nil {
						return
					}
					where := st.Upstream
					if where == "" {
						where = st.Branch
					}
					myui.Row().Style(s.Width(s.Fill), s.Height(40), s.Align(s.Center), s.Gap(8)).Children(func() {
						glyph(icUpload, 14, colTextSecondary)
						n := max(1, st.Ahead)
						myui.Text(p.tr(
							fmt.Sprintf("正在将 %d 个提交推送到 %s", n, where),
							fmt.Sprintf("Pushing %s to %s", gitPlural(n, "commit", "commits"), where),
						)).Style(s.FontSize(12), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
					})
					return
				}
				if msg := g.pushError.Get(); msg != "" {
					myui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
						myui.Text(msg).Style(s.FontSize(12), s.MaxLines(3), s.TextColor(colTextSecondary))
						myui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
							quietActionPill(p.tr("重试", "Retry"), false, push)
							if strings.Contains(strings.ToLower(msg), "rejected") {
								quietActionPill(p.tr("先拉取，再推送", "Pull then push"), true, func() { runActionWith(protocol.RepositoryRequest{Action: "pull"}, func() bool { push(); return true }) })
							}
							iconBtn(icClose, p.tr("关闭", "Close"), func() { g.pushError.Set("") })
						})
					})
					return
				}
				myui.Show(func() bool { return g.scope.Get() == "working" }, func() {
					const commitLineH float32 = 18
					commitExpand := myui.AnimateTo(func() float32 {
						if g.commitMsg.Get() != "" {
							return 1
						}
						return 0
					}, myui.Animation{Duration: 180 * time.Millisecond, Ease: myui.CubicBezier(.165, .84, .44, 1)})
					var ta *myui.TextAreaElement
					myui.Row().Style(
						s.Width(s.Fill), s.Radius(10), s.Padding(8, 10), s.Gap(8), s.Align(s.End),
						s.Background(colSurfaceRaised),
						s.BorderWidth(1), s.BorderColor(colComposerEdge),
						s.Hover(s.BorderColor(colHairlineFirm)),
						s.FocusWithin(s.BorderColor(s.LightDark(s.RGBA(27, 27, 30, 0.28), s.RGBA(237, 237, 239, 0.30)))),
					).OnClick(func() {
						if ta != nil {
							ta.Focus()
						}
					}).Children(func() {
						// Smoothly expand to a fixed 3-line scrollable viewport once text is entered,
						// hiding scrollbars while preserving wheel/trackpad and caret scrolling.
						sv := myui.ScrollView().Scrollbars(false).Style(
							s.Grow(1), s.MinWidth(0),
							s.Height(func() float32 {
								return commitLineH + commitLineH*2*commitExpand.Get()
							}),
						)
						sv.Children(func() {
							ta = myui.TextAreaBase(g.commitMsg).Lines(1, 999).Placeholder(p.tr("改了什么，为什么", "What changed and why"))
							ta.Disabled(g.busy.Get).Label(p.tr("提交信息", "Commit message")).Style(
								s.Width(s.Fill),
								s.MinHeight(func() float32 {
									v := commitExpand.Get()
									if v <= 0 {
										return 0
									}
									return commitLineH + commitLineH*2*v
								}),
								s.Background(s.Transparent), s.BorderWidth(0), s.Padding(0),
								s.FontSize(13), s.LineHeight(commitLineH/13),
							)
							lines := ta.TrackLines()
							var prevStart, prevEnd int
							var revealLoop *myui.FrameLoop
							stopRevealLoop := func() {
								if revealLoop != nil {
									revealLoop.Stop()
									revealLoop = nil
								}
							}
							myui.OnCleanup(stopRevealLoop)
							revealCaret := func() {
								if ta == nil {
									return
								}
								txt := g.commitMsg.Peek()
								if txt == "" {
									prevStart, prevEnd = 0, 0
									sv.ScrollTo(0, 0)
									return
								}
								start, end := ta.TextSelection()
								// TextSelection returns ordered (min, max); infer the moving end so
								// reverse Shift+Up selections still scroll the caret into view.
								caret := end
								if start != prevStart && end == prevEnd {
									caret = start
								}
								prevStart, prevEnd = start, end
								para, col, idx := 0, 0, 0
								for _, r := range txt {
									if idx >= caret {
										break
									}
									if r == '\n' {
										para++
										col = 0
									} else {
										col++
									}
									idx++
								}
								l := lines.Peek()
								if count := l.Count(); count > 0 {
									if para >= count {
										para = count - 1
									}
									rows := l.Rows(para)
									rowIdx := 0
									for i, rowStart := range rows {
										if rowStart <= col {
											rowIdx = i
										} else {
											break
										}
									}
									rowH := commitLineH
									if paraH := l.Top(para+1) - l.Top(para); paraH > 0 && len(rows) > 0 {
										rowH = paraH / float32(len(rows))
									}
									y := l.Origin.Y + l.Top(para) + float32(rowIdx)*rowH
									ta.Reveal(myui.Rect{X: 0, Y: y, W: 1, H: rowH})
								}
							}
							scheduleReveal := func() {
								stopRevealLoop()
								revealLoop = myui.OnFrame(func(myui.Frame) bool {
									revealLoop = nil
									revealCaret()
									return false
								})
							}
							myui.Effect(func() {
								lines.Get()
								if g.commitMsg.Get() == "" {
									prevStart, prevEnd = 0, 0
									sv.ScrollTo(0, 0)
									return
								}
								revealCaret()
							})
							ta.OnKey(func(ev myui.KeyEvent) bool {
								if ev.Key == myui.KeyEnter && (ev.Mods == myui.Cmd || ev.Mods == myui.Ctrl) && !ta.Composing() {
									doCommit(false, false)
									return true
								}
								switch ev.Key {
								case myui.KeyUp, myui.KeyDown, myui.KeyLeft, myui.KeyRight, myui.KeyHome, myui.KeyEnd, myui.KeyPageUp, myui.KeyPageDown:
									scheduleReveal()
								default:
									if ev.Mods == myui.Ctrl && (ev.Key == myui.KeyA || ev.Key == myui.KeyE || ev.Key == myui.KeyP || ev.Key == myui.KeyN) {
										scheduleReveal()
									}
								}
								return false
							})
						})
						myui.Show(func() bool { return g.commitMsg.Get() != "" }, func() {
							myui.Text(func() string {
								line, _, _ := strings.Cut(g.commitMsg.Get(), "\n")
								return fmt.Sprintf("%d/50", utf8.RuneCountInString(line))
							}).Style(s.FontSize(10.5), s.NoShrink(true), s.Padding(0, 0, 1, 0), s.Dynamic(func() s.Attr {
								line, _, _ := strings.Cut(g.commitMsg.Get(), "\n")
								n := utf8.RuneCountInString(line)
								if n > 72 {
									return s.TextColor(s.Palette.Danger)
								}
								if n > 50 {
									return s.TextColor(s.Palette.Warning)
								}
								return s.TextColor(colTextTertiary)
							}))
						})
					})
				})

				// Keep push and commit actions adjacent to the author in working scope;
				// branch and turn scopes omit author identity and only show push actions when needed.
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Width(s.Fill),
					s.Dynamic(func() s.Attr {
						if g.scope.Get() == "working" {
							return s.Justify(s.SpaceBetween)
						}
						return s.Justify(s.End)
					}),
				).Children(func() {
					myui.Show(func() bool { return g.scope.Get() == "working" }, func() {
						authorName := func() string {
							if st := g.status.Get(); st != nil && strings.TrimSpace(st.Author) != "" {
								return strings.TrimSpace(st.Author)
							}
							return p.tr("你", "You")
						}
						authorInitial := func() string {
							r, _ := utf8.DecodeRuneInString(authorName())
							if r == utf8.RuneError || r == 0 {
								return p.tr("你", "Y")
							}
							return string(unicode.ToUpper(r))
						}
						myui.Row().Style(s.Align(s.Center), s.Gap(7), s.MinWidth(0), s.Grow(1)).Children(func() {
							myui.Row().Style(
								s.Width(20), s.Height(20), s.Radius(10), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
								s.Background(s.LightDark(s.Hex("#e6e6ea"), s.Hex("#3d3d43"))),
								s.BorderWidth(1), s.BorderColor(colHairline),
							).Children(func() {
								myui.Text(authorInitial).Style(s.FontSize(10.5), s.FontWeight(s.Semibold), s.TextColor(colTextSecondary), s.NoWrap(true))
							})
							myui.Text(authorName).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.MinWidth(0), s.Grow(1), s.MaxLines(1))
						})
					})

					myui.Dynamic(func() {
						st := g.status.Get()
						if st == nil || (st.Ahead == 0 && !st.CanPublish) {
							return
						}
						lbl := p.tr("发布分支", "Publish branch")
						if st.Ahead > 0 {
							lbl = fmt.Sprintf("%s %d", p.tr("推送", "Push"), st.Ahead)
						}
						quietActionPill(lbl, false, push)
					})

					myui.Show(func() bool { return g.scope.Get() == "working" }, func() {
						commitLabel := func() string {
							n := stagedFiles(g.status.Get())
							if n == 0 {
								return p.tr("提交", "Commit")
							}
							return fmt.Sprintf(p.tr("提交 %d 个文件", "Commit %d"), n)
						}
						canCommit := func() bool {
							return !g.busy.Get() && stagedFiles(g.status.Get()) > 0 && strings.TrimSpace(g.commitMsg.Get()) != ""
						}
						commitDisabled := func() bool { return !canCommit() }

						myui.Row().Style(
							s.Height(28), s.Radius(8), s.Align(s.Center), s.Overflow(s.Clip),
							s.Background(colPrimaryBg), s.NoShrink(true),
							s.Opacity(func() float32 {
								if commitDisabled() {
									return 0.38
								}
								return 1
							}),
						).Children(func() {
							myui.Row().Style(
								s.Height(s.Fill), s.Padding(0, 11), s.Align(s.Center),
								s.Hover(s.Background(colPrimaryHover)), s.Pressed(s.Opacity(0.82)),
								s.Disabled(s.Cursor(s.CursorDefault)),
								s.Cursor(s.CursorPointer), s.NoShrink(true),
							).Disabled(commitDisabled).Focusable().Role(myui.RoleButton).Label(commitLabel).OnClick(func() {
								doCommit(false, false)
							}).Children(func() {
								myui.Text(commitLabel).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colPrimaryInk), s.NoWrap(true))
							})

							myui.Box().Style(
								s.Width(1), s.Height(12), s.NoShrink(true),
								s.Background(colPrimaryInk.Alpha(0.24)),
							)

							menuTrigger := myui.Row().Style(
								s.Height(s.Fill), s.Width(24), s.Align(s.Center), s.Justify(s.Center),
								s.Hover(s.Background(colPrimaryHover)), s.Pressed(s.Opacity(0.82)),
								s.Disabled(s.Cursor(s.CursorDefault)),
								s.Cursor(s.CursorPointer), s.NoShrink(true),
							).Disabled(commitDisabled).Focusable().Role(myui.RoleButton).Label(p.tr("提交选项", "Commit options")).OnClick(func() {
								g.commitMenuOpen.Update(func(v bool) bool { return !v })
							})
							menuTrigger.Children(func() {
								glyph(icChevDown, 12, colPrimaryInk)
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
									gitMenuRow(icPencil, p.tr("修改上一次提交", "Amend last commit"), false, func() {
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

	dockVisible := func() bool {
		st := g.status.Get()
		if st == nil {
			return false
		}
		if g.scope.Get() == "working" {
			return true
		}
		return g.pushing.Get() || g.pushError.Get() != "" || st.Ahead > 0 || st.CanPublish
	}

	// Keep top toolbar and bottom dock mounted across layout-width and status changes
	// so popovers, filter focus, scroll position, and commit input focus are never reset.
	myui.Column().Style(s.Width(s.Fill), s.MinHeight(0), s.Grow(1)).Children(func() {
		renderTopToolbar()
		// Dock overlays from the bottom while the body reserves only the fixed
		// resting dock height, so multi-line commit input expansion grows upward
		// without shifting or shrinking the file list, diff, or empty state above.
		myui.Box().Style(s.Width(s.Fill), s.MinHeight(0), s.Grow(1)).Children(func() {
			myui.Column().Style(
				s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0),
				s.Dynamic(func() s.Attr {
					bottom := float32(12)
					if dockVisible() {
						if g.scope.Get() == "working" || g.pushError.Get() != "" {
							bottom = 108
						} else {
							bottom = 64
						}
					}
					return s.Padding(0, 9, bottom, 9)
				}),
			).Children(func() {
				myui.DynamicOn(func() bool {
					st := g.status.Get()
					return st != nil && len(st.Changes) > 0
				}, func(hasChanges bool) {
					if !hasChanges {
						myui.Dynamic(func() {
							st := g.status.Get()
							loading := st == nil && g.busy.Get()
							scope := g.scope.Get()
							myui.Column().Style(s.Width(s.Fill), s.MinHeight(0), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(7), s.Padding(20)).Children(func() {
								if st == nil {
									if loading {
										myui.Text(p.tr("正在读取更改…", "Loading changes…")).Style(s.FontSize(12), s.TextColor(colTextSecondary))
									} else {
										myui.Text(p.tr("无法读取仓库", "Cannot read repository"))
										quietActionPill(p.tr("重试", "Retry"), false, loadStatus)
									}
									return
								}
								icon := icPanelHistory
								title := p.tr("没有要提交的内容", "Nothing to commit")
								body := fmt.Sprintf(p.tr("%s 上的一切都已提交。", "Everything on %s is committed."), st.Branch)
								if st.Ahead > 0 {
									body += p.tr(
										fmt.Sprintf("还有 %d 个提交尚未推送。", st.Ahead),
										fmt.Sprintf(" %s to push.", gitPlural(st.Ahead, "commit", "commits")),
									)
								}
								if scope == "branch" {
									icon = icGitBranch
									title = p.tr("这个分支没有更改", "No branch changes")
									body = fmt.Sprintf(p.tr("它没有 %s 之外的内容。", "No changes beyond %s."), st.BaseBranch)
									if st.BaseBranch == "" {
										title = p.tr("选择一个分支", "Choose a branch")
										body = ""
									}
								}
								if scope == "turn" {
									icon = icChat
									title = p.tr("这一轮没有更改", "No changes this turn")
									body = p.tr("对话的上一轮没有改动任何文件。", "The last turn did not change any files.")
									if st.TurnMissing {
										title = p.tr("还没有看到一轮", "No turn recorded yet")
										body = p.tr("这个对话开始下一轮后，这里会显示自那时以来的更改。", "Changes will appear here after the next turn starts.")
									}
								}
								glyph(icon, 28, colTextTertiary)
								myui.Text(title).Style(s.FontSize(14), s.FontWeight(s.Semibold))
								myui.Text(body).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.TextAlign(s.Center))
							})
						})
						return
					}
					myui.DynamicOn(p.isWide, func(wide bool) {
						if wide {
							myui.Row().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Gap(16)).Children(func() {
								myui.Column().Style(s.Width(360), s.NoShrink(true), s.Height(s.Fill)).Children(func() { renderFileListPane(true) })
								myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Radius(12), s.Overflow(s.Clip), s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairline)).Children(func() {
									myui.Row().Style(s.Width(s.Fill), s.Height(41), s.Padding(0, 12), s.Align(s.Center), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline)).Children(func() {
										myui.Text(func() string { return g.selected.Get() }).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
									})
									myui.DynamicOn(g.selected.Get, func(file string) {
										if file != "" {
											p.gitPatch(g, file, false)
										}
									})
								})
							})
						} else {
							renderFileListPane(false)
						}
					})
				})
			})
			myui.Show(dockVisible, func() { renderDock() })
		})
	})
}

func gitPlural(n int, singular, plural string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", singular)
	}
	return fmt.Sprintf("%d %s", n, plural)
}

var (
	icGitSplit = parseIcon(`<rect x="2" y="3" width="20" height="18" rx="4"/><path d="M12 3v18"/>`)
	icGitWrap  = parseIcon(`<path d="M3 5h18M3 10h14a4 4 0 0 1 0 8h-6m3-3-3 3 3 3M3 15h4M3 20h3"/>`)
)

func gitStats(add, del int) {
	if add > 0 {
		myui.Text(fmt.Sprintf("+%d", add)).Style(s.FontSize(11), s.TextColor(s.Palette.Success), s.NoShrink(true))
	}
	if del > 0 {
		myui.Text(fmt.Sprintf("−%d", del)).Style(s.FontSize(11), s.TextColor(s.Palette.Danger), s.NoShrink(true))
	}
}
func (p *workspacePanel) renderChangeGroup(g *panelGitState, filtered *myui.Memo[[]protocol.Change], wide bool, onSelect, onToggleStage, onDiscard func(protocol.Change)) {
	// Key directory groups and file rows by path so status updates (staging, 60s poll,
	// stats changes) keep expanded inline diffs and in-progress line comments mounted.
	dirOrder := myui.NewMemoFunc(func() []string {
		seen := map[string]bool{}
		var order []string
		for _, f := range filtered.Get() {
			dir := path.Dir(f.Path)
			if !seen[dir] {
				seen[dir] = true
				order = append(order, dir)
			}
		}
		return order
	}, slices.Equal[[]string])

	myui.For(dirOrder.Get, func(dir string) string { return dir }, func(dir string) {
		expanded := g.dirExpandedSignal(dir)
		dirPaths := myui.NewMemoFunc(func() []string {
			var list []string
			for _, f := range filtered.Get() {
				if path.Dir(f.Path) == dir {
					list = append(list, f.Path)
				}
			}
			return list
		}, slices.Equal[[]string])
		if dir != "." {
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
				s.Height(32), s.Width(s.Fill), s.NoShrink(true), s.Padding(0, 6), s.Radius(6),
				s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer),
			).Role(myui.RoleButton).Label(dir).OnClick(func() {
				expanded.Set(!expanded.Peek())
			}).Children(func() {
				foldChevron(expanded.Get, 12, colTextSecondary)
				myui.Text(dir).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
				myui.Text(func() string { return fmt.Sprintf("%d", len(dirPaths.Get())) }).Style(s.FontSize(11), s.TextColor(colTextTertiary), s.NoShrink(true))
			})
		}

		myui.Show(expanded.Get, func() {
			myui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
				myui.For(dirPaths.Get, func(filePath string) string { return filePath }, func(filePath string) {
					fileChange := myui.NewMemo(func() protocol.Change {
						for _, f := range filtered.Get() {
							if f.Path == filePath {
								return f
							}
						}
						return protocol.Change{Path: filePath}
					})
					rowExpanded := g.expanded[filePath]
					if rowExpanded == nil {
						rowExpanded = myui.NewSignal(false)
						g.expanded[filePath] = rowExpanded
					}
					open := myui.NewMemo(func() bool {
						if wide {
							return g.selected.Get() == filePath
						}
						return rowExpanded.Get()
					})
					hovered := myui.NewSignal(false)
					cardExpanded := func() bool { return !wide && open.Get() }
					// Keep constant 1px border width and row geometry across collapsed/expanded
					// states so the filename and chevron never shift by even 1px on toggle.
					myui.Column().Style(
						s.Width(s.Fill), s.Radius(9), s.BorderWidth(1), s.Overflow(s.Clip),
						s.Dynamic(func() s.Attr {
							if cardExpanded() {
								return s.Of(s.Background(colSurfaceRaised), s.BorderColor(colHairline))
							}
							return s.Of(s.Background(s.Transparent), s.BorderColor(s.Transparent))
						}),
						chatMotion,
					).Children(func() {
						row := myui.Row().Style(
							s.Height(32), s.Width(s.Fill), s.Padding(0, 8), s.Align(s.Center), s.Gap(6),
							s.Hover(s.Background(colRowHover)),
							s.Dynamic(func() s.Attr {
								if cardExpanded() {
									return s.Background(colSurfaceSubtle)
								}
								return s.When(open.Get(), s.Background(colRowSelected))
							}),
							chatMotion,
						)
						row.OnHover(func(in bool) { hovered.Set(in) })
						row.Children(func() {
							myui.Dynamic(func() {
								if g.scope.Get() != "working" {
									return
								}
								f := fileChange.Get()
								if f.Status == "U" {
									myui.Box().Style(s.Width(15))
									return
								}
								label := p.tr("暂存", "Stage")
								if f.Staged && !f.Partial {
									label = p.tr("取消暂存", "Unstage")
								}
								gitCheckbox(f.Staged && !f.Partial, f.Partial, label+" "+f.Path, func() { onToggleStage(fileChange.Peek()) })
							})
							myui.Row().Style(s.Align(s.Center), s.Gap(6), s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Label(filePath).OnClick(func() {
								if wide {
									onSelect(fileChange.Peek())
								} else {
									rowExpanded.Set(!rowExpanded.Peek())
								}
							}).Children(func() {
								myui.Dynamic(func() {
									f := fileChange.Get()
									status := f.Status
									if status == "?" {
										status = "A"
									}
									myui.Text(status).Style(s.Font("monospace"), s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(changeStatusColor(status)), s.Width(13), s.NoShrink(true))
								})
								myui.Text(path.Base(filePath)).Style(s.FontSize(12.5), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
								myui.Dynamic(func() {
									f := fileChange.Get()
									gitStats(f.Added, f.Deleted)
								})
							})
							// Keep single-file discard as a focusable sibling button (never nested inside
							// the row button) and expose it on hover or when expanded/selected on touch/wide.
							myui.Show(func() bool {
								if g.scope.Get() != "working" || fileChange.Get().Status == "U" {
									return false
								}
								return hovered.Get() || (open.Get() && (cardExpanded() || p.ctx.Preferences().NoHover))
							}, func() {
								myui.Row().Style(
									s.Height(20), s.Width(20), s.Align(s.Center), s.Justify(s.Center),
									s.Radius(4), s.Hover(s.Background(colBarPressed)), s.Cursor(s.CursorPointer), s.NoShrink(true),
								).Focusable().Role(myui.RoleButton).Label(p.tr("放弃更改", "Discard changes") + " " + filePath).OnClick(func() {
									onDiscard(fileChange.Peek())
								}).Children(func() {
									glyph(icDiscard, 13, colBarInk)
								})
							})
							if !wide {
								glyph(icChevDown, 12, colTextSecondary).Style(s.When(open.Get, s.Rotate(180)), chatMotion)
							}
						})
						row.ContextMenu(func(m *myui.Menu) {
							if g.scope.Peek() != "working" {
								return
							}
							f := fileChange.Peek()
							if f.Status == "U" {
								return
							}
							label := p.tr("暂存", "Stage")
							if f.Staged {
								label = p.tr("取消暂存", "Unstage")
							}
							m.Item(label).OnClick(func() { target := fileChange.Peek(); target.Partial = false; onToggleStage(target) })
							m.Separator()
							m.Item(p.tr("放弃更改", "Discard changes")).Danger().OnClick(func() { onDiscard(fileChange.Peek()) })
						})
						if !wide {
							myui.Show(open.Get, func() {
								myui.Column().Style(
									s.Width(s.Fill), s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
									s.Enter(s.Opacity(0), s.Collapse(true)), s.Exit(s.Opacity(0), s.Collapse(true)), chatMotion,
								).Children(func() {
									p.gitPatch(g, filePath, true)
								})
							})
						}
					})
				})
			})
		})
	})
}

func gitMenuRow(ic *myui.SVG, label string, danger bool, onClick func()) myui.Element {
	col := s.Palette.Text
	iconCol := colBarInk
	if danger {
		col = s.Palette.Danger
		iconCol = s.Palette.Danger
	}
	row := myui.Row().Style(s.Disabled(s.Opacity(0.35), s.Cursor(s.CursorDefault)),
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8),
		s.Height(30), s.Padding(0, 8), s.Radius(6),
		s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer), s.Width(s.Fill),
	).Focusable().Role(myui.RoleButton).Label(label).OnClick(onClick)
	row.Children(func() {
		glyph(ic, 13, iconCol)
		myui.Text(label).Style(s.FontSize(12), s.TextColor(col), s.MaxLines(1), s.Grow(1))
	})
	return row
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
		cancelInit := p.ctx.After(0, func() {
			if p.mounted {
				loadHistory()
			}
		})
		myui.OnCleanup(cancelInit)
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
							glyph(icRefresh, 14, colTextTertiary)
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
