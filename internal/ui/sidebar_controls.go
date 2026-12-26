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

type sidebarLevel bool

var (
	icGrip       = parseIcon(`<path stroke-width="3" d="M9 5h.1M15 5h.1M9 12h.1M15 12h.1M9 19h.1M15 19h.1"/>`)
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
		for _, svg := range []*myui.SVG{icGrip, icPencil, icPin, icCopy, icMoon, settingsIcons[settingsSecActivity], icFolderPlus, icArchive, icTrash, icFolder, icFile, icLaptop, icPlus, icSettings, icGitBranch, icCpu, icEye, icArrowDown, icPointer, icPull, icProjPalette, icExternal, icClose, icMinus, icShieldCheck, icShieldOff, icDone, icCheckAll, icUnreadDot, icSplitRight, icSplitDown} {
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
	menuTriggerRow().Style(s.Width(toolbarControl), s.Height(toolbarControl), s.Align(s.Center), s.Justify(s.Center), s.Radius(rheaRadiusControl), s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Label(func() string { return sideSidebarViewOptions[a.lang.Get()] }).PopoverMenuButton(func(m *myui.Menu) {
		lang := a.lang.Peek()
		p := a.sidebarPrefs.Peek()
		item := func(text [2]string, ic *myui.SVG) *myui.MenuItem {
			return m.Item(text[lang]).Icon(sidebarIcons[ic])
		}
		toggle := func(text [2]string, ic *myui.SVG, v *bool, invert bool) *myui.MenuItem {
			return item(text, ic).Content(menuChoice(text[lang], *v != invert)).OnClick(func() { p = a.sidebarPrefs.Peek(); *v = !*v; a.saveSidebar(p) })
		}
		heading := func(text [2]string) { m.Separator(); m.Item(text[lang]).Disabled(true) }
		styleActionMenu(m)
		item(sideActivity, settingsIcons[settingsSecActivity]).Content(menuChoice(sideActivity[lang], p.Recent)).OnClick(func() {
			next := a.sidebarPrefs.Peek()
			next.Recent = !next.Recent
			a.saveSidebar(next)
			if next.Recent {
				a.sweepAutoArchive(time.Now())
			}
		})
		item(sideActivitySettings, icSettings).OnClick(func() {
			a.visitSettings(settingsSecActivity)
		})
		item(sideAddProject, icFolderPlus).OnClick(func() { a.openProjectPicker("", true, false) })
		item(sideMarkAllRead, icCheckAll).OnClick(a.markAllSessionsRead)
		heading(sideOrganize)
		for _, device := range []bool{!p.ProjectFirst, p.ProjectFirst} {
			label, icon, hidden := sideByProject, icFolder, p.SkipProject
			if device {
				label, icon, hidden = sideByDevice, icLaptop, p.HideDevice
			}
			if !p.Recent {
				icon = icGrip
			}
			entry := item(label, icon).Content(menuChoice(label[lang], !hidden)).Disabled(p.Recent).OnClick(func() {
				next := a.sidebarPrefs.Peek()
				if device {
					next.HideDevice = !next.HideDevice
				} else {
					next.SkipProject = !next.SkipProject
				}
				a.saveSidebar(next)
			})
			if !p.Recent {
				entry.Content(func(myui.MenuItemContent) {
					myui.Row().Style(s.Width(s.Fill), s.Height(28), s.Align(s.Center)).Drag(sidebarLevel(device)).OnDrop(func(from sidebarLevel, _ myui.Point) {
						if bool(from) != device {
							next := a.sidebarPrefs.Peek()
							next.ProjectFirst = !next.ProjectFirst
							a.saveSidebar(next)
						}
					}).Children(func() { choiceLabel(label[lang], !hidden) })
				})
			}
		}
		item(sideNone, icArrowDown).Content(menuChoice(sideNone[lang], p.SkipProject && p.HideDevice)).Disabled(p.Recent).OnClick(func() { p = a.sidebarPrefs.Peek(); p.SkipProject = true; p.HideDevice = true; a.saveSidebar(p) })
		heading(sideSort)
		item(sideLastUpdated, icArrowDown).Content(menuChoice(sideLastUpdated[lang], !p.ByCreated && !p.ByTitle)).Disabled(p.Recent).OnClick(func() { p = a.sidebarPrefs.Peek(); p.ByCreated = false; p.ByTitle = false; a.saveSidebar(p) })
		item(sideCreated, icPlus).Content(menuChoice(sideCreated[lang], p.ByCreated)).Disabled(p.Recent).OnClick(func() { p = a.sidebarPrefs.Peek(); p.ByCreated = true; p.ByTitle = false; a.saveSidebar(p) })
		item(sideTitle, icPencil).Content(menuChoice(sideTitle[lang], p.ByTitle)).Disabled(p.Recent).OnClick(func() { p = a.sidebarPrefs.Peek(); p.ByTitle = true; p.ByCreated = false; a.saveSidebar(p) })
		heading(sideShow)
		toggle(sideBranch, icGitBranch, &p.HideBranch, true)
		toggle(sideProvider, icCpu, &p.HideProvider, true)
		toggle(sideProjectIcon, icPointer, &p.HideProject, true)
		toggle(sideLocation, icLaptop, &p.HideLocation, true)
		toggle(sideKeepActiveChatsVisible, icEye, &p.HideActive, true).Disabled(p.Recent)
		toggle(sideProjectFilter, icFolder, &p.ShowFilter, false)
		if p.Recent {
			item(sideArchived, icArchive).Content(menuChoice(sideArchived[lang], true)).Disabled(true)
		} else {
			toggle(sideArchived, icArchive, &p.ShowArchived, false)
		}
		toggle(sideEmptyProjects, icFolder, &p.ShowEmpty, false).Disabled(p.Recent)
		m.Separator()
		toggle(sideCompact, icArrowDown, &p.Expanded, true)
		if !p.Recent {
			item(sideCreateSection, icPlus).OnClick(a.createSidebarSection)
		}
	}).Children(func() { glyph(icDots, 15, colTextSecondary) })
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
		pickerSheet(a.mobileViewOptions, sideSidebarViewOptions[lang], sheetList, func(panel myui.Element) {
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
