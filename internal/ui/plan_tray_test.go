package ui

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
)

func savePlanTrayShot(t *testing.T, tt *myui.Tester, name string) {
	t.Helper()
	dir := os.Getenv("SHOAL_PLAN_TRAY_SHOTS")
	if dir == "" {
		return
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("create screenshot %s: %v", name, err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatalf("encode screenshot %s: %v", name, err)
	}
}

func setActiveSessionPlan(app *App, plan *protocol.Plan) {
	sess := app.activeSess.Peek()
	sess.Plan = plan.Clone()
	app.activeSess.Set(sess)
}

func TestPlanTrayCollapseExpandFoldAndDismiss(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN})
	tt := newUITester(t, app.View, 1100, 800)
	defer tt.Close()
	settleFrames(tt)

	// 1. Empty plan: tray stays completely hidden.
	if tt.HasText("Tasks") {
		t.Fatal("expected plan tray to be hidden when session has no plan")
	}

	// 2. Active 5-step plan: collapsed single-row header with active step and 2/5 counter.
	setActiveSessionPlan(app, &protocol.Plan{
		Steps: []protocol.PlanStep{
			{Step: "Analyze legacy token parser", Status: protocol.PlanStepCompleted},
			{Step: "Design new AST nodes", Status: protocol.PlanStepCompleted},
			{Step: "Implement error recovery", Status: protocol.PlanStepInProgress},
			{Step: "Write unit tests", Status: protocol.PlanStepPending},
			{Step: "Drop obsolete fallback", Status: protocol.PlanStepCancelled},
		},
	})
	settleFrames(tt)

	if !tt.HasText("Tasks") || !tt.HasText("Implement error recovery") || !tt.HasText("2/5") {
		t.Fatal("expected collapsed plan tray header with Tasks, active step, and 2/5 counter")
	}
	if tt.HasText("Analyze legacy token parser") {
		t.Fatal("expected checklist rows to be collapsed initially")
	}
	savePlanTrayShot(t, tt, "plan_tray_collapsed_light.png")

	// 3. Clicking header expands checklist with all 5 items.
	if err := tt.Click("Tasks 2/5"); err != nil {
		t.Fatalf("click plan header to expand: %v", err)
	}
	settleFrames(tt)
	for _, want := range []string{
		"Analyze legacy token parser",
		"Design new AST nodes",
		"Implement error recovery",
		"Write unit tests",
		"Drop obsolete fallback",
	} {
		if !tt.HasText(want) {
			t.Fatalf("expanded plan tray missing step %q", want)
		}
	}
	savePlanTrayShot(t, tt, "plan_tray_expanded_light.png")
	app.themeMode.Set(ThemeDark)
	settleFrames(tt)
	savePlanTrayShot(t, tt, "plan_tray_expanded_dark.png")
	app.themeMode.Set(ThemeLight)
	settleFrames(tt)

	// 4. More than 6 items folds to 6 centered around active step with "Show all N tasks" toggle.
	setActiveSessionPlan(app, &protocol.Plan{
		Steps: []protocol.PlanStep{
			{Step: "Step 1", Status: protocol.PlanStepCompleted},
			{Step: "Step 2", Status: protocol.PlanStepCompleted},
			{Step: "Step 3", Status: protocol.PlanStepCompleted},
			{Step: "Step 4", Status: protocol.PlanStepInProgress},
			{Step: "Step 5", Status: protocol.PlanStepPending},
			{Step: "Step 6", Status: protocol.PlanStepPending},
			{Step: "Step 7", Status: protocol.PlanStepPending},
			{Step: "Step 8", Status: protocol.PlanStepPending},
		},
	})
	settleFrames(tt)
	if !tt.HasText("Show all 8 tasks") {
		t.Fatal("expected folding button for >6 plan steps")
	}
	if tt.HasText("Step 1") || tt.HasText("Step 8") {
		t.Fatal("expected outer steps to be folded initially when active step is centered")
	}
	if err := tt.Click("Show all 8 tasks"); err != nil {
		t.Fatalf("click Show all 8 tasks: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText("Step 1") || !tt.HasText("Step 8") || !tt.HasText("Show fewer") {
		t.Fatal("expected all 8 steps and Show fewer toggle after unfolding")
	}

	// 5. Completing all steps auto-collapses the tray and shows one-click dismiss.
	setActiveSessionPlan(app, &protocol.Plan{
		Steps: []protocol.PlanStep{
			{Step: "Step 1", Status: protocol.PlanStepCompleted},
			{Step: "Step 2", Status: protocol.PlanStepCompleted},
		},
	})
	settleFrames(tt)
	if !tt.HasText("All tasks completed") || !tt.HasText("2/2 done") {
		t.Fatal("expected completed summary and counter")
	}
	if tt.HasText("Step 1") {
		t.Fatal("expected tray to auto-collapse upon completion")
	}
	if err := tt.Click("Dismiss tasks"); err != nil {
		t.Fatalf("click Dismiss tasks: %v", err)
	}
	settleFrames(tt)
	if tt.HasText("Tasks") {
		t.Fatal("expected dismissed completed plan tray to hide")
	}

	// 6. A fresh plan update re-shows the tray cleanly.
	setActiveSessionPlan(app, &protocol.Plan{
		Steps: []protocol.PlanStep{
			{Step: "Fresh task", Status: protocol.PlanStepInProgress},
		},
	})
	settleFrames(tt)
	if !tt.HasText("Fresh task") || !tt.HasText("0/1") {
		t.Fatal("expected fresh plan to re-show tray")
	}
}

func TestPlanTraySuppressesDuplicateInlinePlanToolRows(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN})
	sess := app.activeSess.Peek()
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "t1"
	sess.Plan = nil
	app.activeSess.Set(sess)

	app.reconcileRows(sess, []client.Item{
		{ID: "u1", TurnID: "t1", Kind: client.ItemUserMessage, Markdown: "Build feature"},
		{ID: "tool-plan-1", TurnID: "t1", Kind: client.ItemToolCall, Tool: &client.ToolCall{Name: "shoal_plan_update", Status: client.ToolDone}},
		{ID: "tool-todo-1", TurnID: "t1", Kind: client.ItemToolCall, Tool: &client.ToolCall{Name: "TodoWrite", Status: client.ToolDone}},
		{ID: "tool-fail-1", TurnID: "t1", Kind: client.ItemToolCall, Tool: &client.ToolCall{Name: "shoal_plan_update", Status: client.ToolFailed, Output: "invalid"}},
		{ID: "tool-read-1", TurnID: "t1", Kind: client.ItemToolCall, Tool: &client.ToolCall{Name: "Read", Status: client.ToolDone}},
	})

	// Without an active plan, all rows are displayed normally.
	before := app.displayRows()
	var sawPlanToolBefore bool
	for _, r := range before {
		if r.id == "tool-plan-1" {
			sawPlanToolBefore = true
		}
	}
	if !sawPlanToolBefore {
		t.Fatal("expected plan tool row to remain visible when no live plan tray is active")
	}

	// With an active live plan, non-failed pure plan-update tool calls are suppressed from inline noise
	// while failed plan calls and regular tools stay visible, and app.rows retains the full record.
	setActiveSessionPlan(app, &protocol.Plan{
		Steps: []protocol.PlanStep{{Step: "Step 1", Status: protocol.PlanStepInProgress}},
	})
	after := app.displayRows()
	ids := map[string]bool{}
	for _, r := range after {
		ids[r.id] = true
	}
	if ids["tool-plan-1"] || ids["tool-todo-1"] {
		t.Fatalf("expected non-failed plan tool rows to be suppressed when live tray is active: %+v", ids)
	}
	if !ids["tool-fail-1"] || !ids["tool-read-1"] {
		t.Fatalf("expected failed plan tool and regular tools to remain visible: %+v", ids)
	}
	if len(app.rows.Peek()) != 5 {
		t.Fatalf("expected underlying transcript rows to remain intact for activity history, got %d", len(app.rows.Peek()))
	}
}
