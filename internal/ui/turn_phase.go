package ui

import (
	"fmt"
	"strings"

	"github.com/XGrin/Shoal/internal/client"
)

type toolClass uint8

const (
	toolClassOther toolClass = iota
	toolClassCommand
	toolClassRead
	toolClassEdit
	toolClassSearch
	toolClassWebSearch
	toolClassWebFetch
	toolClassPlan
	toolClassCount
)

type toolTitlePrefix struct {
	prefix string
	class  toolClass
}

// toolKindTitles splits a shared tool category by title prefix before falling
// back to toolClassTable (for example, ACP reports both WebSearch and WebFetch
// under kind "fetch").
var toolKindTitles = map[string][]toolTitlePrefix{
	"fetch": {
		{prefix: `search "`, class: toolClassWebSearch},
		{prefix: "web search", class: toolClassWebSearch},
		{prefix: "websearch", class: toolClassWebSearch},
		{prefix: "web_search", class: toolClassWebSearch},
	},
	"search": {
		{prefix: "web search", class: toolClassWebSearch},
		{prefix: "websearch", class: toolClassWebSearch},
		{prefix: "web_search", class: toolClassWebSearch},
	},
}

// Single classification table shared across Category and Name lookups.
var toolClassTable = map[string]toolClass{
	// Command execution
	"execute":  toolClassCommand,
	"shell":    toolClassCommand,
	"bash":     toolClassCommand,
	"exec":     toolClassCommand,
	"command":  toolClassCommand,
	"run":      toolClassCommand,
	"terminal": toolClassCommand,

	// File reads
	"read":      toolClassRead,
	"read_file": toolClassRead,
	"readfile":  toolClassRead,
	"view":      toolClassRead,
	"view_file": toolClassRead,
	"file_read": toolClassRead,
	"open_file": toolClassRead,
	"cat":       toolClassRead,

	// File edits / writes
	"edit":               toolClassEdit,
	"write":              toolClassEdit,
	"edit_file":          toolClassEdit,
	"write_file":         toolClassEdit,
	"writefile":          toolClassEdit,
	"patch":              toolClassEdit,
	"apply_patch":        toolClassEdit,
	"str_replace":        toolClassEdit,
	"str_replace_editor": toolClassEdit,
	"multiedit":          toolClassEdit,
	"multi_edit":         toolClassEdit,
	"notebookedit":       toolClassEdit,
	"notebook_edit":      toolClassEdit,
	"create_file":        toolClassEdit,
	"delete_file":        toolClassEdit,
	"delete":             toolClassEdit,
	"move":               toolClassEdit,
	"file_edit":          toolClassEdit,
	"file_write":         toolClassEdit,

	// Search / listing
	"search":                toolClassSearch,
	"grep":                  toolClassSearch,
	"glob":                  toolClassSearch,
	"find":                  toolClassSearch,
	"rg":                    toolClassSearch,
	"ripgrep":               toolClassSearch,
	"ls":                    toolClassSearch,
	"list_dir":              toolClassSearch,
	"grep_search":           toolClassSearch,
	"find_files":            toolClassSearch,
	"find_by_name":          toolClassSearch,
	"code_search":           toolClassSearch,
	"shoal_sessions_search": toolClassSearch,

	// Web search
	"websearch":  toolClassWebSearch,
	"web_search": toolClassWebSearch,

	// Web fetch
	"fetch":     toolClassWebFetch,
	"webfetch":  toolClassWebFetch,
	"web_fetch": toolClassWebFetch,
	"open_url":  toolClassWebFetch,
	"read_url":  toolClassWebFetch,

	// Plan updates
	"todo_write":  toolClassPlan,
	"todowrite":   toolClassPlan,
	"update_plan": toolClassPlan,
	"plan":        toolClassPlan,
	"write_plan":  toolClassPlan,
}

// classifyTool maps a tool call to a user-facing phase bucket: an explicit Command
// always counts as command execution; otherwise Category title-prefix rules and
// Category are checked before Name.
func classifyTool(tc client.ToolCall) toolClass {
	if strings.TrimSpace(tc.Command) != "" {
		return toolClassCommand
	}
	cat := strings.ToLower(strings.TrimSpace(tc.Category))
	name := strings.ToLower(strings.TrimSpace(tc.Name))
	for _, rule := range toolKindTitles[cat] {
		if strings.HasPrefix(name, rule.prefix) {
			return rule.class
		}
	}
	if cls := toolClassTable[cat]; cls != toolClassOther {
		return cls
	}
	return toolClassTable[name]
}

type turnPhaseKind uint8

const (
	phaseNone turnPhaseKind = iota
	phaseWorktreeSetupFailed
	phaseWaitingApproval
	phaseWaitingAnswer
	phaseWaitingSubagents
	phaseRunningCommands
	phaseReadingFiles
	phaseEditingFiles
	phaseSearching
	phaseUsingTools
	phaseReplying
	phaseThinking
	phaseCount
)

// toolClassPhase maps each toolClass to the live turn phase shown while calls
// of that class are running. Unmapped classes fall back to phaseUsingTools.
var toolClassPhase = [toolClassCount]turnPhaseKind{
	toolClassOther:     phaseUsingTools,
	toolClassCommand:   phaseRunningCommands,
	toolClassRead:      phaseReadingFiles,
	toolClassEdit:      phaseEditingFiles,
	toolClassSearch:    phaseSearching,
	toolClassWebSearch: phaseSearching,
	toolClassWebFetch:  phaseUsingTools,
	toolClassPlan:      phaseUsingTools,
}

var runningPhaseOrder = [...]turnPhaseKind{
	phaseRunningCommands,
	phaseReadingFiles,
	phaseEditingFiles,
	phaseSearching,
	phaseUsingTools,
}

type turnPhaseState struct {
	kind         turnPhaseKind
	count        int
	interrupting bool
	steering     bool
}

func rowMatchesActiveTurn(r *transcriptRow, sess client.Session) bool {
	if sess.ActiveTurnID == "" {
		return true
	}
	return r.turnID == sess.ActiveTurnID
}

// turnPhase derives the current turn's user-facing activity phase from existing
// session, transcript, approval, and queue signals in strict priority order.
func turnPhase(sess client.Session, rows []*transcriptRow, approval *transcriptRow, waiting queueWait) turnPhaseState {
	interrupting := waiting == queueInterrupting
	if approval != nil && approval.question != nil {
		return turnPhaseState{kind: phaseWaitingAnswer, interrupting: interrupting}
	}
	if approval != nil || sess.State == client.SessionWaitingApproval {
		return turnPhaseState{kind: phaseWaitingApproval, interrupting: interrupting}
	}
	if sess.State == client.SessionWaitingSubagents {
		return turnPhaseState{kind: phaseWaitingSubagents, interrupting: interrupting}
	}
	if worktreeSetupBlockingTurn(sess) && worktreeSetupFailed(sess) {
		return turnPhaseState{kind: phaseWorktreeSetupFailed}
	}
	if sess.State != client.SessionRunning {
		return turnPhaseState{kind: phaseNone}
	}

	var counts [phaseCount]int
	replying := false
	for _, r := range rows {
		if r == nil || !rowMatchesActiveTurn(r, sess) {
			continue
		}
		switch r.kind {
		case client.ItemToolCall:
			if r.tool != nil {
				tc := r.tool.Get()
				if toolEffectiveStatus(tc) == client.ToolRunning {
					pk := toolClassPhase[classifyTool(tc)]
					if pk == phaseNone {
						pk = phaseUsingTools
					}
					counts[pk]++
				}
			}
		case client.ItemAssistantMessage:
			if r.done != nil && !r.done.Get() {
				replying = true
			}
		}
	}

	for _, pk := range runningPhaseOrder {
		if counts[pk] > 0 {
			return turnPhaseState{kind: pk, count: counts[pk], interrupting: interrupting}
		}
	}
	if replying {
		return turnPhaseState{kind: phaseReplying, interrupting: interrupting}
	}
	return turnPhaseState{kind: phaseThinking, interrupting: interrupting}
}

func (a *App) computeActiveTurnPhase() turnPhaseState {
	key := a.activeKey.Get()
	a.compose.revision.Get()
	waiting := a.compose.waiting[key]
	sess := a.activeSess.Get()
	steering := false
	if a.shellApp().appPrefs.Get().RunningSend == "steer" {
		if sess.State == client.SessionRunning && a.canSteerSession(hostByID(a.hosts.Get(), key.HostID), sess.Provider) {
			steering = true
		} else {
			waiting = queueInterrupting
		}
	}
	approval := a.pendingApproval()
	if approval != nil || sess.State == client.SessionWaitingApproval || sess.State == client.SessionWaitingSubagents || (worktreeSetupBlockingTurn(sess) && worktreeSetupFailed(sess)) || sess.State != client.SessionRunning {
		return turnPhase(sess, nil, approval, waiting)
	}
	rows := a.rows.Get()
	if sess.ActiveTurnID != "" {
		if entry := a.transcriptIndex.turns[sess.ActiveTurnID]; entry != nil {
			rows = entry.phaseRows
		} else {
			rows = nil
		}
	}
	st := turnPhase(sess, rows, approval, waiting)
	st.steering = steering
	return st
}

func (a *App) activeTurnPhase() turnPhaseState {
	return a.activeTurnPhaseMemo.Get()
}

func phaseText(kind turnPhaseKind, n int, lang Lang) string {
	switch kind {
	case phaseWorktreeSetupFailed:
		return wtSetupFailedTitle[lang]
	case phaseWaitingAnswer:
		return lang.approvalText("等待你的回答", "Waiting for your answer")
	case phaseWaitingApproval:
		return [2]string{"等待你的授权", "Waiting for approval"}[lang]
	case phaseWaitingSubagents:
		return [2]string{"等待后台任务", "Waiting for background tasks"}[lang]
	case phaseRunningCommands:
		if lang == LangEN {
			if n == 1 {
				return "Running 1 command"
			}
			return fmt.Sprintf("Running %d commands", n)
		}
		return fmt.Sprintf("正在运行 %d 条命令", n)
	case phaseReadingFiles:
		if lang == LangEN {
			if n == 1 {
				return "Reading 1 file"
			}
			return fmt.Sprintf("Reading %d files", n)
		}
		return fmt.Sprintf("正在读取 %d 个文件", n)
	case phaseEditingFiles:
		if lang == LangEN {
			if n == 1 {
				return "Editing 1 file"
			}
			return fmt.Sprintf("Editing %d files", n)
		}
		return fmt.Sprintf("正在编辑 %d 个文件", n)
	case phaseSearching:
		return [2]string{"正在搜索", "Searching"}[lang]
	case phaseUsingTools:
		if lang == LangEN {
			if n == 1 {
				return "Using 1 tool"
			}
			return fmt.Sprintf("Using %d tools", n)
		}
		return fmt.Sprintf("正在使用 %d 个工具", n)
	case phaseReplying:
		return [2]string{"正在回复", "Replying"}[lang]
	case phaseThinking:
		return [2]string{"正在思考", "Thinking"}[lang]
	default:
		return ""
	}
}

// jumpToLatestCopy is what the jump-to-latest pill shows and what assistive
// technology calls it: the live phase while the turn runs, what waits for the
// user or stopped the turn, a reply unseen, and the plain action at rest. The
// text of a running phase or on a phone is the state alone; the label always
// names the action too.
func (a *App) jumpToLatestCopy(short bool) (text, label string) {
	cp := a.str()
	lang := a.lang.Get()
	phase := a.activeTurnPhase()
	state := ""
	switch {
	case phase.kind == phaseWaitingAnswer:
		state = phaseText(phase.kind, 0, lang)
	case phase.kind == phaseWaitingApproval:
		state = phaseText(phaseWaitingApproval, 0, lang)
	case a.activeSess.Get().State == client.SessionError:
		state = sideStopped[lang]
	case phase.kind != phaseNone:
		state = phaseText(phase.kind, phase.count, lang)
	case a.unseenSinceScroll.Get() > 0:
		state = cp.NewReply
	}
	if state == "" {
		return cp.JumpToLatest, cp.JumpToLatest
	}
	label = state + " · " + cp.JumpToLatest
	text = label
	if short || phase.kind != phaseNone && phase.kind != phaseWaitingApproval {
		text = state
	}
	return text, label
}

func composerPlaceholder(phase turnPhaseState, short bool, lang Lang) string {
	cp := stringsFor(lang)
	switch phase.kind {
	case phaseNone:
		if short {
			return cp.ComposerHintShort
		}
		return cp.ComposerHint
	case phaseWorktreeSetupFailed:
		if short {
			return wtSetupComposerFailedMob[lang]
		}
		return wtSetupComposerFailed[lang]
	case phaseWaitingAnswer:
		return lang.approvalText("请在上方回答问题", "Answer the questions above")
	case phaseWaitingApproval:
		if lang == LangEN {
			if short {
				return "Approve above, or reply"
			}
			return "Handle approval above, or reply"
		}
		return "处理上方授权，或直接回复"
	case phaseWaitingSubagents:
		if short {
			return [2]string{"回复…", "Reply…"}[lang]
		}
		return [2]string{"回复… · Esc 停止", "Reply… · Esc to stop"}[lang]
	default:
		if phase.steering {
			if short {
				return [2]string{"引导当前回合", "Steer active turn"}[lang]
			}
			return [2]string{"引导当前回合 · Esc 停止", "Steer active turn · Esc to stop"}[lang]
		}
		if phase.interrupting {
			if short {
				return [2]string{"立即发送 · 打断当前回合", "Send now · interrupts turn"}[lang]
			}
			return [2]string{"立即发送 · 打断当前回合 · Esc 停止", "Send now · interrupts turn · Esc to stop"}[lang]
		}
		if short {
			return [2]string{"排队一条消息", "Queue a message"}[lang]
		}
		return [2]string{"排队一条消息 · Esc 停止", "Queue a message · Esc to stop"}[lang]
	}
}

func phaseSessionState(kind turnPhaseKind, fallback client.SessionState) client.SessionState {
	switch kind {
	case phaseWorktreeSetupFailed:
		return client.SessionError
	case phaseWaitingAnswer, phaseWaitingApproval:
		return client.SessionWaitingApproval
	case phaseWaitingSubagents:
		return client.SessionWaitingSubagents
	case phaseNone:
		return fallback
	default:
		return client.SessionRunning
	}
}

// sidebarRowTooltipStatus resolves the hover tooltip text and icon state for a
// desktop sidebar row without adding inline text that crowds the session title.
// The active session uses the detailed turnPhase copy; other sessions keep the
// coarse sidebarRowStatus state.
func (a *App) sidebarRowTooltipStatus(key client.SessionKey, effState client.SessionState, cp copySet, lang Lang) (string, client.SessionState) {
	if a.activeKey.Get() == key {
		p := a.activeTurnPhase()
		if t := phaseText(p.kind, p.count, lang); t != "" {
			return t, phaseSessionState(p.kind, effState)
		}
	}
	if effState != client.SessionIdle {
		return sessionStatusText(cp, effState), effState
	}
	return "", client.SessionIdle
}
