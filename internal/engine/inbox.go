package engine

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/XGrin/Shoal/internal/protocol"
)

// ListInbox aggregates persisted pending and recently resolved approvals across
// all sessions on this Engine, enriched with session metadata and recent assistant snippets.
func (e *Engine) ListInbox(_ context.Context, params protocol.InboxListParams) (protocol.InboxListResult, error) {
	approvals, err := e.store.ListApprovals(params.Limit)
	if err != nil {
		return protocol.InboxListResult{}, err
	}
	sessions, err := e.store.ListSessionsByParams(protocol.SessionListParams{})
	if err != nil {
		return protocol.InboxListResult{}, err
	}

	sessByID := make(map[string]protocol.Session, len(sessions))
	sessionIDs := make([]string, 0, len(sessions))
	for _, s := range sessions {
		sessByID[s.ID] = s
		sessionIDs = append(sessionIDs, s.ID)
	}
	for _, ap := range approvals {
		if _, ok := sessByID[ap.SessionID]; !ok && ap.SessionID != "" {
			sessionIDs = append(sessionIDs, ap.SessionID)
		}
	}

	snippets, err := e.store.ListLatestAssistantSnippets(sessionIDs)
	if err != nil {
		return protocol.InboxListResult{}, err
	}

	res := protocol.InboxListResult{
		Approvals: make([]protocol.InboxApproval, 0, len(approvals)),
		Digests:   make([]protocol.InboxSessionDigest, 0, len(sessions)),
	}
	for _, ap := range approvals {
		s := sessByID[ap.SessionID]
		res.Approvals = append(res.Approvals, protocol.InboxApproval{
			Approval:      ap,
			SessionTitle:  s.Title,
			WorkspaceID:   s.WorkspaceID,
			Provider:      s.Provider,
			LastAssistant: compactInboxSnippet(snippets[ap.SessionID], 140),
		})
	}
	for _, s := range sessions {
		snip := compactInboxSnippet(snippets[s.ID], 140)
		if snip == "" {
			continue
		}
		res.Digests = append(res.Digests, protocol.InboxSessionDigest{
			SessionID:     s.ID,
			LastAssistant: snip,
			UpdatedAt:     s.UpdatedAt,
		})
	}
	return res, nil
}

func compactInboxSnippet(raw string, maxRunes int) string {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return ""
	}
	s := strings.Join(fields, " ")
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	n := 0
	for _, r := range s {
		if n >= maxRunes-1 {
			b.WriteRune('…')
			break
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}
