//go:build !ios && !android

package ui

import (
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
)

// remoteCommandApp is a desktop over a remote host with the conversation's one command
// card expanded, its 「运行」 showing.
func remoteCommandApp(t *testing.T) (*App, *myui.Tester, *fakeTerminalHost) {
	t.Helper()
	a, tt, host, _ := remoteTerminalApp(t)
	if err := tt.Click("运行了 1 条命令"); err != nil {
		t.Fatalf("expand the command group: %v; texts=%q", err, tt.Texts())
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if err := tt.Click("Shell systemctl status shoald --no-pager"); err != nil {
		t.Fatalf("expand the command card: %v; texts=%q", err, tt.Texts())
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if !tt.HasExactText("运行") {
		t.Fatalf("a finished command on a host with terminals offers no 运行; texts=%q", tt.Texts())
	}
	// 「运行」 runs the command, so it leads the card's header's actions, before 「复制命令」
	// and above 「复制输出」, which copies the result.
	run, ok := tt.Find("运行")
	if !ok {
		t.Fatalf("no 运行 to place; texts=%q", tt.Texts())
	}
	copyCommand, _ := tt.Find("复制命令")
	copyOutput, _ := tt.Find("复制输出")
	if !(run.Y == copyCommand.Y && run.X < copyCommand.X) || !(run.Y < copyOutput.Y) {
		t.Fatalf("运行 at %v should come before 复制命令 at %v in the header and above 复制输出 at %v", run, copyCommand, copyOutput)
	}
	return a, tt, host
}

const remoteCommand = "systemctl status shoald --no-pager"

// waitHostedView runs frames until tab's hosted terminal is shown: the Engine's open lands
// on the UI thread, and a command the card sent for it goes to the shell then.
func waitHostedView(t *testing.T, tt *myui.Tester, tab *panelTab) {
	t.Helper()
	waitForUI(t, tt, 5*time.Second, "the terminal view", func() bool { return tab != nil && tab.term != nil && tab.term.term != nil })
}

// terminalTabs is the panel's terminal tabs.
func terminalTabs(st *panelSessionState) []*panelTab {
	var tabs []*panelTab
	for _, tab := range st.tabs.Peek() {
		if tab.kind == tabTerminal {
			tabs = append(tabs, tab)
		}
	}
	return tabs
}

// 「运行」 opens the conversation's terminal on the Engine and runs the command there, as
// Enter does; the terminal shows with the focus, the Agent is not told, and the
// conversation keeps no record. Once the shell ended, 「运行」 reopens it and runs again.
func TestCommandCardRunRunsInTheEngineHostedTerminal(t *testing.T) {
	a, tt, host := remoteCommandApp(t)
	st := a.panelSessionFor("sess|nas-linux|sess-remote-edge")
	rows := len(a.rows.Peek())
	if err := tt.Click("运行"); err != nil {
		t.Fatalf("click 运行: %v", err)
	}
	host.waitOpened(t, 0)
	if got := host.open(0); got.cwd != "/srv/repos/edge-gateway" {
		t.Fatalf("the terminal opened in %q, want the conversation's directory", got.cwd)
	}
	tab := terminalTab(a)
	waitHostedView(t, tt, tab)
	if got := host.conn(t, 0).input(t, 5*time.Second, "\n"); got != remoteCommand+"\n" {
		t.Fatalf("forwarded input = %q, want the command and a newline only", got)
	}
	if st.activeTabID.Peek() != tab.id || !a.inspectorOpen.Peek() {
		t.Fatalf("the terminal tab is not showing: active=%q inspector=%v", st.activeTabID.Peek(), a.inspectorOpen.Peek())
	}
	waitForUI(t, tt, 5*time.Second, "the terminal to have the focus", func() bool { return tt.Focused("Terminal") })
	settleFrames(tt)
	if n := len(a.rows.Peek()); n != rows {
		t.Fatalf("running a command added %d rows to the conversation", n-rows)
	}
	if strings.Contains(strings.Join(tt.Texts(), "|"), "在终端") {
		t.Fatalf("running a command left a note in the conversation; texts=%q", tt.Texts())
	}

	// The shell ended: 「运行」 reopens the terminal and runs the command there again.
	host.conn(t, 0).exit(0)
	waitForUI(t, tt, 5*time.Second, "the exit bar", func() bool { return tt.HasText("终端已退出 (状态码 0)") })
	if err := tt.Click("运行"); err != nil {
		t.Fatalf("click 运行 again: %v", err)
	}
	host.waitOpened(t, 1)
	waitHostedView(t, tt, terminalTab(a))
	if got := host.conn(t, 1).input(t, 5*time.Second, "\n"); got != remoteCommand+"\n" {
		t.Fatalf("forwarded input after the second 运行 = %q", got)
	}
	if tabs := terminalTabs(st); len(tabs) != 1 || tabs[0] != tab {
		t.Fatalf("%d terminal tabs after running twice; want the one tab", len(tabs))
	}
	if tt.HasText("终端已退出 (状态码 0)") {
		t.Fatal("the exit bar stayed after the terminal was reopened")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
}

// A shell that ended a moment ago is reopened by 「运行」 before the exit bar says so: the
// terminal closes its input as it ends and OnExit lands a frame later, so the card goes by
// the terminal itself, and the command is forwarded once, to the new shell, with the focus.
func TestCommandCardRunReopensAShellThatEndedBeforeTheExitBarShows(t *testing.T) {
	a, tt, host := remoteCommandApp(t)
	st := a.panelSessionFor("sess|nas-linux|sess-remote-edge")
	if err := tt.Click("运行"); err != nil {
		t.Fatalf("click 运行: %v", err)
	}
	host.waitOpened(t, 0)
	tab := terminalTab(a)
	waitHostedView(t, tt, tab)
	host.conn(t, 0).input(t, 5*time.Second, "\n")
	host.conn(t, 0).exit(0)
	// The shell ends off the UI thread; its OnExit waits for a frame, which is not run yet.
	select {
	case <-tab.term.term.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the hosted shell did not end")
	}
	if tab.term.exited.Peek() || !tab.term.ended() {
		t.Fatalf("exited=%v ended=%v before the click; want the end known to the terminal only", tab.term.exited.Peek(), tab.term.ended())
	}
	if err := tt.Click("运行"); err != nil {
		t.Fatalf("click 运行 on the just-ended terminal: %v", err)
	}
	host.waitOpened(t, 1)
	waitHostedView(t, tt, tab)
	if got := host.conn(t, 1).input(t, 5*time.Second, "\n"); got != remoteCommand+"\n" {
		t.Fatalf("forwarded input = %q, want the command once in the reopened shell", got)
	}
	waitForUI(t, tt, 5*time.Second, "the reopened terminal to have the focus", func() bool { return tt.Focused("Terminal") })
	if tt.HasText("终端已退出 (状态码 0)") {
		t.Fatal("the exit bar stayed over the reopened terminal")
	}
	if tabs := terminalTabs(st); len(tabs) != 1 || tabs[0] != tab {
		t.Fatalf("%d terminal tabs after reopening; want the one tab", len(tabs))
	}
}

// A command sent while the Engine is still opening the terminal reaches the shell once it
// is there, and the terminal takes the focus then.
func TestCommandCardRunWaitsForTheHostedTerminalToOpen(t *testing.T) {
	a, tt, host := remoteCommandApp(t)
	release := make(chan struct{})
	host.holdOpens(release)
	if err := tt.Click("运行"); err != nil {
		t.Fatalf("click 运行: %v", err)
	}
	host.waitOpened(t, 0)
	close(release)
	// The view takes the open on a frame; its reader is what the pipe waits for.
	waitHostedView(t, tt, terminalTab(a))
	if got := host.conn(t, 0).input(t, 5*time.Second, "\n"); got != remoteCommand+"\n" {
		t.Fatalf("forwarded input = %q, want the command once the shell is there", got)
	}
	waitForUI(t, tt, 5*time.Second, "the terminal to have the focus", func() bool { return tt.Focused("Terminal") })
}

// An open the Engine refuses ends the command's submission: the terminal's own 「重试」 opens
// a shell that nothing runs in, and the card's 「运行」 sends the command again when asked.
func TestCommandCardRunDropsTheCommandWhenTheOpenFails(t *testing.T) {
	a, tt, host := remoteCommandApp(t)
	host.refuse(&protocol.RPCError{Code: protocol.ErrCodeUnauthorized, Message: "this device is not allowed to open terminals"})
	if err := tt.Click("运行"); err != nil {
		t.Fatalf("click 运行: %v", err)
	}
	host.waitOpened(t, 0)
	waitForUI(t, tt, 5*time.Second, "the refusal", func() bool { return tt.HasText(copyZH.ErrPermission) })
	if tab := terminalTab(a); tab == nil || tab.term.pending != nil {
		t.Fatalf("the refused open kept the command: %v", tab)
	}
	host.refuse(nil)
	if err := tt.Click("重试"); err != nil {
		t.Fatalf("click 重试: %v", err)
	}
	host.waitOpened(t, 1)
	forwarded := recordInput(host.conn(t, 0)) // the refused open was handed no terminal
	waitHostedView(t, tt, terminalTab(a))
	settleFrames(tt)
	time.Sleep(300 * time.Millisecond)
	if got := forwarded.text(); got != "" {
		t.Fatalf("the retried terminal ran %q, which the failed open had left behind", got)
	}
	if err := tt.Click("运行"); err != nil {
		t.Fatalf("click 运行 again: %v", err)
	}
	waitForUI(t, tt, 5*time.Second, "the command after 运行", func() bool { return forwarded.text() != "" })
	if got := forwarded.text(); got != remoteCommand+"\n" {
		t.Fatalf("forwarded input after 运行 = %q", got)
	}
}

// recordedInput drains what the view forwarded from the start, for the test to read when it
// chooses; input, which waits for a string, cannot say that nothing came.
type recordedInput struct {
	mu sync.Mutex
	b  strings.Builder
}

func recordInput(conn *fakeTerminalConn) *recordedInput {
	r := &recordedInput{}
	go func() {
		buf := make([]byte, 256)
		for {
			n, err := conn.in.Read(buf)
			r.mu.Lock()
			r.b.Write(buf[:n])
			r.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	return r
}

func (r *recordedInput) text() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.b.String()
}

// Every accepted 「运行」 runs once, in order: two while the Engine is still opening the
// terminal both run when the shell is there.
func TestCommandCardRunKeepsEachClickInOrder(t *testing.T) {
	a, tt, host := remoteCommandApp(t)
	release := make(chan struct{})
	host.holdOpens(release)
	for i := 0; i < 2; i++ {
		if err := tt.Click("运行"); err != nil {
			t.Fatalf("click 运行 #%d: %v", i+1, err)
		}
	}
	host.waitOpened(t, 0)
	close(release)
	waitHostedView(t, tt, terminalTab(a))
	if got := host.conn(t, 0).input(t, 5*time.Second, remoteCommand+"\n"+remoteCommand+"\n"); got != remoteCommand+"\n"+remoteCommand+"\n" {
		t.Fatalf("forwarded input = %q, want the command twice in order", got)
	}
}

// Enter is the terminal host's: a shell on a Windows Engine gets CR, which its PowerShell
// submits on, where LF would only break the line.
func TestCommandCardRunSendsCRToAWindowsEngine(t *testing.T) {
	a, tt, host := remoteCommandApp(t)
	hosts := a.hosts.Peek()
	for i := range hosts {
		if hosts[i].ID == "nas-linux" {
			hosts[i].OS = "windows/amd64"
		}
	}
	a.hosts.Set(hosts)
	if err := tt.Click("运行"); err != nil {
		t.Fatalf("click 运行: %v", err)
	}
	host.waitOpened(t, 0)
	waitHostedView(t, tt, terminalTab(a))
	if got := host.conn(t, 0).input(t, 5*time.Second, "\r"); got != remoteCommand+"\r" {
		t.Fatalf("forwarded input = %q, want the command and CR only", got)
	}
}

// 「运行」 shows for a finished command only: a command still running offers none, and
// gets it back once it ends.
func TestCommandCardRunShowsOnceTheCommandEnds(t *testing.T) {
	a, tt, _ := remoteCommandApp(t)
	row := a.rowByID["it-402"]
	if row == nil {
		t.Fatal("the command card's row is not in the transcript")
	}
	done := row.tool.Peek()
	row.updateTool(&client.ToolCall{Name: done.Name, Summary: done.Summary, Command: done.Command, Output: done.Output, Status: client.ToolRunning})
	settleFrames(tt)
	if tt.HasExactText("运行") {
		t.Fatalf("a running command offers 运行; texts=%q", tt.Texts())
	}
	row.updateTool(&done)
	settleFrames(tt)
	if !tt.HasExactText("运行") {
		t.Fatalf("the finished command got no 运行 back; texts=%q", tt.Texts())
	}
}

// A command card of a conversation on this desktop runs in its terminal there, the one
// opened for the conversation, in English too.
func TestCommandCardRunUsesTheLocalTerminalTab(t *testing.T) {
	for _, tc := range []struct {
		lang Lang
		run  string
	}{{LangZH, "运行"}, {LangEN, "Run"}} {
		c := newPanelTester(client.NewMockClient(client.MockOptions{}))
		a := NewApp(c, Options{Lang: tc.lang})
		tt := newUITester(t, a.View, 1400, 840)
		settleFrames(tt)
		key := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
		a.selectSession(key, false)
		settleFrames(tt)
		if err := tt.Click([2]string{"右侧边栏", "Right sidebar"}[tc.lang]); err != nil {
			t.Fatal(err)
		}
		settlePanelAnim(tt)
		if err := tt.Click([2]string{"终端", "Terminal"}[tc.lang]); err != nil {
			t.Fatalf("click the terminal: %v", err)
		}
		settlePanelAnim(tt)
		st := a.panelSessionFor("sess|local-mac|sess-codex-stream")
		first := st.terminalTab()
		if first == nil || first.hosted != nil {
			t.Fatalf("no local terminal tab: %v", first)
		}
		if err := tt.Click([2]string{"运行了 3 条命令 · 1 个失败", "Ran 3 commands · 1 failed"}[tc.lang]); err != nil {
			t.Fatalf("expand the command group: %v; texts=%q", err, tt.Texts())
		}
		tt.Advance(300 * time.Millisecond)
		settleFrames(tt)
		if err := tt.Click("Bash gofmt -l internal/ui"); err != nil {
			t.Fatalf("expand the command card: %v; texts=%q", err, tt.Texts())
		}
		tt.Advance(300 * time.Millisecond)
		settleFrames(tt)
		if !tt.HasExactText(tc.run) {
			t.Fatalf("no %q on the finished local command; texts=%q", tc.run, tt.Texts())
		}
		rows := len(a.rows.Peek())
		if err := tt.Click(tc.run); err != nil {
			t.Fatalf("click %s: %v", tc.run, err)
		}
		settleFrames(tt)
		if tabs := terminalTabs(st); len(tabs) != 1 || tabs[0] != first {
			t.Fatalf("the command opened %d terminal tabs; want the one the conversation already had", len(tabs))
		}
		if st.activeTabID.Peek() != first.id || len(a.rows.Peek()) != rows {
			t.Fatalf("after 运行: active=%q rows %d→%d; want the terminal showing and the conversation unchanged", st.activeTabID.Peek(), rows, len(a.rows.Peek()))
		}
		tt.Close()
	}
}

// submit has the local shell run a command as the terminal does, with Enter for this OS.
func TestPanelTerminalSubmitRunsInALocalShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses /bin/sh; TestPanelTerminalSubmitRunsInPowerShell covers Windows")
	}
	t.Setenv("SHELL", "/bin/sh")
	pt := submitShell(t, "echo SHOAL''_RUN")
	waitForUI(t, pt.tester, 10*time.Second, "the command to run", func() bool { return strings.Contains(pt.screen(), "SHOAL_RUN") })
	if u := pt.tester.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
}

// On Windows the local shell is PowerShell over ConPTY, which submits a line on CR only;
// the command card's command runs there as on Unix. Runs on Windows CI.
func TestPanelTerminalSubmitRunsInPowerShell(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell is the Windows shell")
	}
	pt := submitShell(t, "Write-Output ('SHOAL' + '_WIN')")
	waitForUI(t, pt.tester, 15*time.Second, "the command to run", func() bool { return strings.Contains(pt.screen(), "SHOAL_WIN") })
	if u := pt.tester.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
}

// submitShell is a local terminal of a temporary directory, started and shown, that took cmd.
type submittedShell struct {
	tester *myui.Tester
	screen func() string
}

func submitShell(t *testing.T, cmd string) submittedShell {
	t.Helper()
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	p := &workspacePanel{App: a, panelTarget: panelTarget{local: true}, state: newPanelSessionState(false)}
	tab := &panelTab{id: "term-1", kind: tabTerminal, title: myui.NewSignal("Terminal 1")}
	pt := newPanelTerminal(t.TempDir())
	tab.term = pt
	tt := newUITester(t, func() {
		if a.ctx == nil {
			a.ctx = myui.Current()
		}
		pt.view(p, tab)
	}, 800, 600)
	t.Cleanup(func() {
		tt.Close()
		if term := pt.term; term != nil {
			_ = term.Close()
			select {
			case <-term.Done():
			case <-time.After(10 * time.Second):
			}
		}
	})
	pt.start(a, tab)
	pt.gen.Update(func(v int) int { return v + 1 })
	if pt.lineEnd != lineEnd(runtime.GOOS) {
		t.Fatalf("local shell Enter = %q, want %q", pt.lineEnd, lineEnd(runtime.GOOS))
	}
	pt.submit(cmd)
	return submittedShell{tester: tt, screen: func() string {
		if pt.term == nil {
			return ""
		}
		return pt.term.Text()
	}}
}

func TestLineEndFollowsTheShellHost(t *testing.T) {
	for goos, want := range map[string]string{"windows": "\r", "darwin": "\n", "linux": "\n"} {
		if got := lineEnd(goos); got != want {
			t.Fatalf("lineEnd(%q) = %q, want %q", goos, got, want)
		}
	}
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	if got := a.hostGOOS("local-mac"); got != "darwin" {
		t.Fatalf("hostGOOS(local-mac) = %q, want darwin", got)
	}
	if got := a.hostGOOS("no-such-host"); got != "" {
		t.Fatalf("hostGOOS of a missing host = %q, want empty", got)
	}
}
