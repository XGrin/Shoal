package ui

import (
	"context"
	"fmt"
	"math"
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
	wantAutoFB := fmt.Sprintf(sideRegenTitleFallbackWithModel[LangZH], "gpt-5.4")
	waitForUI(t, tt, 2*time.Second, "auto fallback toast with model name visible", func() bool {
		return !a.sessionRegeneratingTitlePeek(orig.Key()) && tt.HasText(wantAutoFB)
	})

	// 1b. Configured title model unavailable -> fallback toast names the actual session model DisplayName.
	prefs := a.agentPrefs.Peek().Clone()
	prefs.TitleModel = &protocol.TitleModelChoice{Provider: string(orig.Provider), Model: "unavailable-title-model"}
	a.agentPrefs.Set(prefs)
	stub.fn = func(_ context.Context, key client.SessionKey) (protocol.SessionRegenerateTitleResult, error) {
		return protocol.SessionRegenerateTitleResult{
			Title:        "配置模型回退标题",
			Updated:      true,
			UsedFallback: true,
			Model:        "gpt-5.4",
		}, nil
	}
	a.regenerateSessionTitle(orig)
	wantCfgFB := fmt.Sprintf(sideRegenTitleConfiguredFallback[LangZH], "gpt-5.4")
	waitForUI(t, tt, 2*time.Second, "configured fallback toast with model name visible", func() bool {
		return !a.sessionRegeneratingTitlePeek(orig.Key()) && tt.HasText(wantCfgFB)
	})

	// 1c. Auto fallback with empty model name falls back to generic copy.
	prefs = a.agentPrefs.Peek().Clone()
	prefs.TitleModel = nil
	a.agentPrefs.Set(prefs)
	stub.fn = func(_ context.Context, key client.SessionKey) (protocol.SessionRegenerateTitleResult, error) {
		return protocol.SessionRegenerateTitleResult{
			Title:        "无模型名回退标题",
			Updated:      true,
			UsedFallback: true,
			Model:        "",
		}, nil
	}
	a.regenerateSessionTitle(orig)
	waitForUI(t, tt, 2*time.Second, "generic fallback toast visible", func() bool {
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

func TestSettingsTitleModelPickerDesktopAndMobile(t *testing.T) {
	t.Run("desktop_kettu_picker_rail_search_unavailable_and_reset_auto", func(t *testing.T) {
		mc := client.NewMockClient(client.MockOptions{})
		a := NewApp(mc, Options{Lang: LangZH})
		tt := newUITester(t, a.View, 1280, 860)
		defer tt.Close()
		settleFrames(tt)

		origModel := a.model.Peek()
		a.visitSettings(settingsSecProviders)
		settleFrames(tt)

		if !tt.HasText("轻量模型") || !tt.HasText("起草提交信息和 PR") {
			t.Fatalf("expected %q row in Settings -> Agents, texts=%v", titleModelHeading[LangZH], tt.Texts())
		}

		// Open single-row Kettu-style title model picker.
		if err := tt.Click(titleModelSelectLabel[LangZH]); err != nil {
			t.Fatalf("open title model picker: %v", err)
		}
		settleFrames(tt)
		if !tt.HasText("优先匹配轻量模型") || !tt.HasText("gpt-5.4-mini") {
			t.Fatalf("expected Auto bar and Codex gpt-5.4-mini in Kettu picker, texts=%v", tt.Texts())
		}

		// Switch Agent tab via the left Kettu icon rail to Claude Code and pick claude-sonnet-4.6.
		if err := tt.Click("Claude Code"); err != nil {
			t.Fatalf("switch left Agent rail to Claude Code: %v", err)
		}
		settleFrames(tt)
		if !tt.HasText("claude-sonnet-4.6") {
			t.Fatalf("expected claude-sonnet-4.6 after switching Agent rail, texts=%v", tt.Texts())
		}
		if err := tt.Click("claude-sonnet-4.6"); err != nil {
			t.Fatalf("select claude-sonnet-4.6: %v", err)
		}
		settleFrames(tt)

		if gotProv, gotModel := a.agentPrefs.Peek().TitleModelChoice(); gotProv != client.ProviderClaude || gotModel != "claude-sonnet-4.6" {
			t.Fatalf("expected (claude, claude-sonnet-4.6) saved, got (%q, %q)", gotProv, gotModel)
		}
		// Selecting a title generation model must not alter the active conversation's model.
		if a.model.Peek() != origModel {
			t.Fatalf("regular composer model changed from %q to %q", origModel, a.model.Peek())
		}

		// Simulate a previously saved model that is unavailable on the current host -> gentle warning shown.
		prefs := a.agentPrefs.Peek().Clone()
		prefs.TitleModel = &protocol.TitleModelChoice{Provider: string(client.ProviderClaude), Model: "claude-removed-v0"}
		a.agentPrefs.Set(prefs)
		settleFrames(tt)
		if !tt.HasText(titleModelUnavailableSub[LangZH]) {
			t.Fatalf("expected unavailable warning subtitle, texts=%v", tt.Texts())
		}

		// Reopen picker -> unavailable model shows warning badge, then click Auto -> warning clears.
		if err := tt.Click(titleModelSelectLabel[LangZH]); err != nil {
			t.Fatalf("reopen title model picker: %v", err)
		}
		settleFrames(tt)
		if !tt.HasText(titleModelUnavailableBadge[LangZH]) {
			t.Fatalf("expected unavailable badge inside picker, texts=%v", tt.Texts())
		}
		if err := tt.Click(titleModelAuto[LangZH]); err != nil {
			t.Fatalf("reset to Auto: %v", err)
		}
		settleFrames(tt)
		if gotProv, gotModel := a.agentPrefs.Peek().TitleModelChoice(); gotProv != "" || gotModel != "" {
			t.Fatalf("expected Auto (empty), got (%q, %q)", gotProv, gotModel)
		}
		if tt.HasText(titleModelUnavailableSub[LangZH]) {
			t.Fatalf("unavailable warning should disappear after resetting to Auto")
		}
		if u := tt.Untracked(); len(u) > 0 {
			t.Fatalf("unexpected untracked reads: %v", u)
		}
		assertNoFloatingOwnedWrites(t, tt)
	})

	t.Run("mobile_kettu_picker_sheet", func(t *testing.T) {
		mc := client.NewMockClient(client.MockOptions{})
		a := NewApp(mc, Options{Lang: LangZH})
		tt := newUITester(t, a.View, 390, 844)
		defer tt.Close()
		settleFrames(tt)

		a.visitSettings(settingsSecProviders)
		tt.Advance(350 * time.Millisecond)
		settleFrames(tt)

		if !tt.HasText("轻量模型") || !tt.HasText("起草提交信息和 PR") {
			t.Fatalf("expected %q on mobile Agents settings, texts=%v", titleModelHeading[LangZH], tt.Texts())
		}
		if err := tt.Click(titleModelSelectLabel[LangZH]); err != nil {
			t.Fatalf("open mobile title model sheet: %v", err)
		}
		tt.Advance(350 * time.Millisecond)
		settleFrames(tt)
		if !tt.HasText("由 Engine 优先选择轻量模型") || !tt.HasText("gpt-5.4-mini") {
			t.Fatalf("expected mobile sheet Auto + gpt-5.4-mini options, texts=%v", tt.Texts())
		}
		if err := tt.Click("gpt-5.4-mini"); err != nil {
			t.Fatalf("select gpt-5.4-mini in mobile sheet: %v", err)
		}
		tt.Advance(350 * time.Millisecond)
		settleFrames(tt)
		if gotProv, gotModel := a.agentPrefs.Peek().TitleModelChoice(); gotProv != client.ProviderCodex || gotModel != "gpt-5.4-mini" {
			t.Fatalf("expected (codex, gpt-5.4-mini) saved on mobile, got (%q, %q)", gotProv, gotModel)
		}
		if u := tt.Untracked(); len(u) > 0 {
			t.Fatalf("unexpected untracked reads (mobile): %v", u)
		}
		assertNoFloatingOwnedWrites(t, tt)
	})
}

func TestTitleToastContextMeter(t *testing.T) {
	for _, tc := range []struct {
		width float32
		slow  bool
		usage int64
	}{{1200, false, 50}, {1200, true, 50}, {900, false, 80}, {390, false, 80}} {
		slow := tc.slow
		t.Run(fmt.Sprintf("width=%g/slow=%t", tc.width, slow), func(t *testing.T) {
			release := make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			stub := &titleRegenStubClient{MockClient: client.NewMockClient(client.MockOptions{InstantStreaming: true})}
			stub.fn = func(context.Context, client.SessionKey) (protocol.SessionRegenerateTitleResult, error) {
				if slow {
					<-release
				}
				return protocol.SessionRegenerateTitleResult{Updated: true, Title: "新标题"}, nil
			}
			a := NewApp(stub, Options{Lang: LangZH, Theme: ThemeLight})
			tt := myui.NewTester(a.View, tc.width, 800)
			defer tt.Close()
			settleFrames(tt)
			sess := selectIdleTopSession(t, a, tt)
			if classifyWidth(tc.width) == layoutMobile {
				selectSessionAndWait(t, tt, a, sess.Key(), true)
				tt.Advance(500 * time.Millisecond)
				sess = a.activeSess.Peek()
			}
			n := tc.usage
			sess.Usage = protocol.ContextUsage{Tokens: &n, Window: 100}
			a.activeSess.Set(sess)
			check := func(running, done bool) {
				t.Helper()
				tt.Advance(400 * time.Millisecond)
				settleFrames(tt)
				if tt.HasText(sideRegenTitleRunning[LangZH]) != running || tt.HasText(sideRegenTitleDone[LangZH]) != done {
					t.Fatalf("expected running=%t done=%t", running, done)
				}
				r := rowControlBounds(t, tt, contextHeading[LangZH])
				m := rowControlBounds(t, tt, "Model")
				c := r.Center()
				if math.Abs(float64(c.Y-m.Center().Y)) > .5 || r.X < m.X+m.W-0.5 {
					t.Fatalf("meter %v misaligned with model %v", r, m)
				}
				send := rowControlBounds(t, tt, copyZH.Send)
				for title, visible := range map[string]bool{sideRegenTitleRunning[LangZH]: running, sideRegenTitleDone[LangZH]: done} {
					if visible {
						toast := rowControlBoundsByRole(t, tt, myui.RoleStatus, title)
						if toast.Y+toast.H > min(r.Y, send.Y) {
							t.Fatalf("toast %v overlaps controls: meter %v send %v", toast, r, send)
						}
					}
				}
				// The arc crosses three o'clock at both loads and nine o'clock only at 80%.
				im := tt.Image()
				x, y := int(c.X), int(c.Y)
				for _, dy := range []int{-4, 0, 4} {
					darkest := im.RGBAAt(x, y).B
					for dx := 1; dx <= 6; dx++ {
						darkest = min(darkest, im.RGBAAt(x+dx, y+dy).B)
					}
					if int(im.RGBAAt(x, y).B)-int(darkest) < 50 {
						t.Fatalf("missing progress arc at %v offset %d", c, dy)
					}
				}
				if (int(im.RGBAAt(x, y).B)-int(im.RGBAAt(x-6, y).B) > 50) != (n == 80) {
					t.Fatal("unexpected progress at nine o’clock")
				}
				tt.ClickAt(c)
				settleFrames(tt)
				if !tt.HasExactText(fmt.Sprintf("%d / 100 Token", n)) {
					t.Fatal("click on ring did not open usage")
				}
				tt.Key(0, myui.KeyEscape)
				tt.MoveTo(myui.Point{X: 10, Y: 10})
				settleFrames(tt)
			}
			check(false, false)
			a.regenerateSessionTitle(sess)
			if slow {
				check(true, false)
				tt.Advance(10 * time.Second)
				check(false, false)
				unblock()
			}
			waitForUI(t, tt, 2*time.Second, "title", func() bool { return tt.HasText(sideRegenTitleDone[LangZH]) })
			check(!slow, true)
			tt.Advance(10 * time.Second)
			check(false, false)
			noUntrackedReads(t, tt)
		})
	}
}
