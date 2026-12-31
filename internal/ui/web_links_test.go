package ui

import (
	"slices"
	"testing"

	"github.com/XGrin/Shoal/internal/client"
	myui "github.com/egoist/mygo/ui"
)

func TestWebLinkConfirmCopyCancelRememberAndClear(t *testing.T) {
	for _, width := range []float32{1400, 390} {
		saved := client.DefaultAppPrefs()
		a := NewApp(client.NewMockClient(client.MockOptions{}), Options{
			Lang:        LangZH,
			GetAppPrefs: func() client.AppPrefs { return saved },
			SetAppPrefs: func(p client.AppPrefs) error { saved = p; return nil },
		})
		tt := newUITester(t, a.View, width, 840)
		settleFrames(tt)

		const firstURL = "https://docs.example.org/guide?page=1#intro"
		const secondURL = "https://DOCS.EXAMPLE.ORG:443/api/v2"
		const otherURL = "https://other.example.net/home"

		// Clicking an external link shows the confirmation dialog instead of opening immediately.
		a.mdOpts.OnLink(firstURL)
		settleFrames(tt)
		if len(tt.OpenedURLs()) != 0 {
			t.Fatalf("width=%v opened link before confirmation: %v", width, tt.OpenedURLs())
		}
		for _, want := range []string{"打开链接？", "链接文字不一定是它要去的地方", firstURL, "打开", "复制链接", "始终在浏览器打开此站"} {
			if !tt.HasText(want) {
				t.Fatalf("width=%v dialog missing %q; texts=%v", width, want, tt.Texts())
			}
		}

		// Cancel closes the dialog without opening.
		if err := tt.Click("取消"); err != nil {
			t.Fatalf("width=%v click cancel: %v", width, err)
		}
		settleFrames(tt)
		if tt.HasText("打开链接？") || len(tt.OpenedURLs()) != 0 {
			t.Fatalf("width=%v cancel failed: open=%v urls=%v", width, tt.HasText("打开链接？"), tt.OpenedURLs())
		}

		// Copy link puts the full real URL on the clipboard without opening the browser.
		a.mdOpts.OnLink(firstURL)
		settleFrames(tt)
		if err := tt.Click("复制链接"); err != nil {
			t.Fatalf("width=%v click copy link: %v", width, err)
		}
		settleFrames(tt)
		if got := tt.Clipboard(); got != firstURL {
			t.Fatalf("width=%v clipboard = %q, want %q", width, got, firstURL)
		}
		if len(tt.OpenedURLs()) != 0 || tt.HasText("打开链接？") {
			t.Fatalf("width=%v copy link should not open URL and should dismiss dialog", width)
		}

		// Checking "Always open this site in browser" persists the normalized host.
		a.mdOpts.OnLink(firstURL)
		settleFrames(tt)
		if err := tt.Click("始终在浏览器打开此站"); err != nil {
			t.Fatalf("width=%v click always checkbox: %v", width, err)
		}
		settleFrames(tt)
		if err := tt.Click("打开"); err != nil {
			t.Fatalf("width=%v click open: %v", width, err)
		}
		settleFrames(tt)
		if !slices.Equal(tt.OpenedURLs(), []string{firstURL}) {
			t.Fatalf("width=%v opened = %v, want [%s]", width, tt.OpenedURLs(), firstURL)
		}
		if !slices.Equal(saved.AllowedLinkHosts, []string{"docs.example.org"}) {
			t.Fatalf("width=%v saved AllowedLinkHosts = %v", width, saved.AllowedLinkHosts)
		}

		// Subsequent link to the same host (even different case / explicit default port) opens directly.
		a.mdOpts.OnLink(secondURL)
		settleFrames(tt)
		if tt.HasText("打开链接？") {
			t.Fatalf("width=%v trusted host should open directly without dialog", width)
		}
		if !slices.Equal(tt.OpenedURLs(), []string{firstURL, secondURL}) {
			t.Fatalf("width=%v opened = %v", width, tt.OpenedURLs())
		}

		// URLs with embedded userinfo never bypass confirmation and cannot be remembered.
		const phishURL = "https://docs.example.org@docs.example.org/login"
		a.mdOpts.OnLink(phishURL)
		settleFrames(tt)
		if !tt.HasText("打开链接？") || tt.HasText("始终在浏览器打开此站") {
			t.Fatalf("width=%v userinfo URL must require confirmation without remember checkbox; texts=%v", width, tt.Texts())
		}
		if err := tt.Click("取消"); err != nil {
			t.Fatalf("width=%v cancel phish: %v", width, err)
		}
		settleFrames(tt)

		// Different host still asks for confirmation.
		a.mdOpts.OnLink(otherURL)
		settleFrames(tt)
		if !tt.HasText("打开链接？") || !tt.HasText(otherURL) {
			t.Fatalf("width=%v untrusted host should show dialog", width)
		}
		if err := tt.Click("取消"); err != nil {
			t.Fatalf("width=%v cancel other: %v", width, err)
		}
		settleFrames(tt)

		// Clearing trusted hosts in Settings -> Conversation restores confirmation.
		a.visitSettings(settingsSecConversation)
		settleFrames(tt)
		if !tt.HasText("docs.example.org") || !tt.HasText("全部清除") {
			t.Fatalf("width=%v allowed host should be visible in settings; texts=%v", width, tt.Texts())
		}
		scrollPt := myui.Point{X: width * 0.65, Y: 420}
		if width < 640 {
			scrollPt = myui.Point{X: width * 0.5, Y: 500}
		}
		for range 30 {
			if err := tt.Click("全部清除"); err == nil {
				goto cleared
			}
			tt.Scroll(scrollPt, 0, 320)
			settleFrames(tt)
		}
		t.Fatalf("width=%v could not click 全部清除 after scrolling", width)
	cleared:
		settleFrames(tt)
		if len(saved.AllowedLinkHosts) != 0 {
			t.Fatalf("width=%v AllowedLinkHosts not cleared: %v", width, saved.AllowedLinkHosts)
		}
		a.leaveSettings()
		settleFrames(tt)

		a.mdOpts.OnLink(firstURL)
		settleFrames(tt)
		if !tt.HasText("打开链接？") {
			t.Fatalf("width=%v cleared host should prompt again", width)
		}
		tt.Close()
	}
}

func TestSettingsRemoveSingleAllowedLinkHost(t *testing.T) {
	saved := client.DefaultAppPrefs()
	saved.AllowedLinkHosts = []string{"alpha.example.org", "beta.example.org"}
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{
		Lang:        LangZH,
		GetAppPrefs: func() client.AppPrefs { return saved },
		SetAppPrefs: func(p client.AppPrefs) error { saved = p; return nil },
	})
	tt := newUITester(t, a.View, 1400, 1400)
	defer tt.Close()
	a.visitSettings(settingsSecConversation)
	settleFrames(tt)

	if err := tt.Click("移除 alpha.example.org"); err != nil {
		t.Fatalf("remove single host: %v", err)
	}
	settleFrames(tt)
	if !slices.Equal(saved.AllowedLinkHosts, []string{"beta.example.org"}) {
		t.Fatalf("AllowedLinkHosts = %v, want [beta.example.org]", saved.AllowedLinkHosts)
	}
}

func TestWebLinkDialogSuppressesApprovalShortcuts(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	a := NewApp(mock, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	// Open the pending approval session from mock data.
	var approvalKey client.SessionKey
	for _, h := range mock.Hosts() {
		for _, ss := range mock.Sessions(h.ID, "") {
			if ss.State == client.SessionWaitingApproval {
				approvalKey = ss.Key()
			}
		}
	}
	if approvalKey.SessionID == "" {
		t.Fatal("mock client has no waiting-approval session")
	}
	a.selectSession(approvalKey, false)
	settleFrames(tt)
	if a.pendingApprovalPeek() == nil {
		t.Fatal("expected pending approval")
	}

	// While the link confirmation dialog is open, pressing '1' or Cmd+Shift+1 must not approve the tool call.
	a.mdOpts.OnLink("https://example.org/docs")
	settleFrames(tt)
	if !tt.HasText("打开链接？") {
		t.Fatal("expected link confirmation dialog")
	}
	tt.Key(0, myui.Key1)
	tt.Key(myui.Cmd|myui.Shift, myui.Key1)
	settleFrames(tt)
	if a.pendingApprovalPeek() == nil {
		t.Fatal("pressing approval shortcut while link confirmation dialog is open should not approve")
	}
}

func TestOpenWebLinkPreservesGitHubSubpathQueryAndFragment(t *testing.T) {
	mc := client.NewMockGitPRClient(client.MockOptions{InstantStreaming: true})
	a := NewApp(mc, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1320, 840)
	defer tt.Close()
	settleFrames(tt)

	_ = selectIdleTopSession(t, a, tt)

	preserveCases := []string{
		"https://github.com/XGrin/Shoal/pull/218/files#diff-abc",
		"https://github.com/XGrin/Shoal/issues/215#issuecomment-42",
		"https://github.com/XGrin/Shoal/pull/188?w=1",
		"https://www.github.com/XGrin/Shoal/issues/215#issuecomment-42",
	}
	for _, raw := range preserveCases {
		a.openWebLink(raw)
		settleFrames(tt)
		if a.inspectorOpen.Peek() {
			t.Fatalf("openWebLink(%q) unexpectedly intercepted into internal GitHub panel", raw)
		}
		if got := a.pendingWebLink.Peek().URL; got != raw {
			t.Fatalf("openWebLink(%q) pendingWebLink.URL = %q, want %q", raw, got, raw)
		}
		a.pendingWebLink.Set(webLinkConfirm{})
		settleFrames(tt)
	}

	// Canonical GitHub item URL without subpath/query/fragment still opens inside the internal panel.
	a.openWebLink("https://github.com/XGrin/Shoal/issues/195")
	settleFrames(tt)
	st := a.panelSessionFor(a.activePanelScopePeek())
	if !a.inspectorOpen.Peek() || st.activeTabID.Peek() != "https://github.com/xgrin/shoal/issues/195" {
		t.Fatalf("canonical GitHub URL should open internal panel: open=%v tab=%q", a.inspectorOpen.Peek(), st.activeTabID.Peek())
	}
}
