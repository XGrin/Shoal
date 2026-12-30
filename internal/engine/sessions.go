package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

func (e *Engine) CreateSession(params protocol.SessionCreateParams) (protocol.Session, error) {
	if _, ok := e.adapters[params.Provider]; !ok {
		return protocol.Session{}, fmt.Errorf("%w: %s", ErrProviderUnavailable, params.Provider)
	}
	if params.PermissionMode == "" {
		params.PermissionMode = protocol.PermAsk
	}
	if err := e.validatePermission(params.Provider, params.PermissionMode); err != nil {
		return protocol.Session{}, err
	}
	sess, _, err := e.createSessionAt(params, "")
	if err != nil {
		return sess, err
	}
	sess = e.withBranch(sess)
	var startSetup func()
	if params.NewWorktree && params.ParentSessionID == "" && sess.WorkspaceID != "" && sess.CWD != "" {
		baseRef := e.resolveWorktreeBaseLabel(sess.WorkspaceID, params.WorktreeBase)
		if setup, start := e.prepareWorktreeSetup(sess, baseRef); setup != nil {
			sess.WorktreeSetup = setup
			startSetup = start
		}
	}
	// Publish the session summary before launching setup so other connected clients
	// register the session before any worktree.setup.updated events arrive.
	if raw, err := json.Marshal(sess); err == nil {
		e.publishHost(protocol.SessionEvent{Kind: protocol.EventSessionSummary, SessionID: sess.ID, Payload: raw, Timestamp: time.Now().UTC()})
	}
	if startSetup != nil {
		startSetup()
	}
	return sess, nil
}

func (e *Engine) ListSessions(params protocol.SessionListParams) ([]protocol.Session, error) {
	sessions, err := e.store.ListSessionsByParams(params)
	if err != nil {
		return nil, err
	}
	e.fillBranches(sessions)
	return sessions, nil
}

func (e *Engine) UpdateSession(params protocol.SessionUpdateParams) (protocol.Session, error) {
	var validate func(protocol.Session) error
	if params.PermissionMode != nil {
		mode := *params.PermissionMode
		validate = func(sess protocol.Session) error {
			return e.validatePermission(sess.Provider, mode)
		}
	}
	sess, events, err := e.store.UpdateSessionValidated(params, validate)
	if err != nil {
		return protocol.Session{}, err
	}
	if params.Title != nil {
		e.bumpTitleEditGen(params.SessionID)
	}
	for _, ev := range events {
		e.publish(ev)
	}
	return e.withBranch(sess), nil
}

func (e *Engine) DeleteSession(sessionID string) error {
	_, err := e.DeleteSessionTree(sessionID, "", protocol.WorktreeBySettings)
	return err
}

// DeleteSessionTree removes a session tree and handles one of its worktrees as
// told: kept whatever the cleanup settings say, removed with its merged Shoal
// branch, or removed with its branch kept. The tree's other worktrees are kept,
// since the user's choice was shown for one; a keep without a path keeps them all.
// The empty disposition leaves every worktree to the cleanup rules, as
// DeleteSession always did. A chosen disposition is carried out before the call
// returns, so its outcome is reported, not logged.
func (e *Engine) DeleteSessionTree(sessionID, worktreePath string, worktree protocol.WorktreeDisposition) (protocol.SessionDeleteResult, error) {
	var result protocol.SessionDeleteResult
	if strings.TrimSpace(sessionID) == "" {
		return result, fmt.Errorf("session_id is required")
	}
	switch worktree {
	case protocol.WorktreeBySettings, protocol.WorktreeKeep, protocol.WorktreeRemove, protocol.WorktreeRemoveKeepBranch:
	default:
		return result, fmt.Errorf("invalid worktree disposition %q", worktree)
	}
	if worktree == protocol.WorktreeBySettings {
		return e.deleteSessionTreeBySettings(sessionID)
	}
	if strings.TrimSpace(worktreePath) == "" && worktree != protocol.WorktreeKeep {
		return result, fmt.Errorf("worktree_path is required to remove a worktree")
	}
	return e.deleteSessionTreeKeepingChoice(sessionID, worktreePath, worktree)
}

// ErrWorktreeNotInTree: the worktree a delete named is not one the session tree
// worked in, as the Engine sees it. Nothing was deleted.
var ErrWorktreeNotInTree = errors.New("worktree is not one of the deleted session tree's")

// deleteSessionTreeBySettings is the plain delete: what becomes of the tree's
// worktrees is left to the cleanup rules, which run on their own afterwards.
func (e *Engine) deleteSessionTreeBySettings(sessionID string) (protocol.SessionDeleteResult, error) {
	deletedIDs, deletedCWDs, closedSessions, err := e.removeSessionTree(sessionID, nil)
	if err != nil {
		return protocol.SessionDeleteResult{}, err
	}
	e.scheduleDeletedSessionCleanup(deletedCWDs, closedSessions, true)
	if err := e.sweepOrganization(time.Now(), deletedIDs); err != nil {
		slog.Warn("organization cleanup after session deletion", "error", err)
	}
	return protocol.SessionDeleteResult{Deleted: true}, nil
}

// deleteSessionTreeKeepingChoice carries out the user's choice for one worktree
// of the tree while holding per-worktree locks for the tree's working directories
// in deterministic lexicographical order: the keep decisions are written before
// the tree is deleted and the removal follows at once, so no cleanup sweep acts on
// those worktrees in between, while unrelated worktrees remain unblocked. The tree
// is deleted only while its working directories are still what they were when the
// choice was checked, and a mark that cannot be written fails the whole call before
// anything is deleted; a delete that fails takes the marks back with it.
func (e *Engine) deleteSessionTreeKeepingChoice(sessionID, worktreePath string, worktree protocol.WorktreeDisposition) (protocol.SessionDeleteResult, error) {
	if err := e.baseCtx.Err(); err != nil {
		return protocol.SessionDeleteResult{}, err
	}
	ctx, cancel := context.WithTimeout(e.baseCtx, 30*time.Second)
	defer cancel()

	cwds, err := e.store.SessionTreeCWDs(sessionID)
	if err != nil {
		return protocol.SessionDeleteResult{}, err
	}
	// The choice names a checkout of this tree as the Engine sees it, or it is not
	// carried out: a path from elsewhere may be anybody's worktree. From here on the
	// target is the tree's own record of that checkout, whatever name the caller
	// gave it: an alias to the same checkout is accepted, and the keep is written to
	// the worktree rather than promised to the link.
	target := ""
	if strings.TrimSpace(worktreePath) != "" {
		requested := filepath.Clean(worktreePath)
		i := slices.IndexFunc(cwds, func(cwd string) bool { return canonicalPathKey(cwd) == canonicalPathKey(requested) })
		if i < 0 {
			return protocol.SessionDeleteResult{}, fmt.Errorf("%w: %s", ErrWorktreeNotInTree, requested)
		}
		target = filepath.Clean(cwds[i])
	}

	unlock := e.worktreeLocks.lockPaths(cwds)
	defer unlock()
	if err := e.baseCtx.Err(); err != nil {
		return protocol.SessionDeleteResult{}, err
	}
	// External worktrees are recognized as checkouts of the tree's project, which the
	// root session names; it is gone once the tree is deleted.
	root := ""
	if sess, err := e.store.GetSession(sessionID); err == nil {
		if ws, err := e.store.GetWorkspace(sess.WorkspaceID); err == nil {
			root = ws.RootPath
		}
	}
	var keptPaths []string
	for _, cwd := range cwds {
		if filepath.Clean(cwd) != target {
			keptPaths = append(keptPaths, cwd)
		}
	}
	if worktree == protocol.WorktreeKeep && target != "" {
		keptPaths = append(keptPaths, target)
	}
	marks, kept, err := e.keepWorktrees(ctx, keptPaths)
	if err != nil {
		e.unkeepWorktrees(marks)
		return protocol.SessionDeleteResult{}, err
	}
	deletedIDs, deletedCWDs, closedSessions, err := e.removeSessionTree(sessionID, cwds)
	if err != nil {
		e.unkeepWorktrees(marks)
		return protocol.SessionDeleteResult{}, err
	}
	result := protocol.SessionDeleteResult{Deleted: true, OtherWorktrees: kept}
	chosen := slices.IndexFunc(kept, func(r protocol.WorktreeRemoval) bool {
		return target != "" && canonicalPathKey(r.Path) == canonicalPathKey(target)
	})
	switch {
	case target == "":
	case worktree != protocol.WorktreeKeep:
		// Provider processes keep their working directory open on Windows; let them exit first.
		waitLiveSessionsDone(closedSessions, liveSessionCloseWait)
		removal := e.removeDeletedWorktree(ctx, root, target, worktree == protocol.WorktreeRemoveKeepBranch)
		result.Worktree = &removal
	case chosen >= 0:
		// Marked above; answer for the chosen path on its own, not among the others.
		result.OtherWorktrees = slices.Delete(slices.Clone(kept), chosen, chosen+1)
		result.Worktree = &kept[chosen]
	default:
		// Not Shoal-managed: no cleanup ever touches it, so it needs no mark; the
		// path the user chose is still answered for.
		if resolved, err := filepath.EvalSymlinks(target); err == nil {
			result.Worktree = &protocol.WorktreeRemoval{Path: resolved, Kept: true}
		} else {
			result.Worktree = &protocol.WorktreeRemoval{Path: target, Error: "worktree no longer exists"}
		}
	}
	e.scheduleDeletedSessionCleanup(deletedCWDs, nil, false)
	if err := e.sweepOrganization(time.Now(), deletedIDs); err != nil {
		slog.Warn("organization cleanup after session deletion", "error", err)
	}
	return result, nil
}

func (e *Engine) unkeepWorktrees(marks []string) {
	for _, mark := range marks {
		_ = os.Remove(mark)
	}
}

// removeSessionTree deletes the tree from storage and closes what the Engine held
// for it: provider processes, turn trees and subscriptions. With expect set, the
// tree is deleted only while its working directories still are expect. Callers
// publish the deletion before they return, as it does.
func (e *Engine) removeSessionTree(sessionID string, expect []string) (deletedIDs, deletedCWDs []string, closedSessions []*liveSession, err error) {
	if expect != nil {
		deletedIDs, deletedCWDs, err = e.store.DeleteSessionTreeChecked(sessionID, expect)
	} else {
		deletedIDs, deletedCWDs, err = e.store.DeleteSessionTreeWithCWDs(sessionID)
	}
	if err != nil {
		return nil, nil, nil, err
	}
	e.liveMu.Lock()
	for _, id := range deletedIDs {
		if ls := e.live[id]; ls != nil {
			closedSessions = append(closedSessions, ls)
			delete(e.live, id)
		}
	}
	e.liveMu.Unlock()
	for _, ls := range closedSessions {
		if ls.providerSess != nil {
			_ = ls.providerSess.Close()
		}
	}
	for _, id := range deletedIDs {
		e.cancelWorktreeSetup(id)
	}
	e.deleteTurnTrees(deletedIDs)
	// Close all subscriptions for the deleted session tree so connection quotas are freed immediately,
	// and broadcast the deletion to all connected clients across every attached listener.
	var stoppedSubs []*subscriber
	e.pubMu.Lock()
	for _, id := range deletedIDs {
		for _, sub := range e.subs[id] {
			stoppedSubs = append(stoppedSubs, sub)
		}
		delete(e.subs, id)
		delete(e.titleEditGen, id)
	}
	e.pubMu.Unlock()
	for _, sub := range stoppedSubs {
		sub.stop()
	}
	for _, id := range deletedIDs {
		e.publishHost(protocol.SessionEvent{Kind: protocol.EventSessionDeleted, SessionID: id, Timestamp: time.Now().UTC()})
	}
	return deletedIDs, deletedCWDs, closedSessions, nil
}

func (e *Engine) GetSessionSnapshot(params protocol.SessionGetParams) (protocol.SessionSnapshot, error) {
	snapshot, err := e.store.GetSessionSnapshotWithParams(params)
	if err != nil {
		return snapshot, err
	}
	snapshot.Session = e.withBranch(snapshot.Session)
	return snapshot, nil
}

// Every attachment is a local file for the Agent, the way Zeron does it: providers
// share file tools, so text and images are read by path instead of being inlined.
// Generated names keep duplicate or platform-specific filenames from colliding.
func stageFiles(files []protocol.Attachment) (string, string, error) {
	if len(files) == 0 {
		return "", "", nil
	}
	dir, err := os.MkdirTemp("", "shoal-files-")
	if err != nil {
		return "", "", fmt.Errorf("prepare file attachments: %w", err)
	}
	var note strings.Builder
	note.WriteString("\n\nAttached files (local files — open them to view):")
	for i, f := range files {
		name := stagedName(f.Name)
		path := filepath.Join(dir, fmt.Sprintf("%d-%s", i+1, name))
		if err := os.WriteFile(path, f.Data, 0600); err != nil {
			removeAttachmentDir(dir)
			return "", "", fmt.Errorf("write file attachment: %w", err)
		}
		fmt.Fprintf(&note, "\n- %s", path)
		if name != f.Name {
			fmt.Fprintf(&note, " — %q", f.Name)
		}
	}
	return dir, note.String(), nil
}

// stagedName keeps what shells and Agent tools handle safely, like Zeron's
// upload_file_name: ASCII letters, digits, dot, underscore and dash, last 80 characters.
func stagedName(name string) string {
	var b strings.Builder
	for _, c := range name {
		switch {
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-':
			b.WriteRune(c)
		default:
			b.WriteByte('_')
		}
	}
	out := []byte(b.String())
	if len(out) > 80 {
		out = out[len(out)-80:]
	}
	if len(out) == 0 {
		return "upload"
	}
	return string(out)
}

func removeAttachmentDir(dir string) {
	if dir != "" {
		if err := os.RemoveAll(dir); err != nil {
			slog.Warn("could not clean up file attachments", "error", err)
		}
	}
}
