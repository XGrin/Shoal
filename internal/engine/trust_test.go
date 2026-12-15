package engine

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

func TestProjectTrustCheck(t *testing.T) {
	ad := &fakeAdapter{provider: protocol.ProviderPi}
	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()
	ctx := context.Background()
	addProject := func(name, root string) protocol.Workspace {
		t.Helper()
		ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: name, RootPath: root})
		if err != nil {
			t.Fatalf("AddWorkspace %s: %v", name, err)
		}
		return ws
	}
	check := func(params protocol.ProjectTrustCheckParams) protocol.ProjectTrustStatus {
		t.Helper()
		st, err := eng.ProjectTrustCheck(params)
		if err != nil {
			t.Fatalf("ProjectTrustCheck %+v: %v", params, err)
		}
		return st
	}

	// A project without Pi resources needs no decision.
	plain := addProject("Plain", t.TempDir())
	if st := check(protocol.ProjectTrustCheckParams{WorkspaceID: plain.ID, Provider: protocol.ProviderPi}); st.Required {
		t.Fatalf("project without Pi resources asked for trust: %+v", st)
	}
	// Neither does one with a bare .pi folder.
	bare := addProject("Bare", t.TempDir())
	if err := os.MkdirAll(filepath.Join(bare.RootPath, ".pi"), 0o755); err != nil {
		t.Fatal(err)
	}
	if st := check(protocol.ProjectTrustCheckParams{WorkspaceID: bare.ID, Provider: protocol.ProviderPi}); st.Required {
		t.Fatalf("bare .pi folder asked for trust: %+v", st)
	}
	// Project skills do, for the project itself and by name.
	skilled := addProject("Skilled", t.TempDir())
	if err := os.MkdirAll(filepath.Join(skilled.RootPath, ".pi", "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	if st := check(protocol.ProjectTrustCheckParams{WorkspaceID: skilled.ID, Provider: protocol.ProviderPi}); !st.Required || st.Workspace.ID != skilled.ID || st.Workspace.Name != "Skilled" || !slices.Equal(st.Resources, []string{".pi/skills"}) {
		t.Fatalf("project skills did not ask for trust: %+v", st)
	}
	// A worktree conversation is asked about its own folder.
	if st := check(protocol.ProjectTrustCheckParams{WorkspaceID: skilled.ID, WorktreePath: t.TempDir(), Provider: protocol.ProviderPi}); st.Required {
		t.Fatalf("worktree without Pi resources asked for trust: %+v", st)
	}
	// So is a project under a folder holding .agents/skills.
	ancestor := t.TempDir()
	if err := os.MkdirAll(filepath.Join(ancestor, ".agents", "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	nested := addProject("Nested", filepath.Join(ancestor, "nested"))
	if st := check(protocol.ProjectTrustCheckParams{WorkspaceID: nested.ID, Provider: protocol.ProviderPi}); !st.Required || !slices.Equal(st.Resources, []string{".agents/skills"}) {
		t.Fatalf("ancestor .agents/skills did not ask for trust: %+v", st)
	}
	// Other agents decide for themselves.
	if st := check(protocol.ProjectTrustCheckParams{WorkspaceID: skilled.ID, Provider: protocol.ProviderCodex}); st.Required {
		t.Fatalf("non-Pi agent asked for trust: %+v", st)
	}

	// An existing conversation is asked by its own agent.
	sess, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: skilled.ID, Provider: protocol.ProviderPi})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if st := check(protocol.ProjectTrustCheckParams{SessionID: sess.ID}); !st.Required || st.Workspace.ID != skilled.ID {
		t.Fatalf("existing conversation did not ask for trust: %+v", st)
	}
	sub, err := eng.Subscribe(sess.ID, 0)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Close()
	runTurn := func(requestID string) {
		t.Helper()
		if _, err := eng.StartTurn(ctx, "client-1", protocol.TurnStartParams{SessionID: sess.ID, RequestID: requestID, Input: protocol.TurnInput{Text: "hi"}}); err != nil {
			t.Fatalf("StartTurn %s: %v", requestID, err)
		}
		for {
			select {
			case ev := <-sub.Events:
				if ev.Kind == protocol.EventTurnFinished || ev.Kind == protocol.EventTurnFailed {
					return
				}
			case <-time.After(10 * time.Second):
				t.Fatalf("turn %s did not finish", requestID)
			}
		}
	}
	starts := func() (int, harness.StartOptions) {
		ad.mu.Lock()
		defer ad.mu.Unlock()
		return len(ad.sessions), ad.lastOpts
	}

	// Undecided, the conversation starts with no decision for the agent.
	runTurn("req-undecided")
	if n, opts := starts(); n != 1 || opts.ProjectTrust != protocol.ProjectTrustUndecided {
		t.Fatalf("undecided start: n=%d opts=%+v", n, opts)
	}
	// The recorded decision ends the asking and reaches the agent.
	trusted := protocol.ProjectTrustTrusted
	if _, err := eng.UpdateWorkspace(protocol.WorkspaceUpdateParams{WorkspaceID: skilled.ID, PiTrust: &trusted}); err != nil {
		t.Fatalf("UpdateWorkspace: %v", err)
	}
	if st := check(protocol.ProjectTrustCheckParams{SessionID: sess.ID}); st.Required {
		t.Fatalf("trusted project still asked for trust: %+v", st)
	}
	runTurn("req-trusted")
	if n, opts := starts(); n != 2 || opts.ProjectTrust != protocol.ProjectTrustTrusted {
		t.Fatalf("trusted start: n=%d opts=%+v", n, opts)
	}
	// Changing it restarts the agent under the new decision.
	declined := protocol.ProjectTrustDeclined
	if _, err := eng.UpdateWorkspace(protocol.WorkspaceUpdateParams{WorkspaceID: skilled.ID, PiTrust: &declined}); err != nil {
		t.Fatalf("UpdateWorkspace: %v", err)
	}
	runTurn("req-declined")
	if n, opts := starts(); n != 3 || opts.ProjectTrust != protocol.ProjectTrustDeclined {
		t.Fatalf("declined start: n=%d opts=%+v", n, opts)
	}
	// An unknown decision is refused.
	maybe := protocol.ProjectTrust("maybe")
	if _, err := eng.UpdateWorkspace(protocol.WorkspaceUpdateParams{WorkspaceID: skilled.ID, PiTrust: &maybe}); err == nil {
		t.Fatal("unknown trust decision accepted")
	}
	// A conversation outside any project is still decided for: nothing loads.
	if trust, err := eng.sessionProjectTrust(protocol.Session{Provider: protocol.ProviderPi}); err != nil || trust != protocol.ProjectTrustDeclined {
		t.Fatalf("projectless Pi conversation: trust=%q err=%v", trust, err)
	}
	if trust, err := eng.sessionProjectTrust(protocol.Session{Provider: protocol.ProviderCodex}); err != nil || trust != protocol.ProjectTrustUndecided {
		t.Fatalf("other agent given a Pi decision: trust=%q err=%v", trust, err)
	}
}

func TestPiTrustResourcesIn(t *testing.T) {
	if got := piTrustResourcesIn(""); len(got) != 0 {
		t.Fatalf("empty folder has resources: %v", got)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	// The user's own .agents/skills is a user resource, not a project one.
	if _, err := os.Stat(filepath.Join(home, ".agents", "skills")); err == nil {
		if got := piTrustResourcesIn(home); len(got) != 0 {
			t.Fatalf("user-level .agents/skills counted as project resources: %v", got)
		}
	}
	dir := t.TempDir()
	for _, entry := range []string{"settings.json", "mcp.json", "extensions", "prompts", "themes", "SYSTEM.md", "APPEND_SYSTEM.md"} {
		if err := os.MkdirAll(filepath.Join(dir, ".pi"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".pi", entry), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if got := piTrustResourcesIn(dir); !slices.Equal(got, []string{".pi/" + entry}) {
			t.Fatalf(".pi/%s not detected: %v", entry, got)
		}
		if err := os.Remove(filepath.Join(dir, ".pi", entry)); err != nil {
			t.Fatal(err)
		}
	}
	// A project's .agents/skills counts from a nested conversation folder too, listed after its own .pi entries.
	if err := os.MkdirAll(filepath.Join(dir, ".agents", "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "a", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := piTrustResourcesIn(filepath.Join(dir, "a", "b")); !slices.Equal(got, []string{".agents/skills"}) {
		t.Fatalf("nested folder did not see the project's .agents/skills: %v", got)
	}
	if err := os.MkdirAll(filepath.Join(dir, "a", ".pi", "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := piTrustResourcesIn(filepath.Join(dir, "a")); !slices.Equal(got, []string{".pi/skills", ".agents/skills"}) {
		t.Fatalf("own .pi entry not listed before the ancestor's .agents/skills: %v", got)
	}
}
