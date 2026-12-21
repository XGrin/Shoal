package rpcclient

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/coder/websocket"
)

// Terminal notifications land on TerminalEvents by kind and in order, apart from session
// events; one that does not decode is dropped without disturbing a pending call.
func TestTerminalNotificationsDispatchSeparatelyFromSessionEvents(t *testing.T) {
	c, server := pipedClient(t)
	t.Cleanup(func() { _ = c.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	serverErrors := make(chan error, 1)
	go func() {
		notify := func(method, params string) bool {
			frame := fmt.Sprintf(`{"jsonrpc":"2.0","method":%q,"params":%s}`, method, params)
			return server.Write(ctx, websocket.MessageText, []byte(frame)) == nil
		}
		for _, frame := range [][2]string{
			{protocol.MethodTerminalOutput, `{"terminal_id":"term-a","data":"aGVsbG8="}`},
			{protocol.MethodSessionEvent, `{"session_id":"sess-1","kind":"turn.started","seq":3}`},
			{protocol.MethodTerminalOutput, `{not json`},
			{protocol.MethodTerminalExited, `{"terminal_id":"term-a","exit_code":7}`},
		} {
			if !notify(frame[0], frame[1]) {
				serverErrors <- fmt.Errorf("write %s", frame[0])
				return
			}
		}
		// The call below is answered once the notifications were written.
		typ, raw, err := server.Read(ctx)
		if err != nil || typ != websocket.MessageText {
			serverErrors <- fmt.Errorf("read call: %v", err)
			return
		}
		var req protocol.RPCMessage
		if err := json.Unmarshal(raw, &req); err != nil || req.Method != protocol.MethodAuthTokenList {
			serverErrors <- fmt.Errorf("call frame: %s", raw)
			return
		}
		reply, _ := json.Marshal(protocol.RPCMessage{JSONRPC: protocol.JSONRPCVersion, ID: req.ID, Result: json.RawMessage(`{"credentials":[]}`)})
		if server.Write(ctx, websocket.MessageText, reply) != nil {
			serverErrors <- fmt.Errorf("write reply")
		}
	}()

	var got []protocol.TerminalNotification
	for len(got) < 2 {
		select {
		case n := <-c.TerminalEvents():
			got = append(got, n)
		case err := <-serverErrors:
			t.Fatal(err)
		case <-ctx.Done():
			t.Fatal("terminal notifications did not arrive")
		}
	}
	want := []protocol.TerminalNotification{
		protocol.TerminalOutput{ID: "term-a", Data: []byte("hello")},
		protocol.TerminalExited{ID: "term-a", ExitCode: 7},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("TerminalEvents = %#v, want %#v", got, want)
	}
	select {
	case ev := <-c.Events():
		if ev.SessionID != "sess-1" || ev.Kind != protocol.EventTurnStarted || ev.Seq != 3 {
			t.Fatalf("session event = %+v", ev)
		}
	default:
		t.Fatal("the session.event was not delivered on Events")
	}
	// The undecodable frame changed nothing for calls.
	if creds, err := c.ListTokens(ctx); err != nil || len(creds) != 0 {
		t.Fatalf("ListTokens after terminal notifications = %+v, %v", creds, err)
	}
	select {
	case err := <-serverErrors:
		t.Fatal(err)
	default:
	}
}

// The terminal and credential RPCs send their method and params as the Engine expects.
func TestTerminalRPCFrames(t *testing.T) {
	c, server := pipedClient(t)
	t.Cleanup(func() { _ = c.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	type frame struct {
		method string
		params string
	}
	seen := make(chan frame, 8)
	go func() {
		for i := 0; i < 6; i++ {
			_, raw, err := server.Read(ctx)
			if err != nil {
				return
			}
			var req protocol.RPCMessage
			if json.Unmarshal(raw, &req) != nil {
				continue
			}
			seen <- frame{req.Method, string(req.Params)}
			var result json.RawMessage
			switch req.Method {
			case protocol.MethodTerminalOpen:
				result = json.RawMessage(`{"terminal_id":"term-b","cols":80,"rows":24}`)
			case protocol.MethodAuthCredentialTerminalSet:
				result = json.RawMessage(`{"id":"cred-1","label":"phone","created_at":"2026-01-01T00:00:00Z","terminal_enabled":true}`)
			default:
				result = json.RawMessage(`{}`)
			}
			reply, _ := json.Marshal(protocol.RPCMessage{JSONRPC: protocol.JSONRPCVersion, ID: req.ID, Result: result})
			_ = server.Write(ctx, websocket.MessageText, reply)
		}
	}()
	next := func() frame {
		select {
		case f := <-seen:
			return f
		case <-ctx.Done():
			t.Fatal("the client sent no frame")
			return frame{}
		}
	}

	res, err := c.OpenTerminal(ctx, protocol.TerminalOpenParams{SessionID: "sess-1", CWD: "/work", Cols: 80, Rows: 24})
	if err != nil || res != (protocol.TerminalOpenResult{TerminalID: "term-b", Cols: 80, Rows: 24}) {
		t.Fatalf("OpenTerminal = %+v, %v", res, err)
	}
	if f := next(); f.method != protocol.MethodTerminalOpen || f.params != `{"cols":80,"cwd":"/work","rows":24,"session_id":"sess-1"}` {
		t.Fatalf("terminal.open frame = %+v", f)
	}
	if err := c.WriteTerminal(ctx, "term-b", []byte("hi\n")); err != nil {
		t.Fatal(err)
	}
	if f := next(); f.method != protocol.MethodTerminalInput || f.params != `{"data":"aGkK","terminal_id":"term-b"}` {
		t.Fatalf("terminal.input frame = %+v", f)
	}
	if err := c.ResizeTerminal(ctx, "term-b", 132, 43); err != nil {
		t.Fatal(err)
	}
	if f := next(); f.method != protocol.MethodTerminalResize || f.params != `{"cols":132,"rows":43,"terminal_id":"term-b"}` {
		t.Fatalf("terminal.resize frame = %+v", f)
	}
	if err := c.CloseTerminal(ctx, "term-b"); err != nil {
		t.Fatal(err)
	}
	if f := next(); f.method != protocol.MethodTerminalClose || f.params != `{"terminal_id":"term-b"}` {
		t.Fatalf("terminal.close frame = %+v", f)
	}
	cred, err := c.SetCredentialTerminal(ctx, "cred-1", true)
	if err != nil || cred.ID != "cred-1" || !cred.TerminalEnabled {
		t.Fatalf("SetCredentialTerminal = %+v, %v", cred, err)
	}
	if f := next(); f.method != protocol.MethodAuthCredentialTerminalSet || f.params != `{"credential_id":"cred-1","enabled":true}` {
		t.Fatalf("auth.credential.terminal.set frame = %+v", f)
	}
	// A reattach is the same call with the terminal's id.
	if _, err := c.OpenTerminal(ctx, protocol.TerminalOpenParams{TerminalID: "term-b"}); err != nil {
		t.Fatal(err)
	}
	if f := next(); f.method != protocol.MethodTerminalOpen || f.params != `{"terminal_id":"term-b"}` {
		t.Fatalf("reattach frame = %+v", f)
	}
}
