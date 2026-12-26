package ui

import (
	"context"
	"image"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

func findAccess(tt *myui.Tester, role myui.AccessRole, name string) (myui.AccessInfo, bool) {
	for _, info := range tt.AccessAll() {
		if info.Role == role && info.Name == name && !info.Offscreen {
			return info, true
		}
	}
	return myui.AccessInfo{}, false
}

func tabUntilFocused(t *testing.T, tt *myui.Tester, role myui.AccessRole, name string, reverse bool, maxSteps int) myui.AccessInfo {
	t.Helper()
	var mods myui.Modifiers
	if reverse {
		mods = myui.Shift
	}
	for i := 0; i < maxSteps; i++ {
		if info, ok := findAccess(tt, role, name); ok && info.Focused {
			return info
		}
		tt.Key(mods, myui.KeyTab)
		settleFrames(tt)
	}
	if info, ok := findAccess(tt, role, name); ok && info.Focused {
		return info
	}
	t.Fatalf("could not reach role=%v name=%q via Tab (reverse=%v) within %d steps", role, name, reverse, maxSteps)
	return myui.AccessInfo{}
}

type a11yGitClient struct {
	*panelTester
	mu      sync.Mutex
	changes []protocol.Change
}

func (c *a11yGitClient) Repository(ctx context.Context, host string, p protocol.RepositoryRequest) (protocol.RepositoryResult, error) {
	switch p.Action {
	case "status", "":
		c.mu.Lock()
		list := slices.Clone(c.changes)
		c.mu.Unlock()
		return protocol.RepositoryResult{
			Branch:     "main",
			BaseBranch: "origin/main",
			Changes:    list,
		}, nil
	case "stage":
		c.mu.Lock()
		for i := range c.changes {
			if len(p.Paths) == 0 || slices.Contains(p.Paths, c.changes[i].Path) {
				c.changes[i].Staged = true
				c.changes[i].Partial = false
			}
		}
		list := slices.Clone(c.changes)
		c.mu.Unlock()
		return protocol.RepositoryResult{Branch: "main", BaseBranch: "origin/main", Changes: list}, nil
	case "unstage":
		c.mu.Lock()
		for i := range c.changes {
			if len(p.Paths) == 0 || slices.Contains(p.Paths, c.changes[i].Path) {
				c.changes[i].Staged = false
				c.changes[i].Partial = false
			}
		}
		list := slices.Clone(c.changes)
		c.mu.Unlock()
		return protocol.RepositoryResult{Branch: "main", BaseBranch: "origin/main", Changes: list}, nil
	default:
		return c.panelTester.Repository(ctx, host, p)
	}
}

func TestA11yGitCheckboxAndDirectoryHeader(t *testing.T) {
	gc := &a11yGitClient{
		panelTester: newPanelTester(client.NewMockClient(client.MockOptions{})),
		changes: []protocol.Change{
			{Path: "src/a.go", Status: "M", Added: 2, Staged: true},
			{Path: "src/b.go", Status: "M", Added: 1, Staged: false},
			{Path: "src/c.go", Status: "M", Added: 3, Staged: true, Partial: true},
		},
	}
	a := NewApp(gc, Options{Lang: LangZH})
	a.inspectorOpen.Set(true)

	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settlePanelAnim(tt)
	if err := tt.Click("更改"); err != nil {
		t.Fatalf("open Changes tab: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "git changes loaded", func() bool {
		_, ok := findAccess(tt, myui.RoleCheckBox, "全部暂存")
		return ok
	})

	// 1. Verify RoleCheckBox, Checked, Mixed, and localized partial description in AccessAll.
	stageAll, ok := findAccess(tt, myui.RoleCheckBox, "全部暂存")
	if !ok || !stageAll.Focusable || stageAll.Checked || !stageAll.Mixed || stageAll.Description != checkboxMixedDesc[LangZH] {
		t.Fatalf("unexpected mixed stage-all checkbox: %+v", stageAll)
	}
	checkedBox, ok := findAccess(tt, myui.RoleCheckBox, "取消暂存 src/a.go")
	if !ok || !checkedBox.Focusable || !checkedBox.Checked || checkedBox.Mixed || checkedBox.Description != "" {
		t.Fatalf("unexpected checked file checkbox: %+v", checkedBox)
	}
	uncheckedBox, ok := findAccess(tt, myui.RoleCheckBox, "暂存 src/b.go")
	if !ok || !uncheckedBox.Focusable || uncheckedBox.Checked || uncheckedBox.Mixed || uncheckedBox.Description != "" {
		t.Fatalf("unexpected unchecked file checkbox: %+v", uncheckedBox)
	}
	partialBox, ok := findAccess(tt, myui.RoleCheckBox, "暂存 src/c.go")
	if !ok || !partialBox.Focusable || partialBox.Checked || !partialBox.Mixed || partialBox.Description != checkboxMixedDesc[LangZH] {
		t.Fatalf("unexpected partial file checkbox: %+v", partialBox)
	}

	// 2. Verify Git directory header exposes Focusable + Expanded.
	dirHeader, ok := findAccess(tt, myui.RoleButton, "src")
	if !ok || !dirHeader.Focusable || !dirHeader.Expanded {
		t.Fatalf("unexpected git dir header: %+v", dirHeader)
	}

	// 3. Reach stage-all checkbox via Tab and activate with Space.
	tabUntilFocused(t, tt, myui.RoleCheckBox, "全部暂存", false, 80)
	tt.Key(0, myui.KeySpace)
	waitForUI(t, tt, 2*time.Second, "all staged via Space", func() bool {
		info, ok := findAccess(tt, myui.RoleCheckBox, "全部取消暂存")
		return ok && info.Checked && !info.Mixed && info.Description == ""
	})

	// 4. Tab forward to directory header, collapse with Enter, verify Expanded=false, re-expand with Space.
	tabUntilFocused(t, tt, myui.RoleButton, "src", false, 30)
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	dirHeader, ok = findAccess(tt, myui.RoleButton, "src")
	if !ok || dirHeader.Expanded {
		t.Fatalf("expected dir header collapsed after Enter: %+v", dirHeader)
	}
	if _, stillVisible := findAccess(tt, myui.RoleCheckBox, "取消暂存 src/a.go"); stillVisible {
		t.Fatal("expected file rows hidden while directory is collapsed")
	}
	tt.Key(0, myui.KeySpace)
	settleFrames(tt)
	dirHeader, ok = findAccess(tt, myui.RoleButton, "src")
	if !ok || !dirHeader.Expanded {
		t.Fatalf("expected dir header expanded after Space: %+v", dirHeader)
	}

	// 5. Shift+Tab back to stage-all checkbox to verify reverse traversal.
	tabUntilFocused(t, tt, myui.RoleCheckBox, "全部取消暂存", true, 30)
}

func TestA11yFilesBreadcrumbKeyboard(t *testing.T) {
	pt := newPanelTester(client.NewMockClient(client.MockOptions{}))
	a := NewApp(pt, Options{Lang: LangZH})
	a.inspectorOpen.Set(true)

	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settlePanelAnim(tt)
	if err := tt.Click("文件"); err != nil {
		t.Fatalf("open Files tab: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "root files loaded", func() bool { return tt.HasText(".agents") })
	if err := tt.Click(".agents"); err != nil {
		t.Fatalf("enter .agents dir: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "subdir loaded", func() bool { return tt.HasText("skills") })

	rootCrumb, ok := findAccess(tt, myui.RoleButton, "Shoal")
	if !ok || !rootCrumb.Focusable {
		t.Fatalf("expected focusable root breadcrumb: %+v", rootCrumb)
	}
	subCrumb, ok := findAccess(tt, myui.RoleButton, ".agents")
	if !ok || !subCrumb.Focusable {
		t.Fatalf("expected focusable subdir breadcrumb: %+v", subCrumb)
	}

	tabUntilFocused(t, tt, myui.RoleButton, "Shoal", false, 80)
	tt.Key(0, myui.KeyEnter)
	waitForUI(t, tt, 2*time.Second, "returned to root via breadcrumb Enter", func() bool {
		return tt.HasText("README.md")
	})
}

func TestA11yWorkspacePanelTabCloseKeyboardAndVisibility(t *testing.T) {
	pt := newPanelTester(client.NewMockClient(client.MockOptions{}))
	a := NewApp(pt, Options{Lang: LangZH})
	a.inspectorOpen.Set(true)

	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settlePanelAnim(tt)

	if err := tt.Click("文件"); err != nil {
		t.Fatalf("open Files tab: %v", err)
	}
	settleFrames(tt)
	if err := tt.Click("新建标签页"); err != nil {
		t.Fatalf("open Panel Home: %v", err)
	}
	settleFrames(tt)
	if err := tt.Click("历史"); err != nil {
		t.Fatalf("open History tab: %v", err)
	}
	settleFrames(tt)

	// Move pointer away from the tab strip so close buttons are not hovered.
	tt.MoveTo(myui.Point{X: 100, Y: 400})
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)

	mainKey := a.activeKey.Peek()
	st := a.panelSessionFor("sess|" + mainKey.HostID + "|" + mainKey.SessionID)
	tabs := st.tabs.Peek()
	if len(tabs) != 2 {
		t.Fatalf("expected 2 tabs before keyboard close, got %d (texts=%v)", len(tabs), tt.Texts())
	}
	filesTabID, historyTabID := tabs[0].id, tabs[1].id
	if got := st.activeTabID.Peek(); got != historyTabID {
		t.Fatalf("expected History tab active initially, got %q want %q", got, historyTabID)
	}

	// Verify the inner RoleTab row is independently focusable and activates via Enter/Space.
	tabUntilFocused(t, tt, myui.RoleTab, "文件", false, 80)
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if got := st.activeTabID.Peek(); got != filesTabID {
		t.Fatalf("expected Enter on RoleTab '文件' to switch activeTabID to %q, got %q", filesTabID, got)
	}
	tabUntilFocused(t, tt, myui.RoleTab, "历史", false, 10)
	tt.Key(0, myui.KeySpace)
	settleFrames(tt)
	if got := st.activeTabID.Peek(); got != historyTabID {
		t.Fatalf("expected Space on RoleTab '历史' to switch activeTabID to %q, got %q", historyTabID, got)
	}

	closeInfo, ok := findAccess(tt, myui.RoleButton, "关闭标签页")
	if !ok || !closeInfo.Focusable {
		t.Fatalf("expected focusable tab close button in AccessAll: %+v", closeInfo)
	}
	beforeImg := tt.Image()

	// Tab to the close button and wait for hoverFadeMotion opacity transition.
	focusedClose := tabUntilFocused(t, tt, myui.RoleButton, "关闭标签页", false, 80)
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	afterImg := tt.Image()

	if !regionChanged(beforeImg, afterImg, focusedClose.Bounds) {
		t.Fatalf("expected tab close button to become visible on keyboard focus (bounds=%v)", focusedClose.Bounds)
	}

	tt.Key(0, myui.KeySpace)
	settlePanelAnim(tt)
	if got := len(st.tabs.Peek()); got != 1 {
		t.Fatalf("expected 1 tab after Space on close button, got %d", got)
	}
}

func regionChanged(a, b *image.RGBA, r myui.Rect) bool {
	x0, y0 := max(0, int(r.X)), max(0, int(r.Y))
	x1, y1 := min(a.Bounds().Dx(), int(r.X+r.W)), min(a.Bounds().Dy(), int(r.Y+r.H))
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if a.RGBAAt(x, y) != b.RGBAAt(x, y) {
				return true
			}
		}
	}
	return false
}

func TestA11yQueuedMessageEditKeyboard(t *testing.T) {
	c := &queueClient{Client: client.NewMockClient(client.MockOptions{}), cancels: make(chan client.SessionKey, 2)}
	a := NewApp(c, Options{Lang: LangZH})
	sess := a.activeSess.Peek()
	sess.State = client.SessionRunning
	a.setActiveSession(sess)
	key := sess.Key()
	a.draft.Set("queued keyboard check")
	a.sendMessage()

	tt := newUITester(t, a.View, 1100, 820)
	defer tt.Close()
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)

	editInfo, ok := findAccess(tt, myui.RoleButton, "编辑")
	if !ok || !editInfo.Focusable {
		t.Fatalf("expected focusable queued Edit button: %+v", editInfo)
	}

	tabUntilFocused(t, tt, myui.RoleButton, "编辑", false, 80)
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)

	if len(a.compose.queues[key]) != 0 || a.draft.Peek() != "queued keyboard check" || !tt.Focused("Message composer") {
		t.Fatalf("keyboard Enter on queued Edit failed: queue=%d draft=%q composerFocused=%v",
			len(a.compose.queues[key]), a.draft.Peek(), tt.Focused("Message composer"))
	}
}

func TestA11yProjectPickerRowKeyboard(t *testing.T) {
	parent := t.TempDir()
	alpha := filepath.Join(parent, "alpha")
	beta := filepath.Join(parent, "beta")
	for _, d := range []string{alpha, beta} {
		if err := os.Mkdir(d, 0700); err != nil {
			t.Fatal(err)
		}
	}

	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1100, 740)
	defer tt.Close()
	settleFrames(tt)

	a.openProjectPicker("local-mac", true, false)
	settleFrames(tt)
	tt.Type(parent)
	settleFrames(tt)
	tt.Key(0, myui.KeyEnter)
	waitForUI(t, tt, 3*time.Second, "subfolders listed", func() bool {
		_, okA := findAccess(tt, myui.RoleButton, "alpha")
		_, okB := findAccess(tt, myui.RoleButton, "beta")
		return okA && okB
	})

	alphaInfo, ok := findAccess(tt, myui.RoleButton, "alpha")
	if !ok || !alphaInfo.Focusable {
		t.Fatalf("expected focusable project picker row alpha: %+v", alphaInfo)
	}
	if err := tt.Focus("alpha"); err != nil {
		t.Fatalf("focus alpha row: %v", err)
	}
	settleFrames(tt)
	// Tab from alpha row reaches beta row; Shift+Tab returns to alpha row.
	tabUntilFocused(t, tt, myui.RoleButton, "beta", false, 5)
	tabUntilFocused(t, tt, myui.RoleButton, "alpha", true, 5)
	tt.Key(0, myui.KeyEnter)
	waitForUI(t, tt, 3*time.Second, "opened alpha directory via Enter", func() bool {
		return tt.HasText("添加此文件夹")
	})
}

func TestA11yResizeDividersKeyboard(t *testing.T) {
	pt := newPanelTester(client.NewMockClient(client.MockOptions{}))
	a := NewApp(pt, Options{Lang: LangZH})
	a.inspectorOpen.Set(true)

	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settlePanelAnim(tt)

	sideDiv, ok := findAccess(tt, myui.RoleSplitter, resizeSidebarLabel[LangZH])
	if !ok || !sideDiv.Focusable {
		t.Fatalf("expected focusable sidebar splitter: %+v", sideDiv)
	}
	rightDiv, ok := findAccess(tt, myui.RoleSplitter, resizeRightPanelLabel[LangZH])
	if !ok || !rightDiv.Focusable {
		t.Fatalf("expected focusable right panel splitter: %+v", rightDiv)
	}

	// Right panel divider: Left widens, Right narrows, Home minimizes, End maximizes, Enter resets.
	tabUntilFocused(t, tt, myui.RoleSplitter, resizeRightPanelLabel[LangZH], false, 80)
	startW := a.inspectorWidth.Peek()
	tt.Key(0, myui.KeyLeft)
	settleFrames(tt)
	if got := a.inspectorWidth.Peek(); got != startW+16 {
		t.Fatalf("right splitter KeyLeft width = %.1f, want %.1f", got, startW+16)
	}
	// Modified keys (Alt/Cmd/Shift + Left, Cmd + Enter) must not resize or reset the splitter.
	for _, tc := range []struct {
		mods myui.Modifiers
		key  myui.Key
	}{
		{myui.Alt, myui.KeyLeft},
		{myui.Cmd, myui.KeyLeft},
		{myui.Shift, myui.KeyLeft},
		{myui.Cmd, myui.KeyEnter},
	} {
		tt.Key(tc.mods, tc.key)
		settleFrames(tt)
		if got := a.inspectorWidth.Peek(); got != startW+16 {
			t.Fatalf("modified key mods=%v key=%v changed right splitter width to %.1f, want %.1f", tc.mods, tc.key, got, startW+16)
		}
	}
	tt.Key(0, myui.KeyRight)
	settleFrames(tt)
	if got := a.inspectorWidth.Peek(); got != startW {
		t.Fatalf("right splitter KeyRight width = %.1f, want %.1f", got, startW)
	}
	tt.Key(0, myui.KeyHome)
	settleFrames(tt)
	if got := a.inspectorWidth.Peek(); got != panelMinWidth {
		t.Fatalf("right splitter KeyHome width = %.1f, want %.1f", got, panelMinWidth)
	}
	tt.Key(0, myui.KeyEnd)
	settleFrames(tt)
	if got := a.inspectorWidth.Peek(); got <= panelDefaultWidth {
		t.Fatalf("right splitter KeyEnd width = %.1f, expected > %.1f", got, panelDefaultWidth)
	}
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if got := a.inspectorWidth.Peek(); got != panelDefaultWidth {
		t.Fatalf("right splitter KeyEnter width = %.1f, want %.1f", got, panelDefaultWidth)
	}

	// Sidebar divider: Right widens, Left narrows, Enter resets.
	tabUntilFocused(t, tt, myui.RoleSplitter, resizeSidebarLabel[LangZH], true, 80)
	sideStart := a.sidebarWidth.Peek()
	tt.Key(0, myui.KeyRight)
	settleFrames(tt)
	if got := a.sidebarWidth.Peek(); got != sideStart+16 {
		t.Fatalf("sidebar splitter KeyRight width = %.1f, want %.1f", got, sideStart+16)
	}
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if got := a.sidebarWidth.Peek(); got != sidebarDefaultWidth {
		t.Fatalf("sidebar splitter KeyEnter width = %.1f, want %.1f", got, sidebarDefaultWidth)
	}

	// Closing the right panel hides the right splitter from assistive technology.
	a.inspectorOpen.Set(false)
	settlePanelAnim(tt)
	if info, found := findAccess(tt, myui.RoleSplitter, resizeRightPanelLabel[LangZH]); found {
		t.Fatalf("expected right panel splitter hidden when closed: %+v", info)
	}
}

func TestA11yMobileSheetGrabberKeyboard(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, func() {
		a.ctx = myui.Current()
		myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Justify(s.Center)).Children(a.modelTrigger)
	}, 390, 844)
	defer tt.Close()
	tt.SetInsets(48, 0, 24, 0)
	settleFrames(tt)

	pickerTap(t, tt, "Model")
	grabber, ok := findAccess(tt, myui.RoleButton, sheetGrabberLabel[LangZH])
	if !ok || !grabber.Focusable || !grabber.Focused || grabber.Expanded {
		t.Fatalf("expected mobile sheet grabber initially focused and collapsed: %+v", grabber)
	}
	if tt.Focused("搜索 Codex 模型…") {
		t.Fatal("search input must remain unfocused when sheet opens")
	}

	// Up expands; Down collapses; Space toggles expand; Enter toggles collapse; Down dismisses.
	tt.Key(0, myui.KeyUp)
	settleFrames(tt)
	grabber, ok = findAccess(tt, myui.RoleButton, sheetGrabberLabel[LangZH])
	if !ok || !grabber.Expanded {
		t.Fatalf("expected grabber expanded after KeyUp: %+v", grabber)
	}
	tt.Key(0, myui.KeyDown)
	settleFrames(tt)
	grabber, ok = findAccess(tt, myui.RoleButton, sheetGrabberLabel[LangZH])
	if !ok || grabber.Expanded {
		t.Fatalf("expected grabber collapsed after KeyDown: %+v", grabber)
	}
	tt.Key(0, myui.KeySpace)
	settleFrames(tt)
	grabber, ok = findAccess(tt, myui.RoleButton, sheetGrabberLabel[LangZH])
	if !ok || !grabber.Expanded {
		t.Fatalf("expected grabber expanded after KeySpace: %+v", grabber)
	}
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	grabber, ok = findAccess(tt, myui.RoleButton, sheetGrabberLabel[LangZH])
	if !ok || grabber.Expanded {
		t.Fatalf("expected grabber collapsed after KeyEnter: %+v", grabber)
	}
	tt.Key(0, myui.KeyDown)
	tt.Advance(500 * time.Millisecond)
	settleFrames(tt)
	if a.modelMenuOpen.Peek() {
		t.Fatal("expected KeyDown on collapsed grabber to dismiss sheet")
	}

	// Reopen and verify Escape dismisses from grabber.
	pickerTap(t, tt, "Model")
	tt.Key(0, myui.KeyEscape)
	tt.Advance(500 * time.Millisecond)
	settleFrames(tt)
	if a.modelMenuOpen.Peek() {
		t.Fatal("expected KeyEscape on grabber to dismiss sheet")
	}
}

func TestA11yMobileSheetSubpageEscapeFromGrabber(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, a.View, 390, 844)
	defer tt.Close()
	tt.SetInsets(48, 0, 24, 0)
	settleFrames(tt)

	a.mobileViewOptions.Set(true)
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)

	if err := tt.Click("全部项目"); err != nil {
		t.Fatalf("open Projects subpage: %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if !tt.HasExactText("返回") {
		t.Fatalf("expected subpage back button visible (texts=%v)", tt.Texts())
	}

	// Move focus from the subpage back button to the sheet grabber via Shift+Tab.
	if err := tt.Focus("返回"); err != nil {
		t.Fatalf("focus subpage back button: %v", err)
	}
	settleFrames(tt)
	tabUntilFocused(t, tt, myui.RoleButton, sheetGrabberLabel[LangZH], true, 5)

	// Escape while grabber is focused on a subpage must pop back to root instead of closing the sheet.
	tt.Key(0, myui.KeyEscape)
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if !a.mobileViewOptions.Peek() {
		t.Fatal("expected Escape on subpage grabber to return to root page, not dismiss sheet")
	}
	if tt.HasExactText("返回") {
		t.Fatal("expected subpage to pop after Escape")
	}

	// Escape on the root page still dismisses the sheet.
	tt.Key(0, myui.KeyEscape)
	tt.Advance(500 * time.Millisecond)
	settleFrames(tt)
	if a.mobileViewOptions.Peek() {
		t.Fatal("expected Escape on root page to dismiss sheet")
	}
}

func TestA11yLocationPickerBranchSearchTab(t *testing.T) {
	c := &delayedLocationClient{Client: client.NewMockClient(client.MockOptions{}), reply: make(chan []client.Worktree, 1)}
	defer close(c.reply)
	a := NewApp(c, Options{Lang: LangZH})
	a.createSession("local-mac", "", false)
	ws := a.currentWorkspace()
	c.reply <- []client.Worktree{{Path: ws.RootPath, Branches: []string{"main", "feature/a11y"}}}

	tt := newUITester(t, func() {
		a.ctx = myui.Current()
		myui.Column().Style(s.Width(900), s.Height(600), s.Justify(s.End)).Children(a.composerLocationButton)
	}, 1024, 768)
	defer tt.Close()
	waitForUI(t, tt, 2*time.Second, "loaded checkout", func() bool { return tt.HasText("macOS  ›  Shoal  ›  无引用") })
	if err := tt.Click("macOS  ›  Shoal  ›  无引用"); err != nil {
		t.Fatalf("open location picker: %v", err)
	}
	settleFrames(tt)

	if err := tt.Focus("搜索分支"); err != nil {
		t.Fatalf("focus branch search: %v", err)
	}
	settleFrames(tt)

	// Tab from branch search must keep menu open and move focus to branch rows.
	tt.Key(0, myui.KeyTab)
	settleFrames(tt)
	if !a.locationMenuOpen.Peek() {
		t.Fatal("Tab from branch search unexpectedly closed locationPicker")
	}
	mainRow, ok := findAccess(tt, myui.RoleButton, "main")
	if !ok || !mainRow.Focused {
		t.Fatalf("expected Tab from branch search to focus 'main' row: %+v", mainRow)
	}
	tt.Key(0, myui.KeyTab)
	settleFrames(tt)
	featRow, ok := findAccess(tt, myui.RoleButton, "feature/a11y")
	if !ok || !featRow.Focused {
		t.Fatalf("expected second Tab to focus 'feature/a11y' row: %+v", featRow)
	}
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if a.locationMenuOpen.Peek() || a.draftLocation.Peek().WorktreeBase != "refs/heads/feature/a11y" {
		t.Fatalf("expected Enter on focused branch row to select it: open=%v loc=%+v", a.locationMenuOpen.Peek(), a.draftLocation.Peek())
	}

	// Escape from branch search must still dismiss the menu.
	a.locationMenuOpen.Set(true)
	settleFrames(tt)
	if err := tt.Focus("搜索分支"); err != nil {
		t.Fatalf("refocus branch search: %v", err)
	}
	settleFrames(tt)
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)
	if a.locationMenuOpen.Peek() {
		t.Fatal("expected Escape from branch search to close locationPicker")
	}
}
