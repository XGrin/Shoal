package ui

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

func hexColor(c s.Color) string { return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B) }

// contrastRatio is WCAG's contrast ratio of two opaque sRGB colors.
func contrastRatio(a, b s.Color) float64 {
	luminance := func(c s.Color) float64 {
		var l float64
		for _, ch := range []struct {
			v uint8
			w float64
		}{{c.R, 0.2126}, {c.G, 0.7152}, {c.B, 0.0722}} {
			x := float64(ch.v) / 255
			if x <= 0.03928 {
				x /= 12.92
			} else {
				x = math.Pow((x+0.055)/1.055, 2.4)
			}
			l += ch.w * x
		}
		return l
	}
	la, lb := luminance(a), luminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// The working spinner is Shoal's blue in both appearances, with a value of its
// own: the purple accent tint keeps coloring GitHub labels, the composer
// underline and sidebar highlights.
func TestSpinnerColorIsShoalBlueInBothAppearances(t *testing.T) {
	light, dark, ok := colSpinner.Pair()
	if !ok {
		t.Fatal("colSpinner must follow the window appearance")
	}
	if light != s.Hex("#2563eb") || dark != s.Hex("#6aa6ff") {
		t.Fatalf("colSpinner = %s / %s, want #2563eb / #6aa6ff", hexColor(light), hexColor(dark))
	}
	if accentLight, accentDark, _ := colAccentTint.Pair(); light == accentLight || dark == accentDark {
		t.Fatal("colSpinner must not share a side with colAccentTint")
	}
	// WCAG 1.4.11 asks 3:1 of graphical UI parts against their background.
	for _, c := range []struct {
		name    string
		ink, bg s.Color
	}{
		{"light", LightTheme().Resolve(colSpinner), s.Hex(canvasLight)},
		{"dark", DarkTheme().Resolve(colSpinner), s.Hex(canvasDark)},
	} {
		if r := contrastRatio(c.ink, c.bg); r < 3 {
			t.Errorf("%s spinner %s on %s has contrast %.2f:1, want at least 3:1", c.name, hexColor(c.ink), hexColor(c.bg), r)
		}
	}
}

// The stretched arc of the working indicator brightens in the dark appearance
// and deepens in the light one, from colors resolved to plain ones first: a mix
// of two colors of LightDark makes another pair, and the pulse spends the 224
// pairs a program tells apart within its first round, after which the dark
// appearance shows the light side and the stretched arc dims instead.
func TestSpinnerStrokeMixesResolvedColors(t *testing.T) {
	for _, c := range []struct {
		name       string
		theme      *myui.Theme
		bg         s.Color
		rest, full string
	}{
		{"light", LightTheme(), s.Hex(canvasLight), "#2563eb", "#0f285e"},
		{"dark", DarkTheme(), s.Hex(canvasDark), "#6aa6ff", "#c3dbff"},
	} {
		rest, full := spinnerStroke(c.theme, 0), spinnerStroke(c.theme, 1)
		if got := hexColor(rest); got != c.rest {
			t.Errorf("%s arc at rest = %s, want %s", c.name, got, c.rest)
		}
		if got := hexColor(full); got != c.full {
			t.Errorf("%s stretched arc = %s, want %s", c.name, got, c.full)
		}
		from, to := contrastRatio(rest, c.bg), contrastRatio(full, c.bg)
		if to <= from {
			t.Errorf("%s stretched arc moves from %.2f:1 to %.2f:1 against %s, want it to stand out more than the arc at rest", c.name, from, to, hexColor(c.bg))
		}
		for _, stretch := range []float64{0, .1, .5, 1} {
			if spinnerStroke(c.theme, stretch).Themed() {
				t.Errorf("%s arc at stretch %v is a color of LightDark: every frame would take one of the 224 pairs", c.name, stretch)
			}
		}
	}
}

// compositeOver blends fg over an opaque bg in sRGB space.
func compositeOver(fg, bg s.Color) s.Color {
	if fg.A == 255 {
		return fg
	}
	a := float64(fg.A) / 255
	blend := func(f, b uint8) uint8 {
		return uint8(math.Round(float64(f)*a + float64(b)*(1-a)))
	}
	return s.RGB(blend(fg.R, bg.R), blend(fg.G, bg.G), blend(fg.B, bg.B))
}

func TestFocusAndControlBorderNonTextContrast(t *testing.T) {
	type surface struct {
		name  string
		color s.Color
	}
	for _, tc := range []struct {
		name      string
		theme     *myui.Theme
		wantFocus s.Color
		surfaces  []surface
	}{
		{
			name:      "light",
			theme:     LightTheme(),
			wantFocus: s.Hex("#525252"),
			surfaces: []surface{
				{"colCanvasBg", colCanvasBg},
				{"colShellBg", colShellBg},
				{"colSurfaceSubtle", colSurfaceSubtle},
				{"colSurfaceRaised", colSurfaceRaised},
				{"colRowSelected", colRowSelected},
			},
		},
		{
			name:      "dark",
			theme:     DarkTheme(),
			wantFocus: s.Hex("#a3a3a3"),
			surfaces: []surface{
				{"colCanvasBg", colCanvasBg},
				{"colShellBg", colShellBg},
				{"colSurfaceSubtle", colSurfaceSubtle},
				{"colSurfaceRaised", colSurfaceRaised},
				{"colTabActive", colTabActive},
			},
		},
	} {
		if tc.theme.Focus != tc.wantFocus || tc.theme.Focus.A != 255 {
			t.Errorf("%s Theme.Focus = %s (A=%d), want opaque %s", tc.name, hexColor(tc.theme.Focus), tc.theme.Focus.A, hexColor(tc.wantFocus))
		}
		if tc.theme.FocusRingWidth != 2 || tc.theme.FocusRingOffset != 1 {
			t.Errorf("%s focus ring geometry = width %v offset %v, want width 2 offset 1", tc.name, tc.theme.FocusRingWidth, tc.theme.FocusRingOffset)
		}

		// Decorative hairlines must remain softer than interactive control borders.
		hairline := tc.theme.Resolve(colHairline)
		hairlineFirm := tc.theme.Resolve(colHairlineFirm)
		controlBorder := tc.theme.Resolve(colControlBorder)
		if !(hairline.A < hairlineFirm.A && hairlineFirm.A < controlBorder.A) {
			t.Errorf("%s border alpha hierarchy invalid: hairline=%d hairlineFirm=%d controlBorder=%d", tc.name, hairline.A, hairlineFirm.A, controlBorder.A)
		}

		tokens := []struct {
			name  string
			color s.Color
		}{
			{"Theme.Focus", tc.theme.Focus},
			{"colFocusBorder", tc.theme.Resolve(colFocusBorder)},
			{"colControlBorder", controlBorder},
		}
		for _, tok := range tokens {
			for _, surf := range tc.surfaces {
				bg := tc.theme.Resolve(surf.color)
				eff := compositeOver(tok.color, bg)
				if r := contrastRatio(eff, bg); r < 3.0 {
					t.Errorf("%s %s (%s A=%d -> %s) on %s (%s) has contrast %.2f:1, want >= 3.0:1",
						tc.name, tok.name, hexColor(tok.color), tok.color.A, hexColor(eff), surf.name, hexColor(bg), r)
				}
			}
		}
	}
}

func TestRheaThemeSurfaceHierarchyAndContrast(t *testing.T) {
	type namedColor struct {
		name  string
		color s.Color
	}
	type washPair struct {
		textName string
		text     s.Color
		washName string
		wash     s.Color
	}
	totalChecked := 0
	for _, tc := range []struct {
		name     string
		theme    *myui.Theme
		surfaces []namedColor
	}{
		{
			name:  "light",
			theme: LightTheme(),
			surfaces: []namedColor{
				{"colCanvasBg", colCanvasBg},
				{"colShellBg", colShellBg},
				{"colSurfaceSubtle", colSurfaceSubtle},
				{"colRowSelected", colRowSelected},
			},
		},
		{
			name:  "dark",
			theme: DarkTheme(),
			surfaces: []namedColor{
				{"colCanvasBg", colCanvasBg},
				{"colShellBg", colShellBg},
				{"colSurfaceSubtle", colSurfaceSubtle},
				{"colTabActive", colTabActive},
			},
		},
	} {
		shell := tc.theme.Resolve(colShellBg)
		canvas := tc.theme.Resolve(colCanvasBg)
		if shell == canvas {
			t.Errorf("%s shell (%s) and inset canvas (%s) should stay tonally distinct", tc.name, hexColor(shell), hexColor(canvas))
		}
		primaryContrast := contrastRatio(tc.theme.Text, canvas)
		if primaryContrast < 10 {
			t.Errorf("%s body text on canvas contrast = %.2f:1, want >= 10:1", tc.name, primaryContrast)
		}
		if r := contrastRatio(tc.theme.Resolve(colPrimaryInk), tc.theme.Resolve(colPrimaryBg)); r < 10 {
			t.Errorf("%s primary CTA text contrast = %.2f:1, want >= 10:1", tc.name, r)
		}
		secondary := tc.theme.Resolve(colTextSecondary)
		tertiary := tc.theme.Resolve(colTextTertiary)
		secondaryContrast := contrastRatio(secondary, canvas)
		tertiaryContrast := contrastRatio(tertiary, canvas)
		if !(primaryContrast > secondaryContrast && secondaryContrast > tertiaryContrast) {
			t.Errorf("%s text hierarchy contrast invalid on canvas: Text=%.2f:1, colTextSecondary=%.2f:1, colTextTertiary=%.2f:1",
				tc.name, primaryContrast, secondaryContrast, tertiaryContrast)
		}
		if !tc.theme.Dark && tc.theme.TextMuted != tertiary {
			t.Errorf("light Theme.TextMuted = %s, want %s to match colTextTertiary", hexColor(tc.theme.TextMuted), hexColor(tertiary))
		}

		// WCAG 2.2 SC 1.4.3 Level AA: all 7 text tokens across all 4 base surfaces (56 pairs total).
		textTokens := []namedColor{
			{"Theme.Text", tc.theme.Text},
			{"colTextSecondary", secondary},
			{"colTextTertiary", tertiary},
			{"Theme.Danger", tc.theme.Danger},
			{"Theme.Warning", tc.theme.Warning},
			{"Theme.Success", tc.theme.Success},
			{"colAccentTint", tc.theme.Resolve(colAccentTint)},
		}
		for _, tok := range textTokens {
			for _, surf := range tc.surfaces {
				bg := tc.theme.Resolve(surf.color)
				totalChecked++
				if r := contrastRatio(tok.color, bg); r < 4.5 {
					t.Errorf("%s %s (%s) on %s (%s) has contrast %.2f:1, want >= 4.5:1",
						tc.name, tok.name, hexColor(tok.color), surf.name, hexColor(bg), r)
				}
			}
		}

		// Semantic text over translucent washes composited on each base surface (24 pairs total).
		washes := []washPair{
			{"Theme.Danger", tc.theme.Danger, "colDangerWash", tc.theme.Resolve(colDangerWash)},
			{"Theme.Warning", tc.theme.Warning, "colWarnWash", tc.theme.Resolve(colWarnWash)},
			{"Theme.Success", tc.theme.Success, "colSuccessWash", tc.theme.Resolve(colSuccessWash)},
		}
		for _, wp := range washes {
			for _, surf := range tc.surfaces {
				base := tc.theme.Resolve(surf.color)
				effBg := compositeOver(wp.wash, base)
				totalChecked++
				if r := contrastRatio(wp.text, effBg); r < 4.5 {
					t.Errorf("%s %s (%s) on %s over %s (%s) has contrast %.2f:1, want >= 4.5:1",
						tc.name, wp.textName, hexColor(wp.text), wp.washName, surf.name, hexColor(effBg), r)
				}
			}
		}
		if r := contrastRatio(tertiary, tc.theme.Resolve(colSurfaceRaised)); r < 4.5 {
			t.Errorf("%s tertiary text on raised surface contrast = %.2f:1, want >= 4.5:1", tc.name, r)
		}
	}
	if totalChecked != 80 {
		t.Fatalf("checked %d text-surface/wash contrast pairs, want 80", totalChecked)
	}
}

func TestHighContrastPreferencesAdaptAllThemeModes(t *testing.T) {
	cases := []struct {
		name       string
		mode       ThemeMode
		systemDark bool
		base       *myui.Theme
	}{
		{"light", ThemeLight, false, LightTheme()},
		{"dark", ThemeDark, false, DarkTheme()},
		{"system-light", ThemeSystem, false, LightTheme()},
		{"system-dark", ThemeSystem, true, DarkTheme()},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mc := client.NewMockClient(client.MockOptions{})
			app := NewApp(mc, Options{Lang: LangEN, Theme: tc.mode})
			tt := newUITester(t, app.View, 1200, 800)
			defer tt.Close()
			tt.SetDark(tc.systemDark)
			settleFrames(tt)

			normalTheme := app.ctx.Theme()
			if normalTheme.Dark != tc.base.Dark {
				t.Fatalf("normal theme Dark = %v, want %v", normalTheme.Dark, tc.base.Dark)
			}
			normalCanvas := normalTheme.Resolve(colCanvasBg)
			normalHairline := normalTheme.Resolve(colHairline)
			normalHairlineFirm := normalTheme.Resolve(colHairlineFirm)
			normalComposerEdge := normalTheme.Resolve(colComposerEdge)
			normalTertiary := normalTheme.Resolve(colTextTertiary)

			// Enable OS HighContrast and pass a vivid OS accent to confirm Shoal
			// keeps its neutral monochrome primary accent.
			tt.SetPreferences(myui.Preferences{
				HighContrast: true,
				TextScale:    1,
				Accent:       s.Hex("#ff00aa"),
			})
			settleFrames(tt)

			hcTheme := app.ctx.Theme()
			if hcTheme.Dark != tc.base.Dark {
				t.Fatalf("high-contrast theme Dark = %v, want %v", hcTheme.Dark, tc.base.Dark)
			}
			if hcTheme.Accent != tc.base.Accent {
				t.Fatalf("expected neutral monochrome Accent %s to be preserved, got %s", hexColor(tc.base.Accent), hexColor(hcTheme.Accent))
			}

			hcCanvas := hcTheme.Resolve(colCanvasBg)
			hcHairline := hcTheme.Resolve(colHairline)
			hcHairlineFirm := hcTheme.Resolve(colHairlineFirm)
			hcComposerEdge := hcTheme.Resolve(colComposerEdge)
			hcTertiary := hcTheme.Resolve(colTextTertiary)

			if hcHairline.A <= normalHairline.A {
				t.Errorf("colHairline alpha not boosted under HighContrast: normal=%d hc=%d", normalHairline.A, hcHairline.A)
			}
			if hcHairlineFirm.A <= normalHairlineFirm.A {
				t.Errorf("colHairlineFirm alpha not boosted under HighContrast: normal=%d hc=%d", normalHairlineFirm.A, hcHairlineFirm.A)
			}
			if hcComposerEdge.A <= normalComposerEdge.A {
				t.Errorf("colComposerEdge alpha not boosted under HighContrast: normal=%d hc=%d", normalComposerEdge.A, hcComposerEdge.A)
			}
			normalTertiaryRatio := contrastRatio(compositeOver(normalTertiary, normalCanvas), normalCanvas)
			hcTertiaryRatio := contrastRatio(compositeOver(hcTertiary, hcCanvas), hcCanvas)
			if hcTertiaryRatio <= normalTertiaryRatio {
				t.Errorf("colTextTertiary contrast not boosted under HighContrast: normal=%.2f:1 hc=%.2f:1", normalTertiaryRatio, hcTertiaryRatio)
			}
			if hcTertiaryRatio < 4.5 {
				t.Errorf("colTextTertiary high-contrast ratio = %.2f:1, want >= 4.5:1 (WCAG 1.4.3)", hcTertiaryRatio)
			}
			for _, border := range []struct {
				name string
				col  s.Color
			}{
				{"colHairline", hcHairline},
				{"colHairlineFirm", hcHairlineFirm},
				{"colComposerEdge", hcComposerEdge},
			} {
				if r := contrastRatio(compositeOver(border.col, hcCanvas), hcCanvas); r < 3.0 {
					t.Errorf("%s high-contrast ratio on canvas = %.2f:1, want >= 3.0:1 (WCAG 1.4.11)", border.name, r)
				}
			}

			// Restoring default OS preferences returns cleanly to the standard Rhea Neutral palette.
			tt.SetPreferences(myui.Preferences{HighContrast: false, TextScale: 1})
			settleFrames(tt)

			restored := app.ctx.Theme()
			if restored.Resolve(colHairline) != normalHairline {
				t.Errorf("colHairline not restored: got %+v want %+v", restored.Resolve(colHairline), normalHairline)
			}
			if restored.Resolve(colHairlineFirm) != normalHairlineFirm {
				t.Errorf("colHairlineFirm not restored: got %+v want %+v", restored.Resolve(colHairlineFirm), normalHairlineFirm)
			}
			if restored.Resolve(colComposerEdge) != normalComposerEdge {
				t.Errorf("colComposerEdge not restored: got %+v want %+v", restored.Resolve(colComposerEdge), normalComposerEdge)
			}
			if restored.Resolve(colTextTertiary) != normalTertiary {
				t.Errorf("colTextTertiary not restored: got %+v want %+v", restored.Resolve(colTextTertiary), normalTertiary)
			}
			assertNoReactiveViolations(t, tt)
		})
	}
}

func TestTextScaleZoomCompositionAndSettingsPersistence(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	saved := client.DefaultAppPrefs()
	app := NewApp(mc, Options{
		Lang:        LangEN,
		Theme:       ThemeLight,
		GetAppPrefs: func() client.AppPrefs { return saved },
		SetAppPrefs: func(p client.AppPrefs) error { saved = p; return nil },
	})
	app.visitSettings(settingsSecAppearance)

	tt := newUITester(t, app.View, 1240, 900)
	defer tt.Close()
	settleFrames(tt)

	// Setting OS TextScale to 1.5 immediately scales c.Zoom() without double-scaling Theme.FontSize.
	tt.SetPreferences(myui.Preferences{TextScale: 1.5})
	settleFrames(tt)
	if got := app.ctx.Zoom(); got != 1.5 {
		t.Fatalf("Zoom() with TextScale=1.5 = %v, want 1.5", got)
	}
	if got := app.ctx.Theme().FontSize; got != baseFontSize() {
		t.Fatalf("Theme.FontSize = %v, want %v (must not double-scale)", got, baseFontSize())
	}

	// Adjusting user zoom in appPrefs composes with OS TextScale while persisting only user zoom.
	app.updateAppPrefs(func(p *client.AppPrefs) {
		p.Zoom = 1.25
	})
	settleFrames(tt)
	if got := app.ctx.Zoom(); math.Abs(float64(got-1.875)) > 1e-4 {
		t.Fatalf("Zoom() with userZoom=1.25 * TextScale=1.5 = %v, want 1.875", got)
	}
	if saved.Zoom != 1.25 {
		t.Fatalf("saved.Zoom = %v, want 1.25", saved.Zoom)
	}
	if !tt.HasExactText("125%") {
		t.Fatalf("expected Settings UI to keep displaying user zoom 125%%, texts=%v", tt.Texts())
	}

	// Non-positive TextScale safely falls back to 1.
	tt.SetPreferences(myui.Preferences{TextScale: 0})
	settleFrames(tt)
	if got := app.ctx.Zoom(); got != 1.25 {
		t.Fatalf("Zoom() with TextScale=0 fallback = %v, want 1.25", got)
	}

	// Restoring default TextScale=1 returns cleanly to userZoom.
	tt.SetPreferences(myui.Preferences{TextScale: 1})
	settleFrames(tt)
	if got := app.ctx.Zoom(); got != 1.25 {
		t.Fatalf("Zoom() after restoring TextScale=1 = %v, want 1.25", got)
	}

	// Non-positive userZoom safely falls back to 1 while preserving TextScale.
	app.appPrefs.Set(client.AppPrefs{Zoom: 0})
	tt.SetPreferences(myui.Preferences{TextScale: 1.5})
	settleFrames(tt)
	if got := app.ctx.Zoom(); got != 1.5 {
		t.Fatalf("Zoom() with userZoom=0 fallback * TextScale=1.5 = %v, want 1.5", got)
	}
	assertNoReactiveViolations(t, tt)
}

func TestTextScale200ResponsiveBreakpointsAndInteractivity(t *testing.T) {
	breakpoints := []struct {
		name     string
		w, h     float32
		wantMode layoutMode
	}{
		{"desktop", 1920, 1080, layoutDesktop},
		{"tablet", 1280, 800, layoutTablet},
		{"mobile", 640, 844, layoutMobile},
	}

	for _, bp := range breakpoints {
		t.Run(bp.name, func(t *testing.T) {
			mc := client.NewMockClient(client.MockOptions{})
			app := NewApp(mc, Options{Lang: LangEN, Theme: ThemeLight})
			if bp.wantMode != layoutMobile {
				app.visitSettings(settingsSecAppearance)
			}

			tt := newUITester(t, app.View, bp.w, bp.h)
			defer tt.Close()
			tt.SetPreferences(myui.Preferences{HighContrast: true, TextScale: 2.0})
			settleFrames(tt)

			if got := app.ctx.Zoom(); got != 2.0 {
				t.Fatalf("%s: Zoom() = %v, want 2.0", bp.name, got)
			}
			if got := app.ctx.Theme().FontSize; got != baseFontSize() {
				t.Fatalf("%s: Theme.FontSize = %v, want %v", bp.name, got, baseFontSize())
			}
			if gotMode := classifyWidth(app.ctx.Size().Get().Width); gotMode != bp.wantMode {
				t.Fatalf("%s: classifyWidth(%.0f) = %v, want %v", bp.name, app.ctx.Size().Get().Width, gotMode, bp.wantMode)
			}
			if bp.wantMode == layoutMobile {
				if err := tt.Click("Settings"); err != nil {
					t.Fatalf("mobile: click Settings at 200%% zoom: %v", err)
				}
				tt.Advance(400 * time.Millisecond)
				settleFrames(tt)
				app.mobileSettingsSection.Set(settingsSecAppearance)
				tt.Advance(400 * time.Millisecond)
				settleFrames(tt)
			}
			// Interactive theme switch remains reachable and works at 200% zoom.
			if err := tt.Click("Dark"); err != nil {
				t.Fatalf("%s: click Dark at 200%% zoom: %v", bp.name, err)
			}
			settleFrames(tt)
			if !app.ctx.Theme().Dark {
				t.Fatalf("%s: expected Dark theme after clicking Dark at 200%% zoom", bp.name)
			}
			assertNoReactiveViolations(t, tt)
		})
	}
}
