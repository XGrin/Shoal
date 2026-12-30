package ui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestA11yFileTabCloseFocusRevealAndKeyboardClose(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	fc := newEditableFilesClient(mc, map[string]*editableRepoFile{
		"a.go": {content: "package a\nfunc Alpha() {}\n", encoding: "utf-8"},
		"b.go": {content: "package b\nfunc Beta() {}\n", encoding: "utf-8"},
	})
	a := NewApp(fc, Options{Lang: LangEN})
	a.selectSession(client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}, false)
	a.inspectorOpen.Set(true)
	a.inspectorTab.Set(1)

	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	a.openWorkspaceFile("a.go")
	waitForUI(t, tt, 2*time.Second, "a.go loaded", func() bool {
		return tt.HasText("Close a.go")
	})
	a.openWorkspaceFile("b.go")
	waitForUI(t, tt, 2*time.Second, "b.go active", func() bool {
		return tt.HasText("Close b.go")
	})
	// Move pointer away from the tab strip so a.go is inactive and unhovered.
	tt.MoveTo(myui.Point{X: 2, Y: 2})
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)

	// Inactive tab close button is mounted in focus tree but hidden (opacity 0) when idle.
	idlePixels := captureButtonPixels(t, tt, "Close a.go")
	if pixelsHaveVariation(idlePixels) {
		t.Fatal("inactive file tab close button should be opacity 0 when idle")
	}

	// Keyboard focus reveals the close button (opacity 1 + focus ring) and Enter closes the tab.
	if err := tt.Focus("Close a.go"); err != nil {
		t.Fatalf("focus Close a.go: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if !pixelsHaveVariation(captureButtonPixels(t, tt, "Close a.go")) {
		t.Fatal("inactive file tab close button should become visible on keyboard focus")
	}

	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if _, ok := tt.Find("Close a.go"); ok {
		t.Fatal("pressing Enter on focused inactive tab close button did not close a.go")
	}
}

func TestA11ySidebarFocusRevealPlusAndArchive(t *testing.T) {
	now := time.Now()
	shoalWS := client.Workspace{ID: "ws-shoal", Name: "Shoal"}
	activeSess := client.Session{
		ID: "s-active", HostID: "local-mac", WorkspaceID: shoalWS.ID,
		Title: "Active Desktop Session", Provider: client.ProviderCodex,
		State: client.SessionIdle, UpdatedAt: now,
	}
	idleSess := client.Session{
		ID: "s-idle", HostID: "local-mac", WorkspaceID: shoalWS.ID,
		Title: "Keyboard Archive Target", Provider: client.ProviderCodex,
		State: client.SessionIdle, UpdatedAt: now.Add(-time.Minute),
	}

	base := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	c := &benchSidebarClient{
		Client:   base,
		hostID:   "local-mac",
		sessions: []client.Session{activeSess, idleSess},
	}
	a := NewApp(c, Options{Lang: LangEN})
	a.sidebarPrefs.Set(client.SidebarPrefs{
		Recent:       false,
		ProjectFirst: true,
		HideDevice:   true,
		ShowArchived: true,
	})
	a.selectSession(activeSess.Key(), false)
	tt := newUITester(t, a.View, 1200, 780)
	defer tt.Close()
	tt.MoveTo(myui.Point{X: 1180, Y: 10})
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)

	// 1. Project header '+' button is invisible at rest, becomes visible on keyboard focus, and activates on Enter.
	if pixelsHaveVariation(captureButtonPixels(t, tt, "New session · Shoal")) {
		t.Fatal("desktop Shoal '+' button should be invisible before hover/focus")
	}
	if err := tt.Focus("New session · Shoal"); err != nil {
		t.Fatalf("focus Shoal '+': %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if !pixelsHaveVariation(captureButtonPixels(t, tt, "New session · Shoal")) {
		t.Fatal("desktop Shoal '+' button should become visible on keyboard focus")
	}

	// 2. Session Archive button reveals on keyboard focus and archives on Enter.
	idleArchivePixels := captureButtonPixels(t, tt, "Archive · Keyboard Archive Target")
	if err := tt.Focus("Archive · Keyboard Archive Target"); err != nil {
		t.Fatalf("focus Archive button: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if slices.Equal(idleArchivePixels, captureButtonPixels(t, tt, "Archive · Keyboard Archive Target")) {
		t.Fatal("desktop Archive button should visibly reveal on keyboard focus")
	}
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if !slices.Contains(a.sidebarPrefs.Peek().Archived, idleSess.Key()) {
		t.Fatal("pressing Enter on focused Archive button did not archive session")
	}

	// 3. Expand Archived shelf, focus Unarchive button, and restore with Space.
	if err := tt.Click("Archived"); err != nil {
		t.Fatalf("open Archived shelf: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if err := tt.Focus("Unarchive · Keyboard Archive Target"); err != nil {
		t.Fatalf("focus Unarchive button: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	tt.Key(0, myui.KeySpace)
	settleFrames(tt)
	if slices.Contains(a.sidebarPrefs.Peek().Archived, idleSess.Key()) {
		t.Fatal("pressing Space on focused Unarchive button did not unarchive session")
	}
}

func TestA11yTranscriptCopyAndQuoteReplyKeyboard(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	a := NewApp(mc, Options{Lang: LangEN})
	sess := client.Session{
		ID:          "sess-a11y-msg",
		HostID:      "local-mac",
		WorkspaceID: "ws-shoal",
		Title:       "Transcript A11y",
		Provider:    client.ProviderCodex,
		State:       client.SessionIdle,
	}
	a.activeKey.Set(sess.Key())
	a.activeSess.Set(sess)
	asstRow := newTranscriptRow(client.Item{
		ID:        "asst-a11y",
		TurnID:    "turn-1",
		Kind:      client.ItemAssistantMessage,
		Markdown:  "Keyboard accessible assistant response.",
		Streaming: false,
		CreatedAt: time.Now(),
	})
	a.setTranscriptRows([]*transcriptRow{asstRow})

	tt := newUITester(t, a.View, 1160, 760)
	defer tt.Close()
	tt.MoveTo(myui.Point{X: 1140, Y: 10})
	tt.Advance(500 * time.Millisecond)
	settleFrames(tt)

	// Idle desktop hides Copy and Quote reply visually while keeping them in focus tree.
	if pixelsHaveVariation(captureButtonPixels(t, tt, "Copy message")) {
		t.Fatal("Copy message button should be invisible when idle on desktop")
	}
	if pixelsHaveVariation(captureButtonPixels(t, tt, "Quote reply")) {
		t.Fatal("Quote reply button should be invisible when idle on desktop")
	}

	// Keyboard focus reveals Copy message and Enter copies the message text.
	if err := tt.Focus("Copy message"); err != nil {
		t.Fatalf("focus Copy message: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if !pixelsHaveVariation(captureButtonPixels(t, tt, "Copy message")) {
		t.Fatal("Copy message button should become visible on keyboard focus")
	}
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if got := tt.Clipboard(); got != "Keyboard accessible assistant response." {
		t.Fatalf("clipboard = %q, want assistant response", got)
	}

	// Keyboard focus reveals Quote reply, Enter opens quoteSelectionPopover, and Quote adds chip.
	if err := tt.Focus("Quote reply"); err != nil {
		t.Fatalf("focus Quote reply: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if !pixelsHaveVariation(captureButtonPixels(t, tt, "Quote reply")) {
		t.Fatal("Quote reply button should become visible on keyboard focus")
	}
	tt.Key(0, myui.KeyEnter)
	waitForUI(t, tt, 2*time.Second, "quote selection popover open", func() bool {
		return tt.HasExactText("Quote") && tt.HasExactText("Reply")
	})
	if err := tt.Focus("Quote"); err != nil {
		t.Fatalf("focus Quote button in popover: %v", err)
	}
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	qs := a.compose.quotes.Peek()
	if len(qs) != 1 || qs[0].kind != quoteReply || qs[0].text != "Keyboard accessible assistant response." {
		t.Fatalf("expected quoteReply chip from keyboard Quote reply, got %+v", qs)
	}
}

func TestA11yGitWideDiscardFocusRevealAndKeyboard(t *testing.T) {
	const file = "example.go"
	g := newPanelGitState(false)
	changes := myui.NewSignalFunc([]protocol.Change{{Path: file, Status: "M", Added: 2, Deleted: 1}}, nil)
	var discarded int
	p := &workspacePanel{panelTarget: panelTarget{lang: LangEN}}
	tt := newUITester(t, func() {
		p.renderChangeGroup(g, myui.NewMemoFunc(changes.Get, nil), true,
			func(protocol.Change) {}, func(protocol.Change) {}, func(protocol.Change) { discarded++ })
	}, 360, 200)
	defer tt.Close()
	tt.MoveTo(myui.Point{X: 350, Y: 190})
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)

	label := "Discard changes " + file
	if _, ok := tt.Find(label); !ok {
		t.Fatal("wide-mode Discard button should stay mounted in focus tree")
	}
	if pixelsHaveVariation(captureButtonPixels(t, tt, label)) {
		t.Fatal("wide-mode Discard button should be invisible (opacity 0) when idle")
	}
	if err := tt.Focus(label); err != nil {
		t.Fatalf("focus %q: %v", label, err)
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if !pixelsHaveVariation(captureButtonPixels(t, tt, label)) {
		t.Fatal("wide-mode Discard button should become visible on keyboard focus")
	}
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if discarded != 1 {
		t.Fatalf("discarded = %d, want 1 after pressing Enter on focused Discard button", discarded)
	}
}

func TestA11yFileEditorKeyboardAndToolbarQuote(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	fc := newEditableFilesClient(mc, map[string]*editableRepoFile{
		"main.go": {content: "package main\nfunc Hello() string { return \"hi\" }\n", encoding: "utf-8"},
	})
	a := NewApp(fc, Options{Lang: LangEN})
	a.selectSession(client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}, false)
	a.inspectorOpen.Set(true)
	a.inspectorTab.Set(1)

	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	a.openWorkspaceFile("main.go")
	waitForUI(t, tt, 2*time.Second, "main.go toolbar ready", func() bool {
		return tt.HasText("More file actions")
	})
	settleFrames(tt)

	// 1. Single-pointer More menu item opens file quote popup for caret line and submits quote.
	if err := tt.Click("More file actions"); err != nil {
		t.Fatalf("click More file actions: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "quote menu item ready", func() bool {
		return tt.HasText("Quote line or selection")
	})
	if err := tt.Click("Quote line or selection"); err != nil {
		t.Fatalf("click Quote line or selection: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "file quote popup from toolbar", func() bool {
		return tt.HasExactText("Quote") && tt.HasExactText("Comment")
	})
	if err := tt.Click("Quote"); err != nil {
		t.Fatalf("click Quote in file popup: %v", err)
	}
	settleFrames(tt)
	qs := a.compose.quotes.Peek()
	if len(qs) != 1 || qs[0].kind != quoteFileLines || qs[0].sourceFile != "main.go" || qs[0].startLine != 1 {
		t.Fatalf("unexpected file quote from toolbar button: %+v", qs)
	}

	// 2. Keyboard Cmd+Shift+L inside the editor opens file quote popup for current line/selection.
	fs := a.panelSessionFor(a.activePanelScopePeek()).files
	if fs.preview == nil {
		t.Fatal("expected active file editor preview")
	}
	var edRect myui.Rect
	for _, n := range tt.AccessAll() {
		if n.Role == myui.RoleTextField && n.Multiline && n.Bounds.W > 100 && n.Bounds.X > 600 {
			edRect = n.Bounds
		}
	}
	if edRect.W == 0 {
		t.Fatalf("missing file editor text field; access=%+v", tt.AccessAll())
	}
	tt.ClickAt(edRect.Center())
	fs.preview.GoTo(editor.Pos{Line: 1, Col: 0})
	settleFrames(tt)
	tt.Key(myui.Cmd|myui.Shift, myui.KeyL)
	waitForUI(t, tt, 2*time.Second, "file quote popup from Cmd+Shift+L", func() bool {
		return tt.HasExactText("Quote") && tt.HasExactText("Comment")
	})
	if err := tt.Click("Quote"); err != nil {
		t.Fatalf("click Quote after Cmd+Shift+L: %v", err)
	}
	settleFrames(tt)
	qs = a.compose.quotes.Peek()
	if len(qs) != 2 || qs[1].startLine != 2 || !strings.Contains(qs[1].text, "Hello()") {
		t.Fatalf("unexpected file quote from Cmd+Shift+L: %+v", qs)
	}
}

func TestA11yDiffViewKeyboardRangeAndShiftClickGutterQuote(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	a := NewApp(newPanelTester(mc), Options{Lang: LangZH})
	key := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
	a.selectSession(key, false)

	d := &editor.DiffState{Old: editor.NewBuffer("one\nold\n"), New: editor.NewBuffer("one\ntwo\nthree\n")}
	tt := newUITester(t, func() {
		a.ctx = myui.Current()
		p := &workspacePanel{App: a, panelTarget: myui.Untrack(a.currentPanelTarget)}
		p.renderDiffViewWithQuotePopover(d, "src/demo.go", s.Of(s.Width(s.Fill), s.Height(s.Fill)), true, func() bool {
			return p.activePanelScopePeek() == p.scopeKey()
		}, func() {})
	}, 680, 460)
	defer tt.Close()
	settleFrames(tt)

	// 1. Keyboard Shift+Down selects multi-line range (lines 1-3) and Enter opens quote popover.
	if err := tt.Focus("New text"); err != nil {
		t.Fatalf("focus DiffView New text: %v", err)
	}
	settleFrames(tt)
	tt.Key(myui.Shift, myui.KeyDown)
	tt.Key(myui.Shift, myui.KeyDown)
	settleFrames(tt)
	sel, ok := d.SelectedLines()
	if !ok || sel.Side != editor.DiffNew || sel.Start != 0 || sel.End != 2 {
		t.Fatalf("expected keyboard Shift+Down selection 0..2, got %+v ok=%v", sel, ok)
	}
	tt.Key(0, myui.KeyEnter)
	waitForUI(t, tt, 2*time.Second, "diff quote popover from keyboard Enter", func() bool {
		return tt.HasText("src/demo.go:1-3 (new)") && tt.HasExactText("引用")
	})
	if err := tt.Click("引用"); err != nil {
		t.Fatalf("click 引用: %v", err)
	}
	settleFrames(tt)
	qs := a.compose.quotes.Peek()
	if len(qs) != 1 || qs[0].kind != quoteDiffLines || qs[0].startLine != 1 || qs[0].endLine != 3 {
		t.Fatalf("unexpected diff quote from keyboard: %+v", qs)
	}

	// 2. Keyboard Cmd/Ctrl+Shift+L inside DiffView bubbles past default SelectAllMatches
	// binding, selects the caret line, and opens the quote popover.
	if err := tt.Focus("New text"); err != nil {
		t.Fatalf("refocus DiffView New text: %v", err)
	}
	settleFrames(tt)
	d.SetSelectedLines(editor.DiffLineRange{}, false)
	settleFrames(tt)
	tt.Key(myui.Cmd|myui.Shift, myui.KeyL)
	waitForUI(t, tt, 2*time.Second, "diff quote popover from Cmd+Shift+L", func() bool {
		return tt.HasText("src/demo.go:1 (new)") && tt.HasExactText("引用")
	})
	if sel, ok := d.SelectedLines(); !ok || sel.Side != editor.DiffNew || sel.Start != 0 || sel.End != 0 {
		t.Fatalf("expected Cmd+Shift+L to select caret line 0..0, got %+v ok=%v", sel, ok)
	}
	if err := tt.Click("引用"); err != nil {
		t.Fatalf("click 引用 after Cmd+Shift+L: %v", err)
	}
	settleFrames(tt)
	qs = a.compose.quotes.Peek()
	if len(qs) != 2 || qs[1].kind != quoteDiffLines || qs[1].startLine != 1 || qs[1].endLine != 1 {
		t.Fatalf("unexpected diff quote from Cmd+Shift+L: %+v", qs)
	}

	// 3. Single-click line 1 gutter '+' then Shift+click line 3 gutter '+' selects 1..3 without dragging.
	edRect, okEd := tt.Find("New text")
	if !okEd {
		t.Fatal("missing New text editor")
	}
	tt.MoveTo(myui.Point{X: edRect.X + 10, Y: edRect.Y + float32(d.LineTop(editor.DiffNew, 0)) + 8})
	settleFrames(tt)
	btn1, ok1 := tt.Find("Line 1")
	if !ok1 {
		t.Fatal("missing Line 1 gutter button")
	}
	tt.ClickAt(btn1.Center())
	waitForUI(t, tt, 2*time.Second, "single-click line 1 popover", func() bool {
		return tt.HasText("src/demo.go:1 (new)")
	})
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)

	tt.MoveTo(myui.Point{X: edRect.X + 10, Y: edRect.Y + float32(d.LineTop(editor.DiffNew, 2)) + 8})
	settleFrames(tt)
	btn3, ok3 := tt.Find("Line 3")
	if !ok3 {
		t.Fatal("missing Line 3 gutter button")
	}
	tt.HoldModifiers(myui.Shift)
	tt.PressButton(btn3.Center(), 0, 1)
	tt.ReleaseButton(btn3.Center(), 0)
	tt.HoldModifiers(0)
	waitForUI(t, tt, 2*time.Second, "Shift+click multi-line popover", func() bool {
		return tt.HasText("src/demo.go:1-3 (new)")
	})
}

func TestA11ySidebarSessionMenuKeyboardSectionAndPinMove(t *testing.T) {
	now := time.Now()
	shoalWS := client.Workspace{ID: "ws-shoal", Name: "Shoal"}
	pinA := client.Session{
		ID: "s-pin-a", HostID: "local-mac", WorkspaceID: shoalWS.ID,
		Title: "Pinned First", Provider: client.ProviderCodex,
		State: client.SessionIdle, UpdatedAt: now,
	}
	pinB := client.Session{
		ID: "s-pin-b", HostID: "local-mac", WorkspaceID: shoalWS.ID,
		Title: "Pinned Second", Provider: client.ProviderCodex,
		State: client.SessionIdle, UpdatedAt: now.Add(-time.Minute),
	}
	mainSess := client.Session{
		ID: "s-main", HostID: "local-mac", WorkspaceID: shoalWS.ID,
		Title: "Main List Session", Provider: client.ProviderCodex,
		State: client.SessionIdle, UpdatedAt: now.Add(-2 * time.Minute),
	}

	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	a := NewApp(mc, Options{Lang: LangEN})
	tt := newUITester(t, a.View, 1200, 780)
	defer tt.Close()
	settleFrames(tt)

	a.hosts.Set([]client.Host{{ID: "local-mac", Name: "MacBook"}})
	a.workspacesByH.Set(map[string][]client.Workspace{"local-mac": {shoalWS}})
	a.sessionsByH.Set(map[string][]client.Session{"local-mac": {pinA, pinB, mainSess}})
	a.sidebarPrefs.Set(client.SidebarPrefs{
		Recent:       false,
		ProjectFirst: true,
		HideDevice:   true,
		Pinned:       []client.SessionKey{pinA.Key(), pinB.Key()},
		Sections:     []client.SidebarSection{{Host: "local-mac", Name: "Focus"}},
	})
	a.activeKey.Set(pinA.Key())
	a.activeSess.Set(pinA)
	settleFrames(tt)

	// 1. Open mainSess context menu via keyboard KeyContextMenu and move it to "Focus" section.
	mainRow := "Main List Session · codex · Idle"
	if err := tt.Focus(mainRow); err != nil {
		t.Fatalf("focus main session row: %v", err)
	}
	tt.Key(0, myui.KeyContextMenu)
	waitForUI(t, tt, 2*time.Second, "session context menu opened by keyboard", func() bool {
		return tt.HasExactText(sideMoveToSection[LangEN])
	})
	if err := tt.Hover(sideMoveToSection[LangEN]); err != nil {
		t.Fatalf("hover Move to section: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "Focus submenu item", func() bool {
		return tt.HasExactText("Focus")
	})
	// Click the submenu item (last "Focus" in access tree, inside the menu).
	var focusMenuRect myui.Rect
	for _, n := range tt.AccessAll() {
		if n.Name == "Focus" && n.Role == myui.RoleMenuItem {
			focusMenuRect = n.Bounds
		}
	}
	if focusMenuRect.W == 0 {
		t.Fatal("missing Focus RoleMenuItem in Move to section submenu")
	}
	tt.ClickAt(focusMenuRect.Center())
	settleFrames(tt)
	if !inSidebarSection(a.sidebarPrefs.Peek(), mainSess.Key()) {
		t.Fatalf("expected mainSess in Focus section, prefs=%+v", a.sidebarPrefs.Peek().Sections)
	}

	// 2. Re-open menu via keyboard and return mainSess to main list.
	if err := tt.Focus(mainRow); err != nil {
		t.Fatalf("refocus sectioned session row: %v", err)
	}
	tt.Key(0, myui.KeyContextMenu)
	waitForUI(t, tt, 2*time.Second, "sectioned session menu open", func() bool {
		return tt.HasExactText(sideMoveToSection[LangEN])
	})
	if err := tt.Hover(sideMoveToSection[LangEN]); err != nil {
		t.Fatalf("hover Move to section: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "Move to main list item", func() bool {
		return tt.HasExactText(sideMoveToMainList[LangEN])
	})
	if err := tt.Click(sideMoveToMainList[LangEN]); err != nil {
		t.Fatalf("click Move to main list: %v", err)
	}
	settleFrames(tt)
	if inSidebarSection(a.sidebarPrefs.Peek(), mainSess.Key()) {
		t.Fatalf("expected mainSess returned to main list, prefs=%+v", a.sidebarPrefs.Peek().Sections)
	}

	// 3. Focus second pinned session, open menu via keyboard, and trigger "Move up".
	pinBRow := "Pinned Second · codex · Idle"
	if err := tt.Focus(pinBRow); err != nil {
		t.Fatalf("focus Pinned Second: %v", err)
	}
	tt.Key(0, myui.KeyContextMenu)
	waitForUI(t, tt, 2*time.Second, "pinned menu open", func() bool {
		return tt.HasExactText(sideMoveUp[LangEN])
	})
	if err := tt.Click(sideMoveUp[LangEN]); err != nil {
		t.Fatalf("click Move up: %v", err)
	}
	settleFrames(tt)
	wantPins := []client.SessionKey{pinB.Key(), pinA.Key()}
	if !slices.Equal(a.sidebarPrefs.Peek().Pinned, wantPins) {
		t.Fatalf("pinned order = %+v, want %+v", a.sidebarPrefs.Peek().Pinned, wantPins)
	}

	// 4. A session in a section AND snoozed must keep that section's menu item enabled
	// (matching assignSection's activeInSidebarSection predicate) so selecting it unsnoozes.
	a.assignSection(mainSess.Key(), "Focus")
	a.snooze(mainSess.Key(), time.Now().Add(time.Hour))
	settleFrames(tt)
	actions := a.sessionActions(mainSess, false, false, LangEN)
	var focusItem *pickerAction
	for i := range actions {
		if actions[i].label == sideMoveToSection[LangEN] {
			for j := range actions[i].children {
				if actions[i].children[j].label == "Focus" {
					focusItem = &actions[i].children[j]
					break
				}
			}
		}
	}
	if focusItem == nil {
		t.Fatal("missing Focus section item in sessionActions for snoozed sectioned session")
	}
	if focusItem.disabled {
		t.Fatal("Focus section item should stay enabled when session is snoozed")
	}
	focusItem.run()
	settleFrames(tt)
	after := a.sidebarPrefs.Peek()
	if !activeInSidebarSection(after, mainSess.Key(), "Focus", time.Now()) {
		t.Fatalf("expected Focus section action to unsnooze and keep session in Focus, prefs=%+v", after)
	}
}

func TestA11yImageViewerKeyboardAndSinglePointerPan(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN})
	tt, _ := mountPictures(t, a, viewerPictures(t), 1100)

	if err := tt.Click("a.png"); err != nil {
		t.Fatalf("open image viewer: %v", err)
	}
	viewerPicture(t, tt, "a.png", "8 × 6", "1 / 2")

	// Pan controls are hidden while fitted (scale == 0).
	if _, ok := tt.Find("Pan left"); ok {
		t.Fatal("pan buttons should not show while image is fitted")
	}

	// Switch to actual size (scale == 1, pan == 0,0); pan controls appear.
	tt.Key(0, myui.Key1)
	settleFrames(tt)
	waitForUI(t, tt, 2*time.Second, "pan buttons visible when zoomed", func() bool {
		_, ok := tt.Find("Pan left")
		return ok && tt.HasText("Center image")
	})

	imgRect := func() myui.Rect {
		t.Helper()
		info, ok := tt.AccessByRole(myui.RoleImage, "a.png")
		if !ok {
			t.Fatal("missing a.png image in viewer")
		}
		return info.Bounds
	}
	base := imgRect()

	// Keyboard Shift+Left and Shift+Up pan without stepping to b.png.
	tt.Key(myui.Shift, myui.KeyLeft)
	tt.Key(myui.Shift, myui.KeyUp)
	settleFrames(tt)
	if !tt.HasText("1 / 2") {
		t.Fatal("Shift+Left should pan, not step to another image")
	}
	shifted := imgRect()
	if shifted.X <= base.X || shifted.Y <= base.Y {
		t.Fatalf("Shift+Left/Up did not pan image: base=%+v shifted=%+v", base, shifted)
	}

	// Single-pointer Pan right and Pan down reverse the shift, and Center image resets to base.
	if err := tt.Click("Pan right"); err != nil {
		t.Fatalf("click Pan right: %v", err)
	}
	if err := tt.Click("Pan down"); err != nil {
		t.Fatalf("click Pan down: %v", err)
	}
	settleFrames(tt)
	afterBtns := imgRect()
	if afterBtns.X != base.X || afterBtns.Y != base.Y {
		t.Fatalf("Pan right/down did not return to base: base=%+v got=%+v", base, afterBtns)
	}

	if err := tt.Click("Pan left"); err != nil {
		t.Fatalf("click Pan left: %v", err)
	}
	settleFrames(tt)
	if imgRect().X == base.X {
		t.Fatal("Pan left button did not move image")
	}
	if err := tt.Click("Center image"); err != nil {
		t.Fatalf("click Center image: %v", err)
	}
	settleFrames(tt)
	if got := imgRect(); got.X != base.X || got.Y != base.Y {
		t.Fatalf("Center image did not reset pan: base=%+v got=%+v", base, got)
	}
}

func TestA11yContextUsagePopoverHoverableAndEscape(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1100, 800)
	defer tt.Close()
	settleFrames(tt)

	sess := a.activeSess.Peek()
	n := int64(14399)
	sess.Usage = protocol.ContextUsage{Tokens: &n, Window: 400000}
	a.activeSess.Set(sess)
	settleFrames(tt)

	// Hover trigger to open card.
	if err := tt.Hover("上下文窗口"); err != nil {
		t.Fatalf("hover context meter: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	cardRect, ok := tt.Find("14,399 / 400,000 Token")
	if !ok {
		t.Fatal("context usage card did not open on hover")
	}

	// Move pointer onto the popover panel itself: must stay open past close delay (WCAG 1.4.13 Hoverable).
	tt.MoveTo(cardRect.Center())
	tt.Advance(500 * time.Millisecond)
	settleFrames(tt)
	if !tt.HasExactText("14,399 / 400,000 Token") {
		t.Fatal("context usage popover dismissed when pointer moved onto card (Failure F95)")
	}

	// Escape immediately dismisses the hovered card.
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)
	if tt.HasText("14,399 / 400,000 Token") {
		t.Fatal("Escape did not dismiss hovered context usage popover")
	}

	// Re-open on hover, then move pointer away from both trigger and panel: closes after grace delay.
	if err := tt.Hover("上下文窗口"); err != nil {
		t.Fatalf("re-hover context meter: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if !tt.HasText("14,399 / 400,000 Token") {
		t.Fatal("context usage card did not reopen on hover")
	}
	tt.MoveTo(myui.Point{X: 10, Y: 10})
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if tt.HasText("14,399 / 400,000 Token") {
		t.Fatal("context usage card did not close after pointer left both trigger and card")
	}
}
