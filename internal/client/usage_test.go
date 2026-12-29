package client

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/rpcclient"
)

func TestApplyProtocolEventsContextBreakdownAndTurnUsage(t *testing.T) {
	c := NewEngineClient(EngineClientOptions{})
	rpc := &rpcclient.Client{}
	hostID := "h1"
	sessID := "s1"

	baseTime := time.Now().UTC().Add(-2 * time.Minute)
	sc := &sessionCache{
		session: Session{
			ID:           sessID,
			HostID:       hostID,
			WorkspaceID:  "ws1",
			State:        SessionRunning,
			ActiveTurnID: "turn-1",
			UpdatedAt:    baseTime,
		},
		itemByID:        map[string]*Item{},
		loaded:          true,
		lastAppliedSeq:  1,
		pendingRequests: map[string]bool{},
	}
	c.hosts[hostID] = &hostConn{
		host:         Host{ID: hostID, Name: "local", ConnState: ConnConnected, Features: []string{protocol.FeatureUsageBreakdown}},
		rpc:          rpc,
		workspaces:   map[string]Workspace{"ws1": {ID: "ws1", HostID: hostID, Name: "Shoal"}},
		sessions:     map[string]*sessionCache{sessID: sc},
		sessionOrder: []string{sessID},
		subs:         map[string]string{sessID: "sub-1"},
	}

	// 1. Extended ContextUsage event updates breakdown + cache metadata without bumping UpdatedAt.
	touched := time.Now().UTC().Truncate(time.Millisecond)
	ctxUsage := protocol.ContextUsage{
		Tokens: protocol.Int64Ptr(128450),
		Window: 200000,
		LastCall: &protocol.TokenBreakdown{
			Input:      protocol.Int64Ptr(12400),
			CacheRead:  protocol.Int64Ptr(108200),
			CacheWrite: protocol.Int64Ptr(5120),
			Output:     protocol.Int64Ptr(2180),
			Reasoning:  protocol.Int64Ptr(550),
			Total:      protocol.Int64Ptr(128450),
		},
		CacheTokens:    protocol.Int64Ptr(113320),
		CacheTouchedAt: &touched,
	}
	ctxRaw, _ := json.Marshal(ctxUsage)
	evs, resync := c.applyProtocolEvent(hostID, rpc, protocol.SessionEvent{
		Kind:      protocol.EventContextUsage,
		SessionID: sessID,
		TurnID:    "turn-1",
		Seq:       2,
		Payload:   ctxRaw,
		Timestamp: time.Now().UTC(),
	})
	if resync || len(evs) != 1 || evs[0].Kind != EventSessionUpdated || !evs[0].Session.Usage.Equal(ctxUsage) {
		t.Fatalf("unexpected context usage apply: evs=%+v resync=%v", evs, resync)
	}
	if !sc.session.UpdatedAt.Equal(baseTime) {
		t.Fatalf("EventContextUsage should not touch UpdatedAt")
	}

	// 2. EventTurnUsageUpdated populates Session.TurnUsages without bumping UpdatedAt.
	tu := protocol.TurnUsage{
		Calls: 3,
		Tokens: protocol.TokenBreakdown{
			Input:     protocol.Int64Ptr(1420),
			CacheRead: protocol.Int64Ptr(8960),
			Output:    protocol.Int64Ptr(1100),
			Total:     protocol.Int64Ptr(11480),
		},
	}
	tuRaw, _ := json.Marshal(tu)
	evs, resync = c.applyProtocolEvent(hostID, rpc, protocol.SessionEvent{
		Kind:      protocol.EventTurnUsageUpdated,
		SessionID: sessID,
		TurnID:    "turn-1",
		Seq:       3,
		Payload:   tuRaw,
		Timestamp: time.Now().UTC(),
	})
	if resync || len(evs) != 1 || evs[0].Kind != EventSessionUpdated {
		t.Fatalf("unexpected turn usage apply: evs=%+v resync=%v", evs, resync)
	}
	gotTU, ok := evs[0].Session.TurnUsages["turn-1"]
	if !ok || !gotTU.Equal(tu) {
		t.Fatalf("expected turn-1 usage %+v, got %+v (ok=%v)", tu, gotTU, ok)
	}
	if !sc.session.UpdatedAt.Equal(baseTime) {
		t.Fatalf("EventTurnUsageUpdated should not touch UpdatedAt")
	}

	// 3. Snapshot reload merges TurnUsages from snap.Turns.
	now := time.Now().UTC()
	tu2 := protocol.TurnUsage{
		Calls: 1,
		Tokens: protocol.TokenBreakdown{
			Input:  protocol.Int64Ptr(500),
			Output: protocol.Int64Ptr(200),
			Total:  protocol.Int64Ptr(700),
		},
	}
	c.applySnapshotLocked(c.hosts[hostID], protocol.SessionSnapshot{
		Session: protocol.Session{
			ID:          sessID,
			WorkspaceID: "ws1",
			Usage:       ctxUsage,
		},
		Turns: []protocol.Turn{
			{
				ID:          "turn-0",
				SessionID:   sessID,
				State:       protocol.TurnCompleted,
				CreatedAt:   baseTime,
				CompletedAt: &now,
				Usage:       &tu2,
			},
		},
		LastSeq: 4,
	})
	if got, ok := c.hosts[hostID].sessions[sessID].session.TurnUsages["turn-0"]; !ok || !got.Equal(tu2) {
		t.Fatalf("snapshot did not merge TurnUsages: %+v", c.hosts[hostID].sessions[sessID].session.TurnUsages)
	}
	if got, ok := c.hosts[hostID].sessions[sessID].session.TurnUsages["turn-1"]; !ok || !got.Equal(tu) {
		t.Fatalf("snapshot lost existing turn-1 usage: %+v", c.hosts[hostID].sessions[sessID].session.TurnUsages)
	}
}
