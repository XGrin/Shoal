package ui

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	myui "github.com/egoist/mygo/ui"
)

func TestNonCommandToolCardLongOutputFoldExpandAndCopy(t *testing.T) {
	fullOut := makeNumberedLines(60)
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	row := newTranscriptRow(client.Item{
		ID: "read-60", TurnID: "t-1", Kind: client.ItemToolCall,
		Tool: &client.ToolCall{
			Name:     "Read",
			Summary:  "internal/ui/transcript.go",
			FilePath: "internal/ui/transcript.go",
			Output:   fullOut,
			Status:   client.ToolDone,
			Duration: "120ms",
		},
	})
	row.expanded.Set(true)

	tt := newUITester(t, func() { app.renderToolActivity(row) }, 680, 720)
	defer tt.Close()
	settleFrames(tt)

	if !tt.HasText("前面 48 行") {
		t.Fatalf("expected folded banner '前面 48 行', texts=%q", tt.Texts())
	}
	if !tt.HasText("60 行") {
		t.Fatalf("expected total line count '60 行', texts=%q", tt.Texts())
	}
	if tt.HasText("退出码") {
		t.Fatalf("non-command tool must not show exit code, texts=%q", tt.Texts())
	}
	if tt.HasText("line 01") {
		t.Fatalf("expected leading line 01 to be hidden while folded, texts=%q", tt.Texts())
	}
	if !tt.HasText("line 49") || !tt.HasText("line 60") {
		t.Fatalf("expected tail lines 49..60 to be visible, texts=%q", tt.Texts())
	}

	// Copy output while folded must copy all 60 lines verbatim and show copied feedback.
	if err := tt.Click("复制输出"); err != nil {
		t.Fatalf("click copy output while folded: %v", err)
	}
	settleFrames(tt)
	if got := tt.Clipboard(); got != fullOut {
		t.Fatalf("clipboard copied %d bytes, want full %d bytes", len(got), len(fullOut))
	}
	if !tt.HasText("已复制") {
		t.Fatalf("expected copied feedback '已复制', texts=%q", tt.Texts())
	}

	// Clicking "前面 48 行" expands all 60 lines and removes the fold trigger.
	if err := tt.Click("前面 48 行"); err != nil {
		t.Fatalf("click fold trigger: %v", err)
	}
	settleFrames(tt)
	if tt.HasText("前面 48 行") {
		t.Fatalf("expected fold trigger to disappear after expanding, texts=%q", tt.Texts())
	}
	if !tt.HasText("line 01") || !tt.HasText("line 60") {
		t.Fatalf("expected all 60 lines to be visible after expanding, texts=%q", tt.Texts())
	}

	app.lang.Set(LangEN)
	settleFrames(tt)
	if !tt.HasText("60 lines") {
		t.Fatalf("expected EN total line count '60 lines', texts=%q", tt.Texts())
	}
}

func TestNonCommandToolCardShortOutputAndRunningStreaming(t *testing.T) {
	t.Run("short output up to 12 lines shows directly with footer and copy", func(t *testing.T) {
		shortOut := makeNumberedLines(5)
		app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
		row := newTranscriptRow(client.Item{
			ID: "search-5", TurnID: "t-1", Kind: client.ItemToolCall,
			Tool: &client.ToolCall{
				Name:    "Grep",
				Summary: "renderToolActivity",
				Output:  shortOut,
				Status:  client.ToolDone,
			},
		})
		row.expanded.Set(true)

		tt := newUITester(t, func() { app.renderToolActivity(row) }, 680, 400)
		defer tt.Close()
		settleFrames(tt)

		if tt.HasText("前面") {
			t.Fatalf("short output must not fold, texts=%q", tt.Texts())
		}
		if !tt.HasText("line 01") || !tt.HasText("line 05") || !tt.HasText("5 行") {
			t.Fatalf("expected all 5 lines and line count, texts=%q", tt.Texts())
		}
		if err := tt.Click("复制输出"); err != nil {
			t.Fatalf("click copy output: %v", err)
		}
		if got := tt.Clipboard(); got != shortOut {
			t.Fatalf("clipboard=%q, want %q", got, shortOut)
		}
	})

	t.Run("running non-command tool stays unfolded until done", func(t *testing.T) {
		fullOut := makeNumberedLines(30)
		app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
		row := newTranscriptRow(client.Item{
			ID: "mcp-run", TurnID: "t-1", Kind: client.ItemToolCall,
			Tool: &client.ToolCall{
				Name:    "mcp_query",
				Summary: "fetch docs",
				Output:  fullOut,
				Status:  client.ToolRunning,
			},
		})
		row.expanded.Set(true)

		tt := newUITester(t, func() { app.renderToolActivity(row) }, 680, 720)
		defer tt.Close()
		settleFrames(tt)

		if tt.HasText("前面 18 行") {
			t.Fatalf("running non-command tool must not fold output, texts=%q", tt.Texts())
		}
		if !tt.HasText("line 01") || !tt.HasText("line 30") {
			t.Fatalf("running non-command tool must display full output, texts=%q", tt.Texts())
		}

		row.updateTool(&client.ToolCall{
			Name:    "mcp_query",
			Summary: "fetch docs",
			Output:  fullOut,
			Status:  client.ToolDone,
		})
		settleFrames(tt)
		if !tt.HasText("前面 18 行") || !tt.HasText("30 行") {
			t.Fatalf("completed non-command tool must fold to tail 12 lines, texts=%q", tt.Texts())
		}
	})
}

func TestToolCardWorkspaceFilePathClickAndFallback(t *testing.T) {
	t.Run("workspace file opens Files tab on desktop", func(t *testing.T) {
		pt := newPanelTester(client.NewMockClient(client.MockOptions{}))
		app := NewApp(pt, Options{Theme: ThemeLight, Lang: LangZH})
		tt := newUITester(t, app.View, 1280, 900)
		defer tt.Close()
		settleFrames(tt)
		editsSessionPointsTo(t, tt, app, false)

		row := toolRow("r-ws", "t1", client.ToolCall{
			Name:     "Read",
			Summary:  turnEditsRoot + "/internal/ui/transcript.go",
			FilePath: turnEditsRoot + "/internal/ui/transcript.go",
			Output:   makeNumberedLines(20),
			Status:   client.ToolDone,
		})
		row.expanded.Set(true)
		app.setTranscriptRows([]*transcriptRow{row})
		settleFrames(tt)
		if err := tt.Click("读取了 transcript.go"); err != nil {
			t.Fatalf("expand activity group: %v", err)
		}
		tt.Advance(300 * time.Millisecond)
		settleFrames(tt)

		if _, ok := tt.AccessByRole(myui.RoleButton, "internal/ui/transcript.go"); !ok {
			t.Fatalf("workspace file path must be a focusable button; texts=%q", tt.Texts())
		}
		if err := tt.Click("internal/ui/transcript.go"); err != nil {
			t.Fatalf("click workspace file path: %v", err)
		}
		waitForUI(t, tt, 2*time.Second, "Files tab read request", func() bool {
			return repoReadRequest(pt, "internal/ui/transcript.go")
		})
		if !app.inspectorOpen.Peek() {
			t.Fatal("clicking workspace file path must open the desktop inspector")
		}
	})

	t.Run("workspace file opens mobile inspector on mobile", func(t *testing.T) {
		pt := newPanelTester(client.NewMockClient(client.MockOptions{}))
		app := NewApp(pt, Options{Theme: ThemeLight, Lang: LangZH})
		tt := newUITester(t, app.View, 390, 844)
		defer tt.Close()
		tt.SetInsets(59, 0, 34, 0)
		settleFrames(tt)
		editsSessionPointsTo(t, tt, app, true)

		row := toolRow("r-mob", "t1", client.ToolCall{
			Name:     "Read",
			Summary:  "internal/ui/transcript.go",
			FilePath: "internal/ui/transcript.go",
			Output:   makeNumberedLines(15),
			Status:   client.ToolDone,
		})
		row.expanded.Set(true)
		app.setTranscriptRows([]*transcriptRow{row})
		settleFrames(tt)
		if err := tt.Click("读取了 transcript.go"); err != nil {
			t.Fatalf("expand activity group on mobile: %v", err)
		}
		tt.Advance(300 * time.Millisecond)
		settleFrames(tt)

		if err := tt.Click("internal/ui/transcript.go"); err != nil {
			t.Fatalf("click workspace file path on mobile: %v", err)
		}
		waitForUI(t, tt, 2*time.Second, "Files tab read request", func() bool {
			return repoReadRequest(pt, "internal/ui/transcript.go")
		})
		if !app.mobileInspector.Peek() {
			t.Fatal("clicking workspace file path must open the mobile inspector")
		}
	})

	t.Run("outside workspace path falls back to static selectable text", func(t *testing.T) {
		pt := newPanelTester(client.NewMockClient(client.MockOptions{}))
		app := NewApp(pt, Options{Theme: ThemeLight, Lang: LangEN})
		tt := newUITester(t, app.View, 1280, 900)
		defer tt.Close()
		settleFrames(tt)
		editsSessionPointsTo(t, tt, app, false)

		row := toolRow("r-out", "t1", client.ToolCall{
			Name:     "Read",
			Summary:  "/etc/hosts",
			FilePath: "/etc/hosts",
			Output:   "127.0.0.1 localhost\n",
			Status:   client.ToolDone,
		})
		row.expanded.Set(true)
		app.setTranscriptRows([]*transcriptRow{row})
		settleFrames(tt)
		if err := tt.Click("Read hosts"); err != nil {
			t.Fatalf("expand activity group: %v", err)
		}
		tt.Advance(300 * time.Millisecond)
		settleFrames(tt)

		assertPlainFileRow(t, tt, "/etc/hosts")
		if err := tt.Click("/etc/hosts"); err != nil {
			t.Fatalf("click outside file: %v", err)
		}
		settleFrames(tt)
		if len(pt.repoReqs) != 0 || app.inspectorOpen.Peek() {
			t.Fatalf("outside workspace path must not open inspector: reqs=%v inspector=%v", pt.repoReqs, app.inspectorOpen.Peek())
		}
	})

	t.Run("non-repository client falls back to static selectable text", func(t *testing.T) {
		app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Theme: ThemeLight, Lang: LangZH})
		row := toolRow("r-norepo", "t1", client.ToolCall{
			Name:     "Read",
			Summary:  "internal/ui/transcript.go",
			FilePath: "internal/ui/transcript.go",
			Output:   "package ui\n",
			Status:   client.ToolDone,
		})
		row.expanded.Set(true)

		tt := newUITester(t, func() { app.renderToolActivity(row) }, 680, 400)
		defer tt.Close()
		settleFrames(tt)

		assertPlainFileRow(t, tt, "internal/ui/transcript.go")
	})
}

func TestApprovalRecordCompactExpandCopyAndCollapse(t *testing.T) {
	longCmd := "git reset --hard origin/main && go test ./internal/ui -run TestTranscriptToolActivity && go tool mygo vet ./internal/ui"
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Theme: ThemeLight, Lang: LangZH})
	row := newTranscriptRow(client.Item{
		ID: "ap-hist", TurnID: "t-1", Kind: client.ItemApproval,
		Approval: &client.Approval{
			ID:       "ap-1",
			Command:  longCmd,
			Risk:     client.RiskHigh,
			Decision: client.ApprovalApproved,
		},
	})
	if row.expanded == nil {
		t.Fatal("expected newTranscriptRow to initialize expanded signal for ItemApproval")
	}
	if row.expanded.Peek() {
		t.Fatal("expected historical approval record to start collapsed")
	}

	tt := newUITester(t, func() { app.renderApprovalRecord(row) }, 680, 400)
	defer tt.Close()
	settleFrames(tt)

	if !tt.HasText("已允许") || !tt.HasText("等待审批 · 高风险") {
		t.Fatalf("expected compact approval badge and risk label, texts=%q", tt.Texts())
	}
	if btn, ok := tt.AccessByRole(myui.RoleButton, "等待审批 · 高风险"); !ok || btn.Expanded {
		t.Fatalf("approval header initially: ok=%v expanded=%v, want false", ok, btn.Expanded)
	}

	// Copy button copies full command verbatim without expanding.
	if err := tt.Click("复制命令"); err != nil {
		t.Fatalf("click copy command button: %v", err)
	}
	settleFrames(tt)
	if got := tt.Clipboard(); got != longCmd {
		t.Fatalf("clipboard=%q, want %q", got, longCmd)
	}
	if row.expanded.Peek() {
		t.Fatal("clicking copy button must not expand the approval record")
	}

	// Click header to expand multi-line command view.
	if err := tt.Click("等待审批 · 高风险"); err != nil {
		t.Fatalf("click approval header to expand: %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if !row.expanded.Peek() {
		t.Fatal("expected approval record to expand on header click")
	}
	if btn, ok := tt.AccessByRole(myui.RoleButton, "等待审批 · 高风险"); !ok || !btn.Expanded {
		t.Fatalf("approval header after expand: ok=%v expanded=%v, want true", ok, btn.Expanded)
	}
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), longCmd) {
		t.Fatalf("expected full command visible when expanded, texts=%q", tt.Texts())
	}

	// Click header again to collapse.
	if err := tt.Click("等待审批 · 高风险"); err != nil {
		t.Fatalf("click approval header to collapse: %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if row.expanded.Peek() {
		t.Fatal("expected approval record to collapse on second header click")
	}
	if btn, ok := tt.AccessByRole(myui.RoleButton, "等待审批 · 高风险"); !ok || btn.Expanded {
		t.Fatalf("approval header after collapse: ok=%v expanded=%v, want false", ok, btn.Expanded)
	}
}

func TestApprovalRecordThemesAndMobileViewports(t *testing.T) {
	cases := []struct {
		name      string
		theme     ThemeMode
		lang      Lang
		w, h      float32
		riskLabel string
		copyLabel string
	}{
		{name: "desktop-light-zh", theme: ThemeLight, lang: LangZH, w: 680, h: 480, riskLabel: "等待审批 · 高风险", copyLabel: "复制命令"},
		{name: "desktop-dark-en", theme: ThemeDark, lang: LangEN, w: 680, h: 480, riskLabel: "Approval · High risk", copyLabel: "Copy"},
		{name: "mobile-light-zh", theme: ThemeLight, lang: LangZH, w: 390, h: 640, riskLabel: "等待审批 · 高风险", copyLabel: "复制命令"},
		{name: "mobile-dark-en", theme: ThemeDark, lang: LangEN, w: 390, h: 640, riskLabel: "Approval · High risk", copyLabel: "Copy"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Theme: tc.theme, Lang: tc.lang})
			cmd := "rm -rf /tmp/shoal-demo && git status --short"
			row := newTranscriptRow(client.Item{
				ID: "ap-vp", TurnID: "t-1", Kind: client.ItemApproval,
				Approval: &client.Approval{
					ID:       "ap-vp",
					Command:  cmd,
					Risk:     client.RiskHigh,
					Decision: client.ApprovalDenied,
				},
			})

			var tt *myui.Tester
			if tc.w < 640 {
				app.setTranscriptRows([]*transcriptRow{row})
				tt = newUITester(t, func() { app.transcriptPane(layoutMobile) }, tc.w, tc.h)
			} else {
				tt = newUITester(t, func() { app.renderApprovalRecord(row) }, tc.w, tc.h)
			}
			defer tt.Close()
			settleFrames(tt)

			if err := tt.Click(tc.copyLabel); err != nil {
				t.Fatalf("click copy button %q: %v", tc.copyLabel, err)
			}
			if got := tt.Clipboard(); got != cmd {
				t.Fatalf("clipboard=%q, want %q", got, cmd)
			}
			if err := tt.Click(tc.riskLabel); err != nil {
				t.Fatalf("click approval header %q: %v", tc.riskLabel, err)
			}
			tt.Advance(300 * time.Millisecond)
			settleFrames(tt)
			if !row.expanded.Peek() {
				t.Fatal("expected approval record to expand")
			}
		})
	}
}

func TestToolAndApprovalCardVisualScreenshots(t *testing.T) {
	outDir := os.Getenv("SHOAL_TOOL_CARD_SHOT_DIR")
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

	buildRows := func() []*transcriptRow {
		readRow := toolRow("r-shot", "t1", client.ToolCall{
			Name:     "Read",
			Summary:  "internal/ui/transcript.go",
			FilePath: "internal/ui/transcript.go",
			Output:   makeNumberedLines(60),
			Status:   client.ToolDone,
			Duration: "120ms",
		})
		readRow.expanded.Set(true)
		apExpanded := newTranscriptRow(client.Item{
			ID: "ap-shot-open", TurnID: "t1", Kind: client.ItemApproval,
			Approval: &client.Approval{
				ID:       "ap-shot-open",
				Command:  "git reset --hard origin/main && go test ./internal/ui -run TestTranscriptToolActivity",
				Risk:     client.RiskHigh,
				Decision: client.ApprovalApproved,
			},
		})
		apExpanded.expanded.Set(true)
		apCompact := newTranscriptRow(client.Item{
			ID: "ap-shot-compact", TurnID: "t1", Kind: client.ItemApproval,
			Approval: &client.Approval{
				ID:       "ap-shot-compact",
				Command:  "git push origin main --force-with-lease",
				Risk:     client.RiskHigh,
				Decision: client.ApprovalDenied,
			},
		})
		return []*transcriptRow{
			newTranscriptRow(client.Item{ID: "u1", TurnID: "t1", Kind: client.ItemUserMessage, Markdown: "Check internal/ui/transcript.go tool card and approval records."}),
			readRow,
			apExpanded,
			apCompact,
		}
	}

	for _, tc := range []struct {
		name  string
		theme ThemeMode
		w, h  float32
		mob   bool
	}{
		{name: "desktop-light.png", theme: ThemeLight, w: 1280, h: 860, mob: false},
		{name: "desktop-dark.png", theme: ThemeDark, w: 1280, h: 860, mob: false},
		{name: "mobile-light.png", theme: ThemeLight, w: 390, h: 844, mob: true},
	} {
		pt := newPanelTester(client.NewMockClient(client.MockOptions{}))
		app := NewApp(pt, Options{Theme: tc.theme, Lang: LangEN})
		tt := newUITester(t, app.View, tc.w, tc.h)
		if tc.mob {
			tt.SetInsets(59, 0, 34, 0)
		}
		settleFrames(tt)
		editsSessionPointsTo(t, tt, app, tc.mob)
		app.setTranscriptRows(buildRows())
		settleFrames(tt)
		if err := tt.Click("Read transcript.go"); err != nil {
			t.Fatalf("%s expand activity group: %v", tc.name, err)
		}
		tt.Advance(300 * time.Millisecond)
		settleFrames(tt)
		if !tc.mob {
			if err := tt.Click("internal/ui/transcript.go"); err != nil {
				t.Fatalf("%s click workspace file: %v", tc.name, err)
			}
			waitForUI(t, tt, 2*time.Second, "Files tab read request", func() bool {
				return repoReadRequest(pt, "internal/ui/transcript.go")
			})
			tt.Advance(300 * time.Millisecond)
			settleFrames(tt)
		}
		saveShot(tc.name, tt)
		if tc.name == "desktop-light.png" {
			if err := tt.Click("Approval · High risk"); err != nil {
				t.Fatalf("%s expand approval record: %v", tc.name, err)
			}
			tt.Advance(300 * time.Millisecond)
			settleFrames(tt)
			saveShot("desktop-light-approval-expanded.png", tt)
		}
		tt.Close()
	}
}
