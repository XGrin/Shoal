//go:build !ios && !android

package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/engine"
	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/transport"
	"github.com/egoist/mygo/plugins/terminal"
	myui "github.com/egoist/mygo/ui"
)

// A phone in the hand, in DIPs: an iPhone's window and what covers its edges, the status bar
// and the home indicator, the keyboard over the home indicator, and turned sideways with the
// cutout on one side.
const (
	phoneW, phoneH = 390., 844.
	phoneKeysH     = 336.
	phoneTop       = 59.
	phoneHomeBar   = 34.
)

// What covers the phone window's edges, in DIPs, as SetInsets takes them: the status bar
// and the home indicator; with the keyboard up; and turned sideways, the cutout on one side.
var (
	phonePortrait = [4]float32{phoneTop, 0, phoneHomeBar, 0} // top, right, bottom, left
	phoneKeys     = [4]float32{phoneTop, 0, phoneKeysH, 0}
	phoneSideways = [4]float32{0, 47, 21, 47} // landscape
)

// phoneInsets sets what covers the window's edges, as SetInsets takes them.
func phoneInsets(tt *myui.Tester, in [4]float32) {
	tt.SetInsets(in[0], in[1], in[2], in[3])
	settleFrames(tt)
}

// phoneTerminalApp is the phone layout over a remote host, a conversation open and its
// workspace inspector up as the sheet the phone shows it in, with a terminal opened in the
// conversation's project on the host's Engine.
func phoneTerminalApp(t *testing.T, width, height float32, in [4]float32) (*App, *myui.Tester, *fakeTerminalHost) {
	t.Helper()
	if !terminalAvailable() {
		t.Skip("MyGo's terminal view has no build for this platform")
	}
	host := newFakeTerminalHost()
	c := &hostedPanelClient{panelTester: newPanelTester(client.NewMockClient(client.MockOptions{})), host: host}
	a := NewApp(c, Options{Lang: LangZH})
	tt := newUITester(t, a.View, width, height)
	t.Cleanup(func() { tt.Close() })
	phoneInsets(tt, in)
	a.selectSession(client.SessionKey{HostID: "nas-linux", SessionID: "sess-remote-edge"}, true)
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	if a.router.Path() != "/session/nas-linux/sess-remote-edge" {
		t.Fatalf("the conversation did not open on the phone; route %q", a.router.Path())
	}
	if err := tt.Click("右侧边栏"); err != nil {
		t.Fatalf("open the inspector: %v; texts=%q", err, tt.Texts())
	}
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	if !a.mobileInspector.Peek() {
		t.Fatalf("the inspector did not come up as the phone's sheet: %v", tt.Texts())
	}
	openPhoneTerminal(t, tt)
	host.waitOpened(t, 0)
	if got := host.open(0); got != (hostedOpen{"nas-linux", "sess-remote-edge", "/srv/repos/edge-gateway"}) {
		t.Fatalf("open = %+v", got)
	}
	tab := terminalTab(a)
	if tab == nil || tab.hosted == nil {
		t.Fatal("the phone was not given a terminal the Engine hosts")
	}
	showOutput(t, tt, tab, host.conn(t, 0), "shell on engine\r\n$ ", "shell on engine")
	return a, tt, host
}

func openPhoneTerminal(t *testing.T, tt *myui.Tester) {
	t.Helper()
	if err := tt.Click("终端"); err != nil {
		t.Fatalf("the phone's panel offers no terminal: %v; texts=%q", err, tt.Texts())
	}
	settlePanelAnim(tt)
}

// shown is what the terminal's view shows, its rows from the top, as the scrollback stands.
func shown(term *terminal.Terminal) string {
	vp := term.Viewport()
	var b strings.Builder
	for y := range vp.Rows {
		b.WriteString(strings.TrimRight(term.RowText(y), " "))
		b.WriteByte('\n')
	}
	return b.String()
}

// terminalRect is where the terminal's view is on the screen.
func terminalRect(t *testing.T, tt *myui.Tester) myui.Rect {
	t.Helper()
	r, ok := tt.Find("Terminal")
	if !ok {
		t.Fatalf("no terminal in view: %q", tt.Texts())
	}
	return r
}

// The keyboard leaves the terminal whole above it, and the shell on the Engine is told the
// size the view has there: the same columns, fewer rows, and the portrait's again once the
// keyboard goes.
func TestPhoneTerminalStaysAboveTheKeyboardAndResizesTheShell(t *testing.T) {
	a, tt, host := phoneTerminalApp(t, phoneW, phoneH, phonePortrait)
	conn := host.conn(t, 0)
	portrait := conn.waitResized(t, tt, 1, "the portrait size")
	if r := terminalRect(t, tt); r.Y+r.H > phoneH-phonePortrait[2]+0.5 {
		t.Fatalf("the terminal runs under the home indicator: it ends at %.1f, the inset at %.0f", r.Y+r.H, phoneH-phonePortrait[2])
	}
	if portrait[0] < 30 || portrait[0] > 70 || portrait[1] < 10 || portrait[1] > 50 {
		t.Fatalf("the portrait size %v is not one a phone's sheet fits", portrait)
	}

	phoneInsets(tt, phoneKeys)
	withKeys := conn.waitResized(t, tt, 2, "the size under the keyboard")
	if r := terminalRect(t, tt); r.Y+r.H > phoneH-phoneKeys[2]+0.5 {
		t.Fatalf("the terminal runs under the keyboard: it ends at %.1f, the keyboard at %.0f", r.Y+r.H, phoneH-phoneKeys[2])
	}
	if withKeys[0] != portrait[0] || withKeys[1] >= portrait[1] {
		t.Fatalf("the size under the keyboard = %v, the portrait's = %v; want the same columns and fewer rows", withKeys, portrait)
	}

	phoneInsets(tt, phonePortrait)
	if again := conn.waitResized(t, tt, 3, "the size after the keyboard"); again != portrait {
		t.Fatalf("the size after the keyboard = %v, want the portrait's %v", again, portrait)
	}
	// What the shell writes under the keyboard shows above it.
	showOutput(t, tt, terminalTab(a), conn, "typed under the keyboard\r\n", "typed under the keyboard")
}

// Turned sideways, the view takes the window's width and the shell on the Engine is told
// the wider size; the output before the turn is laid out again at it.
func TestPhoneTerminalTurnsWithThePhone(t *testing.T) {
	a, tt, host := phoneTerminalApp(t, phoneW, phoneH, phonePortrait)
	conn := host.conn(t, 0)
	tab := terminalTab(a)
	portrait := conn.waitResized(t, tt, 1, "the portrait size")

	tt.Resize(phoneH, phoneW)
	phoneInsets(tt, phoneSideways)
	sideways := conn.waitResized(t, tt, 2, "the landscape size")
	if sideways[0] <= portrait[0] || sideways[1] >= portrait[1] {
		t.Fatalf("the landscape size %v against the portrait's %v; want more columns and fewer rows", sideways, portrait)
	}
	if r := terminalRect(t, tt); r.X < phoneSideways[3]-0.5 || r.X+r.W > phoneH-phoneSideways[1]+0.5 {
		t.Fatalf("the terminal runs under the cutout: x %.1f..%.1f, the safe area %.0f..%.0f", r.X, r.X+r.W, phoneSideways[3], phoneH-phoneSideways[1])
	}
	showOutput(t, tt, tab, conn, "sideways\r\n", "sideways")

	// Back upright, the portrait's size again.
	tt.Resize(phoneW, phoneH)
	phoneInsets(tt, phonePortrait)
	if again := conn.waitResizedTo(t, tt, portrait, "the size back upright"); again[0] != portrait[0] || again[1] != portrait[1] {
		t.Fatalf("the size back upright = %v, want the portrait's %v", again, portrait)
	}
}

// Output that scrolled off the screen stays in the terminal's scrollback through the
// keyboard coming up and the phone turning: the view shows the screen's last lines at each
// size, and scrolled back the top of the history, until it returns to the end.
func TestPhoneTerminalKeepsItsScrollbackThroughKeyboardAndTurn(t *testing.T) {
	a, tt, host := phoneTerminalApp(t, phoneW, phoneH, phonePortrait)
	conn := host.conn(t, 0)
	tab := terminalTab(a)
	term := tab.term.term
	var out strings.Builder
	for i := range 80 {
		fmt.Fprintf(&out, "line-%02d\r\n", i+1)
	}
	showOutput(t, tt, tab, conn, out.String(), "line-80")
	atEnd := func(what string) {
		t.Helper()
		vp := term.Viewport()
		if !vp.AtBottom || vp.Total <= vp.Rows {
			t.Fatalf("%s: the view is not at the end of a scrolled screen: %+v", what, vp)
		}
		if s := shown(term); !strings.Contains(s, "line-80") || strings.Contains(s, "line-01") {
			t.Fatalf("%s: the view shows %q, want the last lines and not the first", what, s)
		}
		if !strings.Contains(term.Text(), "line-01") {
			t.Fatalf("%s: the first lines left the scrollback", what)
		}
	}
	atTop := func(what string) {
		t.Helper()
		if vp := term.Viewport(); vp.Top != 0 || vp.AtBottom {
			t.Fatalf("%s: the view is not at the top of the history: %+v", what, vp)
		}
		if s := shown(term); !strings.Contains(s, "line-01") || strings.Contains(s, "line-80") {
			t.Fatalf("%s: the view shows %q, want the first lines", what, s)
		}
	}
	atEnd("in portrait")

	phoneInsets(tt, phoneKeys)
	conn.waitResized(t, tt, 2, "the size under the keyboard")
	atEnd("under the keyboard")
	// Scrolled back under the keyboard, the view shows the top of the history, whole above it.
	term.ScrollToRow(0)
	settleFrames(tt)
	atTop("scrolled back under the keyboard")
	if r := terminalRect(t, tt); r.Y+r.H > phoneH-phoneKeys[2]+0.5 {
		t.Fatalf("scrolled back, the terminal runs under the keyboard: it ends at %.1f", r.Y+r.H)
	}

	// The keyboard goes, and the phone turns: the history is laid out again at each size,
	// and the view stays where the user left it.
	phoneInsets(tt, phonePortrait)
	conn.waitResized(t, tt, 3, "the size after the keyboard")
	atTop("after the keyboard")
	tt.Resize(phoneH, phoneW)
	phoneInsets(tt, phoneSideways)
	conn.waitResized(t, tt, 4, "the landscape size")
	atTop("turned sideways")

	term.ScrollToBottom()
	settleFrames(tt)
	atEnd("turned sideways, back at the end")
}

// A refusal shows why with a way to retry, and once the device is allowed the retry opens
// the terminal; a connection lost in use says so and reopening asks the Engine anew.
func TestPhoneTerminalRefusalAllowanceDisconnectAndReopen(t *testing.T) {
	a, tt, host := phoneTerminalApp(t, phoneW, phoneH, phonePortrait)
	conn := host.conn(t, 0)
	tab := terminalTab(a)
	showOutput(t, tt, tab, conn, "first shell\r\n", "first shell")
	conn.drop()
	waitForUI(t, tt, 5*time.Second, "the disconnected bar", func() bool { return tt.HasText("终端连接已断开") })
	if !tt.HasText("重新打开") {
		t.Fatal("no way to reopen the terminal")
	}
	// The device's right was withdrawn meanwhile: reopening is refused, and says why.
	host.refuse(&protocol.RPCError{Code: protocol.ErrCodeUnauthorized, Message: "this device is not allowed to open terminals"})
	if err := tt.Click("重新打开"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 5*time.Second, "the refusal", func() bool { return tt.HasText(copyZH.ErrPermission) })
	if !tt.HasText("重试") {
		t.Fatal("no retry offered after a refused reopen")
	}
	host.waitOpened(t, 1)
	// Allowed again: the retry opens a terminal on the Engine, and the view shows its shell.
	host.refuse(nil)
	if err := tt.Click("重试"); err != nil {
		t.Fatal(err)
	}
	host.waitOpened(t, 2)
	showOutput(t, tt, tab, host.conn(t, 1), "second shell\r\n", "second shell")
	if tt.HasText("终端连接已断开") || tt.HasText(copyZH.ErrPermission) {
		t.Fatal("an old message stayed over the reopened terminal")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
}

// A phone on a real Engine opens a terminal there once the local admin grants its device the
// right: refused before, the shell's output after, the connection's loss reported as that
// and not as the shell's exit, and a new terminal on reopening.
func TestPhoneOpensEngineHostedTerminalAfterTheGrantEndToEnd(t *testing.T) {
	if !terminalAvailable() {
		t.Skip("MyGo's terminal view has no build for this platform")
	}
	t.Setenv("SHELL", "/bin/sh")
	eng, err := engine.Open(engine.Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{&uiFakeAdapter{provider: protocol.ProviderCodex}}})
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	phoneTok, _ := transport.GenerateToken()
	digest := transport.HashToken(phoneTok)
	phoneCred, err := eng.Store().CreateCredential("iPhone", fmt.Sprintf("%x", digest))
	if err != nil {
		t.Fatalf("CreateCredential: %v", err)
	}
	tokens := transport.NewTokenStore()
	tokens.AddCredential(phoneCred.ID, "iPhone", digest, false)
	adminTok, _ := transport.GenerateToken()
	tokens.AddLocalOnlyToken("desktop", adminTok)
	srv := transport.NewServer(eng, tokens, transport.ServerOptions{LoopbackOnly: true})
	wsURL, err := srv.Start("127.0.0.1:0")
	if err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = srv.Close(ctx)
		cancel()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// The desktop on the Engine's machine manages the devices.
	admin := client.NewEngineClient(client.EngineClientOptions{DeltaCoalesce: -1})
	t.Cleanup(func() { _ = admin.Close() })
	admin.AddHost(client.HostConfig{ID: "mac", Name: "mac", Kind: client.HostLocal, URL: wsURL, Token: adminTok})
	if err := admin.ConnectHost(ctx, "mac"); err != nil {
		t.Fatalf("admin ConnectHost: %v", err)
	}
	// The phone reaches the Engine as a remote host, as every host it has is.
	ec := client.NewEngineClient(client.EngineClientOptions{DeltaCoalesce: -1})
	t.Cleanup(func() { _ = ec.Close() })
	ec.AddHost(client.HostConfig{ID: "mac", Name: "Studio Mac", Kind: client.HostRemote, URL: wsURL, Token: phoneTok})
	if err := ec.ConnectHost(ctx, "mac"); err != nil {
		t.Fatalf("phone ConnectHost: %v", err)
	}
	dir := t.TempDir()
	ws, err := ec.AddWorkspace(ctx, "mac", "edge", dir)
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := ec.CreateSession(ctx, "mac", ws.ID, client.ProviderCodex, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	app := NewApp(ec, Options{Lang: LangZH})
	tt := newUITester(t, app.View, phoneW, phoneH)
	t.Cleanup(func() { tt.Close() })
	phoneInsets(tt, phonePortrait)
	waitForUI(t, tt, 10*time.Second, "the session to reach the phone", func() bool {
		return slices.ContainsFunc(app.sessionsByH.Peek()["mac"], func(s client.Session) bool { return s.ID == sess.ID })
	})
	selectSessionAndWait(t, tt, app, sess.Key(), true)
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	if err := tt.Click("右侧边栏"); err != nil {
		t.Fatalf("open the inspector: %v; texts=%q", err, tt.Texts())
	}
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)

	// Without the right, the open is refused, and the panel says why.
	openPhoneTerminal(t, tt)
	waitForUI(t, tt, 10*time.Second, "the refusal", func() bool { return tt.HasText(copyZH.ErrPermission) })
	tab := app.panelSessionFor("sess|mac|" + sess.ID).findSingleton(tabTerminal)
	if tab == nil || tab.hosted == nil {
		t.Fatal("no hosted terminal tab")
	}
	// The admin grants the phone the right; the retry opens the Engine's shell.
	if _, err := admin.SetPairedCredentialTerminal(ctx, "mac", phoneCred.ID, true); err != nil {
		t.Fatalf("grant: %v", err)
	}
	if err := tt.Click("重试"); err != nil {
		t.Fatal(err)
	}
	hasPrompt := func(s string) bool {
		if runtime.GOOS == "windows" {
			return strings.Contains(s, ">")
		}
		return strings.Contains(s, "$") || strings.Contains(s, "#")
	}
	waitForUI(t, tt, 15*time.Second, "the Engine's shell to show", func() bool {
		return hasPrompt(screen(tab))
	})
	// The shell is the Engine's, in the project's directory.
	if err := tt.Focus("Terminal"); err != nil {
		t.Fatal(err)
	}
	wantDir := dir
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		wantDir = resolved
	}
	if runtime.GOOS == "windows" {
		tt.Type("pwd; Write-Output ('PHONE' + 'OK')")
	} else {
		tt.Type("pwd; echo PHONE''OK")
	}
	tt.Key(0, myui.KeyEnter)
	waitForUI(t, tt, 15*time.Second, "the command's output", func() bool {
		out := strings.ReplaceAll(screen(tab), "\n", "")
		return strings.Contains(out, "PHONEOK") && strings.Contains(out, wantDir)
	})
	// The connection drops: the bar says the terminal was disconnected, not that the shell exited.
	if err := ec.ReconnectHost(ctx, "mac"); err != nil {
		t.Fatalf("ReconnectHost: %v", err)
	}
	waitForUI(t, tt, 15*time.Second, "the disconnected bar", func() bool { return tt.HasText("终端连接已断开") })
	if tab.term.exited.Peek() && !tab.term.dropped.Peek() {
		t.Fatal("a lost connection was shown as the shell's exit")
	}
	// Reopening asks the Engine for a new terminal on the new connection.
	if err := tt.Click("重新打开"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 15*time.Second, "the reopened shell", func() bool {
		return !tt.HasText("终端连接已断开") && hasPrompt(screen(tab))
	})
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
}
