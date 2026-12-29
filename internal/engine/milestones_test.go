package engine

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

type scriptedAdapter struct {
	provider protocol.Provider
	run      func(ctx context.Context, s *scriptedSession, input harness.PromptInput)
}

func (a *scriptedAdapter) Provider() protocol.Provider { return a.provider }
func (a *scriptedAdapter) Capabilities() protocol.Capabilities {
	return protocol.Capabilities{
		Provider:        a.provider,
		Available:       true,
		Resume:          true,
		Cancel:          true,
		Approvals:       true,
		Streaming:       true,
		PermissionModes: []protocol.PermissionMode{protocol.PermAsk, protocol.PermAuto},
	}
}
func (a *scriptedAdapter) Start(_ context.Context, _ harness.StartOptions) (harness.Session, error) {
	return &scriptedSession{id: "scripted-1", events: make(chan harness.Event, 64), run: a.run}, nil
}
func (a *scriptedAdapter) Resume(ctx context.Context, opts harness.ResumeOptions) (harness.Session, error) {
	s, err := a.Start(ctx, opts.StartOptions)
	if err != nil {
		return nil, err
	}
	s.(*scriptedSession).id = opts.ProviderSessionID
	return s, nil
}

type scriptedSession struct {
	id     string
	events chan harness.Event
	run    func(ctx context.Context, s *scriptedSession, input harness.PromptInput)
	mu     sync.Mutex
	closed bool
}

func (s *scriptedSession) ProviderSessionID() string    { return s.id }
func (s *scriptedSession) Events() <-chan harness.Event { return s.events }
func (s *scriptedSession) emit(ev harness.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.events <- ev
	}
}
func (s *scriptedSession) Prompt(ctx context.Context, input harness.PromptInput) error {
	go s.run(ctx, s, input)
	return nil
}
func (s *scriptedSession) Cancel(context.Context) error                        { return nil }
func (s *scriptedSession) RespondApproval(context.Context, string, bool) error { return nil }
func (s *scriptedSession) Close() error {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.events)
	}
	s.mu.Unlock()
	return nil
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Shoal Test",
		"GIT_AUTHOR_EMAIL=test@shoal.local",
		"GIT_COMMITTER_NAME=Shoal Test",
		"GIT_COMMITTER_EMAIL=test@shoal.local",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func initTestRepoWithBareRemote(t *testing.T) (repoDir, remoteDir string) {
	t.Helper()
	remoteDir = filepath.Join(t.TempDir(), "remote.git")
	if err := os.MkdirAll(remoteDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, remoteDir, "init", "--bare", "-b", "main")

	repoDir = filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, repoDir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repoDir, "add", "README.md")
	runGit(t, repoDir, "commit", "-m", "initial commit")
	runGit(t, repoDir, "remote", "add", "origin", remoteDir)
	runGit(t, repoDir, "push", "-u", "origin", "main")
	return repoDir, remoteDir
}

func TestEngineHelloAdvertisesMilestoneFeatures(t *testing.T) {
	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{&fakeAdapter{provider: protocol.ProviderCodex}}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	hello := eng.Hello()
	for _, feat := range []string{protocol.FeatureCompaction, protocol.FeatureModelRetry, protocol.FeatureGitEvents} {
		if !slices.Contains(hello.Features, feat) {
			t.Fatalf("Hello().Features missing %q: %v", feat, hello.Features)
		}
	}
}

func TestEngineCompactionPersistenceAndRecovery(t *testing.T) {
	dataDir := t.TempDir()
	wsDir := t.TempDir()
	before := int64(118000)
	after := int64(24000)

	runningReady := make(chan struct{})
	releaseFail := make(chan struct{})
	adapter := &scriptedAdapter{
		provider: protocol.ProviderPi,
		run: func(_ context.Context, s *scriptedSession, input harness.PromptInput) {
			switch input.Text {
			case "compact-ok":
				s.emit(harness.Event{
					Kind:   harness.EventCompactionStarted,
					ItemID: "cmp-1",
					Compaction: &harness.CompactionInfo{
						CompactionID: "cmp-1",
						Status:       protocol.CompactionRunning,
						Reason:       "threshold",
						TokensBefore: &before,
					},
				})
				s.emit(harness.Event{
					Kind:   harness.EventCompactionUpdated,
					ItemID: "cmp-1",
					Compaction: &harness.CompactionInfo{
						CompactionID: "cmp-1",
						Status:       protocol.CompactionRunning,
						SummaryDelta: "Kept auth fix",
					},
				})
				s.emit(harness.Event{
					Kind:   harness.EventCompactionCompleted,
					ItemID: "cmp-1",
					Compaction: &harness.CompactionInfo{
						CompactionID: "cmp-1",
						Status:       protocol.CompactionCompleted,
						TokensBefore: &before,
						TokensAfter:  &after,
						Summary:      "Kept auth fix and tests",
					},
				})
				s.emit(harness.Event{Kind: harness.EventTurnCompleted})
			case "compact-fail-mid-turn":
				s.emit(harness.Event{
					Kind:   harness.EventCompactionStarted,
					ItemID: "cmp-stuck",
					Compaction: &harness.CompactionInfo{
						CompactionID: "cmp-stuck",
						Status:       protocol.CompactionRunning,
					},
				})
				close(runningReady)
				<-releaseFail
				s.emit(harness.Event{Kind: harness.EventTurnFailed, Error: "provider disconnected"})
			}
		},
	}

	eng, err := Open(Config{DataDir: dataDir, Adapters: []harness.Adapter{adapter}})
	if err != nil {
		t.Fatal(err)
	}
	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "proj", RootPath: wsDir})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderPi,
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := eng.StartTurn(context.Background(), "c1", protocol.TurnStartParams{
		SessionID: sess.ID,
		Input:     protocol.TurnInput{Text: "compact-ok"},
	}); err != nil {
		t.Fatal(err)
	}

	waitForTurnDone := func() protocol.SessionSnapshot {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			snap, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID})
			if err == nil && snap.ActiveTurn == nil {
				return snap
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatal("timed out waiting for turn completion")
		return protocol.SessionSnapshot{}
	}

	snap := waitForTurnDone()
	var compItems []protocol.Item
	for _, it := range snap.Items {
		if it.Kind == protocol.ItemCompaction {
			compItems = append(compItems, it)
		}
	}
	if len(compItems) != 1 {
		t.Fatalf("expected single upserted compaction item, got %d", len(compItems))
	}
	var cp protocol.CompactionPayload
	if err := json.Unmarshal(compItems[0].Payload, &cp); err != nil {
		t.Fatal(err)
	}
	if cp.Status != protocol.CompactionCompleted || cp.Summary != "Kept auth fix and tests" || cp.TokensBefore == nil || *cp.TokensBefore != before || cp.TokensAfter == nil || *cp.TokensAfter != after {
		t.Fatalf("unexpected persisted compaction payload: %+v", cp)
	}

	// Start a turn that fails mid-compaction and verify running compaction finalizes cleanly.
	if _, err := eng.StartTurn(context.Background(), "c1", protocol.TurnStartParams{
		SessionID: sess.ID,
		Input:     protocol.TurnInput{Text: "compact-fail-mid-turn"},
	}); err != nil {
		t.Fatal(err)
	}
	<-runningReady
	// Wait until Engine records the running compaction in transient state.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		got, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID})
		if err == nil && got.Session.Compacting {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	close(releaseFail)
	snap = waitForTurnDone()
	if snap.Session.Compacting {
		t.Fatalf("expected Compacting=false after turn failure")
	}
	var failedItem *protocol.CompactionPayload
	for _, it := range snap.Items {
		if it.Kind == protocol.ItemCompaction {
			var p protocol.CompactionPayload
			if json.Unmarshal(it.Payload, &p) == nil && p.CompactionID == "cmp-stuck" {
				failedItem = &p
			}
		}
	}
	if failedItem == nil || failedItem.Status != protocol.CompactionFailed || !strings.Contains(failedItem.Error, "provider disconnected") {
		t.Fatalf("expected running compaction to finalize as failed, got %+v", failedItem)
	}

	// Simulate crash recovery of a running compaction item on Engine restart.
	stuckPayload, _ := json.Marshal(protocol.CompactionPayload{CompactionID: "cmp-crash", Status: protocol.CompactionRunning})
	_, err = eng.Store().UpsertItemAndEventTx(protocol.Item{
		ID:        "item-crash-cmp",
		SessionID: sess.ID,
		TurnID:    snap.Turns[len(snap.Turns)-1].ID,
		Kind:      protocol.ItemCompaction,
		Status:    string(protocol.CompactionRunning),
		Payload:   stuckPayload,
	}, protocol.EventCompactionUpdated, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Mark that turn running in DB so RecoverInterruptedOnStartup picks it up.
	if err := eng.Close(); err != nil {
		t.Fatal(err)
	}

	eng2, err := Open(Config{DataDir: dataDir, Adapters: []harness.Adapter{adapter}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng2.Close()
	snap2, err := eng2.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID})
	if err != nil {
		t.Fatal(err)
	}
	foundPersisted := false
	for _, it := range snap2.Items {
		if it.Kind == protocol.ItemCompaction && it.ID == compItems[0].ID {
			foundPersisted = true
		}
	}
	if !foundPersisted {
		t.Fatalf("expected compaction item to survive engine restart")
	}
}

func TestEngineModelRetryBroadcastSanitizedAndTransient(t *testing.T) {
	retrySent := make(chan struct{})
	releaseTurn := make(chan struct{})
	adapter := &scriptedAdapter{
		provider: protocol.ProviderCodex,
		run: func(_ context.Context, s *scriptedSession, _ harness.PromptInput) {
			s.emit(harness.Event{
				Kind: harness.EventModelRetry,
				Retry: &harness.RetryInfo{
					Attempt:     2,
					MaxAttempts: 5,
					DelayMS:     12000,
					Error:       "429 Too Many Requests Authorization: Bearer sk-secret-token-1234567890",
				},
			})
			close(retrySent)
			<-releaseTurn
			s.emit(harness.Event{Kind: harness.EventMessageDelta, ItemID: "m1", Text: "recovered"})
			s.emit(harness.Event{Kind: harness.EventMessageCompleted, ItemID: "m1", Text: "recovered"})
			s.emit(harness.Event{Kind: harness.EventTurnCompleted})
		},
	}

	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{adapter}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	var hostEvents []protocol.SessionEvent
	var evMu sync.Mutex
	unsub := eng.AddHostHook(func(ev protocol.SessionEvent) {
		if ev.Kind == protocol.EventModelRetryUpdated {
			evMu.Lock()
			hostEvents = append(hostEvents, ev)
			evMu.Unlock()
		}
	})
	defer unsub()

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "proj", RootPath: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderCodex})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := eng.StartTurn(context.Background(), "c1", protocol.TurnStartParams{
		SessionID: sess.ID,
		Input:     protocol.TurnInput{Text: "trigger-retry"},
	}); err != nil {
		t.Fatal(err)
	}
	<-retrySent

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID})
		if err == nil && snap.Session.ModelRetry != nil && snap.Session.ModelRetry.Active {
			if snap.Session.ModelRetry.Attempt != 2 || snap.Session.ModelRetry.MaxAttempts != 5 {
				t.Fatalf("unexpected ModelRetry: %+v", snap.Session.ModelRetry)
			}
			if strings.Contains(snap.Session.ModelRetry.LastError, "sk-secret-token") {
				t.Fatalf("ModelRetry leaked secret token: %q", snap.Session.ModelRetry.LastError)
			}
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	close(releaseTurn)
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snap, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID})
		if err == nil && snap.ActiveTurn == nil {
			if snap.Session.ModelRetry != nil {
				t.Fatalf("expected ModelRetry cleared after turn completion, got %+v", snap.Session.ModelRetry)
			}
			for _, it := range snap.Items {
				if it.Kind != protocol.ItemUserMessage && it.Kind != protocol.ItemAssistantMessage {
					t.Fatalf("unexpected persisted item from transient retry: %+v", it.Kind)
				}
			}
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	evMu.Lock()
	defer evMu.Unlock()
	if len(hostEvents) < 2 {
		t.Fatalf("expected active + cleared retry host events, got %d", len(hostEvents))
	}
}

func TestEngineGitEventsVerifiedAndNoFalsePositives(t *testing.T) {
	repoDir, _ := initTestRepoWithBareRemote(t)
	exitZero := 0
	exitOne := 1

	var eng *Engine
	var sessID string
	waitForToolRecorded := func(toolCallID string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			snap, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sessID})
			if err == nil {
				for _, it := range snap.Items {
					if it.Kind == protocol.ItemToolCall && (it.Status == "completed" || it.Status == "failed") {
						var tp protocol.ToolPayload
						if json.Unmarshal(it.Payload, &tp) == nil && tp.ToolCallID == toolCallID {
							return
						}
					}
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for tool %s to be processed", toolCallID)
	}

	waitForGitEventCount := func(want int) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			snap, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sessID})
			if err == nil {
				n := 0
				for _, it := range snap.Items {
					if it.Kind == protocol.ItemGitEvent {
						n++
					}
				}
				if n >= want {
					return
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %d git events", want)
	}

	adapter := &scriptedAdapter{
		provider: protocol.ProviderClaude,
		run: func(_ context.Context, s *scriptedSession, input harness.PromptInput) {
			runTool := func(id, cmdStr string, wantGitCount int, execFn func() (string, int)) {
				s.emit(harness.Event{
					Kind:   harness.EventToolStarted,
					ItemID: id,
					Tool:   &harness.ToolInfo{ToolCallID: id, Name: "Bash", Category: "execute", Command: cmdStr, Status: "running"},
				})
				out, code := execFn()
				status := "completed"
				ec := &exitZero
				if code != 0 {
					status = "failed"
					ec = &exitOne
				}
				s.emit(harness.Event{
					Kind:   harness.EventToolCompleted,
					ItemID: id,
					Tool: &harness.ToolInfo{
						ToolCallID: id, Name: "Bash", Category: "execute", Command: cmdStr,
						Output: out, Status: status, ExitCode: ec,
					},
				})
				waitForToolRecorded(id)
				if wantGitCount > 0 {
					waitForGitEventCount(wantGitCount)
				}
			}

			// 1. Compound switch + commit (must emit switch then commit in order).
			runTool("t1", `git switch -c feat/login && git commit --allow-empty -m "fix login race"`, 2, func() (string, int) {
				runGit(t, repoDir, "switch", "-c", "feat/login")
				out := runGit(t, repoDir, "commit", "--allow-empty", "-m", "fix login race")
				return out, 0
			})

			// 2. First push of new branch (PushCount should be nil, honest target).
			runTool("t2", `git push -u origin feat/login`, 3, func() (string, int) {
				out := runGit(t, repoDir, "push", "-u", "origin", "feat/login")
				return out, 0
			})

			// 3. Two more commits then push (PushCount must be exact: 2).
			runTool("t3", `git commit --allow-empty -m "add test 1"`, 4, func() (string, int) {
				return runGit(t, repoDir, "commit", "--allow-empty", "-m", "add test 1"), 0
			})
			runTool("t4", `git commit --allow-empty -m "add test 2"`, 5, func() (string, int) {
				return runGit(t, repoDir, "commit", "--allow-empty", "-m", "add test 2"), 0
			})
			runTool("t5", `git push`, 6, func() (string, int) {
				return runGit(t, repoDir, "push"), 0
			})

			// 4. gh pr create emitting real GitHub PR URL.
			runTool("t6", `gh pr create --title "fix(auth): resolve login race"`, 7, func() (string, int) {
				return "Creating pull request for feat/login into main\nhttps://github.com/XGrin/Shoal/pull/182\n", 0
			})

			// 5. Real commit + push with --porcelain must be detected with exact count 1.
			runTool("t14", `git commit --allow-empty -m "porcelain commit"`, 8, func() (string, int) {
				return runGit(t, repoDir, "commit", "--allow-empty", "-m", "porcelain commit"), 0
			})
			runTool("t15", `git push --porcelain`, 9, func() (string, int) {
				return runGit(t, repoDir, "push", "--porcelain"), 0
			})

			// 6. Negative cases that must NEVER emit Git events:
			// a) Failed commit
			runTool("t7", `git commit -m "should fail"`, 0, func() (string, int) {
				return "nothing to commit", 1
			})
			// b) Dry-run push
			runTool("t8", `git push --dry-run origin feat/login`, 0, func() (string, int) {
				return "To remote.git", 0
			})
			// c) Branch listing
			runTool("t9", `git branch`, 0, func() (string, int) {
				return "* feat/login\n  main", 0
			})
			// d) File checkout (not branch switch)
			runTool("t10", `git checkout -- README.md`, 0, func() (string, int) {
				return runGit(t, repoDir, "checkout", "--", "README.md"), 0
			})
			// e) Up-to-date push (standard output)
			runTool("t11", `git push`, 0, func() (string, int) {
				return "Everything up-to-date", 0
			})
			// f) Up-to-date push with --porcelain (emits "=\t... [up to date]" without "Everything up-to-date")
			runTool("t12", `git push --porcelain`, 0, func() (string, int) {
				return runGit(t, repoDir, "push", "--porcelain"), 0
			})
			// g) Quiet up-to-date push (empty output, no ref change)
			runTool("t13", `git push -q`, 0, func() (string, int) {
				return runGit(t, repoDir, "push", "-q"), 0
			})

			s.emit(harness.Event{Kind: harness.EventTurnCompleted})
		},
	}

	var err error
	eng, err = Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{adapter}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "repo", RootPath: repoDir})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderClaude})
	if err != nil {
		t.Fatal(err)
	}
	sessID = sess.ID

	if _, err := eng.StartTurn(context.Background(), "c1", protocol.TurnStartParams{
		SessionID: sess.ID,
		Input:     protocol.TurnInput{Text: "do-git-ops"},
	}); err != nil {
		t.Fatal(err)
	}

	var snap protocol.SessionSnapshot
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		snap, err = eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID})
		if err == nil && snap.ActiveTurn == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if snap.ActiveTurn != nil {
		t.Fatal("timed out waiting for git events turn")
	}

	var gitEvents []protocol.GitEventPayload
	for _, it := range snap.Items {
		if it.Kind == protocol.ItemGitEvent {
			var ge protocol.GitEventPayload
			if err := json.Unmarshal(it.Payload, &ge); err != nil {
				t.Fatal(err)
			}
			gitEvents = append(gitEvents, ge)
		}
	}

	wantActions := []protocol.GitEventAction{
		protocol.GitEventSwitch,
		protocol.GitEventCommit,
		protocol.GitEventPush,
		protocol.GitEventCommit,
		protocol.GitEventCommit,
		protocol.GitEventPush,
		protocol.GitEventPRCreate,
		protocol.GitEventCommit,
		protocol.GitEventPush,
	}
	if len(gitEvents) != len(wantActions) {
		t.Fatalf("got %d git events %+v, want %d actions %v", len(gitEvents), gitEvents, len(wantActions), wantActions)
	}
	for i, want := range wantActions {
		if gitEvents[i].Action != want {
			t.Fatalf("gitEvents[%d].Action = %q, want %q (all=%+v)", i, gitEvents[i].Action, want, gitEvents)
		}
	}

	if gitEvents[0].Branch != "feat/login" || !gitEvents[0].CreatedBranch {
		t.Fatalf("unexpected switch event: %+v", gitEvents[0])
	}
	if gitEvents[1].CommitMessage != "fix login race" || gitEvents[1].ShortSHA == "" || len(gitEvents[1].CommitSHA) != 40 {
		t.Fatalf("unexpected first commit event: %+v", gitEvents[1])
	}
	if gitEvents[2].Remote != "origin/feat/login" || gitEvents[2].PushCount != nil {
		t.Fatalf("expected honest nil PushCount on initial branch push, got %+v", gitEvents[2])
	}
	if gitEvents[5].PushCount == nil || *gitEvents[5].PushCount != 2 {
		t.Fatalf("expected exact PushCount=2 on second push, got %+v", gitEvents[5])
	}
	if gitEvents[6].PRNumber != 182 || gitEvents[6].PRURL != "https://github.com/XGrin/Shoal/pull/182" || gitEvents[6].PRTitle != "fix(auth): resolve login race" {
		t.Fatalf("unexpected PR create event: %+v", gitEvents[6])
	}
	if gitEvents[8].Remote != "origin/feat/login" || gitEvents[8].PushCount == nil || *gitEvents[8].PushCount != 1 {
		t.Fatalf("expected exact PushCount=1 on porcelain push, got %+v", gitEvents[8])
	}
}

func TestParseGitPushInfoNoOpRejection(t *testing.T) {
	sameSHA := "1111111111111111111111111111111111111111"
	newSHA := "2222222222222222222222222222222222222222"
	before := gitBeforeSnapshot{upstream: "origin/main", upstreamSHA: sameSHA, validRepo: true}
	afterSame := gitAfterSnapshot{branch: "main", upstream: "origin/main", upstreamSHA: sameSHA, validRepo: true}
	afterMoved := gitAfterSnapshot{branch: "main", upstream: "origin/main", upstreamSHA: newSHA, validRepo: true}
	op := gitCandidateOp{action: protocol.GitEventPush}
	two := 2
	countTwo := func(_, _ string) *int { return &two }

	// Porcelain up-to-date output must never emit push event.
	porcelainUpToDate := "To /tmp/remote.git\n=\trefs/heads/main:refs/heads/main\t[up to date]\nDone\n"
	if _, _, ok := parseGitPushInfo(op, porcelainUpToDate, before, afterSame, countTwo); ok {
		t.Fatalf("expected porcelain [up to date] push to be rejected")
	}

	// Quiet push (`git push -q`) with empty output and unchanged upstream SHA must never emit.
	if _, _, ok := parseGitPushInfo(op, "", before, afterSame, countTwo); ok {
		t.Fatalf("expected quiet no-op push with unchanged upstream SHA to be rejected")
	}

	// Quiet push where upstream SHA genuinely moved is accepted with exact count.
	if remote, cnt, ok := parseGitPushInfo(op, "", before, afterMoved, countTwo); !ok || remote != "origin/main" || cnt == nil || *cnt != 2 {
		t.Fatalf("expected quiet push with moved upstream SHA to succeed, got remote=%q cnt=%v ok=%v", remote, cnt, ok)
	}

	// Porcelain fast-forward output is accepted with exact count.
	porcelainFF := "To /tmp/remote.git\n \trefs/heads/main:refs/heads/main\t1111111..2222222\nDone\n"
	if remote, cnt, ok := parseGitPushInfo(op, porcelainFF, before, afterMoved, countTwo); !ok || remote != "origin/main" || cnt == nil || *cnt != 2 {
		t.Fatalf("expected porcelain fast-forward push to succeed, got remote=%q cnt=%v ok=%v", remote, cnt, ok)
	}
}

func TestEngineCompactionSummaryChunkThrottling(t *testing.T) {
	adapter := &scriptedAdapter{
		provider: protocol.ProviderClaude,
		run: func(_ context.Context, s *scriptedSession, _ harness.PromptInput) {
			s.emit(harness.Event{
				Kind:   harness.EventCompactionStarted,
				ItemID: "cmp-throttle",
				Compaction: &harness.CompactionInfo{
					CompactionID: "cmp-throttle",
					Status:       protocol.CompactionRunning,
				},
			})
			for i := 0; i < 40; i++ {
				s.emit(harness.Event{
					Kind:   harness.EventCompactionUpdated,
					ItemID: "cmp-throttle",
					Compaction: &harness.CompactionInfo{
						CompactionID: "cmp-throttle",
						Status:       protocol.CompactionRunning,
						SummaryDelta: "word ",
					},
				})
			}
			s.emit(harness.Event{
				Kind:   harness.EventCompactionCompleted,
				ItemID: "cmp-throttle",
				Compaction: &harness.CompactionInfo{
					CompactionID: "cmp-throttle",
					Status:       protocol.CompactionCompleted,
				},
			})
			s.emit(harness.Event{Kind: harness.EventTurnCompleted})
		},
	}

	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{adapter}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "proj", RootPath: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderClaude})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.StartTurn(context.Background(), "c1", protocol.TurnStartParams{
		SessionID: sess.ID,
		Input:     protocol.TurnInput{Text: "compact-throttle"},
	}); err != nil {
		t.Fatal(err)
	}

	var snap protocol.SessionSnapshot
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snap, err = eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID})
		if err == nil && snap.ActiveTurn == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	events, err := eng.Store().ListEventsAfter(sess.ID, 0, 200)
	if err != nil {
		t.Fatal(err)
	}
	compEventCount := 0
	for _, ev := range events {
		if ev.Kind == protocol.EventCompactionUpdated {
			compEventCount++
		}
	}
	if compEventCount > 5 {
		t.Fatalf("expected throttled compaction writes (<= 5 events for 40 small chunks), got %d", compEventCount)
	}

	var gotSummary string
	for _, it := range snap.Items {
		if it.Kind == protocol.ItemCompaction {
			var p protocol.CompactionPayload
			if json.Unmarshal(it.Payload, &p) == nil {
				gotSummary = p.Summary
			}
		}
	}
	wantSummary := strings.TrimSpace(strings.Repeat("word ", 40))
	if gotSummary != wantSummary {
		t.Fatalf("expected final persisted summary of length %d, got %d", len(wantSummary), len(gotSummary))
	}
}
