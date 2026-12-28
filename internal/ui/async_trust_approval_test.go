package ui

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
)

type blockingTrustClient struct {
	*client.MockClient
	calls         atomic.Int64
	createCalls   atomic.Int64
	sendCalls     atomic.Int64
	lastCreateMod atomic.Value
	lastSendMod   atomic.Value
	started       chan protocol.ProjectTrustCheckParams
	release       chan struct{}
	result        protocol.ProjectTrustStatus
	err           error
}

func (c *blockingTrustClient) CreateSession(ctx context.Context, hostID, workspaceID string, provider client.Provider, model string) (client.Session, error) {
	c.createCalls.Add(1)
	c.lastCreateMod.Store(model)
	return c.MockClient.CreateSession(ctx, hostID, workspaceID, provider, model)
}

func (c *blockingTrustClient) SendMessage(ctx context.Context, key client.SessionKey, content string, opts client.SendOptions) error {
	c.sendCalls.Add(1)
	c.lastSendMod.Store(opts.Model)
	return c.MockClient.SendMessage(ctx, key, content, opts)
}

func (c *blockingTrustClient) ProjectTrustCheck(_ context.Context, _ string, params protocol.ProjectTrustCheckParams) (protocol.ProjectTrustStatus, error) {
	c.calls.Add(1)
	if c.started != nil {
		c.started <- params
	}
	if c.release != nil {
		<-c.release
	}
	return c.result, c.err
}

type blockingApprovalClient struct {
	*client.MockClient
	calls   atomic.Int64
	started chan string
	release chan struct{}
	err     error
}

func (c *blockingApprovalClient) ResolveApproval(ctx context.Context, key client.SessionKey, approvalID string, approve bool) error {
	c.calls.Add(1)
	if c.started != nil {
		c.started <- approvalID
	}
	if c.release != nil {
		<-c.release
	}
	if c.err != nil {
		return c.err
	}
	return c.MockClient.ResolveApproval(ctx, key, approvalID, approve)
}

func TestAsyncTrustCheckSkippedForNonPiAndEmptyWorkspaceDraft(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	bc := &blockingTrustClient{MockClient: mock}
	a := NewApp(bc, Options{Lang: LangEN})
	tt := newUITester(t, a.View, 1180, 760)
	defer tt.Close()
	settleFrames(tt)

	// 1. Existing non-Pi session skips ProjectTrustCheck completely.
	hostID := a.activeHost.Peek()
	var idleKey client.SessionKey
	for _, s := range a.sessionsByH.Peek()[hostID] {
		if s.State == client.SessionIdle && s.Provider != client.ProviderPi {
			idleKey = s.Key()
			break
		}
	}
	if idleKey.SessionID == "" {
		t.Fatal("expected an idle non-Pi session in mock client")
	}
	selectSessionAndWait(t, tt, a, idleKey, false)

	a.draft.Set("hello claude")
	a.sendMessage()
	waitForUI(t, tt, 2*time.Second, "non-Pi send clears draft", func() bool { return a.draft.Peek() == "" })
	if got := bc.calls.Load(); got != 0 {
		t.Fatalf("non-Pi existing session called ProjectTrustCheck %d times, want 0", got)
	}

	// 2. New draft with non-Pi provider skips ProjectTrustCheck.
	ws := a.workspacesByH.Peek()[hostID][0]
	a.createSession("", "", false)
	settleFrames(tt)
	a.draftWorkspaceID.Set(ws.ID)
	a.provider.Set(string(client.ProviderCodex))
	a.draft.Set("hello codex draft")
	a.sendMessage()
	waitForUI(t, tt, 2*time.Second, "non-Pi draft send", func() bool { return a.activeKey.Peek().SessionID != "" && a.draft.Peek() == "" })
	if got := bc.calls.Load(); got != 0 {
		t.Fatalf("non-Pi draft called ProjectTrustCheck %d times, want 0", got)
	}

	// 3. New Pi draft with NoProject (empty workspace ID) skips ProjectTrustCheck.
	a.createSession("", "", false)
	settleFrames(tt)
	a.draftWorkspaceID.Set("")
	a.draftLocation.Set(client.SessionLocation{NoProject: true})
	a.provider.Set(string(client.ProviderPi))
	a.draft.Set("hello pi no project")
	a.sendMessage()
	waitForUI(t, tt, 2*time.Second, "empty-workspace Pi draft send", func() bool { return a.activeKey.Peek().SessionID != "" && a.draft.Peek() == "" })
	if got := bc.calls.Load(); got != 0 {
		t.Fatalf("empty-workspace Pi draft called ProjectTrustCheck %d times, want 0", got)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}

func TestAsyncTrustCheckBlocksDuplicateSendsAndRemainsResponsive(t *testing.T) {
	for _, required := range []bool{true, false} {
		name := "not required sends"
		if required {
			name = "required opens dock"
		}
		t.Run(name, func(t *testing.T) {
			mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
			hostID := mock.Hosts()[0].ID
			ws := mock.Workspaces(hostID)[0]
			bc := &blockingTrustClient{
				MockClient: mock,
				started:    make(chan protocol.ProjectTrustCheckParams, 2),
				release:    make(chan struct{}),
			}
			if required {
				bc.result = protocol.ProjectTrustStatus{
					Required:  true,
					Workspace: protocol.Workspace{ID: ws.ID, Name: ws.Name, RootPath: ws.RootPath},
					Resources: []string{".pi/mcp.json"},
				}
			}

			a := NewApp(bc, Options{Lang: LangEN})
			tt := newUITester(t, a.View, 1180, 760)
			defer tt.Close()
			settleFrames(tt)

			a.createSession("", "", false)
			settleFrames(tt)
			a.draftWorkspaceID.Set(ws.ID)
			a.provider.Set(string(client.ProviderPi))
			settleFrames(tt)

			if err := tt.Focus("Message composer"); err != nil {
				t.Fatal(err)
			}
			tt.Type("slow host pi prompt")
			tt.Key(0, myui.KeyEnter)
			tt.Frame()

			select {
			case <-bc.started:
			case <-time.After(2 * time.Second):
				t.Fatal("ProjectTrustCheck did not start asynchronously")
			}

			// UI stays responsive (frames advance) and tracks in-flight check.
			if !a.checkingProjectTrustPeek() {
				t.Fatal("expected checkingProjectTrustPeek() to be true while RPC is in flight")
			}
			settleFrames(tt)

			// Duplicate Enter presses and Send button clicks are ignored.
			tt.Key(0, myui.KeyEnter)
			_ = tt.Click(a.strPeek().Send)
			a.sendMessage()
			tt.Frame()
			if got := bc.calls.Load(); got != 1 {
				t.Fatalf("duplicate send triggered %d ProjectTrustCheck calls, want 1", got)
			}

			close(bc.release)
			if required {
				waitForUI(t, tt, 2*time.Second, "trust dock opens", func() bool {
					return !a.checkingProjectTrustPeek() && a.projectTrustAsk.Peek() != (projectTrustAsk{})
				})
				if a.draft.Peek() != "slow host pi prompt" || a.activeKey.Peek().SessionID != "" {
					t.Fatalf("expected draft kept intact while trust dock open: draft=%q key=%+v", a.draft.Peek(), a.activeKey.Peek())
				}
			} else {
				waitForUI(t, tt, 2*time.Second, "message sends after trust check", func() bool {
					return !a.checkingProjectTrustPeek() && a.activeKey.Peek().SessionID != "" && a.draft.Peek() == ""
				})
			}
			if u := tt.Untracked(); len(u) > 0 {
				t.Fatalf("unexpected untracked reads: %v", u)
			}
		})
	}
}

func TestAsyncTrustCheckDropsStaleResultOnNavigationOrDraftEdit(t *testing.T) {
	for _, mode := range []string{"switch session", "edit draft"} {
		t.Run(mode, func(t *testing.T) {
			mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
			hostID := mock.Hosts()[0].ID
			ws := mock.Workspaces(hostID)[0]
			bc := &blockingTrustClient{
				MockClient: mock,
				started:    make(chan protocol.ProjectTrustCheckParams, 2),
				release:    make(chan struct{}),
				result: protocol.ProjectTrustStatus{
					Required:  true,
					Workspace: protocol.Workspace{ID: ws.ID, Name: ws.Name, RootPath: ws.RootPath},
					Resources: []string{".pi/skills"},
				},
			}

			a := NewApp(bc, Options{Lang: LangEN})
			tt := newUITester(t, a.View, 1180, 760)
			defer tt.Close()
			settleFrames(tt)

			otherKey := a.activeKey.Peek()
			a.createSession("", "", false)
			settleFrames(tt)
			a.draftWorkspaceID.Set(ws.ID)
			a.provider.Set(string(client.ProviderPi))
			a.draft.Set("original draft")
			tt.Frame()

			a.sendMessage()
			select {
			case <-bc.started:
			case <-time.After(2 * time.Second):
				t.Fatal("ProjectTrustCheck did not start")
			}

			if mode == "switch session" {
				selectSessionAndWait(t, tt, a, otherKey, false)
			} else {
				a.draft.Set("edited while checking")
				tt.Frame()
			}

			close(bc.release)
			waitForUI(t, tt, 2*time.Second, "in-flight trust check cleared", func() bool {
				return len(a.trustChecks) == 0
			})
			settleFrames(tt)

			if a.projectTrustAsk.Peek() != (projectTrustAsk{}) {
				t.Fatalf("stale trust check opened projectTrustAsk: %+v", a.projectTrustAsk.Peek())
			}
			if mode == "edit draft" && a.draft.Peek() != "edited while checking" {
				t.Fatalf("draft modified unexpectedly: %q", a.draft.Peek())
			}
		})
	}
}

func TestAsyncTrustCheckDropsResultWhenLaneClosed(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	hostID := mock.Hosts()[0].ID
	ws := mock.Workspaces(hostID)[0]
	bc := &blockingTrustClient{
		MockClient: mock,
		started:    make(chan protocol.ProjectTrustCheckParams, 2),
		release:    make(chan struct{}),
		result:     protocol.ProjectTrustStatus{Required: false},
	}

	a := NewApp(bc, Options{Lang: LangEN})
	tt := newUITester(t, a.View, 1180, 760)
	defer tt.Close()
	settleFrames(tt)

	if !a.openSessionInSplit(client.SessionKey{}, client.SplitRow) {
		t.Fatal("openSessionInSplit failed")
	}
	settleFrames(tt)
	paneID := a.splitFocusedID.Peek()
	rt := a.splitPanes[paneID]
	if rt == nil || rt.app == nil || rt.app.lane == nil {
		t.Fatal("expected secondary split pane runtime with conversation lane")
	}

	laneApp := rt.app
	laneApp.draftWorkspaceID.Set(ws.ID)
	laneApp.provider.Set(string(client.ProviderPi))
	laneApp.draft.Set("lane draft prompt")
	tt.Frame()

	laneApp.sendMessage()
	select {
	case <-bc.started:
	case <-time.After(2 * time.Second):
		t.Fatal("ProjectTrustCheck did not start")
	}

	// Closing the split pane sets lane.closed = true without clearing activeKey,
	// historyDraft, draft, or provider on laneApp.
	a.closeSplitPane(paneID)
	settleFrames(tt)
	if !laneApp.lane.closed {
		t.Fatal("expected laneApp.lane.closed to be true after closeSplitPane")
	}

	close(bc.release)
	waitForUI(t, tt, 2*time.Second, "in-flight trust check cleared", func() bool {
		return len(laneApp.trustChecks) == 0
	})
	settleFrames(tt)

	if got := bc.createCalls.Load(); got != 0 {
		t.Fatalf("closed lane created %d sessions, want 0", got)
	}
	if got := bc.sendCalls.Load(); got != 0 {
		t.Fatalf("closed lane sent %d messages, want 0", got)
	}
	if laneApp.projectTrustAsk.Peek() != (projectTrustAsk{}) {
		t.Fatalf("closed lane opened projectTrustAsk: %+v", laneApp.projectTrustAsk.Peek())
	}
	if laneApp.activeKey.Peek().SessionID != "" {
		t.Fatalf("closed lane mounted unexpected session %+v", laneApp.activeKey.Peek())
	}
}

func TestAsyncTrustCheckDraftUsesUpdatedModelAfterInFlightSwitch(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	hostID := mock.Hosts()[0].ID
	ws := mock.Workspaces(hostID)[0]
	bc := &blockingTrustClient{
		MockClient: mock,
		started:    make(chan protocol.ProjectTrustCheckParams, 2),
		release:    make(chan struct{}),
		result:     protocol.ProjectTrustStatus{Required: false},
	}

	a := NewApp(bc, Options{Lang: LangEN})
	tt := newUITester(t, a.View, 1180, 760)
	defer tt.Close()
	settleFrames(tt)

	a.createSession("", "", false)
	settleFrames(tt)
	a.draftWorkspaceID.Set(ws.ID)
	a.provider.Set(string(client.ProviderPi))
	a.model.Set("pi-model-old")
	a.draft.Set("draft with switched model")
	tt.Frame()

	a.sendMessage()
	select {
	case <-bc.started:
	case <-time.After(2 * time.Second):
		t.Fatal("ProjectTrustCheck did not start")
	}

	// Switch model under the same Pi provider while ProjectTrustCheck is in flight.
	a.model.Set("pi-model-new")
	tt.Frame()

	close(bc.release)
	waitForUI(t, tt, 2*time.Second, "draft session created and sent", func() bool {
		return !a.checkingProjectTrustPeek() && a.activeKey.Peek().SessionID != "" && a.draft.Peek() == ""
	})
	settleFrames(tt)

	if got, _ := bc.lastCreateMod.Load().(string); got != "pi-model-new" {
		t.Fatalf("CreateSession model = %q, want %q", got, "pi-model-new")
	}
	if got, _ := bc.lastSendMod.Load().(string); got != "pi-model-new" {
		t.Fatalf("SendMessage opts.Model = %q, want %q", got, "pi-model-new")
	}
}

func TestAsyncApprovalDisablesControlsBlocksDuplicatesAndHandlesErrorAndSuccess(t *testing.T) {
	t.Run("failure re-enables and shows error, retry succeeds and clears banner", func(t *testing.T) {
		mock := client.NewMockClient(client.MockOptions{})
		bc := &blockingApprovalClient{
			MockClient: mock,
			started:    make(chan string, 4),
			release:    make(chan struct{}),
			err:        errors.New("remote timeout"),
		}
		a := NewApp(bc, Options{Lang: LangEN})
		tt := newUITester(t, a.View, 1180, 760)
		defer tt.Close()
		settleFrames(tt)

		row := a.pendingApprovalPeek()
		if row == nil || row.approval == nil {
			t.Fatal("expected initial pending approval in mock client")
		}
		apID := row.approval.ID
		key := a.activeKey.Peek()

		// Unmodified '1' / '2' outside the approval card must NOT trigger approval.
		tt.Key(0, myui.Key1)
		tt.Key(0, myui.Key2)
		settleFrames(tt)
		if got := bc.calls.Load(); got != 0 {
			t.Fatalf("unfocused 1/2 triggered %d ResolveApproval calls, want 0", got)
		}

		// Trigger approval via global keyboard shortcut Cmd+Shift+1.
		tt.Key(myui.Cmd|myui.Shift, myui.Key1)
		tt.Frame()
		select {
		case got := <-bc.started:
			if got != apID {
				t.Fatalf("ResolveApproval called with %q, want %q", got, apID)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("ResolveApproval did not start asynchronously")
		}

		// UI stays responsive and approval controls are disabled while in flight.
		if !a.approvalResolvingPeek(key, apID) {
			t.Fatal("expected approvalResolvingPeek to be true while RPC is pending")
		}
		settleFrames(tt)

		// Repeat key presses and button clicks must be ignored while in flight.
		if a.approveAction(true) || a.approveAction(false) {
			t.Fatal("expected repeat approveAction calls to be ignored while pending")
		}
		tt.Key(myui.Cmd|myui.Shift, myui.Key1)
		tt.Key(myui.Cmd|myui.Shift, myui.Key2)
		_ = tt.Click(a.strPeek().ApproveYes)
		_ = tt.Click(a.strPeek().ApproveNo)
		tt.Frame()
		if got := bc.calls.Load(); got != 1 {
			t.Fatalf("duplicate approval actions triggered %d RPC calls, want 1", got)
		}

		// Release failed RPC: controls re-enable and error banner appears.
		close(bc.release)
		waitForUI(t, tt, 2*time.Second, "failed approval settles", func() bool {
			return !a.approvalResolvingPeek(key, apID) && a.bannerErr.Peek() != ""
		})
		settleFrames(tt)

		// Now retry with a succeeding RPC using card-local '1' when focused on approvalDock.
		bc.err = nil
		bc.release = make(chan struct{})
		if err := tt.Focus(a.strPeek().ApproveYes); err != nil {
			t.Fatalf("focus ApproveYes: %v", err)
		}
		settleFrames(tt)
		tt.Key(0, myui.Key1)
		tt.Frame()
		select {
		case <-bc.started:
		case <-time.After(2 * time.Second):
			t.Fatal("retry ResolveApproval did not start")
		}
		close(bc.release)
		waitForUI(t, tt, 2*time.Second, "successful approval clears banner", func() bool {
			return !a.approvalResolvingPeek(key, apID) && a.bannerErr.Peek() == ""
		})
		if u := tt.Untracked(); len(u) > 0 {
			t.Fatalf("unexpected untracked reads: %v", u)
		}
	})

	t.Run("switching session before approval fails drops stale banner update", func(t *testing.T) {
		mock := client.NewMockClient(client.MockOptions{})
		bc := &blockingApprovalClient{
			MockClient: mock,
			started:    make(chan string, 2),
			release:    make(chan struct{}),
			err:        errors.New("late failure"),
		}
		a := NewApp(bc, Options{Lang: LangEN})
		tt := newUITester(t, a.View, 1180, 760)
		defer tt.Close()
		settleFrames(tt)

		row := a.pendingApprovalPeek()
		if row == nil || row.approval == nil {
			t.Fatal("expected initial pending approval")
		}
		apID := row.approval.ID
		origKey := a.activeKey.Peek()

		a.resolveApproval(apID, true)
		select {
		case <-bc.started:
		case <-time.After(2 * time.Second):
			t.Fatal("ResolveApproval did not start")
		}

		// Switch to another session before the RPC finishes.
		var otherKey client.SessionKey
		for _, s := range a.sessionsByH.Peek()[origKey.HostID] {
			if s.Key() != origKey {
				otherKey = s.Key()
				break
			}
		}
		if otherKey.SessionID == "" {
			t.Fatal("expected another session in mock client")
		}
		selectSessionAndWait(t, tt, a, otherKey, false)

		close(bc.release)
		waitForUI(t, tt, 2*time.Second, "in-flight approval cleared", func() bool {
			return !a.approvalResolvingPeek(origKey, apID)
		})
		settleFrames(tt)

		if got := a.bannerErr.Peek(); got != "" {
			t.Fatalf("stale approval failure leaked bannerErr %q into switched session", got)
		}
	})
}

func TestHeadlessTrustAndApprovalRunSynchronously(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	a := NewApp(mock, Options{Lang: LangEN})
	if a.ctx != nil {
		t.Fatal("expected headless app to have nil ctx")
	}

	// Headless approval resolves synchronously.
	row := a.pendingApprovalPeek()
	if row == nil || row.approval == nil {
		t.Fatal("expected pending approval")
	}
	a.bannerErr.Set("stale error")
	a.resolveApproval(row.approval.ID, true)
	if a.approvalResolvingPeek(a.activeKey.Peek(), row.approval.ID) {
		t.Fatal("expected headless resolveApproval to finish synchronously")
	}
	if a.bannerErr.Peek() != "" {
		t.Fatalf("expected headless resolveApproval to clear bannerErr, got %q", a.bannerErr.Peek())
	}

	// Headless Pi trust check runs synchronously.
	hostID := a.activeHost.Peek()
	ws := a.workspacesByH.Peek()[hostID][0]
	bc := &blockingTrustClient{
		MockClient: mock,
		result: protocol.ProjectTrustStatus{
			Required:  true,
			Workspace: protocol.Workspace{ID: ws.ID, Name: ws.Name, RootPath: ws.RootPath},
			Resources: []string{".pi/mcp.json"},
		},
	}
	a2 := NewApp(bc, Options{Lang: LangEN})
	a2.createSession("", "", false)
	a2.draftWorkspaceID.Set(ws.ID)
	a2.provider.Set(string(client.ProviderPi))
	a2.draft.Set("headless pi")
	a2.sendMessage()
	if bc.calls.Load() != 1 {
		t.Fatalf("expected 1 synchronous ProjectTrustCheck call, got %d", bc.calls.Load())
	}
	if a2.projectTrustAsk.Peek() == (projectTrustAsk{}) {
		t.Fatal("expected headless askProjectTrust to set projectTrustAsk synchronously")
	}
	if len(a2.trustChecks) != 0 {
		t.Fatalf("expected trustChecks to be empty after headless call, got %d", len(a2.trustChecks))
	}
}

func TestScopedApprovalNoteAndSelection(t *testing.T) {
	for _, sendNote := range []bool{false, true} {
		app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
		tt := newUITester(t, app.View, 1180, 820)
		row := app.pendingApprovalPeek()
		settleFrames(tt)
		choose, confirm, want := "本会话始终允许", "确认本会话始终允许", "本会话已始终允许"
		if sendNote {
			choose, confirm, want = "+ 附带说明", "确认拒绝并发送说明", "说明已发送"
		}
		if err := tt.Click(choose); err != nil {
			t.Fatal(err)
		}
		settleFrames(tt)
		if sendNote {
			if err := tt.Focus("附带说明"); err != nil {
				t.Fatal(err)
			}
			tt.Type("先检查差异")
			settleFrames(tt)
		}
		if app.pendingApprovalPeek() != row {
			t.Fatal("selection committed before confirmation")
		}
		if err := tt.Click(confirm); err != nil {
			t.Fatal(err)
		}
		waitForUI(t, tt, 2*time.Second, want, func() bool {
			if app.pendingApprovalPeek() != nil {
				return false
			}
			v := row.approvalDetail.Peek()
			if sendNote {
				return v.Note == "先检查差异" && v.Delivery == "sent"
			}
			return v.Scope == protocol.ScopeSession
		})
		if u := tt.Untracked(); len(u) > 0 {
			t.Errorf("untracked reads: %v", u)
		}
		tt.Close()
	}
}

func TestApprovalFormSurvivesQueueAndFailure(t *testing.T) {
	bc := &blockingApprovalClient{MockClient: client.NewMockClient(client.MockOptions{}), err: errors.New("remote timeout")}
	a := NewApp(bc, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1180, 900)
	defer tt.Close()
	settleFrames(tt)
	row := a.pendingApprovalPeek()
	for _, label := range []string{"涉及的内容", "+ 附带说明"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		settleFrames(tt)
	}
	next := *row.approval
	next.ID = "second"
	second := newTranscriptRow(client.Item{ID: "item-second", TurnID: row.turnID, Kind: client.ItemApproval, Approval: &next})
	a.setTranscriptRows(append(slices.Clone(a.rows.Peek()), second))
	settleFrames(tt)
	check := func() {
		t.Helper()
		details, ok := tt.AccessByRole(myui.RoleButton, "涉及的内容")
		if !ok || !details.Expanded || !tt.HasText("附带说明") || !tt.HasText("确认拒绝") {
			t.Fatal("approval form reset")
		}
	}
	if !tt.HasText("还有 1 项") {
		t.Fatal("queue count missing")
	}
	check()
	second.decision.Set(client.ApprovalDenied)
	settleFrames(tt)
	if tt.HasText("还有 1 项") {
		t.Fatal("stale queue count")
	}
	row.approvalNote.Set(" \t　")
	if !a.approveAction(false) {
		t.Fatal("shortcut ignored")
	}
	waitForUI(t, tt, 2*time.Second, "denial failed", func() bool { return bc.calls.Load() == 1 && a.bannerErr.Peek() != "" })
	settleFrames(tt)
	check()
}
