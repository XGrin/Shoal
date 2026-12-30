package ui

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

const (
	maxTrackedGitHubRefs    = 64
	maxGitHubTitleRunes     = 160
	maxGitHubPreviewEntries = 128
	githubPreviewOpenDelay  = 240 * time.Millisecond
	githubPreviewCloseDelay = 200 * time.Millisecond
	githubPreviewCardWidth  = 336
	githubPreviewMaxLabels  = 4
)

var (
	githubKindIssueLabel = [2]string{"Issue", "Issue"}
	githubKindPRLabel    = [2]string{"PR", "PR"}
)

// githubMention tracks a single completion-selected GitHub Issue/PR reference
// at its exact rune span [start, end) in the composer draft.
type githubMention struct {
	start int
	end   int
	token string
	repo  string
	title string
	url   string
}

type githubPreviewKey struct {
	hostID string
	url    string
}

type githubPreviewEntry struct {
	repo    string
	title   string
	state   string
	item    *protocol.GitHubItem
	fetched time.Time
	loading bool
}

var (
	githubRefLink           = regexp.MustCompile(`\[((?:[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9_.-]{1,100})?#[1-9][0-9]{0,9})\]\((https://github\.com/[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9_.-]{1,100}/(?:issues|pull)/[1-9][0-9]{0,9})(?:[ \t]+"((?:[^"\\\r\n]|\\.)*)")?\)`)
	escapeGitHubLinkTitle   = strings.NewReplacer("\\", "\\\\", "\"", "\\\"")
	unescapeGitHubLinkTitle = strings.NewReplacer("\\\"", "\"", "\\\\", "\\")
)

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
	tip := githubRefTooltip(ref.repo, ref.title, ref.url)
	if tip == "" {
		return "[" + ref.token + "](" + ref.url + ")"
	}
	return "[" + ref.token + "](" + ref.url + " \"" + escapeGitHubLinkTitle.Replace(tip) + "\")"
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
	canonical, err := protocol.GitHubURL(rawURL)
	c.githubRefsDraft = draft
	if token == "" || err != nil {
		return
	}
	repo = strings.TrimSpace(repo)
	if repo == "" {
		repo = githubRepoFromCanonicalURL(canonical)
	}
	ref := githubMention{
		start: start,
		end:   end,
		token: token,
		repo:  repo,
		title: clipGitHubRefTitle(title, maxGitHubTitleRunes),
		url:   canonical,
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
	var existingLinks [][2]int
	if strings.Contains(draft, "](") {
		for _, m := range chatLink.FindAllStringIndex(draft, -1) {
			existingLinks = append(existingLinks, [2]int{m[0], m[1]})
		}
		for _, m := range githubRefLink.FindAllStringIndex(draft, -1) {
			existingLinks = append(existingLinks, [2]int{m[0], m[1]})
		}
		slices.SortFunc(existingLinks, func(a, b [2]int) int {
			if a[0] != b[0] {
				return a[0] - b[0]
			}
			return a[1] - b[1]
		})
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
		canonical, err := protocol.GitHubURL(text[m[4]:m[5]])
		if err != nil {
			continue
		}
		token := text[m[2]:m[3]]
		rawTip := ""
		if m[6] >= 0 {
			rawTip = unescapeGitHubLinkTitle.Replace(text[m[6]:m[7]])
		}
		repo, title := parseGitHubRefTooltip(rawTip, canonical)
		gap := text[pos:m[0]]
		b.WriteString(gap)
		outRunes += utf8.RuneCountInString(gap)
		start := outRunes
		b.WriteString(token)
		outRunes += utf8.RuneCountInString(token)
		end := outRunes
		pos = m[1]
		refs = append(refs, githubMention{
			start: start,
			end:   end,
			token: token,
			repo:  repo,
			title: title,
			url:   canonical,
		})
	}
	if len(refs) == 0 {
		return text, nil
	}
	b.WriteString(text[pos:])
	return b.String(), refs
}

func (a *App) openGitHubReference(canonical string) {
	shell := a.shellApp()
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
			shell.panelSessionFor(scope).openGitHub(canonical)
			shell.showInspector(mode)
			return
		}
	}
	shell.openWebLink(canonical)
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
	cur.loading = false
	if t := strings.TrimSpace(item.Title); t != "" {
		cur.title = t
	}
	if st := githubStatus(item.State, item.StateReason, item.IsDraft); st != "" {
		cur.state = st
	}
	sig.Set(cur)
}

func (a *App) ensureGitHubPreviewLoaded(meta githubPreviewMeta) {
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
	if cur.title == "" {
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
				if latest.loading {
					latest.loading = false
					sig.Set(latest)
				}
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

type githubPreviewMeta struct {
	hostID      string
	workspaceID string
	sessionID   string
	checkout    string
	scope       string
	url         string
	repo        string
	title       string
	state       string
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
	switch result {
	case checkPassed:
		icon, color = issueDoneIcon, s.Palette.Success
		text = [2]string{
			fmt.Sprintf("%d 项检查通过", len(checks)),
			fmt.Sprintf("%d/%d checks passed", passed, len(checks)),
		}[lang]
	case checkFailed:
		icon, color = icClose, s.Palette.Danger
		text = [2]string{
			fmt.Sprintf("%d 项检查失败 · %d/%d 通过", failed, passed, len(checks)),
			fmt.Sprintf("%d failed · %d/%d passed", failed, passed, len(checks)),
		}[lang]
	case checkPending:
		icon, color = icClock, s.Palette.Warning
		text = [2]string{
			fmt.Sprintf("检查运行中 · %d/%d 通过", passed, len(checks)),
			fmt.Sprintf("Checks running · %d/%d passed", passed, len(checks)),
		}[lang]
	default:
		icon, color = icMinus, colTextTertiary
		text = [2]string{
			fmt.Sprintf("%d/%d 项检查通过", passed, len(checks)),
			fmt.Sprintf("%d/%d checks passed", passed, len(checks)),
		}[lang]
	}
	return icon, color, text, true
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
						open.Set(false)
						onOpen()
					})
				}
			} else if cached.loading {
				myui.Column().Style(s.Width(s.Fill), s.Gap(6), s.Padding(2, 0)).Children(func() {
					rheaSkeletonBar(272, 13)
					rheaSkeletonBar(184, 13)
				})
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
						myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5)).Children(func() {
							glyph(ic, 12, fg)
							myui.Text(summary).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.MaxLines(1), s.MinWidth(0))
						})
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

func (a *App) renderGitHubRefLink(display, canonical, rawTip string) {
	repo, title := parseGitHubRefTooltip(rawTip, canonical)
	target := myui.Untrack(a.conversationPanelTarget)
	hostID := target.host
	scope := ""
	if hostID != "" {
		scope = target.scopeKey()
	} else {
		hostID = a.activeKey.Peek().HostID
	}
	link := myui.Link(display, "").
		Label(display).
		OnClick(func() { a.openGitHubReference(canonical) }).
		Style(
			s.TextColor(colAccentTint),
			s.FontWeight(s.Medium),
			s.Padding(1, 5),
			s.Margin(0, 1),
			s.Radius(rheaRadiusKeycap),
			s.Background(colAccentTint.Alpha(0.08)),
			s.Hover(s.Background(colAccentTint.Alpha(0.15)), s.Underline(true)),
			s.UnderlineOffset(2),
		)
	a.attachGitHubPreviewCard(link, githubPreviewMeta{
		hostID:      hostID,
		workspaceID: target.workspace,
		sessionID:   target.parent,
		checkout:    target.dir,
		scope:       scope,
		url:         canonical,
		repo:        repo,
		title:       title,
	}, myui.SideTop, s.Start, func() { a.openGitHubReference(canonical) })
}
