package engine

import (
	"bufio"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/storage"
)

const (
	composerIndexTTL        = 8 * time.Second
	composerIndexMaxRoots   = 8
	composerIndexMaxEntries = 100000
	composerMaxResults      = 100
)

type composerIndexEntry struct {
	value string
	lower string
}

type composerIndexCacheEntry struct {
	entries   []composerIndexEntry
	expiresAt time.Time
	lastUsed  time.Time
}

type composerIndexFlight struct {
	done    chan struct{}
	entries []composerIndexEntry
	err     error
	waiters int
	cancel  context.CancelFunc
}

type composerFileIndexCache struct {
	mu         sync.Mutex
	ttl        time.Duration
	maxRoots   int
	maxEntries int
	now        func() time.Time
	buildFn    func(ctx context.Context, root string, maxEntries int) ([]composerIndexEntry, error)
	entries    map[string]*composerIndexCacheEntry
	inFlight   map[string]*composerIndexFlight
}

func newComposerFileIndexCache() *composerFileIndexCache {
	return &composerFileIndexCache{
		ttl:        composerIndexTTL,
		maxRoots:   composerIndexMaxRoots,
		maxEntries: composerIndexMaxEntries,
		now:        time.Now,
		buildFn:    buildComposerFileIndex,
		entries:    make(map[string]*composerIndexCacheEntry),
		inFlight:   make(map[string]*composerIndexFlight),
	}
}

func (c *composerFileIndexCache) get(ctx, baseCtx context.Context, root string) ([]composerIndexEntry, error) {
	key := canonicalPathKey(root)
	if key == "" {
		key = filepath.Clean(root)
	}

	c.mu.Lock()
	now := c.now()
	if ce, ok := c.entries[key]; ok {
		if now.Before(ce.expiresAt) {
			ce.lastUsed = now
			entries := ce.entries
			c.mu.Unlock()
			return entries, nil
		}
		delete(c.entries, key)
	}
	flight, joined := c.inFlight[key]
	if joined {
		flight.waiters++
		c.mu.Unlock()
	} else {
		buildCtx, buildCancel := context.WithTimeout(baseCtx, 2*time.Second)
		flight = &composerIndexFlight{
			done:    make(chan struct{}),
			waiters: 1,
			cancel:  buildCancel,
		}
		c.inFlight[key] = flight
		c.mu.Unlock()

		go func() {
			defer buildCancel()
			entries, err := c.buildFn(buildCtx, root, c.maxEntries)
			c.mu.Lock()
			if c.inFlight[key] == flight {
				delete(c.inFlight, key)
			}
			if err == nil {
				c.storeLocked(key, entries, c.now())
			}
			flight.entries = entries
			flight.err = err
			close(flight.done)
			c.mu.Unlock()
		}()
	}

	select {
	case <-flight.done:
		return flight.entries, flight.err
	case <-ctx.Done():
		c.mu.Lock()
		flight.waiters--
		lastWaiter := flight.waiters == 0
		if lastWaiter {
			flight.cancel()
			if c.inFlight[key] == flight {
				delete(c.inFlight, key)
			}
		}
		c.mu.Unlock()
		if errors.Is(ctx.Err(), context.DeadlineExceeded) && lastWaiter {
			<-flight.done
			return flight.entries, context.DeadlineExceeded
		}
		return nil, ctx.Err()
	}
}

func (c *composerFileIndexCache) storeLocked(key string, entries []composerIndexEntry, now time.Time) {
	for k, ce := range c.entries {
		if !now.Before(ce.expiresAt) {
			delete(c.entries, k)
		}
	}
	if _, exists := c.entries[key]; !exists && len(c.entries) >= c.maxRoots {
		var oldestKey string
		var oldestTime time.Time
		for k, ce := range c.entries {
			if oldestKey == "" || ce.lastUsed.Before(oldestTime) {
				oldestKey = k
				oldestTime = ce.lastUsed
			}
		}
		if oldestKey != "" {
			delete(c.entries, oldestKey)
		}
	}
	c.entries[key] = &composerIndexCacheEntry{
		entries:   entries,
		expiresAt: now.Add(c.ttl),
		lastUsed:  now,
	}
}

func composerGitEnv() []string {
	env := slices.DeleteFunc(os.Environ(), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(key) {
		case "GIT_CEILING_DIRECTORIES", "GIT_DISCOVERY_ACROSS_FILESYSTEM",
			"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE",
			"GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE":
			return true
		}
		return false
	})
	return append(env, "LC_ALL=C", "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
}

func hasDotPathSegment(rel string) bool {
	for seg := range strings.SplitSeq(rel, "/") {
		if strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}

func isIgnoredWalkDir(name string) bool {
	switch name {
	case "node_modules", "vendor", "build", "dist", "target", "__pycache__", "Pods", "DerivedData":
		return true
	default:
		return false
	}
}

func buildComposerFileIndex(ctx context.Context, root string, maxEntries int) ([]composerIndexEntry, error) {
	if entries, ok, err := buildComposerGitIndex(ctx, root, maxEntries); ok {
		return entries, err
	}
	return buildComposerWalkIndex(ctx, root, maxEntries)
}

func buildComposerGitIndex(ctx context.Context, root string, maxEntries int) ([]composerIndexEntry, bool, error) {
	cmd := exec.CommandContext(ctx, "git",
		"--no-pager",
		"--literal-pathspecs",
		"-C", root,
		"-c", "core.fsmonitor=false",
		"ls-files", "-z", "--cached", "--others", "--exclude-standard",
	)
	cmd.Env = composerGitEnv()
	cmd.Stderr = io.Discard

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, nil
	}
	if err := cmd.Start(); err != nil {
		return nil, false, nil
	}

	var entries []composerIndexEntry
	seenDirs := make(map[string]struct{})
	reader := bufio.NewReaderSize(stdout, 64*1024)
	capped := false

	for {
		if ctx.Err() != nil {
			break
		}
		raw, readErr := reader.ReadString(0)
		if rel := strings.TrimSuffix(raw, "\x00"); rel != "" {
			if !strings.ContainsAny(rel, "\r\n") && !hasDotPathSegment(rel) {
				info, statErr := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
				if statErr == nil && info.Mode()&os.ModeSymlink == 0 {
					for i := 0; i < len(rel); i++ {
						if rel[i] != '/' {
							continue
						}
						dir := rel[:i+1]
						if _, ok := seenDirs[dir]; ok {
							continue
						}
						seenDirs[dir] = struct{}{}
						entries = append(entries, composerIndexEntry{value: dir, lower: strings.ToLower(dir)})
						if len(entries) >= maxEntries {
							capped = true
							break
						}
					}
					if !capped {
						if info.IsDir() {
							dir := rel + "/"
							if _, ok := seenDirs[dir]; !ok {
								seenDirs[dir] = struct{}{}
								entries = append(entries, composerIndexEntry{value: dir, lower: strings.ToLower(dir)})
							}
						} else {
							entries = append(entries, composerIndexEntry{value: rel, lower: strings.ToLower(rel)})
						}
						if len(entries) >= maxEntries {
							capped = true
						}
					}
				}
			}
		}
		if capped || readErr != nil {
			break
		}
	}

	_ = stdout.Close()
	waitErr := cmd.Wait()

	if ctx.Err() != nil {
		// Caller budget expires before buildCtx's 2s budget, so get() stops the
		// build via cancel; keep entries read so far and let get() decide whether
		// to return them (on deadline) or discard them (on cancel).
		return entries, true, ctx.Err()
	}
	if capped {
		return entries, true, nil
	}
	if waitErr != nil {
		return nil, false, nil
	}
	if len(entries) == 0 && hasNonDotChild(root) {
		return nil, false, nil
	}
	return entries, true, nil
}

func hasNonDotChild(root string) bool {
	entries, err := os.ReadDir(root)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), ".") {
			return true
		}
	}
	return false
}

func buildComposerWalkIndex(ctx context.Context, root string, maxEntries int) ([]composerIndexEntry, error) {
	var entries []composerIndexEntry
	visited := 0
	maxVisited := maxEntries * 2
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if path == root {
			return err
		}
		visited++
		if visited > maxVisited || len(entries) >= maxEntries {
			return fs.SkipAll
		}
		if err != nil || d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		name := d.Name()
		if strings.HasPrefix(name, ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() && isIgnoredWalkDir(name) {
			return fs.SkipDir
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			rel += "/"
		}
		if !strings.ContainsAny(rel, "\r\n") {
			entries = append(entries, composerIndexEntry{value: rel, lower: strings.ToLower(rel)})
		}
		return nil
	})
	return entries, err
}

func matchComposerEntries(entries []composerIndexEntry, q string) []protocol.Completion {
	scopedDir := protocol.ResolveComposerDirScope(q, func(dirPrefix string) bool {
		for _, entry := range entries {
			if strings.HasPrefix(entry.lower, dirPrefix) {
				return true
			}
		}
		return false
	})
	type scoredEntry struct {
		value string
		score int
	}
	var matched []scoredEntry
	for _, entry := range entries {
		score, ok := protocol.ScoreComposerPath(entry.value, entry.lower, q, scopedDir)
		if !ok {
			continue
		}
		matched = append(matched, scoredEntry{value: entry.value, score: score})
	}
	slices.SortFunc(matched, func(a, b scoredEntry) int {
		if a.score != b.score {
			if a.score > b.score {
				return -1
			}
			return 1
		}
		if len(a.value) != len(b.value) {
			if len(a.value) < len(b.value) {
				return -1
			}
			return 1
		}
		return strings.Compare(a.value, b.value)
	})
	if len(matched) > composerMaxResults {
		matched = matched[:composerMaxResults]
	}
	out := make([]protocol.Completion, len(matched))
	for i, m := range matched {
		out[i] = protocol.Completion{Value: m.value}
	}
	return out
}

type commandSource interface {
	Commands(context.Context, string) ([]protocol.Completion, error)
}

// Resolve paths from registered Engine objects only. The client supplies a
// search term, never a directory to enumerate.
func (e *Engine) Complete(ctx context.Context, p protocol.CompletionParams) ([]protocol.Completion, error) {
	if len(p.Query) > 1024 || (p.Trigger != "@" && p.Trigger != "/" && p.Trigger != "$" && p.Trigger != "#") {
		return nil, errors.New("invalid completion query")
	}
	timeout := 2 * time.Second
	if p.Trigger == "#" {
		timeout = composerGitHubTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var root string
	var source commandSource
	if p.SessionID != "" {
		sess, err := e.store.GetSession(p.SessionID)
		if err != nil {
			return nil, err
		}
		if sess.WorkspaceID != p.WorkspaceID {
			return nil, errors.New("workspace mismatch")
		}
		root = sess.CWD
		e.liveMu.Lock()
		ls := e.live[p.SessionID]
		e.liveMu.Unlock()
		if ls != nil {
			ls.mu.Lock()
			if ls.provider == p.Provider {
				source, _ = ls.providerSess.(commandSource)
			}
			ls.mu.Unlock()
		}
	}
	if root == "" && p.WorkspaceID != "" {
		ws, err := e.store.GetWorkspace(p.WorkspaceID)
		if err != nil {
			if p.SessionID != "" && errors.Is(err, storage.ErrNotFound) {
				ws = protocol.Workspace{}
			} else {
				return nil, err
			}
		}
		root = ws.RootPath
		if p.SessionID == "" && p.WorktreePath != "" {
			root, err = registeredCheckout(ctx, root, p.WorktreePath)
			if err != nil {
				return nil, err
			}
		}
	}
	var out []protocol.Completion
	q := strings.ToLower(p.Query)
	if p.Trigger == "#" {
		return e.completeGitHub(ctx, root, p)
	}
	if p.Trigger == "@" {
		if root == "" {
			return nil, nil
		}
		entries, err := e.composerIndex.get(ctx, e.baseCtx, root)
		out = matchComposerEntries(entries, q)
		if err != nil && errors.Is(err, context.DeadlineExceeded) && len(out) > 0 {
			return out, nil
		}
		return out, err
	}
	if source == nil {
		source, _ = e.adapters[p.Provider].(commandSource)
	}
	if prefix, ok := strings.CutPrefix(p.Provider.SkillPrefix(), "/"); ok && p.Trigger == "/" {
		q = strings.TrimPrefix(q, prefix)
	}
	seen := make(map[string]bool)
	if source != nil {
		commands, err := source.Commands(ctx, root)
		if err != nil {
			return nil, err
		}
		for _, v := range commands {
			if v.Skill && seen[v.Value] {
				continue
			}
			if (p.Trigger != "$" || v.Skill) && strings.Contains(strings.ToLower(v.Value+" "+v.Detail), q) {
				if v.Skill {
					seen[v.Value] = true
				}
				out = append(out, v)
			}
		}
	}
	if root != "" {
		base, err := os.OpenRoot(root)
		if err == nil {
			defer base.Close()
			dirs := []string{".agents/skills"}
			if p.Provider == protocol.ProviderPi {
				dirs = append(dirs, ".pi/skills")
			}
			for _, dir := range dirs {
				entries, err := fs.ReadDir(base.FS(), dir)
				if err != nil {
					continue
				}
				for _, entry := range entries {
					if seen[entry.Name()] || !entry.IsDir() || !strings.Contains(strings.ToLower(entry.Name()), q) {
						continue
					}
					if info, err := base.Stat(filepath.Join(dir, entry.Name(), "SKILL.md")); err == nil && info.Mode().IsRegular() {
						seen[entry.Name()] = true
						out = append(out, protocol.Completion{Value: entry.Name(), Skill: true})
					}
				}
			}
		} else if len(out) == 0 && !os.IsNotExist(err) {
			return nil, err
		}
	}
	return out, nil
}
