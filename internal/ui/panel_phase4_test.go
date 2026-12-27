package ui

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

func phase4AbsDiff(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}

func phase4BlendOver(fg, bg s.Color) s.Color {
	a := float64(fg.A) / 255.0
	return s.Color{
		R: uint8(math.Round(float64(fg.R)*a + float64(bg.R)*(1-a))),
		G: uint8(math.Round(float64(fg.G)*a + float64(bg.G)*(1-a))),
		B: uint8(math.Round(float64(fg.B)*a + float64(bg.B)*(1-a))),
		A: 255,
	}
}

func assertPhase4FillAt(t *testing.T, tt *myui.Tester, x, y float32, want s.Color, desc string) {
	t.Helper()
	img := tt.Image()
	px := img.RGBAAt(int(math.Round(float64(x))), int(math.Round(float64(y))))
	if phase4AbsDiff(px.R, want.R) > 6 || phase4AbsDiff(px.G, want.G) > 6 || phase4AbsDiff(px.B, want.B) > 6 {
		t.Errorf("%s pixel at (%.0f,%.0f) = rgb(%d,%d,%d), want rgb(%d,%d,%d)",
			desc, x, y, px.R, px.G, px.B, want.R, want.G, want.B)
	}
}

func assertPhase4ButtonFill(t *testing.T, tt *myui.Tester, th *myui.Theme, label string, wantTok s.Color, bgTok *s.Color) myui.Rect {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("missing bounds for %q; texts=%v", label, tt.Texts())
	}
	want := th.Resolve(wantTok)
	if bgTok != nil && want.A < 255 {
		want = phase4BlendOver(want, th.Resolve(*bgTok))
	}
	assertPhase4FillAt(t, tt, r.X+4, r.Y+r.H/2, want, label+" fill")
	return r
}

type phase4GitHubClient struct {
	*panelTester
	pr *protocol.GitHubItem
}

func (c *phase4GitHubClient) Repository(ctx context.Context, host string, req protocol.RepositoryRequest) (protocol.RepositoryResult, error) {
	switch req.Action {
	case "github.view":
		return protocol.RepositoryResult{GitHub: c.pr}, nil
	case "github.status":
		return protocol.RepositoryResult{}, nil
	default:
		return c.panelTester.Repository(ctx, host, req)
	}
}

type phase4SideChatFailClient struct {
	*panelTester
}

func (c *phase4SideChatFailClient) ListSideChats(_ context.Context, parent client.SessionKey) ([]client.Session, error) {
	return []client.Session{{
		ID:                  "broken-side-id",
		HostID:              parent.HostID,
		SideParentSessionID: parent.SessionID,
		Title:               "Broken Side Chat",
		State:               client.SessionIdle,
	}}, nil
}

func (c *phase4SideChatFailClient) PanelDetail(client.SessionKey) (client.Session, []client.Item, error) {
	return client.Session{}, nil, errors.New("connection lost")
}

func TestPhase4ShellAndHostInspectorHierarchy(t *testing.T) {
	for _, tc := range []struct {
		name  string
		mode  ThemeMode
		dark  bool
		theme *myui.Theme
	}{
		{"light", ThemeLight, false, LightTheme()},
		{"dark", ThemeDark, true, DarkTheme()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mc := client.NewMockClient(client.MockOptions{})
			app := NewApp(mc, Options{Lang: LangZH, Theme: tc.mode})
			tt := newUITester(t, app.View, 1280, 800)
			defer tt.Close()
			tt.SetDark(tc.dark)
			settleFrames(tt)

			// Open basic sessionInspector (MockClient does not implement repositoryClient).
			app.inspectorOpen.Set(true)
			settlePanelAnim(tt)

			// Segmented header tab sits inside the 40 DIP header bar (matching tabStrip).
			diffTab, ok := tt.Find(app.strPeek().DiffTab)
			if !ok {
				t.Fatalf("missing DiffTab in sessionInspector; texts=%v", tt.Texts())
			}
			// Header is 40 DIP tall with a centered 24 DIP tab; its center sits around y=20
			// relative to the panel's top edge (y=40 titlebar + 0..40 header -> center ~60).
			if diffTab.H < 24 || diffTab.H > 30 {
				t.Fatalf("DiffTab height = %.1f, want compact segmented tab (~24)", diffTab.H)
			}

			// Switch to Host tab and verify every debug/reconnect pill uses Elevated Secondary
			// (never active:true solid black primary fill).
			if err := tt.Click(app.strPeek().HostTab); err != nil {
				t.Fatalf("click HostTab: %v", err)
			}
			settleFrames(tt)

			cp := app.strPeek()
			for _, label := range []string{cp.SimulateOffline, cp.SimulateReconnect, cp.SimulateAuthErr, cp.RestoreOnline} {
				assertPhase4ButtonFill(t, tt, tc.theme, label, colSecondaryBtnBg, nil)
			}

			if u := tt.Untracked(); len(u) > 0 {
				t.Fatalf("untracked reads: %v", u)
			}
		})
	}
}

func TestPhase4FilesBadgesConflictAndUnsavedDialog(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mode   ThemeMode
		dark   bool
		theme  *myui.Theme
		width  float32
		height float32
		mobile bool
	}{
		{"desktop-light", ThemeLight, false, LightTheme(), 1280, 800, false},
		{"desktop-dark", ThemeDark, true, DarkTheme(), 1280, 800, false},
		{"mobile-dark", ThemeDark, true, DarkTheme(), 390, 844, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
			ec := newEditableFilesClient(mc, map[string]*editableRepoFile{
				"internal/ui/panel_files.go": {content: "package ui\n\nfunc demo() {}\n", encoding: "utf-8"},
			})
			app := NewApp(ec, Options{Lang: LangZH, Theme: tc.mode})
			tt := newUITester(t, app.View, tc.width, tc.height)
			defer tt.Close()
			tt.SetDark(tc.dark)
			settleFrames(tt)

			if tc.mobile {
				// On mobile, navigate into the first session so the inspector sheet opens for it.
				sess := app.activeSess.Peek()
				if sess.ID == "" {
					for _, list := range app.sessionsByH.Peek() {
						if len(list) > 0 {
							sess = list[0]
							break
						}
					}
				}
				app.selectSession(sess.Key(), false)
				settleFrames(tt)
			}

			app.openWorkspaceFile("internal/ui/panel_files.go")
			if !tc.mobile {
				app.inspectorExpanded.Set(true)
			}
			st := app.panelSessionFor(app.activePanelScopePeek())
			waitForUI(t, tt, 3*time.Second, "file loaded", func() bool {
				tab := st.files.tabByPath("internal/ui/panel_files.go")
				return tab != nil && !tab.loading.Peek() && tab.preview != nil
			})
			tt.Advance(320 * time.Millisecond)
			settleFrames(tt)

			// Trigger dirty state + disk conflict so both the soft badge and conflict micro-bar render.
			tab := st.files.tabByPath("internal/ui/panel_files.go")
			editFileTabText(tab, "// edited\n")
			tab.diskConflict.Set(true)
			tt.Advance(320 * time.Millisecond)
			settleFrames(tt)

			if !tt.HasText("未保存") {
				t.Fatalf("expected 未保存 badge; texts=%v", tt.Texts())
			}
			reloadRect := assertPhase4ButtonFill(t, tt, tc.theme, "重新载入", colSecondaryBtnBg, nil)
			keepRect := assertPhase4ButtonFill(t, tt, tc.theme, "保留我的", colPrimaryBg, nil)

			if tc.mobile {
				if reloadRect.H < mobileTouchTarget || keepRect.H < mobileTouchTarget {
					t.Fatalf("mobile conflict buttons too short: reload=%.1f keep=%.1f, want >= %d",
						reloadRect.H, keepRect.H, mobileTouchTarget)
				}
				if math.Abs(float64(reloadRect.W-keepRect.W)) > 2 {
					t.Fatalf("mobile conflict buttons not equal width: reload=%.1f keep=%.1f",
						reloadRect.W, keepRect.W)
				}
			}

			// Open unsaved close confirmation dialog and verify Destructive / Secondary / Primary pairing.
			st.files.closeConfirmPath.Set("internal/ui/panel_files.go")
			st.files.closeConfirmOpen.Set(true)
			tt.Advance(260 * time.Millisecond)
			settleFrames(tt)

			raised := colSurfaceRaised
			assertPhase4ButtonFill(t, tt, tc.theme, "不保存", colDangerWash, &raised)
			assertPhase4ButtonFill(t, tt, tc.theme, "取消", colSecondaryBtnBg, nil)
			assertPhase4ButtonFill(t, tt, tc.theme, "覆盖保存", colPrimaryBg, nil)

			if u := tt.Untracked(); len(u) > 0 {
				t.Fatalf("untracked reads: %v", u)
			}
		})
	}
}

func TestPhase4GitHubCardsButtonsAndNoWrapStats(t *testing.T) {
	prURL := "https://github.com/XGrin/Shoal/pull/165"
	prItem := &protocol.GitHubItem{
		Title:        "feat(ui): 重构工作区文件、GitHub 与终端面板",
		State:        "OPEN",
		Author:       protocol.GitHubActor{Login: "XGrin"},
		CreatedAt:    time.Now().Add(-2 * time.Hour).Format(time.RFC3339),
		HeadRefName:  "feat/panel-phase4-very-long-branch-name",
		BaseRefName:  "main",
		Additions:    428,
		Deletions:    196,
		ChangedFiles: 8,
		Body:         "PR description body on subtle canvas.",
		Comments: []protocol.GitHubActivity{
			{
				Author:    protocol.GitHubActor{Login: "reviewer"},
				CreatedAt: time.Now().Add(-time.Hour).Format(time.RFC3339),
				Body:      "Review comment elevated card.",
			},
		},
	}

	for _, tc := range []struct {
		name  string
		mode  ThemeMode
		dark  bool
		theme *myui.Theme
	}{
		{"light", ThemeLight, false, LightTheme()},
		{"dark", ThemeDark, true, DarkTheme()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
			gc := &phase4GitHubClient{panelTester: newPanelTester(mc), pr: prItem}
			app := NewApp(gc, Options{Lang: LangZH, Theme: tc.mode})
			tt := newUITester(t, app.View, 1280, 800)
			defer tt.Close()
			tt.SetDark(tc.dark)
			settleFrames(tt)

			app.inspectorOpen.Set(true)
			settlePanelAnim(tt)
			st := app.panelSessionFor(app.activePanelScopePeek())

			// 1. Linked items bar: Open is Elevated Secondary, Link is Primary.
			st.openLinkedItems()
			settlePanelAnim(tt)
			assertPhase4ButtonFill(t, tt, tc.theme, "打开", colSecondaryBtnBg, nil)
			assertPhase4ButtonFill(t, tt, tc.theme, "关联", colPrimaryBg, nil)

			// 2. GitHub PR tab: gitStats stay on one line, review bar has single Primary CTA.
			st.openGitHub(prURL)
			waitForUI(t, tt, 3*time.Second, "PR loaded", func() bool {
				return tt.HasText("+428") && tt.HasText("−196")
			})
			tt.Advance(260 * time.Millisecond)
			settleFrames(tt)

			addRect, okA := tt.Find("+428")
			delRect, okD := tt.Find("−196")
			if !okA || !okD {
				t.Fatalf("missing gitStats bounds; okA=%v okD=%v", okA, okD)
			}
			if math.Abs(float64(addRect.Y-delRect.Y)) > 2 {
				t.Fatalf("gitStats wrapped onto separate lines: +428 at y=%.1f, −196 at y=%.1f", addRect.Y, delRect.Y)
			}

			// Description card rests on colCanvasSubtle.
			if descRect, ok := tt.Find("PR description body on subtle canvas."); ok {
				assertPhase4FillAt(t, tt, descRect.X-6, descRect.Y+descRect.H/2, tc.theme.Resolve(colCanvasSubtle), "PR description card bg")
			} else {
				t.Fatalf("missing PR description text; texts=%v", tt.Texts())
			}

			// Switch to Activity tab and verify elevated comment card + review bar.
			if err := tt.Click("动态 1"); err != nil {
				t.Fatalf("click 动态 1: %v", err)
			}
			tt.Advance(260 * time.Millisecond)
			settleFrames(tt)

			if cmtRect, ok := tt.Find("Review comment elevated card."); ok {
				assertPhase4FillAt(t, tt, cmtRect.X-6, cmtRect.Y+cmtRect.H/2, tc.theme.Resolve(colSurfaceRaised), "PR comment card bg")
			} else {
				t.Fatalf("missing PR comment text; texts=%v", tt.Texts())
			}

			if err := tt.Click("发表评论"); err != nil {
				t.Fatalf("expand 发表评论: %v", err)
			}
			tt.Advance(260 * time.Millisecond)
			settleFrames(tt)

			assertPhase4ButtonFill(t, tt, tc.theme, "评论", colPrimaryBg, nil)
			assertPhase4ButtonFill(t, tt, tc.theme, "批准", colSecondaryBtnBg, nil)
			assertPhase4ButtonFill(t, tt, tc.theme, "要求更改", colSecondaryBtnBg, nil)

			if u := tt.Untracked(); len(u) > 0 {
				t.Fatalf("untracked reads: %v", u)
			}
		})
	}
}

func TestPhase4TerminalAndSideChatStates(t *testing.T) {
	t.Run("terminal-states", func(t *testing.T) {
		a, tt, host, _ := remoteTerminalApp(t)
		release := make(chan struct{})
		defer func() {
			select {
			case <-release:
			default:
				close(release)
			}
		}()
		host.holdOpens(release)

		openRemoteTerminal(t, tt)
		host.waitOpened(t, 0)
		tt.Advance(260 * time.Millisecond)
		settleFrames(tt)

		// Connecting state: Elevated Secondary Cancel button.
		assertPhase4ButtonFill(t, tt, LightTheme(), "取消", colSecondaryBtnBg, nil)

		// Cancel -> error/canceled state: emptyMessage + Elevated Secondary Retry button.
		if err := tt.Click("取消"); err != nil {
			t.Fatalf("click 取消: %v", err)
		}
		waitForUI(t, tt, 3*time.Second, "terminal canceled state", func() bool {
			return tt.HasText("已取消连接远程终端") && tt.HasText("重试")
		})
		// Move the pointer off the center where 取消 was clicked so 重试 is sampled in its resting state.
		tt.MoveTo(myui.Point{})
		tt.Advance(200 * time.Millisecond)
		settleFrames(tt)
		assertPhase4ButtonFill(t, tt, LightTheme(), "重试", colSecondaryBtnBg, nil)

		// Exited state bar: colCanvasSubtle background + Elevated Secondary Restart button.
		tab := terminalTab(a)
		tab.term.errText.Set("")
		tab.term.exitCode.Set(0)
		tab.term.exited.Set(true)
		settleFrames(tt)
		restartRect := assertPhase4ButtonFill(t, tt, LightTheme(), "重新打开", colSecondaryBtnBg, nil)
		assertPhase4FillAt(t, tt, restartRect.X-12, restartRect.Y+restartRect.H/2, LightTheme().Resolve(colCanvasSubtle), "terminal exited bar bg")

		if u := tt.Untracked(); len(u) > 0 {
			t.Fatalf("untracked reads: %v", u)
		}
	})

	t.Run("side-chat-retry", func(t *testing.T) {
		mc := client.NewMockClient(client.MockOptions{})
		fc := &phase4SideChatFailClient{panelTester: newPanelTester(mc)}
		app := NewApp(fc, Options{Lang: LangZH, Theme: ThemeLight})
		tt := newUITester(t, app.View, 1280, 800)
		defer tt.Close()
		settleFrames(tt)

		app.inspectorOpen.Set(true)
		settlePanelAnim(tt)
		st := app.panelSessionFor(app.activePanelScopePeek())
		st.addOrFocus(&panelTab{
			id:         "side-broken",
			kind:       tabSideChat,
			title:      myui.NewSignal("Broken Side Chat"),
			sessionID:  "broken-side-id",
			sideStatus: myui.NewSignal(client.SessionIdle),
			draftText:  myui.NewSignal(""),
		})

		waitForUI(t, tt, 3*time.Second, "side chat failure state", func() bool {
			return tt.HasText("无法加载侧边对话") && tt.HasText("重试")
		})
		tt.Advance(260 * time.Millisecond)
		settleFrames(tt)

		assertPhase4ButtonFill(t, tt, LightTheme(), "重试", colSecondaryBtnBg, nil)
		if u := tt.Untracked(); len(u) > 0 {
			t.Fatalf("untracked reads: %v", u)
		}
	})
}
