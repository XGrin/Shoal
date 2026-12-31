package ui

import (
	"context"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	myui "github.com/egoist/mygo/ui"
)

type workspaceManageUI struct {
	projectSearch       *myui.Signal[string]
	renamingProjectKey  *myui.Signal[string]
	renameProjectDraft  *myui.Signal[string]
	removingProject     *myui.Signal[projectRemoveTarget]
	removingProjectBusy *myui.Signal[bool]
	iconPickingProject  *myui.Signal[projectIconTarget]
	projectTrustAsk     *myui.Signal[projectTrustAsk]
	trustChecks         map[trustCheckTarget]bool
	trustCheckRevision  *myui.Signal[int]
	pickerHostID        *myui.Signal[string]
	pickerAutoSession   bool
	pickerPushMobile    bool
	pickerTarget        projectPickerTarget
	pickerTargetSeq     uint64
}

type projectPickerTarget struct {
	gen     uint64
	paneID  string
	paneApp *App
	rt      *splitPaneRuntime
	key     client.SessionKey
	host    string
	ws      string
}

func newWorkspaceManageUI() workspaceManageUI {
	return workspaceManageUI{
		projectSearch:       myui.NewSignal(""),
		renamingProjectKey:  myui.NewSignal(""),
		renameProjectDraft:  myui.NewSignal(""),
		removingProject:     myui.NewSignal(projectRemoveTarget{}),
		removingProjectBusy: myui.NewSignal(false),
		iconPickingProject:  myui.NewSignal(projectIconTarget{}),
		projectTrustAsk:     myui.NewSignal(projectTrustAsk{}),
		trustChecks:         make(map[trustCheckTarget]bool),
		trustCheckRevision:  myui.NewSignal(0),
		pickerHostID:        myui.NewSignal(""),
	}
}

func (a *App) openSearchPalette() {
	a.pickerTarget = projectPickerTarget{}
	a.paletteMode.Set(0)
	a.paletteScope.Set(0)
	a.paletteQuery.Set("")
	a.paletteOpen.Set(true)
}

func (a *App) openProjectPicker(hostID string, autoCreateSession, pushMobile bool) {
	if a.lane != nil && a.lane.splitPane != nil {
		a.shellApp().openProjectPickerForPane(a.lane.splitPane.paneID, hostID, autoCreateSession, pushMobile)
		return
	}
	if a.lane == nil {
		paneID := a.splitPrimaryID
		if !pushMobile && a.isSplitMultiPanePeek() && a.splitFocusedID != nil {
			paneID = a.splitFocusedID.Peek()
		}
		a.openProjectPickerForPane(paneID, hostID, autoCreateSession, pushMobile)
		return
	}
	a.pickerAutoSession = autoCreateSession
	a.pickerPushMobile = pushMobile
	a.paletteMode.Set(1)
	a.paletteQuery.Set("")

	a.pickerHostID.Set(hostID)
	a.paletteOpen.Set(true)
}

func (a *App) openProjectPickerForPane(paneID, hostID string, autoCreateSession, pushMobile bool) {
	a.pickerTargetSeq++
	target := a.captureProjectPickerTarget(paneID)
	target.gen = a.pickerTargetSeq
	a.pickerTarget = target
	a.pickerAutoSession = autoCreateSession
	a.pickerPushMobile = pushMobile
	a.paletteMode.Set(1)
	a.paletteQuery.Set("")

	a.pickerHostID.Set(hostID)
	a.paletteOpen.Set(true)
}

func (a *App) captureProjectPickerTarget(paneID string) projectPickerTarget {
	if a.lane != nil {
		return projectPickerTarget{}
	}
	if paneID != "" && paneID != a.splitPrimaryID {
		if rt, ok := a.splitPanes[paneID]; ok && rt != nil && !rt.isClosed() {
			return projectPickerTarget{
				paneID:  paneID,
				paneApp: rt.app,
				rt:      rt,
				key:     rt.app.activeKey.Peek(),
				host:    rt.app.activeHost.Peek(),
				ws:      rt.app.draftWorkspaceID.Peek(),
			}
		}
	}
	return projectPickerTarget{
		paneID:  a.splitPrimaryID,
		paneApp: a,
		key:     a.activeKey.Peek(),
		host:    a.activeHost.Peek(),
		ws:      a.draftWorkspaceID.Peek(),
	}
}

func (a *App) takeProjectPickerTarget() projectPickerTarget {
	if a.lane != nil {
		return projectPickerTarget{}
	}
	if a.pickerTarget.paneApp != nil {
		t := a.pickerTarget
		a.pickerTarget = projectPickerTarget{}
		return t
	}
	return a.captureProjectPickerTarget(a.splitPrimaryID)
}

func (a *App) workspaceFor(hostID, wsID string) client.Workspace {
	for _, ws := range a.workspacesByH.Get()[hostID] {
		if ws.ID == wsID {
			return ws
		}
	}
	return client.Workspace{}
}

func (a *App) activeSessionProjectRemoved() bool {
	sess := a.activeSess.Get()
	if sess.ID == "" || sess.WorkspaceID == "" {
		return false
	}
	h := a.chatTargetHost()
	if h.ConnState != client.ConnConnected {
		return false
	}
	return a.workspaceFor(sess.HostID, sess.WorkspaceID).ID == ""
}

func (a *App) activeSessionProjectRemovedPeek() bool {
	sess := a.activeSess.Peek()
	if sess.ID == "" || sess.WorkspaceID == "" {
		return false
	}
	h := a.chatTargetHostPeek()
	if h.ConnState != client.ConnConnected {
		return false
	}
	for _, ws := range a.workspacesByH.Peek()[sess.HostID] {
		if ws.ID == sess.WorkspaceID {
			return false
		}
	}
	return true
}

func (a *App) currentWorkspace() client.Workspace {
	sess := a.activeSess.Get()
	if sess.ID != "" {
		return a.workspaceFor(sess.HostID, sess.WorkspaceID)
	}
	hostID, workspaceID, location := a.draftTarget()
	if location.NoProject {
		return client.Workspace{}
	}
	if workspaceID != "" {
		return a.workspaceFor(hostID, workspaceID)
	}
	if wss := a.workspacesByH.Get()[hostID]; len(wss) > 0 {
		return wss[0]
	}
	return client.Workspace{}
}

// resolveDraftTarget resolves an implicit draft target against the host's first project.
func resolveDraftTarget(hostID, workspaceID string, location client.SessionLocation, workspaces []client.Workspace) (string, string, client.SessionLocation) {
	if workspaceID == "" && !location.NoProject && len(workspaces) > 0 {
		workspaceID = workspaces[0].ID
	}
	return hostID, workspaceID, location
}

// Callers that use the result to start an operation must keep the resolved target
// so completion guards and in-flight checks refer to the same draft.
func (a *App) draftTarget() (string, string, client.SessionLocation) {
	hostID, workspaceID, location := a.activeHost.Get(), a.draftWorkspaceID.Get(), a.draftLocation.Get()
	return resolveDraftTarget(hostID, workspaceID, location, a.workspacesByH.Get()[hostID])
}

func (a *App) draftTargetPeek() (hostID, workspaceID string, location client.SessionLocation) {
	hostID = a.activeHost.Peek()
	workspaceID = a.draftWorkspaceID.Peek()
	location = a.draftLocation.Peek()
	return resolveDraftTarget(hostID, workspaceID, location, a.workspacesByH.Peek()[hostID])
}

func (a *App) pickAndAddWorkspace(hostID string, autoCreateSession, pushMobile bool) {
	if a.hostByIDPeek(hostID).ID == "" {
		a.setClientErr(client.ErrHostNotFound)
		return
	}
	if a.pickDirectory == nil {
		mode := layoutDesktop
		if pushMobile {
			mode = layoutMobile
		}
		a.openHostSettings(mode)
		return
	}
	target := a.takeProjectPickerTarget()
	picker := a.pickDirectory
	a.runAsync(func() func() {
		dir, err := picker()
		if err != nil || strings.TrimSpace(dir) == "" {
			return nil
		}
		return func() {
			a.addWorkspacePathForTarget(hostID, dir, autoCreateSession, pushMobile, target)
		}
	})
}

func (a *App) addWorkspacePath(hostID, rootPath string, autoCreateSession, pushMobile bool) {
	a.addWorkspacePathForTarget(hostID, rootPath, autoCreateSession, pushMobile, a.takeProjectPickerTarget())
}

func (a *App) addWorkspacePathForTarget(hostID, rootPath string, autoCreateSession, pushMobile bool, pickerTarget projectPickerTarget) {
	rootPath = strings.TrimSpace(rootPath)
	if rootPath == "" {
		return
	}
	h := a.hostByIDPeek(hostID)
	if h.ID == "" || h.ConnState != client.ConnConnected {
		a.setClientErr(client.ErrHostOffline)
		return
	}
	before, host, target := a.activeKey.Peek(), a.activeHost.Peek(), a.draftWorkspaceID.Peek()
	finish := func(ws client.Workspace, err error) {
		if err != nil {
			a.setClientErr(err)
			return
		}
		a.bannerErr.Set("")
		a.shellApp().refreshDirectory()
		if a.lane != nil {
			if a.hostByIDPeek(hostID).ID != "" && before == a.activeKey.Peek() && host == a.activeHost.Peek() && target == a.draftWorkspaceID.Peek() {
				a.draftWorkspaceID.Set(ws.ID)
				a.draftLocation.Set(client.SessionLocation{})
			}
			return
		}
		if a.hostByIDPeek(hostID).ID == "" {
			return
		}
		if pickerTarget.rt != nil {
			if a.splitPanes[pickerTarget.paneID] != pickerTarget.rt || pickerTarget.rt.isClosed() || splitFindLeaf(a.splitRoot.Peek(), pickerTarget.paneID) == nil {
				return
			}
			paneApp := pickerTarget.paneApp
			if pickerTarget.key == paneApp.activeKey.Peek() && pickerTarget.host == paneApp.activeHost.Peek() && pickerTarget.ws == paneApp.draftWorkspaceID.Peek() && (autoCreateSession || pickerTarget.key.SessionID == "") {
				paneApp.createSession(hostID, ws.ID, false)
				if a.splitFocusedID != nil && a.splitFocusedID.Peek() == pickerTarget.paneID {
					a.focusSplitPaneComposer(pickerTarget.paneID, false)
				}
			}
			return
		}
		if pickerTarget.paneID != "" && a.splitPrimaryID != "" && a.splitPrimaryID != pickerTarget.paneID {
			return
		}
		if pickerTarget.paneApp != nil {
			before, host, target = pickerTarget.key, pickerTarget.host, pickerTarget.ws
		}
		if before == a.activeKey.Peek() && host == a.activeHost.Peek() && target == a.draftWorkspaceID.Peek() && (autoCreateSession || before.SessionID == "") {
			a.createSession(hostID, ws.ID, pushMobile)
		}
	}
	if h.Kind == client.HostRemote {
		a.runAsync(func() func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			ws, err := a.client.AddWorkspace(ctx, hostID, "", rootPath)
			return func() { finish(ws, err) }
		})
		return
	}
	finish(a.client.AddWorkspace(context.Background(), hostID, "", rootPath))
}

func (a *App) renameWorkspace(hostID, workspaceID, name string) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return
	}
	a.runAsync(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_, err := a.client.RenameWorkspace(ctx, hostID, workspaceID, trimmed)
		return func() {
			if err != nil {
				a.setClientErr(err)
				return
			}
			a.bannerErr.Set("")
			a.refreshDirectory()
		}
	})
}

func (a *App) setWorkspaceIcon(hostID, workspaceID, icon string, done func(error)) {
	a.runAsync(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_, err := a.client.SetWorkspaceIcon(ctx, hostID, workspaceID, icon)
		return func() {
			if err != nil {
				a.setClientErr(err)
				if done != nil {
					done(err)
				}
				return
			}
			a.bannerErr.Set("")
			a.refreshDirectory()
			if done != nil {
				done(nil)
			}
		}
	})
}
