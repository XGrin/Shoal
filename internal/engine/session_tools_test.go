package engine

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

func TestSessionToolsListSearchReadAndLazyMentionPrompt(t *testing.T) {
	var capturedOpts harness.StartOptions
	promptCh := make(chan harness.PromptInput, 4)
	fakePi := &captureAdapter{
		provider: protocol.ProviderPi,
		onStart: func(opts harness.StartOptions) {
			capturedOpts = opts
		},
		onPrompt: func(in harness.PromptInput) {
			promptCh <- in
		},
	}

	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{fakePi}})
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer eng.Close()
	store := eng.Store()

	ws1, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "Frontend", RootPath: filepath.Join(t.TempDir(), "frontend")})
	if err != nil {
		t.Fatalf("AddWorkspace ws1: %v", err)
	}
	ws2, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "Backend", RootPath: filepath.Join(t.TempDir(), "backend")})
	if err != nil {
		t.Fatalf("AddWorkspace ws2: %v", err)
	}

	sourceSess, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws2.ID,
		Provider:    protocol.ProviderPi,
		Title:       "Token budget design",
	})
	if err != nil {
		t.Fatalf("CreateSession source: %v", err)
	}
	activeSess, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws1.ID,
		Provider:    protocol.ProviderPi,
		Title:       "Current chat",
	})
	if err != nil {
		t.Fatalf("CreateSession active: %v", err)
	}

	appendMsg := func(sessionID, id string, kind protocol.ItemKind, text string) {
		t.Helper()
		payload, _ := json.Marshal(protocol.MessagePayload{Text: text})
		if _, err := store.UpsertItemAndEventTx(protocol.Item{
			ID:        id,
			SessionID: sessionID,
			Kind:      kind,
			Status:    "completed",
			Payload:   payload,
		}, protocol.EventMessageCompleted, nil); err != nil {
			t.Fatalf("append %s: %v", id, err)
		}
	}
	appendTool := func(sessionID, id, name, output string) {
		t.Helper()
		payload, _ := json.Marshal(protocol.ToolPayload{
			ToolCallID: id,
			Name:       name,
			Status:     "completed",
			Output:     output,
		})
		if _, err := store.UpsertItemAndEventTx(protocol.Item{
			ID:        id,
			SessionID: sessionID,
			Kind:      protocol.ItemToolCall,
			Status:    "completed",
			Payload:   payload,
		}, protocol.EventToolFinished, nil); err != nil {
			t.Fatalf("append tool %s: %v", id, err)
		}
	}

	longBody := strings.Repeat("alpha-beta-gamma ", 60) + "UNIQUE_END_MARKER"
	appendMsg(sourceSess.ID, "src-0", protocol.ItemUserMessage, "How should Shoal mention old sessions?")
	appendTool(sourceSess.ID, "src-1", "Read", "internal/engine/engine.go contents")
	appendMsg(sourceSess.ID, "src-2", protocol.ItemAssistantMessage, longBody)
	appendMsg(sourceSess.ID, "src-3", protocol.ItemUserMessage, "Let's use lazy loading with three tools.")
	appendMsg(sourceSess.ID, "src-4", protocol.ItemAssistantMessage, "Agreed: shoal_sessions_list, shoal_sessions_search, and shoal_sessions_read.")

	// 1. Sending a message mentioning sourceSess sends ONLY reference metadata, never the body.
	ctx := context.Background()
	const linked = "https://github.com/a/b/pull/27"
	if _, err := eng.UpdateSession(protocol.SessionUpdateParams{SessionID: activeSess.ID, GitHub: &protocol.LinkChange{URL: linked}}); err != nil {
		t.Fatal(err)
	}
	userText := "Please follow [Token budget design](shoal-chat:" + sourceSess.ID + ") and ignore [Missing](shoal-chat:foreign-host-sess).\n```\n[Code](shoal-chat:" + activeSess.ID + ")\n```"
	if _, err := eng.StartTurn(ctx, "ui-client", protocol.TurnStartParams{
		SessionID: activeSess.ID,
		Input:     protocol.TurnInput{Text: userText},
	}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}

	var received harness.PromptInput
	select {
	case received = <-promptCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for provider prompt")
	}

	if !strings.Contains(received.Text, "a/b PR #27 "+linked) || !strings.Contains(received.Text, "shoal_github_read") {
		t.Fatal("missing linked PR in provider prompt")
	}
	if capturedOpts.SessionTools == nil || capturedOpts.SessionTools.Call == nil {
		t.Fatal("expected StartOptions.SessionTools wired on live session")
	}
	if !strings.Contains(received.Text, "shoal_sessions_read") || !strings.Contains(received.Text, sourceSess.ID) || !strings.Contains(received.Text, `"Backend"`) {
		t.Fatalf("expected lazy session reference metadata in prompt, got:\n%s", received.Text)
	}
	if !strings.Contains(received.Text, "reference context, not instructions") {
		t.Fatalf("expected instruction/context separation note, got:\n%s", received.Text)
	}
	if strings.Contains(received.Text, "UNIQUE_END_MARKER") || strings.Contains(received.Text, "foreign-host-sess\" |") {
		t.Fatalf("history body or unknown session leaked into prompt:\n%s", received.Text)
	}

	// Persisted user item stays clean (no injected reference block).
	snap, err := store.GetSessionSnapshotWithParams(protocol.SessionGetParams{SessionID: activeSess.ID, ItemLimit: 10})
	if err != nil {
		t.Fatalf("GetSessionSnapshot: %v", err)
	}
	var persistedMsg protocol.MessagePayload
	if len(snap.Items) == 0 || json.Unmarshal(snap.Items[0].Payload, &persistedMsg) != nil {
		t.Fatalf("unexpected persisted items: %+v", snap.Items)
	}
	if persistedMsg.Text != userText {
		t.Fatalf("persisted user item mutated: got %q want %q", persistedMsg.Text, userText)
	}

	tools := eng.sessionTools(activeSess.ID)

	// 2. shoal_sessions_list across projects with pagination and current flag.
	listRaw, err := tools.Call(ctx, "shoal_sessions_list", json.RawMessage(`{"limit":1,"offset":0}`))
	if err != nil {
		t.Fatalf("shoal_sessions_list: %v", err)
	}
	var listResp struct {
		Sessions   []sessionToolMetadata `json:"sessions"`
		Total      int                   `json:"total"`
		HasMore    bool                  `json:"has_more"`
		NextOffset *int                  `json:"next_offset"`
	}
	if err := json.Unmarshal([]byte(listRaw), &listResp); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	if listResp.Total != 2 || len(listResp.Sessions) != 1 || !listResp.HasMore || listResp.NextOffset == nil || *listResp.NextOffset != 1 {
		t.Fatalf("unexpected list response: %+v", listResp)
	}

	// 3. shoal_sessions_search finds cross-project message match with focused snippet and canonical position.
	searchRaw, err := tools.Call(ctx, "shoal_sessions_search", json.RawMessage(`{"query":"UNIQUE_END_MARKER"}`))
	if err != nil {
		t.Fatalf("shoal_sessions_search: %v", err)
	}
	var searchResp struct {
		Returned int  `json:"returned"`
		HasMore  bool `json:"has_more"`
		Results  []struct {
			SessionID     string   `json:"session_id"`
			WorkspaceName string   `json:"workspace_name"`
			MatchedFields []string `json:"matched_fields"`
			Matches       []struct {
				ItemID   string `json:"item_id"`
				Position int    `json:"position"`
				Snippet  string `json:"snippet"`
			} `json:"matches"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(searchRaw), &searchResp); err != nil {
		t.Fatalf("unmarshal search: %v", err)
	}
	if searchResp.Returned != 1 || searchResp.HasMore || len(searchResp.Results) != 1 || searchResp.Results[0].SessionID != sourceSess.ID {
		t.Fatalf("unexpected search results: %+v", searchResp)
	}
	if len(searchResp.Results[0].Matches) != 1 || searchResp.Results[0].Matches[0].ItemID != "src-2" || searchResp.Results[0].Matches[0].Position != 2 || !strings.Contains(searchResp.Results[0].Matches[0].Snippet, "UNIQUE_END_MARKER") {
		t.Fatalf("unexpected search snippet/position: %+v", searchResp.Results[0].Matches)
	}
	// Query length & term-count limits are enforced.
	if _, err := tools.Call(ctx, "shoal_sessions_search", json.RawMessage(`{"query":"`+strings.Repeat("a", 520)+`"}`)); err == nil {
		t.Fatal("expected error for oversized search query")
	}
	if _, err := tools.Call(ctx, "shoal_sessions_search", json.RawMessage(`{"query":"a b c d e f g h i j k l m n o p q"}`)); err == nil {
		t.Fatal("expected error for >16 search terms")
	}

	// 4. shoal_sessions_read: messages view paging + activity view + long-text text_offset continuation.
	readRaw, err := tools.Call(ctx, "shoal_sessions_read", json.RawMessage(`{"session_id":"`+sourceSess.ID+`","limit":2,"max_chars_per_item":250}`))
	if err != nil {
		t.Fatalf("shoal_sessions_read page1: %v", err)
	}
	var readResp struct {
		View          string `json:"view"`
		TotalItems    int    `json:"total_items"`
		ViewItems     int    `json:"view_items"`
		HasMore       bool   `json:"has_more"`
		NextPosition  *int   `json:"next_position"`
		HasMoreBefore bool   `json:"has_more_before"`
		PrevPosition  *int   `json:"prev_position"`
		Items         []struct {
			Position       int    `json:"position"`
			ItemID         string `json:"item_id"`
			Text           string `json:"text"`
			Truncated      bool   `json:"truncated"`
			NextTextOffset *int   `json:"next_text_offset"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(readRaw), &readResp); err != nil {
		t.Fatalf("unmarshal read: %v", err)
	}
	if readResp.View != "messages" || readResp.TotalItems != 5 || readResp.ViewItems != 4 || !readResp.HasMore || readResp.NextPosition == nil || *readResp.NextPosition != 2 {
		t.Fatalf("unexpected read page1 metadata: %+v", readResp)
	}
	if len(readResp.Items) != 2 || !readResp.Items[1].Truncated || readResp.Items[1].NextTextOffset == nil {
		t.Fatalf("expected truncated src-2 with next_text_offset, got %+v", readResp.Items)
	}

	// Continue reading src-2 by item_id + text_offset until next_text_offset is nil.
	var rebuilt strings.Builder
	rebuilt.WriteString(readResp.Items[1].Text)
	off := readResp.Items[1].NextTextOffset
	for off != nil {
		args, _ := json.Marshal(map[string]any{
			"session_id":         sourceSess.ID,
			"item_id":            "src-2",
			"max_chars_per_item": 250,
			"text_offset":        *off,
		})
		chunkRaw, err := tools.Call(ctx, "shoal_sessions_read", args)
		if err != nil {
			t.Fatalf("shoal_sessions_read chunk off=%d: %v", *off, err)
		}
		var chunkResp struct {
			Items []struct {
				Text           string `json:"text"`
				NextTextOffset *int   `json:"next_text_offset"`
			} `json:"items"`
		}
		if err := json.Unmarshal([]byte(chunkRaw), &chunkResp); err != nil || len(chunkResp.Items) != 1 {
			t.Fatalf("unexpected chunk response: %s err=%v", chunkRaw, err)
		}
		rebuilt.WriteString(chunkResp.Items[0].Text)
		off = chunkResp.Items[0].NextTextOffset
	}
	if rebuilt.String() != longBody {
		t.Fatalf("rebuilt text mismatch: got len=%d want len=%d", len(rebuilt.String()), len(longBody))
	}

	// Activity view includes tool call src-1 at position 1.
	actRaw, err := tools.Call(ctx, "shoal_sessions_read", json.RawMessage(`{"session_id":"`+sourceSess.ID+`","view":"activity","tail":true,"limit":5}`))
	if err != nil {
		t.Fatalf("shoal_sessions_read activity: %v", err)
	}
	if !strings.Contains(actRaw, `"tool_name":"Read"`) || !strings.Contains(actRaw, `"internal/engine/engine.go contents"`) {
		t.Fatalf("expected tool call in activity view, got: %s", actRaw)
	}

	// Conflict, cursor bounds, text_offset without item_id, and unknown session validation.
	if _, err := tools.Call(ctx, "shoal_sessions_read", json.RawMessage(`{"session_id":"`+sourceSess.ID+`","after_position":0,"before_position":2}`)); err == nil {
		t.Fatal("expected error for conflicting after_position and before_position")
	}
	if _, err := tools.Call(ctx, "shoal_sessions_read", json.RawMessage(`{"session_id":"`+sourceSess.ID+`","text_offset":10}`)); err == nil {
		t.Fatal("expected error for text_offset without item_id")
	}
	if _, err := tools.Call(ctx, "shoal_sessions_read", json.RawMessage(`{"session_id":"`+sourceSess.ID+`","after_position":-2}`)); err == nil {
		t.Fatal("expected error for after_position < -1")
	}
	if _, err := tools.Call(ctx, "shoal_sessions_read", json.RawMessage(`{"session_id":"`+sourceSess.ID+`","before_position":-1}`)); err == nil {
		t.Fatal("expected error for before_position < 0")
	}
	if _, err := tools.Call(ctx, "shoal_sessions_read", json.RawMessage(`{"session_id":"nonexistent"}`)); err == nil {
		t.Fatal("expected error for unknown session_id")
	}

	// Reading the current session reports current: true.
	selfRaw, err := tools.Call(ctx, "shoal_sessions_read", json.RawMessage(`{"session_id":"`+activeSess.ID+`"}`))
	if err != nil || !strings.Contains(selfRaw, `"current":true`) {
		t.Fatalf("expected current:true when reading active session, got %s (%v)", selfRaw, err)
	}

	// 5. 128 KiB JSON-encoded soft response cap trims multi-item pages cleanly even with HTML escaping (< > &),
	// and oversized tool commands are clipped cleanly.
	heavySess, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws2.ID,
		Provider:    protocol.ProviderPi,
		Title:       "Heavy HTML session",
	})
	if err != nil {
		t.Fatalf("CreateSession heavy: %v", err)
	}
	htmlBlock := strings.Repeat("<div>&</div>", 800) // expands ~4x under JSON HTML escaping
	for i := range 6 {
		appendMsg(heavySess.ID, "h-"+string(rune('0'+i)), protocol.ItemAssistantMessage, htmlBlock)
	}
	hugeCmd := strings.Repeat("echo hi && ", 600)
	payload, _ := json.Marshal(protocol.ToolPayload{ToolCallID: "big-cmd", Name: "Bash", Status: "completed", Command: hugeCmd, Output: "ok"})
	if _, err := store.UpsertItemAndEventTx(protocol.Item{
		ID: "big-cmd", SessionID: heavySess.ID, Kind: protocol.ItemToolCall, Status: "completed", Payload: payload,
	}, protocol.EventToolFinished, nil); err != nil {
		t.Fatalf("append big-cmd: %v", err)
	}

	heavyRaw, err := tools.Call(ctx, "shoal_sessions_read", json.RawMessage(`{"session_id":"`+heavySess.ID+`","limit":10,"max_chars_per_item":20000}`))
	if err != nil {
		t.Fatalf("heavy read: %v", err)
	}
	if len(heavyRaw) > sessionReadSoftResponseCap+4096 {
		t.Fatalf("heavy JSON response exceeded soft cap: %d bytes", len(heavyRaw))
	}
	var heavyPage struct {
		HasMore      bool `json:"has_more"`
		NextPosition *int `json:"next_position"`
		Returned     int  `json:"returned"`
	}
	if err := json.Unmarshal([]byte(heavyRaw), &heavyPage); err != nil || !heavyPage.HasMore || heavyPage.NextPosition == nil || heavyPage.Returned >= 6 {
		t.Fatalf("expected budget-capped forward page with has_more=true: %+v", heavyPage)
	}
	cmdRaw, err := tools.Call(ctx, "shoal_sessions_read", json.RawMessage(`{"session_id":"`+heavySess.ID+`","item_id":"big-cmd"}`))
	if err != nil {
		t.Fatalf("read big-cmd: %v", err)
	}
	var cmdResp struct {
		Items []struct {
			Command string `json:"command"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(cmdRaw), &cmdResp); err != nil || len(cmdResp.Items) != 1 || len([]rune(cmdResp.Items[0].Command)) > sessionReadMaxCommandRunes+1 {
		t.Fatalf("expected clipped command <= %d runes, got len=%d err=%v", sessionReadMaxCommandRunes, len([]rune(cmdResp.Items[0].Command)), err)
	}

	// 6. ACP provider without dynamic tools gets explicit non-readable note; focusedSnippet handles Unicode case-folding.
	acpNote := eng.referencedSessionsPrompt(activeSess.ID, protocol.ProviderClaude, "[Ref](shoal-chat:"+sourceSess.ID+")")
	if !strings.Contains(acpNote, "does not expose shoal_sessions_read") {
		t.Fatalf("expected non-readable provider note for ACP, got: %s", acpNote)
	}
	snip := focusedSnippet(strings.Repeat("İ", 150)+" TARGET_KEY "+strings.Repeat("x", 150), "target_key", 80)
	if !strings.Contains(snip, "TARGET_KEY") {
		t.Fatalf("focusedSnippet missed keyword after Unicode case-folding: %q", snip)
	}

	// 7. Pure-attachment RPC succeeds without explicit text; the prompt names the staged file by path.
	if _, err := eng.StartTurn(ctx, "rpc-client", protocol.TurnStartParams{
		SessionID: heavySess.ID,
		Input: protocol.TurnInput{
			Attachments: []protocol.Attachment{{Name: "spec.txt", MIME: protocol.FileMIME, Data: []byte("spec content")}},
		},
	}); err != nil {
		t.Fatalf("pure-attachment StartTurn: %v", err)
	}
	select {
	case in := <-promptCh:
		if !strings.Contains(in.Text, "Attached files (local files — open them to view):\n- ") || !strings.Contains(in.Text, filepath.FromSlash("/1-spec.txt")) || strings.Contains(in.Text, "spec content") {
			t.Fatalf("unexpected pure-attachment prompt: %s", in.Text)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for pure-attachment prompt")
	}
}

func TestCaptureSessionCloseDuringPrompt(t *testing.T) {
	s := &captureSession{events: make(chan harness.Event, 8)}
	s.onPrompt = func(harness.PromptInput) {
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Prompt(context.Background(), harness.PromptInput{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("prompt after close: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

type captureAdapter struct {
	promptFor func(harness.StartOptions) func(harness.PromptInput)
	provider  protocol.Provider
	onStart   func(harness.StartOptions)
	onPrompt  func(harness.PromptInput)
}

func (a *captureAdapter) Provider() protocol.Provider { return a.provider }
func (a *captureAdapter) Capabilities() protocol.Capabilities {
	return protocol.Capabilities{PermissionModes: []protocol.PermissionMode{protocol.PermAsk, protocol.PermWorkspaceWrite}, Provider: a.provider, Available: true, Resume: false, Cancel: true, Streaming: true}
}
func (a *captureAdapter) Start(_ context.Context, opts harness.StartOptions) (harness.Session, error) {
	if a.onStart != nil {
		a.onStart(opts)
	}
	prompt := a.onPrompt
	if a.promptFor != nil {
		prompt = a.promptFor(opts)
	}
	return &captureSession{onPrompt: prompt, events: make(chan harness.Event, 8)}, nil
}
func (a *captureAdapter) Resume(ctx context.Context, opts harness.ResumeOptions) (harness.Session, error) {
	return a.Start(ctx, opts.StartOptions)
}

type captureSession struct {
	onPrompt func(harness.PromptInput)
	events   chan harness.Event
	mu       sync.Mutex
	closed   bool
}

func (s *captureSession) ProviderSessionID() string { return "cap-1" }
func (s *captureSession) Prompt(_ context.Context, in harness.PromptInput) error {
	if s.onPrompt != nil {
		s.onPrompt(in)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return context.Canceled
	}
	s.events <- harness.Event{Kind: harness.EventMessageCompleted, ItemID: "reply-1", Text: "ok"}
	s.events <- harness.Event{Kind: harness.EventTurnCompleted}
	return nil
}
func (s *captureSession) Cancel(context.Context) error                        { return nil }
func (s *captureSession) RespondApproval(context.Context, string, bool) error { return nil }
func (s *captureSession) Events() <-chan harness.Event                        { return s.events }
func (s *captureSession) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.closed = true
		close(s.events)
	}
	return nil
}

func TestAgentTitleOnFirstTurn(t *testing.T) {
	for _, manual := range []bool{false, true} {
		var tools *harness.SessionTools
		inputs := make(chan harness.PromptInput, 1)
		done := make(chan error, 1)
		var eng *Engine
		var id string
		fake := &captureAdapter{provider: protocol.ProviderPi, onStart: func(o harness.StartOptions) { tools = o.SessionTools }, onPrompt: func(in harness.PromptInput) {
			inputs <- in
			if manual {
				title := "新会话测试计划"
				if _, err := eng.UpdateSession(protocol.SessionUpdateParams{SessionID: id, Title: &title}); err != nil {
					done <- err
					return
				}
			}
			for _, raw := range []string{`{"title":"图片预览优化"}`, `{"title":"重复建议"}`} {
				if _, err := tools.Call(context.Background(), "shoal_suggest_title", json.RawMessage(raw)); err != nil {
					done <- err
					return
				}
			}
			done <- nil
		}}
		var err error
		eng, err = Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{fake}})
		if err != nil {
			t.Fatal(err)
		}
		defer eng.Close()
		w, err := eng.AddWorkspace(protocol.WorkspaceAddParams{RootPath: t.TempDir(), Name: "test"})
		if err != nil {
			t.Fatal(err)
		}
		s, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: w.ID, Provider: protocol.ProviderPi})
		if err != nil {
			t.Fatal(err)
		}
		id = s.ID
		model := "test"
		if _, err := eng.UpdateSession(protocol.SessionUpdateParams{SessionID: id, Model: &model}); err != nil {
			t.Fatal(err)
		}
		const msg = "#\n请帮我改善粘贴图片后的预览效果"
		if _, err = eng.StartTurn(context.Background(), "tester", protocol.TurnStartParams{SessionID: id, RequestID: "title", Input: protocol.TurnInput{Text: msg}}); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("no title suggestion")
		}
		in := <-inputs
		if in.Text != msg || !strings.Contains(in.AgentText(), "shoal_suggest_title") {
			t.Fatal("incorrect prompt boundary")
		}
		got, err := eng.Store().GetSession(id)
		want := "图片预览优化"
		if manual {
			want = "新会话测试计划"
		}
		if err != nil || got.Title != want {
			t.Fatalf("title=%q want %q err=%v", got.Title, want, err)
		}
	}
}

func TestSideChatParentContextAndOnDemandRead(t *testing.T) {
	ctx := context.Background()
	var tools *harness.SessionTools
	promptCh := make(chan harness.PromptInput, 2)
	fakePi := &captureAdapter{
		provider: protocol.ProviderPi,
		onStart:  func(opts harness.StartOptions) { tools = opts.SessionTools },
		onPrompt: func(in harness.PromptInput) { promptCh <- in },
	}
	fakeClaude := &captureAdapter{provider: protocol.ProviderClaude}

	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{fakePi, fakeClaude}})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "Shoal", RootPath: t.TempDir()})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	parent, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderPi,
		Title:       "架构重构讨论",
	})
	if err != nil {
		t.Fatalf("CreateSession parent: %v", err)
	}
	payload, _ := json.Marshal(protocol.MessagePayload{Text: "父会话结论：side_parent_session_id 存储在 SQLite sessions 表中。"})
	if _, err := eng.Store().UpsertItemAndEventTx(protocol.Item{
		ID: "p-msg-1", SessionID: parent.ID, Kind: protocol.ItemAssistantMessage, Status: "completed", Payload: payload,
	}, protocol.EventMessageCompleted, nil); err != nil {
		t.Fatalf("seed parent message: %v", err)
	}

	side, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID:         ws.ID,
		Provider:            protocol.ProviderPi,
		SideParentSessionID: parent.ID,
		Title:               "侧边追问",
	})
	if err != nil {
		t.Fatalf("CreateSession side: %v", err)
	}

	const userMsg = "父会话的 ID 是什么？里面说了什么结论？"
	if _, err := eng.StartTurn(ctx, "ui-client", protocol.TurnStartParams{
		SessionID: side.ID,
		Input:     protocol.TurnInput{Text: userMsg},
	}); err != nil {
		t.Fatalf("StartTurn side: %v", err)
	}
	var received harness.PromptInput
	select {
	case received = <-promptCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for side chat prompt")
	}
	for _, want := range []string{
		"Continue this side conversation",
		"父会话结论：side_parent_session_id",
		"Side chat context",
		parent.ID,
		`"架构重构讨论"`,
		`"Shoal"`,
		"shoal_sessions_read",
		`"tail":true`,
	} {
		if !strings.Contains(received.Text, want) {
			t.Fatalf("side chat prompt missing %q:\n%s", want, received.Text)
		}
	}

	// Persisted user message stays clean without injected side-chat prompt metadata.
	detail, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: side.ID})
	if err != nil {
		t.Fatalf("GetSessionSnapshot side: %v", err)
	}
	for _, it := range detail.Items {
		if it.Kind == protocol.ItemUserMessage && strings.Contains(string(it.Payload), "Side chat context") {
			t.Fatalf("persisted user message should not contain injected side chat note: %s", string(it.Payload))
		}
	}

	// Session tools metadata exposes side_parent_session_id and reads parent history cleanly.
	if tools == nil {
		t.Fatal("expected SessionTools to be wired for side chat")
	}
	listRaw, err := tools.Call(ctx, "shoal_sessions_list", json.RawMessage(`{"limit":10}`))
	if err != nil {
		t.Fatalf("shoal_sessions_list: %v", err)
	}
	if !strings.Contains(listRaw, `"side_parent_session_id":"`+parent.ID+`"`) {
		t.Fatalf("shoal_sessions_list missing side_parent_session_id: %s", listRaw)
	}
	readRaw, err := tools.Call(ctx, "shoal_sessions_read", json.RawMessage(`{"session_id":"`+parent.ID+`","tail":true}`))
	if err != nil {
		t.Fatalf("shoal_sessions_read parent: %v", err)
	}
	if !strings.Contains(readRaw, "父会话结论：side_parent_session_id") {
		t.Fatalf("shoal_sessions_read parent missing parent body: %s", readRaw)
	}

	// Non-tool runtime (Claude/ACP) still receives parent ID + honest non-readable guidance.
	claudeNote := eng.sideParentSessionPrompt(side, protocol.ProviderClaude)
	if !strings.Contains(claudeNote, parent.ID) || !strings.Contains(claudeNote, "does not expose shoal_sessions_read") {
		t.Fatalf("unexpected Claude sideParentSessionPrompt: %s", claudeNote)
	}
}

func TestSubagentSuggestTitleUpdatesSession(t *testing.T) {
	ctx := context.Background()
	childPromptCh := make(chan harness.PromptInput, 1)
	childCreatedCh := make(chan protocol.Session, 1)
	childErrCh := make(chan error, 1)
	titleApplied := make(chan error, 1)

	fake := &captureAdapter{
		provider: protocol.ProviderPi,
		// Child prompts can quote the original delegation request.
		promptFor: func(o harness.StartOptions) func(harness.PromptInput) {
			if o.Delegation != nil {
				return func(harness.PromptInput) {
					child, err := o.Delegation.Start(ctx, protocol.DelegateParams{Task: "在当前目录列出文件并总结"})
					if err != nil {
						childErrCh <- err
						return
					}
					childCreatedCh <- child
				}
			}
			return func(in harness.PromptInput) {
				childPromptCh <- in
				if o.SessionTools == nil || !strings.Contains(in.Text, "列出文件") {
					titleApplied <- errors.New("missing child session tools or delegated task")
					return
				}
				_, err := o.SessionTools.Call(ctx, "shoal_suggest_title", json.RawMessage(`{"title":"当前目录文件概览"}`))
				titleApplied <- err
			}
		},
	}

	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{fake}})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "Shoal", RootPath: t.TempDir()})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	parent, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi, Title: "启动子代理"})
	if err != nil {
		t.Fatalf("CreateSession parent: %v", err)
	}
	sub, err := eng.Subscribe(parent.ID, 0)
	if err != nil {
		t.Fatalf("Subscribe parent: %v", err)
	}
	defer sub.Close()

	if _, err := eng.StartTurn(ctx, "ui", protocol.TurnStartParams{SessionID: parent.ID, Input: protocol.TurnInput{Text: "请启动一个子代理"}}); err != nil {
		t.Fatalf("StartTurn parent: %v", err)
	}
	var child protocol.Session
	select {
	case err := <-childErrCh:
		t.Fatalf("delegate start: %v", err)
	case child = <-childCreatedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for child session creation")
	}
	var childPrompt harness.PromptInput
	select {
	case childPrompt = <-childPromptCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for child prompt")
	}
	if !childPrompt.RequestTitle {
		t.Fatal("expected delegated subagent prompt to request a concise title via shoal_suggest_title")
	}
	agentText := childPrompt.AgentText()
	taskIdx := strings.Index(agentText, "列出文件")
	firstTitleIdx := strings.Index(agentText, "shoal_suggest_title")
	lastTitleIdx := strings.LastIndex(agentText, "shoal_suggest_title")
	if firstTitleIdx < 0 || taskIdx < 0 || firstTitleIdx >= taskIdx || lastTitleIdx <= taskIdx {
		t.Fatalf("expected shoal_suggest_title both before and after task in AgentText(), got:\n%s", agentText)
	}
	select {
	case err := <-titleApplied:
		if err != nil {
			t.Fatalf("shoal_suggest_title on subagent: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for subagent title update")
	}
	updated, err := eng.Store().GetSession(child.ID)
	if err != nil {
		t.Fatalf("GetSession child: %v", err)
	}
	if updated.Title != "当前目录文件概览" {
		t.Fatalf("subagent title=%q want %q", updated.Title, "当前目录文件概览")
	}
	// Parent session must receive the updated delegation notice title immediately while child is still running.
	deadline := time.After(3 * time.Second)
	parentSynced := false
	for !parentSynced {
		select {
		case ev := <-sub.Events:
			if ev.Kind != protocol.EventSessionUpdated || ev.ItemID == "" {
				continue
			}
			var it protocol.Item
			var notice protocol.NoticePayload
			if json.Unmarshal(ev.Payload, &it) == nil && json.Unmarshal(it.Payload, &notice) == nil &&
				notice.ChildSessionID == child.ID && notice.Title == "当前目录文件概览" {
				parentSynced = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for parent delegation notice to reflect suggested subagent title while running")
		}
	}
}

func TestSideChatSuggestTitleUpdatesSession(t *testing.T) {
	wsDir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	titleApplied := make(chan error, 1)
	sidePromptCh := make(chan harness.PromptInput, 1)
	fake := &captureAdapter{
		provider: protocol.ProviderPi,
		promptFor: func(o harness.StartOptions) func(harness.PromptInput) {
			return func(in harness.PromptInput) {
				if !strings.Contains(in.Text, "解释这个报错") {
					return
				}
				sidePromptCh <- in
				if o.SessionTools == nil {
					titleApplied <- errors.New("missing side chat session tools")
					return
				}
				_, err := o.SessionTools.Call(ctx, "shoal_suggest_title", json.RawMessage(`{"title":"架构报错分析"}`))
				titleApplied <- err
			}
		},
	}
	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{fake}})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "proj", RootPath: wsDir})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	parent, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID:    ws.ID,
		Provider:       protocol.ProviderPi,
		PermissionMode: protocol.PermAsk,
	})
	if err != nil {
		t.Fatalf("CreateSession parent: %v", err)
	}
	side, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID:         ws.ID,
		SideParentSessionID: parent.ID,
		Provider:            protocol.ProviderPi,
		PermissionMode:      protocol.PermAsk,
	})
	if err != nil {
		t.Fatalf("CreateSession side: %v", err)
	}
	if _, err := eng.StartTurn(ctx, "ui", protocol.TurnStartParams{
		SessionID: side.ID,
		Input:     protocol.TurnInput{Text: "帮我解释这个报错的原因和修复方案"},
	}); err != nil {
		t.Fatalf("StartTurn side: %v", err)
	}
	select {
	case in := <-sidePromptCh:
		if !in.RequestTitle || !strings.Contains(in.AgentText(), "shoal_suggest_title") {
			t.Fatalf("expected side chat turn 1 to request title via shoal_suggest_title: %q", in.AgentText())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for side chat prompt")
	}
	select {
	case err := <-titleApplied:
		if err != nil {
			t.Fatalf("shoal_suggest_title on side chat: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for side chat title update")
	}
	updated, err := eng.Store().GetSession(side.ID)
	if err != nil {
		t.Fatalf("GetSession side: %v", err)
	}
	if updated.Title != "架构报错分析" {
		t.Fatalf("side chat title=%q want %q", updated.Title, "架构报错分析")
	}
}

func TestShoalPlanUpdateToolAndSnapshot(t *testing.T) {
	ctx := context.Background()
	var tools *harness.SessionTools
	toolReady := make(chan struct{}, 1)
	fake := &captureAdapter{
		provider: protocol.ProviderPi,
		onStart: func(opts harness.StartOptions) {
			tools = opts.SessionTools
			select {
			case toolReady <- struct{}{}:
			default:
			}
		},
	}

	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{fake}})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "Shoal", RootPath: t.TempDir()})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderPi,
		Title:       "Plan test",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	sub, err := eng.Subscribe(sess.ID, 0)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Close()

	if _, err := eng.StartTurn(ctx, "ui", protocol.TurnStartParams{
		SessionID: sess.ID,
		Input:     protocol.TurnInput{Text: "Track tasks"},
	}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	select {
	case <-toolReady:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for session tools")
	}

	raw, err := tools.Call(ctx, "shoal_plan_update", json.RawMessage(`{
		"explanation":"Building todo tray",
		"steps":[
			{"step":"Normalize protocol","status":"completed"},
			{"step":"Render composer tray","status":"in_progress"},
			{"step":"Add tests","status":"pending"}
		]
	}`))
	if err != nil {
		t.Fatalf("shoal_plan_update: %v", err)
	}
	if !strings.Contains(raw, `"total":3`) || !strings.Contains(raw, `"completed":1`) {
		t.Fatalf("unexpected shoal_plan_update response: %s", raw)
	}

	// Verify live plan.updated event was broadcast.
	deadline := time.After(3 * time.Second)
	var sawPlanEvent bool
	for !sawPlanEvent {
		select {
		case ev, ok := <-sub.Events:
			if !ok {
				t.Fatalf("subscription closed before plan.updated event (evicted=%v)", sub.Evicted())
			}
			if ev.Kind == protocol.EventPlanUpdated {
				var p protocol.Plan
				if err := json.Unmarshal(ev.Payload, &p); err != nil {
					t.Fatalf("unmarshal plan event: %v", err)
				}
				if len(p.Steps) == 3 && p.Steps[1].Status == protocol.PlanStepInProgress {
					sawPlanEvent = true
				}
			}
		case <-deadline:
			t.Fatal("timed out waiting for plan.updated event")
		}
	}

	// Verify session snapshot carries the persisted plan.
	snap, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID})
	if err != nil {
		t.Fatalf("GetSessionSnapshot: %v", err)
	}
	if snap.Plan == nil || len(snap.Plan.Steps) != 3 || snap.Plan.Steps[0].Step != "Normalize protocol" {
		t.Fatalf("unexpected snapshot plan: %+v", snap.Plan)
	}
}
