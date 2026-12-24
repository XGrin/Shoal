package ui

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

func TestChatMarkdownOptsWiringAndIsolation(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	app := NewApp(mock, Options{Lang: LangEN, Theme: ThemeLight})

	opts := app.chatMarkdownOpts()
	if opts == nil {
		t.Fatal("chatMarkdownOpts returned nil")
	}
	wantExt := parser.Default | parser.ExtDollarMath
	if opts.Extensions != wantExt {
		t.Fatalf("Extensions = %v, want %v", opts.Extensions, wantExt)
	}
	if opts.Code == nil || opts.Code["mermaid"] == nil {
		t.Fatal("expected Code[\"mermaid\"] hook to be registered")
	}
	if opts.Math == nil {
		t.Fatal("expected Math hook to be registered")
	}
	if opts.InlineMath == nil {
		t.Fatal("expected InlineMath hook to be registered")
	}
	if opts.OnLink == nil {
		t.Fatal("expected OnLink to remain wired")
	}

	// Base mdOpts and GitHub panel markdown must keep their existing behavior.
	if app.mdOpts.Code != nil || app.mdOpts.Math != nil || app.mdOpts.InlineMath != nil || app.mdOpts.Extensions != 0 {
		t.Fatalf("base mdOpts should not be mutated by chatMarkdownOpts: ext=%v code=%v math=%v inline=%v",
			app.mdOpts.Extensions, app.mdOpts.Code != nil, app.mdOpts.Math != nil, app.mdOpts.InlineMath != nil)
	}
	ghOpts, cancel := githubMarkdown(&app.mdOpts, func(string) {})
	defer cancel()
	if ghOpts.Extensions&parser.ExtDollarMath != 0 || ghOpts.Code != nil || ghOpts.Math != nil || ghOpts.InlineMath != nil {
		t.Fatalf("githubMarkdown should stay isolated from chat Mermaid/LaTeX hooks: ext=%v code=%v math=%v inline=%v",
			ghOpts.Extensions, ghOpts.Code != nil, ghOpts.Math != nil, ghOpts.InlineMath != nil)
	}
}

func TestChatMarkdownOptsCacheInvalidation(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	app := NewApp(mock, Options{Lang: LangEN, Theme: ThemeLight})

	first := app.chatMarkdownOpts()
	second := app.chatMarkdownOpts()
	if first != second {
		t.Fatal("expected chatMarkdownOpts to reuse cached sessionMDOpts when unchanged")
	}

	// Theme change invalidates sessionMDOpts
	app.themeMode.Set(ThemeDark)
	afterTheme := app.chatMarkdownOpts()
	if afterTheme == first {
		t.Fatal("expected chatMarkdownOpts to invalidate when theme changes")
	}

	// Font size / mdRevision change invalidates sessionMDOpts
	prev := app.appPrefs.Peek()
	next := prev
	next.TextSize = "large"
	app.applyAppPrefsSideEffects(prev, next)
	afterRev := app.chatMarkdownOpts()
	if afterRev == afterTheme {
		t.Fatal("expected chatMarkdownOpts to invalidate when mdRevision/font size changes")
	}

	// Session lifecycle reset (conversation_state.go:L525 / L908 pattern)
	app.sessionMDOpts = nil
	afterReset := app.chatMarkdownOpts()
	if afterReset == afterRev {
		t.Fatal("expected chatMarkdownOpts to rebuild after sessionMDOpts reset")
	}
}

func TestChatMarkdownExtDollarMathCurrencyGuards(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	app := NewApp(mock, Options{Lang: LangEN, Theme: ThemeLight})
	opts := app.chatMarkdownOpts()
	opts.Reveal = &markdown.Reveal{Unit: markdown.AtOnce, Fade: -1}

	src := "Costs $5 and $10 total, while $x_i^2$ and \\(\\alpha + \\beta\\) render.\n"
	tt := newUITester(t, func() {
		myui.Column().Style(s.Width(640), s.Padding(12)).Children(func() {
			markdown.View(src, opts)
		})
	}, 700, 220)
	defer tt.Close()

	tt.Frame()
	joined := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joined, "$5") || !strings.Contains(joined, "$10") {
		t.Fatalf("currency amounts should stay plain text; got texts: %q", tt.Texts())
	}
	if strings.Count(joined, "￼") != 2 {
		t.Fatalf("expected 2 inline math objects (for $x_i^2$ and \\(\\alpha + \\beta\\)), got texts: %q", tt.Texts())
	}

	// Copying inline math preserves raw TeX source with delimiters.
	var textStr string
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, "Costs $5") {
			textStr = txt
			break
		}
	}
	r, ok := tt.Find(textStr)
	if !ok {
		t.Fatalf("could not locate paragraph %q", textStr)
	}
	tt.ClickAt(myui.Point{X: r.X + 4, Y: r.Y + r.H/2})
	tt.Command("selectAll")
	tt.Command("copy")
	wantCopy := "Costs $5 and $10 total, while $x_i^2$ and \\(\\alpha + \\beta\\) render."
	if got := tt.Clipboard(); got != wantCopy {
		t.Fatalf("copied text = %q, want %q", got, wantCopy)
	}
}

func TestChatMermaidStreamingDeferralToggleAndLightbox(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	app := NewApp(mock, Options{Lang: LangEN, Theme: ThemeLight})

	var renderCalls atomic.Int32
	mermaid := newChatMermaid(app)
	mermaid.render = func(code string, dark bool) (*myui.SVG, []byte, error) {
		renderCalls.Add(1)
		return renderMermaidSVG(code, dark)
	}

	opts := &markdown.Options{
		Theme:      app.mdOpts.Theme,
		Extensions: parser.Default | parser.ExtDollarMath,
		Reveal:     &markdown.Reveal{Unit: markdown.AtOnce, Fade: -1},
		Code: map[string]func(*markdown.CodeBlockView){
			"mermaid": mermaid.codeBlock,
		},
	}

	srcSig := myui.NewSignal("```mermaid\ngraph TD\n  A[Start] --> B[End]\n")
	doneSig := myui.NewSignal(false)

	tt := newUITester(t, func() {
		app.ctx = myui.Current()
		myui.Column().Style(s.Width(640), s.Padding(12)).Children(func() {
			markdown.Stream(srcSig, doneSig, opts)
		})
	}, 720, 520)
	defer tt.Close()

	// While fence is still open, Mermaid must NOT render and must show raw source.
	tt.Frame()
	tt.Frame()
	if got := renderCalls.Load(); got != 0 {
		t.Fatalf("render called %d times while mermaid fence is still open; want 0", got)
	}
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "A[Start] --> B[End]") {
		t.Fatalf("expected raw mermaid source while streaming; got %q", tt.Texts())
	}

	// Close the fence and finish streaming.
	srcSig.Set("```mermaid\ngraph TD\n  A[Start] --> B[End]\n```\n")
	doneSig.Set(true)

	// Wait for async render to land on the UI thread.
	deadline := time.Now().Add(3 * time.Second)
	var diagramInfo myui.AccessInfo
	var foundDiagram bool
	for time.Now().Before(deadline) {
		tt.Frame()
		for _, info := range tt.AccessAll() {
			if info.Role == myui.RoleImage && info.Name == "Mermaid diagram" {
				diagramInfo = info
				foundDiagram = true
				break
			}
		}
		if foundDiagram {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !foundDiagram {
		t.Fatalf("expected rendered Mermaid diagram after fence closes; renderCalls=%d texts=%q", renderCalls.Load(), tt.Texts())
	}
	if got := renderCalls.Load(); got != 1 {
		t.Fatalf("expected exactly 1 render call after fence closed, got %d", got)
	}

	// Click Source toggle -> shows raw source.
	srcRect, ok := tt.Find("Source")
	if !ok {
		t.Fatalf("expected Source toggle button; texts=%q", tt.Texts())
	}
	tt.ClickAt(myui.Point{X: srcRect.X + srcRect.W/2, Y: srcRect.Y + srcRect.H/2})
	tt.Frame()
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "A[Start] --> B[End]") {
		t.Fatalf("expected raw mermaid source after clicking Source; texts=%q", tt.Texts())
	}

	// Click Preview toggle -> returns to cached diagram without re-rendering.
	prevRect, ok := tt.Find("Preview")
	if !ok {
		t.Fatalf("expected Preview toggle button; texts=%q", tt.Texts())
	}
	tt.ClickAt(myui.Point{X: prevRect.X + prevRect.W/2, Y: prevRect.Y + prevRect.H/2})
	tt.Frame()
	if got := renderCalls.Load(); got != 1 {
		t.Fatalf("expected cached diagram reuse on Preview toggle, got %d renders", got)
	}

	// Click the rendered diagram -> opens imageViewer lightbox showing "diagram.svg".
	tt.ClickAt(myui.Point{
		X: diagramInfo.Bounds.X + diagramInfo.Bounds.W/2,
		Y: diagramInfo.Bounds.Y + diagramInfo.Bounds.H/2,
	})
	tt.Frame()
	tt.Frame()
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "diagram.svg") {
		t.Fatalf("expected imageViewer lightbox to open with diagram.svg; texts=%q", tt.Texts())
	}
}

func TestChatMermaidBoundedCacheAndThemeSwitch(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	app := NewApp(mock, Options{Lang: LangEN, Theme: ThemeLight})

	var calls atomic.Int32
	m := newChatMermaid(app)
	m.render = func(code string, dark bool) (*myui.SVG, []byte, error) {
		calls.Add(1)
		return renderMermaidSVG(code, dark)
	}

	diagram := "graph LR\n  A --> B"
	sig1 := m.lookupOrStart(nil, diagram, false)
	sig2 := m.lookupOrStart(nil, diagram, false)
	if sig1 != sig2 {
		t.Fatal("expected cache hit to return identical signal")
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 render call for cached key, got %d", calls.Load())
	}

	// Dark theme uses a distinct cache key.
	sigDark := m.lookupOrStart(nil, diagram, true)
	if sigDark == sig1 {
		t.Fatal("expected different cache entry for dark theme")
	}
	if calls.Load() != 2 {
		t.Fatalf("expected 2 render calls across light and dark themes, got %d", calls.Load())
	}

	// Bounded cache evicts oldest entries beyond maxMermaidCacheEntries.
	for i := range maxMermaidCacheEntries + 10 {
		m.lookupOrStart(nil, fmt.Sprintf("graph TD\n  N%d --> M%d", i, i), false)
	}
	m.mu.Lock()
	cacheLen := len(m.entries)
	m.mu.Unlock()
	if cacheLen > maxMermaidCacheEntries {
		t.Fatalf("mermaid cache grew to %d, want <= %d", cacheLen, maxMermaidCacheEntries)
	}
}

func TestChatMermaidAllDiagramTypesAndMalformedFallback(t *testing.T) {
	validDiagrams := []struct {
		name string
		src  string
	}{
		{"flowchart_td", "flowchart TD\n  subgraph Pipeline\n    A[Input] -->|parse| B{Valid?}\n    B -->|yes| C((OK))\n    B -.->|no| D([Error])\n  end"},
		{"flowchart_lr", "graph LR\n  Client ==> API --> DB[(Postgres)]"},
		{"sequence", "sequenceDiagram\n  participant U as User\n  participant S as Server\n  U->>S: GET /status\n  Note over S: Check health\n  S-->>U: 200 OK"},
		{"pie", "pie title Languages\n  \"Go\" : 65\n  \"TypeScript\" : 25\n  \"SQL\" : 10"},
		{"state", "stateDiagram-v2\n  [*] --> Idle\n  Idle --> Running : start\n  Running --> [*] : done"},
		{"class", "classDiagram\n  class Engine {\n    +Start()\n  }\n  class Client\n  Client --> Engine : connects"},
	}

	for _, tc := range validDiagrams {
		for _, dark := range []bool{false, true} {
			svg, raw, err := renderMermaidSVG(tc.src, dark)
			if err != nil {
				t.Fatalf("%s (dark=%v) render failed: %v", tc.name, dark, err)
			}
			if svg == nil || len(raw) == 0 {
				t.Fatalf("%s (dark=%v) returned nil svg or empty bytes", tc.name, dark)
			}
			w, h := svg.Size()
			if w <= 0 || h <= 0 {
				t.Fatalf("%s (dark=%v) invalid svg size %.1fx%.1f", tc.name, dark, w, h)
			}
			if unsup := svg.Unsupported(); len(unsup) > 0 {
				t.Fatalf("%s (dark=%v) produced unsupported SVG features: %v", tc.name, dark, unsup)
			}
		}
	}

	// Malformed & oversized inputs return errors
	if _, _, err := renderMermaidSVG("   ", false); err == nil {
		t.Fatal("expected error for empty mermaid diagram")
	}
	if _, _, err := renderMermaidSVG("unknownDiagram\n  foo bar", false); err == nil {
		t.Fatal("expected error for unknown mermaid header")
	}
	var huge strings.Builder
	huge.WriteString("graph TD\n")
	for i := range maxMermaidNodes + 5 {
		fmt.Fprintf(&huge, "  N%d --> N%d\n", i, i+1)
	}
	if _, _, err := renderMermaidSVG(huge.String(), false); err == nil {
		t.Fatal("expected error for oversized mermaid diagram")
	}

	// UI fallback renders compact error note + raw source via b.Body()
	mock := client.NewMockClient(client.MockOptions{})
	app := NewApp(mock, Options{Lang: LangEN, Theme: ThemeLight})
	opts := app.chatMarkdownOpts()
	opts.Reveal = &markdown.Reveal{Unit: markdown.AtOnce, Fade: -1}

	tt := newUITester(t, func() {
		myui.Column().Style(s.Width(640), s.Padding(12)).Children(func() {
			markdown.View("```mermaid\ninvalidDiagram\n  broken_syntax\n```\n", opts)
		})
	}, 700, 260)
	defer tt.Close()

	deadline := time.Now().Add(3 * time.Second)
	var joined string
	for time.Now().Before(deadline) {
		tt.Frame()
		joined = strings.Join(tt.Texts(), "\n")
		if strings.Contains(joined, "could not be rendered") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(joined, "could not be rendered") {
		t.Fatalf("expected compact mermaid error note; texts=%q", tt.Texts())
	}
	if !strings.Contains(joined, "broken_syntax") {
		t.Fatalf("expected raw mermaid source fallback on error; texts=%q", tt.Texts())
	}
}

func TestChatMathDisplayAndInlineRenderingAndFallback(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	app := NewApp(mock, Options{Lang: LangEN, Theme: ThemeLight})

	// Test inline math cache & bounded eviction
	cm := newChatMath(app, 14)
	obj, ok := cm.inlineObject(`\frac{\alpha + \beta}{\sqrt{n}}`, 14)
	if !ok || obj.Width <= 0 || obj.Height <= 0 {
		t.Fatalf("expected valid inline math object, got ok=%v obj=%+v", ok, obj)
	}
	// Malformed inline math returns false
	if _, ok := cm.inlineObject(`\frac{unclosed`, 14); ok {
		t.Fatal("expected malformed inline LaTeX to return ok=false")
	}
	// Bounded eviction
	for i := range maxMathCacheEntries + 15 {
		cm.inlineObject(fmt.Sprintf("x_{%d} + %d", i, i), 14)
	}
	cm.mu.Lock()
	mathCacheLen := len(cm.entries)
	cm.mu.Unlock()
	if mathCacheLen > maxMathCacheEntries {
		t.Fatalf("math cache grew to %d, want <= %d", mathCacheLen, maxMathCacheEntries)
	}

	// Render display math + malformed display math + malformed inline math in markdown.View
	opts := app.chatMarkdownOpts()
	opts.Reveal = &markdown.Reveal{Unit: markdown.AtOnce, Fade: -1}

	src := "$$\n\\int_0^\\infty e^{-x^2} dx = \\frac{\\sqrt{\\pi}}{2}\n$$\n\n$$\n\\frac{missing_den}\n$$\n\nBad inline $\\frac{only_one}$ stays raw.\n"
	tt := newUITester(t, func() {
		myui.Column().Style(s.Width(640), s.Padding(12)).Children(func() {
			markdown.View(src, opts)
		})
	}, 720, 480)
	defer tt.Close()

	tt.Frame()
	tt.Frame()
	joined := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joined, "LaTeX") {
		t.Fatalf("expected LaTeX block header; texts=%q", tt.Texts())
	}
	if !strings.Contains(joined, "could not be rendered") {
		t.Fatalf("expected compact LaTeX error note for malformed display math; texts=%q", tt.Texts())
	}
	if !strings.Contains(joined, `\frac{missing_den}`) {
		t.Fatalf("expected raw TeX fallback for malformed display math; texts=%q", tt.Texts())
	}
	if !strings.Contains(joined, `\frac{only_one}`) {
		t.Fatalf("expected malformed inline math to fall back to raw TeX; texts=%q", tt.Texts())
	}

	// Toggle Source on the valid display math block -> shows raw TeX
	srcRect, ok := tt.Find("Source")
	if !ok {
		t.Fatalf("expected Source button on display math; texts=%q", tt.Texts())
	}
	tt.ClickAt(myui.Point{X: srcRect.X + srcRect.W/2, Y: srcRect.Y + srcRect.H/2})
	tt.Frame()
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), `\int_0^\infty`) {
		t.Fatalf("expected raw TeX after toggling Source; texts=%q", tt.Texts())
	}

	// Click Copy button -> writes raw TeX to clipboard
	copyRect, ok := tt.Find("Copy")
	if !ok {
		t.Fatalf("expected Copy button on display math; texts=%q", tt.Texts())
	}
	tt.ClickAt(myui.Point{X: copyRect.X + copyRect.W/2, Y: copyRect.Y + copyRect.H/2})
	tt.Frame()
	if got := strings.TrimSpace(tt.Clipboard()); got != `\int_0^\infty e^{-x^2} dx = \frac{\sqrt{\pi}}{2}` {
		t.Fatalf("copied LaTeX = %q", got)
	}
}

func TestChatMarkdownRichReviewEdgeCases(t *testing.T) {
	// 1. Empty \text{} must not panic when drawn.
	mock := client.NewMockClient(client.MockOptions{})
	app := NewApp(mock, Options{Lang: LangEN, Theme: ThemeLight})
	cm := newChatMath(app, 14)
	box, err := cm.lookupOrLayout(`a + \text{} + b`, 14, true)
	if err != nil || box == nil {
		t.Fatalf("expected valid layout for empty \\text{}, got box=%v err=%v", box, err)
	}
	opts := app.chatMarkdownOpts()
	opts.Reveal = &markdown.Reveal{Unit: markdown.AtOnce, Fade: -1}
	tt := newUITester(t, func() {
		myui.Column().Style(s.Width(480), s.Padding(8)).Children(func() {
			markdown.View("$$a + \\text{} + b$$\n", opts)
		})
	}, 520, 180)
	tt.Frame()
	tt.Close()

	// 2. \left( ... \rightarrow ... \right) must not treat \rightarrow as \right.
	if _, err := parseLatex(`\left( a \rightarrow b \right)`); err != nil {
		t.Fatalf("expected \\left( a \\rightarrow b \\right) to parse, got %v", err)
	}

	// 3. Trailing \\ before \end{pmatrix} must not append an extra empty row.
	matNode, err := parseLatex(`\begin{pmatrix} 1 & 2 \\ 3 & 4 \\ \end{pmatrix}`)
	if err != nil {
		t.Fatalf("expected matrix with trailing \\\\ to parse, got %v", err)
	}
	if matNode.kind != mnMatrix || len(matNode.rows) != 2 {
		t.Fatalf("expected 2 matrix rows, got kind=%v rows=%d", matNode.kind, len(matNode.rows))
	}

	// 4. Duplicate subscripts/superscripts return syntax errors.
	for _, bad := range []string{`x_1_2`, `x^2^3`, `_a`, `^2`} {
		if _, err := parseLatex(bad); err == nil {
			t.Fatalf("expected syntax error for %q", bad)
		}
	}

	// 5. Mermaid quoted "%%" is preserved while unquoted trailing "%%" comment is stripped.
	svg, raw, err := renderMermaidSVG("graph TD\n  A[\"100%% done\"] --> B[End] %% trailing comment\n", false)
	if err != nil || svg == nil {
		t.Fatalf("expected quoted %%%% mermaid label to render, got err=%v", err)
	}
	if !strings.Contains(string(raw), "100%% done") || strings.Contains(string(raw), "trailing comment") {
		t.Fatalf("unexpected mermaid SVG content: %s", string(raw))
	}

	// 6. Oversized pie chart fails with errMermaidOversized.
	var hugePie strings.Builder
	hugePie.WriteString("pie title Huge\n")
	for i := range maxMermaidNodes + 5 {
		fmt.Fprintf(&hugePie, "  \"S%d\" : 1\n", i)
	}
	if _, _, err := renderMermaidSVG(hugePie.String(), false); err == nil {
		t.Fatal("expected oversized pie chart to return an error")
	}
}

func TestChatMarkdownRichSecondReviewFixes(t *testing.T) {
	// 1. parseFlowNodeExpr falls back to single-char delimiters when double-char suffix doesn't match.
	nodeCases := []struct {
		expr      string
		wantID    string
		wantLabel string
		wantShape mfShape
	}{
		{"A[(Optional) Step]", "A", "(Optional) Step", mfRect},
		{"A[[0] Init]", "A", "[0] Init", mfRect},
		{"A((a + b) * c)", "A", "(a + b) * c", mfRounded},
		{"DB[(Postgres)]", "DB", "Postgres", mfDatabase},
		{"C((OK))", "C", "OK", mfCircle},
	}
	for _, tc := range nodeCases {
		id, lbl, shape, err := parseFlowNodeExpr(tc.expr)
		if err != nil {
			t.Fatalf("parseFlowNodeExpr(%q) failed: %v", tc.expr, err)
		}
		if id != tc.wantID || lbl != tc.wantLabel || shape != tc.wantShape {
			t.Fatalf("parseFlowNodeExpr(%q) = (%q, %q, %v), want (%q, %q, %v)",
				tc.expr, id, lbl, shape, tc.wantID, tc.wantLabel, tc.wantShape)
		}
	}
	if _, _, _, err := parseFlowNodeExpr("A[(unclosed"); err == nil {
		t.Fatal("expected error for unclosed node delimiter")
	}

	// 2. \limits and \nolimits stay attached to the operator and override limits mode.
	sumLim, err := parseLatex(`\sum\limits_{i=1}^n`)
	if err != nil {
		t.Fatalf("parse \\sum\\limits_{i=1}^n failed: %v", err)
	}
	if sumLim.kind != mnScript || sumLim.base == nil || sumLim.base.text != "∑" || sumLim.limits != mlAlwaysLimits {
		t.Fatalf("unexpected AST for \\sum\\limits_{i=1}^n: %+v", sumLim)
	}
	intLim, err := parseLatex(`\int\limits_0^1`)
	if err != nil {
		t.Fatalf("parse \\int\\limits_0^1 failed: %v", err)
	}
	if intLim.kind != mnScript || intLim.base == nil || intLim.base.text != "∫" || intLim.limits != mlAlwaysLimits {
		t.Fatalf("unexpected AST for \\int\\limits_0^1: %+v", intLim)
	}
	sumNoLim, err := parseLatex(`\sum\nolimits_{i=1}^n`)
	if err != nil {
		t.Fatalf("parse \\sum\\nolimits_{i=1}^n failed: %v", err)
	}
	if sumNoLim.kind != mnScript || sumNoLim.base == nil || sumNoLim.base.text != "∑" || sumNoLim.limits != mlNoLimits {
		t.Fatalf("unexpected AST for \\sum\\nolimits_{i=1}^n: %+v", sumNoLim)
	}

	// 3. \limsup and \liminf match isLimitOp via "lim sup" / "lim inf".
	for _, tex := range []string{`\limsup_{n\to\infty}`, `\liminf_{n\to\infty}`} {
		n, err := parseLatex(tex)
		if err != nil {
			t.Fatalf("parse %s failed: %v", tex, err)
		}
		if n.kind != mnScript || n.limits != mlDisplayLimits {
			t.Fatalf("expected mlDisplayLimits for %s, got kind=%v limits=%v", tex, n.kind, n.limits)
		}
	}

	// 4. Math cache skips error entries and shares layout across light/dark themes.
	mock := client.NewMockClient(client.MockOptions{})
	app := NewApp(mock, Options{Lang: LangEN, Theme: ThemeLight})
	cm := newChatMath(app, 14)
	validBoxLight, err := cm.lookupOrLayout(`x^2 + y^2`, 14, false)
	if err != nil || validBoxLight == nil {
		t.Fatalf("expected valid layout, got err=%v", err)
	}
	// Streaming partial syntax errors must not pollute cache.
	for i := range maxMathCacheEntries + 20 {
		if _, err := cm.lookupOrLayout(fmt.Sprintf(`\frac{%d`, i), 14, false); err == nil {
			t.Fatalf("expected syntax error for partial \\frac{%d", i)
		}
	}
	cm.mu.Lock()
	entriesAfterErrs := len(cm.entries)
	cm.mu.Unlock()
	if entriesAfterErrs != 1 {
		t.Fatalf("expected 1 cached entry after streaming errors, got %d", entriesAfterErrs)
	}
	// Switching to dark theme reuses the same cached mathBox without adding a duplicate key.
	app.themeMode.Set(ThemeDark)
	validBoxDark, err := cm.lookupOrLayout(`x^2 + y^2`, 14, false)
	if err != nil || validBoxDark != validBoxLight {
		t.Fatalf("expected dark theme to reuse cached mathBox pointer")
	}
	cm.mu.Lock()
	entriesAfterTheme := len(cm.entries)
	cm.mu.Unlock()
	if entriesAfterTheme != 1 {
		t.Fatalf("expected 1 cached entry across themes, got %d", entriesAfterTheme)
	}

	// 5. classDiagram direction, undirected --, unclosed class {, and colon-first operator parsing.
	if _, _, err := renderMermaidSVG("classDiagram\n  class Broken {\n    +x int\n  A --> B", false); err == nil {
		t.Fatal("expected error for unclosed class block")
	}
	_, rawUndir, err := renderMermaidSVG("classDiagram\n  A -- B : maps --> C", false)
	if err != nil {
		t.Fatalf("classDiagram undirected with colon failed: %v", err)
	}
	if strings.Contains(string(rawUndir), "<polygon") {
		t.Fatalf("expected undirected class association '--' to omit arrowheads: %s", string(rawUndir))
	}
	if !strings.Contains(string(rawUndir), "maps --&gt; C") {
		t.Fatalf("expected label after ':' to be preserved intact: %s", string(rawUndir))
	}
	_, rawInherit, err := renderMermaidSVG("classDiagram\n  Animal <|-- Dog : extends", false)
	if err != nil {
		t.Fatalf("classDiagram inheritance failed: %v", err)
	}
	if !strings.Contains(string(rawInherit), "<polygon") {
		t.Fatalf("expected inheritance arrow polygon in SVG: %s", string(rawInherit))
	}
	// Sequence diagram message containing higher-priority operator after ':'.
	_, rawSeqColon, err := renderMermaidSVG("sequenceDiagram\n  A->B: emit -->> event", false)
	if err != nil {
		t.Fatalf("sequenceDiagram with operator in message failed: %v", err)
	}
	if strings.Contains(string(rawSeqColon), `stroke-dasharray="5 4"`) {
		t.Fatalf("expected solid '->' arrow, not dashed '-->>' from message text: %s", string(rawSeqColon))
	}
	if !strings.Contains(string(rawSeqColon), "emit --&gt;&gt; event") {
		t.Fatalf("expected message text after ':' to be preserved: %s", string(rawSeqColon))
	}

	// 6. CJK width estimation and sequence diagram dynamic width for rightmost self-call.
	if wCJK, wASCII := estimateMermaidTextWidth("数据库同步服务", 13), estimateMermaidTextWidth("abcdefg", 13); wCJK <= wASCII*1.3 {
		t.Fatalf("expected CJK width %.1f to exceed ASCII width %.1f significantly", wCJK, wASCII)
	}
	svgSelf, _, err := renderMermaidSVG("sequenceDiagram\n  participant A as 客户端应用\n  participant B as 核心调度服务\n  B->>B: 执行周期性健康检查与重试", false)
	if err != nil {
		t.Fatalf("sequenceDiagram CJK self-call failed: %v", err)
	}
	if w, _ := svgSelf.Size(); w <= 344 {
		t.Fatalf("expected dynamic svgW expansion for CJK actors and rightmost self-call, got %.1f", w)
	}
}
