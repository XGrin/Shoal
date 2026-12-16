package client

import (
	"os"
	"strings"
	"testing"
)

func TestGitHubStatusPersistence(t *testing.T) {
	dir := t.TempDir()
	load := func() *GitHubStatusCache {
		c, err := NewPrefsStore(dir).GitHubStatuses()
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	failed := func(err error) { t.Error(err) }
	c := load()
	key := SessionKey{HostID: "private-host", SessionID: "private-session"}
	other := SessionKey{HostID: "other", SessionID: key.SessionID}
	const url = "https://github.com/private/repo/pull/7"
	c.Update("engine", key, map[string]string{url: "OPEN"}, failed)
	c.Update("engine", other, map[string]string{url: "DRAFT"}, failed)
	c.Update("engine", key, map[string]string{url: "MERGED"}, failed)
	c.Flush()
	c = load()
	b, err := os.ReadFile(c.path)
	if err != nil || strings.Contains(string(b), "private") {
		t.Fatal("expected hashed identifiers", err)
	}
	if c.Lookup("engine", key, url) != "MERGED" || c.Lookup("engine", other, url) != "DRAFT" || c.Lookup("another", key, url) != "" || c.Lookup("engine", SessionKey{HostID: key.HostID, SessionID: "another"}, url) != "" {
		t.Fatal("scope or write ordering")
	}
	c.Forget(key, failed)
	c.Flush()
	c = load()
	if c.Lookup("engine", key, url) != "" || c.Lookup("engine", other, url) != "DRAFT" {
		t.Fatal("session removal")
	}
	c.Forget(SessionKey{HostID: other.HostID}, failed)
	c.Flush()
	if load().Lookup("engine", other, url) != "" {
		t.Fatal("host removal")
	}
}

func TestGitHubCacheRecoveryAndReconcile(t *testing.T) {
	store := NewPrefsStore(t.TempDir())
	c, err := store.GitHubStatuses()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(c.path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err = store.GitHubStatuses()
	if err != nil || len(c.entries) != 0 {
		t.Fatal("damaged cache", err)
	}
	failed := func(e error) { t.Error(e) }
	key := SessionKey{HostID: "h", SessionID: "s"}
	c.Update("e", key, map[string]string{"u": "UNAVAILABLE", "v": "OPEN"}, failed)
	h := Host{ID: "h", EngineID: "e"}
	c.Reconcile(h, nil, failed)
	if c.Lookup("e", key, "v") != "OPEN" {
		t.Fatal("offline cache lost")
	}
	h.ConnState = ConnConnected
	c.Reconcile(h, []Session{{ID: "s", HostID: "h", GitHub: []string{"u"}}}, failed)
	c.Flush()
	c, err = store.GitHubStatuses()
	if err != nil || c.Lookup("e", key, "v") != "" || c.Lookup("e", key, "u") != "UNAVAILABLE" {
		t.Fatal("wrong status after unlink", err)
	}
	c.Reconcile(h, nil, failed)
	c.Flush()
	if len(c.entries) != 0 {
		t.Fatal("remote deletion left cached state")
	}
}
