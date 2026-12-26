package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/rpcclient"
)

// ErrTerminalDropped reports that the connection carrying a hosted terminal ended before its
// shell exited. The shell may still be running on the Engine until its idle timeout.
var ErrTerminalDropped = errors.New("terminal connection lost")

// ErrTerminalOverrun reports that a terminal's output was not read for so long that more of
// it arrived than the client holds for a terminal. The connection went on without it; the
// shell is closed on the Engine as any terminal is that the view lets go of.
var ErrTerminalOverrun = errors.New("terminal output was not read in time")

const (
	// maxBufferedTerminalOutput is how much of a terminal's output nobody reads is held
	// before the terminal is let go of. A view reads as fast as the shell writes; this is
	// the standing of a view that stopped, which must not hold back the connection's
	// other terminals, session events and calls.
	maxBufferedTerminalOutput = 4 << 20
	// maxEarlyTerminalOutput bounds the output kept for a terminal whose open is not yet
	// answered: what the shell wrote before the reply, and what arrived between the reply
	// and the terminal loop taking the terminal up. Both are a race of goroutines, not of
	// the shell, so far less than this is expected.
	maxEarlyTerminalOutput = 4 << 20
	// These bounds cover notifications from stale terminal IDs that may still be in flight
	// while one terminal.open is waiting for its reply. A terminal whose own notifications
	// alone reach them is over, as one past maxEarlyTerminalOutput is.
	maxEarlyTerminalBytes         = 8 << 20
	maxEarlyTerminalNotifications = 256
	maxEarlyTerminalIDs           = 16
)

// TerminalConn is a terminal the Engine hosts, in the shape the desktop's terminal view takes
// as terminal.Options.Conn: the output to show comes from Read, what the user types goes
// through Write to the Engine, and the view's size through Resize. Read returns io.EOF once
// the shell exited or the terminal was closed; it returns Err() when the stream ended
// otherwise.
type TerminalConn interface {
	io.ReadWriteCloser
	// Resize sets the terminal's size in character cells, from a goroutine of the view.
	Resize(cols, rows int) error
	// ExitCode is the shell's exit status once Read returned io.EOF after terminal.exited.
	ExitCode() int
	// Err is why the stream ended when neither the shell exited nor the terminal was
	// closed, else nil.
	Err() error
}

// TerminalHost is optionally implemented by EngineClient so the desktop's terminal view can
// open a terminal the Engine hosts on its own machine, for a conversation on that host.
type TerminalHost interface {
	// OpenTerminal starts a shell in cwd on the Engine of hostID, or in the conversation
	// sessionID's directory when cwd is empty. The Engine owns the shell: it outlives this
	// client's connection, so closing the returned terminal is what ends it.
	OpenTerminal(ctx context.Context, hostID, sessionID, cwd string) (TerminalConn, error)
}

// hostedTerminal is one Engine-hosted terminal as TerminalConn. The connection's terminal
// loop appends what the shell writes to buf and wakes the reader; a reader takes from buf
// and, past maxBufferedTerminalOutput, wakes the loop.
type hostedTerminal struct {
	id    string
	owner *EngineClient
	rpc   *rpcclient.Client

	mu        sync.Mutex
	space     *sync.Cond
	buf       []byte
	ended     bool // the stream is over: nothing more is buffered, Read returns once buf is drained
	exited    bool // the Engine reported the shell's exit, so the Engine let go of the terminal
	exitCode  int
	err       error
	closeOnce sync.Once
	closeErr  error
}

var _ TerminalConn = (*hostedTerminal)(nil)

func newHostedTerminal(id string, owner *EngineClient, rpc *rpcclient.Client) *hostedTerminal {
	t := &hostedTerminal{id: id, owner: owner, rpc: rpc}
	t.space = sync.NewCond(&t.mu)
	return t
}

// deliver routes one notification of this terminal from the connection's terminal loop. It
// never waits: a terminal whose output nobody reads is let go of once what it has coming
// is past maxBufferedTerminalOutput, so the loop goes on to the connection's other
// terminals. It reports false once the terminal is over, so the loop forgets it.
func (t *hostedTerminal) deliver(n protocol.TerminalNotification) bool {
	t.mu.Lock()
	if t.ended {
		t.mu.Unlock()
		return false
	}
	overrun := false
	switch n := n.(type) {
	case protocol.TerminalOutput:
		if len(t.buf)+len(n.Data) > maxBufferedTerminalOutput {
			t.ended, t.err = true, ErrTerminalOverrun
			overrun = true
			t.space.Broadcast()
			t.mu.Unlock()
			if overrun {
				go t.Close()
			}
			return false
		}
		t.buf = append(t.buf, n.Data...)
		t.space.Signal()
	case protocol.TerminalExited:
		t.ended, t.exited, t.exitCode = true, true, n.ExitCode
		t.space.Broadcast()
		t.mu.Unlock()
		return false
	}
	t.mu.Unlock()
	return true
}

// end finishes the stream with err: what is buffered is still read, then Read returns.
func (t *hostedTerminal) end(err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.ended {
		t.ended, t.err = true, err
		t.space.Broadcast()
	}
}

// Read blocks until output arrives or the stream ends.
func (t *hostedTerminal) Read(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for len(t.buf) == 0 && !t.ended {
		t.space.Wait()
	}
	if len(t.buf) > 0 {
		n := copy(p, t.buf)
		if t.buf = t.buf[n:]; len(t.buf) == 0 {
			t.buf = nil
		}
		t.space.Signal()
		return n, nil
	}
	if t.err != nil {
		return 0, t.err
	}
	return 0, io.EOF
}

// Write sends what the user typed to the Engine.
func (t *hostedTerminal) Write(p []byte) (int, error) {
	if t.isEnded() {
		return 0, io.ErrClosedPipe
	}
	ctx, cancel := withDefaultTimeout(t.owner.baseCtx, t.owner.opts.RPCTimeout)
	defer cancel()
	if err := t.rpc.WriteTerminal(ctx, t.id, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Resize sets the size of the shell's terminal in character cells.
func (t *hostedTerminal) Resize(cols, rows int) error {
	if t.isEnded() {
		return io.ErrClosedPipe
	}
	if cols < 1 || rows < 1 || cols > 1000 || rows > 1000 {
		return fmt.Errorf("terminal size must be between 1 and 1000")
	}
	ctx, cancel := withDefaultTimeout(t.owner.baseCtx, t.owner.opts.RPCTimeout)
	defer cancel()
	return t.rpc.ResizeTerminal(ctx, t.id, uint16(cols), uint16(rows))
}

// Close ends the terminal on the Engine, as closing a terminal window hangs up its shell.
// What the shell wrote before is still read; the exit it then reports reaches nobody. A
// terminal the Engine let go of already, by the shell's exit or by a close of this one, or
// one whose connection is gone, is closed without a call: the Engine would not find it.
func (t *hostedTerminal) Close() error {
	t.closeOnce.Do(func() {
		if t.engineDoneWith() {
			t.end(nil)
			return
		}
		t.end(nil)
		ctx, cancel := withDefaultTimeout(t.owner.baseCtx, t.owner.opts.RPCTimeout)
		defer cancel()
		t.closeErr = t.rpc.CloseTerminal(ctx, t.id)
	})
	return t.closeErr
}

// engineDoneWith reports whether the Engine has no terminal of this id left to close.
func (t *hostedTerminal) engineDoneWith() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.exited {
		return true
	}
	return errors.Is(t.err, ErrTerminalDropped)
}

func (t *hostedTerminal) isEnded() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.ended
}

func (t *hostedTerminal) ExitCode() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.exitCode
}

func (t *hostedTerminal) Err() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.err
}

// termCtl is what OpenTerminal tells the connection's terminal loop about one terminal.open:
// that it began, so output that outruns its reply is kept for the terminal; or how it ended.
// When ack is non-nil, the loop drains all TerminalEvents already queued before handling the
// message and closes ack once done, synchronizing wire order with the RPC reader loop.
type termCtl struct {
	open bool
	conn *hostedTerminal
	ack  chan struct{}
}

// OpenTerminal starts an Engine-hosted terminal for hostID. One terminal.open is in flight
// per host at a time, which is what lets the terminal loop hold, for the terminal the reply
// names, the output the Engine sent before the reply. A caller that goes away before the
// reply has its terminal closed as soon as the reply comes: the Engine started a shell for
// it, which is not left to the idle timeout.
func (c *EngineClient) OpenTerminal(ctx context.Context, hostID, sessionID, cwd string) (TerminalConn, error) {
	c.mu.Lock()
	hc, ok := c.hosts[hostID]
	if !ok {
		c.mu.Unlock()
		return nil, ErrHostNotFound
	}
	rpc, ctl, openSem := hc.rpc, hc.termCtl, hc.termOpenSem
	c.mu.Unlock()
	if rpc == nil {
		return nil, ErrHostOffline
	}

	select {
	case openSem <- struct{}{}:
	default:
		select {
		case openSem <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-rpc.Done():
			return nil, ErrHostOffline
		}
	}
	defer func() { <-openSem }()

	// A loop ended with its connection receives nothing more: the terminal is refused, and
	// one the Engine started meanwhile is left to its idle timeout.
	select {
	case ctl <- termCtl{open: true}:
	case <-rpc.Done():
		return nil, ErrHostOffline
	}
	// The call outlives the caller's cancellation, so its result is learned either way.
	callCtx, cancel := withDefaultTimeout(context.WithoutCancel(ctx), c.opts.RPCTimeout)
	var openMu sync.Mutex
	var callerCanceled, hookRan bool
	var conn *hostedTerminal
	reply := make(chan terminalReply, 1)
	go func() {
		res, err := rpc.OpenTerminalWithHook(callCtx, protocol.TerminalOpenParams{SessionID: sessionID, CWD: cwd}, func(connCtx context.Context, res protocol.TerminalOpenResult, err error) {
			openMu.Lock()
			if callerCanceled {
				openMu.Unlock()
				return
			}
			hookRan = true
			if err == nil {
				conn = newHostedTerminal(res.TerminalID, c, rpc)
			}
			registered := conn
			openMu.Unlock()

			ack := make(chan struct{})
			select {
			case ctl <- termCtl{conn: registered, ack: ack}:
			case <-connCtx.Done():
				return
			}
			select {
			case <-ack:
			case <-connCtx.Done():
			}
		})
		reply <- terminalReply{res, err}
	}()
	var r terminalReply
	select {
	case r = <-reply:
		cancel()
	case <-ctx.Done():
		openMu.Lock()
		callerCanceled = true
		registered := conn
		openMu.Unlock()
		if registered != nil {
			go func() {
				<-reply
				cancel()
			}()
			go func() { _ = registered.Close() }()
		} else {
			select {
			case ctl <- termCtl{}:
			case <-rpc.Done():
			}
			go c.releaseUnwantedTerminal(rpc, cancel, reply)
		}
		return nil, ctx.Err()
	}

	openMu.Lock()
	ran, registered := hookRan, conn
	openMu.Unlock()
	if !ran {
		select {
		case ctl <- termCtl{}:
		case <-rpc.Done():
			return nil, ErrHostOffline
		}
	}
	if ctx.Err() != nil {
		if registered != nil {
			go func() { _ = registered.Close() }()
		}
		return nil, ctx.Err()
	}
	if r.err != nil {
		return nil, mapRPCError(r.err)
	}
	select {
	case <-rpc.Done():
		return nil, ErrHostOffline
	default:
	}
	return registered, nil
}

// terminalReply is what a terminal.open came back with.
type terminalReply struct {
	res protocol.TerminalOpenResult
	err error
}

// releaseUnwantedTerminal sees out a terminal.open whose caller went away: once the Engine
// answers, the terminal it started is closed, and the call's context with it. The loop is
// not told: the next open resets what it holds for the one in flight, and this terminal's
// notifications are dropped as those of a terminal it does not know.
func (c *EngineClient) releaseUnwantedTerminal(rpc *rpcclient.Client, cancel context.CancelFunc, reply <-chan terminalReply) {
	r := <-reply
	cancel()
	if r.err != nil {
		return
	}
	// Bound by the connection: a close past it is the Engine's idle timeout's to make.
	ctx, closeCancel := context.WithTimeout(context.Background(), c.opts.RPCTimeout)
	defer closeCancel()
	select {
	case <-rpc.Done():
		return
	default:
	}
	_ = rpc.CloseTerminal(ctx, r.res.TerminalID)
}

// readTerminalsLoop hands the terminal notifications of one connection to the terminals
// opened on it. It never waits on a terminal, whatever its view does with it: unread, the
// notifications would fill the RPC client's queue and stall the session events behind them.
// A terminal is known by its id once its open was answered; until then the notifications of
// the open in flight are kept for it. With the connection they all end.
func (c *EngineClient) readTerminalsLoop(rpc *rpcclient.Client, ctl <-chan termCtl) {
	defer c.wg.Done()
	terms := map[string]*hostedTerminal{}
	early := map[string][]protocol.TerminalNotification{}
	earlyBytes := map[string]int{}
	earlyOverrun := map[string]bool{}
	earlyOrder := []string{}
	earlyOverrunOrder := []string{}
	earlyTotalBytes := 0
	earlyEntries := 0
	opening := false
	resetEarly := func() {
		early = map[string][]protocol.TerminalNotification{}
		earlyBytes = map[string]int{}
		earlyOverrun = map[string]bool{}
		earlyOrder = nil
		earlyOverrunOrder = nil
		earlyTotalBytes = 0
		earlyEntries = 0
	}
	removeEarly := func(id string) {
		earlyTotalBytes -= earlyBytes[id]
		earlyEntries -= len(early[id])
		delete(early, id)
		delete(earlyBytes, id)
		for i, old := range earlyOrder {
			if old == id {
				earlyOrder = append(earlyOrder[:i], earlyOrder[i+1:]...)
				break
			}
		}
	}
	markEarlyOverrun := func(id string) {
		removeEarly(id)
		if earlyOverrun[id] {
			return
		}
		if len(earlyOverrunOrder) >= maxEarlyTerminalIDs {
			old := earlyOverrunOrder[0]
			earlyOverrunOrder = earlyOverrunOrder[1:]
			delete(earlyOverrun, old)
		}
		earlyOverrun[id] = true
		earlyOverrunOrder = append(earlyOverrunOrder, id)
	}
	// evictEarlyFor makes room for a notification of id by dropping what is kept of the
	// terminal whose notifications came in before every other's. It reports false when only
	// id's own are left.
	evictEarlyFor := func(id string) bool {
		for _, old := range earlyOrder {
			if old != id {
				removeEarly(old)
				return true
			}
		}
		return false
	}
	// keepEarly keeps a notification of a terminal not yet known for the open in flight, to
	// be its view's once the reply names it. What does not fit is dropped: another
	// terminal's notifications first; a terminal whose own alone do not fit is let go of as
	// over, since shown what was kept of them, the rest would be missing with no word of it.
	keepEarly := func(id string, n protocol.TerminalNotification) {
		if earlyOverrun[id] {
			return
		}
		size := 0
		if out, ok := n.(protocol.TerminalOutput); ok {
			size = len(out.Data)
		}
		if earlyBytes[id]+size > maxEarlyTerminalOutput {
			markEarlyOverrun(id)
			return
		}
		// A notification of a terminal already kept adds no terminal to the cache.
		_, known := early[id]
		for (!known && len(early) >= maxEarlyTerminalIDs) || earlyEntries >= maxEarlyTerminalNotifications ||
			earlyTotalBytes+size > maxEarlyTerminalBytes {
			if !evictEarlyFor(id) {
				markEarlyOverrun(id)
				return
			}
		}
		if !known {
			earlyOrder = append(earlyOrder, id)
		}
		early[id] = append(early[id], n)
		earlyEntries++
		earlyBytes[id] += size
		earlyTotalBytes += size
	}
	handleNotification := func(n protocol.TerminalNotification) {
		id := n.TerminalID()
		t := terms[id]
		if t == nil {
			// Kept for the open in flight if one is; what the Engine still sends for a
			// terminal that is over is dropped, as is what does not fit.
			if opening {
				keepEarly(id, n)
			}
			return
		}
		if !t.deliver(n) {
			delete(terms, id)
		}
	}
	for {
		select {
		case req := <-ctl:
			if req.ack != nil {
				// The RPC reader loop paused right at the terminal.open reply frame: drain
				// every notification already pushed to TerminalEvents (all strictly before
				// the reply on the wire) before registering or rejecting this terminal.
			drainBeforeReply:
				for {
					select {
					case n, ok := <-rpc.TerminalEvents():
						if !ok {
							for _, t := range terms {
								t.end(ErrTerminalDropped)
							}
							close(req.ack)
							return
						}
						handleNotification(n)
					default:
						break drainBeforeReply
					}
				}
			}
			switch {
			case req.open:
				opening = true
				resetEarly()
			case req.conn != nil:
				opening = false
				id := req.conn.id
				if earlyOverrun[id] {
					req.conn.end(ErrTerminalOverrun)
					go req.conn.Close()
					resetEarly()
				} else {
					terms[id] = req.conn
					for _, n := range early[id] {
						if !req.conn.deliver(n) {
							delete(terms, id)
							break
						}
					}
					resetEarly()
				}
			default:
				opening = false
				resetEarly()
			}
			if req.ack != nil {
				close(req.ack)
			}
		case n, ok := <-rpc.TerminalEvents():
			if !ok {
				for _, t := range terms {
					t.end(ErrTerminalDropped)
				}
				return
			}
			handleNotification(n)
		}
	}
}
