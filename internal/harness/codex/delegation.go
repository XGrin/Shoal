package codex

import (
	"encoding/json"
	"fmt"
)

func delegationTools() []json.RawMessage {
	const task = `{"type":"object","properties":{"provider":{"type":"string"},"model":{"type":"string","description":"Call shoal_list_models for the provider and copy the exact id. Omit for the default."},"task":{"type":"string"},"new_worktree":{"type":"boolean"},"mode":{"type":"string","enum":["async","wait"]},"permission_mode":{"type":"string","description":"Omit to inherit. Only restrict if requested.","enum":["read-only","ask","workspace-write","full-access"]}},"required":["task"],"additionalProperties":false}`
	return []json.RawMessage{
		json.RawMessage(`{"name":"shoal_delegate","description":"Start a child with the complete task. It shares your directory and inherits your permissions by default. Use new_worktree only for an isolated Git checkout. Default async: continue or end your turn, results arrive automatically. Never poll. Use mode wait only for a short blocking task.","inputSchema":` + task + `}`),
		json.RawMessage(`{"name":"shoal_delegate_many","description":"Start several independent subagents at once. Results are delivered automatically.","inputSchema":{"type":"object","properties":{"requests":{"type":"array","items":` + task + `,"minItems":1,"maxItems":8}},"required":["requests"],"additionalProperties":false}}`),
		json.RawMessage(`{"name":"shoal_list_models","description":"List exact model IDs, labels and reasoning levels for a subagent provider.","inputSchema":{"type":"object","properties":{"provider":{"type":"string"}},"required":["provider"],"additionalProperties":false}}`),
		json.RawMessage(`{"name":"shoal_subagent_agents","description":"List available subagent providers and models.","inputSchema":{"type":"object","properties":{},"additionalProperties":false}}`),
	}
}

func (s *session) handleDelegationTool(id json.RawMessage, raw json.RawMessage) {
	var call struct {
		ThreadID  string          `json:"threadId"`
		Tool      string          `json:"tool"`
		Arguments json.RawMessage `json:"arguments"`
	}
	result, err := "", fmt.Errorf("unsupported delegation request")
	if s.delegation != nil && json.Unmarshal(raw, &call) == nil && call.ThreadID == s.threadID {
		result, err = s.delegation.Call(s.ctx, call.Tool, call.Arguments)
	}
	if s.ctx.Err() != nil {
		return
	}
	if err != nil {
		result = err.Error()
	}
	_ = s.rpc.Respond(id, map[string]any{
		"success":      err == nil,
		"contentItems": []map[string]string{{"type": "inputText", "text": result}},
	})
}
