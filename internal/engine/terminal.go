package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/XGrin/Shoal/internal/platform"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/storage"
	pty "github.com/aymanbagabas/go-pty"
	"github.com/google/uuid"
)

var (
	ErrTerminalNotFound = errors.New("terminal not found")
	ErrTerminalBusy     = errors.New("terminal already has an active connection")
	// ErrTerminalLimit reports terminal.open past the shells one device, or the Engine,
	// hosts at once.
	ErrTerminalLimit = errors.New("terminal limit reached")
	// ErrTerminalInput reports input that arrived faster than its shell reads it.
	ErrTerminalInput = errors.New("terminal input is not being read by the shell")
)

const (
	terminalOutputChunk = 32 * 1024
	defaultTerminalCols = 80
	defaultTerminalRows = 24
	// maxTerminalCols and maxTerminalRows bound a terminal's size in character cells, which
	// is a screen's, not a document's.
	maxTerminalCols = 1000
	maxTerminalRows = 1000
	// terminalInputQueue is how many writes of input may wait for the shell to read them.
	// A client sends the next one once the Engine answered the last, so a terminal has one in
	// flight; the rest is what a shell busy with a job has pending, far past any paste.
	terminalInputQueue = 256
	// maxTerminalsPerOwner bounds the shells one device keeps on this Engine.
	maxTerminalsPerOwner = 16
	// maxTerminals bounds every hosted shell together.
	maxTerminals = 128
	// terminalDrainGrace is how long the end of the output is waited for once the shell has
	// exited, before whatever else still holds the terminal is hung up.
	terminalDrainGrace = 100 * time.Millisecond
	// terminalKillGrace is how long a hung-up shell gets to exit before it is killed.
	terminalKillGrace = 2 * time.Second
	// defaultTerminalIdleTimeout is how long a terminal stays hosted with no connection
	// attached before the Engine closes it. A terminal left behind on a remote host by a
	// phone that lost its connection should not hold its shell forever; the time is what
	// a user may plausibly take to come back, the same as an approval is given.
	defaultTerminalIdleTimeout = 15 * time.Minute
)

// TerminalSink receives the notifications of the terminals attached to one connection. Output
// must return once the connection is gone; it may block while the connection is full, which is
// the terminal's flow control.
type TerminalSink interface {
	TerminalOutput(out protocol.TerminalOutput)
	TerminalExited(ev protocol.TerminalExited)
}

// TerminalOpenRequest is a terminal.open the transport resolved for one connection. Sink
// receives the terminal's notifications until Done, the connection's end, closes.
type TerminalOpenRequest struct {
	Owner     string
	SessionID string
	CWD       string
	Cols      uint16
	Rows      uint16
	Sink      TerminalSink
	Done      <-chan struct{}
}

// terminal is one shell the Engine hosts. Only the attached sink receives what it writes.
type terminal struct {
	id    string
	owner string
	pty   pty.Pty
	io    io.ReadWriteCloser // pollable dup of Unix master, or pty itself on Windows
	cmd   *pty.Cmd

	input    chan []byte   // what the owner typed, written to the pty in order
	waitDone chan struct{} // closed when the shell exited
	readDone chan struct{} // closed when the output reader reached the end of the stream
	dead     chan struct{} // closed once the terminal is finished
	hupOnce  sync.Once     // the shell's session was hung up
	killOnce sync.Once     // the shell was killed
	ptyOnce  sync.Once     // the pty was closed

	mu        sync.Mutex
	cols      uint16
	rows      uint16
	sink      TerminalSink
	idleTimer *time.Timer // armed while no connection is attached; ends the terminal when it fires
	closing   bool        // hung up or about to be: no connection attaches any more
	finished  bool        // the exit was reported and the terminal let go of
}

func (t *terminal) result() protocol.TerminalOpenResult {
	t.mu.Lock()
	defer t.mu.Unlock()
	return protocol.TerminalOpenResult{TerminalID: t.id, Cols: t.cols, Rows: t.rows}
}

// OpenTerminal starts the user's shell for the owner on the Engine host, attached to sink.
// The directory is CWD, else the conversation's own directory, else its project's root; it
// must be an existing directory on this host.
func (e *Engine) OpenTerminal(req TerminalOpenRequest) (protocol.TerminalOpenResult, error) {
	dir, err := e.terminalCWD(req.SessionID, req.CWD)
	if err != nil {
		return protocol.TerminalOpenResult{}, err
	}
	cols, rows, err := terminalSize(req.Cols, req.Rows)
	if err != nil {
		return protocol.TerminalOpenResult{}, err
	}
	shell, args, err := terminalCommandFunc()
	if err != nil {
		return protocol.TerminalOpenResult{}, err
	}

	// Started under admitMu: a Close that has begun refuses the terminal, and one started
	// before it is swept with the rest, its shell already there to be hung up.
	e.admitMu.Lock()
	if e.closing {
		e.admitMu.Unlock()
		return protocol.TerminalOpenResult{}, fmt.Errorf("engine is shutting down")
	}
	select {
	case <-req.Done:
		e.admitMu.Unlock()
		return protocol.TerminalOpenResult{}, context.Canceled
	default:
	}
	if err := e.checkTerminalCapacity(req.Owner); err != nil {
		e.admitMu.Unlock()
		return protocol.TerminalOpenResult{}, err
	}
	t, err := newTerminal(req.Owner, dir, cols, rows, req.Sink, shell, args)
	if err != nil {
		e.admitMu.Unlock()
		return protocol.TerminalOpenResult{}, err
	}
	// The reader runs from before the shell starts until after it exited: nothing it writes
	// at its prompt is lost, a shell blocked writing is read, and a shell that exits is not
	// held in exiting for want of a reader of its tty, as macOS does hold one.
	e.wg.Add(1)
	go e.readTerminal(t)
	if startErr := t.cmd.Start(); startErr != nil {
		e.admitMu.Unlock()
		slog.Error("terminal shell failed to start", "terminal_id", t.id, "error", startErr)
		// Closing the pty ends the reader's stream; the terminal leaves the registry, and
		// the reader accounts for itself: nothing of it stays behind.
		t.closePty()
		<-t.readDone
		return protocol.TerminalOpenResult{}, fmt.Errorf("terminal shell failed to start")
	}
	releaseSlave(t.pty)
	e.registerTerminal(t)
	// The rest run once the shell is there. awaitDetach ends with the terminal, which
	// Close brings about, and is not waited for: a reattach starts it outside admitMu.
	e.wg.Add(2)
	go e.writeTerminal(t)
	go e.awaitDetach(t, req.Done)
	go e.runTerminal(t)
	select {
	case <-req.Done:
		e.admitMu.Unlock()
		t.shutdown()
		return protocol.TerminalOpenResult{}, context.Canceled
	default:
	}
	e.admitMu.Unlock()
	return t.result(), nil
}

// checkTerminalCapacity is called under admitMu before a shell is started. No shell or PTY
// is created for an open that cannot be admitted.
func (e *Engine) checkTerminalCapacity(owner string) error {
	e.termMu.Lock()
	defer e.termMu.Unlock()
	if len(e.terminals) >= maxTerminals {
		return ErrTerminalLimit
	}
	owned := 0
	for _, x := range e.terminals {
		if x.owner == owner {
			owned++
		}
	}
	if owned >= maxTerminalsPerOwner {
		return ErrTerminalLimit
	}
	return nil
}

// registerTerminal records a shell after its process has started. Capacity was checked
// under admitMu before start, and only terminal exits can reduce the count in between.
func (e *Engine) registerTerminal(t *terminal) {
	e.termMu.Lock()
	defer e.termMu.Unlock()
	e.terminals[t.id] = t
}

// AttachTerminal makes sink the one receiver of the owner's terminal until done closes. A
// terminal keeps running while nothing is attached, until the idle timeout closes it; its
// output meanwhile is not kept. Another connection of the owner being attached is reported
// busy, a finished or closing terminal as not found.
func (e *Engine) AttachTerminal(id, owner string, sink TerminalSink, done <-chan struct{}) (protocol.TerminalOpenResult, error) {
	t, err := e.ownedTerminal(id, owner)
	if err != nil {
		return protocol.TerminalOpenResult{}, err
	}
	t.mu.Lock()
	switch {
	case t.finished, t.closing:
		t.mu.Unlock()
		return protocol.TerminalOpenResult{}, ErrTerminalNotFound
	case t.sink != nil:
		t.mu.Unlock()
		return protocol.TerminalOpenResult{}, ErrTerminalBusy
	}
	t.sink = sink
	t.stopIdle()
	t.mu.Unlock()
	go e.awaitDetach(t, done)
	return t.result(), nil
}

// WriteTerminal forwards input to the owner's terminal. It returns once the input is the
// shell's to read, not once the shell read it: a shell that leaves its input unread backs
// up to its terminal, as any terminal's does, and never to the connection that sent it.
func (e *Engine) WriteTerminal(id, owner string, data []byte) error {
	t, err := e.ownedTerminal(id, owner)
	if err != nil {
		return err
	}
	t.mu.Lock()
	if t.finished || t.closing {
		t.mu.Unlock()
		return ErrTerminalNotFound
	}
	t.mu.Unlock()
	select {
	case t.input <- data:
		return nil
	default:
		return ErrTerminalInput
	}
}

// ResizeTerminal sets the owner's terminal size in character cells.
func (e *Engine) ResizeTerminal(id, owner string, cols, rows uint16) error {
	if cols == 0 || rows == 0 || cols > maxTerminalCols || rows > maxTerminalRows {
		return fmt.Errorf("%w: cols and rows must be between 1 and 1000", storage.ErrInvalidInput)
	}
	t, err := e.ownedTerminal(id, owner)
	if err != nil {
		return err
	}
	t.mu.Lock()
	if t.finished || t.closing {
		t.mu.Unlock()
		return ErrTerminalNotFound
	}
	err = t.pty.Resize(int(cols), int(rows))
	if err == nil {
		t.cols, t.rows = cols, rows
	}
	t.mu.Unlock()
	if err != nil {
		return fmt.Errorf("resize terminal: %w", err)
	}
	return nil
}

// CloseTerminal ends the owner's terminal. Its shell is hung up the way a terminal app's
// closing tab does it, and the attached connection is told it exited like any other. It
// returns once the terminal is finished, which the hangup usually brings about at once.
func (e *Engine) CloseTerminal(id, owner string) error {
	t, err := e.ownedTerminal(id, owner)
	if err != nil {
		return err
	}
	t.shutdown()
	return nil
}

// CloseOwnerTerminals ends every terminal the owner has open, as a device's credential
// being revoked ends its access: the shells it started on this host are not left to it.
func (e *Engine) CloseOwnerTerminals(owner string) {
	e.termMu.Lock()
	mine := make([]*terminal, 0, 2)
	for _, t := range e.terminals {
		if t.owner == owner {
			mine = append(mine, t)
		}
	}
	e.termMu.Unlock()
	var wg sync.WaitGroup
	for _, t := range mine {
		wg.Add(1)
		go func(term *terminal) { defer wg.Done(); term.shutdown() }(t)
	}
	wg.Wait()
}

// ownedTerminal finds a terminal by id for its owner. Another device's terminal is not
// found to it.
func (e *Engine) ownedTerminal(id, owner string) (*terminal, error) {
	e.termMu.Lock()
	defer e.termMu.Unlock()
	t := e.terminals[id]
	if t == nil || t.owner != owner {
		return nil, ErrTerminalNotFound
	}
	return t, nil
}

// terminalCWD resolves where a terminal starts: the directory asked for, else the
// conversation's own directory, else its project's root. The one asked for is a path on
// this host, so it is absolute; whatever it is, it must exist here as a directory.
func (e *Engine) terminalCWD(sessionID, cwd string) (string, error) {
	dir := strings.TrimSpace(cwd)
	if dir == "" {
		if sessionID == "" {
			return "", fmt.Errorf("%w: cwd or session_id is required", storage.ErrInvalidInput)
		}
		sess, err := e.store.GetSession(sessionID)
		if err != nil {
			return "", err
		}
		dir = sess.CWD
		if dir == "" {
			ws, err := e.store.GetWorkspace(sess.WorkspaceID)
			if err != nil {
				return "", err
			}
			dir = ws.RootPath
		}
	} else if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("%w: cwd must be an absolute path", storage.ErrInvalidInput)
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return "", fmt.Errorf("%w: terminal directory does not exist", storage.ErrInvalidInput)
	}
	return dir, nil
}

func terminalSize(cols, rows uint16) (uint16, uint16, error) {
	if cols == 0 {
		cols = defaultTerminalCols
	}
	if rows == 0 {
		rows = defaultTerminalRows
	}
	if cols > maxTerminalCols || rows > maxTerminalRows {
		return 0, 0, fmt.Errorf("%w: terminal size must be between 1 and 1000", storage.ErrInvalidInput)
	}
	return cols, rows, nil
}

func newTerminal(owner, dir string, cols, rows uint16, sink TerminalSink, shell string, args []string) (*terminal, error) {
	p, err := pty.New()
	if err != nil {
		return nil, fmt.Errorf("open pty: %w", err)
	}
	// Sized before the shell starts, which reads the size once at its prompt.
	if err := p.Resize(int(cols), int(rows)); err != nil {
		_ = p.Close()
		return nil, fmt.Errorf("size pty: %w", err)
	}
	var rw io.ReadWriteCloser = p
	if u, ok := p.(pty.UnixPty); ok {
		// creack/pty's open calls Master().Fd(), switching the master *os.File to blocking
		// mode so Close cannot interrupt a blocked Read or Write on Linux. Duping it into a
		// fresh non-blocking *os.File restores Go netpoller management.
		dup, err := platform.PollableDup(u.Master())
		if err != nil {
			_ = p.Close()
			return nil, fmt.Errorf("dup pty master: %w", err)
		}
		rw = dup
	}
	cmd := p.Command(shell, args...)
	cmd.Dir = dir
	cmd.Env = terminalEnv()
	return &terminal{
		id:       "term-" + uuid.NewString()[:8],
		owner:    owner,
		pty:      p,
		io:       rw,
		cmd:      cmd,
		input:    make(chan []byte, terminalInputQueue),
		waitDone: make(chan struct{}),
		readDone: make(chan struct{}),
		dead:     make(chan struct{}),
		cols:     cols,
		rows:     rows,
		sink:     sink,
	}, nil
}

// awaitDetach drops the connection's sink once the connection is gone, so the owner can
// reattach on a new one; it ends with the terminal when that comes first. With no connection
// left, the terminal is on its idle timeout: a reattach stops it, and when it runs out the
// terminal is closed as the owner would have closed it.
func (e *Engine) awaitDetach(t *terminal, done <-chan struct{}) {
	select {
	case <-done:
	case <-t.dead:
		return
	}
	t.mu.Lock()
	if !t.finished && !t.closing {
		t.sink = nil
		t.idleTimer = time.AfterFunc(e.terminalIdleTimeout, t.closeIdle)
	}
	t.mu.Unlock()
}

// stopIdle cancels the idle timeout, with t.mu held. A terminal that was never without a
// connection has none to stop.
func (t *terminal) stopIdle() {
	if t.idleTimer != nil {
		t.idleTimer.Stop()
		t.idleTimer = nil
	}
}

// closeIdle ends the terminal once it went without a connection for the idle timeout. One
// that reattached in the meantime, or exited on its own, is left alone: Stop cannot recall
// a callback that has already started. Closing is marked under the lock the attach reads
// it by, so a terminal the timeout claims is one no connection attaches to. The lock is let
// go before the hangup, as the shell's last output is to be read meanwhile, which needs it.
func (t *terminal) closeIdle() {
	t.mu.Lock()
	if t.sink != nil || t.finished || t.closing {
		t.mu.Unlock()
		return
	}
	t.closing = true
	t.mu.Unlock()
	t.finishShutdown()
}

// readTerminal forwards the terminal's output to its sink until the stream ends. It runs
// from before the shell starts until after it exited: a shell blocked writing must be
// read to go on, and what it wrote last is still to be read.
func (e *Engine) readTerminal(t *terminal) {
	defer e.wg.Done()
	defer close(t.readDone)
	buf := make([]byte, terminalOutputChunk)
	for {
		n, err := t.io.Read(buf)
		if n > 0 {
			t.mu.Lock()
			sink := t.sink
			t.mu.Unlock()
			if sink != nil {
				sink.TerminalOutput(protocol.TerminalOutput{ID: t.id, Data: append([]byte(nil), buf[:n]...)})
			}
		}
		if err != nil {
			return
		}
	}
}

// writeTerminal writes what the owner typed to the pty, in the order it arrived. It is a
// goroutine of its own so a shell that reads no input holds up its terminal, not the
// connection's other requests.
func (e *Engine) writeTerminal(t *terminal) {
	defer e.wg.Done()
	for {
		select {
		case <-t.dead:
			return
		case data := <-t.input:
			if _, err := t.io.Write(data); err != nil {
				return
			}
		}
	}
}

func (e *Engine) runTerminal(t *terminal) {
	defer e.wg.Done()
	err := t.cmd.Wait()
	close(t.waitDone)
	code := -1
	if t.cmd.ProcessState != nil {
		code = t.cmd.ProcessState.ExitCode()
	}
	slog.Debug("terminal exited", "terminal_id", t.id, "exit_code", code, "error", err)
	e.finishTerminal(t, code)
}

// finishTerminal ends the terminal once its shell exited with code. The reader drains what
// the shell wrote before exiting; whatever else still holds the terminal, a job the shell
// left behind, is hung up after a short grace so the exit is reported after the last
// output rather than never.
func (e *Engine) finishTerminal(t *terminal, code int) {
	t.mu.Lock()
	if t.finished {
		t.mu.Unlock()
		return
	}
	t.closing = true
	t.mu.Unlock()
	select {
	case <-t.readDone:
	case <-time.After(terminalDrainGrace):
		t.hangup()
		select {
		case <-t.readDone:
		case <-time.After(terminalDrainGrace):
			// A child process may still hold the slave side of a Unix pty after the
			// shell exits. Closing the master breaks the reader instead of waiting
			// forever for that child.
			t.closePty()
			<-t.readDone
		}
	}
	t.closePty()

	t.mu.Lock()
	t.finished = true
	t.stopIdle()
	sink := t.sink
	t.sink = nil
	t.mu.Unlock()
	e.termMu.Lock()
	delete(e.terminals, t.id)
	e.termMu.Unlock()
	close(t.dead)
	if sink != nil {
		sink.TerminalExited(protocol.TerminalExited{ID: t.id, ExitCode: code})
	}
}

// shutdown ends the terminal from the Engine's or the owner's side, the way a terminal app's
// closing tab does: the shell's session is hung up and gets a moment to exit, then the shell
// is killed. The reader goes on meanwhile, so what the shell writes last is delivered. The
// exit is reported as for any other. Closing is marked under the lock the idle timeout and
// the attach read it by, so the three never hang up one terminal twice or claim a terminal
// another has.
func (t *terminal) shutdown() {
	t.mu.Lock()
	if t.finished || t.closing {
		t.mu.Unlock()
		<-t.dead
		return
	}
	t.closing = true
	t.mu.Unlock()
	t.finishShutdown()
}

// finishShutdown hangs up a terminal marked closing and sees its end: the shell is killed
// if the hangup did not take it. Another shutdown of the same terminal waits for the same
// end, which the one that hung it up reports.
func (t *terminal) finishShutdown() {
	t.hangup()
	select {
	case <-t.dead:
		return
	case <-time.After(terminalKillGrace):
	}
	t.killOnce.Do(func() {
		if t.cmd.Process != nil {
			if _, unix := t.pty.(pty.UnixPty); unix {
				_ = platform.KillGroup(t.cmd.Process.Pid)
			}
			_ = t.cmd.Process.Kill()
		}
	})
	<-t.dead
}

// hangup ends the shell's session, once: a Unix pty signals its process group, which does
// not end the reader's stream; a ConPTY has no session apart from the whole terminal, which
// closing ends.
func (t *terminal) hangup() {
	t.hupOnce.Do(func() {
		if _, unix := t.pty.(pty.UnixPty); unix {
			if t.cmd.Process != nil {
				_ = platform.Hangup(t.cmd.Process.Pid)
			}
			return
		}
		t.closePty()
	})
}

// closePty closes the pty once. ClosePseudoConsole is not idempotent, and every path that
// ends a terminal, the shell's exit, the owner's close, the idle timeout and a shell that
// failed to start, comes through here.
func (t *terminal) closePty() {
	t.ptyOnce.Do(func() {
		if t.io != nil && t.io != t.pty {
			_ = t.io.Close()
		}
		_ = t.pty.Close()
	})
}

// releaseSlave drops the Engine's copy of the tty once the shell has its own, so the master
// reports the end of the stream when the shell and every process that inherited the tty
// have exited. Only a Unix pty has a slave end.
func releaseSlave(p pty.Pty) {
	if u, ok := p.(pty.UnixPty); ok {
		_ = u.Slave().Close()
	}
}

// closeTerminals ends every hosted terminal, as the Engine stops.
func (e *Engine) closeTerminals() {
	e.termMu.Lock()
	all := make([]*terminal, 0, len(e.terminals))
	for _, t := range e.terminals {
		all = append(all, t)
	}
	e.termMu.Unlock()
	var wg sync.WaitGroup
	for _, t := range all {
		wg.Add(1)
		go func(term *terminal) { defer wg.Done(); term.shutdown() }(t)
	}
	wg.Wait()
}

// terminalCommandFunc is replaced in tests to inject a missing shell on platforms (such as
// Windows) where shellCommand discovers an installed shell from PATH.
var terminalCommandFunc = terminalCommand

// terminalCommand is the user's shell as a login shell, the way terminal apps run it, so a
// hosted terminal starts where the desktop's local one does.
func terminalCommand() (string, []string, error) {
	return shellCommand(runtime.GOOS, os.Getenv("SHELL"), os.Getenv("COMSPEC"), exec.LookPath)
}

// shellCommand is the program and arguments a hosted terminal runs. On Unix it is the user's
// shell, SHELL, else the platform's default, as a login shell; on Windows it is PowerShell,
// else cmd. go-pty's Command sets argv[0] from the program itself and passes on the rest as
// the shell's arguments: a login shell is asked for with -l, which every shell here takes,
// where a terminal app would prefix argv[0] with "-", and the program is not repeated as an
// argument, which the shell would take as a file to run.
func shellCommand(goos, shell, comspec string, lookPath func(string) (string, error)) (string, []string, error) {
	if goos == "windows" {
		for _, name := range []string{"pwsh.exe", "powershell.exe", strings.TrimSpace(comspec), "cmd.exe"} {
			if name == "" {
				continue
			}
			if p, err := lookPath(name); err == nil {
				return p, nil, nil
			}
		}
		return "", nil, errors.New("no shell found")
	}
	if shell == "" {
		shell = "/bin/sh"
		if goos == "darwin" {
			shell = "/bin/zsh"
		}
	}
	return shell, []string{"-l"}, nil
}

// terminalEnv is the Engine's environment with the terminal's variables set.
func terminalEnv() []string {
	env := os.Environ()
	set := func(kv string) {
		k, _, _ := strings.Cut(kv, "=")
		for i, e := range env {
			if strings.HasPrefix(e, k+"=") {
				env[i] = kv
				return
			}
		}
		env = append(env, kv)
	}
	set("TERM=xterm-256color")
	set("COLORTERM=truecolor")
	if runtime.GOOS != "windows" && os.Getenv("LANG") == "" && os.Getenv("LC_ALL") == "" && os.Getenv("LC_CTYPE") == "" {
		set("LANG=en_US.UTF-8")
	}
	return env
}
