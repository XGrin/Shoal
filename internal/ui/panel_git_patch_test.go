package ui

import (
	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"testing"
)

func TestGitPatchComment(t *testing.T) {
	a := NewApp(newPanelTester(client.NewMockClient(client.MockOptions{})), Options{Lang: LangZH})
	d := &editor.DiffState{Old: editor.NewBuffer("one\nold\n"), New: editor.NewBuffer("one\ntwo\nthree\n")}
	tt := myui.NewTester(func() {
		a.ctx = myui.Current()
		p := &workspacePanel{App: a, panelTarget: myui.Untrack(a.currentPanelTarget)}
		p.gitComments(d, "src/demo.go")
		editor.DiffView(d).Style(s.Width(s.Fill), s.Height(s.Fill))
	}, 480, 420)
	defer tt.Close()
	settleFrames(tt)
	a.draft.Set("draft")
	d.SetSelectedLines(editor.DiffLineRange{Side: editor.DiffNew, Start: 1, End: 2}, true)
	d.OnGutterButton(editor.DiffLineRange{Side: editor.DiffNew, Start: 1, End: 1})
	settleFrames(tt)
	tt.Type("review")
	if err := tt.Click("添加到对话"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	if got := a.draft.Peek(); got != "draft\n\nsrc/demo.go:2-3 (new)\n> two\n> three\nreview" {
		t.Fatal(got)
	}
	if got := gitCommentText(d, "demo", editor.DiffLineRange{Side: editor.DiffOld, Start: 1, End: 1}, "note"); got != "demo:2 (old)\n> old\nnote" {
		t.Fatal(got)
	}
	assertNoFloatingOwnedWrites(t, tt)
}
