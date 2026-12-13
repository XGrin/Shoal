package storage

import (
	"path/filepath"
	"testing"

	"github.com/XGrin/Shoal/internal/protocol"
)

func TestSubagentMigrationV7(t *testing.T) {
	for _, legacy := range []bool{true, false} {
		t.Run(map[bool]string{true: "early-v6", false: "complete-v6"}[legacy], func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "engine.db")
			st, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			ws, err := st.AddWorkspace("test", t.TempDir(), "")
			if err != nil {
				t.Fatal(err)
			}
			parent, err := st.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderCodex})
			if err != nil {
				t.Fatal(err)
			}
			turn, _, _, _, err := st.StartTurnTx("test", protocol.TurnStartParams{SessionID: parent.ID, Input: protocol.TurnInput{Text: "parent"}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.TransitionTurnTx(parent.ID, turn.Turn.ID, protocol.TurnRunning, "", protocol.EventTurnStarted); err != nil {
				t.Fatal(err)
			}
			if _, err = st.db.Exec("DELETE FROM schema_migrations WHERE version=7"); err != nil {
				t.Fatal(err)
			}
			var preChildID, preChildTurnID, preItemID string
			if legacy {
				preChild, err := st.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, ParentSessionID: parent.ID, Provider: protocol.ProviderPi})
				if err != nil {
					t.Fatal(err)
				}
				preTurn, _, preEvents, err := st.StartSubagentTurnTx("test", turn.Turn.ID, protocol.TurnStartParams{SessionID: preChild.ID, Input: protocol.TurnInput{Text: "pre-existing child"}})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := st.FinishTurnTx(preChild.ID, preTurn.Turn.ID, protocol.TurnCompleted, "", protocol.EventTurnFinished); err != nil {
					t.Fatal(err)
				}
				preChildID = preChild.ID
				preChildTurnID = preTurn.Turn.ID
				for _, ev := range preEvents {
					if ev.SessionID == parent.ID && ev.ItemID != "" {
						preItemID = ev.ItemID
					}
				}
				if preItemID == "" {
					t.Fatal("missing parent delegation item id")
				}
				_, err = st.db.Exec(`ALTER TABLE turns DROP COLUMN subagents_stopped;
 DROP INDEX idx_subagent_tasks_child_turn;
 DROP TABLE subagent_tasks;
 CREATE TABLE subagent_tasks (
 child_session_id TEXT PRIMARY KEY, child_turn_id TEXT NOT NULL REFERENCES turns(id) ON DELETE CASCADE,
 parent_session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
 parent_turn_id TEXT NOT NULL REFERENCES turns(id) ON DELETE CASCADE,
 item_id TEXT NOT NULL REFERENCES items(id) ON DELETE CASCADE,
 outcome TEXT NOT NULL DEFAULT '',reply TEXT NOT NULL DEFAULT '',delivered_turn_id TEXT,dismissed INTEGER NOT NULL DEFAULT 0);
 CREATE INDEX idx_subagent_tasks_parent ON subagent_tasks(parent_session_id,dismissed,delivered_turn_id);`)
				if err == nil {
					_, err = st.db.Exec(`INSERT INTO subagent_tasks(child_session_id, child_turn_id, parent_session_id, parent_turn_id, item_id, outcome, reply, delivered_turn_id, dismissed)
 VALUES (?, ?, ?, ?, ?, 'completed', 'preserved reply', NULL, 0)`, preChildID, preChildTurnID, parent.ID, turn.Turn.ID, preItemID)
				}
			} else {
				_, err = st.StopSubagentsTx(parent.ID, turn.Turn.ID)
			}
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := runMigrations(st.db); err != nil {
					t.Fatal(err)
				}
			}
			var stopped bool
			if err = st.db.QueryRow("SELECT subagents_stopped FROM turns WHERE id=?", turn.Turn.ID).Scan(&stopped); err != nil || stopped == legacy {
				t.Fatalf("stopped=%v err=%v", stopped, err)
			}
			if !legacy {
				return
			}
			var preservedOutcome, preservedReply string
			if err := st.db.QueryRow("SELECT outcome, reply FROM subagent_tasks WHERE child_session_id = ?", preChildID).Scan(&preservedOutcome, &preservedReply); err != nil {
				t.Fatalf("pre-existing subagent row missing after v7 migration: %v", err)
			}
			if preservedOutcome != "completed" || preservedReply != "preserved reply" {
				t.Fatalf("unexpected preserved row: outcome=%q reply=%q", preservedOutcome, preservedReply)
			}
			if err := st.DeleteSession(preChildID); err != nil {
				t.Fatalf("delete migrated child session: %v", err)
			}
			var survivingCount int
			if err := st.db.QueryRow("SELECT COUNT(*) FROM subagent_tasks WHERE child_session_id = ?", preChildID).Scan(&survivingCount); err != nil || survivingCount != 1 {
				t.Fatalf("deleting child session should not cascade-delete parent subagent_tasks history: count=%d err=%v", survivingCount, err)
			}
			child, err := st.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, ParentSessionID: parent.ID, Provider: protocol.ProviderPi})
			if err != nil {
				t.Fatal(err)
			}
			_, _, _, err = st.StartSubagentTurnTx("test", turn.Turn.ID, protocol.TurnStartParams{SessionID: child.ID, Input: protocol.TurnInput{Text: "child"}})
			if err != nil {
				t.Fatal(err)
			}
			result, err := st.StopSubagentsTx(parent.ID, turn.Turn.ID)
			if err != nil || len(result.ChildIDs) != 1 || result.ChildIDs[0] != child.ID {
				t.Fatalf("stop: %v %v", result.ChildIDs, err)
			}
		})
	}
}
