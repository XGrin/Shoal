package ui

import (
	"fmt"
	"path"
	"path/filepath"

	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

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

func (p *workspacePanel) renderFileTabStatus(tab *openFileTab) {
	myui.Dynamic(func() {
		switch {
		case tab.saving.Get():
			thinkingSpinnerSized(11)
		case tab.diskConflict.Get():
			glyph(icAlert, 12, s.Palette.Warning)
		case tab.isDirty():
			myui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(s.Palette.Warning), s.NoShrink(true))
		case tab.readOnly.Get():
			glyph(icLock, 11, colTextTertiary)
		}
	})
}

func (p *workspacePanel) renderFileTabBar(
	fs *panelFilesState,
	showBack bool,
	activateTab func(string, bool),
	closeFileTab func(string),
	closeOtherTabs func(string),
	closeRightTabs func(string),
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
						for idx, tab := range tabs {
							idx := idx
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
								)
							})).Focusable().Role(myui.RoleTab).Label(displayName).Tooltip(tab.path).
								OnHover(func(in bool) { hovered.Set(in) }).
								OnClick(func() { activateTab(tab.path, true) }).
								PopoverMenu(func(m *myui.Menu) {
									styleActionMenu(m)
									curTabs := fs.tabs.Peek()
									hasOthers := len(curTabs) > 1
									hasRight := idx < len(curTabs)-1
									m.Item(p.tr("关闭", "Close")).Icon(sidebarIcons[icClose]).OnClick(func() { closeFileTab(tab.path) })
									m.Item(p.tr("关闭其他", "Close others")).Disabled(!hasOthers).OnClick(func() { closeOtherTabs(tab.path) })
									m.Item(p.tr("关闭右侧", "Close to the right")).Disabled(!hasRight).OnClick(func() { closeRightTabs(tab.path) })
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
									return s.Of(s.FontSize(12), s.FontWeight(w), s.TextColor(col), s.MaxLines(1), s.MinWidth(0), s.Shrink(1))
								}))
								p.renderFileTabStatus(tab)
								myui.Row().Style(s.Dynamic(func() s.Attr {
									op := float32(0)
									if hovered.Get() || isActive() || ctx.Preferences().NoHover {
										op = 1
									}
									return s.Of(
										s.Width(16), s.Height(16), s.Radius(rheaRadiusKeycap),
										s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
										s.Hover(s.Background(colBarHover)), s.Pressed(s.Background(colBarPressed)),
										s.Opacity(op), s.Cursor(s.CursorPointer),
									)
								})).Focusable().Role(myui.RoleButton).Label(p.tr("关闭 "+displayName, "Close "+displayName)).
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
				overflowAnchor = myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
					s.Height(chipH), s.Padding(0, 8), s.Gap(3), s.Radius(rheaRadiusControl), s.NoShrink(true),
					s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
					s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
					s.Cursor(s.CursorPointer),
				).Focusable().Role(myui.RoleButton).Label(p.tr("已打开的文件", "Open files")).OnClick(func() {
					fs.overflowOpen.Update(func(v bool) bool { return !v })
				})
				overflowAnchor.Children(func() {
					myui.Text(func() string { return fmt.Sprintf("%d", len(fs.tabs.Get())) }).Style(
						s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.NoWrap(true),
					)
					glyph(icChevDown, 11, colTextSecondary)
				})
			} else {
				overflowAnchor = iconBtn(icChevDown, p.tr("已打开的文件", "Open files"), func() {
					fs.overflowOpen.Update(func(v bool) bool { return !v })
				})
			}

			adaptivePicker(overflowAnchor, fs.overflowOpen, p.tr("已打开的文件", "Open files"), sheetList, func(panel myui.Element) {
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
										p.renderFileTabStatus(tab)
									})
								}
							})
						})
					})
					myui.Dynamic(func() {
						tabs := fs.tabs.Get()
						sel := fs.selected.Get()
						selIdx := -1
						for i, t := range tabs {
							if t.path == sel {
								selIdx = i
								break
							}
						}
						if selIdx < 0 || len(tabs) <= 1 {
							return
						}
						myui.Column().Style(
							s.Width(s.Fill), s.Padding(4), s.Gap(2),
							s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
						).Children(func() {
							gitMenuRow(icClose, p.tr("关闭其他", "Close others"), false, func() {
								fs.overflowOpen.Set(false)
								closeOtherTabs(sel)
							})
							if selIdx < len(tabs)-1 {
								gitMenuRow(icClose, p.tr("关闭右侧", "Close to the right"), false, func() {
									fs.overflowOpen.Set(false)
									closeRightTabs(sel)
								})
							}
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
	activateTab func(string, bool),
) {
	// Single-tab close confirmation dialog ("要保存吗").
	myui.Dialog(fs.closeConfirmOpen, func(panel myui.Element) {
		rel := fs.closeConfirmPath.Peek()
		tab := fs.tabByPath(rel)
		name := path.Base(rel)
		panel.Style(dialogSurface(380)).Children(func() {
			title := fmt.Sprintf(p.tr("要保存对“%s”的更改吗？", "Save changes to \"%s\"?"), name)
			body := fmt.Sprintf(p.tr("如果不保存，你在 %s 中的未保存修改将会丢失。", "Your unsaved changes in %s will be lost if you don't save."), rel)
			if tab != nil && tab.diskConflict.Peek() {
				body = fmt.Sprintf(p.tr("%s 在磁盘上也发生了更改。如果不保存，你的未保存修改将会丢失。", "%s also changed on disk. Your unsaved changes will be lost if you don't save."), rel)
			}
			myui.Text(title).Style(s.FontSize(15), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
			myui.Text(body).Style(s.FontSize(13), s.TextColor(colTextSecondary))
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
				s.Width(s.Fill), s.Padding(4, 0, 0, 0), s.Gap(8),
			).Children(func() {
				dontSave := myui.Row().Style(
					s.Height(30), s.Padding(0, 10), s.Radius(rheaRadiusControl),
					s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					s.Hover(s.Background(colDangerWash)), s.Pressed(s.Opacity(0.8)),
					s.Cursor(s.CursorPointer),
				).Focusable().Role(myui.RoleButton).Label(p.tr("不保存", "Don't Save")).OnClick(func() {
					fs.closeConfirmOpen.Set(false)
					fs.removeTabNow(rel)
				})
				dontSave.Children(func() {
					myui.Text(p.tr("不保存", "Don't Save")).Style(
						s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Danger), s.NoWrap(true),
					)
				})

				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
					sizedActionBtn(p.tr("取消", "Cancel"), 30, false, func() {
						fs.closeConfirmOpen.Set(false)
					})
					sizedActionBtn(p.tr("保存", "Save"), 30, true, func() {
						fs.closeConfirmOpen.Set(false)
						if tab != nil {
							saveFileTab(tab, false, func() {
								fs.removeTabNow(rel)
							})
						}
					})
				})
			})
		})
	})

	// Batch close blocked-reasons dialog ("以下 N 个标签页无法关闭").
	myui.Dialog(fs.batchBlockedOpen, func(panel myui.Element) {
		st := fs.batchBlocked.Peek()
		n := len(st.items)
		panel.Style(dialogSurface(420)).Children(func() {
			title := fmt.Sprintf(p.tr("以下 %d 个标签页无法关闭", "%d tabs couldn't be closed"), n)
			if n == 1 && p.panelTarget.lang == LangEN {
				title = "1 tab couldn't be closed"
			}
			var subtitle string
			if st.closedCount > 0 {
				subtitle = fmt.Sprintf(
					p.tr("其余 %d 个标签页已关闭。请先处理以下文件后再关闭：", "%s closed. Resolve these files first:"),
					st.closedCount,
				)
				if p.panelTarget.lang == LangEN {
					subtitle = fmt.Sprintf("%s closed. Resolve these files first:", gitPlural(st.closedCount, "other tab was", "other tabs were"))
				}
			} else {
				subtitle = p.tr("请先处理以下文件后再关闭：", "Resolve these files before closing:")
			}

			myui.Column().Style(s.Gap(4)).Children(func() {
				myui.Text(title).Style(s.FontSize(15), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
				myui.Text(subtitle).Style(s.FontSize(12.5), s.TextColor(colTextSecondary))
			})

			myui.Column().Style(groupCard()).Children(func() {
				for i, item := range st.items {
					item := item
					var borderBottom float32
					if i < len(st.items)-1 {
						borderBottom = 1
					}
					row := myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10),
						s.Width(s.Fill), s.Padding(10, 12),
						s.BorderWidth(0, 0, borderBottom, 0), s.BorderColor(colHairline),
						s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
						s.Cursor(s.CursorPointer),
					).Focusable().Role(myui.RoleButton).Label(item.path).OnClick(func() {
						fs.batchBlockedOpen.Set(false)
						activateTab(item.path, false)
					})
					row.Children(func() {
						glyph(icFile, 15, colTextSecondary)
						myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							myui.Text(path.Base(item.path)).Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.MaxLines(1))
							myui.Text(item.path).Style(s.Font("monospace"), s.FontSize(11), s.TextColor(colTextTertiary), s.MaxLines(1))
						})
						switch item.reason {
						case "saving":
							rheaPillBadge(p.tr("正在保存中", "Saving"), nil, colTextSecondary, colSurfaceSubtle, colHairline)
						case "conflict":
							rheaPillBadge(p.tr("存在磁盘冲突", "Disk conflict"), icAlert, s.Palette.Warning, colWarnWash, s.Palette.Warning.Alpha(0.25))
						default:
							rheaPillBadge(p.tr("有未保存更改", "Unsaved changes"), nil, s.Palette.Warning, colWarnWash, s.Palette.Warning.Alpha(0.25))
						}
						glyph(icChevRight, 12, colTextTertiary)
					})
				}
			})

			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.End),
				s.Width(s.Fill), s.Padding(4, 0, 0, 0), s.Gap(8),
			).Children(func() {
				if n > 0 {
					sizedActionBtn(p.tr("定位到首个文件", "Jump to first file"), 30, false, func() {
						fs.batchBlockedOpen.Set(false)
						activateTab(st.items[0].path, false)
					})
				}
				sizedActionBtn(p.tr("知道了", "Got it"), 30, true, func() {
					fs.batchBlockedOpen.Set(false)
				})
			})
		})
	})
}
