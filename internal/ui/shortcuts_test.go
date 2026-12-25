package ui

import (
	"runtime"
	"slices"
	"strings"
	"testing"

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
