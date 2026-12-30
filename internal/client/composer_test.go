package client_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

func TestComposerAcrossEngine(t *testing.T) {
	prompts := make(chan string, 2)
	adapter := &fakeAdapter{provider: protocol.ProviderPi, onPrompt: func(_ context.Context, s *fakeSession, text string) {
		s.emit(harness.Event{Kind: harness.EventMessageCompleted, ItemID: "answer", Text: "reference answer" + strings.Repeat("中文", 2000)})
		tokens := int64(14399)
		s.emit(harness.Event{Kind: harness.EventContextUsage, Usage: protocol.ContextUsage{Tokens: &tokens, Window: 400000}})
		s.emit(harness.Event{Kind: harness.EventTurnCompleted})
		prompts <- text
	}}
	eng, _, url, token := startTestEngineServer(t, adapter)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	c := client.NewEngineClient(client.EngineClientOptions{DeltaCoalesce: -1})
	defer c.Close()
	c.AddHost(client.HostConfig{ID: "local", Kind: client.HostLocal, URL: url, Token: token})
	if err := c.ConnectHost(ctx, "local"); err != nil {
		t.Fatal(err)
	}
	if hosts := c.Hosts(); len(hosts) != 1 || !slices.Contains(hosts[0].Features, protocol.FeatureComposerGitHubComplete) {
		t.Fatalf("expected %q in host features, got %+v", protocol.FeatureComposerGitHubComplete, hosts)
	}
	root := t.TempDir()
	for _, path := range []string{"src/消息.go", ".agents/skills/review/SKILL.md", ".git/private.go"} {
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ws, err := c.AddWorkspace(ctx, "local", "project", root)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := c.CreateSession(ctx, "local", ws.ID, client.ProviderPi, "")
	if err != nil {
		t.Fatal(err)
	}
	p := protocol.CompletionParams{WorkspaceID: ws.ID, SessionID: sess.ID, Provider: protocol.ProviderPi, Trigger: "@", Query: ".go"}
	matches, err := c.Complete(ctx, "local", p)
	if err != nil || len(matches) != 1 || matches[0].Value != "src/消息.go" {
		t.Fatalf("files: %v %v", matches, err)
	}
	p.Trigger = "$"
	p.Query = "rev"
	matches, err = c.Complete(ctx, "local", p)
	if err != nil || len(matches) != 1 || matches[0].Value != "review" || !matches[0].Skill {
		t.Fatalf("skills: %v %v", matches, err)
	}
	// "#" completion in a non-git workspace returns structured no_remote sentinel over RPC.
	ghNoRemote, err := c.Complete(ctx, "local", protocol.CompletionParams{WorkspaceID: ws.ID, SessionID: sess.ID, Provider: protocol.ProviderPi, Trigger: "#", Query: "auth"})
	if err != nil || len(ghNoRemote) != 1 || ghNoRemote[0].Status != protocol.CompletionStatusNoRemote {
		t.Fatalf("expected no_remote sentinel over RPC, got %+v err=%v", ghNoRemote, err)
	}
	// Invalid owner/repo returns structured invalid_repo sentinel over RPC.
	ghBadRepo, err := c.Complete(ctx, "local", protocol.CompletionParams{WorkspaceID: ws.ID, SessionID: sess.ID, Provider: protocol.ProviderPi, Trigger: "#", Repo: "../evil", Query: "1"})
	if err != nil || len(ghBadRepo) != 1 || ghBadRepo[0].Status != protocol.CompletionStatusInvalidRepo {
		t.Fatalf("expected invalid_repo sentinel over RPC, got %+v err=%v", ghBadRepo, err)
	}
	if _, err = c.Complete(ctx, "local", protocol.CompletionParams{Trigger: "@", WorkspaceID: ws.ID, WorktreePath: t.TempDir()}); err == nil {
		t.Fatal("unregistered directory accepted")
	}
	p.WorkspaceID = "another"
	if _, err = c.Complete(ctx, "local", p); err == nil {
		t.Fatal("mixed workspaces accepted")
	}
	link := protocol.LinkChange{URL: "https://github.com/a/b/issues/42"}
	if err := c.ChangeGitHubLink(ctx, sess.Key(), link); err != nil {
		t.Fatal(err)
	}
	linked, err := eng.Store().GetSession(sess.ID)
	if err != nil || len(linked.GitHub) != 1 || linked.GitHub[0] != link.URL {
		t.Fatal(linked, err)
	}
	renamed := make(chan struct{}, 1)
	unsubscribe := c.Subscribe(func(ev client.Event) {
		if ev.Kind == client.EventSessionUpdated && ev.Session != nil && ev.Session.Key() == sess.Key() && ev.Session.Title == "renamed" {
			select {
			case renamed <- struct{}{}:
			default:
			}
		}
	})
	defer unsubscribe()
	beforeRows := c.Sessions("local", ws.ID)
	if len(beforeRows) != 1 {
		t.Fatalf("expected 1 session before rename, got %d", len(beforeRows))
	}
	beforeUpdatedAt := beforeRows[0].UpdatedAt
	beforeElapsed := beforeRows[0].ElapsedLabel
	time.Sleep(15 * time.Millisecond)
	if err = c.RenameSession(ctx, sess.Key(), " renamed "); err != nil {
		t.Fatal(err)
	}
	if rows := c.Sessions("local", ws.ID); len(rows) != 1 || rows[0].Title != "renamed" {
		t.Fatal("idle session title did not refresh after rename")
	} else if !rows[0].UpdatedAt.Equal(beforeUpdatedAt) || rows[0].ElapsedLabel != beforeElapsed {
		t.Fatalf("rename altered timestamp: got (%v, %q), want (%v, %q)", rows[0].UpdatedAt, rows[0].ElapsedLabel, beforeUpdatedAt, beforeElapsed)
	}
	if snap, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID}); err != nil {
		t.Fatal(err)
	} else if snap.Session.UpdatedAt.UnixMilli() != beforeUpdatedAt.UnixMilli() {
		t.Fatalf("persisted updated_at changed on rename: got %v, want %v", snap.Session.UpdatedAt, beforeUpdatedAt)
	}
	select {
	case <-renamed:
	case <-ctx.Done():
		t.Fatal("missing rename notification")
	}
	// Composer selections persist on the Engine without a turn and reach the client cache.
	model, perm, effort := "gpt-5.4-mini", protocol.PermWorkspaceWrite, "max"
	settings := make(chan struct{}, 1)
	unsubscribeSettings := c.Subscribe(func(ev client.Event) {
		if ev.Kind == client.EventSessionUpdated && ev.Session != nil && ev.Session.Key() == sess.Key() && ev.Session.ReasoningEffort == effort {
			select {
			case settings <- struct{}{}:
			default:
			}
		}
	})
	defer unsubscribeSettings()
	if err = c.UpdateSession(ctx, sess.Key(), protocol.SessionUpdateParams{Model: &model, PermissionMode: &perm, ReasoningEffort: &effort}); err != nil {
		t.Fatal(err)
	}
	if stored, err := eng.Store().GetSession(sess.ID); err != nil || stored.Model != model || stored.PermissionMode != perm || stored.ReasoningEffort != effort {
		t.Fatalf("UpdateSession did not reach the Engine: %+v %v", stored, err)
	}
	if rows := c.Sessions("local", ws.ID); len(rows) != 1 || rows[0].Model != model || rows[0].PermissionMode != perm || rows[0].ReasoningEffort != effort {
		t.Fatalf("client cache did not take the stored selection: %+v", rows)
	} else if !rows[0].UpdatedAt.Equal(beforeUpdatedAt) {
		t.Fatalf("composer selection altered updated_at: got %v, want %v", rows[0].UpdatedAt, beforeUpdatedAt)
	}
	select {
	case <-settings:
	case <-ctx.Done():
		t.Fatal("missing composer selection notification")
	}
	opts := client.SendOptions{Attachments: []protocol.Attachment{{Name: "ref.txt", MIME: protocol.FileMIME, Data: []byte("private attachment body")}}}
	if err = c.SendMessage(ctx, sess.Key(), "inspect", opts); err != nil {
		t.Fatal(err)
	}
	select {
	case text := <-prompts:
		// The Agent reads the attachment by path; its body never enters the prompt.
		if !strings.Contains(text, filepath.FromSlash("/1-ref.txt")) || strings.Contains(text, "private attachment body") {
			t.Fatalf("attachment prompt: %s", text)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	waitFor(t, 3*time.Second, "live context usage", func() bool {
		rows := c.Sessions("local", ws.ID)
		return len(rows) == 1 && rows[0].Usage.Tokens != nil && *rows[0].Usage.Tokens == 14399 && rows[0].Usage.Window == 400000
	})
	snap, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID})
	if err != nil || snap.Session.Usage.Tokens == nil || *snap.Session.Usage.Tokens != 14399 || snap.Session.Usage.Window != 400000 {
		t.Fatalf("context snapshot: %v", err)
	}
	// Mentioning another session via [title](shoal-chat:<id>) sends lazy reference metadata, never the body.
	other, err := c.CreateSession(ctx, "local", ws.ID, client.ProviderPi, "")
	if err != nil {
		t.Fatal(err)
	}
	if err = c.SendMessage(ctx, other.Key(), "refer to [renamed](shoal-chat:"+sess.ID+")", client.SendOptions{}); err != nil {
		t.Fatal(err)
	}
	select {
	case text := <-prompts:
		if !strings.Contains(text, "shoal_sessions_read") || !strings.Contains(text, sess.ID) {
			t.Fatalf("missing lazy session reference metadata: %s", text)
		}
		if strings.Contains(text, "reference answer") {
			t.Fatalf("eager history body should not be injected into prompt: %s", text)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}
