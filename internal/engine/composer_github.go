package engine

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/XGrin/Shoal/internal/protocol"
)

const (
	composerGitHubTimeout      = 5 * time.Second
	composerGitHubCacheTTL     = 30 * time.Second
	composerGitHubOriginTTL    = 15 * time.Second
	composerGitHubCacheMaxSize = 128
	composerGitHubMaxResults   = 15
	composerGitHubMaxQueryLen  = 256
)

type composerGitHubCacheEntry struct {
	items     []protocol.Completion
	expiresAt time.Time
	lastUsed  time.Time
}

type composerGitHubOriginEntry struct {
	owner     string
	name      string
	expiresAt time.Time
}

type composerGitHubCache struct {
	mu       sync.Mutex
	ttl      time.Duration
	now      func() time.Time
	runGHFn  func(ctx context.Context, args ...string) (stdout, stderr []byte, err error)
	originFn func(ctx context.Context, root string) string
	entries  map[string]*composerGitHubCacheEntry
	origins  map[string]composerGitHubOriginEntry
}

func newComposerGitHubCache() *composerGitHubCache {
	return &composerGitHubCache{
		ttl:      composerGitHubCacheTTL,
		now:      time.Now,
		runGHFn:  runGHQuery,
		originFn: lookupGitHubOriginRepo,
		entries:  make(map[string]*composerGitHubCacheEntry),
		origins:  make(map[string]composerGitHubOriginEntry),
	}
}

func (c *composerGitHubCache) get(key string) ([]protocol.Completion, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	ent, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	if !now.Before(ent.expiresAt) {
		delete(c.entries, key)
		return nil, false
	}
	ent.lastUsed = now
	return slices.Clone(ent.items), true
}

func (c *composerGitHubCache) set(key string, items []protocol.Completion) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	for k, ent := range c.entries {
		if !now.Before(ent.expiresAt) {
			delete(c.entries, k)
		}
	}
	if _, exists := c.entries[key]; !exists && len(c.entries) >= composerGitHubCacheMaxSize {
		var oldestKey string
		var oldestTime time.Time
		for k, ent := range c.entries {
			if oldestKey == "" || ent.lastUsed.Before(oldestTime) {
				oldestKey = k
				oldestTime = ent.lastUsed
			}
		}
		if oldestKey != "" {
			delete(c.entries, oldestKey)
		}
	}
	c.entries[key] = &composerGitHubCacheEntry{
		items:     slices.Clone(items),
		expiresAt: now.Add(c.ttl),
		lastUsed:  now,
	}
}

func (c *composerGitHubCache) resolveOrigin(ctx context.Context, root string) (owner, name string, ok bool) {
	if root == "" {
		return "", "", false
	}
	key := canonicalPathKey(root)
	if key == "" {
		key = filepath.Clean(root)
	}
	c.mu.Lock()
	now := c.now()
	if ent, found := c.origins[key]; found && now.Before(ent.expiresAt) {
		c.mu.Unlock()
		return ent.owner, ent.name, ent.owner != "" && ent.name != ""
	}
	originFn := c.originFn
	c.mu.Unlock()

	raw := originFn(ctx, root)
	if ctx.Err() != nil {
		return "", "", false
	}
	owner, name, ok = protocol.ParseGitHubRepo(raw)

	c.mu.Lock()
	if len(c.origins) >= 64 {
		for k, v := range c.origins {
			if !now.Before(v.expiresAt) {
				delete(c.origins, k)
			}
		}
	}
	c.origins[key] = composerGitHubOriginEntry{
		owner:     owner,
		name:      name,
		expiresAt: c.now().Add(composerGitHubOriginTTL),
	}
	c.mu.Unlock()
	return owner, name, ok
}

func lookupGitHubOriginRepo(ctx context.Context, root string) string {
	cmd := exec.CommandContext(ctx, "git", "--no-pager", "-C", root, "remote", "get-url", "origin")
	cmd.Env = composerGitEnv()
	cmd.Stderr = io.Discard
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	origin := githubOrigin(string(out))
	if origin == "" {
		return ""
	}
	return strings.TrimPrefix(origin, "https://github.com/")
}

func runGHQuery(ctx context.Context, args ...string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GH_HOST=github.com", "GH_PAGER=cat", "GH_NO_UPDATE_NOTIFIER=1")
	var stdout, stderr bytes.Buffer
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, err
	}
	errPipe, err := cmd.StderrPipe()
	if err != nil {
		return nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}

	var wg sync.WaitGroup
	var errReadErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, errReadErr = io.Copy(&stderr, io.LimitReader(errPipe, 64*1024))
	}()

	b, readErr := io.ReadAll(io.LimitReader(pipe, panelLimit+1))
	wg.Wait()
	_ = errReadErr

	if readErr != nil || len(b) > panelLimit {
		_ = pipe.Close()
		_ = cmd.Wait()
		if readErr != nil {
			return nil, stderr.Bytes(), readErr
		}
		return nil, stderr.Bytes(), errors.New("GitHub response exceeded 1 MB")
	}
	stdout.Write(b)
	if err := cmd.Wait(); err != nil {
		return stdout.Bytes(), stderr.Bytes(), err
	}
	return stdout.Bytes(), stderr.Bytes(), nil
}

func isGHAuthError(stderr string) bool {
	lower := strings.ToLower(stderr)
	for _, pat := range []string{
		"gh auth login",
		"not logged into any github hosts",
		"authentication required",
		"bad credentials",
		"http 401",
		"to get started with github cli",
		"no oauth token",
	} {
		if strings.Contains(lower, pat) {
			return true
		}
	}
	return false
}

type ghCompletionNode struct {
	TypeName  string `json:"__typename"`
	Number    int    `json:"number"`
	Title     string `json:"title"`
	State     string `json:"state"`
	IsDraft   bool   `json:"isDraft"`
	URL       string `json:"url"`
	UpdatedAt string `json:"updatedAt"`
}

func (e *Engine) completeGitHub(ctx context.Context, root string, p protocol.CompletionParams) ([]protocol.Completion, error) {
	query := strings.TrimSpace(p.Query)
	if len(query) > composerGitHubMaxQueryLen || strings.IndexFunc(query, unicode.IsControl) >= 0 {
		return nil, errors.New("invalid GitHub completion query")
	}

	var owner, name string
	explicitRepo := strings.TrimSpace(p.Repo) != ""
	if explicitRepo {
		var ok bool
		owner, name, ok = protocol.ParseGitHubRepo(p.Repo)
		if !ok {
			return []protocol.Completion{{Status: protocol.CompletionStatusInvalidRepo}}, nil
		}
	} else {
		var ok bool
		owner, name, ok = e.composerGitHub.resolveOrigin(ctx, root)
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.Canceled) {
				return nil, context.Canceled
			}
			return []protocol.Completion{{Status: protocol.CompletionStatusTimeout}}, nil
		}
		if !ok {
			return []protocol.Completion{{Status: protocol.CompletionStatusNoRemote}}, nil
		}
	}

	displayRepo := owner + "/" + name
	cacheKey := fmt.Sprintf("%s\x00%t\x00%s", strings.ToLower(displayRepo), explicitRepo, strings.ToLower(query))
	if cached, ok := e.composerGitHub.get(cacheKey); ok {
		return cached, nil
	}

	num, isNumeric := parsePositiveIssueNumber(query)
	args := buildGHCompletionGraphQLArgs(owner, name, query, num, isNumeric)

	stdout, stderr, err := e.composerGitHub.runGHFn(ctx, args...)
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return []protocol.Completion{{Status: protocol.CompletionStatusGHMissing, Repo: displayRepo}}, nil
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, context.Canceled
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return []protocol.Completion{{Status: protocol.CompletionStatusTimeout, Repo: displayRepo}}, nil
		}
		if isGHAuthError(string(stderr)) {
			return []protocol.Completion{{Status: protocol.CompletionStatusGHUnauthenticated, Repo: displayRepo}}, nil
		}
		// GraphQL may still return partial data (e.g., exact issue number NOT_FOUND
		// alongside valid recent issues/search results). Only fail when there is no
		// usable JSON data payload.
		if len(stdout) == 0 {
			return []protocol.Completion{{
				Status: protocol.CompletionStatusError,
				Repo:   displayRepo,
				Detail: summarizeGHError(string(stderr)),
			}}, nil
		}
	}

	items, resolvedRepo, parseErr := parseGHCompletionResponse(stdout, owner, name, query, num, isNumeric, explicitRepo)
	if parseErr != nil {
		if err != nil {
			if isGHAuthError(string(stderr)) {
				return []protocol.Completion{{Status: protocol.CompletionStatusGHUnauthenticated, Repo: displayRepo}}, nil
			}
			return []protocol.Completion{{
				Status: protocol.CompletionStatusError,
				Repo:   displayRepo,
				Detail: summarizeGHError(string(stderr)),
			}}, nil
		}
		return []protocol.Completion{{Status: protocol.CompletionStatusError, Repo: displayRepo}}, nil
	}
	if resolvedRepo != "" {
		displayRepo = resolvedRepo
	}
	if len(items) == 0 {
		items = []protocol.Completion{{Status: protocol.CompletionStatusEmpty, Repo: displayRepo}}
	}
	e.composerGitHub.set(cacheKey, items)
	return items, nil
}

func parsePositiveIssueNumber(q string) (int, bool) {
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

func buildGHCompletionGraphQLArgs(owner, name, query string, num int, isNumeric bool) []string {
	switch {
	case query == "":
		const gql = `query($owner: String!, $name: String!) {
  repository(owner: $owner, name: $name) {
    nameWithOwner
    issues(first: 10, orderBy: {field: UPDATED_AT, direction: DESC}) {
      nodes { __typename number title state url updatedAt }
    }
    pullRequests(first: 10, orderBy: {field: UPDATED_AT, direction: DESC}) {
      nodes { __typename number title state isDraft url updatedAt }
    }
  }
}`
		return []string{
			"api", "graphql",
			"-f", "query=" + gql,
			"-f", "owner=" + owner,
			"-f", "name=" + name,
		}

	case isNumeric:
		const gql = `query($owner: String!, $name: String!, $num: Int!, $q: String!) {
  repository(owner: $owner, name: $name) {
    nameWithOwner
    exact: issueOrPullRequest(number: $num) {
      __typename
      ... on Issue { number title state url updatedAt }
      ... on PullRequest { number title state isDraft url updatedAt }
    }
    issues(first: 25, orderBy: {field: UPDATED_AT, direction: DESC}) {
      nodes { __typename number title state url updatedAt }
    }
    pullRequests(first: 25, orderBy: {field: UPDATED_AT, direction: DESC}) {
      nodes { __typename number title state isDraft url updatedAt }
    }
  }
  search(query: $q, type: ISSUE, first: 10) {
    nodes {
      __typename
      ... on Issue { number title state url updatedAt }
      ... on PullRequest { number title state isDraft url updatedAt }
    }
  }
}`
		return []string{
			"api", "graphql",
			"-f", "query=" + gql,
			"-f", "owner=" + owner,
			"-f", "name=" + name,
			"-F", fmt.Sprintf("num=%d", num),
			"-f", "q=" + fmt.Sprintf("repo:%s/%s %s", owner, name, query),
		}

	default:
		const gql = `query($owner: String!, $name: String!, $q: String!) {
  repository(owner: $owner, name: $name) {
    nameWithOwner
  }
  search(query: $q, type: ISSUE, first: 15) {
    nodes {
      __typename
      ... on Issue { number title state url updatedAt }
      ... on PullRequest { number title state isDraft url updatedAt }
    }
  }
}`
		return []string{
			"api", "graphql",
			"-f", "query=" + gql,
			"-f", "owner=" + owner,
			"-f", "name=" + name,
			"-f", "q=" + fmt.Sprintf("repo:%s/%s %s", owner, name, query),
		}
	}
}

func parseGHCompletionResponse(data []byte, owner, name, query string, num int, isNumeric, explicitRepo bool) ([]protocol.Completion, string, error) {
	var resp struct {
		Data *struct {
			Repository *struct {
				NameWithOwner string            `json:"nameWithOwner"`
				Exact         *ghCompletionNode `json:"exact"`
				Issues        *struct {
					Nodes []ghCompletionNode `json:"nodes"`
				} `json:"issues"`
				PullRequests *struct {
					Nodes []ghCompletionNode `json:"nodes"`
				} `json:"pullRequests"`
			} `json:"repository"`
			Search *struct {
				Nodes []ghCompletionNode `json:"nodes"`
			} `json:"search"`
		} `json:"data"`
		Errors []struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(data, &resp); err != nil || resp.Data == nil {
		return nil, "", errors.New("invalid GraphQL response")
	}

	// Only fail on non-NOT_FOUND GraphQL errors when we have no usable data.
	if resp.Data.Repository == nil && (resp.Data.Search == nil || len(resp.Data.Search.Nodes) == 0) {
		for _, ge := range resp.Errors {
			if ge.Type == "NOT_FOUND" {
				return nil, owner + "/" + name, nil
			}
		}
		if len(resp.Errors) > 0 {
			return nil, "", errors.New(resp.Errors[0].Message)
		}
		return nil, owner + "/" + name, nil
	}

	displayRepo := owner + "/" + name
	if resp.Data.Repository != nil && resp.Data.Repository.NameWithOwner != "" {
		if _, _, ok := protocol.ParseGitHubRepo(resp.Data.Repository.NameWithOwner); ok {
			displayRepo = resp.Data.Repository.NameWithOwner
		}
	}
	expectedPrefix := "https://github.com/" + strings.ToLower(owner+"/"+name) + "/"

	type rankedItem struct {
		item      protocol.Completion
		rank      int
		updatedAt string
	}
	seen := make(map[string]int)
	var ranked []rankedItem

	addNode := func(n ghCompletionNode, baseRank int) {
		if n.Number <= 0 || strings.TrimSpace(n.Title) == "" {
			return
		}
		canonical, err := protocol.GitHubURL(n.URL)
		if err != nil || !strings.HasPrefix(canonical, expectedPrefix) {
			return
		}
		kind := "issue"
		if strings.EqualFold(n.TypeName, "PullRequest") || strings.Contains(canonical, "/pull/") {
			kind = "pr"
		}
		state := strings.ToUpper(strings.TrimSpace(n.State))
		if kind == "pr" && state == "OPEN" && n.IsDraft {
			state = "DRAFT"
		}
		rank := baseRank
		if isNumeric {
			numStr := strconv.Itoa(n.Number)
			switch {
			case n.Number == num:
				rank = 100
			case strings.HasPrefix(numStr, query):
				rank = 80
			case strings.Contains(numStr, query):
				rank = 60
			default:
				rank = min(rank, 40)
			}
		}
		val := fmt.Sprintf("#%d", n.Number)
		if explicitRepo {
			val = fmt.Sprintf("%s#%d", displayRepo, n.Number)
		}
		comp := protocol.Completion{
			Value:  val,
			Detail: strings.TrimSpace(n.Title),
			Kind:   kind,
			Number: n.Number,
			State:  state,
			URL:    canonical,
			Repo:   displayRepo,
		}
		if idx, exists := seen[canonical]; exists {
			if rank > ranked[idx].rank {
				ranked[idx].rank = rank
			}
			return
		}
		seen[canonical] = len(ranked)
		ranked = append(ranked, rankedItem{item: comp, rank: rank, updatedAt: n.UpdatedAt})
	}

	if resp.Data.Repository != nil {
		if resp.Data.Repository.Exact != nil {
			addNode(*resp.Data.Repository.Exact, 100)
		}
		if resp.Data.Repository.Issues != nil {
			for _, n := range resp.Data.Repository.Issues.Nodes {
				if isNumeric && !strings.Contains(strconv.Itoa(n.Number), query) && !strings.Contains(strings.ToLower(n.Title), strings.ToLower(query)) {
					continue
				}
				addNode(n, 50)
			}
		}
		if resp.Data.Repository.PullRequests != nil {
			for _, n := range resp.Data.Repository.PullRequests.Nodes {
				if isNumeric && !strings.Contains(strconv.Itoa(n.Number), query) && !strings.Contains(strings.ToLower(n.Title), strings.ToLower(query)) {
					continue
				}
				addNode(n, 50)
			}
		}
	}
	if resp.Data.Search != nil {
		for _, n := range resp.Data.Search.Nodes {
			addNode(n, 45)
		}
	}

	slices.SortFunc(ranked, func(a, b rankedItem) int {
		if c := cmp.Compare(b.rank, a.rank); c != 0 {
			return c
		}
		if c := strings.Compare(b.updatedAt, a.updatedAt); c != 0 {
			return c
		}
		return cmp.Compare(b.item.Number, a.item.Number)
	})
	if len(ranked) > composerGitHubMaxResults {
		ranked = ranked[:composerGitHubMaxResults]
	}
	out := make([]protocol.Completion, len(ranked))
	for i, r := range ranked {
		out[i] = r.item
	}
	return out, displayRepo, nil
}

func summarizeGHError(stderr string) string {
	for line := range strings.SplitSeq(stderr, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			if len(line) > 160 {
				return line[:160]
			}
			return line
		}
	}
	return ""
}
