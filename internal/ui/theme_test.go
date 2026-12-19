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

func TestRheaThemeSurfaceHierarchyAndContrast(t *testing.T) {
	for _, tc := range []struct {
		name  string
		theme *myui.Theme
	}{
		{"light", LightTheme()},
		{"dark", DarkTheme()},
	} {
		shell := tc.theme.Resolve(colShellBg)
		canvas := tc.theme.Resolve(colCanvasBg)
		if shell == canvas {
			t.Errorf("%s shell (%s) and inset canvas (%s) should stay tonally distinct", tc.name, hexColor(shell), hexColor(canvas))
		}
		if r := contrastRatio(tc.theme.Text, canvas); r < 10 {
			t.Errorf("%s body text on canvas contrast = %.2f:1, want >= 10:1", tc.name, r)
		}
		if r := contrastRatio(tc.theme.Resolve(colPrimaryInk), tc.theme.Resolve(colPrimaryBg)); r < 10 {
			t.Errorf("%s primary CTA text contrast = %.2f:1, want >= 10:1", tc.name, r)
		}
		if r := contrastRatio(tc.theme.Resolve(colTextSecondary), canvas); r < 4.5 {
			t.Errorf("%s secondary text on canvas contrast = %.2f:1, want >= 4.5:1", tc.name, r)
		}
	}
}
