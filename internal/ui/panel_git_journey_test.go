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
	myui "github.com/egoist/mygo/ui"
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
		wantStrip    bool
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
			wantStrip:    true,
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
			wantStrip:    true,
			wantSideKind: sideMarkNone,
			wantUseAgent: true,
		},
		{
			name: "uncommitted beats unpushed and behind without top strip",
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
			wantStrip:    false,
			wantSideKind: sideMarkNone,
		},
		{
			name: "behind upstream suggests pull",
			st: &protocol.RepositoryResult{
				Branch: "feat/a", Remote: "origin", Upstream: "origin/feat/a", Behind: 4,
			},
			wantState:    journeyToPull,
			wantAct:      journeyActPull,
			wantLabelZH:  "拉取",
			wantLabelEN:  "Pull",
			wantStrip:    true,
			wantSideKind: sideMarkNone,
		},
		{
			name: "ahead of upstream suggests push",
			st: &protocol.RepositoryResult{
				Branch: "feat/a", Remote: "origin", Upstream: "origin/feat/a", Ahead: 3,
			},
			wantState:    journeyUnpushed,
			wantAct:      journeyActPush,
			wantLabelZH:  "推送",
			wantLabelEN:  "Push",
			wantStrip:    true,
			wantSideKind: sideMarkNone,
		},
		{
			name: "unpublished branch suggests publish branch",
			st: &protocol.RepositoryResult{
				Branch: "feat/new", Remote: "origin", CanPublish: true,
			},
			wantState:    journeyUnpushed,
			wantAct:      journeyActPush,
			wantLabelZH:  "发布分支",
			wantLabelEN:  "Publish branch",
			wantStrip:    true,
			wantSideKind: sideMarkNone,
		},
		{
			name: "pushed feature branch without PR suggests create PR without top strip",
			st: &protocol.RepositoryResult{
				Branch: "feat/a", DefaultBranch: "main", Remote: "origin", Upstream: "origin/feat/a",
			},
			probe:        "none",
			wantState:    journeyPushed,
			wantAct:      journeyActCreatePR,
			wantLabelZH:  "创建 PR",
			wantLabelEN:  "Create PR",
			wantStrip:    false,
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
			wantLabelZH:  "让 Agent 修复",
			wantLabelEN:  "Ask Agent to fix",
			wantStrip:    true,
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
			wantLabelZH:  "在 GitHub 合并",
			wantLabelEN:  "Merge on GitHub",
			wantStrip:    true,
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
			wantStrip:    true,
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
			wantStrip:    true,
			wantSideKind: sideMarkNone,
		},
		{
			name: "local repo without remote degrades gracefully",
			st: &protocol.RepositoryResult{
				Branch: "feat/local", DefaultBranch: "main",
			},
			wantState:    journeyNoRemote,
			wantAct:      journeyActNone,
			wantStrip:    false,
			wantSideKind: sideMarkNone,
		},
		{
			name: "clean default branch synced with remote",
			st: &protocol.RepositoryResult{
				Branch: "main", DefaultBranch: "main", Remote: "origin", Upstream: "origin/main",
			},
			wantState:    journeySynced,
			wantAct:      journeyActNone,
			wantStrip:    false,
			wantSideKind: sideMarkNone,
		},
		{
			name: "main branch with unconfigured upstream never suggests Create PR",
			st: &protocol.RepositoryResult{
				Branch: "main", Remote: "origin", Upstream: "", CanPublish: false,
			},
			wantState:    journeySynced,
			wantAct:      journeyActNone,
			wantStrip:    false,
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
			if gotStrip := shouldShowContextStrip(zh); gotStrip != tc.wantStrip {
				t.Fatalf("shouldShowContextStrip = %v, want %v", gotStrip, tc.wantStrip)
			}
			if zh.SidebarKind != tc.wantSideKind {
				t.Fatalf("SidebarKind = %v, want %v", zh.SidebarKind, tc.wantSideKind)
			}
			if zh.NextAction.UsesAgent != tc.wantUseAgent {
				t.Fatalf("UsesAgent = %v, want %v", zh.NextAction.UsesAgent, tc.wantUseAgent)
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

	// State 1: Clean synced default branch -> NO title bar Git pill, NO commit form, NO Create PR, slim bottom sync bar.
	syncedKey := client.SessionKey{HostID: "local-mac", SessionID: "sess-git-synced"}
	selectSessionAndWait(t, tt, a, syncedKey, false)
	a.inspectorOpen.Set(true)
	a.panelSessionFor("sess|" + syncedKey.HostID + "|" + syncedKey.SessionID).openChangesTab(LangZH)
	settlePanelAnim(tt)
	waitForUI(t, tt, 3*time.Second, "clean synced empty state and bottom sync bar", func() bool {
		return tt.HasText("没有未提交的更改") && tt.HasText("与 origin/main 已同步")
	})
	if tt.HasExactText("已同步") || tt.HasExactText("待发布") || tt.HasExactText("创建 PR") || tt.HasExactText("推送并创建 PR") {
		t.Fatalf("unexpected title pill or Create PR on clean main branch, texts=%v", tt.Texts())
	}
	if _, hasCommitInput := tt.AccessNamed("提交信息"); hasCommitInput {
		t.Fatal("commit input should be collapsed on clean synced working tree")
	}

	// State 3: Ahead unpushed feature branch -> NO title bar pill, top strip Push + empty state Push & Create PR.
	unpushedKey := client.SessionKey{HostID: "local-mac", SessionID: "sess-git-journey-unpushed"}
	selectSessionAndWait(t, tt, a, unpushedKey, false)
	a.panelSessionFor("sess|" + unpushedKey.HostID + "|" + unpushedKey.SessionID).openChangesTab(LangZH)
	settlePanelAnim(tt)
	waitForUI(t, tt, 3*time.Second, "ahead strip and push button", func() bool {
		_, pushBtn := tt.AccessNamed("推送")
		_, prBtn := tt.AccessNamed("推送并创建 PR")
		return tt.HasText("3 个提交待推送") && pushBtn && prBtn
	})
	if tt.HasExactText("↑3 未推送") {
		t.Fatalf("title bar Git journey pill should be removed, texts=%v", tt.Texts())
	}
	if err := tt.Click("推送"); err != nil {
		t.Fatalf("click push CTA: %v", err)
	}
	waitForUI(t, tt, 3*time.Second, "push completes and transitions to create PR", func() bool {
		_, prBtn := tt.AccessNamed("创建 PR")
		return prBtn && !tt.HasText("3 个提交待推送")
	})

	// State 4: Dark theme narrow panel on PR-failed worktree -> danger alert strip + Ask Agent CTA.
	a.inspectorExpanded.Set(false)
	a.themeMode.Set(ThemeDark)
	settlePanelAnim(tt)
	prFailKey := client.SessionKey{HostID: "local-mac", SessionID: "sess-git-pr-failed"}
	selectSessionAndWait(t, tt, a, prFailKey, false)
	a.panelSessionFor("sess|" + prFailKey.HostID + "|" + prFailKey.SessionID).openChangesTab(LangZH)
	settleFrames(tt)
	waitForUI(t, tt, 3*time.Second, "narrow PR failed alert strip", func() bool {
		_, fixBtn := tt.AccessNamed("让 Agent 修复")
		return tt.HasText("PR #118 检查失败") && tt.HasText("ci/lint") && fixBtn
	})

	// Clicking "让 Agent 修复" dispatches a prompt with PreserveDraft=true.
	a.draft.Set("unsent note")
	if err := tt.Click("让 Agent 修复"); err != nil {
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

	// Merged PR worktree offers "切回 main" in context strip and executes switch action.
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

	// Mobile sheet viewport renders touch-friendly diverged strip and >=44 DIP rebase CTA.
	tt.Resize(390, 844)
	settleFrames(tt)
	divergedKey := client.SessionKey{HostID: "local-mac", SessionID: "sess-git-diverged"}
	selectSessionAndWait(t, tt, a, divergedKey, true)
	a.panelSessionFor("sess|" + divergedKey.HostID + "|" + divergedKey.SessionID).openChangesTab(LangZH)
	a.mobileInspector.Set(true)
	settlePanelAnim(tt)
	waitForUI(t, tt, 3*time.Second, "mobile diverged alert strip", func() bool {
		_, rebaseBtn := tt.AccessNamed("让 Agent 变基")
		return tt.HasText("分支已分叉（↑2 ↓3）") && rebaseBtn
	})
	rebaseRect, ok := tt.Find("让 Agent 变基")
	if !ok || rebaseRect.H < 44 {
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

	waitForUI(t, tt, 3*time.Second, "conflict alert strip CTA", func() bool {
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
	waitForUI(t, tt, 3*time.Second, "changes panel loaded without journey feature", func() bool {
		_, ok := tt.AccessNamed("提交信息")
		return ok && tt.HasText("更改 (1)")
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

func TestSidebarJourneyPreview(t *testing.T) {
	a := NewApp(client.NewMockGitPRClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1400, 860)
	defer tt.Close()
	const badge = "PR #118 · 1 项检查失败"
	waitForUI(t, tt, 3*time.Second, "PR mark", func() bool { return tt.HasText(badge) })
	hover := func(label string) {
		if err := tt.Hover(label); err != nil {
			t.Fatal(err)
		}
		tt.Advance(time.Second)
		settleFrames(tt)
		tt.Advance(300 * time.Millisecond)
		settleFrames(tt)
	}
	hover(badge)
	for _, label := range []string{"xgrin/shoal #118", "fix(git): retry failed PR checks from journey bar", "1 项检查失败 · 3/4 通过"} {
		if !tt.HasText(label) {
			t.Fatalf("missing %s", label)
		}
	}
	titleCount := countTextOccurrences(tt.Texts(), "fix/pr-check-retry")
	hover("fix/pr-check-retry")
	if countTextOccurrences(tt.Texts(), "fix/pr-check-retry") <= titleCount {
		t.Fatal("missing session card")
	}
	if tt.HasText("xgrin/shoal #118") {
		t.Fatal("PR card still open")
	}

	hover("PR #112 已合并")
	if !tt.HasText("xgrin/shoal #112") || !tt.HasText(githubState("MERGED", LangZH)) {
		t.Fatal("missing merged preview")
	}
	key := client.SessionKey{HostID: "local-mac", SessionID: "sess-git-pr-failed"}
	a.updateSessionJourneyBadge(key, &protocol.RepositoryResult{Branch: "fix/pr-check-retry", Remote: "origin", Upstream: "origin/fix/pr-check-retry", BranchPR: &protocol.BranchPRSummary{
		URL: "https://github.com/xgrin/shoal/pull/118", Number: 118, Title: "Draft checks", State: "OPEN", IsDraft: true, ChecksTotal: 6, ChecksPassed: 3, ChecksPending: 3,
	}}, nil, "found")
	meta := a.sidebarJourneySignal(key).Peek().preview
	if icon, _ := githubStatusStyle(meta.url, meta.state); icon != pullDraftIcon || meta.title != "Draft checks" {
		t.Fatalf("repository PR preview: %+v", meta)
	}
	settleFrames(tt)
	hover("PR #118 · 检查进行中 (3/6)")
	if !tt.HasText("检查运行中 · 3/6 通过") || !tt.HasText(githubState("DRAFT", LangZH)) {
		t.Fatal("missing draft checks")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestPreviewPrefersItemChecks(t *testing.T) {
	a := NewApp(client.NewMockGitPRClient(client.MockOptions{}), Options{Lang: LangZH})
	meta := githubPreviewMeta{hostID: "local-mac", url: "https://github.com/xgrin/shoal/pull/118", branchChecks: githubCheckCounts{total: 6, passed: 3, pending: 3}}
	a.storeGitHubPreviewItem(meta.hostID, meta.url, &protocol.GitHubItem{State: "OPEN", StatusCheckRollup: []protocol.GitHubCheck{{Conclusion: "SUCCESS", Status: "COMPLETED"}}})
	tt := newUITester(t, func() {
		a.ctx = myui.Current()
		a.renderGitHubPreviewCardBody(myui.Column(), meta, myui.SideRight, myui.NewSignal(true), nil)
	}, 800, 600)
	defer tt.Close()
	settleFrames(tt)
	if !tt.HasText("1 项检查通过") || tt.HasText("检查运行中 · 3/6 通过") {
		t.Fatalf("preview checks: %v", tt.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}
