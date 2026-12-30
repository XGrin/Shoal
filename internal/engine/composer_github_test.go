package engine

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

func TestHelloAdvertisesComposerGitHubComplete(t *testing.T) {
	eng, err := Open(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	hello := eng.Hello()
	if !slices.Contains(hello.Features, protocol.FeatureComposerGitHubComplete) {
		t.Fatalf("expected Hello.Features to include %q, got %v", protocol.FeatureComposerGitHubComplete, hello.Features)
	}
}

func TestMatchComposerEntriesFuzzyRankingAndDirNarrowing(t *testing.T) {
	raw := []string{
		"internal/engine/composer.go",
		"internal/ui/",
		"internal/ui/composer_tokens.go",
		"internal/ui/composer_completion.go",
		"internal/ui/composer.go",
		"internal/ui/sub/",
		"internal/ui/sub/helper.go",
		"internal/build/config.go",
		"internal/uikit/colors.go",
		"vendor/internal/ui/c.go",
		"internal/client/types.go",
		"my docs/",
		"my docs/guide notes.md",
		"ȺȺ/a",
		"İ/file.go",
	}
	entries := make([]composerIndexEntry, len(raw))
	for i, p := range raw {
		entries[i] = composerIndexEntry{value: p, lower: strings.ToLower(p)}
	}

	got := completionValues(matchComposerEntries(entries, "uicomp"))
	wantPrefix := []string{"internal/ui/composer.go", "internal/ui/composer_tokens.go", "internal/ui/composer_completion.go"}
	if len(got) != 3 || got[0] != wantPrefix[0] {
		t.Fatalf("matchComposerEntries(uicomp) = %v, want composer.go first", got)
	}

	got = completionValues(matchComposerEntries(entries, "cli/typ"))
	if !slices.Equal(got, []string{"internal/client/types.go"}) {
		t.Fatalf("matchComposerEntries(cli/typ) = %v", got)
	}

	got = completionValues(matchComposerEntries(entries, "internal/ui/"))
	for _, forbidden := range []string{"internal/ui/", "internal/engine/composer.go", "internal/build/config.go", "internal/uikit/colors.go", "vendor/internal/ui/c.go"} {
		if slices.Contains(got, forbidden) {
			t.Fatalf("dir narrowing leaked %q: %v", forbidden, got)
		}
	}
	if idxDirect, idxNested := slices.Index(got, "internal/ui/composer.go"), slices.Index(got, "internal/ui/sub/helper.go"); idxDirect < 0 || idxNested < 0 || idxDirect >= idxNested {
		t.Fatalf("expected direct children before nested children: %v", got)
	}

	got = completionValues(matchComposerEntries(entries, "internal/ui/c"))
	for _, forbidden := range []string{"internal/build/config.go", "internal/uikit/colors.go", "vendor/internal/ui/c.go"} {
		if slices.Contains(got, forbidden) {
			t.Fatalf("internal/ui/c leaked %q: %v", forbidden, got)
		}
	}
	if len(got) == 0 || got[0] != "internal/ui/composer.go" {
		t.Fatalf("internal/ui/c = %v, want composer.go first", got)
	}

	// Space-containing directory narrowing and Unicode case-folding safety.
	if got = completionValues(matchComposerEntries(entries, "my docs/")); !slices.Equal(got, []string{"my docs/guide notes.md"}) {
		t.Fatalf("my docs/ = %v", got)
	}
	if got = completionValues(matchComposerEntries(entries, strings.ToLower("Ⱥ"))); !slices.Equal(got, []string{"ȺȺ/a"}) {
		t.Fatalf("Unicode Ⱥ = %v", got)
	}
	if got = completionValues(matchComposerEntries(entries, strings.ToLower("İ/file"))); !slices.Equal(got, []string{"İ/file.go"}) {
		t.Fatalf("Unicode İ/file = %v", got)
	}
}

func TestCompleteGitHubQueriesCachingAndSecurity(t *testing.T) {
	eng, err := Open(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	wsRoot := t.TempDir()
	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "Shoal", RootPath: wsRoot})
	if err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	var lastArgs []string
	eng.composerGitHub.originFn = func(_ context.Context, root string) string {
		if root == wsRoot {
			return "XGrin/Shoal"
		}
		return ""
	}
	eng.composerGitHub.runGHFn = func(_ context.Context, args ...string) ([]byte, []byte, error) {
		calls.Add(1)
		lastArgs = slices.Clone(args)
		// Inspect owner/name to return matching repo payload plus a rogue foreign-repo item
		// that must be filtered out by the repository scope verifier.
		if slices.Contains(args, "owner=egoist") {
			return []byte(`{
				"data": {
					"repository": {
						"nameWithOwner": "egoist/mygo",
						"exact": null,
						"issues": {"nodes": [{"__typename":"Issue","number":3214,"title":"mobile sheet detent layout alignment","state":"OPEN","url":"https://github.com/egoist/mygo/issues/3214","updatedAt":"2026-12-28T10:00:00Z"}]},
						"pullRequests": {"nodes": [{"__typename":"PullRequest","number":3286,"title":"terminal: build libghostty-vt","state":"MERGED","isDraft":false,"url":"https://github.com/egoist/mygo/pull/3286","updatedAt":"2026-12-29T10:00:00Z"}]}
					},
					"search": {"nodes": [{"__typename":"Issue","number":99,"title":"rogue foreign repo","state":"OPEN","url":"https://github.com/other/evil/issues/99","updatedAt":"2026-12-30T10:00:00Z"}]}
				}
			}`), nil, nil
		}
		return []byte(`{
			"data": {
				"repository": {
					"nameWithOwner": "XGrin/Shoal",
					"exact": {"__typename":"Issue","number":195,"title":"输入框补全增强","state":"OPEN","url":"https://github.com/XGrin/Shoal/issues/195","updatedAt":"2026-12-30T10:00:00Z"},
					"issues": {"nodes": []},
					"pullRequests": {"nodes": [{"__typename":"PullRequest","number":1950,"title":"wip draft","state":"OPEN","isDraft":true,"url":"https://github.com/XGrin/Shoal/pull/1950","updatedAt":"2026-12-29T10:00:00Z"}]}
				},
				"search": {"nodes": []}
			}
		}`), nil, nil
	}

	// 1. Numeric query in current repo: exact match ranks first, draft PR normalized to DRAFT.
	items, err := eng.Complete(context.Background(), protocol.CompletionParams{
		WorkspaceID: ws.ID,
		Trigger:     "#",
		Query:       "195",
	})
	if err != nil {
		t.Fatalf("Complete #195: %v", err)
	}
	if len(items) != 2 || items[0].Value != "#195" || items[0].Kind != "issue" || items[0].State != "OPEN" || items[0].Repo != "XGrin/Shoal" {
		t.Fatalf("unexpected #195 items: %+v", items)
	}
	if items[1].Value != "#1950" || items[1].Kind != "pr" || items[1].State != "DRAFT" {
		t.Fatalf("unexpected #1950 draft item: %+v", items[1])
	}
	// Verify explicit flags passed directly to gh api graphql (no shell).
	if len(lastArgs) < 4 || lastArgs[0] != "api" || lastArgs[1] != "graphql" || !slices.Contains(lastArgs, "-f") {
		t.Fatalf("unexpected gh args: %v", lastArgs)
	}

	// 2. Cache hit for identical query does not call gh again.
	items2, err := eng.Complete(context.Background(), protocol.CompletionParams{
		WorkspaceID: ws.ID,
		Trigger:     "#",
		Query:       "195",
	})
	if err != nil || len(items2) != 2 || calls.Load() != 1 {
		t.Fatalf("expected cache hit (calls=%d): items=%+v err=%v", calls.Load(), items2, err)
	}

	// 3. Explicit same-repo query formats Value with repo prefix (separate cache key).
	itemsExplicit, err := eng.Complete(context.Background(), protocol.CompletionParams{
		WorkspaceID: ws.ID,
		Trigger:     "#",
		Repo:        "XGrin/Shoal",
		Query:       "195",
	})
	if err != nil || len(itemsExplicit) != 2 || itemsExplicit[0].Value != "XGrin/Shoal#195" {
		t.Fatalf("expected explicit repo prefix Value, got %+v err=%v", itemsExplicit, err)
	}

	// 4. Cross-repo query filters out foreign-repo nodes and returns owner/repo#N values.
	cross, err := eng.Complete(context.Background(), protocol.CompletionParams{
		WorkspaceID: ws.ID,
		Trigger:     "#",
		Repo:        "egoist/mygo",
		Query:       "32",
	})
	if err != nil {
		t.Fatalf("cross-repo query failed: %v", err)
	}
	if len(cross) != 2 || cross[0].Value != "egoist/mygo#3286" || cross[0].State != "MERGED" || cross[1].Value != "egoist/mygo#3214" {
		t.Fatalf("unexpected cross-repo results: %+v", cross)
	}

	// 5. Invalid owner/repo rejected before invoking gh.
	before := calls.Load()
	bad, err := eng.Complete(context.Background(), protocol.CompletionParams{
		WorkspaceID: ws.ID,
		Trigger:     "#",
		Repo:        "--malicious/repo;id",
		Query:       "1",
	})
	if err != nil || len(bad) != 1 || bad[0].Status != protocol.CompletionStatusInvalidRepo || calls.Load() != before {
		t.Fatalf("expected invalid_repo without calling gh: bad=%+v err=%v calls=%d->%d", bad, err, before, calls.Load())
	}
}

func TestCompleteGitHubDegradedStates(t *testing.T) {
	eng, err := Open(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	wsRoot := t.TempDir()
	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "Shoal", RootPath: wsRoot})
	if err != nil {
		t.Fatal(err)
	}

	// 1. No GitHub remote
	eng.composerGitHub.originFn = func(context.Context, string) string { return "" }
	res, err := eng.Complete(context.Background(), protocol.CompletionParams{WorkspaceID: ws.ID, Trigger: "#", Query: "auth"})
	if err != nil || len(res) != 1 || res[0].Status != protocol.CompletionStatusNoRemote {
		t.Fatalf("expected no_remote, got %+v err=%v", res, err)
	}

	// Reset origin cache for subsequent cases
	eng.composerGitHub.mu.Lock()
	eng.composerGitHub.origins = make(map[string]composerGitHubOriginEntry)
	eng.composerGitHub.mu.Unlock()
	eng.composerGitHub.originFn = func(context.Context, string) string { return "XGrin/Shoal" }

	// 2. gh missing
	eng.composerGitHub.runGHFn = func(context.Context, ...string) ([]byte, []byte, error) {
		return nil, nil, exec.ErrNotFound
	}
	res, err = eng.Complete(context.Background(), protocol.CompletionParams{WorkspaceID: ws.ID, Trigger: "#", Query: "missing"})
	if err != nil || len(res) != 1 || res[0].Status != protocol.CompletionStatusGHMissing {
		t.Fatalf("expected gh_missing, got %+v err=%v", res, err)
	}

	// 3. gh unauthenticated
	eng.composerGitHub.runGHFn = func(context.Context, ...string) ([]byte, []byte, error) {
		return nil, []byte("To get started with GitHub CLI, please run:  gh auth login"), errors.New("exit status 4")
	}
	res, err = eng.Complete(context.Background(), protocol.CompletionParams{WorkspaceID: ws.ID, Trigger: "#", Query: "unauth"})
	if err != nil || len(res) != 1 || res[0].Status != protocol.CompletionStatusGHUnauthenticated {
		t.Fatalf("expected gh_unauthenticated, got %+v err=%v", res, err)
	}

	// 4. Timeout
	eng.composerGitHub.runGHFn = func(ctx context.Context, _ ...string) ([]byte, []byte, error) {
		<-ctx.Done()
		return nil, nil, ctx.Err()
	}
	shortCtx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	res, err = eng.Complete(shortCtx, protocol.CompletionParams{WorkspaceID: ws.ID, Trigger: "#", Query: "slow"})
	if err != nil || len(res) != 1 || res[0].Status != protocol.CompletionStatusTimeout {
		t.Fatalf("expected timeout status, got %+v err=%v", res, err)
	}

	// 5. Parent cancellation propagates context.Canceled for transport request superseding
	canceledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	_, err = eng.Complete(canceledCtx, protocol.CompletionParams{WorkspaceID: ws.ID, Trigger: "#", Query: "canceled"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on canceled caller ctx, got %v", err)
	}

	// 6. Empty results carry resolved repo name
	eng.composerGitHub.runGHFn = func(context.Context, ...string) ([]byte, []byte, error) {
		return []byte(`{"data":{"repository":{"nameWithOwner":"XGrin/Shoal"},"search":{"nodes":[]}}}`), nil, nil
	}
	res, err = eng.Complete(context.Background(), protocol.CompletionParams{WorkspaceID: ws.ID, Trigger: "#", Query: "nomatch"})
	if err != nil || len(res) != 1 || res[0].Status != protocol.CompletionStatusEmpty || res[0].Repo != "XGrin/Shoal" {
		t.Fatalf("expected empty with repo XGrin/Shoal, got %+v err=%v", res, err)
	}
}
