package ui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

var (
	icDots       = parseIcon(`<path stroke-width="2.8" d="M4 12h.1M12 12h.1M20 12h.1"/>`)
	icPull       = parseIcon(`<circle cx="5" cy="5" r="3"/><circle cx="5" cy="19" r="3"/><circle cx="19" cy="19" r="3"/><path d="M5 8v8M19 16V8q0-3-3-3h-4m3-3-3 3 3 3"/>`)
	icPointer    = parseIcon(`<path d="M4 3 21 10 13 13 10 21Z"/>`)
	icPin        = parseIcon(`<path d="M8 3h8l-1 8 4 4H5l4-4zM12 15v7"/>`)
	icTrash      = parseIcon(`<path d="M3 6h18M9 6V3h6v3M6 6l1 15h10l1-15M10 10v7M14 10v7"/>`)
	icBack       = icArrowLeft
	icNext       = parseIcon(`<path d="M5 12h14M13 6l6 6-6 6"/>`)
	icCheckAll   = parseIcon(`<path d="M18 6 7 17l-5-5"/><path d="m22 10-7.5 7.5L13 16"/>`)
	icUnreadDot  = myui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="currentColor"><circle cx="12" cy="12" r="4.5"/></svg>`))
	sidebarIcons = func() map[*myui.SVG]*mygo.MenuIcon {
		out := make(map[*myui.SVG]*mygo.MenuIcon)
		for _, svg := range []*myui.SVG{icPencil, icPin, icCopy, icMoon, settingsIcons[settingsSecActivity], icFolderPlus, icArchive, icTrash, icFolder, icFile, icLaptop, icPlus, icSettings, icGitBranch, icCpu, icEye, icArrowDown, icPointer, icPull, icProjPalette, icExternal, icClose, icMinus, icShieldCheck, icShieldOff, icDone, icCheckAll, icUnreadDot, icSplitRight, icSplitDown} {
			icon, err := mygo.NewMenuIconSVG(svg, true)
			if err != nil {
				panic(err)
			}
			out[svg] = icon
		}
		return out
	}()
)

func sidebarProjectIcon(p client.SidebarPrefs, ws client.Workspace) {
	if p.HideProject {
		return
	}
	if ws.ID != "" {
		projectTile(ws, 16)
		return
	}
	myui.Box().Style(s.Width(16), s.Height(16), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.Background(colRowSelected), s.NoShrink(true)).Children(func() { glyph(icFolder, 10, colTextSecondary) })
}

func desktopPopoverSectionLabel(label string) {
	myui.Text(label).Style(
		s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(colTextTertiary),
		s.Padding(0, 6), s.NoWrap(true),
	)
}

func desktopPopoverSwitchVisual(on bool) {
	trackBg := colSurfaceSubtle
	trackBorder := colHairlineFirm
	thumbBg := colSurfaceRaised
	justify := s.Start
	if on {
		trackBg = colPrimaryBg
		trackBorder = colPrimaryBg
		thumbBg = colPrimaryInk
		justify = s.End
	}
	myui.Row().Style(
		s.Width(28), s.Height(16), s.Radius(8), s.Padding(2),
		s.Align(s.Center), s.Justify(justify), s.NoShrink(true),
		s.Background(trackBg), s.BorderWidth(1), s.BorderColor(trackBorder),
		colorMotion(),
	).Children(func() {
		myui.Box().Style(s.Width(10), s.Height(10), s.Radius(5), s.Background(thumbBg))
	})
}

func desktopPopoverCheckRow(label string, checked bool, onClick func()) {
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Width(s.Fill), s.Height(pickerDimension(28, 44)),
		s.Padding(0, 8), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8),
		s.Radius(rheaRadiusControl),
		s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
		s.Cursor(s.CursorPointer), s.NoShrink(true),
	).Focusable().Role(myui.RoleButton).Label(label).OnClick(onClick).Children(func() {
		myui.Text(label).Style(s.FontSize(13), s.TextColor(s.Palette.Text), s.Grow(1), s.MinWidth(0), s.MaxLines(1))
		if checked {
			glyph(icCheck, 14, s.Palette.Text)
		}
	})
}

func desktopPopoverSwitchRow(label string, on bool, onClick func()) {
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Width(s.Fill), s.Height(pickerDimension(28, 44)),
		s.Padding(0, 8), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8),
		s.Radius(rheaRadiusControl),
		s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
		s.Cursor(s.CursorPointer), s.NoShrink(true),
	).Focusable().Role(myui.RoleButton).Label(label).OnClick(onClick).Children(func() {
		myui.Text(label).Style(s.FontSize(13), s.TextColor(s.Palette.Text), s.Grow(1), s.MinWidth(0), s.MaxLines(1))
		desktopPopoverSwitchVisual(on)
	})
}

func desktopPopoverActionRow(label string, icon *myui.SVG, onClick func()) {
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Width(s.Fill), s.Height(pickerDimension(30, 44)),
		s.Padding(0, 8), s.Align(s.Center), s.Gap(8),
		s.Radius(rheaRadiusControl),
		s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
		s.Cursor(s.CursorPointer), s.NoShrink(true),
	).Focusable().Role(myui.RoleButton).Label(label).OnClick(onClick).Children(func() {
		glyph(icon, 14.5, colTextSecondary)
		myui.Text(label).Style(s.FontSize(13), s.TextColor(s.Palette.Text), s.Grow(1), s.MinWidth(0), s.MaxLines(1))
	})
}

func desktopSortChoice(label string, active bool, onClick func()) {
	st := s.Of(
		s.Height(22), s.Padding(0, 6), s.Radius(rheaRadiusControl-2),
		s.Align(s.Center), s.Justify(s.Center),
		s.Grow(1), s.MinWidth(0),
		s.Cursor(s.CursorPointer),
		colorMotion(),
	)
	fg := colTextSecondary
	w := s.Regular
	if active {
		st = s.Of(st, s.Background(colTabActive), s.Shadow(colTabShadow))
		fg = s.Palette.Text
		w = s.Medium
	} else {
		st = s.Of(st, s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)))
	}
	choiceState(myui.Row().Style(st).Focusable().Label(label).OnClick(onClick), myui.RoleRadio, active).Children(func() {
		myui.Text(label).Style(s.FontSize(12), s.FontWeight(w), s.TextColor(fg), s.NoWrap(true), colorMotion())
	})
}

func (a *App) sidebarControls() {
	a.bindShortcut(shortcutPinSession, func() {
		key := a.activeKey.Peek()
		if key.SessionID == "" || a.activeSess.Peek().ParentSessionID != "" {
			return
		}
		if slices.Contains(a.sidebarPrefs.Peek().Pinned, key) {
			a.placeSession(key, "")
		} else {
			a.placeSession(key, "pinned")
		}
	})
	anchor := myui.Row().Style(
		s.Width(toolbarControl), s.Height(toolbarControl),
		s.Align(s.Center), s.Justify(s.Center),
		s.Radius(rheaRadiusControl),
		s.Dynamic(func() s.Attr { return selectableRow(a.desktopViewOptions.Get()) }),
		s.Pressed(s.Background(colBarPressed)),
		s.Cursor(s.CursorPointer), s.NoShrink(true),
	).Focusable().Role(myui.RoleButton).Label(func() string {
		return sideSidebarViewOptions[a.lang.Get()]
	}).Tooltip(func() string {
		return sideSidebarViewOptions[a.lang.Get()]
	}).OnClick(func() {
		a.desktopViewOptions.Update(func(v bool) bool { return !v })
	})
	anchor.Children(func() {
		glyph(icDots, 15, colTextSecondary)
	})

	myui.DynamicOn(a.lang.Get, func(lang Lang) {
		adaptivePicker(anchor, a.desktopViewOptions, sideSidebarViewOptions[lang], sheetList, lang, func(panel myui.Element) {
			compact := myui.Untrack(compactPicker())
			if !compact {
				panel.Style(pickerSurface(), s.Width(296), s.Padding(8), s.Gap(0))
			}
			renderBody := func() {
				myui.Dynamic(func() {
					p := a.sidebarPrefs.Get()
					updatePref := func(fn func(*client.SidebarPrefs)) {
						next := a.sidebarPrefs.Peek()
						fn(&next)
						a.saveSidebar(next)
					}
					runAction := func(fn func()) {
						a.desktopViewOptions.Set(false)
						fn()
					}
					myui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
						// 1. Mode segmented control: Activity vs Grouped
						segmentedRadioTrack(true, func() {
							segmentedRadioChoice(sideActivity[lang], p.Recent, true, func() {
								if a.sidebarPrefs.Peek().Recent {
									return
								}
								updatePref(func(next *client.SidebarPrefs) { next.Recent = true })
								a.sweepAutoArchive(time.Now())
							})
							segmentedRadioChoice(sideGrouped[lang], !p.Recent, true, func() {
								if !a.sidebarPrefs.Peek().Recent {
									return
								}
								updatePref(func(next *client.SidebarPrefs) { next.Recent = false })
							})
						})

						// 2. Sort & Organize (Grouped mode only)
						if !p.Recent {
							myui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
								desktopPopoverSectionLabel(sideSort[lang])
								segmentedRadioTrack(true, func() {
									desktopSortChoice(sideLastUpdated[lang], !p.ByCreated && !p.ByTitle, func() {
										updatePref(func(next *client.SidebarPrefs) {
											next.ByCreated = false
											next.ByTitle = false
										})
									})
									desktopSortChoice(sideCreated[lang], p.ByCreated, func() {
										updatePref(func(next *client.SidebarPrefs) {
											next.ByCreated = true
											next.ByTitle = false
										})
									})
									desktopSortChoice(sideTitle[lang], p.ByTitle, func() {
										updatePref(func(next *client.SidebarPrefs) {
											next.ByTitle = true
											next.ByCreated = false
										})
									})
								})
							})

							myui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
								desktopPopoverSectionLabel(sideOrganize[lang])
								desktopPopoverCheckRow(sideByProject[lang], !p.SkipProject, func() {
									updatePref(func(next *client.SidebarPrefs) { next.SkipProject = !next.SkipProject })
								})
								desktopPopoverCheckRow(sideByDevice[lang], !p.HideDevice, func() {
									updatePref(func(next *client.SidebarPrefs) { next.HideDevice = !next.HideDevice })
								})
								desktopPopoverCheckRow(sideNone[lang], p.SkipProject && p.HideDevice, func() {
									updatePref(func(next *client.SidebarPrefs) {
										next.SkipProject = true
										next.HideDevice = true
									})
								})
								if !p.SkipProject && !p.HideDevice {
									orderLabel := sideOrderDeviceFirst[lang]
									if p.ProjectFirst {
										orderLabel = sideOrderProjectFirst[lang]
									}
									myui.Row().Style(
										s.Direction(s.Horizontal), s.Width(s.Fill), s.Height(pickerDimension(30, 44)),
										s.Margin(3, 0, 0, 0), s.Padding(0, 10), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8),
										s.Radius(rheaRadiusControl),
										s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
										s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
										s.Cursor(s.CursorPointer), s.NoShrink(true),
									).Focusable().Role(myui.RoleButton).Label(orderLabel).OnClick(func() {
										updatePref(func(next *client.SidebarPrefs) { next.ProjectFirst = !next.ProjectFirst })
									}).Children(func() {
										myui.Text(orderLabel).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.Grow(1), s.MinWidth(0), s.MaxLines(1))
										glyph(icSwapVert, 14, colTextSecondary)
									})
								}
							})
						}

						// 3. Display switches (mode-appropriate only, zero disabled placeholders)
						myui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
							desktopPopoverSectionLabel(sideShow[lang])
							desktopPopoverSwitchRow(sideBranch[lang], !p.HideBranch, func() {
								updatePref(func(next *client.SidebarPrefs) { next.HideBranch = !next.HideBranch })
							})
							desktopPopoverSwitchRow(sideProvider[lang], !p.HideProvider, func() {
								updatePref(func(next *client.SidebarPrefs) { next.HideProvider = !next.HideProvider })
							})
							desktopPopoverSwitchRow(sideProjectIcon[lang], !p.HideProject, func() {
								updatePref(func(next *client.SidebarPrefs) { next.HideProject = !next.HideProject })
							})
							desktopPopoverSwitchRow(sideLocation[lang], !p.HideLocation, func() {
								updatePref(func(next *client.SidebarPrefs) { next.HideLocation = !next.HideLocation })
							})
							desktopPopoverSwitchRow(sideProjectFilter[lang], p.ShowFilter, func() {
								updatePref(func(next *client.SidebarPrefs) { next.ShowFilter = !next.ShowFilter })
							})
							desktopPopoverSwitchRow(sideCompact[lang], !p.Expanded, func() {
								updatePref(func(next *client.SidebarPrefs) { next.Expanded = !next.Expanded })
							})
							if !p.Recent {
								desktopPopoverSwitchRow(sideArchived[lang], p.ShowArchived, func() {
									updatePref(func(next *client.SidebarPrefs) { next.ShowArchived = !next.ShowArchived })
								})
								desktopPopoverSwitchRow(sideEmptyProjects[lang], p.ShowEmpty, func() {
									updatePref(func(next *client.SidebarPrefs) { next.ShowEmpty = !next.ShowEmpty })
								})
								desktopPopoverSwitchRow(sideKeepActiveChatsVisible[lang], !p.HideActive, func() {
									updatePref(func(next *client.SidebarPrefs) { next.HideActive = !next.HideActive })
								})
							}
						})

						// 4. Bottom one-shot actions (auto-close popover)
						myui.Column().Style(
							s.Width(s.Fill), s.Gap(2), s.Padding(8, 0, 0, 0),
							s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
						).Children(func() {
							if p.Recent {
								desktopPopoverActionRow(sideActivitySettings[lang], icSettings, func() {
									runAction(func() { a.visitSettings(settingsSecActivity) })
								})
							}
							desktopPopoverActionRow(sideAddProject[lang], icFolderPlus, func() {
								runAction(func() { a.openProjectPicker("", true, false) })
							})
							if !p.Recent {
								desktopPopoverActionRow(sideCreateSection[lang], icPlus, func() {
									runAction(a.createSidebarSection)
								})
							}
							desktopPopoverActionRow(sideMarkAllRead[lang], icCheckAll, func() {
								runAction(a.markAllSessionsRead)
							})
						})
					})
				})
			}

			panel.Children(func() {
				if compact {
					renderBody()
					return
				}
				myui.ScrollView().Scrollbars(false).Style(
					s.Width(s.Fill),
					s.Dynamic(func() s.Attr {
						h := a.ctx.Size().Get().Height
						return s.MaxHeight(max(180, h-72))
					}),
				).Children(renderBody)
			})
		}, myui.Placement{Side: myui.SideBottom, Align: s.Start, Offset: 4})
	})
}

func mobileSidebarSessionCount(v sidebarView) int {
	n := len(v.working) + len(v.sleeping) + len(v.archive)
	for _, g := range v.groups {
		n += len(g.sessions)
		for _, child := range g.children {
			n += len(child.sessions)
		}
	}
	return n
}

func (a *App) resetMobileSidebarFilters() {
	next := a.sidebarPrefs.Peek()
	next.ShowFilter = false
	next.Filter = client.SidebarGroupKey{}
	if !next.Recent && !next.ShowArchived {
		v := buildSidebar(a.hosts.Peek(), a.workspacesByH.Peek(), a.sessionsByH.Peek(), next, a.lang.Peek(), time.Now())
		if mobileSidebarSessionCount(v) == 0 {
			next.ShowArchived = true
			if !slices.Contains(next.OpenShelves, "archived") {
				next.OpenShelves = append(slices.Clone(next.OpenShelves), "archived")
			}
		}
	}
	a.saveSidebar(next)
}

func mobileSheetSwitchVisual(on bool) {
	trackBg := colSurfaceSubtle
	trackBorder := colHairlineFirm
	thumbBg := colSurfaceRaised
	justify := s.Start
	if on {
		trackBg = colPrimaryBg
		trackBorder = colPrimaryBg
		thumbBg = colPrimaryInk
		justify = s.End
	}
	myui.Row().Style(
		s.Width(36), s.Height(20), s.Radius(10), s.Padding(2),
		s.Align(s.Center), s.Justify(justify), s.NoShrink(true),
		s.Background(trackBg), s.BorderWidth(1), s.BorderColor(trackBorder),
	).Children(func() {
		myui.Box().Style(s.Width(14), s.Height(14), s.Radius(7), s.Background(thumbBg))
	})
}

func mobileSheetOptionRow(label string, leading *myui.SVG, disabled bool, trailing func(), onClick func()) {
	row := myui.Row().Style(
		s.Width(s.Fill), s.MinHeight(48), s.NoShrink(true),
		s.Padding(0, 12), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10),
		s.Radius(rheaRadiusControl),
		s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
		s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)),
		s.Cursor(s.CursorPointer),
	).Focusable().Role(myui.RoleButton).Label(label).Disabled(disabled).OnClick(onClick)
	row.Children(func() {
		myui.Row().Style(s.Align(s.Center), s.Gap(10), s.Grow(1), s.MinWidth(0)).Children(func() {
			if leading != nil {
				glyph(leading, 16, colTextSecondary)
			}
			myui.Text(label).Style(s.FontSize(14), s.TextColor(s.Palette.Text), s.Grow(1), s.MinWidth(0), s.MaxLines(1))
		})
		if trailing != nil {
			trailing()
		}
	})
}

func mobileSidebarSortLabel(p client.SidebarPrefs, lang Lang) string {
	switch {
	case p.ByCreated:
		return sideCreated[lang]
	case p.ByTitle:
		return sideTitle[lang]
	default:
		return sideLastUpdated[lang]
	}
}

func mobileSidebarOrganizeLabel(p client.SidebarPrefs, lang Lang) string {
	switch {
	case p.SkipProject && p.HideDevice:
		return sideNone[lang]
	case !p.SkipProject && !p.HideDevice:
		if !p.ProjectFirst {
			return sideByDevice[lang] + " · " + sideByProject[lang]
		}
		return sideByProject[lang] + " · " + sideByDevice[lang]
	case !p.HideDevice:
		return sideByDevice[lang]
	default:
		return sideByProject[lang]
	}
}

func (a *App) mobileViewOptionsSheet() {
	myui.DynamicOn(a.lang.Get, func(lang Lang) {
		pickerSheet(a.mobileViewOptions, sideSidebarViewOptions[lang], sheetList, lang, func(panel myui.Element) {
			pickerPages(stringsFor(lang).Back, func(push func(string, func())) {
				myui.Column().Style(s.Width(s.Fill)).Children(func() {
					// Sheet title header
					myui.Row().Style(
						s.Width(s.Fill), s.Padding(4, 12, 12, 12),
						s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
					).Children(func() {
						myui.Text(sideSidebarViewOptions[lang]).Style(s.FontSize(15), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
					})

					myui.Dynamic(func() {
						p := a.sidebarPrefs.Get()
						workspaces := a.workspacesByH.Get()
						filterLabel := sideAllProjects[lang]
						if p.ShowFilter && p.Filter.Host != "" {
							for _, ws := range workspaces[p.Filter.Host] {
								if ws.ID == p.Filter.Workspace && ws.Name != "" {
									filterLabel = ws.Name
									break
								}
							}
						}

						myui.Column().Style(s.Width(s.Fill), s.Padding(4, 0, 12, 0)).Children(func() {
							// Activity mode
							mobileSheetOptionRow(sideActivity[lang], nil, false, func() {
								if p.Recent {
									glyph(icCheck, 16, s.Palette.Text)
								}
							}, func() {
								next := a.sidebarPrefs.Peek()
								next.Recent = !next.Recent
								a.saveSidebar(next)
								if next.Recent {
									a.sweepAutoArchive(time.Now())
								}
							})
							myui.Divider()

							// Show archived
							mobileSheetOptionRow(sideArchived[lang], nil, p.Recent, func() {
								mobileSheetSwitchVisual(p.Recent || p.ShowArchived)
							}, func() {
								next := a.sidebarPrefs.Peek()
								next.ShowArchived = !next.ShowArchived
								a.saveSidebar(next)
							})
							myui.Divider()

							// Project filter
							mobileSheetOptionRow(filterLabel, nil, false, func() {
								glyph(icChevRight, 16, colTextSecondary)
							}, func() {
								push(sideProjectFilter[lang], func() {
									myui.Dynamic(func() {
										cur := a.sidebarPrefs.Get()
										hosts := a.hosts.Get()
										wsMap := a.workspacesByH.Get()
										setFilter := func(show bool, key client.SidebarGroupKey) {
											next := a.sidebarPrefs.Peek()
											next.ShowFilter = show
											next.Filter = key
											a.saveSidebar(next)
										}
										allActive := !cur.ShowFilter || cur.Filter.Host == ""
										mobileSheetOptionRow(sideAllProjects[lang], icFolder, false, func() {
											if allActive {
												glyph(icCheck, 16, s.Palette.Text)
											}
										}, func() {
											setFilter(false, client.SidebarGroupKey{})
										})
										for _, h := range hosts {
											h := h
											for _, ws := range wsMap[h.ID] {
												ws := ws
												key := client.SidebarGroupKey{Host: h.ID, Workspace: ws.ID}
												selected := cur.ShowFilter && cur.Filter == key
												myui.Divider()
												mobileSheetOptionRow(ws.Name+" · "+h.Name, icFolder, false, func() {
													if selected {
														glyph(icCheck, 16, s.Palette.Text)
													}
												}, func() {
													setFilter(true, key)
												})
											}
										}
									})
								})
							})
							myui.Divider()

							// Sort
							sortRowLabel := fmt.Sprintf("%s: %s", sideSort[lang], mobileSidebarSortLabel(p, lang))
							mobileSheetOptionRow(sortRowLabel, nil, p.Recent, func() {
								glyph(icChevRight, 16, colTextSecondary)
							}, func() {
								push(sideSort[lang], func() {
									myui.Dynamic(func() {
										cur := a.sidebarPrefs.Get()
										mobileSheetOptionRow(sideLastUpdated[lang], icArrowDown, cur.Recent, func() {
											if !cur.ByCreated && !cur.ByTitle {
												glyph(icCheck, 16, s.Palette.Text)
											}
										}, func() {
											next := a.sidebarPrefs.Peek()
											next.ByCreated = false
											next.ByTitle = false
											a.saveSidebar(next)
										})
										myui.Divider()
										mobileSheetOptionRow(sideCreated[lang], icPlus, cur.Recent, func() {
											if cur.ByCreated {
												glyph(icCheck, 16, s.Palette.Text)
											}
										}, func() {
											next := a.sidebarPrefs.Peek()
											next.ByCreated = true
											next.ByTitle = false
											a.saveSidebar(next)
										})
										myui.Divider()
										mobileSheetOptionRow(sideTitle[lang], icPencil, cur.Recent, func() {
											if cur.ByTitle {
												glyph(icCheck, 16, s.Palette.Text)
											}
										}, func() {
											next := a.sidebarPrefs.Peek()
											next.ByTitle = true
											next.ByCreated = false
											a.saveSidebar(next)
										})
									})
								})
							})
							myui.Divider()

							// Organize / Grouping
							orgRowLabel := fmt.Sprintf("%s: %s", sideOrganize[lang], mobileSidebarOrganizeLabel(p, lang))
							mobileSheetOptionRow(orgRowLabel, nil, p.Recent, func() {
								glyph(icChevRight, 16, colTextSecondary)
							}, func() {
								push(sideOrganize[lang], func() {
									myui.Dynamic(func() {
										cur := a.sidebarPrefs.Get()
										for _, device := range []bool{!cur.ProjectFirst, cur.ProjectFirst} {
											device := device
											label, icon, active := sideByProject[lang], icFolder, !cur.SkipProject
											if device {
												label, icon, active = sideByDevice[lang], icLaptop, !cur.HideDevice
											}
											mobileSheetOptionRow(label, icon, cur.Recent, func() {
												if active {
													glyph(icCheck, 16, s.Palette.Text)
												}
											}, func() {
												next := a.sidebarPrefs.Peek()
												if device {
													next.HideDevice = !next.HideDevice
												} else {
													next.SkipProject = !next.SkipProject
												}
												a.saveSidebar(next)
											})
											myui.Divider()
										}
										mobileSheetOptionRow(sideNone[lang], icArrowDown, cur.Recent, func() {
											if cur.SkipProject && cur.HideDevice {
												glyph(icCheck, 16, s.Palette.Text)
											}
										}, func() {
											next := a.sidebarPrefs.Peek()
											next.SkipProject = true
											next.HideDevice = true
											a.saveSidebar(next)
										})
									})
								})
							})
							myui.Divider()

							// Empty projects
							mobileSheetOptionRow(sideEmptyProjects[lang], nil, p.Recent, func() {
								mobileSheetSwitchVisual(p.ShowEmpty)
							}, func() {
								next := a.sidebarPrefs.Peek()
								next.ShowEmpty = !next.ShowEmpty
								a.saveSidebar(next)
							})
							myui.Divider()

							// Mark all as read
							mobileSheetOptionRow(sideMarkAllRead[lang], icCheckAll, false, nil, func() {
								a.mobileViewOptions.Set(false)
								a.markAllSessionsRead()
							})
						})
					})
				})
			})
		})
	})
}

func sidebarElapsed(raw string, lang Lang) string {
	if lang != LangZH {
		return raw
	}
	if raw == "now" {
		return "刚刚"
	}
	for _, unit := range [][2]string{{"h", "时"}, {"m", "分"}, {"d", "天"}} {
		if strings.HasSuffix(raw, unit[0]) {
			return strings.TrimSuffix(raw, unit[0]) + unit[1]
		}
	}
	return raw
}

func formatSessionElapsed(sess client.Session, now time.Time, lang Lang) string {
	if sess.UpdatedAt.IsZero() {
		return sidebarElapsed(sess.ElapsedLabel, lang)
	}
	return relativeTimeLabel(sess.UpdatedAt.Unix(), "", now, lang, true)
}

func (a *App) snooze(key client.SessionKey, until time.Time) {
	p := a.sidebarPrefs.Peek()
	now := time.Now()
	if !until.IsZero() {
		sessions := a.sessionsByH.Peek()[key.HostID]
		childApproval := parentNeedsApprovalMap(sessions)[key.SessionID]
		for _, sess := range sessions {
			if sess.Key() == key && (sidebarBusy(sess, 0) || sidebarNeedsUser(sess, childApproval)) ||
				sess.ParentSessionID == key.SessionID && isSubagentActive(sess.State) {
				return
			}
		}
	}
	before := len(p.Snoozed)
	p.Snoozed = slices.DeleteFunc(slices.Clone(p.Snoozed), func(v client.SidebarSnooze) bool { return v.Key == key || !v.Until.After(now) })
	if until.IsZero() && before == len(p.Snoozed) {
		return
	}
	if !until.IsZero() {
		a.clearSessionRename(key)
		p.Snoozed = append(p.Snoozed, client.SidebarSnooze{Key: key, Until: until})
	}
	a.saveSidebar(p)
}

func choiceLabel(label string, checked bool) {
	myui.Text(label).Style(s.FontSize(13), s.Grow(1), s.MinWidth(0), s.MaxLines(1))
	if checked {
		myui.Icon(icCheck).Style(s.Width(14), s.Height(14), s.NoShrink(true))
	}
}

func menuChoice(label string, checked bool) func(myui.MenuItemContent) {
	return func(myui.MenuItemContent) {
		myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() { choiceLabel(label, checked) })
	}
}

func styleActionMenu(m *myui.Menu) {
	m.MaxWidth(230).Style(menuSurface(), s.Width(230), popoverMotion()).ItemStyle(actionRowStyle())
}

func (a *App) openProjectReviews() {
	host := a.chatTargetHostPeek().ID
	ws := myui.Untrack(a.currentWorkspace).ID
	manager, ok := a.client.(client.SessionLocationManager)
	unavailable := func() {
		a.notifyToast(sideReviewsUnavailable[a.lang.Peek()], "error")
	}
	if !ok || ws == "" {
		unavailable()
		return
	}
	ctx := a.ctx
	go func() {
		trees, err := manager.Worktrees(context.Background(), host, ws)
		ctx.Post(func() {
			if host != a.chatTargetHostPeek().ID || ws != myui.Untrack(a.currentWorkspace).ID {
				return
			}
			if err != nil {
				a.setClientErr(err)
				return
			}
			if len(trees) == 0 {
				unavailable()
				return
			}
			link := protocol.ReviewURL(trees[0].Repository)
			if link == "" {
				unavailable()
				return
			}
			ctx.OpenURLThen(link, func(err error) {
				if err != nil {
					a.setClientErr(err)
				}
			})
		})
	}()
}
