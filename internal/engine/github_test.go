package engine

import (
	"bytes"
	"image"
	"image/png"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

func TestGitHubCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX test executable")
	}
	dir := t.TempDir()
	const script = `#!/bin/sh
case "$1 $2 $3" in
"api graphql -f")
  echo '{"data":{"resource":{"related":{"nodes":[{"url":"https://github.com/a/b/pull/1","title":"Fix it","state":"MERGED"}]},"timelineItems":{"nodes":[{"kind":"CrossReferencedEvent","source":{"url":"https://github.com/a/b/pull/1"}},{"kind":"AssignedEvent","assignee":{"login":"d"}}]}}}}' ;;
"api graphql --input")
  read -r query
  case "$query" in *associatedPullRequests*) ;; *) exit 5 ;; esac
  echo '{"data":{"repository":{"c0":{"oid":"abc","associatedPullRequests":{"nodes":[{"number":123}]},"author":{"avatarUrl":"https://example.invalid/avatar"}},"c1":null}}}' ;;
"pr view https://github.com/a/b/pull/1") echo '{"title":"PR","statusCheckRollup":[{"name":"test","conclusion":"SUCCESS"}]}' ;;
"issue view https://github.com/a/b/issues/2") echo '{"title":"Issue","labels":[{"name":"bug"}]}' ;;
"pr diff https://github.com/a/b/pull/1") echo '+hello' ;;
"pr review https://github.com/a/b/pull/1"|"issue comment https://github.com/a/b/issues/2")
  read -r body
  test "$body" = '--message' || exit 3
  test "$1" != pr || test "$4" = "--$EXPECTED_REVIEW" || exit 4 ;;
*) exit 2 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	history := protocol.RepositoryResult{GitHubOrigin: "https://github.com/a/b", History: []protocol.Revision{{ID: "abc"}, {ID: "def"}}}
	if err := enrichHistory(t.Context(), &history); err != nil || history.History[0].Pull != 123 || history.History[1].Pull != 0 || history.AvatarErrors != 0 {
		t.Fatal(history, err)
	}
	req := protocol.RepositoryRequest{GitHubURL: "https://github.com/a/b/pull/1", Action: "github.view"}
	r, err := githubRequest(t.Context(), req)
	if err != nil || len(r.GitHub.StatusCheckRollup) != 1 {
		t.Fatal(r, err)
	}
	req.Action = "github.diff"
	r, err = githubRequest(t.Context(), req)
	if err != nil || r.After != "+hello\n" {
		t.Fatal(r, err)
	}
	req.Action = "github.review"
	req.Message = "--message"
	for _, scope := range []string{"request-changes", "approve", "comment"} {
		req.Scope = scope
		t.Setenv("EXPECTED_REVIEW", scope)
		if _, err = githubRequest(t.Context(), req); err != nil {
			t.Fatal(err)
		}
	}
	req.GitHubURL = "https://github.com/a/b/issues/2"
	if _, err = githubRequest(t.Context(), req); err == nil {
		t.Fatal("issue review accepted")
	}
	req.Action = "github.comment"
	if _, err = githubRequest(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	req.Action = "github.view"
	r, err = githubRequest(t.Context(), req)
	if err != nil || len(r.GitHub.Labels) != 1 || len(r.GitHub.Related) != 1 || len(r.GitHub.Events) != 2 || !r.GitHub.Related[0].Closing || r.GitHub.Events[1].Assignee.Login != "d" {
		t.Fatal(r, err)
	}
	if githubOrigin("https://user:pass@github.com/a/b.git") != "" || githubOrigin("git@github.com:A/B.git") != "https://github.com/a/b" {
		t.Fatal("origin validation")
	}
}

func TestAgentGitHubLink(t *testing.T) {
	e, err := Open(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	w, err := e.AddWorkspace(protocol.WorkspaceAddParams{Name: "test", RootPath: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	ss, err := e.Store().CreateSession(protocol.SessionCreateParams{WorkspaceID: w.ID, Provider: protocol.ProviderCodex})
	if err != nil {
		t.Fatal(err)
	}
	out, err := e.sessionTools(ss.ID).Call(t.Context(), "shoal_link_github", []byte(`{"url":"https://github.com/a/b/issues/1"}`))
	if err != nil || out != `["https://github.com/a/b/issues/1"]` {
		t.Fatal(out, err)
	}
}

func TestAvatarOriginalBytes(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 420, 420))
	rng := rand.New(rand.NewPCG(1, 2))
	for i := range img.Pix[:16384] {
		img.Pix[i] = byte(rng.Uint32())
	}
	var data bytes.Buffer
	if err := png.Encode(&data, img); err != nil {
		t.Fatal(err)
	}
	got, err := readAvatar(bytes.NewReader(data.Bytes()))
	if err != nil || len(got) <= 8192 || !bytes.Equal(got, data.Bytes()) {
		t.Fatal(len(got), err)
	}
	if _, err = readAvatar(bytes.NewReader(make([]byte, (128<<10)+1))); err == nil {
		t.Fatal("accepted oversized avatar")
	}
}

func TestGitHubHistoryPersistentCache(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX test executable")
	}
	dir := t.TempDir()
	countFile := filepath.Join(dir, "gh-count")
	script := "#!/bin/sh\necho 1 >> '" + countFile + "'\nread -r _query\n" +
		`echo '{"data":{"repository":{"c0":{"oid":"1111111111111111111111111111111111111111","associatedPullRequests":{"nodes":[{"number":42}]},"author":{"avatarUrl":"https://avatars.githubusercontent.com/u/1?v=4"}}}}}'` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)

	cacheDir := filepath.Join(t.TempDir(), "gh-cache")
	c1 := newGitHubHistoryCache(cacheDir)
	// Seed validated PNG bytes for the avatar URL so the test never touches external network.
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	avKey := githubAvatarKey("https://avatars.githubusercontent.com/u/1?v=4")
	c1.putAvatar(avKey, pngBuf.Bytes())

	sha := "1111111111111111111111111111111111111111"
	first := protocol.RepositoryResult{
		GitHubOrigin: "https://github.com/a/b",
		History:      []protocol.Revision{{ID: sha}},
	}
	if err := c1.enrich(t.Context(), &first, false); err != nil {
		t.Fatal(err)
	}
	if first.History[0].Pull != 42 || first.History[0].Avatar != avKey || len(first.Avatars[avKey]) == 0 {
		t.Fatalf("unexpected first enrich result: %+v", first)
	}
	calls, _ := os.ReadFile(countFile)
	if len(bytes.Fields(calls)) != 1 {
		t.Fatalf("expected 1 gh call on cold cache, got %d", len(bytes.Fields(calls)))
	}

	// Reopen cache from the same directory (simulating Engine restart):
	// hydrate must populate Pull and Avatar synchronously without invoking gh.
	c2 := newGitHubHistoryCache(cacheDir)
	local := protocol.RepositoryResult{
		GitHubOrigin: "https://github.com/a/b",
		History:      []protocol.Revision{{ID: sha}},
	}
	c2.hydrate(&local)
	if !local.History[0].GitHubCached || local.History[0].Pull != 42 || local.History[0].Avatar != avKey || len(local.Avatars[avKey]) == 0 {
		t.Fatalf("expected hydrate from disk cache, got %+v", local)
	}
	// enrich on fresh disk cache must not invoke gh again.
	warm := protocol.RepositoryResult{
		GitHubOrigin: "https://github.com/a/b",
		History:      []protocol.Revision{{ID: sha}},
	}
	if err := c2.enrich(t.Context(), &warm, false); err != nil {
		t.Fatal(err)
	}
	calls, _ = os.ReadFile(countFile)
	if len(bytes.Fields(calls)) != 1 {
		t.Fatalf("expected 0 extra gh calls on warm disk cache, got %d total", len(bytes.Fields(calls)))
	}

	if err := c2.enrich(t.Context(), &warm, true); err != nil {
		t.Fatal(err)
	}
	calls, _ = os.ReadFile(countFile)
	if len(bytes.Fields(calls)) != 2 {
		t.Fatal("manual refresh skipped fresh PR")
	}
}

func TestGitHubHistoryHostAndFreshness(t *testing.T) {
	a, b := newGitHubHistoryCache(""), newGitHubHistoryCache("")
	const origin = "https://github.com/a/b"
	const id = "same"
	key := githubCommitCacheKey(origin, id)
	read := func(c *githubHistoryCache) protocol.Revision {
		r := protocol.RepositoryResult{GitHubOrigin: origin, History: []protocol.Revision{{ID: id}}}
		c.hydrate(&r)
		return r.History[0]
	}
	entry := cachedGitHubCommit{Pull: 42, UpdatedAt: time.Now().Unix(), AvatarKey: "missing"}
	a.commits[key] = entry
	if got := read(a); got.GitHubCached || got.Pull != 42 {
		t.Fatalf("missing avatar must retry: %+v", got)
	}
	a.putAvatar("missing", []byte("image"))
	if got := read(a); !got.GitHubCached || got.Avatar != "missing" {
		t.Fatalf("recovered avatar: %+v", got)
	}
	a.putAvatarMemLocked("missing", []byte("old"), time.Now().Add(-githubAvatarFreshTTL))
	if got := read(a); got.GitHubCached || got.Avatar != "" {
		t.Fatalf("expired avatar: %+v", got)
	}
	if got := read(b); got.GitHubCached || got.Pull != 0 || got.Avatar != "" {
		t.Fatalf("other host: %+v", got)
	}
	for _, pull := range []int{0, 42} {
		ttl := githubCommitFreshTTL
		if pull != 0 {
			ttl = githubCommitPRFreshTTL
		}
		a.commits[key] = cachedGitHubCommit{Pull: pull, UpdatedAt: time.Now().Add(-ttl - time.Second).Unix()}
		if got := read(a); got.GitHubCached || got.Pull != 0 {
			t.Fatalf("expired: %+v", got)
		}
	}
}
