package engine

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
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
	if sess.SideParentSessionID == "" {
		raw, err := json.Marshal(sess)
		if err != nil {
			return sess, err
		}
		e.publishHost(protocol.SessionEvent{Kind: protocol.EventSessionSummary, SessionID: sess.ID, Payload: raw, Timestamp: time.Now().UTC()})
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
	for _, ev := range events {
		e.publish(ev)
	}
	return e.withBranch(sess), nil
}

func (e *Engine) DeleteSession(sessionID string) error {
	if strings.TrimSpace(sessionID) == "" {
		return fmt.Errorf("session_id is required")
	}
	deletedIDs, deletedCWDs, err := e.store.DeleteSessionTreeWithCWDs(sessionID)
	if err != nil {
		return err
	}
	var closedSessions []*liveSession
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
	}
	e.pubMu.Unlock()
	for _, sub := range stoppedSubs {
		sub.stop()
	}
	for _, id := range deletedIDs {
		e.publishHost(protocol.SessionEvent{Kind: protocol.EventSessionDeleted, SessionID: id, Timestamp: time.Now().UTC()})
	}
	e.scheduleDeletedSessionCleanup(deletedCWDs, closedSessions)
	if err := e.sweepOrganization(time.Now(), deletedIDs); err != nil {
		slog.Warn("organization cleanup after session deletion", "error", err)
	}
	return nil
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
