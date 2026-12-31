package ui

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
)

func ghCompletionItem(repo, kind string, num int, state, title string) protocol.Completion {
	seg := "issues"
	if kind == "pr" {
		seg = "pull"
	}
	return protocol.Completion{
		Value:  fmt.Sprintf("#%d", num),
		Detail: title,
		Kind:   kind,
		Number: num,
		State:  state,
		URL:    fmt.Sprintf("https://github.com/%s/%s/%d", strings.ToLower(repo), seg, num),
		Repo:   repo,
	}
}

func TestGitHubCompletionCacheLookupRecordAndIsolation(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	cache := &ghCompletionCache{}
	scopeA := ghWorkspaceScope{hostID: "host-a", workspaceID: "ws-shoal"}
	scopeB := ghWorkspaceScope{hostID: "host-a", workspaceID: "ws-other"}
	scopeHostB := ghWorkspaceScope{hostID: "host-b", workspaceID: "ws-shoal"}

	// 1. Cold lookup requires remote.
	hit := cache.lookup("host-a", scopeA, "", "", now)
	if len(hit.items) != 0 || !hit.needsRemote {
		t.Fatalf("cold lookup = %+v, want empty + needsRemote", hit)
	}

	recent := []protocol.Completion{
		ghCompletionItem("XGrin/Shoal", "issue", 195, "OPEN", "输入框补全增强"),
		ghCompletionItem("XGrin/Shoal", "pr", 193, "DRAFT", "wip(engine): 远端补全缓存"),
		ghCompletionItem("XGrin/Shoal", "pr", 188, "OPEN", "fix(auth): enforce token validation"),
		ghCompletionItem("XGrin/Shoal", "pr", 174, "MERGED", "feat(auth): remote pairing check"),
	}
	disp, repo := cache.record("host-a", scopeA, "", "", recent, now)
	if repo != "XGrin/Shoal" || len(disp) != 4 {
		t.Fatalf("record recent = (%d items, %q), want (4, XGrin/Shoal)", len(disp), repo)
	}

	// 2. Fresh empty lookup hits cache with 0 remote needed; stale (>30s) returns items + needsRemote.
	hit = cache.lookup("host-a", scopeA, "", "", now.Add(10*time.Second))
	if hit.needsRemote || len(hit.items) != 4 || hit.displayRepo != "XGrin/Shoal" {
		t.Fatalf("fresh empty lookup = %+v", hit)
	}
	hit = cache.lookup("host-a", scopeA, "", "", now.Add(35*time.Second))
	if !hit.needsRemote || len(hit.items) != 4 || hit.displayRepo != "XGrin/Shoal" {
		t.Fatalf("stale empty lookup = %+v", hit)
	}

	// 3. Exact fresh numeric query skips remote; prefix numeric query filters locally + requests remote.
	hit = cache.lookup("host-a", scopeA, "", "195", now.Add(5*time.Second))
	if hit.needsRemote || len(hit.items) != 1 || hit.items[0].Number != 195 {
		t.Fatalf("fresh exact #195 lookup = %+v", hit)
	}
	hit = cache.lookup("host-a", scopeA, "", "195", now.Add(35*time.Second))
	if !hit.needsRemote || len(hit.items) != 1 || hit.items[0].Number != 195 {
		t.Fatalf("stale exact #195 lookup = %+v", hit)
	}
	hit = cache.lookup("host-a", scopeA, "", "19", now.Add(5*time.Second))
	if !hit.needsRemote || len(hit.items) != 2 || hit.items[0].Number != 195 || hit.items[1].Number != 193 {
		t.Fatalf("prefix #19 lookup = %+v, want [#195, #193] + needsRemote", hit)
	}

	// 4. Old issue not in recent yields 0 local matches + needsRemote; once recorded, hits locally.
	hit = cache.lookup("host-a", scopeA, "", "42", now.Add(5*time.Second))
	if !hit.needsRemote || len(hit.items) != 0 {
		t.Fatalf("unknown #42 lookup = %+v", hit)
	}
	old42 := []protocol.Completion{ghCompletionItem("XGrin/Shoal", "issue", 42, "CLOSED", "legacy bootstrap issue")}
	cache.record("host-a", scopeA, "", "42", old42, now.Add(6*time.Second))
	hit = cache.lookup("host-a", scopeA, "", "42", now.Add(10*time.Second))
	if hit.needsRemote || len(hit.items) != 1 || hit.items[0].Number != 42 {
		t.Fatalf("cached #42 lookup = %+v", hit)
	}
	// Bare "#" must still show recent list without polluting it with old #42.
	hit = cache.lookup("host-a", scopeA, "", "", now.Add(10*time.Second))
	if hit.needsRemote || len(hit.items) != 4 {
		t.Fatalf("bare # after old #42 = %+v, want 4 recent items", hit)
	}

	// 5. Partial-word keyword query preserves local matches even when remote search returns Empty.
	hit = cache.lookup("host-a", scopeA, "", "valid", now.Add(10*time.Second))
	if !hit.needsRemote || len(hit.items) != 1 || hit.items[0].Number != 188 {
		t.Fatalf("partial keyword 'valid' local lookup = %+v", hit)
	}
	disp, _ = cache.record("host-a", scopeA, "", "valid", []protocol.Completion{{Status: protocol.CompletionStatusEmpty, Repo: "XGrin/Shoal"}}, now.Add(11*time.Second))
	if len(disp) != 1 || disp[0].Number != 188 {
		t.Fatalf("remote Empty for 'valid' should preserve local match #188, got %+v", disp)
	}

	// 6. Remote query merge updates metadata and preserves remaining local matches.
	updated195 := ghCompletionItem("XGrin/Shoal", "issue", 195, "CLOSED", "输入框补全增强（已完成）")
	old19 := ghCompletionItem("XGrin/Shoal", "issue", 19, "CLOSED", "early architecture note")
	disp, _ = cache.record("host-a", scopeA, "", "19", []protocol.Completion{old19, updated195}, now.Add(12*time.Second))
	if len(disp) != 3 || disp[0].Number != 19 || disp[1].Number != 195 || disp[1].State != "CLOSED" || disp[2].Number != 193 {
		t.Fatalf("merged #19 = %+v, want [#19, #195(CLOSED), #193]", disp)
	}

	// 7. Strict isolation across workspaces, hosts, and explicit cross-repo prefixes.
	if h := cache.lookup("host-a", scopeB, "", "", now.Add(12*time.Second)); len(h.items) != 0 || !h.needsRemote {
		t.Fatalf("different workspace leaked cache: %+v", h)
	}
	if h := cache.lookup("host-b", scopeHostB, "", "", now.Add(12*time.Second)); len(h.items) != 0 || !h.needsRemote {
		t.Fatalf("different host leaked cache: %+v", h)
	}
	if h := cache.lookup("host-a", scopeA, "egoist/mygo", "", now.Add(12*time.Second)); len(h.items) != 0 || !h.needsRemote {
		t.Fatalf("cross-repo egoist/mygo leaked Shoal cache: %+v", h)
	}
	// Explicit same-repo with different casing shares the same host-scoped repo bucket.
	if h := cache.lookup("host-a", scopeA, "xgrin/shoal", "195", now.Add(12*time.Second)); h.needsRemote || len(h.items) != 1 || h.items[0].Number != 195 {
		t.Fatalf("explicit same-repo xgrin/shoal#195 missed cache: %+v", h)
	}

	// 8. Transient errors are never cached; no_remote clears scope mapping; purgeHost isolates host.
	cache.record("host-a", scopeA, "", "errq", []protocol.Completion{{Status: protocol.CompletionStatusTimeout, Repo: "XGrin/Shoal"}}, now.Add(13*time.Second))
	if h := cache.lookup("host-a", scopeA, "", "errq", now.Add(14*time.Second)); !h.needsRemote {
		t.Fatalf("timeout should not be cached: %+v", h)
	}
	cache.record("host-a", scopeA, "", "", []protocol.Completion{{Status: protocol.CompletionStatusNoRemote}}, now.Add(15*time.Second))
	if h := cache.lookup("host-a", scopeA, "", "", now.Add(16*time.Second)); len(h.items) != 0 || !h.needsRemote {
		t.Fatalf("no_remote should clear workspace->repo scope mapping: %+v", h)
	}
	// Re-seed and test purgeHost.
	cache.record("host-a", scopeA, "", "", recent, now.Add(17*time.Second))
	cache.record("host-b", scopeHostB, "", "", recent, now.Add(17*time.Second))
	genBefore := cache.hostGeneration("host-a")
	cache.purgeHost("host-a")
	if cache.hostGeneration("host-a") <= genBefore {
		t.Fatalf("purgeHost did not bump hostGeneration")
	}
	if h := cache.lookup("host-a", scopeA, "", "", now.Add(18*time.Second)); len(h.items) != 0 || !h.needsRemote {
		t.Fatalf("host-a cache should be empty after purgeHost: %+v", h)
	}
	if h := cache.lookup("host-b", scopeHostB, "", "", now.Add(18*time.Second)); len(h.items) != 4 || h.needsRemote {
		t.Fatalf("purgeHost(host-a) affected host-b: %+v", h)
	}
}

type scriptedGHCompleteCall struct {
	hostID string
	params protocol.CompletionParams
}

type scriptedGHCompleteStub struct {
	*client.MockClient
	mu      sync.Mutex
	calls   []scriptedGHCompleteCall
	handler func(ctx context.Context, hostID string, p protocol.CompletionParams) ([]protocol.Completion, error)
}

func (s *scriptedGHCompleteStub) Complete(ctx context.Context, hostID string, p protocol.CompletionParams) ([]protocol.Completion, error) {
	if p.Trigger == "#" {
		s.mu.Lock()
		s.calls = append(s.calls, scriptedGHCompleteCall{hostID: hostID, params: p})
		h := s.handler
		s.mu.Unlock()
		if h != nil {
			return h(ctx, hostID, p)
		}
	}
	return s.MockClient.Complete(ctx, hostID, p)
}

func (s *scriptedGHCompleteStub) ghCallCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.calls)
}

// TestGitHubCompletionCacheFirstLatencyRPCAndOldNumber verifies the full Issue #217
// acceptance scenario under slow Engine/GitHub responses:
//   - First "#" displays loading skeleton until RPC completes (1 RPC).
//   - Reopening "#" in the same repo (and another session in the same repo) shows
//     cached candidates immediately (0 ms, 0 extra RPCs) even while remote is blocked.
//   - Typing a number prefix ("#19") filters locally immediately (0 ms) and lets the
//     user select a matching candidate BEFORE the slow remote RPC returns.
//   - Typing an exact cached number ("#195") while fresh shows immediately with 0 extra RPCs.
//   - Typing an old issue number ("#42") not in the recent list triggers remote lookup
//     and finds it.
//   - Typing a keyword ("#auth") keeps local matches visible while fetching older remote hits.
func TestGitHubCompletionCacheFirstLatencyRPCAndOldNumber(t *testing.T) {
	now := time.Date(2026, 12, 31, 14, 0, 0, 0, time.UTC)
	base := client.NewMockClient(client.MockOptions{})

	var (
		gateMu        sync.Mutex
		blockAll      = true
		firstGate     = make(chan struct{})
		old42Gate     = make(chan struct{})
		old42Started  = make(chan struct{}, 1)
		authGate      = make(chan struct{})
		authStarted   = make(chan struct{}, 1)
		prefix19Gate  = make(chan struct{})
		prefix19Start = make(chan struct{}, 1)
	)
	stub := &scriptedGHCompleteStub{MockClient: base}
	stub.handler = func(ctx context.Context, hostID string, p protocol.CompletionParams) ([]protocol.Completion, error) {
		switch p.Query {
		case "":
			select {
			case <-firstGate:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return base.Complete(ctx, hostID, p)
		case "19":
			select {
			case prefix19Start <- struct{}{}:
			default:
			}
			select {
			case <-prefix19Gate:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return base.Complete(ctx, hostID, p)
		case "42":
			select {
			case old42Started <- struct{}{}:
			default:
			}
			select {
			case <-old42Gate:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return []protocol.Completion{
				ghCompletionItem("XGrin/Shoal", "issue", 42, "CLOSED", "legacy bootstrap architecture issue"),
			}, nil
		case "auth":
			select {
			case authStarted <- struct{}{}:
			default:
			}
			select {
			case <-authGate:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			items, err := base.Complete(ctx, hostID, p)
			if err != nil {
				return nil, err
			}
			return append([]protocol.Completion{
				ghCompletionItem("XGrin/Shoal", "issue", 55, "CLOSED", "fix(auth): legacy oauth token migration"),
			}, items...), nil
		default:
			gateMu.Lock()
			blocked := blockAll
			gateMu.Unlock()
			if blocked {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return base.Complete(ctx, hostID, p)
		}
	}

	a := NewApp(stub, Options{Lang: LangZH})
	a.nowFunc = func() time.Time { return now }
	tt := newUITester(t, a.View, 1140, 780)
	defer tt.Close()
	settleFrames(tt)

	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}

	// 1. First "#" (cold cache): shows loading skeleton until debounce + slow RPC returns.
	firstStart := time.Now()
	tt.Type("#")
	tt.Frame()
	waitForUI(t, tt, time.Second, "cold # loading skeleton", func() bool {
		return tt.HasText(completionGitHubSearching[LangZH])
	})
	tt.Advance(270 * time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "first # RPC started", func() bool {
		return stub.ghCallCount() == 1
	})
	close(firstGate)
	waitForUI(t, tt, 2*time.Second, "first # results displayed", func() bool {
		return tt.HasText("XGrin/Shoal") && tt.HasText("#195") && tt.HasText("#188")
	})
	firstElapsed := time.Since(firstStart)
	if got := stub.ghCallCount(); got != 1 {
		t.Fatalf("after first #, ghCallCount = %d, want 1", got)
	}
	t.Logf("first #: virtual_wait=250ms+RPC wall=%s rpcs=%d", firstElapsed, stub.ghCallCount())

	// 2. Close menu with Esc, delete "#", and reopen "#" in same repo:
	//    immediate display (0 ms advance, 0 extra RPCs) and immediate selection.
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)
	tt.Key(0, myui.KeyBackspace)
	settleFrames(tt)

	now = now.Add(3 * time.Second)
	reopenBefore := stub.ghCallCount()
	reopenStart := time.Now()
	tt.Type("#")
	settleFrames(tt)
	reopenElapsed := time.Since(reopenStart)
	if tt.HasText(completionGitHubSearching[LangZH]) {
		t.Fatalf("reopening # within TTL should not show loading skeleton: %v", tt.Texts())
	}
	if !tt.HasText("#195") || !tt.HasText("#188") {
		t.Fatalf("reopening # within TTL should immediately display cached items (0ms): %v", tt.Texts())
	}
	tt.Advance(350 * time.Millisecond)
	settleFrames(tt)
	if got := stub.ghCallCount(); got != 1 {
		t.Fatalf("reopening # within TTL triggered extra RPCs: got %d, want 1", got)
	}
	t.Logf("reopen #: virtual_wait=0ms wall=%s delta_rpcs=%d", reopenElapsed, stub.ghCallCount()-reopenBefore)
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if got := a.draft.Peek(); got != "#195 " {
		t.Fatalf("selecting cached #195 = %q, want %q", got, "#195 ")
	}

	// 3. Switch to another session in the same workspace (ws-shoal) on the same host:
	//    reuses shell-level cache immediately with 0 extra RPCs.
	hostID := a.activeKey.Peek().HostID
	curSessID := a.activeKey.Peek().SessionID
	var siblingKey client.SessionKey
	for _, s := range a.sessionsByH.Peek()[hostID] {
		if s.ID != curSessID && s.WorkspaceID == a.activeSess.Peek().WorkspaceID && s.ParentSessionID == "" {
			siblingKey = s.Key()
			break
		}
	}
	if siblingKey.SessionID == "" {
		t.Fatal("expected a sibling session in ws-shoal on mock client")
	}
	selectSessionAndWait(t, tt, a, siblingKey, false)
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Key(myui.Cmd, myui.KeyA)
	tt.Key(0, myui.KeyBackspace)
	settleFrames(tt)
	tt.Type("#")
	settleFrames(tt)
	if !tt.HasText("#195") || tt.HasText(completionGitHubSearching[LangZH]) {
		t.Fatalf("sibling session in same repo should immediately reuse cache: %v", tt.Texts())
	}
	if got := stub.ghCallCount(); got != 1 {
		t.Fatalf("sibling session reopen triggered RPC: got %d, want 1", got)
	}

	// 4. Continue typing number prefix "19" -> "#19": local filter shows #195/#193/#192/#191
	//    immediately (0 ms) and lets the user select BEFORE the slow remote RPC returns!
	numBefore := stub.ghCallCount()
	numStart := time.Now()
	tt.Type("19")
	settleFrames(tt)
	numElapsed := time.Since(numStart)
	if tt.HasText(completionGitHubSearching[LangZH]) {
		t.Fatalf("#19 with local matches should not hide behind skeleton: %v", tt.Texts())
	}
	if !tt.HasText("#195") || tt.HasText("#188") {
		t.Fatalf("#19 should immediately filter to matching candidates (#195 visible, #188 hidden): %v", tt.Texts())
	}
	t.Logf("type #19: virtual_wait=0ms wall=%s delta_rpcs_at_first_result=%d", numElapsed, stub.ghCallCount()-numBefore)
	// Let the remote RPC for "19" actually launch and block on prefix19Gate, proving
	// matching items stay visible and selectable even while the remote RPC is in flight.
	tt.Advance(270 * time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "#19 remote RPC started", func() bool {
		select {
		case <-prefix19Start:
			return true
		default:
			return false
		}
	})
	settleFrames(tt)
	if !tt.HasText("#195") {
		t.Fatalf("#195 disappeared while #19 remote RPC was in flight: %v", tt.Texts())
	}
	// Select #195 BEFORE prefix19Gate is released!
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if got := a.draft.Peek(); got != "#195 " {
		t.Fatalf("selecting #195 before slow remote response = %q, want %q", got, "#195 ")
	}
	close(prefix19Gate)

	// 5. Typing an exact cached number "#195" while fresh: immediate (0 ms) and 0 extra RPCs.
	callsBefore195 := stub.ghCallCount()
	tt.Type("#195")
	settleFrames(tt)
	if !tt.HasText("#195") || tt.HasText("#193") {
		t.Fatalf("exact cached #195 should immediately show #195: %v", tt.Texts())
	}
	tt.Advance(350 * time.Millisecond)
	settleFrames(tt)
	if got := stub.ghCallCount(); got != callsBefore195 {
		t.Fatalf("fresh exact cached #195 triggered extra RPC: got %d, want %d", got, callsBefore195)
	}
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)

	// 6. Old issue number "#42" not in recent list: shows loading skeleton, remote finds it.
	tt.Key(myui.Cmd, myui.KeyA)
	tt.Type("#42")
	tt.Frame()
	waitForUI(t, tt, time.Second, "old #42 loading skeleton", func() bool {
		return tt.HasText(completionGitHubSearching[LangZH])
	})
	tt.Advance(270 * time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "old #42 remote RPC started", func() bool {
		select {
		case <-old42Started:
			return true
		default:
			return false
		}
	})
	close(old42Gate)
	waitForUI(t, tt, 2*time.Second, "old #42 found by remote query", func() bool {
		return tt.HasText("#42") && tt.HasText("legacy bootstrap architecture issue")
	})
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if got := a.draft.Peek(); got != "#42 " {
		t.Fatalf("selecting old remote #42 = %q, want %q", got, "#42 ")
	}

	// 7. Keyword "#auth": immediately shows local #188/#174 during slow remote lookup,
	//    then merges remote older hit #55 when remote completes.
	tt.Type("#auth")
	settleFrames(tt)
	if tt.HasText(completionGitHubSearching[LangZH]) {
		t.Fatalf("#auth with local matches should not show loading skeleton: %v", tt.Texts())
	}
	if !tt.HasText("#188") || !tt.HasText("#174") {
		t.Fatalf("#auth should immediately show matching cached items: %v", tt.Texts())
	}
	tt.Advance(270 * time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "#auth remote RPC started", func() bool {
		select {
		case <-authStarted:
			return true
		default:
			return false
		}
	})
	close(authGate)
	waitForUI(t, tt, 2*time.Second, "#auth remote merge includes #55", func() bool {
		return tt.HasText("#55") && tt.HasText("#188")
	})

	gateMu.Lock()
	blockAll = false
	gateMu.Unlock()
	assertNoFloatingOwnedWrites(t, tt)
}

func TestGitHubCompletionStaleRefreshSelectionAndErrorFallback(t *testing.T) {
	now := time.Date(2026, 12, 31, 15, 0, 0, 0, time.UTC)
	base := client.NewMockClient(client.MockOptions{})

	var (
		mu             sync.Mutex
		phase          = 0
		refreshGate    = make(chan struct{})
		refreshStarted = make(chan struct{}, 1)
		failStarted    = make(chan struct{}, 1)
	)
	stub := &scriptedGHCompleteStub{MockClient: base}
	stub.handler = func(ctx context.Context, hostID string, p protocol.CompletionParams) ([]protocol.Completion, error) {
		mu.Lock()
		ph := phase
		mu.Unlock()
		switch ph {
		case 0:
			return []protocol.Completion{
				ghCompletionItem("XGrin/Shoal", "issue", 195, "OPEN", "first cached issue"),
				ghCompletionItem("XGrin/Shoal", "pr", 188, "OPEN", "second cached pr"),
				ghCompletionItem("XGrin/Shoal", "pr", 174, "MERGED", "third cached pr"),
			}, nil
		case 1:
			select {
			case refreshStarted <- struct{}{}:
			default:
			}
			select {
			case <-refreshGate:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return []protocol.Completion{
				ghCompletionItem("XGrin/Shoal", "issue", 201, "OPEN", "brand new refreshed issue"),
				ghCompletionItem("XGrin/Shoal", "issue", 195, "OPEN", "first cached issue"),
				ghCompletionItem("XGrin/Shoal", "pr", 188, "OPEN", "second cached pr"),
				ghCompletionItem("XGrin/Shoal", "pr", 174, "MERGED", "third cached pr"),
			}, nil
		default:
			select {
			case failStarted <- struct{}{}:
			default:
			}
			return nil, context.DeadlineExceeded
		}
	}

	a := NewApp(stub, Options{Lang: LangZH})
	a.nowFunc = func() time.Time { return now }
	tt := newUITester(t, a.View, 1140, 780)
	defer tt.Close()
	settleFrames(tt)

	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}

	// 1. Seed initial recent cache.
	tt.Type("#")
	tt.Frame()
	tt.Advance(270 * time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "initial cache populated", func() bool {
		return tt.HasText("#195") && tt.HasText("#188")
	})
	tt.Key(0, myui.KeyEscape)
	tt.Key(0, myui.KeyBackspace)
	settleFrames(tt)

	// 2. Advance past 30s TTL -> reopen "#": cached items appear immediately while
	//    background refresh runs. Navigating down to #188 must stay glued to #188
	//    even when #201 prepends at index 0.
	mu.Lock()
	phase = 1
	mu.Unlock()
	now = now.Add(35 * time.Second)
	tt.Type("#")
	settleFrames(tt)
	if !tt.HasText("#195") || !tt.HasText("#188") || tt.HasText(completionGitHubSearching[LangZH]) {
		t.Fatalf("stale reopen should immediately show cached items without skeleton: %v", tt.Texts())
	}
	// Move highlight down to #188 (index 1).
	tt.Key(0, myui.KeyDown)
	settleFrames(tt)

	tt.Advance(270 * time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "stale background refresh started", func() bool {
		select {
		case <-refreshStarted:
			return true
		default:
			return false
		}
	})
	close(refreshGate)
	waitForUI(t, tt, 2*time.Second, "refreshed #201 prepended", func() bool {
		return tt.HasText("#201") && tt.HasText("brand new refreshed issue")
	})
	// Enter must still insert #188 (not #195 which shifted into index 1!).
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if got := a.draft.Peek(); got != "#188 " {
		t.Fatalf("background refresh shifted selection: got %q, want %q", got, "#188 ")
	}

	// 3. Advance past TTL again and fail the background refresh with DeadlineExceeded:
	//    valid cached candidates must stay visible and selectable instead of showing error.
	mu.Lock()
	phase = 2
	mu.Unlock()
	now = now.Add(35 * time.Second)
	tt.Type("#")
	settleFrames(tt)
	if !tt.HasText("#201") {
		t.Fatalf("stale cache should show #201 immediately: %v", tt.Texts())
	}
	tt.Advance(270 * time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "failing background refresh ran", func() bool {
		select {
		case <-failStarted:
			return true
		default:
			return false
		}
	})
	settleFrames(tt)
	if tt.HasText("GitHub 查询超时") || !tt.HasText("#201") {
		t.Fatalf("transient refresh timeout should preserve cached items: %v", tt.Texts())
	}
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if got := a.draft.Peek(); got != "#188 #201 " {
		t.Fatalf("selecting preserved cached item after refresh failure = %q, want %q", got, "#188 #201 ")
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestGitHubCompletionLateResponseCrossRepoAndMultiHostIsolation(t *testing.T) {
	now := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)
	base := client.NewMockClient(client.MockOptions{})

	gate42 := make(chan struct{})
	started42 := make(chan struct{}, 1)
	gate77 := make(chan struct{})
	started77 := make(chan struct{}, 1)
	gateShoalLate := make(chan struct{})
	startedShoalLate := make(chan struct{}, 1)
	gateMygo := make(chan struct{})
	startedMygo := make(chan struct{}, 1)
	gateHostB := make(chan struct{})
	startedHostB := make(chan struct{}, 1)
	gatePurge := make(chan struct{})
	startedPurge := make(chan struct{}, 1)
	donePurge := make(chan struct{}, 1)

	hosts := base.Hosts()
	var hostA, hostB string
	for _, h := range hosts {
		if h.ConnState != client.ConnConnected {
			continue
		}
		if hostA == "" {
			hostA = h.ID
		} else if hostB == "" {
			hostB = h.ID
			break
		}
	}
	if hostA == "" || hostB == "" {
		t.Fatalf("expected at least two connected hosts in MockClient, got %+v", hosts)
	}

	stub := &scriptedGHCompleteStub{MockClient: base}
	stub.handler = func(ctx context.Context, hostID string, p protocol.CompletionParams) ([]protocol.Completion, error) {
		if hostID == hostB {
			select {
			case startedHostB <- struct{}{}:
			default:
			}
			select {
			case <-gateHostB:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			repo := p.Repo
			if repo == "" {
				repo = "HostB/Repo"
			}
			return []protocol.Completion{
				ghCompletionItem(repo, "issue", 901, "OPEN", "host-b isolated issue"),
			}, nil
		}
		if strings.EqualFold(p.Repo, "egoist/mygo") {
			select {
			case startedMygo <- struct{}{}:
			default:
			}
			select {
			case <-gateMygo:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return []protocol.Completion{
				ghCompletionItem("egoist/mygo", "pr", 3286, "MERGED", "terminal: build libghostty-vt"),
			}, nil
		}
		switch p.Query {
		case "42":
			select {
			case started42 <- struct{}{}:
			default:
			}
			select {
			case <-gate42:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return []protocol.Completion{
				ghCompletionItem("XGrin/Shoal", "issue", 42, "OPEN", "late query 42 result"),
			}, nil
		case "77":
			select {
			case started77 <- struct{}{}:
			default:
			}
			select {
			case <-gate77:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return []protocol.Completion{
				ghCompletionItem("XGrin/Shoal", "issue", 77, "OPEN", "active query 77 result"),
			}, nil
		case "late":
			select {
			case startedShoalLate <- struct{}{}:
			default:
			}
			select {
			case <-gateShoalLate:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return []protocol.Completion{
				ghCompletionItem("XGrin/Shoal", "issue", 505, "OPEN", "late shoal result must not overwrite mygo"),
			}, nil
		case "purge":
			select {
			case startedPurge <- struct{}{}:
			default:
			}
			select {
			case <-gatePurge:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			defer func() {
				select {
				case donePurge <- struct{}{}:
				default:
				}
			}()
			return []protocol.Completion{
				ghCompletionItem("XGrin/Shoal", "issue", 606, "OPEN", "post-purge stale response"),
			}, nil
		default:
			return base.Complete(ctx, hostID, p)
		}
	}

	a := NewApp(stub, Options{Lang: LangZH})
	a.nowFunc = func() time.Time { return now }
	tt := newUITester(t, a.View, 1140, 780)
	defer tt.Close()
	settleFrames(tt)

	// Ensure we start on hostA.
	sessionsA := a.sessionsByH.Peek()[hostA]
	sessionsB := a.sessionsByH.Peek()[hostB]
	if len(sessionsA) == 0 || len(sessionsB) == 0 {
		t.Fatalf("expected sessions on both %q and %q", hostA, hostB)
	}
	selectSessionAndWait(t, tt, a, sessionsA[0].Key(), false)
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}

	// 1. Late response from an older query (#42) must not overwrite the newer active query (#77),
	//    but still updates #42's own cache bucket cleanly.
	tt.Type("#42")
	tt.Frame()
	tt.Advance(270 * time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "#42 RPC started", func() bool {
		select {
		case <-started42:
			return true
		default:
			return false
		}
	})

	tt.Key(myui.Cmd, myui.KeyA)
	tt.Type("#77")
	tt.Frame()
	tt.Advance(270 * time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "#77 RPC started", func() bool {
		select {
		case <-started77:
			return true
		default:
			return false
		}
	})
	close(gate77)
	waitForUI(t, tt, 2*time.Second, "#77 displayed", func() bool {
		return tt.HasText("#77") && tt.HasText("active query 77 result")
	})

	// Now release late #42 response!
	close(gate42)
	// Give postUI a moment to deliver late #42 into cache.
	waitForUI(t, tt, 2*time.Second, "late #42 cached in background", func() bool {
		hit := a.githubCompletionCache().lookup(hostA, ghWorkspaceScope{hostID: hostA, workspaceID: a.activeSess.Peek().WorkspaceID}, "", "42", now)
		return len(hit.items) == 1 && hit.items[0].Number == 42
	})
	settleFrames(tt)
	if !tt.HasText("#77") || tt.HasText("late query 42 result") {
		t.Fatalf("late #42 response overwrote active #77 UI: %v", tt.Texts())
	}

	// 2. Cross-repo owner/repo# shows only its own candidates and is immune to late current-repo responses.
	tt.Key(myui.Cmd, myui.KeyA)
	tt.Type("#late")
	tt.Frame()
	tt.Advance(270 * time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "#late RPC started", func() bool {
		select {
		case <-startedShoalLate:
			return true
		default:
			return false
		}
	})

	tt.Key(myui.Cmd, myui.KeyA)
	tt.Type("egoist/mygo#")
	tt.Frame()
	// Must show loading skeleton, NEVER Shoal's cached #77 or #42!
	waitForUI(t, tt, time.Second, "cross-repo cold loading skeleton", func() bool {
		return tt.HasText(completionGitHubSearching[LangZH])
	})
	if tt.HasText("#77") || tt.HasText("#42") {
		t.Fatalf("cross-repo egoist/mygo# leaked Shoal cached items: %v", tt.Texts())
	}
	tt.Advance(270 * time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "egoist/mygo# RPC started", func() bool {
		select {
		case <-startedMygo:
			return true
		default:
			return false
		}
	})
	close(gateMygo)
	waitForUI(t, tt, 2*time.Second, "egoist/mygo#3286 displayed", func() bool {
		return tt.HasText("#3286") && tt.HasText("terminal: build libghostty-vt")
	})

	// Release late Shoal #late response -> must not contaminate open egoist/mygo# UI!
	close(gateShoalLate)
	waitForUI(t, tt, 2*time.Second, "late Shoal #505 cached under Shoal only", func() bool {
		hit := a.githubCompletionCache().lookup(hostA, ghWorkspaceScope{hostID: hostA, workspaceID: a.activeSess.Peek().WorkspaceID}, "", "505", now)
		return len(hit.items) == 1 && hit.items[0].Number == 505
	})
	settleFrames(tt)
	if !tt.HasText("#3286") || tt.HasText("late shoal result must not overwrite mygo") {
		t.Fatalf("late Shoal response contaminated egoist/mygo# UI: %v", tt.Texts())
	}

	// Verify explicit same-repo XGrin/Shoal#77 reuses Shoal cache AND inserts explicit prefix "XGrin/Shoal#77 ".
	tt.Key(myui.Cmd, myui.KeyA)
	tt.Type("XGrin/Shoal#77")
	settleFrames(tt)
	if !tt.HasText("#77") || tt.HasText(completionGitHubSearching[LangZH]) {
		t.Fatalf("explicit XGrin/Shoal#77 should reuse Shoal cache immediately: %v", tt.Texts())
	}
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if got := a.draft.Peek(); got != "XGrin/Shoal#77 " {
		t.Fatalf("explicit same-repo insert = %q, want %q", got, "XGrin/Shoal#77 ")
	}

	// 2b. Different workspace on the SAME hostA (ws-infra) must not reuse ws-shoal's implicit "#" cache.
	var otherWSA client.SessionKey
	for _, s := range sessionsA {
		if s.WorkspaceID != "" && s.WorkspaceID != sessionsA[0].WorkspaceID && s.ParentSessionID == "" {
			otherWSA = s.Key()
			break
		}
	}
	if otherWSA.SessionID == "" {
		t.Fatalf("expected another workspace session on %q", hostA)
	}
	selectSessionAndWait(t, tt, a, otherWSA, false)
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Key(myui.Cmd, myui.KeyA)
	tt.Key(0, myui.KeyBackspace)
	settleFrames(tt)
	tt.Type("#")
	tt.Frame()
	waitForUI(t, tt, time.Second, "ws-infra cold loading without leaking ws-shoal cache", func() bool {
		return tt.HasText(completionGitHubSearching[LangZH])
	})
	if tt.HasText("#77") || tt.HasText("#42") || tt.HasText("#505") {
		t.Fatalf("other workspace on same host leaked ws-shoal cached candidates: %v", tt.Texts())
	}
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)

	// 3. Multi-host isolation: switching to hostB must NEVER show hostA's cached candidates
	//    (neither implicit "#" nor explicit "egoist/mygo#").
	selectSessionAndWait(t, tt, a, sessionsB[0].Key(), false)
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Key(myui.Cmd, myui.KeyA)
	tt.Key(0, myui.KeyBackspace)
	settleFrames(tt)
	tt.Type("egoist/mygo#")
	tt.Frame()
	waitForUI(t, tt, time.Second, "hostB egoist/mygo# cold loading", func() bool {
		return tt.HasText(completionGitHubSearching[LangZH])
	})
	if tt.HasText("#3286") || tt.HasText("terminal: build libghostty-vt") {
		t.Fatalf("hostB leaked hostA's cached egoist/mygo# candidates: %v", tt.Texts())
	}
	tt.Advance(270 * time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "hostB RPC started", func() bool {
		select {
		case <-startedHostB:
			return true
		default:
			return false
		}
	})
	close(gateHostB)
	waitForUI(t, tt, 2*time.Second, "hostB own result displayed", func() bool {
		return tt.HasText("#901") && tt.HasText("host-b isolated issue")
	})

	// 4. Host purge invalidates in-flight responses for that host so they never repopulate cache.
	selectSessionAndWait(t, tt, a, sessionsA[0].Key(), false)
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Key(myui.Cmd, myui.KeyA)
	tt.Type("#purge")
	tt.Frame()
	tt.Advance(270 * time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "#purge RPC started", func() bool {
		select {
		case <-startedPurge:
			return true
		default:
			return false
		}
	})
	a.purgeGitHubCompletionsForHost(hostA)
	close(gatePurge)
	waitForUI(t, tt, 2*time.Second, "#purge RPC returned", func() bool {
		select {
		case <-donePurge:
			return true
		default:
			return false
		}
	})
	postFlushed := false
	a.postUI(func() { postFlushed = true })
	waitForUI(t, tt, 2*time.Second, "postUI queue flushed after purge", func() bool {
		return postFlushed
	})
	settleFrames(tt)
	wsA := a.activeSess.Peek().WorkspaceID
	if hit := a.githubCompletionCache().lookup(hostA, ghWorkspaceScope{hostID: hostA, workspaceID: wsA}, "", "606", now); len(hit.items) != 0 {
		t.Fatalf("in-flight response after purgeGitHubCompletionsForHost polluted cache: %+v", hit)
	}
	if tt.HasText("#606") || tt.HasText("post-purge stale response") {
		t.Fatalf("in-flight response after purgeGitHubCompletionsForHost leaked to UI: %v", tt.Texts())
	}
	// Ensure hostB's cache was untouched by purging hostA.
	if hit := a.githubCompletionCache().lookup(hostB, ghWorkspaceScope{hostID: hostB}, "egoist/mygo", "", now); len(hit.items) != 1 || hit.items[0].Number != 901 {
		t.Fatalf("purging hostA affected hostB cache: %+v", hit)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestGitHubCompletionCacheMergesKnownWithQuerySnapshot(t *testing.T) {
	now := time.Date(2026, 12, 31, 17, 0, 0, 0, time.UTC)
	cache := &ghCompletionCache{}
	scope := ghWorkspaceScope{hostID: "host-a", workspaceID: "ws-shoal"}

	// 1. Keyword query "#valid" returns Empty before recent list is loaded.
	disp, _ := cache.record("host-a", scope, "", "valid", []protocol.Completion{{
		Status: protocol.CompletionStatusEmpty,
		Repo:   "XGrin/Shoal",
	}}, now)
	if len(disp) != 1 || disp[0].Status != protocol.CompletionStatusEmpty {
		t.Fatalf("initial #valid record = %+v, want Empty", disp)
	}

	// 1 second later, recent list loads #188 (title contains "validation").
	recent := []protocol.Completion{
		ghCompletionItem("XGrin/Shoal", "pr", 188, "OPEN", "fix(auth): enforce token validation"),
		ghCompletionItem("XGrin/Shoal", "pr", 174, "MERGED", "feat(auth): remote pairing check"),
	}
	cache.record("host-a", scope, "", "", recent, now.Add(time.Second))

	// At t+2s (fresh window): #vali -> #valid -> #valida all immediately surface #188;
	// #valid reuses its fresh snapshot without requiring an extra RPC.
	t2 := now.Add(2 * time.Second)
	for _, tc := range []struct {
		query       string
		needsRemote bool
	}{
		{"vali", true},
		{"valid", false},
		{"valida", true},
	} {
		hit := cache.lookup("host-a", scope, "", tc.query, t2)
		if len(hit.items) != 1 || hit.items[0].Number != 188 || hit.needsRemote != tc.needsRemote {
			t.Fatalf("lookup(%q) at t+2s = %+v, want [#188] needsRemote=%v", tc.query, hit, tc.needsRemote)
		}
	}

	// At t+35s (stale window): #valid still returns #188 immediately while requesting refresh.
	hit := cache.lookup("host-a", scope, "", "valid", now.Add(35*time.Second))
	if len(hit.items) != 1 || hit.items[0].Number != 188 || !hit.needsRemote {
		t.Fatalf("stale lookup(valid) = %+v, want [#188] + needsRemote", hit)
	}

	// 2. Partial query snapshot preserves remote-only hits, refreshes metadata from known,
	//    deduplicates overlapping items, and includes newly loaded matches.
	cache2 := &ghCompletionCache{}
	remoteOnly55 := ghCompletionItem("XGrin/Shoal", "issue", 55, "CLOSED", "legacy oauth migration") // matched server-side body, no "auth" in title
	stale174 := ghCompletionItem("XGrin/Shoal", "pr", 174, "OPEN", "feat(auth): remote pairing check")
	cache2.record("host-a", scope, "", "auth", []protocol.Completion{remoteOnly55, stale174}, now)
	// Later "#" loads #188 and updated #174 (MERGED).
	cache2.record("host-a", scope, "", "", recent, now.Add(time.Second))

	hit = cache2.lookup("host-a", scope, "", "auth", t2)
	if hit.needsRemote || len(hit.items) != 3 ||
		hit.items[0].Number != 55 ||
		hit.items[1].Number != 174 || hit.items[1].State != "MERGED" ||
		hit.items[2].Number != 188 {
		t.Fatalf("merged fresh #auth = %+v, want [#55, #174(MERGED), #188] needsRemote=false", hit)
	}
	hit = cache2.lookup("host-a", scope, "", "auth", now.Add(35*time.Second))
	if !hit.needsRemote || len(hit.items) != 3 || hit.items[0].Number != 55 || hit.items[2].Number != 188 {
		t.Fatalf("merged stale #auth = %+v, want [#55, #174, #188] needsRemote=true", hit)
	}

	// 3. Partial numeric snapshot promotes exact numeric match loaded later and deduplicates.
	cache3 := &ghCompletionCache{}
	cache3.record("host-a", scope, "", "19", []protocol.Completion{
		ghCompletionItem("XGrin/Shoal", "pr", 193, "DRAFT", "wip cache"),
	}, now)
	cache3.record("host-a", scope, "", "", []protocol.Completion{
		ghCompletionItem("XGrin/Shoal", "issue", 195, "OPEN", "completion"),
		ghCompletionItem("XGrin/Shoal", "issue", 19, "OPEN", "exact nineteen"),
		ghCompletionItem("XGrin/Shoal", "pr", 193, "OPEN", "wip cache ready"),
	}, now.Add(time.Second))
	hit = cache3.lookup("host-a", scope, "", "19", t2)
	if hit.needsRemote || len(hit.items) != 3 ||
		hit.items[0].Number != 19 ||
		hit.items[1].Number != 193 || hit.items[1].State != "OPEN" ||
		hit.items[2].Number != 195 {
		t.Fatalf("merged numeric #19 = %+v, want [#19, #193(OPEN), #195] needsRemote=false", hit)
	}
}

func TestGitHubCompletionKeywordBeforeRecentContinuousTypingAndStaleRefresh(t *testing.T) {
	now := time.Date(2026, 12, 31, 18, 0, 0, 0, time.UTC)
	base := client.NewMockClient(client.MockOptions{})

	var (
		mu             sync.Mutex
		validCallCount = 0
		staleGate1     = make(chan struct{})
		staleStarted1  = make(chan struct{}, 1)
		staleGate2     = make(chan struct{})
		staleStarted2  = make(chan struct{}, 1)
		staleDone2     = make(chan struct{}, 1)
		blockOther     = false
	)
	stub := &scriptedGHCompleteStub{MockClient: base}
	stub.handler = func(ctx context.Context, hostID string, p protocol.CompletionParams) ([]protocol.Completion, error) {
		switch p.Query {
		case "valid":
			mu.Lock()
			validCallCount++
			n := validCallCount
			mu.Unlock()
			switch n {
			case 1:
				// Initial cold #valid simulates GitHub Search missing substring "valid" in "validation".
				return []protocol.Completion{{Status: protocol.CompletionStatusEmpty, Repo: "XGrin/Shoal"}}, nil
			case 2:
				select {
				case staleStarted1 <- struct{}{}:
				default:
				}
				select {
				case <-staleGate1:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				return []protocol.Completion{{Status: protocol.CompletionStatusEmpty, Repo: "XGrin/Shoal"}}, nil
			default:
				select {
				case staleStarted2 <- struct{}{}:
				default:
				}
				select {
				case <-staleGate2:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				defer func() {
					select {
					case staleDone2 <- struct{}{}:
					default:
					}
				}()
				return []protocol.Completion{{Status: protocol.CompletionStatusEmpty, Repo: "XGrin/Shoal"}}, nil
			}
		case "":
			return base.Complete(ctx, hostID, p)
		default:
			mu.Lock()
			blocked := blockOther
			mu.Unlock()
			if blocked {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return base.Complete(ctx, hostID, p)
		}
	}

	a := NewApp(stub, Options{Lang: LangZH})
	a.nowFunc = func() time.Time { return now }
	tt := newUITester(t, a.View, 1140, 780)
	defer tt.Close()
	settleFrames(tt)

	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}

	// 1. Cold "#valid" returns Empty (RPC #1).
	tt.Type("#valid")
	tt.Frame()
	tt.Advance(270 * time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "cold #valid empty status", func() bool {
		return tt.HasText("没有匹配的 Issue 或 PR")
	})
	if got := stub.ghCallCount(); got != 1 {
		t.Fatalf("after cold #valid, ghCallCount = %d, want 1", got)
	}

	// 2. One second later, load recent "#" list containing #188 ("...token validation") (RPC #2).
	now = now.Add(time.Second)
	tt.Key(myui.Cmd, myui.KeyA)
	tt.Type("#")
	tt.Frame()
	tt.Advance(270 * time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "recent # list loaded with #188", func() bool {
		return tt.HasText("#188") && tt.HasText("#195")
	})
	if got := stub.ghCallCount(); got != 2 {
		t.Fatalf("after recent #, ghCallCount = %d, want 2", got)
	}

	// 3. At t+2s (within 30s fresh window): continuously type #vali -> #valid -> #valida
	//    with remote blocked; #188 must remain immediately visible and selectable at every step,
	//    and #valid must NOT trigger an extra RPC during the fresh window.
	mu.Lock()
	blockOther = true
	mu.Unlock()
	now = now.Add(time.Second)

	tt.Type("vali")
	settleFrames(tt)
	if !tt.HasText("#188") || tt.HasText(completionGitHubSearching[LangZH]) || tt.HasText("没有匹配的 Issue 或 PR") {
		t.Fatalf("#vali should immediately show #188: %v", tt.Texts())
	}

	tt.Type("d")
	settleFrames(tt)
	if !tt.HasText("#188") || tt.HasText(completionGitHubSearching[LangZH]) || tt.HasText("没有匹配的 Issue 或 PR") {
		t.Fatalf("#valid must surface known #188 instead of old Empty snapshot: %v", tt.Texts())
	}
	// Advance past debounce on #valid: fresh snapshot must not fire any extra RPC.
	tt.Advance(350 * time.Millisecond)
	settleFrames(tt)
	if got := stub.ghCallCount(); got != 2 {
		t.Fatalf("fresh #valid triggered extra RPC: got %d, want 2", got)
	}

	tt.Type("a")
	settleFrames(tt)
	if !tt.HasText("#188") || tt.HasText(completionGitHubSearching[LangZH]) || tt.HasText("没有匹配的 Issue 或 PR") {
		t.Fatalf("#valida should continue showing #188 immediately: %v", tt.Texts())
	}

	// Backspace back to #valid and immediately select #188 with Enter (0 extra RPCs).
	tt.Key(0, myui.KeyBackspace)
	settleFrames(tt)
	if !tt.HasText("#188") {
		t.Fatalf("backspacing to #valid lost #188: %v", tt.Texts())
	}
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if got := a.draft.Peek(); got != "#188 " {
		t.Fatalf("selecting #188 on fresh #valid = %q, want %q", got, "#188 ")
	}
	if got := stub.ghCallCount(); got != 2 {
		t.Fatalf("fresh #valid selection triggered extra RPC: got %d, want 2", got)
	}

	// 4. Advance past 30s TTL (stale): typing #valid shows #188 immediately and keeps it
	//    selectable even while the stale background refresh RPC is in flight.
	now = now.Add(35 * time.Second)
	tt.Type("#valid")
	settleFrames(tt)
	if !tt.HasText("#188") || tt.HasText(completionGitHubSearching[LangZH]) {
		t.Fatalf("stale #valid should immediately display #188 without skeleton: %v", tt.Texts())
	}
	tt.Advance(270 * time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "stale #valid refresh RPC started", func() bool {
		select {
		case <-staleStarted1:
			return true
		default:
			return false
		}
	})
	settleFrames(tt)
	if !tt.HasText("#188") {
		t.Fatalf("#188 disappeared during stale #valid background refresh: %v", tt.Texts())
	}
	// Select #188 BEFORE slow stale refresh returns!
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if got := a.draft.Peek(); got != "#188 #188 " {
		t.Fatalf("selecting #188 during stale refresh = %q, want %q", got, "#188 #188 ")
	}
	close(staleGate1)

	// 5. Advance past TTL again and let stale refresh complete with Empty:
	//    #188 must remain visible after Empty arrives.
	now = now.Add(35 * time.Second)
	tt.Type("#valid")
	settleFrames(tt)
	if !tt.HasText("#188") {
		t.Fatalf("second stale #valid should show #188 immediately: %v", tt.Texts())
	}
	tt.Advance(270 * time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "second stale #valid refresh RPC started", func() bool {
		select {
		case <-staleStarted2:
			return true
		default:
			return false
		}
	})
	close(staleGate2)
	waitForUI(t, tt, 2*time.Second, "second stale #valid RPC returned", func() bool {
		select {
		case <-staleDone2:
			return true
		default:
			return false
		}
	})
	stale2Flushed := false
	a.postUI(func() { stale2Flushed = true })
	waitForUI(t, tt, 2*time.Second, "second stale #valid UI post flushed", func() bool {
		return stale2Flushed
	})
	settleFrames(tt)
	if !tt.HasText("#188") || tt.HasText("没有匹配的 Issue 或 PR") {
		t.Fatalf("stale #valid Empty response hid known #188: %v", tt.Texts())
	}
	assertNoFloatingOwnedWrites(t, tt)
}
