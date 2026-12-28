package ui

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/mobile"
)

func (p *workspacePanel) turnFilesChanged(ev client.Event, running *bool) bool {
	if ev.HostID != p.host || ev.SessionID != p.parent {
		return false
	}
	if ev.Kind == client.EventItemCompleted && ev.Item != nil && ev.Item.Tool != nil {
		return ev.Item.Tool.Undone
	}
	if ev.Kind != client.EventSessionUpdated || ev.Session == nil {
		return false
	}
	was := *running
	*running = ev.Session.State == client.SessionRunning
	return was && !*running
}

func undoBadge(a *App) {
	myui.Text(func() string { return [2]string{"已撤销", "Undone"}[a.lang.Get()] }).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.NoShrink(true))
}

var undoLabels = map[string][2]string{
	"busy":   {"任务运行中，暂时无法退回文件", "Files cannot be reverted while tasks are running"},
	"modify": {"恢复修改", "Restore changes"}, "delete": {"恢复删除文件", "Restore deleted file"}, "create": {"删除新建文件", "Remove new file"},
	"missing": {"缺少本轮快照", "Snapshot unavailable"}, "unknown": {"无法确定改动范围", "Unclear edit scope"},
	"changed": {"本轮结束后文件已修改", "File changed since this turn"}, "occupied": {"原路径已被占用", "Path occupied"},
	"directory": {"目录结构冲突", "Directory conflict"}, "outside": {"路径超出工作区", "Outside workspace"},
	"link": {"路径包含符号链接", "Symbolic link in path"}, "large": {"文件超过安全上限", "Size limit exceeded"}, "binary": {"二进制或非 UTF-8 文件", "Binary or non-UTF-8 file"},
}

func (a *App) undoEntry(turn string) {
	repo, ok := a.client.(repositoryClient)
	if !ok {
		return
	}
	myui.DynamicOn(func() panelTarget {
		if !slices.Contains(a.chatTargetHost().Features, protocol.FeatureTurnUndo) {
			return panelTarget{}
		}
		return a.conversationPanelTarget()
	}, func(t panelTarget) {
		if !t.hasCheckout() || t.parent == "" {
			return
		}
		st := a.shellApp().panelSessionFor(t.scopeKey())
		req := protocol.RepositoryRequest{WorkspaceID: t.workspace, Checkout: t.dir, SessionID: t.parent, TurnID: turn}
		if st.undoRepo == nil {
			ready := myui.NewSignal(false)
			st.undoRepo = ready
			a.runAsync(func() func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				probe := req
				probe.Action = "probe"
				res, err := repo.Repository(ctx, t.host, probe)
				return func() {
					ready.Set(err == nil && res.GitState == protocol.GitReady)
					if err != nil {
						st.undoRepo = nil
					}
				}
			})
		}
		myui.Show(st.undoRepo.Get, func() {
			lang := t.lang
			busy := func() bool {
				ss := a.activeSess.Get()
				return ss.ID != t.parent || ss.HostID != t.host || ss.ActiveTurnID != "" || ss.State == client.SessionRunning || ss.State == client.SessionWaitingApproval || ss.State == client.SessionWaitingSubagents || a.messageSending(ss.Key())
			}
			open := myui.NewSignal(false)
			loading := myui.NewSignal(false)
			result := myui.NewSignal[*protocol.RepositoryResult](nil)
			failed := myui.NewSignal(false)
			run := func(token string) {
				if loading.Peek() || myui.Untrack(busy) {
					return
				}
				if token == "" {
					result.Set(nil)
				}
				loading.Set(true)
				failed.Set(false)
				p := req
				p.Action = "turn.undo_preview"
				if token != "" {
					p.Action = "turn.undo_apply"
					p.ExpectedHash = token
				}
				a.runAsync(func() func() {
					ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
					defer cancel()
					res, err := repo.Repository(ctx, t.host, p)
					return func() {
						loading.Set(false)
						if res.Undone {
							open.Set(false)
							return
						}
						failed.Set(err != nil)
						result.Set(&res)
					}
				})
			}
			label := [2]string{"撤销更改", "Undo changes"}[lang]
			panelButton(label, func() { open.Set(true); run("") }).Style(s.MinHeight(pickerDimension(26, 44))).Disabled(func() bool { return busy() || loading.Get() }).Tooltip(func() string {
				if busy() {
					return [2]string{"会话结束运行后可撤销", "Available when the session is idle"}[lang]
				}
				return label
			})
			body := func() {
				myui.Dynamic(func() {
					res := result.Get()
					pending := loading.Get()
					title := [2]string{"撤销本轮更改？", "Undo this turn?"}[lang]
					detail := [2]string{"正在核对文件…", "Checking files…"}[lang]
					var files []protocol.UndoFile
					token := ""
					if pending && res != nil && res.UndoToken != "" {
						detail = [2]string{"正在撤销…", "Undoing…"}[lang]
					}
					if !pending {
						switch {
						case failed.Get():
							detail = [2]string{"操作失败，请重新检查。", "Operation failed. Check again."}[lang]
						case res == nil || len(res.UndoFiles) == 0:
							detail = [2]string{"没有可撤销的更改", "No changes to undo"}[lang]
						default:
							files = res.UndoFiles
							token = res.UndoToken
							conflicts := 0
							for _, f := range files {
								if f.Conflict != "" {
									conflicts++
								}
							}
							detail = fmt.Sprintf([2]string{"以下 %d 个文件将恢复到本轮前的状态。", "Restore these %d files to their state before this turn."}[lang], len(files))
							if conflicts > 0 {
								token = ""
								title = [2]string{"无法撤销", "Cannot undo"}[lang]
								detail = fmt.Sprintf([2]string{"%d 个文件有冲突，所有文件均保持原样。", "%d conflicts. All files remain unchanged."}[lang], conflicts)
							}
						}
					}
					dialogTitle(title)
					myui.Text(detail).Style(s.FontSize(13), s.TextColor(colTextSecondary))
					if len(files) > 0 {
						myui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(266), s.MinHeight(0), s.Shrink(1), s.Background(colCanvasSubtle), s.Radius(rheaRadiusField), s.BorderWidth(1), s.BorderColor(colHairline)).Children(func() {
							myui.Column().Style(s.Width(s.Fill)).Children(func() {
								for _, f := range files {
									myui.Row().Style(s.Width(s.Fill), s.Padding(10), s.Align(s.Center), s.Gap(7), s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline)).Children(func() {
										code, col := f.Action, colTextSecondary
										if f.Conflict != "" {
											code = f.Conflict
											col = s.Palette.Danger
											glyph(icAlert, 13, col)
										} else {
											glyph(icFile, 13, col)
										}
										myui.Text(f.Path).Style(s.Grow(1), s.MinWidth(0), s.FontSize(12)).Tooltip(f.Path)
										myui.Text(undoLabels[code][lang]).Style(s.FontSize(12), s.TextColor(col), s.MaxWidth(170))
									})
								}
							})
						})
					}
					myui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8), s.NoShrink(true)).Children(func() {
						closeLabel := [2]string{"取消", "Cancel"}[lang]
						if token == "" {
							closeLabel = [2]string{"关闭", "Close"}[lang]
						}
						action := func(label string, click func()) myui.Element {
							b, _ := buttonBase(buttonSecondary, label, pickerDimension(30, 46), click)
							b.Style(s.Padding(0, 13)).Children(func() { myui.Text(label).Style(buttonTextAttr(buttonSecondary, 12.5)) })
							return b
						}
						action(closeLabel, func() { open.Set(false) }).Disabled(pending)
						if token != "" {
							destructiveButton([2]string{"确认撤销", "Confirm undo"}[lang], func() { run(token) }).Style(s.Height(pickerDimension(30, 46))).Disabled(busy)
						} else if !pending {
							action([2]string{"重新检查", "Check again"}[lang], func() { run("") }).Disabled(busy)
						}
					})
				})
			}
			myui.DynamicOn(pickerPresentation(open), func(compact bool) {
				if compact {
					mobile.Sheet(open, mobile.SheetOptions{Label: label, Background: colSurfaceRaised, Detents: []float32{.65}}, func() {
						myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Gap(12)).Children(body)
					})
				} else {
					myui.Dialog(open, func(panel myui.Element) { panel.Style(dialogSurface(450)); body() })
				}
			})
		})
	})
}
