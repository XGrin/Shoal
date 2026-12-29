package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
)

func TestTurnPhaseCompactingAndWaitingModelPriority(t *testing.T) {
	sess := client.Session{
		ID:           "s1",
		HostID:       "local-mac",
		State:        client.SessionRunning,
		ActiveTurnID: "t1",
	}

	// Compaction running takes precedence over running tools and thinking.
	runCmd := newTranscriptRow(client.Item{
		ID: "tool-1", TurnID: "t1", Kind: client.ItemToolCall,
		Tool: &client.ToolCall{Name: "Bash", Category: "execute", Command: "go test ./...", Status: client.ToolRunning},
	})
	runComp := newTranscriptRow(client.Item{
		ID: "cmp-1", TurnID: "t1", Kind: client.ItemCompaction,
		Compaction: &protocol.CompactionPayload{CompactionID: "c1", Status: protocol.CompactionRunning},
	})
	st := turnPhaseWithSilence(sess, []*transcriptRow{runCmd, runComp}, nil, queueWait(0), false)
	if st.kind != phaseCompacting {
		t.Fatalf("expected phaseCompacting over running tool, got %v", st.kind)
	}
	if got := phaseText(phaseCompacting, 0, LangZH); got != "正在压缩上下文" {
		t.Fatalf("phaseCompacting ZH = %q", got)
	}
	if got := phaseText(phaseCompacting, 0, LangEN); got != "Compacting context" {
		t.Fatalf("phaseCompacting EN = %q", got)
	}

	// Model retry triggers phaseWaitingModel immediately without silence.
	sessRetry := sess
	sessRetry.ModelRetry = &protocol.ModelRetryStatus{
		SessionID:   "s1",
		TurnID:      "t1",
		Active:      true,
		Attempt:     2,
		MaxAttempts: 5,
		LastError:   "429 Too Many Requests",
	}
	st = turnPhaseWithSilence(sessRetry, nil, nil, queueWait(0), false)
	if st.kind != phaseWaitingModel || st.count != 2 {
		t.Fatalf("expected phaseWaitingModel(2) for active retry, got %+v", st)
	}

	// Silence triggers phaseWaitingModel only when no tools are running and no reply is streaming.
	st = turnPhaseWithSilence(sess, nil, nil, queueWait(0), true)
	if st.kind != phaseWaitingModel {
		t.Fatalf("expected phaseWaitingModel when silent with no active tool/reply, got %+v", st)
	}
	st = turnPhaseWithSilence(sess, []*transcriptRow{runCmd}, nil, queueWait(0), true)
	if st.kind != phaseRunningCommands {
		t.Fatalf("running tool must take precedence over silence, got %+v", st)
	}
	streamingReply := newTranscriptRow(client.Item{
		ID: "msg-1", TurnID: "t1", Kind: client.ItemAssistantMessage, Markdown: "hi", Streaming: true,
	})
	st = turnPhaseWithSilence(sess, []*transcriptRow{streamingReply}, nil, queueWait(0), true)
	if st.kind != phaseReplying {
		t.Fatalf("streaming reply must take precedence over silence, got %+v", st)
	}
}

func TestMilestoneFixturesRenderCompactionRetryAndGitEvents(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{
		InstantStreaming:         true,
		IncludeMilestoneFixtures: true,
	})
	repoClient := client.WithMockRepository(mc, false)
	a := NewApp(repoClient, Options{Theme: ThemeLight, Lang: LangZH})

	tt := newUITester(t, a.View, 1280, 840)
	defer tt.Close()
	settleFrames(tt)

	retryKey := client.SessionKey{HostID: "local-mac", SessionID: "sess-milestone-retry"}
	selectSessionAndWait(t, tt, a, retryKey, false)
	settleFrames(tt)

	// Verify durable Git events and compaction rows are visible even with AutoCollapseSteps enabled.
	for _, want := range []string{
		"已切换到",
		"feat/fix-login",
		"新建",
		"已提交",
		"abc1234",
		"修复登录鉴权竞态并补充单元测试",
		"已推送 2 个提交到",
		"origin/feat/fix-login",
		"已创建",
		"PR #182",
		"上下文已压缩",
		"118k → 24k tokens",
		"查看摘要",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing expected milestone text %q in rendered transcript; texts=%v", want, tt.Texts())
		}
	}

	// Expand the "进行中" shelf and verify sidebar stays clean without retry/compaction pills.
	if err := tt.Click("进行中"); err != nil {
		t.Fatalf("expand working shelf: %v", err)
	}
	settleFrames(tt)

	// Verify model retry working card in the transcript.
	for _, want := range []string{
		"等待模型响应",
		"第 2/5 次重试",
		"HTTP 429 Too Many Requests",
		"详情",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing expected retry text %q; texts=%v", want, tt.Texts())
		}
	}
	// Sidebar must not show inline retry pills or compacting labels for running sessions.
	for _, forbidden := range []string{
		"第 2 次重试",
		"正在压缩上下文",
	} {
		if tt.HasText(forbidden) {
			t.Fatalf("unexpected sidebar inline status %q; texts=%v", forbidden, tt.Texts())
		}
	}

	// Toggle compaction summary disclosure: summary header and body appear on click and hide on second click.
	if tt.HasText("sync.RWMutex") || tt.HasText("压缩摘要") {
		t.Fatalf("compaction summary should be collapsed by default")
	}
	if err := tt.Click("查看摘要"); err != nil {
		t.Fatalf("click compaction summary toggle: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText("压缩摘要") || !tt.HasText("sync.RWMutex") || !tt.HasText("收起摘要") {
		t.Fatalf("expected expanded compaction summary after clicking 查看摘要; texts=%v", tt.Texts())
	}
	if err := tt.Click("收起摘要"); err != nil {
		t.Fatalf("click collapse compaction summary: %v", err)
	}
	settleFrames(tt)
	if tt.HasText("sync.RWMutex") || tt.HasText("压缩摘要") {
		t.Fatalf("expected compaction summary to collapse again")
	}

	// Toggle retry error details disclosure.
	if err := tt.Click("详情"); err != nil {
		t.Fatalf("click retry details: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText("收起") {
		t.Fatalf("expected retry error details to expand")
	}
	if err := tt.Click("收起"); err != nil {
		t.Fatalf("click collapse retry details: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText("详情") {
		t.Fatalf("expected retry error details to collapse")
	}

	// Click commit message to open revision detail tab in workspace inspector.
	if err := tt.Click("查看提交详情 · 修复登录鉴权竞态并补充单元测试"); err != nil {
		t.Fatalf("click commit row: %v", err)
	}
	settleFrames(tt)
	if !a.inspectorOpen.Peek() {
		t.Fatalf("expected clicking commit milestone to open workspace inspector")
	}
	scope := myui.Untrack(a.conversationPanelTarget).scopeKey()
	st := a.panelSessionFor(scope)
	if got := st.activeTabID.Peek(); got != "revision:abc1234deadbeef0123456789abcdef012345678" {
		t.Fatalf("expected active revision tab for commit SHA, got %q", got)
	}

	// Click PR #182 to open GitHub PR tab in workspace inspector.
	if err := tt.Click("PR #182 fix(auth): resolve login race condition"); err != nil {
		t.Fatalf("click PR row: %v", err)
	}
	settleFrames(tt)
	if got := st.activeTabID.Peek(); !strings.Contains(got, "pull/182") {
		t.Fatalf("expected active GitHub PR tab, got %q", got)
	}

	// Non-active running sessions keep coarse sidebar tooltip status instead of leaking retry/compaction details.
	compactKey := client.SessionKey{HostID: "local-mac", SessionID: "sess-milestone-compacting"}
	if tip, st := a.sidebarRowTooltipStatus(compactKey, client.SessionRunning, stringsFor(LangZH), LangZH); tip != "运行中" || st != client.SessionRunning {
		t.Fatalf("non-active compacting sidebar tooltip = (%q, %s), want (运行中, running)", tip, st)
	}
	if tip, st := a.sidebarRowTooltipStatus(retryKey, client.SessionRunning, stringsFor(LangZH), LangZH); tip != "等待模型响应" || st != client.SessionRunning {
		t.Fatalf("active retrying sidebar tooltip = (%q, %s), want (等待模型响应, running)", tip, st)
	}

	// Switch to compacting session and verify running, failed, and no-count push states + phaseCompacting.
	selectSessionAndWait(t, tt, a, compactKey, false)
	settleFrames(tt)

	if p := a.activeTurnPhase(); p.kind != phaseCompacting {
		t.Fatalf("expected activeTurnPhase=phaseCompacting, got %+v", p)
	}
	for _, want := range []string{
		"正在压缩上下文…",
		"上下文压缩失败",
		"上游摘要请求超时，已保留原上下文",
		"已推送到",
		"origin/main",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing expected compacting/failure/push text %q; texts=%v", want, tt.Texts())
		}
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}

func TestMilestoneFixturesMobileTouchTargetsAndHomeStatus(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{
		InstantStreaming:         true,
		IncludeMilestoneFixtures: true,
	})
	a := NewApp(mc, Options{Theme: ThemeLight, Lang: LangZH})
	tt := newUITester(t, a.View, 390, 844)
	defer tt.Close()
	settleFrames(tt)

	// Mobile home places running sessions inside the "进行中" shelf; expand it and verify
	// trailing status uses the unified running indicator instead of retry/compaction pills.
	if err := tt.Click("进行中"); err != nil {
		t.Fatalf("expand mobile working shelf: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText("运行中") {
		t.Fatalf("expected unified mobile running status; texts=%v", tt.Texts())
	}
	for _, forbidden := range []string{"等待模型响应 · 第 2 次重试", "第 2 次重试", "正在压缩上下文"} {
		if tt.HasText(forbidden) {
			t.Fatalf("unexpected mobile home inline status %q; texts=%v", forbidden, tt.Texts())
		}
	}

	// Open session on mobile and verify touch-friendly controls and milestone visibility.
	retryKey := client.SessionKey{HostID: "local-mac", SessionID: "sess-milestone-retry"}
	selectSessionAndWait(t, tt, a, retryKey, true)
	settleFrames(tt)
	for _, want := range []string{"abc1234", "PR #182", "上下文已压缩", "118k → 24k", "查看摘要", "等待模型响应", "第 2/5 次重试", "详情"} {
		if !tt.HasText(want) {
			t.Fatalf("missing mobile transcript text %q; texts=%v", want, tt.Texts())
		}
	}
	for _, label := range []string{"详情", "查看摘要", "复制提交 ID abc1234"} {
		found := false
		for _, node := range tt.AccessAll() {
			if node.Role == myui.RoleButton && !node.Offscreen && node.Name == label {
				found = true
				if node.Bounds.H < mobileTouchTarget {
					t.Fatalf("mobile button %q height = %.1f, want >= %d", label, node.Bounds.H, mobileTouchTarget)
				}
				break
			}
		}
		if !found {
			t.Fatalf("missing mobile touch button %q", label)
		}
	}
	if err := tt.Click("详情"); err != nil {
		t.Fatalf("tap mobile retry details button: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText("收起") {
		t.Fatalf("expected mobile retry details to expand; texts=%v", tt.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads on mobile: %v", u)
	}
}

func TestModelSilenceThresholdAndActivityReset(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	a := NewApp(mc, Options{Theme: ThemeLight, Lang: LangZH})
	a.modelSilentThreshold = 300 * time.Millisecond

	tt := newUITester(t, a.View, 1120, 760)
	defer tt.Close()
	settleFrames(tt)

	// Select an idle session (the default first mock session has a pending approval).
	idleKey := client.SessionKey{HostID: "nas-linux", SessionID: "sess-remote-edge"}
	selectSessionAndWait(t, tt, a, idleKey, false)
	settleFrames(tt)

	key := a.activeKey.Peek()
	sess := a.activeSess.Peek()
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "t-silent"
	a.applyEvent(client.Event{Kind: client.EventSessionUpdated, HostID: key.HostID, SessionID: key.SessionID, Session: &sess})
	tt.Frame()

	if p := a.activeTurnPhase(); p.kind != phaseThinking {
		t.Fatalf("expected initial phaseThinking before silence threshold, got %+v", p)
	}

	waitForUI(t, tt, 2*time.Second, "waiting for model silence", func() bool {
		return a.activeTurnPhase().kind == phaseWaitingModel
	})
	if !tt.HasText("等待模型响应") {
		t.Fatalf("expected 等待模型响应 in progress bar after silence threshold; texts=%v", tt.Texts())
	}

	// Arriving assistant delta immediately exits silence wait without flicker.
	deltaItem := client.Item{
		ID:        "it-silent-reply",
		SessionID: key.SessionID,
		TurnID:    "t-silent",
		Kind:      client.ItemAssistantMessage,
		Markdown:  "收到响应",
		Streaming: true,
	}
	a.applyEvent(client.Event{Kind: client.EventItemAdded, HostID: key.HostID, SessionID: key.SessionID, ItemID: deltaItem.ID, Item: &deltaItem})
	settleFrames(tt)
	if p := a.activeTurnPhase(); p.kind != phaseReplying {
		t.Fatalf("expected immediate transition back to phaseReplying on output, got %+v", p)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}

func TestGitEventRefreshesPanelStateAndNeverFoldsIntoActivity(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	a := NewApp(mc, Options{Theme: ThemeLight, Lang: LangEN})

	tt := newUITester(t, a.View, 1120, 760)
	defer tt.Close()
	settleFrames(tt)

	key := a.activeKey.Peek()
	scope := (panelTarget{host: key.HostID, parent: key.SessionID}).scopeKey()
	st := a.panelSessionFor(scope)
	beforeTrigger := st.git.refreshTrigger.Peek()
	st.branchFetched = true

	gitItem := client.Item{
		ID:        "it-git-live",
		SessionID: key.SessionID,
		TurnID:    "t-finished",
		Kind:      client.ItemGitEvent,
		GitEvent: &protocol.GitEventPayload{
			Action:        protocol.GitEventSwitch,
			Branch:        "feat/live-sync",
			CreatedBranch: true,
		},
	}
	a.applyEvent(client.Event{Kind: client.EventItemAdded, HostID: key.HostID, SessionID: key.SessionID, ItemID: gitItem.ID, Item: &gitItem})
	settleFrames(tt)

	if st.git.refreshTrigger.Peek() <= beforeTrigger {
		t.Fatalf("expected Git event to bump panel git refreshTrigger")
	}
	if st.branchFetched {
		t.Fatalf("expected Git event to invalidate branchFetched")
	}
	r := a.rowByID[gitItem.ID]
	if r == nil || r.isActivity() || r.group != nil {
		t.Fatalf("Git event row must not be grouped into collapsible activity: %+v", r)
	}
	if !tt.HasText("Switched to") || !tt.HasText("feat/live-sync") {
		t.Fatalf("expected EN Git switch milestone text; texts=%v", tt.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}
