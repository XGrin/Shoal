package ui

import (
	"context"
	"errors"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
)

type stashAndDraftStub struct {
	client.Client
	mu              sync.Mutex
	branch          string
	defaultBranch   string
	remote          string
	changes         []protocol.Change
	branches        []string
	stashes         []protocol.StashEntry
	switchErr       error
	draftCommitMsg  string
	draftCommitErr  error
	draftBlockCh    chan struct{}
	statusBlockCh   chan struct{}
	statusBlockedCh chan struct{}
	reqs            []protocol.RepositoryRequest
	stashPushCalls  atomic.Int32
	switchCalls     atomic.Int32
	draftCalls      atomic.Int32
}

func newStashAndDraftStub(mc *client.MockClient) *stashAndDraftStub {
	return &stashAndDraftStub{
		Client:         mc,
		branch:         "feat/git-stash-ai-draft",
		defaultBranch:  "main",
		remote:         "origin",
		branches:       []string{"feat/git-stash-ai-draft", "main"},
		draftCommitMsg: "feat(git): add native stash actions and AI commit drafting",
		changes: []protocol.Change{
			{Path: "internal/engine/stash.go", Status: "M", Staged: true, Added: 42, Deleted: 8},
			{Path: "internal/engine/git_draft.go", Status: "A", Staged: true, Added: 24, Deleted: 4},
		},
		stashes: []protocol.StashEntry{
			{
				Index:     0,
				Ref:       "stash@{0}",
				OID:       "1111111111111111111111111111111111111111",
				Message:   "wip: experiment with compact diff layout",
				Branch:    "feat/git-stash-ai-draft",
				Timestamp: time.Now().Add(-15 * time.Minute).Unix(),
			},
			{
				Index:     1,
				Ref:       "stash@{1}",
				OID:       "2222222222222222222222222222222222222222",
				Message:   "temp: debug remote host reconnect",
				Branch:    "main",
				Timestamp: time.Now().Add(-2 * time.Hour).Unix(),
			},
		},
	}
}

func (s *stashAndDraftStub) Repository(ctx context.Context, _ string, p protocol.RepositoryRequest) (protocol.RepositoryResult, error) {
	s.mu.Lock()
	s.reqs = append(s.reqs, p)
	blockCh := s.draftBlockCh
	statusBlockCh := s.statusBlockCh
	statusBlockedCh := s.statusBlockedCh
	s.mu.Unlock()

	if p.Action == "git.draft_commit" && blockCh != nil {
		select {
		case <-ctx.Done():
			return protocol.RepositoryResult{}, ctx.Err()
		case <-blockCh:
		}
	}
	if p.Action == "status" && statusBlockCh != nil {
		if statusBlockedCh != nil {
			select {
			case statusBlockedCh <- struct{}{}:
			default:
			}
		}
		select {
		case <-ctx.Done():
			return protocol.RepositoryResult{}, ctx.Err()
		case <-statusBlockCh:
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	switch p.Action {
	case "probe":
		return protocol.RepositoryResult{GitState: protocol.GitReady}, nil
	case "status":
		return protocol.RepositoryResult{
			GitState:      protocol.GitReady,
			Branch:        s.branch,
			DefaultBranch: s.defaultBranch,
			BaseBranch:    s.remote + "/" + s.defaultBranch,
			Remote:        s.remote,
			Upstream:      s.remote + "/" + s.branch,
			Ahead:         1,
			Author:        "Linus Chen",
			Changes:       slices.Clone(s.changes),
			StashCount:    len(s.stashes),
		}, nil
	case "branches":
		return protocol.RepositoryResult{
			Branch:         s.branch,
			Branches:       slices.Clone(s.branches),
			RemoteBranches: []string{"origin/main"},
		}, nil
	case "switch":
		s.switchCalls.Add(1)
		if s.switchErr != nil {
			return protocol.RepositoryResult{}, s.switchErr
		}
		s.branch = p.Branch
		return protocol.RepositoryResult{Branch: s.branch}, nil
	case "stash.list":
		return protocol.RepositoryResult{
			Stashes:    slices.Clone(s.stashes),
			StashCount: len(s.stashes),
		}, nil
	case "stash.push":
		s.stashPushCalls.Add(1)
		msg := strings.TrimSpace(p.Message)
		if msg == "" {
			msg = "WIP on " + s.branch
		}
		oid := fmt.Sprintf("%040x", len(s.stashes)+10)
		s.stashes = append([]protocol.StashEntry{{
			Index:     0,
			Ref:       "stash@{0}",
			OID:       oid,
			Message:   msg,
			Branch:    s.branch,
			Timestamp: time.Now().Unix(),
		}}, s.stashes...)
		for i := range s.stashes {
			s.stashes[i].Index = i
			s.stashes[i].Ref = fmt.Sprintf("stash@{%d}", i)
		}
		s.changes = nil
		s.switchErr = nil
		return protocol.RepositoryResult{
			Stashes:    slices.Clone(s.stashes),
			StashCount: len(s.stashes),
		}, nil
	case "stash.apply":
		idx := slices.IndexFunc(s.stashes, func(e protocol.StashEntry) bool { return e.OID == p.Revision })
		if idx < 0 {
			return protocol.RepositoryResult{}, errors.New("OID mismatch")
		}
		return protocol.RepositoryResult{
			Stashes:    slices.Clone(s.stashes),
			StashCount: len(s.stashes),
		}, nil
	case "stash.pop", "stash.drop":
		idx := slices.IndexFunc(s.stashes, func(e protocol.StashEntry) bool { return e.OID == p.Revision })
		if idx < 0 {
			return protocol.RepositoryResult{}, errors.New("OID mismatch")
		}
		s.stashes = slices.Delete(s.stashes, idx, idx+1)
		for i := range s.stashes {
			s.stashes[i].Index = i
			s.stashes[i].Ref = fmt.Sprintf("stash@{%d}", i)
		}
		return protocol.RepositoryResult{
			Stashes:    slices.Clone(s.stashes),
			StashCount: len(s.stashes),
		}, nil
	case "git.draft_commit":
		s.draftCalls.Add(1)
		if s.draftCommitErr != nil {
			return protocol.RepositoryResult{}, s.draftCommitErr
		}
		return protocol.RepositoryResult{
			CommitMessage: s.draftCommitMsg,
			DraftSource:   "ai",
		}, nil
	case "pr.draft":
		return protocol.RepositoryResult{
			Branch:      s.branch,
			BaseBranch:  s.defaultBranch,
			PRTitle:     "支持 Git Stash 管理与 AI 辅助提交/PR 起草",
			PRBody:      "- 新增 Git Stash 应用、弹出与删除操作\n- 集成 AI 辅助提交信息与 PR 内容起草",
			DraftSource: "ai",
		}, nil
	case "pr.create":
		return protocol.RepositoryResult{
			Branch:     s.branch,
			BaseBranch: p.Base,
			PullNumber: 208,
			PullURL:    "https://github.com/xgrin/shoal/pull/208",
		}, nil
	case "diff":
		return protocol.RepositoryResult{
			Before: "package engine\n\nfunc old() {}\n",
			After:  "package engine\n\nfunc updated() {}\n",
		}, nil
	case "github.view":
		return protocol.RepositoryResult{
			GitHub: &protocol.GitHubItem{Title: "支持 Git Stash 管理与 AI 辅助提交/PR 起草", State: "OPEN"},
		}, nil
	default:
		return protocol.RepositoryResult{}, nil
	}
}

func openChangesTabForTest(t *testing.T, stub *stashAndDraftStub, lang Lang) (*App, *panelGitState) {
	t.Helper()
	a := NewApp(stub, Options{Lang: lang})
	key := client.SessionKey{HostID: "local-mac", SessionID: "sess-git-pr-flow"}
	a.selectSession(key, false)
	target := a.currentPanelTarget()
	st := a.panelSessionFor(target.scopeKey())
	st.openChangesTab(lang)
	a.inspectorOpen.Set(true)
	return a, st.git
}

func TestGitPanelStashPopoverAndLifecycle(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true, IncludeGitPRFixtures: true})
	stub := newStashAndDraftStub(mc)
	a, g := openChangesTabForTest(t, stub, LangZH)

	tt := newUITester(t, a.View, 1360, 860)
	defer tt.Close()
	settleFrames(tt)

	waitForUI(t, tt, 3*time.Second, "Stash ghost icon button with count 2 rendered", func() bool {
		_, ok := tt.AccessNamed("管理 Stash")
		return ok && tt.HasExactText("2") && !tt.HasExactText("Stash")
	})

	// Open Stash popover.
	if err := tt.Click("管理 Stash"); err != nil {
		t.Fatalf("click 管理 Stash: %v", err)
	}
	waitForUI(t, tt, 3*time.Second, "stash entries listed in popover", func() bool {
		return tt.HasText("wip: experiment with compact diff layout") && tt.HasText("temp: debug remote host reconnect")
	})

	// Enter note, toggle Include untracked, and click Stash changes.
	g.stashNote.Set("wip: before switching branch")
	settleFrames(tt)
	if err := tt.Click("包含未跟踪文件"); err != nil {
		t.Fatalf("click 包含未跟踪文件: %v", err)
	}
	settleFrames(tt)
	if err := tt.Click("暂存更改"); err != nil {
		t.Fatalf("click 暂存更改: %v", err)
	}
	waitForUI(t, tt, 3*time.Second, "new stash pushed", func() bool {
		return stub.stashPushCalls.Load() == 1 && tt.HasText("wip: before switching branch")
	})

	// Verify stash.push request carried message and IncludeUntracked=true.
	stub.mu.Lock()
	var pushReq *protocol.RepositoryRequest
	for i := range stub.reqs {
		if stub.reqs[i].Action == "stash.push" {
			pushReq = &stub.reqs[i]
			break
		}
	}
	stub.mu.Unlock()
	if pushReq == nil || pushReq.Message != "wip: before switching branch" || !pushReq.IncludeUntracked {
		t.Fatalf("unexpected stash.push request: %+v", pushReq)
	}

	// Clicking Drop opens confirmation dialog first and does NOT drop immediately.
	if err := tt.Click("删除 stash@{0}"); err != nil {
		t.Fatalf("click 删除 stash@{0}: %v", err)
	}
	waitForUI(t, tt, 3*time.Second, "drop confirmation dialog visible", func() bool {
		return g.stashDropOpen.Peek() && tt.HasText("删除此 Stash 记录？")
	})
	if len(g.stashes.Peek()) != 3 {
		t.Fatalf("expected stash not dropped before confirmation, got %d", len(g.stashes.Peek()))
	}
	if err := tt.Click("删除"); err != nil {
		t.Fatalf("click confirm 删除: %v", err)
	}
	waitForUI(t, tt, 3*time.Second, "top stash dropped after confirmation", func() bool {
		return !g.stashDropOpen.Peek() && !tt.HasText("wip: before switching branch") && len(g.stashes.Peek()) == 2
	})
}

func TestGitPanelStashAndContinueOnSwitchOverwrite(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true, IncludeGitPRFixtures: true})
	stub := newStashAndDraftStub(mc)
	stub.switchErr = errors.New("error: Your local changes to the following files would be overwritten by checkout:\n\tinternal/engine/stash.go")
	a, _ := openChangesTabForTest(t, stub, LangZH)

	tt := newUITester(t, a.View, 1360, 860)
	defer tt.Close()
	settleFrames(tt)

	waitForUI(t, tt, 3*time.Second, "branch button ready", func() bool {
		return tt.HasText("feat/git-stash-ai-draft")
	})

	// Trigger switch to main, which fails with local overwrite error.
	if err := tt.Click("切换分支"); err != nil {
		t.Fatalf("click 切换分支: %v", err)
	}
	waitForUI(t, tt, 3*time.Second, "branch list open", func() bool {
		return tt.HasExactText("main")
	})
	if err := tt.Click("main"); err != nil {
		t.Fatalf("click main: %v", err)
	}
	waitForUI(t, tt, 3*time.Second, "local overwrite error card with Stash & continue CTA", func() bool {
		return tt.HasText("本地更改会被覆盖") && tt.HasExactText("一键 Stash 并继续")
	})

	// Click "一键 Stash 并继续": must run stash.push then retry switch to main.
	if err := tt.Click("一键 Stash 并继续"); err != nil {
		t.Fatalf("click 一键 Stash 并继续: %v", err)
	}
	waitForUI(t, tt, 3*time.Second, "stash pushed and switch retried cleanly", func() bool {
		return stub.stashPushCalls.Load() == 1 && stub.switchCalls.Load() >= 2 && tt.HasText("main") && !tt.HasText("本地更改会被覆盖")
	})
}

// Regression test: an in-flight read-only status refresh triggered after a failed switch
// must not disable or swallow the error card's "Stash & continue" action.
func TestGitPanelStashAndContinueWorksWhileStatusRefreshInFlight(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true, IncludeGitPRFixtures: true})
	stub := newStashAndDraftStub(mc)
	stub.switchErr = errors.New("error: Your local changes to the following files would be overwritten by checkout:\n\tinternal/engine/stash.go")
	a, g := openChangesTabForTest(t, stub, LangZH)

	tt := newUITester(t, a.View, 1360, 860)
	defer tt.Close()
	settleFrames(tt)

	waitForUI(t, tt, 3*time.Second, "initial status loaded and branch button ready", func() bool {
		return g.status.Peek() != nil && tt.HasText("feat/git-stash-ai-draft")
	})

	// Block subsequent status refreshes so the post-failure loadStatus() stays in flight
	// when the user clicks "一键 Stash 并继续".
	blockStatus := make(chan struct{})
	statusEntered := make(chan struct{}, 1)
	stub.mu.Lock()
	stub.statusBlockCh = blockStatus
	stub.statusBlockedCh = statusEntered
	stub.mu.Unlock()
	defer func() {
		stub.mu.Lock()
		if stub.statusBlockCh != nil {
			close(stub.statusBlockCh)
			stub.statusBlockCh = nil
		}
		stub.mu.Unlock()
	}()

	if err := tt.Click("切换分支"); err != nil {
		t.Fatalf("click 切换分支: %v", err)
	}
	waitForUI(t, tt, 3*time.Second, "branch list open", func() bool {
		return tt.HasExactText("main")
	})
	if err := tt.Click("main"); err != nil {
		t.Fatalf("click main: %v", err)
	}
	waitForUI(t, tt, 3*time.Second, "local overwrite error card visible while status refresh blocked", func() bool {
		return tt.HasText("本地更改会被覆盖") && tt.HasExactText("一键 Stash 并继续")
	})
	select {
	case <-statusEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("expected post-failure status refresh to be in flight")
	}
	if !g.refreshing.Peek() {
		t.Fatal("expected g.refreshing to be true while post-failure status refresh is blocked")
	}

	if err := tt.Click("一键 Stash 并继续"); err != nil {
		t.Fatalf("click 一键 Stash 并继续: %v", err)
	}
	waitForUI(t, tt, 3*time.Second, "stash pushed and switch retried while status refresh was blocked", func() bool {
		return stub.stashPushCalls.Load() == 1 && stub.switchCalls.Load() >= 2
	})

	stub.mu.Lock()
	close(stub.statusBlockCh)
	stub.statusBlockCh = nil
	stub.mu.Unlock()

	waitForUI(t, tt, 3*time.Second, "branch switched cleanly after unblocking status refresh", func() bool {
		return tt.HasText("main") && !tt.HasText("本地更改会被覆盖")
	})
}

func TestGitPanelAICommitDraftFillCancelFailureAndCreatePRPill(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true, IncludeGitPRFixtures: true})
	stub := newStashAndDraftStub(mc)
	a, g := openChangesTabForTest(t, stub, LangZH)

	tt := newUITester(t, a.View, 1360, 860)
	defer tt.Close()
	settleFrames(tt)

	waitForUI(t, tt, 3*time.Second, "dock AI Draft and single Primary Commit button ready", func() bool {
		return tt.HasExactText("AI 生成") && tt.HasExactText("提交 2 个文件") && !tt.HasExactText("创建 PR")
	})

	// 1. Click AI 生成 -> fills commit input.
	if err := tt.Click("AI 生成"); err != nil {
		t.Fatalf("click AI 生成: %v", err)
	}
	waitForUI(t, tt, 3*time.Second, "AI commit message populated", func() bool {
		return g.commitMsg.Peek() == stub.draftCommitMsg && stub.draftCalls.Load() == 1
	})

	// 2. Blocking AI draft can be canceled via the 取消 button without overwriting manual text.
	g.commitMsg.Set("manual draft")
	blockCh := make(chan struct{})
	stub.mu.Lock()
	stub.draftBlockCh = blockCh
	stub.draftCommitMsg = "should not overwrite"
	stub.mu.Unlock()
	settleFrames(tt)

	if err := tt.Click("AI 生成"); err != nil {
		t.Fatalf("click AI 生成 (blocking): %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "loading cancel state shown", func() bool {
		return g.commitDrafting.Peek() && tt.HasExactText("取消")
	})
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	close(blockCh)
	waitForUI(t, tt, 2*time.Second, "drafting canceled", func() bool {
		return !g.commitDrafting.Peek()
	})
	if got := g.commitMsg.Peek(); got != "manual draft" {
		t.Fatalf("expected manual draft preserved after cancel, got %q", got)
	}

	// 3. Failure shows toast and keeps manual input usable.
	stub.mu.Lock()
	stub.draftBlockCh = nil
	stub.draftCommitErr = errors.New("agent unavailable")
	stub.mu.Unlock()
	if err := tt.Click("AI 生成"); err != nil {
		t.Fatalf("click AI 生成 (error): %v", err)
	}
	wantDetail := classifyGitError(errors.New("agent unavailable"), LangZH).detail
	waitForUI(t, tt, 2*time.Second, "error toast displayed", func() bool {
		return !g.commitDrafting.Peek() && tt.HasText(wantDetail)
	})
	g.commitMsg.Set("manual fallback commit")
	settleFrames(tt)
	if got := g.commitMsg.Peek(); got != "manual fallback commit" {
		t.Fatalf("manual input broken after AI error: %q", got)
	}
	if err := tt.Click("Dismiss notice"); err != nil {
		t.Fatalf("dismiss error toast: %v", err)
	}
	settleFrames(tt)

	// 4. Open PR dialog via the Commit options dropdown (single Primary split button, no duplicate dock pill)
	// and submit pr.create with SessionID for Engine-side linking.
	if err := tt.Click("提交选项"); err != nil {
		t.Fatalf("click 提交选项: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "commit menu PR action visible", func() bool {
		return tt.HasExactText("提交、推送并创建 PR")
	})
	if err := tt.Click("提交、推送并创建 PR"); err != nil {
		t.Fatalf("click 提交、推送并创建 PR: %v", err)
	}
	waitForUI(t, tt, 3*time.Second, "PR dialog opened", func() bool {
		return g.commitDialogOpen.Peek() && tt.HasText("AI 起草 PR")
	})
	tt.Advance(500 * time.Millisecond)
	settleFrames(tt)
	if err := tt.Click("AI 起草 PR"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 3*time.Second, "draft ready", func() bool { return tt.HasText("AI 已起草") })
	if err := tt.Click("确认创建 PR"); err != nil {
		t.Fatalf("click submit PR: %v", err)
	}
	waitForUI(t, tt, 3*time.Second, "pr.create sent with session ID and PR opened", func() bool {
		stub.mu.Lock()
		defer stub.mu.Unlock()
		var createdWithSession, openedPR bool
		for _, r := range stub.reqs {
			if r.Action == "pr.create" && r.SessionID == "sess-git-pr-flow" {
				createdWithSession = true
			}
			if r.Action == "github.view" && r.GitHubURL == "https://github.com/xgrin/shoal/pull/208" {
				openedPR = true
			}
		}
		return createdWithSession && openedPR
	})
}

func TestGitPanelStashAndPRVisualScreenshots(t *testing.T) {
	if os.Getenv("SHOAL_CAPTURE_SCREENSHOTS") != "1" {
		t.Skip("set SHOAL_CAPTURE_SCREENSHOTS=1 to capture PNG verification screenshots")
	}
	outDir := strings.TrimSpace(os.Getenv("SHOAL_SCREENSHOT_DIR"))
	if outDir == "" {
		outDir = t.TempDir()
	}

	for _, tc := range []struct {
		name string
		dark bool
	}{
		{"light", false},
		{"dark", true},
	} {
		mc := client.NewMockClient(client.MockOptions{InstantStreaming: true, IncludeGitPRFixtures: true})
		stub := newStashAndDraftStub(mc)
		a, g := openChangesTabForTest(t, stub, LangZH)
		if tc.dark {
			a.themeMode.Set(ThemeDark)
		} else {
			a.themeMode.Set(ThemeLight)
		}
		g.commitMsg.Set("feat(git): add native stash actions and AI commit drafting")

		tt := newUITester(t, a.View, 1360, 860)
		settleFrames(tt)
		waitForUI(t, tt, 3*time.Second, "changes panel loaded", func() bool {
			_, hasStash := tt.AccessNamed("管理 Stash")
			return hasStash && tt.HasExactText("AI 生成")
		})
		settleFrames(tt)

		// Screenshot 1: Git panel with Stash popover open
		if err := tt.Click("管理 Stash"); err != nil {
			t.Fatalf("click 管理 Stash (%s): %v", tc.name, err)
		}
		waitForUI(t, tt, 3*time.Second, "stash popover visible", func() bool {
			return tt.HasText("wip: experiment with compact diff layout")
		})
		settleFrames(tt)
		f1, err := os.Create(filepath.Join(outDir, fmt.Sprintf("shoal-git-stash-%s.png", tc.name)))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f1, tt.Image()); err != nil {
			_ = f1.Close()
			t.Fatal(err)
		}
		_ = f1.Close()

		// Screenshot 2: Close Stash popover and open Create PR dialog via Commit options menu
		g.stashMenuOpen.Set(false)
		settleFrames(tt)
		if err := tt.Click("提交选项"); err != nil {
			t.Fatalf("click 提交选项 (%s): %v", tc.name, err)
		}
		waitForUI(t, tt, 2*time.Second, "commit options menu visible", func() bool {
			return tt.HasExactText("提交、推送并创建 PR")
		})
		if err := tt.Click("提交、推送并创建 PR"); err != nil {
			t.Fatalf("click 提交、推送并创建 PR (%s): %v", tc.name, err)
		}
		waitForUI(t, tt, 3*time.Second, "PR dialog visible", func() bool {
			return g.commitDialogOpen.Peek() && tt.HasText("AI 起草 PR")
		})
		settleFrames(tt)
		f2, err := os.Create(filepath.Join(outDir, fmt.Sprintf("shoal-git-pr-%s.png", tc.name)))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f2, tt.Image()); err != nil {
			_ = f2.Close()
			t.Fatal(err)
		}
		_ = f2.Close()
		tt.Close()
	}
}
