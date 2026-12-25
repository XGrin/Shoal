package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/engine"
	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/transport"
)

// delegatedChildren is one more than the subagents a client keeps an eye on
// in the background; childTask and childAnswer keep each one's apart.
const delegatedChildren = 9

func (a *App) hasActiveSubagentPeek() bool {
	parent := a.activeKey.Peek()
	children := collectSubagents(parent, a.sessionsByH.Peek()[parent.HostID], a.transcriptIndex.noticeRows, false)
	for _, c := range children {
		if isSubagentActive(c.State) {
			return true
		}
	}
	return false
}

func childTask(i int) string { return fmt.Sprintf("计算 %d 乘 7", i+6) }

func childAnswer(prompt string) string {
	for i := 0; i < delegatedChildren; i++ {
		if strings.Contains(prompt, childTask(i)) {
			return fmt.Sprintf("结果是 %d。", (i+6)*7)
		}
	}
	return "结果是 0。"
}

// sessionTitled finds the conversation's subagent titled title.
func sessionTitled(c *client.EngineClient, parentID, title string) client.Session {
	for _, s := range c.Sessions("local", "") {
		if s.ParentSessionID == parentID && s.Title == title {
			return s
		}
	}
	return client.Session{}
}

// noticeIDs lists the IDs of a conversation's delegation notices as a
// client has them.
func noticeIDs(items []client.Item) []string {
	var ids []string
	for _, it := range items {
		if it.Notice != nil {
			ids = append(ids, it.ID)
		}
	}
	slices.Sort(ids)
	return ids
}

// delegationHarness is an Engine with ad behind a token server, the other
// device's client, and a way for the desktop to connect to the same host.
type delegationHarness struct {
	ctx     context.Context
	ws      client.Workspace
	remote  *client.EngineClient
	connect func() *client.EngineClient
}

func startDelegationHarness(t *testing.T, ad harness.Adapter) *delegationHarness {
	t.Helper()
	eng, err := engine.Open(engine.Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	tok, _ := transport.GenerateToken()
	tokens := transport.NewTokenStore()
	tokens.AddHash("subagent-sync", "subagent-sync", transport.HashToken(tok))
	srv := transport.NewServer(eng, tokens, transport.ServerOptions{LoopbackOnly: true})
	wsURL, err := srv.Start("127.0.0.1:0")
	if err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Close(ctx)
		cancel()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	connect := func() *client.EngineClient {
		c := client.NewEngineClient(client.EngineClientOptions{PageSize: 20, DeltaCoalesce: -1})
		t.Cleanup(func() { _ = c.Close() })
		c.AddHost(client.HostConfig{ID: "local", Name: "Local · Test", Kind: client.HostLocal, URL: wsURL, Token: tok})
		if err := c.ConnectHost(ctx, "local"); err != nil {
			t.Fatalf("ConnectHost: %v", err)
		}
		return c
	}
	remote := connect()
	ws, err := remote.AddWorkspace(ctx, "local", "repo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &delegationHarness{ctx: ctx, ws: ws, remote: remote, connect: connect}
}

// newConversation starts a conversation on the other device's workspace.
func (h *delegationHarness) newConversation(t *testing.T) client.Session {
	t.Helper()
	sess, err := h.remote.CreateSession(h.ctx, "local", h.ws.ID, client.ProviderCodex, "")
	if err != nil {
		t.Fatal(err)
	}
	return sess
}

func (h *delegationHarness) notices(parent client.Session) []string {
	_, items, _, err := h.remote.SessionDetail(parent.Key())
	if err != nil {
		return nil
	}
	return noticeIDs(items)
}

// waitFor holds the test until cond holds, polling the real Engine.
func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// A conversation another device starts delegates to subagents through the
// engine's own delegation tools. The desktop sees them run, then finish,
// and the conversation answer and end, with no subagent left running in its
// panel or its sidebar: whether it was up before they started, opened a
// subagent while it ran, joined the host while they ran, or only came to
// the conversation after it all ended.
func TestDesktopSeesRemoteDelegationFinish(t *testing.T) {
	for _, sc := range []struct {
		name string
		// upFirst has the desktop up and on the conversation before the
		// delegation starts. openWhileRunning opens a subagent's page while
		// it runs. joinMidRun connects the desktop while the subagents run,
		// and elsewhere keeps it on another conversation until it all ended;
		// both come to the conversation only then.
		upFirst, openWhileRunning, joinMidRun, elsewhere bool
	}{
		{name: "up before they started", upFirst: true},
		{name: "subagent opened while running", upFirst: true, openWhileRunning: true},
		{name: "joined while they ran", joinMidRun: true, elsewhere: true},
		{name: "opened after it all ended", elsewhere: true},
	} {
		t.Run(sc.name, func(t *testing.T) {
			testDesktopSeesRemoteDelegationFinish(t, sc.upFirst, sc.openWhileRunning, sc.joinMidRun, sc.elsewhere)
		})
	}
}

func testDesktopSeesRemoteDelegationFinish(t *testing.T, upFirst, openWhileRunning, joinMidRun, elsewhere bool) {
	const (
		ask, task  = "请委派子代理计算", "计算 6 乘 7"
		childReply = "结果是 42。"
		wakeReply  = "子代理算出 42。"
	)
	releaseChild, releaseWake := make(chan struct{}), make(chan struct{})
	var releaseOnce [2]sync.Once
	release := func(i int, ch chan struct{}) { releaseOnce[i].Do(func() { close(ch) }) }
	defer func() {
		release(0, releaseChild)
		release(1, releaseWake)
	}()
	failure := make(chan error, 4)
	started := make(chan struct{}, delegatedChildren)
	ad := &uiFakeAdapter{
		provider: protocol.ProviderCodex,
		onInput: func(ctx context.Context, s *uiFakeSession, input harness.PromptInput) {
			// A subagent's prompt carries the conversation's history and a
			// wake prompt its reports; the first prompt is the user's text alone.
			switch {
			case strings.HasPrefix(input.Text, "Your delegated tasks have returned"):
				select {
				case <-releaseWake:
				case <-ctx.Done():
					return
				}
				s.emit(harness.Event{Kind: harness.EventMessageCompleted, ItemID: "parent-wake-" + input.TurnID, Text: wakeReply})
				s.emit(harness.Event{Kind: harness.EventTurnCompleted})
			case input.Text == ask:
				if s.delegation == nil {
					failure <- errors.New("the conversation's prompt carries no delegation tools")
					return
				}
				// One tool call after another, as an Agent starts them.
				for i := range delegatedChildren {
					args, _ := json.Marshal(map[string]any{"task": childTask(i), "mode": "async"})
					if _, err := s.delegation.Call(ctx, "shoal_subagents_start", args); err != nil {
						failure <- err
						return
					}
				}
				s.emit(harness.Event{Kind: harness.EventMessageCompleted, ItemID: "parent-1", Text: "已交给子代理。"})
				s.emit(harness.Event{Kind: harness.EventTurnCompleted})
			case strings.Contains(input.Text, "乘 7"):
				started <- struct{}{}
				select {
				case <-releaseChild:
				case <-ctx.Done():
					return
				}
				s.emit(harness.Event{Kind: harness.EventMessageCompleted, ItemID: "child-1", Text: childAnswer(input.Text)})
				s.emit(harness.Event{Kind: harness.EventTurnCompleted})
			default:
				failure <- fmt.Errorf("unexpected prompt %q", input.Text)
			}
		},
	}
	h := startDelegationHarness(t, ad)
	parent := h.newConversation(t)
	var other client.Session
	if elsewhere {
		// Another conversation for the desktop to sit on meanwhile.
		var err error
		if other, err = h.remote.CreateSession(h.ctx, "local", h.ws.ID, client.ProviderCodex, ""); err != nil {
			t.Fatal(err)
		}
	}
	if !upFirst {
		if err := h.remote.SendMessage(h.ctx, parent.Key(), ask, client.SendOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if joinMidRun {
		// The desktop joins the host while the subagents run.
		for range delegatedChildren {
			select {
			case <-started:
			case <-h.ctx.Done():
				t.Fatal(h.ctx.Err())
			}
		}
	}

	// The desktop, watching the same host.
	desktop := h.connect()
	app := NewApp(desktop, Options{Lang: LangZH})
	tt := newUITester(t, app.View, 1280, 800)
	defer tt.Close()
	tt.Frame()
	if elsewhere {
		app.selectSession(other.Key(), false)
	}
	if upFirst {
		// On the conversation before the other device asks.
		waitForUI(t, tt, 5*time.Second, "the desktop on the conversation", func() bool { return app.activeKey.Peek() == parent.Key() })
		if err := h.remote.SendMessage(h.ctx, parent.Key(), ask, client.SendOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	// running counts the conversation's subagents a client still sees as
	// running; total, all of them.
	running := func() (parentState client.SessionState, running, total int) {
		list := desktop.Sessions("local", "")
		_, runningByParent := partitionSidebarSessions(list)
		for _, s := range list {
			if s.ID == parent.ID {
				parentState = s.State
			} else if s.ParentSessionID == parent.ID {
				total++
			}
		}
		return parentState, runningByParent[parent.ID], total
	}
	if elsewhere {
		// The whole run happens while the desktop sits on another conversation.
		release(0, releaseChild)
		release(1, releaseWake)
		waitFor(t, 15*time.Second, "the conversation to end", func() bool {
			sess, items, _, err := h.remote.SessionDetail(parent.Key())
			return err == nil && sess.State == client.SessionIdle && slices.ContainsFunc(items, func(it client.Item) bool { return it.Markdown == wakeReply })
		})
		app.selectSession(parent.Key(), false)
	} else {
		// The subagents run: the conversation's delegation block says so, and
		// opened now, the subagent's page follows it in the panel.
		waitForUI(t, tt, 5*time.Second, "the running subagents", func() bool {
			p, r, total := running()
			child := sessionTitled(desktop, parent.ID, task)
			return tt.HasText(fmt.Sprintf("已委派给 %d 个子代理 · %d 个运行中", delegatedChildren, delegatedChildren)) &&
				(p == client.SessionRunning || p == client.SessionWaitingSubagents) && r == delegatedChildren && total == delegatedChildren &&
				child.ID != "" && child.State == client.SessionRunning
		})
		if openWhileRunning {
			if err := tt.Click(task); err != nil {
				t.Fatalf("click subagent: %v\ntexts=%q", err, tt.Texts())
			}
			settlePanelAnim(tt)
			waitForUI(t, tt, 5*time.Second, "the subagent's page in the panel", func() bool {
				return app.inspectorOpen.Peek() && app.hasActiveSubagentPeek()
			})
		}
		// The subagents finish: the block stops counting them, and the
		// conversation wakes on their replies. The client's sessions lead the
		// view, which applies their events a frame later, so the view is
		// waited for too before it is read.
		release(0, releaseChild)
		waitForUI(t, tt, 5*time.Second, "the conversation woken by the replies", func() bool {
			p, r, _ := running()
			return p == client.SessionRunning && r == 0 && !tt.HasText("个运行中") && !app.hasActiveSubagentPeek()
		})
		if tt.HasText("个运行中") || app.hasActiveSubagentPeek() {
			t.Fatalf("a finished subagent still counts as running: texts=%q", tt.Texts())
		}
		release(1, releaseWake)
	}

	// The conversation ends its wake turns: nothing stays in progress, and
	// the subagent's page, opened now, shows its reply.
	waitForUI(t, tt, 5*time.Second, "the conversation's answer", func() bool { return tt.HasText(wakeReply) })
	waitForUI(t, tt, 5*time.Second, "the conversation at rest", func() bool {
		p, r, _ := running()
		return p == client.SessionIdle && r == 0 && !app.hasActiveSubagentPeek()
	})
	child := sessionTitled(desktop, parent.ID, task)
	if child.ID == "" || child.State != client.SessionIdle {
		t.Fatalf("the subagent titled %q: %+v", task, child)
	}
	if !openWhileRunning {
		if err := tt.Click(task); err != nil {
			t.Fatalf("click subagent: %v\ntexts=%q", err, tt.Texts())
		}
	}
	waitForUI(t, tt, 5*time.Second, "the subagent's reply in the panel", func() bool { return tt.HasText(childReply) })
	if tt.HasText("个运行中") || !tt.HasText(fmt.Sprintf("已委派给 %d 个子代理", delegatedChildren)) || tt.HasText("进行中") {
		t.Fatalf("something still in progress after everything finished: texts=%q", tt.Texts())
	}
	select {
	case err := <-failure:
		t.Fatal(err)
	default:
	}
}

// The desktop app comes up while the other device's conversation is
// delegating. NewApp mounts the conversation before the view exists to
// subscribe to the client, so what lands in between must still reach the
// view: every delegation notice is a row, and the block counts them all.
func TestAppComingUpMidDelegationKeepsEveryNotice(t *testing.T) {
	const (
		ask                  = "请委派子代理计算"
		firstBatch, later    = 4, delegatedChildren - 4
		wakeReply, childBase = "子代理算出 42。", "计算 6 乘 7"
	)
	releaseLater, releaseChildren := make(chan struct{}), make(chan struct{})
	var once sync.Once
	start := func(s *uiFakeSession, ctx context.Context, i int) bool {
		args, _ := json.Marshal(map[string]any{"task": childTask(i), "mode": "async"})
		_, err := s.delegation.Call(ctx, "shoal_subagents_start", args)
		return err == nil
	}
	ad := &uiFakeAdapter{
		provider: protocol.ProviderCodex,
		onInput: func(ctx context.Context, s *uiFakeSession, input harness.PromptInput) {
			switch {
			case strings.HasPrefix(input.Text, "Your delegated tasks have returned"):
				s.emit(harness.Event{Kind: harness.EventMessageCompleted, ItemID: "parent-wake-" + input.TurnID, Text: wakeReply})
				s.emit(harness.Event{Kind: harness.EventTurnCompleted})
			case input.Text == ask:
				for i := range firstBatch {
					if !start(s, ctx, i) {
						return
					}
				}
				select {
				case <-releaseLater:
				case <-ctx.Done():
					return
				}
				for i := firstBatch; i < delegatedChildren; i++ {
					if !start(s, ctx, i) {
						return
					}
				}
				s.emit(harness.Event{Kind: harness.EventMessageCompleted, ItemID: "parent-1", Text: "已交给子代理。"})
				s.emit(harness.Event{Kind: harness.EventTurnCompleted})
			case strings.Contains(input.Text, "乘 7"):
				select {
				case <-releaseChildren:
				case <-ctx.Done():
					return
				}
				s.emit(harness.Event{Kind: harness.EventMessageCompleted, ItemID: "child-1", Text: childAnswer(input.Text)})
				s.emit(harness.Event{Kind: harness.EventTurnCompleted})
			}
		},
	}
	h := startDelegationHarness(t, ad)
	parent := h.newConversation(t)
	if err := h.remote.SendMessage(h.ctx, parent.Key(), ask, client.SendOptions{}); err != nil {
		t.Fatal(err)
	}
	// The first notices land before the desktop app exists.
	waitFor(t, 10*time.Second, "the first notices", func() bool { return len(h.notices(parent)) == firstBatch })
	desktop := h.connect()
	app := NewApp(desktop, Options{Lang: LangZH})
	// The rest land while nobody listens: the app has mounted the
	// conversation, and its view has yet to subscribe to the client.
	once.Do(func() { close(releaseLater) })
	waitFor(t, 10*time.Second, "the later notices", func() bool {
		_, items, _, err := desktop.SessionDetail(parent.Key())
		return err == nil && len(noticeIDs(items)) == delegatedChildren
	})
	tt := newUITester(t, app.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	// The subagents finish and the conversation answers.
	close(releaseChildren)
	waitForUI(t, tt, 15*time.Second, "the conversation at rest", func() bool {
		sess, _, _, _ := desktop.SessionDetail(parent.Key())
		_, runningByParent := partitionSidebarSessions(desktop.Sessions("local", ""))
		return sess.State == client.SessionIdle && len(runningByParent) == 0 && !app.hasActiveSubagentPeek()
	})
	_, items, _, err := desktop.SessionDetail(parent.Key())
	if err != nil {
		t.Fatal(err)
	}
	var rows []string
	for _, row := range app.rows.Peek() {
		if row.notice != nil {
			rows = append(rows, row.id)
		}
	}
	slices.Sort(rows)
	if want := noticeIDs(items); !slices.Equal(rows, want) {
		t.Fatalf("notice rows %d of %d: view %v, client %v", len(rows), len(want), rows, want)
	}
	if tt.HasText("个运行中") || !tt.HasText(fmt.Sprintf("已委派给 %d 个子代理", delegatedChildren)) || !tt.HasText(childBase) {
		t.Fatalf("delegation block after everything finished: texts=%q", tt.Texts())
	}
}
