package ui

import (
	"errors"
	"fmt"
	"html"
	"math"
	"strconv"
	"strings"
	"sync"

	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

const (
	maxMermaidCacheEntries = 64
	maxMermaidNodes        = 200
	maxMermaidSVGBytes     = 2 << 20
	maxMermaidDimension    = 4096
)

var (
	errMermaidEmpty     = errors.New("empty Mermaid diagram")
	errMermaidSyntax    = errors.New("unsupported or invalid Mermaid syntax")
	errMermaidOversized = errors.New("Mermaid diagram exceeds size limit")
)

type mermaidCacheKey struct {
	code string
	dark bool
}

type mermaidResult struct {
	svg    *myui.SVG
	rawSVG []byte
	err    error
	ready  bool
}

type chatMermaid struct {
	a       *App
	mu      sync.Mutex
	entries map[mermaidCacheKey]*myui.Signal[mermaidResult]
	order   []mermaidCacheKey
	render  func(code string, dark bool) (*myui.SVG, []byte, error)
}

func newChatMermaid(a *App) *chatMermaid {
	return &chatMermaid{
		a:       a,
		entries: make(map[mermaidCacheKey]*myui.Signal[mermaidResult]),
		render:  renderMermaidSVG,
	}
}

func (m *chatMermaid) lookupOrStart(ctx *myui.Context, code string, dark bool) *myui.Signal[mermaidResult] {
	key := mermaidCacheKey{code: code, dark: dark}
	m.mu.Lock()
	if sig, ok := m.entries[key]; ok {
		m.mu.Unlock()
		return sig
	}
	sig := myui.NewSignalFunc(mermaidResult{}, nil)
	m.entries[key] = sig
	m.order = append(m.order, key)
	for len(m.order) > maxMermaidCacheEntries {
		evict := m.order[0]
		m.order = m.order[1:]
		delete(m.entries, evict)
	}
	renderFn := m.render
	m.mu.Unlock()

	if m.a.ctx == nil && ctx != nil {
		go func() {
			svg, raw, err := renderFn(code, dark)
			ctx.Post(func() {
				sig.Set(mermaidResult{svg: svg, rawSVG: raw, err: err, ready: true})
			})
		}()
		return sig
	}
	m.a.runAsync(func() func() {
		svg, raw, err := renderFn(code, dark)
		return func() {
			sig.Set(mermaidResult{svg: svg, rawSVG: raw, err: err, ready: true})
		}
	})
	return sig
}

func (m *chatMermaid) codeBlock(b *markdown.CodeBlockView) {
	a := m.a
	shell := a.shellApp()
	ctx := myui.Current()
	showSource := myui.NewSignal(false)
	viewerOpen := myui.NewSignal(false)
	var viewerRes mermaidResult

	a.imageViewer(viewerOpen, func() []viewerItem {
		res := viewerRes
		if res.svg == nil {
			return nil
		}
		return []viewerItem{{
			key:  "mermaid-diagram",
			name: "diagram.svg",
			load: func() (myui.ImageSource, error) { return res.svg, nil },
			data: func() ([]byte, error) { return res.rawSVG, nil },
		}}
	}, func() string { return "mermaid-diagram" })

	box := myui.Column().Style(
		s.Background(colSurfaceSubtle),
		s.BorderWidth(1),
		s.BorderColor(colHairline),
		s.Radius(rheaRadiusField),
		s.Overflow(s.Clip),
	).Role(myui.RoleGroup).Label("Mermaid diagram")

	box.Children(func() {
		myui.Row().Style(
			s.Align(s.Center),
			s.Padding(5, 6, 4, 12),
			s.Gap(6),
		).Children(func() {
			myui.Text("mermaid").Style(s.FontSize(12), s.TextColor(colTextSecondary)).Unselectable()
			myui.Spacer()
			myui.Show(func() bool { return !b.Open() }, func() {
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
			})
			b.CopyButton()
		})

		myui.Show(func() bool { return b.Open() || showSource.Get() }, func() {
			b.Body()
		}, func() {
			myui.Dynamic(func() {
				code := b.Code()
				if shell.themeMode != nil {
					_ = shell.themeMode.Get()
				}
				if shell.ctx != nil {
					_ = shell.ctx.Theme()
				}
				dark := a.markdownDarkMode()
				sig := m.lookupOrStart(ctx, code, dark)
				myui.Dynamic(func() {
					res := sig.Get()
					if !res.ready {
						b.Body()
						return
					}
					if res.err != nil || res.svg == nil {
						lang := a.lang.Get()
						reason := mermaidErrorMessage(res.err, lang)
						myui.Column().Style(s.Width(s.Fill)).Children(func() {
							myui.Row().Style(
								s.Align(s.Center),
								s.Gap(6),
								s.Padding(6, 12),
								s.Background(colDangerWash),
							).Children(func() {
								glyph(icAlert, 13, s.Palette.Danger)
								myui.Text(reason).Style(s.FontSize(12), s.TextColor(colTextSecondary))
							})
							b.Body()
						})
						return
					}
					w, h := imageDims(res.svg)
					myui.Column().Style(
						s.Width(s.Fill),
						s.Padding(12),
						s.Align(s.Center),
						s.Background(colCanvasBg),
					).Children(func() {
						img := myui.Image(res.svg).Fit(myui.Contain)
						imgStyle := s.Of(
							s.MaxWidth(s.Percent(100)),
							s.Radius(rheaRadiusField),
							s.Cursor(s.CursorPointer),
						)
						if w > 0 && h > 0 {
							imgStyle = s.Of(imgStyle, s.Width(w), s.Height(s.Auto), s.AspectRatio(w/h))
						}
						img.Style(imgStyle).Label("Mermaid diagram").Focusable().OnClick(func() {
							viewerRes = res
							viewerOpen.Set(true)
						})
					})
				})
			})
		})
	})
}

func mermaidErrorMessage(err error, lang Lang) string {
	switch {
	case errors.Is(err, errMermaidOversized):
		return [2]string{"Mermaid 图表过大，已回退源码", "Mermaid diagram is too large; showing source"}[lang]
	case errors.Is(err, errMermaidEmpty):
		return [2]string{"Mermaid 图表为空", "Mermaid diagram is empty"}[lang]
	default:
		return [2]string{"Mermaid 语法暂不支持或有误，已回退源码", "Mermaid diagram could not be rendered; showing source"}[lang]
	}
}

type mermaidPalette struct {
	bg         string
	nodeFill   string
	nodeStroke string
	subFill    string
	subStroke  string
	edgeStroke string
	text       string
	mutedText  string
	accentFill string
	accentText string
	noteFill   string
	noteStroke string
	piePalette []string
}

func getMermaidPalette(dark bool) mermaidPalette {
	if dark {
		return mermaidPalette{
			bg:         "#0a0a0a",
			nodeFill:   "#1c1c1e",
			nodeStroke: "#52525b",
			subFill:    "#141416",
			subStroke:  "#3f3f46",
			edgeStroke: "#a1a1aa",
			text:       "#fafafa",
			mutedText:  "#a3a3a3",
			accentFill: "#6aa6ff",
			accentText: "#0a0a0a",
			noteFill:   "#2e2a1b",
			noteStroke: "#856c2a",
			piePalette: []string{"#6aa6ff", "#34d399", "#f5b942", "#f87171", "#a78bfa", "#38bdf8", "#fb923c", "#f472b6"},
		}
	}
	return mermaidPalette{
		bg:         "#ffffff",
		nodeFill:   "#f4f4f5",
		nodeStroke: "#a1a1aa",
		subFill:    "#fafafa",
		subStroke:  "#d4d4d8",
		edgeStroke: "#52525b",
		text:       "#0a0a0a",
		mutedText:  "#525252",
		accentFill: "#2563eb",
		accentText: "#ffffff",
		noteFill:   "#fef9c3",
		noteStroke: "#d97706",
		piePalette: []string{"#2563eb", "#16a34a", "#d97706", "#dc2626", "#7c3aed", "#0284c7", "#ea580c", "#db2777"},
	}
}

func renderMermaidSVG(code string, dark bool) (*myui.SVG, []byte, error) {
	lines := cleanMermaidLines(code)
	if len(lines) == 0 {
		return nil, nil, errMermaidEmpty
	}
	pal := getMermaidPalette(dark)
	header := lines[0]
	lower := strings.ToLower(header)

	var rawSVG string
	var err error
	switch {
	case strings.HasPrefix(lower, "graph ") || lower == "graph" ||
		strings.HasPrefix(lower, "flowchart ") || lower == "flowchart":
		rawSVG, err = renderMermaidFlowchart(lines, pal)
	case strings.HasPrefix(lower, "sequencediagram"):
		rawSVG, err = renderMermaidSequence(lines[1:], pal)
	case strings.HasPrefix(lower, "pie"):
		rawSVG, err = renderMermaidPie(lines, pal)
	case strings.HasPrefix(lower, "statediagram"):
		rawSVG, err = renderMermaidState(lines[1:], pal)
	case strings.HasPrefix(lower, "classdiagram"):
		rawSVG, err = renderMermaidClass(lines[1:], pal)
	default:
		return nil, nil, errMermaidSyntax
	}
	if err != nil {
		return nil, nil, err
	}
	rawBytes := []byte(rawSVG)
	if len(rawBytes) > maxMermaidSVGBytes {
		return nil, nil, errMermaidOversized
	}
	svg, err := myui.ParseSVG(rawBytes)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", errMermaidSyntax, err)
	}
	w, h := svg.Size()
	if w <= 0 || h <= 0 {
		return nil, nil, errMermaidSyntax
	}
	if w > maxMermaidDimension || h > maxMermaidDimension {
		return nil, nil, errMermaidOversized
	}
	return svg, rawBytes, nil
}

func cleanMermaidLines(code string) []string {
	rawLines := strings.Split(strings.ReplaceAll(code, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "%%") {
			continue
		}
		// Strip trailing inline comment outside quotes
		if idx := indexUnquoted(t, "%%"); idx >= 0 {
			t = strings.TrimSpace(t[:idx])
			if t == "" {
				continue
			}
		}
		out = append(out, t)
	}
	return out
}

func indexUnquoted(s, sub string) int {
	var inQuote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inQuote != 0 {
			if c == inQuote {
				inQuote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			inQuote = c
			continue
		}
		if strings.HasPrefix(s[i:], sub) {
			return i
		}
	}
	return -1
}

// --- Flowchart / Graph Renderer ---

type mfShape int

const (
	mfRect mfShape = iota
	mfRounded
	mfStadium
	mfCircle
	mfDiamond
	mfDatabase
	mfHexagon
)

type mfNode struct {
	id       string
	label    string
	shape    mfShape
	subgraph string
	layer    int
	order    int
	x, y     float64
	w, h     float64
}

type mfEdge struct {
	from   string
	to     string
	label  string
	dashed bool
	thick  bool
	arrow  bool
	biDir  bool
}

type mfSubgraph struct {
	id    string
	title string
	nodes []string
}

type mfGraph struct {
	dir       string // TD, TB, BT, LR, RL
	nodes     []*mfNode
	nodeByID  map[string]*mfNode
	edges     []mfEdge
	subgraphs []*mfSubgraph
}

func newMFGraph(dir string) *mfGraph {
	return &mfGraph{
		dir:      dir,
		nodeByID: make(map[string]*mfNode),
	}
}

func (g *mfGraph) ensureNode(id, label string, shape mfShape, sub string) (*mfNode, error) {
	if n, ok := g.nodeByID[id]; ok {
		if label != "" && (n.label == n.id || shape != mfRect) {
			n.label = label
		}
		if shape != mfRect {
			n.shape = shape
		}
		if sub != "" && n.subgraph == "" {
			n.subgraph = sub
		}
		return n, nil
	}
	if len(g.nodes) >= maxMermaidNodes {
		return nil, errMermaidOversized
	}
	if label == "" {
		label = id
	}
	n := &mfNode{
		id:       id,
		label:    label,
		shape:    shape,
		subgraph: sub,
	}
	g.nodes = append(g.nodes, n)
	g.nodeByID[id] = n
	return n, nil
}

func renderMermaidFlowchart(lines []string, pal mermaidPalette) (string, error) {
	dir := "TD"
	parts := strings.Fields(lines[0])
	if len(parts) >= 2 {
		d := strings.ToUpper(strings.TrimSuffix(parts[1], ";"))
		switch d {
		case "TD", "TB", "BT", "LR", "RL":
			dir = d
		default:
			return "", errMermaidSyntax
		}
	}
	g := newMFGraph(dir)
	var subStack []*mfSubgraph

	for _, rawLine := range lines[1:] {
		// Support semicolon-separated statements on a single line.
		stmts := splitFlowStatements(rawLine)
		for _, stmt := range stmts {
			stmt = strings.TrimSpace(stmt)
			if stmt == "" {
				continue
			}
			low := strings.ToLower(stmt)
			if strings.HasPrefix(low, "style ") || strings.HasPrefix(low, "classdef ") ||
				strings.HasPrefix(low, "class ") || strings.HasPrefix(low, "click ") ||
				strings.HasPrefix(low, "linkstyle ") || strings.HasPrefix(low, "direction ") {
				continue
			}
			if strings.HasPrefix(low, "subgraph ") || low == "subgraph" {
				title := strings.TrimSpace(stmt[len("subgraph"):])
				title = strings.Trim(title, `"'`)
				if title == "" {
					title = fmt.Sprintf("Group %d", len(g.subgraphs)+1)
				}
				sg := &mfSubgraph{id: fmt.Sprintf("sg_%d", len(g.subgraphs)), title: title}
				g.subgraphs = append(g.subgraphs, sg)
				subStack = append(subStack, sg)
				continue
			}
			if low == "end" {
				if len(subStack) > 0 {
					subStack = subStack[:len(subStack)-1]
				}
				continue
			}
			curSub := ""
			if len(subStack) > 0 {
				curSub = subStack[len(subStack)-1].id
			}
			if err := g.parseFlowStatement(stmt, curSub); err != nil {
				return "", err
			}
		}
	}
	if len(g.nodes) == 0 {
		return "", errMermaidSyntax
	}
	// Populate subgraph node membership
	subMap := make(map[string]*mfSubgraph, len(g.subgraphs))
	for _, sg := range g.subgraphs {
		subMap[sg.id] = sg
	}
	for _, n := range g.nodes {
		if sg, ok := subMap[n.subgraph]; ok {
			sg.nodes = append(sg.nodes, n.id)
		}
	}
	return g.layoutAndSVG(pal)
}

func splitFlowStatements(line string) []string {
	var out []string
	var cur strings.Builder
	inQuote := byte(0)
	depth := 0
	for i := 0; i < len(line); i++ {
		c := line[i]
		if inQuote != 0 {
			cur.WriteByte(c)
			if c == inQuote {
				inQuote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			inQuote = c
			cur.WriteByte(c)
		case '[', '(', '{':
			depth++
			cur.WriteByte(c)
		case ']', ')', '}':
			if depth > 0 {
				depth--
			}
			cur.WriteByte(c)
		case ';':
			if depth == 0 {
				out = append(out, cur.String())
				cur.Reset()
				continue
			}
			cur.WriteByte(c)
		default:
			cur.WriteByte(c)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

type edgeOp struct {
	token  string
	dashed bool
	thick  bool
	arrow  bool
	biDir  bool
}

var flowEdgeOps = []edgeOp{
	{token: "<-->", arrow: true, biDir: true},
	{token: "-.->", dashed: true, arrow: true},
	{token: "==>", thick: true, arrow: true},
	{token: "-->", arrow: true},
	{token: "---", arrow: false},
	{token: "-.-", dashed: true, arrow: false},
	{token: "===", thick: true, arrow: false},
}

func (g *mfGraph) parseFlowStatement(stmt, curSub string) error {
	// Split chained edges: A --> B --> C
	type chainPart struct {
		nodeExpr string
		edge     *mfEdge
	}
	var parts []chainPart
	rem := stmt
	for {
		idx, op, label, nextStart := findNextFlowEdge(rem)
		if idx < 0 {
			parts = append(parts, chainPart{nodeExpr: strings.TrimSpace(rem)})
			break
		}
		left := strings.TrimSpace(rem[:idx])
		parts = append(parts, chainPart{
			nodeExpr: left,
			edge: &mfEdge{
				label:  label,
				dashed: op.dashed,
				thick:  op.thick,
				arrow:  op.arrow,
				biDir:  op.biDir,
			},
		})
		rem = strings.TrimSpace(rem[nextStart:])
	}

	var prevIDs []string
	for i, part := range parts {
		// Support A & B --> C
		rawNodes := splitAmpersand(part.nodeExpr)
		curIDs := make([]string, 0, len(rawNodes))
		for _, rn := range rawNodes {
			id, label, shape, err := parseFlowNodeExpr(rn)
			if err != nil {
				return err
			}
			if _, err := g.ensureNode(id, label, shape, curSub); err != nil {
				return err
			}
			curIDs = append(curIDs, id)
		}
		if i > 0 && parts[i-1].edge != nil {
			e := parts[i-1].edge
			for _, f := range prevIDs {
				for _, t := range curIDs {
					g.edges = append(g.edges, mfEdge{
						from:   f,
						to:     t,
						label:  e.label,
						dashed: e.dashed,
						thick:  e.thick,
						arrow:  e.arrow,
						biDir:  e.biDir,
					})
				}
			}
		}
		prevIDs = curIDs
	}
	return nil
}

func findNextFlowEdge(s string) (idx int, op edgeOp, label string, nextStart int) {
	inQuote := byte(0)
	depth := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inQuote != 0 {
			if c == inQuote {
				inQuote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			inQuote = c
			continue
		case '[', '(', '{':
			depth++
			continue
		case ']', ')', '}':
			if depth > 0 {
				depth--
			}
			continue
		}
		if depth > 0 {
			continue
		}
		// Check "-- label -->" syntax
		if strings.HasPrefix(s[i:], "-- ") {
			rest := s[i+3:]
			if arrowIdx := strings.Index(rest, " -->"); arrowIdx > 0 {
				lbl := strings.TrimSpace(rest[:arrowIdx])
				return i, edgeOp{token: "-->", arrow: true}, strings.Trim(lbl, `"'`), i + 3 + arrowIdx + 4
			}
		}
		for _, cand := range flowEdgeOps {
			if strings.HasPrefix(s[i:], cand.token) {
				end := i + len(cand.token)
				rest := strings.TrimLeft(s[end:], " \t")
				consumed := len(s[end:]) - len(rest)
				if strings.HasPrefix(rest, "|") {
					if closeBar := strings.IndexByte(rest[1:], '|'); closeBar >= 0 {
						lbl := strings.TrimSpace(rest[1 : 1+closeBar])
						return i, cand, strings.Trim(lbl, `"'`), end + consumed + closeBar + 2
					}
				}
				return i, cand, "", end
			}
		}
	}
	return -1, edgeOp{}, "", 0
}

func splitAmpersand(s string) []string {
	var out []string
	var cur strings.Builder
	depth := 0
	inQuote := byte(0)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inQuote != 0 {
			cur.WriteByte(c)
			if c == inQuote {
				inQuote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			inQuote = c
			cur.WriteByte(c)
		case '[', '(', '{':
			depth++
			cur.WriteByte(c)
		case ']', ')', '}':
			if depth > 0 {
				depth--
			}
			cur.WriteByte(c)
		case '&':
			if depth == 0 {
				if t := strings.TrimSpace(cur.String()); t != "" {
					out = append(out, t)
				}
				cur.Reset()
				continue
			}
			cur.WriteByte(c)
		default:
			cur.WriteByte(c)
		}
	}
	if t := strings.TrimSpace(cur.String()); t != "" {
		out = append(out, t)
	}
	return out
}

func parseFlowNodeExpr(expr string) (id, label string, shape mfShape, err error) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return "", "", mfRect, errMermaidSyntax
	}
	// Strip :::className suffix
	if idx := strings.Index(expr, ":::"); idx >= 0 {
		expr = strings.TrimSpace(expr[:idx])
	}
	openIdx := strings.IndexAny(expr, "[({")
	if openIdx < 0 {
		if strings.ContainsAny(expr, "])}") {
			return "", "", mfRect, errMermaidSyntax
		}
		return expr, expr, mfRect, nil
	}
	id = strings.TrimSpace(expr[:openIdx])
	if id == "" {
		return "", "", mfRect, errMermaidSyntax
	}
	rest := expr[openIdx:]
	type delim struct {
		open, close string
		shape       mfShape
	}
	delims := []delim{
		{"([", "])", mfStadium},
		{"((", "))", mfCircle},
		{"[(", ")]", mfDatabase},
		{"[[", "]]", mfRect},
		{"{{", "}}", mfHexagon},
		{"[", "]", mfRect},
		{"(", ")", mfRounded},
		{"{", "}", mfDiamond},
	}
	for _, d := range delims {
		if strings.HasPrefix(rest, d.open) && strings.HasSuffix(rest, d.close) && len(rest) >= len(d.open)+len(d.close) {
			inner := strings.TrimSpace(rest[len(d.open) : len(rest)-len(d.close)])
			inner = strings.Trim(inner, `"'`)
			inner = strings.ReplaceAll(inner, "<br/>", "\n")
			inner = strings.ReplaceAll(inner, "<br>", "\n")
			return id, inner, d.shape, nil
		}
	}
	return "", "", mfRect, errMermaidSyntax
}

func estimateMermaidTextWidth(s string, fontSize float64) float64 {
	var units float64
	for _, r := range s {
		if isWideMermaidRune(r) {
			units += 1.02
		} else {
			units += 0.62
		}
	}
	return units * fontSize
}

func isWideMermaidRune(r rune) bool {
	return (r >= 0x1100 && r <= 0x115F) ||
		(r >= 0x2E80 && r <= 0xA4CF) ||
		(r >= 0xAC00 && r <= 0xD7A3) ||
		(r >= 0xF900 && r <= 0xFAFF) ||
		(r >= 0xFE10 && r <= 0xFE6F) ||
		(r >= 0xFF00 && r <= 0xFF60) ||
		(r >= 0xFFE0 && r <= 0xFFE6) ||
		(r >= 0x20000 && r <= 0x2FA1F)
}

func (g *mfGraph) layoutAndSVG(pal mermaidPalette) (string, error) {
	// Measure node boxes
	for _, n := range g.nodes {
		lines := strings.Split(n.label, "\n")
		maxLineW := 0.0
		for _, l := range lines {
			if w := estimateMermaidTextWidth(l, 13); w > maxLineW {
				maxLineW = w
			}
		}
		textW := maxLineW + 28
		textH := float64(len(lines))*18 + 20
		if textW < 76 {
			textW = 76
		}
		if textH < 40 {
			textH = 40
		}
		switch n.shape {
		case mfDiamond:
			textW += 36
			textH += 22
		case mfCircle:
			side := math.Max(textW, textH)
			textW, textH = side, side
		case mfHexagon:
			textW += 24
		}
		n.w, n.h = textW, textH
	}

	// Assign layers via topological longest path, falling back to source-order BFS for cycles.
	inDeg := make(map[string]int, len(g.nodes))
	adj := make(map[string][]string, len(g.nodes))
	for _, e := range g.edges {
		if e.from == e.to {
			continue
		}
		adj[e.from] = append(adj[e.from], e.to)
		inDeg[e.to]++
	}
	var queue []string
	for _, n := range g.nodes {
		if inDeg[n.id] == 0 {
			queue = append(queue, n.id)
		}
	}
	visited := make(map[string]bool, len(g.nodes))
	drainQueue := func() {
		for len(queue) > 0 {
			u := queue[0]
			queue = queue[1:]
			if visited[u] {
				continue
			}
			visited[u] = true
			uLayer := g.nodeByID[u].layer
			for _, v := range adj[u] {
				if visited[v] {
					continue
				}
				if vn := g.nodeByID[v]; vn != nil && vn.layer < uLayer+1 {
					vn.layer = uLayer + 1
				}
				inDeg[v]--
				if inDeg[v] <= 0 {
					queue = append(queue, v)
				}
			}
		}
	}
	drainQueue()
	// Break any remaining cycles starting from the first unvisited node in source order.
	for _, n := range g.nodes {
		if visited[n.id] {
			continue
		}
		queue = append(queue, n.id)
		for len(queue) > 0 {
			u := queue[0]
			queue = queue[1:]
			if visited[u] {
				continue
			}
			visited[u] = true
			uLayer := g.nodeByID[u].layer
			for _, v := range adj[u] {
				if visited[v] {
					continue
				}
				if vn := g.nodeByID[v]; vn != nil && vn.layer < uLayer+1 {
					vn.layer = uLayer + 1
				}
				queue = append(queue, v)
			}
		}
	}

	maxLayer := 0
	for _, n := range g.nodes {
		if n.layer > maxLayer {
			maxLayer = n.layer
		}
	}
	layers := make([][]*mfNode, maxLayer+1)
	for _, n := range g.nodes {
		layers[n.layer] = append(layers[n.layer], n)
	}

	if g.dir == "BT" || g.dir == "RL" {
		for i, j := 0, len(layers)-1; i < j; i, j = i+1, j-1 {
			layers[i], layers[j] = layers[j], layers[i]
		}
	}

	horizontal := g.dir == "LR" || g.dir == "RL"
	const pad = 28.0
	const gapMain = 56.0
	const gapCross = 28.0

	// Compute layer sizes and cross-axis totals
	layerMain := make([]float64, len(layers))
	layerCross := make([]float64, len(layers))
	maxCross := 0.0
	for i, l := range layers {
		cross := 0.0
		mainMax := 0.0
		for j, n := range l {
			if j > 0 {
				cross += gapCross
			}
			if horizontal {
				cross += n.h
				if n.w > mainMax {
					mainMax = n.w
				}
			} else {
				cross += n.w
				if n.h > mainMax {
					mainMax = n.h
				}
			}
		}
		layerMain[i] = mainMax
		layerCross[i] = cross
		if cross > maxCross {
			maxCross = cross
		}
	}

	mainPos := pad
	for i, l := range layers {
		crossPos := pad + (maxCross-layerCross[i])/2
		for _, n := range l {
			if horizontal {
				n.x = mainPos + (layerMain[i]-n.w)/2
				n.y = crossPos
				crossPos += n.h + gapCross
			} else {
				n.x = crossPos
				n.y = mainPos + (layerMain[i]-n.h)/2
				crossPos += n.w + gapCross
			}
		}
		mainPos += layerMain[i] + gapMain
	}

	totalMain := mainPos - gapMain + pad
	totalCross := maxCross + pad*2
	hasBackEdge := false
	for _, e := range g.edges {
		u, v := g.nodeByID[e.from], g.nodeByID[e.to]
		if u != nil && v != nil && u.layer > v.layer {
			hasBackEdge = true
			break
		}
	}
	if hasBackEdge {
		totalCross += 36
	}
	var svgW, svgH float64
	if horizontal {
		svgW, svgH = totalMain, totalCross
	} else {
		svgW, svgH = totalCross, totalMain
	}
	if svgW > maxMermaidDimension || svgH > maxMermaidDimension {
		return "", errMermaidOversized
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" width="%.0f" height="%.0f" viewBox="0 0 %.0f %.0f">`, svgW, svgH, svgW, svgH)
	fmt.Fprintf(&b, `<rect width="%.0f" height="%.0f" rx="8" fill="%s"/>`, svgW, svgH, pal.bg)

	// Subgraphs
	for _, sg := range g.subgraphs {
		if len(sg.nodes) == 0 {
			continue
		}
		minX, minY := math.MaxFloat64, math.MaxFloat64
		maxX, maxY := -math.MaxFloat64, -math.MaxFloat64
		for _, nid := range sg.nodes {
			n := g.nodeByID[nid]
			if n == nil {
				continue
			}
			minX = math.Min(minX, n.x)
			minY = math.Min(minY, n.y)
			maxX = math.Max(maxX, n.x+n.w)
			maxY = math.Max(maxY, n.y+n.h)
		}
		sx, sy := minX-14, minY-24
		sw, sh := (maxX-minX)+28, (maxY-minY)+38
		fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="8" fill="%s" stroke="%s" stroke-width="1.2" stroke-dasharray="4 3"/>`,
			sx, sy, sw, sh, pal.subFill, pal.subStroke)
		fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" font-size="11" font-weight="600" fill="%s">%s</text>`,
			sx+10, sy+15, pal.mutedText, html.EscapeString(sg.title))
	}

	// Edges
	for _, e := range g.edges {
		u, v := g.nodeByID[e.from], g.nodeByID[e.to]
		if u == nil || v == nil {
			continue
		}
		strokeW := "1.5"
		if e.thick {
			strokeW = "2.6"
		}
		dash := ""
		if e.dashed {
			dash = ` stroke-dasharray="5 4"`
		}
		if u.layer > v.layer {
			// Curve back-edges smoothly around intermediate nodes.
			var x1, y1, x2, y2, cx, cy, lx, ly float64
			if horizontal {
				x1, y1 = u.x+u.w/2, u.y+u.h
				x2, y2 = v.x+v.w/2, v.y+v.h
				cx = (x1 + x2) / 2
				cy = svgH - 12
				lx, ly = cx, (y1+2*cy+y2)/4
			} else {
				x1, y1 = u.x+u.w, u.y+u.h/2
				x2, y2 = v.x+v.w, v.y+v.h/2
				cx = svgW - 12
				cy = (y1 + y2) / 2
				lx, ly = (x1+2*cx+x2)/4, cy
			}
			fmt.Fprintf(&b, `<path d="M %.1f %.1f Q %.1f %.1f %.1f %.1f" fill="none" stroke="%s" stroke-width="%s"%s/>`,
				x1, y1, cx, cy, x2, y2, pal.edgeStroke, strokeW, dash)
			if e.arrow {
				writeArrowhead(&b, cx, cy, x2, y2, pal.edgeStroke)
			}
			if e.label != "" {
				lw := estimateMermaidTextWidth(e.label, 11) + 12
				fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="18" rx="4" fill="%s" stroke="%s" stroke-width="0.8"/>`,
					lx-lw/2, ly-9, lw, pal.bg, pal.subStroke)
				fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" text-anchor="middle" font-size="11" fill="%s">%s</text>`,
					lx, ly+4, pal.mutedText, html.EscapeString(e.label))
			}
			continue
		}
		x1, y1, x2, y2 := edgeAnchors(u, v, horizontal)
		fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="%s"%s/>`,
			x1, y1, x2, y2, pal.edgeStroke, strokeW, dash)
		if e.arrow {
			writeArrowhead(&b, x1, y1, x2, y2, pal.edgeStroke)
		}
		if e.biDir {
			writeArrowhead(&b, x2, y2, x1, y1, pal.edgeStroke)
		}
		if e.label != "" {
			mx, my := (x1+x2)/2, (y1+y2)/2
			lw := estimateMermaidTextWidth(e.label, 11) + 12
			fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="18" rx="4" fill="%s" stroke="%s" stroke-width="0.8"/>`,
				mx-lw/2, my-9, lw, pal.bg, pal.subStroke)
			fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" text-anchor="middle" font-size="11" fill="%s">%s</text>`,
				mx, my+4, pal.mutedText, html.EscapeString(e.label))
		}
	}

	// Nodes
	for _, n := range g.nodes {
		writeFlowNode(&b, n, pal)
	}
	b.WriteString(`</svg>`)
	return b.String(), nil
}

func edgeAnchors(u, v *mfNode, horizontal bool) (x1, y1, x2, y2 float64) {
	ucx, ucy := u.x+u.w/2, u.y+u.h/2
	vcx, vcy := v.x+v.w/2, v.y+v.h/2
	if horizontal {
		if vcx >= ucx {
			return u.x + u.w, ucy, v.x, vcy
		}
		return u.x, ucy, v.x + v.w, vcy
	}
	if vcy >= ucy {
		return ucx, u.y + u.h, vcx, v.y
	}
	return ucx, u.y, vcx, v.y + v.h
}

func writeArrowhead(b *strings.Builder, x1, y1, x2, y2 float64, color string) {
	ang := math.Atan2(y2-y1, x2-x1)
	const sz = 8.0
	p1x := x2 - sz*math.Cos(ang-0.45)
	p1y := y2 - sz*math.Sin(ang-0.45)
	p2x := x2 - sz*math.Cos(ang+0.45)
	p2y := y2 - sz*math.Sin(ang+0.45)
	fmt.Fprintf(b, `<polygon points="%.1f,%.1f %.1f,%.1f %.1f,%.1f" fill="%s"/>`,
		x2, y2, p1x, p1y, p2x, p2y, color)
}

func writeFlowNode(b *strings.Builder, n *mfNode, pal mermaidPalette) {
	cx, cy := n.x+n.w/2, n.y+n.h/2
	switch n.shape {
	case mfRounded:
		fmt.Fprintf(b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="8" fill="%s" stroke="%s" stroke-width="1.4"/>`,
			n.x, n.y, n.w, n.h, pal.nodeFill, pal.nodeStroke)
	case mfStadium:
		r := n.h / 2
		fmt.Fprintf(b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="%.1f" fill="%s" stroke="%s" stroke-width="1.4"/>`,
			n.x, n.y, n.w, n.h, r, pal.nodeFill, pal.nodeStroke)
	case mfCircle:
		r := math.Min(n.w, n.h) / 2
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="%.1f" fill="%s" stroke="%s" stroke-width="1.4"/>`,
			cx, cy, r, pal.nodeFill, pal.nodeStroke)
	case mfDiamond:
		fmt.Fprintf(b, `<polygon points="%.1f,%.1f %.1f,%.1f %.1f,%.1f %.1f,%.1f" fill="%s" stroke="%s" stroke-width="1.4"/>`,
			cx, n.y, n.x+n.w, cy, cx, n.y+n.h, n.x, cy, pal.nodeFill, pal.nodeStroke)
	case mfHexagon:
		ins := 12.0
		fmt.Fprintf(b, `<polygon points="%.1f,%.1f %.1f,%.1f %.1f,%.1f %.1f,%.1f %.1f,%.1f %.1f,%.1f" fill="%s" stroke="%s" stroke-width="1.4"/>`,
			n.x+ins, n.y, n.x+n.w-ins, n.y, n.x+n.w, cy, n.x+n.w-ins, n.y+n.h, n.x+ins, n.y+n.h, n.x, cy, pal.nodeFill, pal.nodeStroke)
	case mfDatabase:
		fmt.Fprintf(b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="6" fill="%s" stroke="%s" stroke-width="1.4"/>`,
			n.x, n.y+4, n.w, n.h-8, pal.nodeFill, pal.nodeStroke)
		fmt.Fprintf(b, `<ellipse cx="%.1f" cy="%.1f" rx="%.1f" ry="5" fill="%s" stroke="%s" stroke-width="1.4"/>`,
			cx, n.y+5, n.w/2, pal.nodeFill, pal.nodeStroke)
	default:
		fmt.Fprintf(b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="4" fill="%s" stroke="%s" stroke-width="1.4"/>`,
			n.x, n.y, n.w, n.h, pal.nodeFill, pal.nodeStroke)
	}
	lines := strings.Split(n.label, "\n")
	startY := cy - float64(len(lines)-1)*9 + 4.5
	for i, line := range lines {
		fmt.Fprintf(b, `<text x="%.1f" y="%.1f" text-anchor="middle" font-size="13" fill="%s">%s</text>`,
			cx, startY+float64(i)*18, pal.text, html.EscapeString(line))
	}
}

// --- Sequence Diagram Renderer ---

type seqActor struct {
	id    string
	label string
}

type seqEvent struct {
	isNote bool
	from   string
	to     string
	text   string
	dashed bool
}

func renderMermaidSequence(lines []string, pal mermaidPalette) (string, error) {
	var actors []*seqActor
	actorIdx := make(map[string]int)
	ensureActor := func(id, label string) error {
		id = strings.TrimSpace(id)
		if id == "" {
			return errMermaidSyntax
		}
		if idx, ok := actorIdx[id]; ok {
			if label != "" {
				actors[idx].label = label
			}
			return nil
		}
		if len(actors) >= maxMermaidNodes {
			return errMermaidOversized
		}
		if label == "" {
			label = id
		}
		actorIdx[id] = len(actors)
		actors = append(actors, &seqActor{id: id, label: label})
		return nil
	}

	var events []seqEvent
	seqOps := []struct {
		tok    string
		dashed bool
	}{
		{"-->>", true},
		{"->>", false},
		{"-->", true},
		{"->", false},
		{"--x", true},
		{"-x", false},
	}

	for _, line := range lines {
		low := strings.ToLower(line)
		if strings.HasPrefix(low, "participant ") || strings.HasPrefix(low, "actor ") {
			rest := strings.TrimSpace(line[strings.IndexByte(line, ' ')+1:])
			id, label := rest, rest
			if asIdx := strings.Index(strings.ToLower(rest), " as "); asIdx > 0 {
				id = strings.TrimSpace(rest[:asIdx])
				label = strings.TrimSpace(rest[asIdx+4:])
			}
			if err := ensureActor(id, label); err != nil {
				return "", err
			}
			continue
		}
		if strings.HasPrefix(low, "note ") {
			if colon := strings.IndexByte(line, ':'); colon > 0 {
				hdr := strings.TrimSpace(line[5:colon])
				txt := strings.TrimSpace(line[colon+1:])
				parts := strings.Fields(hdr)
				target := ""
				if len(parts) > 0 {
					target = strings.Split(parts[len(parts)-1], ",")[0]
				}
				if target != "" {
					if err := ensureActor(target, ""); err != nil {
						return "", err
					}
					events = append(events, seqEvent{isNote: true, from: target, to: target, text: txt})
				}
			}
			continue
		}
		if strings.HasPrefix(low, "autonumber") || strings.HasPrefix(low, "activate ") ||
			strings.HasPrefix(low, "deactivate ") || low == "end" ||
			strings.HasPrefix(low, "loop ") || strings.HasPrefix(low, "alt ") ||
			strings.HasPrefix(low, "else") || strings.HasPrefix(low, "opt ") {
			continue
		}
		relPart, msg := line, ""
		if colon := strings.IndexByte(line, ':'); colon >= 0 {
			relPart = strings.TrimSpace(line[:colon])
			msg = strings.TrimSpace(line[colon+1:])
		}
		bestIdx, bestOpIdx := -1, -1
		for i, op := range seqOps {
			if idx := strings.Index(relPart, op.tok); idx > 0 {
				if bestIdx < 0 || idx < bestIdx || (idx == bestIdx && len(op.tok) > len(seqOps[bestOpIdx].tok)) {
					bestIdx = idx
					bestOpIdx = i
				}
			}
		}
		if bestOpIdx < 0 {
			return "", errMermaidSyntax
		}
		op := seqOps[bestOpIdx]
		from := strings.TrimSpace(relPart[:bestIdx])
		to := strings.TrimLeft(strings.TrimSpace(relPart[bestIdx+len(op.tok):]), "+-")
		if from == "" || to == "" {
			return "", errMermaidSyntax
		}
		if err := ensureActor(from, ""); err != nil {
			return "", err
		}
		if err := ensureActor(to, ""); err != nil {
			return "", err
		}
		events = append(events, seqEvent{from: from, to: to, text: msg, dashed: op.dashed})
	}
	if len(actors) == 0 {
		return "", errMermaidSyntax
	}

	const padX = 24.0
	const padY = 20.0
	const boxH = 34.0
	const rowH = 44.0

	boxW := 112.0
	for _, act := range actors {
		if w := estimateMermaidTextWidth(act.label, 12) + 24; w > boxW {
			boxW = w
		}
	}
	colW := math.Max(148.0, boxW+36.0)

	cx := func(id string) float64 {
		return padX + float64(actorIdx[id])*colW + colW/2
	}

	svgW := padX*2 + float64(len(actors))*colW
	for _, ev := range events {
		x1 := cx(ev.from)
		if ev.isNote {
			nw := math.Max(90, estimateMermaidTextWidth(ev.text, 11)+18)
			if right := x1 + nw/2 + padX; right > svgW {
				svgW = right
			}
		} else if ev.from == ev.to {
			selfRight := x1 + 42 + estimateMermaidTextWidth(ev.text, 12) + padX
			if selfRight > svgW {
				svgW = selfRight
			}
		}
	}
	svgH := padY*2 + boxH*2 + float64(len(events))*rowH + 28
	if svgW > maxMermaidDimension || svgH > maxMermaidDimension {
		return "", errMermaidOversized
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" width="%.0f" height="%.0f" viewBox="0 0 %.0f %.0f">`, svgW, svgH, svgW, svgH)
	fmt.Fprintf(&b, `<rect width="%.0f" height="%.0f" rx="8" fill="%s"/>`, svgW, svgH, pal.bg)

	topY := padY
	botY := svgH - padY - boxH
	for _, act := range actors {
		x := cx(act.id)
		fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="1.2" stroke-dasharray="4 4"/>`,
			x, topY+boxH, x, botY, pal.subStroke)
		for _, by := range []float64{topY, botY} {
			fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="6" fill="%s" stroke="%s" stroke-width="1.4"/>`,
				x-boxW/2, by, boxW, boxH, pal.nodeFill, pal.nodeStroke)
			fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" text-anchor="middle" font-size="12" font-weight="600" fill="%s">%s</text>`,
				x, by+21, pal.text, html.EscapeString(act.label))
		}
	}

	for i, ev := range events {
		y := topY + boxH + 28 + float64(i)*rowH
		x1, x2 := cx(ev.from), cx(ev.to)
		if ev.isNote {
			nw := math.Max(90, estimateMermaidTextWidth(ev.text, 11)+18)
			fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="24" rx="4" fill="%s" stroke="%s" stroke-width="1.1"/>`,
				x1-nw/2, y-14, nw, pal.noteFill, pal.noteStroke)
			fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" text-anchor="middle" font-size="11" fill="%s">%s</text>`,
				x1, y+2, pal.text, html.EscapeString(ev.text))
			continue
		}
		dash := ""
		if ev.dashed {
			dash = ` stroke-dasharray="5 4"`
		}
		if ev.from == ev.to {
			// Self message loop
			fmt.Fprintf(&b, `<path d="M %.1f %.1f L %.1f %.1f L %.1f %.1f L %.1f %.1f" fill="none" stroke="%s" stroke-width="1.5"%s/>`,
				x1, y-6, x1+36, y-6, x1+36, y+12, x1, y+12, pal.edgeStroke, dash)
			writeArrowhead(&b, x1+36, y+12, x1, y+12, pal.edgeStroke)
			if ev.text != "" {
				fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" font-size="12" fill="%s">%s</text>`,
					x1+42, y+6, pal.text, html.EscapeString(ev.text))
			}
			continue
		}
		fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="1.5"%s/>`,
			x1, y, x2, y, pal.edgeStroke, dash)
		writeArrowhead(&b, x1, y, x2, y, pal.edgeStroke)
		if ev.text != "" {
			fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" text-anchor="middle" font-size="12" fill="%s">%s</text>`,
				(x1+x2)/2, y-7, pal.text, html.EscapeString(ev.text))
		}
	}

	b.WriteString(`</svg>`)
	return b.String(), nil
}

// --- Pie Chart Renderer ---

type pieSlice struct {
	label string
	value float64
}

func renderMermaidPie(lines []string, pal mermaidPalette) (string, error) {
	title := ""
	var slices []pieSlice
	total := 0.0

	headerRest := strings.TrimSpace(lines[0][3:])
	if strings.HasPrefix(strings.ToLower(headerRest), "showdata") {
		headerRest = strings.TrimSpace(headerRest[len("showdata"):])
	}
	if strings.HasPrefix(strings.ToLower(headerRest), "title ") {
		title = strings.TrimSpace(headerRest[6:])
	}

	for _, line := range lines[1:] {
		if strings.HasPrefix(strings.ToLower(line), "title ") {
			title = strings.TrimSpace(line[6:])
			continue
		}
		colon := strings.LastIndexByte(line, ':')
		if colon <= 0 {
			return "", errMermaidSyntax
		}
		lbl := strings.Trim(strings.TrimSpace(line[:colon]), `"'`)
		val, err := strconv.ParseFloat(strings.TrimSpace(line[colon+1:]), 64)
		if err != nil || val <= 0 || math.IsNaN(val) || math.IsInf(val, 0) {
			return "", errMermaidSyntax
		}
		if len(slices) >= maxMermaidNodes {
			return "", errMermaidOversized
		}
		slices = append(slices, pieSlice{label: lbl, value: val})
		total += val
	}
	if len(slices) == 0 || total <= 0 {
		return "", errMermaidSyntax
	}

	const r = 74.0
	cx, cy := 110.0, 108.0
	if title != "" {
		cy += 20
	}
	svgW := 380.0
	svgH := math.Max(cy+r+24, float64(len(slices))*24+60)
	if svgW > maxMermaidDimension || svgH > maxMermaidDimension {
		return "", errMermaidOversized
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" width="%.0f" height="%.0f" viewBox="0 0 %.0f %.0f">`, svgW, svgH, svgW, svgH)
	fmt.Fprintf(&b, `<rect width="%.0f" height="%.0f" rx="8" fill="%s"/>`, svgW, svgH, pal.bg)
	if title != "" {
		fmt.Fprintf(&b, `<text x="%.1f" y="28" text-anchor="middle" font-size="14" font-weight="600" fill="%s">%s</text>`,
			svgW/2, pal.text, html.EscapeString(title))
	}

	ang := -math.Pi / 2
	for i, sl := range slices {
		col := pal.piePalette[i%len(pal.piePalette)]
		sweep := (sl.value / total) * 2 * math.Pi
		if len(slices) == 1 {
			fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="%.1f" fill="%s"/>`, cx, cy, r, col)
		} else {
			x1, y1 := cx+r*math.Cos(ang), cy+r*math.Sin(ang)
			x2, y2 := cx+r*math.Cos(ang+sweep), cy+r*math.Sin(ang+sweep)
			large := 0
			if sweep > math.Pi {
				large = 1
			}
			fmt.Fprintf(&b, `<path d="M %.1f %.1f L %.1f %.1f A %.1f %.1f 0 %d 1 %.1f %.1f Z" fill="%s" stroke="%s" stroke-width="1.2"/>`,
				cx, cy, x1, y1, r, r, large, x2, y2, col, pal.bg)
		}
		ang += sweep

		ly := 48.0 + float64(i)*24
		if title != "" {
			ly += 16
		}
		pct := sl.value / total * 100
		fmt.Fprintf(&b, `<rect x="210" y="%.1f" width="12" height="12" rx="3" fill="%s"/>`, ly-10, col)
		fmt.Fprintf(&b, `<text x="230" y="%.1f" font-size="12" fill="%s">%s (%.0f%%)</text>`,
			ly, pal.text, html.EscapeString(sl.label), pct)
	}
	b.WriteString(`</svg>`)
	return b.String(), nil
}

// --- State Diagram Renderer ---

func renderMermaidState(lines []string, pal mermaidPalette) (string, error) {
	g := newMFGraph("TD")
	aliases := map[string]string{}
	for _, line := range lines {
		if strings.HasPrefix(strings.ToLower(line), "direction ") {
			d := strings.ToUpper(strings.TrimSpace(line[10:]))
			if d == "LR" || d == "RL" || d == "TD" || d == "TB" || d == "BT" {
				g.dir = d
			}
			continue
		}
		if strings.HasPrefix(strings.ToLower(line), "state ") {
			rest := strings.TrimSpace(line[6:])
			if asIdx := strings.Index(strings.ToLower(rest), " as "); asIdx > 0 {
				lbl := strings.Trim(strings.TrimSpace(rest[:asIdx]), `"'`)
				id := strings.TrimSpace(rest[asIdx+4:])
				aliases[id] = lbl
				if _, err := g.ensureNode(id, lbl, mfRounded, ""); err != nil {
					return "", err
				}
			}
			continue
		}
		if idx := strings.Index(line, "-->"); idx > 0 {
			from := strings.TrimSpace(line[:idx])
			rest := strings.TrimSpace(line[idx+3:])
			to, label := rest, ""
			if colon := strings.IndexByte(rest, ':'); colon >= 0 {
				to = strings.TrimSpace(rest[:colon])
				label = strings.TrimSpace(rest[colon+1:])
			}
			fromID, fromLabel, fromShape := normalizeStateNode(from, true, aliases)
			toID, toLabel, toShape := normalizeStateNode(to, false, aliases)
			if _, err := g.ensureNode(fromID, fromLabel, fromShape, ""); err != nil {
				return "", err
			}
			if _, err := g.ensureNode(toID, toLabel, toShape, ""); err != nil {
				return "", err
			}
			g.edges = append(g.edges, mfEdge{from: fromID, to: toID, label: label, arrow: true})
		}
	}
	if len(g.nodes) == 0 {
		return "", errMermaidSyntax
	}
	return g.layoutAndSVG(pal)
}

func normalizeStateNode(raw string, isFrom bool, aliases map[string]string) (id, label string, shape mfShape) {
	if raw == "[*]" {
		if isFrom {
			return "__start__", "●", mfCircle
		}
		return "__end__", "◉", mfCircle
	}
	if lbl, ok := aliases[raw]; ok {
		return raw, lbl, mfRounded
	}
	return raw, raw, mfRounded
}

// --- Class Diagram Renderer ---

func renderMermaidClass(lines []string, pal mermaidPalette) (string, error) {
	g := newMFGraph("TD")
	inClass := ""
	classMembers := map[string][]string{}
	relOps := []struct {
		tok     string
		dashed  bool
		arrow   bool
		reverse bool
	}{
		{"<|--", false, true, true},
		{"<|..", true, true, true},
		{"--|>", false, true, false},
		{"..|>", true, true, false},
		{"<--", false, true, true},
		{"<..", true, true, true},
		{"*--", false, true, true},
		{"o--", false, true, true},
		{"--*", false, true, false},
		{"--o", false, true, false},
		{"-->", false, true, false},
		{"..>", true, true, false},
		{"..", true, false, false},
		{"--", false, false, false},
	}

	for _, line := range lines {
		if inClass != "" {
			if line == "}" {
				inClass = ""
				continue
			}
			classMembers[inClass] = append(classMembers[inClass], line)
			continue
		}
		if strings.HasPrefix(strings.ToLower(line), "class ") {
			rest := strings.TrimSpace(line[6:])
			openBrace := strings.HasSuffix(rest, "{")
			name := strings.TrimSpace(strings.TrimSuffix(rest, "{"))
			if name == "" {
				return "", errMermaidSyntax
			}
			if _, err := g.ensureNode(name, name, mfRect, ""); err != nil {
				return "", err
			}
			if openBrace {
				inClass = name
			}
			continue
		}
		relPart, lbl := line, ""
		if colon := strings.IndexByte(line, ':'); colon >= 0 {
			relPart = strings.TrimSpace(line[:colon])
			lbl = strings.TrimSpace(line[colon+1:])
		}
		bestIdx, bestOpIdx := -1, -1
		for i, op := range relOps {
			if idx := strings.Index(relPart, op.tok); idx > 0 {
				if bestIdx < 0 || idx < bestIdx || (idx == bestIdx && len(op.tok) > len(relOps[bestOpIdx].tok)) {
					bestIdx = idx
					bestOpIdx = i
				}
			}
		}
		if bestOpIdx >= 0 {
			op := relOps[bestOpIdx]
			left := strings.TrimSpace(relPart[:bestIdx])
			right := strings.TrimSpace(relPart[bestIdx+len(op.tok):])
			if left == "" || right == "" {
				return "", errMermaidSyntax
			}
			if _, err := g.ensureNode(left, left, mfRect, ""); err != nil {
				return "", err
			}
			if _, err := g.ensureNode(right, right, mfRect, ""); err != nil {
				return "", err
			}
			from, to := left, right
			if op.reverse {
				from, to = right, left
			}
			g.edges = append(g.edges, mfEdge{from: from, to: to, label: lbl, dashed: op.dashed, arrow: op.arrow})
		}
	}
	if inClass != "" {
		return "", errMermaidSyntax
	}
	for id, members := range classMembers {
		if n := g.nodeByID[id]; n != nil && len(members) > 0 {
			n.label = id + "\n" + strings.Join(members, "\n")
		}
	}
	if len(g.nodes) == 0 {
		return "", errMermaidSyntax
	}
	return g.layoutAndSVG(pal)
}
