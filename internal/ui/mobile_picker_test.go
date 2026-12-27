package ui

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

func pickerTap(t *testing.T, tt *myui.Tester, label string) {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("missing %q: %v", label, tt.Texts())
	}
	tt.FingerDown(r.Center())
	tt.FingerUp(r.Center())
	tt.Advance(20 * time.Millisecond)
	tt.Advance(500 * time.Millisecond)
	settleFrames(tt)
}

func TestPhoneLocationPages(t *testing.T) {
	c := &delayedLocationClient{Client: client.NewMockClient(client.MockOptions{}), reply: make(chan []client.Worktree, 1)}
	defer close(c.reply)
	a := NewApp(c, Options{Lang: LangZH})
	a.createSession("local-mac", "", false)
	ws := a.currentWorkspace()
	branches := []string{"main", "fix/mobile"}
	for i := 0; i < 100; i++ {
		branches = append(branches, fmt.Sprintf("feature/very-long-name-for-a-branch-that-needs-to-be-truncated-%d", i))
	}
	c.reply <- []client.Worktree{{Path: ws.RootPath, Branches: branches}}
	tt := newUITester(t, func() {
		a.ctx = myui.Current()
		myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Justify(s.End)).Children(a.composerLocationButton)
	}, 320, 568)
	defer tt.Close()
	tt.SetInsets(30, 0, 20, 0)
	settleFrames(tt)
	waitForUI(t, tt, time.Second, "loaded checkout", func() bool {
		_, ok := tt.Find("macOS  ›  Shoal  ›  无引用")
		return ok
	})
	pickerTap(t, tt, "macOS  ›  Shoal  ›  无引用")
	pickerTap(t, tt, "macOS")
	pickerTap(t, tt, "返回")
	pickerTap(t, tt, "搜索分支")
	tt.SetInsets(30, 0, 260, 0)
	settleFrames(tt)
	tt.Type("fix/")
	tt.Advance(searchDebounceDelay)
	waitForUI(t, tt, time.Second, "filtered branch", func() bool { return tt.HasText("fix/mobile") && !tt.HasText("main") })
	r, ok := tt.Find("fix/mobile")
	if !ok || r.Y+r.H > 308 {
		t.Fatalf("branch behind keyboard: %v", r)
	}
	tt.SetInsets(30, 0, 20, 0)
	settleFrames(tt)
	pickerTap(t, tt, ws.Name)
	if r, ok := tt.Find("不在项目中工作"); !ok || r.X < 0 || r.X+r.W > 320 || tt.HasText("本地检出") {
		t.Fatalf("project page %v %v", r, tt.Texts())
	}
	pickerTap(t, tt, "返回")
	if !tt.HasText("fix/mobile") || tt.HasText("main") {
		t.Fatal("parent branch query lost")
	}
	pickerTap(t, tt, "本地检出")
	pickerTap(t, tt, "工作树")
	if !a.draftLocation.Peek().NewWorktree || a.locationMenuOpen.Peek() {
		t.Fatal("checkout selection failed")
	}
}

func TestPhoneModelBounds(t *testing.T) {
	for _, size := range [][2]float32{{320, 568}, {375, 667}, {390, 844}, {430, 932}, {844, 390}, {507, 768}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
			tt := newUITester(t, func() {
				a.ctx = myui.Current()
				myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Justify(s.Center)).Children(a.modelTrigger)
			}, size[0], size[1])
			defer tt.Close()
			tt.SetInsets(48, 0, 24, 0)
			settleFrames(tt)
			pickerTap(t, tt, "Model")
			for _, label := range []string{"Codex", "Claude Code"} {
				r, ok := tt.Find(label)
				if !ok || r.Y < 48 || r.X < 0 || r.X+r.W > float32(size[0]) || r.H < 44 {
					t.Fatalf("%s %v: %v", label, r, tt.Texts())
				}
			}
			pickerTap(t, tt, "Codex")
			if tt.Focused("搜索 Codex 模型…") {
				t.Fatal("automatic focus")
			}
			pickerTap(t, tt, "搜索 Codex 模型…")
			tt.SetInsets(48, 0, 200, 0)
			settleFrames(tt)
			tt.Type("mini")
			tt.Advance(searchDebounceDelay)
			settleFrames(tt)
			if row, ok := tt.Find("gpt-5.4-mini"); !ok || row.Y < 48 || row.Y+row.H > size[1]-200 {
				t.Fatalf("result behind keyboard: %v", row)
			}
			pickerTap(t, tt, "gpt-5.4-mini")
			if a.modelMenuOpen.Peek() || a.model.Peek() != "gpt-5.4-mini" {
				t.Fatalf("selection failed: %v", tt.Texts())
			}
		})
	}
}

func TestPhoneSessionActions(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, a.View, 320, 568)
	defer tt.Close()
	tt.SetInsets(32, 0, 24, 0)
	settleFrames(tt)
	row, ok := tt.Find("WSS 证书轮换与断线补齐 · codex · 空闲")
	if !ok {
		t.Fatal(tt.Texts())
	}
	tt.FingerDown(row.Center())
	tt.Advance(700 * time.Millisecond)
	tt.FingerUp(row.Center())
	tt.Advance(20 * time.Millisecond)
	tt.Advance(500 * time.Millisecond)
	settleFrames(tt)
	pickerTap(t, tt, sideCopy[LangZH])
	if !tt.HasText("会话 ID") || !tt.HasText(sideResumeCommand[LangZH]) || tt.HasText(sideArchive[LangZH]) {
		t.Fatal(tt.Texts())
	}
	pickerTap(t, tt, sideResumeCommand[LangZH])
	if got := tt.Clipboard(); got != "codex resume thread_remote_edge" {
		t.Fatalf("mobile resume command clipboard = %q", got)
	}
	tt.FingerDown(row.Center())
	tt.Advance(700 * time.Millisecond)
	tt.FingerUp(row.Center())
	tt.Advance(20 * time.Millisecond)
	tt.Advance(500 * time.Millisecond)
	settleFrames(tt)
	pickerTap(t, tt, sidePin[LangZH])
	if !tt.HasText("已置顶") || a.router.Path() != "/hosts" {
		t.Fatal(tt.Texts())
	}
}

func TestPhoneCopyResumeCommandDisabled(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{IncludeResumeFixtures: true}), Options{Lang: LangZH})
	tt := newUITester(t, a.View, 390, 844)
	defer tt.Close()
	tt.SetInsets(32, 0, 24, 0)
	settleFrames(tt)

	longPressCopy := func(rowLabel string, lang Lang) {
		t.Helper()
		row, ok := tt.Find(rowLabel)
		if !ok {
			t.Fatalf("missing session row %q: %v", rowLabel, tt.Texts())
		}
		tt.FingerDown(row.Center())
		tt.Advance(700 * time.Millisecond)
		tt.FingerUp(row.Center())
		tt.Advance(20 * time.Millisecond)
		tt.Advance(500 * time.Millisecond)
		settleFrames(tt)
		pickerTap(t, tt, sideCopy[lang])
	}

	dismissSheet := func() {
		tt.Key(0, myui.KeyEscape)
		tt.Advance(500 * time.Millisecond)
		settleFrames(tt)
		tt.Key(0, myui.KeyEscape)
		tt.Advance(500 * time.Millisecond)
		settleFrames(tt)
	}

	cases := []struct {
		name     string
		lang     Lang
		rowLabel string
		sentinel string
	}{
		{
			name:     "zh unstarted",
			lang:     LangZH,
			rowLabel: "WSS 证书轮换与断线补齐 · codex · 空闲",
			sentinel: "keep-zh-unstarted",
		},
		{
			name:     "zh acp",
			lang:     LangZH,
			rowLabel: "通用 ACP 会话 · acp · 空闲",
			sentinel: "keep-zh-acp",
		},
		{
			name:     "en unstarted",
			lang:     LangEN,
			rowLabel: "WSS 证书轮换与断线补齐 · codex · Idle",
			sentinel: "keep-en-unstarted",
		},
		{
			name:     "en acp",
			lang:     LangEN,
			rowLabel: "通用 ACP 会话 · acp · Idle",
			sentinel: "keep-en-acp",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a.lang.Set(tc.lang)
			settleFrames(tt)
			tt.SetClipboard(tc.sentinel)

			longPressCopy(tc.rowLabel, tc.lang)
			r, ok := tt.Find(sideResumeCommand[tc.lang])
			if !ok {
				t.Fatalf("missing %q row: %v", sideResumeCommand[tc.lang], tt.Texts())
			}
			tt.FingerDown(r.Center())
			tt.FingerUp(r.Center())
			tt.Advance(500 * time.Millisecond)
			settleFrames(tt)
			if got := tt.Clipboard(); got != tc.sentinel {
				t.Fatalf("tapping disabled sheet row changed clipboard to %q, want %q", got, tc.sentinel)
			}
			dismissSheet()
		})
	}
}

func TestPickerDialogKeepsPresentationWhileKeyboardChanges(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	open := myui.NewSignal(false)
	query := myui.NewSignal("")
	tt := newUITester(t, func() {
		a.ctx = myui.Current()
		myui.Button("打开").OnClick(func() { open.Set(true) })
		pickerDialog(open, "搜索", LangZH, func(panel myui.Element) {
			myui.TextInputBase(query).Label("搜索项目").AutoFocus()
		})
	}, 1024, 768)
	defer tt.Close()
	tt.SetInsets(24, 0, 20, 0)
	settleFrames(tt)
	if err := tt.Click("打开"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	if !tt.Focused("搜索项目") {
		t.Fatal("dialog search did not focus")
	}
	search, _ := tt.Find("搜索项目")
	width := search.W

	tt.SetInsets(24, 0, 420, 0)
	settleFrames(tt)
	search, ok := tt.Find("搜索项目")
	if !ok || !tt.Focused("搜索项目") || math.Abs(float64(search.W-width)) > 1 {
		t.Fatalf("keyboard inset replaced the open dialog: width %.1f -> %.1f, focused=%v", width, search.W, tt.Focused("搜索项目"))
	}
	tt.SetInsets(24, 0, 20, 0)
	settleFrames(tt)
	search, ok = tt.Find("搜索项目")
	if !ok || !tt.Focused("搜索项目") || math.Abs(float64(search.W-width)) > 1 {
		t.Fatalf("keyboard dismissal replaced the open dialog: width %.1f -> %.1f, focused=%v", width, search.W, tt.Focused("搜索项目"))
	}
}

func TestSearchPaletteKeepsPresentationWhileKeyboardChanges(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1024, 768)
	defer tt.Close()
	tt.SetInsets(24, 0, 20, 0)
	settleFrames(tt)
	a.openSearchPalette()
	settleFrames(tt)
	if err := tt.Focus("Command palette search"); err != nil {
		t.Fatal(err)
	}
	width, ok := tt.Find("Command palette search")
	if !ok || !tt.Focused("Command palette search") {
		t.Fatal("palette search did not focus")
	}

	tt.SetInsets(24, 0, 420, 0)
	settleFrames(tt)
	search, ok := tt.Find("Command palette search")
	if !ok || !tt.Focused("Command palette search") || math.Abs(float64(search.W-width.W)) > 1 {
		t.Fatalf("keyboard inset replaced the open palette: width %.1f -> %.1f, focused=%v", width.W, search.W, tt.Focused("Command palette search"))
	}
	tt.SetInsets(24, 0, 20, 0)
	settleFrames(tt)
	search, ok = tt.Find("Command palette search")
	if !ok || !tt.Focused("Command palette search") || math.Abs(float64(search.W-width.W)) > 1 {
		t.Fatalf("keyboard dismissal replaced the open palette: width %.1f -> %.1f, focused=%v", width.W, search.W, tt.Focused("Command palette search"))
	}
}

func TestActionSheetClosingIgnoresRepeatedEnter(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	calls := 0
	tt := newUITester(t, func() {
		a.ctx = myui.Current()
		show := a.actionSheet(myui.NewSignal(false))
		myui.Button("打开操作").OnClick(func() {
			show([]pickerAction{{label: "执行动作", run: func() { calls++ }}})
		})
	}, 500, 800)
	defer tt.Close()
	settleFrames(tt)
	pickerTap(t, tt, "打开操作")
	if err := tt.Focus("执行动作"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, myui.KeyEnter)
	tt.Advance(30 * time.Millisecond)
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if calls != 1 {
		t.Fatalf("action ran %d times during sheet dismissal", calls)
	}
}

func TestSessionActionSheetFollowsLanguage(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, a.View, 390, 844)
	defer tt.Close()
	settleFrames(tt)
	a.lang.Set(LangEN)
	settleFrames(tt)
	label := "WSS 证书轮换与断线补齐 · codex · Idle"
	row, ok := tt.Find(label)
	if !ok {
		t.Fatalf("missing session row: %v", tt.Texts())
	}
	tt.FingerDown(row.Center())
	tt.Advance(600 * time.Millisecond)
	tt.FingerUp(row.Center())
	tt.Advance(500 * time.Millisecond)
	settleFrames(tt)
	if _, ok := tt.Find("Actions"); !ok {
		t.Fatal("session action sheet label did not follow language")
	}
	pickerTap(t, tt, sideCopy[LangEN])
	if _, ok := tt.Find(stringsFor(LangEN).Back); !ok {
		t.Fatalf("submenu back label did not follow language: %v", tt.Texts())
	}
}

func TestNarrowWindowSessionContextMenu(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, a.View, 500, 800)
	defer tt.Close()
	settleFrames(tt)

	label := "WSS 证书轮换与断线补齐 · codex · 空闲"
	for name, open := range map[string]func() error{
		"right click": func() error { return tt.RightClick(label) },
		"keyboard context menu": func() error {
			if err := tt.Focus(label); err != nil {
				return err
			}
			tt.Key(0, myui.KeyContextMenu)
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			if err := open(); err != nil {
				t.Fatal(err)
			}
			settleFrames(tt)
			if !tt.HasText(sideArchive[LangZH]) {
				t.Fatalf("session context menu did not open: %v", tt.Texts())
			}
			tt.Key(0, myui.KeyEscape)
			settleFrames(tt)
		})
	}
}

func TestPhoneDraftPickers(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, a.View, 390, 844)
	defer tt.Close()
	tt.SetInsets(59, 0, 34, 0)
	settleFrames(tt)
	pickerTap(t, tt, "新建会话")
	pickerTap(t, tt, "Permission")
	if !a.permMenuOpen.Peek() {
		t.Fatal(tt.Texts())
	}
	pickerTap(t, tt, a.strPeek().PermAsk)
	if a.permMenuOpen.Peek() {
		t.Fatal("permission picker still open")
	}
	pickerTap(t, tt, "Model")
	tab, ok := tt.Find("Codex")
	if !ok {
		t.Fatal(tt.Texts())
	}
	start := myui.Point{X: 195, Y: tab.Y - 14}
	end := myui.Point{X: 195, Y: start.Y - 110}
	tt.FingerDown(start)
	tt.FingerMove(end)
	tt.FingerUp(end)
	tt.Advance(500 * time.Millisecond)
	settleFrames(tt)
	after, ok := tt.Find("Codex")
	if !ok || after.Y >= tab.Y || after.Y < 59 {
		t.Fatalf("expand: %v -> %v", tab, after)
	}
	pickerTap(t, tt, "Codex")
	pickerTap(t, tt, "Favorite gpt-5.4-mini")
	if !a.modelMenuOpen.Peek() {
		t.Fatal("favorite dismissed picker")
	}
	pickerTap(t, tt, "gpt-5.4-mini")
	if a.modelMenuOpen.Peek() || a.model.Peek() != "gpt-5.4-mini" {
		t.Fatal(tt.Texts())
	}
}

func TestPhoneGitBranchPicker(t *testing.T) {
	a := NewApp(newPanelTester(client.NewMockClient(client.MockOptions{})), Options{Lang: LangZH})
	tt := newUITester(t, a.View, 390, 844)
	defer tt.Close()
	tt.SetInsets(59, 0, 34, 0)
	settleFrames(tt)
	pickerTap(t, tt, "WSS 证书轮换与断线补齐 · codex · 空闲")
	pickerTap(t, tt, "右侧边栏")
	pickerTap(t, tt, "更改")
	waitForUI(t, tt, 2*time.Second, "changes", func() bool { return tt.HasText("demo.go") })
	pickerTap(t, tt, "切换分支")
	waitForUI(t, tt, 2*time.Second, "branches", func() bool { return tt.HasText("feat/ui") })
	if tt.Focused("搜索分支") {
		t.Fatal("branch picker auto-focused")
	}
	pickerTap(t, tt, "新建分支")
	tt.SetInsets(59, 0, 330, 0)
	settleFrames(tt)
	r, ok := tt.Find("取消")
	if !ok || r.Y < 59 || r.Y+r.H > 514 {
		t.Fatalf("cancel outside visible viewport: %v %v", r, tt.Texts())
	}
	pickerTap(t, tt, "取消")
	if tt.HasText("分支名称") || !a.mobileInspector.Peek() {
		t.Fatal(tt.Texts())
	}
}

func TestPhoneProjectActions(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	ws := a.currentWorkspace()
	tt := newUITester(t, func() {
		a.ctx = myui.Current()
		a.settingsProjectsSection()
		a.projectIconDialog()
	}, 320, 568)
	defer tt.Close()
	tt.SetInsets(24, 0, 20, 0)
	settleFrames(tt)
	pickerTap(t, tt, fmt.Sprintf(projMoreFor[LangZH], ws.Name))
	pickerTap(t, tt, projChangeIcon[LangZH])
	if a.iconPickingProject.Peek().WorkspaceID != ws.ID {
		t.Fatal(tt.Texts())
	}
	if r, ok := tt.Find(a.strPeek().CloseHint); !ok || r.X < 0 || r.X+r.W > 320 {
		t.Fatalf("icon chooser close: %v %v", r, tt.Texts())
	}
}

func TestCompactPaletteTouchTargets(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, a.View, 390, 844)
	defer tt.Close()
	tt.SetInsets(44, 0, 34, 0)
	settleFrames(tt)
	a.openSearchPalette()
	settleFrames(tt)
	tt.Advance(time.Second)
	settleFrames(tt)
	for label, minHeight := range map[string]float32{"Command palette search": 44, a.strPeek().NewSession: 48} {
		if r, ok := tt.Find(label); !ok || r.H < minHeight || r.W <= 0 {
			t.Fatalf("%s touch target: %+v found=%v", label, r, ok)
		}
	}
}
