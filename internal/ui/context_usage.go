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

var contextHeading = [2]string{"上下文窗口", "Context window"}

func groupedTokens(n int64) string {
	digits := strconv.FormatInt(n, 10)
	for i := len(digits) - 3; i > 0; i -= 3 {
		digits = digits[:i] + "," + digits[i:]
	}
	return digits
}

func contextLines(u protocol.ContextUsage, lang Lang) (string, string) {
	switch {
	case !u.Valid():
		return [2]string{"此智能体尚未报告上下文用量", "Context usage not reported by this agent yet"}[lang], ""
	case u.Tokens == nil:
		return fmt.Sprintf([2]string{"容量 %s tokens", "%s token capacity"}[lang], groupedTokens(u.Window)), [2]string{"正在等待上下文用量", "Waiting for context usage"}[lang]
	case u.Window == 0:
		return fmt.Sprintf([2]string{"已用 %s tokens", "%s tokens used"}[lang], groupedTokens(*u.Tokens)), [2]string{"未报告上下文上限", "Context limit not reported"}[lang]
	default:
		return groupedTokens(*u.Tokens) + " / " + groupedTokens(u.Window) + " tokens", fmt.Sprintf([2]string{"剩余 %s tokens", "%s tokens remaining"}[lang], groupedTokens(max(0, u.Window-*u.Tokens)))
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
		return x.Window == y.Window && (x.Tokens == y.Tokens || x.Tokens != nil && y.Tokens != nil && *x.Tokens == *y.Tokens)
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
	anchor := myui.Row().Style(s.Width(pickerDimension(26, mobileTouchTarget)), s.Height(pickerDimension(26, mobileTouchTarget)), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Radius(rheaRadiusControl), s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed))).Focusable().Role(myui.RoleButton).Label(func() string { return contextHeading[a.lang.Get()] }).OnHover(hover).OnClick(func() {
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
			myui.Box().Style(s.Width(12), s.Height(12), s.Rotate(-90)).DrawOver(func(p *myui.Painter, r myui.Rect) {
				var ring myui.Path
				ring.Circle(r.X+6, r.Y+6, 5.25)
				p.StrokePath(&ring, 1.5, colHairlineFirm)
				if f > 0 {
					p.StrokePath(ring.Trim(0, float32(f)).Cap(myui.RoundCap), 1.5, contextInk(f))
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
			}).Style(menuSurface(), s.Width(248), s.Padding(10, 12), s.Gap(8), popoverMotionFor(myui.SideTop))
			myui.Dynamic(func() {
				lang, u := a.lang.Get(), usage.Get()
				primary, secondary := contextLines(u, lang)
				known := u.Valid() && u.Tokens != nil && u.Window > 0
				f := contextFraction(u)
				myui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
					myui.Text(contextHeading[lang]).Style(s.Grow(1), s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
					if known {
						myui.Text(fmt.Sprintf("%d%%", int(math.Round(f*100)))).Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(contextInk(f)))
					}
				})
				if known {
					myui.Row().Style(s.Width(s.Fill), s.Height(3), s.Radius(2), s.Background(colRowSelected)).Children(func() {
						myui.Box().Style(s.Width(s.Percent(float32(f*100))), s.Height(3), s.Radius(2), s.Background(contextInk(f)))
					})
				}
				myui.Column().Style(s.Gap(3), s.Width(s.Fill)).Children(func() {
					myui.Text(primary).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
					if secondary != "" {
						myui.Text(secondary).Style(s.FontSize(12), s.TextColor(colTextSecondary))
					}
				})
			})
		})
	})
}
