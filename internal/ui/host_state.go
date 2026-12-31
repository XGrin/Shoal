package ui

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
)

type pairingInvalidFields struct {
	pairAddr bool
	pairCode bool
	url      bool
	token    bool
}

type remotePairingUI struct {
	pairingMode       *myui.Signal[int] // 0=Pairing Code, 1=Manual
	pairingCodeDraft  *myui.Signal[string]
	pairingAddrDraft  *myui.Signal[string]
	showManualPin     *myui.Signal[bool]
	remoteName        *myui.Signal[string]
	remoteURL         *myui.Signal[string]
	remoteToken       *myui.Signal[string]
	remoteFingerprint *myui.Signal[string]
	pairingBusy       *myui.Signal[bool]
	pairingErr        *myui.Signal[string]
	pairingInvalid    *myui.Signal[pairingInvalidFields]
	certPinDrafts     map[string]*myui.Signal[string]
	certPinErrs       map[string]*myui.Signal[string]
	certPinBusy       map[string]*myui.Signal[bool]
	renamingHostID    *myui.Signal[string]
	removingHostID    *myui.Signal[string]
	renameHostDraft   *myui.Signal[string]
	remoteAddFormOpen *myui.Signal[bool]
}

func newRemotePairingUI() remotePairingUI {
	return remotePairingUI{
		pairingMode:       myui.NewSignal(0),
		pairingCodeDraft:  myui.NewSignal(""),
		pairingAddrDraft:  myui.NewSignal(""),
		showManualPin:     myui.NewSignal(false),
		remoteName:        myui.NewSignal(""),
		remoteURL:         myui.NewSignal(""),
		remoteToken:       myui.NewSignal(""),
		remoteFingerprint: myui.NewSignal(""),
		pairingBusy:       myui.NewSignal(false),
		pairingErr:        myui.NewSignal(""),
		pairingInvalid:    myui.NewSignal(pairingInvalidFields{}),
		certPinDrafts:     make(map[string]*myui.Signal[string]),
		certPinErrs:       make(map[string]*myui.Signal[string]),
		certPinBusy:       make(map[string]*myui.Signal[bool]),
		renamingHostID:    myui.NewSignal(""),
		removingHostID:    myui.NewSignal(""),
		renameHostDraft:   myui.NewSignal(""),
		remoteAddFormOpen: myui.NewSignal(false),
	}
}

func (a *App) clearPairingErr() {
	a.pairingErr.Set("")
	a.pairingInvalid.Set(pairingInvalidFields{})
}

func (a *App) supportsConnSimulation() bool {
	_, ok := a.client.(client.ConnStateSimulator)
	return ok
}

func hostByID(hosts []client.Host, id string) client.Host {
	for _, h := range hosts {
		if h.ID == id {
			return h
		}
	}
	return client.Host{}
}

func (a *App) hostByIDPeek(id string) client.Host {
	return hostByID(a.hosts.Peek(), id)
}

// A session owns its host. Only a draft takes its target from the active host.
func (a *App) chatTargetHost() client.Host {
	id := a.activeKey.Get().HostID
	if id == "" {
		id = a.activeHost.Get()
	}
	return hostByID(a.hosts.Get(), id)
}

func (a *App) chatTargetHostPeek() client.Host {
	return myui.Untrack(a.chatTargetHost)
}

func (a *App) settingsTargetHost() client.Host {
	if id := a.settingsHost.Get(); id != "" {
		return hostByID(a.hosts.Get(), id)
	}
	return a.chatTargetHost()
}

func (a *App) settingsTargetHostPeek() client.Host {
	return myui.Untrack(a.settingsTargetHost)
}

func (a *App) reconnectHost(hostID string) {
	if hostID == "" {
		return
	}
	if h := a.hostByIDPeek(hostID); h.ConnState == client.ConnConnecting || h.ConnState == client.ConnReconnecting {
		return
	}
	apply := func(err error) {
		if err != nil {
			a.setClientErr(err)
			return
		}
		a.bannerErr.Set("")
	}
	if a.supportsConnSimulation() {
		apply(a.client.ReconnectHost(context.Background(), hostID))
		return
	}
	// Run live network/daemon reconnect off the UI thread so the native window stays responsive.
	a.runAsync(func() func() {
		err := a.client.ReconnectHost(context.Background(), hostID)
		return func() { apply(err) }
	})
}

func (a *App) repairHost(hostID string) {
	if resetter, ok := a.client.(client.IdentityResetter); ok {
		resetter.ResetHostIdentity(hostID)
	}
	a.reconnectHost(hostID)
}

func (a *App) certPinDraftFor(hostID string) *myui.Signal[string] {
	if sig, ok := a.certPinDrafts[hostID]; ok {
		return sig
	}
	sig := myui.NewSignal("")
	a.certPinDrafts[hostID] = sig
	return sig
}

func (a *App) certPinErrFor(hostID string) *myui.Signal[string] {
	if sig, ok := a.certPinErrs[hostID]; ok {
		return sig
	}
	sig := myui.NewSignal("")
	a.certPinErrs[hostID] = sig
	return sig
}

func (a *App) certPinBusyFor(hostID string) *myui.Signal[bool] {
	if sig, ok := a.certPinBusy[hostID]; ok {
		return sig
	}
	sig := myui.NewSignal(false)
	a.certPinBusy[hostID] = sig
	return sig
}

func (a *App) openHostSettings(mode layoutMode) {
	a.visitSettingsForMode(settingsSecHosts, mode == layoutMobile || a.isMobileViewportPeek())
}

func (a *App) addRemoteHost() {
	mgr, ok := a.client.(client.RemoteHostManager)
	if !ok || a.pairingBusy.Peek() {
		return
	}
	var req client.RemoteHostRequest
	codeDraft := strings.TrimSpace(a.pairingCodeDraft.Peek())
	urlDraft := strings.TrimSpace(a.remoteURL.Peek())
	tokDraft := strings.TrimSpace(a.remoteToken.Peek())

	if a.pairingMode.Peek() == 0 && (codeDraft != "" || (urlDraft == "" && tokDraft == "")) {
		if codeDraft == "" {
			a.pairingErr.Set(a.strPeek().PairingFieldsRequired)
			a.pairingInvalid.Set(pairingInvalidFields{pairCode: true})
			return
		}
		parsed, err := client.ParsePairingCode(codeDraft, a.pairingAddrDraft.Peek())
		if err != nil {
			a.pairingErr.Set(pairingCodeErr(a.strPeek(), err))
			if errors.Is(err, protocol.ErrPairingAddressRequired) || errors.Is(err, protocol.ErrInvalidPairingAddress) {
				a.pairingInvalid.Set(pairingInvalidFields{pairAddr: true})
			} else {
				a.pairingInvalid.Set(pairingInvalidFields{pairCode: true})
			}
			return
		}
		req = parsed
	} else {
		req = client.RemoteHostRequest{
			Name:            strings.TrimSpace(a.remoteName.Peek()),
			URL:             urlDraft,
			Token:           tokDraft,
			CertFingerprint: strings.TrimSpace(a.remoteFingerprint.Peek()),
		}
		if req.URL == "" || req.Token == "" {
			a.pairingErr.Set(a.strPeek().PairingFieldsRequired)
			a.pairingInvalid.Set(pairingInvalidFields{
				url:   req.URL == "",
				token: req.Token == "",
			})
			return
		}
	}
	a.pairingBusy.Set(true)
	a.clearPairingErr()
	a.bannerErr.Set("")

	finish := func(h client.Host, err error) {
		a.pairingBusy.Set(false)
		if err != nil {
			msg := formatClientErr(a.strPeek(), err)
			a.pairingErr.Set(msg)
			a.pairingInvalid.Set(pairingInvalidFields{})
			// Only surface the manual fingerprint input on demand when a self-signed cert requires pinning.
			low := strings.ToLower(err.Error())
			if strings.Contains(low, "certificate") || strings.Contains(low, "x509") || strings.Contains(low, "fingerprint") || strings.Contains(low, "tls") {
				a.showManualPin.Set(true)
			}
			return
		}
		// Clear sensitive pairing code & token immediately from UI memory after successful pairing.
		a.pairingCodeDraft.Set("")
		a.pairingAddrDraft.Set("")
		a.showManualPin.Set(false)
		a.remoteName.Set("")
		a.remoteURL.Set("")
		a.remoteToken.Set("")
		a.remoteFingerprint.Set("")
		a.clearPairingErr()
		a.bannerErr.Set("")
		a.remoteAddFormOpen.Set(false)
		a.refreshDirectory()
		if a.activeHost.Peek() == "" {
			a.activeHost.Set(h.ID)
		}
		if h.SessionOnlyToken {
			msg := a.strPeek().SessionOnlyTokenNote
			a.bannerErr.Set(msg)
			a.notifyToast(msg, "info")
		}
	}

	a.runAsync(func() func() {
		h, err := mgr.AddRemoteHost(context.Background(), req)
		return func() { finish(h, err) }
	})
}

func (a *App) selectFallbackHostAfterRemoval(removedHostID string, keepSavedWhenEmpty bool) {
	// The removed host's open draft leaves with it before the next host takes its place,
	// so nothing of it is kept under the next host's name and the next host's own draft stays.
	a.draft.Set("")
	a.compose.chats.Set(nil)
	a.compose.clearGitHubRefs()
	a.compose.clearQuotes()
	a.compose.setFiles(nil, nil)
	a.historyDraft = nil
	a.draftWorkspaceID.Set("")
	a.draftLocation.Set(client.SessionLocation{})
	if hs := a.hosts.Peek(); len(hs) > 0 {
		next := hs[0]
		a.activeHost.Set(next.ID)
		a.syncDefaultProviderForHost(next)
		if target, restored, ok := a.pickBootstrapSession(next.ID); ok {
			var onMounted func()
			if restored {
				onMounted = func() { a.revealSessionInSidebar(target) }
			}
			a.selectSessionWithoutHistoryWithCallback(target, false, onMounted)
			return
		}
		a.clearActiveSession()
		if a.pendingRestore.SessionID == "" && (!keepSavedWhenEmpty || (removedHostID != "" && a.lastSavedSessionSnapshot().HostID == removedHostID)) {
			a.saveLastSession(client.SessionKey{})
		}
		if d := a.homeDrafts[next.ID]; d != nil {
			a.restoreHomeDraft(d)
		}
		return
	}
	a.activeHost.Set("")
	a.clearActiveSession()
	if !keepSavedWhenEmpty && a.pendingRestore.SessionID == "" {
		a.saveLastSession(client.SessionKey{})
	}
}

func (a *App) startLocalEngineNow() {
	if a.startLocalEngine == nil || a.localEngineBusy.Peek() {
		return
	}
	a.localEngineBusy.Set(true)
	a.runAsync(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
		defer cancel()
		err := a.startLocalEngine(ctx)
		return func() {
			a.localEngineBusy.Set(false)
			if err != nil {
				a.setClientErr(err)
				return
			}
			a.sharingLoadedHost = ""
			a.refreshDirectory()
			for _, h := range a.hosts.Peek() {
				if h.Kind != client.HostLocal {
					continue
				}
				if a.pendingRestore.HostID == h.ID && a.pendingRestore.SessionID != "" && !a.userDraftModified(a.activeKey.Peek()) {
					if target, restored, ok := a.pickBootstrapSession(h.ID); ok && restored {
						a.selectSessionWithoutHistoryWithCallback(target, false, func() {
							a.revealSessionInSidebar(target)
						})
						break
					}
				}
				if a.activeHost.Peek() == "" {
					a.activeHost.Set(h.ID)
					a.syncDefaultProviderForHost(h)
					if target, restored, ok := a.pickBootstrapSession(h.ID); ok {
						var onMounted func()
						if restored {
							onMounted = func() { a.revealSessionInSidebar(target) }
						}
						a.selectSessionWithoutHistoryWithCallback(target, false, onMounted)
					} else if a.pendingRestore.SessionID == "" {
						a.beginDefaultDraft(h)
					}
				}
				break
			}
		}
	})
}

func (a *App) stopLocalEngineNow() {
	if a.stopLocalEngine == nil || a.localEngineBusy.Peek() {
		return
	}
	a.localEngineBusy.Set(true)
	a.runAsync(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		err := a.stopLocalEngine(ctx)
		return func() {
			a.localEngineBusy.Set(false)
			a.sharingLoadedHost = ""
			a.sharingState.Set(client.RemoteAccessState{})
			a.sharingEnabled.Set(false)
			a.sharingCode.Set("")
			a.sharingCreds.Set(nil)
			if err != nil {
				a.setClientErr(err)
			}
			a.refreshDirectory()
			curActive := a.activeHost.Peek()
			if a.hostByIDPeek(curActive).ID == "" {
				if curActive != "" {
					a.compose.purgeHost(curActive)
					a.purgeGitHubPreviewsForHost(curActive)
					a.purgeGitHubCompletionsForHost(curActive)
					if a.pendingRestore.HostID == curActive {
						a.pendingRestore = client.SessionKey{}
					}
				}
				a.selectFallbackHostAfterRemoval(curActive, true)
			}
		}
	})
}

// pairingCodeErr turns an address problem into a short message; other failures keep the
// usual client error text.
func pairingCodeErr(cp copySet, err error) string {
	switch {
	case errors.Is(err, protocol.ErrPairingAddressRequired):
		return cp.AddressRequired
	case errors.Is(err, protocol.ErrInvalidPairingAddress):
		return cp.InvalidAddress
	}
	return formatClientErr(cp, err)
}

func (a *App) startRenameHost(h client.Host) {
	a.renamingHostID.Set(h.ID)
	a.renameHostDraft.Set(h.Name)
}

func (a *App) cancelRenameHost() {
	a.renamingHostID.Set("")
	a.renameHostDraft.Set("")
}

func (a *App) commitRenameHost(hostID string) {
	if hostID == "" {
		return
	}
	if err := a.client.RenameHost(hostID, a.renameHostDraft.Peek()); err != nil {
		a.setClientErr(err)
		return
	}
	a.renamingHostID.Set("")
	a.renameHostDraft.Set("")
	a.refreshDirectory()
}

func (a *App) removeRemoteHost(hostID string) {
	mgr, ok := a.client.(client.RemoteHostManager)
	if !ok || hostID == "" {
		return
	}
	if err := mgr.RemoveHost(context.Background(), hostID); err != nil {
		a.setClientErr(err)
		return
	}
	for k := range a.seenErrorSessions {
		if k.HostID == hostID {
			delete(a.seenErrorSessions, k)
		}
	}
	a.compose.purgeHost(hostID)
	a.purgeGitHubPreviewsForHost(hostID)
	a.purgeGitHubCompletionsForHost(hostID)
	a.deletePictures(client.SessionKey{HostID: hostID})
	a.githubCache.Forget(client.SessionKey{HostID: hostID}, a.githubCacheError)
	delete(a.organizations, hostID)
	delete(a.homeDrafts, hostID)
	for _, rt := range a.splitPanes {
		if rt != nil && rt.app != nil {
			delete(rt.app.homeDrafts, hostID)
		}
	}
	a.forgetSidebarScope(hostID, "")
	delete(a.certPinDrafts, hostID)
	delete(a.certPinErrs, hostID)
	delete(a.certPinBusy, hostID)
	a.bannerErr.Set("")
	if a.hostFilter.Peek() == hostID {
		a.hostFilter.Set("")
	}
	a.refreshDirectory()

	if a.pendingRestore.HostID == hostID {
		a.pendingRestore = client.SessionKey{}
	}
	removedActive := a.activeHost.Peek() == hostID || a.activeKey.Peek().HostID == hostID
	if a.router != nil && strings.HasPrefix(a.router.Path(), "/session/"+hostID+"/") {
		a.router.Replace("/hosts")
	}
	if !removedActive {
		if a.lastSavedSessionSnapshot().HostID == hostID {
			a.saveLastSession(client.SessionKey{})
		}
		return
	}
	a.selectFallbackHostAfterRemoval(hostID, false)
}

// confirmHostCertPin updates a host's pinned certificate ONLY after the user enters
// an out-of-band verified fingerprint that matches the observed peer certificate.
func (a *App) confirmHostCertPin(hostID string) {
	mgr, ok := a.client.(client.RemoteHostManager)
	if !ok || hostID == "" {
		return
	}
	busySig := a.certPinBusyFor(hostID)
	if busySig.Peek() {
		return
	}
	h := a.hostByIDPeek(hostID)
	draftSig := a.certPinDraftFor(hostID)
	errSig := a.certPinErrFor(hostID)
	typed := strings.TrimSpace(draftSig.Peek())
	if !client.FingerprintsMatch(typed, h.ObservedCertFingerprint) {
		errSig.Set(a.strPeek().CertPinMismatchErr)
		return
	}
	busySig.Set(true)
	errSig.Set("")
	a.runAsync(func() func() {
		err := mgr.UpdateHostCertPin(context.Background(), hostID, typed)
		return func() {
			busySig.Set(false)
			if err != nil {
				errSig.Set(formatClientErr(a.strPeek(), err))
				return
			}
			draftSig.Set("")
			errSig.Set("")
			a.bannerErr.Set("")
		}
	})
}

func (a *App) setHostState(hostID string, state client.ConnState, errMsg string) {
	sim, ok := a.client.(client.ConnStateSimulator)
	if !ok {
		return
	}
	if err := sim.SetHostConnState(hostID, state, errMsg); err != nil {
		a.setClientErr(err)
	}
}
