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
	shellLight  = "#f5f5f6"
	shellDark   = "#171717"
	canvasLight = "#ffffff"
	canvasDark  = "#0a0a0a"
	// WindowBackground keeps the native window chrome in sync with the outer Rhea shell.
	WindowBackground = "light-dark(" + shellLight + ", " + shellDark + ")"
)

func baseFontSize() float32 {
	if runtime.GOOS == "darwin" {
		return 13
	}
	return 14
}

// LightTheme builds Shoal's shadcn/ui Rhea Neutral light palette: crisp white
// inset workbenches floating over a quiet neutral shell with soft hairlines.
func LightTheme() *myui.Theme {
	return &myui.Theme{
		Dark:            false,
		Background:      s.Hex(canvasLight),
		Surface:         s.Hex("#ffffff"),
		SurfaceHover:    s.RGBA(10, 10, 10, 0.045),
		SurfacePressed:  s.RGBA(10, 10, 10, 0.09),
		Border:          s.RGBA(10, 10, 10, 0.08),
		BorderStrong:    s.RGBA(10, 10, 10, 0.14),
		Text:            s.Hex("#0a0a0a"),
		TextMuted:       s.Hex("#636363"),
		Accent:          s.Hex("#171717"),
		AccentHover:     s.Hex("#2e2e2e"),
		AccentPressed:   s.Hex("#0a0a0a"),
		AccentText:      s.Hex("#fafafa"),
		InactiveAccent:  s.Hex("#737373"),
		Danger:          s.Hex("#b91c1c"),
		Warning:         s.Hex("#8a4b08"),
		Success:         s.Hex("#116932"),
		Selection:       s.RGBA(110, 126, 168, 0.22),
		Focus:           s.Hex("#525252"),
		FocusRingWidth:  2,
		FocusRingOffset: 1,
		Scrollbar:       s.RGBA(10, 10, 10, 0.16),
		ScrollbarWidth:  3,
		ScrollbarStyle: myui.ScrollbarStyle{
			ThumbWidth: 3,
			MinLength:  24,
			Hover:      s.RGBA(10, 10, 10, 0.30),
			Active:     s.RGBA(10, 10, 10, 0.44),
		},
		Radius:   10,
		FontSize: baseFontSize(),
		Spacing:  4,
	}
}

// DarkTheme builds Shoal's shadcn/ui Rhea Neutral dark palette: deep obsidian
// inset canvases paired with elevated neutral-900 cards and subtle white hairlines.
func DarkTheme() *myui.Theme {
	return &myui.Theme{
		Dark:            true,
		Background:      s.Hex(canvasDark),
		Surface:         s.Hex("#171717"),
		SurfaceHover:    s.RGBA(255, 255, 255, 0.06),
		SurfacePressed:  s.RGBA(255, 255, 255, 0.11),
		Border:          s.RGBA(255, 255, 255, 0.10),
		BorderStrong:    s.RGBA(255, 255, 255, 0.16),
		Text:            s.Hex("#fafafa"),
		TextMuted:       s.Hex("#a3a3a3"),
		Accent:          s.Hex("#e5e5e5"),
		AccentHover:     s.Hex("#ffffff"),
		AccentPressed:   s.Hex("#d4d4d4"),
		AccentText:      s.Hex("#171717"),
		InactiveAccent:  s.Hex("#737373"),
		Danger:          s.Hex("#ff8587"),
		Warning:         s.Hex("#f5b942"),
		Success:         s.Hex("#34d399"),
		Selection:       s.RGBA(146, 162, 198, 0.28),
		Focus:           s.Hex("#a3a3a3"),
		FocusRingWidth:  2,
		FocusRingOffset: 1,
		Scrollbar:       s.RGBA(250, 250, 250, 0.18),
		ScrollbarWidth:  3,
		ScrollbarStyle: myui.ScrollbarStyle{
			ThumbWidth: 3,
			MinLength:  24,
			Hover:      s.RGBA(250, 250, 250, 0.32),
			Active:     s.RGBA(250, 250, 250, 0.46),
		},
		Radius:   10,
		FontSize: baseFontSize(),
		Spacing:  4,
	}
}

// Adaptive semantic tokens implementing shadcn/ui Rhea Neutral (preset b27GcrRo).
var (
	colShellBg         = s.LightDark(s.Hex(shellLight), s.Hex(shellDark))
	colCanvasBg        = s.LightDark(s.Hex(canvasLight), s.Hex(canvasDark))
	colGroupedCanvasBg = s.LightDark(s.Hex(shellLight), s.Hex(canvasDark))
	colCanvasBgClear   = colCanvasBg.Alpha(0)
	colCanvasBgMidFade = colCanvasBg.Alpha(0.86)
	colSurfaceRaised   = s.LightDark(s.Hex("#ffffff"), s.Hex("#171717"))
	colSurfaceSubtle   = s.LightDark(s.Hex("#f4f4f5"), s.Hex("#262626"))
	colComposerBg      = s.LightDark(s.Hex("#ffffff"), s.Hex("#171717"))
	colComposerEdge    = s.LightDark(s.RGBA(10, 10, 10, 0.11), s.RGBA(255, 255, 255, 0.12))
	colFocusBorder     = s.LightDark(s.RGBA(10, 10, 10, 0.50), s.RGBA(255, 255, 255, 0.42))
	colControlBorder   = s.LightDark(s.RGBA(10, 10, 10, 0.46), s.RGBA(255, 255, 255, 0.38))
	colUserBubble      = s.LightDark(s.Hex("#f4f4f5"), s.Hex("#262626"))
	selectionLight     = s.Hex("#e9e9ec")
	selectionDark      = s.Hex("#262626")
	colRowSelected     = s.LightDark(selectionLight, selectionDark)
	colRowHover        = s.LightDark(s.RGBA(10, 10, 10, 0.045), s.RGBA(255, 255, 255, 0.06))
	colBarHover        = colRowHover
	colBarPressed      = s.LightDark(s.RGBA(10, 10, 10, 0.09), s.RGBA(255, 255, 255, 0.11))
	colBarInk          = s.LightDark(s.Hex("#525252"), s.Hex("#a3a3a3"))
	colHairline        = s.LightDark(s.RGBA(10, 10, 10, 0.08), s.RGBA(255, 255, 255, 0.10))
	colHairlineFirm    = s.LightDark(s.RGBA(10, 10, 10, 0.14), s.RGBA(255, 255, 255, 0.16))
	colTextSecondary   = s.LightDark(s.Hex("#525252"), s.Hex("#a3a3a3"))
	colTextTertiary    = s.LightDark(s.Hex("#636363"), s.Hex("#969696"))
	colPrimaryBg       = s.LightDark(s.Hex("#171717"), s.Hex("#e5e5e5"))
	colPrimaryHover    = s.LightDark(s.Hex("#2e2e2e"), s.Hex("#ffffff"))
	colPrimaryInk      = s.LightDark(s.Hex("#fafafa"), s.Hex("#171717"))
	colClaudeMark      = s.LightDark(s.Hex("#c96442"), s.Hex("#d97757"))
	colAccentTint      = s.LightDark(s.Hex("#5b37f0"), s.Hex("#a88fff"))
	colKeycapBg        = s.LightDark(s.RGBA(10, 10, 10, 0.05), s.RGBA(255, 255, 255, 0.08))
	colBackdrop        = s.LightDark(s.RGBA(0, 0, 0, 0.24), s.RGBA(0, 0, 0, 0.56))
	colDangerWash      = s.LightDark(s.RGBA(220, 38, 38, 0.09), s.RGBA(255, 100, 103, 0.16))
	colWarnWash        = s.LightDark(s.RGBA(180, 105, 14, 0.10), s.RGBA(245, 185, 66, 0.15))
	colSuccessWash     = s.LightDark(s.RGBA(22, 163, 74, 0.10), s.RGBA(52, 211, 153, 0.15))
	colTabTrack        = s.LightDark(s.Hex("#f4f4f5"), s.Hex("#1b1b1d"))
	colTabActive       = s.LightDark(s.Hex("#ffffff"), s.Hex("#2e2e32"))
	colPaneShadow      = s.BoxShadow{Y: 1, Blur: 4, Color: s.LightDark(s.RGBA(0, 0, 0, 0.045), s.RGBA(0, 0, 0, 0.35))}
	colTabShadow       = s.BoxShadow{Y: 1, Blur: 2, Color: s.LightDark(s.RGBA(0, 0, 0, 0.07), s.RGBA(0, 0, 0, 0.42))}
	colComposerLift    = s.BoxShadow{Y: 6, Blur: 20, Color: s.LightDark(s.RGBA(0, 0, 0, 0.06), s.RGBA(0, 0, 0, 0.40))}
	colMenuShadow      = s.BoxShadow{Y: 12, Blur: 32, Color: s.LightDark(s.RGBA(0, 0, 0, 0.12), s.RGBA(0, 0, 0, 0.55))}
	// colSpinner is the working indicator's own Shoal blue: the accent tint keeps
	// tinting GitHub labels, the composer underline and sidebar highlights.
	// colSpinnerPulse is what its stretched arc fades toward in each appearance.
	colSpinner      = s.LightDark(s.Hex("#2563eb"), s.Hex("#6aa6ff"))
	colSpinnerPulse = s.LightDark(s.Hex("#000000"), s.Hex("#ffffff"))
	colUnreadDot    = colSpinner
	// Inline find highlights sit behind multicolored glyphs (body Text, blockquote
	// TextMuted, and fenced code syntax tokens) without recoloring text. Keep them
	// translucent like browser find-in-page and editor.DefaultTheme so all token
	// colors stay legible; colPreviewLineHighlight is kept separate for full-line
	// syntax-highlighted file preview jumps.
	colFindMatchBg          = s.LightDark(s.RGBA(250, 204, 21, 0.34), s.RGBA(250, 204, 21, 0.24))
	colFindCurrentBg        = s.LightDark(s.RGBA(245, 158, 11, 0.50), s.RGBA(249, 115, 22, 0.40))
	colPreviewLineHighlight = s.LightDark(s.RGBA(245, 158, 11, 0.35), s.RGBA(251, 146, 60, 0.34))
)
