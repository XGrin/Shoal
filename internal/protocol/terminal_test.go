package protocol

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestTerminalWireShapes(t *testing.T) {
	// Keystrokes travel base64 in the input's data field, and output comes back the same way.
	in, err := json.Marshal(TerminalInputParams{TerminalID: "term-1", Data: []byte("hi\n")})
	if err != nil || string(in) != `{"data":"aGkK","terminal_id":"term-1"}` {
		t.Fatalf("terminal.input params = %s, %v", in, err)
	}
	var out TerminalOutput
	if err := json.Unmarshal([]byte(`{"terminal_id":"term-1","data":"aGVsbG8="}`), &out); err != nil || string(out.Data) != "hello" {
		t.Fatalf("terminal.output = %+v, %v", out, err)
	}
	var exited TerminalExited
	if err := json.Unmarshal([]byte(`{"terminal_id":"term-1","exit_code":7}`), &exited); err != nil || exited.ExitCode != 7 {
		t.Fatalf("terminal.exited = %+v, %v", exited, err)
	}

	// Both notifications name their terminal through the one interface clients dispatch on.
	var notifications []TerminalNotification = []TerminalNotification{out, exited}
	for _, n := range notifications {
		if n.TerminalID() != "term-1" {
			t.Fatalf("%T names terminal %q", n, n.TerminalID())
		}
	}

	// The method names are the wire contract.
	for method, want := range map[string]string{
		MethodTerminalOpen:              "terminal.open",
		MethodTerminalInput:             "terminal.input",
		MethodTerminalResize:            "terminal.resize",
		MethodTerminalClose:             "terminal.close",
		MethodTerminalOutput:            "terminal.output",
		MethodTerminalExited:            "terminal.exited",
		MethodAuthCredentialTerminalSet: "auth.credential.terminal.set",
	} {
		if method != want {
			t.Fatalf("method %q, want %q", method, want)
		}
	}
}

func TestCredentialCarriesTerminalEnabled(t *testing.T) {
	cred := Credential{ID: "cred-1", Label: "phone", CreatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	raw, err := json.Marshal(cred)
	if err != nil || !strings.Contains(string(raw), `"terminal_enabled":false`) {
		t.Fatalf("a device without the right = %s, %v", raw, err)
	}
	cred.TerminalEnabled = true
	raw, _ = json.Marshal(cred)
	if !strings.Contains(string(raw), `"terminal_enabled":true`) {
		t.Fatalf("a device with the right = %s", raw)
	}
	var back Credential
	if err := json.Unmarshal([]byte(`{"id":"cred-1","label":"phone","created_at":"2026-01-01T00:00:00Z"}`), &back); err != nil || back.TerminalEnabled {
		t.Fatalf("a credential without the field = %+v, %v", back, err)
	}
}
