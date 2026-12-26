package ui

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// quoteKind identifies what kind of source a composer quote chip references.
// Reply quotes, file-line quotes, and diff-line quotes all share the same
// composer chip, merged tray, serialization, and jump-back machinery.
type quoteKind uint8

const (
	quoteReply quoteKind = iota
	quoteFileLines
	quoteDiffLines
)

const (
	maxQuoteSnippetLines = 120
	maxQuoteSnippetBytes = 12 * 1024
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
	diffSide   string // "", "old", or "new" for quoteDiffLines
	truncated  bool
}

func (q quoteItem) isCodeQuote() bool {
	return q.kind == quoteFileLines || q.kind == quoteDiffLines
}

func (q quoteItem) sameTarget(other quoteItem) bool {
	return q.kind == other.kind &&
		q.sourceRow == other.sourceRow &&
		q.sourceFile == other.sourceFile &&
		q.startLine == other.startLine &&
		q.endLine == other.endLine &&
		q.diffSide == other.diffSide &&
		q.text == other.text
}

func (q quoteItem) lineRangeLabel() string {
	if q.startLine <= 0 {
		return ""
	}
	if q.endLine > q.startLine {
		return fmt.Sprintf("%d-%d", q.startLine, q.endLine)
	}
	return fmt.Sprintf("%d", q.startLine)
}

func (q quoteItem) locationLabel() string {
	if q.sourceFile == "" {
		return ""
	}
	if lr := q.lineRangeLabel(); lr != "" {
		return q.sourceFile + ":" + lr
	}
	return q.sourceFile
}

func (q quoteItem) diffBadgeLabel() string {
	if q.kind != quoteDiffLines {
		return ""
	}
	if q.diffSide == "old" || q.diffSide == "new" {
		return "Diff · " + q.diffSide
	}
	return "Diff"
}

func (q quoteItem) preview() string {
	if q.isCodeQuote() {
		return codeQuoteFirstLine(q.text)
	}
	return quotePreviewText(q.text)
}

func (q quoteItem) sourceHint(lang Lang) string {
	switch q.kind {
	case quoteFileLines:
		if q.sourceFile != "" {
			return quoteSourceFileJump[lang]
		}
		return quoteSourceFile[lang]
	case quoteDiffLines:
		if q.sourceFile != "" {
			switch q.diffSide {
			case "old":
				return quoteSourceDiffOldJump[lang]
			case "new":
				return quoteSourceDiffNewJump[lang]
			default:
				return quoteSourceDiffJump[lang]
			}
		}
		return quoteSourceDiff[lang]
	case quoteReply:
		if q.sourceRow != "" {
			return quoteSourceReplyJump[lang]
		}
		return quoteSourceReply[lang]
	default:
		return quoteSourceReply[lang]
	}
}

func isBinarySnippet(raw string) bool {
	return strings.IndexByte(raw, 0) >= 0
}

func truncateCodeSnippet(raw string) (string, bool) {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	normalized = strings.TrimRight(normalized, "\n")
	if normalized == "" {
		return "", false
	}
	truncated := false
	lines := strings.Split(normalized, "\n")
	if len(lines) > maxQuoteSnippetLines {
		lines = lines[:maxQuoteSnippetLines]
		truncated = true
	}
	out := strings.Join(lines, "\n")
	if len(out) > maxQuoteSnippetBytes {
		cut := maxQuoteSnippetBytes
		for cut > 0 && !utf8.RuneStart(out[cut]) {
			cut--
		}
		out = strings.TrimRight(out[:cut], "\n")
		truncated = true
	}
	return out, truncated
}

func codeQuoteFirstLine(raw string) string {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	for _, line := range strings.Split(normalized, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		const maxRunes = 120
		if utf8.RuneCountInString(trimmed) <= maxRunes {
			return trimmed
		}
		runes := []rune(trimmed)
		return strings.TrimSpace(string(runes[:maxRunes])) + "…"
	}
	return ""
}

func codeQuoteMultiLinePreview(raw string, maxLines int) (string, bool) {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	rawLines := strings.Split(normalized, "\n")
	// Skip leading blank lines while keeping relative indentation across shown lines.
	start := 0
	for start < len(rawLines) && strings.TrimSpace(rawLines[start]) == "" {
		start++
	}
	if start >= len(rawLines) {
		return "", false
	}
	end := len(rawLines)
	for end > start && strings.TrimSpace(rawLines[end-1]) == "" {
		end--
	}
	slice := rawLines[start:end]
	linesClipped := false
	if maxLines > 0 && len(slice) > maxLines {
		slice = slice[:maxLines]
		linesClipped = true
	}
	minIndent := -1
	for _, l := range slice {
		if strings.TrimSpace(l) == "" {
			continue
		}
		n := 0
		for n < len(l) && (l[n] == ' ' || l[n] == '\t') {
			n++
		}
		if minIndent < 0 || n < minIndent {
			minIndent = n
		}
	}
	if minIndent < 0 {
		minIndent = 0
	}
	out := make([]string, len(slice))
	lineTruncated := false
	for i, l := range slice {
		if len(l) >= minIndent {
			l = l[minIndent:]
		}
		l = strings.ReplaceAll(l, "\t", "  ")
		const maxLineRunes = 120
		if maxLines > 0 && utf8.RuneCountInString(l) > maxLineRunes {
			l = strings.TrimRight(string([]rune(l)[:maxLineRunes]), " ") + "…"
			lineTruncated = true
		}
		out[i] = l
	}
	res := strings.Join(out, "\n")
	if linesClipped {
		res += "\n…"
	}
	return res, linesClipped || lineTruncated
}

func normalizeQuoteMatchText(raw string) string {
	fields := strings.Fields(strings.ReplaceAll(raw, "\uFFFC", " "))
	if len(fields) == 0 {
		return ""
	}
	return strings.Join(fields, " ")
}

const quotePreviewMaxRunes = 160

func isQuotePreviewTruncated(raw string) bool {
	joined := normalizeQuoteMatchText(raw)
	return utf8.RuneCountInString(joined) > quotePreviewMaxRunes
}

func quotePreviewText(raw string) string {
	joined := normalizeQuoteMatchText(raw)
	if joined == "" {
		return ""
	}
	if utf8.RuneCountInString(joined) <= quotePreviewMaxRunes {
		return joined
	}
	runes := []rune(joined)
	return strings.TrimSpace(string(runes[:quotePreviewMaxRunes])) + "…"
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
	quoteActionCopy                = [2]string{"引用", "Quote"}
	quoteReplyActionCopy           = [2]string{"回复", "Reply"}
	quoteCommentActionCopy         = [2]string{"评论", "Comment"}
	quoteCommentPlaceholder        = [2]string{"写评论…", "Write a comment…"}
	quoteCommentInputLabel         = [2]string{"评论内容", "Comment"}
	quoteCommentAddCopy            = [2]string{"加入", "Add"}
	quoteSourceReplyJump           = [2]string{"来自回复 · 点击跳回原段", "From reply · Click to jump"}
	quoteSourceReply               = [2]string{"来自回复", "From reply"}
	quoteSourceFileJump            = [2]string{"来自文件 · 点击跳转", "From file · Click to jump"}
	quoteSourceFile                = [2]string{"来自文件", "From file"}
	quoteSourceDiffJump            = [2]string{"来自 Diff · 点击跳转", "From Diff · Click to jump"}
	quoteSourceDiffOldJump         = [2]string{"来自 Diff (old) · 点击跳转", "From Diff (old) · Click to jump"}
	quoteSourceDiffNewJump         = [2]string{"来自 Diff (new) · 点击跳转", "From Diff (new) · Click to jump"}
	quoteSourceDiff                = [2]string{"来自 Diff", "From Diff"}
	quoteMultiCommentsHeaderFmt    = [2]string{"%d 条评论 · 会和下面的话一起发出", "%d comments · will be sent with your message"}
	quoteMultiQuotesHeaderFmt      = [2]string{"%d 条引用 · 会和下面的话一起发出", "%d quotes · will be sent with your message"}
	quoteMultiHeaderSuffix         = [2]string{" · 会和下面的话一起发出", " · will be sent with your message"}
	quoteClearAllCopy              = [2]string{"清空", "Clear"}
	quoteClearAllLabel             = [2]string{"清空全部引用", "Clear all quotes"}
	quoteExpandQuotesTrayLabel     = [2]string{"展开引用", "Expand quotes"}
	quoteCollapseQuotesTrayLabel   = [2]string{"收起引用", "Collapse quotes"}
	quoteExpandCommentsTrayLabel   = [2]string{"展开评论", "Expand comments"}
	quoteCollapseCommentsTrayLabel = [2]string{"收起评论", "Collapse comments"}
	quoteExpandMixedTrayLabel      = [2]string{"展开引用与评论", "Expand quotes & comments"}
	quoteCollapseMixedTrayLabel    = [2]string{"收起引用与评论", "Collapse quotes & comments"}
	quoteEditCommentLabel          = [2]string{"编辑评论", "Edit comment"}
	quoteSaveCopy                  = [2]string{"保存", "Save"}
	quoteCancelCopy                = [2]string{"取消", "Cancel"}
	quoteExpandTextCopy            = [2]string{"展开", "Expand"}
	quoteCollapseTextCopy          = [2]string{"收起", "Collapse"}
	quoteRemoveLabel               = [2]string{"移除引用", "Remove quote"}
	quoteJumpLabel                 = [2]string{"跳回原段", "Jump to passage"}
	quoteJumpFileLabel             = [2]string{"跳转到文件", "Jump to file"}
	quoteTargetMissingToast        = [2]string{"原消息不在当前视图中", "Original passage is not in view"}
	quoteFileTargetMissingToast    = [2]string{"无法打开对应文件", "Couldn't open source file"}
	quoteBinaryFileToast           = [2]string{"二进制文件不支持引用代码行", "Binary files cannot be quoted"}
	quoteSnippetTruncatedToastFmt  = [2]string{"选中片段过长，已截取前 %d 行 / 12 KB", "Selection truncated to %d lines / 12 KB"}
	quoteCommentUpdatedToast       = [2]string{"已更新该引用的评论", "Updated comment on existing quote"}
	quoteQueuedCommentsLabelFmt    = [2]string{"%d 条评论", "%d comments"}
	quoteQueuedQuotesLabelFmt      = [2]string{"%d 条引用", "%d quotes"}

	fileQuoteLinesFmt        = [2]string{"在对话中引用第 %d–%d 行", "Quote lines %d–%d in chat"}
	fileQuoteSingleLineFmt   = [2]string{"在对话中引用第 %d 行", "Quote line %d in chat"}
	fileQuoteSelectionCopy   = [2]string{"引用选中的内容", "Quote selection"}
	fileQuoteNotePlaceholder = [2]string{"写备注…", "Write a note…"}
	fileQuoteNoteInputLabel  = [2]string{"备注内容", "Note"}
	diffQuoteDirectTipCopy   = [2]string{"在对话中引用选中的行", "Quote selected lines in chat"}
)

func classifyQuotes(quotes []quoteItem) (plain, commented int) {
	for _, q := range quotes {
		if normalizeInlineComment(q.comment) != "" {
			commented++
		} else {
			plain++
		}
	}
	return plain, commented
}

func quoteMixedCountSummary(plain, commented int, lang Lang) string {
	if lang == LangEN {
		qWord := "quotes"
		if plain == 1 {
			qWord = "quote"
		}
		cWord := "comments"
		if commented == 1 {
			cWord = "comment"
		}
		return fmt.Sprintf("%d %s, %d %s", plain, qWord, commented, cWord)
	}
	return fmt.Sprintf("%d 条引用、%d 条评论", plain, commented)
}

func quoteMultiHeaderText(quotes []quoteItem, lang Lang) string {
	plain, commented := classifyQuotes(quotes)
	switch {
	case commented == 0:
		return fmt.Sprintf(quoteMultiQuotesHeaderFmt[lang], plain)
	case plain == 0:
		return fmt.Sprintf(quoteMultiCommentsHeaderFmt[lang], commented)
	default:
		return quoteMixedCountSummary(plain, commented, lang) + quoteMultiHeaderSuffix[lang]
	}
}

func quoteTrayToggleLabel(quotes []quoteItem, expanded bool, lang Lang) string {
	plain, commented := classifyQuotes(quotes)
	switch {
	case commented == 0:
		if expanded {
			return quoteCollapseQuotesTrayLabel[lang]
		}
		return quoteExpandQuotesTrayLabel[lang]
	case plain == 0:
		if expanded {
			return quoteCollapseCommentsTrayLabel[lang]
		}
		return quoteExpandCommentsTrayLabel[lang]
	default:
		if expanded {
			return quoteCollapseMixedTrayLabel[lang]
		}
		return quoteExpandMixedTrayLabel[lang]
	}
}

func quoteQueuedMultiText(quotes []quoteItem, lang Lang) string {
	plain, commented := classifyQuotes(quotes)
	switch {
	case commented == 0:
		return fmt.Sprintf(quoteQueuedQuotesLabelFmt[lang], plain)
	case plain == 0:
		return fmt.Sprintf(quoteQueuedCommentsLabelFmt[lang], commented)
	default:
		return quoteMixedCountSummary(plain, commented, lang)
	}
}

type activeQuoteSelection struct {
	gen      uint64
	rowID    string
	text     string
	anchor   myui.Element
	sourceEl myui.Element // underlying focusable text element of the selection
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

func formatCodeQuoteHeader(q quoteItem) string {
	loc := q.locationLabel()
	if loc == "" {
		return ""
	}
	header := "`" + loc + "`"
	if q.kind == quoteDiffLines && (q.diffSide == "old" || q.diffSide == "new") {
		header += " (" + q.diffSide + ")"
	}
	return header
}

func parseCodeQuoteHeader(header string) (sourceFile string, startLine, endLine int, diffSide string, ok bool) {
	trimmed := strings.TrimSpace(header)
	if after, found := strings.CutSuffix(trimmed, " (old)"); found {
		diffSide = "old"
		trimmed = after
	} else if after, found := strings.CutSuffix(trimmed, " (new)"); found {
		diffSide = "new"
		trimmed = after
	}
	if len(trimmed) < 4 || trimmed[0] != '`' || trimmed[len(trimmed)-1] != '`' {
		return "", 0, 0, "", false
	}
	inner := trimmed[1 : len(trimmed)-1]
	if strings.ContainsAny(inner, "`\r\n\x00") {
		return "", 0, 0, "", false
	}
	colon := strings.LastIndexByte(inner, ':')
	if colon <= 0 || colon >= len(inner)-1 {
		return "", 0, 0, "", false
	}
	filePart := inner[:colon]
	linePart := inner[colon+1:]
	if filePart == "." || filePart == ".." || strings.HasPrefix(filePart, "../") || strings.Contains(filePart, "/../") {
		return "", 0, 0, "", false
	}
	if loStr, hiStr, hasDash := strings.Cut(linePart, "-"); hasDash {
		lo, err1 := strconv.Atoi(loStr)
		hi, err2 := strconv.Atoi(hiStr)
		if err1 != nil || err2 != nil || lo <= 0 || hi < lo {
			return "", 0, 0, "", false
		}
		return filePart, lo, hi, diffSide, true
	}
	n, err := strconv.Atoi(linePart)
	if err != nil || n <= 0 {
		return "", 0, 0, "", false
	}
	return filePart, n, n, diffSide, true
}

// prepareQuotedMessage formats attached quotes and inline comments as leading
// Markdown blockquote blocks. Code quotes open with a backtick-wrapped
// `path:start-end` (and optional diff side) header line followed by the exact
// indented snippet lines. A per-quote inline comment sits on the line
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
		normalized := strings.ReplaceAll(q.text, "\r\n", "\n")
		normalized = strings.ReplaceAll(normalized, "\r", "\n")
		if q.isCodeQuote() && q.sourceFile != "" && q.startLine > 0 {
			snippet := strings.TrimRight(normalized, "\n")
			if strings.TrimSpace(snippet) == "" {
				continue
			}
			if written > 0 {
				b.WriteString("\n\n")
			}
			b.WriteString("> ")
			b.WriteString(formatCodeQuoteHeader(q))
			for _, line := range strings.Split(snippet, "\n") {
				b.WriteByte('\n')
				if line == "" {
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
			continue
		}
		text := strings.TrimSpace(normalized)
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
	kind       quoteKind
	text       string
	comment    string
	sourceFile string
	startLine  int
	endLine    int
	diffSide   string
}

func (pq parsedUserQuote) isCodeQuote() bool {
	return pq.kind == quoteFileLines || pq.kind == quoteDiffLines
}

func (pq parsedUserQuote) locationLabel() string {
	if pq.sourceFile == "" {
		return ""
	}
	if pq.startLine <= 0 {
		return pq.sourceFile
	}
	if pq.endLine > pq.startLine {
		return fmt.Sprintf("%s:%d-%d", pq.sourceFile, pq.startLine, pq.endLine)
	}
	return fmt.Sprintf("%s:%d", pq.sourceFile, pq.startLine)
}

// parseUserQuotedMessage splits leading Markdown blockquote blocks (each with
// an optional single-line "- " inline comment on the immediately following line)
// from the user's message body so historical user bubbles render quoted passages,
// file/diff code quotes, and per-passage comments distinctly. Non-matching
// Markdown such as ">100", lazy continuation lines, or multi-line bullet lists
// returns (nil, raw).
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
		var pq parsedUserQuote
		if len(qLines) >= 2 {
			if file, start, end, side, ok := parseCodeQuoteHeader(qLines[0]); ok {
				code := strings.Join(qLines[1:], "\n")
				if strings.TrimSpace(code) == "" {
					return nil, raw
				}
				kind := quoteFileLines
				if side != "" {
					kind = quoteDiffLines
				}
				pq = parsedUserQuote{
					kind:       kind,
					text:       code,
					sourceFile: file,
					startLine:  start,
					endLine:    end,
					diffSide:   side,
				}
			}
		}
		if pq.text == "" {
			joined := strings.TrimSpace(strings.Join(qLines, "\n"))
			if joined == "" {
				return nil, raw
			}
			pq = parsedUserQuote{kind: quoteReply, text: joined}
		}
		if i < len(lines) && strings.TrimSpace(lines[i]) != "" {
			after, ok := strings.CutPrefix(lines[i], "- ")
			if !ok {
				return nil, raw
			}
			comment := strings.TrimSpace(after)
			if comment == "" {
				return nil, raw
			}
			pq.comment = comment
			i++
			// An inline comment must be a single line followed by EOF or a blank line.
			if i < len(lines) && strings.TrimSpace(lines[i]) != "" {
				return nil, raw
			}
		}
		quotes = append(quotes, pq)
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
// plain text matching to recover sourceRow for reply quotes when in-memory turn
// metadata is absent.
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
		if pq.isCodeQuote() {
			items = append(items, quoteItem{
				kind:       pq.kind,
				text:       pq.text,
				comment:    pq.comment,
				sourceFile: pq.sourceFile,
				startLine:  pq.startLine,
				endLine:    pq.endLine,
				diffSide:   pq.diffSide,
			})
			continue
		}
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
	_, replaced := a.compose.addQuote(quoteItem{
		kind:      quoteReply,
		text:      text,
		comment:   normalizeInlineComment(comment),
		sourceRow: rowID,
	})
	if replaced {
		if len(a.compose.quotes.Peek()) >= 2 {
			a.compose.quoteTrayMode.Set(quoteTrayExpanded)
		}
		a.notifyToast(quoteCommentUpdatedToast[a.lang.Peek()], "info")
	}
	if focusComposer && a.composerEl != nil && a.composerEl.Valid() {
		a.composerEl.Focus()
	}
}

func (a *App) isMobileViewport() bool {
	if a == nil || a.ctx == nil {
		return false
	}
	return classifyWidth(a.ctx.Size().Get().Width) == layoutMobile
}

func (a *App) isMobileViewportPeek() bool {
	if a == nil || a.ctx == nil {
		return false
	}
	return classifyWidth(a.ctx.Size().Peek().Width) == layoutMobile
}

func (a *App) addCodeQuoteItem(item quoteItem, focusComposer bool) bool {
	target := a.focusedConversationPeek()
	if target == nil || target.activeSessionProjectRemovedPeek() {
		return false
	}
	lang := target.lang.Peek()
	if isBinarySnippet(item.text) {
		target.notifyToast(quoteBinaryFileToast[lang], "warning")
		return false
	}
	snippet, trunc := truncateCodeSnippet(item.text)
	if strings.TrimSpace(snippet) == "" {
		return false
	}
	item.text = snippet
	item.truncated = item.truncated || trunc
	item.comment = normalizeInlineComment(item.comment)
	if item.startLine > 0 && item.endLine < item.startLine {
		item.endLine = item.startLine
	}
	_, replaced := target.compose.addQuote(item)
	if replaced {
		if len(target.compose.quotes.Peek()) >= 2 {
			target.compose.quoteTrayMode.Set(quoteTrayExpanded)
		}
		target.notifyToast(quoteCommentUpdatedToast[lang], "info")
	}
	if item.truncated {
		target.notifyToast(fmt.Sprintf(quoteSnippetTruncatedToastFmt[lang], maxQuoteSnippetLines), "info")
	}
	if focusComposer && target.composerEl != nil && target.composerEl.Valid() {
		target.composerEl.Focus()
	}
	return true
}

func (a *App) focusComposerAfterPanelQuote() {
	shell := a.shellApp()
	wasExpanded := shell.inspectorExpanded.Peek()
	if wasExpanded {
		shell.inspectorExpanded.Set(false)
	}
	shell.mobileInspector.Set(false)
	focus := func() {
		if target := shell.focusedConversationPeek(); target != nil && target.composerEl != nil && target.composerEl.Valid() {
			target.composerEl.Focus()
		}
	}
	if wasExpanded {
		myui.Flush()
	}
	focus()
	if shell.ctx != nil {
		shell.ctx.After(0, focus)
	}
}

func (a *App) jumpToQuote(q quoteItem) {
	if q.isCodeQuote() {
		if a.isMobileViewportPeek() {
			return
		}
		if q.sourceFile != "" {
			if a.openWorkspaceFileRange(q.sourceFile, q.startLine, q.endLine) {
				return
			}
			if a.openBasicDiffFile(q.sourceFile) {
				return
			}
		}
		a.notifyToast(quoteFileTargetMissingToast[a.lang.Peek()], "info")
		return
	}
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

func (a *App) openBasicDiffFile(filePath string) bool {
	shell := a.shellApp()
	if _, ok := shell.client.(repositoryClient); ok || filePath == "" {
		return false
	}
	focused := shell.focusedConversationPeek()
	if focused == nil {
		return false
	}
	found := false
	for _, e := range focused.diffs.Peek() {
		if e != nil && e.file.Path == filePath {
			found = true
			break
		}
	}
	if !found {
		return false
	}
	focused.selectedDif.Set(filePath)
	shell.inspectorTab.Set(0)
	shell.showInspector(classifyWidth(shell.ctx.Size().Peek().Width))
	return true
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
	first     myui.SelectedText
}

// selectionAnchorRect computes an approximate bounding box of the selected runes
// in container's coordinate space so the floating quote/reply popover anchors
// directly to the selected phrase rather than the full-width paragraph block.
// It shapes the paragraph text with the chat theme's matching block style
// (body, code block, Markdown heading, or footnote) and snapshots the rect when
// the selection is committed.
func (a *App) selectionAnchorRect(container myui.Element, part myui.SelectedText) (myui.Rect, bool) {
	colRect := container.LayoutBounds()
	elRect := part.Element.LayoutBounds()
	if colRect.W <= 0 || elRect.W <= 0 || elRect.H <= 0 {
		return myui.Rect{}, false
	}
	baseX := elRect.X - colRect.X
	baseY := elRect.Y - colRect.Y
	if a.ctx == nil || part.Text == "" || part.End <= part.Start {
		return myui.Rect{X: baseX, Y: baseY, W: elRect.W, H: elRect.H}, true
	}

	defTheme := markdown.DefaultTheme(myui.Untrack(a.ctx.Theme))
	fontSize := defTheme.FontSize
	lineHeight := defTheme.LineHeight
	codeSize := defTheme.CodeSize
	codeLineHeight := defTheme.CodeLineHeight
	font := defTheme.Font
	codeFont := defTheme.CodeFont
	headings := defTheme.Headings
	wrapCode := false
	if shell := a.shellApp(); shell != nil {
		wrapCode = shell.mdOpts.WrapCode
		if th := shell.mdOpts.Theme; th != nil {
			if th.FontSize > 0 {
				fontSize = th.FontSize
			}
			if th.LineHeight > 0 {
				lineHeight = th.LineHeight
			}
			if th.CodeSize > 0 {
				codeSize = th.CodeSize
			}
			if th.CodeLineHeight > 0 {
				codeLineHeight = th.CodeLineHeight
			}
			if th.Font != "" {
				font = th.Font
			}
			if th.CodeFont != "" {
				codeFont = th.CodeFont
			}
			for i := range headings {
				if th.Headings[i].Size > 0 {
					headings[i].Size = th.Headings[i].Size
				}
				if th.Headings[i].Weight != 0 {
					headings[i].Weight = th.Headings[i].Weight
				}
			}
		}
	}

	withFont := func(attrs s.Attr) s.Attr {
		if font != "" {
			return s.Of(attrs, s.Font(font))
		}
		return attrs
	}
	lay := a.ctx.ShapeText(part.Text, withFont(s.Of(s.FontSize(fontSize), s.LineHeight(lineHeight))), elRect.W)
	bestErr := math.Inf(1)
	if lay != nil && len(lay.Runes) > 0 {
		bestErr = math.Abs(float64(lay.Height - elRect.H))
	}
	tryStyle := func(attrs s.Attr, width float32) {
		cand := a.ctx.ShapeText(part.Text, attrs, width)
		if cand == nil || len(cand.Runes) == 0 {
			return
		}
		if err := math.Abs(float64(cand.Height - elRect.H)); err+0.25 < bestErr {
			lay = cand
			bestErr = err
		}
	}

	tryCode := func() {
		cf := codeFont
		if cf == "" {
			cf = "monospace"
		}
		codeAttrs := s.Of(s.Font(cf), s.FontSize(fontSize*codeSize), s.LineHeight(codeLineHeight))
		codeW := float32(0)
		if wrapCode {
			codeW = elRect.W
		}
		tryStyle(codeAttrs, codeW)
	}
	hasNewline := strings.Contains(part.Text, "\n")
	if hasNewline {
		tryCode()
	}
	if bestErr > 0.5 {
		for _, h := range headings {
			if h.Size <= 0 {
				continue
			}
			hAttrs := withFont(s.Of(s.FontSize(fontSize*h.Size), s.LineHeight(lineHeight)))
			if h.Weight != 0 {
				hAttrs = s.Of(hAttrs, s.FontWeight(h.Weight))
			}
			tryStyle(hAttrs, elRect.W)
			if bestErr <= 0.5 {
				break
			}
		}
	}
	if bestErr > 0.5 {
		tryStyle(withFont(s.Of(s.FontSize(fontSize*0.875), s.LineHeight(lineHeight))), elRect.W)
		if !hasNewline {
			tryCode()
		}
	}

	if lay == nil || len(lay.Runes) == 0 {
		return myui.Rect{X: baseX, Y: baseY, W: elRect.W, H: elRect.H}, true
	}
	start := max(0, min(part.Start, len(lay.Runes)))
	end := max(start, min(part.End, len(lay.Runes)))
	rects := lay.Selection(start, end)
	if len(rects) == 0 {
		return myui.Rect{X: baseX, Y: baseY, W: elRect.W, H: elRect.H}, true
	}
	r0 := rects[0]
	for _, r := range rects {
		if r.W > 0.5 {
			r0 = r
			break
		}
	}
	lastR := rects[len(rects)-1]
	rx, ry, rw := r0.X, r0.Y, r0.W
	rh := max(r0.H, (lastR.Y+lastR.H)-r0.Y)
	if lay.Height > 0 {
		yScale := elRect.H / lay.Height
		if yScale < 0.95 || yScale > 1.05 {
			ry *= yScale
			rh *= yScale
		}
	}
	rx = min(max(rx, 0), max(elRect.W-1, 0))
	ry = min(max(ry, 0), max(elRect.H-1, 0))
	rw = max(min(rw, elRect.W-rx), 1)
	rh = max(min(rh, elRect.H-ry), 1)
	out := myui.Rect{X: baseX + rx, Y: baseY + ry, W: rw, H: rh}
	if shown := part.Element.Shown(); !shown.Empty() {
		// Element.Shown() returns the visible clip rectangle relative to part.Element's own box.
		visMinX := baseX + shown.X
		visMaxX := baseX + shown.X + shown.W
		left := max(out.X, visMinX)
		right := min(out.X+out.W, visMaxX)
		if right > left {
			out.X = left
			out.W = right - left
		} else {
			out.X = min(max(out.X, visMinX), max(visMaxX-1, visMinX))
			out.W = 1
		}
	}
	return out, true
}

func (a *App) attachQuoteSelection(container, mdEl myui.Element, rowID string) {
	anchorRect := myui.NewSignal(myui.Rect{W: 1, H: 1})
	anchorBox := myui.Box().IgnoreInput(true).AccessHidden(true).Style(
		s.Position(s.Absolute),
		s.Left(func() float32 { return anchorRect.Get().X }),
		s.Top(func() float32 { return anchorRect.Get().Y }),
		s.Width(func() float32 { return anchorRect.Get().W }),
		s.Height(func() float32 { return anchorRect.Get().H }),
	)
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
			first:     first,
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
			anchor := cur.first.Element
			if rect, ok := a.selectionAnchorRect(container, cur.first); ok {
				anchorRect.Set(rect)
				anchor = anchorBox
			}
			a.quote.nextSelGen++
			a.quote.replying.Set(false)
			a.quote.selection.Set(activeQuoteSelection{
				gen:      a.quote.nextSelGen,
				rowID:    rowID,
				text:     cur.text,
				anchor:   anchor,
				sourceEl: cur.first.Element,
			})
		}
	})
	myui.OnCleanup(func() {
		if a.quote.selection != nil && a.quote.selection.Peek().rowID == rowID {
			a.clearQuoteSelection()
		}
	})
}

var quoteReplyBtnCopy = [2]string{"引用回复", "Quote reply"}

// openMessageQuoteReply opens the quote/reply popover for an assistant message
// via keyboard or single-pointer button activation, preferring any active text
// selection within mdEl and falling back to the full message text.
func (a *App) openMessageQuoteReply(rowID, fallbackText string, mdEl, anchor myui.Element) {
	if a.activeSessionProjectRemovedPeek() || !anchor.Valid() {
		return
	}
	text := ""
	sourceEl := anchor
	if mdEl.Valid() {
		if parts := mdEl.SelectedTexts(); len(parts) > 0 {
			text = extractSelectedQuoteText(parts)
			sourceEl = parts[0].Element
		}
	}
	if text == "" {
		text = strings.TrimSpace(fallbackText)
	}
	if text == "" {
		return
	}
	a.quote.nextSelGen++
	a.quote.replying.Set(false)
	a.quote.selection.Set(activeQuoteSelection{
		gen:      a.quote.nextSelGen,
		rowID:    rowID,
		text:     text,
		anchor:   anchor,
		sourceEl: sourceEl,
	})
}

type inlineQuoteCardOpts struct {
	draft       *myui.Signal[string]
	header      func() string
	headerMono  bool
	headerIcon  *myui.SVG
	placeholder func() string
	inputLabel  func() string
	directQuote func()
	onClose     func()
	showClose   bool
	onAdd       func(text string)
	canAct      func() bool
}

// renderInlineQuoteCard renders the shared Rhea inline comment card used by
// reply inline comments, file-panel note popups, and diff line comment popups:
// Row 1 shows the subtle vertical bar + quoted context (+ optional compact actions),
// Row 2 spans a full-width borderless auto-growing multi-line TextAreaBase (1–5 lines),
// and Row 3 right-aligns the primary "加入 / Add" button beneath the input so long notes
// fill the full card width cleanly without leaving empty space above buttons.
func (a *App) renderInlineQuoteCard(opts inlineQuoteCardOpts) {
	ctx := myui.Current()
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

	canAct := func() bool {
		if opts.canAct != nil {
			return opts.canAct()
		}
		return true
	}
	canAdd := func() bool {
		return normalizeInlineComment(opts.draft.Get()) != "" && canAct()
	}
	submitAdd := func() {
		text := normalizeInlineComment(opts.draft.Peek())
		if text == "" || !myui.Untrack(canAct) || opts.onAdd == nil {
			return
		}
		opts.onAdd(text)
	}

	myui.Column().Style(
		s.Width(s.Fill), s.Padding(10, 12, 10, 12), s.Gap(8),
	).Children(func() {
		// Row 1: quoted context header with subtle vertical bar and optional quiet actions.
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center),
			s.Justify(s.SpaceBetween), s.Gap(8), s.MinWidth(0),
		).Children(func() {
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7),
				s.MinWidth(0), s.Grow(1),
			).Children(func() {
				myui.Box().Style(
					s.Width(2), s.Height(15), s.Radius(1),
					s.Background(colHairlineFirm), s.NoShrink(true),
				)
				if opts.headerIcon != nil {
					glyph(opts.headerIcon, 12, colTextTertiary)
				}
				txtStyle := s.Of(
					s.FontSize(12.5), s.TextColor(colTextSecondary),
					s.MaxLines(1), s.MinWidth(0), s.Grow(1),
				)
				if opts.headerMono {
					txtStyle = s.Of(
						s.Font("monospace"), s.FontSize(12), s.TextColor(colTextSecondary),
						s.MaxLines(1), s.MinWidth(0), s.Grow(1),
					)
				}
				myui.Text(opts.header).Tooltip(opts.header).Style(txtStyle)
			})

			if opts.directQuote != nil || (opts.showClose && opts.onClose != nil) {
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2), s.NoShrink(true)).Children(func() {
					if opts.directQuote != nil {
						quoteBtn := myui.Row().Style(
							s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
							s.Gap(4), s.Height(22), s.Padding(0, 6), s.Radius(rheaRadiusKeycap), s.NoShrink(true),
							s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
							s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)),
							s.Cursor(s.CursorPointer),
						).Disabled(func() bool { return !canAct() }).Focusable().Role(myui.RoleButton).
							Label(func() string { return quoteActionCopy[a.lang.Get()] }).
							Tooltip(func() string { return diffQuoteDirectTipCopy[a.lang.Get()] }).
							OnClick(opts.directQuote)
						quoteBtn.Children(func() {
							glyph(icQuote, 11.5, colTextSecondary)
							myui.Text(func() string { return quoteActionCopy[a.lang.Get()] }).Style(
								s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.NoWrap(true),
							)
						})
					}
					if opts.showClose && opts.onClose != nil {
						iconBtn(icClose, func() string { return [2]string{"取消", "Cancel"}[a.lang.Get()] }, opts.onClose).
							Style(s.Width(22), s.Height(22), s.Radius(rheaRadiusKeycap))
					}
				})
			}
		})

		// Row 2: full-width borderless auto-growing multi-line input.
		var inp *myui.TextAreaElement
		inp = myui.TextAreaBase(opts.draft).
			Lines(1, 5).
			Placeholder(opts.placeholder).
			OnTextKey(func(k myui.TextKey) bool {
				if inp.Composing() {
					return false
				}
				switch k.Key {
				case myui.KeyEnter:
					if k.Mods == myui.Shift {
						return false
					}
					if k.Mods == 0 || k.Mods == myui.Cmd || k.Mods == myui.Ctrl {
						submitAdd()
						return true
					}
				case myui.KeyEscape:
					if k.Mods == 0 {
						if !composingJustEnded && opts.onClose != nil {
							opts.onClose()
						}
						return true
					}
				}
				return false
			})
		inp.Label(opts.inputLabel).
			AutoFocus().
			Style(
				s.Width(s.Fill), s.MinWidth(0), s.MinHeight(pickerDimension(26, 34)),
				s.Padding(2, 2), s.BorderWidth(0), s.Background(s.Transparent),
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

		// Row 3: right-aligned primary "加入 / Add" button beneath the input.
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.End),
		).Children(func() {
			addBtn := myui.Row().Style(s.Dynamic(func() s.Attr {
				if canAdd() {
					return s.Of(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
						s.Height(pickerDimension(28, 36)), s.Padding(0, 14),
						s.Radius(rheaRadiusControl), s.NoShrink(true),
						s.Background(colPrimaryBg),
						s.Hover(s.Background(colPrimaryHover)),
						s.Pressed(s.Opacity(0.84)),
						s.Cursor(s.CursorPointer),
					)
				}
				return s.Of(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
					s.Height(pickerDimension(28, 36)), s.Padding(0, 14),
					s.Radius(rheaRadiusControl), s.NoShrink(true),
					s.Background(colSurfaceSubtle),
					s.BorderWidth(1), s.BorderColor(colHairline),
					s.Cursor(s.CursorDefault),
				)
			})).Focusable().Role(myui.RoleButton).
				Label(func() string { return quoteCommentAddCopy[a.lang.Get()] }).
				Disabled(func() bool { return !canAdd() }).
				OnClick(submitAdd)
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
				).Children(func() {
					a.renderInlineQuoteCard(inlineQuoteCardOpts{
						draft:       commentDraft,
						header:      func() string { return preview },
						placeholder: func() string { return quoteCommentPlaceholder[a.lang.Get()] },
						inputLabel:  func() string { return quoteCommentInputLabel[a.lang.Get()] },
						onClose:     func() { open.Set(false) },
						onAdd: func(text string) {
							// Focus the composer before closing the popover so popLayer does not
							// restore focus back to the transcript selection.
							a.addReplyComment(sel.rowID, sel.text, text, true)
							open.Set(false)
						},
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
		}, myui.Placement{Side: myui.SideTop, Align: s.Center, Offset: 6})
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
		a.compose.clearQuoteEdit()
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

func (a *App) finishQuoteInlineEdit(focusComposer bool) {
	a.compose.clearQuoteEdit()
	if focusComposer && a.composerEl != nil && a.composerEl.Valid() {
		a.composerEl.Focus()
	}
}

func (a *App) renderQuoteInlineEditor(q quoteItem, lang Lang) {
	ctx := myui.Current()
	draft := a.compose.editingQuoteDraft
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

	save := func() {
		a.compose.updateQuoteComment(q.id, draft.Peek())
		a.finishQuoteInlineEdit(true)
	}
	cancel := func() {
		a.finishQuoteInlineEdit(true)
	}

	preview := q.preview()
	headerText := preview
	if q.isCodeQuote() && q.locationLabel() != "" {
		headerText = q.locationLabel()
		if preview != "" {
			headerText += " · " + preview
		}
	}
	placeholder := quoteCommentPlaceholder[lang]
	inputLabel := quoteCommentInputLabel[lang]
	if q.isCodeQuote() {
		placeholder = fileQuoteNotePlaceholder[lang]
		inputLabel = fileQuoteNoteInputLabel[lang]
	}

	ctrlH := pickerDimension(28, 36)
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Stretch), s.Gap(8),
		s.Padding(4, 6, 4, 4), s.MinWidth(0),
	).Children(func() {
		myui.Box().Style(
			s.Width(2.5), s.MinHeight(44), s.AlignSelf(s.Stretch), s.Radius(1.5), s.NoShrink(true),
			s.Background(s.Palette.Warning),
		)
		myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(6)).Children(func() {
			if headerText != "" {
				myui.Text(headerText).Style(
					s.FontSize(12), s.TextColor(colTextSecondary),
					s.MaxLines(1), s.MinWidth(0),
				)
			}
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.MinWidth(0),
			).Children(func() {
				var inp *myui.TextInputElement
				inp = myui.TextInputBase(draft).
					Placeholder(placeholder).
					OnTextKey(func(k myui.TextKey) bool {
						if inp.Composing() {
							return false
						}
						switch k.Key {
						case myui.KeyEnter:
							if k.Mods == 0 || k.Mods == myui.Cmd || k.Mods == myui.Ctrl {
								save()
								return true
							}
						case myui.KeyEscape:
							if k.Mods == 0 {
								if !composingJustEnded {
									cancel()
								}
								return true
							}
						}
						return false
					})
				inp.Label(inputLabel).
					Style(
						s.Grow(1), s.MinWidth(0), s.Height(ctrlH),
						s.Padding(0, 10), s.Radius(rheaRadiusControl),
						s.Background(colSurfaceRaised),
						s.BorderWidth(1), s.BorderColor(colHairlineFirm),
						s.Focused(s.BorderColor(colFocusBorder)),
						s.FontSize(12.5), s.TextColor(s.Palette.Text),
					)
				if a.compose.editingQuoteAutoFocus {
					a.compose.editingQuoteAutoFocus = false
					inp.AutoFocus()
				}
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

				saveBtn := myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
					s.Height(ctrlH), s.Padding(0, 12), s.Radius(rheaRadiusControl), s.NoShrink(true),
					s.Background(colPrimaryBg),
					s.Hover(s.Background(colPrimaryHover)),
					s.Pressed(s.Opacity(0.84)),
					s.Cursor(s.CursorPointer),
				).Focusable().Role(myui.RoleButton).Label(quoteSaveCopy[lang]).OnClick(save)
				saveBtn.Children(func() {
					myui.Text(quoteSaveCopy[lang]).Style(
						s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colPrimaryInk), s.NoWrap(true),
					)
				})

				cancelBtn := myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
					s.Height(ctrlH), s.Padding(0, 8), s.Radius(rheaRadiusKeycap), s.NoShrink(true),
					s.Hover(s.Background(colRowHover)),
					s.Pressed(s.Background(colBarPressed)),
					s.Cursor(s.CursorPointer),
				).Focusable().Role(myui.RoleButton).Label(quoteCancelCopy[lang]).OnClick(cancel)
				cancelBtn.Children(func() {
					myui.Text(quoteCancelCopy[lang]).Style(
						s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.NoWrap(true),
					)
				})
			})
		})
	})
}

func (a *App) composerQuotesView(mode layoutMode) {
	myui.Show(func() bool { return len(a.compose.quotes.Get()) > 0 }, func() {
		myui.Column().Style(s.Width(s.Fill), dockRevealMotion()).Children(func() {
			// Single-quote card.
			myui.Show(func() bool { return len(a.compose.quotes.Get()) == 1 }, func() {
				myui.Dynamic(func() {
					ctx := myui.Current()
					noHover := ctx != nil && ctx.Preferences().NoHover
					quotes := a.compose.quotes.Get()
					lang := a.lang.Get()
					editingID := a.compose.editingQuoteID.Get()
					if len(quotes) != 1 {
						return
					}
					q := quotes[0]
					actionBtnSize := pickerDimension(24, 36)
					if editingID == q.id {
						myui.Column().Style(
							s.Width(s.Fill), s.Margin(0, 0, 8, 0), s.Padding(6, 6, 6, 8),
							s.Radius(rheaRadiusField), s.Background(colSurfaceSubtle),
							s.BorderWidth(1), s.BorderColor(colHairline),
						).Children(func() {
							a.renderQuoteInlineEditor(q, lang)
						})
						return
					}
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Gap(4),
						s.Margin(0, 0, 8, 0), s.Padding(6, 6, 6, 8),
						s.Radius(rheaRadiusField), s.Background(colSurfaceSubtle),
						s.BorderWidth(1), s.BorderColor(colHairline),
					).Children(func() {
						preview := q.preview()
						btnLabel := preview
						if q.isCodeQuote() && q.locationLabel() != "" {
							btnLabel = q.locationLabel()
						}
						jumpBtn := myui.Row().Style(
							s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8),
							s.Grow(1), s.MinWidth(0), s.Padding(2, 4), s.Radius(rheaRadiusControl-2),
							s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
							s.Cursor(s.CursorPointer),
						).Focusable().Role(myui.RoleButton).Label(btnLabel).Tooltip(q.sourceHint(lang)).OnClick(func() {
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
							if q.isCodeQuote() {
								myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
									myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.MinWidth(0), s.Width(s.Fill)).Children(func() {
										glyph(icCode, 12.5, colTextSecondary)
										myui.Text(q.locationLabel()).Style(
											s.Font("monospace"), s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text),
											s.MaxLines(1), s.MinWidth(0), s.Shrink(1),
										)
										if badge := q.diffBadgeLabel(); badge != "" {
											myui.Row().Style(
												s.Height(18), s.Padding(0, 5.5), s.Radius(rheaRadiusKeycap),
												s.Align(s.Center), s.Justify(s.Center),
												s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairline),
												s.NoShrink(true),
											).Children(func() {
												myui.Text(badge).Style(s.FontSize(10.5), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.NoWrap(true))
											})
										}
										myui.Text(q.sourceHint(lang)).Style(
											s.FontSize(11), s.TextColor(colTextTertiary),
											s.MaxLines(1), s.MinWidth(0), s.Grow(1),
										)
									})
									if preview != "" {
										myui.Text(preview).Style(
											s.Font("monospace"), s.FontSize(12), s.TextColor(colTextSecondary),
											s.MaxLines(1), s.MinWidth(0),
										)
									}
									if q.comment != "" {
										myui.Text(q.comment).Style(
											s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text),
											s.MaxLines(2), s.MinWidth(0),
										)
									}
								})
							} else {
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
										myui.Text(q.sourceHint(lang)).Style(
											s.FontSize(11), s.TextColor(colTextTertiary),
											s.MaxLines(1), s.MinWidth(0),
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
							}
						})
						myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2), s.NoShrink(true)).Children(func() {
							if noHover {
								tipLabel := quoteJumpLabel[lang]
								if q.isCodeQuote() {
									tipLabel = quoteJumpFileLabel[lang]
								}
								iconBtn(icExternal, tipLabel, func() {
									a.jumpToQuote(q)
								}).Style(s.Width(actionBtnSize), s.Height(actionBtnSize), s.Radius(rheaRadiusKeycap))
							}
							iconBtn(icPencil, quoteEditCommentLabel[lang], func() {
								a.compose.startQuoteEdit(q)
							}).Style(s.Width(actionBtnSize), s.Height(actionBtnSize), s.Radius(rheaRadiusKeycap))
							iconBtn(icClose, quoteRemoveLabel[lang], func() {
								a.compose.removeQuote(q.id)
							}).Style(s.Width(actionBtnSize), s.Height(actionBtnSize), s.Radius(rheaRadiusKeycap))
						})
					})
				})
			})

			// Multi-quote merged tray (2+ quotes/comments). Keep the outer shell and expanded Show
			// wrapper outside Dynamic so adding/editing quotes never replays Enter/Exit.
			myui.Show(func() bool { return len(a.compose.quotes.Get()) > 1 }, func() {
				isExpanded := func() bool { return a.quoteTrayOpen(mode) }
				btnSize := pickerDimension(24, 34)
				rowBtnSize := pickerDimension(22, 36)
				headerTextFn := func() string { return quoteMultiHeaderText(a.compose.quotes.Get(), a.lang.Get()) }
				toggleLabelFn := func() string { return quoteTrayToggleLabel(a.compose.quotes.Get(), isExpanded(), a.lang.Get()) }
				clearAllCopyFn := func() string { return quoteClearAllCopy[a.lang.Get()] }
				clearAllLabelFn := func() string { return quoteClearAllLabel[a.lang.Get()] }

				myui.Column().Style(
					s.Width(s.Fill), s.Margin(0, 0, 8, 0),
					s.Radius(rheaRadiusField), s.Overflow(s.Clip),
					s.Background(colSurfaceSubtle),
					s.BorderWidth(1), s.BorderColor(colHairline),
				).Children(func() {
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Width(s.Fill), s.MinHeight(pickerDimension(34, 44)),
						s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(6),
						s.Padding(4, 6, 4, 10),
					).Children(func() {
						headerBtn := myui.Row().Style(
							s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
							s.Grow(1), s.MinWidth(0), s.Padding(3, 4), s.Radius(rheaRadiusKeycap),
							s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
							s.Cursor(s.CursorPointer),
						).Focusable().Role(myui.RoleButton).Label(headerTextFn).Tooltip(toggleLabelFn).OnClick(func() {
							a.toggleQuoteTray(mode)
						})
						headerBtn.Children(func() {
							glyph(icQuote, 13, colTextSecondary)
							myui.Text(headerTextFn).Style(
								s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text),
								s.MaxLines(1), s.MinWidth(0), s.Grow(1),
							)
						})

						myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2), s.NoShrink(true)).Children(func() {
							myui.Show(isExpanded, func() {
								clearBtn := myui.Row().Style(
									s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
									s.Height(btnSize), s.Padding(0, 7), s.Radius(rheaRadiusKeycap),
									s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
									s.Cursor(s.CursorPointer), s.NoShrink(true),
								).Focusable().Role(myui.RoleButton).Label(clearAllCopyFn).Tooltip(clearAllLabelFn).OnClick(func() {
									a.compose.clearQuotes()
								})
								clearBtn.Children(func() {
									myui.Text(clearAllCopyFn).Style(s.FontSize(11.5), s.TextColor(colTextSecondary), s.NoWrap(true))
								})
							})
							toggleBtn := iconButtonBase(toggleLabelFn, func() {
								a.toggleQuoteTray(mode)
							}).Style(s.Width(btnSize), s.Height(btnSize), s.Radius(rheaRadiusKeycap))
							toggleBtn.Children(func() {
								foldChevronDown(isExpanded, 14, colBarInk)
							})
							myui.Show(func() bool { return !isExpanded() }, func() {
								iconBtn(icClose, clearAllLabelFn, func() {
									a.compose.clearQuotes()
								}).Style(s.Width(btnSize), s.Height(btnSize), s.Radius(rheaRadiusKeycap))
							})
						})
					})

					myui.Show(isExpanded, func() {
						myui.ScrollView().Scrollbars(false).Style(
							s.Width(s.Fill), s.MaxHeight(184),
							s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
							dockRevealMotion(),
						).Children(func() {
							myui.Dynamic(func() {
								ctx := myui.Current()
								noHover := ctx != nil && ctx.Preferences().NoHover
								quotes := a.compose.quotes.Get()
								lang := a.lang.Get()
								editingID := a.compose.editingQuoteID.Get()
								myui.Column().Style(s.Width(s.Fill), s.Padding(4, 6), s.Gap(2)).Children(func() {
									for _, q := range quotes {
										q := q
										if editingID == q.id {
											a.renderQuoteInlineEditor(q, lang)
											continue
										}
										preview := q.preview()
										btnLabel := preview
										tipLabel := quoteJumpLabel[lang]
										if q.isCodeQuote() {
											if loc := q.locationLabel(); loc != "" {
												btnLabel = loc
											}
											tipLabel = quoteJumpFileLabel[lang]
										}
										rowHovered := myui.NewSignal(false)
										row := myui.Row().Style(
											s.Direction(s.Horizontal), s.Width(s.Fill), s.MinHeight(pickerDimension(28, 44)),
											s.Align(s.Center), s.Gap(4), s.Padding(2, 2, 2, 4),
											s.Radius(rheaRadiusControl-2),
											s.Hover(s.Background(colRowHover)),
										).OnHover(func(inside bool) { rowHovered.Set(inside) })
										row.Children(func() {
											jumpBtn := myui.Row().Style(
												s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7),
												s.Grow(1), s.MinWidth(0), s.Padding(3, 4), s.Radius(rheaRadiusKeycap),
												s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer),
											).Focusable().Role(myui.RoleButton).Label(btnLabel).Tooltip(tipLabel).OnClick(func() {
												a.jumpToQuote(q)
											})
											jumpBtn.Children(func() {
												barMinH := float32(16)
												if q.comment != "" || q.isCodeQuote() {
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
												if q.isCodeQuote() {
													myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
														myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5), s.MinWidth(0), s.Width(s.Fill)).Children(func() {
															glyph(icCode, 12, colTextSecondary)
															myui.Text(q.locationLabel()).Style(
																s.Font("monospace"), s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text),
																s.MaxLines(1), s.MinWidth(0), s.Shrink(1),
															)
															if badge := q.diffBadgeLabel(); badge != "" {
																myui.Row().Style(
																	s.Height(17), s.Padding(0, 5), s.Radius(rheaRadiusKeycap),
																	s.Align(s.Center), s.Justify(s.Center),
																	s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairline),
																	s.NoShrink(true),
																).Children(func() {
																	myui.Text(badge).Style(s.FontSize(10), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.NoWrap(true))
																})
															}
														})
														if preview != "" {
															myui.Text(preview).Style(
																s.Font("monospace"), s.FontSize(11.5), s.TextColor(colTextSecondary),
																s.MaxLines(1), s.MinWidth(0),
															)
														}
														if q.comment != "" {
															myui.Text(q.comment).Style(
																s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text),
																s.MaxLines(2), s.MinWidth(0),
															)
														}
													})
												} else if q.comment != "" {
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
											})
											myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2), s.NoShrink(true)).Children(func() {
												myui.Show(func() bool {
													return noHover || rowHovered.Get() || a.quote.highlight.Get().quoteID == q.id
												}, func() {
													iconBtn(icExternal, tipLabel, func() {
														a.jumpToQuote(q)
													}).Style(s.Width(rowBtnSize), s.Height(rowBtnSize), s.Radius(rheaRadiusKeycap))
												})
												iconBtn(icPencil, quoteEditCommentLabel[lang], func() {
													a.compose.startQuoteEdit(q)
												}).Style(s.Width(rowBtnSize), s.Height(rowBtnSize), s.Radius(rheaRadiusKeycap))
												iconBtn(icClose, quoteRemoveLabel[lang], func() {
													a.compose.removeQuote(q.id)
												}).Style(s.Width(rowBtnSize), s.Height(rowBtnSize), s.Radius(rheaRadiusKeycap))
											})
										})
									}
								})
							})
						})
					})
				})
			})
		})
	})
}

func (a *App) jumpToHistoricalQuote(key client.SessionKey, row *transcriptRow, quoteIdx int, q parsedUserQuote) {
	if q.isCodeQuote() {
		a.jumpToQuote(quoteItem{
			kind:       q.kind,
			sourceFile: q.sourceFile,
			startLine:  q.startLine,
			endLine:    q.endLine,
			diffSide:   q.diffSide,
			text:       q.text,
		})
		return
	}
	if rec := a.compose.sentQuotesFor(key, row.turnID, row.text.Peek()); rec != nil && quoteIdx >= 0 && quoteIdx < len(rec.quotes) {
		if cand := rec.quotes[quoteIdx]; !cand.isCodeQuote() && cand.sourceRow != "" && cand.text == q.text {
			a.jumpToQuote(cand)
			return
		}
	}
	rows := a.rows.Peek()
	beforeIdx := len(rows)
	if row.id != "" {
		for i, cur := range rows {
			if cur != nil && cur.id == row.id {
				beforeIdx = i
				break
			}
		}
	}
	restored := restoreParsedQuoteItems(rows, beforeIdx, []parsedUserQuote{q})
	if len(restored) > 0 {
		a.jumpToQuote(restored[0])
		return
	}
	a.jumpToQuote(quoteItem{kind: quoteReply, text: q.text})
}

func (a *App) renderUserQuotedBlocks(key client.SessionKey, row *transcriptRow, quotes []parsedUserQuote, hasBody bool, lang Lang, canJumpCode bool) {
	if len(quotes) == 0 {
		return
	}
	bottomPad := float32(9.5)
	if hasBody {
		bottomPad = 7
	}
	maxLines := 2
	codeMaxLines := 3
	if len(quotes) > 1 {
		maxLines = 1
		codeMaxLines = 2
	}
	actionH := pickerDimension(22, 32)
	myui.Column().Style(
		s.Width(s.Fill), s.MinWidth(0),
		s.Padding(9.5, 14, bottomPad, 14),
		s.Gap(6),
		s.When(hasBody, s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline)),
	).Children(func() {
		for i, q := range quotes {
			i := i
			q := q
			open := row.quoteExpandedSignal(i)
			if q.isCodeQuote() {
				loc := q.locationLabel()
				locDisplay := loc
				if q.diffSide == "old" || q.diffSide == "new" {
					locDisplay += " (" + q.diffSide + ")"
				}
				snippet, clipped := codeQuoteMultiLinePreview(q.text, codeMaxLines)
				fullSnippet, _ := codeQuoteMultiLinePreview(q.text, 0)
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Width(s.Fill), s.MinWidth(0),
					s.Align(s.Start), s.Gap(8),
				).Children(func() {
					myui.Box().Style(
						s.Width(2.5), s.MinHeight(20), s.AlignSelf(s.Stretch),
						s.Radius(1.5), s.Background(colHairlineFirm), s.NoShrink(true),
					)
					myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
						badgeStyle := s.Of(
							s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5),
							s.Height(22), s.Padding(0, 7), s.Radius(rheaRadiusKeycap),
							s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairline),
							s.MaxWidth(s.Fill), s.MinWidth(0), s.AlignSelf(s.Start),
						)
						badge := myui.Row().Style(badgeStyle)
						if canJumpCode && q.sourceFile != "" {
							badge.Style(
								s.Hover(s.Background(colRowHover)),
								s.Pressed(s.Background(colBarPressed)),
								s.Cursor(s.CursorPointer),
							).Focusable().Role(myui.RoleButton).Label(locDisplay).Tooltip(quoteJumpFileLabel[lang]).OnClick(func() {
								a.jumpToHistoricalQuote(key, row, i, q)
							})
						}
						badge.Children(func() {
							glyph(icCode, 11.5, colTextSecondary)
							myui.Text(locDisplay).Style(
								s.Font("monospace"), s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text),
								s.MaxLines(1), s.MinWidth(0), s.Shrink(1),
							)
						})
						if snippet != "" {
							myui.Text(func() string {
								if open.Get() {
									return fullSnippet
								}
								return snippet
							}).Selectable().Style(
								s.Font("monospace"), s.FontSize(12), s.TextColor(colTextSecondary),
								s.MinWidth(0),
							)
						}
						if clipped {
							myui.Row().Style(
								s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.End), s.Gap(6),
							).Children(func() {
								toggleLabel := func() string {
									if open.Get() {
										return quoteCollapseTextCopy[lang]
									}
									return quoteExpandTextCopy[lang]
								}
								toggleBtn := myui.Row().Style(
									s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
									s.Height(actionH), s.Padding(0, 6), s.Radius(rheaRadiusKeycap),
									s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
									s.Cursor(s.CursorPointer), s.NoShrink(true),
								).Focusable().Role(myui.RoleButton).Label(toggleLabel).OnClick(func() {
									open.Set(!open.Peek())
								})
								toggleBtn.Children(func() {
									myui.Text(toggleLabel).Style(
										s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.NoWrap(true),
									)
								})
							})
						}
						if q.comment != "" {
							myui.Text(q.comment).Selectable().Style(
								s.FontSize(13), s.TextColor(s.Palette.Text),
								s.MinWidth(0),
							)
						}
					})
				})
				continue
			}

			charTruncated := isQuotePreviewTruncated(q.text)
			preview := quotePreviewText(q.text)
			fullText := strings.TrimSpace(q.text)
			myui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(3)).Children(func() {
				var cut myui.Reader[bool]
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Width(s.Fill), s.MinWidth(0),
					s.Align(s.Start), s.Gap(7),
				).Children(func() {
					myui.Box().Style(
						s.Width(2.5), s.MinHeight(16), s.AlignSelf(s.Stretch),
						s.Radius(1.5), s.Background(colHairlineFirm), s.NoShrink(true),
					)
					myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
						myui.Row().Style(
							s.Direction(s.Horizontal), s.Width(s.Fill), s.MinWidth(0),
							s.Align(s.Start), s.Gap(6),
						).Children(func() {
							myui.Row().Style(s.Padding(2.5, 0, 0, 0), s.NoShrink(true)).Children(func() {
								glyph(icQuote, 11.5, colTextTertiary)
							})
							txtEl := myui.Text(func() string {
								if open.Get() {
									return fullText
								}
								return preview
							}).Selectable().Style(
								s.FontSize(12.5), s.TextColor(colTextSecondary),
								s.When(func() bool { return !open.Get() }, s.MaxLines(maxLines)),
								s.MinWidth(0), s.Grow(1),
							)
							cut = txtEl.Truncated()
						})
						myui.Row().Style(
							s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.End), s.Gap(4),
						).Children(func() {
							myui.Show(func() bool {
								return charTruncated || (cut != nil && cut.Get()) || open.Get()
							}, func() {
								toggleLabel := func() string {
									if open.Get() {
										return quoteCollapseTextCopy[lang]
									}
									return quoteExpandTextCopy[lang]
								}
								toggleBtn := myui.Row().Style(
									s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
									s.Height(actionH), s.Padding(0, 6), s.Radius(rheaRadiusKeycap),
									s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
									s.Cursor(s.CursorPointer), s.NoShrink(true),
								).Focusable().Role(myui.RoleButton).Label(toggleLabel).OnClick(func() {
									open.Set(!open.Peek())
								})
								toggleBtn.Children(func() {
									myui.Text(toggleLabel).Style(
										s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.NoWrap(true),
									)
								})
							})
							jumpBtn := myui.Row().Style(
								s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
								s.Height(actionH), s.Padding(0, 6), s.Radius(rheaRadiusKeycap),
								s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
								s.Cursor(s.CursorPointer), s.NoShrink(true),
							).Focusable().Role(myui.RoleButton).Label(quoteJumpLabel[lang]).OnClick(func() {
								a.jumpToHistoricalQuote(key, row, i, q)
							})
							jumpBtn.Children(func() {
								myui.Text(quoteJumpLabel[lang]).Style(
									s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.NoWrap(true),
								)
							})
						})
					})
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
