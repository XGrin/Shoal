package ui

import (
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func editorFindReplaceKeycap() string {
	if myui.Cmd == myui.Super {
		return "⌥⌘F"
	}
	return "Ctrl+H"
}

func editorGoToLineKeycap() string {
	if myui.Cmd == myui.Super {
		return "⌃G"
	}
	return "Ctrl+G"
}

func editorToggleFoldKeycap() string {
	if myui.Cmd == myui.Super {
		return "⌘K ⌘L"
	}
	return "Ctrl+K Ctrl+L"
}

func editorQuoteKeycap() string {
	if myui.Cmd == myui.Super {
		return "⇧⌘L"
	}
	return "Ctrl+Shift+L"
}

func editorIsReplaceShortcut(k myui.TextKey) bool {
	if myui.Cmd == myui.Super {
		return (k.Key == myui.KeyF && k.Mods == (myui.Cmd|myui.Alt)) ||
			(k.Key == myui.KeyH && k.Mods == (myui.Cmd|myui.Shift))
	}
	return k.Key == myui.KeyH && k.Mods == myui.Ctrl
}

func runFileEditorCommand(tab *openFileTab, cmd editor.Command) bool {
	if tab == nil || tab.preview == nil || tab.loading.Peek() || tab.errMsg.Peek() != "" {
		return false
	}
	switch cmd {
	case editor.Find, editor.FindReplace:
		if tab.closeGoTo != nil {
			tab.closeGoTo()
		}
		if cmd == editor.FindReplace && tab.readOnly.Peek() {
			cmd = editor.Find
		}
	case editor.GoToLine:
		if tab.closeFind != nil {
			tab.closeFind()
		}
	}
	return tab.preview.Run(cmd)
}

func (p *workspacePanel) editorFindStatusText(f *editor.FindBar) string {
	// Subscribe to Status/Query/Invalid so match count and current index stay reactive.
	_ = f.Status().Get()
	lang := p.App.lang.Get()
	if f.Invalid().Get() {
		return [2]string{"正则无效", "Invalid regex"}[lang]
	}
	if f.Query().Get() == "" {
		return ""
	}
	count, current := f.Matches()
	if count == 0 {
		return [2]string{"无结果", "No results"}[lang]
	}
	return fmt.Sprintf("%d/%d", current+1, count)
}

func editorFloatingCardStyle() s.Attr {
	return s.Of(
		s.Radius(rheaRadiusPopover),
		s.Overflow(s.Clip),
		s.Background(colSurfaceRaised),
		s.BorderWidth(1),
		s.BorderColor(colHairlineFirm),
		s.Shadow(colMenuShadow),
	)
}

func editorBarDivider() {
	myui.Box().Style(
		s.Width(1), s.Height(14), s.Background(colHairline),
		s.Margin(0, 2), s.NoShrink(true),
	)
}

func (p *workspacePanel) bindFileEditorBars(tab *openFileTab, preview *editor.State) {
	if preview == nil {
		return
	}

	preview.RenderFindBar = func(bar myui.Element, f *editor.FindBar) {
		tab.findBarGen++
		gen := tab.findBarGen
		tab.closeFind = f.Close
		myui.OnCleanup(func() {
			if tab.findBarGen == gen {
				tab.closeFind = nil
			}
		})
		bar.Label(func() string { return [2]string{"在文件中查找", "Find in file"}[p.App.lang.Get()] })

		compact := compactPicker()
		stacked := func() bool {
			return compact() || f.Size().Get() < 2
		}

		bar.Style(
			editorFloatingCardStyle(),
			s.Direction(s.Vertical),
			s.Padding(0),
			s.Gap(0),
			s.MaxWidth(s.Fill),
			s.MinWidth(0),
			s.Dynamic(func() s.Attr {
				if stacked() {
					return s.Width(s.Fill)
				}
				return s.Width(392)
			}),
		)

		var replaceInp *myui.TextInputElement

		renderToggle := func(sig *myui.Signal[bool], glyphText string, label func() string, touch bool) {
			w := float32(22)
			h := float32(22)
			fontSize := float32(11)
			if touch {
				w = mobileTouchTarget
				h = mobileTouchTarget
				fontSize = 12.5
			}
			myui.Row().Style(
				s.Align(s.Center), s.Justify(s.Center),
				s.MinWidth(w), s.Height(h), s.Padding(0, 4),
				s.Radius(rheaRadiusKeycap), s.NoShrink(true),
				s.Cursor(s.CursorPointer), colorMotion(),
				s.Dynamic(func() s.Attr {
					if sig.Get() {
						return s.Background(colRowSelected)
					}
					return s.Of(s.Background(s.Transparent), s.Hover(s.Background(colBarHover)), s.Pressed(s.Background(colBarPressed)))
				}),
			).Focusable().Role(myui.RoleButton).Checked(sig.Get).Label(label).Tooltip(label).OnClick(func() {
				sig.Set(!sig.Peek())
			}).Children(func() {
				myui.Text(glyphText).Style(s.Dynamic(func() s.Attr {
					col := colTextTertiary
					weight := s.Regular
					if sig.Get() {
						col = s.Palette.Text
						weight = s.Medium
					}
					return s.Of(s.Font("monospace"), s.FontSize(fontSize), s.FontWeight(weight), s.TextColor(col), s.NoWrap(true))
				}))
			})
		}

		renderNavBtn := func(ic *myui.SVG, label func() string, size float32, iconSize float32, onClick func()) {
			el := myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
				s.Width(size), s.Height(size), s.Radius(rheaRadiusKeycap), s.NoShrink(true),
				s.Hover(s.Background(colBarHover)), s.Pressed(s.Background(colBarPressed)),
				s.Cursor(s.CursorPointer),
			).Focusable().Role(myui.RoleButton).Label(label).Tooltip(label).OnClick(onClick)
			el.Children(func() {
				glyph(ic, iconSize, colTextSecondary)
			})
		}

		renderInlineAction := func(label string, height float32, secondary bool, onClick func()) {
			tier := buttonGhost
			if secondary {
				tier = buttonSecondary
			}
			b, _ := buttonBase(tier, label, height, onClick)
			b.Style(s.MinWidth(height), s.Padding(0, 8), s.Radius(rheaRadiusKeycap)).Children(func() {
				myui.Text(label).Style(buttonTextAttr(tier, 12))
			})
		}

		myui.DynamicOn(stacked, func(isStacked bool) {
			isTouch := myui.Untrack(compact)
			inputH := float32(26)
			navSize := float32(minTargetSize)
			navIcon := float32(13)
			actH := float32(compactControl)
			if isTouch {
				inputH = mobileTouchTarget
				navSize = mobileTouchTarget
				navIcon = 16
				actH = mobileTouchTarget
			}

			if isStacked {
				// Compact two-row unified card for narrow inspector panels (< 520 DIP) and mobile.
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4),
					s.Width(s.Fill), s.MinWidth(0),
					s.Padding(4, 6, 4, 10),
				).Children(func() {
					glyph(icSearch, 13.5, colTextTertiary)
					qIn := f.QueryInput(myui.TextInputBase(f.Query()).Placeholder(func() string {
						return [2]string{"查找…", "Find…"}[p.App.lang.Get()]
					}))
					qIn.OnTextKey(func(k myui.TextKey) bool {
						if qIn.Composing() {
							return false
						}
						if f.CanReplace() && editorIsReplaceShortcut(k) {
							f.Replacing().Set(true)
							return true
						}
						return false
					}).Label(func() string { return [2]string{"查找", "Find"}[p.App.lang.Get()] }).
						Style(
							s.Grow(1), s.MinWidth(48), s.Height(inputH),
							s.Padding(0, 2), s.BorderWidth(0), s.Background(s.Transparent),
							s.FontSize(12.5),
						)
					myui.Text(func() string { return p.editorFindStatusText(f) }).Role(myui.RoleStatus).Style(
						s.FontSize(11.5), s.NoWrap(true), s.NoShrink(true),
						s.Dynamic(func() s.Attr {
							if f.Invalid().Get() {
								return s.TextColor(s.Palette.Danger)
							}
							return s.TextColor(colTextTertiary)
						}),
					)
					editorBarDivider()
					renderNavBtn(icChevUp, func() string { return [2]string{"上一个匹配", "Previous match"}[p.App.lang.Get()] }, navSize, navIcon, f.Previous)
					renderNavBtn(icChevDown, func() string { return [2]string{"下一个匹配", "Next match"}[p.App.lang.Get()] }, navSize, navIcon, f.Next)
					renderNavBtn(icClose, func() string { return [2]string{"关闭查找", "Close find"}[p.App.lang.Get()] }, navSize, navIcon, f.Close)
				})

				// Row 2: quiet option bar on colCanvasSubtle.
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4),
					s.Width(s.Fill), s.MinWidth(0),
					s.Padding(4, 6, 4, 8),
					s.Background(colCanvasSubtle),
					s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
				).Children(func() {
					renderToggle(f.CaseSensitive(), "Aa", func() string { return [2]string{"区分大小写", "Match case"}[p.App.lang.Get()] }, isTouch)
					renderToggle(f.WholeWord(), "ab", func() string { return [2]string{"全词匹配", "Match whole word"}[p.App.lang.Get()] }, isTouch)
					renderToggle(f.Regexp(), ".*", func() string { return [2]string{"使用正则表达式", "Use regular expression"}[p.App.lang.Get()] }, isTouch)
					myui.Box().Style(s.Grow(1), s.MinWidth(0))
					if f.CanReplace() {
						myui.Show(f.Replacing().Get, func() {
							renderInlineAction(p.tr("收起替换", "Hide replace"), actH, false, func() {
								f.Replacing().Set(false)
							})
						}, func() {
							renderInlineAction(p.tr("替换…", "Replace…"), actH, false, func() {
								f.Replacing().Set(true)
							})
						})
					}
				})

				if f.CanReplace() {
					myui.Show(f.Replacing().Get, func() {
						myui.Row().Style(
							s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4),
							s.Width(s.Fill), s.MinWidth(0),
							s.Padding(4, 6, 4, 10),
							s.Background(colCanvasSubtle),
							s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
						).Children(func() {
							rIn := f.ReplacementInput(myui.TextInputBase(f.Replacement()).Placeholder(func() string {
								return [2]string{"替换为…", "Replace…"}[p.App.lang.Get()]
							}))
							rIn.Label(func() string { return [2]string{"替换内容", "Replace with"}[p.App.lang.Get()] }).
								Style(
									s.Grow(1), s.MinWidth(60), s.Height(inputH),
									s.Padding(0, 2), s.BorderWidth(0), s.Background(s.Transparent),
									s.FontSize(12.5),
								)
							replaceInp = rIn
							editorBarDivider()
							renderInlineAction(p.tr("替换", "Replace"), actH, false, f.Replace)
							renderInlineAction(p.tr("全部替换", "Replace all"), actH, true, f.ReplaceAll)
						})
					})
				}
				return
			}

			// Desktop wide layout: single unified sleek floating pill matching Shoal's find bar.
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(3),
				s.Width(s.Fill), s.MinWidth(0),
				s.Padding(5, 6, 5, 6),
			).Children(func() {
				if f.CanReplace() {
					toggleRep := myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
						s.Width(22), s.Height(22), s.Radius(rheaRadiusKeycap), s.NoShrink(true),
						s.Hover(s.Background(colBarHover)), s.Pressed(s.Background(colBarPressed)),
						s.Cursor(s.CursorPointer),
					).Focusable().Role(myui.RoleButton).
						Expanded(f.Replacing().Get).
						Label(func() string { return [2]string{"切换替换", "Toggle replace"}[p.App.lang.Get()] }).
						Tooltip(func() string { return [2]string{"切换替换", "Toggle replace"}[p.App.lang.Get()] }).
						OnClick(func() {
							f.Replacing().Set(!f.Replacing().Peek())
						})
					toggleRep.Children(func() {
						glyph(icChevRight, 12, colTextTertiary).Style(
							s.When(f.Replacing().Get, s.Rotate(90)),
							myui.Animate(&myui.Transition{Pose: true, Animation: myui.Animation{Duration: 120 * time.Millisecond, Ease: rheaEaseOut}}),
						)
					})
				} else {
					myui.Row().Style(s.Padding(0, 2, 0, 4), s.NoShrink(true)).Children(func() {
						glyph(icSearch, 13, colTextTertiary)
					})
				}

				qIn := f.QueryInput(myui.TextInputBase(f.Query()).Placeholder(func() string {
					return [2]string{"在文件中查找…", "Find in file…"}[p.App.lang.Get()]
				}))
				qIn.OnTextKey(func(k myui.TextKey) bool {
					if qIn.Composing() {
						return false
					}
					if f.CanReplace() && editorIsReplaceShortcut(k) {
						f.Replacing().Set(true)
						if replaceInp != nil && replaceInp.Valid() {
							replaceInp.Focus()
						}
						return true
					}
					return false
				}).Label(func() string { return [2]string{"查找", "Find"}[p.App.lang.Get()] }).
					Style(
						s.Grow(1), s.MinWidth(64), s.Height(24),
						s.Padding(0, 4), s.BorderWidth(0), s.Background(s.Transparent),
						s.FontSize(12.5),
					)

				myui.Text(func() string { return p.editorFindStatusText(f) }).Role(myui.RoleStatus).Style(
					s.FontSize(11.5), s.NoWrap(true), s.NoShrink(true),
					s.Dynamic(func() s.Attr {
						pad := s.Padding(0, 4)
						if p.editorFindStatusText(f) == "" {
							pad = s.Padding(0, 0)
						}
						col := colTextTertiary
						if f.Invalid().Get() {
							col = s.Palette.Danger
						}
						return s.Of(pad, s.TextColor(col))
					}),
				)

				editorBarDivider()
				renderToggle(f.CaseSensitive(), "Aa", func() string { return [2]string{"区分大小写", "Match case"}[p.App.lang.Get()] }, false)
				renderToggle(f.WholeWord(), "ab", func() string { return [2]string{"全词匹配", "Match whole word"}[p.App.lang.Get()] }, false)
				renderToggle(f.Regexp(), ".*", func() string { return [2]string{"使用正则表达式", "Use regular expression"}[p.App.lang.Get()] }, false)
				editorBarDivider()

				renderNavBtn(icChevUp, func() string { return [2]string{"上一个匹配", "Previous match"}[p.App.lang.Get()] }, navSize, navIcon, f.Previous)
				renderNavBtn(icChevDown, func() string { return [2]string{"下一个匹配", "Next match"}[p.App.lang.Get()] }, navSize, navIcon, f.Next)
				renderNavBtn(icClose, func() string { return [2]string{"关闭查找", "Close find"}[p.App.lang.Get()] }, navSize, navIcon, f.Close)
			})

			if f.CanReplace() {
				myui.Show(f.Replacing().Get, func() {
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4),
						s.Width(s.Fill), s.MinWidth(0),
						s.Padding(5, 6, 5, 31),
						s.Background(colCanvasSubtle),
						s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
					).Children(func() {
						rIn := f.ReplacementInput(myui.TextInputBase(f.Replacement()).Placeholder(func() string {
							return [2]string{"替换为…", "Replace…"}[p.App.lang.Get()]
						}))
						rIn.Label(func() string { return [2]string{"替换内容", "Replace with"}[p.App.lang.Get()] }).
							Style(
								s.Grow(1), s.MinWidth(80), s.Height(24),
								s.Padding(0, 4), s.BorderWidth(0), s.Background(s.Transparent),
								s.FontSize(12.5),
							)
						replaceInp = rIn
						editorBarDivider()
						renderInlineAction(p.tr("替换", "Replace"), actH, false, f.Replace)
						renderInlineAction(p.tr("全部替换", "Replace all"), actH, true, f.ReplaceAll)
					})
				})
			}
		})
	}

	preview.RenderGoToLine = func(bar myui.Element, g *editor.GoToLineBar) {
		tab.goToGen++
		gen := tab.goToGen
		tab.closeGoTo = g.Close
		myui.OnCleanup(func() {
			if tab.goToGen == gen {
				tab.closeGoTo = nil
			}
		})
		bar.Label(func() string { return [2]string{"跳转到行", "Go to line"}[p.App.lang.Get()] })
		compact := compactPicker()
		bar.Style(
			editorFloatingCardStyle(),
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
			s.Padding(5, 6, 5, 10), s.MaxWidth(s.Fill), s.MinWidth(0),
		)

		myui.DynamicOn(compact, func(isTouch bool) {
			inputH := float32(24)
			actH := float32(compactControl)
			closeSize := float32(minTargetSize)
			closeIcon := float32(13)
			if isTouch {
				inputH = mobileTouchTarget
				actH = mobileTouchTarget
				closeSize = mobileTouchTarget
				closeIcon = 16
			}
			lineCount := max(1, g.LineCount())

			glyph(icGoToLine, 13.5, colTextTertiary)
			g.Input(myui.TextInputBase(g.Text()).Placeholder(func() string {
				if p.App.lang.Get() == LangZH {
					return fmt.Sprintf("跳转到行 (1–%d)", lineCount)
				}
				return fmt.Sprintf("Go to line (1–%d)", lineCount)
			})).
				Label(func() string { return [2]string{"行号", "Line number"}[p.App.lang.Get()] }).
				Style(
					s.Width(148), s.MinWidth(96), s.Shrink(1), s.Height(inputH),
					s.Padding(0, 2), s.BorderWidth(0), s.Background(s.Transparent),
					s.Font("monospace"), s.FontSize(12.5),
				)
			editorBarDivider()
			goBtn, _ := buttonBase(buttonSecondary, p.tr("跳转", "Go"), actH, g.Go)
			goBtn.Style(s.Padding(0, 9), s.Radius(rheaRadiusKeycap)).Children(func() {
				myui.Text(p.tr("跳转", "Go")).Style(buttonTextAttr(buttonSecondary, 12))
			})
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
				s.Width(closeSize), s.Height(closeSize), s.Radius(rheaRadiusKeycap), s.NoShrink(true),
				s.Hover(s.Background(colBarHover)), s.Pressed(s.Background(colBarPressed)),
				s.Cursor(s.CursorPointer),
			).Focusable().Role(myui.RoleButton).
				Label(func() string { return [2]string{"关闭跳转到行", "Close go to line"}[p.App.lang.Get()] }).
				OnClick(g.Close).Children(func() {
				glyph(icClose, closeIcon, colTextSecondary)
			})
		})
	}
}

func (p *workspacePanel) renderFileMoreMenu(
	fs *panelFilesState,
	tab *openFileTab,
	mobile bool,
	loadFileTab func(*openFileTab, editor.Pos),
	checkTabsDisk func([]string),
	closeBatchTabs func(string, tabCloseMode),
) {
	ctx := myui.Current()
	moreLabel := p.tr("更多文件操作", "More file actions")
	reloadAction := func() {
		if tab.loading.Peek() {
			return
		}
		if tab.isDirtyPeek() {
			checkTabsDisk([]string{tab.path})
			return
		}
		loadFileTab(tab, tab.position.Peek())
	}
	toggleWrap := func() {
		on := !fs.wrap.Peek()
		fs.wrap.Set(on)
		for _, t := range fs.tabs.Peek() {
			if t.preview != nil {
				t.preview.SoftWrap = on
				t.preview.Refresh()
			}
		}
	}

	if !mobile {
		menuTriggerRow().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
			s.Width(toolbarControl), s.Height(toolbarControl), s.Radius(rheaRadiusControl), s.NoShrink(true),
			s.Hover(s.Background(colBarHover)), s.Pressed(s.Background(colBarPressed)),
			s.Cursor(s.CursorPointer),
		).Focusable().Role(myui.RoleButton).Label(moreLabel).Tooltip(moreLabel).
			PopoverMenuButton(func(m *myui.Menu) {
				styleActionMenu(m)
				tabsSnap := fs.tabs.Peek()
				ro := tab.readOnly.Peek()
				canOthers := hasBatchCloseTargets(tabsSnap, tab.path, tabCloseOthers)
				canRight := hasBatchCloseTargets(tabsSnap, tab.path, tabCloseRight)
				findKey := strings.ReplaceAll(p.effectiveShortcutKeycaps(shortcutFind), " ", "")

				// Group 1: Search & navigation
				m.Item(p.tr("查找", "Find")).Icon(sidebarIcons[icSearch]).Trailing(findKey).OnClick(func() {
					runFileEditorCommand(tab, editor.Find)
				})
				m.Item(p.tr("查找与替换", "Find and replace")).Icon(sidebarIcons[icSwapVert]).Trailing(editorFindReplaceKeycap()).Disabled(ro).OnClick(func() {
					runFileEditorCommand(tab, editor.FindReplace)
				})
				m.Item(p.tr("跳转到行…", "Go to line…")).Icon(sidebarIcons[icGoToLine]).Trailing(editorGoToLineKeycap()).OnClick(func() {
					runFileEditorCommand(tab, editor.GoToLine)
				})

				// Group 2: Code folding
				m.Separator()
				m.Item(p.tr("折叠 / 展开当前块", "Toggle fold")).Icon(sidebarIcons[icFoldToggle]).Trailing(editorToggleFoldKeycap()).OnClick(func() {
					runFileEditorCommand(tab, editor.ToggleFold)
				})
				m.Item(p.tr("全部折叠", "Fold all")).Icon(sidebarIcons[icFoldVertical]).OnClick(func() {
					runFileEditorCommand(tab, editor.FoldAll)
				})
				m.Item(p.tr("全部展开", "Unfold all")).Icon(sidebarIcons[icUnfoldVertical]).OnClick(func() {
					runFileEditorCommand(tab, editor.UnfoldAll)
				})

				// Group 3: View & file utilities (consolidated to keep toolbar uncluttered)
				m.Separator()
				focused := p.focusedConversationPeek()
				canQuote := focused != nil && !focused.activeSessionProjectRemovedPeek() && tab.preview != nil
				m.Item(p.tr("引用当前行或选区", "Quote line or selection")).Icon(sidebarIcons[icQuote]).Trailing(editorQuoteKeycap()).Disabled(!canQuote).OnClick(func() {
					if tab.preview == nil {
						return
					}
					if qsel, ok := extractEditorQuoteSelection(tab.preview, true); ok {
						p.openFileQuotePopup(tab.preview, tab.path, qsel, false)
					}
				})
				m.Item(p.tr("自动换行", "Wrap lines")).Icon(sidebarIcons[icGitWrap]).Checked(fs.wrap.Peek()).OnClick(toggleWrap)
				m.Item(p.tr("重新加载文件", "Reload file")).Icon(sidebarIcons[icRefresh]).Disabled(tab.loading.Peek()).OnClick(reloadAction)
				m.Item(p.tr("复制路径", "Copy path")).Icon(sidebarIcons[icCopy]).OnClick(func() {
					ctx.WriteClipboard(tab.path)
					p.notifyToast(p.tr("已复制路径", "Path copied"), "info")
				})
				if p.local && p.revealPath != nil && p.openPath != nil {
					abs := filepath.Join(p.dir, filepath.FromSlash(tab.path))
					m.Item(showInFileManagerLabel(p.panelTarget.lang)).Icon(sidebarIcons[icFolder]).OnClick(func() {
						p.revealPath(abs)
					})
					m.Item(p.tr("用默认应用打开", "Open with default app")).Icon(sidebarIcons[icExternal]).OnClick(func() {
						if err := p.openPath(abs); err != nil {
							slog.Warn("open file with default app failed", "file", tab.path, "error", err)
							p.notifyToast(formatOpenPathErr(stringsFor(p.panelTarget.lang), err), "error")
						}
					})
				}

				// Group 4: Batch tab management
				m.Separator()
				m.Item(p.tr("关闭其他标签页", "Close other tabs")).Icon(sidebarIcons[icCloseOthers]).Disabled(!canOthers).OnClick(func() {
					closeBatchTabs(tab.path, tabCloseOthers)
				})
				m.Item(p.tr("关闭右侧标签页", "Close tabs to the right")).Icon(sidebarIcons[icChevRight]).Disabled(!canRight).OnClick(func() {
					closeBatchTabs(tab.path, tabCloseRight)
				})
			}, myui.PopoverMenuButtonOptions{Placement: myui.Placement{Side: myui.SideBottom, Align: s.End, Offset: 4}}).
			Children(func() {
				glyph(icMoreHoriz, 15, colBarInk)
			})
		return
	}

	// Mobile: 44×44 touch target opening native bottom action sheet (matches Stitch Screen 3).
	mobileIconBtn(icMoreHoriz, moreLabel, func() {
		fs.moreSheetOpen.Set(true)
	})

	sheetTitle := p.tr("文件与标签页操作", "File & tab actions")
	pickerSheet(fs.moreSheetOpen, sheetTitle, sheetActions, p.panelTarget.lang, func(panel myui.Element) {
		runAndClose := func(fn func()) {
			fs.moreSheetOpen.Set(false)
			if fn != nil {
				fn()
			}
		}
		sectionTitle := func(text string) {
			myui.Text(text).Style(
				s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextTertiary),
				s.Padding(6, 4, 2, 4),
			)
		}
		sheetRow := func(icon *myui.SVG, label, trailing string, disabled bool, onClick func()) {
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10),
				s.Width(s.Fill), s.MinHeight(48), s.NoShrink(true),
				s.Padding(0, 12), s.Radius(rheaRadiusControl),
				s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
				s.Disabled(s.Opacity(0.42), s.Cursor(s.CursorDefault)),
				s.Cursor(s.CursorPointer),
			).Focusable().Role(myui.RoleButton).Label(label).Disabled(disabled).OnClick(func() {
				if disabled {
					return
				}
				runAndClose(onClick)
			}).Children(func() {
				if icon != nil {
					glyph(icon, 16, colTextSecondary)
				}
				myui.Text(label).Style(
					s.FontSize(15), s.TextColor(s.Palette.Text),
					s.Grow(1), s.MinWidth(0), s.MaxLines(1),
				)
				if trailing != "" {
					myui.Text(trailing).Style(
						s.FontSize(12.5), s.TextColor(colTextTertiary), s.NoWrap(true), s.NoShrink(true),
					)
				}
			})
		}

		panel.Style(s.Gap(6), s.Padding(0, 0, 12, 0)).Children(func() {
			myui.Row().Style(
				s.Width(s.Fill), s.Padding(0, 4, 8, 4),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
			).Children(func() {
				myui.Text(sheetTitle).Role(myui.RoleHeading).Level(2).Style(
					s.FontSize(16), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text),
				)
			})

			myui.Dynamic(func() {
				tabs := fs.tabs.Get()
				ro := tab.readOnly.Get()
				dirty := tab.isDirty()
				saving := tab.saving.Get()
				wrapping := fs.wrap.Get()
				othersCount := batchCloseTargetCount(tabs, tab.path, tabCloseOthers)
				rightCount := batchCloseTargetCount(tabs, tab.path, tabCloseRight)

				myui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
					sectionTitle(p.tr("编辑器操作", "Editor actions"))
					sheetRow(icSearch, p.tr("查找", "Find"), "", false, func() {
						runFileEditorCommand(tab, editor.Find)
					})
					sheetRow(icSwapVert, p.tr("查找与替换", "Find and replace"), func() string {
						if ro {
							return p.tr("只读", "Read-only")
						}
						return ""
					}(), ro, func() {
						runFileEditorCommand(tab, editor.FindReplace)
					})
					sheetRow(icGoToLine, p.tr("跳转到行…", "Go to line…"), "", false, func() {
						runFileEditorCommand(tab, editor.GoToLine)
					})
					sheetRow(icFoldToggle, p.tr("折叠 / 展开当前块", "Toggle fold"), "", false, func() {
						runFileEditorCommand(tab, editor.ToggleFold)
					})

					// Side-by-side Fold all / Unfold all Elevated Secondary buttons (≥ 44 DIP).
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8),
						s.Width(s.Fill), s.Padding(6, 4),
					).Children(func() {
						foldAllBtn, foldFg := buttonBase(buttonSecondary, p.tr("全部折叠", "Fold all"), mobileTouchTarget, func() {
							runAndClose(func() { runFileEditorCommand(tab, editor.FoldAll) })
						})
						foldAllBtn.Style(s.Grow(1), s.Gap(5)).Children(func() {
							glyph(icFoldVertical, 15, foldFg)
							myui.Text(p.tr("全部折叠", "Fold all")).Style(buttonTextAttr(buttonSecondary, 13))
						})

						unfoldAllBtn, unfoldFg := buttonBase(buttonSecondary, p.tr("全部展开", "Unfold all"), mobileTouchTarget, func() {
							runAndClose(func() { runFileEditorCommand(tab, editor.UnfoldAll) })
						})
						unfoldAllBtn.Style(s.Grow(1), s.Gap(5)).Children(func() {
							glyph(icUnfoldVertical, 15, unfoldFg)
							myui.Text(p.tr("全部展开", "Unfold all")).Style(buttonTextAttr(buttonSecondary, 13))
						})
					})

					myui.Divider()
					sectionTitle(p.tr("标签页管理", "Tab management"))
					othersHint := ""
					if othersCount > 0 {
						othersHint = p.tr("保留未保存项", fmt.Sprintf("%d tabs", othersCount))
					}
					sheetRow(icCloseOthers, p.tr("关闭其他标签页", "Close other tabs"), othersHint, othersCount == 0, func() {
						closeBatchTabs(tab.path, tabCloseOthers)
					})
					rightHint := ""
					if rightCount > 0 {
						if p.panelTarget.lang == LangZH {
							rightHint = fmt.Sprintf("%d 个标签", rightCount)
						} else if rightCount == 1 {
							rightHint = "1 tab"
						} else {
							rightHint = fmt.Sprintf("%d tabs", rightCount)
						}
					}
					sheetRow(icChevRight, p.tr("关闭右侧标签页", "Close tabs to the right"), rightHint, rightCount == 0, func() {
						closeBatchTabs(tab.path, tabCloseRight)
					})

					myui.Divider()
					sectionTitle(p.tr("文件操作", "File actions"))
					if !ro && dirty {
						sheetRow(icDiscard, p.tr("撤销改动", "Revert changes"), "", saving, func() {
							fs.revertConfirmPath.Set(tab.path)
							fs.revertConfirmOpen.Set(true)
						})
					}
					sheetRow(icRefresh, p.tr("重新加载文件", "Reload file"), "", tab.loading.Peek(), reloadAction)
					wrapHint := p.tr("关闭", "Off")
					if wrapping {
						wrapHint = p.tr("开启", "On")
					}
					sheetRow(icGitWrap, p.tr("自动换行", "Wrap lines"), wrapHint, false, toggleWrap)
					sheetRow(icCopy, p.tr("复制路径", "Copy path"), "", false, func() {
						ctx.WriteClipboard(tab.path)
						p.notifyToast(p.tr("已复制路径", "Path copied"), "info")
					})
				})
			})
		})
	})
}
