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

func baseFontSize() float32 {
	if runtime.GOOS == "darwin" {
		return 13
	}
	return 14
}

// LightTheme builds Shoal's quiet neutral paper palette: white raised surfaces,
// hairline borders, and monochrome primary controls.
func LightTheme() *myui.Theme {
	return &myui.Theme{
		Dark:            false,
		Background:      s.Hex("#f5f5f7"),
		Surface:         s.Hex("#ffffff"),
		SurfaceHover:    s.RGBA(0, 0, 0, 0.05),
		SurfacePressed:  s.RGBA(0, 0, 0, 0.09),
		Border:          s.RGBA(0, 0, 0, 0.13),
		BorderStrong:    s.RGBA(0, 0, 0, 0.24),
		Text:            s.Hex("#1b1b1d"),
		TextMuted:       s.RGBA(27, 27, 29, 0.56),
		Accent:          s.Hex("#1b1b1d"),
		AccentHover:     s.Hex("#2e2e32"),
		AccentPressed:   s.Hex("#09090b"),
		AccentText:      s.Hex("#ffffff"),
		InactiveAccent:  s.Hex("#71717a"),
		Danger:          s.Hex("#dc2626"),
		Warning:         s.Hex("#b4690e"),
		Success:         s.Hex("#16a34a"),
		Selection:       s.RGBA(110, 126, 168, 0.22),
		Focus:           s.RGBA(110, 126, 168, 0.55),
		FocusRingWidth:  2,
		FocusRingOffset: 1,
		Scrollbar:       s.RGBA(27, 27, 29, 0.24),
		ScrollbarWidth:  6,
		Radius:          8,
		FontSize:        baseFontSize(),
		Spacing:         4,
	}
}

// DarkTheme builds Shoal's quiet deep-obsidian palette: depth communicated by
// light surface steps and faint white hairlines, with near-white monochrome primary actions.
func DarkTheme() *myui.Theme {
	return &myui.Theme{
		Dark:            true,
		Background:      s.Hex("#0b0b0d"),
		Surface:         s.Hex("#161619"),
		SurfaceHover:    s.RGBA(255, 255, 255, 0.06),
		SurfacePressed:  s.RGBA(255, 255, 255, 0.10),
		Border:          s.RGBA(255, 255, 255, 0.09),
		BorderStrong:    s.RGBA(255, 255, 255, 0.20),
		Text:            s.Hex("#ededef"),
		TextMuted:       s.RGBA(237, 237, 239, 0.56),
		Accent:          s.Hex("#ececee"),
		AccentHover:     s.Hex("#ffffff"),
		AccentPressed:   s.Hex("#d4d4d8"),
		AccentText:      s.Hex("#0b0b0d"),
		InactiveAccent:  s.Hex("#71717a"),
		Danger:          s.Hex("#f87171"),
		Warning:         s.Hex("#f5b942"),
		Success:         s.Hex("#34d399"),
		Selection:       s.RGBA(146, 162, 198, 0.28),
		Focus:           s.RGBA(146, 162, 198, 0.56),
		FocusRingWidth:  2,
		FocusRingOffset: 1,
		Scrollbar:       s.RGBA(237, 237, 239, 0.24),
		ScrollbarWidth:  6,
		Radius:          8,
		FontSize:        baseFontSize(),
		Spacing:         4,
	}
}

// Adaptive semantic tokens following Zeron's achromatic surface hierarchy.
var (
	colCanvasBg      = s.LightDark(s.Hex("#f6f6f7"), s.Hex("#0b0b0d"))
	colSidebarBg     = s.LightDark(s.Hex("#ededf0"), s.Hex("#121215"))
	colPanelBg       = s.LightDark(s.Hex("#f2f2f4"), s.Hex("#111114"))
	colSurfaceRaised = s.LightDark(s.Hex("#ffffff"), s.Hex("#16161a"))
	colSurfaceSubtle = s.LightDark(s.RGBA(0, 0, 0, 0.035), s.RGBA(255, 255, 255, 0.04))
	colComposerBg    = s.LightDark(s.Hex("#ffffff"), s.Hex("#151518"))
	colComposerEdge  = s.LightDark(s.RGBA(0, 0, 0, 0.12), s.RGBA(255, 255, 255, 0.11))
	colUserBubble    = s.LightDark(s.RGBA(0, 0, 0, 0.065), s.RGBA(255, 255, 255, 0.08))
	colRowSelected   = s.LightDark(s.RGBA(0, 0, 0, 0.08), s.RGBA(255, 255, 255, 0.09))
	colRowHover      = s.LightDark(s.RGBA(0, 0, 0, 0.045), s.RGBA(255, 255, 255, 0.055))
	colBarHover      = s.LightDark(s.RGBA(0, 0, 0, 0.06), s.RGBA(255, 255, 255, 0.09))
	colBarPressed    = s.LightDark(s.RGBA(0, 0, 0, 0.10), s.RGBA(255, 255, 255, 0.14))
	colBarInk        = s.LightDark(s.RGBA(27, 27, 29, 0.62), s.RGBA(237, 237, 239, 0.58))
	colHairline      = s.LightDark(s.RGBA(0, 0, 0, 0.09), s.RGBA(255, 255, 255, 0.08))
	colHairlineFirm  = s.LightDark(s.RGBA(0, 0, 0, 0.15), s.RGBA(255, 255, 255, 0.14))
	colTextSecondary = s.LightDark(s.RGBA(27, 27, 29, 0.62), s.RGBA(237, 237, 239, 0.60))
	colTextTertiary  = s.LightDark(s.RGBA(27, 27, 29, 0.42), s.RGBA(237, 237, 239, 0.40))
	colPrimaryBg     = s.LightDark(s.Hex("#1b1b1d"), s.Hex("#ececee"))
	colPrimaryHover  = s.LightDark(s.Hex("#2e2e32"), s.Hex("#ffffff"))
	colPrimaryInk    = s.LightDark(s.Hex("#ffffff"), s.Hex("#0b0b0d"))
	colClaudeMark    = s.LightDark(s.Hex("#c96442"), s.Hex("#d97757"))
	colDangerWash    = s.LightDark(s.RGBA(220, 38, 38, 0.08), s.RGBA(248, 113, 113, 0.12))
	colWarnWash      = s.LightDark(s.RGBA(180, 105, 14, 0.08), s.RGBA(245, 185, 66, 0.11))
	colComposerLift  = s.BoxShadow{Y: 8, Blur: 28, Color: s.LightDark(s.RGBA(0, 0, 0, 0.08), s.RGBA(0, 0, 0, 0.45))}
	colMenuShadow    = s.BoxShadow{Y: 14, Blur: 40, Color: s.LightDark(s.RGBA(0, 0, 0, 0.14), s.RGBA(0, 0, 0, 0.55))}
)
