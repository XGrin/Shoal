package ui

import (
	"time"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

const awayReturnThreshold = 7 * 24 * time.Hour

type sessionGreeting struct {
	Title    string
	Subtitle string
}

type greetingPeriod int

const (
	greetingLateNight greetingPeriod = iota
	greetingMorning
	greetingAfternoon
	greetingEvening
)

func classifyGreetingPeriod(hour int) greetingPeriod {
	switch {
	case hour >= 5 && hour < 12:
		return greetingMorning
	case hour >= 12 && hour < 18:
		return greetingAfternoon
	case hour >= 18 && hour < 23:
		return greetingEvening
	default:
		return greetingLateNight
	}
}

// latestSessionActivityAt finds the most recent activity timestamp across all
// cached top-level sessions on every host, ignoring subagents and side chats.
func latestSessionActivityAt(sessionsByH map[string][]client.Session) time.Time {
	var latest time.Time
	for _, list := range sessionsByH {
		for _, sess := range list {
			if sess.ParentSessionID != "" || sess.SideParentSessionID != "" {
				continue
			}
			t := sess.UpdatedAt
			if t.IsZero() {
				t = sess.CreatedAt
			}
			if t.After(latest) {
				latest = t
			}
		}
	}
	return latest
}

// newSessionGreeting derives a concise, restrained local-time greeting and
// subtle prompt for the empty new-session canvas without any network calls.
func newSessionGreeting(now, lastActivityAt time.Time, lang Lang) sessionGreeting {
	if !lastActivityAt.IsZero() && now.Sub(lastActivityAt) >= awayReturnThreshold {
		if lang == LangEN {
			return sessionGreeting{
				Title:    "Welcome back",
				Subtitle: "Where shall we pick up?",
			}
		}
		return sessionGreeting{
			Title:    "好久不见",
			Subtitle: "想从哪儿继续？",
		}
	}

	period := classifyGreetingPeriod(now.Hour())
	weekday := now.Weekday()

	var title string
	switch period {
	case greetingMorning:
		title = [2]string{"早上好", "Good morning"}[lang]
	case greetingAfternoon:
		title = [2]string{"下午好", "Good afternoon"}[lang]
	case greetingEvening:
		title = [2]string{"晚上好", "Good evening"}[lang]
	default:
		title = [2]string{"夜深了", "Late night"}[lang]
	}

	var subtitle string
	switch {
	case weekday == time.Friday && period != greetingMorning:
		subtitle = [2]string{"周五了，收个尾", "Friday already — wrap things up"}[lang]
	case weekday == time.Saturday || weekday == time.Sunday:
		if period == greetingLateNight {
			subtitle = [2]string{"周末夜深了，早点休息", "Late weekend night — keep it light"}[lang]
		} else {
			subtitle = [2]string{"周末愉快，想做点什么？", "Happy weekend — what's on your mind?"}[lang]
		}
	case weekday == time.Monday && period == greetingMorning:
		subtitle = [2]string{"新的一周，从哪儿开始？", "New week — where shall we start?"}[lang]
	default:
		switch period {
		case greetingMorning:
			subtitle = [2]string{"今天从哪儿开始？", "Where shall we start today?"}[lang]
		case greetingAfternoon:
			subtitle = [2]string{"下午想推进点什么？", "What would you like to work on?"}[lang]
		case greetingEvening:
			subtitle = [2]string{"今晚想推进点什么？", "What's on the list tonight?"}[lang]
		default:
			subtitle = [2]string{"忙完这一段就早点休息", "Wrap this up and get some rest"}[lang]
		}
	}

	return sessionGreeting{
		Title:    title,
		Subtitle: subtitle,
	}
}

func (a *App) now() time.Time {
	if a.nowFunc != nil {
		return a.nowFunc()
	}
	if shell := a.shellApp(); shell != nil && shell.nowFunc != nil {
		return shell.nowFunc()
	}
	return time.Now()
}

func (a *App) isSideChat() bool {
	return a.lane != nil && a.lane.panel != nil
}

// newSessionGreetingView renders the centered time-aware greeting header above
// the new-session composer. It subscribes to cached session timestamps and
// language inside a local Memo so background session updates never remount the
// composer or disturb text focus and IME composition.
func (a *App) newSessionGreetingView(mode layoutMode, compact, hideSubtitle func() bool) {
	padX := float32(28)
	titleSize := float32(22)
	if mode == layoutMobile {
		padX = 14
		titleSize = 20
	}
	greeting := myui.NewMemo(func() sessionGreeting {
		lastAt := latestSessionActivityAt(a.sessionsByH.Get())
		return newSessionGreeting(a.now(), lastAt, a.lang.Get())
	})

	myui.Column().Style(
		s.Width(s.Fill),
		s.MaxWidth(a.conversationMaxWidth),
		s.Padding(0, padX),
		s.Align(s.Center),
		s.NoShrink(true),
		s.Dynamic(func() s.Attr {
			if compact() {
				return s.Gap(4)
			}
			return s.Gap(5)
		}),
	).Children(func() {
		myui.Text(func() string {
			return greeting.Get().Title
		}).Role(myui.RoleHeading).Level(1).Style(
			s.FontSize(titleSize),
			s.FontWeight(s.Semibold),
			s.TextColor(s.Palette.Text),
			s.TextAlign(s.Center),
		)
		myui.Show(func() bool {
			return !hideSubtitle() && greeting.Get().Subtitle != ""
		}, func() {
			myui.Text(func() string {
				return greeting.Get().Subtitle
			}).Style(
				s.FontSize(13.5),
				s.FontWeight(s.Regular),
				s.TextColor(colTextTertiary),
				s.TextAlign(s.Center),
			)
		})
	})
}
