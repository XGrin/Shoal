package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// Each expanded row owns its request. Closing one row cannot replace another row's patch.
func (p *workspacePanel) gitPatch(g *panelGitState, file string, inline bool, revision string) {
	ctx, cancel := context.WithCancel(context.Background())
	myui.OnCleanup(cancel)
	result := myui.NewSignal[*client.DiffFile](nil)
	problem := myui.NewSignal("")
	loading := myui.NewSignal(true)
	var reqSeq uint64
	fetch := func() {
		reqSeq++
		seq := reqSeq
		if !loading.Peek() {
			loading.Set(true)
		}
		if problem.Peek() != "" {
			problem.Set("")
		}
		req := protocol.RepositoryRequest{WorkspaceID: p.workspace, Checkout: p.dir, SessionID: p.parent, Action: "diff", Path: file, Revision: revision}
		if revision == "" {
			req.Scope = g.scope.Peek()
			req.Branch = g.base
		}
		go func() {
			timed, stop := context.WithTimeout(ctx, 20*time.Second)
			defer stop()
			r, err := p.client.(repositoryClient).Repository(timed, p.host, req)
			p.postUI(func() {
				if ctx.Err() != nil || seq != reqSeq {
					return
				}
				loading.Set(false)
				if err != nil {
					problem.Set(formatClientErr(stringsFor(p.panelTarget.lang), err))
					return
				}
				if problem.Peek() != "" {
					problem.Set("")
				}
				next := client.DiffFile{Path: file, OldText: r.Before, NewText: r.After}
				if prev := result.Peek(); prev != nil && prev.OldText == next.OldText && prev.NewText == next.NewText {
					return
				}
				result.Set(&next)
			})
		}()
	}
	fetch()
	// Silently refresh diff when repository status updates, preserving DiffState and open
	// line comments whenever this file's before/after text did not change.
	if revision == "" {
		myui.Watch(g.status.Get, func(cur, prev *protocol.RepositoryResult) {
			if cur == nil || cur == prev {
				return
			}
			fetch()
		})
	}
	notice := func(text string) {
		if inline {
			myui.Row().Style(s.Width(s.Fill), s.Padding(12, 12), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				myui.Text(text).Style(s.FontSize(12), s.TextColor(colTextTertiary))
			})
			return
		}
		panelEmptyCenter(icPanelChanges, text)
	}
	myui.Dynamic(func() {
		if msg := problem.Get(); msg != "" {
			title := p.tr("无法加载差异", "Couldn't load diff")
			retryLabel := p.tr("重试", "Retry")
			if inline {
				inlineErrorRow(title, msg, retryLabel, loading.Get, fetch)
			} else {
				panelErrorState(title, msg, retryLabel, loading.Get, fetch)
			}
			return
		}
		f := result.Get()
		if f == nil {
			if inline {
				loadingMessage(p.tr("正在加载差异…", "Loading diff…"))
			} else {
				panelLoading(p.tr("正在加载差异…", "Loading diff…"))
			}
			return
		}
		if f.OldText == "" && f.NewText == "" {
			notice(p.tr("空文件", "Empty file"))
			return
		}
		if f.OldText == f.NewText {
			notice(p.tr("没有文本差异", "No textual changes"))
			return
		}
		d := buildDiffEntry(*f, p.diffLayout.Get()).state
		d.Wrap = g.wrap.Get()
		d.FitContent = inline
		d.Theme = &editor.Theme{Background: colSurfaceRaised}
		if revision == "" {
			p.gitComments(d, file)
		}
		if inline {
			editor.DiffView(d).Style(s.Width(s.Fill))
			return
		}
		editor.DiffView(d).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0))
	})
}

func (p *workspacePanel) gitComments(d *editor.DiffState, file string) {
	note := myui.NewSignal("")
	var lines editor.DiffLineRange
	d.LineSelection = true
	d.OnGutterButton = func(line editor.DiffLineRange) {
		if sel, ok := d.SelectedLines(); ok && sel.Side == line.Side && sel.Start <= line.Start && line.Start <= sel.End {
			line = sel
		}
		lines = line
		d.Annotations = []editor.DiffAnnotation{{Side: line.Side, Line: line.End, Key: line, Height: 100}}
		d.Refresh()
	}
	closeNote := func() { d.Annotations = nil; note.Set(""); d.Refresh() }
	submitNote := func() {
		if strings.TrimSpace(note.Peek()) == "" || p.activePanelScopePeek() != p.scopeKey() {
			return
		}
		comment := gitCommentText(d, file, lines, note.Peek())
		draft := p.draft.Peek()
		if draft != "" {
			draft += "\n\n"
		}
		p.draft.Set(draft + comment)
		closeNote()
		p.inspectorExpanded.Set(false)
	}
	d.RenderAnnotation = func(_ editor.DiffAnnotation) {
		myui.Column().Style(s.Width(s.Fill), s.Padding(5), s.Gap(4), s.Background(colCanvasBg)).Children(func() {
			ta := myui.TextArea(note).Lines(1, 2).Placeholder(p.tr("说说这里要怎么改…", "Suggest a change…"))
			ta.AutoFocus().Style(s.Width(s.Fill), s.MinWidth(0), s.MinHeight(36), s.Height(48), s.FontSize(12))
			ta.OnKey(func(ev myui.KeyEvent) bool {
				if ev.Key == myui.KeyEscape {
					closeNote()
					return true
				}
				if ev.Key == myui.KeyEnter && (ev.Mods == myui.Cmd || ev.Mods == myui.Ctrl) && !ta.Composing() {
					submitNote()
					return true
				}
				return false
			})
			myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.End), s.Gap(6)).Children(func() {
				iconBtn(icClose, p.tr("取消", "Cancel"), closeNote)
				canSubmit := func() bool { return strings.TrimSpace(note.Get()) != "" }
				myui.Row().Style(
					s.Height(26), s.Padding(0, 11), s.Align(s.Center), s.Radius(rheaRadiusControl),
					s.Background(colPrimaryBg), s.Hover(s.Background(colPrimaryHover)), s.Pressed(s.Opacity(0.8)),
					s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)),
					s.Cursor(s.CursorPointer), s.NoShrink(true),
				).Disabled(func() bool { return !canSubmit() }).Focusable().Role(myui.RoleButton).Label(p.tr("添加到对话", "Add to chat")).OnClick(submitNote).Children(func() {
					myui.Text(p.tr("添加到对话", "Add to chat")).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colPrimaryInk), s.NoWrap(true))
				})
			})
		})
	}
}

func gitCommentText(d *editor.DiffState, file string, lines editor.DiffLineRange, note string) string {
	buf, side := d.New, "new"
	if lines.Side == editor.DiffOld {
		buf, side = d.Old, "old"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s:%d", file, lines.Start+1)
	if lines.End > lines.Start {
		fmt.Fprintf(&b, "-%d", lines.End+1)
	}
	fmt.Fprintf(&b, " (%s)\n", side)
	for i := lines.Start; i <= lines.End; i++ {
		fmt.Fprintf(&b, "> %s\n", buf.Line(i))
	}
	b.WriteString(strings.TrimSpace(note))
	return b.String()
}
