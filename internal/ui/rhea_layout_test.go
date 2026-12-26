package ui

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

func TestRheaDesktopSettingsNavigationAndThemeSwitch(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	var lastTheme ThemeMode = ThemeSystem
	app := NewApp(mc, Options{
		Lang:  LangZH,
		Theme: ThemeLight,
		OnThemeChange: func(m ThemeMode) {
			lastTheme = m
		},
	})
	app.visitSettings(settingsSecAppearance)

	tt := newUITester(t, app.View, 1240, 800)
	defer tt.Close()
	settleFrames(tt)

	if !tt.HasText("外观") || !tt.HasText("深色") || !tt.HasText("浅色") {
		t.Fatalf("missing appearance settings content: %v", tt.Texts())
	}

	// Switch theme via Rhea segmented choice
	if err := tt.Click("深色"); err != nil {
		t.Fatalf("click dark theme: %v", err)
	}
	settleFrames(tt)
	if app.themeMode.Peek() != ThemeDark || lastTheme != ThemeDark {
		t.Fatalf("expected ThemeDark, got signal=%v callback=%v", app.themeMode.Peek(), lastTheme)
	}

	// Visit remaining settings sections without reactive violations
	for _, sec := range []struct {
		nav  string
		want string
	}{
		{"快捷键", "回车发送"},
		{"主机", "homelab-nas"},
		{"Agent", "Codex"},
		{"项目", "添加项目"},
	} {
		if err := tt.Click(sec.nav); err != nil {
			t.Fatalf("click settings nav %q: %v", sec.nav, err)
		}
		settleFrames(tt)
		if !tt.HasText(sec.want) {
			t.Fatalf("section %q missing %q in %v", sec.nav, sec.want, tt.Texts())
		}
	}

	// Return to chat
	if err := tt.Click("返回"); err != nil {
		t.Fatalf("click back to chat: %v", err)
	}
	settleFrames(tt)
	if app.settingsOpen.Peek() {
		t.Fatal("settings stayed open after clicking back")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
}

func TestRheaTabletLayoutAndInspectorSheet(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	app := NewApp(mc, Options{Lang: LangZH, Theme: ThemeLight})

	// Tablet width (768 DIP): sidebar + main chat + bottom inspector sheet
	tt := newUITester(t, app.View, 768, 1024)
	defer tt.Close()
	tt.SetInsets(24, 0, 20, 0)
	settleFrames(tt)

	if classifyWidth(768) != layoutTablet {
		t.Fatalf("expected 768 to classify as layoutTablet")
	}

	// Open search palette as Dialog on tablet
	app.openSearchPalette()
	settleFrames(tt)
	if !tt.HasText("全部") {
		t.Fatalf("tablet search palette did not render scope tabs: %v", tt.Texts())
	}
	app.paletteOpen.Set(false)
	settleFrames(tt)

	// Open workspace inspector as bottom Sheet on tablet
	app.toggleInspector(layoutTablet)
	settleFrames(tt)
	if !app.mobileInspector.Peek() {
		t.Fatal("expected tablet inspector toggle to open mobileInspector sheet")
	}
	if !tt.HasText("变更") || !tt.HasText("主机") {
		t.Fatalf("tablet inspector sheet missing expected tabs: %v", tt.Texts())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
}

func TestRheaMobileNavigationSafeAreaAndSheets(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	app := NewApp(mc, Options{Lang: LangZH, Theme: ThemeDark})

	tt := newUITester(t, app.View, 390, 844)
	defer tt.Close()
	tt.SetInsets(59, 0, 34, 0)
	settleFrames(tt)

	// Home list shows unified sessions and top action capsule within viewport bounds
	if app.router.Path() != "/hosts" {
		t.Fatalf("expected initial mobile route /hosts, got %q", app.router.Path())
	}
	for _, label := range []string{"新建会话", "设置"} {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing mobile home button %q in %v", label, tt.Texts())
		}
		if r.X < 0 || r.X+r.W > 390 || r.Y < 0 {
			t.Fatalf("mobile home button %q out of viewport bounds: %+v", label, r)
		}
	}

	// Open Settings bottom sheet on mobile
	if err := tt.Click("设置"); err != nil {
		t.Fatalf("open mobile settings: %v", err)
	}
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	if !app.mobileSettings.Peek() || !tt.HasText("主机") {
		t.Fatalf("mobile settings sheet did not open cleanly: open=%v texts=%v", app.mobileSettings.Peek(), tt.Texts())
	}
	app.mobileSettings.Set(false)
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)

	// Navigate to /draft and back to /hosts
	if err := tt.Click("新建会话"); err != nil {
		t.Fatalf("click new session on mobile: %v", err)
	}
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	if app.router.Path() != "/draft" {
		t.Fatalf("expected /draft route, got %q", app.router.Path())
	}
	if err := tt.Click("返回"); err != nil {
		t.Fatalf("click mobile back from /draft: %v", err)
	}
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	if app.router.Path() != "/hosts" {
		t.Fatalf("expected return to /hosts, got %q", app.router.Path())
	}

	// Open a session and launch the inspector sheet
	if err := tt.Click("WSS 证书轮换与断线补齐 · codex · 空闲"); err != nil {
		t.Fatalf("open mobile session: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "mobile session route", func() bool {
		return app.router.Path() != "/hosts"
	})
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	if err := tt.Click("右侧边栏"); err != nil {
		t.Fatalf("open mobile inspector: %v", err)
	}
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	if !app.mobileInspector.Peek() || !tt.HasText("变更") {
		t.Fatalf("mobile inspector sheet did not open: open=%v texts=%v", app.mobileInspector.Peek(), tt.Texts())
	}

	// Also verify no reactive rule violations
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected owned writes: %v", w)
	}
	_ = myui.KeyEscape
}

func TestRheaApprovalDockNarrowViewportWrapping(t *testing.T) {
	const (
		longProject = "Release Engineering Quarterly Migration"
		longHost    = "build-runner-asia"
		longCmd     = "go test -race ./... && go tool mygo build -platform darwin/arm64 -skip-dmg"
		identity    = longProject + " @ " + longHost
	)
	for _, width := range []float32{320, 390} {
		for _, lang := range []Lang{LangZH, LangEN} {
			name := fmt.Sprintf("w=%.0f/lang=%d", width, lang)
			t.Run(name, func(t *testing.T) {
				mc := client.NewMockClient(client.MockOptions{})
				app := NewApp(mc, Options{Lang: lang, Theme: ThemeLight})
				realPending := app.pendingApprovalPeek()
				if realPending == nil || realPending.approval == nil {
					t.Fatal("expected mock default session to have a pending approval")
				}
				ap := *realPending.approval
				ap.WorkspaceName = longProject
				ap.HostName = longHost
				ap.Command = longCmd
				ap.Risk = client.RiskHigh
				realPending.approval = &ap
				cp := stringsFor(lang)

				tt := newUITester(t, func() {
					app.ctx = myui.Current()
					myui.Column().Style(
						s.Width(s.Fill), s.Height(s.Fill), s.Padding(14),
						s.Justify(s.End),
					).Children(app.approvalDock)
				}, width, 568)
				defer tt.Close()
				settleFrames(tt)

				cardRight := width - 14
				idRect, ok := tt.Find(identity)
				if !ok {
					t.Fatalf("missing full identity %q in %v", identity, tt.Texts())
				}
				if idRect.X < 14 || idRect.X+idRect.W > cardRight {
					t.Fatalf("identity %q overflows card right %.1f: rect=%+v", identity, cardRight, idRect)
				}
				cmdRect, ok := tt.Find(longCmd)
				if !ok {
					t.Fatalf("missing command %q in %v", longCmd, tt.Texts())
				}
				if cmdRect.X < 14 || cmdRect.X+cmdRect.W > cardRight {
					t.Fatalf("command overflows card right %.1f: rect=%+v", cardRight, cmdRect)
				}
				for _, action := range []string{cp.ApproveYes, cp.ApproveNo} {
					r, ok := tt.Find(action)
					if !ok {
						t.Fatalf("missing action button %q in %v", action, tt.Texts())
					}
					if r.X < 14 || r.X+r.W > cardRight || r.Y < 0 || r.Y+r.H > 568 {
						t.Fatalf("action button %q out of bounds: rect=%+v", action, r)
					}
				}

				// Offline host must disable approval actions and block keyboard approval.
				setHostConn := func(state client.ConnState) {
					hosts := slices.Clone(app.hosts.Peek())
					for i := range hosts {
						hosts[i].ConnState = state
					}
					app.hosts.Set(hosts)
					settleFrames(tt)
				}
				setHostConn(client.ConnOffline)
				_ = tt.Click(cp.ApproveYes)
				settleFrames(tt)
				if app.approveAction(true) {
					t.Fatal("offline host accepted keyboard approval")
				}
				if app.pendingApprovalPeek() == nil {
					t.Fatal("offline approval unexpectedly resolved")
				}

				// Reconnecting: unfocused '1' does nothing, focused card '1' approves.
				setHostConn(client.ConnConnected)
				tt.Key(0, myui.Key1)
				settleFrames(tt)
				if app.pendingApprovalPeek() == nil {
					t.Fatal("unfocused key 1 unexpectedly resolved approval")
				}
				if err := tt.Focus(cp.ApproveYes); err != nil {
					t.Fatalf("focus ApproveYes: %v", err)
				}
				settleFrames(tt)
				tt.Key(0, myui.Key1)
				waitForUI(t, tt, time.Second, "approval resolved", func() bool {
					_, items, _, err := mc.SessionDetail(app.activeKey.Peek())
					if err != nil {
						return false
					}
					for _, it := range items {
						if it.Approval != nil && it.Approval.ID == ap.ID {
							return it.Approval.Decision == client.ApprovalApproved
						}
					}
					return false
				})

				if u := tt.Untracked(); len(u) > 0 {
					t.Fatalf("unexpected untracked reads: %v", u)
				}
				if w := tt.OwnedWrites(); len(w) > 0 {
					t.Fatalf("unexpected owned writes: %v", w)
				}
			})
		}
	}
}

func TestRheaProjectTrustDockNarrowViewportWrapping(t *testing.T) {
	const (
		longProject = "Release Engineering Quarterly Migration"
		longHost    = "build-runner-asia"
		longPath    = "/Users/ci/worktrees/release-engineering-quarterly-migration/services/gateway"
		identity    = longProject + " @ " + longHost
	)
	for _, width := range []float32{320, 390} {
		for _, lang := range []Lang{LangZH, LangEN} {
			name := fmt.Sprintf("w=%.0f/lang=%d", width, lang)
			t.Run(name, func(t *testing.T) {
				mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
				app := NewApp(mc, Options{Lang: lang, Theme: ThemeLight})
				hostID := app.activeHost.Peek()
				wss := app.workspacesByH.Peek()[hostID]
				if len(wss) == 0 {
					t.Fatal("expected at least one mock workspace")
				}
				app.projectTrustAsk.Set(projectTrustAsk{
					HostID:      hostID,
					HostName:    longHost,
					WorkspaceID: wss[0].ID,
					Name:        longProject,
					Path:        longPath,
					Found:       "Found 2 Pi project configs: .pi/skills · .pi/mcp.json",
				})

				tt := newUITester(t, func() {
					app.ctx = myui.Current()
					myui.Column().Style(
						s.Width(s.Fill), s.Height(s.Fill), s.Padding(14),
						s.Justify(s.End),
					).Children(func() {
						myui.Button("Outside focus")
						app.projectTrustDock()
					})
				}, width, 568)
				defer tt.Close()
				settleFrames(tt)

				cardRight := width - 14
				idRect, ok := tt.Find(identity)
				if !ok {
					t.Fatalf("missing full identity %q in %v", identity, tt.Texts())
				}
				if idRect.X < 14 || idRect.X+idRect.W > cardRight {
					t.Fatalf("trust identity %q overflows card right %.1f: rect=%+v", identity, cardRight, idRect)
				}
				pathRect, ok := tt.Find(longPath)
				if !ok {
					t.Fatalf("missing path %q in %v", longPath, tt.Texts())
				}
				if pathRect.X < 14 || pathRect.X+pathRect.W > cardRight {
					t.Fatalf("trust path overflows card right %.1f: rect=%+v", cardRight, pathRect)
				}
				for _, action := range []string{trustAndSend[lang], trustSendWithout[lang]} {
					r, ok := tt.Find(action)
					if !ok {
						t.Fatalf("missing trust action %q in %v", action, tt.Texts())
					}
					if r.X < 14 || r.X+r.W > cardRight || r.Y < 0 || r.Y+r.H > 568 {
						t.Fatalf("trust action %q out of bounds: rect=%+v", action, r)
					}
				}

				// Offline host disables trust actions and blocks keyboard shortcut.
				setHostConn := func(state client.ConnState) {
					hosts := slices.Clone(app.hosts.Peek())
					for i := range hosts {
						hosts[i].ConnState = state
					}
					app.hosts.Set(hosts)
					settleFrames(tt)
				}
				setHostConn(client.ConnOffline)
				_ = tt.Click(trustAndSend[lang])
				settleFrames(tt)
				if app.approveAction(true) {
					t.Fatal("offline host accepted keyboard project trust")
				}
				if app.projectTrustAsk.Peek() == (projectTrustAsk{}) {
					t.Fatal("offline project trust ask cleared unexpectedly")
				}

				// Online host: projectTrustDock auto-focuses on mount/reconnect; moving focus
				// outside it ensures unmodified '2' does nothing, while focusing the card lets '2' decline & send without.
				setHostConn(client.ConnConnected)
				if err := tt.Focus("Outside focus"); err != nil {
					t.Fatalf("focus outside control: %v", err)
				}
				settleFrames(tt)
				tt.Key(0, myui.Key2)
				settleFrames(tt)
				if app.projectTrustAsk.Peek() == (projectTrustAsk{}) {
					t.Fatal("unfocused key 2 unexpectedly resolved project trust")
				}
				for _, w := range mc.Workspaces(hostID) {
					if w.ID == wss[0].ID && w.PiTrust != "" {
						t.Fatalf("unfocused key 2 unexpectedly updated project trust to %q", w.PiTrust)
					}
				}
				if err := tt.Focus(trustAndSend[lang]); err != nil {
					t.Fatalf("focus trustAndSend: %v", err)
				}
				settleFrames(tt)
				tt.Key(0, myui.Key2)
				waitForUI(t, tt, 2*time.Second, "trust resolved", func() bool {
					return app.projectTrustAsk.Peek() == (projectTrustAsk{})
				})
				var gotTrust protocol.ProjectTrust
				for _, w := range mc.Workspaces(hostID) {
					if w.ID == wss[0].ID {
						gotTrust = w.PiTrust
					}
				}
				if gotTrust != protocol.ProjectTrustDeclined {
					t.Fatalf("expected declined trust after key 2, got %q", gotTrust)
				}

				if u := tt.Untracked(); len(u) > 0 {
					t.Fatalf("unexpected untracked reads: %v", u)
				}
				if w := tt.OwnedWrites(); len(w) > 0 {
					t.Fatalf("unexpected owned writes: %v", w)
				}
			})
		}
	}
}

func TestRheaTranscriptApprovalRecordNarrowBounds(t *testing.T) {
	const longCmd = "go test -race ./... && go tool mygo build -platform darwin/arm64 -skip-dmg"
	for _, width := range []float32{320, 390} {
		for _, lang := range []Lang{LangEN, LangZH} {
			for _, risk := range []client.ApprovalRisk{client.RiskMedium, client.RiskHigh} {
				name := fmt.Sprintf("w=%.0f/lang=%d/risk=%s", width, lang, risk)
				t.Run(name, func(t *testing.T) {
					mc := client.NewMockClient(client.MockOptions{})
					app := NewApp(mc, Options{Lang: lang, Theme: ThemeLight})
					row := newTranscriptRow(client.Item{
						ID:   "ap-rec-1",
						Kind: client.ItemApproval,
						Approval: &client.Approval{
							ID:       "ap-rec-1",
							Command:  longCmd,
							Risk:     risk,
							Decision: client.ApprovalPending,
						},
					})
					cp := stringsFor(lang)
					riskSummary := cp.ApprovalRequired + " · " + cp.RiskMedium
					if risk == client.RiskHigh {
						riskSummary = cp.ApprovalRequired + " · " + cp.RiskHigh
					}

					tt := newUITester(t, func() {
						app.ctx = myui.Current()
						myui.Column().Style(s.Width(s.Fill), s.Padding(14)).Children(func() {
							app.renderApprovalRecord(row)
						})
					}, width, 568)
					defer tt.Close()
					settleFrames(tt)

					cardRight := width - 14
					for _, label := range []string{cp.AwaitingDecision, riskSummary, longCmd} {
						r, ok := tt.Find(label)
						if !ok {
							t.Fatalf("missing %q in %v", label, tt.Texts())
						}
						if r.X < 14 || r.X+r.W > cardRight {
							t.Fatalf("%q overflows card right %.1f: rect=%+v", label, cardRight, r)
						}
					}

					if u := tt.Untracked(); len(u) > 0 {
						t.Fatalf("unexpected untracked reads: %v", u)
					}
					if w := tt.OwnedWrites(); len(w) > 0 {
						t.Fatalf("unexpected owned writes: %v", w)
					}
				})
			}
		}
	}
}

func TestRheaPanelLoadingSkeletonBounds(t *testing.T) {
	const label = "正在加载提交历史…"
	for _, tc := range []struct {
		name   string
		width  float32
		height float32
	}{
		{"panel", 480, 320},
		{"narrow", 160, 196},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tt := newUITester(t, func() {
				myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					panelLoading(label)
				})
			}, tc.width, tc.height)
			defer tt.Close()
			settleFrames(tt)

			r, ok := tt.Find(label)
			if !ok {
				t.Fatalf("missing loading label %q in %v", label, tt.Texts())
			}
			if r.X < 0 || r.X+r.W > tc.width || r.Y < 0 || r.Y+r.H > tc.height {
				t.Fatalf("loading label out of bounds %.0fx%.0f: rect=%+v", tc.width, tc.height, r)
			}
			if u := tt.Untracked(); len(u) > 0 {
				t.Fatalf("unexpected untracked reads: %v", u)
			}
			if w := tt.OwnedWrites(); len(w) > 0 {
				t.Fatalf("unexpected owned writes: %v", w)
			}
		})
	}
}
