package codex

import (
	"encoding/json"
	"fmt"

	"github.com/XGrin/Shoal/internal/harness"
)

func (s *session) handleDynamicToolCall(id json.RawMessage, raw json.RawMessage) {
	var call struct {
		ThreadID  string          `json:"threadId"`
		Tool      string          `json:"tool"`
		Arguments json.RawMessage `json:"arguments"`
	}
	result, err := "", fmt.Errorf("unsupported tool request")
	if json.Unmarshal(raw, &call) == nil && call.ThreadID == s.threadID {
		switch {
		case harness.IsSessionTool(call.Tool) && s.sessionTools != nil && s.sessionTools.Call != nil:
			result, err = s.sessionTools.Call(s.ctx, call.Tool, call.Arguments)
		case s.delegation != nil:
			result, err = s.delegation.Call(s.ctx, call.Tool, call.Arguments)
		}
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
