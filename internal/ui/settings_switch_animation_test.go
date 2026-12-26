package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
)

type fakeSharingClient struct {
	*client.MockClient
	mu            sync.Mutex
	state         client.RemoteAccessState
	creds         []client.PairedCredential
	failSetRemote bool
	failGate      chan struct{}
	failTerminal  bool
	terminal      []terminalGrant // the terminal rights set, in order
}

// terminalGrant is one SetPairedCredentialTerminal the fake was asked for.
type terminalGrant struct {
	id      string
	enabled bool
}

func (f *fakeSharingClient) RemoteAccessStatus(context.Context, string) (client.RemoteAccessState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state, nil
}

func (f *fakeSharingClient) SetRemoteAccess(_ context.Context, _ string, enabled bool) (client.RemoteAccessState, error) {
	f.mu.Lock()
	fail := f.failSetRemote
	gate := f.failGate
	f.mu.Unlock()
	if fail {
		if gate != nil {
			<-gate
		}
		return client.RemoteAccessState{}, errors.New("listen failed")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.state.Enabled = enabled
	if enabled {
		f.state.RemoteURL = "wss://192.168.1.10:7742/rpc"
	} else {
		f.state.RemoteURL = ""
	}
	return f.state, nil
}

func (f *fakeSharingClient) CreatePairingCode(context.Context, string, string) (client.PairingCodeResult, error) {
	return client.PairingCodeResult{Code: "shoal-pair:test"}, nil
}

func (f *fakeSharingClient) ListPairedCredentials(context.Context, string) ([]client.PairedCredential, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.creds), nil
}

func (f *fakeSharingClient) RevokePairedCredential(context.Context, string, string) error {
	return nil
}

func (f *fakeSharingClient) SetPairedCredentialTerminal(_ context.Context, _, id string, enabled bool) (client.PairedCredential, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.terminal = append(f.terminal, terminalGrant{id, enabled})
	if f.failTerminal {
		return client.PairedCredential{}, &protocol.RPCError{
			Code:    protocol.ErrCodeUnauthorized,
			Message: "device management requires local loopback admin credentials",
		}
	}
	i := slices.IndexFunc(f.creds, func(c client.PairedCredential) bool { return c.ID == id })
	if i < 0 {
		return client.PairedCredential{}, errors.New("credential not found")
	}
	f.creds[i].TerminalEnabled = enabled
	return f.creds[i], nil
}

// grants are the terminal rights set so far.
func (f *fakeSharingClient) grants() []terminalGrant {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.terminal)
}

func assertSwitchAnimatesWith(t *testing.T, tt *myui.Tester, desc string, trigger func()) {
	t.Helper()
	tt.Advance(220 * time.Millisecond)
	settleFrames(tt)
	if tt.FrameRequested() {
		t.Fatalf("expected tester idle before toggling %q", desc)
	}
	trigger()
	if !tt.FrameRequested() {
		t.Fatalf("toggling %q did not start switch slide animation (outer Dynamic likely remounted Switch)", desc)
	}
	tt.Advance(70 * time.Millisecond)
	if !tt.FrameRequested() {
		t.Fatalf("switch %q animation stopped prematurely at 70ms", desc)
	}
	tt.Advance(140 * time.Millisecond)
	settleFrames(tt)
	if tt.FrameRequested() {
		t.Fatalf("switch %q animation did not settle after 210ms", desc)
	}
}

func assertSwitchAnimates(t *testing.T, tt *myui.Tester, label string) {
	t.Helper()
	assertSwitchAnimatesWith(t, tt, label, func() {
		if err := tt.Click(label); err != nil {
			t.Fatalf("click switch %q: %v", label, err)
		}
	})
}

func assertNoReactiveViolations(t *testing.T, tt *myui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
}

func TestSettingsRemoteAccessSwitchAnimatesAndRollsBack(t *testing.T) {
	sc := &fakeSharingClient{MockClient: client.NewMockClient(client.MockOptions{})}
	app := NewApp(sc, Options{Lang: LangZH})
	app.visitSettings(settingsSecHosts)

	tt := newUITester(t, app.View, 1240, 800)
	defer tt.Close()
	waitForUI(t, tt, 2*time.Second, "sharing state loaded", func() bool {
		return tt.HasText("远程访问") && !app.sharingBusy.Peek()
	})

	// Turn on remote access: switch slides smoothly and RemoteURL appears.
	assertSwitchAnimates(t, tt, "远程访问")
	waitForUI(t, tt, 2*time.Second, "remote access enabled", func() bool {
		return !app.sharingBusy.Peek() && app.sharingState.Peek().Enabled && tt.HasText("wss://192.168.1.10:7742/rpc")
	})
	if !app.sharingEnabled.Peek() {
		t.Fatal("expected sharingEnabled to stay true after enabling")
	}

	// Turn off remote access: switch slides smoothly and RemoteURL disappears.
	assertSwitchAnimates(t, tt, "远程访问")
	waitForUI(t, tt, 2*time.Second, "remote access disabled", func() bool {
		return !app.sharingBusy.Peek() && !app.sharingState.Peek().Enabled && !tt.HasText("wss://192.168.1.10:7742/rpc")
	})

	// Error rollback: clicking starts slide while RPC is in flight, then failed RPC rolls switch back and shows error text.
	gate := make(chan struct{})
	sc.mu.Lock()
	sc.failSetRemote = true
	sc.failGate = gate
	sc.mu.Unlock()
	tt.Advance(220 * time.Millisecond)
	settleFrames(tt)
	if err := tt.Click("远程访问"); err != nil {
		t.Fatalf("click remote access under failure: %v", err)
	}
	if !tt.FrameRequested() {
		t.Fatal("clicking remote access under failure did not start switch animation")
	}
	tt.Advance(70 * time.Millisecond)
	if !tt.FrameRequested() {
		t.Fatal("remote access switch animation stopped prematurely while RPC was in flight")
	}
	close(gate)
	waitForUI(t, tt, 2*time.Second, "remote access rollback", func() bool {
		return !app.sharingBusy.Peek() && !app.sharingEnabled.Peek() && app.sharingErr.Peek() != ""
	})
	if !tt.HasText(app.sharingErr.Peek()) {
		t.Fatalf("expected sharing error text visible, got %v", tt.Texts())
	}

	assertNoReactiveViolations(t, tt)
}

func TestSettingsProviderSwitchesAnimateDesktopAndMobile(t *testing.T) {
	t.Run("desktop", func(t *testing.T) {
		app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
		app.visitSettings(settingsSecProviders)

		tt := newUITester(t, app.View, 1240, 800)
		defer tt.Close()
		settleFrames(tt)

		remakesBefore := len(tt.Remakes())
		assertSwitchAnimates(t, tt, "Codex")
		if got := len(tt.Remakes()); got != remakesBefore {
			t.Fatalf("toggling provider switch triggered %d unexpected Dynamic remakes: %+v", got-remakesBefore, tt.Remakes()[remakesBefore:])
		}
		if app.agentPrefs.Peek().IsProviderEnabled(client.ProviderCodex) {
			t.Fatal("expected Codex disabled after toggle")
		}
		if !tt.HasText("已停用") {
			t.Fatalf("expected disabled subtitle after toggling Codex off, got %v", tt.Texts())
		}

		assertSwitchAnimates(t, tt, "Codex")
		if got := len(tt.Remakes()); got != remakesBefore {
			t.Fatalf("re-enabling provider switch triggered %d unexpected Dynamic remakes", got-remakesBefore)
		}
		if !app.agentPrefs.Peek().IsProviderEnabled(client.ProviderCodex) {
			t.Fatal("expected Codex re-enabled after second toggle")
		}
		assertNoReactiveViolations(t, tt)
	})

	t.Run("mobile", func(t *testing.T) {
		app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})

		tt := newUITester(t, app.View, 390, 844)
		defer tt.Close()
		tt.SetInsets(59, 0, 34, 0)
		settleFrames(tt)
		app.visitSettings(settingsSecProviders)
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)

		// Scroll mobile settings sheet down so the Agents section is visible.
		for range 8 {
			if r, ok := tt.Find("配置 Codex"); ok && r.Y > 80 && r.Y+r.H < 780 {
				break
			}
			tt.Scroll(myui.Point{X: 195, Y: 500}, 0, 200)
			tt.Frame()
		}
		rCfg, ok := tt.Find("配置 Codex")
		if !ok {
			t.Fatal("expected 配置 Codex button in mobile settings sheet")
		}
		switchCenter := myui.Point{X: rCfg.X + rCfg.W + 8 + 18, Y: rCfg.Center().Y}

		remakesBefore := len(tt.Remakes())
		assertSwitchAnimatesWith(t, tt, "Codex (mobile)", func() {
			tt.ClickAt(switchCenter)
		})
		if got := len(tt.Remakes()); got != remakesBefore {
			t.Fatalf("toggling provider switch on mobile triggered %d unexpected Dynamic remakes", got-remakesBefore)
		}
		if app.agentPrefs.Peek().IsProviderEnabled(client.ProviderCodex) {
			t.Fatal("expected Codex disabled on mobile after toggle")
		}
		assertNoReactiveViolations(t, tt)
	})
}

func TestSettingsModelConfigSwitchesAnimateAndKeepScroll(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	hosts := slices.Clone(app.hosts.Peek())
	var catalog []client.ModelInfo
	for i := range 14 {
		id := fmt.Sprintf("model-%02d", i)
		catalog = append(catalog, client.ModelInfo{ID: id, DisplayName: fmt.Sprintf("Model %02d", i)})
	}
	for hi := range hosts {
		for pi := range hosts[hi].Providers {
			if hosts[hi].Providers[pi].Provider == client.ProviderCodex {
				hosts[hi].Providers[pi].ModelCatalog = catalog
			}
		}
	}
	app.hosts.Set(hosts)
	app.visitSettings(settingsSecProviders)
	app.openProviderConfig(client.ProviderCodex)

	tt := newUITester(t, app.View, 1240, 800)
	defer tt.Close()
	settleFrames(tt)

	// Scroll down inside the models ScrollView so a lower model is in view.
	firstRect, ok := tt.Find("model-00")
	if !ok {
		t.Fatal("expected model-00 switch in provider config dialog")
	}
	scrollPoint := firstRect.Center()
	tt.Scroll(scrollPoint, 0, 240)
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)

	scrolledFirst, ok := tt.Find("model-00")
	if !ok || scrolledFirst.Y >= firstRect.Y-20 {
		t.Fatalf("expected models list to scroll down: before=%+v after=%+v", firstRect, scrolledFirst)
	}

	targetRectBefore, ok := tt.Find("model-08")
	if !ok {
		t.Fatal("expected model-08 switch in provider config dialog")
	}

	remakesBefore := len(tt.Remakes())
	assertSwitchAnimates(t, tt, "model-08")
	if got := len(tt.Remakes()); got != remakesBefore {
		t.Fatalf("toggling model switch triggered %d unexpected Dynamic remakes: %+v", got-remakesBefore, tt.Remakes()[remakesBefore:])
	}
	if app.agentPrefs.Peek().IsModelEnabled(client.ProviderCodex, "model-08") {
		t.Fatal("expected model-08 disabled after clicking its switch")
	}

	targetRectAfter, ok := tt.Find("model-08")
	if !ok {
		t.Fatal("model-08 disappeared after toggling")
	}
	if delta := targetRectAfter.Y - targetRectBefore.Y; delta < -1 || delta > 1 {
		t.Fatalf("model list scroll position shifted after switch toggle: before=%+v after=%+v", targetRectBefore, targetRectAfter)
	}

	// Adding and removing a custom model still updates the list and count cleanly.
	app.addCustomModel(client.ProviderCodex, "custom-model-x")
	settleFrames(tt)
	if !tt.HasText("custom-model-x") || !tt.HasText("15") {
		t.Fatalf("expected custom model added with updated count 15, got %v", tt.Texts())
	}
	app.removeCustomModel(client.ProviderCodex, "custom-model-x")
	settleFrames(tt)
	if tt.HasText("custom-model-x") || !tt.HasText("14") {
		t.Fatalf("expected custom model removed with count 14, got %v", tt.Texts())
	}

	assertNoReactiveViolations(t, tt)
}

func TestSettingsShortcutsEnterToSendSwitchAnimatesAndRollsBack(t *testing.T) {
	failSave := false
	savedVal := true
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{
		Lang: LangZH,
		GetInputPrefs: func() client.InputPrefs {
			return client.InputPrefs{EnterToSend: true}
		},
		SetInputPrefs: func(p client.InputPrefs) error {
			if failSave {
				return errors.New("save failed")
			}
			savedVal = p.EnterToSend
			return nil
		},
	})
	app.visitSettings(settingsSecShortcuts)

	tt := newUITester(t, app.View, 1240, 800)
	defer tt.Close()
	settleFrames(tt)

	sendRow, ok := tt.Find("发送")
	if !ok {
		t.Fatal("missing 发送 shortcut row")
	}
	newLineRow, ok := tt.Find("换行")
	if !ok {
		t.Fatal("missing 换行 shortcut row")
	}
	mod := primaryModKeycap()
	modBefore, ok := tt.Find(mod)
	if !ok {
		t.Fatalf("missing modifier keycap %q", mod)
	}
	if modBefore.Center().Y < sendRow.Y+sendRow.H {
		t.Fatalf("expected modifier keycap on 换行 row while enterToSend=true, got send=%+v newLine=%+v mod=%+v", sendRow, newLineRow, modBefore)
	}

	remakesBefore := len(tt.Remakes())
	assertSwitchAnimates(t, tt, "回车发送")
	if got := len(tt.Remakes()) - remakesBefore; got != 2 {
		t.Fatalf("expected only Send/NewLine keycap DynamicOn blocks (2) to remake, got %d: %+v", got, tt.Remakes()[remakesBefore:])
	}
	if app.enterToSend.Peek() || savedVal {
		t.Fatalf("expected enterToSend=false after toggle, signal=%v saved=%v", app.enterToSend.Peek(), savedVal)
	}
	modAfter, ok := tt.Find(mod)
	if !ok || modAfter.Center().Y >= newLineRow.Y {
		t.Fatalf("expected modifier keycap moved to 发送 row while enterToSend=false, got send=%+v newLine=%+v mod=%+v", sendRow, newLineRow, modAfter)
	}

	assertSwitchAnimates(t, tt, "回车发送")
	if !app.enterToSend.Peek() || !savedVal {
		t.Fatalf("expected enterToSend=true after second toggle, signal=%v saved=%v", app.enterToSend.Peek(), savedVal)
	}

	// Failure rolls back enterToSend cleanly.
	failSave = true
	if err := tt.Click("回车发送"); err != nil {
		t.Fatalf("click enterToSend under failure: %v", err)
	}
	tt.Advance(220 * time.Millisecond)
	settleFrames(tt)
	if !app.enterToSend.Peek() {
		t.Fatal("expected enterToSend to roll back to true when save fails")
	}

	assertNoReactiveViolations(t, tt)
}
