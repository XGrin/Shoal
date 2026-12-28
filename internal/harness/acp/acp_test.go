package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

// TestHelperFakeACP runs as a fake ACP v1 subprocess when GO_WANT_FAKE_ACP=1.
func TestHelperFakeACP(t *testing.T) {
	if os.Getenv("GO_WANT_FAKE_ACP") != "1" {
		return
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(os.Stdout)
	write := func(v any) { _ = enc.Encode(v) }

	allowLoad := os.Getenv("FAKE_ACP_LOAD") != "0"
	permResp := make(chan map[string]any, 1)
	cancelCh := make(chan struct{}, 1)

	for sc.Scan() {
		var msg map[string]any
		if err := json.Unmarshal(sc.Bytes(), &msg); err != nil {
			continue
		}
		method, _ := msg["method"].(string)
		id := msg["id"]
		params, _ := msg["params"].(map[string]any)

		if method == "" && id != nil {
			res, _ := msg["result"].(map[string]any)
			select {
			case permResp <- res:
			default:
			}
			continue
		}

		switch method {
		case "initialize":
			write(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result": map[string]any{
					"protocolVersion":   1,
					"agentCapabilities": map[string]any{"loadSession": allowLoad},
				},
			})
		case "session/new":
			write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"sessionId": "acp-s1"}})
		case "session/load":
			write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{}})
		case "session/cancel":
			select {
			case cancelCh <- struct{}{}:
			default:
			}
		case "session/prompt":
			text := ""
			if arr, ok := params["prompt"].([]any); ok && len(arr) > 0 {
				if first, ok := arr[0].(map[string]any); ok {
					text, _ = first["text"].(string)
				}
			}
			reqID := id
			go func() {
				switch text {
				case "cancel-me":
					write(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": "acp-s1",
							"update": map[string]any{
								"sessionUpdate": "agent_message_chunk",
								"content":       map[string]any{"type": "text", "text": "working"},
							},
						},
					})
					<-cancelCh
					write(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "cancelled"}})
				case "need-perm":
					write(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": "acp-s1",
							"update": map[string]any{
								"sessionUpdate": "tool_call",
								"toolCallId":    "tc-1",
								"kind":          "execute",
								"title":         "Run git status",
								"status":        "pending",
								"rawInput":      map[string]any{"command": "git status"},
							},
						},
					})
					// Put allow_always FIRST to verify adapter still selects allow_once (never allow_always)!
					write(map[string]any{
						"jsonrpc": "2.0",
						"id":      "perm-1",
						"method":  "session/request_permission",
						"params": map[string]any{
							"sessionId": "acp-s1",
							"toolCall":  map[string]any{"toolCallId": "tc-1", "kind": "execute", "title": "Run git status", "rawInput": map[string]any{"command": "git status"}},
							"options": []map[string]any{
								{"optionId": "always", "kind": "allow_always"},
								{"optionId": "once", "kind": "allow_once"},
								{"optionId": "deny", "kind": "reject_once"},
							},
						},
					})
					res := <-permResp
					out, _ := res["outcome"].(map[string]any)
					picked, _ := out["optionId"].(string)
					write(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": "acp-s1",
							"update": map[string]any{
								"sessionUpdate": "tool_call_update",
								"toolCallId":    "tc-1",
								"status":        "completed",
								"content":       []map[string]any{{"type": "content", "content": map[string]any{"type": "text", "text": "picked=" + picked}}},
							},
						},
					})
					write(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": "acp-s1",
							"update": map[string]any{
								"sessionUpdate": "agent_message_chunk",
								"content":       map[string]any{"type": "text", "text": "picked:" + picked},
							},
						},
					})
					write(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "end_turn"}})
				default:
					write(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": "acp-s1",
							"update": map[string]any{
								"sessionUpdate": "agent_message_chunk",
								"content":       map[string]any{"type": "text", "text": "hello acp"},
							},
						},
					})
					write(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "end_turn"}})
				}
			}()
		}
	}
	os.Exit(0)
}

func fakeACPAdapter(t *testing.T) *Adapter {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	return &Adapter{cfg: Config{
		Provider: protocol.ProviderClaude,
		Binary:   exe,
		Args:     []string{"-test.run=^TestHelperFakeACP$"},
	}}
}

func TestACPAdapterPermissionNeverPicksAllowAlwaysCancelAndResume(t *testing.T) {
	ad := fakeACPAdapter(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	sess, err := ad.Start(ctx, harness.StartOptions{
		CWD:      t.TempDir(),
		ExtraEnv: []string{"GO_WANT_FAKE_ACP=1"},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer sess.Close()
	if sess.ProviderSessionID() != "acp-s1" {
		t.Fatalf("expected acp-s1, got %q", sess.ProviderSessionID())
	}

	if err := sess.Prompt(ctx, harness.PromptInput{Text: "need-perm"}); err != nil {
		t.Fatalf("Prompt: %v", err)
	}

	var finalText string
	var done bool
	for !done {
		select {
		case ev := <-sess.Events():
			switch ev.Kind {
			case harness.EventApprovalRequested:
				if ev.Approval.Risk != protocol.RiskSafe {
					t.Fatalf("expected execute tool risk=safe, got %q", ev.Approval.Risk)
				}
				if err := sess.RespondApproval(ctx, ev.Approval.CorrelationID, true); err != nil {
					t.Fatalf("RespondApproval: %v", err)
				}
			case harness.EventMessageCompleted:
				finalText = ev.Text
			case harness.EventTurnCompleted:
				done = true
			case harness.EventTurnFailed:
				t.Fatalf("unexpected failure: %s", ev.Error)
			}
		case <-ctx.Done():
			t.Fatal("timeout waiting for ACP approval turn")
		}
	}
	if finalText != "picked:once" {
		t.Fatalf("expected allow_once (never allow_always), got %q", finalText)
	}

	// Cancel turn
	if err := sess.Prompt(ctx, harness.PromptInput{Text: "cancel-me"}); err != nil {
		t.Fatalf("Prompt cancel-me: %v", err)
	}
	for {
		ev := <-sess.Events()
		if ev.Kind == harness.EventMessageDelta {
			if err := sess.Cancel(ctx); err != nil {
				t.Fatalf("Cancel: %v", err)
			}
		}
		if ev.Kind == harness.EventTurnCancelled {
			break
		}
	}

	// Resume when agent does NOT support loadSession -> explicit ErrResumeUnsupported.
	if _, err := ad.Resume(ctx, harness.ResumeOptions{
		StartOptions:      harness.StartOptions{CWD: t.TempDir(), ExtraEnv: []string{"GO_WANT_FAKE_ACP=1", "FAKE_ACP_LOAD=0"}},
		ProviderSessionID: "acp-s1",
	}); !errors.Is(err, harness.ErrResumeUnsupported) {
		t.Fatalf("expected ErrResumeUnsupported, got %v", err)
	}

	// Resume when agent supports loadSession -> succeeds.
	resumed, err := ad.Resume(ctx, harness.ResumeOptions{
		StartOptions:      harness.StartOptions{CWD: t.TempDir(), ExtraEnv: []string{"GO_WANT_FAKE_ACP=1", "FAKE_ACP_LOAD=1"}},
		ProviderSessionID: "acp-s1",
	})
	if err != nil {
		t.Fatalf("Resume supported: %v", err)
	}
	defer resumed.Close()

	caps := ad.StaticCapabilities()
	if len(caps.PermissionModes) != 1 || caps.PermissionModes[0] != protocol.PermAsk {
		t.Fatalf("acp permission modes = %v, want [%s]", caps.PermissionModes, protocol.PermAsk)
	}
	if _, err := ad.Start(ctx, harness.StartOptions{
		CWD:            t.TempDir(),
		PermissionMode: protocol.PermWorkspaceWrite,
		ExtraEnv:       []string{"GO_WANT_FAKE_ACP=1"},
	}); err == nil {
		t.Fatal("expected ACP Start to reject unsupported PermWorkspaceWrite")
	}
}

func TestContextUsage(t *testing.T) {
	s := session{sessionID: "a", events: make(chan harness.Event, 2)}
	raw := json.RawMessage(`{"sessionId":"a","update":{"sessionUpdate":"usage_update","used":0,"size":4096}}`)
	s.handleSessionUpdate(raw, false)
	s.turnActive = true
	s.handleSessionUpdate(raw, true)
	s.handleSessionUpdate(raw, false)
	if len(s.events) != 1 {
		t.Fatal("usage missing")
	}
	ev := <-s.events
	if ev.Kind != harness.EventContextUsage || ev.Usage.Tokens == nil || *ev.Usage.Tokens != 0 || ev.Usage.Window != 4096 {
		t.Fatal("wrong occupancy")
	}
}

func TestNativeSessionTitle(t *testing.T) {
	s := session{sessionID: "a", events: make(chan harness.Event, 3), turnActive: true}
	raw := json.RawMessage(`{"sessionId":"a","update":{"sessionUpdate":"session_info_update","title":"图片预览"}}`)
	s.handleSessionUpdate(raw, true)
	s.handleSessionUpdate(raw, false)
	if len(s.events) != 1 {
		t.Fatal("expected one live update")
	}
	if e := <-s.events; e.Kind != harness.EventSessionTitle || e.Text != "图片预览" {
		t.Fatal("title lost")
	}
}

func TestACPPlanAndTodoWriteNormalization(t *testing.T) {
	s := session{sessionID: "a", events: make(chan harness.Event, 8), turnActive: true}

	// Replay updates should be ignored.
	planRaw := json.RawMessage(`{
		"sessionId":"a",
		"update":{
			"sessionUpdate":"plan",
			"entries":[
				{"content":"Inspect codebase","status":"completed"},
				{"content":"Add plan tray","status":"in_progress"},
				{"content":"Write tests","status":"pending"},
				{"content":"Skip old path","status":"cancelled"}
			]
		}
	}`)
	s.handleSessionUpdate(planRaw, true)
	if len(s.events) != 0 {
		t.Fatalf("expected replay plan update to be skipped, got %d events", len(s.events))
	}

	s.handleSessionUpdate(planRaw, false)
	if len(s.events) != 1 {
		t.Fatalf("expected 1 plan event, got %d", len(s.events))
	}
	ev := <-s.events
	if ev.Kind != harness.EventPlanUpdated || ev.Plan == nil || len(ev.Plan.Steps) != 4 {
		t.Fatalf("unexpected ACP plan event: %+v", ev)
	}
	if ev.Plan.Steps[0].Step != "Inspect codebase" || ev.Plan.Steps[0].Status != protocol.PlanStepCompleted ||
		ev.Plan.Steps[1].Status != protocol.PlanStepInProgress ||
		ev.Plan.Steps[2].Status != protocol.PlanStepPending ||
		ev.Plan.Steps[3].Status != protocol.PlanStepCancelled {
		t.Fatalf("unexpected ACP plan steps: %+v", ev.Plan.Steps)
	}

	// Claude TodoWrite tool call emits both tool event and normalized EventPlanUpdated.
	todoRaw := json.RawMessage(`{
		"sessionId":"a",
		"update":{
			"sessionUpdate":"tool_call",
			"toolCallId":"tc-todo-1",
			"title":"TodoWrite",
			"status":"completed",
			"rawInput":{
				"todos":[
					{"content":"Parse events","status":"completed"},
					{"content":"Render tray","status":"in_progress"}
				]
			}
		}
	}`)
	s.handleSessionUpdate(todoRaw, false)
	var sawTool, sawPlan bool
	for len(s.events) > 0 {
		e := <-s.events
		if e.Kind == harness.EventToolCompleted && e.Tool != nil && e.Tool.Name == "TodoWrite" {
			sawTool = true
		}
		if e.Kind == harness.EventPlanUpdated && e.Plan != nil && len(e.Plan.Steps) == 2 &&
			e.Plan.Steps[0].Step == "Parse events" && e.Plan.Steps[1].Status == protocol.PlanStepInProgress {
			sawPlan = true
		}
	}
	if !sawTool || !sawPlan {
		t.Fatalf("expected both TodoWrite tool event and normalized plan event: sawTool=%v sawPlan=%v", sawTool, sawPlan)
	}
}

type permissionWriter struct{ bytes.Buffer }

func (*permissionWriter) Close() error { return nil }

func TestScopedPermissionResponse(t *testing.T) {
	for _, tc := range []struct {
		name, input, scope, want string
		approve                  bool
	}{
		{"once", "null", "", "once", true},
		{"session", `{"path":"app.go"}`, protocol.ScopeSession, "allow-with-updates", true},
		{"deny", "{}", "", "deny", false},
		{"cancel", "null", "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out permissionWriter
			reader, writer := io.Pipe()
			defer writer.Close()
			rpc, _ := harness.NewStdioRPC(&out, reader)
			s := &session{provider: protocol.ProviderClaude, rpc: rpc, events: make(chan harness.Event, 1), pendingApprovals: make(map[string]pendingPerm)}
			opts := []permOption{{OptionID: "always", Kind: "allow_always"}, {OptionID: "once", Kind: "allow_once"}, {OptionID: "never", Kind: "reject_always"}}
			if tc.scope != "" {
				opts = append(opts, permOption{Kind: "allow_always", OptionID: "allow-with-updates", Name: "Yes, allow all edits during this session"})
			}
			if tc.want != "" {
				opts = append(opts, permOption{OptionID: "deny", Kind: "reject_once"})
			}
			raw, err := json.Marshal(map[string]any{"options": opts, "toolCall": map[string]any{"kind": "edit", "rawInput": json.RawMessage(tc.input)}})
			if err != nil {
				t.Fatal(err)
			}
			s.handleServerRequest(json.RawMessage("1"), "session/request_permission", raw)
			ap := (<-s.events).Approval
			if tc.scope != "" {
				if !ap.Session || !strings.Contains(ap.Details, "app.go") {
					t.Fatalf("approval: %+v", ap)
				}
			} else if ap.Session || ap.Details != "" {
				t.Fatalf("empty input rendered as %q", ap.Details)
			}
			if err := s.RespondScoped(t.Context(), ap.CorrelationID, tc.approve, protocol.ApprovalAnswer{Scope: tc.scope}); err != nil {
				t.Fatal(err)
			}
			var response struct {
				Result struct {
					Outcome struct{ Outcome, OptionID string }
				}
			}
			if err := json.Unmarshal(out.Bytes(), &response); err != nil {
				t.Fatal(err)
			}
			want := "selected"
			if tc.want == "" {
				want = "cancelled"
			}
			if got := response.Result.Outcome; got.Outcome != want || got.OptionID != tc.want {
				t.Fatalf("response: %+v", got)
			}
		})
	}
}

func TestACPApprovalSessionBoundary(t *testing.T) {
	const edit = "Yes, allow all edits during this session"
	for _, tc := range []struct {
		name                string
		provider            protocol.Provider
		kind, label, target string
		session             bool
	}{
		{"other", protocol.ProviderACP, "edit", edit, "app.go", false},
		{"settings", protocol.ProviderClaude, "edit", "Yes, and allow Claude to edit its own settings for this session", "settings.json", false},
		{"persistent", protocol.ProviderClaude, "edit", "Always allow", "app.go", false},
		{"read", protocol.ProviderClaude, "read", "Yes, during this session", "app.go", true},
		{"danger", protocol.ProviderClaude, "edit", edit, "rm -rf build", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out permissionWriter
			reader, writer := io.Pipe()
			defer writer.Close()
			rpc, _ := harness.NewStdioRPC(&out, reader)
			s := &session{provider: tc.provider, rpc: rpc, events: make(chan harness.Event, 1), pendingApprovals: make(map[string]pendingPerm)}
			raw, err := json.Marshal(map[string]any{"toolCall": map[string]string{"title": tc.target, "kind": tc.kind}, "options": []permOption{{OptionID: "allow-with-updates", Kind: "allow_always", Name: tc.label}, {OptionID: "deny", Kind: "reject_once"}}})
			if err != nil {
				t.Fatal(err)
			}
			s.handleServerRequest(json.RawMessage("1"), "session/request_permission", raw)
			ap := (<-s.events).Approval
			if ap.Session != tc.session || !ap.NoOnce {
				t.Fatalf("options: %+v", ap.ApprovalOptions)
			}
			invalid := []string{"always", ""}
			if !tc.session {
				invalid = append(invalid, protocol.ScopeSession)
			}
			for _, scope := range invalid {
				if err := s.RespondScoped(t.Context(), ap.CorrelationID, true, protocol.ApprovalAnswer{Scope: scope}); err != harness.ErrApprovalUnknown || out.Len() != 0 {
					t.Fatalf("scope %q: %v, wire=%s", scope, err, out.String())
				}
			}
			if err := s.RespondApproval(t.Context(), ap.CorrelationID, false); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), `"optionId":"deny"`) {
				t.Fatal(out.String())
			}
		})
	}
}
