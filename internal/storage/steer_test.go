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

	// Verify snapshot contains all three user messages under the same turn.
	snap, err := st.GetSessionSnapshotWithParams(protocol.SessionGetParams{SessionID: sess.ID})
	if err != nil {
		t.Fatalf("GetSessionSnapshotWithParams: %v", err)
	}
	var userTexts []string
	for _, item := range snap.Items {
		if item.Kind == protocol.ItemUserMessage && item.TurnID == turnID {
			var p protocol.MessagePayload
			if json.Unmarshal(item.Payload, &p) == nil {
				userTexts = append(userTexts, p.Text)
			}
		}
	}
	if len(userTexts) != 3 || userTexts[0] != "initial prompt" || userTexts[1] != "check internal/engine instead" || userTexts[2] != "acked just before turn finished" {
		t.Fatalf("unexpected user messages under active turn: %+v", userTexts)
	}
}
