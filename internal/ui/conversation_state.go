package ui

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
)

type lastSessionSync struct {
	pendingRestore     client.SessionKey
	lastSessionMu      sync.Mutex
	lastSavedSession   client.SessionKey
	lastSessionTarget  client.SessionKey
	lastSessionPending bool
	lastSessionWriting bool
	lastSessionDone    chan struct{}
}

func newLastSessionSync(initial client.SessionKey) lastSessionSync {
	return lastSessionSync{
		pendingRestore:   initial,
		lastSavedSession: initial,
	}
}

type sessionErrorMark struct {
	seq       int64
	updatedAt int64
	errMsg    string
}

func makeSessionErrorMark(sess client.Session) sessionErrorMark {
	if sess.ErrorSeq > 0 {
		return sessionErrorMark{seq: sess.ErrorSeq}
	}
	return sessionErrorMark{updatedAt: sess.UpdatedAt.UnixNano(), errMsg: sess.ErrorMessage}
}

func (a *App) isSessionVisible(key client.SessionKey) bool {
	if key.SessionID == "" || a.settingsOpen.Peek() || a.mobileSettings.Peek() {
		return false
	}
	if a.ctx != nil {
		switch classifyWidth(a.ctx.Size().Peek().Width) {
		case layoutMobile:
			return a.activeKey.Peek() == key && strings.HasPrefix(myui.Untrack(a.router.Path), "/session/")
		case layoutTablet:
			return a.focusedConversationPeek().activeKey.Peek() == key
		}
	}
	if a.activeKey.Peek() == key {
		return true
	}
	if a.lane == nil && a.ctx != nil && classifyWidth(a.ctx.Size().Peek().Width) == layoutDesktop {
		for _, rt := range a.splitPanes {
			if rt != nil && !rt.isClosed() && rt.app != nil && rt.app.activeKey.Peek() == key {
				return true
			}
		}
	}
	return false
}

func (a *App) acknowledgeSessionError(sess client.Session) bool {
	if sess.State != client.SessionError || sess.ID == "" {
		return false
	}
	key := sess.Key()
	if a.seenErrorSessions == nil {
		a.seenErrorSessions = make(map[client.SessionKey]sessionErrorMark)
	}
	mark := makeSessionErrorMark(sess)
	if prev, ok := a.seenErrorSessions[key]; ok && prev == mark {
		return false
	}
	a.seenErrorSessions[key] = mark
	a.markVisibleRead(key, sess.ErrorSeq)
	return true
}

func (a *App) normalizeVisibleSessionError(sess client.Session) client.Session {
	key := sess.Key()
	// A detail snapshot can lag the sidebar. Only session events retire acknowledgments.
	if sess.State != client.SessionError {
		return sess
	}
	if st := a.shellApp().organizations[key.HostID]; st != nil && sess.ErrorSeq > 0 && st.current.ReadThrough[key.SessionID] >= sess.ErrorSeq {
		sess.State = client.SessionIdle
		return sess
	}
	if a.seenErrorSessions != nil {
		if mark, ok := a.seenErrorSessions[key]; ok && mark == makeSessionErrorMark(sess) {
			sess.State = client.SessionIdle
		}
	}
	return sess
}

func (a *App) clearAcknowledgedErrorInList(key client.SessionKey) {
	if key.HostID == "" || key.SessionID == "" {
		return
	}
	curMap := a.sessionsByH.Peek()
	list := curMap[key.HostID]
	changed := false
	for i := range list {
		if list[i].ID == key.SessionID && list[i].State == client.SessionError {
			a.acknowledgeSessionError(list[i])
			if !changed {
				nextMap := make(map[string][]client.Session, len(curMap))
				for k, v := range curMap {
					nextMap[k] = v
				}
				cloned := slices.Clone(list)
				cloned[i].State = client.SessionIdle
				nextMap[key.HostID] = cloned
				a.updateSidebarSessionSignal(cloned, cloned[i], cloned[i].ParentSessionID)
				a.sidebarSessionsSyncGen++
				a.sessionsByH.Set(nextMap)
				changed = true
			}
			break
		}
	}
}

func (a *App) acknowledgeActiveSessionError() {
	key := a.activeKey.Peek()
	if !a.isSessionVisible(key) {
		return
	}
	if sess := a.activeSess.Peek(); sess.Key() == key && sess.State == client.SessionError {
		a.acknowledgeSessionError(sess)
		sess.State = client.SessionIdle
		a.setActiveSession(sess)
	}
	a.clearAcknowledgedErrorInList(key)
}

// selectSessionWithoutHistory loads a session for automatic startup/fallback transitions
// without pushing an unvisited pre-bootstrap draft onto sidebarBack.
func (a *App) selectSessionWithoutHistory(key client.SessionKey, pushMobile bool) {
	a.selectSessionWithoutHistoryWithCallback(key, pushMobile, nil)
}

func (a *App) selectSessionWithoutHistoryWithCallback(key client.SessionKey, pushMobile bool, onMounted func()) bool {
	prevStep := a.sidebarStepping
	prevAuto := a.autoSelecting
	a.sidebarStepping = true
	a.autoSelecting = true
	defer func() {
		a.sidebarStepping = prevStep
		a.autoSelecting = prevAuto
	}()
	return a.selectSessionWithCallback(key, pushMobile, onMounted)
}

func persistableSessionKey(sess client.Session) client.SessionKey {
	if sess.HostID == "" || sess.ID == "" {
		return client.SessionKey{}
	}
	if sess.SideParentSessionID != "" {
		return client.SessionKey{HostID: sess.HostID, SessionID: sess.SideParentSessionID}
	}
	return sess.Key()
}

func (a *App) beginDefaultDraft(host client.Host) bool {
	if host.ConnState != client.ConnConnected {
		return false
	}
	workspaces := a.workspacesByH.Peek()[host.ID]
	if len(workspaces) == 0 {
		return false
	}
	keepSettings := a.settingsOpen.Peek()
	settingsSection := a.settingsSection.Peek()
	prevSidebarStepping := a.sidebarStepping
	if keepSettings {
		a.sidebarStepping = true
	}
	a.createSession(host.ID, "", false)
	a.sidebarStepping = prevSidebarStepping
	if keepSettings {
		a.settingsSection.Set(settingsSection)
		a.settingsOpen.Set(true)
	}
	return true
}

// restoreOrBootstrapSession selects the last opened session when available, or falls back
// to the most recently updated top-level session. pushMobile stays false because mobile cold
// launch intentionally lands on the unified /hosts feed while activeKey stays primed for
// tablet/desktop layouts and window expansion.
func (a *App) restoreOrBootstrapSession() {
	hosts := a.hosts.Peek()
	if len(hosts) == 0 {
		return
	}
	sMap := a.sessionsByH.Peek()
	if !a.shellApp().appPrefs.Peek().RestoreLastSession {
		a.pendingRestore = client.SessionKey{}
	}
	if target := a.pendingRestore; target.HostID != "" && target.SessionID != "" {
		if _, ok := findSessionInList(sMap[target.HostID], target.SessionID); ok {
			a.pendingRestore = client.SessionKey{}
			if a.selectSessionWithoutHistoryWithCallback(target, false, func() {
				a.revealSessionInSidebar(target)
			}) {
				return
			}
		}
		h := a.hostByIDPeek(target.HostID)
		// Stop waiting if the saved host is already connected without this session, or if a
		// non-local (or non-startable) host no longer exists in the registered host list.
		if (h.ID != "" && h.ConnState == client.ConnConnected) ||
			(h.ID == "" && (target.HostID != "local" || a.startLocalEngine == nil)) {
			a.pendingRestore = client.SessionKey{}
		}
	}
	if first, ok := firstTopLevelSession(sMap[hosts[0].ID]); ok {
		a.selectSessionWithoutHistory(first.Key(), false)
		return
	}
	// If the primary host is still connecting, wait for its handshake instead of jumping
	// to a secondary host; otherwise fall back to the first host that has a session.
	if hosts[0].ConnState != client.ConnConnecting && hosts[0].ConnState != client.ConnReconnecting {
		for _, h := range hosts[1:] {
			if first, ok := firstTopLevelSession(sMap[h.ID]); ok {
				a.selectSessionWithoutHistory(first.Key(), false)
				return
			}
		}
	}
	if a.pendingRestore.SessionID == "" && a.beginDefaultDraft(hosts[0]) {
		return
	}
	a.activeHost.Set(hosts[0].ID)
	a.syncDefaultProviderForHost(hosts[0])
}

func (a *App) pickBootstrapSession(hostID string) (key client.SessionKey, restored bool, ok bool) {
	list := a.sessionsByH.Peek()[hostID]
	if target := a.pendingRestore; target.HostID == hostID && target.SessionID != "" {
		if _, found := findSessionInList(list, target.SessionID); found {
			a.pendingRestore = client.SessionKey{}
			return target, true, true
		}
		if h := a.hostByIDPeek(hostID); h.ID != "" && h.ConnState == client.ConnConnected {
			a.pendingRestore = client.SessionKey{}
		}
	}
	if first, found := firstTopLevelSession(list); found {
		return first.Key(), false, true
	}
	return client.SessionKey{}, false, false
}

func (a *App) userDraftModified(curKey client.SessionKey) bool {
	if len(a.compose.files.Peek()) != 0 || len(a.compose.chats.Peek()) != 0 || len(a.compose.quotes.Peek()) != 0 {
		return true
	}
	if curKey.SessionID == "" {
		return a.draft.Peek() != ""
	}
	return a.draft.Peek() != a.activeSess.Peek().Draft
}

// commitActiveSessionForInteraction cancels any pending async startup restore once the user
// interacts substantively with the currently displayed session (sending, queuing, approving,
// or cancelling) and persists that session as the last opened session.
func (a *App) commitActiveSessionForInteraction() {
	if a.lane != nil {
		return
	}
	a.pendingRestore = client.SessionKey{}
	if key := a.activeKey.Peek(); key.SessionID != "" {
		a.saveLastSession(persistableSessionKey(a.activeSess.Peek()))
		a.markVisibleSessionRead()
	}
}

func (a *App) saveLastSession(key client.SessionKey) {
	if a.lane != nil || a.setLastSession == nil {
		return
	}
	if key.HostID == "" || key.SessionID == "" {
		key = client.SessionKey{}
	}
	if a.ctx == nil {
		a.flushLastSession()
		a.lastSessionMu.Lock()
		if key == a.lastSavedSession {
			a.lastSessionMu.Unlock()
			return
		}
		a.lastSessionMu.Unlock()
		if err := a.setLastSession(key); err == nil {
			a.lastSessionMu.Lock()
			a.lastSavedSession = key
			a.lastSessionMu.Unlock()
		}
		return
	}
	a.lastSessionMu.Lock()
	if !a.lastSessionWriting && key == a.lastSavedSession {
		a.lastSessionMu.Unlock()
		return
	}
	a.lastSessionTarget = key
	a.lastSessionPending = true
	if a.lastSessionWriting {
		a.lastSessionMu.Unlock()
		return
	}
	a.lastSessionWriting = true
	done := make(chan struct{})
	a.lastSessionDone = done
	save := a.setLastSession
	a.lastSessionMu.Unlock()

	go func() {
		defer close(done)
		for {
			a.lastSessionMu.Lock()
			if a.lastSessionPending && a.lastSessionTarget == a.lastSavedSession {
				a.lastSessionPending = false
			}
			if !a.lastSessionPending {
				a.lastSessionWriting = false
				a.lastSessionDone = nil
				a.lastSessionMu.Unlock()
				return
			}
			next := a.lastSessionTarget
			a.lastSessionPending = false
			a.lastSessionMu.Unlock()

			if err := save(next); err == nil {
				a.lastSessionMu.Lock()
				a.lastSavedSession = next
				a.lastSessionMu.Unlock()
			}
		}
	}()
}

func (a *App) flushLastSession() {
	for {
		a.lastSessionMu.Lock()
		done := a.lastSessionDone
		a.lastSessionMu.Unlock()
		if done == nil {
			return
		}
		<-done
	}
}

func (a *App) lastSavedSessionSnapshot() client.SessionKey {
	a.lastSessionMu.Lock()
	defer a.lastSessionMu.Unlock()
	if a.lastSessionPending {
		return a.lastSessionTarget
	}
	return a.lastSavedSession
}

// selectSession loads a specific (hostID, sessionID) pair while preserving the previous draft.
// catchUpWithClient brings the view to what the client kept while nothing

type panelSnapshotter interface {
	PanelSnapshot(client.SessionKey) (client.Session, []client.Item, []client.DiffFile, error)
}

func (a *App) selectSession(key client.SessionKey, pushMobile bool) {
	a.selectSessionWithCallback(key, pushMobile, nil)
}

func (a *App) selectSessionWithCallback(key client.SessionKey, pushMobile bool, onMounted func()) bool {
	if a.lane != nil {
		return a.lane.shell.selectSessionWithCallback(key, pushMobile, onMounted)
	}
	prev := a.activeKey.Peek()
	if prev.SessionID != "" && prev != key {
		a.saveSessionDraft(prev, a.draft.Peek())
	}
	a.retainHomeDraft()

	a.selectGen++
	gen := a.selectGen
	sidebarStepping := a.sidebarStepping
	autoSelecting := a.autoSelecting
	restoringSettings := a.sidebarRestoringSettings
	if !autoSelecting {
		a.pendingRestore = client.SessionKey{}
	}

	mountedCached := false
	if a.ctx != nil {
		if snap, ok := a.client.(panelSnapshotter); ok {
			if cachedSess, cachedItems, cachedDiffs, err := snap.PanelSnapshot(key); err == nil && len(cachedItems) > 0 {
				a.mountSession(key, cachedSess, cachedItems, cachedDiffs, pushMobile)
				mountedCached = true
				if onMounted != nil {
					onMounted()
				}
			}
		}
	}

	mountedSync := false
	a.runAsync(func() func() {
		sess, items, diffs, err := a.client.SessionDetail(key)
		return func() {
			if gen != a.selectGen {
				return
			}
			a.selectDoneGen = gen
			if err != nil {
				a.setClientErr(err)
				return
			}
			if mountedCached && a.activeKey.Peek() == key {
				a.refreshMountedSession(key, sess, items, diffs)
				return
			}
			prevStep := a.sidebarStepping
			prevAuto := a.autoSelecting
			prevRestoring := a.sidebarRestoringSettings
			a.sidebarStepping = sidebarStepping
			a.autoSelecting = autoSelecting
			a.sidebarRestoringSettings = restoringSettings
			defer func() {
				a.sidebarStepping = prevStep
				a.autoSelecting = prevAuto
				a.sidebarRestoringSettings = prevRestoring
			}()
			a.mountSession(key, sess, items, diffs, pushMobile)
			mountedSync = true
			if onMounted != nil {
				onMounted()
			}
		}
	})
	return a.ctx != nil || mountedSync
}

func (a *App) refreshMountedSession(key client.SessionKey, sess client.Session, items []client.Item, diffs []client.DiffFile) {
	if !a.sidebarRestoringSettings && !a.settingsOpen.Peek() && !a.mobileSettings.Peek() {
		a.acknowledgeSessionError(sess)
		a.clearAcknowledgedErrorInList(key)
	}
	sess = a.normalizeVisibleSessionError(sess)
	a.setActiveSession(sess)
	a.activeSeq = a.client.SessionSeq(key)
	a.hasMoreItems.Set(a.client.SessionHasMore(key))
	a.reconcileRows(sess, items)
	a.setDiffEntries(diffs, true)
	a.markVisibleRead(key, a.activeSeq)
	if a.isSessionForegroundVisible(key) {
		a.markSessionRead(key, sess)
	}
}

func (a *App) setDiffEntries(diffs []client.DiffFile, preserveSelection bool) {
	diffEntries := make([]*diffEntry, len(diffs))
	for i, df := range diffs {
		diffEntries[i] = &diffEntry{file: df}
	}
	a.diffs.Set(diffEntries)
	if len(diffEntries) == 0 {
		a.selectedDif.Set("")
		return
	}
	if preserveSelection {
		if cur := a.selectedDif.Peek(); cur != "" {
			for _, de := range diffEntries {
				if de.file.Path == cur {
					return
				}
			}
		}
	}
	a.selectedDif.Set(diffEntries[0].file.Path)
}
func (a *App) mountSession(key client.SessionKey, sess client.Session, items []client.Item, diffs []client.DiffFile, pushMobile bool) {
	prev := a.activeKey.Peek()
	if prev != key || a.settingsOpen.Peek() {
		a.recordNavigation()
	}
	a.pendingSidebarScroll = client.SessionKey{}
	a.cancelSidebarScroll()
	a.bannerErr.Set("")
	keepSettings := a.autoSelecting && a.settingsOpen.Peek()
	if !keepSettings {
		a.settingsOpen.Set(false)
	}
	a.activeHost.Set(key.HostID)
	a.compose.switchDraft(prev, key)
	a.historyDraft = nil
	a.locationMenuOpen.Set(false)
	a.activeKey.Set(key)
	if a.lane != nil && a.lane.panel == nil && a.lane.splitPane != nil {
		a.lane.splitPane.bindMountedSession(key)
	} else {
		a.syncPrimarySplitLeaf(key)
	}
	if prev != key {
		a.locateGen++
		a.resetLoadingEarlier()
		a.resetFindBar()
		a.resetQuoteUI()
		a.replaceActivityGroups(nil)
		a.delegationGroups = nil
		a.clearRise()
		a.sessionMDOpts = nil
	}
	if !a.sidebarRestoringSettings && !keepSettings && !a.mobileSettings.Peek() {
		a.acknowledgeSessionError(sess)
		a.clearAcknowledgedErrorInList(key)
	}
	sess = a.normalizeVisibleSessionError(sess)
	a.setActiveSession(sess)
	if a.lane == nil {
		if !a.autoSelecting {
			a.pendingRestore = client.SessionKey{}
		}
		if a.pendingRestore.SessionID == "" {
			a.saveLastSession(persistableSessionKey(sess))
		}
	}
	a.draft.Set(sess.Draft)
	a.compose.bindGitHubRefsDraft(sess.Draft)
	a.compose.cancelRefillIfCleared(key, sess.Draft, len(a.compose.files.Peek()) > 0 || len(a.compose.chats.Peek()) > 0 || len(a.compose.quotes.Peek()) > 0)
	if notice := a.compose.takeRefillNotice(key); notice != "" {
		a.notifyToast(notice, "warning")
	}
	if sess.Provider != "" {
		a.provider.Set(string(sess.Provider))
	}
	if model := a.sessionModel(sess); model != "" {
		a.model.Set(model)
	} else {
		a.syncDefaultProviderForHost(a.chatTargetHostPeek())
	}
	if sess.PermissionMode != "" {
		a.permission.Set(string(sess.PermissionMode))
	} else {
		a.permission.Set(a.shellApp().appPrefs.Peek().DefaultPermission)
	}
	a.normalizePermissionFor(a.chatTargetHostPeek(), client.Provider(a.provider.Peek()), sess)
	if sess.ActiveTurnID == "" {
		a.applyPendingPermission(key, sess, true)
	}
	a.restoreReasoningEffort(sess)
	a.unseenSinceScroll.Set(0)
	a.activeSeq = a.client.SessionSeq(key)
	a.hasMoreItems.Set(a.client.SessionHasMore(key))

	rows := make([]*transcriptRow, len(items))
	byID := make(map[string]*transcriptRow, len(items))
	for i, it := range items {
		r := newTranscriptRow(it)
		if transcriptItemDone(sess, it) {
			r.done.Set(true)
		}
		a.applyRowExpandPrefs(r)
		rows[i] = r
		byID[r.id] = r
	}
	a.rowByID = byID
	a.setTranscriptRows(rows)

	a.setDiffEntries(diffs, false)

	target := fmt.Sprintf("/session/%s/%s", key.HostID, key.SessionID)
	currentPath := myui.Untrack(a.router.Path)
	if pushMobile {
		if currentPath != target {
			a.router.Push(target)
		}
	} else if currentPath == "/draft" || (strings.HasPrefix(currentPath, "/session/") && currentPath != target) {
		// Keep mobile router aligned with desktop/tablet selection so narrowing the window
		// never reverts to a stale session route.
		a.router.Replace(target)
	}
	a.markVisibleRead(key, a.activeSeq)
	if a.isSessionForegroundVisible(key) {
		a.markSessionRead(key, sess)
	}
}

func canForkSession(sess client.Session) bool {
	return sess.ID != "" && sess.HostID != "" && sess.ParentSessionID == "" && sess.SideParentSessionID == ""
}

func sessionIsStreaming(sess client.Session) bool {
	return sess.ActiveTurnID != "" || sess.State == client.SessionRunning
}

// sessionForkBlocked reports whether a session's state prevents cleanly forking it
// (active turn, running, awaiting approval, or waiting for subagents).
func sessionForkBlocked(sess client.Session) bool {
	return sidebarBusy(sess, 0) || sessionIsStreaming(sess)
}

func (a *App) sessionForking(key client.SessionKey) bool {
	if key.SessionID == "" {
		return false
	}
	shell := a.shellApp()
	if shell.forkingSignal == nil {
		return false
	}
	_, ok := shell.forkingSignal.Get()[key]
	return ok
}

func (a *App) sessionForkingPeek(key client.SessionKey) bool {
	if key.SessionID == "" {
		return false
	}
	shell := a.shellApp()
	if shell.forkingSignal == nil {
		return false
	}
	_, ok := shell.forkingSignal.Peek()[key]
	return ok
}

func (a *App) setSessionForking(key client.SessionKey, active bool) {
	shell := a.shellApp()
	if shell.forkingSessions == nil {
		shell.forkingSessions = make(map[client.SessionKey]struct{})
	}
	if active {
		shell.forkingSessions[key] = struct{}{}
	} else {
		delete(shell.forkingSessions, key)
	}
	if shell.forkingSignal != nil {
		snapshot := make(map[client.SessionKey]struct{}, len(shell.forkingSessions))
		for k := range shell.forkingSessions {
			snapshot[k] = struct{}{}
		}
		shell.forkingSignal.Set(snapshot)
	}
}

func (a *App) forkBlocked(sess client.Session) bool {
	shell := a.shellApp()
	key := sess.Key()
	stopping := shell.stoppingSignal != nil && shell.sessionStopping(key)
	return sessionForkBlocked(sess) || stopping || shell.sessionForking(key)
}

func (a *App) forkBlockedPeek(sess client.Session) bool {
	shell := a.shellApp()
	key := sess.Key()
	return sessionForkBlocked(sess) || shell.sessionStoppingPeek(key) || shell.sessionForkingPeek(key)
}

func (a *App) sessionRegeneratingTitlePeek(key client.SessionKey) bool {
	if key.SessionID == "" {
		return false
	}
	shell := a.shellApp()
	if shell.regeneratingTitleSignal == nil {
		return false
	}
	_, ok := shell.regeneratingTitleSignal.Peek()[key]
	return ok
}

func (a *App) setSessionRegeneratingTitle(key client.SessionKey, active bool) {
	shell := a.shellApp()
	if shell.regeneratingTitleSessions == nil {
		shell.regeneratingTitleSessions = make(map[client.SessionKey]struct{})
	}
	if active {
		shell.regeneratingTitleSessions[key] = struct{}{}
	} else {
		delete(shell.regeneratingTitleSessions, key)
	}
	if shell.regeneratingTitleSignal != nil {
		snapshot := make(map[client.SessionKey]struct{}, len(shell.regeneratingTitleSessions))
		for k := range shell.regeneratingTitleSessions {
			snapshot[k] = struct{}{}
		}
		shell.regeneratingTitleSignal.Set(snapshot)
	}
}

func (a *App) canRegenerateSessionTitle(sess client.Session) bool {
	if sess.ID == "" || sess.HostID == "" || sess.ParentSessionID != "" {
		return false
	}
	if _, ok := a.client.(client.SessionTitleRegenerator); !ok {
		return false
	}
	host := a.shellApp().hostByIDPeek(sess.HostID)
	return slices.Contains(host.Features, protocol.FeatureSessionRegenerateTitle)
}

func (a *App) regenerateTitleBlockedPeek(sess client.Session, busy bool) bool {
	shell := a.shellApp()
	key := sess.Key()
	if !sess.HasMessages || busy || sessionForkBlocked(sess) {
		return true
	}
	if shell.sessionRegeneratingTitlePeek(key) || shell.sessionStoppingPeek(key) {
		return true
	}
	if shell.deletingSignal != nil {
		if _, deleting := shell.deletingSignal.Peek()[key]; deleting {
			return true
		}
	}
	host := shell.hostByIDPeek(sess.HostID)
	return host.ID == "" || host.ConnState != client.ConnConnected
}

func (a *App) modelDisplayNamePeek(hostID string, prov client.Provider, modelID string) string {
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return ""
	}
	cap := a.shellApp().hostByIDPeek(hostID).Capability(prov)
	for _, m := range cap.ModelCatalog {
		if m.ID == modelID {
			if name := strings.TrimSpace(m.DisplayName); name != "" {
				return name
			}
			return modelID
		}
	}
	return modelID
}

func (a *App) regenerateSessionTitle(sess client.Session) {
	if !a.canRegenerateSessionTitle(sess) {
		return
	}
	key := sess.Key()
	if a.regenerateTitleBlockedPeek(sess, false) {
		return
	}
	regen, ok := a.client.(client.SessionTitleRegenerator)
	if !ok {
		return
	}
	shell := a.shellApp()
	lang := a.lang.Peek()
	_, configuredModel := shell.agentsForHostPeek(sess.HostID).TitleModelChoice()
	a.setSessionRegeneratingTitle(key, true)
	shell.notifyToast(sideRegenTitleRunning[lang], "info")
	a.runAsync(func() func() {
		res, err := regen.RegenerateSessionTitle(context.Background(), key)
		return func() {
			a.setSessionRegeneratingTitle(key, false)
			curLang := a.lang.Peek()
			if err != nil {
				shell.notifyToast(formatClientErr(stringsFor(curLang), err), "error")
				return
			}
			if !res.Updated {
				// Session was deleted or manually renamed during generation.
				if _, exists := shell.findSessionPeek(key); exists {
					shell.notifyToast(sideRegenTitleKeptManual[curLang], "info")
				}
				return
			}
			if res.UsedFallback {
				modelLabel := shell.modelDisplayNamePeek(sess.HostID, sess.Provider, res.Model)
				if configuredModel != "" {
					if modelLabel != "" {
						shell.notifyToast(fmt.Sprintf(sideRegenTitleConfiguredFallback[curLang], modelLabel), "info")
					} else {
						shell.notifyToast(sideRegenTitleConfiguredFallbackNoModel[curLang], "info")
					}
					return
				}
				if modelLabel != "" {
					shell.notifyToast(fmt.Sprintf(sideRegenTitleFallbackWithModel[curLang], modelLabel), "info")
					return
				}
				shell.notifyToast(sideRegenTitleFallback[curLang], "info")
				return
			}
			shell.notifyToast(sideRegenTitleDone[curLang], "success")
		}
	})
}

func (a *App) findSessionPeek(key client.SessionKey) (client.Session, bool) {
	for _, s := range a.sessionsByH.Peek()[key.HostID] {
		if s.ID == key.SessionID {
			return s, true
		}
	}
	return client.Session{}, false
}

// forkSession creates a new session forked from a top-level session's completed messages,
// refreshes the catalog, and reveals/opens the newly forked session.
func (a *App) forkSession(sess client.Session, pushMobile bool) {
	if !canForkSession(sess) {
		return
	}
	key := sess.Key()
	if a.sessionForkingPeek(key) {
		return
	}
	shell := a.shellApp()
	if sessionForkBlocked(sess) || shell.sessionStoppingPeek(key) {
		a.notifyToast(sideForkStreamingHint[a.lang.Peek()], "warning")
		return
	}
	manager, ok := a.client.(client.SessionLocationManager)
	if !ok {
		a.notifyToast(sideForkUnavailable[a.lang.Peek()], "error")
		return
	}
	loc := client.SessionLocation{
		ForkFrom:  sess.ID,
		NoProject: sess.WorkspaceID == "",
	}
	if sess.WorkspaceID != "" && sess.CWD != "" {
		loc.WorktreePath = sess.CWD
	}
	a.setSessionForking(key, true)
	a.runAsync(func() func() {
		created, err := manager.CreateSessionAt(context.Background(), sess.HostID, sess.WorkspaceID, sess.Provider, sess.Model, loc)
		return func() {
			a.setSessionForking(key, false)
			if err != nil {
				a.setClientErr(err)
				return
			}
			shell.refreshDirectory()
			if a.lane != nil && a.lane.splitPane != nil {
				a.lane.splitPane.switchSession(created.Key())
				shell.revealSessionInSidebar(created.Key())
				return
			}
			shell.openAndRevealSession(created.Key(), pushMobile)
		}
	})
}

// createSession enters the new-session draft targeted at (hostID, workspaceID) without
// persisting an empty session to SQLite until the user actually sends a message. A given
// workspace targets that project; without one the host's kept draft returns to its own
// target, else the last-used or first project opens, or the picker when there is none.
func (a *App) createSession(hostID, workspaceID string, pushMobile bool) {
	if hostID == "" {
		hostID = a.chatTargetHostPeek().ID
	}
	if hostID == "" {
		a.openProjectPicker("", true, pushMobile)
		return
	}
	host := a.hostByIDPeek(hostID)
	if host.ID == "" {
		a.setClientErr(client.ErrHostNotFound)
		return
	}
	workspaces := a.workspacesByH.Peek()[hostID]
	has := func(id string) bool {
		return slices.ContainsFunc(workspaces, func(ws client.Workspace) bool { return ws.ID == id })
	}
	// The kept draft returns to where it is now, so the open page's latest target counts first.
	a.retainHomeDraft()
	d := a.homeDrafts[hostID]
	noProject := d != nil && d.workspace == ""
	if workspaceID == "" && len(workspaces) == 0 && !noProject {
		a.openProjectPicker(hostID, true, pushMobile)
		return
	}
	// The kept draft comes back where it was when the entry names its project or none.
	if d != nil && (workspaceID == "" || d.workspace == workspaceID) && (noProject || has(d.workspace)) {
		a.enterDraft(host, d.workspace, pushMobile)
		a.draftLocation.Set(d.location)
		return
	}
	if workspaceID == "" {
		workspaceID = workspaces[0].ID
		if cur := a.draftWorkspaceID.Peek(); hostID == a.activeHost.Peek() && cur != "" && has(cur) {
			workspaceID = cur
		}
	}
	a.enterDraft(host, workspaceID, pushMobile)
}

func (a *App) draftWithoutProject(hostID string, pushMobile bool) {
	host := a.hostByIDPeek(hostID)
	if host.ID == "" {
		a.setClientErr(client.ErrHostNotFound)
		return
	}
	a.enterDraft(host, "", pushMobile)
}

// enterDraft opens the host's new-session draft at workspaceID ("" = no project) with what
// the host kept unsent there.
func (a *App) enterDraft(host client.Host, workspaceID string, pushMobile bool) {
	a.beginDraft(host, workspaceID, pushMobile)
	if d := a.homeDrafts[host.ID]; d != nil {
		a.showHomeDraft(d)
	}
}

// beginDraft opens an empty new-session draft targeted at (host, workspaceID) without
// restoring what the host kept, for entries that supply their own content.
func (a *App) beginDraft(host client.Host, workspaceID string, pushMobile bool) {
	if a.activeKey.Peek().SessionID != "" || a.settingsOpen.Peek() || a.draft.Peek() != "" || len(a.compose.files.Peek()) > 0 {
		a.recordNavigation()
	}
	if prev := a.activeKey.Peek(); prev.SessionID != "" {
		a.saveSessionDraft(prev, a.draft.Peek())
	}
	a.retainHomeDraft()
	a.pendingRestore = client.SessionKey{}
	a.bannerErr.Set("")
	a.settingsOpen.Set(false)
	a.activeHost.Set(host.ID)
	a.draftWorkspaceID.Set(workspaceID)
	a.draftLocation.Set(a.defaultLocationForWorkspace(host.ID, workspaceID))
	a.clearActiveSession()
	a.permission.Set(a.shellApp().appPrefs.Peek().DefaultPermission)
	a.syncDefaultProviderForHost(host)
	if pushMobile && a.router.Path() != "/draft" {
		a.router.Push("/draft")
	}
	if workspaceID == "" {
		a.paletteOpen.Set(false)
	} else if !a.sidebarStepping && a.composerEl != nil && a.composerEl.Valid() {
		if a.lane == nil || a.lane.splitPane == nil || (a.shellApp().splitFocusedID != nil && a.shellApp().splitFocusedID.Peek() == a.lane.splitPane.paneID) {
			a.composerEl.Focus()
		}
	}
}

// sessionDeletion is one session-tree deletion in flight: its root, the directory
// snapshot it was planned from, and every session it covers.
type sessionDeletion struct {
	root     client.SessionKey
	sessions []client.Session
	tree     map[client.SessionKey]struct{}
}

// beginSessionDeletion marks a session tree as deleting, so its rows wait and its
// events are held, and reports false when it already is. extra names sessions the
// directory cannot list, such as side chats that were never opened.
func (a *App) beginSessionDeletion(key client.SessionKey, extra []client.Session) (*sessionDeletion, bool) {
	if key.HostID == "" || key.SessionID == "" {
		return nil, false
	}
	sessions := slices.Clone(a.sessionsByH.Peek()[key.HostID])
	d := &sessionDeletion{root: key, sessions: sessions, tree: sessionDeletionTree(key, sessions)}
	for _, sess := range extra {
		if sess.HostID == key.HostID {
			d.tree[sess.Key()] = struct{}{}
		}
	}
	a.deleteMu.Lock()
	if _, exists := a.deletingSessions[key]; exists {
		a.deleteMu.Unlock()
		return nil, false
	}
	for deleted := range d.tree {
		a.deletingSessions[deleted] = struct{}{}
	}
	a.deletingRoots[key] = struct{}{}
	a.deleteMu.Unlock()
	a.updateDeletingSignal()
	return d, true
}

// endSessionDeletion unmarks a deletion that did not happen.
func (a *App) endSessionDeletion(d *sessionDeletion) {
	a.deleteMu.Lock()
	for deleted := range d.tree {
		delete(a.deletingSessions, deleted)
	}
	delete(a.deletingRoots, d.root)
	a.deleteMu.Unlock()
	a.updateDeletingSignal()
}

// deleteRPCAttempts bounds how long a deletion keeps retrying a tree the Engine
// still reports as busy: a cancelled turn takes a moment to settle, and a wedged
// provider is force-cancelled by the Engine within 8 seconds.
var deleteRPCAttempts = stopTimeout

// performSessionDeletion deletes the tree on the Engine, retrying while the Engine
// reports a turn still in flight, and finishes on the UI thread. The worktrees go
// as worktree says, and the result is reported to done. held queues, cleared while
// the work was stopped, go back if the Engine did not delete the tree.
func (a *App) performSessionDeletion(d *sessionDeletion, worktreePath string, worktree protocol.WorktreeDisposition, held map[client.SessionKey][]queuedMessage, done func(protocol.SessionDeleteResult)) {
	a.runAsync(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), deleteRPCAttempts+15*time.Second)
		defer cancel()
		deadline := time.Now().Add(deleteRPCAttempts)
		var result protocol.SessionDeleteResult
		var err error
		for {
			result, err = a.deleteTreeRPC(ctx, d.root, worktreePath, worktree)
			if err == nil || !errors.Is(err, client.ErrSessionBusy) || !time.Now().Before(deadline) {
				break
			}
			select {
			case <-ctx.Done():
			case <-time.After(400 * time.Millisecond):
			}
		}
		return func() {
			a.endSessionDeletion(d)
			// The tree stayed closed to new sends from the confirmation to here; over,
			// one way or the other, it opens again.
			a.setStopping(slices.Collect(maps.Keys(d.tree)), false)
			if errors.Is(err, client.ErrWorktreeOutcomeUnreported) {
				// The Engine confirmed the deletion; only the chosen worktree's fate is
				// unknown. The session is gone either way, and nothing of it is put back.
				a.finishDeleteSession(d.root, d.sessions, d.tree)
				a.notifyToast(fmt.Sprintf(invWorktreeOutcomeUnknown[a.lang.Peek()], worktreeName(worktreePath)), "error")
				if done != nil {
					done(result)
				}
				return
			}
			if err != nil {
				for key, q := range held {
					a.compose.setQueue(key, q)
				}
				if errors.Is(err, client.ErrSessionBusy) {
					// The stop did not take; say so rather than ask to stop what was already being stopped.
					a.notifyToast(stopFailureText(errStopTimedOut, sessionDelete, a.lang.Peek()), "error")
					return
				}
				if errors.Is(err, client.ErrSessionTreeChanged) || errors.Is(err, client.ErrWorktreeNotInTree) {
					// Nothing was deleted; what the user confirmed no longer holds.
					a.notifyToast(stopFailureText(err, sessionDelete, a.lang.Peek()), "error")
					return
				}
				a.setClientErr(err)
				return
			}
			a.finishDeleteSession(d.root, d.sessions, d.tree)
			if done != nil {
				done(result)
			}
		}
	})
}

// deleteTreeRPC deletes the tree through the Engine. A chosen worktree disposition
// takes the call that carries it; without a client that can, it is an error rather
// than a plain delete, which would leave the worktree to the cleanup settings. The
// plain delete is for when that is exactly what was asked.
func (a *App) deleteTreeRPC(ctx context.Context, key client.SessionKey, worktreePath string, worktree protocol.WorktreeDisposition) (protocol.SessionDeleteResult, error) {
	if worktree != protocol.WorktreeBySettings {
		c, ok := a.client.(client.SessionTreeDeleter)
		if !ok {
			return protocol.SessionDeleteResult{}, client.ErrWorktreeChoiceUnsupported
		}
		result, err := c.DeleteSessionTree(ctx, key, worktreePath, worktree)
		if err == nil && worktreePath != "" && result.Worktree == nil {
			// The deletion stands; the chosen worktree's fate is not known.
			return result, client.ErrWorktreeOutcomeUnreported
		}
		return result, err
	}
	return protocol.SessionDeleteResult{}, a.client.DeleteSession(ctx, key)
}

func sessionDeletionTree(key client.SessionKey, sessions []client.Session) map[client.SessionKey]struct{} {
	deleted := map[client.SessionKey]struct{}{key: {}}
	for _, sess := range sessions {
		if sess.ParentSessionID == key.SessionID || sess.SideParentSessionID == key.SessionID {
			deleted[sess.Key()] = struct{}{}
		}
	}
	return deleted
}

func (a *App) finishDeleteSession(key client.SessionKey, sessions []client.Session, deletedTree map[client.SessionKey]struct{}) {
	a.clearSessionRename(key)
	delete(a.seenErrorSessions, key)
	a.compose.purgeSession(key)
	a.deletePictures(key)
	a.closePanelSession(key)
	a.pruneSessionFromPanels(key)
	a.pruneDeletedSplitSessions(deletedTree)
	for _, ss := range sessions {
		if ss.ParentSessionID == key.SessionID || ss.SideParentSessionID == key.SessionID {
			a.compose.purgeSession(ss.Key())
			a.deletePictures(ss.Key())
			a.closePanelSession(ss.Key())
			a.pruneSessionFromPanels(ss.Key())
		}
	}
	if _, ok := a.client.(organizationClient); !ok {
		a.removeSidebarPlacement(key)
	}
	a.clearSessionReadState(key)
	a.bannerErr.Set("")
	a.refreshDirectory()
	if _, ok := deletedTree[a.pendingRestore]; ok {
		a.pendingRestore = client.SessionKey{}
	}
	curKey := a.activeKey.Peek()
	curSess := a.activeSess.Peek()
	deletedActiveOrParent := sessionBelongsToDeletionRoot(curKey, curSess, key)
	if deletedActiveOrParent {
		a.compose.chats.Set(nil)
		a.compose.clearGitHubRefs()
		a.compose.clearQuotes()
		a.compose.setFiles(nil, nil)
		if first, ok := firstTopLevelSession(a.sessionsByH.Peek()[key.HostID]); ok {
			if a.pendingRestore.SessionID != "" {
				a.selectSessionWithoutHistory(first.Key(), false)
			} else {
				a.selectSession(first.Key(), false)
			}
		} else {
			a.clearActiveSession()
			if a.pendingRestore.SessionID == "" {
				a.saveLastSession(client.SessionKey{})
			}
			if wss := a.workspacesByH.Peek()[key.HostID]; len(wss) > 0 {
				a.draftWorkspaceID.Set(wss[0].ID)
			}
			a.normalizePermissionFor(a.hostByIDPeek(key.HostID), client.Provider(a.provider.Peek()), client.Session{})
			if d := a.homeDrafts[key.HostID]; d != nil {
				a.restoreHomeDraft(d)
			}
		}
	} else if _, deletedSaved := deletedTree[a.lastSavedSessionSnapshot()]; deletedSaved && a.pendingRestore.SessionID == "" {
		if curKey.SessionID != "" {
			a.saveLastSession(persistableSessionKey(curSess))
		} else {
			a.saveLastSession(client.SessionKey{})
		}
	}
}

func (a *App) clearActiveSession() {
	a.selectGen++
	a.locationMenuOpen.Set(false)
	a.historyDraft = nil
	a.compose.switchDraft(a.activeKey.Peek(), client.SessionKey{})
	a.activeKey.Set(client.SessionKey{})
	if a.lane != nil && a.lane.panel == nil && a.lane.splitPane != nil {
		a.lane.splitPane.bindMountedSession(client.SessionKey{})
	} else {
		a.syncPrimarySplitLeaf(client.SessionKey{})
	}
	a.resetLoadingEarlier()
	a.resetFindBar()
	a.resetQuoteUI()
	a.activeSess.Set(client.Session{})
	a.sessionMDOpts = nil
	a.activeSeq = 0
	a.draft.Set("")
	a.compose.bindGitHubRefsDraft("")
	a.rowByID = make(map[string]*transcriptRow)
	a.setTranscriptRows(nil)
	a.hasMoreItems.Set(false)
	a.diffs.Set(nil)
	a.selectedDif.Set("")
	a.unseenSinceScroll.Set(0)
	a.clearRise()
	if a.router != nil && strings.HasPrefix(a.router.Path(), "/session/") {
		a.router.Replace("/hosts")
	}
}

func (a *App) sessionModel(sess client.Session) string {
	if sess.Model != "" {
		return sess.Model
	}
	return a.hostByIDPeek(sess.HostID).Capability(sess.Provider).ModelCatalog.DefaultID()
}

func (a *App) setActiveSession(sess client.Session) {
	prev := a.activeSess.Peek()
	// Follow remote changes only while the composer still follows the old selection.
	if prev.Key() == sess.Key() && prev.Provider == sess.Provider && prev.Model != sess.Model && a.provider.Peek() == string(prev.Provider) && (a.model.Peek() == a.sessionModel(prev) || a.model.Peek() == "") {
		a.model.Set(a.sessionModel(sess))
	}
	newTurnOrSession := sess.ActiveTurnID != "" && (sess.ActiveTurnID != prev.ActiveTurnID || sess.Key() != prev.Key())
	if newTurnOrSession {
		// The local monotonic clock also works for an Engine on a different host.
		now := time.Now()
		a.turnObservedAt.Set(now)
		if a.lastTurnActivityAt != nil {
			a.lastTurnActivityAt.Set(now)
		}
	}
	if prev.Key() != sess.Key() {
		a.clearFoldTail()
	}
	if prev.Key() == sess.Key() && prev.ActiveTurnID != "" && a.ctx != nil {
		autoCollapse := a.shellApp().appPrefs.Peek().AutoCollapseSteps
		for _, g := range a.activityGroups {
			if g != nil && g.header != nil && g.header.turnID == prev.ActiveTurnID && g.open(prev, autoCollapse) && !g.open(sess, autoCollapse) {
				a.collapseActivityGroup(g, a.ctx, false)
			}
		}
	}
	if a.githubCache != nil && len(sess.GitHub) > 0 && (prev.Key() != sess.Key() || !slices.Equal(prev.GitHub, sess.GitHub)) {
		st := a.panelSessionFor((panelTarget{host: sess.HostID, parent: sess.ID}).scopeKey())
		states := maps.Clone(st.githubStates.Peek())
		engine := a.hostByIDPeek(sess.HostID).EngineID
		for _, u := range sess.GitHub {
			if states[u] == "" {
				if cached := a.githubCache.Lookup(engine, sess.Key(), u); cached != "" {
					states[u] = cached
				}
			}
		}
		if !maps.Equal(states, st.githubStates.Peek()) {
			st.githubStates.Set(states)
		}
	}
	a.activeSess.Set(sess)
	switch {
	case sess.State != client.SessionRunning || sess.ActiveTurnID == "":
		a.clearModelSilence()
	case newTurnOrSession || prev.State != client.SessionRunning:
		a.noteTurnActivity()
	}
	if prev.Key() == sess.Key() && prev.ActiveTurnID != "" && sess.ActiveTurnID == "" {
		a.applyPendingPermission(sess.Key(), sess, true)
	}
}

// reconcileRows brings the view's rows to the client's items in place, so

func (a *App) subscribePanelEvents(fn func(client.Event)) func() {
	a.panelListenerSeq++
	id := a.panelListenerSeq
	if a.panelListeners == nil {
		a.panelListeners = make(map[uint64]func(client.Event))
	}
	a.panelListeners[id] = fn
	return func() {
		delete(a.panelListeners, id)
	}
}

func (a *App) applyEvent(ev client.Event) {
	for _, fn := range a.panelListeners {
		fn(ev)
	}
	switch ev.Kind {
	case client.EventCredentialsChanged:
		if ev.HostID == a.sharingLoadedHost {
			a.refreshPairedDevices(ev.HostID)
		}
		return
	case client.EventOrganizationChanged:
		a.syncOrganization(a.hostByIDPeek(ev.HostID))
		if ev.SessionID != "" {
			for _, s := range a.sessionsByH.Peek()[ev.HostID] {
				if s.ID == ev.SessionID && s.State == client.SessionError && s.ErrorSeq > 0 && s.ErrorSeq <= ev.Seq {
					a.clearAcknowledgedErrorInList(s.Key())
					break
				}
			}
			return
		}
		a.refreshDirectory()
		return
	case client.EventHostChanged:
		a.refreshDirectory()
		a.restoreSplitLayoutIfReady()
		a.githubCache.Reconcile(a.hostByIDPeek(ev.HostID), a.sessionsByH.Peek()[ev.HostID], a.githubCacheError)
		a.syncOrganization(a.hostByIDPeek(ev.HostID))
		curKey := a.activeKey.Peek()
		// A workspace refresh can arrive after the picker has opened an empty draft.
		// Only skip bootstrap when the user has explicitly chosen a draft target (which clears
		// pendingRestore), not when deleting a temporary fallback populated draftWorkspaceID.
		if curKey.SessionID == "" && a.pendingRestore.SessionID == "" && (a.draftWorkspaceID.Peek() != "" || a.draftLocation.Peek().NoProject) {
			if ev.Host != nil && ev.HostID == a.activeHost.Peek() {
				a.syncDefaultProviderForHost(*ev.Host)
			}
			return
		}
		liveIDs := make(map[string]bool, len(a.sessionsByH.Peek()[ev.HostID]))
		for _, s := range a.sessionsByH.Peek()[ev.HostID] {
			liveIDs[s.ID] = true
		}
		for key := range a.deletionSnapshot() {
			if key.HostID == ev.HostID {
				liveIDs[key.SessionID] = true
			}
		}
		a.pruneDeletedPanelSessions(ev.HostID, liveIDs)
		keepIDs := make(map[string]bool, len(liveIDs))
		for id := range liveIDs {
			keepIDs[id] = true
		}
		sc, hasSideClient := a.client.(sideClient)
		for scope, st := range a.panelSessions {
			if !strings.HasPrefix(scope, "sess|"+ev.HostID+"|") && !strings.HasPrefix(scope, "draft|"+ev.HostID+"|") {
				continue
			}
			for _, ss := range st.sideChats.Peek() {
				keepIDs[ss.ID] = true
			}
			for _, tab := range st.tabs.Peek() {
				if tab.kind == tabSideChat && tab.sessionID != "" {
					if !hasSideClient {
						keepIDs[tab.sessionID] = true
					} else if _, _, _, err := sc.PanelSnapshot(client.SessionKey{HostID: ev.HostID, SessionID: tab.sessionID}); err == nil {
						keepIDs[tab.sessionID] = true
					}
				}
			}
		}
		if curKey.SessionID != "" && curKey.HostID == ev.HostID {
			stillExists := liveIDs[curKey.SessionID]
			if !stillExists && a.activeSessionInDeletionTree(curKey, a.activeSess.Peek()) {
				stillExists = true
				keepIDs[curKey.SessionID] = true
			}
			if !stillExists && a.activeSess.Peek().SideParentSessionID != "" {
				if hasSideClient {
					if _, _, _, err := sc.PanelSnapshot(curKey); err == nil {
						stillExists = true
						keepIDs[curKey.SessionID] = true
					}
				}
			}
			a.compose.pruneSessions(ev.HostID, keepIDs)
			if !stillExists {
				a.compose.chats.Set(nil)
				a.compose.clearGitHubRefs()
				a.compose.clearQuotes()
				a.compose.setFiles(nil, nil)
				a.activeKey.Set(client.SessionKey{})
				a.resetLoadingEarlier()
				a.resetFindBar()
				a.resetQuoteUI()
				a.activeSess.Set(client.Session{})
				a.setTranscriptRows(nil)
				a.rowByID = make(map[string]*transcriptRow)
				a.diffs.Set(nil)
				a.clearRise()
				curKey = client.SessionKey{}
			}
		}
		if target := a.pendingRestore; target.SessionID != "" && target.HostID == ev.HostID {
			if a.userDraftModified(curKey) {
				a.pendingRestore = client.SessionKey{}
				if curKey.SessionID != "" {
					a.saveLastSession(persistableSessionKey(a.activeSess.Peek()))
				}
			} else {
				if _, ok := findSessionInList(a.sessionsByH.Peek()[ev.HostID], target.SessionID); ok {
					a.pendingRestore = client.SessionKey{}
					if a.selectSessionWithoutHistoryWithCallback(target, false, func() {
						a.revealSessionInSidebar(target)
					}) {
						return
					}
				}
				if ev.Host != nil && ev.Host.ConnState == client.ConnConnected {
					a.pendingRestore = client.SessionKey{}
					if curKey.SessionID != "" {
						a.saveLastSession(persistableSessionKey(a.activeSess.Peek()))
					}
				}
			}
		}
		if curKey.SessionID == "" {
			if a.draft.Peek() != "" || len(a.compose.files.Peek()) != 0 || len(a.compose.chats.Peek()) != 0 || len(a.compose.quotes.Peek()) != 0 {
				return
			}
			if target, restored, ok := a.pickBootstrapSession(ev.HostID); ok {
				var onMounted func()
				if restored {
					onMounted = func() { a.revealSessionInSidebar(target) }
				}
				a.selectSessionWithoutHistoryWithCallback(target, false, onMounted)
			} else {
				if ev.Host != nil && ev.Host.ConnState == client.ConnConnected {
					if saved := a.lastSavedSessionSnapshot(); saved.HostID == ev.HostID && !liveIDs[saved.SessionID] && a.pendingRestore.SessionID == "" {
						a.saveLastSession(client.SessionKey{})
					}
				}
				if ev.Host != nil && (a.activeHost.Peek() == "" || a.activeHost.Peek() == ev.HostID) {
					if a.pendingRestore.SessionID == "" && a.beginDefaultDraft(*ev.Host) {
						return
					}
					a.activeHost.Set(ev.HostID)
					a.syncDefaultProviderForHost(*ev.Host)
				}
			}
		} else if ev.Host != nil && ev.HostID == curKey.HostID {
			a.syncDefaultProviderForHost(*ev.Host)
		}

	case client.EventSessionUpdated:
		var prevSess client.Session
		var hasPrevSess bool
		var queueSess client.Session
		var hasQueueSess bool
		if ev.Session != nil && ev.Session.HostID == ev.HostID && ev.Session.ID == ev.SessionID {
			if a.lane == nil {
				prevSess, hasPrevSess = findSessionInList(a.sessionsByH.Peek()[ev.HostID], ev.SessionID)
				queueSess = *ev.Session
				hasQueueSess = true
				defer func() {
					if hasQueueSess {
						a.advanceQueue(queueSess)
					}
				}()
			}
			if ev.Session.State == client.SessionIdle {
				a.markVisibleRead(ev.Session.Key(), a.client.SessionSeq(ev.Session.Key()))
			}
			if nextCompleted := sessionLatestCompletedAt(*ev.Session); !nextCompleted.IsZero() && a.isSessionForegroundVisible(ev.Session.Key()) {
				p := a.sidebarPrefs.Peek()
				turnAdvanced := !hasPrevSess || nextCompleted.After(sessionLatestCompletedAt(prevSess))
				if turnAdvanced || (!slices.Contains(p.Unread, ev.Session.Key()) && nextCompleted.After(sidebarReadAt(p, ev.Session.Key()))) {
					a.markSessionRead(ev.Session.Key(), *ev.Session)
				}
			}
			if ev.Session.State != client.SessionError {
				delete(a.seenErrorSessions, ev.Session.Key())
			} else if a.isSessionVisible(ev.Session.Key()) {
				a.acknowledgeSessionError(*ev.Session)
			}
			if a.lane == nil && (ev.Session.State == client.SessionWaitingApproval || ev.Session.State == client.SessionError) {
				wakeKey := ev.Session.Key()
				if ev.Session.ParentSessionID != "" {
					wakeKey = client.SessionKey{HostID: ev.HostID, SessionID: ev.Session.ParentSessionID}
				}
				a.snooze(wakeKey, time.Time{})
			}
		}
		if a.lane != nil || ev.Session == nil || ev.Session.HostID != ev.HostID || ev.Session.ID != ev.SessionID || !a.applySessionUpdated(ev.HostID, *ev.Session) {
			a.refreshDirectory()
		}
		if hasPrevSess && ev.Session != nil {
			a.maybeNotifySessionTransition(prevSess, *ev.Session)
		}
		if ev.Session != nil && ev.Session.HostID == ev.HostID && ev.Session.ID == ev.SessionID {
			if resolved, ok := a.compose.resolvedPermissions[ev.Session.Key()]; ok && (ev.Session.ActiveTurnID != "" || ev.Session.PermissionMode == resolved) {
				delete(a.compose.resolvedPermissions, ev.Session.Key())
			}
			if ev.Session.ActiveTurnID == "" && ev.Session.Key() != a.activeKey.Peek() {
				if resolved, ok := a.applyPendingPermission(ev.Session.Key(), *ev.Session, false); ok && hasQueueSess {
					queueSess.PermissionMode = resolved
				}
			}
		}
		if cur := a.activeKey.Peek(); ev.HostID == cur.HostID && ev.SessionID == cur.SessionID && ev.Session != nil {
			prev := a.activeSess.Peek()
			// Read before the follow logic below moves the composer to the session's new selection.
			sliderFollows := a.sliderFollowsSession(a.hostByIDPeek(ev.HostID), prev)
			if prev.Provider != ev.Session.Provider && prev.Provider == client.Provider(a.provider.Peek()) {
				a.provider.Set(string(ev.Session.Provider))
				a.model.Set(a.sessionModel(*ev.Session))
				if ev.Session.PermissionMode != "" {
					a.permission.Set(string(ev.Session.PermissionMode))
				}
				a.normalizePermissionFor(a.hostByIDPeek(ev.HostID), ev.Session.Provider, *ev.Session)
			} else if ev.Session.PermissionMode != "" && prev.PermissionMode != ev.Session.PermissionMode {
				curPerm := client.PermissionMode(a.permission.Peek())
				if curPerm == prev.PermissionMode || (ev.Session.ParentSessionID != "" && !ev.Session.PermissionMode.AllowsChild(curPerm)) {
					a.permission.Set(string(ev.Session.PermissionMode))
					a.normalizePermissionFor(a.hostByIDPeek(ev.HostID), client.Provider(a.provider.Peek()), *ev.Session)
				}
			}
			a.setActiveSession(a.normalizeVisibleSessionError(*ev.Session))
			// Follow a level or model another device picked while the composer still shows what the
			// session had, so the level is resolved against the model the session now uses.
			if sliderFollows && (prev.ReasoningEffort != ev.Session.ReasoningEffort || prev.Provider != ev.Session.Provider || prev.Model != ev.Session.Model) {
				a.restoreReasoningEffort(*ev.Session)
			}
			switch ev.Session.State {
			case client.SessionIdle, client.SessionError, client.SessionWaitingSubagents:
				settledAssistant := false
				for _, r := range a.rows.Peek() {
					if (r.kind == client.ItemThinking || r.kind == client.ItemAssistantMessage) && !r.done.Peek() {
						r.done.Set(true)
						if r.kind == client.ItemAssistantMessage {
							settledAssistant = true
						}
					}
				}
				if settledAssistant {
					a.onFindRowsChanged()
				}
				if a.pendingRiseKey == cur && prev.State == client.SessionRunning {
					a.pendingRiseKey = client.SessionKey{}
					a.pendingRisePrevUserID = ""
				}
				a.maybeClearFilledRise(a.risenContentH.Peek())
			}
		}

	case client.EventSessionReloaded:
		a.refreshDirectory()
		cur := a.activeKey.Peek()
		if ev.HostID != cur.HostID || ev.SessionID != cur.SessionID {
			return
		}
		sess, items, _, err := a.conversationSnapshot(cur)
		if err != nil {
			return
		}
		if sess.State == client.SessionError && a.isSessionVisible(cur) {
			a.acknowledgeSessionError(sess)
			a.clearAcknowledgedErrorInList(cur)
		}
		prevCompleted := sessionLatestCompletedAt(a.activeSess.Peek())
		sess = a.normalizeVisibleSessionError(sess)
		defer a.advanceQueue(sess)
		a.setActiveSession(sess)
		a.activeSeq = a.client.SessionSeq(cur)
		a.markVisibleRead(cur, a.activeSeq)
		if nextCompleted := sessionLatestCompletedAt(sess); !nextCompleted.IsZero() && a.isSessionForegroundVisible(cur) {
			p := a.sidebarPrefs.Peek()
			if nextCompleted.After(prevCompleted) || (!slices.Contains(p.Unread, cur) && nextCompleted.After(sidebarReadAt(p, cur))) {
				a.markSessionRead(cur, sess)
			}
		}
		a.hasMoreItems.Set(a.client.SessionHasMore(cur))
		a.reconcileRows(sess, items)

	case client.EventItemAdded:
		cur := a.activeKey.Peek()
		if ev.HostID != cur.HostID || ev.SessionID != cur.SessionID || ev.Item == nil {
			return
		}
		if ev.Seq > a.activeSeq {
			a.activeSeq = ev.Seq
		}
		if _, exists := a.rowByID[ev.Item.ID]; exists {
			return
		}
		r := newTranscriptRow(*ev.Item)
		r.live = true
		a.applyRowExpandPrefs(r)
		a.rowByID[r.id] = r
		a.appendTranscriptRow(r)
		if r.kind == client.ItemGitEvent {
			a.refreshPanelGitForSession(cur)
		}
		if a.activeSess.Peek().State == client.SessionRunning && (r.kind == client.ItemAssistantMessage || r.kind == client.ItemThinking || r.kind == client.ItemToolCall || r.kind == client.ItemCompaction) {
			a.noteTurnActivity()
		}
		if isFindableRow(r) {
			a.onFindRowsChanged()
		}
		if r.kind == client.ItemUserMessage && a.pendingRiseKey == cur {
			a.pendingRiseKey = client.SessionKey{}
			a.pendingRisePrevUserID = ""
			a.startRise(len(a.rows.Peek()) - 1)
		}
		if r.kind == client.ItemAssistantMessage && !a.riseGliding.Peek() && a.listEl != nil && a.listEl.Valid() && !a.listEl.AtEnd() {
			a.unseenSinceScroll.Set(1)
		}

	case client.EventItemDelta:
		cur := a.activeKey.Peek()
		if ev.HostID != cur.HostID || ev.SessionID != cur.SessionID || ev.Item == nil {
			return
		}
		// Never allow a delayed/coalesced delta from an older seq to roll back a newer snapshot.
		if ev.Seq > 0 && ev.Seq <= a.activeSeq {
			return
		}
		if ev.Seq > a.activeSeq {
			a.activeSeq = ev.Seq
		}
		if r, ok := a.rowByID[ev.ItemID]; ok {
			r.text.Set(ev.Item.Markdown)
			if a.activeSess.Peek().State == client.SessionRunning {
				a.noteTurnActivity()
			}
			if isFindableRow(r) {
				a.onFindRowsChanged()
			}
			if r.kind == client.ItemAssistantMessage && !a.riseGliding.Peek() && a.listEl != nil && a.listEl.Valid() && !a.listEl.AtEnd() {
				a.unseenSinceScroll.Set(1)
			}
		}

	case client.EventItemCompleted:
		cur := a.activeKey.Peek()
		if ev.HostID != cur.HostID || ev.SessionID != cur.SessionID || ev.Item == nil {
			return
		}
		if ev.Seq > a.activeSeq {
			a.activeSeq = ev.Seq
		}
		if r, ok := a.rowByID[ev.ItemID]; ok {
			if r.question != nil && ev.Item.Question != nil {
				r.question.Set(ev.Item.Question)
				r.form = nil
			}
			r.text.Set(ev.Item.Markdown)
			r.done.Set(!ev.Item.Streaming)
			if isFindableRow(r) {
				a.onFindRowsChanged()
			}
			if r.durationMS != nil {
				r.durationMS.Set(ev.Item.DurationMS)
			}
			if ev.Item.Notice != nil && r.notice != nil {
				r.notice.Set(*ev.Item.Notice)
			}
			if ev.Item.Compaction != nil {
				if r.compaction == nil {
					r.compaction = myui.NewSignal(*ev.Item.Compaction.Clone())
					r.compactionExpanded = myui.NewSignal(false)
				} else {
					r.compaction.Set(*ev.Item.Compaction.Clone())
				}
			}
			if ev.Item.GitEvent != nil {
				if r.gitEvent == nil {
					r.gitEvent = myui.NewSignal(*ev.Item.GitEvent.Clone())
				} else {
					r.gitEvent.Set(*ev.Item.GitEvent.Clone())
				}
			}
			a.applyToolCompletion(r, ev.Item.Tool)
			a.applyRowExpandPrefs(r)
			if a.activeSess.Peek().State == client.SessionRunning {
				a.noteTurnActivity()
			}
		}

	case client.EventApprovalUpdate:
		cur := a.activeKey.Peek()
		if ev.HostID != cur.HostID || ev.SessionID != cur.SessionID || ev.Item == nil || ev.Item.Approval == nil {
			return
		}
		if ev.Seq > a.activeSeq {
			a.activeSeq = ev.Seq
		}
		if r, ok := a.rowByID[ev.ItemID]; ok && r.decision != nil {
			if r != nil && r.approvalDetail != nil {
				r.approvalDetail.Set(*ev.Item.Approval)
			}
			a.applyApprovalUpdate(r, ev.Item.Approval.Decision)
		}
	}
}
