package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/storage"
	"github.com/google/uuid"
)

type streamCheckpoint struct {
	lastAt    time.Time
	lastBytes int
}

type streamDeltaPayload struct {
	Delta string `json:"delta"`
}

type liveSession struct {
	mu               sync.Mutex
	sessionID        string
	providerSess     harness.Session
	provider         protocol.Provider
	permissionMode   protocol.PermissionMode
	projectTrust     protocol.ProjectTrust
	cwd              string
	done             chan struct{}
	activeTurnID     string
	usageModel       string
	definitions      *protocol.DefinitionsEstimate
	msgItemIDs       map[string]string
	msgBuffers       map[string]*strings.Builder
	msgCheckpoints   map[string]streamCheckpoint
	msgCompleted     map[string]bool
	thinkItemIDs     map[string]string
	thinkBuffers     map[string]*strings.Builder
	thinkCheckpoints map[string]streamCheckpoint
	thinkStartedAt   map[string]time.Time
	thinkCompleted   map[string]bool
	toolItemIDs      map[string]string
	compactions      map[string]*activeCompaction
	gitSnapshots     map[string]gitBeforeSnapshot
	lastGitState     map[string]gitRepoBaseline
	approvalCorr     map[string]string // approvalID -> provider correlationID
	cancelRequested  bool
}

type wakeRetryState struct {
	count     int
	nextRetry time.Time
	exhausted bool
}

// StartTurn persists the accepted turn + user message atomically (honoring request_id idempotency),
// broadcasts the committed events, and starts execution on the Engine's lifecycle context so client
// disconnection never aborts an accepted turn.
func (e *Engine) StartTurn(_ context.Context, clientID string, params protocol.TurnStartParams) (protocol.TurnStartResult, error) {
	if err := protocol.ValidateAttachments(params.Input.Attachments); err != nil {
		return protocol.TurnStartResult{}, err
	}
	if strings.TrimSpace(params.Input.Text) == "" && len(params.Input.Attachments) == 0 {
		return protocol.TurnStartResult{}, fmt.Errorf("turn input text is empty")
	}
	// Admission covers staging, the accepted transaction and the directory registration, so
	// Close can wait for a request that already committed instead of leaking its files.
	e.admitMu.Lock()
	if e.closing {
		e.admitMu.Unlock()
		return protocol.TurnStartResult{}, errors.New("engine is shutting down")
	}
	e.admitWG.Add(1)
	e.admitMu.Unlock()
	defer e.admitWG.Done()
	sess, err := e.store.GetSession(params.SessionID)
	if err != nil {
		return protocol.TurnStartResult{}, err
	}
	if sess.WorkspaceID != "" {
		if _, err := e.store.GetWorkspace(sess.WorkspaceID); err != nil {
			if errors.Is(err, storage.ErrNotFound) {
				return protocol.TurnStartResult{}, ErrWorkspaceRemoved
			}
			return protocol.TurnStartResult{}, err
		}
	}
	provider := sess.Provider
	if params.Provider != "" {
		provider = params.Provider
	}
	if e.adapters[provider] == nil {
		return protocol.TurnStartResult{}, fmt.Errorf("%w: %s", ErrProviderUnavailable, provider)
	}
	effectivePerm := sess.PermissionMode
	if params.PermissionMode != "" {
		effectivePerm = params.PermissionMode
	} else if provider != sess.Provider && sess.ParentSessionID == "" {
		effectivePerm = protocol.PermAsk
	}
	if err := e.validatePermission(provider, effectivePerm); err != nil {
		return protocol.TurnStartResult{}, err
	}
	if sess.ParentSessionID != "" && !sess.PermissionMode.AllowsChild(effectivePerm) {
		return protocol.TurnStartResult{}, storage.ErrDelegationPermission
	}

	// Prepare private files before accepting the turn so an I/O error keeps the draft intact.
	dir, fileNote, err := stageFiles(params.Input.Attachments)
	if err != nil {
		return protocol.TurnStartResult{}, err
	}
	res, title, events, dup, err := e.store.StartUserTurn(clientID, params)
	if err != nil || dup {
		removeAttachmentDir(dir)
	}
	if err != nil {
		return protocol.TurnStartResult{}, err
	}
	if dup {
		return res, nil
	}
	e.clearWakeFailures(params.SessionID)
	prompt := harness.PromptInput{Text: params.Input.Text, Model: params.Model, ReasoningEffort: params.ReasoningEffort}
	e.pubMu.Lock()
	if dir != "" {
		e.attachmentDirs[res.Turn.ID] = append(e.attachmentDirs[res.Turn.ID], dir)
	}
	if title != "" {
		e.pendingTitles[res.Turn.ID] = title
		prompt.RequestTitle = supportsSessionTools(provider)
	}
	e.pubMu.Unlock()
	if supportsSessionTools(provider) {
		prompt.Text += githubLinksPrompt(sess.GitHub)
	}
	if sideNote := e.sideParentSessionPrompt(sess, provider); sideNote != "" {
		prompt.Text += sideNote
	}
	e.populatePromptAttachments(&prompt, params.SessionID, provider, params.Input, fileNote)
	e.launchTurn(res, events, prompt)
	return res, nil
}

func (e *Engine) populatePromptAttachments(prompt *harness.PromptInput, sessionID string, provider protocol.Provider, input protocol.TurnInput, fileNote string) {
	if refNote := e.referencedSessionsPrompt(sessionID, provider, input.Text); refNote != "" {
		prompt.Text += refNote
	}
	for _, f := range input.Attachments {
		if strings.HasPrefix(f.MIME, "image/") {
			prompt.Images = append(prompt.Images, f)
		}
	}
	prompt.Text += fileNote
}

// SteerTurn injects follow-up user input into a session's active turn without
// cancelling in-flight provider work.
//
// Outcome semantics:
//   - outcome="injected": provider accepted the steer and the user message was
//     persisted under the turn.
//   - outcome="prompt_required": the store confirmed the session has no active
//     turn (ActiveTurnID == ""), so callers may immediately fall back to
//     turn.start with the same request_id.
//   - ErrSteerUnavailable: the store still has an active turn, but the turn
//     cannot accept a mid-turn steer right now (for example, while the provider
//     subprocess is still initializing or the turn is already cancelling);
//     callers can fall back to cancel-and-resend.
//   - ErrSteerUnsupported: the session's provider does not support steering.
//
// Note on idempotency: LookupSteerDedup is a pre-check before calling the
// provider RPC; at-most-once provider injection relies on caller single-flighting
// per session (e.g. the UI's isSteering guard), while AppendSteerMessageTx
// enforces storage and event deduplication.
func (e *Engine) SteerTurn(ctx context.Context, clientID string, params protocol.TurnSteerParams) (protocol.TurnSteerResult, error) {
	if err := protocol.ValidateAttachments(params.Input.Attachments); err != nil {
		return protocol.TurnSteerResult{}, err
	}
	if strings.TrimSpace(params.Input.Text) == "" && len(params.Input.Attachments) == 0 {
		return protocol.TurnSteerResult{}, fmt.Errorf("%w: turn input text is empty", storage.ErrInvalidInput)
	}
	e.admitMu.Lock()
	if e.closing {
		e.admitMu.Unlock()
		return protocol.TurnSteerResult{}, errors.New("engine is shutting down")
	}
	e.admitWG.Add(1)
	e.admitMu.Unlock()
	defer e.admitWG.Done()

	// Pre-check dedup before invoking the provider RPC (at-most-once provider
	// injection relies on caller single-flighting per session).
	if res, dup, err := e.store.LookupSteerDedup(clientID, params); err != nil {
		return protocol.TurnSteerResult{}, err
	} else if dup {
		return res, nil
	}

	sess, err := e.store.GetSession(params.SessionID)
	if err != nil {
		return protocol.TurnSteerResult{}, err
	}
	if sess.ActiveTurnID == "" {
		return protocol.TurnSteerResult{Outcome: protocol.SteerOutcomePromptRequired}, nil
	}

	e.liveMu.Lock()
	ls := e.live[params.SessionID]
	e.liveMu.Unlock()
	if ls == nil {
		if latest, gerr := e.store.GetSession(params.SessionID); gerr == nil && latest.ActiveTurnID == "" {
			return protocol.TurnSteerResult{Outcome: protocol.SteerOutcomePromptRequired}, nil
		}
		if ad := e.adapters[sess.Provider]; ad == nil || !ad.Capabilities().Steering {
			return protocol.TurnSteerResult{}, fmt.Errorf("%w: %s", ErrSteerUnsupported, sess.Provider)
		}
		return protocol.TurnSteerResult{}, fmt.Errorf("%w: provider runtime is still initializing", ErrSteerUnavailable)
	}

	ls.mu.Lock()
	activeTurnID := ls.activeTurnID
	ps := ls.providerSess
	cancelRequested := ls.cancelRequested
	provider := ls.provider
	ls.mu.Unlock()

	if activeTurnID == "" || ps == nil || cancelRequested {
		if latest, gerr := e.store.GetSession(params.SessionID); gerr == nil && latest.ActiveTurnID == "" {
			return protocol.TurnSteerResult{Outcome: protocol.SteerOutcomePromptRequired}, nil
		}
		return protocol.TurnSteerResult{}, ErrSteerUnavailable
	}
	steerable, ok := ps.(harness.SteerableSession)
	if !ok {
		return protocol.TurnSteerResult{}, fmt.Errorf("%w: %s", ErrSteerUnsupported, provider)
	}

	dir, fileNote, err := stageFiles(params.Input.Attachments)
	if err != nil {
		return protocol.TurnSteerResult{}, err
	}
	prompt := harness.PromptInput{
		TurnID: activeTurnID,
		Text:   params.Input.Text,
	}
	e.populatePromptAttachments(&prompt, params.SessionID, provider, params.Input, fileNote)

	outcome, err := steerable.Steer(ctx, prompt)
	if err != nil {
		removeAttachmentDir(dir)
		return protocol.TurnSteerResult{}, err
	}
	if outcome != harness.SteerInjected {
		removeAttachmentDir(dir)
		if latest, gerr := e.store.GetSession(params.SessionID); gerr == nil && latest.ActiveTurnID == "" {
			return protocol.TurnSteerResult{Outcome: protocol.SteerOutcomePromptRequired}, nil
		}
		return protocol.TurnSteerResult{}, ErrSteerUnavailable
	}

	// Provider already accepted the steer; pass activeTurnID so the message is
	// persisted under that turn even if the turn completed before this tx ran,
	// preventing prompt_required -> turn.start duplicate delivery.
	res, ev, dup, err := e.store.AppendSteerMessageTx(clientID, params, activeTurnID)
	if err != nil || dup || res.Outcome != protocol.SteerOutcomeInjected {
		removeAttachmentDir(dir)
	}
	if err != nil {
		return protocol.TurnSteerResult{}, err
	}
	if dup {
		return res, nil
	}
	if res.Outcome == protocol.SteerOutcomeInjected {
		if dir != "" {
			if latest, gerr := e.store.GetSession(params.SessionID); gerr == nil && latest.ActiveTurnID != res.TurnID {
				removeAttachmentDir(dir)
			} else {
				e.pubMu.Lock()
				e.attachmentDirs[res.TurnID] = append(e.attachmentDirs[res.TurnID], dir)
				e.pubMu.Unlock()
			}
		}
		e.publish(ev)
	}
	return res, nil
}

func (e *Engine) launchTurn(res protocol.TurnStartResult, events []protocol.SessionEvent, prompt harness.PromptInput) {
	for _, ev := range events {
		e.publish(ev)
	}

	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		e.executeTurn(res.Turn.SessionID, res.Turn.ID, prompt)
	}()
}

// CancelTurn requests cancellation of a session's active turn. Records early cancellation even
// before the provider subprocess finishes initializing, and arms a bounded watchdog so a wedged
// provider cannot leave the turn permanently stuck.
func (e *Engine) CancelTurn(ctx context.Context, sessionID, turnID string) (protocol.TurnCancelResult, error) {
	sess, err := e.store.GetSession(sessionID)
	if err != nil {
		return protocol.TurnCancelResult{}, err
	}
	if sess.ActiveTurnID == "" && !sess.WaitingForSubagents {
		return protocol.TurnCancelResult{}, ErrNoActiveTurn
	}
	if turnID != "" && turnID != sess.ActiveTurnID {
		return protocol.TurnCancelResult{}, storage.ErrNotFound
	}
	targetTurnID := sess.ActiveTurnID
	if sess.ParentSessionID == "" {
		stopped, err := e.store.StopSubagentsTx(sessionID, turnID)
		if err != nil {
			return protocol.TurnCancelResult{}, err
		}
		sess = stopped.Parent
		targetTurnID = sess.ActiveTurnID
		if stopped.Event.SessionID != "" {
			e.publish(stopped.Event)
		}
		e.clearWakeFailures(sessionID)
		defer func() {
			if len(stopped.ChildIDs) == 0 {
				return
			}
			childCtx, cancel := context.WithTimeout(e.baseCtx, 8*time.Second)
			defer cancel()
			var wg sync.WaitGroup
			for _, childID := range stopped.ChildIDs {
				wg.Add(1)
				go func(id string) {
					defer wg.Done()
					if _, err := e.CancelTurn(childCtx, id, ""); err != nil && !errors.Is(err, ErrNoActiveTurn) && !errors.Is(err, storage.ErrNotFound) {
						slog.Error("stop subagent", "error", err)
					}
				}(childID)
			}
			wg.Wait()
		}()
	}
	if targetTurnID == "" {
		return protocol.TurnCancelResult{State: protocol.TurnCancelled}, nil
	}

	e.liveMu.Lock()
	e.cancelPending[targetTurnID] = true
	cancelTurn := e.turnCancels[targetTurnID]
	ls := e.live[sessionID]
	e.liveMu.Unlock()
	e.cancelQuestions(targetTurnID)
	if cancelTurn != nil {
		cancelTurn()
	}

	if ls != nil {
		ls.mu.Lock()
		var ps harness.Session
		if ls.activeTurnID == targetTurnID {
			ls.cancelRequested = true
			ps = ls.providerSess
		}
		ls.mu.Unlock()
		if ps != nil {
			// Arm watchdog BEFORE forwarding Cancel so a blocked stdin pipe still escalates cleanly.
			e.armCancelWatchdog(ls, targetTurnID, ps)
			cancelCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			_ = ps.Cancel(cancelCtx)
		}
	}
	return protocol.TurnCancelResult{
		TurnID: targetTurnID,
		State:  sess.ActiveTurnState,
	}, nil
}

// DismissInterruptedNotice persists dismissal of an interrupted-turn notice and publishes
// the resulting item-scoped EventSessionUpdated event(s) to live subscribers.
func (e *Engine) DismissInterruptedNotice(_ context.Context, sessionID, itemID string) error {
	events, err := e.store.DismissInterruptedNotice(sessionID, itemID)
	if err != nil {
		return err
	}
	for _, ev := range events {
		e.publish(ev)
	}
	return nil
}

func (e *Engine) armCancelWatchdog(ls *liveSession, turnID string, ps harness.Session) {
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		timer := time.NewTimer(e.cancelGrace)
		defer timer.Stop()
		select {
		case <-e.baseCtx.Done():
			return
		case <-timer.C:
		}
		ls.mu.Lock()
		stillStuck := ls.activeTurnID == turnID && ls.cancelRequested
		ls.mu.Unlock()
		if stillStuck {
			// Escalate: terminate wedged provider so consumeProviderEvents EOF finalizes turn as cancelled.
			_ = ps.Close()
		}
	}()
}

// RespondApproval commits a single-winner approval decision in SQLite (with optional request_id
// idempotency), broadcasts approval.resolved, and forwards the decision to the live provider session.
func (e *Engine) RespondApproval(ctx context.Context, clientID string, params protocol.ApprovalRespondParams) (protocol.Approval, error) {
	ap, ev, dup, err := e.store.ResolveApprovalTx(clientID, params.RequestID, params.SessionID, params.ApprovalID, params.Approve, params.ApprovalAnswer)
	if err != nil {
		return protocol.Approval{}, err
	}
	if dup {
		return ap, nil
	}
	e.publish(ev)
	e.publishSubagentApproval(ap.TurnID)

	e.liveMu.Lock()
	ls := e.live[params.SessionID]
	e.liveMu.Unlock()

	if ls != nil {
		ls.mu.Lock()
		ps := ls.providerSess
		corrID := ls.approvalCorr[ap.ID]
		delete(ls.approvalCorr, ap.ID)
		ls.mu.Unlock()
		if ps != nil && corrID != "" {
			if scoped, ok := ps.(harness.ScopedResponder); ok {
				err = scoped.RespondScoped(ctx, corrID, params.Approve, ap.ApprovalAnswer)
			} else if ap.ApprovalAnswer == (protocol.ApprovalAnswer{}) {
				err = ps.RespondApproval(ctx, corrID, params.Approve)
			} else {
				err = harness.ErrApprovalUnknown
			}
		} else {
			err = harness.ErrApprovalUnknown
		}
	} else {
		err = harness.ErrApprovalUnknown
	}
	if ap.Note != "" {
		if err == nil && !ap.NativeNote {
			if ap.Agent == "Codex" {
				var result protocol.TurnSteerResult
				result, err = e.SteerTurn(ctx, clientID, protocol.TurnSteerParams{SessionID: ap.SessionID, RequestID: "note-" + ap.ID, Input: protocol.TurnInput{Text: ap.Note}})
				if errors.Is(err, ErrSteerUnsupported) || errors.Is(err, ErrSteerUnavailable) {
					err = nil
				}
				if err == nil && result.Outcome == protocol.SteerOutcomeInjected {
					return ap, e.recordDelivery(ap, nil)
				}
			}
			if err == nil {
				return ap, e.queueApprovalNote(ap)
			}
		}
		return ap, e.recordDelivery(ap, err)
	}
	if err != nil {
		return ap, fmt.Errorf("approval persisted but provider delivery failed: %w", err)
	}
	return ap, nil
}

func (e *Engine) recordDelivery(ap protocol.Approval, deliveryErr error) error {
	ap.Delivery = "sent"
	if deliveryErr != nil {
		ap.Delivery = "failed"
	}
	raw, err := json.Marshal(ap)
	if err != nil {
		return err
	}
	ev, err := e.store.UpsertItemAndEventTx(protocol.Item{ID: "item-" + ap.ID, SessionID: ap.SessionID, TurnID: ap.TurnID, Kind: protocol.ItemApproval, Status: string(ap.Status), Payload: raw}, protocol.EventApprovalResolved, raw)
	if err == nil {
		e.publish(ev)
	}
	return errors.Join(deliveryErr, err)
}

// Serialize registration with turn completion. A provider can finish before RespondScoped returns.
func (e *Engine) queueApprovalNote(ap protocol.Approval) error {
	e.noteMu.Lock()
	state, err := e.store.ApprovalTurnState(ap)
	if err == nil && !state.IsTerminal() {
		if e.approvalNotes == nil {
			e.approvalNotes = make(map[string][]protocol.Approval)
		}
		e.approvalNotes[ap.TurnID] = append(e.approvalNotes[ap.TurnID], ap)
		e.noteMu.Unlock()
		return nil
	}
	e.noteMu.Unlock()
	if err != nil {
		return e.recordDelivery(ap, err)
	}
	if state != protocol.TurnCompleted {
		return e.recordDelivery(ap, context.Canceled)
	}
	return e.sendApprovalNotes([]protocol.Approval{ap})
}

func (e *Engine) sendApprovalNotes(notes []protocol.Approval) error {
	var texts []string
	for _, ap := range notes {
		texts = append(texts, ap.Note)
	}
	_, err := e.StartTurn(context.Background(), "approval", protocol.TurnStartParams{SessionID: notes[0].SessionID, RequestID: "note-" + notes[0].ID, Input: protocol.TurnInput{Text: strings.Join(texts, "\n")}})
	var result error
	for _, ap := range notes {
		result = errors.Join(result, e.recordDelivery(ap, err))
	}
	return result
}

func (e *Engine) consumeCancelPending(turnID string) bool {
	e.liveMu.Lock()
	cancelled := e.cancelPending[turnID]
	delete(e.cancelPending, turnID)
	e.liveMu.Unlock()
	return cancelled
}

func (e *Engine) clearCancelPending(turnID string) {
	e.liveMu.Lock()
	delete(e.cancelPending, turnID)
	e.liveMu.Unlock()
}

func (e *Engine) executeTurn(sessionID, turnID string, prompt harness.PromptInput) {
	text := prompt.Text
	if e.consumeCancelPending(turnID) {
		e.finishTurnByID(sessionID, turnID, protocol.TurnCancelled, "", protocol.EventTurnCancelled)
		return
	}

	sess, err := e.store.GetSession(sessionID)
	if err != nil {
		return
	}
	if err := e.validatePermission(sess.Provider, sess.PermissionMode); err != nil {
		e.failTurn(nil, sessionID, turnID, err.Error())
		return
	}
	cwd := sess.CWD
	unpinWorktree := func() {}
	defer func() { unpinWorktree() }()
	if sess.WorkspaceID != "" {
		ws, err := e.store.GetWorkspace(sess.WorkspaceID)
		if err != nil {
			if errors.Is(err, storage.ErrNotFound) {
				e.failTurn(nil, sessionID, turnID, ErrWorkspaceRemoved.Error())
				return
			}
			e.failTurn(nil, sessionID, turnID, "workspace lookup failed: "+err.Error())
			return
		}
		if cwd == "" {
			cwd = ws.RootPath
		} else if cwd != ws.RootPath {
			unpinWorktree = e.pinWorktreePath(cwd)
			wtCtx, cancelWT := context.WithTimeout(e.baseCtx, 30*time.Second)
			e.liveMu.Lock()
			cancelled := e.cancelPending[turnID]
			if !cancelled {
				e.turnCancels[turnID] = cancelWT
			}
			e.liveMu.Unlock()
			if cancelled {
				cancelWT()
				e.consumeCancelPending(turnID)
				e.finishTurnByID(sessionID, turnID, protocol.TurnCancelled, "", protocol.EventTurnCancelled)
				return
			}
			wtErr := e.ensureManagedWorktreeReady(wtCtx, ws.RootPath, sess)
			e.liveMu.Lock()
			delete(e.turnCancels, turnID)
			e.liveMu.Unlock()
			cancelWT()
			if wtErr != nil {
				if e.consumeCancelPending(turnID) || wtCtx.Err() == context.Canceled {
					e.finishTurnByID(sessionID, turnID, protocol.TurnCancelled, "", protocol.EventTurnCancelled)
					return
				}
				e.failTurn(nil, sessionID, turnID, wtErr.Error())
				return
			}
			if setupErr := e.waitForWorktreeSetup(sessionID, turnID); setupErr != nil {
				if e.consumeCancelPending(turnID) || errors.Is(setupErr, context.Canceled) {
					e.finishTurnByID(sessionID, turnID, protocol.TurnCancelled, "", protocol.EventTurnCancelled)
					return
				}
				e.failTurn(nil, sessionID, turnID, setupErr.Error())
				return
			}
		}
	} else {
		// Genuine no-project session: ensure its scratch directory exists on disk.
		if cwd == "" {
			dir, err := e.ensureSessionScratchDir(sessionID)
			if err != nil {
				e.failTurn(nil, sessionID, turnID, "prepare scratch directory: "+err.Error())
				return
			}
			cwd = dir
			sess.CWD = dir
		} else if err := e.ensureExistingScratchDir(cwd); err != nil {
			e.failTurn(nil, sessionID, turnID, "prepare scratch directory: "+err.Error())
			return
		}
	}

	if sess.WorkspaceID != "" {
		snapCtx, cancelSnap := context.WithCancel(e.baseCtx)
		e.liveMu.Lock()
		cancelled := e.cancelPending[turnID]
		if !cancelled {
			e.turnCancels[turnID] = cancelSnap
		}
		e.liveMu.Unlock()
		if cancelled {
			cancelSnap()
			e.consumeCancelPending(turnID)
			e.finishTurnByID(sessionID, turnID, protocol.TurnCancelled, "", protocol.EventTurnCancelled)
			return
		}
		if err := e.captureTurnTree(snapCtx, sess.ID, cwd, turnID); err != nil && snapCtx.Err() == nil {
			slog.Warn("Git turn snapshot unavailable")
		}
		e.liveMu.Lock()
		delete(e.turnCancels, turnID)
		e.liveMu.Unlock()
		cancelSnap()
	}
	if e.baseCtx.Err() != nil {
		return
	}
	if e.consumeCancelPending(turnID) {
		e.finishTurnByID(sessionID, turnID, protocol.TurnCancelled, "", protocol.EventTurnCancelled)
		return
	}
	ls, err := e.ensureLiveSession(sess, cwd)
	if err != nil {
		if e.consumeCancelPending(turnID) {
			e.finishTurnByID(sessionID, turnID, protocol.TurnCancelled, "", protocol.EventTurnCancelled)
			return
		}
		e.failTurn(nil, sessionID, turnID, err.Error())
		return
	}
	_, seenOrder, err := e.store.ProviderThread(sessionID, sess.Provider)
	if err == nil {
		text, err = e.handoffPrompt(sess, turnID, cwd, text, seenOrder)
	}
	if err != nil {
		e.failTurn(nil, sessionID, turnID, fmt.Sprintf("prepare conversation context: %v", err))
		return
	}

	// Check again in case CancelTurn arrived while the provider subprocess was initializing.
	if e.consumeCancelPending(turnID) {
		e.finishTurn(ls, turnID, protocol.TurnCancelled, "", protocol.EventTurnCancelled)
		return
	}

	defs := estimateSessionDefinitions(cwd, sess.Provider)
	ls.mu.Lock()
	ls.activeTurnID = turnID
	ls.usageModel = sess.Model
	ls.definitions = defs
	ls.cancelRequested = false
	ls.msgItemIDs = make(map[string]string)
	ls.msgBuffers = make(map[string]*strings.Builder)
	ls.msgCheckpoints = make(map[string]streamCheckpoint)
	ls.msgCompleted = make(map[string]bool)
	ls.thinkItemIDs = make(map[string]string)
	ls.thinkBuffers = make(map[string]*strings.Builder)
	ls.thinkCheckpoints = make(map[string]streamCheckpoint)
	ls.thinkStartedAt = make(map[string]time.Time)
	ls.thinkCompleted = make(map[string]bool)
	ls.toolItemIDs = make(map[string]string)
	ls.compactions = make(map[string]*activeCompaction)
	ls.gitSnapshots = make(map[string]gitBeforeSnapshot)
	ps := ls.providerSess
	ls.mu.Unlock()
	e.seedGitBaseline(ls)

	if ev, err := e.store.TransitionTurnTx(sessionID, turnID, protocol.TurnRunning, "", protocol.EventTurnStarted); err == nil {
		e.publish(ev)
	}

	prompt.TurnID = turnID
	prompt.Text = text
	prompt.RecordCursor = func(cursor string) {
		if x := e.store.RecordTurnCursor(turnID, ps.ProviderSessionID(), cursor, seenOrder); x != nil {
			slog.Warn("Could not save native rewind position", "error", x)
		}
	}
	if err := ps.Prompt(e.baseCtx, prompt); err != nil {
		if e.isWakeTurn(turnID) {
			_ = e.store.ReleaseSubagentDelivery(turnID)
		}
		e.failTurn(ls, sessionID, turnID, err.Error())
		// Close provider subprocess so consumeProviderEvents exits cleanly (no orphan or Close() hang).
		_ = ps.Close()
		return
	}

	// If CancelTurn arrived concurrently during synchronous Prompt admission, forward Cancel now.
	if e.consumeCancelPending(turnID) {
		ls.mu.Lock()
		if ls.activeTurnID == turnID {
			ls.cancelRequested = true
		}
		ls.mu.Unlock()
		e.armCancelWatchdog(ls, turnID, ps)
		cancelCtx, cancel := context.WithTimeout(e.baseCtx, 5*time.Second)
		_ = ps.Cancel(cancelCtx)
		cancel()
	}
}

func (e *Engine) ensureLiveSession(sess protocol.Session, cwd string) (*liveSession, error) {
	trust, err := e.sessionProjectTrust(sess)
	if err != nil {
		return nil, err
	}
	e.liveMu.Lock()
	existing := e.live[sess.ID]
	e.liveMu.Unlock()
	if existing != nil {
		if existing.provider == sess.Provider && existing.permissionMode == sess.PermissionMode && existing.cwd == cwd && existing.projectTrust == trust {
			return existing, nil
		}
		if err := existing.providerSess.Close(); err != nil {
			return nil, fmt.Errorf("stop previous Agent runtime: %w", err)
		}
		select {
		case <-existing.done:
		case <-e.baseCtx.Done():
			return nil, e.baseCtx.Err()
		case <-time.After(5 * time.Second):
			return nil, fmt.Errorf("previous Agent runtime did not stop")
		}
	}

	ad, ok := e.adapters[sess.Provider]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrProviderUnavailable, sess.Provider)
	}

	startOpts := harness.StartOptions{
		CWD:            cwd,
		Model:          sess.Model,
		PermissionMode: sess.PermissionMode,
		ProjectTrust:   trust,
		SessionTools:   e.sessionTools(sess.ID),
	}
	if sess.ParentSessionID == "" {
		startOpts.Delegation = e.delegationTools(sess.ID)
	}
	var (
		ps             harness.Session
		resumeFallback string
		fresh          bool
	)
	nativeID, _, err := e.store.ProviderThread(sess.ID, sess.Provider)
	if err != nil {
		return nil, err
	}
	cut, err := e.store.NativeCut(sess.ActiveTurnID, sess.Provider)
	if err != nil {
		return nil, err
	}
	if cut.Cursor != "" {
		nativeID = cut.Thread
	}
	if nativeID != "" && harness.SupportsResume(ad) {
		resumeOpts := startOpts
		resumeOpts.RewindCursor = cut.Cursor
		ps, err = ad.Resume(e.baseCtx, harness.ResumeOptions{
			StartOptions:      resumeOpts,
			ProviderSessionID: nativeID,
		})
		if err != nil {
			resumeFallback = err.Error()
			fresh = true
			ps, err = ad.Start(e.baseCtx, startOpts)
		}
	} else {
		fresh = true
		ps, err = ad.Start(e.baseCtx, startOpts)
	}
	if err != nil {
		return nil, err
	}

	if cut.Cursor != "" && !fresh {
		if err := e.store.RecordCutThread(sess.ID, sess.Provider, ps.ProviderSessionID(), cut.Seen); err != nil {
			_ = ps.Close()
			return nil, err
		}
		e.publishProviderSession(sess.ID)
	} else if pid := ps.ProviderSessionID(); fresh || (pid != "" && pid != nativeID) {
		if err := e.store.RecordProviderThread(sess.ID, sess.Provider, pid, fresh); err != nil {
			_ = ps.Close()
			return nil, fmt.Errorf("record Agent thread: %w", err)
		}
		if pid != "" {
			e.publishProviderSession(sess.ID)
		}
	} else if nativeID != "" {
		// Switching back to a previously used provider (A -> B -> A) clears the client's
		// cached ProviderSessionID on turn.accepted; republish so the resumed ID syncs live.
		e.publishProviderSession(sess.ID)
	}

	if fresh && sess.Usage.Valid() {
		reset, err := e.store.RecordContextUsage(sess.ID, sess.ActiveTurnID, sess.Model, protocol.ContextUsage{})
		if err != nil {
			_ = ps.Close()
			return nil, fmt.Errorf("reset context usage: %w", err)
		}
		e.publish(reset)
	}
	if resumeFallback != "" {
		// Explicitly inform clients whenever provider resume failed and a fresh context started.
		noticePayload, _ := json.Marshal(protocol.NoticePayload{
			Title:  "Started fresh provider session",
			Detail: "Previous provider session could not be resumed: " + resumeFallback,
		})
		if ev, nerr := e.store.UpsertItemAndEventTx(protocol.Item{
			ID:        "item-" + uuid.NewString()[:8],
			SessionID: sess.ID,
			Kind:      protocol.ItemStatusNotice,
			Status:    "info",
			Payload:   noticePayload,
		}, protocol.EventSessionUpdated, nil); nerr == nil {
			e.publish(ev)
		}
	}

	ls := &liveSession{
		sessionID:        sess.ID,
		providerSess:     ps,
		provider:         sess.Provider,
		permissionMode:   sess.PermissionMode,
		projectTrust:     trust,
		cwd:              cwd,
		done:             make(chan struct{}),
		msgItemIDs:       make(map[string]string),
		msgBuffers:       make(map[string]*strings.Builder),
		msgCheckpoints:   make(map[string]streamCheckpoint),
		msgCompleted:     make(map[string]bool),
		thinkItemIDs:     make(map[string]string),
		thinkBuffers:     make(map[string]*strings.Builder),
		thinkCheckpoints: make(map[string]streamCheckpoint),
		thinkStartedAt:   make(map[string]time.Time),
		thinkCompleted:   make(map[string]bool),
		toolItemIDs:      make(map[string]string),
		compactions:      make(map[string]*activeCompaction),
		gitSnapshots:     make(map[string]gitBeforeSnapshot),
		approvalCorr:     make(map[string]string),
	}

	e.liveMu.Lock()
	// Close snapshots the registry under this same lock after cancelling baseCtx.
	if err := e.baseCtx.Err(); err != nil {
		e.liveMu.Unlock()
		_ = ps.Close()
		return nil, err
	}
	if existing, ok := e.live[sess.ID]; ok {
		e.liveMu.Unlock()
		_ = ps.Close()
		return existing, nil
	}
	e.live[sess.ID] = ls
	e.liveMu.Unlock()

	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		e.consumeProviderEvents(ls, ps)
	}()
	return ls, nil
}

func (e *Engine) publishProviderSession(sessionID string) {
	sess, err := e.store.GetSession(sessionID)
	if err != nil {
		return
	}
	sess = e.withBranch(sess)
	if raw, err := json.Marshal(sess); err == nil {
		e.publishHost(protocol.SessionEvent{
			Kind:      protocol.EventSessionSummary,
			SessionID: sess.ID,
			Seq:       sess.LastSeq,
			Payload:   raw,
			Timestamp: time.Now().UTC(),
		})
	}
}

func (e *Engine) consumeProviderEvents(ls *liveSession, ps harness.Session) {
	defer close(ls.done)
	defer e.dropLiveSession(ls.sessionID, ls)

	evCh := ps.Events()
	var (
		pendingEv harness.Event
		hasNext   bool
		streamEOF bool
	)
	for !streamEOF {
		var ev harness.Event
		if hasNext {
			ev = pendingEv
			hasNext = false
		} else {
			var ok bool
			ev, ok = <-evCh
			if !ok {
				break
			}
		}

		ls.mu.Lock()
		turnID := ls.activeTurnID
		model := ls.usageModel
		defs := ls.definitions
		ls.mu.Unlock()

		switch ev.Kind {
		case harness.EventSessionReady:
			if ev.ProviderSessionID != "" {
				if err := e.store.RecordProviderThread(ls.sessionID, ls.provider, ev.ProviderSessionID, false); err != nil {
					if turnID != "" {
						e.failTurn(ls, ls.sessionID, turnID, fmt.Sprintf("record Agent thread: %v", err))
					}
				} else {
					e.publishProviderSession(ls.sessionID)
				}
			}

		case harness.EventSessionTitle:
			if turnID != "" {
				title := []rune(strings.Join(strings.FieldsFunc(ev.Text, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " "))
				if len(title) == 0 {
					continue
				}
				if _, err := e.applySuggestedTitle(ls.sessionID, string(title[:min(len(title), 64)])); err != nil {
					slog.Error("save session title", "error", err)
				}
			}
		case harness.EventContextUsage:
			if ev.UsageTurnID != "" {
				turnID = ev.UsageTurnID
			}
			if turnID != "" && ev.Usage.Valid() {
				usage := enrichContextUsage(ev.Usage, defs, time.Now().UTC())
				committed, err := e.store.RecordContextUsage(ls.sessionID, turnID, model, usage)
				if err != nil && !errors.Is(err, storage.ErrNotFound) {
					slog.Error("save context usage", "error", err)
				} else if err == nil {
					e.publish(committed)
				}
			}
			if turnID != "" && ev.TurnUsage != nil && ev.TurnUsage.HasData() {
				e.recordTurnUsage(ls.sessionID, turnID, model, *ev.TurnUsage)
			}

		case harness.EventTurnUsage:
			if ev.UsageTurnID != "" {
				turnID = ev.UsageTurnID
			}
			if turnID != "" && ev.TurnUsage != nil && ev.TurnUsage.HasData() {
				e.recordTurnUsage(ls.sessionID, turnID, model, *ev.TurnUsage)
			}

		case harness.EventPlanUpdated:
			if ev.Plan == nil {
				continue
			}
			if err := e.recordPlanUpdate(ls.sessionID, turnID, *ev.Plan); err != nil && !errors.Is(err, storage.ErrNotFound) {
				slog.Error("save plan update", "error", err)
			}

		case harness.EventCompactionStarted, harness.EventCompactionUpdated, harness.EventCompactionCompleted:
			e.clearModelRetry(ls.sessionID, turnID)
			e.handleCompactionEvent(ls, turnID, ev)

		case harness.EventModelRetry:
			if turnID == "" || ev.Retry == nil {
				continue
			}
			e.setModelRetry(ls.sessionID, turnID, ev.Retry)

		case harness.EventModelRetryCleared:
			e.clearModelRetry(ls.sessionID, turnID)

		case harness.EventThinkingDelta:
			if turnID == "" || ev.Text == "" {
				continue
			}
			e.clearModelRetry(ls.sessionID, turnID)
			key := ev.ItemID
			if key == "" {
				key = turnID + "-think"
			}
			chunks := []string{ev.Text}
			batchBytes := len(ev.Text)
			maxBatchBytes := e.streamCheckpointBytes
			if maxBatchBytes <= 0 {
				maxBatchBytes = defaultStreamCheckpointBytes
			}
			for batchBytes < maxBatchBytes && len(chunks) < 256 {
				select {
				case next, ok := <-evCh:
					if !ok {
						streamEOF = true
						goto flushThinkBatch
					}
					nextKey := next.ItemID
					if nextKey == "" {
						nextKey = turnID + "-think"
					}
					if next.Kind == harness.EventThinkingDelta && nextKey == key && next.Text != "" {
						chunks = append(chunks, next.Text)
						batchBytes += len(next.Text)
						continue
					}
					pendingEv = next
					hasNext = true
					goto flushThinkBatch
				default:
					goto flushThinkBatch
				}
			}
		flushThinkBatch:
			ls.mu.Lock()
			if ls.thinkCompleted[key] {
				ls.mu.Unlock()
				continue
			}
			itemID, ok := ls.thinkItemIDs[key]
			firstDelta := !ok
			if !ok {
				itemID = "item-" + uuid.NewString()[:8]
				ls.thinkItemIDs[key] = itemID
				ls.thinkStartedAt[key] = time.Now()
			}
			buf := ls.thinkBuffers[key]
			if buf == nil {
				buf = &strings.Builder{}
				ls.thinkBuffers[key] = buf
			}
			for _, chunk := range chunks {
				buf.WriteString(chunk)
			}
			now := time.Now()
			cp := ls.thinkCheckpoints[key]
			shouldCheckpoint := e.shouldCheckpointStream(firstDelta, buf.Len(), cp, now)
			var fullText string
			if shouldCheckpoint {
				fullText = buf.String()
				ls.thinkCheckpoints[key] = streamCheckpoint{lastAt: now, lastBytes: buf.Len()}
			}
			ls.mu.Unlock()

			var checkpointItem *protocol.Item
			if shouldCheckpoint {
				payload, _ := json.Marshal(protocol.MessagePayload{Text: fullText})
				checkpointItem = &protocol.Item{
					ID:        itemID,
					SessionID: ls.sessionID,
					TurnID:    turnID,
					Kind:      protocol.ItemThinking,
					Status:    "streaming",
					Payload:   payload,
				}
			}
			batch := make([]storage.PendingEvent, len(chunks))
			for i, chunk := range chunks {
				deltaPayload, _ := json.Marshal(streamDeltaPayload{Delta: chunk})
				batch[i] = storage.PendingEvent{
					SessionID: ls.sessionID,
					TurnID:    turnID,
					ItemID:    itemID,
					Kind:      protocol.EventThinkingDelta,
					Payload:   deltaPayload,
				}
			}
			if committed, err := e.store.PersistStreamingBatchTx(checkpointItem, batch); err == nil {
				for _, cev := range committed {
					e.publish(cev)
				}
			}

		case harness.EventThinkingCompleted:
			if turnID == "" {
				continue
			}
			key := ev.ItemID
			if key == "" {
				key = turnID + "-think"
			}
			ls.mu.Lock()
			if ls.thinkCompleted[key] {
				ls.mu.Unlock()
				continue
			}
			itemID, ok := ls.thinkItemIDs[key]
			if !ok {
				itemID = "item-" + uuid.NewString()[:8]
				ls.thinkItemIDs[key] = itemID
			}
			finalText := ev.Text
			if finalText == "" {
				if buf, ok := ls.thinkBuffers[key]; ok && buf != nil {
					finalText = buf.String()
				}
			}
			var durMS int64
			if st, ok := ls.thinkStartedAt[key]; ok && !st.IsZero() {
				durMS = time.Since(st).Milliseconds()
			}
			ls.thinkCompleted[key] = true
			ls.mu.Unlock()

			payload, _ := json.Marshal(protocol.MessagePayload{Text: finalText, DurationMS: durMS})
			if committed, err := e.store.UpsertItemAndEventTx(protocol.Item{
				ID:        itemID,
				SessionID: ls.sessionID,
				TurnID:    turnID,
				Kind:      protocol.ItemThinking,
				Status:    "completed",
				Payload:   payload,
			}, protocol.EventThinkingCompleted, nil); err == nil {
				e.publish(committed)
			}

		case harness.EventMessageDelta:
			if turnID == "" || ev.Text == "" {
				continue
			}
			e.clearModelRetry(ls.sessionID, turnID)
			key := ev.ItemID
			if key == "" {
				key = turnID + "-msg"
			}
			chunks := []string{ev.Text}
			batchBytes := len(ev.Text)
			maxBatchBytes := e.streamCheckpointBytes
			if maxBatchBytes <= 0 {
				maxBatchBytes = defaultStreamCheckpointBytes
			}
			for batchBytes < maxBatchBytes && len(chunks) < 256 {
				select {
				case next, ok := <-evCh:
					if !ok {
						streamEOF = true
						goto flushMsgBatch
					}
					nextKey := next.ItemID
					if nextKey == "" {
						nextKey = turnID + "-msg"
					}
					if next.Kind == harness.EventMessageDelta && nextKey == key && next.Text != "" {
						chunks = append(chunks, next.Text)
						batchBytes += len(next.Text)
						continue
					}
					pendingEv = next
					hasNext = true
					goto flushMsgBatch
				default:
					goto flushMsgBatch
				}
			}
		flushMsgBatch:
			ls.mu.Lock()
			if ls.msgCompleted[key] {
				ls.mu.Unlock()
				continue
			}
			itemID, ok := ls.msgItemIDs[key]
			firstDelta := !ok
			if !ok {
				itemID = "item-" + uuid.NewString()[:8]
				ls.msgItemIDs[key] = itemID
			}
			buf := ls.msgBuffers[key]
			if buf == nil {
				buf = &strings.Builder{}
				ls.msgBuffers[key] = buf
			}
			for _, chunk := range chunks {
				buf.WriteString(chunk)
			}
			now := time.Now()
			cp := ls.msgCheckpoints[key]
			shouldCheckpoint := e.shouldCheckpointStream(firstDelta, buf.Len(), cp, now)
			var fullText string
			if shouldCheckpoint {
				fullText = buf.String()
				ls.msgCheckpoints[key] = streamCheckpoint{lastAt: now, lastBytes: buf.Len()}
			}
			ls.mu.Unlock()

			var checkpointItem *protocol.Item
			if shouldCheckpoint {
				payload, _ := json.Marshal(protocol.MessagePayload{Text: fullText})
				checkpointItem = &protocol.Item{
					ID:        itemID,
					SessionID: ls.sessionID,
					TurnID:    turnID,
					Kind:      protocol.ItemAssistantMessage,
					Status:    "streaming",
					Payload:   payload,
				}
			}
			batch := make([]storage.PendingEvent, len(chunks))
			for i, chunk := range chunks {
				deltaPayload, _ := json.Marshal(streamDeltaPayload{Delta: chunk})
				batch[i] = storage.PendingEvent{
					SessionID: ls.sessionID,
					TurnID:    turnID,
					ItemID:    itemID,
					Kind:      protocol.EventMessageDelta,
					Payload:   deltaPayload,
				}
			}
			if committed, err := e.store.PersistStreamingBatchTx(checkpointItem, batch); err == nil {
				for _, cev := range committed {
					e.publish(cev)
				}
			}

		case harness.EventMessageCompleted:
			if turnID == "" {
				continue
			}
			key := ev.ItemID
			if key == "" {
				key = turnID + "-msg"
			}
			ls.mu.Lock()
			if ls.msgCompleted[key] {
				ls.mu.Unlock()
				continue
			}
			itemID, ok := ls.msgItemIDs[key]
			if !ok {
				itemID = "item-" + uuid.NewString()[:8]
				ls.msgItemIDs[key] = itemID
			}
			finalText := ev.Text
			if finalText == "" {
				if buf, ok := ls.msgBuffers[key]; ok && buf != nil {
					finalText = buf.String()
				}
			}
			ls.msgCompleted[key] = true
			ls.mu.Unlock()

			payload, _ := json.Marshal(protocol.MessagePayload{Text: finalText})
			if committed, err := e.store.UpsertItemAndEventTx(protocol.Item{
				ID:        itemID,
				SessionID: ls.sessionID,
				TurnID:    turnID,
				Kind:      protocol.ItemAssistantMessage,
				Status:    "completed",
				Payload:   payload,
			}, protocol.EventMessageCompleted, nil); err == nil {
				e.publish(committed)
			}

		case harness.EventToolStarted, harness.EventToolUpdated, harness.EventToolCompleted:
			if turnID == "" || ev.Tool == nil || ev.Tool.Name == "shoal_suggest_title" {
				continue
			}
			if ev.Kind == harness.EventToolStarted {
				e.clearModelRetry(ls.sessionID, turnID)
			}
			key := ev.Tool.ToolCallID
			if key == "" {
				key = ev.ItemID
			}
			if key == "" {
				key = uuid.NewString()[:8]
			}
			if ev.Kind == harness.EventToolStarted {
				e.onToolStartedForGitEvents(ls, key, ev.Tool)
			}
			ls.mu.Lock()
			itemID, ok := ls.toolItemIDs[key]
			if !ok {
				itemID = "item-" + uuid.NewString()[:8]
				ls.toolItemIDs[key] = itemID
			}
			ls.mu.Unlock()

			tp := protocol.ToolPayload{
				AddedLines: ev.Tool.AddedLines,
				ExitCode:   ev.Tool.ExitCode,
				ToolCallID: ev.Tool.ToolCallID,
				Name:       ev.Tool.Name,
				Category:   ev.Tool.Category,
				Title:      ev.Tool.Title,
				Summary:    ev.Tool.Summary,
				Command:    ev.Tool.Command,
				FilePath:   ev.Tool.FilePath,
				Output:     ev.Tool.Output,
				Truncated:  ev.Tool.Truncated,
				Status:     ev.Tool.Status,
			}
			payload, _ := json.Marshal(tp)
			evKind := protocol.EventToolUpdated
			if ev.Kind == harness.EventToolStarted {
				evKind = protocol.EventToolStarted
			} else if ev.Kind == harness.EventToolCompleted {
				evKind = protocol.EventToolFinished
			}
			if committed, err := e.store.UpsertItemAndEventTx(protocol.Item{
				ID:        itemID,
				SessionID: ls.sessionID,
				TurnID:    turnID,
				Kind:      protocol.ItemToolCall,
				Status:    tp.Status,
				Payload:   payload,
			}, evKind, nil); err == nil {
				e.publish(committed)
			}
			if ev.Kind == harness.EventToolCompleted {
				e.onToolCompletedForGitEvents(ls, turnID, key, ev.Tool)
			}

		case harness.EventQuestionWithdrawn:
			e.withdrawQuestion(ls.sessionID, turnID, ev.ItemID)
		case harness.EventQuestionRequested:
			e.askQuestion(ls.sessionID, turnID, ev.Question)
		case harness.EventApprovalWithdrawn:
			if ev.Approval == nil || turnID == "" {
				continue
			}
			ls.mu.Lock()
			id := ""
			for key, corr := range ls.approvalCorr {
				if corr == ev.Approval.CorrelationID {
					id = key
					break
				}
			}
			ls.mu.Unlock()
			if id == "" {
				continue
			}
			events, err := e.store.WithdrawApprovalTx(ls.sessionID, turnID, id)
			if err != nil {
				slog.Error("withdraw approval", "error", err)
				continue
			}
			if len(events) > 0 {
				ls.mu.Lock()
				delete(ls.approvalCorr, id)
				ls.mu.Unlock()
				for _, event := range events {
					e.publish(event)
				}
				e.publishSubagentApproval(turnID)
			}
		case harness.EventApprovalRequested:
			if turnID == "" || ev.Approval == nil {
				continue
			}
			ap, committed, err := e.store.CreateApprovalTx(protocol.Approval{
				ApprovalOptions:     ev.Approval.ApprovalOptions,
				SessionID:           ls.sessionID,
				TurnID:              turnID,
				ProviderCorrelation: ev.Approval.CorrelationID,
				ToolName:            ev.Approval.ToolName,
				Command:             ev.Approval.Command,
				Reason:              ev.Approval.Reason,
				Risk:                ev.Approval.Risk,
			})
			if err == nil {
				ls.mu.Lock()
				ls.approvalCorr[ap.ID] = ev.Approval.CorrelationID
				ls.mu.Unlock()
				e.publish(committed)
				e.publishSubagentApproval(turnID)
				e.armApprovalDeadline(ls, ps, turnID, ap.ID, ev.Approval.CorrelationID)
			}

		case harness.EventAuthStatusUpdated:
			if ev.AuthState.Normalized() != protocol.AuthUnknown {
				e.updateProviderAuthAsync(ls.provider, ev.AuthState, ev.AuthLabel)
			}

		case harness.EventTurnCompleted:
			if turnID == "" {
				continue
			}
			e.clearProviderExpiredAuthAsync(ls.provider)
			e.finishTurn(ls, turnID, protocol.TurnCompleted, "", protocol.EventTurnFinished)

		case harness.EventTurnCancelled:
			if turnID == "" {
				continue
			}
			e.finishTurn(ls, turnID, protocol.TurnCancelled, "", protocol.EventTurnCancelled)

		case harness.EventTurnFailed:
			if turnID == "" {
				continue
			}
			if protocol.IsAuthFailureError(ev.Error) {
				e.updateProviderAuthAsync(ls.provider, protocol.AuthExpired, "")
			}
			e.finishTurn(ls, turnID, protocol.TurnFailed, ev.Error, protocol.EventTurnFailed)
		}
	}

	// If provider exited while a turn was still open, finalize any streaming thinking items and
	// transition the turn cleanly rather than leaving it stuck.
	ls.mu.Lock()
	leftoverTurn := ls.activeTurnID
	cancelReq := ls.cancelRequested
	ls.mu.Unlock()
	if leftoverTurn != "" {
		e.finalizeOpenStreamingItems(ls, leftoverTurn)
		var leftoverState protocol.TurnState
		var leftoverErr string
		var leftoverKind protocol.EventKind
		if cancelReq || e.consumeCancelPending(leftoverTurn) {
			leftoverState = protocol.TurnCancelled
			leftoverKind = protocol.EventTurnCancelled
		} else if e.baseCtx.Err() != nil {
			leftoverState = protocol.TurnInterrupted
			leftoverErr = "engine shutting down"
			leftoverKind = protocol.EventTurnInterrupted
		} else {
			leftoverState = protocol.TurnFailed
			leftoverErr = "agent process exited unexpectedly"
			leftoverKind = protocol.EventTurnFailed
		}
		e.finalizeOpenCompactions(ls, leftoverTurn, leftoverState, leftoverErr)
		ls.mu.Lock()
		if ls.activeTurnID == leftoverTurn {
			ls.activeTurnID = ""
		}
		ls.mu.Unlock()
		e.finishTurnByID(ls.sessionID, leftoverTurn, leftoverState, leftoverErr, leftoverKind)
	}
}

func (e *Engine) armApprovalDeadline(ls *liveSession, ps harness.Session, turnID, approvalID, corrID string) {
	if e.approvalTimeout <= 0 {
		return
	}
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		timer := time.NewTimer(e.approvalTimeout)
		defer timer.Stop()
		select {
		case <-e.baseCtx.Done():
			return
		case <-timer.C:
		}
		ls.mu.Lock()
		_, stillPending := ls.approvalCorr[approvalID]
		ls.mu.Unlock()
		if !stillPending {
			return
		}
		events, err := e.store.ExpireApprovalTx(ls.sessionID, turnID, approvalID)
		if err != nil {
			slog.Error("expire approval", "error", err)
			return
		}
		if len(events) == 0 {
			return
		}
		ls.mu.Lock()
		delete(ls.approvalCorr, approvalID)
		ls.mu.Unlock()
		for _, ev := range events {
			e.publish(ev)
		}
		e.publishSubagentApproval(turnID)
		// Only the transaction winner delivers a decision to the provider.
		ctx, cancel := context.WithTimeout(e.baseCtx, 5*time.Second)
		defer cancel()
		if err := ps.RespondApproval(ctx, corrID, false); err != nil {
			slog.Error("deliver expired approval", "error", err)
			ls.mu.Lock()
			active := ls.activeTurnID == turnID
			ls.mu.Unlock()
			if active {
				if err := ps.Close(); err != nil {
					slog.Error("close provider after approval delivery failed", "error", err)
				}
			}
		}
	}()
}

func (e *Engine) shouldCheckpointStream(firstDelta bool, curBytes int, cp streamCheckpoint, now time.Time) bool {
	if firstDelta {
		return true
	}
	if e.streamCheckpointBytes > 0 && curBytes-cp.lastBytes >= e.streamCheckpointBytes {
		return true
	}
	if e.streamCheckpointInterval > 0 && now.Sub(cp.lastAt) >= e.streamCheckpointInterval {
		return true
	}
	return false
}

func (e *Engine) finalizeOpenStreamingItems(ls *liveSession, turnID string) {
	if ls == nil || turnID == "" {
		return
	}
	type pendingThink struct {
		itemID string
		text   string
		durMS  int64
	}
	type pendingMsg struct {
		itemID string
		text   string
	}
	var (
		pendingThinks []pendingThink
		pendingMsgs   []pendingMsg
	)
	ls.mu.Lock()
	if ls.activeTurnID != turnID {
		ls.mu.Unlock()
		return
	}
	for key, itemID := range ls.thinkItemIDs {
		if ls.thinkCompleted[key] {
			continue
		}
		ls.thinkCompleted[key] = true
		var txt string
		if buf, ok := ls.thinkBuffers[key]; ok && buf != nil {
			txt = buf.String()
		}
		var durMS int64
		if st, ok := ls.thinkStartedAt[key]; ok && !st.IsZero() {
			durMS = time.Since(st).Milliseconds()
		}
		pendingThinks = append(pendingThinks, pendingThink{itemID: itemID, text: txt, durMS: durMS})
	}
	for key, itemID := range ls.msgItemIDs {
		if ls.msgCompleted[key] {
			continue
		}
		ls.msgCompleted[key] = true
		var txt string
		if buf, ok := ls.msgBuffers[key]; ok && buf != nil {
			txt = buf.String()
		}
		pendingMsgs = append(pendingMsgs, pendingMsg{itemID: itemID, text: txt})
	}
	ls.mu.Unlock()
	for _, pt := range pendingThinks {
		payload, _ := json.Marshal(protocol.MessagePayload{Text: pt.text, DurationMS: pt.durMS})
		if committed, err := e.store.UpsertItemAndEventTx(protocol.Item{
			ID:        pt.itemID,
			SessionID: ls.sessionID,
			TurnID:    turnID,
			Kind:      protocol.ItemThinking,
			Status:    "completed",
			Payload:   payload,
		}, protocol.EventThinkingCompleted, nil); err == nil {
			e.publish(committed)
		}
	}
	for _, pm := range pendingMsgs {
		payload, _ := json.Marshal(protocol.MessagePayload{Text: pm.text})
		if committed, err := e.store.UpsertItemAndEventTx(protocol.Item{
			ID:        pm.itemID,
			SessionID: ls.sessionID,
			TurnID:    turnID,
			Kind:      protocol.ItemAssistantMessage,
			Status:    "completed",
			Payload:   payload,
		}, protocol.EventMessageCompleted, nil); err == nil {
			e.publish(committed)
		}
	}
}

func (e *Engine) finishTurn(ls *liveSession, turnID string, state protocol.TurnState, errMsg string, kind protocol.EventKind) {
	sessionID := ""
	if ls != nil {
		e.finalizeOpenStreamingItems(ls, turnID)
		e.finalizeOpenCompactions(ls, turnID, state, errMsg)
		sessionID = ls.sessionID
		ls.mu.Lock()
		if ls.activeTurnID == turnID {
			ls.activeTurnID = ""
		}
		ls.mu.Unlock()
	}
	e.finishTurnByID(sessionID, turnID, state, errMsg, kind)
}

func (e *Engine) finishTurnByID(sessionID, turnID string, state protocol.TurnState, errMsg string, kind protocol.EventKind) {
	e.cancelQuestions(turnID)
	e.clearCancelPending(turnID)
	e.clearModelRetry(sessionID, turnID)
	e.setCompacting(sessionID, false)
	isWake := e.takeWakeTurn(turnID)
	if sessionID == "" {
		return
	}
	e.finishUndoTree(turnID)
	if expEvs, err := e.store.ExpireTurnApprovalsTx(sessionID, turnID, state); err == nil {
		for _, ev := range expEvs {
			e.publish(ev)
		}
	}
	if events, err := e.store.FinishTurnTx(sessionID, turnID, state, errMsg, kind); err == nil {
		for _, ev := range events {
			e.publish(ev)
			if ev.SessionID != sessionID {
				e.clearWakeFailures(ev.SessionID)
			}
		}
		e.noteMu.Lock()
		notes := e.approvalNotes[turnID]
		delete(e.approvalNotes, turnID)
		e.noteMu.Unlock()
		if len(notes) > 0 {
			if state == protocol.TurnCompleted {
				if err := e.sendApprovalNotes(notes); err != nil {
					slog.Warn("approval follow-up failed", "turn", turnID)
				}
			} else {
				for _, ap := range notes {
					if err := e.recordDelivery(ap, context.Canceled); err != nil && !errors.Is(err, context.Canceled) {
						slog.Warn("approval update failed", "turn", turnID)
					}
				}
			}
		}
		if isWake {
			switch state {
			case protocol.TurnCompleted:
				e.clearWakeFailures(sessionID)
				e.scheduleSubagentWake()
			case protocol.TurnFailed:
				e.recordWakeFailure(sessionID)
			default:
				e.scheduleSubagentWake()
			}
		} else {
			e.scheduleSubagentWake()
		}
	}
}

func (e *Engine) markWakeTurn(turnID string) {
	e.wakeMu.Lock()
	e.wakeTurns[turnID] = true
	e.wakeMu.Unlock()
}

func (e *Engine) isWakeTurn(turnID string) bool {
	e.wakeMu.Lock()
	defer e.wakeMu.Unlock()
	return e.wakeTurns[turnID]
}

func (e *Engine) takeWakeTurn(turnID string) bool {
	e.wakeMu.Lock()
	defer e.wakeMu.Unlock()
	v := e.wakeTurns[turnID]
	delete(e.wakeTurns, turnID)
	return v
}

func (e *Engine) canWakeParent(parentID string) bool {
	e.wakeMu.Lock()
	defer e.wakeMu.Unlock()
	st, ok := e.wakeFailures[parentID]
	if !ok {
		return true
	}
	if st.exhausted {
		return false
	}
	return !time.Now().Before(st.nextRetry)
}

func (e *Engine) clearWakeFailures(parentID string) {
	e.wakeMu.Lock()
	delete(e.wakeFailures, parentID)
	e.wakeMu.Unlock()
}

func (e *Engine) recordWakeFailure(parentID string) {
	e.wakeMu.Lock()
	st := e.wakeFailures[parentID]
	st.count++
	if st.count >= maxWakeRetries {
		st.exhausted = true
		e.wakeFailures[parentID] = st
		e.wakeMu.Unlock()
		return
	}
	delay := e.wakeRetryDelay * time.Duration(1<<(st.count-1))
	st.nextRetry = time.Now().Add(delay)
	e.wakeFailures[parentID] = st
	e.wakeMu.Unlock()

	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-e.baseCtx.Done():
			return
		case <-timer.C:
			e.scheduleSubagentWake()
		}
	}()
}

func (e *Engine) failTurn(ls *liveSession, sessionID, turnID, errMsg string) {
	var prov protocol.Provider
	if ls != nil {
		prov = ls.provider
		e.finalizeOpenStreamingItems(ls, turnID)
		e.finalizeOpenCompactions(ls, turnID, protocol.TurnFailed, errMsg)
		ls.mu.Lock()
		if ls.activeTurnID == turnID {
			ls.activeTurnID = ""
		}
		ls.mu.Unlock()
	} else if sessionID != "" {
		if sess, err := e.store.GetSession(sessionID); err == nil {
			prov = sess.Provider
		}
	}
	if prov != "" && protocol.IsAuthFailureError(errMsg) {
		e.updateProviderAuthAsync(prov, protocol.AuthExpired, "")
	}
	e.finishTurnByID(sessionID, turnID, protocol.TurnFailed, errMsg, protocol.EventTurnFailed)
}

func (e *Engine) dropLiveSession(sessionID string, ls *liveSession) {
	e.liveMu.Lock()
	if cur, ok := e.live[sessionID]; ok && cur == ls {
		delete(e.live, sessionID)
	}
	e.liveMu.Unlock()
	e.clearModelRetry(sessionID, "")
	e.setCompacting(sessionID, false)
}
