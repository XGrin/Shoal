package ui

import (
	"context"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
)

func TestComputeGitJourneyPrecedenceAndAllStates(t *testing.T) {
	cases := []struct {
		name         string
		st           *protocol.RepositoryResult
		pr           *protocol.BranchPRSummary
		probe        string
		wantState    gitJourneyState
		wantAct      gitJourneyActionKind
		wantLabelZH  string
		wantLabelEN  string
		wantTitleZH  string
		wantSideKind sidebarJourneyKind
		wantUseAgent bool
	}{
		{
			name: "conflict beats diverged and uncommitted",
			st: &protocol.RepositoryResult{
				Branch: "feat/x", Remote: "origin", Upstream: "origin/feat/x",
				Ahead: 2, Behind: 3, Conflicts: 1,
				Changes: []protocol.Change{{Path: "a.go", Status: "U"}, {Path: "b.go", Status: "M"}},
			},
			wantState:    journeyConflict,
			wantAct:      journeyActAskAgentConflict,
			wantLabelZH:  "让 Agent 解决冲突",
			wantLabelEN:  "Ask Agent to resolve conflicts",
			wantTitleZH:  "冲突 1",
			wantSideKind: sideMarkNone,
			wantUseAgent: true,
		},
		{
			name: "diverged beats uncommitted and unpushed",
			st: &protocol.RepositoryResult{
				Branch: "refactor/sync", Remote: "origin", Upstream: "origin/refactor/sync",
				Ahead: 2, Behind: 3,
				Changes: []protocol.Change{{Path: "a.go", Status: "M"}},
			},
			wantState:    journeyDiverged,
			wantAct:      journeyActAskAgentRebase,
			wantLabelZH:  "让 Agent 变基",
			wantLabelEN:  "Ask Agent to rebase",
			wantTitleZH:  "已分叉 ↑2 ↓3",
			wantSideKind: sideMarkNone,
			wantUseAgent: true,
		},
		{
			name: "uncommitted beats unpushed and behind",
			st: &protocol.RepositoryResult{
				Branch: "feat/a", Remote: "origin", Upstream: "origin/feat/a",
				Ahead: 1,
				Changes: []protocol.Change{
					{Path: "a.go", Status: "M"},
					{Path: "b.go", Status: "A"},
				},
			},
			wantState:    journeyUncommitted,
			wantAct:      journeyActCommit,
			wantLabelZH:  "提交 2 个更改",
			wantLabelEN:  "Commit 2 changes",
			wantTitleZH:  "未提交 2",
			wantSideKind: sideMarkNone,
		},
		{
			name: "behind upstream suggests pull",
			st: &protocol.RepositoryResult{
				Branch: "feat/a", Remote: "origin", Upstream: "origin/feat/a", Behind: 4,
			},
			wantState:    journeyToPull,
			wantAct:      journeyActPull,
			wantLabelZH:  "从 origin 拉取最新提交",
			wantLabelEN:  "Pull latest from origin",
			wantTitleZH:  "↓4 待拉取",
			wantSideKind: sideMarkNone,
		},
		{
			name: "ahead of upstream suggests push with count",
			st: &protocol.RepositoryResult{
				Branch: "feat/a", Remote: "origin", Upstream: "origin/feat/a", Ahead: 3,
			},
			wantState:    journeyUnpushed,
			wantAct:      journeyActPush,
			wantLabelZH:  "推送 3 个提交到 origin",
			wantLabelEN:  "Push 3 commits to origin",
			wantTitleZH:  "↑3 未推送",
			wantSideKind: sideMarkNone,
		},
		{
			name: "pushed feature branch without PR suggests create PR",
			st: &protocol.RepositoryResult{
				Branch: "feat/a", DefaultBranch: "main", Remote: "origin", Upstream: "origin/feat/a",
			},
			probe:        "none",
			wantState:    journeyPushed,
			wantAct:      journeyActCreatePR,
			wantLabelZH:  "创建 PR",
			wantLabelEN:  "Create PR",
			wantTitleZH:  "已推送",
			wantSideKind: sideMarkNone,
		},
		{
			name: "PR failing checks suggests ask Agent to fix",
			st: &protocol.RepositoryResult{
				Branch: "fix/ci", DefaultBranch: "main", Remote: "origin", Upstream: "origin/fix/ci",
			},
			pr: &protocol.BranchPRSummary{
				URL: "https://github.com/xgrin/shoal/pull/118", Number: 118, State: "OPEN",
				ChecksTotal: 4, ChecksPassed: 3, ChecksFailed: 1, FailedChecks: []string{"ci/lint"},
			},
			probe:        "found",
			wantState:    journeyPRChecksFailed,
			wantAct:      journeyActAskAgentFixChecks,
			wantLabelZH:  "让 Agent 修复失败的检查",
			wantLabelEN:  "Ask Agent to fix failed checks",
			wantTitleZH:  "PR 检查失败 1/4",
			wantSideKind: sideMarkPRFailed,
			wantUseAgent: true,
		},
		{
			name: "PR mergeable suggests merge on GitHub",
			st: &protocol.RepositoryResult{
				Branch: "feat/ready", DefaultBranch: "main", Remote: "origin", Upstream: "origin/feat/ready",
			},
			pr: &protocol.BranchPRSummary{
				URL: "https://github.com/xgrin/shoal/pull/119", Number: 119, State: "OPEN",
				Mergeable: "MERGEABLE", ChecksTotal: 4, ChecksPassed: 4,
			},
			probe:        "found",
			wantState:    journeyMergeable,
			wantAct:      journeyActMergeOnGitHub,
			wantLabelZH:  "在 GitHub 上合并",
			wantLabelEN:  "Merge on GitHub",
			wantTitleZH:  "可合并",
			wantSideKind: sideMarkPRMergeable,
		},
		{
			name: "merged PR on feature branch suggests switch back to main",
			st: &protocol.RepositoryResult{
				Branch: "chore/old", DefaultBranch: "main", Remote: "origin", Upstream: "origin/chore/old",
			},
			pr: &protocol.BranchPRSummary{
				URL: "https://github.com/xgrin/shoal/pull/112", Number: 112, State: "MERGED",
			},
			probe:        "found",
			wantState:    journeyMerged,
			wantAct:      journeyActSwitchDefault,
			wantLabelZH:  "切回 main",
			wantLabelEN:  "Switch to main",
			wantTitleZH:  "已合并",
			wantSideKind: sideMarkPRMerged,
		},
		{
			name: "detached HEAD suggests creating a branch",
			st: &protocol.RepositoryResult{
				Detached: true, Branch: "abc1234",
			},
			wantState:    journeyDetached,
			wantAct:      journeyActNewBranch,
			wantLabelZH:  "新建分支",
			wantLabelEN:  "New branch",
			wantTitleZH:  "分离头指针",
			wantSideKind: sideMarkNone,
		},
		{
			name: "local repo without remote degrades gracefully",
			st: &protocol.RepositoryResult{
				Branch: "feat/local", DefaultBranch: "main",
			},
			wantState:    journeyNoRemote,
			wantAct:      journeyActNone,
			wantTitleZH:  "仅本地",
			wantSideKind: sideMarkNone,
		},
		{
			name: "clean default branch synced with remote",
			st: &protocol.RepositoryResult{
				Branch: "main", DefaultBranch: "main", Remote: "origin", Upstream: "origin/main",
			},
			wantState:    journeySynced,
			wantAct:      journeyActNone,
			wantTitleZH:  "已同步",
			wantSideKind: sideMarkNone,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			zh := computeGitJourney(tc.st, tc.pr, tc.probe, LangZH)
			en := computeGitJourney(tc.st, tc.pr, tc.probe, LangEN)
			if zh.State != tc.wantState || en.State != tc.wantState {
				t.Fatalf("State = (%v, %v), want %v", zh.State, en.State, tc.wantState)
			}
			if zh.NextAction.Kind != tc.wantAct || en.NextAction.Kind != tc.wantAct {
				t.Fatalf("NextAction.Kind = (%v, %v), want %v", zh.NextAction.Kind, en.NextAction.Kind, tc.wantAct)
			}
			if zh.NextAction.Label != tc.wantLabelZH {
				t.Fatalf("ZH NextAction.Label = %q, want %q", zh.NextAction.Label, tc.wantLabelZH)
			}
			if en.NextAction.Label != tc.wantLabelEN {
				t.Fatalf("EN NextAction.Label = %q, want %q", en.NextAction.Label, tc.wantLabelEN)
			}
			if zh.TitleBadge != tc.wantTitleZH {
				t.Fatalf("ZH TitleBadge = %q, want %q", zh.TitleBadge, tc.wantTitleZH)
			}
			if zh.SidebarKind != tc.wantSideKind {
				t.Fatalf("SidebarKind = %v, want %v", zh.SidebarKind, tc.wantSideKind)
			}
			if zh.NextAction.UsesAgent != tc.wantUseAgent {
				t.Fatalf("UsesAgent = %v, want %v", zh.NextAction.UsesAgent, tc.wantUseAgent)
			}
			if len(zh.Steps) != 8 {
				t.Fatalf("expected 8 journey stages, got %d", len(zh.Steps))
			}
		})
	}
}

type recordingJourneyClient struct {
	*client.MockGitPRClient
	mu                    sync.Mutex
	sentPrompts           []string
	sentDrafts            []bool
	repoActions           []string
	fetchCalls            atomic.Int32
	overrideLastFetchedAt int64
}

func (c *recordingJourneyClient) SendMessage(ctx context.Context, key client.SessionKey, text string, opts client.SendOptions) error {
	c.mu.Lock()
	c.sentPrompts = append(c.sentPrompts, text)
	c.sentDrafts = append(c.sentDrafts, opts.PreserveDraft)
	c.mu.Unlock()
	return c.MockGitPRClient.SendMessage(ctx, key, text, opts)
}

func (c *recordingJourneyClient) Repository(ctx context.Context, host string, p protocol.RepositoryRequest) (protocol.RepositoryResult, error) {
	c.mu.Lock()
	c.repoActions = append(c.repoActions, p.Action+":"+p.Branch)
	c.mu.Unlock()
	if p.Action == "fetch" {
		c.fetchCalls.Add(1)
	}
	res, err := c.MockGitPRClient.Repository(ctx, host, p)
	if err == nil && p.Action == "status" && c.overrideLastFetchedAt > 0 {
		res.LastFetchedAt = c.overrideLastFetchedAt
	}
	return res, err
}

func TestGitJourneyWideNarrowMobileAndActions(t *testing.T) {
	rc := &recordingJourneyClient{
		MockGitPRClient: client.NewMockGitPRClient(client.MockOptions{InstantStreaming: true}),
	}
	a := NewApp(rc, Options{Lang: LangZH, Theme: ThemeLight})
	tt := newUITester(t, a.View, 1400, 860)
	defer tt.Close()
	settleFrames(tt)

	// Sidebar probes distinct worktree sessions on startup and shows only restrained PR icons.
	waitForUI(t, tt, 3*time.Second, "sidebar PR journey indicators", func() bool {
		return tt.HasText("PR #118 · 1 项检查失败") &&
			tt.HasText("PR #119 可合并") &&
			tt.HasText("PR #112 已合并")
	})
	if tt.HasText("↑3") || tt.HasText("↑2↓3") {
		t.Fatalf("expected non-PR sync arrows omitted from sidebar, texts=%v", tt.Texts())
	}

	// Select unpushed worktree -> title bar chip appears -> click chip opens Changes panel.
	unpushedKey := client.SessionKey{HostID: "local-mac", SessionID: "sess-git-journey-unpushed"}
	selectSessionAndWait(t, tt, a, unpushedKey, false)
	waitForUI(t, tt, 3*time.Second, "title bar unpushed chip", func() bool {
		return tt.HasText("↑3 未推送")
	})
	if err := tt.Click("↑3 未推送"); err != nil {
		t.Fatalf("click title bar journey chip: %v", err)
	}
	settlePanelAnim(tt)

	// Expand panel to wide mode -> full 8-stage horizontal chain + Push CTA.
	a.inspectorExpanded.Set(true)
	settlePanelAnim(tt)
	waitForUI(t, tt, 3*time.Second, "wide journey chain and push button", func() bool {
		_, pushBtn := tt.AccessNamed("推送 3 个提交到 origin")
		return tt.HasText("未推送 3") && pushBtn
	})
	if err := tt.Click("推送 3 个提交到 origin"); err != nil {
		t.Fatalf("click push CTA: %v", err)
	}
	waitForUI(t, tt, 3*time.Second, "push completes and transitions to create PR", func() bool {
		return tt.HasText("创建 PR")
	})

	// Switch to narrow panel (380 DIP) + Dark theme on PR-failed worktree.
	a.inspectorExpanded.Set(false)
	a.themeMode.Set(ThemeDark)
	settlePanelAnim(tt)
	prFailKey := client.SessionKey{HostID: "local-mac", SessionID: "sess-git-pr-failed"}
	selectSessionAndWait(t, tt, a, prFailKey, false)
	a.panelSessionFor("sess|" + prFailKey.HostID + "|" + prFailKey.SessionID).openChangesTab(LangZH)
	settleFrames(tt)
	waitForUI(t, tt, 3*time.Second, "narrow PR failed card", func() bool {
		_, fixBtn := tt.AccessNamed("让 Agent 修复失败的检查")
		return tt.HasText("PR #118 · 1 项失败") && tt.HasText("ci/lint 失败") && fixBtn
	})

	// Narrow full-chain popover trigger opens all 8 stages.
	if err := tt.Click("查看完整 Git 旅程"); err != nil {
		t.Fatalf("open narrow journey popover: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "narrow popover full chain", func() bool {
		return tt.HasText("从更改到合并") && tt.HasText("可合并") && tt.HasText("已合并")
	})
	if err := tt.Click("查看完整 Git 旅程"); err != nil {
		t.Fatalf("close narrow journey popover: %v", err)
	}
	settleFrames(tt)

	// Clicking "让 Agent 修复失败的检查" dispatches a prompt with PreserveDraft=true.
	a.draft.Set("unsent note")
	if err := tt.Click("让 Agent 修复失败的检查"); err != nil {
		t.Fatalf("click ask Agent fix checks: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "fix checks prompt sent", func() bool {
		rc.mu.Lock()
		defer rc.mu.Unlock()
		return len(rc.sentPrompts) > 0 && strings.Contains(rc.sentPrompts[len(rc.sentPrompts)-1], "ci/lint")
	})
	rc.mu.Lock()
	if !rc.sentDrafts[len(rc.sentDrafts)-1] {
		rc.mu.Unlock()
		t.Fatal("expected PreserveDraft=true when asking Agent to fix checks")
	}
	rc.mu.Unlock()
	if gotDraft := a.draft.Peek(); gotDraft != "unsent note" {
		t.Fatalf("expected user draft preserved, got %q", gotDraft)
	}

	// Merged PR worktree offers "切回 main" and executes switch action.
	mergedKey := client.SessionKey{HostID: "local-mac", SessionID: "sess-git-merged"}
	selectSessionAndWait(t, tt, a, mergedKey, false)
	a.panelSessionFor("sess|" + mergedKey.HostID + "|" + mergedKey.SessionID).openChangesTab(LangZH)
	settleFrames(tt)
	waitForUI(t, tt, 3*time.Second, "merged PR switch CTA", func() bool {
		_, switchBtn := tt.AccessNamed("切回 main")
		return tt.HasText("PR #112 已合并") && switchBtn
	})
	if err := tt.Click("切回 main"); err != nil {
		t.Fatalf("click switch back to main: %v", err)
	}
	waitForUI(t, tt, 3*time.Second, "switch to main recorded", func() bool {
		rc.mu.Lock()
		defer rc.mu.Unlock()
		return slices.Contains(rc.repoActions, "switch:main")
	})

	// Mobile sheet viewport renders touch-friendly diverged card and 44 DIP rebase CTA.
	tt.Resize(390, 844)
	settleFrames(tt)
	divergedKey := client.SessionKey{HostID: "local-mac", SessionID: "sess-git-diverged"}
	selectSessionAndWait(t, tt, a, divergedKey, true)
	a.panelSessionFor("sess|" + divergedKey.HostID + "|" + divergedKey.SessionID).openChangesTab(LangZH)
	a.mobileInspector.Set(true)
	settlePanelAnim(tt)
	waitForUI(t, tt, 3*time.Second, "mobile diverged journey card", func() bool {
		_, rebaseBtn := tt.AccessNamed("让 Agent 变基")
		return tt.HasText("已分叉：2 待推 · 3 待拉") && rebaseBtn
	})
	rebaseRect, ok := tt.Find("让 Agent 变基")
	if !ok || rebaseRect.H < 40 {
		t.Fatalf("expected touch-sized >=44 DIP rebase CTA on mobile, got rect=%+v ok=%v", rebaseRect, ok)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestGitJourneyAutoFetchAndAgentRunningDisabled(t *testing.T) {
	rc := &recordingJourneyClient{
		MockGitPRClient:       client.NewMockGitPRClient(client.MockOptions{InstantStreaming: true}),
		overrideLastFetchedAt: time.Now().Add(-10 * time.Minute).Unix(),
	}
	a := NewApp(rc, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	conflictKey := client.SessionKey{HostID: "local-mac", SessionID: "sess-git-conflict"}
	selectSessionAndWait(t, tt, a, conflictKey, false)
	a.inspectorOpen.Set(true)
	a.panelSessionFor("sess|" + conflictKey.HostID + "|" + conflictKey.SessionID).openChangesTab(LangZH)
	settlePanelAnim(tt)

	waitForUI(t, tt, 3*time.Second, "conflict journey CTA", func() bool {
		_, ok := tt.AccessNamed("让 Agent 解决冲突")
		return ok
	})

	// Mark session running -> Agent CTA must disable.
	running := a.activeSess.Peek()
	running.State = client.SessionRunning
	a.activeSess.Set(running)
	settleFrames(tt)
	info, ok := tt.AccessNamed("让 Agent 解决冲突")
	if !ok || !info.Disabled {
		t.Fatalf("expected Agent CTA disabled while session running, ok=%v info=%+v", ok, info)
	}

	// Restore idle -> advancing 5 minutes triggers read-only auto-fetch.
	running.State = client.SessionIdle
	a.activeSess.Set(running)
	beforeFetch := rc.fetchCalls.Load()
	tt.Advance(gitAutoFetchInterval)
	waitForUI(t, tt, 3*time.Second, "background 5m auto-fetch", func() bool {
		return rc.fetchCalls.Load() > beforeFetch
	})

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestGitJourneyDegradesCleanlyWithoutFeature(t *testing.T) {
	pt := newPanelTester(client.NewMockClient(client.MockOptions{}))
	a := NewApp(pt, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	a.inspectorOpen.Set(true)
	settlePanelAnim(tt)
	if err := tt.Click("更改"); err != nil {
		t.Fatalf("open Changes tab: %v", err)
	}
	waitForUI(t, tt, 3*time.Second, "local journey bar without feature", func() bool {
		return tt.HasText("提交 1 个更改") || tt.HasText("未提交 1")
	})
	pt.mu.Lock()
	for _, req := range pt.repoReqs {
		if req.Action == "pr.status" {
			pt.mu.Unlock()
			t.Fatalf("host without FeatureRepositoryJourney must not issue pr.status, got %+v", req)
		}
	}
	pt.mu.Unlock()

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}
