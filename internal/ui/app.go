package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

// View is the root MyGo UI entry passed to mygo.WindowOptions.Content and ui.NewTester.
func (a *App) View() {
	c := myui.Current()
	a.ctx = c
	for _, rt := range a.splitPanes {
		if rt != nil && rt.app != nil {
			rt.app.ctx = c
		}
	}

	c.SetThemes(a.light, a.dark)
	c.SetTooltipStyle(tooltipMotion())
	a.setupToastViewport()

	myui.Effect(func() {
		mode := a.themeMode.Get()
		if a.onThemeChange != nil {
			a.onThemeChange(mode)
		}
		switch mode {
		case ThemeLight:
			c.SetTheme(a.light)
		case ThemeDark:
			c.SetTheme(a.dark)
		default:
			c.SetTheme(nil)
		}
	})
	myui.Effect(func() {
		p := a.appPrefs.Get()
		if p.Zoom > 0 && c.Zoom() != p.Zoom {
			c.SetZoom(p.Zoom)
		}
		if p.ReduceMotion == "always" {
			c.SetMotion(myui.MotionReduced)
		} else {
			c.SetMotion(myui.MotionSystem)
		}
		if a.setAlwaysOnTopHook != nil {
			a.setAlwaysOnTopHook(p.AlwaysOnTop)
		}
	})

	a.watchConversationDraft()
	a.watchLinkedStatuses()
	a.watchGitJourneySync()
	a.watchSidebarJourneyProbes()
	myui.Watch(a.mobileSettings.Get, func(open, prev bool) {
		if prev && !open {
			a.stopShortcutRecording()
			a.mobileSettingsSection.Set(mobileSettingsIndex)
			a.settingsSearch.Set("")
			a.acknowledgeActiveSessionError()
			a.markVisibleSessionRead()
		}
	})
	winActive, winHidden := c.WindowActive(), c.WindowHidden()
	winWatchReady := false
	myui.Watch(func() bool { return winActive.Get() && !winHidden.Get() }, func(on, prev bool) {
		if !winWatchReady {
			winWatchReady = true
			return
		}
		if on && !prev {
			a.markVisibleSessionRead()
		}
	})

	a.unsubEvt = a.client.Subscribe(func(ev client.Event) {
		c.Post(func() { a.applyEvent(ev) })
	})
	c.Post(a.catchUpWithClient)
	a.sidebarSaved = a.sidebarPrefs.Peek()
	myui.Watch(func() string { return a.settingsTargetHost().ID }, func(_, previous string) {
		if previous != "" && a.configProviderID.Peek() != "" {
			a.closeProviderConfig()
		}
		if a.organizations != nil {
			a.projectOrganizations()
		}
	})
	myui.OnCleanup(func() {
		a.compose.cancelAllRefills()
		a.cancelFindIndex()
		a.persistSplitLayout()
		a.closeAllSplitPanes()
		a.closeAllPanelSessions()
		a.flushOrganizations()
		a.flushSidebar()
		a.flushLastSession()
		if a.setKeepAwake != nil && a.keepAwakeActive {
			a.keepAwakeActive = false
			a.setKeepAwake(false)
		}
		if a.unsubEvt != nil {
			a.unsubEvt()
			a.unsubEvt = nil
		}
	})

	// The Engine can finish connecting between NewApp's snapshot and View.
	// Subscribe first, then reconcile in the event queue, where signal writes belong.
	c.Post(func() {
		before := make(map[string]client.ConnState)
		for _, h := range a.hosts.Peek() {
			before[h.ID] = h.ConnState
		}
		for _, h := range a.client.Hosts() {
			a.syncOrganization(h)
			if prev, ok := before[h.ID]; !ok || prev != h.ConnState {
				a.applyEvent(client.Event{Kind: client.EventHostChanged, HostID: h.ID, Host: &h})
			}
		}
		a.markVisibleRead(a.activeKey.Peek(), a.activeSeq)
		a.markVisibleSessionRead()
	})

	winSize := c.Size()
	modeMemo := myui.NewMemo(func() layoutMode {
		return classifyWidth(winSize.Get().Width)
	})
	modeWatchReady := false
	myui.Watch(modeMemo.Get, func(mode, prev layoutMode) {
		if !modeWatchReady {
			modeWatchReady = true
			return
		}
		if mode == layoutMobile {
			a.closeFindBar(false)
			if lane := a.visibleLane; lane != nil {
				lane.closeFindBar(false)
			}
			if a.settingsOpen.Peek() {
				a.settingsOpen.Set(false)
				a.mobileSettingsSection.Set(a.settingsSection.Peek())
				a.mobileSettings.Set(true)
			}
		} else if prev == layoutMobile && a.mobileSettings.Peek() {
			if sec := a.mobileSettingsSection.Peek(); sec >= 0 {
				a.settingsSection.Set(sec)
			}
			a.settingsOpen.Set(true)
			a.mobileSettings.Set(false)
		}
	})

	root := myui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(colShellBg),
	)

	root.Children(func() {
		// Window-level shortcuts work even when no element currently holds focus.
		a.bindShortcut(shortcutToggleSidebar, func() {
			a.sidebarOpen.Update(func(v bool) bool { return !v })
		})
		a.bindShortcut(shortcutToggleInspector, func() {
			a.toggleInspector(modeMemo.Peek())
		})
		a.bindShortcut(shortcutSettings, func() {
			if a.settingsOpen.Peek() || a.mobileSettings.Peek() {
				a.leaveSettings()
			} else {
				a.visitSettings(mobileSettingsIndex)
			}
		})
		a.bindShortcut(shortcutOverview, func() {
			if a.overviewOpen.Peek() && !a.settingsOpen.Peek() {
				a.leaveOverview()
			} else {
				a.visitOverview()
			}
		})
		a.bindShortcut(shortcutNewSession, func() {
			a.newSessionInFocusedPane(modeMemo.Peek() == layoutMobile)
		})
		a.bindShortcut(shortcutAddProject, func() {
			a.openProjectPicker("", true, modeMemo.Peek() == layoutMobile)
		})
		a.bindShortcut(shortcutSearch, func() {
			a.openSearchPalette()
		})
		a.bindShortcut(shortcutFind, func() {
			if modeMemo.Peek() == layoutMobile {
				return
			}
			a.handleFindShortcut()
		})
		a.bindShortcut(shortcutSaveFile, func() {
			a.saveActiveWorkspaceFile()
		})
		// Desktop split-pane shortcuts: split right, split below,
		// close focused pane when >1 pane open, Cmd+1..Cmd+9 (focus pane by index).
		a.bindShortcut(shortcutSplitRight, func() {
			if modeMemo.Peek() != layoutDesktop {
				return
			}
			a.splitFocusedPane(client.SplitRow)
		})
		a.bindShortcut(shortcutSplitBelow, func() {
			if modeMemo.Peek() != layoutDesktop {
				return
			}
			a.splitFocusedPane(client.SplitCol)
		})
		a.bindShortcut(shortcutCloseSplitPane, func() {
			if modeMemo.Peek() != layoutDesktop {
				return
			}
			a.closeFocusedSplitPane()
		})
		for idx, k := range []myui.Key{
			myui.Key1, myui.Key2, myui.Key3,
			myui.Key4, myui.Key5, myui.Key6,
			myui.Key7, myui.Key8, myui.Key9,
		} {
			paneIdx := idx + 1
			myui.Shortcut(myui.Cmd, k, func() {
				if modeMemo.Peek() != layoutDesktop || a.shortcutBlockedByOverlay(shortcutBlockAllOverlays) {
					return
				}
				a.focusSplitPaneByIndex(paneIdx)
			})
		}
		approveGlobal := func(allow bool) {
			if a.inspectorOpen.Peek() {
				if a.inspectorExpanded.Peek() {
					if lane := a.visibleLane; lane != nil {
						lane.approveAction(allow)
					}
					return
				}
				if lane := a.visibleLane; lane != nil && lane.lanePane.Valid() && myui.Untrack(lane.lanePane.FocusWithin) {
					lane.approveAction(allow)
					return
				}
				if !a.mainPane.Valid() || !myui.Untrack(a.mainPane.FocusWithin) {
					return
				}
			}
			if modeMemo.Peek() == layoutMobile && !strings.HasPrefix(a.router.Path(), "/session/") {
				return
			}
			a.focusedConversationPeek().approveAction(allow)
		}
		a.bindShortcut(shortcutApproveAction, func() {
			if !c.ShortcutRepeated() {
				approveGlobal(true)
			}
		})
		a.bindShortcut(shortcutDenyAction, func() {
			if !c.ShortcutRepeated() {
				approveGlobal(false)
			}
		})

		myui.Dynamic(func() {
			switch modeMemo.Get() {
			case layoutDesktop:
				a.desktopLayout()
			case layoutTablet:
				a.tabletLayout()
			default:
				a.mobileLayout()
			}
		})

		a.paletteOverlay()
	})

	a.hostDialogs()
	a.projectIconDialog()

	pickerSheet(a.mobileInspector, "Workspace inspector", sheetInspector, func(myui.Element) {
		a.bindShortcut(shortcutSaveFile, func() {
			a.saveActiveWorkspaceFile()
		})
		a.inspectorView()
	})
	pickerSheetWithDismiss(a.mobileSettings, a.strPeek().Settings, sheetList, func() bool {
		if !a.isInWorktreeSettings() {
			return true
		}
		return a.worktreeProjectGuard.guardLeave(func() {
			a.leaveSettings()
		})
	}, func(panel myui.Element) {
		a.bindShortcut(shortcutSettings, func() {
			a.leaveSettings()
		})
		panel.Style(s.Padding(4, 4, 20, 4))
		a.mobileSettingsContent()
	})
	a.mobileViewOptionsSheet()
	a.webLinkDialog()
	a.sessionActionDialogs()
	a.worktreeProjectDiscardDialog()
}

// setupToastViewport installs a restrained native floating toast layer anchored at the
// bottom-right corner so transient errors and action feedback never inject full-width alert cards.
func (a *App) setupToastViewport() {
	myui.ToastViewportBase(func(v myui.Element) {
		v.Style(
			s.Position(s.Absolute), s.Bottom(16), s.Right(16),
			s.Gap(8), s.Align(s.End), s.MaxWidth(360),
		)
	}, func(t myui.ToastParts) {
		dotCol := colTextSecondary
		switch t.Type {
		case "error":
			dotCol = s.Palette.Danger
		case "warning":
			dotCol = s.Palette.Warning
		case "success":
			dotCol = s.Palette.Success
		}
		t.Root.Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(9),
			s.Padding(10, 14), s.Radius(rheaRadiusPopover), s.MaxWidth(360),
			s.Background(colSurfaceRaised),
			s.BorderWidth(1), s.BorderColor(colHairlineFirm),
			s.Shadow(colMenuShadow),
			toastMotion(),
		)
		statusDot(dotCol, 6.5)
		myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			myui.Text(t.Title).Style(
				s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text),
			)
			if t.Description != "" {
				myui.Text(t.Description).Style(
					s.FontSize(11.5), s.TextColor(colTextSecondary),
				)
			}
		})
		if t.Action != "" {
			t.ActionButton().Style(
				s.Padding(4, 9), s.Radius(rheaRadiusControl),
				s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colControlBorder),
				s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer), s.NoShrink(true),
			).Children(func() {
				myui.Text(t.Action).Style(s.FontSize(11.5), s.FontWeight(s.Medium))
			})
		}
		t.CloseButton().Label("Dismiss notice").Style(
			s.Width(22), s.Height(22), s.Radius(rheaRadiusKeycap),
			s.Align(s.Center), s.Justify(s.Center),
			s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer), s.NoShrink(true),
		).Children(func() {
			glyph(icClose, 11.5, colTextTertiary)
		})
	})
}

// desktopTitleBar draws the single unified Zeron-style top bar shared by macOS traffic lights,
// Windows/Linux window buttons, sidebar toggle, subtle session context, and inspector toggle.
func (a *App) desktopTitleBar(mode layoutMode, rail *myui.Animated) {
	bar := a.ctx.TitleBar()
	leftInset := func() float32 {
		if x := bar.Get().Left; x >= 12 {
			return x + 8
		}
		return 12
	}
	myui.Row().DragWindow().Style(s.Dynamic(func() s.Attr {
		b := bar.Get()
		h := b.Height
		if h < 35 {
			h = 35
		}
		padL := leftInset()
		padR := b.Right
		if padR < 10 {
			padR = 10
		} else {
			padR += 8
		}
		return s.Of(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.Width(s.Fill), s.Height(h), s.Padding(0, padR, 0, padL), s.Gap(10),
			s.NoShrink(true),
		)
	})).Children(func() {
		// Left: sidebar toggle + subtle active context
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.MinWidth(0), s.Grow(1)).Children(func() {
			myui.Row().Style(s.Align(s.Center), s.Gap(8), s.NoShrink(true), s.MinWidth(func() float32 {
				return max(0, frameInset+rail.Get()+sidebarDividerWidth-leftInset()-8)
			})).Children(func() {
				iconBtn(icPanelLeft, func() string { return a.str().SidebarToggle }, func() {
					if a.settingsOpen.Peek() {
						a.leaveSettings()
						return
					}
					a.sidebarOpen.Update(func(v bool) bool { return !v })
				})

				a.navigationButtons()
				myui.Show(func() bool { return !a.settingsOpen.Get() }, a.sidebarControls)
			})
			myui.Dynamic(func() {
				cp := a.str()
				if a.settingsOpen.Get() {
					myui.Text(cp.Settings).Style(
						s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(colTextSecondary),
					)
					return
				}
				if a.overviewOpen.Get() {
					myui.Text(overviewTitleCopy[a.lang.Get()]).Style(
						s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text),
					)
					return
				}
				focused := a.focusedConversation()
				sess := focused.activeSess.Get()
				if sess.ID == "" {
					return
				}
				myui.Text(displaySessionTitle(cp, sess.Title)).Style(
					s.FontSize(12.5), s.FontWeight(s.Medium), s.MaxLines(1), s.MinWidth(0), s.Shrink(1),
				)
				a.githubTitleLinks(sess, mode)
				a.gitJourneyTitlePill(sess, mode)
			})
		})

		// Right: diff count pill + inspector panel controls
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
			myui.Show(func() bool { return !a.settingsOpen.Get() && a.overviewOpen.Get() }, func() {
				myui.Dynamic(func() {
					n := a.overviewPendingCount()
					if n <= 0 {
						return
					}
					rheaPillBadge(fmt.Sprintf(overviewPendingPillFmt[a.lang.Get()], n), nil, colTextSecondary, colSurfaceSubtle, colHairline)
				})
			})
			myui.Show(func() bool {
				return !a.settingsOpen.Get() && !a.overviewOpen.Get() && len(a.focusedConversation().diffs.Get()) > 0
			}, func() {
				diffLabel := func() string {
					return diffBadgeLabel(a.lang.Get(), len(a.focusedConversation().diffs.Get()))
				}
				rheaPillBadge(func() string {
					return fmt.Sprintf("%d", len(a.focusedConversation().diffs.Get()))
				}, nil, colTextSecondary, colSurfaceSubtle, colHairline).
					Style(
						s.Hover(s.Background(colRowHover)),
						s.Pressed(s.Background(colBarPressed)),
						s.Cursor(s.CursorPointer),
					).
					Focusable().
					Role(myui.RoleButton).
					Label(diffLabel).
					Tooltip(diffLabel).
					OnClick(func() { a.openDiffInspector(mode) })
			})
			myui.Show(func() bool {
				return !a.settingsOpen.Get() && !a.overviewOpen.Get() && len(a.focusedConversation().rows.Get()) > 0
			}, func() {
				isOpen := func() bool { return a.focusedConversation().find.open.Get() }
				iconBtn(icSearch, func() string { return findTitleCopy[a.lang.Get()] }, func() {
					a.focusedConversationPeek().openFindBar()
				}).Style(s.When(isOpen, s.Background(colRowSelected), s.BorderWidth(1), s.BorderColor(colControlBorder)))
			})
			if mode == layoutDesktop {
				myui.Show(func() bool { return !a.settingsOpen.Get() && !a.overviewOpen.Get() }, func() {
					atLimit := func() bool {
						return a.splitRoot != nil && splitLeafCount(a.splitRoot.Get()) >= maxSplitPanes
					}
					splitTitleBarBtn := func(ic *myui.SVG, label func() string, axis client.SplitAxis) {
						el := iconButtonBase(label, func() {
							a.splitFocusedPane(axis)
						}).Disabled(atLimit).Style(s.When(atLimit, s.Opacity(0.45), s.Cursor(s.CursorDefault)))
						el.Children(func() {
							glyph(ic, 15, colBarInk).Style(s.When(atLimit, s.TextColor(colTextTertiary)))
						})
					}
					splitTitleBarBtn(icSplitRight, func() string { return splitRightActionCopy[a.lang.Get()] }, client.SplitRow)
					splitTitleBarBtn(icSplitDown, func() string { return splitBelowActionCopy[a.lang.Get()] }, client.SplitCol)
				})
				myui.Show(func() bool { return a.inspectorOpen.Get() && !a.settingsOpen.Get() && !a.overviewOpen.Get() }, a.panelResizeButton)
			}
			iconBtn(icPanelRight, func() string { return a.str().InspectorToggle }, func() {
				if a.settingsOpen.Peek() {
					if a.isInWorktreeSettings() && !a.shellApp().worktreeProjectGuard.guardLeave(func() {
						a.leaveSettings()
						a.toggleInspector(mode)
					}) {
						return
					}
					a.leaveSettings()
				}
				if a.overviewOpen.Peek() {
					a.toggleOverviewContextDrawer()
					return
				}
				a.toggleInspector(mode)
			})
		})
	})
}

func diffBadgeLabel(lang Lang, count int) string {
	if lang == LangZH {
		return fmt.Sprintf("%d 个变更文件", count)
	}
	if count == 1 {
		return "1 changed file"
	}
	return fmt.Sprintf("%d changed files", count)
}

func (a *App) openDiffInspector(mode layoutMode) {
	a.inspectorTab.Set(0)
	if _, ok := a.client.(repositoryClient); ok {
		target := myui.Untrack(a.currentPanelTarget)
		a.panelSessionFor(target.scopeKey()).openChangesTab(target.lang)
	}
	a.showInspector(mode)
}

func (a *App) closeInspector() {
	shell := a.shellApp()
	shell.inspectorExpanded.Set(false)
	shell.inspectorOpen.Set(false)
	shell.mobileInspector.Set(false)
}

func (a *App) toggleInspector(mode layoutMode) {
	if mode == layoutDesktop {
		if a.inspectorOpen.Peek() {
			a.inspectorExpanded.Set(false)
			a.inspectorOpen.Set(false)
		} else {
			a.inspectorOpen.Set(true)
		}
		return
	}
	a.mobileInspector.Update(func(v bool) bool { return !v })
}

// The footer already pads its controls. Let the frame use part of the
// home-indicator inset on wide screens, keeping the keyboard inset intact.
func (a *App) frameInsets() s.Attr {
	safe := a.ctx.SafeArea()
	return s.Dynamic(func() s.Attr {
		bottom := safe.Get().Bottom
		if bottom > 8 && bottom <= 24 {
			return s.Of(s.Padding(0, frameInset, frameInset, frameInset), s.MarginBottom(8-bottom))
		}
		return s.Padding(0, frameInset, frameInset, frameInset)
	})
}

func (a *App) desktopLayout() {
	myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(colShellBg)).Children(func() {
		rail := myui.NewAnimated(0, sidebarSlide)
		a.desktopTitleBar(layoutDesktop, rail)

		myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), a.frameInsets()).Children(func() {
			myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).
				Hidden(a.settingsOpen.Get).
				Children(func() {
					a.sidebarShell(rail, 210, 320, 480, func() {
						a.desktopMainAndPanel()
					})
				})
			myui.Show(a.settingsOpen.Get, func() { a.desktopSettingsView(210, 320, 480) })
		})
	})
}

const (
	frameInset          float32 = 6
	sidebarDefaultWidth float32 = 268
	sidebarDividerWidth float32 = 6
	panelDefaultWidth   float32 = 380
	panelMinWidth       float32 = 320
	panelMainMinWidth   float32 = 360
	panelDividerWidth   float32 = 6
)

func clampSidebarWidth(w, rowW, minW, maxW, mainMinW float32) float32 {
	if w < minW {
		w = minW
	}
	if w > maxW {
		w = maxW
	}
	if rowW > 0 {
		avail := rowW - mainMinW - sidebarDividerWidth
		if avail < minW {
			avail = minW
		}
		if w > avail {
			w = avail
		}
	}
	return w
}

var sidebarSlide = myui.Animation{Duration: 220 * time.Millisecond, Ease: myui.CubicBezier(0.22, 1, 0.36, 1)}

// sidebarShell keeps the main conversation and right workspace panel mounted across
// sidebar toggles, smoothly sliding the left sidebar rail in/out without tearing down
// or flashing the main transcript, composer, or open panel tabs.
func (a *App) sidebarShell(sideAnim *myui.Animated, minW, maxW, mainMinW float32, mainContent func()) {
	type sidebarInput struct {
		open, dragging bool
		userW, rowW    float32
	}
	dragging := myui.NewSignal(false)
	shellRow := myui.Row().Style(
		s.Direction(s.Horizontal), s.Width(s.Fill), s.Height(s.Fill),
		s.MinWidth(0), s.MinHeight(0),
	)
	rowSize := shellRow.Size()

	myui.Watch(func() sidebarInput {
		return sidebarInput{
			open:     a.sidebarOpen.Get(),
			dragging: dragging.Get(),
			userW:    a.sidebarWidth.Get(),
			rowW:     rowSize.Get().Width,
		}
	}, func(cur, prev sidebarInput) {
		if !cur.open && prev.open {
			dragging.Set(false)
			a.clearSessionRename(client.SessionKey{})
			a.sectionEditing.Set(client.SidebarGroupKey{})
		}
		var target float32
		if cur.open {
			target = clampSidebarWidth(cur.userW, cur.rowW, minW, maxW, mainMinW)
		}
		if cur.open != prev.open && !cur.dragging && cur.rowW > 0 {
			sideAnim.Animate(target, sidebarSlide)
		} else {
			sideAnim.Jump(target)
		}
	})

	shellRow.Children(func() {
		// Left sidebar rail: smoothly slides open/closed while keeping inner content at target width.
		myui.Column().Style(
			s.Width(func() float32 { return max(0, sideAnim.Get()) }),
			s.NoShrink(true), s.Height(s.Fill), s.Overflow(s.Clip),
		).IgnoreInput(func() bool { return !a.sidebarOpen.Get() }).
			AccessHidden(func() bool { return !a.sidebarOpen.Get() }).
			Children(func() {
				myui.Show(func() bool { return a.sidebarOpen.Get() || sideAnim.Get() > 0.5 }, func() {
					myui.Column().Style(
						s.Width(func() float32 {
							return clampSidebarWidth(a.sidebarWidth.Get(), rowSize.Get().Width, minW, maxW, mainMinW)
						}),
						s.NoShrink(true), s.Height(s.Fill),
					).Children(func() {
						a.desktopSidebar()
					})
				})
			})

		// Interactive drag divider between sidebar and main content (hidden when sidebar is closed).
		a.sidebarDivider(shellRow, minW, maxW, mainMinW, func() bool {
			return a.sidebarOpen.Get() && sideAnim.Get() > 1
		}, dragging)

		// Persistent main area (never unmounted or rebuilt when toggling sidebar).
		myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(mainContent)
	})
}

func (a *App) sidebarDivider(shellRow myui.Element, minW, maxW, mainMinW float32, visible func() bool, dragging *myui.Signal[bool]) {
	divHovered := myui.NewSignal(false)
	isVisible := func() bool {
		return visible == nil || visible()
	}
	var dragStartX, dragStartW float32
	divider := myui.Row().Style(
		s.Width(sidebarDividerWidth), s.Height(s.Fill), s.NoShrink(true),
		s.Align(s.Center), s.Justify(s.Center),
		s.Cursor(s.CursorResizeEW),
	).Hidden(func() bool { return !isVisible() }).
		Focusable().Role(myui.RoleSplitter).
		Label(func() string { return [2]string{"调整侧栏宽度", "Resize sidebar"}[a.lang.Get()] }).
		OnHover(func(in bool) {
			divHovered.Set(in)
		}).
		OnKey(func(ev myui.KeyEvent) bool {
			if !myui.Untrack(isVisible) {
				return false
			}
			const step float32 = 16
			rowW := shellRow.LayoutBounds().W
			cur := clampSidebarWidth(a.sidebarWidth.Peek(), rowW, minW, maxW, mainMinW)
			switch ev.Key {
			case myui.KeyLeft:
				a.sidebarWidth.Set(clampSidebarWidth(cur-step, rowW, minW, maxW, mainMinW))
				return true
			case myui.KeyRight:
				a.sidebarWidth.Set(clampSidebarWidth(cur+step, rowW, minW, maxW, mainMinW))
				return true
			case myui.KeyHome:
				a.sidebarWidth.Set(clampSidebarWidth(minW, rowW, minW, maxW, mainMinW))
				return true
			case myui.KeyEnd:
				a.sidebarWidth.Set(clampSidebarWidth(maxW, rowW, minW, maxW, mainMinW))
				return true
			case myui.KeyEnter:
				a.sidebarWidth.Set(clampSidebarWidth(sidebarDefaultWidth, rowW, minW, maxW, mainMinW))
				return true
			}
			return false
		}).
		OnPointer(func(ev myui.PointerEvent) {
			switch ev.Kind {
			case myui.PointerPress:
				if ev.Button != 0 || !myui.Untrack(isVisible) {
					return
				}
				if ev.Clicks >= 2 {
					a.sidebarWidth.Set(clampSidebarWidth(sidebarDefaultWidth, shellRow.LayoutBounds().W, minW, maxW, mainMinW))
					return
				}
				dragStartX = ev.Window.X
				dragStartW = clampSidebarWidth(a.sidebarWidth.Peek(), shellRow.LayoutBounds().W, minW, maxW, mainMinW)
				dragging.Set(true)
			case myui.PointerMove:
				if !dragging.Peek() || !myui.Untrack(isVisible) {
					return
				}
				next := clampSidebarWidth(dragStartW+(ev.Window.X-dragStartX), shellRow.LayoutBounds().W, minW, maxW, mainMinW)
				a.sidebarWidth.Set(next)
			case myui.PointerRelease, myui.PointerCancel:
				if dragging.Peek() {
					dragging.Set(false)
				}
			}
		})
	divider.Children(func() {
		myui.Box().Style(splitterHandleMotion(), s.Dynamic(func() s.Attr {
			if dragging.Get() {
				return s.Of(s.Width(2), s.Height(48), s.Radius(1), s.Background(s.Palette.Accent))
			}
			if divHovered.Get() {
				return s.Of(s.Width(2), s.Height(40), s.Radius(1), s.Background(colHairlineFirm))
			}
			return s.Of(s.Width(0), s.Height(0))
		}))
	})
}

func clampPanelWidth(w, rowW float32) float32 {
	if w < panelMinWidth {
		w = panelMinWidth
	}
	if rowW > 0 {
		maxW := rowW - panelMainMinWidth - panelDividerWidth
		if maxW < panelMinWidth {
			maxW = panelMinWidth
		}
		if w > maxW {
			w = maxW
		}
	}
	return w
}

func (a *App) desktopMainAndPanel() {
	type layoutInput struct {
		open, expanded, dragging bool
		userW, rowW              float32
	}
	slideAnim := myui.Animation{Duration: 220 * time.Millisecond, Ease: myui.CubicBezier(0.22, 1, 0.36, 1)}
	dragging := myui.NewSignal(false)
	divHovered := myui.NewSignal(false)

	var initW float32
	if a.inspectorOpen.Peek() {
		initW = clampPanelWidth(a.inspectorWidth.Peek(), 0)
	}
	panelAnim := myui.NewAnimated(initW, slideAnim)

	contentRow := myui.Row().Style(
		s.Direction(s.Horizontal), s.Width(s.Fill), s.Height(s.Fill),
		s.MinWidth(0), s.MinHeight(0),
	)
	rowSize := contentRow.Size()

	myui.Watch(func() layoutInput {
		panelOpen := a.inspectorOpen.Get()
		panelExpanded := a.inspectorExpanded.Get()
		if a.overviewOpen.Get() {
			panelOpen = a.overview.drawerOpen.Get()
			panelExpanded = false
		}
		return layoutInput{
			open:     panelOpen,
			expanded: panelExpanded,
			dragging: dragging.Get(),
			userW:    a.inspectorWidth.Get(),
			rowW:     rowSize.Get().Width,
		}
	}, func(cur, prev layoutInput) {
		var target float32
		if cur.open {
			if cur.expanded {
				if cur.rowW > 0 {
					target = cur.rowW
				} else {
					target = 960
				}
			} else {
				target = clampPanelWidth(cur.userW, cur.rowW)
			}
		}
		toggled := cur.open != prev.open || cur.expanded != prev.expanded
		if toggled && !cur.dragging && cur.rowW > 0 {
			panelAnim.Animate(target, slideAnim)
		} else {
			panelAnim.Jump(target)
		}
	})

	var dragStartX, dragStartW float32
	contentRow.Children(func() {
		// Animate the clipping viewport while keeping Markdown at its split width.
		a.mainPane = myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Overflow(s.Clip)).IgnoreInput(func() bool {
			return !a.overviewOpen.Get() && a.inspectorExpanded.Get()
		}).AccessHidden(func() bool {
			return !a.overviewOpen.Get() && a.inspectorExpanded.Get()
		})
		a.mainPane.Children(func() {
			myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.NoShrink(true), s.Dynamic(func() s.Attr {
				rowW := rowSize.Get().Width
				rightOpen := a.inspectorOpen.Get()
				if a.overviewOpen.Get() {
					rightOpen = a.overview.drawerOpen.Get()
				}
				if rightOpen && rowW > 0 {
					split := clampPanelWidth(a.inspectorWidth.Get(), rowW)
					return s.MinWidth(max(0, rowW-split-panelDividerWidth))
				}
				return s.MinWidth(0)
			})).Children(func() {
				myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Hidden(a.overviewOpen.Get).Children(func() {
					a.desktopSplitWorkspace()
				})
				myui.Show(a.overviewOpen.Get, func() {
					a.framedSurface(func() { a.overviewWorkbench() })
				})
			})
		})

		// Interactive drag divider between main chat and right panel (hidden when closed or expanded).
		divider := myui.Row().Style(s.Dynamic(func() s.Attr {
			open := a.inspectorOpen.Get()
			expanded := a.inspectorExpanded.Get()
			if a.overviewOpen.Get() {
				open = a.overview.drawerOpen.Get()
				expanded = false
			}
			w := panelAnim.Get()
			if !open || expanded || w <= 1 || w > rowSize.Get().Width-panelDividerWidth {
				return s.Of(s.Width(0), s.NoShrink(true), s.Height(s.Fill), s.Overflow(s.Clip))
			}
			return s.Of(
				s.Width(panelDividerWidth), s.Height(s.Fill), s.NoShrink(true),
				s.Align(s.Center), s.Justify(s.Center),
				s.Cursor(s.CursorResizeEW),
			)
		})).OnHover(func(in bool) {
			divHovered.Set(in)
		}).OnPointer(func(ev myui.PointerEvent) {
			switch ev.Kind {
			case myui.PointerPress:
				if ev.Button != 0 {
					return
				}
				if ev.Clicks >= 2 {
					a.inspectorWidth.Set(panelDefaultWidth)
					return
				}
				dragStartX = ev.Window.X
				dragStartW = clampPanelWidth(a.inspectorWidth.Peek(), contentRow.LayoutBounds().W)
				dragging.Set(true)
			case myui.PointerMove:
				if !dragging.Peek() {
					return
				}
				rowW := contentRow.LayoutBounds().W
				next := clampPanelWidth(dragStartW+(dragStartX-ev.Window.X), rowW)
				a.inspectorWidth.Set(next)
			case myui.PointerRelease, myui.PointerCancel:
				if dragging.Peek() {
					dragging.Set(false)
				}
			}
		})
		divider.Children(func() {
			myui.Box().Style(splitterHandleMotion(), s.Dynamic(func() s.Attr {
				if dragging.Get() {
					return s.Of(s.Width(2), s.Height(48), s.Radius(1), s.Background(s.Palette.Accent))
				}
				if divHovered.Get() {
					return s.Of(s.Width(2), s.Height(40), s.Radius(1), s.Background(colHairlineFirm))
				}
				return s.Of(s.Width(0), s.Height(0))
			}))
		})

		// Right workspace panel: smoothly slides open/closed and expands to 100% content width.
		// Only the main viewport flexes. At full width the panel consumes the entire row.
		myui.Column().Style(
			s.Width(func() float32 { return max(0, panelAnim.Get()) }),
			s.NoShrink(true), s.Height(s.Fill), s.Overflow(s.Clip),
		).Children(func() {
			myui.Show(func() bool {
				if a.overviewOpen.Get() {
					return a.overview.drawerOpen.Get() || panelAnim.Get() > 0.5
				}
				return a.inspectorOpen.Get() || panelAnim.Get() > 0.5
			}, func() {
				myui.Dynamic(func() {
					if a.overviewOpen.Get() {
						a.framedSurface(func() { a.overviewContextDrawer() })
						return
					}
					a.framedSurface(func() { a.inspectorView() })
				})
			})
		})
	})
}

func (a *App) tabletLayout() {
	myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(colShellBg)).Children(func() {
		rail := myui.NewAnimated(0, sidebarSlide)
		a.desktopTitleBar(layoutTablet, rail)

		myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), a.frameInsets()).Children(func() {
			myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).
				Hidden(a.settingsOpen.Get).
				Children(func() {
					a.sidebarShell(rail, 200, 300, 360, func() {
						myui.Dynamic(func() {
							if a.overviewOpen.Get() {
								a.framedSurface(func() { a.overviewWorkbench() })
								return
							}
							focused := a.focusedConversation()
							a.framedSurface(func() { focused.transcriptPane(layoutTablet) })
						})
					})
				})
			myui.Show(a.settingsOpen.Get, func() { a.desktopSettingsView(200, 300, 360) })
		})
	})
}

// framedSurface wraps a major workbench pane in Rhea's soft 16px inset card
// with a subtle 1px ring and elevation shadow over the outer neutral shell.
func (a *App) framedSurface(content func()) {
	myui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill), s.Radius(rheaRadiusPane), s.Overflow(s.Clip),
		s.Background(colCanvasBg),
		s.BorderWidth(1), s.BorderColor(colHairline),
		s.Shadow(colPaneShadow),
	).Children(content)
}

func (a *App) mobileBackButton() {
	mobileIconBtn(icChevLeft, func() string { return a.str().Back }, func() { a.router.Back() }).Style(
		s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colControlBorder),
		s.Shadow(colTabShadow),
	)
}

func (a *App) mobileLayout() {
	// Shoal draws its own compact headers. MyGo handles edge swipes in this router.
	a.router.View(func(r *myui.Route) {
		switch {
		case r.Match("/hosts"):
			a.mobileHomeView()

		case r.Match("/draft"):
			r.Title(a.strPeek().NewSession)
			myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(colCanvasBg)).Children(func() {
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10),
					s.Padding(10, 14, 9, 14), s.NoShrink(true),
					s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
				).Children(func() {
					a.mobileBackButton()
					myui.Text(a.strPeek().NewSession).Style(s.FontSize(15.5), s.FontWeight(s.Semibold))
				})
				a.transcriptPane(layoutMobile)
			})

		case r.Match("/session/{host}/{id}"):
			hostID := r.Param("host")
			sessID := r.Param("id")
			routeKey := client.SessionKey{HostID: hostID, SessionID: sessID}
			if cur := a.activeKey.Peek(); cur.SessionID == "" && routeKey.SessionID != "" && a.ctx != nil {
				a.ctx.Post(func() { a.selectSession(routeKey, false) })
			}
			r.Title(a.activeSess.Peek().Title)
			myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(colCanvasBg)).Children(func() {
				// Mobile session header: circular back button + 2-line title + workspace inspector button
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
					s.Padding(10, 14, 9, 14), s.Gap(10), s.NoShrink(true),
					s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
				).Children(func() {
					a.mobileBackButton()

					myui.Column().Style(s.MinWidth(0), s.Grow(1), s.Gap(1)).Children(func() {
						myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.MinWidth(0)).Children(func() {
							myui.Dynamic(func() {
								agentMark(a.activeSess.Get().Provider, 13)
							})
							myui.Text(func() string {
								return displaySessionTitle(a.str(), a.activeSess.Get().Title)
							}).Style(s.FontSize(14.5), s.FontWeight(s.Semibold), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
						})
						myui.Text(func() string {
							h := a.chatTargetHost()
							ws := a.currentWorkspace()
							wsName := ws.Name
							if wsName == "" {
								if a.activeSessionProjectRemoved() {
									wsName = projRemovedLabel[a.lang.Get()]
								} else {
									wsName = a.str().NoProject
								}
							}
							return fmt.Sprintf("%s @ %s", wsName, h.Name)
						}).Style(s.FontSize(12), s.TextColor(colTextTertiary), s.MaxLines(1))
					})

					mobileIconBtn(icPanelRight, func() string { return a.str().InspectorToggle }, func() {
						a.mobileInspector.Set(true)
					}).Style(s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colControlBorder), s.Shadow(colTabShadow))
				})
				a.transcriptPane(layoutMobile)
			})

		default:
			a.router.Replace("/hosts")
		}
	}).Style(s.Width(s.Fill), s.Height(s.Fill))
}

func (a *App) watchConversationDraft() {
	myui.Watch(a.draft.Get, func(d, _ string) {
		if key := a.activeKey.Peek(); key.SessionID != "" {
			a.compose.cancelRefillIfCleared(key, d, len(a.compose.files.Peek()) > 0 || len(a.compose.chats.Peek()) > 0 || len(a.compose.quotes.Peek()) > 0)
			a.client.SaveDraft(key, d)
		}
	})
}

func (a *App) localApprovalKey(k myui.KeyEvent) bool {
	if k.Mods != 0 || k.Repeat || (k.Key != myui.Key1 && k.Key != myui.Key2) {
		return false
	}
	if a.ctx != nil && a.ctx.FocusTakesText() {
		return false
	}
	return a.approveAction(k.Key == myui.Key1)
}

func (a *App) approveAction(allow bool) bool {
	shell := a.shellApp()
	if shell.shortcutBlockedByOverlay(shortcutBlockAllOverlays) || shell.mobileViewOptions.Peek() || a.chatTargetHostPeek().ConnState != client.ConnConnected {
		return false
	}
	for _, pane := range []*App{shell, shell.visibleLane, a} {
		if pane != nil && (pane.paletteOpen.Peek() || pane.locationMenuOpen.Peek() || pane.modelMenuOpen.Peek() || pane.permMenuOpen.Peek()) {
			return false
		}
	}
	// The project trust question waits above the composer as an approval does, with the same shortcuts.
	if ask := a.projectTrustAsk.Peek(); ask != (projectTrustAsk{}) {
		a.resolveProjectTrust(ask, allow)
		return true
	}
	row := a.pendingApprovalPeek()
	if row == nil || row.approval == nil {
		return false
	}
	if a.approvalResolvingPeek(a.activeKey.Peek(), row.approval.ID) {
		return false
	}
	a.resolveApproval(row.approval.ID, allow)
	return true
}
