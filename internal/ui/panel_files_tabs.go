package ui

import (
	"fmt"
	"path"
	"path/filepath"

	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

type tabCloseMode uint8

const (
	tabCloseOthers tabCloseMode = iota
	tabCloseRight
)

type tabCloseBlockReason uint8

const (
	tabBlockNone tabCloseBlockReason = iota
	tabBlockSaving
	tabBlockConflict
	tabBlockDirty
)

type blockedFileTab struct {
	path   string
	reason tabCloseBlockReason
}

func tabCloseBlockReasonFor(tab *openFileTab) tabCloseBlockReason {
	if tab == nil {
		return tabBlockNone
	}
	switch {
	case tab.saving.Peek():
		return tabBlockSaving
	case tab.diskConflict.Peek():
		return tabBlockConflict
	case tab.isDirtyPeek():
		return tabBlockDirty
	default:
		return tabBlockNone
	}
}

func partitionClosableTabs(tabs []*openFileTab, targetPath string, mode tabCloseMode) (closable []*openFileTab, blocked []blockedFileTab) {
	targetIdx := -1
	for i, t := range tabs {
		if t != nil && t.path == targetPath {
			targetIdx = i
			break
		}
	}
	if targetIdx < 0 {
		return nil, nil
	}
	for i, t := range tabs {
		if t == nil {
			continue
		}
		if mode == tabCloseOthers && i == targetIdx {
			continue
		}
		if mode == tabCloseRight && i <= targetIdx {
			continue
		}
		if reason := tabCloseBlockReasonFor(t); reason != tabBlockNone {
			blocked = append(blocked, blockedFileTab{path: t.path, reason: reason})
		} else {
			closable = append(closable, t)
		}
	}
	return closable, blocked
}

func batchCloseTargetCount(tabs []*openFileTab, targetPath string, mode tabCloseMode) int {
	targetIdx := -1
	for i, t := range tabs {
		if t != nil && t.path == targetPath {
			targetIdx = i
			break
		}
	}
	if targetIdx < 0 {
		return 0
	}
	if mode == tabCloseRight {
		return len(tabs) - 1 - targetIdx
	}
	return len(tabs) - 1
}

func hasBatchCloseTargets(tabs []*openFileTab, targetPath string, mode tabCloseMode) bool {
	return batchCloseTargetCount(tabs, targetPath, mode) > 0
}

func blockedTabReasonCopy(reason tabCloseBlockReason, lang Lang) string {
	switch reason {
	case tabBlockSaving:
		return [2]string{"正在保存中", "Saving…"}[lang]
	case tabBlockConflict:
		return [2]string{"存在磁盘冲突，请先处理", "Disk conflict; resolve first"}[lang]
	case tabBlockDirty:
		return [2]string{"有未保存的更改", "Has unsaved changes"}[lang]
	default:
		return ""
	}
}

func fileTabDisplayLabels(tabs []*openFileTab) map[string]string {
	baseCounts := make(map[string]int, len(tabs))
	for _, t := range tabs {
		baseCounts[path.Base(t.path)]++
	}
	pairCounts := make(map[string]int, len(tabs))
	candidates := make(map[string]string, len(tabs))
	for _, t := range tabs {
		base := path.Base(t.path)
		if baseCounts[base] <= 1 {
			candidates[t.path] = base
			continue
		}
		dir := path.Dir(t.path)
		if dir == "." || dir == "" {
			candidates[t.path] = base
		} else {
			cand := path.Base(dir) + "/" + base
			candidates[t.path] = cand
			pairCounts[cand]++
		}
	}
	labels := make(map[string]string, len(tabs))
	for _, t := range tabs {
		cand := candidates[t.path]
		if pairCounts[cand] > 1 {
			labels[t.path] = t.path
		} else {
			labels[t.path] = cand
		}
	}
	return labels
}

func (p *workspacePanel) renderFileTabStatus(tab *openFileTab, includeReadOnly bool) {
	myui.Dynamic(func() {
		switch {
		case tab.saving.Get():
			thinkingSpinnerSized(11)
		case tab.diskConflict.Get():
			glyph(icAlert, 12, s.Palette.Warning)
		case tab.isDirty():
			myui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(s.Palette.Warning), s.NoShrink(true))
		case includeReadOnly && tab.readOnly.Get():
			glyph(icLock, 12, colTextTertiary)
		}
	})
}

func (p *workspacePanel) renderFileTabBar(
	fs *panelFilesState,
	showBack bool,
	activateTab func(string, bool),
	closeFileTab func(string),
	closeBatchTabs func(string, tabCloseMode),
) {
	ctx := myui.Current()
	const (
		barH  = float32(36)
		chipH = float32(26)
	)
	myui.Show(func() bool { return len(fs.tabs.Get()) > 0 }, func() {
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center),
			s.Height(barH), s.Padding(0, 8), s.Gap(4), s.NoShrink(true),
			s.Background(colCanvasBg),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
		).Children(func() {
			if showBack {
				iconBtn(icFolder, p.tr("返回", "Back"), func() {
					fs.selected.Set("")
					fs.syncActiveMirrors()
				})
			} else {
				listToggle := func() string {
					if fs.listHidden.Get() {
						return p.tr("显示文件列表", "Show file list")
					}
					return p.tr("隐藏文件列表", "Hide file list")
				}
				iconBtn(icPanelLeft, listToggle, func() {
					fs.listHidden.Update(func(v bool) bool { return !v })
				})
			}

			strip := myui.ScrollView().Style(
				s.Direction(s.Horizontal), s.Align(s.Center),
				s.Grow(1), s.MinWidth(0), s.Height(barH),
				s.Overflow(s.ScrollX),
			).Scrollbars(false)
			viewSize := strip.Size()
			strip.Children(func() {
				track := myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(3),
					s.Height(barH), s.NoShrink(true),
				)
				strip.OnScroll(func(e myui.ScrollEvent) bool {
					if e.DX != 0 || e.DY == 0 || track.Bounds().W <= strip.Bounds().W {
						return false
					}
					strip.ScrollTo(strip.Bounds().X-track.Bounds().X+e.DY, 0)
					return true
				})
				track.Children(func() {
					myui.Dynamic(func() {
						tabs := fs.tabs.Get()
						labels := fileTabDisplayLabels(tabs)
						for _, tab := range tabs {
							tab := tab
							displayName := labels[tab.path]
							hovered := myui.NewSignal(false)
							isActive := func() bool { return fs.selected.Get() == tab.path }

							pill := menuTriggerRow().Style(s.Dynamic(func() s.Attr {
								bg := s.Transparent
								if isActive() {
									bg = colRowSelected
								} else if hovered.Get() {
									bg = colRowHover
								}
								return s.Of(
									s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5),
									s.Height(chipH), s.Padding(0, 6, 0, 8), s.Radius(rheaRadiusControl),
									s.MaxWidth(188), s.NoShrink(true),
									s.Background(bg), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer),
									colorMotion(),
								)
							})).Focusable().Role(myui.RoleTab).Label(displayName).Tooltip(tab.path).
								OnHover(func(in bool) { hovered.Set(in) }).
								OnClick(func() { activateTab(tab.path, true) }).
								PopoverMenu(func(m *myui.Menu) {
									styleActionMenu(m)
									tabsSnap := fs.tabs.Peek()
									canCloseOthers := hasBatchCloseTargets(tabsSnap, tab.path, tabCloseOthers)
									canCloseRight := hasBatchCloseTargets(tabsSnap, tab.path, tabCloseRight)
									m.Item(p.tr("关闭", "Close")).Icon(sidebarIcons[icClose]).OnClick(func() { closeFileTab(tab.path) })
									m.Item(p.tr("关闭其他标签页", "Close other tabs")).Icon(sidebarIcons[icCloseOthers]).Disabled(!canCloseOthers).OnClick(func() {
										closeBatchTabs(tab.path, tabCloseOthers)
									})
									m.Item(p.tr("关闭右侧标签页", "Close tabs to the right")).Icon(sidebarIcons[icChevRight]).Disabled(!canCloseRight).OnClick(func() {
										closeBatchTabs(tab.path, tabCloseRight)
									})
									m.Separator()
									m.Item(p.tr("复制路径", "Copy path")).Icon(sidebarIcons[icCopy]).OnClick(func() {
										ctx.WriteClipboard(tab.path)
										p.notifyToast(p.tr("已复制路径", "Path copied"), "info")
									})
									if p.local && p.revealPath != nil {
										abs := filepath.Join(p.dir, filepath.FromSlash(tab.path))
										m.Item(showInFileManagerLabel(p.panelTarget.lang)).Icon(sidebarIcons[icFolder]).OnClick(func() {
											p.revealPath(abs)
										})
									}
								})

							myui.Watch(func() float32 {
								if !isActive() {
									return 0
								}
								return viewSize.Get().Width
							}, func(viewport, _ float32) {
								if viewport > 0 {
									pill.ScrollIntoView(myui.ScrollIntoViewOptions{})
								}
							})

							pill.Children(func() {
								myui.DynamicOn(tab.readOnly.Get, func(ro bool) {
									if ro {
										glyph(icLock, 12, colTextSecondary)
									} else {
										glyph(icFile, 12, colTextSecondary)
									}
								})
								myui.Text(displayName).Style(s.Dynamic(func() s.Attr {
									col := colTextSecondary
									w := s.Regular
									if isActive() {
										col = s.Palette.Text
										w = s.Medium
									}
									return s.Of(s.FontSize(12), s.FontWeight(w), s.TextColor(col), s.MaxLines(1), s.MinWidth(0), s.Shrink(1), s.Y(-0.5))
								}))
								p.renderFileTabStatus(tab, false)
								closeRevealed := hoverFocusReveal(pill, hovered.Get, isActive)
								myui.Row().Style(
									focusRevealOpacity(closeRevealed),
									s.Width(16), s.Height(16), s.Radius(rheaRadiusKeycap),
									s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
									s.Hover(s.Background(colBarHover)), s.Pressed(s.Background(colBarPressed)),
									s.Cursor(s.CursorPointer),
								).Focusable().Role(myui.RoleButton).Label(p.tr("关闭 "+displayName, "Close "+displayName)).
									OnClick(func() { closeFileTab(tab.path) }).
									Children(func() {
										glyph(icClose, 10, colTextSecondary)
									})
							})
						}
					})
				})
			})

			// Open files overflow / switcher trigger
			var overflowAnchor myui.Element
			if showBack {
				overflowAnchor, _ = buttonBase(buttonGhost, p.tr("已打开的文件", "Open files"), toolbarControl, func() {
					fs.overflowOpen.Update(func(v bool) bool { return !v })
				})
				overflowAnchor.Style(s.Padding(0, 7), s.Gap(3)).Children(func() {
					myui.Text(func() string { return fmt.Sprintf("%d", len(fs.tabs.Get())) }).Style(
						s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.NoWrap(true),
					)
					glyph(icChevDown, 11, colBarInk)
				})
			} else {
				overflowAnchor = iconBtn(icChevDown, p.tr("已打开的文件", "Open files"), func() {
					fs.overflowOpen.Update(func(v bool) bool { return !v })
				})
			}

			adaptivePicker(overflowAnchor, fs.overflowOpen, p.tr("已打开的文件", "Open files"), sheetList, p.panelTarget.lang, func(panel myui.Element) {
				if !myui.Untrack(compactPicker()) {
					panel.Style(menuSurface(), s.Width(260), s.Padding(0), s.Gap(0))
				}
				panel.Children(func() {
					if !myui.Untrack(compactPicker()) {
						myui.Row().Style(
							s.Width(s.Fill), s.Padding(8, 12, 6, 12),
							s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
						).Children(func() {
							myui.Text(p.tr("已打开的文件", "Open files")).Style(
								s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(colTextTertiary),
							)
						})
					}
					myui.ScrollView().Scrollbars(false).Style(s.MaxHeight(260), s.Width(s.Fill)).Children(func() {
						myui.Dynamic(func() {
							tabs := fs.tabs.Get()
							labels := fileTabDisplayLabels(tabs)
							sel := fs.selected.Get()
							myui.Column().Style(s.Width(s.Fill), s.Padding(4), s.Gap(2)).Children(func() {
								for _, tab := range tabs {
									tab := tab
									active := tab.path == sel
									displayName := labels[tab.path]
									myui.Row().Style(
										s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8),
										s.Width(s.Fill), s.Height(pickerDimension(pickerRowHeight, 44)),
										s.Padding(0, 10), s.Radius(rheaRadiusControl),
										selectableRow(active), s.Pressed(s.Background(colBarPressed)),
										s.Cursor(s.CursorPointer),
									).Focusable().Role(myui.RoleButton).Label(tab.path).OnClick(func() {
										fs.overflowOpen.Set(false)
										activateTab(tab.path, true)
									}).Children(func() {
										myui.Row().Style(s.Width(14), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
											if active {
												glyph(icCheck, 13, s.Palette.Text)
											}
										})
										myui.Text(displayName).Style(
											s.FontSize(12.5), s.When(active, s.FontWeight(s.Medium)),
											s.TextColor(s.Palette.Text), s.MaxLines(1), s.MinWidth(0), s.Grow(1),
										).Tooltip(tab.path)
										p.renderFileTabStatus(tab, true)
									})
								}
							})
						})
					})
					myui.Dynamic(func() {
						tabs := fs.tabs.Get()
						sel := fs.selected.Get()
						canCloseOthers := hasBatchCloseTargets(tabs, sel, tabCloseOthers)
						canCloseRight := hasBatchCloseTargets(tabs, sel, tabCloseRight)
						rowH := pickerDimension(pickerRowHeight, 48)
						myui.Column().Style(
							s.Width(s.Fill), s.Padding(4), s.Gap(2),
							s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
						).Children(func() {
							batchRow := func(icon *myui.SVG, label string, enabled bool, mode tabCloseMode) {
								myui.Row().Style(
									s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8),
									s.Width(s.Fill), s.Height(rowH),
									s.Padding(0, 10), s.Radius(rheaRadiusControl),
									s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
									s.Disabled(s.Opacity(0.42), s.Cursor(s.CursorDefault)),
									s.Cursor(s.CursorPointer),
								).Focusable().Role(myui.RoleButton).Label(label).Disabled(!enabled).OnClick(func() {
									if !enabled {
										return
									}
									fs.overflowOpen.Set(false)
									closeBatchTabs(sel, mode)
								}).Children(func() {
									glyph(icon, 14, colTextSecondary)
									myui.Text(label).Style(
										s.FontSize(12.5), s.TextColor(s.Palette.Text),
										s.MaxLines(1), s.MinWidth(0), s.Grow(1),
									)
								})
							}
							batchRow(icCloseOthers, p.tr("关闭其他标签页", "Close other tabs"), canCloseOthers, tabCloseOthers)
							batchRow(icChevRight, p.tr("关闭右侧标签页", "Close tabs to the right"), canCloseRight, tabCloseRight)
						})
					})
				})
			}, myui.Placement{Side: myui.SideBottom, Align: s.End, Offset: 4})
		})
	})
}

func (p *workspacePanel) renderFileDialogs(
	fs *panelFilesState,
	saveFileTab func(*openFileTab, bool, func()),
	revertFileTab func(*openFileTab),
	activateTab func(string, bool),
) {
	// Single-tab close confirmation dialog ("要保存吗").
	myui.Dialog(fs.closeConfirmOpen, func(panel myui.Element) {
		rel := fs.closeConfirmPath.Peek()
		tab := fs.tabByPath(rel)
		name := path.Base(rel)
		conflict := tab != nil && tab.diskConflict.Peek()
		title := fmt.Sprintf(p.tr("要保存对“%s”的更改吗？", "Save changes to \"%s\"?"), name)
		body := fmt.Sprintf(p.tr("如果不保存，你在 %s 中的未保存修改将会丢失。", "Your unsaved changes in %s will be lost if you don't save."), rel)
		saveLabel := p.tr("保存", "Save")
		if conflict {
			body = fmt.Sprintf(p.tr("%s 在磁盘上也发生了更改。如果不保存，你的未保存修改将会丢失。", "%s also changed on disk. Your unsaved changes will be lost if you don't save."), rel)
			saveLabel = p.tr("覆盖保存", "Overwrite & Save")
		}
		btnH := pickerDimension(30, mobileTouchTarget)
		styleDialogPanel(panel, 380, title).Children(func() {
			dialogTitle(title)
			myui.Text(body).Style(s.FontSize(13), s.TextColor(colTextSecondary))
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
				s.Width(s.Fill), s.Padding(4, 0, 0, 0), s.Gap(8), s.Wrap(true),
			).Children(func() {
				destructiveButton(p.tr("不保存", "Don't Save"), func() {
					fs.closeConfirmOpen.Set(false)
					fs.removeTabNow(rel)
				}).Style(s.Height(btnH))

				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
					sizedActionBtn(p.tr("取消", "Cancel"), btnH, false, func() {
						fs.closeConfirmOpen.Set(false)
					})
					sizedActionBtn(saveLabel, btnH, true, func() {
						fs.closeConfirmOpen.Set(false)
						cur := fs.tabByPath(rel)
						if cur == nil || cur.saving.Peek() {
							return
						}
						saveFileTab(cur, conflict, func() {
							fs.removeTabNow(rel)
						})
					})
				})
			})
		})
	})

	// Revert changes confirmation dialog (native modal, never resets buffer without confirmation).
	myui.Dialog(fs.revertConfirmOpen, func(panel myui.Element) {
		rel := fs.revertConfirmPath.Peek()
		tab := fs.tabByPath(rel)
		name := path.Base(rel)
		conflict := tab != nil && tab.diskConflict.Peek()
		title := fmt.Sprintf(p.tr("撤销对“%s”的改动？", "Revert changes to \"%s\"?"), name)
		body := p.tr("文件将恢复到上次保存的内容，并清空撤销历史。此操作无法撤销。", "The file will be restored to its last saved content and undo history will be cleared. This cannot be undone.")
		if conflict {
			body = p.tr("将放弃你的修改并载入磁盘上的版本，并清空撤销历史。此操作无法撤销。", "Your edits will be discarded and the version on disk will be loaded, clearing undo history. This cannot be undone.")
		}
		btnH := pickerDimension(30, mobileTouchTarget)
		styleDialogPanel(panel, 380, title).Children(func() {
			dialogTitle(title)
			myui.Text(body).Style(s.FontSize(13), s.TextColor(colTextSecondary))
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.End),
				s.Width(s.Fill), s.Padding(4, 0, 0, 0), s.Gap(8), s.Wrap(true),
			).Children(func() {
				sizedActionBtn(p.tr("取消", "Cancel"), btnH, false, func() {
					fs.revertConfirmOpen.Set(false)
				})
				destructiveButton(p.tr("撤销", "Revert"), func() {
					fs.revertConfirmOpen.Set(false)
					cur := fs.tabByPath(rel)
					if cur == nil || cur.saving.Peek() {
						return
					}
					revertFileTab(cur)
				}).Style(s.Height(btnH))
			})
		})
	})

	// Batch-close blocked tabs reason list dialog.
	myui.Dialog(fs.blockedCloseOpen, func(panel myui.Element) {
		blocked := fs.blockedCloseTabs.Peek()
		closedCount := fs.blockedCloseClosed.Peek()
		lang := p.panelTarget.lang
		title := p.tr("无法关闭的标签页", "Tabs that couldn't be closed")
		if closedCount > 0 {
			title = p.tr("部分标签页无法关闭", "Some tabs couldn't be closed")
		}
		var body string
		if lang == LangZH {
			if closedCount > 0 {
				body = fmt.Sprintf("已关闭 %d 个可安全关闭的标签页，以下 %d 个标签页已保留。点击条目可切换至对应文件处理：", closedCount, len(blocked))
			} else {
				body = fmt.Sprintf("以下 %d 个标签页无法关闭，已保留。点击条目可切换至对应文件处理：", len(blocked))
			}
		} else {
			keptNoun := "tabs"
			if len(blocked) == 1 {
				keptNoun = "tab"
			}
			if closedCount > 0 {
				closedNoun := "tabs"
				if closedCount == 1 {
					closedNoun = "tab"
				}
				body = fmt.Sprintf("Closed %d clean %s; kept the following %d %s. Click an item to switch to it:", closedCount, closedNoun, len(blocked), keptNoun)
			} else {
				body = fmt.Sprintf("The following %d %s couldn't be closed and were kept open. Click an item to switch to it:", len(blocked), keptNoun)
			}
		}
		btnH := pickerDimension(30, mobileTouchTarget)
		rowH := pickerDimension(42, 48)
		isCompact := myui.Untrack(compactPicker())
		styleDialogPanel(panel, 480, title).Children(func() {
			dialogTitle(title)
			myui.Text(body).Style(s.FontSize(13), s.TextColor(colTextSecondary))
			myui.ScrollView().Scrollbars(false).Style(s.Width(s.Fill), s.MaxHeight(240)).Children(func() {
				myui.Column().Style(
					s.Width(s.Fill), s.Radius(rheaRadiusPopover), s.Overflow(s.Clip),
					s.Background(colCanvasSubtle),
					s.BorderWidth(1), s.BorderColor(colHairline),
				).Children(func() {
					for i, item := range blocked {
						item := item
						base := path.Base(item.path)
						dir := path.Dir(item.path)
						if dir == "." {
							dir = ""
						}
						reasonText := blockedTabReasonCopy(item.reason, lang)
						borderBottom := float32(0)
						if i < len(blocked)-1 {
							borderBottom = 1
						}
						myui.Row().Style(
							s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8),
							s.Width(s.Fill), s.MinHeight(rowH), s.Padding(8, 12),
							s.BorderWidth(0, 0, borderBottom, 0), s.BorderColor(colHairline),
							s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
							s.Cursor(s.CursorPointer),
						).Focusable().Role(myui.RoleButton).Label(item.path + " · " + reasonText).Tooltip(item.path).OnClick(func() {
							fs.blockedCloseOpen.Set(false)
							activateTab(item.path, false)
						}).Children(func() {
							myui.Row().Style(s.Width(16), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
								switch item.reason {
								case tabBlockSaving:
									thinkingSpinnerSized(13)
								case tabBlockConflict:
									glyph(icAlert, 14, s.Palette.Warning)
								default:
									glyph(icFile, 14, colTextSecondary)
								}
							})
							if isCompact {
								myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
									myui.Text(base).Style(
										s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text),
										s.MaxLines(1), s.MinWidth(0),
									)
									if dir != "" {
										myui.Text(dir).Style(
											s.FontSize(11.5), s.TextColor(colTextTertiary),
											s.MaxLines(1), s.MinWidth(0),
										)
									}
								})
							} else {
								myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.Grow(1), s.MinWidth(0)).Children(func() {
									myui.Text(base).Style(
										s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text),
										s.MaxLines(1), s.NoShrink(true), s.MaxWidth(160),
									)
									if dir != "" {
										myui.Text(dir).Style(
											s.FontSize(11.5), s.TextColor(colTextTertiary),
											s.MaxLines(1), s.MinWidth(0), s.Shrink(1),
										)
									}
								})
							}
							switch item.reason {
							case tabBlockSaving:
								softStatusBadge(reasonText, nil, colTextSecondary, colSurfaceSubtle)
							default:
								softStatusBadge(reasonText, nil, s.Palette.Warning, colWarnWash)
							}
							glyph(icChevRight, 13, colTextTertiary)
						})
					}
				})
			})
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.End),
				s.Width(s.Fill), s.Padding(4, 0, 0, 0),
			).Children(func() {
				sizedActionBtn(p.tr("知道了", "Got it"), btnH, true, func() {
					fs.blockedCloseOpen.Set(false)
				})
			})
		})
	})
}
