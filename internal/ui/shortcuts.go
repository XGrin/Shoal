package ui

import (
	"runtime"
	"strings"

	"github.com/XGrin/Shoal/internal/client"
	myui "github.com/egoist/mygo/ui"
)

const (
	shortcutSearch          = "search"
	shortcutFind            = "find"
	shortcutNewSession      = "new_session"
	shortcutAddProject      = "add_project"
	shortcutPinSession      = "pin_session"
	shortcutToggleSidebar   = "toggle_sidebar"
	shortcutToggleInspector = "toggle_inspector"
	shortcutSaveFile        = "save_file"
	shortcutSplitRight      = "split_right"
	shortcutSplitBelow      = "split_below"
	shortcutCloseSplitPane  = "close_split_pane"
	shortcutSettings        = "settings"
	shortcutOverview        = "overview"
	shortcutHistoryBack     = "history_back"
	shortcutHistoryForward  = "history_forward"
	shortcutApproveAction   = "approve_action"
	shortcutDenyAction      = "deny_action"
)

// shortcutBinding is a comparable key combination used both as the DynamicOn
// cache key for reactive myui.Shortcut registration and for conflict detection.
type shortcutBinding struct {
	Mods myui.Modifiers
	Key  myui.Key
}

type shortcutOverlayPolicy uint8

const (
	// shortcutBlockAllOverlays is the default policy: block when any modal,
	// settings page, mobile inspector, or shortcut recording is active.
	shortcutBlockAllOverlays shortcutOverlayPolicy = iota
	// shortcutAllowSettings allows the shortcut when only the settings overlay
	// is open (still blocked by high-priority modals, mobile inspector, or recording).
	// Note: MyGo modal layers (such as mobile.Sheet) suspend window shortcuts
	// registered on lower layers (View() root / sidebar), so any shortcut that
	// should also work inside mobileSettings (e.g. shortcutSettings) must be
	// explicitly bound inside that sheet; history shortcuts apply to desktop/tablet
	// settings only.
	shortcutAllowSettings
	// shortcutAllowMobileInspector allows the shortcut when the mobile inspector
	// sheet is open (still blocked by high-priority modals, settings, or recording).
	// Because mobileInspector is a modal sheet, shortcuts using this policy must
	// also be bound inside the mobileInspector sheet subtree.
	shortcutAllowMobileInspector
)

type shortcutSpec struct {
	ID            string
	Default       shortcutBinding
	Label         func(Lang) string
	OverlayPolicy shortcutOverlayPolicy
}

type shortcutRecordFeedback struct {
	ActionID string
	Message  string
}

var shortcutRegistry = []shortcutSpec{
	{
		ID:            shortcutSearch,
		Default:       shortcutBinding{Mods: myui.Cmd, Key: myui.KeyK},
		Label:         func(l Lang) string { return stringsFor(l).Search },
		OverlayPolicy: shortcutBlockAllOverlays,
	},
	{
		ID:            shortcutFind,
		Default:       shortcutBinding{Mods: myui.Cmd, Key: myui.KeyF},
		Label:         func(l Lang) string { return findTitleCopy[l] },
		OverlayPolicy: shortcutBlockAllOverlays,
	},
	{
		ID:            shortcutNewSession,
		Default:       shortcutBinding{Mods: myui.Cmd, Key: myui.KeyN},
		Label:         func(l Lang) string { return stringsFor(l).NewSession },
		OverlayPolicy: shortcutBlockAllOverlays,
	},
	{
		ID:            shortcutAddProject,
		Default:       shortcutBinding{Mods: myui.Cmd | myui.Shift, Key: myui.KeyN},
		Label:         func(l Lang) string { return stringsFor(l).AddProject },
		OverlayPolicy: shortcutBlockAllOverlays,
	},
	{
		ID:            shortcutPinSession,
		Default:       shortcutBinding{Mods: myui.Cmd | myui.Shift, Key: myui.KeyP},
		Label:         func(l Lang) string { return [2]string{"置顶当前会话", "Pin active session"}[l] },
		OverlayPolicy: shortcutBlockAllOverlays,
	},
	{
		ID:            shortcutToggleSidebar,
		Default:       shortcutBinding{Mods: myui.Cmd, Key: myui.KeyB},
		Label:         func(l Lang) string { return stringsFor(l).SidebarToggle },
		OverlayPolicy: shortcutBlockAllOverlays,
	},
	{
		ID:            shortcutToggleInspector,
		Default:       shortcutBinding{Mods: myui.Cmd, Key: myui.KeyI},
		Label:         func(l Lang) string { return stringsFor(l).InspectorToggle },
		OverlayPolicy: shortcutBlockAllOverlays,
	},
	{
		ID:            shortcutSaveFile,
		Default:       shortcutBinding{Mods: myui.Cmd, Key: myui.KeyS},
		Label:         func(l Lang) string { return [2]string{"保存文件", "Save file"}[l] },
		OverlayPolicy: shortcutAllowMobileInspector,
	},
	{
		ID:            shortcutSplitRight,
		Default:       shortcutBinding{Mods: myui.Cmd, Key: myui.KeyD},
		Label:         func(l Lang) string { return splitRightActionCopy[l] },
		OverlayPolicy: shortcutBlockAllOverlays,
	},
	{
		ID:            shortcutSplitBelow,
		Default:       shortcutBinding{Mods: myui.Cmd | myui.Shift, Key: myui.KeyD},
		Label:         func(l Lang) string { return splitBelowActionCopy[l] },
		OverlayPolicy: shortcutBlockAllOverlays,
	},
	{
		ID:            shortcutCloseSplitPane,
		Default:       shortcutBinding{Mods: myui.Cmd, Key: myui.KeyW},
		Label:         func(l Lang) string { return splitClosePaneCopy[l] },
		OverlayPolicy: shortcutBlockAllOverlays,
	},
	{
		ID:            shortcutSettings,
		Default:       shortcutBinding{Mods: myui.Cmd, Key: myui.KeyComma},
		Label:         func(l Lang) string { return stringsFor(l).Settings },
		OverlayPolicy: shortcutAllowSettings,
	},
	{
		ID:            shortcutOverview,
		Default:       shortcutBinding{Mods: myui.Cmd | myui.Shift, Key: myui.KeyO},
		Label:         func(l Lang) string { return overviewTitleCopy[l] },
		OverlayPolicy: shortcutAllowSettings,
	},
	{
		ID:            shortcutHistoryBack,
		Default:       shortcutBinding{Mods: myui.Cmd, Key: myui.KeyBracketLeft},
		Label:         func(l Lang) string { return sideBack[l] },
		OverlayPolicy: shortcutAllowSettings,
	},
	{
		ID:            shortcutHistoryForward,
		Default:       shortcutBinding{Mods: myui.Cmd, Key: myui.KeyBracketRight},
		Label:         func(l Lang) string { return sideForward[l] },
		OverlayPolicy: shortcutAllowSettings,
	},
	{
		ID:            shortcutApproveAction,
		Default:       shortcutBinding{Mods: myui.Cmd | myui.Shift, Key: myui.Key1},
		Label:         func(l Lang) string { return [2]string{"允许待审批操作", "Approve pending request"}[l] },
		OverlayPolicy: shortcutBlockAllOverlays,
	},
	{
		ID:            shortcutDenyAction,
		Default:       shortcutBinding{Mods: myui.Cmd | myui.Shift, Key: myui.Key2},
		Label:         func(l Lang) string { return [2]string{"拒绝待审批操作", "Deny pending request"}[l] },
		OverlayPolicy: shortcutBlockAllOverlays,
	},
}

var shortcutSpecByID = func() map[string]shortcutSpec {
	m := make(map[string]shortcutSpec, len(shortcutRegistry))
	for _, spec := range shortcutRegistry {
		m[spec.ID] = spec
	}
	return m
}()

type shortcutKeyMeta struct {
	key    myui.Key
	token  string
	keycap string
}

var shortcutKeyTable = []shortcutKeyMeta{
	{myui.KeyA, "a", "A"}, {myui.KeyB, "b", "B"}, {myui.KeyC, "c", "C"}, {myui.KeyD, "d", "D"},
	{myui.KeyE, "e", "E"}, {myui.KeyF, "f", "F"}, {myui.KeyG, "g", "G"}, {myui.KeyH, "h", "H"},
	{myui.KeyI, "i", "I"}, {myui.KeyJ, "j", "J"}, {myui.KeyK, "k", "K"}, {myui.KeyL, "l", "L"},
	{myui.KeyM, "m", "M"}, {myui.KeyN, "n", "N"}, {myui.KeyO, "o", "O"}, {myui.KeyP, "p", "P"},
	{myui.KeyQ, "q", "Q"}, {myui.KeyR, "r", "R"}, {myui.KeyS, "s", "S"}, {myui.KeyT, "t", "T"},
	{myui.KeyU, "u", "U"}, {myui.KeyV, "v", "V"}, {myui.KeyW, "w", "W"}, {myui.KeyX, "x", "X"},
	{myui.KeyY, "y", "Y"}, {myui.KeyZ, "z", "Z"},
	{myui.Key0, "0", "0"}, {myui.Key1, "1", "1"}, {myui.Key2, "2", "2"}, {myui.Key3, "3", "3"},
	{myui.Key4, "4", "4"}, {myui.Key5, "5", "5"}, {myui.Key6, "6", "6"}, {myui.Key7, "7", "7"},
	{myui.Key8, "8", "8"}, {myui.Key9, "9", "9"},
	{myui.KeyF1, "f1", "F1"}, {myui.KeyF2, "f2", "F2"}, {myui.KeyF3, "f3", "F3"}, {myui.KeyF4, "f4", "F4"},
	{myui.KeyF5, "f5", "F5"}, {myui.KeyF6, "f6", "F6"}, {myui.KeyF7, "f7", "F7"}, {myui.KeyF8, "f8", "F8"},
	{myui.KeyF9, "f9", "F9"}, {myui.KeyF10, "f10", "F10"}, {myui.KeyF11, "f11", "F11"}, {myui.KeyF12, "f12", "F12"},
	{myui.KeyMinus, "minus", "-"},
	{myui.KeyEqual, "equal", "="},
	{myui.KeyComma, "comma", ","},
	{myui.KeyPeriod, "period", "."},
	{myui.KeySlash, "slash", "/"},
	{myui.KeySemicolon, "semicolon", ";"},
	{myui.KeyQuote, "quote", "'"},
	{myui.KeyBracketLeft, "bracketleft", "["},
	{myui.KeyBracketRight, "bracketright", "]"},
	{myui.KeyBackslash, "backslash", `\`},
	{myui.KeyBackquote, "backquote", "`"},
	{myui.KeyEnter, "enter", "↵"},
	{myui.KeyBackspace, "backspace", "⌫"},
	{myui.KeyTab, "tab", "⇥"},
	{myui.KeySpace, "space", "Space"},
	{myui.KeyDelete, "delete", "Del"},
	{myui.KeyInsert, "insert", "Ins"},
	{myui.KeyHome, "home", "Home"},
	{myui.KeyEnd, "end", "End"},
	{myui.KeyPageUp, "pageup", "PgUp"},
	{myui.KeyPageDown, "pagedown", "PgDn"},
	{myui.KeyLeft, "left", "←"},
	{myui.KeyRight, "right", "→"},
	{myui.KeyUp, "up", "↑"},
	{myui.KeyDown, "down", "↓"},
}

var (
	shortcutMetaByKey = func() map[myui.Key]shortcutKeyMeta {
		m := make(map[myui.Key]shortcutKeyMeta, len(shortcutKeyTable))
		for _, meta := range shortcutKeyTable {
			m[meta.key] = meta
		}
		return m
	}()
	shortcutMetaByToken = func() map[string]shortcutKeyMeta {
		m := make(map[string]shortcutKeyMeta, len(shortcutKeyTable))
		for _, meta := range shortcutKeyTable {
			m[meta.token] = meta
		}
		return m
	}()
)

func isFunctionKey(k myui.Key) bool {
	return k >= myui.KeyF1 && k <= myui.KeyF12
}

func isValidShortcutBinding(b shortcutBinding) bool {
	if _, ok := shortcutMetaByKey[b.Key]; !ok {
		return false
	}
	nonShift := b.Mods &^ myui.Shift
	return nonShift != 0 || isFunctionKey(b.Key)
}

// formatShortcutCombo serializes a binding into the portable canonical string
// stored in AppPrefs.Keybindings (mapping the platform's myui.Cmd to "cmd").
func formatShortcutCombo(b shortcutBinding) string {
	meta, ok := shortcutMetaByKey[b.Key]
	if !ok {
		return ""
	}
	mods := b.Mods
	hasCmd := mods&myui.Cmd != 0
	mods &^= myui.Cmd

	parts := make([]string, 0, 5)
	if hasCmd {
		parts = append(parts, "cmd")
	}
	if mods&myui.Ctrl != 0 {
		parts = append(parts, "ctrl")
	}
	if mods&myui.Alt != 0 {
		parts = append(parts, "alt")
	}
	if mods&myui.Shift != 0 {
		parts = append(parts, "shift")
	}
	if mods&myui.Super != 0 {
		parts = append(parts, "super")
	}
	parts = append(parts, meta.token)
	return strings.Join(parts, "+")
}

// parseShortcutCombo parses a persisted combo string into a platform binding.
func parseShortcutCombo(raw string) (shortcutBinding, bool) {
	norm, ok := client.NormalizeKeybinding(raw)
	if !ok {
		return shortcutBinding{}, false
	}
	parts := strings.Split(norm, "+")
	var mods myui.Modifiers
	var key myui.Key
	for _, tok := range parts {
		switch tok {
		case "cmd":
			mods |= myui.Cmd
		case "ctrl":
			mods |= myui.Ctrl
		case "alt":
			mods |= myui.Alt
		case "shift":
			mods |= myui.Shift
		case "super":
			mods |= myui.Super
		default:
			meta, found := shortcutMetaByToken[tok]
			if !found {
				return shortcutBinding{}, false
			}
			key = meta.key
		}
	}
	b := shortcutBinding{Mods: mods, Key: key}
	if !isValidShortcutBinding(b) {
		return shortcutBinding{}, false
	}
	return b, true
}

// shortcutKeycaps formats a binding into space-separated keycap labels for
// keycapBadge / rheaKbd following platform conventions.
func shortcutKeycaps(b shortcutBinding) string {
	meta, ok := shortcutMetaByKey[b.Key]
	if !ok {
		return ""
	}
	parts := make([]string, 0, 5)
	if myui.Cmd == myui.Super {
		if b.Mods&myui.Ctrl != 0 {
			parts = append(parts, "⌃")
		}
		if b.Mods&myui.Alt != 0 {
			parts = append(parts, "⌥")
		}
		if b.Mods&myui.Shift != 0 {
			parts = append(parts, "⇧")
		}
		if b.Mods&myui.Super != 0 {
			parts = append(parts, "⌘")
		}
	} else {
		if b.Mods&myui.Ctrl != 0 {
			parts = append(parts, "Ctrl")
		}
		if b.Mods&myui.Alt != 0 {
			parts = append(parts, "Alt")
		}
		if b.Mods&myui.Shift != 0 {
			parts = append(parts, "Shift")
		}
		if b.Mods&myui.Super != 0 {
			parts = append(parts, "Super")
		}
	}
	parts = append(parts, meta.keycap)
	return strings.Join(parts, " ")
}

func effectiveBindingFromPrefs(prefs client.AppPrefs, actionID string) shortcutBinding {
	spec, ok := shortcutSpecByID[actionID]
	if !ok {
		return shortcutBinding{}
	}
	if raw, hasOverride := prefs.Keybindings[actionID]; hasOverride {
		if parsed, valid := parseShortcutCombo(raw); valid {
			return parsed
		}
	}
	return spec.Default
}

func isShortcutCustomized(prefs client.AppPrefs, actionID string) bool {
	spec, ok := shortcutSpecByID[actionID]
	if !ok {
		return false
	}
	return effectiveBindingFromPrefs(prefs, actionID) != spec.Default
}

func customShortcutCountFromPrefs(prefs client.AppPrefs) int {
	n := 0
	for _, spec := range shortcutRegistry {
		if effectiveBindingFromPrefs(prefs, spec.ID) != spec.Default {
			n++
		}
	}
	return n
}

var reservedSystemOrEditCopy = [2]string{"系统 / 文本编辑保留", "System / text editing"}

// isReservedBinding reports whether b is reserved by built-in non-customizable
// shortcuts (Cmd+1..9, non-macOS Alt+Left/Right), text editing chords
// (Cmd/Ctrl+A/C/X/V/Z, Cmd/Ctrl+Shift+Z), or OS-level hotkeys
// (macOS Cmd+Q/H/M/Tab/Space, Alt+F4, Alt+Tab).
func isReservedBinding(b shortcutBinding, lang Lang) (string, bool) {
	if b.Mods == myui.Cmd && b.Key >= myui.Key1 && b.Key <= myui.Key9 {
		return splitFocusPaneCopy[lang], true
	}
	if runtime.GOOS != "darwin" && runtime.GOOS != "ios" && b.Mods == myui.Alt {
		switch b.Key {
		case myui.KeyLeft:
			return sideBack[lang], true
		case myui.KeyRight:
			return sideForward[lang], true
		}
	}
	if b.Mods == myui.Cmd || b.Mods == myui.Ctrl {
		switch b.Key {
		case myui.KeyA, myui.KeyC, myui.KeyX, myui.KeyV, myui.KeyZ:
			return reservedSystemOrEditCopy[lang], true
		}
	}
	if (b.Mods == myui.Cmd|myui.Shift || b.Mods == myui.Ctrl|myui.Shift) && b.Key == myui.KeyZ {
		return reservedSystemOrEditCopy[lang], true
	}
	if b.Mods == myui.Super {
		switch b.Key {
		case myui.KeyQ, myui.KeyH, myui.KeyM, myui.KeyTab, myui.KeySpace:
			return reservedSystemOrEditCopy[lang], true
		}
	}
	if b.Mods == myui.Alt {
		switch b.Key {
		case myui.KeyF4, myui.KeyTab:
			return reservedSystemOrEditCopy[lang], true
		}
	}
	return "", false
}

// findShortcutConflict returns the conflicting action's label (in lang) if
// candidate is already used by another customizable action or a reserved
// built-in, text-editing, or OS-level shortcut.
func findShortcutConflict(prefs client.AppPrefs, actionID string, candidate shortcutBinding, lang Lang) (string, bool) {
	for _, spec := range shortcutRegistry {
		if spec.ID == actionID {
			continue
		}
		if effectiveBindingFromPrefs(prefs, spec.ID) == candidate {
			return spec.Label(lang), true
		}
	}
	if owner, reserved := isReservedBinding(candidate, lang); reserved {
		return owner, true
	}
	return "", false
}

func (a *App) effectiveShortcutKeycaps(actionID string) string {
	return shortcutKeycaps(effectiveBindingFromPrefs(a.shellApp().appPrefs.Get(), actionID))
}

func (a *App) effectiveShortcutKeycapsPeek(actionID string) string {
	return shortcutKeycaps(effectiveBindingFromPrefs(a.shellApp().appPrefs.Peek(), actionID))
}

func (a *App) stopShortcutRecording() {
	shell := a.shellApp()
	if shell.recordingShortcutID.Peek() != "" {
		shell.recordingShortcutID.Set("")
	}
	if shell.shortcutRecordHint.Peek() != (shortcutRecordFeedback{}) {
		shell.shortcutRecordHint.Set(shortcutRecordFeedback{})
	}
}

func (a *App) setShortcutOverride(actionID string, b shortcutBinding) {
	spec, ok := shortcutSpecByID[actionID]
	if !ok || !isValidShortcutBinding(b) {
		return
	}
	combo := formatShortcutCombo(b)
	if combo == "" {
		return
	}
	a.updateAppPrefs(func(p *client.AppPrefs) {
		if b == spec.Default {
			if p.Keybindings != nil {
				delete(p.Keybindings, actionID)
			}
			return
		}
		if p.Keybindings == nil {
			p.Keybindings = make(map[string]string)
		}
		p.Keybindings[actionID] = combo
	})
}

func (a *App) resetShortcut(actionID string) {
	a.stopShortcutRecording()
	a.updateAppPrefs(func(p *client.AppPrefs) {
		if p.Keybindings != nil {
			delete(p.Keybindings, actionID)
		}
	})
}

func (a *App) resetAllShortcuts() {
	a.stopShortcutRecording()
	a.updateAppPrefs(func(p *client.AppPrefs) {
		p.Keybindings = nil
	})
}

// shortcutBlockedByOverlay reports whether a global shortcut governed by policy
// must be suppressed due to active shortcut recording or an open overlay.
func (a *App) shortcutBlockedByOverlay(policy shortcutOverlayPolicy) bool {
	shell := a.shellApp()
	if shell.recordingShortcutID.Peek() != "" {
		return true
	}
	switch policy {
	case shortcutAllowSettings:
		return shell.hasBlockingModal() || shell.mobileInspector.Peek()
	case shortcutAllowMobileInspector:
		return shell.hasBlockingModal() || shell.hasSettingsOverlay()
	default:
		return shell.hasBlockingOverlay()
	}
}

// bindShortcut registers a window shortcut for actionID that reactively
// re-binds whenever the effective keybinding changes in AppPrefs and enforces
// the action's declared overlay policy.
func (a *App) bindShortcut(actionID string, fn func()) {
	shell := a.shellApp()
	policy := shortcutSpecByID[actionID].OverlayPolicy
	myui.DynamicOn(func() shortcutBinding {
		return effectiveBindingFromPrefs(shell.appPrefs.Get(), actionID)
	}, func(b shortcutBinding) {
		myui.Shortcut(b.Mods, b.Key, func() {
			if a.shortcutBlockedByOverlay(policy) {
				return
			}
			fn()
		})
	})
}
