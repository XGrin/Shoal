package ui

import (
	"runtime"
	"strings"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

type sidebarRoute struct {
	key      client.SessionKey
	settings bool
	overview bool
	section  int
	draft    *homeDraft
}

type homeDraft struct {
	githubURL                                    string
	workspace, text, provider, model, permission string
	location                                     client.SessionLocation
	effort                                       float64
	files                                        []protocol.Attachment
	filePaths                                    []string
	chats                                        []chatMention
	quotes                                       []quoteItem
}

func (a *App) currentRoute() sidebarRoute {
	r := sidebarRoute{
		key:      a.activeKey.Peek(),
		settings: a.settingsOpen.Peek(),
		overview: a.overviewOpen.Peek(),
		section:  a.settingsSection.Peek(),
	}
	if r.overview {
		r.key.HostID = a.activeHost.Peek()
		return r
	}
	if r.key.SessionID == "" {
		r.key.HostID = a.activeHost.Peek()
		if a.historyDraft == nil {
			a.historyDraft = &homeDraft{}
		}
		r.draft = a.historyDraft
		*r.draft = homeDraft{
			githubURL: r.draft.githubURL,
			workspace: a.draftWorkspaceID.Peek(), location: a.draftLocation.Peek(), text: a.draft.Peek(),
			provider: a.provider.Peek(), model: a.model.Peek(), permission: a.permission.Peek(), effort: a.reasoningEffort.Peek(),
			files: a.compose.files.Peek(), filePaths: a.compose.currentFilePaths(), chats: a.compose.chats.Peek(), quotes: a.compose.quotes.Peek(),
		}
	}
	return r
}

func (r sidebarRoute) same(other sidebarRoute) bool {
	if r.overview || other.overview {
		return r.overview == other.overview && r.settings == other.settings && (!r.settings || r.section == other.section)
	}
	return r.key == other.key && r.draft == other.draft && r.settings == other.settings && (!r.settings || r.section == other.section)
}

func pushRoute(stack []sidebarRoute, r sidebarRoute) []sidebarRoute {
	if (!r.overview && r.key.HostID == "") || len(stack) > 0 && stack[len(stack)-1].same(r) {
		return stack
	}
	if len(stack) >= 64 {
		stack[0] = sidebarRoute{}
		stack = stack[1:]
	}
	return append(stack, r)
}

func (a *App) recordNavigation() {
	if a.sidebarStepping {
		return
	}
	cur := a.currentRoute()
	if !cur.overview && cur.key.HostID == "" {
		return
	}
	a.sidebarBack = pushRoute(a.sidebarBack, cur)
	a.sidebarForward = nil
	a.historyRevision.Set(a.historyRevision.Peek() + 1)
}

// retainHomeDraft keeps the unsent new-session draft of the host being left, so entering
// that host's draft again brings it back until it is sent or cleared. The entry shares the
// navigation snapshot, so history and the retained draft never hold two versions. A GitHub
// draft is not the host's own draft, and a blank page drops the kept entry only when it is
// that entry, so a fallback that lands on an empty composer leaves the host's draft alone.
func (a *App) retainHomeDraft() {
	host := a.activeHost.Peek()
	if host == "" || a.activeKey.Peek().SessionID != "" {
		return
	}
	d := a.currentRoute().draft
	if d.githubURL != "" {
		return
	}
	if strings.TrimSpace(d.text) == "" && len(d.files) == 0 && len(d.chats) == 0 && len(d.quotes) == 0 {
		if a.homeDrafts[host] == d {
			delete(a.homeDrafts, host)
		}
		return
	}
	a.homeDrafts[host] = d
}

// showHomeDraft puts d's text, attachments, mentions and composer selections in the composer
// as the current draft, reconciling provider, model and permission with what the host offers now.
func (a *App) showHomeDraft(d *homeDraft) {
	a.historyDraft = d
	a.provider.Set(d.provider)
	a.model.Set(d.model)
	a.permission.Set(d.permission)
	a.reasoningEffort.Set(d.effort)
	a.syncDefaultProviderForHost(a.chatTargetHostPeek())
	a.syncActiveModelAfterPrefChange()
	a.compose.setFiles(d.files, d.filePaths)
	a.compose.chats.Set(d.chats)
	a.compose.setQuotes(d.quotes)
	a.draft.Set(d.text)
}

// restoreHomeDraft shows d as the current draft at the target it had.
func (a *App) restoreHomeDraft(d *homeDraft) {
	a.draftWorkspaceID.Set(d.workspace)
	a.draftLocation.Set(d.location)
	a.showHomeDraft(d)
}

// retireSentDraft runs when the draft s was sent from became key's session while the user
// was elsewhere: that draft's kept entry and its history entries, as long as they still show
// exactly what was sent, lead to the session now, while anything typed since stays a draft.
// A page still showing that draft's sent content is cleared as a sent session's composer is.
// Another draft of the same host is never touched, even with the same content.
func (a *App) retireSentDraft(s composerDraftSnapshot, key client.SessionKey) {
	d := s.draft
	if d == nil {
		return
	}
	a.retainHomeDraft()
	sent := func(e *homeDraft) bool {
		return e == d && s.matchesContent(e.text, e.files, e.chats, e.quotes)
	}
	if sent(a.homeDrafts[key.HostID]) {
		delete(a.homeDrafts, key.HostID)
	}
	rewrote := false
	for _, stack := range []*[]sidebarRoute{&a.sidebarBack, &a.sidebarForward} {
		for i, r := range *stack {
			if sent(r.draft) {
				(*stack)[i].key = key
				(*stack)[i].draft = nil
				rewrote = true
			}
		}
	}
	if a.historyDraft == d && s.matches(a) {
		a.draft.Set("")
		a.compose.chats.Set(nil)
		a.compose.clearQuotes()
		a.compose.setFiles(nil, nil)
	}
	if rewrote {
		a.historyRevision.Set(a.historyRevision.Peek() + 1)
	}
}

// dismissWorkbenchTransients cancels in-progress sidebar inline edits and closes
// non-modal popovers before hiding the persistent workbench behind Settings, so
// Hidden's focus loss never commits a half-typed rename and stale menus do not
// pop back open upon returning.
func (a *App) dismissWorkbenchTransients() {
	a.clearSessionRename(client.SessionKey{})
	a.sectionEditing.Set(client.SidebarGroupKey{})
	a.locationMenuOpen.Set(false)
	a.modelMenuOpen.Set(false)
	a.permMenuOpen.Set(false)
	a.clearQuoteSelection()
	for _, st := range a.panelSessions {
		if st == nil {
			continue
		}
		if st.git != nil {
			st.git.branchMenuOpen.Set(false)
			st.git.moreMenuOpen.Set(false)
			st.git.commitMenuOpen.Set(false)
		}
		if st.files != nil {
			st.files.closePopups()
			st.files.overflowOpen.Set(false)
		}
		for _, tab := range st.tabs.Peek() {
			if tab.conversation != nil {
				tab.conversation.locationMenuOpen.Set(false)
				tab.conversation.modelMenuOpen.Set(false)
				tab.conversation.permMenuOpen.Set(false)
			}
		}
	}
}

const mobileSettingsIndex = -1

func (a *App) isInWorktreeSettings() bool {
	if a.mobileSettings.Peek() {
		return a.mobileSettingsSection.Peek() == settingsSecWorktrees
	}
	return a.settingsOpen.Peek() && a.settingsSection.Peek() == settingsSecWorktrees
}

func (a *App) leavingWorktreeSettings(section int, mobile bool) bool {
	if !a.isInWorktreeSettings() {
		return false
	}
	if mobile {
		return section != settingsSecWorktrees
	}
	if section < 0 {
		section = a.settingsSection.Peek()
	}
	return section != settingsSecWorktrees
}

func (a *App) visitSettingsForMode(section int, mobile bool) {
	if a.lane != nil {
		a.lane.shell.visitSettingsForMode(section, mobile)
		return
	}
	if a.leavingWorktreeSettings(section, mobile) {
		if !a.worktreeProjectGuard.guardLeave(func() {
			a.visitSettingsForMode(section, mobile)
		}) {
			return
		}
	}
	if mobile {
		if !a.mobileSettings.Peek() {
			a.dismissWorkbenchTransients()
		}
		a.settingsOpen.Set(false)
		if section >= 0 {
			a.settingsSection.Set(section)
		}
		a.mobileSettingsSection.Set(section)
		a.mobileSettings.Set(true)
		return
	}
	if section < 0 {
		section = a.settingsSection.Peek()
	}
	if !a.settingsOpen.Peek() || a.settingsSection.Peek() != section {
		a.recordNavigation()
	}
	if !a.settingsOpen.Peek() {
		a.dismissWorkbenchTransients()
	}
	a.mobileSettings.Set(false)
	a.overviewOpen.Set(false)
	a.settingsSection.Set(section)
	a.settingsOpen.Set(true)
}

func (a *App) visitOverview() {
	if a.lane != nil {
		a.lane.shell.visitOverview()
		return
	}
	if a.isInWorktreeSettings() {
		if !a.worktreeProjectGuard.guardLeave(func() {
			a.visitOverview()
		}) {
			return
		}
	}
	if !a.overviewOpen.Peek() || a.settingsOpen.Peek() {
		a.recordNavigation()
	}
	a.dismissWorkbenchTransients()
	a.mobileSettings.Set(false)
	a.settingsOpen.Set(false)
	a.overviewOpen.Set(true)
	a.refreshOverviewInbox(true)
}

func (a *App) leaveOverview() {
	if a.lane != nil {
		a.lane.shell.leaveOverview()
		return
	}
	if !a.overviewOpen.Peek() {
		return
	}
	a.recordNavigation()
	a.overviewOpen.Set(false)
}

func (a *App) visitSettings(section int) {
	a.visitSettingsForMode(section, a.isMobileViewportPeek())
}

func (a *App) leaveSettings() {
	if a.lane != nil {
		a.lane.shell.leaveSettings()
		return
	}
	if a.isInWorktreeSettings() {
		if !a.worktreeProjectGuard.guardLeave(func() {
			a.leaveSettings()
		}) {
			return
		}
	}
	if a.mobileSettings.Peek() {
		a.stopShortcutRecording()
		a.mobileSettings.Set(false)
		a.settingsOpen.Set(false)
		return
	}
	if !a.settingsOpen.Peek() {
		return
	}
	a.stopShortcutRecording()
	a.recordNavigation()
	a.settingsOpen.Set(false)
	a.acknowledgeActiveSessionError()
	a.markVisibleSessionRead()
}

func (a *App) replaceDraftWithSnapshot(key client.SessionKey, sess client.Session, items []client.Item, diffs []client.DiffFile) {
	a.selectGen++
	prevHost := a.activeHost.Peek()
	prevWS := myui.Untrack(a.currentWorkspace)
	prevDir := a.draftLocation.Peek().WorktreePath
	if prevDir == "" {
		prevDir = prevWS.RootPath
	}
	a.migrateDraftPanelSession(prevHost, prevWS.ID, prevDir, key)
	draft := a.historyDraft
	// The session now holds what the draft held; the host's next draft starts clean.
	if a.homeDrafts[prevHost] == draft {
		delete(a.homeDrafts, prevHost)
	}
	a.sidebarStepping = true
	if a.lane == nil {
		a.client.ActivateSession(key)
	}
	a.mountSession(key, sess, items, diffs, false)
	a.sidebarStepping = false
	if draft != nil {
		for i, r := range a.sidebarBack {
			if r.draft == draft {
				a.sidebarBack[i].key = key
				a.sidebarBack[i].draft = nil
			}
		}
	}
	a.sidebarForward = nil
	a.historyRevision.Set(a.historyRevision.Peek() + 1)
}

func (a *App) replaceDraft(key client.SessionKey, after func()) {
	a.selectGen++
	gen := a.selectGen
	a.runAsync(func() func() {
		sess, items, diffs, err := a.client.SessionDetail(key)
		return func() {
			if gen != a.selectGen {
				return
			}
			if err != nil {
				a.setClientErr(err)
				return
			}
			a.replaceDraftWithSnapshot(key, sess, items, diffs)
			if after != nil {
				after()
			}
		}
	})
}

func (a *App) canVisit(r sidebarRoute) bool {
	if r.overview {
		return true
	}
	if r.draft != nil {
		if a.hostByIDPeek(r.key.HostID).ID == "" {
			return false
		}
		if r.draft.workspace == "" {
			return true
		}
		for _, w := range a.workspacesByH.Peek()[r.key.HostID] {
			if w.ID == r.draft.workspace {
				return true
			}
		}
		return false
	}
	_, ok := findSessionInList(a.sessionsByH.Peek()[r.key.HostID], r.key.SessionID)
	return ok
}

func (a *App) stepSidebar(from, to *[]sidebarRoute) {
	cur := a.currentRoute()
	a.sidebarStepping = true
	defer func() { a.sidebarStepping = false; a.historyRevision.Set(a.historyRevision.Peek() + 1) }()
	for len(*from) > 0 {
		i := len(*from) - 1
		r := (*from)[i]
		if cur.same(r) || !a.canVisit(r) {
			(*from)[i] = sidebarRoute{}
			*from = (*from)[:i]
			continue
		}
		if cur.settings && cur.section == settingsSecWorktrees && (!r.settings || r.section != settingsSecWorktrees) {
			if !a.shellApp().worktreeProjectGuard.guardLeave(func() {
				a.stepSidebar(from, to)
			}) {
				return
			}
		}
		finish := func() {
			if (r.settings && !a.settingsOpen.Peek()) || (r.overview && !a.overviewOpen.Peek()) {
				a.dismissWorkbenchTransients()
			}
			a.settingsSection.Set(r.section)
			a.settingsOpen.Set(r.settings)
			a.overviewOpen.Set(r.overview)
			if r.overview {
				a.refreshOverviewInbox(false)
			} else if !r.settings {
				a.acknowledgeActiveSessionError()
				a.markVisibleSessionRead()
			}
			if len(*from) > 0 && (*from)[len(*from)-1].same(r) {
				(*from)[len(*from)-1] = sidebarRoute{}
				*from = (*from)[:len(*from)-1]
			}
			*to = pushRoute(*to, cur)
			a.historyRevision.Set(a.historyRevision.Peek() + 1)
		}
		if r.overview {
			finish()
			return
		}
		if d := r.draft; d != nil && (d != cur.draft || cur.key != r.key) {
			if d.location.NoProject || d.workspace == "" {
				a.draftWithoutProject(r.key.HostID, false)
			} else {
				a.createSession(r.key.HostID, d.workspace, false)
			}
			a.restoreHomeDraft(d)
			finish()
			return
		} else if cur.key != r.key {
			a.sidebarRestoringSettings = r.settings
			a.selectSessionWithCallback(r.key, false, func() {
				a.revealSessionInSidebar(r.key)
				finish()
			})
			a.sidebarRestoringSettings = false
			return
		}
		finish()
		return
	}
}

func (a *App) navigationButtons() {
	button := func(icon *myui.SVG, label [2]string, actionID string, systemKey, arrow myui.Key, from, to *[]sidebarRoute) {
		disabled := func() bool {
			a.historyRevision.Get()
			a.sessionsByH.Get()
			a.workspacesByH.Get()
			a.hosts.Get()
			cur := sidebarRoute{key: a.activeKey.Get(), settings: a.settingsOpen.Get(), overview: a.overviewOpen.Get(), section: a.settingsSection.Get()}
			if !cur.overview && cur.key.SessionID == "" {
				cur.key.HostID = a.activeHost.Get()
				cur.draft = a.historyDraft
			}
			for i := len(*from) - 1; i >= 0; i-- {
				if !cur.same((*from)[i]) && a.canVisit((*from)[i]) {
					return false
				}
			}
			return true
		}
		goThere := func() { a.stepSidebar(from, to) }
		guardedGoThere := func() {
			if a.shortcutBlockedByOverlay(shortcutAllowSettings) {
				return
			}
			goThere()
		}
		a.bindShortcut(actionID, goThere)
		myui.Shortcut(0, systemKey, guardedGoThere)
		if runtime.GOOS != "darwin" && runtime.GOOS != "ios" {
			myui.Shortcut(myui.Alt, arrow, guardedGoThere)
		}
		iconBtn(icon, func() string { return label[a.lang.Get()] }, goThere).Style(s.Width(24), s.Height(24)).Disabled(disabled)
	}
	button(icBack, sideBack, shortcutHistoryBack, myui.KeyBack, myui.KeyLeft, &a.sidebarBack, &a.sidebarForward)
	button(icNext, sideForward, shortcutHistoryForward, myui.KeyForward, myui.KeyRight, &a.sidebarForward, &a.sidebarBack)
}
