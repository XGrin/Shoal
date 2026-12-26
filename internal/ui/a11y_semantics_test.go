package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
)

func hasAccessRole(tt *myui.Tester, role myui.AccessRole) bool {
	for _, n := range tt.AccessAll() {
		if n.Role == role {
			return true
		}
	}
	return false
}

func TestA11ySegmentedTabsAndRadios(t *testing.T) {
	activeTab := myui.NewSignal(0)
	activeRadio := myui.NewSignal(1)

	tt := newUITester(t, func() {
		myui.Column().Children(func() {
			segmentedTrack(false, func() {
				segmentedTab(func() string { return "Alpha" }, func() bool { return activeTab.Get() == 0 }, func() { activeTab.Set(0) })
				segmentedTab(func() string { return "Beta" }, func() bool { return activeTab.Get() == 1 }, func() { activeTab.Set(1) })
			})
			segmentedRadioTrack(false, func() {
				segmentedRadio(func() string { return "Fit" }, func() bool { return activeRadio.Get() == 0 }, func() { activeRadio.Set(0) })
				segmentedRadio(func() string { return "Actual" }, func() bool { return activeRadio.Get() == 1 }, func() { activeRadio.Set(1) })
			})
			myui.Dynamic(func() {
				tabIdx := activeTab.Get()
				segmentedTrack(true, func() {
					segmentedChoice("Choice A", tabIdx == 0, true, func() { activeTab.Set(0) })
					segmentedChoice("Choice B", tabIdx == 1, true, func() { activeTab.Set(1) })
				})
				radioIdx := activeRadio.Get()
				segmentedRadioTrack(false, func() {
					segmentedRadioChoice("Radio A", radioIdx == 0, false, func() { activeRadio.Set(0) })
					segmentedRadioChoice("Radio B", radioIdx == 1, false, func() { activeRadio.Set(1) })
				})
			})
		})
	}, 480, 320)
	defer tt.Close()
	settleFrames(tt)

	if !hasAccessRole(tt, myui.RoleTabList) {
		t.Fatalf("expected RoleTabList in accessibility tree")
	}
	if !hasAccessRole(tt, myui.RoleRadioGroup) {
		t.Fatalf("expected RoleRadioGroup in accessibility tree")
	}

	// Check reactive segmentedTab states
	alpha, ok := tt.AccessByRole(myui.RoleTab, "Alpha")
	if !ok || !alpha.Selected || alpha.Checked {
		t.Fatalf("Alpha tab: ok=%v selected=%v checked=%v, want selected=true checked=false", ok, alpha.Selected, alpha.Checked)
	}
	beta, ok := tt.AccessByRole(myui.RoleTab, "Beta")
	if !ok || beta.Selected || beta.Checked {
		t.Fatalf("Beta tab: ok=%v selected=%v checked=%v, want selected=false checked=false", ok, beta.Selected, beta.Checked)
	}

	// Switch tab via click and verify reactive Selected updates
	if err := tt.Click("Beta"); err != nil {
		t.Fatalf("click Beta: %v", err)
	}
	settleFrames(tt)
	alpha, _ = tt.AccessByRole(myui.RoleTab, "Alpha")
	beta, _ = tt.AccessByRole(myui.RoleTab, "Beta")
	if alpha.Selected || !beta.Selected {
		t.Fatalf("after clicking Beta: alpha.Selected=%v beta.Selected=%v", alpha.Selected, beta.Selected)
	}
	choiceB, ok := tt.AccessByRole(myui.RoleTab, "Choice B")
	if !ok || !choiceB.Selected || choiceB.Checked {
		t.Fatalf("Choice B: ok=%v selected=%v checked=%v", ok, choiceB.Selected, choiceB.Checked)
	}

	// Check reactive segmentedRadio states
	fit, ok := tt.AccessByRole(myui.RoleRadio, "Fit")
	if !ok || fit.Checked || fit.Selected {
		t.Fatalf("Fit radio: ok=%v checked=%v selected=%v, want checked=false selected=false", ok, fit.Checked, fit.Selected)
	}
	actual, ok := tt.AccessByRole(myui.RoleRadio, "Actual")
	if !ok || !actual.Checked || actual.Selected {
		t.Fatalf("Actual radio: ok=%v checked=%v selected=%v, want checked=true selected=false", ok, actual.Checked, actual.Selected)
	}
	if err := tt.Click("Fit"); err != nil {
		t.Fatalf("click Fit: %v", err)
	}
	settleFrames(tt)
	fit, _ = tt.AccessByRole(myui.RoleRadio, "Fit")
	actual, _ = tt.AccessByRole(myui.RoleRadio, "Actual")
	if !fit.Checked || actual.Checked {
		t.Fatalf("after clicking Fit: fit.Checked=%v actual.Checked=%v", fit.Checked, actual.Checked)
	}
	radioA, ok := tt.AccessByRole(myui.RoleRadio, "Radio A")
	if !ok || !radioA.Checked {
		t.Fatalf("Radio A: ok=%v checked=%v", ok, radioA.Checked)
	}
}

func TestA11yWorkspacePanelTabs(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN})
	st := newPanelSessionState(false)
	st.addOrFocus(&panelTab{id: "changes", kind: tabChanges, title: myui.NewSignal("Changes")})
	st.addOrFocus(&panelTab{id: "linked", kind: tabLinked, title: myui.NewSignal("Linked items")})
	st.activeTabID.Set("changes")
	p := &workspacePanel{
		App:         a,
		panelTarget: panelTarget{host: "local", parent: "p1", lang: LangEN},
		state:       st,
		wide:        myui.NewSignal(true),
		mounted:     true,
	}

	tt := newUITester(t, func() {
		myui.Column().Children(func() {
			p.tabStrip()
			myui.DynamicOn(st.activeTabID.Get, func(activeID string) {
				content := myui.Column()
				tab := st.findTabByID(activeID)
				if activeID != "" && tab != nil {
					content.Role(myui.RoleTabPanel).Label(func() string { return p.tabLabel(tab) })
				}
				content.Children(func() {
					myui.Text(activeID)
				})
			})
		})
	}, 600, 400)
	defer tt.Close()
	settleFrames(tt)

	if !hasAccessRole(tt, myui.RoleTabList) {
		t.Fatalf("expected RoleTabList in workspace panel tab strip")
	}
	changesTab, ok := tt.AccessByRole(myui.RoleTab, "Changes")
	if !ok || !changesTab.Selected {
		t.Fatalf("Changes tab: ok=%v selected=%v", ok, changesTab.Selected)
	}
	linkedTab, ok := tt.AccessByRole(myui.RoleTab, "Linked items")
	if !ok || linkedTab.Selected {
		t.Fatalf("Linked items tab: ok=%v selected=%v", ok, linkedTab.Selected)
	}
	if panel, ok := tt.AccessByRole(myui.RoleTabPanel, "Changes"); !ok {
		t.Fatalf("expected RoleTabPanel for active tab Changes, got %+v", panel)
	}

	if err := tt.Click("Linked items"); err != nil {
		t.Fatalf("click Linked items tab: %v", err)
	}
	settleFrames(tt)
	changesTab, _ = tt.AccessByRole(myui.RoleTab, "Changes")
	linkedTab, _ = tt.AccessByRole(myui.RoleTab, "Linked items")
	if changesTab.Selected || !linkedTab.Selected {
		t.Fatalf("after switching tab: changes.Selected=%v linked.Selected=%v", changesTab.Selected, linkedTab.Selected)
	}
	if _, ok := tt.AccessByRole(myui.RoleTabPanel, "Linked items"); !ok {
		t.Fatalf("expected RoleTabPanel for Linked items after switch")
	}
}

func TestA11yHeadings(t *testing.T) {
	tt := newUITester(t, func() {
		myui.Column().Children(func() {
			settingsTitle("Appearance")
			settingsSectionHeading(func() string { return "Zoom & Text" })
			panelHeading("Open")
			dialogTitle("Rename host")
		})
	}, 400, 300)
	defer tt.Close()
	settleFrames(tt)

	for _, want := range []struct {
		name  string
		level int
	}{
		{"Appearance", 1},
		{"Zoom & Text", 2},
		{"Open", 2},
		{"Rename host", 2},
	} {
		info, ok := tt.AccessByRole(myui.RoleHeading, want.name)
		if !ok {
			t.Fatalf("missing RoleHeading %q", want.name)
		}
		if info.Level != want.level {
			t.Errorf("heading %q Level = %d, want %d", want.name, info.Level, want.level)
		}
	}
}

func TestA11yReasoningEffortSlider(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN})
	effortSig := myui.NewSignal(1.0)
	levelsSig := myui.NewMemo(func() string { return "low,medium,high,max" })
	effortIdx := myui.NewMemo(func() int {
		return effortIndexForLevels(effortSig.Get(), strings.Split(levelsSig.Get(), ","))
	})

	tt := newUITester(t, func() {
		a.reasoningEffortSection(effortSig, effortIdx, levelsSig)
	}, 360, 160)
	defer tt.Close()
	settleFrames(tt)

	slider, ok := tt.AccessByRole(myui.RoleSlider, "Reasoning effort slider")
	if !ok {
		t.Fatalf("missing RoleSlider Reasoning effort slider")
	}
	if slider.Min != 0 || slider.Max != 3 || slider.Now != 1 || slider.Value != "Medium" {
		t.Fatalf("initial slider = {Min:%v Max:%v Now:%v Value:%q}, want {0 3 1 Medium}", slider.Min, slider.Max, slider.Now, slider.Value)
	}

	effortSig.Set(3.0)
	settleFrames(tt)
	slider, _ = tt.AccessByRole(myui.RoleSlider, "Reasoning effort slider")
	if slider.Now != 3 || slider.Value != "Max" {
		t.Fatalf("updated slider = {Now:%v Value:%q}, want {3 Max}", slider.Now, slider.Value)
	}
}

func TestA11yCollapsibleDisclosures(t *testing.T) {
	t.Run("sidebarHeading_and_githubSectionHeader", func(t *testing.T) {
		shelfOpen := myui.NewSignal(false)
		tt := newUITester(t, func() {
			myui.Column().Children(func() {
				sidebarHeading("Archived", 2, shelfOpen.Get, func() { shelfOpen.Set(!shelfOpen.Peek()) })
				githubSection("Checks", false, func() { myui.Text("All passed") })
			})
		}, 360, 260)
		defer tt.Close()
		settleFrames(tt)

		for _, label := range []string{"Archived", "Checks"} {
			btn, ok := tt.AccessByRole(myui.RoleButton, label)
			if !ok || btn.Expanded {
				t.Fatalf("%s initially: ok=%v expanded=%v, want false", label, ok, btn.Expanded)
			}
			if err := tt.Click(label); err != nil {
				t.Fatalf("click %s: %v", label, err)
			}
			settleFrames(tt)
			btn, ok = tt.AccessByRole(myui.RoleButton, label)
			if !ok || !btn.Expanded {
				t.Fatalf("%s after click: ok=%v expanded=%v, want true", label, ok, btn.Expanded)
			}
		}
	})

	t.Run("settings_cleanup_advanced", func(t *testing.T) {
		a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN})
		a.visitSettings(settingsSecWorktrees)
		tt := newUITester(t, a.View, 1100, 1400)
		defer tt.Close()
		waitForUI(t, tt, 3*time.Second, "Advanced disclosure visible", func() bool {
			info, ok := tt.AccessByRole(myui.RoleButton, cleanupAdvanced[LangEN])
			return ok && !info.Offscreen && info.Bounds.W > 0
		})
		btn, _ := tt.AccessByRole(myui.RoleButton, cleanupAdvanced[LangEN])
		if btn.Expanded {
			t.Fatalf("Advanced disclosure initially expanded, want false")
		}
		if err := tt.Click(cleanupAdvanced[LangEN]); err != nil {
			t.Fatalf("click Advanced: %v", err)
		}
		settleFrames(tt)
		btn, _ = tt.AccessByRole(myui.RoleButton, cleanupAdvanced[LangEN])
		if !btn.Expanded {
			t.Fatalf("Advanced disclosure after click: expanded=%v, want true", btn.Expanded)
		}
	})

	t.Run("panel_chat_sideList_and_sideGroup", func(t *testing.T) {
		a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN})
		p := &workspacePanel{
			App:         a,
			panelTarget: panelTarget{host: "local", parent: "p1", lang: LangEN},
			state:       newPanelSessionState(false),
		}
		p.state.sideExpanded.Set(true)
		p.state.sideChats.Set([]client.Session{{ID: "sc-1", HostID: "local", ParentSessionID: "p1", Title: "Side 1"}})

		tt := newUITester(t, p.sideList, 360, 320)
		defer tt.Close()
		settleFrames(tt)

		groupBtn, ok := tt.AccessByRole(myui.RoleButton, "Side chat group")
		if !ok || !groupBtn.Expanded {
			t.Fatalf("Side chat group initially: ok=%v expanded=%v, want true", ok, groupBtn.Expanded)
		}
		if err := tt.Click("Side chat group"); err != nil {
			t.Fatalf("click Side chat group: %v", err)
		}
		settleFrames(tt)
		groupBtn, _ = tt.AccessByRole(myui.RoleButton, "Side chat group")
		if groupBtn.Expanded {
			t.Fatalf("Side chat group after click: expanded=%v, want false", groupBtn.Expanded)
		}
	})
}

func TestA11yModalDialogLabels(t *testing.T) {
	t.Run("palette_dialog", func(t *testing.T) {
		a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN})
		a.paletteMode.Set(0)
		a.paletteOpen.Set(true)
		tt := newUITester(t, a.paletteOverlay, 1100, 800)
		defer tt.Close()
		settleFrames(tt)
		if info, ok := tt.AccessByRole(myui.RoleDialog, "Command palette"); !ok || info.Name == "" {
			t.Fatalf("expected Command palette RoleDialog, got ok=%v info=%+v", ok, info)
		}
	})

	t.Run("settings_host_dialogs", func(t *testing.T) {
		a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN})
		a.remoteAddFormOpen.Set(true)
		tt := newUITester(t, a.hostDialogs, 1100, 800)
		defer tt.Close()
		settleFrames(tt)
		want := a.strPeek().AddRemoteHost
		if info, ok := tt.AccessByRole(myui.RoleDialog, want); !ok || info.Name != want {
			t.Fatalf("AddRemoteHost dialog: ok=%v name=%q want=%q", ok, info.Name, want)
		}
		if h, ok := tt.AccessByRole(myui.RoleHeading, want); !ok || h.Level != 2 {
			t.Fatalf("AddRemoteHost dialog heading: ok=%v level=%d", ok, h.Level)
		}
	})

	t.Run("image_viewer_dialog", func(t *testing.T) {
		a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN})
		open := myui.NewSignal(true)
		items := []viewerItem{{
			key:  "1",
			name: "photo.png",
			load: func() (myui.ImageSource, error) { return nil, nil },
		}}
		tt := newUITester(t, func() {
			a.imageViewer(open, func() []viewerItem { return items }, func() string { return "1" })
		}, 1100, 800)
		defer tt.Close()
		settleFrames(tt)
		if info, ok := tt.AccessByRole(myui.RoleDialog, "Image viewer"); !ok || info.Name == "" {
			t.Fatalf("Image viewer dialog: ok=%v info=%+v", ok, info)
		}
		if h, ok := tt.AccessByRole(myui.RoleHeading, "photo.png"); !ok || h.Level != 2 {
			t.Fatalf("Image viewer heading: ok=%v level=%d", ok, h.Level)
		}
		// Verify Fit / Actual size radio controls inside image viewer
		if !hasAccessRole(tt, myui.RoleRadioGroup) {
			t.Fatalf("expected RoleRadioGroup for zoom mode in image viewer")
		}
		fit, ok := tt.AccessByRole(myui.RoleRadio, "Fit")
		if !ok || !fit.Checked {
			t.Fatalf("Fit radio: ok=%v checked=%v, want true", ok, fit.Checked)
		}
	})

	t.Run("attachment_dialog", func(t *testing.T) {
		a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN})
		att := protocol.Attachment{Name: "notes.txt", MIME: "text/plain", Data: []byte("hello world")}
		tt := newUITester(t, func() {
			a.messageAttachment(client.SessionKey{HostID: "local", SessionID: "s1"}, "t1", 0, "notes.txt", &att, LangEN, nil)
		}, 1100, 800)
		defer tt.Close()
		settleFrames(tt)
		if err := tt.Click("notes.txt"); err != nil {
			t.Fatalf("click attachment chip: %v", err)
		}
		settleFrames(tt)
		if info, ok := tt.AccessByRole(myui.RoleDialog, "notes.txt"); !ok || info.Name != "notes.txt" {
			t.Fatalf("attachment dialog: ok=%v info=%+v", ok, info)
		}
		if h, ok := tt.AccessByRole(myui.RoleHeading, "notes.txt"); !ok || h.Level != 2 {
			t.Fatalf("attachment dialog heading: ok=%v level=%d", ok, h.Level)
		}
	})

	t.Run("web_link_dialog", func(t *testing.T) {
		a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN})
		a.pendingWebLink.Set(webLinkConfirm{URL: "https://example.com", Host: "example.com"})
		tt := newUITester(t, a.webLinkDialog, 1100, 800)
		defer tt.Close()
		settleFrames(tt)
		want := webLinkDialogTitle[LangEN]
		if info, ok := tt.AccessByRole(myui.RoleDialog, want); !ok || info.Name != want {
			t.Fatalf("webLinkDialog: ok=%v name=%q want=%q", ok, info.Name, want)
		}
		if h, ok := tt.AccessByRole(myui.RoleHeading, want); !ok || h.Level != 2 {
			t.Fatalf("webLinkDialog heading: ok=%v level=%d", ok, h.Level)
		}
	})

	t.Run("project_icon_dialog", func(t *testing.T) {
		a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN})
		a.iconPickingProject.Set(projectIconTarget{HostID: "local", WorkspaceID: "ws-1", Name: "Shoal"})
		tt := newUITester(t, a.projectIconDialog, 1100, 800)
		defer tt.Close()
		settleFrames(tt)
		want := projIconDialogTitle[LangEN]
		if info, ok := tt.AccessByRole(myui.RoleDialog, want); !ok || info.Name != want {
			t.Fatalf("projectIconDialog: ok=%v name=%q want=%q", ok, info.Name, want)
		}
		if h, ok := tt.AccessByRole(myui.RoleHeading, want); !ok || h.Level != 2 {
			t.Fatalf("projectIconDialog heading: ok=%v level=%d", ok, h.Level)
		}
	})
}

func TestA11yChatImagesRoleButtonAndFallback(t *testing.T) {
	ws := t.TempDir()
	okPNG := solidPNGBytes(t, 32, 24, viewerRed)
	if err := os.WriteFile(filepath.Join(ws, "ok.png"), okPNG, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "bad.png"), []byte("not-an-image"), 0o600); err != nil {
		t.Fatal(err)
	}

	key := client.SessionKey{HostID: "local", SessionID: "s-a11y-img"}
	now := time.Now()
	tc := &staticImageTestClient{
		Client: client.NewMockClient(client.MockOptions{}),
		hosts:  []client.Host{{ID: "local", Name: "This Mac", Kind: client.HostLocal, ConnState: client.ConnConnected}},
		workspaces: map[string][]client.Workspace{
			"local": {{ID: "ws-local", HostID: "local", Name: "Repo", RootPath: ws}},
		},
		sessions: map[string][]client.Session{
			"local": {{ID: "s-a11y-img", HostID: "local", WorkspaceID: "ws-local", Title: "Image A11y", CWD: ws, State: client.SessionIdle, Provider: client.ProviderCodex, UpdatedAt: now}},
		},
		items: map[client.SessionKey][]client.Item{
			key: {{ID: "m1", Kind: client.ItemAssistantMessage, Markdown: "![](ok.png)\n\n![](bad.png)"}},
		},
	}

	a := NewApp(tc, Options{Lang: LangEN})
	a.selectSession(key, false)
	tt := newUITester(t, a.View, 1200, 800)
	defer tt.Close()
	settleFrames(tt)

	// Loaded clickable image with empty ref.alt exposes RoleButton with localized fallback "Image"
	waitForUI(t, tt, 3*time.Second, "loaded image RoleButton with fallback name", func() bool {
		info, ok := tt.AccessByRole(myui.RoleButton, "Image")
		return ok && info.Bounds.W > 0
	})

	// Failed clickable image with empty ref.alt exposes RoleButton with non-empty localized name
	waitForUI(t, tt, 3*time.Second, "failed image RoleButton with fallback name", func() bool {
		for _, n := range tt.AccessAll() {
			if n.Role == myui.RoleButton && strings.HasPrefix(n.Name, "Image，") {
				return true
			}
		}
		return false
	})
}
