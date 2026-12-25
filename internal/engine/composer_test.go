package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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

func runTestGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"LC_ALL=C",
		"GIT_AUTHOR_NAME=test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func completionValues(items []protocol.Completion) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Value
	}
	return out
}

func TestCompleteAtGitIgnoreAndDerivedDirs(t *testing.T) {
	root := t.TempDir()
	writeFile := func(rel, content string) {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	writeFile(".gitignore", "dist/\ntarget/\n")
	writeFile("src/pkg/main.go", "package pkg\n")
	writeFile("dist/bundle.js", "ignored")
	writeFile("target/app.o", "ignored")
	writeFile(".secret/hidden.go", "secret")
	writeFile(".env", "SECRET=1")

	runTestGit(t, root, "init", "-q")
	runTestGit(t, root, "add", ".gitignore", "src/pkg/main.go")
	runTestGit(t, root, "commit", "-q", "-m", "init")

	// Untracked non-ignored file should be included via --others --exclude-standard.
	writeFile("src/pkg/untracked.go", "package pkg\n")

	symlinkCreated := os.Symlink(
		filepath.Join(root, "src", "pkg", "main.go"),
		filepath.Join(root, "src", "link.go"),
	) == nil

	eng, err := Open(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "git-repo", RootPath: root})
	if err != nil {
		t.Fatal(err)
	}

	items, err := eng.Complete(context.Background(), protocol.CompletionParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderCodex,
		Trigger:     "@",
		Query:       "",
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	vals := completionValues(items)
	for _, want := range []string{"src/", "src/pkg/", "src/pkg/main.go", "src/pkg/untracked.go"} {
		if !slices.Contains(vals, want) {
			t.Fatalf("missing expected completion %q in %v", want, vals)
		}
	}
	for _, forbidden := range []string{"dist/", "dist/bundle.js", "target/", "target/app.o", ".secret/", ".secret/hidden.go", ".env", ".gitignore"} {
		if slices.Contains(vals, forbidden) {
			t.Fatalf("unexpected ignored/dot completion %q in %v", forbidden, vals)
		}
	}
	if symlinkCreated && slices.Contains(vals, "src/link.go") {
		t.Fatalf("symlink src/link.go should be excluded: %v", vals)
	}
}

func TestCompleteAtCacheTTLAndSingleflight(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "initial.go"), []byte("package src\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, root, "init", "-q")
	runTestGit(t, root, "add", "src/initial.go")
	runTestGit(t, root, "commit", "-q", "-m", "init")

	eng, err := Open(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "sf-repo", RootPath: root})
	if err != nil {
		t.Fatal(err)
	}

	var nowMu sync.Mutex
	curTime := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	eng.composerIndex.now = func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return curTime
	}

	var builds atomic.Int64
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	origBuild := eng.composerIndex.buildFn
	eng.composerIndex.buildFn = func(ctx context.Context, r string, maxEntries int) ([]composerIndexEntry, error) {
		n := builds.Add(1)
		if n == 1 {
			select {
			case started <- struct{}{}:
			default:
			}
			<-release
		}
		return origBuild(ctx, r, maxEntries)
	}

	const concurrency = 6
	var wg sync.WaitGroup
	errs := make(chan error, concurrency)
	for range concurrency {
		wg.Add(1)
		go func() {
			defer wg.Done()
			items, err := eng.Complete(context.Background(), protocol.CompletionParams{
				WorkspaceID: ws.ID,
				Provider:    protocol.ProviderCodex,
				Trigger:     "@",
				Query:       "initial",
			})
			if err != nil {
				errs <- err
				return
			}
			if !slices.Contains(completionValues(items), "src/initial.go") {
				errs <- fmt.Errorf("missing src/initial.go in %v", items)
			}
		}()
	}

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for singleflight build to start")
	}
	// Give sibling goroutines time to join the in-flight build before releasing it.
	time.Sleep(30 * time.Millisecond)
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if got := builds.Load(); got != 1 {
		t.Fatalf("concurrent cold build count = %d, want 1", got)
	}

	// Cache hit within TTL must not trigger a rebuild.
	items, err := eng.Complete(context.Background(), protocol.CompletionParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderCodex,
		Trigger:     "@",
		Query:       "initial",
	})
	if err != nil || !slices.Contains(completionValues(items), "src/initial.go") {
		t.Fatalf("cache hit failed: items=%v err=%v", items, err)
	}
	if got := builds.Load(); got != 1 {
		t.Fatalf("cache hit triggered rebuild: builds=%d, want 1", got)
	}

	// Create a new file and advance clock past TTL to verify refresh.
	if err := os.WriteFile(filepath.Join(root, "src", "after_ttl.go"), []byte("package src\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	nowMu.Lock()
	curTime = curTime.Add(composerIndexTTL + time.Second)
	nowMu.Unlock()

	items, err = eng.Complete(context.Background(), protocol.CompletionParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderCodex,
		Trigger:     "@",
		Query:       "after_ttl",
	})
	if err != nil {
		t.Fatalf("post-TTL Complete: %v", err)
	}
	if !slices.Contains(completionValues(items), "src/after_ttl.go") {
		t.Fatalf("new file not visible after TTL expiry: %v", completionValues(items))
	}
	if got := builds.Load(); got != 2 {
		t.Fatalf("post-TTL build count = %d, want 2", got)
	}
}

func TestCompleteAtNonGitFallbackAndSymlinks(t *testing.T) {
	root := t.TempDir()
	writeFile := func(rel string) {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	writeFile("src/app.go")
	writeFile("dist/a.js")
	writeFile("target/b.o")
	writeFile("__pycache__/c.pyc")
	writeFile("Pods/d.m")
	writeFile("DerivedData/e.o")
	writeFile("node_modules/f.js")
	writeFile("vendor/g.go")
	writeFile("build/h.out")
	writeFile(".hidden/i.go")

	symlinkCreated := os.Symlink(
		filepath.Join(root, "src", "app.go"),
		filepath.Join(root, "src", "link.go"),
	) == nil

	eng, err := Open(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "plain-dir", RootPath: root})
	if err != nil {
		t.Fatal(err)
	}

	items, err := eng.Complete(context.Background(), protocol.CompletionParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderCodex,
		Trigger:     "@",
		Query:       "",
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	vals := completionValues(items)
	for _, want := range []string{"src/", "src/app.go"} {
		if !slices.Contains(vals, want) {
			t.Fatalf("missing %q in %v", want, vals)
		}
	}
	for _, forbidden := range []string{
		"dist/", "dist/a.js",
		"target/", "target/b.o",
		"__pycache__/", "__pycache__/c.pyc",
		"Pods/", "Pods/d.m",
		"DerivedData/", "DerivedData/e.o",
		"node_modules/", "node_modules/f.js",
		"vendor/", "vendor/g.go",
		"build/", "build/h.out",
		".hidden/", ".hidden/i.go",
	} {
		if slices.Contains(vals, forbidden) {
			t.Fatalf("fallback walk should exclude %q: %v", forbidden, vals)
		}
	}
	if symlinkCreated && slices.Contains(vals, "src/link.go") {
		t.Fatalf("fallback walk should exclude symlink src/link.go: %v", vals)
	}
}

func TestCompleteAtSingleflightCancelDoesNotPoisonNewCaller(t *testing.T) {
	root := t.TempDir()
	eng, err := Open(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "sf-cancel", RootPath: root})
	if err != nil {
		t.Fatal(err)
	}

	firstStarted := make(chan struct{})
	firstCanceled := make(chan struct{})
	firstTeardownGate := make(chan struct{})
	firstExited := make(chan struct{})
	var builds atomic.Int64

	eng.composerIndex.buildFn = func(ctx context.Context, _ string, _ int) ([]composerIndexEntry, error) {
		if builds.Add(1) == 1 {
			close(firstStarted)
			<-ctx.Done()
			close(firstCanceled)
			// Hold the first goroutine in teardown so caller B arrives before it exits.
			<-firstTeardownGate
			defer close(firstExited)
			return nil, ctx.Err()
		}
		return []composerIndexEntry{{value: "src/fresh.go", lower: "src/fresh.go"}}, nil
	}

	ctxA, cancelA := context.WithCancel(context.Background())
	errA := make(chan error, 1)
	go func() {
		_, err := eng.Complete(ctxA, protocol.CompletionParams{
			WorkspaceID: ws.ID,
			Provider:    protocol.ProviderCodex,
			Trigger:     "@",
			Query:       "fresh",
		})
		errA <- err
	}()

	select {
	case <-firstStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("first build never started")
	}

	cancelA()
	select {
	case <-firstCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("first build context was not canceled")
	}
	select {
	case got := <-errA:
		if !errors.Is(got, context.Canceled) {
			t.Fatalf("caller A err = %v, want context.Canceled", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("caller A did not return after cancel")
	}

	// While flight A is still in teardown, caller B must start a fresh flight and succeed.
	items, err := eng.Complete(context.Background(), protocol.CompletionParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderCodex,
		Trigger:     "@",
		Query:       "fresh",
	})
	if err != nil {
		t.Fatalf("caller B failed while flight A was tearing down: %v", err)
	}
	if !slices.Contains(completionValues(items), "src/fresh.go") {
		t.Fatalf("caller B items = %v, want src/fresh.go", completionValues(items))
	}
	if got := builds.Load(); got != 2 {
		t.Fatalf("builds = %d, want 2", got)
	}

	// Release flight A teardown and verify it does not corrupt the cache populated by B.
	close(firstTeardownGate)
	select {
	case <-firstExited:
	case <-time.After(2 * time.Second):
		t.Fatal("first build goroutine did not exit")
	}
	items, err = eng.Complete(context.Background(), protocol.CompletionParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderCodex,
		Trigger:     "@",
		Query:       "fresh",
	})
	if err != nil || !slices.Contains(completionValues(items), "src/fresh.go") {
		t.Fatalf("post-teardown cache hit failed: items=%v err=%v", items, err)
	}
	if got := builds.Load(); got != 2 {
		t.Fatalf("post-teardown cache hit triggered rebuild: builds=%d, want 2", got)
	}
}

func TestCompleteAtDeadlineReturnsPartialEntriesFromCanceledBuild(t *testing.T) {
	root := t.TempDir()
	eng, err := Open(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "partial-timeout", RootPath: root})
	if err != nil {
		t.Fatal(err)
	}

	var builds atomic.Int64
	eng.composerIndex.buildFn = func(ctx context.Context, _ string, _ int) ([]composerIndexEntry, error) {
		if builds.Add(1) == 1 {
			<-ctx.Done()
			// Simulate buildComposerGitIndex returning partial entries when get()
			// cancels buildCtx upon caller deadline expiry.
			return []composerIndexEntry{{value: "src/partial.go", lower: "src/partial.go"}}, ctx.Err()
		}
		return []composerIndexEntry{
			{value: "src/partial.go", lower: "src/partial.go"},
			{value: "src/complete.go", lower: "src/complete.go"},
		}, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	items, err := eng.Complete(ctx, protocol.CompletionParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderCodex,
		Trigger:     "@",
		Query:       "partial",
	})
	if err != nil {
		t.Fatalf("expected partial results without error on deadline, got err=%v", err)
	}
	if !slices.Contains(completionValues(items), "src/partial.go") {
		t.Fatalf("missing partial match in %v", completionValues(items))
	}

	// Partial results must not be cached, so a follow-up call runs a full build.
	items, err = eng.Complete(context.Background(), protocol.CompletionParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderCodex,
		Trigger:     "@",
		Query:       "complete",
	})
	if err != nil {
		t.Fatalf("follow-up Complete: %v", err)
	}
	if !slices.Contains(completionValues(items), "src/complete.go") {
		t.Fatalf("missing src/complete.go in %v", completionValues(items))
	}
	if got := builds.Load(); got != 2 {
		t.Fatalf("builds = %d, want 2 (partial result should not be cached)", got)
	}
}

func TestCompleteAtIgnoredSubdirWorkspaceFallsBackToWalk(t *testing.T) {
	parent := t.TempDir()
	writeFile := func(base, rel, content string) {
		full := filepath.Join(base, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	writeFile(parent, ".gitignore", "dist/\n")
	writeFile(parent, "README.md", "root\n")
	runTestGit(t, parent, "init", "-q")
	runTestGit(t, parent, "add", ".gitignore", "README.md")
	runTestGit(t, parent, "commit", "-q", "-m", "init")

	subRoot := filepath.Join(parent, "dist", "app")
	writeFile(subRoot, "main.go", "package main\n")
	writeFile(subRoot, "sub/util.go", "package sub\n")

	eng, err := Open(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "ignored-subdir", RootPath: subRoot})
	if err != nil {
		t.Fatal(err)
	}

	items, err := eng.Complete(context.Background(), protocol.CompletionParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderCodex,
		Trigger:     "@",
		Query:       "",
	})
	if err != nil {
		t.Fatalf("Complete in ignored subdir workspace: %v", err)
	}
	vals := completionValues(items)
	for _, want := range []string{"main.go", "sub/", "sub/util.go"} {
		if !slices.Contains(vals, want) {
			t.Fatalf("missing %q in ignored-subdir walk fallback results %v", want, vals)
		}
	}
}
