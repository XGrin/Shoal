package ui

import (
	"fmt"
	"math"
	"slices"
	"strings"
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

// The working spinner and colAccentTint share Shoal's ocean-blue accent family
// in both appearances, using a darker light-mode ink step for colAccentTint so
// text and links stay above WCAG AA 4.5:1 across all neutral surfaces.
func TestSpinnerColorIsShoalBlueInBothAppearances(t *testing.T) {
	light, dark, ok := colSpinner.Pair()
	if !ok {
		t.Fatal("colSpinner must follow the window appearance")
	}
	if light != s.Hex("#2563eb") || dark != s.Hex("#6aa6ff") {
		t.Fatalf("colSpinner = %s / %s, want #2563eb / #6aa6ff", hexColor(light), hexColor(dark))
	}
	accentLight, accentDark, accentOK := colAccentTint.Pair()
	if !accentOK {
		t.Fatal("colAccentTint must follow the window appearance")
	}
	if accentLight != s.Hex("#1d4ed8") || accentDark != s.Hex("#6aa6ff") {
		t.Fatalf("colAccentTint = %s / %s, want #1d4ed8 / #6aa6ff", hexColor(accentLight), hexColor(accentDark))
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
				{"colCanvasSubtle", colCanvasSubtle},
				{"colShellBg", colShellBg},
				{"colSurfaceSubtle", colSurfaceSubtle},
				{"colSurfaceRaised", colSurfaceRaised},
				{"colSecondaryBtnBg", colSecondaryBtnBg},
				{"colRowSelected", colRowSelected},
			},
		},
		{
			name:      "dark",
			theme:     DarkTheme(),
			wantFocus: s.Hex("#a3a3a3"),
			surfaces: []surface{
				{"colCanvasBg", colCanvasBg},
				{"colCanvasSubtle", colCanvasSubtle},
				{"colShellBg", colShellBg},
				{"colSurfaceSubtle", colSurfaceSubtle},
				{"colSurfaceRaised", colSurfaceRaised},
				{"colSecondaryBtnBg", colSecondaryBtnBg},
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

func TestLinearMacOSDesignSystemTokensAndRadiusScale(t *testing.T) {
	// Concentric Linear × macOS corner radius ladder.
	wantRadii := []struct {
		name string
		got  float32
		want float32
	}{
		{"rheaRadiusKeycap", rheaRadiusKeycap, 6},
		{"rheaRadiusControl", rheaRadiusControl, 8},
		{"rheaRadiusField", rheaRadiusField, 10},
		{"rheaRadiusPopover", rheaRadiusPopover, 12},
		{"rheaRadiusPane", rheaRadiusPane, 14},
		{"rheaRadiusComposer", rheaRadiusComposer, 16},
		{"LightTheme.Radius", LightTheme().Radius, rheaRadiusControl},
		{"DarkTheme.Radius", DarkTheme().Radius, rheaRadiusControl},
	}
	for _, r := range wantRadii {
		if r.got != r.want {
			t.Errorf("%s = %v, want %v", r.name, r.got, r.want)
		}
	}

	// Surface depth ladder & button token contrast in Light and Dark appearances.
	for _, tc := range []struct {
		name             string
		theme            *myui.Theme
		wantShell        string
		wantSubtle       string
		wantCanvas       string
		wantRaised       string
		wantPrimaryBg    string
		wantPrimaryDisBg string
		wantPrimaryDisIn string
		wantSecBg        string
	}{
		{
			name:             "light",
			theme:            LightTheme(),
			wantShell:        "#f5f5f7",
			wantSubtle:       "#fafafa",
			wantCanvas:       "#ffffff",
			wantRaised:       "#ffffff",
			wantPrimaryBg:    "#18181b",
			wantPrimaryDisBg: "#f4f4f5",
			wantPrimaryDisIn: "#a1a1aa",
			wantSecBg:        "#ffffff",
		},
		{
			name:             "dark",
			theme:            DarkTheme(),
			wantShell:        "#101012",
			wantSubtle:       "#121214",
			wantCanvas:       "#161618",
			wantRaised:       "#1d1d20",
			wantPrimaryBg:    "#f4f4f5",
			wantPrimaryDisBg: "#202024",
			wantPrimaryDisIn: "#52525b",
			wantSecBg:        "#222226",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			shell := tc.theme.Resolve(colShellBg)
			subtle := tc.theme.Resolve(colCanvasSubtle)
			canvas := tc.theme.Resolve(colCanvasBg)
			raised := tc.theme.Resolve(colSurfaceRaised)
			if hexColor(shell) != tc.wantShell {
				t.Errorf("colShellBg = %s, want %s", hexColor(shell), tc.wantShell)
			}
			if hexColor(subtle) != tc.wantSubtle {
				t.Errorf("colCanvasSubtle = %s, want %s", hexColor(subtle), tc.wantSubtle)
			}
			if hexColor(canvas) != tc.wantCanvas {
				t.Errorf("colCanvasBg = %s, want %s", hexColor(canvas), tc.wantCanvas)
			}
			if hexColor(raised) != tc.wantRaised {
				t.Errorf("colSurfaceRaised = %s, want %s", hexColor(raised), tc.wantRaised)
			}
			if shell == subtle || subtle == canvas {
				t.Errorf("surface ladder steps must stay distinct: shell=%s subtle=%s canvas=%s", hexColor(shell), hexColor(subtle), hexColor(canvas))
			}
			if tc.theme.Dark && canvas == raised {
				t.Errorf("dark canvas (%s) and raised surface (%s) must stay distinct", hexColor(canvas), hexColor(raised))
			}

			// All text tokens must satisfy WCAG AA (>= 4.5:1) on colCanvasSubtle.
			for _, tok := range []struct {
				name string
				col  s.Color
			}{
				{"Theme.Text", tc.theme.Text},
				{"colTextSecondary", tc.theme.Resolve(colTextSecondary)},
				{"colTextTertiary", tc.theme.Resolve(colTextTertiary)},
				{"Theme.Danger", tc.theme.Danger},
				{"Theme.Warning", tc.theme.Warning},
				{"Theme.Success", tc.theme.Success},
				{"colAccentTint", tc.theme.Resolve(colAccentTint)},
			} {
				if r := contrastRatio(tok.col, subtle); r < 4.5 {
					t.Errorf("%s (%s) on colCanvasSubtle (%s) contrast = %.2f:1, want >= 4.5:1", tok.name, hexColor(tok.col), hexColor(subtle), r)
				}
			}

			// Primary enabled & dedicated opaque disabled tokens.
			primBg := tc.theme.Resolve(colPrimaryBg)
			primHover := tc.theme.Resolve(colPrimaryHover)
			primInk := tc.theme.Resolve(colPrimaryInk)
			primDisBg := tc.theme.Resolve(colPrimaryDisabledBg)
			primDisInk := tc.theme.Resolve(colPrimaryDisabledInk)
			if hexColor(primBg) != tc.wantPrimaryBg {
				t.Errorf("colPrimaryBg = %s, want %s", hexColor(primBg), tc.wantPrimaryBg)
			}
			if hexColor(primDisBg) != tc.wantPrimaryDisBg || primDisBg.A != 255 {
				t.Errorf("colPrimaryDisabledBg = %s (A=%d), want opaque %s", hexColor(primDisBg), primDisBg.A, tc.wantPrimaryDisBg)
			}
			if hexColor(primDisInk) != tc.wantPrimaryDisIn || primDisInk.A != 255 {
				t.Errorf("colPrimaryDisabledInk = %s (A=%d), want opaque %s", hexColor(primDisInk), primDisInk.A, tc.wantPrimaryDisIn)
			}
			if r := contrastRatio(primInk, primHover); r < 10 {
				t.Errorf("colPrimaryInk on colPrimaryHover contrast = %.2f:1, want >= 10:1", r)
			}

			// Elevated Secondary button surfaces & micro-shadow.
			secBg := tc.theme.Resolve(colSecondaryBtnBg)
			secHover := tc.theme.Resolve(colSecondaryBtnHover)
			secPressed := tc.theme.Resolve(colSecondaryBtnPressed)
			if hexColor(secBg) != tc.wantSecBg {
				t.Errorf("colSecondaryBtnBg = %s, want %s", hexColor(secBg), tc.wantSecBg)
			}
			if colSecondaryBtnShadow.Blur <= 0 || colSecondaryBtnShadow.Y <= 0 {
				t.Errorf("colSecondaryBtnShadow = %+v, want positive Y and Blur", colSecondaryBtnShadow)
			}
			for _, st := range []struct {
				name string
				bg   s.Color
			}{
				{"colSecondaryBtnBg", secBg},
				{"colSecondaryBtnHover", secHover},
				{"colSecondaryBtnPressed", secPressed},
			} {
				if r := contrastRatio(tc.theme.Text, st.bg); r < 7.0 {
					t.Errorf("Theme.Text on %s (%s) contrast = %.2f:1, want >= 7.0:1", st.name, hexColor(st.bg), r)
				}
			}

			// Restrained Destructive wash states over canvas and raised card.
			for _, wash := range []struct {
				name string
				col  s.Color
			}{
				{"colDangerWash", tc.theme.Resolve(colDangerWash)},
				{"colDangerWashHover", tc.theme.Resolve(colDangerWashHover)},
				{"colDangerWashPressed", tc.theme.Resolve(colDangerWashPressed)},
			} {
				for _, base := range []struct {
					name string
					col  s.Color
				}{
					{"colCanvasBg", canvas},
					{"colSurfaceRaised", raised},
				} {
					eff := compositeOver(wash.col, base.col)
					if r := contrastRatio(tc.theme.Danger, eff); r < 4.5 {
						t.Errorf("Theme.Danger on %s over %s (%s) contrast = %.2f:1, want >= 4.5:1", wash.name, base.name, hexColor(eff), r)
					}
				}
			}
		})
	}
}

func TestUnifiedFourTierButtonPrimitives(t *testing.T) {
	for _, dark := range []bool{false, true} {
		name := "light"
		th := LightTheme()
		if dark {
			name = "dark"
			th = DarkTheme()
		}
		t.Run(name, func(t *testing.T) {
			var ghostClicks, secClicks, primClicks, primDisClicks, destClicks int
			tt := newUITester(t, func() {
				c := myui.Current()
				c.SetThemes(LightTheme(), DarkTheme())
				c.SetTheme(th)
				myui.Column().Style(
					s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Gap(10),
					s.Background(colCanvasBg),
				).Children(func() {
					myui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
						panelButton("Ghost Action", func() { ghostClicks++ })
						sizedActionBtn("Secondary Action", 30, false, func() { secClicks++ })
						sizedActionBtn("Primary Action", 30, true, func() { primClicks++ })
						sizedActionBtn("Primary Disabled", 30, true, func() { primDisClicks++ }).Disabled(true)
						destructiveButton("Destructive Action", func() { destClicks++ })
					})
					myui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
						quietActionPill("Quiet Secondary", false, func() {})
						quietActionPill("Quiet Primary Disabled", true, func() { primDisClicks++ }).Disabled(true)
					})
				})
			}, 720, 200)
			defer tt.Close()
			tt.SetDark(dark)
			settleFrames(tt)

			for _, label := range []string{"Ghost Action", "Secondary Action", "Primary Action", "Destructive Action"} {
				if err := tt.Click(label); err != nil {
					t.Fatalf("click %q: %v", label, err)
				}
			}
			// Clicking disabled primary buttons must not fire callbacks.
			_ = tt.Click("Primary Disabled")
			_ = tt.Click("Quiet Primary Disabled")
			settleFrames(tt)

			if ghostClicks != 1 || secClicks != 1 || primClicks != 1 || destClicks != 1 {
				t.Errorf("unexpected click counts: ghost=%d sec=%d prim=%d dest=%d", ghostClicks, secClicks, primClicks, destClicks)
			}
			if primDisClicks != 0 {
				t.Errorf("disabled primary buttons fired %d clicks, want 0", primDisClicks)
			}

			// Verify disabled Primary button paints opaque colPrimaryDisabledBg
			// at its interior edge (away from text glyphs) instead of dimmed primary black/white.
			r, ok := tt.Find("Primary Disabled")
			if !ok {
				t.Fatal("missing bounds for Primary Disabled")
			}
			wantBg := th.Resolve(colPrimaryDisabledBg)
			img := tt.Image()
			px := img.RGBAAt(int(r.X+4), int(r.Y+r.H/2))
			diff := func(a, b uint8) int {
				if a > b {
					return int(a - b)
				}
				return int(b - a)
			}
			if diff(px.R, wantBg.R) > 3 || diff(px.G, wantBg.G) > 3 || diff(px.B, wantBg.B) > 3 {
				t.Errorf("Primary Disabled fill pixel = rgb(%d,%d,%d), want colPrimaryDisabledBg rgb(%d,%d,%d)",
					px.R, px.G, px.B, wantBg.R, wantBg.G, wantBg.B)
			}
			assertNoReactiveViolations(t, tt)
		})
	}
}

func TestSidebarSwitchTokensContrastAndRestraint(t *testing.T) {
	for _, tc := range []struct {
		name  string
		theme *myui.Theme
	}{
		{"light", LightTheme()},
		{"dark", DarkTheme()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raised := tc.theme.Resolve(colSurfaceRaised)
			primBg := tc.theme.Resolve(colPrimaryBg)
			onTrack := tc.theme.Resolve(colSwitchTrackOn)
			offTrack := tc.theme.Resolve(colSwitchTrackOff)
			onThumb := tc.theme.Resolve(colSwitchThumbOn)
			offThumb := tc.theme.Resolve(colSwitchThumbOff)

			if onTrack == primBg {
				t.Errorf("%s colSwitchTrackOn (%s) must stay softer than colPrimaryBg (%s)", tc.name, hexColor(onTrack), hexColor(primBg))
			}
			if onTrack == offTrack {
				t.Errorf("%s switch ON and OFF tracks must differ (%s)", tc.name, hexColor(onTrack))
			}
			if r := contrastRatio(onTrack, raised); r < 3.0 {
				t.Errorf("%s colSwitchTrackOn (%s) on colSurfaceRaised (%s) contrast = %.2f:1, want >= 3.0:1", tc.name, hexColor(onTrack), hexColor(raised), r)
			}
			if r := contrastRatio(onThumb, onTrack); r < 3.0 {
				t.Errorf("%s colSwitchThumbOn (%s) on colSwitchTrackOn (%s) contrast = %.2f:1, want >= 3.0:1", tc.name, hexColor(onThumb), hexColor(onTrack), r)
			}
			if tc.theme.Dark {
				if r := contrastRatio(offThumb, offTrack); r < 3.0 {
					t.Errorf("dark colSwitchThumbOff (%s) on colSwitchTrackOff (%s) contrast = %.2f:1, want >= 3.0:1", hexColor(offThumb), hexColor(offTrack), r)
				}
			}
		})
	}
}

func TestPhase3SinglePrimaryEnforcementAcrossDocks(t *testing.T) {
	absDiff := func(a, b uint8) int {
		if a > b {
			return int(a - b)
		}
		return int(b - a)
	}
	assertFillColor := func(t *testing.T, tt *myui.Tester, th *myui.Theme, label string, wantTok s.Color, sampleInsetX float32) {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing bounds for %q; texts=%v", label, tt.Texts())
		}
		want := th.Resolve(wantTok)
		img := tt.Image()
		px := img.RGBAAt(int(r.X+sampleInsetX), int(r.Y+r.H/2))
		if absDiff(px.R, want.R) > 5 || absDiff(px.G, want.G) > 5 || absDiff(px.B, want.B) > 5 {
			t.Errorf("%s fill pixel at (%.0f,%.0f) = rgb(%d,%d,%d), want rgb(%d,%d,%d) (%s)",
				label, r.X+sampleInsetX, r.Y+r.H/2, px.R, px.G, px.B, want.R, want.G, want.B, hexColor(want))
		}
	}

	for _, tc := range []struct {
		name  string
		mode  ThemeMode
		dark  bool
		theme *myui.Theme
	}{
		{"light", ThemeLight, false, LightTheme()},
		{"dark", ThemeDark, true, DarkTheme()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mc := client.NewMockClient(client.MockOptions{})
			app := NewApp(mc, Options{Lang: LangEN, Theme: tc.mode})
			tt := newUITester(t, app.View, 1180, 760)
			defer tt.Close()
			tt.SetDark(tc.dark)
			settleFrames(tt)

			// 1. Approval dock open: ApproveYes is Primary, denial is a radio choice,
			// and the composer's circular Stop button demotes to Elevated Secondary so only
			// one solid Primary CTA exists in the viewport.
			sess := app.activeSess.Peek()
			sess.State = client.SessionWaitingApproval
			sess.ActiveTurnID = "turn-approval"
			app.setActiveSession(sess)
			apRow := &transcriptRow{
				id:       "ap-phase3",
				turnID:   "turn-approval",
				kind:     client.ItemApproval,
				approval: &client.Approval{ID: "ap-phase3", Command: "git status", Risk: client.RiskHigh, WorkspaceName: "Shoal", HostName: "Local"},
				decision: myui.NewSignal(client.ApprovalPending),
				expanded: myui.NewSignal(false),
			}
			app.setTranscriptRows(append(slices.Clone(app.rows.Peek()), apRow))
			tt.Advance(320 * time.Millisecond)
			settleFrames(tt)

			cp := app.strPeek()
			assertFillColor(t, tt, tc.theme, "Confirm "+cp.ApproveYes, colPrimaryBg, 6)
			if _, ok := tt.AccessByRole(myui.RoleRadio, cp.ApproveNo); !ok {
				t.Fatal("missing denial choice")
			}
			assertFillColor(t, tt, tc.theme, cp.Stop, colSecondaryBtnBg, 4)

			// 2. Project trust dock open on an idle session with a non-empty draft:
			// Trust & Send is Primary, Send without trusting is Elevated Secondary,
			// and the composer Send button renders in its dedicated opaque disabled state.
			for _, row := range app.rows.Peek() {
				if row.kind == client.ItemApproval && row.decision != nil {
					row.decision.Set(client.ApprovalApproved)
				}
			}
			sess.State = client.SessionIdle
			sess.ActiveTurnID = ""
			app.setActiveSession(sess)
			app.draft.Set("run tests")
			app.projectTrustAsk.Set(projectTrustAsk{
				HostID:      sess.HostID,
				HostName:    "Local",
				WorkspaceID: sess.WorkspaceID,
				Name:        "Shoal",
				Path:        "/tmp/shoal",
				Found:       "Found 1 Pi project item: .pi/mcp.json",
			})
			tt.Advance(320 * time.Millisecond)
			settleFrames(tt)

			assertFillColor(t, tt, tc.theme, trustAndSend[LangEN], colPrimaryBg, 6)
			assertFillColor(t, tt, tc.theme, trustSendWithout[LangEN], colSecondaryBtnBg, 6)
			assertFillColor(t, tt, tc.theme, cp.Send, colPrimaryDisabledBg, 4)

			// Dismissing project trust re-enables Send as the sole Primary button.
			app.projectTrustAsk.Set(projectTrustAsk{})
			tt.Advance(320 * time.Millisecond)
			settleFrames(tt)
			assertFillColor(t, tt, tc.theme, cp.Send, colPrimaryBg, 4)

			// 3. Interrupted turn dock: Continue is Elevated Secondary so it does not
			// compete with the composer's Primary Send button.
			noticeRow := &transcriptRow{
				id:     "interrupted-phase3",
				turnID: "turn-int",
				kind:   client.ItemStatusNotice,
				notice: myui.NewSignal(client.StatusNotice{
					Title:       "Turn interrupted",
					Detail:      "interrupted",
					Interrupted: true,
				}),
			}
			app.setTranscriptRows(append(slices.Clone(app.rows.Peek()), noticeRow))
			tt.Advance(320 * time.Millisecond)
			settleFrames(tt)

			assertFillColor(t, tt, tc.theme, cp.ContinueTurn, colSecondaryBtnBg, 6)
			assertFillColor(t, tt, tc.theme, cp.Send, colPrimaryBg, 4)
			assertNoReactiveViolations(t, tt)
		})
	}
}

func TestTranscriptColorHierarchyAndTypography(t *testing.T) {
	for _, tc := range []struct {
		name  string
		theme *myui.Theme
	}{
		{"light", LightTheme()},
		{"dark", DarkTheme()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			canvas := tc.theme.Resolve(colCanvasBg)
			subtle := tc.theme.Resolve(colCanvasSubtle)
			bubble := tc.theme.Resolve(colUserBubble)
			inlineCode := tc.theme.Resolve(colInlineCodeBg)
			strong := tc.theme.Text
			body := tc.theme.Resolve(colTranscriptBody)
			secondary := tc.theme.Resolve(colTextSecondary)
			meta := tc.theme.Resolve(colTranscriptMeta)

			// User bubble must stand apart from canvas and generic subtle surface.
			if bubble == canvas || bubble == tc.theme.Resolve(colSurfaceSubtle) {
				t.Errorf("%s colUserBubble (%s) should stay distinct from canvas (%s) and colSurfaceSubtle", tc.name, hexColor(bubble), hexColor(canvas))
			}

			// Clear four-tier contrast ladder on canvas: Strong/Heading > Body > Secondary > Meta.
			cStrong := contrastRatio(strong, canvas)
			cBody := contrastRatio(body, canvas)
			cSecondary := contrastRatio(secondary, canvas)
			cMeta := contrastRatio(meta, canvas)
			if !(cStrong > cBody && cBody > cSecondary && cSecondary > cMeta) {
				t.Errorf("%s transcript contrast ladder invalid on canvas: strong=%.2f body=%.2f secondary=%.2f meta=%.2f",
					tc.name, cStrong, cBody, cSecondary, cMeta)
			}
			// WCAG AA compliance for all transcript roles.
			if cBody < 10 {
				t.Errorf("%s colTranscriptBody on canvas contrast = %.2f:1, want >= 10:1", tc.name, cBody)
			}
			if r := contrastRatio(body, bubble); r < 10 {
				t.Errorf("%s colTranscriptBody on colUserBubble contrast = %.2f:1, want >= 10:1", tc.name, r)
			}
			if r := contrastRatio(strong, inlineCode); r < 10 {
				t.Errorf("%s Theme.Text on colInlineCodeBg contrast = %.2f:1, want >= 10:1", tc.name, r)
			}
			if cMeta < 4.5 {
				t.Errorf("%s colTranscriptMeta on canvas contrast = %.2f:1, want >= 4.5:1", tc.name, cMeta)
			}
			if r := contrastRatio(meta, subtle); r < 4.5 {
				t.Errorf("%s colTranscriptMeta on colCanvasSubtle contrast = %.2f:1, want >= 4.5:1", tc.name, r)
			}
		})
	}

	// Verify markdown theme defaults wire up the hierarchy tokens cleanly.
	mc := client.NewMockClient(client.MockOptions{})
	app := NewApp(mc, Options{Lang: LangZH, Theme: ThemeLight})
	th := app.mdOpts.Theme
	if th == nil {
		t.Fatal("mdOpts.Theme must be initialized")
	}
	if th.Text != colTranscriptBody {
		t.Errorf("mdOpts.Theme.Text = %v, want colTranscriptBody", th.Text)
	}
	if th.Strong != s.Palette.Text || th.StrongWeight != s.Semibold {
		t.Errorf("mdOpts.Theme.Strong/StrongWeight = (%v, %v), want (Palette.Text, Semibold)", th.Strong, th.StrongWeight)
	}
	if th.Muted != colTranscriptMeta {
		t.Errorf("mdOpts.Theme.Muted = %v, want colTranscriptMeta", th.Muted)
	}
	if th.CodeBackground != colInlineCodeBg {
		t.Errorf("mdOpts.Theme.CodeBackground = %v, want colInlineCodeBg", th.CodeBackground)
	}
	if th.LineHeight != transcriptBodyLineHeight {
		t.Errorf("mdOpts.Theme.LineHeight = %v, want %v", th.LineHeight, transcriptBodyLineHeight)
	}
	if th.Font != transcriptBodyFont() {
		t.Errorf("mdOpts.Theme.Font = %q, want %q", th.Font, transcriptBodyFont())
	}
	for i := 0; i < 5; i++ {
		if th.Headings[i].Color != s.Palette.Text {
			t.Errorf("mdOpts.Theme.Headings[%d].Color = %v, want Palette.Text", i, th.Headings[i].Color)
		}
	}

	// Render a mixed Chinese/English transcript across light, dark, and narrow viewports.
	for _, vp := range []struct {
		name  string
		mode  ThemeMode
		dark  bool
		theme *myui.Theme
		w, h  float32
	}{
		{"desktop-light", ThemeLight, false, LightTheme(), 1160, 760},
		{"desktop-dark", ThemeDark, true, DarkTheme(), 1160, 760},
		{"narrow-light", ThemeLight, false, LightTheme(), 390, 780},
	} {
		t.Run(vp.name, func(t *testing.T) {
			mc := client.NewMockClient(client.MockOptions{})
			a := NewApp(mc, Options{Lang: LangZH, Theme: vp.mode})
			tt := newUITester(t, a.View, vp.w, vp.h)
			defer tt.Close()
			tt.SetDark(vp.dark)
			settleFrames(tt)

			if vp.w < 640 {
				key := mc.Sessions(mc.Hosts()[0].ID, "")[0].Key()
				selectSessionAndWait(t, tt, a, key, true)
			}

			sess := a.activeSess.Peek()
			now := time.Now()
			if sess.TurnTimings == nil {
				sess.TurnTimings = map[string]client.TurnTiming{}
			}
			sess.TurnTimings["t-typo"] = client.TurnTiming{CreatedAt: now.Add(-12 * time.Second), CompletedAt: now}
			a.setActiveSession(sess)

			userMsg := "请对比浅色与深色主题下的中文长段落、English 混排和行内代码。"
			assistantMD := "## 配色与字重层级\n\n在 `internal/ui/theme.go` 中调整 **正文墨色** 与行高，让中文长段落与辅助信息在扫读时层次清晰。"
			a.mountSession(sess.Key(), sess, []client.Item{
				{
					ID:        "u-typo",
					TurnID:    "t-typo",
					Kind:      client.ItemUserMessage,
					Markdown:  userMsg,
					CreatedAt: now.Add(-14 * time.Second),
				},
				{
					ID:     "tool-typo",
					TurnID: "t-typo",
					Kind:   client.ItemToolCall,
					Tool: &client.ToolCall{
						Name:     "Read",
						Summary:  "internal/ui/theme.go",
						FilePath: "internal/ui/theme.go",
						Status:   client.ToolDone,
						Duration: "0.2s",
					},
					CreatedAt: now.Add(-10 * time.Second),
				},
				{
					ID:        "a-typo",
					TurnID:    "t-typo",
					Kind:      client.ItemAssistantMessage,
					Markdown:  assistantMD,
					CreatedAt: now,
				},
			}, nil, false)
			tt.Advance(350 * time.Millisecond)
			settleFrames(tt)

			if !tt.HasText(userMsg) || !tt.HasText("配色与字重层级") {
				t.Fatalf("%s: expected rendered user bubble and assistant heading; texts=%v", vp.name, tt.Texts())
			}
			assertNoReactiveViolations(t, tt)
		})
	}
}

func TestDesignCraftInvariants(t *testing.T) {
	// 1. Concentric corner radius math across tracks, menus, and controls.
	if rheaRadiusField-2 != rheaRadiusControl {
		t.Errorf("segmented track radius (%v) - pad (2) != control radius (%v)", rheaRadiusField, rheaRadiusControl)
	}
	if rheaRadiusPopover-4 != rheaRadiusControl {
		t.Errorf("popover radius (%v) - pad (4) != control radius (%v)", rheaRadiusPopover, rheaRadiusControl)
	}

	// 2. Ocean-blue accent and coastal reasoning hue remain cool blue/cyan in both themes.
	for _, tc := range []struct {
		name  string
		theme *myui.Theme
	}{
		{"light", LightTheme()},
		{"dark", DarkTheme()},
	} {
		accent := tc.theme.Resolve(colAccentTint)
		if !(accent.B > accent.R && accent.B > accent.G) {
			t.Errorf("%s colAccentTint %s must stay in the ocean-blue family", tc.name, hexColor(accent))
		}
		reasoning := tc.theme.Resolve(colUsageReasoning)
		if !(reasoning.B > reasoning.R && reasoning.G > reasoning.R) {
			t.Errorf("%s colUsageReasoning %s must stay in the cool cyan family", tc.name, hexColor(reasoning))
		}
	}

	// 3. Sentence-case English section/eyebrow labels.
	for _, lbl := range []struct {
		name, val string
	}{
		{"ApproveEyebrow", copyEN.ApproveEyebrow},
		{"SettingsGroupPersonal", copyEN.SettingsGroupPersonal},
		{"SettingsGroupDevices", copyEN.SettingsGroupDevices},
	} {
		if lbl.val == strings.ToUpper(lbl.val) {
			t.Errorf("English label %s = %q must use sentence case", lbl.name, lbl.val)
		}
	}

	// 4. Direct placeholders without trailing ellipses.
	for _, ph := range []string{
		copyZH.ComposerHint, copyZH.ComposerHintShort,
		copyEN.ComposerHint, copyEN.ComposerHintShort,
		copyZH.SearchPaletteHint, copyEN.SearchPaletteHint,
		copyZH.SearchHostHint, copyEN.SearchHostHint,
		copyZH.BrowseDirHint, copyEN.BrowseDirHint,
		copyZH.SearchModelsFmt, copyEN.SearchModelsFmt,
		copyZH.SearchFavModels, copyEN.SearchFavModels,
		findPlaceholderCopy[LangZH], findPlaceholderCopy[LangEN],
	} {
		if strings.HasSuffix(ph, "…") || strings.HasSuffix(ph, "...") {
			t.Errorf("placeholder %q must not end with an ellipsis", ph)
		}
	}

	// 5. Concise single-clause setting subtitles end cleanly without trailing periods.
	for _, sub := range []string{
		copyZH.ThemeModeSub, copyEN.ThemeModeSub,
		copyZH.LanguageSub, copyEN.LanguageSub,
		copyZH.DevicesSub, copyEN.DevicesSub,
		appZoomSub[LangZH], appZoomSub[LangEN],
		appTextSizeSub[LangZH], appTextSizeSub[LangEN],
		appCodeSizeSub[LangZH], appCodeSizeSub[LangEN],
		appAlwaysTopSub[LangZH], appAlwaysTopSub[LangEN],
		appMotionSub[LangZH], appMotionSub[LangEN],
	} {
		if strings.HasSuffix(sub, ".") || strings.HasSuffix(sub, "。") {
			t.Errorf("short setting subtitle %q must not end with a trailing period", sub)
		}
	}
}
