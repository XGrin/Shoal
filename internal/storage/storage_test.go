package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/XGrin/Shoal/internal/protocol"
)

func TestStorePersistenceAndCrashRecovery(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "engine.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	id1, err := st.EnsureEngineUUID()
	if err != nil || id1 == "" {
		t.Fatalf("EnsureEngineUUID: id=%q err=%v", id1, err)
	}

	ws, err := st.AddWorkspace("Shoal", "/tmp/shoal-repo", "git:main")
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := st.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderCodex,
		Model:       "gpt-5.4",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// Start turn with idempotency key.
	turnParams := protocol.TurnStartParams{
		SessionID: sess.ID,
		RequestID: "req-1",
		Input:     protocol.TurnInput{Text: "Inspect storage recovery"},
	}
	res1, _, evs, dup, err := st.StartUserTurn("client-a", turnParams)
	if err != nil || dup || len(evs) != 2 {
		t.Fatalf("StartUserTurn: res=%+v evs=%d dup=%v err=%v", res1, len(evs), dup, err)
	}
	if evs[0].Seq != 1 || evs[1].Seq != 2 {
		t.Fatalf("expected monotonic seq 1,2 got %d,%d", evs[0].Seq, evs[1].Seq)
	}

	// Same client + request_id + payload returns idempotent cached result.
	res2, _, _, dup, err := st.StartUserTurn("client-a", turnParams)
	if err != nil || !dup || res2.Turn.ID != res1.Turn.ID {
		t.Fatalf("expected idempotent replay: res=%+v dup=%v err=%v", res2, dup, err)
	}

	// Same client + request_id + DIFFERENT payload returns ErrIdempotencyConflict.
	badParams := turnParams
	badParams.Input.Text = "Different text"
	if _, _, _, _, err := st.StartUserTurn("client-a", badParams); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("expected ErrIdempotencyConflict, got %v", err)
	}

	// Second concurrent turn on same session returns ErrSessionBusy.
	if _, _, _, _, err := st.StartUserTurn("client-b", protocol.TurnStartParams{
		SessionID: sess.ID,
		RequestID: "req-2",
		Input:     protocol.TurnInput{Text: "concurrent"},
	}); !errors.Is(err, ErrSessionBusy) {
		t.Fatalf("expected ErrSessionBusy, got %v", err)
	}

	// Create pending approval and simulate unclean Engine crash (Close without finishing turn).
	ap, apEv, err := st.CreateApprovalTx(protocol.Approval{
		SessionID: sess.ID,
		TurnID:    res1.Turn.ID,
		ToolName:  "bash",
		Command:   "rm -rf /tmp/test",
		Risk:      "high",
	})
	if err != nil || apEv.Seq != 3 {
		t.Fatalf("CreateApprovalTx: ap=%+v seq=%d err=%v", ap, apEv.Seq, err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Reopen DB (simulating Engine restart) and verify UUID stability + crash recovery.
	st2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer st2.Close()

	id2, err := st2.EnsureEngineUUID()
	if err != nil || id2 != id1 {
		t.Fatalf("Engine UUID changed across restart: %q != %q (err=%v)", id2, id1, err)
	}

	recovered, err := st2.RecoverInterruptedOnStartup()
	if err != nil || recovered != 1 {
		t.Fatalf("expected 1 recovered turn, got %d (err=%v)", recovered, err)
	}

	snap, err := st2.GetSessionSnapshotWithParams(protocol.SessionGetParams{SessionID: sess.ID, ItemLimit: 50})
	if err != nil {
		t.Fatalf("GetSessionSnapshot: %v", err)
	}
	if snap.ActiveTurn != nil {
		t.Fatalf("expected no active turn after recovery, got %+v", snap.ActiveTurn)
	}
	if len(snap.PendingApprovals) != 0 {
		t.Fatalf("expected pending approvals expired after recovery, got %d", len(snap.PendingApprovals))
	}

	for _, item := range snap.Items {
		if item.ID != apEv.ItemID {
			continue
		}
		var stored protocol.Approval
		if err := json.Unmarshal(item.Payload, &stored); err != nil {
			t.Fatal(err)
		}
		if item.Status != string(protocol.ApprovalExpired) || stored.Status != protocol.ApprovalExpired || stored.ResolvedAt == nil {
			t.Fatalf("recovered approval item still actionable: status=%q approval=%+v", item.Status, stored)
		}
	}

	// Replaying original StartTurn request_id after restart must reflect actual interrupted state.
	replayed, _, _, dupAfterRestart, err := st2.StartUserTurn("client-a", turnParams)
	if err != nil || !dupAfterRestart || replayed.Turn.State != protocol.TurnInterrupted {
		t.Fatalf("expected interrupted state on post-restart idempotent replay, got turn=%+v dup=%v err=%v", replayed.Turn, dupAfterRestart, err)
	}

	// TransitionTurnTx CAS must reject overwriting a terminal turn.
	if _, err := st2.TransitionTurnTx(sess.ID, res1.Turn.ID, protocol.TurnCompleted, "", protocol.EventTurnFinished); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound when overwriting terminal turn, got %v", err)
	}

	// Attempting to resolve an expired approval must return ErrApprovalConflict.
	if _, _, _, err := st2.ResolveApprovalTx("client-a", "", sess.ID, ap.ID, true); !errors.Is(err, ErrApprovalConflict) {
		t.Fatalf("expected ErrApprovalConflict for expired approval, got %v", err)
	}

	// Verify event continuity and cursor expiration after compaction.
	allEvs, err := st2.ListEventsAfter(sess.ID, 0, 100)
	if err != nil || len(allEvs) != 5 {
		t.Fatalf("expected 5 continuous events, got %d (err=%v)", len(allEvs), err)
	}
	for i, ev := range allEvs {
		if ev.Seq != int64(i+1) {
			t.Fatalf("event %d has seq %d, expected %d", i, ev.Seq, i+1)
		}
	}

	if err := st2.compactEventsBefore(sess.ID, 3); err != nil {
		t.Fatalf("compactEventsBefore: %v", err)
	}
	if _, err := st2.ListEventsAfter(sess.ID, 2, 100); !errors.Is(err, ErrCursorExpired) {
		t.Fatalf("expected ErrCursorExpired for compacted cursor, got %v", err)
	}
	tailEvs, err := st2.ListEventsAfter(sess.ID, 3, 100)
	if err != nil || len(tailEvs) != 2 || tailEvs[0].Seq != 4 {
		t.Fatalf("expected tail events starting at seq 4, got %+v (err=%v)", tailEvs, err)
	}
}

func TestExpireTurnApprovalsUpdatesTranscript(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "engine.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ws, err := st.AddWorkspace("Repo", t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	sess, err := st.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderCodex})
	if err != nil {
		t.Fatal(err)
	}
	turn, _, _, _, err := st.StartUserTurn("c1", protocol.TurnStartParams{SessionID: sess.ID, Input: protocol.TurnInput{Text: "inspect"}})
	if err != nil {
		t.Fatal(err)
	}
	want := make(map[string]protocol.ApprovalStatus)
	for i := range 3 {
		ap, ev, err := st.CreateApprovalTx(protocol.Approval{
			SessionID: sess.ID, TurnID: turn.Turn.ID, ToolName: "bash",
			Command: fmt.Sprintf("file attachment-%d", i), Reason: "Inspect attachment", Risk: "high",
		})
		if err != nil {
			t.Fatal(err)
		}
		want[ev.ItemID] = protocol.ApprovalExpired
		if i == 0 {
			if _, _, _, err := st.ResolveApprovalTx("c1", "", sess.ID, ap.ID, true); err != nil {
				t.Fatal(err)
			}
			want[ev.ItemID] = protocol.ApprovalApproved
		}
	}
	events, err := st.ExpireTurnApprovalsTx(sess.ID, turn.Turn.ID)
	if err != nil || len(events) != 2 {
		t.Fatalf("expire: events=%+v err=%v", events, err)
	}
	if _, err := st.FinishTurnTx(sess.ID, turn.Turn.ID, protocol.TurnCancelled, "", protocol.EventTurnCancelled); err != nil {
		t.Fatal(err)
	}
	snap, err := st.GetSessionSnapshotWithParams(protocol.SessionGetParams{SessionID: sess.ID, ItemLimit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.PendingApprovals) != 0 || snap.ActiveTurn != nil {
		t.Fatalf("cancelled snapshot: %+v", snap)
	}
	for _, item := range snap.Items {
		status, ok := want[item.ID]
		if !ok {
			continue
		}
		var ap protocol.Approval
		if err := json.Unmarshal(item.Payload, &ap); err != nil {
			t.Fatal(err)
		}
		if item.Status != string(status) || ap.Status != status || ap.ResolvedAt == nil {
			t.Errorf("approval item: status=%q payload=%+v; want %s with resolution time", item.Status, ap, status)
		}
		if ap.ToolName != "bash" || ap.Command == "" || ap.Reason != "Inspect attachment" || ap.Risk != protocol.RiskDestructive {
			t.Errorf("approval details changed: %+v", ap)
		}
		delete(want, item.ID)
	}
	if len(want) != 0 {
		t.Fatalf("missing approval items: %v", want)
	}
	if events, err := st.ExpireTurnApprovalsTx(sess.ID, turn.Turn.ID); err != nil || len(events) != 0 {
		t.Fatalf("repeat expiration: events=%+v err=%v", events, err)
	}
}

func TestResolveApprovalSingleWinner(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "engine.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	ws, _ := st.AddWorkspace("Repo", "/tmp/repo", "")
	sess, _ := st.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderClaude})
	res, _, _, _, err := st.StartUserTurn("c1", protocol.TurnStartParams{
		SessionID: sess.ID,
		Input:     protocol.TurnInput{Text: "run check"},
	})
	if err != nil {
		t.Fatalf("StartUserTurn: %v", err)
	}
	ap, _, err := st.CreateApprovalTx(protocol.Approval{
		SessionID: sess.ID,
		TurnID:    res.Turn.ID,
		Command:   "go test ./...",
	})
	if err != nil {
		t.Fatalf("CreateApprovalTx: %v", err)
	}

	// RemoveWorkspace must refuse while an active turn exists.
	if err := st.RemoveWorkspace(ws.ID); !errors.Is(err, ErrSessionBusy) {
		t.Fatalf("expected ErrSessionBusy removing workspace with active turn, got %v", err)
	}

	resolved, _, dup, err := st.ResolveApprovalTx("c1", "apr-req-1", sess.ID, ap.ID, true)
	if err != nil || dup || resolved.Status != protocol.ApprovalApproved {
		t.Fatalf("first ResolveApprovalTx failed: %+v dup=%v err=%v", resolved, dup, err)
	}
	// Same client + request_id + same decision replays idempotently.
	replayed, _, dup2, err := st.ResolveApprovalTx("c1", "apr-req-1", sess.ID, ap.ID, true)
	if err != nil || !dup2 || replayed.Status != protocol.ApprovalApproved {
		t.Fatalf("idempotent approval replay failed: %+v dup=%v err=%v", replayed, dup2, err)
	}
	// Different client without matching request_id gets ErrApprovalConflict.
	if _, _, _, err := st.ResolveApprovalTx("c2", "", sess.ID, ap.ID, false); !errors.Is(err, ErrApprovalConflict) {
		t.Fatalf("expected ErrApprovalConflict on second decision, got %v", err)
	}

	// Finish turn, then RemoveWorkspace soft-deletes without wiping session history.
	if _, err := st.TransitionTurnTx(sess.ID, res.Turn.ID, protocol.TurnCompleted, "", protocol.EventTurnFinished); err != nil {
		t.Fatalf("TransitionTurnTx: %v", err)
	}
	if err := st.RemoveWorkspace(ws.ID); err != nil {
		t.Fatalf("RemoveWorkspace after turn completed: %v", err)
	}
	if list, _ := st.ListWorkspaces(); len(list) != 0 {
		t.Fatalf("expected removed workspace hidden from ListWorkspaces, got %d", len(list))
	}
	if snap, err := st.GetSessionSnapshotWithParams(protocol.SessionGetParams{SessionID: sess.ID, ItemLimit: 50}); err != nil || len(snap.Items) == 0 {
		t.Fatalf("expected session history preserved after workspace removal, got items=%d err=%v", len(snap.Items), err)
	}
}

func TestTailAndCursorPaginationWithConcurrentAppend(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(filepath.Join(dir, "engine.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	ws, err := st.AddWorkspace("repo", dir, "")
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := st.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderCodex,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	const total = 125
	for i := 1; i <= total; i++ {
		payload, _ := json.Marshal(protocol.MessagePayload{Text: fmt.Sprintf("msg-%03d", i)})
		if _, err := st.UpsertItemAndEventTx(protocol.Item{
			ID:        fmt.Sprintf("item-%03d", i),
			SessionID: sess.ID,
			Kind:      protocol.ItemAssistantMessage,
			Status:    "completed",
			Payload:   payload,
		}, protocol.EventMessageCompleted, nil); err != nil {
			t.Fatalf("seed item %d: %v", i, err)
		}
	}

	// Fetch latest 50 items (76..125).
	p1, err := st.GetSessionSnapshotWithParams(protocol.SessionGetParams{
		SessionID: sess.ID,
		ItemLimit: 50,
		Tail:      true,
	})
	if err != nil {
		t.Fatalf("tail page 1: %v", err)
	}
	if len(p1.Items) != 50 || !p1.HasMoreBefore || p1.TotalItems != total {
		t.Fatalf("unexpected page 1: len=%d hasMore=%v total=%d", len(p1.Items), p1.HasMoreBefore, p1.TotalItems)
	}
	if p1.Items[0].ID != "item-076" || p1.Items[49].ID != "item-125" {
		t.Fatalf("unexpected page 1 bounds: %s .. %s", p1.Items[0].ID, p1.Items[49].ID)
	}

	// Append a new live item at the tail while user pages backwards — BeforeOrder must stay immune.
	livePayload, _ := json.Marshal(protocol.MessagePayload{Text: "msg-126"})
	if _, err := st.UpsertItemAndEventTx(protocol.Item{
		ID:        "item-126",
		SessionID: sess.ID,
		Kind:      protocol.ItemAssistantMessage,
		Status:    "completed",
		Payload:   livePayload,
	}, protocol.EventMessageCompleted, nil); err != nil {
		t.Fatalf("append live item: %v", err)
	}

	// Page 2 before page 1's oldest order (26..75).
	p2, err := st.GetSessionSnapshotWithParams(protocol.SessionGetParams{
		SessionID:   sess.ID,
		ItemLimit:   50,
		BeforeOrder: p1.OldestOrder,
	})
	if err != nil {
		t.Fatalf("page 2: %v", err)
	}
	if len(p2.Items) != 50 || !p2.HasMoreBefore {
		t.Fatalf("unexpected page 2: len=%d hasMore=%v", len(p2.Items), p2.HasMoreBefore)
	}
	if p2.Items[0].ID != "item-026" || p2.Items[49].ID != "item-075" {
		t.Fatalf("unexpected page 2 bounds: %s .. %s", p2.Items[0].ID, p2.Items[49].ID)
	}

	// Page 3 before page 2's oldest order (1..25), HasMoreBefore must become false.
	p3, err := st.GetSessionSnapshotWithParams(protocol.SessionGetParams{
		SessionID:   sess.ID,
		ItemLimit:   50,
		BeforeOrder: p2.OldestOrder,
	})
	if err != nil {
		t.Fatalf("page 3: %v", err)
	}
	if len(p3.Items) != 25 || p3.HasMoreBefore {
		t.Fatalf("unexpected page 3: len=%d hasMore=%v", len(p3.Items), p3.HasMoreBefore)
	}
	if p3.Items[0].ID != "item-001" || p3.Items[24].ID != "item-025" {
		t.Fatalf("unexpected page 3 bounds: %s .. %s", p3.Items[0].ID, p3.Items[24].ID)
	}
}

func TestDelegationResultIsRetainedAcrossConcurrentParentTurn(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "engine.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ws, err := st.AddWorkspace("Repo", t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	parent, err := st.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi})
	if err != nil {
		t.Fatal(err)
	}
	child, err := st.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID, Provider: protocol.ProviderCodex, ParentSessionID: parent.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RecordProviderThread(parent.ID, parent.Provider, "pi-thread", true); err != nil {
		t.Fatal(err)
	}
	start := func(sessionID, text string) string {
		t.Helper()
		res, _, _, _, err := st.StartUserTurn("client", protocol.TurnStartParams{
			SessionID: sessionID, Input: protocol.TurnInput{Text: text},
		})
		if err != nil {
			t.Fatal(err)
		}
		return res.Turn.ID
	}
	finish := func(sessionID, turnID, reply string) {
		t.Helper()
		payload, _ := json.Marshal(protocol.MessagePayload{Text: reply})
		if _, err := st.UpsertItemAndEventTx(protocol.Item{
			ID: turnID + "-reply", SessionID: sessionID, TurnID: turnID,
			Kind: protocol.ItemAssistantMessage, Status: "completed", Payload: payload,
		}, protocol.EventMessageCompleted, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := st.FinishTurnTx(sessionID, turnID, protocol.TurnCompleted, "", protocol.EventTurnFinished); err != nil {
			t.Fatal(err)
		}
	}
	handoff := func(turnID string) bool {
		t.Helper()
		_, seenOrder, err := st.ProviderThread(parent.ID, parent.Provider)
		if err != nil {
			t.Fatal(err)
		}
		items, err := st.HandoffItems(parent.ID, turnID, seenOrder, 20)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range items {
			if item.Kind == protocol.ItemStatusNotice {
				return true
			}
		}
		return false
	}
	parentTurn := start(parent.ID, "Keep working")
	childTurn := start(child.ID, "Inspect the project")
	finish(child.ID, childTurn, "The child found the answer.")
	if handoff(parentTurn) {
		t.Fatal("a reply arriving after acceptance must remain pending for the next turn")
	}
	finish(parent.ID, parentTurn, "Other parent work finished")
	nextTurn := start(parent.ID, "Continue")
	if !handoff(nextTurn) {
		t.Fatal("the parent's later reply advanced its message cursor past an unseen child reply")
	}
	finish(parent.ID, nextTurn, "Result integrated")
	if handoff(start(parent.ID, "Continue again")) {
		t.Fatal("the same provider received a child reply twice")
	}
}

func TestContextUsageRecovery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ws, err := db.AddWorkspace("test", t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	sess, err := db.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi, Model: "first"})
	if err != nil {
		t.Fatal(err)
	}
	turn, _, _, _, err := db.StartUserTurn("test", protocol.TurnStartParams{SessionID: sess.ID, Input: protocol.TurnInput{Text: "test"}})
	if err != nil {
		t.Fatal(err)
	}
	tokens := int64(14399)
	ev, err := db.RecordContextUsage(sess.ID, turn.Turn.ID, sess.Model, protocol.ContextUsage{Tokens: &tokens, Window: 400000})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.compactEventsBefore(sess.ID, ev.Seq); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	list, err := reopened.ListSessionsByParams(protocol.SessionListParams{WorkspaceID: ws.ID, Limit: 10})
	if err != nil || len(list) != 1 || list[0].Usage.Tokens == nil || *list[0].Usage.Tokens != tokens || list[0].Usage.Window != 400000 {
		t.Fatalf("usage lost after reopening: %v", err)
	}
	model := "second"
	_, _, err = reopened.UpdateSessionValidated(protocol.SessionUpdateParams{SessionID: sess.ID, Model: &model}, nil)
	if err != nil {
		t.Fatal(err)
	}
	next, err := reopened.GetSession(sess.ID)
	if err != nil || next.Usage.Valid() {
		t.Fatalf("old model usage retained: %v", err)
	}
}

func TestUsagePersistenceAndLateReports(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ws, err := db.AddWorkspace("existing", t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	sess, err := db.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi, Model: "one", Title: "keep"})
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	read := func() protocol.Session {
		t.Helper()
		v, err := db.GetSession(sess.ID)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if v := read(); v.Title != "keep" || v.Usage.Valid() {
		t.Fatal("unexpected initial usage")
	}
	start := func(model string) string {
		t.Helper()
		tr, _, _, _, err := db.StartUserTurn("test", protocol.TurnStartParams{SessionID: sess.ID, Model: model, Input: protocol.TurnInput{Text: "hello"}})
		if err != nil {
			t.Fatal(err)
		}
		return tr.Turn.ID
	}
	id := start("one")
	if _, err = db.TransitionTurnTx(sess.ID, id, protocol.TurnRunning, "", protocol.EventTurnStarted); err != nil {
		t.Fatal(err)
	}
	if _, err = db.FinishTurnTx(sess.ID, id, protocol.TurnCompleted, "", protocol.EventTurnFinished); err != nil {
		t.Fatal(err)
	}
	before := read()
	u := protocol.ContextUsage{Window: 400000}
	if _, err = db.RecordContextUsage(sess.ID, id, "one", u); err != nil {
		t.Fatal(err)
	}
	if v := read(); v.Usage.Window != u.Window || !before.UpdatedAt.Equal(v.UpdatedAt) {
		t.Fatal("late compaction lost or reordered session")
	}
	start("two")
	if read().Usage.Valid() {
		t.Fatal("model switch kept usage")
	}
	if _, err = db.RecordContextUsage(sess.ID, id, "two", u); !errors.Is(err, ErrNotFound) {
		t.Fatal("old turn accepted")
	}
}

func TestRenameWorkspace(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "rename.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ws, err := st.AddWorkspace("ArcMD", t.TempDir(), "")
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	if _, err := st.UpdateWorkspace(ws.ID, new("   "), nil, nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for blank name, got %v", err)
	}
	renamed, err := st.UpdateWorkspace(ws.ID, new("  ArcMD Studio  "), nil, nil)
	if err != nil {
		t.Fatalf("RenameWorkspace: %v", err)
	}
	if renamed.Name != "ArcMD Studio" || renamed.RootPath != ws.RootPath {
		t.Fatalf("unexpected renamed workspace: %+v", renamed)
	}
	got, err := st.GetWorkspace(ws.ID)
	if err != nil || got.Name != "ArcMD Studio" {
		t.Fatalf("persisted name mismatch: got=%+v err=%v", got, err)
	}
	if err := st.RemoveWorkspace(ws.ID); err != nil {
		t.Fatalf("RemoveWorkspace: %v", err)
	}
	if _, err := st.UpdateWorkspace(ws.ID, new("After Remove"), nil, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after removal, got %v", err)
	}
}

func TestUpdateWorkspaceIcon(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "icon.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ws, err := st.AddWorkspace("Shoal", t.TempDir(), "")
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}

	// Empty update and invalid icon formats are rejected.
	if _, err := st.UpdateWorkspace(ws.ID, nil, nil, nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for empty update, got %v", err)
	}
	bad := "javascript:alert(1)"
	if _, err := st.UpdateWorkspace(ws.ID, nil, &bad, nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for bad icon, got %v", err)
	}
	badPNG := "data:image/png;base64,bm90LWEtcG5n"
	if _, err := st.UpdateWorkspace(ws.ID, nil, &badPNG, nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for non-PNG data URI, got %v", err)
	}

	// Emoji icon persists across GetWorkspace, ListWorkspaces, and RenameWorkspace.
	emojiIcon := "emoji:sky:🐟"
	updated, err := st.UpdateWorkspace(ws.ID, nil, &emojiIcon, nil)
	if err != nil {
		t.Fatalf("UpdateWorkspace emoji: %v", err)
	}
	if updated.Icon != emojiIcon || updated.Name != "Shoal" {
		t.Fatalf("unexpected updated workspace: %+v", updated)
	}
	renamed, err := st.UpdateWorkspace(ws.ID, new("Shoal App"), nil, nil)
	if err != nil {
		t.Fatalf("RenameWorkspace: %v", err)
	}
	if renamed.Icon != emojiIcon || renamed.Name != "Shoal App" {
		t.Fatalf("rename should preserve icon: %+v", renamed)
	}
	list, err := st.ListWorkspaces()
	if err != nil || len(list) != 1 || list[0].Icon != emojiIcon {
		t.Fatalf("ListWorkspaces icon mismatch: list=%+v err=%v", list, err)
	}

	// Preset icon and reset back to default.
	vecIcon := "icon:blue:terminal"
	if got, err := st.UpdateWorkspace(ws.ID, nil, &vecIcon, nil); err != nil || got.Icon != vecIcon {
		t.Fatalf("UpdateWorkspace vector icon: got=%+v err=%v", got, err)
	}
	empty := ""
	if got, err := st.UpdateWorkspace(ws.ID, nil, &empty, nil); err != nil || got.Icon != "" {
		t.Fatalf("UpdateWorkspace reset icon: got=%+v err=%v", got, err)
	}

	// Overlong workspace name is rejected.
	longName := strings.Repeat("a", protocol.MaxWorkspaceNameRunes+1)
	if _, err := st.UpdateWorkspace(ws.ID, &longName, nil, nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for overlong workspace name, got %v", err)
	}

	// The Pi project-trust decision persists across GetWorkspace and ListWorkspaces; unknown values are rejected.
	badTrust := protocol.ProjectTrust("maybe")
	if _, err := st.UpdateWorkspace(ws.ID, nil, nil, &badTrust); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for invalid trust, got %v", err)
	}
	trusted := protocol.ProjectTrustTrusted
	if got, err := st.UpdateWorkspace(ws.ID, nil, nil, &trusted); err != nil || got.PiTrust != protocol.ProjectTrustTrusted {
		t.Fatalf("UpdateWorkspace trust: got=%+v err=%v", got, err)
	}
	if got, err := st.GetWorkspace(ws.ID); err != nil || got.PiTrust != protocol.ProjectTrustTrusted {
		t.Fatalf("GetWorkspace trust: got=%+v err=%v", got, err)
	}
	all, err := st.ListWorkspaces()
	if err != nil {
		t.Fatalf("ListWorkspaces: %v", err)
	}
	if slices.IndexFunc(all, func(w protocol.Workspace) bool { return w.ID == ws.ID && w.PiTrust == protocol.ProjectTrustTrusted }) < 0 {
		t.Fatalf("ListWorkspaces lost the trust decision: %+v", all)
	}

	// Removing workspace atomically blocks StartUserTurn with ErrWorkspaceRemoved.
	sess, err := st.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderCodex})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if err := st.RemoveWorkspace(ws.ID); err != nil {
		t.Fatalf("RemoveWorkspace: %v", err)
	}
	if _, _, _, _, err := st.StartUserTurn("c1", protocol.TurnStartParams{
		SessionID: sess.ID,
		Input:     protocol.TurnInput{Text: "after remove"},
	}); !errors.Is(err, ErrWorkspaceRemoved) {
		t.Fatalf("expected ErrWorkspaceRemoved from StartUserTurn, got %v", err)
	}
}

func TestForkSnapshot(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "engine.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	w, err := st.AddWorkspace("repo", t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	p := protocol.SessionCreateParams{WorkspaceID: w.ID, Provider: protocol.ProviderPi}
	source, err := st.CreateSession(p)
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, _, err = st.StartUserTurn("test", protocol.TurnStartParams{SessionID: source.ID, RequestID: "fork", Input: protocol.TurnInput{Text: "context"}})
	if err != nil {
		t.Fatal(err)
	}
	p.ForkFrom = source.ID
	fork, err := st.CreateSession(p)
	if err != nil {
		t.Fatal(err)
	}
	items, err := st.HandoffItems(fork.ID, "", 0, 10)
	if err != nil || len(items) != 1 || !strings.Contains(string(items[0].Payload), "context") {
		t.Fatal(items, err)
	}
	p.ForkFrom = "missing"
	if _, err = st.CreateSession(p); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestSideChatsLinkedToParentAndQueriedOnDemand(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "engine.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	w, err := st.AddWorkspace("repo", t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	parentA, err := st.CreateSession(protocol.SessionCreateParams{WorkspaceID: w.ID, Provider: protocol.ProviderPi, Title: "Parent A"})
	if err != nil {
		t.Fatal(err)
	}
	parentB, err := st.CreateSession(protocol.SessionCreateParams{WorkspaceID: w.ID, Provider: protocol.ProviderPi, Title: "Parent B"})
	if err != nil {
		t.Fatal(err)
	}

	sideA, err := st.CreateSession(protocol.SessionCreateParams{
		WorkspaceID:         w.ID,
		SideParentSessionID: parentA.ID,
		Provider:            protocol.ProviderCodex,
		Title:               "Side A",
	})
	if err != nil {
		t.Fatalf("CreateSession side chat: %v", err)
	}
	if sideA.SideParentSessionID != parentA.ID {
		t.Fatalf("SideParentSessionID = %q, want %q", sideA.SideParentSessionID, parentA.ID)
	}

	gotSide, err := st.GetSession(sideA.ID)
	if err != nil || gotSide.SideParentSessionID != parentA.ID {
		t.Fatalf("GetSession side chat: %+v err=%v", gotSide, err)
	}

	// Global ListSessions must exclude side chats so they are fetched strictly on demand.
	primary, err := st.ListSessionsByParams(protocol.SessionListParams{WorkspaceID: w.ID, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(primary) != 2 {
		t.Fatalf("ListSessions returned %d sessions, want 2 primary sessions only: %+v", len(primary), primary)
	}

	// On-demand query by parent ID returns only that parent's side chats.
	listA, err := st.ListSessionsByParams(protocol.SessionListParams{SideParentSessionID: parentA.ID, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(listA) != 1 || listA[0].ID != sideA.ID {
		t.Fatalf("ListSessionsByParams(parentA) = %+v, want [%s]", listA, sideA.ID)
	}
	listB, err := st.ListSessionsByParams(protocol.SessionListParams{SideParentSessionID: parentB.ID, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(listB) != 0 {
		t.Fatalf("ListSessionsByParams(parentB) = %+v, want empty", listB)
	}

	// Cross-workspace side chat is allowed (matching Zeron's side chat location picker), while
	// missing parent, nested side chat, and conflicting parent/side-parent must fail cleanly.
	if _, err := st.CreateSession(protocol.SessionCreateParams{WorkspaceID: w.ID, SideParentSessionID: "missing", Provider: protocol.ProviderPi}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing side parent, got %v", err)
	}
	w2, err := st.AddWorkspace("other", t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	crossSide, err := st.CreateSession(protocol.SessionCreateParams{WorkspaceID: w2.ID, SideParentSessionID: parentB.ID, Provider: protocol.ProviderPi})
	if err != nil || crossSide.SideParentSessionID != parentB.ID || crossSide.WorkspaceID != w2.ID {
		t.Fatalf("expected cross-workspace side chat to succeed, got %+v err=%v", crossSide, err)
	}
	if _, err := st.CreateSession(protocol.SessionCreateParams{WorkspaceID: w.ID, SideParentSessionID: sideA.ID, Provider: protocol.ProviderPi}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for nested side chat, got %v", err)
	}
	if _, err := st.CreateSession(protocol.SessionCreateParams{WorkspaceID: w.ID, ParentSessionID: parentA.ID, SideParentSessionID: parentA.ID, Provider: protocol.ProviderPi}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for both parent and side parent, got %v", err)
	}

	// Deleting parent while side chat has an active turn must return ErrSessionBusy; once idle it cascades atomically.
	res, _, _, _, err := st.StartUserTurn("c1", protocol.TurnStartParams{
		SessionID: sideA.ID,
		Input:     protocol.TurnInput{Text: "working"},
	})
	if err != nil {
		t.Fatalf("StartUserTurn sideA: %v", err)
	}
	if _, _, err := st.DeleteSessionTreeWithCWDs(parentA.ID); !errors.Is(err, ErrSessionBusy) {
		t.Fatalf("expected ErrSessionBusy deleting parent with active side chat, got %v", err)
	}
	if _, err := st.FinishTurnTx(sideA.ID, res.Turn.ID, protocol.TurnCompleted, "", protocol.EventTurnFinished); err != nil {
		t.Fatalf("FinishTurnTx sideA: %v", err)
	}
	deletedIDs, _, err := st.DeleteSessionTreeWithCWDs(parentA.ID)
	if err != nil {
		t.Fatalf("DeleteSessionTree parentA: %v", err)
	}
	if len(deletedIDs) != 2 {
		t.Fatalf("DeleteSessionTree returned %v, want parent + side chat", deletedIDs)
	}
	if _, err := st.GetSession(sideA.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected sideA cascaded deleted, got err=%v", err)
	}
}

// compactEventsBefore deletes events with seq <= beforeSeq and records compacted_before_seq
// so stale cursors receive ErrCursorExpired cleanly.
func (s *Store) compactEventsBefore(sessionID string, beforeSeq int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`DELETE FROM events WHERE session_id = ? AND seq <= ?`, sessionID, beforeSeq); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE sessions SET compacted_before_seq = MAX(compacted_before_seq, ?) WHERE id = ?`, beforeSeq, sessionID); err != nil {
		return err
	}
	return tx.Commit()
}

func TestSessionSnapshotAndTerminalEventsCarryTurnTimings(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "engine.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	ws, err := st.AddWorkspace("proj", t.TempDir(), "")
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := st.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderCodex,
		Title:       "Timings",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	finishAndCheck := func(prompt string, state protocol.TurnState, errMsg string, kind protocol.EventKind) protocol.Turn {
		t.Helper()
		res, _, _, _, err := st.StartUserTurn("c1", protocol.TurnStartParams{
			SessionID: sess.ID,
			Input:     protocol.TurnInput{Text: prompt},
		})
		if err != nil {
			t.Fatalf("StartUserTurn(%s): %v", prompt, err)
		}
		if _, err := st.TransitionTurnTx(sess.ID, res.Turn.ID, protocol.TurnRunning, "", protocol.EventTurnStarted); err != nil {
			t.Fatalf("TransitionTurnTx running: %v", err)
		}
		evs, err := st.FinishTurnTx(sess.ID, res.Turn.ID, state, errMsg, kind)
		if err != nil {
			t.Fatalf("FinishTurnTx(%s): %v", state, err)
		}
		var payload struct {
			Turn *protocol.Turn `json:"turn"`
		}
		if err := json.Unmarshal(evs[0].Payload, &payload); err != nil {
			t.Fatalf("unmarshal terminal payload: %v", err)
		}
		if payload.Turn == nil {
			t.Fatalf("terminal event %s missing turn payload: %s", kind, string(evs[0].Payload))
		}
		if payload.Turn.ID != res.Turn.ID || payload.Turn.State != state || payload.Turn.CreatedAt.IsZero() || payload.Turn.CompletedAt == nil || payload.Turn.CompletedAt.IsZero() {
			t.Fatalf("unexpected terminal turn payload: %+v", payload.Turn)
		}
		return *payload.Turn
	}

	tCompleted := finishAndCheck("turn 1", protocol.TurnCompleted, "", protocol.EventTurnFinished)
	tCancelled := finishAndCheck("turn 2", protocol.TurnCancelled, "", protocol.EventTurnCancelled)
	tFailed := finishAndCheck("turn 3", protocol.TurnFailed, "boom", protocol.EventTurnFailed)

	// Start a fourth active turn that must NOT appear in completed snapshot Turns.
	activeRes, _, _, _, err := st.StartUserTurn("c1", protocol.TurnStartParams{
		SessionID: sess.ID,
		Input:     protocol.TurnInput{Text: "turn 4 active"},
	})
	if err != nil {
		t.Fatalf("StartUserTurn active: %v", err)
	}

	snap, err := st.GetSessionSnapshotWithParams(protocol.SessionGetParams{
		SessionID: sess.ID,
		ItemLimit: 50,
		Tail:      true,
	})
	if err != nil {
		t.Fatalf("GetSessionSnapshotWithParams: %v", err)
	}
	byID := make(map[string]protocol.Turn, len(snap.Turns))
	for _, tr := range snap.Turns {
		byID[tr.ID] = tr
	}
	if _, activeIncluded := byID[activeRes.Turn.ID]; activeIncluded {
		t.Fatalf("active turn %s should not appear in snapshot.Turns: %+v", activeRes.Turn.ID, snap.Turns)
	}
	for _, want := range []protocol.Turn{tCompleted, tCancelled, tFailed} {
		got, ok := byID[want.ID]
		if !ok {
			t.Fatalf("snapshot.Turns missing %s: %+v", want.ID, snap.Turns)
		}
		if got.State != want.State || !got.CreatedAt.Equal(want.CreatedAt) || got.CompletedAt == nil || !got.CompletedAt.Equal(*want.CompletedAt) {
			t.Fatalf("snapshot turn %s mismatch: got %+v, want %+v", want.ID, got, want)
		}
	}
}

func TestInterruptedNoticeRecoveryAndDismissal(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "interrupted-recovery.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	ws, err := st.AddWorkspace("proj", t.TempDir(), "")
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := st.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderCodex,
		Title:       "Recovery test",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, _, _, _, err := st.StartUserTurn("c1", protocol.TurnStartParams{
		SessionID: sess.ID,
		RequestID: "req-1",
		Input:     protocol.TurnInput{Text: "first turn"},
	}); err != nil {
		t.Fatalf("StartUserTurn 1: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	st2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer st2.Close()

	recovered, err := st2.RecoverInterruptedOnStartup()
	if err != nil || recovered != 1 {
		t.Fatalf("RecoverInterruptedOnStartup: count=%d err=%v", recovered, err)
	}

	findInterruptedNotice := func(s *Store) (protocol.Item, protocol.NoticePayload) {
		t.Helper()
		snap, err := s.GetSessionSnapshotWithParams(protocol.SessionGetParams{SessionID: sess.ID, ItemLimit: 50})
		if err != nil {
			t.Fatalf("GetSessionSnapshot: %v", err)
		}
		for i := len(snap.Items) - 1; i >= 0; i-- {
			it := snap.Items[i]
			if it.Kind != protocol.ItemStatusNotice {
				continue
			}
			var np protocol.NoticePayload
			if err := json.Unmarshal(it.Payload, &np); err != nil {
				t.Fatalf("unmarshal notice: %v", err)
			}
			if np.Title == "Turn interrupted" || np.Interrupted {
				return it, np
			}
		}
		t.Fatalf("interrupted notice not found in snapshot items: %+v", snap.Items)
		return protocol.Item{}, protocol.NoticePayload{}
	}

	noticeItem, notice := findInterruptedNotice(st2)
	if !notice.Interrupted || notice.Dismissed {
		t.Fatalf("expected Interrupted=true Dismissed=false after startup recovery, got %+v", notice)
	}

	// Dismissing persists Dismissed=true and emits EventSessionUpdated.
	dismissEvs, err := st2.DismissInterruptedNotice(sess.ID, noticeItem.ID)
	if err != nil {
		t.Fatalf("DismissInterruptedNotice: %v", err)
	}
	if len(dismissEvs) != 1 || dismissEvs[0].Kind != protocol.EventSessionUpdated || dismissEvs[0].ItemID != noticeItem.ID {
		t.Fatalf("unexpected dismiss events: %+v", dismissEvs)
	}
	_, reloaded := findInterruptedNotice(st2)
	if !reloaded.Interrupted || !reloaded.Dismissed {
		t.Fatalf("expected persisted Interrupted=true Dismissed=true, got %+v", reloaded)
	}

	// Repeated dismissal is idempotent.
	againEvs, err := st2.DismissInterruptedNotice(sess.ID, noticeItem.ID)
	if err != nil || len(againEvs) != 0 {
		t.Fatalf("expected idempotent empty dismiss, got evs=%+v err=%v", againEvs, err)
	}

	// Starting a new user turn automatically dismisses any open interrupted notice (including legacy rows).
	res2, _, _, _, err := st2.StartUserTurn("c1", protocol.TurnStartParams{
		SessionID: sess.ID,
		RequestID: "req-2",
		Input:     protocol.TurnInput{Text: "second turn"},
	})
	if err != nil {
		t.Fatalf("StartUserTurn 2: %v", err)
	}
	// Simulate crash + restart recovery on turn 2.
	if _, err := st2.RecoverInterruptedOnStartup(); err != nil {
		t.Fatalf("RecoverInterruptedOnStartup 2: %v", err)
	}
	notice2, np2 := findInterruptedNotice(st2)
	if notice2.TurnID != res2.Turn.ID || !np2.Interrupted || np2.Dismissed {
		t.Fatalf("expected undismissed interrupted notice for turn 2, got item=%+v notice=%+v", notice2, np2)
	}
	// Strip Interrupted flag directly in SQLite to simulate a legacy notice row.
	legacyPayload, _ := json.Marshal(protocol.NoticePayload{
		Title:   "Turn interrupted",
		Detail:  "Engine restarted while this turn was active.",
		IsError: true,
	})
	if _, err := st2.db.Exec(`UPDATE items SET payload = ? WHERE id = ?`, string(legacyPayload), notice2.ID); err != nil {
		t.Fatalf("rewrite legacy payload: %v", err)
	}

	_, _, startEvs, _, err := st2.StartUserTurn("c1", protocol.TurnStartParams{
		SessionID: sess.ID,
		RequestID: "req-3",
		Input:     protocol.TurnInput{Text: "continue"},
	})
	if err != nil {
		t.Fatalf("StartUserTurn 3: %v", err)
	}
	sawDismissEvent := false
	for _, ev := range startEvs {
		if ev.Kind == protocol.EventSessionUpdated && ev.ItemID == notice2.ID {
			sawDismissEvent = true
		}
	}
	if !sawDismissEvent {
		t.Fatalf("expected EventSessionUpdated dismissing legacy notice %s in StartUserTurn events: %+v", notice2.ID, startEvs)
	}
	_, afterNewTurn := findInterruptedNotice(st2)
	if !afterNewTurn.Interrupted || !afterNewTurn.Dismissed {
		t.Fatalf("expected legacy notice auto-dismissed on new turn, got %+v", afterNewTurn)
	}
}

func TestListSessionLocationRefsByCWDs(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "engine.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	ws, err := st.AddWorkspace("proj", t.TempDir(), "")
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}

	dirA := filepath.Join(t.TempDir(), "wt-a")
	dirB := filepath.Join(t.TempDir(), "wt-b")
	scratchRoot := t.TempDir()
	scratchDir := filepath.Join(scratchRoot, "chat-1")

	sessA, err := st.CreateSessionAt(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderPi,
		Title:       "A",
	}, dirA, "")
	if err != nil {
		t.Fatalf("CreateSessionAt A: %v", err)
	}
	if _, _, _, _, err := st.StartUserTurn("c1", protocol.TurnStartParams{
		SessionID: sessA.ID,
		Input:     protocol.TurnInput{Text: "busy"},
	}); err != nil {
		t.Fatalf("StartUserTurn A: %v", err)
	}

	sessB, err := st.CreateSessionAt(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderPi,
		Title:       "B",
	}, dirB, "")
	if err != nil {
		t.Fatalf("CreateSessionAt B: %v", err)
	}

	sessScratch, err := st.CreateSessionAt(protocol.SessionCreateParams{
		Provider: protocol.ProviderPi,
		Title:    "Scratch",
	}, scratchDir, scratchRoot)
	if err != nil {
		t.Fatalf("CreateSessionAt scratch: %v", err)
	}

	// Empty input returns no refs without error.
	empty, err := st.ListSessionLocationRefsByCWDs([]string{"", "   "})
	if err != nil || len(empty) != 0 {
		t.Fatalf("ListSessionLocationRefsByCWDs(empty) = %+v, %v", empty, err)
	}

	// Querying dirA returns only sessA with Active=true.
	refsA, err := st.ListSessionLocationRefsByCWDs([]string{dirA, dirA})
	if err != nil {
		t.Fatalf("ListSessionLocationRefsByCWDs(dirA): %v", err)
	}
	if len(refsA) != 1 || refsA[0].SessionID != sessA.ID || !refsA[0].Active || refsA[0].WorkspaceID != ws.ID {
		t.Fatalf("refsA = %+v, want only active %s", refsA, sessA.ID)
	}

	// Querying dirB + scratchDir returns both, with scratch WorkspaceID normalized to "".
	refsBS, err := st.ListSessionLocationRefsByCWDs([]string{dirB, scratchDir})
	if err != nil {
		t.Fatalf("ListSessionLocationRefsByCWDs(dirB, scratchDir): %v", err)
	}
	if len(refsBS) != 2 {
		t.Fatalf("refsBS = %+v, want 2 refs", refsBS)
	}
	byID := make(map[string]SessionLocationRef, len(refsBS))
	for _, r := range refsBS {
		byID[r.SessionID] = r
	}
	if r, ok := byID[sessB.ID]; !ok || r.Active || r.WorkspaceID != ws.ID {
		t.Fatalf("unexpected sessB ref: %+v", r)
	}
	if r, ok := byID[sessScratch.ID]; !ok || r.Active || r.WorkspaceID != "" {
		t.Fatalf("unexpected sessScratch ref: %+v", r)
	}
}

func TestPlanPersistenceInSessionSnapshot(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "plan.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	ws, err := st.AddWorkspace("proj", t.TempDir(), "")
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := st.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderPi,
		Title:       "Plan session",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// Initially no plan.
	snap, err := st.GetSessionSnapshotWithParams(protocol.SessionGetParams{SessionID: sess.ID})
	if err != nil {
		t.Fatalf("GetSessionSnapshot initial: %v", err)
	}
	if snap.Plan != nil {
		t.Fatalf("expected nil initial plan, got %+v", snap.Plan)
	}

	// Record first plan and verify latest snapshot returns it.
	ev1, err := st.RecordPlanUpdate(sess.ID, "turn-1", protocol.Plan{
		Explanation: "Step 1",
		Steps: []protocol.PlanStep{
			{Step: "Analyze", Status: protocol.PlanStepCompleted},
			{Step: "Implement", Status: protocol.PlanStepInProgress},
		},
	})
	if err != nil {
		t.Fatalf("RecordPlanUpdate 1: %v", err)
	}
	if ev1.Kind != protocol.EventPlanUpdated || ev1.Seq <= 0 {
		t.Fatalf("unexpected plan event: %+v", ev1)
	}

	// Record updated plan and verify snapshot returns the latest one.
	if _, err := st.RecordPlanUpdate(sess.ID, "turn-1", protocol.Plan{
		Steps: []protocol.PlanStep{
			{Step: "Analyze", Status: protocol.PlanStepCompleted},
			{Step: "Implement", Status: protocol.PlanStepCompleted},
			{Step: "Verify", Status: protocol.PlanStepInProgress},
		},
	}); err != nil {
		t.Fatalf("RecordPlanUpdate 2: %v", err)
	}
	snap, err = st.GetSessionSnapshotWithParams(protocol.SessionGetParams{SessionID: sess.ID})
	if err != nil {
		t.Fatalf("GetSessionSnapshot after update: %v", err)
	}
	if snap.Plan == nil || len(snap.Plan.Steps) != 3 || snap.Plan.Steps[2].Step != "Verify" {
		t.Fatalf("unexpected snapshot plan: %+v", snap.Plan)
	}

	// Clearing plan with empty steps results in nil snapshot.Plan.
	if _, err := st.RecordPlanUpdate(sess.ID, "turn-1", protocol.Plan{}); err != nil {
		t.Fatalf("RecordPlanUpdate clear: %v", err)
	}
	snap, err = st.GetSessionSnapshotWithParams(protocol.SessionGetParams{SessionID: sess.ID})
	if err != nil {
		t.Fatalf("GetSessionSnapshot after clear: %v", err)
	}
	if snap.Plan != nil {
		t.Fatalf("expected cleared snapshot plan to be nil, got %+v", snap.Plan)
	}
}
