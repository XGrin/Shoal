package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

// TestHelperFakeCodex runs as a fake codex app-server subprocess when GO_WANT_FAKE_CODEX=1.
func TestHelperFakeCodex(t *testing.T) {
	if os.Getenv("GO_WANT_FAKE_CODEX") != "1" {
		return
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(os.Stdout)
	var writeMu sync.Mutex
	write := func(v any) {
		writeMu.Lock()
		_ = enc.Encode(v)
		writeMu.Unlock()
	}

	archivedOnce := true
	waitingApproval := false
	waitingCancel := false
	turnSeq := 0
	activeTurn := ""
	var approvalRespCh = make(chan string, 1)

	for sc.Scan() {
		var msg map[string]any
		if err := json.Unmarshal(sc.Bytes(), &msg); err != nil {
			continue
		}
		method, _ := msg["method"].(string)
		id := msg["id"]
		params, _ := msg["params"].(map[string]any)

		// Handle response from client to our server-to-client approval request.
		if method == "" && id != nil {
			if waitingApproval {
				res, _ := msg["result"].(map[string]any)
				dec, _ := res["decision"].(string)
				select {
				case approvalRespCh <- dec:
				default:
				}
			}
			continue
		}

		switch method {
		case "initialize":
			res := map[string]any{"serverInfo": map[string]any{"name": "fake-codex"}}
			if ua := os.Getenv("FAKE_CODEX_USER_AGENT"); ua != "" {
				res["userAgent"] = ua
			}
			write(map[string]any{"jsonrpc": "2.0", "id": id, "result": res})
		case "initialized":
			// notification
		case "config/read":
			mcps := map[string]any{}
			if names := os.Getenv("FAKE_CODEX_MCP_SERVERS"); names != "" {
				for name := range strings.SplitSeq(names, ",") {
					if name = strings.TrimSpace(name); name != "" {
						mcps[name] = map[string]any{"command": "/usr/bin/false"}
					}
				}
			}
			write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{
				"config": map[string]any{"mcp_servers": mcps},
			}})
		case "model/list":
			write(map[string]any{
				"jsonrpc": "2.0", "id": id,
				"result": map[string]any{
					"data": []map[string]any{
						{
							"id": "gpt-6.2-sol", "displayName": "GPT-6.2-Sol", "isDefault": true, "hidden": false,
							"defaultReasoningEffort": "low",
							"supportedReasoningEfforts": []map[string]any{
								{"reasoningEffort": "low"}, {"reasoningEffort": "medium"}, {"reasoningEffort": "high"},
								{"reasoningEffort": "xhigh"}, {"reasoningEffort": "max"}, {"reasoningEffort": "ultra"},
							},
						},
						{
							"id": "gpt-6.2-astra", "displayName": "GPT-6.2-Astra", "isDefault": false, "hidden": false,
							"defaultReasoningEffort": "low",
							"supportedReasoningEfforts": []map[string]any{
								{"reasoningEffort": "low"}, {"reasoningEffort": "high"}, {"reasoningEffort": "max"},
							},
						},
					},
				},
			})
		case "thread/start":
			if f := os.Getenv("FAKE_CODEX_START_LOG"); f != "" {
				b, _ := json.Marshal(params)
				_ = os.WriteFile(f, b, 0o600)
			}
			if errMsg := os.Getenv("FAKE_CODEX_FAIL_START"); errMsg != "" {
				write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32600, "message": errMsg}})
				continue
			}
			write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"thread": map[string]any{"id": "th-1"}}})
		case "thread/resume":
			if f := os.Getenv("FAKE_CODEX_RESUME_LOG"); f != "" {
				b, _ := json.Marshal(params)
				_ = os.WriteFile(f, b, 0o600)
			}
			tid, _ := params["threadId"].(string)
			if tid == "th-archived" && archivedOnce {
				archivedOnce = false
				write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32000, "message": "thread is archived"}})
			} else {
				write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"thread": map[string]any{"id": tid, "turns": []map[string]string{{"id": "turn-1"}, {"id": "turn-2"}}}}})
			}
		case "thread/revert":
			if params["beforeTurnId"] != "turn-2" || params["threadId"] != "th-1" {
				return
			}
			write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"thread": map[string]any{"id": "th-1"}}})
		case "thread/unarchive":
			write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{}})
		case "turn/start":
			tid, _ := params["threadId"].(string)
			if tid == "" {
				tid = "th-1"
			}
			text := ""
			if inputs, ok := params["input"].([]any); ok && len(inputs) > 0 {
				if first, ok := inputs[0].(map[string]any); ok {
					text, _ = first["text"].(string)
				}
			}
			turnSeq++
			activeTurn = fmt.Sprintf("turn-%d", turnSeq)
			msgID := fmt.Sprintf("msg-%d", turnSeq)
			curTurn := activeTurn
			write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"turn": map[string]any{"id": curTurn}}})
			write(map[string]any{"jsonrpc": "2.0", "method": "turn/started", "params": map[string]any{"threadId": tid, "turn": map[string]any{"id": curTurn}}})

			switch text {
			case "with-reasoning":
				write(map[string]any{"jsonrpc": "2.0", "method": "item/reasoning/summaryTextDelta", "params": map[string]any{"threadId": tid, "itemId": "rs-1", "delta": "Inspecting workspace"}})
				write(map[string]any{"jsonrpc": "2.0", "method": "item/reasoning/summaryPartAdded", "params": map[string]any{"threadId": tid, "itemId": "rs-1"}})
				write(map[string]any{"jsonrpc": "2.0", "method": "item/reasoning/summaryTextDelta", "params": map[string]any{"threadId": tid, "itemId": "rs-1", "delta": "Planning response"}})
				write(map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{
					"threadId": tid,
					"item":     map[string]any{"id": "rs-1", "type": "reasoning", "summary": []string{"Inspecting workspace", "Planning response"}},
				}})
				write(map[string]any{"jsonrpc": "2.0", "method": "item/agentMessage/delta", "params": map[string]any{"threadId": tid, "itemId": msgID, "delta": "final codex answer"}})
				write(map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{"threadId": tid, "item": map[string]any{"id": msgID, "type": "agentMessage", "text": "final codex answer"}}})
				write(map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{"threadId": tid, "turn": map[string]any{"id": curTurn, "status": "completed"}}})
			case "crash":
				fmt.Fprintln(os.Stderr, "simulated fatal crash")
				os.Exit(2)
			case "crash-after-stdout-close":
				_ = os.Stdout.Close()
				time.Sleep(30 * time.Millisecond)
				fmt.Fprintln(os.Stderr, "delayed fatal stderr")
				os.Exit(2)
			case "cancel-me":
				waitingCancel = true
				write(map[string]any{"jsonrpc": "2.0", "method": "item/agentMessage/delta", "params": map[string]any{"threadId": tid, "itemId": msgID, "delta": "starting..."}})
			case "steer-me":
				write(map[string]any{"jsonrpc": "2.0", "method": "item/agentMessage/delta", "params": map[string]any{"threadId": tid, "itemId": msgID, "delta": "working..."}})
			case "need-approval":
				waitingApproval = true
				write(map[string]any{"jsonrpc": "2.0", "method": "item/started", "params": map[string]any{
					"threadId": tid,
					"item":     map[string]any{"id": "cmd-1", "type": "commandExecution", "command": "go test ./...", "status": "inProgress"},
				}})
				// Server-to-client approval request
				write(map[string]any{"jsonrpc": "2.0", "id": "srv-1", "method": "item/commandExecution/requestApproval", "params": map[string]any{
					"command": "go test ./...",
					"reason":  "Run test suite",
				}})
				go func() {
					dec := <-approvalRespCh
					write(map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{
						"threadId": tid,
						"item":     map[string]any{"id": "cmd-1", "type": "commandExecution", "command": "go test ./...", "aggregatedOutput": "decision=" + dec, "status": "completed"},
					}})
					write(map[string]any{"jsonrpc": "2.0", "method": "item/agentMessage/delta", "params": map[string]any{"threadId": tid, "itemId": msgID, "delta": "done:" + dec}})
					write(map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{"threadId": tid, "item": map[string]any{"id": msgID, "type": "agentMessage", "text": "done:" + dec}}})
					write(map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{"threadId": tid, "turn": map[string]any{"id": curTurn, "status": "completed"}}})
				}()
			default:
				effort, _ := params["effort"].(string)
				reply := "hello codex"
				if effort != "" {
					reply = "hello codex effort=" + effort
				}
				fmt.Fprintln(os.Stdout, "harmless log line")
				write(map[string]any{"jsonrpc": "2.0", "method": "item/agentMessage/delta", "params": map[string]any{"threadId": tid, "itemId": msgID, "delta": "hello "}})
				write(map[string]any{"jsonrpc": "2.0", "method": "item/agentMessage/delta", "params": map[string]any{"threadId": tid, "itemId": msgID, "delta": reply[len("hello "):]}})
				write(map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{"threadId": tid, "item": map[string]any{"id": msgID, "type": "agentMessage", "text": reply}}})
				write(map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{"threadId": tid, "turn": map[string]any{"id": curTurn, "status": "completed"}}})
			}
		case "turn/steer":
			if f := os.Getenv("FAKE_CODEX_STEER_LOG"); f != "" {
				b, _ := json.Marshal(params)
				_ = os.WriteFile(f, b, 0o600)
			}
			expected, _ := params["expectedTurnId"].(string)
			if expected == "" || expected != activeTurn {
				write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32600, "message": "expectedTurnId does not match active turn"}})
				continue
			}
			write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"turnId": activeTurn}})
			steeredMsgID := fmt.Sprintf("msg-steered-%d", turnSeq)
			write(map[string]any{"jsonrpc": "2.0", "method": "item/agentMessage/delta", "params": map[string]any{"threadId": "th-1", "itemId": steeredMsgID, "delta": "steered ok"}})
			write(map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{"threadId": "th-1", "item": map[string]any{"id": steeredMsgID, "type": "agentMessage", "text": "steered ok"}}})
			write(map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{"threadId": "th-1", "turn": map[string]any{"id": activeTurn, "status": "completed"}}})
			activeTurn = ""
		case "turn/interrupt":
			write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{}})
			if waitingCancel {
				waitingCancel = false
				write(map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{"threadId": "th-1", "turn": map[string]any{"id": activeTurn, "status": "interrupted"}}})
			}
		}
	}
	os.Exit(0)
}

func fakeCodexAdapter(t *testing.T) *Adapter {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	return NewAdapter(Config{
		Binary: exe,
		Args:   []string{"-test.run=^TestHelperFakeCodex$"},
	})
}

func TestCodexAdapterStreamApprovalCancelResumeAndCrash(t *testing.T) {
	ad := fakeCodexAdapter(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 0. Dynamic model/list discovery
	exe, _ := os.Executable()
	models, err := probeCodexModels(ctx, exe, []string{"-test.run=^TestHelperFakeCodex$"}, []string{"GO_WANT_FAKE_CODEX=1"})
	if err != nil {
		t.Fatalf("probeCodexModels: %v", err)
	}
	if len(models) != 2 || models[0].ID != "gpt-6.2-sol" || !models[0].IsDefault || len(models[0].SupportedReasoningEffort) != 6 {
		t.Fatalf("unexpected probed codex models: %+v", models)
	}

	// 1. Start + approval + streaming completion
	sess, err := ad.Start(ctx, harness.StartOptions{
		CWD:            t.TempDir(),
		PermissionMode: protocol.PermAsk,
		ExtraEnv:       []string{"GO_WANT_FAKE_CODEX=1"},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer sess.Close()
	if sess.ProviderSessionID() != "th-1" {
		t.Fatalf("expected thread id th-1, got %q", sess.ProviderSessionID())
	}

	if err := sess.Prompt(ctx, harness.PromptInput{Text: "need-approval"}); err != nil {
		t.Fatalf("Prompt: %v", err)
	}

	var sawTool, sawApprove, sawCompleted bool
	var finalMsg string
	for !sawCompleted {
		select {
		case ev := <-sess.Events():
			switch ev.Kind {
			case harness.EventToolStarted:
				sawTool = true
			case harness.EventApprovalRequested:
				sawApprove = true
				if err := sess.RespondApproval(ctx, ev.Approval.CorrelationID, true); err != nil {
					t.Fatalf("RespondApproval: %v", err)
				}
			case harness.EventMessageCompleted:
				finalMsg = ev.Text
			case harness.EventTurnCompleted:
				sawCompleted = true
			case harness.EventTurnFailed:
				t.Fatalf("unexpected failure: %s", ev.Error)
			}
		case <-ctx.Done():
			t.Fatal("timeout waiting for approval turn")
		}
	}
	if !sawTool || !sawApprove || finalMsg != "done:accept" {
		t.Fatalf("unexpected flow results: tool=%v approve=%v msg=%q", sawTool, sawApprove, finalMsg)
	}

	// 2. Cancel active turn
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

	// 3. Resume archived thread (verifies thread/unarchive fallback)
	resumed, err := ad.Resume(ctx, harness.ResumeOptions{
		StartOptions:      harness.StartOptions{CWD: t.TempDir(), ExtraEnv: []string{"GO_WANT_FAKE_CODEX=1"}},
		ProviderSessionID: "th-archived",
	})
	if err != nil {
		t.Fatalf("Resume archived thread: %v", err)
	}
	defer resumed.Close()
	if resumed.ProviderSessionID() != "th-archived" {
		t.Fatalf("expected resumed id th-archived, got %q", resumed.ProviderSessionID())
	}

	// 3b. Verify ReasoningEffort is forwarded to codex turn/start ("effort": "max")
	if err := resumed.Prompt(ctx, harness.PromptInput{Text: "hello", ReasoningEffort: "max"}); err != nil {
		t.Fatalf("Prompt with reasoning effort: %v", err)
	}
	var gotEffortMsg string
	for ev := range resumed.Events() {
		if ev.Kind == harness.EventMessageCompleted {
			gotEffortMsg = ev.Text
		}
		if ev.Kind == harness.EventTurnCompleted {
			break
		}
	}
	if gotEffortMsg != "hello codex effort=max" {
		t.Fatalf("expected effort=max echoed from codex turn/start, got %q", gotEffortMsg)
	}

	// 4. Crash emits EventTurnFailed with stderr tail
	if err := resumed.Prompt(ctx, harness.PromptInput{Text: "crash"}); err != nil {
		t.Fatalf("Prompt crash: %v", err)
	}
	for ev := range resumed.Events() {
		if ev.Kind == harness.EventTurnFailed {
			if !strings.Contains(ev.Error, "simulated fatal crash") {
				t.Fatalf("expected stderr crash detail, got %q", ev.Error)
			}
			return
		}
	}
	t.Fatal("expected EventTurnFailed on subprocess crash")
}

func TestCodexReasoningSummaryStreamingAndCompletion(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ad := fakeCodexAdapter(t)
	sess, err := ad.Start(ctx, harness.StartOptions{
		CWD:            t.TempDir(),
		PermissionMode: protocol.PermReadOnly,
		ExtraEnv:       []string{"GO_WANT_FAKE_CODEX=1"},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer sess.Close()

	if err := sess.Prompt(ctx, harness.PromptInput{Text: "with-reasoning"}); err != nil {
		t.Fatalf("Prompt with-reasoning: %v", err)
	}

	var thinkDeltas strings.Builder
	var thinkFinal, msgFinal string
	for ev := range sess.Events() {
		switch ev.Kind {
		case harness.EventThinkingDelta:
			thinkDeltas.WriteString(ev.Text)
		case harness.EventThinkingCompleted:
			thinkFinal = ev.Text
		case harness.EventMessageCompleted:
			msgFinal = ev.Text
		case harness.EventTurnCompleted:
			goto done
		}
	}
done:
	want := "Inspecting workspace\n\nPlanning response"
	if thinkDeltas.String() != want {
		t.Fatalf("unexpected thinking deltas: got %q, want %q", thinkDeltas.String(), want)
	}
	if thinkFinal != want {
		t.Fatalf("unexpected thinking final: got %q, want %q", thinkFinal, want)
	}
	if msgFinal != "final codex answer" {
		t.Fatalf("unexpected final message: %q", msgFinal)
	}
}

// TestRealCodexAppServerHandshake runs an opt-in smoke check against the installed codex CLI
// (initialize -> initialized -> thread/start -> graceful Close) when SHOAL_SMOKE_CODEX=1.
func TestRealCodexAppServerHandshake(t *testing.T) {
	if os.Getenv("SHOAL_SMOKE_CODEX") != "1" {
		t.Skip("set SHOAL_SMOKE_CODEX=1 to run real codex app-server smoke")
	}
	ad := NewAdapter(Config{})
	if !ad.Capabilities().Available {
		t.Fatalf("codex binary not available")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	sess, err := ad.Start(ctx, harness.StartOptions{
		CWD:            t.TempDir(),
		PermissionMode: protocol.PermReadOnly,
		Delegation:     &harness.DelegationTools{}, SessionTools: &harness.SessionTools{},
	})
	if err != nil {
		t.Fatalf("real codex Start: %v", err)
	}
	defer sess.Close()
	if sess.ProviderSessionID() == "" {
		t.Fatalf("expected non-empty thread id from real codex app-server")
	}
	t.Logf("real codex app-server started thread_id=%s", sess.ProviderSessionID())
}

func TestFailedDelegateDetail(t *testing.T) {
	s := &session{events: make(chan harness.Event, 2)}
	s.handleNotification("item/completed", json.RawMessage(`{"item":{"type":"dynamicToolCall","id":"call","tool":"shoal_subagents_start","status":"failed","success":false,"contentItems":[{"type":"inputText","text":"permission denied"},{"type":"inputText","text":"read-only"}]}}`))
	ev := <-s.events
	if ev.Tool == nil || ev.Tool.Category != "Delegation" || ev.Tool.Status != "failed" || ev.Tool.Output != "permission denied\nread-only" {
		t.Fatalf("missing error detail: %+v", ev.Tool)
	}
	s.handleNotification("item/completed", json.RawMessage(`{"item":{"type":"dynamicToolCall","id":"call2","tool":"shoal_sessions_read","arguments":{"session_id":"sess-42"},"status":"completed","success":true,"contentItems":[{"type":"inputText","text":"{}"}]}}`))
	ev2 := <-s.events
	if ev2.Tool == nil || ev2.Tool.Category != "Sessions" || ev2.Tool.Summary != "sess-42" || ev2.Tool.Status != "completed" {
		t.Fatalf("unexpected session tool event: %+v", ev2.Tool)
	}
}

func TestCodexToolSchemasAndDynamicSessionToolDispatch(t *testing.T) {
	var names []string
	opts := harness.StartOptions{Delegation: &harness.DelegationTools{}, SessionTools: &harness.SessionTools{}}
	for _, tool := range opts.Tools() {
		raw, err := json.Marshal(tool)
		if err != nil {
			t.Fatal(err)
		}
		var meta struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(raw, &meta); err != nil || meta.Name == "" {
			t.Fatalf("invalid tool schema: %s (%v)", raw, err)
		}
		names = append(names, meta.Name)
	}
	want := []string{
		"shoal_subagents_start", "shoal_subagents_start_many", "shoal_models_list", "shoal_agents_list",
		"shoal_sessions_list", "shoal_sessions_search", "shoal_sessions_read", "shoal_github_link", "shoal_github_read", "shoal_github_unlink", "shoal_suggest_title", "shoal_plan_update",
	}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("tool names = %v, want %v", names, want)
	}
}

func TestCodexPlanAndTodoListNormalization(t *testing.T) {
	s := &session{
		threadID:        "thread-1",
		events:          make(chan harness.Event, 8),
		completedItems:  make(map[string]struct{}),
		startedThinking: make(map[string]bool),
		completedTurns:  make(map[string]struct{}),
	}

	// 1. turn/plan/updated notification
	s.handleNotification("turn/plan/updated", json.RawMessage(`{
		"threadId": "thread-1",
		"turnId": "turn-1",
		"explanation": "Executing migration",
		"plan": [
			{"step": "Inspect schema", "status": "completed"},
			{"step": "Normalize events", "status": "inProgress"},
			{"step": "Run tests", "status": "pending"}
		]
	}`))
	ev := <-s.events
	if ev.Kind != harness.EventPlanUpdated || ev.Plan == nil {
		t.Fatalf("expected EventPlanUpdated, got %+v", ev)
	}
	if ev.Plan.Explanation != "Executing migration" || len(ev.Plan.Steps) != 3 {
		t.Fatalf("unexpected plan: %+v", ev.Plan)
	}
	if ev.Plan.Steps[0].Status != protocol.PlanStepCompleted ||
		ev.Plan.Steps[1].Status != protocol.PlanStepInProgress ||
		ev.Plan.Steps[2].Status != protocol.PlanStepPending {
		t.Fatalf("unexpected step statuses: %+v", ev.Plan.Steps)
	}

	// 2. todoList item notification
	s.handleNotification("item/completed", json.RawMessage(`{
		"threadId": "thread-1",
		"item": {
			"id": "todo-1",
			"type": "todoList",
			"items": [
				{"text": "Inspect schema", "completed": true},
				{"text": "Normalize events", "status": "in_progress"},
				{"text": "Cleanup", "status": "canceled"}
			]
		}
	}`))
	ev2 := <-s.events
	if ev2.Kind != harness.EventPlanUpdated || ev2.Plan == nil || len(ev2.Plan.Steps) != 3 {
		t.Fatalf("expected todoList EventPlanUpdated with 3 steps, got %+v", ev2)
	}
	if ev2.Plan.Steps[0].Status != protocol.PlanStepCompleted ||
		ev2.Plan.Steps[1].Status != protocol.PlanStepInProgress ||
		ev2.Plan.Steps[2].Status != protocol.PlanStepCancelled {
		t.Fatalf("unexpected todoList statuses: %+v", ev2.Plan.Steps)
	}
}

func TestCodexPermissionModesAndStartParams(t *testing.T) {
	ad := fakeCodexAdapter(t)
	caps := ad.StaticCapabilities()
	wantModes := []protocol.PermissionMode{
		protocol.PermReadOnly,
		protocol.PermAsk,
		protocol.PermWorkspaceWrite,
		protocol.PermAuto,
		protocol.PermFullAccess,
	}
	if len(caps.PermissionModes) != len(wantModes) {
		t.Fatalf("codex permission modes = %v, want %v", caps.PermissionModes, wantModes)
	}
	for i := range wantModes {
		if caps.PermissionModes[i] != wantModes[i] {
			t.Fatalf("codex permission modes[%d] = %q, want %q", i, caps.PermissionModes[i], wantModes[i])
		}
	}

	cases := []struct {
		mode     protocol.PermissionMode
		policy   string
		reviewer string
		sandbox  string
	}{
		{protocol.PermAsk, "untrusted", "user", "read-only"},
		{protocol.PermWorkspaceWrite, "on-request", "user", "workspace-write"},
		{protocol.PermAuto, "on-request", "auto_review", "workspace-write"},
		{protocol.PermFullAccess, "never", "user", "danger-full-access"},
		{protocol.PermReadOnly, "untrusted", "user", "read-only"},
	}
	for _, tc := range cases {
		if got := approvalPolicyFor(tc.mode); got != tc.policy {
			t.Fatalf("approvalPolicyFor(%s) = %q, want %q", tc.mode, got, tc.policy)
		}
		if got := approvalsReviewerFor(tc.mode); got != tc.reviewer {
			t.Fatalf("approvalsReviewerFor(%s) = %q, want %q", tc.mode, got, tc.reviewer)
		}
		if got := sandboxFor(tc.mode); got != tc.sandbox {
			t.Fatalf("sandboxFor(%s) = %q, want %q", tc.mode, got, tc.sandbox)
		}
	}

	// Verify PermAuto transmits approvalsReviewer=auto_review in both thread/start and thread/resume.
	logPath := t.TempDir() + "/start.json"
	resumeLogPath := t.TempDir() + "/resume.json"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sess, err := ad.Start(ctx, harness.StartOptions{
		CWD:            t.TempDir(),
		PermissionMode: protocol.PermAuto,
		ExtraEnv:       []string{"GO_WANT_FAKE_CODEX=1", "FAKE_CODEX_START_LOG=" + logPath},
	})
	if err != nil {
		t.Fatalf("Start(PermAuto): %v", err)
	}
	_ = sess.Close()
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read start log: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal start log: %v", err)
	}
	if got["approvalPolicy"] != "on-request" || got["approvalsReviewer"] != "auto_review" || got["sandbox"] != "workspace-write" {
		t.Fatalf("unexpected thread/start params for PermAuto: %+v", got)
	}

	resumed, err := ad.Resume(ctx, harness.ResumeOptions{
		StartOptions: harness.StartOptions{
			CWD:            t.TempDir(),
			PermissionMode: protocol.PermAsk,
			ExtraEnv:       []string{"GO_WANT_FAKE_CODEX=1", "FAKE_CODEX_RESUME_LOG=" + resumeLogPath},
		},
		ProviderSessionID: "th-1",
	})
	if err != nil {
		t.Fatalf("Resume(PermAsk): %v", err)
	}
	_ = resumed.Close()
	rawResume, err := os.ReadFile(resumeLogPath)
	if err != nil {
		t.Fatalf("read resume log: %v", err)
	}
	var gotResume map[string]any
	if err := json.Unmarshal(rawResume, &gotResume); err != nil {
		t.Fatalf("unmarshal resume log: %v", err)
	}
	if gotResume["approvalPolicy"] != "untrusted" || gotResume["approvalsReviewer"] != "user" || gotResume["sandbox"] != "read-only" {
		t.Fatalf("unexpected thread/resume params for PermAsk: %+v", gotResume)
	}

	// Verify PermReadOnly automatically declines fileChange and permissions approval requests.
	var outBuf strings.Builder
	rpc, _ := harness.NewStdioRPC(&writeCloserBuf{Builder: &outBuf}, strings.NewReader(""))
	roSess := &session{
		rpc:              rpc,
		permissionMode:   protocol.PermReadOnly,
		events:           make(chan harness.Event, 4),
		pendingApprovals: make(map[string]pendingApproval),
	}
	roSess.handleRequest(json.RawMessage(`"fc-1"`), "item/fileChange/requestApproval", json.RawMessage(`{"path":"foo.go"}`))
	roSess.handleRequest(json.RawMessage(`"pm-1"`), "item/permissions/requestApproval", json.RawMessage(`{"permissions":{"write":true}}`))
	if len(roSess.events) != 0 {
		t.Fatalf("expected PermReadOnly to decline write/permissions without prompting user, got %d events", len(roSess.events))
	}
	out := outBuf.String()
	if !strings.Contains(out, `"decision":"decline"`) || !strings.Contains(out, `"permissions":{}`) {
		t.Fatalf("expected decline and empty permissions responses, got: %s", out)
	}
}

type writeCloserBuf struct {
	*strings.Builder
}

func (w *writeCloserBuf) Close() error { return nil }

func TestContextUsage(t *testing.T) {
	s := session{threadID: "a", activeTurnID: "b", turnActive: true, events: make(chan harness.Event, 2)}
	s.activeTurnID = ""
	s.handleNotification("thread/tokenUsage/updated", json.RawMessage(`{"threadId":"a","turnId":"old","tokenUsage":{"last":{"totalTokens":1}}}`))
	s.activeTurnID = "b"
	for _, turn := range []string{"old", "b"} {
		s.handleNotification("thread/tokenUsage/updated", json.RawMessage(fmt.Sprintf(`{"threadId":"a","turnId":%q,"tokenUsage":{"last":{"totalTokens":42},"total":{"totalTokens":900},"modelContextWindow":100}}`, turn)))
	}
	if len(s.events) != 1 {
		t.Fatal("usage routed to wrong turn")
	}
	ev := <-s.events
	if ev.Kind != harness.EventContextUsage || ev.Usage.Tokens == nil || *ev.Usage.Tokens != 42 || ev.Usage.Window != 100 {
		t.Fatal("wrong occupancy")
	}
}

func TestCodexCommandExecutionExitCode(t *testing.T) {
	s := &session{threadID: "t1", turnActive: true, events: make(chan harness.Event, 8)}

	s.handleNotification("item/started", json.RawMessage(`{"threadId":"t1","item":{"id":"c0","type":"commandExecution","command":"true","status":"inProgress","exitCode":0}}`))
	s.handleNotification("item/completed", json.RawMessage(`{"threadId":"t1","item":{"id":"c0","type":"commandExecution","command":"true","status":"completed","aggregatedOutput":"","exitCode":0}}`))
	s.handleNotification("item/completed", json.RawMessage(`{"threadId":"t1","item":{"id":"c1","type":"commandExecution","command":"false","status":"failed","aggregatedOutput":"boom","exitCode":1}}`))
	s.handleNotification("item/completed", json.RawMessage(`{"threadId":"t1","item":{"id":"c2","type":"command_execution","command":"exit 2","status":"failed","output":"","exit_code":2}}`))
	s.handleNotification("item/completed", json.RawMessage(`{"threadId":"t1","item":{"id":"c3","type":"commandExecution","command":"echo hi","status":"completed","aggregatedOutput":"exit status 1","exitCode":null}}`))

	evs := make([]harness.Event, 0, 5)
	for len(evs) < 5 {
		evs = append(evs, <-s.events)
	}
	if evs[0].Kind != harness.EventToolStarted || evs[0].Tool == nil || evs[0].Tool.ExitCode != nil {
		t.Fatalf("started command must not carry exit code: %+v", evs[0].Tool)
	}
	if evs[1].Kind != harness.EventToolCompleted || evs[1].Tool == nil || evs[1].Tool.ExitCode == nil || *evs[1].Tool.ExitCode != 0 {
		t.Fatalf("expected exit code 0 on c0: %+v", evs[1].Tool)
	}
	if evs[2].Tool == nil || evs[2].Tool.ExitCode == nil || *evs[2].Tool.ExitCode != 1 || evs[2].Tool.Status != "failed" {
		t.Fatalf("expected exit code 1 failed on c1: %+v", evs[2].Tool)
	}
	if evs[3].Tool == nil || evs[3].Tool.ExitCode == nil || *evs[3].Tool.ExitCode != 2 {
		t.Fatalf("expected snake_case exit_code 2 on c2: %+v", evs[3].Tool)
	}
	if evs[4].Tool == nil || evs[4].Tool.ExitCode != nil {
		t.Fatalf("expected nil exit code when null/omitted on c3: %+v", evs[4].Tool)
	}
}

func TestCodexCrashWaitsForStderrDrain(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ad := fakeCodexAdapter(t)
	sess, err := ad.Start(ctx, harness.StartOptions{
		CWD:            t.TempDir(),
		PermissionMode: protocol.PermAsk,
		ExtraEnv:       []string{"GO_WANT_FAKE_CODEX=1"},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer sess.Close()

	if err := sess.Prompt(ctx, harness.PromptInput{Text: "crash-after-stdout-close"}); err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	for ev := range sess.Events() {
		if ev.Kind == harness.EventTurnFailed {
			if !strings.Contains(ev.Error, "delayed fatal stderr") {
				t.Fatalf("expected delayed stderr crash detail, got %q", ev.Error)
			}
			return
		}
	}
	t.Fatal("expected EventTurnFailed on subprocess crash")
}

func TestCommandApprovalSessionScope(t *testing.T) {
	const method = "item/commandExecution/requestApproval"
	p := map[string]any{"command": "pwd", "proposedExecpolicyAmendment": []any{"pwd"}, "availableDecisions": []any{"accept", "decline", map[string]any{"acceptWithExecpolicyAmendment": map[string]any{}}}}
	if got := codexOptions(method, p); got.Session || got.NoOnce {
		t.Fatalf("unexpected choices: %+v", got)
	}
	p["availableDecisions"] = []any{"accept", "acceptForSession", "decline"}
	if !codexOptions(method, p).Session {
		t.Fatal("session choice missing")
	}
	p["kind"] = "humanCommand"
	if codexOptions(method, p).Session {
		t.Fatal("managed checkpoint must prompt each time")
	}
}

func TestServerRequestResolvedWithdrawsMatchingApproval(t *testing.T) {
	s := &session{threadID: "main", events: make(chan harness.Event, 4), pendingApprovals: make(map[string]pendingApproval)}
	s.handleRequest(json.RawMessage("42"), "item/commandExecution/requestApproval", json.RawMessage(`{"threadId":"main","command":"pwd"}`))
	request := <-s.events
	s.handleNotification("serverRequest/resolved", json.RawMessage(`{"threadId":"other","requestId":42}`))
	if len(s.events) != 0 {
		t.Fatal("other thread withdrew approval")
	}
	for range 2 {
		s.handleNotification("serverRequest/resolved", json.RawMessage(`{"threadId":"main","requestId":42}`))
	}
	if len(s.events) != 1 || len(s.pendingApprovals) != 0 {
		t.Fatal("expected exactly one withdrawal")
	}
	if ev := <-s.events; ev.Kind != harness.EventApprovalWithdrawn || ev.Approval.CorrelationID != request.Approval.CorrelationID {
		t.Fatalf("withdrawal: %+v", ev)
	}
}

func TestApprovalScopeRetry(t *testing.T) {
	const command = "item/commandExecution/requestApproval"
	const sessionChoices = `"availableDecisions":["accept","acceptForSession","decline"]`
	for _, tc := range []struct {
		name, method, params, want string
		session                    bool
	}{
		{"missing", command, `{"command":"pwd"}`, "accept", false},
		{"once", command, `{"command":"pwd","availableDecisions":["accept","decline"]}`, "accept", false},
		{"additional", command, `{"command":"pwd","additionalPermissions":{},` + sessionChoices + `}`, "accept", false},
		{"network", command, `{"command":"pwd","networkApprovalContext":{},` + sessionChoices + `}`, "accept", false},
		{"high", command, `{"command":"pwd","risk":"high",` + sessionChoices + `}`, "accept", false},
		{"empty", command, `{"command":" ",` + sessionChoices + `}`, "accept", false},
		{"command", command, `{"command":"pwd",` + sessionChoices + `}`, "acceptForSession", true},
		{"file", "item/fileChange/requestApproval", `{"path":"a.go"}`, "acceptForSession", true},
		{"permissions", "item/permissions/requestApproval", `{"permissions":{"network":{}}}`, "session", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out strings.Builder
			rpc, _ := harness.NewStdioRPC(&writeCloserBuf{Builder: &out}, strings.NewReader(""))
			s := &session{rpc: rpc, events: make(chan harness.Event, 1), pendingApprovals: make(map[string]pendingApproval)}
			s.handleRequest(json.RawMessage("1"), tc.method, json.RawMessage(tc.params))
			ap := (<-s.events).Approval
			if ap.Session != tc.session {
				t.Errorf("session=%v, want %v", ap.Session, tc.session)
			}
			respond := func(scope string) error {
				return s.RespondScoped(t.Context(), ap.CorrelationID, true, protocol.ApprovalAnswer{Scope: scope})
			}
			bad, valid := protocol.ScopeSession, ""
			if tc.session {
				bad, valid = "always", protocol.ScopeSession
			}
			if err := respond(bad); err != harness.ErrApprovalUnknown || out.Len() != 0 {
				t.Fatalf("invalid grant: %v, wire=%s", err, out.String())
			}
			if err := respond(valid); err != nil {
				t.Fatal(err)
			}
			var msg struct {
				Result struct{ Decision, Scope string }
			}
			if err := json.Unmarshal([]byte(out.String()), &msg); err != nil {
				t.Fatal(err)
			}
			if msg.Result.Decision+msg.Result.Scope != tc.want {
				t.Fatal(out.String())
			}
		})
	}
}

func TestUserQuestionResponseAndWithdrawal(t *testing.T) {
	var out strings.Builder
	rpc, _ := harness.NewStdioRPC(&writeCloserBuf{Builder: &out}, strings.NewReader(""))
	s := &session{rpc: rpc, threadID: "main", events: make(chan harness.Event, 4)}
	raw := json.RawMessage(`{"threadId":"main","isBlocking":false,"autoResolutionMs":1000,"questions":[{"id":"f","header":"UI","question":"Framework","isOther":true,"options":[{"label":"Vue","description":"Fast"}]}]}`)
	s.handleRequest(json.RawMessage("1"), "item/tool/requestUserInput", raw)
	req := (<-s.events).Question
	if req.Timeout != time.Second || !req.Questions[0].Other || req.Questions[0].Options[0].Description != "Fast" {
		t.Fatal(req)
	}
	if err := req.Reply(protocol.UserQuestion{QuestionResponse: protocol.QuestionResponse{Answers: map[string]protocol.Answer{"f": {Custom: "Svelte"}}}}); err != nil || !strings.Contains(out.String(), `"answers":{"f":{"answers":["Svelte"]}}`) {
		t.Fatal(out.String(), err)
	}
	s.handleRequest(json.RawMessage("2"), "item/tool/requestUserInput", raw)
	<-s.events
	s.handleNotification("serverRequest/resolved", json.RawMessage(`{"requestId":2}`))
	if len(s.events) != 1 || (<-s.events).Kind != harness.EventQuestionWithdrawn {
		t.Fatal("withdrawal missing")
	}
}

func TestCodexRewind(t *testing.T) {
	ad := fakeCodexAdapter(t)
	ps, err := ad.Resume(t.Context(), harness.ResumeOptions{StartOptions: harness.StartOptions{CWD: t.TempDir(), ExtraEnv: []string{"GO_WANT_FAKE_CODEX=1"}, RewindCursor: "turn-2"}, ProviderSessionID: "th-1"})
	if err != nil {
		t.Fatal(err)
	}
	defer ps.Close()
	if ps.ProviderSessionID() != "th-1" {
		t.Fatal("thread changed")
	}
}

func TestCodexDisableToolsStartAndAutoDecline(t *testing.T) {
	ad := fakeCodexAdapter(t)
	startLog := t.TempDir() + "/start.json"
	ps, err := ad.Start(t.Context(), harness.StartOptions{
		CWD:            t.TempDir(),
		Model:          "gpt-5-mini",
		PermissionMode: protocol.PermFullAccess, // must be forced down to read-only when DisableTools=true
		DisableTools:   true,
		SessionTools:   &harness.SessionTools{},
		Delegation:     &harness.DelegationTools{},
		ExtraEnv:       []string{"GO_WANT_FAKE_CODEX=1", "FAKE_CODEX_START_LOG=" + startLog, "FAKE_CODEX_MCP_SERVERS=user_mcp"},
	})
	if err != nil {
		t.Fatalf("codex Start(DisableTools): %v", err)
	}
	defer ps.Close()

	raw, err := os.ReadFile(startLog)
	if err != nil {
		t.Fatalf("read thread/start log: %v", err)
	}
	var params map[string]any
	if err := json.Unmarshal(raw, &params); err != nil {
		t.Fatalf("unmarshal thread/start params: %v", err)
	}
	if params["ephemeral"] != true {
		t.Fatalf("expected ephemeral=true, got %v", params["ephemeral"])
	}
	if params["sandbox"] != "read-only" || params["approvalPolicy"] != "untrusted" {
		t.Fatalf("expected read-only/untrusted, got sandbox=%v approvalPolicy=%v", params["sandbox"], params["approvalPolicy"])
	}
	if _, hasDyn := params["dynamicTools"]; hasDyn {
		t.Fatalf("expected no dynamicTools when DisableTools=true, got %v", params["dynamicTools"])
	}
	cfg, _ := params["config"].(map[string]any)
	if cfg == nil || cfg["web_search"] != "disabled" {
		t.Fatalf("expected config.web_search=disabled, got %v", params["config"])
	}
	toolsCfg, _ := cfg["tools"].(map[string]any)
	if reqUI, _ := toolsCfg["experimental_request_user_input"].(map[string]any); reqUI == nil || reqUI["enabled"] != false {
		t.Fatalf("expected config.tools.experimental_request_user_input.enabled=false, got %v", toolsCfg)
	}
	if updPlan, _ := toolsCfg["update_plan"].(map[string]any); updPlan == nil || updPlan["enabled"] != false {
		t.Fatalf("expected config.tools.update_plan.enabled=false, got %v", toolsCfg)
	}
	mcpCfg, _ := cfg["mcp_servers"].(map[string]any)
	if entry, _ := mcpCfg["user_mcp"].(map[string]any); entry == nil || entry["enabled"] != false {
		t.Fatalf("expected discovered user_mcp disabled in config.mcp_servers, got %v", mcpCfg)
	}
	features, _ := cfg["features"].(map[string]any)
	for _, key := range []string{"shell_tool", "unified_exec", "apps", "browser_use", "computer_use", "goals", "multi_agent", "model_catalog_lookup"} {
		if features[key] != false {
			t.Fatalf("expected config.features.%s=false, got %v", key, features[key])
		}
	}

	// Older Codex CLI versions that cannot disable built-in tools must fail closed with ErrToolIsolationUnsupported.
	if _, err := ad.Start(t.Context(), harness.StartOptions{
		CWD:          t.TempDir(),
		DisableTools: true,
		ExtraEnv:     []string{"GO_WANT_FAKE_CODEX=1", "FAKE_CODEX_USER_AGENT=shoal/0.175.0 (Mac OS)"},
	}); !errors.Is(err, harness.ErrToolIsolationUnsupported) {
		t.Fatalf("expected ErrToolIsolationUnsupported for old Codex version, got %v", err)
	}
	if _, err := ad.Start(t.Context(), harness.StartOptions{
		CWD:          t.TempDir(),
		DisableTools: true,
		ExtraEnv:     []string{"GO_WANT_FAKE_CODEX=1", "FAKE_CODEX_FAIL_START=unknown field experimental_request_user_input"},
	}); !errors.Is(err, harness.ErrToolIsolationUnsupported) {
		t.Fatalf("expected ErrToolIsolationUnsupported when thread/start rejects isolation config, got %v", err)
	}
	if _, err := ad.Start(t.Context(), harness.StartOptions{
		CWD:          t.TempDir(),
		DisableTools: true,
		ExtraEnv:     []string{"GO_WANT_FAKE_CODEX=1", "FAKE_CODEX_FAIL_START=failed to load configuration: invalid type in tools.update_plan"},
	}); !errors.Is(err, harness.ErrToolIsolationUnsupported) {
		t.Fatalf("expected ErrToolIsolationUnsupported on configuration load failure, got %v", err)
	}

	// Model unavailability, generic startup errors, and auth errors must NOT be misclassified
	// as ErrToolIsolationUnsupported so lightweight-model fallback and auth detection work properly.
	for _, errMsg := range []string{
		"model gpt-5-mini is unavailable",
		"transient upstream 503 error",
		"401 Unauthorized: invalid API key",
	} {
		_, err := ad.Start(t.Context(), harness.StartOptions{
			CWD:          t.TempDir(),
			Model:        "gpt-5-mini",
			DisableTools: true,
			ExtraEnv:     []string{"GO_WANT_FAKE_CODEX=1", "FAKE_CODEX_FAIL_START=" + errMsg},
		})
		if err == nil {
			t.Fatalf("expected Start error for %q", errMsg)
		}
		if errors.Is(err, harness.ErrToolIsolationUnsupported) {
			t.Fatalf("error %q must not map to ErrToolIsolationUnsupported, got %v", errMsg, err)
		}
	}

	// Verify handleRequest auto-declines all tool/approval requests when disableTools=true
	// without emitting EventApprovalRequested.
	var out strings.Builder
	rpc, _ := harness.NewStdioRPC(&writeCloserBuf{Builder: &out}, strings.NewReader(""))
	s := &session{
		rpc:              rpc,
		threadID:         "th-1",
		disableTools:     true,
		permissionMode:   protocol.PermReadOnly,
		events:           make(chan harness.Event, 4),
		pendingApprovals: make(map[string]pendingApproval),
	}
	s.handleRequest(json.RawMessage("1"), "item/commandExecution/requestApproval", json.RawMessage(`{"command":"cat /etc/passwd"}`))
	s.handleRequest(json.RawMessage("2"), "item/fileChange/requestApproval", json.RawMessage(`{"changes":[{"path":"README.md"}]}`))
	s.handleRequest(json.RawMessage("3"), "item/tool/call", json.RawMessage(`{"tool":"shoal_sessions_read"}`))
	if len(s.events) != 0 {
		t.Fatalf("disableTools session must not emit approval/tool events, got %d", len(s.events))
	}
	wire := out.String()
	if !strings.Contains(wire, `"decision":"decline"`) || !strings.Contains(wire, `"tools are disabled for this session"`) {
		t.Fatalf("expected auto-decline wire responses, got %s", wire)
	}

	// Verify normal session still registers dynamicTools and emits approval requests.
	normLog := t.TempDir() + "/normal.json"
	normSess, err := ad.Start(t.Context(), harness.StartOptions{
		CWD:            t.TempDir(),
		PermissionMode: protocol.PermAsk,
		SessionTools:   &harness.SessionTools{},
		ExtraEnv:       []string{"GO_WANT_FAKE_CODEX=1", "FAKE_CODEX_START_LOG=" + normLog},
	})
	if err != nil {
		t.Fatalf("codex Start(normal): %v", err)
	}
	defer normSess.Close()
	normRaw, _ := os.ReadFile(normLog)
	var normParams map[string]any
	_ = json.Unmarshal(normRaw, &normParams)
	if _, hasDyn := normParams["dynamicTools"]; !hasDyn {
		t.Fatalf("normal session lost dynamicTools: %s", normRaw)
	}
	if _, hasCfg := normParams["config"]; hasCfg {
		t.Fatalf("normal session should not inject tool-disable config: %s", normRaw)
	}
}

// TestCodexRealAppServerDisableToolsZeroModelTools exercises the real installed
// `codex app-server --stdio` binary against a loopback-only mock Responses endpoint
// to prove that DisableTools=true sends zero tools (tools=[] or omitted) to the model
// even when user config defines MCP servers, while normal sessions remain unaffected.
func TestCodexRealAppServerDisableToolsZeroModelTools(t *testing.T) {
	bin, err := exec.LookPath("codex")
	if err != nil {
		t.Skip("codex binary not installed")
	}

	type capturedReq struct {
		Model string            `json:"model"`
		Tools []json.RawMessage `json:"tools"`
	}
	var (
		mu       sync.Mutex
		captured []capturedReq
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req capturedReq
		_ = json.Unmarshal(body, &req)
		mu.Lock()
		captured = append(captured, req)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		events := []string{
			`{"type":"response.created","response":{"id":"resp_1","status":"in_progress"}}`,
			`{"type":"response.output_text.delta","delta":"Isolated Title"}`,
			`{"type":"response.completed","response":{"id":"resp_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Isolated Title"}]}]}}`,
		}
		for _, ev := range events {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", ev)
		}
	}))
	defer srv.Close()

	home := t.TempDir()
	codexHome := filepath.Join(home, ".codex")
	if err := os.MkdirAll(codexHome, 0o700); err != nil {
		t.Fatal(err)
	}
	cfgContent := fmt.Sprintf(`model = "gpt-5.4"
model_provider = "localmock"

[model_providers.localmock]
name = "LocalMock"
base_url = "%s/v1"
wire_api = "responses"
env_key = "OPENAI_API_KEY"

[mcp_servers.dummy]
command = "/usr/bin/false"
`, srv.URL)
	if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte(cfgContent), 0o600); err != nil {
		t.Fatal(err)
	}

	ad := &Adapter{cfg: Config{Binary: bin}}
	env := []string{
		"HOME=" + home,
		"CODEX_HOME=" + codexHome,
		"OPENAI_API_KEY=sk-local-test-only",
	}

	runTurn := func(disableTools bool, model string) capturedReq {
		t.Helper()
		mu.Lock()
		before := len(captured)
		mu.Unlock()

		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		sess, err := ad.Start(ctx, harness.StartOptions{
			CWD:            t.TempDir(),
			Model:          model,
			PermissionMode: protocol.PermReadOnly,
			DisableTools:   disableTools,
			ExtraEnv:       env,
		})
		if err != nil {
			t.Fatalf("codex Start(disableTools=%v, model=%q): %v", disableTools, model, err)
		}
		defer sess.Close()
		if err := sess.Prompt(ctx, harness.PromptInput{TurnID: "t1", Text: "Summarize this chat."}); err != nil {
			t.Fatalf("codex Prompt: %v", err)
		}
		for {
			select {
			case <-ctx.Done():
				t.Fatalf("timed out waiting for codex turn (disableTools=%v)", disableTools)
			case ev, ok := <-sess.Events():
				if !ok {
					t.Fatalf("events closed before completion (disableTools=%v)", disableTools)
				}
				if ev.Kind == harness.EventTurnCompleted {
					goto done
				}
				if ev.Kind == harness.EventTurnFailed {
					t.Fatalf("turn failed (disableTools=%v): %s", disableTools, ev.Error)
				}
			}
		}
	done:
		mu.Lock()
		defer mu.Unlock()
		if len(captured) <= before {
			t.Fatalf("expected mock /v1/responses request (disableTools=%v)", disableTools)
		}
		return captured[len(captured)-1]
	}

	// Both lightweight and fallback models with DisableTools=true must send zero tools to /v1/responses.
	for _, mdl := range []string{"gpt-5-mini", "gpt-5.4"} {
		req := runTurn(true, mdl)
		if req.Model != mdl {
			t.Fatalf("expected model %q on /v1/responses, got %q", mdl, req.Model)
		}
		if len(req.Tools) != 0 {
			t.Fatalf("expected zero model tools for DisableTools=true (model=%q), got %d tools: %s", mdl, len(req.Tools), req.Tools)
		}
	}

	// Normal session (DisableTools=false) continues to expose normal Codex tools.
	normReq := runTurn(false, "gpt-5.4")
	if len(normReq.Tools) == 0 {
		t.Fatal("expected normal Codex session (DisableTools=false) to retain tools")
	}
}
