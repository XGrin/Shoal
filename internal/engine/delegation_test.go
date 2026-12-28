package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

func TestSubagentWaitAndAutomaticWake(t *testing.T) {
	ctx := context.Background()
	parentAdapter := &scriptAdapter{
		provider: protocol.ProviderPi, opened: make(chan *scriptSession, 2), prompts: make(chan string, 3),
	}
	childAdapter := &scriptAdapter{provider: protocol.ProviderCodex, opened: make(chan *scriptSession, 2), prompts: make(chan string, 1)}
	e, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{parentAdapter, childAdapter}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	parent, err := e.CreateSession(protocol.SessionCreateParams{Provider: protocol.ProviderPi})
	if err != nil {
		t.Fatal(err)
	}
	sub, err := e.Subscribe(parent.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	start, err := e.StartTurn(ctx, "test", protocol.TurnStartParams{
		SessionID: parent.ID, Input: protocol.TurnInput{Text: "delegate the test task"},
	})
	if err != nil {
		t.Fatal(err)
	}
	parentProcess := readSubagentTestValue(t, parentAdapter.opened)
	readSubagentTestValue(t, parentAdapter.prompts)
	child, err := e.delegationTools(parent.ID).Start(ctx, protocol.DelegateParams{
		Provider: protocol.ProviderCodex, Task: "Inspect this test.",
	})
	if err != nil {
		t.Fatal(err)
	}
	if child.ParentSessionID != parent.ID || child.Provider != protocol.ProviderCodex {
		t.Fatalf("incorrect child session: %+v", child)
	}
	childProcess := readSubagentTestValue(t, childAdapter.opened)
	readSubagentTestValue(t, childAdapter.prompts)

	parentProcess.events <- harness.Event{Kind: harness.EventTurnCompleted}
	for {
		ev := readSubagentTestValue(t, sub.Events)
		if ev.TurnID == start.Turn.ID && ev.Kind == protocol.EventTurnFinished {
			var status struct {
				Waiting bool `json:"waiting_for_subagents"`
			}
			if err := json.Unmarshal(ev.Payload, &status); err != nil || !status.Waiting {
				t.Fatalf("missing waiting state: %s (%v)", ev.Payload, err)
			}
			break
		}
	}
	waiting, err := e.Store().GetSession(parent.ID)
	if err != nil || !waiting.WaitingForSubagents || waiting.ActiveTurnID != "" {
		t.Fatalf("parent should be waiting with no live turn: %+v (%v)", waiting, err)
	}

	childProcess.events <- harness.Event{Kind: harness.EventMessageCompleted, ItemID: "reply", Text: "Subagent result 42."}
	childProcess.events <- harness.Event{Kind: harness.EventTurnCompleted}
	prompt := readSubagentTestValue(t, parentAdapter.prompts)
	if !strings.Contains(prompt, "Subagent result 42.") {
		t.Fatalf("automatic turn did not receive child result: %s", prompt)
	}
	parentProcess.events <- harness.Event{Kind: harness.EventTurnCompleted}
	for {
		ev := readSubagentTestValue(t, sub.Events)
		if ev.TurnID != start.Turn.ID && ev.Kind == protocol.EventTurnFinished {
			break
		}
	}
	snapshot, err := e.GetSessionSnapshot(protocol.SessionGetParams{SessionID: parent.ID, Tail: true, ItemLimit: 40})
	if err != nil {
		t.Fatal(err)
	}
	var messages, delegations int
	for _, item := range snapshot.Items {
		switch item.Kind {
		case protocol.ItemUserMessage:
			messages++
		case protocol.ItemStatusNotice:
			var notice protocol.NoticePayload
			if json.Unmarshal(item.Payload, &notice) == nil && notice.ChildSessionID == child.ID {
				delegations++
				if notice.Detail != "completed" || item.TurnID != start.Turn.ID {
					t.Fatalf("original activity row did not receive completion: %+v", notice)
				}
			}
		}
	}
	if messages != 1 || delegations != 1 || snapshot.Session.WaitingForSubagents {
		t.Fatalf("want one user message, one child activity and an idle parent, got %d, %d and %+v", messages, delegations, snapshot.Session)
	}
}

func readSubagentTestValue[T any](t *testing.T, values <-chan T) T {
	t.Helper()
	select {
	case value, ok := <-values:
		if !ok {
			t.Fatal("subagent test channel closed before the expected event")
		}
		return value
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for subagent event")
		var zero T
		return zero
	}
}

func TestDelegateModelIDs(t *testing.T) {
	const id = "example/nas/group/deepseek-v4-1-flash-1017"
	caps := protocol.Capabilities{Provider: protocol.ProviderPi, ModelCatalog: []protocol.ModelInfo{{ID: id, DisplayName: "DeepSeek V4.1 Flash"}}}
	if got, err := delegateModel(caps, id); err != nil || got != id {
		t.Fatalf("model=%q err=%v", got, err)
	}
	if _, err := delegateModel(caps, "deepseek-v4.1-flash"); err == nil || !strings.Contains(err.Error(), id) {
		t.Fatalf("missing exact ID in error: %v", err)
	}
}

func TestProjectChildInheritsPermission(t *testing.T) {
	for _, mode := range []protocol.PermissionMode{protocol.PermReadOnly, protocol.PermAsk, protocol.PermWorkspaceWrite, protocol.PermFullAccess} {
		t.Run(string(mode), func(t *testing.T) {
			ad := &scriptAdapter{provider: protocol.ProviderPi, prompts: make(chan string, 1)}
			e, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{modesScript{ad, []protocol.PermissionMode{protocol.PermReadOnly, protocol.PermAsk, protocol.PermWorkspaceWrite, protocol.PermFullAccess}}}})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			ws, err := e.AddWorkspace(protocol.WorkspaceAddParams{Name: "test", RootPath: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			parent, err := e.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi, PermissionMode: mode})
			if err != nil {
				t.Fatal(err)
			}
			child, err := e.Delegate(context.Background(), "test", protocol.DelegateParams{ParentSessionID: parent.ID, Task: "test"})
			if err == nil {
				readSubagentTestValue(t, ad.prompts)
			}
			if err != nil || child.PermissionMode != parent.PermissionMode {
				t.Fatalf("child permission=%s err=%v", child.PermissionMode, err)
			}
		})
	}
}
func TestSubagentWaitClaimsReplyOnce(t *testing.T) {
	ad := &scriptAdapter{provider: protocol.ProviderPi, opened: make(chan *scriptSession, 2), prompts: make(chan string, 2)}
	e, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	parent, err := e.CreateSession(protocol.SessionCreateParams{Provider: protocol.ProviderPi, PermissionMode: protocol.PermAsk})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err = e.StartTurn(ctx, "test", protocol.TurnStartParams{SessionID: parent.ID, Input: protocol.TurnInput{Text: "delegate"}}); err != nil {
		t.Fatal(err)
	}
	readSubagentTestValue(t, ad.opened)
	readSubagentTestValue(t, ad.prompts)
	tools := e.delegationTools(parent.ID)
	if _, err := tools.Call(ctx, "shoal_subagents_start", json.RawMessage(`{"task":"test","permission_mode":"full-access"}`)); err == nil {
		t.Fatal("permission escalation")
	}
	done := make(chan error, 1)
	go func() {
		result, err := tools.Call(ctx, "shoal_subagents_start", json.RawMessage(`{"task":"short","mode":"wait","permission_mode":"read-only"}`))
		if err == nil && (!strings.Contains(result, "marker42") || !strings.Contains(result, "read-only")) {
			err = fmt.Errorf("unexpected receipt %q", result)
		}
		done <- err
	}()
	child := readSubagentTestValue(t, ad.opened)
	readSubagentTestValue(t, ad.prompts)
	child.events <- harness.Event{Kind: harness.EventMessageCompleted, ItemID: "reply", Text: "marker42"}
	child.events <- harness.Event{Kind: harness.EventTurnCompleted}
	if err := readSubagentTestValue(t, done); err != nil {
		t.Fatal(err)
	}
	if s, err := e.Store().GetSession(parent.ID); err != nil || s.WaitingForSubagents {
		t.Fatal("reply still queued", err)
	}
}

func TestScratchParentDelegationSharesDirectory(t *testing.T) {
	ad := &scriptAdapter{provider: protocol.ProviderPi, prompts: make(chan string, 2)}
	e, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()

	parent, err := e.CreateSession(protocol.SessionCreateParams{Provider: protocol.ProviderPi})
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(parent.CWD, "shared.txt")
	if err := os.WriteFile(marker, []byte("from parent"), 0o600); err != nil {
		t.Fatal(err)
	}
	child, err := e.Delegate(context.Background(), "test", protocol.DelegateParams{
		ParentSessionID: parent.ID,
		Task:            "read shared file",
	})
	if err != nil {
		t.Fatal(err)
	}
	readSubagentTestValue(t, ad.prompts)
	canonicalParent, _ := filepath.EvalSymlinks(parent.CWD)
	canonicalChild, _ := filepath.EvalSymlinks(child.CWD)
	if canonicalParent != canonicalChild {
		t.Fatalf("scratch child did not share parent directory: parent=%q child=%q", canonicalParent, canonicalChild)
	}
	if _, err := os.Stat(filepath.Join(child.CWD, "shared.txt")); err != nil {
		t.Fatalf("child cannot see parent scratch file: %v", err)
	}
}

func TestDelegatedWorktreeDisablesHooksAndDetachesUnderAsk(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init")
	git("-c", "user.email=test@example.invalid", "-c", "user.name=Shoal Test", "commit", "--allow-empty", "-m", "base")

	// Install a post-checkout hook that writes a sentinel file if executed.
	sentinel := filepath.Join(t.TempDir(), "hook-ran")
	hookPath := filepath.Join(root, ".git", "hooks", "post-checkout")
	if err := os.WriteFile(hookPath, []byte("#!/bin/sh\necho ran > "+sentinel+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	ad := &scriptAdapter{provider: protocol.ProviderPi, prompts: make(chan string, 2)}
	e, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()

	ws, err := e.AddWorkspace(protocol.WorkspaceAddParams{Name: "repo", RootPath: root})
	if err != nil {
		t.Fatal(err)
	}
	parent, err := e.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID, Provider: protocol.ProviderPi, PermissionMode: protocol.PermAsk,
	})
	if err != nil {
		t.Fatal(err)
	}
	child, err := e.Delegate(context.Background(), "test", protocol.DelegateParams{
		ParentSessionID: parent.ID, NewWorktree: true, Task: "inspect repo",
	})
	if err != nil {
		t.Fatal(err)
	}
	readSubagentTestValue(t, ad.prompts)

	if _, err := os.Stat(sentinel); err == nil {
		t.Fatal("delegated worktree creation executed untrusted repository post-checkout hook")
	}
	if branch := git("-C", child.CWD, "branch", "--show-current"); branch != "" {
		t.Fatalf("PermAsk delegated worktree should be detached, got branch %q", branch)
	}

	// Verify StartTurn pre-validates read-only child switch to unsupported provider before mutating session.
	roParent, err := e.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID, Provider: protocol.ProviderPi, PermissionMode: protocol.PermReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	roChild, err := e.Delegate(context.Background(), "test", protocol.DelegateParams{
		ParentSessionID: roParent.ID, Task: "read only",
	})
	if err != nil {
		t.Fatal(err)
	}
	readSubagentTestValue(t, ad.prompts)
	// Wait for child to finish or directly create an idle read-only child session to test StartTurn pre-validation.
	idleChild, err := e.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID, ParentSessionID: roParent.ID, Provider: protocol.ProviderPi, PermissionMode: protocol.PermReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = roChild
	e.adapters[protocol.ProviderClaude] = modesScript{&scriptAdapter{provider: protocol.ProviderClaude}, []protocol.PermissionMode{protocol.PermAsk}}
	if _, err := e.StartTurn(context.Background(), "test", protocol.TurnStartParams{
		SessionID: idleChild.ID, Provider: protocol.ProviderClaude, Input: protocol.TurnInput{Text: "switch"},
	}); !errors.Is(err, ErrPermissionMode) {
		t.Fatalf("expected ErrPermissionMode before mutating child session, got %v", err)
	}
	after, err := e.Store().GetSession(idleChild.ID)
	if err != nil || after.Provider != protocol.ProviderPi {
		t.Fatalf("failed StartTurn mutated session provider: %+v (%v)", after, err)
	}
}

func TestSubagentApprovalExpiryClearsParentNotice(t *testing.T) {
	for _, kind := range []harness.EventKind{harness.EventApprovalRequested, harness.EventQuestionRequested} {
		t.Run(string(kind), func(t *testing.T) { testSubagentRequestExpiry(t, kind) })
	}
}
func testSubagentRequestExpiry(t *testing.T, kind harness.EventKind) {
	ctx := context.Background()
	parentAdapter := &scriptAdapter{provider: protocol.ProviderPi, opened: make(chan *scriptSession, 2), prompts: make(chan string, 2)}
	childAdapter := &scriptAdapter{provider: protocol.ProviderCodex, opened: make(chan *scriptSession, 2), prompts: make(chan string, 2)}
	e, err := Open(Config{
		DataDir:         t.TempDir(),
		Adapters:        []harness.Adapter{parentAdapter, childAdapter},
		ApprovalTimeout: 120 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()

	parent, err := e.CreateSession(protocol.SessionCreateParams{Provider: protocol.ProviderPi, PermissionMode: protocol.PermAsk})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.StartTurn(ctx, "test", protocol.TurnStartParams{
		SessionID: parent.ID, Input: protocol.TurnInput{Text: "run child"},
	}); err != nil {
		t.Fatal(err)
	}
	readSubagentTestValue(t, parentAdapter.opened)
	readSubagentTestValue(t, parentAdapter.prompts)

	child, err := e.delegationTools(parent.ID).Start(ctx, protocol.DelegateParams{
		Provider: protocol.ProviderCodex, Task: "needs approval",
	})
	if err != nil {
		t.Fatal(err)
	}
	childProc := readSubagentTestValue(t, childAdapter.opened)
	readSubagentTestValue(t, childAdapter.prompts)

	if kind == harness.EventQuestionRequested {
		childProc.events <- harness.Event{Kind: kind, Question: &harness.QuestionRequest{Questions: []protocol.Question{{ID: "a", Text: "Platform"}}, Reply: func(protocol.UserQuestion) error { return nil }}}
	} else {
		childProc.events <- harness.Event{
			Kind: harness.EventApprovalRequested,
			Approval: &harness.ApprovalRequest{
				CorrelationID: "corr-expire-1",
				ToolName:      "Command",
				Command:       "touch expired.txt",
			},
		}

	}
	deadline := time.Now().Add(3 * time.Second)
	sawApproval := false
	clearedApproval := false
	for time.Now().Before(deadline) {
		snap, err := e.GetSessionSnapshot(protocol.SessionGetParams{SessionID: parent.ID, Tail: true, ItemLimit: 20})
		if err == nil {
			for _, it := range snap.Items {
				if it.Kind != protocol.ItemStatusNotice {
					continue
				}
				var n protocol.NoticePayload
				if json.Unmarshal(it.Payload, &n) == nil && n.ChildSessionID == child.ID {
					if n.Detail == string(protocol.TurnAwaitingUser) && (kind == harness.EventQuestionRequested || n.ChildApprovalID != "") {
						sawApproval = true
					} else if sawApproval && n.Detail == string(protocol.TurnRunning) {
						clearedApproval = true
					}
				}
			}
		}
		if clearedApproval {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !sawApproval || !clearedApproval {
		t.Fatalf("expected parent subagent notice to show then clear expired approval (saw=%v cleared=%v)", sawApproval, clearedApproval)
	}
}

type modesScript struct {
	*scriptAdapter
	modes []protocol.PermissionMode
}

func (a modesScript) Capabilities() protocol.Capabilities {
	caps := a.scriptAdapter.Capabilities()

	caps.PermissionModes = append([]protocol.PermissionMode(nil), a.modes...)
	return caps
}

func TestProviderSpecificPermissionModesAndCrossProviderDowngrade(t *testing.T) {
	codexAd := &scriptAdapter{provider: protocol.ProviderCodex, prompts: make(chan string, 4)}
	piAd := &scriptAdapter{provider: protocol.ProviderPi, prompts: make(chan string, 4)}
	claudeAd := &scriptAdapter{provider: protocol.ProviderClaude, prompts: make(chan string, 4)}
	e, err := Open(Config{
		DataDir: t.TempDir(),
		Adapters: []harness.Adapter{
			modesScript{scriptAdapter: codexAd, modes: []protocol.PermissionMode{protocol.PermReadOnly, protocol.PermAsk, protocol.PermWorkspaceWrite, protocol.PermAuto, protocol.PermFullAccess}},
			modesScript{scriptAdapter: piAd, modes: []protocol.PermissionMode{protocol.PermReadOnly, protocol.PermAsk, protocol.PermWorkspaceWrite, protocol.PermFullAccess}},
			modesScript{scriptAdapter: claudeAd, modes: []protocol.PermissionMode{protocol.PermAsk}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()

	// Pi and Claude reject PermAuto; Claude also rejects PermWorkspaceWrite and PermFullAccess.
	if _, err := e.CreateSession(protocol.SessionCreateParams{Provider: protocol.ProviderPi, PermissionMode: protocol.PermAuto}); !errors.Is(err, ErrPermissionMode) {
		t.Fatalf("expected ErrPermissionMode for Pi PermAuto, got %v", err)
	}
	if _, err := e.CreateSession(protocol.SessionCreateParams{Provider: protocol.ProviderClaude, PermissionMode: protocol.PermWorkspaceWrite}); !errors.Is(err, ErrPermissionMode) {
		t.Fatalf("expected ErrPermissionMode for Claude PermWorkspaceWrite, got %v", err)
	}

	// Codex supports PermAuto.
	codexParent, err := e.CreateSession(protocol.SessionCreateParams{Provider: protocol.ProviderCodex, PermissionMode: protocol.PermAuto})
	if err != nil {
		t.Fatalf("CreateSession(Codex, PermAuto): %v", err)
	}

	// Inherited delegation from Codex(auto) -> Pi downgrades to workspace-write (never escalates to full-access).
	childPi, err := e.Delegate(context.Background(), "test", protocol.DelegateParams{
		ParentSessionID: codexParent.ID,
		Provider:        protocol.ProviderPi,
		Task:            "check workspace",
	})
	if err != nil {
		t.Fatalf("Delegate Codex(auto) -> Pi inherit: %v", err)
	}
	readSubagentTestValue(t, piAd.prompts)
	if childPi.PermissionMode != protocol.PermWorkspaceWrite {
		t.Fatalf("expected downgraded child mode workspace-write, got %q", childPi.PermissionMode)
	}

	// Explicit unsupported mode on target provider is rejected.
	if _, err := e.Delegate(context.Background(), "test", protocol.DelegateParams{
		ParentSessionID: codexParent.ID,
		Provider:        protocol.ProviderPi,
		PermissionMode:  protocol.PermAuto,
		Task:            "explicit auto on pi",
	}); !errors.Is(err, ErrPermissionMode) {
		t.Fatalf("expected ErrPermissionMode for explicit Pi PermAuto delegation, got %v", err)
	}

	// Read-only parent must never escalate to ask when delegating to Claude.
	roParent, err := e.CreateSession(protocol.SessionCreateParams{Provider: protocol.ProviderPi, PermissionMode: protocol.PermReadOnly})
	if err != nil {
		t.Fatalf("CreateSession(Pi, PermReadOnly): %v", err)
	}
	if _, err := e.Delegate(context.Background(), "test", protocol.DelegateParams{
		ParentSessionID: roParent.ID,
		Provider:        protocol.ProviderClaude,
		Task:            "must not escalate",
	}); !errors.Is(err, ErrPermissionMode) {
		t.Fatalf("expected ErrPermissionMode when read-only parent delegates to Claude, got %v", err)
	}

	// Inherited delegation from Codex(auto) -> Claude downgrades to PermAsk.
	childClaude, err := e.Delegate(context.Background(), "test", protocol.DelegateParams{
		ParentSessionID: codexParent.ID,
		Provider:        protocol.ProviderClaude,
		Task:            "check claude downgrade",
	})
	if err != nil {
		t.Fatalf("Delegate Codex(auto) -> Claude inherit: %v", err)
	}
	readSubagentTestValue(t, claudeAd.prompts)
	if childClaude.PermissionMode != protocol.PermAsk {
		t.Fatalf("expected downgraded Claude child mode ask, got %q", childClaude.PermissionMode)
	}

	// Bogus explicit permission mode returns ErrPermissionMode (not ErrDelegationPermission).
	if _, err := e.Delegate(context.Background(), "test", protocol.DelegateParams{
		ParentSessionID: codexParent.ID,
		Provider:        protocol.ProviderCodex,
		PermissionMode:  protocol.PermissionMode("bogus"),
		Task:            "invalid mode",
	}); !errors.Is(err, ErrPermissionMode) {
		t.Fatalf("expected ErrPermissionMode for bogus permission mode, got %v", err)
	}

	// UpdateSession rejects empty permission_mode and unsupported mode for provider.
	emptyPerm := protocol.PermissionMode("")
	if _, err := e.UpdateSession(protocol.SessionUpdateParams{SessionID: codexParent.ID, PermissionMode: &emptyPerm}); !errors.Is(err, ErrPermissionMode) {
		t.Fatalf("expected ErrPermissionMode for empty UpdateSession permission_mode, got %v", err)
	}
	autoPerm := protocol.PermAuto
	if _, err := e.UpdateSession(protocol.SessionUpdateParams{SessionID: childPi.ID, PermissionMode: &autoPerm}); !errors.Is(err, ErrPermissionMode) {
		t.Fatalf("expected ErrPermissionMode for Pi UpdateSession PermAuto, got %v", err)
	}

	// shoal_agents_list exposes per-provider permission_modes.
	agentsJSON, err := e.delegationTools(codexParent.ID).Call(context.Background(), "shoal_agents_list", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("shoal_agents_list: %v", err)
	}
	if !strings.Contains(agentsJSON, `"permission_modes":["read-only","ask","workspace-write","auto","full-access"]`) ||
		!strings.Contains(agentsJSON, `"permission_modes":["read-only","ask","workspace-write","full-access"]`) ||
		!strings.Contains(agentsJSON, `"permission_modes":["ask"]`) {
		t.Fatalf("shoal_agents_list missing per-provider permission_modes: %s", agentsJSON)
	}

	// Simulate a stored session whose mode the adapter cannot enforce.
	ws, err := e.AddWorkspace(protocol.WorkspaceAddParams{Name: "restricted", RootPath: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	stored, err := e.Store().CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderClaude, PermissionMode: protocol.PermWorkspaceWrite})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.StartTurn(t.Context(), "test", protocol.TurnStartParams{SessionID: stored.ID, Input: protocol.TurnInput{Text: "hello"}}); !errors.Is(err, ErrPermissionMode) {
		t.Fatalf("unsupported stored mode: %v", err)
	}
	after, err := e.Store().GetSession(stored.ID)
	if err != nil || after.PermissionMode != stored.PermissionMode || after.ActiveTurnID != "" || after.LastSeq != stored.LastSeq {
		t.Fatalf("rejected turn changed session: %+v %v", after, err)
	}

}
