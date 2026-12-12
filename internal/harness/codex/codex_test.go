package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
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
			write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"serverInfo": map[string]any{"name": "fake-codex"}}})
		case "initialized":
			// notification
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
			write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"thread": map[string]any{"id": "th-1"}}})
		case "thread/resume":
			tid, _ := params["threadId"].(string)
			if tid == "th-archived" && archivedOnce {
				archivedOnce = false
				write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32000, "message": "thread is archived"}})
			} else {
				write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"thread": map[string]any{"id": tid}}})
			}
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
			case "cancel-me":
				waitingCancel = true
				write(map[string]any{"jsonrpc": "2.0", "method": "item/agentMessage/delta", "params": map[string]any{"threadId": tid, "itemId": msgID, "delta": "starting..."}})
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
	for _, raw := range append(delegationTools(), sessionTools()...) {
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
		"shoal_sessions_list", "shoal_sessions_search", "shoal_sessions_read",
	}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("tool names = %v, want %v", names, want)
	}
}
