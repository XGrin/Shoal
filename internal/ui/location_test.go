package ui

import (
	"image"
	"slices"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

func TestLocationSubmenuMatchesZeron(t *testing.T) {
	c := &delayedLocationClient{Client: client.NewMockClient(client.MockOptions{}), reply: make(chan []client.Worktree, 1)}
	defer close(c.reply)
	a := NewApp(c, Options{Lang: LangZH})
	a.createSession("local-mac", "", false)
	hosts := slices.Clone(a.hosts.Peek())
	for i := range hosts {
		hosts[i].SupportsSessionLocations = true
	}
	a.hosts.Set(hosts)
	ws := a.currentWorkspace()

	c.reply <- []client.Worktree{
		{Path: ws.RootPath, Head: "66c45e9d4c3c041792c721b5796e0376ce86644f"},
		{Path: "/shoal-test/worktrees/8ac57529-cca5-4bf4-968b-4e70c2cfd231", Head: "9760f86dce814cca75778a8a9013af141e77db97"},
		{Path: "/shoal-test/worktrees/aed5a959-05b3-445e-ae6d-65daa79ba206", Head: "9760f86dce814cca75778a8a9013af141e77db97"},
	}

	tt := myui.NewTester(func() {
		a.ctx = myui.Current()
		myui.Column().Style(s.Width(800), s.Height(600), s.Justify(s.End), s.Padding(12)).Children(func() {
			a.composerLocationButton()
		})
	}, 800, 600)
	defer tt.Close()
	for i := 0; i < 100 && !tt.HasText("macOS  ›  Shoal  ›  无引用"); i++ {
		time.Sleep(time.Millisecond)
		tt.Frame()
	}
	settleFrames(tt)
	trigRect, ok := tt.Find("macOS  ›  Shoal  ›  无引用")
	if !ok {
		t.Fatalf("missing trigger: %v", tt.Texts())
	}

	tt.ClickAt(trigRect.Center())
	settleFrames(tt)
	locRect, ok := tt.Find("本地检出")
	if !ok {
		t.Fatalf("missing 本地检出 row: %v", tt.Texts())
	}
	tt.MoveTo(locRect.Center())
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

	tt.MoveTo(wtModeRect.Center())
	settleFrames(tt)
	tt.ClickAt(wtModeRect.Center())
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
	hosts := slices.Clone(a.hosts.Peek())
	for i := range hosts {
		hosts[i].SupportsSessionLocations = true
	}
	a.hosts.Set(hosts)
	ws := a.currentWorkspace()
	c.reply <- []client.Worktree{{Path: ws.RootPath, Head: "66c45e9d4c3c041792c721b5796e0376ce86644f"}}

	tt := myui.NewTester(func() {
		a.ctx = myui.Current()
		myui.Column().Style(s.Width(600), s.Height(500), s.Justify(s.End), s.Padding(16), s.Background(s.Hex("#f5f5f7"))).Children(func() {
			a.composerLocationButton()
		})
	}, 600, 500)
	defer tt.Close()
	for i := 0; i < 100 && !tt.HasText("macOS  ›  Shoal  ›  无引用"); i++ {
		time.Sleep(time.Millisecond)
		tt.Frame()
	}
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

	// Pointer open + Escape close must not paint a keyboard focus ring around the trigger.
	tt.ClickAt(trigRect.Center())
	settleFrames(tt)
	if !a.locationMenuOpen.Peek() {
		t.Fatal("expected location menu open")
	}
	tt.Key(0, myui.KeyEscape)
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if got := ringSample(tt.Image()); got != baseline {
		t.Fatalf("pointer-opened location trigger painted stuck focus ring: got %v, baseline %v", got, baseline)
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
	tt.Advance(200 * time.Millisecond)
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
