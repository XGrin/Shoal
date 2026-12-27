package ui

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"
	"unicode"

	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

const (
	maxMathCacheEntries = 256
	maxMathNestingDepth = 32
	maxMathInputLen     = 8192
)

var (
	errMathEmpty     = errors.New("empty LaTeX expression")
	errMathSyntax    = errors.New("invalid LaTeX syntax")
	errMathOversized = errors.New("LaTeX expression too large")
)

type mathCacheKey struct {
	tex     string
	sizeQ   int
	display bool
}

type chatMath struct {
	a        *App
	fontSize float32
	mu       sync.Mutex
	entries  map[mathCacheKey]*mathBox
	order    []mathCacheKey
}

func newChatMath(a *App, fontSize float32) *chatMath {
	if fontSize <= 0 {
		fontSize = baseFontSize()
	}
	return &chatMath{
		a:        a,
		fontSize: fontSize,
		entries:  make(map[mathCacheKey]*mathBox),
	}
}

func (m *chatMath) lookupOrLayout(tex string, size float32, display bool) (*mathBox, error) {
	if size <= 0 {
		size = m.fontSize
	}
	key := mathCacheKey{
		tex:     tex,
		sizeQ:   int(math.Round(float64(size * 10))),
		display: display,
	}
	m.mu.Lock()
	if box, ok := m.entries[key]; ok {
		m.mu.Unlock()
		return box, nil
	}
	m.mu.Unlock()

	node, err := parseLatex(tex)
	if err != nil {
		return nil, err
	}
	box := layoutMath(node, size, display)
	if box == nil || box.width <= 0 || box.ascent+box.descent <= 0 {
		return nil, errMathSyntax
	}

	m.mu.Lock()
	if _, exists := m.entries[key]; !exists {
		m.entries[key] = box
		m.order = append(m.order, key)
		for len(m.order) > maxMathCacheEntries {
			evict := m.order[0]
			m.order = m.order[1:]
			delete(m.entries, evict)
		}
	}
	m.mu.Unlock()
	return box, nil
}

func (m *chatMath) inlineObject(tex string, size float32) (markdown.InlineObject, bool) {
	box, err := m.lookupOrLayout(tex, size, false)
	if err != nil || box == nil {
		return markdown.InlineObject{}, false
	}
	return markdown.InlineObject{
		Width:  box.width,
		Height: box.ascent,
		Depth:  box.descent,
		Draw: func(p *myui.Painter, r myui.Rect) {
			box.draw(p, r.X, r.Y+box.ascent, mathInkColor(p))
		},
	}, true
}

func (m *chatMath) displayBlock(tex string) {
	a := m.a
	showSource := myui.NewSignal(false)
	copied := myui.NewSignal(false)
	c := myui.Current()
	var cancelCopy func()
	myui.OnCleanup(func() {
		if cancelCopy != nil {
			cancelCopy()
		}
	})

	boxEl := myui.Column().Style(
		s.Background(colSurfaceSubtle),
		s.BorderWidth(1),
		s.BorderColor(colHairline),
		s.Radius(rheaRadiusField),
		s.Overflow(s.Clip),
	).Role(myui.RoleGroup).Label("LaTeX math")

	boxEl.Children(func() {
		myui.Row().Style(
			s.Align(s.Center),
			s.Padding(5, 6, 4, 12),
			s.Gap(6),
		).Children(func() {
			myui.Text("LaTeX").Style(s.FontSize(12), s.TextColor(colTextSecondary)).Unselectable()
			myui.Spacer()
			toggle := myui.Row().Style(
				s.Align(s.Center),
				s.Padding(3, 7),
				s.Radius(5),
				s.Gap(4),
				s.Cursor(s.CursorPointer),
				s.TextColor(colTextSecondary),
				s.FontSize(12),
				s.Hover(s.Background(colRowHover)),
			).Role(myui.RoleButton).Focusable().OnClick(func() {
				showSource.Set(!showSource.Peek())
			})
			toggle.Children(func() {
				myui.Show(showSource.Get, func() {
					glyph(icEye, 13, colTextSecondary)
				}, func() {
					glyph(icCode, 13, colTextSecondary)
				})
				myui.Text(func() string {
					lang := a.lang.Get()
					if showSource.Get() {
						return [2]string{"预览", "Preview"}[lang]
					}
					return [2]string{"源码", "Source"}[lang]
				})
			})

			copyBtn := myui.Row().Style(
				s.Align(s.Center),
				s.Padding(3, 7),
				s.Radius(5),
				s.Gap(4),
				s.Cursor(s.CursorPointer),
				s.TextColor(colTextSecondary),
				s.FontSize(12),
				s.Hover(s.Background(colRowHover)),
			).Role(myui.RoleButton).Label("Copy LaTeX").Focusable().OnClick(func() {
				if c == nil {
					return
				}
				c.WriteClipboard(tex)
				announceStatus(c, a.strPeek().Copied)
				copied.Set(true)
				if cancelCopy != nil {
					cancelCopy()
				}
				cancelCopy = c.After(2*time.Second, func() { copied.Set(false) })
			})
			copyBtn.Children(func() {
				myui.Show(copied.Get, func() {
					glyph(icCheck, 13, colTextSecondary)
				}, func() {
					glyph(icCopy, 13, colTextSecondary)
				})
				myui.Text(func() string {
					lang := a.lang.Get()
					if copied.Get() {
						return [2]string{"已复制", "Copied"}[lang]
					}
					return [2]string{"复制", "Copy"}[lang]
				})
			})
		})

		myui.Show(showSource.Get, func() {
			renderMathSourceBody(tex, m.fontSize)
		}, func() {
			layoutBox, err := m.lookupOrLayout(tex, m.fontSize*1.2, true)
			if err != nil || layoutBox == nil {
				myui.Column().Style(s.Width(s.Fill)).Children(func() {
					myui.Row().Style(
						s.Align(s.Center),
						s.Gap(6),
						s.Padding(6, 12),
						s.Background(colDangerWash),
					).Children(func() {
						glyph(icAlert, 13, s.Palette.Danger)
						myui.Text(func() string {
							return mathErrorMessage(err, a.lang.Get())
						}).Style(s.FontSize(12), s.TextColor(colTextSecondary))
					})
					renderMathSourceBody(tex, m.fontSize)
				})
				return
			}
			padX, padY := float32(12), float32(10)
			w := layoutBox.width + padX*2
			h := layoutBox.ascent + layoutBox.descent + padY*2
			myui.Column().Style(
				s.Width(s.Fill),
				s.Overflow(s.ScrollX),
				s.Padding(6, 8),
				s.Background(colCanvasBg),
			).Children(func() {
				myui.Row().Style(s.MinWidth(s.Percent(100)), s.Justify(s.Center)).Children(func() {
					myui.Box().Style(
						s.Width(w),
						s.Height(h),
						s.NoShrink(true),
					).Draw(func(p *myui.Painter, r myui.Rect) {
						layoutBox.draw(p, r.X+padX, r.Y+padY+layoutBox.ascent, mathInkColor(p))
					})
				})
			})
		})
	})
}

func renderMathSourceBody(tex string, fontSize float32) {
	codeSize := fontSize * 0.9
	if codeSize < 11 {
		codeSize = 11
	}
	myui.Column().Style(
		s.Width(s.Fill),
		s.Overflow(s.ScrollX),
		s.Padding(6, 12, 10, 12),
	).Children(func() {
		myui.Text(strings.TrimSpace(tex)).Style(
			s.Font("monospace"),
			s.FontSize(codeSize),
			s.LineHeight(1.4),
			s.TextColor(colTextSecondary),
			s.NoWrap(true),
		)
	})
}

func mathErrorMessage(err error, lang Lang) string {
	switch {
	case errors.Is(err, errMathEmpty):
		return [2]string{"LaTeX 公式为空", "LaTeX formula is empty"}[lang]
	case errors.Is(err, errMathOversized):
		return [2]string{"LaTeX 公式过大，已回退源码", "LaTeX formula is too large; showing source"}[lang]
	default:
		return [2]string{"LaTeX 语法有误，已回退源码", "LaTeX formula could not be rendered; showing source"}[lang]
	}
}

func mathInkColor(p *myui.Painter) s.Color {
	if p != nil {
		if th := p.Theme(); th != nil {
			return th.Text
		}
	}
	return s.Hex("#0a0a0a")
}

// --- LaTeX Math AST & Parser ---

type mathNodeKind int

const (
	mnRow mathNodeKind = iota
	mnText
	mnFrac
	mnSqrt
	mnScript
	mnDelim
	mnAccent
	mnMatrix
	mnSpace
)

type mathFontStyle int

const (
	mfStyleAuto mathFontStyle = iota
	mfStyleRoman
	mfStyleBold
	mfStyleItalic
	mfStyleMono
	mfStyleOp
)

type mathLimitsMode int

const (
	mlNoLimits mathLimitsMode = iota
	mlDisplayLimits
	mlAlwaysLimits
)

type mathNode struct {
	kind     mathNodeKind
	text     string
	style    mathFontStyle
	children []*mathNode
	num, den *mathNode // mnFrac (and mnSqrt: num=radicand, den=optional index)
	noRule   bool      // \binom
	base     *mathNode // mnScript
	sub, sup *mathNode // mnScript
	limits   mathLimitsMode
	left     string // mnDelim / mnMatrix
	right    string // mnDelim / mnMatrix
	accent   string // mnAccent
	rows     [][]*mathNode
	spaceEm  float32
}

type latexParser struct {
	src   string
	pos   int
	depth int
}

func parseLatex(tex string) (*mathNode, error) {
	trimmed := strings.TrimSpace(tex)
	if trimmed == "" {
		return nil, errMathEmpty
	}
	if len(trimmed) > maxMathInputLen {
		return nil, errMathOversized
	}
	p := &latexParser{src: trimmed}
	node, err := p.parseSeq("", "")
	if err != nil {
		return nil, err
	}
	p.skipSpaces()
	if p.pos < len(p.src) {
		return nil, errMathSyntax
	}
	return node, nil
}

func (p *latexParser) skipSpaces() {
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			p.pos++
		} else {
			break
		}
	}
}

func (p *latexParser) peek() byte {
	if p.pos >= len(p.src) {
		return 0
	}
	return p.src[p.pos]
}

func (p *latexParser) parseSeq(stopChar string, stopEnv string) (*mathNode, error) {
	p.depth++
	if p.depth > maxMathNestingDepth {
		return nil, errMathOversized
	}
	defer func() { p.depth-- }()

	var items []*mathNode
	for {
		p.skipSpaces()
		if p.pos >= len(p.src) {
			if stopChar != "" || stopEnv != "" {
				return nil, errMathSyntax
			}
			break
		}
		if stopChar != "" {
			if stopChar == `\right` {
				if hasLatexCommandPrefix(p.src, p.pos, `\right`) {
					break
				}
			} else if strings.HasPrefix(p.src[p.pos:], stopChar) {
				break
			}
		}
		if stopEnv != "" && strings.HasPrefix(p.src[p.pos:], `\end{`) {
			break
		}
		if stopEnv != "" && (p.src[p.pos] == '&' || strings.HasPrefix(p.src[p.pos:], `\\`)) {
			break
		}
		if p.src[p.pos] == '}' {
			if stopChar == "}" {
				break
			}
			return nil, errMathSyntax
		}

		atom, err := p.parseAtom()
		if err != nil {
			return nil, err
		}
		// Attach subscripts and superscripts
		var sub, sup *mathNode
		limitsOverride := 0 // 0 = auto, 1 = \limits, -1 = \nolimits
		for {
			p.skipSpaces()
			if p.pos >= len(p.src) {
				break
			}
			if hasLatexCommandPrefix(p.src, p.pos, `\limits`) {
				p.pos += len(`\limits`)
				limitsOverride = 1
				continue
			}
			if hasLatexCommandPrefix(p.src, p.pos, `\nolimits`) {
				p.pos += len(`\nolimits`)
				limitsOverride = -1
				continue
			}
			ch := p.src[p.pos]
			if ch == '_' && sub == nil {
				p.pos++
				arg, err := p.parseArg()
				if err != nil {
					return nil, err
				}
				sub = arg
				continue
			}
			if ch == '^' && sup == nil {
				p.pos++
				arg, err := p.parseArg()
				if err != nil {
					return nil, err
				}
				sup = arg
				continue
			}
			if ch == '\'' {
				primes := ""
				for p.pos < len(p.src) && p.src[p.pos] == '\'' {
					primes += "′"
					p.pos++
				}
				pNode := &mathNode{kind: mnText, text: primes, style: mfStyleRoman}
				if sup == nil {
					sup = pNode
				} else {
					sup = &mathNode{kind: mnRow, children: []*mathNode{sup, pNode}}
				}
				continue
			}
			break
		}
		if sub != nil || sup != nil {
			var limits mathLimitsMode
			switch limitsOverride {
			case 1:
				limits = mlAlwaysLimits
			case -1:
				limits = mlNoLimits
			default:
				if atom.kind == mnText && atom.style == mfStyleOp && isLimitOp(atom.text) {
					limits = mlDisplayLimits
				}
			}
			atom = &mathNode{
				kind:   mnScript,
				base:   atom,
				sub:    sub,
				sup:    sup,
				limits: limits,
			}
		}
		items = append(items, atom)
	}
	if len(items) == 1 {
		return items[0], nil
	}
	return &mathNode{kind: mnRow, children: items}, nil
}

func (p *latexParser) parseArg() (*mathNode, error) {
	p.skipSpaces()
	if p.pos >= len(p.src) {
		return nil, errMathSyntax
	}
	if p.src[p.pos] == '{' {
		p.pos++
		node, err := p.parseSeq("}", "")
		if err != nil {
			return nil, err
		}
		if p.pos >= len(p.src) || p.src[p.pos] != '}' {
			return nil, errMathSyntax
		}
		p.pos++
		return node, nil
	}
	return p.parseAtom()
}

func (p *latexParser) parseRawBraced() (string, error) {
	p.skipSpaces()
	if p.pos >= len(p.src) || p.src[p.pos] != '{' {
		return "", errMathSyntax
	}
	p.pos++
	start := p.pos
	depth := 1
	for p.pos < len(p.src) && depth > 0 {
		switch p.src[p.pos] {
		case '\\':
			p.pos += 2
			continue
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				val := p.src[start:p.pos]
				p.pos++
				return val, nil
			}
		}
		p.pos++
	}
	return "", errMathSyntax
}

func (p *latexParser) parseAtom() (*mathNode, error) {
	p.skipSpaces()
	if p.pos >= len(p.src) {
		return nil, errMathSyntax
	}
	ch := p.src[p.pos]
	switch ch {
	case '{':
		p.pos++
		node, err := p.parseSeq("}", "")
		if err != nil {
			return nil, err
		}
		if p.pos >= len(p.src) || p.src[p.pos] != '}' {
			return nil, errMathSyntax
		}
		p.pos++
		return node, nil
	case '}', '_', '^':
		return nil, errMathSyntax
	case '\\':
		return p.parseCommand()
	case '-', '+', '=', '<', '>', ',', ';', ':', '!', '?', '(', ')', '[', ']', '|', '/', '*':
		p.pos++
		txt := string(ch)
		if ch == '-' {
			txt = "−"
		}
		return &mathNode{kind: mnText, text: txt, style: mfStyleRoman}, nil
	default:
		// Numbers
		if ch >= '0' && ch <= '9' {
			start := p.pos
			for p.pos < len(p.src) && ((p.src[p.pos] >= '0' && p.src[p.pos] <= '9') || p.src[p.pos] == '.') {
				p.pos++
			}
			return &mathNode{kind: mnText, text: p.src[start:p.pos], style: mfStyleRoman}, nil
		}
		// Single letter or UTF-8 rune
		r := rune(ch)
		size := 1
		if ch >= 0x80 {
			for _, rr := range p.src[p.pos:] {
				r = rr
				size = len(string(rr))
				break
			}
		}
		p.pos += size
		st := mfStyleRoman
		if unicode.IsLetter(r) {
			st = mfStyleItalic
		}
		return &mathNode{kind: mnText, text: string(r), style: st}, nil
	}
}

func (p *latexParser) readCommandName() string {
	p.pos++ // skip '\'
	if p.pos >= len(p.src) {
		return ""
	}
	start := p.pos
	if !isASCIIAlpha(p.src[p.pos]) {
		p.pos++
		return p.src[start:p.pos]
	}
	for p.pos < len(p.src) && isASCIIAlpha(p.src[p.pos]) {
		p.pos++
	}
	return p.src[start:p.pos]
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func hasLatexCommandPrefix(src string, pos int, cmd string) bool {
	if !strings.HasPrefix(src[pos:], cmd) {
		return false
	}
	next := pos + len(cmd)
	return next >= len(src) || !isASCIIAlpha(src[next])
}

func (p *latexParser) parseDelimiterToken() (string, error) {
	p.skipSpaces()
	if p.pos >= len(p.src) {
		return "", errMathSyntax
	}
	if p.src[p.pos] == '\\' {
		cmd := p.readCommandName()
		switch cmd {
		case "{":
			return "{", nil
		case "}":
			return "}", nil
		case "|", "Vert", "lVert", "rVert":
			return "‖", nil
		case "vert", "lvert", "rvert":
			return "|", nil
		case "langle":
			return "⟨", nil
		case "rangle":
			return "⟩", nil
		case "lfloor":
			return "⌊", nil
		case "rfloor":
			return "⌋", nil
		case "lceil":
			return "⌈", nil
		case "rceil":
			return "⌉", nil
		default:
			return "", errMathSyntax
		}
	}
	c := p.src[p.pos]
	p.pos++
	if c == '.' {
		return "", nil
	}
	return string(c), nil
}

func (p *latexParser) parseCommand() (*mathNode, error) {
	cmd := p.readCommandName()
	if cmd == "" {
		return nil, errMathSyntax
	}
	switch cmd {
	case "frac", "dfrac", "tfrac":
		num, err := p.parseArg()
		if err != nil {
			return nil, err
		}
		den, err := p.parseArg()
		if err != nil {
			return nil, err
		}
		return &mathNode{kind: mnFrac, num: num, den: den}, nil
	case "binom", "dbinom", "tbinom":
		num, err := p.parseArg()
		if err != nil {
			return nil, err
		}
		den, err := p.parseArg()
		if err != nil {
			return nil, err
		}
		return &mathNode{
			kind:  mnDelim,
			left:  "(",
			right: ")",
			children: []*mathNode{{
				kind:   mnFrac,
				num:    num,
				den:    den,
				noRule: true,
			}},
		}, nil
	case "sqrt":
		p.skipSpaces()
		var idxNode *mathNode
		if p.peek() == '[' {
			p.pos++
			var err error
			idxNode, err = p.parseSeq("]", "")
			if err != nil {
				return nil, err
			}
			if p.peek() != ']' {
				return nil, errMathSyntax
			}
			p.pos++
		}
		rad, err := p.parseArg()
		if err != nil {
			return nil, err
		}
		return &mathNode{kind: mnSqrt, num: rad, den: idxNode}, nil
	case "left":
		leftDelim, err := p.parseDelimiterToken()
		if err != nil {
			return nil, err
		}
		body, err := p.parseSeq(`\right`, "")
		if err != nil {
			return nil, err
		}
		if !hasLatexCommandPrefix(p.src, p.pos, `\right`) {
			return nil, errMathSyntax
		}
		p.pos += len(`\right`)
		rightDelim, err := p.parseDelimiterToken()
		if err != nil {
			return nil, err
		}
		return &mathNode{kind: mnDelim, left: leftDelim, right: rightDelim, children: []*mathNode{body}}, nil
	case "right":
		return nil, errMathSyntax
	case "begin":
		return p.parseEnvironment()
	case "end":
		return nil, errMathSyntax
	case "text", "textrm", "operatorname":
		raw, err := p.parseRawBraced()
		if err != nil {
			return nil, err
		}
		return &mathNode{kind: mnText, text: raw, style: mfStyleRoman}, nil
	case "mathrm", "mathsf":
		arg, err := p.parseArg()
		if err != nil {
			return nil, err
		}
		applyFontStyle(arg, mfStyleRoman)
		return arg, nil
	case "mathbf", "boldsymbol", "bm":
		arg, err := p.parseArg()
		if err != nil {
			return nil, err
		}
		applyFontStyle(arg, mfStyleBold)
		return arg, nil
	case "mathit":
		arg, err := p.parseArg()
		if err != nil {
			return nil, err
		}
		applyFontStyle(arg, mfStyleItalic)
		return arg, nil
	case "mathtt", "texttt":
		raw, err := p.parseRawBraced()
		if err != nil {
			return nil, err
		}
		return &mathNode{kind: mnText, text: raw, style: mfStyleMono}, nil
	case "mathbb":
		raw, err := p.parseRawBraced()
		if err != nil {
			return nil, err
		}
		return &mathNode{kind: mnText, text: mapBlackboardBold(raw), style: mfStyleRoman}, nil
	case "mathcal":
		raw, err := p.parseRawBraced()
		if err != nil {
			return nil, err
		}
		return &mathNode{kind: mnText, text: raw, style: mfStyleItalic}, nil
	case "hat", "bar", "vec", "tilde", "dot", "ddot", "overline", "underline", "widehat", "widetilde":
		arg, err := p.parseArg()
		if err != nil {
			return nil, err
		}
		return &mathNode{kind: mnAccent, accent: cmd, children: []*mathNode{arg}}, nil
	case ",", "thinspace":
		return &mathNode{kind: mnSpace, spaceEm: 0.17}, nil
	case ":":
		return &mathNode{kind: mnSpace, spaceEm: 0.22}, nil
	case ";":
		return &mathNode{kind: mnSpace, spaceEm: 0.28}, nil
	case "!":
		return &mathNode{kind: mnSpace, spaceEm: -0.1}, nil
	case " ":
		return &mathNode{kind: mnSpace, spaceEm: 0.32}, nil
	case "quad":
		return &mathNode{kind: mnSpace, spaceEm: 0.9}, nil
	case "qquad":
		return &mathNode{kind: mnSpace, spaceEm: 1.8}, nil
	case "limits", "nolimits", "displaystyle", "textstyle", "scriptstyle", "big", "Big", "bigg", "Bigg", "bigl", "bigr", "Bigl", "Bigr":
		return &mathNode{kind: mnSpace, spaceEm: 0}, nil
	case "{", "}", "%", "$", "&", "#", "_":
		return &mathNode{kind: mnText, text: cmd, style: mfStyleRoman}, nil
	case `\`:
		return &mathNode{kind: mnSpace, spaceEm: 0.4}, nil
	}

	if sym, ok := latexBigOps[cmd]; ok {
		return &mathNode{kind: mnText, text: sym, style: mfStyleOp}, nil
	}
	if sym, ok := latexSymbols[cmd]; ok {
		return &mathNode{kind: mnText, text: sym, style: mfStyleRoman}, nil
	}
	if fn, ok := latexFunctions[cmd]; ok {
		return &mathNode{kind: mnText, text: fn, style: mfStyleOp}, nil
	}
	return nil, fmt.Errorf("%w: unknown command \\%s", errMathSyntax, cmd)
}

func (p *latexParser) parseEnvironment() (*mathNode, error) {
	env, err := p.parseRawBraced()
	if err != nil {
		return nil, err
	}
	env = strings.TrimSpace(env)
	left, right := "", ""
	switch env {
	case "pmatrix":
		left, right = "(", ")"
	case "bmatrix":
		left, right = "[", "]"
	case "Bmatrix":
		left, right = "{", "}"
	case "vmatrix":
		left, right = "|", "|"
	case "Vmatrix":
		left, right = "‖", "‖"
	case "cases":
		left, right = "{", ""
	case "matrix", "smallmatrix", "aligned", "align", "align*", "gathered", "gather", "gather*":
	case "array":
		// Consume column spec e.g. {cc}
		if _, err := p.parseRawBraced(); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("%w: unsupported environment %s", errMathSyntax, env)
	}

	var rows [][]*mathNode
	var curRow []*mathNode
	for {
		cell, err := p.parseSeq("", env)
		if err != nil {
			return nil, err
		}
		curRow = append(curRow, cell)
		p.skipSpaces()
		if p.pos >= len(p.src) {
			return nil, errMathSyntax
		}
		if p.src[p.pos] == '&' {
			p.pos++
			continue
		}
		if strings.HasPrefix(p.src[p.pos:], `\\`) {
			p.pos += 2
			rows = append(rows, curRow)
			curRow = nil
			p.skipSpaces()
			if strings.HasPrefix(p.src[p.pos:], `\end{`) {
				p.pos += len(`\end`)
				endEnv, err := p.parseRawBraced()
				if err != nil || strings.TrimSpace(endEnv) != env {
					return nil, errMathSyntax
				}
				break
			}
			continue
		}
		if strings.HasPrefix(p.src[p.pos:], `\end{`) {
			p.pos += len(`\end`)
			endEnv, err := p.parseRawBraced()
			if err != nil || strings.TrimSpace(endEnv) != env {
				return nil, errMathSyntax
			}
			if len(curRow) > 0 {
				rows = append(rows, curRow)
			}
			break
		}
		return nil, errMathSyntax
	}
	return &mathNode{kind: mnMatrix, rows: rows, left: left, right: right}, nil
}

func applyFontStyle(n *mathNode, st mathFontStyle) {
	if n == nil {
		return
	}
	if n.kind == mnText {
		n.style = st
	}
	for _, c := range n.children {
		applyFontStyle(c, st)
	}
}

func mapBlackboardBold(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case 'C':
			b.WriteRune('ℂ')
		case 'H':
			b.WriteRune('ℍ')
		case 'N':
			b.WriteRune('ℕ')
		case 'P':
			b.WriteRune('ℙ')
		case 'Q':
			b.WriteRune('ℚ')
		case 'R':
			b.WriteRune('ℝ')
		case 'Z':
			b.WriteRune('ℤ')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func isLimitOp(sym string) bool {
	switch sym {
	case "∑", "∏", "∐", "⋃", "⋂", "⨁", "⨂", "⋁", "⋀", "lim", "lim sup", "lim inf", "sup", "inf", "max", "min":
		return true
	}
	return false
}

var latexBigOps = map[string]string{
	"sum":       "∑",
	"prod":      "∏",
	"coprod":    "∐",
	"int":       "∫",
	"iint":      "∬",
	"iiint":     "∭",
	"oint":      "∮",
	"bigcup":    "⋃",
	"bigcap":    "⋂",
	"bigoplus":  "⨁",
	"bigotimes": "⨂",
	"bigvee":    "⋁",
	"bigwedge":  "⋀",
}

var latexFunctions = map[string]string{
	"sin": "sin", "cos": "cos", "tan": "tan", "cot": "cot", "sec": "sec", "csc": "csc",
	"arcsin": "arcsin", "arccos": "arccos", "arctan": "arctan",
	"sinh": "sinh", "cosh": "cosh", "tanh": "tanh", "coth": "coth",
	"log": "log", "ln": "ln", "exp": "exp",
	"lim": "lim", "limsup": "lim sup", "liminf": "lim inf",
	"sup": "sup", "inf": "inf", "max": "max", "min": "min",
	"arg": "arg", "det": "det", "dim": "dim", "gcd": "gcd", "ker": "ker", "deg": "deg",
	"Pr": "Pr", "mod": "mod", "bmod": "mod", "pmod": "mod",
}

var latexSymbols = map[string]string{
	// Greek lowercase
	"alpha": "α", "beta": "β", "gamma": "γ", "delta": "δ", "epsilon": "ϵ", "varepsilon": "ε",
	"zeta": "ζ", "eta": "η", "theta": "θ", "vartheta": "ϑ", "iota": "ι", "kappa": "κ",
	"lambda": "λ", "mu": "μ", "nu": "ν", "xi": "ξ", "pi": "π", "varpi": "ϖ",
	"rho": "ρ", "varrho": "ϱ", "sigma": "σ", "varsigma": "ς", "tau": "τ", "upsilon": "υ",
	"phi": "ϕ", "varphi": "φ", "chi": "χ", "psi": "ψ", "omega": "ω",
	// Greek uppercase
	"Gamma": "Γ", "Delta": "Δ", "Theta": "Θ", "Lambda": "Λ", "Xi": "Ξ",
	"Pi": "Π", "Sigma": "Σ", "Upsilon": "Υ", "Phi": "Φ", "Psi": "Ψ", "Omega": "Ω",
	// Operators & relations
	"pm": "±", "mp": "∓", "times": "×", "div": "÷", "cdot": "·", "cdots": "⋯",
	"circ": "∘", "bullet": "•", "oplus": "⊕", "otimes": "⊗", "wedge": "∧", "vee": "∨",
	"le": "≤", "leq": "≤", "ge": "≥", "geq": "≥", "ne": "≠", "neq": "≠",
	"approx": "≈", "equiv": "≡", "sim": "∼", "simeq": "≃", "cong": "≅", "propto": "∝",
	"in": "∈", "notin": "∉", "ni": "∋", "subset": "⊂", "subseteq": "⊆", "supset": "⊃", "supseteq": "⊇",
	"cup": "∪", "cap": "∩", "setminus": "∖", "ll": "≪", "gg": "≫", "perp": "⊥", "parallel": "∥", "mid": "∣",
	// Arrows
	"to": "→", "rightarrow": "→", "leftarrow": "←", "leftrightarrow": "↔",
	"Rightarrow": "⇒", "Leftarrow": "⇐", "Leftrightarrow": "⇔",
	"mapsto": "↦", "implies": "⟹", "iff": "⟺", "uparrow": "↑", "downarrow": "↓",
	// Misc
	"infty": "∞", "partial": "∂", "nabla": "∇", "forall": "∀", "exists": "∃",
	"neg": "¬", "lnot": "¬", "emptyset": "∅", "varnothing": "∅", "aleph": "ℵ",
	"hbar": "ℏ", "ell": "ℓ", "Re": "ℜ", "Im": "ℑ", "wp": "℘",
	"dots": "…", "ldots": "…", "vdots": "⋮", "ddots": "⋱",
	"prime": "′", "angle": "∠", "triangle": "△", "degree": "°", "star": "⋆", "dagger": "†",
	"langle": "⟨", "rangle": "⟩", "lfloor": "⌊", "rfloor": "⌋", "lceil": "⌈", "rceil": "⌉",
	"vert": "|", "Vert": "‖", "lvert": "|", "rvert": "|", "lVert": "‖", "rVert": "‖",
}

// --- Native MyGo Math Layout & Painter ---

type mathBox struct {
	width   float32
	ascent  float32
	descent float32
	draw    func(p *myui.Painter, x, baselineY float32, col s.Color)
}

func shapeMathText(txt string, size float32, st mathFontStyle) *mathBox {
	if txt == "" {
		return &mathBox{
			ascent:  size * 0.7,
			descent: size * 0.2,
			draw:    func(*myui.Painter, float32, float32, s.Color) {},
		}
	}
	attr := s.Of(s.FontSize(size))
	switch st {
	case mfStyleItalic:
		attr = s.Of(attr, s.Italic(true))
	case mfStyleBold:
		attr = s.Of(attr, s.FontWeight(s.Bold))
	case mfStyleMono:
		attr = s.Of(attr, s.Font("monospace"))
	}
	layout := myui.ShapeText(txt, attr, 1e6)
	w := layout.Width
	ascent := size * 0.78
	descent := size * 0.22
	var baseline float32
	if len(layout.Lines) > 0 {
		line := layout.Lines[0]
		if line.Ascent > 0 {
			ascent = line.Ascent
		}
		if line.Descent > 0 {
			descent = line.Descent
		}
		baseline = line.Baseline
	}
	if baseline <= 0 {
		baseline = ascent
	}
	return &mathBox{
		width:   w,
		ascent:  ascent,
		descent: descent,
		draw: func(p *myui.Painter, x, baselineY float32, col s.Color) {
			p.Text(layout, x, baselineY-baseline, col)
		},
	}
}

func layoutMath(n *mathNode, size float32, display bool) *mathBox {
	if n == nil {
		return &mathBox{ascent: size * 0.7, descent: size * 0.2, draw: func(*myui.Painter, float32, float32, s.Color) {}}
	}
	if size < 7 {
		size = 7
	}
	switch n.kind {
	case mnSpace:
		w := n.spaceEm * size
		if w < 0 {
			w = 0
		}
		return &mathBox{width: w, ascent: size * 0.1, descent: 0, draw: func(*myui.Painter, float32, float32, s.Color) {}}

	case mnText:
		sz := size
		if n.style == mfStyleOp && len([]rune(n.text)) == 1 && display {
			sz = size * 1.45
		}
		b := shapeMathText(n.text, sz, n.style)
		if n.style == mfStyleOp && len([]rune(n.text)) == 1 && display {
			// Center large operator on math axis
			total := b.ascent + b.descent
			axis := size * 0.28
			shift := (b.ascent - total/2) - axis
			origDraw := b.draw
			b.ascent -= shift
			b.descent += shift
			b.draw = func(p *myui.Painter, x, baselineY float32, col s.Color) {
				origDraw(p, x, baselineY+shift, col)
			}
		}
		// Add slight horizontal spacing around binary operators/relations
		if isSpacedOperator(n.text) {
			pad := size * 0.18
			origDraw := b.draw
			b.width += pad * 2
			b.draw = func(p *myui.Painter, x, baselineY float32, col s.Color) {
				origDraw(p, x+pad, baselineY, col)
			}
		}
		return b

	case mnRow:
		boxes := make([]*mathBox, 0, len(n.children))
		var totalW, maxAsc, maxDesc float32
		for _, ch := range n.children {
			b := layoutMath(ch, size, display)
			boxes = append(boxes, b)
			totalW += b.width
			if b.ascent > maxAsc {
				maxAsc = b.ascent
			}
			if b.descent > maxDesc {
				maxDesc = b.descent
			}
		}
		return &mathBox{
			width:   totalW,
			ascent:  maxAsc,
			descent: maxDesc,
			draw: func(p *myui.Painter, x, baselineY float32, col s.Color) {
				cx := x
				for _, b := range boxes {
					b.draw(p, cx, baselineY, col)
					cx += b.width
				}
			},
		}

	case mnFrac:
		subSize := size * 0.85
		if !display {
			subSize = size * 0.72
		}
		numB := layoutMath(n.num, subSize, false)
		denB := layoutMath(n.den, subSize, false)
		pad := size * 0.14
		w := max(numB.width, denB.width) + pad*2
		axis := size * 0.28
		gap := size * 0.14
		ruleH := max(float32(1.0), size*0.06)
		ascent := axis + ruleH/2 + gap + numB.descent + numB.ascent
		descent := -axis + ruleH/2 + gap + denB.ascent + denB.descent
		if descent < size*0.2 {
			descent = size * 0.2
		}
		noRule := n.noRule
		return &mathBox{
			width:   w,
			ascent:  ascent,
			descent: descent,
			draw: func(p *myui.Painter, x, baselineY float32, col s.Color) {
				ruleY := baselineY - axis
				if !noRule {
					p.Line(x+pad*0.3, ruleY, x+w-pad*0.3, ruleY, ruleH, col)
				}
				numX := x + (w-numB.width)/2
				numBaseY := ruleY - ruleH/2 - gap - numB.descent
				numB.draw(p, numX, numBaseY, col)
				denX := x + (w-denB.width)/2
				denBaseY := ruleY + ruleH/2 + gap + denB.ascent
				denB.draw(p, denX, denBaseY, col)
			},
		}

	case mnSqrt:
		radB := layoutMath(n.num, size, display)
		var idxB *mathBox
		if n.den != nil {
			idxB = layoutMath(n.den, size*0.58, false)
		}
		strokeW := max(float32(1.0), size*0.065)
		radW := size * 0.55
		if idxB != nil && idxB.width > radW*0.65 {
			radW = idxB.width + size*0.2
		}
		topGap := size * 0.16
		ascent := radB.ascent + topGap + strokeW
		descent := radB.descent
		padR := size * 0.12
		w := radW + radB.width + padR
		return &mathBox{
			width:   w,
			ascent:  ascent,
			descent: descent,
			draw: func(p *myui.Painter, x, baselineY float32, col s.Color) {
				topY := baselineY - ascent + strokeW/2
				botY := baselineY + descent - strokeW/2
				midY := baselineY - size*0.18
				var path myui.Path
				path.MoveTo(x+radW*0.08, midY)
				path.LineTo(x+radW*0.32, midY-size*0.06)
				path.LineTo(x+radW*0.58, botY)
				path.LineTo(x+radW, topY)
				path.LineTo(x+w-padR*0.3, topY)
				p.StrokePath(&path, strokeW, col)
				if idxB != nil {
					idxB.draw(p, x+radW*0.05, midY-size*0.14, col)
				}
				radB.draw(p, x+radW, baselineY, col)
			},
		}

	case mnScript:
		baseB := layoutMath(n.base, size, display)
		scSize := size * 0.72
		var subB, supB *mathBox
		if n.sub != nil {
			subB = layoutMath(n.sub, scSize, false)
		}
		if n.sup != nil {
			supB = layoutMath(n.sup, scSize, false)
		}
		if n.limits == mlAlwaysLimits || (n.limits == mlDisplayLimits && display) {
			w := baseB.width
			if subB != nil && subB.width > w {
				w = subB.width
			}
			if supB != nil && supB.width > w {
				w = supB.width
			}
			gap := size * 0.12
			ascent := baseB.ascent
			descent := baseB.descent
			if supB != nil {
				ascent += gap + supB.ascent + supB.descent
			}
			if subB != nil {
				descent += gap + subB.ascent + subB.descent
			}
			return &mathBox{
				width:   w,
				ascent:  ascent,
				descent: descent,
				draw: func(p *myui.Painter, x, baselineY float32, col s.Color) {
					baseB.draw(p, x+(w-baseB.width)/2, baselineY, col)
					if supB != nil {
						supY := baselineY - baseB.ascent - gap - supB.descent
						supB.draw(p, x+(w-supB.width)/2, supY, col)
					}
					if subB != nil {
						subY := baselineY + baseB.descent + gap + subB.ascent
						subB.draw(p, x+(w-subB.width)/2, subY, col)
					}
				},
			}
		}
		// Side scripts
		supShift := max(baseB.ascent*0.52, size*0.38)
		subShift := max(baseB.descent+size*0.18, size*0.24)
		var scriptW float32
		ascent := baseB.ascent
		descent := baseB.descent
		if supB != nil {
			scriptW = max(scriptW, supB.width)
			if supShift+supB.ascent > ascent {
				ascent = supShift + supB.ascent
			}
		}
		if subB != nil {
			scriptW = max(scriptW, subB.width)
			if subShift+subB.descent > descent {
				descent = subShift + subB.descent
			}
		}
		kern := size * 0.04
		return &mathBox{
			width:   baseB.width + kern + scriptW,
			ascent:  ascent,
			descent: descent,
			draw: func(p *myui.Painter, x, baselineY float32, col s.Color) {
				baseB.draw(p, x, baselineY, col)
				sx := x + baseB.width + kern
				if supB != nil {
					supB.draw(p, sx, baselineY-supShift, col)
				}
				if subB != nil {
					subB.draw(p, sx, baselineY+subShift, col)
				}
			},
		}

	case mnDelim:
		var body *mathBox
		if len(n.children) > 0 {
			body = layoutMath(n.children[0], size, display)
		} else {
			body = &mathBox{ascent: size * 0.7, descent: size * 0.2, draw: func(*myui.Painter, float32, float32, s.Color) {}}
		}
		return wrapDelimiters(body, n.left, n.right, size)

	case mnAccent:
		var body *mathBox
		if len(n.children) > 0 {
			body = layoutMath(n.children[0], size, display)
		} else {
			body = &mathBox{ascent: size * 0.7, descent: size * 0.2, draw: func(*myui.Painter, float32, float32, s.Color) {}}
		}
		strokeW := max(float32(1.0), size*0.06)
		gap := size * 0.12
		switch n.accent {
		case "underline":
			descent := body.descent + gap + strokeW
			return &mathBox{
				width:   body.width,
				ascent:  body.ascent,
				descent: descent,
				draw: func(p *myui.Painter, x, baselineY float32, col s.Color) {
					body.draw(p, x, baselineY, col)
					y := baselineY + body.descent + gap
					p.Line(x, y, x+body.width, y, strokeW, col)
				},
			}
		case "overline", "bar":
			ascent := body.ascent + gap + strokeW
			return &mathBox{
				width:   body.width,
				ascent:  ascent,
				descent: body.descent,
				draw: func(p *myui.Painter, x, baselineY float32, col s.Color) {
					body.draw(p, x, baselineY, col)
					y := baselineY - body.ascent - gap
					p.Line(x, y, x+body.width, y, strokeW, col)
				},
			}
		default:
			mark := "^"
			switch n.accent {
			case "vec":
				mark = "→"
			case "tilde", "widetilde":
				mark = "~"
			case "dot":
				mark = "˙"
			case "ddot":
				mark = "¨"
			}
			markB := shapeMathText(mark, size*0.72, mfStyleRoman)
			ascent := body.ascent + size*0.26
			w := max(body.width, markB.width)
			return &mathBox{
				width:   w,
				ascent:  ascent,
				descent: body.descent,
				draw: func(p *myui.Painter, x, baselineY float32, col s.Color) {
					body.draw(p, x+(w-body.width)/2, baselineY, col)
					markB.draw(p, x+(w-markB.width)/2, baselineY-body.ascent+markB.descent*0.4, col)
				},
			}
		}

	case mnMatrix:
		if len(n.rows) == 0 {
			return &mathBox{ascent: size * 0.7, descent: size * 0.2, draw: func(*myui.Painter, float32, float32, s.Color) {}}
		}
		numCols := 0
		for _, r := range n.rows {
			if len(r) > numCols {
				numCols = len(r)
			}
		}
		grid := make([][]*mathBox, len(n.rows))
		colW := make([]float32, numCols)
		rowAsc := make([]float32, len(n.rows))
		rowDesc := make([]float32, len(n.rows))
		for ri, row := range n.rows {
			grid[ri] = make([]*mathBox, len(row))
			for ci, cell := range row {
				cb := layoutMath(cell, size*0.92, false)
				grid[ri][ci] = cb
				if cb.width > colW[ci] {
					colW[ci] = cb.width
				}
				if cb.ascent > rowAsc[ri] {
					rowAsc[ri] = cb.ascent
				}
				if cb.descent > rowDesc[ri] {
					rowDesc[ri] = cb.descent
				}
			}
		}
		colGap := size * 0.75
		rowGap := size * 0.35
		var totalW, totalH float32
		for ci, cw := range colW {
			if ci > 0 {
				totalW += colGap
			}
			totalW += cw
		}
		for ri := range n.rows {
			if ri > 0 {
				totalH += rowGap
			}
			totalH += rowAsc[ri] + rowDesc[ri]
		}
		axis := size * 0.28
		ascent := totalH/2 + axis
		descent := totalH/2 - axis
		if descent < 0 {
			descent = 0
		}
		matBox := &mathBox{
			width:   totalW,
			ascent:  ascent,
			descent: descent,
			draw: func(p *myui.Painter, x, baselineY float32, col s.Color) {
				y := baselineY - ascent
				for ri, row := range grid {
					rowBase := y + rowAsc[ri]
					cx := x
					for ci, cb := range row {
						cb.draw(p, cx+(colW[ci]-cb.width)/2, rowBase, col)
						cx += colW[ci] + colGap
					}
					y += rowAsc[ri] + rowDesc[ri] + rowGap
				}
			},
		}
		if n.left != "" || n.right != "" {
			return wrapDelimiters(matBox, n.left, n.right, size)
		}
		return matBox
	}
	return &mathBox{ascent: size * 0.7, descent: size * 0.2, draw: func(*myui.Painter, float32, float32, s.Color) {}}
}

func wrapDelimiters(body *mathBox, left, right string, size float32) *mathBox {
	totalH := body.ascent + body.descent
	delimW := func(d string) float32 {
		if d == "" {
			return 0
		}
		return max(size*0.36, min(size*0.55, totalH*0.18))
	}
	lw, rw := delimW(left), delimW(right)
	pad := size * 0.08
	w := lw + rw + body.width
	if lw > 0 {
		w += pad
	}
	if rw > 0 {
		w += pad
	}
	strokeW := max(float32(1.1), size*0.065)
	return &mathBox{
		width:   w,
		ascent:  body.ascent,
		descent: body.descent,
		draw: func(p *myui.Painter, x, baselineY float32, col s.Color) {
			topY := baselineY - body.ascent
			botY := baselineY + body.descent
			cx := x
			if lw > 0 {
				drawScaledDelim(p, left, cx, topY, lw, botY-topY, strokeW, col)
				cx += lw + pad
			}
			body.draw(p, cx, baselineY, col)
			cx += body.width
			if rw > 0 {
				cx += pad
				drawScaledDelim(p, right, cx, topY, rw, botY-topY, strokeW, col)
			}
		},
	}
}

func drawScaledDelim(p *myui.Painter, d string, x, y, w, h, strokeW float32, col s.Color) {
	var path myui.Path
	midY := y + h/2
	switch d {
	case "(":
		path.MoveTo(x+w*0.85, y).QuadTo(x, midY, x+w*0.85, y+h)
		p.StrokePath(&path, strokeW, col)
	case ")":
		path.MoveTo(x+w*0.15, y).QuadTo(x+w, midY, x+w*0.15, y+h)
		p.StrokePath(&path, strokeW, col)
	case "[":
		path.MoveTo(x+w*0.85, y).LineTo(x+w*0.25, y).LineTo(x+w*0.25, y+h).LineTo(x+w*0.85, y+h)
		p.StrokePath(&path, strokeW, col)
	case "]":
		path.MoveTo(x+w*0.15, y).LineTo(x+w*0.75, y).LineTo(x+w*0.75, y+h).LineTo(x+w*0.15, y+h)
		p.StrokePath(&path, strokeW, col)
	case "{":
		path.MoveTo(x+w*0.85, y).QuadTo(x+w*0.42, y, x+w*0.42, y+h*0.25).
			LineTo(x+w*0.42, midY-h*0.08).QuadTo(x+w*0.42, midY, x+w*0.1, midY).
			QuadTo(x+w*0.42, midY, x+w*0.42, midY+h*0.08).
			LineTo(x+w*0.42, y+h*0.75).QuadTo(x+w*0.42, y+h, x+w*0.85, y+h)
		p.StrokePath(&path, strokeW, col)
	case "}":
		path.MoveTo(x+w*0.15, y).QuadTo(x+w*0.58, y, x+w*0.58, y+h*0.25).
			LineTo(x+w*0.58, midY-h*0.08).QuadTo(x+w*0.58, midY, x+w*0.9, midY).
			QuadTo(x+w*0.58, midY, x+w*0.58, midY+h*0.08).
			LineTo(x+w*0.58, y+h*0.75).QuadTo(x+w*0.58, y+h, x+w*0.15, y+h)
		p.StrokePath(&path, strokeW, col)
	case "|":
		p.Line(x+w/2, y, x+w/2, y+h, strokeW, col)
	case "‖":
		p.Line(x+w*0.3, y, x+w*0.3, y+h, strokeW, col)
		p.Line(x+w*0.7, y, x+w*0.7, y+h, strokeW, col)
	default:
		b := shapeMathText(d, min(h*0.85, w*2.4), mfStyleRoman)
		b.draw(p, x+(w-b.width)/2, midY+(b.ascent-b.descent)/2, col)
	}
}

func isSpacedOperator(t string) bool {
	switch t {
	case "+", "−", "=", "<", ">", "≤", "≥", "≠", "≈", "≡", "±", "∓", "×", "÷", "·", "→", "←", "↔", "⇒", "⇐", "⇔", "∈", "∉", "⊂", "⊆", "∪", "∩":
		return true
	}
	return false
}
