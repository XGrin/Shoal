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
	s "github.com/egoist/mygo/style"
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

func TestParseGitHubItemURLAndFormatInlineDisplay(t *testing.T) {
	valid := []struct {
		raw       string
		canonical string
		fullURL   string
		repo      string
		num       string
		isPR      bool
	}{
		{
			raw:       "https://github.com/XGrin/Shoal/issues/216",
			canonical: "https://github.com/xgrin/shoal/issues/216",
			fullURL:   "https://github.com/xgrin/shoal/issues/216",
			repo:      "XGrin/Shoal",
			num:       "216",
			isPR:      false,
		},
		{
			raw:       "https://www.github.com/egoist/mygo/pull/3286/",
			canonical: "https://github.com/egoist/mygo/pull/3286",
			fullURL:   "https://github.com/egoist/mygo/pull/3286",
			repo:      "egoist/mygo",
			num:       "3286",
			isPR:      true,
		},
		{
			raw:       "https://github.com/XGrin/Shoal/pull/218/files#diff-abc",
			canonical: "https://github.com/xgrin/shoal/pull/218",
			fullURL:   "https://github.com/XGrin/Shoal/pull/218/files#diff-abc",
			repo:      "XGrin/Shoal",
			num:       "218",
			isPR:      true,
		},
		{
			raw:       "http://github.com/XGrin/Shoal/issues/215#issuecomment-42",
			canonical: "https://github.com/xgrin/shoal/issues/215",
			fullURL:   "https://github.com/XGrin/Shoal/issues/215#issuecomment-42",
			repo:      "XGrin/Shoal",
			num:       "215",
			isPR:      false,
		},
	}
	for _, tc := range valid {
		got, ok := parseGitHubItemURL(tc.raw)
		if !ok {
			t.Fatalf("parseGitHubItemURL(%q) returned ok=false", tc.raw)
		}
		if got.canonical != tc.canonical || got.fullURL != tc.fullURL || got.repo != tc.repo || got.number != tc.num || got.isPR != tc.isPR {
			t.Fatalf("parseGitHubItemURL(%q) = %+v, want canonical=%q full=%q repo=%q num=%q isPR=%v",
				tc.raw, got, tc.canonical, tc.fullURL, tc.repo, tc.num, tc.isPR)
		}
	}

	invalid := []string{
		"https://github.com/XGrin/Shoal",
		"https://github.com/XGrin/Shoal/issues",
		"https://github.com/XGrin/Shoal/issues/new",
		"https://github.com/XGrin/Shoal/issues/0",
		"https://github.com/XGrin/Shoal/blob/main/README.md",
		"https://github.com/XGrin/Shoal/commit/deadbeef",
		"https://docs.github.com/en/get-started",
		"https://user:pass@github.com/XGrin/Shoal/issues/216",
	}
	for _, raw := range invalid {
		if got, ok := parseGitHubItemURL(raw); ok {
			t.Fatalf("parseGitHubItemURL(%q) unexpectedly matched %+v", raw, got)
		}
	}

	sameIssue, _ := parseGitHubItemURL("https://github.com/XGrin/Shoal/issues/215")
	crossPR, _ := parseGitHubItemURL("https://github.com/egoist/mygo/pull/3286")

	if p, m, a := formatGitHubInlineDisplay("", sameIssue, "xgrin/shoal", "XGrin/Shoal"); p != "" || m != "#215" || a != "#215" {
		t.Fatalf("bare same-repo = (%q, %q, %q)", p, m, a)
	}
	if p, m, a := formatGitHubInlineDisplay("https://github.com/egoist/mygo/pull/3286", crossPR, "xgrin/shoal", ""); p != "egoist/mygo" || m != "#3286" || a != "egoist/mygo#3286" {
		t.Fatalf("bare cross-repo = (%q, %q, %q)", p, m, a)
	}
	if p, m, a := formatGitHubInlineDisplay("统一引用样式 PR #218", sameIssue, "xgrin/shoal", ""); p != "" || m != "统一引用样式 PR #218" || a != "统一引用样式 PR #218" {
		t.Fatalf("custom same-repo = (%q, %q, %q)", p, m, a)
	}
	if p, m, a := formatGitHubInlineDisplay("移动端终端补丁", crossPR, "xgrin/shoal", ""); p != "egoist/mygo" || m != "移动端终端补丁" || a != "egoist/mygo 移动端终端补丁" {
		t.Fatalf("custom cross-repo = (%q, %q, %q)", p, m, a)
	}
	if p, m, a := formatGitHubInlineDisplay("#3286", crossPR, "xgrin/shoal", ""); p != "egoist/mygo" || m != "#3286" || a != "egoist/mygo#3286" {
		t.Fatalf("short cross-repo = (%q, %q, %q)", p, m, a)
	}
}

func TestRewritePastedGitHubURLs(t *testing.T) {
	in := "顺便核对 https://github.com/XGrin/Shoal/issues/216，和 https://github.com/egoist/mygo/pull/3286（以及 `https://github.com/XGrin/Shoal/issues/999` 和 [原链接](https://github.com/XGrin/Shoal/pull/218)）！"
	got, refs, changed := rewritePastedGitHubURLsInContext("", in, "", "xgrin/shoal")
	if !changed {
		t.Fatal("expected changed=true")
	}
	want := "顺便核对 #216，和 egoist/mygo#3286（以及 `https://github.com/XGrin/Shoal/issues/999` 和 [原链接](https://github.com/XGrin/Shoal/pull/218)）！"
	if got != want {
		t.Fatalf("rewritten mismatch:\ngot:  %q\nwant: %q", got, want)
	}
	if len(refs) != 2 {
		t.Fatalf("expected 2 pasted refs, got %+v", refs)
	}
	if refs[0].token != "#216" || refs[0].url != "https://github.com/xgrin/shoal/issues/216" {
		t.Fatalf("unexpected ref[0]: %+v", refs[0])
	}
	if refs[1].token != "egoist/mygo#3286" || refs[1].url != "https://github.com/egoist/mygo/pull/3286" {
		t.Fatalf("unexpected ref[1]: %+v", refs[1])
	}
}

func TestComposerPasteGitHubURLsDistinguishesTypePreservesTextAndSends(t *testing.T) {
	stub := &githubSendCaptureClient{
		MockGitPRClient: client.NewMockGitPRClient(client.MockOptions{InstantStreaming: true}),
	}
	a := NewApp(stub, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1320, 840)
	defer tt.Close()
	settleFrames(tt)

	_ = selectIdleTopSession(t, a, tt)
	waitForUI(t, tt, 2*time.Second, "current session GitHubOrigin loaded", func() bool {
		return strings.EqualFold(a.currentSessionGitHubRepoPeek(), "xgrin/shoal")
	})

	a.draft.Set("")
	settleFrames(tt)
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}

	// Paste mixed text containing both a same-repo Issue URL and a cross-repo PR URL.
	tt.SetClipboard("顺便核对 https://github.com/XGrin/Shoal/issues/195 和 https://github.com/egoist/mygo/pull/3286 粘贴后的发送效果")
	if !tt.Command("paste") {
		t.Fatal("composer did not accept paste")
	}
	settleFrames(tt)

	if got, want := a.draft.Peek(), "顺便核对 #195 和 egoist/mygo#3286 粘贴后的发送效果"; got != want {
		t.Fatalf("composer draft after paste:\ngot:  %q\nwant: %q", got, want)
	}
	tracked := a.compose.githubRefs.Peek()
	if len(tracked) != 2 {
		t.Fatalf("expected 2 tracked refs after paste, got %+v", tracked)
	}
	if strings.Contains(tracked[0].url, "/pull/") || !strings.Contains(tracked[1].url, "/pull/") {
		t.Fatalf("expected issue + PR types immediately distinguished in composer: %+v", tracked)
	}

	// Send and verify surrounding text + both full URLs are preserved, and sent chips open targets.
	a.sendMessage()
	waitForUI(t, tt, 2*time.Second, "pasted message sent", func() bool {
		return stub.lastSent() != "" && a.draft.Peek() == "" && a.activeSess.Peek().ActiveTurnID == ""
	})
	settleFrames(tt)

	sent := stub.lastSent()
	if !strings.HasPrefix(sent, "顺便核对 ") || !strings.HasSuffix(sent, " 粘贴后的发送效果") || !strings.Contains(sent, " 和 ") {
		t.Fatalf("surrounding prose altered on send: %q", sent)
	}
	if !strings.Contains(sent, "https://github.com/xgrin/shoal/issues/195") || !strings.Contains(sent, "https://github.com/egoist/mygo/pull/3286") {
		t.Fatalf("full GitHub URLs missing on send: %q", sent)
	}

	waitForUI(t, tt, 2*time.Second, "sent pasted chips rendered", func() bool {
		_, ok1 := tt.AccessByRole(myui.RoleLink, "#195")
		_, ok2 := tt.AccessByRole(myui.RoleLink, "egoist/mygo#3286")
		return ok1 && ok2
	})
	infoPR, _ := tt.AccessByRole(myui.RoleLink, "egoist/mygo#3286")
	tt.ClickAt(infoPR.Bounds.Center())
	waitForUI(t, tt, 2*time.Second, "pasted cross-repo PR opened in panel", func() bool {
		st := a.panelSessionFor(a.activePanelScopePeek())
		return a.inspectorOpen.Peek() && st.activeTabID.Peek() == "https://github.com/egoist/mygo/pull/3286"
	})

	// Pasting inside a fenced code block leaves raw URL untouched.
	a.draft.Set("```\n")
	settleFrames(tt)
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	a.composerEl.SetTextSelection(4, 4)
	tt.SetClipboard("https://github.com/XGrin/Shoal/issues/195")
	tt.Command("paste")
	settleFrames(tt)
	if got := a.draft.Peek(); got != "```\nhttps://github.com/XGrin/Shoal/issues/195" {
		t.Fatalf("pasting inside code fence should keep raw URL, got %q", got)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestAssistantMarkdownUnifiedGitHubChipsHoverClickAndNarrowWrap(t *testing.T) {
	assistantMD := strings.Join([]string{
		"已完成统一排查：同仓 [#195](https://github.com/XGrin/Shoal/issues/195) 与 [统一引用样式 PR #188](https://github.com/XGrin/Shoal/pull/188) 统一为轻量行内芯片；跨仓引用 [egoist/mygo#3286](https://github.com/egoist/mygo/pull/3286) 与裸链 https://github.com/XGrin/Shoal/pull/192 均能识别。普通外链 [GitHub Docs](https://docs.github.com/en) 与行内代码 `#195` 保持原样。",
		"",
		"- 已合并拉取请求：[#174](https://github.com/XGrin/Shoal/pull/174) 使用完成态图标",
		"- 详情不可用条目：[#9999](https://github.com/XGrin/Shoal/issues/9999) 仍可点击打开",
	}, "\n")

	t.Run("desktop_light_hover_click_and_fallback", func(t *testing.T) {
		mc := client.NewMockGitPRClient(client.MockOptions{InstantStreaming: true})
		a := NewApp(mc, Options{Lang: LangZH, Theme: ThemeLight})
		tt := newUITester(t, a.View, 1320, 840)
		defer tt.Close()
		settleFrames(tt)

		_ = selectIdleTopSession(t, a, tt)
		waitForUI(t, tt, 2*time.Second, "GitHubOrigin loaded", func() bool {
			return strings.EqualFold(a.currentSessionGitHubRepoPeek(), "xgrin/shoal")
		})
		row := newTranscriptRow(client.Item{
			ID:       "asst-gh-unified",
			Kind:     client.ItemAssistantMessage,
			Markdown: assistantMD,
		})
		a.setTranscriptRows([]*transcriptRow{row})
		tt.Advance(600 * time.Millisecond)
		settleFrames(tt)

		// All GitHub links render as RoleLink chips; inline code `#195` does NOT add a second #195 link.
		expectedLinks := []string{"#195", "统一引用样式 PR #188", "egoist/mygo#3286", "#192", "#174", "#9999", "GitHub Docs"}
		for _, label := range expectedLinks {
			if _, ok := tt.AccessByRole(myui.RoleLink, label); !ok {
				t.Fatalf("missing link %q in assistant Markdown, texts=%v", label, tt.Texts())
			}
		}
		count195 := 0
		for _, n := range tt.AccessAll() {
			if n.Role == myui.RoleLink && n.Name == "#195" {
				count195++
			}
		}
		if count195 != 1 {
			t.Fatalf("expected exactly 1 #195 link (inline code must stay plain), got %d", count195)
		}

		// Hover #195 -> shared preview card shows repo, title, and status.
		info195, _ := tt.AccessByRole(myui.RoleLink, "#195")
		tt.MoveTo(info195.Bounds.Center())
		tt.Advance(githubPreviewOpenDelay + 200*time.Millisecond)
		waitForUI(t, tt, 2*time.Second, "assistant #195 preview card hydrated", func() bool {
			return tt.HasText("XGrin/Shoal #195") &&
				tt.HasText("输入框补全增强——@ 文件与 # GitHub 补全") &&
				tt.HasText("开放中")
		})
		settleFrames(tt)

		// Click #195 -> opens workspace panel GitHub Issue tab.
		tt.ClickAt(info195.Bounds.Center())
		waitForUI(t, tt, 2*time.Second, "assistant #195 opened in panel", func() bool {
			st := a.panelSessionFor(a.activePanelScopePeek())
			return a.inspectorOpen.Peek() && st.activeTabID.Peek() == "https://github.com/xgrin/shoal/issues/195"
		})
		a.inspectorOpen.Set(false)
		settleFrames(tt)

		// Hover unavailable #9999 -> degrades cleanly to Issue badge + XGrin/Shoal #9999, and click still opens target.
		tt.MoveTo(myui.Point{X: 2, Y: 2})
		tt.Advance(githubPreviewCloseDelay + 200*time.Millisecond)
		settleFrames(tt)
		info9999, _ := tt.AccessByRole(myui.RoleLink, "#9999")
		tt.MoveTo(info9999.Bounds.Center())
		tt.Advance(githubPreviewOpenDelay + 200*time.Millisecond)
		waitForUI(t, tt, 2*time.Second, "degraded preview card visible for unavailable #9999", func() bool {
			return tt.HasText("XGrin/Shoal #9999") && tt.HasText("Issue")
		})
		tt.ClickAt(info9999.Bounds.Center())
		waitForUI(t, tt, 2*time.Second, "unavailable #9999 still opens target tab", func() bool {
			st := a.panelSessionFor(a.activePanelScopePeek())
			return a.inspectorOpen.Peek() && st.activeTabID.Peek() == "https://github.com/xgrin/shoal/issues/9999"
		})
		a.inspectorOpen.Set(false)
		tt.MoveTo(myui.Point{X: 2, Y: 2})
		tt.Advance(githubPreviewCloseDelay + 200*time.Millisecond)
		settleFrames(tt)
		if tt.HasText("XGrin/Shoal #9999") {
			t.Fatalf("expected #9999 preview card dismissed before clicking GitHub Docs; texts=%v", tt.Texts())
		}

		// Clicking regular external link opens the standard web link confirmation dialog.
		docsLink, ok := tt.AccessByRole(myui.RoleLink, "GitHub Docs")
		if !ok {
			t.Fatalf("missing GitHub Docs link; texts=%v", tt.Texts())
		}
		tt.ClickAt(docsLink.Bounds.Center())
		settleFrames(tt)
		if a.pendingWebLink.Peek().URL != "https://docs.github.com/en" {
			t.Fatalf("expected standard web link dialog for GitHub Docs, got %+v", a.pendingWebLink.Peek())
		}
		if u := tt.Untracked(); len(u) > 0 {
			t.Fatalf("unexpected untracked reads: %v", u)
		}
		assertNoFloatingOwnedWrites(t, tt)
	})

	t.Run("mobile_dark_narrow_wrap_and_tap", func(t *testing.T) {
		mc := client.NewMockGitPRClient(client.MockOptions{InstantStreaming: true})
		a := NewApp(mc, Options{Lang: LangZH, Theme: ThemeDark})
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
		selectSessionAndWait(t, tt, a, sessKey, true)
		tt.Advance(300 * time.Millisecond)
		settleFrames(tt)

		longMD := "已检查窄窗排版：[#195](https://github.com/XGrin/Shoal/issues/195)、[统一行内 GitHub 引用与悬停预览样式的完整实现 #188](https://github.com/XGrin/Shoal/pull/188) 以及跨仓条目 [egoist/mygo#3286](https://github.com/egoist/mygo/pull/3286) 都能随正文自然折行。"
		row := newTranscriptRow(client.Item{
			ID:       "asst-gh-mobile",
			Kind:     client.ItemAssistantMessage,
			Markdown: longMD,
		})
		a.setTranscriptRows([]*transcriptRow{row})
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)

		for _, label := range []string{"#195", "统一行内 GitHub 引用与悬停预览样式的完整实现 #188", "egoist/mygo#3286"} {
			info, ok := tt.AccessByRole(myui.RoleLink, label)
			if !ok {
				t.Fatalf("missing mobile link %q", label)
			}
			if info.Bounds.X < 0 || info.Bounds.X+info.Bounds.W > 390 {
				t.Fatalf("mobile link %q overflowed 390px viewport: %+v", label, info.Bounds)
			}
		}
		info3286, _ := tt.AccessByRole(myui.RoleLink, "egoist/mygo#3286")
		tt.ClickAt(info3286.Bounds.Center())
		waitForUI(t, tt, 2*time.Second, "mobile tap opened cross-repo PR", func() bool {
			st := a.panelSessionFor(a.activePanelScopePeek())
			return a.mobileInspector.Peek() && st.activeTabID.Peek() == "https://github.com/egoist/mygo/pull/3286"
		})
		if u := tt.Untracked(); len(u) > 0 {
			t.Fatalf("unexpected untracked reads (mobile): %v", u)
		}
		assertNoFloatingOwnedWrites(t, tt)
	})
}

func TestGitHubChipStatusIconColorByStatus(t *testing.T) {
	cases := []struct {
		name      string
		url       string
		state     string
		wantIcon  *myui.SVG
		wantColor s.Color
	}{
		{"open issue", "https://github.com/xgrin/shoal/issues/195", "OPEN", issueIcon, s.Palette.Success},
		{"open PR", "https://github.com/xgrin/shoal/pull/188", "OPEN", icPull, s.Palette.Success},
		{"merged PR", "https://github.com/egoist/mygo/pull/3286", "MERGED", pullMergedIcon, colAccentTint},
		{"completed issue", "https://github.com/xgrin/shoal/issues/206", "COMPLETED", issueDoneIcon, colAccentTint},
		{"closed issue", "https://github.com/xgrin/shoal/issues/206", "CLOSED", issueDoneIcon, colAccentTint},
		{"closed PR", "https://github.com/xgrin/shoal/pull/161", "CLOSED", pullClosedIcon, s.Palette.Danger},
		{"draft PR", "https://github.com/xgrin/shoal/pull/192", "DRAFT", pullDraftIcon, colTextSecondary},
		{"not planned issue", "https://github.com/xgrin/shoal/issues/199", "NOT_PLANNED", issueSkippedIcon, colTextSecondary},
		{"unknown issue", "https://github.com/xgrin/shoal/issues/999", "", issueIcon, colTextSecondary},
	}
	for _, tc := range cases {
		ic, col := githubStatusStyle(tc.url, tc.state)
		if ic != tc.wantIcon || col != tc.wantColor {
			t.Fatalf("%s: got (%p, %v), want (%p, %v)", tc.name, ic, col, tc.wantIcon, tc.wantColor)
		}
	}
}

func TestComposerPasteGitHubChipsHydrateStatusOnNewDraft(t *testing.T) {
	mc := client.NewMockGitPRClient(client.MockOptions{InstantStreaming: true})
	a := NewApp(mc, Options{Lang: LangZH, Theme: ThemeLight})
	tt := newUITester(t, a.View, 1100, 730)
	defer tt.Close()
	settleFrames(tt)

	if err := tt.Click("新建对话"); err != nil {
		t.Fatalf("open new draft: %v", err)
	}
	settleFrames(tt)
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.SetClipboard("对比 https://github.com/XGrin/Shoal/issues/195 与 https://github.com/egoist/mygo/pull/3286 的实现差异")
	if !tt.Command("paste") {
		t.Fatal("composer did not accept paste")
	}
	waitForUI(t, tt, 2*time.Second, "both pasted composer chips hydrated status", func() bool {
		st195 := a.githubPreviewSignal("local-mac", "https://github.com/xgrin/shoal/issues/195").Peek().state
		st3286 := a.githubPreviewSignal("local-mac", "https://github.com/egoist/mygo/pull/3286").Peek().state
		return st195 == "OPEN" && st3286 == "MERGED"
	})
	settleFrames(tt)
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestGitHubChipWrappedRowsMaintainVerticalSpacing(t *testing.T) {
	mc := client.NewMockGitPRClient(client.MockOptions{InstantStreaming: true})
	a := NewApp(mc, Options{Lang: LangZH, Theme: ThemeLight})
	sample := "对比 https://github.com/XGrin/Shoal/issues/195 https://github.com/XGrin/Shoal/pull/188 https://github.com/egoist/mygo/pull/3286 https://github.com/XGrin/Shoal/pull/161 和 https://github.com/XGrin/Shoal/pull/192 的实现差异"

	tt := newUITester(t, func() {
		a.userText(sample).Style(s.Width(s.Fill), s.FontSize(14))
	}, 360, 200)
	defer tt.Close()
	settleFrames(tt)

	var rects []myui.Rect
	for _, n := range tt.AccessAll() {
		if n.Role == myui.RoleLink && strings.Contains(n.Name, "#") && n.Bounds.H > 0 {
			rects = append(rects, n.Bounds)
		}
	}
	if len(rects) < 5 {
		t.Fatalf("expected 5 GitHub chip links, got %d", len(rects))
	}
	// Group chips by visual row and assert clear vertical gap between stacked rows.
	var rowBottoms, rowTops []float32
	for _, rc := range rects {
		if len(rowTops) == 0 || rc.Y-rowTops[len(rowTops)-1] > 4 {
			rowTops = append(rowTops, rc.Y)
			rowBottoms = append(rowBottoms, rc.Y+rc.H)
		} else if rc.Y+rc.H > rowBottoms[len(rowBottoms)-1] {
			rowBottoms[len(rowBottoms)-1] = rc.Y + rc.H
		}
	}
	if len(rowTops) < 2 {
		t.Fatalf("expected chips to wrap onto at least 2 rows at 360 DIP width, got %d row(s)", len(rowTops))
	}
	for i := 1; i < len(rowTops); i++ {
		gap := rowTops[i] - rowBottoms[i-1]
		if gap < 5 {
			t.Fatalf("vertical gap between chip row %d and %d too cramped: %.2f DIP (want >= 5 DIP)", i-1, i, gap)
		}
	}
}

func TestGitHubChipBaselineAlignsWithSurroundingText(t *testing.T) {
	mc := client.NewMockGitPRClient(client.MockOptions{InstantStreaming: true})
	a := NewApp(mc, Options{Lang: LangZH, Theme: ThemeLight})
	sample := "HH https://github.com/XGrin/Shoal/issues/195 HH"

	tt := newUITester(t, func() {
		a.userText(sample).Style(s.Width(s.Fill), s.FontSize(14))
	}, 420, 80)
	defer tt.Close()
	settleFrames(tt)

	var chipRect myui.Rect
	for _, n := range tt.AccessAll() {
		if n.Role == myui.RoleLink && strings.Contains(n.Name, "#195") {
			chipRect = n.Bounds
			break
		}
	}
	if chipRect.W <= 0 || chipRect.H <= 0 {
		t.Fatalf("missing rendered GitHub chip bounds: %+v", chipRect)
	}
	img := tt.Image()
	b := img.Bounds()
	scaleX := float32(b.Dx()) / 420
	scaleY := float32(b.Dy()) / 80
	bandMidY := func(x0, x1, y0, y1 float32) (float32, bool) {
		px0 := max(b.Min.X, b.Min.X+int(x0*scaleX))
		px1 := min(b.Max.X, b.Min.X+int(x1*scaleX))
		py0 := max(b.Min.Y, b.Min.Y+int(y0*scaleY))
		py1 := min(b.Max.Y, b.Min.Y+int(y1*scaleY))
		top, bot := py1, py0-1
		for y := py0; y < py1; y++ {
			for x := px0; x < px1; x++ {
				r, g, bl, _ := img.At(x, y).RGBA()
				luma := (299*r + 587*g + 114*bl) / 1000 >> 8
				if luma < 90 {
					if y < top {
						top = y
					}
					if y > bot {
						bot = y
					}
				}
			}
		}
		if bot < top {
			return 0, false
		}
		return float32(top+bot) / (2 * scaleY), true
	}
	// Sample leading plain text ("HH"), chip number ("#195" on right half of chip), and trailing plain text ("HH").
	leftMid, okL := bandMidY(0, chipRect.X-2, 0, 80)
	chipMid, okC := bandMidY(chipRect.X+chipRect.W*0.55, chipRect.X+chipRect.W-4, chipRect.Y+2, chipRect.Y+chipRect.H-2)
	rightMid, okR := bandMidY(chipRect.X+chipRect.W+2, 420, 0, 80)
	if !okL || !okC || !okR {
		t.Fatalf("failed to sample glyph ink (left=%v chip=%v right=%v, chipRect=%+v)", okL, okC, okR, chipRect)
	}
	if diff := leftMid - chipMid; diff < -1.0 || diff > 1.0 {
		t.Fatalf("leading text vertical midpoint (%.2f) misaligned with chip text (%.2f), diff=%.2f DIP", leftMid, chipMid, diff)
	}
	if diff := rightMid - chipMid; diff < -1.0 || diff > 1.0 {
		t.Fatalf("trailing text vertical midpoint (%.2f) misaligned with chip text (%.2f), diff=%.2f DIP", rightMid, chipMid, diff)
	}
}

func TestRewritePastedGitHubURLsContextAndBoundaries(t *testing.T) {
	unchangedCases := []struct {
		name   string
		prefix string
		pasted string
		suffix string
	}{
		{
			name:   "inside existing inline code span before closing backtick",
			prefix: "see `code ",
			pasted: "https://github.com/xgrin/shoal/issues/215",
			suffix: "`",
		},
		{
			name:   "inside unclosed inline code span",
			prefix: "see `code ",
			pasted: "https://github.com/xgrin/shoal/issues/215",
			suffix: "",
		},
		{
			name:   "inside existing closed markdown link destination",
			prefix: "[详情](",
			pasted: "https://github.com/xgrin/shoal/issues/215",
			suffix: ")",
		},
		{
			name:   "inside unclosed markdown link destination",
			prefix: "[详情](",
			pasted: "https://github.com/xgrin/shoal/issues/215",
			suffix: "",
		},
		{
			name:   "inside angle-bracket markdown link destination",
			prefix: "[详情](<",
			pasted: "https://github.com/xgrin/shoal/issues/215",
			suffix: ">)",
		},
		{
			name:   "inside reference link definition",
			prefix: "[ref]: ",
			pasted: "https://github.com/xgrin/shoal/issues/215",
			suffix: "",
		},
		{
			name:   "trailing identifier chars after issue number",
			prefix: "",
			pasted: "https://github.com/xgrin/shoal/issues/215abc",
			suffix: "",
		},
		{
			name:   "trailing hyphen segment after issue number",
			prefix: "",
			pasted: "https://github.com/xgrin/shoal/issues/215-extra",
			suffix: "",
		},
		{
			name:   "trailing path segment after issue number",
			prefix: "",
			pasted: "https://github.com/xgrin/shoal/issues/215/extra",
			suffix: "",
		},
		{
			name:   "trailing path segment after PR subpath",
			prefix: "",
			pasted: "https://github.com/xgrin/shoal/pull/218/files/extra",
			suffix: "",
		},
		{
			name:   "issue number exceeding 10 digits",
			prefix: "",
			pasted: "https://github.com/xgrin/shoal/issues/12345678901",
			suffix: "",
		},
		{
			name:   "pasted directly before identifier suffix in existing draft",
			prefix: "",
			pasted: "https://github.com/xgrin/shoal/issues/215",
			suffix: "abc",
		},
		{
			name:   "embedded inside query value of another URL",
			prefix: "https://example.com/?next=",
			pasted: "https://github.com/xgrin/shoal/issues/215",
			suffix: "",
		},
	}
	for _, tc := range unchangedCases {
		got, refs, changed := rewritePastedGitHubURLsInContext(tc.prefix, tc.pasted, tc.suffix, "xgrin/shoal")
		if changed || got != tc.pasted || len(refs) != 0 {
			t.Fatalf("%s: got (%q, %+v, changed=%v), want untouched %q", tc.name, got, refs, changed, tc.pasted)
		}
	}

	// Valid URL pasted after a closed inline code span or closed markdown link is still rewritten.
	gotAfterCode, refsAfterCode, changed := rewritePastedGitHubURLsInContext(
		"see `code` ", "https://github.com/XGrin/Shoal/issues/215", "", "xgrin/shoal",
	)
	if !changed || gotAfterCode != "#215" || len(refsAfterCode) != 1 || refsAfterCode[0].token != "#215" {
		t.Fatalf("after closed inline code: got (%q, %+v, %v)", gotAfterCode, refsAfterCode, changed)
	}

	// Mixed paste closing an existing markdown link followed by a valid standalone URL.
	gotMixed, refsMixed, changed := rewritePastedGitHubURLsInContext(
		"[详情](",
		"https://github.com/xgrin/shoal/issues/215) 与 https://github.com/xgrin/shoal/issues/215abc 和 https://github.com/XGrin/Shoal/pull/218/files#diff-abc",
		"",
		"xgrin/shoal",
	)
	wantMixed := "https://github.com/xgrin/shoal/issues/215) 与 https://github.com/xgrin/shoal/issues/215abc 和 #218"
	if !changed || gotMixed != wantMixed || len(refsMixed) != 1 {
		t.Fatalf("mixed paste:\ngot:  (%q, %+v, changed=%v)\nwant: %q with 1 ref", gotMixed, refsMixed, changed, wantMixed)
	}
	if refsMixed[0].linkURL() != "https://github.com/XGrin/Shoal/pull/218/files#diff-abc" {
		t.Fatalf("expected full URL preserved in pasted ref, got %+v", refsMixed[0])
	}
}

func TestComposerPasteToSendContextValidationAndBoundaries(t *testing.T) {
	stub := &githubSendCaptureClient{
		MockGitPRClient: client.NewMockGitPRClient(client.MockOptions{InstantStreaming: true}),
	}
	a := NewApp(stub, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1320, 840)
	defer tt.Close()
	settleFrames(tt)

	_ = selectIdleTopSession(t, a, tt)
	waitForUI(t, tt, 2*time.Second, "current session GitHubOrigin loaded", func() bool {
		return strings.EqualFold(a.currentSessionGitHubRepoPeek(), "xgrin/shoal")
	})

	sendAndCapture := func(desc string) string {
		t.Helper()
		prev := stub.lastSent()
		a.sendMessage()
		waitForUI(t, tt, 2*time.Second, desc, func() bool {
			return stub.lastSent() != prev && a.draft.Peek() == "" && a.activeSess.Peek().ActiveTurnID == ""
		})
		settleFrames(tt)
		return stub.lastSent()
	}

	// 1. Pasting into an existing inline code span before closing backtick keeps original URL through send.
	a.draft.Set("see `code `")
	settleFrames(tt)
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	a.composerEl.SetTextSelection(10, 10)
	tt.SetClipboard("https://github.com/xgrin/shoal/issues/215")
	tt.Command("paste")
	settleFrames(tt)
	const wantInlineCode = "see `code https://github.com/xgrin/shoal/issues/215`"
	if got := a.draft.Peek(); got != wantInlineCode {
		t.Fatalf("inline code paste draft:\ngot:  %q\nwant: %q", got, wantInlineCode)
	}
	if refs := a.compose.githubRefs.Peek(); len(refs) != 0 {
		t.Fatalf("inline code paste should track 0 refs, got %+v", refs)
	}
	if sent := sendAndCapture("inline code paste sent"); sent != wantInlineCode {
		t.Fatalf("inline code sent text:\ngot:  %q\nwant: %q", sent, wantInlineCode)
	}

	// 2. Pasting into an existing Markdown link destination `[详情](|)` keeps original URL without nested links.
	a.draft.Set("[详情]()")
	settleFrames(tt)
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	a.composerEl.SetTextSelection(5, 5)
	tt.SetClipboard("https://github.com/xgrin/shoal/issues/215")
	tt.Command("paste")
	settleFrames(tt)
	const wantMDLink = "[详情](https://github.com/xgrin/shoal/issues/215)"
	if got := a.draft.Peek(); got != wantMDLink {
		t.Fatalf("markdown link destination paste draft:\ngot:  %q\nwant: %q", got, wantMDLink)
	}
	if refs := a.compose.githubRefs.Peek(); len(refs) != 0 {
		t.Fatalf("markdown link destination paste should track 0 refs, got %+v", refs)
	}
	if sent := sendAndCapture("markdown link destination paste sent"); sent != wantMDLink {
		t.Fatalf("markdown link destination sent text:\ngot:  %q\nwant: %q", sent, wantMDLink)
	}

	// 3. Pasting non-item URL `/issues/215abc` keeps original URL untouched and renders no #215 chip.
	a.draft.Set("")
	settleFrames(tt)
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	const nonItemURL = "https://github.com/xgrin/shoal/issues/215abc"
	tt.SetClipboard(nonItemURL)
	tt.Command("paste")
	settleFrames(tt)
	if got := a.draft.Peek(); got != nonItemURL {
		t.Fatalf("non-item URL paste draft:\ngot:  %q\nwant: %q", got, nonItemURL)
	}
	if refs := a.compose.githubRefs.Peek(); len(refs) != 0 {
		t.Fatalf("non-item URL paste should track 0 refs, got %+v", refs)
	}
	if sent := sendAndCapture("non-item URL paste sent"); sent != nonItemURL {
		t.Fatalf("non-item URL sent text:\ngot:  %q\nwant: %q", sent, nonItemURL)
	}
	if _, ok := tt.AccessByRole(myui.RoleLink, "#215"); ok {
		t.Fatalf("non-item URL %q must not render a #215 chip", nonItemURL)
	}

	// 4. Mixed paste preserves invalid/code/markdown URLs while converting standalone valid URLs.
	a.draft.Set("")
	settleFrames(tt)
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	const mixedPaste = "检查 `https://github.com/xgrin/shoal/issues/215`、[详情](https://github.com/xgrin/shoal/issues/216)、https://github.com/xgrin/shoal/issues/215abc、https://github.com/XGrin/Shoal/issues/195 和 https://github.com/egoist/mygo/pull/3286"
	tt.SetClipboard(mixedPaste)
	tt.Command("paste")
	settleFrames(tt)
	const wantMixedDraft = "检查 `https://github.com/xgrin/shoal/issues/215`、[详情](https://github.com/xgrin/shoal/issues/216)、https://github.com/xgrin/shoal/issues/215abc、#195 和 egoist/mygo#3286"
	if got := a.draft.Peek(); got != wantMixedDraft {
		t.Fatalf("mixed paste draft:\ngot:  %q\nwant: %q", got, wantMixedDraft)
	}
	if refs := a.compose.githubRefs.Peek(); len(refs) != 2 {
		t.Fatalf("expected 2 tracked refs for mixed paste, got %+v", refs)
	}
	sentMixed := sendAndCapture("mixed paste sent")
	for _, wantRaw := range []string{
		"`https://github.com/xgrin/shoal/issues/215`",
		"[详情](https://github.com/xgrin/shoal/issues/216)",
		"https://github.com/xgrin/shoal/issues/215abc",
		"[#195](https://github.com/xgrin/shoal/issues/195",
		"[egoist/mygo#3286](https://github.com/egoist/mygo/pull/3286",
	} {
		if !strings.Contains(sentMixed, wantRaw) {
			t.Fatalf("mixed sent text missing %q:\n%q", wantRaw, sentMixed)
		}
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestGitHubRefFullURLPreservedOnDesktopPreviewCardAndMobileTap(t *testing.T) {
	const (
		diffURL      = "https://github.com/XGrin/Shoal/pull/218/files#diff-abc"
		commentURL   = "https://github.com/XGrin/Shoal/issues/215#issuecomment-42"
		mockDiffURL  = "https://github.com/XGrin/Shoal/pull/188/files#diff-abc"
		mockComment  = "https://github.com/XGrin/Shoal/issues/195#issuecomment-42"
		canonical195 = "https://github.com/xgrin/shoal/issues/195"
	)

	runDesktopCase := func(t *testing.T, forceHost string) {
		mc := client.NewMockGitPRClient(client.MockOptions{InstantStreaming: true})
		a := NewApp(mc, Options{Lang: LangZH, Theme: ThemeLight})
		tt := newUITester(t, a.View, 1320, 840)
		defer tt.Close()
		settleFrames(tt)

		var selected client.Session
		if forceHost == "" {
			selected = selectIdleTopSession(t, a, tt)
		} else {
			var key client.SessionKey
			for _, ss := range a.sessionsByH.Peek()[forceHost] {
				if canForkSession(ss) && !sessionIsStreaming(ss) && ss.State == client.SessionIdle {
					key = ss.Key()
					break
				}
			}
			if key.SessionID == "" {
				t.Fatalf("expected an idle top-level session on host %q", forceHost)
			}
			selectSessionAndWait(t, tt, a, key, false)
			selected = a.activeSess.Peek()
		}
		waitForUI(t, tt, 2*time.Second, "GitHubOrigin loaded", func() bool {
			return strings.EqualFold(a.currentSessionGitHubRepoPeek(), "xgrin/shoal")
		})

		md := strings.Join([]string{
			"核对差异：[diff #218](" + diffURL + ") 与评论：[comment #215](" + commentURL + ")。",
			"",
			"已缓存条目：[PR diff](" + mockDiffURL + ")、[Issue comment](" + mockComment + ") 与常规条目：[#195](https://github.com/XGrin/Shoal/issues/195)。",
		}, "\n")
		row := newTranscriptRow(client.Item{
			ID:       "asst-gh-full-url",
			Kind:     client.ItemAssistantMessage,
			Markdown: md,
		})
		a.setTranscriptRows([]*transcriptRow{row})
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)

		// 1. Desktop chip click on /pull/218/files#diff-abc routes to web link dialog with full URL (not internal panel).
		infoDiff, ok := tt.AccessByRole(myui.RoleLink, "diff #218")
		if !ok {
			t.Fatalf("missing diff #218 link; texts=%v", tt.Texts())
		}
		tt.ClickAt(infoDiff.Bounds.Center())
		settleFrames(tt)
		if a.inspectorOpen.Peek() {
			t.Fatal("subpath+fragment PR URL must not open internal panel and strip target")
		}
		if got := a.pendingWebLink.Peek().URL; got != diffURL {
			t.Fatalf("desktop chip click pendingWebLink.URL = %q, want %q", got, diffURL)
		}
		if err := tt.Click("打开"); err != nil {
			t.Fatalf("confirm open diffURL: %v", err)
		}
		settleFrames(tt)
		if !slices.Contains(tt.OpenedURLs(), diffURL) {
			t.Fatalf("OpenedURLs = %v, want %q", tt.OpenedURLs(), diffURL)
		}

		// 2. Desktop chip click on /issues/215#issuecomment-42 preserves fragment via web link path.
		infoComment, ok := tt.AccessByRole(myui.RoleLink, "comment #215")
		if !ok {
			t.Fatalf("missing comment #215 link")
		}
		tt.ClickAt(infoComment.Bounds.Center())
		settleFrames(tt)
		if a.inspectorOpen.Peek() {
			t.Fatal("fragment issue URL must not open internal panel and strip fragment")
		}
		if got := a.pendingWebLink.Peek().URL; got != commentURL {
			t.Fatalf("desktop chip click pendingWebLink.URL = %q, want %q", got, commentURL)
		}
		if err := tt.Click("打开"); err != nil {
			t.Fatalf("confirm open commentURL: %v", err)
		}
		settleFrames(tt)
		if !slices.Contains(tt.OpenedURLs(), commentURL) {
			t.Fatalf("OpenedURLs = %v, want %q", tt.OpenedURLs(), commentURL)
		}

		// 3. Preview card hydrates via canonical URL on selected.HostID, and clicking its title opens full /pull/188/files#diff-abc.
		infoPRDiff, ok := tt.AccessByRole(myui.RoleLink, "PR diff")
		if !ok {
			t.Fatalf("missing PR diff link")
		}
		prSig := a.githubPreviewSignal(selected.HostID, "https://github.com/xgrin/shoal/pull/188")
		tt.MoveTo(infoPRDiff.Bounds.Center())
		tt.Advance(githubPreviewOpenDelay + 200*time.Millisecond)
		waitForUI(t, tt, 2*time.Second, "PR #188 preview card hydrated via canonical cache", func() bool {
			return tt.HasText("XGrin/Shoal #188") && prSig.Peek().item != nil
		})
		settleFrames(tt)
		prTitle := prSig.Peek().item.Title
		if prTitle == "" {
			t.Fatal("expected non-empty hydrated PR #188 title")
		}
		if err := tt.Click(prTitle); err != nil {
			t.Fatalf("click preview card title %q: %v", prTitle, err)
		}
		settleFrames(tt)
		if a.inspectorOpen.Peek() {
			t.Fatal("preview card click for /files#diff-abc must not open internal panel")
		}
		if got := a.pendingWebLink.Peek().URL; got != mockDiffURL {
			t.Fatalf("preview card click pendingWebLink.URL = %q, want %q", got, mockDiffURL)
		}
		if err := tt.Click("取消"); err != nil {
			t.Fatalf("cancel web link dialog: %v", err)
		}
		settleFrames(tt)

		// 4. Preview card click for /issues/195#issuecomment-42 opens full fragment URL.
		tt.MoveTo(myui.Point{X: 2, Y: 2})
		tt.Advance(githubPreviewCloseDelay + 200*time.Millisecond)
		settleFrames(tt)
		infoIssueComment, ok := tt.AccessByRole(myui.RoleLink, "Issue comment")
		if !ok {
			t.Fatalf("missing Issue comment link")
		}
		tt.MoveTo(infoIssueComment.Bounds.Center())
		tt.Advance(githubPreviewOpenDelay + 200*time.Millisecond)
		waitForUI(t, tt, 2*time.Second, "Issue #195 preview card hydrated via canonical cache", func() bool {
			return tt.HasText("XGrin/Shoal #195") && tt.HasText("输入框补全增强——@ 文件与 # GitHub 补全")
		})
		settleFrames(tt)
		if err := tt.Click("输入框补全增强——@ 文件与 # GitHub 补全"); err != nil {
			t.Fatalf("click Issue #195 preview card title: %v", err)
		}
		settleFrames(tt)
		if a.inspectorOpen.Peek() {
			t.Fatal("preview card click for #issuecomment-42 must not open internal panel")
		}
		if got := a.pendingWebLink.Peek().URL; got != mockComment {
			t.Fatalf("preview card click pendingWebLink.URL = %q, want %q", got, mockComment)
		}
		if err := tt.Click("取消"); err != nil {
			t.Fatalf("cancel web link dialog: %v", err)
		}
		settleFrames(tt)

		// 5. Canonical #195 (without subpath/query/fragment) still opens inside the internal GitHub panel.
		infoCanon, ok := tt.AccessByRole(myui.RoleLink, "#195")
		if !ok {
			t.Fatalf("missing canonical #195 link")
		}
		tt.ClickAt(infoCanon.Bounds.Center())
		waitForUI(t, tt, 2*time.Second, "canonical #195 opens internal panel", func() bool {
			st := a.panelSessionFor(a.activePanelScopePeek())
			return a.inspectorOpen.Peek() && st.activeTabID.Peek() == canonical195
		})
		if u := tt.Untracked(); len(u) > 0 {
			t.Fatalf("unexpected untracked reads (desktop %q): %v", selected.HostID, u)
		}
		assertNoFloatingOwnedWrites(t, tt)
	}

	t.Run("desktop_chip_click_and_preview_card_click", func(t *testing.T) {
		runDesktopCase(t, "")
	})
	t.Run("desktop_local_host_preview_card_click", func(t *testing.T) {
		runDesktopCase(t, "local-mac")
	})
	t.Run("desktop_remote_host_preview_card_click", func(t *testing.T) {
		runDesktopCase(t, "nas-linux")
	})

	t.Run("mobile_tap_preserves_full_url", func(t *testing.T) {
		saved := client.DefaultAppPrefs()
		saved.AllowedLinkHosts = []string{"github.com"}
		mc := client.NewMockGitPRClient(client.MockOptions{InstantStreaming: true})
		a := NewApp(mc, Options{
			Lang:        LangZH,
			Theme:       ThemeDark,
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
		selectSessionAndWait(t, tt, a, sessKey, true)
		tt.Advance(300 * time.Millisecond)
		settleFrames(tt)

		row := newTranscriptRow(client.Item{
			ID:       "asst-gh-mobile-full",
			Kind:     client.ItemAssistantMessage,
			Markdown: "查看 [diff #218](" + diffURL + ")、[comment #215](" + commentURL + ") 和 [#195](https://github.com/XGrin/Shoal/issues/195)。",
		})
		a.setTranscriptRows([]*transcriptRow{row})
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)

		infoDiff, ok := tt.AccessByRole(myui.RoleLink, "diff #218")
		if !ok {
			t.Fatalf("missing mobile diff #218 link")
		}
		tt.ClickAt(infoDiff.Bounds.Center())
		settleFrames(tt)
		if a.mobileInspector.Peek() {
			t.Fatal("mobile tap on /pull/218/files#diff-abc must not open internal panel")
		}
		if !slices.Equal(tt.OpenedURLs(), []string{diffURL}) {
			t.Fatalf("mobile tap OpenedURLs = %v, want [%s]", tt.OpenedURLs(), diffURL)
		}

		infoComment, ok := tt.AccessByRole(myui.RoleLink, "comment #215")
		if !ok {
			t.Fatalf("missing mobile comment #215 link")
		}
		tt.ClickAt(infoComment.Bounds.Center())
		settleFrames(tt)
		if a.mobileInspector.Peek() {
			t.Fatal("mobile tap on /issues/215#issuecomment-42 must not open internal panel")
		}
		if !slices.Equal(tt.OpenedURLs(), []string{diffURL, commentURL}) {
			t.Fatalf("mobile tap OpenedURLs = %v, want [%s %s]", tt.OpenedURLs(), diffURL, commentURL)
		}

		infoCanon, ok := tt.AccessByRole(myui.RoleLink, "#195")
		if !ok {
			t.Fatalf("missing mobile canonical #195 link")
		}
		tt.ClickAt(infoCanon.Bounds.Center())
		waitForUI(t, tt, 2*time.Second, "mobile tap canonical #195 opens panel", func() bool {
			st := a.panelSessionFor(a.activePanelScopePeek())
			return a.mobileInspector.Peek() && st.activeTabID.Peek() == canonical195
		})
		if u := tt.Untracked(); len(u) > 0 {
			t.Fatalf("unexpected untracked reads (mobile): %v", u)
		}
		assertNoFloatingOwnedWrites(t, tt)
	})

	t.Run("user_bubble_pasted_subpath_and_fragment_click", func(t *testing.T) {
		stub := &githubSendCaptureClient{
			MockGitPRClient: client.NewMockGitPRClient(client.MockOptions{InstantStreaming: true}),
		}
		a := NewApp(stub, Options{Lang: LangZH})
		tt := newUITester(t, a.View, 1320, 840)
		defer tt.Close()
		settleFrames(tt)

		_ = selectIdleTopSession(t, a, tt)
		waitForUI(t, tt, 2*time.Second, "GitHubOrigin loaded", func() bool {
			return strings.EqualFold(a.currentSessionGitHubRepoPeek(), "xgrin/shoal")
		})
		a.draft.Set("")
		settleFrames(tt)
		if err := tt.Focus("Message composer"); err != nil {
			t.Fatal(err)
		}
		tt.SetClipboard("查看 " + diffURL + " 和 " + commentURL)
		tt.Command("paste")
		settleFrames(tt)
		if got, want := a.draft.Peek(), "查看 #218 和 #215"; got != want {
			t.Fatalf("draft after paste = %q, want %q", got, want)
		}
		a.sendMessage()
		waitForUI(t, tt, 2*time.Second, "pasted subpath/fragment message sent", func() bool {
			return stub.lastSent() != "" && a.draft.Peek() == "" && a.activeSess.Peek().ActiveTurnID == ""
		})
		settleFrames(tt)

		waitForUI(t, tt, 2*time.Second, "sent user-bubble chips rendered", func() bool {
			_, ok1 := tt.AccessByRole(myui.RoleLink, "#218")
			_, ok2 := tt.AccessByRole(myui.RoleLink, "#215")
			return ok1 && ok2
		})
		info218, _ := tt.AccessByRole(myui.RoleLink, "#218")
		tt.ClickAt(info218.Bounds.Center())
		settleFrames(tt)
		if a.inspectorOpen.Peek() || a.pendingWebLink.Peek().URL != diffURL {
			t.Fatalf("user-bubble #218 click: inspector=%v pending=%q, want %q", a.inspectorOpen.Peek(), a.pendingWebLink.Peek().URL, diffURL)
		}
		a.pendingWebLink.Set(webLinkConfirm{})
		settleFrames(tt)

		info215, _ := tt.AccessByRole(myui.RoleLink, "#215")
		tt.ClickAt(info215.Bounds.Center())
		settleFrames(tt)
		if a.inspectorOpen.Peek() || a.pendingWebLink.Peek().URL != commentURL {
			t.Fatalf("user-bubble #215 click: inspector=%v pending=%q, want %q", a.inspectorOpen.Peek(), a.pendingWebLink.Peek().URL, commentURL)
		}
		if u := tt.Untracked(); len(u) > 0 {
			t.Fatalf("unexpected untracked reads (user bubble): %v", u)
		}
		assertNoFloatingOwnedWrites(t, tt)
	})
}
