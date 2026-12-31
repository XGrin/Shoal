package ui

import (
	"fmt"
	"math"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

const splitKeyStepPercent = 5

var (
	splitOpenRightCopy       = [2]string{"在右侧分屏打开", "Open in split right"}
	splitOpenBelowCopy       = [2]string{"在下方分屏打开", "Open in split below"}
	splitRightActionCopy     = [2]string{"向右分屏", "Split right"}
	splitBelowActionCopy     = [2]string{"向下分屏", "Split below"}
	splitClosePaneCopy       = [2]string{"关闭窗格", "Close pane"}
	splitMaxPanesToast       = [2]string{"最多支持 9 个分屏窗格", "Up to 9 split panes"}
	splitResizeHorizLabel    = [2]string{"调整左右分屏比例", "Resize horizontal split"}
	splitResizeVertLabel     = [2]string{"调整上下分屏比例", "Resize vertical split"}
	splitFocusPaneCopy       = [2]string{"切换分屏窗格 1–9", "Focus split pane 1–9"}
	splitRunningBadge        = [2]string{"运行中", "Running"}
	splitApprovalBadge       = [2]string{"等待审批", "Awaiting Approval"}
	splitErrorBadge          = [2]string{"错误", "Error"}
	splitPaneOpenedAnnounce  = [2]string{"已打开分屏窗格 %d：%s", "Opened split pane %d: %s"}
	splitPaneFocusedAnnounce = [2]string{"已切换到分屏窗格 %d：%s", "Focused split pane %d: %s"}
	splitPaneClosedAnnounce  = [2]string{"已关闭分屏窗格，当前为窗格 %d：%s", "Closed split pane, now on pane %d: %s"}
	splitPaneSwappedAnnounce = [2]string{"已交换窗格位置", "Swapped split panes"}
	splitPaneMovedAnnounce   = [2]string{"已移动窗格位置", "Moved split pane"}
)

type splitDragKind uint8

const (
	splitDragIdle splitDragKind = iota
	splitDragSidebar
	splitDragPane
)

type splitDropZone uint8

const (
	splitDropNone splitDropZone = iota
	splitDropLeft
	splitDropRight
	splitDropTop
	splitDropBottom
	splitDropSwap
)

type splitDragState struct {
	kind         splitDragKind
	sessionKey   client.SessionKey
	sourcePaneID string
	targetPaneID string
	zone         splitDropZone
}

type splitPaneDragPayload struct {
	paneID string
}

// splitDropZoneForPoint maps a window-space pointer position inside a pane's
// bounds to the nearest directional split edge.
func splitDropZoneForPoint(bounds myui.Rect, at myui.Point) splitDropZone {
	if bounds.W <= 0 || bounds.H <= 0 {
		return splitDropNone
	}
	nx := (at.X - bounds.X) / bounds.W
	ny := (at.Y - bounds.Y) / bounds.H
	if nx < 0 {
		nx = 0
	} else if nx > 1 {
		nx = 1
	}
	if ny < 0 {
		ny = 0
	} else if ny > 1 {
		ny = 1
	}
	dLeft := nx
	dRight := 1 - nx
	dTop := ny
	dBottom := 1 - ny

	best := dRight
	zone := splitDropRight
	if dLeft < best {
		best = dLeft
		zone = splitDropLeft
	}
	if dBottom < best {
		best = dBottom
		zone = splitDropBottom
	}
	if dTop < best {
		zone = splitDropTop
	}
	return zone
}

// splitPaneDropZoneForPoint maps a window-space pointer position inside a target
// pane during an existing-pane drag: the inner band maps to swap while the four
// outer edges map to directional split rearrangement (left/right/top/bottom).
func splitPaneDropZoneForPoint(bounds myui.Rect, at myui.Point) splitDropZone {
	if bounds.W <= 0 || bounds.H <= 0 {
		return splitDropNone
	}
	nx := (at.X - bounds.X) / bounds.W
	ny := (at.Y - bounds.Y) / bounds.H
	if nx < 0 {
		nx = 0
	} else if nx > 1 {
		nx = 1
	}
	if ny < 0 {
		ny = 0
	} else if ny > 1 {
		ny = 1
	}
	const edgeBand = float32(0.28)
	if nx >= edgeBand && nx <= 1-edgeBand && ny >= edgeBand && ny <= 1-edgeBand {
		return splitDropSwap
	}
	return splitDropZoneForPoint(bounds, at)
}

type splitPaneRuntime struct {
	paneID     string
	shell      *App
	app        *App
	lane       *conversationLane
	sessionKey client.SessionKey
	loadGen    uint64
	loading    *myui.Signal[bool]
	ready      *myui.Signal[bool]
	failed     *myui.Signal[bool]
}

func (rt *splitPaneRuntime) isClosed() bool {
	return rt == nil || rt.lane == nil || rt.lane.closed
}

func (a *App) newSplitPaneRuntime(paneID string, key client.SessionKey) *splitPaneRuntime {
	laneApp := newConversationState(a.client, Options{
		Lang:           a.lang.Peek(),
		PictureStore:   a.pictureStore,
		PickFiles:      a.pickFiles,
		PickDirectory:  a.pickDirectory,
		SaveAttachment: a.saveAttachment,
		OpenAttachment: a.openAttachment,
		RevealPath:     a.revealPath,
		OpenPath:       a.openPath,
	})
	laneApp.ctx = a.ctx
	laneApp.lang, laneApp.themeMode, laneApp.enterToSend = a.lang, a.themeMode, a.enterToSend
	laneApp.agentPrefs = a.agentPrefs
	laneApp.hosts, laneApp.workspacesByH, laneApp.sessionsByH = a.hosts, a.workspacesByH, a.sessionsByH
	laneApp.seenErrorSessions = a.seenErrorSessions
	laneApp.compose.shareWith(&a.compose)
	laneApp.applyMarkdownPrefs(a.appPrefs.Peek())

	hostID := key.HostID
	if hostID == "" {
		hostID = a.chatTargetHostPeek().ID
	}
	laneApp.activeHost = myui.NewSignal(hostID)
	laneApp.provider = myui.NewSignal(a.provider.Peek())
	laneApp.model = myui.NewSignal(a.model.Peek())
	laneApp.permission = myui.NewSignal(a.permission.Peek())
	laneApp.reasoningEffort = myui.NewSignal(a.reasoningEffort.Peek())

	rt := &splitPaneRuntime{
		paneID:  paneID,
		shell:   a,
		app:     laneApp,
		loading: myui.NewSignal(false),
		ready:   myui.NewSignal(key.SessionID == ""),
		failed:  myui.NewSignal(false),
	}
	lane := &conversationLane{
		shell:     a,
		splitPane: rt,
		loading:   rt.loading,
		ready:     rt.ready,
		failed:    rt.failed,
	}
	rt.lane = lane
	laneApp.lane = lane

	lane.unsubscribe = a.subscribePanelEvents(func(ev client.Event) {
		if rt.isClosed() || rt.sessionKey.SessionID == "" {
			return
		}
		if ev.HostID != rt.sessionKey.HostID || ev.SessionID != rt.sessionKey.SessionID || ev.Kind == client.EventHostChanged {
			return
		}
		if !rt.ready.Peek() {
			if ev.Kind == client.EventSessionReloaded {
				if ss, items, diffs, err := laneApp.conversationSnapshot(rt.sessionKey); err == nil {
					laneApp.mountSession(rt.sessionKey, ss, items, diffs, false)
					rt.failed.Set(false)
					rt.ready.Set(true)
				}
			}
			return
		}
		laneApp.applyEvent(ev)
	})

	if key.SessionID != "" {
		rt.switchSession(key)
	}
	return rt
}

func (rt *splitPaneRuntime) releaseWatch() {
	if rt.lane != nil && rt.lane.release != nil {
		rel := rt.lane.release
		rt.lane.release = nil
		rel()
	}
}

func (rt *splitPaneRuntime) bindMountedSession(key client.SessionKey) {
	if rt.isClosed() {
		return
	}
	if rt.sessionKey != key {
		rt.releaseWatch()
		rt.sessionKey = key
		if key.SessionID != "" {
			if w, ok := rt.shell.client.(panelSessionWatcher); ok {
				rt.lane.release = w.WatchPanelSession(key)
			}
		}
	} else if key.SessionID != "" && rt.lane.release == nil {
		if w, ok := rt.shell.client.(panelSessionWatcher); ok {
			rt.lane.release = w.WatchPanelSession(key)
		}
	}
	if key.SessionID == "" {
		rt.loadGen++
	}
	rt.loading.Set(false)
	rt.failed.Set(false)
	rt.ready.Set(true)
	rt.shell.syncSplitLeafSession(rt.paneID, key)
}

func (rt *splitPaneRuntime) switchSession(key client.SessionKey) {
	if rt.isClosed() {
		return
	}
	if rt.sessionKey.SessionID != "" && rt.sessionKey != key {
		rt.app.saveSessionDraft(rt.sessionKey, rt.app.draft.Peek())
	} else if rt.app.activeKey.Peek().SessionID == "" && key.SessionID != "" {
		rt.app.retainHomeDraft()
	}
	rt.releaseWatch()
	rt.sessionKey = key
	rt.loadGen++
	gen := rt.loadGen
	if key.SessionID == "" {
		rt.app.clearActiveSession()
		rt.loading.Set(false)
		rt.failed.Set(false)
		rt.ready.Set(true)
		rt.shell.syncSplitLeafSession(rt.paneID, client.SessionKey{})
		return
	}
	if w, ok := rt.shell.client.(panelSessionWatcher); ok {
		rt.lane.release = w.WatchPanelSession(key)
	}
	rt.shell.syncSplitLeafSession(rt.paneID, key)
	if snap, ok := rt.shell.client.(panelSnapshotter); ok {
		if ss, items, diffs, err := snap.PanelSnapshot(key); err == nil && ss.ID != "" {
			rt.app.mountSession(key, ss, items, diffs, false)
			rt.failed.Set(false)
			rt.ready.Set(true)
		}
	}
	rt.loading.Set(true)
	rt.failed.Set(false)
	rt.app.runAsync(func() func() {
		var loadErr error
		if sc, ok := rt.shell.client.(sideClient); ok {
			_, _, loadErr = sc.PanelDetail(key)
		} else {
			_, _, _, loadErr = rt.shell.client.SessionDetail(key)
		}
		return func() {
			if rt.isClosed() || gen != rt.loadGen {
				return
			}
			rt.loading.Set(false)
			if loadErr != nil {
				if !rt.ready.Peek() {
					rt.failed.Set(true)
				}
				rt.app.setClientErr(loadErr)
				return
			}
			ss, items, diffs, err := rt.app.conversationSnapshot(key)
			if err != nil {
				if !rt.ready.Peek() {
					rt.failed.Set(true)
				}
				rt.app.setClientErr(err)
				return
			}
			rt.app.mountSession(key, ss, items, diffs, false)
			rt.failed.Set(false)
			rt.ready.Set(true)
		}
	})
}

func (rt *splitPaneRuntime) close() {
	if rt.isClosed() {
		return
	}
	if rt.sessionKey.SessionID != "" {
		rt.app.saveSessionDraft(rt.sessionKey, rt.app.draft.Peek())
	}
	rt.lane.close()
}

func (a *App) initSplitState(initAppPrefs client.AppPrefs) {
	a.splitPrimaryID = "pane-1"
	a.splitSeq = 1
	a.splitRoot = myui.NewSignalFunc(newSingleSplitRoot(a.splitPrimaryID, client.SessionKey{}), splitStructureEqual)
	a.splitFocusedID = myui.NewSignal(a.splitPrimaryID)
	a.splitPanes = make(map[string]*splitPaneRuntime)
	a.splitRatios = make(map[string]*myui.Signal[float32])
	a.splitCards = make(map[string]myui.Element)
	a.splitDrag = myui.NewSignal(splitDragState{})
	if initAppPrefs.RestoreSplitLayout && initAppPrefs.SplitLayout != nil && splitLeafCount(initAppPrefs.SplitLayout.Root) > 1 {
		a.splitPendingRestore = initAppPrefs.SplitLayout.Clone()
	}
}

func (a *App) nextSplitID(prefix string) string {
	var root *client.SplitNode
	if a.splitRoot != nil {
		root = a.splitRoot.Peek()
	}
	for {
		a.splitSeq++
		id := fmt.Sprintf("%s-%d", prefix, a.splitSeq)
		if splitHasNodeID(root, id) {
			continue
		}
		if _, exists := a.splitPanes[id]; exists {
			continue
		}
		if _, exists := a.splitRatios[id]; exists {
			continue
		}
		return id
	}
}

func (a *App) splitRatioSignal(branchID string, initial float32) *myui.Signal[float32] {
	if a.splitRatios == nil {
		a.splitRatios = make(map[string]*myui.Signal[float32])
	}
	if sig, ok := a.splitRatios[branchID]; ok {
		return sig
	}
	if initial < 0.1 || initial > 0.9 {
		initial = splitDefaultRatio
	}
	sig := myui.NewSignal(initial)
	a.splitRatios[branchID] = sig
	return sig
}

func (a *App) pruneUnusedSplitRatios(root *client.SplitNode) {
	if len(a.splitRatios) == 0 {
		return
	}
	live := make(map[string]struct{})
	collectSplitBranchIDs(root, live)
	for id := range a.splitRatios {
		if _, ok := live[id]; !ok {
			delete(a.splitRatios, id)
		}
	}
}

func (a *App) splitPaneApp(paneID string) *App {
	shell := a.shellApp()
	if paneID == "" || paneID == shell.splitPrimaryID {
		return shell
	}
	if rt, ok := shell.splitPanes[paneID]; ok && rt != nil && rt.app != nil {
		return rt.app
	}
	return shell
}

// focusedConversation returns the currently focused desktop pane's App reactively.
func (a *App) focusedConversation() *App {
	shell := a.shellApp()
	if shell.splitFocusedID == nil {
		return shell
	}
	id := shell.splitFocusedID.Get()
	if shell.splitRoot != nil {
		shell.splitRoot.Get()
	}
	return shell.splitPaneApp(id)
}

// focusedConversationPeek returns the currently focused desktop pane's App without tracking.
func (a *App) focusedConversationPeek() *App {
	shell := a.shellApp()
	if shell.splitFocusedID == nil {
		return shell
	}
	return shell.splitPaneApp(shell.splitFocusedID.Peek())
}

func (a *App) isSplitMultiPanePeek() bool {
	shell := a.shellApp()
	return shell.splitRoot != nil && splitLeafCount(shell.splitRoot.Peek()) > 1
}

func (a *App) syncSplitLeafSession(paneID string, key client.SessionKey) {
	if a.lane != nil || a.splitRoot == nil || paneID == "" {
		return
	}
	cur := a.splitRoot.Peek()
	leaf := splitFindLeaf(cur, paneID)
	if leaf == nil {
		return
	}
	var curKey client.SessionKey
	if leaf.Session != nil {
		curKey = *leaf.Session
	}
	if curKey == key {
		return
	}
	if key.HostID != "" && key.SessionID != "" {
		k := key
		leaf.Session = &k
	} else {
		leaf.Session = nil
	}
	if splitLeafCount(cur) > 1 {
		a.persistSplitLayout()
	}
}

func (a *App) syncPrimarySplitLeaf(key client.SessionKey) {
	a.syncSplitLeafSession(a.splitPrimaryID, key)
}

func (a *App) persistSplitLayout() {
	shell := a.shellApp()
	if shell.splitRoot == nil || shell.splitRestoring {
		return
	}
	root := shell.splitRoot.Peek()
	var state *client.SplitLayoutState
	if splitLeafCount(root) > 1 {
		cloned := root.Clone()
		var syncRatios func(*client.SplitNode)
		syncRatios = func(n *client.SplitNode) {
			if n == nil || !isSplitBranch(n) {
				return
			}
			if sig, ok := shell.splitRatios[n.ID]; ok {
				n.Ratio = sig.Peek()
			}
			syncRatios(n.First)
			syncRatios(n.Second)
		}
		syncRatios(cloned)
		state = &client.SplitLayoutState{
			Root:      cloned,
			FocusedID: shell.splitFocusedID.Peek(),
		}
	}
	shell.updateAppPrefs(func(p *client.AppPrefs) {
		p.SplitLayout = state
	})
}

func (a *App) isDesktopLayoutPeek() bool {
	shell := a.shellApp()
	return shell.ctx == nil || classifyWidth(shell.ctx.Size().Peek().Width) == layoutDesktop
}

func (a *App) splitPaneInfoPeek(paneID string) (index int, title string) {
	shell := a.shellApp()
	var leaf *client.SplitNode
	if shell.splitRoot != nil {
		for i, lf := range splitLeaves(shell.splitRoot.Peek()) {
			if lf.ID == paneID {
				index = i + 1
				leaf = lf
				break
			}
		}
	}
	cp := shell.strPeek()
	title = cp.NewSession
	if paneApp := shell.splitPaneApp(paneID); paneApp != nil {
		if sess := paneApp.activeSess.Peek(); sess.ID != "" {
			if leaf == nil || leaf.Session == nil || leaf.Session.SessionID == "" || sess.Key() == *leaf.Session {
				return index, displaySessionTitle(cp, sess.Title)
			}
		}
	}
	if leaf != nil && leaf.Session != nil && leaf.Session.SessionID != "" {
		if sess, ok := findSessionInList(shell.sessionsByH.Peek()[leaf.Session.HostID], leaf.Session.SessionID); ok {
			return index, displaySessionTitle(cp, sess.Title)
		}
	}
	return index, title
}

func (a *App) announceSplitStatus(msg string) {
	shell := a.shellApp()
	if shell.ctx == nil || msg == "" {
		return
	}
	shell.ctx.Announce(msg)
}

func (a *App) focusSplitPaneComposer(paneID string, remounting bool) {
	shell := a.shellApp()
	paneApp := shell.splitPaneApp(paneID)
	if paneApp == nil {
		return
	}
	if remounting {
		paneApp.pendingComposerFocus = true
		return
	}
	if paneApp.composerEl != nil && paneApp.composerEl.Valid() {
		paneApp.pendingComposerFocus = false
		paneApp.composerEl.Focus()
		return
	}
	paneApp.pendingComposerFocus = true
	if card, ok := shell.splitCards[paneID]; ok && card.Valid() {
		card.Focus()
	}
}

func (a *App) beginSidebarSplitDrag(key client.SessionKey) {
	shell := a.shellApp()
	if shell.splitDrag == nil || key.HostID == "" || key.SessionID == "" {
		return
	}
	if !shell.isDesktopLayoutPeek() || shell.settingsOpen.Peek() || shell.sessionDeletePendingPeek(key) {
		return
	}
	shell.splitDrag.Set(splitDragState{
		kind:       splitDragSidebar,
		sessionKey: key,
	})
}

func (a *App) endSidebarSplitDrag(key client.SessionKey) {
	shell := a.shellApp()
	if shell.splitDrag == nil {
		return
	}
	cur := shell.splitDrag.Peek()
	if cur.kind == splitDragSidebar && (key.SessionID == "" || cur.sessionKey == key) {
		shell.splitDrag.Set(splitDragState{})
	}
}

func (a *App) beginPaneSplitDrag(paneID string) {
	shell := a.shellApp()
	if shell.splitDrag == nil || paneID == "" {
		return
	}
	if !shell.isDesktopLayoutPeek() || !shell.isSplitMultiPanePeek() || shell.settingsOpen.Peek() {
		return
	}
	shell.splitDrag.Set(splitDragState{
		kind:         splitDragPane,
		sourcePaneID: paneID,
	})
}

func (a *App) endPaneSplitDrag(paneID string) {
	shell := a.shellApp()
	if shell.splitDrag == nil {
		return
	}
	cur := shell.splitDrag.Peek()
	if cur.kind == splitDragPane && (paneID == "" || cur.sourcePaneID == paneID) {
		shell.splitDrag.Set(splitDragState{})
	}
}

func (a *App) updateSidebarSplitDragTarget(key client.SessionKey, targetPaneID string, zone splitDropZone) {
	shell := a.shellApp()
	if shell.splitDrag == nil || targetPaneID == "" || zone == splitDropNone {
		return
	}
	if !shell.isDesktopLayoutPeek() || shell.settingsOpen.Peek() || key.SessionID == "" || shell.sessionDeletePendingPeek(key) {
		shell.clearSplitDrag()
		return
	}
	shell.splitDrag.Set(splitDragState{
		kind:         splitDragSidebar,
		sessionKey:   key,
		targetPaneID: targetPaneID,
		zone:         zone,
	})
}

func (a *App) updatePaneSplitDragTarget(sourcePaneID, targetPaneID string, zone splitDropZone) {
	shell := a.shellApp()
	if shell.splitDrag == nil || sourcePaneID == "" || targetPaneID == "" || sourcePaneID == targetPaneID || zone == splitDropNone {
		return
	}
	if !shell.isDesktopLayoutPeek() || !shell.isSplitMultiPanePeek() || shell.settingsOpen.Peek() {
		shell.clearSplitDrag()
		return
	}
	shell.splitDrag.Set(splitDragState{
		kind:         splitDragPane,
		sourcePaneID: sourcePaneID,
		targetPaneID: targetPaneID,
		zone:         zone,
	})
}

func (a *App) clearSplitDragTarget(paneID string) {
	shell := a.shellApp()
	if shell.splitDrag == nil {
		return
	}
	cur := shell.splitDrag.Peek()
	if cur.kind == splitDragIdle || cur.targetPaneID != paneID {
		return
	}
	cur.targetPaneID = ""
	cur.zone = splitDropNone
	shell.splitDrag.Set(cur)
}

func (a *App) clearSplitDrag() {
	shell := a.shellApp()
	if shell.splitDrag == nil {
		return
	}
	if shell.splitDrag.Peek().kind != splitDragIdle {
		shell.splitDrag.Set(splitDragState{})
	}
}

func (a *App) openSessionInSplit(key client.SessionKey, axis client.SplitAxis) bool {
	shell := a.shellApp()
	if shell.splitFocusedID == nil {
		return false
	}
	return shell.openSessionInSplitTarget(shell.splitFocusedID.Peek(), key, axis, false)
}

func (a *App) openSessionInSplitAt(targetID string, key client.SessionKey, zone splitDropZone) bool {
	shell := a.shellApp()
	if !shell.isDesktopLayoutPeek() || key.HostID == "" || key.SessionID == "" || shell.sessionDeletePendingPeek(key) {
		return false
	}
	var axis client.SplitAxis
	var insertFirst bool
	switch zone {
	case splitDropLeft:
		axis, insertFirst = client.SplitRow, true
	case splitDropRight:
		axis, insertFirst = client.SplitRow, false
	case splitDropTop:
		axis, insertFirst = client.SplitCol, true
	case splitDropBottom:
		axis, insertFirst = client.SplitCol, false
	default:
		return false
	}
	return shell.openSessionInSplitTarget(targetID, key, axis, insertFirst)
}

func (a *App) openSessionInSplitTarget(targetID string, key client.SessionKey, axis client.SplitAxis, insertFirst bool) bool {
	shell := a.shellApp()
	if shell.splitRoot == nil {
		return false
	}
	shell.clearSplitDrag()
	cur := shell.splitRoot.Peek()
	if splitLeafCount(cur) >= maxSplitPanes {
		shell.notifyToast(splitMaxPanesToast[shell.lang.Peek()], "info")
		return false
	}
	if splitFindLeaf(cur, targetID) == nil {
		targetID = shell.splitFocusedID.Peek()
	}
	if splitFindLeaf(cur, targetID) == nil {
		targetID = firstLeafIDOf(cur)
	}
	// Ensure primary leaf records its active session before branching.
	if shell.splitPrimaryID != "" {
		cur = splitSetLeafSession(cur, shell.splitPrimaryID, shell.activeKey.Peek())
	}
	newPaneID := shell.nextSplitID("pane")
	newBranchID := shell.nextSplitID("split")
	next, ok := splitSplitLeaf(cur, targetID, axis, insertFirst, newPaneID, newBranchID, key)
	if !ok {
		return false
	}
	shell.splitRatioSignal(newBranchID, splitDefaultRatio)
	rt := shell.newSplitPaneRuntime(newPaneID, key)
	shell.splitPanes[newPaneID] = rt
	if shell.settingsOpen.Peek() {
		shell.settingsOpen.Set(false)
	}
	shell.splitRoot.Set(next)
	shell.splitFocusedID.Set(newPaneID)
	idx, title := shell.splitPaneInfoPeek(newPaneID)
	shell.announceSplitStatus(fmt.Sprintf(splitPaneOpenedAnnounce[shell.lang.Peek()], idx, title))
	shell.focusSplitPaneComposer(newPaneID, true)
	shell.persistSplitLayout()
	return true
}

func (a *App) swapSplitPanes(paneA, paneB string) bool {
	shell := a.shellApp()
	if shell.splitRoot == nil || !shell.isDesktopLayoutPeek() {
		return false
	}
	shell.clearSplitDrag()
	cur := shell.splitRoot.Peek()
	if shell.splitPrimaryID != "" {
		cur = splitSetLeafSession(cur, shell.splitPrimaryID, shell.activeKey.Peek())
	}
	next, ok := splitSwapLeaves(cur, paneA, paneB)
	if !ok {
		return false
	}
	shell.splitRoot.Set(next)
	shell.splitFocusedID.Set(paneA)
	shell.announceSplitStatus(splitPaneSwappedAnnounce[shell.lang.Peek()])
	shell.focusSplitPaneComposer(paneA, true)
	shell.persistSplitLayout()
	return true
}

func (a *App) moveSplitPane(sourceID, targetID string, zone splitDropZone) bool {
	shell := a.shellApp()
	if shell.splitRoot == nil || !shell.isDesktopLayoutPeek() {
		return false
	}
	shell.clearSplitDrag()
	var axis client.SplitAxis
	var insertFirst bool
	switch zone {
	case splitDropLeft:
		axis, insertFirst = client.SplitRow, true
	case splitDropRight:
		axis, insertFirst = client.SplitRow, false
	case splitDropTop:
		axis, insertFirst = client.SplitCol, true
	case splitDropBottom:
		axis, insertFirst = client.SplitCol, false
	default:
		return false
	}
	cur := shell.splitRoot.Peek()
	if shell.splitPrimaryID != "" {
		cur = splitSetLeafSession(cur, shell.splitPrimaryID, shell.activeKey.Peek())
	}
	newBranchID := shell.nextSplitID("split")
	next, ok := splitMoveLeaf(cur, sourceID, targetID, axis, insertFirst, newBranchID)
	if !ok {
		return false
	}
	shell.splitRatioSignal(newBranchID, splitDefaultRatio)
	shell.pruneUnusedSplitRatios(next)
	shell.splitRoot.Set(next)
	shell.splitFocusedID.Set(sourceID)
	shell.announceSplitStatus(splitPaneMovedAnnounce[shell.lang.Peek()])
	shell.focusSplitPaneComposer(sourceID, true)
	shell.persistSplitLayout()
	return true
}

func (a *App) splitFocusedPane(axis client.SplitAxis) bool {
	shell := a.shellApp()
	if !shell.isDesktopLayoutPeek() {
		return false
	}
	focused := shell.focusedConversationPeek()
	key := focused.activeKey.Peek()
	return shell.openSessionInSplit(key, axis)
}

func (a *App) activateSplitPane(paneID string) bool {
	shell := a.shellApp()
	if shell.splitRoot == nil || paneID == "" {
		return false
	}
	if splitFindLeaf(shell.splitRoot.Peek(), paneID) == nil {
		return false
	}
	if shell.splitFocusedID.Peek() == paneID {
		return false
	}
	shell.splitFocusedID.Set(paneID)
	if focused := shell.splitPaneApp(paneID); focused != nil {
		focused.acknowledgeActiveSessionError()
	}
	shell.markVisibleSessionRead()
	idx, title := shell.splitPaneInfoPeek(paneID)
	shell.announceSplitStatus(fmt.Sprintf(splitPaneFocusedAnnounce[shell.lang.Peek()], idx, title))
	return true
}

func (a *App) focusSplitPane(paneID string) {
	if !a.activateSplitPane(paneID) {
		return
	}
	a.shellApp().focusSplitPaneComposer(paneID, false)
}

func (a *App) focusSplitPaneByIndex(index int) bool {
	shell := a.shellApp()
	if shell.splitRoot == nil {
		return false
	}
	leaves := splitLeaves(shell.splitRoot.Peek())
	if index < 1 || index > len(leaves) {
		return false
	}
	targetID := leaves[index-1].ID
	shell.focusSplitPane(targetID)
	shell.focusSplitPaneComposer(targetID, false)
	return true
}

func (a *App) closeSplitPane(paneID string) bool {
	shell := a.shellApp()
	if shell.splitRoot == nil || paneID == "" {
		return false
	}
	shell.clearSplitDrag()
	next, fallbackFocus, closed := splitCloseLeaf(shell.splitRoot.Peek(), paneID)
	if !closed {
		return false
	}
	if rt, ok := shell.splitPanes[paneID]; ok {
		rt.close()
		delete(shell.splitPanes, paneID)
	}
	if paneID == shell.splitPrimaryID {
		promotedID := fallbackFocus
		if promotedID == "" || splitFindLeaf(next, promotedID) == nil {
			promotedID = firstLeafIDOf(next)
		}
		var promotedKey client.SessionKey
		if rt, ok := shell.splitPanes[promotedID]; ok && rt != nil {
			promotedKey = rt.app.activeKey.Peek()
			if promotedKey.SessionID == "" {
				promotedKey = rt.sessionKey
			}
			rt.close()
			delete(shell.splitPanes, promotedID)
		} else if lf := splitFindLeaf(next, promotedID); lf != nil && lf.Session != nil {
			promotedKey = *lf.Session
		}
		shell.splitPrimaryID = promotedID
		next = splitSetLeafSession(next, promotedID, promotedKey)
		if promotedKey.SessionID != "" {
			shell.selectSessionWithoutHistory(promotedKey, false)
		} else {
			shell.clearActiveSession()
		}
	}
	wasFocused := shell.splitFocusedID.Peek() == paneID
	shell.pruneUnusedSplitRatios(next)
	shell.splitRoot.Set(next)
	targetFocus := shell.splitFocusedID.Peek()
	if wasFocused {
		shell.splitFocusedID.Set(fallbackFocus)
		targetFocus = fallbackFocus
	}
	idx, title := shell.splitPaneInfoPeek(targetFocus)
	shell.announceSplitStatus(fmt.Sprintf(splitPaneClosedAnnounce[shell.lang.Peek()], idx, title))
	shell.focusSplitPaneComposer(targetFocus, true)
	shell.persistSplitLayout()
	return true
}

func (a *App) closeFocusedSplitPane() bool {
	shell := a.shellApp()
	if !shell.isSplitMultiPanePeek() {
		return false
	}
	return shell.closeSplitPane(shell.splitFocusedID.Peek())
}

func (a *App) newSessionInFocusedPane(pushMobile bool) {
	a.createSessionInFocusedPane("", "", pushMobile)
}

func (a *App) draftWithoutProjectInFocusedPane(hostID string, pushMobile bool) {
	shell := a.shellApp()
	focusedID := shell.splitFocusedID.Peek()
	if !pushMobile && shell.isSplitMultiPanePeek() && focusedID != shell.splitPrimaryID {
		if rt, ok := shell.splitPanes[focusedID]; ok && rt != nil {
			if shell.settingsOpen.Peek() {
				shell.settingsOpen.Set(false)
			}
			rt.app.draftWithoutProject(hostID, false)
			shell.focusSplitPaneComposer(focusedID, false)
			return
		}
	}
	shell.draftWithoutProject(hostID, pushMobile)
}

func (a *App) createSessionInFocusedPane(hostID, workspaceID string, pushMobile bool) {
	shell := a.shellApp()
	focusedID := shell.splitFocusedID.Peek()
	if !pushMobile && shell.isSplitMultiPanePeek() && focusedID != shell.splitPrimaryID {
		if rt, ok := shell.splitPanes[focusedID]; ok && rt != nil {
			if shell.settingsOpen.Peek() {
				shell.settingsOpen.Set(false)
			}
			rt.app.createSession(hostID, workspaceID, false)
			shell.focusSplitPaneComposer(focusedID, false)
			return
		}
	}
	shell.createSession(hostID, workspaceID, pushMobile)
}

func (a *App) selectSessionInFocusedPane(key client.SessionKey, pushMobile bool) {
	shell := a.shellApp()
	focusedID := shell.splitFocusedID.Peek()
	if !shell.isSplitMultiPanePeek() || focusedID == shell.splitPrimaryID {
		shell.selectSession(key, pushMobile)
		return
	}
	rt, ok := shell.splitPanes[focusedID]
	if !ok || rt == nil {
		shell.selectSession(key, pushMobile)
		return
	}
	if shell.settingsOpen.Peek() {
		shell.settingsOpen.Set(false)
	}
	rt.switchSession(key)
}

func (a *App) closeAllSplitPanes() {
	a.clearSplitDrag()
	for id, rt := range a.splitPanes {
		if rt != nil {
			rt.close()
		}
		delete(a.splitPanes, id)
	}
}

func (a *App) pruneDeletedSplitSessions(deleted map[client.SessionKey]struct{}) {
	if a.lane != nil || a.splitRoot == nil || len(deleted) == 0 {
		return
	}
	for _, leaf := range splitLeaves(a.splitRoot.Peek()) {
		if leaf.Session == nil {
			continue
		}
		if _, gone := deleted[*leaf.Session]; !gone {
			continue
		}
		if splitLeafCount(a.splitRoot.Peek()) > 1 {
			a.closeSplitPane(leaf.ID)
		} else if rt, ok := a.splitPanes[leaf.ID]; ok && rt != nil {
			rt.switchSession(client.SessionKey{})
		} else {
			a.syncSplitLeafSession(leaf.ID, client.SessionKey{})
		}
	}
}

func (a *App) restoreSplitLayoutIfReady() {
	if a.lane != nil || a.splitPendingRestore == nil {
		return
	}
	if !a.appPrefs.Peek().RestoreSplitLayout {
		a.splitPendingRestore = nil
		return
	}
	saved := a.splitPendingRestore
	leaves := splitLeaves(saved.Root)
	if len(leaves) <= 1 {
		a.splitPendingRestore = nil
		return
	}
	// Wait until every referenced host has finished connecting (or is absent).
	for _, leaf := range leaves {
		if leaf.Session == nil || leaf.Session.HostID == "" {
			continue
		}
		h := a.hostByIDPeek(leaf.Session.HostID)
		if h.ID != "" && (h.ConnState == client.ConnConnecting || h.ConnState == client.ConnReconnecting) {
			return
		}
	}
	a.splitPendingRestore = nil
	sMap := a.sessionsByH.Peek()
	pruned := pruneMissingSplitSessions(saved.Root, func(k client.SessionKey) bool {
		h := a.hostByIDPeek(k.HostID)
		if h.ID == "" {
			return false
		}
		if h.ConnState != client.ConnConnected {
			// Keep panes belonging to offline/disconnected/auth-failed hosts so they
			// stay visible with the retry UI rather than permanently losing the layout.
			return true
		}
		_, ok := findSessionInList(sMap[k.HostID], k.SessionID)
		return ok
	})
	if pruned == nil {
		return
	}
	if maxSeq := splitMaxSeq(pruned); maxSeq > a.splitSeq {
		a.splitSeq = maxSeq
	}
	pruned = ensureSplitNodeIDs(pruned, a.nextSplitID)
	keptLeaves := splitLeaves(pruned)
	if len(keptLeaves) == 0 {
		return
	}
	a.splitRestoring = true
	defer func() { a.splitRestoring = false }()

	a.closeAllSplitPanes()
	a.splitRatios = make(map[string]*myui.Signal[float32])

	var registerRatios func(*client.SplitNode)
	registerRatios = func(n *client.SplitNode) {
		if n == nil || !isSplitBranch(n) {
			return
		}
		a.splitRatioSignal(n.ID, n.Ratio)
		registerRatios(n.First)
		registerRatios(n.Second)
	}
	registerRatios(pruned)

	// Bind the first kept leaf to the primary App instance; create runtimes for secondary leaves.
	a.splitPrimaryID = keptLeaves[0].ID
	if keptLeaves[0].Session != nil && keptLeaves[0].Session.SessionID != "" {
		a.selectSessionWithoutHistory(*keptLeaves[0].Session, false)
	}
	for _, leaf := range keptLeaves[1:] {
		var key client.SessionKey
		if leaf.Session != nil {
			key = *leaf.Session
		}
		a.splitPanes[leaf.ID] = a.newSplitPaneRuntime(leaf.ID, key)
	}
	focusID := saved.FocusedID
	if splitFindLeaf(pruned, focusID) == nil {
		focusID = keptLeaves[0].ID
	}
	a.splitRoot.Set(pruned)
	a.splitFocusedID.Set(focusID)
}

func (a *App) desktopSplitWorkspace() {
	myui.Dynamic(func() {
		root := a.splitRoot.Get()
		leaves := splitLeaves(root)
		multi := len(leaves) > 1
		indexByID := make(map[string]int, len(leaves))
		for i, lf := range leaves {
			indexByID[lf.ID] = i + 1
		}
		a.renderSplitNode(root, multi, indexByID)
	})
}

func (a *App) renderSplitNode(node *client.SplitNode, multi bool, indexByID map[string]int) {
	if node == nil {
		return
	}
	if !isSplitBranch(node) {
		a.renderSplitLeaf(node.ID, multi, indexByID[node.ID])
		return
	}
	isRow := node.Axis == client.SplitRow
	ratioSig := a.splitRatioSignal(node.ID, node.Ratio)
	minW1, minH1 := splitMinSize(node.First)
	minW2, minH2 := splitMinSize(node.Second)
	dragging := myui.NewSignal(false)
	divHovered := myui.NewSignal(false)

	var container myui.Element
	if isRow {
		container = myui.Row().Style(
			s.Direction(s.Horizontal), s.Width(s.Fill), s.Height(s.Fill),
			s.MinWidth(0), s.MinHeight(0),
		)
	} else {
		container = myui.Column().Style(
			s.Direction(s.Vertical), s.Width(s.Fill), s.Height(s.Fill),
			s.MinWidth(0), s.MinHeight(0),
		)
	}
	boxSize := container.Size()

	clampedRatio := func() float32 {
		sz := boxSize.Get()
		var avail, m1, m2 float32
		if isRow {
			avail, m1, m2 = sz.Width, minW1, minW2
		} else {
			avail, m1, m2 = sz.Height, minH1, minH2
		}
		return clampSplitRatio(ratioSig.Get(), avail, m1, m2)
	}
	splitPercent := func() float64 {
		return math.Round(float64(clampedRatio()) * 100)
	}
	firstAxisSize := func() float32 {
		sz := boxSize.Get()
		var avail float32
		if isRow {
			avail = sz.Width
		} else {
			avail = sz.Height
		}
		if avail <= splitDividerSize {
			return 0
		}
		return (avail - splitDividerSize) * clampedRatio()
	}

	var dragStartPos, dragStartRatio float32
	container.Children(func() {
		// First child
		firstStyle := s.Dynamic(func() s.Attr {
			px := firstAxisSize()
			if px > 0 {
				if isRow {
					return s.Of(s.Width(px), s.NoShrink(true), s.Height(s.Fill), s.MinHeight(0))
				}
				return s.Of(s.Height(px), s.NoShrink(true), s.Width(s.Fill), s.MinWidth(0))
			}
			if isRow {
				return s.Of(s.Grow(ratioSig.Get()), s.MinWidth(0), s.Height(s.Fill), s.MinHeight(0))
			}
			return s.Of(s.Grow(ratioSig.Get()), s.MinHeight(0), s.Width(s.Fill), s.MinWidth(0))
		})
		myui.Column().Style(firstStyle).Children(func() {
			a.renderSplitNode(node.First, multi, indexByID)
		})

		// Interactive 6px drag divider
		var divEl myui.Element
		if isRow {
			divEl = myui.Row().Style(
				s.Width(splitDividerSize), s.Height(s.Fill), s.NoShrink(true),
				s.Align(s.Center), s.Justify(s.Center),
				s.Cursor(s.CursorResizeEW),
			)
		} else {
			divEl = myui.Row().Style(
				s.Height(splitDividerSize), s.Width(s.Fill), s.NoShrink(true),
				s.Align(s.Center), s.Justify(s.Center),
				s.Cursor(s.CursorResizeNS),
			)
		}
		divEl.Focusable().Role(myui.RoleSplitter).
			Label(func() string {
				if isRow {
					return splitResizeHorizLabel[a.lang.Get()]
				}
				return splitResizeVertLabel[a.lang.Get()]
			}).
			Range(0, 100, splitPercent).
			Step(splitKeyStepPercent).
			Value(func() string {
				return fmt.Sprintf("%.0f%%", splitPercent())
			}).
			OnHover(divHovered.Set).
			OnKey(func(k myui.KeyEvent) bool {
				if k.Mods != 0 {
					return false
				}
				b := container.LayoutBounds()
				var avail, m1, m2 float32
				if isRow {
					avail, m1, m2 = b.W, minW1, minW2
				} else {
					avail, m1, m2 = b.H, minH1, minH2
				}
				const step = float32(splitKeyStepPercent) / 100
				cur := clampSplitRatio(ratioSig.Peek(), avail, m1, m2)
				switch k.Key {
				case myui.KeyLeft:
					if !isRow {
						return false
					}
					ratioSig.Set(clampSplitRatio(cur-step, avail, m1, m2))
					a.persistSplitLayout()
					return true
				case myui.KeyRight:
					if !isRow {
						return false
					}
					ratioSig.Set(clampSplitRatio(cur+step, avail, m1, m2))
					a.persistSplitLayout()
					return true
				case myui.KeyUp:
					if isRow {
						return false
					}
					ratioSig.Set(clampSplitRatio(cur-step, avail, m1, m2))
					a.persistSplitLayout()
					return true
				case myui.KeyDown:
					if isRow {
						return false
					}
					ratioSig.Set(clampSplitRatio(cur+step, avail, m1, m2))
					a.persistSplitLayout()
					return true
				case myui.KeyHome:
					ratioSig.Set(clampSplitRatio(0, avail, m1, m2))
					a.persistSplitLayout()
					return true
				case myui.KeyEnd:
					ratioSig.Set(clampSplitRatio(1, avail, m1, m2))
					a.persistSplitLayout()
					return true
				case myui.KeyEnter, myui.KeySpace:
					ratioSig.Set(splitDefaultRatio)
					a.persistSplitLayout()
					return true
				}
				return false
			}).
			OnPointer(func(ev myui.PointerEvent) {
				b := container.LayoutBounds()
				var avail, pos, m1, m2 float32
				if isRow {
					avail, pos, m1, m2 = b.W, ev.Window.X, minW1, minW2
				} else {
					avail, pos, m1, m2 = b.H, ev.Window.Y, minH1, minH2
				}
				switch ev.Kind {
				case myui.PointerPress:
					if ev.Button != 0 {
						return
					}
					if ev.Clicks >= 2 {
						ratioSig.Set(splitDefaultRatio)
						a.persistSplitLayout()
						return
					}
					dragStartPos = pos
					dragStartRatio = clampSplitRatio(ratioSig.Peek(), avail, m1, m2)
					dragging.Set(true)
				case myui.PointerMove:
					if !dragging.Peek() {
						return
					}
					usable := avail - splitDividerSize
					if usable <= 0 {
						return
					}
					delta := (pos - dragStartPos) / usable
					ratioSig.Set(clampSplitRatio(dragStartRatio+delta, avail, m1, m2))
				case myui.PointerRelease, myui.PointerCancel:
					if dragging.Peek() {
						dragging.Set(false)
						a.persistSplitLayout()
					}
				}
			})
		divEl.Children(func() {
			myui.Box().Style(splitterHandleMotion(), s.Dynamic(func() s.Attr {
				bg := colHairlineFirm
				if dragging.Get() {
					bg = s.Palette.Accent
				} else if !divHovered.Get() {
					bg = colHairline
				}
				if isRow {
					h := float32(32)
					if dragging.Get() {
						h = 48
					} else if divHovered.Get() {
						h = 40
					}
					return s.Of(s.Width(2), s.Height(h), s.Radius(1), s.Background(bg))
				}
				w := float32(32)
				if dragging.Get() {
					w = 48
				} else if divHovered.Get() {
					w = 40
				}
				return s.Of(s.Height(2), s.Width(w), s.Radius(1), s.Background(bg))
			}))
		})

		// Second child fills remaining space
		myui.Column().Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			a.renderSplitNode(node.Second, multi, indexByID)
		})
	})
}

func (a *App) renderSplitLeaf(paneID string, multi bool, index int) {
	paneApp := a.splitPaneApp(paneID)
	rt := a.splitPanes[paneID]
	if !multi {
		card := myui.Column().Style(
			s.Position(s.Relative),
			s.Width(s.Fill), s.Height(s.Fill), s.Radius(rheaRadiusPane), s.Overflow(s.Clip),
			s.Background(colCanvasBg),
			s.BorderWidth(1), s.BorderColor(colHairline),
			s.Shadow(colPaneShadow),
		)
		a.attachSplitDropTarget(card, paneID, false)
		if a.splitCards != nil {
			a.splitCards[paneID] = card
			myui.OnCleanup(func() {
				if a.splitCards[paneID] == card {
					delete(a.splitCards, paneID)
				}
			})
		}
		card.Children(func() {
			a.renderSplitLeafBody(paneID, paneApp, rt)
			a.renderSplitDropOverlay(paneID)
		})
		return
	}

	isFocused := func() bool {
		return a.splitFocusedID.Get() == paneID
	}
	isDraggingSelf := myui.NewMemo(func() bool {
		if a.splitDrag == nil {
			return false
		}
		st := a.splitDrag.Get()
		return st.kind == splitDragPane && st.sourcePaneID == paneID
	})
	card := myui.Column().Style(
		s.Position(s.Relative),
		s.Width(s.Fill), s.Height(s.Fill), s.Radius(rheaRadiusPane), s.Overflow(s.Clip),
		s.Background(colCanvasBg),
		s.BorderWidth(1),
		s.Shadow(colPaneShadow),
		colorMotion(),
		s.Dynamic(func() s.Attr {
			if isFocused() {
				return s.BorderColor(colFocusBorder)
			}
			return s.BorderColor(colHairline)
		}),
		s.When(isDraggingSelf.Get, s.Opacity(0.62)),
	).TabStop(false).FocusRing(false).OnPointer(func(ev myui.PointerEvent) {
		if ev.Kind == myui.PointerPress && ev.Button == 0 {
			a.activateSplitPane(paneID)
			a.focusSplitPaneComposer(paneID, false)
		}
	})
	a.attachSplitDropTarget(card, paneID, true)
	if a.splitCards != nil {
		a.splitCards[paneID] = card
		myui.OnCleanup(func() {
			if a.splitCards[paneID] == card {
				delete(a.splitCards, paneID)
			}
		})
	}
	card.Children(func() {
		a.renderSplitPaneHeader(paneID, paneApp, index, isFocused, isDraggingSelf.Get)
		myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			a.renderSplitLeafBody(paneID, paneApp, rt)
		})
		a.renderSplitDropOverlay(paneID)
	})
	watchMounted := false
	myui.Watch(card.FocusWithin, func(within, _ bool) {
		if !watchMounted {
			watchMounted = true
			return
		}
		if within {
			a.activateSplitPane(paneID)
		}
	})
}

func (a *App) attachSplitDropTarget(card myui.Element, paneID string, allowPaneSwap bool) {
	card.OnDragOver(func(key client.SessionKey, over bool) {
		if !over {
			a.clearSplitDragTarget(paneID)
		}
	}).OnDragMove(func(key client.SessionKey, at myui.Point) {
		if !a.isDesktopLayoutPeek() || a.settingsOpen.Peek() || key.SessionID == "" || a.sessionDeletePendingPeek(key) {
			a.clearSplitDragTarget(paneID)
			return
		}
		if a.splitRoot != nil && splitLeafCount(a.splitRoot.Peek()) >= maxSplitPanes {
			a.clearSplitDragTarget(paneID)
			return
		}
		zone := splitDropZoneForPoint(card.LayoutBounds(), at)
		if zone == splitDropNone {
			a.clearSplitDragTarget(paneID)
			return
		}
		a.updateSidebarSplitDragTarget(key, paneID, zone)
	}).OnDrop(func(key client.SessionKey, at myui.Point) {
		zone := splitDropZoneForPoint(card.LayoutBounds(), at)
		a.clearSplitDrag()
		if zone != splitDropNone {
			a.openSessionInSplitAt(paneID, key, zone)
		}
	})
	if !allowPaneSwap {
		return
	}
	card.OnDragOver(func(p splitPaneDragPayload, over bool) {
		if !over {
			a.clearSplitDragTarget(paneID)
		}
	}).OnDragMove(func(p splitPaneDragPayload, at myui.Point) {
		if !a.isDesktopLayoutPeek() || a.settingsOpen.Peek() || p.paneID == "" || p.paneID == paneID {
			a.clearSplitDragTarget(paneID)
			return
		}
		zone := splitPaneDropZoneForPoint(card.LayoutBounds(), at)
		if zone == splitDropNone {
			a.clearSplitDragTarget(paneID)
			return
		}
		a.updatePaneSplitDragTarget(p.paneID, paneID, zone)
	}).OnDrop(func(p splitPaneDragPayload, at myui.Point) {
		zone := splitPaneDropZoneForPoint(card.LayoutBounds(), at)
		a.clearSplitDrag()
		if p.paneID == "" || p.paneID == paneID || zone == splitDropNone {
			return
		}
		if zone == splitDropSwap {
			a.swapSplitPanes(p.paneID, paneID)
			return
		}
		a.moveSplitPane(p.paneID, paneID, zone)
	})
}

func (a *App) renderSplitDropOverlay(paneID string) {
	if a.splitDrag == nil {
		return
	}
	isActiveTarget := myui.NewMemo(func() bool {
		st := a.splitDrag.Get()
		if st.kind == splitDragIdle {
			return false
		}
		if st.kind == splitDragPane && st.sourcePaneID == paneID {
			return false
		}
		return true
	})
	activeZone := myui.NewMemo(func() splitDropZone {
		st := a.splitDrag.Get()
		if st.kind == splitDragIdle || st.targetPaneID != paneID {
			return splitDropNone
		}
		return st.zone
	})
	myui.Show(isActiveTarget.Get, func() {
		myui.Box().Style(
			s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
		).Children(func() {
			myui.DynamicOn(activeZone.Get, func(zone splitDropZone) {
				if zone == splitDropNone {
					return
				}
				renderHighlight := func() {
					myui.Box().Style(
						s.Grow(1), s.Width(s.Fill), s.Height(s.Fill),
						s.MinWidth(0), s.MinHeight(0),
						s.Radius(rheaRadiusPopover),
						s.Background(colSplitDropWash),
						s.BorderWidth(1.5), s.BorderColor(colSplitDropBorder),
					)
				}
				spacer := func() {
					myui.Box().Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0))
				}
				switch zone {
				case splitDropLeft:
					myui.Row().Style(s.Direction(s.Horizontal), s.Width(s.Fill), s.Height(s.Fill), s.Padding(6)).Children(func() {
						renderHighlight()
						spacer()
					})
				case splitDropRight:
					myui.Row().Style(s.Direction(s.Horizontal), s.Width(s.Fill), s.Height(s.Fill), s.Padding(6)).Children(func() {
						spacer()
						renderHighlight()
					})
				case splitDropTop:
					myui.Column().Style(s.Direction(s.Vertical), s.Width(s.Fill), s.Height(s.Fill), s.Padding(6)).Children(func() {
						renderHighlight()
						spacer()
					})
				case splitDropBottom:
					myui.Column().Style(s.Direction(s.Vertical), s.Width(s.Fill), s.Height(s.Fill), s.Padding(6)).Children(func() {
						spacer()
						renderHighlight()
					})
				case splitDropSwap:
					myui.Column().Style(s.Direction(s.Vertical), s.Width(s.Fill), s.Height(s.Fill), s.Padding(6)).Children(renderHighlight)
				}
			})
		})
	})
}

func (a *App) renderSplitLeafBody(paneID string, paneApp *App, rt *splitPaneRuntime) {
	if paneID == a.splitPrimaryID || rt == nil {
		paneApp.transcriptPane(layoutDesktop)
		return
	}
	paneApp.watchConversationDraft()
	myui.Show(func() bool { return !rt.ready.Get() && !rt.failed.Get() }, func() {
		panelLoading([2]string{"正在加载对话…", "Loading conversation…"}[a.lang.Peek()])
	})
	myui.Show(rt.failed.Get, func() {
		myui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(24), s.Gap(10)).Children(func() {
			emptyMessage(icAlert, [2]string{"无法加载会话", "Couldn't load session"}[a.lang.Peek()], "")
			quietActionPill([2]string{"重试", "Retry"}[a.lang.Peek()], false, func() {
				rt.switchSession(rt.sessionKey)
			}).Disabled(rt.loading.Get)
		})
	})
	myui.Show(rt.ready.Get, func() {
		paneApp.transcriptPane(layoutDesktop)
		paneApp.paletteOverlay()
	})
}

func (a *App) renderSplitPaneHeader(paneID string, paneApp *App, index int, isFocused, isDraggingSelf func() bool) {
	canSplit := func() bool {
		return splitLeafCount(a.splitRoot.Get()) < maxSplitPanes
	}
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
		s.Width(s.Fill), s.Height(36), s.Padding(0, 10, 0, 6), s.Gap(6), s.NoShrink(true),
		s.Background(colCanvasBg),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
	).Children(func() {
		// Left: draggable header grip + "<index> · <title>" + active status pill
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
			s.Grow(1), s.MinWidth(0), s.Height(26), s.Padding(0, 6), s.Radius(rheaRadiusControl),
			s.BorderWidth(1),
			s.Cursor(s.CursorGrab),
			s.Hover(s.Background(colRowHover)),
			s.Dynamic(func() s.Attr {
				if isDraggingSelf() {
					return s.Of(s.Background(colSurfaceRaised), s.BorderColor(colHairlineFirm), s.Shadow(colMenuShadow), s.Cursor(s.CursorGrabbing))
				}
				return s.BorderColor(s.RGBA(0, 0, 0, 0))
			}),
		).DragFrom(func() any {
			if !a.isDesktopLayoutPeek() || !a.isSplitMultiPanePeek() {
				return nil
			}
			return splitPaneDragPayload{paneID: paneID}
		}).OnDragging(func(on bool) {
			if on {
				a.beginPaneSplitDrag(paneID)
			} else {
				a.endPaneSplitDrag(paneID)
			}
		}).OnClick(func() {
			a.activateSplitPane(paneID)
			a.focusSplitPaneComposer(paneID, false)
		}).Children(func() {
			glyph(icGripVertical, 12.5, colTextTertiary)
			myui.Text(func() string {
				cp := a.str()
				sess := paneApp.activeSess.Get()
				title := cp.NewSession
				if sess.ID != "" {
					title = displaySessionTitle(cp, sess.Title)
				}
				return fmt.Sprintf("%d · %s", index, title)
			}).Role(myui.RoleHeading).Level(2).Style(
				s.FontSize(12.5), s.MaxLines(1), s.MinWidth(0), s.Shrink(1),
				s.Dynamic(func() s.Attr {
					if isFocused() {
						return s.Of(s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
					}
					return s.Of(s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
				}),
			)

			myui.Dynamic(func() {
				sess := paneApp.activeSess.Get()
				lang := a.lang.Get()
				switch sess.State {
				case client.SessionRunning, client.SessionWaitingSubagents:
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4),
						s.Padding(2, 7), s.Radius(rheaRadiusKeycap), s.NoShrink(true),
						s.Background(colSpinner.Alpha(0.12)),
					).Children(func() {
						thinkingSpinnerSized(10.5)
						myui.Text(splitRunningBadge[lang]).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(colSpinner), s.NoWrap(true))
					})
				case client.SessionWaitingApproval:
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4),
						s.Padding(2, 7), s.Radius(rheaRadiusKeycap), s.NoShrink(true),
						s.Background(colWarnWash),
					).Children(func() {
						myui.Text(splitApprovalBadge[lang]).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(s.Palette.Warning), s.NoWrap(true))
					})
				case client.SessionError:
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4),
						s.Padding(2, 7), s.Radius(rheaRadiusKeycap), s.NoShrink(true),
						s.Background(colDangerWash),
					).Children(func() {
						myui.Text(splitErrorBadge[lang]).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(s.Palette.Danger), s.NoWrap(true))
					})
				}
			})
		})

		// Right: find, split right, split below, close buttons
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2), s.NoShrink(true)).Children(func() {
			canFind := func() bool { return len(paneApp.rows.Get()) > 0 }
			findOpen := func() bool { return paneApp.find.open.Get() }
			splitHeaderBtn(icSearch, func() string { return findTitleCopy[a.lang.Get()] }, canFind, func() {
				a.activateSplitPane(paneID)
				paneApp.openFindBar()
			}).Style(
				s.When(func() bool { return !canFind() }, s.Opacity(0.45), s.Cursor(s.CursorDefault)),
				s.When(findOpen, s.Background(colRowSelected)),
			)
			splitHeaderBtn(icSplitRight, func() string { return splitRightActionCopy[a.lang.Get()] }, canSplit, func() {
				a.focusSplitPane(paneID)
				a.splitFocusedPane(client.SplitRow)
			})
			splitHeaderBtn(icSplitDown, func() string { return splitBelowActionCopy[a.lang.Get()] }, canSplit, func() {
				a.focusSplitPane(paneID)
				a.splitFocusedPane(client.SplitCol)
			})
			splitHeaderBtn(icClose, func() string { return splitClosePaneCopy[a.lang.Get()] }, nil, func() {
				a.closeSplitPane(paneID)
			}).KeepFocus()
		})
	})
}

func splitHeaderBtn(ic *myui.SVG, label func() string, enabled func() bool, onClick func()) myui.Element {
	btn := myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
		s.Width(24), s.Height(24), s.Radius(rheaRadiusKeycap), s.NoShrink(true),
		s.Hover(s.Background(colRowHover)),
		s.Pressed(s.Background(colBarPressed)),
		s.Cursor(s.CursorPointer),
	).Focusable().Role(myui.RoleButton).Label(label).Tooltip(label).OnClick(onClick)
	if enabled != nil {
		btn.Disabled(func() bool { return !enabled() })
	}
	btn.Children(func() {
		glyph(ic, 13.5, colTextSecondary)
	})
	return btn
}
