package client_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/engine"
	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/transport"
	"github.com/coder/websocket"
)

// terminalRig is an Engine on a loopback server whose one device credential may or may not
// open terminals, and a client.EngineClient connected to it as a remote host.
type terminalRig struct {
	ctx      context.Context
	ec       *client.EngineClient // the paired device
	hostID   string
	deviceID string // the device's credential, among those the admin lists
	tokens   *transport.TokenStore
	url      string
}

// readUntilCount reads the terminal until want has appeared n times, as the echo of a
// command that prints it counts as one, and returns everything read.
func readUntilCount(t *testing.T, tc client.TerminalConn, want string, n int) string {
	t.Helper()
	var b strings.Builder
	buf := make([]byte, 4096)
	deadline := time.Now().Add(30 * time.Second)
	for strings.Count(b.String(), want) < n {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %d of %q in the terminal's output %q", n, want, b.String())
		}
		k, err := tc.Read(buf)
		b.Write(buf[:k])
		if err != nil {
			t.Fatalf("the terminal ended (%v) before %d of %q; output %q", err, n, want, b.String())
		}
	}
	return b.String()
}

// shellScript is a command line for the shell the Engine hosts on this OS: the POSIX shell's
// the rig asks for with SHELL, or PowerShell's on Windows, where SHELL is not a shell.
func shellScript(posix, pwsh string) string {
	if runtime.GOOS == "windows" {
		return pwsh
	}
	return posix
}

// promptMark is what the hosted shell's prompt ends with once it is up.
func promptMark() string {
	return shellScript("$", ">")
}

// newTerminalRig is newTerminalRigWithHostShell with the test's POSIX shell, so what a test
// asks of the shell is the same on every Unix host whatever the user's own shell is.
func newTerminalRig(t *testing.T, terminalEnabled bool) *terminalRig {
	t.Helper()
	t.Setenv("SHELL", "/bin/sh")
	return newTerminalRigWithHostShell(t, terminalEnabled)
}

// newTerminalRigWithHostShell is an Engine on a loopback server whose one device credential
// may or may not open terminals, and a client.EngineClient connected to it as a remote host.
// Its terminals run the shell the Engine finds by itself: the user's SHELL, else the
// platform's default, or PowerShell on Windows.
func newTerminalRigWithHostShell(t *testing.T, terminalEnabled bool) *terminalRig {
	t.Helper()
	eng, err := engine.Open(engine.Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{&fakeAdapter{}}})
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	devTok, _ := transport.GenerateToken()
	digest := transport.HashToken(devTok)
	// Paired the way the admin's pairing code pairs a device: the credential is in the
	// Engine's store, which the device list reads, and in the tokens that admit it.
	cred, err := eng.Store().CreateCredential("desktop", hex.EncodeToString(digest[:]))
	if err != nil {
		t.Fatalf("CreateCredential: %v", err)
	}
	tokens := transport.NewTokenStore()
	tokens.AddCredential(cred.ID, "desktop", digest, terminalEnabled)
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
	t.Cleanup(cancel)
	ec := client.NewEngineClient(client.EngineClientOptions{DeltaCoalesce: -1})
	t.Cleanup(func() { _ = ec.Close() })
	ec.AddHost(client.HostConfig{ID: "nas", Name: "nas", Kind: client.HostRemote, URL: wsURL, Token: devTok})
	if err := ec.ConnectHost(ctx, "nas"); err != nil {
		t.Fatalf("ConnectHost: %v", err)
	}
	return &terminalRig{ctx: ctx, ec: ec, hostID: "nas", deviceID: cred.ID, tokens: tokens, url: wsURL}
}

// admin connects to the rig's Engine as its local admin, the desktop on the Engine's own
// machine, which manages the paired devices.
func (r *terminalRig) admin(t *testing.T) *client.EngineClient {
	t.Helper()
	tok, _ := transport.GenerateToken()
	r.tokens.AddLocalOnlyToken("admin", tok)
	admin := client.NewEngineClient(client.EngineClientOptions{DeltaCoalesce: -1})
	t.Cleanup(func() { _ = admin.Close() })
	admin.AddHost(client.HostConfig{ID: "mac", Name: "mac", Kind: client.HostLocal, URL: r.url, Token: tok})
	if err := admin.ConnectHost(r.ctx, "mac"); err != nil {
		t.Fatalf("ConnectHost: %v", err)
	}
	return admin
}

func (r *terminalRig) open(t *testing.T, dir string) client.TerminalConn {
	t.Helper()
	tc, err := r.ec.OpenTerminal(r.ctx, r.hostID, "", dir)
	if err != nil {
		t.Fatalf("OpenTerminal: %v", err)
	}
	return tc
}

// readUntil reads the terminal until want is in what it wrote, and returns everything read.
func readUntil(t *testing.T, tc client.TerminalConn, want string) string {
	t.Helper()
	var b strings.Builder
	buf := make([]byte, 4096)
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(b.String(), want) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %q in the terminal's output %q", want, b.String())
		}
		n, err := tc.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			t.Fatalf("the terminal ended (%v) before %q; output %q", err, want, b.String())
		}
	}
	return b.String()
}

// readFirst is the terminal's first Read, failed once nothing came for a while: a terminal
// left with nothing to read blocks its reader for good.
func readFirst(t *testing.T, tc client.TerminalConn) (string, error) {
	t.Helper()
	type first struct {
		data string
		err  error
	}
	got := make(chan first, 1)
	go func() {
		buf := make([]byte, 4096)
		n, err := tc.Read(buf)
		got <- first{string(buf[:n]), err}
	}()
	select {
	case f := <-got:
		return f.data, f.err
	case <-time.After(10 * time.Second):
		t.Fatalf("nothing to read from the terminal for 10s")
		return "", nil
	}
}

// readN reads n bytes of the terminal's output.
func readN(t *testing.T, tc client.TerminalConn, n int) string {
	t.Helper()
	buf := make([]byte, n)
	var got []byte
	deadline := time.Now().Add(10 * time.Second)
	for len(got) < n {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %d of %d bytes", len(got), n)
		}
		k, err := tc.Read(buf[:min(n-len(got), len(buf))])
		got = append(got, buf[:k]...)
		if err != nil {
			t.Fatalf("the terminal ended (%v) after %d of %d bytes", err, len(got), n)
		}
	}
	return string(got)
}

// readToEnd drains the terminal until Read reports how it ended.
func readToEnd(t *testing.T, tc client.TerminalConn) error {
	t.Helper()
	buf := make([]byte, 4096)
	for {
		_, err := tc.Read(buf)
		if err != nil {
			return err
		}
	}
}

// A desktop on a remote Engine opens a terminal there, in the directory it asked for, and
// drives it: the size it sets is the shell's, what it writes is the shell's input, and the
// exit the Engine reports is the one the desktop sees, after the last output.
func TestEngineClientHostedTerminalRoundTrip(t *testing.T) {
	r := newTerminalRig(t, true)
	dir := t.TempDir()
	tc := r.open(t, dir)
	if err := tc.Resize(120, 40); err != nil {
		t.Fatalf("Resize: %v", err)
	}
	// Split in the command line, so the shell's echo of it does not count as the output.
	// PowerShell has no stty: its size is the one a reattach reports, and it is asked for
	// its directory only.
	line := shellScript("pwd; stty size; printf 'ENGINE-%s' 'OUT\\n'\r", "pwd; Write-Output ('ENGINE-' + 'OUT')\r")
	if _, err := tc.Write([]byte(line)); err != nil {
		t.Fatalf("Write: %v", err)
	}
	out := readUntil(t, tc, "ENGINE-OUT")
	if runtime.GOOS != "windows" && !strings.Contains(out, "40 120") {
		t.Fatalf("the terminal did not take the size set: %q", out)
	}
	wantDir := dir
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		wantDir = resolved
	}
	if !strings.Contains(out, wantDir) {
		t.Fatalf("the terminal did not start in %s: %q", wantDir, out)
	}
	if _, err := tc.Write([]byte("exit 3\r")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := readToEnd(t, tc); err != io.EOF {
		t.Fatalf("Read after the exit = %v, want EOF", err)
	}
	if tc.ExitCode() != 3 || tc.Err() != nil {
		t.Fatalf("exit = %d, %v; want code 3 from the shell", tc.ExitCode(), tc.Err())
	}
	if _, err := tc.Write([]byte("x")); err == nil {
		t.Fatal("Write after the exit succeeded")
	}
}

// Closing the terminal is closing the window: the shell is hung up on the Engine, and the
// desktop's terminal ends without waiting for an exit.
func TestEngineClientHostedTerminalCloseEndsShell(t *testing.T) {
	r := newTerminalRig(t, true)
	tc := r.open(t, t.TempDir())
	readUntil(t, tc, promptMark())
	if err := tc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := readToEnd(t, tc); err != io.EOF {
		t.Fatalf("Read after Close = %v, want EOF", err)
	}
	if tc.Err() != nil {
		t.Fatalf("a closed terminal reports %v", tc.Err())
	}
	if _, err := tc.Write([]byte("x")); err == nil {
		t.Fatal("Write after Close succeeded")
	}
}

// Over the whole path, desktop to Engine, the terminal that opens is the user's own shell
// started as a login shell, with whatever SHELL this host gives the user: the Engine is not
// told which to run. Each shell says whether it is a login shell in its own words.
func TestEngineClientHostedTerminalIsTheUsersShellAsALoginShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PowerShell has no login shells; its hosting is covered by the other tests")
	}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/zsh"
		if runtime.GOOS == "linux" {
			shell = "/bin/sh"
		}
	}
	probe, known := map[string]string{
		"bash": "shopt -q login_shell && echo LOGIN-YES",
		"zsh":  "[[ -o login ]] && echo LOGIN-YES",
		"sh":   "shopt -q login_shell 2>/dev/null && echo LOGIN-YES",
	}[filepath.Base(shell)]
	if !known {
		t.Skipf("the user's shell %s has no way to say whether it is a login shell", shell)
	}
	r := newTerminalRigWithHostShell(t, true)
	tc := r.open(t, t.TempDir())
	if _, err := tc.Write([]byte(probe + "\r")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	// The echo of the command is one LOGIN-YES; the shell's own word is the second, once it
	// has started, which a login shell does through its startup files first.
	out := readUntilCount(t, tc, "LOGIN-YES", 2)
	if strings.Contains(out, "bad option") {
		t.Fatalf("%s refused its arguments; output %q", shell, out)
	}
	if _, err := tc.Write([]byte("exit 0\r")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := readToEnd(t, tc); err != io.EOF || tc.ExitCode() != 0 {
		t.Fatalf("ended with %v, code %d; want EOF and code 0", err, tc.ExitCode())
	}
}

// A device the Engine's admin has not allowed hears why, in the Engine's words, and its
// host goes on connected.
func TestEngineClientHostedTerminalRefusedWithoutDeviceRight(t *testing.T) {
	r := newTerminalRig(t, false)
	tc, err := r.ec.OpenTerminal(r.ctx, r.hostID, "", t.TempDir())
	if tc != nil || err == nil || !strings.Contains(err.Error(), "not allowed to open terminals") {
		t.Fatalf("OpenTerminal without the right = %+v, %v", tc, err)
	}
	for _, h := range r.ec.Hosts() {
		if h.ID == r.hostID && h.ConnState != client.ConnConnected {
			t.Fatalf("host state after a refused open = %v", h.ConnState)
		}
	}
	if _, err := r.ec.OpenTerminal(r.ctx, "nope", "", ""); !errors.Is(err, client.ErrHostNotFound) {
		t.Fatalf("OpenTerminal on an unknown host = %v", err)
	}
}

// The device list shows a paired device without the right, and the local admin's grant
// reaches the connected device at once: the open its refusal turned away succeeds after it,
// and a withdrawal turns the next one away while the terminal already open goes on.
func TestEngineClientPairedCredentialTerminalGrantAppliesLive(t *testing.T) {
	r := newTerminalRig(t, false)
	admin := r.admin(t)
	ctx := r.ctx
	creds, err := admin.ListPairedCredentials(ctx, "mac")
	if err != nil || len(creds) != 1 || creds[0].ID != r.deviceID || creds[0].TerminalEnabled {
		t.Fatalf("a new device's credentials = %+v, %v; want %s without the terminal right", creds, err, r.deviceID)
	}
	if _, err := r.ec.OpenTerminal(ctx, r.hostID, "", t.TempDir()); err == nil || !strings.Contains(err.Error(), "not allowed to open terminals") {
		t.Fatalf("OpenTerminal before the grant = %v", err)
	}

	cred, err := admin.SetPairedCredentialTerminal(ctx, "mac", r.deviceID, true)
	if err != nil || cred.ID != r.deviceID || !cred.TerminalEnabled {
		t.Fatalf("SetPairedCredentialTerminal(true) = %+v, %v; want %s with the right", cred, err, r.deviceID)
	}
	if creds, err = admin.ListPairedCredentials(ctx, "mac"); err != nil || len(creds) != 1 || !creds[0].TerminalEnabled {
		t.Fatalf("the device list after the grant = %+v, %v", creds, err)
	}
	tc := r.open(t, t.TempDir())
	readUntil(t, tc, promptMark())

	if cred, err = admin.SetPairedCredentialTerminal(ctx, "mac", r.deviceID, false); err != nil || cred.TerminalEnabled {
		t.Fatalf("SetPairedCredentialTerminal(false) = %+v, %v; want the right withdrawn", cred, err)
	}
	if _, err := r.ec.OpenTerminal(ctx, r.hostID, "", t.TempDir()); err == nil || !strings.Contains(err.Error(), "not allowed to open terminals") {
		t.Fatalf("OpenTerminal after the withdrawal = %v", err)
	}
	// The right gates opening; the shell the device already has goes on.
	if _, err := tc.Write([]byte(shellScript("printf 'STILL-%s' 'OPEN\\n'\r", "Write-Output 'STILL-OPEN'\r"))); err != nil {
		t.Fatalf("Write to the open terminal after the withdrawal: %v", err)
	}
	readUntil(t, tc, "STILL-OPEN")

	if _, err := admin.SetPairedCredentialTerminal(ctx, "mac", "nope", true); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("granting an unknown device = %v", err)
	}
	if _, err := r.ec.SetPairedCredentialTerminal(ctx, r.hostID, "dev-1", true); err == nil {
		t.Fatal("a remote host was let manage devices")
	}
}

// The shell outlives the connection that opened it, but the terminal of a connection that
// ended is over for the desktop: it says the connection was lost, not that the shell exited.
func TestEngineClientHostedTerminalEndsWhenConnectionDrops(t *testing.T) {
	r := newTerminalRig(t, true)
	tc := r.open(t, t.TempDir())
	readUntil(t, tc, promptMark())
	// A reconnect replaces the connection the terminal was opened on.
	if err := r.ec.ReconnectHost(r.ctx, r.hostID); err != nil {
		t.Fatalf("ReconnectHost: %v", err)
	}
	err := readToEnd(t, tc)
	if !errors.Is(err, client.ErrTerminalDropped) || !errors.Is(tc.Err(), client.ErrTerminalDropped) {
		t.Fatalf("after the connection dropped: Read = %v, Err = %v; want client.ErrTerminalDropped", err, tc.Err())
	}
	if tc.ExitCode() != 0 {
		t.Fatalf("a dropped terminal reports exit code %d", tc.ExitCode())
	}
	readUntil(t, r.open(t, t.TempDir()), promptMark())
}

// fakeTerminalServer answers the handshake of an Engine, records every frame, and lets a
// test decide what it sends around a method's reply.
type fakeTerminalServer struct {
	mu               sync.Mutex
	seen             []protocol.RPCMessage
	reply            func(method string) (result json.RawMessage, before, after []protocol.RPCMessage)
	pauseAfterBefore time.Duration
}

var fakeEngineReplies = map[string]string{
	protocol.MethodSystemHello:     `{"engine_id":"fake-engine","hostname":"fake","os":"linux","arch":"amd64","path_separator":"/","providers":[]}`,
	protocol.MethodWorkspaceList:   `{"workspaces":[]}`,
	protocol.MethodSessionList:     `{"sessions":[]}`,
	protocol.MethodOrganizationGet: `{}`,
}

func init() {
	fakeEngineReplies[protocol.MethodSystemHello] = fmt.Sprintf(
		`{"engine_id":"fake-engine","hostname":"fake","os":"linux","arch":"amd64","path_separator":"/","protocol_major":%d,"protocol_minor":%d,"providers":[]}`,
		protocol.ProtocolMajor, protocol.ProtocolMinor)
}

func (f *fakeTerminalServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	ctx := r.Context()
	write := func(m protocol.RPCMessage) bool {
		b, _ := json.Marshal(m)
		return c.Write(ctx, websocket.MessageText, b) == nil
	}
	for {
		_, raw, err := c.Read(ctx)
		if err != nil {
			return
		}
		var req protocol.RPCMessage
		if json.Unmarshal(raw, &req) != nil {
			continue
		}
		f.mu.Lock()
		f.seen = append(f.seen, req)
		f.mu.Unlock()
		result, before, after := f.reply(req.Method)
		for _, m := range before {
			if !write(m) {
				return
			}
		}
		if f.pauseAfterBefore > 0 {
			time.Sleep(f.pauseAfterBefore)
		}
		if result != nil {
			if !write(protocol.RPCMessage{JSONRPC: protocol.JSONRPCVersion, ID: req.ID, Result: result}) {
				return
			}
		}
		for _, m := range after {
			if !write(m) {
				return
			}
		}
	}
}

func (f *fakeTerminalServer) calls(method string) []protocol.RPCMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []protocol.RPCMessage
	for _, m := range f.seen {
		if m.Method == method {
			out = append(out, m)
		}
	}
	return out
}

func (f *fakeTerminalServer) notify(method string, params string) protocol.RPCMessage {
	return protocol.RPCMessage{JSONRPC: protocol.JSONRPCVersion, Method: method, Params: json.RawMessage(params)}
}

// connectFakeTerminalServer connects an client.EngineClient to f as a remote host, and returns the
// host's id.
func connectFakeTerminalServer(t *testing.T, f *fakeTerminalServer) (*client.EngineClient, string) {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	ec := client.NewEngineClient(client.EngineClientOptions{DeltaCoalesce: -1})
	t.Cleanup(func() { _ = ec.Close() })
	ec.AddHost(client.HostConfig{ID: "nas", Kind: client.HostRemote, URL: "ws" + strings.TrimPrefix(srv.URL, "http")})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := ec.ConnectHost(ctx, "nas"); err != nil {
		t.Fatalf("ConnectHost: %v", err)
	}
	return ec, "nas"
}

// terminalReplies is the fake Engine's answer to every method a terminal on it needs.
func terminalReplies(method string) (json.RawMessage, []protocol.RPCMessage, []protocol.RPCMessage) {
	switch method {
	case protocol.MethodTerminalOpen:
		return json.RawMessage(`{"terminal_id":"term-a","cols":80,"rows":24}`), nil, nil
	case protocol.MethodTerminalInput, protocol.MethodTerminalResize, protocol.MethodTerminalClose:
		return json.RawMessage(`{}`), nil, nil
	case protocol.MethodRepository:
		return json.RawMessage(`{"git_state":"ready"}`), nil, nil
	}
	if r, ok := fakeEngineReplies[method]; ok {
		return json.RawMessage(r), nil, nil
	}
	return nil, nil, nil
}

// The Engine starts the shell before it answers terminal.open, so the shell's first output
// can reach the client ahead of the reply that names the terminal. That output is shown in
// order, and the frames the desktop sends are the Engine's contract.
func TestEngineClientHostedTerminalKeepsOutputThatOutranTheOpen(t *testing.T) {
	var f *fakeTerminalServer
	f = &fakeTerminalServer{reply: func(method string) (json.RawMessage, []protocol.RPCMessage, []protocol.RPCMessage) {
		result, _, _ := terminalReplies(method)
		if method == protocol.MethodTerminalOpen {
			return result, []protocol.RPCMessage{
				f.notify(protocol.MethodTerminalOutput, `{"terminal_id":"term-early","data":"b3RoZXI="}`),
				f.notify(protocol.MethodTerminalOutput, `{"terminal_id":"term-a","data":"Zmlyc3Q="}`),
				f.notify(protocol.MethodTerminalOutput, `{"terminal_id":"term-a","data":"c2Vjb25k"}`),
			}, nil
		}
		return result, nil, nil
	}}
	ec, hostID := connectFakeTerminalServer(t, f)
	tc, err := ec.OpenTerminal(context.Background(), hostID, "sess-1", "/work")
	if err != nil {
		t.Fatalf("OpenTerminal: %v", err)
	}
	if got := readUntil(t, tc, "second"); got != "firstsecond" {
		t.Fatalf("output = %q, want only term-a's, in order", got)
	}
	if calls := f.calls(protocol.MethodTerminalOpen); len(calls) != 1 || string(calls[0].Params) != `{"cwd":"/work","session_id":"sess-1"}` {
		t.Fatalf("terminal.open frames = %+v", calls)
	}
	if _, err := tc.Write([]byte("ls\r")); err != nil {
		t.Fatal(err)
	}
	if err := tc.Resize(132, 43); err != nil {
		t.Fatal(err)
	}
	if err := tc.Close(); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		protocol.MethodTerminalInput:  `{"data":"bHMN","terminal_id":"term-a"}`,
		protocol.MethodTerminalResize: `{"cols":132,"rows":43,"terminal_id":"term-a"}`,
		protocol.MethodTerminalClose:  `{"terminal_id":"term-a"}`,
	}
	for method, params := range want {
		if calls := f.calls(method); len(calls) != 1 || string(calls[0].Params) != params {
			t.Fatalf("%s frames = %+v, want params %s", method, calls, params)
		}
	}
	if err := readToEnd(t, tc); err != io.EOF {
		t.Fatalf("Read after Close = %v", err)
	}
}

// Output that overruns before terminal.open's reply ends that terminal and closes it on
// the Engine, instead of leaving a shell producing output after the client gave up.
func TestEngineClientHostedTerminalEarlyOverrunClosesEngineTerminal(t *testing.T) {
	const chunk = 32 * 1024
	var f *fakeTerminalServer
	f = &fakeTerminalServer{pauseAfterBefore: 250 * time.Millisecond, reply: func(method string) (json.RawMessage, []protocol.RPCMessage, []protocol.RPCMessage) {
		result, _, _ := terminalReplies(method)
		if method == protocol.MethodTerminalOpen {
			return json.RawMessage(`{"terminal_id":"term-a","cols":80,"rows":24}`), outputChunks("term-a", bytes.Repeat([]byte("x"), chunk), 129), nil
		}
		return result, nil, nil
	}}
	ec, hostID := connectFakeTerminalServer(t, f)
	tc, err := ec.OpenTerminal(context.Background(), hostID, "", "")
	if err != nil {
		t.Fatalf("OpenTerminal: %v", err)
	}
	if got, err := readFirst(t, tc); got != "" || !errors.Is(err, client.ErrTerminalOverrun) {
		t.Fatalf("early overrun first Read = (%q, %v), want (\"\", client.ErrTerminalOverrun)", got, err)
	}
	waitForCalls(t, f, protocol.MethodTerminalClose, 1)
	if got := string(f.calls(protocol.MethodTerminalClose)[0].Params); got != `{"terminal_id":"term-a"}` {
		t.Fatalf("terminal.close params = %s, want term-a", got)
	}
}

// An overrun from an old terminal ID must not poison the terminal opened next. Early
// output is tracked per ID until the open reply names the current terminal.
func TestEngineClientHostedTerminalEarlyOverrunIsolatedByID(t *testing.T) {
	const chunk = 32 * 1024
	var f *fakeTerminalServer
	f = &fakeTerminalServer{pauseAfterBefore: 250 * time.Millisecond, reply: func(method string) (json.RawMessage, []protocol.RPCMessage, []protocol.RPCMessage) {
		result, _, _ := terminalReplies(method)
		if method == protocol.MethodTerminalOpen {
			before := outputChunks("term-old", bytes.Repeat([]byte("x"), chunk), 129)
			before = append(before, f.notify(protocol.MethodTerminalOutput, `{"terminal_id":"term-a","data":"b2s="}`))
			return json.RawMessage(`{"terminal_id":"term-a","cols":80,"rows":24}`), before, nil
		}
		return result, nil, nil
	}}
	ec, hostID := connectFakeTerminalServer(t, f)
	tc, err := ec.OpenTerminal(context.Background(), hostID, "", "")
	if err != nil {
		t.Fatalf("OpenTerminal: %v", err)
	}
	if got := readUntil(t, tc, "ok"); got != "ok" {
		t.Fatalf("current terminal output = %q, want ok", got)
	}
	if err := tc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if tc.Err() != nil {
		t.Fatalf("current terminal was poisoned by old output: %v", tc.Err())
	}
}

// Stale IDs may fill the bounded early cache while a new open is in flight, but they must
// be evicted instead of causing the current terminal ID to be marked overrun.
func TestEngineClientHostedTerminalEarlyBudgetDoesNotPoisonCurrentID(t *testing.T) {
	const staleIDs, staleEntries = 16, 256
	var f *fakeTerminalServer
	f = &fakeTerminalServer{pauseAfterBefore: 250 * time.Millisecond, reply: func(method string) (json.RawMessage, []protocol.RPCMessage, []protocol.RPCMessage) {
		result, _, _ := terminalReplies(method)
		if method == protocol.MethodTerminalOpen {
			before := make([]protocol.RPCMessage, 0, staleEntries+1)
			for i := 0; i < staleIDs; i++ {
				for j := 0; j < staleEntries/staleIDs; j++ {
					before = append(before, f.notify(protocol.MethodTerminalOutput,
						fmt.Sprintf(`{"terminal_id":"stale-%d","data":""}`, i)))
				}
			}
			before = append(before, f.notify(protocol.MethodTerminalOutput, `{"terminal_id":"term-a","data":"b2s="}`))
			return json.RawMessage(`{"terminal_id":"term-a","cols":80,"rows":24}`), before, nil
		}
		return result, nil, nil
	}}
	ec, hostID := connectFakeTerminalServer(t, f)
	tc, err := ec.OpenTerminal(context.Background(), hostID, "", "")
	if err != nil {
		t.Fatalf("OpenTerminal: %v", err)
	}
	if got := readUntil(t, tc, "ok"); got != "ok" {
		t.Fatalf("current terminal output = %q, want ok", got)
	}
	if err := tc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if tc.Err() != nil {
		t.Fatalf("current terminal was poisoned by stale early output: %v", tc.Err())
	}
}

// A terminal whose own notifications alone fill what is kept for an open in flight is let
// go of as over, with its shell closed on the Engine: shown what was kept of its output,
// the rest would be missing with no word of it.
func TestEngineClientHostedTerminalEarlyOwnBudgetEndsItOver(t *testing.T) {
	var f *fakeTerminalServer
	f = &fakeTerminalServer{pauseAfterBefore: 250 * time.Millisecond, reply: func(method string) (json.RawMessage, []protocol.RPCMessage, []protocol.RPCMessage) {
		result, _, _ := terminalReplies(method)
		if method == protocol.MethodTerminalOpen {
			return json.RawMessage(`{"terminal_id":"term-a","cols":80,"rows":24}`), outputChunks("term-a", []byte("x"), 257), nil
		}
		return result, nil, nil
	}}
	ec, hostID := connectFakeTerminalServer(t, f)
	tc, err := ec.OpenTerminal(context.Background(), hostID, "", "")
	if err != nil {
		t.Fatalf("OpenTerminal: %v", err)
	}
	if got, err := readFirst(t, tc); got != "" || !errors.Is(err, client.ErrTerminalOverrun) {
		t.Fatalf("first Read = (%q, %v), want (\"\", client.ErrTerminalOverrun)", got, err)
	}
	waitForCalls(t, f, protocol.MethodTerminalClose, 1)
	if calls := f.calls(protocol.MethodTerminalClose); string(calls[0].Params) != `{"terminal_id":"term-a"}` {
		t.Fatalf("terminal.close frames = %+v", calls)
	}
}

// With as many terminals in the early cache as it holds, one more notification of one it
// already holds costs no terminal its place: the one being opened keeps its early output.
func TestEngineClientHostedTerminalEarlyFullCacheKeepsTheCurrentID(t *testing.T) {
	const staleIDs = 15
	var f *fakeTerminalServer
	f = &fakeTerminalServer{pauseAfterBefore: 250 * time.Millisecond, reply: func(method string) (json.RawMessage, []protocol.RPCMessage, []protocol.RPCMessage) {
		result, _, _ := terminalReplies(method)
		if method == protocol.MethodTerminalOpen {
			// The current terminal's output first, so it is the cache's oldest once the stale
			// terminals have filled it, and then a stale one speaks again.
			before := outputChunks("term-a", []byte("ok"), 1)
			for i := 0; i < staleIDs; i++ {
				before = append(before, outputChunks(fmt.Sprintf("stale-%d", i), []byte("x"), 1)...)
			}
			before = append(before, outputChunks("stale-0", []byte("x"), 1)...)
			return json.RawMessage(`{"terminal_id":"term-a","cols":80,"rows":24}`), before, nil
		}
		return result, nil, nil
	}}
	ec, hostID := connectFakeTerminalServer(t, f)
	tc, err := ec.OpenTerminal(context.Background(), hostID, "", "")
	if err != nil {
		t.Fatalf("OpenTerminal: %v", err)
	}
	if got, err := readFirst(t, tc); err != nil || got != "ok" {
		t.Fatalf("current terminal's first Read = (%q, %v), want ok", got, err)
	}
	if err := tc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if tc.Err() != nil {
		t.Fatalf("current terminal ended with %v", tc.Err())
	}
}

// A terminal nobody reads must not hold back the session events of its host: the terminal
// loop keeps draining past the RPC client's notification queue.
func TestEngineClientHostedTerminalUnreadDoesNotStallTheHost(t *testing.T) {
	var f *fakeTerminalServer
	f = &fakeTerminalServer{reply: func(method string) (json.RawMessage, []protocol.RPCMessage, []protocol.RPCMessage) {
		result, before, after := terminalReplies(method)
		if method == protocol.MethodTerminalOpen {
			for range 600 {
				after = append(after, f.notify(protocol.MethodTerminalOutput, `{"terminal_id":"term-a","data":"`+base64.StdEncoding.EncodeToString([]byte("echo"))+`"}`))
			}
		}
		return result, before, after
	}}
	ec, hostID := connectFakeTerminalServer(t, f)
	tc, err := ec.OpenTerminal(context.Background(), hostID, "", "")
	if err != nil {
		t.Fatalf("OpenTerminal: %v", err)
	}
	// The queue between the RPC client and the terminal loop holds 256; the unread terminal
	// took the rest. A call on the same connection is answered all the same.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := ec.Repository(ctx, hostID, protocol.RepositoryRequest{Action: "probe"}); err != nil {
		t.Fatalf("Repository while a terminal is unread: %v", err)
	}
	if got := readN(t, tc, 600*len("echo")); strings.Count(got, "echo") != 600 {
		t.Fatalf("the unread terminal lost output: %d of 600 chunks", strings.Count(got, "echo"))
	}
}

// outputChunks is terminal.output notifications for id carrying payload, repeated count
// times, as a fake Engine sends a shell's output.
func outputChunks(id string, payload []byte, count int) []protocol.RPCMessage {
	chunk := base64.StdEncoding.EncodeToString(payload)
	msgs := make([]protocol.RPCMessage, count)
	for i := range msgs {
		msgs[i] = protocol.RPCMessage{JSONRPC: protocol.JSONRPCVersion, Method: protocol.MethodTerminalOutput,
			Params: json.RawMessage(`{"terminal_id":"` + id + `","data":"` + chunk + `"}`)}
	}
	return msgs
}

// A terminal nobody reads takes only so much of its output before the client lets it go:
// the connection's other terminals and calls go on, and the terminal reports why it ended.
// Past that the shell is closed on the Engine, which is what the view's letting go does.
func TestEngineClientHostedTerminalUnreadIsLetGoOfWithoutStallingTheHost(t *testing.T) {
	const chunk = 32 * 1024
	var f *fakeTerminalServer
	f = &fakeTerminalServer{reply: func(method string) (json.RawMessage, []protocol.RPCMessage, []protocol.RPCMessage) {
		result, _, _ := terminalReplies(method)
		switch method {
		case protocol.MethodTerminalOpen:
			// The first terminal's output, past what the client holds for one terminal.
			if len(f.calls(protocol.MethodTerminalOpen)) == 1 {
				return json.RawMessage(`{"terminal_id":"term-a","cols":80,"rows":24}`), nil, outputChunks("term-a", bytes.Repeat([]byte("a"), chunk), 160)
			}
			return json.RawMessage(`{"terminal_id":"term-b","cols":80,"rows":24}`), nil, append(outputChunks("term-b", []byte("second"), 1),
				f.notify(protocol.MethodTerminalExited, `{"terminal_id":"term-b","exit_code":0}`))
		}
		return result, nil, nil
	}}
	ec, hostID := connectFakeTerminalServer(t, f)
	first, err := ec.OpenTerminal(context.Background(), hostID, "", "")
	if err != nil {
		t.Fatalf("OpenTerminal: %v", err)
	}
	// Never read: its output passes the bound while the connection is asked other things.
	second, err := ec.OpenTerminal(context.Background(), hostID, "", "")
	if err != nil {
		t.Fatalf("OpenTerminal of a second terminal behind the unread one: %v", err)
	}
	if got := readUntil(t, second, "second"); got != "second" {
		t.Fatalf("the second terminal's output = %q", got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := ec.Repository(ctx, hostID, protocol.RepositoryRequest{Action: "probe"}); err != nil {
		t.Fatalf("Repository behind an unread terminal: %v", err)
	}
	// What the first terminal had buffered is still its reader's, then it says why it ended.
	got := readN(t, first, 4<<20)
	if !bytes.Equal([]byte(got), bytes.Repeat([]byte("a"), 4<<20)) {
		t.Fatalf("the first terminal's buffered output was not kept in full: %d bytes", len(got))
	}
	if err := readToEnd(t, first); !errors.Is(err, client.ErrTerminalOverrun) || !errors.Is(first.Err(), client.ErrTerminalOverrun) {
		t.Fatalf("the unread terminal ended with %v, %v; want client.ErrTerminalOverrun", err, first.Err())
	}
	// Letting it go closes the shell on the Engine.
	if err := first.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	waitForCalls(t, f, protocol.MethodTerminalClose, 1)
	if calls := f.calls(protocol.MethodTerminalClose); string(calls[0].Params) != `{"terminal_id":"term-a"}` {
		t.Fatalf("terminal.close frames = %+v", calls)
	}
	// The second terminal ends with the shell's exit as any terminal does, not with the
	// first one's letting go.
	if err := readToEnd(t, second); err != io.EOF || second.ExitCode() != 0 || second.Err() != nil {
		t.Fatalf("the second terminal ended with %v, code %d, %v; want EOF and code 0", err, second.ExitCode(), second.Err())
	}
}

// waitForCalls waits until the fake Engine saw n frames of method.
func waitForCalls(t *testing.T, f *fakeTerminalServer, method string, n int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for len(f.calls(method)) < n {
		if time.Now().After(deadline) {
			t.Fatalf("the fake Engine did not receive %d %s frames; got %+v", n, method, f.calls(method))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A terminal the Engine reported exited is over on the Engine too: the view's closing its
// end, which it does on every end, does not send a terminal.close for it.
func TestEngineClientHostedTerminalExitIsNotClosedAgain(t *testing.T) {
	var f *fakeTerminalServer
	f = &fakeTerminalServer{reply: func(method string) (json.RawMessage, []protocol.RPCMessage, []protocol.RPCMessage) {
		result, _, _ := terminalReplies(method)
		if method == protocol.MethodTerminalOpen {
			return result, nil, []protocol.RPCMessage{
				f.notify(protocol.MethodTerminalOutput, `{"terminal_id":"term-a","data":"Ynll"}`),
				f.notify(protocol.MethodTerminalExited, `{"terminal_id":"term-a","exit_code":4}`),
			}
		}
		return result, nil, nil
	}}
	ec, hostID := connectFakeTerminalServer(t, f)
	tc, err := ec.OpenTerminal(context.Background(), hostID, "", "")
	if err != nil {
		t.Fatalf("OpenTerminal: %v", err)
	}
	if got := readUntil(t, tc, "bye"); got != "bye" {
		t.Fatalf("output = %q", got)
	}
	if err := readToEnd(t, tc); err != io.EOF || tc.ExitCode() != 4 {
		t.Fatalf("ended with %v, code %d; want EOF and the shell's code 4", err, tc.ExitCode())
	}
	// The view closes the Conn once its stream ended, as MyGo's terminal does.
	if err := tc.Close(); err != nil {
		t.Fatalf("Close after the exit: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	if calls := f.calls(protocol.MethodTerminalClose); len(calls) != 0 {
		t.Fatalf("a terminal that exited on the Engine was closed again: %+v", calls)
	}
}

// A caller that gives up on an open before the Engine answers has the terminal closed once
// the answer comes: the Engine started a shell for it, which is not left to the idle timeout.
func TestEngineClientHostedTerminalOpenCanceledByCallerClosesItOnTheEngine(t *testing.T) {
	var f *fakeTerminalServer
	f = &fakeTerminalServer{reply: func(method string) (json.RawMessage, []protocol.RPCMessage, []protocol.RPCMessage) {
		result, _, _ := terminalReplies(method)
		// The second open is a terminal of its own, with output of its own.
		if method == protocol.MethodTerminalOpen && len(f.calls(protocol.MethodTerminalOpen)) > 1 {
			return result, nil, outputChunks("term-a", []byte("first"), 1)
		}
		return result, nil, nil
	}}
	ec, hostID := connectFakeTerminalServer(t, f)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	tc, err := ec.OpenTerminal(ctx, hostID, "sess-1", "/work")
	if tc != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("OpenTerminal with a canceled caller = %+v, %v; want context.Canceled", tc, err)
	}
	waitForCalls(t, f, protocol.MethodTerminalOpen, 1)
	waitForCalls(t, f, protocol.MethodTerminalClose, 1)
	if calls := f.calls(protocol.MethodTerminalClose); string(calls[0].Params) != `{"terminal_id":"term-a"}` {
		t.Fatalf("terminal.close frames = %+v", calls)
	}
	// The host goes on: the next open is a terminal on its own.
	if tc, err := ec.OpenTerminal(context.Background(), hostID, "", ""); err != nil {
		t.Fatalf("OpenTerminal after a canceled one: %v", err)
	} else if got := readUntil(t, tc, "first"); got != "first" {
		t.Fatalf("the next terminal's output = %q", got)
	}
}

// Every terminal of a connection ends when the connection does, read or not, and the host
// reconnects to go on with a new one.
func TestEngineClientHostedTerminalConnectionDropEndsAllItsTerminals(t *testing.T) {
	r := newTerminalRig(t, true)
	first := r.open(t, t.TempDir())
	second := r.open(t, t.TempDir())
	readUntil(t, first, promptMark())
	readUntil(t, second, promptMark())
	if err := r.ec.ReconnectHost(r.ctx, r.hostID); err != nil {
		t.Fatalf("ReconnectHost: %v", err)
	}
	for name, tc := range map[string]client.TerminalConn{"first": first, "second": second} {
		if err := readToEnd(t, tc); !errors.Is(err, client.ErrTerminalDropped) {
			t.Fatalf("%s after the connection dropped: %v; want client.ErrTerminalDropped", name, err)
		}
		if err := tc.Close(); err != nil {
			t.Fatalf("%s Close after the drop: %v", name, err)
		}
	}
	third := r.open(t, t.TempDir())
	if _, err := third.Write([]byte(shellScript("printf 'THIRD-%s' 'OPEN\\n'\r", "Write-Output 'THIRD-OPEN'\r"))); err != nil {
		t.Fatalf("Write on the new connection: %v", err)
	}
	readUntil(t, third, "THIRD-OPEN")
}

// A second concurrent OpenTerminal queued behind an in-flight open on the same host
// returns ctx.Err() immediately when its context is canceled, rather than blocking
// on the host's terminal-open semaphore until the first request finishes or RPCTimeout.
func TestEngineClientHostedTerminalQueuedOpenHonorsContextCancel(t *testing.T) {
	firstInFlight := make(chan struct{})
	releaseFirst := make(chan struct{})
	defer func() {
		select {
		case <-releaseFirst:
		default:
			close(releaseFirst)
		}
	}()
	var f *fakeTerminalServer
	f = &fakeTerminalServer{reply: func(method string) (json.RawMessage, []protocol.RPCMessage, []protocol.RPCMessage) {
		result, _, _ := terminalReplies(method)
		if method == protocol.MethodTerminalOpen {
			close(firstInFlight)
			<-releaseFirst
			return json.RawMessage(`{"terminal_id":"term-first","cols":80,"rows":24}`), nil, nil
		}
		return result, nil, nil
	}}
	ec, hostID := connectFakeTerminalServer(t, f)

	type openRes struct {
		tc  client.TerminalConn
		err error
	}
	firstDone := make(chan openRes, 1)
	go func() {
		tc, err := ec.OpenTerminal(context.Background(), hostID, "sess-1", "/work")
		firstDone <- openRes{tc, err}
	}()

	select {
	case <-firstInFlight:
	case <-time.After(5 * time.Second):
		t.Fatal("first OpenTerminal did not reach the fake server")
	}

	ctx2, cancel2 := context.WithCancel(context.Background())
	secondDone := make(chan openRes, 1)
	go func() {
		tc, err := ec.OpenTerminal(ctx2, hostID, "sess-2", "/work")
		secondDone <- openRes{tc, err}
	}()

	// Give the second caller a moment to queue on termOpenSem, then cancel it.
	time.Sleep(25 * time.Millisecond)
	start := time.Now()
	cancel2()

	select {
	case r := <-secondDone:
		if r.tc != nil || !errors.Is(r.err, context.Canceled) {
			t.Fatalf("queued OpenTerminal = (%v, %v), want (nil, context.Canceled)", r.tc, r.err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("queued OpenTerminal took %v after cancel, expected immediate return", elapsed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("queued OpenTerminal did not return after context cancellation")
	}

	// Only the first request reached the server, and releasing it succeeds cleanly.
	close(releaseFirst)
	r1 := <-firstDone
	if r1.err != nil || r1.tc == nil {
		t.Fatalf("first OpenTerminal = (%v, %v), want live TerminalConn", r1.tc, r1.err)
	}
	if err := r1.tc.Close(); err != nil {
		t.Fatalf("Close first terminal: %v", err)
	}
	if calls := f.calls(protocol.MethodTerminalOpen); len(calls) != 1 {
		t.Fatalf("terminal.open calls = %d, want 1", len(calls))
	}
}
