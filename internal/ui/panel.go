package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

const panelWideBreakpoint float32 = 740

var (
	icPanelExpand  = parseIcon(`<path d="M9 4H4v5M4 4l6 6m5 10h5v-5m0 5-6-6"/>`)
	icPanelChanges = parseIcon(`<rect x="4" y="2" width="16" height="20" rx="4"/><path d="M9 8h6m-3-3v6m-3 5h6"/>`)
	icPanelHistory = parseIcon(`<circle cx="12" cy="12" r="4"/><path d="M2 12h6m8 0h6"/>`)
)

func (a *App) panelResizeButton() {
	el := myui.Row().Style(s.Dynamic(func() s.Attr {
		bg := s.Transparent
		if a.inspectorExpanded.Get() {
			bg = colRowSelected
		}
		return s.Of(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
			s.Width(toolbarControl), s.Height(toolbarControl), s.Radius(rheaRadiusControl), s.NoShrink(true),
			s.Background(bg),
			s.Hover(s.Background(colBarHover)),
			s.Pressed(s.Background(colBarPressed)),
			s.Cursor(s.CursorPointer),
		)
	})).Focusable().Role(myui.RoleButton).Label(func() string {
		if a.inspectorExpanded.Get() {
			return [2]string{"还原面板", "Restore panel"}[a.lang.Get()]
		}
		return [2]string{"放大面板", "Expand panel"}[a.lang.Get()]
	}).OnClick(func() {
		a.inspectorExpanded.Update(func(v bool) bool { return !v })
	})
	el.Children(func() {
		myui.Dynamic(func() {
			if a.inspectorExpanded.Get() {
				glyph(icPanelCollapse, 15, s.Palette.Text)
			} else {
				glyph(icPanelExpand, 15, colBarInk)
			}
		})
	})
}

type repositoryClient interface {
	Repository(context.Context, string, protocol.RepositoryRequest) (protocol.RepositoryResult, error)
}

type panelTarget struct {
	host, name, project, workspace, root, dir, parent string
	local                                             bool
	conn                                              client.ConnState
	lang                                              Lang
}

func (t panelTarget) scopeKey() string {
	if t.parent != "" {
		return "sess|" + t.host + "|" + t.parent
	}
	return "draft|" + t.host + "|" + t.workspace + "|" + t.dir
}

// hasCheckout reports whether the panel can read this conversation's files: it has a
// workspace and the checkout directory the Files tab lists.
func (t panelTarget) hasCheckout() bool {
	return t.workspace != "" && t.dir != ""
}

type panelTabKind uint8

const (
	tabChanges panelTabKind = iota + 1
	tabHistory
	tabRevision
	tabGitHub
	tabLinked
	tabFiles
	tabTerminal
	tabSideChat
	tabHost
)

type panelTab struct {
	detail       *panelHistoryState
	github       *githubDetail
	revision     string
	id           string
	kind         panelTabKind
	title        *myui.Signal[string]
	sessionID    string          // for tabSideChat ("" while unsent draft)
	isSubagent   bool            // true when tab displays a delegated subagent session
	provider     client.Provider // initial / current provider
	draftModel   string          // initial model for unsent draft side chat
	workspaceID  *myui.Signal[string]
	sideLocation *myui.Signal[client.SessionLocation]
	sideStatus   *myui.Signal[client.SessionState]
	draftText    *myui.Signal[string]
	conversation *App
	autoFocus    bool
	term         *panelTerminal // for tabTerminal
	hosted       *hostedSource  // for tabTerminal: the Engine hosts the shell, not this desktop
}

// hostedSource is what a client needs to have the Engine host a terminal for a conversation
// on one of its hosts. The Engine runs the shell in its own terminal; the client only shows
// what it writes and forwards what the user types.
type hostedSource struct {
	client    client.TerminalHost
	hostID    string
	sessionID string
	cwd       string
}

// panelSessionState persists open tabs, live PTY terminals, and Git/Files/History
// UI state per session scope across tab switches and panel open/close cycles.
type panelSessionState struct {
	githubStates     *myui.Signal[map[string]string]
	linkedURLs       []string
	linkedAt         time.Time
	sideExpanded     *myui.Signal[bool]
	sideFolded       *myui.Signal[[]client.SidebarGroupKey]
	tabs             *myui.Signal[[]*panelTab]
	activeTabID      *myui.Signal[string] // "" = Panel Home
	nextTermNum      int
	nextDraftSideNum int
	branch           *myui.Signal[string]
	dirtyCount       *myui.Signal[int]
	ahead            *myui.Signal[int]
	behind           *myui.Signal[int]
	summaryStatus    *myui.Signal[*protocol.RepositoryResult]
	branchPR         *myui.Signal[*protocol.BranchPRSummary]
	prProbeState     *myui.Signal[string]
	prLoading        *myui.Signal[bool]
	prSeq            uint64
	lastFetchedAt    *myui.Signal[int64]
	journeyClock     *myui.Signal[uint64]
	branchFetched    bool
	branchLoading    bool
	autoFetching     bool
	sideChats        *myui.Signal[[]client.Session]
	sideChatsLoaded  bool
	sideChatsLoading bool
	sideRevision     uint64
	git              *panelGitState
	history          *panelHistoryState
	files            *panelFilesState
}

func newPanelSessionState(diffWrap bool) *panelSessionState {
	return &panelSessionState{
		githubStates:  myui.NewSignalFunc(map[string]string{}, nil),
		sideExpanded:  myui.NewSignal(true),
		sideFolded:    myui.NewSignalFunc([]client.SidebarGroupKey(nil), nil),
		tabs:          myui.NewSignalFunc([]*panelTab(nil), nil),
		activeTabID:   myui.NewSignal(""),
		branch:        myui.NewSignal(""),
		dirtyCount:    myui.NewSignal(0),
		ahead:         myui.NewSignal(0),
		behind:        myui.NewSignal(0),
		summaryStatus: myui.NewSignal[*protocol.RepositoryResult](nil),
		branchPR:      myui.NewSignal[*protocol.BranchPRSummary](nil),
		prProbeState:  myui.NewSignal(""),
		prLoading:     myui.NewSignal(false),
		lastFetchedAt: myui.NewSignal[int64](0),
		journeyClock:  myui.NewSignal[uint64](0),
		sideChats:     myui.NewSignalFunc([]client.Session(nil), nil),
		git:           newPanelGitState(diffWrap),
		history:       newPanelHistoryState(),
		files:         newPanelFilesState(),
	}
}

func (st *panelSessionState) closeResources() {
	if st.history != nil && st.history.cancelHistory != nil {
		st.history.cancelHistory()
	}
	if st.files != nil {
		st.files.closeResources()
	}
	for _, tab := range st.tabs.Peek() {
		tab.release()
	}
}

func (tab *panelTab) release() {
	if tab.github != nil && tab.github.cancelImages != nil {
		tab.github.cancelImages()
	}
	if tab.conversation != nil {
		tab.conversation.lane.close()
	}
	if tab.term != nil {
		tab.term.close()
	}
}

func (st *panelSessionState) findTabByID(id string) *panelTab {
	for _, tab := range st.tabs.Peek() {
		if tab.id == id {
			return tab
		}
	}
	return nil
}

func (st *panelSessionState) findSingleton(kind panelTabKind) *panelTab {
	for _, tab := range st.tabs.Peek() {
		if tab.kind == kind {
			return tab
		}
	}
	return nil
}

func (st *panelSessionState) findSideChat(sessionID string) *panelTab {
	for _, tab := range st.tabs.Peek() {
		if tab.kind == tabSideChat && tab.sessionID == sessionID {
			return tab
		}
	}
	return nil
}

func (st *panelSessionState) addOrFocus(tab *panelTab) {
	cur := st.tabs.Peek()
	for _, existing := range cur {
		if existing.id == tab.id {
			st.activeTabID.Set(existing.id)
			return
		}
	}
	next := make([]*panelTab, len(cur)+1)
	copy(next, cur)
	next[len(cur)] = tab
	st.tabs.Set(next)
	st.activeTabID.Set(tab.id)
}

func (st *panelSessionState) closeTab(id string) (closed, wasActive bool) {
	cur := st.tabs.Peek()
	idx := -1
	for i, tab := range cur {
		if tab.id == id {
			idx = i
			tab.release()
			break
		}
	}
	if idx < 0 {
		return false, false
	}
	wasActive = st.activeTabID.Peek() == id
	next := make([]*panelTab, 0, len(cur)-1)
	next = append(next, cur[:idx]...)
	next = append(next, cur[idx+1:]...)
	st.tabs.Set(next)
	if wasActive {
		if len(next) == 0 {
			st.activeTabID.Set("")
		} else if idx < len(next) {
			st.activeTabID.Set(next[idx].id)
		} else {
			st.activeTabID.Set(next[len(next)-1].id)
		}
	}
	return true, wasActive
}

func (a *App) currentPanelTarget() panelTarget {
	focused := a.focusedConversation()
	h, w, ss := focused.chatTargetHost(), focused.currentWorkspace(), focused.activeSess.Get()
	dir := focused.draftLocation.Get().WorktreePath
	if ss.ID != "" {
		dir = ss.CWD
	}
	if dir == "" {
		dir = w.RootPath
	}
	name := w.Name
	if name == "" {
		name = a.str().NoProject
	}
	if ss.ID != "" && h.ID != ss.HostID {
		return panelTarget{project: a.str().NoProject, lang: a.lang.Get()}
	}
	return panelTarget{
		host: h.ID, name: h.Name, project: name, workspace: w.ID,
		root: w.RootPath, dir: dir, parent: ss.ID,
		local: h.Kind == client.HostLocal, conn: h.ConnState,
		lang: a.lang.Get(),
	}
}

func (a *App) activePanelScopePeek() string {
	return myui.Untrack(a.shellApp().currentPanelTarget).scopeKey()
}

func (a *App) panelSessionFor(scope string) *panelSessionState {
	if a.panelSessions == nil {
		a.panelSessions = make(map[string]*panelSessionState)
	}
	st, ok := a.panelSessions[scope]
	if !ok {
		st = newPanelSessionState(a.shellApp().appPrefs.Peek().DiffWrapLines)
		a.panelSessions[scope] = st
	}
	return st
}

func (a *App) closeAllPanelSessions() {
	for _, st := range a.panelSessions {
		st.closeResources()
	}
}

func dirtyFileCount(st *panelSessionState) int {
	if st == nil || st.files == nil {
		return 0
	}
	n := 0
	for _, t := range st.files.tabs.Peek() {
		if t.isDirtyPeek() {
			n++
		}
	}
	return n
}

func (a *App) dirtyFileCountForSession(key client.SessionKey) int {
	if a == nil || key.HostID == "" || key.SessionID == "" {
		return 0
	}
	shell := a.shellApp()
	if shell.panelSessions == nil {
		return 0
	}
	return dirtyFileCount(shell.panelSessions["sess|"+key.HostID+"|"+key.SessionID])
}

// UnsavedFileCount returns the total number of unsaved file editor tabs across all panel sessions.
func (a *App) UnsavedFileCount() int {
	if a == nil {
		return 0
	}
	shell := a.shellApp()
	if shell.panelSessions == nil {
		return 0
	}
	n := 0
	for _, st := range shell.panelSessions {
		n += dirtyFileCount(st)
	}
	return n
}

func (a *App) closePanelSession(key client.SessionKey) {
	a.githubCache.Forget(key, a.githubCacheError)
	if a.panelSessions == nil || key.HostID == "" || key.SessionID == "" {
		return
	}
	scope := "sess|" + key.HostID + "|" + key.SessionID
	if st, ok := a.panelSessions[scope]; ok {
		st.closeResources()
		delete(a.panelSessions, scope)
	}
}

func (a *App) migrateDraftPanelSession(hostID, wsID, dir string, key client.SessionKey) {
	if a.panelSessions == nil || hostID == "" || key.SessionID == "" {
		return
	}
	from := "draft|" + hostID + "|" + wsID + "|" + dir
	st, ok := a.panelSessions[from]
	if !ok {
		return
	}
	to := "sess|" + key.HostID + "|" + key.SessionID
	if prev, exists := a.panelSessions[to]; exists && prev != st {
		prev.closeResources()
	}
	a.panelSessions[to] = st
	delete(a.panelSessions, from)
}

func (a *App) activePanelLane() *App {
	if !a.inspectorOpen.Get() || a.panelSessions == nil {
		return nil
	}
	ss := a.focusedConversation().activeSess.Get()
	if ss.ID == "" {
		return nil
	}
	st := a.panelSessions["sess|"+ss.HostID+"|"+ss.ID]
	if st == nil {
		return nil
	}
	activeID := st.activeTabID.Get()
	if activeID == "" {
		return nil
	}
	for _, tab := range st.tabs.Get() {
		if tab.id == activeID && tab.kind == tabSideChat && tab.conversation != nil && tab.conversation.lane != nil && tab.conversation.lane.ready.Get() {
			return tab.conversation
		}
	}
	return nil
}

func (a *App) pruneSessionFromPanels(key client.SessionKey) {
	if a.panelSessions == nil || key.HostID == "" || key.SessionID == "" {
		return
	}
	sessPrefix := "sess|" + key.HostID + "|"
	draftPrefix := "draft|" + key.HostID + "|"
	activeScope := a.activePanelScopePeek()
	for scope, st := range a.panelSessions {
		if !strings.HasPrefix(scope, sessPrefix) && !strings.HasPrefix(scope, draftPrefix) {
			continue
		}
		tabClosed := false
		if tab := st.findSideChat(key.SessionID); tab != nil {
			if closed, wasActive := st.closeTab(tab.id); closed {
				tabClosed = true
				if wasActive && len(st.tabs.Peek()) == 0 && scope == activeScope {
					a.closeInspector()
				}
			}
		}
		cur := st.sideChats.Peek()
		filtered := make([]client.Session, 0, len(cur))
		removed := false
		for _, item := range cur {
			if item.ID == key.SessionID {
				removed = true
				continue
			}
			filtered = append(filtered, item)
		}
		if removed || tabClosed {
			st.sideRevision++
		}
		if removed {
			st.sideChats.Set(filtered)
		}
	}
}

func (a *App) pruneDeletedPanelSessions(hostID string, liveMainIDs map[string]bool) {
	if a.panelSessions == nil || hostID == "" {
		return
	}
	prefix := "sess|" + hostID + "|"
	sc, hasSideClient := a.client.(sideClient)
	for scope, st := range a.panelSessions {
		if !strings.HasPrefix(scope, prefix) {
			continue
		}
		sid := strings.TrimPrefix(scope, prefix)
		if liveMainIDs[sid] {
			continue
		}
		if hasSideClient {
			if _, _, _, err := sc.PanelSnapshot(client.SessionKey{HostID: hostID, SessionID: sid}); err == nil {
				continue
			}
		}
		st.closeResources()
		delete(a.panelSessions, scope)
	}
}

type workspacePanel struct {
	*App
	panelTarget
	state     *panelSessionState
	panelSize myui.Reader[myui.Size]
	wide      myui.Reader[bool]
	mounted   bool
}

func (p *workspacePanel) closeTab(id string) {
	closed, wasActive := p.state.closeTab(id)
	if closed && wasActive && len(p.state.tabs.Peek()) == 0 && p.App != nil && p.panelTarget.scopeKey() == p.activePanelScopePeek() {
		p.closeInspector()
	}
}

func (a *App) inspectorView() {
	if _, ok := a.client.(repositoryClient); !ok {
		a.sessionInspector()
		return
	}
	rootCol := myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(colCanvasBg))
	panelSize := rootCol.Size()
	wide := myui.NewMemo(func() bool { return panelSize.Get().Width >= panelWideBreakpoint })
	rootCol.Children(func() {
		myui.DynamicOn(a.currentPanelTarget, func(t panelTarget) {
			st := a.panelSessionFor(t.scopeKey())
			p := &workspacePanel{
				App:         a,
				panelTarget: t,
				state:       st,
				panelSize:   panelSize,
				wide:        wide,
				mounted:     true,
			}
			myui.OnCleanup(func() { p.mounted = false })

			if t.workspace != "" && !st.branchFetched && !st.branchLoading {
				p.probeRepoSummary()
			}
			if t.parent != "" && !st.sideChatsLoading {
				p.loadSideChats()
			}
			unsubSide := p.subscribePanelEvents(func(ev client.Event) {
				if ev.HostID != t.host {
					return
				}
				if ev.Kind == client.EventHostChanged {
					if t.parent != "" {
						p.loadSideChats()
					}
					if t.workspace != "" && !st.branchFetched && !st.branchLoading {
						p.probeRepoSummary()
					}
					return
				}
				if ev.Session == nil || t.parent == "" {
					return
				}
				if ev.Session.SideParentSessionID == t.parent || ev.Session.ParentSessionID == t.parent {
					p.upsertSideChat(*ev.Session)
				}
				if tab := st.findSideChat(ev.Session.ID); tab != nil {
					if tab.sideStatus != nil {
						tab.sideStatus.Set(ev.Session.State)
					}
					if ev.Session.WorkspaceID != "" && tab.workspaceID != nil {
						tab.workspaceID.Set(ev.Session.WorkspaceID)
					}
					if title := displaySessionTitle(stringsFor(t.lang), ev.Session.Title); title != "" && tab.title.Peek() != title {
						tab.title.Set(title)
					}
				}
			})
			myui.OnCleanup(unsubSide)

			myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0)).Children(func() {
				p.tabStrip()
				myui.DynamicOn(st.activeTabID.Get, func(activeID string) {
					myui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), viewFadeMotion()).Children(func() {
						if activeID == "" {
							p.home()
							return
						}
						tab := st.findTabByID(activeID)
						if tab == nil {
							p.home()
							return
						}
						switch tab.kind {
						case tabChanges, tabHistory, tabRevision:
							p.gitTab(tab)
						case tabLinked:
							p.linkedItems()
						case tabGitHub:
							p.githubView(tab)
						case tabFiles:
							p.filesView()
						case tabTerminal:
							tab.term.view(p, tab)
						case tabSideChat:
							p.sideChatView(tab)
						case tabHost:
							p.hostInspectorTab()
						default:
							p.home()
						}
					})
				})
			})
		})
	})
}

func (p *workspacePanel) isWide() bool {
	return p.wide.Get()
}

func (p *workspacePanel) tr(zh, en string) string {
	if p.panelTarget.lang == LangZH {
		return zh
	}
	return en
}

func (p *workspacePanel) tabLabel(tab *panelTab) string {
	switch tab.kind {
	case tabChanges:
		return p.tr("更改", "Changes")
	case tabLinked:
		return p.tr("已关联项", "Linked items")
	case tabHistory:
		return p.tr("历史", "History")
	case tabFiles:
		return p.tr("文件", "Files")
	case tabSideChat:
		title := tab.title.Get()
		if tab.sessionID == "" {
			return p.tr("新建侧边对话", "New side chat")
		}
		return title
	default:
		return tab.title.Get()
	}
}

func (p *workspacePanel) probeRepoSummary() {
	if p.workspace == "" || p.state.branchLoading {
		return
	}
	p.state.branchLoading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		r, err := p.client.(repositoryClient).Repository(ctx, p.host, protocol.RepositoryRequest{
			WorkspaceID: p.workspace,
			Checkout:    p.dir,
			Action:      "status",
			Scope:       "working",
		})
		p.postUI(func() {
			p.state.branchLoading = false
			if err != nil || p.state.branchFetched {
				return
			}
			p.App.applyRepoStatusToSessionState(p.state, client.SessionKey{HostID: p.host, SessionID: p.parent}, &r, true)
		})
	}()
}

func (st *panelSessionState) openChangesTab(lang Lang) {
	if tab := st.findSingleton(tabChanges); tab != nil {
		st.activeTabID.Set(tab.id)
		return
	}
	st.addOrFocus(&panelTab{
		id:    "changes",
		kind:  tabChanges,
		title: myui.NewSignal([2]string{"更改", "Changes"}[lang]),
	})
}

func (p *workspacePanel) openChangesTab() {
	p.state.openChangesTab(p.panelTarget.lang)
}

func (p *workspacePanel) openHistoryTab() {
	if tab := p.state.findSingleton(tabHistory); tab != nil {
		p.state.activeTabID.Set(tab.id)
		return
	}
	p.state.addOrFocus(&panelTab{
		id:    "history",
		kind:  tabHistory,
		title: myui.NewSignal(p.tr("历史", "History")),
	})
}

func (st *panelSessionState) openFilesTab(lang Lang) {
	if tab := st.findSingleton(tabFiles); tab != nil {
		st.activeTabID.Set(tab.id)
		return
	}
	st.addOrFocus(&panelTab{
		id:    "files",
		kind:  tabFiles,
		title: myui.NewSignal([2]string{"文件", "Files"}[lang]),
	})
}

func (p *workspacePanel) openHostTab() {
	if tab := p.state.findSingleton(tabHost); tab != nil {
		p.state.activeTabID.Set(tab.id)
		return
	}
	p.state.addOrFocus(&panelTab{
		id:    "host",
		kind:  tabHost,
		title: myui.NewSignal(p.name),
	})
}

// terminalHost is how the client has an Engine host a terminal, when it can.
func (p *workspacePanel) terminalHost() client.TerminalHost {
	host, _ := p.client.(client.TerminalHost)
	return host
}

// canOpenTerminal reports whether a terminal can be opened for this conversation: on the
// desktop for a host that is this machine, and on a remote host's Engine, which runs the
// shell where the conversation's Agent runs. The phone has only the latter: every host it
// reaches is remote.
func (p *workspacePanel) canOpenTerminal() bool {
	if !terminalAvailable() {
		return false
	}
	if p.local {
		return localShell
	}
	return p.host != "" && p.terminalHost() != nil
}

func (p *workspacePanel) openTerminalTab() {
	if p.activeSessionProjectRemovedPeek() {
		p.setClientErr(client.ErrWorkspaceRequired)
		return
	}
	if !p.canOpenTerminal() {
		p.notifyToast(p.tr("终端不可用", "Terminal unavailable"), "error")
		return
	}
	p.state.nextTermNum++
	n := p.state.nextTermNum
	label := fmt.Sprintf(p.tr("终端 %d", "Terminal %d"), n)
	term := newPanelTerminal(p.dir)
	tab := &panelTab{
		id:    fmt.Sprintf("term-%d", n),
		kind:  tabTerminal,
		title: myui.NewSignal(label),
		term:  term,
	}
	if !p.local {
		tab.hosted = &hostedSource{client: p.terminalHost(), hostID: p.host, sessionID: p.parent, cwd: p.dir}
	}
	term.start(p.App, tab)
	p.state.addOrFocus(tab)
}

func (p *workspacePanel) openDraftSideChatTab() {
	if p.activeSessionProjectRemovedPeek() {
		p.setClientErr(client.ErrWorkspaceRequired)
		return
	}
	if p.parent == "" {
		p.notifyToast(p.tr("开始对话后才能创建侧边对话。", "Start a conversation before creating a side chat."), "info")
		return
	}
	// Reuse an existing unsent draft side-chat tab instead of duplicating empty tabs.
	for _, tab := range p.state.tabs.Peek() {
		if tab.kind == tabSideChat && tab.sessionID == "" {
			tab.autoFocus = true
			p.state.activeTabID.Set(tab.id)
			return
		}
	}
	p.state.nextDraftSideNum++
	loc := client.SessionLocation{
		NoProject: p.workspace == "",
	}
	if !loc.NoProject && p.dir != "" && p.dir != p.root {
		loc.WorktreePath = p.dir
	}
	p.state.addOrFocus(&panelTab{
		id:           fmt.Sprintf("side-draft-%d", p.state.nextDraftSideNum),
		kind:         tabSideChat,
		title:        myui.NewSignal(p.tr("新建侧边对话", "New side chat")),
		provider:     client.Provider(p.provider.Peek()),
		draftModel:   p.model.Peek(),
		workspaceID:  myui.NewSignal(p.workspace),
		sideLocation: myui.NewSignal(loc),
		sideStatus:   myui.NewSignal(client.SessionIdle),
		draftText:    myui.NewSignal(""),
		autoFocus:    true,
	})
}

func (a *App) openChildInPanel(key client.SessionKey) bool {
	if _, ok := a.client.(repositoryClient); !ok || key.HostID == "" || key.SessionID == "" {
		return false
	}
	parent := a.activeSess.Peek()
	if parent.ID == "" || parent.HostID != key.HostID {
		return false
	}
	var st *panelSessionState
	if a.lane != nil && a.lane.panel != nil {
		st = a.lane.panel.state
	} else {
		st = a.shellApp().panelSessionFor("sess|" + parent.HostID + "|" + parent.ID)
	}
	if tab := st.findSideChat(key.SessionID); tab != nil {
		st.activeTabID.Set(tab.id)
		a.shellApp().inspectorOpen.Set(true)
		return true
	}
	var child client.Session
	for _, ss := range a.sessionsByH.Peek()[key.HostID] {
		if ss.ID == key.SessionID {
			child = ss
			break
		}
	}
	if child.ID == "" {
		child.ID = key.SessionID
		child.HostID = key.HostID
		child.ParentSessionID = parent.ID
		child.WorkspaceID = parent.WorkspaceID
	}
	if protocol.IsPlaceholderTitle(child.Title) || child.Provider == "" {
		for _, ss := range st.sideChats.Peek() {
			if ss.ID == key.SessionID {
				if protocol.IsPlaceholderTitle(child.Title) && !protocol.IsPlaceholderTitle(ss.Title) {
					child.Title = ss.Title
				}
				if child.Provider == "" {
					child.Provider = ss.Provider
				}
				if child.State == "" {
					child.State = ss.State
				}
				break
			}
		}
	}
	if protocol.IsPlaceholderTitle(child.Title) || child.Provider == "" {
		for _, row := range a.rows.Peek() {
			if row.notice == nil {
				continue
			}
			n := row.notice.Peek()
			if n.ChildSessionID == key.SessionID {
				if protocol.IsPlaceholderTitle(child.Title) && n.Title != "" {
					child.Title = n.Title
				}
				if child.Provider == "" {
					child.Provider = n.Provider
				}
				if child.State == "" {
					child.State = subagentState(n.Detail, child.State)
				}
				break
			}
		}
	}
	lang := a.lang.Peek()
	title := displaySessionTitle(stringsFor(lang), child.Title)
	if title == "" {
		title = [2]string{"子代理", "Subagent"}[lang]
	}
	st.sideRevision++
	st.addOrFocus(&panelTab{
		id:           "side-" + child.ID,
		kind:         tabSideChat,
		title:        myui.NewSignal(title),
		sessionID:    child.ID,
		isSubagent:   child.ParentSessionID != "",
		provider:     child.Provider,
		workspaceID:  myui.NewSignal(child.WorkspaceID),
		sideLocation: myui.NewSignal(client.SessionLocation{NoProject: child.WorkspaceID == ""}),
		sideStatus:   myui.NewSignal(child.State),
		draftText:    myui.NewSignal(""),
	})
	a.shellApp().inspectorOpen.Set(true)
	return true
}

func (p *workspacePanel) openSideChatTab(ss client.Session) {
	if tab := p.state.findSideChat(ss.ID); tab != nil {
		p.state.activeTabID.Set(tab.id)
		return
	}
	title := displaySessionTitle(stringsFor(p.panelTarget.lang), ss.Title)
	p.state.addOrFocus(&panelTab{
		id:           "side-" + ss.ID,
		kind:         tabSideChat,
		title:        myui.NewSignal(title),
		sessionID:    ss.ID,
		isSubagent:   ss.ParentSessionID != "",
		provider:     ss.Provider,
		workspaceID:  myui.NewSignal(ss.WorkspaceID),
		sideLocation: myui.NewSignal(client.SessionLocation{NoProject: ss.WorkspaceID == ""}),
		sideStatus:   myui.NewSignal(ss.State),
		draftText:    myui.NewSignal(""),
	})
}

func (p *workspacePanel) tabIcon(tab *panelTab) {
	switch tab.kind {
	case tabChanges:
		glyph(icPanelChanges, 13, colBarInk)
	case tabLinked:
		glyph(icGitHubLink, 13, colBarInk)
	case tabGitHub:
		myui.Dynamic(func() {
			githubStatusIcon(tab.id, p.state.githubStates.Get()[tab.id])
		})
	case tabHistory, tabRevision:
		glyph(icPanelHistory, 13, colBarInk)
	case tabFiles:
		glyph(icFolder, 13, colBarInk)
	case tabTerminal:
		glyph(icTerminal, 13, colBarInk)
	case tabSideChat:
		myui.Dynamic(func() {
			wsID := ""
			if tab.workspaceID != nil {
				wsID = tab.workspaceID.Get()
			}
			ws := p.workspaceFor(p.host, wsID)
			if ws.ID != "" {
				projectTile(ws, 16)
			} else {
				glyph(icPointer, 13, colBarInk)
			}
		})
	case tabHost:
		glyph(icLaptop, 13, colBarInk)
	}
}

// tabStrip renders Zeron's sleek horizontal multi-tab bar at the top of the right panel
// whenever at least one tab is open, with symmetric 6px insets (40px bar, 28px pills)
// so each tab sits as far from the card's side as from its top.
func (p *workspacePanel) tabStrip() {
	ctx := myui.Current()
	const (
		stripH = float32(40)
		chipH  = float32(28)
		inset  = (stripH - chipH) / 2 // 6 DIPs symmetric top/bottom/left/right
	)
	myui.Show(func() bool { return len(p.state.tabs.Get()) > 0 }, func() {
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center),
			s.Height(stripH), s.Padding(0, inset), s.Gap(4), s.NoShrink(true),
			s.Background(colCanvasBg),
		).Children(func() {
			strip := myui.ScrollView().Style(
				s.Direction(s.Horizontal), s.Align(s.Center),
				s.Grow(1), s.MinWidth(0), s.Height(stripH),
				s.Overflow(s.ScrollX),
			).Scrollbars(false)
			viewSize := strip.Size()
			strip.Children(func() {
				track := myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4),
					s.Height(stripH), s.NoShrink(true),
				)
				trackSize := track.Size()
				strip.Style(s.Dynamic(func() s.Attr {
					if w := trackSize.Get().Width; w > 0 {
						return s.MaxWidth(w)
					}
					return s.Of()
				}))
				strip.OnScroll(func(e myui.ScrollEvent) bool {
					if e.DX != 0 || e.DY == 0 || track.Bounds().W <= strip.Bounds().W {
						return false
					}
					strip.ScrollTo(strip.Bounds().X-track.Bounds().X+e.DY, 0)
					return true
				})
				track.Children(func() {
					myui.Dynamic(func() {
						tabs := p.state.tabs.Get()
						for _, tab := range tabs {
							tab := tab
							hovered := myui.NewSignal(false)
							isActive := func() bool { return p.state.activeTabID.Get() == tab.id }

							pill := rowClickArea(menuTriggerRow().Style(s.Dynamic(func() s.Attr {
								bg := s.Transparent
								if isActive() {
									bg = colRowSelected
								} else if hovered.Get() {
									bg = colRowHover
								}
								return s.Of(
									s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
									s.Height(chipH), s.Padding(0, 6, 0, 9), s.Radius(rheaRadiusControl),
									s.MaxWidth(168), s.NoShrink(true),
									s.Background(bg), s.Pressed(s.Background(colBarPressed)),
								)
							})).
								OnHover(func(in bool) { hovered.Set(in) }).
								PopoverMenu(func(m *myui.Menu) {
									styleActionMenu(m)
									if tab.kind == tabSideChat && tab.sessionID != "" {
										key := client.SessionKey{HostID: p.host, SessionID: tab.sessionID}
										m.Item(p.tr("在主窗口打开", "Open in main")).Icon(sidebarIcons[icExternal]).OnClick(func() {
											p.inspectorExpanded.Set(false)
											p.selectSession(key, false)
										})
										m.Separator()
										m.Item(sideDelete[p.panelTarget.lang]).Icon(sidebarIcons[icTrash]).Danger().OnClick(func() {
											if ss, ok := p.sideChat(key); ok {
												p.deleteConfirm.Set(&ss)
											}
										})
										m.Separator()
									}
									m.Item(p.tr("关闭标签页", "Close tab")).Icon(sidebarIcons[icClose]).OnClick(func() { p.closeTab(tab.id) })
								}), func() { p.state.activeTabID.Set(tab.id) })

							myui.Watch(func() float32 {
								if !isActive() {
									return 0
								}
								return viewSize.Get().Width
							}, func(viewport, _ float32) {
								if viewport > 0 {
									pill.ScrollIntoView(myui.ScrollIntoViewOptions{})
								}
							})
							pill.Children(func() {
								myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Cursor(s.CursorPointer)).
									Focusable().Role(myui.RoleTab).Label(func() string { return p.tabLabel(tab) }).
									OnClick(func() { p.state.activeTabID.Set(tab.id) }).
									Children(func() {
										p.tabIcon(tab)
										if tab.kind == tabSideChat && tab.sideStatus != nil {
											myui.Dynamic(func() {
												st := tab.sideStatus.Get()
												switch st {
												case client.SessionRunning:
													thinkingSpinnerSized(11)
												case client.SessionWaitingApproval, client.SessionError:
													agentStatusIcon(st, 11)
												}
											})
										}
										myui.Text(func() string { return p.tabLabel(tab) }).Style(s.Dynamic(func() s.Attr {
											col := colTextSecondary
											w := s.Regular
											if isActive() {
												col = s.Palette.Text
												w = s.Medium
											}
											return s.Of(s.FontSize(12), s.FontWeight(w), s.TextColor(col), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
										}))
									})
								closeFocused := myui.NewSignal(false)
								focusableButton(p.tr("关闭标签页", "Close tab"), func() { p.closeTab(tab.id) }).
									OnFocus(closeFocused.Set).
									Style(hoverFadeMotion(), s.Dynamic(func() s.Attr {
										op := float32(0)
										if hovered.Get() || closeFocused.Get() || (isActive() && ctx.Preferences().NoHover) {
											op = 1
										}
										return s.Of(
											s.Width(18), s.Height(18), s.Radius(rheaRadiusKeycap),
											s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
											s.Hover(s.Background(colBarHover)), s.Pressed(s.Background(colBarPressed)),
											s.Opacity(op),
										)
									})).
									Children(func() {
										glyph(icClose, 10, colTextSecondary)
									})
							})
						}
					})
				})
			})

			// "+" button opens Panel Home to launch another tab without closing existing ones.
			plusBtn := myui.Row().Style(s.Dynamic(func() s.Attr {
				bg := s.Transparent
				if p.state.activeTabID.Get() == "" {
					bg = colRowSelected
				}
				return s.Of(
					s.Width(chipH), s.Height(chipH), s.Radius(rheaRadiusControl), s.NoShrink(true),
					s.Align(s.Center), s.Justify(s.Center),
					s.Background(bg),
					s.Hover(s.Background(colBarHover)),
					s.Pressed(s.Background(colBarPressed)),
					s.Cursor(s.CursorPointer),
				)
			})).Focusable().Role(myui.RoleButton).Label(p.tr("新建标签页", "New tab")).
				OnClick(func() {
					p.state.activeTabID.Set("")
				})
			plusBtn.Children(func() {
				glyph(icPlus, 14, colBarInk)
			})
		})
	})
}

func panelRow(ic *myui.SVG, label string, click func()) {
	panelCustomRow(func() { glyph(ic, 16, colBarInk) }, label, "", "", click)
}

func panelCustomRow(leading func(), label, sub, hint string, click func()) {
	row := myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(11),
		s.Height(34), s.Padding(0, 9), s.Radius(rheaRadiusControl), s.NoShrink(true), s.Width(s.Fill),
	)
	if click != nil {
		row = row.Role(myui.RoleButton).Label(label).Focusable().
			Style(s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer)).
			OnClick(click)
	}
	row.Children(func() {
		myui.Row().Style(s.Width(18), s.Height(18), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(leading)
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.Grow(1), s.MinWidth(0)).Children(func() {
			myui.Text(label).Style(s.FontSize(13), s.MaxLines(1), s.MinWidth(0), s.When(sub == "", s.Grow(1)))
			if sub != "" {
				myui.Text(sub).Style(s.FontSize(11.5), s.TextColor(colTextTertiary), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
			}
		})
		if hint != "" {
			myui.Text(hint).Style(
				s.Background(colKeycapBg), s.Radius(rheaRadiusKeycap), s.Padding(2, 6),
				s.BorderWidth(1), s.BorderColor(colHairline),
				s.Font("monospace"), s.FontSize(10.5), s.FontWeight(s.Medium),
				s.TextColor(colTextSecondary), s.NoShrink(true),
			)
		}
	})
}

func (p *workspacePanel) home() {
	myui.ScrollView().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Children(func() {
		myui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Padding(36, 16, 28, 16)).Children(func() {
			myui.Column().Style(s.Width(s.Fill), s.MaxWidth(440), s.Gap(2)).Children(func() {
				// Context metadata: Device, Project (with real icon tile), Git branch.
				if p.name != "" {
					panelCustomRow(func() {
						glyph(icLaptop, 16, colBarInk)
					}, p.name, func() string {
						if p.conn != client.ConnConnected && p.conn != "" {
							return connLabel(stringsFor(p.panelTarget.lang), p.conn)
						}
						return ""
					}(), "", func() { p.openHostTab() })
				}

				myui.Dynamic(func() {
					ws := p.workspaceFor(p.host, p.workspace)
					projectName := ws.Name
					if projectName == "" {
						projectName = p.project
					}
					var projectClick func()
					if ws.ID != "" {
						projectClick = func() { p.state.openFilesTab(p.panelTarget.lang) }
					}
					panelCustomRow(func() {
						if ws.ID != "" {
							projectTile(ws, 18)
						} else {
							glyph(icFolder, 16, colBarInk)
						}
					}, projectName, shortDisplayPath(p.dir), "", projectClick)
				})

				// Keep the action rows stationary while the checkout status loads.
				if p.workspace != "" {
					myui.Dynamic(func() {
						br := p.state.branch.Get()
						dirty := p.state.dirtyCount.Get()
						if br == "" && p.dir == p.root {
							ws := p.workspaceFor(p.host, p.workspace)
							br, dirty = ws.Branch, ws.DirtyCount
						}
						icon := func() { glyph(icGitBranch, 15, colBarInk) }
						if br == "" {
							panelCustomRow(icon, "", "", "", nil)
							return
						}
						badge := ""
						if dirty > 0 {
							badge = fmt.Sprintf("%d", dirty)
						}
						panelCustomRow(icon, br, "", badge, func() { p.openChangesTab() })
					})
				}

				panelHeading(p.tr("打开", "Open"))
				type homeChoice struct {
					icon          *myui.SVG
					label, action string
				}
				var choices []homeChoice
				if p.workspace != "" {
					choices = append(choices, homeChoice{icFolder, p.tr("文件", "Files"), "files"})
				}
				if p.canOpenTerminal() {
					choices = append(choices, homeChoice{icTerminal, p.tr("终端", "Terminal"), "terminal"})
				}
				if p.parent != "" {
					choices = append(choices, homeChoice{icPointer, p.tr("侧边对话", "Side chat"), "side"})
				}
				if p.workspace != "" {
					choices = append(choices,
						homeChoice{icPanelChanges, p.tr("更改", "Changes"), "status"},
						homeChoice{icPanelHistory, p.tr("历史", "History"), "history"},
						homeChoice{icGitHubLink, p.tr("已关联项", "Linked items"), "linked"},
					)
				}
				for _, v := range choices {
					v := v
					click := func() {
						switch v.action {
						case "side":
							p.openDraftSideChatTab()
						case "terminal":
							p.openTerminalTab()
						case "files":
							p.state.openFilesTab(p.panelTarget.lang)
						case "status":
							p.openChangesTab()
						case "linked":
							p.state.openLinkedItems()
						case "history":
							p.openHistoryTab()
						}
					}
					panelRow(v.icon, v.label, click)
				}

				p.sideList()
			})
		})
	})
}

func shortDisplayPath(full string) string {
	if full == "" {
		return ""
	}
	norm := filepath.ToSlash(full)
	parts := strings.Split(strings.TrimSuffix(norm, "/"), "/")
	if len(parts) <= 2 {
		return norm
	}
	return "…/" + parts[len(parts)-2] + "/" + parts[len(parts)-1]
}

func panelHeading(title string) {
	myui.Text(title).Style(
		s.Padding(20, 8, 6, 8), s.FontSize(11), s.FontWeight(s.Semibold),
		s.TextColor(colTextTertiary), s.NoShrink(true),
	)
}

func panelButton(label string, click func()) myui.Element {
	return myui.Row().Style(s.Padding(4, 10), s.MinHeight(compactControl), s.Radius(rheaRadiusControl), s.Align(s.Center), s.NoShrink(true), s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)), s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)), s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Label(label).OnClick(click).Children(func() {
		myui.Text(label).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
	})
}
