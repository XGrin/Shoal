package ui

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	myui "github.com/egoist/mygo/ui"
)

type filesPanel struct {
	tt    *myui.Tester
	click func(string)
	has   func(string) bool
	wait  func(string)
}

// openFilesPanelWide opens the file viewer in the wide layout with README.md previewed.
func openFilesPanelWide(t *testing.T, a *App) filesPanel {
	t.Helper()
	tt := newUITester(t, a.View, 1400, 840)
	t.Cleanup(tt.Close)
	settleFrames(tt)
	has := func(label string) bool {
		_, ok := tt.Find(label)
		return ok
	}
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q: %v\ntexts=%v", label, err, tt.Texts())
		}
		settlePanelAnim(tt)
	}
	wait := func(label string) {
		t.Helper()
		waitForUI(t, tt, 2*time.Second, label, func() bool { return has(label) })
		settlePanelAnim(tt)
	}
	click("右侧边栏")
	click("文件查看器")
	wait("README.md")
	click("放大面板")
	wait("刷新")
	click("README.md")
	wait("隐藏文件列表")
	fs := a.panelSessionFor(a.activePanelScopePeek()).files
	waitForUI(t, tt, time.Second, "file preview", func() bool {
		return fs.selected.Peek() == "README.md" && !fs.loadingFile.Peek() && fs.fileContent.Peek() != ""
	})
	settleFrames(tt)
	return filesPanel{tt: tt, click: click, has: has, wait: wait}
}

func TestFilesPanelListToggleAndOpenMenu(t *testing.T) {
	var revealed, opened []string
	var openErr error
	a := NewApp(newPanelTester(client.NewMockClient(client.MockOptions{})), Options{Lang: LangZH,
		RevealPath: func(p string) { revealed = append(revealed, p) },
		OpenPath: func(p string) error {
			opened = append(opened, p)
			return openErr
		},
	})
	p := openFilesPanelWide(t, a)
	fs := a.panelSessionFor(a.activePanelScopePeek()).files
	previewShown := func() bool { return !p.has("选择一个文件以预览") && !p.has("正在加载…") }
	if !p.has("刷新") || !previewShown() {
		t.Fatal("wide layout should show the list beside the preview")
	}

	p.click("隐藏文件列表")
	if !fs.listHidden.Peek() || p.has("刷新") {
		t.Fatal("list stayed visible after hiding")
	}
	if !previewShown() || !p.has("显示文件列表") {
		t.Fatal("hiding the list lost the preview or its way back")
	}
	p.click("显示文件列表")
	if fs.listHidden.Peek() || !p.has("刷新") || !p.has("隐藏文件列表") {
		t.Fatal("list did not come back")
	}

	file := filepath.Join(a.currentPanelTarget().dir, "README.md")
	revealLabel := showInFileManagerLabel(LangZH)
	p.click("打开")
	p.wait("用默认应用打开")
	if !p.has(revealLabel) {
		t.Fatalf("open menu lacks %q", revealLabel)
	}
	p.click("用默认应用打开")
	if !slices.Equal(opened, []string{file}) {
		t.Fatalf("opened %v, want %q", opened, file)
	}
	// A default app that cannot open the file reports through a toast.
	openErr = errors.New("no default app")
	p.click("打开")
	p.click("用默认应用打开")
	p.wait("无法打开文件: no default app")
	if !slices.Equal(opened, []string{file, file}) {
		t.Fatalf("opened %v after the failed attempt", opened)
	}
	a.ctx.CloseToast("")
	p.click("打开")
	p.click(revealLabel)
	if !slices.Equal(revealed, []string{file}) {
		t.Fatalf("revealed %v, want %q", revealed, file)
	}

	// A hidden list stays hidden across files, but an empty preview brings it back.
	p.click("隐藏文件列表")
	p.click("还原面板")
	p.wait("返回")
	p.click("返回")
	p.wait("刷新")
	p.click("放大面板")
	p.wait("选择一个文件以预览")
	if !p.has("刷新") || !fs.listHidden.Peek() {
		t.Fatalf("empty wide preview must keep the list reachable (hidden=%v)", fs.listHidden.Peek())
	}
}

func TestFilesPanelWrapToggle(t *testing.T) {
	a := NewApp(newPanelTester(client.NewMockClient(client.MockOptions{})), Options{Lang: LangZH})
	p := openFilesPanelWide(t, a)
	fs := a.panelSessionFor(a.activePanelScopePeek()).files
	first := fs.preview
	if first == nil || first.SoftWrap {
		t.Fatalf("preview should start unwrapped: %+v", first)
	}
	p.click("自动换行")
	if !fs.wrap.Peek() || !fs.preview.SoftWrap {
		t.Fatal("wrap toggle ignored")
	}
	if fs.preview != first {
		t.Fatal("wrap toggle rebuilt the preview instead of refreshing it")
	}
	p.click("自动换行")
	if fs.preview.SoftWrap {
		t.Fatal("wrap toggle did not turn wrapping off")
	}

	// The choice carries over to the next file opened.
	p.click("自动换行")
	p.click(".agents")
	p.wait("skills")
	p.click("skills")
	p.wait("jujutsu-workflow-extra-long-name")
	p.click("jujutsu-workflow-extra-long-name")
	p.wait("SKILL.md")
	p.click("SKILL.md")
	waitForUI(t, p.tt, time.Second, "second file preview", func() bool {
		return fs.selected.Peek() == ".agents/skills/jujutsu-workflow-extra-long-name/SKILL.md" && !fs.loadingFile.Peek() && fs.preview != first
	})
	if !fs.preview.SoftWrap {
		t.Fatal("next file did not inherit the wrap choice")
	}
}
