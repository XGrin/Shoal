package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	myui "github.com/egoist/mygo/ui"
)

func TestMobileSettingsDeepLinkRouting(t *testing.T) {
	t.Run("visitSettings opens all 11 sections on mobile without stranding settingsOpen", func(t *testing.T) {
		mc := client.NewMockClient(client.MockOptions{})
		app := NewApp(mc, Options{Lang: LangEN, Theme: ThemeLight})
		tt := newUITester(t, app.View, 390, 844)
		defer tt.Close()
		settleFrames(tt)

		sections := []struct {
			sec      int
			wantText string
		}{
			{settingsSecHosts, "Hosts"},
			{settingsSecProviders, "Agent"},
			{settingsSecWorkspaces, "Projects"},
			{settingsSecWorktrees, "Worktrees"},
			{settingsSecDevTools, "Terminal & Diff"},
			{settingsSecAppearance, "Appearance"},
			{settingsSecGeneral, "General"},
			{settingsSecConversation, "Conversation"},
			{settingsSecNotifications, "Notifications"},
			{settingsSecActivity, "Activity"},
			{settingsSecShortcuts, "Shortcuts"},
		}
		for _, tc := range sections {
			app.visitSettings(tc.sec)
			tt.Advance(400 * time.Millisecond)
			settleFrames(tt)

			if !app.mobileSettings.Peek() {
				t.Fatalf("section %d: expected mobileSettings=true", tc.sec)
			}
			if app.settingsOpen.Peek() {
				t.Fatalf("section %d: expected desktop settingsOpen=false on mobile", tc.sec)
			}
			if app.settingsSection.Peek() != tc.sec || app.mobileSettingsSection.Peek() != tc.sec {
				t.Fatalf("section %d: got settingsSection=%d mobileSettingsSection=%d",
					tc.sec, app.settingsSection.Peek(), app.mobileSettingsSection.Peek())
			}
			if !tt.HasText(tc.wantText) {
				t.Fatalf("section %d: expected %q in detail view; texts=%q", tc.sec, tc.wantText, tt.Texts())
			}
			backRect, ok := tt.Find("Back")
			if !ok {
				t.Fatalf("section %d: missing Back header in detail view; texts=%q", tc.sec, tt.Texts())
			}
			if backRect.H < 48 {
				t.Fatalf("section %d: Back header height %.1f < 48 DIP", tc.sec, backRect.H)
			}
			if err := tt.Click("Back"); err != nil {
				t.Fatalf("section %d: click Back: %v", tc.sec, err)
			}
			tt.Advance(400 * time.Millisecond)
			settleFrames(tt)
			if app.mobileSettingsSection.Peek() != mobileSettingsIndex {
				t.Fatalf("section %d: expected index (%d) after Back, got %d",
					tc.sec, mobileSettingsIndex, app.mobileSettingsSection.Peek())
			}
		}
		app.leaveSettings()
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)
		if app.mobileSettings.Peek() || app.settingsOpen.Peek() {
			t.Fatalf("expected both settings flags false after leaveSettings (mobile=%v desktop=%v)",
				app.mobileSettings.Peek(), app.settingsOpen.Peek())
		}
		assertNoReactiveViolations(t, tt)
	})

	t.Run("palette settings entries route to mobile sheet", func(t *testing.T) {
		mc := client.NewMockClient(client.MockOptions{})
		app := NewApp(mc, Options{Lang: LangEN, Theme: ThemeLight})
		tt := newUITester(t, app.View, 390, 844)
		defer tt.Close()
		settleFrames(tt)

		cmds, _, _, settingsItems := app.buildPaletteLists(
			"", app.strPeek(), app.lang.Peek(), app.appPrefs.Peek(),
			app.hosts.Peek(), app.workspacesByH.Peek(), app.sessionsByH.Peek(),
			app.isDesktopLayoutPeek(), app.isSplitMultiPanePeek(),
		)
		// Seed a non-default last section so we verify top-level entries still open the mobile index.
		app.visitSettings(settingsSecNotifications)
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)
		app.leaveSettings()
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)

		var ranTopSettings bool
		for _, item := range cmds {
			if item.title == app.strPeek().Settings {
				app.paletteOpen.Set(true)
				item.run()
				tt.Advance(400 * time.Millisecond)
				settleFrames(tt)
				if !app.mobileSettings.Peek() || app.settingsOpen.Peek() {
					t.Fatalf("palette top Settings: mobile=%v desktop=%v", app.mobileSettings.Peek(), app.settingsOpen.Peek())
				}
				if app.mobileSettingsSection.Peek() != mobileSettingsIndex {
					t.Fatalf("palette top Settings: expected index (%d), got %d",
						mobileSettingsIndex, app.mobileSettingsSection.Peek())
				}
				app.leaveSettings()
				tt.Advance(400 * time.Millisecond)
				settleFrames(tt)
				ranTopSettings = true
			}
		}
		if !ranTopSettings {
			t.Fatal("missing top-level Settings command in palette")
		}
		// Verify /settings slash command and Cmd+, shortcut also open the mobile index after visiting a section.
		if !app.runComposerCommand("/settings") {
			t.Fatal("expected /settings composer command to be handled")
		}
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)
		if !app.mobileSettings.Peek() || app.settingsOpen.Peek() || app.mobileSettingsSection.Peek() != mobileSettingsIndex {
			t.Fatalf("/settings on mobile: expected open index, got mobile=%v desktop=%v sec=%d",
				app.mobileSettings.Peek(), app.settingsOpen.Peek(), app.mobileSettingsSection.Peek())
		}
		app.leaveSettings()
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)

		tt.Key(myui.Cmd, myui.KeyComma)
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)
		if !app.mobileSettings.Peek() || app.settingsOpen.Peek() || app.mobileSettingsSection.Peek() != mobileSettingsIndex {
			t.Fatalf("Cmd+, on mobile: expected open index, got mobile=%v desktop=%v sec=%d",
				app.mobileSettings.Peek(), app.settingsOpen.Peek(), app.mobileSettingsSection.Peek())
		}
		app.leaveSettings()
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)
		if len(settingsItems) != 11 {
			t.Fatalf("expected 11 palette Settings items, got %d", len(settingsItems))
		}
		for _, item := range settingsItems {
			app.paletteOpen.Set(true)
			item.run()
			tt.Advance(400 * time.Millisecond)
			settleFrames(tt)
			if !app.mobileSettings.Peek() || app.settingsOpen.Peek() {
				t.Fatalf("palette item %q: expected mobileSettings=true settingsOpen=false, got mobile=%v desktop=%v",
					item.title, app.mobileSettings.Peek(), app.settingsOpen.Peek())
			}
			if app.mobileSettingsSection.Peek() < 0 {
				t.Fatalf("palette item %q: expected direct detail section, got index", item.title)
			}
			app.leaveSettings()
			tt.Advance(400 * time.Millisecond)
			settleFrames(tt)
		}
		assertNoReactiveViolations(t, tt)
	})

	t.Run("composer Configure Agents deep-links to mobile Agents detail view", func(t *testing.T) {
		mc := client.NewMockClient(client.MockOptions{})
		app := NewApp(mc, Options{Lang: LangEN, Theme: ThemeLight})
		// Disable all providers so model picker renders the Configure Agents… row.
		prefs := client.AgentPrefs{
			DisabledProviders: map[string]bool{
				string(client.ProviderCodex):  true,
				string(client.ProviderPi):     true,
				string(client.ProviderClaude): true,
			},
		}
		app.agentPrefs.Set(prefs)
		app.router.Push("/draft")

		tt := newUITester(t, app.View, 390, 844)
		defer tt.Close()
		settleFrames(tt)

		app.modelMenuOpen.Set(true)
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)

		if err := tt.Click(app.strPeek().OpenAgentSettings); err != nil {
			t.Fatalf("click Configure Agents…: %v; texts=%q", err, tt.Texts())
		}
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)

		if app.modelMenuOpen.Peek() {
			t.Fatal("expected model picker closed after clicking Configure Agents…")
		}
		if !app.mobileSettings.Peek() || app.settingsOpen.Peek() {
			t.Fatalf("expected mobileSettings=true settingsOpen=false, got mobile=%v desktop=%v",
				app.mobileSettings.Peek(), app.settingsOpen.Peek())
		}
		if app.mobileSettingsSection.Peek() != settingsSecProviders || app.settingsSection.Peek() != settingsSecProviders {
			t.Fatalf("expected Agents section (%d), got mobile=%d section=%d",
				settingsSecProviders, app.mobileSettingsSection.Peek(), app.settingsSection.Peek())
		}
		if _, ok := tt.Find("Back"); !ok {
			t.Fatalf("expected Back header in Agents detail view; texts=%q", tt.Texts())
		}
		assertNoReactiveViolations(t, tt)
	})
}

func TestMobileSettingsCloseDoesNotBlockApprovalOrEscapeKeys(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	app := NewApp(mc, Options{Lang: LangEN, Theme: ThemeLight})
	key := app.activeKey.Peek()
	if app.pendingApprovalPeek() == nil {
		t.Fatal("expected mock default session to have a pending approval")
	}
	app.router.Push("/session/" + key.HostID + "/" + key.SessionID)

	tt := newUITester(t, app.View, 390, 844)
	defer tt.Close()
	settleFrames(tt)

	// Open and close mobile settings via visitSettings (simulating deep-link).
	app.visitSettings(settingsSecProviders)
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	if !app.mobileSettings.Peek() || app.settingsOpen.Peek() {
		t.Fatalf("expected mobileSettings=true settingsOpen=false, got mobile=%v desktop=%v",
			app.mobileSettings.Peek(), app.settingsOpen.Peek())
	}

	app.leaveSettings()
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	if app.mobileSettings.Peek() || app.settingsOpen.Peek() {
		t.Fatalf("expected both settings flags false after close, got mobile=%v desktop=%v",
			app.mobileSettings.Peek(), app.settingsOpen.Peek())
	}

	// Verify unfocused Key1 does not trigger approval, while global Cmd+Shift+1 works unblocked.
	if app.pendingApprovalPeek() == nil {
		t.Fatal("expected pending approval row to be active")
	}
	tt.Key(0, myui.Key1)
	settleFrames(tt)
	if app.pendingApprovalPeek() == nil {
		t.Fatal("expected unfocused Key1 not to resolve pending approval")
	}
	tt.Key(myui.Cmd|myui.Shift, myui.Key1)
	waitForUI(t, tt, time.Second, "approval resolved", func() bool {
		return app.pendingApprovalPeek() == nil
	})

	// Verify composerEscapeKey cancels an active turn unblocked.
	cur := app.activeSess.Peek()
	cur.State = client.SessionRunning
	cur.ActiveTurnID = "turn-1"
	app.activeSess.Set(cur)
	settleFrames(tt)
	if app.composerEl == nil || !app.composerEl.Valid() {
		t.Fatal("expected valid composerEl on mobile session route")
	}
	app.composerEl.Focus()
	settleFrames(tt)
	if !app.composerEscapeKey(myui.KeyEvent{Key: myui.KeyEscape}) {
		t.Fatalf("expected composerEscapeKey to cancel running turn after closing mobile settings (focused=%v running=%v)",
			app.composerEl.Focused(), app.parentRunningPeek())
	}
	assertNoReactiveViolations(t, tt)
}

func TestMobileSettingsIndexNavigationSearchAndTouchTargets(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	app := NewApp(mc, Options{Lang: LangEN, Theme: ThemeLight})
	tt := newUITester(t, app.View, 390, 844)
	defer tt.Close()
	settleFrames(tt)

	// Open settings from mobile home header gear button.
	if err := tt.Click("Settings"); err != nil {
		t.Fatalf("click mobile header Settings gear: %v", err)
	}
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)

	if !app.mobileSettings.Peek() || app.settingsOpen.Peek() {
		t.Fatalf("expected mobileSettings=true settingsOpen=false, got mobile=%v desktop=%v",
			app.mobileSettings.Peek(), app.settingsOpen.Peek())
	}
	if app.mobileSettingsSection.Peek() != mobileSettingsIndex {
		t.Fatalf("expected header gear to open index (%d), got %d",
			mobileSettingsIndex, app.mobileSettingsSection.Peek())
	}

	// Verify Device group is above Personal group, and Hosts/Devices is first in Device.
	deviceGroupRect, ok := tt.Find("Device")
	if !ok {
		t.Fatalf("missing Device group label; texts=%q", tt.Texts())
	}
	personalGroupRect, ok := tt.Find("Personal")
	if !ok {
		t.Fatalf("missing Personal group label; texts=%q", tt.Texts())
	}
	if deviceGroupRect.Y >= personalGroupRect.Y {
		t.Fatalf("expected Device group (Y=%.1f) above Personal group (Y=%.1f)", deviceGroupRect.Y, personalGroupRect.Y)
	}
	hostsRect, ok := tt.Find("Hosts")
	if !ok {
		t.Fatalf("missing Hosts row in DEVICE group; texts=%q", tt.Texts())
	}
	agentsRect, ok := tt.Find("Agent")
	if !ok {
		t.Fatalf("missing Agent row in DEVICE group; texts=%q", tt.Texts())
	}
	if hostsRect.Y >= agentsRect.Y {
		t.Fatalf("expected Hosts (Y=%.1f) before Agent (Y=%.1f)", hostsRect.Y, agentsRect.Y)
	}
	if hostsRect.H < 48 {
		t.Fatalf("expected Hosts row height >= 48 DIP, got %.1f", hostsRect.H)
	}

	// Verify all 11 sections are present in the index (including Activity and Shortcuts).
	for _, want := range []string{
		"Hosts", "Agent", "Projects", "Worktrees", "Terminal & Diff",
		"Appearance", "General", "Conversation", "Notifications", "Activity", "Shortcuts",
	} {
		if !tt.HasText(want) {
			t.Fatalf("mobile settings index missing %q; texts=%q", want, tt.Texts())
		}
	}

	// Verify search filtering narrows to matching section.
	app.settingsSearch.Set("activity")
	tt.Advance(searchDebounceDelay + 50*time.Millisecond)
	settleFrames(tt)
	if !tt.HasText("Activity") {
		t.Fatalf("expected Activity after searching 'activity'; texts=%q", tt.Texts())
	}
	if tt.HasText("Appearance") || tt.HasText("Hosts") {
		t.Fatalf("expected non-matching sections filtered out; texts=%q", tt.Texts())
	}

	// Click Activity row -> opens only Activity detail view with 48 DIP Back header.
	if err := tt.Click("Activity"); err != nil {
		t.Fatalf("click Activity row: %v", err)
	}
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	if app.mobileSettingsSection.Peek() != settingsSecActivity {
		t.Fatalf("expected mobileSettingsSection=Activity (%d), got %d",
			settingsSecActivity, app.mobileSettingsSection.Peek())
	}
	// Detail view should not stack unrelated sections like Notifications or Worktrees.
	joined := strings.Join(tt.Texts(), "\n")
	if strings.Contains(joined, "Notifications") || strings.Contains(joined, "Worktrees") {
		t.Fatalf("expected single-section detail view, found unrelated sections in %q", joined)
	}
	backRect, ok := tt.Find("Back")
	if !ok || backRect.H < 48 {
		t.Fatalf("expected Back header with height >= 48 DIP (ok=%v rect=%+v)", ok, backRect)
	}

	// Back returns to index and preserves search query.
	if err := tt.Click("Back"); err != nil {
		t.Fatalf("click Back: %v", err)
	}
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	if app.mobileSettingsSection.Peek() != mobileSettingsIndex {
		t.Fatalf("expected index after Back, got %d", app.mobileSettingsSection.Peek())
	}
	if app.settingsSearch.Peek() != "activity" {
		t.Fatalf("expected search query preserved on Back, got %q", app.settingsSearch.Peek())
	}

	// Re-enter Activity detail and verify Escape pops to index first (preserving search),
	// then a second Escape dismisses the mobile settings sheet.
	if err := tt.Click("Activity"); err != nil {
		t.Fatalf("re-enter Activity row: %v", err)
	}
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	if app.mobileSettingsSection.Peek() != settingsSecActivity {
		t.Fatalf("expected Activity detail before Escape, got %d", app.mobileSettingsSection.Peek())
	}
	tt.Key(0, myui.KeyEscape)
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	if app.mobileSettingsSection.Peek() != mobileSettingsIndex {
		t.Fatalf("expected Escape from detail to return to index (%d), got %d",
			mobileSettingsIndex, app.mobileSettingsSection.Peek())
	}
	if !app.mobileSettings.Peek() {
		t.Fatal("expected mobileSettings sheet to remain open after first Escape from detail")
	}
	if app.settingsSearch.Peek() != "activity" {
		t.Fatalf("expected search query preserved after Escape from detail, got %q", app.settingsSearch.Peek())
	}
	tt.Key(0, myui.KeyEscape)
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	if app.mobileSettings.Peek() || app.settingsOpen.Peek() {
		t.Fatalf("expected second Escape from index to close sheet, got mobile=%v desktop=%v",
			app.mobileSettings.Peek(), app.settingsOpen.Peek())
	}
	assertNoReactiveViolations(t, tt)
}

func TestViewportResizeReconcilesSettingsState(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	app := NewApp(mc, Options{Lang: LangEN, Theme: ThemeLight})
	tt := newUITester(t, app.View, 1200, 844)
	defer tt.Close()
	settleFrames(tt)

	// Desktop visitSettings sets settingsOpen=true and records sidebar history.
	app.visitSettings(settingsSecActivity)
	settleFrames(tt)
	if !app.settingsOpen.Peek() || app.mobileSettings.Peek() {
		t.Fatalf("desktop visitSettings: desktop=%v mobile=%v", app.settingsOpen.Peek(), app.mobileSettings.Peek())
	}
	if len(app.sidebarBack) == 0 {
		t.Fatal("expected desktop visitSettings to record sidebar navigation history")
	}

	// Resize across 640 DIP threshold to mobile -> settingsOpen must clear and mobileSettings opens on same section.
	tt.Resize(390, 844)
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	if app.settingsOpen.Peek() {
		t.Fatal("expected settingsOpen=false after resizing to mobile viewport")
	}
	if !app.mobileSettings.Peek() || app.mobileSettingsSection.Peek() != settingsSecActivity {
		t.Fatalf("expected mobileSettings open on Activity (%d), got open=%v sec=%d",
			settingsSecActivity, app.mobileSettings.Peek(), app.mobileSettingsSection.Peek())
	}

	// Resize back across 640 DIP threshold to desktop -> mobileSettings closes and desktop settingsOpen restores.
	tt.Resize(960, 844)
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	if app.mobileSettings.Peek() {
		t.Fatal("expected mobileSettings=false after resizing to desktop viewport")
	}
	if !app.settingsOpen.Peek() || app.settingsSection.Peek() != settingsSecActivity {
		t.Fatalf("expected desktop settingsOpen on Activity (%d), got open=%v sec=%d",
			settingsSecActivity, app.settingsOpen.Peek(), app.settingsSection.Peek())
	}

	// Resize to mobile, go back to index, then resize to tablet (700 DIP) -> desktop/tablet settings opens cleanly.
	tt.Resize(390, 844)
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	app.mobileSettingsSection.Set(mobileSettingsIndex)
	settleFrames(tt)

	tt.Resize(700, 844)
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	if app.mobileSettings.Peek() || !app.settingsOpen.Peek() {
		t.Fatalf("tablet resize from mobile index: desktop=%v mobile=%v", app.settingsOpen.Peek(), app.mobileSettings.Peek())
	}
	assertNoReactiveViolations(t, tt)
}
