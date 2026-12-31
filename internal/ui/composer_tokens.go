package ui

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

// Chat tokens are self-delimiting. Provider commands, paths, and GitHub #N / owner/repo#N references complete on whitespace.
var completedReference = regexp.MustCompile(`(^|[\s(\[{>])(?:(@「[^」\n]+」)|(@(?:"(?:[^"\\\n]|\\.)+"|[^\s]+)|\$[\pL_][\pL\pN._:-]*|/[\pL][\pL\pN._:-]*|(?:[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9_.-]{1,100})?#[1-9][0-9]{0,9})[ \t])`)

type referenceRange struct {
	start, end, after int
	file              string
	chat              bool
	github            bool
	ghTracked         bool
	ghURL             string
}

func referenceRanges(text string) []referenceRange {
	if !strings.ContainsAny(text, "@$/#") {
		return nil
	}
	var refs []referenceRange
	offset, pos := 0, 0
	for offset < len(text) {
		m := completedReference.FindStringSubmatchIndex(text[offset:])
		if m == nil {
			break
		}
		group := 4
		if m[4] < 0 {
			group = 6
		}
		lo, hi := offset+m[group], offset+m[group+1]
		start := pos + utf8.RuneCountInString(text[offset:lo])
		end := start + utf8.RuneCountInString(text[lo:hi])
		if !strings.ContainsAny(text[:lo], "`~") || !inCodeFence(text[:lo]) {
			tok := text[lo:hi]
			ref := referenceRange{start: start, end: end, after: end, chat: group == 4}
			if hi < len(text) && (text[hi] == ' ' || text[hi] == '\t') {
				ref.after++
			}
			if text[lo] == '@' {
				ref.file = strings.Trim(text[lo+1:hi], "\"")
			} else if strings.ContainsRune(tok, '#') {
				ref.github = true
			}
			refs = append(refs, ref)
		}
		offset, pos = hi, end
	}
	return refs
}

const (
	chipPad            = 4
	githubChipPadX     = 15
	githubChipRightPad = 7
	githubChipIconSize = 11.5
)

func refPadX(ref referenceRange) float32 {
	if ref.ghTracked {
		return githubChipPadX
	}
	return chipPad
}

// githubTokenSplit returns the rune offset of '#' inside text[start:end], or
// start when the token begins with '#' (same-repo #N).
func githubTokenSplit(text []rune, start, end int) int {
	for i := start; i < end; i++ {
		if text[i] == '#' {
			return i
		}
	}
	return start
}

// measureComposerSpanWidth measures text[from:to] using the exact font weights
// applied by TextRanges (Regular for plain text and cross-repo owner/repo
// prefixes, Medium for the #N number of tracked GitHub chips) so multi-chip
// DrawOver coordinates stay aligned without cumulative drift.
func measureComposerSpanWidth(p *myui.Painter, text []rune, from, to int, refs []referenceRange) float32 {
	if from >= to {
		return 0
	}
	regular := s.FontSize(14)
	medium := s.Of(s.FontSize(14), s.FontWeight(s.Medium))
	var w float32
	cur := from
	for _, rf := range refs {
		if !rf.ghTracked || rf.end <= cur {
			continue
		}
		if rf.start >= to {
			break
		}
		medStart := max(githubTokenSplit(text, rf.start, rf.end), cur)
		medEnd := min(rf.end, to)
		if medStart > cur {
			w += p.ShapeText(string(text[cur:medStart]), regular, 0).Width
		}
		if medEnd > medStart {
			w += p.ShapeText(string(text[medStart:medEnd]), medium, 0).Width
			cur = medEnd
		}
	}
	if cur < to {
		w += p.ShapeText(string(text[cur:to]), regular, 0).Width
	}
	return w
}

func mergeComposerReferenceRanges(draft string, chats []chatMention, ghRefs []githubMention) []referenceRange {
	ranges := referenceRanges(draft)
	runes := []rune(draft)
	var out []referenceRange
	for _, r := range ranges {
		if r.chat && !slices.ContainsFunc(chats, func(ref chatMention) bool { return ref.token == "@"+r.file }) {
			// Plain typed @「...」 that was never selected as a chat mention stays plain text.
			continue
		}
		if r.github && slices.ContainsFunc(ghRefs, func(gm githubMention) bool {
			return gm.start < r.end && gm.end > r.start
		}) {
			continue
		}
		out = append(out, r)
	}
	for _, gm := range ghRefs {
		if !isValidGitHubMentionInRunes(runes, gm) {
			continue
		}
		after := gm.end
		if after < len(runes) && (runes[after] == ' ' || runes[after] == '\t') {
			after++
		}
		out = append(out, referenceRange{
			start:     gm.start,
			end:       gm.end,
			after:     after,
			github:    true,
			ghTracked: true,
			ghURL:     gm.url,
		})
	}
	slices.SortFunc(out, func(a, b referenceRange) int {
		if a.start != b.start {
			return a.start - b.start
		}
		return a.end - b.end
	})
	return out
}

func composerReferencesExtraWidth(draft string, ghRefs []githubMention) float32 {
	var extra float32
	for _, r := range mergeComposerReferenceRanges(draft, nil, ghRefs) {
		extra += 2 * refPadX(r)
	}
	return extra
}

func (a *App) bindReferences(area *myui.TextAreaElement) func(myui.TextKey) bool {
	refs := myui.NewMemoFunc(func() []referenceRange {
		return mergeComposerReferenceRanges(a.draft.Get(), a.compose.chats.Get(), a.compose.githubRefs.Get())
	}, nil)
	area.TextRanges(func() []myui.TextRange {
		draftRunes := []rune(a.draft.Get())
		var out []myui.TextRange
		for _, ref := range refs.Get() {
			if ref.ghTracked {
				// Reserve left icon space via PaddingX without TextRange drawing a symmetric box;
				// DrawOver paints the tightly proportioned 5 DIP neutral chip + semantic status icon.
				out = append(out, myui.TextRange{
					Start:    ref.start,
					End:      ref.end,
					PaddingX: githubChipPadX,
					Color:    s.Palette.Text,
				})
				if ref.start >= 0 && ref.end <= len(draftRunes) {
					split := githubTokenSplit(draftRunes, ref.start, ref.end)
					if split > ref.start {
						out = append(out, myui.TextRange{
							Start: ref.start,
							End:   split,
							Color: colTextTertiary,
						})
					}
					if split < ref.end {
						out = append(out, myui.TextRange{
							Start:  split,
							End:    ref.end,
							Color:  s.Palette.Text,
							Weight: s.Medium,
						})
					}
				}
				continue
			}
			box := myui.TextRange{Start: ref.start, End: ref.end, PaddingX: chipPad, Radius: 5, Background: colRowSelected}
			if ref.chat {
				box.Background = chatBackground
				box.Radius = chatRadius
			}
			if ref.github {
				box.Color = colAccentTint
			} else if ref.file == "" {
				box.Color = s.LightDark(s.RGB(51, 84, 177), s.RGB(162, 190, 255))
			}
			out = append(out, box)
			if ref.file != "" {
				out = append(out, myui.TextRange{Start: ref.start, End: ref.start + 1, Color: s.RGBA(0, 0, 0, 1.0/255)})
			}
		}
		return out
	})
	lines := area.TrackLines()
	myui.Effect(func() {
		list := refs.Get()
		lines.Get()
		shell := a.shellApp()
		hostID := a.chatTargetHostPeek().ID
		if hostID != "" {
			for _, ref := range list {
				if ref.ghTracked && ref.ghURL != "" {
					shell.githubPreviewSignal(hostID, ref.ghURL).Get()
				}
			}
		}
		area.Repaint()
	})
	area.DrawOver(func(p *myui.Painter, r myui.Rect) {
		list := refs.Peek()
		if len(list) == 0 || area.Composing() {
			return
		}
		layout := lines.Peek()
		if layout.Count() == 0 {
			return
		}
		text := []rune(a.draft.Peek())
		shell := a.shellApp()
		hostID := a.chatTargetHostPeek().ID
		line, base, prior := 0, 0, 0
		p.Clip(r, 0, func() {
			for idx, ref := range list {
				if ref.end > len(text) {
					return
				}
				for i := prior; i < ref.start; i++ {
					if text[i] == '\n' {
						line++
						base = i + 1
					}
				}
				prior = ref.end
				if line >= layout.Count() {
					return
				}
				if ref.file == "" && !ref.ghTracked {
					continue
				}
				rows := layout.Rows(line)
				if len(rows) == 0 {
					continue
				}
				row := 0
				for row+1 < len(rows) && base+rows[row+1] <= ref.start {
					row++
				}
				from := base + rows[row]
				h := (layout.Top(line+1) - layout.Top(line)) / float32(len(rows))
				if h <= 0 {
					continue
				}
				y := r.Y + layout.Origin.Y + layout.Top(line) + float32(row)*h - layout.ScrollY
				if y+h < r.Y || y > r.Y+r.H {
					continue
				}
				x := r.X + layout.Origin.X - layout.ScrollX + refPadX(ref)
				if from < ref.start {
					x += measureComposerSpanWidth(p, text, from, ref.start, list[:idx])
				}
				for i := idx - 1; i >= 0 && list[i].end > from; i-- {
					prevPad := refPadX(list[i])
					x += prevPad
					if list[i].start >= from {
						x += prevPad
					}
				}
				if ref.ghTracked {
					state := ""
					if hostID != "" && ref.ghURL != "" {
						state = shell.githubPreviewSignal(hostID, ref.ghURL).Peek().state
					}
					rowEnd := row
					for rowEnd+1 < len(rows) && base+rows[rowEnd+1] < ref.end {
						rowEnd++
					}
					if rowEnd == row {
						tokW := measureComposerSpanWidth(p, text, ref.start, ref.end, list[idx:idx+1])
						boxH := min(max(h-5, 20), float32(22))
						boxY := y + (h-boxH)/2
						boxRect := myui.Rect{
							X: x - githubChipPadX,
							Y: boxY,
							W: githubChipPadX + tokW + githubChipRightPad,
							H: boxH,
						}
						p.Fill(boxRect, githubComposerChipBg, rheaRadiusControl)
						p.Border(boxRect, githubChipBorder, 1, rheaRadiusControl)
						p.Line(
							boxRect.X+rheaRadiusControl, boxRect.Y+boxRect.H+0.5,
							boxRect.X+boxRect.W-rheaRadiusControl, boxRect.Y+boxRect.H+0.5,
							1, githubComposerChipShadow,
						)
					}
					ic, fg := githubStatusStyle(ref.ghURL, state)
					iconX := x - githubChipIconSize - 0.5
					iconY := y + (h-githubChipIconSize)/2
					p.Icon(ic, myui.Rect{X: iconX, Y: iconY, W: githubChipIconSize, H: githubChipIconSize}, fg)
					continue
				}
				size := float32(12)
				icon := icFile
				if ref.chat {
					icon = icChat
					size = chatIconSize
				} else if strings.HasSuffix(ref.file, "/") {
					icon = icFolder
				}
				p.Icon(icon, myui.Rect{X: x, Y: y + (h-size)/2, W: size, H: size}, colTextSecondary)
			}
		})
	})
	return func(k myui.TextKey) bool {
		if k.Mods != 0 || k.Key != myui.KeyBackspace && k.Key != myui.KeyDelete && k.Key != myui.KeyLeft && k.Key != myui.KeyRight {
			return false
		}
		l, h := area.TextSelection()
		if l != h {
			return false
		}
		for _, ref := range refs.Peek() {
			switch {
			case k.Key == myui.KeyBackspace && l == ref.after, k.Key == myui.KeyDelete && l == ref.start:
				area.ReplaceText(ref.start, ref.after, "")
				return true
			case k.Key == myui.KeyLeft && l == ref.after:
				area.SetTextSelection(ref.start, ref.start)
				return true
			case k.Key == myui.KeyRight && l == ref.start:
				area.SetTextSelection(ref.after, ref.after)
				return true
			}
		}
		return false
	}
}
