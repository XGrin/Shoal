//go:build !ios && !android

package ui

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	myui "github.com/egoist/mygo/ui"
)

// hostedOpen is one terminal a panel asked the Engine to host.
type hostedOpen struct{ hostID, sessionID, cwd string }

// fakeTerminalConn is a hosted terminal the test holds both ends of: it writes the shell's
// output into out, reads what the view forwarded from in, and records the rest.
type fakeTerminalConn struct {
	outR *io.PipeReader // the terminal reads the shell's output
	out  *io.PipeWriter // the test writes it here
	in   *io.PipeReader // what the user typed, as forwarded
	inW  *io.PipeWriter

	mu      sync.Mutex
	resizes [][2]int
	closed  bool
	code    int
	err     error
}

func newFakeTerminalConn() *fakeTerminalConn {
	outR, outW := io.Pipe()
	in, inW := io.Pipe()
	return &fakeTerminalConn{outR: outR, out: outW, in: in, inW: inW}
}

func (c *fakeTerminalConn) Read(p []byte) (int, error) {
	// The shell's output, in order; then how it ended.
	n, err := c.outR.Read(p)
	if errors.Is(err, io.EOF) {
		if why := c.Err(); why != nil {
			return n, why
		}
	}
	return n, err
}

func (c *fakeTerminalConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return 0, io.ErrClosedPipe
	}
	return c.inW.Write(p)
}

func (c *fakeTerminalConn) Resize(cols, rows int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return io.ErrClosedPipe
	}
	c.resizes = append(c.resizes, [2]int{cols, rows})
	return nil
}

func (c *fakeTerminalConn) Close() error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	_ = c.out.Close()
	return nil
}

func (c *fakeTerminalConn) ExitCode() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.code
}

func (c *fakeTerminalConn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

func (c *fakeTerminalConn) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

// exit has the shell exit with code, after its output.
func (c *fakeTerminalConn) exit(code int) {
	c.mu.Lock()
	c.code = code
	c.mu.Unlock()
	_ = c.out.Close()
}

// drop ends the stream as a lost connection does, the shell left running.
func (c *fakeTerminalConn) drop() {
	c.mu.Lock()
	c.err = client.ErrTerminalDropped
	c.mu.Unlock()
	_ = c.out.Close()
}

// overrun ends the stream because the client stopped reading terminal output.
func (c *fakeTerminalConn) overrun() {
	c.mu.Lock()
	c.err = client.ErrTerminalOverrun
	c.mu.Unlock()
	_ = c.out.Close()
}

// size is the size the view last told the Engine, in cells.
func (c *fakeTerminalConn) size() [2]int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.resizes) == 0 {
		return [2]int{}
	}
	return c.resizes[len(c.resizes)-1]
}

func (c *fakeTerminalConn) resizeCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.resizes)
}

// waitResized waits for the view to have told the Engine its size n times.
func (c *fakeTerminalConn) waitResized(t *testing.T, tt *myui.Tester, n int, what string) [2]int {
	t.Helper()
	waitForUI(t, tt, 5*time.Second, what, func() bool { return c.resizeCount() >= n })
	return c.size()
}

func (c *fakeTerminalConn) waitResizedTo(t *testing.T, tt *myui.Tester, want [2]int, what string) [2]int {
	t.Helper()
	waitForUI(t, tt, 5*time.Second, what, func() bool { return c.size() == want })
	return c.size()
}

// input reads what the view forwarded, until want is in it, within timeout.
func (c *fakeTerminalConn) input(t *testing.T, timeout time.Duration, want string) string {
	t.Helper()
	var b strings.Builder
	buf := make([]byte, 256)
	type read struct {
		n   int
		err error
	}
	reads := make(chan read, 1)
	for !strings.Contains(b.String(), want) {
		go func() {
			n, err := c.in.Read(buf)
			reads <- read{n, err}
		}()
		var r read
		select {
		case r = <-reads:
		case <-time.After(timeout):
			t.Fatalf("the view forwarded %q, not %q", b.String(), want)
		}
		b.Write(buf[:r.n])
		if r.err != nil {
			t.Fatalf("input ended (%v) before %q; got %q", r.err, want, b.String())
		}
	}
	return b.String()
}

// fakeTerminalHost stands where the EngineClient does for the panel: it hands out terminals
// the test controls, or refuses them.
type fakeTerminalHost struct {
	mu    sync.Mutex
	opens []hostedOpen
	err   error
	conns []*fakeTerminalConn
	hold  <-chan struct{} // while set, an open waits on it or on its context, as a slow Engine does
	ctx   context.Context // the context of the open in flight
}

func newFakeTerminalHost() *fakeTerminalHost {
	return &fakeTerminalHost{}
}

func (h *fakeTerminalHost) OpenTerminal(ctx context.Context, hostID, sessionID, cwd string) (client.TerminalConn, error) {
	h.mu.Lock()
	h.opens = append(h.opens, hostedOpen{hostID, sessionID, cwd})
	err, c, hold := h.err, newFakeTerminalConn(), h.hold
	h.ctx = ctx
	h.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	h.mu.Lock()
	h.conns = append(h.conns, c)
	h.mu.Unlock()
	return c, nil
}

// holdOpens makes the next opens wait until release, or until their context ends.
func (h *fakeTerminalHost) holdOpens(release <-chan struct{}) {
	h.mu.Lock()
	h.hold = release
	h.mu.Unlock()
}

func (h *fakeTerminalHost) open(n int) hostedOpen {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.opens[n]
}

// waitOpened waits for the n-th open (0-based) to be made.
func (h *fakeTerminalHost) waitOpened(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		h.mu.Lock()
		count := len(h.opens)
		h.mu.Unlock()
		if count > n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the panel did not open terminal %d", n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// conn is the terminal the n-th open (0-based) was handed.
func (h *fakeTerminalHost) conn(t *testing.T, n int) *fakeTerminalConn {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if n >= len(h.conns) {
		t.Fatalf("open %d was not handed a terminal", n)
	}
	return h.conns[n]
}

// refuse makes the next opens fail with err; nil lets them through again.
func (h *fakeTerminalHost) refuse(err error) {
	h.mu.Lock()
	h.err = err
	h.mu.Unlock()
}

// hostedPanelClient is a panel tester whose client has the Engine host terminals.
type hostedPanelClient struct {
	*panelTester
	host *fakeTerminalHost
}

func (c *hostedPanelClient) OpenTerminal(ctx context.Context, hostID, sessionID, cwd string) (client.TerminalConn, error) {
	return c.host.OpenTerminal(ctx, hostID, sessionID, cwd)
}

// terminalTab is the panel's terminal tab of the remote conversation.
func terminalTab(a *App) *panelTab {
	return a.panelSessionFor("sess|nas-linux|sess-remote-edge").findSingleton(tabTerminal)
}

// screen is what the tab's terminal shows.
func screen(tab *panelTab) string {
	if tab == nil || tab.term == nil || tab.term.term == nil {
		return ""
	}
	return tab.term.term.Text()
}

// showOutput writes the shell's output to the terminal, once its view reads, and waits for
// the view to show want.
func showOutput(t *testing.T, tt *myui.Tester, tab *panelTab, conn *fakeTerminalConn, output, want string) {
	t.Helper()
	// The view takes the open on a frame; its reader is what the pipe waits for.
	waitForUI(t, tt, 5*time.Second, "the terminal view", func() bool { return tab.term != nil && tab.term.term != nil })
	go func() { _, _ = conn.out.Write([]byte(output)) }()
	waitForUI(t, tt, 5*time.Second, "the shell's output "+want, func() bool { return strings.Contains(screen(tab), want) })
}
