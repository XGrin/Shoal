package ui

import (
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

var (
	contextHeading         = [2]string{"上下文窗口", "Context window"}
	contextLastCallHeading = [2]string{"最近一次调用", "Last call"}
	contextDefsHeading     = [2]string{"可加载定义估算", "Loadable definitions est."}
	usageLabelInput        = [2]string{"非缓存输入", "Non-cached input"}
	usageLabelCacheRead    = [2]string{"缓存读取", "Cache read"}
	usageLabelCacheWrite   = [2]string{"缓存写入", "Cache write"}
	usageLabelOutput       = [2]string{"输出", "Output"}
	usageLabelReasoning    = [2]string{"推理", "Reasoning"}
	usageRetryUnknownCopy  = [2]string{"正在等待模型重试", "Waiting for model retry"}
)

func groupedTokens(n int64) string {
	digits := strconv.FormatInt(n, 10)
	for i := len(digits) - 3; i > 0; i -= 3 {
		digits = digits[:i] + "," + digits[i:]
	}
	return digits
}

func formatSharePercent(part, total int64) string {
	if total <= 0 || part <= 0 {
		return ""
	}
	pct := float64(part) * 100 / float64(total)
	if pct < 0.5 {
		return "<1%"
	}
	return fmt.Sprintf("%d%%", int(math.Round(pct)))
}

func breakdownTotalForShare(b protocol.TokenBreakdown) int64 {
	if total, ok := b.TotalTokens(); ok && total > 0 {
		return total
	}
	return ptrInt64Val(b.Input) + ptrInt64Val(b.CacheRead) + ptrInt64Val(b.CacheWrite) + ptrInt64Val(b.Output) + ptrInt64Val(b.Reasoning)
}

func contextLines(u protocol.ContextUsage, lang Lang) (string, string) {
	switch {
	case !u.Valid():
		return [2]string{"此智能体尚未报告上下文用量", "Context usage not reported by this agent yet"}[lang], ""
	case u.Tokens == nil:
		return fmt.Sprintf([2]string{"容量 %s Token", "%s Token capacity"}[lang], groupedTokens(u.Window)), [2]string{"正在等待上下文用量", "Waiting for context usage"}[lang]
	case u.Window == 0:
		return fmt.Sprintf([2]string{"已用 %s Token", "%s Token used"}[lang], groupedTokens(*u.Tokens)), [2]string{"未报告上下文上限", "Context limit not reported"}[lang]
	default:
		return groupedTokens(*u.Tokens) + " / " + groupedTokens(u.Window) + " Token", fmt.Sprintf([2]string{"剩余 %s Token", "%s Token remaining"}[lang], groupedTokens(max(0, u.Window-*u.Tokens)))
	}
}

func contextRetryBannerText(u protocol.ContextUsage, lang Lang) string {
	if u.Valid() && u.Tokens != nil && u.Window > 0 {
		pct := int(math.Round(contextFraction(u) * 100))
		return fmt.Sprintf([2]string{"上次读取的 %d%%，正在重试", "Last read %d%%, retrying"}[lang], pct)
	}
	return usageRetryUnknownCopy[lang]
}

func contextDefinitionsSubtitle(d protocol.DefinitionsEstimate, lang Lang) string {
	switch {
	case d.SkillCount > 0 && d.MCPServerCount > 0:
		return fmt.Sprintf([2]string{"技能目录 · %d 个 MCP 服务", "Skills catalog · %d MCP servers"}[lang], d.MCPServerCount)
	case d.SkillCount > 0:
		return fmt.Sprintf([2]string{"技能目录（%d 项）", "Skills catalog (%d)"}[lang], d.SkillCount)
	case d.MCPServerCount > 0:
		return fmt.Sprintf([2]string{"%d 个 MCP 服务", "%d MCP servers"}[lang], d.MCPServerCount)
	default:
		return ""
	}
}

func contextFraction(u protocol.ContextUsage) float64 {
	if u.Tokens == nil || u.Window <= 0 || *u.Tokens < 0 {
		return 0
	}
	return min(1, float64(*u.Tokens)/float64(u.Window))
}

func contextInk(f float64) s.Color {
	if f >= .9 {
		return s.Palette.Danger
	}
	if f >= .75 {
		return s.Palette.Warning
	}
	return colTextSecondary
}

func cacheHitInk(rate float64) s.Color {
	if rate > 0 {
		return colUsageCacheRead
	}
	return colTextSecondary
}

// contextCard is how the context meter's card shows: by the pointer
// resting on the meter, which closes as the pointer leaves, or by a click,
// which keeps it open until it is dismissed.
type contextCard uint8

const (
	contextCardClosed contextCard = iota
	contextCardHovered
	contextCardPinned
)

const (
	contextCardOpenDelay  = 150 * time.Millisecond
	contextCardCloseDelay = 200 * time.Millisecond
)

func (a *App) contextMeter() {
	usage := myui.NewMemoFunc(func() protocol.ContextUsage {
		sess := a.activeSess.Get()
		if sess.ID == "" || sess.Key() != a.activeKey.Get() || string(sess.Provider) != a.provider.Get() || (sess.Model != "" && sess.Model != a.model.Get()) {
			return protocol.ContextUsage{}
		}
		return sess.Usage
	}, func(x, y protocol.ContextUsage) bool {
		return x.Equal(y)
	})
	retrying := myui.NewMemo(func() bool {
		sess := a.activeSess.Get()
		if sess.ID == "" || sess.Key() != a.activeKey.Get() {
			return false
		}
		return sess.ModelRetry != nil && sess.ModelRetry.Active
	})
	card := myui.NewSignal(contextCardClosed)
	ctx := myui.Current()
	var cancel func()
	var anchorHovered, panelHovered bool
	stopTimer := func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
	}
	hide := func() {
		stopTimer()
		panelHovered = false
		card.Set(contextCardClosed)
	}
	scheduleClose := func() {
		stopTimer()
		if card.Peek() != contextCardHovered || anchorHovered || panelHovered {
			return
		}
		cancel = ctx.After(contextCardCloseDelay, func() {
			if card.Peek() == contextCardHovered && !anchorHovered && !panelHovered {
				card.Set(contextCardClosed)
			}
		})
	}
	myui.OnCleanup(stopTimer)
	myui.Watch(a.activeKey.Get, func(_, _ client.SessionKey) { hide() })
	// A finger lifts right after its tap's click, ending hover: a card a
	// click opened stays, and a click on a hovered one keeps it open.
	// Moving the pointer from the trigger onto the card keeps it open (WCAG 1.4.13).
	hover := func(inside bool) {
		anchorHovered = inside
		if card.Peek() == contextCardPinned {
			return
		}
		stopTimer()
		if inside {
			if card.Peek() == contextCardClosed {
				cancel = ctx.After(contextCardOpenDelay, func() {
					if anchorHovered && card.Peek() == contextCardClosed {
						card.Set(contextCardHovered)
					}
				})
			}
			return
		}
		if card.Peek() == contextCardHovered {
			scheduleClose()
		}
	}
	anchor := myui.Row().Style(
		s.Width(pickerDimension(26, mobileTouchTarget)),
		s.Height(pickerDimension(26, mobileTouchTarget)),
		s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
		s.Radius(rheaRadiusControl),
		s.Hover(s.Background(colRowHover)),
		s.Pressed(s.Background(colBarPressed)),
	).Focusable().Role(myui.RoleButton).Label(func() string { return contextHeading[a.lang.Get()] }).OnHover(hover).OnClick(func() {
		stopTimer()
		if card.Peek() == contextCardPinned {
			card.Set(contextCardClosed)
		} else {
			card.Set(contextCardPinned)
		}
	}).OnFocus(func(f bool) {
		if !f {
			hide()
		}
	})
	anchor.Children(func() {
		myui.Dynamic(func() {
			f := contextFraction(usage.Get())
			isRetry := retrying.Get()
			myui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).DrawOver(func(p *myui.Painter, r myui.Rect) {
				center := r.Center()
				var ring myui.Path
				ring.Circle(center.X, center.Y, 5.25)
				p.StrokePath(&ring, 1.5, colHairlineFirm)
				if f > 0 {
					ink := contextInk(f)
					if isRetry && f < .9 {
						ink = s.Palette.Warning
					}
					// Circle starts at three o'clock. Start at noon without rotating the element.
					const start = .75
					ring.Cap(myui.RoundCap)
					p.StrokePath(ring.Trim(start, start+float32(f)), 1.5, ink)
					// Trim clamps at 1, so wrap the remainder to the start of the path.
					if rest := float32(f) - (1 - start); rest > 0 {
						p.StrokePath(ring.Trim(0, rest), 1.5, ink)
					}
				}
			})
		})
	})
	myui.Show(func() bool { return card.Get() != contextCardClosed }, func() {
		myui.Shortcut(0, myui.KeyEscape, hide)
		myui.AttachTo(anchor, myui.Placement{Side: myui.SideTop, Align: s.End, Offset: 8, EdgeMargin: 8}, func(panel myui.Element) {
			myui.OnCleanup(func() { panelHovered = false })
			panel.KeepFocus().OnHover(func(inside bool) {
				panelHovered = inside
				if card.Peek() == contextCardPinned {
					return
				}
				if inside {
					stopTimer()
				} else {
					scheduleClose()
				}
			}).Style(menuSurface(), s.Padding(0), s.Gap(0), popoverMotionFor(myui.SideTop))
			myui.Dynamic(func() {
				lang, u, isRetry := a.lang.Get(), usage.Get(), retrying.Get()
				primary, secondary := contextLines(u, lang)
				known := u.Valid() && u.Tokens != nil && u.Window > 0
				hasLastCall := u.LastCall != nil && u.LastCall.HasBreakdown()
				hasDefs := u.Definitions != nil && u.Definitions.EstimatedTokens > 0
				f := contextFraction(u)

				popWidth := float32(256)
				if known || hasLastCall || hasDefs || isRetry {
					popWidth = 300
				}

				myui.Column().Style(
					s.Width(popWidth), s.Radius(rheaRadiusPopover-1), s.Overflow(s.Clip),
				).Children(func() {
					if isRetry {
						myui.Row().Style(
							s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7),
							s.Padding(8, 16),
							s.Background(colWarnWash),
							s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Warning.Alpha(0.18)),
						).Children(func() {
							glyph(icRefresh, 12.5, s.Palette.Warning)
							myui.Text(contextRetryBannerText(u, lang)).Style(
								s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Warning),
								s.FontFeatures("tnum"), s.MinWidth(0), s.Shrink(1),
							)
						})
					}

					myui.Column().Style(s.Width(s.Fill), s.Padding(14, 16, 13, 16), s.Gap(9)).Children(func() {
						if known {
							myui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
								myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
									myui.Text(contextHeading[lang]).Style(s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
									if secondary != "" {
										myui.Text(secondary).Style(s.FontSize(11.5), s.TextColor(colTextTertiary), s.FontFeatures("tnum"), s.NoWrap(true))
									}
								})
								myui.Row().Style(s.Width(s.Fill), s.Align(s.End), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
									pctCol := s.Palette.Text
									if f >= .75 {
										pctCol = contextInk(f)
									}
									myui.Text(fmt.Sprintf("%d%%", int(math.Round(f*100)))).Style(
										s.FontSize(22), s.FontWeight(s.Semibold), s.LetterSpacing(-0.5),
										s.FontFeatures("tnum"), s.TextColor(pctCol), s.NoWrap(true),
									)
									myui.Text(primary).Style(
										s.FontSize(11.5), s.FontWeight(s.Medium), s.FontFeatures("tnum"),
										s.TextColor(colTextSecondary), s.Margin(0, 0, 2, 0), s.NoWrap(true),
									)
								})
							})
							barCol := contextInk(f)
							if f < .75 {
								barCol = colUsageInput
							}
							myui.Box().Style(s.Width(s.Fill), s.Height(5), s.Radius(2.5)).Draw(func(p *myui.Painter, r myui.Rect) {
								p.Clip(r, 2.5, func() {
									p.Fill(r, colSurfaceSubtle, 0)
									w := r.W * float32(f)
									if w > 0 {
										p.Fill(myui.Rect{X: r.X, Y: r.Y, W: w, H: r.H}, barCol, 0)
									}
								})
							})
						} else {
							myui.Text(contextHeading[lang]).Style(s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
							myui.Column().Style(s.Gap(3), s.Width(s.Fill)).Children(func() {
								myui.Text(primary).Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.FontFeatures("tnum"), s.TextColor(s.Palette.Text))
								if secondary != "" {
									myui.Text(secondary).Style(s.FontSize(11.5), s.FontFeatures("tnum"), s.TextColor(colTextSecondary))
								}
							})
						}
					})

					if hasLastCall {
						renderUsageDivider()
						renderContextLastCallSection(*u.LastCall, lang)
					}

					if hasDefs {
						renderContextDefinitionsFooter(*u.Definitions, lang)
					}
				})
			})
		})
	})
}

func renderUsageDivider() {
	myui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(colHairline))
}

func renderInsetUsageDivider(inset float32) {
	myui.Row().Style(s.Width(s.Fill), s.Padding(0, inset)).Children(func() {
		myui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(colHairline))
	})
}

func renderBreakdownSwatch(col s.Color, size float32) {
	myui.Box().Style(s.Width(size), s.Height(size), s.Radius(2), s.Background(col), s.NoShrink(true))
}

func renderContextLastCallSection(b protocol.TokenBreakdown, lang Lang) {
	total := breakdownTotalForShare(b)
	myui.Column().Style(s.Width(s.Fill), s.Padding(12, 16, 13, 16), s.Gap(8)).Children(func() {
		myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
			myui.Text(contextLastCallHeading[lang]).Style(s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
			if rate, ok := b.CacheHitRate(); ok {
				pct := int(math.Round(rate * 100))
				hitLabel := fmt.Sprintf([2]string{"缓存命中 %d%%", "Cache hit %d%%"}[lang], pct)
				myui.Text(hitLabel).Style(
					s.FontSize(11.5), s.FontWeight(s.Medium), s.FontFeatures("tnum"),
					s.TextColor(cacheHitInk(rate)), s.NoWrap(true),
				)
			}
		})
		renderTokenBreakdownBar(b, 4.5)
		myui.Column().Style(s.Width(s.Fill), s.Gap(5.5)).Children(func() {
			renderDesktopBreakdownRow(usageLabelInput[lang], b.Input, total, colUsageInput)
			renderDesktopBreakdownRow(usageLabelCacheRead[lang], b.CacheRead, total, colUsageCacheRead)
			renderDesktopBreakdownRow(usageLabelCacheWrite[lang], b.CacheWrite, total, colUsageCacheWrite)
			renderDesktopBreakdownRow(usageLabelOutput[lang], b.Output, total, colUsageOutput)
			renderDesktopBreakdownRow(usageLabelReasoning[lang], b.Reasoning, total, colUsageReasoning)
		})
	})
}

func renderDesktopBreakdownRow(label string, val *int64, total int64, dotCol s.Color) {
	if val == nil {
		return
	}
	share := formatSharePercent(*val, total)
	myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
		myui.Row().Style(s.Align(s.Center), s.Gap(8), s.MinWidth(0)).Children(func() {
			renderBreakdownSwatch(dotCol, 6)
			myui.Text(label).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.NoShrink(true))
		})
		myui.Row().Style(s.Align(s.Center), s.Gap(10), s.NoShrink(true)).Children(func() {
			myui.Text(groupedTokens(*val)).Style(
				s.FontSize(12), s.FontWeight(s.Medium), s.FontFeatures("tnum"),
				s.TextColor(s.Palette.Text), s.NoWrap(true),
			)
			if total > 0 {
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

func renderContextDefinitionsFooter(d protocol.DefinitionsEstimate, lang Lang) {
	sub := contextDefinitionsSubtitle(d, lang)
	myui.Row().Style(
		s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10),
		s.Padding(10, 16, 11, 16),
		s.Background(colCanvasSubtle),
		s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
	).Children(func() {
		myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1.5)).Children(func() {
			myui.Text(contextDefsHeading[lang]).Style(s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
			if sub != "" {
				myui.Text(sub).Style(s.FontSize(11), s.TextColor(colTextTertiary), s.MaxLines(1), s.MinWidth(0))
			}
		})
		myui.Text("~"+formatCompactTokens(d.EstimatedTokens)+" Token").Style(
			s.FontSize(12), s.FontWeight(s.Medium), s.FontFeatures("tnum"),
			s.TextColor(s.Palette.Text), s.NoWrap(true), s.NoShrink(true),
		)
	})
}
