package ui

import (
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	myui "github.com/egoist/mygo/ui"
)

func TestShortcutKeyTableMatchesClientTokens(t *testing.T) {
	for _, meta := range shortcutKeyTable {
		if _, ok := client.NormalizeKeybinding("cmd+" + meta.token); !ok {
			t.Fatalf("client.NormalizeKeybinding rejected UI shortcutKeyTable token %q", meta.token)
		}
	}
	for _, tok := range client.KeybindingKeyTokens {
		if _, ok := shortcutMetaByToken[tok]; !ok {
			t.Fatalf("ui.shortcutKeyTable missing client.KeybindingKeyTokens entry %q", tok)
		}
	}
	if len(shortcutKeyTable) != len(client.KeybindingKeyTokens) {
		t.Fatalf("token table length mismatch: ui=%d client=%d", len(shortcutKeyTable), len(client.KeybindingKeyTokens))
	}
}

func TestShortcutRegistryDefaultsFallbackAndConflicts(t *testing.T) {
	// Empty, corrupt, or deprecated action IDs fall back silently to defaults.
	prefs := client.DefaultAppPrefs()
	prefs.Keybindings = map[string]string{
		shortcutSearch:        "not-a-valid-combo",
		"deprecated_action":   "cmd+shift+z",
		shortcutToggleSidebar: "cmd+alt+b",
	}
	if got := effectiveBindingFromPrefs(prefs, shortcutSearch); got != (shortcutBinding{Mods: myui.Cmd, Key: myui.KeyK}) {
		t.Fatalf("expected corrupt search override to fall back to default Cmd+K, got %+v", got)
	}
	if got := effectiveBindingFromPrefs(prefs, shortcutToggleSidebar); got != (shortcutBinding{Mods: myui.Cmd | myui.Alt, Key: myui.KeyB}) {
		t.Fatalf("expected valid toggle_sidebar override Cmd+Alt+B, got %+v", got)
	}
	if n := customShortcutCountFromPrefs(prefs); n != 1 {
		t.Fatalf("expected customShortcutCount=1 (ignoring corrupt & deprecated entries), got %d", n)
	}

	// Self-rebinding to current combo is not a conflict.
	if owner, ok := findShortcutConflict(prefs, shortcutToggleSidebar, shortcutBinding{Mods: myui.Cmd | myui.Alt, Key: myui.KeyB}, LangZH); ok {
		t.Fatalf("unexpected self-conflict: %q", owner)
	}
	// Conflicting with another action returns that action's label.
	if owner, ok := findShortcutConflict(prefs, shortcutSearch, shortcutBinding{Mods: myui.Cmd | myui.Alt, Key: myui.KeyB}, LangZH); !ok || owner != stringsFor(LangZH).SidebarToggle {
		t.Fatalf("expected conflict with %q, got ok=%v owner=%q", stringsFor(LangZH).SidebarToggle, ok, owner)
	}
	// Reserved Cmd+1..9 split pane focus shortcuts are reported as conflicts.
	if owner, ok := findShortcutConflict(prefs, shortcutSearch, shortcutBinding{Mods: myui.Cmd, Key: myui.Key1}, LangEN); !ok || owner != splitFocusPaneCopy[LangEN] {
		t.Fatalf("expected conflict with reserved %q, got ok=%v owner=%q", splitFocusPaneCopy[LangEN], ok, owner)
	}
	// Reserved text editing chords (Cmd/Ctrl + A/C/X/V/Z, Cmd/Ctrl + Shift + Z) are reported as conflicts.
	for _, mod := range []myui.Modifiers{myui.Cmd, myui.Ctrl} {
		for _, key := range []myui.Key{myui.KeyA, myui.KeyC, myui.KeyX, myui.KeyV, myui.KeyZ} {
			if owner, ok := findShortcutConflict(prefs, shortcutSearch, shortcutBinding{Mods: mod, Key: key}, LangZH); !ok || owner != reservedSystemOrEditCopy[LangZH] {
				t.Fatalf("expected text editing chord (%v, %v) to conflict with %q, got ok=%v owner=%q", mod, key, reservedSystemOrEditCopy[LangZH], ok, owner)
			}
		}
		if owner, ok := findShortcutConflict(prefs, shortcutSearch, shortcutBinding{Mods: mod | myui.Shift, Key: myui.KeyZ}, LangZH); !ok || owner != reservedSystemOrEditCopy[LangZH] {
			t.Fatalf("expected redo chord (%v|Shift, Z) to conflict with %q, got ok=%v owner=%q", mod, reservedSystemOrEditCopy[LangZH], ok, owner)
		}
	}
	// Reserved OS-level hotkeys (macOS Cmd/Super + Q/H/M/Tab/Space, Windows/Linux Alt+F4, Alt+Tab).
	for _, b := range []shortcutBinding{
		{Mods: myui.Super, Key: myui.KeyQ},
		{Mods: myui.Super, Key: myui.KeyH},
		{Mods: myui.Super, Key: myui.KeyM},
		{Mods: myui.Super, Key: myui.KeyTab},
		{Mods: myui.Super, Key: myui.KeySpace},
		{Mods: myui.Alt, Key: myui.KeyF4},
		{Mods: myui.Alt, Key: myui.KeyTab},
	} {
		if owner, ok := findShortcutConflict(prefs, shortcutSearch, b, LangEN); !ok || owner != reservedSystemOrEditCopy[LangEN] {
			t.Fatalf("expected system combo %+v to conflict with %q, got ok=%v owner=%q", b, reservedSystemOrEditCopy[LangEN], ok, owner)
		}
	}
	// Non-macOS hardcoded Alt+Left/Right history navigation shortcuts are reserved.
	if runtime.GOOS != "darwin" && runtime.GOOS != "ios" {
		if owner, ok := findShortcutConflict(prefs, shortcutSearch, shortcutBinding{Mods: myui.Alt, Key: myui.KeyLeft}, LangZH); !ok || owner != sideBack[LangZH] {
			t.Fatalf("expected Alt+Left to conflict with %q, got ok=%v owner=%q", sideBack[LangZH], ok, owner)
		}
		if owner, ok := findShortcutConflict(prefs, shortcutSearch, shortcutBinding{Mods: myui.Alt, Key: myui.KeyRight}, LangEN); !ok || owner != sideForward[LangEN] {
			t.Fatalf("expected Alt+Right to conflict with %q, got ok=%v owner=%q", sideForward[LangEN], ok, owner)
		}
	}

	// Round-trip formatShortcutCombo <-> parseShortcutCombo.
	sample := shortcutBinding{Mods: myui.Cmd | myui.Shift | myui.Alt, Key: myui.KeyBracketLeft}
	combo := formatShortcutCombo(sample)
	parsed, ok := parseShortcutCombo(combo)
	if !ok || parsed != sample {
		t.Fatalf("round-trip failed for %+v via %q -> %+v (ok=%v)", sample, combo, parsed, ok)
	}
}

func TestSettingsShortcutsRecorderConflictResetAndDynamicRebind(t *testing.T) {
	var savedPrefs client.AppPrefs
	saveCount := 0
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{
		Lang: LangZH,
		SetAppPrefs: func(p client.AppPrefs) error {
			savedPrefs = p.Clone()
			saveCount++
			return nil
		},
	})
	app.visitSettings(settingsSecShortcuts)

	tt := newUITester(t, app.View, 1240, 820)
	defer tt.Close()
	settleFrames(tt)

	// Start recording for Search ("搜索 快捷键").
	if err := tt.Click("搜索 快捷键"); err != nil {
		t.Fatalf("click search recorder: %v", err)
	}
	settleFrames(tt)
	if got := app.recordingShortcutID.Peek(); got != shortcutSearch {
		t.Fatalf("recordingShortcutID = %q, want %q", got, shortcutSearch)
	}
	if !slices.Contains(tt.Texts(), "按下快捷键…") {
		t.Fatalf("expected recording prompt in UI texts, got %v", tt.Texts())
	}

	// Plain character key without modifier is rejected with inline warning.
	tt.Key(0, myui.KeyJ)
	settleFrames(tt)
	if app.recordingShortcutID.Peek() != shortcutSearch {
		t.Fatal("expected recorder to stay active after invalid plain key")
	}
	if saveCount != 0 {
		t.Fatalf("expected no save on invalid plain key, got saveCount=%d", saveCount)
	}
	if !strings.Contains(app.shortcutRecordHint.Peek().Message, "修饰键") {
		t.Fatalf("expected modifier hint message, got %+v", app.shortcutRecordHint.Peek())
	}

	// Lone modifier (KeyUnknown) is ignored and stays in recording mode.
	tt.Key(myui.Cmd, myui.KeyUnknown)
	settleFrames(tt)
	if app.recordingShortcutID.Peek() != shortcutSearch {
		t.Fatal("expected recorder to stay active after lone modifier press")
	}

	// Conflicting shortcut (Cmd+B = toggle sidebar) is blocked AND does NOT toggle sidebar while recording.
	sidebarBefore := app.sidebarOpen.Peek()
	tt.Key(myui.Cmd, myui.KeyB)
	settleFrames(tt)
	if app.sidebarOpen.Peek() != sidebarBefore {
		t.Fatal("expected sidebar shortcut to be suppressed while recording")
	}
	if saveCount != 0 {
		t.Fatalf("expected no save on conflicting combo, got saveCount=%d", saveCount)
	}
	if !strings.Contains(app.shortcutRecordHint.Peek().Message, stringsFor(LangZH).SidebarToggle) {
		t.Fatalf("expected conflict message naming %q, got %+v", stringsFor(LangZH).SidebarToggle, app.shortcutRecordHint.Peek())
	}

	// Escape cancels recording and clears the inline warning.
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)
	if app.recordingShortcutID.Peek() != "" {
		t.Fatalf("expected Escape to exit recording mode, got %q", app.recordingShortcutID.Peek())
	}
	if app.shortcutRecordHint.Peek().Message != "" {
		t.Fatalf("expected Escape to clear feedback, got %+v", app.shortcutRecordHint.Peek())
	}

	// Re-enter recording and bind Search to Cmd+Shift+K.
	if err := tt.Click("搜索 快捷键"); err != nil {
		t.Fatalf("re-click search recorder: %v", err)
	}
	settleFrames(tt)
	tt.Key(myui.Cmd|myui.Shift, myui.KeyK)
	settleFrames(tt)

	if app.recordingShortcutID.Peek() != "" {
		t.Fatalf("expected recording to finish after valid combo, got %q", app.recordingShortcutID.Peek())
	}
	if saveCount != 1 || savedPrefs.Keybindings[shortcutSearch] != "cmd+shift+k" {
		t.Fatalf("expected saved keybinding cmd+shift+k (saveCount=%d), got %+v", saveCount, savedPrefs.Keybindings)
	}
	if !slices.Contains(tt.Texts(), "已自定义 1 项") {
		t.Fatalf("expected customized count badge '已自定义 1 项' in texts")
	}

	// Also customize Toggle Sidebar to Cmd+Shift+B so we have 2 custom shortcuts.
	if err := tt.Click(stringsFor(LangZH).SidebarToggle + " 快捷键"); err != nil {
		t.Fatalf("click sidebar toggle recorder: %v", err)
	}
	settleFrames(tt)
	tt.Key(myui.Cmd|myui.Shift, myui.KeyB)
	settleFrames(tt)
	if savedPrefs.Keybindings[shortcutToggleSidebar] != "cmd+shift+b" {
		t.Fatalf("expected saved toggle_sidebar=cmd+shift+b, got %+v", savedPrefs.Keybindings)
	}
	if !slices.Contains(tt.Texts(), "已自定义 2 项") {
		t.Fatalf("expected customized count badge '已自定义 2 项'")
	}

	// Verify dynamic re-binding without restart: leave settings, old Cmd+K does nothing, new Cmd+Shift+K opens palette.
	app.leaveSettings()
	settleFrames(tt)

	// Sidebar search button hint should now show the updated shortcut keycaps.
	wantSearchKeycaps := shortcutKeycaps(shortcutBinding{Mods: myui.Cmd | myui.Shift, Key: myui.KeyK})
	if !slices.Contains(tt.Texts(), wantSearchKeycaps) {
		t.Fatalf("expected sidebar to display updated search keycap %q", wantSearchKeycaps)
	}

	tt.Key(myui.Cmd, myui.KeyK)
	settleFrames(tt)
	if app.paletteOpen.Peek() {
		t.Fatal("expected old Cmd+K shortcut to stop opening search palette after rebind")
	}
	tt.Key(myui.Cmd|myui.Shift, myui.KeyK)
	settleFrames(tt)
	if !app.paletteOpen.Peek() {
		t.Fatal("expected new Cmd+Shift+K shortcut to open search palette immediately")
	}
	// Command palette should display the updated sidebar toggle shortcut keycaps.
	wantSidebarKeycaps := shortcutKeycaps(shortcutBinding{Mods: myui.Cmd | myui.Shift, Key: myui.KeyB})
	for _, tok := range strings.Fields(wantSidebarKeycaps) {
		if !slices.Contains(tt.Texts(), tok) {
			t.Fatalf("expected palette to contain updated sidebar toggle keycap token %q", tok)
		}
	}
	app.paletteOpen.Set(false)
	settleFrames(tt)

	// Return to Settings -> Shortcuts and test per-row reset on Search.
	app.visitSettings(settingsSecShortcuts)
	settleFrames(tt)
	if err := tt.Click("重置 搜索"); err != nil {
		t.Fatalf("click per-row reset for search: %v", err)
	}
	settleFrames(tt)
	if _, stillSet := app.appPrefs.Peek().Keybindings[shortcutSearch]; stillSet {
		t.Fatalf("expected search override removed after per-row reset, got %+v", app.appPrefs.Peek().Keybindings)
	}
	if customShortcutCountFromPrefs(app.appPrefs.Peek()) != 1 {
		t.Fatalf("expected 1 custom shortcut remaining, got %d", customShortcutCountFromPrefs(app.appPrefs.Peek()))
	}

	// Test Reset all restores remaining overrides.
	if err := tt.Click("恢复全部默认"); err != nil {
		t.Fatalf("click reset all: %v", err)
	}
	settleFrames(tt)
	if len(app.appPrefs.Peek().Keybindings) != 0 {
		t.Fatalf("expected all keybinding overrides cleared after reset all, got %+v", app.appPrefs.Peek().Keybindings)
	}

	assertNoReactiveViolations(t, tt)
}

func TestSettingsShortcutsRecordingClearedOnHistoryBack(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	app.visitSettings(settingsSecShortcuts)

	tt := newUITester(t, app.View, 1240, 820)
	defer tt.Close()
	settleFrames(tt)

	if err := tt.Click("搜索 快捷键"); err != nil {
		t.Fatalf("click search recorder: %v", err)
	}
	settleFrames(tt)
	if got := app.recordingShortcutID.Peek(); got != shortcutSearch {
		t.Fatalf("recordingShortcutID = %q, want %q", got, shortcutSearch)
	}

	// Navigating back via history bypasses leaveSettings(); row cleanup must clear recording state.
	app.stepSidebar(&app.sidebarBack, &app.sidebarForward)
	settleFrames(tt)

	if app.settingsOpen.Peek() {
		t.Fatal("expected settingsOpen=false after stepping back")
	}
	if got := app.recordingShortcutID.Peek(); got != "" {
		t.Fatalf("expected recordingShortcutID cleared after history back, got %q", got)
	}

	// Window shortcuts must continue working after navigating back.
	tt.Key(myui.Cmd, myui.KeyK)
	settleFrames(tt)
	if !app.paletteOpen.Peek() {
		t.Fatal("expected Cmd+K to open search palette after history back")
	}

	assertNoReactiveViolations(t, tt)
}

func TestShortcutRegistryOverlayPolicies(t *testing.T) {
	if got := shortcutOverlayPolicy(0); got != shortcutBlockAllOverlays {
		t.Fatalf("zero-value shortcutOverlayPolicy = %v, want shortcutBlockAllOverlays", got)
	}
	wantPolicy := map[string]shortcutOverlayPolicy{
		shortcutSearch:          shortcutBlockAllOverlays,
		shortcutFind:            shortcutBlockAllOverlays,
		shortcutNewSession:      shortcutBlockAllOverlays,
		shortcutAddProject:      shortcutBlockAllOverlays,
		shortcutPinSession:      shortcutBlockAllOverlays,
		shortcutToggleSidebar:   shortcutBlockAllOverlays,
		shortcutToggleInspector: shortcutBlockAllOverlays,
		shortcutSaveFile:        shortcutAllowMobileInspector,
		shortcutSplitRight:      shortcutBlockAllOverlays,
		shortcutSplitBelow:      shortcutBlockAllOverlays,
		shortcutCloseSplitPane:  shortcutBlockAllOverlays,
		shortcutSettings:        shortcutAllowSettings,
		shortcutOverview:        shortcutAllowSettings,
		shortcutHistoryBack:     shortcutAllowSettings,
		shortcutHistoryForward:  shortcutAllowSettings,
		shortcutApproveAction:   shortcutBlockAllOverlays,
		shortcutDenyAction:      shortcutBlockAllOverlays,
	}
	if len(shortcutRegistry) != len(wantPolicy) {
		t.Fatalf("shortcutRegistry has %d entries, wantPolicy has %d", len(shortcutRegistry), len(wantPolicy))
	}
	for _, spec := range shortcutRegistry {
		want, ok := wantPolicy[spec.ID]
		if !ok {
			t.Fatalf("unexpected shortcutRegistry entry %q", spec.ID)
		}
		if spec.OverlayPolicy != want {
			t.Fatalf("shortcut %q OverlayPolicy = %v, want %v", spec.ID, spec.OverlayPolicy, want)
		}
	}
}

func TestShortcutsBlockedByBlockingModals(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	ec := newEditableFilesClient(mc, map[string]*editableRepoFile{
		"main.go": {content: "package main\n\nfunc main() {}\n"},
	})
	app := NewApp(ec, Options{Lang: LangZH})
	firstKey := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
	app.selectSession(firstKey, false)

	tt := newUITester(t, app.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	// Record a navigation route so history back/forward would have somewhere to go if unblocked.
	app.visitSettings(settingsSecGeneral)
	settleFrames(tt)
	app.leaveSettings()
	settleFrames(tt)
	if len(app.sidebarBack) == 0 {
		t.Fatal("expected non-empty sidebarBack history for test setup")
	}

	// Open and dirty a workspace file so Cmd+S would write if unblocked.
	app.inspectorOpen.Set(true)
	settleFrames(tt)
	if !app.openWorkspaceFile("main.go") {
		t.Fatal("openWorkspaceFile(main.go) failed")
	}
	fs := app.panelSessionFor(app.activePanelScopePeek()).files
	waitForUI(t, tt, 2*time.Second, "main.go loaded", func() bool {
		tab := fs.tabByPath("main.go")
		return tab != nil && !tab.loading.Peek() && tab.preview != nil
	})
	editFileTabText(fs.tabByPath("main.go"), "// dirty\n")
	settleFrames(tt)

	sess := app.activeSess.Peek()
	modalCases := []struct {
		name  string
		open  func()
		close func()
	}{
		{
			name:  "deleteConfirm",
			open:  func() { app.deleteConfirm.Set(&sess) },
			close: func() { app.deleteConfirm.Set(nil) },
		},
		{
			name:  "archiveConfirm",
			open:  func() { app.archiveConfirm.Set(&sess) },
			close: func() { app.archiveConfirm.Set(nil) },
		},
		{
			name:  "paletteOpen",
			open:  func() { app.paletteOpen.Set(true) },
			close: func() { app.paletteOpen.Set(false) },
		},
		{
			name:  "remoteAddFormOpen",
			open:  func() { app.remoteAddFormOpen.Set(true) },
			close: func() { app.remoteAddFormOpen.Set(false) },
		},
		{
			name:  "desktopViewOptions",
			open:  func() { app.desktopViewOptions.Set(true) },
			close: func() { app.desktopViewOptions.Set(false) },
		},
		{
			name:  "hostFilterOpen",
			open:  func() { app.hostFilterOpen.Set(true) },
			close: func() { app.hostFilterOpen.Set(false) },
		},
		{
			name:  "renamingHostID",
			open:  func() { app.renamingHostID.Set(firstKey.HostID) },
			close: func() { app.renamingHostID.Set("") },
		},
	}

	for _, tc := range modalCases {
		t.Run(tc.name, func(t *testing.T) {
			tc.open()
			settleFrames(tt)

			sidebarBefore := app.sidebarOpen.Peek()
			inspectorBefore := app.inspectorOpen.Peek()
			activeKeyBefore := app.activeKey.Peek()
			paletteBefore := app.paletteOpen.Peek()
			settingsBefore := app.settingsOpen.Peek()
			pinnedBefore := len(app.sidebarPrefs.Peek().Pinned)
			writesBefore := len(ec.writes())
			backBefore := len(app.sidebarBack)
			forwardBefore := len(app.sidebarForward)

			tt.Key(myui.Cmd, myui.KeyB)            // shortcutToggleSidebar
			tt.Key(myui.Cmd, myui.KeyI)            // shortcutToggleInspector
			tt.Key(myui.Cmd, myui.KeyN)            // shortcutNewSession
			tt.Key(myui.Cmd|myui.Shift, myui.KeyN) // shortcutAddProject
			tt.Key(myui.Cmd, myui.KeyK)            // shortcutSearch
			tt.Key(myui.Cmd, myui.KeyS)            // shortcutSaveFile
			tt.Key(myui.Cmd|myui.Shift, myui.KeyP) // shortcutPinSession
			tt.Key(myui.Cmd, myui.KeyComma)        // shortcutSettings
			tt.Key(myui.Cmd, myui.KeyBracketLeft)  // shortcutHistoryBack
			tt.Key(myui.Cmd, myui.KeyBracketRight) // shortcutHistoryForward
			tt.Key(0, myui.KeyBack)                // system history back
			tt.Key(0, myui.KeyForward)             // system history forward
			if runtime.GOOS != "darwin" && runtime.GOOS != "ios" {
				tt.Key(myui.Alt, myui.KeyLeft)
				tt.Key(myui.Alt, myui.KeyRight)
			}
			settleFrames(tt)

			if app.sidebarOpen.Peek() != sidebarBefore {
				t.Fatalf("%s: sidebarOpen changed", tc.name)
			}
			if app.inspectorOpen.Peek() != inspectorBefore {
				t.Fatalf("%s: inspectorOpen changed", tc.name)
			}
			if app.activeKey.Peek() != activeKeyBefore {
				t.Fatalf("%s: activeKey changed from %+v to %+v", tc.name, activeKeyBefore, app.activeKey.Peek())
			}
			if app.paletteOpen.Peek() != paletteBefore {
				t.Fatalf("%s: paletteOpen changed", tc.name)
			}
			if app.settingsOpen.Peek() != settingsBefore {
				t.Fatalf("%s: settingsOpen changed", tc.name)
			}
			if len(app.sidebarPrefs.Peek().Pinned) != pinnedBefore {
				t.Fatalf("%s: pinned sessions changed", tc.name)
			}
			if len(ec.writes()) != writesBefore {
				t.Fatalf("%s: file write triggered while modal open (writes=%d)", tc.name, len(ec.writes()))
			}
			if len(app.sidebarBack) != backBefore || len(app.sidebarForward) != forwardBefore {
				t.Fatalf("%s: history stacks changed (back %d->%d, forward %d->%d)",
					tc.name, backBefore, len(app.sidebarBack), forwardBefore, len(app.sidebarForward))
			}

			tc.close()
			settleFrames(tt)
		})
	}

	assertNoReactiveViolations(t, tt)
}

func TestShortcutsInSettingsAndSecondaryModal(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	app.selectSession(client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}, false)

	tt := newUITester(t, app.View, 1240, 820)
	defer tt.Close()
	settleFrames(tt)

	// Open settings; non-exempt shortcuts must be blocked.
	app.visitSettings(settingsSecShortcuts)
	settleFrames(tt)

	sidebarBefore := app.sidebarOpen.Peek()
	inspectorBefore := app.inspectorOpen.Peek()
	tt.Key(myui.Cmd, myui.KeyB)
	tt.Key(myui.Cmd, myui.KeyI)
	tt.Key(myui.Cmd, myui.KeyK)
	settleFrames(tt)
	if app.sidebarOpen.Peek() != sidebarBefore || app.inspectorOpen.Peek() != inspectorBefore || app.paletteOpen.Peek() {
		t.Fatal("expected sidebar/inspector/search shortcuts to be blocked while settings is open")
	}

	// Secondary blocking overlays over settings (both modal-layer and non-modal
	// popover like hostFilterOpen) must block even shortcutSettings and history back.
	sess := app.activeSess.Peek()
	for _, overlay := range []struct {
		name  string
		open  func()
		close func()
	}{
		{
			name:  "deleteConfirm",
			open:  func() { app.deleteConfirm.Set(&sess) },
			close: func() { app.deleteConfirm.Set(nil) },
		},
		{
			name:  "hostFilterOpen",
			open:  func() { app.hostFilterOpen.Set(true) },
			close: func() { app.hostFilterOpen.Set(false) },
		},
	} {
		overlay.open()
		settleFrames(tt)
		tt.Key(myui.Cmd, myui.KeyComma)
		tt.Key(myui.Cmd, myui.KeyBracketLeft)
		tt.Key(0, myui.KeyBack)
		settleFrames(tt)
		if !app.settingsOpen.Peek() {
			t.Fatalf("expected secondary %s overlay to block settings close and history back", overlay.name)
		}
		overlay.close()
		settleFrames(tt)
	}

	// While recording a shortcut in settings, shortcutSettings and history back must also be blocked.
	app.recordingShortcutID.Set(shortcutSearch)
	settleFrames(tt)
	tt.Key(myui.Cmd, myui.KeyComma)
	tt.Key(myui.Cmd, myui.KeyBracketLeft)
	settleFrames(tt)
	if !app.settingsOpen.Peek() {
		t.Fatal("expected recordingShortcutID to block shortcutSettings and shortcutHistoryBack")
	}
	app.stopShortcutRecording()
	settleFrames(tt)

	// With only settings open and not recording, Cmd+, closes settings.
	tt.Key(myui.Cmd, myui.KeyComma)
	settleFrames(tt)
	if app.settingsOpen.Peek() {
		t.Fatal("expected shortcutSettings (Cmd+,) to close settings when no modal/recording is active")
	}

	// Re-open settings and verify desktop Cmd+[ navigates back out of settings.
	app.visitSettings(settingsSecShortcuts)
	settleFrames(tt)
	if !app.settingsOpen.Peek() {
		t.Fatal("expected settingsOpen=true before history back")
	}
	tt.Key(myui.Cmd, myui.KeyBracketLeft)
	settleFrames(tt)
	if app.settingsOpen.Peek() {
		t.Fatal("expected shortcutHistoryBack (Cmd+[) to leave settings on desktop")
	}

	assertNoReactiveViolations(t, tt)
}

func TestSaveFileShortcutMobileInspectorAndDynamicTooltip(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	ec := newEditableFilesClient(mc, map[string]*editableRepoFile{
		"main.go": {content: "package main\n\nfunc main() {}\n"},
	})
	app := NewApp(ec, Options{Lang: LangZH, Theme: ThemeLight})
	app.selectSession(client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}, false)

	tt := newUITester(t, app.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	app.inspectorOpen.Set(true)
	settleFrames(tt)
	if !app.openWorkspaceFile("main.go") {
		t.Fatal("openWorkspaceFile(main.go) failed")
	}
	fs := app.panelSessionFor(app.activePanelScopePeek()).files
	waitForUI(t, tt, 2*time.Second, "main.go loaded", func() bool {
		tab := fs.tabByPath("main.go")
		return tab != nil && !tab.loading.Peek() && tab.preview != nil
	})
	tab := fs.tabByPath("main.go")
	editFileTabText(tab, "// edited\n")
	settleFrames(tt)

	// Hover Save button to verify default keycap tooltip.
	defaultTip := "保存 (" + shortcutKeycaps(shortcutBinding{Mods: myui.Cmd, Key: myui.KeyS}) + ")"
	if err := tt.Hover("保存"); err != nil {
		t.Fatalf("hover Save button: %v", err)
	}
	tt.Advance(800 * time.Millisecond)
	settleFrames(tt)
	if !tt.HasText(defaultTip) {
		t.Fatalf("expected default save tooltip %q in texts=%v", defaultTip, tt.Texts())
	}

	// Rebind shortcutSaveFile to Cmd+Shift+S without reopening the file tab; tooltip must update live.
	customBinding := shortcutBinding{Mods: myui.Cmd | myui.Shift, Key: myui.KeyS}
	app.setShortcutOverride(shortcutSaveFile, customBinding)
	settleFrames(tt)
	customTip := "保存 (" + shortcutKeycaps(customBinding) + ")"
	if !tt.HasText(customTip) {
		t.Fatalf("expected updated save tooltip %q after rebind; texts=%v", customTip, tt.Texts())
	}

	// Verify mobileInspector allows shortcutSaveFile, while mobileSettings/archiveConfirm block it.
	app.inspectorOpen.Set(false)
	app.mobileInspector.Set(true)
	settleFrames(tt)

	sess := app.activeSess.Peek()
	app.archiveConfirm.Set(&sess)
	settleFrames(tt)
	tt.Key(myui.Cmd|myui.Shift, myui.KeyS)
	settleFrames(tt)
	if got := len(ec.writes()); got != 0 {
		t.Fatalf("expected archiveConfirm to block save in mobileInspector, got %d writes", got)
	}
	app.archiveConfirm.Set(nil)
	settleFrames(tt)

	// With only mobileInspector open, custom Cmd+Shift+S saves the active file.
	tt.Key(myui.Cmd|myui.Shift, myui.KeyS)
	waitForUI(t, tt, 2*time.Second, "mobile inspector save write", func() bool {
		return len(ec.writes()) == 1 && !tab.saving.Peek() && !tab.isDirtyPeek()
	})
	settleFrames(tt)

	assertNoReactiveViolations(t, tt)
}

func TestApprovalShortcutsRegistryRemapResetAndFocusScoping(t *testing.T) {
	// 1. Default bindings, invalid/unmodified fallback, and conflict detection.
	prefs := client.DefaultAppPrefs()
	if got := effectiveBindingFromPrefs(prefs, shortcutApproveAction); got != (shortcutBinding{Mods: myui.Cmd | myui.Shift, Key: myui.Key1}) {
		t.Fatalf("default approve binding = %+v, want Cmd+Shift+1", got)
	}
	if got := effectiveBindingFromPrefs(prefs, shortcutDenyAction); got != (shortcutBinding{Mods: myui.Cmd | myui.Shift, Key: myui.Key2}) {
		t.Fatalf("default deny binding = %+v, want Cmd+Shift+2", got)
	}
	// Plain unmodified single-key overrides in prefs must be rejected and fall back to defaults.
	prefs.Keybindings = map[string]string{
		shortcutApproveAction: "1",
		shortcutDenyAction:    "2",
	}
	if got := effectiveBindingFromPrefs(prefs, shortcutApproveAction); got != (shortcutBinding{Mods: myui.Cmd | myui.Shift, Key: myui.Key1}) {
		t.Fatalf("unmodified approve override = %+v, want fallback Cmd+Shift+1", got)
	}
	if got := effectiveBindingFromPrefs(prefs, shortcutDenyAction); got != (shortcutBinding{Mods: myui.Cmd | myui.Shift, Key: myui.Key2}) {
		t.Fatalf("unmodified deny override = %+v, want fallback Cmd+Shift+2", got)
	}
	if owner, ok := findShortcutConflict(prefs, shortcutApproveAction, shortcutBinding{Mods: myui.Cmd, Key: myui.Key1}, LangEN); !ok || owner != splitFocusPaneCopy[LangEN] {
		t.Fatalf("expected Cmd+1 to conflict with %q, got ok=%v owner=%q", splitFocusPaneCopy[LangEN], ok, owner)
	}
	if owner, ok := findShortcutConflict(prefs, shortcutApproveAction, shortcutBinding{Mods: myui.Cmd | myui.Shift, Key: myui.Key2}, LangEN); !ok || owner != shortcutSpecByID[shortcutDenyAction].Label(LangEN) {
		t.Fatalf("expected Cmd+Shift+2 to conflict with deny action, got ok=%v owner=%q", ok, owner)
	}

	// 2. Settings UI recording, live keycap badge update, dynamic rebind, and reset.
	var savedPrefs client.AppPrefs
	mock := client.NewMockClient(client.MockOptions{})
	app := NewApp(mock, Options{
		Lang: LangZH,
		SetAppPrefs: func(p client.AppPrefs) error {
			savedPrefs = p.Clone()
			return nil
		},
	})
	tt := newUITester(t, app.View, 1280, 1400)
	defer tt.Close()
	settleFrames(tt)

	if app.pendingApprovalPeek() == nil {
		t.Fatal("expected initial pending approval in mock client")
	}

	// Default keycaps appear on approvalDock buttons (not plain "1" / "2").
	defaultApproveCaps := shortcutKeycaps(shortcutBinding{Mods: myui.Cmd | myui.Shift, Key: myui.Key1})
	defaultDenyCaps := shortcutKeycaps(shortcutBinding{Mods: myui.Cmd | myui.Shift, Key: myui.Key2})
	if !slices.Contains(tt.Texts(), defaultApproveCaps) || !slices.Contains(tt.Texts(), defaultDenyCaps) {
		t.Fatalf("expected default approval keycaps %q / %q in texts=%v", defaultApproveCaps, defaultDenyCaps, tt.Texts())
	}

	// Unmodified 1 / 2 when focus is outside approvalDock must NOT resolve the approval.
	tt.Key(0, myui.Key1)
	tt.Key(0, myui.Key2)
	settleFrames(tt)
	if app.pendingApprovalPeek() == nil {
		t.Fatal("unmodified 1/2 outside approvalDock must not resolve pending approval")
	}

	// Open Settings -> Shortcuts: approval shortcuts are customizable (no static "1 / 2" row).
	app.visitSettings(settingsSecShortcuts)
	settleFrames(tt)
	if slices.Contains(tt.Texts(), "1 / 2") {
		t.Fatalf("expected static '1 / 2' row removed from settings; texts=%v", tt.Texts())
	}

	// Record a custom shortcut (Cmd+Shift+Y) for Approve pending request.
	approveLabel := shortcutSpecByID[shortcutApproveAction].Label(LangZH)
	if err := tt.Click(approveLabel + " 快捷键"); err != nil {
		t.Fatalf("click approve shortcut recorder: %v", err)
	}
	settleFrames(tt)
	// Plain '1' is rejected.
	tt.Key(0, myui.Key1)
	settleFrames(tt)
	if app.recordingShortcutID.Peek() != shortcutApproveAction {
		t.Fatal("expected recorder to stay active after plain '1'")
	}
	// Conflicting deny combo Cmd+Shift+2 is rejected.
	tt.Key(myui.Cmd|myui.Shift, myui.Key2)
	settleFrames(tt)
	if app.recordingShortcutID.Peek() != shortcutApproveAction {
		t.Fatal("expected recorder to stay active after conflicting Cmd+Shift+2")
	}
	// Valid combo Cmd+Shift+Y is saved.
	customApprove := shortcutBinding{Mods: myui.Cmd | myui.Shift, Key: myui.KeyY}
	tt.Key(customApprove.Mods, customApprove.Key)
	settleFrames(tt)
	if savedPrefs.Keybindings[shortcutApproveAction] != "cmd+shift+y" {
		t.Fatalf("expected saved approve_action=cmd+shift+y, got %+v", savedPrefs.Keybindings)
	}

	// Leave settings: approvalDock keycap updates live, old Cmd+Shift+1 is ignored, new Cmd+Shift+Y approves.
	app.leaveSettings()
	settleFrames(tt)
	customApproveCaps := shortcutKeycaps(customApprove)
	if !slices.Contains(tt.Texts(), customApproveCaps) {
		t.Fatalf("expected updated approval keycap %q in texts=%v", customApproveCaps, tt.Texts())
	}
	tt.Key(myui.Cmd|myui.Shift, myui.Key1)
	settleFrames(tt)
	if app.pendingApprovalPeek() == nil {
		t.Fatal("old Cmd+Shift+1 must not approve after remapping to Cmd+Shift+Y")
	}
	tt.Key(customApprove.Mods, customApprove.Key)
	waitForUI(t, tt, 2*time.Second, "remapped approve shortcut resolves approval", func() bool {
		return app.pendingApprovalPeek() == nil
	})
	settleFrames(tt)

	// Resetting approve shortcut restores default binding.
	app.visitSettings(settingsSecShortcuts)
	settleFrames(tt)
	if err := tt.Click("重置 " + approveLabel); err != nil {
		t.Fatalf("click reset approve shortcut: %v", err)
	}
	settleFrames(tt)
	if _, stillSet := app.appPrefs.Peek().Keybindings[shortcutApproveAction]; stillSet {
		t.Fatalf("expected approve_action override cleared after reset, got %+v", app.appPrefs.Peek().Keybindings)
	}

	assertNoReactiveViolations(t, tt)
}

func TestApprovalDockAndProjectTrustFocusScopedSingleKeys(t *testing.T) {
	t.Run("approvalDock responds to unmodified 1 only when focused", func(t *testing.T) {
		mock := client.NewMockClient(client.MockOptions{})
		app := NewApp(mock, Options{Lang: LangEN})
		tt := newUITester(t, app.View, 1280, 820)
		defer tt.Close()
		settleFrames(tt)

		if app.pendingApprovalPeek() == nil {
			t.Fatal("expected initial pending approval")
		}
		// Focus outside approvalDock (e.g. composer or unfocused): unmodified 1/2 ignored.
		if err := tt.Focus("Message composer"); err != nil {
			t.Fatalf("focus composer: %v", err)
		}
		settleFrames(tt)
		tt.Key(0, myui.Key1)
		tt.Key(0, myui.Key2)
		settleFrames(tt)
		if app.pendingApprovalPeek() == nil {
			t.Fatal("unmodified 1/2 in composer must not resolve approval")
		}

		// Repeated global approval shortcut must be ignored (prevents approving queued requests on key hold).
		tt.KeyRepeat(myui.Cmd|myui.Shift, myui.Key1)
		tt.KeyRepeat(myui.Cmd|myui.Shift, myui.Key2)
		settleFrames(tt)
		if app.pendingApprovalPeek() == nil {
			t.Fatal("key-repeat on global approve/deny shortcut must not resolve approval")
		}

		// Move focus onto the approval card button: unmodified 1 now resolves approval.
		if err := tt.Focus(app.strPeek().ApproveYes); err != nil {
			t.Fatalf("focus ApproveYes: %v", err)
		}
		settleFrames(tt)
		tt.Key(0, myui.Key1)
		waitForUI(t, tt, 2*time.Second, "focused approvalDock Key1 approves", func() bool {
			return app.pendingApprovalPeek() == nil
		})
		assertNoReactiveViolations(t, tt)
	})

	t.Run("projectTrustDock blocks unfocused 1/2 and accepts focused 2 or global Cmd+Shift+2", func(t *testing.T) {
		mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
		app := NewApp(mock, Options{Lang: LangEN})
		hostID := app.activeHost.Peek()
		ws := app.workspacesByH.Peek()[hostID][0]
		app.projectTrustAsk.Set(projectTrustAsk{
			HostID:      hostID,
			HostName:    "Local",
			WorkspaceID: ws.ID,
			Name:        ws.Name,
			Path:        ws.RootPath,
			Found:       "Found .pi/mcp.json",
		})
		tt := newUITester(t, app.View, 1280, 820)
		defer tt.Close()
		settleFrames(tt)

		// Move focus outside projectTrustDock to composer: unmodified 1/2 must NOT resolve trust.
		if err := tt.Focus("Message composer"); err != nil {
			t.Fatalf("focus composer: %v", err)
		}
		settleFrames(tt)
		tt.Key(0, myui.Key1)
		tt.Key(0, myui.Key2)
		settleFrames(tt)
		if app.projectTrustAsk.Peek() == (projectTrustAsk{}) {
			t.Fatal("unmodified 1/2 outside projectTrustDock must not resolve project trust")
		}

		// Global Cmd+Shift+2 resolves project trust even while focus is outside the card.
		tt.Key(myui.Cmd|myui.Shift, myui.Key2)
		waitForUI(t, tt, 2*time.Second, "global Cmd+Shift+2 resolves project trust", func() bool {
			return app.projectTrustAsk.Peek() == (projectTrustAsk{})
		})
		assertNoReactiveViolations(t, tt)
	})
}
