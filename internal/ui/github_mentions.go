package ui

import (
	"context"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

const (
	maxTrackedGitHubRefs     = 64
	maxGitHubTitleRunes      = 160
	maxGitHubPreviewEntries  = 128
	githubPreviewOpenDelay   = 240 * time.Millisecond
	githubPreviewCloseDelay  = 200 * time.Millisecond
	githubPreviewFailBackoff = 60 * time.Second
	githubPreviewCardWidth   = 336
	githubPreviewMaxLabels   = 4
	githubInlineIconSize     = 12.5
)

var (
	githubKindIssueLabel  = [2]string{"Issue", "Issue"}
	githubKindPRLabel     = [2]string{"PR", "PR"}
	githubChipBg          = s.LightDark(s.Hex("#ffffff"), s.Hex("#2c2c32"))
	githubChipHoverBg     = s.LightDark(s.Hex("#f7f7f9"), s.Hex("#35353d"))
	githubChipPressedBg   = s.LightDark(s.Hex("#efeff2"), s.Hex("#25252b"))
	githubChipBorder      = s.LightDark(s.RGBA(10, 10, 14, 0.12), s.RGBA(255, 255, 255, 0.14))
	githubChipHoverBorder = s.LightDark(s.RGBA(10, 10, 14, 0.20), s.RGBA(255, 255, 255, 0.22))
	githubChipShadow      = s.BoxShadow{Y: 1, Blur: 2, Color: s.LightDark(s.RGBA(0, 0, 0, 0.055), s.RGBA(0, 0, 0, 0.30))}
	githubChipHoverShadow = s.BoxShadow{Y: 1, Blur: 3, Color: s.LightDark(s.RGBA(0, 0, 0, 0.08), s.RGBA(0, 0, 0, 0.38))}
	// Composer DrawOver paints above glyphs, so light mode stays translucent over the white composer surface.
	githubComposerChipBg     = s.LightDark(s.RGBA(10, 10, 14, 0.018), s.RGBA(255, 255, 255, 0.07))
	githubComposerChipShadow = s.LightDark(s.RGBA(0, 0, 0, 0.06), s.RGBA(0, 0, 0, 0.32))
)

// githubMention tracks a single completion-selected or pasted GitHub Issue/PR
// reference at its exact rune span [start, end) in the composer draft.
type githubMention struct {
	start  int
	end    int
	token  string
	repo   string
	title  string
	url    string
	rawURL string // optional full URL when subpath/query/fragment differs from canonical url
}

func (m githubMention) linkURL() string {
	if m.rawURL != "" {
		return m.rawURL
	}
	return m.url
}

type parsedGitHubItemURL struct {
	canonical string // lowercase https://github.com/owner/repo/(issues|pull)/N
	fullURL   string // cleaned URL preserving subpath/query/fragment when present
	repo      string // owner/repo preserving original URL casing
	number    string // positive issue/PR number
	isPR      bool
}

type githubPreviewKey struct {
	hostID string
	url    string
}

type githubPreviewEntry struct {
	repo     string
	title    string
	state    string
	item     *protocol.GitHubItem
	fetched  time.Time
	failedAt time.Time
	loading  bool
}

var (
	githubRefLink           = regexp.MustCompile(`\[((?:[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9_.-]{1,100})?#[1-9][0-9]{0,9})\]\((https?://(?:www\.)?github\.com/[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9_.-]{1,100}/(?:issues|pull)/[1-9][0-9]{0,9}(?:[^\s\)"'<>]*)?)(?:[ \t]+"((?:[^"\\\r\n]|\\.)*)")?\)`)
	githubMarkdownLink      = regexp.MustCompile(`\[((?:[^\\\[\]\r\n]|\\.)+)\]\((https?://(?:www\.)?github\.com/[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9_.-]{1,100}/(?:issues|pull)/[1-9][0-9]{0,9}(?:[^\s\)"'<>]*)?)(?:[ \t]+"((?:[^"\\\r\n]|\\.)*)")?\)`)
	githubBareItemURL       = regexp.MustCompile(`https?://(?:www\.)?github\.com/[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9_.-]{1,100}/(?:issues|pull)/[1-9][0-9]{0,9}[A-Za-z0-9._~:/?#\[\]@!$&'()*+,;=%-]*`)
	githubNumberPattern     = regexp.MustCompile(`^[1-9][0-9]{0,9}$`)
	escapeGitHubLinkTitle   = strings.NewReplacer("\\", "\\\\", "\"", "\\\"")
	unescapeGitHubLinkTitle = strings.NewReplacer("\\\"", "\"", "\\\\", "\\")
)

func trimTrailingURLPunctuation(raw string) string {
	for len(raw) > 0 {
		r, sz := utf8.DecodeLastRuneInString(raw)
		switch r {
		case '.', ',', ';', ':', '!', '?', ')', ']', '}', '>', '"', '\'',
			'，', '。', '；', '：', '！', '？', '）', '》', '】', '」', '』', '、':
			raw = raw[:len(raw)-sz]
		default:
			return raw
		}
	}
	return raw
}

func parseGitHubItemURL(raw string) (parsedGitHubItemURL, bool) {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return parsedGitHubItemURL{}, false
	}
	u, err := url.Parse(cleaned)
	if err != nil || u.User != nil {
		return parsedGitHubItemURL{}, false
	}
	if !strings.EqualFold(u.Scheme, "https") && !strings.EqualFold(u.Scheme, "http") {
		return parsedGitHubItemURL{}, false
	}
	host := strings.ToLower(u.Host)
	if host != "github.com" && host != "www.github.com" {
		return parsedGitHubItemURL{}, false
	}
	pathTrimmed := strings.Trim(u.Path, "/")
	parts := strings.Split(pathTrimmed, "/")
	if len(parts) < 4 || len(parts) > 5 {
		return parsedGitHubItemURL{}, false
	}
	owner, repoName, kindSeg, num := parts[0], parts[1], strings.ToLower(parts[2]), parts[3]
	if _, _, ok := protocol.ParseGitHubRepo(owner + "/" + repoName); !ok {
		return parsedGitHubItemURL{}, false
	}
	if kindSeg != "issues" && kindSeg != "pull" {
		return parsedGitHubItemURL{}, false
	}
	if !githubNumberPattern.MatchString(num) {
		return parsedGitHubItemURL{}, false
	}
	subpath := ""
	if len(parts) == 5 {
		sub := strings.ToLower(parts[4])
		if kindSeg != "pull" || (sub != "files" && sub != "commits" && sub != "checks" && sub != "changes") {
			return parsedGitHubItemURL{}, false
		}
		subpath = "/" + parts[4]
	}
	canonical, err := protocol.GitHubURL(fmt.Sprintf("https://github.com/%s/%s/%s/%s", owner, repoName, kindSeg, num))
	if err != nil {
		return parsedGitHubItemURL{}, false
	}
	fullURL := canonical
	if subpath != "" || u.RawQuery != "" || u.Fragment != "" {
		fullURL = fmt.Sprintf("https://github.com/%s/%s/%s/%s%s", owner, repoName, kindSeg, num, subpath)
		if u.RawQuery != "" {
			fullURL += "?" + u.RawQuery
		}
		if frag := u.EscapedFragment(); frag != "" {
			fullURL += "#" + frag
		}
	}
	return parsedGitHubItemURL{
		canonical: canonical,
		fullURL:   fullURL,
		repo:      owner + "/" + repoName,
		number:    num,
		isPR:      kindSeg == "pull",
	}, true
}

func clipGitHubRefTitle(title string, maxRunes int) string {
	title = strings.Join(strings.Fields(title), " ")
	if maxRunes <= 0 || utf8.RuneCountInString(title) <= maxRunes {
		return title
	}
	runes := []rune(title)
	return string(runes[:maxRunes]) + "…"
}

func githubURLParts(canonical string) (repo, number string, isPR bool) {
	parts := strings.Split(strings.TrimPrefix(canonical, "https://github.com/"), "/")
	if len(parts) == 4 && parts[0] != "" && parts[1] != "" && parts[3] != "" {
		return parts[0] + "/" + parts[1], parts[3], parts[2] == "pull"
	}
	return "", "", strings.Contains(canonical, "/pull/")
}

func githubRepoFromCanonicalURL(canonical string) string {
	repo, _, _ := githubURLParts(canonical)
	return repo
}

func parseGitHubRefTooltip(rawTip, canonical string) (repo, title string) {
	repo = githubRepoFromCanonicalURL(canonical)
	tip := strings.TrimSpace(rawTip)
	if tip == "" {
		return repo, ""
	}
	if r, t, ok := strings.Cut(tip, " · "); ok {
		if _, _, validRepo := protocol.ParseGitHubRepo(r); validRepo {
			return r, strings.TrimSpace(t)
		}
		return repo, tip
	}
	if _, _, validRepo := protocol.ParseGitHubRepo(tip); validRepo {
		return tip, ""
	}
	return repo, tip
}

func githubRefTooltip(repo, title, canonical string) string {
	repo = strings.TrimSpace(repo)
	title = strings.TrimSpace(title)
	switch {
	case repo != "" && title != "":
		return repo + " · " + title
	case title != "":
		return title
	case repo != "":
		return repo
	default:
		return githubShortURL(canonical)
	}
}

func formatGitHubRefLink(ref githubMention) string {
	target := ref.linkURL()
	tip := githubRefTooltip(ref.repo, ref.title, ref.url)
	if tip == "" {
		return "[" + ref.token + "](" + target + ")"
	}
	return "[" + ref.token + "](" + target + " \"" + escapeGitHubLinkTitle.Replace(tip) + "\")"
}

func isGitHubTokenLeftNeighborRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
		r == '_' || r == '.' || r == '-' || r == '/' || r == '#'
}

func isGitHubTokenRightNeighborRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_'
}

func isValidGitHubMentionInRunes(runes []rune, ref githubMention) bool {
	if ref.token == "" || ref.url == "" || ref.start < 0 || ref.end <= ref.start || ref.end > len(runes) {
		return false
	}
	if string(runes[ref.start:ref.end]) != ref.token {
		return false
	}
	if ref.start > 0 && isGitHubTokenLeftNeighborRune(runes[ref.start-1]) {
		return false
	}
	if ref.end < len(runes) && isGitHubTokenRightNeighborRune(runes[ref.end]) {
		return false
	}
	return true
}

func filterGitHubRefsForDraft(draft string, refs []githubMention) []githubMention {
	if len(refs) == 0 {
		return nil
	}
	runes := []rune(draft)
	out := make([]githubMention, 0, len(refs))
	for _, ref := range refs {
		if isValidGitHubMentionInRunes(runes, ref) {
			out = append(out, ref)
		}
	}
	if len(out) == 0 {
		return nil
	}
	slices.SortFunc(out, func(a, b githubMention) int {
		if a.start != b.start {
			return a.start - b.start
		}
		return a.end - b.end
	})
	return out
}

// shiftGitHubRefsForSplice updates tracked rune spans for a single contiguous
// edit replacing old[editStart:oldEditEnd] with new[editStart:newEditEnd].
// Any tracked mention touched or invalidated by the edit is dropped.
func shiftGitHubRefsForSplice(nextDraft string, refs []githubMention, editStart, oldEditEnd, newEditEnd int) []githubMention {
	if len(refs) == 0 {
		return nil
	}
	delta := newEditEnd - oldEditEnd
	runes := []rune(nextDraft)
	out := make([]githubMention, 0, len(refs))
	for _, ref := range refs {
		switch {
		case ref.end <= editStart:
			// Strictly before edit: keep coordinates.
		case ref.start >= oldEditEnd:
			// Strictly after edit: shift by net rune delta.
			ref.start += delta
			ref.end += delta
		default:
			// Overlapped or modified by the edit: invalidate.
			continue
		}
		if isValidGitHubMentionInRunes(runes, ref) {
			out = append(out, ref)
		}
	}
	if len(out) == 0 {
		return nil
	}
	slices.SortFunc(out, func(a, b githubMention) int {
		if a.start != b.start {
			return a.start - b.start
		}
		return a.end - b.end
	})
	return out
}

// diffDraftEdit infers the contiguous rune splice [editStart, oldEditEnd) ->
// [editStart, newEditEnd) between oldRunes and newRunes, using caret (>= 0)
// when available to disambiguate identical prefix/suffix insertions or deletions.
func diffDraftEdit(oldRunes, newRunes []rune, caret int) (editStart, oldEditEnd, newEditEnd int) {
	delta := len(newRunes) - len(oldRunes)
	if caret >= 0 && caret <= len(newRunes) {
		if delta > 0 && caret >= delta {
			s := caret - delta
			if slices.Equal(oldRunes[:s], newRunes[:s]) && slices.Equal(oldRunes[s:], newRunes[caret:]) {
				return s, s, caret
			}
		} else if delta < 0 && caret-delta <= len(oldRunes) {
			oldEnd := caret - delta
			if slices.Equal(oldRunes[:caret], newRunes[:caret]) && slices.Equal(oldRunes[oldEnd:], newRunes[caret:]) {
				return caret, oldEnd, caret
			}
		}
	}
	prefix := 0
	limit := min(len(oldRunes), len(newRunes))
	for prefix < limit && oldRunes[prefix] == newRunes[prefix] {
		prefix++
	}
	oldEnd := len(oldRunes)
	newEnd := len(newRunes)
	for oldEnd > prefix && newEnd > prefix && oldRunes[oldEnd-1] == newRunes[newEnd-1] {
		oldEnd--
		newEnd--
	}
	return prefix, oldEnd, newEnd
}

func (c *composerState) setGitHubRefsForDraft(draft string, refs []githubMention) {
	c.githubRefsDraft = draft
	c.githubRefs.Set(filterGitHubRefsForDraft(draft, refs))
}

func (c *composerState) bindGitHubRefsDraft(draft string) {
	c.githubRefsDraft = draft
	cur := c.githubRefs.Peek()
	if len(cur) == 0 {
		return
	}
	filtered := filterGitHubRefsForDraft(draft, cur)
	if !slices.Equal(cur, filtered) {
		c.githubRefs.Set(filtered)
	}
}

func (c *composerState) clearGitHubRefs() {
	c.githubRefsDraft = ""
	if len(c.githubRefs.Peek()) > 0 {
		c.githubRefs.Set(nil)
	}
}

func (c *composerState) applyGitHubRefsSplice(prevDraft, nextDraft string, editStart, oldEditEnd, newEditEnd int) {
	if c.githubRefsDraft == nextDraft && prevDraft != nextDraft {
		return
	}
	cur := c.githubRefs.Peek()
	c.githubRefsDraft = nextDraft
	if len(cur) == 0 {
		return
	}
	next := shiftGitHubRefsForSplice(nextDraft, cur, editStart, oldEditEnd, newEditEnd)
	if !slices.Equal(cur, next) {
		c.githubRefs.Set(next)
	}
}

func (c *composerState) syncGitHubRefsForDraft(nextDraft string, caret int) {
	if c.suppressGitHubSync {
		return
	}
	prevDraft := c.githubRefsDraft
	if prevDraft == nextDraft {
		return
	}
	cur := c.githubRefs.Peek()
	c.githubRefsDraft = nextDraft
	if len(cur) == 0 {
		return
	}
	editStart, oldEditEnd, newEditEnd := diffDraftEdit([]rune(prevDraft), []rune(nextDraft), caret)
	next := shiftGitHubRefsForSplice(nextDraft, cur, editStart, oldEditEnd, newEditEnd)
	if !slices.Equal(cur, next) {
		c.githubRefs.Set(next)
	}
}

func (c *composerState) addGitHubRefAt(draft string, start, end int, token, repo, title, rawURL string) {
	token = strings.TrimSpace(token)
	parsed, ok := parseGitHubItemURL(rawURL)
	c.githubRefsDraft = draft
	if token == "" || !ok {
		return
	}
	repo = strings.TrimSpace(repo)
	if repo == "" {
		repo = parsed.repo
	}
	rawLink := ""
	if parsed.fullURL != parsed.canonical {
		rawLink = parsed.fullURL
	}
	ref := githubMention{
		start:  start,
		end:    end,
		token:  token,
		repo:   repo,
		title:  clipGitHubRefTitle(title, maxGitHubTitleRunes),
		url:    parsed.canonical,
		rawURL: rawLink,
	}
	runes := []rune(draft)
	if !isValidGitHubMentionInRunes(runes, ref) {
		return
	}
	cur := c.githubRefs.Peek()
	next := make([]githubMention, 0, len(cur)+1)
	for _, existing := range cur {
		// Drop any mention overlapping the newly inserted span.
		if existing.start < ref.end && existing.end > ref.start {
			continue
		}
		if isValidGitHubMentionInRunes(runes, existing) {
			next = append(next, existing)
		}
	}
	next = append(next, ref)
	slices.SortFunc(next, func(a, b githubMention) int {
		if a.start != b.start {
			return a.start - b.start
		}
		return a.end - b.end
	})
	if len(next) > maxTrackedGitHubRefs {
		next = next[len(next)-maxTrackedGitHubRefs:]
	}
	c.githubRefs.Set(next)
}

// matchInlineCodeSpan checks whether text starting at pos begins an inline
// backtick code span (CommonMark backtick string matched by an equal-length
// closing run). Returns the exclusive end index if matched, or 0 otherwise.
func matchInlineCodeSpan(text string, pos int) int {
	if pos >= len(text) || text[pos] != '`' {
		return 0
	}
	ticks := 0
	for pos+ticks < len(text) && text[pos+ticks] == '`' {
		ticks++
	}
	i := pos + ticks
	for i < len(text) {
		if text[i] != '`' {
			i++
			continue
		}
		run := 0
		for i+run < len(text) && text[i+run] == '`' {
			run++
		}
		if run == ticks {
			return i + run
		}
		i += run
	}
	return 0
}

// codeSpanRanges returns byte intervals [start, end) of fenced code blocks and
// inline backtick code spans in text so link rewriting and rendering skip them.
func codeSpanRanges(text string) [][2]int {
	if !strings.ContainsAny(text, "`~") {
		return nil
	}
	var out [][2]int
	var fence byte
	fenceLen := 0
	fenceStart := 0
	lineStart := 0
	for lineStart < len(text) {
		nl := strings.IndexByte(text[lineStart:], '\n')
		lineEnd := len(text)
		nextLine := len(text)
		if nl >= 0 {
			lineEnd = lineStart + nl
			nextLine = lineEnd + 1
		}
		line := strings.TrimRight(text[lineStart:lineEnd], "\r")
		trimmed := strings.TrimLeft(line, " ")
		indent := len(line) - len(trimmed)
		if fence == 0 {
			if indent <= 3 && len(trimmed) >= 3 && (trimmed[0] == '`' || trimmed[0] == '~') {
				ch := trimmed[0]
				n := 0
				for n < len(trimmed) && trimmed[n] == ch {
					n++
				}
				if ch != '`' || !strings.ContainsRune(trimmed[n:], '`') {
					fence, fenceLen, fenceStart = ch, n, lineStart
					lineStart = nextLine
					continue
				}
			}
		} else {
			if indent <= 3 && len(trimmed) >= fenceLen && trimmed[0] == fence {
				n := 0
				for n < len(trimmed) && trimmed[n] == fence {
					n++
				}
				if strings.Trim(trimmed[n:], " \t") == "" {
					out = append(out, [2]int{fenceStart, nextLine})
					fence, fenceLen = 0, 0
					lineStart = nextLine
					continue
				}
			}
			lineStart = nextLine
			continue
		}
		for i := lineStart; i < lineEnd; {
			if text[i] != '`' {
				i++
				continue
			}
			if end := matchInlineCodeSpan(text, i); end > 0 {
				out = append(out, [2]int{i, end})
				if end > lineEnd {
					nlAfter := strings.IndexByte(text[end:], '\n')
					if nlAfter < 0 {
						lineStart = len(text)
					} else {
						lineStart = end + nlAfter + 1
					}
					nextLine = lineStart
					break
				}
				i = end
				continue
			}
			for i < lineEnd && text[i] == '`' {
				i++
			}
		}
		lineStart = nextLine
	}
	if fence != 0 {
		out = append(out, [2]int{fenceStart, len(text)})
	}
	return out
}

func offsetInRanges(pos int, ranges [][2]int) bool {
	for _, r := range ranges {
		if pos < r[0] {
			return false
		}
		if pos < r[1] {
			return true
		}
	}
	return false
}

func rangeContaining(pos int, ranges [][2]int) (int, bool) {
	for _, r := range ranges {
		if pos < r[0] {
			return 0, false
		}
		if pos < r[1] {
			return r[1], true
		}
	}
	return 0, false
}

func rangeStartContaining(pos int, ranges [][2]int) (int, bool) {
	for _, r := range ranges {
		if pos < r[0] {
			return 0, false
		}
		if pos < r[1] {
			return r[0], true
		}
	}
	return 0, false
}

func mergeByteRanges(ranges [][2]int) [][2]int {
	if len(ranges) <= 1 {
		return ranges
	}
	slices.SortFunc(ranges, func(a, b [2]int) int {
		if a[0] != b[0] {
			return a[0] - b[0]
		}
		return a[1] - b[1]
	})
	out := ranges[:1]
	for _, r := range ranges[1:] {
		last := &out[len(out)-1]
		if r[0] <= last[1] {
			if r[1] > last[1] {
				last[1] = r[1]
			}
			continue
		}
		out = append(out, r)
	}
	return out
}

func isMarkdownEscaped(text string, idx int) bool {
	bs := 0
	for i := idx - 1; i >= 0 && text[i] == '\\'; i-- {
		bs++
	}
	return bs%2 == 1
}

// inUnclosedInlineCodeSpanOnLine reports whether pos lies after an unclosed
// inline backtick run on the same line (outside already-matched codeRanges).
func inUnclosedInlineCodeSpanOnLine(text string, pos int, codeRanges [][2]int) bool {
	if pos <= 0 || pos > len(text) {
		return false
	}
	lineStart := strings.LastIndexByte(text[:pos], '\n') + 1
	for i := lineStart; i < pos; i++ {
		if end, ok := rangeContaining(i, codeRanges); ok {
			i = end - 1
			continue
		}
		if text[i] == '\\' && i+1 < pos {
			i++
			continue
		}
		if text[i] == '`' {
			return true
		}
	}
	return false
}

// markdownLinkRanges returns sorted, merged byte intervals [start, end) of
// Markdown inline links `[label](dest)`, unclosed inline link destinations
// `[label](dest`, and reference link definition destinations `[ref]: dest`
// outside codeRanges so URL rewriting and mention expansion never corrupt them.
func markdownLinkRanges(text string, codeRanges [][2]int) [][2]int {
	if !strings.ContainsRune(text, ']') {
		return nil
	}
	var out [][2]int
	for i := 0; i < len(text); i++ {
		if end, ok := rangeContaining(i, codeRanges); ok {
			i = end - 1
			continue
		}
		if text[i] != ']' || i+1 >= len(text) || text[i+1] != '(' || isMarkdownEscaped(text, i) {
			continue
		}
		openBracket := -1
		depth := 0
		for j := i - 1; j >= 0; j-- {
			if start, ok := rangeStartContaining(j, codeRanges); ok {
				j = start
				continue
			}
			if text[j] == '\n' {
				prev := j - 1
				if prev >= 0 && text[prev] == '\r' {
					prev--
				}
				if prev >= 0 && text[prev] == '\n' {
					break
				}
				continue
			}
			if text[j] == ']' && !isMarkdownEscaped(text, j) {
				depth++
			} else if text[j] == '[' && !isMarkdownEscaped(text, j) {
				if depth == 0 {
					openBracket = j
					break
				}
				depth--
			}
		}
		if openBracket < 0 {
			continue
		}
		closeParen := -1
		parenDepth := 1
		inAngle := false
		var quote byte
		seenNonSpace := false
		for k := i + 2; k < len(text); k++ {
			ch := text[k]
			if ch == '\n' {
				if inAngle {
					break
				}
				if k+1 < len(text) && (text[k+1] == '\n' || (text[k+1] == '\r' && k+2 < len(text) && text[k+2] == '\n')) {
					break
				}
				continue
			}
			if quote != 0 {
				if ch == '\\' && k+1 < len(text) {
					k++
					continue
				}
				if ch == quote {
					quote = 0
				}
				continue
			}
			if inAngle {
				if ch == '\\' && k+1 < len(text) {
					k++
					continue
				}
				if ch == '>' {
					inAngle = false
				}
				continue
			}
			if ch == '\\' && k+1 < len(text) {
				seenNonSpace = true
				k++
				continue
			}
			switch ch {
			case ' ', '\t', '\r':
			case '<':
				if !seenNonSpace {
					inAngle = true
				}
				seenNonSpace = true
			case '"', '\'':
				quote = ch
				seenNonSpace = true
			case '(':
				parenDepth++
				seenNonSpace = true
			case ')':
				parenDepth--
				if parenDepth == 0 {
					closeParen = k
				}
			default:
				seenNonSpace = true
			}
			if closeParen >= 0 {
				break
			}
		}
		if closeParen >= 0 {
			out = append(out, [2]int{openBracket, closeParen + 1})
			i = closeParen
			continue
		}
		// Unclosed Markdown inline link destination `[label](url...` on the current line.
		lineEnd := len(text)
		if nl := strings.IndexByte(text[i+2:], '\n'); nl >= 0 {
			lineEnd = i + 2 + nl
		}
		k := i + 2
		for k < lineEnd && (text[k] == ' ' || text[k] == '\t') {
			k++
		}
		if k < lineEnd && text[k] == '<' {
			k++
			for k < lineEnd && text[k] != '>' {
				if text[k] == '\\' && k+1 < lineEnd {
					k += 2
					continue
				}
				k++
			}
			if k < lineEnd && text[k] == '>' {
				k++
			}
		} else {
			for k < lineEnd && text[k] != ' ' && text[k] != '\t' && text[k] != '\r' {
				k++
			}
		}
		out = append(out, [2]int{i + 1, k})
	}
	// Reference-style Markdown link definitions: `^[ ]{0,3}[label]: dest`.
	for lineStart := 0; lineStart < len(text); {
		nl := strings.IndexByte(text[lineStart:], '\n')
		lineEnd := len(text)
		nextLine := len(text)
		if nl >= 0 {
			lineEnd = lineStart + nl
			nextLine = lineEnd + 1
		}
		if !offsetInRanges(lineStart, codeRanges) {
			p := lineStart
			spaces := 0
			for p < lineEnd && text[p] == ' ' && spaces < 3 {
				p++
				spaces++
			}
			if p < lineEnd && text[p] == '[' {
				colon := -1
				for q := p + 1; q+1 < lineEnd; q++ {
					if text[q] == '\\' {
						q++
						continue
					}
					if text[q] == '[' {
						break
					}
					if text[q] == ']' {
						if text[q+1] == ':' {
							colon = q + 1
						}
						break
					}
				}
				if colon >= 0 {
					k := colon + 1
					for k < lineEnd && (text[k] == ' ' || text[k] == '\t') {
						k++
					}
					destStart := k
					if k < lineEnd && text[k] == '<' {
						k++
						for k < lineEnd && text[k] != '>' {
							if text[k] == '\\' && k+1 < lineEnd {
								k += 2
								continue
							}
							k++
						}
						if k < lineEnd && text[k] == '>' {
							k++
						}
					} else {
						for k < lineEnd && text[k] != ' ' && text[k] != '\t' && text[k] != '\r' {
							k++
						}
					}
					if k > destStart {
						out = append(out, [2]int{colon + 1, k})
					}
				}
			}
		}
		lineStart = nextLine
	}
	return mergeByteRanges(out)
}

func isBareURLLeftDisallowedRune(r rune) bool {
	return isGitHubTokenLeftNeighborRune(r) ||
		r == '=' || r == '?' || r == '&' || r == '%' || r == '@' || r == '+' || r == '~' || r == '<'
}

func runeByteOffsets(s string) []int {
	offsets := make([]int, 0, utf8.RuneCountInString(s)+1)
	for i := range s {
		offsets = append(offsets, i)
	}
	offsets = append(offsets, len(s))
	return offsets
}

type mentionReplacement struct {
	start int // rune start
	end   int // rune end
	value string
}

// collectGitHubRefReplacements validates each position-tracked GitHub mention
// against draft's rune slice, skipping code fences, inline code spans, and
// existing chat/GitHub Markdown links. Unselected hand-typed tokens (even with
// identical issue numbers) are never rewritten.
func collectGitHubRefReplacements(draft string, refs []githubMention) []mentionReplacement {
	if len(refs) == 0 || !strings.ContainsRune(draft, '#') {
		return nil
	}
	runes := []rune(draft)
	byteOff := runeByteOffsets(draft)
	skipRanges := codeSpanRanges(draft)
	existingLinks := markdownLinkRanges(draft, skipRanges)
	if strings.Contains(draft, "](") {
		for _, m := range chatLink.FindAllStringIndex(draft, -1) {
			existingLinks = append(existingLinks, [2]int{m[0], m[1]})
		}
		for _, m := range githubRefLink.FindAllStringIndex(draft, -1) {
			existingLinks = append(existingLinks, [2]int{m[0], m[1]})
		}
		existingLinks = mergeByteRanges(existingLinks)
	}
	sorted := slices.Clone(refs)
	slices.SortFunc(sorted, func(a, b githubMention) int {
		if a.start != b.start {
			return a.start - b.start
		}
		return a.end - b.end
	})
	var out []mentionReplacement
	lastEnd := 0
	for _, ref := range sorted {
		if ref.start < lastEnd {
			continue
		}
		if _, err := protocol.GitHubURL(ref.url); err != nil {
			continue
		}
		if !isValidGitHubMentionInRunes(runes, ref) {
			continue
		}
		bStart := byteOff[ref.start]
		if offsetInRanges(bStart, skipRanges) || offsetInRanges(bStart, existingLinks) {
			continue
		}
		out = append(out, mentionReplacement{
			start: ref.start,
			end:   ref.end,
			value: formatGitHubRefLink(ref),
		})
		lastEnd = ref.end
	}
	return out
}

// prepareGitHubRefs rewrites only the exact completion-selected rune ranges in
// draft into standard Markdown links carrying canonical URL + repo/title tooltip.
func prepareGitHubRefs(draft string, refs []githubMention) string {
	reps := collectGitHubRefReplacements(draft, refs)
	if len(reps) == 0 {
		return draft
	}
	runes := []rune(draft)
	var b strings.Builder
	prev := 0
	for _, rep := range reps {
		b.WriteString(string(runes[prev:rep.start]))
		b.WriteString(rep.value)
		prev = rep.end
	}
	b.WriteString(string(runes[prev:]))
	return b.String()
}

// restoreGitHubRefsFromMessage unwraps sent GitHub reference Markdown links back
// into concise composer tokens (#199 or owner/repo#199) and records each
// unwrapped link's exact rune span [start, end) in the restored draft so
// RestoreOnCancel preserves which occurrences were completion-selected.
func restoreGitHubRefsFromMessage(text string) (string, []githubMention) {
	if !githubRefLink.MatchString(text) {
		return text, nil
	}
	skipRanges := codeSpanRanges(text)
	var b strings.Builder
	var refs []githubMention
	pos := 0
	outRunes := 0
	for _, m := range githubRefLink.FindAllStringSubmatchIndex(text, -1) {
		if offsetInRanges(m[0], skipRanges) {
			continue
		}
		parsed, ok := parseGitHubItemURL(text[m[4]:m[5]])
		if !ok {
			continue
		}
		token := text[m[2]:m[3]]
		rawTip := ""
		if m[6] >= 0 {
			rawTip = unescapeGitHubLinkTitle.Replace(text[m[6]:m[7]])
		}
		repo, title := parseGitHubRefTooltip(rawTip, parsed.canonical)
		if repo == "" {
			repo = parsed.repo
		}
		gap := text[pos:m[0]]
		b.WriteString(gap)
		outRunes += utf8.RuneCountInString(gap)
		start := outRunes
		b.WriteString(token)
		outRunes += utf8.RuneCountInString(token)
		end := outRunes
		pos = m[1]
		rawLink := ""
		if parsed.fullURL != parsed.canonical {
			rawLink = parsed.fullURL
		}
		refs = append(refs, githubMention{
			start:  start,
			end:    end,
			token:  token,
			repo:   repo,
			title:  title,
			url:    parsed.canonical,
			rawURL: rawLink,
		})
	}
	if len(refs) == 0 {
		return text, nil
	}
	b.WriteString(text[pos:])
	return b.String(), refs
}

func (a *App) openGitHubReference(rawURL string) {
	shell := a.shellApp()
	parsed, ok := parseGitHubItemURL(rawURL)
	if !ok {
		shell.openWebLink(rawURL)
		return
	}
	if parsed.fullURL == parsed.canonical {
		mode := layoutDesktop
		if shell.ctx != nil {
			mode = classifyWidth(shell.ctx.Size().Peek().Width)
		}
		if _, ok := shell.client.(repositoryClient); ok {
			target := myui.Untrack(a.conversationPanelTarget)
			scope := ""
			if target.host != "" {
				scope = target.scopeKey()
			} else {
				scope = shell.activePanelScopePeek()
			}
			if scope != "" {
				shell.panelSessionFor(scope).openGitHub(parsed.canonical)
				shell.showInspector(mode)
				return
			}
		}
	}
	shell.openWebLink(parsed.fullURL)
}

func (a *App) githubPreviewSignal(hostID, canonical string) *myui.Signal[githubPreviewEntry] {
	shell := a.shellApp()
	if shell.githubPreviews == nil {
		shell.githubPreviews = make(map[githubPreviewKey]*myui.Signal[githubPreviewEntry])
	}
	key := githubPreviewKey{hostID: hostID, url: canonical}
	if sig, ok := shell.githubPreviews[key]; ok {
		return sig
	}
	if len(shell.githubPreviews) >= maxGitHubPreviewEntries {
		for k := range shell.githubPreviews {
			delete(shell.githubPreviews, k)
			break
		}
	}
	sig := myui.NewSignalFunc(githubPreviewEntry{}, nil)
	shell.githubPreviews[key] = sig
	return sig
}

// purgeGitHubPreviewsForHost releases all host-scoped GitHub preview cache
// entries and invalidates any in-flight preview fetches for hostID.
func (a *App) purgeGitHubPreviewsForHost(hostID string) {
	if hostID == "" {
		return
	}
	shell := a.shellApp()
	if shell.githubPreviewHostGen == nil {
		shell.githubPreviewHostGen = make(map[string]uint64)
	}
	shell.githubPreviewHostGen[hostID]++
	for k := range shell.githubPreviews {
		if k.hostID == hostID {
			delete(shell.githubPreviews, k)
		}
	}
	for k := range shell.githubPreviewLoading {
		if k.hostID == hostID {
			delete(shell.githubPreviewLoading, k)
		}
	}
}

// seedGitHubPreview caches completion or status metadata for (hostID, canonical)
// so title bar pills and hover cards immediately display repo casing, title,
// and status for that host without leaking across hosts.
func (a *App) seedGitHubPreview(hostID, rawURL, repo, title, state string) {
	if hostID == "" {
		return
	}
	canonical, err := protocol.GitHubURL(rawURL)
	if err != nil {
		return
	}
	sig := a.githubPreviewSignal(hostID, canonical)
	cur := sig.Peek()
	changed := false
	if r := strings.TrimSpace(repo); r != "" && r != cur.repo {
		cur.repo = r
		changed = true
	}
	if t := strings.TrimSpace(title); t != "" && t != cur.title {
		cur.title = t
		changed = true
	}
	if st := strings.TrimSpace(state); st != "" && st != "UNAVAILABLE" && st != cur.state {
		cur.state = st
		changed = true
	}
	if changed {
		sig.Set(cur)
	}
}

func (a *App) storeGitHubPreviewItem(hostID, rawURL string, item *protocol.GitHubItem) {
	if hostID == "" || item == nil {
		return
	}
	canonical, err := protocol.GitHubURL(rawURL)
	if err != nil {
		return
	}
	sig := a.githubPreviewSignal(hostID, canonical)
	cur := sig.Peek()
	cur.item = item
	cur.fetched = time.Now()
	cur.failedAt = time.Time{}
	cur.loading = false
	if t := strings.TrimSpace(item.Title); t != "" {
		cur.title = t
	}
	if st := githubStatus(item.State, item.StateReason, item.IsDraft); st != "" {
		cur.state = st
	}
	sig.Set(cur)
}

func (a *App) ensureGitHubPreviewHydrated(meta githubPreviewMeta) {
	a.loadGitHubPreview(meta, false)
}

func (a *App) ensureGitHubPreviewLoaded(meta githubPreviewMeta) {
	a.loadGitHubPreview(meta, true)
}

func (a *App) loadGitHubPreview(meta githubPreviewMeta, forceOnFailure bool) {
	shell := a.shellApp()
	repoClient, ok := shell.client.(repositoryClient)
	if !ok || shell.ctx == nil || meta.hostID == "" {
		return
	}
	canonical, err := protocol.GitHubURL(meta.url)
	if err != nil {
		return
	}
	key := githubPreviewKey{hostID: meta.hostID, url: canonical}
	sig := shell.githubPreviewSignal(meta.hostID, canonical)
	cur := sig.Peek()
	if cur.item != nil && time.Since(cur.fetched) < githubFreshFor {
		return
	}
	if !forceOnFailure && !cur.failedAt.IsZero() && time.Since(cur.failedAt) < githubPreviewFailBackoff {
		return
	}
	if shell.githubPreviewLoading == nil {
		shell.githubPreviewLoading = make(map[githubPreviewKey]bool)
	}
	if shell.githubPreviewLoading[key] {
		return
	}
	h := shell.hostByIDPeek(meta.hostID)
	if h.ID == "" || h.ConnState != client.ConnConnected {
		return
	}
	hostGen := shell.githubPreviewHostGen[meta.hostID]
	shell.githubPreviewLoading[key] = true
	if cur.title == "" && forceOnFailure {
		cur.loading = true
		sig.Set(cur)
	}
	req := protocol.RepositoryRequest{
		Action:      "github.view",
		WorkspaceID: meta.workspaceID,
		SessionID:   meta.sessionID,
		Checkout:    meta.checkout,
		GitHubURL:   canonical,
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		r, err := repoClient.Repository(ctx, meta.hostID, req)
		shell.postUI(func() {
			if shell.githubPreviewHostGen[meta.hostID] != hostGen || shell.hostByIDPeek(meta.hostID).ID == "" {
				delete(shell.githubPreviewLoading, key)
				return
			}
			delete(shell.githubPreviewLoading, key)
			if err != nil || r.GitHub == nil {
				latest := sig.Peek()
				latest.loading = false
				latest.failedAt = time.Now()
				sig.Set(latest)
				return
			}
			shell.storeGitHubPreviewItem(meta.hostID, canonical, r.GitHub)
			if meta.scope != "" && shell.panelSessions != nil {
				if st := shell.panelSessions[meta.scope]; st != nil {
					v := r.GitHub
					if t := strings.TrimSpace(v.Title); t != "" {
						titles := maps.Clone(st.githubTitles.Peek())
						titles[canonical] = t
						st.githubTitles.Set(titles)
					}
					if state := githubStatus(v.State, v.StateReason, v.IsDraft); state != "" {
						states := maps.Clone(st.githubStates.Peek())
						states[canonical] = state
						st.githubStates.Set(states)
					}
				}
			}
		})
	}()
}

func githubStatusBadgeBg(url, state string) s.Color {
	switch state {
	case "OPEN":
		return colSuccessWash
	case "MERGED", "COMPLETED":
		return colAccentTint.Alpha(0.13)
	case "CLOSED":
		if strings.Contains(url, "/pull/") {
			return colDangerWash
		}
		return colAccentTint.Alpha(0.13)
	default:
		return colSurfaceSubtle
	}
}

type githubCheckCounts struct{ total, passed, failed, pending int }

type githubPreviewMeta struct {
	branchChecks githubCheckCounts
	hostID       string
	workspaceID  string
	sessionID    string
	checkout     string
	scope        string
	url          string
	repo         string
	title        string
	state        string
}

func (a *App) resolveGitHubPreviewMeta(meta githubPreviewMeta, cached githubPreviewEntry) (repo, number string, isPR bool, title, state string, item *protocol.GitHubItem) {
	urlRepo, number, isPR := githubURLParts(meta.url)
	repo = meta.repo
	if cached.repo != "" {
		repo = cached.repo
	}
	if repo == "" {
		repo = urlRepo
	}
	if repo == "" {
		repo = "GitHub"
	}
	title = meta.title
	state = meta.state
	item = cached.item
	if cached.title != "" {
		title = cached.title
	}
	if cached.state != "" {
		state = cached.state
	}
	shell := a.shellApp()
	if meta.scope != "" && shell.panelSessions != nil {
		if st := shell.panelSessions[meta.scope]; st != nil {
			if stState := st.githubStates.Peek()[meta.url]; stState != "" && stState != "UNAVAILABLE" && state == "" {
				state = stState
			}
			if stTitle := st.githubTitles.Peek()[meta.url]; stTitle != "" && title == "" {
				title = stTitle
			}
			if item == nil {
				if tab := st.findTabByID(meta.url); tab != nil && tab.github != nil {
					if tabItem := tab.github.item.Peek(); tabItem != nil {
						item = tabItem
					}
				}
			}
		}
	}
	if item != nil {
		if t := strings.TrimSpace(item.Title); t != "" {
			title = t
		}
		if st := githubStatus(item.State, item.StateReason, item.IsDraft); st != "" {
			state = st
		}
	}
	return repo, number, isPR, title, state, item
}

func githubPreviewTimestamp(item *protocol.GitHubItem, isPR bool, state string, lang Lang) string {
	if item == nil {
		return ""
	}
	raw := item.CreatedAt
	if isPR {
		switch state {
		case "MERGED":
			if item.MergedAt != "" {
				raw = item.MergedAt
			}
		case "CLOSED":
			if item.ClosedAt != "" {
				raw = item.ClosedAt
			}
		}
	} else if state != "" && state != "OPEN" && item.ClosedAt != "" {
		raw = item.ClosedAt
	}
	if raw == "" {
		return ""
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return ""
	}
	return formatRelativeCommitTime(t.Unix(), raw, lang)
}

func githubPreviewCheckSummary(checks []protocol.GitHubCheck, lang Lang) (icon *myui.SVG, color s.Color, text string, ok bool) {
	if len(checks) == 0 {
		return nil, s.Color{}, "", false
	}
	passed, result := checkSummary(checks)
	failed := 0
	for _, c := range checks {
		if checkOutcome(c) == checkFailed {
			failed++
		}
	}
	return formatPreviewChecks(len(checks), passed, failed, result, lang)
}

func formatPreviewChecks(total, passed, failed int, result checkResult, lang Lang) (icon *myui.SVG, color s.Color, text string, ok bool) {
	switch result {
	case checkPassed:
		icon, color = issueDoneIcon, s.Palette.Success
		text = [2]string{
			fmt.Sprintf("%d 项检查通过", total),
			fmt.Sprintf("%d/%d checks passed", passed, total),
		}[lang]
	case checkFailed:
		icon, color = icClose, s.Palette.Danger
		text = [2]string{
			fmt.Sprintf("%d 项检查失败 · %d/%d 通过", failed, passed, total),
			fmt.Sprintf("%d failed · %d/%d passed", failed, passed, total),
		}[lang]
	case checkPending:
		icon, color = icClock, s.Palette.Warning
		text = [2]string{
			fmt.Sprintf("检查运行中 · %d/%d 通过", passed, total),
			fmt.Sprintf("Checks running · %d/%d passed", passed, total),
		}[lang]
	default:
		icon, color = icMinus, colTextTertiary
		text = [2]string{
			fmt.Sprintf("%d/%d 项检查通过", passed, total),
			fmt.Sprintf("%d/%d checks passed", passed, total),
		}[lang]
	}
	return icon, color, text, true
}

func previewCheckRow(ic *myui.SVG, fg s.Color, summary string) {
	myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5)).Children(func() {
		glyph(ic, 12, fg)
		myui.Text(summary).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.MaxLines(1), s.MinWidth(0))
	})
}

func githubPreviewPill(label string, ic *myui.SVG, fg, bg s.Color) {
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5),
		s.Height(22), s.Padding(0, 8, 0, 7), s.Radius(6),
		s.Background(bg), s.NoShrink(true),
	).Children(func() {
		if ic != nil {
			glyph(ic, 12.5, fg)
		}
		myui.Text(label).Style(s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(fg), s.NoWrap(true))
	})
}

func (a *App) renderGitHubPreviewCardBody(panel myui.Element, meta githubPreviewMeta, side myui.Side, open *myui.Signal[bool], onOpen func()) {
	shell := a.shellApp()
	var sig *myui.Signal[githubPreviewEntry]
	if meta.hostID != "" {
		sig = shell.githubPreviewSignal(meta.hostID, meta.url)
		if ctx := myui.Current(); ctx != nil {
			myui.OnCleanup(ctx.After(0, func() {
				a.ensureGitHubPreviewLoaded(meta)
			}))
		}
	}
	enterY := float32(-4)
	if side == myui.SideTop {
		enterY = 4
	}
	panel.Style(
		s.Of(menuSurface(), s.Width(githubPreviewCardWidth), s.Padding(14, 14, 13, 14), s.Gap(9)),
		s.Enter(s.Opacity(0), s.Y(enterY), s.Scale(.985)),
		s.Exit(s.Opacity(0), s.Scale(.985)),
		myui.Animate(&myui.Transition{
			Animation:    myui.Animation{Duration: 150 * time.Millisecond, Ease: myui.EaseOut},
			ExitDuration: 100 * time.Millisecond,
		}),
	).Children(func() {
		myui.Dynamic(func() {
			var cached githubPreviewEntry
			if sig != nil {
				cached = sig.Get()
			}
			lang := a.lang.Get()
			repo, number, isPR, title, state, item := a.resolveGitHubPreviewMeta(meta, cached)
			when := githubPreviewTimestamp(item, isPR, state, lang)

			// 1. Head row: tinted status pill on the left, owner/repo #number in the middle, relative time on the right.
			myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				if state != "" {
					ic, fg := githubStatusStyle(meta.url, state)
					githubPreviewPill(githubState(state, lang), ic, fg, githubStatusBadgeBg(meta.url, state))
				} else {
					kindLabel := githubKindIssueLabel[lang]
					ic := issueIcon
					if isPR {
						kindLabel = githubKindPRLabel[lang]
						ic = icPull
					}
					githubPreviewPill(kindLabel, ic, colTextSecondary, colSurfaceSubtle)
				}
				refText := repo
				if number != "" {
					refText += " #" + number
				}
				myui.Text(refText).Style(
					s.FontSize(12), s.TextColor(colTextTertiary),
					s.MaxLines(1), s.MinWidth(0), s.Grow(1),
				)
				if when != "" {
					myui.Text(when).Style(s.FontSize(11.5), s.TextColor(colTextTertiary), s.NoWrap(true), s.NoShrink(true))
				}
			})

			// 2. Title: primary clickable heading (underline on hover), or compact skeleton while loading.
			if title != "" {
				titleEl := myui.Text(title).Style(
					s.FontSize(14), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text),
					s.LineHeight(1.38), s.MaxLines(3), s.Width(s.Fill),
				)
				if onOpen != nil {
					titleEl.Style(s.Cursor(s.CursorPointer), s.Hover(s.Underline(true)), s.UnderlineOffset(2)).OnClick(func() {
						if open != nil {
							open.Set(false)
						}
						onOpen()
					})
				}
			} else if cached.loading {
				myui.Column().Style(s.Width(s.Fill), s.Gap(6), s.Padding(2, 0)).Children(func() {
					rheaSkeletonBar(272, 13)
					rheaSkeletonBar(184, 13)
				})
			}

			if c := meta.branchChecks; c.total > 0 && (item == nil || len(item.StatusCheckRollup) == 0) && (state == "OPEN" || state == "DRAFT") {
				result := checkSkipped
				switch {
				case c.failed > 0:
					result = checkFailed
				case c.pending > 0:
					result = checkPending
				case c.passed == c.total:
					result = checkPassed
				}
				ic, fg, summary, _ := formatPreviewChecks(c.total, c.passed, c.failed, result, lang)
				previewCheckRow(ic, fg, summary)
			}
			if item == nil {
				return
			}

			// 3. Kind-specific middle details: PR branch flow + checks, or Issue labels.
			if isPR {
				if item.HeadRefName != "" || item.BaseRefName != "" {
					myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5), s.Wrap(true), s.Margin(-3, 0, 0, 0)).Children(func() {
						if item.HeadRefName != "" {
							myui.Text(item.HeadRefName).Style(s.Font("monospace"), s.FontSize(11.5), s.TextColor(colTextTertiary), s.MaxLines(1))
						}
						if item.HeadRefName != "" && item.BaseRefName != "" {
							myui.Text("→").Style(s.FontSize(11.5), s.TextColor(colTextTertiary))
						}
						if item.BaseRefName != "" {
							myui.Text(item.BaseRefName).Style(s.Font("monospace"), s.FontSize(11.5), s.TextColor(colTextTertiary), s.MaxLines(1))
						}
					})
				}
				if state == "OPEN" || state == "DRAFT" {
					if ic, fg, summary, ok := githubPreviewCheckSummary(item.StatusCheckRollup, lang); ok {
						previewCheckRow(ic, fg, summary)
					}
				}
			} else if len(item.Labels) > 0 {
				myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Wrap(true), s.Gap(5)).Children(func() {
					shown := min(len(item.Labels), githubPreviewMaxLabels)
					for _, lb := range item.Labels[:shown] {
						name := strings.TrimSpace(lb.Name)
						if name == "" {
							continue
						}
						myui.Row().Style(
							s.Align(s.Center), s.Height(20), s.Padding(0, 7), s.Radius(10),
							s.BorderWidth(1), s.BorderColor(colHairline), s.MaxWidth(150),
						).Children(func() {
							myui.Text(name).Style(s.FontSize(11.5), s.TextColor(colTextSecondary), s.MaxLines(1), s.MinWidth(0))
						})
					}
					if rem := len(item.Labels) - shown; rem > 0 {
						myui.Text(fmt.Sprintf("+%d", rem)).Style(s.FontSize(11.5), s.TextColor(colTextTertiary))
					}
				})
			}

			// 4. Footer metadata row: Author on the left, diff stats / files (PR) or comment count (Issue) on the right.
			hasAuthor := strings.TrimSpace(item.Author.Login) != ""
			hasPRStats := isPR && (item.Additions+item.Deletions > 0 || item.ChangedFiles > 0)
			hasComments := !isPR && len(item.Comments) > 0
			if hasAuthor || hasPRStats || hasComments {
				myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10), s.Padding(1, 0, 0, 0)).Children(func() {
					myui.Row().Style(s.Align(s.Center), s.Gap(7), s.Grow(1), s.MinWidth(0)).Children(func() {
						if hasAuthor {
							var bm *myui.Bitmap
							if key := item.AvatarKeys[item.Author.Login]; key != "" && shell.githubAvatars != nil {
								bm = shell.githubAvatars[key].bitmap
							}
							githubAuthor(item.Author.Login, bm, 20)
						}
					})
					if isPR {
						if item.Additions+item.Deletions > 0 {
							gitStats(item.Additions, item.Deletions)
						}
						if item.ChangedFiles > 0 {
							myui.Row().Style(s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
								glyph(icFile, 12, colTextTertiary)
								fileLabel := [2]string{
									fmt.Sprintf("%d 个文件", item.ChangedFiles),
									fmt.Sprintf("%d files", item.ChangedFiles),
								}[lang]
								if lang == LangEN && item.ChangedFiles == 1 {
									fileLabel = "1 file"
								}
								myui.Text(fileLabel).Style(s.FontSize(11.5), s.TextColor(colTextTertiary), s.NoWrap(true))
							})
						}
					} else if hasComments {
						myui.Row().Style(s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
							glyph(icChat, 12, colTextTertiary)
							commentLabel := [2]string{
								fmt.Sprintf("%d 条评论", len(item.Comments)),
								fmt.Sprintf("%d comments", len(item.Comments)),
							}[lang]
							if lang == LangEN && len(item.Comments) == 1 {
								commentLabel = "1 comment"
							}
							myui.Text(commentLabel).Style(s.FontSize(11.5), s.TextColor(colTextTertiary), s.NoWrap(true))
						})
					}
				})
			}
		})
	})
}

// attachGitHubPreviewCard attaches a Kettu-inspired Linear × macOS native hover
// preview card to any GitHub Issue/PR trigger (inline message reference, title
// bar pill, or history graph PR chip). Touch taps skip the card and open directly.
func (a *App) attachGitHubPreviewCard(trigger myui.Element, meta githubPreviewMeta, side myui.Side, align s.Alignment, onOpen func()) {
	open := myui.NewSignal(false)
	myui.PreviewCardBase(trigger, func(panel myui.Element) {
		a.renderGitHubPreviewCardBody(panel, meta, side, open, onOpen)
	}, myui.PreviewCardOptions{
		Placement:  myui.Placement{Side: side, Align: align, Offset: 6, EdgeMargin: 8},
		Delay:      githubPreviewOpenDelay,
		CloseDelay: githubPreviewCloseDelay,
		Open:       open,
	})
}

func githubRepoFromOriginURL(origin string) string {
	origin = strings.TrimSpace(origin)
	if origin == "" {
		return ""
	}
	u, err := url.Parse(origin)
	if err != nil || !strings.EqualFold(u.Host, "github.com") {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 2 {
		return ""
	}
	if owner, name, ok := protocol.ParseGitHubRepo(parts[0] + "/" + parts[1]); ok {
		return owner + "/" + name
	}
	return ""
}

func (a *App) currentSessionGitHubRepoPeek() string {
	shell := a.shellApp()
	target := myui.Untrack(a.conversationPanelTarget)
	if target.host != "" && shell.panelSessions != nil {
		if st := shell.panelSessions[target.scopeKey()]; st != nil {
			if sum := st.summaryStatus.Peek(); sum != nil {
				if repo := githubRepoFromOriginURL(sum.GitHubOrigin); repo != "" {
					return repo
				}
			}
			if st.git != nil {
				if gs := st.git.status.Peek(); gs != nil {
					if repo := githubRepoFromOriginURL(gs.GitHubOrigin); repo != "" {
						return repo
					}
				}
			}
		}
	}
	if repo := strings.TrimSpace(a.compose.ghLastRepo); repo != "" {
		return repo
	}
	return ""
}

// formatGitHubInlineDisplay computes the optional muted repo prefix, primary
// label, and accessible label for a GitHub Issue/PR inline chip.
func formatGitHubInlineDisplay(rawDisplay string, parsed parsedGitHubItemURL, currentRepo, cachedRepo string) (repoPrefix, mainLabel, accessLabel string) {
	displayRepo := parsed.repo
	if cachedRepo != "" && strings.EqualFold(cachedRepo, parsed.repo) {
		displayRepo = cachedRepo
	}
	sameRepo := currentRepo != "" && strings.EqualFold(parsed.repo, currentRepo)
	raw := strings.TrimSpace(rawDisplay)
	shortNum := "#" + parsed.number

	// 1. Bare URL or empty label -> concise #N (same repo) or owner/repo + #N (cross repo).
	if raw == "" {
		if sameRepo {
			return "", shortNum, shortNum
		}
		return displayRepo, shortNum, displayRepo + shortNum
	}
	if rawParsed, ok := parseGitHubItemURL(raw); ok && rawParsed.canonical == parsed.canonical {
		if sameRepo {
			return "", shortNum, shortNum
		}
		return displayRepo, shortNum, displayRepo + shortNum
	}

	// 2. Exact "#N" -> add muted repo prefix when clearly cross-repo.
	if raw == shortNum {
		if currentRepo != "" && !sameRepo {
			return displayRepo, shortNum, displayRepo + shortNum
		}
		return "", shortNum, shortNum
	}

	// 3. Exact "owner/repo#N" or "owner/repo #N" matching this item.
	if before, after, hasHash := strings.Cut(raw, "#"); hasHash && strings.TrimSpace(after) == parsed.number {
		beforeTrim := strings.TrimSpace(before)
		if strings.EqualFold(beforeTrim, parsed.repo) {
			return beforeTrim, shortNum, raw
		}
	}

	// 4. Meaningful author-written label -> preserve label, adding muted repo prefix if cross-repo.
	if currentRepo != "" && !sameRepo && !strings.Contains(strings.ToLower(raw), strings.ToLower(parsed.repo)) {
		return displayRepo, raw, displayRepo + " " + raw
	}
	return "", raw, raw
}

// rewritePastedGitHubURLsInContext evaluates candidate URLs inside the full
// post-paste draft (`prefix + pasted + suffix`) so URLs pasted into existing
// code fences, inline code spans, Markdown link syntax, or adjacent to
// identifier/path characters remain untouched.
func rewritePastedGitHubURLsInContext(prefix, pasted, suffix, currentRepo string) (string, []githubMention, bool) {
	if pasted == "" || !strings.Contains(strings.ToLower(pasted), "github.com/") {
		return pasted, nil, false
	}
	fullDraft := prefix + pasted + suffix
	pastedStart := len(prefix)
	pastedEnd := pastedStart + len(pasted)
	matches := githubBareItemURL.FindAllStringIndex(fullDraft, -1)
	if len(matches) == 0 {
		return pasted, nil, false
	}
	codeRanges := codeSpanRanges(fullDraft)
	mdLinkRanges := markdownLinkRanges(fullDraft, codeRanges)
	var b strings.Builder
	var refs []githubMention
	pos := pastedStart
	outRunes := 0
	for _, m := range matches {
		lo, hi := m[0], m[1]
		if lo < pos {
			continue
		}
		if lo >= pastedEnd {
			break
		}
		if offsetInRanges(lo, codeRanges) || offsetInRanges(lo, mdLinkRanges) || inUnclosedInlineCodeSpanOnLine(fullDraft, lo, codeRanges) {
			continue
		}
		if lo > 0 {
			if prevRune, _ := utf8.DecodeLastRuneInString(fullDraft[:lo]); isBareURLLeftDisallowedRune(prevRune) {
				continue
			}
		}
		raw := trimTrailingURLPunctuation(fullDraft[lo:hi])
		if raw == "" {
			continue
		}
		actualHi := lo + len(raw)
		if actualHi > pastedEnd {
			continue
		}
		if actualHi < len(fullDraft) {
			if nextRune, _ := utf8.DecodeRuneInString(fullDraft[actualHi:]); isGitHubTokenRightNeighborRune(nextRune) {
				continue
			}
		}
		parsed, ok := parseGitHubItemURL(raw)
		if !ok {
			continue
		}
		token := parsed.repo + "#" + parsed.number
		if currentRepo != "" && strings.EqualFold(parsed.repo, currentRepo) {
			token = "#" + parsed.number
		}
		gap := fullDraft[pos:lo]
		b.WriteString(gap)
		outRunes += utf8.RuneCountInString(gap)
		start := outRunes
		b.WriteString(token)
		outRunes += utf8.RuneCountInString(token)
		end := outRunes
		pos = actualHi
		rawLink := ""
		if parsed.fullURL != parsed.canonical {
			rawLink = parsed.fullURL
		}
		refs = append(refs, githubMention{
			start:  start,
			end:    end,
			token:  token,
			repo:   parsed.repo,
			url:    parsed.canonical,
			rawURL: rawLink,
		})
	}
	if len(refs) == 0 {
		return pasted, nil, false
	}
	b.WriteString(fullDraft[pos:pastedEnd])
	return b.String(), refs, true
}

func (a *App) pasteGitHubURLs(area *myui.TextAreaElement, pasted string) bool {
	if area == nil || pasted == "" || !strings.Contains(strings.ToLower(pasted), "github.com/") {
		return false
	}
	prevDraft := a.draft.Peek()
	selStart, selEnd := area.TextSelection()
	draftRunes := []rune(prevDraft)
	if selStart < 0 {
		selStart = 0
	}
	if selEnd < selStart {
		selEnd = selStart
	}
	if selStart > len(draftRunes) {
		selStart = len(draftRunes)
	}
	if selEnd > len(draftRunes) {
		selEnd = len(draftRunes)
	}
	prefix := string(draftRunes[:selStart])
	suffix := string(draftRunes[selEnd:])
	currentRepo := a.currentSessionGitHubRepoPeek()
	rewritten, pastedRefs, changed := rewritePastedGitHubURLsInContext(prefix, pasted, suffix, currentRepo)
	if !changed || len(pastedRefs) == 0 {
		return false
	}
	rewrittenRunes := utf8.RuneCountInString(rewritten)
	a.compose.suppressGitHubSync = true
	area.ReplaceText(selStart, selEnd, rewritten)
	a.compose.suppressGitHubSync = false
	nextDraft := a.draft.Peek()
	a.compose.applyGitHubRefsSplice(prevDraft, nextDraft, selStart, selEnd, selStart+rewrittenRunes)

	target := myui.Untrack(a.conversationPanelTarget)
	hostID := target.host
	scope := ""
	if hostID != "" {
		scope = target.scopeKey()
	} else {
		hostID = a.chatTargetHostPeek().ID
	}
	for _, ref := range pastedRefs {
		start := selStart + ref.start
		end := selStart + ref.end
		a.compose.addGitHubRefAt(nextDraft, start, end, ref.token, ref.repo, ref.title, ref.linkURL())
		if hostID != "" {
			a.seedGitHubPreview(hostID, ref.url, ref.repo, ref.title, "")
			a.ensureGitHubPreviewHydrated(githubPreviewMeta{
				hostID:      hostID,
				workspaceID: target.workspace,
				sessionID:   target.parent,
				checkout:    target.dir,
				scope:       scope,
				url:         ref.url,
				repo:        ref.repo,
			})
		}
	}
	return true
}

func (a *App) renderGitHubRefLink(display, rawURL, rawTip string) {
	parsed, ok := parseGitHubItemURL(rawURL)
	if !ok {
		myui.Text(display)
		return
	}
	canonical := parsed.canonical
	targetURL := parsed.fullURL
	repo, title := parseGitHubRefTooltip(rawTip, canonical)
	if rawTip == "" || repo == "" || (strings.EqualFold(repo, parsed.repo) && repo == strings.ToLower(repo) && parsed.repo != strings.ToLower(parsed.repo)) {
		repo = parsed.repo
	}
	shell := a.shellApp()
	target := myui.Untrack(a.conversationPanelTarget)
	hostID := target.host
	scope := ""
	if hostID != "" {
		scope = target.scopeKey()
	} else {
		hostID = a.activeKey.Peek().HostID
	}
	var sig *myui.Signal[githubPreviewEntry]
	cachedRepo := ""
	if hostID != "" {
		sig = shell.githubPreviewSignal(hostID, canonical)
		cachedRepo = sig.Peek().repo
	}
	currentRepo := a.currentSessionGitHubRepoPeek()
	repoPrefix, mainLabel, accessLabel := formatGitHubInlineDisplay(display, parsed, currentRepo, cachedRepo)
	meta := githubPreviewMeta{
		hostID:      hostID,
		workspaceID: target.workspace,
		sessionID:   target.parent,
		checkout:    target.dir,
		scope:       scope,
		url:         canonical,
		repo:        repo,
		title:       title,
	}
	if sig != nil {
		if ctx := myui.Current(); ctx != nil {
			myui.OnCleanup(ctx.After(0, func() {
				a.ensureGitHubPreviewHydrated(meta)
			}))
		}
	}
	chipFont := max(12, textSizeDIP(shell.appPrefs.Peek().TextSize)-0.5)
	resolveState := func() string {
		state := ""
		if sig != nil {
			state = sig.Get().state
		}
		if state == "" && scope != "" && shell.panelSessions != nil {
			if st := shell.panelSessions[scope]; st != nil {
				if stState := st.githubStates.Get()[canonical]; stState != "" && stState != "UNAVAILABLE" {
					state = stState
				}
			}
		}
		return state
	}
	chip := myui.Row().
		Focusable().
		Role(myui.RoleLink).
		Label(accessLabel).
		OnClick(func() { a.openGitHubReference(targetURL) }).
		Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(3.5),
			s.Padding(2, 7.5, 2, 6), s.Margin(3.5, 2),
			s.Radius(rheaRadiusControl),
			s.Background(githubChipBg),
			s.BorderWidth(1), s.BorderColor(githubChipBorder),
			s.Shadow(githubChipShadow),
			s.Hover(s.Background(githubChipHoverBg), s.BorderColor(githubChipHoverBorder), s.Shadow(githubChipHoverShadow)),
			s.Pressed(s.Background(githubChipPressedBg)),
			s.Cursor(s.CursorPointer),
			s.MaxWidth(s.Percent(100)),
		)
	chip.Children(func() {
		myui.DynamicOn(resolveState, func(state string) {
			ic, fg := githubStatusStyle(canonical, state)
			glyph(ic, githubInlineIconSize, fg)
		})
		// Anchor the chip's inline baseline to its text child rather than the leading SVG icon
		// so chip labels sit on the exact same typographic baseline as surrounding RichText.
		if repoPrefix != "" {
			prefixGap := float32(1.5)
			if !strings.HasPrefix(mainLabel, "#") {
				prefixGap = 4
			}
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Baseline), s.AlignSelf(s.Baseline), s.Gap(prefixGap), s.MinWidth(0)).Children(func() {
				myui.Text(repoPrefix).Style(
					s.FontSize(chipFont), s.LineHeight(1.22), s.TextColor(colTextTertiary), s.NoWrap(true), s.NoShrink(true),
				)
				myui.Text(mainLabel).Style(
					s.FontSize(chipFont), s.LineHeight(1.22), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.MaxLines(1), s.MinWidth(0),
				)
			})
		} else {
			myui.Text(mainLabel).Style(
				s.AlignSelf(s.Baseline), s.FontSize(chipFont), s.LineHeight(1.22), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.MaxLines(1), s.MinWidth(0),
			)
		}
	})
	a.attachGitHubPreviewCard(chip, meta, myui.SideTop, s.Start, func() { a.openGitHubReference(targetURL) })
}

// chatGitHubMarkdown unifies GitHub Issue/PR links in assistant Markdown replies
// with the same lightweight inline chip and hover preview card used in user
// messages, while leaving regular links and inline code untouched.
type chatGitHubMarkdown struct {
	a    *App
	math *chatMath
}

func newChatGitHubMarkdown(a *App, math *chatMath) *chatGitHubMarkdown {
	return &chatGitHubMarkdown{a: a, math: math}
}

func effectiveMarkdownTheme(shell *App) markdown.Theme {
	var th markdown.Theme
	if shell != nil && shell.ctx != nil {
		if def := markdown.DefaultTheme(myui.Untrack(shell.ctx.Theme)); def != nil {
			th = *def
		}
	} else if def := markdown.DefaultTheme(nil); def != nil {
		th = *def
	}
	if shell != nil && shell.mdOpts.Theme != nil {
		ov := shell.mdOpts.Theme
		if ov.Font != "" {
			th.Font = ov.Font
		}
		if ov.FontSize > 0 {
			th.FontSize = ov.FontSize
		}
		if ov.LineHeight > 0 {
			th.LineHeight = ov.LineHeight
		}
		if ov.CodeFont != "" {
			th.CodeFont = ov.CodeFont
		}
		if ov.CodeSize > 0 {
			th.CodeSize = ov.CodeSize
		}
		if ov.InlineCodeSize > 0 {
			th.InlineCodeSize = ov.InlineCodeSize
		}
		if ov.CodeBackground.IsSet() {
			th.CodeBackground = ov.CodeBackground
		}
		if ov.Code.IsSet() {
			th.Code = ov.Code
		}
		if ov.Link.IsSet() {
			th.Link = ov.Link
		}
		if ov.Text.IsSet() {
			th.Text = ov.Text
		}
		if ov.Muted.IsSet() {
			th.Muted = ov.Muted
		}
		if ov.StrongWeight != 0 {
			th.StrongWeight = ov.StrongWeight
		}
		if ov.LinkWeight != 0 {
			th.LinkWeight = ov.LinkWeight
		}
	}
	if th.FontSize <= 0 {
		th.FontSize = baseFontSize()
	}
	if th.LineHeight <= 0 {
		th.LineHeight = 1.48
	}
	if th.InlineCodeSize <= 0 {
		th.InlineCodeSize = 0.875
	}
	if th.CodeFont == "" {
		th.CodeFont = "monospace"
	}
	if th.StrongWeight == 0 {
		th.StrongWeight = s.Semibold
	}
	return th
}

func paragraphHasGitHubLink(d *parser.Document, i int) bool {
	if d.Block(i).Kind != parser.Paragraph {
		return false
	}
	in := d.Inlines(i)
	for k := 0; k < len(in); k++ {
		if in[k].Kind == parser.Link && !in[k].Pending {
			if _, ok := parseGitHubItemURL(in[k].Dest); ok {
				return true
			}
		}
	}
	return false
}

type mdInlineStyle struct {
	weight s.Weight
	italic bool
	strike bool
}

func (st mdInlineStyle) textAttr() s.Attr {
	var attrs []s.Attr
	if st.weight != 0 {
		attrs = append(attrs, s.FontWeight(st.weight))
	}
	if st.italic {
		attrs = append(attrs, s.Italic(true))
	}
	if st.strike {
		attrs = append(attrs, s.Strikethrough(true))
	}
	if len(attrs) == 0 {
		return s.Of()
	}
	return s.Of(attrs...)
}

func (g *chatGitHubMarkdown) block(d *parser.Document, i int) bool {
	if !paragraphHasGitHubLink(d, i) {
		return false
	}
	in := d.Inlines(i)
	th := effectiveMarkdownTheme(g.a.shellApp())
	paraAttrs := []s.Attr{s.FontSize(th.FontSize), s.LineHeight(max(th.LineHeight, 1.65)), s.Width(s.Fill)}
	if th.Font != "" {
		paraAttrs = append(paraAttrs, s.Font(th.Font))
	}
	if th.Text.IsSet() {
		paraAttrs = append(paraAttrs, s.TextColor(th.Text))
	}
	myui.RichText(func() {
		g.renderInlines(in, 0, len(in), th, mdInlineStyle{})
	}).Style(s.Of(paraAttrs...))
	return true
}

func (g *chatGitHubMarkdown) renderInlines(in []parser.Inline, from, to int, th markdown.Theme, st mdInlineStyle) {
	for k := from; k < to; k = in[k].Next {
		n := &in[k]
		switch n.Kind {
		case parser.Text:
			el := myui.Text(n.Text)
			if attr := st.textAttr(); attr != (s.Attr{}) {
				el.Style(attr)
			}
		case parser.SoftBreak:
			myui.Text(" ")
		case parser.LineBreak:
			myui.Text("\n")
		case parser.Strong:
			next := st
			next.weight = th.StrongWeight
			g.renderInlines(in, k+1, n.Next, th, next)
		case parser.Emphasis:
			next := st
			next.italic = true
			g.renderInlines(in, k+1, n.Next, th, next)
		case parser.Strikethrough:
			next := st
			next.strike = true
			g.renderInlines(in, k+1, n.Next, th, next)
		case parser.Code:
			codeSize := th.FontSize * th.InlineCodeSize
			codeAttrs := []s.Attr{
				s.Font(th.CodeFont),
				s.FontSize(codeSize),
				s.Radius(max(3, codeSize/4)),
				s.Padding(0, 3),
				s.Margin(0, 2),
			}
			if th.CodeBackground.IsSet() {
				codeAttrs = append(codeAttrs, s.Background(th.CodeBackground))
			}
			if th.Code.IsSet() {
				codeAttrs = append(codeAttrs, s.TextColor(th.Code))
			}
			myui.Text(n.Text).Style(s.Of(codeAttrs...))
		case parser.Link:
			label := parser.PlainText(in[k+1 : n.Next])
			if !n.Pending {
				if _, ok := parseGitHubItemURL(n.Dest); ok {
					g.a.renderGitHubRefLink(label, n.Dest, n.Title)
					continue
				}
			}
			if label == "" {
				label = n.Dest
			}
			dest := n.Dest
			linkAttrs := []s.Attr{
				s.TextColor(th.Link),
				s.Hover(s.Underline(true)),
				s.UnderlineOffset(2),
				s.Cursor(s.CursorPointer),
			}
			if th.LinkWeight != 0 {
				linkAttrs = append(linkAttrs, s.FontWeight(th.LinkWeight))
			}
			if attr := st.textAttr(); attr != (s.Attr{}) {
				linkAttrs = append(linkAttrs, attr)
			}
			el := myui.Link(label, "").Label(label).Style(s.Of(linkAttrs...)).OnClick(func() {
				g.a.openMarkdownLink(dest)
			})
			tip := n.Title
			if tip == "" && !n.Auto && !n.Pending && dest != "" && !strings.HasPrefix(dest, "#") {
				tip = dest
			}
			if tip != "" {
				el.Tooltip(tip)
			}
		case parser.Image:
			alt := parser.PlainText(in[k+1 : n.Next])
			if alt == "" {
				alt = "image"
			}
			myui.Text("[" + alt + "]").Style(s.TextColor(th.Muted))
		case parser.Math:
			if g.math != nil {
				if obj, ok := g.math.inlineObject(n.Text, th.FontSize); ok && obj.Width > 0 {
					w, h, depth, draw := obj.Width, max(obj.Height, 0), max(obj.Depth, 0), obj.Draw
					boxAttrs := []s.Attr{s.Width(w), s.Height(h + depth), s.NoShrink(true)}
					if depth > 0 {
						boxAttrs = append(boxAttrs, s.BaselineShift(-depth))
					}
					myui.Box().Style(s.Of(boxAttrs...)).Draw(func(p *myui.Painter, r myui.Rect) {
						if draw != nil {
							draw(p, r)
						}
					})
					continue
				}
			}
			myui.Text(n.Text).Style(s.Font(th.CodeFont), s.FontSize(th.FontSize*th.CodeSize), s.TextColor(th.Muted))
		case parser.HTML:
			myui.Text(n.Text)
		case parser.FootnoteRef:
			myui.Text("["+n.Text+"]").Style(s.FontSize(th.FontSize*0.75), s.TextColor(th.Link))
		case parser.Mention, parser.Reference:
			el := myui.Text(n.Text)
			if attr := st.textAttr(); attr != (s.Attr{}) {
				el.Style(attr)
			}
		}
	}
}

// linkIcon provides a semantic Issue/PR icon for GitHub links appearing inside
// blocks not claimed by Paragraph block rendering (such as headings or tables).
func (g *chatGitHubMarkdown) linkIcon(dest string, size float32) (markdown.InlineObject, bool) {
	parsed, ok := parseGitHubItemURL(dest)
	if !ok {
		return markdown.InlineObject{}, false
	}
	shell := g.a.shellApp()
	target := myui.Untrack(g.a.conversationPanelTarget)
	hostID := target.host
	scope := ""
	if hostID != "" {
		scope = target.scopeKey()
	} else {
		hostID = g.a.activeKey.Peek().HostID
	}
	state := ""
	if hostID != "" {
		state = shell.githubPreviewSignal(hostID, parsed.canonical).Peek().state
	}
	if state == "" && scope != "" && shell.panelSessions != nil {
		if st := shell.panelSessions[scope]; st != nil {
			if stState := st.githubStates.Peek()[parsed.canonical]; stState != "" && stState != "UNAVAILABLE" {
				state = stState
			}
		}
	}
	ic, fg := githubStatusStyle(parsed.canonical, state)
	iconSize := max(11, min(size*0.9, 14))
	return markdown.InlineObject{
		Width:  iconSize + 3,
		Height: iconSize * 0.85,
		Depth:  iconSize * 0.15,
		Draw: func(p *myui.Painter, r myui.Rect) {
			p.Icon(ic, myui.Rect{X: r.X, Y: r.Y + (r.H-iconSize)/2, W: iconSize, H: iconSize}, fg)
		},
	}, true
}

// preview renders the shared GitHub preview card for GitHub links inside
// headings or table cells where Markdown's native Preview tooltip hook runs.
func (g *chatGitHubMarkdown) preview(dest string) func(tip myui.Element) {
	parsed, ok := parseGitHubItemURL(dest)
	if !ok {
		return nil
	}
	target := myui.Untrack(g.a.conversationPanelTarget)
	hostID := target.host
	scope := ""
	if hostID != "" {
		scope = target.scopeKey()
	} else {
		hostID = g.a.activeKey.Peek().HostID
	}
	meta := githubPreviewMeta{
		hostID:      hostID,
		workspaceID: target.workspace,
		sessionID:   target.parent,
		checkout:    target.dir,
		scope:       scope,
		url:         parsed.canonical,
		repo:        parsed.repo,
	}
	return func(tip myui.Element) {
		g.a.renderGitHubPreviewCardBody(tip, meta, myui.SideTop, nil, nil)
	}
}
