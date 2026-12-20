package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	myui "github.com/egoist/mygo/ui"
)

func makeNumberedLines(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "line %02d\n", i)
	}
	return b.String()
}

func intPtr(v int) *int { return &v }

func TestCommandCardLongOutputFoldExpandAndCopy(t *testing.T) {
	fullOut := makeNumberedLines(60)
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	row := newTranscriptRow(client.Item{
		ID: "cmd-60", TurnID: "t-1", Kind: client.ItemToolCall,
		Tool: &client.ToolCall{
			Name:     "Bash",
			Summary:  "go test -v ./...",
			Command:  "go test -v ./...",
			Output:   fullOut,
			Status:   client.ToolDone,
			ExitCode: intPtr(0),
		},
	})
	row.expanded.Set(true)

	tt := newUITester(t, func() { app.renderToolActivity(row) }, 680, 720)
	defer tt.Close()
	settleFrames(tt)

	if !tt.HasText("前面 48 行") {
		t.Fatalf("expected folded banner '前面 48 行', texts=%q", tt.Texts())
	}
	if !tt.HasText("退出码 0") {
		t.Fatalf("expected exit code '退出码 0', texts=%q", tt.Texts())
	}
	if !tt.HasText("60 行") {
		t.Fatalf("expected total line count '60 行', texts=%q", tt.Texts())
	}
	if tt.HasText("line 01") {
		t.Fatalf("expected leading line 01 to be hidden while folded, texts=%q", tt.Texts())
	}
	if !tt.HasText("line 49") || !tt.HasText("line 60") {
		t.Fatalf("expected tail lines 49..60 to be visible, texts=%q", tt.Texts())
	}

	// Copy output while folded must still copy all 60 lines verbatim.
	if err := tt.Click("复制输出"); err != nil {
		t.Fatalf("click copy output while folded: %v", err)
	}
	if got := tt.Clipboard(); got != fullOut {
		t.Fatalf("clipboard copied %d bytes, want full %d bytes", len(got), len(fullOut))
	}

	// Clicking "前面 48 行" expands the full 60 lines and removes the fold trigger.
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
}

func TestCommandCardRunningOutputDoesNotFoldUntilDone(t *testing.T) {
	fullOut := makeNumberedLines(60)
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	row := newTranscriptRow(client.Item{
		ID: "cmd-run", TurnID: "t-1", Kind: client.ItemToolCall,
		Tool: &client.ToolCall{
			Name:    "Bash",
			Summary: "go test ./...",
			Command: "go test ./...",
			Output:  fullOut,
			Status:  client.ToolRunning,
		},
	})
	row.expanded.Set(true)

	tt := newUITester(t, func() { app.renderToolActivity(row) }, 680, 720)
	defer tt.Close()
	settleFrames(tt)

	if tt.HasText("前面 48 行") {
		t.Fatalf("running command must not fold output, texts=%q", tt.Texts())
	}
	if tt.HasText("退出码") {
		t.Fatalf("running command must not show exit code, texts=%q", tt.Texts())
	}
	if !tt.HasText("line 01") || !tt.HasText("line 60") {
		t.Fatalf("running command must display full output, texts=%q", tt.Texts())
	}

	// Once completed with an exit code, output folds and exit code appears.
	row.updateTool(&client.ToolCall{
		Name:     "Bash",
		Summary:  "go test ./...",
		Command:  "go test ./...",
		Output:   fullOut,
		Status:   client.ToolDone,
		ExitCode: intPtr(0),
	})
	settleFrames(tt)
	if !tt.HasText("前面 48 行") || !tt.HasText("退出码 0") {
		t.Fatalf("expected completed command to fold and show exit code, texts=%q", tt.Texts())
	}
}

func TestCommandCardEmptyOutputAndExitCodeVariants(t *testing.T) {
	t.Run("completed empty output with exit code in ZH and EN", func(t *testing.T) {
		app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
		row := newTranscriptRow(client.Item{
			ID: "cmd-empty", TurnID: "t-1", Kind: client.ItemToolCall,
			Tool: &client.ToolCall{
				Name:     "Bash",
				Summary:  "gofmt -l internal/ui",
				Command:  "gofmt -l internal/ui",
				Output:   "",
				Status:   client.ToolDone,
				ExitCode: intPtr(0),
			},
		})
		tt := newUITester(t, func() { app.renderToolActivity(row) }, 680, 320)
		defer tt.Close()
		settleFrames(tt)

		// Empty completed command card must still be expandable on click.
		if err := tt.Click("Bash gofmt -l internal/ui"); err != nil {
			t.Fatalf("click empty command header to expand: %v", err)
		}
		settleFrames(tt)
		if !tt.HasText("没有输出") {
			t.Fatalf("expected '没有输出' for completed empty output, texts=%q", tt.Texts())
		}
		if !tt.HasText("退出码 0") {
			t.Fatalf("expected '退出码 0', texts=%q", tt.Texts())
		}
		if _, hasCopy := tt.Find("复制输出"); hasCopy {
			t.Fatalf("did not expect Copy output button when output is empty")
		}

		app.lang.Set(LangEN)
		settleFrames(tt)
		if !tt.HasText("No output") || !tt.HasText("Exit code 0") {
			t.Fatalf("expected EN 'No output' and 'Exit code 0', texts=%q", tt.Texts())
		}
	})

	t.Run("missing exit code never guesses from output text", func(t *testing.T) {
		app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
		row := newTranscriptRow(client.Item{
			ID: "cmd-no-code", TurnID: "t-1", Kind: client.ItemToolCall,
			Tool: &client.ToolCall{
				Name:    "Bash",
				Summary: "make check",
				Command: "make check",
				Output:  "exit status 1\n",
				Status:  client.ToolFailed,
			},
		})
		row.expanded.Set(true)
		tt := newUITester(t, func() { app.renderToolActivity(row) }, 680, 320)
		defer tt.Close()
		settleFrames(tt)

		if tt.HasText("退出码") {
			t.Fatalf("must not display or guess exit code when provider omitted it, texts=%q", tt.Texts())
		}
		if !tt.HasText("失败") {
			t.Fatalf("expected failed status copy '失败', texts=%q", tt.Texts())
		}
	})

	t.Run("non-zero exit code aligns with failed status copy", func(t *testing.T) {
		app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
		row := newTranscriptRow(client.Item{
			ID: "cmd-fail", TurnID: "t-1", Kind: client.ItemToolCall,
			Tool: &client.ToolCall{
				Name:     "Bash",
				Summary:  "go test ./internal/ui",
				Command:  "go test ./internal/ui",
				Output:   "FAIL\n",
				Status:   client.ToolDone,
				ExitCode: intPtr(2),
			},
		})
		row.expanded.Set(true)
		tt := newUITester(t, func() { app.renderToolActivity(row) }, 680, 320)
		defer tt.Close()
		settleFrames(tt)

		if !tt.HasText("退出码 2") {
			t.Fatalf("expected '退出码 2', texts=%q", tt.Texts())
		}
		if !tt.HasText("失败") {
			t.Fatalf("expected non-zero exit code to align with failed status copy '失败', texts=%q", tt.Texts())
		}
	})
}

func TestCommandCardFoldClickableInThemesAndMobile(t *testing.T) {
	cases := []struct {
		name  string
		theme ThemeMode
		lang  Lang
		w, h  float32
		want  string
	}{
		{name: "desktop-light-zh", theme: ThemeLight, lang: LangZH, w: 680, h: 640, want: "前面 48 行"},
		{name: "desktop-dark-en", theme: ThemeDark, lang: LangEN, w: 680, h: 640, want: "48 earlier lines"},
		{name: "mobile-light-zh", theme: ThemeLight, lang: LangZH, w: 390, h: 844, want: "前面 48 行"},
		{name: "mobile-dark-zh", theme: ThemeDark, lang: LangZH, w: 390, h: 844, want: "前面 48 行"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Theme: tc.theme, Lang: tc.lang})
			row := newTranscriptRow(client.Item{
				ID: "cmd-theme", TurnID: "turn-done", Kind: client.ItemToolCall,
				Tool: &client.ToolCall{
					Name:     "Bash",
					Summary:  "go test -v ./internal/ui",
					Command:  "go test -v ./internal/ui",
					Output:   makeNumberedLines(60),
					Status:   client.ToolDone,
					ExitCode: intPtr(0),
				},
			})
			row.expanded.Set(true)

			var tt *myui.Tester
			if tc.w < 640 {
				app.setTranscriptRows([]*transcriptRow{row})
				tt = newUITester(t, func() { app.transcriptPane(layoutMobile) }, tc.w, tc.h)
			} else {
				tt = newUITester(t, func() { app.renderToolActivity(row) }, tc.w, tc.h)
			}
			defer tt.Close()
			settleFrames(tt)

			if tc.w < 640 {
				if err := tt.Click("运行了 1 条命令"); err != nil {
					t.Fatalf("expand activity group on mobile: %v", err)
				}
				tt.Advance(300 * time.Millisecond)
				settleFrames(tt)
			}
			btn, ok := tt.Find(tc.want)
			if !ok {
				t.Fatalf("missing fold trigger %q, texts=%q", tc.want, tt.Texts())
			}
			if btn.W <= 0 || btn.H <= 0 {
				t.Fatalf("fold trigger %q has non-positive bounds: %+v", tc.want, btn)
			}
			if tc.w < 640 && btn.H < 40 {
				t.Fatalf("expected touch-friendly fold trigger height on mobile, got %.1f", btn.H)
			}
			if err := tt.Click(tc.want); err != nil {
				t.Fatalf("click fold trigger %q: %v", tc.want, err)
			}
			settleFrames(tt)
			if tt.HasText(tc.want) || !tt.HasText("line 01") {
				t.Fatalf("expected full output after clicking %q, texts=%q", tc.want, tt.Texts())
			}
		})
	}
}

func TestMockCodexSessionCommandCards(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mc, Options{Theme: ThemeLight, Lang: LangZH})
	tt := newUITester(t, app.View, 1280, 900)
	defer tt.Close()
	settleFrames(tt)

	app.selectSession(client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}, false)
	settleFrames(tt)

	if err := tt.Click("运行了 3 条命令 · 1 个失败"); err != nil {
		t.Fatalf("expand mock command group: %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)

	for _, hdr := range []string{
		"Bash go test -v ./internal/ui",
		"Bash gofmt -l internal/ui",
		"Bash go test ./internal/ui -run TestTranscriptFollow",
	} {
		if err := tt.Click(hdr); err != nil {
			t.Fatalf("expand mock command card %q: %v", hdr, err)
		}
		tt.Advance(300 * time.Millisecond)
		settleFrames(tt)
	}

	if !tt.HasText("前面 48 行") {
		t.Fatalf("expected 60-line mock command to show '前面 48 行', texts=%q", tt.Texts())
	}
	if !tt.HasText("没有输出") {
		t.Fatalf("expected empty mock command to show '没有输出', texts=%q", tt.Texts())
	}
	if !tt.HasText("退出码 0") || !tt.HasText("退出码 1") {
		t.Fatalf("expected mock commands to show '退出码 0' and '退出码 1', texts=%q", tt.Texts())
	}
	if err := tt.Click("前面 48 行"); err != nil {
		t.Fatalf("click '前面 48 行' in mock session: %v", err)
	}
	settleFrames(tt)
	if tt.HasText("前面 48 行") || !tt.HasText("TestTranscriptCase01") {
		t.Fatalf("expected mock 60-line command output to expand all lines, texts=%q", tt.Texts())
	}
}
