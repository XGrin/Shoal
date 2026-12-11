package ui

import (
	"fmt"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

// desktopSettingsView mirrors Zeron's full-pane settings layout (settings-dark.png):
// quiet left section sidebar with "< Back" at bottom, and clean grouped hairline cards on the right.
func (a *App) desktopSettingsView() {
	myui.Row().Style(s.Direction(s.Horizontal), s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		// Left Settings navigation rail
		myui.Column().Style(
			s.Width(220), s.Height(s.Fill), s.NoShrink(true),
			s.Background(colSidebarBg),
			s.BorderWidth(0, 1, 0, 0), s.BorderColor(colHairline),
		).Children(func() {
			myui.Column().Style(s.Padding(18, 10, 12, 10), s.Gap(4), s.Grow(1)).Children(func() {
				myui.Text(func() string { return a.str().Settings }).Style(
					s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(colTextTertiary),
					s.Padding(0, 10, 8, 10),
				)
				settingsNavRow(icPalette, func() string { return a.str().Appearance }, func() bool { return a.settingsSection.Get() == 0 }, func() {
					a.settingsSection.Set(0)
				})
				settingsNavRow(icServer, func() string { return a.str().Devices }, func() bool { return a.settingsSection.Get() == 1 }, func() {
					a.settingsSection.Set(1)
				})
				settingsNavRow(icKeyboard, func() string { return a.str().Shortcuts }, func() bool { return a.settingsSection.Get() == 2 }, func() {
					a.settingsSection.Set(2)
				})
			})

			// Bottom "< Back" button (exact Zeron pattern)
			backRow := myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
				s.Margin(8, 10, 14, 10), s.Padding(7, 10), s.Radius(7),
				s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer),
			).Focusable().Role(myui.RoleButton).Label(func() string { return a.str().Back }).
				OnClick(func() { a.settingsOpen.Set(false) })
			backRow.Children(func() {
				glyph(icChevLeft, 14, colTextSecondary)
				myui.Text(func() string { return a.str().Back }).Style(s.FontSize(13), s.TextColor(colTextSecondary))
			})
		})

		// Right centered content pane
		myui.ScrollView().Style(s.Grow(1), s.Height(s.Fill), s.Background(colCanvasBg)).Children(func() {
			myui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Padding(36, 28)).Children(func() {
				myui.Column().Style(s.Width(s.Fill), s.MaxWidth(620), s.Gap(20)).Children(func() {
					myui.Dynamic(func() {
						switch a.settingsSection.Get() {
						case 1:
							a.settingsHostsSection()
						case 2:
							a.settingsShortcutsSection()
						default:
							a.settingsAppearanceSection()
						}
					})
				})
			})
		})
	})
}

// mobileSettingsContent renders the stacked grouped settings inside a mobile bottom Sheet.
// Hosts come first on mobile so remote WSS pairing is immediately visible without scrolling.
func (a *App) mobileSettingsContent() {
	myui.Dynamic(func() {
		myui.Column().Style(s.Width(s.Fill), s.Gap(20)).Children(func() {
			a.settingsHostsSection()
			a.settingsAppearanceSection()
		})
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
			s.Height(32), s.Padding(0, 10), s.Radius(7),
			s.Background(bg), s.Hover(s.Background(colRowHover)),
			s.Cursor(s.CursorPointer),
		)
	})).Focusable().Role(myui.RoleButton).Label(label).OnClick(onClick)
	r.Children(func() {
		glyph(ic, 14, colBarInk)
		myui.Text(label).Style(s.Dynamic(func() s.Attr {
			col := colTextSecondary
			if active() {
				col = s.Palette.Text
			}
			return s.Of(s.FontSize(13), s.TextColor(col))
		}))
	})
}

func (a *App) settingsAppearanceSection() {
	cp := a.str()
	myui.Column().Style(s.Gap(16)).Children(func() {
		myui.Column().Style(s.Gap(4)).Children(func() {
			myui.Text(cp.Appearance).Style(s.FontSize(18), s.FontWeight(s.Semibold))
			myui.Text(cp.AppearanceSub).Style(s.FontSize(13), s.TextColor(colTextSecondary))
		})

		myui.Column().Style(
			s.Width(s.Fill), s.Radius(12),
			s.Background(colSurfaceSubtle),
			s.BorderWidth(1), s.BorderColor(colHairline),
		).Children(func() {
			// Theme mode row
			settingsGroupRow(cp.Appearance, cp.ThemeSystem+" / "+cp.ThemeLight+" / "+cp.ThemeDark, true, func() {
				cur := a.themeMode.Get()
				myui.Row().Style(s.Direction(s.Horizontal), s.Gap(4)).Children(func() {
					pillChoice(cp.ThemeSystem, cur == ThemeSystem, func() { a.themeMode.Set(ThemeSystem) })
					pillChoice(cp.ThemeLight, cur == ThemeLight, func() { a.themeMode.Set(ThemeLight) })
					pillChoice(cp.ThemeDark, cur == ThemeDark, func() { a.themeMode.Set(ThemeDark) })
				})
			})
			// Language row
			settingsGroupRow(cp.Language, cp.LanguageSub, false, func() {
				cur := a.lang.Get()
				myui.Row().Style(s.Direction(s.Horizontal), s.Gap(4)).Children(func() {
					pillChoice("简体中文", cur == LangZH, func() { a.lang.Set(LangZH) })
					pillChoice("English", cur == LangEN, func() { a.lang.Set(LangEN) })
				})
			})
		})
	})
}

func (a *App) settingsHostsSection() {
	cp := a.str()
	hosts := a.hosts.Get()
	wsMap := a.workspacesByH.Get()
	canSim := a.supportsConnSimulation()

	myui.Column().Style(s.Gap(16)).Children(func() {
		myui.Column().Style(s.Gap(4)).Children(func() {
			myui.Text(cp.Devices).Style(s.FontSize(18), s.FontWeight(s.Semibold))
			myui.Text(cp.DevicesSub).Style(s.FontSize(13), s.TextColor(colTextSecondary))
		})

		myui.Column().Style(
			s.Width(s.Fill), s.Radius(12),
			s.Background(colSurfaceSubtle),
			s.BorderWidth(1), s.BorderColor(colHairline),
		).Children(func() {
			for i, h := range hosts {
				h := h
				sub := fmt.Sprintf("%s · %s · %s", h.OS, connLabel(cp, h.ConnState), h.Address)
				if h.SessionOnlyToken {
					sub += " · " + cp.SessionOnlyTokenNote
				}
				hasCertMismatch := !canSim && h.ConnState == client.ConnTLSFailed && h.ObservedCertFingerprint != ""
				settingsGroupRow(
					h.Name,
					sub,
					i < len(hosts)-1 && !hasCertMismatch,
					func() {
						if canSim {
							if h.ConnState == client.ConnConnected {
								quietActionPill(cp.SimulateOffline, false, func() {
									a.setHostState(h.ID, client.ConnOffline, "network unreachable")
								})
							} else {
								quietActionPill(cp.RestoreOnline, true, func() {
									a.reconnectHost(h.ID)
								})
							}
						} else {
							myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6)).Children(func() {
								quietActionPill(cp.Reconnect, h.ConnState != client.ConnConnected, func() {
									a.reconnectHost(h.ID)
								})
								if h.Kind == client.HostRemote {
									quietActionPill(cp.RemoveHost, false, func() {
										a.removeRemoteHost(h.ID)
									})
								}
							})
						}
					},
				)
				if hasCertMismatch {
					draftSig := a.certPinDraftFor(h.ID)
					errSig := a.certPinErrFor(h.ID)
					bw := float32(0)
					if i < len(hosts)-1 {
						bw = 1
					}
					myui.Column().Style(
						s.Width(s.Fill), s.Padding(10, 16, 14, 16), s.Gap(6),
						s.Background(colWarnWash),
						s.BorderWidth(0, 0, bw, 0), s.BorderColor(colHairline),
					).Children(func() {
						myui.Text(cp.CertMismatchHint).Style(s.FontSize(12), s.TextColor(colTextSecondary))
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
						if errMsg := errSig.Get(); errMsg != "" {
							myui.Text(errMsg).Style(s.FontSize(11.5), s.TextColor(s.Palette.Danger))
						}
					})
				}
			}
		})

		// Pair remote WSS Engine host (real EngineClient only)
		if _, canManageRemote := a.client.(client.RemoteHostManager); canManageRemote {
			myui.Column().Style(s.Gap(8)).Children(func() {
				myui.Text(cp.AddRemoteHost).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(colTextSecondary))
				myui.Column().Style(
					s.Width(s.Fill), s.Padding(12, 14), s.Radius(12), s.Gap(8),
					s.Background(colSurfaceSubtle),
					s.BorderWidth(1), s.BorderColor(colHairline),
				).Children(func() {
					nameIn := myui.TextInput(a.remoteName).Placeholder(cp.HostNameHint)
					nameIn.Label("Remote host name").Style(
						s.Width(s.Fill), s.Height(34), s.Padding(0, 10), s.Radius(8),
						s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
						s.FontSize(12.5),
					)
					urlIn := myui.TextInput(a.remoteURL).Placeholder(cp.HostURLHint)
					urlIn.Label("Remote WSS URL").Style(
						s.Width(s.Fill), s.Height(34), s.Padding(0, 10), s.Radius(8),
						s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
						s.Font("monospace"), s.FontSize(12),
					)
					tokIn := myui.TextInput(a.remoteToken).Placeholder(cp.HostTokenHint).Password(true)
					tokIn.Label("Remote bearer token").Style(
						s.Width(s.Fill), s.Height(34), s.Padding(0, 10), s.Radius(8),
						s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
						s.Font("monospace"), s.FontSize(12),
					)
					fpIn := myui.TextInput(a.remoteFingerprint).Placeholder(cp.HostFingerprintHint).OnSubmit(a.addRemoteHost)
					fpIn.Label("Remote certificate fingerprint").Style(
						s.Width(s.Fill), s.Height(34), s.Padding(0, 10), s.Radius(8),
						s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
						s.Font("monospace"), s.FontSize(12),
					)
					if errMsg := a.pairingErr.Get(); errMsg != "" {
						myui.Text(errMsg).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
					}
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10), s.Wrap(true)).Children(func() {
						myui.Text(cp.RemoteTrustNotice).Style(s.FontSize(11.5), s.TextColor(colTextTertiary), s.Grow(1), s.MinWidth(180))
						btnLabel := cp.ConnectHost
						if a.pairingBusy.Get() {
							btnLabel = cp.Connecting
						}
						quietActionPill(btnLabel, true, a.addRemoteHost)
					})
				})
			})
		}

		// Real Agent runtimes & workspace management on active host
		if curHost := a.currentHost(); curHost.ID != "" {
			if len(curHost.Providers) > 0 {
				myui.Column().Style(s.Gap(6)).Children(func() {
					myui.Text(cp.Agents).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(colTextSecondary))
					myui.Column().Style(
						s.Width(s.Fill), s.Radius(12),
						s.Background(colSurfaceSubtle),
						s.BorderWidth(1), s.BorderColor(colHairline),
					).Children(func() {
						for i, p := range curHost.Providers {
							sub := cp.Available
							if !p.Available {
								sub = cp.Unavailable
								if p.Detail != "" {
									sub += " · " + p.Detail
								}
							}
							settingsGroupRow(string(p.Provider), sub, i < len(curHost.Providers)-1, func() {
								statusCol := colTextTertiary
								if p.Available {
									statusCol = s.Palette.Success
								}
								statusDot(statusCol, 7)
							})
						}
					})
				})
			}

			myui.Column().Style(s.Gap(8)).Children(func() {
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
					myui.Text(cp.Workspaces).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(colTextSecondary))
					if a.pickDirectory != nil && curHost.ConnState == client.ConnConnected {
						quietActionPill(cp.AddWorkspace, false, func() {
							a.pickAndAddWorkspace(curHost.ID, false, false)
						})
					}
				})

				wss := wsMap[curHost.ID]
				if len(wss) > 0 {
					myui.Column().Style(
						s.Width(s.Fill), s.Radius(12),
						s.Background(colSurfaceSubtle),
						s.BorderWidth(1), s.BorderColor(colHairline),
					).Children(func() {
						for i, ws := range wss {
							ws := ws
							settingsGroupRow(ws.Name, ws.RootPath, i < len(wss)-1, func() {
								quietActionPill(cp.RemoveWorkspace, false, func() {
									a.removeWorkspace(curHost.ID, ws.ID)
								})
							})
						}
					})
				}

				if curHost.ConnState == client.ConnConnected {
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
						inp := myui.TextInput(a.wsPathDraft).
							Placeholder(cp.WorkspacePathHint).
							OnSubmit(func() {
								a.addWorkspacePath(curHost.ID, a.wsPathDraft.Peek(), false, false)
							})
						inp.Label("Workspace path").Style(
							s.Grow(1), s.MinWidth(0), s.Height(34), s.Padding(0, 10), s.Radius(8),
							s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
							s.FontSize(12.5),
						)
						quietActionPill(cp.AddWorkspace, true, func() {
							a.addWorkspacePath(curHost.ID, a.wsPathDraft.Peek(), false, false)
						})
					})
				}
			})
		}

		if canSim {
			myui.Text(cp.PrototypeNote).Style(s.FontSize(12), s.TextColor(colTextTertiary))
		} else {
			myui.Text(cp.EngineRunningNote).Style(s.FontSize(12), s.TextColor(colTextTertiary))
		}
	})
}

func (a *App) settingsShortcutsSection() {
	cp := a.str()
	myui.Column().Style(s.Gap(16)).Children(func() {
		myui.Column().Style(s.Gap(4)).Children(func() {
			myui.Text(cp.Shortcuts).Style(s.FontSize(18), s.FontWeight(s.Semibold))
			myui.Text(cp.ShortcutsSub).Style(s.FontSize(13), s.TextColor(colTextSecondary))
		})
		myui.Column().Style(
			s.Width(s.Fill), s.Radius(12),
			s.Background(colSurfaceSubtle),
			s.BorderWidth(1), s.BorderColor(colHairline),
		).Children(func() {
			shortcutRow(cp.SidebarToggle, "Cmd / Ctrl + B", true)
			shortcutRow(cp.InspectorToggle, "Cmd / Ctrl + I", true)
			shortcutRow(cp.NewSession, "Cmd / Ctrl + N", true)
			shortcutRow(cp.Settings, "Cmd / Ctrl + ,", true)
			shortcutRow(cp.Send, "Cmd / Ctrl + Enter", false)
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

func pillChoice(label string, active bool, onClick func()) {
	bg := s.Transparent
	edge := colHairline
	textCol := colTextSecondary
	if active {
		bg = colRowSelected
		edge = colHairlineFirm
		textCol = s.Palette.Text
	}
	el := myui.Row().Style(
		s.Padding(5, 11), s.Radius(7),
		s.Background(bg), s.BorderWidth(1), s.BorderColor(edge),
		s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer), s.NoShrink(true),
	).Focusable().Role(myui.RoleButton).Label(label).OnClick(onClick)
	el.Children(func() {
		myui.Text(label).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(textCol))
	})
}

func shortcutRow(title, keys string, divider bool) {
	settingsGroupRow(title, "", divider, func() {
		myui.Text(keys).Style(
			s.Font("monospace"), s.FontSize(12), s.TextColor(colTextSecondary),
			s.Padding(4, 9), s.Radius(6),
			s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
		)
	})
}
