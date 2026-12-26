package ui

import (
	"fmt"
	"image"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

// locationTriggerRect finds the composer's location button by its accessible name, the
// breadcrumb of the current location, so a test need not know where the button was laid out.
func locationTriggerRect(t *testing.T, tt *myui.Tester) myui.Rect {
	t.Helper()
	for _, node := range tt.AccessAll() {
		if node.Role == myui.RoleButton && !node.Offscreen && strings.Contains(node.Name, "›") {
			return node.Bounds
		}
	}
	t.Fatal("missing location trigger button")
	return myui.Rect{}
}

// composerLocationButton mounts the location trigger with its full label, as the
// composer shows it whenever the footer is wide enough.
func (a *App) composerLocationButton() { a.locationTrigger(func() bool { return true }) }

func TestLocationPickerKeepsPresentationWhileKeyboardChanges(t *testing.T) {
	c := &delayedLocationClient{Client: client.NewMockClient(client.MockOptions{}), reply: make(chan []client.Worktree, 1)}
	defer close(c.reply)
	a := NewApp(c, Options{Lang: LangZH})
	a.createSession("local-mac", "", false)
	ws := a.currentWorkspace()
	c.reply <- []client.Worktree{{Path: ws.RootPath, Head: "66c45e9d4c3c041792c721b5796e0376ce86644f", Branches: []string{"main", "feature/mobile"}}}

	tt := newUITester(t, func() {
		a.ctx = myui.Current()
		myui.Column().Style(s.Width(900), s.Height(600), s.Justify(s.End)).Children(a.composerLocationButton)
	}, 1024, 768)
	defer tt.Close()
	tt.SetInsets(24, 0, 20, 0)
	waitForUI(t, tt, time.Second, "loaded checkout", func() bool { return tt.HasText("macOS  ›  Shoal  ›  无引用") })
	trigger, ok := tt.Find("macOS  ›  Shoal  ›  无引用")
	if !ok {
		t.Fatalf("missing location trigger: %v", tt.Texts())
	}
	tt.ClickAt(trigger.Center())
	settleFrames(tt)
	search, ok := tt.Find("搜索分支")
	if !ok {
		t.Fatalf("missing branch search: %v", tt.Texts())
	}
	if err := tt.Focus("搜索分支"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	if !tt.Focused("搜索分支") {
		t.Fatal("search did not focus before keyboard inset")
	}
	width := search.W

	tt.SetInsets(24, 0, 420, 0)
	settleFrames(tt)
	search, ok = tt.Find("搜索分支")
	if !ok || !tt.Focused("搜索分支") || math.Abs(float64(search.W-width)) > 1 {
		t.Fatalf("keyboard inset replaced the open picker: width %.1f -> %.1f, focused=%v, text=%v", width, search.W, tt.Focused("搜索分支"), tt.Texts())
	}
	tt.SetInsets(24, 0, 20, 0)
	settleFrames(tt)
	search, ok = tt.Find("搜索分支")
	if !ok || !tt.Focused("搜索分支") || math.Abs(float64(search.W-width)) > 1 {
		t.Fatalf("keyboard dismissal replaced the open picker: width %.1f -> %.1f, focused=%v", width, search.W, tt.Focused("搜索分支"))
	}

	tt.SetInsets(24, 0, 420, 0)
	settleFrames(tt)
	a.locationMenuOpen.Set(false)
	tt.Advance(500 * time.Millisecond)
	settleFrames(tt)
	a.locationMenuOpen.Set(true)
	tt.Advance(500 * time.Millisecond)
	settleFrames(tt)
	search, ok = tt.Find("搜索分支")
	if !ok || search.W < width*2 || tt.Focused("搜索分支") {
		t.Fatalf("reopened picker did not use current compact layout: search=%+v focused=%v", search, tt.Focused("搜索分支"))
	}
}

func TestLocationSubmenuMatchesZeron(t *testing.T) {
	t.Run("mouse", func(t *testing.T) { testLocationSubmenu(t, false) })
	t.Run("touch", func(t *testing.T) { testLocationSubmenu(t, true) })
}

func testLocationSubmenu(t *testing.T, touch bool) {
	c := &delayedLocationClient{Client: client.NewMockClient(client.MockOptions{}), reply: make(chan []client.Worktree, 1)}
	defer close(c.reply)
	a := NewApp(c, Options{Lang: LangZH})
	a.createSession("local-mac", "", false)
	ws := a.currentWorkspace()

	c.reply <- []client.Worktree{
		{Path: ws.RootPath, Head: "66c45e9d4c3c041792c721b5796e0376ce86644f"},
		{Path: "/shoal-test/worktrees/8ac57529-cca5-4bf4-968b-4e70c2cfd231", Head: "9760f86dce814cca75778a8a9013af141e77db97"},
		{Path: "/shoal-test/worktrees/aed5a959-05b3-445e-ae6d-65daa79ba206", Head: "9760f86dce814cca75778a8a9013af141e77db97"},
	}

	tt := newUITester(t, func() {
		a.ctx = myui.Current()
		myui.Column().Style(s.Width(800), s.Height(600), s.Justify(s.End), s.Padding(12)).Children(func() {
			a.composerLocationButton()
		})
	}, 800, 600)
	defer tt.Close()
	waitForUI(t, tt, 2*time.Second, "composer location trigger", func() bool { return tt.HasText("macOS  ›  Shoal  ›  无引用") })
	settleFrames(tt)
	trigRect, ok := tt.Find("macOS  ›  Shoal  ›  无引用")
	if !ok {
		t.Fatalf("missing trigger: %v", tt.Texts())
	}

	activate := func(p myui.Point) {
		if touch {
			tt.FingerDown(p)
			tt.FingerUp(p)
			tt.Advance(350 * time.Millisecond)
		} else {
			tt.ClickAt(p)
		}
	}
	activate(trigRect.Center())
	settleFrames(tt)
	search, ok := tt.Find("搜索分支")
	if !ok || tt.Focused("搜索分支") {
		t.Fatal("branch search should open visible and unfocused")
	}
	activate(search.Center())
	settleFrames(tt)
	if !tt.Focused("搜索分支") {
		t.Fatal("branch search should focus on explicit activation")
	}
	locRect, ok := tt.Find("本地检出")
	if !ok {
		t.Fatalf("missing 本地检出 row: %v", tt.Texts())
	}
	if touch {
		activate(locRect.Center())
		tt.Advance(400 * time.Millisecond)
	} else {
		tt.MoveTo(locRect.Center())
	}
	settleFrames(tt)

	if !tt.HasText("在项目自己的文件夹中工作。") || !tt.HasText("拥有独立分支的隔离副本。") {
		t.Fatalf("expected Zeron local/worktree mode rows, got %v", tt.Texts())
	}
	if tt.HasText("HEAD · 9760f86d") || tt.HasText("8ac57529-cca5-4bf4-968b-4e70c2cfd231") || tt.HasText("aed5a959-05b3-445e-ae6d-65daa79ba206") {
		t.Fatalf("checkout submenu should not list existing worktrees: %v", tt.Texts())
	}
	wtModeRect, ok := tt.Find("工作树")
	if !ok {
		t.Fatalf("missing 工作树 mode row: %v", tt.Texts())
	}
	if wtModeRect.Y+wtModeRect.H >= trigRect.Y {
		t.Fatalf("submenu overflowed below composer trigger: bottom=%.1f trigger top=%.1f", wtModeRect.Y+wtModeRect.H, trigRect.Y)
	}

	if !touch {
		tt.MoveTo(wtModeRect.Center())
		settleFrames(tt)
	}
	activate(wtModeRect.Center())
	settleFrames(tt)
	if a.locationMenuOpen.Peek() {
		t.Fatal("expected location popover to close after selecting worktree mode")
	}
	if got := a.draftLocation.Peek(); !got.NewWorktree || got.WorktreePath != "" {
		t.Fatalf("unexpected draft location after selecting worktree mode: %+v", got)
	}
	if !tt.HasText("macOS  ›  Shoal  ›  工作树") {
		t.Fatalf("expected trigger pill to show 工作树, got %v", tt.Texts())
	}
	if touch {
		pill, ok := tt.Find("macOS  ›  Shoal  ›  工作树")
		if !ok {
			t.Fatal("missing worktree trigger")
		}
		activate(pill.Center())
		settleFrames(tt)
		project, ok := tt.Find(ws.Name)
		if !ok {
			t.Fatal("missing project submenu")
		}
		activate(project.Center())
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)
		none, ok := tt.Find("不在项目中工作")
		if !ok {
			t.Fatalf("project menu closed after tap: %v", tt.Texts())
		}
		activate(none.Center())
		settleFrames(tt)
		if a.locationMenuOpen.Peek() || !a.draftLocation.Peek().NoProject {
			t.Fatal("project choice not applied")
		}
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
}

func TestLocationTriggerSuppressesFocusRingAfterPointerOpen(t *testing.T) {
	c := &delayedLocationClient{Client: client.NewMockClient(client.MockOptions{}), reply: make(chan []client.Worktree, 1)}
	defer close(c.reply)
	a := NewApp(c, Options{Lang: LangZH})
	a.createSession("local-mac", "", false)
	ws := a.currentWorkspace()
	c.reply <- []client.Worktree{{Path: ws.RootPath, Head: "66c45e9d4c3c041792c721b5796e0376ce86644f"}}

	tt := newUITester(t, func() {
		a.ctx = myui.Current()
		myui.Column().Style(s.Width(600), s.Height(500), s.Justify(s.End), s.Padding(16), s.Background(s.Hex(canvasLight))).Children(func() {
			a.composerLocationButton()
		})
	}, 600, 500)
	defer tt.Close()
	waitForUI(t, tt, 2*time.Second, "composer location trigger", func() bool { return tt.HasText("macOS  ›  Shoal  ›  无引用") })
	settleFrames(tt)
	trigRect, ok := tt.Find("macOS  ›  Shoal  ›  无引用")
	if !ok {
		t.Fatalf("missing trigger: %v", tt.Texts())
	}

	ringSample := func(img *image.RGBA) [4]uint8 {
		x := int(trigRect.X + trigRect.W/2)
		y := int(trigRect.Y - 2)
		c := img.RGBAAt(x, y)
		return [4]uint8{c.R, c.G, c.B, c.A}
	}
	baseline := ringSample(tt.Image())

	// Pointer open + click outside must not leave a spurious focus ring on the trigger.
	tt.ClickAt(trigRect.Center())
	settleFrames(tt)
	if !a.locationMenuOpen.Peek() {
		t.Fatal("expected location menu open")
	}
	tt.ClickAt(myui.Point{X: 10, Y: 10})
	tt.Advance(450 * time.Millisecond)
	settleFrames(tt)
	if a.locationMenuOpen.Peek() {
		t.Fatal("expected outside click to close location menu")
	}
	if got := ringSample(tt.Image()); got != baseline {
		t.Fatalf("pointer-opened location trigger painted spurious focus ring after outside click: got %v, baseline %v", got, baseline)
	}

	// Pointer open + keyboard Escape must restore a visible focus ring on the focused trigger (WCAG 2.4.7).
	tt.ClickAt(trigRect.Center())
	settleFrames(tt)
	if !a.locationMenuOpen.Peek() {
		t.Fatal("expected location menu open")
	}
	tt.Key(0, myui.KeyEscape)
	tt.Advance(450 * time.Millisecond)
	settleFrames(tt)
	if a.locationMenuOpen.Peek() {
		t.Fatal("expected Escape to close location menu")
	}
	if got := ringSample(tt.Image()); got == baseline {
		t.Fatalf("expected Escape dismissal of pointer-opened location trigger to restore visible focus ring, got %v", got)
	}

	// Move focus away (click background), focus via keyboard, open with Enter, close with Escape:
	// keyboard focus ring must stay visible throughout keyboard navigation.
	tt.ClickAt(myui.Point{X: 10, Y: 10})
	settleFrames(tt)
	if err := tt.Focus("macOS  ›  Shoal  ›  无引用"); err != nil {
		t.Fatalf("keyboard focus failed: %v", err)
	}
	settleFrames(tt)
	if got := ringSample(tt.Image()); got == baseline {
		t.Fatalf("expected keyboard focus ring to remain visible after pointer suppression resets, got %v", got)
	}
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if !a.locationMenuOpen.Peek() {
		t.Fatal("expected Enter on focused trigger to open location menu")
	}
	tt.Key(0, myui.KeyEscape)
	tt.Advance(450 * time.Millisecond)
	settleFrames(tt)
	if got := ringSample(tt.Image()); got == baseline {
		t.Fatalf("expected keyboard-opened location trigger to keep focus ring after Escape, got %v", got)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
}

func TestThemeHairlineScrollbarAndBranchPickerHidesScrollbar(t *testing.T) {
	for _, tc := range []struct {
		name  string
		theme *myui.Theme
	}{
		{"light", LightTheme()},
		{"dark", DarkTheme()},
	} {
		if tc.theme.ScrollbarStyle.TrackWidth != 0 {
			t.Fatalf("%s theme must leave ScrollbarStyle.TrackWidth unset so editor keeps its 10 DIP overview ruler, got %v", tc.name, tc.theme.ScrollbarStyle.TrackWidth)
		}
		st := (myui.ScrollbarStyle{}).Resolve(tc.theme)
		if st.ThumbWidth != 3 || st.TrackWidth != 9 || st.MinLength != 24 || st.ThumbWidth+2 > st.TrackWidth {
			t.Fatalf("%s theme resolved scrollbar style = %+v, want ThumbWidth=3 TrackWidth=9 MinLength=24", tc.name, st)
		}
		if !(st.Thumb.A < st.Hover.A && st.Hover.A < st.Active.A) {
			t.Fatalf("%s theme scrollbar alphas must increase on hover/active: thumb=%d hover=%d active=%d", tc.name, st.Thumb.A, st.Hover.A, st.Active.A)
		}
		hc := (myui.ScrollbarStyle{}).Resolve(tc.theme.WithPreferences(myui.Preferences{HighContrast: true}))
		if hc.Thumb.A <= st.Thumb.A {
			t.Fatalf("%s theme high-contrast did not boost thumb alpha: normal=%d hc=%d", tc.name, st.Thumb.A, hc.Thumb.A)
		}
	}

	c := &delayedLocationClient{Client: client.NewMockClient(client.MockOptions{}), reply: make(chan []client.Worktree, 1)}
	defer close(c.reply)
	a := NewApp(c, Options{Lang: LangZH})
	a.createSession("local-mac", "", false)
	ws := a.currentWorkspace()

	trees := []client.Worktree{{Path: ws.RootPath, Branch: "main", Head: "1111111111111111111111111111111111111111"}}
	for i := range 20 {
		trees = append(trees, client.Worktree{
			Path:   fmt.Sprintf("/shoal-test/wt-%02d", i),
			Branch: fmt.Sprintf("fix/branch-%02d", i),
			Head:   "2222222222222222222222222222222222222222",
		})
	}
	c.reply <- trees

	tt := newUITester(t, func() {
		a.ctx = myui.Current()
		myui.Current().SetTheme(a.light)
		myui.Column().Style(s.Width(800), s.Height(600), s.Justify(s.End), s.Padding(12)).Children(func() {
			a.composerLocationButton()
		})
	}, 800, 600)
	defer tt.Close()
	waitForUI(t, tt, 2*time.Second, "composer location trigger", func() bool { return tt.HasText("macOS  ›  Shoal  ›  main") })
	settleFrames(tt)
	trigRect, ok := tt.Find("macOS  ›  Shoal  ›  main")
	if !ok {
		t.Fatalf("missing trigger: %v", tt.Texts())
	}
	tt.ClickAt(trigRect.Center())
	settleFrames(tt)

	waitForUI(t, tt, time.Second, "worktree list", func() bool { return tt.HasText("fix/branch-02") })
	rowRect, ok := tt.Find("fix/branch-02")
	if !ok {
		t.Fatalf("missing branch row: %v", tt.Texts())
	}
	// Hovering over the overflowing branch list must not paint a scrollbar over the right edge,
	// while wheel scrolling and clicking the far right edge must still work without interception.
	tt.MoveTo(rowRect.Center())
	settleFrames(tt)
	imgHover := tt.Image()

	curTagRect, ok := tt.Find("当前")
	if !ok {
		t.Fatalf("missing 当前 tag: %v", tt.Texts())
	}
	mainRowRect, ok := tt.Find("main")
	if !ok {
		t.Fatalf("missing main row: %v", tt.Texts())
	}
	sampleY := int(curTagRect.Y + curTagRect.H/2)
	surface := imgHover.RGBAAt(int(curTagRect.X-8), sampleY)
	for x := int(curTagRect.X+curTagRect.W) + 3; x <= int(mainRowRect.X+mainRowRect.W)-2; x++ {
		if got := imgHover.RGBAAt(x, sampleY); got != surface {
			t.Fatalf("hovering branch list painted scrollbar over right edge at (%d,%d): got=%v want surface=%v",
				x, sampleY, got, surface)
		}
	}

	tt.Scroll(rowRect.Center(), 0, 600)
	settleFrames(tt)
	lastRect, ok := tt.Find("fix/branch-19")
	if !ok {
		t.Fatalf("expected wheel scroll to work with hidden scrollbar; texts=%v", tt.Texts())
	}
	tt.ClickAt(myui.Point{X: lastRect.X + lastRect.W - 3, Y: lastRect.Center().Y})
	settleFrames(tt)
	if got := a.draftLocation.Peek().WorktreePath; got != "/shoal-test/wt-19" {
		t.Fatalf("clicking far right edge of branch row was intercepted: got %q, want /shoal-test/wt-19", got)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
}
