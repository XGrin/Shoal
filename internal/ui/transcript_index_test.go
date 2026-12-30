package ui

import (
	"fmt"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
)

func rowIDs(rows []*transcriptRow) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.id
	}
	return out
}

func snapshotGroups(a *App) (act map[string][]string, del map[string][]string) {
	act = make(map[string][]string, len(a.activityGroups))
	for k, g := range a.activityGroups {
		act[k] = rowIDs(g.members.Peek())
	}
	del = make(map[string][]string, len(a.delegationGroups))
	for k, g := range a.delegationGroups {
		del[k] = rowIDs(g.members.Peek())
	}
	return act, del
}

func assertTranscriptParity(t *testing.T, inc, full *App) {
	t.Helper()
	gotDisplay := rowIDs(myui.Untrack(inc.displayRows))
	wantDisplay := rowIDs(myui.Untrack(full.displayRows))
	if !slices.Equal(gotDisplay, wantDisplay) {
		t.Fatalf("displayRows mismatch:\n got: %v\nwant: %v", gotDisplay, wantDisplay)
	}
	gotAct, gotDel := snapshotGroups(inc)
	wantAct, wantDel := snapshotGroups(full)
	if len(gotAct) != len(wantAct) {
		t.Fatalf("activityGroups len mismatch: got %v, want %v", gotAct, wantAct)
	}
	for k, wantMembers := range wantAct {
		if !slices.Equal(gotAct[k], wantMembers) {
			t.Fatalf("activityGroup %q members mismatch: got %v, want %v", k, gotAct[k], wantMembers)
		}
	}
	if len(gotDel) != len(wantDel) {
		t.Fatalf("delegationGroups len mismatch: got %v, want %v", gotDel, wantDel)
	}
	for k, wantMembers := range wantDel {
		if !slices.Equal(gotDel[k], wantMembers) {
			t.Fatalf("delegationGroup %q members mismatch: got %v, want %v", k, gotDel[k], wantMembers)
		}
	}
	if len(inc.transcriptIndex.turns) != len(full.transcriptIndex.turns) {
		t.Fatalf("transcriptIndex turns len mismatch: got %d, want %d", len(inc.transcriptIndex.turns), len(full.transcriptIndex.turns))
	}
	for turnID, wantEntry := range full.transcriptIndex.turns {
		gotEntry := inc.transcriptIndex.turns[turnID]
		if gotEntry == nil {
			t.Fatalf("missing turnIndexEntry for %q", turnID)
		}
		var gotLA, wantLA, gotLTN, wantLTN string
		if gotEntry.lastAssistant != nil {
			gotLA = gotEntry.lastAssistant.id
		}
		if wantEntry.lastAssistant != nil {
			wantLA = wantEntry.lastAssistant.id
		}
		if gotEntry.lastTerminalNotice != nil {
			gotLTN = gotEntry.lastTerminalNotice.id
		}
		if wantEntry.lastTerminalNotice != nil {
			wantLTN = wantEntry.lastTerminalNotice.id
		}
		if gotLA != wantLA || gotLTN != wantLTN || gotEntry.hasAssistant != wantEntry.hasAssistant {
			t.Fatalf("turn %q index mismatch: got (la=%q, ltn=%q, hasA=%v), want (la=%q, ltn=%q, hasA=%v)",
				turnID, gotLA, gotLTN, gotEntry.hasAssistant, wantLA, wantLTN, wantEntry.hasAssistant)
		}
		if !slices.Equal(rowIDs(gotEntry.assistantRows), rowIDs(wantEntry.assistantRows)) {
			t.Fatalf("turn %q assistantRows mismatch: got %v, want %v", turnID, rowIDs(gotEntry.assistantRows), rowIDs(wantEntry.assistantRows))
		}
		if !slices.Equal(rowIDs(gotEntry.activityRows), rowIDs(wantEntry.activityRows)) {
			t.Fatalf("turn %q activityRows mismatch: got %v, want %v", turnID, rowIDs(gotEntry.activityRows), rowIDs(wantEntry.activityRows))
		}
		if !slices.Equal(rowIDs(gotEntry.phaseRows), rowIDs(wantEntry.phaseRows)) {
			t.Fatalf("turn %q phaseRows mismatch: got %v, want %v", turnID, rowIDs(gotEntry.phaseRows), rowIDs(wantEntry.phaseRows))
		}
	}
	if !slices.Equal(rowIDs(inc.transcriptIndex.approvals), rowIDs(full.transcriptIndex.approvals)) {
		t.Fatalf("approvals index mismatch: got %v, want %v", rowIDs(inc.transcriptIndex.approvals), rowIDs(full.transcriptIndex.approvals))
	}
}

func TestAppendTranscriptRowParity(t *testing.T) {
	now := time.Now()
	items := []client.Item{
		// Legacy rows with empty turnID
		{ID: "leg-t1", Kind: client.ItemThinking, Markdown: "legacy thought 1", CreatedAt: now},
		{ID: "leg-t2", Kind: client.ItemToolCall, Tool: &client.ToolCall{Name: "Read", Status: client.ToolDone}, CreatedAt: now},
		{ID: "leg-asst", Kind: client.ItemAssistantMessage, Markdown: "legacy reply", CreatedAt: now},
		{ID: "leg-t3", Kind: client.ItemThinking, Markdown: "legacy thought 2", CreatedAt: now},
		{ID: "leg-del1", Kind: client.ItemStatusNotice, Notice: &client.StatusNotice{Title: "Subagent 1", ChildSessionID: "child-leg-1"}, CreatedAt: now},
		{ID: "leg-del2", Kind: client.ItemStatusNotice, Notice: &client.StatusNotice{Title: "Subagent 2", ChildSessionID: "child-leg-2"}, CreatedAt: now},

		// Turn 1: activity -> intermediate assistant -> more activity -> delegation -> post-delegation activity
		{ID: "t1-user", TurnID: "t1", Kind: client.ItemUserMessage, Markdown: "do work", CreatedAt: now},
		{ID: "t1-think1", TurnID: "t1", Kind: client.ItemThinking, Markdown: "step 1", CreatedAt: now},
		{ID: "t1-asst1", TurnID: "t1", Kind: client.ItemAssistantMessage, Markdown: "intermediate", CreatedAt: now},
		{ID: "t1-tool1", TurnID: "t1", Kind: client.ItemToolCall, Tool: &client.ToolCall{Name: "Edit", FilePath: "a.go", Status: client.ToolDone}, CreatedAt: now},
		{ID: "t1-deleg-call", TurnID: "t1", Kind: client.ItemToolCall, Tool: &client.ToolCall{Name: "shoal_subagents_start", Status: client.ToolDone}, CreatedAt: now},
		{ID: "t1-del1", TurnID: "t1", Kind: client.ItemStatusNotice, Notice: &client.StatusNotice{Title: "Child A", ChildSessionID: "child-a"}, CreatedAt: now},
		{ID: "t1-del2", TurnID: "t1", Kind: client.ItemStatusNotice, Notice: &client.StatusNotice{Title: "Child B", ChildSessionID: "child-b"}, CreatedAt: now},
		// Completed delegation call arriving AFTER delegation notice
		{ID: "t1-deleg-call2", TurnID: "t1", Kind: client.ItemToolCall, Tool: &client.ToolCall{Name: "Delegation", Status: client.ToolDone}, CreatedAt: now},
		{ID: "t1-think2", TurnID: "t1", Kind: client.ItemThinking, Markdown: "after delegation", CreatedAt: now},
		{ID: "t1-asst2", TurnID: "t1", Kind: client.ItemAssistantMessage, Markdown: "final reply", CreatedAt: now},

		// Turn 2: approvals (approved hidden, denied visible, pending visible) and terminal notice
		{ID: "t2-user", TurnID: "t2", Kind: client.ItemUserMessage, Markdown: "run cmd", CreatedAt: now},
		{ID: "t2-ap-approved", TurnID: "t2", Kind: client.ItemApproval, Approval: &client.Approval{ID: "ap1", Command: "ls", Decision: client.ApprovalApproved}, CreatedAt: now},
		{ID: "t2-ap-denied", TurnID: "t2", Kind: client.ItemApproval, Approval: &client.Approval{ID: "ap2", Command: "rm", Decision: client.ApprovalDenied}, CreatedAt: now},
		{ID: "t2-ap-pending", TurnID: "t2", Kind: client.ItemApproval, Approval: &client.Approval{ID: "ap3", Command: "make", Decision: client.ApprovalPending}, CreatedAt: now},
		{ID: "t2-switch", TurnID: "t2", Kind: client.ItemStatusNotice, Notice: &client.StatusNotice{FromProvider: client.ProviderClaude, ToProvider: client.ProviderCodex}, CreatedAt: now},
		{ID: "t2-err", TurnID: "t2", Kind: client.ItemStatusNotice, Notice: &client.StatusNotice{Title: "Cancelled", IsError: true}, CreatedAt: now},
	}

	inc := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN})
	full := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN})
	sess := client.Session{ID: "s1", HostID: "h1", State: client.SessionRunning, ActiveTurnID: "t2"}
	inc.setActiveSession(sess)
	full.setActiveSession(sess)
	inc.setTranscriptRows(nil)
	full.setTranscriptRows(nil)

	var fullRows []*transcriptRow
	for i, it := range items {
		inc.appendTranscriptRow(newTranscriptRow(it))
		fullRows = append(fullRows, newTranscriptRow(it))
		full.setTranscriptRows(fullRows)
		t.Run(fmt.Sprintf("step_%02d_%s", i, it.ID), func(t *testing.T) {
			assertTranscriptParity(t, inc, full)
		})
	}

	// Verify loadEarlier prepend followed by incremental append maintains parity.
	earlier := []client.Item{
		{ID: "early-1", Kind: client.ItemThinking, Markdown: "earlier thought", CreatedAt: now.Add(-time.Minute)},
	}
	inc.prependEarlierItems(earlier, false)
	full.prependEarlierItems(earlier, false)
	extra := client.Item{ID: "t2-think-after-prepend", TurnID: "t2", Kind: client.ItemThinking, Markdown: "post prepend", CreatedAt: now}
	inc.appendTranscriptRow(newTranscriptRow(extra))
	full.setTranscriptRows(append(full.rows.Peek(), newTranscriptRow(extra)))
	assertTranscriptParity(t, inc, full)
}

func TestTranscriptIndexLookupsParity(t *testing.T) {
	now := time.Now()
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN})
	key := app.activeKey.Peek()
	app.setTranscriptRows(nil)

	t1Start := now.Add(-2 * time.Minute)
	t1End := now.Add(-1 * time.Minute)
	t2Start := now.Add(-45 * time.Second)
	t2End := now.Add(-30 * time.Second)

	sess := app.activeSess.Peek()
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "t3"
	sess.TurnTimings = map[string]client.TurnTiming{
		"t1": {State: protocol.TurnCompleted, CreatedAt: t1Start, CompletedAt: t1End},
		"t2": {State: protocol.TurnCancelled, CreatedAt: t2Start, CompletedAt: t2End},
		"t3": {State: protocol.TurnRunning, CreatedAt: now},
	}
	app.setActiveSession(sess)

	add := func(it client.Item) *transcriptRow {
		r := newTranscriptRow(it)
		app.rowByID[r.id] = r
		app.appendTranscriptRow(r)
		return r
	}

	// Turn 1: two assistant messages -> only the second gets turnTimingForRow.
	t1a1 := add(client.Item{ID: "t1-a1", TurnID: "t1", Kind: client.ItemAssistantMessage, Markdown: "first", CreatedAt: t1Start})
	t1a2 := add(client.Item{ID: "t1-a2", TurnID: "t1", Kind: client.ItemAssistantMessage, Markdown: "second", CreatedAt: t1End})

	// Turn 2: no assistant messages, provider switch + two terminal notices -> only second notice gets turnTimingForRow.
	t2sw := add(client.Item{ID: "t2-sw", TurnID: "t2", Kind: client.ItemStatusNotice, Notice: &client.StatusNotice{FromProvider: client.ProviderClaude, ToProvider: client.ProviderCodex}})
	t2n1 := add(client.Item{ID: "t2-n1", TurnID: "t2", Kind: client.ItemStatusNotice, Notice: &client.StatusNotice{Title: "First notice"}})
	t2n2 := add(client.Item{ID: "t2-n2", TurnID: "t2", Kind: client.ItemStatusNotice, Notice: &client.StatusNotice{Title: "Cancelled", IsError: true}})

	// Turn 3 (active): running command + streaming assistant + pending approval.
	t3tool := add(client.Item{ID: "t3-cmd", TurnID: "t3", Kind: client.ItemToolCall, Tool: &client.ToolCall{Name: "Bash", Command: "go test", Status: client.ToolRunning}})
	t3asst := add(client.Item{ID: "t3-a1", TurnID: "t3", Kind: client.ItemAssistantMessage, Markdown: "working", Streaming: true})

	if _, ok := app.turnTimingForRow(t1a1); ok {
		t.Fatal("intermediate assistant row must not show turn timing")
	}
	if timing, ok := app.turnTimingForRow(t1a2); !ok || timing.CompletedAt != t1End {
		t.Fatalf("final assistant row timing = (%v, %v), want completedAt=%v", timing, ok, t1End)
	}
	if _, ok := app.turnTimingForRow(t2sw); ok {
		t.Fatal("provider switch notice must not show turn timing")
	}
	if _, ok := app.turnTimingForRow(t2n1); ok {
		t.Fatal("non-final terminal notice must not show turn timing")
	}
	if timing, ok := app.turnTimingForRow(t2n2); !ok || timing.CompletedAt != t2End {
		t.Fatalf("final terminal notice timing = (%v, %v), want completedAt=%v", timing, ok, t2End)
	}
	if _, ok := app.turnTimingForRow(t3asst); ok {
		t.Fatal("active turn row must not show turn timing")
	}

	if got := app.activeTurnPhase(); got.kind != phaseRunningCommands || got.count != 1 {
		t.Fatalf("activeTurnPhase with running command = %+v, want phaseRunningCommands(1)", got)
	}
	t3tool.tool.Set(client.ToolCall{Name: "Bash", Command: "go test", Status: client.ToolDone})
	if got := app.activeTurnPhase(); got.kind != phaseReplying {
		t.Fatalf("activeTurnPhase after command done = %+v, want phaseReplying", got)
	}
	t3asst.done.Set(true)
	if got := app.activeTurnPhase(); got.kind != phaseThinking {
		t.Fatalf("activeTurnPhase after assistant done = %+v, want phaseThinking", got)
	}

	ap := add(client.Item{ID: "t3-ap", TurnID: "t3", Kind: client.ItemApproval, Approval: &client.Approval{ID: "ap-1", Command: "rm -rf", Decision: client.ApprovalPending}})
	if app.pendingApproval() != ap || app.pendingApprovalPeek() != ap {
		t.Fatal("pendingApproval did not return newly appended pending approval")
	}
	if got := app.activeTurnPhase(); got.kind != phaseWaitingApproval {
		t.Fatalf("activeTurnPhase with pending approval = %+v, want phaseWaitingApproval", got)
	}
	app.applyEvent(client.Event{
		Kind:      client.EventApprovalUpdate,
		HostID:    key.HostID,
		SessionID: key.SessionID,
		ItemID:    ap.id,
		Item:      &client.Item{ID: ap.id, Approval: &client.Approval{ID: "ap-1", Decision: client.ApprovalApproved}},
	})
	if app.pendingApproval() != nil || app.pendingApprovalPeek() != nil {
		t.Fatal("approved item must clear pendingApproval")
	}
}

func TestSyncRisenContentHeightZeroAllocs(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	app := NewApp(mc, Options{Theme: ThemeLight, Lang: LangEN})
	longKey := client.SessionKey{HostID: "local-mac", SessionID: "sess-long-history"}
	app.selectSession(longKey, false)

	sess := app.activeSess.Peek()
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "rise-turn"
	app.setActiveSession(sess)

	prompt := newTranscriptRow(client.Item{ID: "rise-prompt", TurnID: "rise-turn", Kind: client.ItemUserMessage, Markdown: "hello"})
	prompt.measuredH = 54
	thought := newTranscriptRow(client.Item{ID: "rise-thought", TurnID: "rise-turn", Kind: client.ItemThinking, Markdown: "thinking"})
	thought.measuredH = 32
	reply := newTranscriptRow(client.Item{ID: "rise-reply", TurnID: "rise-turn", Kind: client.ItemAssistantMessage, Markdown: "streaming...", Streaming: true})
	reply.measuredH = 68
	app.pendingThinkRow.measuredH = 26

	app.appendTranscriptRow(prompt)
	app.appendTranscriptRow(thought)
	app.appendTranscriptRow(reply)
	thought.group.header.measuredH = 28

	app.risenPromptID.Set(prompt.id)
	app.syncRisenContentHeight()

	wantH := float32(54 + 28 + 32 + 68 + 26)
	if got := app.risenContentH.Peek(); got != wantH {
		t.Fatalf("risenContentH = %v, want %v", got, wantH)
	}

	// Simulate streaming line wraps on the reply row: must allocate zero slices.
	allocs := testing.AllocsPerRun(50, func() {
		reply.measuredH += 18
		app.syncRisenContentHeight()
	})
	if allocs != 0 {
		t.Fatalf("syncRisenContentHeight allocated %.1f times per call on 1,000-item history, want 0", allocs)
	}
}

func TestStreamingAppendDoesNotRescanHistory(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	app := NewApp(mc, Options{Theme: ThemeLight, Lang: LangEN})
	longKey := client.SessionKey{HostID: "local-mac", SessionID: "sess-long-history"}
	app.selectSession(longKey, false)

	// Add an older activity group and verify appending new items preserves it without regrouping.
	oldThought := newTranscriptRow(client.Item{ID: "old-act", TurnID: "lt-999", Kind: client.ItemThinking, Markdown: "old"})
	app.rowByID[oldThought.id] = oldThought
	app.setTranscriptRows(append(app.rows.Peek(), oldThought))
	oldGroup := oldThought.group
	if oldGroup == nil {
		t.Fatal("expected old activity group")
	}

	sess := app.activeSess.Peek()
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "live-turn"
	app.setActiveSession(sess)

	for i := range 5 {
		it := client.Item{
			ID:        fmt.Sprintf("live-%d", i),
			SessionID: longKey.SessionID,
			TurnID:    "live-turn",
			Kind:      client.ItemThinking,
			Markdown:  "thinking",
			Streaming: true,
		}
		app.applyEvent(client.Event{
			Kind:      client.EventItemAdded,
			HostID:    longKey.HostID,
			SessionID: longKey.SessionID,
			Seq:       app.activeSeq + 1,
			Item:      &it,
		})
	}
	if oldThought.group != oldGroup || app.activityGroups["activity-turn:lt-999"] != oldGroup {
		t.Fatal("EventItemAdded rebuilt or replaced an unrelated historical activity group")
	}

	// Verify indexed helpers allocate 0 times even on a 1,000+ item session.
	lastHist := app.rowByID["long-1000"]
	if lastHist == nil {
		t.Fatal("missing long-1000 row")
	}
	if allocs := testing.AllocsPerRun(50, func() {
		_, _ = app.turnTimingForRow(lastHist)
		_ = app.pendingApproval()
		_ = app.activeTurnPhase()
	}); allocs != 0 {
		t.Fatalf("indexed helpers allocated %.1f times per call on 1,000-item history, want 0", allocs)
	}

	// Verify EventItemAdded + Flush allocation count does not grow linearly with history length.
	measureAppendAllocs := func(historyCount int) float64 {
		a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Theme: ThemeLight, Lang: LangEN})
		k := a.activeKey.Peek()
		hist := make([]*transcriptRow, 0, historyCount+16)
		byID := make(map[string]*transcriptRow, historyCount+16)
		now := time.Now()
		for i := range historyCount {
			kind := client.ItemUserMessage
			turn := fmt.Sprintf("h-%d", i/2)
			if i%2 == 1 {
				kind = client.ItemAssistantMessage
			}
			r := newTranscriptRow(client.Item{
				ID:        fmt.Sprintf("hist-%d", i),
				TurnID:    turn,
				Kind:      kind,
				Markdown:  "history",
				CreatedAt: now,
			})
			hist = append(hist, r)
			byID[r.id] = r
		}
		a.rowByID = byID
		a.setTranscriptRows(hist)
		s := a.activeSess.Peek()
		s.State = client.SessionRunning
		s.ActiveTurnID = "scale-turn"
		a.setActiveSession(s)

		tt := newUITester(t, a.View, 1040, 620)
		defer tt.Close()
		tt.Frame()
		if a.listEl != nil && a.listEl.Valid() {
			a.listEl.ScrollToEnd()
			tt.Frame()
		}

		seq := a.activeSeq
		var idx int
		return testing.AllocsPerRun(10, func() {
			idx++
			seq++
			it := client.Item{
				ID:        fmt.Sprintf("scale-%d", idx),
				SessionID: k.SessionID,
				TurnID:    "scale-turn",
				Kind:      client.ItemThinking,
				Markdown:  "thinking",
				Streaming: true,
				CreatedAt: now,
			}
			a.applyEvent(client.Event{
				Kind:      client.EventItemAdded,
				HostID:    k.HostID,
				SessionID: k.SessionID,
				Seq:       seq,
				Item:      &it,
			})
			myui.Flush()
		})
	}
	smallAllocs := measureAppendAllocs(100)
	largeAllocs := measureAppendAllocs(2000)
	if largeAllocs > smallAllocs*1.5+10 {
		t.Fatalf("EventItemAdded allocs grew with history size: 100 items = %.1f allocs, 2000 items = %.1f allocs", smallAllocs, largeAllocs)
	}
}

func BenchmarkLongTranscript10StreamingItems(b *testing.B) {
	mc := client.NewMockClient(client.MockOptions{})
	app := NewApp(mc, Options{Theme: ThemeLight, Lang: LangEN})
	longKey := client.SessionKey{HostID: "local-mac", SessionID: "sess-long-history"}
	app.selectSession(longKey, false)

	tt := newUITester(b, app.View, 1180, 760)
	defer tt.Close()
	tt.Frame()
	if app.listEl != nil && app.listEl.Valid() {
		app.listEl.ScrollToEnd()
		tt.Frame()
	}

	baseRows := app.rows.Peek()
	baseByID := make(map[string]*transcriptRow, len(baseRows))
	for _, r := range baseRows {
		baseByID[r.id] = r
	}
	baseSess := app.activeSess.Peek()
	baseSeq := app.activeSeq

	b.ReportAllocs()
	b.ResetTimer()

	for n := range b.N {
		b.StopTimer()
		restored := make([]*transcriptRow, len(baseRows), len(baseRows)+16)
		copy(restored, baseRows)
		restoredByID := make(map[string]*transcriptRow, len(baseByID)+16)
		for k, v := range baseByID {
			restoredByID[k] = v
		}
		app.rowByID = restoredByID
		app.setTranscriptRows(restored)
		turnID := fmt.Sprintf("bench-turn-%d", n)
		running := baseSess
		running.State = client.SessionRunning
		running.ActiveTurnID = turnID
		app.applyEvent(client.Event{
			Kind:      client.EventSessionUpdated,
			HostID:    longKey.HostID,
			SessionID: longKey.SessionID,
			Session:   &running,
		})
		app.activeSeq = baseSeq
		tt.Frame()

		now := time.Now()
		items := [10]client.Item{
			{ID: fmt.Sprintf("b%d-0", n), SessionID: longKey.SessionID, TurnID: turnID, Kind: client.ItemUserMessage, Markdown: "Stream 10 items in a long session", CreatedAt: now},
			{ID: fmt.Sprintf("b%d-1", n), SessionID: longKey.SessionID, TurnID: turnID, Kind: client.ItemThinking, Markdown: "Inspecting workspace state", Streaming: true, CreatedAt: now},
			{ID: fmt.Sprintf("b%d-2", n), SessionID: longKey.SessionID, TurnID: turnID, Kind: client.ItemToolCall, Tool: &client.ToolCall{Name: "Read", Category: "read", FilePath: "internal/ui/transcript_state.go", Status: client.ToolRunning}, CreatedAt: now},
			{ID: fmt.Sprintf("b%d-3", n), SessionID: longKey.SessionID, TurnID: turnID, Kind: client.ItemToolCall, Tool: &client.ToolCall{Name: "Grep", Category: "search", Status: client.ToolDone}, CreatedAt: now},
			{ID: fmt.Sprintf("b%d-4", n), SessionID: longKey.SessionID, TurnID: turnID, Kind: client.ItemThinking, Markdown: "Drafting incremental update", Streaming: false, DurationMS: 1200, CreatedAt: now},
			{ID: fmt.Sprintf("b%d-5", n), SessionID: longKey.SessionID, TurnID: turnID, Kind: client.ItemToolCall, Tool: &client.ToolCall{Name: "Edit", Category: "edit", FilePath: "internal/ui/transcript_state.go", Status: client.ToolDone}, CreatedAt: now},
			{ID: fmt.Sprintf("b%d-6", n), SessionID: longKey.SessionID, TurnID: turnID, Kind: client.ItemToolCall, Tool: &client.ToolCall{Name: "Bash", Category: "execute", Command: "go test ./internal/ui", Status: client.ToolRunning}, CreatedAt: now},
			{ID: fmt.Sprintf("b%d-7", n), SessionID: longKey.SessionID, TurnID: turnID, Kind: client.ItemThinking, Markdown: "Verifying test results", Streaming: false, DurationMS: 800, CreatedAt: now},
			{ID: fmt.Sprintf("b%d-8", n), SessionID: longKey.SessionID, TurnID: turnID, Kind: client.ItemAssistantMessage, Markdown: "Streaming partial response...", Streaming: true, CreatedAt: now},
			{ID: fmt.Sprintf("b%d-9", n), SessionID: longKey.SessionID, TurnID: turnID, Kind: client.ItemAssistantMessage, Markdown: "Completed incremental transcript update.", Streaming: false, CreatedAt: now},
		}

		b.StartTimer()
		for i := range items {
			it := items[i]
			app.applyEvent(client.Event{
				Kind:      client.EventItemAdded,
				HostID:    longKey.HostID,
				SessionID: longKey.SessionID,
				Seq:       baseSeq + int64(i+1),
				Item:      &it,
			})
			myui.Flush()
		}
	}
}

func assertDisplayMatchesFreshRebuild(t *testing.T, app *App, label string) {
	t.Helper()
	got := rowIDs(myui.Untrack(app.displayRows))

	// Build a clean reference projection by forcing a full rebuild on a fresh App
	// with the same rows, session, prefs, group disclosure states, and rise flags.
	ref := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN})
	ref.updateAppPrefs(func(p *client.AppPrefs) {
		p.AutoCollapseSteps = app.shellApp().appPrefs.Peek().AutoCollapseSteps
	})
	ref.setActiveSession(app.activeSess.Peek())
	ref.hasMoreItems.Set(app.hasMoreItems.Peek())
	ref.foldTailActive.Set(app.foldTailActive.Peek())
	ref.risenPromptID.Set(app.risenPromptID.Peek())

	srcRows := app.rows.Peek()
	cloned := make([]*transcriptRow, len(srcRows))
	for i, r := range srcRows {
		it := client.Item{
			ID:          r.id,
			TurnID:      r.turnID,
			Kind:        r.kind,
			Markdown:    r.text.Peek(),
			Streaming:   !r.done.Peek(),
			Attachments: r.attachments,
			CreatedAt:   r.createdAt,
		}
		if r.durationMS != nil {
			it.DurationMS = r.durationMS.Peek()
		}
		if r.tool != nil {
			tc := r.tool.Peek()
			it.Tool = &tc
		}
		if r.approval != nil {
			ap := *r.approval
			if r.decision != nil {
				ap.Decision = r.decision.Peek()
			}
			it.Approval = &ap
		}
		if r.notice != nil {
			n := r.notice.Peek()
			it.Notice = &n
		}
		cloned[i] = newTranscriptRow(it)
	}
	ref.setTranscriptRows(cloned)
	for k, g := range app.activityGroups {
		if rg := ref.activityGroups[k]; rg != nil {
			rg.choice.Set(g.choice.Peek())
			rg.folding.Set(g.folding.Peek())
		}
	}
	want := rowIDs(myui.Untrack(ref.displayRows))
	if !slices.Equal(got, want) {
		t.Fatalf("%s: displayRows mismatch:\n got: %v\nwant: %v", label, got, want)
	}
}

func TestDisplayRowsCacheParityAcrossMutations(t *testing.T) {
	now := time.Now()
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN})
	key := app.activeKey.Peek()
	sess := app.activeSess.Peek()
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "t2"
	sess.Plan = &protocol.Plan{
		Steps: []protocol.PlanStep{{Step: "Implement cache", Status: protocol.PlanStepInProgress}},
	}
	app.setActiveSession(sess)
	app.setTranscriptRows(nil)

	seq := app.activeSeq
	emit := func(ev client.Event) {
		seq++
		ev.HostID = key.HostID
		ev.SessionID = key.SessionID
		ev.Seq = seq
		app.applyEvent(ev)
	}
	addItem := func(it client.Item) {
		it.SessionID = key.SessionID
		it.CreatedAt = now
		emit(client.Event{Kind: client.EventItemAdded, Item: &it})
	}

	// Historical turn t1 (collapsed by AutoCollapseSteps) + active turn t2.
	addItem(client.Item{ID: "t1-user", TurnID: "t1", Kind: client.ItemUserMessage, Markdown: "old prompt"})
	addItem(client.Item{ID: "t1-think", TurnID: "t1", Kind: client.ItemThinking, Markdown: "old thought"})
	addItem(client.Item{ID: "t1-asst", TurnID: "t1", Kind: client.ItemAssistantMessage, Markdown: "old reply"})
	assertDisplayMatchesFreshRebuild(t, app, "after t1")

	oldGroup := app.activityGroups["activity-turn:t1"]
	if oldGroup == nil {
		t.Fatal("expected historical activity group for t1")
	}

	// Active turn t2 with risen prompt, tools, plan update tool, delegation tool, and approval.
	addItem(client.Item{ID: "t2-user", TurnID: "t2", Kind: client.ItemUserMessage, Markdown: "new prompt"})
	app.risenPromptID.Set("t2-user")
	assertDisplayMatchesFreshRebuild(t, app, "after risen prompt")

	addItem(client.Item{ID: "t2-plan", TurnID: "t2", Kind: client.ItemToolCall, Tool: &client.ToolCall{Name: "shoal_plan_update", Status: client.ToolRunning}})
	assertDisplayMatchesFreshRebuild(t, app, "after hidden plan tool added")

	// Plan tool fails -> becomes visible under active plan!
	emit(client.Event{
		Kind:   client.EventItemCompleted,
		ItemID: "t2-plan",
		Item:   &client.Item{ID: "t2-plan", TurnID: "t2", Kind: client.ItemToolCall, Tool: &client.ToolCall{Name: "shoal_plan_update", Status: client.ToolFailed}},
	})
	assertDisplayMatchesFreshRebuild(t, app, "after plan tool failed")

	// Regular tool added and completed.
	addItem(client.Item{ID: "t2-read", TurnID: "t2", Kind: client.ItemToolCall, Tool: &client.ToolCall{Name: "Read", Status: client.ToolRunning}})
	emit(client.Event{
		Kind:   client.EventItemCompleted,
		ItemID: "t2-read",
		Item:   &client.Item{ID: "t2-read", TurnID: "t2", Kind: client.ItemToolCall, Tool: &client.ToolCall{Name: "Read", Status: client.ToolDone}},
	})
	assertDisplayMatchesFreshRebuild(t, app, "after regular tool completed")

	// Delegation tool running -> delegation notice -> delegation tool completed (targeted hide).
	addItem(client.Item{ID: "t2-deleg-tool", TurnID: "t2", Kind: client.ItemToolCall, Tool: &client.ToolCall{Name: "shoal_subagents_start", Status: client.ToolRunning}})
	addItem(client.Item{ID: "t2-deleg-notice", TurnID: "t2", Kind: client.ItemStatusNotice, Notice: &client.StatusNotice{Title: "Child", ChildSessionID: "child-1"}})
	assertDisplayMatchesFreshRebuild(t, app, "after delegation notice")

	emit(client.Event{
		Kind:   client.EventItemCompleted,
		ItemID: "t2-deleg-tool",
		Item:   &client.Item{ID: "t2-deleg-tool", TurnID: "t2", Kind: client.ItemToolCall, Tool: &client.ToolCall{Name: "shoal_subagents_start", Status: client.ToolDone}},
	})
	assertDisplayMatchesFreshRebuild(t, app, "after delegation tool completed")

	// Approval pending -> approved -> denied (targeted updates, must preserve oldGroup).
	addItem(client.Item{ID: "t2-ap", TurnID: "t2", Kind: client.ItemApproval, Approval: &client.Approval{ID: "ap1", Command: "ls", Decision: client.ApprovalPending}})
	assertDisplayMatchesFreshRebuild(t, app, "after pending approval")

	emit(client.Event{
		Kind:   client.EventApprovalUpdate,
		ItemID: "t2-ap",
		Item:   &client.Item{ID: "t2-ap", Approval: &client.Approval{ID: "ap1", Decision: client.ApprovalApproved}},
	})
	assertDisplayMatchesFreshRebuild(t, app, "after approval approved")

	emit(client.Event{
		Kind:   client.EventApprovalUpdate,
		ItemID: "t2-ap",
		Item:   &client.Item{ID: "t2-ap", Approval: &client.Approval{ID: "ap1", Decision: client.ApprovalDenied}},
	})
	assertDisplayMatchesFreshRebuild(t, app, "after approval denied")

	if app.activityGroups["activity-turn:t1"] != oldGroup {
		t.Fatal("targeted tool/approval updates rebuilt unrelated historical activity group")
	}

	// Group expand/collapse toggles and folding state transitions.
	oldGroup.choice.Set(activityExpanded)
	assertDisplayMatchesFreshRebuild(t, app, "after expanding t1")
	oldGroup.folding.Set(true)
	oldGroup.choice.Set(activityCollapsed)
	assertDisplayMatchesFreshRebuild(t, app, "while folding t1")
	oldGroup.folding.Set(false)
	assertDisplayMatchesFreshRebuild(t, app, "after folding t1 finished")

	// Plan visibility toggle.
	sess = app.activeSess.Peek()
	sess.Plan = nil
	app.setActiveSession(sess)
	assertDisplayMatchesFreshRebuild(t, app, "after clearing active plan")

	// AutoCollapseSteps toggle.
	app.updateAppPrefs(func(p *client.AppPrefs) { p.AutoCollapseSteps = false })
	assertDisplayMatchesFreshRebuild(t, app, "after AutoCollapseSteps=false")
	app.updateAppPrefs(func(p *client.AppPrefs) { p.AutoCollapseSteps = true })
	assertDisplayMatchesFreshRebuild(t, app, "after AutoCollapseSteps=true")

	// Delegation notice -> running delegation tool -> tool completed -> second delegation notice.
	// Deleting the emptied activity group must not leave groupState.lastKind stuck on runActivity.
	addItem(client.Item{ID: "t3-d1", TurnID: "t3", Kind: client.ItemStatusNotice, Notice: &client.StatusNotice{Title: "Child 1", ChildSessionID: "child-t3-1"}})
	addItem(client.Item{ID: "t3-deleg-tool", TurnID: "t3", Kind: client.ItemToolCall, Tool: &client.ToolCall{Name: "shoal_subagents_start", Status: client.ToolRunning}})
	assertDisplayMatchesFreshRebuild(t, app, "after t3 delegation tool added after notice")

	emit(client.Event{
		Kind:   client.EventItemCompleted,
		ItemID: "t3-deleg-tool",
		Item:   &client.Item{ID: "t3-deleg-tool", TurnID: "t3", Kind: client.ItemToolCall, Tool: &client.ToolCall{Name: "shoal_subagents_start", Status: client.ToolDone}},
	})
	assertDisplayMatchesFreshRebuild(t, app, "after t3 delegation tool completed")

	addItem(client.Item{ID: "t3-d2", TurnID: "t3", Kind: client.ItemStatusNotice, Notice: &client.StatusNotice{Title: "Child 2", ChildSessionID: "child-t3-2"}})
	assertDisplayMatchesFreshRebuild(t, app, "after t3 second delegation notice merged")

	// Delegation notice -> running delegation tool -> second delegation notice -> tool completed.
	// Removing the sole separating activity group must merge the two delegation segments.
	addItem(client.Item{ID: "t4-d1", TurnID: "t4", Kind: client.ItemStatusNotice, Notice: &client.StatusNotice{Title: "Child 1", ChildSessionID: "child-t4-1"}})
	addItem(client.Item{ID: "t4-deleg-tool", TurnID: "t4", Kind: client.ItemToolCall, Tool: &client.ToolCall{Name: "shoal_subagents_start", Status: client.ToolRunning}})
	addItem(client.Item{ID: "t4-d2", TurnID: "t4", Kind: client.ItemStatusNotice, Notice: &client.StatusNotice{Title: "Child 2", ChildSessionID: "child-t4-2"}})
	assertDisplayMatchesFreshRebuild(t, app, "after t4 sandwiched delegation tool")

	emit(client.Event{
		Kind:   client.EventItemCompleted,
		ItemID: "t4-deleg-tool",
		Item:   &client.Item{ID: "t4-deleg-tool", TurnID: "t4", Kind: client.ItemToolCall, Tool: &client.ToolCall{Name: "shoal_subagents_start", Status: client.ToolDone}},
	})
	assertDisplayMatchesFreshRebuild(t, app, "after t4 sandwiched delegation tool completed")
}

func TestHiddenAppendDoesNotInvalidateListAndAllocatesConstant(t *testing.T) {
	now := time.Now()
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Theme: ThemeLight, Lang: LangEN})
	key := app.activeKey.Peek()

	sess := app.activeSess.Peek()
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "t-live"
	sess.Plan = &protocol.Plan{
		Steps: []protocol.PlanStep{{Step: "Step 1", Status: protocol.PlanStepInProgress}},
	}
	app.setActiveSession(sess)
	app.setTranscriptRows([]*transcriptRow{
		newTranscriptRow(client.Item{ID: "old-u", TurnID: "t-old", Kind: client.ItemUserMessage, Markdown: "old", CreatedAt: now}),
		newTranscriptRow(client.Item{ID: "old-th1", TurnID: "t-old", Kind: client.ItemThinking, Markdown: "old thought 1", CreatedAt: now}),
		newTranscriptRow(client.Item{ID: "live-u", TurnID: "t-live", Kind: client.ItemUserMessage, Markdown: "live", CreatedAt: now}),
	})

	// Watch visibleRows with displayRowsEqual just like myui.List does.
	var listUpdates int
	var lastSeen []*transcriptRow
	app.displayCache.memoBufIdx = -1
	visibleMemo := myui.NewMemoFunc(func() []*transcriptRow {
		rows := app.displayRows()
		if app.displayCache.memoBufIdx < 0 {
			app.displayCache.memoBufIdx = app.displayCache.activeBuf
		}
		return rows
	}, func(prev, next []*transcriptRow) bool {
		if displayRowsEqual(prev, next) {
			return true
		}
		app.displayCache.memoBufIdx = app.displayCache.activeBuf
		return false
	})
	myui.Effect(func() {
		listUpdates++
		lastSeen = visibleMemo.Get()
	})
	myui.Flush()
	if listUpdates != 1 {
		t.Fatalf("initial listUpdates = %d, want 1", listUpdates)
	}
	initialRev := app.displayCacheRev.Peek()
	initialSlice := lastSeen

	// 1. Append a hidden row to an already-collapsed historical activity group.
	seq := app.activeSeq + 1
	hiddenOldThought := client.Item{
		ID:        "old-th2",
		SessionID: key.SessionID,
		TurnID:    "t-old",
		Kind:      client.ItemThinking,
		Markdown:  "hidden thought in collapsed group",
		CreatedAt: now,
	}
	app.applyEvent(client.Event{Kind: client.EventItemAdded, HostID: key.HostID, SessionID: key.SessionID, Seq: seq, Item: &hiddenOldThought})
	myui.Flush()
	if listUpdates != 1 || app.displayCacheRev.Peek() != initialRev {
		t.Fatalf("collapsed group hidden append invalidated list: updates=%d rev=%d (want 1, %d)", listUpdates, app.displayCacheRev.Peek(), initialRev)
	}

	// 2. Append a hidden plan-update tool call while live plan tray is active.
	seq++
	hiddenPlanTool := client.Item{
		ID:        "live-plan-1",
		SessionID: key.SessionID,
		TurnID:    "t-live",
		Kind:      client.ItemToolCall,
		Tool:      &client.ToolCall{Name: "shoal_plan_update", Status: client.ToolDone},
		CreatedAt: now,
	}
	app.applyEvent(client.Event{Kind: client.EventItemAdded, HostID: key.HostID, SessionID: key.SessionID, Seq: seq, Item: &hiddenPlanTool})
	myui.Flush()
	if listUpdates != 1 || app.displayCacheRev.Peek() != initialRev {
		t.Fatalf("active plan hidden tool append invalidated list: updates=%d rev=%d (want 1, %d)", listUpdates, app.displayCacheRev.Peek(), initialRev)
	}

	// 3. Unrelated session metadata update should not trigger myui.List setItems (equality check skips it).
	sess = app.activeSess.Peek()
	sess.Title = "Renamed while streaming"
	app.setActiveSession(sess)
	myui.Flush()
	if listUpdates != 1 || !displayRowsEqual(initialSlice, lastSeen) {
		t.Fatalf("unrelated session metadata update dirtied list: updates=%d", listUpdates)
	}

	// 4. Verify streaming 2000-row session allocates constant bytes/allocs independent of history size.
	// Use a fixed iteration count rather than testing.Benchmark: appending to the same live activity
	// group clones g.members on each step (O(i) per op), so differing b.N values chosen by wall-clock
	// calibration under CI load would otherwise scale B/op independently of historyCount.
	measureStreamBytes := func(historyCount int) int64 {
		const streamOps = 64
		a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Theme: ThemeLight, Lang: LangEN})
		k := a.activeKey.Peek()
		hist := make([]*transcriptRow, 0, historyCount+streamOps+32)
		byID := make(map[string]*transcriptRow, historyCount+streamOps+32)
		for i := range historyCount {
			kind := client.ItemUserMessage
			if i%2 == 1 {
				kind = client.ItemAssistantMessage
			}
			r := newTranscriptRow(client.Item{
				ID:        fmt.Sprintf("h-%d", i),
				TurnID:    fmt.Sprintf("turn-%d", i/2),
				Kind:      kind,
				Markdown:  "history",
				CreatedAt: now,
			})
			hist = append(hist, r)
			byID[r.id] = r
		}
		a.rowByID = byID
		a.setTranscriptRows(hist)
		s := a.activeSess.Peek()
		s.State = client.SessionRunning
		s.ActiveTurnID = "live-turn"
		a.setActiveSession(s)
		// Warm cache and output buffers.
		_ = myui.Untrack(a.displayRows)
		for w := range 3 {
			a.appendTranscriptRow(newTranscriptRow(client.Item{
				ID: fmt.Sprintf("warm-%d", w), TurnID: "live-turn", Kind: client.ItemThinking, Markdown: "warm", CreatedAt: now,
			}))
			_ = myui.Untrack(a.displayRows)
		}

		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		for i := range streamOps {
			it := client.Item{
				ID:        fmt.Sprintf("stream-%d", i),
				SessionID: k.SessionID,
				TurnID:    "live-turn",
				Kind:      client.ItemThinking,
				Markdown:  "thinking",
				Streaming: true,
				CreatedAt: now,
			}
			a.applyEvent(client.Event{
				Kind:      client.EventItemAdded,
				HostID:    k.HostID,
				SessionID: k.SessionID,
				Seq:       a.activeSeq + 1,
				Item:      &it,
			})
			_ = myui.Untrack(a.displayRows)
		}
		runtime.ReadMemStats(&after)
		return int64(after.TotalAlloc-before.TotalAlloc) / streamOps
	}

	smallBytes := measureStreamBytes(100)
	largeBytes := measureStreamBytes(2000)
	if largeBytes > smallBytes*2+2048 {
		t.Fatalf("streaming append bytes/op grew linearly with history size: 100 rows = %d B/op, 2000 rows = %d B/op", smallBytes, largeBytes)
	}
}
