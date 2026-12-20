package ui

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
)

type deferredComposerClient struct {
	client.Client
	sends       []client.SendOptions
	sendDone    func(error)
	createDone  func(client.Session, []client.Item, []client.DiffFile, error)
	detailCalls int
	activated   client.SessionKey
}

func (c *deferredComposerClient) SendMessageAsync(_ context.Context, _ client.SessionKey, _ string, opts client.SendOptions, done func(error)) {
	c.sends = append(c.sends, opts)
	c.sendDone = done
}

func (c *deferredComposerClient) CreateSessionAsync(ctx context.Context, host, workspace string, provider client.Provider, model string, done func(client.Session, []client.Item, []client.DiffFile, error)) {
	c.CreateSessionAtAsync(ctx, host, workspace, provider, model, client.SessionLocation{}, done)
}

func (c *deferredComposerClient) CreateSessionAtAsync(_ context.Context, _, _ string, _ client.Provider, _ string, _ client.SessionLocation, done func(client.Session, []client.Item, []client.DiffFile, error)) {
	c.createDone = done
}

func (c *deferredComposerClient) SessionDetail(key client.SessionKey) (client.Session, []client.Item, []client.DiffFile, error) {
	c.detailCalls++
	return c.Client.SessionDetail(key)
}

func (c *deferredComposerClient) ActivateSession(key client.SessionKey) {
	c.activated = key
	c.Client.ActivateSession(key)
}

func TestAsyncSendDraftAcrossNavigation(t *testing.T) {
	for _, scenario := range []string{"accepted", "new text", "new attachment", "failed"} {
		t.Run(scenario, func(t *testing.T) {
			c := &deferredComposerClient{Client: client.NewMockClient(client.MockOptions{})}
			a := NewApp(c, Options{})
			sess := a.activeSess.Peek()
			sess.State = client.SessionIdle
			a.setActiveSession(sess)
			key := sess.Key()
			tt := newUITester(t, a.View, 1100, 800)
			defer tt.Close()
			tt.Frame()
			a.draft.Set("send this")
			a.compose.files.Set([]protocol.Attachment{{Name: "sent.txt", Data: []byte("sent")}})
			tt.Frame()
			a.sendPrepared(key, "send this", a.composerSendOptions(key.HostID))
			if len(c.sends) != 1 || !c.sends[0].PreserveDraft {
				t.Fatal("submission must leave draft cleanup to the UI")
			}
			requestID := c.sends[0].RequestID
			if scenario == "new text" {
				a.draft.Set("next message")
			}
			if scenario == "new attachment" {
				a.compose.files.Set(append(a.compose.files.Peek(), protocol.Attachment{Name: "next.txt", Data: []byte("next")}))
			}
			other, err := c.Client.CreateSession(context.Background(), key.HostID, sess.WorkspaceID, sess.Provider, sess.Model)
			if err != nil {
				t.Fatal(err)
			}
			a.selectSession(other.Key(), false)
			var sendErr error
			if scenario == "failed" {
				sendErr = context.DeadlineExceeded
			}
			c.sendDone(sendErr)
			tt.Frame()
			a.selectSession(key, false)
			wantText, wantFiles := "send this", 1
			switch scenario {
			case "accepted":
				wantText, wantFiles = "", 0
			case "new text":
				wantText = "next message"
			case "new attachment":
				wantFiles = 2
			}
			if a.draft.Peek() != wantText || len(a.compose.files.Peek()) != wantFiles {
				t.Fatalf("draft after return: text=%q files=%d", a.draft.Peek(), len(a.compose.files.Peek()))
			}
			if scenario == "failed" {
				a.sendPrepared(key, "send this", a.composerSendOptions(key.HostID))
				if len(c.sends) != 2 || c.sends[1].RequestID != requestID {
					t.Fatal("retry must reuse the original request ID")
				}
			}
		})
	}
}

func TestAsyncQueueWaitsForObservedTurnBoundary(t *testing.T) {
	for _, earlyBoundary := range []bool{false, true} {
		t.Run(map[bool]string{false: "ack before idle", true: "idle before ack"}[earlyBoundary], func(t *testing.T) {
			c := &deferredComposerClient{Client: client.NewMockClient(client.MockOptions{})}
			a := NewApp(c, Options{})
			sess := a.activeSess.Peek()
			sess.State = client.SessionIdle
			a.setActiveSession(sess)
			key := sess.Key()
			tt := newUITester(t, a.View, 1100, 800)
			defer tt.Close()
			tt.Frame()
			a.compose.setQueue(key, []queuedMessage{{id: 1, text: "first"}, {id: 2, text: "second"}})
			c.detailCalls = 0
			a.sendQueued(key)
			if len(a.compose.queues[key]) != 2 || len(c.sends) != 1 {
				t.Fatal("in-flight queue item must remain until accepted")
			}
			boundary := func() {
				sess.State = client.SessionRunning
				a.setActiveSession(sess)
				a.advanceQueue(sess)
				sess.State = client.SessionIdle
				a.setActiveSession(sess)
				a.advanceQueue(sess)
			}
			if earlyBoundary {
				boundary()
			}
			c.sendDone(nil)
			tt.Frame()
			if !earlyBoundary {
				a.advanceQueue(sess)
				if len(c.sends) != 1 {
					t.Fatal("an idle snapshot must not send the next queued item")
				}
				boundary()
			}
			if len(c.sends) != 2 || c.detailCalls != 0 || c.activated != (client.SessionKey{}) {
				t.Fatalf("queue progress must use observed state without activating/loading a session: sends=%d loads=%d active=%v", len(c.sends), c.detailCalls, c.activated)
			}
		})
	}
}

func TestAsyncCreationDoesNotBlockOtherTargets(t *testing.T) {
	c := &deferredComposerClient{Client: client.NewMockClient(client.MockOptions{})}
	a := NewApp(c, Options{})
	previous := a.activeSess.Peek()
	a.createSession(previous.HostID, previous.WorkspaceID, false)
	tt := newUITester(t, a.View, 1100, 800)
	defer tt.Close()
	tt.Frame()
	a.draft.Set("first message")
	snapshot := a.composerDraftSnapshot()
	a.createAndSendMessage(c, previous.HostID, previous.WorkspaceID, previous.Provider, previous.Model, a.draftLocation.Peek(), client.PermAsk, client.SendOptions{}, snapshot.text, snapshot, a.draftGeneration)
	done := c.createDone
	a.selectSession(previous.Key(), false)
	previous.State = client.SessionIdle
	a.setActiveSession(previous)
	if a.creatingDraftSession() {
		t.Fatal("an existing session inherited another draft's creation state")
	}
	a.draft.Set("independent message")
	a.sendMessage()
	if len(c.sends) != 1 {
		t.Fatal("existing session cannot submit during another draft's creation")
	}
	c.sendDone(nil)
	tt.Frame()
	a.createSession(previous.HostID, previous.WorkspaceID, false)
	if a.creatingDraftSession() {
		t.Fatal("a new draft generation inherited an earlier creation state")
	}
	created, err := c.Client.CreateSession(context.Background(), previous.HostID, previous.WorkspaceID, previous.Provider, previous.Model)
	if err != nil {
		t.Fatal(err)
	}
	c.detailCalls = 0
	done(created, nil, nil, nil)
	tt.Frame()
	if a.activeKey.Peek().SessionID != "" || c.detailCalls != 0 {
		t.Fatal("background creation activated a session or performed a synchronous load")
	}
	if len(c.sends) != 2 {
		t.Fatal("background-created session did not submit its original message")
	}
}

func emptyMockClient(t *testing.T) *client.MockClient {
	t.Helper()
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	for _, host := range mock.Hosts() {
		for _, sess := range mock.Sessions(host.ID, "") {
			if sess.State == client.SessionRunning {
				if err := mock.CancelTurn(context.Background(), sess.Key()); err != nil {
					t.Fatal(err)
				}
			}
			if sess.State == client.SessionWaitingApproval {
				_, items, _, err := mock.SessionDetail(sess.Key())
				if err != nil {
					t.Fatal(err)
				}
				for _, item := range items {
					if item.Kind == client.ItemApproval && item.Approval != nil && item.Approval.Decision == client.ApprovalPending {
						if err := mock.ResolveApproval(context.Background(), sess.Key(), item.Approval.ID, false); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
		}
	}
	for _, host := range mock.Hosts() {
		for _, sess := range mock.Sessions(host.ID, "") {
			if err := mock.DeleteSession(context.Background(), sess.Key()); err != nil {
				t.Fatal(err)
			}
		}
	}
	return mock
}

func TestStartupDraftAsyncCreationReplacesDraft(t *testing.T) {
	mock := emptyMockClient(t)
	c := &deferredComposerClient{Client: mock}
	a := NewApp(c, Options{Lang: LangZH})
	if a.activeKey.Peek().SessionID != "" || a.draftWorkspaceID.Peek() == "" {
		t.Fatalf("startup did not enter an explicit project draft: key=%+v workspace=%q", a.activeKey.Peek(), a.draftWorkspaceID.Peek())
	}
	if got, want := a.draftLocation.Peek(), a.defaultLocationForWorkspace(a.activeHost.Peek(), a.draftWorkspaceID.Peek()); got != want {
		t.Fatalf("startup draft location = %+v, want %+v", got, want)
	}

	tt := newUITester(t, a.View, 1180, 760)
	defer tt.Close()
	settleFrames(tt)
	a.draft.Set("启动草稿首条消息")
	a.sendMessage()
	if c.createDone == nil || !a.creatingDraftSession() {
		t.Fatal("startup draft did not start asynchronous creation")
	}
	a.sendMessage()
	if a.creatingSessions == nil || len(a.creatingSessions) != 1 {
		t.Fatalf("duplicate send started another creation: %d", len(a.creatingSessions))
	}
	created, err := mock.CreateSession(context.Background(), a.activeHost.Peek(), a.draftWorkspaceID.Peek(), client.Provider(a.provider.Peek()), a.model.Peek())
	if err != nil {
		t.Fatal(err)
	}
	c.createDone(created, nil, nil, nil)
	settleFrames(tt)
	if a.activeKey.Peek() != created.Key() {
		t.Fatalf("creation did not replace startup draft: got %+v want %+v", a.activeKey.Peek(), created.Key())
	}
	if len(c.sends) != 1 {
		t.Fatalf("created session received %d sends, want 1", len(c.sends))
	}
	c.sendDone(nil)
	settleFrames(tt)
	if a.draft.Peek() != "" {
		t.Fatalf("draft text remained after first send: %q", a.draft.Peek())
	}
}

func TestImplicitStartupDraftAsyncCreationReplacesDraft(t *testing.T) {
	mock := emptyMockClient(t)
	c := &deferredComposerClient{Client: mock}
	a := NewApp(c, Options{Lang: LangZH})
	hostID := a.activeHost.Peek()
	a.draftWorkspaceID.Set("")
	a.draftLocation.Set(client.SessionLocation{})
	workspaceID := mock.Workspaces(hostID)[0].ID

	tt := newUITester(t, a.View, 1180, 760)
	defer tt.Close()
	settleFrames(tt)
	a.draft.Set("隐式启动草稿首条消息")
	a.sendMessage()
	if c.createDone == nil || !a.creatingDraftSession() {
		t.Fatal("implicit startup draft did not start asynchronous creation")
	}
	a.sendMessage()
	if len(a.creatingSessions) != 1 {
		t.Fatalf("duplicate send started another creation: %d", len(a.creatingSessions))
	}
	created, err := mock.CreateSession(context.Background(), hostID, workspaceID, client.Provider(a.provider.Peek()), a.model.Peek())
	if err != nil {
		t.Fatal(err)
	}
	c.createDone(created, nil, nil, nil)
	settleFrames(tt)
	if a.activeKey.Peek() != created.Key() || len(c.sends) != 1 {
		t.Fatalf("implicit creation did not replace draft: key=%+v sends=%d", a.activeKey.Peek(), len(c.sends))
	}
	c.sendDone(nil)
	settleFrames(tt)
	if a.draft.Peek() != "" || len(a.creatingSessions) != 0 {
		t.Fatalf("implicit draft cleanup failed: draft=%q creating=%d", a.draft.Peek(), len(a.creatingSessions))
	}
	a.draft.Set("后续消息")
	a.sendMessage()
	if len(c.sends) != 2 || a.activeKey.Peek() != created.Key() {
		t.Fatalf("second send did not reuse created session: sends=%d key=%+v", len(c.sends), a.activeKey.Peek())
	}
}

func TestHostChangedStartsDraftWithDefaultLocation(t *testing.T) {
	mock := emptyMockClient(t)
	prefs := client.DefaultAppPrefs()
	prefs.DefaultWorkspace = "worktree"
	a := NewApp(&deferredComposerClient{Client: mock}, Options{
		Lang:        LangZH,
		GetAppPrefs: func() client.AppPrefs { return prefs },
	})
	tt := newUITester(t, a.View, 1180, 760)
	defer tt.Close()
	settleFrames(tt)
	host := a.hostByIDPeek(a.activeHost.Peek())
	a.draftWorkspaceID.Set("")
	a.draftLocation.Set(client.SessionLocation{})
	a.visitSettings(settingsSecHosts)
	settingsSection := a.settingsSection.Peek()
	a.applyEvent(client.Event{Kind: client.EventHostChanged, HostID: host.ID, Host: &host})
	settleFrames(tt)
	if a.draftWorkspaceID.Peek() == "" || !a.settingsOpen.Peek() || a.settingsSection.Peek() != settingsSection {
		t.Fatal("host refresh did not initialize the draft workspace")
	}
	if tt.Focused("Message composer") {
		t.Fatal("host refresh focused the composer while settings were open")
	}
	want := a.defaultLocationForWorkspace(host.ID, a.draftWorkspaceID.Peek())
	if a.draftLocation.Peek() != want || !a.draftLocation.Peek().NewWorktree {
		t.Fatalf("host refresh draft location = %+v, want %+v", a.draftLocation.Peek(), want)
	}
}

func TestAsyncSessionCreationMountsLoadedSnapshot(t *testing.T) {
	for _, loadFails := range []bool{false, true} {
		t.Run(map[bool]string{false: "loaded", true: "loading failed"}[loadFails], func(t *testing.T) {
			c := &deferredComposerClient{Client: client.NewMockClient(client.MockOptions{})}
			a := NewApp(c, Options{})
			previous := a.activeSess.Peek()
			a.createSession(previous.HostID, previous.WorkspaceID, false)
			tt := newUITester(t, a.View, 1100, 800)
			defer tt.Close()
			tt.Frame()
			a.draft.Set("first message")
			snapshot := a.composerDraftSnapshot()
			a.createAndSendMessage(c, previous.HostID, previous.WorkspaceID, previous.Provider, previous.Model, a.draftLocation.Peek(), client.PermAsk, client.SendOptions{}, snapshot.text, snapshot, a.draftGeneration)
			if !a.creatingDraftSession() {
				t.Fatal("current draft must show creation in progress")
			}
			a.draft.Set("edited while creating")
			created, err := c.Client.CreateSession(context.Background(), previous.HostID, previous.WorkspaceID, previous.Provider, previous.Model)
			if err != nil {
				t.Fatal(err)
			}
			c.detailCalls = 0
			var loadErr error
			if loadFails {
				loadErr = errors.New("subscribe failed")
			}
			c.createDone(created, nil, nil, loadErr)
			tt.Frame()
			if c.detailCalls != 0 || a.activeKey.Peek() != created.Key() || c.activated != created.Key() {
				t.Fatal("creation completion must mount and activate the loaded snapshot without SessionDetail")
			}
			if a.draft.Peek() != "edited while creating" || len(a.creatingSessions) != 0 {
				t.Fatal("creation completion lost current edits or left a pending target")
			}
			wantSends := 1
			if loadFails {
				wantSends = 0
			}
			if len(c.sends) != wantSends {
				t.Fatalf("sends=%d want=%d", len(c.sends), wantSends)
			}
		})
	}
}

type githubDraftClient struct {
	*deferredComposerClient
	links  chan client.SessionKey
	linked chan error
}

func (c *githubDraftClient) ChangeGitHubLink(_ context.Context, key client.SessionKey, change protocol.LinkChange) error {
	if change.URL != "https://github.com/a/b/pull/290" || change.Remove {
		return errors.New("unexpected link")
	}
	c.links <- key
	return <-c.linked
}

func TestGitHubDraftFirstSend(t *testing.T) {
	c := &githubDraftClient{&deferredComposerClient{Client: client.NewMockClient(client.MockOptions{})}, make(chan client.SessionKey, 1), make(chan error, 1)}
	a := NewApp(c, Options{})
	previous := a.activeSess.Peek()
	tt := newUITester(t, a.View, 1100, 800)
	defer tt.Close()
	settleFrames(tt)
	panel := workspacePanel{App: a, panelTarget: panelTarget{host: previous.HostID, workspace: previous.WorkspaceID, root: "/repo", dir: "/worktree"}}
	const url = "https://github.com/a/b/pull/290"
	count := len(c.Sessions(previous.HostID, previous.WorkspaceID))
	panel.newGitHubDraft(url)
	if c.createDone != nil || len(c.Sessions(previous.HostID, previous.WorkspaceID)) != count || a.draftLocation.Peek().WorktreePath != "/worktree" {
		t.Fatal("opening draft must retain the worktree without creating a session")
	}
	a.draft.Set("")
	a.sendMessage()
	if c.createDone != nil || a.composerDraftSnapshot().githubURL != "" {
		t.Fatal("empty draft submitted")
	}
	a.draft.Set(url + "1")
	if a.composerDraftSnapshot().githubURL != "" {
		t.Fatal("edited PR number retained the old link")
	}
	a.draft.Set(url + " review")
	a.stepSidebar(&a.sidebarBack, &a.sidebarForward)
	a.stepSidebar(&a.sidebarForward, &a.sidebarBack)
	a.sendMessage()
	if c.createDone == nil {
		t.Fatal("first send did not create a session")
	}
	created, err := c.Client.CreateSession(t.Context(), previous.HostID, previous.WorkspaceID, previous.Provider, previous.Model)
	if err != nil {
		t.Fatal(err)
	}
	c.createDone(created, nil, nil, nil)
	tt.Frame()
	select {
	case key := <-c.links:
		if key != created.Key() {
			t.Fatal("linked a different session")
		}
	case <-time.After(time.Second):
		t.Fatal("missing PR link")
	}
	if len(c.sends) != 0 {
		t.Fatal("turn sent before link completed")
	}
	c.linked <- errors.New("temporary link failure")
	waitForUI(t, tt, 2*time.Second, "failed association to settle", func() bool { return !a.compose.isSending(created.Key()) })
	if len(c.sends) != 0 || a.draft.Peek() != url+" review" {
		t.Fatal("failed association lost draft or sent turn")
	}
	a.sendMessage()
	select {
	case key := <-c.links:
		if key != created.Key() {
			t.Fatal("retry changed session")
		}
	case <-time.After(time.Second):
		t.Fatal("retry skipped association")
	}
	close(c.linked)
	waitForUI(t, tt, 2*time.Second, "first send", func() bool { return len(c.sends) > 0 })
	if len(c.sends) != 1 {
		t.Fatal("expected first send after association")
	}
	a.selectSession(previous.Key(), false)
	c.sendDone(nil)
	tt.Frame()
}
