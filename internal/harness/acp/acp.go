package acp

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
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
	mu   sync.RWMutex
	cfg  Config
	auth harness.AuthStatusCache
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
	a.InvalidateCache()
}

func (a *Adapter) InvalidateCache() {
	a.auth.Invalidate()
}

func (a *Adapter) UpdateAuthState(state protocol.AuthState, label string) {
	a.auth.SetOverride(state, label)
}

func (a *Adapter) ClearExpiredAuth() {
	a.auth.ClearExpiredOverride()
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
	spec := protocol.ProviderDefaults(a.cfg.Provider)
	caps := protocol.Capabilities{
		Provider:           a.cfg.Provider,
		Available:          bin != "",
		BinaryPath:         binPath,
		AuthState:          protocol.AuthUnknown,
		LoginCommand:       spec.LoginCommand,
		LogoutCommand:      spec.LogoutCommand,
		DeviceLoginCommand: spec.DeviceLoginCommand,
		RecommendedVersion: spec.RecommendedVersion,
		Resume:             true,
		Cancel:             true,
		UserQuestions:      true,
		Approvals:          true,
		PermissionModes:    []protocol.PermissionMode{protocol.PermAsk},
		Streaming:          true,
		ModelCatalog:       protocol.ClaudeModels(),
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
	caps.UpdateAvailable = protocol.IsUpdateAvailable(caps.Version, caps.RecommendedVersion)
	if bin == "" || a.cfg.Provider != protocol.ProviderClaude {
		return caps
	}
	a.mu.RLock()
	hasCustomArgs := len(a.cfg.Args) > 0
	a.mu.RUnlock()
	var claudeBin string
	if !hasCustomArgs {
		claudeBin = resolveClaudeCLI()
	}
	if claudeBin != "" {
		authRes := a.auth.Load(claudeBin, probeClaudeAuth)
		caps.AuthState = authRes.State
		caps.AuthLabel = authRes.Label
	} else if ov, ok := a.auth.Override(); ok {
		caps.AuthState = ov.State
		caps.AuthLabel = ov.Label
	}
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
	if opts.DisableTools {
		if a.cfg.Provider != protocol.ProviderClaude {
			return nil, fmt.Errorf("%w: %s", harness.ErrToolIsolationUnsupported, a.cfg.Provider)
		}
		if opts.PermissionMode != "" && opts.PermissionMode != protocol.PermAsk && opts.PermissionMode != protocol.PermReadOnly {
			return nil, fmt.Errorf("acp unsupported permission mode: %q", opts.PermissionMode)
		}
	} else if opts.PermissionMode != "" && opts.PermissionMode != protocol.PermAsk {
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
		disableTools:     opts.DisableTools,
		activeModel:      strings.TrimSpace(opts.Model),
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
		"clientCapabilities": map[string]any{
			"elicitation": map[string]any{"form": map[string]any{}},
			"session": map[string]any{
				"compaction": map[string]any{},
				"notices":    map[string]any{},
			},
		},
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

	var sessionSetupRaw json.RawMessage
	requestedModel := strings.TrimSpace(opts.Model)
	if resumeSessionID != "" {
		if !s.canLoadSession {
			_ = s.Close()
			return nil, harness.ErrResumeUnsupported
		}
		loadRaw, err := rpc.Request(initCtx, "session/load", map[string]any{
			"sessionId":  resumeSessionID,
			"cwd":        cwd,
			"mcpServers": []any{},
		})
		if err != nil {
			_ = s.Close()
			return nil, s.wrapErr("acp session/load", err)
		}
		sessionSetupRaw = loadRaw
		s.sessionID = resumeSessionID
	} else {
		newParams := map[string]any{
			"cwd":        cwd,
			"mcpServers": []any{},
		}
		if a.cfg.Provider == protocol.ProviderClaude && (opts.DisableTools || requestedModel != "") {
			ccOpts := map[string]any{}
			if opts.DisableTools {
				ccOpts["tools"] = []string{}
				ccOpts["settingSources"] = []string{}
				ccOpts["strictMcpConfig"] = true
				ccOpts["persistSession"] = false
				ccOpts["allowDangerouslySkipPermissions"] = false
			}
			if requestedModel != "" {
				ccOpts["model"] = requestedModel
			}
			meta := map[string]any{
				"claudeCode": map[string]any{
					"options": ccOpts,
				},
			}
			if opts.DisableTools {
				meta["disableBuiltInTools"] = true
			}
			newParams["_meta"] = meta
		}
		newRaw, err := rpc.Request(initCtx, "session/new", newParams)
		if err != nil {
			_ = s.Close()
			return nil, s.wrapErr("acp session/new", err)
		}
		sessionSetupRaw = newRaw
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

	if requestedModel != "" {
		if err := s.ensureModel(initCtx, requestedModel, sessionSetupRaw); err != nil {
			_ = s.Close()
			return nil, err
		}
	}

	// Notifications queued before the load response describe replayed history.
	go s.consumeLoop(incoming, len(incoming))
	s.emit(harness.Event{Kind: harness.EventSessionReady, ProviderSessionID: s.sessionID})
	return s, nil
}

type acpSessionModelPayload struct {
	ConfigOptions []struct {
		ID           string `json:"id"`
		CurrentValue any    `json:"currentValue"`
	} `json:"configOptions"`
	Models *struct {
		CurrentModelID string `json:"currentModelId"`
	} `json:"models"`
}

func extractACPReportedModel(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	var payload acpSessionModelPayload
	if json.Unmarshal(raw, &payload) != nil {
		return "", false
	}
	for _, opt := range payload.ConfigOptions {
		if opt.ID == "model" {
			if v, ok := opt.CurrentValue.(string); ok && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v), true
			}
		}
	}
	if payload.Models != nil && strings.TrimSpace(payload.Models.CurrentModelID) != "" {
		return strings.TrimSpace(payload.Models.CurrentModelID), true
	}
	return "", false
}

var (
	acpContextHintRe = regexp.MustCompile(`(?i)(?:\[\d+[mk]\]|-\d+[mk])$`)
	acpFamilyVerRe   = regexp.MustCompile(`\b(\d+)(?:[-.](\d+))?\b`)
)

func acpModelMatches(requested, actual string) bool {
	req := acpContextHintRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(requested)), "")
	act := acpContextHintRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(actual)), "")
	if req == "" || act == "" {
		return false
	}
	if req == act {
		return true
	}
	if act == "default" {
		return false
	}
	for _, fam := range []string{"opus", "sonnet", "haiku"} {
		if strings.Contains(req, fam) && strings.Contains(act, fam) {
			reqVer := acpFamilyVerRe.FindStringSubmatch(req)
			actVer := acpFamilyVerRe.FindStringSubmatch(act)
			if reqVer != nil && actVer != nil {
				return reqVer[1] == actVer[1] && reqVer[2] == actVer[2]
			}
			return true
		}
	}
	return false
}

// ensureModel confirms that the ACP session adopted requestedModel; if the initial
// session setup response did not already confirm it, it explicitly invokes
// session/set_config_option (falling back to legacy session/set_model on -32601)
// and fails closed if the agent refuses or silently keeps a different model.
func (s *session) ensureModel(ctx context.Context, requestedModel string, setupRaw json.RawMessage) error {
	if reported, ok := extractACPReportedModel(setupRaw); ok && acpModelMatches(requestedModel, reported) {
		s.mu.Lock()
		s.activeModel = requestedModel
		s.mu.Unlock()
		return nil
	}
	return s.applySessionModel(ctx, requestedModel)
}

func (s *session) applySessionModel(ctx context.Context, requestedModel string) error {
	raw, err := s.rpc.Request(ctx, "session/set_config_option", map[string]any{
		"sessionId": s.sessionID,
		"configId":  "model",
		"value":     requestedModel,
	})
	if err != nil {
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "-32601") || strings.Contains(lower, "method not found") {
			raw, err = s.rpc.Request(ctx, "session/set_model", map[string]any{
				"sessionId": s.sessionID,
				"modelId":   requestedModel,
			})
		}
		if err != nil {
			return s.wrapErr("acp select model "+requestedModel, err)
		}
	}
	if reported, ok := extractACPReportedModel(raw); ok && !acpModelMatches(requestedModel, reported) {
		return fmt.Errorf("acp agent refused model %q (kept %q)", requestedModel, reported)
	}
	s.mu.Lock()
	if !strings.EqualFold(s.activeModel, requestedModel) {
		s.lastCall = nil
	}
	s.activeModel = requestedModel
	s.mu.Unlock()
	return nil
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
	provider          protocol.Provider
	disableTools      bool
	commands          []protocol.Completion
	proc              *platform.ManagedProcess
	rpc               *harness.StdioRPC
	stderr            *harness.StderrTail
	sessionID         string
	canLoadSession    bool
	canPromptImage    bool
	events            chan harness.Event
	nextCorrID        atomic.Int64
	nextMsgSeq        atomic.Int64
	nextCompactionSeq atomic.Int64

	mu                 sync.Mutex
	activeModel        string
	activePromptID     int64
	curMsgID           string
	curMsgBuf          strings.Builder
	turnActive         bool
	activeCompactionID string
	compactionBuf      strings.Builder
	nativeCompaction   bool
	retryAttempt       int
	lastCtxWindow      int64
	lastCtxTokens      *int64
	lastCall           *protocol.TokenBreakdown
	turnCalls          int
	turnAccum          protocol.TokenBreakdown
	pendingApprovals   map[string]pendingPerm
	closed             bool
}

func (s *session) ProviderSessionID() string    { return s.sessionID }
func (s *session) Events() <-chan harness.Event { return s.events }

func (s *session) Prompt(ctx context.Context, input harness.PromptInput) error {
	// Agents without image prompt blocks still reach every image: the Engine stages
	// attachments as files and lists their paths in the text.
	if len(input.Images) > 0 && !s.canPromptImage {
		input.Images = nil
	}
	if mdl := strings.TrimSpace(input.Model); mdl != "" {
		s.mu.Lock()
		changed := !strings.EqualFold(s.activeModel, mdl)
		closed := s.closed
		s.mu.Unlock()
		if closed {
			return fmt.Errorf("acp session closed")
		}
		if changed {
			if ctx == nil {
				ctx = context.Background()
			}
			if err := s.applySessionModel(ctx, mdl); err != nil {
				return err
			}
		}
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
	s.activeCompactionID = ""
	s.compactionBuf.Reset()
	s.nativeCompaction = false
	s.retryAttempt = 0
	if mdl := strings.TrimSpace(input.Model); mdl != "" {
		if !strings.EqualFold(s.activeModel, mdl) {
			s.lastCall = nil
		}
		s.activeModel = mdl
	}
	s.turnCalls = 0
	s.turnAccum = protocol.TokenBreakdown{}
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
			switch msg.Method {
			case "session/update":
				s.handleSessionUpdate(msg.Params, replay >= 0)
			case "_auth/status_update", "auth/status_update":
				if replay < 0 {
					if res := parseClaudeAuthJSON(msg.Params); res.State != protocol.AuthUnknown {
						s.emit(harness.Event{
							Kind:      harness.EventAuthStatusUpdated,
							AuthState: res.State,
							AuthLabel: res.Label,
						})
					}
				}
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
	s.retryAttempt = 0
	msgID := s.curMsgID
	fullText := s.curMsgBuf.String()
	activeModel := s.activeModel
	turnCalls := s.turnCalls
	turnAccum := s.turnAccum.CloneValue()
	s.mu.Unlock()

	if msg.Err != nil {
		s.emit(harness.Event{Kind: harness.EventTurnFailed, Error: s.wrapErr("acp session/prompt", msg.Err).Error()})
		return
	}
	if fullText != "" {
		s.emit(harness.Event{Kind: harness.EventMessageCompleted, ItemID: msgID, Text: fullText})
	}
	var resp struct {
		StopReason string         `json:"stopReason"`
		Usage      *acpRawUsage   `json:"usage"`
		Meta       map[string]any `json:"_meta"`
	}
	_ = json.Unmarshal(msg.Result, &resp)

	var respTokens protocol.TokenBreakdown
	if resp.Usage != nil && resp.Usage.hasAny() {
		respTokens = normalizeACPUsage(*resp.Usage, s.provider)
	} else if qTok, ok := parseACPQuotaTokenCount(resp.Meta, s.provider); ok {
		respTokens = qTok
	}

	models := parseACPModelUsage(resp.Meta, s.provider, activeModel)
	var modelsSum protocol.TokenBreakdown
	for _, m := range models {
		modelsSum.Add(m.Tokens)
	}

	var turnUsage protocol.TurnUsage
	turnUsage.Models = models

	// claude-agent-acp's _meta.quota.model_usage covers all models (main loop + subagents + auxiliary),
	// so its sum can be broader than PromptResponse.usage (main loop only). Prefer the fuller
	// multi-model total when present so header totals, breakdown rows, and model rows stay consistent.
	// Never add PromptResponse.usage on top of call-level turnAccum (PromptResponse.usage is already
	// the turn total).
	switch {
	case len(models) > 0 && modelsSum.HasData():
		mTot, _ := modelsSum.TotalTokens()
		rTot, _ := respTokens.TotalTokens()
		if !respTokens.HasData() || len(models) > 1 || mTot > rTot {
			turnUsage.Tokens = modelsSum
		} else {
			turnUsage.Tokens = respTokens
		}
	case respTokens.HasData():
		turnUsage.Tokens = respTokens
	case turnAccum.HasData():
		turnUsage.Tokens = turnAccum
	}

	if turnUsage.Tokens.HasData() {
		// Keep Calls=0 (unknown) unless call-level token_usage events or explicit model call counts
		// were observed; never fabricate "1 call" for a multi-step tool loop.
		calls := turnCalls
		var modelCalls int
		for _, m := range turnUsage.Models {
			modelCalls += m.Calls
		}
		if modelCalls > calls {
			calls = modelCalls
		}
		turnUsage.Calls = calls
		if len(turnUsage.Models) == 0 && activeModel != "" {
			turnUsage.Models = []protocol.ModelUsage{{
				Model:  activeModel,
				Role:   "primary",
				Calls:  calls,
				Tokens: turnUsage.Tokens.CloneValue(),
			}}
		}
	}

	if turnUsage.HasData() {
		s.emit(harness.Event{Kind: harness.EventTurnUsage, TurnUsage: &turnUsage})
	}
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
				Used       *int64         `json:"used"`
				Size       int64          `json:"size"`
				Usage      *acpRawUsage   `json:"usage"`
				TokenUsage *acpRawUsage   `json:"tokenUsage"`
				Meta       map[string]any `json:"_meta"`
			} `json:"update"`
		}
		if json.Unmarshal(raw, &report) != nil {
			return
		}
		now := time.Now().UTC()
		u := protocol.ContextUsage{Tokens: report.Update.Used, Window: report.Update.Size}
		rawBreak := report.Update.Usage
		if rawBreak == nil {
			rawBreak = report.Update.TokenUsage
		}
		var norm protocol.TokenBreakdown
		hasBreak := rawBreak != nil && rawBreak.hasAny()
		if hasBreak {
			norm = normalizeACPUsage(*rawBreak, s.provider)
			if norm.HasBreakdown() {
				u.LastCall = &norm
				applyCacheFromBreakdown(&u, norm, now)
			}
		}
		s.mu.Lock()
		if m, ok := report.Update.Meta["_claude/model"].(string); ok && strings.TrimSpace(m) != "" && s.activeModel == "" {
			s.activeModel = strings.TrimSpace(m)
		}
		if report.Update.Size > 0 {
			s.lastCtxWindow = report.Update.Size
		}
		if report.Update.Used != nil {
			s.lastCtxTokens = protocol.Int64Ptr(*report.Update.Used)
		}
		if hasBreak && norm.HasBreakdown() {
			s.lastCall = norm.Clone()
		} else if s.lastCall != nil && report.Update.Used != nil {
			if tot, ok := s.lastCall.TotalTokens(); ok && tot == *report.Update.Used {
				u.LastCall = s.lastCall.Clone()
			}
		}
		s.mu.Unlock()
		if u.Valid() {
			s.emit(harness.Event{Kind: harness.EventContextUsage, Usage: u})
		}

	case "token_usage":
		s.mu.Lock()
		active := s.turnActive
		s.mu.Unlock()
		if replay || !active {
			return
		}
		var report struct {
			Update struct {
				acpRawUsage
				Usage *acpRawUsage `json:"usage"`
				Used  *int64       `json:"used"`
				Size  int64        `json:"size"`
			} `json:"update"`
		}
		if json.Unmarshal(raw, &report) != nil {
			return
		}
		rawBreak := report.Update.acpRawUsage
		if report.Update.Usage != nil && report.Update.Usage.hasAny() {
			rawBreak = *report.Update.Usage
		}
		if !rawBreak.hasAny() {
			return
		}
		now := time.Now().UTC()
		norm := normalizeACPUsage(rawBreak, s.provider)
		if !norm.HasData() {
			return
		}
		s.mu.Lock()
		win := report.Update.Size
		if win == 0 {
			win = s.lastCtxWindow
		} else {
			s.lastCtxWindow = win
		}
		tokens := report.Update.Used
		if tokens == nil {
			if tot, ok := norm.TotalTokens(); ok {
				tokens = protocol.Int64Ptr(tot)
			} else if s.lastCtxTokens != nil {
				tokens = protocol.Int64Ptr(*s.lastCtxTokens)
			}
		}
		if tokens != nil {
			s.lastCtxTokens = protocol.Int64Ptr(*tokens)
		}
		if norm.HasBreakdown() {
			s.lastCall = norm.Clone()
		}
		s.turnCalls++
		s.turnAccum.Add(norm)
		tu := protocol.TurnUsage{
			Calls:  s.turnCalls,
			Tokens: s.turnAccum.CloneValue(),
		}
		if s.activeModel != "" {
			tu.Models = []protocol.ModelUsage{{
				Model:  s.activeModel,
				Role:   "primary",
				Calls:  s.turnCalls,
				Tokens: s.turnAccum.CloneValue(),
			}}
		}
		s.mu.Unlock()

		ctxUsage := protocol.ContextUsage{
			Tokens: tokens,
			Window: win,
		}
		if norm.HasBreakdown() {
			ctxUsage.LastCall = &norm
			applyCacheFromBreakdown(&ctxUsage, norm, now)
		}
		if ctxUsage.Valid() {
			s.emit(harness.Event{Kind: harness.EventContextUsage, Usage: ctxUsage})
		}
		if tu.HasData() {
			s.emit(harness.Event{Kind: harness.EventTurnUsage, TurnUsage: &tu})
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

	case "compaction_update":
		if replay {
			return
		}
		s.handleCompactionUpdate(env.Update)

	case "auth_status_update":
		if replay {
			return
		}
		if rawUpdate, err := json.Marshal(env.Update); err == nil {
			if res := parseClaudeAuthJSON(rawUpdate); res.State != protocol.AuthUnknown {
				s.emit(harness.Event{
					Kind:      harness.EventAuthStatusUpdated,
					AuthState: res.State,
					AuthLabel: res.Label,
				})
			}
		}

	case "compaction_summary_chunk":
		if replay {
			return
		}
		s.handleCompactionSummaryChunk(env.Update)

	case "notice":
		if replay {
			return
		}
		s.handleNoticeUpdate(env.Update)

	case "agent_message_chunk":
		text := extractContentText(env.Update["content"])
		if text == "" {
			return
		}
		s.clearRetry()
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
		if !replay && isSyntheticCompactionTool(title, toolKind) {
			s.mu.Lock()
			native := s.nativeCompaction
			s.mu.Unlock()
			if !native {
				s.emitSyntheticCompaction(callID, rawStatus, out)
				return
			}
		}
		if !replay {
			s.clearRetry()
		}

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
		if s.disableTools {
			_ = s.rpc.Respond(id, map[string]any{"action": "cancel"})
			return
		}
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

	if s.disableTools {
		for _, o := range req.Options {
			if o.OptionID != "" && o.Kind == "reject_once" {
				_ = s.rpc.Respond(id, map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": o.OptionID}})
				return
			}
		}
		_ = s.rpc.Respond(id, map[string]any{"outcome": map[string]any{"outcome": "cancelled"}})
		return
	}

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

func (s *session) clearRetry() {
	s.mu.Lock()
	had := s.retryAttempt > 0
	s.retryAttempt = 0
	s.mu.Unlock()
	if had {
		s.emit(harness.Event{Kind: harness.EventModelRetryCleared})
	}
}

func acpStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func acpInt64(m map[string]any, keys ...string) *int64 {
	for _, k := range keys {
		switch v := m[k].(type) {
		case float64:
			n := int64(v)
			return &n
		case int64:
			n := v
			return &n
		case int:
			n := int64(v)
			return &n
		}
	}
	return nil
}

func isSyntheticCompactionTool(title, toolKind string) bool {
	if strings.EqualFold(strings.TrimSpace(toolKind), "compaction") {
		return true
	}
	t := strings.ToLower(strings.TrimSpace(title))
	return t == "compact conversation" || t == "compacting conversation" || t == "context compaction"
}

func (s *session) emitSyntheticCompaction(callID, rawStatus, output string) {
	cid := callID
	if cid == "" {
		cid = fmt.Sprintf("acp-compact-%d", s.nextCompactionSeq.Add(1))
	}
	switch strings.ToLower(strings.TrimSpace(rawStatus)) {
	case "completed", "done", "succeeded":
		s.emit(harness.Event{
			Kind:   harness.EventCompactionCompleted,
			ItemID: cid,
			Compaction: &harness.CompactionInfo{
				CompactionID: cid,
				Status:       protocol.CompactionCompleted,
				Summary:      strings.TrimSpace(output),
			},
		})
	case "failed", "error":
		s.emit(harness.Event{
			Kind:   harness.EventCompactionCompleted,
			ItemID: cid,
			Compaction: &harness.CompactionInfo{
				CompactionID: cid,
				Status:       protocol.CompactionFailed,
				Error:        strings.TrimSpace(output),
			},
		})
	case "cancelled", "canceled", "aborted":
		s.emit(harness.Event{
			Kind:   harness.EventCompactionCompleted,
			ItemID: cid,
			Compaction: &harness.CompactionInfo{
				CompactionID: cid,
				Status:       protocol.CompactionCancelled,
				Error:        strings.TrimSpace(output),
			},
		})
	default:
		s.emit(harness.Event{
			Kind:   harness.EventCompactionStarted,
			ItemID: cid,
			Compaction: &harness.CompactionInfo{
				CompactionID: cid,
				Status:       protocol.CompactionRunning,
			},
		})
	}
}

func extractACPContentBlocks(raw any) (string, bool) {
	if raw == nil {
		return "", true
	}
	switch v := raw.(type) {
	case string:
		t := strings.TrimSpace(v)
		return t, t == ""
	case map[string]any:
		t := strings.TrimSpace(extractContentText(v))
		return t, t == ""
	case []any:
		if len(v) == 0 {
			return "", true
		}
		var parts []string
		for _, el := range v {
			switch item := el.(type) {
			case string:
				if t := strings.TrimSpace(item); t != "" {
					parts = append(parts, t)
				}
			default:
				if t := strings.TrimSpace(extractContentText(item)); t != "" {
					parts = append(parts, t)
				}
			}
		}
		if len(parts) == 0 {
			return "", true
		}
		return strings.Join(parts, "\n"), false
	default:
		return "", false
	}
}

func (s *session) handleCompactionUpdate(update map[string]any) {
	s.mu.Lock()
	s.nativeCompaction = true
	cid := acpStr(update, "compactionId", "compaction_id", "id")
	if cid == "" {
		cid = s.activeCompactionID
	}
	if cid == "" {
		cid = fmt.Sprintf("acp-compact-%d", s.nextCompactionSeq.Add(1))
	}
	s.activeCompactionID = cid
	buffered := s.compactionBuf.String()
	s.mu.Unlock()

	rawStatus := strings.ToLower(acpStr(update, "status", "state", "phase"))
	var summary string
	if rawSummary, hasSummary := update["summary"]; hasSummary {
		parsed, explicitEmpty := extractACPContentBlocks(rawSummary)
		if !explicitEmpty {
			summary = parsed
		}
	} else {
		summary = strings.TrimSpace(extractContentText(update["content"]))
		if summary == "" {
			summary = strings.TrimSpace(buffered)
		}
	}
	errMsg := acpStr(update, "error", "errorMessage", "error_message", "message")
	if rawStatus != "failed" && rawStatus != "error" && rawStatus != "cancelled" && rawStatus != "canceled" && rawStatus != "aborted" {
		errMsg = acpStr(update, "error", "errorMessage", "error_message")
	}
	before := acpInt64(update, "tokensBefore", "tokens_before", "beforeTokens")
	after := acpInt64(update, "tokensAfter", "tokens_after", "estimatedTokensAfter", "afterTokens")
	reason := acpStr(update, "reason")

	switch rawStatus {
	case "", "started", "running", "in_progress", "compacting", "pending":
		s.emit(harness.Event{
			Kind:   harness.EventCompactionStarted,
			ItemID: cid,
			Compaction: &harness.CompactionInfo{
				CompactionID: cid,
				Status:       protocol.CompactionRunning,
				Reason:       reason,
				Summary:      summary,
				TokensBefore: before,
				TokensAfter:  after,
			},
		})
	case "failed", "error":
		s.mu.Lock()
		s.activeCompactionID = ""
		s.compactionBuf.Reset()
		s.mu.Unlock()
		s.emit(harness.Event{
			Kind:   harness.EventCompactionCompleted,
			ItemID: cid,
			Compaction: &harness.CompactionInfo{
				CompactionID: cid,
				Status:       protocol.CompactionFailed,
				Reason:       reason,
				Summary:      summary,
				TokensBefore: before,
				TokensAfter:  after,
				Error:        errMsg,
			},
		})
	case "cancelled", "canceled", "aborted":
		s.mu.Lock()
		s.activeCompactionID = ""
		s.compactionBuf.Reset()
		s.mu.Unlock()
		s.emit(harness.Event{
			Kind:   harness.EventCompactionCompleted,
			ItemID: cid,
			Compaction: &harness.CompactionInfo{
				CompactionID: cid,
				Status:       protocol.CompactionCancelled,
				Reason:       reason,
				Summary:      summary,
				TokensBefore: before,
				TokensAfter:  after,
				Error:        errMsg,
			},
		})
	default:
		s.mu.Lock()
		s.activeCompactionID = ""
		s.compactionBuf.Reset()
		s.mu.Unlock()
		s.emit(harness.Event{
			Kind:   harness.EventCompactionCompleted,
			ItemID: cid,
			Compaction: &harness.CompactionInfo{
				CompactionID: cid,
				Status:       protocol.CompactionCompleted,
				Reason:       reason,
				Summary:      summary,
				TokensBefore: before,
				TokensAfter:  after,
			},
		})
	}
}

func (s *session) handleCompactionSummaryChunk(update map[string]any) {
	delta := extractContentText(update["content"])
	if delta == "" {
		if v, ok := update["delta"].(string); ok {
			delta = v
		} else if v, ok := update["text"].(string); ok {
			delta = v
		}
	}
	if delta == "" {
		return
	}
	s.mu.Lock()
	s.nativeCompaction = true
	cid := acpStr(update, "compactionId", "compaction_id", "id")
	if cid == "" {
		cid = s.activeCompactionID
	}
	if cid == "" {
		cid = fmt.Sprintf("acp-compact-%d", s.nextCompactionSeq.Add(1))
	}
	s.activeCompactionID = cid
	s.compactionBuf.WriteString(delta)
	full := s.compactionBuf.String()
	s.mu.Unlock()

	s.emit(harness.Event{
		Kind:   harness.EventCompactionUpdated,
		ItemID: cid,
		Compaction: &harness.CompactionInfo{
			CompactionID: cid,
			Status:       protocol.CompactionRunning,
			Summary:      full,
			SummaryDelta: delta,
		},
	})
}

func (s *session) handleNoticeUpdate(update map[string]any) {
	kind := strings.ToLower(acpStr(update, "kind", "type", "code", "category"))
	level := strings.ToLower(acpStr(update, "severity", "level"))
	title := acpStr(update, "title")
	desc := acpStr(update, "description")
	fallback := acpStr(update, "message", "text", "detail")
	var msgParts []string
	if title != "" {
		msgParts = append(msgParts, title)
	}
	if desc != "" && desc != title {
		msgParts = append(msgParts, desc)
	}
	msg := strings.Join(msgParts, " — ")
	if msg == "" {
		msg = fallback
	}
	if msg == "" {
		msg = extractContentText(update["content"])
	}
	willRetry, _ := update["willRetry"].(bool)
	if !willRetry {
		willRetry, _ = update["will_retry"].(bool)
	}
	attemptPtr := acpInt64(update, "attempt", "retryAttempt", "retry_attempt")
	maxPtr := acpInt64(update, "maxAttempts", "max_attempts")
	delayPtr := acpInt64(update, "delayMs", "delay_ms", "retryAfterMs", "retry_after_ms")

	if kind == "retry_cleared" || kind == "retry_finished" || kind == "recovered" || strings.Contains(kind, "retry_end") {
		s.clearRetry()
		return
	}

	lowerMsg := strings.ToLower(msg)
	isRetry := willRetry ||
		attemptPtr != nil ||
		delayPtr != nil ||
		strings.Contains(kind, "retry") ||
		strings.Contains(kind, "rate_limit") ||
		strings.Contains(kind, "overload") ||
		(level == "warning" || level == "error") && (strings.Contains(lowerMsg, "retry") ||
			strings.Contains(lowerMsg, "rate limit") ||
			strings.Contains(lowerMsg, "429") ||
			strings.Contains(lowerMsg, "overloaded"))
	if !isRetry {
		return
	}

	s.mu.Lock()
	var attempt int
	if attemptPtr != nil && *attemptPtr > 0 {
		attempt = int(*attemptPtr)
		s.retryAttempt = attempt
	} else {
		s.retryAttempt++
		attempt = s.retryAttempt
	}
	s.mu.Unlock()

	var maxAttempts int
	if maxPtr != nil && *maxPtr > 0 {
		maxAttempts = int(*maxPtr)
	}
	var delayMS int64
	if delayPtr != nil && *delayPtr > 0 {
		delayMS = *delayPtr
	}
	s.emit(harness.Event{
		Kind: harness.EventModelRetry,
		Retry: &harness.RetryInfo{
			Attempt:     attempt,
			MaxAttempts: maxAttempts,
			DelayMS:     delayMS,
			Error:       msg,
		},
	})
}
