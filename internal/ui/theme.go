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
	raisedLight = "#ffffff"
	raisedDark  = "#1d1d20"
	// WindowBackground keeps the native window chrome in sync with the outer shell.
	WindowBackground = "light-dark(" + shellLight + ", " + shellDark + ")"
)

const transcriptBodyLineHeight float32 = 1.55

func baseFontSize() float32 {
	if runtime.GOOS == "darwin" {
		return 13
	}
	return 14
}

// transcriptBodyFont returns the font stack for transcript prose (user bubbles
// and assistant Markdown). On macOS, appending "PingFang SC" after "system-ui"
// keeps Latin glyphs on San Francisco Regular while steering Han fallback to
// PingFangSC-Regular instead of the optically heavier .PingFangUITextSC-Regular
// UI-label face, keeping Regular prose visibly lighter than Semibold emphasis.
func transcriptBodyFont() string {
	if runtime.GOOS == "darwin" {
		return "system-ui, PingFang SC"
	}
	return ""
}

// LightTheme builds Shoal's Linear × macOS Neutral light palette: crisp white
// inset workbenches floating over a quiet neutral shell with fine hairlines.
func LightTheme() *myui.Theme {
	return &myui.Theme{
		Dark:            false,
		Background:      s.Hex(canvasLight),
		Surface:         s.Hex("#ffffff"),
		SurfaceHover:    s.RGBA(10, 10, 14, 0.05),
		SurfacePressed:  s.RGBA(10, 10, 14, 0.09),
		Border:          s.RGBA(10, 10, 14, 0.07),
		BorderStrong:    s.RGBA(10, 10, 14, 0.11),
		Text:            s.Hex("#0a0a0a"),
		TextMuted:       s.Hex("#636363"),
		Accent:          s.Hex("#18181b"),
		AccentHover:     s.Hex("#27272a"),
		AccentPressed:   s.Hex("#09090b"),
		AccentText:      s.Hex("#fafafa"),
		InactiveAccent:  s.Hex("#737373"),
		Danger:          s.Hex("#b91c1c"),
		Warning:         s.Hex("#8a4b08"),
		Success:         s.Hex("#116932"),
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

// DarkTheme builds Shoal's Linear × macOS Neutral dark palette: layered dark
// surfaces from #101012 shell through #161618 inset canvas to #1d1d20 elevated cards.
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
		TextMuted:       s.Hex("#969696"),
		Accent:          s.Hex("#f4f4f5"),
		AccentHover:     s.Hex("#ffffff"),
		AccentPressed:   s.Hex("#e4e4e7"),
		AccentText:      s.Hex("#18181b"),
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
		Radius:   rheaRadiusControl,
		FontSize: baseFontSize(),
		Spacing:  4,
	}
}

// Adaptive semantic tokens implementing Shoal's Linear × macOS Neutral surface
// depth ladder (Shell → Subtle Canvas → Main Canvas → Elevated Surface).
var (
	colShellBg                  = s.LightDark(s.Hex(shellLight), s.Hex(shellDark))
	colCanvasSubtle             = s.LightDark(s.Hex("#fafafa"), s.Hex("#121214"))
	colCanvasBg                 = s.LightDark(s.Hex(canvasLight), s.Hex(canvasDark))
	colGroupedCanvasBg          = s.LightDark(s.Hex(shellLight), s.Hex(canvasDark))
	colCanvasBgClear            = colCanvasBg.Alpha(0)
	colCanvasBgMidFade          = colCanvasBg.Alpha(0.86)
	colSurfaceRaised            = s.LightDark(s.Hex(raisedLight), s.Hex(raisedDark))
	colSurfaceSubtle            = s.LightDark(s.Hex("#f4f4f5"), s.Hex("#262628"))
	colComposerBg               = s.LightDark(s.Hex("#ffffff"), s.Hex("#1d1d20"))
	colComposerEdge             = s.Palette.BorderStrong
	colFocusBorder              = s.LightDark(s.RGBA(10, 10, 14, 0.50), s.RGBA(255, 255, 255, 0.42))
	colControlBorder            = s.LightDark(s.RGBA(10, 10, 14, 0.46), s.RGBA(255, 255, 255, 0.38))
	colUserBubble               = s.LightDark(s.Hex("#eff1f5"), s.Hex("#23262e"))
	colUserBubbleBorder         = s.LightDark(s.RGBA(15, 23, 42, 0.08), s.RGBA(255, 255, 255, 0.10))
	colTranscriptBody           = s.LightDark(s.Hex("#17171a"), s.Hex("#e6e6e9"))
	colInlineCodeBg             = s.LightDark(s.Hex("#f0f2f6"), s.Hex("#272a32"))
	colTranscriptMeta           = s.LightDark(s.Hex("#6b6b73"), s.Hex("#8a8a93"))
	selectionLight              = s.Hex("#e9e9ec")
	selectionDark               = s.Hex("#26262a")
	colRowSelected              = s.LightDark(selectionLight, selectionDark)
	colRowHover                 = s.LightDark(s.RGBA(10, 10, 14, 0.045), s.RGBA(255, 255, 255, 0.055))
	colSidebarCardBg            = s.LightDark(s.RGBA(255, 255, 255, 0.62), s.RGBA(255, 255, 255, 0.032))
	colSidebarCardHoverBg       = s.LightDark(s.RGBA(255, 255, 255, 0.88), s.RGBA(255, 255, 255, 0.058))
	colSidebarCardBorder        = s.LightDark(s.RGBA(10, 10, 14, 0.06), s.RGBA(255, 255, 255, 0.065))
	colSidebarGroupCardBg       = s.LightDark(s.Hex("#ffffff"), s.Hex("#17171a"))
	colSidebarGroupHeaderBg     = s.LightDark(s.Hex("#fafafa"), s.Hex("#1c1c20"))
	colSidebarGroupCardBorder   = s.LightDark(s.RGBA(10, 10, 14, 0.08), s.RGBA(255, 255, 255, 0.08))
	colSidebarActiveGroupBorder = s.LightDark(s.RGBA(10, 10, 14, 0.15), s.RGBA(255, 255, 255, 0.16))
	colSidebarRowSelectedBg     = s.LightDark(s.Hex("#ffffff"), s.Hex("#222226"))
	colSidebarRowSelectedBorder = s.LightDark(s.RGBA(10, 10, 14, 0.11), s.RGBA(255, 255, 255, 0.13))
	colSidebarRowSelectedShadow = s.BoxShadow{Y: 1, Blur: 3, Color: s.LightDark(s.RGBA(0, 0, 0, 0.055), s.RGBA(0, 0, 0, 0))}
	colBarHover                 = colRowHover
	colBarPressed               = s.LightDark(s.RGBA(10, 10, 14, 0.09), s.RGBA(255, 255, 255, 0.11))
	colBarInk                   = s.LightDark(s.Hex("#525252"), s.Hex("#a3a3a3"))
	colHairline                 = s.Palette.Border
	colHairlineFirm             = s.Palette.BorderStrong
	colTextSecondary            = s.LightDark(s.Hex("#525252"), s.Hex("#a3a3a3"))
	colTextTertiary             = s.Palette.TextMuted
	colPrimaryBg                = s.LightDark(s.Hex("#18181b"), s.Hex("#f4f4f5"))
	colPrimaryHover             = s.LightDark(s.Hex("#27272a"), s.Hex("#ffffff"))
	colPrimaryInk               = s.LightDark(s.Hex("#fafafa"), s.Hex("#18181b"))
	colPrimaryDisabledBg        = s.LightDark(s.Hex("#f4f4f5"), s.Hex("#202024"))
	colPrimaryDisabledInk       = s.LightDark(s.Hex("#a1a1aa"), s.Hex("#52525b"))
	colPrimaryDisabledBorder    = s.LightDark(s.RGBA(10, 10, 14, 0.08), s.RGBA(255, 255, 255, 0.08))
	colSecondaryBtnBg           = s.LightDark(s.Hex("#ffffff"), s.Hex("#222226"))
	colSecondaryBtnHover        = s.LightDark(s.Hex("#f7f7f9"), s.Hex("#2a2a2f"))
	colSecondaryBtnPressed      = s.LightDark(s.Hex("#efeff2"), s.Hex("#323238"))
	colSecondaryBtnBorder       = s.LightDark(s.RGBA(10, 10, 14, 0.10), s.RGBA(255, 255, 255, 0.10))
	colSecondaryBtnShadow       = s.BoxShadow{Y: 1, Blur: 2, Color: s.LightDark(s.RGBA(0, 0, 0, 0.045), s.RGBA(0, 0, 0, 0))}
	colSwitchTrackOn            = s.LightDark(s.Hex("#52525b"), s.Hex("#a1a1aa"))
	colSwitchTrackOff           = s.LightDark(s.Hex("#e4e4e7"), s.Hex("#27272a"))
	colSwitchThumbOn            = s.LightDark(s.Hex("#ffffff"), s.Hex("#18181b"))
	colSwitchThumbOff           = s.LightDark(s.Hex("#ffffff"), s.Hex("#8e8e96"))
	colClaudeMark               = s.LightDark(s.Hex("#c96442"), s.Hex("#d97757"))
	// colAccentTint unifies Shoal's single ocean-blue accent family with colSpinner,
	// using a darker ink step in light mode so text and links exceed WCAG AA 4.5:1
	// across all neutral surfaces including colRowSelected (#e9e9ec).
	colAccentTint        = s.LightDark(s.Hex("#1d4ed8"), s.Hex("#6aa6ff"))
	colKeycapBg          = s.LightDark(s.RGBA(10, 10, 14, 0.05), s.RGBA(255, 255, 255, 0.08))
	colBackdrop          = s.LightDark(s.RGBA(0, 0, 0, 0.24), s.RGBA(0, 0, 0, 0.56))
	colDangerWash        = s.LightDark(s.RGBA(220, 38, 38, 0.09), s.RGBA(255, 100, 103, 0.16))
	colDangerWashHover   = s.LightDark(s.RGBA(220, 38, 38, 0.14), s.RGBA(255, 100, 103, 0.22))
	colDangerWashPressed = s.LightDark(s.RGBA(220, 38, 38, 0.20), s.RGBA(255, 100, 103, 0.28))
	colDangerBorder      = s.LightDark(s.RGBA(185, 28, 28, 0.24), s.RGBA(255, 133, 135, 0.28))
	colWarnWash          = s.LightDark(s.RGBA(180, 105, 14, 0.10), s.RGBA(245, 185, 66, 0.15))
	colSuccessWash       = s.LightDark(s.RGBA(22, 163, 74, 0.10), s.RGBA(52, 211, 153, 0.15))
	colTabTrack          = s.LightDark(s.Hex("#f4f4f5"), s.Hex("#141417"))
	colTabActive         = s.LightDark(s.Hex("#ffffff"), s.Hex("#2a2a2f"))
	colCardShadow        = s.BoxShadow{Y: 1, Blur: 2, Color: s.LightDark(s.RGBA(0, 0, 0, 0.03), s.RGBA(0, 0, 0, 0))}
	colPaneShadow        = s.BoxShadow{Y: 1, Blur: 4, Color: s.LightDark(s.RGBA(0, 0, 0, 0.045), s.RGBA(0, 0, 0, 0))}
	colTabShadow         = s.BoxShadow{Y: 1, Blur: 2, Color: s.LightDark(s.RGBA(0, 0, 0, 0.07), s.RGBA(0, 0, 0, 0.20))}
	colComposerLift      = s.BoxShadow{Y: 6, Blur: 20, Color: s.LightDark(s.RGBA(0, 0, 0, 0.06), s.RGBA(0, 0, 0, 0.28))}
	colMenuShadow        = s.BoxShadow{Y: 12, Blur: 32, Color: s.LightDark(s.RGBA(0, 0, 0, 0.12), s.RGBA(0, 0, 0, 0.36))}
	// colSpinner is Shoal's ocean-blue working indicator; colSpinnerPulse is
	// what its stretched arc fades toward in each appearance.
	colSpinner         = s.LightDark(s.Hex("#2563eb"), s.Hex("#6aa6ff"))
	colSpinnerPulse    = s.LightDark(s.Hex("#000000"), s.Hex("#ffffff"))
	colUnreadDot       = colSpinner
	colSplitDropWash   = s.LightDark(s.RGBA(37, 99, 235, 0.10), s.RGBA(106, 166, 255, 0.14))
	colSplitDropBorder = colSpinner
	// Inline find highlights sit behind multicolored glyphs (body Text, blockquote
	// TextMuted, and fenced code syntax tokens) without recoloring text. Keep them
	// translucent like browser find-in-page and editor.DefaultTheme so all token
	// colors stay legible; colPreviewLineHighlight is kept separate for full-line
	// syntax-highlighted file preview jumps.
	colFindMatchBg          = s.LightDark(s.RGBA(250, 204, 21, 0.34), s.RGBA(250, 204, 21, 0.24))
	colFindCurrentBg        = s.LightDark(s.RGBA(245, 158, 11, 0.50), s.RGBA(249, 115, 22, 0.40))
	colPreviewLineHighlight = s.LightDark(s.RGBA(245, 158, 11, 0.35), s.RGBA(251, 146, 60, 0.26))
	// Token telemetry segment tones: restrained coastal hues matched to
	// Rhea Neutral surfaces (light contrast >= 4.5:1 for cache-hit ink).
	colUsageInput      = s.LightDark(s.Hex("#27272a"), s.Hex("#e4e4e7"))
	colUsageCacheRead  = s.LightDark(s.Hex("#1b7a52"), s.Hex("#3ec48f"))
	colUsageCacheWrite = s.LightDark(s.Hex("#a1a1aa"), s.Hex("#63636c"))
	colUsageOutput     = s.LightDark(s.Hex("#3b6fd8"), s.Hex("#6b9eff"))
	colUsageReasoning  = s.LightDark(s.Hex("#0e7490"), s.Hex("#38bdf8"))
)
