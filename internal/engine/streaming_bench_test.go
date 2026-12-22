package engine

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/storage"
)

type streamBenchAdapter struct {
	provider   protocol.Provider
	deltaCount int
	chunk      string
}

func (a *streamBenchAdapter) Provider() protocol.Provider { return a.provider }
func (a *streamBenchAdapter) Capabilities() protocol.Capabilities {
	return protocol.Capabilities{
		PermissionModes: []protocol.PermissionMode{protocol.PermReadOnly, protocol.PermAsk, protocol.PermWorkspaceWrite},
		Provider:        a.provider,
		Available:       true,
		Streaming:       true,
	}
}
func (a *streamBenchAdapter) Start(_ context.Context, _ harness.StartOptions) (harness.Session, error) {
	return &streamBenchSession{
		events:     make(chan harness.Event, 2048),
		deltaCount: a.deltaCount,
		chunk:      a.chunk,
	}, nil
}
func (a *streamBenchAdapter) Resume(ctx context.Context, opts harness.ResumeOptions) (harness.Session, error) {
	return a.Start(ctx, opts.StartOptions)
}

type streamBenchSession struct {
	events     chan harness.Event
	deltaCount int
	chunk      string
}

func (s *streamBenchSession) ProviderSessionID() string    { return "bench-sess" }
func (s *streamBenchSession) Events() <-chan harness.Event { return s.events }
func (s *streamBenchSession) Cancel(context.Context) error { return nil }
func (s *streamBenchSession) RespondApproval(context.Context, string, bool) error {
	return nil
}
func (s *streamBenchSession) Close() error {
	close(s.events)
	return nil
}
func (s *streamBenchSession) Prompt(_ context.Context, _ harness.PromptInput) error {
	go func() {
		for i := 0; i < s.deltaCount; i++ {
			s.events <- harness.Event{Kind: harness.EventMessageDelta, ItemID: "bench-msg", Text: s.chunk}
		}
		s.events <- harness.Event{Kind: harness.EventMessageCompleted, ItemID: "bench-msg"}
		s.events <- harness.Event{Kind: harness.EventTurnCompleted}
	}()
	return nil
}

func BenchmarkEngineStreaming1000Deltas(b *testing.B) {
	const (
		deltaCount = 1000
		chunk      = "0123456789abcdefghij" // 20 bytes
	)

	var totalEventsBytes int64
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		ad := &streamBenchAdapter{
			provider:   protocol.ProviderCodex,
			deltaCount: deltaCount,
			chunk:      chunk,
		}
		eng, err := Open(Config{
			DataDir:  b.TempDir(),
			Adapters: []harness.Adapter{ad},
		})
		if err != nil {
			b.Fatalf("Open: %v", err)
		}
		ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{RootPath: b.TempDir()})
		if err != nil {
			_ = eng.Close()
			b.Fatalf("AddWorkspace: %v", err)
		}
		sess, err := eng.CreateSession(protocol.SessionCreateParams{
			WorkspaceID: ws.ID,
			Provider:    protocol.ProviderCodex,
		})
		if err != nil {
			_ = eng.Close()
			b.Fatalf("CreateSession: %v", err)
		}
		sub, err := eng.Subscribe(sess.ID, 0)
		if err != nil {
			_ = eng.Close()
			b.Fatalf("Subscribe: %v", err)
		}
		b.StartTimer()

		if _, err := eng.StartTurn(context.Background(), "bench-cli", protocol.TurnStartParams{
			SessionID: sess.ID,
			Input:     protocol.TurnInput{Text: "go"},
		}); err != nil {
			b.Fatalf("StartTurn: %v", err)
		}

		deadline := time.After(30 * time.Second)
	waitDone:
		for {
			select {
			case ev, ok := <-sub.Events:
				if !ok {
					b.Fatalf("subscription closed early (evicted=%v)", sub.Evicted())
				}
				if ev.Kind == protocol.EventTurnFinished {
					break waitDone
				}
			case <-deadline:
				b.Fatal("timed out waiting for streaming turn")
			}
		}

		b.StopTimer()
		sub.Close()
		var evBytes int64
		var afterSeq int64
		for {
			evs, err := eng.Store().ListEventsAfter(sess.ID, afterSeq, 500)
			if err != nil {
				_ = eng.Close()
				b.Fatalf("ListEventsAfter: %v", err)
			}
			for _, ev := range evs {
				if ev.Kind == protocol.EventMessageDelta {
					evBytes += int64(len(ev.Payload))
				}
				afterSeq = ev.Seq
			}
			if len(evs) < 500 {
				break
			}
		}
		totalEventsBytes += evBytes
		_ = eng.Close()
	}
	if b.N > 0 {
		b.ReportMetric(float64(totalEventsBytes)/float64(b.N), "events-bytes/op")
	}
}

type scriptedStreamAdapter struct {
	provider protocol.Provider
	onPrompt func(s *scriptedStreamSession, input harness.PromptInput)
}

func (a *scriptedStreamAdapter) Provider() protocol.Provider { return a.provider }
func (a *scriptedStreamAdapter) Capabilities() protocol.Capabilities {
	return protocol.Capabilities{
		PermissionModes: []protocol.PermissionMode{protocol.PermReadOnly, protocol.PermAsk, protocol.PermWorkspaceWrite},
		Provider:        a.provider,
		Available:       true,
		Cancel:          true,
		Streaming:       true,
	}
}
func (a *scriptedStreamAdapter) Start(_ context.Context, _ harness.StartOptions) (harness.Session, error) {
	return &scriptedStreamSession{
		events:   make(chan harness.Event, 128),
		cancelCh: make(chan struct{}, 1),
		onPrompt: a.onPrompt,
	}, nil
}
func (a *scriptedStreamAdapter) Resume(ctx context.Context, opts harness.ResumeOptions) (harness.Session, error) {
	return a.Start(ctx, opts.StartOptions)
}

type scriptedStreamSession struct {
	events   chan harness.Event
	cancelCh chan struct{}
	onPrompt func(s *scriptedStreamSession, input harness.PromptInput)
	closed   bool
}

func (s *scriptedStreamSession) ProviderSessionID() string    { return "scripted-sess" }
func (s *scriptedStreamSession) Events() <-chan harness.Event { return s.events }
func (s *scriptedStreamSession) RespondApproval(context.Context, string, bool) error {
	return nil
}
func (s *scriptedStreamSession) Cancel(context.Context) error {
	select {
	case s.cancelCh <- struct{}{}:
	default:
	}
	return nil
}
func (s *scriptedStreamSession) Close() error {
	if !s.closed {
		s.closed = true
		close(s.events)
	}
	return nil
}
func (s *scriptedStreamSession) Prompt(_ context.Context, input harness.PromptInput) error {
	go s.onPrompt(s, input)
	return nil
}

// TestStreamingDeltasOmitFullAccumulatedText is a regression test ensuring EventThinkingDelta and
// EventMessageDelta rows persisted in SQLite and broadcast to subscribers contain only incremental
// "delta" payloads and never serialize full accumulated "text".
func TestStreamingDeltasOmitFullAccumulatedText(t *testing.T) {
	thinkChunks := []string{"step 1: ", "analyze ", "the problem."}
	msgChunks := []string{"Hello, ", "incremental ", "streaming ", "world!"}

	ad := &scriptedStreamAdapter{
		provider: protocol.ProviderCodex,
		onPrompt: func(s *scriptedStreamSession, _ harness.PromptInput) {
			for _, c := range thinkChunks {
				s.events <- harness.Event{Kind: harness.EventThinkingDelta, ItemID: "th1", Text: c}
			}
			s.events <- harness.Event{Kind: harness.EventThinkingCompleted, ItemID: "th1"}
			for _, c := range msgChunks {
				s.events <- harness.Event{Kind: harness.EventMessageDelta, ItemID: "m1", Text: c}
			}
			s.events <- harness.Event{Kind: harness.EventMessageCompleted, ItemID: "m1"}
			s.events <- harness.Event{Kind: harness.EventTurnCompleted}
		},
	}

	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{RootPath: t.TempDir()})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderCodex})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	sub, err := eng.Subscribe(sess.ID, 0)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Close()

	if _, err := eng.StartTurn(context.Background(), "cli-1", protocol.TurnStartParams{
		SessionID: sess.ID,
		Input:     protocol.TurnInput{Text: "go"},
	}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}

	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev := <-sub.Events:
			if ev.Kind == protocol.EventThinkingDelta || ev.Kind == protocol.EventMessageDelta {
				assertDeltaOnlyPayload(t, "live", ev)
			}
			if ev.Kind == protocol.EventTurnFinished {
				goto verifyDB
			}
		case <-deadline:
			t.Fatal("timed out waiting for turn to finish")
		}
	}

verifyDB:
	events, err := eng.Store().ListEventsAfter(sess.ID, 0, 500)
	if err != nil {
		t.Fatalf("ListEventsAfter: %v", err)
	}
	var gotThink, gotMsg strings.Builder
	var thinkCount, msgCount int
	for _, ev := range events {
		switch ev.Kind {
		case protocol.EventThinkingDelta:
			thinkCount++
			gotThink.WriteString(assertDeltaOnlyPayload(t, "sqlite", ev))
		case protocol.EventMessageDelta:
			msgCount++
			gotMsg.WriteString(assertDeltaOnlyPayload(t, "sqlite", ev))
		}
	}
	if thinkCount != len(thinkChunks) || gotThink.String() != strings.Join(thinkChunks, "") {
		t.Fatalf("thinking deltas mismatch: count=%d text=%q", thinkCount, gotThink.String())
	}
	if msgCount != len(msgChunks) || gotMsg.String() != strings.Join(msgChunks, "") {
		t.Fatalf("message deltas mismatch: count=%d text=%q", msgCount, gotMsg.String())
	}

	snap, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID})
	if err != nil {
		t.Fatalf("GetSessionSnapshot: %v", err)
	}
	var seenThink, seenMsg bool
	for _, it := range snap.Items {
		var mp protocol.MessagePayload
		_ = json.Unmarshal(it.Payload, &mp)
		if it.Kind == protocol.ItemThinking {
			seenThink = true
			if it.Status != "completed" || mp.Text != strings.Join(thinkChunks, "") {
				t.Fatalf("final thinking item mismatch: status=%q text=%q", it.Status, mp.Text)
			}
		}
		if it.Kind == protocol.ItemAssistantMessage {
			seenMsg = true
			if it.Status != "completed" || mp.Text != strings.Join(msgChunks, "") {
				t.Fatalf("final assistant item mismatch: status=%q text=%q", it.Status, mp.Text)
			}
		}
	}
	if !seenThink || !seenMsg {
		t.Fatalf("expected both thinking and assistant items, got think=%v msg=%v", seenThink, seenMsg)
	}
}

func assertDeltaOnlyPayload(t *testing.T, source string, ev protocol.SessionEvent) string {
	t.Helper()
	var fields map[string]any
	if err := json.Unmarshal(ev.Payload, &fields); err != nil {
		t.Fatalf("%s %s seq=%d invalid JSON %q: %v", source, ev.Kind, ev.Seq, string(ev.Payload), err)
	}
	if _, hasText := fields["text"]; hasText {
		t.Fatalf("%s %s seq=%d must not serialize full accumulated text, got payload=%s", source, ev.Kind, ev.Seq, string(ev.Payload))
	}
	if len(fields) != 1 {
		t.Fatalf("%s %s seq=%d expected only delta field, got payload=%s", source, ev.Kind, ev.Seq, string(ev.Payload))
	}
	delta, ok := fields["delta"].(string)
	if !ok || delta == "" {
		t.Fatalf("%s %s seq=%d missing non-empty delta string in payload=%s", source, ev.Kind, ev.Seq, string(ev.Payload))
	}
	return delta
}

// TestStreamingCheckpointsAndTerminalFlushes verifies mid-stream snapshot+subscribe reconnect
// reconstruction and authoritative SQLite flushes on turn cancel, turn fail, and engine shutdown.
func TestStreamingCheckpointsAndTerminalFlushes(t *testing.T) {
	midReady := make(chan struct{}, 1)
	releaseMid := make(chan struct{})
	cancelReady := make(chan struct{}, 1)
	shutdownReady := make(chan struct{}, 1)
	shutdownHold := make(chan struct{})

	var promptNum int
	ad := &scriptedStreamAdapter{
		provider: protocol.ProviderCodex,
		onPrompt: func(s *scriptedStreamSession, _ harness.PromptInput) {
			promptNum++
			switch promptNum {
			case 1:
				s.events <- harness.Event{Kind: harness.EventMessageDelta, ItemID: "m-reconn", Text: "alpha-"}
				s.events <- harness.Event{Kind: harness.EventMessageDelta, ItemID: "m-reconn", Text: "beta-"}
				midReady <- struct{}{}
				<-releaseMid
				s.events <- harness.Event{Kind: harness.EventMessageDelta, ItemID: "m-reconn", Text: "gamma"}
				s.events <- harness.Event{Kind: harness.EventMessageCompleted, ItemID: "m-reconn"}
				s.events <- harness.Event{Kind: harness.EventTurnCompleted}
			case 2:
				s.events <- harness.Event{Kind: harness.EventThinkingDelta, ItemID: "th-cancel", Text: "plan-1 "}
				s.events <- harness.Event{Kind: harness.EventThinkingDelta, ItemID: "th-cancel", Text: "plan-2"}
				s.events <- harness.Event{Kind: harness.EventMessageDelta, ItemID: "m-cancel", Text: "partial-1 "}
				s.events <- harness.Event{Kind: harness.EventMessageDelta, ItemID: "m-cancel", Text: "partial-2"}
				cancelReady <- struct{}{}
				<-s.cancelCh
				s.events <- harness.Event{Kind: harness.EventTurnCancelled}
			case 3:
				s.events <- harness.Event{Kind: harness.EventMessageDelta, ItemID: "m-fail", Text: "before-"}
				s.events <- harness.Event{Kind: harness.EventMessageDelta, ItemID: "m-fail", Text: "error"}
				s.events <- harness.Event{Kind: harness.EventTurnFailed, Error: "boom"}
			case 4:
				s.events <- harness.Event{Kind: harness.EventMessageDelta, ItemID: "m-shut", Text: "saved-on-"}
				s.events <- harness.Event{Kind: harness.EventMessageDelta, ItemID: "m-shut", Text: "shutdown"}
				shutdownReady <- struct{}{}
				<-shutdownHold
			}
		},
	}

	dataDir := t.TempDir()
	eng, err := Open(Config{DataDir: dataDir, Adapters: []harness.Adapter{ad}})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	// Make mid-stream checkpoints very infrequent so every case below exercises uncheckpointed deltas.
	eng.streamCheckpointBytes = 1 << 20
	eng.streamCheckpointInterval = time.Hour

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{RootPath: t.TempDir()})
	if err != nil {
		_ = eng.Close()
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderCodex})
	if err != nil {
		_ = eng.Close()
		t.Fatalf("CreateSession: %v", err)
	}

	// 1. Mid-stream reconnect: snapshot + Subscribe(afterSeq = snap.LastSeq) reconstructs exact message.
	if _, err := eng.StartTurn(context.Background(), "cli", protocol.TurnStartParams{
		SessionID: sess.ID, Input: protocol.TurnInput{Text: "mid-reconnect"},
	}); err != nil {
		_ = eng.Close()
		t.Fatalf("StartTurn mid-reconnect: %v", err)
	}
	<-midReady
	// Wait until both pre-release deltas are persisted.
	var snap protocol.SessionSnapshot
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap, err = eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID})
		if err == nil && lastItemText(snap.Items, protocol.ItemAssistantMessage) == "alpha-beta-" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := lastItemText(snap.Items, protocol.ItemAssistantMessage); got != "alpha-beta-" {
		_ = eng.Close()
		t.Fatalf("mid-stream snapshot text = %q, want %q", got, "alpha-beta-")
	}
	sub, err := eng.Subscribe(sess.ID, snap.LastSeq)
	if err != nil {
		_ = eng.Close()
		t.Fatalf("Subscribe after snapshot: %v", err)
	}
	close(releaseMid)
	var rebuilt strings.Builder
	rebuilt.WriteString(lastItemText(snap.Items, protocol.ItemAssistantMessage))
	for {
		select {
		case ev := <-sub.Events:
			if ev.Kind == protocol.EventMessageDelta {
				rebuilt.WriteString(assertDeltaOnlyPayload(t, "reconnect", ev))
			}
			if ev.Kind == protocol.EventTurnFinished {
				goto checkReconnect
			}
		case <-time.After(3 * time.Second):
			sub.Close()
			_ = eng.Close()
			t.Fatal("timed out waiting for mid-reconnect turn")
		}
	}
checkReconnect:
	sub.Close()
	if rebuilt.String() != "alpha-beta-gamma" {
		_ = eng.Close()
		t.Fatalf("reconnected transcript = %q, want %q", rebuilt.String(), "alpha-beta-gamma")
	}

	// 2. Turn cancellation flushes both open thinking and assistant message items.
	subCancel, err := eng.Subscribe(sess.ID, 0)
	if err != nil {
		_ = eng.Close()
		t.Fatalf("Subscribe cancel: %v", err)
	}
	if _, err := eng.StartTurn(context.Background(), "cli", protocol.TurnStartParams{
		SessionID: sess.ID, Input: protocol.TurnInput{Text: "cancel-mid"},
	}); err != nil {
		subCancel.Close()
		_ = eng.Close()
		t.Fatalf("StartTurn cancel-mid: %v", err)
	}
	<-cancelReady
	// Wait until deltas are ingested before cancelling.
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		s2, _ := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID})
		if lastItemText(s2.Items, protocol.ItemAssistantMessage) == "partial-1 partial-2" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := eng.CancelTurn(context.Background(), sess.ID, ""); err != nil {
		subCancel.Close()
		_ = eng.Close()
		t.Fatalf("CancelTurn: %v", err)
	}
	for {
		select {
		case ev := <-subCancel.Events:
			if ev.Kind == protocol.EventTurnCancelled {
				goto checkCancel
			}
		case <-time.After(3 * time.Second):
			subCancel.Close()
			_ = eng.Close()
			t.Fatal("timed out waiting for EventTurnCancelled")
		}
	}
checkCancel:
	subCancel.Close()
	snapCancel, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID})
	if err != nil {
		_ = eng.Close()
		t.Fatalf("GetSessionSnapshot cancel: %v", err)
	}
	if got := lastItemText(snapCancel.Items, protocol.ItemThinking); got != "plan-1 plan-2" {
		_ = eng.Close()
		t.Fatalf("cancelled thinking text = %q, want %q", got, "plan-1 plan-2")
	}
	if got := lastItemText(snapCancel.Items, protocol.ItemAssistantMessage); got != "partial-1 partial-2" {
		_ = eng.Close()
		t.Fatalf("cancelled message text = %q, want %q", got, "partial-1 partial-2")
	}

	// 3. Turn failure flushes full accumulated text.
	subFail, err := eng.Subscribe(sess.ID, snapCancel.LastSeq)
	if err != nil {
		_ = eng.Close()
		t.Fatalf("Subscribe fail: %v", err)
	}
	if _, err := eng.StartTurn(context.Background(), "cli", protocol.TurnStartParams{
		SessionID: sess.ID, Input: protocol.TurnInput{Text: "fail-mid"},
	}); err != nil {
		subFail.Close()
		_ = eng.Close()
		t.Fatalf("StartTurn fail-mid: %v", err)
	}
	for {
		select {
		case ev := <-subFail.Events:
			if ev.Kind == protocol.EventTurnFailed {
				goto checkFail
			}
		case <-time.After(3 * time.Second):
			subFail.Close()
			_ = eng.Close()
			t.Fatal("timed out waiting for EventTurnFailed")
		}
	}
checkFail:
	subFail.Close()
	snapFail, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID})
	if err != nil {
		_ = eng.Close()
		t.Fatalf("GetSessionSnapshot fail: %v", err)
	}
	if got := lastItemText(snapFail.Items, protocol.ItemAssistantMessage); got != "before-error" {
		_ = eng.Close()
		t.Fatalf("failed message text = %q, want %q", got, "before-error")
	}

	// 4. Engine shutdown mid-stream flushes full accumulated text to SQLite before closing.
	if _, err := eng.StartTurn(context.Background(), "cli", protocol.TurnStartParams{
		SessionID: sess.ID, Input: protocol.TurnInput{Text: "shutdown-mid"},
	}); err != nil {
		_ = eng.Close()
		t.Fatalf("StartTurn shutdown-mid: %v", err)
	}
	<-shutdownReady
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		s3, _ := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID})
		if lastItemText(s3.Items, protocol.ItemAssistantMessage) == "saved-on-shutdown" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	close(shutdownHold)
	if err := eng.Close(); err != nil {
		t.Fatalf("Engine.Close: %v", err)
	}

	// Reopen SQLite directly and verify the flushed item is persisted as completed with full text.
	st, err := storage.Open(filepath.Join(dataDir, "engine.db"))
	if err != nil {
		t.Fatalf("reopen storage: %v", err)
	}
	defer st.Close()
	snapAfter, err := st.GetSessionSnapshotWithParams(protocol.SessionGetParams{SessionID: sess.ID})
	if err != nil {
		t.Fatalf("GetSessionSnapshotWithParams after shutdown: %v", err)
	}
	var lastMsg protocol.Item
	for _, it := range snapAfter.Items {
		if it.Kind == protocol.ItemAssistantMessage {
			lastMsg = it
		}
	}
	var mp protocol.MessagePayload
	_ = json.Unmarshal(lastMsg.Payload, &mp)
	if lastMsg.Status != "completed" || mp.Text != "saved-on-shutdown" {
		t.Fatalf("shutdown flush mismatch: status=%q text=%q", lastMsg.Status, mp.Text)
	}
}

func lastItemText(items []protocol.Item, kind protocol.ItemKind) string {
	var text string
	for _, it := range items {
		if it.Kind != kind {
			continue
		}
		var mp protocol.MessagePayload
		if json.Unmarshal(it.Payload, &mp) == nil {
			text = mp.Text
		}
	}
	return text
}
