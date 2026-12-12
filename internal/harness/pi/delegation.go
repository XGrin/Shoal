package pi

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
)

func (s *session) handleShoalToolRequest(id, name, args string) {
	toolName := strings.TrimPrefix(name, "shoal:")
	var (
		result string
		err    = fmt.Errorf("unsupported tool %q", toolName)
	)
	switch {
	case harness.IsSessionTool(toolName) && s.sessionTools != nil && s.sessionTools.Call != nil:
		result, err = s.sessionTools.Call(s.ctx, toolName, json.RawMessage(args))
	case s.delegation != nil:
		result, err = s.delegation.Call(s.ctx, toolName, json.RawMessage(args))
	}
	if s.ctx.Err() != nil {
		return
	}
	if err != nil {
		result = err.Error()
	}
	ctx, cancel := context.WithTimeout(s.ctx, 2*time.Second)
	defer cancel()
	_ = s.rpc.Send(ctx, map[string]any{"type": "extension_ui_response", "id": id, "value": result})
}
