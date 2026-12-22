package ui

import (
	"context"
	"errors"
	"sync/atomic"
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
	creates     int
	detailCalls atomic.Int64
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
	c.creates++
	c.createDone = done
}

func (c *deferredComposerClient) SessionDetail(key client.SessionKey) (client.Session, []client.Item, []client.DiffFile, error) {
	c.detailCalls.Add(1)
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
			selectSessionAndWait(t, tt, a, other.Key(), false)
			var sendErr error
			if scenario == "failed" {
				sendErr = context.DeadlineExceeded
			}
			c.sendDone(sendErr)
			tt.Frame()
			selectSessionAndWait(t, tt, a, key, false)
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
			c.detailCalls.Store(0)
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
			if len(c.sends) != 2 || c.detailCalls.Load() != 0 || c.activated != (client.SessionKey{}) {
				t.Fatalf("queue progress must use observed state without activating/loading a session: sends=%d loads=%d active=%v", len(c.sends), c.detailCalls.Load(), c.activated)
			}
		})
	}
}

// A draft creation in progress blocks only its own draft: an existing session and an
// independent draft on the same target submit, while re-entering the very draft being created
// shows it still creating and refuses a second submission of the same text.
func TestAsyncCreationDoesNotBlockOtherTargets(t *testing.T) {
	c := &deferredComposerClient{Client: client.NewMockClient(client.MockOptions{})}
	a := NewApp(c, Options{})
	previous := a.activeSess.Peek()
	host := previous.HostID
	a.createSession(host, previous.WorkspaceID, false)
	tt := newUITester(t, a.View, 1100, 800)
	defer tt.Close()
	tt.Frame()
	a.draft.Set("first message")
	snapshot := a.composerDraftSnapshot()
	a.createAndSendMessage(c, host, previous.WorkspaceID, previous.Provider, previous.Model, a.draftLocation.Peek(), client.PermAsk, client.SendOptions{}, snapshot.text, snapshot)
	done := c.createDone
	selectSessionAndWait(t, tt, a, previous.Key(), false)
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
	// The generic entry returns to the draft being created, which still shows it creating.
	a.createSession(host, "", false)
	if a.draft.Peek() != "first message" || !a.creatingDraftSession() {
		t.Fatalf("re-entering the draft lost its text or its creation state: text=%q creating=%v", a.draft.Peek(), a.creatingDraftSession())
	}
	a.sendMessage()
	if c.creates != 1 {
		t.Fatalf("the same draft submitted twice: creates=%d", c.creates)
	}
	// /new starts an independent draft on the same target, which submits normally.
	a.runComposerCommand("/new")
	if a.creatingDraftSession() {
		t.Fatal("an independent draft inherited an earlier creation state")
	}
	a.draft.Set("independent draft")
	a.sendMessage()
	if c.creates != 2 {
		t.Fatalf("independent draft cannot submit during another draft's creation: creates=%d", c.creates)
	}
	created, err := c.Client.CreateSession(context.Background(), host, previous.WorkspaceID, previous.Provider, previous.Model)
	if err != nil {
		t.Fatal(err)
	}
	c.detailCalls.Store(0)
	done(created, nil, nil, nil)
	tt.Frame()
	if a.activeKey.Peek().SessionID != "" || c.detailCalls.Load() != 0 {
		t.Fatal("background creation activated a session or performed a synchronous load")
	}
	if a.draft.Peek() != "independent draft" {
		t.Fatalf("the independent draft was taken over by the finished creation: %q", a.draft.Peek())
	}
	if len(c.sends) != 2 {
		t.Fatal("background-created session did not submit its original message")
	}
}

// Pressing the generic entry while the draft is still being created returns to that draft,
// still creating, and a second press of send changes nothing; one session, one message.
func TestAsyncCreationFollowsDraftOnReenter(t *testing.T) {
	c := &deferredComposerClient{Client: client.NewMockClient(client.MockOptions{})}
	a := NewApp(c, Options{Lang: LangZH})
	first := a.activeKey.Peek()
	host := first.HostID
	tt := newUITester(t, a.View, 1100, 800)
	defer tt.Close()
	settleFrames(tt)
	a.createSession(host, "", false)
	a.draft.Set("A")
	a.sendMessage()
	if c.creates != 1 {
		t.Fatalf("creates=%d, want 1", c.creates)
	}
	a.createSession(host, "", false)
	if a.draft.Peek() != "A" || !a.creatingDraftSession() {
		t.Fatalf("re-entering the draft lost its text or its creation state: text=%q creating=%v", a.draft.Peek(), a.creatingDraftSession())
	}
	a.sendMessage()
	if c.creates != 1 {
		t.Fatalf("the same draft submitted twice: creates=%d", c.creates)
	}
	created, err := c.Client.CreateSession(context.Background(), host, a.draftWorkspaceID.Peek(), client.Provider(a.provider.Peek()), a.model.Peek())
	if err != nil {
		t.Fatal(err)
	}
	c.createDone(created, nil, nil, nil)
	tt.Frame()
	if a.activeKey.Peek() != created.Key() {
		t.Fatalf("re-entered draft was not replaced in place by %+v, got %+v", created.Key(), a.activeKey.Peek())
	}
	c.sendDone(nil)
	tt.Frame()
	if a.draft.Peek() != "" || len(c.sends) != 1 || len(a.creatingSessions) != 0 {
		t.Fatalf("after the send: draft=%q sends=%d pending=%d", a.draft.Peek(), len(c.sends), len(a.creatingSessions))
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

// A draft sent while the user moves elsewhere became a session; the host keeps no copy of it.
func TestAsyncCreationDropsDraftLeftBehind(t *testing.T) {
	c := &deferredComposerClient{Client: client.NewMockClient(client.MockOptions{})}
	a := NewApp(c, Options{Lang: LangZH})
	first := a.activeKey.Peek()
	tt := newUITester(t, a.View, 1100, 800)
	defer tt.Close()
	settleFrames(tt)
	host := first.HostID
	a.createSession(host, "", false)
	a.draft.Set("first message")
	a.sendMessage()
	if c.createDone == nil {
		t.Fatal("send did not start creating the session")
	}
	created, err := c.Client.CreateSession(context.Background(), host, a.draftWorkspaceID.Peek(), client.Provider(a.provider.Peek()), a.model.Peek())
	if err != nil {
		t.Fatal(err)
	}
	a.selectSession(first, false)
	c.createDone(created, nil, nil, nil)
	tt.Frame()
	c.sendDone(nil)
	tt.Frame()
	a.createSession(host, "", false)
	if a.draft.Peek() != "" {
		t.Fatalf("draft already sent came back: %q", a.draft.Peek())
	}
}

// Text typed after a send left the draft is the host's draft once that send lands.
func TestAsyncCreationKeepsDraftTypedSinceSend(t *testing.T) {
	c := &deferredComposerClient{Client: client.NewMockClient(client.MockOptions{})}
	a := NewApp(c, Options{Lang: LangZH})
	first := a.activeKey.Peek()
	tt := newUITester(t, a.View, 1100, 800)
	defer tt.Close()
	settleFrames(tt)
	host := first.HostID
	a.createSession(host, "", false)
	a.draft.Set("A")
	a.sendMessage()
	created, err := c.Client.CreateSession(context.Background(), host, a.draftWorkspaceID.Peek(), client.Provider(a.provider.Peek()), a.model.Peek())
	if err != nil {
		t.Fatal(err)
	}
	selectSessionAndWait(t, tt, a, first, false)
	a.createSession(host, "", false)
	a.draft.Set("B")
	a.compose.files.Set([]protocol.Attachment{{Name: "b.txt", MIME: protocol.FileMIME, Data: []byte("b")}})
	a.compose.chats.Set([]chatMention{{key: client.SessionKey{HostID: host, SessionID: "sess-codex-stream"}, token: "@Codex"}})
	selectSessionAndWait(t, tt, a, first, false)
	c.createDone(created, nil, nil, nil)
	tt.Frame()
	c.sendDone(nil)
	tt.Frame()
	a.createSession(host, "", false)
	if files, chats := a.compose.files.Peek(), a.compose.chats.Peek(); a.draft.Peek() != "B" || len(files) != 1 || len(chats) != 1 {
		t.Fatalf("draft typed since the send was lost: text=%q files=%d chats=%d", a.draft.Peek(), len(files), len(chats))
	}
}

// Once a draft left behind became a session, Back leads to that session, not to the text.
func TestAsyncCreationRetiresDraftFromHistory(t *testing.T) {
	c := &deferredComposerClient{Client: client.NewMockClient(client.MockOptions{})}
	a := NewApp(c, Options{Lang: LangZH})
	first := a.activeKey.Peek()
	tt := newUITester(t, a.View, 1100, 800)
	defer tt.Close()
	settleFrames(tt)
	host := first.HostID
	a.createSession(host, "", false)
	a.draft.Set("A")
	a.sendMessage()
	created, err := c.Client.CreateSession(context.Background(), host, a.draftWorkspaceID.Peek(), client.Provider(a.provider.Peek()), a.model.Peek())
	if err != nil {
		t.Fatal(err)
	}
	a.selectSession(first, false)
	c.createDone(created, nil, nil, nil)
	tt.Frame()
	c.sendDone(nil)
	tt.Frame()
	a.stepSidebar(&a.sidebarBack, &a.sidebarForward)
	if a.activeKey.Peek() != created.Key() {
		t.Fatalf("Back after the send opened %+v, want the session %+v the draft became", a.activeKey.Peek(), created.Key())
	}
	if a.draft.Peek() != "" {
		t.Fatalf("sent draft is editable again: %q", a.draft.Peek())
	}
}

type deferredWorktreeClient struct {
	*client.MockClient
	started, release chan struct{}
}

func (c *deferredWorktreeClient) CreateSessionAt(ctx context.Context, host, workspace string, provider client.Provider, model string, _ client.SessionLocation) (client.Session, error) {
	c.started <- struct{}{}
	<-c.release
	return c.MockClient.CreateSession(ctx, host, workspace, provider, model)
}

func (*deferredWorktreeClient) Worktrees(context.Context, string, string) ([]client.Worktree, error) {
	return nil, nil
}

// A new-worktree send reclaims the draft like any other once it becomes a session. Whatever
// was changed while the worktree was created stays in the composer of the session that
// opened; the first message carries only what was submitted.
func TestWorktreeSendRetiresDraftLeftBehind(t *testing.T) {
	type step struct {
		name string
		do   func(a *App)
		// wantText and wantFiles are what the composer shows once the send landed, on the
		// session for an in-place replace and on a fresh draft after leaving.
		left      bool
		wantText  string
		wantFiles int
	}
	for _, tc := range []step{
		{name: "left before creation", do: func(a *App) {}, left: true},
		{name: "edited while creating", do: func(a *App) { a.draft.Set("A, edited") }, wantText: "A, edited"},
		{name: "attachment added while creating", do: func(a *App) {
			a.compose.files.Set([]protocol.Attachment{{Name: "next.txt", MIME: protocol.FileMIME, Data: []byte("next")}})
		}, wantText: "A", wantFiles: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &deferredWorktreeClient{MockClient: client.NewMockClient(client.MockOptions{}), started: make(chan struct{}, 1), release: make(chan struct{})}
			a := NewApp(c, Options{Lang: LangZH})
			first := a.activeKey.Peek()
			tt := newUITester(t, a.View, 1100, 800)
			defer tt.Close()
			settleFrames(tt)
			host := first.HostID
			a.createSession(host, "", false)
			a.draftLocation.Set(client.SessionLocation{NewWorktree: true})
			a.draft.Set("A")
			a.sendMessage()
			<-c.started
			if tc.left {
				selectSessionAndWait(t, tt, a, first, false)
			} else {
				tc.do(a)
			}
			close(c.release)
			waitForUI(t, tt, 2*time.Second, "worktree send to finish", func() bool {
				if a.preparingLocation.Peek() {
					return false
				}
				if !tc.left {
					return a.activeKey.Peek().SessionID != ""
				}
				return true
			})
			settleFrames(tt)
			created := a.activeSess.Peek()
			if tc.left {
				created = client.Session{}
				for _, s := range c.Sessions(host, "") {
					if s.Title == "A" {
						created = s
					}
				}
				if created.ID == "" {
					t.Fatal("sent session not found")
				}
			}
			if _, items, _, err := c.SessionDetail(created.Key()); err != nil {
				t.Fatal(err)
			} else if len(items) == 0 || items[0].Kind != client.ItemUserMessage || items[0].Markdown != "A" || len(items[0].Attachments) != 0 {
				t.Fatalf("first message = %+v, want the submitted text without later attachments", items[0])
			}
			if !tc.left {
				if a.activeKey.Peek() != created.Key() {
					t.Fatalf("draft page became %+v, want the session %+v", a.activeKey.Peek(), created.Key())
				}
				if a.draft.Peek() != tc.wantText || len(a.compose.files.Peek()) != tc.wantFiles {
					t.Fatalf("composer after the send = %q files=%d, want %q files=%d", a.draft.Peek(), len(a.compose.files.Peek()), tc.wantText, tc.wantFiles)
				}
				selectSessionAndWait(t, tt, a, first, false)
			}
			a.createSession(host, "", false)
			if a.draft.Peek() != "" || len(a.compose.files.Peek()) != 0 {
				t.Fatalf("sent draft came back on a new draft: text=%q files=%d", a.draft.Peek(), len(a.compose.files.Peek()))
			}
		})
	}
}

// A worktree creation replaces only the page that sent it. A draft started meanwhile at the
// same target stays on the new-session page with its text and attachments, and comes back
// on re-entry; the first message carries only what the first draft submitted.
func TestWorktreeSendLeavesLaterDraftAtSameTargetAlone(t *testing.T) {
	c := &deferredWorktreeClient{MockClient: client.NewMockClient(client.MockOptions{}), started: make(chan struct{}, 1), release: make(chan struct{})}
	a := NewApp(c, Options{Lang: LangZH})
	first := a.activeKey.Peek()
	tt := newUITester(t, a.View, 1100, 800)
	defer tt.Close()
	settleFrames(tt)
	host := first.HostID
	a.createSession(host, "", false)
	a.draftLocation.Set(client.SessionLocation{NewWorktree: true})
	a.draft.Set("A")
	a.sendMessage()
	<-c.started
	sent := a.historyDraft
	if sent == nil {
		t.Fatal("the sent draft has no navigation object")
	}
	a.runComposerCommand("/new")
	a.draftLocation.Set(client.SessionLocation{NewWorktree: true})
	a.draft.Set("B")
	a.compose.files.Set([]protocol.Attachment{{Name: "next.txt", MIME: protocol.FileMIME, Data: []byte("next")}})
	close(c.release)
	waitForUI(t, tt, time.Second, "worktree send to finish", func() bool { return !a.preparingLocation.Peek() })
	if a.activeKey.Peek().SessionID != "" {
		t.Fatalf("draft B was replaced by A's session %+v", a.activeKey.Peek())
	}
	if a.historyDraft == sent {
		t.Fatal("draft B shares the sent draft's navigation object")
	}
	if files := a.compose.files.Peek(); a.draft.Peek() != "B" || len(files) != 1 {
		t.Fatalf("draft B lost on A's completion: text=%q files=%d", a.draft.Peek(), len(files))
	}
	created := client.Session{}
	for _, s := range c.Sessions(host, "") {
		if s.Title == "A" {
			created = s
		}
	}
	if _, items, _, err := c.SessionDetail(created.Key()); err != nil {
		t.Fatal(err)
	} else if len(items) == 0 || items[0].Markdown != "A" || len(items[0].Attachments) != 0 {
		t.Fatalf("first message = %+v, want A's submitted content", items[0])
	}
	a.selectSession(first, false)
	a.createSession(host, "", false)
	if files := a.compose.files.Peek(); a.draft.Peek() != "B" || len(files) != 1 {
		t.Fatalf("draft B not kept for re-entry: text=%q files=%d", a.draft.Peek(), len(files))
	}
}

// /new from a session leaves that session's attachments and mentions with it; on a draft it
// discards the host's kept draft in full.
func TestNewCommandKeepsSessionCargo(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	first := a.activeKey.Peek()
	files := []protocol.Attachment{{Name: "keep.txt", MIME: protocol.FileMIME, Data: []byte("keep")}}
	chats := []chatMention{{key: client.SessionKey{HostID: first.HostID, SessionID: "sess-codex-stream"}, token: "@Codex"}}
	a.compose.files.Set(files)
	a.compose.chats.Set(chats)
	a.runComposerCommand("/new")
	if a.activeKey.Peek().SessionID != "" {
		t.Fatal("/new did not open a draft")
	}
	a.selectSession(first, false)
	if gotFiles, gotChats := a.compose.files.Peek(), a.compose.chats.Peek(); len(gotFiles) != 1 || len(gotChats) != 1 {
		t.Fatalf("session lost its cargo through /new: files=%d chats=%d", len(gotFiles), len(gotChats))
	}
	a.createSession(first.HostID, "", false)
	a.draft.Set("要丢弃的草稿")
	a.compose.files.Set(files)
	a.runComposerCommand("/new")
	if a.draft.Peek() != "" || len(a.compose.files.Peek()) != 0 {
		t.Fatalf("/new on the draft kept its content: text=%q files=%d", a.draft.Peek(), len(a.compose.files.Peek()))
	}
	a.selectSession(first, false)
	a.createSession(first.HostID, "", false)
	if a.draft.Peek() != "" {
		t.Fatalf("discarded draft came back: %q", a.draft.Peek())
	}
}

// A GitHub draft starts from its link alone and leaves the host's kept draft untouched.
func TestGitHubDraftLeavesKeptDraftAlone(t *testing.T) {
	c := &deferredComposerClient{Client: client.NewMockClient(client.MockOptions{})}
	a := NewApp(c, Options{Lang: LangZH})
	previous := a.activeSess.Peek()
	tt := newUITester(t, a.View, 1100, 800)
	defer tt.Close()
	settleFrames(tt)
	host := previous.HostID
	a.createSession(host, "", false)
	a.draft.Set("原草稿")
	a.compose.files.Set([]protocol.Attachment{{Name: "mine.txt", MIME: protocol.FileMIME, Data: []byte("mine")}})
	selectSessionAndWait(t, tt, a, previous.Key(), false)
	panel := workspacePanel{App: a, panelTarget: panelTarget{host: host, workspace: previous.WorkspaceID, root: "/repo", dir: "/repo"}}
	const url = "https://github.com/a/b/pull/290"
	panel.newGitHubDraft(url)
	if a.draft.Peek() != url || len(a.compose.files.Peek()) != 0 {
		t.Fatalf("GitHub draft carried the kept draft: text=%q files=%d", a.draft.Peek(), len(a.compose.files.Peek()))
	}
	selectSessionAndWait(t, tt, a, previous.Key(), false)
	a.createSession(host, "", false)
	if files := a.compose.files.Peek(); a.draft.Peek() != "原草稿" || len(files) != 1 {
		t.Fatalf("kept draft not protected: text=%q files=%d", a.draft.Peek(), len(files))
	}
}

// A GitHub send retires only the draft it was sent from: a plain draft of the same host with
// the same text keeps its content and its own history; the GitHub draft's entry leads to the
// session it became.
func TestGitHubSendRetiresOnlyItsOwnDraft(t *testing.T) {
	c := &githubDraftClient{&deferredComposerClient{Client: client.NewMockClient(client.MockOptions{})}, make(chan client.SessionKey, 1), make(chan error, 1)}
	a := NewApp(c, Options{Lang: LangZH})
	previous := a.activeSess.Peek()
	tt := newUITester(t, a.View, 1100, 800)
	defer tt.Close()
	settleFrames(tt)
	host := previous.HostID
	const url = "https://github.com/a/b/pull/290"
	a.createSession(host, "", false)
	a.draft.Set(url)
	a.compose.files.Set([]protocol.Attachment{{Name: "plain.txt", MIME: protocol.FileMIME, Data: []byte("plain")}})
	selectSessionAndWait(t, tt, a, previous.Key(), false)
	panel := workspacePanel{App: a, panelTarget: panelTarget{host: host, workspace: previous.WorkspaceID, root: "/repo", dir: "/repo"}}
	panel.newGitHubDraft(url)
	a.sendMessage()
	created, err := c.Client.CreateSession(context.Background(), host, previous.WorkspaceID, client.Provider(a.provider.Peek()), a.model.Peek())
	if err != nil {
		t.Fatal(err)
	}
	selectSessionAndWait(t, tt, a, previous.Key(), false)
	a.createSession(host, "", false)
	if a.draft.Peek() != url || len(a.compose.files.Peek()) != 1 {
		t.Fatalf("plain draft not re-entered: text=%q files=%d", a.draft.Peek(), len(a.compose.files.Peek()))
	}
	c.createDone(created, nil, nil, nil)
	tt.Frame()
	select {
	case key := <-c.links:
		if key != created.Key() {
			t.Fatalf("linked %+v, want %+v", key, created.Key())
		}
	case <-time.After(time.Second):
		t.Fatal("missing PR link")
	}
	close(c.linked)
	waitForUI(t, tt, 2*time.Second, "GitHub send to go out", func() bool { return c.sendDone != nil })
	c.sendDone(nil)
	tt.Frame()
	if files := a.compose.files.Peek(); a.draft.Peek() != url || len(files) != 1 || files[0].Name != "plain.txt" {
		t.Fatalf("GitHub send cleared the plain draft: text=%q files=%d", a.draft.Peek(), len(files))
	}
	a.stepSidebar(&a.sidebarBack, &a.sidebarForward)
	waitForUI(t, tt, 2*time.Second, "Back to previous session", func() bool {
		return a.activeKey.Peek() == previous.Key()
	})
	a.stepSidebar(&a.sidebarBack, &a.sidebarForward)
	waitForUI(t, tt, 2*time.Second, "Back to GitHub session", func() bool {
		return a.activeKey.Peek() == created.Key()
	})
	selectSessionAndWait(t, tt, a, previous.Key(), false)
	a.createSession(host, "", false)
	if files := a.compose.files.Peek(); a.draft.Peek() != url || len(files) != 1 {
		t.Fatalf("plain draft lost after the GitHub send: text=%q files=%d", a.draft.Peek(), len(files))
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
			a.createAndSendMessage(c, previous.HostID, previous.WorkspaceID, previous.Provider, previous.Model, a.draftLocation.Peek(), client.PermAsk, client.SendOptions{}, snapshot.text, snapshot)
			if !a.creatingDraftSession() {
				t.Fatal("current draft must show creation in progress")
			}
			a.draft.Set("edited while creating")
			created, err := c.Client.CreateSession(context.Background(), previous.HostID, previous.WorkspaceID, previous.Provider, previous.Model)
			if err != nil {
				t.Fatal(err)
			}
			c.detailCalls.Store(0)
			var loadErr error
			if loadFails {
				loadErr = errors.New("subscribe failed")
			}
			c.createDone(created, nil, nil, loadErr)
			tt.Frame()
			if c.detailCalls.Load() != 0 || a.activeKey.Peek() != created.Key() || c.activated != created.Key() {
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
	waitForUI(t, tt, 2*time.Second, "step back to previous session", func() bool {
		return a.activeKey.Peek() == previous.Key() && len(a.sidebarForward) > 0
	})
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
	selectSessionAndWait(t, tt, a, previous.Key(), false)
	c.sendDone(nil)
	tt.Frame()
}
