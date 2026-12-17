package ui

import (
	"fmt"
	"math"
	"testing"

	s "github.com/egoist/mygo/style"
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
