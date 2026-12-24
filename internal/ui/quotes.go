package ui

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

// quoteKind identifies what kind of source a composer quote chip references.
// Keeping this typed enum lets future file-line quotes share the exact same
// composer chip, tray, serialization, and jump-back machinery.
type quoteKind uint8

const (
	quoteReply quoteKind = iota
)

type quoteItem struct {
	id         uint64
	kind       quoteKind
	text       string
	comment    string
	sourceRow  string
	sourceFile string
	startLine  int
	endLine    int
}

func (q quoteItem) sameTarget(other quoteItem) bool {
	return q.kind == other.kind &&
		q.sourceRow == other.sourceRow &&
		q.sourceFile == other.sourceFile &&
		q.startLine == other.startLine &&
		q.endLine == other.endLine &&
		q.text == other.text &&
		q.comment == other.comment
}

func (q quoteItem) preview() string {
	return quotePreviewText(q.text)
}

func (q quoteItem) sourceHint(lang Lang) string {
	switch q.kind {
	case quoteReply:
		if q.sourceRow != "" {
			return quoteSourceReplyJump[lang]
		}
		return quoteSourceReply[lang]
	default:
		return quoteSourceReply[lang]
	}
}

func normalizeQuoteMatchText(raw string) string {
	fields := strings.Fields(strings.ReplaceAll(raw, "\uFFFC", " "))
	if len(fields) == 0 {
		return ""
	}
	return strings.Join(fields, " ")
}

func quotePreviewText(raw string) string {
	joined := normalizeQuoteMatchText(raw)
	if joined == "" {
		return ""
	}
	const maxPreviewRunes = 160
	if utf8.RuneCountInString(joined) <= maxPreviewRunes {
		return joined
	}
	runes := []rune(joined)
	return strings.TrimSpace(string(runes[:maxPreviewRunes])) + "…"
}

func normalizeInlineComment(raw string) string {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	var lines []string
	for _, line := range strings.Split(normalized, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		lines = append(lines, trimmed)
	}
	return strings.Join(lines, " ")
}

type quoteTrayDisclosure uint8

const (
	quoteTrayAuto quoteTrayDisclosure = iota
	quoteTrayExpanded
	quoteTrayCollapsed
)

const quoteJumpHighlightDuration = 2400 * time.Millisecond

var (
	quoteActionCopy          = [2]string{"引用", "Quote"}
	quoteReplyActionCopy     = [2]string{"回复", "Reply"}
	quoteCommentPlaceholder  = [2]string{"写评论…", "Write a comment…"}
	quoteCommentInputLabel   = [2]string{"评论内容", "Comment"}
	quoteCommentAddCopy      = [2]string{"加入", "Add"}
	quoteSourceReplyJump     = [2]string{"来自回复 · 点击跳回原段", "From reply · Click to jump"}
	quoteSourceReply         = [2]string{"来自回复", "From reply"}
	quoteMultiHeaderFmt      = [2]string{"%d 条评论 · 会和下面的话一起发出", "%d comments · will be sent with your message"}
	quoteClearAllCopy        = [2]string{"清空", "Clear"}
	quoteClearAllLabel       = [2]string{"清空全部引用", "Clear all quotes"}
	quoteExpandTrayLabel     = [2]string{"展开评论", "Expand comments"}
	quoteCollapseTrayLabel   = [2]string{"收起评论", "Collapse comments"}
	quoteRemoveLabel         = [2]string{"移除引用", "Remove quote"}
	quoteJumpLabel           = [2]string{"跳回原段", "Jump to passage"}
	quoteTargetMissingToast  = [2]string{"原消息不在当前视图中", "Original passage is not in view"}
	quoteQueuedMultiLabelFmt = [2]string{"%d 条评论", "%d comments"}
)

type activeQuoteSelection struct {
	gen    uint64
	rowID  string
	text   string
	anchor myui.Element
}

type quoteJumpHighlight struct {
	gen     uint64
	rowID   string
	quoteID uint64
	terms   []string
}

type transcriptQuoteUI struct {
	selection       *myui.Signal[activeQuoteSelection]
	replying        *myui.Signal[bool]
	nextSelGen      uint64
	highlight       *myui.Signal[quoteJumpHighlight]
	nextHLGen       uint64
	cancelHighlight func()
}

func newTranscriptQuoteUI() transcriptQuoteUI {
	return transcriptQuoteUI{
		selection: myui.NewSignal(activeQuoteSelection{}),
		replying:  myui.NewSignal(false),
		highlight: myui.NewSignalFunc(quoteJumpHighlight{}, func(a, b quoteJumpHighlight) bool {
			return a.gen == b.gen && a.rowID == b.rowID && a.quoteID == b.quoteID && slices.Equal(a.terms, b.terms)
		}),
	}
}

func (a *App) clearQuoteSelection() {
	if a.quote.replying != nil && a.quote.replying.Peek() {
		a.quote.replying.Set(false)
	}
	if a.quote.selection != nil && a.quote.selection.Peek().gen != 0 {
		a.quote.selection.Set(activeQuoteSelection{})
	}
}

func (a *App) clearQuoteHighlight() {
	if a.quote.cancelHighlight != nil {
		a.quote.cancelHighlight()
		a.quote.cancelHighlight = nil
	}
	if a.quote.highlight != nil && a.quote.highlight.Peek().gen != 0 {
		a.quote.highlight.Set(quoteJumpHighlight{})
	}
}

func (a *App) resetQuoteUI() {
	a.clearQuoteSelection()
	a.clearQuoteHighlight()
}

// extractSelectedQuoteText flattens a MyGo Selectable selection into clean
// plain text, preserving paragraph breaks between blocks while trimming empty
// edges and removing inline object replacement sentinels.
func extractSelectedQuoteText(parts []myui.SelectedText) string {
	if len(parts) == 0 {
		return ""
	}
	var b strings.Builder
	for _, p := range parts {
		runes := []rune(p.Text)
		from := max(0, min(p.Start, len(runes)))
		to := max(from, min(p.End, len(runes)))
		seg := strings.TrimSpace(strings.ReplaceAll(string(runes[from:to]), "\uFFFC", ""))
		if seg == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(seg)
	}
	return strings.TrimSpace(b.String())
}

// prepareQuotedMessage formats attached quotes and inline comments as leading
// Markdown blockquote blocks. A per-quote inline comment sits on the line
// immediately beneath its blockquote prefixed with "- " so CommonMark terminates
// the preceding blockquote cleanly (avoiding lazy continuation merging) while
// keeping each comment unambiguously paired with its passage; blank lines
// separate distinct quote items and the final message body.
func prepareQuotedMessage(body string, quotes []quoteItem) string {
	if len(quotes) == 0 {
		return body
	}
	var b strings.Builder
	written := 0
	for _, q := range quotes {
		text := strings.TrimSpace(strings.ReplaceAll(q.text, "\r\n", "\n"))
		if text == "" {
			continue
		}
		if written > 0 {
			b.WriteString("\n\n")
		}
		lines := strings.Split(text, "\n")
		for i, line := range lines {
			if i > 0 {
				b.WriteByte('\n')
			}
			if strings.TrimSpace(line) == "" {
				b.WriteByte('>')
			} else {
				b.WriteString("> ")
				b.WriteString(line)
			}
		}
		if comment := normalizeInlineComment(q.comment); comment != "" {
			b.WriteString("\n- ")
			b.WriteString(comment)
		}
		written++
	}
	if written == 0 {
		return body
	}
	if strings.TrimSpace(body) == "" {
		return b.String()
	}
	b.WriteString("\n\n")
	b.WriteString(body)
	return b.String()
}

func nonEmptyQuotes(quotes []quoteItem) []quoteItem {
	if len(quotes) == 0 {
		return nil
	}
	out := make([]quoteItem, 0, len(quotes))
	for _, q := range quotes {
		if strings.TrimSpace(strings.ReplaceAll(q.text, "\r\n", "\n")) == "" {
			continue
		}
		out = append(out, q)
	}
	return out
}

func hasLeadingQuotePrefix(raw string) bool {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	trimmedLeft := strings.TrimLeft(normalized, "\n")
	return strings.HasPrefix(trimmedLeft, "> ")
}

func cutQuoteContinuation(line string) (string, bool) {
	if after, ok := strings.CutPrefix(line, "> "); ok {
		return after, true
	}
	if line == ">" {
		return "", true
	}
	return "", false
}

// prepareQuotedSend serializes attached quotes into the wire message and chains
// opts.OnStarted (preserving any existing attachment callback) so the session
// remembers exact quote metadata and distinguishes manual "> " plain messages
// from chip-sent quotes.
func (a *App) prepareQuotedSend(body string, quotes []quoteItem, opts client.SendOptions) (string, client.SendOptions) {
	wire := prepareQuotedMessage(body, quotes)
	validQuotes := nonEmptyQuotes(quotes)
	manualPlain := len(validQuotes) == 0 && hasLeadingQuotePrefix(strings.TrimSpace(wire))
	if len(validQuotes) == 0 && !manualPlain {
		return wire, opts
	}
	recordedBody := body
	if strings.TrimSpace(recordedBody) == "" {
		recordedBody = ""
	}
	recordedQuotes := slices.Clone(validQuotes)
	prevOnStarted := opts.OnStarted
	opts.OnStarted = func(key client.SessionKey, turn string) {
		if prevOnStarted != nil {
			prevOnStarted(key, turn)
		}
		a.postUI(func() {
			a.compose.rememberSentQuotes(key, turn, wire, recordedBody, recordedQuotes, manualPlain)
		})
	}
	return wire, opts
}

func (a *App) rememberQuotedTurn(key client.SessionKey, turnID, wire, body string, quotes []quoteItem) {
	validQuotes := nonEmptyQuotes(quotes)
	manualPlain := len(validQuotes) == 0 && hasLeadingQuotePrefix(strings.TrimSpace(wire))
	if len(validQuotes) == 0 && !manualPlain {
		return
	}
	recordedBody := body
	if strings.TrimSpace(recordedBody) == "" {
		recordedBody = ""
	}
	a.compose.rememberSentQuotes(key, turnID, wire, recordedBody, validQuotes, manualPlain)
}

type parsedUserQuote struct {
	text    string
	comment string
}

// parseUserQuotedMessage splits leading Markdown blockquote blocks (each with
// an optional single-line "- " inline comment on the immediately following line)
// from the user's message body so historical user bubbles render quoted passages
// and per-passage comments distinctly. Non-matching Markdown such as ">100",
// lazy continuation lines, or multi-line bullet lists returns (nil, raw).
func parseUserQuotedMessage(raw string) ([]parsedUserQuote, string) {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	trimmedLeft := strings.TrimLeft(normalized, "\n")
	if !strings.HasPrefix(trimmedLeft, "> ") {
		return nil, raw
	}
	lines := strings.Split(trimmedLeft, "\n")
	var quotes []parsedUserQuote
	i := 0
	for i < len(lines) {
		if !strings.HasPrefix(lines[i], "> ") {
			break
		}
		var qLines []string
		for i < len(lines) {
			content, ok := cutQuoteContinuation(lines[i])
			if !ok {
				break
			}
			qLines = append(qLines, content)
			i++
		}
		joined := strings.TrimSpace(strings.Join(qLines, "\n"))
		if joined == "" {
			return nil, raw
		}
		comment := ""
		if i < len(lines) && strings.TrimSpace(lines[i]) != "" {
			after, ok := strings.CutPrefix(lines[i], "- ")
			if !ok {
				return nil, raw
			}
			comment = strings.TrimSpace(after)
			if comment == "" {
				return nil, raw
			}
			i++
			// An inline comment must be a single line followed by EOF or a blank line.
			if i < len(lines) && strings.TrimSpace(lines[i]) != "" {
				return nil, raw
			}
		}
		quotes = append(quotes, parsedUserQuote{text: joined, comment: comment})
		// Consume blank separator lines between quote blocks or before body.
		for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
			i++
		}
	}
	if len(quotes) == 0 {
		return nil, raw
	}
	body := strings.Join(lines[i:], "\n")
	return quotes, body
}

// restoreParsedQuoteItems converts parsed quotes into composer quote items and
// scans preceding assistant rows (nearest first) with whitespace-normalized
// plain text matching to recover sourceRow when in-memory turn metadata is absent.
func restoreParsedQuoteItems(rows []*transcriptRow, beforeIdx int, parsed []parsedUserQuote) []quoteItem {
	if len(parsed) == 0 {
		return nil
	}
	if beforeIdx > len(rows) {
		beforeIdx = len(rows)
	}
	var plainCache []string
	var plainReady []bool
	if beforeIdx > 0 {
		plainCache = make([]string, beforeIdx)
		plainReady = make([]bool, beforeIdx)
	}
	findSource := func(quoteText string) string {
		needle := normalizeQuoteMatchText(quoteText)
		if needle == "" || beforeIdx <= 0 {
			return ""
		}
		for i := beforeIdx - 1; i >= 0; i-- {
			r := rows[i]
			if r == nil || r.kind != client.ItemAssistantMessage || r.id == "" {
				continue
			}
			if !plainReady[i] {
				plainReady[i] = true
				if raw := r.text.Peek(); strings.TrimSpace(raw) != "" {
					streaming := r.done != nil && !r.done.Peek()
					plainCache[i] = normalizeQuoteMatchText(markdownPlainText(raw, streaming))
				}
			}
			if plainCache[i] != "" && strings.Contains(plainCache[i], needle) {
				return r.id
			}
		}
		return ""
	}
	items := make([]quoteItem, 0, len(parsed))
	for _, pq := range parsed {
		items = append(items, quoteItem{
			kind:      quoteReply,
			text:      pq.text,
			comment:   pq.comment,
			sourceRow: findSource(pq.text),
		})
	}
	return items
}

func quoteHighlightTerms(text string) []string {
	var terms []string
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(line)
		if t != "" {
			terms = append(terms, t)
		}
	}
	return terms
}

func (a *App) addReplyQuote(rowID, text string, focusComposer bool) {
	a.addReplyQuoteItem(rowID, text, "", focusComposer)
}

func (a *App) addReplyComment(rowID, text, comment string, focusComposer bool) {
	comment = normalizeInlineComment(comment)
	if comment == "" {
		return
	}
	a.addReplyQuoteItem(rowID, text, comment, focusComposer)
}

func (a *App) addReplyQuoteItem(rowID, text, comment string, focusComposer bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if a.activeSessionProjectRemovedPeek() {
		return
	}
	a.compose.addQuote(quoteItem{
		kind:      quoteReply,
		text:      text,
		comment:   normalizeInlineComment(comment),
		sourceRow: rowID,
	})
	if focusComposer && a.composerEl != nil && a.composerEl.Valid() {
		a.composerEl.Focus()
	}
}

func (a *App) jumpToQuote(q quoteItem) {
	if q.sourceRow == "" || a.listEl == nil || !a.listEl.Valid() {
		a.notifyToast(quoteTargetMissingToast[a.lang.Peek()], "info")
		return
	}
	a.clearFoldTail()
	myui.Flush()
	targetIdx := -1
	for i, r := range myui.Untrack(a.displayRows) {
		if r != nil && r.id == q.sourceRow {
			targetIdx = i
			break
		}
	}
	if targetIdx < 0 {
		a.notifyToast(quoteTargetMissingToast[a.lang.Peek()], "info")
		return
	}
	a.listEl.ScrollTo(targetIdx, s.Center)
	a.triggerQuoteHighlight(q.sourceRow, q.id, q.text)
}

func (a *App) triggerQuoteHighlight(rowID string, quoteID uint64, text string) {
	if a.quote.cancelHighlight != nil {
		a.quote.cancelHighlight()
		a.quote.cancelHighlight = nil
	}
	a.quote.nextHLGen++
	gen := a.quote.nextHLGen
	a.quote.highlight.Set(quoteJumpHighlight{
		gen:     gen,
		rowID:   rowID,
		quoteID: quoteID,
		terms:   quoteHighlightTerms(text),
	})
	if a.ctx != nil {
		a.quote.cancelHighlight = a.ctx.After(quoteJumpHighlightDuration, func() {
			a.quote.cancelHighlight = nil
			if a.quote.highlight.Peek().gen == gen {
				a.quote.highlight.Set(quoteJumpHighlight{})
			}
		})
	}
}

func (a *App) attachQuoteHighlight(el myui.Element, rowID string) {
	el.HighlightText(&myui.TextHighlight{
		Terms: func() []string {
			if a.quote.replying.Get() {
				if sel := a.quote.selection.Get(); sel.gen != 0 && sel.rowID == rowID {
					return quoteHighlightTerms(sel.text)
				}
			}
			hl := a.quote.highlight.Get()
			if hl.gen == 0 || hl.rowID != rowID {
				return nil
			}
			return hl.terms
		},
		Color: colFindCurrentBg,
	})
}

type quoteSelectionSnap struct {
	selecting bool
	key       string
	text      string
	anchor    myui.Element
}

func (a *App) attachQuoteSelection(mdEl myui.Element, rowID string) {
	watchReady := false
	myui.Watch(func() quoteSelectionSnap {
		selecting := mdEl.Selecting()
		parts := mdEl.SelectedTexts()
		if len(parts) == 0 {
			return quoteSelectionSnap{selecting: selecting}
		}
		text := extractSelectedQuoteText(parts)
		if text == "" {
			return quoteSelectionSnap{selecting: selecting}
		}
		first := parts[0]
		last := parts[len(parts)-1]
		key := fmt.Sprintf("%s:%d:%d:%d:%d:%d", rowID, first.Element.ID(), first.Start, last.Element.ID(), last.End, len(text))
		return quoteSelectionSnap{
			selecting: selecting,
			key:       key,
			text:      text,
			anchor:    first.Element,
		}
	}, func(cur, prev quoteSelectionSnap) {
		if !watchReady {
			watchReady = true
			return
		}
		if a.activeSessionProjectRemovedPeek() {
			a.clearQuoteSelection()
			return
		}
		if cur.selecting || cur.text == "" {
			if a.quote.selection.Peek().rowID == rowID {
				a.clearQuoteSelection()
			}
			return
		}
		if cur.key != prev.key || prev.selecting {
			a.quote.nextSelGen++
			a.quote.replying.Set(false)
			a.quote.selection.Set(activeQuoteSelection{
				gen:    a.quote.nextSelGen,
				rowID:  rowID,
				text:   cur.text,
				anchor: cur.anchor,
			})
		}
	})
	myui.OnCleanup(func() {
		if a.quote.selection != nil && a.quote.selection.Peek().rowID == rowID {
			a.clearQuoteSelection()
		}
	})
}

func (a *App) quoteSelectionPopover() {
	myui.DynamicOn(func() activeQuoteSelection {
		if a.activeSessionProjectRemoved() {
			return activeQuoteSelection{}
		}
		return a.quote.selection.Get()
	}, func(sel activeQuoteSelection) {
		if sel.gen == 0 || sel.text == "" || !sel.anchor.Valid() {
			return
		}
		open := myui.NewSignal(true)
		watchReady := false
		myui.Watch(open.Get, func(isOpen, prev bool) {
			if !watchReady {
				watchReady = true
				return
			}
			if prev && !isOpen && a.quote.selection.Peek().gen == sel.gen {
				a.quote.replying.Set(false)
				a.quote.selection.Set(activeQuoteSelection{})
			}
		})
		btnHeight := pickerDimension(30, 38)
		padX := pickerDimension(10, 14)
		myui.PopoverBase(sel.anchor, open, func(panel myui.Element) {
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
			myui.Show(a.quote.replying.Get, func() {
				commentDraft := myui.NewSignal("")
				var composingJustEnded bool
				var cancelComposeGuard func()
				clearComposeGuard := func() {
					if cancelComposeGuard != nil {
						cancelComposeGuard()
						cancelComposeGuard = nil
					}
					composingJustEnded = false
				}
				myui.OnCleanup(clearComposeGuard)

				submitComment := func() {
					text := normalizeInlineComment(commentDraft.Peek())
					if text == "" {
						return
					}
					// Focus the composer before closing the popover so popLayer does not
					// restore focus back to the transcript selection.
					a.addReplyComment(sel.rowID, sel.text, text, true)
					open.Set(false)
				}

				preview := quotePreviewText(sel.text)
				myui.Column().Style(
					s.Dynamic(func() s.Attr {
						winW := ctx.Size().Get().Width
						w := float32(340)
						if winW > 0 {
							w = min(w, max(220, winW-24))
						}
						return s.Width(w)
					}),
					s.Padding(10, 12, 10, 12), s.Gap(8),
				).Children(func() {
					// Quoted passage header with subtle vertical bar (matches inline comment card).
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center),
						s.Gap(8), s.MinWidth(0),
					).Children(func() {
						myui.Box().Style(
							s.Width(2), s.Height(15), s.Radius(1),
							s.Background(colHairlineFirm), s.NoShrink(true),
						)
						myui.Text(preview).Style(
							s.FontSize(12.5), s.TextColor(colTextSecondary),
							s.MaxLines(1), s.MinWidth(0), s.Grow(1),
						)
					})

					// Inline comment field + primary "加入 / Add" button.
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center),
						s.Gap(8), s.MinWidth(0),
					).Children(func() {
						var inp *myui.TextInputElement
						inp = myui.TextInputBase(commentDraft).
							Placeholder(func() string { return quoteCommentPlaceholder[a.lang.Get()] }).
							OnTextKey(func(k myui.TextKey) bool {
								if inp.Composing() {
									return false
								}
								switch k.Key {
								case myui.KeyEnter:
									if k.Mods == 0 {
										submitComment()
										return true
									}
								case myui.KeyEscape:
									if k.Mods == 0 {
										if !composingJustEnded {
											open.Set(false)
										}
										return true
									}
								}
								return false
							})
						inp.Label(func() string { return quoteCommentInputLabel[a.lang.Get()] }).
							AutoFocus().
							Style(
								s.Grow(1), s.MinWidth(0), s.Height(pickerDimension(30, 38)),
								s.Padding(0, 2), s.BorderWidth(0), s.Background(s.Transparent),
								s.FontSize(13.5),
							)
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

						canAdd := func() bool { return normalizeInlineComment(commentDraft.Get()) != "" }
						addBtn := myui.Row().Style(s.Dynamic(func() s.Attr {
							if canAdd() {
								return s.Of(
									s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
									s.Height(pickerDimension(30, 36)), s.Padding(0, 14),
									s.Radius(rheaRadiusControl), s.NoShrink(true),
									s.Background(colPrimaryBg),
									s.Hover(s.Background(colPrimaryHover)),
									s.Pressed(s.Opacity(0.84)),
									s.Cursor(s.CursorPointer),
								)
							}
							return s.Of(
								s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
								s.Height(pickerDimension(30, 36)), s.Padding(0, 14),
								s.Radius(rheaRadiusControl), s.NoShrink(true),
								s.Background(colSurfaceSubtle),
								s.BorderWidth(1), s.BorderColor(colHairline),
								s.Cursor(s.CursorDefault),
							)
						})).Focusable().Role(myui.RoleButton).
							Label(func() string { return quoteCommentAddCopy[a.lang.Get()] }).
							Disabled(func() bool { return !canAdd() }).
							OnClick(submitComment)
						addBtn.Children(func() {
							myui.Text(func() string { return quoteCommentAddCopy[a.lang.Get()] }).Style(
								s.FontSize(12.5), s.FontWeight(s.Medium), s.NoWrap(true),
								s.Dynamic(func() s.Attr {
									if canAdd() {
										return s.TextColor(colPrimaryInk)
									}
									return s.TextColor(colTextTertiary)
								}),
							)
						})
					})
				})
			}, func() {
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2), s.Padding(3),
				).Children(func() {
					actionBtn := func(ic *myui.SVG, label func() string, onClick func()) {
						btn := myui.Row().Style(
							s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
							s.Gap(5), s.Height(btnHeight), s.Padding(0, padX),
							s.Radius(rheaRadiusControl), s.NoShrink(true),
							s.Hover(s.Background(colRowHover)),
							s.Pressed(s.Background(colBarPressed)),
							s.Cursor(s.CursorPointer),
						).Focusable().Role(myui.RoleButton).Label(label).OnClick(onClick)
						btn.Children(func() {
							glyph(ic, 13, colTextSecondary)
							myui.Text(label).Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.NoWrap(true))
						})
					}
					actionBtn(icQuote, func() string { return quoteActionCopy[a.lang.Get()] }, func() {
						// Focus the composer before closing the popover so popLayer does not
						// restore focus back to the transcript selection.
						a.addReplyQuote(sel.rowID, sel.text, true)
						open.Set(false)
					})
					myui.Box().Style(s.Width(1), s.Height(16), s.Background(colHairline), s.Margin(0, 1), s.NoShrink(true))
					actionBtn(icReturn, func() string { return quoteReplyActionCopy[a.lang.Get()] }, func() {
						a.quote.replying.Set(true)
					})
				})
			})
		}, myui.Placement{Side: myui.SideTop, Align: s.Center, Offset: 8})
	})
}

func (a *App) quoteTrayOpen(mode layoutMode) bool {
	switch a.compose.quoteTrayMode.Get() {
	case quoteTrayExpanded:
		return true
	case quoteTrayCollapsed:
		return false
	default:
		return mode != layoutMobile
	}
}

func (a *App) toggleQuoteTray(mode layoutMode) {
	if a.quoteTrayOpenPeek(mode) {
		a.compose.quoteTrayMode.Set(quoteTrayCollapsed)
	} else {
		a.compose.quoteTrayMode.Set(quoteTrayExpanded)
	}
}

func (a *App) quoteTrayOpenPeek(mode layoutMode) bool {
	switch a.compose.quoteTrayMode.Peek() {
	case quoteTrayExpanded:
		return true
	case quoteTrayCollapsed:
		return false
	default:
		return mode != layoutMobile
	}
}

func (a *App) composerQuotesView(mode layoutMode) {
	myui.Dynamic(func() {
		quotes := a.compose.quotes.Get()
		lang := a.lang.Get()
		if len(quotes) == 0 {
			return
		}
		if len(quotes) == 1 {
			q := quotes[0]
			removeBtnSize := pickerDimension(24, 32)
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Gap(6),
				s.Margin(0, 0, 8, 0), s.Padding(6, 6, 6, 8),
				s.Radius(rheaRadiusField), s.Background(colSurfaceSubtle),
				s.BorderWidth(1), s.BorderColor(colHairline),
				s.Enter(s.Y(4), s.Opacity(0)), chatMotion,
			).Children(func() {
				preview := q.preview()
				jumpBtn := myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8),
					s.Grow(1), s.MinWidth(0), s.Padding(2, 4), s.Radius(rheaRadiusControl-2),
					s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
					s.Cursor(s.CursorPointer),
				).Focusable().Role(myui.RoleButton).Label(preview).Tooltip(q.sourceHint(lang)).OnClick(func() {
					a.jumpToQuote(q)
				})
				jumpBtn.Children(func() {
					myui.Box().Style(
						s.Width(2.5), s.MinHeight(28), s.AlignSelf(s.Stretch), s.Radius(1.5), s.NoShrink(true),
						s.Dynamic(func() s.Attr {
							if a.quote.highlight.Get().quoteID == q.id {
								return s.Background(s.Palette.Warning)
							}
							return s.Background(colHairlineFirm)
						}),
					)
					glyph(icQuote, 13, colTextTertiary)
					myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						if q.comment != "" {
							myui.Text(preview).Style(
								s.FontSize(11.5), s.TextColor(colTextSecondary),
								s.MaxLines(1), s.MinWidth(0),
							)
							myui.Text(q.comment).Style(
								s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text),
								s.MaxLines(2), s.MinWidth(0),
							)
						} else {
							myui.Text(preview).Style(
								s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text),
								s.MaxLines(1), s.MinWidth(0),
							)
							myui.Text(q.sourceHint(lang)).Style(
								s.FontSize(11), s.TextColor(colTextTertiary),
								s.MaxLines(1), s.MinWidth(0),
							)
						}
					})
				})
				iconBtn(icClose, quoteRemoveLabel[lang], func() {
					a.compose.removeQuote(q.id)
				}).Style(s.Width(removeBtnSize), s.Height(removeBtnSize), s.Radius(rheaRadiusKeycap))
			})
			return
		}

		// Multi-quote merged tray (2+ quotes/comments).
		expanded := a.quoteTrayOpen(mode)
		btnSize := pickerDimension(24, 32)
		headerText := fmt.Sprintf(quoteMultiHeaderFmt[lang], len(quotes))
		myui.Column().Style(
			s.Width(s.Fill), s.Margin(0, 0, 8, 0),
			s.Radius(rheaRadiusField), s.Overflow(s.Clip),
			s.Background(colSurfaceSubtle),
			s.BorderWidth(1), s.BorderColor(colHairline),
		).Children(func() {
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Width(s.Fill), s.MinHeight(pickerDimension(34, 42)),
				s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(6),
				s.Padding(4, 6, 4, 10),
			).Children(func() {
				toggleLabel := quoteExpandTrayLabel[lang]
				if expanded {
					toggleLabel = quoteCollapseTrayLabel[lang]
				}
				headerBtn := myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
					s.Grow(1), s.MinWidth(0), s.Padding(3, 4), s.Radius(rheaRadiusKeycap),
					s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
					s.Cursor(s.CursorPointer),
				).Focusable().Role(myui.RoleButton).Label(headerText).Tooltip(toggleLabel).OnClick(func() {
					a.toggleQuoteTray(mode)
				})
				headerBtn.Children(func() {
					glyph(icQuote, 13, colTextSecondary)
					myui.Text(headerText).Style(
						s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text),
						s.MaxLines(1), s.MinWidth(0), s.Grow(1),
					)
				})

				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2), s.NoShrink(true)).Children(func() {
					if expanded {
						clearBtn := myui.Row().Style(
							s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
							s.Height(btnSize), s.Padding(0, 7), s.Radius(rheaRadiusKeycap),
							s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
							s.Cursor(s.CursorPointer), s.NoShrink(true),
						).Focusable().Role(myui.RoleButton).Label(quoteClearAllCopy[lang]).Tooltip(quoteClearAllLabel[lang]).OnClick(func() {
							a.compose.clearQuotes()
						})
						clearBtn.Children(func() {
							myui.Text(quoteClearAllCopy[lang]).Style(s.FontSize(11.5), s.TextColor(colTextSecondary), s.NoWrap(true))
						})
						iconBtn(icChevUp, quoteCollapseTrayLabel[lang], func() {
							a.toggleQuoteTray(mode)
						}).Style(s.Width(btnSize), s.Height(btnSize), s.Radius(rheaRadiusKeycap))
					} else {
						iconBtn(icChevDown, quoteExpandTrayLabel[lang], func() {
							a.toggleQuoteTray(mode)
						}).Style(s.Width(btnSize), s.Height(btnSize), s.Radius(rheaRadiusKeycap))
						iconBtn(icClose, quoteClearAllLabel[lang], func() {
							a.compose.clearQuotes()
						}).Style(s.Width(btnSize), s.Height(btnSize), s.Radius(rheaRadiusKeycap))
					}
				})
			})

			if expanded {
				myui.ScrollView().Scrollbars(false).Style(
					s.Width(s.Fill), s.MaxHeight(148),
					s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
				).Children(func() {
					myui.Column().Style(s.Width(s.Fill), s.Padding(4, 6), s.Gap(2)).Children(func() {
						for _, q := range quotes {
							q := q
							preview := q.preview()
							rowHovered := myui.NewSignal(false)
							row := myui.Row().Style(
								s.Direction(s.Horizontal), s.Width(s.Fill), s.MinHeight(pickerDimension(28, 38)),
								s.Align(s.Center), s.Gap(4), s.Padding(2, 2, 2, 4),
								s.Radius(rheaRadiusControl-2),
								s.Hover(s.Background(colRowHover)),
							).OnHover(func(inside bool) { rowHovered.Set(inside) })
							row.Children(func() {
								jumpBtn := myui.Row().Style(
									s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7),
									s.Grow(1), s.MinWidth(0), s.Padding(3, 4), s.Radius(rheaRadiusKeycap),
									s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer),
								).Focusable().Role(myui.RoleButton).Label(preview).Tooltip(quoteJumpLabel[lang]).OnClick(func() {
									a.jumpToQuote(q)
								})
								jumpBtn.Children(func() {
									barMinH := float32(16)
									if q.comment != "" {
										barMinH = 28
									}
									myui.Box().Style(
										s.Width(2.5), s.MinHeight(barMinH), s.AlignSelf(s.Stretch), s.Radius(1.5), s.NoShrink(true),
										s.Dynamic(func() s.Attr {
											if a.quote.highlight.Get().quoteID == q.id {
												return s.Background(s.Palette.Warning)
											}
											return s.Background(colHairlineFirm)
										}),
									)
									if q.comment != "" {
										myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1.5)).Children(func() {
											myui.Text(preview).Style(
												s.FontSize(11.5), s.TextColor(colTextSecondary),
												s.MaxLines(1), s.MinWidth(0),
											)
											myui.Text(q.comment).Style(
												s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text),
												s.MaxLines(2), s.MinWidth(0),
											)
										})
									} else {
										myui.Text(preview).Style(
											s.FontSize(12.5), s.TextColor(s.Palette.Text),
											s.MaxLines(1), s.MinWidth(0), s.Grow(1),
										)
									}
									myui.Show(func() bool {
										return rowHovered.Get() || a.quote.highlight.Get().quoteID == q.id
									}, func() {
										glyph(icExternal, 11.5, colTextTertiary)
									})
								})
								iconBtn(icClose, quoteRemoveLabel[lang], func() {
									a.compose.removeQuote(q.id)
								}).Style(s.Width(pickerDimension(22, 30)), s.Height(pickerDimension(22, 30)), s.Radius(rheaRadiusKeycap))
							})
						}
					})
				})
			}
		})
	})
}

func renderUserQuotedBlocks(quotes []parsedUserQuote, hasBody bool) {
	if len(quotes) == 0 {
		return
	}
	bottomPad := float32(9.5)
	if hasBody {
		bottomPad = 7
	}
	maxLines := 2
	if len(quotes) > 1 {
		maxLines = 1
	}
	myui.Column().Style(
		s.Width(s.Fill), s.MinWidth(0),
		s.Padding(9.5, 14, bottomPad, 14),
		s.Gap(6),
		s.When(hasBody, s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline)),
	).Children(func() {
		for _, q := range quotes {
			preview := quotePreviewText(q.text)
			myui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(3)).Children(func() {
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Width(s.Fill), s.MinWidth(0),
					s.Align(s.Start), s.Gap(7),
				).Children(func() {
					myui.Box().Style(
						s.Width(2.5), s.MinHeight(16), s.AlignSelf(s.Stretch),
						s.Radius(1.5), s.Background(colHairlineFirm), s.NoShrink(true),
					)
					myui.Row().Style(s.Padding(2.5, 0, 0, 0), s.NoShrink(true)).Children(func() {
						glyph(icQuote, 11.5, colTextTertiary)
					})
					myui.Text(preview).Selectable().Style(
						s.FontSize(12.5), s.TextColor(colTextSecondary),
						s.MaxLines(maxLines), s.MinWidth(0), s.Grow(1),
					)
				})
				if q.comment != "" {
					myui.Text(q.comment).Selectable().Style(
						s.FontSize(13), s.TextColor(s.Palette.Text),
						s.Padding(0, 0, 0, 10), s.MinWidth(0),
					)
				}
			})
		}
	})
}
