package client

import (
	"encoding/json"
	"testing"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/rpcclient"
)

func TestSnapshotDoesNotReviveCompletedSubagent(t *testing.T) {
	c := NewEngineClient(EngineClientOptions{})
	defer c.Close()
	var rpc *rpcclient.Client
	hc := &hostConn{host: Host{ID: "host"}, rpc: rpc, sessions: map[string]*sessionCache{}}
	c.hosts["host"] = hc
	running := protocol.SessionSnapshot{
		Session: protocol.Session{ID: "child", ParentSessionID: "parent", ActiveTurnID: "turn", ActiveTurnState: protocol.TurnRunning},
		LastSeq: 10,
	}
	c.applySnapshotLocked(hc, running)
	_, resync := c.applyProtocolEvent("host", rpc, protocol.SessionEvent{
		SessionID: "child", TurnID: "turn", Kind: protocol.EventTurnFinished, Seq: 11,
	})
	if resync {
		t.Fatal("unexpected sequence gap")
	}
	// A snapshot sampled before completion may return after its event was applied.
	c.applySnapshotLocked(hc, running)
	got := hc.sessions["child"]
	if got.session.State != SessionIdle || got.session.ActiveTurnID != "" || got.lastAppliedSeq != 11 {
		t.Fatalf("completed child regressed: %+v, seq=%d", got.session, got.lastAppliedSeq)
	}
}

func TestFailureBroadcastResyncRetainsError(t *testing.T) {
	c := NewEngineClient(EngineClientOptions{})
	defer c.Close()
	var rpc *rpcclient.Client
	hc := &hostConn{host: Host{ID: "host"}, rpc: rpc, sessions: map[string]*sessionCache{}}
	c.hosts["host"] = hc
	c.applySnapshotLocked(hc, protocol.SessionSnapshot{
		Session: protocol.Session{ID: "child", ParentSessionID: "parent", ActiveTurnID: "turn", ActiveTurnState: protocol.TurnRunning},
		LastSeq: 4,
	})
	payload, err := json.Marshal(map[string]any{"state": protocol.TurnFailed, "error": "agent exited"})
	if err != nil {
		t.Fatal(err)
	}
	_, resync := c.applyProtocolEvent("host", rpc, protocol.SessionEvent{
		SessionID: "child", TurnID: "turn", Kind: protocol.EventTurnFailed, Seq: 7, Payload: payload,
	})
	if !resync {
		t.Fatal("missing transcript events must trigger resync")
	}
	c.applySnapshotLocked(hc, protocol.SessionSnapshot{
		Session: protocol.Session{ID: "child", ParentSessionID: "parent"}, LastSeq: 7,
	})
	// The directory request started before the failed turn was broadcast.
	c.mergeSessionsLocked(hc, []protocol.Session{{
		ID: "child", ParentSessionID: "parent", ActiveTurnID: "turn", ActiveTurnState: protocol.TurnRunning, LastSeq: 6,
	}})
	got := hc.sessions["child"].session
	if got.State != SessionError || got.ErrorMessage != "agent exited" || got.ErrorSeq != 7 {
		t.Fatalf("failure lost across resync: %+v", got)
	}
}

func TestFailureBroadcastAfterSameSequenceSnapshot(t *testing.T) {
	c := NewEngineClient(EngineClientOptions{})
	defer c.Close()
	hc := &hostConn{host: Host{ID: "desktop"}, sessions: map[string]*sessionCache{}}
	c.hosts["desktop"] = hc
	c.applySnapshotLocked(hc, protocol.SessionSnapshot{
		Session: protocol.Session{ID: "child", ParentSessionID: "parent"}, LastSeq: 9,
	})
	failure := protocol.SessionEvent{
		SessionID: "child", TurnID: "follow-up", Kind: protocol.EventTurnFailed, Seq: 9,
		Payload: json.RawMessage(`{"error":"follow-up failed"}`),
	}
	c.applyProtocolEvent("desktop", nil, failure)
	got := hc.sessions["child"].session
	if got.State != SessionError || got.ErrorSeq != 9 || got.ErrorMessage != "follow-up failed" {
		t.Fatalf("snapshot hid failure: %+v", got)
	}
	if events, resync := c.applyProtocolEvent("desktop", nil, failure); len(events) != 0 || resync {
		t.Fatal("duplicate failure was replayed")
	}
}
