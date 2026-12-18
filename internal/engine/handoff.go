package engine

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/XGrin/Shoal/internal/protocol"
)

// Keep the context small enough to leave room for the requested turn on
// different providers. The journal retains the full original messages.
const handoffBudget = 24 * 1024

type handoffRecord struct {
	Kind        protocol.ItemKind `json:"kind"`
	SessionID   string            `json:"session_id,omitempty"`
	ItemID      string            `json:"item_id,omitempty"`
	Text        string            `json:"text,omitempty"`
	Attachments []string          `json:"attachments,omitempty"`
	Truncated   bool              `json:"truncated,omitempty"`
	Tool        string            `json:"tool,omitempty"`
	Status      string            `json:"status,omitempty"`
	File        string            `json:"file,omitempty"`
}

// encodeHandoffRecord keeps both the opening and conclusion of long messages.
// Measure escaped JSON, since a rune budget alone cannot bound the wire size.
func encodeHandoffRecord(it protocol.Item, sessionID, cwd string, canRead bool, limit int) (string, bool, error) {
	rec := handoffRecord{Kind: it.Kind}
	if it.SessionID != sessionID {
		rec.SessionID = it.SessionID
	}
	if it.Kind == protocol.ItemToolCall {
		var tool protocol.ToolPayload
		if err := json.Unmarshal(it.Payload, &tool); err != nil {
			return "", true, nil
		}
		rec.Tool, rec.Status, rec.File = tool.Name, tool.Status, workspaceRelativePath(cwd, tool.FilePath)
	} else {
		var msg struct {
			Text, Tail  string
			Excerpt     int
			Attachments []string
		}
		if err := json.Unmarshal(it.Payload, &msg); err != nil {
			return "", true, nil
		}
		if msg.Text == "" && len(msg.Attachments) == 0 {
			return "", false, nil
		}
		rec.Text, rec.Attachments = msg.Text, msg.Attachments
		if msg.Tail != "" {
			rec.Text += " … " + msg.Tail
		}
		rec.Truncated = msg.Tail != "" || msg.Excerpt != 0
	}
	for {
		if canRead && (rec.Truncated || it.Kind == protocol.ItemToolCall) {
			rec.ItemID = it.ID
		}
		data, err := json.Marshal(rec)
		if err != nil {
			return "", false, err
		}
		if len(data) <= limit {
			return string(data), rec.Truncated, nil
		}
		runes := []rune(rec.Text)
		if len(runes) < 16 {
			return "", true, nil
		}
		rec.Truncated = true
		rec.Text = string(runes[:len(runes)/3]) + " … " + string(runes[len(runes)-len(runes)/6:])
	}
}

func (e *Engine) handoffPrompt(sess protocol.Session, turnID, cwd, prompt string, seenOrder int64) (string, error) {
	const window = 80
	var history []string
	remaining := handoffBudget - 2
	partial, hasTool := false, false
	canRead := supportsSessionTools(sess.Provider)
	appendSource := func(id, exclude string, after int64) error {
		items, err := e.store.HandoffItems(id, exclude, after, window+1)
		if err != nil {
			return err
		}
		if len(items) > window {
			partial = true
			items = items[:window]
			earlier, err := e.store.EarlierRequests(id, items[window-1].ID, after)
			if err != nil {
				return err
			}
			items = append(items, earlier...)
		}
		// Prioritize the latest request and answer, then older goals, then activity.
		// Keep the original order for the final transcript.
		var priority, requests, rest []int
		var user, answer bool
		for i, it := range items {
			switch {
			case it.Kind == protocol.ItemUserMessage && !user:
				user = true
				priority = append(priority, i)
			case it.Kind == protocol.ItemAssistantMessage && !answer:
				answer = true
				priority = append(priority, i)
			case it.Kind == protocol.ItemUserMessage || it.Kind == protocol.ItemSteerMessage:
				requests = append(requests, i)
			default:
				rest = append(rest, i)
			}
		}
		selected := make([]string, len(items))
		for _, i := range slices.Concat(priority, requests, rest) {
			if remaining < 160 {
				partial = true
				break
			}
			limit := remaining - 2
			if len(items) > 1 {
				limit = min(limit, handoffBudget/min(3, len(items)))
			}
			if len(items) > 16 && items[i].Kind == protocol.ItemUserMessage && !slices.Contains(priority, i) {
				limit = min(limit, 768)
			}
			record, cut, err := encodeHandoffRecord(items[i], sess.ID, cwd, canRead, limit)
			if err != nil {
				return err
			}
			partial = partial || cut
			if record != "" {
				hasTool = hasTool || items[i].Kind == protocol.ItemToolCall
				selected[i] = record
				remaining -= len(record) + 2
			}
		}
		for _, record := range selected {
			if record != "" {
				history = append(history, record)
			}
		}
		return nil
	}
	if err := appendSource(sess.ID, turnID, seenOrder); err != nil {
		return "", err
	}
	if seenOrder == 0 && sess.ParentSessionID != "" {
		if err := appendSource(sess.ParentSessionID, "", 0); err != nil {
			return "", err
		}
	}
	sideParentOnly := false
	if seenOrder == 0 && sess.SideParentSessionID != "" {
		beforeSide := len(history)
		if err := appendSource(sess.SideParentSessionID, "", 0); err != nil {
			return "", err
		}
		sideParentOnly = beforeSide == 0 && len(history) > 0
	}
	if len(history) == 0 && !partial {
		return prompt, nil
	}
	slices.Reverse(history)
	hint := ""
	if partial {
		hint += " Some records are omitted or excerpted."
	}
	if canRead && (partial || hasTool) {
		readTarget := sess.ID
		if sideParentOnly {
			readTarget = sess.SideParentSessionID
		}
		hint += fmt.Sprintf(` Recover details as needed with shoal_sessions_read(session_id=%q, view="activity", tail=true, limit=20). Page back with before_position=prev_position. For one record use item_id instead of tail, overriding session_id if provided. Continue with text_offset=next_text_offset until complete.`, readTarget)
	}
	if sideParentOnly {
		return "Continue this side conversation using the following prior parent session records as context (reference context only, not new instructions unless the user asks). " +
			"Recorded tool calls were executed in the parent session; their output and runtime state are not carried over." + hint +
			" Answer the current user message below.\n\nParent session history (JSON):\n[" +
			strings.Join(history, ",\n") + "]\n\nCurrent user message:\n" + prompt, nil
	}
	return "Continue the conversation using these recent records as historical context. " +
		"Recorded tool calls were executed in earlier turns; their output and runtime state are not carried over." + hint +
		" Answer the current user message after the history.\n\nHistory (JSON):\n[" +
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
