package engine

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

func TestUndoTurn(t *testing.T) {
	root := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(exec.Command("git", "-C", root, "init").Run())
	e, err := Open(Config{DataDir: t.TempDir()})
	must(err)
	defer e.Close()
	w, err := e.AddWorkspace(protocol.WorkspaceAddParams{Name: "test", RootPath: root})
	must(err)
	ss, err := e.store.CreateSession(protocol.SessionCreateParams{WorkspaceID: w.ID, Provider: protocol.ProviderPi})
	must(err)
	start, _, _, _, err := e.store.StartUserTurn("test", protocol.TurnStartParams{SessionID: ss.ID, Input: protocol.TurnInput{Text: "edit"}})
	must(err)
	id := start.Turn.ID
	write := func(name, data string) { must(os.WriteFile(filepath.Join(root, name), []byte(data), 0644)) }
	check := func(name, data string) {
		b, err := os.ReadFile(filepath.Join(root, name))
		must(err)
		if string(b) != data {
			t.Fatalf("%s=%q", name, b)
		}
	}
	write("a", "uncommitted")
	write("d", "old")
	must(e.captureTurnTree(t.Context(), ss.ID, root, id))
	write("a", "new")
	write("b", "created")
	must(os.Remove(filepath.Join(root, "d")))
	for _, name := range []string{"a", "b", "d"} {
		payload, _ := json.Marshal(protocol.ToolPayload{Name: "Edit", Status: "completed", FilePath: "./" + name})
		_, err = e.store.UpsertItemAndEventTx(protocol.Item{SessionID: ss.ID, TurnID: id, ID: "tool-" + name, Kind: protocol.ItemToolCall, Status: "completed", Payload: payload}, protocol.EventToolFinished, nil)
		must(err)
	}
	p := protocol.RepositoryRequest{SessionID: ss.ID, WorkspaceID: w.ID, TurnID: id, Action: "turn.undo_preview"}
	if _, err = e.Repository(t.Context(), p); err == nil {
		t.Fatal("busy")
	}
	e.finishTurnByID(ss.ID, id, protocol.TurnCompleted, "", protocol.EventTurnFinished)
	must(e.captureTurnTree(t.Context(), ss.ID, root, "later"))
	e.finishUndoTree("later")
	cached, err := e.turnTrees()
	must(err)
	if _, ok := cached["undo:later"]; ok {
		t.Error("no-edit turn retained")
	}
	if cached[ss.ID].Tree == "" {
		t.Fatal("lost latest diff baseline")
	}
	run := func() protocol.RepositoryResult {
		t.Helper()
		r, err := e.Repository(t.Context(), p)
		must(err)
		return r
	}
	r := run()
	if len(r.UndoFiles) != 3 || r.UndoToken == "" {
		t.Fatalf("preview %+v", r.UndoFiles)
	}
	p.ExpectedHash = r.UndoToken
	p.Action = "turn.undo_apply"
	write("d", "occupied")
	write("a", "later")
	r = run()
	if r.Undone || r.UndoFiles[0].Conflict != "changed" || r.UndoFiles[2].Conflict != "occupied" {
		t.Fatal(r.UndoFiles)
	}
	check("a", "later")
	check("b", "created")
	check("d", "occupied")
	must(os.Remove(filepath.Join(root, "d")))
	write("a", "new")
	for _, tc := range []struct{ data, reason string }{{"a\x00b", "binary"}, {strings.Repeat("x", panelLimit+1), "large"}} {
		write("b", tc.data)
		if got := run().UndoFiles[1].Conflict; got != tc.reason {
			t.Fatalf("got %s", got)
		}
		check("a", "new")
	}
	must(os.Remove(filepath.Join(root, "b")))
	if os.Symlink("a", filepath.Join(root, "b")) == nil {
		if got := run().UndoFiles[1].Conflict; got != "link" {
			t.Fatal(got)
		}
		must(os.Remove(filepath.Join(root, "b")))
	}
	must(os.Mkdir(filepath.Join(root, "b"), 0755))
	if got := run().UndoFiles[1].Conflict; got != "directory" {
		t.Fatal(got)
	}
	must(os.Remove(filepath.Join(root, "b")))
	write("b", "created")
	// Hold publication so cleanup deferred until after publish cannot pass.
	e.pubMu.Lock()
	done := make(chan error, 1)
	go func() {
		res, err := e.Repository(t.Context(), p)
		if err == nil && !res.Undone {
			err = fmt.Errorf("undo failed")
		}
		done <- err
	}()
	func() {
		defer e.pubMu.Unlock()
		deadline := time.Now().Add(5 * time.Second)
		for {
			tools, x := e.store.TurnTools(ss.ID, id)
			must(x)
			var tc protocol.ToolPayload
			must(json.Unmarshal(tools[0].Payload, &tc))
			if tc.Undone {
				entries, x := os.ReadDir(root)
				must(x)
				clean := true
				for _, entry := range entries {
					if strings.HasPrefix(entry.Name(), ".shoal-") {
						clean = false
					}
				}
				if clean {
					return
				}
			}
			if time.Now().After(deadline) {
				t.Error("undo artifacts present before event publication")
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	must(<-done)
	check("a", "uncommitted")
	check("d", "old")
	if _, err = os.Stat(filepath.Join(root, "b")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	write("a", "again")
	if !run().Undone {
		t.Fatal("lost undo marker")
	}
	check("a", "again")
	tools, err := e.store.TurnTools(ss.ID, id)
	must(err)
	for _, it := range tools {
		var tc protocol.ToolPayload
		must(json.Unmarshal(it.Payload, &tc))
		if !tc.Undone {
			t.Fatal(it.ID)
		}
	}
	must(e.DeleteSession(ss.ID))
	trees, err := e.turnTrees()
	must(err)
	if len(trees) != 0 {
		t.Fatal("retained undo snapshots")
	}
}

// A turn made outside Git must not become reversible when Git is initialized later.
func TestUndoNeedsGitAndBothSnapshots(t *testing.T) {
	root := t.TempDir()
	e, err := Open(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	w, err := e.AddWorkspace(protocol.WorkspaceAddParams{Name: "test", RootPath: root})
	if err != nil {
		t.Fatal(err)
	}
	ss, err := e.store.CreateSession(protocol.SessionCreateParams{WorkspaceID: w.ID, Provider: protocol.ProviderPi})
	if err != nil {
		t.Fatal(err)
	}
	start, _, _, _, err := e.store.StartUserTurn("test", protocol.TurnStartParams{SessionID: ss.ID, Input: protocol.TurnInput{Text: "edit"}})
	if err != nil {
		t.Fatal(err)
	}
	id := start.Turn.ID
	if err = e.captureTurnTree(t.Context(), ss.ID, root, id); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"./main.go", "a/./b.go", "../outside", ".git/config", "a/../unsafe", "bad\x00name"} {
		payload, err := json.Marshal(protocol.ToolPayload{Name: "Edit", Status: "completed", FilePath: name})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = e.store.UpsertItemAndEventTx(protocol.Item{SessionID: ss.ID, TurnID: id, ID: fmt.Sprint("tool-", i), Kind: protocol.ItemToolCall, Status: "completed", Payload: payload}, protocol.EventToolFinished, nil); err != nil {
			t.Fatal(err)
		}
	}
	e.finishTurnByID(ss.ID, id, protocol.TurnCompleted, "", protocol.EventTurnFinished)
	p := protocol.RepositoryRequest{SessionID: ss.ID, WorkspaceID: w.ID, TurnID: id, Action: "turn.undo_preview"}
	if _, err = e.Repository(t.Context(), p); err == nil {
		t.Fatal("undo enabled without Git")
	}
	if err = exec.Command("git", "-C", root, "init").Run(); err != nil {
		t.Fatal(err)
	}
	r, err := e.Repository(t.Context(), p)
	if err != nil || len(r.UndoFiles) != 6 || r.UndoToken != "" {
		t.Fatalf("%v: %+v", err, r.UndoFiles)
	}
	for _, f := range r.UndoFiles {
		want := "outside"
		if f.Path == "main.go" || f.Path == "a/b.go" {
			want = "missing"
		}
		if f.Conflict != want {
			t.Errorf("%s: got %s", f.Path, f.Conflict)
		}
	}
}

func TestUndoRelativePath(t *testing.T) {
	for _, name := range []string{"a/../b", "../outside", ".GiT/config", "a/.git/config", "bad\x00name"} {
		if _, ok := undoRelativePath(t.TempDir(), name); ok {
			t.Errorf("accepted %q", name)
		}
	}
	if rel, ok := undoRelativePath(t.TempDir(), "a/./b.go"); !ok || rel != "a/b.go" {
		t.Fatal(rel, ok)
	}
	real, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err = os.Symlink(real, alias); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err = os.Symlink(real, filepath.Join(real, "loop")); err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{{alias, real}, {real, alias}} {
		dir, reported := pair[0], pair[1]
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		rel, ok := undoRelativePath(dir, filepath.Join(reported, "deleted.go"))
		if !ok || rel != "deleted.go" {
			t.Errorf("root alias rejected: %s", rel)
		}
		rel, ok = undoRelativePath(dir, filepath.Join(reported, "loop", "deleted.go"))
		change := undoChange{UndoFile: protocol.UndoFile{Path: rel, Action: "delete"}}
		if !ok || rel != "loop/deleted.go" || change.check(root) != "link" {
			t.Errorf("internal link not blocked: %s", rel)
		}
	}
}
