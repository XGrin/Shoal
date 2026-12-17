package ui

import (
	"runtime"

	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

// ThemeMode selects whether Shoal follows the OS appearance or pins light/dark.
type ThemeMode int

const (
	ThemeSystem ThemeMode = iota
	ThemeLight
	ThemeDark
)

const (
	canvasLight = "#f9f9fa"
	canvasDark  = "#2f2f33"
	// WindowBackground keeps the native window in sync with the first painted frame.
	WindowBackground = "light-dark(" + canvasLight + ", " + canvasDark + ")"
)

func baseFontSize() float32 {
	if runtime.GOOS == "darwin" {
		return 13
	}
	return 14
}

// LightTheme builds Shoal's quiet neutral paper palette: white raised surfaces,
// hairline borders, and monochrome primary controls matching Zeron's airy daylight canvas.
func LightTheme() *myui.Theme {
	return &myui.Theme{
		Dark:            false,
		Background:      s.Hex(canvasLight),
		Surface:         s.Hex("#ffffff"),
		SurfaceHover:    s.RGBA(0, 0, 0, 0.045),
		SurfacePressed:  s.RGBA(0, 0, 0, 0.085),
		Border:          s.RGBA(0, 0, 0, 0.09),
		BorderStrong:    s.RGBA(0, 0, 0, 0.18),
		Text:            s.Hex("#1b1b1e"),
		TextMuted:       s.RGBA(27, 27, 30, 0.56),
		Accent:          s.Hex("#1b1b1e"),
		AccentHover:     s.Hex("#2e2e33"),
		AccentPressed:   s.Hex("#09090b"),
		AccentText:      s.Hex("#ffffff"),
		InactiveAccent:  s.Hex("#71717a"),
		Danger:          s.Hex("#c82020"),
		Warning:         s.Hex("#b4690e"),
		Success:         s.Hex("#16a34a"),
		Selection:       s.RGBA(110, 126, 168, 0.22),
		Focus:           s.RGBA(110, 126, 168, 0.55),
		FocusRingWidth:  2,
		FocusRingOffset: 1,
		Scrollbar:       s.RGBA(27, 27, 30, 0.18),
		ScrollbarWidth:  3,
		ScrollbarStyle: myui.ScrollbarStyle{
			ThumbWidth: 3,
			MinLength:  24,
			Hover:      s.RGBA(27, 27, 30, 0.32),
			Active:     s.RGBA(27, 27, 30, 0.46),
		},
		Radius:   8,
		FontSize: baseFontSize(),
		Spacing:  4,
	}
}

// DarkTheme builds Shoal's quiet warm-charcoal palette matching Zeron's layered dark surfaces:
// depth is communicated through subtle tonal elevation rather than harsh pure-black contrast.
func DarkTheme() *myui.Theme {
	return &myui.Theme{
		Dark:            true,
		Background:      s.Hex(canvasDark),
		Surface:         s.Hex("#303034"),
		SurfaceHover:    s.RGBA(255, 255, 255, 0.06),
		SurfacePressed:  s.RGBA(255, 255, 255, 0.10),
		Border:          s.RGBA(255, 255, 255, 0.08),
		BorderStrong:    s.RGBA(255, 255, 255, 0.16),
		Text:            s.Hex("#ededef"),
		TextMuted:       s.RGBA(237, 237, 239, 0.58),
		Accent:          s.Hex("#ececee"),
		AccentHover:     s.Hex("#ffffff"),
		AccentPressed:   s.Hex("#d4d4d8"),
		AccentText:      s.Hex("#18181b"),
		InactiveAccent:  s.Hex("#71717a"),
		Danger:          s.Hex("#ff9393"),
		Warning:         s.Hex("#f5b942"),
		Success:         s.Hex("#34d399"),
		Selection:       s.RGBA(146, 162, 198, 0.28),
		Focus:           s.RGBA(146, 162, 198, 0.56),
		FocusRingWidth:  2,
		FocusRingOffset: 1,
		Scrollbar:       s.RGBA(237, 237, 239, 0.18),
		ScrollbarWidth:  3,
		ScrollbarStyle: myui.ScrollbarStyle{
			ThumbWidth: 3,
			MinLength:  24,
			Hover:      s.RGBA(237, 237, 239, 0.32),
			Active:     s.RGBA(237, 237, 239, 0.46),
		},
		Radius:   8,
		FontSize: baseFontSize(),
		Spacing:  4,
	}
}

// Adaptive semantic tokens following Zeron's framed achromatic surface hierarchy.
var (
	colCanvasBg        = s.LightDark(s.Hex(canvasLight), s.Hex(canvasDark))
	colCanvasBgClear   = colCanvasBg.Alpha(0)
	colCanvasBgMidFade = colCanvasBg.Alpha(0.84)
	colSurfaceRaised   = s.LightDark(s.Hex("#ffffff"), s.Hex("#35353a"))
	colSurfaceSubtle   = s.LightDark(s.RGBA(0, 0, 0, 0.032), s.RGBA(255, 255, 255, 0.045))
	colComposerBg      = s.LightDark(s.Hex("#ffffff"), s.Hex("#27272b"))
	colComposerEdge    = s.LightDark(s.RGBA(0, 0, 0, 0.10), s.RGBA(255, 255, 255, 0.10))
	colUserBubble      = s.LightDark(s.RGBA(0, 0, 0, 0.06), s.RGBA(255, 255, 255, 0.08))
	selectionLight     = s.Hex("#f0f0f2")
	selectionDark      = s.Hex("#45454a")
	colRowSelected     = s.LightDark(selectionLight, selectionDark)
	colRowHover        = s.LightDark(s.RGBA(0, 0, 0, 0.042), s.RGBA(255, 255, 255, 0.055))
	colBarHover        = colRowHover
	colBarPressed      = s.LightDark(s.RGBA(0, 0, 0, 0.10), s.RGBA(255, 255, 255, 0.13))
	colBarInk          = s.LightDark(s.RGBA(27, 27, 30, 0.62), s.RGBA(237, 237, 239, 0.62))
	colHairline        = s.LightDark(s.RGBA(0, 0, 0, 0.075), s.RGBA(255, 255, 255, 0.075))
	colHairlineFirm    = s.LightDark(s.RGBA(0, 0, 0, 0.13), s.RGBA(255, 255, 255, 0.13))
	colTextSecondary   = s.LightDark(s.RGBA(27, 27, 30, 0.62), s.RGBA(237, 237, 239, 0.64))
	colTextTertiary    = s.LightDark(s.RGBA(27, 27, 30, 0.42), s.RGBA(237, 237, 239, 0.42))
	colPrimaryBg       = s.LightDark(s.Hex("#1b1b1e"), s.Hex("#ececee"))
	colPrimaryHover    = s.LightDark(s.Hex("#2e2e33"), s.Hex("#ffffff"))
	colPrimaryInk      = s.LightDark(s.Hex("#ffffff"), s.Hex("#18181b"))
	colClaudeMark      = s.LightDark(s.Hex("#c96442"), s.Hex("#d97757"))
	colAccentTint      = s.LightDark(s.Hex("#6d4aff"), s.Hex("#9375ff"))
	colKeycapBg        = s.LightDark(s.RGBA(0, 0, 0, 0.055), s.RGBA(255, 255, 255, 0.08))
	colBackdrop        = s.LightDark(s.RGBA(0, 0, 0, 0.22), s.RGBA(0, 0, 0, 0.45))
	colDangerWash      = s.LightDark(s.RGBA(200, 32, 32, 0.08), s.RGBA(255, 147, 147, 0.13))
	colWarnWash        = s.LightDark(s.RGBA(180, 105, 14, 0.08), s.RGBA(245, 185, 66, 0.11))
	colComposerLift    = s.BoxShadow{Y: 6, Blur: 22, Color: s.LightDark(s.RGBA(0, 0, 0, 0.06), s.RGBA(0, 0, 0, 0.30))}
	colMenuShadow      = s.BoxShadow{Y: 14, Blur: 36, Color: s.LightDark(s.RGBA(0, 0, 0, 0.14), s.RGBA(0, 0, 0, 0.48))}
	// colSpinner is the working indicator's own Shoal blue: the accent tint keeps
	// tinting GitHub labels, the composer underline and sidebar highlights.
	// colSpinnerPulse is what its stretched arc fades toward in each appearance.
	colSpinner      = s.LightDark(s.Hex("#2563eb"), s.Hex("#6aa6ff"))
	colSpinnerPulse = s.LightDark(s.Hex("#000000"), s.Hex("#ffffff"))
)
