//go:build !ios && !android

package ui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

const terminalAvailable = true

func terminalFontFamily() string {
	return "monospace"
}

func shoalTerminalLightTheme() *terminal.Theme {
	return &terminal.Theme{
		Foreground: s.Hex("#1b1b1e"),
		Background: s.Hex(canvasLight),
		Cursor:     s.Hex("#1b1b1e"),
		CursorText: s.Hex(canvasLight),
		Selection:  s.RGBA(110, 126, 168, 0.26),
		Palette: [16]s.Color{
			s.Hex("#1b1b1e"), s.Hex("#c82829"), s.Hex("#1a7f37"), s.Hex("#9a6700"),
			s.Hex("#0969da"), s.Hex("#8250df"), s.Hex("#0b7285"), s.Hex("#57606a"),
			s.Hex("#6e7781"), s.Hex("#cf222e"), s.Hex("#2da44e"), s.Hex("#bf8700"),
			s.Hex("#218bff"), s.Hex("#a475f9"), s.Hex("#1b7c83"), s.Hex("#8c959f"),
		},
	}
}

func shoalTerminalDarkTheme() *terminal.Theme {
	return &terminal.Theme{
		Foreground: s.Hex("#ededef"),
		Background: s.Hex(canvasDark),
		Cursor:     s.Hex("#ededef"),
		CursorText: s.Hex(canvasDark),
		Selection:  s.RGBA(146, 162, 198, 0.30),
		Palette: [16]s.Color{
			s.Hex("#1e1e22"), s.Hex("#f87171"), s.Hex("#34d399"), s.Hex("#f5b942"),
			s.Hex("#60a5fa"), s.Hex("#c084fc"), s.Hex("#22d3ee"), s.Hex("#d4d4d8"),
			s.Hex("#71717a"), s.Hex("#fca5a5"), s.Hex("#6ee7b7"), s.Hex("#fcd34d"),
			s.Hex("#93c5fd"), s.Hex("#d8b4fe"), s.Hex("#67e8f9"), s.Hex("#ffffff"),
		},
	}
}

type panelTerminal struct {
	term        *terminal.Terminal
	dir         string
	instanceSeq int
	gen         *myui.Signal[int]
	exited      *myui.Signal[bool]
	exitCode    *myui.Signal[int]
	errText     *myui.Signal[string]
}

func newPanelTerminal(dir string) *panelTerminal {
	return &panelTerminal{
		dir:      dir,
		gen:      myui.NewSignal(0),
		exited:   myui.NewSignal(false),
		exitCode: myui.NewSignal(0),
		errText:  myui.NewSignal(""),
	}
}

func (t *panelTerminal) start(a *App, tab *panelTab) {
	if t.term != nil {
		select {
		case <-t.term.Done():
			t.exited.Set(true)
			return
		default:
			return
		}
	}
	t.instanceSeq++
	mySeq := t.instanceSeq
	t.exited.Set(false)
	t.errText.Set("")
	term, err := terminal.New(terminal.Options{
		Dir:              t.dir,
		ShellIntegration: true,
		Font: terminal.Font{
			Family:     terminalFontFamily(),
			Size:       12.5,
			LineHeight: 1.15,
		},
		Theme:           shoalTerminalLightTheme(),
		DarkTheme:       shoalTerminalDarkTheme(),
		Padding:         terminal.Padding{X: 12, Y: 10},
		PaddingColor:    terminal.PaddingExtend,
		MinimumContrast: 3.0,
		CopyOnSelect:    terminal.CopyOnSelectClipboard,
		OptionAsAlt:     true,
		OnTitle: func(title string) {
			title = strings.TrimSpace(title)
			if title == "" || tab == nil {
				return
			}
			a.postUI(func() {
				if t.instanceSeq != mySeq {
					return
				}
				tab.title.Set(title)
			})
		},
		OnExit: func(code int) {
			a.postUI(func() {
				if t.instanceSeq != mySeq {
					return
				}
				t.exitCode.Set(code)
				t.exited.Set(true)
			})
		},
	})
	if err != nil {
		t.errText.Set(err.Error())
		return
	}
	t.term = term
}

func (t *panelTerminal) restart(a *App, tab *panelTab) {
	t.close()
	t.start(a, tab)
	t.gen.Update(func(v int) int { return v + 1 })
}

func (t *panelTerminal) view(p *workspacePanel, tab *panelTab) {
	myui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(colCanvasBg)).Children(func() {
		myui.Show(func() bool { return t.errText.Get() != "" }, func() {
			myui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(24), s.Gap(10)).Children(func() {
				glyph(icTerminal, 24, colTextTertiary)
				myui.Text(t.errText.Get).Style(s.FontSize(12.5), s.TextColor(colTextSecondary))
				quietActionPill(p.tr("重试", "Retry"), false, func() { t.restart(p.App, tab) })
			})
		})
		myui.DynamicOn(t.gen.Get, func(_ int) {
			if t.term != nil {
				terminal.View(t.term).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Focus()
			}
		})
		myui.Show(t.exited.Get, func() {
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
				s.Padding(8, 12), s.Gap(8), s.NoShrink(true),
				s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
				s.Background(colSurfaceSubtle),
			).Children(func() {
				myui.Text(func() string {
					return fmt.Sprintf(p.tr("终端已退出 (状态码 %d)", "Terminal exited (code %d)"), t.exitCode.Get())
				}).Style(s.FontSize(12), s.TextColor(colTextSecondary))
				quietActionPill(p.tr("重新打开", "Restart"), false, func() { t.restart(p.App, tab) })
			})
		})
	})
}

func (t *panelTerminal) close() {
	t.instanceSeq++
	if t.term != nil {
		term := t.term
		t.term = nil
		go term.Close()
	}
}
