package ui

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

const (
	ghCompletionFreshTTL   = 30 * time.Second
	ghCompletionMaxResults = 15
	ghCompletionMaxRepos   = 32
	ghCompletionMaxScopes  = 64
	ghCompletionMaxKnown   = 128
	ghCompletionMaxQueries = 32
)

// ghWorkspaceScope identifies the local workspace checkout used to resolve an
// implicit "#" query (when no explicit owner/repo# prefix is typed). Sessions
// sharing a WorkspaceID on the same host share the same Git repository.
type ghWorkspaceScope struct {
	hostID       string
	workspaceID  string
	sessionID    string // populated only when workspaceID == ""
	worktreePath string // populated only when workspaceID == "" && sessionID == ""
}

func makeGHWorkspaceScope(hostID string, p protocol.CompletionParams) ghWorkspaceScope {
	if p.WorkspaceID != "" {
		return ghWorkspaceScope{hostID: hostID, workspaceID: p.WorkspaceID}
	}
	if p.SessionID != "" {
		return ghWorkspaceScope{hostID: hostID, sessionID: p.SessionID}
	}
	return ghWorkspaceScope{hostID: hostID, worktreePath: p.WorktreePath}
}

type ghRepoKey struct {
	hostID    string
	repoLower string
}

type ghKnownItem struct {
	item      protocol.Completion
	fetchedAt time.Time
}

type ghQueryCacheEntry struct {
	items     []protocol.Completion
	fetchedAt time.Time
}

type ghRepoCache struct {
	displayRepo string
	recent      []protocol.Completion
	recentAt    time.Time
	known       []ghKnownItem
	queries     map[string]ghQueryCacheEntry
	lastUsed    time.Time
}

type ghScopeEntry struct {
	repoLower   string
	displayRepo string
	lastUsed    time.Time
}

// ghCompletionCache holds host- and repository-scoped GitHub "#" completion
// candidates on the shell App so reopening "#" or narrowing a query displays
// cached candidates immediately while refreshing or looking up older items
// asynchronously. All methods run on the UI goroutine.
type ghCompletionCache struct {
	hostGen map[string]uint64
	scopes  map[ghWorkspaceScope]ghScopeEntry
	repos   map[ghRepoKey]*ghRepoCache
}

type ghCacheLookup struct {
	items       []protocol.Completion
	displayRepo string
	needsRemote bool
}

func (a *App) githubCompletionCache() *ghCompletionCache {
	shell := a.shellApp()
	if shell.ghCompletionCache == nil {
		shell.ghCompletionCache = &ghCompletionCache{}
	}
	return shell.ghCompletionCache
}

// purgeGitHubCompletionsForHost drops all cached GitHub completion entries for
// hostID and invalidates any in-flight completion responses from that host.
func (a *App) purgeGitHubCompletionsForHost(hostID string) {
	if hostID == "" {
		return
	}
	a.githubCompletionCache().purgeHost(hostID)
}

func (c *ghCompletionCache) hostGeneration(hostID string) uint64 {
	if c == nil || c.hostGen == nil {
		return 0
	}
	return c.hostGen[hostID]
}

func (c *ghCompletionCache) purgeHost(hostID string) {
	if c == nil || hostID == "" {
		return
	}
	if c.hostGen == nil {
		c.hostGen = make(map[string]uint64)
	}
	c.hostGen[hostID]++
	for k := range c.scopes {
		if k.hostID == hostID {
			delete(c.scopes, k)
		}
	}
	for k := range c.repos {
		if k.hostID == hostID {
			delete(c.repos, k)
		}
	}
}

func (c *ghCompletionCache) lookup(hostID string, scope ghWorkspaceScope, explicitRepo, rawQuery string, now time.Time) ghCacheLookup {
	if c == nil || hostID == "" {
		return ghCacheLookup{needsRemote: true}
	}
	q := strings.TrimSpace(rawQuery)
	qLower := strings.ToLower(q)

	var repoLower, displayRepo string
	if explicitRepo != "" {
		repoLower = strings.ToLower(explicitRepo)
		displayRepo = explicitRepo
	} else if sc, ok := c.scopes[scope]; ok {
		sc.lastUsed = now
		c.scopes[scope] = sc
		repoLower = sc.repoLower
		displayRepo = sc.displayRepo
	} else {
		return ghCacheLookup{needsRemote: true}
	}

	bucket := c.repos[ghRepoKey{hostID: hostID, repoLower: repoLower}]
	if bucket == nil {
		return ghCacheLookup{displayRepo: displayRepo, needsRemote: true}
	}
	bucket.lastUsed = now
	if bucket.displayRepo != "" {
		displayRepo = bucket.displayRepo
	}

	// 1. Exact query hit.
	if ent, ok := bucket.queries[qLower]; ok {
		fresh := now.Sub(ent.fetchedAt) < ghCompletionFreshTTL
		if qLower == "" {
			_, isStatus := githubCompletionStatusItem(ent.items)
			if fresh && (!isStatus || len(bucket.known) == 0) {
				return ghCacheLookup{
					items:       slices.Clone(ent.items),
					displayRepo: displayRepo,
					needsRemote: false,
				}
			}
			// Stale empty query: reuse valid items while refreshing in the background;
			// never flash a stale status sentinel (such as Empty) before refreshing.
			if !isStatus && len(ent.items) > 0 {
				return ghCacheLookup{
					items:       slices.Clone(ent.items),
					displayRepo: displayRepo,
					needsRemote: true,
				}
			}
		} else {
			// Non-empty query hit: merge the cached remote snapshot with the latest
			// locally known matches so items loaded by later queries are never hidden
			// by an older Empty or partial snapshot, while preserving remote-only
			// hits and deduplicating by item key.
			remoteValid := refreshGHItemsFromKnown(ent.items, bucket.known)
			merged := mergeGHQueryResults(remoteValid, bucket.known, bucket.recent, q, qLower, now)
			if len(merged) > 0 {
				return ghCacheLookup{
					items:       merged,
					displayRepo: displayRepo,
					needsRemote: !fresh,
				}
			}
			if fresh {
				return ghCacheLookup{
					items:       slices.Clone(ent.items),
					displayRepo: displayRepo,
					needsRemote: false,
				}
			}
			// Stale empty snapshot with no local matches: show loading while refreshing.
			return ghCacheLookup{
				displayRepo: displayRepo,
				needsRemote: true,
			}
		}
	}

	// 2. Empty query ("#" or "owner/repo#"): reuse recent list (or known items fallback).
	if qLower == "" {
		if len(bucket.recent) > 0 {
			fresh := !bucket.recentAt.IsZero() && now.Sub(bucket.recentAt) < ghCompletionFreshTTL
			return ghCacheLookup{
				items:       slices.Clone(bucket.recent),
				displayRepo: displayRepo,
				needsRemote: !fresh,
			}
		}
		if len(bucket.known) > 0 {
			fallback := make([]protocol.Completion, 0, min(len(bucket.known), ghCompletionMaxResults))
			for _, k := range bucket.known {
				fallback = append(fallback, k.item)
				if len(fallback) >= ghCompletionMaxResults {
					break
				}
			}
			return ghCacheLookup{
				items:       fallback,
				displayRepo: displayRepo,
				needsRemote: true,
			}
		}
		return ghCacheLookup{displayRepo: displayRepo, needsRemote: true}
	}

	// 3. Number or keyword query: filter locally cached items immediately.
	filtered, exactNumFresh := filterGHKnownItems(bucket.known, bucket.recent, q, qLower, now)
	return ghCacheLookup{
		items:       filtered,
		displayRepo: displayRepo,
		needsRemote: !exactNumFresh,
	}
}

func (c *ghCompletionCache) record(
	hostID string,
	scope ghWorkspaceScope,
	explicitRepo, rawQuery string,
	rawItems []protocol.Completion,
	now time.Time,
) (display []protocol.Completion, displayRepo string) {
	if hostID == "" {
		return slices.Clone(rawItems), explicitRepo
	}
	q := strings.TrimSpace(rawQuery)
	qLower := strings.ToLower(q)

	statusItem, isStatus := githubCompletionStatusItem(rawItems)
	resolvedRepo := resolveGHCompletionRepo(explicitRepo, rawItems)

	if isStatus && statusItem.Status == protocol.CompletionStatusNoRemote && explicitRepo == "" {
		if c != nil {
			delete(c.scopes, scope)
		}
		return slices.Clone(rawItems), ""
	}

	// Transient or environment errors must not be cached in queries so retries re-check.
	if isStatus && statusItem.Status != protocol.CompletionStatusEmpty {
		if resolvedRepo == "" && c != nil && explicitRepo == "" {
			if sc, ok := c.scopes[scope]; ok {
				resolvedRepo = sc.displayRepo
			}
		}
		return slices.Clone(rawItems), resolvedRepo
	}

	if c == nil {
		return slices.Clone(rawItems), resolvedRepo
	}

	repoKeyStr := strings.ToLower(resolvedRepo)
	if repoKeyStr == "" {
		if explicitRepo != "" {
			repoKeyStr = strings.ToLower(explicitRepo)
			resolvedRepo = explicitRepo
		} else if sc, ok := c.scopes[scope]; ok {
			repoKeyStr = sc.repoLower
			resolvedRepo = sc.displayRepo
		} else {
			repoKeyStr = "\x00scope:" + scope.workspaceID + "\x00" + scope.sessionID + "\x00" + scope.worktreePath
		}
	}

	if explicitRepo == "" {
		c.setScope(scope, repoKeyStr, resolvedRepo, now)
	}
	bucket := c.getOrCreateBucket(ghRepoKey{hostID: hostID, repoLower: repoKeyStr}, resolvedRepo, now)

	if (isStatus && statusItem.Status == protocol.CompletionStatusEmpty) || len(rawItems) == 0 {
		if qLower == "" {
			bucket.recent = nil
			bucket.recentAt = now
			bucket.setQuery("", rawItems, now)
			return slices.Clone(rawItems), bucket.displayRepo
		}
		// Record the remote Empty snapshot, then return any matching local items
		// so partial-word/substring matches remain visible and future known items
		// are also merged dynamically on lookup.
		bucket.setQuery(qLower, rawItems, now)
		localMatches, _ := filterGHKnownItems(bucket.known, bucket.recent, q, qLower, now)
		if len(localMatches) > 0 {
			return localMatches, bucket.displayRepo
		}
		return slices.Clone(rawItems), bucket.displayRepo
	}

	valid := make([]protocol.Completion, 0, len(rawItems))
	for _, it := range rawItems {
		if it.Status != "" || it.Number <= 0 || it.Detail == "" {
			continue
		}
		valid = append(valid, it)
	}
	if len(valid) == 0 {
		return slices.Clone(rawItems), bucket.displayRepo
	}

	bucket.mergeKnown(valid, now)

	if qLower == "" {
		bucket.recent = slices.Clone(valid)
		bucket.recentAt = now
		bucket.setQuery("", valid, now)
		return slices.Clone(valid), bucket.displayRepo
	}

	// Store the remote snapshot in queries[qLower] and merge dynamically with
	// bucket.known on lookup so later-arriving matches are never hidden while
	// remote-only hits and deduplication are preserved.
	bucket.setQuery(qLower, valid, now)
	merged := mergeGHQueryResults(valid, bucket.known, bucket.recent, q, qLower, now)
	return merged, bucket.displayRepo
}

func (c *ghCompletionCache) setScope(scope ghWorkspaceScope, repoLower, displayRepo string, now time.Time) {
	if c.scopes == nil {
		c.scopes = make(map[ghWorkspaceScope]ghScopeEntry)
	}
	if _, exists := c.scopes[scope]; !exists && len(c.scopes) >= ghCompletionMaxScopes {
		var oldestKey ghWorkspaceScope
		var oldestTime time.Time
		first := true
		for k, v := range c.scopes {
			if first || v.lastUsed.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.lastUsed
				first = false
			}
		}
		if !first {
			delete(c.scopes, oldestKey)
		}
	}
	c.scopes[scope] = ghScopeEntry{
		repoLower:   repoLower,
		displayRepo: displayRepo,
		lastUsed:    now,
	}
}

func (c *ghCompletionCache) getOrCreateBucket(key ghRepoKey, displayRepo string, now time.Time) *ghRepoCache {
	if c.repos == nil {
		c.repos = make(map[ghRepoKey]*ghRepoCache)
	}
	if b, ok := c.repos[key]; ok {
		b.lastUsed = now
		if displayRepo != "" {
			b.displayRepo = displayRepo
		}
		return b
	}
	if len(c.repos) >= ghCompletionMaxRepos {
		var oldestKey ghRepoKey
		var oldestTime time.Time
		first := true
		for k, b := range c.repos {
			if first || b.lastUsed.Before(oldestTime) {
				oldestKey = k
				oldestTime = b.lastUsed
				first = false
			}
		}
		if !first {
			delete(c.repos, oldestKey)
		}
	}
	b := &ghRepoCache{
		displayRepo: displayRepo,
		queries:     make(map[string]ghQueryCacheEntry),
		lastUsed:    now,
	}
	c.repos[key] = b
	return b
}

func (b *ghRepoCache) setQuery(qLower string, items []protocol.Completion, now time.Time) {
	if b.queries == nil {
		b.queries = make(map[string]ghQueryCacheEntry)
	}
	if _, exists := b.queries[qLower]; !exists && len(b.queries) >= ghCompletionMaxQueries {
		var oldestKey string
		var oldestTime time.Time
		first := true
		for k, v := range b.queries {
			if first || v.fetchedAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.fetchedAt
				first = false
			}
		}
		if !first {
			delete(b.queries, oldestKey)
		}
	}
	b.queries[qLower] = ghQueryCacheEntry{
		items:     slices.Clone(items),
		fetchedAt: now,
	}
}

func (b *ghRepoCache) mergeKnown(valid []protocol.Completion, now time.Time) {
	if len(valid) == 0 {
		return
	}
	next := make([]ghKnownItem, 0, min(len(valid)+len(b.known), ghCompletionMaxKnown))
	seen := make(map[string]struct{}, len(valid)+len(b.known))
	for _, it := range valid {
		key := ghItemKey(it)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		next = append(next, ghKnownItem{item: it, fetchedAt: now})
		if len(next) >= ghCompletionMaxKnown {
			b.known = next
			return
		}
	}
	for _, prev := range b.known {
		key := ghItemKey(prev.item)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		next = append(next, prev)
		if len(next) >= ghCompletionMaxKnown {
			break
		}
	}
	b.known = next
}

func resolveGHCompletionRepo(explicitRepo string, items []protocol.Completion) string {
	for _, it := range items {
		if r := strings.TrimSpace(it.Repo); r != "" {
			return r
		}
	}
	if explicitRepo != "" {
		return explicitRepo
	}
	for _, it := range items {
		if it.URL != "" {
			if r := githubRepoFromCanonicalURL(it.URL); r != "" {
				return r
			}
		}
	}
	return ""
}

func hasValidGHCompletions(items []protocol.Completion) bool {
	for _, it := range items {
		if it.Status == "" && it.Number > 0 && it.Detail != "" {
			return true
		}
	}
	return false
}

func ghItemKey(it protocol.Completion) string {
	if it.URL != "" {
		return strings.ToLower(it.URL)
	}
	if it.Number > 0 {
		return strconv.Itoa(it.Number)
	}
	return it.Value
}

func parseGHPositiveNumber(q string) (int, bool) {
	if q == "" || len(q) > 9 {
		return 0, false
	}
	for i := 0; i < len(q); i++ {
		if q[i] < '0' || q[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(q)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

func isGHWordBoundary(b byte) bool {
	return b == ' ' || b == '\t' || b == '(' || b == '[' || b == '{' || b == '/' || b == ':' || b == '-' || b == '_'
}

func filterGHKnownItems(
	known []ghKnownItem,
	recent []protocol.Completion,
	q, qLower string,
	now time.Time,
) ([]protocol.Completion, bool) {
	if len(known) == 0 || qLower == "" {
		return nil, false
	}
	recentIdx := make(map[string]int, len(recent))
	for i, it := range recent {
		recentIdx[ghItemKey(it)] = i
	}
	num, isNumeric := parseGHPositiveNumber(q)

	type scored struct {
		item      protocol.Completion
		rank      int
		recentPos int
	}
	var matched []scored
	exactNumFresh := false

	for _, k := range known {
		it := k.item
		numStr := strconv.Itoa(it.Number)
		titleLower := strings.ToLower(it.Detail)
		rank := 0
		if isNumeric {
			switch {
			case it.Number == num:
				rank = 100
				if now.Sub(k.fetchedAt) < ghCompletionFreshTTL {
					exactNumFresh = true
				}
			case strings.HasPrefix(numStr, q):
				rank = 80
			case strings.Contains(numStr, q):
				rank = 60
			case strings.Contains(titleLower, qLower):
				rank = 40
			}
		} else {
			if idx := strings.Index(titleLower, qLower); idx >= 0 {
				if idx == 0 || isGHWordBoundary(titleLower[idx-1]) {
					rank = 80
				} else {
					rank = 60
				}
			} else if strings.Contains(numStr, qLower) {
				rank = 40
			}
		}
		if rank == 0 {
			continue
		}
		pos := len(recent) + 1
		if p, ok := recentIdx[ghItemKey(it)]; ok {
			pos = p
		}
		matched = append(matched, scored{item: it, rank: rank, recentPos: pos})
	}
	if len(matched) == 0 {
		return nil, false
	}
	slices.SortFunc(matched, func(a, b scored) int {
		if c := cmp.Compare(b.rank, a.rank); c != 0 {
			return c
		}
		if c := cmp.Compare(a.recentPos, b.recentPos); c != 0 {
			return c
		}
		return cmp.Compare(b.item.Number, a.item.Number)
	})
	if len(matched) > ghCompletionMaxResults {
		matched = matched[:ghCompletionMaxResults]
	}
	out := make([]protocol.Completion, len(matched))
	for i, m := range matched {
		out[i] = m.item
	}
	return out, exactNumFresh
}

func refreshGHItemsFromKnown(items []protocol.Completion, known []ghKnownItem) []protocol.Completion {
	if len(items) == 0 {
		return nil
	}
	var byKey map[string]protocol.Completion
	if len(known) > 0 {
		byKey = make(map[string]protocol.Completion, len(known))
		for _, k := range known {
			byKey[ghItemKey(k.item)] = k.item
		}
	}
	var out []protocol.Completion
	for _, it := range items {
		if it.Status != "" || it.Number <= 0 || it.Detail == "" {
			continue
		}
		if latest, ok := byKey[ghItemKey(it)]; ok {
			out = append(out, latest)
		} else {
			out = append(out, it)
		}
	}
	return out
}

func mergeGHQueryResults(
	remote []protocol.Completion,
	known []ghKnownItem,
	recent []protocol.Completion,
	q, qLower string,
	now time.Time,
) []protocol.Completion {
	local, _ := filterGHKnownItems(known, recent, q, qLower, now)
	if len(remote) == 0 {
		return local
	}
	out := make([]protocol.Completion, 0, min(len(remote)+len(local), ghCompletionMaxResults))
	seen := make(map[string]struct{}, len(remote)+len(local))
	add := func(it protocol.Completion) bool {
		key := ghItemKey(it)
		if _, dup := seen[key]; dup {
			return false
		}
		seen[key] = struct{}{}
		out = append(out, it)
		return len(out) >= ghCompletionMaxResults
	}
	if num, isNumeric := parseGHPositiveNumber(q); isNumeric && len(local) > 0 && local[0].Number == num && remote[0].Number != num {
		if add(local[0]) {
			return out
		}
	}
	for _, it := range remote {
		if add(it) {
			return out
		}
	}
	for _, it := range local {
		if add(it) {
			return out
		}
	}
	return out
}
