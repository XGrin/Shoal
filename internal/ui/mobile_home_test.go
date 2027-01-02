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
	"github.com/XGrin/Shoal/internal/protocol"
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

	// Drill down into Organize and verify flat project grouping before selecting None
	wantOrgLabel := sideOrganize[LangEN] + ": " + sideByProject[LangEN]
	orgLabel := sideOrganize[LangEN] + ": " + mobileSidebarOrganizeLabel(app.sidebarPrefs.Peek(), LangEN)
	if orgLabel != wantOrgLabel {
		t.Fatalf("default organize label = %q, want %q", orgLabel, wantOrgLabel)
	}
	if err := tt.Click(orgLabel); err != nil {
		t.Fatalf("open Organize subpage %q: %v (texts=%v)", orgLabel, err, tt.Texts())
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	projRect, okProj := tt.Find(sideByProject[LangEN])
	noneRect, okNone := tt.Find(sideNone[LangEN])
	if !okProj || !okNone || projRect.Y >= noneRect.Y {
		t.Fatalf("expected By project above None in mobile Organize subpage: proj=%v(%v) none=%v(%v)", projRect, okProj, noneRect, okNone)
	}
	if err := tt.Click(sideNone[LangEN]); err != nil {
		t.Fatalf("select Organize None: %v", err)
	}
	settleFrames(tt)
	if !app.sidebarPrefs.Peek().SkipProject {
		t.Fatalf("expected SkipProject true, got %+v", app.sidebarPrefs.Peek())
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

	t.Run("flat_project_grouped_renders_project_cards_and_empty_project", func(t *testing.T) {
		mc := client.NewMockClient(client.MockOptions{})
		app := NewApp(mc, Options{Lang: LangEN, Theme: ThemeLight})
		hostID := app.hosts.Peek()[0].ID
		emptyWS := client.Workspace{ID: "ws-empty-dev", HostID: hostID, Name: "DeviceEmptyProj", RootPath: "/tmp/dev-empty"}
		wsMap := app.workspacesByH.Peek()
		wsMap[hostID] = append(slices.Clone(wsMap[hostID]), emptyWS)
		app.workspacesByH.Set(wsMap)

		prefs := app.sidebarPrefs.Peek()
		prefs.Recent = false
		prefs.SkipProject = false
		prefs.ShowEmpty = true
		app.setSidebarPrefs(prefs)

		tt := newUITester(t, app.View, 390, 844)
		defer tt.Close()
		tt.SetInsets(59, 0, 34, 0)
		settleFrames(tt)

		infraRect, okInfra := tt.Find("infra-tools")
		emptyRect, okEmpty := tt.Find("DeviceEmptyProj")
		edgeRect, okEdge := tt.Find("edge-gateway")
		if !okInfra || !okEmpty || !okEdge {
			t.Fatalf("missing flat project cards: infra=%v empty=%v edge=%v texts=%v", okInfra, okEmpty, okEdge, tt.Texts())
		}
		if !(infraRect.Y < emptyRect.Y && emptyRect.Y < edgeRect.Y) {
			t.Fatalf("expected project order infra-tools < DeviceEmptyProj < edge-gateway, got Y=%.1f, %.1f, %.1f", infraRect.Y, emptyRect.Y, edgeRect.Y)
		}
		if !tt.HasText(stringsFor(LangEN).NoSessionsYetHint) {
			t.Fatalf("expected empty project card with muted hint, got %v", tt.Texts())
		}
		// Multi-host device scope bar appears above the list with a picker trigger defaulting to All devices.
		if !tt.HasText(sideDeviceScope[LangEN]) || !tt.HasText(sideAllDevices[LangEN]) {
			t.Fatalf("expected multi-host device switcher trigger, got %v", tt.Texts())
		}
		// Tapping the device switcher opens the adaptive sheet; picking homelab-nas filters to remote projects,
		// and picking All devices restores all hosts.
		if err := tt.Click(sideDeviceScope[LangEN]); err != nil {
			t.Fatalf("open mobile device picker sheet: %v", err)
		}
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)
		if err := tt.Click("homelab-nas"); err != nil {
			t.Fatalf("select homelab-nas device scope: %v", err)
		}
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)
		if tt.HasText("infra-tools") || !tt.HasText("edge-gateway") {
			t.Fatalf("expected only homelab-nas projects when scoped, got %v", tt.Texts())
		}
		if err := tt.Click(sideDeviceScope[LangEN]); err != nil {
			t.Fatalf("re-open mobile device picker sheet: %v", err)
		}
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)
		if err := tt.Click(sideAllDevices[LangEN]); err != nil {
			t.Fatalf("restore All devices scope: %v", err)
		}
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)
		if !tt.HasText("infra-tools") || !tt.HasText("edge-gateway") {
			t.Fatalf("expected all hosts restored under All devices, got %v", tt.Texts())
		}

		// Sessions inside project cards must not repeat "project @ device" or "project · device".
		for _, redundant := range []string{"Shoal @ macOS", "infra-tools @ macOS", "edge-gateway @ homelab-nas", "Shoal · macOS"} {
			if tt.HasText(redundant) {
				t.Fatalf("expected compact card rows without redundant %q, got %v", redundant, tt.Texts())
			}
		}

		// Folding a project card hides its sessions and reveals its summary on the header.
		if err := tt.Click("infra-tools"); err != nil {
			t.Fatalf("fold infra-tools card: %v", err)
		}
		settleFrames(tt)
		if tt.HasText("1000 条长会话虚拟化样本") {
			t.Fatalf("folded infra-tools card still shows its session: %v", tt.Texts())
		}
		if !tt.HasText("1 unread") {
			t.Fatalf("folded infra-tools card missing unread summary: %v", tt.Texts())
		}

		// Tapping '+' on a folded project card unfolds it and navigates to /draft for that project.
		addInfraLabel := stringsFor(LangEN).NewSession + " · infra-tools"
		addInfraRect, ok := tt.Find(addInfraLabel)
		if !ok {
			t.Fatalf("missing project card '+' button %q in %v", addInfraLabel, tt.Texts())
		}
		if addInfraRect.W < 44 || addInfraRect.H < 44 {
			t.Fatalf("project card '+' button %q smaller than 44x44 DIP: %+v", addInfraLabel, addInfraRect)
		}
		if err := tt.Click(addInfraLabel); err != nil {
			t.Fatalf("tap + on folded infra-tools card: %v", err)
		}
		tt.Advance(350 * time.Millisecond)
		settleFrames(tt)
		if app.router.Path() != "/draft" || app.activeHost.Peek() != hostID || app.draftWorkspaceID.Peek() != "ws-infra" {
			t.Fatalf("expected /draft for %s/ws-infra, got path=%q host=%q ws=%q", hostID, app.router.Path(), app.activeHost.Peek(), app.draftWorkspaceID.Peek())
		}
		if slices.Contains(app.sidebarPrefs.Peek().Folded, client.SidebarGroupKey{Host: hostID, Workspace: "ws-infra"}) {
			t.Fatalf("expected infra-tools to unfold when tapping '+': Folded=%+v", app.sidebarPrefs.Peek().Folded)
		}

		if u := tt.Untracked(); len(u) > 0 {
			t.Fatalf("unexpected untracked reads: %v", u)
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

func TestMobileHomeSessionBranchAndWorktreeStatus(t *testing.T) {
	for _, lang := range []Lang{LangEN, LangZH} {
		t.Run(fmt.Sprintf("lang_%d", lang), func(t *testing.T) {
			mc := client.NewMockClient(client.MockOptions{})
			app := NewApp(mc, Options{Lang: lang, Theme: ThemeLight})
			hostID := app.hosts.Peek()[0].ID
			ws := client.Workspace{
				ID:       "ws-wt-branch",
				HostID:   hostID,
				Name:     "ShoalRepo",
				RootPath: "/tmp/shoal",
				Branch:   "main",
			}
			app.workspacesByH.Set(map[string][]client.Workspace{hostID: {ws}})
			now := time.Now()
			app.sessionsByH.Set(map[string][]client.Session{
				hostID: {
					{
						ID:          "sess-wt-1",
						HostID:      hostID,
						WorkspaceID: ws.ID,
						Title:       "Worktree Alpha",
						Branch:      "feat/mobile-touch",
						Provider:    client.ProviderClaude,
						State:       client.SessionIdle,
						UpdatedAt:   now,
					},
					{
						ID:          "sess-wt-2",
						HostID:      hostID,
						WorkspaceID: ws.ID,
						Title:       "Worktree Beta",
						Branch:      "fix/worktree-branch",
						Provider:    client.ProviderCodex,
						State:       client.SessionIdle,
						UpdatedAt:   now.Add(-time.Minute),
					},
					{
						ID:          "sess-wt-empty",
						HostID:      hostID,
						WorkspaceID: ws.ID,
						Title:       "No Branch Session",
						Branch:      "",
						Provider:    client.ProviderClaude,
						State:       client.SessionIdle,
						UpdatedAt:   now.Add(-2 * time.Minute),
					},
					{
						ID:          "sess-wt-setup",
						HostID:      hostID,
						WorkspaceID: ws.ID,
						Title:       "Worktree Initializing",
						Branch:      "feat/setup-pending",
						Provider:    client.ProviderCodex,
						State:       client.SessionIdle,
						WorktreeSetup: &protocol.WorktreeSetup{
							Status: protocol.WorktreeSetupRunning,
						},
						UpdatedAt: now.Add(-3 * time.Minute),
					},
				},
			})

			tt := newUITester(t, app.View, 390, 844)
			defer tt.Close()
			tt.SetInsets(59, 0, 34, 0)
			settleFrames(tt)

			if !tt.HasText("feat/mobile-touch") || !tt.HasText("fix/worktree-branch") {
				t.Fatalf("expected each session to display its own sess.Branch, got %v", tt.Texts())
			}
			// Activity card places title on Row 1, project on Row 2, and branch on Row 3.
			wtTitle, okT := tt.Find("Worktree Alpha")
			wtProj, okP := tt.Find("ShoalRepo")
			wtBranch, okB := tt.Find("feat/mobile-touch")
			if !okT || !okP || !okB || !(wtTitle.Y < wtProj.Y && wtProj.Y < wtBranch.Y) {
				t.Fatalf("expected mobile activity card order title < project < branch: ok=(%v,%v,%v) title=%+v proj=%+v branch=%+v", okT, okP, okB, wtTitle, wtProj, wtBranch)
			}
			if tt.HasText("main") {
				t.Fatalf("mobile session card must not fall back to ws.Branch 'main', got %v", tt.Texts())
			}
			if !tt.HasText(wtSetupSidebarSubtitle[lang]) {
				t.Fatalf("expected worktree setup subtitle %q when worktreeSetupRunning, got %v", wtSetupSidebarSubtitle[lang], tt.Texts())
			}
			if tt.HasText("feat/setup-pending") {
				t.Fatalf("expected running worktree setup to replace branch text, got %v", tt.Texts())
			}

			// Enabling HideBranch hides session branch names while keeping worktree setup status.
			prefs := app.sidebarPrefs.Peek()
			prefs.HideBranch = true
			app.setSidebarPrefs(prefs)
			settleFrames(tt)

			if tt.HasText("feat/mobile-touch") || tt.HasText("fix/worktree-branch") {
				t.Fatalf("expected HideBranch=true to hide session branches, got %v", tt.Texts())
			}
			if !tt.HasText(wtSetupSidebarSubtitle[lang]) {
				t.Fatalf("expected worktree setup subtitle to remain visible when HideBranch=true, got %v", tt.Texts())
			}

			if u := tt.Untracked(); len(u) > 0 {
				t.Fatalf("unexpected untracked reads: %v", u)
			}
		})
	}
}

func longPressMobileRow(t *testing.T, tt *myui.Tester, label string) {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("missing mobile row %q in %v", label, tt.Texts())
	}
	pt := r.Center()
	tt.FingerDown(pt)
	tt.Advance(650 * time.Millisecond)
	tt.FingerUp(pt)
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
}

func TestMobileHomeSessionLongPressAndRename(t *testing.T) {
	for _, lang := range []Lang{LangEN, LangZH} {
		t.Run(fmt.Sprintf("lang_%d", lang), func(t *testing.T) {
			mc := &renameMockClient{Client: client.NewMockClient(client.MockOptions{})}
			app := NewApp(mc, Options{Lang: lang, Theme: ThemeLight})
			hostID := app.hosts.Peek()[0].ID
			wsID := app.workspacesByH.Peek()[hostID][0].ID
			targetKey := client.SessionKey{HostID: hostID, SessionID: "sess-mobile-rename"}
			app.sessionsByH.Set(map[string][]client.Session{
				hostID: {
					{
						ID:          targetKey.SessionID,
						HostID:      hostID,
						WorkspaceID: wsID,
						Title:       "Original Mobile Title",
						Branch:      "feat/mobile-touch",
						Provider:    client.ProviderClaude,
						State:       client.SessionIdle,
						UpdatedAt:   time.Now(),
					},
				},
			})

			tt := newUITester(t, app.View, 390, 844)
			defer tt.Close()
			tt.SetInsets(59, 0, 34, 0)
			settleFrames(tt)

			cp := stringsFor(lang)
			moreLabel := fmt.Sprintf("%s · %s", [2]string{"更多操作", "More actions"}[lang], "Original Mobile Title")
			if _, ok := tt.Find(moreLabel); ok {
				t.Fatalf("mobile session card should rely on long-press rather than rendering trailing ellipsis button %q", moreLabel)
			}

			// Long-pressing the session card opens actionSheet without navigating away from /hosts.
			longPressMobileRow(t, tt, "Original Mobile Title")

			if app.router.Path() != "/hosts" {
				t.Fatalf("long-pressing session card must not navigate away from /hosts, got %q", app.router.Path())
			}
			if !tt.HasText(cp.RenameHost) {
				t.Fatalf("expected %q in mobile action sheet, got %v", cp.RenameHost, tt.Texts())
			}

			// Choose Rename -> opens pickerSheet form with auto-focused input.
			if err := tt.Click(cp.RenameHost); err != nil {
				t.Fatalf("click Rename in action sheet: %v", err)
			}
			tt.Advance(400 * time.Millisecond)
			settleFrames(tt)

			if !tt.Focused(cp.FieldName) {
				t.Fatalf("expected rename input %q to auto-focus on open", cp.FieldName)
			}

			// Cancel closes without calling sessionRenamer.
			app.sessionRenameDraft.Set("Canceled Title")
			settleFrames(tt)
			if err := tt.Click(cp.Cancel); err != nil {
				t.Fatalf("click Cancel in rename sheet: %v", err)
			}
			tt.Advance(400 * time.Millisecond)
			settleFrames(tt)
			if mc.count() != 0 {
				t.Fatalf("expected Cancel not to call RenameSession, got count=%d", mc.count())
			}

			// Re-open Rename via long-press, submit new title, verify sessionRenamer called.
			longPressMobileRow(t, tt, "Original Mobile Title")
			if err := tt.Click(cp.RenameHost); err != nil {
				t.Fatalf("re-click Rename in action sheet: %v", err)
			}
			tt.Advance(400 * time.Millisecond)
			settleFrames(tt)

			app.sessionRenameDraft.Set("Renamed Mobile Title")
			settleFrames(tt)
			if err := tt.Click(cp.Save); err != nil {
				t.Fatalf("click Save in rename sheet: %v", err)
			}
			// Repeated Save clicks while the closing sheet is still mounted during its
			// exit animation must not trigger duplicate RenameSession RPCs.
			for range 3 {
				_ = tt.Click(cp.Save)
			}
			waitForUI(t, tt, 2*time.Second, "mobile session rename commit", func() bool {
				return mc.count() == 1
			})
			tt.Advance(400 * time.Millisecond)
			settleFrames(tt)

			if mc.count() != 1 {
				t.Fatalf("expected exactly 1 RenameSession call, got %d", mc.count())
			}
			gotKey, gotTitle := mc.last()
			if gotKey != targetKey || gotTitle != "Renamed Mobile Title" {
				t.Fatalf("RenameSession = (%+v, %q), want (%+v, %q)", gotKey, gotTitle, targetKey, "Renamed Mobile Title")
			}

			if u := tt.Untracked(); len(u) > 0 {
				t.Fatalf("unexpected untracked reads: %v", u)
			}
		})
	}
}

func TestMobileTouchTargetsAndNarrowViewports(t *testing.T) {
	viewports := []struct {
		name string
		w, h float32
	}{
		{"360x800", 360, 800},
		{"390x844", 390, 844},
	}
	for _, vp := range viewports {
		for _, lang := range []Lang{LangEN, LangZH} {
			t.Run(fmt.Sprintf("%s_lang_%d", vp.name, lang), func(t *testing.T) {
				mc := client.NewMockClient(client.MockOptions{})
				app := NewApp(mc, Options{Lang: lang, Theme: ThemeLight})
				tt := newUITester(t, app.View, vp.w, vp.h)
				defer tt.Close()
				tt.SetInsets(44, 0, 24, 0)
				settleFrames(tt)

				cp := stringsFor(lang)

				// 1. Mobile home header: title + 4 capsule buttons >= 44x44 DIP, >= 8 DIP gap, no overflow.
				titleRect, ok := tt.Find("Shoal")
				if !ok {
					t.Fatalf("missing Shoal title in %v", tt.Texts())
				}
				if titleRect.X < 0 || titleRect.H > 28 {
					t.Fatalf("Shoal title clipped or wrapped at %s: %+v", vp.name, titleRect)
				}
				headerLabels := []string{cp.Search, sideSidebarViewOptions[lang], cp.NewSession, cp.Settings}
				prevRight := titleRect.X + titleRect.W
				for i, label := range headerLabels {
					r, ok := tt.Find(label)
					if !ok {
						t.Fatalf("missing header button %q at %s", label, vp.name)
					}
					if r.W < 44 || r.H < 44 {
						t.Fatalf("header button %q size %.1fx%.1f < 44x44 at %s", label, r.W, r.H, vp.name)
					}
					if r.X+r.W > vp.w {
						t.Fatalf("header button %q overflows viewport %.0f: %+v", label, vp.w, r)
					}
					if i == 0 {
						// Capsule has 4px padding + 1px border on its left edge.
						capsuleLeft := r.X - 5
						if gap := capsuleLeft - (titleRect.X + titleRect.W); gap < 8 {
							t.Fatalf("gap between Shoal title and right capsule %.1f < 8 DIP at %s (title=%+v firstBtn=%+v)", gap, vp.name, titleRect, r)
						}
					} else if r.X < prevRight-0.5 {
						t.Fatalf("header button %q overlaps previous button at %s: rect=%+v prevRight=%.1f", label, vp.name, r, prevRight)
					}
					prevRight = r.X + r.W
				}

				// 2. Settings drawer close button >= 44x44 DIP.
				if err := tt.Click(cp.Settings); err != nil {
					t.Fatalf("open mobile settings at %s: %v", vp.name, err)
				}
				tt.Advance(400 * time.Millisecond)
				settleFrames(tt)
				closeLabel := [2]string{"关闭", "Close"}[lang]
				closeRect, ok := tt.Find(closeLabel)
				if !ok {
					t.Fatalf("missing mobile settings close button %q at %s in %v", closeLabel, vp.name, tt.Texts())
				}
				if closeRect.W < 44 || closeRect.H < 44 || closeRect.X+closeRect.W > vp.w {
					t.Fatalf("settings close button invalid at %s: %+v", vp.name, closeRect)
				}
				if err := tt.Click(closeLabel); err != nil {
					t.Fatalf("close mobile settings at %s: %v", vp.name, err)
				}
				tt.Advance(400 * time.Millisecond)
				settleFrames(tt)

				// 3. Draft page mobileBackButton >= 44x44 DIP.
				if err := tt.Click(cp.NewSession); err != nil {
					t.Fatalf("open mobile draft at %s: %v", vp.name, err)
				}
				tt.Advance(400 * time.Millisecond)
				settleFrames(tt)
				draftBackRect, ok := tt.Find(cp.Back)
				if !ok {
					t.Fatalf("missing draft back button %q at %s", cp.Back, vp.name)
				}
				if draftBackRect.W < 44 || draftBackRect.H < 44 || draftBackRect.X < 0 || draftBackRect.X+draftBackRect.W > vp.w {
					t.Fatalf("draft back button invalid at %s: %+v", vp.name, draftBackRect)
				}
				if err := tt.Click(cp.Back); err != nil {
					t.Fatalf("click draft back button at %s: %v", vp.name, err)
				}
				tt.Advance(400 * time.Millisecond)
				settleFrames(tt)

				// 4. Session page mobileBackButton & InspectorToggle >= 44x44 DIP.
				var targetKey client.SessionKey
				for _, h := range app.hosts.Peek() {
					for _, sess := range app.sessionsByH.Peek()[h.ID] {
						if sess.ParentSessionID == "" {
							targetKey = sess.Key()
							break
						}
					}
					if targetKey.SessionID != "" {
						break
					}
				}
				app.selectSession(targetKey, true)
				wantPath := fmt.Sprintf("/session/%s/%s", targetKey.HostID, targetKey.SessionID)
				waitForUI(t, tt, 2*time.Second, "mobile router navigated to session", func() bool {
					return app.router.Path() == wantPath
				})
				tt.Advance(400 * time.Millisecond)
				settleFrames(tt)

				sessBackRect, ok := tt.Find(cp.Back)
				if !ok {
					t.Fatalf("missing session back button %q at %s", cp.Back, vp.name)
				}
				if sessBackRect.W < 44 || sessBackRect.H < 44 || sessBackRect.X < 0 {
					t.Fatalf("session back button invalid at %s: %+v", vp.name, sessBackRect)
				}
				inspRect, ok := tt.Find(cp.InspectorToggle)
				if !ok {
					t.Fatalf("missing session inspector button %q at %s", cp.InspectorToggle, vp.name)
				}
				if inspRect.W < 44 || inspRect.H < 44 || inspRect.X+inspRect.W > vp.w {
					t.Fatalf("session inspector button invalid at %s: %+v", vp.name, inspRect)
				}

				if u := tt.Untracked(); len(u) > 0 {
					t.Fatalf("unexpected untracked reads: %v", u)
				}
			})
		}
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

	// 4. Light & Dark mode: Device -> Project grouped cards
	for _, tc := range []struct {
		name  string
		theme ThemeMode
		fold  bool
	}{
		{"mobile_home_grouped_light.png", ThemeLight, false},
		{"mobile_home_grouped_dark.png", ThemeDark, true},
	} {
		gApp := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH, Theme: tc.theme})
		gp := gApp.sidebarPrefs.Peek()
		gp.Recent = false
		if tc.fold {
			gp.Folded = []client.SidebarGroupKey{{Host: "local-mac", Workspace: "ws-infra"}}
		}
		gApp.setSidebarPrefs(gp)
		gtt := newUITester(t, gApp.View, 390, 844)
		gtt.SetInsets(44, 0, 24, 0)
		settleFrames(gtt)
		saveShot(tc.name, gtt)
		gtt.Close()
	}
}
