package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
)

// steerClient records steering requests and answers them as told. The prompts it sends out
// are recorded and accepted, so a queued message leaves the queue as a real one would.
type steerClient struct {
	client.Client
	mu        sync.Mutex
	steers    []steerCall
	sends     []string
	refused   error                  // the Engine's reason for not delivering the message
	pending   bool                   // the Engine recorded the message without confirming its delivery
	lost      int                    // how many requests are answered with a lost-answer error first
	unsent    error                  // why a request cannot leave for the Engine, as when the host is offline
	hold      chan struct{}          // when set, the next request waits on it before being answered
	entered   chan struct{}          // closed when that request is in flight
	turnEnded func()                 // runs before the answer, as the turn ending during the request would
	onPending func(item client.Item) // shows the pending item, as the EngineClient does
}

type steerCall struct {
	key                     client.SessionKey
	turnID, text, requestID string
}

func (c *steerClient) SteerTurn(_ context.Context, key client.SessionKey, turnID, text, requestID string) error {
	c.mu.Lock()
	c.steers = append(c.steers, steerCall{key, turnID, text, requestID})
	lost := c.lost > 0
	if lost {
		c.lost--
	}
	refused, pending, unsent := c.refused, c.pending, c.unsent
	hold, entered := c.hold, c.entered
	c.hold, c.entered = nil, nil
	c.mu.Unlock()
	if entered != nil {
		close(entered)
		<-hold
	}
	if c.turnEnded != nil {
		c.turnEnded()
	}
	switch {
	case lost:
		return errors.New("websocket: close 1006 (abnormal closure)")
	case unsent != nil:
		return fmt.Errorf("%w: %w", client.ErrSteerNotSent, unsent)
	case pending:
		c.onPending(client.Item{ID: "pending-" + requestID, SessionID: key.SessionID, TurnID: turnID, Kind: client.ItemSteerMessage, Markdown: text, CreatedAt: time.Now()})
		return client.ErrSteerPending
	case refused != nil:
		return fmt.Errorf("%w: %w", client.ErrSteerUndelivered, refused)
	}
	return nil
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
	c := &steerClient{Client: client.NewMockClient(client.MockOptions{}), refused: errors.New("turn not started")}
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
	c := &steerClient{Client: client.NewMockClient(client.MockOptions{}), refused: errors.New("session has no active turn")}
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

func TestComposerKeepsSteerTheEngineRecordedWithoutConfirming(t *testing.T) {
	// The Engine could not confirm the agent took the message but recorded it: queueing it
	// would send it twice, so it stays in the transcript as the pending item and nothing else.
	c := &steerClient{Client: client.NewMockClient(client.MockOptions{}), pending: true}
	a := NewApp(c, Options{Lang: LangZH})
	sess := steerableSession(a, client.ProviderPi)
	key := sess.Key()
	c.onPending = func(item client.Item) {
		// Client events reach the app on the UI thread, as the subscription posts them.
		a.ctx.Post(func() {
			a.applyEvent(client.Event{Kind: client.EventItemAdded, HostID: key.HostID, SessionID: key.SessionID, ItemID: item.ID, Item: &item})
		})
	}
	tt := newUITester(t, a.View, 1100, 820)
	defer tt.Close()
	settleFrames(tt)

	a.draft.Set("别改测试")
	a.sendMessage()
	waitForUI(t, tt, 2*time.Second, "pending steer", func() bool { return len(a.rows.Peek()) > 0 && tt.HasText(steerUnconfirmedToast[LangZH]) })
	if calls := c.calls(); len(calls) != 1 || calls[0].requestID == "" {
		t.Fatalf("an unconfirmed steer must not be asked for again: %+v", calls)
	}
	settleFrames(tt)
	if q := queueTexts(a, key); len(q) != 0 {
		t.Fatalf("an unconfirmed steer must not queue: %q", q)
	}
	if a.draft.Peek() != "" {
		t.Fatalf("the recorded message must not return to the draft: %q", a.draft.Peek())
	}
	rows := a.rows.Peek()
	if last := rows[len(rows)-1]; last.kind != client.ItemSteerMessage || !tt.HasText("别改测试") {
		t.Fatalf("the pending steer row must render as the user's bubble: %+v %q", last, tt.Texts())
	}
}

func TestComposerAsksAgainForSteerWhoseAnswerWasLost(t *testing.T) {
	// The answer never came back. Asking again under the same request ID replays the
	// Engine's record or delivers the message once, so nothing is queued or restored.
	c := &steerClient{Client: client.NewMockClient(client.MockOptions{}), lost: 1}
	a := NewApp(c, Options{Lang: LangEN})
	sess := steerableSession(a, client.ProviderPi)
	key := sess.Key()
	tt := newUITester(t, a.View, 1100, 820)
	defer tt.Close()
	settleFrames(tt)

	a.draft.Set("keep going")
	a.sendMessage()
	waitForUI(t, tt, 2*time.Second, "retried steer", func() bool { return len(c.calls()) == 2 })
	settleFrames(tt)
	calls := c.calls()
	if calls[0].requestID == "" || calls[1].requestID != calls[0].requestID || calls[1].text != "keep going" {
		t.Fatalf("the retry must repeat the request under its ID: %+v", calls)
	}
	if q := queueTexts(a, key); len(q) != 0 || a.draft.Peek() != "" {
		t.Fatalf("a retried steer must neither queue nor return to the draft: %q %q", q, a.draft.Peek())
	}
	if tt.HasText(steerUnconfirmedToast[LangEN]) || tt.HasText(steerLostToast[LangEN]) {
		t.Fatalf("a steer that went through on retry needs no notice: %q", tt.Texts())
	}
}

func TestComposerPutsSteerBackWhenDeliveryStaysUnknown(t *testing.T) {
	// Neither attempt is answered: whether the agent has the message is unknown, so it is
	// neither queued, which could send it twice, nor dropped: it returns to the composer.
	c := &steerClient{Client: client.NewMockClient(client.MockOptions{}), lost: 2}
	a := NewApp(c, Options{Lang: LangEN})
	sess := steerableSession(a, client.ProviderPi)
	key := sess.Key()
	tt := newUITester(t, a.View, 1100, 820)
	defer tt.Close()
	settleFrames(tt)

	a.draft.Set("keep going")
	a.sendMessage()
	waitForUI(t, tt, 2*time.Second, "steer back in the draft", func() bool { return a.draft.Peek() == "keep going" })
	settleFrames(tt)
	if calls := c.calls(); len(calls) != 2 {
		t.Fatalf("steer attempts = %+v", calls)
	}
	if q := queueTexts(a, key); len(q) != 0 {
		t.Fatalf("an unknown delivery must not queue the message: %q", q)
	}
	if !tt.HasText(steerLostToast[LangEN]) {
		t.Fatalf("the user must learn the message came back: %q", tt.Texts())
	}
}

func TestComposerQueuesSteerOfUnknownDeliveryOverANewDraft(t *testing.T) {
	// The user has started another message by the time both attempts go unanswered: that
	// draft is not overwritten, so the steering message waits for the turn after all.
	c := &steerClient{Client: client.NewMockClient(client.MockOptions{}), lost: 2}
	a := NewApp(c, Options{Lang: LangEN})
	sess := steerableSession(a, client.ProviderPi)
	key := sess.Key()
	tt := newUITester(t, a.View, 1100, 820)
	defer tt.Close()
	settleFrames(tt)
	hold, entered := make(chan struct{}), make(chan struct{})
	c.hold, c.entered = hold, entered
	a.draft.Set("keep going")
	a.sendMessage()
	<-entered
	a.draft.Set("something else")
	close(hold)
	waitForUI(t, tt, 2*time.Second, "queued over the new draft", func() bool { return len(a.compose.queues[key]) == 1 })
	if q := queueTexts(a, key); q[0] != "keep going" || a.draft.Peek() != "something else" {
		t.Fatalf("queue = %q draft = %q", q, a.draft.Peek())
	}
}

// The rise after a send anchors on the last user message, a steering message included: the
// turn started after a steer rises to its prompt whether rows arrive by event or by reload,
// while snapshots of the turn already under way leave the rise pending.
func TestComposerRisesThePromptAfterASteerMessage(t *testing.T) {
	c := &steerClient{Client: client.NewMockClient(client.MockOptions{})}
	a := NewApp(c, Options{Lang: LangZH})
	sess := steerableSession(a, client.ProviderPi)
	key := sess.Key()
	prompt := func(id, turn, text string) client.Item {
		return client.Item{ID: id, TurnID: turn, Kind: client.ItemUserMessage, Markdown: text}
	}
	steer := func(id, turn, text string) client.Item {
		return client.Item{ID: id, TurnID: turn, Kind: client.ItemSteerMessage, Markdown: text}
	}
	first, late := prompt("prompt-1", "turn-running", "first"), steer("steer-1", "turn-running", "steered")
	a.reconcileRows(sess, []client.Item{first, late})
	if got := a.lastUserRowIDPeek(); got != "steer-1" {
		t.Fatalf("last user row = %q, want the steer message", got)
	}
	// A reload sampled before the next prompt was journaled must not rise the older rows,
	// nor one that brings a steering message of that turn recorded after the dispatch.
	a.pendingRiseKey, a.pendingRisePrevUserID = key, a.lastUserRowIDPeek()
	a.reconcileRows(sess, []client.Item{first, late})
	if a.risenPromptID.Peek() != "" || a.pendingRiseKey != key {
		t.Fatalf("a stale reload rose %q and consumed the pending rise", a.risenPromptID.Peek())
	}
	a.reconcileRows(sess, []client.Item{first, late, steer("steer-late", "turn-running", "recorded late")})
	if a.risenPromptID.Peek() != "" || a.pendingRiseKey != key {
		t.Fatalf("a late steer row rose %q and consumed the pending rise", a.risenPromptID.Peek())
	}
	// The next turn's prompt, arriving by event, rises.
	next := prompt("prompt-2", "turn-next", "next")
	a.applyEvent(client.Event{Kind: client.EventItemAdded, HostID: key.HostID, SessionID: key.SessionID, ItemID: next.ID, Item: &next})
	if a.risenPromptID.Peek() != "prompt-2" || a.pendingRiseKey != (client.SessionKey{}) {
		t.Fatalf("risen prompt = %q, want the prompt after the steer", a.risenPromptID.Peek())
	}

	// A later turn loaded from a snapshot rises the same way.
	third := prompt("prompt-3", "turn-third", "third")
	a.pendingRiseKey, a.pendingRisePrevUserID = key, "prompt-2"
	a.reconcileRows(sess, []client.Item{first, late, next, third})
	if a.risenPromptID.Peek() != "prompt-3" || a.pendingRiseKey != (client.SessionKey{}) {
		t.Fatalf("risen prompt = %q, want the prompt the reload brought", a.risenPromptID.Peek())
	}
}

func TestComposerKeepsSteerUnknownWhenTheRetryCannotReachTheEngine(t *testing.T) {
	// The first answer is lost and the Engine cannot be asked again: whether it has the
	// message from the first request stays open, so the message is not queued, which could
	// send it twice, but returns to the composer as any unknown delivery does.
	c := &steerClient{Client: client.NewMockClient(client.MockOptions{}), lost: 1, unsent: client.ErrHostOffline}
	a := NewApp(c, Options{Lang: LangEN})
	sess := steerableSession(a, client.ProviderPi)
	key := sess.Key()
	tt := newUITester(t, a.View, 1100, 820)
	defer tt.Close()
	settleFrames(tt)

	a.draft.Set("keep going")
	a.sendMessage()
	waitForUI(t, tt, 2*time.Second, "steer back in the draft", func() bool { return a.draft.Peek() == "keep going" })
	settleFrames(tt)
	calls := c.calls()
	if len(calls) != 2 || calls[1].requestID != calls[0].requestID {
		t.Fatalf("the retry must repeat the request under its ID: %+v", calls)
	}
	if q := queueTexts(a, key); len(q) != 0 {
		t.Fatalf("an unknown delivery must not queue the message: %q", q)
	}
	if !tt.HasText(steerLostToast[LangEN]) {
		t.Fatalf("the user must learn the message came back: %q", tt.Texts())
	}
}

func TestComposerQueuesSteerOfUnknownDeliveryWithItsOwnSendOptions(t *testing.T) {
	// The user attaches a file while both attempts go unanswered. The steering message
	// waits for the turn with the options it was sent with; the file stays in the composer
	// for the message the user is writing now.
	file := protocol.Attachment{Name: "new.txt", MIME: protocol.FileMIME, Data: []byte("new")}
	for _, typed := range []string{"", "something else"} {
		c := &steerClient{Client: client.NewMockClient(client.MockOptions{}), lost: 2}
		a := NewApp(c, Options{Lang: LangEN})
		sess := steerableSession(a, client.ProviderPi)
		key := sess.Key()
		tt := newUITester(t, a.View, 1100, 820)
		hold, entered := make(chan struct{}), make(chan struct{})
		c.hold, c.entered = hold, entered
		a.draft.Set("keep going")
		a.sendMessage()
		<-entered
		a.compose.files.Set([]protocol.Attachment{file})
		if typed != "" {
			a.draft.Set(typed)
		}
		close(hold)
		waitForUI(t, tt, 2*time.Second, "queued over the new attachment", func() bool { return len(a.compose.queues[key]) == 1 })
		queued := a.compose.queues[key][0]
		if queued.text != "keep going" || len(queued.opts.Attachments) != 0 {
			t.Fatalf("typed %q: the queued message must carry what it was sent with: %+v", typed, queued)
		}
		if files := a.compose.files.Peek(); len(files) != 1 || files[0].Name != "new.txt" || a.draft.Peek() != typed {
			t.Fatalf("typed %q: the user's message must stay in the composer: %+v %q", typed, files, a.draft.Peek())
		}
		tt.Close()
	}
}
