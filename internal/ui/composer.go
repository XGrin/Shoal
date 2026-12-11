package ui

import (
	"fmt"
	"strings"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

type modelChoice struct {
	provider client.Provider
	model    string
	label    string
}

var modelChoices = []modelChoice{
	{provider: client.ProviderClaude, model: "claude-sonnet-4.6", label: "claude-sonnet-4.6"},
	{provider: client.ProviderClaude, model: "claude-opus-4.6", label: "claude-opus-4.6"},
	{provider: client.ProviderCodex, model: "gpt-5.4", label: "gpt-5.4"},
	{provider: client.ProviderCodex, model: "gpt-5.4-mini", label: "gpt-5.4-mini"},
}

// composerView renders Zeron-inspired approval prompt dock (when pending) and
// the floating rounded composer pill with borderless popover pickers and a monochrome circular send button.
func (a *App) composerView(mode layoutMode) {
	padX := float32(28)
	padBottom := float32(16)
	if mode == layoutMobile {
		padX = 14
		padBottom = 10
	}

	myui.Column().Style(
		s.Width(s.Fill), s.Align(s.Center), s.NoShrink(true),
		s.Padding(6, padX, padBottom, padX),
	).Children(func() {
		myui.Column().Style(s.Width(s.Fill), s.MaxWidth(680), s.Gap(10)).Children(func() {
			// Zeron-style structured approval dock (supervised-approval.png)
			myui.Show(func() bool { return a.pendingApproval() != nil }, func() {
				a.approvalDock()
			})

			// Floating composer pill
			myui.Column().Style(
				s.Width(s.Fill), s.Radius(22), s.Padding(10, 10, 8, 14), s.Gap(6),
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
					s.Width(s.Fill), s.MinHeight(28),
					s.Background(s.Transparent), s.BorderWidth(0),
					s.Padding(2, 2), s.FontSize(14),
				)
				a.composerEl = area

				myui.Show(func() bool { return a.currentHost().ConnState != client.ConnConnected }, func() {
					myui.Text(func() string { return a.str().OfflineComposerTip }).Style(
						s.FontSize(11.5), s.TextColor(s.Palette.Warning), s.Padding(0, 2),
					)
				})

				// Quiet inline footer: [Permission trigger] ... [Agent · Model trigger] [Circular ↑ Send]
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8),
				).Children(func() {
					// Left: borderless permission popover trigger
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4)).Children(func() {
						if mode != layoutMobile {
							a.permissionTrigger()
						}
					})

					// Right: borderless model popover trigger + circular monochrome send/stop button
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
						a.modelTrigger()
						a.sendCircleButton()
					})
				})
			})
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
			s.Width(s.Fill), s.Padding(14, 16), s.Radius(18), s.Gap(10),
			s.Background(colComposerBg),
			s.BorderWidth(1), s.BorderColor(colHairlineFirm),
			s.Shadow(colComposerLift),
		).Children(func() {
			// Eyebrow: APPROVE COMMAND + Risk badge (icon + text, never color alone) · Workspace @ Host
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

			// Clear question + command
			myui.Text(ap.Command).Selectable().Style(
				s.Font("monospace"), s.FontSize(12.5), s.FontWeight(s.Medium),
			)
			if ap.Reason != "" {
				myui.Text(ap.Reason).Style(s.FontSize(12), s.TextColor(colTextSecondary))
			}

			// Full-width tactile option rows (matches Zeron's Yes [1] / No [2])
			myui.Column().Style(s.Gap(6)).Children(func() {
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
		s.Height(36), s.Padding(0, 12), s.Radius(10),
		s.Background(colSurfaceSubtle),
		s.BorderWidth(1), s.BorderColor(colHairline),
		s.Hover(s.Background(colRowHover)),
		s.Cursor(s.CursorPointer),
	).Focusable().Role(myui.RoleButton).Label(label).Disabled(disabled).OnClick(onClick)
	r.Children(func() {
		myui.Text(label).Style(s.FontSize(13), s.FontWeight(s.Medium))
		myui.Row().Style(
			s.Width(20), s.Height(20), s.Radius(5), s.Align(s.Center), s.Justify(s.Center),
			s.BorderWidth(1), s.BorderColor(colHairlineFirm),
		).Children(func() {
			myui.Text(keycap).Style(s.FontSize(11), s.TextColor(colTextTertiary))
		})
	})
}

func (a *App) permissionTrigger() {
	anchor := myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5),
		s.Height(28), s.Padding(0, 9), s.Radius(7),
		s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer),
	).Focusable().Role(myui.RoleButton).Label("Permission").
		OnClick(func() { a.permMenuOpen.Set(!a.permMenuOpen.Peek()) })

	anchor.Children(func() {
		myui.Text(func() string {
			return permissionLabel(a.str(), a.permission.Get())
		}).Style(s.FontSize(12.5), s.TextColor(colTextSecondary), s.NoWrap(true))
	})

	myui.Popover(anchor, a.permMenuOpen, func(panel myui.Element) {
		panel.Style(
			s.Width(248), s.Padding(4), s.Radius(12), s.Gap(2),
			s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
			s.Shadow(colMenuShadow),
		)
		cp := a.strPeek()
		cur := a.permission.Peek()
		popOptionRow(cp.PermAsk, cp.PermAskDesc, cur == string(client.PermAsk), func() {
			a.permission.Set(string(client.PermAsk))
			a.permMenuOpen.Set(false)
		})
		popOptionRow(cp.PermWrite, cp.PermWriteDesc, cur == string(client.PermWorkspaceWrite), func() {
			a.permission.Set(string(client.PermWorkspaceWrite))
			a.permMenuOpen.Set(false)
		})
		popOptionRow(cp.PermReadOnly, cp.PermReadOnlyDesc, cur == string(client.PermReadOnly), func() {
			a.permission.Set(string(client.PermReadOnly))
			a.permMenuOpen.Set(false)
		})
	}, myui.Placement{Side: myui.SideTop, Offset: 8})
}

func (a *App) modelTrigger() {
	anchor := myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
		s.Height(28), s.Padding(0, 8), s.Radius(7),
		s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer),
	).Focusable().Role(myui.RoleButton).Label("Model").
		OnClick(func() { a.modelMenuOpen.Set(!a.modelMenuOpen.Peek()) })

	anchor.Children(func() {
		myui.Dynamic(func() {
			agentMark(client.Provider(a.provider.Get()), 13.5)
		})
		myui.Text(func() string {
			m := a.model.Get()
			if m != "" {
				return m
			}
			p := a.provider.Get()
			if p == string(client.ProviderCodex) {
				return "Codex"
			}
			return "Claude Code"
		}).Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.NoWrap(true))
	})

	myui.Popover(anchor, a.modelMenuOpen, func(panel myui.Element) {
		panel.Style(
			s.Width(240), s.Padding(4), s.Radius(12), s.Gap(2),
			s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
			s.Shadow(colMenuShadow),
		)
		curProv := client.Provider(a.provider.Peek())
		curModel := a.model.Peek()
		activeSess := a.activeSess.Peek()
		lockedProvider := client.Provider("")
		if activeSess.ID != "" {
			// A live session's Provider is fixed at creation time; only models of that Provider can be picked.
			lockedProvider = activeSess.Provider
		}
		h := a.currentHostPeek()
		cp := a.strPeek()

		if len(h.Providers) > 0 {
			for _, cap := range h.Providers {
				cap := cap
				if lockedProvider != "" && cap.Provider != lockedProvider {
					continue
				}
				provLabel := "Claude Code"
				if cap.Provider == client.ProviderCodex {
					provLabel = "Codex"
				} else if cap.Provider != client.ProviderClaude {
					provLabel = string(cap.Provider)
				}
				if !cap.Available {
					sub := cp.Unavailable
					if cap.Detail != "" {
						sub += " · " + cap.Detail
					}
					popDisabledRow(provLabel, sub)
					continue
				}
				models := cap.Models
				if len(models) == 0 {
					models = []string{""}
				}
				for _, mdl := range models {
					mdl := mdl
					title := mdl
					if title == "" {
						title = provLabel
					}
					checked := curProv == cap.Provider && curModel == mdl
					popOptionRow(title, provLabel, checked, func() {
						a.provider.Set(string(cap.Provider))
						a.model.Set(mdl)
						a.modelMenuOpen.Set(false)
					})
				}
			}
			return
		}

		// On a live EngineClient with no reported capabilities yet (e.g. offline), never show fake prototype models.
		if !a.supportsConnSimulation() {
			label := string(curProv)
			if label == "" {
				label = cp.Agents
			}
			popDisabledRow(label, connLabel(cp, h.ConnState))
			return
		}

		for _, mc := range modelChoices {
			mc := mc
			if lockedProvider != "" && mc.provider != lockedProvider {
				continue
			}
			sub := "Claude Code"
			if mc.provider == client.ProviderCodex {
				sub = "Codex"
			}
			popOptionRow(mc.label, sub, curModel == mc.model, func() {
				a.provider.Set(string(mc.provider))
				a.model.Set(mc.model)
				a.modelMenuOpen.Set(false)
			})
		}
	}, myui.Placement{Side: myui.SideTop, Offset: 8})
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
			s.Width(30), s.Height(30), s.Radius(15), s.Align(s.Center), s.Justify(s.Center),
			s.Background(colPrimaryBg), s.Hover(s.Background(colPrimaryHover)),
			s.Cursor(s.CursorPointer), s.NoShrink(true),
		).Focusable().Role(myui.RoleButton).
			Label(func() string { return a.str().Stop }).
			OnClick(a.cancelTurn)
		btn.Children(func() { glyph(icStop, 13, colPrimaryInk) })
	}, func() {
		canSend := func() bool {
			st := a.activeSess.Get().State
			return a.currentHost().ConnState == client.ConnConnected &&
				a.activeKey.Get().SessionID != "" &&
				(st == client.SessionIdle || st == client.SessionError) &&
				strings.TrimSpace(a.draft.Get()) != ""
		}
		btn := myui.Row().Style(s.Dynamic(func() s.Attr {
			op := float32(1)
			if !canSend() {
				op = 0.28
			}
			return s.Of(
				s.Width(30), s.Height(30), s.Radius(15), s.Align(s.Center), s.Justify(s.Center),
				s.Background(colPrimaryBg), s.Hover(s.Background(colPrimaryHover)),
				s.Opacity(op), s.Cursor(s.CursorPointer), s.NoShrink(true),
			)
		})).Focusable().Role(myui.RoleButton).
			Label(func() string { return a.str().Send }).
			Disabled(func() bool { return !canSend() }).
			OnClick(a.sendMessage)
		btn.Children(func() { glyph(icArrowUp, 15, colPrimaryInk) })
	})
}
