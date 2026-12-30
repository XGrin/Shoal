package codex

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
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
	mu      sync.RWMutex
	cfg     Config
	catalog harness.ModelCatalogCache
	auth    harness.AuthStatusCache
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
	a.InvalidateCache()
}

func (a *Adapter) InvalidateCache() {
	a.catalog.Invalidate()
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
	a.mu.RUnlock()
	return harness.ResolveExecutable(override, "CODEX_EXECUTABLE", "codex", harness.CommonBinPaths("codex"))
}

// StaticCapabilities reports Codex's static capability flags without spawning a live probe subprocess.
func (a *Adapter) StaticCapabilities() protocol.Capabilities {
	bin := a.resolveBin()
	override := a.BinaryOverride()
	binPath := bin
	if binPath == "" {
		binPath = override
	}
	spec := protocol.ProviderDefaults(protocol.ProviderCodex)
	caps := protocol.Capabilities{
		Provider:           protocol.ProviderCodex,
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
		PermissionModes: []protocol.PermissionMode{
			protocol.PermReadOnly,
			protocol.PermAsk,
			protocol.PermWorkspaceWrite,
			protocol.PermAuto,
			protocol.PermFullAccess,
		},
		Streaming:       true,
		Steering:        true,
		ReasoningEffort: true,
	}
	if bin == "" {
		caps.Detail = "codex binary not found in PATH or CODEX_EXECUTABLE"
	}
	return caps
}

func (a *Adapter) Capabilities() protocol.Capabilities {
	bin := a.resolveBin()
	caps := a.StaticCapabilities()
	caps.Version = harness.ProbeBinaryVersion(bin)
	caps.UpdateAvailable = protocol.IsUpdateAvailable(caps.Version, caps.RecommendedVersion)
	if bin == "" {
		return caps
	}
	a.mu.RLock()
	hasCustomArgs := len(a.cfg.Args) > 0
	a.mu.RUnlock()
	if !hasCustomArgs {
		authRes := a.auth.Load(bin, probeCodexAuth)
		caps.AuthState = authRes.State
		caps.AuthLabel = authRes.Label
		caps.ModelCatalog = a.catalog.Load(bin, func(ctx context.Context, bin string) ([]protocol.ModelInfo, error) {
			return probeCodexModels(ctx, bin, nil, nil)
		})
	} else if ov, ok := a.auth.Override(); ok {
		caps.AuthState = ov.State
		caps.AuthLabel = ov.Label
	}
	return caps
}

// probeCodexModels queries the signed-in account's authoritative visible model catalog via
// `codex app-server --stdio` `model/list` (mirroring Zeron's Codex harness discovery).
func probeCodexModels(ctx context.Context, bin string, args []string, extraEnv []string) ([]protocol.ModelInfo, error) {
	if len(args) == 0 {
		args = []string{"app-server", "--stdio"}
	}
	cmd := exec.Command(bin, args...)
	cmd.Env = platform.SanitizedEnv(nil, extraEnv)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = harness.NewStderrTail(4096)
	mp, err := platform.StartManagedProcess(cmd)
	if err != nil {
		return nil, err
	}
	defer func() { _ = mp.Shutdown(1500 * time.Millisecond) }()

	rpc, _ := harness.NewStdioRPC(stdin, stdout)
	defer func() { _ = rpc.CloseStdin() }()

	if _, err := rpc.Request(ctx, "initialize", map[string]any{
		"clientInfo": map[string]any{
			"name":    "shoal",
			"title":   "Shoal",
			"version": "0.1.0",
		},
	}); err != nil {
		return nil, err
	}
	if err := rpc.Notify("initialized", map[string]any{}); err != nil {
		return nil, err
	}
	raw, err := rpc.Request(ctx, "model/list", map[string]any{"includeHidden": false})
	if err != nil {
		return nil, err
	}
	return parseModelListResult(raw)
}

func parseModelListResult(raw json.RawMessage) ([]protocol.ModelInfo, error) {
	var resp struct {
		Data []struct {
			ID                        string `json:"id"`
			Model                     string `json:"model"`
			DisplayName               string `json:"displayName"`
			Hidden                    bool   `json:"hidden"`
			IsDefault                 bool   `json:"isDefault"`
			DefaultReasoningEffort    string `json:"defaultReasoningEffort"`
			SupportedReasoningEfforts []struct {
				ReasoningEffort string `json:"reasoningEffort"`
			} `json:"supportedReasoningEfforts"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, err
	}
	var out []protocol.ModelInfo
	seen := make(map[string]bool)
	for _, item := range resp.Data {
		if item.Hidden {
			continue
		}
		id := strings.TrimSpace(item.ID)
		if id == "" {
			id = strings.TrimSpace(item.Model)
		}
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		var efforts []string
		for _, e := range item.SupportedReasoningEfforts {
			if ev := strings.TrimSpace(e.ReasoningEffort); ev != "" {
				efforts = append(efforts, ev)
			}
		}
		display := strings.TrimSpace(item.DisplayName)
		if display == "" {
			display = id
		}
		out = append(out, protocol.ModelInfo{
			ID:                       id,
			DisplayName:              display,
			IsDefault:                item.IsDefault,
			SupportedReasoningEffort: efforts,
			DefaultReasoningEffort:   strings.TrimSpace(item.DefaultReasoningEffort),
		})
	}
	return out, nil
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
	sessCtx, sessCancel := context.WithCancel(ctx)
	s := &session{
		proc:             mp,
		rpc:              rpc,
		stderr:           stderrTail,
		events:           make(chan harness.Event, 256),
		pendingApprovals: make(map[string]pendingApproval),
		completedItems:   make(map[string]struct{}),
		completedTurns:   make(map[string]struct{}),
		startedThinking:  make(map[string]bool),
		delegation:       opts.Delegation,
		sessionTools:     opts.SessionTools,
		permissionMode:   opts.PermissionMode,
		disableTools:     opts.DisableTools,
		activeModel:      strings.TrimSpace(opts.Model),
		resumed:          resumeThreadID != "",
		ctx:              sessCtx,
		cancel:           sessCancel,
	}
	if opts.DisableTools {
		s.delegation = nil
		s.sessionTools = nil
		s.permissionMode = protocol.PermReadOnly
	}

	initCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	initParams := map[string]any{
		"clientInfo": map[string]any{
			"name":    "shoal",
			"title":   "Shoal",
			"version": "0.1.0",
		},
	}
	if !opts.DisableTools && (opts.Delegation != nil || opts.SessionTools != nil) {
		initParams["capabilities"] = map[string]any{"experimentalApi": true}
	}
	initRaw, err := rpc.Request(initCtx, "initialize", initParams)
	if err != nil {
		_ = s.Close()
		return nil, s.wrapErr("codex initialize", err)
	}
	if err := rpc.Notify("initialized", nil); err != nil {
		_ = s.Close()
		return nil, s.wrapErr("codex initialized notify", err)
	}

	startParams := map[string]any{
		"approvalPolicy":    approvalPolicyFor(s.permissionMode),
		"approvalsReviewer": approvalsReviewerFor(s.permissionMode),
		"sandbox":           sandboxFor(s.permissionMode),
	}
	if opts.DisableTools {
		if err := checkCodexDisableToolsSupport(initRaw); err != nil {
			_ = s.Close()
			return nil, err
		}
		mcpDisable, err := readCodexMCPServersToDisable(initCtx, rpc)
		if err != nil {
			_ = s.Close()
			if protocol.IsAuthFailureError(err.Error()) || ctx.Err() != nil {
				return nil, s.wrapErr("codex config/read", err)
			}
			if isCodexIsolationConfigError(err) || strings.Contains(strings.ToLower(err.Error()), "-32601") || strings.Contains(strings.ToLower(err.Error()), "method not found") {
				return nil, fmt.Errorf("%w: %v", harness.ErrToolIsolationUnsupported, err)
			}
			return nil, s.wrapErr("codex config/read", err)
		}
		startParams["ephemeral"] = true
		startParams["config"] = codexDisabledToolsConfig(mcpDisable)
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
		if !opts.DisableTools {
			if dynTools := opts.Tools(); len(dynTools) > 0 {
				startParams["dynamicTools"] = dynTools
			}
		}
		threadRaw, err = rpc.Request(initCtx, "thread/start", startParams)
		if err != nil {
			_ = s.Close()
			if opts.DisableTools && !protocol.IsAuthFailureError(err.Error()) && ctx.Err() == nil && isCodexIsolationConfigError(err) {
				return nil, fmt.Errorf("%w: %v", harness.ErrToolIsolationUnsupported, err)
			}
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
	if opts.RewindCursor != "" {
		if tid != resumeThreadID || tid == "" || !canRevert(threadRaw, opts.RewindCursor) {
			_ = s.Close()
			return nil, fmt.Errorf("codex rewind thread changed")
		}
		raw, x := rpc.Request(initCtx, "thread/revert", map[string]any{"threadId": tid, "beforeTurnId": opts.RewindCursor})
		var reverted struct {
			Thread struct {
				ID string `json:"id"`
			} `json:"thread"`
		}
		if x != nil || json.Unmarshal(raw, &reverted) != nil || reverted.Thread.ID != tid {
			_ = s.Close()
			return nil, fmt.Errorf("codex rewind unavailable")
		}
	}
	s.threadID = tid

	go s.consumeLoop(incoming)
	s.emit(harness.Event{Kind: harness.EventSessionReady, ProviderSessionID: s.threadID})
	return s, nil
}

type pendingApproval struct {
	options protocol.ApprovalOptions
	rpcID   json.RawMessage
	method  string
	params  map[string]any
}

// A compacted suffix no longer has a reliable prompt boundary.
func canRevert(raw json.RawMessage, cursor string) bool {
	var loaded struct {
		Thread struct {
			Turns []struct {
				ID    string `json:"id"`
				Items []struct {
					Kind string `json:"type"`
				} `json:"items"`
			} `json:"turns"`
		} `json:"thread"`
	}
	if json.Unmarshal(raw, &loaded) != nil {
		return false
	}
	found := false
	for i, turn := range loaded.Thread.Turns {
		if turn.ID == cursor {
			if i == 0 {
				return false
			}
			found = true
		}
		if found {
			for _, item := range turn.Items {
				if item.Kind == "contextCompaction" {
					return false
				}
			}
		}
	}
	return found
}

type session struct {
	proc           *platform.ManagedProcess
	rpc            *harness.StdioRPC
	stderr         *harness.StderrTail
	threadID       string
	events         chan harness.Event
	nextCorrID     atomic.Int64
	delegation     *harness.DelegationTools
	sessionTools   *harness.SessionTools
	permissionMode protocol.PermissionMode
	disableTools   bool
	ctx            context.Context
	cancel         context.CancelFunc
	delegationWG   sync.WaitGroup

	mu                sync.Mutex
	activeTurnID      string
	activeModel       string
	resumed           bool
	hasBaselineTotal  bool
	turnStartTotal    codexRawUsage
	lastSeenTotal     codexRawUsage
	turnCalls         int
	turnAccumLast     protocol.TokenBreakdown
	turnActive        bool
	turnIDReady       chan struct{}
	questionIDs       sync.Map
	pendingApprovals  map[string]pendingApproval
	completedItems    map[string]struct{}
	completedTurns    map[string]struct{}
	startedThinking   map[string]bool
	compactedThisTurn bool
	retryAttempt      int
	nextCompactionSeq atomic.Int64
	closed            bool
}

func (s *session) signalTurnIDReadyLocked() {
	if s.turnIDReady != nil {
		close(s.turnIDReady)
		s.turnIDReady = nil
	}
}

func (s *session) ProviderSessionID() string    { return s.threadID }
func (s *session) Events() <-chan harness.Event { return s.events }

func (s *session) Prompt(ctx context.Context, input harness.PromptInput) error {
	blocks := []map[string]any{{"type": "text", "text": input.AgentText()}}
	for _, f := range input.Images {
		blocks = append(blocks, map[string]any{"type": "image", "url": "data:" + f.MIME + ";base64," + base64.StdEncoding.EncodeToString(f.Data)})
	}
	s.mu.Lock()
	s.signalTurnIDReadyLocked()
	s.turnActive = true
	s.activeTurnID = ""
	s.turnIDReady = make(chan struct{})
	if len(s.completedItems) > 512 {
		s.completedItems = make(map[string]struct{})
	}
	if len(s.completedTurns) > 512 {
		s.completedTurns = make(map[string]struct{})
	}
	s.startedThinking = make(map[string]bool)
	s.compactedThisTurn = false
	s.retryAttempt = 0
	if mdl := strings.TrimSpace(input.Model); mdl != "" {
		s.activeModel = mdl
	}
	s.turnStartTotal = s.lastSeenTotal
	s.turnCalls = 0
	s.turnAccumLast = protocol.TokenBreakdown{}
	s.mu.Unlock()

	turnParams := map[string]any{
		"threadId": s.threadID,
		"input":    blocks,
	}
	if mdl := strings.TrimSpace(input.Model); mdl != "" {
		turnParams["model"] = mdl
	}
	if eff := strings.ToLower(strings.TrimSpace(input.ReasoningEffort)); eff != "" {
		turnParams["effort"] = eff
	}
	raw, err := s.rpc.Request(ctx, "turn/start", turnParams)
	if err != nil {
		s.mu.Lock()
		s.turnActive = false
		s.signalTurnIDReadyLocked()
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
	if input.RecordCursor != nil && tid != "" {
		input.RecordCursor(tid)
	}
	s.mu.Lock()
	if tid != "" && s.activeTurnID == "" {
		s.activeTurnID = tid
	}
	s.signalTurnIDReadyLocked()
	s.mu.Unlock()
	return nil
}

func (s *session) Steer(ctx context.Context, input harness.PromptInput) (harness.SteerOutcome, error) {
	s.mu.Lock()
	active := s.turnActive && !s.closed
	expectedTurnID := s.activeTurnID
	ready := s.turnIDReady
	s.mu.Unlock()
	if !active {
		return harness.SteerPromptRequired, nil
	}
	// If turn/start is still initializing activeTurnID, wait for the turn/start
	// response or turn/started notification instead of polling.
	if expectedTurnID == "" && ready != nil {
		timer := time.NewTimer(200 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ready:
		case <-ctx.Done():
			return "", ctx.Err()
		case <-timer.C:
		}
		s.mu.Lock()
		active = s.turnActive && !s.closed
		expectedTurnID = s.activeTurnID
		s.mu.Unlock()
		if !active {
			return harness.SteerPromptRequired, nil
		}
	}
	if expectedTurnID == "" {
		// Turn ID did not arrive within the wait budget; let Engine map this to
		// ErrSteerUnavailable (if still active in store) or prompt_required (if idle).
		return harness.SteerPromptRequired, nil
	}

	var blocks []map[string]any
	if text := input.AgentText(); text != "" || len(input.Images) == 0 {
		blocks = append(blocks, map[string]any{"type": "text", "text": text})
	}
	for _, f := range input.Images {
		blocks = append(blocks, map[string]any{"type": "image", "url": "data:" + f.MIME + ";base64," + base64.StdEncoding.EncodeToString(f.Data)})
	}

	_, err := s.rpc.Request(ctx, "turn/steer", map[string]any{
		"threadId":       s.threadID,
		"expectedTurnId": expectedTurnID,
		"input":          blocks,
	})
	if err != nil {
		s.mu.Lock()
		stillSameTurn := s.turnActive && !s.closed && s.activeTurnID == expectedTurnID
		s.mu.Unlock()
		if !stillSameTurn || isCodexTurnEndedSteerErr(err) {
			return harness.SteerPromptRequired, nil
		}
		return "", s.wrapErr("codex turn/steer", err)
	}
	return harness.SteerInjected, nil
}

// isCodexTurnEndedSteerErr matches Codex app-server invalid-request (-32600)
// errors indicating the expected active turn already ended or changed
// (NotSubmittedReason::NoActiveTurn / ExpectedTurnMismatch).
func isCodexTurnEndedSteerErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	if !strings.Contains(msg, "-32600") {
		return false
	}
	return strings.Contains(msg, "no active turn") ||
		strings.Contains(msg, "expected active turn id")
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

func (s *session) RespondApproval(ctx context.Context, correlationID string, approve bool) error {
	return s.RespondScoped(ctx, correlationID, approve, protocol.ApprovalAnswer{})
}
func (s *session) RespondScoped(ctx context.Context, correlationID string, approve bool, answer protocol.ApprovalAnswer) error {
	s.mu.Lock()
	pa, ok := s.pendingApprovals[correlationID]
	if !ok || !pa.options.Allows(approve, answer) {
		s.mu.Unlock()
		return harness.ErrApprovalUnknown
	}
	delete(s.pendingApprovals, correlationID)
	s.mu.Unlock()

	decision, scope := "decline", "turn"
	if approve {
		decision = "accept"
		if answer.Scope == protocol.ScopeSession {
			decision, scope = "acceptForSession", protocol.ScopeSession
		}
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
		reply = map[string]any{"permissions": perms, "scope": scope}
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
	s.signalTurnIDReadyLocked()
	cancel := s.cancel
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	_ = s.rpc.CloseStdin()
	err := s.proc.Shutdown(1500 * time.Millisecond)
	s.delegationWG.Wait()
	return err
}

func (s *session) consumeLoop(incoming <-chan harness.IncomingMsg) {
	defer func() {
		if s.cancel != nil {
			s.cancel()
		}
		close(s.events)
	}()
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
			s.signalTurnIDReadyLocked()
			closed := s.closed
			s.mu.Unlock()
			if wasActive && !closed {
				detail := "codex app-server exited unexpectedly"
				if tail := s.stderr.Drain(s.proc.Done(), harness.DefaultStderrDrainTimeout); tail != "" {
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
	case "serverRequest/resolved":
		var resolved struct {
			ID json.RawMessage `json:"requestId"`
		}
		if json.Unmarshal(raw, &resolved) != nil || len(resolved.ID) == 0 {
			return
		}
		s.mu.Lock()
		var correlation string
		for key, p := range s.pendingApprovals {
			if string(p.rpcID) == string(resolved.ID) {
				correlation = key
				delete(s.pendingApprovals, key)
				break
			}
		}
		s.mu.Unlock()
		if correlation != "" {
			s.emit(harness.Event{Kind: harness.EventApprovalWithdrawn, Approval: &harness.ApprovalRequest{CorrelationID: correlation}})
		} else if _, ok := s.questionIDs.LoadAndDelete(string(resolved.ID)); ok {
			s.emit(harness.Event{Kind: harness.EventQuestionWithdrawn, ItemID: string(resolved.ID)})
		}
	case "thread/tokenUsage/updated":
		var report struct {
			TurnID string `json:"turnId"`
			Usage  struct {
				Last   codexRawUsage `json:"last"`
				Total  codexRawUsage `json:"total"`
				Window int64         `json:"modelContextWindow"`
			} `json:"tokenUsage"`
		}
		if json.Unmarshal(raw, &report) != nil {
			return
		}
		now := time.Now().UTC()
		ctxUsage := buildCodexContextUsage(report.Usage.Last, report.Usage.Window, now)
		lastNorm := normalizeCodexBreakdown(report.Usage.Last)

		s.mu.Lock()
		current := s.turnActive && s.activeTurnID != "" && s.activeTurnID == report.TurnID
		var turnUsage *protocol.TurnUsage
		if current {
			var turnNorm protocol.TokenBreakdown
			if report.Usage.Total.hasAny() {
				// On the first report of a resumed Codex thread, Total includes prior turns.
				// Recover the pre-turn baseline as (Total - Last) so only this turn's delta is billed.
				if s.resumed && !s.hasBaselineTotal && report.Usage.Total.Total != nil && report.Usage.Last.Total != nil && *report.Usage.Total.Total > *report.Usage.Last.Total {
					s.turnStartTotal = subtractCodexRaw(report.Usage.Total, report.Usage.Last)
				}
				s.hasBaselineTotal = true
				s.lastSeenTotal = report.Usage.Total
				turnNorm = normalizeCodexBreakdown(subtractCodexRaw(report.Usage.Total, s.turnStartTotal))
			} else if lastNorm.HasData() {
				s.turnAccumLast.Add(lastNorm)
				turnNorm = s.turnAccumLast.CloneValue()
			}
			if turnNorm.HasData() {
				s.turnCalls++
				tu := protocol.TurnUsage{
					Calls:  s.turnCalls,
					Tokens: turnNorm,
				}
				if s.activeModel != "" {
					tu.Models = []protocol.ModelUsage{{
						Model:  s.activeModel,
						Role:   "primary",
						Calls:  s.turnCalls,
						Tokens: turnNorm.CloneValue(),
					}}
				}
				turnUsage = &tu
			}
		} else if report.Usage.Total.hasAny() {
			s.hasBaselineTotal = true
			s.lastSeenTotal = report.Usage.Total
		}
		s.mu.Unlock()

		if current && ctxUsage.Valid() {
			s.emit(harness.Event{Kind: harness.EventContextUsage, Usage: ctxUsage, TurnUsage: turnUsage})
		} else if current && turnUsage != nil && turnUsage.HasData() {
			s.emit(harness.Event{Kind: harness.EventTurnUsage, TurnUsage: turnUsage})
		}
	case "turn/started":
		if tid := nestedTurnID(params); tid != "" {
			s.mu.Lock()
			s.activeTurnID = tid
			s.turnActive = true
			s.compactedThisTurn = false
			s.retryAttempt = 0
			s.signalTurnIDReadyLocked()
			s.mu.Unlock()
		}

	case "thread/compacted":
		s.mu.Lock()
		alreadyCompacted := s.compactedThisTurn
		if !alreadyCompacted {
			s.compactedThisTurn = true
		}
		turnID := s.activeTurnID
		s.mu.Unlock()
		if alreadyCompacted {
			return
		}
		cid := strField(params, "itemId", "item_id", "compactionId", "compaction_id")
		if cid == "" {
			if turnID != "" {
				cid = "codex-compact-" + turnID
			} else {
				cid = fmt.Sprintf("codex-compact-%d", s.nextCompactionSeq.Add(1))
			}
		}
		s.emit(harness.Event{
			Kind:   harness.EventCompactionCompleted,
			ItemID: cid,
			Compaction: &harness.CompactionInfo{
				CompactionID: cid,
				Status:       protocol.CompactionCompleted,
				Summary:      strField(params, "summary"),
				TokensBefore: int64Field(params, "tokensBefore", "tokens_before"),
				TokensAfter:  int64Field(params, "tokensAfter", "tokens_after", "estimatedTokensAfter"),
			},
		})

	case "turn/plan/updated":
		if plan, ok := extractCodexPlan(params); ok {
			s.emit(harness.Event{Kind: harness.EventPlanUpdated, Plan: &plan})
		}

	case "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
		itemID := strField(params, "itemId", "item_id")
		delta := strField(params, "delta", "textDelta")
		if delta == "" {
			return
		}
		s.mu.Lock()
		_, done := s.completedItems[itemID]
		if !done && itemID != "" {
			s.startedThinking[itemID] = true
		}
		s.mu.Unlock()
		if itemID != "" && done {
			return
		}
		s.clearRetry()
		s.emit(harness.Event{Kind: harness.EventThinkingDelta, ItemID: itemID, Text: delta})

	case "item/reasoning/summaryPartAdded":
		itemID := strField(params, "itemId", "item_id")
		if itemID == "" {
			return
		}
		s.mu.Lock()
		_, done := s.completedItems[itemID]
		hadPrior := s.startedThinking[itemID]
		s.mu.Unlock()
		if !done && hadPrior {
			s.emit(harness.Event{Kind: harness.EventThinkingDelta, ItemID: itemID, Text: "\n\n"})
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
		s.clearRetry()
		s.emit(harness.Event{Kind: harness.EventMessageDelta, ItemID: itemID, Text: delta})

	case "item/started", "item/completed":
		item, _ := params["item"].(map[string]any)
		if item == nil {
			return
		}
		phaseCompleted := method == "item/completed"
		itemID := strField(item, "id")
		itemType := strField(item, "type")
		s.clearRetry()
		switch itemType {
		case "contextCompaction", "context_compaction":
			cid := itemID
			if cid == "" {
				cid = fmt.Sprintf("codex-compact-%d", s.nextCompactionSeq.Add(1))
			}
			rawStatus := strings.ToLower(strings.TrimSpace(strField(item, "status")))
			errMsg := strField(item, "error", "errorMessage", "error_message")
			if errMsg == "" {
				if errObj, ok := item["error"].(map[string]any); ok {
					errMsg = strField(errObj, "message")
				}
			}
			summary := strField(item, "summary", "text")
			before := int64Field(item, "tokensBefore", "tokens_before")
			after := int64Field(item, "tokensAfter", "tokens_after", "estimatedTokensAfter")
			reason := strField(item, "reason")
			if !phaseCompleted {
				s.emit(harness.Event{
					Kind:   harness.EventCompactionStarted,
					ItemID: cid,
					Compaction: &harness.CompactionInfo{
						CompactionID: cid,
						Status:       protocol.CompactionRunning,
						Reason:       reason,
						TokensBefore: before,
					},
				})
				return
			}
			s.mu.Lock()
			s.compactedThisTurn = true
			s.mu.Unlock()
			status := protocol.CompactionCompleted
			switch rawStatus {
			case "failed", "error":
				status = protocol.CompactionFailed
			case "cancelled", "canceled", "aborted", "interrupted":
				status = protocol.CompactionCancelled
			default:
				if errMsg != "" {
					status = protocol.CompactionFailed
				}
			}
			s.emit(harness.Event{
				Kind:   harness.EventCompactionCompleted,
				ItemID: cid,
				Compaction: &harness.CompactionInfo{
					CompactionID: cid,
					Status:       status,
					Reason:       reason,
					Summary:      summary,
					TokensBefore: before,
					TokensAfter:  after,
					Error:        errMsg,
				},
			})
		case "reasoning":
			if phaseCompleted {
				var hadPrior bool
				if itemID != "" {
					s.mu.Lock()
					s.completedItems[itemID] = struct{}{}
					hadPrior = s.startedThinking[itemID]
					s.mu.Unlock()
				}
				txt := extractCodexReasoningText(item)
				if txt != "" || hadPrior {
					s.emit(harness.Event{
						Kind:   harness.EventThinkingCompleted,
						ItemID: itemID,
						Text:   txt,
					})
				}
			}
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
			var exitCode *int
			if phaseCompleted {
				kind = harness.EventToolCompleted
				exitCode = intField(item, "exitCode", "exit_code")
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
					ExitCode:   exitCode,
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
		case "todoList", "todo_list":
			if plan, ok := extractCodexTodoList(item); ok {
				s.emit(harness.Event{Kind: harness.EventPlanUpdated, Plan: &plan})
			}

		case "mcpToolCall", "mcp_tool_call", "dynamicToolCall":
			toolName := strField(item, "tool", "name")
			if toolName == "" {
				toolName = "MCP"
			}
			status := mapCodexToolStatus(strField(item, "status"), phaseCompleted)
			summary := strField(item, "server")
			category := "tool"
			var detail []string
			if itemType == "dynamicToolCall" {
				if success, ok := item["success"].(bool); ok && !success {
					status = "failed"
				}
				content, _ := item["contentItems"].([]any)
				for _, part := range content {
					block, _ := part.(map[string]any)
					if text := strField(block, "text"); text != "" {
						detail = append(detail, text)
					}
				}
				if summary == "" {
					if argsMap, ok := item["arguments"].(map[string]any); ok {
						summary = strField(argsMap, "query", "session_id", "project", "provider")
					}
				}
				if harness.IsSessionTool(toolName) {
					category = "Sessions"
				} else if toolName == "shoal_subagents_start" || toolName == "shoal_subagents_start_many" {
					category = "Delegation"
				}
			}
			out, truncated := harness.CapOutput(strings.Join(detail, "\n"), harness.DefaultOutputCap)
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
					Category:   category,
					Title:      toolName,
					Summary:    summary,
					Output:     out, Truncated: truncated,
					Status: status,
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
		s.retryAttempt = 0
		s.compactedThisTurn = false
		s.signalTurnIDReadyLocked()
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
			s.mu.Lock()
			s.retryAttempt++
			attempt := s.retryAttempt
			s.mu.Unlock()

			msg := extractCodexErrorMessage(params)
			var maxAttempts int
			if v := intField(params, "maxAttempts", "max_attempts"); v != nil && *v > 0 {
				maxAttempts = *v
			}
			var delayMS int64
			if v := int64Field(params, "delayMs", "delay_ms", "retryAfterMs", "retry_after_ms"); v != nil && *v > 0 {
				delayMS = *v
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
			return
		}
		msg := extractCodexErrorMessage(params)
		if msg == "" {
			msg = "codex error"
		}
		s.mu.Lock()
		s.turnActive = false
		s.retryAttempt = 0
		s.signalTurnIDReadyLocked()
		s.mu.Unlock()
		s.emit(harness.Event{Kind: harness.EventTurnFailed, Error: msg})
	}
}

func (s *session) handleRequest(id json.RawMessage, method string, raw json.RawMessage) {
	var params map[string]any
	_ = json.Unmarshal(raw, &params)

	switch method {
	case "item/tool/requestUserInput":
		if s.disableTools {
			_ = s.rpc.Respond(id, map[string]any{"answers": map[string]any{}})
			return
		}
		if tid := strField(params, "threadId", "thread_id"); tid != "" && s.threadID != "" && tid != s.threadID {
			_ = s.rpc.Respond(id, map[string]any{"answers": map[string]any{}})
			return
		}
		s.questionIDs.Store(string(id), struct{}{})
		event := harness.QuestionEvent(raw, func(q protocol.UserQuestion) error {
			if _, pending := s.questionIDs.LoadAndDelete(string(id)); !pending {
				return nil
			}
			return s.rpc.Respond(id, map[string]any{"answers": harness.AnswerValues(q)})
		})
		event.Question.CorrelationID = string(id)
		s.emit(event)
	case "item/tool/call":
		if s.disableTools {
			_ = s.rpc.RespondError(id, -32601, "tools are disabled for this session")
			return
		}
		s.mu.Lock()
		if !s.closed {
			s.delegationWG.Add(1)
			go func() {
				defer s.delegationWG.Done()
				s.handleDynamicToolCall(id, raw)
			}()
		}
		s.mu.Unlock()
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval", "item/permissions/requestApproval":
		if s.disableTools {
			switch method {
			case "item/permissions/requestApproval":
				_ = s.rpc.Respond(id, map[string]any{"permissions": map[string]any{}, "scope": "turn"})
			default:
				_ = s.rpc.Respond(id, map[string]any{"decision": "decline"})
			}
			return
		}
		if s.permissionMode == protocol.PermReadOnly {
			switch method {
			case "item/fileChange/requestApproval":
				_ = s.rpc.Respond(id, map[string]any{"decision": "decline"})
				return
			case "item/permissions/requestApproval":
				_ = s.rpc.Respond(id, map[string]any{"permissions": map[string]any{}, "scope": "turn"})
				return
			}
		}
		options := codexOptions(method, params)
		corrID := fmt.Sprintf("codex-apr-%d", s.nextCorrID.Add(1))
		s.mu.Lock()
		s.pendingApprovals[corrID] = pendingApproval{
			options: options,
			rpcID:   id,
			method:  method,
			params:  params,
		}
		s.mu.Unlock()

		toolName := "Command"
		cmdStr := strField(params, "command")
		risk := strField(params, "risk")
		if method == "item/fileChange/requestApproval" {
			toolName = "File edit"
			if cmdStr == "" {
				cmdStr = firstChangePath(params)
			}
			if risk == "" {
				risk = "medium"
			}
		} else if method == "item/permissions/requestApproval" {
			toolName = "Permissions"
		}
		reason := strField(params, "reason")
		s.emit(harness.Event{
			Kind: harness.EventApprovalRequested,
			Approval: &harness.ApprovalRequest{
				ApprovalOptions: options,
				CorrelationID:   corrID,
				ToolName:        toolName,
				Command:         cmdStr,
				Reason:          reason,
				Risk:            risk,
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
		if ev.Kind == harness.EventTurnCompleted || ev.Kind == harness.EventTurnFailed || ev.Kind == harness.EventTurnCancelled || ev.Kind == harness.EventQuestionWithdrawn || ev.Kind == harness.EventQuestionRequested || ev.Kind == harness.EventApprovalRequested || ev.Kind == harness.EventApprovalWithdrawn {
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

// approvalPolicyFor, approvalsReviewerFor, and sandboxFor map Shoal permission modes
// to Codex App Server parameters aligned with T3 Code's codexRuntimeModeTurnDefaults.
func approvalPolicyFor(mode protocol.PermissionMode) string {
	switch mode {
	case protocol.PermFullAccess:
		return "never"
	case protocol.PermWorkspaceWrite, protocol.PermAuto:
		return "on-request"
	default:
		// PermAsk ("Supervised") and PermReadOnly ask before untrusted commands.
		return "untrusted"
	}
}

func approvalsReviewerFor(mode protocol.PermissionMode) string {
	if mode == protocol.PermAuto {
		return "auto_review"
	}
	return "user"
}

func sandboxFor(mode protocol.PermissionMode) string {
	switch mode {
	case protocol.PermFullAccess:
		return "danger-full-access"
	case protocol.PermWorkspaceWrite, protocol.PermAuto:
		return "workspace-write"
	default:
		// PermAsk and PermReadOnly keep the workspace sandbox read-only by default.
		return "read-only"
	}
}

// minCodexToolIsolationVersion is the minimum Codex CLI version known to support
// disabling all built-in model tools (including experimental_request_user_input,
// update_plan, multi_agent, goals, and model_catalog_lookup) via thread/start config.
const minCodexToolIsolationVersion = "0.177.0"

func checkCodexDisableToolsSupport(initRaw json.RawMessage) error {
	var resp struct {
		UserAgent string `json:"userAgent"`
	}
	if json.Unmarshal(initRaw, &resp) != nil || strings.TrimSpace(resp.UserAgent) == "" {
		return nil
	}
	// userAgent typically starts with "<client>/<semver> (...)" (e.g. "shoal/0.180.0 (...)").
	first := strings.Fields(resp.UserAgent)[0]
	if _, ver, ok := strings.Cut(first, "/"); ok {
		if cmp, valid := protocol.CompareSemver(ver, minCodexToolIsolationVersion); valid && cmp < 0 {
			return fmt.Errorf("%w: codex %s is older than %s", harness.ErrToolIsolationUnsupported, ver, minCodexToolIsolationVersion)
		}
	}
	return nil
}

// isCodexIsolationConfigError reports whether an error from config/read or
// thread/start indicates that this Codex runtime rejected the tool-isolation
// configuration itself (as opposed to model unavailability, auth, or transient
// startup errors that should remain retryable/fallback-eligible).
func isCodexIsolationConfigError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, marker := range []string{
		"failed to load configuration",
		"unknown field",
		"unknown variant",
		"unknown feature",
		"unrecognized feature",
		"invalid config",
		"experimental_request_user_input",
		"update_plan",
		"mcp_servers",
		"web_search",
		"shell_tool",
		"unified_exec",
		"model_catalog_lookup",
		"defer_goal_tools",
		"in_app_",
		"tools.",
		"features.",
	} {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
}

// readCodexMCPServersToDisable reads any configured MCP servers from the running
// app-server so thread/start can explicitly set enabled=false for each one (Codex
// deep-merges config.mcp_servers rather than replacing user-configured entries).
func readCodexMCPServersToDisable(ctx context.Context, rpc *harness.StdioRPC) (map[string]any, error) {
	raw, err := rpc.Request(ctx, "config/read", map[string]any{"includeLayers": false})
	if err != nil {
		return nil, err
	}
	var resp struct {
		Config struct {
			MCPServers map[string]any `json:"mcp_servers"`
		} `json:"config"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, err
	}
	out := make(map[string]any, len(resp.Config.MCPServers))
	for name := range resp.Config.MCPServers {
		out[name] = map[string]any{"enabled": false}
	}
	return out, nil
}

func codexDisabledToolsConfig(mcpDisable map[string]any) map[string]any {
	if mcpDisable == nil {
		mcpDisable = map[string]any{}
	}
	return map[string]any{
		"web_search":  "disabled",
		"mcp_servers": mcpDisable,
		"tools": map[string]any{
			"experimental_request_user_input": map[string]any{"enabled": false},
			"update_plan":                     map[string]any{"enabled": false},
		},
		"features": map[string]any{
			"apps":                    false,
			"browser_use":             false,
			"computer_use":            false,
			"defer_goal_tools":        false,
			"goals":                   false,
			"hooks":                   false,
			"image_generation":        false,
			"in_app_browser":          false,
			"in_app_chat":             false,
			"in_app_dictation":        false,
			"in_app_local_automation": false,
			"in_app_updates":          false,
			"in_app_voice":            false,
			"model_catalog_lookup":    false,
			"multi_agent":             false,
			"plugins":                 false,
			"shell_tool":              false,
			"sleep_tool":              false,
			"tool_suggest":            false,
			"unified_exec":            false,
			"view_image":              false,
		},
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

func extractCodexPlan(params map[string]any) (protocol.Plan, bool) {
	if params == nil {
		return protocol.Plan{}, false
	}
	var rawSteps []any
	var found bool
	for _, key := range []string{"plan", "steps", "items", "todos"} {
		if list, ok := params[key].([]any); ok {
			rawSteps = list
			found = true
			break
		}
	}
	if !found {
		return protocol.Plan{}, false
	}
	plan := protocol.Plan{
		Explanation: strings.TrimSpace(strField(params, "explanation")),
		Steps:       normalizeCodexSteps(rawSteps),
	}
	return plan, true
}

func extractCodexTodoList(item map[string]any) (protocol.Plan, bool) {
	if item == nil {
		return protocol.Plan{}, false
	}
	var rawSteps []any
	var found bool
	for _, key := range []string{"items", "todos", "steps", "plan"} {
		if list, ok := item[key].([]any); ok {
			rawSteps = list
			found = true
			break
		}
	}
	if !found {
		return protocol.Plan{}, false
	}
	return protocol.Plan{
		Explanation: strings.TrimSpace(strField(item, "explanation", "title")),
		Steps:       normalizeCodexSteps(rawSteps),
	}, true
}

func normalizeCodexSteps(raw []any) []protocol.PlanStep {
	steps := make([]protocol.PlanStep, 0, len(raw))
	for _, el := range raw {
		m, ok := el.(map[string]any)
		if !ok {
			continue
		}
		label := strings.TrimSpace(strField(m, "step", "text", "content", "title"))
		if label == "" {
			continue
		}
		status := protocol.PlanStepPending
		if rawStatus := strField(m, "status", "state"); rawStatus != "" {
			status = protocol.NormalizePlanStepStatus(rawStatus)
		} else if completed, ok := m["completed"].(bool); ok && completed {
			status = protocol.PlanStepCompleted
		}
		steps = append(steps, protocol.PlanStep{Step: label, Status: status})
	}
	return steps
}

func extractCodexReasoningText(item map[string]any) string {
	joinList := func(key string) string {
		raw, ok := item[key].([]any)
		if !ok || len(raw) == 0 {
			return ""
		}
		var parts []string
		for _, el := range raw {
			switch v := el.(type) {
			case string:
				if t := strings.TrimSpace(v); t != "" {
					parts = append(parts, t)
				}
			case map[string]any:
				if t := strings.TrimSpace(strField(v, "text", "summary")); t != "" {
					parts = append(parts, t)
				}
			}
		}
		return strings.Join(parts, "\n\n")
	}
	if s := joinList("summary"); s != "" {
		return s
	}
	if s := joinList("content"); s != "" {
		return s
	}
	return strings.TrimSpace(strField(item, "text", "summary"))
}

func strField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

func intField(m map[string]any, keys ...string) *int {
	for _, k := range keys {
		switch v := m[k].(type) {
		case float64:
			if !math.IsNaN(v) && !math.IsInf(v, 0) && v == math.Trunc(v) {
				n := int(v)
				return &n
			}
		case int:
			n := v
			return &n
		case int64:
			n := int(v)
			return &n
		}
	}
	return nil
}

func int64Field(m map[string]any, keys ...string) *int64 {
	for _, k := range keys {
		switch v := m[k].(type) {
		case float64:
			if !math.IsNaN(v) && !math.IsInf(v, 0) && v == math.Trunc(v) {
				n := int64(v)
				return &n
			}
		case int:
			n := int64(v)
			return &n
		case int64:
			n := v
			return &n
		}
	}
	return nil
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

func extractCodexErrorMessage(params map[string]any) string {
	var parts []string
	if errObj, ok := params["error"].(map[string]any); ok {
		if m := strField(errObj, "message"); m != "" {
			parts = append(parts, m)
		}
		if d := strField(errObj, "additionalDetails", "additional_details"); d != "" && d != strings.Join(parts, "") {
			parts = append(parts, d)
		}
	}
	if len(parts) == 0 {
		if m := strField(params, "message"); m != "" {
			parts = append(parts, m)
		}
		if d := strField(params, "additionalDetails", "additional_details"); d != "" && d != strings.Join(parts, "") {
			parts = append(parts, d)
		}
	}
	return strings.TrimSpace(strings.Join(parts, " — "))
}

func cloneMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (s *session) Commands(ctx context.Context, root string) ([]protocol.Completion, error) {
	params := map[string]any{}
	if root := strings.TrimSpace(root); root != "" {
		params["cwds"] = []string{root}
	}
	raw, err := s.rpc.Request(ctx, "skills/list", params)
	if err != nil {
		return nil, err
	}
	var result struct {
		Data []struct {
			Skills []struct {
				Name, Description string
				Enabled           bool
			}
		}
	}
	if err = json.Unmarshal(raw, &result); err != nil {
		return nil, err
	}
	var out []protocol.Completion
	for _, group := range result.Data {
		for _, skill := range group.Skills {
			if skill.Enabled {
				out = append(out, protocol.Completion{Value: skill.Name, Detail: skill.Description, Skill: true})
			}
		}
	}
	return out, nil
}

func codexOptions(method string, p map[string]any) protocol.ApprovalOptions {
	details, _ := json.MarshalIndent(p, "", "  ")
	o := protocol.ApprovalOptions{Agent: "Codex", Details: string(details), CanNote: true}
	o.Turn = method == "item/permissions/requestApproval"
	risk := strField(p, "risk")
	if method != "item/commandExecution/requestApproval" {
		o.Session = (o.Turn || method == "item/fileChange/requestApproval") && protocol.ApprovalRisk("", strField(p, "command"), risk) != protocol.RiskDestructive
		return o
	}
	// Command approvals need explicit support on this request.
	choices, ok := p["availableDecisions"].([]any)
	if !ok {
		return o
	}
	o.NoOnce = true
	for _, choice := range choices {
		switch choice {
		case "accept":
			o.NoOnce = false
		case "acceptForSession":
			o.Session = true
		}
	}
	cmd := strings.TrimSpace(strField(p, "command"))
	kind := strField(p, "kind")
	o.Session = o.Session && (kind == "" || kind == "command") && cmd != "" &&
		p["additionalPermissions"] == nil && p["networkApprovalContext"] == nil &&
		protocol.ApprovalRisk("command", cmd, risk) != protocol.RiskDestructive
	return o
}
