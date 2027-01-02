package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

const (
	settingsSecAppearance    = 0
	settingsSecHosts         = 1
	settingsSecProviders     = 2
	settingsSecWorkspaces    = 3
	settingsSecShortcuts     = 4
	settingsSecActivity      = 5
	settingsSecWorktrees     = 6
	settingsSecGeneral       = 7
	settingsSecConversation  = 8
	settingsSecNotifications = 9
	settingsSecDevTools      = 10
)

// Shared by the sidebar, the search palette and the settings navigation.
var settingsIcons = [...]*myui.SVG{
	settingsSecAppearance:    icPalette,
	settingsSecHosts:         icServer,
	settingsSecProviders:     icCpu,
	settingsSecWorkspaces:    icFolder,
	settingsSecShortcuts:     icKeyboard,
	settingsSecActivity:      icInbox,
	settingsSecWorktrees:     icWorktree,
	settingsSecGeneral:       icSettings,
	settingsSecConversation:  icChat,
	settingsSecNotifications: icBell,
	settingsSecDevTools:      icTerminal,
}

// desktopSettingsView shares the exact same rail width & 6px divider geometry as sidebarShell
// so switching between Chat and Settings keeps both the left rail and right inset canvas aligned.
func (a *App) desktopSettingsView(minW, maxW, mainMinW float32) {
	dragging := myui.NewSignal(false)
	shellRow := myui.Row().Style(
		s.Direction(s.Horizontal), s.Width(s.Fill), s.Height(s.Fill),
		s.MinWidth(0), s.MinHeight(0),
		viewFadeMotion(),
	)
	rowSize := shellRow.Size()
	shellRow.Children(func() {
		myui.Column().Style(
			s.Width(func() float32 {
				return clampSidebarWidth(a.sidebarWidth.Get(), rowSize.Get().Width, minW, maxW, mainMinW)
			}),
			s.NoShrink(true), s.Height(s.Fill),
		).Children(func() {
			myui.Column().Style(s.Padding(8, 8, 12, 8), s.Gap(12), s.Grow(1), s.MinHeight(0)).Children(func() {
				// Top "← Back to chat" button
				backRow := myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8),
					s.Height(32), s.Padding(0, 8), s.Radius(rheaRadiusControl),
					s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer),
				).Focusable().Role(myui.RoleButton).Label(func() string { return a.str().Back }).
					OnClick(func() { a.leaveSettings() })
				backRow.Children(func() {
					glyph(icArrowLeft, 16, colTextSecondary)
					myui.Text(func() string { return a.str().BackToChat }).Style(
						s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(colTextSecondary),
					)
				})

				a.settingsSearchField(a.settingsSearch, func() string { return a.str().SearchSettingsHint }, s.Width(s.Fill))
				// Grouped navigation items
				debouncedSettingsSearch := debouncedString(a.settingsSearch, searchDebounceDelay)
				myui.ScrollView().Scrollbars(false).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
					myui.Dynamic(func() {
						cp := a.str()
						lang := a.lang.Get()
						q := strings.ToLower(strings.TrimSpace(debouncedSettingsSearch.Get()))

						myui.Column().Style(s.Gap(16), s.Padding(4, 0)).Children(func() {
							showApp := settingsSectionMatches(cp, lang, q, settingsSecAppearance)
							showGeneral := settingsSectionMatches(cp, lang, q, settingsSecGeneral)
							showConv := settingsSectionMatches(cp, lang, q, settingsSecConversation)
							showNotif := settingsSectionMatches(cp, lang, q, settingsSecNotifications)
							showActivity := settingsSectionMatches(cp, lang, q, settingsSecActivity)
							showKeys := settingsSectionMatches(cp, lang, q, settingsSecShortcuts)
							if showApp || showGeneral || showConv || showNotif || showActivity || showKeys {
								myui.Column().Style(s.Gap(2)).Children(func() {
									settingsGroupLabel(cp.SettingsGroupPersonal)
									if showApp {
										settingsNavRow(settingsIcons[settingsSecAppearance], func() string { return a.str().Appearance }, func() bool { return a.settingsSection.Get() == settingsSecAppearance }, func() {
											a.visitSettings(settingsSecAppearance)
										})
									}
									if showGeneral {
										settingsNavRow(settingsIcons[settingsSecGeneral], func() string { return genPageTitle[a.lang.Get()] }, func() bool { return a.settingsSection.Get() == settingsSecGeneral }, func() {
											a.visitSettings(settingsSecGeneral)
										})
									}
									if showConv {
										settingsNavRow(settingsIcons[settingsSecConversation], func() string { return convPageTitle[a.lang.Get()] }, func() bool { return a.settingsSection.Get() == settingsSecConversation }, func() {
											a.visitSettings(settingsSecConversation)
										})
									}
									if showNotif {
										settingsNavRow(settingsIcons[settingsSecNotifications], func() string { return notifPageTitle[a.lang.Get()] }, func() bool { return a.settingsSection.Get() == settingsSecNotifications }, func() {
											a.visitSettings(settingsSecNotifications)
										})
									}
									if showActivity {
										settingsNavRow(settingsIcons[settingsSecActivity], func() string { return sideActivity[a.lang.Get()] }, func() bool { return a.settingsSection.Get() == settingsSecActivity }, func() {
											a.visitSettings(settingsSecActivity)
										})
									}
									if showKeys {
										settingsNavRow(settingsIcons[settingsSecShortcuts], func() string { return a.str().Shortcuts }, func() bool { return a.settingsSection.Get() == settingsSecShortcuts }, func() {
											a.visitSettings(settingsSecShortcuts)
										})
									}
								})
							}

							showHosts := settingsSectionMatches(cp, lang, q, settingsSecHosts)
							showProviders := settingsSectionMatches(cp, lang, q, settingsSecProviders)
							showWorkspaces := settingsSectionMatches(cp, lang, q, settingsSecWorkspaces)
							showWorktrees := settingsSectionMatches(cp, lang, q, settingsSecWorktrees)
							showDevTools := settingsSectionMatches(cp, lang, q, settingsSecDevTools)
							if showHosts || showProviders || showWorkspaces || showWorktrees || showDevTools {
								myui.Column().Style(s.Gap(2)).Children(func() {
									settingsGroupLabel(cp.SettingsGroupDevices)
									if showHosts {
										settingsNavRow(settingsIcons[settingsSecHosts], func() string { return a.str().Devices }, func() bool { return a.settingsSection.Get() == settingsSecHosts }, func() {
											a.visitSettings(settingsSecHosts)
										})
									}
									if showProviders {
										settingsNavRow(settingsIcons[settingsSecProviders], func() string { return a.str().Agents }, func() bool { return a.settingsSection.Get() == settingsSecProviders }, func() {
											a.visitSettings(settingsSecProviders)
										})
									}
									if showWorkspaces {
										settingsNavRow(settingsIcons[settingsSecWorkspaces], func() string { return a.str().Workspaces }, func() bool { return a.settingsSection.Get() == settingsSecWorkspaces }, func() {
											a.visitSettings(settingsSecWorkspaces)
										})
									}
									if showWorktrees {
										settingsNavRow(settingsIcons[settingsSecWorktrees], func() string { return worktreesPageTitle[a.lang.Get()] }, func() bool { return a.settingsSection.Get() == settingsSecWorktrees }, func() {
											a.visitSettings(settingsSecWorktrees)
										})
									}
									if showDevTools {
										settingsNavRow(settingsIcons[settingsSecDevTools], func() string { return devToolsPageTitle[a.lang.Get()] }, func() bool { return a.settingsSection.Get() == settingsSecDevTools }, func() {
											a.visitSettings(settingsSecDevTools)
										})
									}
								})
							}
						})
					})
				})
			})
		})
		a.sidebarDivider(shellRow, minW, maxW, mainMinW, nil, dragging)
		myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
			a.framedSurface(func() {
				myui.ScrollView().Style(s.Grow(1), s.Width(s.Fill), s.Height(s.Fill), s.Background(colCanvasSubtle)).Children(func() {
					myui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Padding(32, 32)).Children(func() {
						myui.Column().Style(s.Width(s.Fill), s.MaxWidth(620), s.Gap(20)).Children(func() {
							myui.DynamicOn(a.settingsSection.Get, func(sec int) {
								myui.Column().Style(s.Width(s.Fill), s.Gap(20), viewFadeMotion()).Children(func() {
									myui.Dynamic(func() {
										a.renderSettingsSection(sec, false)
									})
								})
							})
						})
					})
				})
			})
		})
	})
}

func settingsSectionMatches(cp copySet, lang Lang, q string, sec int) bool {
	if q == "" {
		return true
	}
	matches := func(terms ...string) bool {
		for _, t := range terms {
			if strings.Contains(strings.ToLower(t), q) {
				return true
			}
		}
		return false
	}
	switch sec {
	case settingsSecAppearance:
		return matches(cp.Appearance, cp.Language, cp.ThemeDark, cp.ThemeLight, "appearance", "theme", "language", appearanceExtraTerms[0], appearanceExtraTerms[1])
	case settingsSecGeneral:
		return matches(genPageTitle[lang], genSearchTerms[0], genSearchTerms[1])
	case settingsSecConversation:
		return matches(convPageTitle[lang], convSearchTerms[0], convSearchTerms[1])
	case settingsSecNotifications:
		return matches(notifPageTitle[lang], notifSearchTerms[0], notifSearchTerms[1])
	case settingsSecActivity:
		return matches(sideActivity[lang], actViewLabel[lang], actWorkingLabel[lang], actSleepLabel[lang], actArchiveLabel[lang], actSearchTerms[0], actSearchTerms[1])
	case settingsSecShortcuts:
		return matches(cp.Shortcuts, cp.EnterToSend, "shortcuts", "keyboard")
	case settingsSecHosts:
		return matches(cp.Devices, cp.AddRemoteHost, "devices", "hosts", "remote", "wss")
	case settingsSecProviders:
		return matches(cp.Agents, "claude", "codex", "providers", "runtime", titleModelHeading[LangZH], titleModelHeading[LangEN], "标题", "title model", "title generation", "提交信息", "起草", "commit", "PR")
	case settingsSecWorkspaces:
		return matches(cp.Workspaces, cp.AddProject, "项目", "文件夹", "重命名", "移除", "workspaces", "projects", "folders", "rename", "remove")
	case settingsSecWorktrees:
		return matches(worktreesPageTitle[lang], cleanupTitle[lang], cleanupDelSessTitle[lang], cleanupMergedTitle[lang], cleanupInactTitle[lang], cleanupSearchTerms[0], cleanupSearchTerms[1])
	case settingsSecDevTools:
		return matches(devToolsPageTitle[lang], devToolsSearchTerms[0], devToolsSearchTerms[1])
	default:
		return false
	}
}

func (a *App) renderSettingsSection(sec int, mobile bool) {
	switch sec {
	case settingsSecGeneral:
		a.settingsGeneralSection()
	case settingsSecConversation:
		a.settingsConversationSection()
	case settingsSecNotifications:
		a.settingsNotificationsSection()
	case settingsSecActivity:
		a.settingsActivitySection()
	case settingsSecHosts:
		a.settingsHostsSection(mobile)
	case settingsSecProviders:
		a.settingsProvidersSection()
	case settingsSecWorkspaces:
		a.settingsWorkspacesSection()
	case settingsSecWorktrees:
		a.settingsWorktreesSection()
	case settingsSecDevTools:
		a.settingsDevToolsSection()
	case settingsSecShortcuts:
		a.settingsShortcutsSection()
	default:
		a.settingsAppearanceSection()
	}
}

func settingsGroupLabel(title string) {
	myui.Text(title).Style(
		s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(colTextTertiary),
		s.Padding(4, 8, 4, 8),
	)
}

// mobileSettingsContent renders a 2-level indexed settings flow inside a mobile bottom Sheet:
// Level 1 shows search + DEVICE (with Hosts first for fast remote pairing) and PERSONAL cards;
// Level 2 drills into a single section detail view with a 48 DIP back header.
func (a *App) mobileSettingsContent() {
	debouncedSettingsSearch := debouncedString(a.settingsSearch, searchDebounceDelay)

	myui.Column().Style(s.Width(s.Fill), s.Gap(14)).Hidden(func() bool {
		return a.mobileSettingsSection.Get() >= 0
	}).Children(func() {
		// Sheet top bar: Settings title + circular close button
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.Width(s.Fill), s.Padding(2, 2, 0, 2),
		).Children(func() {
			myui.Text(func() string { return a.str().Settings }).Style(
				s.FontSize(22), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text),
			)
			mobileIconBtn(icClose, func() string { return [2]string{"关闭", "Close"}[a.lang.Get()] }, func() {
				a.leaveSettings()
			}).Style(s.Background(colSurfaceSubtle))
		})

		// Touch-friendly search bar
		myui.Row().Style(
			s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Height(44),
			s.Padding(0, 8, 0, 12), s.Radius(rheaRadiusField),
			s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colControlBorder),
		).Children(func() {
			glyph(icSearch, 16, colTextTertiary)
			myui.TextInputBase(a.settingsSearch).
				Placeholder(func() string { return a.str().SearchSettingsHint }).
				Label(func() string { return a.str().SearchSettingsHint }).
				Style(s.Grow(1), s.MinWidth(0), s.Height(40), s.Padding(0), s.FontSize(14))
			clearSearch(a.settingsSearch, a.lang.Peek())
		})

		// Grouped section cards (DEVICE first, then PERSONAL)
		myui.Dynamic(func() {
			cp := a.str()
			lang := a.lang.Get()
			q := strings.ToLower(strings.TrimSpace(debouncedSettingsSearch.Get()))
			targetHost := a.settingsTargetHost()
			hostSummary := ""
			if targetHost.ID != "" {
				hostSummary = targetHost.Name + " · " + connLabel(cp, targetHost.ConnState)
			}

			type mobileSecItem struct {
				sec     int
				title   string
				summary string
			}
			filterItems := func(all []mobileSecItem) []mobileSecItem {
				var out []mobileSecItem
				for _, it := range all {
					if settingsSectionMatches(cp, lang, q, it.sec) {
						out = append(out, it)
					}
				}
				return out
			}
			deviceItems := filterItems([]mobileSecItem{
				{settingsSecHosts, cp.Devices, hostSummary},
				{settingsSecProviders, cp.Agents, ""},
				{settingsSecWorkspaces, cp.Workspaces, ""},
				{settingsSecWorktrees, worktreesPageTitle[lang], ""},
				{settingsSecDevTools, devToolsPageTitle[lang], ""},
			})
			personalItems := filterItems([]mobileSecItem{
				{settingsSecAppearance, cp.Appearance, ""},
				{settingsSecGeneral, genPageTitle[lang], ""},
				{settingsSecConversation, convPageTitle[lang], ""},
				{settingsSecNotifications, notifPageTitle[lang], ""},
				{settingsSecActivity, sideActivity[lang], ""},
				{settingsSecShortcuts, cp.Shortcuts, ""},
			})

			renderGroup := func(heading string, items []mobileSecItem) {
				if len(items) == 0 {
					return
				}
				myui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
					myui.Text(heading).Style(
						s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(colTextTertiary),
						s.Padding(0, 4),
					)
					myui.Column().Style(groupCard()).Children(func() {
						for i, it := range items {
							it := it
							borderBottom := float32(0)
							if i < len(items)-1 {
								borderBottom = 1
							}
							row := myui.Row().Style(
								s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
								s.Width(s.Fill), s.MinHeight(48), s.Padding(0, 14), s.Gap(10),
								s.BorderWidth(0, 0, borderBottom, 0), s.BorderColor(colHairline),
								s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
								s.Cursor(s.CursorPointer),
							).Focusable().Role(myui.RoleButton).Label(it.title).OnClick(func() {
								a.settingsSection.Set(it.sec)
								a.mobileSettingsSection.Set(it.sec)
							})
							row.Children(func() {
								myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(12), s.MinWidth(0), s.Grow(1)).Children(func() {
									glyph(settingsIcons[it.sec], 16, colBarInk)
									myui.Text(it.title).Style(
										s.FontSize(15), s.FontWeight(s.Regular), s.TextColor(s.Palette.Text),
										s.MaxLines(1), s.MinWidth(0),
									)
								})
								myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
									if it.summary != "" {
										myui.Text(it.summary).Style(
											s.FontSize(13), s.TextColor(colTextSecondary), s.MaxLines(1),
										)
									}
									glyph(icChevRight, 15, colTextTertiary)
								})
							})
						}
					})
				})
			}

			myui.Column().Style(s.Width(s.Fill), s.Gap(18)).Children(func() {
				if len(deviceItems) == 0 && len(personalItems) == 0 {
					emptyMessage(icSearch, [2]string{"没有匹配的设置项", "No matching settings"}[lang], "")
					return
				}
				renderGroup(cp.SettingsGroupDevices, deviceItems)
				renderGroup(cp.SettingsGroupPersonal, personalItems)
			})
		})
	})

	myui.Dynamic(func() {
		sec := a.mobileSettingsSection.Get()
		if sec < 0 {
			return
		}
		pop := func() {
			proceed := func() {
				a.stopShortcutRecording()
				a.mobileSettingsSection.Set(mobileSettingsIndex)
			}
			if sec == settingsSecWorktrees && !a.shellApp().worktreeProjectGuard.guardLeave(proceed) {
				return
			}
			proceed()
		}
		myui.Column().Style(
			s.Width(s.Fill), s.Gap(14),
			drilldownPageMotion(),
		).OverlayShortcut(0, myui.KeyEscape, pop).Children(func() {
			myui.Row().Style(
				s.Width(s.Fill), s.Height(48), s.Align(s.Center), s.Gap(8),
				s.Padding(0, 10), s.Radius(rheaRadiusControl),
				s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
				s.Cursor(s.CursorPointer),
			).Focusable().Role(myui.RoleButton).Label(func() string { return a.str().Back }).OnClick(pop).Children(func() {
				glyph(icChevLeft, 16, colBarInk)
				myui.Text(func() string { return a.str().Settings }).Style(
					s.FontSize(15), s.FontWeight(s.Semibold), s.MaxLines(1), s.MinWidth(0),
				)
			})
			myui.Dynamic(func() {
				a.renderSettingsSection(sec, true)
			})
		})
	})
}

func settingsNavRow(ic *myui.SVG, label func() string, active func() bool, onClick func()) {
	r := myui.Row().Style(s.Dynamic(func() s.Attr {
		return s.Of(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8),
			s.Height(32), s.Padding(0, 8), s.Radius(rheaRadiusControl),
			selectableRow(active()), s.Pressed(s.Background(colBarPressed)),
			s.Cursor(s.CursorPointer),
		)
	})).Focusable().Role(myui.RoleButton).Label(label).OnClick(onClick)
	r.Children(func() {
		glyph(ic, 16, colBarInk)
		myui.Text(label).Style(s.Dynamic(func() s.Attr {
			col := colTextSecondary
			w := s.Regular
			if active() {
				col = s.Palette.Text
				w = s.Medium
			}
			return s.Of(s.FontSize(13), s.FontWeight(w), s.TextColor(col))
		}))
	})
}

func (a *App) settingsAppearanceSection() {
	cp := a.str()
	curTheme := a.themeMode.Get()
	curLang := a.lang.Get()

	myui.Column().Style(s.Gap(20)).Children(func() {
		settingsTitle(cp.Appearance)

		// Card 1: Theme Mode + Live Visual Preview Cards (matching zeron-10-settings-appearance.png)
		myui.Column().Style(groupCard()).Children(func() {
			settingsGroupRow(cp.ThemeModeTitle, cp.ThemeModeSub, true, func() {
				segmentedPillTrack(func() {
					segmentedPillChoice(cp.ThemeSystem, curTheme == ThemeSystem, func() { a.setThemeMode(ThemeSystem) })
					segmentedPillChoice(cp.ThemeLight, curTheme == ThemeLight, func() { a.setThemeMode(ThemeLight) })
					segmentedPillChoice(cp.ThemeDark, curTheme == ThemeDark, func() { a.setThemeMode(ThemeDark) })
				})
			})

			// Live native Light / Dark visual preview thumbnails
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Padding(16), s.Gap(12), s.Wrap(true),
			).Children(func() {
				themePreviewCard(cp.ThemeLight, false, curTheme == ThemeLight, func() { a.setThemeMode(ThemeLight) })
				themePreviewCard(cp.ThemeDark, true, curTheme == ThemeDark, func() { a.setThemeMode(ThemeDark) })
			})
		})

		// Card 2: Dedicated Language Card (cleanly separated from Theme)
		myui.Column().Style(groupCard()).Children(func() {
			settingsGroupRow(cp.Language, cp.LanguageSub, false, func() {
				segmentedPillTrack(func() {
					segmentedPillChoice("简体中文", curLang == LangZH, func() { a.setLang(LangZH) })
					segmentedPillChoice("English", curLang == LangEN, func() { a.setLang(LangEN) })
				})
			})
		})

		a.settingsAppearanceExtraCards()
	})
}

func (a *App) settingsActivitySection() {
	lang := a.lang.Get()
	myui.Watch(a.activityRecentSig.Get, func(on, _ bool) {
		p := a.sidebarPrefs.Peek()
		if on != p.Recent {
			p.Recent = on
			a.saveSidebar(p)
			if on {
				a.sweepAutoArchive(time.Now())
			}
		}
	})
	myui.Watch(a.activityWorkingSig.Get, func(on, _ bool) {
		p := a.sidebarPrefs.Peek()
		if on != p.WorkingShelf {
			p.WorkingShelf = on
			a.saveSidebar(p)
		}
	})

	isOff := func() bool { return !a.activityRecentSig.Get() }

	myui.Column().Style(s.Gap(20)).Children(func() {
		myui.Column().Style(s.Gap(4)).Children(func() {
			settingsTitle(sideActivity[lang])
			myui.Text(actSettingsDesc[lang]).Style(s.FontSize(13), s.TextColor(colTextSecondary))
		})

		// Card 1: Activity sidebar master switch
		myui.Column().Style(groupCard()).Children(func() {
			settingsGroupRow(actViewLabel[lang], actViewDesc[lang], false, func() {
				myui.Switch(a.activityRecentSig, "").Label(actViewLabel[lang])
			})
		})

		// Section 2: Activity list behavior (Working shelf + Sleep info)
		myui.Column().Style(s.Gap(8)).Children(func() {
			myui.Text(sideActivity[lang]).Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.Padding(0, 2))
			myui.Column().Style(groupCard()).Disabled(isOff).Children(func() {
				settingsGroupRow(actWorkingLabel[lang], actWorkingDesc[lang], true, func() {
					myui.Switch(a.activityWorkingSig, "").Label(actWorkingLabel[lang])
				})
				settingsGroupRow(actSleepLabel[lang], actSleepDesc[lang], false, func() {})
			})
		})

		// Section 3: Archiving (Auto-archive idle chats)
		myui.Column().Style(s.Gap(8)).Children(func() {
			myui.Row().Style(settingsHeader()).Children(func() {
				myui.Text(actArchiveSection[lang]).Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.Padding(0, 2))
				if _, ok := a.client.(organizationClient); ok {
					a.settingsHostSwitcherPill()
				}
			})
			myui.Column().Style(groupCard()).Disabled(isOff).Children(func() {
				settingsGroupRow(actArchiveLabel[lang], actArchiveDesc[lang], false, func() {
					sel := menuTriggerRow().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
						s.Width(160), s.Height(32), s.Padding(0, 12), s.Radius(rheaRadiusControl), s.NoShrink(true),
						s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colControlBorder),
						s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer),
					).Focusable().Role(myui.RoleButton).Label(actArchiveLabel[lang]).PopoverMenuButton(func(m *myui.Menu) {
						curLang := a.lang.Peek()
						host := a.settingsTargetHostPeek().ID
						curDays := a.sidebarPrefs.Peek().ArchiveAfterDays
						styleActionMenu(m)
						for _, days := range activityArchiveAfterOptions {
							days := days
							label := archiveAfterLabel(curLang, days)
							m.Item(label).Content(menuChoice(label, curDays == days)).OnClick(func() {
								p := a.sidebarPrefs.Peek()
								if host == "" || host != a.settingsTargetHostPeek().ID {
									a.setClientErr(client.ErrHostNotFound)
									return
								}
								if p.ArchiveAfterDays != days {
									p.ArchiveAfterDays = days
									a.saveSidebar(p)
									a.sweepAutoArchive(time.Now())
								}
							})
						}
					})
					sel.Children(func() {
						myui.Text(func() string {
							return archiveAfterLabel(a.lang.Get(), a.sidebarPrefs.Get().ArchiveAfterDays)
						}).Style(s.FontSize(13), s.TextColor(s.Palette.Text), s.NoWrap(true))
						glyph(icChevDown, 13, colTextSecondary)
					})
				})
			})
		})
	})
}

func themePreviewCard(label string, dark bool, selected bool, onClick func()) {
	// Fixed per-appearance values: a preview card shows the other theme too,
	// so it must not resolve LightDark tokens against the window.
	shellBg := s.Hex(shellLight)
	canvasBg := s.Hex(canvasLight)
	barInk := s.RGBA(10, 10, 10, 0.14)
	cardBg := s.Hex(raisedLight)
	if dark {
		shellBg = s.Hex(shellDark)
		canvasBg = s.Hex(canvasDark)
		barInk = s.RGBA(255, 255, 255, 0.16)
		cardBg = s.Hex(raisedDark)
	}
	edge := colControlBorder
	if selected {
		edge = colAccentTint
	}
	card := myui.Column().Style(
		s.Grow(1), s.MinWidth(140), s.Gap(8), s.Hover(s.Opacity(0.92)), s.Pressed(s.Opacity(0.8)), s.Cursor(s.CursorPointer),
	).Focusable().Role(myui.RoleButton).Label(label + " preview").OnClick(onClick)
	card.Children(func() {
		// Mini-window thumbnail matching Rhea sidebar-inset hierarchy
		myui.Column().Style(
			s.Width(s.Fill), s.Height(80), s.Radius(rheaRadiusField), s.Padding(6), s.Gap(4),
			s.Background(shellBg), s.BorderWidth(1), s.BorderColor(edge),
		).Children(func() {
			// Mini traffic dots
			myui.Row().Style(s.Direction(s.Horizontal), s.Gap(3), s.Padding(0, 2)).Children(func() {
				myui.Box().Style(s.Width(5), s.Height(5), s.Radius(2.5), s.Background(barInk))
				myui.Box().Style(s.Width(5), s.Height(5), s.Radius(2.5), s.Background(barInk))
				myui.Box().Style(s.Width(5), s.Height(5), s.Radius(2.5), s.Background(barInk))
			})
			// Mini sidebar on outer shell + inset workbench canvas
			myui.Row().Style(s.Direction(s.Horizontal), s.Grow(1), s.Gap(4)).Children(func() {
				myui.Column().Style(s.Width(38), s.Height(s.Fill), s.Padding(4), s.Gap(4)).Children(func() {
					myui.Box().Style(s.Width(s.Fill), s.Height(4), s.Radius(2), s.Background(barInk))
					myui.Box().Style(s.Width(22), s.Height(4), s.Radius(2), s.Background(barInk))
				})
				myui.Column().Style(s.Grow(1), s.Height(s.Fill), s.Radius(rheaRadiusKeycap), s.Padding(6), s.Justify(s.End), s.Background(canvasBg), s.BorderWidth(1), s.BorderColor(barInk)).Children(func() {
					myui.Box().Style(s.Width(s.Fill), s.Height(16), s.Radius(rheaRadiusKeycap), s.Background(cardBg), s.BorderWidth(1), s.BorderColor(barInk))
				})
			})
		})
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Padding(0, 2)).Children(func() {
			lblCol := colTextSecondary
			if selected {
				lblCol = s.Palette.Text
			}
			myui.Text(label).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(lblCol))
			if selected {
				glyph(icCheck, 14, colAccentTint)
			}
		})
	})
}

func (a *App) settingsHostsSection(mobileMode bool) {
	cp := a.str()
	hosts := a.hosts.Get()
	canSim := a.supportsConnSimulation()
	_, canManageRemote := a.client.(client.RemoteHostManager)
	_, canShareHost := a.client.(client.HostSharingManager)

	// Desktop with bundled local Engine control separates "本地 Engine" from user-added "远程主机".
	separateLocal := a.getLocalEnginePrefs != nil && !mobileMode && !canSim

	var localHost client.Host
	hasLocal := false
	remoteHosts := make([]client.Host, 0, len(hosts))
	for _, h := range hosts {
		if separateLocal && h.Kind == client.HostLocal {
			localHost = h
			hasLocal = true
			continue
		}
		remoteHosts = append(remoteHosts, h)
	}

	addRemote := func() {
		addButton(cp.AddRemoteHost, 30, func() {
			a.clearPairingErr()
			a.showManualPin.Set(false)
			a.remoteAddFormOpen.Set(true)
		})
	}
	myui.Column().Style(s.Gap(20)).Children(func() {
		// Mobile first-run embeds the pairing form below.
		myui.Row().Style(settingsHeader()).Children(func() {
			settingsTitle(cp.Devices)
			if canManageRemote && !separateLocal && !(mobileMode && len(hosts) == 0) {
				addRemote()
			}
		})
		if separateLocal {
			// Section 1: Bundled Local Engine (uniform 48px rows, aligned left & right edges)
			a.settingsLocalEngineCard(localHost, hasLocal, canShareHost)

			if canManageRemote || len(remoteHosts) > 0 {
				myui.Column().Style(groupCard()).Children(func() {
					myui.Row().Style(settingsHeader(), s.Padding(12, 16)).Children(func() {
						myui.Text(cp.RemoteHosts).Style(s.FontSize(13.5), s.FontWeight(s.Medium))
						if canManageRemote {
							addRemote()
						}
					})
					a.renderHostRows(remoteHosts, canSim)
				})
			}
			return
		}

		if len(hosts) > 0 {
			myui.Column().Style(groupCard()).Children(func() { a.renderHostRows(hosts, canSim) })
		}

		if canShareHost && !mobileMode {
			var localHostID string
			for _, h := range hosts {
				if h.Kind == client.HostLocal && h.ConnState == client.ConnConnected {
					localHostID = h.ID
					break
				}
			}
			if localHostID != "" {
				a.ensureSharingLoaded(localHostID)
				a.settingsSharingSection(localHostID)
			}
		}

		if a.getLocalEnginePrefs != nil && !mobileMode {
			a.settingsLocalEngineSection()
		}

		// On mobile first-run (inside the mobile bottom sheet with 0 hosts), embed the compact pairing form directly
		// to avoid double-stacked modal sheets. Desktop & multi-host pairing always uses the centered Dialog modal.
		if canManageRemote && mobileMode && len(hosts) == 0 {
			myui.Column().Style(
				groupCard(), s.Padding(16), s.Gap(12)).Children(func() {
				a.remotePairingFields(false)
			})
		}
	})
}

func (a *App) renderHostRows(hosts []client.Host, canSim bool) {
	cp := a.str()
	for i, h := range hosts {
		h := h
		hasCertMismatch := !canSim && h.ConnState == client.ConnTLSFailed && h.ObservedCertFingerprint != ""
		showDivider := i < len(hosts)-1 && !hasCertMismatch
		bw := float32(0)
		if showDivider {
			bw = 1
		}
		hostIcon := icLaptop
		if h.Kind == client.HostRemote {
			hostIcon = icServer
		}
		meta := h.OS
		if h.Kind == client.HostRemote && h.Address != "" {
			if meta != "" {
				meta += " · "
			}
			meta += h.Address
		}

		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.MinHeight(settingsDetailHeight), s.Padding(10, 16), s.Gap(12),
			s.BorderWidth(0, 0, bw, 0), s.BorderColor(colHairline),
		).Children(func() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(12), s.Grow(1), s.MinWidth(0)).Children(func() {
				myui.Row().Style(
					s.Width(toolbarControl), s.Height(toolbarControl), s.Radius(rheaRadiusControl), s.Align(s.Center), s.Justify(s.Center),
					s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline), s.NoShrink(true),
				).Children(func() {
					glyph(hostIcon, 15.5, colTextSecondary)
				})
				myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7)).Children(func() {
						myui.Text(h.Name).Style(s.FontSize(13.5), s.FontWeight(s.Semibold), s.MaxLines(1))
						myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
							statusDot(connColor(h.ConnState), 6)
							myui.Text(connLabel(cp, h.ConnState)).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.NoWrap(true))
						})
					})
					if meta != "" {
						myui.Text(meta).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.MaxLines(1))
					}
				})
			})

			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
				iconBtn(icPencil, cp.RenameHost+" "+h.Name, func() {
					a.startRenameHost(h)
				}).Tooltip(cp.RenameHost)
				if canSim {
					if h.ConnState == client.ConnConnected {
						formAction(cp.SimulateOffline, false, func() {
							a.setHostState(h.ID, client.ConnOffline, "network unreachable")
						})
					} else {
						formAction(cp.RestoreOnline, false, func() {
							a.reconnectHost(h.ID)
						})
					}
				} else {
					formAction(cp.Reconnect, false, func() {
						a.reconnectHost(h.ID)
					})
					if h.Kind == client.HostRemote {
						dangerActionBtn(cp.RemoveHost+"…", func() {
							a.removingHostID.Set(h.ID)
						})
					}
				}
			})
		})

		if hasCertMismatch {
			a.certMismatchPanel(h, i < len(hosts)-1)
		}
	}

}

// settingsLocalEngineCard separates the bundled desktop Engine (start/stop, launch/exit switches,
// and sharing) cleanly from user-added remote connections.
func (a *App) settingsLocalEngineCard(localHost client.Host, hasLocal, canShareHost bool) {
	myui.Dynamic(func() {
		cp := a.str()
		busy := a.localEngineBusy.Get()
		running := hasLocal && localHost.ConnState == client.ConnConnected

		myui.Watch(a.localAutoStart.Get, func(v, _ bool) {
			if v != a.lastSavedEngPrefs.AutoStartOnLaunch {
				next := a.lastSavedEngPrefs
				next.AutoStartOnLaunch = v
				a.saveLocalEnginePrefs(next)
			}
		})
		myui.Watch(a.localStopOnExit.Get, func(v, _ bool) {
			if v != a.lastSavedEngPrefs.StopOnExit {
				next := a.lastSavedEngPrefs
				next.StopOnExit = v
				a.saveLocalEnginePrefs(next)
			}
		})

		myui.Column().Style(s.Gap(20)).Children(func() {
			myui.Column().Style(s.Gap(8)).Children(func() {
				myui.Text(cp.LocalEngineSection).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(colTextSecondary), s.Padding(0, 2))

				myui.Column().Style(groupCard()).Children(func() {
					// Row 1: Bundled Engine status + Start / Stop (same 48px height & 16px left/right alignment as rows 2-3)
					name := cp.EngineStatus
					if hasLocal && localHost.Name != "" {
						name = localHost.Name
					}
					statusText := cp.EngineStopped
					dotCol := colTextTertiary
					if hasLocal {
						if localHost.ConnState == client.ConnConnected {
							statusText = cp.EngineRunning
							dotCol = s.Palette.Success
						} else {
							statusText = connLabel(cp, localHost.ConnState)
							dotCol = connColor(localHost.ConnState)
						}
					}
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
						s.MinHeight(settingsRowHeight), s.Padding(10, 16), s.Gap(12),
						s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
					).Children(func() {
						myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Grow(1), s.MinWidth(0)).Children(func() {
							myui.Text(name).Style(s.FontSize(13.5), s.FontWeight(s.Medium), s.MaxLines(1))
							myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
								statusDot(dotCol, 6)
								myui.Text(statusText).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.NoWrap(true))
							})
						})

						myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
							if hasLocal {
								iconBtn(icPencil, cp.RenameHost+" "+localHost.Name, func() {
									a.startRenameHost(localHost)
								}).Tooltip(cp.RenameHost)
							}
							if hasLocal && a.stopLocalEngine != nil {
								formAction(cp.StopEngine, false, func() {
									if !busy {
										a.stopLocalEngineNow()
									}
								})
							} else if !hasLocal && a.startLocalEngine != nil {
								lbl := cp.StartEngine
								if busy {
									lbl = cp.Connecting
								}
								formAction(lbl, false, func() {
									if !busy {
										a.startLocalEngineNow()
									}
								})
							}
						})
					})

					// Row 2: Start on launch switch
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12),
						s.MinHeight(settingsRowHeight), s.Padding(10, 16),
						s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
					).Children(func() {
						myui.Text(cp.LocalEngineAutoStart).Style(s.FontSize(13.5), s.FontWeight(s.Medium))
						myui.Switch(a.localAutoStart, "").Label(cp.LocalEngineAutoStart)
					})

					// Row 3: Stop on quit switch
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12),
						s.MinHeight(settingsRowHeight), s.Padding(10, 16),
					).Children(func() {
						myui.Text(cp.LocalEngineStopOnExit).Style(s.FontSize(13.5), s.FontWeight(s.Medium))
						myui.Switch(a.localStopOnExit, "").Label(cp.LocalEngineStopOnExit)
					})
				})
			})

			if running && canShareHost {
				a.ensureSharingLoaded(localHost.ID)
				a.settingsSharingSection(localHost.ID)
			}
		})
	})
}

// hostDialogs registers native centered modal dialogs for adding remote hosts and renaming hosts
// so major edits never mutate or expand inline inside the Settings page.
func (a *App) hostDialogs() {
	myui.DialogFor(a.removingHostID, func(id string, panel myui.Element) {
		h := a.hostByIDPeek(id)
		lang := a.lang.Peek()
		closeDialog := func() { a.removingHostID.Set("") }
		title := fmt.Sprintf([2]string{"移除主机“%s”？", "Remove host “%s”?"}[lang], h.Name)
		styleDialogPanel(panel, 380, title)
		dialogTitle(title)
		myui.Text([2]string{"将清除此设备上该主机的连接信息和本地草稿。", "This clears the host’s connection details and local drafts on this device."}[lang]).Style(s.FontSize(13), s.TextColor(colTextSecondary))
		myui.Row().Style(s.Justify(s.End), s.Gap(8)).Children(func() {
			formAction(a.strPeek().Cancel, false, closeDialog)
			destructiveButton([2]string{"移除主机", "Remove host"}[lang], func() {
				closeDialog()
				if a.hostByIDPeek(id).Kind == client.HostRemote {
					a.removeRemoteHost(id)
				}
			})
		})
	})
	// 1. Add Remote Host modal dialog
	myui.DialogBase(a.remoteAddFormOpen, func(backdrop, panel myui.Element) {
		backdrop.Style(s.Background(colBackdrop), s.Padding(20))
		styleDialogPanel(panel, 420, func() string { return a.str().AddRemoteHost })
		myui.Dynamic(func() {
			cp := a.str()
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				dialogTitle(cp.AddRemoteHost)
				iconBtn(icClose, cp.CloseHint, func() {
					a.clearPairingErr()
					a.remoteAddFormOpen.Set(false)
				})
			})
			a.remotePairingFields(true)
		})
	})

	// 2. Rename Host modal dialog
	myui.DialogFor(a.renamingHostID, func(hostID string, panel myui.Element) {
		styleDialogPanel(panel, 380, func() string { return a.str().RenameHost })
		myui.Dynamic(func() {
			cp := a.str()
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				dialogTitle(cp.RenameHost)
				iconBtn(icClose, cp.CloseHint, a.cancelRenameHost)
			})
			myui.Column().Style(s.Gap(6)).Children(func() {
				myui.Text(cp.FieldName).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
				in := myui.TextInput(a.renameHostDraft).
					OnSubmit(func() { a.commitRenameHost(hostID) })
				in.Label("Rename host input "+hostID).Style(
					s.Width(s.Fill), formField(),
				)
			})
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.End), s.Gap(8)).Children(func() {
				formAction(cp.Cancel, false, a.cancelRenameHost)
				formAction(cp.Save, true, func() { a.commitRenameHost(hostID) })
			})
		})
	})

	// 3. Agent Configuration modal dialog (executable path, install fallback, per-model switches, custom models)
	myui.DialogFor(a.configProviderID, func(rawProv string, panel myui.Element) {
		prov := client.Provider(rawProv)
		spec := providerSpecFor(prov)
		styleDialogPanel(panel, 440, spec.name)

		type headerKey struct {
			lang      Lang
			installed bool
			version   string
		}
		type runtimeKey struct {
			lang        Lang
			isLocalHost bool
			installed   bool
		}
		type modelsKey struct {
			lang Lang
			sig  string
		}

		// Header: brand icon + name + status badge + close
		myui.DynamicOn(func() headerKey {
			cap := a.settingsTargetHost().Capability(prov)
			return headerKey{
				lang:      a.lang.Get(),
				installed: cap.Available,
				version:   cap.Version,
			}
		}, func(key headerKey) {
			cp := stringsFor(key.lang)
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10), s.Grow(1), s.MinWidth(0)).Children(func() {
					myui.Row().Style(
						s.Width(30), s.Height(30), s.Radius(rheaRadiusControl), s.Align(s.Center), s.Justify(s.Center),
						s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline), s.NoShrink(true),
					).Children(func() {
						agentMark(prov, 16)
					})
					dialogTitle(spec.name).Style(s.MaxLines(1))
					statusLbl := cp.ProviderNotInstalled
					dotCol := colTextTertiary
					if key.installed {
						dotCol = s.Palette.Success
						if key.version != "" {
							statusLbl = key.version
						} else {
							statusLbl = cp.ProviderInstalled
						}
					}
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
						statusDot(dotCol, 6)
						myui.Text(statusLbl).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.NoWrap(true))
					})
				})
				iconBtn(icClose, cp.CloseHint, a.closeProviderConfig)
			})
		})

		// Section 1: Runtime (Executable path + optional install command; loopback-only mutations gated to local host)
		myui.DynamicOn(func() runtimeKey {
			h := a.settingsTargetHost()
			return runtimeKey{
				lang:        a.lang.Get(),
				isLocalHost: h.Kind != client.HostRemote,
				installed:   h.Capability(prov).Available,
			}
		}, func(key runtimeKey) {
			if !key.isLocalHost && key.installed {
				return
			}
			cp := stringsFor(key.lang)
			myui.Column().Style(s.Gap(10)).Children(func() {
				if key.isLocalHost {
					myui.Text(cp.ExecutablePath).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
						in := myui.TextInput(a.configBinPath).
							Placeholder(spec.defaultBin).
							OnSubmit(func() { a.saveProviderBinaryPath(prov) })
						in.Label(cp.ExecutablePath+" "+spec.name).Style(
							s.Grow(1), s.MinWidth(0), formField(), s.Font("monospace"), s.FontSize(12),
						)
						myui.Dynamic(func() {
							saveLbl := cp.Save
							if a.configBinSaving.Get() {
								saveLbl = "…"
							}
							formAction(saveLbl, false, func() { a.saveProviderBinaryPath(prov) })
						})
					})
				}

				if !key.installed {
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8),
						s.Padding(8, 10), s.Radius(rheaRadiusField),
						s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
					).Children(func() {
						myui.Text(spec.installCmd).Selectable().Style(
							s.Font("monospace"), s.FontSize(12), s.TextColor(colTextSecondary),
							s.Grow(1), s.MinWidth(0), s.MaxLines(2),
						)
						copyIconBtn(
							func() string { return cp.CopyCommand },
							func() string { return cp.Copied },
							func() string { return spec.installCmd },
						)
						if key.isLocalHost {
							myui.Dynamic(func() {
								instLbl := cp.Install
								if a.installingProvider.Get() == rawProv {
									instLbl = cp.Installing
								}
								formAction(instLbl, false, func() { a.installProviderNow(prov) })
							})
						}
					})
				}
			})
		})

		// Section 2: Models (scrollable hairline-divided list with display name + ID + individual switches + custom model input)
		myui.Column().Style(
			s.Gap(10), s.Padding(14, 0, 0, 0),
			s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
		).Children(func() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				myui.Text(func() string { return a.str().ModelsSection }).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(colTextSecondary))
				myui.Text(func() string {
					cap := a.settingsTargetHost().Capability(prov)
					return fmt.Sprintf("%d", len(a.agentPrefs.Get().ModelsFor(cap)))
				}).Style(s.FontSize(12), s.TextColor(colTextTertiary))
			})

			myui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(260)).Children(func() {
				myui.DynamicOn(func() modelsKey {
					cap := a.settingsTargetHost().Capability(prov)
					prefs := a.agentPrefs.Get()
					return modelsKey{
						lang: a.lang.Get(),
						sig:  providerModelsSignature(rawProv, cap, prefs),
					}
				}, func(key modelsKey) {
					cp := stringsFor(key.lang)
					cap := a.settingsTargetHostPeek().Capability(prov)
					prefs := a.agentPrefs.Peek()
					modelInfos := prefs.ModelsFor(cap)
					isCustom := make(map[string]bool, len(prefs.CustomModels[rawProv]))
					for _, cm := range prefs.CustomModels[rawProv] {
						isCustom[cm] = true
					}
					myui.Column().Style(s.Width(s.Fill)).Children(func() {
						for i, mi := range modelInfos {
							mdl := mi.ID
							display := mi.DisplayName
							if display == "" {
								display = mdl
							}
							sig := a.modelEnableSig(prov, mdl)
							myui.Watch(sig.Get, func(on, _ bool) {
								if on != a.agentPrefs.Peek().IsModelEnabled(prov, mdl) {
									a.setModelEnabled(prov, mdl, on)
								}
							})
							bw := float32(0)
							if i < len(modelInfos)-1 {
								bw = 1
							}
							myui.Row().Style(
								s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
								s.MinHeight(40), s.Padding(6, 12, 6, 2), s.Gap(8),
								s.BorderWidth(0, 0, bw, 0), s.BorderColor(colHairline),
							).Children(func() {
								myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
									myui.Text(display).Style(
										s.FontSize(12.5), s.FontWeight(s.Medium), s.MaxLines(1),
										s.Dynamic(func() s.Attr {
											if !a.agentPrefs.Get().IsModelEnabled(prov, mdl) {
												return s.TextColor(colTextTertiary)
											}
											return s.TextColor(s.Palette.Text)
										}),
									)
									if display != mdl {
										myui.Text(mdl).Style(
											s.Font("monospace"), s.FontSize(10.5),
											s.TextColor(colTextTertiary), s.MaxLines(1),
										)
									}
								})
								myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
									if isCustom[mdl] {
										iconBtn(icClose, cp.RemoveHost+" "+mdl, func() {
											a.removeCustomModel(prov, mdl)
										}).Tooltip(cp.RemoveHost)
									}
									myui.Switch(sig, "").Label(mdl)
								})
							})
						}
					})
				})
			})

			myui.DynamicOn(a.lang.Get, func(lang Lang) {
				cp := stringsFor(lang)
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
					in := myui.TextInput(a.configNewModel).
						Placeholder(cp.AddModelHint).
						OnSubmit(func() { a.addCustomModel(prov, a.configNewModel.Peek()) })
					in.Label(cp.AddModel+" "+spec.name).Style(
						s.Grow(1), s.MinWidth(0), formField(), s.Font("monospace"), s.FontSize(12),
					)
					addButton(cp.AddModel, 32, func() {
						a.addCustomModel(prov, a.configNewModel.Peek())
					})
				})
			})
		})
	})

	// 4. Create Pairing Code modal dialog (device label -> generated shoal-pair code + Copy)
	myui.DialogFor(a.pairingDialogHostID, func(hostID string, panel myui.Element) {
		styleDialogPanel(panel, 420, func() string { return a.str().CreatePairingCode })
		myui.Dynamic(func() {
			cp := a.str()
			code := a.sharingCode.Get()
			busy := a.sharingBusy.Get()
			errMsg := a.sharingErr.Get()
			generate := func() {
				if !busy {
					a.generatePairingCode(hostID, a.sharingDeviceLabel.Peek())
				}
			}

			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				dialogTitle(cp.CreatePairingCode)
				iconBtn(icClose, cp.CloseHint, a.closePairingDialog)
			})

			if code == "" {
				dialogField(cp.DeviceName, a.sharingDeviceLabel, false, generate)
				if errMsg != "" {
					formErrorText(errMsg)
				}
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.End), s.Gap(8)).Children(func() {
					formAction(cp.Cancel, false, a.closePairingDialog)
					genLbl := cp.GeneratePairingCode
					if busy {
						genLbl = "…"
					}
					formAction(genLbl, false, generate).Disabled(busy).Busy(busy)
				})
				return
			}

			// Generated pairing code display with clean single-line layout & Copy action
			myui.Column().Style(
				s.Width(s.Fill), s.Padding(10, 12), s.Radius(rheaRadiusField),
				s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
			).Children(func() {
				myui.Text(code).Selectable().Style(
					s.Font("monospace"), s.FontSize(12), s.TextColor(s.Palette.Text), s.MaxLines(1),
				)
			})
			if errMsg != "" {
				formErrorText(errMsg)
			}
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.End), s.Gap(8)).Children(func() {
				formAction(cp.Done, false, a.closePairingDialog)
				copiedCode, copyCode := newCopyFeedback(func() string { return a.strPeek().Copied })
				copyBtn, ink := buttonBase(buttonSecondary, cp.Copy, pickerDimension(30, mobileTouchTarget), func() { copyCode(code) })
				copyBtn.Style(s.Gap(5))
				copyBtn.Children(func() {
					myui.DynamicOn(copiedCode.Get, func(isCopied bool) {
						if isCopied {
							glyph(icCheck, 13, ink)
							myui.Text(cp.Copied).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(ink), s.NoWrap(true))
						} else {
							myui.Text(cp.Copy).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(ink), s.NoWrap(true))
						}
					})
				})
			})
		})
	})

	// 5. Remove Project confirmation dialog (Settings -> Projects)
	a.projectRemoveDialog()
}

func dialogField(label string, sig *myui.Signal[string], mono bool, submit func()) {
	myui.Column().Style(s.Gap(6)).Children(func() {
		myui.Text(label).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
		in := myui.TextInput(sig)
		if submit != nil {
			in.OnSubmit(submit)
		}
		st := s.Of(s.Width(s.Fill), formField())
		if mono {
			st = s.Of(st, s.Font("monospace"), s.FontSize(12))
		}
		in.Label(label).Style(st)
	})
}

// settingsSharingSection renders T3-inspired sharing & authorized devices cards directly
// on Settings -> Hosts: a clean Remote Access card plus an Authorized Devices card listing
// this device and paired clients, with a centered modal for generating named pairing codes.
func (a *App) settingsSharingSection(hostID string) {
	cp := a.str()

	myui.Watch(a.sharingEnabled.Get, func(on, _ bool) {
		if on != a.sharingState.Peek().Enabled && !a.sharingBusy.Peek() {
			a.toggleRemoteAccess(hostID, on)
		}
	})

	myui.Column().Style(s.Gap(14)).Children(func() {
		// Card 1: Remote Access toggle
		myui.Column().Style(s.Gap(8)).Children(func() {
			myui.Text(cp.ShareHost).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(colTextSecondary), s.Padding(0, 2))
			myui.Column().Style(groupCard()).Children(func() {
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12),
					s.MinHeight(settingsRowHeight), s.Padding(10, 16),
				).Children(func() {
					myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						myui.Text(cp.RemoteAccess).Style(s.FontSize(13.5), s.FontWeight(s.Medium))
						myui.DynamicOn(func() string {
							st := a.sharingState.Get()
							if st.Enabled {
								return st.RemoteURL
							}
							return ""
						}, func(remoteURL string) {
							if remoteURL == "" {
								return
							}
							myui.Text(remoteURL).Selectable().Style(
								s.Font("monospace"), s.FontSize(12), s.TextColor(colTextTertiary), s.MaxLines(1),
							)
						})
					})
					myui.Switch(a.sharingEnabled, "").Label(cp.RemoteAccess)
				})
				myui.DynamicOn(func() string {
					errMsg := a.sharingErr.Get()
					if errMsg == "" || a.pairingDialogHostID.Get() != "" {
						return ""
					}
					return errMsg
				}, func(errMsg string) {
					if errMsg == "" {
						return
					}
					myui.Row().Style(s.Padding(0, 16, 10, 16)).Children(func() {
						formErrorText(errMsg)
					})
				})
			})
		})

		// Card 2: Authorized Devices (T3 Code inspired)
		myui.Dynamic(func() {
			lang := a.lang.Get()
			cp := stringsFor(lang)
			creds := a.sharingCreds.Get()

			var activeCreds []client.PairedCredential
			for _, cr := range creds {
				if cr.RevokedAt == nil {
					activeCreds = append(activeCreds, cr)
				}
			}

			totalDevices := 1 + len(activeCreds)
			myui.Column().Style(groupCard()).Children(func() {
				// Header bar: Authorized devices + count | Revoke others + Create pairing code
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10),
					s.MinHeight(settingsRowHeight), s.Padding(10, 16),
					s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
				).Children(func() {
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Grow(1), s.MinWidth(0)).Children(func() {
						myui.Text(cp.AuthorizedDevices).Style(s.FontSize(13.5), s.FontWeight(s.Semibold), s.NoWrap(true))
						myui.Text(fmt.Sprintf(cp.DeviceCountFmt, totalDevices)).Style(s.FontSize(12), s.TextColor(colTextTertiary), s.NoWrap(true))
					})
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
						if len(activeCreds) > 0 {
							dangerActionBtn(cp.RevokeOtherDevices, func() {
								if !a.sharingBusy.Peek() {
									a.revokeAllOtherCredentials(hostID)
								}
							})
						}
						addButton(cp.CreatePairingCode, toolbarControl, func() {
							if !a.sharingBusy.Peek() {
								a.openPairingDialog(hostID)
							}
						})
					})
				})

				// Row 1: This device (Shoal Desktop)
				selfDivider := float32(0)
				if len(activeCreds) > 0 {
					selfDivider = 1
				}
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12),
					s.MinHeight(settingsDetailHeight), s.Padding(10, 16),
					s.BorderWidth(0, 0, selfDivider, 0), s.BorderColor(colHairline),
				).Children(func() {
					myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
						myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7)).Children(func() {
							statusDot(s.Palette.Success, 6.5)
							myui.Text("Shoal Desktop").Style(s.FontSize(13.5), s.FontWeight(s.Semibold), s.MaxLines(1))
							deviceBadge(cp.ThisDevice)
						})
						myui.Text(cp.LocalDeviceMeta).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.Padding(0, 0, 0, 14))
					})
				})

				// Row 2+: Paired remote devices
				for i, cr := range activeCreds {
					cr := cr
					bw := float32(0)
					if i < len(activeCreds)-1 {
						bw = 1
					}
					lbl := cr.Label
					if lbl == "" {
						lbl = cr.ID
					}
					dot, sub := colTextTertiary, cp.DeviceOffline
					if cr.Online {
						dot, sub = s.Palette.Success, cp.DeviceOnline
					}
					if !cr.CreatedAt.IsZero() {
						sub += " · " + formatMessageTimestamp(cr.CreatedAt, time.Now(), lang)
					}
					// The switch stands where the list has the device's right; a click moves it, and
					// the list follows once the Engine stored the change, which draws the row anew.
					sw := myui.NewSignal(cr.TerminalEnabled)
					myui.Watch(sw.Get, func(on, _ bool) {
						if on != cr.TerminalEnabled {
							a.setPairedCredentialTerminal(hostID, cr.ID, on, sw)
						}
					})
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12),
						s.MinHeight(settingsDetailHeight), s.Padding(10, 16),
						s.BorderWidth(0, 0, bw, 0), s.BorderColor(colHairline),
					).Children(func() {
						myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
							myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7)).Children(func() {
								statusDot(dot, 6.5)
								myui.Text(lbl).Style(s.FontSize(13.5), s.FontWeight(s.Semibold), s.MaxLines(1))
							})
							myui.Text(sub).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.Padding(0, 0, 0, 14))
						})
						myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10), s.NoShrink(true)).Children(func() {
							myui.Switch(sw, cp.AllowTerminal).Style(s.FontSize(12)).Label(lbl + " · " + cp.AllowTerminal).Disabled(a.sharingBusy.Get)
							dangerActionBtn(cp.RevokeAccess, func() {
								if !a.sharingBusy.Peek() {
									a.revokePairedCredential(hostID, cr.ID)
								}
							})
						})
					})
				}
			})
		})
	})
}

func (a *App) settingsLocalEngineSection() {
	cp := a.str()

	myui.Watch(a.localAutoStart.Get, func(v, _ bool) {
		if v != a.lastSavedEngPrefs.AutoStartOnLaunch {
			next := a.lastSavedEngPrefs
			next.AutoStartOnLaunch = v
			a.saveLocalEnginePrefs(next)
		}
	})
	myui.Watch(a.localStopOnExit.Get, func(v, _ bool) {
		if v != a.lastSavedEngPrefs.StopOnExit {
			next := a.lastSavedEngPrefs
			next.StopOnExit = v
			a.saveLocalEnginePrefs(next)
		}
	})

	myui.Column().Style(s.Gap(10)).Children(func() {
		myui.Text(cp.LocalEngineSection).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(colTextSecondary))
		myui.Column().Style(groupCard()).Children(func() {
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12),
				s.Padding(13, 16),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
			).Children(func() {
				myui.Text(cp.LocalEngineAutoStart).Style(s.FontSize(13.5), s.FontWeight(s.Medium))
				myui.Switch(a.localAutoStart, "").Label(cp.LocalEngineAutoStart)
			})
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12),
				s.Padding(13, 16),
			).Children(func() {
				myui.Text(cp.LocalEngineStopOnExit).Style(s.FontSize(13.5), s.FontWeight(s.Medium))
				myui.Switch(a.localStopOnExit, "").Label(cp.LocalEngineStopOnExit)
			})
		})
	})
}

// pairingAddressHint is a single host:port example; a bare host keeps the code's
// port and a full wss:// URL is accepted too.
var pairingAddressHint = fmt.Sprintf("192.168.1.5:%d", protocol.DefaultRemotePort)

func (a *App) remotePairingFields(showCancel bool) {
	cp := a.str()
	mode := a.pairingMode.Get()
	showPin := a.showManualPin.Get() || strings.TrimSpace(a.remoteFingerprint.Peek()) != ""

	field := func(label string, sig *myui.Signal[string], placeholder, accessLabel string, mono, password, submit bool) myui.Element {
		var el myui.Element
		myui.Column().Style(s.Gap(5)).Children(func() {
			myui.Text(label).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
			in := myui.TextInput(sig)
			if placeholder != "" {
				in.Placeholder(placeholder)
			}
			if password {
				in.Password(true)
			}
			if submit {
				in.OnSubmit(a.addRemoteHost)
			}
			st := s.Of(s.Width(s.Fill), formField())
			if mono {
				st = s.Of(st, s.Font("monospace"), s.FontSize(12))
			}
			el = in.Label(accessLabel).Style(st)
		})
		return el
	}

	myui.Column().Style(s.Gap(12)).Children(func() {
		// Compact Rhea segmented switch: Pairing Code (1-field default) | Manual (3 clean fields)
		segmentedTrack(true, func() {
			segmentedChoice(cp.PairingCodeTab, mode == 0, true, func() {
				a.clearPairingErr()
				a.pairingMode.Set(0)
			})
			segmentedChoice(cp.ManualTab, mode == 1, true, func() {
				a.clearPairingErr()
				a.pairingMode.Set(1)
			})
		})

		var errControls []myui.Element
		if mode == 0 {
			addrEl := bindFieldInvalid(
				field(cp.FieldAddress, a.pairingAddrDraft, pairingAddressHint, "Pairing address", true, false, false),
				func() bool {
					return a.pairingErr.Get() != "" && a.pairingInvalid.Get().pairAddr
				},
			)
			codeEl := bindFieldInvalid(
				field(cp.PairingCodeTab, a.pairingCodeDraft, "shoal-pair:...", "Pairing code", true, false, true),
				func() bool {
					return a.pairingErr.Get() != "" && a.pairingInvalid.Get().pairCode
				},
			)
			errControls = []myui.Element{addrEl, codeEl}
		} else {
			field(cp.FieldName, a.remoteName, cp.HostNameHint, "Remote host name", false, false, false)
			urlEl := bindFieldInvalid(
				field(cp.FieldAddress, a.remoteURL, cp.HostURLHint, "Remote WSS URL", true, false, false),
				func() bool {
					return a.pairingErr.Get() != "" && a.pairingInvalid.Get().url
				},
			)
			tokEl := bindFieldInvalid(
				field(cp.FieldToken, a.remoteToken, cp.HostTokenHint, "Remote token", true, true, !showPin),
				func() bool {
					return a.pairingErr.Get() != "" && a.pairingInvalid.Get().token
				},
			)
			if showPin {
				field(cp.FieldFingerprint, a.remoteFingerprint, cp.HostFingerprintHint, "Remote certificate fingerprint", true, false, true)
			}
			errControls = []myui.Element{urlEl, tokEl}
		}

		myui.Show(func() bool { return a.pairingErr.Get() != "" }, func() {
			bindFieldError(formErrorText(a.pairingErr), errControls...)
		})

		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.End), s.Gap(8), s.Padding(4, 0, 0, 0)).Children(func() {
			if showCancel {
				formAction(cp.Cancel, false, func() {
					a.clearPairingErr()
					a.remoteAddFormOpen.Set(false)
				})
			}
			myui.Dynamic(func() {
				btnLabel := cp.ConnectHost
				if a.pairingBusy.Get() {
					btnLabel = cp.Connecting
				}
				formAction(btnLabel, true, a.addRemoteHost).Disabled(a.pairingBusy.Get).Busy(a.pairingBusy.Get)
			})
		})
	})
}

func (a *App) certMismatchPanel(h client.Host, divider bool) {
	cp := a.str()
	draftSig := a.certPinDraftFor(h.ID)
	errSig := a.certPinErrFor(h.ID)
	busySig := a.certPinBusyFor(h.ID)
	bw := float32(0)
	if divider {
		bw = 1
	}
	myui.Column().Style(
		s.Width(s.Fill), s.Padding(12, 16, 14, 16), s.Gap(6),
		s.Background(colSurfaceRaised),
		s.BorderWidth(0, 0, bw, 0), s.BorderColor(colHairline),
	).Children(func() {
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7)).Children(func() {
			statusDot(s.Palette.Warning, 6.5)
			myui.Text(cp.CertMismatchHint).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.Grow(1), s.MinWidth(0))
		})
		if h.CertFingerprint != "" {
			myui.Text(cp.PinnedCertLabel+": "+h.CertFingerprint).Selectable().Style(
				s.Font("monospace"), s.FontSize(11), s.TextColor(colTextTertiary),
			)
		}
		myui.Text(cp.ObservedCertLabel+": "+h.ObservedCertFingerprint).Selectable().Style(
			s.Font("monospace"), s.FontSize(11), s.TextColor(s.Palette.Text),
		)
		var pinEl myui.Element
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
			pinIn := myui.TextInput(draftSig).
				Placeholder(cp.ConfirmCertPinHint).
				OnSubmit(func() { a.confirmHostCertPin(h.ID) })
			pinEl = bindFieldInvalid(
				pinIn.Label("Confirm certificate fingerprint "+h.ID).Style(
					s.Grow(1), s.MinWidth(180), formField(), s.Font("monospace"), s.FontSize(12),
				),
				func() bool { return errSig.Get() != "" },
			)
			formAction(cp.ConfirmCertPin, false, func() {
				a.confirmHostCertPin(h.ID)
			}).Disabled(busySig.Get).Busy(busySig.Get)
		})
		myui.Show(func() bool { return errSig.Get() != "" }, func() {
			bindFieldError(formErrorText(errSig), pinEl)
		})
	})
}

type providerSpec struct {
	provider   client.Provider
	name       string
	defaultBin string
	installCmd string
}

var supportedProvidersCatalog = []providerSpec{
	{
		provider:   client.ProviderCodex,
		name:       "Codex",
		defaultBin: "codex",
		installCmd: protocol.ProviderDefaults(client.ProviderCodex).InstallCommand,
	},
	{
		provider:   client.ProviderClaude,
		name:       "Claude Code",
		defaultBin: "claude-agent-acp",
		installCmd: protocol.ProviderDefaults(client.ProviderClaude).InstallCommand,
	},
	{
		provider:   client.ProviderPi,
		name:       "Pi",
		defaultBin: "pi",
		installCmd: protocol.ProviderDefaults(client.ProviderPi).InstallCommand,
	},
}

func providerSpecFor(p client.Provider) providerSpec {
	for _, spec := range supportedProvidersCatalog {
		if spec.provider == p {
			return spec
		}
	}
	return supportedProvidersCatalog[0]
}

// settingsHostSwitcherPill renders a T3-style host selector inside Settings so users can
// switch which host's runtimes and workspaces they are configuring without affecting chat routing.
func (a *App) settingsHostSwitcherPill() {
	a.settingsHostSwitcherPillOnSelect(nil)
}

func (a *App) settingsHostSwitcherPillOnSelect(onSelect func(hostID string)) {
	myui.Dynamic(func() {
		hosts := a.hosts.Get()
		curHost := a.settingsTargetHost()
		if curHost.ID == "" && len(hosts) == 0 {
			return
		}
		name := curHost.Name
		if curHost.ID == "" {
			name = [2]string{"选择主机", "Select host"}[a.lang.Get()]
		}
		hostIcon := icLaptop
		if curHost.Kind == client.HostRemote {
			hostIcon = icServer
		}

		if len(hosts) == 1 && curHost.ID != "" {
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
				s.Height(28), s.Padding(0, 10), s.Radius(rheaRadiusControl),
				s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
				s.NoShrink(true),
			).Children(func() {
				glyph(hostIcon, 12.5, colTextSecondary)
				myui.Text(name).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
			})
			return
		}

		pill := myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
			s.Height(28), s.Padding(0, 10), s.Radius(rheaRadiusControl),
			s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colControlBorder),
			s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer), s.NoShrink(true),
		).Focusable().Role(myui.RoleButton).Label(name).
			OnClick(func() { a.hostFilterOpen.Set(!a.hostFilterOpen.Peek()) })
		pill.Children(func() {
			glyph(hostIcon, 12.5, colTextSecondary)
			myui.Text(name).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.NoWrap(true))
			glyph(icChevDown, 12, colTextTertiary)
		})

		adaptivePicker(pill, a.hostFilterOpen, name, sheetActions, a.lang.Peek(), func(panel myui.Element) {
			panel.Style(pickerSurface(), s.MinWidth(210))
			cp := a.strPeek()
			selectedID := a.settingsTargetHostPeek().ID
			for _, h := range a.hosts.Peek() {
				h := h
				sub := connLabel(cp, h.ConnState)
				if h.OS != "" {
					sub = h.OS + " · " + sub
				}
				popOptionRow(h.Name, sub, h.ID == selectedID, func() {
					a.hostFilterOpen.Set(false)
					if onSelect != nil {
						onSelect(h.ID)
						return
					}
					a.settingsHost.Set(h.ID)
				})
			}
		}, myui.Placement{Side: myui.SideBottom, Offset: 4})
	})
}

func providerModelsSignature(rawProv string, cap client.ProviderCapability, prefs client.AgentPrefs) string {
	modelInfos := prefs.ModelsFor(cap)
	isCustom := make(map[string]bool, len(prefs.CustomModels[rawProv]))
	for _, cm := range prefs.CustomModels[rawProv] {
		isCustom[cm] = true
	}
	var b strings.Builder
	for _, mi := range modelInfos {
		b.WriteString(mi.ID)
		b.WriteByte('\x00')
		b.WriteString(mi.DisplayName)
		b.WriteByte('\x00')
		if isCustom[mi.ID] {
			b.WriteByte('1')
		} else {
			b.WriteByte('0')
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// settingsProvidersSection renders Zeron-styled Agent cards backed by T3-style runtime controls:
// installed Agents appear as individual cards with configure modal + enable switch, while
// uninstalled Agents appear below under "More Agents" with one-click Install.
func (a *App) settingsProvidersSection() {
	type providersSectionKey struct {
		lang          Lang
		hostID        string
		isLocalHost   bool
		installedMask uint64
	}

	myui.DynamicOn(func() providersSectionKey {
		curHost := a.settingsTargetHost()
		var mask uint64
		for i, spec := range supportedProvidersCatalog {
			if curHost.Capability(spec.provider).Available {
				mask |= 1 << i
			}
		}
		return providersSectionKey{
			lang:          a.lang.Get(),
			hostID:        curHost.ID,
			isLocalHost:   curHost.Kind != client.HostRemote,
			installedMask: mask,
		}
	}, func(key providersSectionKey) {
		cp := stringsFor(key.lang)

		var installedList []providerSpec
		var uninstalledList []providerSpec
		for i, spec := range supportedProvidersCatalog {
			if key.installedMask&(1<<i) != 0 {
				installedList = append(installedList, spec)
			} else {
				uninstalledList = append(uninstalledList, spec)
			}
		}

		myui.Column().Style(s.Gap(20)).Children(func() {
			// Page header: Agent (20px Semibold) + host pill + refresh icon button
			myui.Row().Style(settingsHeader()).Children(func() {
				settingsTitle(cp.Agents)
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
					a.settingsHostSwitcherPill()
					if key.hostID != "" {
						newRefreshButton(cp.RecheckRuntime, a.refreshingProviders, func() { a.refreshProvidersNow(key.hostID) })()
					}
				})
			})

			// Empty state guide when no Agents are installed on this host yet.
			if len(installedList) == 0 {
				myui.Column().Style(
					groupCard(), s.Padding(16), s.Gap(4),
				).Children(func() {
					myui.Text(authNoAgentsTitle[key.lang]).Style(
						s.FontSize(13.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text),
					)
					myui.Text(authNoAgentsBody[key.lang]).Style(
						s.FontSize(12.5), s.TextColor(colTextSecondary),
					)
				})
			}

			// Installed Agents — Kettu-style single grouped rounded card with hairline row dividers.
			if len(installedList) > 0 {
				myui.Column().Style(s.Gap(8)).Children(func() {
					myui.Text(authInstalledHeading[key.lang]).Style(
						s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(colTextSecondary), s.Padding(0, 2),
					)
					myui.Column().Style(groupCard()).Children(func() {
						for i, spec := range installedList {
							spec := spec
							bw := float32(0)
							if i < len(installedList)-1 {
								bw = 1
							}
							sig := a.providerEnableSig(spec.provider)
							myui.Watch(sig.Get, func(on, _ bool) {
								if on != a.agentPrefs.Peek().IsProviderEnabled(spec.provider) {
									a.setProviderEnabled(spec.provider, on)
								}
							})

							myui.Row().Style(
								s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
								s.MinHeight(62), s.Padding(12, 16), s.Gap(12),
								s.BorderWidth(0, 0, bw, 0), s.BorderColor(colHairline),
							).Children(func() {
								myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(12), s.Grow(1), s.MinWidth(0)).Children(func() {
									myui.Row().Style(
										s.Width(34), s.Height(34), s.Radius(rheaRadiusControl), s.Align(s.Center), s.Justify(s.Center),
										s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
										s.NoShrink(true),
										s.Dynamic(func() s.Attr {
											if !a.agentPrefs.Get().IsProviderEnabled(spec.provider) {
												return s.Opacity(0.45)
											}
											return s.Opacity(1)
										}),
									).Children(func() {
										agentMark(spec.provider, 17)
									})
									myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
										myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7), s.MinWidth(0)).Children(func() {
											myui.Text(spec.name).Style(
												s.FontSize(13.5), s.FontWeight(s.Semibold), s.MaxLines(1),
												s.Dynamic(func() s.Attr {
													if !a.agentPrefs.Get().IsProviderEnabled(spec.provider) {
														return s.TextColor(colTextTertiary)
													}
													return s.TextColor(s.Palette.Text)
												}),
											)
											myui.DynamicOn(func() string {
												return a.settingsTargetHost().Capability(spec.provider).Version
											}, func(ver string) {
												if ver != "" {
													myui.Text(ver).Style(
														s.Font("monospace"), s.FontSize(11.5), s.TextColor(colTextTertiary), s.NoWrap(true),
													)
												}
											})
										})
										rowStatus := func() agentRowStatusView {
											h := a.settingsTargetHost()
											cap := h.Capability(spec.provider)
											enabled := a.agentPrefs.Get().IsProviderEnabled(spec.provider)
											installing := a.installingProvider.Get() == string(spec.provider)
											errMsg := a.installFailedErr.Get()[spec.provider]
											return buildAgentRowStatus(cap, enabled, installing, errMsg, cp, key.lang)
										}
										myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.MinWidth(0)).Children(func() {
											myui.Box().Style(
												s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true),
												s.Dynamic(func() s.Attr {
													return s.Background(rowStatus().dotCol)
												}),
											)
											myui.Text(func() string { return rowStatus().text }).Style(
												s.FontSize(12), s.MaxLines(1), s.MinWidth(0), s.Grow(1),
												s.Dynamic(func() s.Attr {
													if rowStatus().isErr {
														return s.TextColor(s.Palette.Danger)
													}
													return s.TextColor(colTextSecondary)
												}),
											)
										})
									})
								})

								type agentActionKey struct {
									hostID  string
									kind    string // "", "retry", "login", "expired", "configure", "update"
									primary bool
									busy    bool
								}
								myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
									myui.DynamicOn(func() agentActionKey {
										h := a.settingsTargetHost()
										prefs := a.agentPrefs.Get()
										if !prefs.IsProviderEnabled(spec.provider) {
											return agentActionKey{}
										}
										cap := h.Capability(spec.provider)
										authSt := cap.AuthState.Normalized()
										installing := a.installingProvider.Get() == string(spec.provider)
										errMsg := a.installFailedErr.Get()[spec.provider]

										// Keep at most 1 Primary CTA in the Agents viewport: assign Primary
										// only to the first enabled installed agent requiring login.
										isFirstPrimaryLogin := false
										if authSt == protocol.AuthUnauthenticated || authSt == protocol.AuthExpired {
											isFirstPrimaryLogin = true
											for _, prev := range installedList {
												if prev.provider == spec.provider {
													break
												}
												if prefs.IsProviderEnabled(prev.provider) {
													pst := h.Capability(prev.provider).AuthState.Normalized()
													if pst == protocol.AuthUnauthenticated || pst == protocol.AuthExpired {
														isFirstPrimaryLogin = false
														break
													}
												}
											}
										}

										switch {
										case errMsg != "" && key.isLocalHost:
											return agentActionKey{hostID: h.ID, kind: "retry"}
										case authSt == protocol.AuthUnauthenticated:
											return agentActionKey{hostID: h.ID, kind: "login", primary: isFirstPrimaryLogin}
										case authSt == protocol.AuthExpired:
											return agentActionKey{hostID: h.ID, kind: "expired", primary: isFirstPrimaryLogin}
										case authSt == protocol.AuthUnconfigured:
											return agentActionKey{hostID: h.ID, kind: "configure"}
										case cap.UpdateAvailable && key.isLocalHost:
											return agentActionKey{hostID: h.ID, kind: "update", busy: installing}
										default:
											return agentActionKey{}
										}
									}, func(act agentActionKey) {
										switch act.kind {
										case "retry":
											formAction(authBtnRetryInstall[key.lang], false, func() {
												if a.installingProvider.Peek() == "" {
													a.installProviderNow(spec.provider)
												}
											})
										case "login", "expired":
											formAction(authBtnLogin[key.lang], act.primary, func() {
												a.openLoginGuide(act.hostID, spec.provider, act.kind == "expired")
											})
										case "configure":
											formAction(authBtnConfigure[key.lang], false, func() {
												a.openLoginGuide(act.hostID, spec.provider, false)
											})
										case "update":
											lbl := authBtnUpdate[key.lang]
											if act.busy {
												lbl = authBtnUpdating[key.lang]
											}
											formAction(lbl, false, func() {
												if a.installingProvider.Peek() == "" {
													a.installProviderNow(spec.provider)
												}
											}).Disabled(act.busy)
										}
									})
									iconBtn(icPalette, cp.Configure+" "+spec.name, func() {
										a.openProviderConfig(spec.provider)
									}).Tooltip(cp.Configure)
									myui.Switch(sig, "").Label(spec.name)
								})
							})
						}
					})
				})

				// Lightweight model — independent grouped card right below Installed Agents.
				a.settingsTitleModelCard(installedList, key.lang)
			}

			// More Agents — clean single grouped card for uninstalled Agents with one-line descriptions.
			if len(uninstalledList) > 0 {
				myui.Column().Style(s.Gap(8)).Children(func() {
					myui.Text(cp.MoreAgents).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(colTextSecondary), s.Padding(0, 2))
					myui.Column().Style(groupCard()).Children(func() {
						for i, spec := range uninstalledList {
							spec := spec
							bw := float32(0)
							if i < len(uninstalledList)-1 {
								bw = 1
							}
							myui.Row().Style(
								s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
								s.MinHeight(60), s.Padding(12, 16), s.Gap(12),
								s.BorderWidth(0, 0, bw, 0), s.BorderColor(colHairline),
							).Children(func() {
								myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(12), s.Grow(1), s.MinWidth(0)).Children(func() {
									myui.Row().Style(
										s.Width(34), s.Height(34), s.Radius(rheaRadiusControl), s.Align(s.Center), s.Justify(s.Center),
										s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline), s.NoShrink(true),
									).Children(func() {
										agentMark(spec.provider, 17)
									})
									myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
										myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7), s.MinWidth(0)).Children(func() {
											myui.Text(spec.name).Style(s.FontSize(13.5), s.FontWeight(s.Semibold), s.MaxLines(1))
											myui.Dynamic(func() {
												if errMsg := a.installFailedErr.Get()[spec.provider]; errMsg != "" {
													myui.Text(authStatusInstallFailed[key.lang]+" · "+errMsg).Style(
														s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Danger), s.MaxLines(1), s.MinWidth(0), s.Grow(1),
													)
												}
											})
										})
										if desc := providerTagline(spec.provider, key.lang); desc != "" {
											myui.Text(desc).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.MaxLines(1))
										}
									})
								})

								myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
									iconBtn(icPalette, cp.Configure+" "+spec.name, func() {
										a.openProviderConfig(spec.provider)
									}).Tooltip(cp.Configure)
									if key.isLocalHost {
										myui.Dynamic(func() {
											installing := a.installingProvider.Get() == string(spec.provider)
											errMsg := a.installFailedErr.Get()[spec.provider]
											btnLbl := cp.Install
											if installing {
												btnLbl = cp.Installing
											} else if errMsg != "" {
												btnLbl = authBtnRetryInstall[key.lang]
											}
											formAction(btnLbl, false, func() {
												if a.installingProvider.Peek() == "" {
													a.installProviderNow(spec.provider)
												}
											}).Disabled(installing)
										})
									}
								})
							})
						}
					})
				})
			}

			// Borderless Kettu footer hint + Re-check action.
			if key.hostID != "" {
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
					s.Width(s.Fill), s.Padding(4, 2, 0, 2), s.Gap(10), s.Wrap(true),
				).Children(func() {
					myui.Text(authFooterHint[key.lang]).Style(s.FontSize(12), s.TextColor(colTextTertiary))
					recheckBtn, _ := buttonBase(buttonGhost, authBtnRecheck[key.lang], 28, func() {
						a.refreshProvidersNow(key.hostID)
					})
					recheckBtn.Disabled(a.refreshingProviders.Get).Style(s.Padding(0, 8)).Children(func() {
						myui.Text(authBtnRecheck[key.lang]).Style(buttonTextAttr(buttonGhost, 12.5))
					})
				})
			}
		})
	})
}

// settingsTitleModelCard renders a single-row "Lightweight model" setting
// inside Settings -> Agents, using Shoal's Kettu-style model picker (left Agent
// icon rail + search bar + compact model list + Auto bar; mobile bottom Sheet
// with horizontal Agent tabs).
func (a *App) settingsTitleModelCard(installedList []providerSpec, lang Lang) {
	pickerOpen := myui.NewSignal(false)
	pickerTab := myui.NewSignal("")
	searchQuery := myui.NewSignal("")
	debouncedQuery := debouncedString(searchQuery, searchDebounceDelay)

	resolveTab := func(tab string, prefs client.AgentPrefs) string {
		if tab == "favorites" {
			return "favorites"
		}
		for _, spec := range installedList {
			if string(spec.provider) == tab {
				return tab
			}
		}
		if selProv, selModel := prefs.TitleModelChoice(); selProv != "" && selModel != "" {
			for _, spec := range installedList {
				if spec.provider == selProv {
					return string(selProv)
				}
			}
		}
		if len(installedList) > 0 {
			return string(installedList[0].provider)
		}
		return "favorites"
	}

	type titleModelSelectionView struct {
		prov        client.Provider
		model       string
		label       string
		unavailable bool
	}

	selectionInfo := func() titleModelSelectionView {
		h := a.settingsTargetHost()
		prefs := a.agentPrefs.Get()
		selProv, selModel := prefs.TitleModelChoice()
		if selProv == "" || selModel == "" {
			return titleModelSelectionView{label: titleModelAuto[lang]}
		}
		cap := h.Capability(selProv)
		models := prefs.ModelsFor(cap)
		found := false
		displayLabel := selModel
		for _, m := range models {
			if m.ID == selModel {
				found = true
				if name := strings.TrimSpace(m.DisplayName); name != "" {
					displayLabel = name
				}
				break
			}
		}
		unavailable := !cap.Available || cap.AuthState.Normalized().NeedsAuth() || (len(cap.ModelCatalog) > 0 && !found)
		return titleModelSelectionView{
			prov:        selProv,
			model:       selModel,
			label:       displayLabel,
			unavailable: unavailable,
		}
	}

	myui.Column().Style(s.Gap(8)).Children(func() {
		myui.Text(titleModelGroup[lang]).Style(
			s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(colTextSecondary), s.Padding(0, 2),
		)
		myui.Column().Style(groupCard()).Children(func() {
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
				s.MinHeight(62), s.Padding(12, 16), s.Gap(12),
			).Children(func() {
				myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
					myui.Text(titleModelHeading[lang]).Style(
						s.FontSize(13.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.MaxLines(1),
					)
					myui.Text(func() string {
						if selectionInfo().unavailable {
							return titleModelUnavailableSub[lang]
						}
						return titleModelDesc[lang]
					}).Style(
						s.FontSize(12), s.MaxLines(2), s.MinWidth(0),
						s.Dynamic(func() s.Attr {
							if selectionInfo().unavailable {
								return s.TextColor(s.Palette.Warning)
							}
							return s.TextColor(colTextSecondary)
						}),
					)
				})

				trigger := menuTriggerRow().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
					s.MinWidth(116), s.MaxWidth(240), s.Height(32), s.Padding(0, 10, 0, 10),
					s.Radius(rheaRadiusControl), s.Gap(6), s.NoShrink(true),
					s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
					s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer),
				).Focusable().Role(myui.RoleButton).Label(titleModelSelectLabel[lang]).OnClick(func() {
					nextOpen := !pickerOpen.Peek()
					if nextOpen {
						searchQuery.Set("")
						prefs := a.agentPrefs.Peek()
						pickerTab.Set(resolveTab("", prefs))
					}
					pickerOpen.Set(nextOpen)
				})
				trigger.Children(func() {
					myui.DynamicOn(selectionInfo, func(info titleModelSelectionView) {
						if info.prov != "" && info.model != "" {
							agentMark(info.prov, 14)
						} else {
							glyph(icCpu, 14, colTextSecondary)
						}
						col := s.Palette.Text
						if info.unavailable {
							col = s.Palette.Warning
						}
						myui.Text(info.label).Style(
							s.FontSize(13), s.TextColor(col), s.MaxLines(1), s.MinWidth(0), s.Grow(1),
						)
					})
					glyph(icChevDown, 13, colTextSecondary)
				})

				adaptivePicker(trigger, pickerOpen, titleModelHeading[lang], sheetModels, lang, func(panel myui.Element) {
					isCompact := compactPicker()
					panel.Style(s.Dynamic(func() s.Attr {
						if isCompact() {
							return s.Of(s.Width(s.Fill), s.Padding(0, 0, 12, 0), s.Gap(0))
						}
						return s.Of(pickerSurface(), s.Width(356), s.Padding(0))
					})).Children(func() {
						myui.DynamicOn(isCompact, func(compact bool) {
							renderAutoRow := func() {
								myui.Dynamic(func() {
									curLang := a.lang.Get()
									selProv, selModel := a.agentPrefs.Get().TitleModelChoice()
									isAuto := selProv == "" || selModel == ""
									padY, padX := float32(9), float32(12)
									minH := float32(38)
									sub := titleModelAutoSub[curLang]
									if compact {
										padY, padX = 11, 16
										minH = 48
										sub = titleModelAutoSubLong[curLang]
									}
									myui.Row().Style(
										s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
										s.Width(s.Fill), s.MinHeight(minH), s.Padding(padY, padX), s.Gap(8),
										selectableRow(isAuto), s.Pressed(s.Background(colBarPressed)),
										s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
										s.Cursor(s.CursorPointer), s.NoShrink(true),
									).Focusable().Role(myui.RoleButton).Label(titleModelAuto[curLang]).OnClick(func() {
										a.setTitleModel("", "")
										pickerOpen.Set(false)
									}).Children(func() {
										myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Grow(1), s.MinWidth(0)).Children(func() {
											glyph(icCpu, 14, colTextSecondary)
											myui.Text(titleModelAuto[curLang]).Style(
												s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.NoWrap(true),
											)
											myui.Text(sub).Style(
												s.FontSize(11.5), s.TextColor(colTextTertiary), s.MaxLines(1), s.MinWidth(0), s.Grow(1),
											)
										})
										if isAuto {
											glyph(icCheck, 14, colBarInk)
										}
									})
								})
							}

							renderModelPane := func() {
								embeddedSearch(searchQuery, func() string {
									cp := a.str()
									prefs := a.agentPrefs.Get()
									tab := resolveTab(pickerTab.Get(), prefs)
									if tab == "favorites" {
										return cp.SearchFavModels
									}
									return fmt.Sprintf(cp.SearchModelsFmt, providerDisplayName(client.Provider(tab)))
								}, a.lang.Peek(), false)

								listStyle := s.MaxHeight(252)
								if compact {
									listStyle = s.Of(s.Grow(1), s.MinHeight(120), s.MaxHeight(340))
								}
								myui.ScrollView().Scrollbars(false).Style(s.Width(s.Fill), listStyle).Children(func() {
									myui.Dynamic(func() {
										curLang := a.lang.Get()
										cp := stringsFor(curLang)
										h := a.settingsTargetHost()
										prefs := a.agentPrefs.Get()
										activeTab := resolveTab(pickerTab.Get(), prefs)
										selProv, selModel := prefs.TitleModelChoice()
										q := strings.ToLower(strings.TrimSpace(debouncedQuery.Get()))

										type rowEntry struct {
											prov client.Provider
											mi   client.ModelInfo
										}
										var visible []rowEntry
										selectedInCatalog := false
										for _, spec := range installedList {
											cap := h.Capability(spec.provider)
											models := prefs.ModelsFor(cap)
											for _, mi := range models {
												if selProv == spec.provider && selModel == mi.ID {
													selectedInCatalog = true
												}
												if activeTab == "favorites" {
													if !prefs.IsModelFavorite(spec.provider, mi.ID) {
														continue
													}
												} else if string(spec.provider) != activeTab {
													continue
												}
												if q != "" {
													hay := strings.ToLower(mi.DisplayName + " " + mi.ID + " " + mi.Provider + " " + spec.name)
													if !strings.Contains(hay, q) {
														continue
													}
												}
												visible = append(visible, rowEntry{prov: spec.provider, mi: mi})
											}
										}

										myui.Column().Style(s.Padding(6, 8), s.Gap(2)).Children(func() {
											if selProv != "" && selModel != "" && !selectedInCatalog &&
												(activeTab == string(selProv) || activeTab == "favorites") &&
												(q == "" || strings.Contains(strings.ToLower(selModel), q)) {
												myui.Row().Style(
													s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
													s.Height(pickerDimension(32, 48)), s.Padding(0, 10), s.Gap(8),
													s.Radius(rheaRadiusControl), s.Background(colRowSelected),
												).Children(func() {
													myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Grow(1), s.MinWidth(0)).Children(func() {
														agentMark(selProv, 14.5)
														myui.Text(selModel).Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(s.Palette.Warning), s.MaxLines(1), s.MinWidth(0))
														myui.Text(titleModelUnavailableBadge[curLang]).Style(s.FontSize(11.5), s.TextColor(s.Palette.Warning), s.NoWrap(true), s.NoShrink(true))
													})
													glyph(icCheck, 14, s.Palette.Warning)
												})
											}

											if len(visible) == 0 {
												emptyTxt := cp.NoMatchingModels
												if activeTab == "favorites" && q == "" {
													emptyTxt = cp.NoFavoriteModels
												}
												myui.Row().Style(s.Width(s.Fill), s.Justify(s.Center), s.Padding(18, 8)).Children(func() {
													myui.Text(emptyTxt).Style(s.FontSize(12.5), s.TextColor(colTextTertiary))
												})
												return
											}

											for _, ent := range visible {
												ent := ent
												checked := selProv == ent.prov && selModel == ent.mi.ID
												title := strings.TrimSpace(ent.mi.DisplayName)
												if title == "" {
													title = ent.mi.ID
												}
												subProv := formatSubProvider(ent.mi.Provider)
												compactModelRow(ent.prov, title, subProv, checked, false, func() {
													a.setTitleModel(ent.prov, ent.mi.ID)
													pickerOpen.Set(false)
												}, nil)
											}
										})
									})
								})
							}

							if compact {
								// Mobile bottom Sheet header
								myui.Dynamic(func() {
									curLang := a.lang.Get()
									h := a.settingsTargetHost()
									myui.Row().Style(
										s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
										s.Width(s.Fill), s.Padding(0, 16, 10, 16), s.Gap(8),
										s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
									).Children(func() {
										myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
											myui.Text(titleModelHeading[curLang]).Style(
												s.FontSize(15), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.MaxLines(1),
											)
											if hostName := strings.TrimSpace(h.Name); hostName != "" {
												myui.Text(fmt.Sprintf(titleModelSheetHost[curLang], hostName)).Style(
													s.FontSize(12.5), s.TextColor(colTextSecondary), s.MaxLines(1),
												)
											}
										})
										iconBtn(icClose, stringsFor(curLang).CloseHint, func() { pickerOpen.Set(false) }).Style(
											s.Width(32), s.Height(32), s.Radius(16), s.Background(colSurfaceSubtle),
										)
									})
								})
								renderAutoRow()
								// Horizontal Agent tab bar (matching composer mobile model sheet)
								myui.Dynamic(func() {
									cp := a.str()
									h := a.settingsTargetHost()
									prefs := a.agentPrefs.Get()
									activeTab := resolveTab(pickerTab.Get(), prefs)
									tabBtn := func(tabID, label string, active bool, dotCol *s.Color, icon func()) {
										barCol := s.Transparent
										if active {
											barCol = s.Palette.Text
										}
										btn := myui.Column().Style(
											s.Width(48), s.Height(48), s.Align(s.Center), s.Justify(s.SpaceBetween),
											s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer), s.NoShrink(true),
										).Focusable().Role(myui.RoleButton).Label(label).OnClick(func() {
											pickerTab.Set(tabID)
										})
										btn.Children(func() {
											myui.Box().Style(s.Height(2))
											myui.Box().Style(s.Width(28), s.Height(28), s.Align(s.Center), s.Justify(s.Center), s.Position(s.Relative)).Children(func() {
												icon()
												if dotCol != nil {
													myui.Box().Style(
														s.Position(s.Absolute), s.Top(2), s.Right(2),
														s.Width(6), s.Height(6), s.Radius(3),
														s.Background(*dotCol),
													)
												}
											})
											myui.Box().Style(s.Width(22), s.Height(2), s.Radius(1), s.Background(barCol))
										})
									}
									myui.ScrollView().Scrollbars(false).Style(
										s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2),
										s.Width(s.Fill), s.Height(48), s.NoShrink(true), s.Padding(0, 10),
										s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
									).Children(func() {
										tabBtn("favorites", cp.Favorites, activeTab == "favorites", nil, func() {
											col := colTextTertiary
											if activeTab == "favorites" {
												col = s.Palette.Text
											}
											glyph(icStar, 15.5, col)
										})
										for _, spec := range installedList {
											spec := spec
											id := string(spec.provider)
											cap := h.Capability(spec.provider)
											dot := s.Palette.Success
											if cap.AuthState.Normalized().NeedsAuth() {
												dot = s.Palette.Warning
											}
											tabBtn(id, spec.name, activeTab == id, &dot, func() {
												agentMark(spec.provider, 16)
											})
										}
									})
								})
								renderModelPane()
								myui.Text(func() string { return titleModelDesc[a.lang.Get()] }).Style(
									s.FontSize(12), s.TextColor(colTextTertiary), s.Padding(6, 16, 4, 16),
								)
								return
							}

							// Desktop/Tablet: Top Auto bar + Kettu-style left Agent icon rail (48 DIP) + right search & models.
							renderAutoRow()
							myui.Row().Style(s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Stretch)).Children(func() {
								myui.Column().Style(
									s.Width(48), s.Padding(8, 0), s.Gap(4), s.Align(s.Center), s.NoShrink(true),
									s.Background(colCanvasSubtle),
									s.BorderWidth(0, 1, 0, 0), s.BorderColor(colHairline),
								).Children(func() {
									myui.Dynamic(func() {
										cp := a.str()
										h := a.settingsTargetHost()
										prefs := a.agentPrefs.Get()
										activeTab := resolveTab(pickerTab.Get(), prefs)
										railBtn := func(tabID, label string, active bool, dotCol *s.Color, icon func()) {
											barCol := s.Transparent
											bg := s.Transparent
											if active {
												barCol = s.Palette.Text
												bg = colRowSelected
											}
											btn := myui.Row().Style(
												s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
												s.Width(s.Fill), s.Height(36), s.Position(s.Relative),
												s.Cursor(s.CursorPointer), s.NoShrink(true),
											).Focusable().Role(myui.RoleButton).Label(label).Tooltip(label).OnClick(func() {
												pickerTab.Set(tabID)
											})
											btn.Children(func() {
												myui.Box().Style(
													s.Position(s.Absolute), s.Left(0), s.Top(9), s.Width(2.5), s.Height(18), s.Radius(1.5),
													s.Background(barCol),
												)
												myui.Box().Style(
													s.Width(32), s.Height(32),
													s.Radius(rheaRadiusControl), s.Align(s.Center), s.Justify(s.Center),
													s.Position(s.Relative), s.Background(bg),
													s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
												).Children(func() {
													icon()
													if dotCol != nil {
														myui.Box().Style(
															s.Position(s.Absolute), s.Top(3), s.Right(3),
															s.Width(6), s.Height(6), s.Radius(3),
															s.Background(*dotCol),
														)
													}
												})
											})
										}

										favCol := colTextTertiary
										if activeTab == "favorites" {
											favCol = s.Palette.Text
										}
										railBtn("favorites", cp.Favorites, activeTab == "favorites", nil, func() {
											glyph(icStar, 15.5, favCol)
										})
										for _, spec := range installedList {
											spec := spec
											id := string(spec.provider)
											cap := h.Capability(spec.provider)
											dot := s.Palette.Success
											if cap.AuthState.Normalized().NeedsAuth() {
												dot = s.Palette.Warning
											}
											railBtn(id, spec.name, activeTab == id, &dot, func() {
												agentMark(spec.provider, 16)
											})
										}
									})
								})
								myui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(renderModelPane)
							})
						})
					})
				}, myui.Placement{Side: myui.SideBottom, Align: s.End, Offset: 6, EdgeMargin: 8})
			})
		})
	})
}

// settingsWorkspacesSection renders Zeron's Settings -> Projects page.
func (a *App) settingsWorkspacesSection() {
	a.settingsProjectsSection()
}

func primaryModKeycap() string {
	if myui.Cmd == myui.Super {
		return "⌘"
	}
	return "Ctrl"
}

func (a *App) settingsShortcutsSection() {
	lang := a.lang.Get()
	cp := stringsFor(lang)
	mod := primaryModKeycap()
	shell := a.shellApp()

	myui.Watch(a.enterToSend.Get, func(on, _ bool) {
		if on != a.lastSavedEnterToSend {
			a.saveEnterToSend(on)
		}
	})

	myui.Column().Style(s.Gap(20)).Children(func() {
		settingsTitle(cp.Shortcuts)
		myui.Column().Style(groupCard()).Children(func() {
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12),
				s.Padding(13, 16), s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
			).Children(func() {
				myui.Text(cp.EnterToSend).Style(s.FontSize(13.5), s.FontWeight(s.Medium))
				myui.Switch(a.enterToSend, "").Label(cp.EnterToSend)
			})
			dynamicShortcutRow(cp.Send, func() string {
				if a.enterToSend.Get() {
					return "↵"
				}
				return mod + " ↵"
			}, true)
			dynamicShortcutRow(cp.NewLine, func() string {
				if a.enterToSend.Get() {
					return mod + " ↵"
				}
				return "↵"
			}, false)
		})

		myui.Column().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
				s.Gap(10), s.Padding(0, 4), s.Wrap(true),
			).Children(func() {
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
					myui.Text([2]string{"应用快捷键", "App shortcuts"}[lang]).Style(
						s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(colTextTertiary),
					)
					myui.DynamicOn(func() int {
						return customShortcutCountFromPrefs(shell.appPrefs.Get())
					}, func(n int) {
						if n > 0 {
							badgeText := [2]string{
								fmt.Sprintf("已自定义 %d 项", n),
								fmt.Sprintf("%d customized", n),
							}[lang]
							rheaPillBadge(badgeText, nil, colTextSecondary, colSurfaceSubtle, colHairline)
						}
					})
				})
				formAction([2]string{"恢复全部默认", "Reset all"}[lang], false, a.resetAllShortcuts).
					Disabled(func() bool { return customShortcutCountFromPrefs(shell.appPrefs.Get()) == 0 })
			})

			myui.Column().Style(groupCard()).Children(func() {
				for i, spec := range shortcutRegistry {
					a.customizableShortcutRow(spec, lang, i < len(shortcutRegistry)-1)
				}
			})
		})

		myui.Column().Style(groupCard()).Children(func() {
			shortcutRow(splitFocusPaneCopy[lang], mod+" 1–9", false)
		})
	})
}

func (a *App) customizableShortcutRow(spec shortcutSpec, lang Lang, divider bool) {
	shell := a.shellApp()
	title := spec.Label(lang)
	myui.Row().Style(settingsRow(false, divider)).Children(func() {
		myui.OnCleanup(func() {
			if shell.recordingShortcutID.Peek() == spec.ID {
				a.stopShortcutRecording()
			}
		})
		myui.Column().Style(s.Grow(1), s.MinWidth(180), s.Gap(2)).Children(func() {
			myui.Text(title).Style(s.FontSize(13.5))
			myui.DynamicOn(func() string {
				fb := shell.shortcutRecordHint.Get()
				if fb.ActionID == spec.ID {
					return fb.Message
				}
				return ""
			}, func(msg string) {
				if msg != "" {
					formErrorText(msg).Style(s.FontSize(11.5))
				}
			})
		})

		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
			myui.Show(func() bool {
				return isShortcutCustomized(shell.appPrefs.Get(), spec.ID)
			}, func() {
				resetLabel := [2]string{"重置 " + title, "Reset " + title}[lang]
				formAction([2]string{"重置", "Reset"}[lang], false, func() { a.resetShortcut(spec.ID) }).Label(resetLabel)
			})

			recordLabel := [2]string{title + " 快捷键", title + " shortcut"}[lang]
			var recBtn myui.Element
			recBtn = myui.Row().Style(s.Dynamic(func() s.Attr {
				recording := shell.recordingShortcutID.Get() == spec.ID
				if recording {
					return s.Of(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center), s.Gap(4),
						s.MinHeight(28), s.MinWidth(88), s.Padding(4, 10), s.Radius(rheaRadiusControl),
						s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colFocusBorder),
						s.Cursor(s.CursorPointer), s.NoShrink(true),
					)
				}
				return s.Of(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center), s.Gap(4),
					s.MinHeight(28), s.Padding(4, 8), s.Radius(rheaRadiusControl),
					s.BorderWidth(1), s.BorderColor(s.Transparent),
					s.Hover(s.Background(colRowHover), s.BorderColor(colHairline)),
					s.Pressed(s.Background(colBarPressed)),
					s.Cursor(s.CursorPointer), s.NoShrink(true),
				)
			})).Focusable().Role(myui.RoleButton).Label(recordLabel).OnClick(func() {
				if shell.recordingShortcutID.Peek() == spec.ID {
					a.stopShortcutRecording()
					return
				}
				shell.shortcutRecordHint.Set(shortcutRecordFeedback{})
				shell.recordingShortcutID.Set(spec.ID)
				recBtn.Focus(myui.FocusOptions{PreventScroll: true})
			}).OnFocus(func(focused bool) {
				if !focused && shell.recordingShortcutID.Peek() == spec.ID {
					a.stopShortcutRecording()
				}
			}).OnKey(func(k myui.KeyEvent) bool {
				if shell.recordingShortcutID.Peek() != spec.ID {
					return false
				}
				if k.Repeat {
					return true
				}
				if k.Key == myui.KeyEscape && k.Mods == 0 {
					a.stopShortcutRecording()
					return true
				}
				if k.Key == myui.KeyUnknown {
					return true
				}
				candidate := shortcutBinding{Mods: k.Mods, Key: k.Key}
				if !isValidShortcutBinding(candidate) {
					shell.shortcutRecordHint.Set(shortcutRecordFeedback{
						ActionID: spec.ID,
						Message: [2]string{
							"请配合修饰键（如 " + primaryModKeycap() + " / Alt）或功能键使用",
							"Include a modifier key (e.g. " + primaryModKeycap() + " / Alt) or use a function key",
						}[lang],
					})
					return true
				}
				if owner, conflict := findShortcutConflict(shell.appPrefs.Peek(), spec.ID, candidate, lang); conflict {
					shell.shortcutRecordHint.Set(shortcutRecordFeedback{
						ActionID: spec.ID,
						Message: [2]string{
							fmt.Sprintf("已被「%s」占用", owner),
							fmt.Sprintf("Already used by \"%s\"", owner),
						}[lang],
					})
					return true
				}
				a.setShortcutOverride(spec.ID, candidate)
				a.stopShortcutRecording()
				return true
			})

			type recState struct {
				recording bool
				keycaps   string
			}
			recBtn.Children(func() {
				myui.DynamicOn(func() recState {
					return recState{
						recording: shell.recordingShortcutID.Get() == spec.ID,
						keycaps:   shortcutKeycaps(effectiveBindingFromPrefs(shell.appPrefs.Get(), spec.ID)),
					}
				}, func(st recState) {
					if st.recording {
						myui.Text([2]string{"按下快捷键…", "Press keys…"}[lang]).Style(
							s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(colAccentTint), s.NoWrap(true),
						)
						return
					}
					for _, k := range strings.Fields(st.keycaps) {
						keycapBadge(k)
					}
				})
			})
		})
	})
}

func settingsRow(detail, divider bool) s.Attr {
	return s.Of(s.Align(s.Center), s.Justify(s.SpaceBetween), s.Wrap(true), s.Gap(12),
		s.MinHeight(settingsRowHeight), s.When(detail, s.MinHeight(settingsDetailHeight)),
		s.Margin(0, 16), s.Padding(12, 0), s.When(divider, s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline)))
}

func settingsGroupRow(title, subtitle string, divider bool, trailing func()) {
	myui.Row().Style(settingsRow(subtitle != "", divider)).Children(func() {
		myui.Column().Style(s.Grow(1), s.MinWidth(180), s.Gap(2)).Children(func() {
			myui.Text(title).Style(s.FontSize(13.5))
			if subtitle != "" {
				myui.Text(subtitle).Style(s.FontSize(12), s.TextColor(colTextSecondary))
			}
		})
		trailing()
	})
}

// segmentedPillTrack draws Rhea's inset segmented radio-group track.
func segmentedPillTrack(children func()) {
	segmentedRadioTrack(false, children)
}

func segmentedPillChoice(label string, active bool, onClick func()) {
	segmentedRadioChoice(label, active, false, onClick)
}

func shortcutRow(title, keys string, divider bool) {
	settingsGroupRow(title, "", divider, func() {
		myui.Row().Style(s.Direction(s.Horizontal), s.Gap(4)).Children(func() {
			for _, k := range strings.Fields(keys) {
				keycapBadge(k)
			}
		})
	})
}

func dynamicShortcutRow(title string, keys func() string, divider bool) {
	settingsGroupRow(title, "", divider, func() {
		myui.Row().Style(s.Direction(s.Horizontal), s.Gap(4)).Children(func() {
			myui.DynamicOn(keys, func(ks string) {
				for _, k := range strings.Fields(ks) {
					keycapBadge(k)
				}
			})
		})
	})
}
