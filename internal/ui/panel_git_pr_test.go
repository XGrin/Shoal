package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
)

func TestClassifyGitErrorAllSevenCategories(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		wantKind gitErrKind
		wantZH   string
		wantEN   string
	}{
		{
			name:     "rejected non-fast-forward",
			err:      errors.New("To https://github.com/org/repo.git\n ! [rejected] feat/a -> feat/a (non-fast-forward)\nerror: failed to push some refs"),
			wantKind: gitErrRejected,
			wantZH:   "推送被拒绝（远端有新提交）",
			wantEN:   "Push rejected (remote has new commits)",
		},
		{
			name:     "diverged branches",
			err:      errors.New("fatal: Not possible to fast-forward, aborting."),
			wantKind: gitErrDiverged,
			wantZH:   "已停止（分支已分叉）",
			wantEN:   "Stopped (branches diverged)",
		},
		{
			name:     "local changes overwritten",
			err:      errors.New("error: Your local changes to the following files would be overwritten by checkout:\n\tinternal/ui/panel_git.go"),
			wantKind: gitErrLocalOverwrite,
			wantZH:   "本地更改会被覆盖",
			wantEN:   "Local changes would be overwritten",
		},
		{
			name:     "auth failure",
			err:      errors.New("You are not logged into any GitHub hosts. To log in, run: gh auth login"),
			wantKind: gitErrAuth,
			wantZH:   "无法登录",
			wantEN:   "Authentication failed",
		},
		{
			name:     "remote not found",
			err:      errors.New("fatal: repository 'https://github.com/org/missing.git' not found"),
			wantKind: gitErrRemoteNotFound,
			wantZH:   "找不到远程",
			wantEN:   "Remote not found",
		},
		{
			name:     "timeout",
			err:      context.DeadlineExceeded,
			wantKind: gitErrTimeout,
			wantZH:   "耗时过长",
			wantEN:   "Operation timed out",
		},
		{
			name:     "busy session lock",
			err:      client.ErrSessionBusy,
			wantKind: gitErrBusy,
			wantZH:   "正在执行另一操作",
			wantEN:   "Another operation is running",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			zh := classifyGitError(tc.err, LangZH)
			en := classifyGitError(tc.err, LangEN)
			if zh.kind != tc.wantKind || zh.title != tc.wantZH {
				t.Fatalf("ZH classify = (%v, %q), want (%v, %q)", zh.kind, zh.title, tc.wantKind, tc.wantZH)
			}
			if en.kind != tc.wantKind || en.title != tc.wantEN {
				t.Fatalf("EN classify = (%v, %q), want (%v, %q)", en.kind, en.title, tc.wantKind, tc.wantEN)
			}
			if zh.raw == "" || en.raw == "" {
				t.Fatalf("expected raw diagnostic preserved, got zh=%q en=%q", zh.raw, en.raw)
			}
		})
	}
}

type prFlowStub struct {
	client.Client
	mu            sync.Mutex
	branch        string
	defaultBranch string
	remote        string
	changes       []protocol.Change
	branches      []string
	remoteBranch  []string
	ahead         int
	pushErr       error
	prErr         error
	draftTitle    string
	draftBody     string
	draftSource   string

	reqs        []protocol.RepositoryRequest
	commitCalls atomic.Int32
	pushCalls   atomic.Int32
	pullCalls   atomic.Int32
	prCalls     atomic.Int32
	draftCalls  atomic.Int32
	sentPrompts []string
}

func newPRFlowStub(mc *client.MockClient) *prFlowStub {
	return &prFlowStub{
		Client:        mc,
		branch:        "feat/git-pr-flow",
		defaultBranch: "main",
		remote:        "origin",
		branches:      []string{"feat/git-pr-flow", "main", "release/v1"},
		remoteBranch:  []string{"origin/main", "origin/feat/git-pr-flow"},
		ahead:         1,
		draftTitle:    "feat(git): commit, push and AI-drafted PR",
		draftBody:     "- Add commit dialog and PR drafting",
		draftSource:   "ai",
		changes: []protocol.Change{
			{Path: "internal/ui/panel_git.go", Status: "M", Staged: true, Added: 40, Deleted: 5},
			{Path: "internal/engine/repository.go", Status: "M", Staged: true, Added: 22, Deleted: 3},
			{Path: "internal/protocol/panel.go", Status: "M", Staged: true, Added: 10},
			{Path: "internal/ui/panel_git_dialog.go", Status: "A", Added: 80},
			{Path: "internal/ui/panel_git_errors.go", Status: "A", Added: 60},
			{Path: "internal/ui/turn_activity.go", Status: "M", Added: 15, Deleted: 2},
			{Path: "internal/engine/pr.go", Status: "A", Added: 70},
		},
	}
}

func (s *prFlowStub) SendMessage(ctx context.Context, key client.SessionKey, text string, opts client.SendOptions) error {
	s.mu.Lock()
	s.sentPrompts = append(s.sentPrompts, text)
	s.mu.Unlock()
	return s.Client.SendMessage(ctx, key, text, opts)
}

func (s *prFlowStub) Repository(_ context.Context, _ string, p protocol.RepositoryRequest) (protocol.RepositoryResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reqs = append(s.reqs, p)
	switch p.Action {
	case "probe":
		return protocol.RepositoryResult{GitState: protocol.GitReady}, nil
	case "status":
		conflicts := 0
		for _, c := range s.changes {
			if c.Status == "U" {
				conflicts++
			}
		}
		return protocol.RepositoryResult{
			GitState:      protocol.GitReady,
			Branch:        s.branch,
			DefaultBranch: s.defaultBranch,
			BaseBranch:    s.remote + "/" + s.defaultBranch,
			Remote:        s.remote,
			Upstream:      s.remote + "/" + s.branch,
			Ahead:         s.ahead,
			Conflicts:     conflicts,
			Author:        "Tester",
			Changes:       slices.Clone(s.changes),
		}, nil
	case "branches":
		return protocol.RepositoryResult{
			Branch:         s.branch,
			Branches:       slices.Clone(s.branches),
			RemoteBranches: slices.Clone(s.remoteBranch),
		}, nil
	case "stage":
		for i := range s.changes {
			if p.All || s.changes[i].Path == p.Path || slices.Contains(p.Paths, s.changes[i].Path) {
				s.changes[i].Staged = true
				s.changes[i].Partial = false
			}
		}
		return protocol.RepositoryResult{}, nil
	case "unstage":
		for i := range s.changes {
			if p.All || s.changes[i].Path == p.Path || slices.Contains(p.Paths, s.changes[i].Path) {
				s.changes[i].Staged = false
				s.changes[i].Partial = false
			}
		}
		return protocol.RepositoryResult{}, nil
	case "commit":
		s.commitCalls.Add(1)
		rem := s.changes[:0]
		for _, c := range s.changes {
			if !c.Staged {
				rem = append(rem, c)
			}
		}
		s.changes = rem
		s.ahead++
		return protocol.RepositoryResult{}, nil
	case "pull":
		s.pullCalls.Add(1)
		s.pushErr = nil
		return protocol.RepositoryResult{}, nil
	case "push":
		s.pushCalls.Add(1)
		if s.pushErr != nil {
			return protocol.RepositoryResult{}, s.pushErr
		}
		s.ahead = 0
		return protocol.RepositoryResult{}, nil
	case "switch":
		s.branch = p.Branch
		if !slices.Contains(s.branches, p.Branch) {
			s.branches = append([]string{p.Branch}, s.branches...)
		}
		return protocol.RepositoryResult{Branch: s.branch}, nil
	case "pr.draft":
		s.draftCalls.Add(1)
		return protocol.RepositoryResult{
			Branch:      s.branch,
			BaseBranch:  s.defaultBranch,
			Remote:      s.remote,
			PRTitle:     s.draftTitle,
			PRBody:      s.draftBody,
			DraftSource: s.draftSource,
		}, nil
	case "pr.create":
		s.prCalls.Add(1)
		if s.prErr != nil {
			return protocol.RepositoryResult{}, s.prErr
		}
		return protocol.RepositoryResult{
			Branch:     s.branch,
			BaseBranch: p.Base,
			Remote:     s.remote,
			PullNumber: 114,
			PullURL:    "https://github.com/xgrin/shoal/pull/114",
		}, nil
	case "github.view":
		return protocol.RepositoryResult{
			GitHub: &protocol.GitHubItem{Title: "feat(git): commit, push and AI-drafted PR", State: "OPEN"},
		}, nil
	default:
		return protocol.RepositoryResult{}, nil
	}
}

func TestTurnEditsCardCommitPREntryOpensDialogAndAIDrafts(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true, IncludeGitPRFixtures: true})
	stub := newPRFlowStub(mc)
	longPath := "internal/" + strings.Repeat("workspace/dialog/", 5) + "panel_git_dialog.go"
	stub.changes[3].Path = longPath
	a := NewApp(stub, Options{Lang: LangZH})
	key := client.SessionKey{HostID: "local-mac", SessionID: "sess-git-pr-flow"}
	a.selectSession(key, false)

	tt := newUITester(t, a.View, 1360, 860)
	defer tt.Close()
	settleFrames(tt)

	// Turn edits card shows both the fold title and the sibling "提交并创建 PR" button.
	waitForUI(t, tt, 2*time.Second, "turn edits card with Commit & PR button", func() bool {
		return tt.HasExactText("3 个文件有改动") && tt.HasExactText("提交并创建 PR")
	})
	settleFrames(tt)

	// Clicking the sibling button opens Changes + Commit/PR dialog in PR mode with blank PR fields.
	if err := tt.Click("提交并创建 PR"); err != nil {
		t.Fatalf("click 提交并创建 PR: %v", err)
	}
	waitForUI(t, tt, 3*time.Second, "manual PR draft action", func() bool { return tt.HasText("AI 起草 PR") && tt.HasText("已选 3/7 个文件") })
	tt.Advance(500 * time.Millisecond)
	settleFrames(tt)
	if stub.draftCalls.Load() != 0 {
		t.Fatal("unexpected automatic draft")
	}
	if err := tt.Click(longPath); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	if !tt.HasText("已选 3/7 个文件") {
		t.Fatal("path expansion changed selection")
	}
	for _, label := range []string{"提交", "选择 internal/ui/panel_git.go", "提交并推送", "创建 PR", "目标分支"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)
	}
	g := a.panelSessionFor("sess|" + key.HostID + "|" + key.SessionID).git
	if !tt.HasText("仓库默认分支") || !tt.HasText("其他分支") {
		t.Fatal("missing branch groups")
	}
	g.dialogBaseFilter.Set("RELEASE")
	settleFrames(tt)
	if tt.HasText("仓库默认分支") {
		t.Fatal("unmatched default still shown")
	}
	if err := tt.Click("release/v1"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	if stub.draftCalls.Load() != 0 || g.dialogDrafting.Peek() {
		t.Fatal("mode, files or branch triggered drafting")
	}
	if err := tt.Click("AI 起草 PR"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 3*time.Second, "commit dialog opened with selection count and AI draft", func() bool {
		return tt.HasText("已选 2/7 个文件") && tt.HasText("AI 已起草") && stub.draftCalls.Load() == 1
	})
	settleFrames(tt)

	if !tt.HasText("推送到 origin/feat/git-pr-flow") || !tt.HasText("请填写提交信息") {
		t.Fatal("missing destination or required message hint")
	}
	if err := tt.Click("创建草稿 PR"); err != nil {
		t.Fatalf("toggle draft PR: %v", err)
	}
	settleFrames(tt)
	if info, ok := tt.AccessNamed("确认创建草稿 PR"); !ok || !info.Disabled {
		t.Fatal("missing message must block draft PR")
	}
	g.commitMsg.Set("test: dialog")
	g.dialogPRTitle.Set("Edited title")
	settleFrames(tt)
	if err := tt.Click("确认创建草稿 PR"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 3*time.Second, "draft PR created", func() bool { return !g.commitDialogOpen.Peek() })
	stub.mu.Lock()
	defer stub.mu.Unlock()
	if len(stub.changes) != 5 || stub.changes[0].Path != "internal/ui/panel_git.go" {
		t.Fatal("wrong committed files")
	}
	if !slices.ContainsFunc(stub.reqs, func(req protocol.RepositoryRequest) bool {
		return req.Action == "pr.create" && req.Draft && req.Title == "Edited title" && req.Base == "release/v1" && req.Body == stub.draftBody
	}) {
		t.Fatal("wrong draft PR request")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", u)
	}
}

func TestCommitPRLocalAndPush(t *testing.T) {
	for _, tc := range []struct {
		label string
		push  int32
	}{{"提交", 0}, {"提交并推送", 1}} {
		t.Run(tc.label, func(t *testing.T) {
			stub := newPRFlowStub(client.NewMockClient(client.MockOptions{InstantStreaming: true, IncludeGitPRFixtures: true}))
			a := NewApp(stub, Options{Lang: LangZH})
			key := client.SessionKey{HostID: "local-mac", SessionID: "sess-git-pr-flow"}
			a.selectSession(key, false)
			tt := newUITester(t, a.View, 1360, 860)
			defer tt.Close()
			waitForUI(t, tt, 3*time.Second, "turn edits", func() bool { return tt.HasExactText("提交并创建 PR") })
			if err := tt.Click("提交并创建 PR"); err != nil {
				t.Fatal(err)
			}
			waitForUI(t, tt, 3*time.Second, "file selection", func() bool { return tt.HasText("已选 3/7 个文件") })
			tt.Advance(500 * time.Millisecond)
			settleFrames(tt)
			if err := tt.Click(tc.label); err != nil {
				t.Fatal(err)
			}
			g := a.panelSessionFor("sess|" + key.HostID + "|" + key.SessionID).git
			g.commitMsg.Set("test: partial commit")
			settleFrames(tt)
			if err := tt.Click("确认" + tc.label); err != nil {
				t.Fatal(err)
			}
			waitForUI(t, tt, 3*time.Second, "dialog closed", func() bool { return !g.commitDialogOpen.Peek() })
			stub.mu.Lock()
			defer stub.mu.Unlock()
			if len(stub.changes) != 4 || stub.commitCalls.Load() != 1 || stub.pushCalls.Load() != tc.push || stub.prCalls.Load() != 0 || stub.draftCalls.Load() != 0 {
				t.Fatal("unexpected commit scope or steps")
			}
		})
	}
}

func TestCommitPRFlowResumesFromFailedPushAndFailedPRWithoutDuplicateCommit(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true, IncludeGitPRFixtures: true})
	stub := newPRFlowStub(mc)
	stub.pushErr = errors.New("To https://github.com/XGrin/Shoal.git\n ! [rejected] feat/git-pr-flow -> feat/git-pr-flow (non-fast-forward)")
	stub.prErr = errors.New("You are not logged into any GitHub hosts. To log in, run: gh auth login")

	a := NewApp(stub, Options{Lang: LangZH})
	key := client.SessionKey{HostID: "local-mac", SessionID: "sess-git-pr-flow"}
	a.selectSession(key, false)

	tt := newUITester(t, a.View, 1360, 860)
	defer tt.Close()
	settleFrames(tt)

	waitForUI(t, tt, 2*time.Second, "Commit & PR button visible", func() bool {
		return tt.HasExactText("提交并创建 PR")
	})
	if err := tt.Click("提交并创建 PR"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 3*time.Second, "manual PR draft action", func() bool { return tt.HasText("AI 起草 PR") && tt.HasText("已选 3/7 个文件") })
	tt.Advance(500 * time.Millisecond)
	settleFrames(tt)
	if stub.draftCalls.Load() != 0 {
		t.Fatal("unexpected automatic draft")
	}
	if err := tt.Click("AI 起草 PR"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 3*time.Second, "AI draft populated", func() bool {
		return tt.HasText("已选 3/7 个文件") && tt.HasText("AI 已起草")
	})
	settleFrames(tt)

	// Enter commit message and run Commit -> Push -> PR.
	st := a.panelSessionFor("sess|" + key.HostID + "|" + key.SessionID)
	st.git.commitMsg.Set("feat(git): add commit and PR flow")
	settleFrames(tt)

	if err := tt.Click("确认创建 PR"); err != nil {
		t.Fatalf("click primary CTA: %v", err)
	}

	// Step 1 (commit) succeeds, Step 2 (push) fails -> friendly rejected card + resume banner shown.
	waitForUI(t, tt, 3*time.Second, "push rejected failure card inside dialog", func() bool {
		return tt.HasText("推送被拒绝（远端有新提交）") && tt.HasText("本地更改已提交，继续操作将跳过提交步骤。")
	})
	settleFrames(tt)
	if got := stub.commitCalls.Load(); got != 1 {
		t.Fatalf("commitCalls = %d, want 1", got)
	}

	// Expand raw stderr details and collapse again.
	if err := tt.Click("查看详情"); err != nil {
		t.Fatalf("click 查看详情: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText("non-fast-forward") {
		t.Fatalf("expected raw stderr after expanding details, texts=%v", tt.Texts())
	}

	// Click "先拉取，再推送": pulls, retries push (succeeds), attempts pr.create (fails with auth error).
	if err := tt.Click("先拉取，再推送"); err != nil {
		t.Fatalf("click 先拉取，再推送: %v", err)
	}
	waitForUI(t, tt, 3*time.Second, "PR auth failure card after push succeeded", func() bool {
		return tt.HasText("无法登录") && tt.HasText("提交与推送已完成，继续操作将仅创建 PR。")
	})
	settleFrames(tt)
	if stub.commitCalls.Load() != 1 || stub.pullCalls.Load() != 1 || stub.pushCalls.Load() != 2 || stub.prCalls.Load() != 1 {
		t.Fatalf("unexpected call counts after pull-then-push: commit=%d pull=%d push=%d pr=%d",
			stub.commitCalls.Load(), stub.pullCalls.Load(), stub.pushCalls.Load(), stub.prCalls.Load())
	}

	// Fix auth error and click Retry: only pr.create runs (no duplicate commit or push).
	stub.mu.Lock()
	stub.prErr = nil
	stub.mu.Unlock()
	if err := tt.Click("重试"); err != nil {
		t.Fatalf("click 重试: %v", err)
	}
	waitForUI(t, tt, 3*time.Second, "dialog closed after PR created", func() bool {
		return !st.git.commitDialogOpen.Peek() && stub.prCalls.Load() == 2
	})
	settleFrames(tt)
	if stub.commitCalls.Load() != 1 || stub.pushCalls.Load() != 2 || stub.prCalls.Load() != 2 {
		t.Fatalf("unexpected final counts: commit=%d push=%d pr=%d",
			stub.commitCalls.Load(), stub.pushCalls.Load(), stub.prCalls.Load())
	}
}

func TestCommitPRDialogSameBranchBlockAndNarrowLayout(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true, IncludeGitPRFixtures: true})
	stub := newPRFlowStub(mc)
	stub.branch = "main"
	stub.defaultBranch = "main"

	a := NewApp(stub, Options{Lang: LangZH})
	key := client.SessionKey{HostID: "local-mac", SessionID: "sess-git-same-branch"}
	a.selectSession(key, false)

	// Narrow mobile viewport exercises the fixed footer and same-branch guard.
	tt := newUITester(t, a.View, 390, 844)
	defer tt.Close()
	settleFrames(tt)

	a.router.Push(fmt.Sprintf("/session/%s/%s", key.HostID, key.SessionID))
	settleFrames(tt)

	waitForUI(t, tt, 2*time.Second, "mobile Commit & PR button", func() bool {
		return tt.HasExactText("提交并创建 PR")
	})
	if err := tt.Click("提交并创建 PR"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 3*time.Second, "same-branch warning in mobile sheet", func() bool {
		return tt.HasText("源分支与目标分支均为 main，无法直接创建 PR。") && tt.HasText("+ 新建分支并继续")
	})
	settleFrames(tt)

	// Primary button must be disabled while source == target.
	st := a.panelSessionFor("sess|" + key.HostID + "|" + key.SessionID)
	st.git.dialogPRTitle.Set("Mobile PR")
	st.git.commitMsg.Set("fix: mobile test")
	settleFrames(tt)
	if info, ok := tt.AccessNamed("确认创建 PR"); !ok || !info.Disabled {
		t.Fatalf("expected primary CTA disabled on same branch: ok=%v disabled=%v", ok, info.Disabled)
	}

	// Switching to a long feature branch lifts the block. In narrow viewports the
	// PR section sits below the commit message inside the dialog's ScrollView; on
	// Linux without CJK fonts, wider hexbox wrapping pushes the warning card's
	// buttons below the fold, so scroll them into view before clicking.
	scrollDialogClick := func(label string) {
		t.Helper()
		dlg, ok := tt.AccessNamed("提交更改")
		if !ok {
			t.Fatalf("commit dialog not found before clicking %q", label)
		}
		// Aim inside the dialog body's ScrollView padding so a nested TextArea
		// cannot intercept the wheel event.
		scrollPt := myui.Point{X: dlg.Bounds.X + 6, Y: dlg.Bounds.Y + dlg.Bounds.H/2}
		for range 12 {
			if err := tt.Click(label); err == nil {
				return
			}
			tt.Scroll(scrollPt, 0, 160)
			settleFrames(tt)
		}
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q in narrow dialog: %v", label, err)
		}
	}
	scrollDialogClick("+ 新建分支并继续")
	settleFrames(tt)
	longBranch := "worktree/" + strings.Repeat("commit-dialog-", 6) + "mobile-pr"
	st.git.dialogNewBranchInput.Set(longBranch)
	settleFrames(tt)
	scrollDialogClick("创建并切换")
	waitForUI(t, tt, 3*time.Second, "same-branch warning cleared after switch", func() bool {
		return !tt.HasText("源分支与目标分支均为 main，无法直接创建 PR。")
	})
	settleFrames(tt)
	if info, ok := tt.AccessNamed("确认创建 PR"); !ok || info.Disabled {
		t.Fatalf("expected primary CTA enabled after switching to feature branch: ok=%v disabled=%v", ok, info.Disabled)
	}
	if !tt.HasText("推送到 origin/" + longBranch) {
		t.Fatal("incomplete push destination")
	}
	if err := tt.Click("确认创建 PR"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 3*time.Second, "narrow PR submission", func() bool { return !st.git.commitDialogOpen.Peek() && stub.prCalls.Load() == 1 })
}

func TestGitConflictBannerAndAskAgentPreservesDraft(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true, IncludeGitPRFixtures: true})
	stub := newPRFlowStub(mc)
	stub.branch = "feat/conflict-demo"
	stub.changes = []protocol.Change{
		{Path: "internal/ui/panel_git.go", Status: "U"},
		{Path: "internal/engine/repository.go", Status: "U"},
		{Path: "internal/protocol/panel.go", Status: "M", Staged: true, Added: 18},
	}

	a := NewApp(stub, Options{Lang: LangZH, Theme: ThemeDark})
	key := client.SessionKey{HostID: "local-mac", SessionID: "sess-git-conflict"}
	a.selectSession(key, false)
	a.draft.Set("unsent user draft")

	tt := newUITester(t, a.View, 1360, 860)
	defer tt.Close()
	settleFrames(tt)

	a.inspectorOpen.Set(true)
	settlePanelAnim(tt)
	if err := tt.Click("更改"); err != nil {
		t.Fatalf("open Changes tab: %v", err)
	}
	waitForUI(t, tt, 3*time.Second, "conflict alert strip rendered", func() bool {
		return tt.HasText("2 个文件存在冲突") && tt.HasText("Shoal 不替你合并") && tt.HasText("让 Agent 解决冲突") && tt.HasText("冲突文件 (2)")
	})
	settleFrames(tt)
	// Conflicted files are grouped in the conflict list and must not duplicate as stageable rows below.
	if _, dup := tt.AccessNamed("暂存 internal/ui/panel_git.go"); dup {
		t.Fatalf("conflicted file should not appear as a stageable row below; texts=%v", tt.Texts())
	}
	if _, dup := tt.AccessNamed("暂存 internal/engine/repository.go"); dup {
		t.Fatalf("conflicted file should not appear as a stageable row below; texts=%v", tt.Texts())
	}

	if err := tt.Click("让 Agent 解决冲突"); err != nil {
		t.Fatalf("click 让 Agent 解决冲突: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "conflict resolution prompt dispatched", func() bool {
		stub.mu.Lock()
		defer stub.mu.Unlock()
		return len(stub.sentPrompts) == 1
	})
	settleFrames(tt)

	stub.mu.Lock()
	prompt := stub.sentPrompts[0]
	stub.mu.Unlock()
	if !strings.Contains(prompt, "internal/ui/panel_git.go") || !strings.Contains(prompt, "internal/engine/repository.go") {
		t.Fatalf("dispatched prompt missing conflict paths: %q", prompt)
	}
	if gotDraft := a.draft.Peek(); gotDraft != "unsent user draft" {
		t.Fatalf("draft should be preserved when asking Agent to resolve conflicts, got %q", gotDraft)
	}
}

func TestGitPRDialogAndConflictEnglishCopy(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true, IncludeGitPRFixtures: true})
	stub := newPRFlowStub(mc)
	stub.changes = []protocol.Change{
		{Path: "internal/ui/panel_git.go", Status: "U"},
		{Path: "internal/protocol/panel.go", Status: "M", Staged: true, Added: 10},
	}

	a := NewApp(stub, Options{Lang: LangEN, Theme: ThemeLight})
	key := client.SessionKey{HostID: "local-mac", SessionID: "sess-git-conflict"}
	a.selectSession(key, false)

	tt := newUITester(t, a.View, 1360, 860)
	defer tt.Close()
	settleFrames(tt)

	waitForUI(t, tt, 2*time.Second, "English turn edits Commit & PR button", func() bool {
		return tt.HasExactText("Commit & PR")
	})
	a.inspectorOpen.Set(true)
	settlePanelAnim(tt)
	if err := tt.Click("Changes"); err != nil {
		t.Fatalf("open Changes tab: %v", err)
	}
	waitForUI(t, tt, 3*time.Second, "English conflict alert strip", func() bool {
		return tt.HasText("1 merge conflict detected") && tt.HasText("Shoal does not merge for you") && tt.HasText("Ask Agent to resolve conflicts")
	})
	settleFrames(tt)

	// Switch to diverged push error in English and verify Ask Agent recovery pill appears.
	st := a.panelSessionFor("sess|" + key.HostID + "|" + key.SessionID)
	st.git.opFailure.Set(&gitOpFailure{
		action: "pull",
		err:    errors.New("fatal: Not possible to fast-forward, aborting."),
	})
	settleFrames(tt)
	if !tt.HasText("Stopped (branches diverged)") || !tt.HasText("Ask Agent to help") {
		t.Fatalf("expected English diverged error card, texts=%v", tt.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", u)
	}
}
