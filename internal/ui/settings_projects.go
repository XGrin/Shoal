package ui

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

type projectRemoveTarget struct {
	HostID      string
	HostName    string
	WorkspaceID string
	Name        string
	RootPath    string
}

var (
	projFindPlaceholder  = [2]string{"查找项目", "Find a project"}
	projAddBtn           = [2]string{"添加项目", "Add project"}
	projNoSessions       = [2]string{"没有会话", "No sessions"}
	projMoreFor          = [2]string{"%s的更多选项", "More for %s"}
	projRename           = [2]string{"重命名", "Rename"}
	projRemoveMenu       = [2]string{"移除…", "Remove…"}
	projRemoveTitle      = [2]string{"移除“%s”？", "Remove “%s”?"}
	projRemoveConfirm    = [2]string{"移除项目", "Remove project"}
	projRemoveNone       = [2]string{"它没有会话。", "It has no sessions."}
	projRemoveKeeps      = [2]string{"文件夹 %s 及其中所有文件会保留在 %s 上，Shoal 只是不再记录它。", "The folder %s stays on %s with all its files. Shoal just forgets it."}
	projEmptyTitle       = [2]string{"暂无项目", "No projects yet"}
	projEmptyBody        = [2]string{"在你的某台设备上添加一个文件夹，即可在其中开始会话。", "Add a folder on one of your devices to start sessions in it."}
	projNoMatchTitle     = [2]string{"没有匹配的项目", "No projects match"}
	projNoMatchBody      = [2]string{"试试其他名称或文件夹。", "Try another name or folder."}
	projRevealFailed     = [2]string{"无法显示该文件夹", "Couldn't show the folder"}
	projRemovedLabel     = [2]string{"项目已移除", "Project removed"}
	projRemovedReadOnly  = [2]string{"所属项目已移除，此会话仅可查看", "Project removed · This session is read-only"}
	projRemovedSendToast = [2]string{"所属项目已移除，无法继续发送", "This session's project was removed"}
)

func projSessionCountLabel(n int, lang Lang) string {
	if n <= 0 {
		return projNoSessions[lang]
	}
	if lang == LangEN {
		if n == 1 {
			return "1 session"
		}
		return fmt.Sprintf("%d sessions", n)
	}
	return fmt.Sprintf("%d 个会话", n)
}

func projShowInOSLabel(lang Lang) string {
	switch runtime.GOOS {
	case "windows":
		return [2]string{"在资源管理器中显示", "Show in Explorer"}[lang]
	case "linux":
		return [2]string{"在文件管理器中显示", "Show in File Manager"}[lang]
	default:
		return [2]string{"在访达中显示", "Show in Finder"}[lang]
	}
}

func revealFolderInOS(dir string) error {
	clean := filepath.Clean(strings.TrimSpace(dir))
	if clean == "" || clean == "." {
		return fmt.Errorf("empty folder path")
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", "-R", "--", clean)
	case "windows":
		cmd = exec.Command("explorer", "/select,"+clean)
	default:
		cmd = exec.Command("xdg-open", clean)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func projectKey(hostID, workspaceID string) string {
	return hostID + "\x00" + workspaceID
}

const searchDebounceDelay = 120 * time.Millisecond

// debouncedString mirrors src after delay of inactivity so fast typing or IME
// composition does not rebuild filtered lists on every keystroke. Clearing to
// empty flushes immediately so clear buttons feel instantaneous.
func debouncedString(src *myui.Signal[string], delay time.Duration) *myui.Signal[string] {
	ctx := myui.Current()
	out := myui.NewSignal(src.Peek())
	var cancel func()
	stop := func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
	}
	myui.OnCleanup(stop)
	myui.Watch(src.Get, func(v, _ string) {
		stop()
		if v == "" || ctx == nil || delay <= 0 {
			out.Set(v)
			return
		}
		cancel = ctx.After(delay, func() {
			cancel = nil
			out.Set(v)
		})
	})
	return out
}

// settingsProjectsSection mirrors Zeron's Settings -> Projects page:
// title + description + search field + primary Add Project button, followed by
// projects grouped under each device (local device first with a "This device" badge).
func (a *App) settingsProjectsSection() {
	type deviceProjects struct {
		host     client.Host
		projects []client.Workspace
	}

	myui.Column().Style(s.Gap(22), s.Width(s.Fill)).Children(func() {
		// Page header: Title + subtitle on left; search input + solid "Add project" button on right.
		// Keep directory signals inside the inner Dynamic so background session updates
		// never rebuild the search input, reset debounce, or drop inline rename focus.
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.End), s.Justify(s.SpaceBetween),
			s.Gap(12), s.Wrap(true), s.Width(s.Fill),
		).Children(func() {
			myui.Column().Style(s.Gap(4), s.Grow(1), s.MinWidth(180)).Children(func() {
				myui.Text(func() string { return a.str().Workspaces }).Style(s.FontSize(22), s.FontWeight(s.Semibold))
				myui.Text(func() string { return a.str().WorkspacesSectionSub }).Style(s.FontSize(13), s.TextColor(colTextSecondary))
			})
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
				// Compact Zeron-style search box ("查找项目" / "Find a project")
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
					s.Width(180), s.Height(32), s.Padding(0, 9), s.Radius(8),
					s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
				).Children(func() {
					glyph(icSearch, 13, colTextTertiary)
					inp := myui.TextInput(a.projectSearch).Placeholder(func() string {
						return projFindPlaceholder[a.lang.Get()]
					})
					inp.Label(func() string { return projFindPlaceholder[a.lang.Get()] }).Style(
						s.Grow(1), s.MinWidth(0), s.Height(26),
						s.Background(s.Transparent), s.BorderWidth(0), s.Padding(0), s.FontSize(12.5),
					)
					myui.Show(func() bool { return a.projectSearch.Get() != "" }, func() {
						btn := myui.Row().Style(
							s.Width(16), s.Height(16), s.Radius(4),
							s.Align(s.Center), s.Justify(s.Center),
							s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer), s.NoShrink(true),
						).Focusable().Role(myui.RoleButton).Label(func() string { return a.str().CloseHint }).OnClick(func() {
							a.projectSearch.Set("")
						})
						btn.Children(func() { glyph(icClose, 10, colTextTertiary) })
					})
				})

				// Zeron-style primary dark/high-contrast Add Project button
				addBtn := myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
					s.Height(32), s.Padding(0, 14), s.Radius(8), s.NoShrink(true),
					s.Background(s.Palette.Text),
					s.Hover(s.Opacity(0.88)), s.Pressed(s.Opacity(0.78)), s.Cursor(s.CursorPointer),
				).Focusable().Role(myui.RoleButton).Label(func() string { return projAddBtn[a.lang.Get()] }).OnClick(func() {
					a.openProjectPicker("", false, false)
				})
				addBtn.Children(func() {
					myui.Text(func() string { return projAddBtn[a.lang.Get()] }).Style(
						s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Background), s.NoWrap(true),
					)
				})
			})
		})

		// Filtered groups body (debounced on a.projectSearch without rebuilding the search TextInput
		// or reading high-frequency a.sessionsByH in the list scope).
		debouncedQuery := debouncedString(a.projectSearch, searchDebounceDelay)
		myui.Dynamic(func() {
			cp := a.str()
			lang := a.lang.Get()
			hosts := a.hosts.Get()
			wsMap := a.workspacesByH.Get()

			orderedHosts := slices.Clone(hosts)
			slices.SortStableFunc(orderedHosts, func(x, y client.Host) int {
				xLocal := x.Kind == client.HostLocal
				yLocal := y.Kind == client.HostLocal
				if xLocal != yLocal {
					if xLocal {
						return -1
					}
					return 1
				}
				return 0
			})

			q := strings.ToLower(strings.TrimSpace(debouncedQuery.Get()))
			totalProjects := 0
			var groups []deviceProjects
			for _, h := range orderedHosts {
				wss := wsMap[h.ID]
				totalProjects += len(wss)
				var matched []client.Workspace
				for _, ws := range wss {
					if q == "" || strings.Contains(strings.ToLower(ws.Name+" "+ws.RootPath), q) {
						matched = append(matched, ws)
					}
				}
				if len(matched) == 0 {
					continue
				}
				slices.SortFunc(matched, func(x, y client.Workspace) int {
					lx, ly := strings.ToLower(x.Name), strings.ToLower(y.Name)
					if lx != ly {
						return strings.Compare(lx, ly)
					}
					return strings.Compare(x.ID, y.ID)
				})
				groups = append(groups, deviceProjects{host: h, projects: matched})
			}

			if len(groups) == 0 {
				if totalProjects == 0 {
					a.projectsEmptyCard(icFolder, projEmptyTitle[lang], projEmptyBody[lang], projAddBtn[lang], func() {
						a.openProjectPicker("", false, false)
					})
					return
				}
				a.projectsEmptyCard(icSearch, projNoMatchTitle[lang], projNoMatchBody[lang], "", nil)
				return
			}

			myui.Column().Style(s.Gap(20), s.Width(s.Fill)).Children(func() {
				for _, g := range groups {
					h := g.host
					projects := g.projects
					myui.Column().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
						// Device header row: "<Host Name> [此设备]"
						myui.Row().Style(
							s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Padding(0, 14),
						).Children(func() {
							myui.Text(h.Name).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(colTextSecondary))
							if h.Kind == client.HostLocal {
								myui.Row().Style(
									s.Padding(2, 7), s.Radius(6),
									s.Background(colRowHover), s.NoShrink(true),
								).Children(func() {
									myui.Text(cp.ThisDevice).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.NoWrap(true))
								})
							}
						})

						// Rounded card holding project rows separated by 1px hairlines.
						myui.Column().Style(
							s.Width(s.Fill), s.Radius(14), s.Overflow(s.Clip),
							s.Background(colSurfaceRaised),
							s.BorderWidth(1), s.BorderColor(colHairline),
						).Children(func() {
							for i, ws := range projects {
								ws := ws
								a.settingsProjectRow(h, ws, i < len(projects)-1, lang, cp)
							}
						})
					})
				}
			})
		})
	})
}

func (a *App) settingsProjectRow(h client.Host, ws client.Workspace, divider bool, lang Lang, cp copySet) {
	key := projectKey(h.ID, ws.ID)
	bw := float32(0)
	if divider {
		bw = 1
	}

	myui.DynamicOn(func() bool { return a.renamingProjectKey.Get() == key }, func(editing bool) {
		if editing {
			save := func() {
				draft := strings.TrimSpace(a.renameProjectDraft.Peek())
				a.renamingProjectKey.Set("")
				if draft == "" || draft == ws.Name {
					return
				}
				a.renameWorkspace(h.ID, ws.ID, draft)
			}
			cancel := func() {
				a.renamingProjectKey.Set("")
			}
			selectedInitial := false
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(12),
				s.Width(s.Fill), s.Padding(12, 16),
				s.BorderWidth(0, 0, bw, 0), s.BorderColor(colHairline),
			).Children(func() {
				projectTile(ws, 28)
				var inp *myui.TextInputElement
				inp = myui.TextInput(a.renameProjectDraft).
					OnSubmit(save).
					OnTextKey(func(k myui.TextKey) bool {
						if k.Key == myui.KeyEscape {
							cancel()
							return true
						}
						return false
					})
				inp.Label("Rename project "+ws.Name).AutoFocus().OnFocus(func(on bool) {
					if on && !selectedInitial {
						selectedInitial = true
						inp.SetTextSelection(0, len([]rune(a.renameProjectDraft.Peek())))
					}
				}).Style(
					s.Grow(1), s.MinWidth(0), s.Height(30), s.Padding(0, 10), s.Radius(7),
					s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
					s.FontSize(13),
				)
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
					saveBtn := myui.Row().Style(
						s.Height(28), s.Padding(0, 11), s.Radius(7),
						s.Align(s.Center), s.Justify(s.Center),
						s.Background(s.Palette.Text), s.Hover(s.Opacity(0.88)), s.Pressed(s.Opacity(0.76)), s.Cursor(s.CursorPointer),
					).Focusable().Role(myui.RoleButton).Label(cp.Save).Disabled(func() bool {
						return strings.TrimSpace(a.renameProjectDraft.Get()) == ""
					}).OnClick(save)
					saveBtn.Children(func() {
						myui.Text(cp.Save).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Background))
					})
					hostActionBtn(cp.Cancel, false, cancel)
				})
			})
			return
		}

		subText := func() string {
			count := 0
			for _, ss := range a.sessionsByH.Get()[h.ID] {
				if ss.ParentSessionID == "" && ss.WorkspaceID == ws.ID {
					count++
				}
			}
			sub := projSessionCountLabel(count, lang)
			if ws.RootPath != "" {
				sub += " · " + ws.RootPath
			}
			return sub
		}
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.Width(s.Fill), s.Padding(12, 16), s.Gap(12),
			s.BorderWidth(0, 0, bw, 0), s.BorderColor(colHairline),
		).Children(func() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(12), s.Grow(1), s.MinWidth(0)).Children(func() {
				iconTrigger := myui.Row().Style(
					s.Radius(8), s.NoShrink(true),
					s.Hover(s.Opacity(0.85)), s.Pressed(s.Opacity(0.75)), s.Cursor(s.CursorPointer),
				).Focusable().Role(myui.RoleButton).Label(projChangeIcon[lang] + " · " + ws.Name).Tooltip(projChangeIcon[lang]).OnClick(func() {
					a.openProjectIconPicker(h.ID, ws)
				})
				iconTrigger.Children(func() {
					projectTile(ws, 28)
				})
				myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					myui.Text(ws.Name).Style(s.FontSize(13.5), s.FontWeight(s.Semibold), s.MaxLines(1))
					myui.Text(subText).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.MaxLines(1))
				})
			})

			moreLabel := fmt.Sprintf(projMoreFor[lang], ws.Name)
			moreBtn := myui.Row().Style(
				s.Width(28), s.Height(28), s.Radius(7), s.NoShrink(true),
				s.Align(s.Center), s.Justify(s.Center),
				s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
				s.Cursor(s.CursorPointer),
			).Focusable().Role(myui.RoleButton).Label(moreLabel).PopoverMenuButton(func(m *myui.Menu) {
				styleSidebarMenu(m)
				m.Item(projChangeIcon[lang]).Icon(sidebarIcons[icProjPalette]).OnClick(func() {
					a.openProjectIconPicker(h.ID, ws)
				})
				m.Item(projRename[lang]).Icon(sidebarIcons[icPencil]).OnClick(func() {
					a.renameProjectDraft.Set(ws.Name)
					a.renamingProjectKey.Set(key)
				})
				if h.Kind == client.HostLocal && ws.RootPath != "" {
					m.Item(projShowInOSLabel(lang)).Icon(sidebarIcons[icFolder]).OnClick(func() {
						if err := revealFolderInOS(ws.RootPath); err != nil {
							a.notifyToast(projRevealFailed[lang]+": "+err.Error(), "error")
						}
					})
				}
				m.Separator()
				m.Item(projRemoveMenu[lang]).Icon(sidebarIcons[icTrash]).Danger().OnClick(func() {
					a.removingProject.Set(projectRemoveTarget{
						HostID:      h.ID,
						HostName:    h.Name,
						WorkspaceID: ws.ID,
						Name:        ws.Name,
						RootPath:    ws.RootPath,
					})
				})
			})
			moreBtn.Children(func() {
				glyph(icMoreHoriz, 15, colTextSecondary)
			})
		})
	})
}

func (a *App) projectsEmptyCard(ic *myui.SVG, title, body, actionLabel string, onAction func()) {
	myui.Column().Style(
		s.Width(s.Fill), s.Padding(32, 24), s.Radius(14), s.Gap(8),
		s.Align(s.Center), s.Justify(s.Center),
		s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairline),
	).Children(func() {
		glyph(ic, 24, colTextTertiary)
		myui.Text(title).Style(s.FontSize(14), s.FontWeight(s.Semibold))
		myui.Text(body).Style(s.FontSize(12.5), s.TextColor(colTextSecondary))
		if actionLabel != "" && onAction != nil {
			myui.Row().Style(s.Padding(6, 0, 0, 0)).Children(func() {
				btn := myui.Row().Style(
					s.Height(30), s.Padding(0, 14), s.Radius(8),
					s.Align(s.Center), s.Justify(s.Center),
					s.Background(s.Palette.Text), s.Hover(s.Opacity(0.88)), s.Pressed(s.Opacity(0.76)), s.Cursor(s.CursorPointer),
				).Focusable().Role(myui.RoleButton).Label(actionLabel).OnClick(onAction)
				btn.Children(func() {
					myui.Text(actionLabel).Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Background))
				})
			})
		}
	})
}

func (a *App) projectRemoveDialog() {
	myui.DialogFor(a.removingProject, func(target projectRemoveTarget, panel myui.Element) {
		panel.Style(
			s.Width(400), s.MaxWidth(400), s.Radius(14), s.Padding(20), s.Gap(14),
			s.Background(colSurfaceRaised),
			s.BorderWidth(1), s.BorderColor(colHairlineFirm),
			s.Shadow(colMenuShadow),
		)
		myui.Dynamic(func() {
			lang := a.lang.Get()
			cp := a.str()
			busy := a.removingProjectBusy.Get()
			sessions := a.sessionsByH.Get()[target.HostID]
			total, running := 0, 0
			for _, ss := range sessions {
				if ss.ParentSessionID != "" || ss.WorkspaceID != target.WorkspaceID {
					continue
				}
				total++
				if ss.State == client.SessionRunning || ss.State == client.SessionWaitingApproval || ss.State == client.SessionWaitingSubagents {
					running++
				}
			}

			var parts []string
			if total == 0 {
				parts = append(parts, projRemoveNone[lang])
			} else if lang == LangEN {
				if total == 1 {
					parts = append(parts, "1 session is linked to this project.")
				} else {
					parts = append(parts, fmt.Sprintf("%d sessions are linked to this project.", total))
				}
			} else {
				parts = append(parts, fmt.Sprintf("关联了 %d 个会话。", total))
			}
			if running > 0 {
				if lang == LangEN {
					parts = append(parts, "Stop active turns first before removing.")
				} else {
					parts = append(parts, fmt.Sprintf("其中 %d 个正在运行，需先停止后才能移除。", running))
				}
			}
			if target.RootPath != "" {
				hostLabel := target.HostName
				if hostLabel == "" {
					hostLabel = target.HostID
				}
				parts = append(parts, fmt.Sprintf(projRemoveKeeps[lang], target.RootPath, hostLabel))
			}

			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				myui.Text(fmt.Sprintf(projRemoveTitle[lang], target.Name)).Style(s.FontSize(15.5), s.FontWeight(s.Semibold))
				iconBtn(icClose, cp.CloseHint, func() {
					if !busy {
						a.removingProject.Set(projectRemoveTarget{})
					}
				})
			})
			myui.Text(strings.Join(parts, " ")).Style(s.FontSize(13), s.TextColor(colTextSecondary))
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.End), s.Gap(8)).Children(func() {
				hostActionBtn(cp.Cancel, false, func() {
					if !busy {
						a.removingProject.Set(projectRemoveTarget{})
					}
				})
				dangerBtn := myui.Row().Style(
					s.Height(30), s.Padding(0, 14), s.Radius(8),
					s.Align(s.Center), s.Justify(s.Center),
					s.Background(s.Palette.Danger),
					s.Hover(s.Opacity(0.9)), s.Pressed(s.Opacity(0.76)), s.Cursor(s.CursorPointer),
				).Focusable().Role(myui.RoleButton).Label(projRemoveConfirm[lang]).Disabled(busy).OnClick(func() {
					if a.removingProjectBusy.Peek() {
						return
					}
					a.removingProjectBusy.Set(true)
					finish := func(err error) {
						a.removingProjectBusy.Set(false)
						if a.removingProject.Peek() == target {
							a.removingProject.Set(projectRemoveTarget{})
						}
						if err != nil {
							a.setClientErr(err)
							return
						}
						a.bannerErr.Set("")
						a.forgetSidebarScope(target.HostID, target.WorkspaceID)
						a.refreshDirectory()
					}
					if a.ctx != nil {
						go func() {
							ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
							defer cancel()
							err := a.client.RemoveWorkspace(ctx, target.HostID, target.WorkspaceID)
							a.postUI(func() { finish(err) })
						}()
						return
					}
					finish(a.client.RemoveWorkspace(context.Background(), target.HostID, target.WorkspaceID))
				})
				dangerBtn.Children(func() {
					myui.Text(projRemoveConfirm[lang]).Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(s.RGB(255, 255, 255)))
				})
			})
		})
	})
}
