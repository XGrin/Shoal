package engine

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"

	"github.com/XGrin/Shoal/internal/protocol"
)

// Keep the context small enough to leave room for the requested turn on
// different providers. The journal retains the full original messages.
const handoffBudget = 24 * 1024

func (e *Engine) handoffPrompt(sessionID, parentID, turnID, cwd, prompt string, seenOrder int64) (string, error) {
	items, err := e.store.HandoffItems(sessionID, turnID, seenOrder, 80)
	if err != nil {
		return "", err
	}
	if seenOrder == 0 && parentID != "" {
		parent, err := e.store.HandoffItems(parentID, "", 0, 80)
		if err != nil {
			return "", err
		}
		items = append(items, parent...)
	}

	var history []string
	size := 2
	for _, item := range items {
		record := map[string]string{"kind": string(item.Kind)}
		if item.Kind == protocol.ItemToolCall {
			var tool protocol.ToolPayload
			if json.Unmarshal(item.Payload, &tool) != nil {
				continue
			}
			record["tool"] = tool.Name
			record["status"] = tool.Status
			if path := workspaceRelativePath(cwd, tool.FilePath); path != "" {
				record["file"] = path
			}
		} else {
			var message protocol.MessagePayload
			if json.Unmarshal(item.Payload, &message) != nil || message.Text == "" {
				continue
			}
			record["text"] = message.Text
		}
		data, err := json.Marshal(record)
		if err != nil {
			return "", err
		}
		size += len(data) + 1
		if size > handoffBudget {
			break
		}
		history = append(history, string(data))
	}
	if len(history) == 0 {
		return prompt, nil
	}
	slices.Reverse(history)
	return "Continue the conversation using these recent records as historical context. " +
		"Recorded tool calls were executed in earlier turns; their output and runtime state are not carried over. " +
		"Answer the current user message after the history.\n\nHistory (JSON):\n[" +
		strings.Join(history, ",\n") + "]\n\nCurrent user message:\n" + prompt, nil
}

func workspaceRelativePath(cwd, path string) string {
	if path == "" {
		return ""
	}
	if filepath.IsAbs(path) {
		rel, err := filepath.Rel(cwd, path)
		if err != nil {
			return ""
		}
		path = rel
	}
	path = filepath.Clean(path)
	if !filepath.IsLocal(path) || path == "." {
		return ""
	}
	return filepath.ToSlash(path)
}
