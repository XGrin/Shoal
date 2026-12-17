package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

func TestStageFiles(t *testing.T) {
	files := []protocol.Attachment{
		{Name: "Report.PDF", MIME: protocol.FileMIME, Data: []byte("%PDF-1.7")},
		{Name: "sheet.xlsx", MIME: protocol.FileMIME, Data: []byte("PK\x03\x04")},
		{Name: "README", MIME: protocol.FileMIME, Data: []byte("raw")},
		{Name: "bad.<ext>", MIME: protocol.FileMIME, Data: []byte("x")},
		{Name: "报表.png", MIME: "image/png", Data: []byte("\x89PNG")},
	}
	dir, note, err := stageFiles(files)
	if err != nil {
		t.Fatal(err)
	}
	defer removeAttachmentDir(dir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if got := strings.Join(names, ","); got != "1-Report.PDF,2-sheet.xlsx,3-README,4-bad._ext_,5-__.png" {
		t.Fatalf("staged as %q", got)
	}
	for i := range names {
		got, err := os.ReadFile(filepath.Join(dir, names[i]))
		if err != nil || !bytes.Equal(got, files[i].Data) {
			t.Fatalf("%s: %v", names[i], err)
		}
	}
	// Zeron's trailer: every file by path, with the original name only where staging changed it.
	if want := "\n\nAttached files (local files — open them to view):\n- " + filepath.Join(dir, "1-Report.PDF"); !strings.HasPrefix(note, want) {
		t.Fatalf("note %q does not start with %q", note, want)
	}
	for _, want := range []string{"\n- " + filepath.Join(dir, "5-__.png"), " — \"bad.<ext>\"", " — \"报表.png\""} {
		if !strings.Contains(note, want) {
			t.Fatalf("note lacks %q: %s", want, note)
		}
	}
	if strings.Contains(note, " — \"sheet.xlsx\"") {
		t.Fatal("note repeats an unchanged name")
	}
	if dir, note, err := stageFiles(nil); err != nil || dir != "" || note != "" {
		t.Fatalf("staged without files: %q %q %v", dir, note, err)
	}
}

// The journal records attachment names as message data, with or without text, and the
// prompt carries only the staged paths.
func TestJournalRecordsAttachmentNames(t *testing.T) {
	prompts := make(chan harness.PromptInput, 2)
	ad := &captureAdapter{provider: protocol.ProviderPi, onPrompt: func(in harness.PromptInput) { prompts <- in }}
	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	sess, err := eng.CreateSession(protocol.SessionCreateParams{Provider: protocol.ProviderPi})
	if err != nil {
		t.Fatal(err)
	}
	files := []protocol.Attachment{{Name: "ref.txt", MIME: protocol.FileMIME, Data: []byte("spec")}, {Name: "keep this instruction.txt", MIME: protocol.FileMIME, Data: []byte("x")}}
	for _, text := range []string{"inspect", ""} {
		if _, err := eng.StartTurn(context.Background(), "rpc", protocol.TurnStartParams{SessionID: sess.ID, Input: protocol.TurnInput{Text: text, Attachments: files}}); err != nil {
			t.Fatal(err)
		}
		select {
		case in := <-prompts:
			if strings.Contains(in.Text, "📎") || !strings.Contains(in.Text, filepath.FromSlash("/1-ref.txt")) || !strings.Contains(in.Text, filepath.FromSlash("/2-keep_this_instruction.txt")) {
				t.Fatalf("prompt %q", in.Text)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for the prompt")
		}
		snap, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID})
		if err != nil {
			t.Fatal(err)
		}
		var last protocol.MessagePayload
		for _, it := range snap.Items {
			if it.Kind == protocol.ItemUserMessage {
				if err := json.Unmarshal(it.Payload, &last); err != nil {
					t.Fatal(err)
				}
			}
		}
		if last.Text != text || !slices.Equal(last.Attachments, protocol.AttachmentNames(files)) {
			t.Fatalf("journal has %+v", last)
		}
		// The fake adapter ends its turn asynchronously; the next one needs the session free.
		deadline := time.Now().Add(3 * time.Second)
		for snap.Session.ActiveTurnID != "" {
			if time.Now().After(deadline) {
				t.Fatal("turn did not finish")
			}
			time.Sleep(5 * time.Millisecond)
			if snap, err = eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID}); err != nil {
				t.Fatal(err)
			}
		}
	}

	// Every reader of the journal sees the names, including the attachment-only turn.
	names := protocol.AttachmentNames(files)
	items, err := eng.Store().HandoffItems(sess.ID, "", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	var filesOnly protocol.Item
	for _, it := range items {
		var m protocol.MessagePayload
		if json.Unmarshal(it.Payload, &m) == nil && it.Kind == protocol.ItemUserMessage && m.Text == "" {
			filesOnly = it
		}
	}
	var m protocol.MessagePayload
	if filesOnly.ID == "" || json.Unmarshal(filesOnly.Payload, &m) != nil || !slices.Equal(m.Attachments, names) {
		t.Fatalf("handoff projection of the attachment-only turn: %+v", m)
	}
	rec, cut, err := encodeHandoffRecord(filesOnly, sess.ID, "", false, 1024)
	if err != nil || cut || !strings.Contains(rec, `"attachments":["ref.txt","keep this instruction.txt"]`) || strings.Contains(rec, `"text"`) {
		t.Fatalf("handoff record: rec=%s cut=%v err=%v", rec, cut, err)
	}
	raw, err := eng.callSessionsRead(sess.ID, json.RawMessage(fmt.Sprintf(`{"session_id":%q,"view":"messages"}`, sess.ID)))
	if err != nil || strings.Count(raw, `"attachments":["ref.txt","keep this instruction.txt"]`) != 2 {
		t.Fatalf("sessions_read output: %s err=%v", raw, err)
	}
}

// A request that already committed its turn when Close begins must still get its
// directory into the sweep instead of outliving the Engine.
func TestCloseWaitsForAdmittedTurn(t *testing.T) {
	fake := &captureAdapter{provider: protocol.ProviderPi}
	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{fake}})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := eng.CreateSession(protocol.SessionCreateParams{Provider: protocol.ProviderPi})
	if err != nil {
		t.Fatal(err)
	}
	probe := fmt.Sprintf("close-race-%d.txt", time.Now().UnixNano())
	eng.wakeMu.Lock()
	started := make(chan error, 1)
	go func() {
		_, err := eng.StartTurn(context.Background(), "rpc", protocol.TurnStartParams{SessionID: sess.ID, Input: protocol.TurnInput{Text: "inspect", Attachments: []protocol.Attachment{{Name: probe, MIME: protocol.FileMIME, Data: []byte("spec")}}}})
		started <- err
	}()
	// The transaction is committed once the user message is in the journal; StartTurn then
	// blocks on wakeMu before it registers the staged directory.
	deadline := time.Now().Add(3 * time.Second)
	for {
		snap, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID})
		if err != nil {
			t.Fatal(err)
		}
		if len(snap.Items) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("turn was not committed")
		}
		time.Sleep(5 * time.Millisecond)
	}
	created := stagedProbeDirs(probe)
	if len(created) != 1 {
		t.Fatalf("staged %d directories during admission, want 1", len(created))
	}
	closed := make(chan error, 1)
	go func() { closed <- eng.Close() }()
	// Close sets the flag under the same lock it counts under, so once the flag is observed
	// no request can join any more and the only way forward is the admitted one finishing.
	deadline = time.Now().Add(3 * time.Second)
	for {
		eng.admitMu.Lock()
		closing := eng.closing
		eng.admitMu.Unlock()
		if closing {
			break
		}
		if time.Now().After(deadline) {
			eng.wakeMu.Unlock()
			t.Fatal("Close never reached admission")
		}
		time.Sleep(2 * time.Millisecond)
	}
	// Close is parked on the admitted request while it holds wakeMu. A Close that skipped the
	// wait would return before the directory is registered and leave it behind, which the
	// outlived check below catches.
	eng.wakeMu.Unlock()
	if err := <-started; err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	if err := <-closed; err != nil {
		t.Fatalf("Close: %v", err)
	}
	for dir := range created {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("staged directory outlived the Engine: %s", dir)
		}
	}
	if _, err := eng.StartTurn(context.Background(), "rpc", protocol.TurnStartParams{SessionID: sess.ID, Input: protocol.TurnInput{Text: "late"}}); err == nil {
		t.Fatal("StartTurn accepted after Close")
	}
}

// stagedProbeDirs finds the directories holding this test's uniquely named file, so
// other packages staging their own files at the same time do not count.
func stagedProbeDirs(name string) map[string]bool {
	out := map[string]bool{}
	matches, _ := filepath.Glob(filepath.Join(os.TempDir(), "shoal-files-*"))
	for _, m := range matches {
		if _, err := os.Stat(filepath.Join(m, "1-"+name)); err == nil {
			out[m] = true
		}
	}
	return out
}

type draftCatalog struct{ *fakeAdapter }

func (draftCatalog) Commands(context.Context, string) ([]protocol.Completion, error) {
	return []protocol.Completion{{Value: "review", Skill: true, Detail: "global"}, {Value: "shared", Skill: true, Detail: "provider"}, {Value: "help"}}, nil
}

func TestDraftAndReopenedSkillCatalog(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"project", "shared"} {
		dir := filepath.Join(root, ".agents", "skills", name)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ad := draftCatalog{&fakeAdapter{provider: protocol.ProviderPi}}
	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "test", RootPath: root})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"", sess.ID} {
		for _, tc := range []struct {
			trigger, query string
			count          int
		}{{"/", "", 4}, {"$", "", 3}, {"/", "skill:rev", 1}} {
			items, err := eng.Complete(context.Background(), protocol.CompletionParams{SessionID: id, WorkspaceID: ws.ID, Provider: protocol.ProviderPi, Trigger: tc.trigger, Query: tc.query})
			if err != nil || len(items) != tc.count || items[0].Value != "review" {
				t.Fatalf("catalog %v: %v %v", tc, items, err)
			}
		}
	}
}
