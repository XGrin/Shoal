package ui

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
)

func TestTokenAtGitHubAndBoundaries(t *testing.T) {
	cases := []struct {
		name    string
		text    string
		caret   int
		trigger string
		repo    string
		query   string
		start   int
		end     int
	}{
		{"bare hash", "#", 1, "#", "", "", 0, 1},
		{"hash keyword", "关联 #auth", 8, "#", "", "auth", 3, 8},
		{"hash number after paren", "看看 (#19)", 7, "#", "", "19", 4, 7},
		{"cross repo empty", "egoist/mygo#", 12, "#", "egoist/mygo", "", 0, 12},
		{"cross repo number", "看看 egoist/mygo#32", 17, "#", "egoist/mygo", "32", 3, 17},
		{"cross repo in parens", "(XGrin/Shoal#195)", 16, "#", "XGrin/Shoal", "195", 1, 16},
		{"url anchor ignored", "https://example.com/page#section", 32, "", "", "", 0, 0},
		{"github url anchor ignored", "https://github.com/XGrin/Shoal#readme", 37, "", "", "", 0, 0},
		{"markdown heading ignored", "##", 2, "", "", "", 0, 0},
		{"heading with space ignored", "# heading", 9, "", "", "", 0, 0},
		{"csharp ignored", "C#", 2, "", "", "", 0, 0},
		{"multi slash ignored", "a/b/c#12", 8, "", "", "", 0, 0},
		{"code fence ignored", "```\n#195", 8, "", "", "", 0, 0},
		{"tilde fence ignored", "~~~\negoist/mygo#32", 18, "", "", "", 0, 0},
		{"at dir prefix", "@internal/ui/", 13, "@", "", "internal/ui/", 0, 13},
		{"quoted dir with space", `@"my docs/`, 10, "@", "", "my docs/", 0, 10},
		{"quoted file with space", `看 @"my docs/guide`, 17, "@", "", "my docs/guide", 2, 17},
		{"closed quoted chip ignored", `@"my docs/guide.md" `, 20, "", "", "", 0, 0},
	}
	for _, tc := range cases {
		got := tokenAt(tc.text, tc.caret)
		if got.trigger != tc.trigger || got.repo != tc.repo || got.query != tc.query || got.start != tc.start || got.end != tc.end {
			t.Fatalf("%s: tokenAt(%q, %d) = %+v, want {trigger:%q repo:%q query:%q start:%d end:%d}",
				tc.name, tc.text, tc.caret, got, tc.trigger, tc.repo, tc.query, tc.start, tc.end)
		}
	}
}

func TestReferenceRangesGitHubChips(t *testing.T) {
	refs := referenceRanges("请查看 #195 和 egoist/mygo#3286 谢谢")
	if len(refs) != 2 {
		t.Fatalf("expected 2 GitHub reference chips, got %+v", refs)
	}
	if !refs[0].github || refs[0].file != "" || !refs[1].github || refs[1].file != "" {
		t.Fatalf("unexpected GitHub chip metadata: %+v", refs)
	}
	// Inside code fence must not turn into a chip.
	if fenced := referenceRanges("```\n#195 \n```"); len(fenced) != 0 {
		t.Fatalf("fenced GitHub reference should stay plain text: %+v", fenced)
	}
	// Untrailed token (still typing) must not turn into a chip yet.
	if typing := referenceRanges("#195"); len(typing) != 0 {
		t.Fatalf("in-progress #195 should not be a chip yet: %+v", typing)
	}
}

type fuzzyDirStub struct{ client.Client }

func (c fuzzyDirStub) Complete(_ context.Context, _ string, p protocol.CompletionParams) ([]protocol.Completion, error) {
	if p.Trigger != "@" {
		return nil, nil
	}
	all := []string{
		"internal/engine/composer.go",
		"internal/ui/",
		"internal/ui/composer.go",
		"internal/ui/composer_completion.go",
		"internal/ui/controls.go",
		"internal/build/config.go",
		"internal/uikit/colors.go",
		"vendor/internal/ui/c.go",
		"internal/client/types.go",
		"my docs/",
		"my docs/sub dir/",
		"my docs/guide notes.md",
	}
	qLower := strings.ToLower(p.Query)
	scopedDir := protocol.ResolveComposerDirScope(qLower, func(dirPrefix string) bool {
		for _, path := range all {
			if strings.HasPrefix(strings.ToLower(path), dirPrefix) {
				return true
			}
		}
		return false
	})
	var out []protocol.Completion
	for _, path := range all {
		if _, ok := protocol.ScoreComposerPath(path, strings.ToLower(path), qLower, scopedDir); ok {
			out = append(out, protocol.Completion{Value: path})
		}
	}
	return out, nil
}

func TestAtFuzzyDisplayDirectoryDrilldownAndBackspace(t *testing.T) {
	a := NewApp(fuzzyDirStub{client.NewMockClient(client.MockOptions{})}, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1100, 760)
	defer tt.Close()
	settleFrames(tt)
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}

	// Fuzzy query @uicomp shows filename + parent directory two-part row.
	tt.Type("@uicomp")
	tt.Frame()
	tt.Advance(160 * time.Millisecond)
	waitForUI(t, tt, time.Second, "fuzzy file rows", func() bool {
		return tt.HasText("composer.go") && tt.HasText("internal/ui")
	})
	if tt.HasText("internal/engine") {
		t.Fatalf("@uicomp should not match internal/engine: %v", tt.Texts())
	}

	// Selecting directory "ui/" inserts "@internal/ui/" without trailing space and narrows strictly to its children.
	tt.Key(myui.Cmd, myui.KeyA)
	tt.Type("@internal/ui")
	tt.Frame()
	tt.Advance(160 * time.Millisecond)
	waitForUI(t, tt, time.Second, "dir entry ui/", func() bool {
		return tt.HasExactText("ui/")
	})
	if err := tt.Click("@internal/ui/"); err != nil {
		t.Fatalf("click dir row: %v", err)
	}
	tt.Frame()
	if got := a.draft.Peek(); got != "@internal/ui/" {
		t.Fatalf("selecting directory should insert prefix without trailing space, got %q", got)
	}
	tt.Advance(160 * time.Millisecond)
	waitForUI(t, tt, time.Second, "children inside internal/ui/", func() bool {
		return tt.HasExactText("controls.go") && !tt.HasExactText("ui/")
	})
	for _, leaked := range []string{"config.go", "colors.go", "c.go"} {
		if tt.HasExactText(leaked) {
			t.Fatalf("@internal/ui/ leaked outside-subtree file %q: %v", leaked, tt.Texts())
		}
	}

	// Continuing to type "c" under @internal/ui/ stays strictly inside internal/ui/ (even via local cache).
	tt.Type("c")
	tt.Frame()
	tt.Advance(160 * time.Millisecond)
	settleFrames(tt)
	if !tt.HasExactText("composer.go") {
		t.Fatalf("@internal/ui/c missing composer.go: %v", tt.Texts())
	}
	for _, leaked := range []string{"config.go", "colors.go", "c.go"} {
		if tt.HasExactText(leaked) {
			t.Fatalf("@internal/ui/c leaked outside-subtree file %q: %v", leaked, tt.Texts())
		}
	}

	// Backspace back to @internal/ui/ then @internal/ui restores parent scope naturally.
	tt.Key(0, myui.KeyBackspace)
	tt.Key(0, myui.KeyBackspace)
	tt.Frame()
	if got := a.draft.Peek(); got != "@internal/ui" {
		t.Fatalf("after Backspace draft = %q, want @internal/ui", got)
	}
	tt.Advance(160 * time.Millisecond)
	waitForUI(t, tt, time.Second, "parent directory row restored", func() bool {
		return tt.HasExactText("ui/")
	})

	// Cross-segment abbreviation @cli/typ continues to match internal/client/types.go.
	tt.Key(myui.Cmd, myui.KeyA)
	tt.Type("@cli/typ")
	tt.Frame()
	tt.Advance(160 * time.Millisecond)
	waitForUI(t, tt, time.Second, "cross-segment cli/typ", func() bool {
		return tt.HasExactText("types.go") && tt.HasExactText("internal/client")
	})

	// Space-containing directory drilldown stays open with @"my docs/, supports Backspace, and closes quote on file selection.
	tt.Key(myui.Cmd, myui.KeyA)
	tt.Type("@my")
	tt.Frame()
	tt.Advance(160 * time.Millisecond)
	waitForUI(t, tt, time.Second, "space dir my docs/", func() bool {
		return tt.HasExactText("my docs/")
	})
	if err := tt.Click("@my docs/"); err != nil {
		t.Fatalf("click space dir row: %v", err)
	}
	tt.Frame()
	if got := a.draft.Peek(); got != `@"my docs/` {
		t.Fatalf("selecting space dir = %q, want @\"my docs/", got)
	}
	tt.Advance(160 * time.Millisecond)
	waitForUI(t, tt, time.Second, "children inside my docs/", func() bool {
		return tt.HasExactText("guide notes.md") && tt.HasExactText("sub dir/")
	})
	// Backspace backs out cleanly to @"my docs
	tt.Key(0, myui.KeyBackspace)
	tt.Frame()
	tt.Advance(160 * time.Millisecond)
	waitForUI(t, tt, time.Second, "space dir restored after Backspace", func() bool {
		return tt.HasExactText("my docs/")
	})
	// Re-enter my docs/ and pick a file with spaces -> closed quoted chip with trailing space.
	tt.Type("/guide")
	tt.Frame()
	tt.Advance(160 * time.Millisecond)
	waitForUI(t, tt, time.Second, "guide notes.md filtered", func() bool {
		return tt.HasExactText("guide notes.md")
	})
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if got := a.draft.Peek(); got != `@"my docs/guide notes.md" ` {
		t.Fatalf("accepted space file = %q, want @\"my docs/guide notes.md\" ", got)
	}
	if refs := referenceRanges(a.draft.Peek()); len(refs) != 1 || refs[0].file != "my docs/guide notes.md" {
		t.Fatalf("expected valid quoted file chip, got %+v", refs)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

type githubCompleteStub struct {
	*client.MockClient
	mu             sync.Mutex
	completeCalls  []protocol.CompletionParams
	linkChanges    []protocol.LinkChange
	forcedResponse []protocol.Completion
	gate           chan struct{}
	stripFeature   bool
}

func (c *githubCompleteStub) Hosts() []client.Host {
	hosts := c.MockClient.Hosts()
	if !c.stripFeature {
		return hosts
	}
	out := make([]client.Host, len(hosts))
	for i, h := range hosts {
		h.Features = slices.DeleteFunc(slices.Clone(h.Features), func(f string) bool {
			return f == protocol.FeatureComposerGitHubComplete
		})
		out[i] = h
	}
	return out
}

func (c *githubCompleteStub) Complete(ctx context.Context, hostID string, p protocol.CompletionParams) ([]protocol.Completion, error) {
	c.mu.Lock()
	c.completeCalls = append(c.completeCalls, p)
	forced := slices.Clone(c.forcedResponse)
	gate := c.gate
	c.mu.Unlock()
	if p.Trigger == "#" && gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if p.Trigger == "#" && len(forced) > 0 {
		return forced, nil
	}
	return c.MockClient.Complete(ctx, hostID, p)
}

func (c *githubCompleteStub) ChangeGitHubLink(ctx context.Context, key client.SessionKey, change protocol.LinkChange) error {
	c.mu.Lock()
	c.linkChanges = append(c.linkChanges, change)
	c.mu.Unlock()
	return c.MockClient.ChangeGitHubLink(ctx, key, change)
}

func TestGitHubCompletionFlowAutoLinkAndSettingsSync(t *testing.T) {
	gate := make(chan struct{})
	stub := &githubCompleteStub{
		MockClient: client.NewMockClient(client.MockOptions{}),
		gate:       gate,
	}
	saved := client.DefaultAppPrefs()
	if !saved.AutoLinkGitHubCompletion {
		t.Fatal("expected AutoLinkGitHubCompletion default to be true")
	}
	a := NewApp(stub, Options{
		Lang:        LangZH,
		GetAppPrefs: func() client.AppPrefs { return saved },
		SetAppPrefs: func(p client.AppPrefs) error { saved = p; return nil },
	})
	tt := newUITester(t, a.View, 1140, 780)
	defer tt.Close()
	settleFrames(tt)

	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Type("#195")
	tt.Frame()
	// Loading skeleton appears during debounce / in-flight RPC.
	waitForUI(t, tt, time.Second, "loading skeleton", func() bool {
		return tt.HasText(completionGitHubSearching[LangZH])
	})

	// Release RPC after debounce window.
	tt.Advance(270 * time.Millisecond)
	close(gate)
	waitForUI(t, tt, 2*time.Second, "github completion results", func() bool {
		return tt.HasText("XGrin/Shoal") && tt.HasText("#195") && tt.HasText(completionHintGitHubLink[LangZH])
	})
	// Leading status icon already conveys state; rows must not render redundant status pill text.
	for _, pill := range []string{"开放中", "已合并", "草稿", "已关闭"} {
		if tt.HasExactText(pill) {
			t.Fatalf("unexpected redundant status pill %q in GitHub completion row: %v", pill, tt.Texts())
		}
	}

	// Toggle "自动关联" inside popover -> keeps focus on composer, updates footer hint & persists pref.
	if err := tt.Click(completionGitHubAutoLinkLabel[LangZH]); err != nil {
		t.Fatalf("click inline auto-link switch: %v", err)
	}
	settleFrames(tt)
	if !tt.Focused("Message composer") {
		t.Fatal("clicking inline auto-link switch stole focus from composer")
	}
	if saved.AutoLinkGitHubCompletion {
		t.Fatal("expected AutoLinkGitHubCompletion to persist false after toggling popover switch")
	}
	waitForUI(t, tt, time.Second, "footer updated to ref-only", func() bool {
		return tt.HasText(completionHintGitHubRefOnly[LangZH])
	})

	// Enter with auto-link OFF inserts reference only, without calling ChangeGitHubLink.
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if got := a.draft.Peek(); got != "#195 " {
		t.Fatalf("draft = %q, want %q", got, "#195 ")
	}
	stub.mu.Lock()
	linksOff := len(stub.linkChanges)
	stub.mu.Unlock()
	if linksOff != 0 {
		t.Fatalf("auto-link OFF should not call ChangeGitHubLink, got %d calls", linksOff)
	}

	// Open Settings -> Conversation -> toggle "# 补全自动关联 GitHub" back ON.
	a.visitSettings(settingsSecConversation)
	settleFrames(tt)
	if !tt.HasText(convAutoLinkGitHubTitle[LangZH]) {
		t.Fatalf("missing setting row %q", convAutoLinkGitHubTitle[LangZH])
	}
	assertSwitchAnimates(t, tt, convAutoLinkGitHubTitle[LangZH])
	if !saved.AutoLinkGitHubCompletion {
		t.Fatal("expected AutoLinkGitHubCompletion to persist true from Settings")
	}

	// Leave settings, open cross-repo completion, and accept with auto-link ON.
	a.leaveSettings()
	settleFrames(tt)
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Type("egoist/mygo#32")
	tt.Frame()
	tt.Advance(270 * time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "cross-repo results", func() bool {
		return tt.HasText("egoist/mygo") && tt.HasText(completionGitHubCrossRepoBadge[LangZH]) && tt.HasText("#3286") && tt.HasText(completionHintGitHubLink[LangZH])
	})
	tt.Key(0, myui.KeyEnter)
	waitForUI(t, tt, 2*time.Second, "auto-link ChangeGitHubLink called", func() bool {
		stub.mu.Lock()
		defer stub.mu.Unlock()
		return len(stub.linkChanges) == 1
	})
	if got := a.draft.Peek(); got != "#195 egoist/mygo#3286 " {
		t.Fatalf("draft after cross-repo accept = %q", got)
	}
	stub.mu.Lock()
	linkedURL := stub.linkChanges[0].URL
	stub.mu.Unlock()
	if linkedURL != "https://github.com/egoist/mygo/pull/3286" {
		t.Fatalf("unexpected linked URL = %q", linkedURL)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestGitHubCompletionDegradedStatesAndFeatureGate(t *testing.T) {
	// 1. Degraded states in ZH & EN
	for _, tc := range []struct {
		status string
		lang   Lang
		want   string
	}{
		{protocol.CompletionStatusGHMissing, LangZH, "Engine 主机未安装 GitHub CLI (gh)"},
		{protocol.CompletionStatusGHUnauthenticated, LangZH, "Engine 主机尚未登录 GitHub CLI (gh)"},
		{protocol.CompletionStatusNoRemote, LangZH, "当前工作区未检测到 GitHub 远端"},
		{protocol.CompletionStatusTimeout, LangEN, "GitHub search timed out"},
		{protocol.CompletionStatusEmpty, LangEN, "No matching Issues or PRs"},
	} {
		stub := &githubCompleteStub{
			MockClient:     client.NewMockClient(client.MockOptions{}),
			forcedResponse: []protocol.Completion{{Status: tc.status, Repo: "XGrin/Shoal"}},
		}
		a := NewApp(stub, Options{Lang: tc.lang})
		tt := newUITester(t, a.View, 1100, 760)
		settleFrames(tt)
		if err := tt.Focus("Message composer"); err != nil {
			tt.Close()
			t.Fatal(err)
		}
		tt.Type("#195")
		tt.Frame()
		tt.Advance(270 * time.Millisecond)
		waitForUI(t, tt, 2*time.Second, tc.status, func() bool {
			return tt.HasText(tc.want)
		})
		if !tt.HasText(completionHintEscOnly[tc.lang]) {
			tt.Close()
			t.Fatalf("%s: expected Esc-only footer hint", tc.status)
		}
		tt.Key(0, myui.KeyEscape)
		settleFrames(tt)
		if tt.HasText(tc.want) {
			tt.Close()
			t.Fatalf("%s: Esc did not dismiss popover", tc.status)
		}
		tt.Close()
	}

	// 2. Old Engine without FeatureComposerGitHubComplete must never receive "#" RPCs.
	var ghCalls atomic.Int32
	stub := &githubCompleteStub{
		MockClient:   client.NewMockClient(client.MockOptions{}),
		stripFeature: true,
	}
	a := NewApp(stub, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1100, 760)
	defer tt.Close()
	settleFrames(tt)
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Type("#195")
	tt.Frame()
	tt.Advance(350 * time.Millisecond)
	settleFrames(tt)
	stub.mu.Lock()
	for _, call := range stub.completeCalls {
		if call.Trigger == "#" {
			ghCalls.Add(1)
		}
	}
	stub.mu.Unlock()
	if ghCalls.Load() != 0 {
		t.Fatalf("expected 0 # RPCs without FeatureComposerGitHubComplete, got %d", ghCalls.Load())
	}
}

func TestGitHubCompletionMobileLayoutAndTouchTargets(t *testing.T) {
	stub := &githubCompleteStub{MockClient: client.NewMockClient(client.MockOptions{})}
	a := NewApp(stub, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 390, 844)
	defer tt.Close()
	settleFrames(tt)

	selectSessionAndWait(t, tt, a, a.activeKey.Peek(), true)
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Type("#19")
	tt.Frame()
	tt.Advance(270 * time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "mobile github results", func() bool {
		return tt.HasText("XGrin/Shoal") && tt.HasText("#195") && tt.HasText(completionGitHubAutoLinkLabel[LangZH])
	})

	// Desktop keyboard hint bar must be hidden on mobile.
	if tt.HasText(completionHintGitHubLink[LangZH]) || tt.HasText(completionHintGitHubRefOnly[LangZH]) {
		t.Fatalf("desktop keyboard hint should be hidden on mobile: %v", tt.Texts())
	}

	// Touch target height for GitHub result rows must be >= 44 DIP.
	row, ok := tt.Find("#195 输入框补全增强——@ 文件与 # GitHub 补全 · 开放中")
	if !ok {
		t.Fatalf("could not find mobile #195 row: %v", tt.Texts())
	}
	if row.H < 44 {
		t.Fatalf("mobile GitHub completion row height = %.1f, want >= 44 DIP", row.H)
	}
	// Mobile popover must span the composer card instead of being indented by desktop textInset.
	if row.X > 28 || row.W < 320 {
		t.Fatalf("mobile GitHub completion row should align with composer card, got rect=%+v", row)
	}
	// Hovering a completion row must not pop a floating tooltip over the popover header.
	tt.MoveTo(row.Center())
	tt.Advance(800 * time.Millisecond)
	settleFrames(tt)
	if tt.HasText("#195 · 开放中") {
		t.Fatalf("unexpected floating tooltip rendered over completion popover: %v", tt.Texts())
	}

	// Mobile auto-link switch touch target must be >= 44 DIP tall and wide,
	// and clicking its top and bottom edges must toggle without stealing composer focus.
	swRect, ok := tt.Find(completionGitHubAutoLinkLabel[LangZH])
	if !ok {
		t.Fatalf("could not find mobile auto-link switch: %v", tt.Texts())
	}
	if swRect.H < 44 || swRect.W < 44 {
		t.Fatalf("mobile auto-link switch rect = %.1fx%.1f, want >= 44x44 DIP", swRect.W, swRect.H)
	}
	if !a.autoLinkGitHubSig.Peek() {
		t.Fatal("expected auto-link switch initially ON")
	}
	tt.ClickAt(myui.Point{X: swRect.X + swRect.W/2, Y: swRect.Y + 2})
	settleFrames(tt)
	if a.autoLinkGitHubSig.Peek() {
		t.Fatalf("clicking top edge of mobile auto-link switch (rect=%+v) did not toggle OFF", swRect)
	}
	if !tt.Focused("Message composer") {
		t.Fatal("top-edge tap on mobile auto-link toggle stole focus from composer")
	}
	tt.ClickAt(myui.Point{X: swRect.X + swRect.W/2, Y: swRect.Y + swRect.H - 2})
	settleFrames(tt)
	if !a.autoLinkGitHubSig.Peek() {
		t.Fatalf("clicking bottom edge of mobile auto-link switch (rect=%+v) did not toggle back ON", swRect)
	}
	if !tt.Focused("Message composer") {
		t.Fatal("bottom-edge tap on mobile auto-link toggle stole focus from composer")
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestGitHubCompletionDraftAutoLinksOnSend(t *testing.T) {
	stub := &githubCompleteStub{MockClient: client.NewMockClient(client.MockOptions{})}
	a := NewApp(stub, Options{Lang: LangZH})
	a.createSession("", "", false)
	tt := newUITester(t, a.View, 1140, 780)
	defer tt.Close()
	settleFrames(tt)

	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Type("请处理 #195")
	tt.Frame()
	tt.Advance(270 * time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "draft #195 completion", func() bool {
		return tt.HasText("#195")
	})
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if got := a.draft.Peek(); got != "请处理 #195 " {
		t.Fatalf("draft = %q", got)
	}
	a.sendMessage()
	waitForUI(t, tt, 2*time.Second, "draft auto-link applied to new session", func() bool {
		stub.mu.Lock()
		defer stub.mu.Unlock()
		return len(stub.linkChanges) == 1 && stub.linkChanges[0].URL == "https://github.com/xgrin/shoal/issues/195"
	})
}

func TestSettingsSearchMatchesGitHubAutoLink(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	a.visitSettings(settingsSecAppearance)
	tt := newUITester(t, a.View, 1200, 800)
	defer tt.Close()
	settleFrames(tt)

	for _, query := range []string{"GitHub", "自动关联", "#"} {
		a.settingsSearch.Set(query)
		settleFrames(tt)
		if !tt.HasText(convPageTitle[LangZH]) {
			t.Fatalf("settings search %q did not match Conversation section: %v", query, tt.Texts())
		}
	}
}

func TestGitHubCompletionIMECompositionGuard(t *testing.T) {
	stub := &githubCompleteStub{MockClient: client.NewMockClient(client.MockOptions{})}
	a := NewApp(stub, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1100, 760)
	defer tt.Close()
	settleFrames(tt)

	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Compose("#195", 4)
	tt.Frame()
	tt.Key(0, myui.KeyEnter)
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if tt.HasText(completionGitHubSearching[LangZH]) || tt.HasText("XGrin/Shoal") {
		t.Fatalf("completion should not open during IME composition: %v", tt.Texts())
	}
	tt.Compose("", 0)
	tt.Type("#195")
	tt.Frame()
	tt.Advance(270 * time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "completion opens after IME commit", func() bool {
		return tt.HasText("XGrin/Shoal") && tt.HasText("#195")
	})
}

type sendAtLocationLinkStub struct {
	*client.MockClient
	mu           sync.Mutex
	failOnceURLs map[string]bool
	linkCalls    []struct {
		key client.SessionKey
		url string
	}
	createAtCount atomic.Int32
	sendCount     atomic.Int32
}

var _ client.SessionLocationManager = (*sendAtLocationLinkStub)(nil)

func (c *sendAtLocationLinkStub) CreateSessionAt(ctx context.Context, hostID, workspaceID string, provider client.Provider, model string, _ client.SessionLocation) (client.Session, error) {
	c.createAtCount.Add(1)
	return c.MockClient.CreateSession(ctx, hostID, workspaceID, provider, model)
}

func (c *sendAtLocationLinkStub) Worktrees(_ context.Context, _, _ string) ([]client.Worktree, error) {
	return nil, nil
}

func (c *sendAtLocationLinkStub) SendMessage(ctx context.Context, key client.SessionKey, text string, opts client.SendOptions) error {
	c.sendCount.Add(1)
	return c.MockClient.SendMessage(ctx, key, text, opts)
}

func (c *sendAtLocationLinkStub) ChangeGitHubLink(ctx context.Context, key client.SessionKey, change protocol.LinkChange) error {
	c.mu.Lock()
	c.linkCalls = append(c.linkCalls, struct {
		key client.SessionKey
		url string
	}{key: key, url: change.URL})
	shouldFail := c.failOnceURLs[change.URL]
	if shouldFail {
		delete(c.failOnceURLs, change.URL)
	}
	c.mu.Unlock()
	if shouldFail {
		return errors.New("gh link failed")
	}
	return c.MockClient.ChangeGitHubLink(ctx, key, change)
}

func TestSendAtLocationGitHubAutoLinkFailuresAndRetry(t *testing.T) {
	url195 := "https://github.com/xgrin/shoal/issues/195"
	url188 := "https://github.com/xgrin/shoal/pull/188"

	// Subcase 1: single link fails on sendAtLocation -> message sends once, retry links
	// on the created session even after switching away, without re-sending the message.
	t.Run("single_failure_retry_preserves_session_ownership", func(t *testing.T) {
		stub := &sendAtLocationLinkStub{
			MockClient:   client.NewMockClient(client.MockOptions{InstantStreaming: true}),
			failOnceURLs: map[string]bool{url195: true},
		}
		a := NewApp(stub, Options{Lang: LangZH})
		otherKey := a.activeKey.Peek()
		a.createSession("", "", false)
		a.draftLocation.Set(client.SessionLocation{NewWorktree: true})
		tt := newUITester(t, a.View, 1140, 780)
		defer tt.Close()
		settleFrames(tt)

		a.historyDraft = &homeDraft{
			githubLinks: []draftGitHubLink{{token: "#195", url: url195}},
		}
		a.draft.Set("请处理 #195 ")
		a.sendMessage()

		waitForUI(t, tt, 2*time.Second, "retry toast shown", func() bool {
			return tt.HasText("GitHub 自动关联失败") && tt.HasText("重试关联")
		})
		waitForUI(t, tt, 2*time.Second, "created session mounted", func() bool {
			return a.activeKey.Peek().SessionID != ""
		})
		createdKey := a.activeKey.Peek()
		if createdKey.SessionID == "" || createdKey == otherKey {
			t.Fatalf("expected created session active, got %+v", createdKey)
		}
		if got := stub.createAtCount.Load(); got != 1 {
			t.Fatalf("CreateSessionAt count = %d, want 1 (must exercise sendAtLocation)", got)
		}
		if got := stub.sendCount.Load(); got != 1 {
			t.Fatalf("SendMessage count = %d, want 1", got)
		}

		// Switch away to another session before clicking Retry to prove session ownership.
		selectSessionAndWait(t, tt, a, otherKey, false)
		tt.Advance(220 * time.Millisecond)
		settleFrames(tt)
		if err := tt.Click("重试关联"); err != nil {
			t.Fatalf("click 重试关联: %v", err)
		}
		waitForUI(t, tt, 2*time.Second, "retry linked on created session", func() bool {
			stub.mu.Lock()
			defer stub.mu.Unlock()
			return len(stub.linkCalls) == 2
		})
		stub.mu.Lock()
		second := stub.linkCalls[1]
		stub.mu.Unlock()
		if second.key != createdKey || second.url != url195 {
			t.Fatalf("retry targeted (%+v, %q), want (%+v, %q)", second.key, second.url, createdKey, url195)
		}
		if got := stub.sendCount.Load(); got != 1 {
			t.Fatalf("retry unexpectedly re-sent message: sendCount=%d", got)
		}
	})

	// Subcase 2: partial failure across two links -> succeeded link stays on created session,
	// retry only retries the failed link without re-linking the succeeded item or re-sending.
	t.Run("partial_failure_keeps_succeeded_and_retries_only_failed", func(t *testing.T) {
		stub := &sendAtLocationLinkStub{
			MockClient:   client.NewMockClient(client.MockOptions{InstantStreaming: true}),
			failOnceURLs: map[string]bool{url188: true},
		}
		a := NewApp(stub, Options{Lang: LangZH})
		a.createSession("", "", false)
		a.draftLocation.Set(client.SessionLocation{NewWorktree: true})
		tt := newUITester(t, a.View, 1140, 780)
		defer tt.Close()
		settleFrames(tt)

		a.historyDraft = &homeDraft{
			githubLinks: []draftGitHubLink{
				{token: "#195", url: url195},
				{token: "#188", url: url188},
			},
		}
		a.draft.Set("请对比 #195 和 #188 ")
		a.sendMessage()

		waitForUI(t, tt, 2*time.Second, "partial failure toast shown", func() bool {
			return tt.HasText("部分 GitHub 自动关联失败") && tt.HasText("重试关联")
		})
		waitForUI(t, tt, 2*time.Second, "created session mounted", func() bool {
			return a.activeKey.Peek().SessionID != ""
		})
		createdKey := a.activeKey.Peek()
		if got := stub.createAtCount.Load(); got != 1 {
			t.Fatalf("CreateSessionAt count = %d, want 1 (must exercise sendAtLocation)", got)
		}
		if got := stub.sendCount.Load(); got != 1 {
			t.Fatalf("SendMessage count = %d, want 1", got)
		}
		// #195 must already be persisted and reflected on the created session.
		waitForUI(t, tt, 2*time.Second, "succeeded link #195 reflected on active session", func() bool {
			return slices.Contains(a.activeSess.Peek().GitHub, url195)
		})

		tt.Advance(220 * time.Millisecond)
		settleFrames(tt)
		if err := tt.Click("重试关联"); err != nil {
			t.Fatalf("click 重试关联: %v", err)
		}
		waitForUI(t, tt, 2*time.Second, "retry linked only failed #188", func() bool {
			stub.mu.Lock()
			defer stub.mu.Unlock()
			return len(stub.linkCalls) == 3
		})
		stub.mu.Lock()
		retried := stub.linkCalls[2]
		stub.mu.Unlock()
		if retried.key != createdKey || retried.url != url188 {
			t.Fatalf("retry targeted (%+v, %q), want (%+v, %q)", retried.key, retried.url, createdKey, url188)
		}
		waitForUI(t, tt, 2*time.Second, "both links present after retry", func() bool {
			gh := a.activeSess.Peek().GitHub
			return slices.Contains(gh, url195) && slices.Contains(gh, url188)
		})
		if got := stub.sendCount.Load(); got != 1 {
			t.Fatalf("retry unexpectedly re-sent message: sendCount=%d", got)
		}
	})
}
