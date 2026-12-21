package ui

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	myui "github.com/egoist/mygo/ui"
)

type hostSharingUI struct {
	sharingLoadedHost   string
	sharingBusy         *myui.Signal[bool]
	sharingEnabled      *myui.Signal[bool]
	sharingState        *myui.Signal[client.RemoteAccessState]
	sharingCode         *myui.Signal[string]
	sharingCreds        *myui.Signal[[]client.PairedCredential]
	sharingErr          *myui.Signal[string]
	pairingDialogHostID *myui.Signal[string]
	sharingDeviceLabel  *myui.Signal[string]
}

func newHostSharingUI() hostSharingUI {
	return hostSharingUI{
		sharingBusy:         myui.NewSignal(false),
		sharingEnabled:      myui.NewSignal(false),
		sharingState:        myui.NewSignal(client.RemoteAccessState{}),
		sharingCode:         myui.NewSignal(""),
		sharingCreds:        myui.NewSignalFunc[[]client.PairedCredential](nil, nil),
		sharingErr:          myui.NewSignal(""),
		pairingDialogHostID: myui.NewSignal(""),
		sharingDeviceLabel:  myui.NewSignal(""),
	}
}

func (a *App) ensureSharingLoaded(hostID string) {
	if hostID == "" || a.sharingLoadedHost == hostID {
		return
	}
	a.sharingLoadedHost = hostID
	a.postUI(func() { a.refreshSharingState(hostID) })
}

func (a *App) refreshSharingState(hostID string) {
	mgr, ok := a.client.(client.HostSharingManager)
	if !ok || hostID == "" {
		return
	}
	a.sharingBusy.Set(true)
	a.runAsync(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		st, err := mgr.RemoteAccessStatus(ctx, hostID)
		creds, _ := mgr.ListPairedCredentials(ctx, hostID)
		return func() {
			a.sharingBusy.Set(false)
			if err != nil {
				a.sharingErr.Set(formatClientErr(a.strPeek(), err))
				return
			}
			a.sharingErr.Set("")
			a.sharingState.Set(st)
			a.sharingEnabled.Set(st.Enabled)
			a.sharingCreds.Set(creds)
		}
	})
}

func (a *App) toggleRemoteAccess(hostID string, enabled bool) {
	mgr, ok := a.client.(client.HostSharingManager)
	if !ok || hostID == "" || a.sharingBusy.Peek() {
		return
	}
	a.sharingBusy.Set(true)
	a.sharingErr.Set("")
	if !enabled {
		a.sharingCode.Set("")
	}
	a.runAsync(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		st, err := mgr.SetRemoteAccess(ctx, hostID, enabled)
		creds, _ := mgr.ListPairedCredentials(ctx, hostID)
		return func() {
			a.sharingBusy.Set(false)
			if err != nil {
				a.sharingEnabled.Set(a.sharingState.Peek().Enabled)
				a.sharingErr.Set(formatClientErr(a.strPeek(), err))
				return
			}
			a.sharingState.Set(st)
			a.sharingEnabled.Set(st.Enabled)
			a.sharingCreds.Set(creds)
		}
	})
}

func (a *App) openPairingDialog(hostID string) {
	a.sharingCode.Set("")
	a.sharingErr.Set("")
	a.sharingDeviceLabel.Set("")
	a.pairingDialogHostID.Set(hostID)
}

func (a *App) closePairingDialog() {
	a.pairingDialogHostID.Set("")
	a.sharingCode.Set("")
	a.sharingDeviceLabel.Set("")
	a.sharingErr.Set("")
}

func (a *App) generatePairingCode(hostID, label string) {
	mgr, ok := a.client.(client.HostSharingManager)
	if !ok || hostID == "" || a.sharingBusy.Peek() {
		return
	}
	a.sharingBusy.Set(true)
	a.sharingErr.Set("")
	cleanLabel := strings.TrimSpace(label)
	a.runAsync(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		res, err := mgr.CreatePairingCode(ctx, hostID, cleanLabel)
		st, _ := mgr.RemoteAccessStatus(ctx, hostID)
		creds, _ := mgr.ListPairedCredentials(ctx, hostID)
		return func() {
			a.sharingBusy.Set(false)
			if err != nil {
				a.sharingErr.Set(formatClientErr(a.strPeek(), err))
				return
			}
			a.sharingState.Set(st)
			a.sharingEnabled.Set(st.Enabled)
			a.sharingCode.Set(res.Code)
			a.sharingCreds.Set(creds)
			if a.ctx != nil {
				a.ctx.Clipboard().SetText(res.Code)
				a.notifyToast(a.strPeek().Copied, "success")
			}
		}
	})
}

// refreshPairedDevices reloads the device list quietly, so presence updates do not disable
// the sharing controls the way a full refresh does.
func (a *App) refreshPairedDevices(hostID string) {
	mgr, ok := a.client.(client.HostSharingManager)
	if !ok || hostID == "" {
		return
	}
	a.runAsync(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		creds, err := mgr.ListPairedCredentials(ctx, hostID)
		return func() {
			if err == nil && a.sharingLoadedHost == hostID {
				a.sharingCreds.Set(creds)
			}
		}
	})
}

func (a *App) revokeAllOtherCredentials(hostID string) {
	mgr, ok := a.client.(client.HostSharingManager)
	if !ok || hostID == "" || a.sharingBusy.Peek() {
		return
	}
	var ids []string
	for _, cr := range a.sharingCreds.Peek() {
		if cr.RevokedAt == nil && cr.ID != "" {
			ids = append(ids, cr.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	a.sharingBusy.Set(true)
	a.runAsync(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var firstErr error
		for _, id := range ids {
			if err := mgr.RevokePairedCredential(ctx, hostID, id); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		creds, _ := mgr.ListPairedCredentials(ctx, hostID)
		return func() {
			a.sharingBusy.Set(false)
			if firstErr != nil {
				a.notifyToast(formatClientErr(a.strPeek(), firstErr), "error")
			}
			a.sharingCreds.Set(creds)
		}
	})
}

func (a *App) revokePairedCredential(hostID, credID string) {
	mgr, ok := a.client.(client.HostSharingManager)
	if !ok || hostID == "" || credID == "" || a.sharingBusy.Peek() {
		return
	}
	a.sharingBusy.Set(true)
	a.runAsync(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := mgr.RevokePairedCredential(ctx, hostID, credID)
		creds, _ := mgr.ListPairedCredentials(ctx, hostID)
		return func() {
			a.sharingBusy.Set(false)
			if err != nil {
				a.sharingErr.Set(formatClientErr(a.strPeek(), err))
				return
			}
			a.sharingCreds.Set(creds)
		}
	})
}

// setPairedCredentialTerminal grants or withdraws a paired device's right to open terminals
// on the host. The switch is sw, which the click already moved: the list takes the right as
// the Engine stored it once the call returns, and a call that failed moves the switch back.
func (a *App) setPairedCredentialTerminal(hostID, credID string, enabled bool, sw *myui.Signal[bool]) {
	mgr, ok := a.client.(client.HostSharingManager)
	if !ok || hostID == "" || credID == "" || a.sharingBusy.Peek() {
		return
	}
	a.sharingBusy.Set(true)
	a.runAsync(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cred, err := mgr.SetPairedCredentialTerminal(ctx, hostID, credID, enabled)
		return func() {
			a.sharingBusy.Set(false)
			if err != nil {
				sw.Set(!enabled)
				a.notifyToast(formatClientErr(a.strPeek(), err), "error")
				return
			}
			creds := a.sharingCreds.Peek()
			if i := slices.IndexFunc(creds, func(c client.PairedCredential) bool { return c.ID == cred.ID }); i >= 0 {
				next := slices.Clone(creds)
				next[i] = cred
				a.sharingCreds.Set(next)
			}
		}
	})
}
