package ui

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
)

func TestPrepareAndRestoreGitHubRefs(t *testing.T) {
	draft := "请查看 #195，跨仓 egoist/mygo#3286 以及 other/repo#195；忽略同号手打 #195、#199、#1950、foo/bar#195、`#195` 和\n```\n#195\negoist/mygo#3286\n```\n以及 [修复 #195](shoal-chat:sess-1) 和结尾补全 #195"
	runeIndexOf := func(s, sub string, nth int) (int, int) {
		t.Helper()
		off := 0
		for i := 0; i <= nth; i++ {
			idx := strings.Index(s[off:], sub)
			if idx < 0 {
				t.Fatalf("missing occurrence %d of %q in %q", nth, sub, s)
			}
			pos := off + idx
			if i == nth {
				start := utf8.RuneCountInString(s[:pos])
				return start, start + utf8.RuneCountInString(sub)
			}
			off = pos + len(sub)
		}
		return 0, 0
	}
	s1, e1 := runeIndexOf(draft, "#195", 0)
	s2, e2 := runeIndexOf(draft, "egoist/mygo#3286", 0)
	s3, e3 := runeIndexOf(draft, "other/repo#195", 0)
	s4, e4 := runeIndexOf(draft, "#195", strings.Count(draft, "#195")-1)

	refs := []githubMention{
		{
			start: s1,
			end:   e1,
			token: "#195",
			repo:  "XGrin/Shoal",
			title: `Fix "quotes" \ path`,
			url:   "https://github.com/xgrin/shoal/issues/195",
		},
		{
			start: s2,
			end:   e2,
			token: "egoist/mygo#3286",
			repo:  "egoist/mygo",
			title: "terminal: build libghostty-vt for iOS/Android",
			url:   "https://github.com/egoist/mygo/pull/3286",
		},
		{
			start: s3,
			end:   e3,
			token: "other/repo#195",
			repo:  "other/repo",
			title: "Same number in another repo",
			url:   "https://github.com/other/repo/pull/195",
		},
		{
			start: s4,
			end:   e4,
			token: "#195",
			repo:  "XGrin/Shoal",
			title: `Fix "quotes" \ path`,
			url:   "https://github.com/xgrin/shoal/issues/195",
		},
	}

	got := prepareGitHubRefs(draft, refs)

	want195 := `[#195](https://github.com/xgrin/shoal/issues/195 "XGrin/Shoal · Fix \"quotes\" \\ path")`
	want3286 := `[egoist/mygo#3286](https://github.com/egoist/mygo/pull/3286 "egoist/mygo · terminal: build libghostty-vt for iOS/Android")`
	wantOther195 := `[other/repo#195](https://github.com/other/repo/pull/195 "other/repo · Same number in another repo")`

	if count := strings.Count(got, want195); count != 2 {
		t.Fatalf("expected #195 rewritten at exactly the 2 selected positions, got %d in %q", count, got)
	}
	if !strings.Contains(got, want3286) {
		t.Fatalf("missing cross-repo PR link in %q", got)
	}
	if !strings.Contains(got, wantOther195) {
		t.Fatalf("missing same-number cross-repo link in %q", got)
	}
	for _, untouched := range []string{"忽略同号手打 #195、#199", "#1950", "foo/bar#195", "`#195`", "```\n#195\negoist/mygo#3286\n```", "[修复 #195](shoal-chat:sess-1)"} {
		if !strings.Contains(got, untouched) {
			t.Fatalf("expected %q to stay untouched in %q", untouched, got)
		}
	}

	// RestoreOnCancel unwraps sent GitHub links back to clean tokens and recovers exact rune spans.
	restored, recovered := restoreGitHubRefsFromMessage(got)
	if restored != draft {
		t.Fatalf("restored draft mismatch:\ngot:  %q\nwant: %q", restored, draft)
	}
	if !slices.Equal(recovered, refs) {
		t.Fatalf("recovered refs mismatch:\ngot:  %+v\nwant: %+v", recovered, refs)
	}
	// Re-preparing the restored draft reproduces the exact same links without touching hand-typed #195.
	if resent := prepareGitHubRefs(restored, recovered); resent != got {
		t.Fatalf("re-prepared restored draft mismatch:\ngot:  %q\nwant: %q", resent, got)
	}
}

func TestGitHubRefEditSyncEdgeCases(t *testing.T) {
	c := newComposerState()
	const url195 = "https://github.com/xgrin/shoal/issues/195"

	// 1. Inserting identical "#195 " BEFORE a completion-selected "#195 " shifts the
	// tracked span to the original right-hand occurrence using caret disambiguation.
	c.addGitHubRefAt("#195 ", 0, 4, "#195", "XGrin/Shoal", "Title", url195)
	c.syncGitHubRefsForDraft("#195 #195 ", 5)
	got := prepareGitHubRefs("#195 #195 ", c.githubRefs.Peek())
	wantLink := `[#195](` + url195 + ` "XGrin/Shoal · Title")`
	if got != "#195 "+wantLink+" " {
		t.Fatalf("prepend same token: got %q, want %q", got, "#195 "+wantLink+" ")
	}

	// 2. Appending a digit ("#195" -> "#1950") immediately invalidates the tracked span,
	// so backspacing back to "#195" does not resurrect it.
	c.clearGitHubRefs()
	c.addGitHubRefAt("#195", 0, 4, "#195", "XGrin/Shoal", "Title", url195)
	c.syncGitHubRefsForDraft("#1950", 5)
	if len(c.githubRefs.Peek()) != 0 {
		t.Fatalf("expected #1950 edit to invalidate span, got %+v", c.githubRefs.Peek())
	}
	c.syncGitHubRefsForDraft("#195", 4)
	if out := prepareGitHubRefs("#195", c.githubRefs.Peek()); out != "#195" {
		t.Fatalf("backspacing #1950 -> #195 must not resurrect link, got %q", out)
	}

	// 3. Partial internal deletion ("#195 " -> "#19 ") and retyping "5" keeps it plain.
	c.clearGitHubRefs()
	c.addGitHubRefAt("#195 ", 0, 4, "#195", "XGrin/Shoal", "Title", url195)
	c.syncGitHubRefsForDraft("#19 ", 3)
	c.syncGitHubRefsForDraft("#195 ", 4)
	if out := prepareGitHubRefs("#195 ", c.githubRefs.Peek()); out != "#195 " {
		t.Fatalf("partial edit and retype must stay plain, got %q", out)
	}
}

type githubSendCaptureClient struct {
	*client.MockGitPRClient
	mu          sync.Mutex
	sentTexts   []string
	linkChanges []protocol.LinkChange
}

func (c *githubSendCaptureClient) SendMessage(ctx context.Context, key client.SessionKey, text string, opts client.SendOptions) error {
	c.mu.Lock()
	c.sentTexts = append(c.sentTexts, text)
	c.mu.Unlock()
	return c.MockGitPRClient.SendMessage(ctx, key, text, opts)
}

func (c *githubSendCaptureClient) ChangeGitHubLink(ctx context.Context, key client.SessionKey, change protocol.LinkChange) error {
	c.mu.Lock()
	c.linkChanges = append(c.linkChanges, change)
	c.mu.Unlock()
	return c.MockGitPRClient.ChangeGitHubLink(ctx, key, change)
}

func (c *githubSendCaptureClient) lastSent() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.sentTexts) == 0 {
		return ""
	}
	return c.sentTexts[len(c.sentTexts)-1]
}

func (c *githubSendCaptureClient) linkCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.linkChanges)
}

func TestGitHubCompletionClickableReferencesEndToEnd(t *testing.T) {
	stub := &githubSendCaptureClient{
		MockGitPRClient: client.NewMockGitPRClient(client.MockOptions{InstantStreaming: true}),
	}
	a := NewApp(stub, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1320, 840)
	defer tt.Close()
	settleFrames(tt)

	origSess := selectIdleTopSession(t, a, tt)
	origKey := origSess.Key()

	// Find a second session to switch away and back for reopen persistence verification.
	var otherKey client.SessionKey
	for _, list := range a.sessionsByH.Peek() {
		for _, ss := range list {
			if ss.Key() != origKey && ss.ParentSessionID == "" {
				otherKey = ss.Key()
				break
			}
		}
		if otherKey.SessionID != "" {
			break
		}
	}
	if otherKey.SessionID == "" {
		t.Fatal("expected a second session to test reopening")
	}

	// 1. In one message, select current-repo Issue #195, cross-repo PR egoist/mygo#3286,
	// and also hand-type plain #199.
	a.draft.Set("")
	settleFrames(tt)
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Type("对比 #195")
	tt.Frame()
	tt.Advance(270 * time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "current-repo #195 completion", func() bool {
		return tt.HasText("XGrin/Shoal") && tt.HasText("#195")
	})
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)

	tt.Type("和 egoist/mygo#3286")
	tt.Frame()
	tt.Advance(270 * time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "cross-repo egoist/mygo#3286 completion", func() bool {
		return tt.HasText("egoist/mygo") && tt.HasText("#3286")
	})
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)

	tt.Type("以及手打的 #199")
	settleFrames(tt)
	if got := a.draft.Peek(); got != "对比 #195 和 egoist/mygo#3286 以及手打的 #199" {
		t.Fatalf("draft = %q", got)
	}

	// 2. Send the message and verify the Agent receives both full GitHub URLs while #199 stays plain text.
	a.sendMessage()
	waitForUI(t, tt, 2*time.Second, "message sent with GitHub URLs", func() bool {
		return stub.lastSent() != "" && a.draft.Peek() == "" && a.activeSess.Peek().ActiveTurnID == ""
	})
	tt.Advance(600 * time.Millisecond)
	settleFrames(tt)

	sent := stub.lastSent()
	const wantIssueURL = "https://github.com/xgrin/shoal/issues/195"
	const wantPRURL = "https://github.com/egoist/mygo/pull/3286"
	if !strings.Contains(sent, wantIssueURL) || !strings.Contains(sent, wantPRURL) {
		t.Fatalf("sent text missing full GitHub URLs: %q", sent)
	}
	if strings.Contains(sent, "[#199](") || !strings.Contains(sent, "以及手打的 #199") {
		t.Fatalf("hand-typed #199 must stay plain text: %q", sent)
	}

	verifyLinksAndHover := func(stage string) {
		t.Helper()
		waitForUI(t, tt, 2*time.Second, stage+": both GitHub links rendered", func() bool {
			_, ok1 := tt.AccessByRole(myui.RoleLink, "#195")
			_, ok2 := tt.AccessByRole(myui.RoleLink, "egoist/mygo#3286")
			return ok1 && ok2
		})
		if _, isLink := tt.AccessByRole(myui.RoleLink, "#199"); isLink {
			t.Fatalf("%s: hand-typed #199 must not render as a link", stage)
		}

		// Hover #195 -> Kettu-style preview card shows status pill, repo #number, title, labels, author, comments.
		info195, _ := tt.AccessByRole(myui.RoleLink, "#195")
		tt.MoveTo(info195.Bounds.Center())
		tt.Advance(githubPreviewOpenDelay + 200*time.Millisecond)
		waitForUI(t, tt, 2*time.Second, stage+": #195 preview card hydrated", func() bool {
			return tt.HasText("XGrin/Shoal #195") &&
				tt.HasText("输入框补全增强——@ 文件与 # GitHub 补全") &&
				tt.HasText("开放中") &&
				tt.HasText("enhancement") &&
				tt.HasText("1 条评论")
		})
		settleFrames(tt)

		// Click #195 -> opens GitHub issue tab in workspace panel.
		tt.ClickAt(info195.Bounds.Center())
		waitForUI(t, tt, 2*time.Second, stage+": issue #195 tab opened", func() bool {
			st := a.panelSessionFor(a.activePanelScopePeek())
			return a.inspectorOpen.Peek() && st.activeTabID.Peek() == wantIssueURL
		})
		settleFrames(tt)

		// Move pointer away briefly, then hover egoist/mygo#3286 -> preview card shows PR state, repo #number, title, branches & diff stats.
		tt.MoveTo(myui.Point{X: 2, Y: 2})
		tt.Advance(githubPreviewCloseDelay + 200*time.Millisecond)
		settleFrames(tt)

		info3286, _ := tt.AccessByRole(myui.RoleLink, "egoist/mygo#3286")
		tt.MoveTo(info3286.Bounds.Center())
		tt.Advance(githubPreviewOpenDelay + 200*time.Millisecond)
		waitForUI(t, tt, 2*time.Second, stage+": egoist/mygo#3286 PR preview card hydrated", func() bool {
			return tt.HasText("egoist/mygo #3286") &&
				tt.HasText("terminal: build libghostty-vt for iOS/Android") &&
				tt.HasText("已合并") &&
				tt.HasText("feat/pr-3286") &&
				tt.HasText("6 个文件")
		})
		settleFrames(tt)

		// Click egoist/mygo#3286 -> opens cross-repo PR tab in workspace panel.
		tt.ClickAt(info3286.Bounds.Center())
		waitForUI(t, tt, 2*time.Second, stage+": PR #3286 tab opened", func() bool {
			st := a.panelSessionFor(a.activePanelScopePeek())
			return a.inspectorOpen.Peek() && st.activeTabID.Peek() == wantPRURL
		})
		settleFrames(tt)
	}

	verifyLinksAndHover("initial-send")

	// 3. Reopen the session (switch away and back) and verify links, hover cards, and clicks persist.
	a.inspectorOpen.Set(false)
	selectSessionAndWait(t, tt, a, otherKey, false)
	selectSessionAndWait(t, tt, a, origKey, false)
	tt.Advance(500 * time.Millisecond)
	settleFrames(tt)

	verifyLinksAndHover("after-reopen")

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestGitHubCompletionClickableRefsIndependentOfAutoLinkAndMobileTap(t *testing.T) {
	saved := client.DefaultAppPrefs()
	saved.AutoLinkGitHubCompletion = false
	stub := &githubSendCaptureClient{
		MockGitPRClient: client.NewMockGitPRClient(client.MockOptions{InstantStreaming: true}),
	}
	a := NewApp(stub, Options{
		Lang:        LangZH,
		GetAppPrefs: func() client.AppPrefs { return saved },
		SetAppPrefs: func(p client.AppPrefs) error { saved = p; return nil },
	})
	tt := newUITester(t, a.View, 390, 844)
	defer tt.Close()
	settleFrames(tt)

	var sessKey client.SessionKey
	for _, list := range a.sessionsByH.Peek() {
		for _, ss := range list {
			if ss.ParentSessionID == "" && ss.State == client.SessionIdle {
				sessKey = ss.Key()
				break
			}
		}
		if sessKey.SessionID != "" {
			break
		}
	}
	if sessKey.SessionID == "" {
		t.Fatal("expected idle session")
	}
	selectSessionAndWait(t, tt, a, sessKey, true)
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)

	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Type("移动端查看 #195")
	tt.Frame()
	tt.Advance(270 * time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "mobile #195 completion", func() bool {
		return tt.HasText("#195")
	})
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)

	if stub.linkCount() != 0 {
		t.Fatalf("auto-link OFF must not call ChangeGitHubLink, got %d", stub.linkCount())
	}

	a.sendMessage()
	waitForUI(t, tt, 2*time.Second, "mobile message sent", func() bool {
		return stub.lastSent() != "" && a.draft.Peek() == ""
	})
	settleFrames(tt)

	const wantIssueURL = "https://github.com/xgrin/shoal/issues/195"
	if !strings.Contains(stub.lastSent(), wantIssueURL) {
		t.Fatalf("sent text missing URL with auto-link OFF: %q", stub.lastSent())
	}
	if stub.linkCount() != 0 {
		t.Fatalf("sending with auto-link OFF must still not call ChangeGitHubLink, got %d", stub.linkCount())
	}

	waitForUI(t, tt, 2*time.Second, "mobile #195 link rendered", func() bool {
		_, ok := tt.AccessByRole(myui.RoleLink, "#195")
		return ok
	})
	info, _ := tt.AccessByRole(myui.RoleLink, "#195")
	tt.ClickAt(info.Bounds.Center())
	waitForUI(t, tt, 2*time.Second, "mobile inspector opened issue #195", func() bool {
		st := a.panelSessionFor(a.activePanelScopePeek())
		return a.mobileInspector.Peek() && st.activeTabID.Peek() == wantIssueURL
	})
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads (mobile): %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestGitHubTitleBarPreviewCard(t *testing.T) {
	mc := client.NewMockGitPRClient(client.MockOptions{})
	a := NewApp(mc, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1320, 840)
	defer tt.Close()
	settleFrames(tt)

	// Select an idle session and link a mock GitHub PR (#118).
	origSess := selectIdleTopSession(t, a, tt)
	targetKey := origSess.Key()
	const prURL = "https://github.com/xgrin/shoal/pull/118"
	if err := mc.ChangeGitHubLink(context.Background(), targetKey, protocol.LinkChange{URL: prURL}); err != nil {
		t.Fatalf("ChangeGitHubLink: %v", err)
	}
	st := a.panelSessionFor(a.activePanelScopePeek())
	waitForUI(t, tt, 2*time.Second, "github.status populated title and state", func() bool {
		return st.githubStates.Peek()[prURL] != "" && st.githubTitles.Peek()[prURL] != ""
	})
	settleFrames(tt)

	title := st.githubTitles.Peek()[prURL]
	pillLabel := githubLabel(prURL) + " · " + githubState(st.githubStates.Peek()[prURL], LangZH)
	pillInfo, ok := tt.AccessNamed(pillLabel)
	if !ok {
		t.Fatalf("missing title bar GitHub pill %q", pillLabel)
	}
	tt.MoveTo(pillInfo.Bounds.Center())
	tt.Advance(githubPreviewOpenDelay + 200*time.Millisecond)
	settleFrames(tt)

	waitForUI(t, tt, 2*time.Second, "title bar PR preview card hydrated", func() bool {
		return tt.HasText("xgrin/shoal #118") &&
			tt.HasText(title) &&
			tt.HasText("开放中") &&
			tt.HasText("3 个文件")
	})
	settleFrames(tt)

	// Clicking the preview card title opens the GitHub PR tab directly (Kettu-style).
	if err := tt.Click(title); err != nil {
		t.Fatalf("click preview card title: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "PR #118 tab opened from preview card", func() bool {
		return a.inspectorOpen.Peek() && st.activeTabID.Peek() == prURL
	})
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestGitHubCompletionSeedsTitleBarPreviewWithoutRepositoryClient(t *testing.T) {
	// Plain MockClient (without repositoryClient) still displays seeded repo, title,
	// and state on the title bar pill hover card immediately after # completion.
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	a := NewApp(mc, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1320, 840)
	defer tt.Close()
	settleFrames(tt)

	_ = selectIdleTopSession(t, a, tt)
	a.draft.Set("")
	settleFrames(tt)
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Type("#195")
	tt.Frame()
	tt.Advance(270 * time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "#195 completion open", func() bool {
		return tt.HasText("XGrin/Shoal") && tt.HasText("#195")
	})
	tt.Key(0, myui.KeyEnter)
	waitForUI(t, tt, 2*time.Second, "title bar #195 pill shows seeded OPEN status", func() bool {
		_, ok := tt.AccessNamed("Issue #195 · 开放中")
		return ok
	})
	settleFrames(tt)

	pill, _ := tt.AccessNamed("Issue #195 · 开放中")
	tt.MoveTo(pill.Bounds.Center())
	tt.Advance(githubPreviewOpenDelay + 200*time.Millisecond)
	settleFrames(tt)
	if !tt.HasText("XGrin/Shoal #195") || !tt.HasText("输入框补全增强——@ 文件与 # GitHub 补全") || !tt.HasText("开放中") {
		t.Fatalf("expected seeded title bar preview card without repositoryClient, texts=%v", tt.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestGitHubCompletionSameNumberHandTypedDeleteRetypeAndCancelRestore(t *testing.T) {
	saved := client.DefaultAppPrefs()
	saved.RestoreOnCancel = true
	saved.AutoLinkGitHubCompletion = false
	stub := &githubSendCaptureClient{
		MockGitPRClient: client.NewMockGitPRClient(client.MockOptions{InstantStreaming: true}),
	}
	a := NewApp(stub, Options{
		Lang:        LangZH,
		GetAppPrefs: func() client.AppPrefs { return saved },
		SetAppPrefs: func(p client.AppPrefs) error { saved = p; return nil },
	})
	tt := newUITester(t, a.View, 1320, 840)
	defer tt.Close()
	settleFrames(tt)

	origSess := selectIdleTopSession(t, a, tt)
	origKey := origSess.Key()
	a.draft.Set("")
	settleFrames(tt)

	const wantIssueURL = "https://github.com/xgrin/shoal/issues/195"
	const wantPRURL = "https://github.com/egoist/mygo/pull/3286"

	// 1. Same-number completion (#195) coexists with hand-typed #195 in the same message:
	// only the completion-selected position becomes a clickable link and carries the URL.
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Type("对比 #195")
	tt.Frame()
	tt.Advance(270 * time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "#195 completion open", func() bool {
		return tt.HasText("XGrin/Shoal") && tt.HasText("#195")
	})
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)

	tt.Type("和 egoist/mygo#3286")
	tt.Frame()
	tt.Advance(270 * time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "egoist/mygo#3286 completion open", func() bool {
		return tt.HasText("egoist/mygo") && tt.HasText("#3286")
	})
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)

	tt.Type("以及手打同号 #195")
	settleFrames(tt)
	if got := a.draft.Peek(); got != "对比 #195 和 egoist/mygo#3286 以及手打同号 #195" {
		t.Fatalf("draft = %q", got)
	}

	// Prepend text before the selected #195 to verify tracked spans shift accurately on edit.
	a.composerEl.SetTextSelection(0, 0)
	tt.Type("请")
	settleFrames(tt)
	if got := a.draft.Peek(); got != "请对比 #195 和 egoist/mygo#3286 以及手打同号 #195" {
		t.Fatalf("shifted draft = %q", got)
	}

	a.sendMessage()
	waitForUI(t, tt, 2*time.Second, "first message sent", func() bool {
		return stub.lastSent() != "" && a.draft.Peek() == "" && a.activeSess.Peek().ActiveTurnID == ""
	})
	tt.Advance(600 * time.Millisecond)
	settleFrames(tt)

	sent1 := stub.lastSent()
	if got := strings.Count(sent1, wantIssueURL); got != 1 {
		t.Fatalf("expected exactly 1 URL for completion-selected #195 (not hand-typed #195), got %d in %q", got, sent1)
	}
	if !strings.Contains(sent1, wantPRURL) {
		t.Fatalf("expected cross-repo PR URL in %q", sent1)
	}
	if !strings.HasSuffix(sent1, "以及手打同号 #195") {
		t.Fatalf("trailing hand-typed #195 was unexpectedly rewritten: %q", sent1)
	}
	userBubbleLinkCount := 0
	ttUser := newUITester(t, func() { a.userText(sent1) }, 560, 120)
	settleFrames(ttUser)
	for _, n := range ttUser.AccessAll() {
		if n.Role == myui.RoleLink && n.Name == "#195" {
			userBubbleLinkCount++
		}
	}
	ttUser.Close()
	if userBubbleLinkCount != 1 {
		t.Fatalf("expected exactly 1 clickable #195 link in user bubble, got %d", userBubbleLinkCount)
	}

	// 2. Delete and re-type #195 manually: tracked span must be invalidated so plain #195 stays plain.
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Type("#195")
	tt.Frame()
	tt.Advance(270 * time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "#195 completion for delete-retype", func() bool {
		_, ok := tt.AccessByRole(myui.RoleButton, "#195 输入框补全增强——@ 文件与 # GitHub 补全 · 开放中")
		return ok
	})
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if got := a.draft.Peek(); got != "#195 " {
		t.Fatalf("draft after completion = %q", got)
	}
	tt.Key(0, myui.KeyBackspace)
	settleFrames(tt)
	if got := a.draft.Peek(); got != "" {
		t.Fatalf("expected chip deleted by Backspace, got %q", got)
	}
	tt.Type("#195")
	settleFrames(tt)
	a.sendMessage()
	waitForUI(t, tt, 2*time.Second, "retyped plain message sent", func() bool {
		stub.mu.Lock()
		n := len(stub.sentTexts)
		stub.mu.Unlock()
		return n == 2 && a.draft.Peek() == "" && a.activeSess.Peek().ActiveTurnID == ""
	})
	tt.Advance(500 * time.Millisecond)
	settleFrames(tt)
	if sent2 := stub.lastSent(); sent2 != "#195" || strings.Contains(sent2, wantIssueURL) {
		t.Fatalf("deleted-and-retyped #195 must stay plain text, got %q", sent2)
	}

	// 3. Cancel + RestoreOnCancel preserves only the originally selected #195 position on resend.
	runningSess := a.activeSess.Peek()
	runningSess.State = client.SessionRunning
	runningSess.ActiveTurnID = "turn-restore-gh"
	a.setActiveSession(runningSess)
	restoredRow := newTranscriptRow(client.Item{
		ID:       "user-restore-gh",
		TurnID:   "turn-restore-gh",
		Kind:     client.ItemUserMessage,
		Markdown: sent1,
	})
	a.setTranscriptRows([]*transcriptRow{restoredRow})
	settleFrames(tt)

	a.cancelTurn()
	settleFrames(tt)
	if got := a.draft.Peek(); got != "请对比 #195 和 egoist/mygo#3286 以及手打同号 #195" {
		t.Fatalf("restored draft = %q", got)
	}
	idleSess := a.activeSess.Peek()
	idleSess.State = client.SessionIdle
	idleSess.ActiveTurnID = ""
	a.setActiveSession(idleSess)
	a.activeKey.Set(origKey)
	settleFrames(tt)

	a.sendMessage()
	waitForUI(t, tt, 2*time.Second, "resent restored message", func() bool {
		stub.mu.Lock()
		n := len(stub.sentTexts)
		stub.mu.Unlock()
		return n == 3 && a.draft.Peek() == ""
	})
	sent3 := stub.lastSent()
	if got := strings.Count(sent3, wantIssueURL); got != 1 {
		t.Fatalf("after cancel/restore resend, expected exactly 1 URL for selected #195, got %d in %q", got, sent3)
	}
	if !strings.HasSuffix(sent3, "以及手打同号 #195") {
		t.Fatalf("after cancel/restore resend, hand-typed #195 was rewritten: %q", sent3)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

type multiHostGitHubPreviewClient struct {
	*client.MockClient
	mu             sync.Mutex
	removedHosts   map[string]bool
	viewCalls      map[string]int
	hostAGate      chan struct{}
	hostAStarted   chan struct{}
	hostAItem      *protocol.GitHubItem
	hostBForbidden bool
}

var _ repositoryClient = (*multiHostGitHubPreviewClient)(nil)
var _ client.RemoteHostManager = (*multiHostGitHubPreviewClient)(nil)

func (c *multiHostGitHubPreviewClient) Hosts() []client.Host {
	var out []client.Host
	c.mu.Lock()
	removed := maps.Clone(c.removedHosts)
	c.mu.Unlock()
	for _, h := range c.MockClient.Hosts() {
		if removed[h.ID] {
			continue
		}
		out = append(out, h)
	}
	return out
}

func (c *multiHostGitHubPreviewClient) AddRemoteHost(context.Context, client.RemoteHostRequest) (client.Host, error) {
	return client.Host{}, errors.New("unused")
}

func (c *multiHostGitHubPreviewClient) UpdateHostCertPin(context.Context, string, string) error {
	return nil
}

func (c *multiHostGitHubPreviewClient) ResumeAllHosts(context.Context) {}

func (c *multiHostGitHubPreviewClient) RemoveHost(_ context.Context, hostID string) error {
	c.mu.Lock()
	if c.removedHosts == nil {
		c.removedHosts = make(map[string]bool)
	}
	c.removedHosts[hostID] = true
	c.mu.Unlock()
	return nil
}

func (c *multiHostGitHubPreviewClient) Repository(ctx context.Context, host string, p protocol.RepositoryRequest) (protocol.RepositoryResult, error) {
	if p.Action == "github.status" {
		return protocol.RepositoryResult{}, nil
	}
	if p.Action != "github.view" {
		return protocol.RepositoryResult{}, nil
	}
	c.mu.Lock()
	if c.viewCalls == nil {
		c.viewCalls = make(map[string]int)
	}
	c.viewCalls[host]++
	gate := c.hostAGate
	started := c.hostAStarted
	itemA := c.hostAItem
	forbidB := c.hostBForbidden
	c.mu.Unlock()

	if host == "nas-linux" && forbidB {
		return protocol.RepositoryResult{}, errors.New("403 forbidden on host B")
	}
	if host == "local-mac" {
		if started != nil {
			select {
			case started <- struct{}{}:
			default:
			}
		}
		if gate != nil {
			select {
			case <-gate:
			case <-ctx.Done():
				return protocol.RepositoryResult{}, ctx.Err()
			}
		}
		return protocol.RepositoryResult{GitHub: itemA}, nil
	}
	return protocol.RepositoryResult{}, errors.New("not found")
}

func (c *multiHostGitHubPreviewClient) callsFor(host string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.viewCalls[host]
}

func TestGitHubPreviewHostIsolationLateResponseAndRemoval(t *testing.T) {
	const sharedURL = "https://github.com/org/private-repo/issues/42"
	const secretTitle = "Host A Confidential Issue Title"

	mc := client.NewMockClient(client.MockOptions{})
	stub := &multiHostGitHubPreviewClient{
		MockClient: mc,
		hostAItem: &protocol.GitHubItem{
			Title:     secretTitle,
			State:     "OPEN",
			CreatedAt: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339),
			Author:    protocol.GitHubActor{Login: "alice"},
			Labels:    []struct{ Name string }{{Name: "confidential"}},
		},
		hostBForbidden: true,
	}
	a := NewApp(stub, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1320, 840)
	defer tt.Close()
	settleFrames(tt)

	var keyA, keyB client.SessionKey
	for _, ss := range a.sessionsByH.Peek()["local-mac"] {
		if ss.ParentSessionID == "" && ss.State == client.SessionIdle {
			keyA = ss.Key()
			break
		}
	}
	for _, ss := range a.sessionsByH.Peek()["nas-linux"] {
		if ss.ParentSessionID == "" && ss.State == client.SessionIdle {
			keyB = ss.Key()
			break
		}
	}
	if keyA.SessionID == "" || keyB.SessionID == "" {
		t.Fatalf("expected mock sessions on local-mac and nas-linux, got A=%+v B=%+v", keyA, keyB)
	}
	if err := mc.ChangeGitHubLink(context.Background(), keyA, protocol.LinkChange{URL: sharedURL}); err != nil {
		t.Fatalf("link on host A: %v", err)
	}
	if err := mc.ChangeGitHubLink(context.Background(), keyB, protocol.LinkChange{URL: sharedURL}); err != nil {
		t.Fatalf("link on host B: %v", err)
	}

	findTitleBarPill := func(labelPrefix string) myui.AccessInfo {
		t.Helper()
		for _, n := range tt.AccessAll() {
			if n.Role == myui.RoleButton && strings.HasPrefix(n.Name, labelPrefix) && n.Bounds.Y < 48 {
				return n
			}
		}
		t.Fatalf("missing title bar pill %q, texts=%v", labelPrefix, tt.Texts())
		return myui.AccessInfo{}
	}

	// 1. Hover sharedURL on Host A -> Host A fetches & caches secretTitle.
	selectSessionAndWait(t, tt, a, keyA, false)
	settleFrames(tt)
	pillA := findTitleBarPill("Issue #42")
	tt.MoveTo(pillA.Bounds.Center())
	tt.Advance(githubPreviewOpenDelay + 200*time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "host A preview hydrated", func() bool {
		return tt.HasText(secretTitle) && tt.HasText("confidential")
	})

	// 2. Switch to Host B (same URL, B has 403 forbidden):
	// B must NOT show Host A's cached title/label, and MUST issue its own github.view request.
	tt.MoveTo(myui.Point{X: 2, Y: 2})
	tt.Advance(githubPreviewCloseDelay + 200*time.Millisecond)
	selectSessionAndWait(t, tt, a, keyB, false)
	settleFrames(tt)
	pillB := findTitleBarPill("Issue #42")
	tt.MoveTo(pillB.Bounds.Center())
	tt.Advance(githubPreviewOpenDelay + 200*time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "host B attempted its own github.view", func() bool {
		return stub.callsFor("nas-linux") == 1
	})
	settleFrames(tt)
	if tt.HasText(secretTitle) || tt.HasText("confidential") {
		t.Fatalf("Host B leaked Host A's cached GitHub preview details: texts=%v", tt.Texts())
	}

	// 3. In-flight Host A request must not block Host B, and Host A's late response after switching
	// to Host B must never leak into Host B's open card or panelSession.
	tt.MoveTo(myui.Point{X: 2, Y: 2})
	tt.Advance(githubPreviewCloseDelay + 200*time.Millisecond)
	a.purgeGitHubPreviewsForHost("local-mac")
	gateA := make(chan struct{})
	startedA := make(chan struct{}, 1)
	stub.mu.Lock()
	stub.hostAGate = gateA
	stub.hostAStarted = startedA
	stub.mu.Unlock()

	selectSessionAndWait(t, tt, a, keyA, false)
	settleFrames(tt)
	pillA = findTitleBarPill("Issue #42")
	tt.MoveTo(pillA.Bounds.Center())
	tt.Advance(githubPreviewOpenDelay + 200*time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "host A in-flight request started", func() bool {
		select {
		case <-startedA:
			return true
		default:
			return false
		}
	})

	tt.MoveTo(myui.Point{X: 2, Y: 2})
	tt.Advance(githubPreviewCloseDelay + 200*time.Millisecond)
	selectSessionAndWait(t, tt, a, keyB, false)
	settleFrames(tt)
	pillB = findTitleBarPill("Issue #42")
	tt.MoveTo(pillB.Bounds.Center())
	tt.Advance(githubPreviewOpenDelay + 200*time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "host B request not blocked by host A in-flight", func() bool {
		return stub.callsFor("nas-linux") == 2
	})

	close(gateA)
	waitForUI(t, tt, 2*time.Second, "host A late response settled in host A cache", func() bool {
		sigA := a.githubPreviewSignal("local-mac", sharedURL)
		return sigA.Peek().title == secretTitle
	})
	settleFrames(tt)
	if tt.HasText(secretTitle) || tt.HasText("confidential") {
		t.Fatalf("late response from Host A leaked into open Host B card: texts=%v", tt.Texts())
	}
	stB := a.panelSessionFor((panelTarget{host: keyB.HostID, parent: keyB.SessionID}).scopeKey())
	if stB.githubTitles.Peek()[sharedURL] != "" {
		t.Fatalf("late response from Host A polluted Host B panelSession titles: %q", stB.githubTitles.Peek()[sharedURL])
	}

	// 4. Removing a host purges its preview cache and discards any post-removal late responses.
	tt.MoveTo(myui.Point{X: 2, Y: 2})
	tt.Advance(githubPreviewCloseDelay + 200*time.Millisecond)
	a.purgeGitHubPreviewsForHost("local-mac")
	gateA2 := make(chan struct{})
	startedA2 := make(chan struct{}, 1)
	stub.mu.Lock()
	stub.hostAGate = gateA2
	stub.hostAStarted = startedA2
	stub.mu.Unlock()

	selectSessionAndWait(t, tt, a, keyA, false)
	settleFrames(tt)
	pillA = findTitleBarPill("Issue #42")
	tt.MoveTo(pillA.Bounds.Center())
	tt.Advance(githubPreviewOpenDelay + 200*time.Millisecond)
	waitForUI(t, tt, 2*time.Second, "second host A in-flight request started", func() bool {
		select {
		case <-startedA2:
			return true
		default:
			return false
		}
	})

	a.removeRemoteHost("local-mac")
	settleFrames(tt)
	for k := range a.githubPreviews {
		if k.hostID == "local-mac" {
			t.Fatalf("expected local-mac preview cache purged on host removal, found %+v", k)
		}
	}
	for k := range a.githubPreviewLoading {
		if k.hostID == "local-mac" {
			t.Fatalf("expected local-mac preview loading state purged on host removal, found %+v", k)
		}
	}
	close(gateA2)
	tt.Advance(100 * time.Millisecond)
	settleFrames(tt)
	for k := range a.githubPreviews {
		if k.hostID == "local-mac" {
			t.Fatalf("post-removal late response repopulated local-mac preview cache: %+v", k)
		}
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}
