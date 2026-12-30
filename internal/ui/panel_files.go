package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type openFileTab struct {
	path           string
	content        *myui.Signal[string]
	loading        *myui.Signal[bool]
	saving         *myui.Signal[bool]
	readOnly       *myui.Signal[bool]
	readOnlyReason *myui.Signal[string] // "non-utf8" or "unsupported"
	encoding       *myui.Signal[string]
	diskConflict   *myui.Signal[bool]
	errMsg         *myui.Signal[string]
	position       *myui.Signal[editor.Pos]
	saveGen        *myui.Signal[uint64]
	viewGen        *myui.Signal[uint64]
	diskHash       string
	preview        *editor.State
	closeFind      func()
	closeGoTo      func()
	findBarGen     uint64
	goToGen        uint64
	loadSeq        uint64
	saveSeq        uint64
}

func newOpenFileTab(rel string, pos editor.Pos) *openFileTab {
	return &openFileTab{
		path:           rel,
		content:        myui.NewSignal(""),
		loading:        myui.NewSignal(true),
		saving:         myui.NewSignal(false),
		readOnly:       myui.NewSignal(false),
		readOnlyReason: myui.NewSignal(""),
		encoding:       myui.NewSignal(""),
		diskConflict:   myui.NewSignal(false),
		errMsg:         myui.NewSignal(""),
		position:       myui.NewSignal(pos),
		saveGen:        myui.NewSignal[uint64](0),
		viewGen:        myui.NewSignal[uint64](0),
	}
}

func (t *openFileTab) isDirty() bool {
	if t == nil || t.readOnly.Get() {
		return false
	}
	_ = t.saveGen.Get()
	_ = t.viewGen.Get()
	if t.preview == nil || t.preview.Buffer == nil {
		return false
	}
	_ = t.preview.Version()
	return t.preview.Buffer.Modified()
}

func (t *openFileTab) isDirtyPeek() bool {
	if t == nil || t.readOnly.Peek() || t.preview == nil || t.preview.Buffer == nil {
		return false
	}
	return t.preview.Buffer.Modified()
}

type panelFilesState struct {
	pending         *myui.Signal[fileTarget]
	curDir          *myui.Signal[string]
	entries         *myui.Signal[[]protocol.Change]
	loadingDir      *myui.Signal[bool]
	listHidden      *myui.Signal[bool]
	listScroll      *myui.ScrollState
	wrap            *myui.Signal[bool]
	dirErr          *myui.Signal[string]
	dirSeq          uint64
	pendingSeq      uint64
	viewGen         uint64
	previewMountGen uint64
	highlightGen    uint64
	activeHighlight fileLineHighlight
	cancelHighlight func()
	loadedOnce      bool

	// Multi-file tab state (scoped per panelSessionState).
	tabs               *myui.Signal[[]*openFileTab]
	selected           *myui.Signal[string]
	overflowOpen       *myui.Signal[bool]
	moreSheetOpen      *myui.Signal[bool]
	closeConfirmOpen   *myui.Signal[bool]
	closeConfirmPath   *myui.Signal[string]
	revertConfirmOpen  *myui.Signal[bool]
	revertConfirmPath  *myui.Signal[string]
	blockedCloseOpen   *myui.Signal[bool]
	blockedCloseTabs   *myui.Signal[[]blockedFileTab]
	blockedCloseClosed *myui.Signal[int]
	statSeq            uint64
	triggerSave        func()
	editorEl           myui.Element

	// Active-tab mirrors synced for callers and tests inspecting panelFilesState.
	position    *myui.Signal[editor.Pos]
	fileContent *myui.Signal[string]
	loadingFile *myui.Signal[bool]
	fileErr     *myui.Signal[string]
	preview     *editor.State
}

type fileLineHighlight struct {
	rel       string
	startLine int // 1-based inclusive
	endLine   int // 1-based inclusive
	gen       uint64
	started   bool
}

func newPanelFilesState() *panelFilesState {
	return &panelFilesState{
		pending:            myui.NewSignal(fileTarget{}),
		position:           myui.NewSignal(editor.Pos{}),
		curDir:             myui.NewSignal(""),
		entries:            myui.NewSignalFunc([]protocol.Change(nil), nil),
		selected:           myui.NewSignal(""),
		fileContent:        myui.NewSignal(""),
		loadingDir:         myui.NewSignal(false),
		loadingFile:        myui.NewSignal(false),
		listHidden:         myui.NewSignal(false),
		listScroll:         myui.NewScrollState(),
		wrap:               myui.NewSignal(false),
		dirErr:             myui.NewSignal(""),
		fileErr:            myui.NewSignal(""),
		tabs:               myui.NewSignalFunc([]*openFileTab(nil), nil),
		overflowOpen:       myui.NewSignal(false),
		moreSheetOpen:      myui.NewSignal(false),
		closeConfirmOpen:   myui.NewSignal(false),
		closeConfirmPath:   myui.NewSignal(""),
		revertConfirmOpen:  myui.NewSignal(false),
		revertConfirmPath:  myui.NewSignal(""),
		blockedCloseOpen:   myui.NewSignal(false),
		blockedCloseTabs:   myui.NewSignalFunc([]blockedFileTab(nil), nil),
		blockedCloseClosed: myui.NewSignal(0),
	}
}

func (fs *panelFilesState) tabByPath(rel string) *openFileTab {
	if fs == nil || rel == "" {
		return nil
	}
	for _, t := range fs.tabs.Peek() {
		if t.path == rel {
			return t
		}
	}
	return nil
}

func (fs *panelFilesState) activeTabPeek() *openFileTab {
	if fs == nil {
		return nil
	}
	return fs.tabByPath(fs.selected.Peek())
}

func (fs *panelFilesState) syncActiveMirrors() {
	if fs == nil {
		return
	}
	tab := fs.activeTabPeek()
	if tab == nil {
		fs.preview = nil
		fs.fileContent.Set("")
		fs.loadingFile.Set(false)
		fs.fileErr.Set("")
		fs.position.Set(editor.Pos{})
		return
	}
	fs.preview = tab.preview
	fs.fileContent.Set(tab.content.Peek())
	fs.loadingFile.Set(tab.loading.Peek())
	fs.fileErr.Set(tab.errMsg.Peek())
	fs.position.Set(tab.position.Peek())
}

func (fs *panelFilesState) closeResources() {
	if fs == nil {
		return
	}
	fs.triggerSave = nil
	clearPreviewHighlight(fs)
	for _, t := range fs.tabs.Peek() {
		if t.preview != nil && t.preview.PopupShown() {
			t.preview.ClosePopup()
		}
	}
}

func (fs *panelFilesState) closePopups() {
	if fs == nil {
		return
	}
	for _, t := range fs.tabs.Peek() {
		if t.preview != nil && t.preview.PopupShown() {
			t.preview.ClosePopup()
		}
	}
}

func (fs *panelFilesState) removeTabNow(rel string) bool {
	cur := fs.tabs.Peek()
	idx := -1
	for i, t := range cur {
		if t.path == rel {
			idx = i
			if fs.activeHighlight.rel == rel {
				clearPreviewHighlight(fs)
			}
			if t.preview != nil && t.preview.PopupShown() {
				t.preview.ClosePopup()
			}
			break
		}
	}
	if idx < 0 {
		return false
	}
	wasActive := fs.selected.Peek() == rel
	next := make([]*openFileTab, 0, len(cur)-1)
	next = append(next, cur[:idx]...)
	next = append(next, cur[idx+1:]...)
	fs.tabs.Set(next)
	if wasActive {
		switch {
		case len(next) == 0:
			fs.selected.Set("")
		case idx < len(next):
			fs.selected.Set(next[idx].path)
		default:
			fs.selected.Set(next[len(next)-1].path)
		}
	}
	fs.syncActiveMirrors()
	return true
}

func (fs *panelFilesState) removeTabsNow(closeSet map[string]bool, fallbackSelect string) int {
	if fs == nil || len(closeSet) == 0 {
		return 0
	}
	cur := fs.tabs.Peek()
	kept := make([]*openFileTab, 0, len(cur))
	removed := 0
	for _, t := range cur {
		if closeSet[t.path] {
			removed++
			if fs.activeHighlight.rel == t.path {
				clearPreviewHighlight(fs)
			}
			if t.preview != nil && t.preview.PopupShown() {
				t.preview.ClosePopup()
			}
			continue
		}
		kept = append(kept, t)
	}
	if removed == 0 {
		return 0
	}
	fs.tabs.Set(kept)
	if closeSet[fs.selected.Peek()] {
		nextSel := ""
		if fallbackSelect != "" {
			for _, t := range kept {
				if t.path == fallbackSelect {
					nextSel = fallbackSelect
					break
				}
			}
		}
		if nextSel == "" && len(kept) > 0 {
			nextSel = kept[len(kept)-1].path
		}
		fs.selected.Set(nextSel)
	}
	fs.syncActiveMirrors()
	return removed
}

type fileTarget struct {
	rel     string
	pos     editor.Pos
	endLine int // optional 1-based inclusive end line for jump highlight
	seq     uint64
}

var fileLineSuffix = regexp.MustCompile(`:([0-9]+)(?::([0-9]+))?$`)
var fileLineAnchor = regexp.MustCompile(`^L([0-9]+)(?:C([0-9]+))?(?:-L?[0-9]+)?$`)

func filePosition(match []string) editor.Pos {
	if match == nil {
		return editor.Pos{}
	}
	line, _ := strconv.Atoi(match[1])
	col, _ := strconv.Atoi(match[2])
	return editor.Pos{Line: max(0, line-1), Col: max(0, col-1)}
}

// Paths belong to the Engine host, which can use a different OS than the UI.
func workspaceLinkTarget(raw, root string) fileTarget {
	raw = strings.ReplaceAll(raw, `\`, "/")
	root = strings.TrimRight(strings.ReplaceAll(root, `\`, "/"), "/")
	if len(raw) >= 3 && raw[1:3] == ":/" {
		raw = "/" + raw
	}
	// Strip a line suffix before URL parsing so README.md:42 is not a scheme.
	head, tail, _ := strings.Cut(raw, "#")
	suffix := fileLineSuffix.FindStringSubmatch(head)
	if suffix != nil {
		raw = strings.TrimSuffix(head, suffix[0]) + "#" + tail
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || (u.Scheme != "" && u.Scheme != "file") {
		return fileTarget{}
	}
	if u.Host != "" && (u.Scheme != "file" || !strings.EqualFold(u.Host, "localhost")) {
		return fileTarget{}
	}
	name := u.Path
	if decoded := fileLineSuffix.FindStringSubmatch(name); decoded != nil && suffix == nil {
		suffix = decoded
		name = strings.TrimSuffix(name, decoded[0])
	}
	if anchor := fileLineAnchor.FindStringSubmatch(u.Fragment); anchor != nil {
		suffix = anchor
	}
	if strings.ContainsAny(name, "\\\x00") || strings.HasPrefix(name, "//") || strings.HasSuffix(name, "/") {
		return fileTarget{}
	}
	if u.Scheme == "file" && !path.IsAbs(name) {
		return fileTarget{}
	}
	windows := len(root) >= 2 && root[1] == ':'
	if windows {
		root = "/" + root
	}
	if path.IsAbs(name) {
		prefix := root + "/"
		if len(name) <= len(prefix) {
			return fileTarget{}
		}
		if !strings.HasPrefix(name, prefix) && !(windows && strings.EqualFold(name[:len(prefix)], prefix)) {
			return fileTarget{}
		}
		name = name[len(prefix):]
	}
	name = path.Clean(name)
	if name == "." || name == ".." || strings.HasPrefix(name, "../") || path.IsAbs(name) {
		return fileTarget{}
	}
	return fileTarget{rel: name, pos: filePosition(suffix)}
}

// openWorkspaceFile opens raw, a path in the active conversation's workspace, in the
// Files tab of its panel and reports whether it was one. The host may run another OS
// than the UI, so the path is resolved the way the Files tab reads it.
func (a *App) openWorkspaceFile(raw string) bool {
	return a.openWorkspaceFileRange(raw, 0, 0)
}

func (a *App) openWorkspaceFileRange(raw string, startLine, endLine int) bool {
	a = a.shellApp()
	if _, ok := a.client.(repositoryClient); !ok {
		return false
	}
	target := myui.Untrack(a.currentPanelTarget)
	if !target.hasCheckout() {
		return false
	}
	file := workspaceLinkTarget(raw, target.dir)
	if file.rel == "" {
		return false
	}
	if startLine > 0 {
		file.pos = editor.Pos{Line: startLine - 1}
		if endLine < startLine {
			endLine = startLine
		}
		file.endLine = endLine
	}
	st := a.panelSessionFor(target.scopeKey())
	st.files.pendingSeq++
	file.seq = st.files.pendingSeq
	st.files.pending.Set(file)
	st.openFilesTab(target.lang)
	a.showInspector(classifyWidth(a.ctx.Size().Peek().Width))
	return true
}

func (a *App) openMarkdownLink(raw string) {
	raw = strings.TrimSpace(raw)
	if a.openWorkspaceFile(raw) {
		return
	}
	a.openWebLink(raw)
}

// saveActiveWorkspaceFile triggers saving the currently active file tab when the
// workspace panel is open on the Files tab (used by window-level Cmd+S / Ctrl+S).
func (a *App) saveActiveWorkspaceFile() bool {
	a = a.shellApp()
	if !a.inspectorOpen.Peek() && !a.mobileInspector.Peek() {
		return false
	}
	if a.panelSessions == nil {
		return false
	}
	st := a.panelSessions[a.activePanelScopePeek()]
	if st == nil || st.files == nil || st.files.triggerSave == nil {
		return false
	}
	tab := st.findTabByID(st.activeTabID.Peek())
	if tab == nil || tab.kind != tabFiles {
		return false
	}
	active := st.files.activeTabPeek()
	if active == nil || active.readOnly.Peek() || active.saving.Peek() || (!active.isDirtyPeek() && !active.diskConflict.Peek()) {
		return false
	}
	st.files.triggerSave()
	return true
}

// handleFileEditorFindShortcut routes Cmd+F / custom shortcutFind to the active
// file editor only when the workspace panel is open on the Files tab and the
// editor subtree (including its built-in find/go-to-line bar) holds focus.
func (a *App) handleFileEditorFindShortcut() bool {
	a = a.shellApp()
	if !a.inspectorOpen.Peek() && !a.mobileInspector.Peek() {
		return false
	}
	if a.panelSessions == nil {
		return false
	}
	st := a.panelSessions[a.activePanelScopePeek()]
	if st == nil || st.files == nil {
		return false
	}
	tab := st.findTabByID(st.activeTabID.Peek())
	if tab == nil || tab.kind != tabFiles {
		return false
	}
	active := st.files.activeTabPeek()
	if active == nil || active.preview == nil || active.loading.Peek() || active.errMsg.Peek() != "" {
		return false
	}
	if !st.files.editorEl.Valid() || !myui.Untrack(st.files.editorEl.FocusWithin) {
		return false
	}
	return runFileEditorCommand(active, editor.Find)
}

type editorQuoteSelection struct {
	startLine int // 1-based inclusive
	endLine   int // 1-based inclusive
	text      string
	isLines   bool
	popupOff  int
}

func extractEditorQuoteSelection(st *editor.State, includeCaretLine bool) (editorQuoteSelection, bool) {
	if st == nil || st.Buffer == nil || st.Buffer.Len() == 0 {
		return editorQuoteSelection{}, false
	}
	sel := st.Selection()
	buf := st.Buffer
	lineCount := buf.LineCount()
	if lineCount == 0 {
		return editorQuoteSelection{}, false
	}
	if !sel.Empty() {
		startOff, endOff := sel.Start(), sel.End()
		startPos := buf.Pos(startOff)
		endPos := buf.Pos(endOff)
		startLine := startPos.Line + 1
		endLine := endPos.Line + 1
		endsAtLineStart := endPos.Col == 0 && endPos.Line > startPos.Line
		if endsAtLineStart {
			endLine = endPos.Line
		}
		if endLine < startLine {
			endLine = startLine
		}
		isLines := startPos.Col == 0 && (endsAtLineStart || endOff == buf.Len())
		raw := buf.Slice(startOff, endOff)
		if isLines {
			raw = strings.TrimSuffix(raw, "\n")
			raw = strings.TrimSuffix(raw, "\r")
		}
		if strings.TrimSpace(raw) == "" {
			var lines []string
			for ln := startLine - 1; ln <= min(endLine-1, lineCount-1); ln++ {
				lines = append(lines, buf.Line(ln))
			}
			raw = strings.Join(lines, "\n")
			if strings.TrimSpace(raw) == "" {
				return editorQuoteSelection{}, false
			}
		}
		return editorQuoteSelection{
			startLine: startLine,
			endLine:   endLine,
			text:      raw,
			isLines:   isLines,
			popupOff:  startOff,
		}, true
	}
	if !includeCaretLine {
		return editorQuoteSelection{}, false
	}
	pos := buf.Pos(sel.Head)
	if pos.Line < 0 || pos.Line >= lineCount {
		return editorQuoteSelection{}, false
	}
	lineText := buf.Line(pos.Line)
	if strings.TrimSpace(lineText) == "" {
		return editorQuoteSelection{}, false
	}
	return editorQuoteSelection{
		startLine: pos.Line + 1,
		endLine:   pos.Line + 1,
		text:      lineText,
		isLines:   true,
		popupOff:  buf.Offset(editor.Pos{Line: pos.Line}),
	}, true
}

func fileQuoteActionLabel(qsel editorQuoteSelection, lang Lang) string {
	if !qsel.isLines {
		return fileQuoteSelectionCopy[lang]
	}
	if qsel.endLine > qsel.startLine {
		return fmt.Sprintf(fileQuoteLinesFmt[lang], qsel.startLine, qsel.endLine)
	}
	return fmt.Sprintf(fileQuoteSingleLineFmt[lang], qsel.startLine)
}

func clearPreviewHighlight(fs *panelFilesState) {
	if fs.cancelHighlight != nil {
		fs.cancelHighlight()
		fs.cancelHighlight = nil
	}
	prev := fs.activeHighlight
	fs.activeHighlight = fileLineHighlight{}
	if prev.rel != "" {
		if tab := fs.tabByPath(prev.rel); tab != nil && tab.preview != nil && len(tab.preview.LineBackgrounds) > 0 {
			tab.preview.LineBackgrounds = nil
			tab.preview.Refresh()
		}
	}
	if fs.preview != nil && len(fs.preview.LineBackgrounds) > 0 {
		fs.preview.LineBackgrounds = nil
		fs.preview.Refresh()
	}
}

func armPreviewHighlight(fs *panelFilesState, rel string, startLine, endLine int) {
	clearPreviewHighlight(fs)
	if rel == "" || startLine <= 0 {
		return
	}
	if endLine < startLine {
		endLine = startLine
	}
	fs.highlightGen++
	fs.activeHighlight = fileLineHighlight{
		rel:       rel,
		startLine: startLine,
		endLine:   endLine,
		gen:       fs.highlightGen,
	}
}

func syncPreviewHighlight(ctx *myui.Context, fs *panelFilesState, preview *editor.State, rel string) {
	hl := fs.activeHighlight
	if hl.gen == 0 || hl.rel != rel || hl.startLine <= 0 || preview == nil || preview.Buffer == nil {
		return
	}
	n := preview.Buffer.LineCount()
	if n == 0 {
		return
	}
	first := max(0, min(hl.startLine-1, n-1))
	last := max(first, min(max(hl.startLine, hl.endLine)-1, n-1))
	preview.LineBackgrounds = []editor.LineBackground{{
		First: first,
		Last:  last,
		Color: colPreviewLineHighlight,
	}}
	preview.Refresh()
	if !hl.started {
		fs.activeHighlight.started = true
		if ctx != nil {
			gen := hl.gen
			fs.cancelHighlight = ctx.After(quoteJumpHighlightDuration, func() {
				fs.cancelHighlight = nil
				if fs.activeHighlight.gen != gen {
					return
				}
				fs.activeHighlight = fileLineHighlight{}
				if tab := fs.tabByPath(rel); tab != nil && tab.preview != nil && len(tab.preview.LineBackgrounds) > 0 {
					tab.preview.LineBackgrounds = nil
					tab.preview.Refresh()
				}
				if fs.preview != nil && len(fs.preview.LineBackgrounds) > 0 {
					fs.preview.LineBackgrounds = nil
					fs.preview.Refresh()
				}
			})
		}
	}
}

func (p *workspacePanel) quoteFileSelection(filePath string, qsel editorQuoteSelection, comment string) bool {
	if p.activePanelScopePeek() != p.scopeKey() {
		return false
	}
	item := quoteItem{
		kind:       quoteFileLines,
		sourceFile: filePath,
		startLine:  qsel.startLine,
		endLine:    qsel.endLine,
		text:       qsel.text,
		comment:    comment,
	}
	if !p.addCodeQuoteItem(item, true) {
		return false
	}
	p.focusComposerAfterPanelQuote()
	return true
}

func (p *workspacePanel) openFileQuotePopup(preview *editor.State, filePath string, qsel editorQuoteSelection, startCommenting bool) {
	if preview == nil || p.isMobileViewportPeek() {
		return
	}
	focused := p.focusedConversationPeek()
	if focused == nil || focused.activeSessionProjectRemovedPeek() {
		return
	}
	if isBinarySnippet(qsel.text) {
		p.notifyToast(quoteBinaryFileToast[p.panelTarget.lang], "warning")
		return
	}
	commenting := myui.NewSignal(startCommenting)
	commentDraft := myui.NewSignal("")
	locLabel := fmt.Sprintf("%s:%d", filePath, qsel.startLine)
	if qsel.endLine > qsel.startLine {
		locLabel = fmt.Sprintf("%s:%d-%d", filePath, qsel.startLine, qsel.endLine)
	}
	previewLine := codeQuoteFirstLine(qsel.text)

	preview.ShowPopup(qsel.popupOff, func(panel myui.Element) {
		ctx := myui.Current()
		lang := p.panelTarget.lang
		panel.Style(
			s.Radius(rheaRadiusPopover),
			s.Background(colSurfaceRaised),
			s.BorderWidth(1), s.BorderColor(colHairlineFirm),
			s.Shadow(colMenuShadow),
			s.Padding(0),
		)
		closePopup := func() { preview.ClosePopup() }
		submitAdd := func(comment string) {
			closePopup()
			p.quoteFileSelection(filePath, qsel, comment)
		}

		myui.Show(commenting.Get, func() {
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
				headerText := locLabel
				if previewLine != "" {
					headerText = locLabel + " · " + previewLine
				}
				p.renderInlineQuoteCard(inlineQuoteCardOpts{
					draft:       commentDraft,
					header:      func() string { return headerText },
					headerMono:  true,
					headerIcon:  icCode,
					placeholder: func() string { return quoteCommentPlaceholder[lang] },
					inputLabel:  func() string { return quoteCommentInputLabel[lang] },
					onClose:     closePopup,
					showClose:   true,
					onAdd:       submitAdd,
					canAct:      func() bool { return !p.focusedConversation().activeSessionProjectRemoved() },
				})
			})
		}, func() {
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2), s.Padding(3),
			).Children(func() {
				actionBtn := func(ic *myui.SVG, label string, onClick func()) {
					btn, _ := buttonBase(buttonGhost, label, toolbarControl, onClick)
					btn.Style(s.Gap(5), s.Padding(0, 10)).Children(func() {
						glyph(ic, 13, colTextSecondary)
						myui.Text(label).Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.NoWrap(true))
					})
				}
				actionBtn(icQuote, quoteActionCopy[lang], func() {
					submitAdd("")
				})
				myui.Box().Style(s.Width(1), s.Height(16), s.Background(colHairline), s.Margin(0, 1), s.NoShrink(true))
				actionBtn(icPencil, quoteCommentActionCopy[lang], func() {
					commenting.Set(true)
				})
			})
		})
	})
}

func (p *workspacePanel) bindFileEditorHooks(tab *openFileTab, preview *editor.State, onSave func()) {
	if preview == nil {
		return
	}
	filePath := tab.path
	var pointerSelecting bool
	preview.OnInput = func(ev editor.InputEvent) bool {
		switch ev.Kind {
		case editor.InputKeyDown:
			if ev.Key == myui.KeyS && ev.Mods == myui.Cmd && !ev.Repeat {
				if onSave != nil {
					onSave()
				}
				return true
			}
			if ev.Key == myui.KeyG && ev.Mods == myui.Ctrl && !ev.Repeat {
				if tab.closeFind != nil {
					tab.closeFind()
				}
			}
			if (ev.Key == myui.KeyF && (ev.Mods == myui.Cmd || ev.Mods == (myui.Cmd|myui.Alt))) ||
				(ev.Key == myui.KeyH && (ev.Mods == myui.Ctrl || ev.Mods == (myui.Cmd|myui.Shift))) {
				if !ev.Repeat && tab.closeGoTo != nil {
					tab.closeGoTo()
				}
			}
			if ev.Key == myui.KeyL && ev.Mods == (myui.Cmd|myui.Shift) && !ev.Repeat {
				if !p.isMobileViewportPeek() {
					if qsel, ok := extractEditorQuoteSelection(preview, true); ok {
						p.openFileQuotePopup(preview, filePath, qsel, false)
						return true
					}
				}
			}
		case editor.InputPointerDown:
			if ev.Button == 0 {
				pointerSelecting = true
				if preview.PopupShown() {
					preview.ClosePopup()
				}
			}
		case editor.InputPointerUp:
			if pointerSelecting {
				pointerSelecting = false
				if p.ctx != nil {
					p.ctx.After(0, func() {
						if !p.mounted || tab.preview != preview || p.state.files.selected.Peek() != filePath || p.isMobileViewportPeek() {
							return
						}
						if qsel, ok := extractEditorQuoteSelection(preview, false); ok {
							p.openFileQuotePopup(preview, filePath, qsel, false)
						} else if preview.PopupShown() {
							preview.ClosePopup()
						}
					})
				}
			}
		}
		return false
	}
	preview.ContextMenu = func(m *myui.Menu) {
		if p.isMobileViewportPeek() {
			return
		}
		focused := p.focusedConversationPeek()
		if focused == nil || focused.activeSessionProjectRemovedPeek() {
			return
		}
		qsel, ok := extractEditorQuoteSelection(preview, true)
		if !ok {
			return
		}
		lang := p.panelTarget.lang
		m.Separator()
		m.Item(fileQuoteActionLabel(qsel, lang)).OnClick(func() {
			p.quoteFileSelection(filePath, qsel, "")
		})
		m.Item(quoteCommentActionCopy[lang] + "…").OnClick(func() {
			p.openFileQuotePopup(preview, filePath, qsel, true)
		})
	}
	p.bindFileEditorBars(tab, preview)
}

func goToCharPos(st *editor.State, pos editor.Pos) {
	if st == nil || st.Buffer == nil || st.Buffer.LineCount() == 0 {
		return
	}
	// Link columns count characters, MyGo columns count UTF-8 bytes.
	pos.Line = max(0, min(pos.Line, st.Buffer.LineCount()-1))
	if pos.Col > 0 {
		line := st.Buffer.Line(pos.Line)
		col := pos.Col
		pos.Col = len(line)
		for offset := range line {
			if col == 0 {
				pos.Col = offset
				break
			}
			col--
		}
	}
	st.GoTo(pos)
}

func newFileEditor(name, text string, pos editor.Pos, readOnly, softWrap bool) *editor.State {
	buf := editor.NewBuffer(text)
	buf.SetLanguage(editor.LanguageForText(name, text))
	st := &editor.State{
		Buffer:   buf,
		ReadOnly: readOnly,
		SoftWrap: softWrap,
	}
	if pos != (editor.Pos{}) {
		goToCharPos(st, pos)
	}
	return st
}

func bufferBytesWithLineEndings(buf *editor.Buffer) string {
	if buf == nil {
		return ""
	}
	var out bytes.Buffer
	_, _ = buf.WriteTo(&out)
	return out.String()
}

func (p *workspacePanel) hostSupportsFileWrite() bool {
	return slices.Contains(p.hostByIDPeek(p.host).Features, protocol.FeatureRepositoryWrite)
}

func (p *workspacePanel) refreshGitAfterFileSave() {
	if p.state == nil {
		return
	}
	if p.state.git != nil && p.state.git.refreshTrigger != nil {
		p.state.git.refreshTrigger.Update(func(v uint64) uint64 { return v + 1 })
	}
	p.state.branchFetched = false
	if !p.state.branchLoading {
		p.probeRepoSummary()
	}
}

type fileEditorBodyKey struct {
	path    string
	loading bool
	errMsg  string
	viewGen uint64
}

func (p *workspacePanel) filesView() {
	if p.workspace == "" {
		panelEmptyCenter(icFolder, stringsFor(p.panelTarget.lang).NoProject)
		return
	}
	fs := p.state.files

	loadDir := func(dir string) {
		fs.dirSeq++
		seq := fs.dirSeq
		if dir != fs.curDir.Peek() && fs.listScroll != nil {
			fs.listScroll.ScrollTo(0, 0)
		}
		fs.curDir.Set(dir)
		fs.loadingDir.Set(true)
		fs.dirErr.Set("")
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			r, err := p.client.(repositoryClient).Repository(ctx, p.host, protocol.RepositoryRequest{
				WorkspaceID: p.workspace,
				Checkout:    p.dir,
				Action:      "files",
				Path:        dir,
			})
			p.postUI(func() {
				if seq != fs.dirSeq {
					return
				}
				fs.loadingDir.Set(false)
				if err != nil {
					fs.dirErr.Set(formatClientErr(stringsFor(p.panelTarget.lang), err))
					fs.entries.Set(nil)
					return
				}
				fs.entries.Set(r.Changes)
			})
		}()
	}

	var saveFileTab func(tab *openFileTab, force bool, onSaved func())
	var loadFileTab func(tab *openFileTab, pos editor.Pos)
	var checkTabsDisk func(paths []string)

	saveFileTab = func(tab *openFileTab, force bool, onSaved func()) {
		if tab == nil || tab.preview == nil || tab.preview.Buffer == nil || tab.readOnly.Peek() || tab.saving.Peek() {
			return
		}
		if !p.hostSupportsFileWrite() {
			p.notifyToast(p.tr("当前主机 Engine 版本不支持保存文件", "This host's Engine does not support saving files"), "error")
			return
		}
		if !force && !tab.isDirtyPeek() && !tab.diskConflict.Peek() {
			if onSaved != nil {
				onSaved()
			}
			return
		}
		content := bufferBytesWithLineEndings(tab.preview.Buffer)
		savedVer := tab.preview.Buffer.Version()
		expectedHash := tab.diskHash
		tab.saveSeq++
		seq := tab.saveSeq
		tab.saving.Set(true)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			r, err := p.client.(repositoryClient).Repository(ctx, p.host, protocol.RepositoryRequest{
				WorkspaceID:  p.workspace,
				Checkout:     p.dir,
				Action:       "write",
				Path:         tab.path,
				Content:      content,
				ExpectedHash: expectedHash,
				Force:        force,
			})
			p.postUI(func() {
				if seq != tab.saveSeq {
					return
				}
				tab.saving.Set(false)
				if errors.Is(err, client.ErrFileConflict) {
					tab.diskConflict.Set(true)
					if fs.selected.Peek() != tab.path {
						fs.selected.Set(tab.path)
						fs.syncActiveMirrors()
					}
					return
				}
				if err != nil {
					p.notifyToast(p.tr("保存失败", "Couldn't save file")+": "+formatClientErr(stringsFor(p.panelTarget.lang), err), "error")
					return
				}
				if r.FileHash == "" {
					p.notifyToast(p.tr("保存未得到 Engine 确认", "Engine did not confirm the file save"), "error")
					return
				}
				tab.diskHash = r.FileHash
				tab.content.Set(content)
				tab.diskConflict.Set(false)
				if tab.preview != nil && tab.preview.Buffer != nil && tab.preview.Buffer.Version() == savedVer {
					tab.preview.Buffer.MarkSaved()
				}
				tab.saveGen.Set(tab.saveGen.Peek() + 1)
				if fs.selected.Peek() == tab.path {
					fs.syncActiveMirrors()
				}
				p.refreshGitAfterFileSave()
				if force && onSaved == nil {
					p.notifyToast(p.tr("已保存并保留当前编辑", "Saved and kept your edits"), "info")
				}
				if onSaved != nil && !tab.isDirtyPeek() {
					onSaved()
				}
			})
		}()
	}

	loadFileTab = func(tab *openFileTab, pos editor.Pos) {
		if tab == nil {
			return
		}
		tab.position.Set(pos)
		tab.loadSeq++
		seq := tab.loadSeq
		tab.loading.Set(true)
		tab.errMsg.Set("")
		if fs.selected.Peek() == tab.path {
			fs.syncActiveMirrors()
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			r, err := p.client.(repositoryClient).Repository(ctx, p.host, protocol.RepositoryRequest{
				WorkspaceID: p.workspace,
				Checkout:    p.dir,
				Action:      "read",
				Path:        tab.path,
			})
			p.postUI(func() {
				if seq != tab.loadSeq {
					return
				}
				tab.loading.Set(false)
				if err != nil {
					tab.errMsg.Set(formatClientErr(stringsFor(p.panelTarget.lang), err))
					if fs.selected.Peek() == tab.path {
						fs.syncActiveMirrors()
					}
					return
				}
				canWrite := p.hostSupportsFileWrite()
				readOnly := r.ReadOnly || !canWrite
				roReason := ""
				if r.ReadOnly {
					roReason = "non-utf8"
				} else if !canWrite {
					roReason = "unsupported"
				}
				tab.diskHash = r.FileHash
				tab.content.Set(r.After)
				tab.encoding.Set(r.Encoding)
				tab.readOnly.Set(readOnly)
				tab.readOnlyReason.Set(roReason)
				tab.diskConflict.Set(false)
				tab.errMsg.Set("")

				if tab.preview == nil {
					ed := newFileEditor(tab.path, r.After, pos, readOnly, fs.wrap.Peek())
					p.bindFileEditorHooks(tab, ed, func() { saveFileTab(tab, false, nil) })
					ed.Refresh()
					tab.preview = ed
				} else {
					tab.preview.Buffer.Reset(r.After)
					tab.preview.Buffer.SetLanguage(editor.LanguageForText(tab.path, r.After))
					tab.preview.ReadOnly = readOnly
					tab.preview.SoftWrap = fs.wrap.Peek()
					if pos != (editor.Pos{}) {
						goToCharPos(tab.preview, pos)
					}
					tab.preview.Refresh()
				}
				tab.saveGen.Set(tab.saveGen.Peek() + 1)
				tab.viewGen.Set(tab.viewGen.Peek() + 1)
				if fs.selected.Peek() == tab.path {
					fs.syncActiveMirrors()
				}
				syncPreviewHighlight(p.ctx, fs, tab.preview, tab.path)
			})
		}()
	}

	checkTabsDisk = func(paths []string) {
		if len(paths) == 0 || !p.hostSupportsFileWrite() {
			return
		}
		type tabStatSnap struct {
			saveSeq uint64
			loadSeq uint64
		}
		var checkPaths []string
		snaps := make(map[string]tabStatSnap, len(paths))
		for _, rel := range paths {
			t := fs.tabByPath(rel)
			if t == nil || t.loading.Peek() || t.saving.Peek() || t.diskHash == "" {
				continue
			}
			checkPaths = append(checkPaths, rel)
			snaps[rel] = tabStatSnap{saveSeq: t.saveSeq, loadSeq: t.loadSeq}
		}
		if len(checkPaths) == 0 {
			return
		}
		fs.statSeq++
		seq := fs.statSeq
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			r, err := p.client.(repositoryClient).Repository(ctx, p.host, protocol.RepositoryRequest{
				WorkspaceID: p.workspace,
				Checkout:    p.dir,
				Action:      "stat",
				Paths:       checkPaths,
			})
			if err != nil || len(r.FileHashes) == 0 {
				return
			}
			p.postUI(func() {
				if seq != fs.statSeq || !p.mounted {
					return
				}
				for rel, diskHash := range r.FileHashes {
					t := fs.tabByPath(rel)
					snap, ok := snaps[rel]
					if t == nil || !ok || t.loading.Peek() || t.saving.Peek() || t.diskHash == "" || t.saveSeq != snap.saveSeq || t.loadSeq != snap.loadSeq {
						continue
					}
					if diskHash == t.diskHash {
						if t.diskConflict.Peek() {
							t.diskConflict.Set(false)
						}
						continue
					}
					if t.isDirtyPeek() {
						t.diskConflict.Set(true)
					} else if diskHash != "" {
						loadFileTab(t, t.position.Peek())
					}
				}
			})
		}()
	}

	allOpenPaths := func() []string {
		tabs := fs.tabs.Peek()
		out := make([]string, 0, len(tabs))
		for _, t := range tabs {
			out = append(out, t.path)
		}
		return out
	}

	revertFileTab := func(tab *openFileTab) {
		if tab == nil || tab.preview == nil || tab.preview.Buffer == nil || tab.readOnly.Peek() || tab.saving.Peek() {
			return
		}
		tab.preview.Buffer.Reset(tab.content.Peek())
		tab.preview.Refresh()
		tab.diskConflict.Set(false)
		tab.saveGen.Set(tab.saveGen.Peek() + 1)
		if fs.selected.Peek() == tab.path {
			fs.syncActiveMirrors()
		}
		checkTabsDisk([]string{tab.path})
	}

	activateTab := func(rel string, checkDisk bool) {
		tab := fs.tabByPath(rel)
		if tab == nil {
			return
		}
		fs.selected.Set(rel)
		fs.syncActiveMirrors()
		if tab.errMsg.Peek() != "" && !tab.loading.Peek() {
			loadFileTab(tab, tab.position.Peek())
			return
		}
		if checkDisk {
			checkTabsDisk([]string{rel})
		}
	}

	openInTab := func(file fileTarget, fromLink bool) {
		rel := file.rel
		if rel == "" {
			return
		}
		if existing := fs.tabByPath(rel); existing != nil {
			fs.selected.Set(rel)
			fs.syncActiveMirrors()
			if file.endLine > 0 {
				if !existing.loading.Peek() && existing.errMsg.Peek() == "" && existing.preview != nil {
					existing.position.Set(file.pos)
					goToCharPos(existing.preview, file.pos)
					fs.syncActiveMirrors()
					syncPreviewHighlight(p.ctx, fs, existing.preview, rel)
					return
				}
				loadFileTab(existing, file.pos)
				return
			}
			if fromLink {
				if !existing.isDirtyPeek() && !existing.saving.Peek() {
					loadFileTab(existing, file.pos)
				} else {
					if file.pos != (editor.Pos{}) && existing.preview != nil {
						existing.position.Set(file.pos)
						goToCharPos(existing.preview, file.pos)
						fs.syncActiveMirrors()
					}
					checkTabsDisk([]string{rel})
				}
				return
			}
			if existing.errMsg.Peek() != "" && !existing.loading.Peek() {
				loadFileTab(existing, file.pos)
			} else {
				checkTabsDisk([]string{rel})
			}
			return
		}

		tab := newOpenFileTab(rel, file.pos)
		cur := fs.tabs.Peek()
		next := make([]*openFileTab, len(cur)+1)
		copy(next, cur)
		next[len(cur)] = tab
		fs.tabs.Set(next)
		fs.selected.Set(rel)
		loadFileTab(tab, file.pos)
	}

	closeFileTab := func(rel string) {
		tab := fs.tabByPath(rel)
		if tab == nil {
			return
		}
		if tab.saving.Peek() {
			p.notifyToast(p.tr("文件正在保存中，请稍候再关闭", "File is saving; please wait before closing"), "warning")
			return
		}
		if tab.isDirtyPeek() || tab.diskConflict.Peek() {
			fs.closeConfirmPath.Set(rel)
			fs.closeConfirmOpen.Set(true)
			return
		}
		fs.removeTabNow(rel)
	}

	closeBatchTabs := func(targetPath string, mode tabCloseMode) {
		closable, blocked := partitionClosableTabs(fs.tabs.Peek(), targetPath, mode)
		closedCount := 0
		if len(closable) > 0 {
			closeSet := make(map[string]bool, len(closable))
			for _, t := range closable {
				closeSet[t.path] = true
			}
			closedCount = fs.removeTabsNow(closeSet, targetPath)
		}
		if len(blocked) > 0 {
			fs.blockedCloseTabs.Set(blocked)
			fs.blockedCloseClosed.Set(closedCount)
			fs.blockedCloseOpen.Set(true)
		}
	}

	fs.triggerSave = func() {
		if active := fs.activeTabPeek(); active != nil {
			saveFileTab(active, false, nil)
		}
	}
	for _, existing := range fs.tabs.Peek() {
		if existing.preview != nil {
			existing := existing
			p.bindFileEditorHooks(existing, existing.preview, func() { saveFileTab(existing, false, nil) })
			existing.preview.Refresh()
		}
	}

	myui.Watch(fs.pending.Get, func(file, _ fileTarget) {
		rel := file.rel
		if rel == "" {
			return
		}
		fs.pending.Set(fileTarget{})
		fs.loadedOnce = true
		if file.endLine > 0 {
			armPreviewHighlight(fs, rel, file.pos.Line+1, file.endLine)
		} else {
			clearPreviewHighlight(fs)
		}
		dir := path.Dir(rel)
		if dir == "." {
			dir = ""
		}
		if file.endLine == 0 || fs.curDir.Peek() != dir || len(fs.entries.Peek()) == 0 {
			loadDir(dir)
		}
		openInTab(file, true)
	})

	// Detect external Agent edits when the active turn finishes.
	running := p.activeSess.Peek().State == client.SessionRunning
	unsubTurn := p.subscribePanelEvents(func(ev client.Event) {
		if p.turnFilesChanged(ev, &running) {
			checkTabsDisk(allOpenPaths())
		}
	})

	// Detect external disk changes when the window regains focus.
	activeWin, hiddenWin := p.ctx.WindowActive(), p.ctx.WindowHidden()
	focusWatchReady := false
	myui.Watch(func() bool { return activeWin.Get() && !hiddenWin.Get() }, func(on, prev bool) {
		if !focusWatchReady {
			focusWatchReady = true
			return
		}
		if on && !prev {
			checkTabsDisk(allOpenPaths())
		}
	})

	fs.viewGen++
	viewGen := fs.viewGen
	myui.OnCleanup(func() {
		unsubTurn()
		fs.overflowOpen.Set(false)
		fs.moreSheetOpen.Set(false)
		if fs.viewGen == viewGen {
			fs.triggerSave = nil
			clearPreviewHighlight(fs)
		}
	})

	if !fs.loadedOnce {
		myui.OnCleanup(p.ctx.After(0, func() {
			fs.loadedOnce = true
			loadDir(fs.curDir.Peek())
		}))
	}

	// Render close, revert, and batch-close blocked confirmation dialogs.
	p.renderFileDialogs(fs, saveFileTab, revertFileTab, activateTab)

	renderBreadcrumb := func() {
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.Height(36), s.Padding(0, 8), s.Gap(6), s.NoShrink(true),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
			s.Overflow(s.Clip),
		).Children(func() {
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2),
				s.Grow(1), s.MinWidth(0), s.Overflow(s.Clip),
			).Children(func() {
				myui.Dynamic(func() {
					cur := fs.curDir.Get()
					crumbBtn := func(label, target string, active, shrinkable bool) {
						col := colTextSecondary
						w := s.Regular
						if active {
							col = s.Palette.Text
							w = s.Medium
						}
						btn := compactTextButton(label, func() {
							loadDir(target)
						},
							s.When(shrinkable, s.Shrink(1), s.Overflow(s.Clip)),
							s.When(!shrinkable, s.NoShrink(true)),
						)
						btn.Children(func() {
							myui.Text(label).Style(
								s.FontSize(12), s.FontWeight(w), s.TextColor(col),
								s.MaxLines(1), s.When(shrinkable, s.MinWidth(0)),
							)
						})
					}
					crumbBtn(p.project, "", cur == "", cur == "")
					if cur != "" {
						parts := strings.Split(cur, "/")
						if len(parts) > 2 {
							parent := path.Dir(cur)
							if parent == "." {
								parent = ""
							}
							myui.Text("/").Style(s.FontSize(11), s.TextColor(colTextTertiary), s.NoShrink(true))
							crumbBtn("…", parent, false, false)
							myui.Text("/").Style(s.FontSize(11), s.TextColor(colTextTertiary), s.NoShrink(true))
							crumbBtn(parts[len(parts)-1], cur, true, true)
						} else {
							acc := ""
							for i, part := range parts {
								if acc == "" {
									acc = part
								} else {
									acc += "/" + part
								}
								myui.Text("/").Style(s.FontSize(11), s.TextColor(colTextTertiary), s.NoShrink(true))
								crumbBtn(part, acc, i == len(parts)-1, i == len(parts)-1)
							}
						}
					}
				})
			})
			newRefreshButton(p.tr("刷新", "Refresh"), fs.loadingDir, func() { loadDir(fs.curDir.Peek()) })()
		})
	}

	renderList := func() {
		myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			renderBreadcrumb()
			myui.ScrollView().TrackScroll(fs.listScroll).Busy(func() bool { return fs.loadingDir.Get() && len(fs.entries.Get()) == 0 }).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Children(func() {
				myui.Dynamic(func() {
					if fs.loadingDir.Get() && len(fs.entries.Get()) == 0 {
						panelLoading(p.tr("正在加载…", "Loading…"))
						return
					}
					if errMsg := fs.dirErr.Get(); errMsg != "" {
						panelErrorState(
							p.tr("无法加载目录", "Couldn't load folder"),
							errMsg,
							p.tr("重试", "Retry"),
							fs.loadingDir.Get,
							func() { loadDir(fs.curDir.Peek()) },
						)
						return
					}
					entries := fs.entries.Get()
					cur := fs.curDir.Get()
					sel := fs.selected.Get()
					openMap := make(map[string]*openFileTab)
					for _, t := range fs.tabs.Get() {
						openMap[t.path] = t
					}
					myui.Column().Style(s.Padding(6), s.Gap(1), s.Width(s.Fill)).Children(func() {
						if cur != "" {
							parent := path.Dir(cur)
							if parent == "." {
								parent = ""
							}
							panelCustomRow(func() { glyph(icArrowLeft, 14, colTextSecondary) }, "..", "", "", func() {
								loadDir(parent)
							})
						}
						if len(entries) == 0 {
							panelEmptyCenter(icFolder, p.tr("空目录", "Empty folder"))
							return
						}
						for _, f := range entries {
							f := f
							full := f.Path
							if cur != "" {
								full = path.Join(cur, f.Path)
							}
							isSel := f.Status != "dir" && full == sel
							openTab := openMap[full]
							myui.Row().Style(
								s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(9),
								s.Height(30), s.Padding(0, 8), s.Radius(rheaRadiusControl),
								selectableRow(isSel), s.Pressed(s.Background(colBarPressed)),
								s.Cursor(s.CursorPointer), s.Width(s.Fill),
							).Focusable().Role(myui.RoleButton).Label(f.Path).OnClick(func() {
								if f.Status == "dir" {
									loadDir(full)
								} else {
									openInTab(fileTarget{rel: full}, false)
								}
							}).Children(func() {
								if f.Status == "dir" {
									glyph(icFolder, 14, colBarInk)
								} else {
									glyph(icFile, 14, colTextSecondary)
								}
								myui.Text(f.Path).Style(s.FontSize(12.5), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
								if f.Status == "dir" {
									glyph(icChevRight, 12, colTextTertiary)
								} else if openTab != nil {
									myui.Dynamic(func() {
										switch {
										case openTab.diskConflict.Get():
											glyph(icAlert, 12, s.Palette.Warning)
										case openTab.isDirty():
											myui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(s.Palette.Warning), s.NoShrink(true))
										case openTab.readOnly.Get():
											glyph(icLock, 12, colTextTertiary)
										}
									})
								}
							})
						}
					})
				})
			})
		})
	}

	renderEditorPane := func(showBack bool) {
		myui.Column().Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
			p.renderFileTabBar(fs, showBack, activateTab, closeFileTab, closeBatchTabs)
			myui.DynamicOn(fs.selected.Get, func(sel string) {
				if sel == "" {
					panelEmptyCenter(icFile, p.tr("选择一个文件以预览", "Select a file to view"))
					return
				}
				tab := fs.tabByPath(sel)
				if tab == nil {
					panelEmptyCenter(icFile, p.tr("选择一个文件以预览", "Select a file to view"))
					return
				}

				// Action sub-toolbar
				p.renderFileSubToolbar(fs, tab, showBack, saveFileTab, loadFileTab, checkTabsDisk, closeBatchTabs)

				// Inline disk conflict bar (independent sibling so editor never unmounts)
				myui.Show(tab.diskConflict.Get, func() {
					myui.Column().Style(s.Width(s.Fill), collapseRevealMotion()).Children(func() {
						p.renderFileConflictBanner(tab, showBack, saveFileTab, loadFileTab)
					})
				})

				// Inline read-only notice bar (independent sibling so editor never unmounts)
				myui.Show(func() bool {
					return tab.readOnly.Get() && !tab.loading.Get() && tab.errMsg.Get() == "" && !tab.diskConflict.Get()
				}, func() {
					myui.Column().Style(s.Width(s.Fill), collapseRevealMotion()).Children(func() {
						p.renderFileReadOnlyBanner(tab)
					})
				})

				// Editor body (only remounts when loading/error/preview identity changes)
				myui.DynamicOn(func() fileEditorBodyKey {
					return fileEditorBodyKey{
						path:    tab.path,
						loading: tab.loading.Get(),
						errMsg:  tab.errMsg.Get(),
						viewGen: tab.viewGen.Get(),
					}
				}, func(k fileEditorBodyKey) {
					if k.loading {
						panelLoading(p.tr("正在加载…", "Loading…"))
						return
					}
					if k.errMsg != "" {
						panelErrorState(
							p.tr("无法加载文件", "Couldn't load file"),
							k.errMsg,
							p.tr("重试", "Retry"),
							tab.loading.Get,
							func() { loadFileTab(tab, tab.position.Peek()) },
						)
						return
					}
					if tab.preview == nil {
						return
					}
					preview := tab.preview
					fs.previewMountGen++
					mountGen := fs.previewMountGen
					fs.preview = preview
					edEl := editor.View(preview).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0))
					fs.editorEl = edEl
					myui.OnCleanup(func() {
						if fs.previewMountGen == mountGen {
							fs.preview = nil
							fs.editorEl = myui.Element{}
						}
					})
					syncPreviewHighlight(p.ctx, fs, preview, tab.path)
				})
			})
		})
	}

	myui.Dynamic(func() {
		if p.isWide() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
				// The list yields its room to the preview only while a file is open;
				// an empty preview keeps the picker reachable.
				myui.Show(func() bool { return !fs.listHidden.Get() || fs.selected.Get() == "" }, func() {
					myui.Column().Style(
						s.Width(260), s.NoShrink(true), s.Height(s.Fill), s.Overflow(s.Clip),
						s.BorderWidth(0, 1, 0, 0), s.BorderColor(colHairline),
						collapseRevealMotion(),
					).Children(renderList)
				})
				renderEditorPane(false)
			})
			return
		}
		if fs.selected.Get() != "" {
			renderEditorPane(true)
			return
		}
		renderList()
	})
}

func (p *workspacePanel) renderFileSubToolbar(
	fs *panelFilesState,
	tab *openFileTab,
	narrow bool,
	saveFileTab func(*openFileTab, bool, func()),
	loadFileTab func(*openFileTab, editor.Pos),
	checkTabsDisk func([]string),
	closeBatchTabs func(string, tabCloseMode),
) {
	sel := tab.path
	saveTip := func() string {
		keycaps := p.effectiveShortcutKeycaps(shortcutSaveFile)
		return p.tr("保存 ("+keycaps+")", "Save ("+keycaps+")")
	}
	findTip := func() string {
		keycaps := p.effectiveShortcutKeycaps(shortcutFind)
		return p.tr("查找 ("+keycaps+")", "Find ("+keycaps+")")
	}

	myui.DynamicOn(p.isMobileViewport, func(mobile bool) {
		barH := float32(36)
		if mobile {
			barH = 48
		}
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.Height(barH), s.Padding(0, 10), s.Gap(8), s.NoShrink(true),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
		).Children(func() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Height(s.Fill), s.Gap(6), s.Grow(1), s.MinWidth(0)).Children(func() {
				displayPath := sel
				if narrow || mobile {
					displayPath = shortDisplayPath(sel)
				}
				myui.Text(displayPath).Style(
					s.Font("monospace"), s.FontSize(12), s.FontWeight(s.Medium),
					s.MaxLines(1), s.MinWidth(0), s.Shrink(1), s.Y(-1),
				).Tooltip(sel)

				myui.Dynamic(func() {
					switch {
					case tab.readOnly.Get() && !tab.loading.Get() && tab.errMsg.Get() == "":
						badgeText := p.tr("只读 · 非 UTF-8", "Read-only · Non-UTF-8")
						if tab.readOnlyReason.Get() == "unsupported" {
							badgeText = p.tr("只读", "Read-only")
						}
						softStatusBadge(badgeText, icLock, colTextSecondary, colSurfaceSubtle)
					case tab.saving.Get():
						savingText := p.tr("保存中…", "Saving…")
						announceStatus(myui.Current(), savingText)
						liveStatus(softStatusBadge(savingText, nil, colTextSecondary, colSurfaceSubtle))
					case tab.isDirty():
						softStatusBadge(p.tr("未保存", "Unsaved"), nil, s.Palette.Warning, colWarnWash)
					}
				})
			})

			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Height(s.Fill), s.Gap(2), s.NoShrink(true)).Children(func() {
				// Edit actions (Revert + Save + hairline divider) appear only when unsaved or saving.
				myui.Show(func() bool {
					return !tab.readOnly.Get() && !tab.loading.Get() && tab.errMsg.Get() == "" && (tab.isDirty() || tab.saving.Get())
				}, func() {
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2), s.NoShrink(true), toolbarGroupMotion()).Children(func() {
						if !mobile {
							iconBtn(icDiscard, p.tr("撤销改动", "Revert changes"), func() {
								if tab.saving.Peek() {
									return
								}
								fs.revertConfirmPath.Set(tab.path)
								fs.revertConfirmOpen.Set(true)
							}).Disabled(tab.saving.Get)
						}

						saveBtn := iconButtonBase(saveTip, func() {
							saveFileTab(tab, false, nil)
						}).Style(
							s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)),
						).Disabled(tab.saving.Get).Busy(tab.saving.Get).Label(p.tr("保存", "Save"))
						if mobile {
							saveBtn.Style(s.Width(mobileTouchTarget), s.Height(mobileTouchTarget), s.Radius(mobileTouchTarget/2))
						}
						saveBtn.Children(func() {
							myui.DynamicOn(tab.saving.Get, func(saving bool) {
								if saving {
									myui.Spinner().Style(s.Width(14), s.Height(14), s.TextColor(colBarInk))
								} else {
									glyph(icSave, 15, colBarInk)
								}
							})
						})

						if !mobile {
							myui.Box().Style(s.Width(1), s.Height(14), s.Background(colHairline), s.Margin(0, 4), s.NoShrink(true))
						}
					})
				})

				// Minimal, uncluttered toolbar: Find + More (far right).
				// Secondary & contextual utilities (Quote, Wrap, Reload, Copy path, Open in Finder/app) live in More.
				myui.Show(func() bool {
					return !tab.loading.Get() && tab.errMsg.Get() == ""
				}, func() {
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2), s.NoShrink(true)).Children(func() {
						if mobile {
							mobileIconBtn(icSearch, p.tr("查找", "Find"), func() {
								runFileEditorCommand(tab, editor.Find)
							})
						} else {
							iconBtn(icSearch, findTip, func() {
								runFileEditorCommand(tab, editor.Find)
							}).Label(p.tr("查找", "Find"))
						}
						p.renderFileMoreMenu(fs, tab, mobile, loadFileTab, checkTabsDisk, closeBatchTabs)
					})
				})
			})
		})
	})
}

func (p *workspacePanel) renderFileConflictBanner(
	tab *openFileTab,
	narrow bool,
	saveFileTab func(*openFileTab, bool, func()),
	loadFileTab func(*openFileTab, editor.Pos),
) {
	busy := func() bool { return tab.saving.Get() || tab.loading.Get() }
	onReload := func() { loadFileTab(tab, tab.position.Peek()) }
	onKeep := func() { saveFileTab(tab, true, nil) }
	btnH := pickerDimension(toolbarControl, mobileTouchTarget)

	if narrow {
		myui.Column().Style(
			s.Width(s.Fill), s.Padding(8, 12), s.Gap(8), s.NoShrink(true),
			s.Background(colWarnWash),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
		).Children(func() {
			liveAlert(myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7), s.Width(s.Fill))).Children(func() {
				glyph(icAlert, 14, s.Palette.Warning)
				myui.Text(p.tr("磁盘上的文件已更改（外部或 Agent 修改）", "File changed on disk (external or Agent edit)")).Style(
					s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.MinWidth(0), s.Grow(1),
				)
			})
			myui.Row().Style(s.Direction(s.Horizontal), s.Gap(8), s.Width(s.Fill)).Children(func() {
				sizedActionBtn(p.tr("重新载入", "Reload"), btnH, false, onReload).Disabled(busy).Busy(busy).Style(s.Grow(1))
				sizedActionBtn(p.tr("保留我的", "Keep mine"), btnH, true, onKeep).Disabled(busy).Busy(busy).Style(s.Grow(1))
			})
		})
		return
	}

	myui.Row().Style(
		s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween),
		s.Padding(8, 12), s.Gap(10), s.NoShrink(true),
		s.Background(colWarnWash),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
	).Children(func() {
		liveAlert(myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Grow(1), s.MinWidth(0))).Children(func() {
			glyph(icAlert, 15, s.Palette.Warning)
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.Wrap(true), s.MinWidth(0), s.Grow(1)).Children(func() {
				myui.Text(p.tr("磁盘上的文件已更改", "File changed on disk")).Style(
					s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.NoWrap(true),
				)
				myui.Text(p.tr("Agent 或外部进程更新了此文件，请选择重新载入或保留当前编辑。", "Updated by the Agent or an external process. Reload or keep your edits.")).Style(
					s.FontSize(12), s.TextColor(colTextSecondary), s.MinWidth(0), s.Shrink(1),
				)
			})
		})
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
			sizedActionBtn(p.tr("重新载入", "Reload"), btnH, false, onReload).Disabled(busy).Busy(busy)
			sizedActionBtn(p.tr("保留我的", "Keep mine"), btnH, true, onKeep).Disabled(busy).Busy(busy)
		})
	})
}

func (p *workspacePanel) renderFileReadOnlyBanner(tab *openFileTab) {
	msg := p.tr("非 UTF-8 编码文件，当前以只读模式打开，无法编辑或保存。", "Non-UTF-8 file opened read-only. Editing and saving are disabled.")
	if tab.readOnlyReason.Peek() == "unsupported" {
		msg = p.tr("当前主机 Engine 版本不支持编辑保存，以只读模式打开。", "This host's Engine does not support editing and saving; opened read-only.")
	}
	announceStatus(myui.Current(), msg)
	liveStatus(myui.Row().Style(
		s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center),
		s.Padding(7, 12), s.Gap(8), s.NoShrink(true),
		s.Background(colCanvasSubtle),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
	)).Children(func() {
		glyph(icLock, 13, colTextSecondary)
		myui.Text(msg).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.MinWidth(0), s.Grow(1))
	})
}

func panelEmptyCenter(ic *myui.SVG, text string) {
	myui.Column().Style(
		s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center),
		s.Padding(28), s.Gap(8),
	).Children(func() {
		emptyMessage(ic, text, "")
	})
}
