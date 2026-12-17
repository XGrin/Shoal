package ui

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
)

func TestProjectActionsSharePageSheetAndKeepTarget(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	hosts := a.hosts.Peek()
	if len(hosts) < 2 {
		t.Fatal("need two hosts for project action routing")
	}
	first := client.Workspace{ID: "same-id", Name: "Alpha", RootPath: "/projects/alpha"}
	second := client.Workspace{ID: "same-id", Name: "Beta", RootPath: "/projects/beta"}
	a.workspacesByH.Set(map[string][]client.Workspace{
		hosts[0].ID: {first},
		hosts[1].ID: {second},
	})
	tt := newUITester(t, func() {
		a.ctx = myui.Current()
		a.settingsProjectsSection()
	}, 390, 844)
	defer tt.Close()
	settleFrames(tt)

	pickerTap(t, tt, fmt.Sprintf(projMoreFor[LangZH], first.Name))
	pickerTap(t, tt, projRename[LangZH])
	if a.renamingProjectKey.Peek() != projectKey(hosts[0].ID, first.ID) || a.renameProjectDraft.Peek() != first.Name {
		t.Fatal("rename targeted another project")
	}
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)
	if a.renamingProjectKey.Peek() != "" {
		t.Fatal("rename did not cancel")
	}

	pickerTap(t, tt, fmt.Sprintf(projMoreFor[LangZH], second.Name))
	// Directory updates rebuild rows while the page's action sheet remains mounted.
	updated := map[string][]client.Workspace{
		hosts[0].ID: {first},
		hosts[1].ID: {second, {ID: "new-project", Name: "Gamma"}},
	}
	a.workspacesByH.Set(updated)
	settleFrames(tt)
	if !tt.HasText(projRemoveMenu[LangZH]) {
		t.Fatal("directory refresh dismissed the shared sheet")
	}
	pickerTap(t, tt, projRemoveMenu[LangZH])
	target := a.removingProject.Peek()
	if target.HostID != hosts[1].ID || target.WorkspaceID != second.ID || target.Name != second.Name {
		t.Fatalf("remove used stale project target: %+v", target)
	}

	pickerTap(t, tt, fmt.Sprintf(projMoreFor[LangZH], first.Name))
	pickerTap(t, tt, projChangeIcon[LangZH])
	iconTarget := a.iconPickingProject.Peek()
	if iconTarget.HostID != hosts[0].ID || iconTarget.WorkspaceID != first.ID {
		t.Fatalf("icon action used stale project target: %+v", iconTarget)
	}
	if reads := tt.Untracked(); len(reads) > 0 {
		t.Fatalf("unexpected untracked reads: %v", reads)
	}
}

func TestProjectActionsDismissWhenTargetDisappears(t *testing.T) {
	for _, removeHost := range []bool{false, true} {
		t.Run(fmt.Sprint("removeHost=", removeHost), func(t *testing.T) {
			a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
			host := a.chatTargetHostPeek()
			ws := a.currentWorkspace()
			tt := newUITester(t, func() {
				a.ctx = myui.Current()
				a.settingsProjectsSection()
			}, 390, 844)
			defer tt.Close()
			settleFrames(tt)
			pickerTap(t, tt, fmt.Sprintf(projMoreFor[LangZH], ws.Name))
			if removeHost {
				hosts := slices.DeleteFunc(slices.Clone(a.hosts.Peek()), func(h client.Host) bool { return h.ID == host.ID })
				a.hosts.Set(hosts)
			} else {
				workspaces := maps.Clone(a.workspacesByH.Peek())
				workspaces[host.ID] = slices.DeleteFunc(slices.Clone(workspaces[host.ID]), func(w client.Workspace) bool { return w.ID == ws.ID })
				a.workspacesByH.Set(workspaces)
			}
			settleFrames(tt)
			tt.Advance(500 * time.Millisecond)
			settleFrames(tt)
			if tt.HasText(projRename[LangZH]) || tt.HasText(projRemoveMenu[LangZH]) {
				t.Fatalf("actions remained after target disappeared: %v", tt.Texts())
			}
			if a.renamingProjectKey.Peek() != "" {
				t.Fatal("disappeared project entered rename state")
			}
		})
	}
}

func TestProjectActionsFollowLanguage(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	ws := a.currentWorkspace()
	tt := newUITester(t, func() {
		a.ctx = myui.Current()
		a.settingsProjectsSection()
	}, 390, 844)
	defer tt.Close()
	settleFrames(tt)
	a.lang.Set(LangEN)
	settleFrames(tt)
	pickerTap(t, tt, fmt.Sprintf(projMoreFor[LangEN], ws.Name))
	if _, ok := tt.Find("Actions"); !ok {
		t.Fatalf("sheet label did not follow language: %v", tt.Texts())
	}
	if !tt.HasText(projRename[LangEN]) {
		t.Fatal("project actions did not follow language")
	}
}

func TestSettingsProjectsZeronFlow(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	if _, err := mock.AddWorkspace(context.Background(), "local-mac", "ArcMD", "/projects/ArcMD"); err != nil {
		t.Fatalf("AddWorkspace ArcMD: %v", err)
	}

	app := NewApp(mock, Options{Theme: ThemeLight, Lang: LangZH})
	tt := newUITester(t, app.View, 1180, 760)
	defer tt.Close()
	settleFrames(tt)

	app.visitSettings(settingsSecWorkspaces)
	settleFrames(tt)

	// 1. Header, search field, Add Project button, local device badge, and grouped projects render.
	for _, want := range []string{"项目", "添加项目", "此设备", "ArcMD", "没有会话 · " + filepath.FromSlash("/projects/ArcMD")} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q on Settings -> Projects; texts=%q", want, tt.Texts())
		}
	}

	// 2. Debounced search waits for typing pause before filtering, and clears immediately on empty.
	app.projectSearch.Set("no-such")
	app.refreshDirectory()
	tt.Advance(40 * time.Millisecond) // 56ms < 120ms
	if !tt.HasText("ArcMD") {
		t.Fatalf("expected search debounce to avoid filtering before %v", searchDebounceDelay)
	}
	// Another keystroke resets the debounce window.
	app.projectSearch.Set("no-such-project-xyz")
	tt.Advance(60 * time.Millisecond) // 76ms since latest keystroke < 120ms
	if !tt.HasText("ArcMD") {
		t.Fatalf("expected rapid edits to reset debounce timer before %v", searchDebounceDelay)
	}
	tt.Advance(searchDebounceDelay)
	settleFrames(tt)
	if !tt.HasText("没有匹配的项目") {
		t.Fatalf("expected no-match empty state after debounce; texts=%q", tt.Texts())
	}
	if err := tt.Click("清除搜索"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("ArcMD") {
		t.Fatalf("expected clearing search to restore projects immediately; texts=%q", tt.Texts())
	}

	// 3. Open the "..." menu on ArcMD -> Rename inline in place and save.
	if err := tt.Click("ArcMD的更多选项"); err != nil {
		t.Fatalf("click ArcMD more menu: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText("重命名") || !tt.HasText("移除…") {
		t.Fatalf("expected Rename and Remove menu items; texts=%q", tt.Texts())
	}
	if err := tt.Click("重命名"); err != nil {
		t.Fatalf("click Rename: %v", err)
	}
	settleFrames(tt)
	app.refreshDirectory()
	tt.Frame()
	tt.Type("ArcMD Studio")
	settleFrames(tt)
	if err := tt.Click("保存"); err != nil {
		t.Fatalf("click Save rename: %v", err)
	}
	waitForUI(t, tt, time.Second, "renamed project", func() bool { return tt.HasText("ArcMD Studio") })
	// 4. Open "..." menu on ArcMD Studio -> Remove… opens confirmation dialog, confirming removes it.
	if err := tt.Click("ArcMD Studio的更多选项"); err != nil {
		t.Fatalf("click ArcMD Studio more menu: %v", err)
	}
	settleFrames(tt)
	if err := tt.Click("移除…"); err != nil {
		t.Fatalf("click Remove menu item: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText("移除“ArcMD Studio”？") || !strings.Contains(strings.Join(tt.Texts(), " "), "Shoal 只是不再记录它") {
		t.Fatalf("expected Zeron-style remove confirmation dialog; texts=%q", tt.Texts())
	}
	if err := tt.Click("移除项目"); err != nil {
		t.Fatalf("click confirm remove: %v", err)
	}
	waitForUI(t, tt, time.Second, "removed project", func() bool { return !tt.HasText("ArcMD Studio") })

	// 5. Clicking "添加项目" opens the project picker modal.
	if err := tt.Click("添加项目"); err != nil {
		t.Fatalf("click Add project: %v", err)
	}
	settleFrames(tt)
	if !app.paletteOpen.Peek() || app.paletteMode.Peek() != 1 {
		t.Fatalf("expected project picker open, got open=%v mode=%d", app.paletteOpen.Peek(), app.paletteMode.Peek())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestSearchPaletteDebounceAndImmediateSubmit(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	app := NewApp(mock, Options{Theme: ThemeLight, Lang: LangZH})
	tt := newUITester(t, app.View, 1180, 760)
	defer tt.Close()
	settleFrames(tt)

	app.openSearchPalette()
	settleFrames(tt)

	// Debounce holds off list filtering before searchDebounceDelay.
	app.paletteQuery.Set("no-such-palette-hit-xyz")
	tt.Advance(40 * time.Millisecond)
	if tt.HasText("全部 0") {
		t.Fatalf("expected palette search debounce to delay filtering before %v", searchDebounceDelay)
	}
	tt.Advance(searchDebounceDelay)
	settleFrames(tt)
	if !tt.HasText("全部 0") || !tt.HasText(app.strPeek().NoMatches) {
		t.Fatalf("expected no-match state after debounce; texts=%q", tt.Texts())
	}

	// Clearing restores results immediately, and Enter before debounce uses the fresh query.
	app.paletteQuery.Set("")
	tt.Frame()
	if tt.HasText("全部 0") {
		t.Fatalf("expected clearing palette query to restore matches immediately")
	}

	if err := tt.Click("Command palette search"); err != nil {
		t.Fatalf("focus palette search: %v", err)
	}
	app.paletteQuery.Set("外观")
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if app.paletteOpen.Peek() {
		t.Fatalf("expected immediate Enter submit to close palette")
	}
	if !app.settingsOpen.Peek() || app.settingsSection.Peek() != settingsSecAppearance {
		t.Fatalf("expected immediate Enter submit to open Appearance settings, got settingsOpen=%v sec=%d", app.settingsOpen.Peek(), app.settingsSection.Peek())
	}
}

func TestProjectIconPickerAndSidebarSync(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	arcWS, err := mock.AddWorkspace(context.Background(), "local-mac", "ArcMD", "/projects/ArcMD")
	if err != nil {
		t.Fatalf("AddWorkspace ArcMD: %v", err)
	}
	if _, err := mock.CreateSession(context.Background(), "local-mac", arcWS.ID, client.ProviderClaude, "claude-sonnet-4.6"); err != nil {
		t.Fatalf("CreateSession ArcMD: %v", err)
	}

	app := NewApp(mock, Options{Theme: ThemeLight, Lang: LangZH})
	tt := newUITester(t, app.View, 1180, 760)
	defer tt.Close()
	settleFrames(tt)

	// 1. Open Settings -> Projects and click ArcMD's icon tile to open the icon picker.
	app.visitSettings(settingsSecWorkspaces)
	settleFrames(tt)
	if err := tt.Click("更改图标 · ArcMD"); err != nil {
		t.Fatalf("click ArcMD icon trigger: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText("项目图标") {
		t.Fatalf("expected project icon dialog; texts=%q", tt.Texts())
	}

	// 2. Pick Emoji tab -> sky color -> fish emoji -> Save.
	if err := tt.Click("表情"); err != nil {
		t.Fatalf("click Emoji tab: %v", err)
	}
	settleFrames(tt)
	if err := tt.Click("Color sky"); err != nil {
		t.Fatalf("click Color sky: %v", err)
	}
	if err := tt.Click("Emoji 🐟"); err != nil {
		t.Fatalf("click Emoji 🐟: %v", err)
	}
	settleFrames(tt)
	if err := tt.Click("保存"); err != nil {
		t.Fatalf("click Save icon: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "project icon update", func() bool {
		return app.iconPickingProject.Peek().WorkspaceID == ""
	})
	settleFrames(tt)

	// Verify persisted workspace icon in client.
	var savedIcon string
	for _, ws := range mock.Workspaces("local-mac") {
		if ws.ID == arcWS.ID {
			savedIcon = ws.Icon
		}
	}
	if savedIcon != "emoji:sky:🐟" {
		t.Fatalf("expected persisted icon emoji:sky:🐟, got %q", savedIcon)
	}

	// 3. Return to main workspace view and confirm the sidebar displays distinct project icons
	// (ArcMD shows 🐟, Shoal shows its initial S) in both Activity and Project-grouped views.
	app.leaveSettings()
	settleFrames(tt)
	if !tt.HasText("🐟") || !tt.HasText("S") {
		t.Fatalf("expected sidebar to display distinct project icons (🐟 and S); texts=%q", tt.Texts())
	}
	prefs := app.sidebarPrefs.Peek()
	prefs.Recent = true
	app.setSidebarPrefs(prefs)
	settleFrames(tt)
	if !tt.HasText("🐟") || !tt.HasText("S") {
		t.Fatalf("expected Activity sidebar rows to display distinct project icons (🐟 and S); texts=%q", tt.Texts())
	}

	// 4. Re-open icon picker on ArcMD and Reset back to default.
	app.openProjectIconPicker("local-mac", client.Workspace{ID: arcWS.ID, HostID: "local-mac", Name: "ArcMD", RootPath: arcWS.RootPath, Icon: savedIcon})
	settleFrames(tt)
	if err := tt.Click("恢复默认"); err != nil {
		t.Fatalf("click Reset icon: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "project icon update", func() bool {
		return app.iconPickingProject.Peek().WorkspaceID == ""
	})
	settleFrames(tt)
	for _, ws := range mock.Workspaces("local-mac") {
		if ws.ID == arcWS.ID && ws.Icon != "" {
			t.Fatalf("expected reset icon to be empty, got %q", ws.Icon)
		}
	}
	if tt.HasText("🐟") {
		t.Fatalf("expected sidebar to stop rendering 🐟 after reset")
	}

	// 5. Verify custom image downscale + PNG data URI encoding and bitmap decoding.
	imgPath := filepath.Join(t.TempDir(), "sample.png")
	srcImg := image.NewNRGBA(image.Rect(0, 0, 120, 80))
	for y := 0; y < 80; y++ {
		for x := 0; x < 120; x++ {
			srcImg.SetNRGBA(x, y, color.NRGBA{R: 37, G: 99, B: 235, A: 128})
		}
	}
	f, err := os.Create(imgPath)
	if err != nil {
		t.Fatalf("create sample png: %v", err)
	}
	if err := png.Encode(f, srcImg); err != nil {
		_ = f.Close()
		t.Fatalf("encode sample png: %v", err)
	}
	_ = f.Close()
	uri, err := encodeProjectIconImage(imgPath)
	if err != nil {
		t.Fatalf("encodeProjectIconImage: %v", err)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(uri, "data:image/png;base64,"))
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if pixel := color.NRGBAModel.Convert(decoded.At(32, 32)).(color.NRGBA); pixel.A != 128 || pixel.B < 232 {
		t.Fatalf("darkened transparent icon: %+v", pixel)
	}
	if !protocol.ValidWorkspaceIcon(uri) {
		t.Fatalf("expected valid PNG workspace icon URI, got len=%d", len(uri))
	}
	if bm := projectIconBitmap(uri); bm == nil {
		t.Fatalf("expected projectIconBitmap to decode encoded URI")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestRemovedProjectSessionShowsReadOnlyNotice(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	ws, err := mock.AddWorkspace(context.Background(), "local-mac", "TempProj", "/projects/TempProj")
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	sess, err := mock.CreateSession(context.Background(), "local-mac", ws.ID, client.ProviderClaude, "claude-sonnet-4.6")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if err := mock.RemoveWorkspace(context.Background(), "local-mac", ws.ID); err != nil {
		t.Fatalf("RemoveWorkspace: %v", err)
	}

	app := NewApp(mock, Options{Theme: ThemeLight, Lang: LangZH})
	tt := newUITester(t, app.View, 1180, 760)
	defer tt.Close()
	settleFrames(tt)

	app.selectSession(sess.Key(), false)
	settleFrames(tt)

	if !tt.HasText("所属项目已移除，此会话仅可查看") {
		t.Fatalf("expected read-only removed-project notice in composer; texts=%q", tt.Texts())
	}
	if !strings.Contains(strings.Join(tt.Texts(), " "), "项目已移除") {
		t.Fatalf("expected location bar to show 项目已移除 instead of 无项目; texts=%q", tt.Texts())
	}
	if app.composerEl != nil {
		t.Fatalf("expected composer input unmounted for removed-project session")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestProjectRevealUsesPlatformAction(t *testing.T) {
	var revealed []string
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH,
		RevealPath: func(p string) { revealed = append(revealed, p) },
	})
	tt := newUITester(t, a.View, 1180, 760)
	defer tt.Close()
	settleFrames(tt)
	a.visitSettings(settingsSecWorkspaces)
	settleFrames(tt)

	revealLabel := showInFileManagerLabel(LangZH)
	if err := tt.Click("Shoal的更多选项"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	if err := tt.Click(revealLabel); err != nil {
		t.Fatalf("click %q: %v", revealLabel, err)
	}
	settleFrames(tt)
	if !slices.Equal(revealed, []string{"/Users/dev/workspace/Shoal"}) {
		t.Fatalf("revealed %v", revealed)
	}
	if err := tt.Click("edge-gateway的更多选项"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	if _, ok := tt.Find(revealLabel); ok {
		t.Fatal("a project on another device must not offer revealing it here")
	}
}
