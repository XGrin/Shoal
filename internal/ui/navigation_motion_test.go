package ui

import (
	"fmt"
	"image/color"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

func TestDesktopSettingsAndSectionFadeTransitions(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	app := NewApp(mc, Options{Lang: LangEN})
	tt := newUITester(t, app.View, 1200, 800)
	defer tt.Close()
	tt.Advance(500 * time.Millisecond)
	settleFrames(tt)

	// Entering desktop settings fades in and settles.
	app.visitSettings(settingsSecAppearance)
	tt.Frame()
	if !tt.HasText("Appearance") {
		t.Fatalf("expected Appearance settings visible; texts=%v", tt.Texts())
	}
	if !tt.Animating() {
		t.Fatal("expected desktopSettingsView to animate on enter")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)

	// Switching sections fades the new section in cleanly.
	app.visitSettings(settingsSecShortcuts)
	tt.Frame()
	if !tt.HasText("Shortcuts") {
		t.Fatalf("expected Shortcuts section visible; texts=%v", tt.Texts())
	}
	if !tt.Animating() {
		t.Fatal("expected settings section switch to animate")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected settings section fade to settle")
	}
}

func TestMobileDrilldownPageEnterAndExitTransitions(t *testing.T) {
	tt := newUITester(t, func() {
		myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16)).Children(func() {
			pickerPages("Back", func(push func(string, func())) {
				myui.Button("Open subpage").OnClick(func() {
					push("Details", func() {
						myui.Text("Subpage body")
					})
				})
			})
		})
	}, 390, 700)
	defer tt.Close()
	settleFrames(tt)

	if err := tt.Click("Open subpage"); err != nil {
		t.Fatalf("push drilldown page: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Subpage body") {
		t.Fatalf("expected drilldown subpage visible; texts=%v", tt.Texts())
	}
	if !tt.Animating() {
		t.Fatal("expected drilldown page to animate on enter")
	}
	tt.Advance(time.Second)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected drilldown page enter to settle")
	}

	if err := tt.Click("Back"); err != nil {
		t.Fatalf("pop drilldown page: %v", err)
	}
	tt.Frame()
	if tt.HasText("Subpage body") {
		t.Fatal("expected exiting drilldown page hidden from active tree")
	}
	if !tt.Animating() {
		t.Fatal("expected drilldown page to animate slide-out on exit")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected drilldown page exit to settle")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}

func TestSegmentedTabCopyButtonAndSkeletonMicroAnimations(t *testing.T) {
	tab := myui.NewSignal(0)
	tt := newUITester(t, func() {
		myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(20), s.Gap(16)).Children(func() {
			myui.Row().Style(segmentedTabsTrack()).Children(func() {
				segmentedTab(func() string { return "Tab A" }, func() bool { return tab.Get() == 0 }, func() { tab.Set(0) })
				segmentedTab(func() string { return "Tab B" }, func() bool { return tab.Get() == 1 }, func() { tab.Set(1) })
			})
			copyIconBtn(
				func() string { return "Copy text" },
				func() string { return "Copied" },
				func() string { return "hello" },
			)
			rheaSkeletonBar(140, 12)
		})
	}, 600, 400)
	defer tt.Close()
	settleFrames(tt)

	// 1. Segmented tab color/shadow transition
	if err := tt.Click("Tab B"); err != nil {
		t.Fatalf("click Tab B: %v", err)
	}
	tt.Frame()
	if !tt.Animating() {
		t.Fatal("expected segmentedTab switch to animate colors/shadow")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected segmentedTab transition to settle")
	}

	// 2. Copy button icon swap transition
	if err := tt.Click("Copy text"); err != nil {
		t.Fatalf("click Copy text: %v", err)
	}
	tt.Frame()
	if !tt.Animating() {
		t.Fatal("expected copyIconBtn to animate icon swap")
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected copyIconBtn swap animation to settle")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}

func TestSkeletonBarBreathingAndReduceMotionPixels(t *testing.T) {
	tt := newUITester(t, func() {
		myui.Column().Style(
			s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Hex("#ffffff")),
			s.Align(s.Center), s.Justify(s.Center),
		).Children(func() {
			rheaSkeletonBar(140, 24)
		})
	}, 240, 120)
	defer tt.Close()
	settleFrames(tt)

	sampleCenter := func() color.RGBA {
		img := tt.Image()
		return img.RGBAAt(120, 60)
	}

	// Across a full 1.5s period sampled every 375ms, breathing opacity must produce at least two
	// distinct rendered colors.
	seen := map[color.RGBA]bool{sampleCenter(): true}
	for range 3 {
		tt.Advance(375 * time.Millisecond)
		tt.Frame()
		seen[sampleCenter()] = true
	}
	if len(seen) < 2 {
		t.Fatalf("expected rheaSkeletonBar breathing pulse to vary rendered color across cycle, got %v", seen)
	}

	// Under ReduceMotion, opacity stays fixed at 1.0 across the entire cycle.
	tt.SetReduceMotion(true)
	tt.Frame()
	base := sampleCenter()
	for range 3 {
		tt.Advance(375 * time.Millisecond)
		tt.Frame()
		if got := sampleCenter(); got != base {
			t.Fatalf("expected rheaSkeletonBar color constant under ReduceMotion: base=%v got=%v", base, got)
		}
	}
	if tt.Animating() {
		t.Fatal("expected rheaSkeletonBar not to hold layout/transition animations active")
	}
}

func TestFileListScrollRestoredAfterPreviewHideAndShow(t *testing.T) {
	app := NewApp(newPanelTester(client.NewMockClient(client.MockOptions{})), Options{Lang: LangZH})
	fp := openFilesPanelWide(t, app)
	tt := fp.tt

	fs := app.panelSessionFor(app.activePanelScopePeek()).files
	entries := []protocol.Change{{Path: "README.md", Status: "file"}}
	for i := range 40 {
		entries = append(entries, protocol.Change{Path: fmt.Sprintf("file-%02d.go", i), Status: "file"})
	}
	fs.entries.Set(entries)
	settleFrames(tt)

	fs.listScroll.ScrollTo(0, 240)
	tt.Frame()
	tt.Frame()
	scrolledY := fs.listScroll.Y()
	if scrolledY < 100 {
		t.Fatalf("expected file list to scroll down before hiding, got Y=%.1f", scrolledY)
	}

	// Hide file list (triggers collapseRevealMotion exit) and wait to settle.
	fp.click("隐藏文件列表")
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)

	// Show file list again (remounts ScrollView with TrackScroll(fs.listScroll)) and verify offset restored.
	fp.click("显示文件列表")
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	restoredY := fs.listScroll.Y()
	if restoredY < scrolledY-2 || restoredY > scrolledY+2 {
		t.Fatalf("expected file list scroll offset restored after hide/show: before=%.1f after=%.1f", scrolledY, restoredY)
	}
}
