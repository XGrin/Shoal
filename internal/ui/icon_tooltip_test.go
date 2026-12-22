package ui

import (
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

func countUIText(tt *myui.Tester, want string) int {
	n := 0
	for _, s := range tt.Texts() {
		if s == want {
			n++
		}
	}
	return n
}

func TestIconButtonBaseTooltipsAndOverrides(t *testing.T) {
	lang := myui.NewSignal(LangEN)
	disabled := myui.NewSignal(true)

	view := func() {
		myui.Row().Style(s.Padding(24), s.Gap(12), s.Align(s.Center)).Children(func() {
			// 1. Static string label -> default hover tooltip matches label.
			iconBtn(icPlus, "New item", func() {})

			// 2. Reactive func() string label -> tooltip updates at runtime when signal changes.
			iconBtn(icPanelLeft, func() string {
				if lang.Get() == LangZH {
					return "左侧边栏"
				}
				return "Left sidebar"
			}, func() {})

			// 3. Explicit .Tooltip(...) override -> shorter hover text while preserving longer accessible label.
			iconBtn(icPencil, "Rename host homelab-nas", func() {}).Tooltip("Rename host")

			// 4. Disabled iconBtn -> hover tooltip still shows.
			iconBtn(icChevLeft, "Back", func() {}).Disabled(disabled.Get)
		})
	}

	tt := newUITester(t, view, 600, 200)
	defer tt.Close()
	settleFrames(tt)

	// Baseline: only accessible labels are present (count == 1 for each button label, 0 for tooltip-only text).
	if got := countUIText(tt, "New item"); got != 1 {
		t.Fatalf("baseline count for 'New item' = %d, want 1", got)
	}
	if got := countUIText(tt, "Rename host"); got != 0 {
		t.Fatalf("baseline count for 'Rename host' = %d, want 0", got)
	}

	// 1. Static string default tooltip on hover (1 label + 1 tooltip overlay = 2).
	if err := tt.Hover("New item"); err != nil {
		t.Fatalf("hover static iconBtn: %v", err)
	}
	tt.Advance(650 * time.Millisecond)
	tt.Frame()
	if got := countUIText(tt, "New item"); got != 2 {
		t.Fatalf("expected static iconBtn hover tooltip 'New item' (count 2), got %d, texts=%v", got, tt.Texts())
	}

	// 2. Reactive func() string tooltip updates when lang changes.
	if err := tt.Hover("Left sidebar"); err != nil {
		t.Fatalf("hover reactive iconBtn: %v", err)
	}
	tt.Advance(650 * time.Millisecond)
	tt.Frame()
	if got := countUIText(tt, "Left sidebar"); got != 2 {
		t.Fatalf("expected reactive iconBtn hover tooltip 'Left sidebar' (count 2), got %d, texts=%v", got, tt.Texts())
	}
	lang.Set(LangZH)
	tt.Frame()
	if got := countUIText(tt, "左侧边栏"); got != 2 {
		t.Fatalf("expected reactive iconBtn tooltip to update to '左侧边栏' (count 2), got %d, texts=%v", got, tt.Texts())
	}

	// 3. Explicit .Tooltip(...) override wins over default while keeping accessible label.
	if err := tt.Hover("Rename host homelab-nas"); err != nil {
		t.Fatalf("hover overridden iconBtn by accessible label: %v", err)
	}
	tt.Advance(650 * time.Millisecond)
	tt.Frame()
	if got := countUIText(tt, "Rename host"); got != 1 {
		t.Fatalf("expected overridden tooltip 'Rename host' (count 1), got %d, texts=%v", got, tt.Texts())
	}
	if got := countUIText(tt, "Rename host homelab-nas"); got != 1 {
		t.Fatalf("expected verbose accessible label only once (not duplicated as tooltip), got %d, texts=%v", got, tt.Texts())
	}

	// 4. Disabled iconBtn still displays its hover tooltip.
	if err := tt.Hover("Back"); err != nil {
		t.Fatalf("hover disabled iconBtn: %v", err)
	}
	tt.Advance(650 * time.Millisecond)
	tt.Frame()
	if got := countUIText(tt, "Back"); got != 2 {
		t.Fatalf("expected disabled iconBtn hover tooltip 'Back' (count 2), got %d, texts=%v", got, tt.Texts())
	}

	// 5. Keyboard focus displays tooltip immediately without waiting for hover delay.
	tt.MoveTo(myui.Point{X: 2, Y: 2})
	tt.Frame()
	if got := countUIText(tt, "New item"); got != 1 {
		t.Fatalf("expected hover tooltip hidden after pointer leave, count=%d", got)
	}
	tt.Key(0, myui.KeyTab)
	tt.Frame()
	if got := countUIText(tt, "New item"); got != 2 {
		t.Fatalf("expected keyboard-focused iconBtn to show tooltip immediately (count 2), got %d, texts=%v", got, tt.Texts())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
}

func TestTitlebarTooltipsAndDiffBadge(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	app := NewApp(mc, Options{Lang: LangEN, Theme: ThemeLight})

	tt := newUITester(t, app.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	// Ensure inspector starts closed and diffs are populated with valid DiffState.
	app.inspectorOpen.Set(false)
	app.diffs.Set([]*diffEntry{
		buildDiffEntry(client.DiffFile{Path: "internal/ui/icons.go", Status: "M", OldText: "old\n", NewText: "new\n"}, 0),
		buildDiffEntry(client.DiffFile{Path: "internal/ui/app.go", Status: "M", OldText: "old\n", NewText: "new\n"}, 0),
	})
	settleFrames(tt)

	// 1. Titlebar toggles and disabled history arrows show localized hover tooltips.
	for _, want := range []string{"Left sidebar", "Back", "Forward", "Right sidebar"} {
		tt.MoveTo(myui.Point{X: 2, Y: 2})
		tt.Frame()
		before := countUIText(tt, want)
		if err := tt.Hover(want); err != nil {
			t.Fatalf("hover titlebar control %q: %v", want, err)
		}
		tt.Advance(650 * time.Millisecond)
		tt.Frame()
		if got := countUIText(tt, want); got != before+1 {
			t.Fatalf("expected titlebar tooltip %q to appear (before=%d, got=%d), texts=%v", want, before, got, tt.Texts())
		}
	}

	// 2. Titlebar diff count pill shows descriptive localized tooltip with changed file count.
	tt.MoveTo(myui.Point{X: 2, Y: 2})
	tt.Frame()
	beforeDiff := countUIText(tt, "2 changed files")
	if err := tt.Hover("2 changed files"); err != nil {
		t.Fatalf("hover diff count pill: %v", err)
	}
	tt.Advance(650 * time.Millisecond)
	tt.Frame()
	if got := countUIText(tt, "2 changed files"); got != beforeDiff+1 {
		t.Fatalf("expected diff count pill tooltip '2 changed files' (before=%d, got=%d), texts=%v", beforeDiff, got, tt.Texts())
	}

	// Singular count + runtime language switching.
	app.diffs.Set([]*diffEntry{
		buildDiffEntry(client.DiffFile{Path: "internal/ui/icons.go", Status: "M", OldText: "old\n", NewText: "new\n"}, 0),
	})
	tt.Frame()
	if got := countUIText(tt, "1 changed file"); got != 2 {
		t.Fatalf("expected singular diff count pill tooltip '1 changed file' (count 2), got %d, texts=%v", got, tt.Texts())
	}
	app.lang.Set(LangZH)
	tt.Frame()
	if got := countUIText(tt, "1 个变更文件"); got != 2 {
		t.Fatalf("expected ZH diff count pill tooltip '1 个变更文件' (count 2), got %d, texts=%v", got, tt.Texts())
	}

	// 3. Clicking the diff count pill opens the inspector to the Changes/Diff tab.
	app.inspectorTab.Set(1)
	if err := tt.Click("1 个变更文件"); err != nil {
		t.Fatalf("click diff count pill: %v", err)
	}
	settleFrames(tt)
	if !app.inspectorOpen.Peek() {
		t.Fatal("expected clicking diff count pill to open the inspector")
	}
	if app.inspectorTab.Peek() != 0 {
		t.Fatalf("expected inspectorTab = 0 (Diff), got %d", app.inspectorTab.Peek())
	}

	// 4. Settings icon buttons with custom .Tooltip(...) overrides keep concise hover text.
	app.lang.Set(LangEN)
	app.visitSettings(settingsSecHosts)
	settleFrames(tt)
	tt.MoveTo(myui.Point{X: 2, Y: 2})
	tt.Frame()
	beforeRename := countUIText(tt, "Rename")
	beforeVerbose := countUIText(tt, "Rename homelab-nas")
	if err := tt.Hover("Rename homelab-nas"); err != nil {
		t.Fatalf("hover settings rename host button: %v", err)
	}
	tt.Advance(650 * time.Millisecond)
	tt.Frame()
	if got := countUIText(tt, "Rename"); got != beforeRename+1 {
		t.Fatalf("expected concise settings tooltip 'Rename' (before=%d, got=%d), texts=%v", beforeRename, got, tt.Texts())
	}
	if got := countUIText(tt, "Rename homelab-nas"); got != beforeVerbose {
		t.Fatalf("expected verbose settings label not duplicated as tooltip (before=%d, got=%d), texts=%v", beforeVerbose, got, tt.Texts())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
}
