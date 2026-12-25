package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

func TestGitHubCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX test executable")
	}
	dir := t.TempDir()
	cache := newGitHubHistoryCache("")
	const script = `#!/bin/sh
case "$1 $2 $3" in
"api graphql -f")
  case "$4" in
  *issueOrPullRequest*)
    if test "$ONLY_MISSING" = 1; then echo '{"data":{"r0":{"item":null}},"errors":[{"type":"NOT_FOUND"}]}'; exit 1; fi
    echo '{"data":{"r0":{"item":{"state":"CLOSED","stateReason":"COMPLETED"}},"r1":{"item":null},"r2":{"item":{"state":"OPEN","isDraft":true}}},"errors":[{"type":"NOT_FOUND"}]}'
    exit 1 ;;
  esac
  case "$6" in url=https://github.com/A/B/*) ;; *) exit 6 ;; esac
  echo '{"data":{"resource":{"related":{"nodes":[{"url":"https://github.com/a/b/pull/1","title":"Fix it","state":"MERGED"}]},"timelineItems":{"nodes":[{"kind":"CrossReferencedEvent","source":{"url":"https://github.com/a/b/pull/1"}},{"kind":"AssignedEvent","actor":{"login":"Alice","avatarUrl":"https://avatars.githubusercontent.com/u/1?s=40"},"assignee":{"login":"d"}}]}}}}' ;;
"api graphql --input")
  read -r query
  case "$query" in *associatedPullRequests*) ;; *) exit 5 ;; esac
  echo '{"data":{"repository":{"c0":{"oid":"abc","associatedPullRequests":{"nodes":[{"url":"https://github.com/Upstream/b/pull/123"}]},"author":{"avatarUrl":"https://example.invalid/avatar"}},"c1":null}}}' ;;
"pr view https://github.com/a/b/pull/1") echo '{"url":"https://github.com/A/B/pull/1","title":"PR","statusCheckRollup":[{"name":"test","conclusion":"SUCCESS"}]}' ;;
"issue view https://github.com/a/b/issues/9") echo '{"url":"https://github.com/a/new/issues/10"}' ;;
"issue view https://github.com/a/b/issues/2") echo '{"url":"https://github.com/A/B/issues/2","title":"Issue","labels":[{"name":"bug"}]}' ;;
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
	links := []string{"https://github.com/a/b/issues/31", "https://github.com/a/b/issues/404", "https://github.com/x/y/pull/3"}
	refs, err := githubLinkedStatuses(t.Context(), links)
	if err != nil || len(refs) != 2 || refs[0].URL != links[0] || refs[0].StateReason != "COMPLETED" || refs[1].URL != links[2] || !refs[1].IsDraft {
		t.Fatal(refs, err)
	}
	t.Setenv("ONLY_MISSING", "1")
	if got, err := githubLinkedStatuses(t.Context(), links[1:2]); err != nil || len(got) != 0 {
		t.Fatalf("missing item: %v %v", got, err)
	}
	history := protocol.RepositoryResult{GitHubOrigin: "https://github.com/a/b", History: []protocol.Revision{{ID: "abc"}, {ID: "def"}}}
	if err := newGitHubHistoryCache("").enrich(t.Context(), &history, false); err != nil || history.History[0].PullURL != "https://github.com/upstream/b/pull/123" || history.History[1].PullURL != "" || history.AvatarErrors != 0 {
		t.Fatal(history, err)
	}
	key := githubAvatarKey("https://avatars.githubusercontent.com/u/1?s=40")
	cache.putAvatar(key, []byte("cached"))
	req := protocol.RepositoryRequest{GitHubURL: "https://github.com/a/b/pull/1", Action: "github.view"}
	r, err := cache.githubRequest(t.Context(), req)
	if err != nil || len(r.GitHub.StatusCheckRollup) != 1 || r.GitHub.TimelineError != "" || r.GitHub.AvatarKeys["Alice"] != key || string(r.Avatars[key]) != "cached" {
		t.Fatal(r, err)
	}
	if _, err := cache.githubRequest(t.Context(), protocol.RepositoryRequest{Action: "github.view", GitHubURL: "https://github.com/a/b/pull/999"}); !errors.Is(err, ErrSessionLocation) {
		t.Fatalf("unmapped CLI error: %v", err)
	}
	if _, _, err := readGitHubItem(t.Context(), "https://github.com/a/b/issues/9"); err == nil || !strings.Contains(err.Error(), "https://github.com/a/new/issues/10") {
		t.Fatalf("transfer: %v", err)
	}
	req.Action = "github.diff"
	r, err = cache.githubRequest(t.Context(), req)
	if err != nil || r.After != "+hello\n" {
		t.Fatal(r, err)
	}
	req.Action = "github.review"
	req.Message = "--message"
	for _, scope := range []string{"request-changes", "approve", "comment"} {
		req.Scope = scope
		t.Setenv("EXPECTED_REVIEW", scope)
		if _, err = cache.githubRequest(t.Context(), req); err != nil {
			t.Fatal(err)
		}
	}
	req.GitHubURL = "https://github.com/a/b/issues/2"
	if _, err = cache.githubRequest(t.Context(), req); err == nil {
		t.Fatal("issue review accepted")
	}
	req.Action = "github.comment"
	if _, err = cache.githubRequest(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	req.Action = "github.view"
	r, err = cache.githubRequest(t.Context(), req)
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
	out, err := e.sessionTools(ss.ID).Call(t.Context(), "shoal_github_link", []byte(`{"url":"https://github.com/a/b/issues/1"}`))
	if err != nil || out != `["https://github.com/a/b/issues/1"]` {
		t.Fatal(out, err)
	}
	tools := e.sessionTools(ss.ID)
	call := func(name, args string) string {
		t.Helper()
		got, err := tools.Call(t.Context(), name, []byte(args))
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	const issue = `{"url":"https://github.com/a/b/issues/1"}`
	const pr = `{"url":"https://github.com/a/b/pull/2"}`
	if got := call("shoal_github_read", "{}"); got != out {
		t.Fatal(got)
	}
	if _, err := tools.Call(t.Context(), "shoal_github_read", []byte(pr)); err == nil || !strings.Contains(err.Error(), "not linked") {
		t.Fatal(err)
	}
	call("shoal_github_link", pr)
	current, err := e.Store().GetSession(ss.ID)
	if err != nil {
		t.Fatal(err)
	}
	note := githubLinksPrompt(current.GitHub)
	if !strings.Contains(note, "a/b Issue #1") || !strings.Contains(note, "a/b PR #2") || !strings.Contains(note, current.GitHub[1]) {
		t.Fatal(note)
	}
	if got := call("shoal_github_unlink", pr); got != out {
		t.Fatal(got)
	}
	if runtime.GOOS != "windows" {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(`#!/bin/sh
test "$1 $2 $3" = "issue view https://github.com/a/b/issues/1" || exit 2
echo '{"url":"https://github.com/A/B/issues/1","body":"fixture body","comments":[{"body":"fixture comment"}]}'
`), 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir)
		got := call("shoal_github_read", issue)
		if !strings.Contains(got, "fixture body") || !strings.Contains(got, "fixture comment") {
			t.Fatal(got)
		}
	}
	if got := call("shoal_github_unlink", issue); got != "[]" {
		t.Fatal(got)
	}
	if got := call("shoal_github_read", "{}"); got != "[]" {
		t.Fatal(got)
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
		`echo '{"data":{"repository":{"c0":{"oid":"1111111111111111111111111111111111111111","associatedPullRequests":{"nodes":[{"url":"https://github.com/a/b/pull/42"}]},"author":{"avatarUrl":"https://avatars.githubusercontent.com/u/1?v=4"}}}}}'` + "\n"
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
	if first.History[0].PullURL != "https://github.com/a/b/pull/42" || first.History[0].Avatar != avKey || len(first.Avatars[avKey]) == 0 {
		t.Fatalf("unexpected first enrich result: %+v", first)
	}
	calls, _ := os.ReadFile(countFile)
	if len(bytes.Fields(calls)) != 1 {
		t.Fatalf("expected 1 gh call on cold cache, got %d", len(bytes.Fields(calls)))
	}

	// Reopen cache from the same directory (simulating Engine restart):
	// hydrate must populate PullURL and Avatar synchronously without invoking gh.
	c2 := newGitHubHistoryCache(cacheDir)
	local := protocol.RepositoryResult{
		GitHubOrigin: "https://github.com/a/b",
		History:      []protocol.Revision{{ID: sha}},
	}
	c2.hydrate(&local)
	if !local.History[0].GitHubCached || local.History[0].PullURL != "https://github.com/a/b/pull/42" || local.History[0].Avatar != avKey || len(local.Avatars[avKey]) == 0 {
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
	entry := cachedGitHubCommit{PullURL: "https://github.com/a/b/pull/42", UpdatedAt: time.Now().Unix(), AvatarKey: "missing"}
	a.commits[key] = entry
	if got := read(a); got.GitHubCached || got.PullURL != "https://github.com/a/b/pull/42" {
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
	if got := read(b); got.GitHubCached || got.PullURL != "" || got.Avatar != "" {
		t.Fatalf("other host: %+v", got)
	}
	for _, pull := range []string{"", "https://github.com/a/b/pull/42"} {
		ttl := githubCommitFreshTTL
		if pull != "" {
			ttl = githubCommitPRFreshTTL
		}
		a.commits[key] = cachedGitHubCommit{PullURL: pull, UpdatedAt: time.Now().Add(-ttl - time.Second).Unix()}
		if got := read(a); got.GitHubCached || got.PullURL != pull {
			t.Fatalf("expired: %+v", got)
		}
	}
}

func TestGitHubItemPages(t *testing.T) {
	item := &protocol.GitHubItem{Body: strings.Repeat("中文", 12000), Comments: []protocol.GitHubActivity{{Body: "last"}}}
	want, _ := json.Marshal(item)
	var result strings.Builder
	for offset := 0; ; {
		raw, err := githubItemPage(item, offset)
		if err != nil {
			t.Fatal(err)
		}
		var page struct {
			Text string
			Next *int `json:"next_text_offset"`
		}
		if err := json.Unmarshal([]byte(raw), &page); err != nil {
			t.Fatal(err)
		}
		if len([]rune(page.Text)) > sessionReadMaxMaxChars {
			t.Fatal("oversized page")
		}
		result.WriteString(page.Text)
		if page.Next == nil {
			break
		}
		if *page.Next <= offset {
			t.Fatal("offset did not advance")
		}
		offset = *page.Next
	}
	if result.String() != string(want) {
		t.Fatal("incomplete GitHub content")
	}
}

type avatarRoundTrip func(*http.Request) (*http.Response, error)

func (f avatarRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestGitHubDetailAvatarBudget(t *testing.T) {
	c := newGitHubHistoryCache("")
	urls := make([]string, 200)
	for i := range urls {
		urls[i] = fmt.Sprintf("https://avatars.githubusercontent.com/u/%d", i)
	}
	c.putAvatar(githubAvatarKey(urls[199]), []byte("cached"))
	var calls atomic.Int32
	old := avatarClient.Transport
	t.Cleanup(func() { avatarClient.Transport = old })
	avatarClient.Transport = avatarRoundTrip(func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		if !slices.Contains(urls[:5], req.URL.String()) {
			t.Errorf("unexpected avatar %s", req.URL.Path)
		}
		return nil, errors.New("offline")
	})
	r := protocol.RepositoryResult{GitHub: &protocol.GitHubItem{}}
	var cached string
	if err := c.loadAvatars(t.Context(), &r, urls, func(u, key string) { cached = u }); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 5 || cached != urls[199] {
		t.Fatalf("fetches %d, cached %s", calls.Load(), cached)
	}
}

func TestGitHubCreatePR(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX test executable")
	}
	cache := newGitHubHistoryCache("")

	// Same source and target branch must be rejected before invoking gh.
	if _, err := cache.githubRequest(t.Context(), protocol.RepositoryRequest{
		Action: "github.create_pr",
		Base:   "main",
		Branch: "main",
		Title:  "feat: invalid same branch",
	}); !errors.Is(err, ErrSessionLocation) || !strings.Contains(err.Error(), "main") {
		t.Fatalf("expected same-branch rejection, got %v", err)
	}

	binDir := t.TempDir()
	argsFile := filepath.Join(binDir, "args.txt")
	bodyFile := filepath.Join(binDir, "body.txt")
	ghScript := "#!/bin/sh\n" +
		"if [ \"$GH_FAIL\" = \"1\" ]; then\n" +
		"  echo 'You are not logged into any GitHub hosts. To log in, run: gh auth login' >&2\n" +
		"  exit 1\n" +
		"fi\n" +
		"printf '%s\\n' \"$@\" > '" + argsFile + "'\n" +
		"cat > '" + bodyFile + "'\n" +
		"echo 'https://github.com/XGrin/Shoal/pull/321'\n"
	if err := os.WriteFile(filepath.Join(binDir, "gh"), []byte(ghScript), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	// Direct githubRequest("github.create_pr") with --draft and stdin body.
	res, err := cache.githubRequest(t.Context(), protocol.RepositoryRequest{
		Action: "github.create_pr",
		Base:   "main",
		Branch: "feat/stash-ai-pr",
		Title:  "feat(git): stash & AI commit/PR workflow",
		Body:   "- Add stash actions\n- Add AI commit drafting",
		Draft:  true,
	})
	if err != nil {
		t.Fatalf("github.create_pr failed: %v", err)
	}
	if res.PullURL != "https://github.com/xgrin/shoal/pull/321" || res.PullNumber != 321 {
		t.Fatalf("unexpected create_pr result: %+v", res)
	}
	gotArgsBytes, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	gotArgs := strings.Split(strings.TrimSpace(string(gotArgsBytes)), "\n")
	wantArgs := []string{"pr", "create", "--base", "main", "--head", "feat/stash-ai-pr", "--title", "feat(git): stash & AI commit/PR workflow", "--body-file", "-", "--draft"}
	if !slices.Equal(gotArgs, wantArgs) {
		t.Fatalf("gh args = %v, want %v", gotArgs, wantArgs)
	}
	gotBody, err := os.ReadFile(bodyFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotBody) != "- Add stash actions\n- Add AI commit drafting" {
		t.Fatalf("gh stdin body = %q", string(gotBody))
	}

	// gh failure error mapping preserves actionable stderr diagnostic.
	t.Setenv("GH_FAIL", "1")
	if _, err := cache.githubRequest(t.Context(), protocol.RepositoryRequest{
		Action: "github.create_pr",
		Base:   "main",
		Branch: "feat/stash-ai-pr",
		Title:  "feat: should fail",
	}); !errors.Is(err, ErrSessionLocation) || !strings.Contains(err.Error(), "gh auth login") {
		t.Fatalf("expected mapped gh auth error, got %v", err)
	}

	// End-to-end Engine.Repository("github.create_pr") auto-links the new PR URL to the session.
	t.Setenv("GH_FAIL", "0")
	repoDir, _ := initTestRepoWithOrigin(t)
	e, err := Open(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	w, err := e.AddWorkspace(protocol.WorkspaceAddParams{Name: "demo", RootPath: repoDir})
	if err != nil {
		t.Fatal(err)
	}
	ss, err := e.Store().CreateSession(protocol.SessionCreateParams{WorkspaceID: w.ID, Provider: protocol.ProviderClaude})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID:  w.ID,
		Action:       "switch",
		Branch:       "feat/auto-link",
		CreateBranch: true,
	}); err != nil {
		t.Fatal(err)
	}
	created, err := e.Repository(t.Context(), protocol.RepositoryRequest{
		WorkspaceID: w.ID,
		SessionID:   ss.ID,
		Action:      "github.create_pr",
		Base:        "main",
		Title:       "feat: auto-link PR to session",
		Body:        "body",
	})
	if err != nil {
		t.Fatalf("Repository github.create_pr failed: %v", err)
	}
	if created.PullURL != "https://github.com/xgrin/shoal/pull/321" {
		t.Fatalf("unexpected created PR URL: %+v", created)
	}
	updated, err := e.Store().GetSession(ss.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(updated.GitHub, "https://github.com/xgrin/shoal/pull/321") {
		t.Fatalf("expected created PR URL auto-linked to session GitHub list, got %v", updated.GitHub)
	}
}
