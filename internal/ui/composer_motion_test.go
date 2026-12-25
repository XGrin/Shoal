package ui

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

func TestPlanTrayAndPillTransitions(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	app := NewApp(mc, Options{Lang: LangEN})
	key := app.activeKey.Peek()
	sess := app.activeSess.Peek()
	sess.State = client.SessionIdle
	sess.Plan = nil
	app.setActiveSession(sess)

	tt := newUITester(t, func() {
		app.ctx = myui.Current()
		app.composerView(layoutDesktop, false, nil)
	}, 900, 500)
	defer tt.Close()
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected idle composer before plan appears")
	}

	// Plan appears -> collapsed pill animates in.
	sess.Plan = &protocol.Plan{
		Steps: []protocol.PlanStep{
			{Step: "Audit overlays", Status: protocol.PlanStepCompleted},
			{Step: "Add dock transitions", Status: protocol.PlanStepInProgress},
		},
	}
	app.setActiveSession(sess)
	tt.Frame()
	if !tt.HasText("Tasks") {
		t.Fatalf("expected plan collapsed pill visible; texts=%v", tt.Texts())
	}
	if !tt.Animating() {
		t.Fatal("expected plan collapsed pill to animate on enter")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected plan pill enter animation to settle")
	}

	// Expand plan panel -> animates in.
	if err := tt.Click("Tasks 1/2"); err != nil {
		t.Fatalf("click plan pill: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Add dock transitions") {
		t.Fatalf("expected expanded plan checklist visible; texts=%v", tt.Texts())
	}
	if !tt.Animating() {
		t.Fatal("expected planExpandedPanel to animate on expand")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected planExpandedPanel expand animation to settle")
	}

	// Collapse plan panel -> animates exit cleanly.
	if err := tt.Click("Tasks 1/2 stopped"); err != nil {
		t.Fatalf("collapse plan panel: %v", err)
	}
	tt.Frame()
	if tt.HasText("Add dock transitions") {
		t.Fatal("expected exiting planExpandedPanel hidden from active tree")
	}
	if !tt.Animating() {
		t.Fatal("expected planExpandedPanel to animate on collapse")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected planExpandedPanel collapse animation to settle")
	}
	if key.SessionID == "" {
		t.Fatal("expected active session key")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}

func TestComposerStatusDocksEnterAndExitTransitions(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	app := NewApp(mc, Options{Lang: LangEN})
	sess := app.activeSess.Peek()
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "turn-1"
	app.setActiveSession(sess)

	tt := newUITester(t, func() {
		app.ctx = myui.Current()
		app.composerView(layoutDesktop, false, nil)
	}, 900, 500)
	defer tt.Close()
	settleFrames(tt)

	// 1. Pending permission dock enter & exit
	key := app.activeKey.Peek()
	app.compose.setPendingPermission(key, client.PermAuto)
	tt.Frame()
	if !tt.HasText("Switching to Auto after this turn") {
		t.Fatalf("expected permissionPendingDock visible; texts=%v", tt.Texts())
	}
	if !tt.Animating() {
		t.Fatal("expected permissionPendingDock to animate on enter")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected permissionPendingDock enter to settle")
	}

	app.compose.setPendingPermission(key, "")
	tt.Frame()
	if !tt.Animating() {
		t.Fatal("expected permissionPendingDock to animate on exit")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected permissionPendingDock exit to settle")
	}

	// 2. Project trust dock enter & exit
	app.projectTrustAsk.Set(projectTrustAsk{
		HostID:      key.HostID,
		HostName:    "Local",
		WorkspaceID: "ws-1",
		Name:        "Shoal",
		Path:        "/tmp/shoal",
		Found:       "Found 1 Pi project items: .pi/mcp.json",
	})
	tt.Frame()
	if !tt.HasText("Trust this project?") {
		t.Fatalf("expected projectTrustDock visible; texts=%v", tt.Texts())
	}
	if !tt.Animating() {
		t.Fatal("expected projectTrustDock to animate on enter")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected projectTrustDock enter to settle")
	}

	app.projectTrustAsk.Set(projectTrustAsk{})
	tt.Frame()
	if !tt.Animating() {
		t.Fatal("expected projectTrustDock to animate on exit")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected projectTrustDock exit to settle")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}

func TestWorktreeSetupDockAndStepsToggleTransitions(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	app := NewApp(mc, Options{Lang: LangEN})
	sess := app.activeSess.Peek()
	sess.State = client.SessionIdle
	sess.WorktreeSetup = nil
	app.setActiveSession(sess)

	tt := newUITester(t, func() {
		app.ctx = myui.Current()
		app.composerView(layoutDesktop, false, nil)
	}, 900, 600)
	defer tt.Close()
	settleFrames(tt)

	// Worktree setup dock appears (failed state starts expanded) -> animates enter.
	sess.WorktreeSetup = &protocol.WorktreeSetup{
		Status: protocol.WorktreeSetupFailed,
		Branch: "feat/motion",
		Error:  "npm install failed",
		Steps: []protocol.WorktreeSetupStep{
			{Kind: protocol.WorktreeStepCopy, Status: protocol.WorktreeStepDone},
			{Kind: protocol.WorktreeStepCommand, Command: "npm ci", Status: protocol.WorktreeStepFailed},
		},
	}
	app.setActiveSession(sess)
	tt.Frame()
	if !tt.HasText("npm ci") {
		t.Fatalf("expected worktreeSetupDock expanded steps visible; texts=%v", tt.Texts())
	}
	if !tt.Animating() {
		t.Fatal("expected worktreeSetupDock to animate on enter")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected worktreeSetupDock enter to settle")
	}

	// Toggle collapse of steps section -> animates smoothly.
	if err := tt.Click(wtSetupToggleDetailHint[LangEN]); err != nil {
		t.Fatalf("collapse worktree setup details: %v", err)
	}
	tt.Frame()
	if tt.HasText("npm ci") {
		t.Fatal("expected collapsed worktree setup steps hidden")
	}
	if !tt.Animating() {
		t.Fatal("expected worktreeSetupDock collapse to animate")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected worktreeSetupDock collapse to settle")
	}

	// Toggle expand back -> animates smoothly (height grows from collapsed to settled).
	if err := tt.Click(wtSetupToggleDetailHint[LangEN]); err != nil {
		t.Fatalf("expand worktree setup details: %v", err)
	}
	tt.Frame()
	if !tt.HasText("npm ci") {
		t.Fatal("expected worktree setup steps visible after re-expand")
	}
	if !tt.Animating() {
		t.Fatal("expected worktreeSetupDock re-expand to animate")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected worktreeSetupDock re-expand to settle")
	}

	// Regression: streaming setup output or unrelated session summary updates while expanded
	// must NOT replay dockRevealMotion Enter/Exit on the expanded steps container.
	sess.Title = "Updated session title"
	sess.WorktreeSetup = &protocol.WorktreeSetup{
		Status: protocol.WorktreeSetupFailed,
		Branch: "feat/motion",
		Error:  "npm install failed",
		Output: "added 12 packages\nERR! code E404\n",
		Steps: []protocol.WorktreeSetupStep{
			{Kind: protocol.WorktreeStepCopy, Status: protocol.WorktreeStepDone},
			{Kind: protocol.WorktreeStepCommand, Command: "npm ci", Status: protocol.WorktreeStepFailed},
		},
	}
	app.setActiveSession(sess)
	tt.Frame()
	if !tt.HasText("npm ci") {
		t.Fatal("expected worktree setup steps to remain expanded after session update")
	}
	if tt.Animating() {
		t.Fatal("expected session update while worktree setup is expanded not to replay reveal animation")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}

func TestQueueCargoAndQuoteTrayTransitions(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	app := NewApp(mc, Options{Lang: LangEN})
	key := app.activeKey.Peek()
	sess := app.activeSess.Peek()
	sess.State = client.SessionIdle
	app.setActiveSession(sess)

	tt := newUITester(t, func() {
		app.ctx = myui.Current()
		myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16)).Children(func() {
			app.composerView(layoutDesktop, false, nil)
		})
	}, 900, 600)
	defer tt.Close()
	settleFrames(tt)

	// 1. Queue container & rows enter + exit
	app.compose.setQueue(key, []queuedMessage{
		{id: 1, text: "First queued follow-up"},
		{id: 2, text: "Second queued follow-up"},
	})
	tt.Frame()
	if !tt.HasText("First queued follow-up") || !tt.HasText("Second queued follow-up") {
		t.Fatalf("expected queued messages visible; texts=%v", tt.Texts())
	}
	if !tt.Animating() {
		t.Fatal("expected queueView to animate on enter")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected queueView enter to settle")
	}

	app.compose.setQueue(key, []queuedMessage{{id: 2, text: "Second queued follow-up"}})
	tt.Frame()
	if !tt.Animating() {
		t.Fatal("expected queueView row removal to animate")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected queueView row removal to settle")
	}

	app.compose.setQueue(key, nil)
	tt.Frame()
	if !tt.Animating() {
		t.Fatal("expected queueView container exit to animate")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected queueView container exit to settle")
	}

	// 2. Cargo attachment chips enter + individual removal + container exit
	if err := app.compose.appendFiles([]protocol.Attachment{
		{Name: "notes.txt", MIME: protocol.FileMIME, Data: []byte("hello")},
		{Name: "spec.md", MIME: protocol.FileMIME, Data: []byte("# spec")},
	}, []string{"", ""}); err != nil {
		t.Fatalf("appendFiles: %v", err)
	}
	tt.Frame()
	if !tt.HasText("notes.txt") || !tt.HasText("spec.md") {
		t.Fatalf("expected attachment chips visible; texts=%v", tt.Texts())
	}
	if !tt.Animating() {
		t.Fatal("expected cargoView attachment chips to animate on enter")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected cargoView enter to settle")
	}

	app.compose.removeFileAt(0)
	tt.Frame()
	if tt.HasText("notes.txt") || !tt.HasText("spec.md") {
		t.Fatalf("expected only spec.md remaining; texts=%v", tt.Texts())
	}
	if !tt.Animating() {
		t.Fatal("expected cargoView chip removal to animate")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected cargoView chip removal to settle")
	}

	app.compose.removeFileAt(0)
	tt.Frame()
	if !tt.Animating() {
		t.Fatal("expected cargoView container exit to animate")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected cargoView container exit to settle")
	}

	// 3. Multi-quote tray expand/collapse & clear exit
	app.compose.setQuotes([]quoteItem{
		{id: 10, text: "First quoted paragraph"},
		{id: 11, text: "Second quoted paragraph"},
	})
	tt.Frame()
	if !tt.HasText("First quoted paragraph") {
		t.Fatalf("expected expanded multi-quote tray visible; texts=%v", tt.Texts())
	}
	if !tt.Animating() {
		t.Fatal("expected composerQuotesView to animate on enter")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected composerQuotesView enter to settle")
	}

	app.toggleQuoteTray(layoutDesktop)
	tt.Frame()
	if tt.HasText("First quoted paragraph") {
		t.Fatal("expected collapsed multi-quote tray rows hidden")
	}
	if !tt.Animating() {
		t.Fatal("expected multi-quote tray collapse to animate")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected multi-quote tray collapse to settle")
	}

	app.toggleQuoteTray(layoutDesktop)
	tt.Frame()
	if !tt.HasText("First quoted paragraph") {
		t.Fatal("expected re-expanded multi-quote tray rows visible")
	}
	if !tt.Animating() {
		t.Fatal("expected multi-quote tray re-expand to animate")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected multi-quote tray re-expand to settle")
	}

	// Regression: adding another quote or entering inline edit while the multi-quote tray is
	// expanded must NOT replay dockRevealMotion Enter/Exit on the tray scroll container.
	app.compose.setQuotes([]quoteItem{
		{id: 10, text: "First quoted paragraph"},
		{id: 11, text: "Second quoted paragraph"},
		{id: 12, text: "Third quoted paragraph"},
	})
	tt.Frame()
	if !tt.HasText("Third quoted paragraph") {
		t.Fatal("expected third quote visible in expanded tray")
	}
	if tt.Animating() {
		t.Fatal("expected adding a quote while tray is expanded not to replay tray reveal animation")
	}
	app.compose.startQuoteEdit(quoteItem{id: 10, text: "First quoted paragraph"})
	tt.Frame()
	if tt.Animating() {
		t.Fatal("expected starting quote inline edit while tray is expanded not to replay tray reveal animation")
	}
	app.compose.clearQuoteEdit()
	tt.Frame()

	app.compose.clearQuotes()
	tt.Frame()
	if !tt.Animating() {
		t.Fatal("expected composerQuotesView clear exit to animate")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected composerQuotesView clear exit to settle")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}

func TestPlanExpandedPanelFloatsWithoutShiftingTranscript(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	app := NewApp(mc, Options{Lang: LangEN})
	key := app.activeKey.Peek()
	sess := app.activeSess.Peek()
	sess.State = client.SessionIdle
	sess.Plan = &protocol.Plan{
		Steps: []protocol.PlanStep{
			{Step: "Inspect layout", Status: protocol.PlanStepCompleted},
			{Step: "Float plan panel", Status: protocol.PlanStepInProgress},
			{Step: "Verify transcript stability", Status: protocol.PlanStepPending},
		},
	}
	var items []client.Item
	for i := 1; i <= 12; i++ {
		items = append(items, client.Item{
			ID:        fmt.Sprintf("msg-%d", i),
			TurnID:    fmt.Sprintf("turn-%d", i),
			Kind:      client.ItemAssistantMessage,
			Markdown:  fmt.Sprintf("Conversation message line %d with enough text to fill the viewport.", i),
			Streaming: false,
		})
	}
	const anchorMsg = "Final reply anchor before plan expands."
	items = append(items, client.Item{
		ID:        "msg-final",
		TurnID:    "turn-final",
		Kind:      client.ItemAssistantMessage,
		Markdown:  anchorMsg,
		Streaming: false,
	})
	app.mountSession(key, sess, items, nil, false)

	tt := newUITester(t, func() {
		app.ctx = myui.Current()
		myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			app.transcriptPane(layoutDesktop)
		})
	}, 960, 680)
	defer tt.Close()
	tt.Advance(500 * time.Millisecond)
	settleFrames(tt)

	beforeRect, ok := tt.Find(anchorMsg)
	if !ok {
		t.Fatalf("expected final transcript message visible before expanding plan; texts=%v", tt.Texts())
	}

	// Expand Tasks panel: it should float over the transcript without pushing messages upward.
	if err := tt.Click("Tasks 1/3"); err != nil {
		t.Fatalf("expand plan pill: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Float plan panel") {
		t.Fatalf("expected expanded plan panel visible; texts=%v", tt.Texts())
	}
	midRect, ok := tt.Find(anchorMsg)
	if !ok {
		t.Fatal("missing final transcript message mid-expand")
	}
	if math.Abs(float64(midRect.Y-beforeRect.Y)) > 1 {
		t.Fatalf("expanding plan panel shifted transcript mid-animation: before=%.1f mid=%.1f", beforeRect.Y, midRect.Y)
	}

	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	afterRect, ok := tt.Find(anchorMsg)
	if !ok {
		t.Fatal("missing final transcript message after expand settled")
	}
	if math.Abs(float64(afterRect.Y-beforeRect.Y)) > 1 {
		t.Fatalf("expanding plan panel shifted transcript after settle: before=%.1f after=%.1f", beforeRect.Y, afterRect.Y)
	}

	// Collapse Tasks panel back to pill: transcript must stay stationary too.
	if err := tt.Click("Tasks 1/3 stopped"); err != nil {
		t.Fatalf("collapse plan panel: %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	collapsedRect, ok := tt.Find(anchorMsg)
	if !ok {
		t.Fatal("missing final transcript message after collapse")
	}
	if math.Abs(float64(collapsedRect.Y-beforeRect.Y)) > 1 {
		t.Fatalf("collapsing plan panel shifted transcript: before=%.1f collapsed=%.1f", beforeRect.Y, collapsedRect.Y)
	}
}
