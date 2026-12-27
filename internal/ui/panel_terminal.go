//go:build !ios && !android

package ui

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"strings"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

func terminalFontFamily() string {
	return "monospace"
}

func shoalTerminalLightTheme() *terminal.Theme {
	return &terminal.Theme{
		Foreground: s.Hex("#0a0a0a"),
		Background: s.Hex(canvasLight),
		Cursor:     s.Hex("#0a0a0a"),
		CursorText: s.Hex(canvasLight),
		Selection:  s.RGBA(110, 126, 168, 0.24),
		Palette: [16]s.Color{
			s.Hex("#171717"), s.Hex("#dc2626"), s.Hex("#16a34a"), s.Hex("#b4690e"),
			s.Hex("#2563eb"), s.Hex("#7c3aed"), s.Hex("#0891b2"), s.Hex("#525252"),
			s.Hex("#737373"), s.Hex("#ef4444"), s.Hex("#22c55e"), s.Hex("#d97706"),
			s.Hex("#3b82f6"), s.Hex("#8b5cf6"), s.Hex("#06b6d4"), s.Hex("#a3a3a3"),
		},
	}
}

func shoalTerminalDarkTheme() *terminal.Theme {
	return &terminal.Theme{
		Foreground: s.Hex("#fafafa"),
		Background: s.Hex(canvasDark),
		Cursor:     s.Hex("#fafafa"),
		CursorText: s.Hex(canvasDark),
		Selection:  s.RGBA(146, 162, 198, 0.28),
		Palette: [16]s.Color{
			s.Hex("#262626"), s.Hex("#ff6467"), s.Hex("#34d399"), s.Hex("#f5b942"),
			s.Hex("#6aa6ff"), s.Hex("#c084fc"), s.Hex("#22d3ee"), s.Hex("#d4d4d4"),
			s.Hex("#737373"), s.Hex("#fca5a5"), s.Hex("#6ee7b7"), s.Hex("#fcd34d"),
			s.Hex("#93c5fd"), s.Hex("#d8b4fe"), s.Hex("#67e8f9"), s.Hex("#fafafa"),
		},
	}
}

type panelTerminal struct {
	term        *terminal.Terminal
	conn        client.TerminalConn // the hosted terminal behind term, nil for a local shell
	openCancel  context.CancelFunc  // ends the hosted terminal's open in flight, if the tab is closed first
	dir         string
	instanceSeq int
	gen         *myui.Signal[int]
	opening     *myui.Signal[bool]
	exited      *myui.Signal[bool]
	exitCode    *myui.Signal[int]
	dropped     *myui.Signal[bool] // ended with the connection, so the shell may live on
	overrun     *myui.Signal[bool] // ended because terminal output exceeded the client buffer
	errText     *myui.Signal[string]
	pending     []string // command cards' commands, in order, waiting for the shell the Engine is opening
	lineEnd     string   // Enter for the shell's host: CR on Windows, LF elsewhere
}

func newPanelTerminal(dir string) *panelTerminal {
	return &panelTerminal{
		dir:      dir,
		gen:      myui.NewSignal(0),
		opening:  myui.NewSignal(false),
		exited:   myui.NewSignal(false),
		exitCode: myui.NewSignal(0),
		dropped:  myui.NewSignal(false),
		overrun:  myui.NewSignal(false),
		errText:  myui.NewSignal(""),
	}
}

func terminalFontForPrefs(p client.AppPrefs) terminal.Font {
	fam := strings.TrimSpace(p.TerminalFontFamily)
	if fam == "" {
		fam = terminalFontFamily()
	}
	sz := p.TerminalFontSize
	if sz < 11 || sz > 18 {
		sz = 13
	}
	return terminal.Font{
		Family:     fam,
		Size:       sz,
		LineHeight: 1.15,
	}
}

func (a *App) syncOpenTerminalsFont(p client.AppPrefs) {
	f := terminalFontForPrefs(p)
	for _, ps := range a.panelSessions {
		if ps == nil {
			continue
		}
		for _, tab := range ps.tabs.Peek() {
			if tab != nil && tab.term != nil && tab.term.term != nil {
				tab.term.term.SetFont(f)
			}
		}
	}
}

func panelTerminalOptions(dir string, hosted bool, p client.AppPrefs) terminal.Options {
	copyOnSelect := terminal.CopyOnSelectNone
	if p.TerminalCopySelect {
		copyOnSelect = terminal.CopyOnSelectClipboard
	}
	// A hosted shell gets no prompt markers from the Engine, so its prompt is not
	// cleared on resize the way a local zsh's is.
	// The view says itself how a hosted terminal ended, with its code or the connection's
	// loss, and offers to reopen it: the terminal's own dim line would say it a second time.
	return terminal.Options{
		Dir:              dir,
		ShellIntegration: !hosted,
		Font:             terminalFontForPrefs(p),
		Theme:            shoalTerminalLightTheme(),
		DarkTheme:        shoalTerminalDarkTheme(),
		Padding:          terminal.Padding{X: 12, Y: 10},
		PaddingColor:     terminal.PaddingExtend,
		MinimumContrast:  4.5,
		CopyOnSelect:     copyOnSelect,
		OptionAsAlt:      p.TerminalOptionAlt,
		NoExitMessage:    hosted,
	}
}

// start shows the conversation's terminal: a shell this machine runs for a conversation on
// it, or one its Engine hosts. The one to run is the tab's: hosted is set for a conversation
// whose Agent runs elsewhere, which on the phone is every conversation.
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
	t.close()
	t.instanceSeq++
	mySeq := t.instanceSeq
	t.exited.Set(false)
	t.dropped.Set(false)
	t.overrun.Set(false)
	t.errText.Set("")
	t.conn = nil
	p := a.shellApp().appPrefs.Peek()
	opts := panelTerminalOptions(t.dir, tab.hosted != nil, p)
	opts.OnTitle = func(title string) {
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
	}
	opts.OnExit = func(code int) {
		a.postUI(func() {
			if t.instanceSeq != mySeq {
				return
			}
			// A hosted terminal ends by the Engine's word: the shell's code, or the
			// connection's loss, which is no exit of the shell.
			if t.conn != nil {
				err := t.conn.Err()
				t.overrun.Set(errors.Is(err, client.ErrTerminalOverrun))
				t.dropped.Set(err != nil && !errors.Is(err, client.ErrTerminalOverrun))
				code = t.conn.ExitCode()
			}
			t.exitCode.Set(code)
			t.exited.Set(true)
		})
	}
	// Enter is the shell host's: Windows ConPTY + PowerShell (PSReadLine) submits a line on
	// CR and takes LF as a newline in it; a shell elsewhere takes LF.
	if tab.hosted == nil {
		t.lineEnd = lineEnd(runtime.GOOS)
		term, err := terminal.New(opts)
		if err != nil {
			slog.Warn("start local terminal failed", "error", err)
			t.fail(formatClientErr(a.strPeek(), err))
			return
		}
		// The shell is there, and takes what is sent from now on; nothing waits for it, as
		// start begins by closing what was.
		t.term = term
		return
	}
	t.lineEnd = lineEnd(a.hostGOOS(tab.hosted.hostID))
	t.startHosted(a, tab, opts, mySeq)
}

// startHosted has the Engine start the shell, off the UI thread, and shows it once the
// terminal is open. An open that fails, or that the tab closed while it was in flight,
// leaves nothing behind: the open is canceled with the tab, and a shell the Engine started
// anyway is closed at once.
func (t *panelTerminal) startHosted(a *App, tab *panelTab, opts terminal.Options, mySeq int) {
	src := tab.hosted
	ctx, cancel := context.WithCancel(context.Background())
	t.openCancel = cancel
	t.opening.Set(true)
	go func() {
		conn, err := src.client.OpenTerminal(ctx, src.hostID, src.sessionID, src.cwd)
		a.postUI(func() {
			if t.instanceSeq != mySeq {
				if conn != nil {
					go func() { _ = conn.Close() }()
				}
				return
			}
			if err != nil {
				slog.Warn("open hosted terminal failed", "host", src.hostID, "session", src.sessionID, "error", err)
				t.fail(formatClientErr(a.strPeek(), err))
				return
			}
			opts.Conn = conn
			term, err := terminal.New(opts)
			if err != nil {
				slog.Warn("init hosted terminal failed", "host", src.hostID, "session", src.sessionID, "error", err)
				t.fail(formatClientErr(a.strPeek(), err))
				go func() { _ = conn.Close() }()
				return
			}
			t.openCancel = nil
			t.opening.Set(false)
			t.conn = conn
			t.term = term
			// The view shows the terminal once it is there.
			t.gen.Update(func(v int) int { return v + 1 })
			t.flushPending()
		})
	}()
}

func (t *panelTerminal) restart(a *App, tab *panelTab) {
	t.close()
	t.start(a, tab)
	t.gen.Update(func(v int) int { return v + 1 })
}

// submit has the shell run cmd, as Enter does. A shell not there yet, one the Engine is
// opening, runs the commands in the order they came once it is.
func (t *panelTerminal) submit(cmd string) {
	if t.term == nil {
		t.pending = append(t.pending, cmd)
		return
	}
	t.term.Send([]byte(cmd + t.lineEnd))
}

// flushPending has the shell run the commands that waited for it, in order.
func (t *panelTerminal) flushPending() {
	for _, cmd := range t.pending {
		t.term.Send([]byte(cmd + t.lineEnd))
	}
	t.pending = nil
}

// fail ends an attempt to start the shell, saying why in errText. The commands that waited
// are dropped with it: the terminal's own 重试 opens a shell, and nothing runs in it
// unasked; the card's 「运行」 sends a command again when asked.
func (t *panelTerminal) fail(msg string) {
	if t.openCancel != nil {
		t.openCancel()
		t.openCancel = nil
	}
	t.opening.Set(false)
	t.errText.Set(msg)
	t.pending = nil
}

// cancelOpen aborts an in-flight hosted terminal open, discards any late connection,
// drops queued commands, and transitions to a retryable canceled state.
func (t *panelTerminal) cancelOpen(msg string) {
	if !t.opening.Peek() {
		return
	}
	t.close()
	t.errText.Set(msg)
}

// ended reports whether the terminal's shell has ended, by the terminal itself: exited is
// set a frame later, from OnExit, after the terminal has closed its input, and what is sent
// to an ended terminal is dropped.
func (t *panelTerminal) ended() bool {
	if t.term == nil {
		return false
	}
	select {
	case <-t.term.Done():
		return true
	default:
		return false
	}
}

// lineEnd is Enter for a shell on goos: Windows ConPTY + PowerShell (PSReadLine) submits a
// command line on CR and takes LF as a newline in it; elsewhere a shell takes LF.
func lineEnd(goos string) string {
	if goos == "windows" {
		return "\r"
	}
	return "\n"
}

// hostGOOS is the operating system of the Engine of host hostID, as Host.OS names it
// ("darwin/arm64"); "" when there is no such host.
func (a *App) hostGOOS(hostID string) string {
	for _, h := range a.hosts.Peek() {
		if h.ID == hostID {
			goos, _, _ := strings.Cut(h.OS, "/")
			return goos
		}
	}
	return ""
}

func (t *panelTerminal) view(p *workspacePanel, tab *panelTab) {
	btnH := pickerDimension(toolbarControl, mobileTouchTarget)
	myui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(colCanvasBg)).Children(func() {
		myui.Show(t.opening.Get, func() {
			myui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(24), s.Gap(12)).Children(func() {
				emptyIconBadge(icTerminal)
				label := p.tr("正在连接远程终端…", "Connecting to remote terminal…")
				if host := strings.TrimSpace(p.name); host != "" {
					label = fmt.Sprintf(p.tr("正在连接 %s 终端…", "Connecting to %s terminal…"), host)
				}
				loadingMessage(label)
				sizedActionBtn(p.tr("取消", "Cancel"), btnH, false, func() {
					t.cancelOpen(p.tr("已取消连接远程终端", "Terminal connection canceled"))
				})
			})
		})
		myui.Show(func() bool { return t.errText.Get() != "" }, func() {
			myui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(24), s.Gap(12)).Children(func() {
				emptyMessage(icTerminal, t.errText.Get, "")
				sizedActionBtn(p.tr("重试", "Retry"), btnH, false, func() { t.restart(p.App, tab) })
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
				s.Background(colCanvasSubtle),
			).Children(func() {
				myui.Text(func() string {
					if t.overrun.Get() {
						return p.tr("终端输出过多，连接已关闭", "Terminal output exceeded the buffer and was closed")
					}
					if t.dropped.Get() {
						return p.tr("终端连接已断开", "Terminal disconnected")
					}
					return fmt.Sprintf(p.tr("终端已退出 (状态码 %d)", "Terminal exited (code %d)"), t.exitCode.Get())
				}).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.MinWidth(0), s.Grow(1))
				sizedActionBtn(p.tr("重新打开", "Restart"), btnH, false, func() { t.restart(p.App, tab) })
			})
		})
	})
}

func (t *panelTerminal) close() {
	t.instanceSeq++
	// What waited for the shell does not outlive the terminal.
	t.pending = nil
	t.opening.Set(false)
	if t.openCancel != nil {
		t.openCancel()
		t.openCancel = nil
	}
	if t.term != nil {
		term := t.term
		t.term = nil
		go term.Close()
	}
}

// runInTerminal has the panel's terminal run a command card's command, as the user typed
// it and Enter: the terminal showing, else the last opened, is opened for the command if
// there is none and reopened if its shell ended. It shows with the focus; the Agent is not
// told, and the conversation keeps no record.
func (p *workspacePanel) runInTerminal(cmd string) {
	tab := p.state.terminalTab()
	if tab == nil {
		p.openTerminalTab()
		if tab = p.state.terminalTab(); tab == nil {
			return // openTerminalTab said why
		}
	}
	if tab.term.ended() || tab.term.errText.Peek() != "" {
		tab.term.restart(p.App, tab)
	}
	// A command ending in a newline would run the empty line after it.
	tab.term.submit(strings.TrimRight(cmd, "\r\n"))
	p.focusTerminal(tab)
}

// focusTerminal shows tab, a terminal of the panel, with the focus: its view is built
// afresh and gives the terminal the focus, whether the tab was just chosen or was showing.
func (p *workspacePanel) focusTerminal(tab *panelTab) {
	p.state.activeTabID.Set(tab.id)
	tab.term.gen.Update(func(v int) int { return v + 1 })
	p.App.showInspector(classifyWidth(p.App.ctx.Size().Peek().Width))
}
