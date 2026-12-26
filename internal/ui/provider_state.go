package ui

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
)

type providerConfigUI struct {
	agentPrefs          *myui.Signal[client.AgentPrefs]
	providerEnableSigs  map[client.Provider]*myui.Signal[bool]
	modelEnableSigs     map[string]*myui.Signal[bool]
	installingProvider  *myui.Signal[string]
	refreshingProviders *myui.Signal[bool]
	configProviderID    *myui.Signal[string]
	configBinPath       *myui.Signal[string]
	configBinSaving     *myui.Signal[bool]
	configNewModel      *myui.Signal[string]
}

func newProviderConfigUI() providerConfigUI {
	return providerConfigUI{
		agentPrefs:          myui.NewSignalFunc(client.DefaultAgentPrefs(), nil),
		providerEnableSigs:  make(map[client.Provider]*myui.Signal[bool]),
		modelEnableSigs:     make(map[string]*myui.Signal[bool]),
		installingProvider:  myui.NewSignal(""),
		refreshingProviders: myui.NewSignal(false),
		configProviderID:    myui.NewSignal(""),
		configBinPath:       myui.NewSignal(""),
		configBinSaving:     myui.NewSignal(false),
		configNewModel:      myui.NewSignal(""),
	}
}

type agentGroup struct {
	spec   providerSpec
	models []client.ModelInfo
}

func collectAgentGroups(h client.Host, prefs client.AgentPrefs) []agentGroup {
	var groups []agentGroup
	for _, spec := range supportedProvidersCatalog {
		if !prefs.IsProviderEnabled(spec.provider) {
			continue
		}
		cap := h.Capability(spec.provider)
		if !cap.Available {
			continue
		}
		enabled := prefs.EnabledModels(cap)
		if len(enabled) > 0 {
			groups = append(groups, agentGroup{spec: spec, models: enabled})
		}
	}
	return groups
}

// providerReady reports whether cap is an enabled, available provider that can run on its host.
// An empty model catalog (e.g., when model/list probing failed) does not mean the agent is
// unavailable, so a provider with no known models still counts as ready, matching the selection
// rule shared with syncDefaultProviderForHost.
func providerReady(cap client.ProviderCapability, prefs client.AgentPrefs) bool {
	if !cap.Available || !prefs.IsProviderEnabled(cap.Provider) {
		return false
	}
	return len(prefs.EnabledModels(cap)) > 0 || len(prefs.ModelsFor(cap)) == 0
}

func hostHasReadyAgent(h client.Host, prefs client.AgentPrefs) bool {
	for _, spec := range supportedProvidersCatalog {
		if providerReady(h.Capability(spec.provider), prefs) {
			return true
		}
	}
	return false
}

func (a *App) hostHasReadyAgentPeek(hostID string) bool {
	h := a.hostByIDPeek(hostID)
	return hostHasReadyAgent(h, a.agentsForHostPeek(h.ID))
}

func (a *App) chatTargetHostHasReadyAgentPeek() bool {
	h := a.chatTargetHostPeek()
	return hostHasReadyAgent(h, a.agentsForHostPeek(h.ID))
}

func (a *App) openAgentSettings(mode layoutMode) {
	if a.lane != nil {
		a.lane.shell.openAgentSettings(mode)
		return
	}
	if mode == layoutMobile {
		a.settingsSection.Set(settingsSecProviders)
		a.mobileSettings.Set(true)
		return
	}
	a.visitSettings(settingsSecProviders)
}

func (a *App) syncDefaultProviderForHost(h client.Host) {
	if len(h.Providers) == 0 {
		return
	}
	prefs := a.agentsForHost(h.ID)
	cur := client.Provider(a.provider.Peek())
	curMdl := a.model.Peek()
	prefProv := client.Provider(a.shellApp().appPrefs.Peek().DefaultAgent)
	var selected client.ProviderCapability
	var model string
	// When no provider is locked in yet (or the current draft is empty), prefer the user's configured default agent.
	if a.activeKey.Peek().SessionID == "" && prefProv != "" {
		for _, p := range h.Providers {
			if p.Provider == prefProv && providerReady(p, prefs) {
				enabled := prefs.EnabledModels(p)
				selected = p
				model = enabled.DefaultID()
				if p.Provider == cur && slices.ContainsFunc(enabled, func(m client.ModelInfo) bool { return m.ID == curMdl }) {
					model = curMdl
				}
				break
			}
		}
	}
	if selected.Provider == "" {
		for _, p := range h.Providers {
			if !providerReady(p, prefs) {
				continue
			}
			if selected.Provider != "" && p.Provider != cur {
				continue
			}
			enabled := prefs.EnabledModels(p)
			selected = p
			model = enabled.DefaultID()
			if p.Provider == cur {
				if slices.ContainsFunc(enabled, func(m client.ModelInfo) bool { return m.ID == curMdl }) {
					model = curMdl
				}
				break
			}
		}
	}
	if selected.Provider != "" {
		a.provider.Set(string(selected.Provider))
		a.model.Set(model)
		a.normalizePermissionFor(h, selected.Provider, a.activeSess.Peek())
	}
}

func (a *App) providerEnableSig(p client.Provider) *myui.Signal[bool] {
	if sig, ok := a.providerEnableSigs[p]; ok {
		return sig
	}
	sig := myui.NewSignal(a.agentPrefs.Peek().IsProviderEnabled(p))
	a.providerEnableSigs[p] = sig
	return sig
}

func (a *App) modelEnableSig(p client.Provider, model string) *myui.Signal[bool] {
	key := client.ModelPrefKey(p, model)
	if sig, ok := a.modelEnableSigs[key]; ok {
		return sig
	}
	sig := myui.NewSignal(a.agentPrefs.Peek().IsModelEnabled(p, model))
	a.modelEnableSigs[key] = sig
	return sig
}

func (a *App) persistAgentPrefs(host string, next client.AgentPrefs) {
	if host == "" {
		a.setClientErr(client.ErrHostNotFound)
		return
	}
	if st := a.organizations[host]; st != nil {
		o := st.desired()
		o.Agents = protocol.AgentPreferences(next)
		a.writeOrganization(host, st, o)
		a.projectOrganizations()
	} else if _, ok := a.client.(organizationClient); ok {
		a.setClientErr(client.ErrHostOffline)
		return
	} else {
		a.agentPrefs.Set(next)
	}
	if host == a.chatTargetHostPeek().ID {
		a.syncActiveModelAfterPrefChange()
	}
}

func (a *App) setProviderEnabled(p client.Provider, enabled bool) {
	host := a.settingsTargetHostPeek().ID
	prefs := a.agentsForHost(host).Clone()
	if enabled {
		delete(prefs.DisabledProviders, string(p))
	} else {
		prefs.DisabledProviders[string(p)] = true
	}
	if sig, ok := a.providerEnableSigs[p]; ok && sig.Peek() != enabled {
		sig.Set(enabled)
	}
	a.persistAgentPrefs(host, prefs)
}

func (a *App) setModelEnabled(p client.Provider, model string, enabled bool) {
	host := a.settingsTargetHostPeek().ID
	prefs := a.agentsForHost(host).Clone()
	key := client.ModelPrefKey(p, model)
	if enabled {
		delete(prefs.DisabledModels, key)
	} else {
		prefs.DisabledModels[key] = true
	}
	if sig, ok := a.modelEnableSigs[key]; ok && sig.Peek() != enabled {
		sig.Set(enabled)
	}
	a.persistAgentPrefs(host, prefs)
}

func (a *App) toggleFavoriteModel(p client.Provider, model string) {
	host := a.chatTargetHostPeek().ID
	prefs := a.agentsForHost(host).Clone()
	key := client.ModelPrefKey(p, model)
	if prefs.FavoriteModels[key] {
		delete(prefs.FavoriteModels, key)
	} else {
		prefs.FavoriteModels[key] = true
	}
	a.shellApp().persistAgentPrefs(host, prefs)
}

func (a *App) addCustomModel(p client.Provider, raw string) {
	mdl := strings.TrimSpace(raw)
	if mdl == "" {
		return
	}
	host := a.settingsTargetHostPeek().ID
	prefs := a.agentsForHost(host).Clone()
	existing := prefs.CustomModels[string(p)]
	for _, m := range existing {
		if m == mdl {
			a.configNewModel.Set("")
			return
		}
	}
	prefs.CustomModels[string(p)] = append(existing, mdl)
	delete(prefs.DisabledModels, client.ModelPrefKey(p, mdl))
	if sig, ok := a.modelEnableSigs[client.ModelPrefKey(p, mdl)]; ok {
		sig.Set(true)
	}
	a.configNewModel.Set("")
	a.persistAgentPrefs(host, prefs)
}

func (a *App) removeCustomModel(p client.Provider, mdl string) {
	host := a.settingsTargetHostPeek().ID
	prefs := a.agentsForHost(host).Clone()
	list := prefs.CustomModels[string(p)]
	next := make([]string, 0, len(list))
	for _, m := range list {
		if m != mdl {
			next = append(next, m)
		}
	}
	if len(next) == 0 {
		delete(prefs.CustomModels, string(p))
	} else {
		prefs.CustomModels[string(p)] = next
	}
	delete(prefs.DisabledModels, client.ModelPrefKey(p, mdl))
	a.persistAgentPrefs(host, prefs)
}

func (a *App) syncActiveModelAfterPrefChange() {
	h := a.chatTargetHostPeek()
	prefs := a.agentsForHost(h.ID)
	curProv := client.Provider(a.provider.Peek())
	curMdl := a.model.Peek()
	if prefs.IsProviderEnabled(curProv) && (curMdl == "" || prefs.IsModelEnabled(curProv, curMdl)) {
		return
	}
	a.syncDefaultProviderForHost(h)
}

func (a *App) lookupModelInfo(h client.Host, prov client.Provider, modelID string) (client.ModelInfo, bool) {
	cap := h.Capability(prov)
	for _, m := range cap.ModelCatalog {
		if m.ID == modelID {
			return m, true
		}
	}
	return client.ModelInfo{ID: modelID, DisplayName: modelID}, false
}

func (a *App) modelInfoFor(h client.Host, prov client.Provider, modelID string) client.ModelInfo {
	mi, _ := a.lookupModelInfo(h, prov, modelID)
	return mi
}

func (a *App) modelSupportsEffort(h client.Host, prov client.Provider, modelID string) bool {
	cap := h.Capability(prov)
	if !cap.Available {
		return false
	}
	if mi, found := a.lookupModelInfo(h, prov, modelID); found {
		return len(mi.SupportedReasoningEffort) > 0
	}
	return cap.ReasoningEffort
}

func (a *App) effortLevelsFor(h client.Host, prov client.Provider, modelID string) []string {
	if mi, found := a.lookupModelInfo(h, prov, modelID); found {
		if len(mi.SupportedReasoningEffort) == 0 {
			return nil
		}
		return mi.SupportedReasoningEffort
	}
	cap := h.Capability(prov)
	if !cap.ReasoningEffort {
		return nil
	}
	return []string{"low", "medium", "high", "max"}
}

func effortIndexForName(levels []string, name string) int {
	want := strings.ToLower(strings.TrimSpace(name))
	if want == "" {
		return -1
	}
	for i, lvl := range levels {
		if strings.ToLower(strings.TrimSpace(lvl)) == want {
			return i
		}
	}
	return -1
}

// resolveEffortIndexForModel preserves the user's current effort level by name when the new
// model supports it; otherwise applies the model's declared default effort (or high / index 0).
func resolveEffortIndexForModel(levels []string, currentName, defaultName string) int {
	if len(levels) == 0 {
		return 0
	}
	if idx := effortIndexForName(levels, currentName); idx >= 0 {
		return idx
	}
	if idx := effortIndexForName(levels, defaultName); idx >= 0 {
		return idx
	}
	if idx := effortIndexForName(levels, "high"); idx >= 0 {
		return idx
	}
	return 0
}

func effortIndexForLevels(v float64, levels []string) int {
	maxIdx := len(levels) - 1
	if maxIdx < 0 {
		return 0
	}
	i := int(v + 0.5)
	if i < 0 {
		return 0
	}
	if i > maxIdx {
		return maxIdx
	}
	return i
}

func effortValueAt(levels []string, v float64) string {
	if len(levels) == 0 {
		return ""
	}
	return levels[effortIndexForLevels(v, levels)]
}

func (a *App) openProviderConfig(p client.Provider) {
	h := a.settingsTargetHostPeek()
	cap := h.Capability(p)
	a.configBinPath.Set(cap.BinaryPath)
	a.configNewModel.Set("")
	a.configBinSaving.Set(false)
	a.configProviderID.Set(string(p))
}

func (a *App) closeProviderConfig() {
	a.configProviderID.Set("")
	a.configNewModel.Set("")
}

func (a *App) saveProviderBinaryPath(p client.Provider) {
	if a.configBinSaving.Peek() {
		return
	}
	h := a.settingsTargetHostPeek()
	if h.ID == "" {
		a.notifyToast(a.strPeek().NoHostForAgent, "error")
		return
	}
	pm, ok := a.client.(client.ProviderManager)
	if !ok {
		a.notifyToast(a.strPeek().PathSaved, "success")
		return
	}
	binPath := strings.TrimSpace(a.configBinPath.Peek())
	a.configBinSaving.Set(true)
	a.runAsync(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cap, err := pm.ConfigureProvider(ctx, h.ID, p, binPath)
		return func() {
			a.configBinSaving.Set(false)
			if err != nil {
				slog.Warn("configure provider failed", "host", h.ID, "provider", p, "error", err)
				a.notifyToast(formatClientErr(a.strPeek(), err), "error")
				return
			}
			if a.settingsTargetHostPeek().ID == h.ID && a.configProviderID.Peek() == string(p) {
				a.configBinPath.Set(cap.BinaryPath)
			}
			a.notifyToast(a.strPeek().PathSaved, "success")
		}
	})
}

func (a *App) installProviderNow(p client.Provider) {
	if a.installingProvider.Peek() != "" {
		return
	}
	h := a.settingsTargetHostPeek()
	if h.ID == "" || h.ConnState != client.ConnConnected {
		a.notifyToast(a.strPeek().NoHostForAgent, "error")
		return
	}
	pm, ok := a.client.(client.ProviderManager)
	if !ok {
		a.notifyToast(a.strPeek().InstallCommand, "info")
		return
	}
	a.installingProvider.Set(string(p))
	a.runAsync(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		cap, err := pm.InstallProvider(ctx, h.ID, p)
		return func() {
			a.installingProvider.Set("")
			if err != nil {
				slog.Warn("install provider failed", "host", h.ID, "provider", p, "error", err)
				a.notifyToast(formatClientErr(a.strPeek(), err), "error")
				return
			}
			if a.settingsTargetHostPeek().ID == h.ID && a.configProviderID.Peek() == string(p) {
				a.configBinPath.Set(cap.BinaryPath)
			}
			if cap.Available {
				a.notifyToast(providerDisplayName(p)+" "+a.strPeek().ProviderInstalled, "success")
			} else {
				a.notifyToast(a.strPeek().ErrProviderUnavailable, "warning")
			}
		}
	})
}

func (a *App) refreshProvidersNow(hostID string) {
	if hostID == "" || a.refreshingProviders.Peek() {
		return
	}
	pm, ok := a.client.(client.ProviderManager)
	if !ok {
		a.reconnectHost(hostID)
		return
	}
	a.refreshingProviders.Set(true)
	a.runAsync(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := pm.RefreshProviders(ctx, hostID)
		return func() {
			a.refreshingProviders.Set(false)
			if err != nil {
				a.reconnectHost(hostID)
			}
		}
	})
}
