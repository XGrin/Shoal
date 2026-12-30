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
)

func toolRow(id, turn string, tc client.ToolCall) *transcriptRow {
	return newTranscriptRow(client.Item{ID: id, TurnID: turn, Kind: client.ItemToolCall, Tool: &tc})
}

func thoughtRow(id, turn string, durationMS int64) *transcriptRow {
	return newTranscriptRow(client.Item{ID: id, TurnID: turn, Kind: client.ItemThinking, Markdown: "Thinking…", DurationMS: durationMS})
}

func readTool(file string) client.ToolCall {
	return client.ToolCall{Name: "Read", FilePath: file, Status: client.ToolDone}
}

func bashTool(command string) client.ToolCall {
	return client.ToolCall{Name: "Bash", Command: command, Status: client.ToolDone}
}

func editTool(file string, added *int) client.ToolCall {
	return client.ToolCall{Name: "Edit", FilePath: file, AddedLines: added, Status: client.ToolDone}
}

func TestActivitySummaryByToolClass(t *testing.T) {
	cases := []struct {
		name string
		rows []*transcriptRow
		zh   string
		en   string
	}{
		{
			name: "three reads four commands one edit",
			rows: []*transcriptRow{
				toolRow("r1", "t", readTool("internal/ui/a.go")),
				toolRow("r2", "t", readTool("internal/ui/b.go")),
				toolRow("r3", "t", readTool("internal/ui/c.go")),
				toolRow("c1", "t", bashTool("go build ./...")),
				toolRow("c2", "t", bashTool("go vet ./...")),
				toolRow("c3", "t", bashTool("go test ./...")),
				toolRow("c4", "t", bashTool("gofmt -l cmd internal")),
				toolRow("e1", "t", editTool("internal/ui/c.go", intPtr(12))),
			},
			zh: "读取了 a.go、b.go 及另外 1 个文件 · 运行了 4 条命令 · 编辑了 1 个文件",
			en: "Read a.go, b.go and 1 more file · Ran 4 commands · Edited 1 file",
		},
		{
			name: "one read",
			rows: []*transcriptRow{toolRow("r1", "t", readTool("internal/ui/a.go"))},
			zh:   "读取了 a.go",
			en:   "Read a.go",
		},
		{
			name: "two reads",
			rows: []*transcriptRow{toolRow("r1", "t", readTool("a.go")), toolRow("r2", "t", readTool("b.go"))},
			zh:   "读取了 a.go、b.go",
			en:   "Read a.go and b.go",
		},
		{
			name: "five reads name two",
			rows: []*transcriptRow{
				toolRow("r1", "t", readTool("a.go")), toolRow("r2", "t", readTool("b.go")), toolRow("r3", "t", readTool("c.go")),
				toolRow("r4", "t", readTool("d.go")), toolRow("r5", "t", readTool("e.go")),
			},
			zh: "读取了 a.go、b.go 及另外 3 个文件",
			en: "Read a.go, b.go and 3 more files",
		},
		{
			name: "a file read twice counts once",
			rows: []*transcriptRow{toolRow("r1", "t", readTool("a.go")), toolRow("r2", "t", readTool("a.go")), toolRow("r3", "t", readTool("b.go"))},
			zh:   "读取了 a.go、b.go",
			en:   "Read a.go and b.go",
		},
		{
			name: "a read that named no file still counts",
			rows: []*transcriptRow{
				toolRow("r1", "t", client.ToolCall{Name: "Read", Status: client.ToolDone}),
				toolRow("r2", "t", client.ToolCall{Name: "custom", Category: "read", Status: client.ToolDone}),
			},
			zh: "读取了 2 个文件",
			en: "Read 2 files",
		},
		{
			name: "reads that named no file count past the named ones",
			rows: []*transcriptRow{
				toolRow("r1", "t", readTool("a.go")), toolRow("r2", "t", readTool("b.go")),
				toolRow("r3", "t", client.ToolCall{Name: "Read", Status: client.ToolDone}),
			},
			zh: "读取了 a.go、b.go 及另外 1 个文件",
			en: "Read a.go, b.go and 1 more file",
		},
		{
			name: "an edit that named no file still counts",
			rows: []*transcriptRow{
				toolRow("e1", "t", client.ToolCall{Name: "apply_patch", Status: client.ToolDone}),
				toolRow("e2", "t", client.ToolCall{Name: "custom", Category: "edit", Status: client.ToolDone}),
			},
			zh: "编辑了 2 个文件",
			en: "Edited 2 files",
		},
		{
			name: "a failed edit that named no file only counts as failed",
			rows: []*transcriptRow{
				toolRow("e1", "t", client.ToolCall{Name: "apply_patch", Status: client.ToolFailed}),
			},
			zh: "1 个失败",
			en: "1 failed",
		},
		{
			name: "resolved approvals alone",
			rows: []*transcriptRow{
				newTranscriptRow(client.Item{ID: "ap1", TurnID: "t", Kind: client.ItemApproval, Approval: &client.Approval{ID: "a1", Command: "ls", Decision: client.ApprovalApproved}}),
				newTranscriptRow(client.Item{ID: "ap2", TurnID: "t", Kind: client.ItemApproval, Approval: &client.Approval{ID: "a2", Command: "rm", Decision: client.ApprovalDenied}}),
				newTranscriptRow(client.Item{ID: "ap3", TurnID: "t", Kind: client.ItemApproval, Approval: &client.Approval{ID: "a3", Command: "make", Decision: client.ApprovalExpired}}),
				newTranscriptRow(client.Item{ID: "ap4", TurnID: "t", Kind: client.ItemApproval, Approval: &client.Approval{ID: "a4", Command: "go test", Decision: client.ApprovalApproved}}),
				newTranscriptRow(client.Item{ID: "ap5", TurnID: "t", Kind: client.ItemApproval, Approval: &client.Approval{ID: "a5", Command: "git status", Decision: client.ApprovalApproved}}),
			},
			zh: "5 条已处理审批",
			en: "5 resolved approvals",
		},
		{
			name: "one resolved approval with reads and commands",
			rows: []*transcriptRow{
				toolRow("r1", "t", readTool("Makefile")),
				toolRow("c1", "t", bashTool("go test ./...")),
				newTranscriptRow(client.Item{ID: "ap1", TurnID: "t", Kind: client.ItemApproval, Approval: &client.Approval{ID: "a1", Command: "go test ./...", Decision: client.ApprovalApproved}}),
			},
			zh: "读取了 Makefile · 运行了 1 条命令 · 1 条已处理审批",
			en: "Read Makefile · Ran 1 command · 1 resolved approval",
		},
		{
			name: "resolved approvals stay visible past three tool classes",
			rows: []*transcriptRow{
				toolRow("r1", "t", readTool("a.go")),
				toolRow("c1", "t", bashTool("go test")),
				toolRow("e1", "t", editTool("a.go", intPtr(2))),
				toolRow("s1", "t", client.ToolCall{Name: "Grep", Status: client.ToolDone}),
				newTranscriptRow(client.Item{ID: "ap1", TurnID: "t", Kind: client.ItemApproval, Approval: &client.Approval{ID: "a1", Command: "go test", Decision: client.ApprovalApproved}}),
				newTranscriptRow(client.Item{ID: "ap2", TurnID: "t", Kind: client.ItemApproval, Approval: &client.Approval{ID: "a2", Command: "rm -rf dist", Decision: client.ApprovalDenied}}),
			},
			zh: "读取了 a.go · 运行了 1 条命令 · 编辑了 1 个文件 · 等 1 项 · 2 条已处理审批",
			en: "Read a.go · Ran 1 command · Edited 1 file · 1 more · 2 resolved approvals",
		},
		{
			name: "one command",
			rows: []*transcriptRow{toolRow("c1", "t", bashTool("ls"))},
			zh:   "运行了 1 条命令",
			en:   "Ran 1 command",
		},
		{
			name: "one search",
			rows: []*transcriptRow{toolRow("s1", "t", client.ToolCall{Name: "Grep", Status: client.ToolDone})},
			zh:   "搜索了 1 次",
			en:   "Searched once",
		},
		{
			name: "searches count by category",
			rows: []*transcriptRow{
				toolRow("s1", "t", client.ToolCall{Name: "custom", Category: "Search", Status: client.ToolDone}),
				toolRow("s2", "t", client.ToolCall{Name: "custom", Category: "Search", Status: client.ToolDone}),
			},
			zh: "搜索了 2 次",
			en: "Searched 2 times",
		},
		{
			name: "thoughts give their time",
			rows: []*transcriptRow{thoughtRow("th1", "t", 2100), thoughtRow("th2", "t", 500)},
			zh:   "思考了 2秒",
			en:   "Thought for 2s",
		},
		{
			name: "a thought under a second counts as one",
			rows: []*transcriptRow{thoughtRow("th1", "t", 400)},
			zh:   "思考了 1秒",
			en:   "Thought for 1s",
		},
		{
			name: "a streaming thought has no time yet",
			rows: []*transcriptRow{thoughtRow("th1", "t", 0)},
			zh:   "思考了 1 次",
			en:   "Thought 1 time",
		},
		{
			name: "edits merge by file",
			rows: []*transcriptRow{
				toolRow("e1", "t", editTool("a.go", intPtr(5))), toolRow("e2", "t", editTool("a.go", intPtr(3))),
				toolRow("w1", "t", client.ToolCall{Name: "Write", FilePath: "b.go", AddedLines: intPtr(10), Status: client.ToolDone}),
			},
			zh: "编辑了 2 个文件",
			en: "Edited 2 files",
		},
		{
			name: "failed calls keep the count and gain the suffix",
			rows: []*transcriptRow{
				toolRow("c1", "t", bashTool("go build ./...")),
				toolRow("c2", "t", client.ToolCall{Name: "Bash", Command: "go vet ./...", Status: client.ToolFailed}),
				toolRow("c3", "t", client.ToolCall{Name: "Bash", Command: "go test ./...", Status: client.ToolDone, ExitCode: intPtr(1)}),
			},
			zh: "运行了 3 条命令 · 2 个失败",
			en: "Ran 3 commands · 2 failed",
		},
		{
			name: "failed reads and edits leave the file lists",
			rows: []*transcriptRow{
				toolRow("r1", "t", client.ToolCall{Name: "Read", FilePath: "x.go", Status: client.ToolFailed}),
				toolRow("r2", "t", readTool("a.go")),
				toolRow("e1", "t", client.ToolCall{Name: "Edit", FilePath: "y.go", Status: client.ToolFailed}),
			},
			zh: "读取了 a.go · 2 个失败",
			en: "Read a.go · 2 failed",
		},
		{
			name: "one web search",
			rows: []*transcriptRow{
				toolRow("ws1", "t", client.ToolCall{Name: "web_search", Status: client.ToolDone}),
			},
			zh: "搜索了 1 次网页",
			en: "Searched the web once",
		},
		{
			name: "multiple web searches across spellings and ACP",
			rows: []*transcriptRow{
				toolRow("ws1", "t", client.ToolCall{Name: "WebSearch", Status: client.ToolDone}),
				toolRow("ws2", "t", client.ToolCall{Name: `Search "mygo ui"`, Category: "fetch", Status: client.ToolDone}),
			},
			zh: "搜索了 2 次网页",
			en: "Searched the web 2 times",
		},
		{
			name: "one web fetch",
			rows: []*transcriptRow{
				toolRow("wf1", "t", client.ToolCall{Name: "web_fetch", Status: client.ToolDone}),
			},
			zh: "获取了 1 个网页",
			en: "Fetched 1 page",
		},
		{
			name: "multiple web fetches across spellings and ACP",
			rows: []*transcriptRow{
				toolRow("wf1", "t", client.ToolCall{Name: "Fetch https://go.dev", Category: "fetch", Status: client.ToolDone}),
				toolRow("wf2", "t", client.ToolCall{Name: "open_url", Category: "tool", Status: client.ToolDone}),
				toolRow("wf3", "t", client.ToolCall{Name: "read_url", Status: client.ToolDone}),
			},
			zh: "获取了 3 个网页",
			en: "Fetched 3 pages",
		},
		{
			name: "one plan update",
			rows: []*transcriptRow{
				toolRow("p1", "t", client.ToolCall{Name: "update_plan", Category: "tool", Status: client.ToolDone}),
			},
			zh: "更新了计划",
			en: "Updated the plan",
		},
		{
			name: "multiple plan updates stay concise",
			rows: []*transcriptRow{
				toolRow("p1", "t", client.ToolCall{Name: "TodoWrite", Status: client.ToolDone}),
				toolRow("p2", "t", client.ToolCall{Name: "write_plan", Status: client.ToolDone}),
			},
			zh: "更新了计划",
			en: "Updated the plan",
		},
		{
			name: "web search does not count as code search",
			rows: []*transcriptRow{
				toolRow("s1", "t", client.ToolCall{Name: "Grep", Status: client.ToolDone}),
				toolRow("ws1", "t", client.ToolCall{Name: "web_search", Status: client.ToolDone}),
			},
			zh: "搜索了 1 次 · 搜索了 1 次网页",
			en: "Searched once · Searched the web once",
		},
		{
			name: "web search, web fetch, and plan turn has no uncategorized tools phrase",
			rows: []*transcriptRow{
				toolRow("ws1", "t", client.ToolCall{Name: "web_search", Status: client.ToolDone}),
				toolRow("ws2", "t", client.ToolCall{Name: `Search "shoal"`, Category: "fetch", Status: client.ToolDone}),
				toolRow("wf1", "t", client.ToolCall{Name: "Fetch https://example.com/1", Category: "fetch", Status: client.ToolDone}),
				toolRow("wf2", "t", client.ToolCall{Name: "WebFetch", Status: client.ToolDone}),
				toolRow("wf3", "t", client.ToolCall{Name: "open_url", Status: client.ToolDone}),
				toolRow("p1", "t", client.ToolCall{Name: "TodoWrite", Status: client.ToolDone}),
				toolRow("p2", "t", client.ToolCall{Name: "update_plan", Category: "tool", Status: client.ToolDone}),
			},
			zh: "搜索了 2 次网页 · 获取了 3 个网页 · 更新了计划",
			en: "Searched the web 2 times · Fetched 3 pages · Updated the plan",
		},
		{
			name: "other tools still report beside new classes",
			rows: []*transcriptRow{
				toolRow("wf1", "t", client.ToolCall{Name: "web_fetch", Status: client.ToolDone}),
				toolRow("o1", "t", client.ToolCall{Name: "mcp_weather", Category: "tool", Status: client.ToolDone}),
			},
			zh: "获取了 1 个网页 · 使用了 1 个工具",
			en: "Fetched 1 page · Used 1 tool",
		},
		{
			name: "other tools",
			rows: []*transcriptRow{
				toolRow("o1", "t", client.ToolCall{Name: "mcp_lookup", Status: client.ToolDone}),
				toolRow("o2", "t", client.ToolCall{Name: "mcp_query", Status: client.ToolDone}),
			},
			zh: "使用了 2 个工具",
			en: "Used 2 tools",
		},
		{
			name: "more than three classes fold into a count",
			rows: []*transcriptRow{
				toolRow("r1", "t", readTool("a.go")), toolRow("c1", "t", bashTool("ls")), toolRow("e1", "t", editTool("b.go", nil)),
				toolRow("s1", "t", client.ToolCall{Name: "Grep", Status: client.ToolDone}), thoughtRow("th1", "t", 2100),
			},
			zh: "读取了 a.go · 运行了 1 条命令 · 编辑了 1 个文件 · 等 2 项",
			en: "Read a.go · Ran 1 command · Edited 1 file · 2 more",
		},
		{
			name: "folded classes keep the failed suffix",
			rows: []*transcriptRow{
				toolRow("r1", "t", readTool("a.go")), toolRow("c1", "t", bashTool("ls")),
				toolRow("c2", "t", client.ToolCall{Name: "Bash", Command: "go vet", Status: client.ToolFailed}),
				toolRow("e1", "t", editTool("b.go", nil)), toolRow("s1", "t", client.ToolCall{Name: "Grep", Status: client.ToolDone}),
			},
			zh: "读取了 a.go · 运行了 2 条命令 · 编辑了 1 个文件 · 等 1 项 · 1 个失败",
			en: "Read a.go · Ran 2 commands · Edited 1 file · 1 more · 1 failed",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := activitySummary(tc.rows, panelTarget{}, LangZH); got != tc.zh {
				t.Fatalf("ZH = %q, want %q", got, tc.zh)
			}
			if got := activitySummary(tc.rows, panelTarget{}, LangEN); got != tc.en {
				t.Fatalf("EN = %q, want %q", got, tc.en)
			}
		})
	}
}

func TestTurnToolStatsNamesFilesAgainstTheCheckout(t *testing.T) {
	rows := []*transcriptRow{
		toolRow("e1", "t1", editTool(turnEditsRoot+"/internal/ui/a.go", intPtr(2))),
		toolRow("e2", "t2", editTool("internal/ui/a.go", intPtr(7))),
		toolRow("e3", "t2", editTool("./internal/ui/a.go", nil)),
		toolRow("e4", "t2", editTool("/etc/hosts", nil)),
		toolRow("e5", "t2", client.ToolCall{Name: "apply_patch", Status: client.ToolDone}),
		thoughtRow("th1", "t2", 1500),
	}
	checkout := panelTarget{workspace: "ws-shoal", dir: turnEditsRoot}
	onlyFirst := turnToolStats(rows, "t1", checkout)
	if len(onlyFirst.edits) != 1 || onlyFirst.edits[0] != (fileEdit{path: "internal/ui/a.go", open: true, added: 2, hasAdded: true}) {
		t.Fatalf("t1 edits = %+v", onlyFirst.edits)
	}
	second := turnToolStats(rows, "t2", checkout)
	want := []fileEdit{
		{path: "internal/ui/a.go", open: true, added: 7, hasAdded: true},
		{path: "/etc/hosts"},
	}
	if !slices.Equal(second.edits, want) {
		t.Fatalf("t2 edits = %+v, want %+v", second.edits, want)
	}
	if second.pathlessEdits != 1 || second.filesEdited() != 3 {
		t.Fatalf("t2 edited %d files with %d naming none, want 3 with 1", second.filesEdited(), second.pathlessEdits)
	}
	if second.thinking != 1 || second.thinkMS != 1500 {
		t.Fatalf("thinking = %d in %dms, want 1 in 1500ms", second.thinking, second.thinkMS)
	}
	// Without a checkout the paths stay as reported, and none opens.
	all := turnToolStats(rows, "", panelTarget{})
	for _, e := range all.edits {
		if e.open {
			t.Fatalf("a conversation without a checkout must not open %q", e.path)
		}
	}
	if n := len(all.edits); n != 4 {
		t.Fatalf("without a checkout the paths stay as reported: %d edits, want 4 (absolute, relative and ./ spellings of a.go, then hosts)", n)
	}
}

func TestActivityHeaderShowsToolClassSummary(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Theme: ThemeLight, Lang: LangZH})
	key := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
	app.selectSession(key, false)
	rows := []*transcriptRow{
		newTranscriptRow(client.Item{ID: "u1", TurnID: "t1", Kind: client.ItemUserMessage, Markdown: "看看这几个文件"}),
		toolRow("r1", "t1", readTool("internal/ui/a.go")),
		toolRow("r2", "t1", readTool("internal/ui/b.go")),
		toolRow("r3", "t1", readTool("internal/ui/c.go")),
		toolRow("c1", "t1", bashTool("go build ./...")),
		toolRow("c2", "t1", bashTool("go vet ./...")),
		toolRow("c3", "t1", bashTool("go test ./...")),
		toolRow("c4", "t1", bashTool("gofmt -l cmd internal")),
		toolRow("e1", "t1", editTool("internal/ui/c.go", intPtr(12))),
		newTranscriptRow(client.Item{ID: "a1", TurnID: "t1", Kind: client.ItemAssistantMessage, Markdown: "改好了。"}),
	}
	app.setTranscriptRows(rows)

	tt := newUITester(t, app.View, 1280, 900)
	defer tt.Close()
	settleFrames(tt)

	const zh = "读取了 a.go、b.go 及另外 1 个文件 · 运行了 4 条命令 · 编辑了 1 个文件"
	if !tt.HasExactText(zh) {
		t.Fatalf("missing ZH summary %q; texts=%q", zh, tt.Texts())
	}
	app.lang.Set(LangEN)
	settleFrames(tt)
	const en = "Read a.go, b.go and 1 more file · Ran 4 commands · Edited 1 file"
	if !tt.HasExactText(en) {
		t.Fatalf("missing EN summary %q; texts=%q", en, tt.Texts())
	}
	if err := tt.Click(en); err != nil {
		t.Fatalf("click summary header: %v", err)
	}
	settleFrames(tt)
	if !tt.HasExactText("go build ./...") {
		t.Fatalf("expected the expanded group to list its tool rows; texts=%q", tt.Texts())
	}
}

func TestActivityHeaderShowsWebAndPlanSummary(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Theme: ThemeLight, Lang: LangZH})
	key := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
	app.selectSession(key, false)
	rows := []*transcriptRow{
		newTranscriptRow(client.Item{ID: "u1", TurnID: "t1", Kind: client.ItemUserMessage, Markdown: "查一下资料并更新计划"}),
		toolRow("ws1", "t1", client.ToolCall{Name: `Search "mygo layout"`, Category: "fetch", Status: client.ToolDone}),
		toolRow("ws2", "t1", client.ToolCall{Name: "web_search", Status: client.ToolDone}),
		toolRow("wf1", "t1", client.ToolCall{Name: "Fetch https://go.dev/doc", Category: "fetch", Status: client.ToolDone}),
		toolRow("wf2", "t1", client.ToolCall{Name: "WebFetch", Status: client.ToolDone}),
		toolRow("wf3", "t1", client.ToolCall{Name: "open_url", Status: client.ToolDone}),
		toolRow("p1", "t1", client.ToolCall{Name: "TodoWrite", Status: client.ToolDone}),
		toolRow("p2", "t1", client.ToolCall{Name: "update_plan", Category: "tool", Status: client.ToolDone}),
		newTranscriptRow(client.Item{ID: "a1", TurnID: "t1", Kind: client.ItemAssistantMessage, Markdown: "资料已整理并更新计划。"}),
	}
	app.setTranscriptRows(rows)

	tt := newUITester(t, app.View, 1280, 900)
	defer tt.Close()
	settleFrames(tt)

	const zh = "搜索了 2 次网页 · 获取了 3 个网页 · 更新了计划"
	if !tt.HasExactText(zh) {
		t.Fatalf("missing ZH web/plan summary %q; texts=%q", zh, tt.Texts())
	}
	if strings.Contains(strings.Join(tt.Texts(), "\n"), "使用了") {
		t.Fatalf("web/plan turn must not fall back to uncategorized tools phrase; texts=%q", tt.Texts())
	}

	app.lang.Set(LangEN)
	settleFrames(tt)
	const en = "Searched the web 2 times · Fetched 3 pages · Updated the plan"
	if !tt.HasExactText(en) {
		t.Fatalf("missing EN web/plan summary %q; texts=%q", en, tt.Texts())
	}
	if strings.Contains(strings.Join(tt.Texts(), "\n"), "Used ") {
		t.Fatalf("web/plan turn must not fall back to Used N tools in EN; texts=%q", tt.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}

func TestActivityHeaderStaysOneLineOnMobile(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Theme: ThemeDark, Lang: LangZH})
	app.setActiveSession(client.Session{State: client.SessionIdle})
	rows := []*transcriptRow{
		toolRow("r1", "t1", readTool("internal/ui/transcript.go")),
		toolRow("r2", "t1", readTool("internal/ui/conversation_state.go")),
		toolRow("r3", "t1", readTool("internal/ui/panel.go")),
		toolRow("c1", "t1", bashTool("go build ./...")),
		toolRow("c2", "t1", bashTool("go vet ./...")),
		toolRow("e1", "t1", editTool("internal/ui/c.go", intPtr(12))),
		newTranscriptRow(client.Item{ID: "a1", TurnID: "t1", Kind: client.ItemAssistantMessage, Markdown: "改好了。"}),
	}
	app.setTranscriptRows(rows)
	tt := newUITester(t, func() { app.transcriptPane(layoutMobile) }, 320, 640)
	defer tt.Close()
	settleFrames(tt)

	header, ok := tt.Find("读取了 transcript.go、conversation_state.go 及另外 1 个文件 · 运行了 2 条命令 · 编辑了 1 个文件")
	if !ok {
		t.Fatalf("missing summary header; texts=%q", tt.Texts())
	}
	if header.H > 27 || header.X < 0 || header.X+header.W > 320 {
		t.Fatalf("summary header wrapped or overflowed the 320pt pane: %+v", header)
	}
}

const turnEditsRoot = "/Users/dev/workspace/Shoal"

// editsSessionPointsTo selects the mock session and points its checkout at the mock
// workspace root, so the card resolves absolute paths against it.
func editsSessionPointsTo(t *testing.T, tt *myui.Tester, app *App, pushMobile bool) {
	t.Helper()
	key := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
	selectSessionAndWait(t, tt, app, key, pushMobile)
	sess := app.activeSess.Peek()
	sess.CWD = turnEditsRoot
	app.setActiveSession(sess)
}

func editsTranscript() []*transcriptRow {
	return []*transcriptRow{
		newTranscriptRow(client.Item{ID: "u1", TurnID: "t1", Kind: client.ItemUserMessage, Markdown: "修一下折叠的 bug"}),
		toolRow("e1", "t1", editTool(turnEditsRoot+"/internal/ui/transcript.go", intPtr(5))),
		toolRow("e2", "t1", editTool(turnEditsRoot+"/internal/ui/transcript.go", intPtr(3))),
		toolRow("w1", "t1", client.ToolCall{Name: "Write", FilePath: "internal/ui/turn_activity.go", AddedLines: intPtr(10), Status: client.ToolDone}),
		newTranscriptRow(client.Item{ID: "a1", TurnID: "t1", Kind: client.ItemAssistantMessage, Markdown: "已修复折叠时的高度计算。"}),
		newTranscriptRow(client.Item{ID: "u2", TurnID: "t2", Kind: client.ItemUserMessage, Markdown: "跑一下测试"}),
		toolRow("c1", "t2", bashTool("go test ./internal/ui")),
		newTranscriptRow(client.Item{ID: "a2", TurnID: "t2", Kind: client.ItemAssistantMessage, Markdown: "全部通过。"}),
	}
}

func repoReadRequest(pt *panelTester, file string) bool {
	pt.mu.Lock()
	defer pt.mu.Unlock()
	return slices.ContainsFunc(pt.repoReqs, func(r protocol.RepositoryRequest) bool {
		return r.Action == "read" && r.Path == file && r.WorkspaceID == "ws-shoal" && r.Checkout == turnEditsRoot
	})
}

func TestTurnEditsCardListsFilesAndOpensInFilesTab(t *testing.T) {
	pt := newPanelTester(client.NewMockClient(client.MockOptions{}))
	app := NewApp(pt, Options{Theme: ThemeLight, Lang: LangZH})
	tt := newUITester(t, app.View, 1280, 900)
	defer tt.Close()
	settleFrames(tt)
	editsSessionPointsTo(t, tt, app, false)

	rows := editsTranscript()
	// The activity group of the first turn starts open, to show that folding it
	// leaves the card in place.
	app.setTranscriptRows(rows)
	rows[1].group.choice.Set(activityExpanded)
	settleFrames(tt)
	tt.Advance(activityFoldTime)
	settleFrames(tt)

	if n := countTextOccurrences(tt.Texts(), "2 个文件有改动"); n != 1 {
		t.Fatalf("expected one edits card under the first turn's reply, got %d; texts=%q", n, tt.Texts())
	}
	if tt.HasExactText("internal/ui/transcript.go") || tt.HasExactText("+8") {
		t.Fatalf("edits card must start folded; texts=%q", tt.Texts())
	}
	if btn, ok := tt.AccessByRole(myui.RoleButton, "编辑了 2 个文件"); !ok || !btn.Expanded {
		t.Fatalf("activity header initially: ok=%v expanded=%v, want true", ok, btn.Expanded)
	}
	if btn, ok := tt.AccessByRole(myui.RoleButton, "2 个文件有改动"); !ok || btn.Expanded {
		t.Fatalf("edits card header initially: ok=%v expanded=%v, want false", ok, btn.Expanded)
	}

	// Folding the intermediate steps keeps the card.
	if err := tt.Click("编辑了 2 个文件"); err != nil {
		t.Fatalf("collapse activity group: %v", err)
	}
	tt.Advance(activityFoldTime)
	settleFrames(tt)
	if !tt.HasExactText("2 个文件有改动") {
		t.Fatalf("folding the activity group removed the edits card; texts=%q", tt.Texts())
	}
	if btn, ok := tt.AccessByRole(myui.RoleButton, "编辑了 2 个文件"); !ok || btn.Expanded {
		t.Fatalf("activity header after collapse: ok=%v expanded=%v, want false", ok, btn.Expanded)
	}

	// Expanding lists each file once with the lines its calls added, relative to the workspace.
	if err := tt.Click("2 个文件有改动"); err != nil {
		t.Fatalf("expand edits card: %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if btn, ok := tt.AccessByRole(myui.RoleButton, "2 个文件有改动"); !ok || !btn.Expanded {
		t.Fatalf("edits card header after expand: ok=%v expanded=%v, want true", ok, btn.Expanded)
	}
	for _, want := range []string{"internal/ui/transcript.go", "+8", "internal/ui/turn_activity.go", "+10"} {
		if !tt.HasExactText(want) {
			t.Fatalf("expanded edits card lacks %q; texts=%q", want, tt.Texts())
		}
	}
	for _, file := range []string{"internal/ui/transcript.go", "internal/ui/turn_activity.go"} {
		if n := countButtons(tt, file); n != 1 {
			t.Fatalf("expected one button for %s, got %d; texts=%q", file, n, tt.Texts())
		}
	}

	// Folding again removes the list and keeps the card.
	if err := tt.Click("2 个文件有改动"); err != nil {
		t.Fatalf("fold edits card: %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if tt.HasExactText("internal/ui/transcript.go") || tt.HasExactText("+8") || !tt.HasExactText("2 个文件有改动") {
		t.Fatalf("expected the edits card folded with its header kept; texts=%q", tt.Texts())
	}
	if btn, ok := tt.AccessByRole(myui.RoleButton, "2 个文件有改动"); !ok || btn.Expanded {
		t.Fatalf("edits card header after fold: ok=%v expanded=%v, want false", ok, btn.Expanded)
	}

	// Clicking a file opens it in the Files tab of the inspector.
	if err := tt.Click("2 个文件有改动"); err != nil {
		t.Fatalf("expand edits card: %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if err := tt.Click("internal/ui/transcript.go"); err != nil {
		t.Fatalf("click edited file: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "Files tab read request", func() bool { return repoReadRequest(pt, "internal/ui/transcript.go") })
	if !app.inspectorOpen.Peek() {
		t.Fatal("clicking an edited file must open the inspector")
	}
	if tab := app.panelSessionFor(app.activePanelScopePeek()).activeTabID.Peek(); tab != "files" {
		t.Fatalf("active panel tab = %q, want the Files tab", tab)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}

func TestTurnEditsCardFollowsTheRunningTurn(t *testing.T) {
	pt := newPanelTester(client.NewMockClient(client.MockOptions{}))
	app := NewApp(pt, Options{Theme: ThemeDark, Lang: LangZH})
	tt := newUITester(t, app.View, 1280, 900)
	defer tt.Close()
	settleFrames(tt)
	editsSessionPointsTo(t, tt, app, false)

	sess := app.activeSess.Peek()
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "t3"
	app.applyEvent(client.Event{Kind: client.EventSessionUpdated, HostID: sess.HostID, SessionID: sess.ID, Session: &sess})
	add := func(id string, it client.Item) {
		it.ID, it.SessionID = id, sess.ID
		app.applyEvent(client.Event{Kind: client.EventItemAdded, HostID: sess.HostID, SessionID: sess.ID, ItemID: id, Item: &it})
		settleFrames(tt)
	}
	add("u3", client.Item{TurnID: "t3", Kind: client.ItemUserMessage, Markdown: "再改两个文件"})
	add("e3", client.Item{TurnID: "t3", Kind: client.ItemToolCall, Tool: &client.ToolCall{Name: "Edit", FilePath: "internal/ui/c.go", AddedLines: intPtr(2), Status: client.ToolRunning}})
	add("a3", client.Item{TurnID: "t3", Kind: client.ItemAssistantMessage, Markdown: "正在修改", Streaming: true})
	if !tt.HasExactText("1 个文件有改动") {
		t.Fatalf("expected the card under the running turn's reply; texts=%q", tt.Texts())
	}
	add("e4", client.Item{TurnID: "t3", Kind: client.ItemToolCall, Tool: &client.ToolCall{Name: "Write", FilePath: "internal/ui/d.go", Status: client.ToolRunning}})
	if !tt.HasExactText("2 个文件有改动") {
		t.Fatalf("expected the card to grow with the second edit; texts=%q", tt.Texts())
	}

	// The turn ends: the card stays under the final reply with the lines the calls reported.
	app.applyEvent(client.Event{Kind: client.EventItemCompleted, HostID: sess.HostID, SessionID: sess.ID, ItemID: "e4",
		Item: &client.Item{ID: "e4", SessionID: sess.ID, TurnID: "t3", Kind: client.ItemToolCall,
			Tool: &client.ToolCall{Name: "Write", FilePath: "internal/ui/d.go", AddedLines: intPtr(4), Status: client.ToolDone}}})
	app.applyEvent(client.Event{Kind: client.EventItemCompleted, HostID: sess.HostID, SessionID: sess.ID, ItemID: "a3",
		Item: &client.Item{ID: "a3", SessionID: sess.ID, TurnID: "t3", Kind: client.ItemAssistantMessage, Markdown: "改完了。"}})
	sess.State = client.SessionIdle
	sess.ActiveTurnID = ""
	app.applyEvent(client.Event{Kind: client.EventSessionUpdated, HostID: sess.HostID, SessionID: sess.ID, Session: &sess})
	settleFrames(tt)
	tt.Advance(activityFoldTime)
	settleFrames(tt)
	if !tt.HasExactText("2 个文件有改动") {
		t.Fatalf("expected the card to stay under the finished turn's reply; texts=%q", tt.Texts())
	}
	if err := tt.Click("2 个文件有改动"); err != nil {
		t.Fatalf("expand edits card: %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	for _, want := range []string{"internal/ui/c.go", "+2", "internal/ui/d.go", "+4"} {
		if !tt.HasExactText(want) {
			t.Fatalf("edits card lacks %q; texts=%q", want, tt.Texts())
		}
	}
}

func TestTurnEditsCardOnMobileOpensThePanel(t *testing.T) {
	pt := newPanelTester(client.NewMockClient(client.MockOptions{}))
	app := NewApp(pt, Options{Theme: ThemeLight, Lang: LangZH})
	tt := newUITester(t, app.View, 390, 844)
	defer tt.Close()
	tt.SetInsets(59, 0, 34, 0)
	settleFrames(tt)
	editsSessionPointsTo(t, tt, app, true)
	app.setTranscriptRows(editsTranscript())
	settleFrames(tt)
	tt.Advance(activityFoldTime)
	settleFrames(tt)

	if n := countTextOccurrences(tt.Texts(), "2 个文件有改动"); n != 1 {
		t.Fatalf("expected one edits card on mobile, got %d; texts=%q", n, tt.Texts())
	}
	rect, ok := tt.Find("2 个文件有改动")
	if !ok || rect.H < 30 || rect.X < 0 || rect.X+rect.W > 390 {
		t.Fatalf("edits card header must span the mobile transcript with a touch-sized row: %+v", rect)
	}
	if err := tt.Click("2 个文件有改动"); err != nil {
		t.Fatalf("expand edits card on mobile: %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if err := tt.Click("internal/ui/turn_activity.go"); err != nil {
		t.Fatalf("click edited file on mobile: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "Files tab read request", func() bool { return repoReadRequest(pt, "internal/ui/turn_activity.go") })
	if !app.mobileInspector.Peek() {
		t.Fatal("clicking an edited file must open the mobile inspector")
	}
}

func TestTurnEditsCardKeepsFilesOutsideTheWorkspaceUnopenable(t *testing.T) {
	pt := newPanelTester(client.NewMockClient(client.MockOptions{}))
	app := NewApp(pt, Options{Theme: ThemeLight, Lang: LangEN})
	tt := newUITester(t, app.View, 1280, 900)
	defer tt.Close()
	settleFrames(tt)
	editsSessionPointsTo(t, tt, app, false)
	app.setTranscriptRows([]*transcriptRow{
		newTranscriptRow(client.Item{ID: "u1", TurnID: "t1", Kind: client.ItemUserMessage, Markdown: "Edit both"}),
		toolRow("e1", "t1", editTool("/etc/hosts", nil)),
		toolRow("e2", "t1", editTool(turnEditsRoot+"/internal/ui/a.go", intPtr(1))),
		newTranscriptRow(client.Item{ID: "a1", TurnID: "t1", Kind: client.ItemAssistantMessage, Markdown: "Done."}),
	})
	settleFrames(tt)
	if err := tt.Click("2 files changed"); err != nil {
		t.Fatalf("expand edits card: %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	// A file outside the workspace keeps its path as reported; one without a line count shows none.
	if !tt.HasExactText("/etc/hosts") || !tt.HasExactText("internal/ui/a.go") || !tt.HasExactText("+1") {
		t.Fatalf("edits card texts=%q", tt.Texts())
	}
	if strings.Contains(strings.Join(tt.Texts(), "\n"), "+0") {
		t.Fatalf("a file without a line count must show none; texts=%q", tt.Texts())
	}
	if err := tt.Click("/etc/hosts"); err != nil {
		t.Fatalf("click outside file: %v", err)
	}
	settleFrames(tt)
	if len(pt.repoReqs) != 0 || app.inspectorOpen.Peek() {
		t.Fatalf("a file outside the workspace must not open the Files tab: reqs=%v inspector=%v", pt.repoReqs, app.inspectorOpen.Peek())
	}
	assertPlainFileRow(t, tt, "/etc/hosts")
	if _, ok := tt.AccessByRole(myui.RoleButton, "internal/ui/a.go"); !ok {
		t.Fatalf("a file of the workspace must be a button; texts=%q", tt.Texts())
	}
}

// assertPlainFileRow checks that a listed file is plain text: no button in the
// accessibility tree and no pointer cursor over it.
func assertPlainFileRow(t *testing.T, tt *myui.Tester, file string) {
	t.Helper()
	if info, ok := tt.AccessByRole(myui.RoleButton, file); ok {
		t.Fatalf("file %q must not be a button, got %+v; texts=%q", file, info, tt.Texts())
	}
	if err := tt.Hover(file); err != nil {
		t.Fatalf("hover file %q: %v", file, err)
	}
	tt.Frame()
	if got := tt.Cursor(); got == s.CursorPointer {
		t.Fatalf("file %q must not take the pointer cursor", file)
	}
}

func TestTurnEditsCardInAConversationWithoutWorkspaceListsFilesAsText(t *testing.T) {
	pt := newPanelTester(client.NewMockClient(client.MockOptions{}))
	app := NewApp(pt, Options{Theme: ThemeLight, Lang: LangZH})
	tt := newUITester(t, app.View, 1280, 900)
	defer tt.Close()
	settleFrames(tt)
	key := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
	selectSessionAndWait(t, tt, app, key, false)
	// The session's workspace is gone, so the panel has a checkout but no workspace to list.
	sess := app.activeSess.Peek()
	sess.WorkspaceID = "ws-removed"
	sess.CWD = turnEditsRoot
	app.setActiveSession(sess)
	app.setTranscriptRows([]*transcriptRow{
		newTranscriptRow(client.Item{ID: "u1", TurnID: "t1", Kind: client.ItemUserMessage, Markdown: "改两个文件"}),
		toolRow("e1", "t1", editTool("internal/ui/a.go", intPtr(3))),
		toolRow("e2", "t1", editTool("internal/ui/b.go", nil)),
		newTranscriptRow(client.Item{ID: "a1", TurnID: "t1", Kind: client.ItemAssistantMessage, Markdown: "改好了。"}),
	})
	settleFrames(tt)
	tt.Advance(activityFoldTime)
	settleFrames(tt)
	if !tt.HasExactText("编辑了 2 个文件") || !tt.HasExactText("2 个文件有改动") {
		t.Fatalf("the card must still list the turn's edits; texts=%q", tt.Texts())
	}
	if err := tt.Click("2 个文件有改动"); err != nil {
		t.Fatalf("expand edits card: %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if !tt.HasExactText("internal/ui/a.go") || !tt.HasExactText("+3") || !tt.HasExactText("internal/ui/b.go") {
		t.Fatalf("edits card texts=%q", tt.Texts())
	}
	for _, file := range []string{"internal/ui/a.go", "internal/ui/b.go"} {
		assertPlainFileRow(t, tt, file)
	}
	if err := tt.Click("internal/ui/a.go"); err != nil {
		t.Fatalf("click file without a workspace: %v", err)
	}
	settleFrames(tt)
	if len(pt.repoReqs) != 0 || app.inspectorOpen.Peek() {
		t.Fatalf("a conversation without a workspace must not open the Files tab: reqs=%v inspector=%v", pt.repoReqs, app.inspectorOpen.Peek())
	}
}

func TestTurnEditsCardMergesThePathsSpellingsOfAFile(t *testing.T) {
	pt := newPanelTester(client.NewMockClient(client.MockOptions{}))
	app := NewApp(pt, Options{Theme: ThemeLight, Lang: LangZH})
	tt := newUITester(t, app.View, 1280, 900)
	defer tt.Close()
	settleFrames(tt)
	editsSessionPointsTo(t, tt, app, false)
	app.setTranscriptRows([]*transcriptRow{
		newTranscriptRow(client.Item{ID: "u1", TurnID: "t1", Kind: client.ItemUserMessage, Markdown: "改同一个文件两次"}),
		toolRow("e1", "t1", editTool(turnEditsRoot+"/internal/ui/a.go", intPtr(5))),
		toolRow("e2", "t1", editTool("internal/ui/a.go", intPtr(3))),
		newTranscriptRow(client.Item{ID: "a1", TurnID: "t1", Kind: client.ItemAssistantMessage, Markdown: "改好了。"}),
	})
	settleFrames(tt)
	tt.Advance(activityFoldTime)
	settleFrames(tt)
	if !tt.HasExactText("编辑了 1 个文件") || !tt.HasExactText("1 个文件有改动") {
		t.Fatalf("the same file by two spellings must count once; texts=%q", tt.Texts())
	}
	if err := tt.Click("1 个文件有改动"); err != nil {
		t.Fatalf("expand edits card: %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if n := countButtons(tt, "internal/ui/a.go"); n != 1 || !tt.HasExactText("+8") {
		t.Fatalf("expected one row for a.go with +8, got %d buttons; texts=%q", n, tt.Texts())
	}
}

// countButtons counts the buttons assistive technology reads under name.
func countButtons(tt *myui.Tester, name string) int {
	n := 0
	for _, info := range tt.AccessAll() {
		if info.Role == myui.RoleButton && info.Name == name {
			n++
		}
	}
	return n
}
