package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/storage"
	"github.com/XGrin/Shoal/internal/toolkind"
)

func (e *Engine) Rewind(ctx context.Context, p protocol.RewindRequest) (protocol.Rewind, error) {
	var empty protocol.Rewind
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	h, err := e.store.History(p.SessionID, p.TurnID)
	if err != nil {
		return empty, err
	}
	if p.Action == "restore" {
		if len(h.Turns) != 0 || p.TurnID != h.Point.TurnID || p.Token != h.Point.Token {
			return empty, storage.ErrSessionBusy
		}
		return h.Point, e.commitHistory(h, true)
	}
	if len(h.Turns) == 0 || p.Action != "preview" && p.Action != "apply" {
		return empty, storage.ErrSessionBusy
	}
	if p.Action == "apply" {
		if p.Token != h.Point.Token {
			return empty, storage.ErrSessionBusy
		}
		if h.Point.Running || h.Session.WaitingForSubagents || len(h.Children) > 0 {
			if p.Files {
				return empty, storage.ErrSessionBusy
			}
			h, err = e.stopHistory(ctx, h)
			if err != nil {
				return empty, err
			}
		}
		if err = ctx.Err(); err != nil {
			return empty, err
		}
		if e.closeIdleLiveSessions([]string{p.SessionID}) {
			return empty, storage.ErrSessionBusy
		}
		if err = ctx.Err(); err != nil {
			return empty, err
		}
		if !p.Files {
			return h.Point, e.commitHistory(h, false)
		}
	}
	e.fileWriteMu.Lock()
	defer e.fileWriteMu.Unlock()
	root, changes, err := e.historyChanges(ctx, h)
	if root != nil {
		defer root.Close()
	}
	if err != nil {
		return empty, err
	}
	for _, c := range changes {
		h.Point.Files = append(h.Point.Files, c.UndoFile)
	}
	if p.Action == "preview" {
		return h.Point, nil
	}
	if len(changes) == 0 || root == nil || slices.ContainsFunc(changes, func(c *undoChange) bool { return c.Conflict != "" }) {
		return empty, panelError("file conflict")
	}
	h.Point.Reverted = true
	_, err = e.applyUndo(ctx, root, changes, protocol.RepositoryResult{}, func(swap func() error) ([]protocol.SessionEvent, error) { return e.store.ChangeHistory(h, false, swap) })
	return h.Point, err
}

func (e *Engine) commitHistory(h storage.History, restore bool) error {
	events, err := e.store.ChangeHistory(h, restore, nil)
	for _, ev := range events {
		e.publish(ev)
	}
	return err
}

func (e *Engine) stopHistory(ctx context.Context, h storage.History) (storage.History, error) {
	cancelled := map[string]bool{}
	for {
		tree := append([]protocol.Session{h.Session}, h.Children...)
		// Seal delegation and discard pending replies before any child can finish.
		for _, ss := range tree {
			if ss.ParentSessionID != "" || cancelled[ss.ActiveTurnID] || ss.ActiveTurnID == "" && !ss.WaitingForSubagents {
				continue
			}
			stopped, err := e.store.StopHistoryTasks(ss.ID, ss.ActiveTurnID)
			if err != nil && !errors.Is(err, storage.ErrNotFound) {
				return h, err
			}
			if stopped.Event.SessionID != "" {
				e.publish(stopped.Event)
			}
			e.clearWakeFailures(ss.ID)
		}
		for _, ss := range tree {
			id := ss.ActiveTurnID
			if id == "" || cancelled[id] {
				continue
			}
			if _, err := e.CancelTurn(ctx, ss.ID, id); err != nil && !errors.Is(err, ErrNoActiveTurn) && !errors.Is(err, storage.ErrNotFound) {
				return h, err
			}
			cancelled[id] = true
		}
		select {
		case <-ctx.Done():
			return h, ctx.Err()
		case <-time.After(40 * time.Millisecond):
		}
		next, err := e.store.History(h.Session.ID, h.Point.TurnID)
		if err != nil {
			return h, err
		}
		if !slices.Equal(h.Turns, next.Turns) {
			return h, storage.ErrSessionBusy
		}
		if !next.Point.Running && !next.Session.WaitingForSubagents && len(next.Children) == 0 {
			return next, nil
		}
		h = next
	}
}

// Fold adjacent snapshots newest first. A discontinuity may be a user's edit.
func (e *Engine) historyChanges(ctx context.Context, h storage.History) (*os.Root, []*undoChange, error) {
	ss := h.Session
	var edited []string
	var blocked []*undoChange
	seen := map[string]bool{}
	reason := "missing"
	if h.Point.Running || len(h.Children) > 0 || ss.WaitingForSubagents {
		reason = "busy"
	}
	for _, id := range h.Turns {
		items, err := e.store.TurnTools(ss.ID, id)
		if err != nil {
			return nil, nil, err
		}
		hasEdits := false
		for _, item := range items {
			var t protocol.ToolPayload
			if err = json.Unmarshal(item.Payload, &t); err != nil {
				return nil, nil, err
			}
			if !t.Undone && undoToolClass(t) == toolkind.ClassEdit {
				switch strings.ToLower(t.Status) {
				case "failed", "error", "cancelled":
					continue
				}
				hasEdits = true
				name := filepath.ToSlash(t.FilePath)
				if !seen[name] {
					seen[name] = true
					blocked = append(blocked, &undoChange{UndoFile: protocol.UndoFile{Path: name, Conflict: reason}})
				}
			}
		}
		if hasEdits {
			edited = append(edited, id)
		}
	}
	if len(edited) == 0 {
		return nil, nil, nil
	}
	if ss.WorkspaceID == "" || reason == "busy" {
		return nil, blocked, nil
	}
	w, err := e.store.GetWorkspace(ss.WorkspaceID)
	if err != nil {
		return nil, nil, err
	}
	dir := w.RootPath
	if ss.CWD != "" && ss.CWD != dir {
		dir, err = registeredCheckout(ctx, dir, ss.CWD)
		if err != nil {
			return nil, blocked, nil
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, blocked, nil
	}
	if ok, _ := isLikelyGitRoot(root); !ok {
		return root, blocked, nil
	}
	hooks, err := e.emptyHooksDir()
	if err != nil {
		return root, nil, err
	}
	var all []*undoChange
	latest := map[string]*undoChange{}
	for _, id := range edited {
		changes, _, _, x := e.undoChanges(ctx, ss, id, dir, hooks, nil)
		if errors.Is(x, errNoEdits) {
			continue
		}
		if x != nil {
			return root, nil, x
		}
		for _, c := range changes {
			n := latest[c.Path]
			if n == nil {
				latest[c.Path] = c
				all = append(all, c)
				continue
			}
			n.prepend(c)
		}
	}
	all = slices.DeleteFunc(all, func(c *undoChange) bool { return c.Action == "absent" && c.Conflict == "" })
	for _, c := range all {
		if c.Conflict == "" {
			c.Conflict = c.check(root)
		}
	}
	return root, all, nil
}

// prepend joins adjacent snapshots only when both agree about the intermediate
// path, including absence (which is distinct from an empty file).
func (n *undoChange) prepend(c *undoChange) {
	if n.Conflict != "" {
		return
	}
	if c.Conflict != "" {
		n.Conflict = c.Conflict
		return
	}
	middleAbsent := n.Action == "create" || n.Action == "absent"
	if (c.Action == "delete") != middleAbsent || c.after != n.before {
		n.Conflict = "changed"
		return
	}
	endAbsent := n.Action == "delete" || n.Action == "absent"
	n.before = c.before
	n.mode = c.mode
	switch {
	case c.Action == "create" && endAbsent:
		n.Action = "absent"
	case c.Action == "create":
		n.Action = "create"
	case endAbsent:
		n.Action = "delete"
	case middleAbsent:
		n.Conflict = "unknown"
	default:
		n.Action = "modify"
	}
}
