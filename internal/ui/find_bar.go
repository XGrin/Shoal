package ui

import (
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"
)

const (
	findMinQueryRunes  = 2
	findIndexBatchSize = 128
)

var (
	findTitleCopy       = [2]string{"在对话中查找", "Find in conversation"}
	findPlaceholderCopy = [2]string{"在对话中查找…", "Find in conversation…"}
	findPrevCopy        = [2]string{"上一个", "Previous"}
	findNextCopy        = [2]string{"下一个", "Next"}
	findCloseCopy       = [2]string{"关闭", "Close"}
	findNoMatchesCopy   = [2]string{"没有找到", "No matches"}
	findMinCharsCopy    = [2]string{"至少输入 2 个字符", "Type 2+ chars"}
	findIndexingCopy    = [2]string{"正在为对话建立索引，结果可能不全", "Indexing conversation, results may be incomplete"}
	findLoadedOnlyCopy  = [2]string{"仅搜索已加载消息", "Only loaded messages searched"}
	findLoadEarlierCopy = [2]string{"加载更早", "Load earlier"}
	findLoadingCopy     = [2]string{"正在加载…", "Loading…"}
)

type findMatchKind uint8

const (
	findMatchNone findMatchKind = iota
	findMatchOther
	findMatchCurrent
)

type findIndexEntry struct {
	raw   string
	plain string
	done  bool
}

type findIndexSnap struct {
	id        string
	raw       string
	streaming bool
}

type findIndexResult struct {
	id    string
	entry findIndexEntry
}

type transcriptFindUI struct {
	open        *myui.Signal[bool]
	query       *myui.Signal[string]
	matches     *myui.Signal[[]string]
	matchSet    *myui.Signal[map[string]struct{}]
	current     *myui.Signal[int]
	activeRowID *myui.Signal[string]
	indexing    *myui.Signal[bool]
	inputEl     *myui.TextInputElement

	cache        map[string]findIndexEntry
	indexGen     *atomic.Uint64
	buildRunning bool
	buildPending bool
	selectOnShow bool

	// Test-only hook invoked on the indexing goroutine before processing each batch.
	beforeIndexBatch func()
}

func newTranscriptFindUI() transcriptFindUI {
	return transcriptFindUI{
		open:        myui.NewSignal(false),
		query:       myui.NewSignal(""),
		matches:     myui.NewSignalFunc[[]string](nil, slices.Equal),
		matchSet:    myui.NewSignalFunc[map[string]struct{}](nil, nil),
		current:     myui.NewSignal(-1),
		activeRowID: myui.NewSignal(""),
		indexing:    myui.NewSignal(false),
		cache:       make(map[string]findIndexEntry),
		indexGen:    new(atomic.Uint64),
	}
}

func normalizeFindQuery(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

func isCJKFindRune(r rune) bool {
	return unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Hangul, r)
}

func isFindQueryActive(normalized string) bool {
	if normalized == "" {
		return false
	}
	if utf8.RuneCountInString(normalized) >= findMinQueryRunes {
		return true
	}
	for _, r := range normalized {
		if isCJKFindRune(r) {
			return true
		}
	}
	return false
}

func isFindableRow(r *transcriptRow) bool {
	return r != nil && (r.kind == client.ItemUserMessage || r.kind == client.ItemAssistantMessage)
}

// markdownPlainText extracts visible plain text from Markdown using MyGo's parser
// so formatting syntax, link destinations, and code fences do not cause false hits.
func markdownPlainText(src string, streaming bool) string {
	if src == "" {
		return ""
	}
	var doc *parser.Document
	if streaming {
		doc = parser.New(parser.Default)
		doc.SetStreaming(true)
		doc.Set(src)
	} else {
		doc = parser.Parse(src)
	}
	var b strings.Builder
	for i := 1; i < doc.Len(); i++ {
		blk := doc.Block(i)
		switch blk.Kind {
		case parser.Paragraph, parser.Heading, parser.TableCell:
			if text := parser.PlainText(doc.Inlines(i)); text != "" {
				if b.Len() > 0 {
					b.WriteByte('\n')
				}
				b.WriteString(text)
			}
		case parser.CodeBlock, parser.MathBlock, parser.HTMLBlock:
			if text := doc.Lines(i); text != "" {
				if b.Len() > 0 {
					b.WriteByte('\n')
				}
				b.WriteString(text)
			}
		}
	}
	return b.String()
}

func (f *transcriptFindUI) matchKind(rowID string) findMatchKind {
	if !f.open.Get() || rowID == "" {
		return findMatchNone
	}
	if f.activeRowID.Get() == rowID {
		return findMatchCurrent
	}
	if _, ok := f.matchSet.Get()[rowID]; ok {
		return findMatchOther
	}
	return findMatchNone
}

// hasBlockingModal reports whether a high-priority modal dialog or popover
// overlay (confirmations, command palette, host/project forms, view options,
// host filter) is currently open and must block all global shortcuts.
func (a *App) hasBlockingModal() bool {
	shell := a.shellApp()
	return shell.desktopViewOptions.Peek() ||
		shell.paletteOpen.Peek() || shell.remoteAddFormOpen.Peek() || shell.renamingHostID.Peek() != "" ||
		shell.iconPickingProject.Peek().WorkspaceID != "" || shell.removingProject.Peek().WorkspaceID != "" ||
		shell.pendingWebLink.Peek() != (webLinkConfirm{}) || shell.archiveConfirm.Peek() != nil ||
		shell.deleteConfirm.Peek() != nil || shell.hostFilterOpen.Peek() ||
		(shell.worktreeProjectGuard != nil && shell.worktreeProjectGuard.pendingSwitch.Peek() != (worktreeProjectPendingSwitch{}))
}

func (a *App) hasSettingsOverlay() bool {
	shell := a.shellApp()
	return shell.settingsOpen.Peek() || shell.mobileSettings.Peek()
}

func (a *App) hasBlockingOverlay() bool {
	shell := a.shellApp()
	return shell.hasBlockingModal() || shell.hasSettingsOverlay() || shell.mobileInspector.Peek()
}

func (a *App) handleFindShortcut() {
	target := a.focusedConversationPeek()
	if a.inspectorOpen.Peek() {
		if a.inspectorExpanded.Peek() {
			if a.visibleLane == nil {
				return
			}
			target = a.visibleLane
		} else if lane := a.visibleLane; lane != nil && lane.lanePane.Valid() && myui.Untrack(lane.lanePane.FocusWithin) {
			target = lane
		}
	}
	target.openFindBar()
}

func (a *App) openFindBar() {
	if len(a.rows.Peek()) == 0 {
		return
	}
	if a.find.open.Peek() {
		if inp := a.find.inputEl; inp != nil && inp.Valid() {
			inp.Focus()
			inp.SetTextSelection(0, utf8.RuneCountInString(a.find.query.Peek()))
		}
		return
	}
	a.find.selectOnShow = a.find.query.Peek() != ""
	a.find.open.Set(true)
	a.syncFindIndex()
	a.recomputeFindMatches(true)
}

func (a *App) closeFindBar(focusComposer bool) {
	wasOpen := a.find.open.Peek()
	a.cancelFindIndex()
	if wasOpen {
		a.find.open.Set(false)
	}
	a.clearFindMatches()
	if focusComposer && a.composerEl != nil && a.composerEl.Valid() {
		a.composerEl.Focus()
	}
}

func (a *App) resetFindBar() {
	a.cancelFindIndex()
	a.find.open.Set(false)
	a.find.query.Set("")
	a.find.selectOnShow = false
	a.clearFindMatches()
	clear(a.find.cache)
}

func (a *App) cancelFindIndex() {
	if a.find.indexGen != nil {
		a.find.indexGen.Add(1)
	}
	a.find.buildRunning = false
	a.find.buildPending = false
	if a.find.indexing.Peek() {
		a.find.indexing.Set(false)
	}
}

func (a *App) clearFindMatches() {
	if len(a.find.matches.Peek()) > 0 {
		a.find.matches.Set(nil)
	}
	if len(a.find.matchSet.Peek()) > 0 {
		a.find.matchSet.Set(nil)
	}
	if a.find.current.Peek() != -1 {
		a.find.current.Set(-1)
	}
	if a.find.activeRowID.Peek() != "" {
		a.find.activeRowID.Set("")
	}
}

func (a *App) onFindRowsChanged() {
	if !a.find.open.Peek() {
		return
	}
	a.syncFindIndex()
	a.recomputeFindMatches(false)
}

func (a *App) collectDirtyFindRows() []findIndexSnap {
	rows := a.rows.Peek()
	live := make(map[string]struct{}, len(rows))
	var pending []findIndexSnap
	for _, r := range rows {
		if !isFindableRow(r) {
			continue
		}
		live[r.id] = struct{}{}
		raw := r.text.Peek()
		done := r.done.Peek()
		if entry, ok := a.find.cache[r.id]; ok && entry.raw == raw && entry.done == done {
			continue
		}
		pending = append(pending, findIndexSnap{
			id:        r.id,
			raw:       raw,
			streaming: !done,
		})
	}
	for id := range a.find.cache {
		if _, ok := live[id]; !ok {
			delete(a.find.cache, id)
		}
	}
	return pending
}

func (a *App) syncFindIndex() {
	if !a.find.open.Peek() {
		return
	}
	if a.find.buildRunning {
		a.find.buildPending = true
		return
	}
	pending := a.collectDirtyFindRows()
	if len(pending) == 0 {
		if a.find.indexing.Peek() {
			a.find.indexing.Set(false)
		}
		return
	}
	if a.ctx == nil {
		for _, snap := range pending {
			a.find.cache[snap.id] = findIndexEntry{
				raw:   snap.raw,
				plain: strings.ToLower(markdownPlainText(snap.raw, snap.streaming)),
				done:  !snap.streaming,
			}
		}
		a.find.indexing.Set(false)
		a.recomputeFindMatches(false)
		return
	}
	hasUncached := false
	for _, snap := range pending {
		if _, ok := a.find.cache[snap.id]; !ok {
			hasUncached = true
			break
		}
	}
	showIndexing := hasUncached && (len(pending) > 1 || !pending[0].streaming)

	gen := a.find.indexGen.Add(1)
	genCounter := a.find.indexGen
	hook := a.find.beforeIndexBatch
	a.find.buildRunning = true
	a.find.buildPending = false
	if showIndexing {
		a.find.indexing.Set(true)
	}

	go func() {
		for start := 0; start < len(pending); start += findIndexBatchSize {
			if genCounter.Load() != gen {
				return
			}
			if hook != nil {
				hook()
				if genCounter.Load() != gen {
					return
				}
			}
			end := min(start+findIndexBatchSize, len(pending))
			batch := make([]findIndexResult, 0, end-start)
			for _, snap := range pending[start:end] {
				batch = append(batch, findIndexResult{
					id: snap.id,
					entry: findIndexEntry{
						raw:   snap.raw,
						plain: strings.ToLower(markdownPlainText(snap.raw, snap.streaming)),
						done:  !snap.streaming,
					},
				})
			}
			finalBatch := end == len(pending)
			a.postUI(func() {
				if a.find.indexGen.Load() != gen {
					return
				}
				for _, item := range batch {
					a.find.cache[item.id] = item.entry
				}
				if finalBatch {
					a.find.buildRunning = false
					if a.find.buildPending {
						a.find.buildPending = false
						a.syncFindIndex()
					} else {
						a.find.indexing.Set(false)
					}
				}
				a.recomputeFindMatches(false)
			})
		}
	}()
}

func (a *App) recomputeFindMatches(scrollOnChange bool) {
	if !a.find.open.Peek() {
		return
	}
	q := normalizeFindQuery(a.find.query.Peek())
	if !isFindQueryActive(q) {
		a.clearFindMatches()
		return
	}
	var matches []string
	for _, r := range a.rows.Peek() {
		if !isFindableRow(r) {
			continue
		}
		if entry, ok := a.find.cache[r.id]; ok && strings.Contains(entry.plain, q) {
			matches = append(matches, r.id)
		}
	}
	if len(matches) == 0 {
		a.clearFindMatches()
		return
	}
	set := make(map[string]struct{}, len(matches))
	for _, id := range matches {
		set[id] = struct{}{}
	}
	prevID := a.find.activeRowID.Peek()
	idx := 0
	kept := false
	if prevID != "" {
		if pos := slices.Index(matches, prevID); pos >= 0 {
			idx = pos
			kept = true
		}
	}
	a.find.matches.Set(matches)
	a.find.matchSet.Set(set)
	a.find.current.Set(idx)
	a.find.activeRowID.Set(matches[idx])
	if !kept || scrollOnChange {
		a.scrollToFindRow(matches[idx])
	}
}

func (a *App) findNext() {
	a.stepFindMatch(1)
}

func (a *App) findPrev() {
	a.stepFindMatch(-1)
}

func (a *App) stepFindMatch(delta int) {
	matches := a.find.matches.Peek()
	if len(matches) == 0 {
		return
	}
	cur := a.find.current.Peek()
	var next int
	if cur < 0 || cur >= len(matches) {
		if delta < 0 {
			next = len(matches) - 1
		} else {
			next = 0
		}
	} else {
		next = (cur + delta + len(matches)) % len(matches)
	}
	a.find.current.Set(next)
	a.find.activeRowID.Set(matches[next])
	a.scrollToFindRow(matches[next])
}

func (a *App) scrollToFindRow(rowID string) {
	if rowID == "" {
		return
	}
	if r := a.rowByID[rowID]; r != nil && r.kind == client.ItemUserMessage && !r.expanded.Peek() {
		if r.bodyTruncated != nil && r.bodyTruncated.Peek() {
			r.expandWhenCut = false
			r.expanded.Set(true)
		} else {
			r.expandWhenCut = true
		}
	}
	if a.listEl == nil || !a.listEl.Valid() {
		return
	}
	a.clearFoldTail()
	myui.Flush()
	for i, r := range myui.Untrack(a.displayRows) {
		if r != nil && r.id == rowID {
			a.listEl.ScrollTo(i, s.Center)
			return
		}
	}
}

func (f *transcriptFindUI) activeQuery() string {
	if !f.open.Get() {
		return ""
	}
	q := normalizeFindQuery(f.query.Get())
	if !isFindQueryActive(q) {
		return ""
	}
	return q
}

func (a *App) attachFindHighlight(el myui.Element, rowID string) {
	termsFor := func(kind findMatchKind) func() []string {
		return func() []string {
			if a.find.matchKind(rowID) != kind {
				return nil
			}
			if q := a.find.activeQuery(); q != "" {
				return []string{q}
			}
			return nil
		}
	}
	el.HighlightText(&myui.TextHighlight{
		Terms: termsFor(findMatchOther),
		Color: colFindMatchBg,
	}).HighlightText(&myui.TextHighlight{
		Terms: termsFor(findMatchCurrent),
		Color: colFindCurrentBg,
	})
}

func (a *App) findStatusText() string {
	return formatFindStatus(
		a.find.query.Get(),
		a.find.matches.Get(),
		a.find.current.Get(),
		a.find.indexing.Get(),
		a.lang.Get(),
	)
}

func (a *App) findStatusTextPeek() string {
	return formatFindStatus(
		a.find.query.Peek(),
		a.find.matches.Peek(),
		a.find.current.Peek(),
		a.find.indexing.Peek(),
		a.lang.Peek(),
	)
}

func formatFindStatus(rawQuery string, matches []string, current int, indexing bool, lang Lang) string {
	q := normalizeFindQuery(rawQuery)
	if q == "" {
		return ""
	}
	if !isFindQueryActive(q) {
		return findMinCharsCopy[lang]
	}
	if len(matches) == 0 {
		if indexing {
			return ""
		}
		return findNoMatchesCopy[lang]
	}
	if current < 0 || current >= len(matches) {
		current = 0
	}
	return fmt.Sprintf("%d / %d", current+1, len(matches))
}

func (a *App) findBarView(mode layoutMode) {
	if mode == layoutMobile {
		return
	}
	myui.Show(a.find.open.Get, func() {
		ctx := myui.Current()
		if a.find.indexing.Peek() {
			ctx.Announce(findIndexingCopy[a.lang.Peek()])
		}
		if status := a.findStatusTextPeek(); status != "" {
			ctx.Announce(status)
		}

		watchReady := false
		myui.Watch(a.find.query.Get, func(_, _ string) {
			if !watchReady {
				watchReady = true
				return
			}
			a.recomputeFindMatches(true)
		})
		indexingWatchReady := false
		myui.Watch(a.find.indexing.Get, func(indexing, prev bool) {
			if !indexingWatchReady {
				indexingWatchReady = true
				return
			}
			if indexing && !prev {
				ctx.Announce(findIndexingCopy[a.lang.Peek()])
			}
		})

		var composingJustEnded bool
		var cancelComposeGuard func()
		clearComposeGuard := func() {
			if cancelComposeGuard != nil {
				cancelComposeGuard()
				cancelComposeGuard = nil
			}
			composingJustEnded = false
		}
		myui.OnCleanup(func() {
			clearComposeGuard()
			a.find.inputEl = nil
		})

		myui.Row().PassThrough(true).Style(
			s.Position(s.Absolute), s.Top(10), s.Left(12), s.Right(12),
			s.Direction(s.Horizontal), s.Justify(s.End),
		).Children(func() {
			card := myui.Column().Style(
				s.Width(336), s.MaxWidth(s.Fill), s.MinWidth(0),
				s.Radius(rheaRadiusPopover), s.Overflow(s.Clip),
				s.Background(colSurfaceRaised),
				s.BorderWidth(1), s.BorderColor(colHairlineFirm),
				s.Shadow(colMenuShadow),
				s.Enter(s.Y(-6), s.Opacity(0)), s.Exit(s.Y(-6), s.Opacity(0)),
				myui.Animate(&myui.Transition{
					Animation:    myui.Animation{Duration: 160 * time.Millisecond, Ease: myui.CubicBezier(.165, .84, .44, 1)},
					ExitDuration: 100 * time.Millisecond,
				}),
			).OnKey(func(k myui.KeyEvent) bool {
				if k.Key == myui.KeyEscape && k.Mods == 0 && !k.Repeat && !composingJustEnded {
					a.closeFindBar(true)
					return true
				}
				return false
			})

			card.Children(func() {
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4),
					s.Width(s.Fill), s.MinWidth(0),
					s.Padding(5, 6, 5, 10),
				).Children(func() {
					glyph(icSearch, 13.5, colTextTertiary).Style(s.NoShrink(true))

					var inp *myui.TextInputElement
					inp = myui.TextInputBase(a.find.query).
						Placeholder(func() string { return findPlaceholderCopy[a.lang.Get()] }).
						OnTextKey(func(k myui.TextKey) bool {
							if inp.Composing() {
								return false
							}
							switch k.Key {
							case myui.KeyEscape:
								if k.Mods == 0 && !composingJustEnded {
									a.closeFindBar(true)
									return true
								}
							case myui.KeyEnter:
								if k.Mods == 0 {
									a.findNext()
									return true
								}
								if k.Mods == myui.Shift {
									a.findPrev()
									return true
								}
							}
							return false
						})
					inp.Label(func() string { return findTitleCopy[a.lang.Get()] }).
						AutoFocus().
						OnFocus(func(on bool) {
							if on && a.find.selectOnShow {
								a.find.selectOnShow = false
								inp.SetTextSelection(0, utf8.RuneCountInString(a.find.query.Peek()))
							}
						}).
						Style(
							s.Grow(1), s.MinWidth(48), s.Height(24),
							s.Padding(0, 2), s.BorderWidth(0), s.Background(s.Transparent),
							s.FontSize(12.5),
						)
					a.find.inputEl = inp

					myui.Watch(inp.Composing, func(composing, prev bool) {
						if composing {
							clearComposeGuard()
							return
						}
						if prev {
							clearComposeGuard()
							composingJustEnded = true
							cancelComposeGuard = ctx.After(imeEscapeGuardWindow, func() {
								cancelComposeGuard = nil
								composingJustEnded = false
							})
						}
					})

					// Match count, no-match label, or short-query hint. Keep the RoleStatus
					// node mounted while the find bar is open so MyGo liveRegions politely
					// announces subsequent text updates without stealing focus.
					myui.Text(a.findStatusText).Role(myui.RoleStatus).Style(
						s.FontSize(11.5), s.NoWrap(true), s.NoShrink(true),
						s.TextColor(colTextSecondary),
						s.Dynamic(func() s.Attr {
							if a.findStatusText() == "" {
								return s.Padding(0, 0)
							}
							return s.Padding(0, 4)
						}),
					)

					// Hairline separator between status and action buttons
					myui.Box().Style(
						s.Width(1), s.Height(14), s.Background(colHairline),
						s.Margin(0, 2), s.NoShrink(true),
					)

					noMatches := func() bool { return len(a.find.matches.Get()) == 0 }
					findBarIconButton(icChevUp,
						func() string { return findPrevCopy[a.lang.Get()] },
						func() string { return findPrevCopy[a.lang.Get()] + " (Shift+↵)" },
						noMatches,
						a.findPrev,
					)
					findBarIconButton(icChevDown,
						func() string { return findNextCopy[a.lang.Get()] },
						func() string { return findNextCopy[a.lang.Get()] + " (↵)" },
						noMatches,
						a.findNext,
					)
					findBarIconButton(icClose,
						func() string { return findCloseCopy[a.lang.Get()] },
						func() string { return findCloseCopy[a.lang.Get()] + " (Esc)" },
						nil,
						func() { a.closeFindBar(true) },
					)
				})

				myui.Show(a.find.indexing.Get, func() {
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
						s.Width(s.Fill), s.MinWidth(0),
						s.Padding(5, 10),
						s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
						s.Background(colSurfaceSubtle),
					).Children(func() {
						myui.Spinner().Style(s.Width(11), s.Height(11), s.NoShrink(true))
						myui.Text(func() string { return findIndexingCopy[a.lang.Get()] }).Role(myui.RoleStatus).Style(
							s.FontSize(11), s.TextColor(colTextSecondary),
							s.MinWidth(0), s.Shrink(1),
						)
					})
				})

				myui.Show(func() bool {
					return a.hasMoreItems.Get() && isFindQueryActive(normalizeFindQuery(a.find.query.Get()))
				}, func() {
					ctx.Announce(findLoadedOnlyCopy[a.lang.Peek()])
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8),
						s.Width(s.Fill), s.MinWidth(0),
						s.Padding(5, 8, 5, 10),
						s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
						s.Background(colSurfaceSubtle),
					).Children(func() {
						myui.Text(func() string { return findLoadedOnlyCopy[a.lang.Get()] }).Role(myui.RoleStatus).Style(
							s.FontSize(11), s.TextColor(colTextSecondary),
							s.MinWidth(0), s.Shrink(1), s.MaxLines(1),
						)
						loadBtn := myui.ButtonBase().
							Label(func() string { return findLoadEarlierCopy[a.lang.Get()] }).
							Disabled(a.loadingEarlier.Get).
							Style(
								s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center), s.Gap(4),
								s.Height(22), s.Padding(0, 8), s.Radius(rheaRadiusKeycap), s.NoShrink(true),
								s.Background(colSurfaceRaised),
								s.BorderWidth(1), s.BorderColor(colHairlineFirm),
								s.Hover(s.Background(colBarHover)),
								s.Pressed(s.Background(colBarPressed)),
								s.Disabled(s.Opacity(0.6), s.Cursor(s.CursorDefault)),
								s.Cursor(s.CursorPointer),
							).
							OnClick(func() {
								if inp := a.find.inputEl; inp != nil && inp.Valid() {
									inp.Focus()
								}
								a.loadEarlierItems()
							})
						loadBtn.Children(func() {
							myui.Show(a.loadingEarlier.Get, func() {
								myui.Spinner().Style(s.Width(10), s.Height(10), s.NoShrink(true))
							})
							myui.Text(func() string {
								if a.loadingEarlier.Get() {
									return findLoadingCopy[a.lang.Get()]
								}
								return findLoadEarlierCopy[a.lang.Get()]
							}).Style(
								s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text),
								s.NoWrap(true),
							)
						})
					})
				})
			})
		})
	})
}

func findBarIconButton(ic *myui.SVG, label, tip func() string, disabled func() bool, onClick func()) {
	btn := myui.ButtonBase().
		Label(label).
		Tooltip(tip).
		Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
			s.Width(compactControl), s.Height(compactControl), s.Radius(rheaRadiusKeycap),
			s.NoShrink(true),
			s.Hover(s.Background(colBarHover)),
			s.Pressed(s.Background(colBarPressed)),
			s.Disabled(s.Opacity(0.35), s.Cursor(s.CursorDefault)),
			s.Cursor(s.CursorPointer),
		).
		OnClick(onClick)
	if disabled != nil {
		btn.Disabled(disabled)
	}
	btn.Children(func() {
		glyph(ic, 13.5, colBarInk)
	})
}
