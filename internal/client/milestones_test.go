package client

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/rpcclient"
)

func TestApplyProtocolEventsCompactionRetryAndGitEvent(t *testing.T) {
	c := NewEngineClient(EngineClientOptions{})
	rpc := &rpcclient.Client{}
	hostID := "h1"
	sessID := "s1"

	sc := &sessionCache{
		session: Session{
			ID:           sessID,
			HostID:       hostID,
			WorkspaceID:  "ws1",
			State:        SessionRunning,
			ActiveTurnID: "turn-1",
		},
		itemByID:        map[string]*Item{},
		loaded:          true,
		lastAppliedSeq:  1,
		pendingRequests: map[string]bool{},
	}
	c.hosts[hostID] = &hostConn{
		host:         Host{ID: hostID, Name: "local", ConnState: ConnConnected},
		rpc:          rpc,
		workspaces:   map[string]Workspace{"ws1": {ID: "ws1", HostID: hostID, Name: "Shoal"}},
		sessions:     map[string]*sessionCache{sessID: sc},
		sessionOrder: []string{sessID},
		subs:         map[string]string{sessID: "sub-1"},
	}

	// 1. Model retry transient event updates Session.ModelRetry without advancing lastAppliedSeq.
	retryPayload, _ := json.Marshal(protocol.ModelRetryStatus{
		SessionID:   sessID,
		TurnID:      "turn-1",
		Active:      true,
		Attempt:     2,
		MaxAttempts: 5,
		NextRetryAt: time.Now().Add(10 * time.Second),
		LastError:   "429 Too Many Requests",
		Revision:    2,
	})
	evs, resync := c.applyProtocolEvent(hostID, rpc, protocol.SessionEvent{
		Kind:      protocol.EventModelRetryUpdated,
		SessionID: sessID,
		TurnID:    "turn-1",
		Payload:   retryPayload,
		Timestamp: time.Now(),
	})
	if resync || len(evs) != 1 || evs[0].Kind != EventSessionUpdated || evs[0].Session.ModelRetry == nil || evs[0].Session.ModelRetry.Attempt != 2 {
		t.Fatalf("unexpected retry apply result: evs=%+v resync=%v", evs, resync)
	}
	if sc.lastAppliedSeq != 1 {
		t.Fatalf("transient retry must not advance lastAppliedSeq, got %d", sc.lastAppliedSeq)
	}

	// Stale revision must be ignored.
	stalePayload, _ := json.Marshal(protocol.ModelRetryStatus{
		SessionID: sessID,
		Active:    false,
		Revision:  1,
	})
	evs, _ = c.applyProtocolEvent(hostID, rpc, protocol.SessionEvent{
		Kind:      protocol.EventModelRetryUpdated,
		SessionID: sessID,
		Payload:   stalePayload,
	})
	if len(evs) != 0 || sc.session.ModelRetry == nil || !sc.session.ModelRetry.Active {
		t.Fatalf("stale retry revision regressed state")
	}

	// 2. Compaction running -> completed upserts in place and toggles Session.Compacting.
	compRunRaw, _ := json.Marshal(protocol.CompactionPayload{CompactionID: "c1", Status: protocol.CompactionRunning})
	compRunItemRaw, _ := json.Marshal(protocol.Item{
		ID: "item-c1", SessionID: sessID, TurnID: "turn-1", Kind: protocol.ItemCompaction, Status: "running", Payload: compRunRaw,
	})
	evs, resync = c.applyProtocolEvent(hostID, rpc, protocol.SessionEvent{
		Kind: protocol.EventCompactionUpdated, SessionID: sessID, TurnID: "turn-1", ItemID: "item-c1", Seq: 2, Payload: compRunItemRaw, Timestamp: time.Now(),
	})
	if resync || len(evs) != 2 || evs[0].Kind != EventItemAdded || !sc.session.Compacting {
		t.Fatalf("unexpected compaction start events: evs=%+v compacting=%v", evs, sc.session.Compacting)
	}

	before, after := int64(100000), int64(20000)
	compDoneRaw, _ := json.Marshal(protocol.CompactionPayload{
		CompactionID: "c1", Status: protocol.CompactionCompleted, Summary: "summary text", TokensBefore: &before, TokensAfter: &after,
	})
	compDoneItemRaw, _ := json.Marshal(protocol.Item{
		ID: "item-c1", SessionID: sessID, TurnID: "turn-1", Kind: protocol.ItemCompaction, Status: "completed", Payload: compDoneRaw,
	})
	evs, resync = c.applyProtocolEvent(hostID, rpc, protocol.SessionEvent{
		Kind: protocol.EventCompactionUpdated, SessionID: sessID, TurnID: "turn-1", ItemID: "item-c1", Seq: 3, Payload: compDoneItemRaw, Timestamp: time.Now(),
	})
	if resync || len(evs) != 2 || evs[0].Kind != EventItemCompleted || sc.session.Compacting {
		t.Fatalf("unexpected compaction completion events: evs=%+v compacting=%v", evs, sc.session.Compacting)
	}
	if len(sc.items) != 1 || sc.items[0].Compaction == nil || sc.items[0].Compaction.Summary != "summary text" {
		t.Fatalf("expected single in-place updated compaction item, got %+v", sc.items)
	}

	// 3. Git event appends durable ItemGitEvent.
	gitRaw, _ := json.Marshal(protocol.GitEventPayload{
		Action: protocol.GitEventCommit, CommitSHA: "abcdef1234567890abcdef1234567890abcdef12", ShortSHA: "abcdef1", CommitMessage: "fix race",
	})
	gitItemRaw, _ := json.Marshal(protocol.Item{
		ID: "git-1", SessionID: sessID, TurnID: "turn-1", Kind: protocol.ItemGitEvent, Status: "completed", Payload: gitRaw,
	})
	evs, resync = c.applyProtocolEvent(hostID, rpc, protocol.SessionEvent{
		Kind: protocol.EventGitEventRecorded, SessionID: sessID, TurnID: "turn-1", ItemID: "git-1", Seq: 4, Payload: gitItemRaw, Timestamp: time.Now(),
	})
	if resync || len(evs) != 1 || evs[0].Kind != EventItemAdded || evs[0].Item.GitEvent == nil || evs[0].Item.GitEvent.ShortSHA != "abcdef1" {
		t.Fatalf("unexpected git event apply result: evs=%+v resync=%v", evs, resync)
	}

	// 4. Turn finished clears ModelRetry and Compacting.
	evs, resync = c.applyProtocolEvent(hostID, rpc, protocol.SessionEvent{
		Kind: protocol.EventTurnFinished, SessionID: sessID, TurnID: "turn-1", Seq: 5, Payload: json.RawMessage(`{}`), Timestamp: time.Now(),
	})
	if resync || sc.session.ModelRetry != nil || sc.session.Compacting {
		t.Fatalf("expected turn finish to clear retry & compacting, got retry=%+v compacting=%v", sc.session.ModelRetry, sc.session.Compacting)
	}
}
