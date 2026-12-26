package ui

import (
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

func TestDialogSurfaceEnterAndExitTransition(t *testing.T) {
	open := myui.NewSignal(false)
	tt := newUITester(t, func() {
		myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24)).Children(func() {
			myui.Button("Open dialog").OnClick(func() { open.Set(true) })
			myui.Dialog(open, func(panel myui.Element) {
				panel.Style(dialogSurface(360)).Children(func() {
					myui.Text("Confirm action")
					myui.Button("Close").OnClick(func() { open.Set(false) })
				})
			})
		})
	}, 900, 600)
	defer tt.Close()
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected idle state before opening dialog")
	}

	open.Set(true)
	tt.Frame()
	if !tt.HasText("Confirm action") {
		t.Fatal("expected dialog content visible on open")
	}
	if !tt.Animating() {
		t.Fatal("expected dialogSurface to animate on enter")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected dialogSurface enter animation to settle")
	}

	open.Set(false)
	tt.Frame()
	if tt.HasText("Confirm action") {
		t.Fatal("expected exiting dialog content hidden from active tree")
	}
	if !tt.Animating() {
		t.Fatal("expected dialogSurface to animate on exit")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected dialogSurface exit animation to settle")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}

func TestPaletteOverlayBothModesAnimateEnterAndExit(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	app := NewApp(mc, Options{Lang: LangEN})
	tt := newUITester(t, app.View, 1200, 800)
	defer tt.Close()
	tt.Advance(600 * time.Millisecond)
	settleFrames(tt)

	for _, tc := range []struct {
		name string
		open func()
	}{
		{name: "search", open: func() { app.openSearchPalette() }},
		{name: "project", open: func() { app.openProjectPicker("", false, false) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.open()
			tt.Frame()
			if !app.paletteOpen.Peek() {
				t.Fatalf("expected palette open in %s mode", tc.name)
			}
			if !tt.Animating() {
				t.Fatalf("expected palette enter animation in %s mode", tc.name)
			}
			tt.Advance(300 * time.Millisecond)
			settleFrames(tt)

			tt.Key(0, myui.KeyEscape)
			tt.Frame()
			if app.paletteOpen.Peek() {
				t.Fatalf("expected Escape to close palette in %s mode", tc.name)
			}
			if !tt.Animating() {
				t.Fatalf("expected palette exit animation in %s mode", tc.name)
			}
			tt.Advance(300 * time.Millisecond)
			settleFrames(tt)
		})
	}
}

func TestPopoverAndActionMenuAnimateEnterAndExit(t *testing.T) {
	open := myui.NewSignal(false)
	tt := newUITester(t, func() {
		myui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(32), s.Gap(16), s.Align(s.Start)).Children(func() {
			anchor := myui.Button("Open picker").OnClick(func() { open.Set(!open.Peek()) })
			adaptivePicker(anchor, open, "Picker", sheetActions, LangEN, func(panel myui.Element) {
				panel.Style(pickerSurface(), s.Width(200)).Children(func() {
					myui.Text("Picker item")
				})
			}, myui.Placement{Side: myui.SideBottom, Align: s.Start, Offset: 4})

			menuBtn := myui.Row().Style(s.Height(28), s.Padding(0, 10), s.Align(s.Center)).
				Focusable().Role(myui.RoleButton).Label("Actions").
				PopoverMenuButton(func(m *myui.Menu) {
					styleActionMenu(m)
					m.Item("Menu choice").OnClick(func() {})
				})
			menuBtn.Children(func() { myui.Text("Actions") })
		})
	}, 1000, 600)
	defer tt.Close()
	settleFrames(tt)

	// 1. adaptivePicker desktop popover enter + exit
	open.Set(true)
	tt.Frame()
	if !tt.HasText("Picker item") {
		t.Fatal("expected adaptivePicker popover open")
	}
	if !tt.Animating() {
		t.Fatal("expected adaptivePicker desktop popover to animate on enter")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected adaptivePicker enter animation to settle")
	}

	open.Set(false)
	tt.Frame()
	if !tt.Animating() {
		t.Fatal("expected adaptivePicker desktop popover to animate on exit")
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected adaptivePicker exit animation to settle")
	}

	// 2. styleActionMenu PopoverMenuButton enter + exit
	if err := tt.Click("Actions"); err != nil {
		t.Fatalf("click menu trigger: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Menu choice") {
		t.Fatal("expected action menu open")
	}
	if !tt.Animating() {
		t.Fatal("expected styleActionMenu to animate on enter")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected styleActionMenu enter animation to settle")
	}

	tt.Key(0, myui.KeyEscape)
	tt.Frame()
	if !tt.Animating() {
		t.Fatal("expected styleActionMenu to animate on exit")
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected styleActionMenu exit animation to settle")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}

func TestToastAndTooltipAnimateEnterAndExit(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN})
	tt := newUITester(t, func() {
		c := myui.Current()
		app.ctx = c
		c.SetThemes(app.light, app.dark)
		c.SetTooltipStyle(tooltipMotion())
		app.setupToastViewport()
		myui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(40), s.Align(s.Start)).Children(func() {
			iconBtn(icPlus, "Create action", func() {})
		})
	}, 800, 500)
	defer tt.Close()
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected idle state before toast/tooltip")
	}

	// 1. Toast enter + exit
	toastID := app.ctx.AddToast(myui.Toast{Title: "Saved changes", Type: "success"})
	tt.Frame()
	if !tt.HasText("Saved changes") {
		t.Fatal("expected toast visible after AddToast")
	}
	if !tt.Animating() {
		t.Fatal("expected toast to animate on enter")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected toast enter animation to settle")
	}

	app.ctx.CloseToast(toastID)
	tt.Frame()
	if !tt.Animating() {
		t.Fatal("expected toast to animate on exit")
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected toast exit animation to settle")
	}

	// 2. Tooltip enter + exit
	if err := tt.Hover("Create action"); err != nil {
		t.Fatalf("hover iconBtn: %v", err)
	}
	tt.Advance(650 * time.Millisecond)
	tt.Frame()
	if got := countUIText(tt, "Create action"); got != 2 {
		t.Fatalf("expected tooltip shown (count 2), got %d", got)
	}
	if !tt.Animating() {
		t.Fatal("expected tooltip to animate on enter")
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected tooltip enter animation to settle")
	}

	tt.MoveTo(myui.Point{X: 2, Y: 2})
	tt.Frame()
	if !tt.Animating() {
		t.Fatal("expected tooltip to animate on exit")
	}
	tt.Advance(150 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected tooltip exit animation to settle")
	}
}

func TestOverlayMotionSettlesUnderReduceMotion(t *testing.T) {
	open := myui.NewSignal(false)
	tt := newUITester(t, func() {
		myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24)).Children(func() {
			myui.Dialog(open, func(panel myui.Element) {
				panel.Style(dialogSurface(360)).Children(func() {
					myui.Text("Reduced motion dialog")
				})
			})
		})
	}, 800, 500)
	defer tt.Close()
	tt.SetReduceMotion(true)
	settleFrames(tt)

	open.Set(true)
	tt.Frame()
	if !tt.HasText("Reduced motion dialog") {
		t.Fatal("expected dialog visible under ReduceMotion")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected dialog enter to settle under ReduceMotion")
	}

	open.Set(false)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected dialog exit to settle under ReduceMotion")
	}
}

func TestImageViewerAndCompactPickerTransitions(t *testing.T) {
	// 1. Image viewer DialogBase animates both enter and exit.
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN})
	viewerOpen := myui.NewSignal(false)
	items := []viewerItem{{key: "img-1", name: "photo.png", load: func() (myui.ImageSource, error) { return nil, errImageMissing }}}
	tt := newUITester(t, func() {
		c := myui.Current()
		app.ctx = c
		c.SetThemes(app.light, app.dark)
		myui.Box().Style(s.Width(s.Fill), s.Height(s.Fill))
		app.imageViewer(viewerOpen, func() []viewerItem { return items }, func() string { return "img-1" })
	}, 900, 600)
	defer tt.Close()
	settleFrames(tt)

	viewerOpen.Set(true)
	tt.Frame()
	if !tt.HasText("photo.png") {
		t.Fatal("expected image viewer visible on open")
	}
	if !tt.Animating() {
		t.Fatal("expected image viewer to animate on enter")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected image viewer enter animation to settle")
	}

	viewerOpen.Set(false)
	tt.Frame()
	if !tt.Animating() {
		t.Fatal("expected image viewer to animate on exit")
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected image viewer exit animation to settle")
	}

	// 2. Compact/mobile adaptivePicker uses mobile.Sheet cleanly without sticking.
	sheetOpen := myui.NewSignal(false)
	mob := newUITester(t, func() {
		myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16)).Children(func() {
			anchor := myui.Button("Open sheet").OnClick(func() { sheetOpen.Set(true) })
			adaptivePicker(anchor, sheetOpen, "Sheet picker", sheetActions, LangEN, func(panel myui.Element) {
				panel.Style(pickerSurface(), s.Width(200)).Children(func() {
					myui.Text("Sheet option")
				})
			}, myui.Placement{Side: myui.SideBottom, Align: s.Start, Offset: 4})
		})
	}, 390, 700)
	defer mob.Close()
	settleFrames(mob)

	sheetOpen.Set(true)
	mob.Advance(500 * time.Millisecond)
	settleFrames(mob)
	if !mob.HasText("Sheet option") {
		t.Fatal("expected compact adaptivePicker sheet visible")
	}
	sheetOpen.Set(false)
	mob.Advance(500 * time.Millisecond)
	settleFrames(mob)
	if mob.HasText("Sheet option") {
		t.Fatal("expected compact adaptivePicker sheet closed")
	}
	if u := mob.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads on mobile sheet: %v", u)
	}
}
