package ui

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/XGrin/Shoal/internal/client"
)

func TestDesktopMobileHostSettingsParity(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	a := NewApp(mc, Options{Lang: LangEN})

	// Simulate user previously viewing Appearance settings on mobile.
	a.settingsSection.Set(settingsSecAppearance)
	a.openHostSettings(layoutMobile)
	if !a.mobileSettings.Peek() {
		t.Fatal("expected mobileSettings to open")
	}
	if got := a.settingsSection.Peek(); got != settingsSecHosts {
		t.Fatalf("mobile openHostSettings section = %d, want %d (settingsSecHosts)", got, settingsSecHosts)
	}

	// pickAndAddWorkspace with no directory picker on mobile should open mobile host settings,
	// not desktop settingsOpen.
	a.mobileSettings.Set(false)
	a.settingsOpen.Set(false)
	a.settingsSection.Set(settingsSecAppearance)
	a.pickDirectory = nil
	a.pickAndAddWorkspace(a.hosts.Peek()[0].ID, true, true)
	if !a.mobileSettings.Peek() || a.settingsOpen.Peek() || a.settingsSection.Peek() != settingsSecHosts {
		t.Fatalf("mobile pickAndAddWorkspace fallback = mobile:%v desktop:%v section:%d",
			a.mobileSettings.Peek(), a.settingsOpen.Peek(), a.settingsSection.Peek())
	}
}

func TestMobileSessionHeaderLocalizesPlaceholderTitle(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	h := mc.Hosts()[0]
	ws := mc.Workspaces(h.ID)[0]
	sess, err := mc.CreateSession(context.Background(), h.ID, ws.ID, client.ProviderCodex, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	a := NewApp(mc, Options{Lang: LangZH})
	a.selectSession(sess.Key(), true)
	cur := a.activeSess.Peek()
	cur.Title = "New session"
	a.activeSess.Set(cur)

	tt := newUITester(t, a.View, 390, 844)
	defer tt.Close()
	settleFrames(tt)
	wantZH := stringsFor(LangZH).NewSessionDefaultTitle
	if !slices.Contains(tt.Texts(), wantZH) {
		t.Fatalf("expected mobile header to localize placeholder title to %q, got texts %v", wantZH, tt.Texts())
	}

	cur.Title = "新会话"
	a.activeSess.Set(cur)
	a.lang.Set(LangEN)
	settleFrames(tt)
	wantEN := stringsFor(LangEN).NewSessionDefaultTitle
	if !slices.Contains(tt.Texts(), wantEN) {
		t.Fatalf("expected mobile header to localize ZH placeholder title to %q, got texts %v", wantEN, tt.Texts())
	}
}

func TestCertPinConfirmUsesCanonicalFingerprintMatch(t *testing.T) {
	validHex := strings.Repeat("ab", 32)
	observed := "sha256:" + validHex
	if client.FingerprintsMatch("not-a-sha256", "not-a-sha256") {
		t.Fatal("expected invalid fingerprint strings not to match")
	}
	if !client.FingerprintsMatch(strings.ToUpper(validHex), observed) {
		t.Fatal("expected canonical SHA-256 hex without prefix to match observed sha256 fingerprint")
	}
	upper := strings.ToUpper(validHex)
	var pairs []string
	for i := 0; i < len(upper); i += 2 {
		pairs = append(pairs, upper[i:i+2])
	}
	if !client.FingerprintsMatch("SHA256:"+strings.Join(pairs, ":"), observed) {
		t.Fatal("expected colon-delimited SHA-256 fingerprint to match observed fingerprint")
	}
}

func TestFallbackHostSelectionParityAfterLocalStop(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	hosts := mc.Hosts()
	if len(hosts) < 2 {
		t.Fatalf("expected at least 2 mock hosts, got %d", len(hosts))
	}
	localID := hosts[0].ID
	remoteID := hosts[1].ID

	a := NewApp(mc, Options{
		Lang: LangEN,
		StopLocalEngine: func(context.Context) error {
			return nil
		},
	})
	a.activeHost.Set(localID)
	// Simulate local host already detached from host list when stop completes.
	a.hosts.Set(hosts[1:])
	a.selectFallbackHostAfterRemoval(localID, true)
	if a.activeHost.Peek() != remoteID {
		t.Fatalf("expected fallback activeHost %q, got %q", remoteID, a.activeHost.Peek())
	}
	if a.activeKey.Peek().HostID != remoteID {
		t.Fatalf("expected bootstrapped active session on %q, got %+v", remoteID, a.activeKey.Peek())
	}
}
