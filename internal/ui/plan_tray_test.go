package ui

import (
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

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

	// 2. Active 5-step plan: collapsed compact pill with Tasks and 2/5 counter (not full-width).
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

	pillRect, ok := tt.Find("Tasks 2/5")
	if !ok {
		t.Fatalf("expected collapsed plan pill 'Tasks 2/5', texts=%v", tt.Texts())
	}
	if math.Abs(float64(pillRect.H-floatingPillHeight)) > 2.5 {
		t.Fatalf("collapsed plan pill height = %.1f, want ~%.1f", pillRect.H, floatingPillHeight)
	}
	if pillRect.W > 220 {
		t.Fatalf("collapsed plan pill should be compact, not full-width: rect=%+v", pillRect)
	}
	if tt.HasText("Implement error recovery") || tt.HasText("Analyze legacy token parser") {
		t.Fatal("expected active step summary and checklist rows to stay hidden while collapsed to pill")
	}
	savePlanTrayShot(t, tt, "plan_tray_collapsed_light.png")

	// 3. Clicking pill expands checklist panel with header summary and all 5 items.
	if err := tt.Click("Tasks 2/5"); err != nil {
		t.Fatalf("click plan pill to expand: %v", err)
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

	// 5. Completing all steps auto-collapses to the compact All-Done pill, which can still
	// expand for review or dismiss in one click.
	setActiveSessionPlan(app, &protocol.Plan{
		Steps: []protocol.PlanStep{
			{Step: "Step 1", Status: protocol.PlanStepCompleted},
			{Step: "Step 2", Status: protocol.PlanStepCompleted},
		},
	})
	settleFrames(tt)
	if !tt.HasText("2/2") {
		t.Fatalf("expected completed counter 2/2 on collapsed pill, texts=%v", tt.Texts())
	}
	if tt.HasText("Step 1") {
		t.Fatal("expected tray to auto-collapse upon completion")
	}
	savePlanTrayShot(t, tt, "plan_tray_all_done_light.png")
	if err := tt.Click("Tasks 2/2"); err != nil {
		t.Fatalf("click completed plan pill to review: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText("All tasks completed") || !tt.HasText("Step 1") {
		t.Fatalf("expected completed plan panel to expand for review, texts=%v", tt.Texts())
	}
	if err := tt.Click("Tasks 2/2 done"); err != nil {
		t.Fatalf("collapse completed plan panel: %v", err)
	}
	settleFrames(tt)
	if tt.HasText("Step 1") {
		t.Fatal("expected completed plan panel to collapse back to pill")
	}
	if err := tt.Click("Dismiss tasks"); err != nil {
		t.Fatalf("click Dismiss tasks: %v", err)
	}
	settleFrames(tt)
	if tt.HasText("Tasks") {
		t.Fatal("expected dismissed completed plan tray to hide")
	}

	// 6. A fresh plan update re-shows the compact pill cleanly.
	setActiveSessionPlan(app, &protocol.Plan{
		Steps: []protocol.PlanStep{
			{Step: "Fresh task", Status: protocol.PlanStepInProgress},
		},
	})
	settleFrames(tt)
	if _, ok := tt.Find("Tasks 0/1"); !ok {
		t.Fatalf("expected fresh plan to re-show collapsed pill 'Tasks 0/1', texts=%v", tt.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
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

func TestPlanPillRowAlignmentWrapScrollPassThroughAndMutualExclusion(t *testing.T) {
	setupApp := func(lang Lang, withParent bool) *App {
		app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: lang, Theme: ThemeLight})
		sess := app.activeSess.Peek()
		sess.State = client.SessionRunning
		sess.ActiveTurnID = "turn-pill-row"
		if withParent {
			sess.ParentSessionID = "parent-sess"
		}
		sess.Plan = &protocol.Plan{
			Steps: []protocol.PlanStep{
				{Step: "分析词法解析器", Status: protocol.PlanStepCompleted},
				{Step: "设计 AST 结构", Status: protocol.PlanStepCompleted},
				{Step: "实现错误恢复逻辑", Status: protocol.PlanStepInProgress},
				{Step: "补充单元测试", Status: protocol.PlanStepPending},
				{Step: "清理旧逻辑", Status: protocol.PlanStepCancelled},
			},
		}
		app.setActiveSession(sess)

		rows := make([]*transcriptRow, 0, 22)
		for i := range 20 {
			rows = append(rows, newTranscriptRow(client.Item{
				ID:       fmt.Sprintf("prmsg-%02d", i),
				TurnID:   "turn-pill-row",
				Kind:     client.ItemAssistantMessage,
				Markdown: fmt.Sprintf("Transcript block %02d with enough text to scroll freely.", i),
			}))
		}
		rows = append(rows, newTranscriptRow(client.Item{
			ID:        "prsub-1",
			TurnID:    "turn-pill-row",
			CreatedAt: time.Now().Add(-3 * time.Second),
			Kind:      client.ItemStatusNotice,
			Notice: &client.StatusNotice{
				ChildSessionID: "prchild-1",
				Title:          "并行验证子代理",
				Detail:         "running",
				Provider:       client.ProviderPi,
			},
		}))
		app.setTranscriptRows(rows)
		return app
	}

	// 1. Wide desktop (ZH): Jump + Subagents + Plan sit on one centered horizontal row with
	// identical baseline/height, fixed 8pt gap, and open-margin wheel scroll pass-through.
	app := setupApp(LangZH, false)
	tt := newUITester(t, app.View, 1160, 760)
	defer tt.Close()
	settleFrames(tt)

	subRect, ok := tt.Find("子代理")
	if !ok {
		t.Fatal("missing collapsed Subagents pill")
	}
	planRect, ok := tt.Find("任务 2/5")
	if !ok {
		t.Fatal("missing collapsed Plan pill")
	}
	// Wheel scroll on the empty margin beside the pill row passes through to the transcript list.
	marginPt := myui.Point{X: subRect.X - 60, Y: subRect.Y + subRect.H/2}
	tt.MoveTo(marginPt)
	tt.Scroll(marginPt, 0, -280)
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if app.listEl.AtEnd() {
		t.Fatalf("wheel scroll beside pill row was blocked (pt=%+v)", marginPt)
	}

	listRect := app.listEl.Bounds()
	paneCenter := listRect.X + listRect.W/2
	jumpRect, ok := tt.Find(jumpPillLabel(app, false))
	if !ok {
		t.Fatal("missing Jump-to-latest pill after scrolling up")
	}
	subRect, ok = tt.Find("子代理")
	if !ok {
		t.Fatal("missing Subagents pill after scrolling up")
	}
	planRect, ok = tt.Find("任务 2/5")
	if !ok {
		t.Fatal("missing Plan pill after scrolling up")
	}
	// Note: planRect is the inner trigger inside the 1px bordered pill container (height 28 inside 30),
	// so its vertical center must match the other pills' center within 1px.
	jumpMidY := jumpRect.Y + jumpRect.H/2
	subMidY := subRect.Y + subRect.H/2
	planMidY := planRect.Y + planRect.H/2
	if math.Abs(float64(jumpMidY-subMidY)) > 1.5 || math.Abs(float64(jumpMidY-planMidY)) > 1.5 {
		t.Fatalf("three pills not aligned on one baseline: jump=%+v sub=%+v plan=%+v", jumpRect, subRect, planRect)
	}
	if rectsOverlap(jumpRect, subRect) || rectsOverlap(subRect, planRect) || rectsOverlap(jumpRect, planRect) {
		t.Fatalf("three desktop pills overlap: jump=%+v sub=%+v plan=%+v", jumpRect, subRect, planRect)
	}
	if gap1 := subRect.X - (jumpRect.X + jumpRect.W); math.Abs(float64(gap1-composerDockGap)) > 2.5 {
		t.Fatalf("jump->subagent gap = %.1f, want %.1f", gap1, composerDockGap)
	}
	if gap2 := planRect.X - (subRect.X + subRect.W); math.Abs(float64(gap2-composerDockGap)) > 3.5 {
		t.Fatalf("subagent->plan gap = %.1f, want ~%.1f", gap2, composerDockGap)
	}
	rowCenter := (jumpRect.X + planRect.X + planRect.W) / 2
	if math.Abs(float64(rowCenter-paneCenter)) > 3.5 {
		t.Fatalf("three-pill row not centered: rowCenter=%.1f paneCenter=%.1f", rowCenter, paneCenter)
	}
	savePlanTrayShot(t, tt, "plan_three_pills_light.png")

	// 2. Mutual exclusion between expanded Plan panel and expanded Subagents drawer:
	// expanding Plan leaves Jump + Subagents centered in the pill row above the Plan panel.
	if err := tt.Click("任务 2/5"); err != nil {
		t.Fatalf("expand plan panel: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText("实现错误恢复逻辑") {
		t.Fatal("expected expanded plan panel content")
	}
	planHeaderRect, ok := tt.Find("任务 2/5")
	if !ok {
		t.Fatal("missing expanded plan header")
	}
	subAboveRect, ok := tt.Find("子代理")
	if !ok {
		t.Fatal("missing Subagents pill above expanded plan panel")
	}
	jumpAboveRect, ok := tt.Find(jumpPillLabel(app, false))
	if !ok {
		t.Fatal("missing Jump pill above expanded plan panel")
	}
	if subAboveRect.Y+subAboveRect.H > planHeaderRect.Y+1 || jumpAboveRect.Y+jumpAboveRect.H > planHeaderRect.Y+1 {
		t.Fatalf("remaining pills should sit above expanded plan panel: jump=%+v sub=%+v planHeader=%+v", jumpAboveRect, subAboveRect, planHeaderRect)
	}
	savePlanTrayShot(t, tt, "plan_expanded_with_pills_above.png")

	// Clicking Subagents expands the Subagents drawer and collapses the Plan panel back to a pill above it.
	if err := tt.Click("子代理"); err != nil {
		t.Fatalf("expand subagent drawer while plan open: %v", err)
	}
	for range 16 {
		tt.Frame()
	}
	if tt.HasText("分析词法解析器") {
		t.Fatal("expanding Subagents drawer did not collapse Plan panel")
	}
	if !tt.HasText("并行验证子代理") {
		t.Fatal("expected expanded Subagents drawer row")
	}
	planBackRect, ok := tt.Find("任务 2/5")
	if !ok {
		t.Fatal("expected collapsed Plan pill to reappear above expanded Subagents drawer")
	}
	subHeaderRect, ok := tt.Find("子代理")
	if !ok {
		t.Fatal("missing expanded Subagents header")
	}
	if planBackRect.Y+planBackRect.H > subHeaderRect.Y+1 {
		t.Fatalf("collapsed Plan pill should sit above expanded Subagents drawer: plan=%+v subHeader=%+v", planBackRect, subHeaderRect)
	}

	// 3. Narrow mobile viewport (390x760, EN, with Parent + Subagents + Plan + Jump):
	// pills wrap cleanly onto centered rows with zero overlap and remain inside the viewport.
	mobApp := setupApp(LangEN, true)
	mobSess := mobApp.activeSess.Peek()
	mobApp.router.Replace(fmt.Sprintf("/session/%s/%s", mobSess.HostID, mobSess.ID))
	ttMob := newUITester(t, mobApp.View, 390, 760)
	defer ttMob.Close()
	settleFrames(ttMob)

	mobListRect := mobApp.listEl.Bounds()
	ttMob.Scroll(myui.Point{X: mobListRect.X + mobListRect.W/2, Y: mobListRect.Y + mobListRect.H/2}, 0, -280)
	ttMob.Advance(300 * time.Millisecond)
	settleFrames(ttMob)

	labels := []string{
		jumpPillLabel(mobApp, true),
		"Return to parent chat",
		"Subagents",
		"Tasks 2/5",
	}
	rects := make([]myui.Rect, 0, len(labels))
	for _, lbl := range labels {
		rc, found := ttMob.Find(lbl)
		if !found {
			t.Fatalf("mobile viewport missing pill %q (texts=%v)", lbl, ttMob.Texts())
		}
		if rc.X < 0 || rc.X+rc.W > 390.5 {
			t.Fatalf("mobile pill %q overflows viewport: rect=%+v", lbl, rc)
		}
		rects = append(rects, rc)
	}
	for i := 0; i < len(rects); i++ {
		for j := i + 1; j < len(rects); j++ {
			if rectsOverlap(rects[i], rects[j]) {
				t.Fatalf("mobile wrapped pills %q and %q overlap: %+v vs %+v", labels[i], labels[j], rects[i], rects[j])
			}
		}
	}
	// Verify wrapping actually occurred onto >1 row on 390px with 4 pills.
	minY, maxY := rects[0].Y, rects[0].Y
	for _, rc := range rects[1:] {
		if rc.Y < minY {
			minY = rc.Y
		}
		if rc.Y > maxY {
			maxY = rc.Y
		}
	}
	if maxY-minY < floatingPillHeight/2 {
		t.Fatalf("expected 4 pills on 390px mobile to wrap onto multiple rows, rects=%+v", rects)
	}
	savePlanTrayShot(t, ttMob, "plan_mobile_390_wrap.png")

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("desktop untracked reads: %v", u)
	}
	if u := ttMob.Untracked(); len(u) > 0 {
		t.Fatalf("mobile untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
	assertNoFloatingOwnedWrites(t, ttMob)
}

func countPixelsMatching(img image.Image, rc myui.Rect, pred func(r8, g8, b8 int) bool) int {
	b := img.Bounds()
	x0 := max(b.Min.X, int(math.Floor(float64(rc.X))))
	y0 := max(b.Min.Y, int(math.Floor(float64(rc.Y))))
	x1 := min(b.Max.X, int(math.Ceil(float64(rc.X+rc.W))))
	y1 := min(b.Max.Y, int(math.Ceil(float64(rc.Y+rc.H))))
	count := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			r, g, bl, a := img.At(x, y).RGBA()
			if a == 0 {
				continue
			}
			if pred(int(r>>8), int(g>>8), int(bl>>8)) {
				count++
			}
		}
	}
	return count
}

func countSpinnerBluePixels(img image.Image, rc myui.Rect) int {
	return countPixelsMatching(img, rc, func(r8, g8, b8 int) bool { return b8-r8 > 60 && b8 > g8 })
}

func countNonWhitePixels(img image.Image, rc myui.Rect) int {
	return countPixelsMatching(img, rc, func(r8, g8, b8 int) bool { return r8 < 248 || g8 < 248 || b8 < 248 })
}

func countDangerRedPixels(img image.Image, rc myui.Rect) int {
	return countPixelsMatching(img, rc, func(r8, g8, b8 int) bool { return r8-b8 > 60 && r8 > g8 })
}

func TestPlanSpinnerStopsWhenSessionNotRunning(t *testing.T) {
	inProgressPlan := &protocol.Plan{
		Steps: []protocol.PlanStep{
			{Step: "Analyze parser", Status: protocol.PlanStepCompleted},
			{Step: "Implement recovery", Status: protocol.PlanStepInProgress},
			{Step: "Add tests", Status: protocol.PlanStepPending},
		},
	}

	// 1. State predicate matrix across all SessionState values.
	for _, tc := range []struct {
		state   client.SessionState
		running bool
		stopped bool
	}{
		{client.SessionRunning, true, false},
		{client.SessionWaitingSubagents, true, false},
		{client.SessionWaitingApproval, false, false},
		{client.SessionIdle, false, true},
		{client.SessionError, false, true},
	} {
		sess := client.Session{State: tc.state, Plan: inProgressPlan}
		if got := planSessionRunning(sess); got != tc.running {
			t.Fatalf("planSessionRunning(%s) = %v, want %v", tc.state, got, tc.running)
		}
		if got := planHasActiveWork(sess); got != tc.running {
			t.Fatalf("planHasActiveWork(%s) = %v, want %v", tc.state, got, tc.running)
		}
		if got := planSessionStopped(sess); got != tc.stopped {
			t.Fatalf("planSessionStopped(%s) = %v, want %v", tc.state, got, tc.stopped)
		}
	}

	// 2. Rendered pixel verification in both collapsed pill and expanded checklist:
	// blue spinner appears ONLY while SessionRunning / SessionWaitingSubagents,
	// and disappears completely (replaced by static neutral paused dot) when stopped/error/approval.
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN, Theme: ThemeLight})
	sess := app.activeSess.Peek()
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "turn-spin"
	sess.Plan = inProgressPlan.Clone()
	app.setActiveSession(sess)

	tt := newUITester(t, app.View, 1100, 800)
	defer tt.Close()
	settleFrames(tt)

	// Measure only the 14px left icon box of the pill (padding 12 + 14px icon, well before
	// the 6px gap and "Tasks" label) so Windows ClearType text fringes are never sampled.
	pillIconRect := func() myui.Rect {
		rc, ok := tt.Find("Tasks 1/3")
		if !ok {
			t.Fatal("missing collapsed plan pill 'Tasks 1/3'")
		}
		return myui.Rect{X: rc.X + 11, Y: rc.Y + 2, W: 16, H: rc.H - 4}
	}

	if n := countSpinnerBluePixels(tt.Image(), pillIconRect()); n == 0 {
		t.Fatal("expected blue spinner pixels in collapsed plan pill while SessionRunning")
	}

	for _, stoppedState := range []client.SessionState{
		client.SessionIdle,
		client.SessionError,
		client.SessionWaitingApproval,
	} {
		s := app.activeSess.Peek()
		s.State = stoppedState
		s.ActiveTurnID = ""
		app.setActiveSession(s)
		settleFrames(tt)
		if n := countSpinnerBluePixels(tt.Image(), pillIconRect()); n != 0 {
			t.Fatalf("expected zero spinner pixels in collapsed plan pill when state=%s, got %d", stoppedState, n)
		}
	}

	// Waiting on background subagents still counts as actively running.
	s := app.activeSess.Peek()
	s.State = client.SessionWaitingSubagents
	app.setActiveSession(s)
	settleFrames(tt)
	if n := countSpinnerBluePixels(tt.Image(), pillIconRect()); n == 0 {
		t.Fatal("expected blue spinner pixels in collapsed plan pill while SessionWaitingSubagents")
	}

	// Expand panel and verify both expanded header and in_progress step row stop spinning when idle.
	// Keep both icon rects strictly within the 14px icon column (before the 7px/9px gap and label text)
	// so Windows ClearType subpixel fringes on "Tasks" / step labels are never sampled.
	if err := tt.Click("Tasks 1/3"); err != nil {
		t.Fatalf("expand plan panel: %v", err)
	}
	settleFrames(tt)
	headerRect, ok := tt.Find("Tasks 1/3")
	if !ok {
		t.Fatal("missing expanded plan header")
	}
	firstStepRect, ok := tt.Find("Analyze parser")
	if !ok {
		t.Fatal("missing first expanded plan step")
	}
	lastStepRect, ok := tt.Find("Add tests")
	if !ok {
		t.Fatal("missing last expanded plan step")
	}
	headerIconRect := myui.Rect{X: headerRect.X, Y: headerRect.Y, W: 16, H: headerRect.H}
	stepIconRect := myui.Rect{
		X: headerRect.X,
		Y: firstStepRect.Y,
		W: 16,
		H: (lastStepRect.Y + lastStepRect.H) - firstStepRect.Y,
	}
	if stepIconRect.X+stepIconRect.W > firstStepRect.X-2 {
		t.Fatalf("stepIconRect %+v encroaches on step text %+v", stepIconRect, firstStepRect)
	}
	if n := countSpinnerBluePixels(tt.Image(), headerIconRect); n == 0 {
		t.Fatal("expected blue spinner pixels in expanded plan header while SessionWaitingSubagents")
	}
	if n := countSpinnerBluePixels(tt.Image(), stepIconRect); n == 0 {
		t.Fatal("expected blue spinner pixels in expanded in_progress step row while SessionWaitingSubagents")
	}

	// Transitioning from running (SessionWaitingSubagents) -> SessionIdle auto-collapses the
	// unfinished tray; verify it collapses, then re-expand and sample the refreshed icon rects
	// rather than stale pre-collapse coordinates (which would fall on underlying content).
	s = app.activeSess.Peek()
	s.State = client.SessionIdle
	app.setActiveSession(s)
	settleFrames(tt)
	if tt.HasText("Analyze parser") {
		t.Fatal("expected expanded plan panel to auto-collapse when SessionIdle")
	}
	if err := tt.Click("Tasks 1/3"); err != nil {
		t.Fatalf("re-expand idle plan panel: %v", err)
	}
	settleFrames(tt)
	idleHeaderRect, ok := tt.Find("Tasks 1/3 stopped")
	if !ok {
		t.Fatalf("missing re-expanded idle plan header 'Tasks 1/3 stopped', texts=%v", tt.Texts())
	}
	idleFirstStepRect, ok := tt.Find("Analyze parser")
	if !ok {
		t.Fatal("missing first expanded plan step when SessionIdle")
	}
	idleLastStepRect, ok := tt.Find("Add tests")
	if !ok {
		t.Fatal("missing last expanded plan step when SessionIdle")
	}
	idleHeaderIconRect := myui.Rect{X: idleHeaderRect.X, Y: idleHeaderRect.Y, W: 16, H: idleHeaderRect.H}
	idleStepIconRect := myui.Rect{
		X: idleHeaderRect.X,
		Y: idleFirstStepRect.Y,
		W: 16,
		H: (idleLastStepRect.Y + idleLastStepRect.H) - idleFirstStepRect.Y,
	}
	if idleStepIconRect.X+idleStepIconRect.W > idleFirstStepRect.X-2 {
		t.Fatalf("idleStepIconRect %+v encroaches on step text %+v", idleStepIconRect, idleFirstStepRect)
	}
	if n := countSpinnerBluePixels(tt.Image(), idleHeaderIconRect); n != 0 {
		t.Fatalf("expected zero spinner pixels in expanded plan header when SessionIdle, got %d", n)
	}
	if n := countSpinnerBluePixels(tt.Image(), idleStepIconRect); n != 0 {
		t.Fatalf("expected zero spinner pixels in expanded step row when SessionIdle, got %d", n)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestMobilePillRowNoJumpGhostOnMountOrDismiss(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{IncludePlanFixtures: true}), Options{Lang: LangZH, Theme: ThemeLight})
	tt := newUITester(t, app.View, 390, 760)
	defer tt.Close()
	settleFrames(tt)

	// 1. Open the running plan+subagents session on mobile via route push, mirroring a tap from /hosts.
	key := client.SessionKey{HostID: "local-mac", SessionID: "sess-plan-running"}
	app.selectSession(key, false)
	app.router.Push(fmt.Sprintf("/session/%s/%s", key.HostID, key.SessionID))
	// Wait for the async selectSession load while stepping through initial mount and route push:
	// the Jump-to-latest pill must NEVER flash or leave an exiting ghost colliding with Subagents.
	waitForUI(t, tt, 2*time.Second, "mobile subagents and plan pills mounted", func() bool {
		if _, found := tt.Find(jumpPillLabel(app, true)); found {
			t.Fatalf("jump-to-latest pill flashed while mounting mobile route push")
		}
		_, hasSub := tt.Find("子代理")
		_, hasPlan := tt.Find("任务 2/5")
		return hasSub && hasPlan
	})
	for i := range 6 {
		tt.Frame()
		tt.Advance(20 * time.Millisecond)
		if _, found := tt.Find(jumpPillLabel(app, true)); found {
			t.Fatalf("frame %d: jump-to-latest pill flashed on initial mobile route push", i)
		}
	}
	tt.Advance(350 * time.Millisecond)
	settleFrames(tt)

	subRect, ok := tt.Find("子代理")
	if !ok {
		t.Fatal("missing collapsed Subagents pill on mobile")
	}
	planRect, ok := tt.Find("任务 2/5")
	if !ok {
		t.Fatal("missing collapsed Plan pill on mobile")
	}
	if rectsOverlap(subRect, planRect) {
		t.Fatalf("mobile pills overlap: sub=%+v plan=%+v", subRect, planRect)
	}
	if gap := planRect.X - (subRect.X + subRect.W); math.Abs(float64(gap-composerMobilePillGap)) > 3.5 {
		t.Fatalf("mobile pill gap = %.1f, want ~%.1f", gap, composerMobilePillGap)
	}
	savePlanTrayShot(t, tt, "mobile_running_pill_row_clean.png")

	// 2. Scroll up so Jump + Subagents + Tasks all appear together, then click Jump-to-latest.
	// On the very next frame (inside what used to be the 120ms exit window), no exiting Jump
	// ghost may linger or overlap the re-centered Subagents pill.
	listRect := app.listEl.Bounds()
	tt.Scroll(myui.Point{X: listRect.X + listRect.W/2, Y: listRect.Y + listRect.H/2}, 0, -320)
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)

	jumpLabel := jumpPillLabel(app, true)
	jumpRect, ok := tt.Find(jumpLabel)
	if !ok {
		t.Fatalf("missing jump pill %q after scrolling up on mobile", jumpLabel)
	}
	subScrolled, ok := tt.Find("子代理")
	if !ok {
		t.Fatal("missing Subagents pill while scrolled up on mobile")
	}
	planScrolled, ok := tt.Find("任务 2/5")
	if !ok {
		t.Fatal("missing Plan pill while scrolled up on mobile")
	}
	if rectsOverlap(jumpRect, subScrolled) || rectsOverlap(subScrolled, planScrolled) || rectsOverlap(jumpRect, planScrolled) {
		t.Fatalf("scrolled mobile pills overlap: jump=%+v sub=%+v plan=%+v", jumpRect, subScrolled, planScrolled)
	}
	savePlanTrayShot(t, tt, "mobile_running_three_pills_scrolled.png")

	if err := tt.Click(jumpLabel); err != nil {
		t.Fatalf("click jump pill on mobile: %v", err)
	}
	tt.Frame()
	tt.Advance(20 * time.Millisecond)
	tt.Frame()

	if _, found := tt.Find(jumpLabel); found {
		t.Fatal("jump pill remained present immediately after scrolling back to end")
	}
	subAfter, ok := tt.Find("子代理")
	if !ok {
		t.Fatal("missing Subagents pill after returning to end")
	}
	// Margin left of re-centered Subagents pill must be clean (no half-covered exiting Jump pill).
	leftMargin := myui.Rect{X: max(float32(16), subAfter.X-46), Y: subAfter.Y + 4, W: 36, H: subAfter.H - 8}
	if n := countNonWhitePixels(tt.Image(), leftMargin); n > 20 {
		t.Fatalf("detected lingering exiting jump pill pixels (%d non-white px) in margin %+v left of Subagents %+v", n, leftMargin, subAfter)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestPlanTrayStoppedAndErroredAutoCollapseCounterAndDismiss(t *testing.T) {
	unfinishedPlan := &protocol.Plan{
		Steps: []protocol.PlanStep{
			{Step: "Analyze legacy token parser", Status: protocol.PlanStepCompleted},
			{Step: "Design new AST nodes", Status: protocol.PlanStepCompleted},
			{Step: "Implement error recovery", Status: protocol.PlanStepInProgress},
			{Step: "Write unit tests", Status: protocol.PlanStepPending},
			{Step: "Drop obsolete fallback", Status: protocol.PlanStepCancelled},
		},
	}

	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN, Theme: ThemeLight})
	sess := app.activeSess.Peek()
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "turn-stop-test"
	sess.Plan = unfinishedPlan.Clone()
	app.setActiveSession(sess)

	tt := newUITester(t, app.View, 1100, 800)
	defer tt.Close()
	settleFrames(tt)

	// 1. While SessionRunning with unfinished steps, Dismiss tasks must NOT be shown.
	if _, found := tt.Find("Dismiss tasks"); found {
		t.Fatal("expected Dismiss tasks to be hidden while session is running with unfinished steps")
	}
	// Expand while running.
	if err := tt.Click("Tasks 2/5"); err != nil {
		t.Fatalf("expand running plan tray: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText("Implement error recovery") {
		t.Fatal("expected expanded plan tray to show in_progress step while running")
	}
	if _, found := tt.Find("Dismiss tasks"); found {
		t.Fatal("expected Dismiss tasks to stay hidden in expanded header while running")
	}

	// 1b. Transitioning SessionRunning -> SessionWaitingApproval (keeping ActiveTurnID) is still
	// an active turn: panel stays expanded, Dismiss tasks remains hidden, and header stays "2/5".
	sess = app.activeSess.Peek()
	sess.State = client.SessionWaitingApproval
	app.setActiveSession(sess)
	settleFrames(tt)
	if !tt.HasText("Implement error recovery") {
		t.Fatal("expected expanded plan tray to stay expanded while waiting for approval")
	}
	if _, found := tt.Find("Dismiss tasks"); found {
		t.Fatal("expected Dismiss tasks to stay hidden while waiting for approval")
	}
	if _, ok := tt.Find("Tasks 2/5"); !ok {
		t.Fatalf("expected header 'Tasks 2/5' while waiting for approval, texts=%v", tt.Texts())
	}
	if tt.HasText("2/5 stopped") {
		t.Fatalf("did not expect stopped suffix while waiting for approval, texts=%v", tt.Texts())
	}

	// 2. Transitioning from SessionWaitingApproval -> SessionIdle with unfinished steps auto-collapses the tray
	// and reveals Dismiss tasks on the collapsed pill.
	sess = app.activeSess.Peek()
	sess.State = client.SessionIdle
	sess.ActiveTurnID = ""
	app.setActiveSession(sess)
	settleFrames(tt)

	if tt.HasText("Implement error recovery") {
		t.Fatal("expected expanded plan tray to auto-collapse when running session becomes idle")
	}
	if _, found := tt.Find("Dismiss tasks"); !found {
		t.Fatal("expected Dismiss tasks button on collapsed pill when session is idle")
	}

	// 3. User can manually re-expand the stopped tray; header shows "2/5 stopped", no spinner,
	// no active row background highlight, and Dismiss tasks is available.
	if err := tt.Click("Tasks 2/5"); err != nil {
		t.Fatalf("re-expand stopped plan tray: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText("2/5 stopped") {
		t.Fatalf("expected stopped counter '2/5 stopped', texts=%v", tt.Texts())
	}
	if _, found := tt.Find("Dismiss tasks"); !found {
		t.Fatal("expected Dismiss tasks button in expanded stopped header")
	}
	headerRect, ok := tt.Find("Tasks 2/5 stopped")
	if !ok {
		t.Fatalf("missing expanded stopped header 'Tasks 2/5 stopped', texts=%v", tt.Texts())
	}
	inProgRect, ok := tt.Find("Implement error recovery")
	if !ok {
		t.Fatal("missing in_progress step in expanded stopped tray")
	}
	headerIconRect := myui.Rect{X: headerRect.X, Y: headerRect.Y, W: 16, H: headerRect.H}
	stepIconRect := myui.Rect{X: headerRect.X, Y: inProgRect.Y, W: 16, H: inProgRect.H}
	if n := countSpinnerBluePixels(tt.Image(), headerIconRect); n != 0 {
		t.Fatalf("expected zero spinner pixels in stopped header, got %d", n)
	}
	if n := countSpinnerBluePixels(tt.Image(), stepIconRect); n != 0 {
		t.Fatalf("expected zero spinner pixels in stopped step row, got %d", n)
	}
	// Verify the in_progress row no longer has colSurfaceSubtle (#f4f4f5) background fill in light mode:
	// sample an empty background strip near the right end of the Grow(1) text box, well past the label.
	rowBgSample := myui.Rect{X: inProgRect.X + inProgRect.W - 44, Y: inProgRect.Y + 2, W: 24, H: inProgRect.H - 4}
	if n := countNonWhitePixels(tt.Image(), rowBgSample); n != 0 {
		t.Fatalf("expected no active row background highlight on stopped in_progress row, got %d non-white px", n)
	}
	savePlanTrayShot(t, tt, "plan_tray_stopped_light.png")
	app.themeMode.Set(ThemeDark)
	settleFrames(tt)
	savePlanTrayShot(t, tt, "plan_tray_stopped_dark.png")
	app.themeMode.Set(ThemeLight)
	settleFrames(tt)

	// Verify Chinese localization for stopped suffix.
	app.lang.Set(LangZH)
	settleFrames(tt)
	if !tt.HasText("2/5 已停止") {
		t.Fatalf("expected localized stopped counter '2/5 已停止', texts=%v", tt.Texts())
	}
	app.lang.Set(LangEN)
	settleFrames(tt)

	// 4. Transition from SessionRunning -> SessionError auto-collapses; re-expanding shows
	// "2/5 failed", danger-colored icStatusFailed icon, zero blue spinner, and Dismiss tasks.
	sess = app.activeSess.Peek()
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "turn-err-test"
	app.setActiveSession(sess)
	settleFrames(tt)
	if !tt.HasText("Implement error recovery") {
		t.Fatal("expected tray to stay expanded when transitioning back to running")
	}

	sess = app.activeSess.Peek()
	sess.State = client.SessionError
	sess.ActiveTurnID = ""
	app.setActiveSession(sess)
	settleFrames(tt)
	if tt.HasText("Implement error recovery") {
		t.Fatal("expected expanded plan tray to auto-collapse when running session errors")
	}
	if err := tt.Click("Tasks 2/5"); err != nil {
		t.Fatalf("re-expand errored plan tray: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText("2/5 failed") {
		t.Fatalf("expected failed counter '2/5 failed', texts=%v", tt.Texts())
	}
	errHeaderRect, ok := tt.Find("Tasks 2/5 failed")
	if !ok {
		t.Fatalf("missing expanded failed header 'Tasks 2/5 failed', texts=%v", tt.Texts())
	}
	errInProgRect, ok := tt.Find("Implement error recovery")
	if !ok {
		t.Fatal("missing in_progress step in expanded errored tray")
	}
	errHeaderIconRect := myui.Rect{X: errHeaderRect.X, Y: errHeaderRect.Y, W: 16, H: errHeaderRect.H}
	errStepIconRect := myui.Rect{X: errHeaderRect.X, Y: errInProgRect.Y, W: 16, H: errInProgRect.H}
	if n := countSpinnerBluePixels(tt.Image(), errHeaderIconRect); n != 0 {
		t.Fatalf("expected zero spinner pixels in errored header, got %d", n)
	}
	if n := countDangerRedPixels(tt.Image(), errHeaderIconRect); n == 0 {
		t.Fatal("expected danger-colored failed icon in errored plan header")
	}
	if n := countDangerRedPixels(tt.Image(), errStepIconRect); n == 0 {
		t.Fatal("expected danger-colored failed icon in errored in_progress step row")
	}
	savePlanTrayShot(t, tt, "plan_tray_failed_light.png")

	app.lang.Set(LangZH)
	settleFrames(tt)
	if !tt.HasText("2/5 已失败") {
		t.Fatalf("expected localized failed counter '2/5 已失败', texts=%v", tt.Texts())
	}
	app.lang.Set(LangEN)
	settleFrames(tt)

	// 5. Clicking Dismiss tasks on an unfinished stopped/errored plan immediately hides the tray.
	if err := tt.Click("Dismiss tasks"); err != nil {
		t.Fatalf("click Dismiss tasks on unfinished errored plan: %v", err)
	}
	settleFrames(tt)
	if tt.HasText("Tasks") {
		t.Fatal("expected unfinished errored plan tray to hide immediately after clicking Dismiss tasks")
	}

	// 5b. Re-entering an active turn (running -> waiting_approval) with the same plan signature
	// must stay visible and NOT flicker/hide at the approval boundary.
	sess = app.activeSess.Peek()
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "turn-retry-approval"
	app.setActiveSession(sess)
	settleFrames(tt)
	if _, ok := tt.Find("Tasks 2/5"); !ok {
		t.Fatalf("expected dismissed plan to re-show while running, texts=%v", tt.Texts())
	}
	sess = app.activeSess.Peek()
	sess.State = client.SessionWaitingApproval
	app.setActiveSession(sess)
	settleFrames(tt)
	if _, ok := tt.Find("Tasks 2/5"); !ok {
		t.Fatalf("expected plan tray to remain visible when entering waiting_approval, texts=%v", tt.Texts())
	}
	if _, found := tt.Find("Dismiss tasks"); found {
		t.Fatal("expected Dismiss tasks to stay hidden during waiting_approval")
	}

	// 6. Sending a fresh plan with a different signature cleanly re-shows the tray.
	sess = app.activeSess.Peek()
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "turn-fresh"
	sess.Plan = &protocol.Plan{
		Steps: []protocol.PlanStep{
			{Step: "Start fresh checklist", Status: protocol.PlanStepInProgress},
		},
	}
	app.setActiveSession(sess)
	settleFrames(tt)
	if _, ok := tt.Find("Tasks 0/1"); !ok {
		t.Fatalf("expected fresh plan signature to re-show collapsed pill 'Tasks 0/1', texts=%v", tt.Texts())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestPlanTrayDismissSharedAcrossSplitPanes(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	hostID := mock.Hosts()[0].ID
	sessions := mock.Sessions(hostID, "")
	if len(sessions) == 0 {
		t.Fatalf("expected at least 1 mock session on %q", hostID)
	}
	key := sessions[0].Key()

	app := NewApp(mock, Options{Lang: LangEN, Theme: ThemeLight})
	tt := newUITester(t, app.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	app.selectSession(key, false)
	waitForUI(t, tt, 2*time.Second, "primary session mounted", func() bool {
		return app.activeKey.Peek() == key
	})

	// Open the same session in a split pane.
	if !app.openSessionInSplit(key, client.SplitRow) {
		t.Fatal("openSessionInSplit returned false")
	}
	waitForUI(t, tt, 2*time.Second, "split pane ready", func() bool {
		for _, rt := range app.splitPanes {
			if rt.ready.Peek() && rt.app.activeKey.Peek() == key {
				return true
			}
		}
		return false
	})
	var paneApp *App
	for _, rt := range app.splitPanes {
		if rt.app.activeKey.Peek() == key {
			paneApp = rt.app
			break
		}
	}
	if paneApp == nil {
		t.Fatal("expected split pane app bound to same session key")
	}

	// Mount an identical stopped unfinished plan in both panes.
	stoppedPlan := &protocol.Plan{
		Steps: []protocol.PlanStep{
			{Step: "Audit parser", Status: protocol.PlanStepCompleted},
			{Step: "Patch handler", Status: protocol.PlanStepInProgress},
			{Step: "Add regression tests", Status: protocol.PlanStepPending},
		},
	}
	for _, target := range []*App{app, paneApp} {
		s := target.activeSess.Peek()
		s.State = client.SessionIdle
		s.ActiveTurnID = ""
		s.Plan = stoppedPlan.Clone()
		target.setActiveSession(s)
	}
	settleFrames(tt)

	if !app.activePlanVisible(app.activeSess.Peek()) || !paneApp.activePlanVisible(paneApp.activeSess.Peek()) {
		t.Fatal("expected stopped plan to be visible in both panes before dismissal")
	}
	if _, ok := tt.Find("Tasks 1/3"); !ok {
		t.Fatalf("expected collapsed plan pill 'Tasks 1/3' in split view, texts=%v", tt.Texts())
	}

	// Dismissing the plan in the split pane immediately hides it in the primary pane as well.
	paneApp.dismissPlan(key, paneApp.activeSess.Peek().Plan)
	settleFrames(tt)

	if app.activePlanVisible(app.activeSess.Peek()) {
		t.Fatal("expected primary pane to hide plan after split pane dismissed it")
	}
	if paneApp.activePlanVisible(paneApp.activeSess.Peek()) {
		t.Fatal("expected split pane to hide plan after dismissing it")
	}
	if tt.HasText("Tasks") {
		t.Fatalf("expected plan tray to be hidden across all split panes, texts=%v", tt.Texts())
	}

	// A fresh plan with a new signature re-appears in both panes.
	freshPlan := &protocol.Plan{
		Steps: []protocol.PlanStep{
			{Step: "New task", Status: protocol.PlanStepInProgress},
		},
	}
	for _, target := range []*App{app, paneApp} {
		s := target.activeSess.Peek()
		s.State = client.SessionRunning
		s.Plan = freshPlan.Clone()
		target.setActiveSession(s)
	}
	settleFrames(tt)
	if !app.activePlanVisible(app.activeSess.Peek()) || !paneApp.activePlanVisible(paneApp.activeSess.Peek()) {
		t.Fatal("expected fresh plan signature to re-appear in both panes")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}
