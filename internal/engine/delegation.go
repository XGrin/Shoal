package engine

import (
	"context"

	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/storage"
)

const maxSubagentsPerSession = 32

// Delegate launches a child conversation on the parent's Engine with an
// independent thread and permissions no broader than the parent's.
func (e *Engine) Delegate(ctx context.Context, clientID string, req protocol.DelegateParams) (protocol.Session, error) {
	return e.delegate(ctx, clientID, req, "")
}

func (e *Engine) delegate(ctx context.Context, clientID string, req protocol.DelegateParams, parentTurnID string) (protocol.Session, error) {
	if err := ctx.Err(); err != nil {
		return protocol.Session{}, err
	}
	if err := e.baseCtx.Err(); err != nil {
		return protocol.Session{}, err
	}
	task := strings.TrimSpace(req.Task)
	if task == "" {
		return protocol.Session{}, fmt.Errorf("%w: delegation requires a task", ErrSessionLocation)
	}
	parent, err := e.store.GetSession(req.ParentSessionID)
	if err != nil {
		return protocol.Session{}, err
	}
	if parent.ParentSessionID != "" {
		return protocol.Session{}, fmt.Errorf("subagents cannot start their own subagents")
	}
	if count, err := e.store.CountSessionSubagents(parent.ID); err != nil {
		return protocol.Session{}, err
	} else if count >= maxSubagentsPerSession {
		return protocol.Session{}, fmt.Errorf("subagent limit reached (%d per conversation)", maxSubagentsPerSession)
	}
	if req.NewWorktree && parent.WorkspaceID == "" {
		return protocol.Session{}, fmt.Errorf("%w: a worktree requires a Git project", ErrSessionLocation)
	}
	provider := req.Provider
	if provider == "" {
		provider = parent.Provider
	}
	ad := e.adapters[provider]
	if ad == nil {
		return protocol.Session{}, fmt.Errorf("%w: %s", ErrProviderUnavailable, provider)
	}
	caps := ad.Capabilities()
	if !caps.Available {
		return protocol.Session{}, fmt.Errorf("%w: %s", ErrProviderUnavailable, provider)
	}
	model, err := delegateModel(caps, req.Model)
	if err != nil {
		return protocol.Session{}, err
	}
	if model == "" && provider == parent.Provider {
		if inherited, err := delegateModel(caps, parent.Model); err == nil {
			model = inherited
		}
	}
	mode := req.PermissionMode
	inherited := mode == ""
	if inherited {
		mode = parent.PermissionMode
	} else if !mode.Valid() {
		return protocol.Session{}, ErrPermissionMode
	}
	if !parent.PermissionMode.AllowsChild(mode) {
		return protocol.Session{}, storage.ErrDelegationPermission
	}
	if inherited && !caps.SupportsPermissionMode(mode) {
		// Downgrade inherited modes across providers to the highest supported mode <= parent rank (never escalate).
		downgraded, ok := protocol.DowngradePermissionMode(mode, caps.EffectivePermissionModes())
		if !ok || !parent.PermissionMode.AllowsChild(downgraded) {
			return protocol.Session{}, ErrPermissionMode
		}
		mode = downgraded
	}
	if err := e.validatePermission(provider, mode); err != nil {
		return protocol.Session{}, err
	}
	params := protocol.SessionCreateParams{
		ParentSessionID: parent.ID, WorkspaceID: parent.WorkspaceID,
		Provider: provider, Model: model, PermissionMode: mode,
	}
	sharedScratchDir := ""
	switch {
	case req.NewWorktree:
		params.NewWorktree = true
		if parent.CWD != "" {
			gitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			commit, err := exec.CommandContext(gitCtx, "git", "-C", parent.CWD, "rev-parse", "--verify", "HEAD").Output()
			if err != nil {
				return protocol.Session{}, fmt.Errorf("%w: unable to resolve the parent checkout", ErrSessionLocation)
			}
			params.WorktreeBase = strings.TrimSpace(string(commit))
		}
	case parent.WorkspaceID != "":
		ws, err := e.store.GetWorkspace(parent.WorkspaceID)
		if err != nil {
			return protocol.Session{}, err
		}
		if parent.CWD != "" && filepath.Clean(parent.CWD) != filepath.Clean(ws.RootPath) {
			params.WorktreePath = parent.CWD
		}
	case parent.CWD != "":
		sharedScratchDir = parent.CWD
	}
	child, cleanup, err := e.createSessionAt(params, sharedScratchDir)
	if err != nil {
		return protocol.Session{}, err
	}
	turn := protocol.TurnStartParams{
		SessionID: child.ID,
		Input:     protocol.TurnInput{Text: task},
	}
	if parentTurnID == "" {
		_, err = e.StartTurn(ctx, clientID, turn)
	} else {
		var res protocol.TurnStartResult
		var title string
		var events []protocol.SessionEvent
		res, title, events, err = e.store.StartSubagentTurnTx(clientID, parentTurnID, turn)
		if err == nil {
			prompt := harness.PromptInput{Text: task}
			if title != "" {
				e.pubMu.Lock()
				e.pendingTitles[res.Turn.ID] = title
				e.pubMu.Unlock()
				prompt.RequestTitle = supportsSessionTools(provider)
			}
			e.launchTurn(res, events, prompt)
		}
	}
	if err != nil {
		delErr := e.DeleteSession(child.ID)
		if cleanup != nil {
			cleanup()
		}
		return protocol.Session{}, errors.Join(err, delErr)
	}
	return e.store.GetSession(child.ID)
}

func (e *Engine) delegationTools(parentID string) *harness.DelegationTools {
	return &harness.DelegationTools{
		Agents: e.ListProviders,
		Start: func(ctx context.Context, params protocol.DelegateParams) (protocol.Session, error) {
			parent, err := e.store.GetSession(parentID)
			if err != nil {
				return protocol.Session{}, err
			}
			if parent.ActiveTurnState != protocol.TurnRunning {
				return protocol.Session{}, ErrNoActiveTurn
			}
			params.ParentSessionID = parentID
			return e.delegate(ctx, "agent:"+parentID, params, parent.ActiveTurnID)
		},
		Wait: func(ctx context.Context, childID string) (string, error) {
			child, err := e.store.GetSession(childID)
			if err != nil || child.ParentSessionID != parentID {
				return "", fmt.Errorf("delegated conversation not found")
			}
			if child.ActiveTurnID != "" && child.ActiveTurnState != protocol.TurnAwaitingUser {
				if err := e.waitForDelegation(ctx, child); err != nil {
					return "", err
				}
				child, err = e.store.GetSession(childID)
				if err != nil {
					return "", err
				}
			}
			if child.ActiveTurnState == protocol.TurnAwaitingUser {
				return "Waiting for approval. End your turn. The result will arrive automatically.", nil
			}
			if child.ActiveTurnID != "" {
				return "Still running. End your turn. The result will arrive automatically.", nil
			}
			return e.store.TakeSubagentResult(parentID, child.ID)
		},
	}
}

func (e *Engine) scheduleSubagentWake() {
	select {
	case e.subagentWake <- struct{}{}:
	default:
	}
}

func (e *Engine) publishSubagentApproval(turnID string) {
	ev, err := e.store.SyncSubagentApprovalTx(turnID)
	if err != nil {
		slog.Error("update subagent approval state", "error", err)
	} else if ev.SessionID != "" {
		e.publish(ev)
	}
}

func (e *Engine) superviseSubagents() {
	defer e.wg.Done()
	for {
		select {
		case <-e.baseCtx.Done():
			return
		case <-e.subagentWake:
		}
		timer := time.NewTimer(800 * time.Millisecond)
		select {
		case <-e.baseCtx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		parents, err := e.store.SubagentWakeParents()
		if err != nil {
			slog.Error("list pending subagent results", "error", err)
			continue
		}
		for _, id := range parents {
			if e.baseCtx.Err() != nil {
				return
			}
			if !e.canWakeParent(id) {
				continue
			}
			res, prompt, events, err := e.store.WakeSubagentsTx(id)
			switch {
			case err == nil:
				e.markWakeTurn(res.Turn.ID)
				e.launchTurn(res, events, harness.PromptInput{Text: prompt})
			case !errors.Is(err, storage.ErrSessionBusy) && !errors.Is(err, storage.ErrNotFound):
				slog.Error("wake parent with subagent results", "error", err)
			}
		}
	}
}

func (e *Engine) waitForDelegation(ctx context.Context, child protocol.Session) error {
	sub, err := e.Subscribe(child.ID, child.LastSeq)
	if err != nil {
		return err
	}
	defer sub.Close()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return nil
		case event, ok := <-sub.Events:
			if !ok {
				return nil
			}
			switch event.Kind {
			case protocol.EventTurnFinished, protocol.EventTurnFailed, protocol.EventTurnCancelled,
				protocol.EventTurnInterrupted, protocol.EventApprovalRequested:
				return nil
			}
		}
	}
}

func delegateModel(caps protocol.Capabilities, name string) (string, error) {
	if name == "" || slices.Contains(caps.Models, name) {
		return name, nil
	}
	ids := slices.Clone(caps.Models)
	for _, m := range caps.ModelCatalog {
		if m.ID == name {
			return name, nil
		}
		if !slices.Contains(ids, m.ID) {
			ids = append(ids, m.ID)
		}
	}
	return "", fmt.Errorf("model %q is not offered by %s; available IDs: %s", name, caps.Provider, strings.Join(ids, ", "))
}
