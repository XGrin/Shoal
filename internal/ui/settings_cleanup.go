package ui

import (
	"context"
	"fmt"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

var (
	worktreesPageTitle  = [2]string{"工作树", "Worktrees"}
	cleanupTitle        = [2]string{"清理", "Cleanup"}
	cleanupSearchTerms  = [2]string{"清理 工作树 合并 不活跃 删除 会话 高级", "cleanup worktree merged inactive delete session advanced"}
	cleanupDelSessTitle = [2]string{"删除会话时删除工作树", "Delete worktrees on session delete"}
	cleanupDelSessKeep  = [2]string{"删除活跃或已归档会话时，移除不再使用的工作树。保留有本地更改的工作树。", "Remove unused worktrees when deleting active or archived sessions. Keeps worktrees with local changes."}
	cleanupDelSessForce = [2]string{"删除活跃或已归档会话时，移除不再使用的工作树。包括有本地更改的工作树。", "Remove unused worktrees when deleting active or archived sessions, including ones with local changes."}
	cleanupMergedTitle  = [2]string{"删除已合并的工作树", "Delete merged worktrees"}
	cleanupMergedDesc   = [2]string{"移除提交已包含在默认分支中的工作树。", "Remove worktrees whose commits are already included in the default branch."}
	cleanupInactTitle   = [2]string{"删除不活跃的工作树", "Delete inactive worktrees"}
	cleanupInactDesc    = [2]string{"会话闲置达到设定天数后移除其工作树。保留分支和会话历史。", "Remove a session's worktree after the configured idle days. Keeps branches and chat history."}
	cleanupAdvanced     = [2]string{"高级", "Advanced"}
	cleanupKeepDirty    = [2]string{"保留有本地更改的工作树", "Keep worktrees with local changes"}
	cleanupKeepDesc     = [2]string{"跳过包含未提交更改或未跟踪文件的工作树。", "Skip worktrees with uncommitted changes or untracked files."}
	cleanupRunTitle     = [2]string{"立即清理", "Clean up now"}
	cleanupRunDesc      = [2]string{"按以上规则立即扫描当前设备的孤立、已合并及不活跃工作树。", "Scan this device now for orphaned, merged, and inactive worktrees using the rules above."}
	cleanupRunBtn       = [2]string{"立即清理", "Clean now"}
	cleanupRunningBtn   = [2]string{"清理中…", "Cleaning…"}
	cleanupDecDays      = [2]string{"减少天数", "Decrease days"}
	cleanupIncDays      = [2]string{"增加天数", "Increase days"}
	cleanupSaveFailed   = [2]string{"无法保存清理设置", "Couldn't save cleanup settings"}
	cleanupLoadFailed   = [2]string{"无法加载清理设置", "Couldn't load cleanup settings"}
	cleanupRetryBtn     = [2]string{"重试", "Retry"}
	cleanupUnsupported  = [2]string{"当前设备的 Engine 版本过低，请更新后配置工作树清理。", "Update the Engine on this device to configure worktree cleanup."}
	cleanupNothing      = [2]string{"没有需要清理的内容", "Nothing to clean up"}
)

type cleanupHostKey struct {
	hostID          string
	connected       bool
	supportsCleanup bool
}

func cleanupDaysLabel(lang Lang, days int) string {
	if lang == LangEN {
		if days == 1 {
			return "1 day"
		}
		return fmt.Sprintf("%d days", days)
	}
	return fmt.Sprintf("%d 天", days)
}

func cleanupResultToast(lang Lang, res client.WorktreeCleanupResult) string {
	if res.Removed > 0 {
		if lang == LangEN {
			if res.Removed == 1 {
				return "Removed 1 worktree"
			}
			return fmt.Sprintf("Removed %d worktrees", res.Removed)
		}
		return fmt.Sprintf("已清理 %d 个工作树", res.Removed)
	}
	if res.SkippedDirty > 0 {
		if lang == LangEN {
			return fmt.Sprintf("Kept %d worktree(s) with local changes", res.SkippedDirty)
		}
		return fmt.Sprintf("保留了 %d 个有本地更改的工作树", res.SkippedDirty)
	}
	return cleanupNothing[lang]
}

func (a *App) settingsWorktreesSection() {
	mgr, hasMgr := a.client.(client.WorktreeCleanupManager)

	myui.Column().Style(s.Gap(20), s.Width(s.Fill)).Children(func() {
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12)).Children(func() {
			myui.Text(func() string { return worktreesPageTitle[a.lang.Get()] }).Style(s.FontSize(20), s.FontWeight(s.Semibold))
			a.settingsHostSwitcherPill()
		})

		if !hasMgr {
			return
		}

		myui.DynamicOn(func() cleanupHostKey {
			h := a.settingsTargetHost()
			return cleanupHostKey{
				hostID:          h.ID,
				connected:       h.ConnState == client.ConnConnected,
				supportsCleanup: h.SupportsWorktreeCleanup,
			}
		}, func(key cleanupHostKey) {
			ctx := myui.Current()
			defaults := client.DefaultWorktreeCleanupSettings()
			cfg := myui.NewSignal(defaults)
			loaded := myui.NewSignal(false)
			loadFailed := myui.NewSignal(false)
			running := myui.NewSignal(false)
			advancedOpen := myui.NewSignal(false)

			delOnSession := myui.NewSignal(defaults.DeleteOnSessionDelete)
			delMerged := myui.NewSignal(defaults.DeleteMerged)
			delInactive := myui.NewSignal(defaults.DeleteInactive)
			keepDirty := myui.NewSignal(defaults.KeepDirtyWorktrees)

			mounted := true
			confirmed := defaults
			saving := false
			hasSavedOnce := false
			var pending *client.WorktreeCleanupSettings
			loadSeq := 0
			var cancelLoad func()
			myui.OnCleanup(func() {
				mounted = false
				if cancelLoad != nil {
					cancelLoad()
					cancelLoad = nil
				}
			})

			apply := func(next client.WorktreeCleanupSettings) {
				cfg.Set(next)
				delOnSession.Set(next.DeleteOnSessionDelete)
				delMerged.Set(next.DeleteMerged)
				delInactive.Set(next.DeleteInactive)
				keepDirty.Set(next.KeepDirtyWorktrees)
			}

			var flushSave func()
			flushSave = func() {
				if !mounted || pending == nil || !key.connected || !key.supportsCleanup || key.hostID == "" {
					saving = false
					pending = nil
					return
				}
				next := *pending
				pending = nil
				saving = true
				go func() {
					reqCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					saved, err := mgr.SetWorktreeCleanupSettings(reqCtx, key.hostID, next)
					a.postUI(func() {
						if !mounted {
							return
						}
						if err != nil {
							a.notifyToast(cleanupSaveFailed[a.lang.Peek()]+": "+formatClientErr(a.strPeek(), err), "error")
							if pending != nil {
								flushSave()
								return
							}
							saving = false
							apply(confirmed)
							return
						}
						confirmed = saved
						if pending != nil {
							flushSave()
							return
						}
						saving = false
						apply(saved)
					})
				}()
			}

			save := func(next client.WorktreeCleanupSettings) {
				if !key.connected || !key.supportsCleanup || key.hostID == "" || !loaded.Peek() {
					return
				}
				if next.InactiveDays < 1 {
					next.InactiveDays = 1
				} else if next.InactiveDays > 365 {
					next.InactiveDays = 365
				}
				if next == cfg.Peek() {
					return
				}
				hasSavedOnce = true
				apply(next)
				copyNext := next
				pending = &copyNext
				if !saving {
					flushSave()
				}
			}

			fetchSettings := func() {
				if !key.connected || !key.supportsCleanup || key.hostID == "" {
					return
				}
				loadFailed.Set(false)
				loadSeq++
				seq := loadSeq
				go func() {
					reqCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					got, err := mgr.WorktreeCleanupSettings(reqCtx, key.hostID)
					a.postUI(func() {
						if !mounted || seq != loadSeq {
							return
						}
						if err != nil {
							loadFailed.Set(true)
							a.notifyToast(cleanupLoadFailed[a.lang.Peek()]+": "+formatClientErr(a.strPeek(), err), "error")
							return
						}
						loadFailed.Set(false)
						if !hasSavedOnce {
							confirmed = got
							apply(got)
						}
						loaded.Set(true)
					})
				}()
			}

			if key.connected && key.supportsCleanup && key.hostID != "" {
				cancelLoad = ctx.After(0, func() {
					cancelLoad = nil
					if mounted {
						fetchSettings()
					}
				})
			}

			myui.Watch(delOnSession.Get, func(on, _ bool) {
				cur := cfg.Peek()
				if on == cur.DeleteOnSessionDelete {
					return
				}
				cur.DeleteOnSessionDelete = on
				save(cur)
			})
			myui.Watch(delMerged.Get, func(on, _ bool) {
				cur := cfg.Peek()
				if on == cur.DeleteMerged {
					return
				}
				cur.DeleteMerged = on
				save(cur)
			})
			myui.Watch(delInactive.Get, func(on, _ bool) {
				cur := cfg.Peek()
				if on == cur.DeleteInactive {
					return
				}
				cur.DeleteInactive = on
				save(cur)
			})
			myui.Watch(keepDirty.Get, func(on, _ bool) {
				cur := cfg.Peek()
				if on == cur.KeepDirtyWorktrees {
					return
				}
				cur.KeepDirtyWorktrees = on
				save(cur)
			})

			isDisabled := func() bool {
				return !key.connected || !key.supportsCleanup || !loaded.Get()
			}
			canEditPeek := func() bool {
				return key.connected && key.supportsCleanup && loaded.Peek()
			}

			stepDays := func(delta int) {
				if !canEditPeek() || !delInactive.Peek() {
					return
				}
				next := cfg.Peek()
				next.InactiveDays += delta
				if next.InactiveDays < 1 {
					next.InactiveDays = 1
				} else if next.InactiveDays > 365 {
					next.InactiveDays = 365
				}
				save(next)
			}

			runNow := func() {
				if !canEditPeek() || running.Peek() {
					return
				}
				running.Set(true)
				go func() {
					reqCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
					defer cancel()
					res, err := mgr.RunWorktreeCleanup(reqCtx, key.hostID)
					a.postUI(func() {
						if !mounted {
							return
						}
						running.Set(false)
						if err != nil {
							a.setClientErr(err)
							return
						}
						kind := "info"
						if res.Removed > 0 {
							kind = "success"
						}
						a.notifyToast(cleanupResultToast(a.lang.Peek(), res), kind)
					})
				}()
			}

			myui.Column().Style(s.Gap(10), s.Width(s.Fill)).Children(func() {
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Padding(0, 2)).Children(func() {
					myui.Text(func() string { return cleanupTitle[a.lang.Get()] }).Style(
						s.FontSize(13.5), s.FontWeight(s.Semibold),
					)
					myui.Show(loadFailed.Get, func() {
						retryBtn := myui.Row().Style(
							s.Height(24), s.Padding(0, 10), s.Radius(6),
							s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
							s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
							s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer),
						).Focusable().Role(myui.RoleButton).Label(func() string { return cleanupRetryBtn[a.lang.Get()] }).OnClick(fetchSettings)
						retryBtn.Children(func() {
							myui.Text(func() string { return cleanupRetryBtn[a.lang.Get()] }).Style(s.FontSize(12), s.FontWeight(s.Medium))
						})
					})
				})

				if key.connected && !key.supportsCleanup {
					myui.Row().Style(
						s.Width(s.Fill), s.Padding(14, 16), s.Radius(12),
						s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
					).Children(func() {
						myui.Text(func() string { return cleanupUnsupported[a.lang.Get()] }).Style(
							s.FontSize(13), s.TextColor(colTextSecondary),
						)
					})
					return
				}

				myui.Column().Style(
					s.Width(s.Fill), s.Radius(12), s.Overflow(s.Clip),
					s.Background(colSurfaceSubtle),
					s.BorderWidth(1), s.BorderColor(colHairline),
				).Disabled(isDisabled).Children(func() {
					// Row 1: Delete worktrees on session delete
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
						s.Padding(14, 16), s.Gap(16), s.Wrap(true),
						s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
					).Children(func() {
						myui.Column().Style(s.Grow(1), s.MinWidth(180), s.Gap(2)).Children(func() {
							myui.Text(func() string { return cleanupDelSessTitle[a.lang.Get()] }).Style(s.FontSize(13.5), s.FontWeight(s.Medium))
							myui.Text(func() string {
								lang := a.lang.Get()
								if keepDirty.Get() {
									return cleanupDelSessKeep[lang]
								}
								return cleanupDelSessForce[lang]
							}).Style(s.FontSize(12), s.TextColor(colTextSecondary))
						})
						myui.Switch(delOnSession, "").Label(func() string { return cleanupDelSessTitle[a.lang.Get()] })
					})

					// Row 2: Delete merged worktrees
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
						s.Padding(14, 16), s.Gap(16), s.Wrap(true),
						s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
					).Children(func() {
						myui.Column().Style(s.Grow(1), s.MinWidth(180), s.Gap(2)).Children(func() {
							myui.Text(func() string { return cleanupMergedTitle[a.lang.Get()] }).Style(s.FontSize(13.5), s.FontWeight(s.Medium))
							myui.Text(func() string { return cleanupMergedDesc[a.lang.Get()] }).Style(s.FontSize(12), s.TextColor(colTextSecondary))
						})
						myui.Switch(delMerged, "").Label(func() string { return cleanupMergedTitle[a.lang.Get()] })
					})

					// Row 3: Delete inactive worktrees + days stepper
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
						s.Padding(14, 16), s.Gap(16), s.Wrap(true),
						s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
					).Children(func() {
						myui.Column().Style(s.Grow(1), s.MinWidth(180), s.Gap(2)).Children(func() {
							myui.Text(func() string { return cleanupInactTitle[a.lang.Get()] }).Style(s.FontSize(13.5), s.FontWeight(s.Medium))
							myui.Text(func() string { return cleanupInactDesc[a.lang.Get()] }).Style(s.FontSize(12), s.TextColor(colTextSecondary))
						})
						myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10), s.NoShrink(true)).Children(func() {
							myui.Row().Style(
								s.Direction(s.Horizontal), s.Align(s.Center), s.Height(30), s.Padding(0, 3), s.Radius(8),
								s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm), s.NoShrink(true),
							).Disabled(func() bool { return !delInactive.Get() }).Children(func() {
								decBtn := myui.Row().Style(
									s.Width(24), s.Height(24), s.Radius(5),
									s.Align(s.Center), s.Justify(s.Center),
									s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
									s.Disabled(s.Opacity(0.35), s.Cursor(s.CursorDefault)), s.Cursor(s.CursorPointer),
								).Disabled(func() bool { return cfg.Get().InactiveDays <= 1 }).
									Focusable().Role(myui.RoleButton).Label(func() string { return cleanupDecDays[a.lang.Get()] }).
									OnClick(func() { stepDays(-1) })
								decBtn.Children(func() { glyph(icMinus, 11, colTextSecondary) })

								myui.Text(func() string {
									return cleanupDaysLabel(a.lang.Get(), cfg.Get().InactiveDays)
								}).Style(s.MinWidth(52), s.TextAlign(s.Center), s.FontSize(12.5), s.FontWeight(s.Medium), s.NoWrap(true))

								incBtn := myui.Row().Style(
									s.Width(24), s.Height(24), s.Radius(5),
									s.Align(s.Center), s.Justify(s.Center),
									s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
									s.Disabled(s.Opacity(0.35), s.Cursor(s.CursorDefault)), s.Cursor(s.CursorPointer),
								).Disabled(func() bool { return cfg.Get().InactiveDays >= 365 }).
									Focusable().Role(myui.RoleButton).Label(func() string { return cleanupIncDays[a.lang.Get()] }).
									OnClick(func() { stepDays(1) })
								incBtn.Children(func() { glyph(icPlus, 11, colTextSecondary) })
							})
							myui.Switch(delInactive, "").Label(func() string { return cleanupInactTitle[a.lang.Get()] })
						})
					})

					// Row 4: Collapsible Advanced disclosure
					advBtn := myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Width(s.Fill),
						s.Padding(11, 16), s.Gap(6),
						s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
						s.Cursor(s.CursorPointer),
					).Focusable().Role(myui.RoleButton).Label(func() string { return cleanupAdvanced[a.lang.Get()] }).
						OnClick(func() { advancedOpen.Set(!advancedOpen.Peek()) })
					advBtn.Children(func() {
						myui.Dynamic(func() {
							ic := icChevRight
							if advancedOpen.Get() {
								ic = icChevDown
							}
							glyph(ic, 12, colTextSecondary)
						})
						myui.Text(func() string { return cleanupAdvanced[a.lang.Get()] }).Style(
							s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(colTextSecondary),
						)
					})

					myui.Show(advancedOpen.Get, func() {
						myui.Column().Style(
							s.Width(s.Fill),
							s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
						).Children(func() {
							myui.Row().Style(
								s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
								s.Padding(14, 16), s.Gap(16), s.Wrap(true),
								s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
							).Children(func() {
								myui.Column().Style(s.Grow(1), s.MinWidth(180), s.Gap(2)).Children(func() {
									myui.Text(func() string { return cleanupKeepDirty[a.lang.Get()] }).Style(s.FontSize(13.5), s.FontWeight(s.Medium))
									myui.Text(func() string { return cleanupKeepDesc[a.lang.Get()] }).Style(s.FontSize(12), s.TextColor(colTextSecondary))
								})
								myui.Switch(keepDirty, "").Label(func() string { return cleanupKeepDirty[a.lang.Get()] })
							})

							myui.Row().Style(
								s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
								s.Padding(14, 16), s.Gap(16), s.Wrap(true),
							).Children(func() {
								myui.Column().Style(s.Grow(1), s.MinWidth(180), s.Gap(2)).Children(func() {
									myui.Text(func() string { return cleanupRunTitle[a.lang.Get()] }).Style(s.FontSize(13.5), s.FontWeight(s.Medium))
									myui.Text(func() string { return cleanupRunDesc[a.lang.Get()] }).Style(s.FontSize(12), s.TextColor(colTextSecondary))
								})
								btn := myui.Row().Style(
									s.Height(30), s.Padding(0, 12), s.Radius(8),
									s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
									s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
									s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
									s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)), s.Cursor(s.CursorPointer),
								).Disabled(running.Get).Focusable().Role(myui.RoleButton).
									Label(func() string { return cleanupRunBtn[a.lang.Get()] }).OnClick(runNow)
								btn.Children(func() {
									myui.Text(func() string {
										lang := a.lang.Get()
										if running.Get() {
											return cleanupRunningBtn[lang]
										}
										return cleanupRunBtn[lang]
									}).Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.NoWrap(true))
								})
							})
						})
					})
				})
			})
		})
	})
}
