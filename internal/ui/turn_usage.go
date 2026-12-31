package ui

import (
	"fmt"
	"math"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

var (
	turnUsageHeading      = [2]string{"本轮用量", "Turn usage"}
	turnUsageModelSplit   = [2]string{"模型拆分", "By model"}
	turnUsageRolePrimary  = [2]string{"主模型", "Primary"}
	turnUsageRoleSubagent = [2]string{"子任务", "Subtask"}
	turnUsageRoleAux      = [2]string{"辅助", "Auxiliary"}
	turnUsageCloseLabel   = [2]string{"关闭本轮用量", "Close turn usage"}
)

// turnUsageForRow returns the Engine-authoritative cumulative TurnUsage to display on r:
// mounted on the same final row as turnTimingForRow (final assistant message of a finished turn,
// or final terminal status notice if a cancelled/failed turn produced no assistant reply).
func (a *App) turnUsageForRow(r *transcriptRow) (protocol.TurnUsage, bool) {
	if r == nil || r.turnID == "" {
		return protocol.TurnUsage{}, false
	}
	sess := a.activeSess.Get()
	if r.turnID == sess.ActiveTurnID {
		return protocol.TurnUsage{}, false
	}
	usage, ok := sess.TurnUsages[r.turnID]
	if !ok || !usage.HasData() {
		return protocol.TurnUsage{}, false
	}
	a.rows.Get()
	entry := a.transcriptIndex.turns[r.turnID]
	if entry == nil {
		return protocol.TurnUsage{}, false
	}
	switch r.kind {
	case client.ItemAssistantMessage:
		return usage, entry.lastAssistant == r
	case client.ItemStatusNotice:
		if r.delegation {
			return protocol.TurnUsage{}, false
		}
		if _, _, ok := r.providerSwitch(); ok {
			return protocol.TurnUsage{}, false
		}
		if entry.hasAssistant {
			return protocol.TurnUsage{}, false
		}
		return usage, entry.lastTerminalNotice == r
	default:
		return protocol.TurnUsage{}, false
	}
}

func formatTurnUsageTriggerLabel(u protocol.TurnUsage, lang Lang) string {
	total, ok := u.Tokens.TotalTokens()
	if !ok {
		return turnUsageHeading[lang]
	}
	return fmt.Sprintf([2]string{"本轮用量：%s Token", "Turn usage: %s Token"}[lang], formatCompactTokens(total))
}

func formatModelRoleLabel(role string, lang Lang) string {
	switch role {
	case "primary":
		return turnUsageRolePrimary[lang]
	case "subagent":
		return turnUsageRoleSubagent[lang]
	case "auxiliary":
		return turnUsageRoleAux[lang]
	default:
		return ""
	}
}

// renderTokenBreakdownBar paints a single capsule-clipped segmented meter whose
// segment order and hues match the breakdown legend rows directly below it.
func renderTokenBreakdownBar(b protocol.TokenBreakdown, height float32) {
	type seg struct {
		val int64
		col s.Color
	}
	raw := []seg{
		{val: ptrInt64Val(b.Input), col: colUsageInput},
		{val: ptrInt64Val(b.CacheRead), col: colUsageCacheRead},
		{val: ptrInt64Val(b.CacheWrite), col: colUsageCacheWrite},
		{val: ptrInt64Val(b.Output), col: colUsageOutput},
		{val: ptrInt64Val(b.Reasoning), col: colUsageReasoning},
	}
	var segs []seg
	var sum int64
	for _, sg := range raw {
		if sg.val > 0 {
			segs = append(segs, sg)
			sum += sg.val
		}
	}
	if sum <= 0 {
		return
	}
	radius := height / 2
	myui.Box().Style(s.Width(s.Fill), s.Height(height), s.Radius(radius)).Draw(func(p *myui.Painter, r myui.Rect) {
		p.Clip(r, radius, func() {
			if r.W <= 0 || len(segs) == 0 {
				return
			}
			gap := float32(1.5)
			totalGap := gap * float32(len(segs)-1)
			avail := max(float32(0), r.W-totalGap)
			widths := make([]float32, len(segs))
			const minSegW = float32(3)
			var used float32
			for i, sg := range segs {
				w := avail * float32(float64(sg.val)/float64(sum))
				if w < minSegW && avail >= float32(len(segs))*minSegW {
					w = minSegW
				}
				widths[i] = w
				used += w
			}
			if used > avail && used > 0 {
				scale := avail / used
				for i := range widths {
					widths[i] *= scale
				}
			}
			x := r.X
			for i, sg := range segs {
				w := widths[i]
				if i == len(segs)-1 {
					w = max(float32(0), r.X+r.W-x)
				}
				if w > 0 {
					p.Fill(myui.Rect{X: x, Y: r.Y, W: w, H: r.H}, sg.col, 0)
					x += w + gap
				}
			}
		})
	})
}

func ptrInt64Val(p *int64) int64 {
	if p == nil || *p <= 0 {
		return 0
	}
	return *p
}

type turnUsageRowState struct {
	usage protocol.TurnUsage
	ok    bool
}

func (a *App) renderTurnUsageFooterEntry(r *transcriptRow, ready func() bool, showDot func() bool, touch bool) {
	state := myui.NewMemoFunc(func() turnUsageRowState {
		if ready != nil && !ready() {
			return turnUsageRowState{}
		}
		u, ok := a.turnUsageForRow(r)
		return turnUsageRowState{usage: u, ok: ok}
	}, func(x, y turnUsageRowState) bool {
		return x.ok == y.ok && x.usage.Equal(y.usage)
	})
	open := myui.NewSignal(false)
	myui.Watch(a.activeKey.Get, func(_, _ client.SessionKey) { open.Set(false) })

	myui.Show(func() bool { return state.Get().ok }, func() {
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
			if showDot != nil {
				myui.Show(showDot, func() {
					myui.Text("·").Style(s.FontSize(11.5), s.TextColor(colTranscriptMeta), s.NoShrink(true))
				})
			}
			btnHeight := float32(compactControl)
			if touch {
				btnHeight = mobileTouchTarget
			}
			triggerLabel := func() string {
				st := state.Get()
				return formatTurnUsageTriggerLabel(st.usage, a.lang.Get())
			}
			trigger := myui.ButtonBase().
				Label(triggerLabel).
				Expanded(open.Get).
				OnClick(func() { open.Set(!open.Peek()) }).
				Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center), s.Gap(3),
					s.Height(btnHeight), s.Padding(0, 7), s.Radius(rheaRadiusControl),
					s.Background(s.Transparent),
					s.When(open.Get, s.Background(colRowSelected)),
					s.Hover(s.Background(colRowHover)),
					s.Pressed(s.Background(colBarPressed)),
					s.Cursor(s.CursorPointer), s.NoShrink(true),
				)
			trigger.Children(func() {
				myui.Text(triggerLabel).Style(
					s.FontSize(11.5), s.FontWeight(s.Regular), s.FontFeatures("tnum"),
					s.TextColor(colTranscriptMeta),
					s.When(open.Get, s.TextColor(s.Palette.Text)),
					s.NoWrap(true),
				)
				glyph(icChevDown, 10.5, colTranscriptMeta).Style(
					s.When(open.Get, s.Rotate(180), s.TextColor(colTextSecondary)),
				)
			})

			adaptivePicker(
				trigger,
				open,
				turnUsageHeading[a.lang.Peek()],
				sheetActions,
				a.lang.Peek(),
				func(panel myui.Element) {
					compact := myui.Untrack(compactPicker())
					if !compact {
						panel.Style(menuSurface(), s.Padding(0), s.Gap(0))
					} else {
						panel.Style(s.Gap(0), s.Padding(0, 4, 12, 4))
					}
					myui.Dynamic(func() {
						st := state.Get()
						lang := a.lang.Get()
						if !st.ok {
							return
						}
						if compact {
							renderTurnUsageMobileSheet(st.usage, lang, func() { open.Set(false) })
						} else {
							renderTurnUsageDesktopPopover(st.usage, lang)
						}
					})
				},
				myui.Placement{Side: myui.SideBottom, Align: s.Start, Offset: 6, EdgeMargin: 10},
			)
		})
	})
}

func renderTurnUsageDesktopPopover(u protocol.TurnUsage, lang Lang) {
	total, hasTotal := u.Tokens.TotalTokens()
	shareTotal := breakdownTotalForShare(u.Tokens)

	myui.Column().Style(
		s.Width(308), s.Radius(rheaRadiusPopover-1), s.Overflow(s.Clip),
	).Children(func() {
		// Hero telemetry block + segmented bar
		myui.Column().Style(s.Width(s.Fill), s.Padding(14, 16, 12, 16), s.Gap(10)).Children(func() {
			myui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
				myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
					myui.Text(turnUsageHeading[lang]).Style(s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
					if u.Calls > 0 {
						callsCopy := fmt.Sprintf([2]string{"%d 次调用", "%d calls"}[lang], u.Calls)
						myui.Text(callsCopy).Style(s.FontSize(11.5), s.FontFeatures("tnum"), s.TextColor(colTextTertiary), s.NoWrap(true))
					}
				})

				myui.Row().Style(s.Width(s.Fill), s.Align(s.End), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
					if hasTotal {
						myui.Row().Style(s.Align(s.End), s.Gap(4.5), s.NoShrink(true)).Children(func() {
							myui.Text(groupedTokens(total)).Style(
								s.FontSize(21), s.FontWeight(s.Semibold), s.LetterSpacing(-0.5),
								s.FontFeatures("tnum"), s.TextColor(s.Palette.Text), s.NoWrap(true),
							)
							myui.Text("Token").Style(
								s.FontSize(11.5), s.TextColor(colTextTertiary),
								s.Margin(0, 0, 2, 0), s.NoWrap(true),
							)
						})
					}
					if rate, ok := u.Tokens.CacheHitRate(); ok {
						pct := int(math.Round(rate * 100))
						myui.Row().Style(s.Align(s.End), s.Gap(3.5), s.Margin(0, 0, 1.5, 0), s.NoShrink(true)).Children(func() {
							myui.Text(fmt.Sprintf("%d%%", pct)).Style(
								s.FontSize(12.5), s.FontWeight(s.Semibold), s.FontFeatures("tnum"),
								s.TextColor(cacheHitInk(rate)), s.NoWrap(true),
							)
							myui.Text([2]string{"缓存命中", "cache hit"}[lang]).Style(
								s.FontSize(11), s.TextColor(colTextTertiary),
								s.Margin(0, 0, 0.5, 0), s.NoWrap(true),
							)
						})
					}
				})
			})

			if u.Tokens.HasBreakdown() {
				renderTokenBreakdownBar(u.Tokens, 5.5)
			}
		})

		// Token breakdown ledger aligned to the right value + percentage grid
		if u.Tokens.HasBreakdown() {
			myui.Column().Style(s.Width(s.Fill), s.Padding(0, 16, 14, 16), s.Gap(6)).Children(func() {
				renderDesktopBreakdownRow(usageLabelInput[lang], u.Tokens.Input, shareTotal, colUsageInput)
				renderDesktopBreakdownRow(usageLabelCacheRead[lang], u.Tokens.CacheRead, shareTotal, colUsageCacheRead)
				renderDesktopBreakdownRow(usageLabelCacheWrite[lang], u.Tokens.CacheWrite, shareTotal, colUsageCacheWrite)
				renderDesktopBreakdownRow(usageLabelOutput[lang], u.Tokens.Output, shareTotal, colUsageOutput)
				renderDesktopBreakdownRow(usageLabelReasoning[lang], u.Tokens.Reasoning, shareTotal, colUsageReasoning)
			})
		}

		// Recessed model split footer band
		if len(u.Models) > 0 {
			var modelSum int64
			for _, m := range u.Models {
				if mt, ok := m.Tokens.TotalTokens(); ok && mt > 0 {
					modelSum += mt
				}
			}
			myui.Column().Style(
				s.Width(s.Fill), s.Padding(11, 16, 13, 16), s.Gap(7),
				s.Background(colCanvasSubtle),
				s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
			).Children(func() {
				myui.Text(turnUsageModelSplit[lang]).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(colTextTertiary))
				for _, m := range u.Models {
					renderDesktopModelUsageRow(m, len(u.Models) > 1, modelSum, lang)
				}
			})
		}
	})
}

func renderDesktopModelUsageRow(m protocol.ModelUsage, multi bool, modelSum int64, lang Lang) {
	toks, hasToks := m.Tokens.TotalTokens()
	roleLabel := ""
	if multi {
		roleLabel = formatModelRoleLabel(m.Role, lang)
	}
	share := ""
	if multi && hasToks {
		share = formatSharePercent(toks, modelSum)
	}
	myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
		myui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(6)).Children(func() {
			myui.Text(m.Model).Style(
				s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text),
				s.MaxLines(1), s.MinWidth(0), s.Shrink(1),
			)
			if roleLabel != "" {
				myui.Text(roleLabel).Style(s.FontSize(11), s.TextColor(colTextTertiary), s.NoWrap(true), s.NoShrink(true))
			}
		})
		myui.Row().Style(s.Align(s.Center), s.Gap(10), s.NoShrink(true)).Children(func() {
			if hasToks {
				myui.Text(formatCompactTokens(toks)).Style(
					s.FontSize(12), s.FontWeight(s.Medium), s.FontFeatures("tnum"),
					s.TextColor(s.Palette.Text), s.NoWrap(true),
				)
			}
			if multi && modelSum > 0 {
				myui.Row().Style(s.Width(32), s.Justify(s.End), s.NoShrink(true)).Children(func() {
					if share != "" {
						myui.Text(share).Style(
							s.FontSize(11), s.FontFeatures("tnum"),
							s.TextColor(colTextTertiary), s.NoWrap(true),
						)
					}
				})
			}
		})
	})
}

func renderTurnUsageMobileSheet(u protocol.TurnUsage, lang Lang, onClose func()) {
	total, hasTotal := u.Tokens.TotalTokens()
	shareTotal := breakdownTotalForShare(u.Tokens)

	myui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
		// Sheet header + 44x44 circular close button
		myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.MinHeight(mobileTouchTarget)).Children(func() {
			myui.Text(turnUsageHeading[lang]).Style(s.FontSize(15), s.FontWeight(s.Semibold), s.TextColor(colTextSecondary))
			mobileIconBtn(icClose, turnUsageCloseLabel[lang], onClose)
		})

		// Open hero telemetry directly on sheet surface (no card-on-card box)
		myui.Column().Style(s.Width(s.Fill), s.Padding(0, 2, 2, 2), s.Gap(10)).Children(func() {
			myui.Row().Style(s.Width(s.Fill), s.Align(s.End), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
				if hasTotal {
					myui.Row().Style(s.Align(s.End), s.Gap(5), s.NoShrink(true)).Children(func() {
						myui.Text(groupedTokens(total)).Style(
							s.FontSize(28), s.FontWeight(s.Semibold), s.LetterSpacing(-0.6),
							s.FontFeatures("tnum"), s.TextColor(s.Palette.Text), s.NoWrap(true),
						)
						myui.Text("Token").Style(
							s.FontSize(13), s.TextColor(colTextTertiary),
							s.Margin(0, 0, 4, 0), s.NoWrap(true),
						)
					})
				}
				if rate, ok := u.Tokens.CacheHitRate(); ok {
					pct := int(math.Round(rate * 100))
					myui.Row().Style(s.Align(s.End), s.Gap(4), s.Margin(0, 0, 3.5, 0), s.NoShrink(true)).Children(func() {
						myui.Text(fmt.Sprintf("%d%%", pct)).Style(
							s.FontSize(14.5), s.FontWeight(s.Semibold), s.FontFeatures("tnum"),
							s.TextColor(cacheHitInk(rate)), s.NoWrap(true),
						)
						myui.Text([2]string{"缓存命中", "cache hit"}[lang]).Style(
							s.FontSize(12), s.TextColor(colTextTertiary),
							s.Margin(0, 0, 0.5, 0), s.NoWrap(true),
						)
					})
				}
			})
			if u.Calls > 0 {
				myui.Text(fmt.Sprintf([2]string{"%d 次模型调用", "%d model calls"}[lang], u.Calls)).Style(
					s.FontSize(12.5), s.FontFeatures("tnum"), s.TextColor(colTextTertiary),
					s.Margin(-4, 0, 0, 0),
				)
			}
			if u.Tokens.HasBreakdown() {
				renderTokenBreakdownBar(u.Tokens, 7)
			}
		})

		// Quiet recessed breakdown ledger
		if u.Tokens.HasBreakdown() {
			type kv struct {
				label string
				val   *int64
				col   s.Color
			}
			all := []kv{
				{usageLabelInput[lang], u.Tokens.Input, colUsageInput},
				{usageLabelCacheRead[lang], u.Tokens.CacheRead, colUsageCacheRead},
				{usageLabelCacheWrite[lang], u.Tokens.CacheWrite, colUsageCacheWrite},
				{usageLabelOutput[lang], u.Tokens.Output, colUsageOutput},
				{usageLabelReasoning[lang], u.Tokens.Reasoning, colUsageReasoning},
			}
			var rows []kv
			for _, item := range all {
				if item.val != nil {
					rows = append(rows, item)
				}
			}
			if len(rows) > 0 {
				myui.Column().Style(
					s.Width(s.Fill), s.Radius(rheaRadiusPopover), s.Overflow(s.Clip),
					s.Background(colCanvasSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
					s.Padding(3, 0),
				).Children(func() {
					for i, item := range rows {
						if i > 0 {
							renderInsetUsageDivider(14)
						}
						share := formatSharePercent(*item.val, shareTotal)
						myui.Row().Style(
							s.Width(s.Fill), s.MinHeight(36), s.Padding(7, 14),
							s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10),
						).Children(func() {
							myui.Row().Style(s.Align(s.Center), s.Gap(9), s.MinWidth(0)).Children(func() {
								renderBreakdownSwatch(item.col, 7)
								myui.Text(item.label).Style(s.FontSize(13.5), s.TextColor(colTextSecondary))
							})
							myui.Row().Style(s.Align(s.Center), s.Gap(12), s.NoShrink(true)).Children(func() {
								myui.Text(groupedTokens(*item.val)).Style(
									s.FontSize(13.5), s.FontWeight(s.Medium), s.FontFeatures("tnum"),
									s.TextColor(s.Palette.Text), s.NoWrap(true),
								)
								if shareTotal > 0 {
									myui.Row().Style(s.Width(36), s.Justify(s.End), s.NoShrink(true)).Children(func() {
										if share != "" {
											myui.Text(share).Style(
												s.FontSize(12), s.FontFeatures("tnum"),
												s.TextColor(colTextTertiary), s.NoWrap(true),
											)
										}
									})
								}
							})
						})
					}
				})
			}
		}

		// Model split block
		if len(u.Models) > 0 {
			var modelSum int64
			for _, m := range u.Models {
				if mt, ok := m.Tokens.TotalTokens(); ok && mt > 0 {
					modelSum += mt
				}
			}
			multi := len(u.Models) > 1
			myui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				myui.Text(turnUsageModelSplit[lang]).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextTertiary), s.Padding(0, 4))
				myui.Column().Style(
					s.Width(s.Fill), s.Radius(rheaRadiusPopover), s.Overflow(s.Clip),
					s.Background(colCanvasSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
				).Children(func() {
					for i, m := range u.Models {
						if i > 0 {
							renderInsetUsageDivider(14)
						}
						toks, hasToks := m.Tokens.TotalTokens()
						roleLabel := formatModelRoleLabel(m.Role, lang)
						share := ""
						if multi && hasToks {
							share = formatSharePercent(toks, modelSum)
						}
						myui.Row().Style(
							s.Width(s.Fill), s.MinHeight(46), s.Padding(9, 14),
							s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10),
						).Children(func() {
							myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1.5)).Children(func() {
								myui.Text(m.Model).Style(
									s.FontSize(13.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text),
									s.MaxLines(1), s.MinWidth(0),
								)
								if roleLabel != "" {
									myui.Text(roleLabel).Style(s.FontSize(12), s.TextColor(colTextTertiary))
								}
							})
							myui.Row().Style(s.Align(s.Center), s.Gap(12), s.NoShrink(true)).Children(func() {
								if hasToks {
									myui.Text(formatCompactTokens(toks)).Style(
										s.FontSize(13.5), s.FontWeight(s.Medium), s.FontFeatures("tnum"),
										s.TextColor(s.Palette.Text), s.NoWrap(true),
									)
								}
								if multi && modelSum > 0 {
									myui.Row().Style(s.Width(36), s.Justify(s.End), s.NoShrink(true)).Children(func() {
										if share != "" {
											myui.Text(share).Style(
												s.FontSize(12), s.FontFeatures("tnum"),
												s.TextColor(colTextTertiary), s.NoWrap(true),
											)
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
