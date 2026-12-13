package ui

import (
	"fmt"
	"strings"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/mobile"
)

// View is the root MyGo UI entry passed to mygo.WindowOptions.Content and ui.NewTester.
func (a *App) View() {
	c := myui.Current()
	a.ctx = c

	c.SetThemes(a.light, a.dark)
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

	myui.Watch(a.draft.Get, func(d, _ string) {
		if key := a.activeKey.Peek(); key.SessionID != "" {
			a.client.SaveDraft(key, d)
		}
	})
	myui.Watch(a.mobileSettings.Get, func(open, prev bool) {
		if prev && !open {
			a.acknowledgeActiveSessionError()
		}
	})

	a.unsubEvt = a.client.Subscribe(func(ev client.Event) {
		c.Post(func() { a.applyEvent(ev) })
	})
	a.sidebarSaved = a.sidebarPrefs.Peek()
	myui.OnCleanup(func() {
		a.flushSidebar()
		if a.unsubEvt != nil {
			a.unsubEvt()
			a.unsubEvt = nil
		}
	})

	// The Engine can finish connecting between NewApp's snapshot and View.
	// Subscribe first so a concurrent transition is either observed here or posted.
	before := make(map[string]client.ConnState)
	for _, h := range a.hosts.Peek() {
		before[h.ID] = h.ConnState
	}
	for _, h := range a.client.Hosts() {
		if prev, ok := before[h.ID]; !ok || prev != h.ConnState {
			a.applyEvent(client.Event{Kind: client.EventHostChanged, HostID: h.ID, Host: &h})
		}
	}

	winSize := c.Size()
	safeArea := c.SafeArea()
	modeMemo := myui.NewMemo(func() layoutMode {
		return classifyWidth(winSize.Get().Width)
	})

	root := myui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(colShellBg),
		s.Dynamic(func() s.Attr {
			in := safeArea.Get()
			return s.Padding(in.Top, in.Right, in.Bottom, in.Left)
		}),
	)

	canUseApprovalShortcut := func() bool {
		if c.FocusTakesText() {
			return false
		}
		if a.settingsOpen.Peek() || a.mobileSettings.Peek() || a.mobileInspector.Peek() || a.paletteOpen.Peek() ||
			a.remoteAddFormOpen.Peek() || a.renamingHostID.Peek() != "" ||
			a.iconPickingProject.Peek().WorkspaceID != "" || a.removingProject.Peek().WorkspaceID != "" ||
			a.locationMenuOpen.Peek() || a.modelMenuOpen.Peek() || a.permMenuOpen.Peek() {
			return false
		}
		if modeMemo.Peek() == layoutMobile && !strings.HasPrefix(a.router.Path(), "/session/") {
			return false
		}
		return a.currentHostPeek().ConnState == client.ConnConnected
	}

	root.Children(func() {
		// Window-level shortcuts work even when no element currently holds focus.
		myui.Shortcut(myui.Cmd, myui.KeyB, func() {
			a.sidebarOpen.Update(func(v bool) bool { return !v })
		})
		myui.Shortcut(myui.Cmd, myui.KeyI, func() {
			if modeMemo.Peek() == layoutDesktop {
				a.inspectorOpen.Update(func(v bool) bool { return !v })
			} else {
				a.mobileInspector.Update(func(v bool) bool { return !v })
			}
		})
		myui.Shortcut(myui.Cmd, myui.KeyComma, func() {
			if modeMemo.Peek() == layoutMobile {
				a.mobileSettings.Set(true)
			} else {
				if a.settingsOpen.Peek() {
					a.leaveSettings()
				} else {
					a.visitSettings(a.settingsSection.Peek())
				}
			}
		})
		myui.Shortcut(myui.Cmd, myui.KeyN, func() {
			a.createSession("", "", modeMemo.Peek() == layoutMobile)
		})
		myui.Shortcut(myui.Cmd|myui.Shift, myui.KeyN, func() {
			a.openProjectPicker("", true, modeMemo.Peek() == layoutMobile)
		})
		myui.Shortcut(myui.Cmd, myui.KeyK, func() {
			a.openSearchPalette()
		})
		// A registered window shortcut consumes the native text event even if
		// its callback returns early. Let focused editors receive the key.
		approveKey := func(key myui.Key) bool {
			if (key != myui.Key1 && key != myui.Key2) || !canUseApprovalShortcut() {
				return false
			}
			row := a.pendingApprovalPeek()
			if row == nil || row.approval == nil {
				return false
			}
			a.resolveApproval(row.approval.ID, key == myui.Key1)
			return true
		}
		root.OnKey(func(k myui.KeyEvent) bool {
			return k.Mods == 0 && !k.Repeat && approveKey(k.Key)
		})
		myui.Show(func() bool {
			return a.pendingApproval() != nil && !root.FocusWithin() &&
				!a.settingsOpen.Get() && !a.mobileSettings.Get() && !a.mobileInspector.Get() &&
				!a.paletteOpen.Get() && !a.remoteAddFormOpen.Get() && a.renamingHostID.Get() == "" &&
				a.iconPickingProject.Get().WorkspaceID == "" && a.removingProject.Get().WorkspaceID == "" &&
				!a.locationMenuOpen.Get() && !a.modelMenuOpen.Get() && !a.permMenuOpen.Get()
		}, func() {
			myui.Shortcut(0, myui.Key1, func() { approveKey(myui.Key1) })
			myui.Shortcut(0, myui.Key2, func() { approveKey(myui.Key2) })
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

	// Mobile / tablet Diff & Host bottom sheet
	mobile.Sheet(a.mobileInspector, mobile.SheetOptions{
		Detents: []float32{0.6, 0.92},
		Label:   "Workspace inspector",
	}, func() {
		myui.Column().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Children(func() {
			a.inspectorView()
		})
	})

	// Mobile Settings bottom sheet
	mobile.Sheet(a.mobileSettings, mobile.SheetOptions{
		Detents: []float32{0.68, 0.92},
		Label:   "Settings",
	}, func() {
		myui.ScrollView().Style(s.Grow(1), s.Width(s.Fill)).Children(func() {
			myui.Column().Style(s.Padding(12, 18, 28, 18)).Children(func() {
				a.mobileSettingsContent()
			})
		})
	})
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
		case "success":
			dotCol = s.Palette.Success
		}
		t.Root.Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(9),
			s.Padding(9, 12), s.Radius(10), s.MaxWidth(360),
			s.Background(colSurfaceRaised),
			s.BorderWidth(1), s.BorderColor(colHairlineFirm),
			s.Shadow(colMenuShadow),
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
				s.Padding(3, 8), s.Radius(6),
				s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
				s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer), s.NoShrink(true),
			).Children(func() {
				myui.Text(t.Action).Style(s.FontSize(11.5), s.FontWeight(s.Medium))
			})
		}
		t.CloseButton().Label("Dismiss notice").Style(
			s.Width(20), s.Height(20), s.Radius(5),
			s.Align(s.Center), s.Justify(s.Center),
			s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer), s.NoShrink(true),
		).Children(func() {
			glyph(icClose, 11.5, colTextTertiary)
		})
	})
}

// desktopTitleBar draws the single unified Zeron-style top bar shared by macOS traffic lights,
// Windows/Linux window buttons, sidebar toggle, subtle session context, and inspector toggle.
func (a *App) desktopTitleBar(mode layoutMode) {
	bar := a.ctx.TitleBar()
	myui.Row().DragWindow().Style(s.Dynamic(func() s.Attr {
		b := bar.Get()
		h := b.Height
		if h < 35 {
			h = 35
		}
		padL := b.Left
		if padL < 12 {
			padL = 12
		} else {
			padL += 8
		}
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
			iconBtn(icPanelLeft, func() string { return a.str().SidebarToggle }, func() {
				if a.settingsOpen.Peek() {
					a.leaveSettings()
					return
				}
				a.sidebarOpen.Update(func(v bool) bool { return !v })
			})

			a.navigationButtons()
			myui.Show(func() bool { return !a.settingsOpen.Get() }, a.sidebarControls)
			myui.Dynamic(func() {
				cp := a.str()
				if a.settingsOpen.Get() {
					myui.Text(cp.Settings).Style(
						s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(colTextSecondary),
					)
					return
				}
				sess := a.activeSess.Get()
				if sess.ID == "" {
					return
				}
				myui.Text(displaySessionTitle(cp, sess.Title)).Style(
					s.FontSize(12.5), s.FontWeight(s.Medium), s.MaxLines(1), s.MinWidth(0), s.Grow(1),
				)
			})
		})

		// Right: search quick button + diff count + inspector panel toggle
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
			myui.Show(func() bool { return !a.settingsOpen.Get() && len(a.diffs.Get()) > 0 }, func() {
				myui.Text(func() string {
					return fmt.Sprintf("%d", len(a.diffs.Get()))
				}).Style(s.FontSize(11), s.TextColor(colTextTertiary), s.Padding(0, 2))
			})
			iconBtn(icPanelRight, func() string { return a.str().InspectorToggle }, func() {
				if a.settingsOpen.Peek() {
					a.leaveSettings()
				}
				if mode == layoutDesktop {
					a.inspectorOpen.Update(func(v bool) bool { return !v })
				} else {
					a.mobileInspector.Set(true)
				}
			})
		})
	})
}

func (a *App) desktopLayout() {
	myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(colShellBg)).Children(func() {
		a.desktopTitleBar(layoutDesktop)

		myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(0, 4, 4, 4)).Children(func() {
			myui.Dynamic(func() {
				if a.settingsOpen.Get() {
					a.desktopSettingsView()
					return
				}
				showSide := a.sidebarOpen.Get()
				showInsp := a.inspectorOpen.Get()

				mainAndInspector := func() {
					if showInsp {
						myui.Split(a.inspectorWidth,
							func() {
								myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(0, 1, 0, 0)).Children(func() {
									a.framedSurface(colCanvasBg, func() { a.transcriptPane(layoutDesktop) })
								})
							},
							func() {
								myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(0, 0, 0, 1)).Children(func() {
									a.framedSurface(colPanelBg, func() { a.inspectorView() })
								})
							},
						).Second().
							Limits(myui.SplitLimits{FirstMin: 440, SecondMin: 300, SecondMax: 560}).
							Reset(368).
							Style(s.Width(s.Fill), s.Height(s.Fill))
					} else {
						a.framedSurface(colCanvasBg, func() { a.transcriptPane(layoutDesktop) })
					}
				}

				if showSide {
					myui.Split(a.sidebarWidth,
						func() {
							myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(0, 1, 0, 0)).Children(func() {
								a.framedSurface(colSidebarBg, func() { a.desktopSidebar() })
							})
						},
						func() {
							myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(0, 0, 0, 1)).Children(func() {
								mainAndInspector()
							})
						},
					).
						Limits(myui.SplitLimits{FirstMin: 210, FirstMax: 320, SecondMin: 480}).
						Reset(273).
						Style(s.Width(s.Fill), s.Height(s.Fill))
				} else {
					mainAndInspector()
				}
			})
		})
	})
}

func (a *App) tabletLayout() {
	myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(colShellBg)).Children(func() {
		a.desktopTitleBar(layoutTablet)

		myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(0, 4, 4, 4)).Children(func() {
			myui.Dynamic(func() {
				if a.settingsOpen.Get() {
					a.desktopSettingsView()
					return
				}
				if a.sidebarOpen.Get() {
					myui.Split(a.sidebarWidth,
						func() {
							myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(0, 1, 0, 0)).Children(func() {
								a.framedSurface(colSidebarBg, func() { a.desktopSidebar() })
							})
						},
						func() {
							myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(0, 0, 0, 1)).Children(func() {
								a.framedSurface(colCanvasBg, func() { a.transcriptPane(layoutTablet) })
							})
						},
					).
						Limits(myui.SplitLimits{FirstMin: 200, FirstMax: 300, SecondMin: 360}).
						Reset(273).
						Style(s.Width(s.Fill), s.Height(s.Fill))
				} else {
					a.framedSurface(colCanvasBg, func() { a.transcriptPane(layoutTablet) })
				}
			})
		})
	})
}

// framedSurface wraps a major workbench pane in Zeron's uniform 12px rounded container
// with a whisper-quiet hairline edge floating inside the unified shell background.
func (a *App) framedSurface(bg s.Color, content func()) {
	myui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill), s.Radius(12), s.Overflow(s.Clip),
		s.Background(bg),
		s.BorderWidth(1), s.BorderColor(colHairline),
	).Children(content)
}

func (a *App) mobileLayout() {
	a.router.SystemStack = true
	a.router.View(func(r *myui.Route) {
		switch {
		case r.Match("/hosts"):
			r.Title("Shoal")
			a.mobileHomeView()

		case r.Match("/draft"):
			r.Title(a.strPeek().NewSession)
			a.transcriptPane(layoutMobile)

		case r.Match("/session/{host}/{id}"):
			hostID := r.Param("host")
			sessID := r.Param("id")
			routeKey := client.SessionKey{HostID: hostID, SessionID: sessID}
			if cur := a.activeKey.Peek(); cur.SessionID == "" && routeKey.SessionID != "" && a.ctx != nil {
				a.ctx.Post(func() { a.selectSession(routeKey, false) })
			}
			r.Title(a.activeSess.Peek().Title)
			myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(colCanvasBg)).Children(func() {
				if !a.router.InSystemStack() {
					// Zeron iOS session header: circular "<" button + 2-line title + workspace icon
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
						s.Padding(10, 14, 8, 14), s.Gap(10), s.NoShrink(true),
					).Children(func() {
						backCircle := myui.Row().Style(
							s.Width(34), s.Height(34), s.Radius(17), s.Align(s.Center), s.Justify(s.Center),
							s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
							s.Hover(s.Background(colBarHover)), s.Cursor(s.CursorPointer), s.NoShrink(true),
						).Focusable().Role(myui.RoleButton).Label(a.strPeek().Back).
							OnClick(func() { a.router.Back() })
						backCircle.Children(func() { glyph(icChevLeft, 16, s.Palette.Text) })

						myui.Column().Style(s.MinWidth(0), s.Grow(1), s.Gap(1)).Children(func() {
							myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.MinWidth(0)).Children(func() {
								myui.Dynamic(func() {
									agentMark(a.activeSess.Get().Provider, 13)
								})
								myui.Text(func() string {
									return a.activeSess.Get().Title
								}).Style(s.FontSize(14.5), s.FontWeight(s.Semibold), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
							})
							myui.Text(func() string {
								h := a.currentHost()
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

						iconBtn(icPanelRight, func() string { return a.str().InspectorToggle }, func() {
							a.mobileInspector.Set(true)
						})
					})
				}
				a.transcriptPane(layoutMobile)
			})

		default:
			a.router.Replace("/hosts")
		}
	}).Style(s.Width(s.Fill), s.Height(s.Fill))
}
