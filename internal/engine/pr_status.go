package engine

import (
	"cmp"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

const (
	branchPRCacheTTL       = 60 * time.Second
	branchPRUnavailableTTL = 15 * time.Second
	branchPRCacheLimit     = 256
)

type branchPRCacheEntry struct {
	summary    *protocol.BranchPRSummary
	probeState string
	expiresAt  time.Time
}

type branchPRCache struct {
	mu      sync.Mutex
	entries map[string]branchPRCacheEntry
}

func newBranchPRCache() *branchPRCache {
	return &branchPRCache{entries: make(map[string]branchPRCacheEntry)}
}

func branchPRCacheKey(origin, branch string) string {
	return origin + "\x00" + branch
}

func cloneBranchPRSummary(src *protocol.BranchPRSummary) *protocol.BranchPRSummary {
	if src == nil {
		return nil
	}
	cp := *src
	if len(src.FailedChecks) > 0 {
		cp.FailedChecks = slices.Clone(src.FailedChecks)
	}
	return &cp
}

func (c *branchPRCache) get(origin, branch string, now time.Time) (*protocol.BranchPRSummary, string, bool) {
	if c == nil || origin == "" || branch == "" {
		return nil, "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	ent, ok := c.entries[branchPRCacheKey(origin, branch)]
	if !ok || now.After(ent.expiresAt) {
		return nil, "", false
	}
	return cloneBranchPRSummary(ent.summary), ent.probeState, true
}

func (c *branchPRCache) set(origin, branch string, summary *protocol.BranchPRSummary, probeState string, ttl time.Duration, now time.Time) {
	if c == nil || origin == "" || branch == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= branchPRCacheLimit {
		for k, v := range c.entries {
			if now.After(v.expiresAt) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= branchPRCacheLimit {
			for k := range c.entries {
				delete(c.entries, k)
				break
			}
		}
	}
	c.entries[branchPRCacheKey(origin, branch)] = branchPRCacheEntry{
		summary:    cloneBranchPRSummary(summary),
		probeState: probeState,
		expiresAt:  now.Add(ttl),
	}
}

func (c *branchPRCache) invalidate(origin, branch string) {
	if c == nil || origin == "" || branch == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, branchPRCacheKey(origin, branch))
}

// readLastFetchedAt returns the latest Unix timestamp (seconds) of FETCH_HEAD
// for a standard checkout or linked Git worktree without spawning a subprocess.
func readLastFetchedAt(dir string) int64 {
	if dir == "" {
		return 0
	}
	gitEntry := filepath.Join(dir, ".git")
	info, err := os.Lstat(gitEntry)
	if err != nil {
		return 0
	}
	var dirs []string
	if info.IsDir() {
		dirs = append(dirs, gitEntry)
	} else if info.Mode().IsRegular() {
		raw, rerr := os.ReadFile(gitEntry)
		if rerr != nil {
			return 0
		}
		line := strings.TrimSpace(string(raw))
		if target, ok := strings.CutPrefix(line, "gitdir:"); ok {
			gitDir := strings.TrimSpace(target)
			if !filepath.IsAbs(gitDir) {
				gitDir = filepath.Join(dir, gitDir)
			}
			dirs = append(dirs, gitDir)
			if commonRaw, cerr := os.ReadFile(filepath.Join(gitDir, "commondir")); cerr == nil {
				common := strings.TrimSpace(string(commonRaw))
				if common != "" {
					if !filepath.IsAbs(common) {
						common = filepath.Join(gitDir, common)
					}
					dirs = append(dirs, common)
				}
			}
		}
	}
	var latest int64
	for _, gd := range dirs {
		if fi, serr := os.Stat(filepath.Join(gd, "FETCH_HEAD")); serr == nil && fi.Mode().IsRegular() {
			if ts := fi.ModTime().Unix(); ts > latest {
				latest = ts
			}
		}
	}
	return latest
}

type ghBranchPRItem struct {
	URL               string                 `json:"url"`
	Number            int                    `json:"number"`
	Title             string                 `json:"title"`
	State             string                 `json:"state"`
	IsDraft           bool                   `json:"isDraft"`
	Mergeable         string                 `json:"mergeable"`
	ReviewDecision    string                 `json:"reviewDecision"`
	UpdatedAt         string                 `json:"updatedAt"`
	StatusCheckRollup []protocol.GitHubCheck `json:"statusCheckRollup"`
}

func summarizeBranchPRChecks(checks []protocol.GitHubCheck) (total, passed, failed, pending int, failedNames []string) {
	seenFailed := make(map[string]bool)
	for _, c := range checks {
		val := strings.ToUpper(strings.TrimSpace(cmp.Or(c.Conclusion, c.State, c.Status)))
		switch val {
		case "SUCCESS":
			total++
			passed++
		case "SKIPPED", "NEUTRAL":
			// Non-blocking skipped/neutral checks do not count as pending or failing.
		case "FAILURE", "ERROR", "TIMED_OUT", "CANCELLED", "ACTION_REQUIRED", "STALE", "STARTUP_FAILURE":
			total++
			failed++
			name := strings.TrimSpace(cmp.Or(c.Name, c.Context))
			if name != "" && !seenFailed[name] && len(failedNames) < 5 {
				seenFailed[name] = true
				failedNames = append(failedNames, name)
			}
		default:
			total++
			pending++
		}
	}
	return total, passed, failed, pending, failedNames
}

func selectBranchPR(items []ghBranchPRItem) (*protocol.BranchPRSummary, string) {
	if len(items) == 0 {
		return nil, "none"
	}
	pickLatest := func(wantState string) *ghBranchPRItem {
		var best *ghBranchPRItem
		var bestTime time.Time
		for i := range items {
			it := &items[i]
			if !strings.EqualFold(it.State, wantState) {
				continue
			}
			ts, _ := time.Parse(time.RFC3339, it.UpdatedAt)
			if best == nil || ts.After(bestTime) || (ts.Equal(bestTime) && it.Number > best.Number) {
				best = it
				bestTime = ts
			}
		}
		return best
	}
	chosen := pickLatest("OPEN")
	if chosen == nil {
		chosen = pickLatest("MERGED")
	}
	if chosen == nil {
		return nil, "none"
	}
	u := strings.TrimSpace(chosen.URL)
	if canonical, err := protocol.GitHubURL(u); err == nil {
		u = canonical
	}
	total, passed, failed, pending, failedNames := summarizeBranchPRChecks(chosen.StatusCheckRollup)
	return &protocol.BranchPRSummary{
		URL:           u,
		Number:        chosen.Number,
		Title:         strings.TrimSpace(chosen.Title),
		State:         strings.ToUpper(strings.TrimSpace(chosen.State)),
		IsDraft:       chosen.IsDraft,
		Mergeable:     strings.ToUpper(strings.TrimSpace(chosen.Mergeable)),
		ReviewState:   strings.ToUpper(strings.TrimSpace(chosen.ReviewDecision)),
		ChecksTotal:   total,
		ChecksPassed:  passed,
		ChecksFailed:  failed,
		ChecksPending: pending,
		FailedChecks:  failedNames,
	}, "found"
}

func (e *Engine) handlePRStatus(ctx context.Context, dir string, p protocol.RepositoryRequest, git func(...string) (string, error)) (protocol.RepositoryResult, error) {
	var r protocol.RepositoryResult
	r.LastFetchedAt = readLastFetchedAt(dir)

	branch := strings.TrimSpace(p.Branch)
	if branch == "" {
		if out, err := git("symbolic-ref", "--short", "HEAD"); err == nil {
			branch = strings.TrimSpace(out)
		}
	}
	if branch == "" || branch == "HEAD" {
		r.Detached = true
		r.PRProbeState = "unavailable"
		return r, nil
	}
	r.Branch = branch

	cfgOut, _ := git("config", "--null", "--get-regexp", `^(user\.name|remote\..+\.(url|vcs))$`)
	_, remoteName, remoteURL := parseStatusConfigWithURL(cfgOut)
	r.Remote = remoteName
	r.GitHubOrigin = githubOrigin(remoteURL)
	r.DefaultBranch = resolveRepoDefaultBranch(git)

	if r.GitHubOrigin == "" {
		r.PRProbeState = "unavailable"
		return r, nil
	}
	if r.DefaultBranch != "" && branch == r.DefaultBranch {
		r.PRProbeState = "none"
		return r, nil
	}

	now := time.Now()
	if !p.RefreshGitHub {
		if cached, state, ok := e.prStatusCache.get(r.GitHubOrigin, branch, now); ok {
			r.BranchPR = cached
			r.PRProbeState = state
			return r, nil
		}
	}

	out, err := runGHInDir(ctx, dir, "",
		"pr", "list",
		"--head", branch,
		"--state", "all",
		"--limit", "5",
		"--json", "url,number,title,state,isDraft,mergeable,reviewDecision,statusCheckRollup,updatedAt",
	)
	if err != nil {
		if ctx.Err() == context.Canceled {
			return r, ctx.Err()
		}
		r.PRProbeState = "unavailable"
		e.prStatusCache.set(r.GitHubOrigin, branch, nil, "unavailable", branchPRUnavailableTTL, now)
		return r, nil
	}

	var items []ghBranchPRItem
	if jerr := json.Unmarshal(out, &items); jerr != nil {
		r.PRProbeState = "unavailable"
		e.prStatusCache.set(r.GitHubOrigin, branch, nil, "unavailable", branchPRUnavailableTTL, now)
		return r, nil
	}
	summary, probeState := selectBranchPR(items)
	r.BranchPR = summary
	r.PRProbeState = probeState
	e.prStatusCache.set(r.GitHubOrigin, branch, summary, probeState, branchPRCacheTTL, now)
	return r, nil
}
