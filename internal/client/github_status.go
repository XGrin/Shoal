package client

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// GitHubStatusCache is owned by the UI thread. Only the writer touches disk
// after startup. Keep repository names and session identifiers out of the file.
type GitHubStatusCache struct {
	path     string
	salt     string
	entries  map[string]map[string]string
	writer   sync.Mutex
	pending  sync.WaitGroup
	saved    uint64
	revision uint64
}

type githubStatusFile struct {
	Salt    string
	Entries map[string]map[string]string
}

func (s *PrefsStore) GitHubStatuses() (*GitHubStatusCache, error) {
	if s == nil || s.path == "" {
		return nil, nil
	}
	c := &GitHubStatusCache{salt: rand.Text(), path: filepath.Join(filepath.Dir(s.path), "github-status.json"), entries: make(map[string]map[string]string)}
	b, err := os.ReadFile(c.path)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	var data githubStatusFile
	// A malformed derived cache is rebuilt by the next successful refresh.
	if json.Unmarshal(b, &data) == nil && data.Salt != "" && data.Entries != nil {
		c.salt, c.entries = data.Salt, data.Entries
	}
	return c, nil
}

func (c *GitHubStatusCache) hash(v string) string {
	h := sha256.Sum256([]byte(c.salt + v))
	return hex.EncodeToString(h[:])
}

func (c *GitHubStatusCache) scope(engine string, k SessionKey) string {
	return c.hash(k.HostID) + c.hash(k.SessionID) + c.hash(engine)
}

func (c *GitHubStatusCache) Lookup(engine string, k SessionKey, url string) string {
	if c == nil {
		return ""
	}
	return c.entries[c.scope(engine, k)][c.hash(url)]
}

func (c *GitHubStatusCache) Update(engine string, k SessionKey, states map[string]string, failed func(error)) {
	if c == nil || k.SessionID == "" || k.HostID == "" {
		return
	}
	scope := c.scope(engine, k)
	next := make(map[string]string)
	for url, state := range states {
		switch state {
		case "OPEN", "MERGED", "CLOSED", "COMPLETED", "NOT_PLANNED", "DUPLICATE", "DRAFT", "UNAVAILABLE":
			next[c.hash(url)] = state
		}
	}
	if maps.Equal(next, c.entries[scope]) {
		return
	}
	if len(next) == 0 {
		delete(c.entries, scope)
	} else {
		c.entries[scope] = next
	}
	c.save(failed)
}

// Reconcile only against a connected host's authoritative session list.
func (c *GitHubStatusCache) Reconcile(host Host, sessions []Session, failed func(error)) {
	if c == nil || len(c.entries) == 0 || host.ConnState != ConnConnected {
		return
	}
	prefix := c.hash(host.ID)
	live := make(map[string]Session)
	for _, ss := range sessions {
		if len(ss.GitHub) > 0 {
			live[c.scope(host.EngineID, ss.Key())] = ss
		}
	}
	changed := false
	for scope, states := range c.entries {
		if !strings.HasPrefix(scope, prefix) {
			continue
		}
		ss, ok := live[scope]
		if !ok {
			delete(c.entries, scope)
			changed = true
			continue
		}
		keep := make(map[string]string)
		for _, url := range ss.GitHub {
			hash := c.hash(url)
			if state := states[hash]; state != "" {
				keep[hash] = state
			}
		}
		if len(keep) != len(states) {
			c.entries[scope] = keep
			changed = true
		}
	}
	if changed {
		c.save(failed)
	}
}

func (c *GitHubStatusCache) Forget(k SessionKey, failed func(error)) {
	if c == nil {
		return
	}
	prefix := c.hash(k.HostID)
	if k.SessionID != "" {
		prefix += c.hash(k.SessionID)
	}
	n := len(c.entries)
	for scope := range c.entries {
		if strings.HasPrefix(scope, prefix) {
			delete(c.entries, scope)
		}
	}
	if n != len(c.entries) {
		c.save(failed)
	}
}

func (c *GitHubStatusCache) save(failed func(error)) {
	// Inner maps are immutable. A later snapshot can supersede an earlier write.
	snapshot := githubStatusFile{Salt: c.salt, Entries: maps.Clone(c.entries)}
	c.revision++
	rev := c.revision
	c.pending.Add(1)
	go func() {
		defer c.pending.Done()
		c.writer.Lock()
		defer c.writer.Unlock()
		if rev <= c.saved {
			return
		}
		if err := writeLocalJSON(c.path, snapshot); err != nil {
			failed(err)
			return
		}
		c.saved = rev
	}()
}

func (c *GitHubStatusCache) Flush() {
	if c != nil {
		c.pending.Wait()
	}
}
