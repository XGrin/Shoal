package ui

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
)

type steerTestClient struct {
	client.Client
	hosts          []client.Host
	sends          []steerSentMsg
	sendDone       func(error)
	steers         []steerSentMsg
	steerDone      func(protocol.TurnSteerResult, error)
	cancels        chan client.SessionKey
	immediateSteer *protocol.TurnSteerResult
}

type steerSentMsg struct {
	key  client.SessionKey
	text string
	opts client.SendOptions
}

func (c *steerTestClient) Hosts() []client.Host {
	return slices.Clone(c.hosts)
}

func (c *steerTestClient) SendMessageAsync(_ context.Context, key client.SessionKey, text string, opts client.SendOptions, done func(error)) {
	c.sends = append(c.sends, steerSentMsg{key: key, text: text, opts: opts})
	c.sendDone = done
}

func (c *steerTestClient) SteerTurnAsync(_ context.Context, key client.SessionKey, text string, opts client.SendOptions, done func(protocol.TurnSteerResult, error)) {
	c.steers = append(c.steers, steerSentMsg{key: key, text: text, opts: opts})
	if c.immediateSteer != nil {
		res := *c.immediateSteer
		done(res, nil)
		return
	}
	c.steerDone = done
}

func (c *steerTestClient) CancelTurn(_ context.Context, key client.SessionKey) error {
	c.cancels <- key
	return nil
}

func newSteerTestHosts(withFeature bool) []client.Host {
	var features []string
	if withFeature {
		features = []string{protocol.FeatureSessionDeleteWorktree, protocol.FeatureTurnSteer}
	} else {
		features = []string{protocol.FeatureSessionDeleteWorktree}
	}
	return []client.Host{{
		ID:        "local-mac",
		Name:      "macOS",
		Kind:      client.HostLocal,
		ConnState: client.ConnConnected,
		Features:  features,
		Providers: []client.ProviderCapability{
			{Provider: client.ProviderCodex, Available: true, Steering: true, Streaming: true, Cancel: true},
			{Provider: client.ProviderPi, Available: true, Steering: true, Streaming: true, Cancel: true},
			{Provider: client.ProviderClaude, Available: true, Steering: false, Streaming: true, Cancel: true},
			{Provider: client.ProviderACP, Available: true, Steering: false, Streaming: true, Cancel: true},
		},
	}}
}

func TestSteerCapabilityGatedDispatchAndCopy(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	c := &steerTestClient{
		Client:  mc,
		hosts:   newSteerTestHosts(true),
		cancels: make(chan client.SessionKey, 4),
	}
	a := NewApp(c, Options{Theme: ThemeLight, Lang: LangEN})
	tt := newUITester(t, a.View, 1100, 820)
	defer tt.Close()
	settleFrames(tt)

	selectSessionAndWait(t, tt, a, client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}, false)

	// Configure a running Codex session (steerable).
	sess := a.activeSess.Peek()
	sess.Provider = client.ProviderCodex
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "turn-codex-1"
	a.setActiveSession(sess)
	key := sess.Key()
	a.updateAppPrefs(func(p *client.AppPrefs) { p.RunningSend = "steer" })
	settleFrames(tt)

	// Placeholder and composer send button tooltip reflect live steering rather than interrupt.
	if got := composerPlaceholderOf(t, tt); got != "Steer active turn · Esc to stop" {
		t.Fatalf("steerable Codex placeholder = %q, want %q", got, "Steer active turn · Esc to stop")
	}
	a.draft.Set("check button tooltip")
	settleFrames(tt)
	if steerBtns := queuedControls(t, tt, "Steer now"); len(steerBtns) != 1 {
		t.Fatalf("expected composer Steer now button in steer mode, got %+v", steerBtns)
	}
	a.draft.Set("")
	settleFrames(tt)

	// Queue two messages in queue mode, then click "Steer now" on the second message.
	a.updateAppPrefs(func(p *client.AppPrefs) { p.RunningSend = "queue" })
	a.draft.Set("first queued")
	a.sendMessage()
	a.draft.Set("second queued")
	a.sendMessage()
	settleFrames(tt)

	buttons := queuedControls(t, tt, "Steer now")
	if len(buttons) != 2 || buttons[0].Disabled || buttons[1].Disabled {
		t.Fatalf("expected 2 enabled Steer now buttons, got %+v", buttons)
	}
	tt.ClickAt(buttons[1].Bounds.Center())
	settleFrames(tt)

	// SteerTurnAsync was invoked without calling CancelTurn.
	if len(c.steers) != 1 || c.steers[0].text != "second queued" {
		t.Fatalf("expected 1 steer call for 'second queued', got %+v", c.steers)
	}
	if len(c.cancels) != 0 {
		t.Fatal("CancelTurn must not be called for steerable Codex session")
	}

	// Concurrent steer on the same session is blocked while in flight.
	buttons = queuedControls(t, tt, "Steer now")
	if !buttons[0].Disabled || !buttons[1].Disabled {
		t.Fatalf("Steer now buttons must be disabled while steer is in flight: %+v", buttons)
	}
	tt.ClickAt(buttons[0].Bounds.Center())
	tt.Frame()
	if len(c.steers) != 1 {
		t.Fatalf("concurrent steer was not blocked: %+v", c.steers)
	}

	// Complete steer with injected -> item removed from queue, first queued remains.
	c.steerDone(protocol.TurnSteerResult{TurnID: sess.ActiveTurnID, Outcome: protocol.SteerOutcomeInjected}, nil)
	settleFrames(tt)
	if q := a.compose.queues[key]; len(q) != 1 || q[0].text != "first queued" {
		t.Fatalf("queue after injected steer = %+v, want only 'first queued'", q)
	}

	// Now test prompt_required fallback: dispatches turn.start with the SAME RequestID.
	buttons = queuedControls(t, tt, "Steer now")
	tt.ClickAt(buttons[0].Bounds.Center())
	settleFrames(tt)
	if len(c.steers) != 2 {
		t.Fatalf("expected second steer call, got %+v", c.steers)
	}
	reqID := c.steers[1].opts.RequestID
	if reqID == "" {
		t.Fatal("steer request must carry a stable RequestID")
	}
	c.steerDone(protocol.TurnSteerResult{Outcome: protocol.SteerOutcomePromptRequired}, nil)
	settleFrames(tt)
	if len(c.sends) != 1 || c.sends[0].text != "first queued" || c.sends[0].opts.RequestID != reqID {
		t.Fatalf("prompt_required fallback = %+v, want turn.start with same request_id %q", c.sends, reqID)
	}
	c.sendDone(nil)
	settleFrames(tt)
	if q := a.compose.queues[key]; len(q) != 0 {
		t.Fatalf("queue after fallback turn.start success = %+v, want empty", q)
	}

	// Switch to Claude Code (Steering == false): shows interrupt copy and falls back to CancelTurn.
	sess.Provider = client.ProviderClaude
	a.setActiveSession(sess)
	a.updateAppPrefs(func(p *client.AppPrefs) { p.RunningSend = "steer" })
	settleFrames(tt)
	if got := composerPlaceholderOf(t, tt); got != "Send now · interrupts turn · Esc to stop" {
		t.Fatalf("non-steerable Claude placeholder = %q, want %q", got, "Send now · interrupts turn · Esc to stop")
	}
	a.updateAppPrefs(func(p *client.AppPrefs) { p.RunningSend = "queue" })
	a.draft.Set("claude interrupt")
	a.sendMessage()
	settleFrames(tt)
	sendNowBtns := queuedControls(t, tt, "Send now")
	tt.ClickAt(sendNowBtns[0].Bounds.Center())
	settleFrames(tt)
	waitForUI(t, tt, time.Second, "claude cancel fallback", func() bool { return len(c.cancels) == 1 })
	<-c.cancels
	if len(c.steers) != 2 {
		t.Fatalf("Claude session must not invoke SteerTurnAsync: %+v", c.steers)
	}
}

func TestSteerFallsBackWhenHostLacksFeature(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	c := &steerTestClient{
		Client:  mc,
		hosts:   newSteerTestHosts(false), // older remote Engine without FeatureTurnSteer
		cancels: make(chan client.SessionKey, 4),
	}
	a := NewApp(c, Options{Theme: ThemeLight, Lang: LangEN})
	tt := newUITester(t, a.View, 1100, 820)
	defer tt.Close()
	settleFrames(tt)

	selectSessionAndWait(t, tt, a, client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}, false)

	sess := a.activeSess.Peek()
	sess.Provider = client.ProviderCodex
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "turn-old-engine"
	a.setActiveSession(sess)
	a.updateAppPrefs(func(p *client.AppPrefs) { p.RunningSend = "steer" })
	settleFrames(tt)

	if got := composerPlaceholderOf(t, tt); got != "Send now · interrupts turn · Esc to stop" {
		t.Fatalf("older host placeholder = %q, want interrupt copy", got)
	}
	a.draft.Set("fallback msg")
	a.sendMessage()
	settleFrames(tt)
	waitForUI(t, tt, time.Second, "older host cancel fallback", func() bool { return len(c.cancels) == 1 })
	<-c.cancels
	if len(c.steers) != 0 {
		t.Fatalf("older host must not invoke SteerTurnAsync: %+v", c.steers)
	}
}

func TestSteerUnavailableFallsBackToCancelAndResend(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	c := &steerTestClient{
		Client:  mc,
		hosts:   newSteerTestHosts(true),
		cancels: make(chan client.SessionKey, 4),
	}
	a := NewApp(c, Options{Theme: ThemeLight, Lang: LangEN})
	tt := newUITester(t, a.View, 1100, 820)
	defer tt.Close()
	settleFrames(tt)

	selectSessionAndWait(t, tt, a, client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}, false)

	sess := a.activeSess.Peek()
	sess.Provider = client.ProviderCodex
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "turn-cold-start"
	a.setActiveSession(sess)
	key := sess.Key()

	// Queue two messages, then steer the second one while the provider is still initializing.
	a.updateAppPrefs(func(p *client.AppPrefs) { p.RunningSend = "queue" })
	a.draft.Set("first queued")
	a.sendMessage()
	a.draft.Set("second queued")
	a.sendMessage()
	settleFrames(tt)

	buttons := queuedControls(t, tt, "Steer now")
	if len(buttons) != 2 {
		t.Fatalf("expected 2 Steer now buttons, got %+v", buttons)
	}
	tt.ClickAt(buttons[1].Bounds.Center())
	settleFrames(tt)
	if len(c.steers) != 1 || c.steers[0].text != "second queued" {
		t.Fatalf("expected 1 steer call for 'second queued', got %+v", c.steers)
	}

	// Engine responds with ErrSteerUnavailable (e.g. subprocess initializing or turn cancelling).
	// UI must fall back to cancel-and-resend: move item to queue head, set queueInterrupting,
	// invoke CancelTurn, and not show an error banner.
	c.steerDone(protocol.TurnSteerResult{}, client.ErrSteerUnavailable)
	settleFrames(tt)

	waitForUI(t, tt, time.Second, "steer unavailable cancel fallback", func() bool { return len(c.cancels) == 1 })
	if gotKey := <-c.cancels; gotKey != key {
		t.Fatalf("CancelTurn called for %+v, want %+v", gotKey, key)
	}
	if got := a.compose.waiting[key]; got != queueInterrupting {
		t.Fatalf("compose.waiting[%+v] = %v, want queueInterrupting", key, got)
	}
	if q := a.compose.queues[key]; len(q) != 2 || q[0].text != "second queued" || q[1].text != "first queued" {
		t.Fatalf("queue after ErrSteerUnavailable fallback = %+v, want ['second queued', 'first queued']", q)
	}
	if gotErr := a.bannerErr.Peek(); gotErr != "" {
		t.Fatalf("unexpected error toast/banner on ErrSteerUnavailable fallback: %q", gotErr)
	}
}
