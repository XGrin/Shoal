package ui

import (
	"context"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

// Check on each mount so repositories initialized outside Shoal appear on reopen.
func (p *workspacePanel) gitTab(tab *panelTab) {
	if p.workspace == "" {
		panelEmptyCenter(icGitBranch, stringsFor(p.panelTarget.lang).NoProject)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	myui.OnCleanup(cancel)
	result := myui.NewSignal[*protocol.RepositoryResult](nil)
	run := func(action string) {
		result.Set(nil)
		go func() {
			reqCtx, stop := context.WithTimeout(ctx, 15*time.Second)
			defer stop()
			r, err := p.client.(repositoryClient).Repository(reqCtx, p.host, protocol.RepositoryRequest{WorkspaceID: p.workspace, Checkout: p.dir, Action: action})
			p.postUI(func() {
				if ctx.Err() != nil {
					return
				}
				if err != nil {
					r = protocol.RepositoryResult{}
					msg := p.tr("无法检测 Git 仓库", "Could not check Git repository")
					if action == "init" {
						r.GitState = protocol.GitUninitialized
						msg = p.tr("无法初始化 Git 仓库", "Could not initialize Git repository")
					}
					p.notifyToast(msg, "error")
				}
				result.Set(&r)
			})
		}()
	}
	myui.OnCleanup(p.ctx.After(0, func() { run("probe") }))
	myui.Dynamic(func() {
		r := result.Get()
		if r != nil && r.GitState == protocol.GitReady {
			if tab.kind == tabChanges {
				p.gitWorkspaceView(nil, nil)
			} else {
				p.gitHistoryView(tab)
			}
			return
		}
		myui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(16, 20, 72, 20), s.Gap(12)).Children(func() {
			if r == nil {
				show := myui.NewSignal(false)
				myui.OnCleanup(p.ctx.After(160*time.Millisecond, func() { show.Set(true) }))
				myui.Show(show.Get, func() {
					myui.Spinner().Label(p.tr("正在检测 Git 仓库…", "Checking Git repository…")).Style(s.Width(20), s.Height(20))
				})
				return
			}
			label := p.tr("无法检测 Git 仓库", "Could not check Git repository")
			action := p.tr("重新检测", "Check again")
			click := func() { run("probe") }
			switch r.GitState {
			case protocol.GitUninitialized:
				label = p.tr("当前项目未使用 Git", "This project isn’t using Git")
				action = p.tr("初始化 Git 仓库", "Initialize Git repository")
				click = func() { run("init") }
			case protocol.GitSubdirectory:
				label = p.tr("当前目录位于 Git 仓库中", "This folder is inside a Git repository")
				action = p.tr("打开仓库根目录", "Open repository root")
				click = func() { p.addWorkspacePath(p.host, r.GitRoot, true, false) }
			case protocol.GitUnavailable:
				label = p.tr("未检测到 Git", "Git not found")
			}
			glyph(icGitBranch, 32, colTextTertiary)
			myui.Text(label).Style(s.FontSize(13), s.TextColor(colTextSecondary), s.TextAlign(s.Center))
			quietActionPill(action, false, click)
		})
	})
}
