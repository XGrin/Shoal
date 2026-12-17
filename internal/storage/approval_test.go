package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/XGrin/Shoal/internal/protocol"
)

func approvalStore(t *testing.T) (*Store, string, string) {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "engine.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ws, err := st.AddWorkspace("Repo", t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	sess, err := st.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderCodex})
	if err != nil {
		t.Fatal(err)
	}
	turn, _, _, _, err := st.StartUserTurn("client", protocol.TurnStartParams{SessionID: sess.ID, Input: protocol.TurnInput{Text: "inspect"}})
	if err != nil {
		t.Fatal(err)
	}
	return st, sess.ID, turn.Turn.ID
}

func TestApprovalExpirationRacesDecision(t *testing.T) {
	st, sessionID, turnID := approvalStore(t)
	ap, event, err := st.CreateApprovalTx(protocol.Approval{SessionID: sessionID, TurnID: turnID})
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	var expireEvents []protocol.SessionEvent
	var expireErr, resolveErr error
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		expireEvents, expireErr = st.ExpireApprovalTx(sessionID, turnID, ap.ID)
	}()
	go func() {
		defer wg.Done()
		<-start
		_, _, _, resolveErr = st.ResolveApprovalTx("client", "decision", sessionID, ap.ID, true)
	}()
	close(start)
	wg.Wait()
	if expireErr != nil {
		t.Fatal(expireErr)
	}
	want := protocol.ApprovalApproved
	if len(expireEvents) == 1 {
		want = protocol.ApprovalExpired
		if !errors.Is(resolveErr, ErrApprovalConflict) {
			t.Fatalf("expiry won but decision error=%v", resolveErr)
		}
	} else if resolveErr != nil {
		t.Fatal(resolveErr)
	}
	snap, err := st.GetSessionSnapshotWithParams(protocol.SessionGetParams{SessionID: sessionID, ItemLimit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.PendingApprovals) != 0 || snap.LastSeq != event.Seq+1 || snap.ActiveTurn == nil || snap.ActiveTurn.State != protocol.TurnRunning {
		t.Fatalf("concurrent decisions: %+v", snap)
	}
	found := false
	for _, item := range snap.Items {
		if item.ID != event.ItemID {
			continue
		}
		found = true
		var stored protocol.Approval
		if err := json.Unmarshal(item.Payload, &stored); err != nil {
			t.Fatal(err)
		}
		if item.Status != string(want) || stored.Status != want || stored.ResolvedAt == nil {
			t.Fatalf("inconsistent winning decision: %+v", item)
		}
	}
	if !found {
		t.Fatal("approval item missing")
	}
	if events, err := st.ExpireApprovalTx(sessionID, turnID, ap.ID); err != nil || len(events) != 0 {
		t.Fatalf("duplicate expiry: %+v %v", events, err)
	}
}

func TestResolveApprovalRollsBackWriteErrors(t *testing.T) {
	for _, table := range []string{"items", "turns"} {
		for _, approve := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/approve=%t", table, approve), func(t *testing.T) {
				st, sessionID, turnID := approvalStore(t)
				ap, event, err := st.CreateApprovalTx(protocol.Approval{SessionID: sessionID, TurnID: turnID, Command: "file attachment"})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := st.db.Exec("CREATE TRIGGER fail_update BEFORE UPDATE ON " + table + " BEGIN SELECT RAISE(ABORT, 'injected write error'); END"); err != nil {
					t.Fatal(err)
				}
				if _, _, _, err := st.ResolveApprovalTx("client", "decision", sessionID, ap.ID, approve); err == nil || !strings.Contains(err.Error(), "injected write error") {
					t.Fatalf("resolve must report the failed write: %v", err)
				}
				snap, err := st.GetSessionSnapshotWithParams(protocol.SessionGetParams{SessionID: sessionID, ItemLimit: 50})
				if err != nil {
					t.Fatal(err)
				}
				if len(snap.PendingApprovals) != 1 || snap.LastSeq != event.Seq || snap.ActiveTurn == nil || snap.ActiveTurn.State != protocol.TurnAwaitingUser {
					t.Fatalf("failed decision was partially committed: %+v", snap)
				}
				for _, item := range snap.Items {
					if item.ID == event.ItemID && item.Status != string(protocol.ApprovalPending) {
						t.Fatalf("item was committed: %+v", item)
					}
				}
				if _, err := st.db.Exec("DROP TRIGGER fail_update"); err != nil {
					t.Fatal(err)
				}
				resolved, _, duplicate, err := st.ResolveApprovalTx("client", "decision", sessionID, ap.ID, approve)
				want := protocol.ApprovalDenied
				if approve {
					want = protocol.ApprovalApproved
				}
				if err != nil || duplicate || resolved.Status != want {
					t.Fatalf("retry: approval=%+v duplicate=%t err=%v", resolved, duplicate, err)
				}
			})
		}
	}
}
