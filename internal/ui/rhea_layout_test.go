package ui

import (
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	myui "github.com/egoist/mygo/ui"
)

func TestRheaDesktopSettingsNavigationAndThemeSwitch(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	var lastTheme ThemeMode = ThemeSystem
	app := NewApp(mc, Options{
		Lang:  LangZH,
		Theme: ThemeLight,
		OnThemeChange: func(m ThemeMode) {
			lastTheme = m
		},
	})
	app.visitSettings(settingsSecAppearance)

	tt := newUITester(t, app.View, 1240, 800)
	defer tt.Close()
	settleFrames(tt)

	if !tt.HasText("外观") || !tt.HasText("深色") || !tt.HasText("浅色") {
		t.Fatalf("missing appearance settings content: %v", tt.Texts())
	}

	// Switch theme via Rhea segmented choice
	if err := tt.Click("深色"); err != nil {
		t.Fatalf("click dark theme: %v", err)
	}
	settleFrames(tt)
	if app.themeMode.Peek() != ThemeDark || lastTheme != ThemeDark {
		t.Fatalf("expected ThemeDark, got signal=%v callback=%v", app.themeMode.Peek(), lastTheme)
	}

	// Visit remaining settings sections without reactive violations
	for _, sec := range []struct {
		nav  string
		want string
	}{
		{"快捷键", "回车发送"},
		{"主机", "homelab-nas"},
		{"Agent", "Codex"},
		{"项目", "添加项目"},
	} {
		if err := tt.Click(sec.nav); err != nil {
			t.Fatalf("click settings nav %q: %v", sec.nav, err)
		}
		settleFrames(tt)
		if !tt.HasText(sec.want) {
			t.Fatalf("section %q missing %q in %v", sec.nav, sec.want, tt.Texts())
		}
	}

	// Return to chat
	if err := tt.Click("返回"); err != nil {
		t.Fatalf("click back to chat: %v", err)
	}
	settleFrames(tt)
	if app.settingsOpen.Peek() {
		t.Fatal("settings stayed open after clicking back")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
}

func TestRheaTabletLayoutAndInspectorSheet(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	app := NewApp(mc, Options{Lang: LangZH, Theme: ThemeLight})

	// Tablet width (768 DIP): sidebar + main chat + bottom inspector sheet
	tt := newUITester(t, app.View, 768, 1024)
	defer tt.Close()
	tt.SetInsets(24, 0, 20, 0)
	settleFrames(tt)

	if classifyWidth(768) != layoutTablet {
		t.Fatalf("expected 768 to classify as layoutTablet")
	}

	// Open search palette as Dialog on tablet
	app.openSearchPalette()
	settleFrames(tt)
	if !tt.HasText("全部") {
		t.Fatalf("tablet search palette did not render scope tabs: %v", tt.Texts())
	}
	app.paletteOpen.Set(false)
	settleFrames(tt)

	// Open workspace inspector as bottom Sheet on tablet
	app.toggleInspector(layoutTablet)
	settleFrames(tt)
	if !app.mobileInspector.Peek() {
		t.Fatal("expected tablet inspector toggle to open mobileInspector sheet")
	}
	if !tt.HasText("变更") || !tt.HasText("主机") {
		t.Fatalf("tablet inspector sheet missing expected tabs: %v", tt.Texts())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
}

func TestRheaMobileNavigationSafeAreaAndSheets(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	app := NewApp(mc, Options{Lang: LangZH, Theme: ThemeDark})

	tt := newUITester(t, app.View, 390, 844)
	defer tt.Close()
	tt.SetInsets(59, 0, 34, 0)
	settleFrames(tt)

	// Home list shows unified sessions and top action capsule within viewport bounds
	if app.router.Path() != "/hosts" {
		t.Fatalf("expected initial mobile route /hosts, got %q", app.router.Path())
	}
	for _, label := range []string{"新建会话", "设置"} {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing mobile home button %q in %v", label, tt.Texts())
		}
		if r.X < 0 || r.X+r.W > 390 || r.Y < 0 {
			t.Fatalf("mobile home button %q out of viewport bounds: %+v", label, r)
		}
	}

	// Open Settings bottom sheet on mobile
	if err := tt.Click("设置"); err != nil {
		t.Fatalf("open mobile settings: %v", err)
	}
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	if !app.mobileSettings.Peek() || !tt.HasText("主机") {
		t.Fatalf("mobile settings sheet did not open cleanly: open=%v texts=%v", app.mobileSettings.Peek(), tt.Texts())
	}
	app.mobileSettings.Set(false)
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)

	// Navigate to /draft and back to /hosts
	if err := tt.Click("新建会话"); err != nil {
		t.Fatalf("click new session on mobile: %v", err)
	}
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	if app.router.Path() != "/draft" {
		t.Fatalf("expected /draft route, got %q", app.router.Path())
	}
	if err := tt.Click("返回"); err != nil {
		t.Fatalf("click mobile back from /draft: %v", err)
	}
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	if app.router.Path() != "/hosts" {
		t.Fatalf("expected return to /hosts, got %q", app.router.Path())
	}

	// Open a session and launch the inspector sheet
	if err := tt.Click("WSS 证书轮换与断线补齐 · codex · 空闲"); err != nil {
		t.Fatalf("open mobile session: %v", err)
	}
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	if app.router.Path() == "/hosts" {
		t.Fatalf("expected session route, stayed on %q", app.router.Path())
	}
	if err := tt.Click("右侧边栏"); err != nil {
		t.Fatalf("open mobile inspector: %v", err)
	}
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	if !app.mobileInspector.Peek() || !tt.HasText("变更") {
		t.Fatalf("mobile inspector sheet did not open: open=%v texts=%v", app.mobileInspector.Peek(), tt.Texts())
	}

	// Also verify no reactive rule violations
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
	_ = myui.KeyEscape
}
