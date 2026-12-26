//go:build !ios && !android

package ui

import (
	"context"
	"errors"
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
	myui "github.com/egoist/mygo/ui"
)

func TestTerminalThemeAndFontDefaults(t *testing.T) {
	if fam := terminalFontFamily(); fam != "monospace" {
		t.Fatalf("terminalFontFamily() = %q, want monospace", fam)
	}
	lt, dt := shoalTerminalLightTheme(), shoalTerminalDarkTheme()
	if lt.Background == dt.Background {
		t.Fatal("expected distinct light and dark terminal backgrounds")
	}
	for _, hosted := range []bool{false, true} {
		opts := panelTerminalOptions("", hosted, client.AppPrefs{})
		if opts.MinimumContrast != 4.5 {
			t.Fatalf("panelTerminalOptions(hosted=%v).MinimumContrast = %v, want 4.5", hosted, opts.MinimumContrast)
		}
		if opts.ShellIntegration != !hosted {
			t.Fatalf("panelTerminalOptions(hosted=%v).ShellIntegration = %v, want %v", hosted, opts.ShellIntegration, !hosted)
		}
		if opts.NoExitMessage != hosted {
			t.Fatalf("panelTerminalOptions(hosted=%v).NoExitMessage = %v, want %v", hosted, opts.NoExitMessage, hosted)
		}
	}
}

// remoteTerminalApp is a desktop over a remote host, its panel home showing, ready for a
// terminal to be opened in the conversation's project.
func remoteTerminalApp(t *testing.T) (*App, *myui.Tester, *fakeTerminalHost, client.SessionKey) {
	t.Helper()
	host := newFakeTerminalHost()
	c := &hostedPanelClient{panelTester: newPanelTester(client.NewMockClient(client.MockOptions{})), host: host}
	a := NewApp(c, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1400, 840)
	t.Cleanup(func() { tt.Close() })
	settleFrames(tt)
	key := client.SessionKey{HostID: "nas-linux", SessionID: "sess-remote-edge"}
	a.selectSession(key, false)
	settleFrames(tt)
	if !tt.HasText("右侧边栏") {
		t.Fatalf("no panel toggle for the remote session; texts=%q", tt.Texts())
	}
	if err := tt.Click("右侧边栏"); err != nil {
		t.Fatal(err)
	}
	settlePanelAnim(tt)
	return a, tt, host, key
}

func openRemoteTerminal(t *testing.T, tt *myui.Tester) {
	t.Helper()
	if err := tt.Click("终端"); err != nil {
		t.Fatalf("click 终端: %v; texts=%q", err, tt.Texts())
	}
	settlePanelAnim(tt)
}

// A conversation on a remote host gets a terminal on that host's Engine, in the project's
// directory; what the shell writes shows, what the user types is forwarded, and the view's
// size is the shell's.
func TestRemotePanelTerminalOpensOnTheEngine(t *testing.T) {
	a, tt, host, key := remoteTerminalApp(t)
	openRemoteTerminal(t, tt)
	host.waitOpened(t, 0)
	if got := host.open(0); got != (hostedOpen{"nas-linux", key.SessionID, "/srv/repos/edge-gateway"}) {
		t.Fatalf("open = %+v", got)
	}
	conn := host.conn(t, 0)
	tab := terminalTab(a)
	showOutput(t, tt, tab, conn, "shell on engine\r\n$ ", "shell on engine")

	// What the user types reaches the shell on the Engine.
	if err := tt.Focus("Terminal"); err != nil {
		t.Fatal(err)
	}
	tt.Type("make test")
	tt.Key(0, myui.KeyEnter)
	if got := conn.input(t, 5*time.Second, "\r"); !strings.HasPrefix(got, "make test") {
		t.Fatalf("forwarded input = %q", got)
	}

	// The view tells the Engine the size it fits, and again when it changes.
	resizes := func() int {
		conn.mu.Lock()
		defer conn.mu.Unlock()
		return len(conn.resizes)
	}
	before := resizes()
	if before == 0 {
		t.Fatal("the view did not tell the Engine its size")
	}
	tt.Resize(1000, 700)
	settleFrames(tt)
	waitForUI(t, tt, 5*time.Second, "a resize after the window changed", func() bool { return resizes() > before })
	size := conn.size()
	if size[0] < 40 || size[1] < 10 || size[0] > 200 || size[1] > 60 {
		t.Fatalf("the size told to the Engine is not a view's: %v", size)
	}

	// The shell exits, and the bar says so with its code; the view says it once, without
	// the terminal's own line for an ended program.
	conn.exit(7)
	waitForUI(t, tt, 5*time.Second, "the exit bar", func() bool { return tt.HasText("终端已退出 (状态码 7)") })
	if screen := screen(tab); strings.Contains(screen, "[Process exited") {
		t.Fatalf("the terminal drew its own exit line over the bar: %q", screen)
	}
	if tab.term.exitCode.Peek() != 7 || tab.term.dropped.Peek() {
		t.Fatalf("exit = %d, dropped %v; want code 7, not dropped", tab.term.exitCode.Peek(), tab.term.dropped.Peek())
	}
	if !tt.HasText("重新打开") {
		t.Fatal("no way to reopen the terminal")
	}

	// Restart closes the old terminal on the Engine and opens a new one.
	if err := tt.Click("重新打开"); err != nil {
		t.Fatal(err)
	}
	host.waitOpened(t, 1)
	waitForUI(t, tt, 5*time.Second, "the exited terminal to be closed on the Engine", func() bool { return conn.isClosed() })
	showOutput(t, tt, tab, host.conn(t, 1), "again\r\n", "again")
	if tt.HasText("终端已退出 (状态码 7)") || tab.term.exited.Peek() {
		t.Fatal("the exit bar stayed after the restart")
	}
}

// A terminal the Engine refuses shows why, and a retry asks again.
func TestRemotePanelTerminalShowsOpenFailure(t *testing.T) {
	a, tt, host, _ := remoteTerminalApp(t)
	host.refuse(&protocol.RPCError{Code: protocol.ErrCodeUnauthorized, Message: "this device is not allowed to open terminals"})
	openRemoteTerminal(t, tt)
	waitForUI(t, tt, 5*time.Second, "the refusal", func() bool { return tt.HasText(copyZH.ErrPermission) })
	if !tt.HasText("重试") {
		t.Fatal("no retry offered after a refused open")
	}
	host.refuse(nil)
	if err := tt.Click("重试"); err != nil {
		t.Fatal(err)
	}
	host.waitOpened(t, 1)
	showOutput(t, tt, terminalTab(a), host.conn(t, 0), "second try\r\n", "second try")
}

// A hosted terminal whose connection drops says the connection was lost, not that the shell
// exited.
func TestRemotePanelTerminalShowsDroppedConnection(t *testing.T) {
	a, tt, host, _ := remoteTerminalApp(t)
	openRemoteTerminal(t, tt)
	host.waitOpened(t, 0)
	conn := host.conn(t, 0)
	showOutput(t, tt, terminalTab(a), conn, "before drop\r\n", "before drop")
	conn.drop()
	waitForUI(t, tt, 5*time.Second, "the disconnected bar", func() bool { return tt.HasText("终端连接已断开") })
	if screen := screen(terminalTab(a)); strings.Contains(screen, "[Disconnected]") {
		t.Fatalf("the terminal drew its own disconnection line over the bar: %q", screen)
	}
}

func TestRemotePanelTerminalShowsOutputOverrun(t *testing.T) {
	_, tt, host, _ := remoteTerminalApp(t)
	openRemoteTerminal(t, tt)
	host.waitOpened(t, 0)
	conn := host.conn(t, 0)
	conn.overrun()
	waitForUI(t, tt, 5*time.Second, "the output overrun bar", func() bool {
		return tt.HasText("终端输出过多，连接已关闭")
	})
	if tt.HasText("终端连接已断开") {
		t.Fatal("output overrun was shown as a dropped connection")
	}
}

// A tab closed while its terminal's open is still with the Engine cancels the open: the
// Engine is not left with a shell nobody shows, and the tab goes without a terminal.
func TestRemotePanelTerminalCancelsOpenInFlightWhenTheTabCloses(t *testing.T) {
	a, tt, host, _ := remoteTerminalApp(t)
	release := make(chan struct{})
	defer close(release)
	host.holdOpens(release)
	openRemoteTerminal(t, tt)
	host.waitOpened(t, 0)
	tab := terminalTab(a)
	a.panelSessionFor("sess|nas-linux|sess-remote-edge").closeTab(tab.id)
	settleFrames(tt)
	waitForUI(t, tt, 5*time.Second, "the open to be canceled with its tab", func() bool {
		host.mu.Lock()
		defer host.mu.Unlock()
		return host.ctx != nil && host.ctx.Err() != nil
	})
	host.mu.Lock()
	handed := len(host.conns)
	host.mu.Unlock()
	if handed != 0 {
		t.Fatalf("%d terminals were handed to a tab that closed while its open was in flight", handed)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
}

// Closing the tab closes the terminal on the Engine.
func TestRemotePanelTerminalCloseForwardsClose(t *testing.T) {
	a, tt, host, _ := remoteTerminalApp(t)
	openRemoteTerminal(t, tt)
	host.waitOpened(t, 0)
	conn := host.conn(t, 0)
	tab := terminalTab(a)
	showOutput(t, tt, tab, conn, "to be closed\r\n", "to be closed")
	a.panelSessionFor("sess|nas-linux|sess-remote-edge").closeTab(tab.id)
	settleFrames(tt)
	deadline := time.Now().Add(5 * time.Second)
	for !conn.isClosed() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !conn.isClosed() {
		t.Fatal("closing the tab did not close the terminal on the Engine")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
}

// A conversation on this machine keeps its terminal on this desktop: the shell is started
// here, in the conversation's directory, and the Engine is not asked.
func TestLocalPanelTerminalKeepsLocalShell(t *testing.T) {
	host := newFakeTerminalHost()
	c := &hostedPanelClient{panelTester: newPanelTester(client.NewMockClient(client.MockOptions{})), host: host}
	a := NewApp(c, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1400, 840)
	t.Cleanup(func() { tt.Close() })
	settleFrames(tt)
	key := client.SessionKey{HostID: "local-mac", SessionID: "sess-shoal-ui"}
	a.selectSession(key, false)
	settleFrames(tt)
	if err := tt.Click("右侧边栏"); err != nil {
		t.Fatal(err)
	}
	settlePanelAnim(tt)
	if err := tt.Click("终端"); err != nil {
		t.Fatalf("click 终端 on the local host: %v; texts=%q", err, tt.Texts())
	}
	settlePanelAnim(tt)
	st := a.panelSessionFor("sess|local-mac|sess-shoal-ui")
	tab := st.findSingleton(tabTerminal)
	if tab == nil || tab.term == nil {
		t.Fatal("no terminal tab on the local host")
	}
	if tab.hosted != nil || tab.term.conn != nil {
		t.Fatal("a local conversation was given a hosted terminal")
	}
	if len(host.opens) != 0 {
		t.Fatalf("the Engine was asked to host a local terminal: %+v", host.opens)
	}
	if tab.term.dir != myui.Untrack(a.currentPanelTarget).dir {
		t.Fatalf("local terminal dir = %q, want the conversation's %q", tab.term.dir, myui.Untrack(a.currentPanelTarget).dir)
	}
}

// A desktop on a remote Engine opens a real terminal there from the panel: the shell is the
// Engine's, the desktop shows what it writes and forwards what the user types, and the
// shell's exit is reported with its code.
func TestDesktopOpensEngineHostedTerminalEndToEnd(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	eng, err := engine.Open(engine.Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{&uiFakeAdapter{provider: protocol.ProviderCodex}}})
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	tok, _ := transport.GenerateToken()
	tokens := transport.NewTokenStore()
	tokens.AddLocalOnlyToken("desktop", tok)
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
	ec := client.NewEngineClient(client.EngineClientOptions{DeltaCoalesce: -1})
	t.Cleanup(func() { _ = ec.Close() })
	ec.AddHost(client.HostConfig{ID: "nas", Name: "nas", Kind: client.HostRemote, URL: wsURL, Token: tok})
	if err := ec.ConnectHost(ctx, "nas"); err != nil {
		t.Fatalf("ConnectHost: %v", err)
	}
	dir := t.TempDir()
	ws, err := ec.AddWorkspace(ctx, "nas", "edge", dir)
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := ec.CreateSession(ctx, "nas", ws.ID, client.ProviderCodex, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	app := NewApp(ec, Options{Lang: LangZH})
	tt := newUITester(t, app.View, 1400, 840)
	t.Cleanup(func() { tt.Close() })
	settleFrames(tt)
	waitForUI(t, tt, 5*time.Second, "the session to reach the desktop", func() bool {
		return slices.ContainsFunc(app.sessionsByH.Peek()["nas"], func(s client.Session) bool { return s.ID == sess.ID })
	})
	app.selectSession(sess.Key(), false)
	settleFrames(tt)
	if err := tt.Click("右侧边栏"); err != nil {
		t.Fatal(err)
	}
	settlePanelAnim(tt)
	if !tt.HasText("终端") {
		t.Fatalf("a remote conversation offers no terminal; texts=%q", tt.Texts())
	}
	if err := tt.Click("终端"); err != nil {
		t.Fatal(err)
	}
	settlePanelAnim(tt)
	tab := app.panelSessionFor("sess|nas|" + sess.ID).findSingleton(tabTerminal)
	if tab == nil || tab.term == nil || tab.hosted == nil {
		t.Fatal("no hosted terminal tab")
	}
	// The shell is the Engine's, in the project's directory.
	waitForUI(t, tt, 15*time.Second, "the Engine's shell to show", func() bool {
		s := screen(tab)
		if runtime.GOOS == "windows" {
			return strings.Contains(s, ">")
		}
		return strings.Contains(s, "$") || strings.Contains(s, "#")
	})
	if err := tt.Focus("Terminal"); err != nil {
		t.Fatal(err)
	}
	wantDir := dir
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		wantDir = resolved
	}
	if runtime.GOOS == "windows" {
		tt.Type("pwd; Write-Output ('ENGINE' + 'OK')")
	} else {
		tt.Type("pwd; echo ENGINE''OK")
	}
	tt.Key(0, myui.KeyEnter)
	waitForUI(t, tt, 15*time.Second, "the command's output", func() bool {
		out := strings.ReplaceAll(screen(tab), "\n", "")
		return strings.Contains(out, "ENGINEOK") && strings.Contains(out, wantDir)
	})
	tt.Type("exit 4")
	tt.Key(0, myui.KeyEnter)
	waitForUI(t, tt, 15*time.Second, "the exit bar", func() bool { return tt.HasText("终端已退出 (状态码 4)") })
	if tab.term.dropped.Peek() {
		t.Fatal("a shell's exit was shown as a dropped connection")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
}

func TestRemotePanelTerminalShowsLoadingAndCancelsOpen(t *testing.T) {
	a, tt, host, _ := remoteTerminalApp(t)
	release := make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	host.holdOpens(release)

	openRemoteTerminal(t, tt)
	host.waitOpened(t, 0)
	tab := terminalTab(a)
	if tab == nil || tab.term == nil {
		t.Fatal("no hosted terminal tab")
	}
	if !tab.term.opening.Peek() {
		t.Fatal("expected opening=true while remote terminal open is in flight")
	}
	if !tt.HasText("正在连接 homelab-nas 终端…") {
		t.Fatalf("expected host-aware connecting message; texts=%q", tt.Texts())
	}
	if !tt.HasExactText("取消") {
		t.Fatalf("expected 取消 button while connecting; texts=%q", tt.Texts())
	}

	// Canceling aborts the in-flight OpenTerminal context and transitions to retryable state.
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	settleFrames(tt)
	waitForUI(t, tt, 5*time.Second, "open context canceled", func() bool {
		host.mu.Lock()
		defer host.mu.Unlock()
		return host.ctx != nil && errors.Is(host.ctx.Err(), context.Canceled)
	})
	if tab.term.opening.Peek() {
		t.Fatal("expected opening=false after canceling")
	}
	if tt.HasText("正在连接 homelab-nas 终端…") || tt.HasExactText("取消") {
		t.Fatalf("loading UI remained after cancel; texts=%q", tt.Texts())
	}
	if !tt.HasText("已取消连接远程终端") || !tt.HasExactText("重试") {
		t.Fatalf("expected canceled copy and 重试 button; texts=%q", tt.Texts())
	}

	// Clicking 重试 starts a fresh OpenTerminal and transitions to the live terminal.
	host.holdOpens(nil)
	if err := tt.Click("重试"); err != nil {
		t.Fatalf("click 重试: %v", err)
	}
	host.waitOpened(t, 1)
	showOutput(t, tt, tab, host.conn(t, 0), "after retry\r\n", "after retry")
	if tab.term.opening.Peek() {
		t.Fatal("expected opening=false once terminal is connected")
	}
	if tt.HasText("已取消连接远程终端") || tt.HasText("正在连接") {
		t.Fatalf("stale loading/canceled copy remained after connect; texts=%q", tt.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
}

func TestRemotePanelTerminalCancelClearsPendingCommandAndReopensOnRun(t *testing.T) {
	a, tt, host := remoteCommandApp(t)
	release := make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	host.holdOpens(release)

	if err := tt.Click("运行"); err != nil {
		t.Fatalf("click 运行: %v", err)
	}
	host.waitOpened(t, 0)
	settleFrames(tt)
	tab := terminalTab(a)
	if tab == nil || tab.term == nil || !tab.term.opening.Peek() {
		t.Fatal("expected hosted terminal in opening state after command card 运行")
	}
	if !tt.HasText("正在连接 homelab-nas 终端…") || !tt.HasExactText("取消") {
		t.Fatalf("expected loading copy and 取消 button; texts=%q", tt.Texts())
	}

	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText("已取消连接远程终端") {
		t.Fatalf("expected canceled message; texts=%q", tt.Texts())
	}
	if len(tab.term.pending) != 0 {
		t.Fatalf("expected pending commands cleared on cancel, got %q", tab.term.pending)
	}

	// Triggering 运行 again from the canceled state restarts and runs the command once.
	host.holdOpens(nil)
	if err := tt.Click("运行"); err != nil {
		t.Fatalf("click 运行 after cancel: %v", err)
	}
	host.waitOpened(t, 1)
	waitHostedView(t, tt, tab)
	if got := host.conn(t, 0).input(t, 5*time.Second, "\n"); got != remoteCommand+"\n" {
		t.Fatalf("forwarded input = %q, want %q", got, remoteCommand+"\n")
	}
	if tab.term.opening.Peek() {
		t.Fatal("expected opening=false once terminal is connected")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
}

func TestLocalPanelTerminalDoesNotShowRemoteLoading(t *testing.T) {
	host := newFakeTerminalHost()
	c := &hostedPanelClient{panelTester: newPanelTester(client.NewMockClient(client.MockOptions{})), host: host}
	a := NewApp(c, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1400, 840)
	t.Cleanup(func() { tt.Close() })
	settleFrames(tt)
	a.selectSession(client.SessionKey{HostID: "local-mac", SessionID: "sess-shoal-ui"}, false)
	settleFrames(tt)
	if err := tt.Click("右侧边栏"); err != nil {
		t.Fatal(err)
	}
	settlePanelAnim(tt)
	if err := tt.Click("终端"); err != nil {
		t.Fatalf("click 终端 on local host: %v", err)
	}
	settlePanelAnim(tt)
	tab := a.panelSessionFor("sess|local-mac|sess-shoal-ui").findSingleton(tabTerminal)
	if tab == nil || tab.term == nil {
		t.Fatal("no local terminal tab")
	}
	if tab.term.opening.Peek() {
		t.Fatal("local terminal must not enter remote opening state")
	}
	if tt.HasText("正在连接") {
		t.Fatalf("local terminal must not show remote connecting copy; texts=%q", tt.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
}
