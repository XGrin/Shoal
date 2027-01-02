package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	myui "github.com/egoist/mygo/ui"
)

func composerPlaceholderOf(t *testing.T, tt *myui.Tester) string {
	t.Helper()
	info, ok := tt.AccessByRole(myui.RoleTextField, "Message composer")
	if !ok {
		t.Fatalf("missing Message composer text field in accessibility tree")
	}
	return info.Placeholder
}

func TestClassifyTool(t *testing.T) {
	cases := []struct {
		name string
		tool client.ToolCall
		want toolClass
	}{
		{
			name: "command field takes precedence over name and category",
			tool: client.ToolCall{Name: "Inspect workspace", Category: "Search", Command: "rg --files"},
			want: toolClassCommand,
		},
		{
			name: "category execute maps to command before name",
			tool: client.ToolCall{Name: "Read", Category: "execute"},
			want: toolClassCommand,
		},
		{
			name: "category edit maps to edit",
			tool: client.ToolCall{Name: "fileChange", Category: "edit"},
			want: toolClassEdit,
		},
		{
			name: "category Read maps to read",
			tool: client.ToolCall{Name: "custom", Category: "Read"},
			want: toolClassRead,
		},
		{
			name: "category Search maps to search",
			tool: client.ToolCall{Name: "custom", Category: "Search"},
			want: toolClassSearch,
		},
		{
			name: "generic category falls back to name for read",
			tool: client.ToolCall{Name: "read_file", Category: "tool"},
			want: toolClassRead,
		},
		{
			name: "empty category falls back to name for write",
			tool: client.ToolCall{Name: "Write"},
			want: toolClassEdit,
		},
		{
			name: "sessions category falls back to search tool name",
			tool: client.ToolCall{Name: "shoal_sessions_search", Category: "Sessions"},
			want: toolClassSearch,
		},
		{
			name: "grep and glob fall back to search",
			tool: client.ToolCall{Name: "Grep"},
			want: toolClassSearch,
		},
		{
			name: "shell name maps to command",
			tool: client.ToolCall{Name: "Shell"},
			want: toolClassCommand,
		},
		{
			name: "unknown tool maps to other",
			tool: client.ToolCall{Name: "mcp_weather", Category: "tool"},
			want: toolClassOther,
		},
		{
			name: "delegation tool maps to other",
			tool: client.ToolCall{Name: "shoal_subagents_start", Category: "Delegation"},
			want: toolClassOther,
		},
		{
			name: "web_search maps to web search, not code search",
			tool: client.ToolCall{Name: "web_search", Category: "tool"},
			want: toolClassWebSearch,
		},
		{
			name: "WebSearch maps to web search",
			tool: client.ToolCall{Name: "WebSearch"},
			want: toolClassWebSearch,
		},
		{
			name: "ACP WebSearch under kind fetch splits by Search title prefix",
			tool: client.ToolCall{Name: `Search "golang context"`, Category: "fetch"},
			want: toolClassWebSearch,
		},
		{
			name: "ACP WebSearch without query under kind fetch splits by Web search title",
			tool: client.ToolCall{Name: "Web search", Category: "fetch"},
			want: toolClassWebSearch,
		},
		{
			name: "WebSearch under kind search maps to web search",
			tool: client.ToolCall{Name: "WebSearch", Category: "search"},
			want: toolClassWebSearch,
		},
		{
			name: "ACP WebFetch under kind fetch maps to web fetch",
			tool: client.ToolCall{Name: "Fetch https://go.dev/doc", Category: "fetch"},
			want: toolClassWebFetch,
		},
		{
			name: "web_fetch maps to web fetch",
			tool: client.ToolCall{Name: "web_fetch", Category: "tool"},
			want: toolClassWebFetch,
		},
		{
			name: "WebFetch maps to web fetch",
			tool: client.ToolCall{Name: "WebFetch"},
			want: toolClassWebFetch,
		},
		{
			name: "open_url maps to web fetch",
			tool: client.ToolCall{Name: "open_url", Category: "tool"},
			want: toolClassWebFetch,
		},
		{
			name: "read_url maps to web fetch",
			tool: client.ToolCall{Name: "read_url"},
			want: toolClassWebFetch,
		},
		{
			name: "TodoWrite maps to plan",
			tool: client.ToolCall{Name: "TodoWrite"},
			want: toolClassPlan,
		},
		{
			name: "todo_write maps to plan",
			tool: client.ToolCall{Name: "todo_write", Category: "tool"},
			want: toolClassPlan,
		},
		{
			name: "update_plan maps to plan",
			tool: client.ToolCall{Name: "update_plan", Category: "tool"},
			want: toolClassPlan,
		},
		{
			name: "plan maps to plan",
			tool: client.ToolCall{Name: "plan"},
			want: toolClassPlan,
		},
		{
			name: "write_plan maps to plan",
			tool: client.ToolCall{Name: "write_plan"},
			want: toolClassPlan,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyTool(tc.tool); got != tc.want {
				t.Fatalf("classifyTool(%+v) = %v, want %v", tc.tool, got, tc.want)
			}
		})
	}
}

func TestTurnPhasePriorityAndCopy(t *testing.T) {
	runningSess := client.Session{State: client.SessionRunning, ActiveTurnID: "t2"}
	toolRow := func(id, turn string, status client.ToolStatus, tc client.ToolCall) *transcriptRow {
		tc.Status = status
		return newTranscriptRow(client.Item{ID: id, TurnID: turn, Kind: client.ItemToolCall, Tool: &tc})
	}
	approvalRow := newTranscriptRow(client.Item{
		ID: "apr-1", TurnID: "t2", Kind: client.ItemApproval,
		Approval: &client.Approval{ID: "apr-1", Decision: client.ApprovalPending},
	})
	streamingReply := newTranscriptRow(client.Item{
		ID: "msg-live", TurnID: "t2", Kind: client.ItemAssistantMessage, Markdown: "正在输出", Streaming: true,
	})
	doneReply := newTranscriptRow(client.Item{
		ID: "msg-done", TurnID: "t2", Kind: client.ItemAssistantMessage, Markdown: "已完成", Streaming: false,
	})

	// 1. Approval wins over running tools and streaming text.
	p := turnPhase(runningSess, []*transcriptRow{
		toolRow("c1", "t2", client.ToolRunning, client.ToolCall{Command: "go test"}),
		streamingReply,
	}, approvalRow, queueAfterTurn)
	if p.kind != phaseWaitingApproval {
		t.Fatalf("approval priority: got %+v", p)
	}
	if got := phaseText(p.kind, p.count, LangZH); got != "等待你的授权" {
		t.Fatalf("ZH approval = %q", got)
	}
	if got := phaseText(p.kind, p.count, LangEN); got != "Waiting for approval" {
		t.Fatalf("EN approval = %q", got)
	}

	// SessionWaitingApproval without explicit approval row still wins.
	if p := turnPhase(client.Session{State: client.SessionWaitingApproval}, nil, nil, queueHeld); p.kind != phaseWaitingApproval {
		t.Fatalf("SessionWaitingApproval got %+v", p)
	}

	// 2. Waiting subagents beats running tools.
	if p := turnPhase(client.Session{State: client.SessionWaitingSubagents, ActiveTurnID: "t2"}, []*transcriptRow{
		toolRow("c1", "t2", client.ToolRunning, client.ToolCall{Command: "go test"}),
	}, nil, queueHeld); p.kind != phaseWaitingSubagents {
		t.Fatalf("waiting subagents got %+v", p)
	} else {
		if got := phaseText(p.kind, p.count, LangZH); got != "等待后台任务" {
			t.Fatalf("ZH subagents = %q", got)
		}
		if got := phaseText(p.kind, p.count, LangEN); got != "Waiting for background tasks" {
			t.Fatalf("EN subagents = %q", got)
		}
	}

	// 3. Running tool priority: command > read > edit > search > other, ignoring done/old-turn rows.
	oldCmd := toolRow("old-cmd", "t1", client.ToolRunning, client.ToolCall{Command: "stale"})
	doneCmd := toolRow("done-cmd", "t2", client.ToolDone, client.ToolCall{Command: "done"})
	cmd1 := toolRow("c1", "t2", client.ToolRunning, client.ToolCall{Name: "Bash", Category: "execute"})
	cmd2 := toolRow("c2", "t2", client.ToolRunning, client.ToolCall{Name: "Run", Command: "git status"})
	read1 := toolRow("r1", "t2", client.ToolRunning, client.ToolCall{Name: "Read", FilePath: "a.go"})
	read2 := toolRow("r2", "t2", client.ToolRunning, client.ToolCall{Name: "Read", FilePath: "b.go"})
	read3 := toolRow("r3", "t2", client.ToolRunning, client.ToolCall{Name: "read_file", FilePath: "c.go"})
	edit1 := toolRow("e1", "t2", client.ToolRunning, client.ToolCall{Name: "Edit", Category: "edit", FilePath: "a.go"})
	search1 := toolRow("s1", "t2", client.ToolRunning, client.ToolCall{Name: "Grep"})
	webSearch1 := toolRow("ws1", "t2", client.ToolRunning, client.ToolCall{Name: "web_search"})
	webFetch1 := toolRow("wf1", "t2", client.ToolRunning, client.ToolCall{Name: "web_fetch"})
	plan1 := toolRow("p1", "t2", client.ToolRunning, client.ToolCall{Name: "update_plan", Category: "tool"})
	other1 := toolRow("o1", "t2", client.ToolRunning, client.ToolCall{Name: "mcp_lookup"})
	other2 := toolRow("o2", "t2", client.ToolRunning, client.ToolCall{Name: "mcp_query"})

	for _, tc := range []struct {
		name   string
		rows   []*transcriptRow
		want   turnPhaseKind
		count  int
		wantZH string
		wantEN string
	}{
		{
			name:   "commands beat reads and reply",
			rows:   []*transcriptRow{oldCmd, doneCmd, cmd1, cmd2, read1, streamingReply},
			want:   phaseRunningCommands,
			count:  2,
			wantZH: "正在运行 2 条命令",
			wantEN: "Running 2 commands",
		},
		{
			name:   "single command singular EN",
			rows:   []*transcriptRow{cmd1},
			want:   phaseRunningCommands,
			count:  1,
			wantZH: "正在运行 1 条命令",
			wantEN: "Running 1 command",
		},
		{
			name:   "reads beat edits",
			rows:   []*transcriptRow{oldCmd, doneCmd, read1, read2, read3, edit1},
			want:   phaseReadingFiles,
			count:  3,
			wantZH: "正在读取 3 个文件",
			wantEN: "Reading 3 files",
		},
		{
			name:   "edits beat search",
			rows:   []*transcriptRow{edit1, search1},
			want:   phaseEditingFiles,
			count:  1,
			wantZH: "正在编辑 1 个文件",
			wantEN: "Editing 1 file",
		},
		{
			name:   "search beats other tools",
			rows:   []*transcriptRow{search1, other1},
			want:   phaseSearching,
			count:  1,
			wantZH: "正在搜索",
			wantEN: "Searching",
		},
		{
			name:   "web search maps to searching phase and beats web fetch and plan",
			rows:   []*transcriptRow{webSearch1, webFetch1, plan1},
			want:   phaseSearching,
			count:  1,
			wantZH: "正在搜索",
			wantEN: "Searching",
		},
		{
			name:   "web fetch falls back to using tools phase",
			rows:   []*transcriptRow{webFetch1},
			want:   phaseUsingTools,
			count:  1,
			wantZH: "正在使用 1 个工具",
			wantEN: "Using 1 tool",
		},
		{
			name:   "plan update falls back to using tools phase",
			rows:   []*transcriptRow{plan1},
			want:   phaseUsingTools,
			count:  1,
			wantZH: "正在使用 1 个工具",
			wantEN: "Using 1 tool",
		},
		{
			name:   "web fetch and plan combine under using tools phase",
			rows:   []*transcriptRow{webFetch1, plan1},
			want:   phaseUsingTools,
			count:  2,
			wantZH: "正在使用 2 个工具",
			wantEN: "Using 2 tools",
		},
		{
			name:   "other running tools",
			rows:   []*transcriptRow{other1, other2},
			want:   phaseUsingTools,
			count:  2,
			wantZH: "正在使用 2 个工具",
			wantEN: "Using 2 tools",
		},
		{
			name:   "streaming assistant reply with no running tools",
			rows:   []*transcriptRow{oldCmd, doneCmd, streamingReply},
			want:   phaseReplying,
			count:  0,
			wantZH: "正在回复",
			wantEN: "Replying",
		},
		{
			name:   "running with no active tools or streaming text",
			rows:   []*transcriptRow{oldCmd, doneCmd, doneReply},
			want:   phaseThinking,
			count:  0,
			wantZH: "正在思考",
			wantEN: "Thinking",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := turnPhase(runningSess, tc.rows, nil, queueAfterTurn)
			if got.kind != tc.want || got.count != tc.count {
				t.Fatalf("turnPhase = %+v, want kind=%v count=%d", got, tc.want, tc.count)
			}
			if zh := phaseText(got.kind, got.count, LangZH); zh != tc.wantZH {
				t.Fatalf("ZH = %q, want %q", zh, tc.wantZH)
			}
			if en := phaseText(got.kind, got.count, LangEN); en != tc.wantEN {
				t.Fatalf("EN = %q, want %q", en, tc.wantEN)
			}
		})
	}

	// Every toolClass maps to a non-empty running phase with non-empty phaseText and composerPlaceholder.
	for cls := toolClass(0); cls < toolClassCount; cls++ {
		pk := toolClassPhase[cls]
		if pk == phaseNone {
			t.Fatalf("toolClass %d has no phase mapping", cls)
		}
		for _, lang := range []Lang{LangZH, LangEN} {
			if txt := phaseText(pk, 1, lang); txt == "" {
				t.Fatalf("phaseText(%v, 1, %v) for toolClass %d is empty", pk, lang, cls)
			}
			for _, short := range []bool{false, true} {
				if ph := composerPlaceholder(turnPhaseState{kind: pk, count: 1}, short, lang); ph == "" {
					t.Fatalf("composerPlaceholder(%v, short=%v, lang=%v) for toolClass %d is empty", pk, short, lang, cls)
				}
			}
		}
	}

	// Idle and error sessions return phaseNone.
	for _, st := range []client.SessionState{client.SessionIdle, client.SessionError} {
		if got := turnPhase(client.Session{State: st}, []*transcriptRow{cmd1}, nil, queueHeld); got.kind != phaseNone {
			t.Fatalf("state %s returned %+v, want phaseNone", st, got)
		}
	}

	// Placeholder copy matrix (full vs short, ZH vs EN).
	for _, tc := range []struct {
		phase  turnPhaseState
		short  bool
		lang   Lang
		want   string
		hasEsc bool
	}{
		{turnPhaseState{kind: phaseNone}, false, LangZH, "在 Shoal 中提问、编辑或运行", false},
		{turnPhaseState{kind: phaseNone}, true, LangZH, "发消息", false},
		{turnPhaseState{kind: phaseNone}, false, LangEN, "Ask, edit, or run in Shoal", false},
		{turnPhaseState{kind: phaseNone}, true, LangEN, "Message", false},
		{turnPhaseState{kind: phaseThinking}, false, LangZH, "排队一条消息 · Esc 停止", true},
		{turnPhaseState{kind: phaseThinking}, true, LangZH, "排队一条消息", false},
		{turnPhaseState{kind: phaseThinking}, false, LangEN, "Queue a message · Esc to stop", true},
		{turnPhaseState{kind: phaseThinking}, true, LangEN, "Queue a message", false},
		{turnPhaseState{kind: phaseRunningCommands, count: 2, interrupting: true}, false, LangZH, "立即发送 · 打断当前回合 · Esc 停止", true},
		{turnPhaseState{kind: phaseRunningCommands, count: 2, interrupting: true}, true, LangZH, "立即发送 · 打断当前回合", false},
		{turnPhaseState{kind: phaseRunningCommands, count: 2, interrupting: true}, false, LangEN, "Send now · interrupts turn · Esc to stop", true},
		{turnPhaseState{kind: phaseRunningCommands, count: 2, interrupting: true}, true, LangEN, "Send now · interrupts turn", false},
		{turnPhaseState{kind: phaseWaitingSubagents}, false, LangZH, "回复 · Esc 停止", true},
		{turnPhaseState{kind: phaseWaitingSubagents}, true, LangZH, "回复", false},
		{turnPhaseState{kind: phaseWaitingSubagents}, false, LangEN, "Reply · Esc to stop", true},
		{turnPhaseState{kind: phaseWaitingSubagents}, true, LangEN, "Reply", false},
		{turnPhaseState{kind: phaseWaitingApproval}, false, LangZH, "处理上方授权，或直接回复", false},
		{turnPhaseState{kind: phaseWaitingApproval}, true, LangZH, "处理上方授权，或直接回复", false},
		{turnPhaseState{kind: phaseWaitingApproval}, false, LangEN, "Handle approval above, or reply", false},
		{turnPhaseState{kind: phaseWaitingApproval}, true, LangEN, "Approve above, or reply", false},
	} {
		got := composerPlaceholder(tc.phase, tc.short, tc.lang)
		if got != tc.want {
			t.Fatalf("composerPlaceholder(%+v, short=%v, lang=%v) = %q, want %q", tc.phase, tc.short, tc.lang, got, tc.want)
		}
		if strings.Contains(got, "Esc") != tc.hasEsc {
			t.Fatalf("composerPlaceholder(%+v, short=%v) Esc presence mismatch: %q", tc.phase, tc.short, got)
		}
	}
}

func TestTurnPhaseLiveTransitionsInUI(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	a := NewApp(mc, Options{Theme: ThemeLight, Lang: LangZH})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	// Keep active sessions directly visible in the sidebar list rather than folded into the Working shelf.
	p := a.sidebarPrefs.Peek()
	p.WorkingShelf = false
	a.saveSidebar(p)
	settleFrames(tt)

	// Switch to an idle session and verify default placeholder.
	idleKey := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
	selectSessionAndWait(t, tt, a, idleKey, false)
	if got := composerPlaceholderOf(t, tt); got != "在 Shoal 中提问、编辑或运行" {
		t.Fatalf("idle placeholder = %q, want 在 Shoal 中提问、编辑或运行", got)
	}

	// Start a running turn with 2 running commands -> both transcript bottom and active sidebar row show "正在运行 2 条命令".
	sess := a.activeSess.Peek()
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "turn-phase-1"
	a.applyEvent(client.Event{Kind: client.EventSessionUpdated, HostID: sess.HostID, SessionID: sess.ID, Session: &sess})
	for _, cmd := range []struct{ id, command string }{
		{"cmd-1", "go test ./internal/ui"},
		{"cmd-2", "go vet ./..."},
	} {
		a.applyEvent(client.Event{
			Kind:      client.EventItemAdded,
			HostID:    sess.HostID,
			SessionID: sess.ID,
			ItemID:    cmd.id,
			Item: &client.Item{
				ID:        cmd.id,
				SessionID: sess.ID,
				TurnID:    sess.ActiveTurnID,
				Kind:      client.ItemToolCall,
				Tool: &client.ToolCall{
					Name:     "Bash",
					Category: "execute",
					Command:  cmd.command,
					Status:   client.ToolRunning,
				},
			},
		})
	}
	settleFrames(tt)

	// Expect "正在运行 2 条命令" in the transcript progress row, while desktop sidebar stays icon-only (no inline text crowding the title).
	if n := countTextOccurrences(tt.Texts(), "正在运行 2 条命令"); n != 1 {
		t.Fatalf("expected 正在运行 2 条命令 once in transcript progress row (desktop sidebar stays icon-only), got %d occurrences: %v", n, tt.Texts())
	}
	if tip, st := a.sidebarRowTooltipStatus(idleKey, client.SessionRunning, stringsFor(LangZH), LangZH); tip != "正在运行 2 条命令" || st != client.SessionRunning {
		t.Fatalf("active sidebar tooltip = (%q, %s), want (正在运行 2 条命令, running)", tip, st)
	}
	// Non-active waiting-approval session keeps coarse status tooltip and never leaks active phase text.
	otherApprovalKey := client.SessionKey{HostID: "local-mac", SessionID: "sess-shoal-ui"}
	if tip, st := a.sidebarRowTooltipStatus(otherApprovalKey, client.SessionWaitingApproval, stringsFor(LangZH), LangZH); tip != "待审批" || st != client.SessionWaitingApproval {
		t.Fatalf("inactive sidebar tooltip = (%q, %s), want (待审批, waiting_approval)", tip, st)
	}
	if tt.HasText("等待你的授权") {
		t.Fatal("sidebar must not render redundant inline 等待你的授权 text")
	}
	if got := composerPlaceholderOf(t, tt); got != "排队一条消息 · Esc 停止" {
		t.Fatalf("running queue placeholder = %q", got)
	}

	// Switching running-send mode to steer switches placeholder to interrupting hint.
	a.updateAppPrefs(func(p *client.AppPrefs) { p.RunningSend = "steer" })
	settleFrames(tt)
	if got := composerPlaceholderOf(t, tt); got != "立即发送 · 打断当前回合 · Esc 停止" {
		t.Fatalf("steer placeholder = %q", got)
	}
	a.updateAppPrefs(func(p *client.AppPrefs) { p.RunningSend = "queue" })
	settleFrames(tt)

	// queueInterrupting state (in-flight Send now cancel) also switches placeholder to interrupting hint.
	a.compose.setWaiting(idleKey, queueInterrupting)
	settleFrames(tt)
	if got := composerPlaceholderOf(t, tt); got != "立即发送 · 打断当前回合 · Esc 停止" {
		t.Fatalf("queueInterrupting placeholder = %q", got)
	}
	a.compose.setWaiting(idleKey, queueHeld)
	settleFrames(tt)

	// Complete commands and stream an assistant reply -> transcript progress row switches to "正在回复".
	for _, id := range []string{"cmd-1", "cmd-2"} {
		a.applyEvent(client.Event{
			Kind:      client.EventItemCompleted,
			HostID:    sess.HostID,
			SessionID: sess.ID,
			ItemID:    id,
			Item: &client.Item{
				ID:        id,
				SessionID: sess.ID,
				TurnID:    sess.ActiveTurnID,
				Kind:      client.ItemToolCall,
				Tool: &client.ToolCall{
					Name:     "Bash",
					Category: "execute",
					Command:  "done",
					Status:   client.ToolDone,
				},
			},
		})
	}
	a.applyEvent(client.Event{
		Kind:      client.EventItemAdded,
		HostID:    sess.HostID,
		SessionID: sess.ID,
		ItemID:    "asst-live",
		Item: &client.Item{
			ID:        "asst-live",
			SessionID: sess.ID,
			TurnID:    sess.ActiveTurnID,
			Kind:      client.ItemAssistantMessage,
			Markdown:  "正在整理测试结果…",
			Streaming: true,
		},
	})
	settleFrames(tt)
	if !tt.HasText("正在回复") {
		t.Fatalf("expected 正在回复 in transcript progress row while assistant streams: %v", tt.Texts())
	}

	// Hang an approval while turn is running -> transcript progress shows "等待你的授权" and placeholder switches.
	a.applyEvent(client.Event{
		Kind:      client.EventItemAdded,
		HostID:    sess.HostID,
		SessionID: sess.ID,
		ItemID:    "apr-live",
		Item: &client.Item{
			ID:        "apr-live",
			SessionID: sess.ID,
			TurnID:    sess.ActiveTurnID,
			Kind:      client.ItemApproval,
			Approval: &client.Approval{
				ID:       "apr-live",
				ToolName: "Bash",
				Command:  "rm -rf build",
				Risk:     client.RiskHigh,
				Decision: client.ApprovalPending,
			},
		},
	})
	settleFrames(tt)
	if !tt.HasText("等待你的授权") {
		t.Fatal("expected 等待你的授权 in transcript progress row when approval is pending during running turn")
	}
	if got := composerPlaceholderOf(t, tt); got != "处理上方授权，或直接回复" {
		t.Fatalf("approval placeholder = %q", got)
	}

	// Transition session state to SessionWaitingApproval -> desktop sidebar stays clean (no inline 等待你的授权), tooltip & placeholder stay in sync.
	sess.State = client.SessionWaitingApproval
	a.applyEvent(client.Event{Kind: client.EventSessionUpdated, HostID: sess.HostID, SessionID: sess.ID, Session: &sess})
	settleFrames(tt)
	if tt.HasText("等待你的授权") {
		t.Fatal("sidebar must stay icon-only during SessionWaitingApproval without inline 等待你的授权")
	}
	if tip, st := a.sidebarRowTooltipStatus(idleKey, client.SessionWaitingApproval, stringsFor(LangZH), LangZH); tip != "等待你的授权" || st != client.SessionWaitingApproval {
		t.Fatalf("approval sidebar tooltip = (%q, %s)", tip, st)
	}
	if got := composerPlaceholderOf(t, tt); got != "处理上方授权，或直接回复" {
		t.Fatalf("SessionWaitingApproval placeholder = %q", got)
	}

	// Resolve approval and enter SessionWaitingSubagents -> tooltip & placeholder switch.
	a.applyEvent(client.Event{
		Kind:      client.EventApprovalUpdate,
		HostID:    sess.HostID,
		SessionID: sess.ID,
		ItemID:    "apr-live",
		Item: &client.Item{
			ID:        "apr-live",
			SessionID: sess.ID,
			TurnID:    sess.ActiveTurnID,
			Kind:      client.ItemApproval,
			Approval: &client.Approval{
				ID:       "apr-live",
				ToolName: "Bash",
				Command:  "rm -rf build",
				Risk:     client.RiskHigh,
				Decision: client.ApprovalApproved,
			},
		},
	})
	sess.State = client.SessionWaitingSubagents
	a.applyEvent(client.Event{Kind: client.EventSessionUpdated, HostID: sess.HostID, SessionID: sess.ID, Session: &sess})
	settleFrames(tt)
	if tip, st := a.sidebarRowTooltipStatus(idleKey, client.SessionWaitingSubagents, stringsFor(LangZH), LangZH); tip != "等待后台任务" || st != client.SessionWaitingSubagents {
		t.Fatalf("subagents sidebar tooltip = (%q, %s)", tip, st)
	}
	if got := composerPlaceholderOf(t, tt); got != "回复 · Esc 停止" {
		t.Fatalf("waiting subagents placeholder = %q", got)
	}

	// Finish turn -> placeholder restores to default and progress text disappears.
	sess.State = client.SessionIdle
	sess.ActiveTurnID = ""
	a.applyEvent(client.Event{Kind: client.EventSessionUpdated, HostID: sess.HostID, SessionID: sess.ID, Session: &sess})
	settleFrames(tt)
	if got := composerPlaceholderOf(t, tt); got != "在 Shoal 中提问、编辑或运行" {
		t.Fatalf("post-turn idle placeholder = %q, want 在 Shoal 中提问、编辑或运行", got)
	}
	if tt.HasText("等待后台任务") || tt.HasText("等待你的授权") || tt.HasText("正在运行 2 条命令") || tt.HasText("正在回复") {
		t.Fatal("stale phase text remained after turn finished")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestTurnPhaseNarrowMobileAndThemesNoOverflow(t *testing.T) {
	t.Run("narrow tablet drops Esc hint and keeps sidebar icon-only in dark EN", func(t *testing.T) {
		mc := client.NewMockClient(client.MockOptions{})
		a := NewApp(mc, Options{Theme: ThemeDark, Lang: LangEN})
		a.sidebarWidth.Set(210)
		tt := newUITester(t, a.View, 680, 760)
		defer tt.Close()
		settleFrames(tt)

		p := a.sidebarPrefs.Peek()
		p.WorkingShelf = false
		a.saveSidebar(p)
		settleFrames(tt)

		key := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
		selectSessionAndWait(t, tt, a, key, false)
		sess := a.activeSess.Peek()
		sess.State = client.SessionRunning
		sess.ActiveTurnID = "t-narrow"
		a.applyEvent(client.Event{Kind: client.EventSessionUpdated, HostID: sess.HostID, SessionID: sess.ID, Session: &sess})
		list := append([]client.Session(nil), a.sessionsByH.Peek()[sess.HostID]...)
		for i := range list {
			if list[i].ID == sess.ID {
				list[i] = sess
			}
		}
		a.sessionsByH.Set(map[string][]client.Session{sess.HostID: list})
		a.applyEvent(client.Event{
			Kind:      client.EventItemAdded,
			HostID:    sess.HostID,
			SessionID: sess.ID,
			ItemID:    "read-1",
			Item: &client.Item{
				ID:        "read-1",
				SessionID: sess.ID,
				TurnID:    sess.ActiveTurnID,
				Kind:      client.ItemToolCall,
				Tool:      &client.ToolCall{Name: "Read", FilePath: "internal/ui/composer.go", Status: client.ToolRunning},
			},
		})
		settleFrames(tt)

		// Narrow composer width (< 420) drops "· Esc to stop".
		gotPh := composerPlaceholderOf(t, tt)
		if gotPh != "Queue a message" || strings.Contains(gotPh, "Esc") {
			t.Fatalf("narrow EN placeholder = %q, want Queue a message without Esc", gotPh)
		}

		// Transcript progress row shows "Reading 1 file" on a single line inside the viewport,
		// while the narrow sidebar stays icon-only without crowding the session title.
		row, ok := tt.Find("Codex 流式输出与取消验证 · codex · Working")
		if !ok {
			t.Fatalf("missing active sidebar row; texts=%v", tt.Texts())
		}
		statusRect, ok := tt.Find("Reading 1 file")
		if !ok {
			t.Fatal("missing Reading 1 file text in transcript progress")
		}
		if rectInside(statusRect, row) {
			t.Fatalf("narrow desktop sidebar should stay icon-only, found inline phase %+v inside row %+v", statusRect, row)
		}
		if statusRect.H > 22 || statusRect.X+statusRect.W > 680 {
			t.Fatalf("transcript phase label wrapped or overflowed: %+v", statusRect)
		}

		if u := tt.Untracked(); len(u) > 0 {
			t.Fatalf("unexpected untracked reads: %v", u)
		}
		assertNoFloatingOwnedWrites(t, tt)
	})

	t.Run("mobile list keeps original status and detail never mentions Esc", func(t *testing.T) {
		mc := client.NewMockClient(client.MockOptions{})
		a := NewApp(mc, Options{Theme: ThemeLight, Lang: LangZH})
		tt := newUITester(t, a.View, 390, 844)
		defer tt.Close()
		tt.SetInsets(59, 0, 34, 0)
		settleFrames(tt)

		// Mobile home list keeps original coarse status ("待审批") instead of redundant "等待你的授权".
		if !tt.HasText("待审批") || tt.HasText("等待你的授权") {
			t.Fatalf("mobile home list should keep 待审批 and not show 等待你的授权: %v", tt.Texts())
		}

		now := time.Now()
		host := "local-mac"
		activeKey := client.SessionKey{HostID: host, SessionID: "sess-codex-stream"}
		selectSessionAndWait(t, tt, a, activeKey, true)
		activeSess := a.activeSess.Peek()
		activeSess.State = client.SessionRunning
		activeSess.ActiveTurnID = "t-mob"
		activeSess.UpdatedAt = now
		a.setActiveSession(activeSess)
		a.setTranscriptRows([]*transcriptRow{
			newTranscriptRow(client.Item{
				ID: "m-cmd-1", TurnID: "t-mob", Kind: client.ItemToolCall,
				Tool: &client.ToolCall{Command: "go test", Status: client.ToolRunning},
			}),
			newTranscriptRow(client.Item{
				ID: "m-cmd-2", TurnID: "t-mob", Kind: client.ItemToolCall,
				Tool: &client.ToolCall{Command: "go vet", Status: client.ToolRunning},
			}),
		})
		settleFrames(tt)

		if got := composerPlaceholderOf(t, tt); got != "排队一条消息" || strings.Contains(got, "Esc") {
			t.Fatalf("mobile running placeholder = %q, want 排队一条消息 without Esc", got)
		}
		progRect, ok := tt.Find("正在运行 2 条命令")
		if !ok {
			t.Fatal("missing mobile transcript phase text")
		}
		if progRect.H > 22 || progRect.X+progRect.W > 390 {
			t.Fatalf("mobile transcript phase overflowed or wrapped: %+v", progRect)
		}

		// Waiting subagents on mobile also omits Esc.
		activeSess.State = client.SessionWaitingSubagents
		a.setActiveSession(activeSess)
		settleFrames(tt)
		if got := composerPlaceholderOf(t, tt); got != "回复" || strings.Contains(got, "Esc") {
			t.Fatalf("mobile waiting subagents placeholder = %q, want 回复", got)
		}

		// Idle on mobile uses ComposerHintShort ("发消息").
		activeSess.State = client.SessionIdle
		activeSess.ActiveTurnID = ""
		a.setActiveSession(activeSess)
		settleFrames(tt)
		if got := composerPlaceholderOf(t, tt); got != "发消息" {
			t.Fatalf("mobile idle placeholder = %q, want 发消息", got)
		}

		if u := tt.Untracked(); len(u) > 0 {
			t.Fatalf("unexpected untracked reads: %v", u)
		}
		assertNoFloatingOwnedWrites(t, tt)
	})
}

func TestTurnPhaseNewToolClassesFallbackInUI(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	a := NewApp(mc, Options{Theme: ThemeLight, Lang: LangZH})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	key := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
	selectSessionAndWait(t, tt, a, key, false)
	sess := a.activeSess.Peek()
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "turn-new-classes"
	a.setActiveSession(sess)

	cases := []struct {
		name   string
		tool   client.ToolCall
		wantZH string
		wantEN string
	}{
		{
			name:   "web_search",
			tool:   client.ToolCall{Name: "web_search", Category: "tool", Status: client.ToolRunning},
			wantZH: "正在搜索",
			wantEN: "Searching",
		},
		{
			name:   "web_fetch",
			tool:   client.ToolCall{Name: "Fetch https://go.dev", Category: "fetch", Status: client.ToolRunning},
			wantZH: "正在使用 1 个工具",
			wantEN: "Using 1 tool",
		},
		{
			name:   "update_plan",
			tool:   client.ToolCall{Name: "update_plan", Category: "tool", Status: client.ToolRunning},
			wantZH: "正在使用 1 个工具",
			wantEN: "Using 1 tool",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a.setTranscriptRows([]*transcriptRow{
				newTranscriptRow(client.Item{ID: "tc-" + tc.name, TurnID: sess.ActiveTurnID, Kind: client.ItemToolCall, Tool: &tc.tool}),
			})
			a.lang.Set(LangZH)
			settleFrames(tt)
			if !tt.HasExactText(tc.wantZH) {
				t.Fatalf("missing ZH phase text %q; texts=%q", tc.wantZH, tt.Texts())
			}
			if tip, st := a.sidebarRowTooltipStatus(key, client.SessionRunning, stringsFor(LangZH), LangZH); tip != tc.wantZH || st != client.SessionRunning {
				t.Fatalf("ZH sidebar tooltip = (%q, %s), want (%q, running)", tip, st, tc.wantZH)
			}
			if got := composerPlaceholderOf(t, tt); got == "" {
				t.Fatal("ZH composer placeholder must not be empty")
			}

			a.lang.Set(LangEN)
			settleFrames(tt)
			if !tt.HasExactText(tc.wantEN) {
				t.Fatalf("missing EN phase text %q; texts=%q", tc.wantEN, tt.Texts())
			}
			if tip, st := a.sidebarRowTooltipStatus(key, client.SessionRunning, stringsFor(LangEN), LangEN); tip != tc.wantEN || st != client.SessionRunning {
				t.Fatalf("EN sidebar tooltip = (%q, %s), want (%q, running)", tip, st, tc.wantEN)
			}
			if got := composerPlaceholderOf(t, tt); got == "" {
				t.Fatal("EN composer placeholder must not be empty")
			}
		})
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}
