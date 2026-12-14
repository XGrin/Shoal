package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

const (
	settingsSecAppearance = 0
	settingsSecHosts      = 1
	settingsSecProviders  = 2
	settingsSecWorkspaces = 3
	settingsSecShortcuts  = 4
	settingsSecActivity   = 5
	settingsSecWorktrees  = 6
)

// Shared by the sidebar, the search palette and the settings navigation.
var settingsIcons = [...]*myui.SVG{
	settingsSecAppearance: icPalette,
	settingsSecHosts:      icServer,
	settingsSecProviders:  icCpu,
	settingsSecWorkspaces: icFolder,
	settingsSecShortcuts:  icKeyboard,
	settingsSecActivity:   icInbox,
	settingsSecWorktrees:  icWorktree,
}

// desktopSettingsView mirrors Zeron's full-pane framed settings layout (zeron-10-settings-appearance.png),
// sharing the exact same rail width & 6px divider geometry as sidebarShell so switching between
// Chat and Settings keeps both the left rail and right canvas pixel-aligned with zero jump.
func (a *App) desktopSettingsView(minW, maxW, mainMinW float32) {
	dragging := myui.NewSignal(false)
	shellRow := myui.Row().Style(
		s.Direction(s.Horizontal), s.Width(s.Fill), s.Height(s.Fill),
		s.MinWidth(0), s.MinHeight(0),
	)
	rowSize := shellRow.Size()
	shellRow.Children(func() {
		myui.Column().Style(
			s.Width(func() float32 {
				return clampSidebarWidth(a.sidebarWidth.Get(), rowSize.Get().Width, minW, maxW, mainMinW)
			}),
			s.NoShrink(true), s.Height(s.Fill),
		).Children(func() {
			a.framedSurface(colSidebarBg, func() {
				myui.Column().Style(s.Padding(12, 10, 12, 10), s.Gap(10), s.Grow(1), s.MinHeight(0)).Children(func() {
					// Top "← Back to chat" button (exact zeron-10-settings-appearance.png placement)
					backRow := myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7),
						s.Height(32), s.Padding(0, 8), s.Radius(7),
						s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer),
					).Focusable().Role(myui.RoleButton).Label(func() string { return a.str().Back }).
						OnClick(func() { a.leaveSettings() })
					backRow.Children(func() {
						glyph(icArrowLeft, 14, colTextSecondary)
						myui.Text(func() string { return a.str().BackToChat }).Style(
							s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(colTextSecondary),
						)
					})

					// Settings search bar
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7),
						s.Height(32), s.Padding(0, 9), s.Radius(8),
						s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
					).Children(func() {
						glyph(icSearch, 13, colTextTertiary)
						inp := myui.TextInput(a.settingsSearch).Placeholder(func() string { return a.str().SearchSettingsHint })
						inp.Label("Search settings").Style(
							s.Grow(1), s.MinWidth(0), s.Height(26),
							s.Background(s.Transparent), s.BorderWidth(0), s.Padding(0), s.FontSize(12.5),
						)
					})

					// Grouped navigation items
					debouncedSettingsSearch := debouncedString(a.settingsSearch, searchDebounceDelay)
					myui.ScrollView().Scrollbars(false).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
						myui.Dynamic(func() {
							cp := a.str()
							lang := a.lang.Get()
							q := strings.ToLower(strings.TrimSpace(debouncedSettingsSearch.Get()))
							matches := func(terms ...string) bool {
								if q == "" {
									return true
								}
								for _, t := range terms {
									if strings.Contains(strings.ToLower(t), q) {
										return true
									}
								}
								return false
							}

							myui.Column().Style(s.Gap(14), s.Padding(4, 0)).Children(func() {
								showApp := matches(cp.Appearance, cp.Language, cp.ThemeDark, cp.ThemeLight, "appearance", "theme", "language")
								showActivity := matches(sideActivity[lang], actViewLabel[lang], actWorkingLabel[lang], actSleepLabel[lang], actArchiveLabel[lang], actSearchTerms[0], actSearchTerms[1])
								showKeys := matches(cp.Shortcuts, "shortcuts", "keyboard")
								if showApp || showActivity || showKeys {
									myui.Column().Style(s.Gap(2)).Children(func() {
										settingsGroupLabel(cp.SettingsGroupPersonal)
										if showApp {
											settingsNavRow(settingsIcons[settingsSecAppearance], func() string { return a.str().Appearance }, func() bool { return a.settingsSection.Get() == settingsSecAppearance }, func() {
												a.visitSettings(settingsSecAppearance)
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

								showHosts := matches(cp.Devices, cp.AddRemoteHost, "hosts", "remote", "wss")
								showProviders := matches(cp.Agents, "claude", "codex", "providers", "runtime")
								showWorkspaces := matches(cp.Workspaces, cp.AddProject, "项目", "文件夹", "重命名", "移除", "workspaces", "projects", "folders", "rename", "remove")
								showWorktrees := matches(worktreesPageTitle[lang], cleanupTitle[lang], cleanupDelSessTitle[lang], cleanupMergedTitle[lang], cleanupInactTitle[lang], cleanupSearchTerms[0], cleanupSearchTerms[1])
								if showHosts || showProviders || showWorkspaces || showWorktrees {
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
									})
								}
							})
						})
					})
				})
			})
		})
		a.sidebarDivider(shellRow, minW, maxW, mainMinW, nil, dragging)
		myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
			a.framedSurface(colCanvasBg, func() {
				myui.ScrollView().Style(s.Grow(1), s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					myui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Padding(32, 32)).Children(func() {
						myui.Column().Style(s.Width(s.Fill), s.MaxWidth(620), s.Gap(22)).Children(func() {
							myui.Dynamic(func() {
								switch a.settingsSection.Get() {
								case settingsSecActivity:
									a.settingsActivitySection()
								case settingsSecHosts:
									a.settingsHostsSection(false)
								case settingsSecProviders:
									a.settingsProvidersSection()
								case settingsSecWorkspaces:
									a.settingsWorkspacesSection()
								case settingsSecWorktrees:
									a.settingsWorktreesSection()
								case settingsSecShortcuts:
									a.settingsShortcutsSection()
								default:
									a.settingsAppearanceSection()
								}
							})
						})
					})
				})
			})
		})
	})
}

func settingsGroupLabel(title string) {
	myui.Text(title).Style(
		s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(colTextTertiary),
		s.Padding(2, 10, 4, 10),
	)
}

// mobileSettingsContent renders the stacked grouped settings inside a mobile bottom Sheet.
// Hosts come first on mobile so remote WSS pairing is immediately visible without scrolling.
func (a *App) mobileSettingsContent() {
	myui.Column().Style(s.Width(s.Fill), s.Gap(24)).Children(func() {
		myui.Dynamic(func() { a.settingsHostsSection(true) })
		myui.Dynamic(func() { a.settingsProvidersSection() })
		a.settingsWorkspacesSection()
		a.settingsWorktreesSection()
		myui.Dynamic(func() { a.settingsAppearanceSection() })
	})
}

func settingsNavRow(ic *myui.SVG, label func() string, active func() bool, onClick func()) {
	r := myui.Row().Style(s.Dynamic(func() s.Attr {
		bg := s.Transparent
		if active() {
			bg = colRowSelected
		}
		return s.Of(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(9),
			s.Height(31), s.Padding(0, 10), s.Radius(7),
			s.Background(bg), s.Hover(s.Background(colRowHover)),
			s.Cursor(s.CursorPointer),
		)
	})).Focusable().Role(myui.RoleButton).Label(label).OnClick(onClick)
	r.Children(func() {
		glyph(ic, 14, colBarInk)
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

	myui.Column().Style(s.Gap(18)).Children(func() {
		myui.Column().Style(s.Gap(4)).Children(func() {
			myui.Text(cp.Appearance).Style(s.FontSize(20), s.FontWeight(s.Semibold))
			myui.Text(cp.AppearanceSub).Style(s.FontSize(13), s.TextColor(colTextSecondary))
		})

		// Card 1: Theme Mode + Live Visual Preview Cards (matching zeron-10-settings-appearance.png)
		myui.Column().Style(
			s.Width(s.Fill), s.Radius(12),
			s.Background(colSurfaceSubtle),
			s.BorderWidth(1), s.BorderColor(colHairline),
		).Children(func() {
			settingsGroupRow(cp.ThemeModeTitle, cp.ThemeModeSub, true, func() {
				segmentedPillTrack(func() {
					segmentedPillChoice(cp.ThemeSystem, curTheme == ThemeSystem, func() { a.themeMode.Set(ThemeSystem) })
					segmentedPillChoice(cp.ThemeLight, curTheme == ThemeLight, func() { a.themeMode.Set(ThemeLight) })
					segmentedPillChoice(cp.ThemeDark, curTheme == ThemeDark, func() { a.themeMode.Set(ThemeDark) })
				})
			})

			// Live native Light / Dark visual preview thumbnails
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Padding(14, 16), s.Gap(12), s.Wrap(true),
			).Children(func() {
				themePreviewCard(cp.ThemeLight, false, curTheme == ThemeLight, func() { a.themeMode.Set(ThemeLight) })
				themePreviewCard(cp.ThemeDark, true, curTheme == ThemeDark, func() { a.themeMode.Set(ThemeDark) })
			})
		})

		// Card 2: Dedicated Language Card (cleanly separated from Theme)
		myui.Column().Style(
			s.Width(s.Fill), s.Radius(12),
			s.Background(colSurfaceSubtle),
			s.BorderWidth(1), s.BorderColor(colHairline),
		).Children(func() {
			settingsGroupRow(cp.Language, cp.LanguageSub, false, func() {
				segmentedPillTrack(func() {
					segmentedPillChoice("简体中文", curLang == LangZH, func() { a.lang.Set(LangZH) })
					segmentedPillChoice("English", curLang == LangEN, func() { a.lang.Set(LangEN) })
				})
			})
		})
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

	myui.Column().Style(s.Gap(22)).Children(func() {
		myui.Column().Style(s.Gap(4)).Children(func() {
			myui.Text(sideActivity[lang]).Style(s.FontSize(20), s.FontWeight(s.Semibold))
			myui.Text(actSettingsDesc[lang]).Style(s.FontSize(13), s.TextColor(colTextSecondary))
		})

		// Card 1: Activity sidebar master switch
		myui.Column().Style(
			s.Width(s.Fill), s.Radius(12), s.Overflow(s.Clip),
			s.Background(colSurfaceSubtle),
			s.BorderWidth(1), s.BorderColor(colHairline),
		).Children(func() {
			settingsGroupRow(actViewLabel[lang], actViewDesc[lang], false, func() {
				myui.Switch(a.activityRecentSig, "").Label(actViewLabel[lang])
			})
		})

		// Section 2: Activity list behavior (Working shelf + Sleep info)
		myui.Column().Style(s.Gap(8)).Children(func() {
			myui.Text(sideActivity[lang]).Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.Padding(0, 2))
			myui.Column().Style(
				s.Width(s.Fill), s.Radius(12), s.Overflow(s.Clip),
				s.Background(colSurfaceSubtle),
				s.BorderWidth(1), s.BorderColor(colHairline),
			).Disabled(isOff).Children(func() {
				settingsGroupRow(actWorkingLabel[lang], actWorkingDesc[lang], true, func() {
					myui.Switch(a.activityWorkingSig, "").Label(actWorkingLabel[lang])
				})
				settingsGroupRow(actSleepLabel[lang], actSleepDesc[lang], false, func() {})
			})
		})

		// Section 3: Archiving (Auto-archive idle chats)
		myui.Column().Style(s.Gap(8)).Children(func() {
			myui.Text(actArchiveSection[lang]).Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.Padding(0, 2))
			myui.Column().Style(
				s.Width(s.Fill), s.Radius(12), s.Overflow(s.Clip),
				s.Background(colSurfaceSubtle),
				s.BorderWidth(1), s.BorderColor(colHairline),
			).Disabled(isOff).Children(func() {
				settingsGroupRow(actArchiveLabel[lang], actArchiveDesc[lang], false, func() {
					sel := myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
						s.Width(160), s.Height(34), s.Padding(0, 12), s.Radius(9), s.NoShrink(true),
						s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
						s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer),
					).Focusable().Role(myui.RoleButton).Label(actArchiveLabel[lang]).PopoverMenuButton(func(m *myui.Menu) {
						curLang := a.lang.Peek()
						curDays := a.sidebarPrefs.Peek().ArchiveAfterDays
						styleSidebarMenu(m)
						for _, days := range activityArchiveAfterOptions {
							days := days
							m.Item(archiveAfterLabel(curLang, days)).Trailing(checkMark(curDays == days)).OnClick(func() {
								p := a.sidebarPrefs.Peek()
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
	shellBg := s.Hex("#e8e8eb")
	sideBg := s.Hex("#f0f0f2")
	canvasBg := s.Hex("#f5f5f7")
	barInk := s.RGBA(0, 0, 0, 0.14)
	cardBg := s.Hex("#ffffff")
	if dark {
		shellBg = s.Hex("#222225")
		sideBg = s.Hex("#29292d")
		canvasBg = s.Hex("#2f2f33")
		barInk = s.RGBA(255, 255, 255, 0.18)
		cardBg = s.Hex("#27272b")
	}
	edge := colHairline
	if selected {
		edge = colPrimaryBg
	}
	card := myui.Column().Style(
		s.Grow(1), s.MinWidth(140), s.Gap(8), s.Hover(s.Opacity(0.92)), s.Pressed(s.Opacity(0.8)), s.Cursor(s.CursorPointer),
	).Focusable().Role(myui.RoleButton).Label(label + " preview").OnClick(onClick)
	card.Children(func() {
		// Mini-window thumbnail
		myui.Column().Style(
			s.Width(s.Fill), s.Height(78), s.Radius(10), s.Padding(6), s.Gap(5),
			s.Background(shellBg), s.BorderWidth(1.5), s.BorderColor(edge),
		).Children(func() {
			// Mini traffic dots
			myui.Row().Style(s.Direction(s.Horizontal), s.Gap(3), s.Padding(0, 2)).Children(func() {
				myui.Box().Style(s.Width(5), s.Height(5), s.Radius(2.5), s.Background(barInk))
				myui.Box().Style(s.Width(5), s.Height(5), s.Radius(2.5), s.Background(barInk))
				myui.Box().Style(s.Width(5), s.Height(5), s.Radius(2.5), s.Background(barInk))
			})
			// Mini sidebar + canvas
			myui.Row().Style(s.Direction(s.Horizontal), s.Grow(1), s.Gap(5)).Children(func() {
				myui.Column().Style(s.Width(38), s.Height(s.Fill), s.Radius(5), s.Padding(5), s.Gap(4), s.Background(sideBg)).Children(func() {
					myui.Box().Style(s.Width(s.Fill), s.Height(4), s.Radius(2), s.Background(barInk))
					myui.Box().Style(s.Width(22), s.Height(4), s.Radius(2), s.Background(barInk))
				})
				myui.Column().Style(s.Grow(1), s.Height(s.Fill), s.Radius(5), s.Padding(6), s.Justify(s.End), s.Background(canvasBg)).Children(func() {
					myui.Box().Style(s.Width(s.Fill), s.Height(16), s.Radius(5), s.Background(cardBg), s.BorderWidth(1), s.BorderColor(barInk))
				})
			})
		})
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Padding(0, 2)).Children(func() {
			myui.Text(label).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
			if selected {
				glyph(icCheck, 12.5, s.Palette.Text)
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

	myui.Column().Style(s.Gap(20)).Children(func() {
		// Consistent page header across all Settings pages: 20px title left + single primary CTA right
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12)).Children(func() {
			myui.Text(cp.Devices).Style(s.FontSize(20), s.FontWeight(s.Semibold))
			if canManageRemote && !(mobileMode && len(hosts) == 0) {
				addBtn := myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5),
					s.Height(30), s.Padding(0, 12), s.Radius(8), s.NoShrink(true),
					s.Background(colPrimaryBg), s.Hover(s.Background(colPrimaryHover)), s.Pressed(s.Opacity(0.8)),
					s.Cursor(s.CursorPointer),
				).Focusable().Role(myui.RoleButton).Label(cp.AddRemoteHost).
					OnClick(func() {
						a.pairingErr.Set("")
						a.showManualPin.Set(false)
						a.remoteAddFormOpen.Set(true)
					})
				addBtn.Children(func() {
					glyph(icPlus, 13, colPrimaryInk)
					myui.Text(cp.AddRemoteHost).Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(colPrimaryInk), s.NoWrap(true))
				})
			}
		})

		if separateLocal {
			// Section 1: Bundled Local Engine (uniform 48px rows, aligned left & right edges)
			a.settingsLocalEngineCard(localHost, hasLocal, canShareHost)

			// Section 2: Added Remote Connections (only shown when remote hosts exist)
			if len(remoteHosts) > 0 {
				myui.Column().Style(s.Gap(8)).Children(func() {
					myui.Text(cp.RemoteHosts).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(colTextSecondary), s.Padding(0, 2))
					a.renderHostListCard(remoteHosts, canSim)
				})
			}
			return
		}

		if len(hosts) > 0 {
			a.renderHostListCard(hosts, canSim)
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
				s.Width(s.Fill), s.Padding(16), s.Radius(12), s.Gap(12),
				s.Background(colSurfaceSubtle),
				s.BorderWidth(1), s.BorderColor(colHairline),
			).Children(func() {
				a.remotePairingFields(false)
			})
		}
	})
}

func (a *App) renderHostListCard(hosts []client.Host, canSim bool) {
	cp := a.str()
	myui.Column().Style(
		s.Width(s.Fill), s.Radius(12), s.Overflow(s.Clip),
		s.Background(colSurfaceSubtle),
		s.BorderWidth(1), s.BorderColor(colHairline),
	).Children(func() {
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
				s.Padding(13, 16), s.Gap(12),
				s.BorderWidth(0, 0, bw, 0), s.BorderColor(colHairline),
			).Children(func() {
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(12), s.Grow(1), s.MinWidth(0)).Children(func() {
					myui.Row().Style(
						s.Width(32), s.Height(32), s.Radius(8), s.Align(s.Center), s.Justify(s.Center),
						s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairline), s.NoShrink(true),
					).Children(func() {
						glyph(hostIcon, 15.5, colTextSecondary)
					})
					myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7)).Children(func() {
							myui.Text(h.Name).Style(s.FontSize(13.5), s.FontWeight(s.Semibold), s.MaxLines(1))
							myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
								statusDot(connColor(h.ConnState), 6)
								myui.Text(connLabel(cp, h.ConnState)).Style(s.FontSize(11.5), s.TextColor(colTextSecondary), s.NoWrap(true))
							})
						})
						if meta != "" {
							myui.Text(meta).Style(s.FontSize(11.5), s.TextColor(colTextTertiary), s.MaxLines(1))
						}
					})
				})

				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
					iconBtn(icPencil, cp.RenameHost+" "+h.Name, func() {
						a.startRenameHost(h)
					}).Tooltip(cp.RenameHost)
					if canSim {
						if h.ConnState == client.ConnConnected {
							hostActionBtn(cp.SimulateOffline, false, func() {
								a.setHostState(h.ID, client.ConnOffline, "network unreachable")
							})
						} else {
							hostActionBtn(cp.RestoreOnline, true, func() {
								a.reconnectHost(h.ID)
							})
						}
					} else {
						hostActionBtn(cp.Reconnect, h.ConnState != client.ConnConnected, func() {
							a.reconnectHost(h.ID)
						})
						if h.Kind == client.HostRemote {
							hostActionBtn(cp.RemoveHost, false, func() {
								a.removeRemoteHost(h.ID)
							})
						}
					}
				})
			})

			if hasCertMismatch {
				a.certMismatchPanel(h, i < len(hosts)-1)
			}
		}
	})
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

		myui.Column().Style(s.Gap(18)).Children(func() {
			myui.Column().Style(s.Gap(8)).Children(func() {
				myui.Text(cp.LocalEngineSection).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(colTextSecondary), s.Padding(0, 2))

				myui.Column().Style(
					s.Width(s.Fill), s.Radius(12), s.Overflow(s.Clip),
					s.Background(colSurfaceSubtle),
					s.BorderWidth(1), s.BorderColor(colHairline),
				).Children(func() {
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
						s.MinHeight(48), s.Padding(10, 16), s.Gap(12),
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
								hostActionBtn(cp.StopEngine, false, func() {
									if !busy {
										a.stopLocalEngineNow()
									}
								})
							} else if !hasLocal && a.startLocalEngine != nil {
								lbl := cp.StartEngine
								if busy {
									lbl = cp.Connecting
								}
								hostActionBtn(lbl, false, func() {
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
						s.MinHeight(48), s.Padding(10, 16),
						s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
					).Children(func() {
						myui.Text(cp.LocalEngineAutoStart).Style(s.FontSize(13.5), s.FontWeight(s.Medium))
						myui.Switch(a.localAutoStart, "").Label(cp.LocalEngineAutoStart)
					})

					// Row 3: Stop on quit switch
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12),
						s.MinHeight(48), s.Padding(10, 16),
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

func hostActionBtn(label string, primary bool, onClick func()) {
	sizedActionBtn(label, 28, primary, onClick)
}

func dangerActionBtn(label string, onClick func()) {
	b := myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
		s.Height(28), s.Padding(0, 10), s.Radius(7), s.NoShrink(true),
		s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
		s.Hover(s.Background(colDangerWash)), s.Pressed(s.Opacity(0.8)), s.Cursor(s.CursorPointer),
	).Focusable().Role(myui.RoleButton).Label(label).OnClick(onClick)
	b.Children(func() {
		myui.Text(label).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Danger), s.NoWrap(true))
	})
}

func modalInlineBtn(label string, primary bool, onClick func()) {
	sizedActionBtn(label, 32, primary, onClick)
}

func sizedActionBtn(label string, height float32, primary bool, onClick func()) {
	bg := colSurfaceRaised
	fg := s.Palette.Text
	border := colHairlineFirm
	hover := colRowHover
	pressed := s.Pressed(s.Background(colBarPressed))
	if primary {
		bg = colPrimaryBg
		fg = colPrimaryInk
		border = colPrimaryBg
		hover = colPrimaryHover
		pressed = s.Pressed(s.Opacity(0.8))
	}
	b := myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
		s.Height(height), s.Padding(0, 11), s.Radius(8), s.NoShrink(true),
		s.Background(bg), s.BorderWidth(1), s.BorderColor(border),
		s.Hover(s.Background(hover)), pressed, s.Cursor(s.CursorPointer),
	).Focusable().Role(myui.RoleButton).Label(label).OnClick(onClick)
	b.Children(func() {
		myui.Text(label).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(fg), s.NoWrap(true))
	})
}

// hostDialogs registers native centered modal dialogs for adding remote hosts and renaming hosts
// so major edits never mutate or expand inline inside the Settings page.
func (a *App) hostDialogs() {
	// 1. Add Remote Host modal dialog
	myui.DialogBase(a.remoteAddFormOpen, func(backdrop, panel myui.Element) {
		backdrop.Style(s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.24), s.RGBA(0, 0, 0, 0.52))), s.Padding(20))
		panel.Style(
			s.Width(420), s.MaxWidth(420), s.Radius(14), s.Padding(20), s.Gap(16),
			s.Background(colSurfaceRaised),
			s.BorderWidth(1), s.BorderColor(colHairlineFirm),
			s.Shadow(colMenuShadow),
		)
		myui.Dynamic(func() {
			cp := a.str()
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				myui.Text(cp.AddRemoteHost).Style(s.FontSize(15.5), s.FontWeight(s.Semibold))
				iconBtn(icClose, cp.CloseHint, func() {
					a.pairingErr.Set("")
					a.remoteAddFormOpen.Set(false)
				})
			})
			a.remotePairingFields(true)
		})
	})

	// 2. Rename Host modal dialog
	myui.DialogFor(a.renamingHostID, func(hostID string, panel myui.Element) {
		panel.Style(
			s.Width(380), s.MaxWidth(380), s.Radius(14), s.Padding(20), s.Gap(14),
			s.Background(colSurfaceRaised),
			s.BorderWidth(1), s.BorderColor(colHairlineFirm),
			s.Shadow(colMenuShadow),
		)
		myui.Dynamic(func() {
			cp := a.str()
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				myui.Text(cp.RenameHost).Style(s.FontSize(15.5), s.FontWeight(s.Semibold))
				iconBtn(icClose, cp.CloseHint, a.cancelRenameHost)
			})
			myui.Column().Style(s.Gap(6)).Children(func() {
				myui.Text(cp.FieldName).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
				in := myui.TextInput(a.renameHostDraft).
					OnSubmit(func() { a.commitRenameHost(hostID) })
				in.Label("Rename host input "+hostID).Style(
					s.Width(s.Fill), s.Height(34), s.Padding(0, 10), s.Radius(8),
					s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
					s.FontSize(13),
				)
			})
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.End), s.Gap(8)).Children(func() {
				hostActionBtn(cp.Cancel, false, a.cancelRenameHost)
				hostActionBtn(cp.Save, true, func() { a.commitRenameHost(hostID) })
			})
		})
	})

	// 3. Agent Configuration modal dialog (executable path, install fallback, per-model switches, custom models)
	myui.DialogFor(a.configProviderID, func(rawProv string, panel myui.Element) {
		panel.Style(
			s.Width(440), s.MaxWidth(440), s.Radius(14), s.Padding(20), s.Gap(16),
			s.Background(colSurfaceRaised),
			s.BorderWidth(1), s.BorderColor(colHairlineFirm),
			s.Shadow(colMenuShadow),
		)
		myui.Dynamic(func() {
			cp := a.str()
			prov := client.Provider(rawProv)
			spec := providerSpecFor(prov)
			h := a.settingsTargetHost()
			isLocalHost := h.Kind != client.HostRemote
			prefs := a.agentPrefs.Get()
			installed, cap := a.providerStatusForHost(h, prov)
			saving := a.configBinSaving.Get()
			installing := a.installingProvider.Get() == rawProv
			modelInfos := a.allModelInfosForProvider(spec, cap, prefs)

			isCustom := make(map[string]bool)
			for _, cm := range prefs.CustomModels[rawProv] {
				isCustom[cm] = true
			}

			// Header: brand icon + name + status badge + close
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10), s.Grow(1), s.MinWidth(0)).Children(func() {
					myui.Row().Style(
						s.Width(30), s.Height(30), s.Radius(8), s.Align(s.Center), s.Justify(s.Center),
						s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline), s.NoShrink(true),
					).Children(func() {
						agentMark(prov, 16)
					})
					myui.Text(spec.name).Style(s.FontSize(15.5), s.FontWeight(s.Semibold), s.MaxLines(1))
					statusLbl := cp.ProviderNotInstalled
					dotCol := colTextTertiary
					if installed {
						dotCol = s.Palette.Success
						if cap.Version != "" {
							statusLbl = cap.Version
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

			// Section 1: Runtime (Executable path + optional install command; loopback-only mutations gated to local host)
			if isLocalHost || !installed {
				myui.Column().Style(s.Gap(10)).Children(func() {
					if isLocalHost {
						myui.Text(cp.ExecutablePath).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
						myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
							in := myui.TextInput(a.configBinPath).
								Placeholder(spec.defaultBin).
								OnSubmit(func() { a.saveProviderBinaryPath(prov) })
							in.Label(cp.ExecutablePath+" "+spec.name).Style(
								s.Grow(1), s.MinWidth(0), s.Height(32), s.Padding(0, 10), s.Radius(8),
								s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
								s.Font("monospace"), s.FontSize(12),
							)
							saveLbl := cp.Save
							if saving {
								saveLbl = "…"
							}
							modalInlineBtn(saveLbl, false, func() { a.saveProviderBinaryPath(prov) })
						})
					}

					if !installed {
						myui.Row().Style(
							s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8),
							s.Padding(8, 10), s.Radius(8),
							s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
						).Children(func() {
							myui.Text(spec.installCmd).Selectable().Style(
								s.Font("monospace"), s.FontSize(11.5), s.TextColor(colTextSecondary),
								s.Grow(1), s.MinWidth(0), s.MaxLines(2),
							)
							copyIconBtn(
								func() string { return cp.CopyCommand },
								func() string { return cp.Copied },
								func() string { return spec.installCmd },
							)
							if isLocalHost {
								instLbl := cp.Install
								if installing {
									instLbl = cp.Installing
								}
								hostActionBtn(instLbl, true, func() { a.installProviderNow(prov) })
							}
						})
					}
				})
			}

			// Section 2: Models (scrollable hairline-divided list with display name + ID + individual switches + custom model input)
			myui.Column().Style(
				s.Gap(10), s.Padding(14, 0, 0, 0),
				s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
			).Children(func() {
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
					myui.Text(cp.ModelsSection).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(colTextSecondary))
					myui.Text(fmt.Sprintf("%d", len(modelInfos))).Style(s.FontSize(12), s.TextColor(colTextTertiary))
				})

				myui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(260)).Children(func() {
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
							textCol := s.Palette.Text
							if !prefs.IsModelEnabled(prov, mdl) {
								textCol = colTextTertiary
							}
							myui.Row().Style(
								s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
								s.MinHeight(40), s.Padding(6, 12, 6, 2), s.Gap(8),
								s.BorderWidth(0, 0, bw, 0), s.BorderColor(colHairline),
							).Children(func() {
								myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
									myui.Text(display).Style(
										s.FontSize(12.5), s.FontWeight(s.Medium),
										s.TextColor(textCol), s.MaxLines(1),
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

				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
					in := myui.TextInput(a.configNewModel).
						Placeholder(cp.AddModelHint).
						OnSubmit(func() { a.addCustomModel(prov, a.configNewModel.Peek()) })
					in.Label(cp.AddModel+" "+spec.name).Style(
						s.Grow(1), s.MinWidth(0), s.Height(32), s.Padding(0, 10), s.Radius(8),
						s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
						s.Font("monospace"), s.FontSize(12),
					)
					modalInlineBtn("+ "+cp.AddModel, false, func() {
						a.addCustomModel(prov, a.configNewModel.Peek())
					})
				})
			})
		})
	})

	// 4. Create Pairing Code modal dialog (device label -> generated shoal-pair code + Copy)
	myui.DialogFor(a.pairingDialogHostID, func(hostID string, panel myui.Element) {
		panel.Style(
			s.Width(420), s.MaxWidth(420), s.Radius(14), s.Padding(20), s.Gap(14),
			s.Background(colSurfaceRaised),
			s.BorderWidth(1), s.BorderColor(colHairlineFirm),
			s.Shadow(colMenuShadow),
		)
		myui.Dynamic(func() {
			cp := a.str()
			code := a.sharingCode.Get()
			busy := a.sharingBusy.Get()
			errMsg := a.sharingErr.Get()

			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				myui.Text(cp.CreatePairingCode).Style(s.FontSize(15.5), s.FontWeight(s.Semibold))
				iconBtn(icClose, cp.CloseHint, a.closePairingDialog)
			})

			if code == "" {
				myui.Column().Style(s.Gap(6)).Children(func() {
					myui.Text(cp.DeviceName).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
					in := myui.TextInput(a.sharingDeviceLabel).
						OnSubmit(func() {
							if !busy {
								a.generatePairingCode(hostID, a.sharingDeviceLabel.Peek())
							}
						})
					in.Label(cp.DeviceName).Style(
						s.Width(s.Fill), s.Height(32), s.Padding(0, 10), s.Radius(8),
						s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
						s.FontSize(12.5),
					)
				})
				if errMsg != "" {
					myui.Text(errMsg).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
				}
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.End), s.Gap(8)).Children(func() {
					hostActionBtn(cp.Cancel, false, a.closePairingDialog)
					genLbl := cp.GeneratePairingCode
					if busy {
						genLbl = "…"
					}
					hostActionBtn(genLbl, true, func() {
						if !busy {
							a.generatePairingCode(hostID, a.sharingDeviceLabel.Peek())
						}
					})
				})
				return
			}

			// Generated pairing code display with clean single-line layout & Copy action
			myui.Column().Style(
				s.Width(s.Fill), s.Padding(10, 12), s.Radius(8),
				s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
			).Children(func() {
				myui.Text(code).Selectable().Style(
					s.Font("monospace"), s.FontSize(11.5), s.TextColor(s.Palette.Text), s.MaxLines(1),
				)
			})
			if errMsg != "" {
				myui.Text(errMsg).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
			}
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.End), s.Gap(8)).Children(func() {
				hostActionBtn(cp.Done, false, a.closePairingDialog)
				copiedCode, copyCode := newCopyFeedback()
				copyBtn := myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center), s.Gap(5),
					s.Height(28), s.Padding(0, 11), s.Radius(8), s.NoShrink(true),
					s.Background(colPrimaryBg), s.BorderWidth(1), s.BorderColor(colPrimaryBg),
					s.Hover(s.Background(colPrimaryHover)), s.Pressed(s.Opacity(0.8)), s.Cursor(s.CursorPointer),
				).Focusable().Role(myui.RoleButton).Label(cp.Copy).OnClick(func() { copyCode(code) })
				copyBtn.Children(func() {
					myui.DynamicOn(copiedCode.Get, func(isCopied bool) {
						if isCopied {
							glyph(icCheck, 13, colPrimaryInk)
							myui.Text(cp.Copied).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colPrimaryInk), s.NoWrap(true))
						} else {
							myui.Text(cp.Copy).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colPrimaryInk), s.NoWrap(true))
						}
					})
				})
			})
		})
	})

	// 5. Remove Project confirmation dialog (Settings -> Projects)
	a.projectRemoveDialog()
}

// settingsSharingSection renders T3-inspired sharing & authorized devices cards directly
// on Settings -> Hosts: a clean Remote Access card plus an Authorized Devices card listing
// this device and paired clients, with a centered modal for generating named pairing codes.
func (a *App) settingsSharingSection(hostID string) {
	myui.Dynamic(func() {
		cp := a.str()
		st := a.sharingState.Get()
		creds := a.sharingCreds.Get()
		busy := a.sharingBusy.Get()
		errMsg := a.sharingErr.Get()

		var activeCreds []client.PairedCredential
		for _, cr := range creds {
			if cr.RevokedAt == nil {
				activeCreds = append(activeCreds, cr)
			}
		}

		myui.Watch(a.sharingEnabled.Get, func(on, _ bool) {
			if on != a.sharingState.Peek().Enabled && !a.sharingBusy.Peek() {
				a.toggleRemoteAccess(hostID, on)
			}
		})

		myui.Column().Style(s.Gap(14)).Children(func() {
			// Card 1: Remote Access toggle
			myui.Column().Style(s.Gap(8)).Children(func() {
				myui.Text(cp.ShareHost).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(colTextSecondary), s.Padding(0, 2))
				myui.Column().Style(
					s.Width(s.Fill), s.Radius(12), s.Overflow(s.Clip),
					s.Background(colSurfaceSubtle),
					s.BorderWidth(1), s.BorderColor(colHairline),
				).Children(func() {
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12),
						s.MinHeight(48), s.Padding(10, 16),
					).Children(func() {
						myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							myui.Text(cp.RemoteAccess).Style(s.FontSize(13.5), s.FontWeight(s.Medium))
							if st.Enabled && st.RemoteURL != "" {
								myui.Text(st.RemoteURL).Selectable().Style(
									s.Font("monospace"), s.FontSize(11.5), s.TextColor(colTextTertiary), s.MaxLines(1),
								)
							}
						})
						myui.Switch(a.sharingEnabled, "").Label(cp.RemoteAccess)
					})
					if errMsg != "" && a.pairingDialogHostID.Peek() == "" {
						myui.Row().Style(s.Padding(0, 16, 10, 16)).Children(func() {
							myui.Text(errMsg).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
						})
					}
				})
			})

			// Card 2: Authorized Devices (T3 Code inspired)
			totalDevices := 1 + len(activeCreds)
			myui.Column().Style(
				s.Width(s.Fill), s.Radius(12), s.Overflow(s.Clip),
				s.Background(colSurfaceSubtle),
				s.BorderWidth(1), s.BorderColor(colHairline),
			).Children(func() {
				// Header bar: Authorized devices + count | Revoke others + Create pairing code
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10),
					s.MinHeight(48), s.Padding(10, 16),
					s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
				).Children(func() {
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Grow(1), s.MinWidth(0)).Children(func() {
						myui.Text(cp.AuthorizedDevices).Style(s.FontSize(13.5), s.FontWeight(s.Semibold), s.NoWrap(true))
						myui.Text(fmt.Sprintf(cp.DeviceCountFmt, totalDevices)).Style(s.FontSize(12), s.TextColor(colTextTertiary), s.NoWrap(true))
					})
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
						if len(activeCreds) > 0 {
							dangerActionBtn(cp.RevokeOtherDevices, func() {
								if !busy {
									a.revokeAllOtherCredentials(hostID)
								}
							})
						}
						hostActionBtn("+ "+cp.CreatePairingCode, true, func() {
							if !busy {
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
					s.MinHeight(54), s.Padding(10, 16),
					s.BorderWidth(0, 0, selfDivider, 0), s.BorderColor(colHairline),
				).Children(func() {
					myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
						myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7)).Children(func() {
							statusDot(s.Palette.Success, 6.5)
							myui.Text("Shoal Desktop").Style(s.FontSize(13), s.FontWeight(s.Semibold), s.MaxLines(1))
							myui.Row().Style(
								s.Padding(2, 6), s.Radius(5),
								s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairline),
								s.NoShrink(true),
							).Children(func() {
								myui.Text(cp.ThisDevice).Style(s.FontSize(10.5), s.TextColor(colTextSecondary), s.NoWrap(true))
							})
						})
						myui.Text(cp.LocalDeviceMeta).Style(s.FontSize(11.5), s.TextColor(colTextTertiary), s.Padding(0, 0, 0, 14))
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
					sub := ""
					if !cr.CreatedAt.IsZero() {
						sub = cr.CreatedAt.Local().Format("2006-01-02 15:04")
					}
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12),
						s.MinHeight(54), s.Padding(10, 16),
						s.BorderWidth(0, 0, bw, 0), s.BorderColor(colHairline),
					).Children(func() {
						myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
							myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7)).Children(func() {
								statusDot(colTextTertiary, 6.5)
								myui.Text(lbl).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.MaxLines(1))
							})
							if sub != "" {
								myui.Text(sub).Style(s.FontSize(11.5), s.TextColor(colTextTertiary), s.Padding(0, 0, 0, 14))
							}
						})
						dangerActionBtn(cp.RevokeAccess, func() {
							if !busy {
								a.revokePairedCredential(hostID, cr.ID)
							}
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
		myui.Column().Style(
			s.Width(s.Fill), s.Radius(12), s.Overflow(s.Clip),
			s.Background(colSurfaceSubtle),
			s.BorderWidth(1), s.BorderColor(colHairline),
		).Children(func() {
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

func (a *App) remotePairingFields(showCancel bool) {
	cp := a.str()
	mode := a.pairingMode.Get()
	showPin := a.showManualPin.Get() || strings.TrimSpace(a.remoteFingerprint.Peek()) != ""

	field := func(label string, sig *myui.Signal[string], placeholder, accessLabel string, mono, password, submit bool) {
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
			st := s.Of(
				s.Width(s.Fill), s.Height(34), s.Padding(0, 10), s.Radius(8),
				s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
				s.FontSize(12.5),
			)
			if mono {
				st = s.Of(st, s.Font("monospace"), s.FontSize(12))
			}
			in.Label(accessLabel).Style(st)
		})
	}

	myui.Column().Style(s.Gap(12)).Children(func() {
		// Compact segmented switch: Pairing Code (1-field default) | Manual (3 clean fields)
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Padding(3), s.Radius(9), s.Gap(3),
			s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
		).Children(func() {
			seg := func(idx int, title string) {
				active := mode == idx
				bg := s.Transparent
				fg := colTextSecondary
				if active {
					bg = colSurfaceRaised
					fg = s.Palette.Text
				}
				b := myui.Row().Style(
					s.Grow(1), s.Height(26), s.Radius(6), s.Align(s.Center), s.Justify(s.Center),
					s.Background(bg), s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer),
				).Focusable().Role(myui.RoleButton).Label(title).OnClick(func() {
					a.pairingErr.Set("")
					a.pairingMode.Set(idx)
				})
				b.Children(func() {
					myui.Text(title).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(fg))
				})
			}
			seg(0, cp.PairingCodeTab)
			seg(1, cp.ManualTab)
		})

		if mode == 0 {
			field(cp.PairingCodeTab, a.pairingCodeDraft, "shoal-pair:...", "Pairing code", true, false, true)
		} else {
			field(cp.FieldName, a.remoteName, cp.HostNameHint, "Remote host name", false, false, false)
			field(cp.FieldAddress, a.remoteURL, cp.HostURLHint, "Remote WSS URL", true, false, false)
			field(cp.FieldToken, a.remoteToken, cp.HostTokenHint, "Remote token", true, true, !showPin)
			if showPin {
				field(cp.FieldFingerprint, a.remoteFingerprint, cp.HostFingerprintHint, "Remote certificate fingerprint", true, false, true)
			}
		}

		myui.Show(func() bool { return a.pairingErr.Get() != "" }, func() {
			myui.Text(a.pairingErr).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
		})

		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.End), s.Gap(8), s.Padding(4, 0, 0, 0)).Children(func() {
			if showCancel {
				hostActionBtn(cp.Cancel, false, func() {
					a.pairingErr.Set("")
					a.remoteAddFormOpen.Set(false)
				})
			}
			myui.Dynamic(func() {
				btnLabel := cp.ConnectHost
				if a.pairingBusy.Get() {
					btnLabel = cp.Connecting
				}
				hostActionBtn(btnLabel, true, a.addRemoteHost)
			})
		})
	})
}

func (a *App) certMismatchPanel(h client.Host, divider bool) {
	cp := a.str()
	draftSig := a.certPinDraftFor(h.ID)
	errSig := a.certPinErrFor(h.ID)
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
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
			pinIn := myui.TextInput(draftSig).
				Placeholder(cp.ConfirmCertPinHint).
				OnSubmit(func() { a.confirmHostCertPin(h.ID) })
			pinIn.Label("Confirm certificate fingerprint "+h.ID).Style(
				s.Grow(1), s.MinWidth(180), s.Height(32), s.Padding(0, 10), s.Radius(8),
				s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
				s.Font("monospace"), s.FontSize(11.5),
			)
			quietActionPill(cp.ConfirmCertPin, true, func() {
				a.confirmHostCertPin(h.ID)
			})
		})
		myui.Show(func() bool { return errSig.Get() != "" }, func() {
			myui.Text(errSig).Style(s.FontSize(11.5), s.TextColor(s.Palette.Danger))
		})
	})
}

type providerSpec struct {
	provider      client.Provider
	name          string
	defaultBin    string
	installCmd    string
	defaultModels []string
}

var supportedProvidersCatalog = []providerSpec{
	{
		provider:   client.ProviderCodex,
		name:       "Codex",
		defaultBin: "codex",
		installCmd: "npm install -g @openai/codex@0.177.0",
	},
	{
		provider:   client.ProviderPi,
		name:       "Pi",
		defaultBin: "pi",
		installCmd: "npm install -g @earendil-works/pi-coding-agent@1.9.1",
	},
	{
		provider:      client.ProviderClaude,
		name:          "Claude Code",
		defaultBin:    "claude-agent-acp",
		installCmd:    "npm install -g @anthropic-ai/claude-code@2.1.337 @agentclientprotocol/claude-agent-acp@0.116.0",
		defaultModels: []string{"claude-sonnet-4.6", "claude-opus-4.6"},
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
	myui.Dynamic(func() {
		hosts := a.hosts.Get()
		curHost := a.settingsTargetHost()
		if curHost.ID == "" && len(hosts) == 0 {
			return
		}
		name := curHost.Name
		if name == "" {
			name = "Local"
		}
		hostIcon := icLaptop
		if curHost.Kind == client.HostRemote {
			hostIcon = icServer
		}

		if len(hosts) <= 1 {
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
				s.Height(28), s.Padding(0, 10), s.Radius(8),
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
			s.Height(28), s.Padding(0, 10), s.Radius(8),
			s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
			s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer), s.NoShrink(true),
		).Focusable().Role(myui.RoleButton).Label(name).
			OnClick(func() { a.hostFilterOpen.Set(!a.hostFilterOpen.Peek()) })
		pill.Children(func() {
			glyph(hostIcon, 12.5, colTextSecondary)
			myui.Text(name).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.NoWrap(true))
			glyph(icChevDown, 12, colTextTertiary)
		})

		myui.Popover(pill, a.hostFilterOpen, func(panel myui.Element) {
			panel.Style(
				s.MinWidth(210), s.Padding(5), s.Radius(11), s.Gap(2),
				s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
				s.Shadow(colMenuShadow),
			)
			cp := a.strPeek()
			selectedID := a.settingsTargetHostPeek().ID
			for _, h := range a.hosts.Peek() {
				h := h
				sub := connLabel(cp, h.ConnState)
				if h.OS != "" {
					sub = h.OS + " · " + sub
				}
				popOptionRow(h.Name, sub, h.ID == selectedID, func() {
					a.settingsHost.Set(h.ID)
					a.hostFilterOpen.Set(false)
				})
			}
		})
	})
}

// settingsProvidersSection renders Zeron-styled Agent cards backed by T3-style runtime controls:
// installed Agents appear as individual cards with configure modal + enable switch, while
// uninstalled Agents appear below under "More Agents" with one-click Install.
func (a *App) settingsProvidersSection() {
	cp := a.str()
	curHost := a.settingsTargetHost()
	isLocalHost := curHost.Kind != client.HostRemote
	prefs := a.agentPrefs.Get()
	installing := a.installingProvider.Get()

	type resolvedProvider struct {
		spec      providerSpec
		cap       client.ProviderCapability
		installed bool
	}
	var installedList []resolvedProvider
	var uninstalledList []resolvedProvider
	for _, spec := range supportedProvidersCatalog {
		ok, cap := a.providerStatusForHost(curHost, spec.provider)
		rp := resolvedProvider{spec: spec, cap: cap, installed: ok}
		if ok {
			installedList = append(installedList, rp)
		} else {
			uninstalledList = append(uninstalledList, rp)
		}
	}

	myui.Column().Style(s.Gap(18)).Children(func() {
		// Page header: Agent (20px Semibold) + host pill + refresh icon button
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12)).Children(func() {
			myui.Text(cp.Agents).Style(s.FontSize(20), s.FontWeight(s.Semibold))
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
				a.settingsHostSwitcherPill()
				if curHost.ID != "" {
					myui.DynamicOn(a.refreshingProviders.Get, func(busy bool) {
						if busy {
							myui.Row().Style(s.Width(28), s.Height(28), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
								glyph(icRefresh, 14, colTextTertiary)
							})
						} else {
							iconBtn(icRefresh, cp.RecheckRuntime, func() {
								a.refreshProvidersNow(curHost.ID)
							}).Tooltip(cp.RecheckRuntime)
						}
					})
				}
			})
		})

		// Installed Agents — one sleek Zeron-style rounded card per installed Agent
		if len(installedList) > 0 {
			myui.Column().Style(s.Gap(12)).Children(func() {
				for _, rp := range installedList {
					rp := rp
					enabled := prefs.IsProviderEnabled(rp.spec.provider)
					sig := a.providerEnableSig(rp.spec.provider)
					myui.Watch(sig.Get, func(on, _ bool) {
						if on != a.agentPrefs.Peek().IsProviderEnabled(rp.spec.provider) {
							a.setProviderEnabled(rp.spec.provider, on)
						}
					})

					sub := cp.AgentReady
					if !enabled {
						sub = cp.AgentDisabled
					} else if rp.cap.Version != "" {
						sub = rp.cap.Version
					}

					iconOpacity := float32(1)
					nameCol := s.Palette.Text
					if !enabled {
						iconOpacity = 0.45
						nameCol = colTextTertiary
					}

					myui.Column().Style(
						s.Width(s.Fill), s.Radius(12), s.Overflow(s.Clip),
						s.Background(colSurfaceSubtle),
						s.BorderWidth(1), s.BorderColor(colHairline),
					).Children(func() {
						myui.Row().Style(
							s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
							s.MinHeight(58), s.Padding(12, 16), s.Gap(12),
						).Children(func() {
							myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(12), s.Grow(1), s.MinWidth(0)).Children(func() {
								myui.Row().Style(
									s.Width(34), s.Height(34), s.Radius(9), s.Align(s.Center), s.Justify(s.Center),
									s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairline),
									s.Opacity(iconOpacity), s.NoShrink(true),
								).Children(func() {
									agentMark(rp.spec.provider, 17)
								})
								myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
									myui.Text(rp.spec.name).Style(s.FontSize(13.5), s.FontWeight(s.Semibold), s.TextColor(nameCol), s.MaxLines(1))
									myui.Text(sub).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.MaxLines(1))
								})
							})

							myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
								iconBtn(icPalette, cp.Configure+" "+rp.spec.name, func() {
									a.openProviderConfig(rp.spec.provider)
								}).Tooltip(cp.Configure)
								myui.Switch(sig, "").Label(rp.spec.name)
							})
						})
					})
				}
			})
		}

		// More Agents — clean Zeron-style single grouped card for uninstalled Agents
		if len(uninstalledList) > 0 {
			myui.Column().Style(s.Gap(8)).Children(func() {
				myui.Text(cp.MoreAgents).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(colTextSecondary), s.Padding(0, 2))
				myui.Column().Style(
					s.Width(s.Fill), s.Radius(12), s.Overflow(s.Clip),
					s.Background(colSurfaceSubtle),
					s.BorderWidth(1), s.BorderColor(colHairline),
				).Children(func() {
					for i, rp := range uninstalledList {
						rp := rp
						bw := float32(0)
						if i < len(uninstalledList)-1 {
							bw = 1
						}
						isInst := installing == string(rp.spec.provider)
						btnLbl := cp.Install
						if isInst {
							btnLbl = cp.Installing
						}
						myui.Row().Style(
							s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
							s.MinHeight(56), s.Padding(12, 16), s.Gap(12),
							s.BorderWidth(0, 0, bw, 0), s.BorderColor(colHairline),
						).Children(func() {
							myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(12), s.Grow(1), s.MinWidth(0)).Children(func() {
								myui.Row().Style(
									s.Width(34), s.Height(34), s.Radius(9), s.Align(s.Center), s.Justify(s.Center),
									s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairline), s.NoShrink(true),
								).Children(func() {
									agentMark(rp.spec.provider, 17)
								})
								myui.Text(rp.spec.name).Style(s.FontSize(13.5), s.FontWeight(s.Semibold), s.MaxLines(1))
							})

							myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
								iconBtn(icPalette, cp.Configure+" "+rp.spec.name, func() {
									a.openProviderConfig(rp.spec.provider)
								}).Tooltip(cp.Configure)
								if isLocalHost {
									hostActionBtn(btnLbl, false, func() {
										if installing == "" {
											a.installProviderNow(rp.spec.provider)
										}
									})
								}
							})
						})
					}
				})
			})
		}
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
	cp := a.str()
	mod := primaryModKeycap()
	enterSends := a.enterToSend.Get()

	myui.Watch(a.enterToSend.Get, func(on, _ bool) {
		if on != a.lastSavedEnterToSend {
			a.saveEnterToSend(on)
		}
	})

	sendKeys := "↵"
	newLineKeys := mod + " ↵"
	if !enterSends {
		sendKeys = mod + " ↵"
		newLineKeys = "↵"
	}

	myui.Column().Style(s.Gap(18)).Children(func() {
		myui.Column().Style(s.Gap(4)).Children(func() {
			myui.Text(cp.Shortcuts).Style(s.FontSize(20), s.FontWeight(s.Semibold))
			myui.Text(cp.ShortcutsSub).Style(s.FontSize(13), s.TextColor(colTextSecondary))
		})
		myui.Column().Style(
			s.Width(s.Fill), s.Radius(12), s.Overflow(s.Clip),
			s.Background(colSurfaceSubtle),
			s.BorderWidth(1), s.BorderColor(colHairline),
		).Children(func() {
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12),
				s.Padding(13, 16),
			).Children(func() {
				myui.Text(cp.EnterToSend).Style(s.FontSize(13.5), s.FontWeight(s.Medium))
				myui.Switch(a.enterToSend, "").Label(cp.EnterToSend)
			})
		})
		myui.Column().Style(
			s.Width(s.Fill), s.Radius(12),
			s.Background(colSurfaceSubtle),
			s.BorderWidth(1), s.BorderColor(colHairline),
		).Children(func() {
			shortcutRow(cp.Send, sendKeys, true)
			shortcutRow(cp.NewLine, newLineKeys, true)
			shortcutRow(cp.Search, mod+" K", true)
			shortcutRow(cp.NewSession, mod+" N", true)
			shortcutRow(cp.AddProject, "⇧ "+mod+" N", true)
			shortcutRow(cp.SidebarToggle, mod+" B", true)
			shortcutRow(cp.InspectorToggle, mod+" I", true)
			shortcutRow(cp.Settings, mod+" ,", false)
		})
	})
}

func settingsGroupRow(title, subtitle string, divider bool, trailing func()) {
	bw := float32(0)
	if divider {
		bw = 1
	}
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
		s.Padding(14, 16), s.Gap(16), s.Wrap(true),
		s.BorderWidth(0, 0, bw, 0), s.BorderColor(colHairline),
	).Children(func() {
		myui.Column().Style(s.Grow(1), s.MinWidth(180), s.Gap(2)).Children(func() {
			myui.Text(title).Style(s.FontSize(13.5), s.FontWeight(s.Medium))
			if subtitle != "" {
				myui.Text(subtitle).Style(s.FontSize(12), s.TextColor(colTextSecondary))
			}
		})
		trailing()
	})
}

// segmentedPillTrack draws Zeron's inset segmented control rail (zeron-10-settings-appearance.png).
func segmentedPillTrack(children func()) {
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Padding(3), s.Gap(2), s.Radius(9),
		s.Background(colShellBg), s.BorderWidth(1), s.BorderColor(colHairline),
		s.NoShrink(true),
	).Children(children)
}

func segmentedPillChoice(label string, active bool, onClick func()) {
	bg := s.Transparent
	textCol := colTextSecondary
	w := s.Regular
	if active {
		bg = colSurfaceRaised
		textCol = s.Palette.Text
		w = s.Medium
	}
	el := myui.Row().Style(
		s.Padding(5, 11), s.Radius(6),
		s.Background(bg),
		s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer), s.NoShrink(true),
	).Focusable().Role(myui.RoleButton).Label(label).OnClick(onClick)
	el.Children(func() {
		myui.Text(label).Style(s.FontSize(12), s.FontWeight(w), s.TextColor(textCol), s.NoWrap(true))
	})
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
