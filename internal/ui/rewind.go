package ui

import (
	"context"
	"fmt"
	"slices"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/mobile"
)

type rewindTarget struct {
	key  client.SessionKey
	turn string
}

var rewindTitle = [2]string{"从这里重新编辑", "Edit from here"}

func (a *App) canRewind(r *transcriptRow) bool {
	ss := a.activeSess.Get()
	_, ok := a.client.(client.Rewinder)
	if !ok || ss.Rewind != nil || ss.ID == "" || ss.ParentSessionID != "" || ss.SideParentSessionID != "" || a.activeSessionProjectRemoved() || !slices.Contains(a.chatTargetHost().Features, protocol.FeatureRewind) {
		return false
	}
	// Steering messages belong to the original turn.
	for _, row := range a.rows.Get() {
		if row.turnID == r.turnID && row.kind == client.ItemUserMessage {
			return row == r
		}
	}
	return false
}

func (a *App) rewindDock(mode layoutMode) {
	api, ok := a.client.(client.Rewinder)
	if !ok {
		return
	}
	height := pickerDimension(32, 44)
	if mode == layoutMobile {
		height = 44
	}
	myui.Dynamic(func() {
		ss := a.activeSess.Get()
		point := ss.Rewind
		if point == nil {
			return
		}
		key := ss.Key()
		lang := a.lang.Get()
		myui.Row().Style(s.Width(s.Fill), s.Padding(0, 2, 0, 10), s.Gap(7), s.Align(s.Center)).Children(func() {
			glyph(icReturn, 15, colTextSecondary)
			text := fmt.Sprintf([2]string{"已回退 %d 轮", "Rewound %d turns"}[lang], point.Count)
			if point.Reverted {
				text += [2]string{" · 文件需自行恢复", " · Restore files manually"}[lang]
			}
			myui.Text(text).Style(s.FontSize(13), s.Grow(1), s.MinWidth(0))
			panelButton([2]string{"恢复对话", "Restore conversation"}[lang], func() {
				if a.sessionStoppingPeek(key) || a.compose.isSending(key) {
					return
				}
				keys := []client.SessionKey{key}
				a.setStopping(keys, true)
				a.runAsync(func() func() {
					_, err := api.Rewind(context.Background(), key, protocol.RewindRequest{Action: "restore", TurnID: point.TurnID, Token: point.Token})
					return func() {
						a.setStopping(keys, false)
						if err != nil {
							a.notifyToast([2]string{"恢复失败，请刷新后重试", "Could not restore. Refresh and retry."}[lang], "error")
							return
						}
						if a.activeKey.Peek() == key && a.draft.Peek() == point.Message.Text && len(a.compose.files.Peek()) == 0 && len(point.Message.Attachments) == 0 {
							a.draft.Set("")
							a.clearSessionDraftIfMatch(key, point.Message.Text)
						}
					}
				})
			}).Style(s.MinHeight(height)).Disabled(func() bool { return a.sessionStopping(key) || a.messageSending(key) })
		})
	})
}

func (a *App) rewindDialog(mode layoutMode) {
	api, ok := a.client.(client.Rewinder)
	if !ok {
		return
	}
	height := pickerDimension(32, 44)
	if mode == layoutMobile {
		height = 44
	}
	myui.DynamicOn(a.rewindTarget.Get, func(target rewindTarget) {
		if target.turn == "" {
			return
		}
		key := target.key
		lang := a.lang.Peek()
		open := myui.NewSignal(true)
		myui.Watch(open.Get, func(v, _ bool) {
			if !v && a.rewindTarget.Peek() == target {
				a.rewindTarget.Set(rewindTarget{})
			}
		})
		myui.Watch(a.activeKey.Get, func(k, _ client.SessionKey) {
			if k != key {
				open.Set(false)
			}
		})
		result := myui.NewSignal[*protocol.Rewind](nil)
		busy := myui.NewSignal(false)
		failed := myui.NewSignal(false)
		files := myui.NewSignal(false)
		blocked := func() bool {
			return a.messageSending(key) || a.compose.isSteering(key) || a.draft.Get() != "" || a.hasDraft(key) || len(a.compose.queues[key]) > 0 || a.sessionStopping(key)
		}
		run := func(apply bool) {
			if busy.Peek() || key != a.activeKey.Peek() {
				return
			}
			req := protocol.RewindRequest{Action: "preview", TurnID: target.turn}
			if apply {
				if myui.Untrack(blocked) || result.Peek() == nil {
					return
				}
				req.Action = "apply"
				req.Token = result.Peek().Token
				req.Files = files.Peek()
				a.setStopping([]client.SessionKey{key}, true)
			} else {
				files.Set(false)
				result.Set(nil)
			}
			busy.Set(true)
			failed.Set(false)
			a.runAsync(func() func() {
				res, err := api.Rewind(context.Background(), key, req)
				return func() {
					if apply {
						a.setStopping([]client.SessionKey{key}, false)
					}
					busy.Set(false)
					if err != nil {
						failed.Set(true)
						result.Set(nil)
						return
					}
					if !apply {
						result.Set(&res)
						return
					}
					a.rewindTarget.Set(rewindTarget{})
					open.Set(false)
					if myui.Untrack(func() bool { return a.hasDraft(key) }) {
						a.notifyToast([2]string{"已保留草稿，请恢复对话后重试", "Draft preserved. Restore and retry."}[lang], "warning")
						return
					}
					if a.activeKey.Peek() == key {
						a.draft.Set(res.Message.Text)
					}
					a.saveSessionDraft(key, res.Message.Text)
					a.refillAttachments(key, target.turn, res.Message.Attachments, res.Message.Text != "", nil)
				}
			})
		}
		myui.OnCleanup(a.ctx.After(0, func() { run(false) }))
		title := rewindTitle[lang]
		body := func() {
			dialogTitle(title)
			myui.Dynamic(func() {
				res := result.Get()
				note := func(text string) {
					myui.Text(text).Style(s.FontSize(13), s.TextColor(colTextSecondary), s.Width(s.Fill))
				}
				if res == nil {
					if failed.Get() {
						note([2]string{"操作失败，请重新检查会话状态。", "Could not rewind. Check the session again."}[lang])
					} else {
						note([2]string{"正在核对会话与文件…", "Checking conversation and files…"}[lang])
					}
				} else {
					note(fmt.Sprintf([2]string{"将回退 %d 轮对话，从这条消息开始。发送新消息前，可以恢复这段对话。", "Remove %d turns starting here. Restore before sending a new message."}[lang], res.Count))
					if res.Running || res.Tasks > 0 {
						msg := [2]string{"将停止", "Will stop "}[lang]
						if res.Running {
							msg += [2]string{"当前回合", "the current turn"}[lang]
						}
						if res.Running && res.Tasks > 0 {
							msg += [2]string{"和", " and "}[lang]
						}
						if res.Tasks > 0 {
							msg += fmt.Sprintf([2]string{"%d 个后台任务", "%d background tasks"}[lang], res.Tasks)
						}
						note(msg)
					}
					if len(res.Files) > 0 {
						myui.Text(fmt.Sprintf([2]string{"涉及的文件（%d）", "Affected files (%d)"}[lang], len(res.Files))).Style(s.FontSize(13), s.FontWeight(s.Medium))
						conflict := slices.ContainsFunc(res.Files, func(f protocol.UndoFile) bool { return f.Conflict != "" })
						myui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(146), s.MinHeight(0), s.Shrink(1), s.Background(colCanvasSubtle), s.BorderWidth(1), s.BorderColor(colHairline), s.Radius(rheaRadiusField)).Children(func() {
							myui.Column().Style(s.Width(s.Fill)).Children(func() {
								for i, f := range res.Files {
									myui.Row().Style(s.Width(s.Fill), s.Padding(9, 12), s.Gap(8), s.Align(s.Center), s.When(i > 0, s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline))).Children(func() {
										glyph(icFile, 14, colTextSecondary)
										myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
											if f.Path != "" {
												myui.Text(f.Path).Style(s.FontSize(12.5)).Tooltip(f.Path)
											}
											if f.Conflict != "" {
												myui.Text(undoLabels[f.Conflict][lang]).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
											}
										})
									})
								}
							})
						})
						choices := myui.Row().Style(s.Width(s.Fill), s.Gap(8))
						if mode == layoutMobile {
							choices.Style(s.Direction(s.Vertical))
						}
						choices.Children(func() {
							for i, label := range [2][2]string{{"保持原样", "Keep files"}, {"退回原样", "Revert files"}} {
								revert := i == 1
								selected := func() bool { return files.Get() == revert }
								choice, _ := buttonBase(buttonGhost, label[lang], height, func() { files.Set(revert) })
								choiceState(choice, myui.RoleRadio, selected).Style(s.Justify(s.Start), s.Gap(8), s.BorderWidth(1), s.BorderColor(colHairlineFirm), s.When(selected, s.Background(colCanvasSubtle), s.BorderColor(colBarInk)), s.Disabled(s.Opacity(.5))).Disabled(revert && conflict)
								choice.Children(func() {
									myui.Box().Style(s.Width(14), s.Height(14), s.Radius(7), s.BorderWidth(1), s.BorderColor(colTextTertiary), s.When(selected, s.BorderWidth(4), s.BorderColor(s.Palette.Text)))
									myui.Text(label[lang]).Style(s.FontSize(13))
								})
								if mode == layoutMobile {
									choice.Style(s.Width(s.Fill))
								} else {
									choice.Style(s.Grow(1))
								}
							}
						})
					}
					if files.Get() {
						note([2]string{"恢复对话时，文件需手动恢复。", "Restore brings back the conversation only. Restore files manually."}[lang])
					}
					if res.MayReuse {
						note([2]string{"提示词缓存可能仍在（保留前缀）。", "The retained prefix may still be cached."}[lang])
					} else {
						note([2]string{"提示词缓存将失效并重建。", "The prompt cache will be rebuilt."}[lang])
					}
					if blocked() && !busy.Get() {
						note([2]string{"请先处理草稿和排队消息，并等待发送完成。", "Resolve drafts and queued messages and wait for sending to finish."}[lang])
					}
				}
				if mode == layoutMobile {
					myui.Box().Style(s.Grow(1))
				}
				myui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Justify(s.End), s.NoShrink(true)).Children(func() {
					action := func(label string, primary bool, fn func()) myui.Element {
						b := sizedActionBtn(label, height, primary, fn)
						if mode == layoutMobile {
							b.Style(s.Grow(1))
						}
						return b
					}
					action([2]string{"取消", "Cancel"}[lang], false, func() { open.Set(false) }).Disabled(busy.Get)
					if failed.Peek() {
						action([2]string{"重新检查", "Retry"}[lang], false, func() { run(false) })
					} else {
						action([2]string{"确认回退", "Confirm rewind"}[lang], true, func() { run(true) }).Disabled(func() bool { return result.Get() == nil || busy.Get() || blocked() })
					}
				})
			})
		}
		if mode == layoutMobile {
			mobile.Sheet(open, mobile.SheetOptions{Label: title, Background: colSurfaceRaised, DetentsFunc: func() []float32 {
				h := float32(260)
				if r := result.Get(); r == nil || len(r.Files) > 0 {
					h = 490
				}
				return []float32{min(.94, h/max(1, a.ctx.Size().Get().Height))}
			}}, func() {
				myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Gap(12)).Children(body)
			})
		} else {
			myui.Dialog(open, func(panel myui.Element) { styleDialogPanel(panel, 460, title); body() })
		}
	})
}
