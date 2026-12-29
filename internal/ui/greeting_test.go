package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	myui "github.com/egoist/mygo/ui"
)

func TestNewSessionGreeting(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	recent := func(now time.Time) time.Time { return now.Add(-2 * time.Hour) }

	cases := []struct {
		name      string
		now       time.Time
		lastAt    func(time.Time) time.Time
		lang      Lang
		wantTitle string
		wantSub   string
	}{
		{
			name:      "tuesday morning zh",
			now:       time.Date(2026, 12, 29, 9, 15, 0, 0, loc),
			lastAt:    recent,
			lang:      LangZH,
			wantTitle: "早上好",
			wantSub:   "今天从哪儿开始？",
		},
		{
			name:      "tuesday morning en",
			now:       time.Date(2026, 12, 29, 5, 0, 0, 0, loc),
			lastAt:    recent,
			lang:      LangEN,
			wantTitle: "Good morning",
			wantSub:   "Where shall we start today?",
		},
		{
			name:      "wednesday afternoon zh",
			now:       time.Date(2026, 12, 30, 12, 0, 0, 0, loc),
			lastAt:    recent,
			lang:      LangZH,
			wantTitle: "下午好",
			wantSub:   "下午想推进点什么？",
		},
		{
			name:      "wednesday afternoon en",
			now:       time.Date(2026, 12, 30, 17, 59, 0, 0, loc),
			lastAt:    recent,
			lang:      LangEN,
			wantTitle: "Good afternoon",
			wantSub:   "What would you like to work on?",
		},
		{
			name:      "thursday evening zh",
			now:       time.Date(2026, 12, 31, 18, 0, 0, 0, loc),
			lastAt:    recent,
			lang:      LangZH,
			wantTitle: "晚上好",
			wantSub:   "今晚想推进点什么？",
		},
		{
			name:      "thursday evening en",
			now:       time.Date(2026, 12, 31, 22, 59, 0, 0, loc),
			lastAt:    recent,
			lang:      LangEN,
			wantTitle: "Good evening",
			wantSub:   "What's on the list tonight?",
		},
		{
			name:      "wednesday late night 23 zh",
			now:       time.Date(2026, 12, 30, 23, 10, 0, 0, loc),
			lastAt:    recent,
			lang:      LangZH,
			wantTitle: "夜深了",
			wantSub:   "忙完这一段就早点休息",
		},
		{
			name:      "wednesday late night 04 en",
			now:       time.Date(2026, 12, 30, 4, 59, 0, 0, loc),
			lastAt:    recent,
			lang:      LangEN,
			wantTitle: "Late night",
			wantSub:   "Wrap this up and get some rest",
		},
		{
			name:      "monday morning zh",
			now:       time.Date(2026, 12, 28, 9, 0, 0, 0, loc),
			lastAt:    recent,
			lang:      LangZH,
			wantTitle: "早上好",
			wantSub:   "新的一周，从哪儿开始？",
		},
		{
			name:      "monday morning en",
			now:       time.Date(2026, 12, 28, 11, 59, 0, 0, loc),
			lastAt:    recent,
			lang:      LangEN,
			wantTitle: "Good morning",
			wantSub:   "New week — where shall we start?",
		},
		{
			name:      "monday afternoon uses normal afternoon prompt",
			now:       time.Date(2026, 12, 28, 15, 0, 0, 0, loc),
			lastAt:    recent,
			lang:      LangZH,
			wantTitle: "下午好",
			wantSub:   "下午想推进点什么？",
		},
		{
			name:      "friday morning stays start prompt",
			now:       time.Date(2027, 1, 1, 9, 30, 0, 0, loc),
			lastAt:    recent,
			lang:      LangZH,
			wantTitle: "早上好",
			wantSub:   "今天从哪儿开始？",
		},
		{
			name:      "friday late night zh",
			now:       time.Date(2027, 1, 1, 23, 30, 0, 0, loc),
			lastAt:    recent,
			lang:      LangZH,
			wantTitle: "夜深了",
			wantSub:   "周五了，收个尾",
		},
		{
			name:      "friday afternoon en",
			now:       time.Date(2027, 1, 1, 16, 0, 0, 0, loc),
			lastAt:    recent,
			lang:      LangEN,
			wantTitle: "Good afternoon",
			wantSub:   "Friday already — wrap things up",
		},
		{
			name:      "saturday afternoon zh",
			now:       time.Date(2027, 1, 2, 14, 0, 0, 0, loc),
			lastAt:    recent,
			lang:      LangZH,
			wantTitle: "下午好",
			wantSub:   "周末愉快，想做点什么？",
		},
		{
			name:      "sunday late night en",
			now:       time.Date(2027, 1, 3, 1, 20, 0, 0, loc),
			lastAt:    recent,
			lang:      LangEN,
			wantTitle: "Late night",
			wantSub:   "Late weekend night — keep it light",
		},
		{
			name:      "away return exact threshold zh",
			now:       time.Date(2026, 12, 29, 9, 0, 0, 0, loc),
			lastAt:    func(now time.Time) time.Time { return now.Add(-awayReturnThreshold) },
			lang:      LangZH,
			wantTitle: "好久不见",
			wantSub:   "想从哪儿继续？",
		},
		{
			name:      "away return over threshold en",
			now:       time.Date(2026, 12, 29, 23, 30, 0, 0, loc),
			lastAt:    func(now time.Time) time.Time { return now.Add(-14 * 24 * time.Hour) },
			lang:      LangEN,
			wantTitle: "Welcome back",
			wantSub:   "Where shall we pick up?",
		},
		{
			name:      "just under away threshold uses normal greeting",
			now:       time.Date(2026, 12, 29, 9, 0, 0, 0, loc),
			lastAt:    func(now time.Time) time.Time { return now.Add(-(awayReturnThreshold - time.Minute)) },
			lang:      LangZH,
			wantTitle: "早上好",
			wantSub:   "今天从哪儿开始？",
		},
		{
			name:      "zero lastActivityAt uses normal greeting",
			now:       time.Date(2026, 12, 29, 9, 0, 0, 0, loc),
			lastAt:    func(time.Time) time.Time { return time.Time{} },
			lang:      LangZH,
			wantTitle: "早上好",
			wantSub:   "今天从哪儿开始？",
		},
		{
			name:      "future lastActivityAt clock skew does not trigger away return",
			now:       time.Date(2026, 12, 29, 9, 0, 0, 0, loc),
			lastAt:    func(now time.Time) time.Time { return now.Add(48 * time.Hour) },
			lang:      LangEN,
			wantTitle: "Good morning",
			wantSub:   "Where shall we start today?",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := newSessionGreeting(tc.now, tc.lastAt(tc.now), tc.lang)
			if got.Title != tc.wantTitle || got.Subtitle != tc.wantSub {
				t.Fatalf("newSessionGreeting() = %+v, want {%q, %q}", got, tc.wantTitle, tc.wantSub)
			}
		})
	}
}

func TestLatestSessionActivityAt(t *testing.T) {
	base := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)

	if got := latestSessionActivityAt(nil); !got.IsZero() {
		t.Fatalf("empty map returned %v, want zero", got)
	}

	byH := map[string][]client.Session{
		"mac": {
			{ID: "s1", CreatedAt: base.Add(2 * time.Hour)},
			{ID: "sub1", ParentSessionID: "s1", UpdatedAt: base.Add(99 * time.Hour)},
			{ID: "side1", SideParentSessionID: "s1", UpdatedAt: base.Add(100 * time.Hour)},
		},
		"nas": {
			{ID: "s2", CreatedAt: base, UpdatedAt: base.Add(5 * time.Hour)},
		},
	}
	got := latestSessionActivityAt(byH)
	want := base.Add(5 * time.Hour)
	if !got.Equal(want) {
		t.Fatalf("latestSessionActivityAt() = %v, want %v", got, want)
	}
}

func TestNewSessionGreetingDesktopReactiveAndAccessibility(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 29, 9, 30, 0, 0, loc) // Tuesday morning

	mc := client.NewMockClient(client.MockOptions{})
	app := NewApp(mc, Options{Lang: LangZH, Theme: ThemeLight})
	app.nowFunc = func() time.Time { return now }
	app.sessionsByH.Set(map[string][]client.Session{
		"local-mac": {{ID: "recent", HostID: "local-mac", WorkspaceID: "ws-shoal", UpdatedAt: now.Add(-time.Hour)}},
	})
	app.createSession("local-mac", "ws-shoal", false)

	tt := newUITester(t, app.View, 1240, 800)
	defer tt.Close()
	settleFrames(tt)

	heading, ok := tt.AccessByRole(myui.RoleHeading, "早上好")
	if !ok || heading.Level != 1 {
		t.Fatalf("expected level-1 RoleHeading %q, got ok=%v info=%+v texts=%v", "早上好", ok, heading, tt.Texts())
	}
	if !tt.HasText("今天从哪儿开始？") {
		t.Fatalf("missing morning subtitle in %v", tt.Texts())
	}

	titleRect, ok := tt.Find("早上好")
	if !ok {
		t.Fatal("missing greeting title rect")
	}
	subRect, ok := tt.Find("今天从哪儿开始？")
	if !ok {
		t.Fatal("missing greeting subtitle rect")
	}
	composerRect, ok := tt.Find("Message composer")
	if !ok {
		t.Fatal("missing message composer rect")
	}
	if titleRect.Y+titleRect.H > subRect.Y || subRect.Y+subRect.H > composerRect.Y {
		t.Fatalf("expected greeting stacked above composer: title=%+v sub=%+v composer=%+v", titleRect, subRect, composerRect)
	}
	titleCenterX := titleRect.X + titleRect.W/2
	composerCenterX := composerRect.X + composerRect.W/2
	if diff := titleCenterX - composerCenterX; diff < -8 || diff > 8 {
		t.Fatalf("expected greeting horizontally centered over composer: titleCenter=%.1f composerCenter=%.1f", titleCenterX, composerCenterX)
	}

	// Background session updates that do not change the greeting must not disturb composer focus.
	if app.composerEl == nil || !app.composerEl.Valid() {
		t.Fatal("expected valid composer element")
	}
	app.composerEl.Focus()
	settleFrames(tt)
	if !app.composerEl.Focused() {
		t.Fatal("composer failed to take focus")
	}
	app.sessionsByH.Set(map[string][]client.Session{
		"local-mac": {{ID: "recent", HostID: "local-mac", WorkspaceID: "ws-shoal", UpdatedAt: now.Add(-5 * time.Minute)}},
	})
	settleFrames(tt)
	if !app.composerEl.Focused() {
		t.Fatal("background session update dropped composer focus")
	}

	// Switching language updates greeting reactively without remounting composer.
	app.lang.Set(LangEN)
	settleFrames(tt)
	if !tt.HasText("Good morning") || !tt.HasText("Where shall we start today?") {
		t.Fatalf("expected English greeting after lang switch, got %v", tt.Texts())
	}

	// Updating cached sessions to an older activity timestamp transitions to welcome-back.
	app.sessionsByH.Set(map[string][]client.Session{
		"local-mac": {{ID: "old", HostID: "local-mac", WorkspaceID: "ws-shoal", UpdatedAt: now.Add(-10 * 24 * time.Hour)}},
	})
	settleFrames(tt)
	if !tt.HasText("Welcome back") || !tt.HasText("Where shall we pick up?") {
		t.Fatalf("expected welcome-back greeting after old session sync, got %v", tt.Texts())
	}

	// Dark theme renders the same greeting cleanly with no reactive violations.
	app.themeMode.Set(ThemeDark)
	app.lang.Set(LangZH)
	settleFrames(tt)
	if !tt.HasText("好久不见") || !tt.HasText("想从哪儿继续？") {
		t.Fatalf("expected Chinese welcome-back greeting in dark mode, got %v", tt.Texts())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
}

func TestNewSessionGreetingVisibilityScopes(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2027, 1, 1, 23, 30, 0, 0, loc) // Friday late night

	t.Run("zero-project quick chat shows greeting", func(t *testing.T) {
		mc := client.NewMockClient(client.MockOptions{})
		app := NewApp(mc, Options{Lang: LangZH, Theme: ThemeDark})
		app.nowFunc = func() time.Time { return now }
		app.sessionsByH.Set(map[string][]client.Session{
			"local-mac": {{ID: "recent", HostID: "local-mac", UpdatedAt: now.Add(-30 * time.Minute)}},
		})
		app.draftWithoutProject("local-mac", false)

		tt := newUITester(t, func() { app.transcriptPane(layoutDesktop) }, 960, 700)
		defer tt.Close()
		settleFrames(tt)

		if !tt.HasText("夜深了") || !tt.HasText("周五了，收个尾") {
			t.Fatalf("expected Friday late-night greeting in zero-project draft, got %v", tt.Texts())
		}
	})

	t.Run("persisted empty session omits greeting", func(t *testing.T) {
		mc := client.NewMockClient(client.MockOptions{})
		app := NewApp(mc, Options{Lang: LangZH, Theme: ThemeLight})
		app.nowFunc = func() time.Time { return now }
		app.setActiveSession(client.Session{ID: "existing-empty", HostID: "local-mac", WorkspaceID: "ws-shoal"})
		app.setTranscriptRows(nil)

		tt := newUITester(t, func() { app.transcriptPane(layoutDesktop) }, 960, 700)
		defer tt.Close()
		settleFrames(tt)

		if tt.HasText("夜深了") || tt.HasText("周五了，收个尾") {
			t.Fatalf("persisted empty session should not show new-session greeting: %v", tt.Texts())
		}
	})

	t.Run("side chat pane omits greeting", func(t *testing.T) {
		mc := client.NewMockClient(client.MockOptions{})
		shell := NewApp(mc, Options{Lang: LangZH, Theme: ThemeLight})
		shell.nowFunc = func() time.Time { return now }
		side := newConversationState(mc, Options{Lang: LangZH, Theme: ThemeLight})
		side.hosts, side.workspacesByH, side.sessionsByH = shell.hosts, shell.workspacesByH, shell.sessionsByH
		side.activeHost.Set("local-mac")
		side.draftWorkspaceID.Set("ws-shoal")
		side.lane = &conversationLane{shell: shell, panel: &workspacePanel{App: shell}}

		tt := newUITester(t, func() { side.transcriptPane(layoutDesktop) }, 420, 700)
		defer tt.Close()
		settleFrames(tt)

		if tt.HasText("夜深了") || tt.HasText("周五了，收个尾") {
			t.Fatalf("side chat should not show new-session greeting: %v", tt.Texts())
		}
	})

	t.Run("split secondary pane draft shows greeting", func(t *testing.T) {
		mc := client.NewMockClient(client.MockOptions{})
		app := NewApp(mc, Options{Lang: LangZH, Theme: ThemeLight})
		app.nowFunc = func() time.Time { return now }
		app.sessionsByH.Set(map[string][]client.Session{
			"local-mac": {{ID: "recent", HostID: "local-mac", WorkspaceID: "ws-shoal", UpdatedAt: now.Add(-time.Hour)}},
		})
		app.splitFocusedPane(client.SplitRow)
		rt := app.splitPanes[app.splitFocusedID.Peek()]
		if rt == nil || rt.app == nil {
			t.Fatal("expected secondary split pane runtime")
		}
		rt.switchSession(client.SessionKey{})

		tt := newUITester(t, app.View, 1280, 800)
		defer tt.Close()
		settleFrames(tt)

		if !tt.HasText("夜深了") || !tt.HasText("周五了，收个尾") {
			t.Fatalf("expected greeting in secondary split pane draft, got %v", tt.Texts())
		}
		if u := tt.Untracked(); len(u) > 0 {
			t.Fatalf("unexpected untracked reads: %v", u)
		}
	})
}

func TestNewSessionGreetingResponsiveAndShortViewport(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 29, 9, 0, 0, 0, loc) // Tuesday morning

	t.Run("mobile draft keeps composer above keyboard inset", func(t *testing.T) {
		mc := client.NewMockClient(client.MockOptions{})
		app := NewApp(mc, Options{Lang: LangZH, Theme: ThemeLight})
		app.nowFunc = func() time.Time { return now }
		app.sessionsByH.Set(map[string][]client.Session{
			"local-mac": {{ID: "recent", HostID: "local-mac", WorkspaceID: "ws-shoal", UpdatedAt: now.Add(-10 * time.Minute)}},
		})

		tt := newUITester(t, app.View, 390, 844)
		defer tt.Close()
		tt.SetInsets(59, 0, 34, 0)
		settleFrames(tt)

		if err := tt.Click("新建会话"); err != nil {
			t.Fatalf("open mobile draft: %v", err)
		}
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)

		if !tt.HasText("早上好") || !tt.HasText("今天从哪儿开始？") {
			t.Fatalf("missing mobile greeting on /draft: %v", tt.Texts())
		}

		// Simulate soft keyboard raising bottom inset to 336 DIP.
		tt.SetInsets(59, 0, 336, 0)
		settleFrames(tt)

		composer, ok := tt.Find("Message composer")
		if !ok {
			t.Fatal("missing composer on mobile draft with keyboard")
		}
		visibleBottom := float32(844 - 336)
		if composer.Y < 59 || composer.Y+composer.H > visibleBottom+1 {
			t.Fatalf("mobile draft composer escaped keyboard safe area [59, %.1f]: %+v", visibleBottom, composer)
		}
		if u := tt.Untracked(); len(u) > 0 {
			t.Fatalf("unexpected untracked reads: %v", u)
		}
	})

	t.Run("very short viewport hides subtitle and stays scrollable with tall draft", func(t *testing.T) {
		mc := client.NewMockClient(client.MockOptions{})
		app := NewApp(mc, Options{Lang: LangZH, Theme: ThemeLight})
		app.nowFunc = func() time.Time { return now }
		app.sessionsByH.Set(map[string][]client.Session{
			"local-mac": {{ID: "recent", HostID: "local-mac", WorkspaceID: "ws-shoal", UpdatedAt: now.Add(-10 * time.Minute)}},
		})
		app.createSession("local-mac", "ws-shoal", false)
		app.draft.Set(strings.Repeat("这是一行较长的多行草稿内容\n", 10))

		tt := newUITester(t, func() { app.transcriptPane(layoutDesktop) }, 720, 220)
		defer tt.Close()
		settleFrames(tt)

		if tt.HasText("今天从哪儿开始？") {
			t.Fatalf("expected subtitle hidden on ultra-short viewport (220 DIP): %v", tt.Texts())
		}
		title, ok := tt.Find("早上好")
		if !ok {
			t.Fatalf("expected greeting title on short viewport: %v", tt.Texts())
		}
		if title.Y < 0 {
			t.Fatalf("greeting title clipped above top of scroll container: %+v", title)
		}
		composer, ok := tt.Find("Message composer")
		if !ok {
			t.Fatal("missing composer on short viewport")
		}
		if composer.Y < title.Y {
			t.Fatalf("expected composer below greeting title: title=%+v composer=%+v", title, composer)
		}
		// Scroll down so the tall draft's composer controls can be brought cleanly into view.
		tt.Scroll(myui.Point{X: 360, Y: 110}, 0, 200)
		settleFrames(tt)
		afterComposer, ok := tt.Find("Message composer")
		if !ok {
			t.Fatal("missing composer after scrolling short viewport")
		}
		if afterComposer.Y > composer.Y {
			t.Fatalf("expected downward scroll to move composer upward or keep it steady: before=%+v after=%+v", composer, afterComposer)
		}
	})
}

func TestNewSessionGreetingFirstFrameCentered(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 29, 9, 30, 0, 0, loc) // Tuesday morning

	assertRectClose := func(t *testing.T, label string, first, settled myui.Rect) {
		t.Helper()
		diff := func(a, b float32) float32 {
			if a > b {
				return a - b
			}
			return b - a
		}
		if diff(first.X, settled.X) > 0.5 || diff(first.Y, settled.Y) > 0.5 ||
			diff(first.W, settled.W) > 0.5 || diff(first.H, settled.H) > 0.5 {
			t.Fatalf("%s jumped between first frame and settled frame: first=%+v settled=%+v", label, first, settled)
		}
	}

	cases := []struct {
		name     string
		fullView bool
		w, h     float32
	}{
		{name: "desktop full window 1240x800", fullView: true, w: 1240, h: 800},
		{name: "desktop pane 960x700", fullView: false, w: 960, h: 700},
		{name: "desktop short window 1080x360", fullView: true, w: 1080, h: 360},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mc := client.NewMockClient(client.MockOptions{})
			app := NewApp(mc, Options{Lang: LangZH, Theme: ThemeLight})
			app.nowFunc = func() time.Time { return now }
			app.sessionsByH.Set(map[string][]client.Session{
				"local-mac": {{ID: "recent", HostID: "local-mac", WorkspaceID: "ws-shoal", UpdatedAt: now.Add(-time.Hour)}},
			})
			app.createSession("local-mac", "ws-shoal", false)

			view := app.View
			if !tc.fullView {
				view = func() { app.transcriptPane(layoutDesktop) }
			}
			tt := newUITester(t, view, tc.w, tc.h)
			defer tt.Close()

			// Check immediately after NewTester's initial present before settleFrames.
			firstTitle, ok := tt.Find("早上好")
			if !ok {
				t.Fatalf("missing greeting title on first frame: %v", tt.Texts())
			}
			firstComposer, ok := tt.Find("Message composer")
			if !ok {
				t.Fatalf("missing composer on first frame: %v", tt.Texts())
			}

			settleFrames(tt)

			settledTitle, ok := tt.Find("早上好")
			if !ok {
				t.Fatalf("missing greeting title after settle: %v", tt.Texts())
			}
			settledComposer, ok := tt.Find("Message composer")
			if !ok {
				t.Fatalf("missing composer after settle: %v", tt.Texts())
			}

			assertRectClose(t, "greeting title", firstTitle, settledTitle)
			assertRectClose(t, "Message composer", firstComposer, settledComposer)

			if u := tt.Untracked(); len(u) > 0 {
				t.Fatalf("unexpected untracked reads: %v", u)
			}
			if w := tt.OwnedWrites(); len(w) > 0 {
				t.Fatalf("unexpected owned writes: %v", w)
			}
		})
	}
}

func TestNewSessionGreetingActiveSessionTogglePreservesComposer(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 29, 9, 30, 0, 0, loc)

	mc := client.NewMockClient(client.MockOptions{})
	app := NewApp(mc, Options{Lang: LangZH, Theme: ThemeLight})
	app.nowFunc = func() time.Time { return now }
	app.sessionsByH.Set(map[string][]client.Session{
		"local-mac": {{ID: "recent", HostID: "local-mac", WorkspaceID: "ws-shoal", UpdatedAt: now.Add(-time.Hour)}},
	})
	app.createSession("local-mac", "ws-shoal", false)

	tt := newUITester(t, func() { app.transcriptPane(layoutDesktop) }, 960, 700)
	defer tt.Close()
	settleFrames(tt)

	if !tt.HasText("早上好") {
		t.Fatalf("expected greeting in empty draft: %v", tt.Texts())
	}
	if app.composerEl == nil || !app.composerEl.Valid() {
		t.Fatal("expected mounted composer")
	}
	initialComposer := app.composerEl
	app.composerEl.Focus()
	settleFrames(tt)
	if !app.composerEl.Focused() {
		t.Fatal("composer did not take focus")
	}

	// Transitioning activeSess to a persisted empty session should hide only the greeting
	// without remounting the composer or dropping its focus.
	app.setActiveSession(client.Session{ID: "existing-empty", HostID: "local-mac", WorkspaceID: "ws-shoal"})
	settleFrames(tt)
	if tt.HasText("早上好") {
		t.Fatalf("greeting should hide for persisted empty session: %v", tt.Texts())
	}
	if app.composerEl != initialComposer || !app.composerEl.Focused() {
		t.Fatal("activeSess transition remounted composer or dropped focus")
	}

	// Returning to draft should restore the greeting while keeping the same composer instance.
	app.setActiveSession(client.Session{})
	settleFrames(tt)
	if !tt.HasText("早上好") {
		t.Fatalf("greeting should return for empty draft: %v", tt.Texts())
	}
	if app.composerEl != initialComposer || !app.composerEl.Focused() {
		t.Fatal("returning to draft remounted composer or dropped focus")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
}
