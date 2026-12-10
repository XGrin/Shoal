package ui

import (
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
	icChevDown   = parseIcon(`<polyline points="6 9 12 15 18 9"/>`)
	icChevRight  = parseIcon(`<polyline points="9 6 15 12 9 18"/>`)
	icChevLeft   = parseIcon(`<polyline points="15 6 9 12 15 18"/>`)
	icArrowUp    = parseIcon(`<line x1="12" y1="19" x2="12" y2="5"/><polyline points="6 11 12 5 18 11"/>`)
	icStop       = myui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="currentColor"><rect x="6" y="6" width="12" height="12" rx="2.5"/></svg>`))
	icTerminal   = parseIcon(`<rect x="3" y="4" width="18" height="16" rx="2.5"/><polyline points="7 9 10 12 7 15"/><line x1="13" y1="15" x2="17" y2="15"/>`)
	icSearch     = parseIcon(`<circle cx="11" cy="11" r="7"/><line x1="20" y1="20" x2="16.65" y2="16.65"/>`)
	icPencil     = parseIcon(`<path d="M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4z"/>`)
	icFile       = parseIcon(`<path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8z"/><polyline points="14 3 14 8 19 8"/>`)
	icGitBranch  = parseIcon(`<line x1="6" y1="3" x2="6" y2="15"/><circle cx="18" cy="6" r="3"/><circle cx="6" cy="18" r="3"/><path d="M18 9a9 9 0 0 1-9 9"/>`)
	icServer     = parseIcon(`<rect x="3" y="4" width="18" height="6" rx="2"/><rect x="3" y="14" width="18" height="6" rx="2"/><line x1="7" y1="7" x2="7.01" y2="7"/><line x1="7" y1="17" x2="7.01" y2="17"/>`)
	icShield     = parseIcon(`<path d="M12 3l7 3v6c0 4.5-3 7.5-7 9-4-1.5-7-4.5-7-9V6l7-3z"/>`)
	icAlert      = parseIcon(`<path d="M10.29 3.86L1.82 18a2 2 0 0 0 1.71 3h16.94a2 2 0 0 0 1.71-3L13.71 3.86a2 2 0 0 0-3.42 0z"/><line x1="12" y1="9" x2="12" y2="13"/><line x1="12" y1="17" x2="12.01" y2="17"/>`)
	icCheck      = parseIcon(`<polyline points="20 6 9 17 4 12"/>`)
	icClose      = parseIcon(`<line x1="18" y1="6" x2="6" y2="18"/><line x1="6" y1="6" x2="18" y2="18"/>`)
	icPalette    = parseIcon(`<line x1="4" y1="6" x2="20" y2="6"/><circle cx="9" cy="6" r="2"/><line x1="4" y1="12" x2="20" y2="12"/><circle cx="15" cy="12" r="2"/><line x1="4" y1="18" x2="20" y2="18"/><circle cx="11" cy="18" r="2"/>`)
	icKeyboard   = parseIcon(`<rect x="2" y="5" width="20" height="14" rx="2"/><line x1="6" y1="10" x2="6.01" y2="10"/><line x1="10" y1="10" x2="10.01" y2="10"/><line x1="14" y1="10" x2="14.01" y2="10"/><line x1="18" y1="10" x2="18.01" y2="10"/><line x1="7" y1="15" x2="17" y2="15"/>`)
	icSpark      = parseIcon(`<line x1="12" y1="3" x2="12" y2="21"/><line x1="3" y1="12" x2="21" y2="12"/><line x1="5.6" y1="5.6" x2="18.4" y2="18.4"/><line x1="18.4" y1="5.6" x2="5.6" y2="18.4"/>`)
	icOrbit      = parseIcon(`<circle cx="12" cy="12" r="7.5"/><circle cx="12" cy="12" r="2.8"/>`)
)

func glyph(ic *myui.SVG, size float32, col s.Color) myui.Element {
	return myui.Icon(ic).Style(s.Width(size), s.Height(size), s.TextColor(col), s.NoShrink(true))
}

// iconBtn draws a quiet borderless chrome button (hover wash only, zero borders).
func iconBtn(ic *myui.SVG, label any, onClick func()) myui.Element {
	el := myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
		s.Width(28), s.Height(28), s.Radius(7), s.NoShrink(true),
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
	el.Children(func() {
		glyph(ic, 15, colBarInk)
	})
	return el
}

func agentMark(p client.Provider, size float32) {
	if p == client.ProviderCodex {
		glyph(icOrbit, size, colTextSecondary)
		return
	}
	glyph(icSpark, size, colClaudeMark)
}

func toolGlyph(name string) *myui.SVG {
	switch name {
	case "Shell":
		return icTerminal
	case "Edit":
		return icPencil
	case "Read":
		return icFile
	default:
		return icSearch
	}
}
