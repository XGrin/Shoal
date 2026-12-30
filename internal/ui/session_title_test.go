package ui

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
)

type titleRegenStubClient struct {
	*client.MockClient
	mu    sync.Mutex
	calls int
	fn    func(ctx context.Context, key client.SessionKey) (protocol.SessionRegenerateTitleResult, error)
}

func (c *titleRegenStubClient) RegenerateSessionTitle(ctx context.Context, key client.SessionKey) (protocol.SessionRegenerateTitleResult, error) {
	c.mu.Lock()
	c.calls++
	fn := c.fn
	c.mu.Unlock()
	if fn != nil {
		return fn(ctx, key)
	}
	return c.MockClient.RegenerateSessionTitle(ctx, key)
}

func (c *titleRegenStubClient) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func findPickerAction(actions []pickerAction, label string) (pickerAction, int, bool) {
	for i, act := range actions {
		if act.label == label {
			return act, i, true
		}
	}
	return pickerAction{}, -1, false
}

func TestSessionActionsRegenerateTitleStates(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	a := NewApp(mc, Options{})
	tt := myui.NewTester(a.View, 1200, 800)
	defer tt.Close()
	settleFrames(tt)

	orig := selectIdleTopSession(t, a, tt)
	if !orig.HasMessages {
		t.Fatal("expected seeded mock session to have HasMessages=true")
	}

	// 1. Idle top-level session with messages: enabled, icSparkles, first in sessionActions (right after Rename).
	zhActions := a.sessionActions(orig, false, false, LangZH)
	act, idx, ok := findPickerAction(zhActions, sideRegenerateTitle[LangZH])
	if !ok {
		t.Fatalf("expected %q in sessionActions", sideRegenerateTitle[LangZH])
	}
	if idx != 0 || act.icon != icSparkles || act.disabled {
		t.Fatalf("unexpected regenerate action: idx=%d iconMatch=%v disabled=%v", idx, act.icon == icSparkles, act.disabled)
	}
	if sidebarIcons[icSparkles] == nil {
		t.Fatal("expected icSparkles registered in sidebarIcons for native desktop context menu")
	}
	enActions := a.sessionActions(orig, false, false, LangEN)
	if _, _, ok := findPickerAction(enActions, sideRegenerateTitle[LangEN]); !ok {
		t.Fatalf("expected English label %q in sessionActions", sideRegenerateTitle[LangEN])
	}

	// 2. Empty session (no messages) -> disabled.
	emptySess := orig
	emptySess.HasMessages = false
	emptyAct, _, ok := findPickerAction(a.sessionActions(emptySess, false, false, LangZH), sideRegenerateTitle[LangZH])
	if !ok || !emptyAct.disabled {
		t.Fatalf("expected regenerate title disabled for empty session: ok=%v disabled=%v", ok, emptyAct.disabled)
	}

	// 3. Busy / streaming session -> disabled.
	busyAct, _, ok := findPickerAction(a.sessionActions(orig, true, false, LangZH), sideRegenerateTitle[LangZH])
	if !ok || !busyAct.disabled {
		t.Fatalf("expected regenerate title disabled when busy: ok=%v disabled=%v", ok, busyAct.disabled)
	}

	// 4. Deleting session -> disabled.
	a.deletingSignal.Set(map[client.SessionKey]struct{}{orig.Key(): {}})
	delAct, _, ok := findPickerAction(a.sessionActions(orig, false, false, LangZH), sideRegenerateTitle[LangZH])
	a.deletingSignal.Set(map[client.SessionKey]struct{}{})
	if !ok || !delAct.disabled {
		t.Fatalf("expected regenerate title disabled when deleting: ok=%v disabled=%v", ok, delAct.disabled)
	}

	// 5. Regenerating in flight -> label changes and disabled.
	a.setSessionRegeneratingTitle(orig.Key(), true)
	inflightAct, _, ok := findPickerAction(a.sessionActions(orig, false, false, LangZH), sideRegeneratingTitle[LangZH])
	a.setSessionRegeneratingTitle(orig.Key(), false)
	if !ok || !inflightAct.disabled {
		t.Fatalf("expected regenerating label disabled in flight: ok=%v disabled=%v", ok, inflightAct.disabled)
	}

	// 6. Offline host -> disabled.
	if err := mc.SetHostConnState(orig.HostID, client.ConnOffline, "offline"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 2*time.Second, "host offline reflected", func() bool {
		return a.hostByIDPeek(orig.HostID).ConnState == client.ConnOffline
	})
	offAct, _, ok := findPickerAction(a.sessionActions(orig, false, false, LangZH), sideRegenerateTitle[LangZH])
	if !ok || !offAct.disabled {
		t.Fatalf("expected regenerate title disabled when host offline: ok=%v disabled=%v", ok, offAct.disabled)
	}
	_ = mc.SetHostConnState(orig.HostID, client.ConnConnected, "")
	waitForUI(t, tt, 2*time.Second, "host reconnected", func() bool {
		return a.hostByIDPeek(orig.HostID).ConnState == client.ConnConnected
	})

	// 7. Subagent session -> hidden.
	subSess := orig
	subSess.ParentSessionID = "parent-1"
	if _, _, ok := findPickerAction(a.sessionActions(subSess, false, false, LangZH), sideRegenerateTitle[LangZH]); ok {
		t.Fatal("subagent session should hide regenerate title action")
	}

	// 8. Old Engine without FeatureSessionRegenerateTitle -> hidden.
	hosts := slices.Clone(a.hosts.Peek())
	for i := range hosts {
		hosts[i].Features = slices.DeleteFunc(slices.Clone(hosts[i].Features), func(f string) bool {
			return f == protocol.FeatureSessionRegenerateTitle
		})
	}
	a.hosts.Set(hosts)
	if _, _, ok := findPickerAction(a.sessionActions(orig, false, false, LangZH), sideRegenerateTitle[LangZH]); ok {
		t.Fatal("old engine without FeatureSessionRegenerateTitle should hide regenerate title action")
	}
}

func TestRegenerateSessionTitleFlowsAndToasts(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	stub := &titleRegenStubClient{MockClient: mc}
	a := NewApp(stub, Options{})
	tt := myui.NewTester(a.View, 1200, 800)
	defer tt.Close()
	settleFrames(tt)

	orig := selectIdleTopSession(t, a, tt)

	// 1. In-flight dedup + fallback toast.
	started := make(chan struct{})
	release := make(chan struct{})
	stub.fn = func(_ context.Context, key client.SessionKey) (protocol.SessionRegenerateTitleResult, error) {
		close(started)
		<-release
		return protocol.SessionRegenerateTitleResult{
			Title:        "AI 回退生成标题",
			Updated:      true,
			UsedFallback: true,
			Model:        "gpt-5.4",
		}, nil
	}

	a.regenerateSessionTitle(orig)
	<-started
	// Duplicate call while in flight must be ignored.
	a.regenerateSessionTitle(orig)
	if stub.callCount() != 1 {
		t.Fatalf("expected duplicate in-flight regenerate to be blocked, got %d calls", stub.callCount())
	}
	waitForUI(t, tt, 2*time.Second, "running toast visible", func() bool {
		return tt.HasText(sideRegenTitleRunning[LangZH])
	})

	close(release)
	waitForUI(t, tt, 2*time.Second, "fallback toast visible", func() bool {
		return !a.sessionRegeneratingTitlePeek(orig.Key()) && tt.HasText(sideRegenTitleFallback[LangZH])
	})

	// 2. Concurrent manual rename (Updated=false) shows manual-kept toast without error.
	stub.fn = func(_ context.Context, key client.SessionKey) (protocol.SessionRegenerateTitleResult, error) {
		return protocol.SessionRegenerateTitleResult{
			Title:   orig.Title,
			Updated: false,
		}, nil
	}
	a.regenerateSessionTitle(orig)
	waitForUI(t, tt, 2*time.Second, "kept-manual toast visible", func() bool {
		return !a.sessionRegeneratingTitlePeek(orig.Key()) && tt.HasText(sideRegenTitleKeptManual[LangZH])
	})

	// 3. Error cases map to localized human-readable Toasts.
	stub.fn = func(_ context.Context, _ client.SessionKey) (protocol.SessionRegenerateTitleResult, error) {
		return protocol.SessionRegenerateTitleResult{}, client.ErrProviderAuth
	}
	a.regenerateSessionTitle(orig)
	waitForUI(t, tt, 2*time.Second, "auth error toast visible", func() bool {
		return !a.sessionRegeneratingTitlePeek(orig.Key()) && tt.HasText(copyZH.ErrProviderAuth)
	})

	// Verify English error formatting for all new sentinel errors.
	if got := formatClientErr(copyEN, client.ErrProviderAuth); got != copyEN.ErrProviderAuth {
		t.Fatalf("EN ErrProviderAuth = %q", got)
	}
	if got := formatClientErr(copyEN, client.ErrEmptyConversation); got != copyEN.ErrEmptyConversation {
		t.Fatalf("EN ErrEmptyConversation = %q", got)
	}
	if got := formatClientErr(copyEN, client.ErrTitleRegenerateFailed); got != copyEN.ErrTitleRegenerateFailed {
		t.Fatalf("EN ErrTitleRegenerateFailed = %q", got)
	}
	if got := formatClientErr(copyEN, client.ErrTitleRegenerateUnsupported); got != copyEN.ErrTitleRegenerateUnsupported {
		t.Fatalf("EN ErrTitleRegenerateUnsupported = %q", got)
	}
}

func TestMobileSessionActionsIncludeRegenerateTitle(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	a := NewApp(mc, Options{})
	tt := myui.NewTester(a.View, 390, 844)
	defer tt.Close()
	settleFrames(tt)

	// Find an idle top-level session with messages on the mobile home screen.
	var target client.Session
	for _, h := range mc.Hosts() {
		for _, s := range mc.Sessions(h.ID, "") {
			if s.ParentSessionID == "" && s.SideParentSessionID == "" && s.HasMessages && s.State == client.SessionIdle && s.ActiveTurnID == "" {
				target = s
				break
			}
		}
		if target.ID != "" {
			break
		}
	}
	if target.ID == "" {
		t.Fatal("expected an idle top-level mock session with messages")
	}
	origTitle := target.Title
	moreLabel := "更多操作 · " + displaySessionTitle(copyZH, target.Title)
	if err := tt.Click(moreLabel); err != nil {
		t.Fatalf("open mobile actions sheet (%q): %v", moreLabel, err)
	}
	settleFrames(tt)
	if !tt.HasText(sideRegenerateTitle[LangZH]) {
		t.Fatalf("expected mobile action sheet to show %q, texts=%v", sideRegenerateTitle[LangZH], tt.Texts())
	}
	if err := tt.Click(sideRegenerateTitle[LangZH]); err != nil {
		t.Fatalf("click regenerate title in mobile sheet: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "mobile title regenerated", func() bool {
		if a.sessionRegeneratingTitlePeek(target.Key()) {
			return false
		}
		cur, ok := a.findSessionPeek(target.Key())
		return ok && cur.Title != origTitle
	})
}
