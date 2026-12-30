package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

// Conversion & helper functions

func convertProtocolWorkspace(hostID string, ws protocol.Workspace) Workspace {
	return Workspace{
		ID:                  ws.ID,
		HostID:              hostID,
		Name:                ws.Name,
		RootPath:            ws.RootPath,
		Branch:              ws.Branch,
		Icon:                ws.Icon,
		PiTrust:             ws.PiTrust,
		DefaultWorktreeMode: ws.DefaultWorktreeMode,
	}
}

func convertProtocolSession(hostID string, ps protocol.Session) Session {
	state := SessionIdle
	if ps.WaitingForSubagents {
		state = SessionWaitingSubagents
	}
	switch ps.ActiveTurnState {
	case protocol.TurnAwaitingUser:
		state = SessionWaitingApproval
	case protocol.TurnAccepted, protocol.TurnRunning:
		state = SessionRunning
	}
	return Session{
		Usage:               ps.Usage.Clone(),
		Compacting:          ps.Compacting,
		ModelRetry:          ps.ModelRetry.Clone(),
		WorktreeSetup:       ps.WorktreeSetup.Clone(),
		HasMessages:         ps.HasMessages,
		ID:                  ps.ID,
		HostID:              hostID,
		WorkspaceID:         ps.WorkspaceID,
		CWD:                 ps.CWD,
		Branch:              ps.Branch,
		ParentSessionID:     ps.ParentSessionID,
		SideParentSessionID: ps.SideParentSessionID,
		Title:               ps.Title,
		GitHub:              ps.GitHub,
		Provider:            ps.Provider,
		ProviderSessionID:   ps.ProviderSessionID,
		Model:               ps.Model,
		PermissionMode:      ps.PermissionMode,
		ReasoningEffort:     ps.ReasoningEffort,
		State:               state,
		ActiveTurnID:        ps.ActiveTurnID,
		ElapsedLabel:        formatElapsed(ps.UpdatedAt),
		CreatedAt:           ps.CreatedAt,
		UpdatedAt:           ps.UpdatedAt,
	}
}

func convertProtocolItem(pit protocol.Item, host Host, ws Workspace) Item {
	it := Item{
		ID:        pit.ID,
		SessionID: pit.SessionID,
		TurnID:    pit.TurnID,
		Kind:      ItemKind(pit.Kind),
		Streaming: pit.Status == "streaming",
		CreatedAt: pit.CreatedAt,
	}
	switch pit.Kind {
	case protocol.ItemUserMessage, protocol.ItemAssistantMessage, protocol.ItemThinking:
		var mp protocol.MessagePayload
		if json.Unmarshal(pit.Payload, &mp) == nil {
			it.Markdown = mp.Text
			it.DurationMS = mp.DurationMS
			it.Attachments = mp.Attachments
		}
	case protocol.ItemToolCall:
		var tp protocol.ToolPayload
		if json.Unmarshal(pit.Payload, &tp) == nil {
			status := ToolRunning
			switch strings.ToLower(tp.Status) {
			case "completed", "done", "ok", "succeeded":
				status = ToolDone
			case "failed", "error", "cancelled":
				status = ToolFailed
			}
			name := tp.Name
			if strings.EqualFold(tp.Title, "write") {
				name = "Write"
			}
			if name == "" {
				name = tp.Title
			}
			if name == "" {
				name = "Tool"
			}
			summary := tp.Summary
			if summary == "" {
				summary = tp.Title
			}
			if summary == "" && tp.Command != "" {
				summary = tp.Command
			}
			if summary == "" && tp.FilePath != "" {
				summary = tp.FilePath
			}
			it.Tool = &ToolCall{
				Undone:     tp.Undone,
				AddedLines: tp.AddedLines,
				ExitCode:   tp.ExitCode,
				Name:       name,
				Category:   tp.Category,
				Summary:    summary,
				Status:     status,
				Command:    tp.Command,
				FilePath:   tp.FilePath,
				Output:     tp.Output,
			}
		}
	case protocol.ItemQuestion:
		var q protocol.UserQuestion
		if json.Unmarshal(pit.Payload, &q) == nil {
			it.Question = &q
		}
	case protocol.ItemApproval:
		var ap protocol.Approval
		if json.Unmarshal(pit.Payload, &ap) == nil {
			ap.Status = protocol.ApprovalStatus(pit.Status)
			capVal := convertProtocolApproval(ap, host, ws)
			it.Approval = &capVal
		}
	case protocol.ItemStatusNotice:
		var np protocol.NoticePayload
		if json.Unmarshal(pit.Payload, &np) == nil {
			it.Notice = &StatusNotice{
				Provider:        np.Provider,
				FromProvider:    np.FromProvider,
				FromModel:       np.FromModel,
				ToProvider:      np.ToProvider,
				ToModel:         np.ToModel,
				ChildApprovalID: np.ChildApprovalID,
				ChildCommand:    np.ChildCommand,
				ChildSessionID:  np.ChildSessionID,
				Title:           np.Title,
				Detail:          np.Detail,
				IsError:         np.IsError,
				Interrupted:     np.Interrupted,
				Dismissed:       np.Dismissed,
			}
		}
	case protocol.ItemCompaction:
		var cp protocol.CompactionPayload
		if json.Unmarshal(pit.Payload, &cp) == nil {
			if cp.Status == "" {
				cp.Status = protocol.CompactionStatus(pit.Status)
			}
			it.Compaction = cp.Clone()
		}
	case protocol.ItemGitEvent:
		var gp protocol.GitEventPayload
		if json.Unmarshal(pit.Payload, &gp) == nil {
			it.GitEvent = gp.Clone()
		}
	}
	return it
}

func convertProtocolApproval(ap protocol.Approval, host Host, ws Workspace) Approval {
	risk := ApprovalRisk(protocol.ApprovalRisk(ap.ToolName, ap.Command, ap.Risk))
	if !slices.Contains(host.Features, protocol.FeatureApprovalOptions) {
		ap.ApprovalOptions = protocol.ApprovalOptions{}
	}
	wsName := ws.Name
	if wsName == "" {
		wsName = "workspace"
	}
	return Approval{
		ApprovalOptions: ap.ApprovalOptions,
		ApprovalAnswer:  ap.ApprovalAnswer,
		Delivery:        ap.Delivery,
		EndReason:       ap.EndReason,
		ID:              ap.ID,
		SessionID:       ap.SessionID,
		HostID:          host.ID,
		HostName:        host.Name,
		WorkspaceName:   wsName,
		WorkspacePath:   ws.RootPath,
		ToolName:        ap.ToolName,
		Command:         ap.Command,
		Reason:          ap.Reason,
		Risk:            risk,
		Decision:        convertApprovalStatus(ap.Status),
	}
}

func convertApprovalStatus(st protocol.ApprovalStatus) ApprovalDecision {
	switch st {
	case protocol.ApprovalApproved:
		return ApprovalApproved
	case protocol.ApprovalDenied:
		return ApprovalDenied
	case protocol.ApprovalExpired:
		return ApprovalExpired
	default:
		return ApprovalPending
	}
}

func mapRPCError(err error) error {
	if err == nil {
		return nil
	}
	var rpcErr *protocol.RPCError
	if errors.As(err, &rpcErr) {
		switch rpcErr.Code {
		case protocol.ErrCodeSessionBusy:
			return fmt.Errorf("%w: %s", ErrSessionBusy, rpcErr.Message)
		case protocol.ErrCodeNotFound:
			return fmt.Errorf("%w: %s", ErrSessionNotFound, rpcErr.Message)
		case protocol.ErrCodeApprovalConflict:
			return fmt.Errorf("%w: %s", ErrApprovalMissing, rpcErr.Message)
		case protocol.ErrCodeProviderUnavailable:
			return fmt.Errorf("%w: %s", ErrProviderUnavailable, rpcErr.Message)
		case protocol.ErrCodeProviderAuth:
			return fmt.Errorf("%w: %s", ErrProviderAuth, rpcErr.Message)
		case protocol.ErrCodeEmptyConversation:
			return fmt.Errorf("%w: %s", ErrEmptyConversation, rpcErr.Message)
		case protocol.ErrCodeTitleRegenerateFailed:
			return fmt.Errorf("%w: %s", ErrTitleRegenerateFailed, rpcErr.Message)
		case protocol.ErrCodeTimeout:
			return fmt.Errorf("%w: %s", context.DeadlineExceeded, rpcErr.Message)
		case protocol.ErrCodeSessionChanged:
			return ErrSessionTreeChanged
		case protocol.ErrCodeWorktreeNotInTree:
			return ErrWorktreeNotInTree
		case protocol.ErrCodeSteerUnavailable:
			return fmt.Errorf("%w: %s", ErrSteerUnavailable, rpcErr.Message)
		case protocol.ErrCodeFileConflict:
			return fmt.Errorf("%w: %s", ErrFileConflict, rpcErr.Message)
		case protocol.ErrCodeRequestSuperseded:
			return ErrRequestSuperseded
		}
	}
	return err
}

func pickDefaultProvider(caps []ProviderCapability) Provider {
	for _, cap := range caps {
		if cap.Available {
			return cap.Provider
		}
	}
	if len(caps) > 0 {
		return caps[0].Provider
	}
	return ProviderCodex
}

func cloneHost(h Host) Host {
	h.Providers = cloneProviders(h.Providers)
	return h
}

func cloneProviders(in []ProviderCapability) []ProviderCapability {
	out := slices.Clone(in)
	for i := range out {
		out[i].PermissionModes = slices.Clone(out[i].PermissionModes)
		out[i].ModelCatalog = out[i].ModelCatalog.Clone()
	}
	return out
}

func withDefaultTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if ctx == nil {
		return context.WithTimeout(context.Background(), d)
	}
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, d)
}

func formatHostOS(osName, arch string) string {
	switch osName {
	case "darwin":
		return "macOS " + arch
	case "windows":
		return "Windows " + arch
	case "linux":
		return "Linux " + arch
	default:
		if arch != "" {
			return osName + " " + arch
		}
		return osName
	}
}

func defaultLocalHostName() string {
	switch runtime.GOOS {
	case "darwin":
		return "macOS"
	case "windows":
		return "Windows"
	default:
		return "Linux"
	}
}

func withTurnTiming(existing map[string]TurnTiming, turn protocol.Turn) map[string]TurnTiming {
	if turn.ID == "" || turn.CreatedAt.IsZero() || turn.CompletedAt == nil || turn.CompletedAt.IsZero() {
		return existing
	}
	next := make(map[string]TurnTiming, len(existing)+1)
	maps.Copy(next, existing)
	next[turn.ID] = TurnTiming{
		State:       turn.State,
		CreatedAt:   turn.CreatedAt,
		CompletedAt: *turn.CompletedAt,
	}
	return next
}

func mergeTurnTimings(existing map[string]TurnTiming, turns []protocol.Turn) (map[string]TurnTiming, bool) {
	if len(turns) == 0 {
		return existing, false
	}
	var next map[string]TurnTiming
	for _, t := range turns {
		if t.ID == "" || t.CreatedAt.IsZero() || t.CompletedAt == nil || t.CompletedAt.IsZero() {
			continue
		}
		timing := TurnTiming{
			State:       t.State,
			CreatedAt:   t.CreatedAt,
			CompletedAt: *t.CompletedAt,
		}
		if cur, ok := existing[t.ID]; ok && cur == timing {
			continue
		}
		if next == nil {
			next = make(map[string]TurnTiming, len(existing)+len(turns))
			maps.Copy(next, existing)
		}
		next[t.ID] = timing
	}
	if next == nil {
		return existing, false
	}
	return next, true
}

func cloneTurnUsages(in map[string]protocol.TurnUsage) map[string]protocol.TurnUsage {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]protocol.TurnUsage, len(in))
	for k, v := range in {
		out[k] = v.CloneValue()
	}
	return out
}

func withTurnUsage(existing map[string]protocol.TurnUsage, turnID string, usage protocol.TurnUsage) map[string]protocol.TurnUsage {
	if turnID == "" || !usage.HasData() {
		return existing
	}
	next := make(map[string]protocol.TurnUsage, len(existing)+1)
	for k, v := range existing {
		next[k] = v.CloneValue()
	}
	next[turnID] = usage.CloneValue()
	return next
}

func mergeTurnUsages(existing map[string]protocol.TurnUsage, turns []protocol.Turn) (map[string]protocol.TurnUsage, bool) {
	if len(turns) == 0 {
		return existing, false
	}
	var next map[string]protocol.TurnUsage
	for _, t := range turns {
		if t.ID == "" || t.Usage == nil || !t.Usage.HasData() {
			continue
		}
		if cur, ok := existing[t.ID]; ok && cur.Equal(*t.Usage) {
			continue
		}
		if next == nil {
			next = make(map[string]protocol.TurnUsage, len(existing)+len(turns))
			for k, v := range existing {
				next[k] = v.CloneValue()
			}
		}
		next[t.ID] = t.Usage.CloneValue()
	}
	if next == nil {
		return existing, false
	}
	return next, true
}

func formatElapsed(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}
