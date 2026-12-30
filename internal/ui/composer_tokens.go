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

const chipPad = 4

func (a *App) bindReferences(area *myui.TextAreaElement) func(myui.TextKey) bool {
	refs := myui.NewMemoFunc(func() []referenceRange {
		ranges := referenceRanges(a.draft.Get())
		chats := a.compose.chats.Get()
		out := ranges[:0]
		for _, r := range ranges {
			if r.chat && !slices.ContainsFunc(chats, func(ref chatMention) bool { return ref.token == "@"+r.file }) {
				// Plain typed @「...」 that was never selected as a chat mention stays plain text.
				continue
			}
			out = append(out, r)
		}
		return out
	}, nil)
	area.TextRanges(func() []myui.TextRange {
		var out []myui.TextRange
		for _, ref := range refs.Get() {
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
		refs.Get()
		lines.Get()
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
				if ref.file == "" {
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
				x := r.X + layout.Origin.X - layout.ScrollX + chipPad
				if from < ref.start {
					x += p.ShapeText(string(text[from:ref.start]), s.FontSize(14), 0).Width
				}
				for i := idx - 1; i >= 0 && list[i].end > from; i-- {
					x += chipPad
					if list[i].start >= from {
						x += chipPad
					}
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
