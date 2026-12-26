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
	shellLight  = "#f5f5f7"
	shellDark   = "#101012"
	canvasLight = "#ffffff"
	canvasDark  = "#161618"
	// WindowBackground keeps the native window chrome in sync with the outer Linear × macOS shell.
	WindowBackground = "light-dark(" + shellLight + ", " + shellDark + ")"
)

func baseFontSize() float32 {
	if runtime.GOOS == "darwin" {
		return 13
	}
	return 14
}

// LightTheme builds Shoal's Linear × macOS Neutral light palette: crisp white
// inset workbenches floating over a cool neutral shell with subtle hairlines.
func LightTheme() *myui.Theme {
	return &myui.Theme{
		Dark:            false,
		Background:      s.Hex(canvasLight),
		Surface:         s.Hex("#ffffff"),
		SurfaceHover:    s.RGBA(10, 10, 14, 0.055),
		SurfacePressed:  s.RGBA(10, 10, 14, 0.09),
		Border:          s.RGBA(10, 10, 14, 0.07),
		BorderStrong:    s.RGBA(10, 10, 14, 0.11),
		Text:            s.Hex("#0a0a0a"),
		TextMuted:       s.Hex("#737373"),
		Accent:          s.Hex("#18181b"),
		AccentHover:     s.Hex("#27272a"),
		AccentPressed:   s.Hex("#09090b"),
		AccentText:      s.Hex("#fafafa"),
		InactiveAccent:  s.Hex("#737373"),
		Danger:          s.Hex("#dc2626"),
		Warning:         s.Hex("#b4690e"),
		Success:         s.Hex("#16a34a"),
		Selection:       s.RGBA(110, 126, 168, 0.22),
		Focus:           s.Hex("#525252"),
		FocusRingWidth:  2,
		FocusRingOffset: 1,
		Scrollbar:       s.RGBA(10, 10, 14, 0.16),
		ScrollbarWidth:  3,
		ScrollbarStyle: myui.ScrollbarStyle{
			ThumbWidth: 3,
			MinLength:  24,
			Hover:      s.RGBA(10, 10, 14, 0.30),
			Active:     s.RGBA(10, 10, 14, 0.44),
		},
		Radius:   rheaRadiusControl,
		FontSize: baseFontSize(),
		Spacing:  4,
	}
}

// DarkTheme builds Shoal's Linear × macOS Neutral dark palette: deep neutral-950
// outer shell with elevated #161618 inset canvases, #1d1d20 cards, and crisp hairlines.
func DarkTheme() *myui.Theme {
	return &myui.Theme{
		Dark:            true,
		Background:      s.Hex(canvasDark),
		Surface:         s.Hex("#1d1d20"),
		SurfaceHover:    s.RGBA(255, 255, 255, 0.06),
		SurfacePressed:  s.RGBA(255, 255, 255, 0.11),
		Border:          s.RGBA(255, 255, 255, 0.08),
		BorderStrong:    s.RGBA(255, 255, 255, 0.14),
		Text:            s.Hex("#fafafa"),
		TextMuted:       s.Hex("#a3a3a3"),
		Accent:          s.Hex("#f4f4f5"),
		AccentHover:     s.Hex("#ffffff"),
		AccentPressed:   s.Hex("#e4e4e7"),
		AccentText:      s.Hex("#18181b"),
		InactiveAccent:  s.Hex("#737373"),
		Danger:          s.Hex("#ff6467"),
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
		Radius:   rheaRadiusControl,
		FontSize: baseFontSize(),
		Spacing:  4,
	}
}

// Adaptive semantic tokens implementing Shoal's Linear × macOS Neutral design system.
var (
	colShellBg               = s.LightDark(s.Hex(shellLight), s.Hex(shellDark))
	colCanvasSubtle          = s.LightDark(s.Hex("#fafafa"), s.Hex("#121214"))
	colCanvasBg              = s.LightDark(s.Hex(canvasLight), s.Hex(canvasDark))
	colGroupedCanvasBg       = s.LightDark(s.Hex(shellLight), s.Hex(canvasDark))
	colCanvasBgClear         = colCanvasBg.Alpha(0)
	colCanvasBgMidFade       = colCanvasBg.Alpha(0.86)
	colSurfaceRaised         = s.LightDark(s.Hex("#ffffff"), s.Hex("#1d1d20"))
	colSurfaceSubtle         = s.LightDark(s.Hex("#f4f4f5"), s.Hex("#262626"))
	colComposerBg            = s.LightDark(s.Hex("#ffffff"), s.Hex("#1d1d20"))
	colComposerEdge          = s.LightDark(s.RGBA(10, 10, 14, 0.11), s.RGBA(255, 255, 255, 0.12))
	colFocusBorder           = s.LightDark(s.RGBA(10, 10, 14, 0.50), s.RGBA(255, 255, 255, 0.42))
	colControlBorder         = s.LightDark(s.RGBA(10, 10, 14, 0.46), s.RGBA(255, 255, 255, 0.38))
	colUserBubble            = s.LightDark(s.Hex("#f4f4f5"), s.Hex("#262626"))
	selectionLight           = s.Hex("#e9e9ec")
	selectionDark            = s.Hex("#26262a")
	colRowSelected           = s.LightDark(selectionLight, selectionDark)
	colRowHover              = s.LightDark(s.RGBA(10, 10, 14, 0.055), s.RGBA(255, 255, 255, 0.06))
	colBarHover              = colRowHover
	colBarPressed            = s.LightDark(s.RGBA(10, 10, 14, 0.09), s.RGBA(255, 255, 255, 0.11))
	colBarInk                = s.LightDark(s.Hex("#525252"), s.Hex("#a3a3a3"))
	colHairline              = s.LightDark(s.RGBA(10, 10, 14, 0.07), s.RGBA(255, 255, 255, 0.08))
	colHairlineFirm          = s.LightDark(s.RGBA(10, 10, 14, 0.11), s.RGBA(255, 255, 255, 0.14))
	colTextSecondary         = s.LightDark(s.Hex("#525252"), s.Hex("#a3a3a3"))
	colTextTertiary          = s.LightDark(s.Hex("#737373"), s.Hex("#737373"))
	colPrimaryBg             = s.LightDark(s.Hex("#18181b"), s.Hex("#f4f4f5"))
	colPrimaryHover          = s.LightDark(s.Hex("#27272a"), s.Hex("#ffffff"))
	colPrimaryPressed        = s.LightDark(s.Hex("#09090b"), s.Hex("#e4e4e7"))
	colPrimaryInk            = s.LightDark(s.Hex("#fafafa"), s.Hex("#18181b"))
	colPrimaryDisabledBg     = s.LightDark(s.Hex("#f4f4f5"), s.Hex("#202024"))
	colPrimaryDisabledInk    = s.LightDark(s.Hex("#a1a1aa"), s.Hex("#52525b"))
	colPrimaryDisabledBorder = s.LightDark(s.RGBA(10, 10, 14, 0.08), s.RGBA(255, 255, 255, 0.07))
	colSecondaryBtnBg        = s.LightDark(s.Hex("#ffffff"), s.Hex("#222226"))
	colSecondaryBtnHover     = s.LightDark(s.Hex("#f7f7f9"), s.Hex("#2a2a2f"))
	colSecondaryBtnPressed   = s.LightDark(s.Hex("#efefef"), s.Hex("#1c1c20"))
	colSecondaryBtnBorder    = s.LightDark(s.RGBA(10, 10, 14, 0.10), s.RGBA(255, 255, 255, 0.10))
	colSecondaryBtnShadow    = s.BoxShadow{Y: 1, Blur: 2, Color: s.LightDark(s.RGBA(0, 0, 0, 0.045), s.RGBA(0, 0, 0, 0.36))}
	colClaudeMark            = s.LightDark(s.Hex("#c96442"), s.Hex("#d97757"))
	colAccentTint            = s.LightDark(s.Hex("#6d4aff"), s.Hex("#9375ff"))
	colKeycapBg              = s.LightDark(s.RGBA(10, 10, 14, 0.05), s.RGBA(255, 255, 255, 0.08))
	colBackdrop              = s.LightDark(s.RGBA(0, 0, 0, 0.24), s.RGBA(0, 0, 0, 0.56))
	colDangerInk             = s.LightDark(s.Hex("#b91c1c"), s.Hex("#ff6467"))
	colDangerWash            = s.LightDark(s.RGBA(220, 38, 38, 0.08), s.RGBA(255, 100, 103, 0.14))
	colDangerWashHover       = s.LightDark(s.RGBA(220, 38, 38, 0.13), s.RGBA(255, 100, 103, 0.21))
	colDangerWashPressed     = s.LightDark(s.RGBA(220, 38, 38, 0.18), s.RGBA(255, 100, 103, 0.28))
	colDangerBorder          = s.LightDark(s.RGBA(220, 38, 38, 0.18), s.RGBA(255, 100, 103, 0.24))
	colDangerBorderHover     = s.LightDark(s.RGBA(220, 38, 38, 0.28), s.RGBA(255, 100, 103, 0.36))
	colWarnWash              = s.LightDark(s.RGBA(180, 105, 14, 0.10), s.RGBA(245, 185, 66, 0.15))
	colSuccessWash           = s.LightDark(s.RGBA(22, 163, 74, 0.10), s.RGBA(52, 211, 153, 0.15))
	colTabTrack              = s.LightDark(s.Hex("#f4f4f5"), s.Hex("#141416"))
	colTabActive             = s.LightDark(s.Hex("#ffffff"), s.Hex("#27272b"))
	colPaneShadow            = s.BoxShadow{Y: 1, Blur: 4, Color: s.LightDark(s.RGBA(0, 0, 0, 0.045), s.RGBA(0, 0, 0, 0.35))}
	colCardShadow            = s.BoxShadow{Y: 1, Blur: 3, Color: s.LightDark(s.RGBA(0, 0, 0, 0.03), s.RGBA(0, 0, 0, 0.22))}
	colTabShadow             = s.BoxShadow{Y: 1, Blur: 2, Color: s.LightDark(s.RGBA(0, 0, 0, 0.07), s.RGBA(0, 0, 0, 0.42))}
	colComposerLift          = s.BoxShadow{Y: 6, Blur: 20, Color: s.LightDark(s.RGBA(0, 0, 0, 0.06), s.RGBA(0, 0, 0, 0.40))}
	colMenuShadow            = s.BoxShadow{Y: 12, Blur: 32, Color: s.LightDark(s.RGBA(0, 0, 0, 0.12), s.RGBA(0, 0, 0, 0.55))}
	// colSpinner is the working indicator's own Shoal blue: the accent tint keeps
	// tinting GitHub labels, the composer underline and sidebar highlights.
	// colSpinnerPulse is what its stretched arc fades toward in each appearance.
	colSpinner       = s.LightDark(s.Hex("#2563eb"), s.Hex("#6aa6ff"))
	colSpinnerPulse  = s.LightDark(s.Hex("#000000"), s.Hex("#ffffff"))
	colUnreadDot     = colSpinner
	colFindMatchBg   = s.LightDark(s.RGBA(250, 204, 21, 0.34), s.RGBA(250, 204, 21, 0.24))
	colFindCurrentBg = s.LightDark(s.RGBA(245, 158, 11, 0.50), s.RGBA(251, 146, 60, 0.50))
)
