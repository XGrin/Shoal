package ui

import (
	"context"
	"fmt"
	"sort"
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
		viewStyle := s.Of(s.Grow(1), s.Width(s.Fill), s.MinHeight(0))
		if inline {
			viewStyle = s.Width(s.Fill)
		}
		p.renderDiffViewWithQuotePopover(d, file, viewStyle, !p.isMobileViewport(), func() bool {
			return p.activePanelScopePeek() == p.scopeKey()
		}, func() {
			p.inspectorExpanded.Set(false)
			p.mobileInspector.Set(false)
		})
	})
}

func buildDiffQuoteItem(d *editor.DiffState, file string, lines editor.DiffLineRange, note string) (quoteItem, bool) {
	if d == nil {
		return quoteItem{}, false
	}
	buf, side := d.New, "new"
	if lines.Side == editor.DiffOld {
		buf, side = d.Old, "old"
	}
	if buf == nil || buf.LineCount() == 0 {
		return quoteItem{}, false
	}
	n := buf.LineCount()
	start := max(0, min(lines.Start, n-1))
	end := max(start, min(lines.End, n-1))
	snippetLines := make([]string, 0, end-start+1)
	for i := start; i <= end; i++ {
		snippetLines = append(snippetLines, buf.Line(i))
	}
	return quoteItem{
		kind:       quoteDiffLines,
		sourceFile: file,
		startLine:  start + 1,
		endLine:    end + 1,
		diffSide:   side,
		text:       strings.Join(snippetLines, "\n"),
		comment:    normalizeInlineComment(note),
	}, true
}

func diffQuoteHeaderLabel(file string, lines editor.DiffLineRange) string {
	side := "new"
	if lines.Side == editor.DiffOld {
		side = "old"
	}
	if lines.End > lines.Start {
		return fmt.Sprintf("%s:%d-%d (%s)", file, lines.Start+1, lines.End+1, side)
	}
	return fmt.Sprintf("%s:%d (%s)", file, lines.Start+1, side)
}

func diffLineAtY(d *editor.DiffState, side editor.DiffSide, contentY float64) int {
	buf := d.New
	if side == editor.DiffOld {
		buf = d.Old
	}
	if buf == nil || buf.LineCount() <= 1 {
		return 0
	}
	n := buf.LineCount()
	idx := sort.Search(n, func(i int) bool {
		return d.LineTop(side, i) > contentY
	}) - 1
	return max(0, min(idx, n-1))
}

// renderDiffViewWithQuotePopover renders editor.DiffView and, on non-mobile
// viewports, attaches a floating PopoverBase comment card anchored to the
// selected diff line range (single click, Shift+click, gutter line-number drag,
// or dragging the gutter + button across multiple lines) so commenting floats
// over code without shifting subsequent diff lines downward.
func (a *App) renderDiffViewWithQuotePopover(d *editor.DiffState, file string, viewStyle s.Attr, enableQuotes bool, canAct func() bool, afterCommit func()) {
	if d == nil {
		return
	}
	d.Annotations = nil
	d.RenderAnnotation = nil
	if !enableQuotes {
		d.LineSelection = false
		d.OnLineSelection = nil
		d.OnGutterButton = nil
		d.RenderGutterButton = nil
		editor.DiffView(d).Style(viewStyle)
		return
	}

	open := myui.NewSignal(false)
	note := myui.NewSignal("")
	linesSig := myui.NewSignal(editor.DiffLineRange{})
	anchorX := myui.NewSignal(float32(16))
	anchorY := myui.NewSignal(float32(0))
	draggingLine := myui.NewSignal(false)
	var selGen uint64
	var keepSelectionOnClose bool
	var gutterAnchorLine *editor.DiffLineRange
	var keyAnchorLine int
	var keyFocusLine int
	var keyAnchorSide editor.DiffSide
	var hasKeyAnchor bool
	mounted := true

	wrap := myui.Box().Style(s.Position(s.Relative), viewStyle)

	openPopoverFor := func(line editor.DiffLineRange) {
		if !mounted || a.isMobileViewportPeek() {
			return
		}
		if focused := a.focusedConversationPeek(); focused == nil || focused.activeSessionProjectRemovedPeek() {
			return
		}
		if canAct != nil && !canAct() {
			return
		}
		y := float32(d.LineTop(line.Side, line.End) - d.ScrollY())
		if !d.FitContent {
			if vh := float32(d.ViewportHeight()); vh > 24 {
				y = min(y, vh-24)
			}
		}
		y = max(0, y)
		x := float32(16)
		if d.Layout == editor.DiffSplit && line.Side == editor.DiffNew {
			if w := wrap.LayoutBounds().W; w > 40 {
				x = w/2 + 16
			}
		}
		anchorX.Set(x)
		anchorY.Set(y)
		linesSig.Set(line)
		note.Set("")
		open.Set(true)
	}

	closeCard := func() {
		open.Set(false)
		note.Set("")
		hasKeyAnchor = false
		if !d.DraggingLines() && !draggingLine.Peek() {
			d.SetSelectedLines(editor.DiffLineRange{}, false)
		}
	}

	watchReady := false
	myui.Watch(open.Get, func(isOpen, prev bool) {
		if !watchReady {
			watchReady = true
			return
		}
		if prev && !isOpen {
			note.Set("")
			hasKeyAnchor = false
			if keepSelectionOnClose {
				keepSelectionOnClose = false
				return
			}
			if !d.DraggingLines() && !draggingLine.Peek() {
				d.SetSelectedLines(editor.DiffLineRange{}, false)
			}
		}
	})
	myui.OnCleanup(func() {
		mounted = false
		if draggingLine.Peek() {
			draggingLine.Set(false)
		}
		if open.Peek() {
			open.Set(false)
		}
	})

	// While the user drags across gutter line numbers, wait until the pointer
	// releases on a subsequent frame before popping the floating comment card.
	myui.Show(draggingLine.Get, func() {
		myui.OnFrame(func(myui.Frame) bool {
			if !mounted {
				return false
			}
			if d.DraggingLines() {
				return true
			}
			draggingLine.Set(false)
			if sel, ok := d.SelectedLines(); ok {
				openPopoverFor(sel)
			}
			return false
		})
	})

	commitQuote := func(comment string) {
		if a.isMobileViewportPeek() {
			return
		}
		if canAct != nil && !canAct() {
			return
		}
		item, ok := buildDiffQuoteItem(d, file, linesSig.Peek(), comment)
		if !ok {
			return
		}
		if !a.addCodeQuoteItem(item, true) {
			return
		}
		closeCard()
		if afterCommit != nil {
			afterCommit()
		}
		a.focusComposerAfterPanelQuote()
	}

	d.LineSelection = true
	// Let Shift+Up, Shift+Down, and Cmd/Ctrl+Shift+L bubble to wrap.OnKey so keyboard
	// users can select multi-line diff ranges and open the quote popover.
	d.Bindings = append(d.Bindings,
		editor.Binding{Mods: myui.Shift, Key: myui.KeyUp, Command: editor.NoCommand},
		editor.Binding{Mods: myui.Shift, Key: myui.KeyDown, Command: editor.NoCommand},
		// The default keymap binds Cmd/Ctrl+Shift+L to SelectAllMatches, which is not an
		// edit command, so a read-only DiffView still runs it and the key never reaches
		// wrap.OnKey to open the quote popover.
		editor.Binding{Mods: myui.Cmd | myui.Shift, Key: myui.KeyL, Command: editor.NoCommand},
	)
	wrap.OnKey(func(ev myui.KeyEvent) bool {
		if !mounted || a.isMobileViewportPeek() || open.Peek() {
			return false
		}
		if focused := a.focusedConversationPeek(); focused == nil || focused.activeSessionProjectRemovedPeek() {
			return false
		}
		if canAct != nil && !canAct() {
			return false
		}
		sideBuf := func(side editor.DiffSide) *editor.Buffer {
			if side == editor.DiffOld {
				return d.Old
			}
			return d.New
		}
		switch {
		case ev.Mods == myui.Shift && (ev.Key == myui.KeyUp || ev.Key == myui.KeyDown):
			side := d.ActiveSide()
			buf := sideBuf(side)
			if buf == nil || buf.LineCount() == 0 {
				return false
			}
			maxLine := buf.LineCount() - 1
			if !hasKeyAnchor || keyAnchorSide != side {
				if sel, ok := d.SelectedLines(); ok && sel.Side == side {
					keyAnchorLine = sel.Start
					keyFocusLine = sel.End
				} else {
					cur := max(0, min(d.CursorPos().Line, maxLine))
					keyAnchorLine = cur
					keyFocusLine = cur
				}
				keyAnchorSide = side
				hasKeyAnchor = true
			}
			if ev.Key == myui.KeyUp {
				keyFocusLine = max(0, keyFocusLine-1)
			} else {
				keyFocusLine = min(maxLine, keyFocusLine+1)
			}
			r := editor.DiffLineRange{
				Side:  side,
				Start: min(keyAnchorLine, keyFocusLine),
				End:   max(keyAnchorLine, keyFocusLine),
			}
			d.SetSelectedLines(r, true)
			return true
		case (ev.Mods == 0 && ev.Key == myui.KeyEnter) || (ev.Mods == (myui.Cmd|myui.Shift) && ev.Key == myui.KeyL):
			sel, ok := d.SelectedLines()
			if !ok {
				side := d.ActiveSide()
				buf := sideBuf(side)
				if buf == nil || buf.LineCount() == 0 {
					return false
				}
				cur := max(0, min(d.CursorPos().Line, buf.LineCount()-1))
				sel = editor.DiffLineRange{Side: side, Start: cur, End: cur}
				d.SetSelectedLines(sel, true)
			}
			openPopoverFor(sel)
			return true
		case ev.Mods == 0 && ev.Key == myui.KeyEscape:
			if _, ok := d.SelectedLines(); ok {
				hasKeyAnchor = false
				d.SetSelectedLines(editor.DiffLineRange{}, false)
				return true
			}
		}
		return false
	})
	d.OnLineSelection = func(_ editor.DiffLineRange) {
		if !mounted || a.isMobileViewportPeek() {
			return
		}
		if focused := a.focusedConversationPeek(); focused == nil || focused.activeSessionProjectRemovedPeek() {
			return
		}
		if canAct != nil && !canAct() {
			return
		}
		selGen++
		gen := selGen
		if _, ok := d.SelectedLines(); !ok {
			draggingLine.Set(false)
			if open.Peek() {
				open.Set(false)
			}
			return
		}
		// Keep the card closed while actively selecting lines; inspect DraggingLines
		// after pressLine finishes calling ed.startDrag.
		if open.Peek() {
			keepSelectionOnClose = true
			open.Set(false)
		}
		finish := func() {
			if !mounted || gen != selGen {
				return
			}
			sel, ok := d.SelectedLines()
			if !ok {
				draggingLine.Set(false)
				return
			}
			if d.DraggingLines() {
				draggingLine.Set(true)
				return
			}
			draggingLine.Set(false)
			openPopoverFor(sel)
		}
		if a.ctx != nil {
			a.ctx.Post(finish)
		} else {
			finish()
		}
	}
	var gutterBtnDragging bool
	var gutterBtnMoved bool
	var gutterBtnShift bool
	var gutterBtnStart editor.DiffLineRange
	var gutterBtnRange editor.DiffLineRange
	var suppressGutterClick bool

	d.OnGutterButton = func(line editor.DiffLineRange) {
		if suppressGutterClick {
			suppressGutterClick = false
			return
		}
		if !mounted || a.isMobileViewportPeek() {
			return
		}
		if focused := a.focusedConversationPeek(); focused == nil || focused.activeSessionProjectRemovedPeek() {
			return
		}
		if canAct != nil && !canAct() {
			return
		}
		anchor := line
		gutterAnchorLine = &anchor
		if sel, ok := d.SelectedLines(); ok && sel.Side == line.Side && sel.Start <= line.Start && line.Start <= sel.End {
			line = sel
		}
		draggingLine.Set(false)
		d.SetSelectedLines(line, true)
		openPopoverFor(line)
	}
	d.RenderGutterButton = func(btn myui.Element, line editor.DiffLineRange) {
		editor.DefaultGutterButton(btn, line)
		btn.OnPointer(func(ev myui.PointerEvent) {
			switch ev.Kind {
			case myui.PointerPress:
				if ev.Button != 0 {
					return
				}
				gutterBtnDragging = true
				gutterBtnMoved = false
				gutterBtnShift = ev.Mods&myui.Shift != 0
				gutterBtnStart = line
				gutterBtnRange = line
				suppressGutterClick = false
			case myui.PointerMove:
				if !gutterBtnDragging {
					return
				}
				contentY := float64(ev.Window.Y-wrap.LayoutBounds().Y) + d.ScrollY()
				target := diffLineAtY(d, gutterBtnStart.Side, contentY)
				if !gutterBtnMoved && target == gutterBtnStart.Start {
					return
				}
				if !gutterBtnMoved {
					gutterBtnMoved = true
					if open.Peek() {
						keepSelectionOnClose = true
						open.Set(false)
					}
				}
				r := editor.DiffLineRange{
					Side:  gutterBtnStart.Side,
					Start: min(gutterBtnStart.Start, target),
					End:   max(gutterBtnStart.Start, target),
				}
				if r != gutterBtnRange {
					gutterBtnRange = r
					d.SetSelectedLines(r, true)
				}
			case myui.PointerRelease:
				if !gutterBtnDragging {
					return
				}
				moved, shift, r := gutterBtnMoved, gutterBtnShift, gutterBtnRange
				gutterBtnDragging = false
				gutterBtnMoved = false
				gutterBtnShift = false
				if !moved && shift && gutterAnchorLine != nil && gutterAnchorLine.Side == line.Side {
					r = editor.DiffLineRange{
						Side:  line.Side,
						Start: min(gutterAnchorLine.Start, line.Start),
						End:   max(gutterAnchorLine.Start, line.Start),
					}
					moved = true
				}
				if moved {
					suppressGutterClick = true
					if a.ctx != nil {
						a.ctx.Post(func() { suppressGutterClick = false })
					}
					d.SetSelectedLines(r, true)
					openPopoverFor(r)
				}
			case myui.PointerCancel:
				gutterBtnDragging = false
				gutterBtnMoved = false
				gutterBtnShift = false
			}
		})
	}

	var anchor myui.Element
	wrap.Children(func() {
		diffStyle := s.Width(s.Fill)
		if !d.FitContent {
			diffStyle = s.Of(s.Width(s.Fill), s.Height(s.Fill))
		}
		editor.DiffView(d).Style(diffStyle)
		anchor = myui.Box().IgnoreInput(true).Style(
			s.Position(s.Absolute),
			s.Left(anchorX.Get), s.Top(anchorY.Get),
			s.Width(1), s.Height(20),
		)
	})

	myui.PopoverBase(anchor, open, func(panel myui.Element) {
		ctx := myui.Current()
		panel.Style(
			s.Radius(rheaRadiusPopover),
			s.Background(colSurfaceRaised),
			s.BorderWidth(1), s.BorderColor(colHairlineFirm),
			s.Shadow(colMenuShadow),
			s.Enter(s.Y(4), s.Opacity(0)), s.Exit(s.Y(4), s.Opacity(0)),
			myui.Animate(&myui.Transition{
				Animation:    myui.Animation{Duration: 140 * time.Millisecond, Ease: myui.CubicBezier(.165, .84, .44, 1)},
				ExitDuration: 90 * time.Millisecond,
			}),
		)
		myui.Column().Style(
			s.Dynamic(func() s.Attr {
				winW := ctx.Size().Get().Width
				w := float32(340)
				if winW > 0 {
					w = min(w, max(240, winW-24))
				}
				return s.Width(w)
			}),
		).Children(func() {
			a.renderInlineQuoteCard(inlineQuoteCardOpts{
				draft:       note,
				header:      func() string { return diffQuoteHeaderLabel(file, linesSig.Get()) },
				headerMono:  true,
				headerIcon:  icCode,
				placeholder: func() string { return fileQuoteNotePlaceholder[a.lang.Get()] },
				inputLabel:  func() string { return fileQuoteNoteInputLabel[a.lang.Get()] },
				directQuote: func() { commitQuote("") },
				onClose:     closeCard,
				showClose:   true,
				onAdd:       func(text string) { commitQuote(text) },
				canAct:      func() bool { return !a.focusedConversation().activeSessionProjectRemoved() },
			})
		})
	}, myui.Placement{Side: myui.SideBottom, Align: s.Start, Offset: 6})
}
