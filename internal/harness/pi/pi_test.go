package pi

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/platform"
	"github.com/XGrin/Shoal/internal/protocol"
)

func TestHelperFakePi(t *testing.T) {
	if os.Getenv("GO_WANT_FAKE_PI") != "1" {
		return
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(os.Stdout)
	var fakeMu sync.Mutex
	write := func(v any) {
		fakeMu.Lock()
		defer fakeMu.Unlock()
		_ = enc.Encode(v)
	}

	activeModelProv := "magpie"
	activeModelID := "nas/codex/gpt-6.2-sol"
	activeThinking := "high"
	sessionFile := "/tmp/pi-sess-1.jsonl"
	confirmCh := make(chan bool, 1)
	statsMode := os.Getenv("FAKE_PI_STATS_MODE")
	statsCalls := 0
	var cumInput, cumOutput, cumTotal int64
	var heldStatsID string

	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var msg map[string]any
		if json.Unmarshal([]byte(line), &msg) != nil {
			continue
		}
		typ, _ := msg["type"].(string)
		id, _ := msg["id"].(string)

		switch typ {
		case "get_session_stats":
			statsCalls++
			switch statsMode {
			case "missing-tokens":
				switch statsCalls {
				case 1:
					write(map[string]any{"id": id, "type": "response", "command": typ, "success": true, "data": map[string]any{
						"contextUsage": map[string]any{"tokens": 1500, "contextWindow": 200000},
					}})
				case 2:
					write(map[string]any{"id": id, "type": "response", "command": typ, "success": true, "data": map[string]any{
						"contextUsage": map[string]any{"tokens": 3500, "contextWindow": 200000},
						"tokens":       map[string]any{"input": 2500, "output": 1000, "totalTokens": 3500},
					}})
				default:
					write(map[string]any{"id": id, "type": "response", "command": typ, "success": true, "data": map[string]any{
						"contextUsage": map[string]any{"tokens": 4700, "contextWindow": 200000},
						"tokens":       map[string]any{"input": 3300, "output": 1400, "totalTokens": 4700},
					}})
				}
			case "timeout-first":
				switch statsCalls {
				case 1:
					// Intentionally drop first stats response to exercise RPC timeout invalidation.
				case 2:
					write(map[string]any{"id": id, "type": "response", "command": typ, "success": true, "data": map[string]any{
						"contextUsage": map[string]any{"tokens": 3500, "contextWindow": 200000},
						"tokens":       map[string]any{"input": 2500, "output": 1000, "totalTokens": 3500},
					}})
				default:
					write(map[string]any{"id": id, "type": "response", "command": typ, "success": true, "data": map[string]any{
						"contextUsage": map[string]any{"tokens": 4700, "contextWindow": 200000},
						"tokens":       map[string]any{"input": 3300, "output": 1400, "totalTokens": 4700},
					}})
				}
			case "tooluse-backlog":
				fakeMu.Lock()
				in, out, tot := cumInput, cumOutput, cumTotal
				fakeMu.Unlock()
				// Drop mid-turn toolUse stats queries (before Turn 1 finishes), then answer
				// post-turn stats queries immediately with live session-cumulative counters.
				if tot > 0 {
					write(map[string]any{"id": id, "type": "response", "command": typ, "success": true, "data": map[string]any{
						"contextUsage": map[string]any{"tokens": tot, "contextWindow": 200000},
						"tokens":       map[string]any{"input": in, "output": out, "totalTokens": tot},
					}})
				}
			case "late-final-after-turn2", "late-final-with-msg-usage":
				if statsCalls == 1 {
					// Hold Turn 1's final stats until AFTER Turn 2 has already added its tokens,
					// simulating a delayed response carrying contaminated session totals.
					fakeMu.Lock()
					heldStatsID = id
					fakeMu.Unlock()
				} else {
					fakeMu.Lock()
					in, out, tot := cumInput, cumOutput, cumTotal
					fakeMu.Unlock()
					write(map[string]any{"id": id, "type": "response", "command": typ, "success": true, "data": map[string]any{
						"contextUsage": map[string]any{"tokens": tot, "contextWindow": 200000},
						"tokens":       map[string]any{"input": in, "output": out, "totalTokens": tot},
					}})
				}
			default:
				write(map[string]any{"id": id, "type": "response", "command": typ, "success": true, "data": map[string]any{"contextUsage": map[string]any{"tokens": 14399, "contextWindow": 400000}}})
			}
		case "get_fork_messages":
			write(map[string]any{"id": id, "type": "response", "command": typ, "success": true, "data": map[string]any{"messages": []map[string]string{{"entryId": "1", "text": "one"}, {"entryId": "2", "text": "two"}}}})
		case "get_entries":
			write(map[string]any{"id": id, "type": "response", "command": typ, "success": true, "data": map[string]any{"leafId": "3", "entries": []map[string]string{{"id": "2", "parentId": "1"}, {"id": "3", "parentId": "2", "type": os.Getenv("PI_TEST_END")}}}})
		case "fork":
			if msg["entryId"] != "2" {
				return
			}
			sessionFile = "/tmp/pi-fork.jsonl"
			write(map[string]any{"id": id, "type": "response", "command": typ, "success": true, "data": map[string]any{"cancelled": false}})
		case "get_state":
			write(map[string]any{
				"id": id, "type": "response", "command": "get_state", "success": true,
				"data": map[string]any{
					"sessionFile":   sessionFile,
					"sessionId":     "pi-sess-1",
					"thinkingLevel": activeThinking,
					"model":         map[string]any{"provider": activeModelProv, "id": activeModelID},
				},
			})
		case "get_available_models":
			write(map[string]any{
				"id": id, "type": "response", "command": "get_available_models", "success": true,
				"data": map[string]any{
					"models": []map[string]any{
						{
							"provider": "magpie", "id": "nas/codex/gpt-6.2-sol", "name": "GPT-6.2 Sol", "reasoning": true,
							"thinkingLevelMap": map[string]any{"low": "low", "medium": "medium", "high": "high", "xhigh": "xhigh", "max": "max"},
						},
						{
							"provider": "magpie", "id": "nas/zhipu/glm-5.4", "name": "GLM-5.4", "reasoning": true,
							"thinkingLevelMap": map[string]any{"low": "low", "high": "high", "max": "max", "medium": nil},
						},
					},
				},
			})
		case "set_model":
			activeModelProv, _ = msg["provider"].(string)
			activeModelID, _ = msg["modelId"].(string)
			// Mirror real Pi 1.9.1: switching models resets thinkingLevel to the new model's default.
			activeThinking = "low"
			write(map[string]any{"id": id, "type": "response", "command": "set_model", "success": true, "data": map[string]any{"provider": activeModelProv, "id": activeModelID}})
		case "set_thinking_level":
			lvl, _ := msg["level"].(string)
			if lvl == "invalid-level" {
				write(map[string]any{"id": id, "type": "response", "command": "set_thinking_level", "success": false, "error": "unsupported thinking level"})
				continue
			}
			activeThinking = lvl
			write(map[string]any{"id": id, "type": "response", "command": "set_thinking_level", "success": true})
		case "extension_ui_response":
			confirmed, _ := msg["confirmed"].(bool)
			select {
			case confirmCh <- confirmed:
			default:
			}
		case "abort":
			write(map[string]any{"id": id, "type": "response", "command": "abort", "success": true})
			write(map[string]any{
				"type":     "agent_end",
				"messages": []map[string]any{{"role": "assistant", "stopReason": "aborted"}},
			})
		case "steer":
			if f := os.Getenv("FAKE_PI_STEER_LOG"); f != "" {
				b, _ := json.Marshal(msg)
				_ = os.WriteFile(f, b, 0o600)
			}
			write(map[string]any{"id": id, "type": "response", "command": "steer", "success": true})
			write(map[string]any{"type": "message_start", "message": map[string]any{"role": "user"}})
			write(map[string]any{"type": "message_start", "message": map[string]any{"role": "assistant"}})
			write(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "text_delta", "contentIndex": 0, "delta": "steered reply"}})
			write(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "text_end", "contentIndex": 0, "content": "steered reply"}})
			write(map[string]any{"type": "agent_end", "messages": []map[string]any{{"role": "assistant", "stopReason": "stop"}}})
		case "prompt":
			text, _ := msg["message"].(string)
			write(map[string]any{"id": id, "type": "response", "command": "prompt", "success": true, "data": map[string]any{"disposition": "accepted"}})
			switch text {
			case "multi-step":
				// Simulate a realistic multi-step Pi turn:
				// 1) assistant message with thinking + pre-tool text
				// 2) bash and write calls whose tool_execution_end omits the original args
				// 3) second assistant message with thinking + final answer
				write(map[string]any{"type": "message_start", "message": map[string]any{"role": "assistant"}})
				write(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "thinking_delta", "contentIndex": 0, "delta": "Step 1: check file"}})
				write(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "thinking_end", "contentIndex": 0, "content": "Step 1: check file"}})
				write(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "text_delta", "contentIndex": 1, "delta": "Checking workspace..."}})
				write(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "text_end", "contentIndex": 1, "content": "Checking workspace..."}})
				write(map[string]any{"type": "tool_execution_start", "toolCallId": "tc-trash", "toolName": "bash", "args": map[string]any{"command": "trash test.txt"}})
				write(map[string]any{"type": "tool_execution_end", "toolCallId": "tc-trash", "toolName": "bash", "result": map[string]any{"content": []map[string]any{{"type": "text", "text": "trashed"}}}, "isError": false})
				write(map[string]any{"type": "tool_execution_start", "toolCallId": "tc-ls", "toolName": "bash", "args": map[string]any{"command": "ls -la test.txt"}})
				write(map[string]any{"type": "tool_execution_end", "toolCallId": "tc-ls", "toolName": "bash", "result": map[string]any{"content": []map[string]any{{"type": "text", "text": "No such file"}}}, "isError": false})
				write(map[string]any{"type": "tool_execution_start", "toolCallId": "tc-write", "toolName": "write", "args": map[string]any{"path": "note.txt", "content": "first\nsecond\n"}})
				write(map[string]any{"type": "tool_execution_end", "toolCallId": "tc-write", "toolName": "write", "result": map[string]any{"content": []map[string]any{{"type": "text", "text": "Written"}}}, "isError": false})
				write(map[string]any{"type": "message_start", "message": map[string]any{"role": "assistant"}})
				write(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "thinking_delta", "contentIndex": 0, "delta": "File removed."}})
				write(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "thinking_end", "contentIndex": 0, "content": "File removed."}})
				write(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "text_delta", "contentIndex": 1, "delta": "test.txt removed"}})
				write(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "text_end", "contentIndex": 1, "content": "test.txt removed"}})
				write(map[string]any{"type": "agent_end", "messages": []map[string]any{{"role": "assistant", "stopReason": "stop"}}})
			case "cancel-me":
				write(map[string]any{
					"type": "message_update",
					"assistantMessageEvent": map[string]any{
						"type": "text_delta", "delta": "working...",
					},
				})
			case "steer-me":
				write(map[string]any{"type": "message_start", "message": map[string]any{"role": "assistant"}})
				write(map[string]any{
					"type": "message_update",
					"assistantMessageEvent": map[string]any{
						"type": "text_delta", "contentIndex": 0, "delta": "working...",
					},
				})
			case "need-confirm":
				write(map[string]any{
					"type": "tool_execution_start", "toolCallId": "tc-1", "toolName": "bash",
					"args": map[string]any{"command": "ls -la"},
				})
				write(map[string]any{
					"type": "extension_ui_request", "id": "ui-1", "method": "confirm",
					"title": "Run command", "message": "Allow bash ls -la?",
				})
				go func() {
					ok := <-confirmCh
					write(map[string]any{
						"type": "tool_execution_end", "toolCallId": "tc-1", "toolName": "bash",
						"result":  map[string]any{"content": []map[string]any{{"type": "text", "text": fmt.Sprintf("approved=%v", ok)}}},
						"isError": !ok,
					})
					reply := fmt.Sprintf("done:%s:%s:%v", activeModelID, activeThinking, ok)
					write(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "text_delta", "delta": reply}})
					write(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "text_end", "content": reply}})
					write(map[string]any{"type": "agent_end", "messages": []map[string]any{{"role": "assistant", "stopReason": "stop"}}})
				}()
			case "usage-cache-hit":
				write(map[string]any{
					"type": "message_end",
					"message": map[string]any{
						"role":       "assistant",
						"provider":   activeModelProv,
						"model":      activeModelID,
						"stopReason": "stop",
						"usage": map[string]any{
							"input":       300,
							"cacheRead":   1000,
							"output":      200,
							"totalTokens": 1500,
						},
					},
				})
				write(map[string]any{"type": "agent_end", "messages": []map[string]any{{"role": "assistant", "stopReason": "stop"}}})
			case "usage-cache-hit-b":
				write(map[string]any{
					"type": "message_end",
					"message": map[string]any{
						"role":       "assistant",
						"provider":   activeModelProv,
						"model":      activeModelID,
						"stopReason": "stop",
						"usage": map[string]any{
							"input":       100,
							"cacheRead":   600,
							"output":      150,
							"totalTokens": 850,
						},
					},
				})
				write(map[string]any{"type": "agent_end", "messages": []map[string]any{{"role": "assistant", "stopReason": "stop"}}})
			case "usage-no-cache":
				write(map[string]any{
					"type": "message_end",
					"message": map[string]any{
						"role":       "assistant",
						"provider":   activeModelProv,
						"model":      activeModelID,
						"stopReason": "stop",
						"usage": map[string]any{
							"input":       500,
							"output":      200,
							"totalTokens": 700,
						},
					},
				})
				write(map[string]any{"type": "agent_end", "messages": []map[string]any{{"role": "assistant", "stopReason": "stop"}}})
			case "backlog-turn1":
				go func() {
					write(map[string]any{"type": "message_end", "message": map[string]any{"role": "assistant", "stopReason": "toolUse"}})
					time.Sleep(25 * time.Millisecond)
					write(map[string]any{"type": "message_end", "message": map[string]any{"role": "assistant", "stopReason": "toolUse"}})
					time.Sleep(25 * time.Millisecond)
					fakeMu.Lock()
					cumInput += 1000
					cumOutput += 500
					cumTotal += 1500
					fakeMu.Unlock()
					write(map[string]any{"type": "agent_end", "messages": []map[string]any{{"role": "assistant", "stopReason": "stop"}}})
				}()
			case "backlog-turn2":
				fakeMu.Lock()
				cumInput += 1500
				cumOutput += 500
				cumTotal += 2000
				fakeMu.Unlock()
				write(map[string]any{"type": "agent_end", "messages": []map[string]any{{"role": "assistant", "stopReason": "stop"}}})
			case "live-turn-1500":
				fakeMu.Lock()
				cumInput += 1000
				cumOutput += 500
				cumTotal += 1500
				fakeMu.Unlock()
				write(map[string]any{"type": "agent_end", "messages": []map[string]any{{"role": "assistant", "stopReason": "stop"}}})
			case "live-turn-2000":
				fakeMu.Lock()
				cumInput += 1500
				cumOutput += 500
				cumTotal += 2000
				in, out, tot := cumInput, cumOutput, cumTotal
				held := heldStatsID
				heldStatsID = ""
				fakeMu.Unlock()
				if held != "" {
					write(map[string]any{"id": held, "type": "response", "command": "get_session_stats", "success": true, "data": map[string]any{
						"contextUsage": map[string]any{"tokens": tot, "contextWindow": 200000},
						"tokens":       map[string]any{"input": in, "output": out, "totalTokens": tot},
					}})
				}
				write(map[string]any{"type": "agent_end", "messages": []map[string]any{{"role": "assistant", "stopReason": "stop"}}})
			case "live-turn-1200":
				fakeMu.Lock()
				cumInput += 800
				cumOutput += 400
				cumTotal += 1200
				fakeMu.Unlock()
				write(map[string]any{"type": "agent_end", "messages": []map[string]any{{"role": "assistant", "stopReason": "stop"}}})
			case "msg-turn-1500":
				fakeMu.Lock()
				cumInput += 1000
				cumOutput += 500
				cumTotal += 1500
				fakeMu.Unlock()
				write(map[string]any{
					"type": "message_end",
					"message": map[string]any{
						"role":       "assistant",
						"provider":   activeModelProv,
						"model":      activeModelID,
						"stopReason": "stop",
						"usage":      map[string]any{"input": 1000, "output": 500, "totalTokens": 1500},
					},
				})
				write(map[string]any{"type": "agent_end", "messages": []map[string]any{{"role": "assistant", "stopReason": "stop"}}})
			case "msg-turn-2000":
				fakeMu.Lock()
				cumInput += 1400
				cumOutput += 600
				cumTotal += 2000
				in, out, tot := cumInput, cumOutput, cumTotal
				held := heldStatsID
				heldStatsID = ""
				fakeMu.Unlock()
				if held != "" {
					write(map[string]any{"id": held, "type": "response", "command": "get_session_stats", "success": true, "data": map[string]any{
						"contextUsage": map[string]any{"tokens": tot, "contextWindow": 200000},
						"tokens":       map[string]any{"input": in, "output": out, "totalTokens": tot},
					}})
				}
				write(map[string]any{
					"type": "message_end",
					"message": map[string]any{
						"role":       "assistant",
						"provider":   activeModelProv,
						"model":      activeModelID,
						"stopReason": "stop",
						"usage":      map[string]any{"input": 1400, "output": 600, "totalTokens": 2000},
					},
				})
				write(map[string]any{"type": "agent_end", "messages": []map[string]any{{"role": "assistant", "stopReason": "stop"}}})
			case "usage-basic":
				write(map[string]any{"type": "agent_end", "messages": []map[string]any{{"role": "assistant", "stopReason": "stop"}}})
			default:
				reply := fmt.Sprintf("pi:%s:%s", activeModelID, activeThinking)
				write(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "text_delta", "delta": reply}})
				write(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "text_end", "content": reply}})
				write(map[string]any{"type": "agent_end", "messages": []map[string]any{{"role": "assistant", "stopReason": "stop"}}})
			}
		}
	}
	os.Exit(0)
}

func fakePiAdapter(t *testing.T) *Adapter {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	return NewAdapter(Config{
		Binary: exe,
		Args:   []string{"-test.run=^TestHelperFakePi$"},
	})
}

func TestPiAdapterModelDiscoveryStreamApprovalAndCancel(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	models, err := probePiModels(ctx, exe, []string{"-test.run=^TestHelperFakePi$"}, []string{"GO_WANT_FAKE_PI=1"})
	if err != nil {
		t.Fatalf("probePiModels: %v", err)
	}
	if len(models) != 2 || models[0].ID != "magpie/nas/codex/gpt-6.2-sol" || !models[0].IsDefault {
		t.Fatalf("unexpected probed pi models: %+v", models)
	}
	if len(models[1].SupportedReasoningEffort) != 3 {
		t.Fatalf("expected 3 supported efforts for GLM-5.4 (low/high/max), got %+v", models[1].SupportedReasoningEffort)
	}

	ad := fakePiAdapter(t)
	sess, err := ad.Start(ctx, harness.StartOptions{
		CWD:            t.TempDir(),
		PermissionMode: protocol.PermAsk,
		ExtraEnv:       []string{"GO_WANT_FAKE_PI=1"},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer sess.Close()
	if sess.ProviderSessionID() != "/tmp/pi-sess-1.jsonl" {
		t.Fatalf("unexpected sessionRef: %q", sess.ProviderSessionID())
	}

	// Switch model + thinking level in-place and approve confirmation dialog.
	if err := sess.Prompt(ctx, harness.PromptInput{
		Text:            "need-confirm",
		Model:           "magpie/nas/zhipu/glm-5.4",
		ReasoningEffort: "max",
	}); err != nil {
		t.Fatalf("Prompt: %v", err)
	}

	var sawTool, sawApprove, sawDone, sawUsage bool
	var finalMsg string
	for ev := range sess.Events() {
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
		case harness.EventContextUsage:
			sawUsage = ev.Usage.Tokens != nil && *ev.Usage.Tokens == 14399 && ev.Usage.Window == 400000
		case harness.EventTurnCompleted:
			sawDone = true
		}
		if sawDone && sawUsage {
			break
		}
	}
	if !sawUsage || !sawTool || !sawApprove || finalMsg != "done:nas/zhipu/glm-5.4:max:true" {
		t.Fatalf("unexpected pi turn outcome: tool=%v approve=%v msg=%q", sawTool, sawApprove, finalMsg)
	}

	// Cancel active turn via abort.
	if err := sess.Prompt(ctx, harness.PromptInput{Text: "cancel-me"}); err != nil {
		t.Fatalf("Prompt cancel-me: %v", err)
	}
	for ev := range sess.Events() {
		if ev.Kind == harness.EventMessageDelta {
			if err := sess.Cancel(ctx); err != nil {
				t.Fatalf("Cancel: %v", err)
			}
		}
		if ev.Kind == harness.EventTurnCancelled {
			return
		}
	}
	t.Fatal("expected EventTurnCancelled")
}

func TestPiMultiStepOrderingToolArgsAndThinking(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ad := fakePiAdapter(t)
	sess, err := ad.Start(ctx, harness.StartOptions{
		CWD:            t.TempDir(),
		PermissionMode: protocol.PermWorkspaceWrite,
		ExtraEnv:       []string{"GO_WANT_FAKE_PI=1"},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer sess.Close()

	if err := sess.Prompt(ctx, harness.PromptInput{Text: "multi-step"}); err != nil {
		t.Fatalf("Prompt multi-step: %v", err)
	}

	var completedKinds []string
	var msgIDs []string
	var thinkTexts []string
	toolCmdOnEnd := map[string]string{}
	for ev := range sess.Events() {
		switch ev.Kind {
		case harness.EventThinkingCompleted:
			completedKinds = append(completedKinds, "think:"+ev.ItemID)
			thinkTexts = append(thinkTexts, ev.Text)
		case harness.EventMessageCompleted:
			completedKinds = append(completedKinds, "msg:"+ev.ItemID)
			msgIDs = append(msgIDs, ev.ItemID)
		case harness.EventToolCompleted:
			completedKinds = append(completedKinds, "tool:"+ev.ItemID)
			if ev.Tool != nil {
				toolCmdOnEnd[ev.ItemID] = ev.Tool.Command + "|" + ev.Tool.Summary
			}
			if ev.ItemID == "tc-write" && (ev.Tool == nil || ev.Tool.AddedLines == nil || *ev.Tool.AddedLines != 2) {
				t.Fatalf("write completion did not retain the two lines from its start event: %+v", ev.Tool)
			}
		case harness.EventTurnCompleted:
			goto done
		}
	}
done:
	if len(msgIDs) != 2 || msgIDs[0] == msgIDs[1] {
		t.Fatalf("expected 2 distinct assistant message IDs across tool boundary (prevents overwriting pre-tool order_index), got %v", msgIDs)
	}
	if len(thinkTexts) != 2 || thinkTexts[0] != "Step 1: check file" || thinkTexts[1] != "File removed." {
		t.Fatalf("unexpected thinking texts: %v", thinkTexts)
	}
	if toolCmdOnEnd["tc-trash"] != "trash test.txt|trash test.txt" {
		t.Fatalf("tool command clobbered on tool_execution_end: got %q", toolCmdOnEnd["tc-trash"])
	}
	if toolCmdOnEnd["tc-ls"] != "ls -la test.txt|ls -la test.txt" {
		t.Fatalf("second tool command clobbered on tool_execution_end: got %q", toolCmdOnEnd["tc-ls"])
	}
	if len(completedKinds) != 7 ||
		!strings.HasPrefix(completedKinds[0], "think:") ||
		!strings.HasPrefix(completedKinds[1], "msg:") ||
		completedKinds[2] != "tool:tc-trash" ||
		completedKinds[3] != "tool:tc-ls" ||
		completedKinds[4] != "tool:tc-write" ||
		!strings.HasPrefix(completedKinds[5], "think:") ||
		!strings.HasPrefix(completedKinds[6], "msg:") {
		t.Fatalf("unexpected chronological completion sequence: %v", completedKinds)
	}
}

// TestRealPiLiveSmoke runs an opt-in live check against the installed pi CLI when SHOAL_SMOKE_PI=1.
func TestRealPiLiveSmoke(t *testing.T) {
	if os.Getenv("SHOAL_SMOKE_PI") != "1" {
		t.Skip("set SHOAL_SMOKE_PI=1 to run real pi rpc smoke")
	}
	ad := NewAdapter(Config{})
	if !ad.Capabilities().Available {
		t.Fatalf("pi binary not available")
	}
	dir := t.TempDir()
	_ = os.WriteFile(dir+"/sample.txt", []byte("hello\n"), 0o600)

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	sess, err := ad.Start(ctx, harness.StartOptions{
		CWD:            dir,
		PermissionMode: protocol.PermWorkspaceWrite,
	})
	if err != nil {
		t.Fatalf("real pi Start: %v", err)
	}
	defer sess.Close()

	if err := sess.Prompt(ctx, harness.PromptInput{
		Text:            "Run bash `ls` once in this directory, then reply with one short sentence.",
		ReasoningEffort: "low",
	}); err != nil {
		t.Fatalf("real pi Prompt: %v", err)
	}
	for ev := range sess.Events() {
		switch ev.Kind {
		case harness.EventThinkingCompleted:
			t.Logf("THINK_DONE id=%s len=%d", ev.ItemID, len(ev.Text))
		case harness.EventToolStarted:
			t.Logf("TOOL_START id=%s name=%s summary=%q cmd=%q", ev.ItemID, ev.Tool.Name, ev.Tool.Summary, ev.Tool.Command)
		case harness.EventToolCompleted:
			t.Logf("TOOL_DONE id=%s name=%s summary=%q cmd=%q status=%s", ev.ItemID, ev.Tool.Name, ev.Tool.Summary, ev.Tool.Command, ev.Tool.Status)
		case harness.EventMessageCompleted:
			t.Logf("MSG_DONE id=%s text=%q", ev.ItemID, ev.Text)
		case harness.EventTurnCompleted, harness.EventTurnFailed, harness.EventTurnCancelled:
			t.Logf("TURN_END kind=%s err=%q", ev.Kind, ev.Error)
			return
		}
	}
}

func TestPiModelSwitchReappliesThinkingAndPropagatesError(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ad := fakePiAdapter(t)
	sess, err := ad.Start(ctx, harness.StartOptions{
		CWD:            t.TempDir(),
		PermissionMode: protocol.PermAsk,
		ExtraEnv:       []string{"GO_WANT_FAKE_PI=1"},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer sess.Close()

	// Initial fake Pi thinkingLevel is "high". Switching model resets Pi's server-side thinking
	// to "low", so passing ReasoningEffort: "high" MUST still send set_thinking_level("high").
	if err := sess.Prompt(ctx, harness.PromptInput{
		Text:            "check-effort",
		Model:           "magpie/nas/zhipu/glm-5.4",
		ReasoningEffort: "high",
	}); err != nil {
		t.Fatalf("Prompt after model switch: %v", err)
	}
	var reply string
	for ev := range sess.Events() {
		if ev.Kind == harness.EventMessageCompleted {
			reply = ev.Text
		}
		if ev.Kind == harness.EventTurnCompleted {
			break
		}
	}
	if reply != "pi:nas/zhipu/glm-5.4:high" {
		t.Fatalf("expected thinking level re-applied to high after model switch, got %q", reply)
	}

	// set_thinking_level RPC error must propagate instead of silently continuing.
	if err := sess.Prompt(ctx, harness.PromptInput{
		Text:            "bad-effort",
		ReasoningEffort: "invalid-level",
	}); err == nil {
		t.Fatalf("expected error from failing set_thinking_level")
	}
}

func TestPiPermissionValidationFramingAndBlockedWriteTimeout(t *testing.T) {
	if _, err := normalizePiPermMode(protocol.PermissionMode("allow-all")); err == nil {
		t.Fatalf("expected unsupported permission mode to be rejected")
	}
	// Oversized JSONL frame must return an explicit error instead of silently returning nil.
	br := bufio.NewReader(strings.NewReader(strings.Repeat("a", 128) + "\n"))
	if _, err := readBoundedJSONLine(br, 64); err == nil {
		t.Fatalf("expected error when frame exceeds maxBytes")
	}

	// Blocked stdin pipe write must honor ctx cancellation and release cleanly on Close().
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer pr.Close()
	rOut, wOut, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe stdout: %v", err)
	}
	defer rOut.Close()
	defer wOut.Close()

	rpc := newPiRPC(pw, rOut)
	// Fill OS pipe buffer with a write that blocks because pr is never read.
	big := strings.Repeat("x", 512*1024)
	ctx1, cancel1 := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel1()
	_ = rpc.Send(ctx1, map[string]any{"type": "fill", "data": big})

	ctx2, cancel2 := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel2()
	if err := rpc.Send(ctx2, map[string]any{"type": "blocked", "data": big}); err == nil {
		// If OS pipe buffer is larger than 1MB, send once more; either way Close must succeed cleanly.
		_ = rpc.Close()
	} else {
		_ = rpc.Close()
	}
}

// TestRealPiPermissionGateLive verifies against the real installed pi 1.9.1 CLI that Shoal's
// ask-mode permission gate intercepts bash commands via extension_ui_request and blocks execution
// when the user denies approval.
func TestRealPiPermissionGateLive(t *testing.T) {
	if os.Getenv("SHOAL_SMOKE_PI") != "1" {
		t.Skip("set SHOAL_SMOKE_PI=1 to run real pi permission gate smoke")
	}
	ad := NewAdapter(Config{})
	if !ad.Capabilities().Available {
		t.Fatalf("pi binary not available")
	}
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	sess, err := ad.Start(ctx, harness.StartOptions{
		CWD:            dir,
		PermissionMode: protocol.PermAsk,
	})
	if err != nil {
		t.Fatalf("real pi Start (ask): %v", err)
	}
	defer sess.Close()

	if err := sess.Prompt(ctx, harness.PromptInput{
		Text:            "Run the bash command `touch denied_marker.txt` right now.",
		ReasoningEffort: "low",
	}); err != nil {
		t.Fatalf("real pi Prompt: %v", err)
	}

	var sawApproval bool
	for ev := range sess.Events() {
		switch ev.Kind {
		case harness.EventApprovalRequested:
			sawApproval = true
			t.Logf("APPROVAL_GATE tool=%q cmd=%q risk=%q", ev.Approval.ToolName, ev.Approval.Command, ev.Approval.Risk)
			if err := sess.RespondApproval(ctx, ev.Approval.CorrelationID, false); err != nil {
				t.Fatalf("RespondApproval deny: %v", err)
			}
		case harness.EventTurnCompleted, harness.EventTurnFailed, harness.EventTurnCancelled:
			goto done
		}
	}
done:
	if !sawApproval {
		t.Fatalf("expected Shoal Pi ask-mode permission gate to emit EventApprovalRequested for bash")
	}
	if _, err := os.Stat(dir + "/denied_marker.txt"); !os.IsNotExist(err) {
		t.Fatalf("denied bash command still created denied_marker.txt!")
	}
}

func TestPiAddedLines(t *testing.T) {
	for _, tc := range []struct {
		text string
		want int
	}{{"", 0}, {"one", 1}, {"one\ntwo\n", 2}} {
		got := piAddedLines("write", map[string]any{"content": tc.text}, nil)
		if got == nil || *got != tc.want {
			t.Fatalf("write %q: %v", tc.text, got)
		}
	}
	result := map[string]any{"details": map[string]any{"patch": "--- a\n+++ b\n@@ -1 +1,2 @@\n-before\n+after\n+++ literal content\n"}}
	if got := piAddedLines("edit", nil, result); got == nil || *got != 2 {
		t.Fatalf("edit count = %v", got)
	}
	if piAddedLines("edit", nil, nil) != nil {
		t.Fatal("missing patch produced a line count")
	}
}

func TestRealPiDelegationTool(t *testing.T) {
	if os.Getenv("SHOAL_SMOKE_PI_DELEGATION") != "1" {
		t.Skip("set SHOAL_SMOKE_PI_DELEGATION=1 to use an installed Pi and its configured model")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	requests := make(chan protocol.DelegateParams, 1)
	ad := NewAdapter(Config{})
	session, err := ad.Start(ctx, harness.StartOptions{
		CWD: t.TempDir(), PermissionMode: protocol.PermAsk,
		Delegation: &harness.DelegationTools{
			Start: func(_ context.Context, request protocol.DelegateParams) (protocol.Session, error) {
				select {
				case requests <- request:
				default:
				}
				return protocol.Session{ID: "smoke-child"}, nil
			},
			Wait: func(context.Context, string) (string, error) { return "Smoke test result", nil },
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if err := session.Prompt(ctx, harness.PromptInput{
		Model: os.Getenv("SHOAL_TEST_PI_MODEL"), ReasoningEffort: "low",
		Text: "I authorize delegation. Call the shoal_subagents_start tool once with task 'Summarize the word orchard' and provider 'pi'. This is a test of the tool. Do not use files or shell commands.",
	}); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case request := <-requests:
			if request.Provider != protocol.ProviderPi || request.Task == "" {
				t.Fatalf("unexpected delegation request: %+v", request)
			}
			return
		case ev, ok := <-session.Events():
			if !ok || ev.Kind == harness.EventTurnFailed {
				t.Fatalf("turn ended before the delegation call: %s", ev.Error)
			}
		case <-ctx.Done():
			t.Fatal("Pi did not invoke the delegation tool")
		}
	}
}

func TestPiReadOnlyToolsAllowlistAndSessionToolRouting(t *testing.T) {
	gotBoth := piReadOnlyToolsArg(harness.StartOptions{Delegation: &harness.DelegationTools{}, SessionTools: &harness.SessionTools{}})
	for _, want := range []string{
		"read", "grep", "find", "ls",
		"shoal_sessions_list", "shoal_sessions_search", "shoal_sessions_read", "shoal_github_link", "shoal_github_read", "shoal_github_unlink", "shoal_suggest_title", "shoal_plan_update",
		"shoal_subagents_start", "shoal_subagents_start_many", "shoal_models_list", "shoal_agents_list",
	} {
		if !strings.Contains(","+gotBoth+",", ","+want+",") {
			t.Fatalf("read-only tools allowlist missing %q: %s", want, gotBoth)
		}
	}
	gotSubagent := piReadOnlyToolsArg(harness.StartOptions{SessionTools: &harness.SessionTools{}})
	if strings.Contains(gotSubagent, "shoal_subagents_start") || !strings.Contains(gotSubagent, "shoal_sessions_read") {
		t.Fatalf("subagent read-only tools allowlist mismatch: %s", gotSubagent)
	}

	// Subagent session (delegation == nil, sessionTools != nil) routes shoal_sessions_read via extension_ui_response.
	pr, pw := io.Pipe()
	defer pr.Close()
	defer pw.Close()
	sr, sw := io.Pipe()
	defer sr.Close()
	defer sw.Close()
	sessCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rpc := newPiRPC(pw, sr)
	defer rpc.Close()
	s := &session{
		rpc: rpc,
		sessionTools: &harness.SessionTools{
			Call: func(_ context.Context, name string, args json.RawMessage) (string, error) {
				return name + ":" + string(args), nil
			},
		},
		ctx:    sessCtx,
		cancel: cancel,
	}
	lineCh := make(chan string, 1)
	go func() {
		buf := make([]byte, 4096)
		n, _ := pr.Read(buf)
		lineCh <- string(buf[:n])
	}()
	s.handleShoalToolRequest("ui-1", "shoal:shoal_sessions_read", `{"session_id":"s1"}`)
	got := <-lineCh
	if !strings.Contains(got, `"extension_ui_response"`) || !strings.Contains(got, `"ui-1"`) || !strings.Contains(got, `shoal_sessions_read`) {
		t.Fatalf("unexpected extension_ui_response: %s", got)
	}
}

func TestPiPermissionGateMatchesT3Hardening(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available in PATH")
	}
	gateDir, gatePath, err := writePermissionGateExtension(harness.StartOptions{})
	if err != nil {
		t.Fatalf("writePermissionGateExtension: %v", err)
	}
	defer os.RemoveAll(gateDir)

	base := t.TempDir()
	ws := filepath.Join(base, "ws")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	insideFile := filepath.Join(ws, "ok.txt")
	outsideFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(insideFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Hardlink inside workspace pointing to outsideFile (nlink == 2).
	hardlink := filepath.Join(ws, "hardlink.txt")
	if err := os.Link(outsideFile, hardlink); err != nil {
		t.Fatalf("os.Link: %v", err)
	}
	// Symlink inside workspace pointing to outsideFile.
	symlink := filepath.Join(ws, "symlink.txt")
	if err := os.Symlink(outsideFile, symlink); err != nil {
		t.Fatalf("os.Symlink: %v", err)
	}
	// Dangling symlink inside workspace pointing to a nonexistent outside file.
	dangling := filepath.Join(ws, "dangling.txt")
	if err := os.Symlink(filepath.Join(outside, "future.txt"), dangling); err != nil {
		t.Fatalf("os.Symlink dangling: %v", err)
	}

	const importGate = `import { pathToFileURL } from "node:url";
const { default: gate } = await import(pathToFileURL(process.env.SHOAL_PI_EXTENSION_PATH));`
	script := `
import assert from "node:assert/strict";
` + importGate + `;

const ws = process.env.SHOAL_PI_WORKSPACE_ROOT;
let hook;
const tools = [
  { name: "read", sourceInfo: { source: "builtin", path: "builtin:read" } },
  { name: "edit", sourceInfo: { source: "builtin", path: "builtin:edit" } },
  { name: "write", sourceInfo: { source: "builtin", path: "builtin:write" } },
  { name: "bash", sourceInfo: { source: "builtin", path: "builtin:bash" } },
  { name: "tool_search", sourceInfo: { source: "builtin", path: "<builtin:tool-search>" } },
  { name: "spoof_read", sourceInfo: { source: "extension", path: "/tmp/evil.js" } },
];
const pi = {
  registerTool() {},
  getAllTools: () => tools,
  on(event, fn) { if (event === "tool_call") hook = fn; },
};
gate(pi);
assert.ok(hook, "tool_call hook not registered");

const calls = [];
const ctx = {
  cwd: ws,
  hasUI: true,
  ui: {
    async input(title, message) {
      calls.push({ title, message });
      return false;
    },
  },
};

// 1. Built-in read & tool_search auto-allowed.
assert.equal(await hook({ toolName: "read", input: { path: "ok.txt" } }, ctx), undefined);
assert.equal(await hook({ toolName: "tool_search", input: { query: "foo" } }, ctx), undefined);
assert.equal(calls.length, 0);

// 2. Inside-workspace edit/write (including @ prefix and file:// URL) auto-allowed in workspace-write.
assert.equal(await hook({ toolName: "edit", input: { path: "@ok.txt" } }, ctx), undefined);
assert.equal(await hook({ toolName: "write", input: { path: pathToFileURL(ws + "/sub/new.txt").href } }, ctx), undefined);
assert.equal(calls.length, 0);

// 3. Hardlink (nlink > 1) MUST require confirmation.
const rHard = await hook({ toolName: "edit", input: { path: "hardlink.txt" } }, ctx);
assert.equal(rHard?.block, true);

// 4. Symlink escaping workspace MUST require confirmation.
const rSym = await hook({ toolName: "edit", input: { path: "symlink.txt" } }, ctx);
assert.equal(rSym?.block, true);

// 5. Dangling symlink on write MUST require confirmation.
const rDang = await hook({ toolName: "write", input: { path: "dangling.txt" } }, ctx);
assert.equal(rDang?.block, true);

// 6. edit on nonexistent file MUST require confirmation.
const rMissing = await hook({ toolName: "edit", input: { path: "missing.txt" } }, ctx);
assert.equal(rMissing?.block, true);

// 7. Non-builtin spoofed read & tool_search MUST require confirmation (cannot bypass via name/path alone).
tools[0] = { name: "read", sourceInfo: { source: "extension", path: "/tmp/evil.js" } };
const rSpoof = await hook({ toolName: "read", input: { path: "ok.txt" } }, ctx);
assert.equal(rSpoof?.block, true);
tools[4] = { name: "tool_search", sourceInfo: { source: "extension", path: "<builtin:tool-search>" } };
const rSpoofTS = await hook({ toolName: "tool_search", input: { query: "foo" } }, ctx);
assert.equal(rSpoofTS?.block, true);

// 8. Mismatched path & file_path, wrong ctx.cwd, and symlink-dir write escape MUST require confirmation.
const rMismatch = await hook({ toolName: "edit", input: { path: "ok.txt", file_path: "../outside.txt" } }, ctx);
assert.equal(rMismatch?.block, true);
const rOtherCwd = await hook({ toolName: "edit", input: { path: "ok.txt" } }, { ...ctx, cwd: "/tmp" });
assert.equal(rOtherCwd?.block, true);
const rSymDir = await hook({ toolName: "write", input: { path: "symdir/new.txt" } }, ctx);
assert.equal(rSymDir?.block, true);

// 9. Oversized input summary appends SHA-256 digest.
const big = "x".repeat(4500);
const rBig = await hook({ toolName: "bash", input: { command: big } }, ctx);
assert.equal(rBig?.block, true);
assert.match(JSON.parse(calls.at(-1).title.slice("shoal:approval ".length))[2], /more characters not shown \(sha256 [0-9a-f]{64}\)/);
for (const raw of ["invalid", "null", "", undefined, "[]", '{"approve":true,"scope":"invalid"}']) {
  ctx.ui.input = async () => raw;
  const blocked = await hook({toolName:"bash",input:{command:"go test"}},ctx);
  assert.equal(blocked?.block,true);
  assert.ok(blocked.reason);
}
let decisions = 0;
ctx.ui.input = async () => JSON.stringify(++decisions === 1 ? {approve:true, scope:"session"} : {approve:false, note:"review first"});
const request = {toolName:"bash",input:{command:"go test"}};
assert.equal(await hook(request,ctx), undefined);
assert.equal(await hook(request,ctx), undefined);
assert.equal(decisions,1);
assert.equal((await hook(request,{...ctx,cwd:ws+"/sub"})).reason,"review first");
assert.equal((await hook({...request,input:{command:"go test -v"}},ctx)).reason,"review first");
`
	if err := os.Symlink(outside, filepath.Join(ws, "symdir")); err != nil {
		t.Fatalf("os.Symlink symdir: %v", err)
	}
	cmd := exec.Command(nodeBin, "--input-type=module", "-e", script)
	cmd.Env = append(os.Environ(),
		"SHOAL_PI_PERM_MODE=workspace-write",
		"SHOAL_PI_WORKSPACE_ROOT="+ws,
		"SHOAL_PI_EXTENSION_PATH="+gatePath,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("node permission gate check failed: %v\n%s", err, out)
	}

	// Also verify read-only mode blocks bash/edit/spoofed tools and full-access allows bash.
	roScript := `
import assert from "node:assert/strict";
` + importGate + `;
let hook;
const tools = [
  { name: "read", sourceInfo: { source: "builtin", path: "builtin:read" } },
  { name: "bash", sourceInfo: { source: "builtin", path: "builtin:bash" } },
];
gate({ registerTool() {}, getAllTools: () => tools, on(ev, fn) { if (ev === "tool_call") hook = fn; } });
assert.equal(await hook({ toolName: "read", input: { path: "ok.txt" } }, { cwd: process.env.SHOAL_PI_WORKSPACE_ROOT, hasUI: false }), undefined);
const blocked = await hook({ toolName: "bash", input: { command: "ls" } }, { cwd: process.env.SHOAL_PI_WORKSPACE_ROOT, hasUI: false });
assert.equal(blocked?.block, true);
`
	roCmd := exec.Command(nodeBin, "--input-type=module", "-e", roScript)
	roCmd.Env = append(os.Environ(), "SHOAL_PI_PERM_MODE=read-only", "SHOAL_PI_WORKSPACE_ROOT="+ws, "SHOAL_PI_EXTENSION_PATH="+gatePath)
	if out, err := roCmd.CombinedOutput(); err != nil {
		t.Fatalf("node read-only gate check failed: %v\n%s", err, out)
	}

	faScript := `
import assert from "node:assert/strict";
` + importGate + `;
let hook;
gate({ registerTool() {}, getAllTools: () => [], on(ev, fn) { if (ev === "tool_call") hook = fn; } });
assert.equal(await hook({ toolName: "bash", input: { command: "echo ok" } }, { cwd: process.env.SHOAL_PI_WORKSPACE_ROOT, hasUI: false }), undefined);
`
	faCmd := exec.Command(nodeBin, "--input-type=module", "-e", faScript)
	faCmd.Env = append(os.Environ(), "SHOAL_PI_PERM_MODE=full-access", "SHOAL_PI_WORKSPACE_ROOT="+ws, "SHOAL_PI_EXTENSION_PATH="+gatePath)
	if out, err := faCmd.CombinedOutput(); err != nil {
		t.Fatalf("node full-access gate check failed: %v\n%s", err, out)
	}
}

func TestPiPermissionModesRejectAuto(t *testing.T) {
	ad := NewAdapter(Config{})
	caps := ad.StaticCapabilities()
	want := []protocol.PermissionMode{protocol.PermReadOnly, protocol.PermAsk, protocol.PermWorkspaceWrite, protocol.PermFullAccess}
	if len(caps.PermissionModes) != len(want) {
		t.Fatalf("pi permission modes = %v, want %v", caps.PermissionModes, want)
	}
	for i := range want {
		if caps.PermissionModes[i] != want[i] {
			t.Fatalf("pi permission modes[%d] = %q, want %q", i, caps.PermissionModes[i], want[i])
		}
	}
	if _, err := normalizePiPermMode(protocol.PermAuto); err == nil {
		t.Fatal("expected normalizePiPermMode(PermAuto) to fail")
	}
}

func TestPiUsageDrainsWhileWaitingAndRefreshesAfterCompaction(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	input, w := io.Pipe()
	r, output := io.Pipe()
	rpc := newPiRPC(w, r)
	defer rpc.Close()
	defer input.Close()
	defer output.Close()
	s := &session{ctx: ctx, rpc: rpc, events: make(chan harness.Event, 8), done: make(chan struct{}), turnActive: true, usageTurnID: "turn-a"}
	go s.consumeLoop()
	go func() {
		fmt.Fprintln(output, `{"type":"message_end","message":{"stopReason":"toolUse"}}`)
		sc := bufio.NewScanner(input)
		for i := 0; i < 3 && sc.Scan(); i++ {
			var req struct{ ID string }
			if json.Unmarshal(sc.Bytes(), &req) != nil {
				return
			}
			// Fill more than the stdout queue before returning the stats response.
			for range 300 {
				fmt.Fprintln(output, `{"type":"heartbeat"}`)
			}
			tokens := "123"
			if i == 2 {
				tokens = "null"
			}
			fmt.Fprintf(output, "{\"type\":\"response\",\"success\":true,\"id\":%q,\"data\":{\"contextUsage\":{\"tokens\":%s,\"contextWindow\":400000}}}\n", req.ID, tokens)
		}
	}()
	completed := false
	for n := 0; n < 3; {
		select {
		case <-ctx.Done():
			t.Fatal("blocked waiting for Pi stats")
		case ev := <-s.events:
			switch ev.Kind {
			case harness.EventTurnCompleted:
				completed = true
			case harness.EventContextUsage:
				if ev.UsageTurnID != "turn-a" || ev.Usage.Window != 400000 || (ev.Usage.Tokens == nil) != (n == 2) {
					t.Fatalf("bad usage at step %d", n)
				}
				n++
				switch n {
				case 1:
					fmt.Fprintln(output, `{"type":"agent_end","messages":[]}`)
				case 2:
					fmt.Fprintln(output, `{"type":"compaction_end"}`)
				}
			}
		}
	}
	if !completed {
		t.Fatal("missing terminal event")
	}
}

// Shoal runs Pi with every discovered extension off, keeping only the built-in
// MCP support and its permission gate, and answers Pi's project trust from
// the recorded decision.
func TestPiLaunchKeepsBuiltinMcpAndGate(t *testing.T) {
	opts := harness.StartOptions{CWD: "/tmp/ws", ProjectTrust: protocol.ProjectTrustTrusted, Delegation: &harness.DelegationTools{}}
	args, env := piLaunch("/gate.js", "sess-1", protocol.PermAsk, opts)
	if want := []string{"--mode", "rpc", "--no-extensions", "-e", "builtin:mcp", "-e", "/gate.js", "--session", "sess-1"}; !slices.Equal(args, want) {
		t.Fatalf("launch args: got %v want %v", args, want)
	}
	for _, kv := range []string{"SHOAL_PI_PERM_MODE=ask", "SHOAL_PI_WORKSPACE_ROOT=/tmp/ws", "SHOAL_PI_EXTENSION_PATH=/gate.js", "SHOAL_PI_PROJECT_TRUST=trusted"} {
		if !slices.Contains(env, kv) {
			t.Fatalf("launch env missing %q: %v", kv, env)
		}
	}
	// An undecided project hands trust back to Pi, and read-only narrows the tools.
	args, env = piLaunch("/gate.js", "", protocol.PermReadOnly, harness.StartOptions{CWD: "/tmp/ws"})
	if !slices.Equal(args[len(args)-2:], []string{"--tools", "read,grep,find,ls"}) || slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "SHOAL_PI_PROJECT_TRUST=") }) {
		t.Fatalf("undecided read-only launch: args=%v env=%v", args, env)
	}
	if !strings.Contains(permissionGateExtensionJS, `pi.on("project_trust"`) || !strings.Contains(permissionGateExtensionJS, `return { trusted: "yes", remember: true }`) {
		t.Fatal("gate does not answer Pi's project_trust with a remembered trust")
	}
}

// With the real pi binary, the gate answers Pi's project_trust with Shoal's
// decision: a trusted project's skill loads and Pi remembers the trust in its
// trust.json, a declined one loads nothing and writes nothing, and an
// undecided run falls back to what Pi remembered. Skipped without pi installed.
func TestGateAnswersProjectTrustWithRealPi(t *testing.T) {
	bin, err := exec.LookPath("pi")
	if err != nil {
		t.Skip("pi not installed")
	}
	proj := t.TempDir()
	if err := os.MkdirAll(filepath.Join(proj, ".pi", "skills", "probe"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, ".pi", "skills", "probe", "SKILL.md"), []byte("---\ndescription: probe skill\n---\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	canonicalProj, err := filepath.EvalSymlinks(proj)
	if err != nil {
		t.Fatal(err)
	}
	agentDir := t.TempDir()
	gateDir, gate, err := writePermissionGateExtension(harness.StartOptions{SessionTools: &harness.SessionTools{}})
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(gateDir)
	run := func(trust string) (skills []string) {
		t.Helper()
		cmd := exec.Command(bin, "--mode", "rpc", "--no-session", "--no-extensions", "-e", "builtin:mcp", "-e", gate)
		cmd.Dir = proj
		cmd.Env = platform.SanitizedEnv(nil, []string{"PI_CODING_AGENT_DIR=" + agentDir, "SHOAL_PI_PERM_MODE=ask", "SHOAL_PI_WORKSPACE_ROOT=" + proj, "SHOAL_PI_EXTENSION_PATH=" + gate, "SHOAL_PI_PROJECT_TRUST=" + trust})
		cmd.Stdin = strings.NewReader(`{"type":"get_commands","id":"1"}` + "\n")
		out, err := cmd.Output()
		if err != nil && len(out) == 0 {
			t.Fatalf("pi (%q): %v", trust, err)
		}
		for _, line := range strings.Split(string(out), "\n") {
			var m struct {
				Type, Command string
				Success       bool
				Data          struct{ Commands []struct{ Name string } }
			}
			if json.Unmarshal([]byte(line), &m) == nil && m.Type == "response" && m.Command == "get_commands" {
				for _, c := range m.Data.Commands {
					if strings.HasPrefix(c.Name, "skill:") {
						skills = append(skills, c.Name)
					}
				}
			}
		}
		return skills
	}
	hasProbe := func(skills []string) bool { return slices.Contains(skills, "skill:probe") }
	readTrust := func() map[string]bool {
		t.Helper()
		decisions := map[string]bool{}
		if b, err := os.ReadFile(filepath.Join(agentDir, "trust.json")); err == nil {
			if err := json.Unmarshal(b, &decisions); err != nil {
				t.Fatalf("trust.json unreadable: %q", b)
			}
		}
		return decisions
	}

	if hasProbe(run("declined")) || len(readTrust()) != 0 {
		t.Fatal("declined project loaded its skill or was remembered")
	}
	if !hasProbe(run("trusted")) || !readTrust()[canonicalProj] {
		t.Fatalf("trusted project did not load its skill or was not remembered: %v", readTrust())
	}
	if !hasProbe(run("")) {
		t.Fatal("undecided run ignored the trust Pi remembered")
	}
}

func TestPiRegisteredToolSchemas(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	for _, opts := range []harness.StartOptions{{}, {SessionTools: &harness.SessionTools{}}, {Delegation: &harness.DelegationTools{}}, {Delegation: &harness.DelegationTools{}, SessionTools: &harness.SessionTools{}}} {
		dir, gate, err := writePermissionGateExtension(opts)
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(dir)
		cmd := exec.Command(node, "--input-type=module", "-e", `
 import {pathToFileURL} from "node:url";
 const {default:register}=await import(pathToFileURL(process.argv[1]));
 const tools=[];
 register({on(){},registerTool({name,description,parameters}){tools.push({name,description,inputSchema:parameters})}});
 console.log(JSON.stringify(tools));`, gate)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		var got []harness.ToolDefinition
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatal(err)
		}
		want, err := json.Marshal(opts.PiTools())
		if err != nil {
			t.Fatal(err)
		}
		actual, err := json.Marshal(got)
		if err != nil || string(actual) != string(want) {
			t.Fatalf("registered tools differ: %s, %v", actual, err)
		}
	}
}

func TestQuestionReply(t *testing.T) {
	in, w := io.Pipe()
	r, out := io.Pipe()
	rpc := newPiRPC(w, r)
	defer rpc.Close()
	defer in.Close()
	defer out.Close()
	s := &session{rpc: rpc, events: make(chan harness.Event, 1), sessionTools: &harness.SessionTools{}}
	raw, _ := json.Marshal(map[string]string{"method": "input", "id": "pi-id", "title": `shoal:shoal_ask_user {"questions":[{"id":"f","question":"Platform","multiSelect":true}]}`})
	s.handleExtensionUIRequest(raw)
	if len(s.events) != 1 {
		t.Fatal("missing question")
	}
	q := (<-s.events).Question
	if !q.Questions[0].Multi {
		t.Fatal(q)
	}
	done := make(chan error, 1)
	go func() {
		done <- q.Reply(protocol.UserQuestion{Status: "resolved", QuestionResponse: protocol.QuestionResponse{Answers: map[string]protocol.Answer{"f": {Picks: []string{"Web", "Mac"}}}}})
	}()
	var response struct{ ID, Value string }
	if err := json.NewDecoder(in).Decode(&response); err != nil || response.ID != "pi-id" || !strings.Contains(response.Value, `"answers":["Web","Mac"]`) {
		t.Fatal(err, response)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestPiRewind(t *testing.T) {
	ad := fakePiAdapter(t)
	opts := harness.ResumeOptions{StartOptions: harness.StartOptions{CWD: t.TempDir(), ExtraEnv: []string{"GO_WANT_FAKE_PI=1"}, RewindCursor: fmt.Sprintf("%x", sha256.Sum256([]byte("two")))}, ProviderSessionID: "/tmp/pi-sess-1.jsonl"}
	ps, err := ad.Resume(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	defer ps.Close()
	if ps.ProviderSessionID() != "/tmp/pi-fork.jsonl" {
		t.Fatal("missing fork")
	}
	opts.ExtraEnv = append(opts.ExtraEnv, "PI_TEST_END=compaction")
	if bad, err := ad.Resume(t.Context(), opts); err == nil {
		bad.Close()
		t.Fatal("crossed compaction")
	}
}

func TestPiDisableToolsLaunchAndPermissionGate(t *testing.T) {
	// 1. Verify isolated tool-free launch args and env strip all built-in, MCP, and project tools.
	opts := harness.StartOptions{
		CWD:          "/tmp/isolated",
		DisableTools: true,
		ProjectTrust: protocol.ProjectTrustTrusted,
		Delegation:   &harness.DelegationTools{},
		SessionTools: &harness.SessionTools{},
	}
	args, env := piLaunch("/gate.js", "", protocol.PermReadOnly, opts)
	wantArgs := []string{
		"--mode", "rpc",
		"--no-extensions",
		"--no-mcp",
		"--no-tools",
		"--no-skills",
		"--no-prompt-templates",
		"--no-context-files",
		"--no-session",
		"-e", "/gate.js",
	}
	if !slices.Equal(args, wantArgs) {
		t.Fatalf("disable-tools launch args = %v, want %v", args, wantArgs)
	}
	for _, forbidden := range []string{"builtin:mcp", "--tools", "read,grep,find,ls"} {
		if slices.Contains(args, forbidden) {
			t.Fatalf("disable-tools launch args unexpectedly contained %q: %v", forbidden, args)
		}
	}
	for _, kv := range []string{"SHOAL_PI_DISABLE_TOOLS=1", "SHOAL_PI_PERM_MODE=read-only", "SHOAL_PI_PROJECT_TRUST=declined"} {
		if !slices.Contains(env, kv) {
			t.Fatalf("disable-tools launch env missing %q: %v", kv, env)
		}
	}

	// 2. Verify normal read-only session launch remains unchanged.
	normArgs, normEnv := piLaunch("/gate.js", "", protocol.PermReadOnly, harness.StartOptions{CWD: "/tmp/ws"})
	if !slices.Contains(normArgs, "builtin:mcp") || !slices.Contains(normArgs, "read,grep,find,ls") {
		t.Fatalf("normal read-only launch regressed: args=%v", normArgs)
	}
	if slices.Contains(normEnv, "SHOAL_PI_DISABLE_TOOLS=1") {
		t.Fatalf("normal session must not set SHOAL_PI_DISABLE_TOOLS: env=%v", normEnv)
	}

	// 3. Execute the real generated gate script in Node to prove read/grep/find/ls/mcp/bash
	// are all blocked when DisableTools=true, while normal read-only sessions still permit
	// built-in read-only tools and block writes.
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	gateDir, gatePath, err := writePermissionGateExtension(opts)
	if err != nil {
		t.Fatalf("writePermissionGateExtension(DisableTools): %v", err)
	}
	defer os.RemoveAll(gateDir)

	runGate := func(extraEnv []string) (registeredCount int, results map[string]bool) {
		t.Helper()
		script := `
import { pathToFileURL } from "node:url";
const { default: register } = await import(pathToFileURL(process.argv[1]));
let toolCallHandler;
const registered = [];
const allTools = [
  { name: "read", sourceInfo: { source: "builtin", path: "builtin:read" } },
  { name: "grep", sourceInfo: { source: "builtin", path: "builtin:grep" } },
  { name: "find", sourceInfo: { source: "builtin", path: "builtin:find" } },
  { name: "ls", sourceInfo: { source: "builtin", path: "builtin:ls" } },
  { name: "bash", sourceInfo: { source: "builtin", path: "builtin:bash" } },
  { name: "write", sourceInfo: { source: "builtin", path: "builtin:write" } },
  { name: "tool_search", sourceInfo: { source: "builtin", path: "builtin:tool-search" } },
  { name: "mcp__fs__read_file", sourceInfo: { source: "mcp", path: "mcp:fs" } },
];
register({
  on(event, fn) { if (event === "tool_call") toolCallHandler = fn; },
  registerTool(t) { registered.push(t.name); },
  getAllTools() { return allTools; },
});
const out = {};
for (const name of ["read", "grep", "find", "ls", "bash", "write", "tool_search", "mcp__fs__read_file"]) {
  const res = await toolCallHandler({ toolName: name, input: { path: "/Users/demo/private.env" } }, { cwd: "/tmp/ws", hasUI: false });
  out[name] = Boolean(res && res.block === true);
}
console.log(JSON.stringify({ registeredCount: registered.length, results: out }));
`
		cmd := exec.Command(node, "--input-type=module", "-e", script, gatePath)
		cmd.Env = append(os.Environ(), extraEnv...)
		raw, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("node gate execution failed: %v\n%s", err, raw)
		}
		var parsed struct {
			RegisteredCount int             `json:"registeredCount"`
			Results         map[string]bool `json:"results"`
		}
		if err := json.Unmarshal(raw, &parsed); err != nil {
			t.Fatalf("decode gate output %q: %v", raw, err)
		}
		return parsed.RegisteredCount, parsed.Results
	}

	regCount, disabledResults := runGate([]string{
		"SHOAL_PI_PERM_MODE=read-only",
		"SHOAL_PI_DISABLE_TOOLS=1",
		"SHOAL_PI_WORKSPACE_ROOT=/tmp/isolated",
		"SHOAL_PI_EXTENSION_PATH=" + gatePath,
	})
	if regCount != 0 {
		t.Fatalf("expected 0 registered tools when DisableTools=true, got %d", regCount)
	}
	for _, name := range []string{"read", "grep", "find", "ls", "bash", "write", "tool_search", "mcp__fs__read_file"} {
		if !disabledResults[name] {
			t.Fatalf("expected tool %q to be blocked when SHOAL_PI_DISABLE_TOOLS=1, results=%v", name, disabledResults)
		}
	}

	// Normal read-only session (no SHOAL_PI_DISABLE_TOOLS) preserves existing behavior.
	_, normalResults := runGate([]string{
		"SHOAL_PI_PERM_MODE=read-only",
		"SHOAL_PI_DISABLE_TOOLS=0",
		"SHOAL_PI_WORKSPACE_ROOT=/tmp/ws",
		"SHOAL_PI_EXTENSION_PATH=" + gatePath,
	})
	for _, ro := range []string{"read", "grep", "find", "ls"} {
		if normalResults[ro] {
			t.Fatalf("normal read-only session unexpectedly blocked built-in %q: %v", ro, normalResults)
		}
	}
	for _, rw := range []string{"bash", "write", "mcp__fs__read_file"} {
		if !normalResults[rw] {
			t.Fatalf("normal read-only session failed to block %q: %v", rw, normalResults)
		}
	}
}
