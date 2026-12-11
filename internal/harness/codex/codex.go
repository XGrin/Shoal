package codex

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

// Config configures the Codex App Server adapter.
type Config struct {
	Binary string
	Args   []string
}

// Adapter runs Codex via `codex app-server --stdio` (referencing Zeron's Codex harness protocol).
type Adapter struct {
	mu  sync.RWMutex
	cfg Config
}

func NewAdapter(cfg Config) *Adapter {
	return &Adapter{cfg: cfg}
}

func (a *Adapter) Provider() protocol.Provider {
	return protocol.ProviderCodex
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
	a.mu.RUnlock()
	return harness.ResolveExecutable(override, "CODEX_EXECUTABLE", "codex", harness.CommonBinPaths("codex"))
}

func (a *Adapter) Capabilities() protocol.Capabilities {
	bin := a.resolveBin()
	override := a.BinaryOverride()
	binPath := bin
	if binPath == "" {
		binPath = override
	}
	caps := protocol.Capabilities{
		Provider:        protocol.ProviderCodex,
		Available:       bin != "",
		Version:         harness.ProbeBinaryVersion(bin),
		BinaryPath:      binPath,
		Resume:          true,
		Cancel:          true,
		Approvals:       true,
		Streaming:       true,
		ReasoningEffort: true,
		Models:          []string{"gpt-5.4", "gpt-5.4-mini"},
	}
	if bin == "" {
		caps.Detail = "codex binary not found in PATH or CODEX_EXECUTABLE"
	}
	return caps
}

func (a *Adapter) Start(ctx context.Context, opts harness.StartOptions) (harness.Session, error) {
	return a.spawn(ctx, opts, "")
}

func (a *Adapter) Resume(ctx context.Context, opts harness.ResumeOptions) (harness.Session, error) {
	if strings.TrimSpace(opts.ProviderSessionID) == "" {
		return nil, fmt.Errorf("codex resume requires provider session id")
	}
	return a.spawn(ctx, opts.StartOptions, opts.ProviderSessionID)
}

func (a *Adapter) spawn(ctx context.Context, opts harness.StartOptions, resumeThreadID string) (*session, error) {
	bin := a.resolveBin()
	if bin == "" {
		return nil, fmt.Errorf("%w: codex", harness.ErrNotInstalled)
	}
	args := a.cfg.Args
	if len(args) == 0 {
		args = []string{"app-server", "--stdio"}
	}

	cmd := exec.Command(bin, args...)
	if opts.CWD != "" {
		cmd.Dir = opts.CWD
	}
	cmd.Env = platform.SanitizedEnv(nil, opts.ExtraEnv)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("codex stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("codex stdout pipe: %w", err)
	}
	stderrTail := harness.NewStderrTail(harness.DefaultStderrCap)
	cmd.Stderr = stderrTail

	mp, err := platform.StartManagedProcess(cmd)
	if err != nil {
		return nil, fmt.Errorf("start codex app-server: %w", err)
	}

	rpc, incoming := harness.NewStdioRPC(stdin, stdout)
	s := &session{
		proc:             mp,
		rpc:              rpc,
		stderr:           stderrTail,
		events:           make(chan harness.Event, 256),
		pendingApprovals: make(map[string]pendingApproval),
		completedItems:   make(map[string]struct{}),
		completedTurns:   make(map[string]struct{}),
	}

	initCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	if _, err := rpc.Request(initCtx, "initialize", map[string]any{
		"clientInfo": map[string]any{
			"name":    "shoal",
			"title":   "Shoal",
			"version": "0.1.0",
		},
	}); err != nil {
		_ = s.Close()
		return nil, s.wrapErr("codex initialize", err)
	}
	if err := rpc.Notify("initialized", nil); err != nil {
		_ = s.Close()
		return nil, s.wrapErr("codex initialized notify", err)
	}

	startParams := map[string]any{
		"approvalPolicy": approvalPolicyFor(opts.PermissionMode),
		"sandbox":        sandboxFor(opts.PermissionMode),
	}
	if opts.CWD != "" {
		startParams["cwd"] = opts.CWD
	}
	if opts.Model != "" {
		startParams["model"] = opts.Model
	}

	var threadRaw json.RawMessage
	if resumeThreadID != "" {
		resumeParams := cloneMap(startParams)
		resumeParams["threadId"] = resumeThreadID
		threadRaw, err = rpc.Request(initCtx, "thread/resume", resumeParams)
		if err != nil && strings.Contains(err.Error(), "is archived") {
			if _, unarchErr := rpc.Request(initCtx, "thread/unarchive", map[string]any{"threadId": resumeThreadID}); unarchErr == nil {
				threadRaw, err = rpc.Request(initCtx, "thread/resume", resumeParams)
			}
		}
		if err != nil {
			_ = s.Close()
			return nil, s.wrapErr("codex thread/resume", err)
		}
	} else {
		threadRaw, err = rpc.Request(initCtx, "thread/start", startParams)
		if err != nil {
			_ = s.Close()
			return nil, s.wrapErr("codex thread/start", err)
		}
	}

	var threadResp struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
		ThreadID string `json:"threadId"`
	}
	_ = json.Unmarshal(threadRaw, &threadResp)
	tid := threadResp.Thread.ID
	if tid == "" {
		tid = threadResp.ThreadID
	}
	if tid == "" {
		tid = resumeThreadID
	}
	s.threadID = tid

	go s.consumeLoop(incoming)
	s.emit(harness.Event{Kind: harness.EventSessionReady, ProviderSessionID: s.threadID})
	return s, nil
}

type pendingApproval struct {
	rpcID  json.RawMessage
	method string
	params map[string]any
}

type session struct {
	proc       *platform.ManagedProcess
	rpc        *harness.StdioRPC
	stderr     *harness.StderrTail
	threadID   string
	events     chan harness.Event
	nextCorrID atomic.Int64

	mu               sync.Mutex
	activeTurnID     string
	turnActive       bool
	pendingApprovals map[string]pendingApproval
	completedItems   map[string]struct{}
	completedTurns   map[string]struct{}
	closed           bool
}

func (s *session) ProviderSessionID() string    { return s.threadID }
func (s *session) Events() <-chan harness.Event { return s.events }

func (s *session) Prompt(ctx context.Context, input harness.PromptInput) error {
	s.mu.Lock()
	s.turnActive = true
	s.activeTurnID = ""
	if len(s.completedItems) > 512 {
		s.completedItems = make(map[string]struct{})
	}
	if len(s.completedTurns) > 512 {
		s.completedTurns = make(map[string]struct{})
	}
	s.mu.Unlock()

	turnParams := map[string]any{
		"threadId": s.threadID,
		"input": []map[string]any{
			{"type": "text", "text": input.Text},
		},
	}
	if eff := strings.ToLower(strings.TrimSpace(input.ReasoningEffort)); eff != "" {
		turnParams["effort"] = eff
	}
	raw, err := s.rpc.Request(ctx, "turn/start", turnParams)
	if err != nil {
		s.mu.Lock()
		s.turnActive = false
		s.mu.Unlock()
		return s.wrapErr("codex turn/start", err)
	}
	var resp struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
		TurnID string `json:"turnId"`
	}
	_ = json.Unmarshal(raw, &resp)
	tid := resp.Turn.ID
	if tid == "" {
		tid = resp.TurnID
	}
	if tid != "" {
		s.mu.Lock()
		if s.activeTurnID == "" {
			s.activeTurnID = tid
		}
		s.mu.Unlock()
	}
	return nil
}

func (s *session) Cancel(ctx context.Context) error {
	s.mu.Lock()
	turnID := s.activeTurnID
	s.mu.Unlock()

	params := map[string]any{"threadId": s.threadID}
	if turnID != "" {
		params["turnId"] = turnID
	}
	// Codex app-server can return -32600 if interrupt races with turn/start initialization;
	// retry once briefly before surfacing the error.
	_, err := s.rpc.Request(ctx, "turn/interrupt", params)
	if err != nil && strings.Contains(err.Error(), "-32600") {
		select {
		case <-time.After(80 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
		s.mu.Lock()
		if s.activeTurnID != "" {
			params["turnId"] = s.activeTurnID
		}
		s.mu.Unlock()
		_, err = s.rpc.Request(ctx, "turn/interrupt", params)
	}
	return err
}

func (s *session) RespondApproval(_ context.Context, correlationID string, approve bool) error {
	s.mu.Lock()
	pa, ok := s.pendingApprovals[correlationID]
	delete(s.pendingApprovals, correlationID)
	s.mu.Unlock()
	if !ok {
		return harness.ErrApprovalUnknown
	}

	decision := "decline"
	if approve {
		decision = "accept"
	}
	var reply any
	switch pa.method {
	case "item/permissions/requestApproval":
		perms := any(map[string]any{})
		if approve {
			if p, ok := pa.params["permissions"]; ok {
				perms = p
			}
		}
		reply = map[string]any{"permissions": perms, "scope": "turn"}
	default:
		reply = map[string]any{"decision": decision}
	}
	return s.rpc.Respond(pa.rpcID, reply)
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

func (s *session) consumeLoop(incoming <-chan harness.IncomingMsg) {
	defer close(s.events)
	for msg := range incoming {
		switch msg.Kind {
		case harness.IncomingNotification:
			s.handleNotification(msg.Method, msg.Params)
		case harness.IncomingRequest:
			s.handleRequest(msg.ID, msg.Method, msg.Params)
		case harness.IncomingEOF:
			s.mu.Lock()
			wasActive := s.turnActive
			s.turnActive = false
			closed := s.closed
			s.mu.Unlock()
			if wasActive && !closed {
				detail := "codex app-server exited unexpectedly"
				if tail := s.stderr.String(); tail != "" {
					detail += ": " + tail
				}
				s.emit(harness.Event{Kind: harness.EventTurnFailed, Error: detail})
			}
			return
		}
	}
}

func (s *session) handleNotification(method string, raw json.RawMessage) {
	var params map[string]any
	_ = json.Unmarshal(raw, &params)

	// Ignore child/subagent notifications for other threads so events never mix across threads.
	if tid := strField(params, "threadId", "thread_id"); tid != "" && s.threadID != "" && tid != s.threadID {
		return
	}

	switch method {
	case "turn/started":
		if tid := nestedTurnID(params); tid != "" {
			s.mu.Lock()
			s.activeTurnID = tid
			s.turnActive = true
			s.mu.Unlock()
		}

	case "item/agentMessage/delta":
		itemID := strField(params, "itemId", "item_id")
		delta := strField(params, "delta", "textDelta")
		if delta == "" {
			return
		}
		s.mu.Lock()
		_, done := s.completedItems[itemID]
		s.mu.Unlock()
		if itemID != "" && done {
			return
		}
		s.emit(harness.Event{Kind: harness.EventMessageDelta, ItemID: itemID, Text: delta})

	case "item/started", "item/completed":
		item, _ := params["item"].(map[string]any)
		if item == nil {
			return
		}
		phaseCompleted := method == "item/completed"
		itemID := strField(item, "id")
		itemType := strField(item, "type")
		switch itemType {
		case "agentMessage", "agent_message":
			if phaseCompleted {
				if itemID != "" {
					s.mu.Lock()
					s.completedItems[itemID] = struct{}{}
					s.mu.Unlock()
				}
				s.emit(harness.Event{
					Kind:   harness.EventMessageCompleted,
					ItemID: itemID,
					Text:   strField(item, "text"),
				})
			}
		case "commandExecution", "command_execution":
			cmdStr := strField(item, "command")
			out, trunc := harness.CapOutput(strField(item, "aggregatedOutput", "output"), harness.DefaultOutputCap)
			status := mapCodexToolStatus(strField(item, "status"), phaseCompleted)
			kind := harness.EventToolStarted
			if phaseCompleted {
				kind = harness.EventToolCompleted
			}
			s.emit(harness.Event{
				Kind:   kind,
				ItemID: itemID,
				Tool: &harness.ToolInfo{
					ToolCallID: itemID,
					Name:       "Bash",
					Category:   "execute",
					Title:      "Run command",
					Summary:    cmdStr,
					Command:    cmdStr,
					Output:     out,
					Truncated:  trunc,
					Status:     status,
				},
			})
		case "fileChange", "file_change":
			path := firstChangePath(item)
			status := mapCodexToolStatus(strField(item, "status"), phaseCompleted)
			kind := harness.EventToolStarted
			if phaseCompleted {
				kind = harness.EventToolCompleted
			}
			s.emit(harness.Event{
				Kind:   kind,
				ItemID: itemID,
				Tool: &harness.ToolInfo{
					ToolCallID: itemID,
					Name:       "Edit",
					Category:   "edit",
					Title:      "Edit file",
					Summary:    path,
					FilePath:   path,
					Status:     status,
				},
			})
		case "mcpToolCall", "mcp_tool_call":
			toolName := strField(item, "tool", "name")
			if toolName == "" {
				toolName = "MCP"
			}
			status := mapCodexToolStatus(strField(item, "status"), phaseCompleted)
			kind := harness.EventToolStarted
			if phaseCompleted {
				kind = harness.EventToolCompleted
			}
			s.emit(harness.Event{
				Kind:   kind,
				ItemID: itemID,
				Tool: &harness.ToolInfo{
					ToolCallID: itemID,
					Name:       toolName,
					Category:   "tool",
					Title:      toolName,
					Summary:    strField(item, "server"),
					Status:     status,
				},
			})
		}

	case "turn/completed", "turn/failed", "turn/aborted":
		tid := nestedTurnID(params)
		s.mu.Lock()
		if tid != "" {
			if _, seen := s.completedTurns[tid]; seen {
				s.mu.Unlock()
				return
			}
			s.completedTurns[tid] = struct{}{}
		}
		s.turnActive = false
		s.mu.Unlock()

		status := ""
		errMsg := ""
		if turnObj, ok := params["turn"].(map[string]any); ok {
			status = strField(turnObj, "status")
			if errObj, ok := turnObj["error"].(map[string]any); ok {
				errMsg = strField(errObj, "message")
			}
		}
		switch {
		case method == "turn/aborted" || status == "interrupted" || status == "cancelled":
			s.emit(harness.Event{Kind: harness.EventTurnCancelled})
		case method == "turn/failed" || status == "failed" || errMsg != "":
			if errMsg == "" {
				errMsg = "codex turn failed"
			}
			s.emit(harness.Event{Kind: harness.EventTurnFailed, Error: errMsg})
		default:
			s.emit(harness.Event{Kind: harness.EventTurnCompleted})
		}

	case "error":
		// Codex app-server emits transient error notifications with willRetry=true during backoff.
		if retry, _ := params["willRetry"].(bool); retry {
			return
		}
		msg := strField(params, "message")
		if msg == "" {
			msg = "codex error"
		}
		s.mu.Lock()
		s.turnActive = false
		s.mu.Unlock()
		s.emit(harness.Event{Kind: harness.EventTurnFailed, Error: msg})
	}
}

func (s *session) handleRequest(id json.RawMessage, method string, raw json.RawMessage) {
	var params map[string]any
	_ = json.Unmarshal(raw, &params)

	switch method {
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval", "item/permissions/requestApproval":
		corrID := fmt.Sprintf("codex-apr-%d", s.nextCorrID.Add(1))
		s.mu.Lock()
		s.pendingApprovals[corrID] = pendingApproval{
			rpcID:  id,
			method: method,
			params: params,
		}
		s.mu.Unlock()

		toolName := "Command"
		cmdStr := strField(params, "command")
		risk := "high"
		if method == "item/fileChange/requestApproval" {
			toolName = "File edit"
			if cmdStr == "" {
				cmdStr = firstChangePath(params)
			}
			risk = "medium"
		} else if method == "item/permissions/requestApproval" {
			toolName = "Permissions"
		}
		reason := strField(params, "reason")
		s.emit(harness.Event{
			Kind: harness.EventApprovalRequested,
			Approval: &harness.ApprovalRequest{
				CorrelationID: corrID,
				ToolName:      toolName,
				Command:       cmdStr,
				Reason:        reason,
				Risk:          risk,
			},
		})
	default:
		// Never auto-approve unknown server requests.
		_ = s.rpc.RespondError(id, -32601, "unsupported server request: "+method)
	}
}

func (s *session) emit(ev harness.Event) {
	select {
	case s.events <- ev:
	default:
		// Bound memory under extreme burst; terminal events are always delivered by blocking briefly.
		if ev.Kind == harness.EventTurnCompleted || ev.Kind == harness.EventTurnFailed || ev.Kind == harness.EventTurnCancelled || ev.Kind == harness.EventApprovalRequested {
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

func approvalPolicyFor(mode protocol.PermissionMode) string {
	switch mode {
	case protocol.PermReadOnly:
		return "on-request"
	case protocol.PermWorkspaceWrite:
		return "on-request"
	default:
		return "on-request"
	}
}

func sandboxFor(mode protocol.PermissionMode) string {
	switch mode {
	case protocol.PermReadOnly:
		return "read-only"
	case protocol.PermWorkspaceWrite:
		return "workspace-write"
	default:
		return "workspace-write"
	}
}

func mapCodexToolStatus(status string, completed bool) string {
	switch status {
	case "failed", "declined":
		return "failed"
	case "completed":
		return "completed"
	default:
		if completed {
			return "completed"
		}
		return "running"
	}
}

func nestedTurnID(params map[string]any) string {
	if t, ok := params["turn"].(map[string]any); ok {
		if id := strField(t, "id"); id != "" {
			return id
		}
	}
	return strField(params, "turnId", "turn_id")
}

func firstChangePath(m map[string]any) string {
	if changes, ok := m["changes"].([]any); ok && len(changes) > 0 {
		if first, ok := changes[0].(map[string]any); ok {
			return strField(first, "path")
		}
	}
	return strField(m, "path")
}

func strField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

func cloneMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
