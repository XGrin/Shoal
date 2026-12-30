package acp

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

func TestParseClaudeAuthJSON(t *testing.T) {
	cases := []struct {
		name      string
		raw       string
		wantState protocol.AuthState
		wantLabel string
	}{
		{
			name:      "claude.ai account strips email and org",
			raw:       `{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty","email":"user@example.com","orgName":"SecretCorp"}`,
			wantState: protocol.AuthAuthenticated,
			wantLabel: "Claude",
		},
		{
			name:      "api key",
			raw:       `{"loggedIn":true,"authMethod":"api_key"}`,
			wantState: protocol.AuthAuthenticated,
			wantLabel: "API key",
		},
		{
			name:      "gateway provider",
			raw:       `{"loggedIn":true,"authMethod":"gateway","apiProvider":"bedrock"}`,
			wantState: protocol.AuthAuthenticated,
			wantLabel: "Gateway",
		},
		{
			name:      "external provider",
			raw:       `{"status":"external"}`,
			wantState: protocol.AuthAuthenticated,
			wantLabel: "External",
		},
		{
			name:      "explicitly not logged in",
			raw:       `{"loggedIn":false,"authMethod":"none"}`,
			wantState: protocol.AuthUnauthenticated,
			wantLabel: "",
		},
		{
			name:      "status none notification",
			raw:       `{"status":"none"}`,
			wantState: protocol.AuthUnauthenticated,
			wantLabel: "",
		},
		{
			name:      "expired notification",
			raw:       `{"status":"expired"}`,
			wantState: protocol.AuthExpired,
			wantLabel: "",
		},
		{
			name:      "malformed json degrades to unknown",
			raw:       `not json`,
			wantState: protocol.AuthUnknown,
			wantLabel: "",
		},
		{
			name:      "empty object degrades to unknown",
			raw:       `{}`,
			wantState: protocol.AuthUnknown,
			wantLabel: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseClaudeAuthJSON([]byte(tc.raw))
			if got.State != tc.wantState || got.Label != tc.wantLabel {
				t.Fatalf("parseClaudeAuthJSON(%s) = %+v, want {State:%q Label:%q}", tc.raw, got, tc.wantState, tc.wantLabel)
			}
		})
	}
}

func TestACPConsumeLoopEmitsAuthStatusUpdate(t *testing.T) {
	incoming := make(chan harness.IncomingMsg, 4)
	s := &session{
		provider: protocol.ProviderClaude,
		events:   make(chan harness.Event, 8),
	}
	go s.consumeLoop(incoming, 0)

	incoming <- harness.IncomingMsg{
		Kind:   harness.IncomingNotification,
		Method: "_auth/status_update",
		Params: json.RawMessage(`{"status":"none"}`),
	}
	incoming <- harness.IncomingMsg{
		Kind:   harness.IncomingNotification,
		Method: "auth/status_update",
		Params: json.RawMessage(`{"loggedIn":true,"authMethod":"claude.ai","email":"hidden@example.com"}`),
	}
	close(incoming)

	var got []harness.Event
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for {
		select {
		case ev, ok := <-s.events:
			if !ok {
				goto done
			}
			got = append(got, ev)
		case <-ctx.Done():
			t.Fatal("timed out waiting for auth status events")
		}
	}
done:
	if len(got) != 2 {
		t.Fatalf("expected 2 auth events, got %d: %+v", len(got), got)
	}
	if got[0].Kind != harness.EventAuthStatusUpdated || got[0].AuthState != protocol.AuthUnauthenticated {
		t.Fatalf("first event = %+v, want unauthenticated", got[0])
	}
	if got[1].Kind != harness.EventAuthStatusUpdated || got[1].AuthState != protocol.AuthAuthenticated || got[1].AuthLabel != "Claude" {
		t.Fatalf("second event = %+v, want authenticated Claude", got[1])
	}
}
