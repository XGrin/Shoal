package engine

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

func githubAvatarPNG(t *testing.T) []byte {
	t.Helper()
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 40, 40))); err != nil {
		t.Fatal(err)
	}
	return encoded.Bytes()
}

func stubGitHubAvatars(t *testing.T, picture []byte) *atomic.Int32 {
	t.Helper()
	old := avatarClient.Transport
	t.Cleanup(func() { avatarClient.Transport = old })
	var calls atomic.Int32
	avatarClient.Transport = avatarRoundTrip(func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(picture)), Header: make(http.Header), Request: req}, nil
	})
	return &calls
}

func TestGitHubAvatarAddressBoundary(t *testing.T) {
	picture := githubAvatarPNG(t)
	calls := stubGitHubAvatars(t, picture)
	for _, address := range []string{"https://avatars.githubusercontent.com/u/1?s=40", "https://camo.githubusercontent.com/proxy/hash/68747470"} {
		if got, err := githubAvatar(t.Context(), address); err != nil || !bytes.Equal(got, picture) {
			t.Errorf("GitHub avatar %s: %v", address, err)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("downloads: %d", calls.Load())
	}
	for _, address := range []string{
		"http://camo.githubusercontent.com/image",
		"https://camo.githubusercontent.com.evil.invalid/image",
		"https://avatars.githubusercontent.com@127.0.0.1/image",
		"https://camo.githubusercontent.com:443/image",
		"https://user@camo.githubusercontent.com/image",
		"https://camo.githubusercontent.com./image",
		"https://example.invalid/image",
	} {
		if _, err := githubAvatar(t.Context(), address); err == nil {
			t.Errorf("accepted untrusted address %s", address)
		}
	}
	if calls.Load() != 2 {
		t.Fatal("an untrusted address reached the network")
	}
	avatarClient.Transport = avatarRoundTrip(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": []string{"https://example.invalid/image"}}, Body: io.NopCloser(strings.NewReader("")), Request: req}, nil
	})
	if _, err := githubAvatar(t.Context(), "https://camo.githubusercontent.com/redirect"); err == nil {
		t.Fatal("followed an avatar redirect")
	}
}

// A commit author without a linked account still carries the picture GitHub
// attributes to them, served through the Camo image proxy.
func TestGitHubHistoryUnlinkedAuthorAvatar(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX test executable")
	}
	const origin = "https://github.com/a/b"
	const avatarURL = "https://camo.githubusercontent.com/35127a5f/68747470733a2f2f"
	ids := []string{"1111111111111111111111111111111111111111", "2222222222222222222222222222222222222222"}
	dir := t.TempDir()
	nodes := []any{map[string]string{"url": origin + "/pull/124"}}
	payload, err := json.Marshal(map[string]any{"data": map[string]any{"repository": map[string]any{
		"c0": map[string]any{"oid": ids[0], "author": map[string]string{"avatarUrl": avatarURL}, "associatedPullRequests": map[string]any{"nodes": nodes}},
		"c1": map[string]any{"oid": ids[1], "author": map[string]string{"avatarUrl": avatarURL}, "associatedPullRequests": map[string]any{"nodes": nodes}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	response := filepath.Join(dir, "response.json")
	if err := os.WriteFile(response, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nread -r query\nexec /bin/cat '" + response + "'\n"
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	picture := githubAvatarPNG(t)
	downloads := stubGitHubAvatars(t, picture)
	cacheDir := filepath.Join(t.TempDir(), "cache")
	cache := newGitHubHistoryCache(cacheDir)
	// Entry metadata has aged out, so one lookup refreshes the pull request
	// and discovers the author picture served through the image proxy.
	for _, id := range ids {
		cache.commits[githubCommitCacheKey(origin, id)] = cachedGitHubCommit{PullURL: origin + "/pull/124", UpdatedAt: time.Now().Add(-githubCommitPRFreshTTL).Unix()}
	}
	history := protocol.RepositoryResult{GitHubOrigin: origin, History: []protocol.Revision{{ID: ids[0]}, {ID: ids[1]}}}
	cache.hydrate(&history)
	if err := cache.enrich(t.Context(), &history, false); err != nil {
		t.Fatal(err)
	}
	key := githubAvatarKey(avatarURL)
	for _, rev := range history.History {
		if rev.Avatar != key || rev.PullURL != origin+"/pull/124" {
			t.Errorf("commit lost its author avatar: %+v", rev)
		}
	}
	if downloads.Load() != 1 || !bytes.Equal(history.Avatars[key], picture) {
		t.Fatalf("downloads %d, avatar bytes %d", downloads.Load(), len(history.Avatars[key]))
	}
	reopened := newGitHubHistoryCache(cacheDir)
	warm := protocol.RepositoryResult{GitHubOrigin: origin, History: []protocol.Revision{{ID: ids[0]}, {ID: ids[1]}}}
	reopened.hydrate(&warm)
	for _, rev := range warm.History {
		if !rev.GitHubCached || rev.Avatar != key {
			t.Errorf("reopening did not restore the author avatar: %+v", rev)
		}
	}
	if err := reopened.enrich(t.Context(), &warm, false); err != nil {
		t.Fatal(err)
	}
	if downloads.Load() != 1 {
		t.Fatalf("a warm cache downloaded the avatar again: %d", downloads.Load())
	}
}
