package storage

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/XGrin/Shoal/internal/protocol"
)

func TestAppendSteerMessageTx(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "engine.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	ws, err := st.AddWorkspace("repo", t.TempDir(), "")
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

	// Idle session returns prompt_required and does NOT write request_dedup, so a
	// follow-up StartUserTurn with the exact same request_id succeeds cleanly.
	idleParams := protocol.TurnSteerParams{
		SessionID: sess.ID,
		RequestID: "req-idle-1",
		Input:     protocol.TurnInput{Text: "redirect"},
	}
	idleRes, _, dup, err := st.AppendSteerMessageTx("client-1", idleParams, "")
	if err != nil {
		t.Fatalf("AppendSteerMessageTx(idle): %v", err)
	}
	if dup || idleRes.Outcome != protocol.SteerOutcomePromptRequired {
		t.Fatalf("idle steer = (%+v, dup=%v), want prompt_required", idleRes, dup)
	}

	// Start a turn with the same request_id and an initial attachment.
	startRes, _, _, _, err := st.StartUserTurn("client-1", protocol.TurnStartParams{
		SessionID: sess.ID,
		RequestID: "req-idle-1",
		Input: protocol.TurnInput{
			Text: "initial prompt",
			Attachments: []protocol.Attachment{
				{Name: "init.txt", MIME: protocol.FileMIME, Data: []byte("initial-bytes")},
			},
		},
	})
	if err != nil {
		t.Fatalf("StartUserTurn after prompt_required: %v", err)
	}
	turnID := startRes.Turn.ID

	// Inject a steered message with an attachment while the turn is active.
	steerParams := protocol.TurnSteerParams{
		SessionID: sess.ID,
		RequestID: "req-steer-1",
		Input: protocol.TurnInput{
			Text: "check internal/engine instead",
			Attachments: []protocol.Attachment{
				{Name: "steer.txt", MIME: protocol.FileMIME, Data: []byte("steer-bytes")},
			},
		},
	}
	res, ev, dup, err := st.AppendSteerMessageTx("client-1", steerParams, turnID)
	if err != nil {
		t.Fatalf("AppendSteerMessageTx(active): %v", err)
	}
	if dup || res.Outcome != protocol.SteerOutcomeInjected || res.TurnID != turnID {
		t.Fatalf("steer result = (%+v, dup=%v), want injected on %s", res, dup, turnID)
	}
	if ev.Kind != protocol.EventMessageCreated || ev.TurnID != turnID || ev.Seq != res.LastSeq {
		t.Fatalf("unexpected steer event: %+v", ev)
	}

	// Verify both attachments are readable at non-colliding positions 0 and 1.
	chunk0, err := st.ReadAttachment(protocol.AttachmentReadParams{SessionID: sess.ID, TurnID: turnID, Index: 0, Limit: 64})
	if err != nil || !bytes.Equal(chunk0.Data, []byte("initial-bytes")) {
		t.Fatalf("ReadAttachment(0) = (%+v, %v)", chunk0, err)
	}
	chunk1, err := st.ReadAttachment(protocol.AttachmentReadParams{SessionID: sess.ID, TurnID: turnID, Index: 1, Limit: 64})
	if err != nil || !bytes.Equal(chunk1.Data, []byte("steer-bytes")) {
		t.Fatalf("ReadAttachment(1) = (%+v, %v)", chunk1, err)
	}

	// Verify request_id idempotency via LookupSteerDedup and AppendSteerMessageTx replay.
	lookedUp, ok, err := st.LookupSteerDedup("client-1", steerParams)
	if err != nil || !ok || lookedUp != res {
		t.Fatalf("LookupSteerDedup = (%+v, %v, %v), want (%+v, true, nil)", lookedUp, ok, err, res)
	}
	replay, _, dup, err := st.AppendSteerMessageTx("client-1", steerParams, turnID)
	if err != nil || !dup || replay != res {
		t.Fatalf("replay = (%+v, dup=%v, err=%v), want (%+v, true, nil)", replay, dup, err, res)
	}

	// Conflicting payload with same request_id must fail with ErrIdempotencyConflict.
	conflictParams := steerParams
	conflictParams.Input.Text = "different prompt"
	if _, _, _, err := st.AppendSteerMessageTx("client-1", conflictParams, turnID); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("conflict error = %v, want ErrIdempotencyConflict", err)
	}

	// Complete the turn, then verify a provider-acked steer with captured targetTurnID
	// still persists under that turn instead of returning prompt_required.
	if _, err := st.FinishTurnTx(sess.ID, turnID, protocol.TurnCompleted, "", protocol.EventTurnFinished); err != nil {
		t.Fatalf("FinishTurnTx: %v", err)
	}
	lateAckParams := protocol.TurnSteerParams{
		SessionID: sess.ID,
		RequestID: "req-steer-late-ack",
		Input:     protocol.TurnInput{Text: "acked just before turn finished"},
	}
	lateRes, lateEv, dup, err := st.AppendSteerMessageTx("client-1", lateAckParams, turnID)
	if err != nil {
		t.Fatalf("AppendSteerMessageTx(late ack): %v", err)
	}
	if dup || lateRes.Outcome != protocol.SteerOutcomeInjected || lateRes.TurnID != turnID || lateEv.TurnID != turnID {
		t.Fatalf("late ack result = (%+v, ev=%+v, dup=%v), want injected on %s", lateRes, lateEv, dup, turnID)
	}

	// Start a subsequent turn T2 while a late-acked steer for T1 arrives:
	// targetTurnID (T1) must take precedence over sess.ActiveTurnID (T2).
	startRes2, _, _, _, err := st.StartUserTurn("client-1", protocol.TurnStartParams{
		SessionID: sess.ID,
		RequestID: "req-turn-2",
		Input:     protocol.TurnInput{Text: "second turn prompt"},
	})
	if err != nil {
		t.Fatalf("StartUserTurn(turn 2): %v", err)
	}
	turnID2 := startRes2.Turn.ID
	if turnID2 == turnID {
		t.Fatalf("expected distinct second turn ID, got %s", turnID2)
	}
	lateT1WhileT2Active := protocol.TurnSteerParams{
		SessionID: sess.ID,
		RequestID: "req-steer-late-t1-during-t2",
		Input:     protocol.TurnInput{Text: "late ack for T1 while T2 active"},
	}
	lateT1Res, lateT1Ev, dup, err := st.AppendSteerMessageTx("client-1", lateT1WhileT2Active, turnID)
	if err != nil {
		t.Fatalf("AppendSteerMessageTx(late T1 during T2): %v", err)
	}
	if dup || lateT1Res.Outcome != protocol.SteerOutcomeInjected || lateT1Res.TurnID != turnID || lateT1Ev.TurnID != turnID {
		t.Fatalf("late T1 during T2 result = (%+v, ev=%+v, dup=%v), want injected on %s (not %s)", lateT1Res, lateT1Ev, dup, turnID, turnID2)
	}

	// Verify snapshot contains all four T1 user messages under T1 and only the T2 prompt under T2.
	snap, err := st.GetSessionSnapshotWithParams(protocol.SessionGetParams{SessionID: sess.ID})
	if err != nil {
		t.Fatalf("GetSessionSnapshotWithParams: %v", err)
	}
	var userTextsT1, userTextsT2 []string
	for _, item := range snap.Items {
		if item.Kind != protocol.ItemUserMessage {
			continue
		}
		var p protocol.MessagePayload
		if json.Unmarshal(item.Payload, &p) != nil {
			continue
		}
		switch item.TurnID {
		case turnID:
			userTextsT1 = append(userTextsT1, p.Text)
		case turnID2:
			userTextsT2 = append(userTextsT2, p.Text)
		}
	}
	if len(userTextsT1) != 4 || userTextsT1[0] != "initial prompt" || userTextsT1[1] != "check internal/engine instead" || userTextsT1[2] != "acked just before turn finished" || userTextsT1[3] != "late ack for T1 while T2 active" {
		t.Fatalf("unexpected user messages under T1: %+v", userTextsT1)
	}
	if len(userTextsT2) != 1 || userTextsT2[0] != "second turn prompt" {
		t.Fatalf("unexpected user messages under T2: %+v", userTextsT2)
	}
}
