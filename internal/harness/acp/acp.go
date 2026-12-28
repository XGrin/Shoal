package acp

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/platform"
	"github.com/XGrin/Shoal/internal/protocol"
)

// Config configures an ACP v1 adapter (used for Claude Agent ACP and generic ACP agents).
type Config struct {
	Provider protocol.Provider
	Binary   string
	EnvVar   string
	Args     []string
}

// Adapter implements harness.Adapter over ACP v1 JSON-RPC stdio (modeled on Zeron's ACP harness).
type Adapter struct {
	mu  sync.RWMutex
	cfg Config
}

func NewClaudeAdapter(binary string) *Adapter {
	return &Adapter{
		cfg: Config{
			Provider: protocol.ProviderClaude,
			Binary:   binary,
			EnvVar:   "SHOAL_ACP_BIN",
		},
	}
}

func (a *Adapter) Provider() protocol.Provider {
	return a.cfg.Provider
}

func (a *Adapter) BinaryOverride() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.cfg.Binary
}

func (a *Adapter) SetBinaryOverride(path string) {
	a.mu.Lock()
	a.cfg.Binary = strings.TrimSpace(path)
	a.mu.Unlock()
}

func (a *Adapter) resolveBin() string {
	a.mu.RLock()
	override := a.cfg.Binary
	envVar := a.cfg.EnvVar
	prov := a.cfg.Provider
	a.mu.RUnlock()
	defName := "claude-agent-acp"
	if prov != protocol.ProviderClaude {
		defName = ""
	}
	return harness.ResolveExecutable(override, envVar, defName, harness.CommonBinPaths("claude-agent-acp"))
}

func (a *Adapter) staticCapabilities(bin string) protocol.Capabilities {
	override := a.BinaryOverride()
	binPath := bin
	if binPath == "" {
		binPath = override
	}
	caps := protocol.Capabilities{
		Provider:        a.cfg.Provider,
		Available:       bin != "",
		BinaryPath:      binPath,
		Resume:          true,
		Cancel:          true,
		UserQuestions:   true,
		Approvals:       true,
		PermissionModes: []protocol.PermissionMode{protocol.PermAsk},
		Streaming:       true,
		ModelCatalog:    protocol.ClaudeModels(),
	}
	if bin == "" {
		caps.Detail = "ACP binary not found (configure claude-agent-acp or SHOAL_ACP_BIN)"
	}
	return caps
}

// StaticCapabilities reports ACP's static capability flags without spawning a version probe.
func (a *Adapter) StaticCapabilities() protocol.Capabilities {
	return a.staticCapabilities(a.resolveBin())
}

func (a *Adapter) Capabilities() protocol.Capabilities {
	bin := a.resolveBin()
	caps := a.staticCapabilities(bin)
	caps.Version = harness.ProbeBinaryVersion(bin)
	return caps
}

func (a *Adapter) Start(ctx context.Context, opts harness.StartOptions) (harness.Session, error) {
	return a.spawn(ctx, opts, "")
}

func (a *Adapter) Resume(ctx context.Context, opts harness.ResumeOptions) (harness.Session, error) {
	if strings.TrimSpace(opts.ProviderSessionID) == "" {
		return nil, fmt.Errorf("acp resume requires provider session id")
	}
	return a.spawn(ctx, opts.StartOptions, opts.ProviderSessionID)
}

func (a *Adapter) spawn(ctx context.Context, opts harness.StartOptions, resumeSessionID string) (*session, error) {
	if opts.PermissionMode != "" && opts.PermissionMode != protocol.PermAsk {
		return nil, fmt.Errorf("acp unsupported permission mode: %q", opts.PermissionMode)
	}
	bin := a.resolveBin()
	if bin == "" {
		return nil, fmt.Errorf("%w: %s", harness.ErrNotInstalled, a.cfg.Provider)
	}

	cmd := exec.Command(bin, a.cfg.Args...)
	if opts.CWD != "" {
		cmd.Dir = opts.CWD
	}
	cmd.Env = platform.SanitizedEnv(nil, opts.ExtraEnv)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("acp stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("acp stdout pipe: %w", err)
	}
	stderrTail := harness.NewStderrTail(harness.DefaultStderrCap)
	cmd.Stderr = stderrTail

	mp, err := platform.StartManagedProcess(cmd)
	if err != nil {
		return nil, fmt.Errorf("start acp agent: %w", err)
	}

	rpc, incoming := harness.NewStdioRPC(stdin, stdout)
	s := &session{
		provider:         a.Provider(),
		proc:             mp,
		rpc:              rpc,
		stderr:           stderrTail,
		events:           make(chan harness.Event, 256),
		pendingApprovals: make(map[string]pendingPerm),
	}

	initCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	initRaw, err := rpc.Request(initCtx, "initialize", map[string]any{
		"protocolVersion": 1,
		"clientInfo": map[string]any{
			"name":    "shoal",
			"version": "0.1.0",
		},
		"clientCapabilities": map[string]any{"elicitation": map[string]any{"form": map[string]any{}}},
	})
	if err != nil {
		_ = s.Close()
		return nil, s.wrapErr("acp initialize", err)
	}

	var initResp struct {
		AgentCapabilities struct {
			LoadSession        bool `json:"loadSession"`
			PromptCapabilities struct {
				Image bool `json:"image"`
			} `json:"promptCapabilities"`
		} `json:"agentCapabilities"`
	}
	_ = json.Unmarshal(initRaw, &initResp)
	s.canLoadSession = initResp.AgentCapabilities.LoadSession
	s.canPromptImage = initResp.AgentCapabilities.PromptCapabilities.Image

	cwd := opts.CWD
	if cwd == "" {
		cwd = "."
	}

	if resumeSessionID != "" {
		if !s.canLoadSession {
			_ = s.Close()
			return nil, harness.ErrResumeUnsupported
		}
		if _, err := rpc.Request(initCtx, "session/load", map[string]any{
			"sessionId":  resumeSessionID,
			"cwd":        cwd,
			"mcpServers": []any{},
		}); err != nil {
			_ = s.Close()
			return nil, s.wrapErr("acp session/load", err)
		}
		s.sessionID = resumeSessionID
	} else {
		newRaw, err := rpc.Request(initCtx, "session/new", map[string]any{
			"cwd":        cwd,
			"mcpServers": []any{},
		})
		if err != nil {
			_ = s.Close()
			return nil, s.wrapErr("acp session/new", err)
		}
		var newResp struct {
			SessionID string `json:"sessionId"`
		}
		_ = json.Unmarshal(newRaw, &newResp)
		if newResp.SessionID == "" {
			_ = s.Close()
			return nil, fmt.Errorf("acp session/new returned empty sessionId")
		}
		s.sessionID = newResp.SessionID
	}

	// Notifications queued before the load response describe replayed history.
	go s.consumeLoop(incoming, len(incoming))
	s.emit(harness.Event{Kind: harness.EventSessionReady, ProviderSessionID: s.sessionID})
	return s, nil
}

type permOption struct {
	OptionID string `json:"optionId"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
}

type pendingPerm struct {
	rpcID                             json.RawMessage
	onceID, sessionOptionID, rejectID string
}

func (p pendingPerm) approvalOptions() protocol.ApprovalOptions {
	return protocol.ApprovalOptions{CanNote: true, NoOnce: p.onceID == "", Session: p.sessionOptionID != ""}
}

type session struct {
	provider       protocol.Provider
	commands       []protocol.Completion
	proc           *platform.ManagedProcess
	rpc            *harness.StdioRPC
	stderr         *harness.StderrTail
	sessionID      string
	canLoadSession bool
	canPromptImage bool
	events         chan harness.Event
	nextCorrID     atomic.Int64
	nextMsgSeq     atomic.Int64

	mu               sync.Mutex
	activePromptID   int64
	curMsgID         string
	curMsgBuf        strings.Builder
	turnActive       bool
	pendingApprovals map[string]pendingPerm
	closed           bool
}

func (s *session) ProviderSessionID() string    { return s.sessionID }
func (s *session) Events() <-chan harness.Event { return s.events }

func (s *session) Prompt(_ context.Context, input harness.PromptInput) error {
	// Agents without image prompt blocks still reach every image: the Engine stages
	// attachments as files and lists their paths in the text.
	if len(input.Images) > 0 && !s.canPromptImage {
		input.Images = nil
	}
	reqID := s.rpc.ReserveID()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return fmt.Errorf("acp session closed")
	}
	s.turnActive = true
	s.activePromptID = reqID
	s.curMsgID = fmt.Sprintf("acp-msg-%d", s.nextMsgSeq.Add(1))
	s.curMsgBuf.Reset()
	s.mu.Unlock()

	// Send session/prompt as a barrier request with pre-assigned ID so its response is handled
	// strictly after all preceding session/update chunks on stdout and never collides with stale IDs.
	blocks := []map[string]any{{"type": "text", "text": input.Text}}
	for _, f := range input.Images {
		blocks = append(blocks, map[string]any{"type": "image", "data": f.Data, "mimeType": f.MIME})
	}
	if err := s.rpc.SendBarrierRequestWithID(reqID, "session/prompt", map[string]any{
		"sessionId": s.sessionID,
		"prompt":    blocks,
	}); err != nil {
		s.mu.Lock()
		s.turnActive = false
		s.activePromptID = 0
		s.mu.Unlock()
		return s.wrapErr("acp session/prompt", err)
	}
	return nil
}

func (s *session) Cancel(_ context.Context) error {
	return s.rpc.Notify("session/cancel", map[string]any{
		"sessionId": s.sessionID,
	})
}

// Binary clients can select only single-use options.
func (s *session) RespondApproval(ctx context.Context, correlationID string, approve bool) error {
	return s.RespondScoped(ctx, correlationID, approve, protocol.ApprovalAnswer{})
}
func (s *session) RespondScoped(ctx context.Context, correlationID string, approve bool, answer protocol.ApprovalAnswer) error {
	s.mu.Lock()
	pp, ok := s.pendingApprovals[correlationID]
	if !ok || !pp.approvalOptions().Allows(approve, answer) {
		s.mu.Unlock()
		return harness.ErrApprovalUnknown
	}
	delete(s.pendingApprovals, correlationID)
	s.mu.Unlock()
	id := pp.rejectID
	if approve {
		id = pp.onceID
		if answer.Scope == protocol.ScopeSession {
			id = pp.sessionOptionID
		}
	}
	if id != "" {
		return s.rpc.Respond(pp.rpcID, map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": id}})
	}
	return s.rpc.Respond(pp.rpcID, map[string]any{"outcome": map[string]any{"outcome": "cancelled"}})
}

func (s *session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()

	_ = s.rpc.CloseStdin()
	return s.proc.Shutdown(1500 * time.Millisecond)
}

func (s *session) consumeLoop(incoming <-chan harness.IncomingMsg, replay int) {
	defer close(s.events)
	for msg := range incoming {
		replay--
		switch msg.Kind {
		case harness.IncomingNotification:
			if msg.Method == "session/update" {
				s.handleSessionUpdate(msg.Params, replay >= 0)
			}
		case harness.IncomingRequest:
			s.handleServerRequest(msg.ID, msg.Method, msg.Params)
		case harness.IncomingResponse:
			s.handlePromptResponse(msg)
		case harness.IncomingEOF:
			s.mu.Lock()
			wasActive := s.turnActive
			s.turnActive = false
			closed := s.closed
			s.mu.Unlock()
			if wasActive && !closed {
				detail := "acp agent exited unexpectedly"
				if tail := s.stderr.Drain(s.proc.Done(), harness.DefaultStderrDrainTimeout); tail != "" {
					detail += ": " + tail
				}
				s.emit(harness.Event{Kind: harness.EventTurnFailed, Error: detail})
			}
			return
		}
	}
}

func (s *session) handlePromptResponse(msg harness.IncomingMsg) {
	s.mu.Lock()
	if !s.turnActive || (s.activePromptID != 0 && msg.RequestID != s.activePromptID) {
		s.mu.Unlock()
		return
	}
	s.turnActive = false
	s.activePromptID = 0
	msgID := s.curMsgID
	fullText := s.curMsgBuf.String()
	s.mu.Unlock()

	if msg.Err != nil {
		s.emit(harness.Event{Kind: harness.EventTurnFailed, Error: s.wrapErr("acp session/prompt", msg.Err).Error()})
		return
	}
	if fullText != "" {
		s.emit(harness.Event{Kind: harness.EventMessageCompleted, ItemID: msgID, Text: fullText})
	}
	var resp struct {
		StopReason string `json:"stopReason"`
	}
	_ = json.Unmarshal(msg.Result, &resp)
	if resp.StopReason == "cancelled" {
		s.emit(harness.Event{Kind: harness.EventTurnCancelled})
	} else {
		s.emit(harness.Event{Kind: harness.EventTurnCompleted})
	}
}

func (s *session) handleSessionUpdate(raw json.RawMessage, replay bool) {
	var env struct {
		SessionID string         `json:"sessionId"`
		Update    map[string]any `json:"update"`
	}
	if err := json.Unmarshal(raw, &env); err != nil || env.Update == nil {
		return
	}
	if env.SessionID != "" && env.SessionID != s.sessionID {
		return
	}
	kind, _ := env.Update["sessionUpdate"].(string)
	switch kind {
	case "session_info_update":
		s.mu.Lock()
		active := s.turnActive
		s.mu.Unlock()
		if title, _ := env.Update["title"].(string); !replay && active && strings.TrimSpace(title) != "" {
			s.emit(harness.Event{Kind: harness.EventSessionTitle, Text: title})
		}
	case "usage_update":
		s.mu.Lock()
		active := s.turnActive
		s.mu.Unlock()
		if replay || !active {
			return
		}
		var report struct {
			Update struct {
				Used *int64 `json:"used"`
				Size int64  `json:"size"`
			} `json:"update"`
		}
		if json.Unmarshal(raw, &report) != nil {
			return
		}
		u := protocol.ContextUsage{Tokens: report.Update.Used, Window: report.Update.Size}
		if u.Valid() {
			s.emit(harness.Event{Kind: harness.EventContextUsage, Usage: u})
		}
	case "available_commands_update":
		var commands []protocol.Completion
		list, _ := env.Update["availableCommands"].([]any)
		for _, v := range list {
			c, _ := v.(map[string]any)
			name, _ := c["name"].(string)
			detail, _ := c["description"].(string)
			if name != "" {
				commands = append(commands, protocol.Completion{Value: name, Detail: detail})
			}
		}
		s.mu.Lock()
		s.commands = commands
		s.mu.Unlock()
	case "plan":
		if replay {
			return
		}
		if plan, ok := extractACPPlan(env.Update); ok {
			s.emit(harness.Event{Kind: harness.EventPlanUpdated, Plan: &plan})
		}

	case "agent_message_chunk":
		text := extractContentText(env.Update["content"])
		if text == "" {
			return
		}
		s.mu.Lock()
		if s.curMsgID == "" {
			s.curMsgID = fmt.Sprintf("acp-msg-%d", s.nextMsgSeq.Add(1))
		}
		s.curMsgBuf.WriteString(text)
		msgID := s.curMsgID
		s.mu.Unlock()
		s.emit(harness.Event{Kind: harness.EventMessageDelta, ItemID: msgID, Text: text})

	case "tool_call", "tool_call_update":
		callID, _ := env.Update["toolCallId"].(string)
		title, _ := env.Update["title"].(string)
		toolKind, _ := env.Update["kind"].(string)
		rawStatus, _ := env.Update["status"].(string)
		out, trunc := extractToolOutput(env.Update["content"])
		cmdStr, filePath := extractRawInput(env.Update["rawInput"])

		evKind := harness.EventToolUpdated
		status := "running"
		if kind == "tool_call" {
			evKind = harness.EventToolStarted
		}
		switch rawStatus {
		case "completed":
			evKind = harness.EventToolCompleted
			status = "completed"
		case "failed", "error":
			evKind = harness.EventToolCompleted
			status = "failed"
		}
		name := title
		if name == "" {
			name = toolKind
		}
		if name == "" {
			name = "Tool"
		}
		summary := cmdStr
		if summary == "" {
			summary = filePath
		}
		if summary == "" {
			summary = title
		}
		s.emit(harness.Event{
			Kind:   evKind,
			ItemID: callID,
			Tool: &harness.ToolInfo{
				ToolCallID: callID,
				Name:       name,
				Category:   toolKind,
				Title:      title,
				Summary:    summary,
				Command:    cmdStr,
				FilePath:   filePath,
				Output:     out,
				Truncated:  trunc,
				Status:     status,
			},
		})
		if !replay {
			if plan, ok := extractACPTodoWritePlan(name, toolKind, env.Update["rawInput"]); ok {
				s.emit(harness.Event{Kind: harness.EventPlanUpdated, Plan: &plan})
			}
		}
	}
}

func (s *session) handleServerRequest(id json.RawMessage, method string, raw json.RawMessage) {
	if method == "session/create_elicitation" {
		s.elicit(id, raw)
		return
	}
	if method != "session/request_permission" {
		_ = s.rpc.RespondError(id, -32601, "unsupported server request: "+method)
		return
	}

	var req struct {
		ToolCall struct {
			ToolCallID string         `json:"toolCallId"`
			Title      string         `json:"title"`
			Kind       string         `json:"kind"`
			RawInput   map[string]any `json:"rawInput"`
		} `json:"toolCall"`
		Options []permOption `json:"options"`
	}
	_ = json.Unmarshal(raw, &req)

	corrID := fmt.Sprintf("acp-apr-%d", s.nextCorrID.Add(1))
	cmdStr, filePath := extractRawInput(req.ToolCall.RawInput)
	target := cmdStr
	if target == "" {
		target = filePath
	}
	if target == "" {
		target = req.ToolCall.Title
	}
	risk := protocol.ApprovalRisk(req.ToolCall.Kind, target, "")
	var details []byte
	if len(req.ToolCall.RawInput) > 0 {
		details, _ = json.MarshalIndent(req.ToolCall.RawInput, "", "  ")
	}
	pending := pendingPerm{rpcID: id}
	for _, o := range req.Options {
		if o.OptionID == "" {
			continue
		}
		switch o.Kind {
		case "allow_once":
			pending.onceID = o.OptionID
		case "reject_once":
			pending.rejectID = o.OptionID
		case "allow_always":
			// Claude ACP uses the same ID for session changes and local settings.
			// Restrict this to the session labels in src/permissions/options/filesystem.ts.
			if s.provider != protocol.ProviderClaude || o.OptionID != "allow-with-updates" || risk == protocol.RiskDestructive {
				continue
			}
			if (req.ToolCall.Kind == "edit" && o.Name == "Yes, allow all edits during this session") ||
				(req.ToolCall.Kind == "read" && o.Name == "Yes, during this session") {
				pending.sessionOptionID = o.OptionID
			}
		}
	}
	opts := pending.approvalOptions()
	opts.Details = string(details)
	s.mu.Lock()
	s.pendingApprovals[corrID] = pending
	s.mu.Unlock()
	toolName := req.ToolCall.Title
	if req.ToolCall.Kind == "execute" || req.ToolCall.Kind == "edit" {
		toolName = req.ToolCall.Kind
	}
	if toolName == "" {
		toolName = req.ToolCall.Kind
	}
	if toolName == "" {
		toolName = "Tool"
	}

	s.emit(harness.Event{
		Kind: harness.EventApprovalRequested,
		Approval: &harness.ApprovalRequest{
			ApprovalOptions: opts, CorrelationID: corrID,
			ToolName: toolName,
			Command:  target,
			Risk:     risk,
		},
	})
}

func (s *session) emit(ev harness.Event) {
	select {
	case s.events <- ev:
	default:
		if ev.Kind == harness.EventTurnCompleted || ev.Kind == harness.EventTurnFailed || ev.Kind == harness.EventTurnCancelled || ev.Kind == harness.EventQuestionRequested || ev.Kind == harness.EventApprovalRequested || ev.Kind == harness.EventPlanUpdated {
			s.events <- ev
		}
	}
}

func (s *session) wrapErr(op string, err error) error {
	if tail := s.stderr.String(); tail != "" {
		return fmt.Errorf("%s: %w (stderr: %s)", op, err, tail)
	}
	return fmt.Errorf("%s: %w", op, err)
}

func extractContentText(v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	if t, _ := m["type"].(string); t != "text" {
		return ""
	}
	s, _ := m["text"].(string)
	return s
}

func extractToolOutput(v any) (string, bool) {
	arr, ok := v.([]any)
	if !ok {
		return "", false
	}
	var parts []string
	for _, entry := range arr {
		em, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		if t := extractContentText(em["content"]); t != "" {
			parts = append(parts, t)
		} else if t := extractContentText(em); t != "" {
			parts = append(parts, t)
		}
	}
	if len(parts) == 0 {
		return "", false
	}
	return harness.CapOutput(strings.Join(parts, "\n"), harness.DefaultOutputCap)
}

func extractRawInput(v any) (command, path string) {
	m, ok := v.(map[string]any)
	if !ok {
		return "", ""
	}
	if c, ok := m["command"].(string); ok {
		command = c
	}
	for _, key := range []string{"path", "file_path", "filePath"} {
		if p, ok := m[key].(string); ok && p != "" {
			path = p
			break
		}
	}
	return command, path
}

func extractACPPlan(update map[string]any) (protocol.Plan, bool) {
	if update == nil {
		return protocol.Plan{}, false
	}
	var rawEntries []any
	var found bool
	for _, key := range []string{"entries", "plan", "steps"} {
		if list, ok := update[key].([]any); ok {
			rawEntries = list
			found = true
			break
		}
	}
	if !found {
		return protocol.Plan{}, false
	}
	explanation, _ := update["explanation"].(string)
	return protocol.Plan{
		Explanation: strings.TrimSpace(explanation),
		Steps:       normalizeACPPlanSteps(rawEntries),
	}, true
}

func extractACPTodoWritePlan(name, toolKind string, rawInput any) (protocol.Plan, bool) {
	m, ok := rawInput.(map[string]any)
	if !ok {
		return protocol.Plan{}, false
	}
	todos, hasTodos := m["todos"].([]any)
	if !hasTodos {
		return protocol.Plan{}, false
	}
	lowerName := strings.ToLower(strings.TrimSpace(name))
	lowerKind := strings.ToLower(strings.TrimSpace(toolKind))
	isTodoTool := lowerName == "todowrite" ||
		lowerName == "todo_write" ||
		lowerName == "updatetodos" ||
		lowerName == "update_todos" ||
		strings.Contains(lowerName, "todo") ||
		lowerKind == "todo"
	if !isTodoTool {
		return protocol.Plan{}, false
	}
	return protocol.Plan{
		Steps: normalizeACPPlanSteps(todos),
	}, true
}

func normalizeACPPlanSteps(raw []any) []protocol.PlanStep {
	steps := make([]protocol.PlanStep, 0, len(raw))
	for _, el := range raw {
		m, ok := el.(map[string]any)
		if !ok {
			continue
		}
		var label string
		for _, key := range []string{"content", "step", "subject", "title", "text"} {
			if s, ok := m[key].(string); ok && strings.TrimSpace(s) != "" {
				label = strings.TrimSpace(s)
				break
			}
		}
		if label == "" {
			continue
		}
		rawStatus, _ := m["status"].(string)
		status := protocol.NormalizePlanStepStatus(rawStatus)
		if rawStatus == "" {
			if completed, ok := m["completed"].(bool); ok && completed {
				status = protocol.PlanStepCompleted
			}
		}
		steps = append(steps, protocol.PlanStep{Step: label, Status: status})
	}
	return steps
}

func (s *session) Commands(context.Context, string) ([]protocol.Completion, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.commands, nil
}
