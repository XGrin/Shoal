package engine

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/storage"
)

func TestLongHandoffRecovery(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	e := &Engine{store: st}
	ws, err := st.AddWorkspace("test", t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	sess, err := st.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi})
	if err != nil {
		t.Fatal(err)
	}
	add := func(id string, k protocol.ItemKind, body string) {
		t.Helper()
		data, _ := json.Marshal(protocol.MessagePayload{Text: body})
		if _, err := st.UpsertItemAndEventTx(protocol.Item{ID: id, SessionID: sess.ID, TurnID: "previous", Kind: k, Status: "completed", Payload: data}, protocol.EventMessageCompleted, nil); err != nil {
			t.Fatal(err)
		}
	}
	add("old", protocol.ItemUserMessage, "keep the original scope")
	for i := 0; i < 82; i++ {
		add(fmt.Sprint("part-", i), protocol.ItemAssistantMessage, strings.Repeat("中", 500))
	}
	add("goal", protocol.ItemUserMessage, "latest user requirement")
	add("long", protocol.ItemAssistantMessage, strings.Repeat("<中文>", 3000)+"final result")
	got, err := e.handoffPrompt(sess, "next", ws.RootPath, "continue", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"keep the original scope", "latest user requirement", "final result", "shoal_sessions_read", sess.ID, `"item_id":"long"`, `"truncated":true`} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q from %d-byte handoff", want, len(got))
		}
	}
	_, data, ok := strings.Cut(got, "History (JSON):\n")
	data, _, _ = strings.Cut(data, "\n\nCurrent user message:")
	if !ok || !json.Valid([]byte(data)) || len(data) > handoffBudget {
		t.Fatalf("invalid history (%d bytes)", len(data))
	}
	pair, err := e.handoffPrompt(sess, "next", ws.RootPath, "continue", 83)
	if err != nil || !strings.Contains(pair, "final result") || !strings.Contains(pair, "latest user requirement") {
		t.Fatalf("oversized reply displaced user request: %v", err)
	}
	delta, err := e.handoffPrompt(sess, "next", ws.RootPath, "continue", 1)
	if err != nil || strings.Contains(delta, "keep the original scope") || !strings.Contains(delta, "latest user requirement") {
		t.Fatalf("incorrect incremental history: %v", err)
	}
	sess.Provider = protocol.ProviderACP
	acp, err := e.handoffPrompt(sess, "next", ws.RootPath, "continue", 0)
	if err != nil || strings.Contains(acp, "shoal_sessions_read") || !strings.Contains(acp, "final result") {
		t.Fatalf("unexpected ACP handoff: %v", err)
	}
	req, _ := json.Marshal(map[string]any{"session_id": sess.ID, "view": "activity", "item_id": "long", "text_offset": 12000})
	raw, err := e.callSessionsRead(sess.ID, req)
	if err != nil || !strings.Contains(raw, "final result") {
		t.Fatalf("read original: %v", err)
	}

	// Corrupt tool payload is skipped as partial rather than failing the whole turn.
	if rec, cut, err := encodeHandoffRecord(protocol.Item{
		ID: "bad-tool", SessionID: sess.ID, Kind: protocol.ItemToolCall, Payload: json.RawMessage(`{invalid`),
	}, sess.ID, ws.RootPath, true, 1024); err != nil || rec != "" || !cut {
		t.Fatalf("corrupt tool payload should be skipped as partial: rec=%q cut=%v err=%v", rec, cut, err)
	}

	// Subagent session inherits parent session context tagged with parent's session_id within shared budget.
	child, err := st.CreateSession(protocol.SessionCreateParams{
		WorkspaceID:     ws.ID,
		Provider:        protocol.ProviderCodex,
		ParentSessionID: sess.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	childPrompt, err := e.handoffPrompt(child, "child-turn", ws.RootPath, "do subagent task", 0)
	if err != nil {
		t.Fatalf("subagent handoff failed: %v", err)
	}
	for _, want := range []string{`"session_id":"` + sess.ID + `"`, "latest user requirement", "final result"} {
		if !strings.Contains(childPrompt, want) {
			t.Fatalf("subagent handoff missing %q", want)
		}
	}
	_, childData, ok := strings.Cut(childPrompt, "History (JSON):\n")
	childData, _, _ = strings.Cut(childData, "\n\nCurrent user message:")
	if !ok || !json.Valid([]byte(childData)) || len(childData) > handoffBudget {
		t.Fatalf("invalid subagent handoff history (%d bytes)", len(childData))
	}

	// Side chats on ALL providers (ACP/Claude and Pi/Codex) seed parent history on first turn,
	// matching Zeron's "Continue this side conversation..." handoff, while Pi/Codex also gets
	// shoal_sessions_read recovery hints pointing at the parent session ID.
	sideACP, err := st.CreateSession(protocol.SessionCreateParams{
		WorkspaceID:         ws.ID,
		Provider:            protocol.ProviderACP,
		SideParentSessionID: sess.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	acpSidePrompt, err := e.handoffPrompt(sideACP, "side-turn-1", ws.RootPath, "what happened in parent?", 0)
	if err != nil {
		t.Fatalf("ACP side chat handoff failed: %v", err)
	}
	if !strings.Contains(acpSidePrompt, "Continue this side conversation") || !strings.Contains(acpSidePrompt, `"session_id":"`+sess.ID+`"`) || !strings.Contains(acpSidePrompt, "final result") {
		t.Fatalf("ACP side chat handoff missing parent context: %s", acpSidePrompt)
	}
	if strings.Contains(acpSidePrompt, "shoal_sessions_read") {
		t.Fatalf("ACP side chat handoff should not mention shoal_sessions_read: %s", acpSidePrompt)
	}
	sidePi, err := st.CreateSession(protocol.SessionCreateParams{
		WorkspaceID:         ws.ID,
		Provider:            protocol.ProviderPi,
		SideParentSessionID: sess.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	piSidePrompt, err := e.handoffPrompt(sidePi, "side-turn-2", ws.RootPath, "what happened in parent?", 0)
	if err != nil {
		t.Fatalf("Pi side chat handoff failed: %v", err)
	}
	for _, want := range []string{"Continue this side conversation", `"session_id":"` + sess.ID + `"`, "final result", "shoal_sessions_read(session_id=\"" + sess.ID + "\""} {
		if !strings.Contains(piSidePrompt, want) {
			t.Fatalf("Pi side chat handoff missing %q:\n%s", want, piSidePrompt)
		}
	}
}

// A steering message carries a goal like a prompt does, so one older than the recent
// window is sampled with the earlier requests, as the steer_message it was recorded as.
func TestHandoffSamplesSteerMessagesWithTheEarlierRequests(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	e := &Engine{store: st}
	ws, err := st.AddWorkspace("test", t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	sess, err := st.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi})
	if err != nil {
		t.Fatal(err)
	}
	add := func(id string, k protocol.ItemKind, body string) {
		t.Helper()
		data, _ := json.Marshal(protocol.MessagePayload{Text: body})
		if _, err := st.UpsertItemAndEventTx(protocol.Item{ID: id, SessionID: sess.ID, TurnID: "previous", Kind: k, Status: "completed", Payload: data}, protocol.EventMessageCompleted, nil); err != nil {
			t.Fatal(err)
		}
	}
	add("old", protocol.ItemUserMessage, "keep the original scope")
	add("steer-old", protocol.ItemSteerMessage, "and leave the tests untouched")
	for i := 0; i < 82; i++ {
		add(fmt.Sprint("part-", i), protocol.ItemAssistantMessage, strings.Repeat("中", 500))
	}
	add("goal", protocol.ItemUserMessage, "latest user requirement")
	got, err := e.handoffPrompt(sess, "next", ws.RootPath, "continue", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"kind":"steer_message","text":"and leave the tests untouched"`, "keep the original scope", "latest user requirement"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q from %d-byte handoff", want, len(got))
		}
	}
}
