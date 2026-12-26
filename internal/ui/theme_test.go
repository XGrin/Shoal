package ui

import (
	"fmt"
	"math"
	"testing"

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
				{"colCanvasSubtle", colCanvasSubtle},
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
				{"colCanvasSubtle", colCanvasSubtle},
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
	// Verify tightened Linear × macOS corner radius ladder while keeping composer untouched.
	if rheaRadiusKeycap != 5 || rheaRadiusControl != 7 || rheaRadiusField != 9 ||
		rheaRadiusPopover != 12 || rheaRadiusPane != 14 || rheaRadiusComposer != 20 {
		t.Errorf("radius scale = (%v,%v,%v,%v,%v,%v), want (5,7,9,12,14,20)",
			rheaRadiusKeycap, rheaRadiusControl, rheaRadiusField,
			rheaRadiusPopover, rheaRadiusPane, rheaRadiusComposer)
	}

	for _, tc := range []struct {
		name  string
		theme *myui.Theme
	}{
		{"light", LightTheme()},
		{"dark", DarkTheme()},
	} {
		shell := tc.theme.Resolve(colShellBg)
		subtle := tc.theme.Resolve(colCanvasSubtle)
		canvas := tc.theme.Resolve(colCanvasBg)
		raised := tc.theme.Resolve(colSurfaceRaised)
		secBg := tc.theme.Resolve(colSecondaryBtnBg)
		secBorder := tc.theme.Resolve(colSecondaryBtnBorder)
		primBg := tc.theme.Resolve(colPrimaryBg)
		primInk := tc.theme.Resolve(colPrimaryInk)
		primDisBg := tc.theme.Resolve(colPrimaryDisabledBg)
		primDisInk := tc.theme.Resolve(colPrimaryDisabledInk)
		primDisBorder := tc.theme.Resolve(colPrimaryDisabledBorder)

		if shell == canvas || shell == subtle || subtle == canvas {
			t.Errorf("%s surface hierarchy must stay tonally distinct: shell=%s subtle=%s canvas=%s",
				tc.name, hexColor(shell), hexColor(subtle), hexColor(canvas))
		}
		if tc.theme.Dark && (raised == canvas || raised == shell) {
			t.Errorf("dark raised surface (%s) must stand out above canvas (%s) and shell (%s)",
				hexColor(raised), hexColor(canvas), hexColor(shell))
		}
		if secBorder.A == 0 || primDisBorder.A == 0 {
			t.Errorf("%s button borders must be visible: secondary=%d disabled=%d", tc.name, secBorder.A, primDisBorder.A)
		}
		if tc.theme.Resolve(colSecondaryBtnShadow.Color).A == 0 || colSecondaryBtnShadow.Blur <= 0 {
			t.Errorf("%s secondary button shadow must be non-empty", tc.name)
		}
		if primDisBg == primBg || primDisInk == primInk {
			t.Errorf("%s primary disabled tokens must differ from enabled primary tokens", tc.name)
		}
		hoverOverCanvas := compositeOver(tc.theme.Resolve(colRowHover), canvas)
		if hoverOverCanvas == tc.theme.Resolve(colSurfaceSubtle) {
			t.Errorf("%s colRowHover over canvas (%s) must remain visually distinct from colSurfaceSubtle", tc.name, hexColor(hoverOverCanvas))
		}
		if r := contrastRatio(tc.theme.Text, canvas); r < 10 {
			t.Errorf("%s body text on canvas contrast = %.2f:1, want >= 10:1", tc.name, r)
		}
		if r := contrastRatio(tc.theme.Text, raised); r < 10 {
			t.Errorf("%s body text on raised surface contrast = %.2f:1, want >= 10:1", tc.name, r)
		}
		if r := contrastRatio(tc.theme.Text, secBg); r < 10 {
			t.Errorf("%s elevated secondary button text contrast = %.2f:1, want >= 10:1", tc.name, r)
		}
		if r := contrastRatio(primInk, primBg); r < 10 {
			t.Errorf("%s primary CTA text contrast = %.2f:1, want >= 10:1", tc.name, r)
		}
		if r := contrastRatio(tc.theme.Resolve(colTextSecondary), canvas); r < 4.5 {
			t.Errorf("%s secondary text on canvas contrast = %.2f:1, want >= 4.5:1", tc.name, r)
		}
		if r := contrastRatio(tc.theme.Resolve(colTextSecondary), subtle); r < 4.5 {
			t.Errorf("%s secondary text on subtle canvas contrast = %.2f:1, want >= 4.5:1", tc.name, r)
		}
		if r := contrastRatio(primInk, tc.theme.Danger); r < 4.5 {
			t.Errorf("%s solid destructive CTA text contrast = %.2f:1, want >= 4.5:1", tc.name, r)
		}
		dangerBg := compositeOver(tc.theme.Resolve(colDangerWash), raised)
		if r := contrastRatio(tc.theme.Resolve(colDangerInk), dangerBg); r < 4.5 {
			t.Errorf("%s soft destructive text contrast = %.2f:1, want >= 4.5:1", tc.name, r)
		}
	}
}

func TestButtonPrimitivesDedicatedDisabledSurfaceAndInteraction(t *testing.T) {
	colorNear := func(gotR, gotG, gotB uint8, want s.Color) bool {
		diff := func(a, b uint8) int {
			d := int(a) - int(b)
			if d < 0 {
				return -d
			}
			return d
		}
		return diff(gotR, want.R) <= 4 && diff(gotG, want.G) <= 4 && diff(gotB, want.B) <= 4
	}

	for _, tc := range []struct {
		name  string
		theme *myui.Theme
	}{
		{"light", LightTheme()},
		{"dark", DarkTheme()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clicks := 0
			disabled := myui.NewSignal(true)
			var ctx *myui.Context
			tt := myui.NewTester(func() {
				ctx = myui.Current()
				ctx.SetTheme(tc.theme)
				myui.Column().Style(
					s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Gap(12),
					s.Background(colCanvasBg),
				).Children(func() {
					primaryButton("Save Changes", 30, func() { clicks++ }).Disabled(disabled.Get)
					secondaryButton("Retry Action", 30, func() { clicks++ }).Disabled(disabled.Get)
					softDestructiveButton("Remove Item", 28, func() { clicks++ }).Disabled(disabled.Get)
					ghostButton("Show More", 24, func() { clicks++ }).Disabled(disabled.Get)
				})
			}, 360, 260)
			defer tt.Close()
			tt.Frame()

			// Disabled Primary must render the dedicated colPrimaryDisabledBg fill,
			// never a half-opacity blend of colPrimaryBg over canvas.
			wantDisBg := tc.theme.Resolve(colPrimaryDisabledBg)
			bounds, ok := tt.Find("Save Changes")
			if !ok {
				t.Fatal("missing Save Changes button bounds")
			}
			img := tt.Image()
			px := img.RGBAAt(int(bounds.X+3), int(bounds.Y+bounds.H/2))
			if !colorNear(px.R, px.G, px.B, wantDisBg) {
				t.Errorf("%s disabled primary face = #%02x%02x%02x, want %s",
					tc.name, px.R, px.G, px.B, hexColor(wantDisBg))
			}

			// Disabled Secondary also switches cleanly to colPrimaryDisabledBg.
			secBounds, ok := tt.Find("Retry Action")
			if !ok {
				t.Fatal("missing Retry Action button bounds")
			}
			secPx := img.RGBAAt(int(secBounds.X+3), int(secBounds.Y+secBounds.H/2))
			if !colorNear(secPx.R, secPx.G, secPx.B, wantDisBg) {
				t.Errorf("%s disabled secondary face = #%02x%02x%02x, want %s",
					tc.name, secPx.R, secPx.G, secPx.B, hexColor(wantDisBg))
			}

			// Disabled buttons must ignore clicks.
			tt.Click("Save Changes")
			tt.Click("Retry Action")
			tt.Click("Remove Item")
			tt.Click("Show More")
			tt.Frame()
			if clicks != 0 {
				t.Fatalf("disabled buttons fired %d clicks, want 0", clicks)
			}

			// Re-enable and verify enabled Primary and Elevated Secondary surfaces + clicks.
			ctx.Post(func() { disabled.Set(false) })
			tt.Frame()
			tt.Frame()
			img = tt.Image()
			wantPrimBg := tc.theme.Resolve(colPrimaryBg)
			px = img.RGBAAt(int(bounds.X+3), int(bounds.Y+bounds.H/2))
			if !colorNear(px.R, px.G, px.B, wantPrimBg) {
				t.Errorf("%s enabled primary face = #%02x%02x%02x, want %s",
					tc.name, px.R, px.G, px.B, hexColor(wantPrimBg))
			}
			wantSecBg := tc.theme.Resolve(colSecondaryBtnBg)
			secPx = img.RGBAAt(int(secBounds.X+3), int(secBounds.Y+secBounds.H/2))
			if !colorNear(secPx.R, secPx.G, secPx.B, wantSecBg) {
				t.Errorf("%s enabled secondary face = #%02x%02x%02x, want %s",
					tc.name, secPx.R, secPx.G, secPx.B, hexColor(wantSecBg))
			}

			tt.Click("Save Changes")
			tt.Click("Retry Action")
			tt.Click("Remove Item")
			tt.Click("Show More")
			tt.Frame()
			if clicks != 4 {
				t.Fatalf("enabled buttons fired %d clicks, want 4", clicks)
			}
		})
	}
}

func TestEmptyMessageIconBoxCentersInUnalignedColumn(t *testing.T) {
	const width = 320
	var container myui.Element
	tt := myui.NewTester(func() {
		ctx := myui.Current()
		ctx.SetTheme(LightTheme())
		container = myui.Column().Style(
			s.Width(width), s.Height(200), s.Gap(12),
			s.Background(colCanvasBg),
		)
		container.Children(func() {
			emptyMessage(icSearch, "No matching settings", "Try another query")
		})
	}, width, 200)
	defer tt.Close()
	tt.Frame()

	// Find the rendered colCanvasSubtle (#fafafa) 40×40 icon box pixels along y=20
	// and verify the icon well is horizontally centered inside the 320 DIP column.
	wantBg := LightTheme().Resolve(colCanvasSubtle)
	img := tt.Image()
	minX, maxX := width, -1
	for x := 0; x < width; x++ {
		px := img.RGBAAt(x, 20)
		if px.R == wantBg.R && px.G == wantBg.G && px.B == wantBg.B {
			if x < minX {
				minX = x
			}
			if x > maxX {
				maxX = x
			}
		}
	}
	if maxX < 0 {
		t.Fatalf("expected colCanvasSubtle (%s) pixels for emptyMessage icon well at y=20", hexColor(wantBg))
	}
	center := float64(minX+maxX) / 2
	if math.Abs(center-width/2.0) > 2.0 {
		t.Fatalf("emptyMessage icon box x-span [%d..%d] center=%.1f, want centered near %.1f", minX, maxX, center, width/2.0)
	}
}
