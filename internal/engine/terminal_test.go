package engine

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/storage"
)

// recordSink keeps every notification a terminal sent its way, in order.
type recordSink struct {
	mu     sync.Mutex
	events []protocol.TerminalNotification
}

func newRecordSink() *recordSink { return &recordSink{} }

func (s *recordSink) add(n protocol.TerminalNotification) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, n)
}

func (s *recordSink) TerminalOutput(out protocol.TerminalOutput) { s.add(out) }
func (s *recordSink) TerminalExited(ev protocol.TerminalExited)  { s.add(ev) }

func (s *recordSink) snapshot() []protocol.TerminalNotification {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]protocol.TerminalNotification(nil), s.events...)
}

// output is everything the terminal wrote so far.
func (s *recordSink) output() string {
	var b bytes.Buffer
	for _, n := range s.snapshot() {
		if out, ok := n.(protocol.TerminalOutput); ok {
			b.Write(out.Data)
		}
	}
	return b.String()
}

func (s *recordSink) exited() (protocol.TerminalExited, bool) {
	var last protocol.TerminalExited
	found := false
	for _, n := range s.snapshot() {
		if ev, ok := n.(protocol.TerminalExited); ok {
			last, found = ev, true
		}
	}
	return last, found
}

func (s *recordSink) hasExited() bool {
	_, ok := s.exited()
	return ok
}

// waitFor polls cond until it holds or the deadline passes.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// shellScript is a command line for the shell a hosted terminal runs on this OS: the POSIX
// shell's, or PowerShell's. The Engine hosts PowerShell on Windows whatever SHELL says.
func shellScript(posix, pwsh string) string {
	if runtime.GOOS == "windows" {
		return pwsh
	}
	return posix
}

// lineEnd is Enter for the hosted shell on this OS: Windows ConPTY + PowerShell (PSReadLine)
// submits command lines on CR (\r), whereas LF (\n) is treated as a literal newline.
func lineEnd() string {
	return shellScript("\n", "\r")
}

// printLine is a command that writes text on a line of its own.
func printLine(text string) string {
	return shellScript("printf '"+text+"\\n'", "Write-Output '"+text+"'")
}

// printPWD is a command that writes the directory the shell is in on a fresh line starting
// with PWD:. The leading newline separates the output from any shell prompt (such as dash's
// "$ ") printed right before the command runs.
func printPWD() string {
	return shellScript(`printf '\nPWD:%s\n' "$(pwd)"`, `Write-Output ""; Write-Output "PWD:$((Get-Location).Path)"`)
}

// runInTerminal writes a command line to the terminal and waits until the shell exited.
func runInTerminal(t *testing.T, eng *Engine, owner string, id string, sink *recordSink, line string) {
	t.Helper()
	if err := eng.WriteTerminal(id, owner, []byte(line+lineEnd())); err != nil {
		t.Fatalf("WriteTerminal: %v", err)
	}
	waitFor(t, "exit", sink.hasExited)
}

func openTerminal(t *testing.T, eng *Engine, owner, dir string, sink TerminalSink, done <-chan struct{}) protocol.TerminalOpenResult {
	t.Helper()
	res, err := eng.OpenTerminal(TerminalOpenRequest{Owner: owner, CWD: dir, Cols: 100, Rows: 30, Sink: sink, Done: done})
	if err != nil {
		t.Fatalf("OpenTerminal: %v", err)
	}
	return res
}

func openEngine(t *testing.T) *Engine {
	t.Helper()
	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{&fakeAdapter{provider: protocol.ProviderCodex}}})
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	return eng
}

var ansiEscapeRE = regexp.MustCompile(`\x1b(?:\][^\x07\x1b]*(?:\x07|\x1b\\)|\[[0-?]*[ -/]*[@-~])`)

// printedPWD is the directory the shell reported on the line starting with PWD:, which the
// echoed command line, where the marker appears after the prompt, does not match.
func printedPWD(out string) string {
	clean := ansiEscapeRE.ReplaceAllString(out, "")
	for _, line := range strings.Split(clean, "\n") {
		if dir, ok := strings.CutPrefix(strings.TrimRight(line, "\r "), "PWD:"); ok {
			return dir
		}
	}
	return ""
}

// sameDir reports whether two paths name the same directory, following symlinks.
func sameDir(a, b string) bool {
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && ra == rb
}

func TestTerminalEchoesInputAndReportsExitAfterLastOutput(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	eng := openEngine(t)
	sink := newRecordSink()
	done := make(chan struct{})
	defer close(done)
	res := openTerminal(t, eng, "device-a", t.TempDir(), sink, done)

	runInTerminal(t, eng, "device-a", res.TerminalID, sink, printLine("HELLO-TERMINAL")+"; exit 7")

	ev, _ := sink.exited()
	if ev.ID != res.TerminalID || ev.ExitCode != 7 {
		t.Fatalf("exited = %+v, want id %s and code 7", ev, res.TerminalID)
	}
	events := sink.snapshot()
	if out := sink.output(); !strings.Contains(out, "HELLO-TERMINAL") {
		t.Fatalf("output lacks the printed line: %q", out)
	}
	// The exit is the last notification: everything the shell wrote came before it.
	if _, ok := events[len(events)-1].(protocol.TerminalExited); !ok {
		t.Fatalf("exited is not the last notification: %+v", events[len(events)-1])
	}
	for _, n := range events {
		if out, ok := n.(protocol.TerminalOutput); ok && out.ID != res.TerminalID {
			t.Fatalf("output carries id %q, want %q", out.ID, res.TerminalID)
		}
	}
	if _, err := eng.AttachTerminal(res.TerminalID, "device-a", sink, done); !errors.Is(err, ErrTerminalNotFound) {
		t.Fatalf("AttachTerminal on an exited terminal = %v, want ErrTerminalNotFound", err)
	}
}

func TestTerminalResizeAppliedAndReportedOnReattach(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	eng := openEngine(t)
	sink := newRecordSink()
	done := make(chan struct{})
	defer close(done)
	res := openTerminal(t, eng, "device-a", t.TempDir(), sink, done)

	// Sized before the shell started. PowerShell has no stty; the size it was given is
	// the one a reattach reports, which TestTerminalReattachReportsCurrentSize covers.
	if runtime.GOOS != "windows" {
		if err := eng.WriteTerminal(res.TerminalID, "device-a", []byte("stty size\n")); err != nil {
			t.Fatalf("WriteTerminal: %v", err)
		}
		waitFor(t, "initial size", func() bool { return strings.Contains(sink.output(), "30 100") })
	}

	if err := eng.ResizeTerminal(res.TerminalID, "device-a", 120, 40); err != nil {
		t.Fatalf("ResizeTerminal: %v", err)
	}
	if runtime.GOOS != "windows" {
		if err := eng.WriteTerminal(res.TerminalID, "device-a", []byte("stty size\n")); err != nil {
			t.Fatalf("WriteTerminal: %v", err)
		}
		waitFor(t, "resized size", func() bool { return strings.Contains(sink.output(), "40 120") })
	}
	for _, size := range [][2]uint16{{0, 10}, {10, 0}, {maxTerminalCols + 1, 10}, {10, maxTerminalRows + 1}} {
		if err := eng.ResizeTerminal(res.TerminalID, "device-a", size[0], size[1]); !errors.Is(err, storage.ErrInvalidInput) {
			t.Fatalf("ResizeTerminal(%d, %d) = %v, want ErrInvalidInput", size[0], size[1], err)
		}
	}
	if err := eng.ResizeTerminal("term-nope", "device-a", 80, 24); !errors.Is(err, ErrTerminalNotFound) {
		t.Fatalf("ResizeTerminal on unknown terminal = %v, want ErrTerminalNotFound", err)
	}
}

func TestTerminalReattachOwnsOneConnection(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	eng := openEngine(t)
	first := newRecordSink()
	firstDone := make(chan struct{})
	res := openTerminal(t, eng, "device-a", t.TempDir(), first, firstDone)
	second := newRecordSink()
	secondDone := make(chan struct{})
	defer close(secondDone)

	// Another connection of the owner is busy while the first is attached; another device
	// does not find the terminal at all, for input and close too.
	if _, err := eng.AttachTerminal(res.TerminalID, "device-a", second, secondDone); !errors.Is(err, ErrTerminalBusy) {
		t.Fatalf("second attach = %v, want ErrTerminalBusy", err)
	}
	if _, err := eng.AttachTerminal(res.TerminalID, "device-b", second, secondDone); !errors.Is(err, ErrTerminalNotFound) {
		t.Fatalf("other device attach = %v, want ErrTerminalNotFound", err)
	}
	if err := eng.WriteTerminal(res.TerminalID, "device-b", []byte("echo hi\n")); !errors.Is(err, ErrTerminalNotFound) {
		t.Fatalf("other device input = %v, want ErrTerminalNotFound", err)
	}
	if err := eng.CloseTerminal(res.TerminalID, "device-b"); !errors.Is(err, ErrTerminalNotFound) {
		t.Fatalf("other device close = %v, want ErrTerminalNotFound", err)
	}

	// The first connection goes away: the terminal keeps running and the owner reattaches.
	close(firstDone)
	waitFor(t, "reattach", func() bool {
		_, err := eng.AttachTerminal(res.TerminalID, "device-a", second, secondDone)
		return err == nil
	})
	runInTerminal(t, eng, "device-a", res.TerminalID, second, printLine("SECOND")+"; exit 3")
	if ev, _ := second.exited(); ev.ID != res.TerminalID || ev.ExitCode != 3 || !strings.Contains(second.output(), "SECOND") {
		t.Fatalf("second sink: exit %+v, output %q", ev, second.output())
	}
	if _, ok := first.exited(); ok {
		t.Fatal("the detached connection was still told about the exit")
	}
}

func TestTerminalReattachReportsCurrentSize(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	eng := openEngine(t)
	sink := newRecordSink()
	done := make(chan struct{})
	res := openTerminal(t, eng, "device-a", t.TempDir(), sink, done)
	if err := eng.ResizeTerminal(res.TerminalID, "device-a", 132, 43); err != nil {
		t.Fatalf("ResizeTerminal: %v", err)
	}
	close(done)
	// The detach lands asynchronously; reattach succeeds once it has.
	waitFor(t, "reattach", func() bool {
		again, err := eng.AttachTerminal(res.TerminalID, "device-a", newRecordSink(), make(chan struct{}))
		return err == nil && again.Cols == 132 && again.Rows == 43 && again.TerminalID == res.TerminalID
	})
}

// openEngineWithIdle is an Engine whose terminals are closed after idle without a connection.
func openEngineWithIdle(t *testing.T, idle time.Duration) *Engine {
	t.Helper()
	eng := openEngine(t)
	eng.terminalIdleTimeout = idle
	return eng
}

// terminalEnded reports whether the terminal's shell exited and the Engine let go of it.
// The size is the one openTerminal starts terminals with, so a terminal still there is only
// asked whether it is.
func terminalEnded(eng *Engine, owner, id string) bool {
	return errors.Is(eng.ResizeTerminal(id, owner, 100, 30), ErrTerminalNotFound)
}

func TestTerminalClosesAfterIdleWithoutConnection(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	const idle = 200 * time.Millisecond
	eng := openEngineWithIdle(t, idle)
	sink := newRecordSink()
	done := make(chan struct{})
	res := openTerminal(t, eng, "device-a", t.TempDir(), sink, done)

	started := time.Now()
	close(done)
	waitFor(t, "idle close", func() bool { return terminalEnded(eng, "device-a", res.TerminalID) })
	// The shell was hung up as for a close, not waited out and killed.
	if took := time.Since(started); took >= idle+terminalKillGrace {
		t.Fatalf("the idle close took %v, longer than the hangup allows", took)
	}
	if sink.hasExited() {
		t.Fatal("the connection that went away was told about the idle close")
	}
}

func TestTerminalReattachRestartsIdleTimeout(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	const idle = 300 * time.Millisecond
	eng := openEngineWithIdle(t, idle)
	first := newRecordSink()
	firstDone := make(chan struct{})
	res := openTerminal(t, eng, "device-a", t.TempDir(), first, firstDone)

	// The connection is back before the timeout: the terminal stays, past the time the
	// timeout would have closed it, and the timeout starts over from this detach.
	close(firstDone)
	second := newRecordSink()
	secondDone := make(chan struct{})
	waitFor(t, "reattach", func() bool {
		_, err := eng.AttachTerminal(res.TerminalID, "device-a", second, secondDone)
		return err == nil
	})
	time.Sleep(2 * idle)
	if err := eng.WriteTerminal(res.TerminalID, "device-a", []byte(printLine("BACK")+lineEnd())); err != nil {
		t.Fatalf("the reattached terminal is gone %v after the reattach: %v", 2*idle, err)
	}
	waitFor(t, "output after the reattach", func() bool { return strings.Contains(second.output(), "BACK") })

	close(secondDone)
	waitFor(t, "idle close", func() bool { return terminalEnded(eng, "device-a", res.TerminalID) })
	for name, sink := range map[string]*recordSink{"first": first, "second": second} {
		if sink.hasExited() {
			t.Fatalf("the %s connection was told about the idle close", name)
		}
	}
}

func TestTerminalStaysOpenWhileConnected(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	const idle = 200 * time.Millisecond
	eng := openEngineWithIdle(t, idle)
	sink := newRecordSink()
	done := make(chan struct{})
	defer close(done)
	res := openTerminal(t, eng, "device-a", t.TempDir(), sink, done)

	time.Sleep(3 * idle)
	runInTerminal(t, eng, "device-a", res.TerminalID, sink, printLine("STILL-OPEN")+"; exit 0")
	if ev, _ := sink.exited(); ev.ID != res.TerminalID || ev.ExitCode != 0 || !strings.Contains(sink.output(), "STILL-OPEN") {
		t.Fatalf("the connected terminal did not run the command %v in: exit %+v, output %q", 3*idle, ev, sink.output())
	}
}

func TestTerminalCloseHangsUpShell(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	eng := openEngine(t)
	sink := newRecordSink()
	done := make(chan struct{})
	defer close(done)
	res := openTerminal(t, eng, "device-a", t.TempDir(), sink, done)
	// A job that outlasts the shell's own prompt: the hangup takes the shell, and the job
	// with it, without waiting for the job.
	if err := eng.WriteTerminal(res.TerminalID, "device-a", []byte(shellScript("sleep 30\n", "Start-Sleep 30\r"))); err != nil {
		t.Fatalf("WriteTerminal: %v", err)
	}
	waitFor(t, "command echo", func() bool { return strings.Contains(sink.output(), "30") })

	started := time.Now()
	if err := eng.CloseTerminal(res.TerminalID, "device-a"); err != nil {
		t.Fatalf("CloseTerminal: %v", err)
	}
	waitFor(t, "exit after close", sink.hasExited)
	if took := time.Since(started); took >= terminalKillGrace {
		t.Fatalf("the shell was killed after %v instead of exiting on the hangup", took)
	}
	if _, err := eng.AttachTerminal(res.TerminalID, "device-a", sink, done); !errors.Is(err, ErrTerminalNotFound) {
		t.Fatalf("a closed terminal is still found: %v", err)
	}
}

func TestTerminalCWDResolution(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	eng := openEngine(t)
	root := t.TempDir()
	ws, err := eng.Store().AddWorkspace("test", root, "")
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	// A conversation without a directory of its own starts in the project root; one with a
	// directory starts there.
	sess, err := eng.Store().CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderCodex})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	own := filepath.Join(root, "worktree")
	if err := os.Mkdir(own, 0o755); err != nil {
		t.Fatal(err)
	}
	sessOwn, err := eng.Store().CreateSessionAt(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderCodex}, own, "")
	if err != nil {
		t.Fatalf("CreateSessionAt: %v", err)
	}
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()

	cases := []struct {
		name string
		req  TerminalOpenRequest
		want string // the directory pwd reports; empty means an error
		err  error
	}{
		{name: "project root", req: TerminalOpenRequest{SessionID: sess.ID}, want: root},
		{name: "conversation directory", req: TerminalOpenRequest{SessionID: sessOwn.ID}, want: own},
		{name: "cwd outside the project", req: TerminalOpenRequest{CWD: outside}, want: outside},
		{name: "cwd wins over the conversation", req: TerminalOpenRequest{SessionID: sessOwn.ID, CWD: root}, want: root},
		{name: "neither cwd nor session", req: TerminalOpenRequest{}, err: storage.ErrInvalidInput},
		{name: "missing directory", req: TerminalOpenRequest{CWD: filepath.Join(root, "missing")}, err: storage.ErrInvalidInput},
		{name: "file as directory", req: TerminalOpenRequest{CWD: file}, err: storage.ErrInvalidInput},
		{name: "relative cwd", req: TerminalOpenRequest{CWD: "."}, err: storage.ErrInvalidInput},
		{name: "relative cwd with a session", req: TerminalOpenRequest{SessionID: sess.ID, CWD: "worktree"}, err: storage.ErrInvalidInput},
		{name: "unknown session", req: TerminalOpenRequest{SessionID: "sess-nope"}, err: storage.ErrNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sink := newRecordSink()
			done := make(chan struct{})
			defer close(done)
			req := tc.req
			req.Owner, req.Sink, req.Done = "device-a", sink, done
			res, err := eng.OpenTerminal(req)
			if tc.err != nil {
				if !errors.Is(err, tc.err) {
					t.Fatalf("OpenTerminal = %v, want %v", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatalf("OpenTerminal: %v", err)
			}
			runInTerminal(t, eng, "device-a", res.TerminalID, sink, printPWD()+"; exit")
			if got := printedPWD(sink.output()); !sameDir(got, tc.want) {
				t.Fatalf("pwd = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestTerminalOutputStaysOutOfSessionJournal(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	eng := openEngine(t)
	root := t.TempDir()
	ws, err := eng.Store().AddWorkspace("test", root, "")
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := eng.Store().CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderCodex})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	before, err := eng.Store().GetSessionSnapshotWithParams(protocol.SessionGetParams{SessionID: sess.ID})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	eventsBefore, err := eng.Store().ListEventsAfter(sess.ID, 0, 1000)
	if err != nil {
		t.Fatalf("ListEventsAfter: %v", err)
	}
	subs, err := eng.Subscribe(sess.ID, 0)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer subs.Close()

	sink := newRecordSink()
	done := make(chan struct{})
	defer close(done)
	res, err := eng.OpenTerminal(TerminalOpenRequest{Owner: "device-a", SessionID: sess.ID, Sink: sink, Done: done})
	if err != nil {
		t.Fatalf("OpenTerminal: %v", err)
	}
	runInTerminal(t, eng, "device-a", res.TerminalID, sink, "echo NOT-JOURNALED; exit 0")
	if !strings.Contains(sink.output(), "NOT-JOURNALED") {
		t.Fatalf("terminal output missing: %q", sink.output())
	}

	after, err := eng.Store().GetSessionSnapshotWithParams(protocol.SessionGetParams{SessionID: sess.ID})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	eventsAfter, err := eng.Store().ListEventsAfter(sess.ID, 0, 1000)
	if err != nil {
		t.Fatalf("ListEventsAfter: %v", err)
	}
	if after.LastSeq != before.LastSeq || len(eventsAfter) != len(eventsBefore) {
		t.Fatalf("the session journal changed: last_seq %d -> %d, events %d -> %d", before.LastSeq, after.LastSeq, len(eventsBefore), len(eventsAfter))
	}
	select {
	case ev := <-subs.Events:
		t.Fatalf("the session subscription received %s for a terminal", ev.Kind)
	default:
	}
}

func TestEngineCloseEndsTerminalsAndRefusesNewOnes(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{&fakeAdapter{provider: protocol.ProviderCodex}}})
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	sink := newRecordSink()
	done := make(chan struct{})
	defer close(done)
	res, err := eng.OpenTerminal(TerminalOpenRequest{Owner: "device-a", CWD: t.TempDir(), Sink: sink, Done: done})
	if err != nil {
		t.Fatalf("OpenTerminal: %v", err)
	}
	if err := eng.WriteTerminal(res.TerminalID, "device-a", []byte(shellScript("sleep 30\n", "Start-Sleep 30\r"))); err != nil {
		t.Fatalf("WriteTerminal: %v", err)
	}

	closed := make(chan error, 1)
	go func() { closed <- eng.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("Close: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not return while a terminal was open")
	}
	waitFor(t, "exit on Close", sink.hasExited)
	if _, err := eng.OpenTerminal(TerminalOpenRequest{Owner: "device-a", CWD: t.TempDir(), Sink: sink, Done: done}); err == nil {
		t.Fatal("OpenTerminal after Close succeeded")
	}
}

// The hosted shell is the user's, as a login shell, and go-pty's Command takes it as the
// program with its options for arguments: never the program repeated, which the shell would
// run as a script, and never "-" before the name, which zsh refuses as an option.
func TestShellCommandIsTheUsersShellAsALoginShell(t *testing.T) {
	// lookPath finds what the case says is installed, by the name asked for.
	lookPath := func(installed ...string) func(string) (string, error) {
		return func(name string) (string, error) {
			for _, have := range installed {
				if strings.EqualFold(have, name) {
					return `C:\Windows\System32\` + filepath.Base(name), nil
				}
			}
			return "", errors.New("not found")
		}
	}
	cases := []struct {
		name, goos, shell, comspec string
		path                       string
		args                       []string
		installed                  []string
	}{
		{name: "macOS default", goos: "darwin", shell: "", path: "/bin/zsh", args: []string{"-l"}},
		{name: "macOS SHELL=/bin/bash", goos: "darwin", shell: "/bin/bash", path: "/bin/bash", args: []string{"-l"}},
		{name: "macOS SHELL=/bin/zsh", goos: "darwin", shell: "/bin/zsh", path: "/bin/zsh", args: []string{"-l"}},
		{name: "Linux default", goos: "linux", shell: "", path: "/bin/sh", args: []string{"-l"}},
		{name: "Linux SHELL=/bin/bash", goos: "linux", shell: "/bin/bash", path: "/bin/bash", args: []string{"-l"}},
		{name: "Linux SHELL=/bin/zsh", goos: "linux", shell: "/bin/zsh", path: "/bin/zsh", args: []string{"-l"}},
		{name: "Linux SHELL=/usr/bin/fish", goos: "linux", shell: "/usr/bin/fish", path: "/usr/bin/fish", args: []string{"-l"}},
		{name: "Windows pwsh over SHELL and COMSPEC", goos: "windows", shell: "/bin/zsh", comspec: `C:\Windows\system32\cmd.exe`, path: `C:\Windows\System32\pwsh.exe`, installed: []string{"pwsh.exe", "cmd.exe"}},
		{name: "Windows cmd by COMSPEC", goos: "windows", comspec: `C:\Windows\system32\cmd.exe`, path: `C:\Windows\System32\cmd.exe`, installed: []string{"cmd.exe"}},
		{name: "Windows cmd by name", goos: "windows", comspec: " ", path: `C:\Windows\System32\cmd.exe`, installed: []string{"cmd.exe"}},
		{name: "Windows PowerShell 5", goos: "windows", comspec: "", path: `C:\Windows\System32\powershell.exe`, installed: []string{"powershell.exe"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path, args, err := shellCommand(tc.goos, tc.shell, tc.comspec, lookPath(tc.installed...))
			if err != nil {
				t.Fatalf("shellCommand: %v", err)
			}
			if path != tc.path {
				t.Fatalf("path = %q, want %q", path, tc.path)
			}
			if len(args) == 0 && len(tc.args) == 0 {
				return
			}
			if strings.Join(args, " ") != strings.Join(tc.args, " ") {
				t.Fatalf("args = %q, want %q", args, tc.args)
			}
			for _, a := range args {
				if a == filepath.Base(path) || a == "-"+filepath.Base(path) {
					t.Fatalf("args = %q repeat the program as %q", args, a)
				}
			}
		})
	}
	if _, _, err := shellCommand("windows", "", "", func(string) (string, error) { return "", errors.New("not found") }); err == nil {
		t.Fatal("a Windows host without a shell was given one")
	}
}

// The shell the Engine actually starts is a login shell: with the user's SHELL as this
// host has it, and with bash and zsh where they are installed. Each is asked whether it is
// a login shell, in its own words, after it started without refusing its arguments.
func TestTerminalHostsTheUsersShellAsALoginShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PowerShell has no login shells; its hosting is covered by the other tests")
	}
	isLogin := map[string]string{
		"bash": "shopt -q login_shell && echo LOGIN-YES",
		"zsh":  "[[ -o login ]] && echo LOGIN-YES",
		"sh":   "shopt -q login_shell 2>/dev/null && echo LOGIN-YES",
	}
	shells := []string{os.Getenv("SHELL")}
	if shells[0] == "" {
		shells[0] = "/bin/zsh"
		if runtime.GOOS == "linux" {
			shells[0] = "/bin/sh"
		}
	}
	shells = append(shells, "/bin/bash", "/bin/zsh")
	seen := map[string]bool{}
	for _, shell := range shells {
		if seen[shell] {
			continue
		}
		seen[shell] = true
		t.Run(shell, func(t *testing.T) {
			if _, err := os.Stat(shell); err != nil {
				t.Skipf("%s is not installed", shell)
			}
			probe, known := isLogin[filepath.Base(shell)]
			if !known {
				t.Skipf("%s has no way to say whether it is a login shell", shell)
			}
			t.Setenv("SHELL", shell)
			eng := openEngine(t)
			sink := newRecordSink()
			done := make(chan struct{})
			defer close(done)
			res, err := eng.OpenTerminal(TerminalOpenRequest{Owner: "device-a", CWD: t.TempDir(), Sink: sink, Done: done})
			if err != nil {
				t.Fatalf("OpenTerminal with SHELL=%s: %v", shell, err)
			}
			runInTerminal(t, eng, "device-a", res.TerminalID, sink, probe+"; exit 0")
			out := sink.output()
			if !strings.Contains(out, "LOGIN-YES") {
				t.Fatalf("%s did not start as a login shell; output %q", shell, out)
			}
			if strings.Contains(out, "bad option") {
				t.Fatalf("%s refused its arguments; output %q", shell, out)
			}
			if ev, _ := sink.exited(); ev.ExitCode != 0 {
				t.Fatalf("%s exited with %d; output %q", shell, ev.ExitCode, out)
			}
		})
	}
}

// A shell that does not start is refused before the terminal is hosted: nothing is left in
// the Engine's registry, the connection is told nothing, and Close is not held up by a
// terminal whose goroutines never ran.
func TestTerminalOpenFailsCleanlyWhenTheShellDoesNotStart(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "no-such-shell")
	t.Setenv("SHELL", missing)
	t.Setenv("COMSPEC", missing)
	origCmd := terminalCommandFunc
	terminalCommandFunc = func() (string, []string, error) { return missing, nil, nil }
	t.Cleanup(func() { terminalCommandFunc = origCmd })
	eng := openEngine(t)
	sink := newRecordSink()
	done := make(chan struct{})
	defer close(done)
	res, err := eng.OpenTerminal(TerminalOpenRequest{Owner: "device-a", CWD: t.TempDir(), Sink: sink, Done: done})
	if err == nil || !strings.Contains(err.Error(), "failed to start") {
		t.Fatalf("OpenTerminal with a missing shell = %+v, %v; want a start failure", res, err)
	}
	eng.termMu.Lock()
	hosted := len(eng.terminals)
	eng.termMu.Unlock()
	if hosted != 0 {
		t.Fatalf("%d terminals are hosted after a failed start", hosted)
	}
	if events := sink.snapshot(); len(events) != 0 {
		t.Fatalf("the connection was told about a shell that never ran: %+v", events)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close after a failed start: %v", err)
	}
}

// Input is the shell's in the order it was sent, from a queue of its own: a shell that
// reads none of it holds up its terminal, never the Engine's other work, and past the
// queue's bound the sender is told rather than kept waiting.
func TestTerminalInputIsWrittenInOrderWithoutBlockingTheCaller(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	eng := openEngine(t)
	sink := newRecordSink()
	done := make(chan struct{})
	defer close(done)
	res := openTerminal(t, eng, "device-a", t.TempDir(), sink, done)

	// A job that marks its own start and then reads no input while the rest arrives: what
	// the job printed, not the echo of the command that prints it, is when the input may
	// start. The mark is split in the command line, so the echo of it does not count.
	if err := eng.WriteTerminal(res.TerminalID, "device-a", []byte(shellScript("sh -c 'printf \"AR%s\\n\" MED; sleep 30'\n", "Write-Output ('AR' + 'MED'); Start-Sleep 30\r"))); err != nil {
		t.Fatalf("WriteTerminal: %v", err)
	}
	waitFor(t, "the job started", func() bool { return strings.Contains(sink.output(), "ARMED") })
	// Lines short enough to sit whole in the pty's input buffer, and more of them than the
	// pty holds on any host, the buffers in front of it included: the writer is stuck in
	// the first block for good, and the queue fills behind it.
	block := bytes.Repeat([]byte("x\n"), 128*1024)
	var writes int
	for {
		started := time.Now()
		err := eng.WriteTerminal(res.TerminalID, "device-a", block)
		if errors.Is(err, ErrTerminalInput) {
			break
		}
		if err != nil {
			t.Fatalf("WriteTerminal #%d: %v", writes, err)
		}
		if took := time.Since(started); took > time.Second {
			t.Fatalf("WriteTerminal #%d took %v behind a shell that reads no input", writes, took)
		}
		writes++
		if writes > terminalInputQueue+1024 {
			t.Fatalf("the queue took %d blocks past the pty's buffer without refusing one", writes)
		}
	}
	// The pty's buffer and the queue are full: a write is refused at once, not queued,
	// not waited for.
	if err := eng.WriteTerminal(res.TerminalID, "device-a", block); !errors.Is(err, ErrTerminalInput) {
		t.Fatalf("WriteTerminal past the queue's bound = %v, want ErrTerminalInput", err)
	}
	if writes < terminalInputQueue {
		t.Fatalf("only %d blocks were queued before the refusal; the queue holds %d", writes, terminalInputQueue)
	}
	// Another terminal of the same owner is not held up by the first one's backlog.
	second := newRecordSink()
	secondDone := make(chan struct{})
	defer close(secondDone)
	res2 := openTerminal(t, eng, "device-a", t.TempDir(), second, secondDone)
	runInTerminal(t, eng, "device-a", res2.TerminalID, second, printLine("SECOND-TERMINAL")+"; exit 0")
	if !strings.Contains(second.output(), "SECOND-TERMINAL") {
		t.Fatalf("the second terminal did not run its command: %q", second.output())
	}
	if err := eng.WriteTerminal("term-nope", "device-a", []byte("x")); !errors.Is(err, ErrTerminalNotFound) {
		t.Fatalf("WriteTerminal on unknown terminal = %v", err)
	}
	if err := eng.CloseTerminal(res.TerminalID, "device-a"); err != nil {
		t.Fatalf("CloseTerminal: %v", err)
	}
	// Input to a terminal that is over is not found, as for any other.
	waitFor(t, "the closed terminal to end", sink.hasExited)
	if err := eng.WriteTerminal(res.TerminalID, "device-a", []byte("x")); !errors.Is(err, ErrTerminalNotFound) {
		t.Fatalf("WriteTerminal after the close = %v, want ErrTerminalNotFound", err)
	}
}

// Closing a terminal twice, and closing one whose shell exited meanwhile, is the same
// close: the shell is hung up once and the terminal ends once.
func TestTerminalCloseIsIdempotent(t *testing.T) {
	eng := openEngine(t)
	sink := newRecordSink()
	done := make(chan struct{})
	defer close(done)
	res := openTerminal(t, eng, "device-a", t.TempDir(), sink, done)
	if err := eng.WriteTerminal(res.TerminalID, "device-a", []byte(shellScript("sleep 30\n", "Start-Sleep 30\r"))); err != nil {
		t.Fatalf("WriteTerminal: %v", err)
	}
	waitFor(t, "command echo", func() bool { return strings.Contains(sink.output(), "30") })

	closed := make(chan error, 3)
	var ready sync.WaitGroup
	start := make(chan struct{})
	for range 3 {
		ready.Add(1)
		go func() {
			ready.Done()
			<-start
			closed <- eng.CloseTerminal(res.TerminalID, "device-a")
		}()
	}
	ready.Wait()
	close(start)
	succeeded := 0
	for range 3 {
		select {
		case err := <-closed:
			switch {
			case err == nil:
				succeeded++
			case errors.Is(err, ErrTerminalNotFound):
				// Under slow scheduling (e.g. -race), a concurrent caller may reach
				// ownedTerminal after the first CloseTerminal already hung up the shell
				// and removed the terminal from e.terminals.
			default:
				t.Fatalf("CloseTerminal: %v", err)
			}
		case <-time.After(terminalKillGrace + 5*time.Second):
			t.Fatal("a repeated CloseTerminal did not return")
		}
	}
	if succeeded == 0 {
		t.Fatal("none of the concurrent CloseTerminal calls succeeded")
	}
	waitFor(t, "exit", sink.hasExited)
	exits := 0
	for _, n := range sink.snapshot() {
		if _, ok := n.(protocol.TerminalExited); ok {
			exits++
		}
	}
	if exits != 1 {
		t.Fatalf("the connection was told %d times about one exit", exits)
	}
	// A shell that exited on its own is closed as one already gone.
	exitedSink := newRecordSink()
	res2 := openTerminal(t, eng, "device-a", t.TempDir(), exitedSink, done)
	runInTerminal(t, eng, "device-a", res2.TerminalID, exitedSink, "exit 0")
	if err := eng.CloseTerminal(res2.TerminalID, "device-a"); !errors.Is(err, ErrTerminalNotFound) {
		t.Fatalf("CloseTerminal on an exited terminal = %v, want ErrTerminalNotFound", err)
	}
}

// The idle timeout closing a terminal and a connection attaching to it are decided by one
// lock: whichever comes first wins, and the other sees a terminal it cannot take over or
// attach to. A terminal the timeout claimed is not handed to a connection that arrives
// as it fires.
func TestTerminalIdleCloseYieldsToAReattach(t *testing.T) {
	const idle = 150 * time.Millisecond
	eng := openEngineWithIdle(t, idle)
	first := newRecordSink()
	firstDone := make(chan struct{})
	res := openTerminal(t, eng, "device-a", t.TempDir(), first, firstDone)
	close(firstDone)
	// Attach as the timeout is about to fire: the attach either takes the terminal, and
	// keeps it past the timeout, or is refused, the timeout having claimed the terminal.
	time.Sleep(idle - 20*time.Millisecond)
	sink := newRecordSink()
	attached := make(chan struct{})
	_, err := eng.AttachTerminal(res.TerminalID, "device-a", sink, attached)
	if err == nil {
		// Reattached in time: the timeout starts over, and the terminal still runs.
		if err := eng.WriteTerminal(res.TerminalID, "device-a", []byte(printLine("KEPT")+lineEnd())); err != nil {
			t.Fatalf("the reattached terminal is gone: %v", err)
		}
		waitFor(t, "output after the reattach", func() bool { return strings.Contains(sink.output(), "KEPT") })
		// The terminal was still there a timeout later, the connection being attached.
		time.Sleep(2 * idle)
		if err := eng.WriteTerminal(res.TerminalID, "device-a", []byte(printLine("STILL-KEPT")+lineEnd())); err != nil {
			t.Fatalf("the reattached terminal was closed on the idle timeout it outran: %v", err)
		}
		close(attached)
	} else if !errors.Is(err, ErrTerminalNotFound) {
		t.Fatalf("AttachTerminal against the idle close = %v, want it to win or to be not found", err)
	}
	// Either way the terminal goes on to its idle close once no connection is attached.
	waitFor(t, "the idle close to finish", func() bool { return terminalEnded(eng, "device-a", res.TerminalID) })
	if _, err := eng.AttachTerminal(res.TerminalID, "device-a", newRecordSink(), make(chan struct{})); !errors.Is(err, ErrTerminalNotFound) {
		t.Fatalf("a terminal the idle timeout closed is still found: %v", err)
	}
}

// A device keeps a bounded number of shells on the Engine, and so does every device
// together; a terminal that ended frees its place.
func TestTerminalLimitPerOwner(t *testing.T) {
	eng := openEngine(t)
	sink := newRecordSink()
	done := make(chan struct{})
	defer close(done)
	var ids []string
	for i := 0; i < maxTerminalsPerOwner; i++ {
		ids = append(ids, openTerminal(t, eng, "device-a", t.TempDir(), sink, done).TerminalID)
	}
	_, err := eng.OpenTerminal(TerminalOpenRequest{Owner: "device-a", CWD: t.TempDir(), Sink: sink, Done: done})
	if !errors.Is(err, ErrTerminalLimit) {
		t.Fatalf("OpenTerminal past the owner's limit = %v, want ErrTerminalLimit", err)
	}
	// Another device is not held to the first one's count.
	openTerminal(t, eng, "device-b", t.TempDir(), sink, done)
	// Ending one of the owner's terminals makes room for the next.
	runInTerminal(t, eng, "device-a", ids[0], sink, "exit 0")
	waitFor(t, "the registry to let go of the exited terminal", func() bool { return terminalEnded(eng, "device-a", ids[0]) })
	openTerminal(t, eng, "device-a", t.TempDir(), sink, done)
}

// Capacity is checked before starting a shell. A tiny shell wrapper counts starts so the
// failed open can be distinguished from a shell that was started and then leaked.
func TestTerminalLimitDoesNotStartAnotherShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell wrapper uses POSIX syntax")
	}
	logPath := filepath.Join(t.TempDir(), "starts")
	wrapper := filepath.Join(t.TempDir(), "shell-wrapper")
	script := "#!/bin/sh\nprintf x >> \"$TERMINAL_START_LOG\"\nexec /bin/sh -l\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", wrapper)
	t.Setenv("TERMINAL_START_LOG", logPath)
	eng := openEngine(t)
	sink := newRecordSink()
	done := make(chan struct{})
	defer close(done)
	for i := 0; i < maxTerminalsPerOwner; i++ {
		openTerminal(t, eng, "device-a", t.TempDir(), sink, done)
	}
	waitFor(t, "all shell wrappers to start", func() bool {
		data, err := os.ReadFile(logPath)
		return err == nil && len(data) == maxTerminalsPerOwner
	})
	if _, err := eng.OpenTerminal(TerminalOpenRequest{Owner: "device-a", CWD: t.TempDir(), Sink: sink, Done: done}); !errors.Is(err, ErrTerminalLimit) {
		t.Fatalf("OpenTerminal past limit = %v, want ErrTerminalLimit", err)
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) != maxTerminalsPerOwner {
		t.Fatalf("failed open started a shell: %d starts, want %d", len(data), maxTerminalsPerOwner)
	}
}

// A shell that exits while a child still holds the tty must be released when the drain
// grace expires. Otherwise finishTerminal can wait forever for the reader.
func TestTerminalExitWithChildHoldingPTYDoesNotHang(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the POSIX child process keeps the tty open")
	}
	t.Setenv("SHELL", "/bin/sh")
	eng := openEngine(t)
	sink := newRecordSink()
	done := make(chan struct{})
	defer close(done)
	res := openTerminal(t, eng, "device-a", t.TempDir(), sink, done)
	if err := eng.WriteTerminal(res.TerminalID, "device-a", []byte("trap '' HUP; sleep 30 & exit 0\n")); err != nil {
		t.Fatalf("WriteTerminal: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for !sink.hasExited() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !sink.hasExited() {
		t.Fatal("terminal exit hung while a child held the pty")
	}
}

// Resize must stop before finishTerminal closes the pty, so a concurrent resize observes
// ErrTerminalNotFound instead of a platform-specific closed-handle error.
func TestTerminalResizeRacingWithExit(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	eng := openEngine(t)
	sink := newRecordSink()
	done := make(chan struct{})
	defer close(done)
	res := openTerminal(t, eng, "device-a", t.TempDir(), sink, done)
	resizeErr := make(chan error, 1)
	go func() {
		for !sink.hasExited() {
			if err := eng.ResizeTerminal(res.TerminalID, "device-a", 100, 30); err != nil && !errors.Is(err, ErrTerminalNotFound) {
				resizeErr <- err
				return
			}
		}
		resizeErr <- nil
	}()
	if err := eng.WriteTerminal(res.TerminalID, "device-a", []byte("exit 0"+lineEnd())); err != nil {
		t.Fatalf("WriteTerminal: %v", err)
	}
	waitFor(t, "terminal exit", sink.hasExited)
	if err := <-resizeErr; err != nil {
		t.Fatalf("resize raced with terminal exit: %v", err)
	}
}

// Revoking a device's credential ends the shells it had open on this host, each reported
// to its connection as a close is, and leaves other devices' terminals alone.
func TestCloseOwnerTerminalsEndsOnlyThatOwners(t *testing.T) {
	eng := openEngine(t)
	aSink, bSink := newRecordSink(), newRecordSink()
	done := make(chan struct{})
	defer close(done)
	a := openTerminal(t, eng, "device-a", t.TempDir(), aSink, done)
	b := openTerminal(t, eng, "device-b", t.TempDir(), bSink, done)
	if err := eng.WriteTerminal(a.TerminalID, "device-a", []byte(shellScript("sleep 30\n", "Start-Sleep 30\r"))); err != nil {
		t.Fatalf("WriteTerminal: %v", err)
	}
	waitFor(t, "command echo", func() bool { return strings.Contains(aSink.output(), "30") })

	started := time.Now()
	eng.CloseOwnerTerminals("device-a")
	if took := time.Since(started); took >= terminalKillGrace {
		t.Fatalf("CloseOwnerTerminals took %v", took)
	}
	waitFor(t, "the owner's terminal to end", aSink.hasExited)
	if bSink.hasExited() {
		t.Fatal("another device's terminal was closed")
	}
	if !terminalEnded(eng, "device-a", a.TerminalID) || terminalEnded(eng, "device-b", b.TerminalID) {
		t.Fatal("the registry does not match what was closed")
	}
	runInTerminal(t, eng, "device-b", b.TerminalID, bSink, "exit 0")
}
