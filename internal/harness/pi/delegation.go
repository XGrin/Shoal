package pi

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

func (s *session) handleDelegationRequest(id, name, args string) {
	result, err := s.delegation.Call(s.ctx, strings.TrimPrefix(name, "shoal:"), json.RawMessage(args))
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
