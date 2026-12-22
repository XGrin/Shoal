package ui

import (
	"fmt"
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
