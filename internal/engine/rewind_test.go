package engine

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

func TestRewindHistory(t *testing.T) {
	root := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(exec.Command("git", "-C", root, "init").Run())
	cfg := Config{DataDir: t.TempDir()}
	e, err := Open(cfg)
	must(err)
	defer func() { e.Close() }()
	w, err := e.AddWorkspace(protocol.WorkspaceAddParams{Name: "test", RootPath: root})
	must(err)
	ss, err := e.store.CreateSession(protocol.SessionCreateParams{WorkspaceID: w.ID, Provider: protocol.ProviderPi})
	must(err)
	path := filepath.Join(root, "file")
	write := func(text string) { must(os.WriteFile(path, []byte(text), 0644)) }
	write("base")
	turn := func(text string) string {
		res, _, _, _, err := e.store.StartUserTurn("test", protocol.TurnStartParams{SessionID: ss.ID, Input: protocol.TurnInput{Text: text}})
		must(err)
		id := res.Turn.ID
		must(e.captureTurnTree(t.Context(), ss.ID, root, id))
		write(text)
		payload, _ := json.Marshal(protocol.ToolPayload{Name: "Edit", Status: "completed", FilePath: "file"})
		_, err = e.store.UpsertItemAndEventTx(protocol.Item{SessionID: ss.ID, TurnID: id, ID: "tool-" + id, Kind: protocol.ItemToolCall, Status: "completed", Payload: payload}, protocol.EventToolFinished, nil)
		must(err)
		e.finishTurnByID(ss.ID, id, protocol.TurnCompleted, "", protocol.EventTurnFinished)
		return id
	}
	turn("one")
	id := turn("two")
	turn("three")
	p := protocol.RewindRequest{SessionID: ss.ID, TurnID: id, Action: "preview"}
	run := func() protocol.Rewind { t.Helper(); r, err := e.Rewind(t.Context(), p); must(err); return r }
	snap := func(n int, rewound bool) {
		t.Helper()
		s, err := e.GetSessionSnapshot(protocol.SessionGetParams{SessionID: ss.ID, Tail: true})
		must(err)
		if len(s.Items) != n || (s.Rewind != nil) != rewound {
			t.Fatal(len(s.Items), s.Rewind)
		}
	}
	r := run()
	if r.Count != 2 || len(r.Files) != 1 || r.Message.Text != "two" {
		t.Fatal(r)
	}
	p.Action = "apply"
	p.Token = r.Token
	p.Files = true
	write("external")
	if _, err = e.Rewind(t.Context(), p); err == nil {
		t.Fatal("missed conflict")
	}
	snap(6, false)
	write("three")
	run()
	snap(2, true)
	b, err := os.ReadFile(path)
	must(err)
	if string(b) != "one" {
		t.Fatal(string(b))
	}
	must(e.Close())
	e, err = Open(cfg)
	must(err)
	snap(2, true)
	p.Action = "restore"
	p.Files = false
	run()
	snap(6, false)
	p.Action = "preview"
	p.Token = run().Token
	p.Action = "apply"
	run()
	turn("replacement")
	snap(4, false)
	p.Action = "restore"
	if _, err = e.Rewind(t.Context(), p); err == nil {
		t.Fatal("restored after send")
	}
}

type approvalAdapter struct{ fakeAdapter }
type approvalSession struct{ harness.Session }

func (a *approvalAdapter) Start(ctx context.Context, o harness.StartOptions) (harness.Session, error) {
	ps, err := a.fakeAdapter.Start(ctx, o)
	return approvalSession{ps}, err
}
func (s approvalSession) Prompt(ctx context.Context, in harness.PromptInput) error {
	in.Text = "approve-flow"
	return s.Session.Prompt(ctx, in)
}
func TestRewindStopsApprovalAndRejectsStalePreview(t *testing.T) {
	e, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{&approvalAdapter{fakeAdapter{provider: protocol.ProviderCodex}}}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	w, err := e.AddWorkspace(protocol.WorkspaceAddParams{Name: "test", RootPath: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	ss, err := e.CreateSession(protocol.SessionCreateParams{WorkspaceID: w.ID, Provider: protocol.ProviderCodex})
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	child, err := e.store.CreateSession(protocol.SessionCreateParams{WorkspaceID: w.ID, Provider: protocol.ProviderCodex, ParentSessionID: ss.ID})
	must(err)
	first, _, _, _, err := e.store.StartUserTurn("test", protocol.TurnStartParams{SessionID: ss.ID, Input: protocol.TurnInput{Text: "delegate"}})
	must(err)
	_, err = e.store.TransitionTurnTx(ss.ID, first.Turn.ID, protocol.TurnRunning, "", protocol.EventTurnStarted)
	must(err)
	sub, _, events, err := e.store.StartSubagentTurnTx("test", first.Turn.ID, protocol.TurnStartParams{SessionID: child.ID, Input: protocol.TurnInput{Text: "approve-flow"}})
	must(err)
	e.launchTurn(sub, events, harness.PromptInput{Text: "approve-flow"})
	for _, name := range []string{"a", "b"} {
		payload, _ := json.Marshal(protocol.ToolPayload{Name: "Edit", FilePath: name, Status: "completed"})
		_, err = e.store.UpsertItemAndEventTx(protocol.Item{SessionID: ss.ID, TurnID: first.Turn.ID, ID: "edit-" + name, Kind: protocol.ItemToolCall, Status: "completed", Payload: payload}, protocol.EventToolFinished, nil)
		must(err)
	}
	_, err = e.store.FinishTurnTx(ss.ID, first.Turn.ID, protocol.TurnCompleted, "", protocol.EventTurnFinished)
	must(err)
	_, err = e.StartTurn(t.Context(), "test", protocol.TurnStartParams{SessionID: ss.ID, Input: protocol.TurnInput{Text: "approve-flow"}})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := func() protocol.SessionSnapshot {
		s, x := e.GetSessionSnapshot(protocol.SessionGetParams{SessionID: ss.ID})
		if x != nil {
			t.Fatal(x)
		}
		return s
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(snapshot().PendingApprovals) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("approval missing")
		}
		time.Sleep(10 * time.Millisecond)
	}
	p := protocol.RewindRequest{SessionID: ss.ID, TurnID: first.Turn.ID, Action: "preview"}
	r, err := e.Rewind(t.Context(), p)
	if err != nil || !r.Running {
		t.Fatal(r, err)
	}
	if r.Tasks != 1 || len(r.Files) != 2 || r.Files[0].Path != "a" || r.Files[1].Path != "b" || r.Files[0].Conflict != "busy" {
		t.Errorf("inventory: %+v", r)
	}
	p.Action = "apply"
	p.Token = "stale"
	if _, err = e.Rewind(t.Context(), p); err == nil || len(snapshot().PendingApprovals) != 1 {
		t.Fatal("stale confirmation stopped turn")
	}
	p.Token = r.Token
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	r, err = e.Rewind(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	cs, err := e.store.GetSession(child.ID)
	must(err)
	if cs.ActiveTurnID != "" {
		t.Fatal("child survived")
	}
	s := snapshot()
	if s.ActiveTurn != nil || len(s.PendingApprovals) != 0 || len(s.Items) != 0 || s.Rewind == nil {
		t.Fatal("pending work survived rewind")
	}
	p.Action = "restore"
	p.Token = r.Token
	if _, err = e.Rewind(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	if s = snapshot(); s.ActiveTurn != nil || len(s.PendingApprovals) != 0 || len(s.Items) == 0 {
		t.Fatal("restore revived stopped work")
	}
}

func TestRewindFileSequences(t *testing.T) {
	for _, tc := range []struct{ first, last, want string }{
		{"create", "modify", "create"}, {"modify", "delete", "delete"}, {"create", "delete", "absent"}, {"modify", "modify", "modify"},
	} {
		t.Run(tc.first+"-"+tc.last, func(t *testing.T) {
			older := undoChange{UndoFile: protocol.UndoFile{Action: tc.first}, after: "middle", mode: 0755}
			newer := undoChange{UndoFile: protocol.UndoFile{Action: tc.last}, before: "middle"}
			if tc.first == "modify" {
				older.before = "start"
			}
			if tc.last == "modify" {
				newer.after = "end"
			}
			newer.prepend(&older)
			if newer.Conflict != "" || newer.Action != tc.want || newer.before != older.before || newer.mode != 0755 {
				t.Fatalf("%+v", newer)
			}
		})
	}
}

func TestRewindFailedReplacementDropsThread(t *testing.T) {
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	e, err := Open(Config{DataDir: t.TempDir()})
	must(err)
	defer e.Close()
	w, err := e.AddWorkspace(protocol.WorkspaceAddParams{Name: "test", RootPath: t.TempDir()})
	must(err)
	ss, err := e.store.CreateSession(protocol.SessionCreateParams{WorkspaceID: w.ID, Provider: protocol.ProviderCodex})
	must(err)
	must(e.store.RecordProviderThread(ss.ID, ss.Provider, "original", true))
	start := func() string {
		r, _, _, _, x := e.store.StartUserTurn("test", protocol.TurnStartParams{SessionID: ss.ID, Input: protocol.TurnInput{Text: "prompt"}})
		must(x)
		return r.Turn.ID
	}
	var ids []string
	for i := range 3 {
		id := start()
		ids = append(ids, id)
		must(e.store.RecordTurnCursor(id, "original", id, int64(i)))
		_, err = e.store.FinishTurnTx(ss.ID, id, protocol.TurnCompleted, "", protocol.EventTurnFinished)
		must(err)
	}
	rewind := func(id string, reuse bool) {
		p := protocol.RewindRequest{SessionID: ss.ID, TurnID: id, Action: "preview"}
		r, x := e.Rewind(t.Context(), p)
		must(x)
		if r.MayReuse != reuse {
			t.Fatalf("reuse=%v", r.MayReuse)
		}
		p.Action = "apply"
		p.Token = r.Token
		_, x = e.Rewind(t.Context(), p)
		must(x)
	}
	rewind(ids[2], true)
	failed := start()
	_, err = e.store.FinishTurnTx(ss.ID, failed, protocol.TurnFailed, "startup failed", protocol.EventTurnFailed)
	must(err)
	cur, err := e.store.GetSession(ss.ID)
	must(err)
	if cur.ProviderSessionID != "" {
		t.Fatal("stale provider thread")
	}
	rewind(ids[1], false)
	cut, err := e.store.NativeCut(start(), ss.Provider)
	must(err)
	if cut.Thread != "" {
		t.Fatal("stale native cut")
	}
}
