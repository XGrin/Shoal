package client

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

func TestMockClientHostAndDraftIsolation(t *testing.T) {
	c := NewMockClient(MockOptions{InstantStreaming: true})

	hosts := c.Hosts()
	if len(hosts) < 2 {
		t.Fatalf("expected at least 2 seeded hosts, got %d", len(hosts))
	}

	localKey := SessionKey{HostID: "local-mac", SessionID: "sess-shoal-ui"}
	remoteKey := SessionKey{HostID: "nas-linux", SessionID: "sess-remote-edge"}

	c.SaveDraft(localKey, "本地草稿")
	c.SaveDraft(remoteKey, "远程草稿")

	localSess, _, _, err := c.SessionDetail(localKey)
	if err != nil {
		t.Fatalf("local SessionDetail: %v", err)
	}
	remoteSess, _, _, err := c.SessionDetail(remoteKey)
	if err != nil {
		t.Fatalf("remote SessionDetail: %v", err)
	}

	if localSess.Draft != "本地草稿" || remoteSess.Draft != "远程草稿" {
		t.Fatalf("drafts leaked across hosts: local=%q remote=%q", localSess.Draft, remoteSess.Draft)
	}
	if c.ClearDraftIfMatch(localKey, "旧快照") {
		t.Fatal("cleared a draft that changed since the send snapshot")
	}
	if !c.ClearDraftIfMatch(localKey, "本地草稿") {
		t.Fatal("failed to clear the matching accepted draft")
	}
	localSess, _, _, err = c.SessionDetail(localKey)
	if err != nil || localSess.Draft != "" {
		t.Fatalf("matching draft was not cleared: draft=%q err=%v", localSess.Draft, err)
	}

	// Wrong host + session pairing must not resolve.
	if _, _, _, err := c.SessionDetail(SessionKey{HostID: "nas-linux", SessionID: "sess-shoal-ui"}); err != ErrSessionNotFound {
		t.Fatalf("expected ErrSessionNotFound for mismatched host/session, got %v", err)
	}
}

func TestMockClientSendAndApprovalFlow(t *testing.T) {
	c := NewMockClient(MockOptions{InstantStreaming: true})
	key := SessionKey{HostID: "local-mac", SessionID: "sess-shoal-ui"}

	var mu sync.Mutex
	var kinds []EventKind
	unsub := c.Subscribe(func(ev Event) {
		mu.Lock()
		kinds = append(kinds, ev.Kind)
		mu.Unlock()
	})
	defer unsub()

	// Sending while an approval is pending must be rejected.
	if err := c.SendMessage(context.Background(), key, "blocked while waiting approval", SendOptions{}); err != ErrSessionBusy {
		t.Fatalf("expected ErrSessionBusy while waiting approval, got %v", err)
	}

	if err := c.ResolveApproval(context.Background(), key, "apr-901", true); err != nil {
		t.Fatalf("ResolveApproval: %v", err)
	}
	sess, items, _, err := c.SessionDetail(key)
	if err != nil {
		t.Fatalf("SessionDetail: %v", err)
	}
	if sess.State != SessionIdle {
		t.Fatalf("expected SessionIdle after approval, got %s", sess.State)
	}

	approved := false
	for _, it := range items {
		if it.Kind == ItemApproval && it.Approval != nil && it.Approval.ID == "apr-901" {
			approved = it.Approval.Decision == ApprovalApproved
		}
	}
	if !approved {
		t.Fatalf("expected approval apr-901 to be marked approved")
	}

	// Double resolution must fail safely.
	if err := c.ResolveApproval(context.Background(), key, "apr-901", false); err != ErrApprovalMissing {
		t.Fatalf("expected ErrApprovalMissing on duplicate decision, got %v", err)
	}

	if err := c.SendMessage(context.Background(), key, "验证流式回复", SendOptions{}); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	_, afterItems, _, err := c.SessionDetail(key)
	if err != nil {
		t.Fatalf("SessionDetail after send: %v", err)
	}
	if len(afterItems) <= len(items) {
		t.Fatalf("expected new items after SendMessage: before=%d after=%d", len(items), len(afterItems))
	}

	mu.Lock()
	defer mu.Unlock()
	if !slices.Contains(kinds, EventApprovalUpdate) || !slices.Contains(kinds, EventItemCompleted) {
		t.Fatalf("missing expected events: %v", kinds)
	}
}

func TestMockClientOfflineBlocksWrites(t *testing.T) {
	c := NewMockClient(MockOptions{InstantStreaming: true})
	key := SessionKey{HostID: "nas-linux", SessionID: "sess-remote-edge"}

	if err := c.SetHostConnState("nas-linux", ConnOffline, "network unreachable"); err != nil {
		t.Fatalf("SetHostConnState: %v", err)
	}
	if err := c.SendMessage(context.Background(), key, "should fail", SendOptions{}); err != ErrHostOffline {
		t.Fatalf("expected ErrHostOffline, got %v", err)
	}
	if _, err := c.CreateSession(context.Background(), "nas-linux", "ws-edge", ProviderCodex, ""); err != ErrHostOffline {
		t.Fatalf("expected ErrHostOffline on CreateSession, got %v", err)
	}

	if err := c.ReconnectHost(context.Background(), "nas-linux"); err != nil {
		t.Fatalf("ReconnectHost: %v", err)
	}
	if err := c.SendMessage(context.Background(), key, "back online", SendOptions{}); err != nil {
		t.Fatalf("expected SendMessage to succeed after reconnect, got %v", err)
	}
}

func TestMockClientLongSessionHas1000Items(t *testing.T) {
	c := NewMockClient(MockOptions{InstantStreaming: true})
	_, items, _, err := c.SessionDetail(SessionKey{HostID: "local-mac", SessionID: "sess-long-history"})
	if err != nil {
		t.Fatalf("SessionDetail long session: %v", err)
	}
	if len(items) != 1000 {
		t.Fatalf("expected 1000 items, got %d", len(items))
	}
}

func TestMockClientStreamingBusyAndCancel(t *testing.T) {
	c := NewMockClient(MockOptions{
		InstantStreaming: false,
		StreamInterval:   5 * time.Millisecond,
	})
	key := SessionKey{HostID: "nas-linux", SessionID: "sess-remote-edge"}

	gotDelta := make(chan struct{}, 1)
	doneIdle := make(chan struct{}, 1)
	var mu sync.Mutex
	var kinds []EventKind
	unsub := c.Subscribe(func(ev Event) {
		if ev.HostID != key.HostID || ev.SessionID != key.SessionID {
			return
		}
		mu.Lock()
		kinds = append(kinds, ev.Kind)
		mu.Unlock()
		if ev.Kind == EventItemDelta {
			select {
			case gotDelta <- struct{}{}:
			default:
			}
		}
		if ev.Kind == EventSessionUpdated && ev.Session != nil && ev.Session.State == SessionIdle {
			select {
			case doneIdle <- struct{}{}:
			default:
			}
		}
	})
	defer unsub()

	if err := c.SendMessage(context.Background(), key, "流式取消测试", SendOptions{}); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	// Second concurrent send must be rejected with ErrSessionBusy.
	if err := c.SendMessage(context.Background(), key, "concurrent send", SendOptions{}); err != ErrSessionBusy {
		t.Fatalf("expected ErrSessionBusy during active stream, got %v", err)
	}

	select {
	case <-gotDelta:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for first streaming delta")
	}

	if err := c.CancelTurn(context.Background(), key); err != nil {
		t.Fatalf("CancelTurn: %v", err)
	}

	select {
	case <-doneIdle:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for cancelled session to return to idle")
	}

	sess, items, _, err := c.SessionDetail(key)
	if err != nil {
		t.Fatalf("SessionDetail: %v", err)
	}
	if sess.State != SessionIdle {
		t.Fatalf("expected SessionIdle after cancel, got %s", sess.State)
	}
	hasCancelNotice := false
	for _, it := range items {
		if it.Kind == ItemStatusNotice && it.Notice != nil && it.Notice.Title == "Turn cancelled" {
			hasCancelNotice = true
			break
		}
	}
	if !hasCancelNotice {
		t.Fatalf("expected Turn cancelled status notice after CancelTurn")
	}

	mu.Lock()
	defer mu.Unlock()
	if !slices.Contains(kinds, EventItemDelta) || !slices.Contains(kinds, EventItemCompleted) {
		t.Fatalf("missing streaming/cancel events: %v", kinds)
	}
}

func TestMapRPCErrorRequestSuperseded(t *testing.T) {
	err := mapRPCError(&protocol.RPCError{
		Code:    protocol.ErrCodeRequestSuperseded,
		Message: "request superseded",
	})
	if !errors.Is(err, ErrRequestSuperseded) {
		t.Fatalf("mapRPCError(ErrCodeRequestSuperseded) = %v, want ErrRequestSuperseded", err)
	}
}
