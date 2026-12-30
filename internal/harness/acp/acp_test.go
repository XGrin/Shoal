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
			if f := os.Getenv("FAKE_ACP_NEW_LOG"); f != "" {
				b, _ := json.Marshal(params)
				_ = os.WriteFile(f, b, 0o600)
			}
			res := map[string]any{"sessionId": "acp-s1"}
			if rep := os.Getenv("FAKE_ACP_NEW_REPORT_MODEL"); rep != "" {
				res["configOptions"] = []map[string]any{
					{"id": "model", "type": "select", "currentValue": rep},
				}
			}
			write(map[string]any{"jsonrpc": "2.0", "id": id, "result": res})
		case "session/set_config_option":
			if f := os.Getenv("FAKE_ACP_MODEL_LOG"); f != "" {
				b, _ := json.Marshal(params)
				_ = os.WriteFile(f, b, 0o600)
			}
			val, _ := params["value"].(string)
			if rej := os.Getenv("FAKE_ACP_REJECT_MODEL"); rej != "" && rej == val {
				write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32602, "message": "model not available: " + val}})
				continue
			}
			current := val
			if forced := os.Getenv("FAKE_ACP_FORCE_MODEL"); forced != "" {
				current = forced
			}
			write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{
				"configOptions": []map[string]any{
					{"id": "model", "type": "select", "currentValue": current},
				},
			}})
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

func TestACPDisableToolsIsolationAndUnsupportedProvider(t *testing.T) {
	// 1. Generic non-Claude ACP provider cannot guarantee tool-free isolation -> fail closed.
	generic := &Adapter{cfg: Config{
		Provider: protocol.ProviderACP,
		Binary:   os.Args[0],
		Args:     []string{"-test.run=TestHelperFakeACP"},
	}}
	if _, err := generic.Start(t.Context(), harness.StartOptions{
		CWD:            t.TempDir(),
		PermissionMode: protocol.PermReadOnly,
		DisableTools:   true,
		ExtraEnv:       []string{"GO_WANT_FAKE_ACP=1"},
	}); !errors.Is(err, harness.ErrToolIsolationUnsupported) {
		t.Fatalf("expected ErrToolIsolationUnsupported for generic ACP provider, got %v", err)
	}

	// 2. Claude ACP sends explicit tool-disabling session/new _meta options and auto-denies permissions.
	claude := &Adapter{cfg: Config{
		Provider: protocol.ProviderClaude,
		Binary:   os.Args[0],
		Args:     []string{"-test.run=TestHelperFakeACP"},
	}}
	newLog := t.TempDir() + "/acp-new.json"
	ps, err := claude.Start(t.Context(), harness.StartOptions{
		CWD:            t.TempDir(),
		Model:          "claude-3-5-haiku-latest",
		PermissionMode: protocol.PermReadOnly,
		DisableTools:   true,
		ExtraEnv:       []string{"GO_WANT_FAKE_ACP=1", "FAKE_ACP_NEW_LOG=" + newLog},
	})
	if err != nil {
		t.Fatalf("claude ACP Start(DisableTools): %v", err)
	}
	defer ps.Close()

	raw, err := os.ReadFile(newLog)
	if err != nil {
		t.Fatalf("read session/new log: %v", err)
	}
	var params map[string]any
	if err := json.Unmarshal(raw, &params); err != nil {
		t.Fatalf("unmarshal session/new params: %v", err)
	}
	meta, _ := params["_meta"].(map[string]any)
	if meta == nil || meta["disableBuiltInTools"] != true {
		t.Fatalf("expected _meta.disableBuiltInTools=true, got %s", raw)
	}
	cc, _ := meta["claudeCode"].(map[string]any)
	ccOpts, _ := cc["options"].(map[string]any)
	toolsArr, ok := ccOpts["tools"].([]any)
	if !ok || len(toolsArr) != 0 {
		t.Fatalf("expected empty claudeCode.options.tools, got %v", ccOpts["tools"])
	}
	sourcesArr, ok := ccOpts["settingSources"].([]any)
	if !ok || len(sourcesArr) != 0 {
		t.Fatalf("expected empty claudeCode.options.settingSources, got %v", ccOpts["settingSources"])
	}
	if ccOpts["strictMcpConfig"] != true || ccOpts["persistSession"] != false || ccOpts["allowDangerouslySkipPermissions"] != false {
		t.Fatalf("unexpected claudeCode.options isolation flags: %+v", ccOpts)
	}

	// Verify disableTools session immediately rejects a workspace read permission request.
	var out permissionWriter
	reader, writer := io.Pipe()
	defer writer.Close()
	rpc, _ := harness.NewStdioRPC(&out, reader)
	s := &session{
		provider:         protocol.ProviderClaude,
		disableTools:     true,
		rpc:              rpc,
		events:           make(chan harness.Event, 2),
		pendingApprovals: make(map[string]pendingPerm),
	}
	reqRaw, _ := json.Marshal(map[string]any{
		"toolCall": map[string]string{"title": "Read private.env", "kind": "read"},
		"options":  []permOption{{OptionID: "allow", Kind: "allow_once"}, {OptionID: "deny", Kind: "reject_once"}},
	})
	s.handleServerRequest(json.RawMessage("1"), "session/request_permission", reqRaw)
	if len(s.events) != 0 {
		t.Fatalf("disableTools ACP session should not emit approval events, got %d", len(s.events))
	}
	if !strings.Contains(out.String(), `"optionId":"deny"`) {
		t.Fatalf("expected immediate reject_once response, got %s", out.String())
	}

	// 3. Normal Claude ACP session does not inject _meta tool-disabling overrides and keeps PermAsk boundary.
	normLog := t.TempDir() + "/acp-norm.json"
	normSess, err := claude.Start(t.Context(), harness.StartOptions{
		CWD:            t.TempDir(),
		PermissionMode: protocol.PermAsk,
		ExtraEnv:       []string{"GO_WANT_FAKE_ACP=1", "FAKE_ACP_NEW_LOG=" + normLog},
	})
	if err != nil {
		t.Fatalf("claude ACP Start(normal): %v", err)
	}
	defer normSess.Close()
	normRaw, _ := os.ReadFile(normLog)
	var normParams map[string]any
	_ = json.Unmarshal(normRaw, &normParams)
	if _, hasMeta := normParams["_meta"]; hasMeta {
		t.Fatalf("normal ACP session should not set disable-tools _meta: %s", normRaw)
	}
	if _, err := claude.Start(t.Context(), harness.StartOptions{
		CWD:            t.TempDir(),
		PermissionMode: protocol.PermReadOnly,
		ExtraEnv:       []string{"GO_WANT_FAKE_ACP=1"},
	}); err == nil {
		t.Fatal("normal ACP session should still reject unsupported PermReadOnly")
	}
}

func TestACPModelSelectionAdoptedAndRejected(t *testing.T) {
	claude := &Adapter{cfg: Config{
		Provider: protocol.ProviderClaude,
		Binary:   os.Args[0],
		Args:     []string{"-test.run=TestHelperFakeACP"},
	}}

	// 1. Non-default model (claude-opus-4-6) is passed via _meta.claudeCode.options.model
	// and explicitly confirmed via session/set_config_option when session/new does not confirm it.
	newLog := t.TempDir() + "/new.json"
	modelLog := t.TempDir() + "/model.json"
	ps, err := claude.Start(t.Context(), harness.StartOptions{
		CWD:            t.TempDir(),
		Model:          "claude-opus-4-6",
		PermissionMode: protocol.PermReadOnly,
		DisableTools:   true,
		ExtraEnv: []string{
			"GO_WANT_FAKE_ACP=1",
			"FAKE_ACP_NEW_LOG=" + newLog,
			"FAKE_ACP_MODEL_LOG=" + modelLog,
			"FAKE_ACP_NEW_REPORT_MODEL=claude-sonnet-4-6",
		},
	})
	if err != nil {
		t.Fatalf("claude Start with non-default model: %v", err)
	}
	defer ps.Close()

	newRaw, err := os.ReadFile(newLog)
	if err != nil {
		t.Fatalf("read session/new log: %v", err)
	}
	var newParams map[string]any
	_ = json.Unmarshal(newRaw, &newParams)
	meta, _ := newParams["_meta"].(map[string]any)
	cc, _ := meta["claudeCode"].(map[string]any)
	ccOpts, _ := cc["options"].(map[string]any)
	if ccOpts["model"] != "claude-opus-4-6" {
		t.Fatalf("expected _meta.claudeCode.options.model=claude-opus-4-6, got %s", newRaw)
	}

	modelRaw, err := os.ReadFile(modelLog)
	if err != nil {
		t.Fatalf("expected session/set_config_option call: %v", err)
	}
	var setParams map[string]any
	_ = json.Unmarshal(modelRaw, &setParams)
	if setParams["configId"] != "model" || setParams["value"] != "claude-opus-4-6" {
		t.Fatalf("unexpected session/set_config_option params: %s", modelRaw)
	}

	// 2. When ACP rejects the requested model, Start must fail explicitly instead of falling back silently.
	if _, err := claude.Start(t.Context(), harness.StartOptions{
		CWD:            t.TempDir(),
		Model:          "claude-opus-4-6",
		PermissionMode: protocol.PermReadOnly,
		DisableTools:   true,
		ExtraEnv: []string{
			"GO_WANT_FAKE_ACP=1",
			"FAKE_ACP_REJECT_MODEL=claude-opus-4-6",
		},
	}); err == nil {
		t.Fatal("expected Start to fail when ACP rejects requested model")
	}

	// 3. When ACP silently ignores the switch and keeps default Sonnet, Start must detect and fail.
	if _, err := claude.Start(t.Context(), harness.StartOptions{
		CWD:            t.TempDir(),
		Model:          "claude-opus-4-6",
		PermissionMode: protocol.PermReadOnly,
		DisableTools:   true,
		ExtraEnv: []string{
			"GO_WANT_FAKE_ACP=1",
			"FAKE_ACP_FORCE_MODEL=claude-sonnet-4-6",
		},
	}); err == nil {
		t.Fatal("expected Start to fail when ACP silently retains a different model")
	}

	// 4. Model matching helper distinguishes aliases from mismatched families/versions.
	if !acpModelMatches("claude-opus-4-6", "opus") || !acpModelMatches("claude-opus-4-6", "claude-opus-4-6[1m]") {
		t.Fatal("expected opus family/context alias to match")
	}
	if acpModelMatches("claude-opus-4-6", "claude-sonnet-4-6") || acpModelMatches("claude-opus-4-6", "default") || acpModelMatches("claude-opus-4-6", "claude-opus-4-5") {
		t.Fatal("mismatched model family, default, or version must not match")
	}
}
