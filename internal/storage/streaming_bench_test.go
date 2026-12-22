package storage

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XGrin/Shoal/internal/protocol"
)

func BenchmarkStreamingDeltaPersistence1000(b *testing.B) {
	const (
		deltaCount = 1000
		chunk      = "0123456789abcdefghij" // 20 bytes
	)

	var totalEventsBytes int64
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		st, err := Open(filepath.Join(b.TempDir(), "engine.db"))
		if err != nil {
			b.Fatalf("Open: %v", err)
		}
		ws, err := st.AddWorkspace("bench", b.TempDir(), "")
		if err != nil {
			st.Close()
			b.Fatalf("AddWorkspace: %v", err)
		}
		sess, err := st.CreateSession(protocol.SessionCreateParams{
			WorkspaceID: ws.ID,
			Provider:    protocol.ProviderCodex,
		})
		if err != nil {
			st.Close()
			b.Fatalf("CreateSession: %v", err)
		}
		res, _, _, _, err := st.StartUserTurn("bench-cli", protocol.TurnStartParams{
			SessionID: sess.ID,
			Input:     protocol.TurnInput{Text: "stream 1000 deltas"},
		})
		if err != nil {
			st.Close()
			b.Fatalf("StartUserTurn: %v", err)
		}
		b.StartTimer()

		// Post-fix pattern: delta-only event payloads with coalesced 4 KB items.payload checkpoints
		// committed in batched transactions via PersistStreamingBatchTx.
		const checkpointBytes = 4096
		type deltaPayload struct {
			Delta string `json:"delta"`
		}
		var (
			buf           strings.Builder
			batch         []PendingEvent
			lastCheckSize int
		)
		itemID := "item-stream-1"
		flushBatch := func(withCheckpoint bool) {
			if len(batch) == 0 {
				return
			}
			var cp *protocol.Item
			if withCheckpoint {
				lastCheckSize = buf.Len()
				itemPayload, _ := json.Marshal(protocol.MessagePayload{Text: buf.String()})
				cp = &protocol.Item{
					ID:        itemID,
					SessionID: sess.ID,
					TurnID:    res.Turn.ID,
					Kind:      protocol.ItemAssistantMessage,
					Status:    "streaming",
					Payload:   itemPayload,
				}
			}
			if _, err := st.PersistStreamingBatchTx(cp, batch); err != nil {
				b.Fatalf("PersistStreamingBatchTx: %v", err)
			}
			batch = batch[:0]
		}
		for d := 0; d < deltaCount; d++ {
			buf.WriteString(chunk)
			deltaBytes, _ := json.Marshal(deltaPayload{Delta: chunk})
			batch = append(batch, PendingEvent{
				SessionID: sess.ID,
				TurnID:    res.Turn.ID,
				ItemID:    itemID,
				Kind:      protocol.EventMessageDelta,
				Payload:   deltaBytes,
			})
			if d == 0 || buf.Len()-lastCheckSize >= checkpointBytes {
				flushBatch(true)
			}
		}
		flushBatch(false)
		finalPayload, _ := json.Marshal(protocol.MessagePayload{Text: buf.String()})
		if _, err := st.UpsertItemAndEventTx(protocol.Item{
			ID:        itemID,
			SessionID: sess.ID,
			TurnID:    res.Turn.ID,
			Kind:      protocol.ItemAssistantMessage,
			Status:    "completed",
			Payload:   finalPayload,
		}, protocol.EventMessageCompleted, nil); err != nil {
			b.Fatalf("UpsertItemAndEventTx(completed): %v", err)
		}

		b.StopTimer()
		var evBytes int64
		if err := st.db.QueryRow(
			`SELECT COALESCE(SUM(LENGTH(CAST(payload AS BLOB))), 0) FROM events WHERE session_id = ? AND kind = ?`,
			sess.ID, string(protocol.EventMessageDelta),
		).Scan(&evBytes); err != nil {
			st.Close()
			b.Fatalf("sum events payload bytes: %v", err)
		}
		totalEventsBytes += evBytes
		st.Close()
	}
	if b.N > 0 {
		b.ReportMetric(float64(totalEventsBytes)/float64(b.N), "events-bytes/op")
	}
}

func TestPersistStreamingBatchTxOrderingAndSnapshotReconstruction(t *testing.T) {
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
	res, _, _, _, err := st.StartUserTurn("cli", protocol.TurnStartParams{
		SessionID: sess.ID,
		Input:     protocol.TurnInput{Text: "hello"},
	})
	if err != nil {
		t.Fatalf("StartUserTurn: %v", err)
	}

	// 1. First delta inserts item row + delta event.
	initPayload, _ := json.Marshal(protocol.MessagePayload{Text: "part1-"})
	evs1, err := st.PersistStreamingBatchTx(&protocol.Item{
		ID:        "item-msg-1",
		SessionID: sess.ID,
		TurnID:    res.Turn.ID,
		Kind:      protocol.ItemAssistantMessage,
		Status:    "streaming",
		Payload:   initPayload,
	}, []PendingEvent{{
		SessionID: sess.ID,
		TurnID:    res.Turn.ID,
		ItemID:    "item-msg-1",
		Kind:      protocol.EventMessageDelta,
		Payload:   json.RawMessage(`{"delta":"part1-"}`),
	}})
	if err != nil || len(evs1) != 1 {
		t.Fatalf("PersistStreamingBatchTx initial: evs=%+v err=%v", evs1, err)
	}

	// 2. Intermediate deltas append ONLY to events (no items.payload update).
	evs2, err := st.PersistStreamingBatchTx(nil, []PendingEvent{
		{
			SessionID: sess.ID,
			TurnID:    res.Turn.ID,
			ItemID:    "item-msg-1",
			Kind:      protocol.EventMessageDelta,
			Payload:   json.RawMessage(`{"delta":"part2-"}`),
		},
		{
			SessionID: sess.ID,
			TurnID:    res.Turn.ID,
			ItemID:    "item-msg-1",
			Kind:      protocol.EventMessageDelta,
			Payload:   json.RawMessage(`{"delta":"part3"}`),
		},
	})
	if err != nil || len(evs2) != 2 {
		t.Fatalf("PersistStreamingBatchTx intermediate: evs=%+v err=%v", evs2, err)
	}
	if evs2[0].Seq != evs1[0].Seq+1 || evs2[1].Seq != evs1[0].Seq+2 {
		t.Fatalf("non-monotonic seq: %d -> %d -> %d", evs1[0].Seq, evs2[0].Seq, evs2[1].Seq)
	}

	// Verify raw items.payload on disk was NOT rewritten (still at checkpoint "part1-").
	var rawItemPayload string
	if err := st.db.QueryRow(`SELECT payload FROM items WHERE id = ?`, "item-msg-1").Scan(&rawItemPayload); err != nil {
		t.Fatalf("query raw item payload: %v", err)
	}
	var diskMsg protocol.MessagePayload
	if err := json.Unmarshal([]byte(rawItemPayload), &diskMsg); err != nil || diskMsg.Text != "part1-" {
		t.Fatalf("expected raw disk checkpoint to remain %q, got %q (err=%v)", "part1-", diskMsg.Text, err)
	}

	// Verify GetSessionSnapshotWithParams reconstructs full up-to-LastSeq text for reconnecting clients.
	snap, err := st.GetSessionSnapshotWithParams(protocol.SessionGetParams{SessionID: sess.ID})
	if err != nil {
		t.Fatalf("GetSessionSnapshotWithParams: %v", err)
	}
	if snap.LastSeq != evs2[1].Seq {
		t.Fatalf("snap.LastSeq=%d want %d", snap.LastSeq, evs2[1].Seq)
	}
	var found bool
	for _, it := range snap.Items {
		if it.ID == "item-msg-1" {
			found = true
			var mp protocol.MessagePayload
			if err := json.Unmarshal(it.Payload, &mp); err != nil || mp.Text != "part1-part2-part3" {
				t.Fatalf("reconstructed snapshot text = %q (err=%v), want %q", mp.Text, err, "part1-part2-part3")
			}
		}
	}
	if !found {
		t.Fatal("streaming item missing from snapshot")
	}

	// Verify ListEventsAfter preserves strict ascending order.
	listed, err := st.ListEventsAfter(sess.ID, evs1[0].Seq-1, 10)
	if err != nil || len(listed) != 3 {
		t.Fatalf("ListEventsAfter: len=%d err=%v", len(listed), err)
	}
	for i := 1; i < len(listed); i++ {
		if listed[i].Seq != listed[i-1].Seq+1 {
			t.Fatalf("ListEventsAfter seq gap at %d: %d -> %d", i, listed[i-1].Seq, listed[i].Seq)
		}
	}
}
