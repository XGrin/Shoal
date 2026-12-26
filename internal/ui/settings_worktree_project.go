package ui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

var (
	wtProjSectionTitle        = [2]string{"按项目配置", "Per-project settings"}
	wtProjEmptyTitle          = [2]string{"此设备暂无项目", "No projects on this device"}
	wtProjEmptyBody           = [2]string{"添加项目后，可在此配置工作树默认位置、要复制的文件与初始化命令。", "Add a project to configure default worktree mode, copied files, and setup commands."}
	wtProjDefaultWsTitle      = [2]string{"新建会话默认工作区", "Default workspace for new sessions"}
	wtProjDefaultWsSub        = [2]string{"覆盖全局默认，决定此项目新建会话时的起始位置。", "Overrides the global default for where new sessions start in this project."}
	wtProjModeGlobal          = [2]string{"跟随全局", "Follow global"}
	wtProjModeLocal           = [2]string{"本地目录", "Local folder"}
	wtProjModeWorktree        = [2]string{"新工作树", "New worktree"}
	wtProjBranchTmplTitle     = [2]string{"分支名模板", "Branch name template"}
	wtProjBranchTmplSub       = [2]string{"留空使用默认 shoal/<id>，支持 {slug}、{type}、{issue} 变量。", "Leave blank for shoal/<id>. Supports {slug}, {type}, and {issue}."}
	wtProjBranchTmplHint      = [2]string{"示例：%s", "Example: %s"}
	wtProjCopyFilesTitle      = [2]string{"要复制的文件", "Files to copy"}
	wtProjCopyFilesSub        = [2]string{"建好工作树后从项目根目录复制的忽略文件（每行一项，与仓库内 .worktreeinclude 合并生效）。", "Ignored files copied from the project root into each new worktree (one per line, merged with .worktreeinclude)."}
	wtProjCopyFilesPlace      = [2]string{".env.local\n.env.test\nconfig/local.json", ".env.local\n.env.test\nconfig/local.json"}
	wtProjIncludeBadgeFmt     = [2]string{"已检测到 .worktreeinclude · %d 项", ".worktreeinclude detected · %d"}
	wtProjIncludeEmpty        = [2]string{"已检测到 .worktreeinclude", ".worktreeinclude detected"}
	wtProjSetupCmdsTitle      = [2]string{"初始化命令", "Initialization commands"}
	wtProjSetupCmdsSub        = [2]string{"每次新建工作树并复制文件后在该目录自动执行的命令（留空不执行）。", "Commands run automatically in each new worktree after copying files (leave blank to skip)."}
	wtProjSetupCmdsPlace      = [2]string{"npm ci\nnpx prisma generate", "npm ci\nnpx prisma generate"}
	wtProjRunsOnEngine        = [2]string{"在 Engine 主机运行", "Runs on Engine host"}
	wtProjWaitTitle           = [2]string{"第一条消息等待工作树准备好", "Wait for worktree setup before first message"}
	wtProjWaitSub             = [2]string{"新建工作树会话的首条消息等复制文件和初始化命令完成后再发给 Agent。", "Hold the first message until file copying and initialization commands finish."}
	wtProjDirtyFooter         = [2]string{"已修改 · 仅作用于此项目", "Modified · applies to this project only"}
	wtProjCleanFooter         = [2]string{"仅作用于此项目", "Applies to this project only"}
	wtProjOfflineFooter       = [2]string{"设备离线，连接后可修改此项目配置", "Device offline · reconnect to edit"}
	wtProjResetBtn            = [2]string{"重置", "Reset"}
	wtProjSaveBtn             = [2]string{"保存", "Save"}
	wtProjSavingBtn           = [2]string{"保存中…", "Saving…"}
	wtProjSavedToast          = [2]string{"已保存工作树项目配置", "Saved project worktree settings"}
	wtProjSaveFailed          = [2]string{"无法保存工作树项目配置", "Couldn't save project worktree settings"}
	wtProjLoadFailed          = [2]string{"无法加载工作树项目配置", "Couldn't load project worktree settings"}
	wtProjLoading             = [2]string{"正在加载项目工作树配置…", "Loading project worktree settings…"}
	wtProjDiscardTitle        = [2]string{"放弃未保存的更改？", "Discard unsaved changes?"}
	wtProjDiscardBody         = [2]string{"当前项目的配置有未保存的修改。切换后这些修改将会丢失。", "You have unsaved changes for the current project. Switching now will discard them."}
	wtProjDiscardConfirm      = [2]string{"放弃并切换", "Discard & switch"}
	wtProjDiscardLeaveBody    = [2]string{"当前项目的配置有未保存的修改。离开后这些修改将会丢失。", "You have unsaved changes for the current project. Leaving now will discard them."}
	wtProjDiscardLeaveConfirm = [2]string{"放弃并离开", "Discard & leave"}
	wtProjMenuOpenSettings    = [2]string{"工作树配置…", "Worktree settings…"}
	wtProjSelectLabel         = [2]string{"选择项目", "Select project"}
)

type worktreeProjectDiscardKind uint8

const (
	worktreeProjectDiscardNone worktreeProjectDiscardKind = iota
	worktreeProjectDiscardSwitch
	worktreeProjectDiscardLeave
)

type worktreeProjectPendingSwitch struct {
	seq         uint64
	kind        worktreeProjectDiscardKind
	hostID      string
	workspaceID string
}

type worktreeProjectGuard struct {
	gen           int
	seq           uint64
	bypass        bool
	isDirtyPeek   func() bool
	pendingAction func()
	pendingSwitch *myui.Signal[worktreeProjectPendingSwitch]
}

func newWorktreeProjectGuard() *worktreeProjectGuard {
	return &worktreeProjectGuard{
		pendingSwitch: myui.NewSignal(worktreeProjectPendingSwitch{}),
	}
}

func (g *worktreeProjectGuard) isDirty() bool {
	return g != nil && g.isDirtyPeek != nil && g.isDirtyPeek()
}

func (g *worktreeProjectGuard) requestProjectSwitch(a *App, workspaceID, currentID string) {
	if workspaceID == currentID {
		return
	}
	if g.isDirty() {
		g.pendingAction = nil
		g.seq++
		g.pendingSwitch.Set(worktreeProjectPendingSwitch{
			seq:         g.seq,
			kind:        worktreeProjectDiscardSwitch,
			workspaceID: workspaceID,
		})
		return
	}
	a.settingsWorktreeProjectID.Set(workspaceID)
}

func (g *worktreeProjectGuard) requestHostSwitch(a *App, hostID string) {
	if hostID == a.settingsTargetHostPeek().ID {
		return
	}
	if g.isDirty() {
		g.pendingAction = nil
		g.seq++
		g.pendingSwitch.Set(worktreeProjectPendingSwitch{
			seq:    g.seq,
			kind:   worktreeProjectDiscardSwitch,
			hostID: hostID,
		})
		return
	}
	a.settingsHost.Set(hostID)
}

// guardLeave returns true when the caller may leave immediately. When there are
// unsaved changes, it stores proceed, opens the confirmation dialog, and returns false.
func (g *worktreeProjectGuard) guardLeave(proceed func()) bool {
	if g == nil || g.bypass || !g.isDirty() {
		return true
	}
	g.pendingAction = proceed
	g.seq++
	g.pendingSwitch.Set(worktreeProjectPendingSwitch{
		seq:  g.seq,
		kind: worktreeProjectDiscardLeave,
	})
	return false
}

func (g *worktreeProjectGuard) cancelDiscard() {
	if g == nil {
		return
	}
	g.pendingAction = nil
	g.pendingSwitch.Set(worktreeProjectPendingSwitch{})
}

func (g *worktreeProjectGuard) confirmDiscard(a *App) {
	if g == nil {
		return
	}
	p := g.pendingSwitch.Peek()
	action := g.pendingAction
	g.pendingAction = nil
	g.pendingSwitch.Set(worktreeProjectPendingSwitch{})
	if p.hostID != "" {
		a.settingsHost.Set(p.hostID)
		return
	}
	if p.workspaceID != "" {
		a.settingsWorktreeProjectID.Set(p.workspaceID)
		return
	}
	if action != nil {
		g.bypass = true
		defer func() { g.bypass = false }()
		action()
	}
}

func (a *App) worktreeProjectDiscardDialog() {
	guard := a.shellApp().worktreeProjectGuard
	if guard == nil {
		return
	}
	myui.DialogFor(guard.pendingSwitch, func(p worktreeProjectPendingSwitch, panel myui.Element) {
		lang := a.lang.Peek()
		cp := a.strPeek()
		body := wtProjDiscardBody[lang]
		confirm := wtProjDiscardConfirm[lang]
		if p.kind == worktreeProjectDiscardLeave {
			body = wtProjDiscardLeaveBody[lang]
			confirm = wtProjDiscardLeaveConfirm[lang]
		}
		panel.Style(dialogSurface(380)).Children(func() {
			myui.Text(wtProjDiscardTitle[lang]).Style(s.FontSize(15), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
			myui.Text(body).Style(s.FontSize(13), s.TextColor(colTextSecondary))
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.End),
				s.Width(s.Fill), s.Padding(4, 0, 0, 0), s.Gap(8),
			).Children(func() {
				sizedActionBtn(cp.Cancel, 30, false, func() {
					guard.cancelDiscard()
				})
				destructiveButton(confirm, func() {
					guard.confirmDiscard(a)
				})
			})
		})
	})
}

type worktreeProjectKey struct {
	hostID      string
	workspaceID string
	connected   bool
}

func joinWorktreeLines(lines []string) string {
	return strings.Join(lines, "\n")
}

func splitWorktreeLines(text string) []string {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	return strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
}

func (a *App) sortedWorkspacesForHost(hostID string) []client.Workspace {
	wss := slices.Clone(a.workspacesByH.Get()[hostID])
	slices.SortFunc(wss, func(x, y client.Workspace) int {
		lx, ly := strings.ToLower(x.Name), strings.ToLower(y.Name)
		if lx != ly {
			return strings.Compare(lx, ly)
		}
		return strings.Compare(x.ID, y.ID)
	})
	return wss
}

func (a *App) resolveWorktreeProjectSelection(h client.Host, wss []client.Workspace) client.Workspace {
	selectedID := a.settingsWorktreeProjectID.Get()
	for _, ws := range wss {
		if ws.ID == selectedID {
			return ws
		}
	}
	if curWS := myui.Untrack(a.currentWorkspace); curWS.ID != "" && curWS.HostID == h.ID {
		for _, ws := range wss {
			if ws.ID == curWS.ID {
				return ws
			}
		}
	}
	if len(wss) > 0 {
		return wss[0]
	}
	return client.Workspace{}
}

func (a *App) settingsWorktreeProjectSection(guard *worktreeProjectGuard) {
	mgr, hasMgr := a.client.(client.WorktreeSetupManager)
	if !hasMgr {
		return
	}

	pickerOpen := myui.NewSignal(false)

	myui.Column().Style(s.Gap(10), s.Width(s.Fill)).Children(func() {
		// Section header + project selector pill (rebuilds independently of the form card).
		myui.Dynamic(func() {
			lang := a.lang.Get()
			h := a.settingsTargetHost()
			wss := a.sortedWorkspacesForHost(h.ID)
			selected := a.resolveWorktreeProjectSelection(h, wss)

			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
				s.Gap(10), s.Padding(0, 2), s.Wrap(true),
			).Children(func() {
				myui.Text(wtProjSectionTitle[lang]).Style(
					s.FontSize(13.5), s.FontWeight(s.Semibold),
				)
				if len(wss) > 0 {
					a.settingsWorktreeProjectPicker(wss, selected, pickerOpen, guard, lang)
				}
			})
		})

		// Card body keyed strictly by (hostID, workspaceID, connected) so workspace
		// metadata broadcasts (including saving this card) never unmount the form or drop focus.
		myui.DynamicOn(func() worktreeProjectKey {
			h := a.settingsTargetHost()
			wss := a.sortedWorkspacesForHost(h.ID)
			selected := a.resolveWorktreeProjectSelection(h, wss)
			return worktreeProjectKey{
				hostID:      h.ID,
				workspaceID: selected.ID,
				connected:   h.ConnState == client.ConnConnected,
			}
		}, func(pk worktreeProjectKey) {
			if pk.workspaceID == "" {
				guard.gen++
				guard.isDirtyPeek = nil
				myui.Dynamic(func() {
					lang := a.lang.Get()
					cp := a.str()
					a.projectsEmptyCard(icWorktree, wtProjEmptyTitle[lang], wtProjEmptyBody[lang], cp.AddProject, func() {
						a.openProjectPicker(pk.hostID, false, false)
					})
				})
				return
			}
			a.settingsWorktreeProjectCard(mgr, pk, guard)
		})
	})
}

func (a *App) settingsWorktreeProjectPicker(wss []client.Workspace, selected client.Workspace, open *myui.Signal[bool], guard *worktreeProjectGuard, lang Lang) {
	if len(wss) == 1 {
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7),
			s.Height(28), s.Padding(0, 10), s.Radius(rheaRadiusControl),
			s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
			s.NoShrink(true),
		).Children(func() {
			projectTile(selected, 18)
			myui.Text(selected.Name).Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.NoWrap(true))
		})
		return
	}

	pill := menuTriggerRow().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7),
		s.Height(28), s.Padding(0, 10), s.Radius(rheaRadiusControl),
		s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
		s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
		s.Cursor(s.CursorPointer), s.NoShrink(true),
	).Focusable().Role(myui.RoleButton).Label(wtProjSelectLabel[lang] + " · " + selected.Name).OnClick(func() {
		open.Set(!open.Peek())
	})
	pill.Children(func() {
		projectTile(selected, 18)
		myui.Text(selected.Name).Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.NoWrap(true))
		glyph(icChevDown, 12, colTextTertiary)
	})

	adaptivePicker(pill, open, wtProjSelectLabel[lang], sheetActions, func(panel myui.Element) {
		panel.Style(pickerSurface(), s.MinWidth(220))
		for _, ws := range wss {
			ws := ws
			popOptionRow(ws.Name, ws.RootPath, ws.ID == selected.ID, func() {
				open.Set(false)
				guard.requestProjectSwitch(a, ws.ID, selected.ID)
			})
		}
	}, myui.Placement{Side: myui.SideBottom, Align: s.End, Offset: 4})
}

func (a *App) settingsWorktreeProjectCard(mgr client.WorktreeSetupManager, key worktreeProjectKey, guard *worktreeProjectGuard) {
	ctx := myui.Current()
	defaults := protocol.DefaultWorkspaceWorktreeSettings()
	savedCfg := myui.NewSignalFunc(defaults, nil)
	loaded := myui.NewSignal(false)
	loadFailed := myui.NewSignal(false)
	loadErr := myui.NewSignal("")
	saving := myui.NewSignal(false)
	includePresent := myui.NewSignal(false)
	includeCount := myui.NewSignal(0)

	defaultWs := myui.NewSignal(defaults.DefaultWorkspace)
	branchTmpl := myui.NewSignal(defaults.BranchTemplate)
	copyFilesText := myui.NewSignal("")
	setupCmdsText := myui.NewSignal("")
	waitForSetup := myui.NewSignal(defaults.WaitForSetup)

	mounted := true
	loadSeq := 0
	var cancelLoad func()
	myui.OnCleanup(func() {
		mounted = false
		if cancelLoad != nil {
			cancelLoad()
			cancelLoad = nil
		}
	})

	applyDraft := func(cfg protocol.WorkspaceWorktreeSettings) {
		cfg = cfg.Normalize()
		savedCfg.Set(cfg.Clone())
		defaultWs.Set(cfg.DefaultWorkspace)
		branchTmpl.Set(cfg.BranchTemplate)
		copyFilesText.Set(joinWorktreeLines(cfg.CopyFiles))
		setupCmdsText.Set(joinWorktreeLines(cfg.SetupCommands))
		waitForSetup.Set(cfg.WaitForSetup)
	}

	currentDraft := func() protocol.WorkspaceWorktreeSettings {
		return protocol.WorkspaceWorktreeSettings{
			DefaultWorkspace: defaultWs.Get(),
			BranchTemplate:   branchTmpl.Get(),
			CopyFiles:        splitWorktreeLines(copyFilesText.Get()),
			SetupCommands:    splitWorktreeLines(setupCmdsText.Get()),
			WaitForSetup:     waitForSetup.Get(),
		}.Normalize()
	}

	currentDraftPeek := func() protocol.WorkspaceWorktreeSettings {
		return protocol.WorkspaceWorktreeSettings{
			DefaultWorkspace: defaultWs.Peek(),
			BranchTemplate:   branchTmpl.Peek(),
			CopyFiles:        splitWorktreeLines(copyFilesText.Peek()),
			SetupCommands:    splitWorktreeLines(setupCmdsText.Peek()),
			WaitForSetup:     waitForSetup.Peek(),
		}.Normalize()
	}

	isDirty := func() bool {
		if !loaded.Get() {
			return false
		}
		return !currentDraft().Equal(savedCfg.Get())
	}

	isDirtyPeek := func() bool {
		if !loaded.Peek() {
			return false
		}
		return !currentDraftPeek().Equal(savedCfg.Peek())
	}

	if guard != nil {
		guard.gen++
		myGen := guard.gen
		guard.isDirtyPeek = isDirtyPeek
		myui.OnCleanup(func() {
			if guard.gen == myGen {
				guard.isDirtyPeek = nil
			}
		})
	}

	fetch := func() {
		if !key.connected || key.hostID == "" || key.workspaceID == "" {
			return
		}
		loadFailed.Set(false)
		loadErr.Set("")
		loadSeq++
		seq := loadSeq
		go func() {
			reqCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			res, err := mgr.WorkspaceWorktreeSettings(reqCtx, key.hostID, key.workspaceID)
			a.postUI(func() {
				if !mounted || seq != loadSeq {
					return
				}
				if err != nil {
					msg := formatClientErr(a.strPeek(), err)
					loadErr.Set(msg)
					loadFailed.Set(true)
					a.notifyToast(wtProjLoadFailed[a.lang.Peek()]+": "+msg, "error")
					return
				}
				loadFailed.Set(false)
				loadErr.Set("")
				includePresent.Set(res.IncludeFilePresent)
				includeCount.Set(len(res.IncludePatterns))
				applyDraft(res.Settings)
				loaded.Set(true)
			})
		}()
	}

	if key.connected && key.hostID != "" && key.workspaceID != "" && ctx != nil {
		cancelLoad = ctx.After(0, func() {
			cancelLoad = nil
			if mounted {
				fetch()
			}
		})
	} else if key.connected && key.hostID != "" && key.workspaceID != "" {
		fetch()
	}

	saveDraft := func() {
		if !key.connected || !loaded.Peek() || saving.Peek() {
			return
		}
		next := currentDraftPeek()
		saving.Set(true)
		go func() {
			reqCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			res, err := mgr.SetWorkspaceWorktreeSettings(reqCtx, key.hostID, key.workspaceID, next)
			a.postUI(func() {
				if !mounted {
					return
				}
				saving.Set(false)
				if err != nil {
					a.notifyToast(wtProjSaveFailed[a.lang.Peek()]+": "+formatClientErr(a.strPeek(), err), "error")
					return
				}
				includePresent.Set(res.IncludeFilePresent)
				includeCount.Set(len(res.IncludePatterns))
				applyDraft(res.Settings)
				a.notifyToast(wtProjSavedToast[a.lang.Peek()], "success")
			})
		}()
	}

	resetDraft := func() {
		if !loaded.Peek() || saving.Peek() {
			return
		}
		applyDraft(savedCfg.Peek())
	}

	isDisabled := func() bool {
		return !key.connected || !loaded.Get() || saving.Get()
	}

	myui.Column().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
		myui.Show(func() bool { return key.connected && !loaded.Get() && !loadFailed.Get() }, func() {
			myui.Dynamic(func() {
				lang := a.lang.Get()
				myui.Row().Style(
					s.Width(s.Fill), s.Padding(8, 12), s.Radius(rheaRadiusField),
					s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
				).Children(func() {
					loadingMessage(wtProjLoading[lang])
				})
			})
		})

		myui.Show(loadFailed.Get, func() {
			myui.Dynamic(func() {
				lang := a.lang.Get()
				detail := loadErr.Get()
				myui.Column().Style(
					s.Width(s.Fill), s.Radius(rheaRadiusField),
					s.Background(colDangerWash), s.BorderWidth(1), s.BorderColor(s.Palette.Danger.Alpha(0.28)),
				).Children(func() {
					inlineErrorRow(wtProjLoadFailed[lang], detail, cleanupRetryBtn[lang], nil, fetch)
				})
			})
		})

		myui.Column().Style(groupCard()).Disabled(isDisabled).Children(func() {
			// Row 1: Default workspace mode
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
				s.MinHeight(settingsDetailHeight), s.Padding(12, 16), s.Gap(16), s.Wrap(true),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
			).Children(func() {
				myui.Column().Style(s.Grow(1), s.MinWidth(180), s.Gap(2)).Children(func() {
					myui.Text(func() string { return wtProjDefaultWsTitle[a.lang.Get()] }).Style(s.FontSize(13.5), s.FontWeight(s.Medium))
					myui.Text(func() string { return wtProjDefaultWsSub[a.lang.Get()] }).Style(s.FontSize(12), s.TextColor(colTextSecondary))
				})
				myui.Dynamic(func() {
					lang := a.lang.Get()
					cur := defaultWs.Get()
					segmentedTrack(false, func() {
						segmentedChoice(wtProjModeGlobal[lang], cur == protocol.WorktreeDefaultGlobal, false, func() {
							defaultWs.Set(protocol.WorktreeDefaultGlobal)
						})
						segmentedChoice(wtProjModeLocal[lang], cur == protocol.WorktreeDefaultLocal, false, func() {
							defaultWs.Set(protocol.WorktreeDefaultLocal)
						})
						segmentedChoice(wtProjModeWorktree[lang], cur == protocol.WorktreeDefaultWorktree, false, func() {
							defaultWs.Set(protocol.WorktreeDefaultWorktree)
						})
					})
				})
			})

			// Row 2: Branch name template + live preview
			myui.Column().Style(
				s.Width(s.Fill), s.Padding(12, 16), s.Gap(8),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
			).Children(func() {
				myui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
					myui.Text(func() string { return wtProjBranchTmplTitle[a.lang.Get()] }).Style(s.FontSize(13.5), s.FontWeight(s.Medium))
					myui.Text(func() string { return wtProjBranchTmplSub[a.lang.Get()] }).Style(s.FontSize(12), s.TextColor(colTextSecondary))
				})
				myui.TextInput(branchTmpl).
					Placeholder("{type}/{slug}/{issue}").
					Label(func() string { return wtProjBranchTmplTitle[a.lang.Get()] }).
					Style(s.Width(s.Fill), formField(), s.Font("monospace"), s.FontSize(12.5))
				myui.Text(func() string {
					return fmt.Sprintf(wtProjBranchTmplHint[a.lang.Get()], protocol.PreviewBranchTemplate(branchTmpl.Get()))
				}).Style(s.FontSize(11.5), s.TextColor(colTextSecondary))
			})

			// Row 3: Files to copy + .worktreeinclude badge
			myui.Column().Style(
				s.Width(s.Fill), s.Padding(12, 16), s.Gap(8),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
			).Children(func() {
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center),
					s.Justify(s.SpaceBetween), s.Gap(8), s.Wrap(true),
				).Children(func() {
					myui.Text(func() string { return wtProjCopyFilesTitle[a.lang.Get()] }).Style(s.FontSize(13.5), s.FontWeight(s.Medium))
					myui.Show(includePresent.Get, func() {
						rheaPillBadge(
							func() string {
								lang := a.lang.Get()
								n := includeCount.Get()
								if n > 0 {
									return fmt.Sprintf(wtProjIncludeBadgeFmt[lang], n)
								}
								return wtProjIncludeEmpty[lang]
							},
							icCheck, s.Palette.Success, colSuccessWash, s.Palette.Success.Alpha(0.25),
						)
					})
				})
				myui.Text(func() string { return wtProjCopyFilesSub[a.lang.Get()] }).Style(s.FontSize(12), s.TextColor(colTextSecondary))
				myui.TextArea(copyFilesText).Lines(3, 6).
					Placeholder(func() string { return wtProjCopyFilesPlace[a.lang.Get()] }).
					Label(func() string { return wtProjCopyFilesTitle[a.lang.Get()] }).
					Style(
						s.Width(s.Fill), s.Padding(10, 12), s.Radius(rheaRadiusField),
						s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
						s.Font("monospace"), s.FontSize(12.5), s.LineHeight(1.5),
					)
			})

			// Row 4: Initialization commands + Engine host badge
			myui.Column().Style(
				s.Width(s.Fill), s.Padding(12, 16), s.Gap(8),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
			).Children(func() {
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center),
					s.Justify(s.SpaceBetween), s.Gap(8), s.Wrap(true),
				).Children(func() {
					myui.Text(func() string { return wtProjSetupCmdsTitle[a.lang.Get()] }).Style(s.FontSize(13.5), s.FontWeight(s.Medium))
					rheaPillBadge(
						func() string { return wtProjRunsOnEngine[a.lang.Get()] },
						nil, colTextSecondary, colSurfaceSubtle, colHairline,
					)
				})
				myui.Text(func() string { return wtProjSetupCmdsSub[a.lang.Get()] }).Style(s.FontSize(12), s.TextColor(colTextSecondary))
				myui.TextArea(setupCmdsText).Lines(3, 6).
					Placeholder(func() string { return wtProjSetupCmdsPlace[a.lang.Get()] }).
					Label(func() string { return wtProjSetupCmdsTitle[a.lang.Get()] }).
					Style(
						s.Width(s.Fill), s.Padding(10, 12), s.Radius(rheaRadiusField),
						s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
						s.Font("monospace"), s.FontSize(12.5), s.LineHeight(1.5),
					)
			})

			// Row 5: First message waits for worktree setup
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
				s.MinHeight(settingsDetailHeight), s.Padding(12, 16), s.Gap(16), s.Wrap(true),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
			).Children(func() {
				myui.Column().Style(s.Grow(1), s.MinWidth(180), s.Gap(2)).Children(func() {
					myui.Text(func() string { return wtProjWaitTitle[a.lang.Get()] }).Style(s.FontSize(13.5), s.FontWeight(s.Medium))
					myui.Text(func() string { return wtProjWaitSub[a.lang.Get()] }).Style(s.FontSize(12), s.TextColor(colTextSecondary))
				})
				myui.Switch(waitForSetup, "").Label(func() string { return wtProjWaitTitle[a.lang.Get()] })
			})

			// Row 6: Footer with status caption + Reset / Save buttons
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
				s.Width(s.Fill), s.Padding(10, 16), s.Gap(12), s.Wrap(true),
			).Children(func() {
				myui.Text(func() string {
					lang := a.lang.Get()
					if !key.connected {
						return wtProjOfflineFooter[lang]
					}
					if loadFailed.Get() {
						return wtProjLoadFailed[lang]
					}
					if !loaded.Get() {
						return wtProjLoading[lang]
					}
					if isDirty() {
						return wtProjDirtyFooter[lang]
					}
					return wtProjCleanFooter[lang]
				}).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.Grow(1), s.MinWidth(140))

				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
					myui.Dynamic(func() {
						lang := a.lang.Get()
						isSaving := saving.Get()
						dirty := isDirty()
						saveLabel := wtProjSaveBtn[lang]
						if isSaving {
							saveLabel = wtProjSavingBtn[lang]
						}
						sizedActionBtn(wtProjResetBtn[lang], 30, false, resetDraft).
							Disabled(!dirty || isSaving)
						sizedActionBtn(saveLabel, 30, true, saveDraft).
							Disabled(!key.connected || !dirty || isSaving)
					})
				})
			})
		})
	})
}
