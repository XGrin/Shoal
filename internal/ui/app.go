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

	myui.Effect(func() {
		switch a.themeMode.Get() {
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

	a.unsubEvt = a.client.Subscribe(func(ev client.Event) {
		c.Post(func() { a.applyEvent(ev) })
	})
	myui.OnCleanup(func() {
		if a.unsubEvt != nil {
			a.unsubEvt()
			a.unsubEvt = nil
		}
	})

	winSize := c.Size()
	safeArea := c.SafeArea()
	modeMemo := myui.NewMemo(func() layoutMode {
		return classifyWidth(winSize.Get().Width)
	})

	root := myui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(colCanvasBg),
		s.Dynamic(func() s.Attr {
			in := safeArea.Get()
			return s.Padding(in.Top, in.Right, in.Bottom, in.Left)
		}),
	)

	canUseApprovalShortcut := func() bool {
		if c.FocusTakesText() {
			return false
		}
		if a.settingsOpen.Peek() || a.mobileSettings.Peek() || a.mobileInspector.Peek() {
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
				a.settingsOpen.Update(func(v bool) bool { return !v })
			}
		})
		myui.Shortcut(myui.Cmd, myui.KeyN, func() {
			a.createSession("", "", modeMemo.Peek() == layoutMobile)
		})
		myui.Shortcut(0, myui.Key1, func() {
			if !canUseApprovalShortcut() {
				return
			}
			if row := a.pendingApprovalPeek(); row != nil && row.approval != nil {
				a.resolveApproval(row.approval.ID, true)
			}
		})
		myui.Shortcut(0, myui.Key2, func() {
			if !canUseApprovalShortcut() {
				return
			}
			if row := a.pendingApprovalPeek(); row != nil && row.approval != nil {
				a.resolveApproval(row.approval.ID, false)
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
	})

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

func (a *App) desktopLayout() {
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
					func() { a.transcriptPane(layoutDesktop) },
					func() { a.inspectorView() },
				).Second().
					Limits(myui.SplitLimits{FirstMin: 440, SecondMin: 300, SecondMax: 560}).
					Reset(368).
					Style(s.Width(s.Fill), s.Height(s.Fill))
			} else {
				a.transcriptPane(layoutDesktop)
			}
		}

		if showSide {
			myui.Split(a.sidebarWidth,
				func() { a.desktopSidebar() },
				mainAndInspector,
			).
				Limits(myui.SplitLimits{FirstMin: 210, FirstMax: 340, SecondMin: 480}).
				Reset(252).
				Style(s.Width(s.Fill), s.Height(s.Fill))
		} else {
			mainAndInspector()
		}
	})
}

func (a *App) tabletLayout() {
	myui.Dynamic(func() {
		if a.settingsOpen.Get() {
			a.desktopSettingsView()
			return
		}
		if a.sidebarOpen.Get() {
			myui.Split(a.sidebarWidth,
				func() { a.desktopSidebar() },
				func() { a.transcriptPane(layoutTablet) },
			).
				Limits(myui.SplitLimits{FirstMin: 200, FirstMax: 310, SecondMin: 360}).
				Reset(244).
				Style(s.Width(s.Fill), s.Height(s.Fill))
		} else {
			a.transcriptPane(layoutTablet)
		}
	})
}

func (a *App) mobileLayout() {
	a.router.SystemStack = true
	a.router.View(func(r *myui.Route) {
		switch {
		case r.Match("/hosts"):
			r.Title("Shoal")
			a.mobileHomeView()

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
								return fmt.Sprintf("%s @ %s", ws.Name, h.Name)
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
