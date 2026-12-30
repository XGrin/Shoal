package ui

import (
	"fmt"
	"strings"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
)

type appPrefsUI struct {
	appPrefs          *myui.Signal[client.AppPrefs]
	lastSavedAppPrefs client.AppPrefs
	mdRevision        *myui.Signal[int]

	// Persistent switch signals so Settings switches remain mounted across toggles
	// and play their native slide animation smoothly.
	alwaysOnTopSig        *myui.Signal[bool]
	openAtLoginSig        *myui.Signal[bool]
	lastSavedOpenAtLogin  bool
	restoreLastSessSig    *myui.Signal[bool]
	restoreSplitLayoutSig *myui.Signal[bool]
	confirmQuitSig        *myui.Signal[bool]
	restoreOnCancelSig    *myui.Signal[bool]
	autoLinkGitHubSig     *myui.Signal[bool]
	wrapCodeSig           *myui.Signal[bool]
	autoCollapseStepsSig  *myui.Signal[bool]
	notifyApprovalSig     *myui.Signal[bool]
	notifyTurnFinishedSig *myui.Signal[bool]
	notifyErrorSig        *myui.Signal[bool]
	notifySoundSig        *myui.Signal[bool]
	notifyDockBadgeSig    *myui.Signal[bool]
	termCopySelectSig     *myui.Signal[bool]
	termOptionAltSig      *myui.Signal[bool]
	diffWrapSig           *myui.Signal[bool]
	termFontDraft         *myui.Signal[string]

	keepAwakeActive     bool
	lastBadgeCount      int
	recordingShortcutID *myui.Signal[string]
	shortcutRecordHint  *myui.Signal[shortcutRecordFeedback]
}

func newAppPrefsUI(p client.AppPrefs, openAtLogin bool) appPrefsUI {
	p = p.Clone().Normalized()
	return appPrefsUI{
		appPrefs:              myui.NewSignalFunc(p, nil),
		lastSavedAppPrefs:     p,
		mdRevision:            myui.NewSignal(0),
		alwaysOnTopSig:        myui.NewSignal(p.AlwaysOnTop),
		openAtLoginSig:        myui.NewSignal(openAtLogin),
		lastSavedOpenAtLogin:  openAtLogin,
		restoreLastSessSig:    myui.NewSignal(p.RestoreLastSession),
		restoreSplitLayoutSig: myui.NewSignal(p.RestoreSplitLayout),
		confirmQuitSig:        myui.NewSignal(p.ConfirmQuit),
		restoreOnCancelSig:    myui.NewSignal(p.RestoreOnCancel),
		autoLinkGitHubSig:     myui.NewSignal(p.AutoLinkGitHubCompletion),
		wrapCodeSig:           myui.NewSignal(p.WrapCodeBlocks),
		autoCollapseStepsSig:  myui.NewSignal(p.AutoCollapseSteps),
		notifyApprovalSig:     myui.NewSignal(p.NotifyApproval),
		notifyTurnFinishedSig: myui.NewSignal(p.NotifyTurnFinished),
		notifyErrorSig:        myui.NewSignal(p.NotifyError),
		notifySoundSig:        myui.NewSignal(p.NotifySound),
		notifyDockBadgeSig:    myui.NewSignal(p.NotifyDockBadge),
		termCopySelectSig:     myui.NewSignal(p.TerminalCopySelect),
		termOptionAltSig:      myui.NewSignal(p.TerminalOptionAlt),
		diffWrapSig:           myui.NewSignal(p.DiffWrapLines),
		termFontDraft:         myui.NewSignal(p.TerminalFontFamily),
		lastBadgeCount:        -1,
		recordingShortcutID:   myui.NewSignal(""),
		shortcutRecordHint:    myui.NewSignal(shortcutRecordFeedback{}),
	}
}

func themeModeToString(m ThemeMode) string {
	switch m {
	case ThemeLight:
		return "light"
	case ThemeDark:
		return "dark"
	default:
		return "system"
	}
}

func langToString(l Lang) string {
	if l == LangEN {
		return "en"
	}
	return "zh"
}

func (a *App) syncAppPrefSignals(p client.AppPrefs) {
	if a.alwaysOnTopSig.Peek() != p.AlwaysOnTop {
		a.alwaysOnTopSig.Set(p.AlwaysOnTop)
	}
	if a.restoreLastSessSig.Peek() != p.RestoreLastSession {
		a.restoreLastSessSig.Set(p.RestoreLastSession)
	}
	if a.restoreSplitLayoutSig.Peek() != p.RestoreSplitLayout {
		a.restoreSplitLayoutSig.Set(p.RestoreSplitLayout)
	}
	if a.confirmQuitSig.Peek() != p.ConfirmQuit {
		a.confirmQuitSig.Set(p.ConfirmQuit)
	}
	if a.restoreOnCancelSig.Peek() != p.RestoreOnCancel {
		a.restoreOnCancelSig.Set(p.RestoreOnCancel)
	}
	if a.autoLinkGitHubSig.Peek() != p.AutoLinkGitHubCompletion {
		a.autoLinkGitHubSig.Set(p.AutoLinkGitHubCompletion)
	}
	if a.wrapCodeSig.Peek() != p.WrapCodeBlocks {
		a.wrapCodeSig.Set(p.WrapCodeBlocks)
	}
	if a.autoCollapseStepsSig.Peek() != p.AutoCollapseSteps {
		a.autoCollapseStepsSig.Set(p.AutoCollapseSteps)
	}
	if a.notifyApprovalSig.Peek() != p.NotifyApproval {
		a.notifyApprovalSig.Set(p.NotifyApproval)
	}
	if a.notifyTurnFinishedSig.Peek() != p.NotifyTurnFinished {
		a.notifyTurnFinishedSig.Set(p.NotifyTurnFinished)
	}
	if a.notifyErrorSig.Peek() != p.NotifyError {
		a.notifyErrorSig.Set(p.NotifyError)
	}
	if a.notifySoundSig.Peek() != p.NotifySound {
		a.notifySoundSig.Set(p.NotifySound)
	}
	if a.notifyDockBadgeSig.Peek() != p.NotifyDockBadge {
		a.notifyDockBadgeSig.Set(p.NotifyDockBadge)
	}
	if a.termCopySelectSig.Peek() != p.TerminalCopySelect {
		a.termCopySelectSig.Set(p.TerminalCopySelect)
	}
	if a.termOptionAltSig.Peek() != p.TerminalOptionAlt {
		a.termOptionAltSig.Set(p.TerminalOptionAlt)
	}
	if a.diffWrapSig.Peek() != p.DiffWrapLines {
		a.diffWrapSig.Set(p.DiffWrapLines)
	}
}

func (a *App) setThemeMode(mode ThemeMode) {
	a.themeMode.Set(mode)
	a.updateAppPrefs(func(p *client.AppPrefs) {
		p.Theme = themeModeToString(mode)
	})
}

func (a *App) setLang(lang Lang) {
	a.lang.Set(lang)
	a.updateAppPrefs(func(p *client.AppPrefs) {
		p.Language = langToString(lang)
	})
}

func (a *App) setAutoLinkGitHub(on bool) {
	shell := a.shellApp()
	if shell.autoLinkGitHubSig.Peek() != on {
		shell.autoLinkGitHubSig.Set(on)
	}
	if on != shell.appPrefs.Peek().AutoLinkGitHubCompletion {
		shell.updateAppPrefs(func(p *client.AppPrefs) { p.AutoLinkGitHubCompletion = on })
	}
}

func (a *App) setOpenAtLogin(on bool) {
	prev := a.lastSavedOpenAtLogin
	if on == prev {
		return
	}
	if a.setOpenAtLoginHook != nil {
		if err := a.setOpenAtLoginHook(on); err != nil {
			a.openAtLoginSig.Set(prev)
			a.setClientErr(err)
			return
		}
	}
	a.lastSavedOpenAtLogin = on
}

func (a *App) updateAppPrefs(mutate func(*client.AppPrefs)) {
	shell := a.shellApp()
	prev := shell.appPrefs.Peek().Clone()
	next := prev.Clone()
	mutate(&next)
	next = next.Normalized()

	if shell.setAppPrefs != nil {
		if err := shell.setAppPrefs(next); err != nil {
			shell.syncAppPrefSignals(prev)
			shell.setClientErr(err)
			return
		}
	}

	shell.lastSavedAppPrefs = next
	shell.appPrefs.Set(next)
	shell.syncAppPrefSignals(next)
	shell.applyAppPrefsSideEffects(prev, next)
}

func (a *App) applyAppPrefsSideEffects(prev, next client.AppPrefs) {
	// Markdown typography & code block wrap
	if prev.TextSize != next.TextSize || prev.CodeSize != next.CodeSize || prev.WrapCodeBlocks != next.WrapCodeBlocks {
		a.applyMarkdownPrefs(next)
		for _, rt := range a.splitPanes {
			if rt != nil && rt.app != nil {
				rt.app.applyMarkdownPrefs(next)
			}
		}
		a.mdRevision.Set(a.mdRevision.Peek() + 1)
	}

	// Row expansion defaults applied immediately to currently mounted rows
	if prev.ThinkingDefault != next.ThinkingDefault || prev.AutoExpandTools != next.AutoExpandTools {
		for _, r := range a.rows.Peek() {
			if r.kind == client.ItemThinking && r.expanded != nil && prev.ThinkingDefault != next.ThinkingDefault {
				r.expanded.Set(next.ThinkingDefault == "expanded")
			}
			if r.kind == client.ItemToolCall && r.expanded != nil && r.tool != nil && prev.AutoExpandTools != next.AutoExpandTools {
				switch next.AutoExpandTools {
				case "all":
					r.expanded.Set(true)
				case "failed":
					r.expanded.Set(toolEffectiveStatus(r.tool.Peek()) == client.ToolFailed)
				default:
					r.expanded.Set(false)
				}
			}
		}
	}

	// Default diff layout & wrap lines applied to open diffs and panel git states
	if prev.DefaultDiffLayout != next.DefaultDiffLayout {
		layoutIdx := 0
		if next.DefaultDiffLayout == "split" {
			layoutIdx = 1
		}
		a.setDiffLayout(layoutIdx)
	}
	if prev.DiffWrapLines != next.DiffWrapLines {
		for _, e := range a.diffs.Peek() {
			if e != nil && e.state != nil {
				e.state.Wrap = next.DiffWrapLines
			}
		}
		for _, ps := range a.panelSessions {
			if ps != nil && ps.git != nil {
				ps.git.wrap.Set(next.DiffWrapLines)
			}
		}
	}

	// Open terminal font updates
	if prev.TerminalFontFamily != next.TerminalFontFamily || prev.TerminalFontSize != next.TerminalFontSize {
		a.syncOpenTerminalsFont(next)
	}

	// Desktop keep-awake and dock badge
	if prev.PreventSleep != next.PreventSleep {
		a.syncKeepAwake()
	}
	if prev.NotifyDockBadge != next.NotifyDockBadge {
		a.syncDockBadge()
	}

	// Default agent/permission updates when currently composing an empty draft
	if a.activeKey.Peek().SessionID == "" {
		if prev.DefaultAgent != next.DefaultAgent {
			if h := a.chatTargetHostPeek(); h.ID != "" {
				a.syncDefaultProviderForHost(h)
			}
		}
		if prev.DefaultPermission != next.DefaultPermission {
			a.permission.Set(next.DefaultPermission)
			a.normalizePermissionFor(a.chatTargetHostPeek(), client.Provider(a.provider.Peek()), client.Session{})
		}
	}
}

func (a *App) applyMarkdownPrefs(p client.AppPrefs) {
	if a.mdOpts.Theme != nil {
		a.mdOpts.Theme.FontSize = textSizeDIP(p.TextSize)
		a.mdOpts.Theme.CodeSize = codeSizeEm(p.CodeSize)
		a.mdOpts.Theme.InlineCodeSize = codeSizeEm(p.CodeSize)
	}
	a.mdOpts.WrapCode = p.WrapCodeBlocks
}

func (a *App) applyRowExpandPrefs(r *transcriptRow) {
	if r == nil || r.expanded == nil {
		return
	}
	p := a.shellApp().appPrefs.Peek()
	switch r.kind {
	case client.ItemThinking:
		if p.ThinkingDefault == "expanded" {
			r.expanded.Set(true)
		}
	case client.ItemToolCall:
		if r.tool == nil {
			return
		}
		switch p.AutoExpandTools {
		case "all":
			r.expanded.Set(true)
		case "failed":
			if toolEffectiveStatus(r.tool.Peek()) == client.ToolFailed {
				r.expanded.Set(true)
			}
		}
	}
}

func textSizeDIP(sz string) float32 {
	switch sz {
	case "small":
		return 13
	case "large":
		return 15.5
	default:
		return 14
	}
}

func codeSizeEm(sz string) float32 {
	switch sz {
	case "small":
		return 0.80
	case "large":
		return 0.96
	default:
		return 0.875
	}
}

func (a *App) conversationMaxWidth() float32 {
	if a.shellApp().appPrefs.Get().ConversationWidth == "wide" {
		return 860
	}
	return conversationWidth
}

func (a *App) messageFontSize() float32 {
	return textSizeDIP(a.shellApp().appPrefs.Get().TextSize)
}

// ActiveRunningCount reports how many top-level sessions across all connected hosts
// are currently running, waiting for approval, or waiting for subagents.
func (a *App) ActiveRunningCount() int {
	n := 0
	for _, list := range a.sessionsByH.Peek() {
		for _, ss := range list {
			if ss.ParentSessionID != "" {
				continue
			}
			switch ss.State {
			case client.SessionRunning, client.SessionWaitingApproval, client.SessionWaitingSubagents:
				n++
			}
		}
	}
	return n
}

// ShouldConfirmQuit reports whether the desktop host should prompt before quitting.
func (a *App) ShouldConfirmQuit() bool {
	if a == nil {
		return false
	}
	return a.shellApp().appPrefs.Peek().ConfirmQuit
}

// CurrentLang returns the active UI language without establishing a reactive dependency.
func (a *App) CurrentLang() Lang {
	if a == nil {
		return LangZH
	}
	return a.lang.Peek()
}

func (a *App) syncKeepAwake() {
	shell := a.shellApp()
	if shell.setKeepAwake == nil {
		return
	}
	mode := shell.appPrefs.Peek().PreventSleep
	want := mode == "always" || (mode == "running" && shell.ActiveRunningCount() > 0)
	if want == shell.keepAwakeActive {
		return
	}
	shell.keepAwakeActive = want
	shell.setKeepAwake(want)
}

func (a *App) syncDockBadge() {
	shell := a.shellApp()
	if shell.setBadgeCount == nil {
		return
	}
	count := 0
	if shell.appPrefs.Peek().NotifyDockBadge {
		for _, list := range shell.sessionsByH.Peek() {
			for _, ss := range list {
				if ss.ParentSessionID != "" {
					continue
				}
				if ss.State == client.SessionWaitingApproval || ss.State == client.SessionError {
					count++
				}
			}
		}
	}
	if count == shell.lastBadgeCount {
		return
	}
	shell.lastBadgeCount = count
	shell.setBadgeCount(count)
}

func (a *App) maybeNotifySessionTransition(prev, next client.Session) {
	if a.lane != nil || next.ID == "" || next.ParentSessionID != "" || prev.State == next.State {
		return
	}
	p := a.appPrefs.Peek()
	if p.NotifyTiming == "off" {
		return
	}
	if p.NotifyTiming == "background" {
		appActive := a.isAppActive != nil && a.isAppActive()
		if appActive && a.isSessionVisible(next.Key()) {
			return
		}
		if appActive && a.isAppActive != nil {
			// When app is active and user only wants background notifications, skip.
			return
		}
	}
	cp := a.strPeek()
	lang := a.lang.Peek()
	sessionTitle := displaySessionTitle(cp, next.Title)
	var title, body string
	switch next.State {
	case client.SessionWaitingApproval:
		if !p.NotifyApproval {
			return
		}
		title = [2]string{"需要审批", "Approval needed"}[lang]
		body = sessionTitle
	case client.SessionIdle:
		if !p.NotifyTurnFinished || prev.State != client.SessionRunning {
			return
		}
		title = [2]string{"对话已完成", "Turn finished"}[lang]
		body = sessionTitle
	case client.SessionError:
		if !p.NotifyError {
			return
		}
		title = [2]string{"会话出现错误", "Session error"}[lang]
		if msg := strings.TrimSpace(next.ErrorMessage); msg != "" {
			body = fmt.Sprintf("%s · %s", sessionTitle, msg)
		} else {
			body = sessionTitle
		}
	default:
		return
	}
	if a.sendNotification != nil {
		a.sendNotification(title, "", body, !p.NotifySound)
	}
}

func (a *App) sendTestNotification() {
	lang := a.lang.Peek()
	title := [2]string{"Shoal 通知预览", "Shoal notification preview"}[lang]
	body := [2]string{"当 Agent 完成回复、需要审批或出错时，你将在这里收到提醒。", "You'll see alerts like this when an Agent finishes, needs approval, or hits an error."}[lang]
	p := a.appPrefs.Peek()
	if a.sendNotification != nil {
		a.sendNotification(title, "", body, !p.NotifySound)
	}
	a.notifyToast(title, "info")
}

func (a *App) defaultLocationForWorkspace(hostID, workspaceID string) client.SessionLocation {
	if workspaceID == "" {
		return client.SessionLocation{NoProject: true}
	}
	if ws := a.workspaceFor(hostID, workspaceID); ws.ID != "" {
		switch ws.DefaultWorktreeMode {
		case protocol.WorktreeDefaultWorktree:
			return client.SessionLocation{NewWorktree: true}
		case protocol.WorktreeDefaultLocal:
			return client.SessionLocation{}
		}
	}
	p := a.shellApp().appPrefs.Peek()
	switch p.DefaultWorkspace {
	case "worktree":
		return client.SessionLocation{NewWorktree: true}
	case "remember":
		if p.LastWorkspaceModes[projectKey(hostID, workspaceID)] == "worktree" {
			return client.SessionLocation{NewWorktree: true}
		}
	}
	return client.SessionLocation{}
}

func (a *App) rememberWorkspaceLocation(hostID, workspaceID string, loc client.SessionLocation) {
	if hostID == "" || workspaceID == "" || loc.NoProject {
		return
	}
	if a.shellApp().appPrefs.Peek().DefaultWorkspace != "remember" {
		return
	}
	mode := "local"
	if loc.NewWorktree {
		mode = "worktree"
	} else if loc.WorktreePath != "" {
		ws := a.workspaceFor(hostID, workspaceID)
		if ws.RootPath != "" && !pathsFor(a.hostByIDPeek(hostID)).same(ws.RootPath, loc.WorktreePath) {
			mode = "worktree"
		}
	}
	key := projectKey(hostID, workspaceID)
	if a.shellApp().appPrefs.Peek().LastWorkspaceModes[key] == mode {
		return
	}
	a.updateAppPrefs(func(p *client.AppPrefs) {
		if p.LastWorkspaceModes == nil {
			p.LastWorkspaceModes = map[string]string{}
		}
		p.LastWorkspaceModes[key] = mode
	})
}
