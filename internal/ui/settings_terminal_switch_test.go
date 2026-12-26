package ui

import (
	"slices"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	myui "github.com/egoist/mygo/ui"
)

// devicesSettings shows the Devices settings of a desktop whose Engine paired the devices.
func devicesSettings(t *testing.T, creds []client.PairedCredential) (*App, *fakeSharingClient, *myui.Tester) {
	t.Helper()
	sc := &fakeSharingClient{MockClient: client.NewMockClient(client.MockOptions{}), creds: creds}
	app := NewApp(sc, Options{Lang: LangZH})
	app.visitSettings(settingsSecHosts)
	tt := newUITester(t, app.View, 1240, 800)
	t.Cleanup(func() { tt.Close() })
	waitForUI(t, tt, 2*time.Second, "the device list", func() bool {
		return !app.sharingBusy.Peek() && app.sharingLoadedHost != "" && len(app.sharingCreds.Peek()) == len(creds)
	})
	return app, sc, tt
}

// deviceRight is whether the list shows the device's right to open terminals.
func deviceRight(app *App, id string) bool {
	return slices.ContainsFunc(app.sharingCreds.Peek(), func(c client.PairedCredential) bool { return c.ID == id && c.TerminalEnabled })
}

// The Devices settings list a paired device without the right to open terminals, and a
// device the admin granted with it; a switch is the device's alone, and the list shows the
// Engine's answer at once.
func TestSettingsDeviceTerminalSwitchGrantsPerDeviceAndUpdatesList(t *testing.T) {
	app, sc, tt := devicesSettings(t, []client.PairedCredential{
		{ID: "c-phone", Label: "iPhone"},
		{ID: "c-pad", Label: "iPad", TerminalEnabled: true},
	})
	if tt.Checked("iPhone · 允许开终端") || !tt.Checked("iPad · 允许开终端") {
		t.Fatal("a new device must start without the right and a granted one with it")
	}
	if err := tt.Click("iPhone · 允许开终端"); err != nil {
		t.Fatalf("click the iPhone's switch: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "the grant to reach the list", func() bool { return !app.sharingBusy.Peek() && deviceRight(app, "c-phone") })
	if got, want := sc.grants(), []terminalGrant{{"c-phone", true}}; !slices.Equal(got, want) {
		t.Fatalf("grants = %+v, want %+v", got, want)
	}
	if !tt.Checked("iPhone · 允许开终端") || !tt.Checked("iPad · 允许开终端") {
		t.Fatal("the switches do not show the right as the Engine stored it")
	}

	// Withdrawing goes the same way, and touches the other device's right not at all.
	if err := tt.Click("iPhone · 允许开终端"); err != nil {
		t.Fatalf("click the iPhone's switch again: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "the withdrawal to reach the list", func() bool { return !app.sharingBusy.Peek() && !deviceRight(app, "c-phone") })
	if got, want := sc.grants(), []terminalGrant{{"c-phone", true}, {"c-phone", false}}; !slices.Equal(got, want) {
		t.Fatalf("grants = %+v, want %+v", got, want)
	}
	if tt.Checked("iPhone · 允许开终端") || !tt.Checked("iPad · 允许开终端") || !deviceRight(app, "c-pad") {
		t.Fatal("withdrawing the iPhone's right changed the iPad's")
	}
	assertNoReactiveViolations(t, tt)
}

// A grant the Engine refuses puts the switch back and says why, as a toast.
func TestSettingsDeviceTerminalSwitchRollsBackWhenRefused(t *testing.T) {
	app, sc, tt := devicesSettings(t, []client.PairedCredential{{ID: "c-phone", Label: "iPhone"}})
	sc.mu.Lock()
	sc.failTerminal = true
	sc.mu.Unlock()
	if err := tt.Click("iPhone · 允许开终端"); err != nil {
		t.Fatalf("click the iPhone's switch: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "the refusal", func() bool { return !app.sharingBusy.Peek() && len(sc.grants()) == 1 })
	if tt.Checked("iPhone · 允许开终端") || deviceRight(app, "c-phone") {
		t.Fatal("a refused grant left the switch on or the list granted")
	}
	if !tt.HasText(copyZH.ErrUnexpected) || tt.HasText("device management requires local loopback admin credentials") {
		t.Fatalf("the refusal is not shown: %q", tt.Texts())
	}
	assertNoReactiveViolations(t, tt)
}
