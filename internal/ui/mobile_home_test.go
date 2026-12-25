package ui

import (
	"fmt"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	myui "github.com/egoist/mygo/ui"
)

func TestMobileHomeHeaderFourActionsSingleLine(t *testing.T) {
	for _, lang := range []Lang{LangEN, LangZH} {
		t.Run(fmt.Sprintf("lang_%d", lang), func(t *testing.T) {
			mc := client.NewMockClient(client.MockOptions{})
			app := NewApp(mc, Options{Lang: lang, Theme: ThemeLight})
			tt := newUITester(t, app.View, 390, 844)
			defer tt.Close()
			tt.SetInsets(59, 0, 34, 0)
			settleFrames(tt)

			titleRect, ok := tt.Find("Shoal")
			if !ok {
				t.Fatalf("missing Shoal title in %v", tt.Texts())
			}
			if titleRect.X < 0 || titleRect.H > 28 {
				t.Fatalf("Shoal title clipped or wrapped: %+v", titleRect)
			}

			cp := stringsFor(lang)
			labels := []string{cp.Search, sideSidebarViewOptions[lang], cp.NewSession, cp.Settings}
			prevRight := titleRect.X + titleRect.W
			for _, label := range labels {
				r, ok := tt.Find(label)
				if !ok {
					t.Fatalf("missing mobile header button %q in %v", label, tt.Texts())
				}
				if r.X < prevRight-1 || r.X+r.W > 390 {
					t.Fatalf("header button %q overlaps or exceeds 390px viewport: rect=%+v prevRight=%.1f", label, r, prevRight)
				}
				if math.Abs(float64(r.Center().Y-titleRect.Center().Y)) > 8 {
					t.Fatalf("header button %q not aligned on single row with title: btn=%+v title=%+v", label, r, titleRect)
				}
				prevRight = r.X + r.W
			}
		})
	}
}

func TestMobileHomeSearchSheetOpensAndNavigates(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	app := NewApp(mc, Options{Lang: LangEN, Theme: ThemeLight})
	tt := newUITester(t, app.View, 390, 844)
	defer tt.Close()
	tt.SetInsets(59, 0, 34, 0)
	settleFrames(tt)

	if err := tt.Click("Search"); err != nil {
		t.Fatalf("click mobile search button: %v", err)
	}
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)

	if !app.paletteOpen.Peek() || app.paletteMode.Peek() != 0 {
		t.Fatalf("expected search palette open in search mode, got open=%v mode=%d", app.paletteOpen.Peek(), app.paletteMode.Peek())
	}
	if !tt.Focused("Command palette search") {
		t.Fatalf("expected mobile search input to auto-focus on open")
	}

	// Verify sessions, projects, and commands scopes are present
	for _, want := range []string{"Sessions", "Projects", "Actions"} {
		if !tt.HasText(want) {
			t.Fatalf("expected search palette scope %q in %v", want, tt.Texts())
		}
	}

	// Pick a session from the mock client and filter to it
	var target client.Session
	for _, h := range app.hosts.Peek() {
		for _, sess := range app.sessionsByH.Peek()[h.ID] {
			if sess.ParentSessionID == "" && sess.Title != "" {
				target = sess
				break
			}
		}
		if target.ID != "" {
			break
		}
	}
	if target.ID == "" {
		t.Fatal("expected at least one mock session")
	}

	app.paletteQuery.Set(target.Title)
	tt.Advance(searchDebounceDelay + 50*time.Millisecond)
	settleFrames(tt)

	if err := tt.Click(target.Title); err != nil {
		t.Fatalf("click search result %q: %v (texts=%v)", target.Title, err, tt.Texts())
	}
	wantPath := fmt.Sprintf("/session/%s/%s", target.HostID, target.ID)
	waitForUI(t, tt, 2*time.Second, "mobile router navigated to selected session", func() bool {
		return !app.paletteOpen.Peek() && app.router.Path() == wantPath
	})
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)

	if app.paletteOpen.Peek() {
		t.Fatal("expected search sheet to close after selecting session")
	}
	if app.router.Path() != wantPath {
		t.Fatalf("expected mobile router path %q, got %q", wantPath, app.router.Path())
	}
}

func TestMobileHomeViewOptionsSheetControls(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	app := NewApp(mc, Options{Lang: LangEN, Theme: ThemeLight})
	tt := newUITester(t, app.View, 390, 844)
	defer tt.Close()
	tt.SetInsets(59, 0, 34, 0)
	settleFrames(tt)

	// Open View Options sheet
	if err := tt.Click(sideSidebarViewOptions[LangEN]); err != nil {
		t.Fatalf("click view options button: %v", err)
	}
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)

	if !app.mobileViewOptions.Peek() {
		t.Fatal("expected mobileViewOptions sheet to open")
	}

	// Verify touch target height (>= 44 DIP) for sheet option rows
	for _, label := range []string{sideActivity[LangEN], sideArchived[LangEN], sideAllProjects[LangEN], sideEmptyProjects[LangEN], sideMarkAllRead[LangEN]} {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing view options row %q in %v", label, tt.Texts())
		}
		if r.H < 44 {
			t.Fatalf("view options row %q height %.1f < 44 DIP", label, r.H)
		}
	}

	// DefaultSidebarPrefs starts with Recent=true, ShowArchived=true.
	if !app.sidebarPrefs.Peek().Recent {
		t.Fatal("expected default Activity mode (Recent) to start true")
	}

	// Toggle Activity mode off so Sort / Organize / Show archived / Empty projects become enabled
	if err := tt.Click(sideActivity[LangEN]); err != nil {
		t.Fatalf("toggle Activity off: %v", err)
	}
	settleFrames(tt)
	if app.sidebarPrefs.Peek().Recent {
		t.Fatal("expected Activity mode (Recent) to be false after tap")
	}

	// Toggle Show archived off then back on
	if err := tt.Click(sideArchived[LangEN]); err != nil {
		t.Fatalf("toggle Show archived off: %v", err)
	}
	settleFrames(tt)
	if app.sidebarPrefs.Peek().ShowArchived {
		t.Fatal("expected ShowArchived to be false after tap")
	}
	if err := tt.Click(sideArchived[LangEN]); err != nil {
		t.Fatalf("toggle Show archived on: %v", err)
	}
	settleFrames(tt)
	if !app.sidebarPrefs.Peek().ShowArchived {
		t.Fatal("expected ShowArchived to be true after second tap")
	}

	// Toggle Empty projects
	if err := tt.Click(sideEmptyProjects[LangEN]); err != nil {
		t.Fatalf("toggle Empty projects: %v", err)
	}
	settleFrames(tt)
	if !app.sidebarPrefs.Peek().ShowEmpty {
		t.Fatal("expected ShowEmpty to be true")
	}

	// Drill down into Sort and select Title
	if err := tt.Click(sideSort[LangEN] + ": " + sideLastUpdated[LangEN]); err != nil {
		t.Fatalf("open Sort subpage: %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if err := tt.Click(sideTitle[LangEN]); err != nil {
		t.Fatalf("select Sort by Title: %v", err)
	}
	settleFrames(tt)
	if !app.sidebarPrefs.Peek().ByTitle {
		t.Fatal("expected ByTitle sort preference to be true")
	}
	if err := tt.Click("Back"); err != nil {
		t.Fatalf("return from Sort subpage: %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)

	// Drill down into Organize and select None
	orgLabel := sideOrganize[LangEN] + ": " + mobileSidebarOrganizeLabel(app.sidebarPrefs.Peek(), LangEN)
	if err := tt.Click(orgLabel); err != nil {
		t.Fatalf("open Organize subpage %q: %v (texts=%v)", orgLabel, err, tt.Texts())
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if err := tt.Click(sideNone[LangEN]); err != nil {
		t.Fatalf("select Organize None: %v", err)
	}
	settleFrames(tt)
	if !app.sidebarPrefs.Peek().SkipProject || !app.sidebarPrefs.Peek().HideDevice {
		t.Fatalf("expected SkipProject & HideDevice true, got %+v", app.sidebarPrefs.Peek())
	}
	if err := tt.Click("Back"); err != nil {
		t.Fatalf("return from Organize subpage: %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)

	// Drill down into Project filter and pick a workspace
	if err := tt.Click(sideAllProjects[LangEN]); err != nil {
		t.Fatalf("open Project filter subpage: %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	hosts := app.hosts.Peek()
	var pickHost client.Host
	var pickWS client.Workspace
	for _, h := range hosts {
		if wsList := app.workspacesByH.Peek()[h.ID]; len(wsList) > 0 {
			pickHost = h
			pickWS = wsList[0]
			break
		}
	}
	if pickWS.ID == "" {
		t.Fatal("expected at least one workspace in mock client")
	}
	if err := tt.Click(pickWS.Name + " · " + pickHost.Name); err != nil {
		t.Fatalf("select project filter: %v", err)
	}
	settleFrames(tt)
	gotFilter := app.sidebarPrefs.Peek()
	if !gotFilter.ShowFilter || gotFilter.Filter != (client.SidebarGroupKey{Host: pickHost.ID, Workspace: pickWS.ID}) {
		t.Fatalf("expected project filter %s/%s, got show=%v filter=%+v", pickHost.ID, pickWS.ID, gotFilter.ShowFilter, gotFilter.Filter)
	}
	if err := tt.Click("Back"); err != nil {
		t.Fatalf("return from Project filter subpage: %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)

	// Mark all as read closes the sheet
	if err := tt.Click(sideMarkAllRead[LangEN]); err != nil {
		t.Fatalf("click Mark all as read: %v", err)
	}
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	if app.mobileViewOptions.Peek() {
		t.Fatal("expected mobileViewOptions sheet to close after Mark all as read")
	}
}

func TestMobileSettingsIncludesActivitySection(t *testing.T) {
	for _, lang := range []Lang{LangEN, LangZH} {
		t.Run(fmt.Sprintf("lang_%d", lang), func(t *testing.T) {
			mc := client.NewMockClient(client.MockOptions{})
			app := NewApp(mc, Options{Lang: lang, Theme: ThemeLight})
			tt := newUITester(t, app.View, 390, 844)
			defer tt.Close()
			tt.SetInsets(59, 0, 34, 0)
			settleFrames(tt)

			if err := tt.Click(stringsFor(lang).Settings); err != nil {
				t.Fatalf("open mobile settings: %v", err)
			}
			tt.Advance(400 * time.Millisecond)
			settleFrames(tt)

			if !tt.HasText(sideActivity[lang]) {
				t.Fatalf("missing Activity row %q in mobile settings index: %v", sideActivity[lang], tt.Texts())
			}
			app.settingsSearch.Set(sideActivity[lang])
			tt.Advance(searchDebounceDelay + 50*time.Millisecond)
			settleFrames(tt)

			if err := tt.Click(sideActivity[lang]); err != nil {
				t.Fatalf("open Activity section in mobile settings: %v", err)
			}
			tt.Advance(400 * time.Millisecond)
			settleFrames(tt)

			for _, want := range []string{actViewLabel[lang], actWorkingLabel[lang], actArchiveLabel[lang]} {
				if !tt.HasText(want) {
					t.Fatalf("missing Activity settings text %q in mobile settings: %v", want, tt.Texts())
				}
			}
		})
	}
}

func TestMobileHomeEmptyStatesAndResetFilters(t *testing.T) {
	t.Run("zero_sessions_shows_new_session_cta", func(t *testing.T) {
		mc := client.NewMockClient(client.MockOptions{})
		app := NewApp(mc, Options{Lang: LangEN, Theme: ThemeLight})
		// Clear all sessions while keeping paired hosts & workspaces
		emptySess := make(map[string][]client.Session)
		for _, h := range app.hosts.Peek() {
			emptySess[h.ID] = nil
		}
		app.sessionsByH.Set(emptySess)

		tt := newUITester(t, app.View, 390, 844)
		defer tt.Close()
		tt.SetInsets(59, 0, 34, 0)
		settleFrames(tt)

		cp := stringsFor(LangEN)
		if !tt.HasText(cp.NoSessionsTitle) || !tt.HasText(cp.NoSessionsBody) {
			t.Fatalf("expected zero-session emptyMessage, got %v", tt.Texts())
		}
		// Click the quietActionPill "New session" CTA in the empty state
		if err := tt.Click(cp.NewSession); err != nil {
			t.Fatalf("click New session CTA: %v", err)
		}
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)
		if app.router.Path() != "/draft" {
			t.Fatalf("expected /draft after clicking New session CTA, got %q", app.router.Path())
		}
	})

	t.Run("project_filter_hides_all_sessions_and_reset_restores", func(t *testing.T) {
		mc := client.NewMockClient(client.MockOptions{})
		app := NewApp(mc, Options{Lang: LangEN, Theme: ThemeLight})
		hostID := app.hosts.Peek()[0].ID
		emptyWS := client.Workspace{ID: "ws-empty-filter", HostID: hostID, Name: "EmptyRepo", RootPath: "/tmp/empty"}
		wsMap := app.workspacesByH.Peek()
		wsMap[hostID] = append(slices.Clone(wsMap[hostID]), emptyWS)
		app.workspacesByH.Set(wsMap)

		prefs := app.sidebarPrefs.Peek()
		prefs.ShowFilter = true
		prefs.Filter = client.SidebarGroupKey{Host: hostID, Workspace: emptyWS.ID}
		prefs.ShowEmpty = true // even with ShowEmpty, 0 visible sessions shows actionable empty state
		app.setSidebarPrefs(prefs)

		tt := newUITester(t, app.View, 390, 844)
		defer tt.Close()
		tt.SetInsets(59, 0, 34, 0)
		settleFrames(tt)

		cp := stringsFor(LangEN)
		if !tt.HasText(cp.MobileFilteredEmptyTitle) || !tt.HasText(cp.ResetFilters) {
			t.Fatalf("expected filtered empty state with Reset filters button, got %v", tt.Texts())
		}
		if err := tt.Click(cp.ResetFilters); err != nil {
			t.Fatalf("click Reset filters: %v", err)
		}
		settleFrames(tt)

		if app.sidebarPrefs.Peek().ShowFilter {
			t.Fatal("expected ShowFilter to be cleared after Reset filters")
		}
		if tt.HasText(cp.MobileFilteredEmptyTitle) {
			t.Fatalf("expected sessions to be restored after Reset filters, still saw empty state: %v", tt.Texts())
		}
	})

	t.Run("archived_hidden_shows_reset_and_restores", func(t *testing.T) {
		mc := client.NewMockClient(client.MockOptions{})
		app := NewApp(mc, Options{Lang: LangEN, Theme: ThemeLight})

		// Archive all top-level sessions and keep ShowArchived=false, Recent=false
		var archived []client.SessionKey
		sessMap := make(map[string][]client.Session)
		for _, h := range app.hosts.Peek() {
			var idle []client.Session
			for _, sess := range app.sessionsByH.Peek()[h.ID] {
				if sess.ParentSessionID != "" {
					continue
				}
				sess.State = client.SessionIdle
				idle = append(idle, sess)
				archived = append(archived, sess.Key())
			}
			sessMap[h.ID] = idle
		}
		app.sessionsByH.Set(sessMap)
		prefs := app.sidebarPrefs.Peek()
		prefs.Recent = false
		prefs.ShowArchived = false
		prefs.Archived = archived
		app.setSidebarPrefs(prefs)

		tt := newUITester(t, app.View, 390, 844)
		defer tt.Close()
		tt.SetInsets(59, 0, 34, 0)
		settleFrames(tt)

		cp := stringsFor(LangEN)
		if !tt.HasText(cp.MobileFilteredEmptyTitle) || !tt.HasText(cp.ResetFilters) {
			t.Fatalf("expected archived-hidden empty state with Reset filters, got %v", tt.Texts())
		}
		if err := tt.Click(cp.ResetFilters); err != nil {
			t.Fatalf("click Reset filters for archived sessions: %v", err)
		}
		settleFrames(tt)

		after := app.sidebarPrefs.Peek()
		if !after.ShowArchived || !slices.Contains(after.OpenShelves, "archived") {
			t.Fatalf("expected ShowArchived=true and archived shelf open, got %+v", after)
		}
		if tt.HasText(cp.MobileFilteredEmptyTitle) {
			t.Fatalf("expected archived sessions to become visible after Reset filters, got %v", tt.Texts())
		}
	})

	t.Run("show_empty_project_renders_muted_hint", func(t *testing.T) {
		mc := client.NewMockClient(client.MockOptions{})
		app := NewApp(mc, Options{Lang: LangEN, Theme: ThemeLight})
		hostID := app.hosts.Peek()[0].ID
		emptyWS := client.Workspace{ID: "ws-empty-hint", HostID: hostID, Name: "FreshProject", RootPath: "/tmp/fresh"}
		wsMap := app.workspacesByH.Peek()
		wsMap[hostID] = append(slices.Clone(wsMap[hostID]), emptyWS)
		app.workspacesByH.Set(wsMap)

		prefs := app.sidebarPrefs.Peek()
		prefs.Recent = false
		prefs.SkipProject = false
		prefs.HideDevice = true
		prefs.ShowEmpty = true
		app.setSidebarPrefs(prefs)

		tt := newUITester(t, app.View, 390, 844)
		defer tt.Close()
		tt.SetInsets(59, 0, 34, 0)
		settleFrames(tt)

		if !tt.HasText("FreshProject") || !tt.HasText(stringsFor(LangEN).NoSessionsYetHint) {
			t.Fatalf("expected empty project heading with muted hint %q, got %v", stringsFor(LangEN).NoSessionsYetHint, tt.Texts())
		}
	})
}

func TestMobileHomeUntitledSessionFallback(t *testing.T) {
	for _, lang := range []Lang{LangEN, LangZH} {
		t.Run(fmt.Sprintf("lang_%d", lang), func(t *testing.T) {
			mc := client.NewMockClient(client.MockOptions{})
			app := NewApp(mc, Options{Lang: lang, Theme: ThemeLight})
			hostID := app.hosts.Peek()[0].ID
			wsID := app.workspacesByH.Peek()[hostID][0].ID
			now := time.Now()
			app.sessionsByH.Set(map[string][]client.Session{
				hostID: {
					{
						ID:          "sess-blank",
						HostID:      hostID,
						WorkspaceID: wsID,
						Title:       "",
						Provider:    client.ProviderCodex,
						State:       client.SessionIdle,
						UpdatedAt:   now,
					},
					{
						ID:          "sess-placeholder",
						HostID:      hostID,
						WorkspaceID: wsID,
						Title:       "New session",
						Provider:    client.ProviderClaude,
						State:       client.SessionIdle,
						UpdatedAt:   now.Add(-time.Minute),
					},
				},
			})

			tt := newUITester(t, app.View, 390, 844)
			defer tt.Close()
			tt.SetInsets(59, 0, 34, 0)
			settleFrames(tt)

			cp := stringsFor(lang)
			if !tt.HasText(cp.NewSessionDefaultTitle) {
				t.Fatalf("expected visible fallback title %q in %v", cp.NewSessionDefaultTitle, tt.Texts())
			}
			for _, prov := range []client.Provider{client.ProviderCodex, client.ProviderClaude} {
				wantLabel := fmt.Sprintf("%s · %s · %s", cp.NewSessionDefaultTitle, prov, sessionStatusText(cp, client.SessionIdle))
				if _, ok := tt.Find(wantLabel); !ok {
					t.Fatalf("missing accessible row label %q in %v", wantLabel, tt.Texts())
				}
			}
		})
	}
}

func TestMobileHomeVisualScreenshots(t *testing.T) {
	outDir := os.Getenv("SHOAL_MOBILE_SHOT_DIR")
	if outDir == "" {
		return
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	saveShot := func(name string, tt *myui.Tester) {
		t.Helper()
		f, err := os.Create(filepath.Join(outDir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Light mode: Mobile home with View Options sheet open + untitled fallback row
	mc := client.NewMockClient(client.MockOptions{})
	app := NewApp(mc, Options{Lang: LangEN, Theme: ThemeLight})
	hostID := app.hosts.Peek()[0].ID
	wsID := app.workspacesByH.Peek()[hostID][0].ID
	sessMap := app.sessionsByH.Peek()
	sessMap[hostID] = append([]client.Session{{
		ID:          "sess-untitled-shot",
		HostID:      hostID,
		WorkspaceID: wsID,
		Title:       "",
		Provider:    client.ProviderCodex,
		State:       client.SessionIdle,
		UpdatedAt:   time.Now().Add(-4 * time.Minute),
	}}, sessMap[hostID]...)
	app.sessionsByH.Set(sessMap)
	prefs := app.sidebarPrefs.Peek()
	prefs.Recent = true
	app.setSidebarPrefs(prefs)

	tt := newUITester(t, app.View, 390, 844)
	defer tt.Close()
	tt.SetInsets(44, 0, 24, 0)
	settleFrames(tt)
	saveShot("mobile_home_light.png", tt)

	if err := tt.Click(sideSidebarViewOptions[LangEN]); err != nil {
		t.Fatal(err)
	}
	tt.Advance(450 * time.Millisecond)
	settleFrames(tt)
	saveShot("mobile_home_view_options_light.png", tt)

	// 2. Dark mode: Mobile home with View Options sheet open
	appDark := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangEN, Theme: ThemeDark})
	ttDark := newUITester(t, appDark.View, 390, 844)
	defer ttDark.Close()
	ttDark.SetInsets(44, 0, 24, 0)
	settleFrames(ttDark)
	if err := ttDark.Click(sideSidebarViewOptions[LangEN]); err != nil {
		t.Fatal(err)
	}
	ttDark.Advance(450 * time.Millisecond)
	settleFrames(ttDark)
	saveShot("mobile_home_view_options_dark.png", ttDark)

	// 3. Light mode: Filtered empty state
	app.mobileViewOptions.Set(false)
	tt.Advance(400 * time.Millisecond)
	tt.ClickAt(myui.Point{X: 195, Y: 700})
	emptyWS := client.Workspace{ID: "ws-empty-shot", HostID: hostID, Name: "EmptyRepo", RootPath: "/tmp/empty"}
	wsMap := app.workspacesByH.Peek()
	wsMap[hostID] = append(slices.Clone(wsMap[hostID]), emptyWS)
	app.workspacesByH.Set(wsMap)
	prefs = app.sidebarPrefs.Peek()
	prefs.ShowFilter = true
	prefs.Filter = client.SidebarGroupKey{Host: hostID, Workspace: emptyWS.ID}
	app.setSidebarPrefs(prefs)
	settleFrames(tt)
	saveShot("mobile_home_empty_filtered_light.png", tt)
}
