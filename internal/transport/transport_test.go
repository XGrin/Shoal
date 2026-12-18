package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/engine"
	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/rpcclient"
	"github.com/coder/websocket"
)

type stubAdapter struct {
	release  chan struct{}
	steer    bool
	provider protocol.Provider
	steerErr func() error // when set, Steer answers this instead of taking the message
}

func (a stubAdapter) Provider() protocol.Provider {
	if a.provider == "" {
		return protocol.ProviderCodex
	}
	return a.provider
}
func (a stubAdapter) Capabilities() protocol.Capabilities {
	return protocol.Capabilities{PermissionModes: []protocol.PermissionMode{protocol.PermAsk, protocol.PermWorkspaceWrite}, Provider: a.Provider(), Available: true, Streaming: true, Approvals: true, Cancel: true, Steer: a.steer}
}
func (a stubAdapter) Start(_ context.Context, _ harness.StartOptions) (harness.Session, error) {
	release := a.release
	if release == nil {
		release = make(chan struct{})
		close(release)
	}
	return &stubSession{events: make(chan harness.Event, 32), approvalCh: make(chan bool, 1), release: release, steerErr: a.steerErr}, nil
}
func (a stubAdapter) Resume(ctx context.Context, opts harness.ResumeOptions) (harness.Session, error) {
	return a.Start(ctx, opts.StartOptions)
}

type stubSession struct {
	events     chan harness.Event
	approvalCh chan bool
	release    chan struct{}
	closeMu    sync.Mutex
	closed     bool
	steers     []string
	steerErr   func() error
}

func (s *stubSession) ProviderSessionID() string    { return "stub-1" }
func (s *stubSession) Events() <-chan harness.Event { return s.events }

// emit sends while the session is open. A prompt goroutine can still be emitting when the
// engine closes the session, as real processes are still writing when they are torn down;
// its remaining events are dropped instead of panicking on the closed channel.
func (s *stubSession) emit(ev harness.Event) {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	if !s.closed {
		s.events <- ev
	}
}
func (s *stubSession) Cancel(_ context.Context) error { return nil }
func (s *stubSession) Steer(_ context.Context, text string) error {
	if s.steerErr != nil {
		return s.steerErr()
	}
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	s.steers = append(s.steers, text)
	return nil
}
func (s *stubSession) RespondApproval(_ context.Context, _ string, approve bool) error {
	s.approvalCh <- approve
	return nil
}
func (s *stubSession) Close() error {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	if !s.closed {
		s.closed = true
		close(s.events)
	}
	return nil
}
func (s *stubSession) Prompt(ctx context.Context, input harness.PromptInput) error {
	go func() {
		s.emit(harness.Event{
			Kind: harness.EventApprovalRequested,
			Approval: &harness.ApprovalRequest{
				CorrelationID: "c1",
				ToolName:      "Bash",
				Command:       input.Text,
				Risk:          "medium",
			},
		})
		ok := <-s.approvalCh
		// Hold the outcome until the test has disconnected, so the Engine finishes the turn
		// with no client attached.
		select {
		case <-s.release:
		case <-ctx.Done():
			return
		}
		msg := "denied"
		if ok {
			msg = "ran:" + input.Text
		}
		s.emit(harness.Event{Kind: harness.EventMessageDelta, ItemID: "m1", Text: msg})
		s.emit(harness.Event{Kind: harness.EventMessageCompleted, ItemID: "m1", Text: msg})
		s.emit(harness.Event{Kind: harness.EventTurnCompleted})
	}()
	return nil
}

func TestTransportSecurityEndToEndDisconnectCatchupAndRevocation(t *testing.T) {
	release := make(chan struct{})
	eng, err := engine.Open(engine.Config{
		DataDir:  t.TempDir(),
		Adapters: []harness.Adapter{stubAdapter{release: release}},
	})
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer eng.Close()

	tokens := NewTokenStore()
	tok, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	const clientID = "test-cli"
	tokens.AddHash(clientID, "test-cli", HashToken(tok))

	srv := NewServer(eng, tokens, ServerOptions{LoopbackOnly: true})
	wsURL, err := srv.Start("127.0.0.1:0")
	if err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	defer srv.Close(context.Background())

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 1. Missing token rejected (401)
	if _, resp, err := websocket.Dial(ctx, wsURL, nil); err == nil || (resp != nil && resp.StatusCode != http.StatusUnauthorized) {
		t.Fatalf("expected 401 without token, got err=%v resp=%v", err, resp)
	}

	// 2. Wrong token rejected (401)
	if _, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer wrong-token"}},
	}); err == nil || (resp != nil && resp.StatusCode != http.StatusUnauthorized) {
		t.Fatalf("expected 401 with bad token, got err=%v resp=%v", err, resp)
	}

	// 3. Cross-origin browser Origin header rejected (403)
	if _, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{
			"Authorization": []string{"Bearer " + tok},
			"Origin":        []string{"https://evil.example"},
		},
	}); err == nil || (resp != nil && resp.StatusCode != http.StatusForbidden) {
		t.Fatalf("expected 403 for cross-origin header, got err=%v resp=%v", err, resp)
	}

	// 4. Authenticated RPC + version mismatch check
	c, err := rpcclient.Dial(ctx, wsURL, tok)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}

	var rpcErr *protocol.RPCError
	if _, err := c.Hello(ctx, protocol.HelloParams{ProtocolMajor: 99}); !errors.As(err, &rpcErr) || rpcErr.Code != protocol.ErrCodeVersionMismatch {
		t.Fatalf("expected ErrCodeVersionMismatch, got %v", err)
	}

	for _, params := range []protocol.HelloParams{{}, {ProtocolMajor: 1, ProtocolMinor: 11}, {ProtocolMajor: protocol.ProtocolMajor, ProtocolMinor: protocol.ProtocolMinor + 1}} {
		if err := c.Call(ctx, protocol.MethodSystemHello, params, &protocol.HelloResult{}); !errors.As(err, &rpcErr) || rpcErr.Code != protocol.ErrCodeVersionMismatch {
			t.Fatalf("mismatched hello %+v: %v", params, err)
		}
	}
	hello, err := c.Hello(ctx, protocol.HelloParams{ClientName: "shoal-test"})
	if err != nil || hello.EngineID != eng.EngineID() {
		t.Fatalf("Hello failed: %+v err=%v", hello, err)
	}

	ws, err := c.AddWorkspace(ctx, protocol.WorkspaceAddParams{Name: "Shoal", RootPath: t.TempDir()})
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := c.CreateSession(ctx, protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderCodex,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, err := c.Subscribe(ctx, sess.ID, 0); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	// Base64 expands this file beyond the ordinary 4 MiB RPC frame.
	pdf := append([]byte("%PDF-1.7\n"), bytes.Repeat([]byte{0xff}, 4<<20)...)
	pdf = append(pdf, []byte("\n%%EOF\n")...)
	var pdfPath string
	if _, err := c.StartTurn(ctx, protocol.TurnStartParams{
		SessionID: sess.ID,
		RequestID: "op-1",
		Input:     protocol.TurnInput{Text: "echo ok", Attachments: []protocol.Attachment{{Name: "report.pdf", MIME: protocol.FileMIME, Data: pdf}}},
	}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}

	// Wait for approval.requested, approve, then IMMEDIATELY disconnect client!
	var seqBeforeDisconnect int64
	for {
		ev := <-c.Events()
		seqBeforeDisconnect = ev.Seq
		if ev.Kind == protocol.EventApprovalRequested {
			snap, err := c.GetSession(ctx, protocol.SessionGetParams{SessionID: sess.ID})
			if err != nil || len(snap.PendingApprovals) != 1 {
				t.Fatalf("GetSession pending approval: %+v err=%v", snap.PendingApprovals, err)
			}
			_, listed, ok := strings.Cut(snap.PendingApprovals[0].Command, "Attached files (local files — open them to view):\n- ")
			if !ok {
				t.Fatal("missing file reference in provider prompt")
			}
			pdfPath, _, _ = strings.Cut(listed, "\n")
			if filepath.Base(pdfPath) != "1-report.pdf" {
				t.Fatalf("staged under %q", pdfPath)
			}
			if got, err := os.ReadFile(pdfPath); err != nil || !bytes.Equal(got, pdf) {
				t.Fatalf("file unavailable during approval: %v", err)
			}
			if _, err := c.RespondApproval(ctx, protocol.ApprovalRespondParams{
				SessionID:  sess.ID,
				ApprovalID: snap.PendingApprovals[0].ID,
				Approve:    true,
			}); err != nil {
				t.Fatalf("RespondApproval: %v", err)
			}
			break
		}
	}
	_ = c.Close()
	close(release)

	// Reconnect and catch up from seqBeforeDisconnect -> Engine MUST have finished the turn despite disconnect!
	c2, err := rpcclient.Dial(ctx, wsURL, tok)
	if err != nil {
		t.Fatalf("reconnect Dial: %v", err)
	}
	defer c2.Close()
	if _, err := c2.Subscribe(ctx, sess.ID, seqBeforeDisconnect); err != nil {
		t.Fatalf("catchup Subscribe: %v", err)
	}
	sawFinished := false
	for !sawFinished {
		select {
		case ev := <-c2.Events():
			if ev.Kind == protocol.EventTurnFinished {
				sawFinished = true
			}
		case <-ctx.Done():
			t.Fatal("timed out waiting for caught-up turn.finished after reconnect")
		}
	}

	// The finished turn's events are replayed as soon as they are stored; the
	// Engine drops the staged file as it publishes them, a moment later.
	for deadline := time.Now().Add(3 * time.Second); ; {
		if _, err := os.Stat(pdfPath); os.IsNotExist(err) {
			break
		} else if !time.Now().Before(deadline) {
			t.Fatalf("file retained after turn: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	// 5. Revoking token disconnects live client and blocks subsequent Dial.
	tokens.Revoke(clientID)
	select {
	case _, open := <-c2.Events():
		if open {
			// Drain until closed
			for range c2.Events() {
			}
		}
	case <-time.After(2 * time.Second):
		t.Fatal("revoked client was not disconnected")
	}
	if _, err := rpcclient.Dial(ctx, wsURL, tok); err == nil {
		t.Fatal("expected Dial with revoked token to fail")
	}

	// 6. Verify DNS rebinding Host header is rejected on loopback listener.
	if _, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		Host:       "evil.attacker.example:1234",
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + tok}},
	}); err == nil || (resp != nil && resp.StatusCode != http.StatusForbidden) {
		t.Fatalf("expected 403 for non-loopback Host header, got err=%v resp=%v", err, resp)
	}

	// 7. Verify LoadOrCreateTokenFile persists token and the local client ID survives restart.
	tokFile := t.TempDir() + "/engine.token"
	t1, err := LoadOrCreateTokenFile(tokFile)
	if err != nil || len(t1) < 32 {
		t.Fatalf("LoadOrCreateTokenFile create: err=%v len=%d", err, len(t1))
	}
	t2, err := LoadOrCreateTokenFile(tokFile)
	if err != nil || t2 != t1 {
		t.Fatalf("LoadOrCreateTokenFile reload mismatch: err=%v", err)
	}
	tsA, tsB := NewTokenStore(), NewTokenStore()
	if tsA.AddLocalOnlyToken("a", t1) != tsB.AddLocalOnlyToken("b", t2) {
		t.Fatal("expected deterministic clientID across restarts for same bearer token")
	}
}

// A connection subscribed to a session receives its lifecycle events through that
// subscription only, in sequence order. Sending the broadcast copy as well lets it overtake
// the subscription's backlog, and a client reads the resulting sequence gap as lost events
// and replaces live delivery with a snapshot, which never reports in-flight transcript items.
func TestLifecycleBroadcastSkipsSubscribedConnections(t *testing.T) {
	eng, err := engine.Open(engine.Config{
		DataDir:  t.TempDir(),
		Adapters: []harness.Adapter{stubAdapter{}},
	})
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer eng.Close()

	tokens := NewTokenStore()
	tok, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	tokens.AddHash("test-cli", "test-cli", HashToken(tok))
	srv := NewServer(eng, tokens, ServerOptions{LoopbackOnly: true})
	wsURL, err := srv.Start("127.0.0.1:0")
	if err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	defer srv.Close(context.Background())

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	subscribed, err := rpcclient.Dial(ctx, wsURL, tok)
	if err != nil {
		t.Fatalf("Dial subscribed: %v", err)
	}
	defer subscribed.Close()
	bystander, err := rpcclient.Dial(ctx, wsURL, tok)
	if err != nil {
		t.Fatalf("Dial bystander: %v", err)
	}
	defer bystander.Close()
	sess, err := bystander.CreateSession(ctx, protocol.SessionCreateParams{Provider: protocol.ProviderCodex})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, err := subscribed.Subscribe(ctx, sess.ID, 0); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	// Both clients keep draining: an undrained event channel blocks RPC responses.
	var mu sync.Mutex
	received := map[*rpcclient.Client][]protocol.SessionEvent{}
	for _, c := range []*rpcclient.Client{subscribed, bystander} {
		go func(c *rpcclient.Client) {
			for ev := range c.Events() {
				mu.Lock()
				received[c] = append(received[c], ev)
				mu.Unlock()
			}
		}(c)
	}
	has := func(events []protocol.SessionEvent, kind protocol.EventKind) bool {
		for _, ev := range events {
			if ev.SessionID == sess.ID && ev.Kind == kind {
				return true
			}
		}
		return false
	}

	if _, err := bystander.StartTurn(ctx, protocol.TurnStartParams{SessionID: sess.ID, RequestID: "turn-1", Input: protocol.TurnInput{Text: "hello"}}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	for _, c := range []*rpcclient.Client{subscribed, bystander} {
		for {
			mu.Lock()
			done := has(received[c], protocol.EventTurnStarted)
			mu.Unlock()
			if done {
				break
			}
			select {
			case <-ctx.Done():
				t.Fatal("timed out waiting for turn.started")
			case <-time.After(10 * time.Millisecond):
			}
		}
	}

	func() {
		mu.Lock()
		defer mu.Unlock()
		if !has(received[bystander], protocol.EventTurnAccepted) {
			t.Error("connection without a subscription did not receive the turn.accepted broadcast")
		}
		if has(received[bystander], protocol.EventMessageCreated) {
			t.Error("connection without a subscription received transcript event message.created")
		}
		if !has(received[subscribed], protocol.EventMessageCreated) {
			t.Error("subscribed connection did not receive transcript event message.created")
		}
		counts := map[protocol.EventKind]int{}
		var lastSeq int64
		for _, ev := range received[subscribed] {
			if ev.SessionID != sess.ID || !protocol.IsLifecycleEvent(ev.Kind) {
				continue
			}
			counts[ev.Kind]++
			if ev.Seq <= lastSeq {
				t.Errorf("subscribed connection received %s (seq %d) after seq %d; lifecycle events must arrive once, in sequence", ev.Kind, ev.Seq, lastSeq)
			}
			lastSeq = ev.Seq
		}
		for _, kind := range []protocol.EventKind{protocol.EventTurnAccepted, protocol.EventTurnStarted} {
			if counts[kind] != 1 {
				t.Errorf("subscribed connection received %s %d times, want exactly once", kind, counts[kind])
			}
		}
	}()
}

// The window between the Engine registering a session.subscribe subscription and the connection
// recording it is closed as well: a connection still subscribing is skipped by lifecycle
// broadcasts, since the subscription's replay and live queue already carry every event from
// then on. Otherwise the direct copy is enqueued ahead of the replay, and a client reads the
// sequence gap as lost events and falls back to a snapshot.
func TestLifecycleBroadcastSkipsConnectionSubscribing(t *testing.T) {
	eng, err := engine.Open(engine.Config{
		DataDir:  t.TempDir(),
		Adapters: []harness.Adapter{stubAdapter{}},
	})
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer eng.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	tokens := NewTokenStore()
	tok, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	tokens.AddHash("test-cli", "test-cli", HashToken(tok))
	srv := NewServer(eng, tokens, ServerOptions{LoopbackOnly: true})
	// Hold the subscribing connection inside the window while the test publishes a turn.
	inWindow := make(chan struct{})
	resume := make(chan struct{})
	srv.subscribeRegistered = func() {
		close(inWindow)
		select {
		case <-resume:
		case <-ctx.Done():
		}
	}
	wsURL, err := srv.Start("127.0.0.1:0")
	if err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	defer srv.Close(context.Background())

	subscribed, err := rpcclient.Dial(ctx, wsURL, tok)
	if err != nil {
		t.Fatalf("Dial subscribed: %v", err)
	}
	defer subscribed.Close()
	bystander, err := rpcclient.Dial(ctx, wsURL, tok)
	if err != nil {
		t.Fatalf("Dial bystander: %v", err)
	}
	defer bystander.Close()
	sess, err := bystander.CreateSession(ctx, protocol.SessionCreateParams{Provider: protocol.ProviderCodex})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	// An Engine-side observer sees each event only once its broadcast has completed.
	observer, err := eng.Subscribe(sess.ID, 0)
	if err != nil {
		t.Fatalf("eng.Subscribe observer: %v", err)
	}
	defer observer.Close()

	// Both clients keep draining: an undrained event channel blocks RPC responses.
	var mu sync.Mutex
	received := map[*rpcclient.Client][]protocol.SessionEvent{}
	for _, c := range []*rpcclient.Client{subscribed, bystander} {
		go func(c *rpcclient.Client) {
			for ev := range c.Events() {
				mu.Lock()
				received[c] = append(received[c], ev)
				mu.Unlock()
			}
		}(c)
	}
	// receivedAll reports whether the subscribing client has seen every event the observer recorded.
	receivedAll := func(published []protocol.SessionEvent) bool {
		mu.Lock()
		defer mu.Unlock()
		got := map[int64]bool{}
		for _, ev := range received[subscribed] {
			if ev.SessionID == sess.ID {
				got[ev.Seq] = true
			}
		}
		for _, ev := range published {
			if !got[ev.Seq] {
				return false
			}
		}
		return true
	}

	subscribeErr := make(chan error, 1)
	go func() {
		_, err := subscribed.Subscribe(ctx, sess.ID, 0)
		subscribeErr <- err
	}()
	select {
	case <-inWindow:
	case <-ctx.Done():
		t.Fatal("timed out waiting for session.subscribe to register at the Engine")
	}

	// StartTurn publishes turn.accepted and message.created before returning and turn.started
	// right after from the turn goroutine; turn.started on the observer means every broadcast
	// of this phase has finished, all of it inside the window.
	if _, err := bystander.StartTurn(ctx, protocol.TurnStartParams{SessionID: sess.ID, RequestID: "turn-1", Input: protocol.TurnInput{Text: "hello"}}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	var published []protocol.SessionEvent
	for ev := range observer.Events {
		published = append(published, ev)
		if ev.Kind == protocol.EventTurnStarted {
			break
		}
	}
	close(resume)
	select {
	case err := <-subscribeErr:
		if err != nil {
			t.Fatalf("Subscribe: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for session.subscribe result")
	}
	// Only the subscription delivers message.created, so once everything published inside the
	// window has arrived the replay has run; a direct copy shows up as a duplicate or as a
	// lifecycle event ahead of the replay.
	for !receivedAll(published) {
		select {
		case <-ctx.Done():
			t.Fatal("timed out waiting for the turn's events")
		case <-time.After(10 * time.Millisecond):
		}
	}

	func() {
		mu.Lock()
		defer mu.Unlock()
		counts := map[protocol.EventKind]int{}
		var lastSeq int64
		for _, ev := range received[subscribed] {
			if ev.SessionID != sess.ID {
				continue
			}
			counts[ev.Kind]++
			if !protocol.IsLifecycleEvent(ev.Kind) {
				continue
			}
			if ev.Seq <= lastSeq {
				t.Errorf("subscribing connection received %s (seq %d) after seq %d; lifecycle events must arrive once, in sequence", ev.Kind, ev.Seq, lastSeq)
			}
			lastSeq = ev.Seq
		}
		for _, kind := range []protocol.EventKind{protocol.EventTurnAccepted, protocol.EventMessageCreated, protocol.EventTurnStarted} {
			if counts[kind] != 1 {
				t.Errorf("subscribing connection received %s %d times, want exactly once", kind, counts[kind])
			}
		}
	}()
}

// A subscription carries the events above its cursor only. One at or below the cursor is part
// of the snapshot the client took before subscribing, and a snapshot omits why a turn failed:
// the client recovers that from the turn.failed broadcast, which can be published after its seq
// has become the cursor of a subscribe request still in flight or already established. Such a
// connection must keep receiving the direct copy, or it never learns that the turn failed.
// Events above the cursor are still left to the subscription alone.
func TestLifecycleBroadcastReachesSubscribedConnectionAtCursor(t *testing.T) {
	eng, err := engine.Open(engine.Config{
		DataDir:  t.TempDir(),
		Adapters: []harness.Adapter{stubAdapter{}},
	})
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer eng.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	tokens := NewTokenStore()
	tok, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	tokens.AddHash("test-cli", "test-cli", HashToken(tok))
	srv := NewServer(eng, tokens, ServerOptions{LoopbackOnly: true})
	// The first phase holds the subscribing connection inside the subscribe window.
	inWindow := make(chan struct{})
	resume := make(chan struct{})
	srv.subscribeRegistered = func() {
		close(inWindow)
		select {
		case <-resume:
		case <-ctx.Done():
		}
	}
	wsURL, err := srv.Start("127.0.0.1:0")
	if err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	defer srv.Close(context.Background())

	subscribed, err := rpcclient.Dial(ctx, wsURL, tok)
	if err != nil {
		t.Fatalf("Dial subscribed: %v", err)
	}
	defer subscribed.Close()
	bystander, err := rpcclient.Dial(ctx, wsURL, tok)
	if err != nil {
		t.Fatalf("Dial bystander: %v", err)
	}
	defer bystander.Close()
	sess, err := bystander.CreateSession(ctx, protocol.SessionCreateParams{Provider: protocol.ProviderCodex})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, err := bystander.StartTurn(ctx, protocol.TurnStartParams{SessionID: sess.ID, RequestID: "turn-1", Input: protocol.TurnInput{Text: "hello"}}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}

	// Both clients keep draining: an undrained event channel blocks RPC responses.
	var mu sync.Mutex
	received := map[*rpcclient.Client][]protocol.SessionEvent{}
	for _, c := range []*rpcclient.Client{subscribed, bystander} {
		go func(c *rpcclient.Client) {
			for ev := range c.Events() {
				mu.Lock()
				received[c] = append(received[c], ev)
				mu.Unlock()
			}
		}(c)
	}
	count := func(c *rpcclient.Client, kind protocol.EventKind, seq int64) int {
		mu.Lock()
		defer mu.Unlock()
		n := 0
		for _, ev := range received[c] {
			if ev.SessionID == sess.ID && ev.Kind == kind && ev.Seq == seq {
				n++
			}
		}
		return n
	}
	// turn.started is the last event committed so far: a client reloading now subscribes from
	// its seq.
	var cursor int64
	for cursor == 0 {
		mu.Lock()
		for _, ev := range received[subscribed] {
			if ev.Kind == protocol.EventTurnStarted {
				cursor = ev.Seq
			}
		}
		mu.Unlock()
		select {
		case <-ctx.Done():
			t.Fatal("timed out waiting for turn.started")
		case <-time.After(10 * time.Millisecond):
		}
	}

	failed := protocol.SessionEvent{SessionID: sess.ID, TurnID: "turn-1", Seq: cursor, Kind: protocol.EventTurnFailed}
	interrupted := protocol.SessionEvent{SessionID: sess.ID, TurnID: "turn-1", Seq: cursor + 1, Kind: protocol.EventTurnInterrupted}
	broadcast := func(errorMsg string) {
		failed.Payload, _ = json.Marshal(map[string]string{"turn_id": "turn-1", "state": "failed", "error": errorMsg})
		interrupted.Payload, _ = json.Marshal(map[string]string{"turn_id": "turn-1", "state": "interrupted"})
		srv.broadcastHostEvent(failed)
		srv.broadcastHostEvent(interrupted)
	}
	// The subscribed connection reads everything sent ahead of a response in order, so once
	// the response arrived a wrongly delivered copy shows up right behind the one at the
	// cursor.
	check := func(phase string, want int) {
		for count(subscribed, protocol.EventTurnFailed, cursor) < want {
			select {
			case <-ctx.Done():
				t.Fatalf("%s: subscribed connection did not receive turn.failed at its cursor", phase)
			case <-time.After(10 * time.Millisecond):
			}
		}
		// A wrongly delivered copy is queued back to back with the wanted one, so a short
		// quiet period after the positive count is enough to see it; the RPC round trip
		// before each check already bounds what the connection was sent.
		time.Sleep(50 * time.Millisecond)
		if got := count(subscribed, protocol.EventTurnFailed, cursor); got != want {
			t.Errorf("%s: subscribed connection received turn.failed at its cursor %d times, want %d", phase, got, want)
		}
		if got := count(subscribed, protocol.EventTurnInterrupted, cursor+1); got != 0 {
			t.Errorf("%s: subscribed connection received turn.interrupted above its cursor %d times, want 0: the subscription carries it", phase, got)
		}
		if got := count(bystander, protocol.EventTurnFailed, cursor); got != want {
			t.Errorf("%s: connection without a subscription received turn.failed %d times, want %d", phase, got, want)
		}
		if got := count(bystander, protocol.EventTurnInterrupted, cursor+1); got != want {
			t.Errorf("%s: connection without a subscription received turn.interrupted %d times, want %d", phase, got, want)
		}
	}

	// Phase 1: the subscribe request is in flight with the cursor while both events are
	// published; its result is answered behind whatever the connection was sent directly.
	subscribeErr := make(chan error, 1)
	go func() {
		_, err := subscribed.Subscribe(ctx, sess.ID, cursor)
		subscribeErr <- err
	}()
	select {
	case <-inWindow:
	case <-ctx.Done():
		t.Fatal("timed out waiting for session.subscribe to register at the Engine")
	}
	broadcast("failed while subscribing")
	close(resume)
	select {
	case err := <-subscribeErr:
		if err != nil {
			t.Fatalf("Subscribe: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for session.subscribe result")
	}
	check("subscribing", 1)

	// Phase 2: the subscription is established with the same cursor.
	broadcast("failed while subscribed")
	if _, err := subscribed.ListWorkspaces(ctx); err != nil {
		t.Fatalf("ListWorkspaces: %v", err)
	}
	check("subscribed", 2)
}

// parkedListener keeps Serve inside Accept after the listener was closed, the state a Serve
// goroutine that has not been scheduled yet leaves behind while Server.Close proceeds.
type parkedListener struct {
	net.Listener
	accepting chan struct{} // closed once Serve is inside Accept, past trackListener
	release   chan struct{}
}

func (l *parkedListener) Accept() (net.Conn, error) {
	close(l.accepting)
	<-l.release
	return nil, net.ErrClosed
}

// http.Server.Shutdown closes the listener it tracks and reports that close as its result.
// Server.Close closes active clients first and then calls Shutdown, so Shutdown must be the
// one closing the listener: a listener closed before it is untracked makes Shutdown return
// net.ErrClosed.
func TestServerCloseLetsShutdownCloseListener(t *testing.T) {
	eng, err := engine.Open(engine.Config{
		DataDir:  t.TempDir(),
		Adapters: []harness.Adapter{stubAdapter{}},
	})
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer eng.Close()

	srv := NewServer(eng, NewTokenStore(), ServerOptions{LoopbackOnly: true})
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	parked := &parkedListener{Listener: raw, accepting: make(chan struct{}), release: make(chan struct{})}
	if _, err := srv.serveListener(parked, "ws"); err != nil {
		t.Fatalf("serveListener: %v", err)
	}
	<-parked.accepting
	// Accept returns only after Shutdown has closed the tracked listener.
	srv.httpSrv.RegisterOnShutdown(func() { close(parked.release) })

	if err := srv.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// http.Server.Shutdown closes only the listeners its Serve goroutine has registered. A Close
// that runs before that registration returns while the listener still accepts, so Close waits
// for Serve, which closes the listener itself once it finds the server shutting down. With a
// single P the Serve goroutine started by serveListener runs only once Close blocks, which is
// the state Shutdown cannot see.
func TestServerCloseWaitsForServeToCloseListener(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))

	eng, err := engine.Open(engine.Config{
		DataDir:  t.TempDir(),
		Adapters: []harness.Adapter{stubAdapter{}},
	})
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer eng.Close()

	srv := NewServer(eng, NewTokenStore(), ServerOptions{LoopbackOnly: true})
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	if _, err := srv.serveListener(raw, "ws"); err != nil {
		t.Fatalf("serveListener: %v", err)
	}

	if err := srv.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := raw.Close(); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("listener still open after Close returned: %v", err)
	}
}

func TestAsyncGateWaitsForASlotInsteadOfRejecting(t *testing.T) {
	gate := make(asyncGate, 1)
	if !gate.acquire(context.Background(), time.Second) {
		t.Fatal("first acquire")
	}
	go func() {
		time.Sleep(20 * time.Millisecond)
		gate.release()
	}()
	start := time.Now()
	if !gate.acquire(context.Background(), time.Second) {
		t.Fatal("a request must wait for a slot to free rather than fail")
	}
	if time.Since(start) < 20*time.Millisecond {
		t.Fatal("the request did not wait for the slot")
	}
}

func TestAsyncGateRejectsOnceTheWaitBudgetIsSpent(t *testing.T) {
	gate := make(asyncGate, 1)
	gate.acquire(context.Background(), time.Second)
	if gate.acquire(context.Background(), 20*time.Millisecond) {
		t.Fatal("a spent budget must not hand out a slot")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if gate.acquire(ctx, time.Second) {
		t.Fatal("a closing connection must not hand out a slot")
	}
}
