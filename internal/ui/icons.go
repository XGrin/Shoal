package ui

import (
	"time"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

func parseIcon(body string) *myui.SVG {
	return myui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round">` + body + `</svg>`))
}

var (
	icPanelLeft  = parseIcon(`<rect x="3" y="3" width="18" height="18" rx="3"/><line x1="9" y1="3" x2="9" y2="21"/>`)
	icPanelRight = parseIcon(`<rect x="3" y="3" width="18" height="18" rx="3"/><line x1="15" y1="3" x2="15" y2="21"/>`)
	icPlus       = parseIcon(`<line x1="12" y1="5" x2="12" y2="19"/><line x1="5" y1="12" x2="19" y2="12"/>`)
	icSettings   = parseIcon(`<circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9c.26.6.85 1 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z"/>`)
	icFolder     = parseIcon(`<path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/>`)
	icSubagent   = parseIcon(`<path d="M3 4 21 11 12 14 9 22 Z" />`)
	icDone       = parseIcon(`<circle cx="12" cy="12" r="9"/><polyline points="8 12 11 15 16 9"/>`)
	icClock      = parseIcon(`<circle cx="12" cy="12" r="10"/><polyline points="12 6 12 12 16 14"/>`)
	icChevUp     = parseIcon(`<polyline points="6 15 12 9 18 15"/>`)
	icChevDown   = parseIcon(`<polyline points="6 9 12 15 18 9"/>`)
	icChevRight  = parseIcon(`<polyline points="9 6 15 12 9 18"/>`)
	icChevLeft   = parseIcon(`<polyline points="15 6 9 12 15 18"/>`)
	icArrowDown  = parseIcon(`<line x1="12" y1="5" x2="12" y2="19"/><polyline points="6 13 12 19 18 13"/>`)
	icArrowUp    = parseIcon(`<line x1="12" y1="19" x2="12" y2="5"/><polyline points="6 11 12 5 18 11"/>`)
	icStop       = myui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="currentColor"><rect x="6" y="6" width="12" height="12" rx="2.5"/></svg>`))
	icTerminal   = parseIcon(`<rect x="3" y="4" width="18" height="16" rx="2.5"/><polyline points="7 9 10 12 7 15"/><line x1="13" y1="15" x2="17" y2="15"/>`)
	icSearch     = parseIcon(`<circle cx="11" cy="11" r="7"/><line x1="20" y1="20" x2="16.65" y2="16.65"/>`)
	icPencil     = parseIcon(`<path d="M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4z"/>`)
	icFile       = parseIcon(`<path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8z"/><polyline points="14 3 14 8 19 8"/>`)
	// lucide-static 0.469.0 (ISC) glyphs for attachment kinds.
	icImage        = parseIcon(`<rect width="18" height="18" x="3" y="3" rx="2" ry="2"/><circle cx="9" cy="9" r="2"/><path d="m21 15-3.086-3.086a2 2 0 0 0-2.828 0L6 21"/>`)
	icFileText     = parseIcon(`<path d="M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7Z"/><path d="M14 2v4a2 2 0 0 0 2 2h4"/><path d="M10 9H8"/><path d="M16 13H8"/><path d="M16 17H8"/>`)
	icTable        = parseIcon(`<path d="M12 3v18"/><rect width="18" height="18" x="3" y="3" rx="2"/><path d="M3 9h18"/><path d="M3 15h18"/>`)
	icPresentation = parseIcon(`<path d="M2 3h20"/><path d="M21 3v11a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V3"/><path d="m7 21 5-5 5 5"/>`)
	icFileArchive  = parseIcon(`<path d="M10 12v-1"/><path d="M10 18v-2"/><path d="M10 7V6"/><path d="M14 2v4a2 2 0 0 0 2 2h4"/><path d="M15.5 22H18a2 2 0 0 0 2-2V7l-5-5H6a2 2 0 0 0-2 2v16a2 2 0 0 0 .274 1.01"/><circle cx="10" cy="20" r="2"/>`)
	icMusic        = parseIcon(`<path d="M9 18V5l12-2v13"/><circle cx="6" cy="18" r="3"/><circle cx="18" cy="16" r="3"/>`)
	icVideo        = parseIcon(`<path d="m16 13 5.223 3.482a.5.5 0 0 0 .777-.416V7.87a.5.5 0 0 0-.752-.432L16 10.5"/><rect x="2" y="6" width="14" height="12" rx="2"/>`)
	icCode         = parseIcon(`<polyline points="16 18 22 12 16 6"/><polyline points="8 6 2 12 8 18"/>`)
	icGitBranch    = parseIcon(`<line x1="6" y1="3" x2="6" y2="15"/><circle cx="18" cy="6" r="3"/><circle cx="6" cy="18" r="3"/><path d="M18 9a9 9 0 0 1-9 9"/>`)
	icWorktree     = parseIcon(`<path d="M20 10a1 1 0 0 0 1-1V6a1 1 0 0 0-1-1h-2.5a1 1 0 0 1-.8-.4l-.9-1.2A1 1 0 0 0 15 3h-2a1 1 0 0 0-1 1v5a1 1 0 0 0 1 1Z"/><path d="M20 21a1 1 0 0 0 1-1v-3a1 1 0 0 0-1-1h-2.9a1 1 0 0 1-.88-.55l-.42-.85a1 1 0 0 0-.92-.6H13a1 1 0 0 0-1 1v5a1 1 0 0 0 1 1Z"/><path d="M3 5a2 2 0 0 0 2 2h3"/><path d="M3 3v13a2 2 0 0 0 2 2h3"/>`)
	icServer       = parseIcon(`<rect x="3" y="4" width="18" height="6" rx="2"/><rect x="3" y="14" width="18" height="6" rx="2"/><line x1="7" y1="7" x2="7.01" y2="7"/><line x1="7" y1="17" x2="7.01" y2="17"/>`)
	icShield       = parseIcon(`<path d="M12 3l7 3v6c0 4.5-3 7.5-7 9-4-1.5-7-4.5-7-9V6l7-3z"/>`)
	icShieldCheck  = parseIcon(`<path d="M12 3l7 3v6c0 4.5-3 7.5-7 9-4-1.5-7-4.5-7-9V6l7-3z"/><polyline points="9 12 11 14 15 10"/>`)
	icShieldOff    = parseIcon(`<path d="M19.7 14a6.9 6.9 0 0 0 .3-2V5l-8-3-3.2 1.2"/><path d="m2 2 20 20"/><path d="M4.7 4.7 4 5v7c0 6 8 10 8 10a20.3 20.3 0 0 0 5.62-4.38"/>`)
	icAlert        = parseIcon(`<path d="M10.29 3.86L1.82 18a2 2 0 0 0 1.71 3h16.94a2 2 0 0 0 1.71-3L13.71 3.86a2 2 0 0 0-3.42 0z"/><line x1="12" y1="9" x2="12" y2="13"/><line x1="12" y1="17" x2="12.01" y2="17"/>`)
	icCheck        = parseIcon(`<polyline points="20 6 9 17 4 12"/>`)
	icClose        = parseIcon(`<line x1="18" y1="6" x2="6" y2="18"/><line x1="6" y1="6" x2="18" y2="18"/>`)
	icPalette      = parseIcon(`<line x1="4" y1="6" x2="20" y2="6"/><circle cx="9" cy="6" r="2"/><line x1="4" y1="12" x2="20" y2="12"/><circle cx="15" cy="12" r="2"/><line x1="4" y1="18" x2="20" y2="18"/><circle cx="11" cy="18" r="2"/>`)
	icInbox        = parseIcon(`<polyline points="22 12 16 12 14 15 10 15 8 12 2 12"/><path d="M5.45 5.11L2 12v6a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-6l-3.45-6.89A2 2 0 0 0 16.76 4H7.24a2 2 0 0 0-1.79 1.11z"/>`)
	icKeyboard     = parseIcon(`<rect x="2" y="5" width="20" height="14" rx="2"/><line x1="6" y1="10" x2="6.01" y2="10"/><line x1="10" y1="10" x2="10.01" y2="10"/><line x1="14" y1="10" x2="14.01" y2="10"/><line x1="18" y1="10" x2="18.01" y2="10"/><line x1="7" y1="15" x2="17" y2="15"/>`)
	// Authentic Anthropic/Claude 12-ray starburst mark
	icClaude = myui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="currentColor"><path d="M12 2.2l.95 6.3 4.15-4.8-2.4 5.9 5.9-2.4-4.8 4.15 6.3.95-6.3.95 4.8 4.15-5.9-2.4 2.4 5.9-4.15-4.8L12 21.8l-.95-6.3-4.15 4.8 2.4-5.9-5.9 2.4 4.8-4.15-6.3-.95 6.3-.95-4.8-4.15 5.9 2.4-2.4-5.9 4.15 4.8z"/></svg>`))
	// Authentic OpenAI/Codex hexagonal 6-petal blossom knot mark
	icCodex = myui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="currentColor"><path d="M22.282 9.821a5.985 5.985 0 0 0-.516-4.91 6.046 6.046 0 0 0-6.51-2.9A6.065 6.065 0 0 0 4.981 4.18a5.985 5.985 0 0 0-3.998 2.9 6.046 6.046 0 0 0 .743 7.097 5.98 5.98 0 0 0 .51 4.911 6.051 6.051 0 0 0 6.515 2.9A5.985 5.985 0 0 0 13.26 24a6.056 6.056 0 0 0 5.772-4.206 5.99 5.99 0 0 0 3.997-2.9 6.056 6.056 0 0 0-.747-7.073zM13.26 22.43a4.476 4.476 0 0 1-2.876-1.04l.141-.081 4.779-2.758a.795.795 0 0 0 .392-.681v-6.737l2.02 1.168a.071.071 0 0 1 .038.052v5.583a4.504 4.504 0 0 1-4.494 4.494zM3.6 18.304a4.47 4.47 0 0 1-.535-3.014l.142.085 4.783 2.759a.771.771 0 0 0 .78 0l5.843-3.369v2.332a.08.08 0 0 1-.033.062L9.74 19.95a4.5 4.5 0 0 1-6.14-1.646zM2.34 7.896a4.485 4.485 0 0 1 2.366-1.973V11.6a.766.766 0 0 0 .388.676l5.815 3.355-2.02 1.168a.076.076 0 0 1-.071 0l-4.83-2.786A4.504 4.504 0 0 1 2.34 7.872zm16.597 3.855l-5.833-3.387L15.119 7.2a.076.076 0 0 1 .071 0l4.83 2.791a4.494 4.494 0 0 1-.676 8.105v-5.678a.79.79 0 0 0-.407-.667zm2.01-3.023l-.141-.085-4.774-2.782a.776.776 0 0 0-.785 0L9.409 9.23V6.897a.066.066 0 0 1 .028-.061l4.83-2.787a4.5 4.5 0 0 1 6.68 4.66zm-12.64 4.135l-2.02-1.164a.08.08 0 0 1-.038-.057V6.075a4.5 4.5 0 0 1 7.375-3.453l-.142.08L8.704 5.46a.795.795 0 0 0-.393.681zm1.097-2.365l2.602-1.5 2.607 1.5v2.999l-2.597 1.5-2.607-1.5z"/></svg>`))
	// Pi geometric pixel-P brand mark (matching Zeron & T3 Code)
	icPi         = myui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="currentColor"><path d="M5 4h11v4H9v4h7v4H9v4H5V4zm11 4h4v4h-4V8zm0 8h4v4h-4v-4z"/></svg>`))
	icCopy       = parseIcon(`<rect x="9" y="9" width="13" height="13" rx="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/>`)
	icRefresh    = parseIcon(`<polyline points="23 4 23 10 17 10"/><path d="M20.49 15a9 9 0 1 1-2.12-9.36L23 10"/>`)
	icDownload   = parseIcon(`<path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="7 10 12 15 17 10"/><line x1="12" y1="15" x2="12" y2="3"/>`)
	icArrowLeft  = parseIcon(`<line x1="19" y1="12" x2="5" y2="12"/><polyline points="11 18 5 12 11 6"/>`)
	icFolderPlus = parseIcon(`<path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/><line x1="12" y1="10" x2="12" y2="16"/><line x1="9" y1="13" x2="15" y2="13"/>`)
	icLaptop     = parseIcon(`<rect x="3" y="4" width="18" height="12" rx="2"/><line x1="2" y1="20" x2="22" y2="20"/>`)
	icCpu        = parseIcon(`<rect x="6" y="6" width="12" height="12" rx="2"/><line x1="9" y1="2" x2="9" y2="6"/><line x1="15" y1="2" x2="15" y2="6"/><line x1="9" y1="18" x2="9" y2="22"/><line x1="15" y1="18" x2="15" y2="22"/><line x1="2" y1="9" x2="6" y2="9"/><line x1="2" y1="15" x2="6" y2="15"/><line x1="18" y1="9" x2="22" y2="9"/><line x1="18" y1="15" x2="22" y2="15"/>`)
	icBolt       = parseIcon(`<polygon points="13 2 3 14 12 14 11 22 21 10 12 10 13 2"/>`)
	icEye        = parseIcon(`<path d="M2 12s3.5-6 10-6 10 6 10 6-3.5 6-10 6-10-6-10-6z"/><circle cx="12" cy="12" r="2.5"/>`)
	icLock       = parseIcon(`<rect x="5" y="11" width="14" height="10" rx="2"/><path d="M8 11V7a4 4 0 0 1 8 0v4"/>`)
	icGlobe      = parseIcon(`<circle cx="12" cy="12" r="9"/><line x1="3" y1="12" x2="21" y2="12"/><path d="M12 3a13 13 0 0 1 0 18"/><path d="M12 3a13 13 0 0 0 0 18"/>`)
	icReturn     = parseIcon(`<polyline points="9 10 4 15 9 20"/><path d="M20 4v7a4 4 0 0 1-4 4H4"/>`)
	icSun        = parseIcon(`<circle cx="12" cy="12" r="4"/><line x1="12" y1="2" x2="12" y2="4"/><line x1="12" y1="20" x2="12" y2="22"/><line x1="4.93" y1="4.93" x2="6.34" y2="6.34"/><line x1="17.66" y1="17.66" x2="19.07" y2="19.07"/><line x1="2" y1="12" x2="4" y2="12"/><line x1="20" y1="12" x2="22" y2="12"/><line x1="6.34" y1="17.66" x2="4.93" y2="19.07"/><line x1="19.07" y1="4.93" x2="17.66" y2="6.34"/>`)
	icMoon       = parseIcon(`<path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z"/>`)
	icStar       = parseIcon(`<polygon points="12 2 15.09 8.26 22 9.27 17 14.14 18.18 21.02 12 17.77 5.82 21.02 7 14.14 2 9.27 8.91 8.26 12 2"/>`)
	icStarFilled = myui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="currentColor"><polygon points="12 2 15.09 8.26 22 9.27 17 14.14 18.18 21.02 12 17.77 5.82 21.02 7 14.14 2 9.27 8.91 8.26 12 2"/></svg>`))
	// Zeron-aligned Agent status glyphs (stroke-width 2 for crisp 14px rendering).
	icStatusApproval = myui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"/><path d="M9.1 9a3 3 0 0 1 5.82 1c0 2-3 3-3 3"/><path d="M12 17h.01"/></svg>`))
	icStatusFailed   = myui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="10"/><line x1="12" x2="12" y1="8" y2="12"/><line x1="12" x2="12.01" y1="16" y2="16"/></svg>`))
	icStatusDone     = myui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="10"/><path d="m9 12 2 2 4-4"/></svg>`))
	icMoreHoriz      = myui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="currentColor"><circle cx="5" cy="12" r="1.75"/><circle cx="12" cy="12" r="1.75"/><circle cx="19" cy="12" r="1.75"/></svg>`))
	icPanelCollapse  = parseIcon(`<path d="M4 14h6v6M10 14l-6 6M20 10h-6V4m0 6 6-6"/>`)
	icDiscard        = parseIcon(`<path d="M3 7v6h6"/><path d="M21 17a9 9 0 0 0-9-9 9 9 0 0 0-6 2.3L3 13"/>`)
	icExternal       = parseIcon(`<path d="M15 3h6v6"/><path d="M10 14 21 3"/><path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"/>`)
	icMinus          = parseIcon(`<line x1="5" y1="12" x2="19" y2="12"/>`)
	icTag            = parseIcon(`<path d="M20.59 13.41 13.42 20.58a2 2 0 0 1-2.83 0L2 12V2h10l8.59 8.59a2 2 0 0 1 0 2.82z"/><line x1="7" y1="7" x2="7.01" y2="7"/>`)
	icCloud          = parseIcon(`<path d="M17.5 19H9a7 7 0 1 1 6.71-9h1.79a4.5 4.5 0 1 1 0 9z"/>`)
	icUpload         = parseIcon(`<path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="17 8 12 3 7 8"/><line x1="12" y1="3" x2="12" y2="15"/>`)
)

func glyph(ic *myui.SVG, size float32, col s.Color) myui.Element {
	return myui.Icon(ic).Style(s.Width(size), s.Height(size), s.TextColor(col), s.NoShrink(true))
}

// iconBtn draws a quiet borderless chrome button (hover wash only, zero borders).
func iconBtn(ic *myui.SVG, label any, onClick func()) myui.Element {
	el := iconButtonBase(label, onClick)
	el.Children(func() { glyph(ic, 15, colBarInk) })
	return el
}

// Keep the angle outside the result view so a fast response cannot cut a turn short.
func newRefreshButton(label string, busy *myui.Signal[bool], reload func()) func() {
	turns := myui.NewSignal(0)
	angle := myui.AnimateTo(func() float32 { return float32(turns.Get()) * 360 }, myui.Animation{Duration: 460 * time.Millisecond, Ease: myui.CubicBezier(.3, 0, .2, 1)})
	return func() {
		el := iconButtonBase(label, func() {
			if busy.Peek() {
				return
			}
			turns.Set(turns.Peek() + 1)
			reload()
		}).Disabled(busy.Get).Tooltip(label)
		el.Children(func() {
			glyph(icRefresh, 15, colBarInk).Style(s.Rotate(angle.Get), s.When(busy.Get, s.TextColor(colTextTertiary)))
		})
	}
}

func iconButtonBase(label any, onClick func()) myui.Element {
	el := myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
		s.Width(toolbarControl), s.Height(toolbarControl), s.Radius(7), s.NoShrink(true),
		s.Hover(s.Background(colBarHover)),
		s.Pressed(s.Background(colBarPressed)),
		s.Cursor(s.CursorPointer),
	).Focusable().Role(myui.RoleButton).OnClick(onClick)
	switch v := label.(type) {
	case string:
		el.Label(v)
	case func() string:
		el.Label(v)
	}
	return el
}

// newCopyFeedback returns a copied state signal and a copy trigger that writes to
// the system clipboard and flips the button to a checkmark for 1.2s (matching Copy message).
func newCopyFeedback() (*myui.Signal[bool], func(text string)) {
	ctx := myui.Current()
	copied := myui.NewSignal(false)
	var cancelReset func()
	myui.OnCleanup(func() {
		if cancelReset != nil {
			cancelReset()
			cancelReset = nil
		}
	})
	trigger := func(text string) {
		if text == "" {
			return
		}
		ctx.WriteClipboard(text)
		copied.Set(true)
		if cancelReset != nil {
			cancelReset()
		}
		cancelReset = ctx.After(1200*time.Millisecond, func() {
			cancelReset = nil
			copied.Set(false)
		})
	}
	return copied, trigger
}

// copyIconBtn draws a borderless 28x28 copy icon button that flips to a checkmark for 1.2s on click.
func copyIconBtn(label, copiedLabel func() string, textFn func() string) myui.Element {
	copied, trigger := newCopyFeedback()
	el := myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
		s.Width(toolbarControl), s.Height(toolbarControl), s.Radius(7), s.NoShrink(true),
		s.Hover(s.Background(colBarHover)),
		s.Pressed(s.Background(colBarPressed)),
		s.Cursor(s.CursorPointer),
	).Focusable().Role(myui.RoleButton).Label(label).Tooltip(func() string {
		if copied.Get() {
			return copiedLabel()
		}
		return label()
	}).OnClick(func() {
		trigger(textFn())
	})
	el.Children(func() {
		myui.DynamicOn(copied.Get, func(isCopied bool) {
			if isCopied {
				glyph(icCheck, 15, colBarInk)
			} else {
				glyph(icCopy, 15, colBarInk)
			}
		})
	})
	return el
}

func agentMark(p client.Provider, size float32) {
	switch p {
	case client.ProviderCodex:
		glyph(icCodex, size, s.Palette.Text)
	case client.ProviderPi:
		glyph(icPi, size, s.Palette.Text)
	default:
		glyph(icClaude, size, colClaudeMark)
	}
}

func toolGlyph(name string) *myui.SVG {
	switch name {
	case "Delegation", "shoal_subagents_start", "shoal_subagents_start_many":
		return icSubagent
	case "shoal_github_link":
		return icGitHubLink
	case "shoal_github_unlink":
		return icGitHubUnlink
	case "shoal_sessions_list", "shoal_sessions_read":
		return icChat
	case "shoal_sessions_search":
		return icSearch
	case "Shell", "Run", "Bash":
		return icTerminal
	case "Edit", "Write":
		return icPencil
	case "Read", "shoal_github_read":
		return icFile
	default:
		return icSearch
	}
}
