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
		{turnPhaseState{kind: phaseNone}, false, LangZH, "随便问…", false},
		{turnPhaseState{kind: phaseNone}, true, LangZH, "发消息…", false},
		{turnPhaseState{kind: phaseNone}, false, LangEN, "Do anything…", false},
		{turnPhaseState{kind: phaseNone}, true, LangEN, "Message", false},
		{turnPhaseState{kind: phaseThinking}, false, LangZH, "排队一条消息 · Esc 停止", true},
		{turnPhaseState{kind: phaseThinking}, true, LangZH, "排队一条消息", false},
		{turnPhaseState{kind: phaseThinking}, false, LangEN, "Queue a message · Esc to stop", true},
		{turnPhaseState{kind: phaseThinking}, true, LangEN, "Queue a message", false},
		{turnPhaseState{kind: phaseRunningCommands, count: 2, interrupting: true}, false, LangZH, "立即发送 · 打断当前回合 · Esc 停止", true},
		{turnPhaseState{kind: phaseRunningCommands, count: 2, interrupting: true}, true, LangZH, "立即发送 · 打断当前回合", false},
		{turnPhaseState{kind: phaseRunningCommands, count: 2, interrupting: true}, false, LangEN, "Send now · interrupts turn · Esc to stop", true},
		{turnPhaseState{kind: phaseRunningCommands, count: 2, interrupting: true}, true, LangEN, "Send now · interrupts turn", false},
		{turnPhaseState{kind: phaseWaitingSubagents}, false, LangZH, "回复… · Esc 停止", true},
		{turnPhaseState{kind: phaseWaitingSubagents}, true, LangZH, "回复…", false},
		{turnPhaseState{kind: phaseWaitingSubagents}, false, LangEN, "Reply… · Esc to stop", true},
		{turnPhaseState{kind: phaseWaitingSubagents}, true, LangEN, "Reply…", false},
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
	a.selectSession(idleKey, false)
	settleFrames(tt)
	if got := composerPlaceholderOf(t, tt); got != "随便问…" {
		t.Fatalf("idle placeholder = %q, want 随便问…", got)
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

	// Expect two occurrences of "正在运行 2 条命令": transcript progress row + active sidebar row.
	if n := countTextOccurrences(tt.Texts(), "正在运行 2 条命令"); n < 2 {
		t.Fatalf("expected 正在运行 2 条命令 in both transcript and sidebar, got %d occurrences: %v", n, tt.Texts())
	}
	// Non-active waiting-approval session keeps coarse status icon only (no active-session phase text leak).
	if tt.HasText("等待你的授权") {
		t.Fatal("non-active waiting-approval session should not display active phase text in sidebar")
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

	// Complete commands and stream an assistant reply -> sidebar switches to "正在回复".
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
		t.Fatalf("expected 正在回复 in sidebar while assistant streams: %v", tt.Texts())
	}

	// Hang an approval -> sidebar shows "等待你的授权" and placeholder switches.
	sess.State = client.SessionWaitingApproval
	a.applyEvent(client.Event{Kind: client.EventSessionUpdated, HostID: sess.HostID, SessionID: sess.ID, Session: &sess})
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
		t.Fatal("expected 等待你的授权 when approval is pending")
	}
	if got := composerPlaceholderOf(t, tt); got != "处理上方授权，或直接回复" {
		t.Fatalf("approval placeholder = %q", got)
	}

	// Resolve approval and enter SessionWaitingSubagents -> sidebar shows "等待后台任务", placeholder switches.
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
	if !tt.HasText("等待后台任务") {
		t.Fatal("expected 等待后台任务 while waiting for subagents")
	}
	if got := composerPlaceholderOf(t, tt); got != "回复… · Esc 停止" {
		t.Fatalf("waiting subagents placeholder = %q", got)
	}

	// Finish turn -> placeholder restores to "随便问…" and phase text disappears.
	sess.State = client.SessionIdle
	sess.ActiveTurnID = ""
	a.applyEvent(client.Event{Kind: client.EventSessionUpdated, HostID: sess.HostID, SessionID: sess.ID, Session: &sess})
	settleFrames(tt)
	if got := composerPlaceholderOf(t, tt); got != "随便问…" {
		t.Fatalf("post-turn idle placeholder = %q, want 随便问…", got)
	}
	if tt.HasText("等待后台任务") || tt.HasText("等待你的授权") || tt.HasText("正在运行 2 条命令") {
		t.Fatal("stale phase text remained after turn finished")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestTurnPhaseNarrowMobileAndThemesNoOverflow(t *testing.T) {
	t.Run("narrow tablet drops Esc hint and sidebar stays single-line in dark EN", func(t *testing.T) {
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
		a.selectSession(key, false)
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

		// Active sidebar row status fits inside row bounds on a single line.
		row, ok := tt.Find("Codex 流式输出与取消验证 · codex · Working")
		if !ok {
			t.Fatalf("missing active sidebar row; texts=%v", tt.Texts())
		}
		statusRect, ok := tt.Find("Reading 1 file")
		if !ok {
			t.Fatal("missing Reading 1 file text")
		}
		if !rectInside(statusRect, row) {
			t.Fatalf("sidebar phase label %+v overflowed narrow row %+v", statusRect, row)
		}
		if statusRect.H > 22 {
			t.Fatalf("phase label wrapped vertically: %+v", statusRect)
		}
		if row.W <= 0 || row.H > 50 {
			t.Fatalf("unexpected narrow sidebar row bounds: %+v", row)
		}

		if u := tt.Untracked(); len(u) > 0 {
			t.Fatalf("unexpected untracked reads: %v", u)
		}
		assertNoFloatingOwnedWrites(t, tt)
	})

	t.Run("mobile list and detail never mention Esc and keep single-line status", func(t *testing.T) {
		mc := client.NewMockClient(client.MockOptions{})
		a := NewApp(mc, Options{Theme: ThemeLight, Lang: LangZH})
		tt := newUITester(t, a.View, 390, 844)
		defer tt.Close()
		tt.SetInsets(59, 0, 34, 0)
		settleFrames(tt)

		now := time.Now()
		host := "local-mac"
		p := a.sidebarPrefs.Peek()
		p.WorkingShelf = false
		a.saveSidebar(p)
		settleFrames(tt)

		// Put active session into running state with 2 commands, plus another non-active running session.
		activeKey := client.SessionKey{HostID: host, SessionID: "sess-codex-stream"}
		a.selectSession(activeKey, false)
		activeSess := a.activeSess.Peek()
		activeSess.State = client.SessionRunning
		activeSess.ActiveTurnID = "t-mob"
		otherSess := client.Session{
			ID:          "sess-other-run",
			HostID:      host,
			WorkspaceID: "ws-shoal",
			Title:       "后台运行会话",
			Provider:    client.ProviderCodex,
			State:       client.SessionRunning,
			UpdatedAt:   now,
		}
		list := append([]client.Session(nil), a.sessionsByH.Peek()[host]...)
		for i := range list {
			if list[i].ID == activeSess.ID {
				list[i] = activeSess
			}
		}
		list = append(list, otherSess)
		a.sessionsByH.Set(map[string][]client.Session{host: list})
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

		// Mobile home list: active session shows phase text, other running session keeps coarse "运行中".
		activeRow, ok := tt.Find("Codex 流式输出与取消验证 · codex · 运行中")
		if !ok {
			t.Fatal("missing active mobile row")
		}
		phaseRect, ok := tt.Find("正在运行 2 条命令")
		if !ok || !rectInside(phaseRect, activeRow) {
			t.Fatalf("mobile active phase %+v not inside row %+v", phaseRect, activeRow)
		}
		if phaseRect.H > 22 {
			t.Fatalf("mobile active phase wrapped: %+v", phaseRect)
		}
		otherRow, ok := tt.Find("后台运行会话 · codex · 运行中")
		if !ok {
			t.Fatal("missing other running mobile row")
		}
		otherStatus, ok := tt.Find("运行中")
		if !ok || !rectInside(otherStatus, otherRow) {
			t.Fatalf("other session coarse status %+v not inside row %+v", otherStatus, otherRow)
		}

		// Navigate into mobile session detail view -> placeholder never mentions Esc and progress stays single-line.
		a.selectSession(activeKey, true)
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
		if got := composerPlaceholderOf(t, tt); got != "回复…" || strings.Contains(got, "Esc") {
			t.Fatalf("mobile waiting subagents placeholder = %q, want 回复…", got)
		}

		// Idle on mobile uses ComposerHintShort ("发消息…").
		activeSess.State = client.SessionIdle
		activeSess.ActiveTurnID = ""
		a.setActiveSession(activeSess)
		settleFrames(tt)
		if got := composerPlaceholderOf(t, tt); got != "发消息…" {
			t.Fatalf("mobile idle placeholder = %q, want 发消息…", got)
		}

		if u := tt.Untracked(); len(u) > 0 {
			t.Fatalf("unexpected untracked reads: %v", u)
		}
		assertNoFloatingOwnedWrites(t, tt)
	})
}
