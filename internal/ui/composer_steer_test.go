package ui

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
)

// steerClient records steering requests and answers them with err. The prompts it sends
// out are recorded and accepted, so a queued message leaves the queue as a real one would.
type steerClient struct {
	client.Client
	mu        sync.Mutex
	steers    []steerCall
	sends     []string
	err       error
	turnEnded func() // runs before err is returned, as the turn ending during the request would
}

type steerCall struct {
	key          client.SessionKey
	turnID, text string
}

func (c *steerClient) SteerTurn(_ context.Context, key client.SessionKey, turnID, text string) error {
	c.mu.Lock()
	c.steers = append(c.steers, steerCall{key, turnID, text})
	c.mu.Unlock()
	if c.turnEnded != nil {
		c.turnEnded()
	}
	return c.err
}

func (c *steerClient) SendMessage(_ context.Context, _ client.SessionKey, text string, _ client.SendOptions) error {
	c.mu.Lock()
	c.sends = append(c.sends, text)
	c.mu.Unlock()
	return nil
}

func (c *steerClient) SendMessageAsync(ctx context.Context, key client.SessionKey, text string, opts client.SendOptions, done func(error)) {
	done(c.SendMessage(ctx, key, text, opts))
}

func (c *steerClient) prompts() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.sends...)
}

func (c *steerClient) calls() []steerCall {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]steerCall(nil), c.steers...)
}

func steerableSession(a *App, provider client.Provider) client.Session {
	sess := a.activeSess.Peek()
	sess.Provider = provider
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "turn-running"
	a.setActiveSession(sess)
	return sess
}

func queueTexts(a *App, key client.SessionKey) []string {
	var out []string
	for _, m := range a.compose.queues[key] {
		out = append(out, m.text)
	}
	return out
}

func TestComposerSteersRunningTurnOfCapableAgent(t *testing.T) {
	c := &steerClient{Client: client.NewMockClient(client.MockOptions{})}
	a := NewApp(c, Options{Lang: LangZH})
	sess := steerableSession(a, client.ProviderPi)
	key := sess.Key()
	tt := newUITester(t, a.View, 1100, 820)
	defer tt.Close()
	settleFrames(tt)

	a.draft.Set("别改测试，只改实现")
	settleFrames(tt)
	if !tt.HasText("引导当前回合") || tt.HasText("加入队列") {
		t.Fatalf("the running composer must offer steering for a capable agent: %q", tt.Texts())
	}
	a.sendMessage()
	waitForUI(t, tt, 2*time.Second, "steer request", func() bool { return len(c.calls()) == 1 })
	if calls := c.calls(); calls[0].key != key || calls[0].turnID != "turn-running" || calls[0].text != "别改测试，只改实现" {
		t.Fatalf("steer = %+v", calls)
	}
	settleFrames(tt)
	if q := queueTexts(a, key); len(q) != 0 {
		t.Fatalf("a steered message must not queue: %q", q)
	}
	if a.draft.Peek() != "" || len(a.compose.files.Peek()) != 0 {
		t.Fatalf("draft stayed after steering: %q", a.draft.Peek())
	}
	if tt.HasText(queuedAfterTurnToast[LangZH]) || tt.HasText(steerUnsupportedToast[LangZH]) {
		t.Fatal("a delivered steer needs no queue notice")
	}

	// The Engine journals the message where the turn received it; it renders as the user's bubble.
	item := client.Item{ID: "steer-1", SessionID: key.SessionID, TurnID: "turn-running", Kind: client.ItemSteerMessage, Markdown: "别改测试，只改实现"}
	a.applyEvent(client.Event{Kind: client.EventItemAdded, HostID: key.HostID, SessionID: key.SessionID, ItemID: item.ID, Item: &item})
	settleFrames(tt)
	rows := a.rows.Peek()
	if last := rows[len(rows)-1]; last.id != "steer-1" || last.kind != client.ItemSteerMessage || last.expanded == nil {
		t.Fatalf("steer row = %+v", last)
	}
	if !tt.HasText("别改测试，只改实现") {
		t.Fatalf("the steering message is not rendered as a user message: %q", tt.Texts())
	}
	// A second message goes the same way while the turn keeps running.
	a.draft.Set("继续")
	a.sendMessage()
	waitForUI(t, tt, 2*time.Second, "second steer", func() bool { return len(c.calls()) == 2 })
}

func TestComposerQueuesWhenAgentCannotSteer(t *testing.T) {
	c := &steerClient{Client: client.NewMockClient(client.MockOptions{})}
	a := NewApp(c, Options{Lang: LangZH})
	sess := steerableSession(a, client.ProviderClaude)
	key := sess.Key()
	tt := newUITester(t, a.View, 1100, 820)
	defer tt.Close()
	settleFrames(tt)

	a.draft.Set("别改测试")
	settleFrames(tt)
	if !tt.HasText("加入队列") || tt.HasText("引导当前回合") {
		t.Fatalf("the running composer must offer queueing for an agent without steer: %q", tt.Texts())
	}
	a.sendMessage()
	settleFrames(tt)
	if calls := c.calls(); len(calls) != 0 {
		t.Fatalf("an agent without steer was asked to steer: %+v", calls)
	}
	if q := queueTexts(a, key); len(q) != 1 || q[0] != "别改测试" {
		t.Fatalf("queue = %q", q)
	}
	if a.draft.Peek() != "" {
		t.Fatalf("draft stayed: %q", a.draft.Peek())
	}
	if !tt.HasText(steerUnsupportedToast[LangZH]) {
		t.Fatalf("the queue notice must say the message was queued: %q", tt.Texts())
	}
	if a.compose.waiting[key] != queueAfterTurn {
		t.Fatal("the queued message must follow the turn")
	}
}

func TestComposerQueuesSendsATurnCannotTake(t *testing.T) {
	c := &steerClient{Client: client.NewMockClient(client.MockOptions{})}
	a := NewApp(c, Options{Lang: LangEN})
	sess := steerableSession(a, client.ProviderPi)
	key := sess.Key()
	notice := func(t *testing.T) {
		t.Helper()
		if a.compose.waiting[key] != queueAfterTurn {
			t.Fatal("the queued message must follow the turn")
		}
		a.compose.setQueue(key, nil)
		a.compose.setWaiting(key, queueHeld)
	}

	// Attachments need a turn of their own.
	a.compose.files.Set([]protocol.Attachment{{Name: "a.txt", MIME: protocol.FileMIME, Data: []byte("a")}})
	a.draft.Set("with a file")
	a.sendMessage()
	if q := queueTexts(a, key); len(q) != 1 || len(a.compose.queues[key][0].opts.Attachments) != 1 || len(a.compose.files.Peek()) != 0 {
		t.Fatalf("attachment send = %+v", a.compose.queues[key])
	}
	notice(t)

	// A "Send now" cancel on its way ends the turn the message would be steered into.
	a.compose.setWaiting(key, queueInterrupting)
	a.draft.Set("after the cancel")
	a.sendMessage()
	if q := queueTexts(a, key); len(q) != 1 || q[0] != "after the cancel" || a.compose.waiting[key] != queueInterrupting {
		t.Fatalf("send during a cancel = %q waiting=%d", q, a.compose.waiting[key])
	}
	if calls := c.calls(); len(c.calls()) != 0 {
		t.Fatalf("steer = %+v", calls)
	}
}

func TestComposerQueuesMessageTheTurnDidNotTake(t *testing.T) {
	c := &steerClient{Client: client.NewMockClient(client.MockOptions{}), err: errors.New("turn not started")}
	a := NewApp(c, Options{Lang: LangZH})
	sess := steerableSession(a, client.ProviderPi)
	key := sess.Key()
	// A mentioned conversation travels as its link, as it does for a prompt.
	token := a.compose.mention(client.SessionKey{HostID: key.HostID, SessionID: "source"}, "设计讨论")
	tt := newUITester(t, a.View, 1100, 820)
	defer tt.Close()
	settleFrames(tt)

	a.draft.Set(token + " 别改测试")
	a.sendMessage()
	waitForUI(t, tt, 2*time.Second, "steer attempt", func() bool { return len(c.calls()) == 1 })
	if calls := c.calls(); !strings.Contains(calls[0].text, "(shoal-chat:source) 别改测试") {
		t.Fatalf("steer text = %q", calls[0].text)
	}
	waitForUI(t, tt, 2*time.Second, "fallback queue", func() bool { return len(a.compose.queues[key]) == 1 })
	if q := a.compose.queues[key]; q[0].text != token+" 别改测试" || len(q[0].chats) != 1 {
		t.Fatalf("the original message must be queued as typed: %+v", q[0])
	}
	if !tt.HasText(queuedAfterTurnToast[LangZH]) {
		t.Fatalf("the queue notice must say the message was queued: %q", tt.Texts())
	}

	// The turn ends: the queued message goes out as the next prompt, mention prepared as for any prompt.
	sess.State = client.SessionIdle
	a.applyEvent(client.Event{Kind: client.EventSessionUpdated, HostID: key.HostID, SessionID: key.SessionID, Session: &sess})
	waitForUI(t, tt, 3*time.Second, "queued message sent", func() bool { return len(a.compose.queues[key]) == 0 })
	if calls := c.calls(); len(calls) != 1 {
		t.Fatalf("the queued message must go out as a turn, not another steer: %+v", calls)
	}
	if prompts := c.prompts(); len(prompts) != 1 || !strings.Contains(prompts[0], "(shoal-chat:source) 别改测试") {
		t.Fatalf("queued message went out as %q", prompts)
	}
}

func TestComposerSendsUnsteeredMessageOnceTheTurnIsOver(t *testing.T) {
	// The turn ends while the steer is on its way: the refused message starts the next turn at once.
	c := &steerClient{Client: client.NewMockClient(client.MockOptions{}), err: errors.New("session has no active turn")}
	a := NewApp(c, Options{Lang: LangZH})
	sess := steerableSession(a, client.ProviderPi)
	key := sess.Key()
	ended := sess
	ended.State = client.SessionIdle
	c.turnEnded = func() { a.setActiveSession(ended) }
	a.draft.Set("别改测试")
	a.sendMessage()
	if calls := c.calls(); len(calls) != 1 {
		t.Fatalf("steer = %+v", calls)
	}
	if q := queueTexts(a, key); len(q) != 0 {
		t.Fatalf("queue = %q, want the message sent as the next turn", q)
	}
	if prompts := c.prompts(); len(prompts) != 1 || prompts[0] != "别改测试" {
		t.Fatalf("prompts = %q", prompts)
	}
}
