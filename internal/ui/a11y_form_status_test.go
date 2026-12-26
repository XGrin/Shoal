package ui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestA11yFormAndLiveStatusSharedHelpers(t *testing.T) {
	val := myui.NewSignal("")
	errMsg := myui.NewSignal("")
	invalidFlag := myui.NewSignal(false)
	retryBusy := myui.NewSignal(false)
	mounted := myui.NewSignal(true)
	var announcer *statusAnnouncer

	tt := newUITester(t, func() {
		myui.Column().Children(func() {
			bindFieldError(myui.TextInput(val).Label("Email"), errMsg)
			bindFieldInvalid(myui.TextInput(val).Label("Code"), invalidFlag)
			myui.Show(func() bool { return errMsg.Get() != "" }, func() {
				formErrorText(errMsg)
			})
			loadingMessage("Loading items…")
			panelLoading("Loading panel…")
			panelErrorState("Panel failed", "Network timeout", "Retry panel", retryBusy.Get, func() {})
			compactErrorState("Compact failed", "Bad response", "Retry compact", retryBusy.Get, func() {})
			inlineErrorRow("Inline failed", "Parse error", "Retry inline", retryBusy.Get, func() {})
			myui.Show(mounted.Get, func() {
				announcer = newStatusAnnouncer(150 * time.Millisecond)
			})
		})
	}, 640, 640)
	defer tt.Close()
	tt.UseScreenReader()
	settleFrames(tt)
	_ = tt.Alerts()
	_ = tt.Announcements()

	// 1. bindFieldError + formErrorText expose Invalid + RoleAlert + Alert announcement.
	email, ok := tt.AccessNamed("Email")
	if !ok || email.Invalid {
		t.Fatalf("Email initially: ok=%v invalid=%v, want ok=true invalid=false", ok, email.Invalid)
	}
	errMsg.Set("Enter a valid email")
	invalidFlag.Set(true)
	settleFrames(tt)

	email, ok = tt.AccessNamed("Email")
	if !ok || !email.Invalid {
		t.Fatalf("Email after error: ok=%v invalid=%v, want invalid=true", ok, email.Invalid)
	}
	code, ok := tt.AccessNamed("Code")
	if !ok || !code.Invalid {
		t.Fatalf("Code after invalidFlag: ok=%v invalid=%v, want invalid=true", ok, code.Invalid)
	}
	if _, ok := tt.AccessByRole(myui.RoleAlert, "Enter a valid email"); !ok {
		t.Fatalf("expected RoleAlert for formErrorText")
	}
	if alerts := tt.Alerts(); !slices.Contains(alerts, "Enter a valid email") {
		t.Fatalf("expected alert announcement for formErrorText, got %v", alerts)
	}

	// 2. loadingMessage / panelLoading expose RoleStatus and Busy.
	if st, ok := tt.AccessByRole(myui.RoleStatus, "Loading items…"); !ok || !st.Busy {
		t.Fatalf("loadingMessage: ok=%v busy=%v, want RoleStatus with Busy=true", ok, st.Busy)
	}
	if st, ok := tt.AccessByRole(myui.RoleStatus, "Loading panel…"); !ok || !st.Busy {
		t.Fatalf("panelLoading status: ok=%v busy=%v, want RoleStatus with Busy=true", ok, st.Busy)
	}

	// 3. Shared error states expose RoleAlert and retry buttons expose Busy.
	alertCount := 0
	for _, n := range tt.AccessAll() {
		if n.Role == myui.RoleAlert {
			alertCount++
		}
	}
	if alertCount < 4 {
		t.Fatalf("expected RoleAlert on formErrorText + 3 shared error states, got %d", alertCount)
	}
	retryBusy.Set(true)
	settleFrames(tt)
	for _, label := range []string{"Retry panel", "Retry compact", "Retry inline"} {
		btn, ok := tt.AccessByRole(myui.RoleButton, label)
		if !ok || !btn.Busy || !btn.Disabled {
			t.Fatalf("%s: ok=%v busy=%v disabled=%v, want busy=true disabled=true", label, ok, btn.Busy, btn.Disabled)
		}
	}

	// 4. statusAnnouncer coalesces rapid calls and deduplicates SayIfChanged.
	_ = tt.Announcements()
	announcer.Say("Zoom 110%")
	announcer.Say("Zoom 125%")
	announcer.Say("Zoom 150%")
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	if got := tt.Announcements(); len(got) != 0 {
		t.Fatalf("expected no announcement before debounce delay, got %v", got)
	}
	tt.Advance(80 * time.Millisecond)
	tt.Frame()
	if got := tt.Announcements(); !slices.Equal(got, []string{"Zoom 150%"}) {
		t.Fatalf("expected single coalesced announcement [Zoom 150%%], got %v", got)
	}
	announcer.SayIfChanged("Zoom 150%")
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if got := tt.Announcements(); len(got) != 0 {
		t.Fatalf("expected SayIfChanged to suppress duplicate, got %v", got)
	}

	// 5. Unmounting cancels any pending debounced announcement cleanly.
	announcer.Say("Zoom 200%")
	mounted.Set(false)
	settleFrames(tt)
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if got := tt.Announcements(); len(got) != 0 {
		t.Fatalf("expected OnCleanup to cancel pending announcement, got %v", got)
	}
}

func TestA11yFormAndLiveStatusTextAreaLabels(t *testing.T) {
	for _, tc := range []struct {
		name        string
		lang        Lang
		wantDiffLbl string
		wantGHLbl   string
	}{
		{name: "zh", lang: LangZH, wantDiffLbl: "备注内容", wantGHLbl: "发表评论"},
		{name: "en", lang: LangEN, wantDiffLbl: "Note", wantGHLbl: "Write a comment"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: tc.lang})
			diffDraft := myui.NewSignal("")
			ghNote := myui.NewSignal("")
			p := &workspacePanel{
				App:         a,
				panelTarget: panelTarget{lang: tc.lang},
			}

			tt := newUITester(t, func() {
				myui.Column().Style(s.Width(420), s.Gap(12)).Children(func() {
					a.renderInlineQuoteCard(inlineQuoteCardOpts{
						draft:       diffDraft,
						header:      func() string { return "main.go:10 (new)" },
						headerMono:  true,
						headerIcon:  icCode,
						placeholder: func() string { return fileQuoteNotePlaceholder[a.lang.Get()] },
						inputLabel:  func() string { return fileQuoteNoteInputLabel[a.lang.Get()] },
						onAdd:       func(string) {},
					})
					myui.TextArea(ghNote).Lines(3, 8).Placeholder(p.tr("发表评论", "Write a comment")).Label(p.tr("发表评论", "Write a comment"))
				})
			}, 480, 360)
			defer tt.Close()
			settleFrames(tt)

			if n, ok := tt.AccessByRole(myui.RoleTextField, tc.wantDiffLbl); !ok || !n.Multiline {
				t.Fatalf("diff comment TextArea: ok=%v multiline=%v, want RoleTextField named %q", ok, n.Multiline, tc.wantDiffLbl)
			}
			if n, ok := tt.AccessByRole(myui.RoleTextField, tc.wantGHLbl); !ok || !n.Multiline {
				t.Fatalf("GitHub comment TextArea: ok=%v multiline=%v, want RoleTextField named %q", ok, n.Multiline, tc.wantGHLbl)
			}
		})
	}
}

func TestA11yFormAndLiveStatusSettingsValidation(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN})
	host := client.Host{
		ID:                      "remote-1",
		Name:                    "Build Box",
		Kind:                    client.HostRemote,
		CertFingerprint:         "AA:BB",
		ObservedCertFingerprint: "CC:DD",
	}

	tt := newUITester(t, func() {
		a.ctx = myui.Current()
		myui.Column().Style(s.Width(480), s.Gap(16)).Children(func() {
			myui.Dynamic(func() { a.remotePairingFields(false) })
			a.certMismatchPanel(host, false)
		})
	}, 520, 720)
	defer tt.Close()
	tt.UseScreenReader()
	settleFrames(tt)
	_ = tt.Alerts()

	// 1. Remote pairing code error binds .Error and renders RoleAlert.
	a.pairingErr.Set("Invalid pairing code")
	settleFrames(tt)
	codeField, ok := tt.AccessByRole(myui.RoleTextField, "Pairing code")
	if !ok || !codeField.Invalid {
		t.Fatalf("Pairing code field: ok=%v invalid=%v, want invalid=true", ok, codeField.Invalid)
	}
	if _, ok := tt.AccessByRole(myui.RoleAlert, "Invalid pairing code"); !ok {
		t.Fatalf("expected RoleAlert for pairingErr")
	}

	// 2. Manual mode marks missing URL & Token invalid.
	a.pairingMode.Set(1)
	a.pairingErr.Set("Address and token are required")
	settleFrames(tt)
	urlField, ok := tt.AccessByRole(myui.RoleTextField, "Remote WSS URL")
	if !ok || !urlField.Invalid {
		t.Fatalf("Remote WSS URL field: ok=%v invalid=%v, want invalid=true", ok, urlField.Invalid)
	}
	tokField, ok := tt.AccessByRole(myui.RoleTextField, "Remote token")
	if !ok || !tokField.Invalid {
		t.Fatalf("Remote token field: ok=%v invalid=%v, want invalid=true", ok, tokField.Invalid)
	}

	// 3. Certificate mismatch error binds .Error and renders RoleAlert.
	a.certPinErrFor(host.ID).Set("Fingerprint does not match")
	settleFrames(tt)
	pinField, ok := tt.AccessByRole(myui.RoleTextField, "Confirm certificate fingerprint "+host.ID)
	if !ok || !pinField.Invalid {
		t.Fatalf("Cert pin field: ok=%v invalid=%v, want invalid=true", ok, pinField.Invalid)
	}
	if _, ok := tt.AccessByRole(myui.RoleAlert, "Fingerprint does not match"); !ok {
		t.Fatalf("expected RoleAlert for certPinErr")
	}
}

func TestA11yFormAndLiveStatusProjectEmojiAndGitHubURL(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN})
	a.iconPickingProject.Set(projectIconTarget{
		HostID:      "local",
		WorkspaceID: "ws-1",
		Name:        "Shoal",
	})
	st := newPanelSessionState(false)
	p := &workspacePanel{
		App:         a,
		panelTarget: panelTarget{lang: LangEN, host: "local", workspace: "ws-1", parent: "s-1"},
		state:       st,
	}

	tt := newUITester(t, func() {
		a.ctx = myui.Current()
		myui.Column().Style(s.Width(480), s.Height(640)).Children(func() {
			p.linkedItems()
			a.projectIconDialog()
		})
	}, 520, 680)
	defer tt.Close()
	tt.UseScreenReader()
	settleFrames(tt)

	// 1. Custom emoji invalid input triggers .Error + RoleAlert.
	if err := tt.Click(projIconTabEmoji[LangEN]); err != nil {
		t.Fatalf("click Emoji tab: %v", err)
	}
	settleFrames(tt)
	if err := tt.Click(projIconCustomEmoji[LangEN]); err != nil {
		t.Fatalf("focus custom emoji input: %v", err)
	}
	tt.Type(strings.Repeat("x", protocol.MaxWorkspaceIconEmojiB+2))
	settleFrames(tt)
	emojiInput, ok := tt.AccessByRole(myui.RoleTextField, projIconCustomEmoji[LangEN])
	if !ok || !emojiInput.Invalid {
		t.Fatalf("custom emoji input: ok=%v invalid=%v, want invalid=true", ok, emojiInput.Invalid)
	}
	if _, ok := tt.AccessByRole(myui.RoleAlert, "Enter a single valid emoji"); !ok {
		t.Fatalf("expected RoleAlert for invalid custom emoji")
	}

	// Close project icon dialog so GitHub URL input is interactive.
	a.iconPickingProject.Set(projectIconTarget{})
	settleFrames(tt)
	if tt.Animating() {
		tt.Advance(250 * time.Millisecond)
		settleFrames(tt)
	}

	// 2. Invalid GitHub URL marks field invalid and renders RoleAlert.
	if err := tt.Click("GitHub URL"); err != nil {
		t.Fatalf("focus GitHub URL input: %v", err)
	}
	tt.Type("not-a-github-url")
	settleFrames(tt)
	if err := tt.Click("Open"); err != nil {
		t.Fatalf("click Open: %v", err)
	}
	settleFrames(tt)
	ghInput, ok := tt.AccessNamed("GitHub URL")
	if !ok || !ghInput.Invalid {
		t.Fatalf("GitHub URL input: ok=%v invalid=%v, want invalid=true", ok, ghInput.Invalid)
	}
	if !hasAccessRole(tt, myui.RoleAlert) {
		t.Fatalf("expected RoleAlert for invalid GitHub URL")
	}
}

func TestA11yFormAndLiveStatusCopyAnnouncements(t *testing.T) {
	for _, tc := range []struct {
		lang       Lang
		wantCopied string
	}{
		{lang: LangZH, wantCopied: "已复制"},
		{lang: LangEN, wantCopied: "Copied"},
	} {
		t.Run(tc.wantCopied, func(t *testing.T) {
			cp := stringsFor(tc.lang)
			tt := newUITester(t, func() {
				myui.Row().Style(s.Gap(8)).Children(func() {
					copyIconBtn(
						func() string { return cp.CopyCommand },
						func() string { return cp.Copied },
						func() string { return "echo hello" },
					)
					_, trigger := newCopyFeedback(func() string { return cp.Copied })
					myui.Button("CopyTranscript").OnClick(func() { trigger("assistant reply") })
				})
			}, 360, 120)
			defer tt.Close()
			tt.UseScreenReader()
			settleFrames(tt)
			_ = tt.Announcements()

			if err := tt.Click(cp.CopyCommand); err != nil {
				t.Fatalf("click copyIconBtn: %v", err)
			}
			settleFrames(tt)
			if got := tt.Announcements(); !slices.Contains(got, tc.wantCopied) {
				t.Fatalf("copyIconBtn announcements=%v, want %q", got, tc.wantCopied)
			}

			if err := tt.Click("CopyTranscript"); err != nil {
				t.Fatalf("click CopyTranscript: %v", err)
			}
			settleFrames(tt)
			if got := tt.Announcements(); !slices.Contains(got, tc.wantCopied) {
				t.Fatalf("newCopyFeedback announcements=%v, want %q", got, tc.wantCopied)
			}
		})
	}
}

func TestA11yFormAndLiveStatusComposerAndImageViewer(t *testing.T) {
	// 1. Composer offline banner, approval dock, interrupted turn dock, and permission pending dock
	// expose RoleStatus / RoleAlert without stealing focus.
	mc := client.NewMockClient(client.MockOptions{})
	a := NewApp(mc, Options{Lang: LangEN})
	a.hosts.Set([]client.Host{{ID: "h1", Name: "Local", ConnState: client.ConnOffline}})
	a.activeHost.Set("h1")
	key := client.SessionKey{HostID: "h1", SessionID: "s1"}
	a.activeKey.Set(key)
	a.activeSess.Set(client.Session{HostID: "h1", ID: "s1", ActiveTurnID: "t1"})
	a.rows.Set([]*transcriptRow{
		{
			id:   "ap1",
			kind: client.ItemApproval,
			approval: &client.Approval{
				ID:            "ap1",
				Command:       "rm -rf /tmp/demo",
				Risk:          client.RiskHigh,
				Decision:      client.ApprovalPending,
				WorkspaceName: "Shoal",
				HostName:      "Local",
			},
		},
		{
			id:   "int1",
			kind: client.ItemStatusNotice,
			notice: myui.NewSignal(client.StatusNotice{
				Interrupted: true,
				Title:       "Interrupted",
			}),
		},
	})
	a.compose.setPendingPermission(key, client.PermAuto)

	tt := newUITester(t, func() {
		a.ctx = myui.Current()
		myui.Column().Style(s.Width(640), s.Gap(8)).Children(func() {
			myui.Button("KeepFocusHere")
			myui.Show(func() bool { return a.chatTargetHost().ConnState != client.ConnConnected }, func() {
				liveStatus(myui.Text(func() string { return a.str().OfflineComposerTip }))
			})
			a.approvalDock()
			a.interruptedTurnDock()
			a.permissionPendingDock()
		})
	}, 680, 640)
	defer tt.Close()
	tt.UseScreenReader()
	settleFrames(tt)

	if err := tt.Focus("KeepFocusHere"); err != nil {
		t.Fatalf("focus KeepFocusHere: %v", err)
	}
	settleFrames(tt)
	if !tt.Focused("KeepFocusHere") {
		t.Fatal("expected focus to remain on KeepFocusHere")
	}
	if !hasAccessRole(tt, myui.RoleStatus) {
		t.Fatal("expected RoleStatus for offline banner / permission pending dock")
	}
	if !hasAccessRole(tt, myui.RoleAlert) {
		t.Fatal("expected RoleAlert for approval / interrupted turn docks")
	}

	// 2. Image viewer announces navigation and coalesces rapid zoom changes.
	img1, err := myui.DecodeImage(solidPNGBytes(t, 120, 80, viewerRed))
	if err != nil {
		t.Fatalf("decode img1: %v", err)
	}
	img2, err := myui.DecodeImage(solidPNGBytes(t, 120, 80, viewerBlue))
	if err != nil {
		t.Fatalf("decode img2: %v", err)
	}
	open := myui.NewSignal(true)
	items := func() []viewerItem {
		return []viewerItem{
			{key: "img1", name: "first.png", load: func() (myui.ImageSource, error) { return img1, nil }},
			{key: "img2", name: "second.png", load: func() (myui.ImageSource, error) { return img2, nil }},
		}
	}

	aImg := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN})
	ttImg := newUITester(t, func() {
		aImg.ctx = myui.Current()
		panel := myui.Column().Style(s.Width(640), s.Height(480))
		panel.Children(func() {
			aImg.viewerBody(panel, items, func() string { return "img1" }, open, LangEN)
		})
	}, 680, 520)
	defer ttImg.Close()
	ttImg.UseScreenReader()
	waitForUI(t, ttImg, time.Second, "first image dims", func() bool {
		return ttImg.HasText("120 × 80")
	})
	_ = ttImg.Announcements()

	// Navigate to next image -> immediate announcement.
	if err := ttImg.Click("Next"); err != nil {
		t.Fatalf("click Next: %v", err)
	}
	settleFrames(ttImg)
	if got := ttImg.Announcements(); !slices.Contains(got, "Image 2 of 2: second.png") {
		t.Fatalf("navigation announcements=%v, want Image 2 of 2: second.png", got)
	}

	// Wait for second image to load, then click Zoom in twice rapidly -> single coalesced announcement.
	waitForUI(t, ttImg, time.Second, "second image dims", func() bool {
		return ttImg.HasText("second.png") && ttImg.HasText("120 × 80")
	})
	_ = ttImg.Announcements()
	if err := ttImg.Click("Zoom in"); err != nil {
		t.Fatalf("click Zoom in #1: %v", err)
	}
	if err := ttImg.Click("Zoom in"); err != nil {
		t.Fatalf("click Zoom in #2: %v", err)
	}
	settleFrames(ttImg)
	if got := ttImg.Announcements(); len(got) != 0 {
		t.Fatalf("expected zoom announcement to be debounced, got %v", got)
	}
	ttImg.Advance(250 * time.Millisecond)
	settleFrames(ttImg)
	got := ttImg.Announcements()
	if len(got) != 1 || !strings.HasPrefix(got[0], "Zoom ") {
		t.Fatalf("expected 1 coalesced Zoom announcement, got %v", got)
	}
}

func TestA11yFormAndLiveStatusAsyncContainers(t *testing.T) {
	// Verify location, project_picker, and panel_files loading/conflict/readonly containers
	// expose RoleStatus, RoleAlert, and Busy cleanly.
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN})
	p := &workspacePanel{
		App:         a,
		panelTarget: panelTarget{lang: LangEN},
	}
	tab := &openFileTab{
		path:           "README.md",
		loading:        myui.NewSignal(false),
		saving:         myui.NewSignal(true),
		errMsg:         myui.NewSignal(""),
		readOnly:       myui.NewSignal(true),
		readOnlyReason: myui.NewSignal("encoding"),
		diskConflict:   myui.NewSignal(true),
		viewGen:        myui.NewSignal(uint64(0)),
		position:       myui.NewSignal(editor.Pos{}),
	}
	active := myui.NewSignal(0)

	tt := newUITester(t, func() {
		a.ctx = myui.Current()
		height := myui.NewAnimated(196, myui.Animation{Duration: 140 * time.Millisecond, Ease: myui.EaseOut})
		myui.Column().Style(s.Width(640), s.Gap(8)).Children(func() {
			branchEmptyMessage("No matching branches", "")
			projectPickerRows(nil, active, "Loading projects…", "", LangEN, nil, func(projectChoice, bool) {}, height, true)
			p.renderFileConflictBanner(tab, false, func(*openFileTab, bool, func()) {}, func(*openFileTab, editor.Pos) {})
			p.renderFileReadOnlyBanner(tab)
		})
	}, 680, 640)
	defer tt.Close()
	settleFrames(tt)

	if !hasAccessRole(tt, myui.RoleStatus) {
		t.Fatal("expected RoleStatus for branch empty, project picker loading, and read-only banner")
	}
	if !hasAccessRole(tt, myui.RoleAlert) {
		t.Fatal("expected RoleAlert for file disk conflict banner")
	}
	if reloadBtn, ok := tt.AccessByRole(myui.RoleButton, "Reload"); !ok || !reloadBtn.Busy {
		t.Fatalf("Reload button while saving: ok=%v busy=%v, want busy=true", ok, reloadBtn.Busy)
	}
}
