package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/engine"
	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/rpcclient"
	"github.com/coder/websocket"
)

// killGrace is the Engine's grace for a shell that ignores the hangup, as long as the
// engine package keeps it to itself.
const killGrace = 2 * time.Second

// termLog records the terminal notifications a client receives, in order.
type termLog struct {
	mu     sync.Mutex
	events []protocol.TerminalNotification
}

func recordTerminal(c *rpcclient.Client) *termLog {
	l := &termLog{}
	go func() {
		for n := range c.TerminalEvents() {
			l.mu.Lock()
			l.events = append(l.events, n)
			l.mu.Unlock()
		}
	}()
	return l
}

func (l *termLog) snapshot() []protocol.TerminalNotification {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]protocol.TerminalNotification(nil), l.events...)
}

func (l *termLog) output() string {
	var b bytes.Buffer
	for _, n := range l.snapshot() {
		if out, ok := n.(protocol.TerminalOutput); ok {
			b.Write(out.Data)
		}
	}
	return b.String()
}

func (l *termLog) exited() (protocol.TerminalExited, bool) {
	var last protocol.TerminalExited
	found := false
	for _, n := range l.snapshot() {
		if ev, ok := n.(protocol.TerminalExited); ok {
			last, found = ev, true
		}
	}
	return last, found
}

func waitUntil(t *testing.T, what string, cond func() bool) {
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

// terminalRig is an Engine with a loopback server whose local admin created one device
// credential, and a context for the test.
type terminalRig struct {
	t        *testing.T
	ctx      context.Context
	eng      *engine.Engine
	tokens   *TokenStore
	admin    *rpcclient.Client
	adminTok string
	srv      *Server
	url      string
	device   protocol.Credential
	devTok   string
}

func newTerminalRig(t *testing.T) *terminalRig {
	t.Helper()
	t.Setenv("SHELL", "/bin/sh")
	eng, err := engine.Open(engine.Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{stubAdapter{}}})
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	tokens := NewTokenStore()
	adminTok, _ := GenerateToken()
	tokens.AddLocalOnlyToken("local-admin", adminTok)
	srv := NewServer(eng, tokens, ServerOptions{LoopbackOnly: true})
	url, err := srv.Start("127.0.0.1:0")
	if err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = srv.Close(ctx)
		cancel()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	admin, err := rpcclient.Dial(ctx, url, adminTok)
	if err != nil {
		t.Fatalf("dial admin: %v", err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	created, err := admin.CreateToken(ctx, "phone")
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}
	return &terminalRig{t: t, ctx: ctx, eng: eng, tokens: tokens, admin: admin, adminTok: adminTok, srv: srv, url: url, device: created.Credential, devTok: created.Token}
}

func (r *terminalRig) dialDevice(t *testing.T) *rpcclient.Client {
	t.Helper()
	c, err := rpcclient.Dial(r.ctx, r.url, r.devTok)
	if err != nil {
		t.Fatalf("dial device: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func (r *terminalRig) allowTerminals(t *testing.T, enabled bool) protocol.Credential {
	t.Helper()
	cred, err := r.admin.SetCredentialTerminal(r.ctx, r.device.ID, enabled)
	if err != nil {
		t.Fatalf("SetCredentialTerminal(%v): %v", enabled, err)
	}
	return cred
}

func rpcErrorCode(err error) int {
	var rpcErr *protocol.RPCError
	if errors.As(err, &rpcErr) {
		return rpcErr.Code
	}
	return 0
}

func TestTerminalEndToEndResizeInputOutputExit(t *testing.T) {
	r := newTerminalRig(t)
	r.allowTerminals(t, true)
	dev := r.dialDevice(t)
	log := recordTerminal(dev)
	// Nothing a terminal does may reach the session journal or its listeners.
	sessionEvents := make(chan protocol.SessionEvent, 64)
	go func() {
		for ev := range dev.Events() {
			sessionEvents <- ev
		}
	}()

	res, err := dev.OpenTerminal(r.ctx, protocol.TerminalOpenParams{CWD: t.TempDir(), Cols: 100, Rows: 30})
	if err != nil {
		t.Fatalf("OpenTerminal: %v", err)
	}
	if res.TerminalID == "" || res.Cols != 100 || res.Rows != 30 {
		t.Fatalf("OpenTerminal result = %+v", res)
	}
	if err := dev.ResizeTerminal(r.ctx, res.TerminalID, 120, 40); err != nil {
		t.Fatalf("ResizeTerminal: %v", err)
	}
	// PowerShell has no stty; the size it was given is the one a reattach reports, which
	// TestTerminalReattachAfterDisconnectAndOwnership covers.
	if err := dev.WriteTerminal(r.ctx, res.TerminalID, []byte(shellLine("stty size; printf 'HELLO\\\\n'; exit 5\n", "Write-Output 'HELLO'; exit 5\r"))); err != nil {
		t.Fatalf("WriteTerminal: %v", err)
	}
	waitUntil(t, "exited", func() bool { _, ok := log.exited(); return ok })

	out := log.output()
	if runtime.GOOS != "windows" && !strings.Contains(out, "40 120") {
		t.Fatalf("terminal output = %q, want the resized size", out)
	}
	if !strings.Contains(out, "HELLO") {
		t.Fatalf("terminal output = %q, want the printed line", out)
	}
	ev, _ := log.exited()
	if ev.ID != res.TerminalID || ev.ExitCode != 5 {
		t.Fatalf("exited = %+v, want id %s code 5", ev, res.TerminalID)
	}
	events := log.snapshot()
	if _, ok := events[len(events)-1].(protocol.TerminalExited); !ok {
		t.Fatalf("exited is not the last notification: %+v", events[len(events)-1])
	}
	for _, n := range events {
		if n.TerminalID() != res.TerminalID {
			t.Fatalf("notification for %q, want %q", n.TerminalID(), res.TerminalID)
		}
	}
	select {
	case ev := <-sessionEvents:
		t.Fatalf("terminal traffic surfaced as session.event %s", ev.Kind)
	default:
	}

	// An exited terminal is gone: closing it again or reattaching is not found.
	if err := dev.CloseTerminal(r.ctx, res.TerminalID); rpcErrorCode(err) != protocol.ErrCodeNotFound {
		t.Fatalf("CloseTerminal on exited terminal = %v, want not found", err)
	}
	if _, err := dev.OpenTerminal(r.ctx, protocol.TerminalOpenParams{TerminalID: res.TerminalID}); rpcErrorCode(err) != protocol.ErrCodeNotFound {
		t.Fatalf("reattach to exited terminal = %v, want not found", err)
	}
}

func TestTerminalOpenAllowedOnlyWherePermitted(t *testing.T) {
	r := newTerminalRig(t)
	open := func(c *rpcclient.Client, params protocol.TerminalOpenParams) error {
		res, err := c.OpenTerminal(r.ctx, params)
		if err == nil {
			_ = c.CloseTerminal(r.ctx, res.TerminalID)
		}
		return err
	}

	// The local admin is always allowed.
	if err := open(r.admin, protocol.TerminalOpenParams{CWD: t.TempDir()}); err != nil {
		t.Fatalf("admin OpenTerminal: %v", err)
	}

	// A paired device starts without the right, on every listener, and the gate comes before
	// the terminal is looked up.
	dev := r.dialDevice(t)
	if err := open(dev, protocol.TerminalOpenParams{CWD: t.TempDir()}); rpcErrorCode(err) != protocol.ErrCodeUnauthorized {
		t.Fatalf("device OpenTerminal = %v, want unauthorized", err)
	} else if !strings.Contains(err.Error(), "not allowed to open terminals") {
		t.Fatalf("unauthorized reason = %q", err.Error())
	}
	if _, err := dev.OpenTerminal(r.ctx, protocol.TerminalOpenParams{TerminalID: "term-nope"}); rpcErrorCode(err) != protocol.ErrCodeUnauthorized {
		t.Fatalf("device reattach while not allowed = %v, want unauthorized", err)
	}

	// A remote listener admits the device only once the admin enabled it for that device.
	cert, certFP := makeTestCert(t, time.Now(), time.Now().Add(time.Hour))
	remote := NewServer(r.eng, r.tokens, ServerOptions{LoopbackOnly: false})
	remoteURL, err := remote.StartTLS("127.0.0.1:0", cert)
	if err != nil {
		t.Fatalf("remote.StartTLS: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = remote.Close(ctx)
		cancel()
	})
	remoteDev, err := rpcclient.DialWithOptions(r.ctx, remoteURL, rpcclient.DialOptions{Token: r.devTok, CertFingerprint: certFP})
	if err != nil {
		t.Fatalf("dial remote device: %v", err)
	}
	t.Cleanup(func() { _ = remoteDev.Close() })
	if err := open(remoteDev, protocol.TerminalOpenParams{CWD: t.TempDir()}); rpcErrorCode(err) != protocol.ErrCodeUnauthorized {
		t.Fatalf("remote device OpenTerminal before enable = %v, want unauthorized", err)
	}

	r.allowTerminals(t, true)
	if err := open(dev, protocol.TerminalOpenParams{CWD: t.TempDir()}); err != nil {
		t.Fatalf("device OpenTerminal after enable: %v", err)
	}
	if err := open(remoteDev, protocol.TerminalOpenParams{CWD: t.TempDir()}); err != nil {
		t.Fatalf("remote device OpenTerminal after enable: %v", err)
	}
}

func TestCredentialTerminalSetIsAdminOnlyAndAppliesLive(t *testing.T) {
	r := newTerminalRig(t)
	dev := r.dialDevice(t)

	// Only the local admin may grant the right.
	if _, err := dev.SetCredentialTerminal(r.ctx, r.device.ID, true); rpcErrorCode(err) != protocol.ErrCodeUnauthorized {
		t.Fatalf("device SetCredentialTerminal = %v, want unauthorized", err)
	}

	// Granting is persisted and reported by the credential list and a fresh load.
	cred := r.allowTerminals(t, true)
	if cred.ID != r.device.ID || !cred.TerminalEnabled {
		t.Fatalf("SetCredentialTerminal result = %+v", cred)
	}
	listed, err := r.admin.ListTokens(r.ctx)
	if err != nil || len(listed) != 1 || !listed[0].TerminalEnabled {
		t.Fatalf("ListTokens = %+v, %v", listed, err)
	}
	stored, err := r.eng.Store().ListCredentials()
	if err != nil || len(stored) != 1 || !stored[0].TerminalEnabled {
		t.Fatalf("stored credentials = %+v, %v", stored, err)
	}
	fresh := NewTokenStore()
	if err := fresh.LoadFromStore(r.eng.Store()); err != nil {
		t.Fatalf("LoadFromStore: %v", err)
	}
	if !fresh.TerminalEnabled(r.device.ID) {
		t.Fatal("a token store loading the credentials did not see the right")
	}
	if _, err := r.admin.SetCredentialTerminal(r.ctx, "cred-nope", true); rpcErrorCode(err) != protocol.ErrCodeNotFound {
		t.Fatalf("SetCredentialTerminal on unknown credential = %v, want not found", err)
	}

	// The device's open connection is bound by the change without reconnecting.
	if _, err := dev.OpenTerminal(r.ctx, protocol.TerminalOpenParams{CWD: t.TempDir()}); err != nil {
		t.Fatalf("device OpenTerminal after enable: %v", err)
	}
	r.allowTerminals(t, false)
	if _, err := dev.OpenTerminal(r.ctx, protocol.TerminalOpenParams{CWD: t.TempDir()}); rpcErrorCode(err) != protocol.ErrCodeUnauthorized {
		t.Fatalf("device OpenTerminal after withdraw = %v, want unauthorized", err)
	}
}

func TestTerminalReattachAfterDisconnectAndOwnership(t *testing.T) {
	r := newTerminalRig(t)
	r.allowTerminals(t, true)
	first := r.dialDevice(t)
	firstLog := recordTerminal(first)
	res, err := first.OpenTerminal(r.ctx, protocol.TerminalOpenParams{CWD: t.TempDir(), Cols: 111, Rows: 33})
	if err != nil {
		t.Fatalf("OpenTerminal: %v", err)
	}
	waitUntil(t, "first output", func() bool { return firstLog.output() != "" })

	// A second connection of the device cannot take a terminal over while the first is attached.
	second := r.dialDevice(t)
	if _, err := second.OpenTerminal(r.ctx, protocol.TerminalOpenParams{TerminalID: res.TerminalID}); rpcErrorCode(err) != protocol.ErrCodeTerminalBusy {
		t.Fatalf("second connection reattach = %v, want busy", err)
	}
	// Another device does not find the terminal, even with the right to open its own.
	other, err := r.admin.CreateToken(r.ctx, "tablet")
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}
	if _, err := r.admin.SetCredentialTerminal(r.ctx, other.Credential.ID, true); err != nil {
		t.Fatalf("SetCredentialTerminal: %v", err)
	}
	otherDev, err := rpcclient.Dial(r.ctx, r.url, other.Token)
	if err != nil {
		t.Fatalf("dial other device: %v", err)
	}
	t.Cleanup(func() { _ = otherDev.Close() })
	if _, err := otherDev.OpenTerminal(r.ctx, protocol.TerminalOpenParams{TerminalID: res.TerminalID}); rpcErrorCode(err) != protocol.ErrCodeNotFound {
		t.Fatalf("other device reattach = %v, want not found", err)
	}
	if err := otherDev.WriteTerminal(r.ctx, res.TerminalID, []byte("echo hi\n")); rpcErrorCode(err) != protocol.ErrCodeNotFound {
		t.Fatalf("other device input = %v, want not found", err)
	}

	// The first connection drops: the terminal keeps running and the device reattaches with
	// its id, learning the size, and goes on from there.
	if err := first.Close(); err != nil {
		t.Fatalf("first.Close: %v", err)
	}
	secondLog := recordTerminal(second)
	var again protocol.TerminalOpenResult
	waitUntil(t, "reattach", func() bool {
		var err error
		again, err = second.OpenTerminal(r.ctx, protocol.TerminalOpenParams{TerminalID: res.TerminalID})
		return err == nil
	})
	if again.TerminalID != res.TerminalID || again.Cols != 111 || again.Rows != 33 {
		t.Fatalf("reattach result = %+v", again)
	}
	if err := second.WriteTerminal(r.ctx, res.TerminalID, []byte(shellLine("printf 'AFTER\\\\n'; exit 9\n", "Write-Output 'AFTER'; exit 9\r"))); err != nil {
		t.Fatalf("WriteTerminal after reattach: %v", err)
	}
	waitUntil(t, "exit on reattached connection", func() bool { _, ok := secondLog.exited(); return ok })
	if ev, _ := secondLog.exited(); ev.ExitCode != 9 || !strings.Contains(secondLog.output(), "AFTER") {
		t.Fatalf("reattached connection: exit %+v, output %q", ev, secondLog.output())
	}
}

// rawClient is a WebSocket client of the Engine that reads when a test says to, so a test
// can leave what the Engine sends unread the way a stalled view does.
type rawClient struct {
	t  *testing.T
	c  *websocket.Conn
	id int64
}

func dialRaw(t *testing.T, ctx context.Context, url, tok string) *rawClient {
	t.Helper()
	c, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + tok}}})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	c.SetReadLimit(rpcclient.MaxFrameBytes)
	t.Cleanup(func() { _ = c.CloseNow() })
	return &rawClient{t: t, c: c}
}

// call sends a request and returns its id.
func (r *rawClient) call(ctx context.Context, method string, params any) int64 {
	r.t.Helper()
	r.id++
	frame, _ := json.Marshal(protocol.RPCMessage{JSONRPC: protocol.JSONRPCVersion, ID: json.RawMessage(strconv.FormatInt(r.id, 10)), Method: method, Params: mustJSON(params)})
	if err := r.c.Write(ctx, websocket.MessageText, frame); err != nil {
		r.t.Fatalf("write %s: %v", method, err)
	}
	return r.id
}

// readUntil reads frames until pred holds for one, and returns every frame read. A frame
// that is a close ends the read with the error the test sees.
func (r *rawClient) readUntil(ctx context.Context, what string, pred func(protocol.RPCMessage) bool) []protocol.RPCMessage {
	r.t.Helper()
	var got []protocol.RPCMessage
	for {
		typ, data, err := r.c.Read(ctx)
		if err != nil {
			r.t.Fatalf("reading until %s: %v after %d frames", what, err, len(got))
		}
		if typ != websocket.MessageText {
			continue
		}
		var msg protocol.RPCMessage
		if json.Unmarshal(data, &msg) != nil {
			continue
		}
		got = append(got, msg)
		if pred(msg) {
			return got
		}
	}
}

func mustJSON(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func isReplyTo(id int64) func(protocol.RPCMessage) bool {
	return func(m protocol.RPCMessage) bool { return string(m.ID) == strconv.FormatInt(id, 10) }
}

func hasMethod(method string) func(protocol.RPCMessage) bool {
	return func(m protocol.RPCMessage) bool { return m.Method == method }
}

func either(preds ...func(protocol.RPCMessage) bool) func(protocol.RPCMessage) bool {
	return func(m protocol.RPCMessage) bool {
		for _, p := range preds {
			if p(m) {
				return true
			}
		}
		return false
	}
}

// outputHolding matches once the terminal's output so far holds text, over whatever frames
// it was split and whatever follows it in a frame: ConPTY's output is its rendering of the
// screen, framed by the renderer. The command that prints text must then not hold text
// itself, or the echo of it matches. One readUntil takes one of these: it keeps what it saw.
func outputHolding(text string) func(protocol.RPCMessage) bool {
	var sofar []byte
	return func(m protocol.RPCMessage) bool {
		if m.Method != protocol.MethodTerminalOutput {
			return false
		}
		sofar = append(sofar, outputOf(m).Data...)
		return bytes.Contains(sofar, []byte(text))
	}
}

func outputOf(m protocol.RPCMessage) protocol.TerminalOutput {
	var out protocol.TerminalOutput
	_ = json.Unmarshal(m.Params, &out)
	return out
}

// A shell's output that a client does not read fills that client's terminal queue and
// then its socket, as in any terminal; the control plane is a queue of its own, so a result
// and a session event for the same client are neither evicted as a slow consumer's nor
// lost, and arrive once the client reads again.
func TestTerminalOutputBacklogDoesNotEvictTheControlPlane(t *testing.T) {
	r := newTerminalRig(t)
	r.allowTerminals(t, true)
	dev := dialRaw(t, r.ctx, r.url, r.devTok)
	openID := dev.call(r.ctx, protocol.MethodTerminalOpen, protocol.TerminalOpenParams{CWD: t.TempDir()})
	var res protocol.TerminalOpenResult
	for _, m := range dev.readUntil(r.ctx, "terminal.open", isReplyTo(openID)) {
		if isReplyTo(openID)(m) {
			if err := json.Unmarshal(m.Result, &res); err != nil || res.TerminalID == "" {
				t.Fatalf("terminal.open result: %+v %v", res, err)
			}
		}
	}
	// Output for every buffer on the way to fill many times over: the Engine's terminal
	// queue, the socket's, and this client's, which does not read.
	flood := shellLine("yes\n", "while ($true) { Write-Output ('y' * 4000) }\r")
	dev.call(r.ctx, protocol.MethodTerminalInput, protocol.TerminalInputParams{TerminalID: res.TerminalID, Data: []byte(flood)})
	time.Sleep(killGrace / 2)

	// Meanwhile the Engine answers this client and tells it a session event.
	listID := dev.call(r.ctx, protocol.MethodSystemHello, protocol.HelloParams{ProtocolMajor: protocol.ProtocolMajor, ProtocolMinor: protocol.ProtocolMinor})
	ws, err := r.eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "term-test", RootPath: t.TempDir()})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	_ = ws
	sess, err := r.eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderCodex})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	sessID := sess.ID

	// Reading again: the result and the event arrive, and the connection was not closed.
	ctx, cancel := context.WithTimeout(r.ctx, 30*time.Second)
	defer cancel()
	var sawList, sawEvent bool
	for !(sawList && sawEvent) {
		for _, m := range dev.readUntil(ctx, "the hello and a session event", either(isReplyTo(listID), hasMethod(protocol.MethodSessionEvent))) {
			if isReplyTo(listID)(m) {
				if m.Error != nil {
					t.Fatalf("system.hello behind the terminal's backlog: %+v", m.Error)
				}
				sawList = true
			}
			if m.Method == protocol.MethodSessionEvent {
				var ev protocol.SessionEvent
				if json.Unmarshal(m.Params, &ev) == nil && ev.SessionID == sessID {
					sawEvent = true
				}
			}
		}
	}
	// The terminal is still going: its output kept coming, and it takes a resize.
	resizeID := dev.call(r.ctx, protocol.MethodTerminalResize, protocol.TerminalResizeParams{TerminalID: res.TerminalID, Cols: 120, Rows: 40})
	for _, m := range dev.readUntil(ctx, "terminal.resize behind the backlog", isReplyTo(resizeID)) {
		if isReplyTo(resizeID)(m) && m.Error != nil {
			t.Fatalf("terminal.resize behind the backlog: %+v", m.Error)
		}
	}
	closeID := dev.call(r.ctx, protocol.MethodTerminalClose, protocol.TerminalCloseParams{TerminalID: res.TerminalID})
	for _, m := range dev.readUntil(ctx, "terminal.close", isReplyTo(closeID)) {
		if isReplyTo(closeID)(m) && m.Error != nil {
			t.Fatalf("terminal.close: %+v", m.Error)
		}
	}
}

// Input to a shell that reads none of it is queued for that terminal and then refused; the
// connection's other requests are answered meanwhile, as fast as with no backlog.
func TestTerminalInputBacklogDoesNotBlockTheConnection(t *testing.T) {
	r := newTerminalRig(t)
	r.allowTerminals(t, true)
	dev := dialRaw(t, r.ctx, r.url, r.devTok)
	openID := dev.call(r.ctx, protocol.MethodTerminalOpen, protocol.TerminalOpenParams{CWD: t.TempDir()})
	var res protocol.TerminalOpenResult
	for _, m := range dev.readUntil(r.ctx, "terminal.open", isReplyTo(openID)) {
		if isReplyTo(openID)(m) {
			_ = json.Unmarshal(m.Result, &res)
		}
	}
	// A job that marks its own start and then reads none of what is typed until it is done.
	// What the job printed, not the echo of the command that prints it, is when the input
	// may start: typed before the shell is busy, it would be read as commands.
	dev.call(r.ctx, protocol.MethodTerminalInput, protocol.TerminalInputParams{TerminalID: res.TerminalID, Data: []byte(shellLine("sh -c 'printf \"AR%s\\n\" MED; sleep 30'\n", "Write-Output ('AR' + 'MED'); Start-Sleep 30\r"))})
	dev.readUntil(r.ctx, "the job started", outputHolding("ARMED"))

	// Every reply is read as it comes, so the client is no slow consumer of its own.
	replies := make(chan protocol.RPCMessage, 2048)
	go func() {
		for {
			typ, data, err := dev.c.Read(r.ctx)
			if err != nil {
				close(replies)
				return
			}
			if typ != websocket.MessageText {
				continue
			}
			var m protocol.RPCMessage
			if json.Unmarshal(data, &m) == nil && len(m.ID) > 0 {
				replies <- m
			}
		}
	}()
	// Lines short enough to sit whole in the pty's input buffer, as a script pasted into a
	// busy shell is: the pty takes what fits and blocks the rest, and that is what backs the
	// input up. A line longer than the buffer is dropped by the pty with a bell (IMAXBEL)
	// instead, which backs nothing up.
	block := bytes.Repeat([]byte("x\n"), 2048)
	// Sent in batches no larger than a connection's result queue, each answered before the
	// next: the Engine answers each input at once whether it queued or refused it.
	const batch, batches = 64, 16
	var refused, sent int
	for b := 0; b < batches; b++ {
		var ids []int64
		for i := 0; i < batch; i++ {
			ids = append(ids, dev.call(r.ctx, protocol.MethodTerminalInput, protocol.TerminalInputParams{TerminalID: res.TerminalID, Data: block}))
		}
		inputIDs := map[string]bool{}
		for _, id := range ids {
			inputIDs[strconv.FormatInt(id, 10)] = true
		}
		answered := 0
		for answered < batch {
			select {
			case m, ok := <-replies:
				if !ok {
					t.Fatalf("the connection ended with %d inputs unanswered; a terminal's input backlog closed it", batch-answered)
				}
				if !inputIDs[string(m.ID)] {
					continue
				}
				answered++
				sent++
				if m.Error != nil {
					if rpcErrorCode(m.Error) != protocol.ErrCodeTerminalInput {
						t.Fatalf("an input behind the backlog was refused as %+v, want ErrCodeTerminalInput", m.Error)
					}
					refused++
				}
			case <-time.After(30 * time.Second):
				t.Fatalf("%d of batch %d inputs answered", answered, b)
			}
		}
		// A request behind the backlog is answered without waiting for the shell to read.
		if b == batches-1 {
			helloID := dev.call(r.ctx, protocol.MethodSystemHello, protocol.HelloParams{ProtocolMajor: protocol.ProtocolMajor, ProtocolMinor: protocol.ProtocolMinor})
			started := time.Now()
			for {
				select {
				case m, ok := <-replies:
					if !ok {
						t.Fatalf("the connection ended before the hello was answered; a terminal's input backlog closed it")
					}
					if string(m.ID) != strconv.FormatInt(helloID, 10) {
						continue
					}
					if m.Error != nil {
						t.Fatalf("system.hello behind the input backlog: %+v", m.Error)
					}
					if took := time.Since(started); took >= killGrace {
						t.Fatalf("system.hello took %v behind a terminal.input backlog", took)
					}
				}
				break
			}
		}
	}
	// Past the pty's buffer and the queue, input is refused rather than kept.
	if refused == 0 {
		t.Fatalf("none of %d blocks of input to a shell reading none was refused; the queue holds %d", sent, 256)
	}
}

// shellLine is a line for the shell a hosted terminal runs on this OS.
func shellLine(posix, pwsh string) string {
	if runtime.GOOS == "windows" {
		return pwsh
	}
	return posix
}

// A shell that ignores the hangup is killed after the grace, and terminal.close waits for
// that; the connection's other requests do not.
func TestTerminalCloseOfAHungShellDoesNotBlockTheConnection(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PowerShell has no SIGHUP to ignore")
	}
	r := newTerminalRig(t)
	r.allowTerminals(t, true)
	dev := dialRaw(t, r.ctx, r.url, r.devTok)
	openID := dev.call(r.ctx, protocol.MethodTerminalOpen, protocol.TerminalOpenParams{CWD: t.TempDir()})
	var res protocol.TerminalOpenResult
	for _, m := range dev.readUntil(r.ctx, "terminal.open", isReplyTo(openID)) {
		if isReplyTo(openID)(m) {
			_ = json.Unmarshal(m.Result, &res)
		}
	}
	dev.call(r.ctx, protocol.MethodTerminalInput, protocol.TerminalInputParams{TerminalID: res.TerminalID, Data: []byte("trap '' HUP; printf \"AR%s\\n\" MED; sleep 30\n")})
	// The shell ran the trap: what it printed, not the echo of the command that prints it.
	dev.readUntil(r.ctx, "the shell armed", outputHolding("ARMED"))
	time.Sleep(100 * time.Millisecond)
	closeID := dev.call(r.ctx, protocol.MethodTerminalClose, protocol.TerminalCloseParams{TerminalID: res.TerminalID})
	listID := dev.call(r.ctx, protocol.MethodSystemHello, protocol.HelloParams{ProtocolMajor: protocol.ProtocolMajor, ProtocolMinor: protocol.ProtocolMinor})
	started := time.Now()
	var sawList, sawClose, sawExit bool
	ctx, cancel := context.WithTimeout(r.ctx, 20*time.Second)
	defer cancel()
	// The exit reaches the connection before or after the close's result, whichever the
	// write loop takes first; the hello is answered while the close waits.
	for !(sawList && sawClose && sawExit) {
		frames := dev.readUntil(ctx, "the close, the hello and the exit", either(isReplyTo(closeID), isReplyTo(listID), hasMethod(protocol.MethodTerminalExited)))
		for _, m := range frames {
			switch {
			case hasMethod(protocol.MethodTerminalExited)(m):
				sawExit = true
			case isReplyTo(listID)(m):
				if m.Error != nil {
					t.Fatalf("system.hello while a close waits: %+v", m.Error)
				}
				if took := time.Since(started); took >= killGrace {
					t.Fatalf("system.hello took %v behind a terminal.close waiting for the kill grace", took)
				}
				sawList = true
			case isReplyTo(closeID)(m):
				if m.Error != nil {
					t.Fatalf("terminal.close: %+v", m.Error)
				}
				if took := time.Since(started); took < killGrace {
					t.Fatalf("terminal.close returned after %v, before the hung shell was killed at %v", took, killGrace)
				}
				sawClose = true
			}
		}
	}
	if !sawExit {
		t.Fatal("the hung shell's exit was not reported")
	}
}

// Revoking a device's credential ends its connection and, with its access, the shells it
// had open on the Engine at once rather than at the idle timeout; another device's shell is
// left to it. The revoked device learns the connection ended, which is what ends a terminal
// it had there for it.
func TestRevokingACredentialClosesItsTerminals(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PowerShell has no SIGHUP to trap")
	}
	r := newTerminalRig(t)
	r.allowTerminals(t, true)
	dev := dialRaw(t, r.ctx, r.url, r.devTok)
	// The shell leaves a mark when it is hung up, and one when it is killed; a shell that
	// ignores the hangup is ended by the kill, within the grace.
	dir := t.TempDir()
	openID := dev.call(r.ctx, protocol.MethodTerminalOpen, protocol.TerminalOpenParams{CWD: dir})
	var res protocol.TerminalOpenResult
	for _, m := range dev.readUntil(r.ctx, "terminal.open", isReplyTo(openID)) {
		if isReplyTo(openID)(m) {
			_ = json.Unmarshal(m.Result, &res)
		}
	}
	dev.call(r.ctx, protocol.MethodTerminalInput, protocol.TerminalInputParams{TerminalID: res.TerminalID, Data: []byte("trap 'echo HUPPED' HUP; printf \"AR%s\\n\" MED; while true; do sleep 1; done\n")})
	// The shell ran the trap: what it printed, not the echo of the command that prints it.
	dev.readUntil(r.ctx, "the shell armed", outputHolding("ARMED"))
	time.Sleep(100 * time.Millisecond)

	// Another device's shell, which the revocation must leave alone.
	other, err := r.admin.CreateToken(r.ctx, "tablet")
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}
	if _, err := r.admin.SetCredentialTerminal(r.ctx, other.Credential.ID, true); err != nil {
		t.Fatalf("SetCredentialTerminal: %v", err)
	}
	otherDev, err := rpcclient.Dial(r.ctx, r.url, other.Token)
	if err != nil {
		t.Fatalf("dial other device: %v", err)
	}
	t.Cleanup(func() { _ = otherDev.Close() })
	otherLog := recordTerminal(otherDev)
	otherOpen, err := otherDev.OpenTerminal(r.ctx, protocol.TerminalOpenParams{CWD: t.TempDir()})
	if err != nil {
		t.Fatalf("other device OpenTerminal: %v", err)
	}
	waitUntil(t, "the other device's shell", func() bool { return otherLog.output() != "" })

	// The revoked device's connection ends with the revocation, which is how a terminal it
	// had there ends for it. Drain any in-flight frames already queued before the close
	// (such as the terminal.input reply or split output bytes after ARMED) until Read fails.
	closed := make(chan error, 1)
	go func() {
		for {
			_, _, err := dev.c.Read(r.ctx)
			if err != nil {
				closed <- err
				return
			}
		}
	}()
	started := time.Now()
	if err := r.admin.RevokeToken(r.ctx, r.device.ID); err != nil {
		t.Fatalf("RevokeToken: %v", err)
	}
	select {
	case err := <-closed:
		if r.ctx.Err() != nil {
			t.Fatalf("test context ended before revoked connection closed: %v", err)
		}
	case <-time.After(killGrace):
		t.Fatal("the revoked device's connection was not closed")
	}
	// Its shell is ended with its access, within the kill grace, not left to the idle timeout.
	waitUntil(t, "the revoked device's terminal to leave the Engine", func() bool {
		_, err := otherDev.OpenTerminal(r.ctx, protocol.TerminalOpenParams{TerminalID: res.TerminalID})
		return rpcErrorCode(err) == protocol.ErrCodeNotFound
	})
	if took := time.Since(started); took >= killGrace+5*time.Second {
		t.Fatalf("the revoked device's shell was ended %v after the revocation", took)
	}
	// The other device's terminal goes on.
	if err := otherDev.WriteTerminal(r.ctx, otherOpen.TerminalID, []byte("printf 'OTHER-ALIVE\\n'")); err != nil {
		t.Fatalf("the other device's terminal was closed by the revocation: %v", err)
	}
	waitUntil(t, "the other device's shell still going", func() bool { return strings.Contains(otherLog.output(), "OTHER-ALIVE") })
}
