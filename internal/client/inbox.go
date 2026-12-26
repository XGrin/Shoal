package client

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/rpcclient"
)

// InboxApprovalItem is a pending blocking approval surfaced in the Overview triage queue.
type InboxApprovalItem struct {
	Approval      Approval
	SessionKey    SessionKey
	SessionTitle  string
	Provider      Provider
	LastAssistant string
	RiskTier      ApprovalRisk // normalized to RiskSafe / RiskRisky / RiskDestructive
	HostKind      HostKind
	HostOffline   bool
}

// InboxDeliveryItem represents a recently completed session ready for review/acceptance.
type InboxDeliveryItem struct {
	SessionKey    SessionKey
	SessionTitle  string
	Provider      Provider
	HostName      string
	HostKind      HostKind
	HostOffline   bool
	WorkspaceName string
	Branch        string
	LastAssistant string
	DiffFiles     int
	Additions     int
	Deletions     int
	UpdatedAt     time.Time
}

// InboxFailureItem represents a session in an error state requiring user triage.
type InboxFailureItem struct {
	SessionKey    SessionKey
	SessionTitle  string
	Provider      Provider
	HostName      string
	HostKind      HostKind
	HostOffline   bool
	WorkspaceName string
	ErrorMessage  string
	UpdatedAt     time.Time
}

// InboxResolvedItem records a historical approval decision or delivery acceptance.
type InboxResolvedItem struct {
	ID            string
	SessionKey    SessionKey
	SessionTitle  string
	Provider      Provider
	HostName      string
	HostKind      HostKind
	HostOffline   bool
	WorkspaceName string
	ToolName      string
	Command       string
	RiskTier      ApprovalRisk
	Decision      ApprovalDecision
	ResolvedAt    time.Time
}

// InboxSnapshot is the cross-host aggregated view consumed by Overview & Inbox.
type InboxSnapshot struct {
	Approvals  []InboxApprovalItem
	Deliveries []InboxDeliveryItem
	Failures   []InboxFailureItem
	Resolved   []InboxResolvedItem
	FetchedAt  time.Time
}

// PendingCount returns the total number of actionable items in the Review queue.
func (s InboxSnapshot) PendingCount() int {
	return len(s.Approvals) + len(s.Deliveries) + len(s.Failures)
}

var destructiveCommandTokens = []string{
	"rm -rf", "rm -fr", "rm -r ", "git reset --hard", "git push --force", "git push -f",
	"git clean -fd", "git clean -fx", "git clean -f", "drop table", "drop database",
	"truncate table", "mkfs.", "dd if=", "chmod -r 777", "sudo rm", "shutdown", "reboot",
	"kill -9", "pkill -9",
}

var safeCommandPrefixes = []string{
	"go test", "go vet", "go list", "go version", "go env",
	"git status", "git diff", "git log", "git branch", "git show",
	"ls", "pwd", "cat ", "head ", "tail ", "wc ", "rg ", "grep ", "find ",
	"pytest", "npm test", "pnpm test", "yarn test", "cargo test", "cargo check",
}

var safeToolNames = []string{
	"read", "glob", "grep", "search", "list", "inspect", "view",
}

// ClassifyApprovalRisk normalizes an Approval into the canonical three-tier model:
// RiskSafe, RiskRisky, or RiskDestructive.
func ClassifyApprovalRisk(ap Approval) ApprovalRisk {
	switch ap.Risk {
	case RiskSafe:
		return RiskSafe
	case RiskDestructive:
		return RiskDestructive
	case RiskRisky:
		return RiskRisky
	}

	cmd := strings.ToLower(strings.TrimSpace(ap.Command))
	tool := strings.ToLower(strings.TrimSpace(ap.ToolName))

	for _, tok := range destructiveCommandTokens {
		if strings.Contains(cmd, tok) {
			return RiskDestructive
		}
	}
	if ap.Risk == RiskHigh {
		if strings.Contains(cmd, "rm ") || strings.Contains(cmd, "delete") || strings.Contains(cmd, "purge") || strings.Contains(cmd, "force") {
			return RiskDestructive
		}
		return RiskRisky
	}

	if cmd != "" && !strings.ContainsAny(cmd, ";|&><`$") {
		for _, pref := range safeCommandPrefixes {
			if cmd == strings.TrimSpace(pref) || strings.HasPrefix(cmd, pref) {
				return RiskSafe
			}
		}
	}
	if cmd == "" && tool != "" {
		for _, safeTool := range safeToolNames {
			if tool == safeTool || strings.HasPrefix(tool, safeTool+"_") {
				return RiskSafe
			}
		}
	}
	return RiskRisky
}

// IsBatchEligible enforces the strict security boundary: ONLY pending approvals
// classified as RiskSafe may enter batch selection or batch approval.
func IsBatchEligible(ap Approval) bool {
	if ap.Decision != ApprovalPending {
		return false
	}
	return ClassifyApprovalRisk(ap) == RiskSafe
}

// ListInbox aggregates cross-host inbox data across all configured hosts.
// Connected hosts are queried via inbox.list; offline hosts contribute cached
// resolved records marked HostOffline=true (read-only).
func (c *EngineClient) ListInbox(ctx context.Context) (InboxSnapshot, error) {
	type hostTarget struct {
		host      Host
		rpc       *rpcclient.Client
		wsByID    map[string]Workspace
		sessions  []Session
		lastInbox *protocol.InboxListResult
	}

	c.mu.Lock()
	targets := make([]hostTarget, 0, len(c.hostOrder))
	for _, id := range c.hostOrder {
		hc := c.hosts[id]
		if hc == nil {
			continue
		}
		wsMap := make(map[string]Workspace, len(hc.workspaces))
		for k, v := range hc.workspaces {
			wsMap[k] = v
		}
		sessList := make([]Session, 0, len(hc.sessionOrder))
		for _, sid := range hc.sessionOrder {
			if sc := hc.sessions[sid]; sc != nil {
				sessList = append(sessList, sc.session)
			}
		}
		var rpc *rpcclient.Client
		if hc.host.ConnState == ConnConnected {
			rpc = hc.rpc
		}
		targets = append(targets, hostTarget{
			host:      hc.host,
			rpc:       rpc,
			wsByID:    wsMap,
			sessions:  sessList,
			lastInbox: hc.lastInbox,
		})
	}
	c.mu.Unlock()

	results := make([]*protocol.InboxListResult, len(targets))
	var wg sync.WaitGroup
	for i, t := range targets {
		if t.rpc == nil {
			results[i] = t.lastInbox
			continue
		}
		wg.Add(1)
		go func(idx int, tgt hostTarget) {
			defer wg.Done()
			callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
			defer cancel()
			res, err := tgt.rpc.ListInbox(callCtx, protocol.InboxListParams{Limit: 200})
			if err != nil {
				results[idx] = tgt.lastInbox
				return
			}
			results[idx] = &res
			c.mu.Lock()
			if hc := c.hosts[tgt.host.ID]; hc != nil {
				cp := res
				hc.lastInbox = &cp
			}
			c.mu.Unlock()
		}(i, t)
	}
	wg.Wait()

	now := time.Now().UTC()
	snap := InboxSnapshot{FetchedAt: now}
	for i, t := range targets {
		offline := t.host.ConnState != ConnConnected
		res := results[i]
		digestBySession := make(map[string]protocol.InboxSessionDigest)
		if res != nil {
			for _, d := range res.Digests {
				digestBySession[d.SessionID] = d
			}
			for _, ia := range res.Approvals {
				ws := t.wsByID[ia.WorkspaceID]
				ap := convertProtocolApproval(ia.Approval, t.host, ws)
				tier := ClassifyApprovalRisk(ap)
				key := SessionKey{HostID: t.host.ID, SessionID: ap.SessionID}
				if ap.Decision == ApprovalPending {
					if offline {
						continue
					}
					snap.Approvals = append(snap.Approvals, InboxApprovalItem{
						Approval:      ap,
						SessionKey:    key,
						SessionTitle:  ia.SessionTitle,
						Provider:      ia.Provider,
						LastAssistant: ia.LastAssistant,
						RiskTier:      tier,
						HostKind:      t.host.Kind,
						HostOffline:   false,
					})
				} else {
					resolvedAt := ap.CreatedAt
					if ap.ResolvedAt != nil && !ap.ResolvedAt.IsZero() {
						resolvedAt = *ap.ResolvedAt
					}
					snap.Resolved = append(snap.Resolved, InboxResolvedItem{
						ID:            ap.ID,
						SessionKey:    key,
						SessionTitle:  ia.SessionTitle,
						Provider:      ia.Provider,
						HostName:      t.host.Name,
						HostKind:      t.host.Kind,
						HostOffline:   offline,
						WorkspaceName: ap.WorkspaceName,
						ToolName:      ap.ToolName,
						Command:       ap.Command,
						RiskTier:      tier,
						Decision:      ap.Decision,
						ResolvedAt:    resolvedAt,
					})
				}
			}
		}

		for _, sess := range t.sessions {
			if sess.ParentSessionID != "" || sess.SideParentSessionID != "" {
				continue
			}
			wsName := t.wsByID[sess.WorkspaceID].Name
			key := sess.Key()
			if sess.State == SessionError {
				snap.Failures = append(snap.Failures, InboxFailureItem{
					SessionKey:    key,
					SessionTitle:  sess.Title,
					Provider:      sess.Provider,
					HostName:      t.host.Name,
					HostKind:      t.host.Kind,
					HostOffline:   offline,
					WorkspaceName: wsName,
					ErrorMessage:  sess.ErrorMessage,
					UpdatedAt:     sess.UpdatedAt,
				})
				continue
			}
			if sess.State == SessionIdle && !offline && !sess.UpdatedAt.IsZero() && now.Sub(sess.UpdatedAt) <= 24*time.Hour {
				d := digestBySession[sess.ID]
				if d.LastAssistant != "" {
					snap.Deliveries = append(snap.Deliveries, InboxDeliveryItem{
						SessionKey:    key,
						SessionTitle:  sess.Title,
						Provider:      sess.Provider,
						HostName:      t.host.Name,
						HostKind:      t.host.Kind,
						HostOffline:   offline,
						WorkspaceName: wsName,
						Branch:        sess.Branch,
						LastAssistant: d.LastAssistant,
						UpdatedAt:     sess.UpdatedAt,
					})
				}
			}
		}
	}

	sortInboxSnapshot(&snap)
	return snap, nil
}

// ListInbox builds a cross-host InboxSnapshot from MockClient's in-memory sessions.
func (m *MockClient) ListInbox(_ context.Context) (InboxSnapshot, error) {
	return BuildInboxSnapshotFromCachedClient(m), nil
}

// BuildInboxSnapshot queries InboxClient when available, or falls back to
// inspecting Hosts/Sessions/SessionDetail on any Client implementation.
func BuildInboxSnapshot(ctx context.Context, c Client) (InboxSnapshot, error) {
	if ic, ok := c.(InboxClient); ok {
		return ic.ListInbox(ctx)
	}
	return BuildInboxSnapshotFromCachedClient(c), nil
}

// BuildInboxSnapshotFromCachedClient constructs an InboxSnapshot directly from
// a Client's in-memory Hosts/Workspaces/Sessions/SessionDetail methods.
func BuildInboxSnapshotFromCachedClient(c Client) InboxSnapshot {
	now := time.Now().UTC()
	snap := InboxSnapshot{FetchedAt: now}
	if c == nil {
		return snap
	}
	for _, h := range c.Hosts() {
		offline := h.ConnState != ConnConnected
		wsByID := make(map[string]Workspace)
		for _, ws := range c.Workspaces(h.ID) {
			wsByID[ws.ID] = ws
		}
		for _, sess := range c.Sessions(h.ID, "") {
			if sess.ParentSessionID != "" || sess.SideParentSessionID != "" {
				continue
			}
			key := sess.Key()
			wsName := wsByID[sess.WorkspaceID].Name
			_, items, diffs, err := c.SessionDetail(key)
			if err != nil {
				items = nil
				diffs = nil
			}
			lastAssistant := latestAssistantSnippet(items)

			for _, it := range items {
				if it.Kind != ItemApproval || it.Approval == nil {
					continue
				}
				ap := *it.Approval
				if ap.HostID == "" {
					ap.HostID = h.ID
				}
				if ap.HostName == "" {
					ap.HostName = h.Name
				}
				if ap.SessionID == "" {
					ap.SessionID = sess.ID
				}
				if ap.WorkspaceName == "" {
					ap.WorkspaceName = wsName
				}
				if ap.CreatedAt.IsZero() {
					ap.CreatedAt = sess.UpdatedAt
				}
				tier := ClassifyApprovalRisk(ap)
				if ap.Decision == ApprovalPending {
					if offline {
						continue
					}
					snap.Approvals = append(snap.Approvals, InboxApprovalItem{
						Approval:      ap,
						SessionKey:    key,
						SessionTitle:  sess.Title,
						Provider:      sess.Provider,
						LastAssistant: lastAssistant,
						RiskTier:      tier,
						HostKind:      h.Kind,
						HostOffline:   false,
					})
				} else {
					resolvedAt := ap.CreatedAt
					if ap.ResolvedAt != nil && !ap.ResolvedAt.IsZero() {
						resolvedAt = *ap.ResolvedAt
					}
					snap.Resolved = append(snap.Resolved, InboxResolvedItem{
						ID:            ap.ID,
						SessionKey:    key,
						SessionTitle:  sess.Title,
						Provider:      sess.Provider,
						HostName:      h.Name,
						HostKind:      h.Kind,
						HostOffline:   offline,
						WorkspaceName: ap.WorkspaceName,
						ToolName:      ap.ToolName,
						Command:       ap.Command,
						RiskTier:      tier,
						Decision:      ap.Decision,
						ResolvedAt:    resolvedAt,
					})
				}
			}

			if sess.State == SessionError {
				snap.Failures = append(snap.Failures, InboxFailureItem{
					SessionKey:    key,
					SessionTitle:  sess.Title,
					Provider:      sess.Provider,
					HostName:      h.Name,
					HostKind:      h.Kind,
					HostOffline:   offline,
					WorkspaceName: wsName,
					ErrorMessage:  sess.ErrorMessage,
					UpdatedAt:     sess.UpdatedAt,
				})
				continue
			}

			if sess.State == SessionIdle && !offline && (len(diffs) > 0 || (!sess.UpdatedAt.IsZero() && now.Sub(sess.UpdatedAt) <= 24*time.Hour && lastAssistant != "")) {
				adds, dels := 0, 0
				for _, df := range diffs {
					adds += df.Additions
					dels += df.Deletions
				}
				snap.Deliveries = append(snap.Deliveries, InboxDeliveryItem{
					SessionKey:    key,
					SessionTitle:  sess.Title,
					Provider:      sess.Provider,
					HostName:      h.Name,
					HostKind:      h.Kind,
					HostOffline:   offline,
					WorkspaceName: wsName,
					Branch:        sess.Branch,
					LastAssistant: lastAssistant,
					DiffFiles:     len(diffs),
					Additions:     adds,
					Deletions:     dels,
					UpdatedAt:     sess.UpdatedAt,
				})
			}
		}
	}
	sortInboxSnapshot(&snap)
	return snap
}

func latestAssistantSnippet(items []Item) string {
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Kind == ItemAssistantMessage && strings.TrimSpace(items[i].Markdown) != "" {
			fields := strings.Fields(items[i].Markdown)
			s := strings.Join(fields, " ")
			if utf8.RuneCountInString(s) <= 140 {
				return s
			}
			var b strings.Builder
			n := 0
			for _, r := range s {
				if n >= 139 {
					b.WriteRune('…')
					break
				}
				b.WriteRune(r)
				n++
			}
			return b.String()
		}
	}
	return ""
}

func sortInboxSnapshot(snap *InboxSnapshot) {
	// Blocking approvals: oldest waiting first (longest wait at top), tie-break by ID.
	slices.SortStableFunc(snap.Approvals, func(a, b InboxApprovalItem) int {
		if c := a.Approval.CreatedAt.Compare(b.Approval.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.Approval.ID, b.Approval.ID)
	})
	// Deliveries & failures: most recent first.
	slices.SortStableFunc(snap.Deliveries, func(a, b InboxDeliveryItem) int {
		return b.UpdatedAt.Compare(a.UpdatedAt)
	})
	slices.SortStableFunc(snap.Failures, func(a, b InboxFailureItem) int {
		return b.UpdatedAt.Compare(a.UpdatedAt)
	})
	// Resolved history: newest first.
	slices.SortStableFunc(snap.Resolved, func(a, b InboxResolvedItem) int {
		if c := b.ResolvedAt.Compare(a.ResolvedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
}
