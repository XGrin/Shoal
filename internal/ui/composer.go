package ui

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

type modelChoice struct {
	provider client.Provider
	model    string
	label    string
	descZH   string
	descEN   string
}

var modelChoices = []modelChoice{
	{provider: client.ProviderClaude, model: "claude-sonnet-4.6", label: "claude-sonnet-4.6", descZH: "均衡速度与代码推理", descEN: "Balanced speed and coding"},
	{provider: client.ProviderClaude, model: "claude-opus-4.6", label: "claude-opus-4.6", descZH: "深度复杂架构与重构", descEN: "Deep reasoning and architecture"},
	{provider: client.ProviderCodex, model: "gpt-5.4", label: "gpt-5.4", descZH: "旗舰编码与自主代理", descEN: "Flagship coding agent"},
	{provider: client.ProviderCodex, model: "gpt-5.4-mini", label: "gpt-5.4-mini", descZH: "高速轻量日常任务", descEN: "Fast lightweight iteration"},
}

func modelDescription(cp copySet, model string, lang Lang) string {
	low := strings.ToLower(model)
	for _, mc := range modelChoices {
		if strings.EqualFold(mc.model, model) {
			if lang == LangEN {
				return mc.descEN
			}
			return mc.descZH
		}
	}
	switch {
	case strings.Contains(low, "opus"):
		if lang == LangEN {
			return "Deep reasoning and complex tasks"
		}
		return "深度推理与复杂任务"
	case strings.Contains(low, "mini"), strings.Contains(low, "haiku"), strings.Contains(low, "flash"):
		if lang == LangEN {
			return "Fast everyday responses"
		}
		return "快速轻量响应"
	default:
		_ = cp
		if lang == LangEN {
			return "General-purpose coding model"
		}
		return "通用编码与分析模型"
	}
}

func effortIndex(v float64) int {
	idx := int(math.Round(v))
	if idx < 0 {
		return 0
	}
	if idx > 3 {
		return 3
	}
	return idx
}

func effortLabel(cp copySet, v float64) string {
	switch effortIndex(v) {
	case 0:
		return cp.EffortLow
	case 1:
		return cp.EffortMedium
	case 3:
		return cp.EffortMax
	default:
		return cp.EffortHigh
	}
}

// composerView renders Zeron-inspired approval prompt dock (when pending), the floating rounded
// composer card, and the quiet contextual metadata + selector strip directly underneath it.
func (a *App) composerView(mode layoutMode, centered bool) {
	padX := float32(28)
	padBottom := float32(14)
	padTop := float32(4)
	if mode == layoutMobile {
		padX = 14
		padBottom = 10
	}
	if centered {
		padTop = 0
		padBottom = 0
	}

	myui.Column().Style(
		s.Width(s.Fill), s.Align(s.Center), s.NoShrink(true),
		s.Padding(padTop, padX, padBottom, padX),
	).Children(func() {
		myui.Column().Style(s.Width(s.Fill), s.MaxWidth(680), s.Gap(8)).Children(func() {
			// Zeron-style structured approval dock (supervised-approval.png)
			myui.Show(func() bool { return a.pendingApproval() != nil }, func() {
				a.approvalDock()
			})

			// Floating Zeron composer card
			myui.Column().Style(
				s.Width(s.Fill), s.Radius(18), s.Padding(12, 12, 10, 16), s.Gap(8),
				s.Background(colComposerBg),
				s.BorderWidth(1), s.BorderColor(colComposerEdge),
				s.Shadow(colComposerLift),
			).Children(func() {
				area := myui.TextArea(a.draft).
					Lines(1, 6).
					Placeholder(func() string {
						if mode == layoutMobile {
							return a.str().ComposerHintShort
						}
						return a.str().ComposerHint
					}).
					OnSubmit(a.sendMessage)
				area.Label("Message composer").Style(
					s.Width(s.Fill), s.MinHeight(34),
					s.Background(s.Transparent), s.BorderWidth(0),
					s.Padding(2, 2), s.FontSize(14),
				)
				a.composerEl = area

				myui.Show(func() bool { return a.currentHost().ConnState != client.ConnConnected }, func() {
					myui.Text(func() string { return a.str().OfflineComposerTip }).Style(
						s.FontSize(11.5), s.TextColor(s.Palette.Warning), s.Padding(0, 2),
					)
				})

				// Clean bottom action row inside card: left [+] quick project/action, right [↑ Send / ■ Stop]
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8),
				).Children(func() {
					addBtn := myui.Row().Style(
						s.Width(28), s.Height(28), s.Radius(14), s.Align(s.Center), s.Justify(s.Center),
						s.Background(colSurfaceSubtle),
						s.Hover(s.Background(colBarHover)), s.Pressed(s.Background(colBarPressed)),
						s.Cursor(s.CursorPointer), s.NoShrink(true),
					).Focusable().Role(myui.RoleButton).
						Label(func() string { return a.str().AddProject }).
						OnClick(func() { a.openProjectPicker("", true, mode == layoutMobile) })
					addBtn.Children(func() { glyph(icPlus, 14, colBarInk) })

					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
						if mode == layoutMobile {
							a.modelTrigger()
						}
						a.sendCircleButton()
					})
				})
			})

			// Zeron-style quiet context & controls bar directly underneath the composer card:
			// [🔒 Permission]  [📁 Host › Project › Branch]  ..............  [✦ Model · High]
			if mode != layoutMobile {
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
					s.Padding(0, 4), s.Gap(10),
				).Children(func() {
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.MinWidth(0), s.Grow(1)).Children(func() {
						a.permissionTrigger()
						a.composerContextBreadcrumb()
						a.composerOfflineAction(mode)
					})
					a.modelTrigger()
				})
			}
		})
	})
}

func (a *App) composerContextBreadcrumb() {
	myui.Dynamic(func() {
		h := a.currentHost()
		ws := a.currentWorkspace()
		if h.Name == "" && ws.Name == "" {
			return
		}
		parts := make([]string, 0, 3)
		if h.Name != "" {
			parts = append(parts, h.Name)
		}
		if ws.Name != "" {
			parts = append(parts, ws.Name)
		}
		if ws.Branch != "" {
			parts = append(parts, ws.Branch)
		}
		crumb := myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5),
			s.Height(26), s.Padding(0, 7), s.Radius(7), s.MinWidth(0),
			s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer),
		).Focusable().Role(myui.RoleButton).Label(strings.Join(parts, " › ")).
			OnClick(func() { a.openProjectPicker(h.ID, true, false) })
		crumb.Children(func() {
			glyph(icFolder, 12.5, colTextTertiary)
			myui.Text(strings.Join(parts, "  ›  ")).Style(
				s.FontSize(12), s.TextColor(colTextTertiary), s.MaxLines(1), s.MinWidth(0),
			)
		})
	})
}

// composerOfflineAction shows a whisper-quiet inline reconnect control in the composer footer
// when the active session's host is disconnected (zero top alert banners).
func (a *App) composerOfflineAction(mode layoutMode) {
	myui.Dynamic(func() {
		h := a.currentHost()
		if h.ID == "" || h.ConnState == client.ConnConnected {
			return
		}
		cp := a.str()
		btnLabel := cp.Reconnect
		onClick := func() { a.reconnectHost(h.ID) }
		if h.ConnState == client.ConnTLSFailed && h.ObservedCertFingerprint != "" && !a.supportsConnSimulation() {
			btnLabel = cp.VerifyNewCert
			onClick = func() { a.openHostSettings(mode) }
		} else if h.ConnState == client.ConnAuthFailed && !a.supportsConnSimulation() {
			btnLabel = cp.RepairHost
			onClick = func() { a.repairHost(h.ID) }
		}
		busy := h.ConnState == client.ConnConnecting || h.ConnState == client.ConnReconnecting
		el := myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5),
			s.Height(24), s.Padding(0, 7), s.Radius(6), s.NoShrink(true),
			s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer),
		).Focusable().Role(myui.RoleButton).Label(btnLabel).Disabled(busy).OnClick(onClick)
		el.Children(func() {
			statusDot(connColor(h.ConnState), 5.5)
			myui.Text(connLabel(cp, h.ConnState)).Style(s.FontSize(11.5), s.TextColor(colTextSecondary), s.NoWrap(true))
			if !busy {
				myui.Text("· "+btnLabel).Style(s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.NoWrap(true))
			}
		})
	})
}

func (a *App) approvalDock() {
	myui.Dynamic(func() {
		row := a.pendingApproval()
		if row == nil || row.approval == nil {
			return
		}
		ap := row.approval
		cp := a.str()
		offline := a.currentHost().ConnState != client.ConnConnected

		myui.Column().Style(
			s.Width(s.Fill), s.Padding(12, 14), s.Radius(14), s.Gap(8),
			s.Background(colComposerBg),
			s.BorderWidth(1), s.BorderColor(colHairlineFirm),
			s.Shadow(colComposerLift),
		).Children(func() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.Wrap(true)).Children(func() {
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6)).Children(func() {
						statusDot(s.Palette.Warning, 6)
						myui.Text(cp.ApproveEyebrow).Style(
							s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(colTextTertiary),
						)
					})
					riskBadge(cp, ap.Risk)
				})
				myui.Text(fmt.Sprintf("%s @ %s", ap.WorkspaceName, ap.HostName)).Style(
					s.FontSize(11.5), s.TextColor(colTextTertiary),
				)
			})

			myui.Text(ap.Command).Selectable().Style(
				s.Font("monospace"), s.FontSize(12.5), s.FontWeight(s.Medium),
			)
			if ap.Reason != "" {
				myui.Text(ap.Reason).Style(s.FontSize(12), s.TextColor(colTextSecondary))
			}

			myui.Column().Style(s.Gap(5)).Children(func() {
				approvalChoiceRow(cp.ApproveYes, "1", offline, func() {
					a.resolveApproval(ap.ID, true)
				})
				approvalChoiceRow(cp.ApproveNo, "2", offline, func() {
					a.resolveApproval(ap.ID, false)
				})
			})
		})
	})
}

func riskBadge(cp copySet, risk client.ApprovalRisk) {
	label := cp.RiskMedium
	fg := colTextSecondary
	bg := colWarnWash
	if risk == client.RiskHigh {
		label = cp.RiskHigh
		fg = s.Palette.Danger
		bg = colDangerWash
	}
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4),
		s.Padding(2, 7), s.Radius(6), s.Background(bg), s.NoShrink(true),
	).Children(func() {
		if risk == client.RiskHigh {
			glyph(icAlert, 11.5, fg)
		} else {
			glyph(icShield, 11.5, fg)
		}
		myui.Text(label).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(fg), s.NoWrap(true))
	})
}

func approvalChoiceRow(label, keycap string, disabled bool, onClick func()) {
	r := myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
		s.Height(34), s.Padding(0, 11), s.Radius(9),
		s.Background(colSurfaceSubtle),
		s.BorderWidth(1), s.BorderColor(colHairline),
		s.Hover(s.Background(colRowHover)),
		s.Cursor(s.CursorPointer),
	).Focusable().Role(myui.RoleButton).Label(label).Disabled(disabled).OnClick(onClick)
	r.Children(func() {
		myui.Text(label).Style(s.FontSize(12.5), s.FontWeight(s.Medium))
		keycapBadge(keycap)
	})
}

func keycapBadge(label string) {
	myui.Row().Style(
		s.MinWidth(20), s.Height(20), s.Padding(0, 5), s.Radius(5),
		s.Align(s.Center), s.Justify(s.Center),
		s.Background(colKeycapBg), s.BorderWidth(1), s.BorderColor(colHairline),
		s.NoShrink(true),
	).Children(func() {
		myui.Text(label).Style(s.FontSize(10.5), s.TextColor(colTextTertiary), s.NoWrap(true))
	})
}

func permIconFor(mode string) *myui.SVG {
	switch mode {
	case string(client.PermWorkspaceWrite):
		return icPencil
	case string(client.PermReadOnly):
		return icEye
	default:
		return icShield
	}
}

func (a *App) permissionTrigger() {
	anchor := myui.Row().Style(s.Dynamic(func() s.Attr {
		bg := s.Transparent
		if a.permMenuOpen.Get() {
			bg = colRowSelected
		}
		return s.Of(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5),
			s.Height(26), s.Padding(0, 8), s.Radius(7), s.NoShrink(true),
			s.Background(bg), s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer),
		)
	})).Focusable().Role(myui.RoleButton).Label("Permission").
		OnClick(func() { a.permMenuOpen.Set(!a.permMenuOpen.Peek()) })

	anchor.Children(func() {
		myui.Dynamic(func() {
			glyph(permIconFor(a.permission.Get()), 12.5, colTextTertiary)
		})
		myui.Text(func() string {
			return permissionLabel(a.str(), a.permission.Get())
		}).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.NoWrap(true))
	})

	myui.Popover(anchor, a.permMenuOpen, func(panel myui.Element) {
		panel.Style(
			s.Width(284), s.Padding(6), s.Radius(14), s.Gap(2),
			s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
			s.Shadow(colMenuShadow),
		)
		cp := a.strPeek()
		cur := a.permission.Peek()
		zeronPermOption(icShield, cp.PermAsk, cp.PermAskDesc, cur == string(client.PermAsk), func() {
			a.permission.Set(string(client.PermAsk))
			a.permMenuOpen.Set(false)
		})
		zeronPermOption(icPencil, cp.PermWrite, cp.PermWriteDesc, cur == string(client.PermWorkspaceWrite), func() {
			a.permission.Set(string(client.PermWorkspaceWrite))
			a.permMenuOpen.Set(false)
		})
		zeronPermOption(icEye, cp.PermReadOnly, cp.PermReadOnlyDesc, cur == string(client.PermReadOnly), func() {
			a.permission.Set(string(client.PermReadOnly))
			a.permMenuOpen.Set(false)
		})
	}, myui.Placement{Side: myui.SideTop, Offset: 8})
}

func zeronPermOption(ic *myui.SVG, title, subtitle string, active bool, onClick func()) {
	bg := s.Transparent
	if active {
		bg = colRowSelected
	}
	r := myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Start), s.Gap(10),
		s.Padding(9, 10), s.Radius(9),
		s.Background(bg), s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer),
	).Focusable().Role(myui.RoleButton).Label(title).OnClick(onClick)
	r.Children(func() {
		myui.Row().Style(s.Padding(2, 0, 0, 0), s.NoShrink(true)).Children(func() {
			glyph(ic, 14.5, colTextSecondary)
		})
		myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			myui.Text(title).Style(s.FontSize(13), s.FontWeight(s.Medium), s.MaxLines(1))
			myui.Text(subtitle).Style(s.FontSize(11.5), s.TextColor(colTextTertiary), s.MaxLines(3))
		})
		if active {
			myui.Row().Style(s.Padding(2, 0, 0, 0), s.NoShrink(true)).Children(func() {
				glyph(icCheck, 13.5, s.Palette.Text)
			})
		}
	})
}

func (a *App) modelTrigger() {
	anchor := myui.Row().Style(s.Dynamic(func() s.Attr {
		bg := s.Transparent
		if a.modelMenuOpen.Get() {
			bg = colRowSelected
		}
		return s.Of(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
			s.Height(26), s.Padding(0, 8), s.Radius(7), s.NoShrink(true),
			s.Background(bg), s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer),
		)
	})).Focusable().Role(myui.RoleButton).Label("Model").
		OnClick(func() { a.modelMenuOpen.Set(!a.modelMenuOpen.Peek()) })

	effortIdx := myui.NewMemo(func() int {
		return effortIndex(a.reasoningEffort.Get())
	})
	supportsEffort := myui.NewMemo(func() bool {
		return a.providerSupportsEffort(a.chatTargetHost(), client.Provider(a.provider.Get()))
	})

	anchor.Children(func() {
		myui.Dynamic(func() {
			agentMark(client.Provider(a.provider.Get()), 13.5)
		})
		myui.Text(func() string {
			m := a.model.Get()
			if m != "" {
				return m
			}
			if a.provider.Get() == string(client.ProviderCodex) {
				return "Codex"
			}
			return "Claude Code"
		}).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.NoWrap(true))
		myui.Show(supportsEffort.Get, func() {
			myui.Text(func() string {
				return effortLabel(a.str(), float64(effortIdx.Get()))
			}).Style(s.FontSize(11.5), s.TextColor(colTextTertiary), s.NoWrap(true))
		})
	})

	myui.Popover(anchor, a.modelMenuOpen, func(panel myui.Element) {
		panel.Style(
			s.Width(272), s.Padding(8), s.Radius(13), s.Gap(6),
			s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
			s.Shadow(colMenuShadow),
		)

		// Reactive model list (kept separate from the effort slider so dragging the slider
		// NEVER tears down or rebuilds the slider element mid-drag).
		myui.Dynamic(func() {
			curProv := client.Provider(a.provider.Get())
			curModel := a.model.Get()
			activeSess := a.activeSess.Get()
			hasMessages := len(a.rows.Get()) > 0
			h := a.chatTargetHost()
			prefs := a.agentPrefs.Get()
			cp := a.str()

			pickModel := func(prov client.Provider, mdl string) {
				a.provider.Set(string(prov))
				a.model.Set(mdl)
				a.modelMenuOpen.Set(false)
				// Until Engine-side mid-session provider handoff is implemented, switching providers
				// on an already-started live session cleanly starts a new draft session on that provider.
				if !a.supportsConnSimulation() && activeSess.ID != "" && hasMessages && activeSess.Provider != prov {
					a.createSession(activeSess.HostID, activeSess.WorkspaceID, false)
					a.provider.Set(string(prov))
					a.model.Set(mdl)
				}
			}

			myui.Column().Style(s.Gap(2)).Children(func() {
				if len(h.Providers) > 0 || a.supportsConnSimulation() {
					shownGroups := 0
					for _, spec := range supportedProvidersCatalog {
						spec := spec
						if !prefs.IsProviderEnabled(spec.provider) {
							continue
						}
						installed, cap := a.providerStatusForHost(h, spec.provider)
						if !installed {
							continue
						}
						var enabledModels []string
						for _, mdl := range a.allModelsForProvider(spec, cap, prefs) {
							if prefs.IsModelEnabled(spec.provider, mdl) {
								enabledModels = append(enabledModels, mdl)
							}
						}
						if len(enabledModels) == 0 {
							continue
						}
						if shownGroups > 0 {
							myui.Box().Style(s.Width(s.Fill), s.Height(1), s.Margin(3, 4), s.Background(colHairline))
						}
						shownGroups++
						startsNew := !a.supportsConnSimulation() && activeSess.ID != "" && hasMessages && activeSess.Provider != spec.provider
						for _, mdl := range enabledModels {
							mdl := mdl
							checked := curProv == spec.provider && curModel == mdl
							badge := ""
							if startsNew {
								badge = cp.NewChatOnSwitch
							}
							compactModelRow(spec.provider, mdl, badge, checked, func() {
								pickModel(spec.provider, mdl)
							})
						}
					}
					if shownGroups == 0 {
						compactModelRow(client.ProviderCodex, cp.OpenAgentSettings, "", false, func() {
							a.modelMenuOpen.Set(false)
							a.settingsSection.Set(settingsSecProviders)
							a.settingsOpen.Set(true)
						})
					}
				} else {
					label := providerDisplayName(curProv)
					if label == "" {
						label = cp.Agents
					}
					compactDisabledModelRow(curProv, label, connLabel(cp, h.ConnState))
				}
			})
		})

		// Stable Zeron-style GPU-painted draggable Reasoning Effort Slider (never rebuilt on drag;
		// hidden automatically for providers that do not support reasoning effort).
		myui.Show(supportsEffort.Get, func() {
			a.reasoningEffortSection(effortIdx)
		})
	}, myui.Placement{Side: myui.SideTop, Align: s.End, Offset: 8})
}

func providerDisplayName(p client.Provider) string {
	switch p {
	case client.ProviderCodex:
		return "Codex"
	case client.ProviderClaude:
		return "Claude Code"
	default:
		return string(p)
	}
}

func compactModelRow(prov client.Provider, title, badge string, active bool, onClick func()) {
	bg := s.Transparent
	if active {
		bg = colRowSelected
	}
	r := myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(9),
		s.Height(31), s.Padding(0, 9), s.Radius(8),
		s.Background(bg), s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer),
	).Focusable().Role(myui.RoleButton).Label(title).OnClick(onClick)
	r.Children(func() {
		agentMark(prov, 14)
		myui.Text(title).Style(s.FontSize(13), s.FontWeight(s.Medium), s.MaxLines(1), s.Grow(1), s.MinWidth(0))
		if badge != "" && !active {
			myui.Row().Style(
				s.Padding(1, 6), s.Radius(5), s.Background(colSurfaceSubtle),
				s.BorderWidth(1), s.BorderColor(colHairline), s.NoShrink(true),
			).Children(func() {
				myui.Text(badge).Style(s.FontSize(10), s.TextColor(colTextTertiary))
			})
		}
		if active {
			glyph(icCheck, 13.5, s.Palette.Text)
		}
	})
}

func compactDisabledModelRow(prov client.Provider, title, status string) {
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(9),
		s.Height(30), s.Padding(0, 9), s.Radius(8), s.Opacity(0.48),
	).Children(func() {
		agentMark(prov, 14)
		myui.Text(title).Style(s.FontSize(12.5), s.TextColor(colTextSecondary), s.MaxLines(1), s.Grow(1), s.MinWidth(0))
		myui.Text(status).Style(s.FontSize(11), s.TextColor(colTextTertiary), s.NoShrink(true))
	})
}

// reasoningEffortSection renders Zeron's smooth draggable effort slider using MyGo's official
// zero-Signal-during-drag GPU paint pattern (see mygo examples/effort-slider):
// pointer moves update local held state and call slider.Repaint() directly with zero reactive
// relayout overhead; releasing eases smoothly into the nearest stop via p.AnimationFrame().
func (a *App) reasoningEffortSection(effortIdx *myui.Memo[int]) {
	myui.Column().Style(
		s.Padding(8, 2, 2, 2), s.Gap(7),
		s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
	).Children(func() {
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Padding(0, 4)).Children(func() {
			myui.Column().Style(s.Gap(1)).Children(func() {
				myui.Text(func() string { return a.str().ReasoningEffort }).Style(s.FontSize(11), s.TextColor(colTextTertiary))
				myui.Text(func() string { return effortLabel(a.str(), float64(effortIdx.Get())) }).Style(s.FontSize(13.5), s.FontWeight(s.Semibold))
			})
			glyph(icBolt, 14, colTextTertiary)
		})

		const easeDur = 220 * time.Millisecond
		const trackPadX = float32(8)

		nowTime := func() time.Time {
			if a.ctx != nil {
				return a.ctx.Now()
			}
			return time.Now()
		}

		level := effortIndex(a.reasoningEffort.Peek())
		holding := false
		held := float64(level)
		from := float64(level)
		var movedAt time.Time
		lastW := float32(252)

		thumbAt := func(t time.Time) (float64, bool) {
			if holding {
				return held, false
			}
			if movedAt.IsZero() {
				return float64(level), false
			}
			k := float64(t.Sub(movedAt)) / float64(easeDur)
			if k >= 1 {
				return float64(level), false
			}
			u := 1 - max(k, 0)
			ease := 1 - u*u*u
			return from + (float64(level)-from)*ease, true
		}

		var slider myui.Element

		stepTo := func(next int) {
			next = max(0, min(next, 3))
			if next == level {
				return
			}
			t := nowTime()
			from, _ = thumbAt(t)
			level = next
			movedAt = t
			a.reasoningEffort.Set(float64(next))
			slider.Repaint()
		}

		slider = myui.Box().
			Focusable().Role(myui.RoleSlider).Label("Reasoning effort slider").
			OnPointer(func(ev myui.PointerEvent) {
				switch ev.Kind {
				case myui.PointerPress, myui.PointerMove:
					if ev.Button != 0 {
						return
					}
					usableW := max(lastW-trackPadX*2, 1)
					frac := float64(max(0, min((ev.X-trackPadX)/usableW, 1)))
					pos := frac * 3.0
					holding = true
					held = pos
					lvl := effortIndex(pos)
					if lvl != level {
						level = lvl
						a.reasoningEffort.Set(float64(lvl))
					}
					slider.Repaint()
				case myui.PointerRelease, myui.PointerCancel:
					if holding {
						t := nowTime()
						holding = false
						from = held
						movedAt = t
						lvl := effortIndex(held)
						if lvl != level {
							level = lvl
							a.reasoningEffort.Set(float64(lvl))
						}
						slider.Repaint()
					}
				}
			}).
			OnKey(func(k myui.KeyEvent) bool {
				if k.Mods != 0 {
					return false
				}
				switch k.Key {
				case myui.KeyLeft, myui.KeyDown:
					stepTo(level - 1)
					return true
				case myui.KeyRight, myui.KeyUp:
					stepTo(level + 1)
					return true
				case myui.KeyHome:
					stepTo(0)
					return true
				case myui.KeyEnd:
					stepTo(3)
					return true
				}
				return false
			}).
			Style(
				s.Width(s.Fill), s.Height(28), s.Radius(8),
				s.Cursor(s.CursorPointer),
			)

		// Sync visual state when effort changes externally (e.g., switching sessions).
		myui.Effect(func() {
			ext := effortIdx.Get()
			if !holding && ext != level {
				t := nowTime()
				from, _ = thumbAt(t)
				level = ext
				movedAt = t
				slider.Repaint()
			}
		})

		slider.Draw(func(p *myui.Painter, r myui.Rect) {
			if r.W > 0 {
				lastW = r.W
			}
			pos, moving := thumbAt(p.Now())
			if moving {
				p.AnimationFrame()
			}
			frac := float32(max(0.0, min(pos, 3.0)) / 3.0)

			trackBg := s.LightDark(s.Hex("#e8e8ed"), s.Hex("#16161a"))
			trackEdge := s.LightDark(s.RGBA(0, 0, 0, 0.08), s.RGBA(255, 255, 255, 0.09))
			tickCol := s.LightDark(s.RGBA(0, 0, 0, 0.16), s.RGBA(255, 255, 255, 0.22))
			gradFrom := s.LightDark(s.RGBA(116, 90, 246, 0.09), s.RGBA(116, 90, 246, 0.14))
			gradTo := s.LightDark(s.RGBA(116, 90, 246, 0.34), s.RGBA(162, 136, 255, 0.48))
			thumbBg := s.LightDark(s.Hex("#ffffff"), s.Hex("#f5f5f8"))
			thumbEdge := s.LightDark(s.RGBA(0, 0, 0, 0.18), s.RGBA(186, 166, 255, 0.58))
			thumbNotch := s.LightDark(s.RGBA(0, 0, 0, 0.34), s.Hex("#27272d"))

			// Recessed track + hairline border
			p.Fill(r, trackBg, 8)
			p.Border(r, trackEdge, 1, 8)

			inner := myui.Rect{X: r.X + 1, Y: r.Y + 1, W: max(r.W-2, 0), H: max(r.H-2, 0)}
			padX := trackPadX - 1
			usableW := max(inner.W-padX*2, 1)
			thumbCenterX := inner.X + padX + usableW*frac

			// Active Oklab gradient fill + 4 crisp detent ticks
			p.Clip(inner, 7, func() {
				fillW := max(thumbCenterX-inner.X, 0)
				if fillW > 1 {
					p.FillGradient(
						myui.Rect{X: inner.X, Y: inner.Y, W: fillW, H: inner.H},
						myui.LinearGradient{From: gradFrom, To: gradTo, Angle: 90, Oklab: true},
						0,
					)
				}
				for i := 0; i < 4; i++ {
					tx := inner.X + padX + usableW*(float32(i)/3.0)
					p.Line(tx, inner.Y+inner.H*0.36, tx, inner.Y+inner.H*0.64, 1.15, tickCol)
				}
			})

			// Sleek Zeron vertical pill handle (expands subtly while held)
			thumbW := float32(12)
			thumbH := max(inner.H-4, 16)
			if holding {
				thumbH = max(inner.H-2, 18)
			}
			thumbRect := myui.Rect{
				X: thumbCenterX - thumbW/2,
				Y: inner.Y + (inner.H-thumbH)/2,
				W: thumbW,
				H: thumbH,
			}
			p.Shadow(thumbRect, 4.5, 0, 1, 4, 0, s.RGBA(0, 0, 0, 0.18))
			p.Fill(thumbRect, thumbBg, 4.5)
			p.Border(thumbRect, thumbEdge, 1, 4.5)
			p.Line(thumbCenterX, thumbRect.Y+4.5, thumbCenterX, thumbRect.Y+thumbRect.H-4.5, 1.2, thumbNotch)
		})
	})
}

func popDisabledRow(title, subtitle string) {
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
		s.Padding(7, 10), s.Radius(7), s.Gap(10), s.Opacity(0.55),
	).Children(func() {
		myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			myui.Text(title).Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.MaxLines(1))
			if subtitle != "" {
				myui.Text(subtitle).Style(s.FontSize(11), s.TextColor(colTextTertiary), s.MaxLines(2))
			}
		})
	})
}

func (a *App) sendCircleButton() {
	isRunning := func() bool { return a.activeSess.Get().State == client.SessionRunning }
	myui.Show(isRunning, func() {
		btn := myui.Row().Style(
			s.Width(28), s.Height(28), s.Radius(14), s.Align(s.Center), s.Justify(s.Center),
			s.Background(colPrimaryBg), s.Hover(s.Background(colPrimaryHover)),
			s.Cursor(s.CursorPointer), s.NoShrink(true),
		).Focusable().Role(myui.RoleButton).
			Label(func() string { return a.str().Stop }).
			OnClick(a.cancelTurn)
		btn.Children(func() { glyph(icStop, 12, colPrimaryInk) })
	}, func() {
		canSend := func() bool {
			if a.currentHost().ConnState != client.ConnConnected || strings.TrimSpace(a.draft.Get()) == "" {
				return false
			}
			if a.activeKey.Get().SessionID == "" {
				// Ephemeral draft-compose mode: allow sending whenever a workspace is targeted.
				return a.currentWorkspace().ID != ""
			}
			st := a.activeSess.Get().State
			return st == client.SessionIdle || st == client.SessionError
		}
		btn := myui.Row().Style(s.Dynamic(func() s.Attr {
			op := float32(1)
			if !canSend() {
				op = 0.28
			}
			return s.Of(
				s.Width(28), s.Height(28), s.Radius(14), s.Align(s.Center), s.Justify(s.Center),
				s.Background(colPrimaryBg), s.Hover(s.Background(colPrimaryHover)),
				s.Opacity(op), s.Cursor(s.CursorPointer), s.NoShrink(true),
			)
		})).Focusable().Role(myui.RoleButton).
			Label(func() string { return a.str().Send }).
			Disabled(func() bool { return !canSend() }).
			OnClick(a.sendMessage)
		btn.Children(func() { glyph(icArrowUp, 14.5, colPrimaryInk) })
	})
}
