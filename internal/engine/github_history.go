package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	_ "image/jpeg"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

const (
	githubCommitFreshTTL   = time.Hour
	githubCommitPRFreshTTL = 7 * 24 * time.Hour
	githubAvatarFreshTTL   = 7 * 24 * time.Hour
	maxCachedGitHubCommits = 5000
	maxCachedGitHubAvatars = 512
)

type githubCommit struct {
	OID                    string
	Author                 struct{ AvatarURL string }
	AssociatedPullRequests struct{ Nodes []struct{ URL string } }
}

type cachedAvatar struct {
	data    []byte
	updated time.Time
}

type cachedGitHubCommit struct {
	AvatarKey string `json:"avatar_key,omitempty"`
	AvatarURL string `json:"avatar_url,omitempty"`
	PullURL   string `json:"pull_url,omitempty"`
	UpdatedAt int64  `json:"updated_at"`
}

// githubHistoryCache persists commit-to-PR/avatar metadata and validated avatar bytes
// inside the Engine data directory so reopening History or restarting avoids network fetches.
type githubHistoryCache struct {
	dir     string
	mu      sync.Mutex
	loaded  bool
	commits map[string]cachedGitHubCommit
	avatars map[string]cachedAvatar
}

func newGitHubHistoryCache(dir string) *githubHistoryCache {
	return &githubHistoryCache{
		dir:     dir,
		commits: make(map[string]cachedGitHubCommit),
		avatars: make(map[string]cachedAvatar),
	}
}

// githubAvatarHosts serves GitHub user pictures and, for commit authors without
// a linked account, the commit's own author picture through GitHub's image proxy.
var githubAvatarHosts = map[string]bool{
	"avatars.githubusercontent.com": true,
	"camo.githubusercontent.com":    true,
}

func isGitHubAvatarURL(u string) bool {
	host, ok := strings.CutPrefix(u, "https://")
	if !ok {
		return false
	}
	host, _, ok = strings.Cut(host, "/")
	return ok && githubAvatarHosts[host]
}

func githubAvatarKey(u string) string {
	sum := sha256.Sum256([]byte(u))
	return hex.EncodeToString(sum[:8])
}

func githubCommitCacheKey(origin, oid string) string {
	return "v2|" + strings.TrimPrefix(origin, "https://github.com/") + "|" + oid
}

func (c *githubHistoryCache) isFresh(entry cachedGitHubCommit, now time.Time) bool {
	if entry.UpdatedAt <= 0 {
		return false
	}
	age := now.Sub(time.Unix(entry.UpdatedAt, 0))
	if entry.PullURL != "" {
		return age < githubCommitPRFreshTTL
	}
	return age < githubCommitFreshTTL
}

func (c *githubHistoryCache) loadLocked() {
	if c.loaded {
		return
	}
	c.loaded = true
	if c.dir == "" {
		return
	}
	data, err := os.ReadFile(filepath.Join(c.dir, "commits.json"))
	if err != nil {
		return
	}
	var saved map[string]cachedGitHubCommit
	if err := json.Unmarshal(data, &saved); err == nil && saved != nil {
		c.commits = saved
	}
}

func (c *githubHistoryCache) saveCommitsLocked() {
	if c.dir == "" {
		return
	}
	if len(c.commits) > maxCachedGitHubCommits {
		type item struct {
			key string
			ts  int64
		}
		all := make([]item, 0, len(c.commits))
		for k, v := range c.commits {
			all = append(all, item{key: k, ts: v.UpdatedAt})
		}
		sort.Slice(all, func(i, j int) bool { return all[i].ts < all[j].ts })
		for _, drop := range all[:len(all)-maxCachedGitHubCommits] {
			delete(c.commits, drop.key)
		}
	}
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return
	}
	data, err := json.Marshal(c.commits)
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(c.dir, "commits-*.tmp")
	if err != nil {
		return
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return
	}
	_ = os.Rename(tmpPath, filepath.Join(c.dir, "commits.json"))
}

func (c *githubHistoryCache) getAvatar(key string) ([]byte, bool) {
	if key == "" {
		return nil, false
	}
	c.mu.Lock()
	if b, ok := c.avatars[key]; ok && time.Since(b.updated) < githubAvatarFreshTTL {
		c.mu.Unlock()
		return b.data, true
	}
	dir := c.dir
	c.mu.Unlock()

	if dir == "" {
		return nil, false
	}
	path := filepath.Join(dir, "avatars", key+".img")
	info, err := os.Stat(path)
	if err != nil || time.Since(info.ModTime()) > githubAvatarFreshTTL {
		return nil, false
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	b, err := readAvatar(f)
	if err != nil {
		return nil, false
	}
	c.mu.Lock()
	c.putAvatarMemLocked(key, b, info.ModTime())
	c.mu.Unlock()
	return b, true
}

func (c *githubHistoryCache) putAvatarMemLocked(key string, b []byte, updated time.Time) {
	if len(c.avatars) >= maxCachedGitHubAvatars {
		for k := range c.avatars {
			delete(c.avatars, k)
			break
		}
	}
	c.avatars[key] = cachedAvatar{data: b, updated: updated}
}

func (c *githubHistoryCache) putAvatar(key string, b []byte) {
	if key == "" || len(b) == 0 {
		return
	}
	c.mu.Lock()
	c.putAvatarMemLocked(key, b, time.Now())
	dir := c.dir
	c.mu.Unlock()

	if dir == "" {
		return
	}
	avDir := filepath.Join(dir, "avatars")
	if err := os.MkdirAll(avDir, 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(avDir, "av-*.tmp")
	if err != nil {
		return
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return
	}
	_ = os.Rename(tmpPath, filepath.Join(avDir, key+".img"))
}

// hydrate fills already-cached PR numbers and avatar bytes synchronously with zero network I/O.
func (c *githubHistoryCache) hydrate(r *protocol.RepositoryResult) {
	if c == nil || r.GitHubOrigin == "" || len(r.History) == 0 {
		return
	}
	c.mu.Lock()
	c.loadLocked()
	now := time.Now()
	avatarIndices := make(map[string][]int)
	for i, rev := range r.History {
		entry, ok := c.commits[githubCommitCacheKey(r.GitHubOrigin, rev.ID)]
		if !ok {
			continue
		}
		// Keep the last verified PR visible while stale metadata is refreshed.
		r.History[i].PullURL = entry.PullURL
		if !c.isFresh(entry, now) {
			continue
		}
		r.History[i].GitHubCached = entry.AvatarKey == ""
		if entry.AvatarKey != "" {
			avatarIndices[entry.AvatarKey] = append(avatarIndices[entry.AvatarKey], i)
		}
	}
	c.mu.Unlock()

	if len(avatarIndices) == 0 {
		return
	}
	remaining := 2 << 20
	for key, idxs := range avatarIndices {
		data, ok := c.getAvatar(key)
		if !ok || len(data) > remaining {
			continue
		}
		if r.Avatars == nil {
			r.Avatars = make(map[string][]byte)
		}
		remaining -= len(data)
		r.Avatars[key] = data
		for _, i := range idxs {
			r.History[i].Avatar = key
			r.History[i].GitHubCached = true
		}
	}
}

func enrichHistory(ctx context.Context, r *protocol.RepositoryResult) error {
	return newGitHubHistoryCache("").enrich(ctx, r, false)
}

// Query exact local commits in bounded batches, serving fresh commit metadata and
// avatar images from the Engine cache whenever available.
func (c *githubHistoryCache) enrich(ctx context.Context, r *protocol.RepositoryResult, refresh bool) error {
	if r.GitHubOrigin == "" {
		return panelError("origin 不是 GitHub 仓库")
	}
	owner, repo, _ := strings.Cut(strings.TrimPrefix(r.GitHubOrigin, "https://github.com/"), "/")
	now := time.Now()

	var missing []int
	avatars := make(map[string][]int)

	c.mu.Lock()
	c.loadLocked()
	for i, rev := range r.History {

		entry, ok := c.commits[githubCommitCacheKey(r.GitHubOrigin, rev.ID)]
		if !refresh && ok && c.isFresh(entry, now) {
			r.History[i].PullURL = entry.PullURL
			if entry.AvatarURL != "" {
				avatars[entry.AvatarURL] = append(avatars[entry.AvatarURL], i)
			}
			continue
		}
		missing = append(missing, i)
	}
	c.mu.Unlock()

	if len(missing) > 0 {
		nowUnix := now.Unix()
		dirty := false
		for start := 0; start < len(missing); start += 50 {
			chunk := missing[start:min(start+50, len(missing))]
			var query strings.Builder
			fmt.Fprintf(&query, `query { repository(owner:%q,name:%q){`, owner, repo)
			for i, idx := range chunk {
				fmt.Fprintf(&query, ` c%d:object(oid:%q){... on Commit{oid author{avatarUrl(size:40)} associatedPullRequests(first:1){nodes{url}}}}`, i, r.History[idx].ID)
			}
			query.WriteString("}}")
			payload, err := json.Marshal(map[string]string{"query": query.String()})
			if err != nil {
				return err
			}
			data, err := runGH(ctx, string(payload), "api", "graphql", "--input", "-")
			if err != nil {
				return err
			}
			var result struct {
				Data   struct{ Repository map[string]*githubCommit }
				Errors []json.RawMessage
			}
			if err := json.Unmarshal(data, &result); err != nil {
				return err
			}
			if len(result.Errors) > 0 || result.Data.Repository == nil {
				return panelError("无法读取 GitHub 提交信息")
			}

			found := make(map[string]*githubCommit, len(result.Data.Repository))
			for _, gc := range result.Data.Repository {
				if gc != nil && gc.OID != "" {
					found[gc.OID] = gc
				}
			}

			c.mu.Lock()
			for _, idx := range chunk {
				oid := r.History[idx].ID
				entry := cachedGitHubCommit{UpdatedAt: nowUnix}
				if gc, ok := found[oid]; ok {
					if nodes := gc.AssociatedPullRequests.Nodes; len(nodes) > 0 {
						if u, err := protocol.GitHubURL(nodes[0].URL); err == nil && strings.Contains(u, "/pull/") {
							entry.PullURL = u
							r.History[idx].PullURL = u
						}
					}
					if u := gc.Author.AvatarURL; isGitHubAvatarURL(u) {
						entry.AvatarURL = u
						entry.AvatarKey = githubAvatarKey(u)
						avatars[u] = append(avatars[u], idx)
					}
				}
				c.commits[githubCommitCacheKey(r.GitHubOrigin, oid)] = entry
				dirty = true
			}
			c.mu.Unlock()
		}
		if dirty {
			c.mu.Lock()
			c.saveCommitsLocked()
			c.mu.Unlock()
		}
	}

	return c.loadAvatars(ctx, r, slices.Collect(maps.Keys(avatars)), func(u, key string) {
		for _, i := range avatars[u] {
			r.History[i].Avatar = key
		}
	})
}

func (c *githubHistoryCache) loadAvatars(ctx context.Context, r *protocol.RepositoryResult, urls []string, loaded func(string, string)) error {
	if len(urls) == 0 {
		return nil
	}

	r.Avatars = make(map[string][]byte)
	// Reserve space for Git metadata and base64 expansion in the 4 MiB RPC frame.
	remaining := 2 << 20
	// Detail requests spend at most one parallel batch on cold avatars.
	// Keep scanning the rest for cache hits, even after the batch fills.
	const parallel = 5
	fetchCtx := ctx
	if r.GitHub != nil {
		var cancel context.CancelFunc
		fetchCtx, cancel = context.WithTimeout(ctx, time.Second)
		defer cancel()
	}
	var toFetch []string
	for _, u := range urls {
		key := githubAvatarKey(u)
		if data, ok := c.getAvatar(key); ok {
			if len(data) <= remaining {
				remaining -= len(data)
				r.Avatars[key] = data
				loaded(u, key)
			}
			continue
		}
		if r.GitHub == nil || len(toFetch) < parallel {
			toFetch = append(toFetch, u)
		}
	}
	if len(toFetch) == 0 {
		return nil
	}

	var wg sync.WaitGroup
	jobs := make(chan string)
	var mu sync.Mutex
	for range min(parallel, len(toFetch)) {
		wg.Go(func() {
			for u := range jobs {
				data, err := githubAvatar(fetchCtx, u)
				if err != nil && fetchCtx.Err() != nil {
					continue
				}
				key := githubAvatarKey(u)
				if err == nil {
					c.putAvatar(key, data)
				}
				mu.Lock()
				if err != nil || len(data) > remaining {
					r.AvatarErrors++
				} else {
					remaining -= len(data)
					r.Avatars[key] = data
					loaded(u, key)
				}
				mu.Unlock()
			}
		})
	}
	for _, u := range toFetch {
		jobs <- u
	}
	close(jobs)
	wg.Wait()
	return ctx.Err()
}

var avatarClient = http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func githubAvatar(ctx context.Context, u string) ([]byte, error) {
	if !isGitHubAvatarURL(u) {
		return nil, panelError("无效的 GitHub 头像地址")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	res, err := avatarClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("avatar HTTP %d", res.StatusCode)
	}
	return readAvatar(res.Body)
}
func readAvatar(src io.Reader) ([]byte, error) {
	const maxAvatarBytes = 128 << 10
	b, err := io.ReadAll(io.LimitReader(src, maxAvatarBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxAvatarBytes {
		return nil, panelError("头像超过 128 KiB")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	if cfg.Width > 512 || cfg.Height > 512 {
		return nil, panelError("头像尺寸过大")
	}
	return b, nil
}
