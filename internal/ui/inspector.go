package ui

import (
	"fmt"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

// sessionInspector renders the Rhea right-hand Changes & Host inspector panel
// (or mobile sheet body) with compact segmented pill tabs and crisp diff stats.
func (a *App) sessionInspector() {
	myui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(colCanvasBg),
	).Children(func() {
		// Rhea segmented tab header
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.Height(44), s.Padding(0, 12), s.Gap(8), s.NoShrink(true),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
		).Children(func() {
			myui.Row().Style(segmentedTabsTrack()).Children(func() {
				segmentedTab(func() string { return a.str().DiffTab }, func() bool { return a.inspectorTab.Get() == 0 }, func() {
					a.inspectorTab.Set(0)
				})
				segmentedTab(func() string { return a.str().HostTab }, func() bool { return a.inspectorTab.Get() == 1 }, func() {
					a.inspectorTab.Set(1)
				})
			})

			myui.Show(func() bool { return a.inspectorTab.Get() == 0 && len(a.focusedConversation().diffs.Get()) > 0 }, func() {
				myui.Row().Style(segmentedTabsTrack()).Children(func() {
					segmentedTab(func() string { return a.str().DiffUnified }, func() bool { return a.diffLayout.Get() == 0 }, func() {
						a.setDiffLayout(0)
					})
					segmentedTab(func() string { return a.str().DiffSplit }, func() bool { return a.diffLayout.Get() == 1 }, func() {
						a.setDiffLayout(1)
					})
				})
			})
		})

		myui.TabPanels(a.inspectorTab, a.diffInspectorTab, a.hostInspectorTab)
	})
}

func (a *App) diffInspectorTab() {
	myui.Dynamic(func() {
		focused := a.focusedConversation()
		entries := focused.diffs.Get()
		selected := focused.selectedDif.Get()
		layoutIdx := a.diffLayout.Get() // subscribe to layout changes so DiffView redraws with updated state
		isMobile := a.isMobileViewport()
		cp := a.str()

		if len(entries) == 0 {
			myui.Column().Style(
				s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(24),
			).Children(func() {
				myui.Text(cp.NoDiffs).Style(s.FontSize(12.5), s.TextColor(colTextTertiary))
			})
			return
		}

		var current *diffEntry
		for _, e := range entries {
			if e.file.Path == selected {
				current = e
				break
			}
		}
		if current == nil {
			current = entries[0]
		}
		if current.state == nil {
			de := buildDiffEntry(current.file, layoutIdx)
			de.state.Wrap = a.shellApp().appPrefs.Peek().DiffWrapLines
			current.state = de.state
		}

		myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			myui.Column().Style(
				s.Padding(8, 10), s.Gap(3), s.NoShrink(true),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
			).Children(func() {
				for _, e := range entries {
					e := e
					isSel := e.file.Path == current.file.Path
					badgeCol, badgeBg := s.Palette.Warning, colWarnWash
					if e.file.Status == "A" {
						badgeCol, badgeBg = s.Palette.Success, colSuccessWash
					} else if e.file.Status == "D" {
						badgeCol, badgeBg = s.Palette.Danger, colDangerWash
					}
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
						s.Height(32), s.Padding(0, 8), s.Radius(rheaRadiusControl), s.Gap(8),
						selectableRow(isSel), s.Pressed(s.Background(colBarPressed)),
						s.Cursor(s.CursorPointer),
					).Focusable().Role(myui.RoleButton).Label(e.file.Path).
						OnClick(func() { focused.selectedDif.Set(e.file.Path) }).
						Children(func() {
							myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.MinWidth(0), s.Grow(1)).Children(func() {
								myui.Row().Style(
									s.Width(20), s.Height(20), s.Radius(rheaRadiusKeycap),
									s.Align(s.Center), s.Justify(s.Center),
									s.Background(badgeBg), s.NoShrink(true),
								).Children(func() {
									myui.Text(e.file.Status).Style(
										s.Font("monospace"), s.FontSize(10.5), s.FontWeight(s.Semibold),
										s.TextColor(badgeCol), s.NoWrap(true),
									)
								})
								myui.Text(e.file.Path).Style(
									s.Font("monospace"), s.FontSize(12), s.When(isSel, s.FontWeight(s.Medium)),
									s.MaxLines(1), s.MinWidth(0), s.Grow(1),
								)
							})
							myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
								if e.file.Additions > 0 {
									myui.Text(fmt.Sprintf("+%d", e.file.Additions)).Style(
										s.Font("monospace"), s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(s.Palette.Success), s.NoWrap(true),
									)
								}
								if e.file.Deletions > 0 {
									myui.Text(fmt.Sprintf("-%d", e.file.Deletions)).Style(
										s.Font("monospace"), s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(s.Palette.Danger), s.NoWrap(true),
									)
								}
							})
						})
				}
			})

			a.renderDiffViewWithQuotePopover(current.state, current.file.Path, s.Of(s.Grow(1), s.Width(s.Fill), s.MinHeight(180)), !isMobile, nil, func() {
				a.inspectorExpanded.Set(false)
				a.mobileInspector.Set(false)
			})
		})
	})
}

func (a *App) hostInspectorTab() {
	myui.ScrollView().Style(s.Grow(1), s.Width(s.Fill)).Children(func() {
		myui.Dynamic(func() {
			h := a.chatTargetHost()
			ws := a.currentWorkspace()
			cp := a.str()

			myui.Column().Style(s.Padding(14), s.Gap(14)).Children(func() {
				// Grouped key-value card
				myui.Column().Style(
					s.Radius(rheaRadiusPopover), s.Background(colSurfaceRaised),
					s.BorderWidth(1), s.BorderColor(colHairline),
				).Children(func() {
					kvRow(h.Name, connLabel(cp, h.ConnState), true)
					kvRow("OS", h.OS, true)
					if h.Kind == client.HostRemote && h.Address != "" {
						kvRow("Endpoint", h.Address, true)
					}
					kvRow("Engine", h.EngineVersion, ws.Name != "")
					if ws.Name != "" {
						kvRow("Workspace", ws.RootPath, false)
					}
				})

				// Host agent runtimes (when reported by real Engine)
				if len(h.Providers) > 0 {
					myui.Column().Style(s.Gap(6)).Children(func() {
						myui.Text(cp.Agents).Style(s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(colTextTertiary))
						myui.Column().Style(
							s.Radius(rheaRadiusPopover), s.Background(colSurfaceRaised),
							s.BorderWidth(1), s.BorderColor(colHairline),
						).Children(func() {
							for i, p := range h.Providers {
								status := cp.Unavailable
								if p.Available {
									status = cp.Available
								}
								kvRow(string(p.Provider), status, i < len(h.Providers)-1)
							}
						})
					})
				}

				if a.supportsConnSimulation() {
					// Prototype connection-state actions (MockClient only)
					myui.Column().Style(s.Gap(6)).Children(func() {
						myui.Text(cp.Devices).Style(s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(colTextTertiary))
						myui.Row().Style(s.Direction(s.Horizontal), s.Gap(6), s.Wrap(true)).Children(func() {
							quietActionPill(cp.SimulateOffline, false, func() {
								a.setHostState(h.ID, client.ConnOffline, "network unreachable")
							})
							quietActionPill(cp.SimulateReconnect, false, func() {
								a.setHostState(h.ID, client.ConnReconnecting, "catching up")
							})
							quietActionPill(cp.SimulateAuthErr, false, func() {
								a.setHostState(h.ID, client.ConnAuthFailed, "token revoked")
							})
							quietActionPill(cp.RestoreOnline, true, func() {
								a.reconnectHost(h.ID)
							})
						})
					})
					myui.Text(cp.PrototypeNote).Style(s.FontSize(11.5), s.TextColor(colTextTertiary))
				} else {
					myui.Row().Style(s.Direction(s.Horizontal), s.Gap(6), s.Wrap(true)).Children(func() {
						quietActionPill(cp.Reconnect, h.ConnState != client.ConnConnected, func() {
							a.reconnectHost(h.ID)
						}).Disabled(h.ConnState == client.ConnConnecting || h.ConnState == client.ConnReconnecting)
						if h.ConnState == client.ConnConnected {
							quietActionPill(cp.AddWorkspace, false, func() {
								a.pickAndAddWorkspace(h.ID, false, false)
							})
						}
					})
					myui.Text(cp.EngineRunningNote).Style(s.FontSize(11.5), s.TextColor(colTextTertiary))
				}
			})
		})
	})
}

func kvRow(label, value string, divider bool) {
	bw := float32(0)
	if divider {
		bw = 1
	}
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Justify(s.SpaceBetween), s.Align(s.Center),
		s.Padding(9, 12), s.Gap(12),
		s.BorderWidth(0, 0, bw, 0), s.BorderColor(colHairline),
	).Children(func() {
		myui.Text(label).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.NoShrink(true))
		myui.Text(value).Selectable().Style(s.Font("monospace"), s.FontSize(11.5), s.TextColor(colTextTertiary), s.TextAlign(s.End), s.MinWidth(0), s.Grow(1))
	})
}

func quietActionPill(label string, active bool, onClick func()) myui.Element {
	bg := colSurfaceSubtle
	ink := s.Palette.Text
	edge := colHairlineFirm
	hover := colRowHover
	pressed := s.Pressed(s.Background(colBarPressed))
	if active {
		bg = colPrimaryBg
		ink = colPrimaryInk
		edge = colPrimaryBg
		hover = colPrimaryHover
		pressed = s.Pressed(s.Opacity(0.8))
	}
	el := myui.Row().Style(
		s.Padding(5, 11), s.Radius(rheaRadiusControl),
		s.Background(bg), s.BorderWidth(1), s.BorderColor(edge),
		s.Hover(s.Background(hover)), pressed, s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)), s.Cursor(s.CursorPointer), s.NoShrink(true),
	).Focusable().Role(myui.RoleButton).Label(label).OnClick(onClick)
	el.Children(func() {
		myui.Text(label).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(ink))
	})
	return el
}
