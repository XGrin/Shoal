package ui

import (
	"context"
	"fmt"
	"strings"

	"github.com/XGrin/Shoal/internal/client"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
)

// layoutMode partitions window width into three responsive tiers without branching on GOOS.
type layoutMode int

const (
	layoutDesktop layoutMode = iota // >= 960 DIP
	layoutTablet                    // 640..959 DIP
	layoutMobile                    // < 640 DIP
)

func classifyWidth(w float32) layoutMode {
	switch {
	case w >= 960:
		return layoutDesktop
	case w >= 640:
		return layoutTablet
	default:
		return layoutMobile
	}
}

// transcriptRow wraps a client.Item with per-item signals so streaming deltas and
// tool/approval updates repaint only the affected row.
type transcriptRow struct {
	id       string
	kind     client.ItemKind
	text     *myui.Signal[string]
	done     *myui.Signal[bool]
	tool     *myui.Signal[client.ToolCall]
	hasTool  bool
	expanded *myui.Signal[bool]
	approval *client.Approval
	decision *myui.Signal[client.ApprovalDecision]
	notice   *client.StatusNotice
}

func newTranscriptRow(it client.Item) *transcriptRow {
	r := &transcriptRow{
		id:     it.ID,
		kind:   it.Kind,
		text:   myui.NewSignal(it.Markdown),
		done:   myui.NewSignal(!it.Streaming),
		notice: it.Notice,
	}
	if it.Tool != nil {
		tc := *it.Tool
		r.hasTool = true
		r.tool = myui.NewSignal(tc)
		r.expanded = myui.NewSignal(false)
	}
	if it.Approval != nil {
		ap := *it.Approval
		r.approval = &ap
		r.decision = myui.NewSignal(ap.Decision)
	}
	return r
}

type diffEntry struct {
	file  client.DiffFile
	state *editor.DiffState
}

// Options configures initial UI preferences and optional host platform hooks.
type Options struct {
	Theme ThemeMode
	Lang  Lang
	// PickDirectory optionally opens a native directory picker (injected by desktop main; nil on mobile/tests).
	PickDirectory func() (string, error)
}

// App owns the shared native UI view model backed strictly by client.Client.
type App struct {
	client        client.Client
	pickDirectory func() (string, error)
	ctx           *myui.Context

	// Preferences
	themeMode *myui.Signal[ThemeMode]
	lang      *myui.Signal[Lang]

	// Multi-host & session state
	hosts         *myui.Signal[[]client.Host]
	hostFilter    *myui.Signal[string] // "" = all hosts, or specific hostID
	workspacesByH *myui.Signal[map[string][]client.Workspace]
	sessionsByH   *myui.Signal[map[string][]client.Session]
	activeHost    *myui.Signal[string]
	activeKey     *myui.Signal[client.SessionKey]
	activeSess    *myui.Signal[client.Session]
	activeSeq     int64
	rows          *myui.Signal[[]*transcriptRow]
	rowByID       map[string]*transcriptRow
	hasMoreItems  *myui.Signal[bool]
	diffs         *myui.Signal[[]*diffEntry]
	selectedDif   *myui.Signal[string]
	diffLayout    *myui.Signal[int] // 0 unified, 1 split
	wsPathDraft   *myui.Signal[string]

	// Remote host pairing form & out-of-band certificate verification state
	remoteName        *myui.Signal[string]
	remoteURL         *myui.Signal[string]
	remoteToken       *myui.Signal[string]
	remoteFingerprint *myui.Signal[string]
	pairingBusy       *myui.Signal[bool]
	pairingErr        *myui.Signal[string]
	certPinDrafts     map[string]*myui.Signal[string]
	certPinErrs       map[string]*myui.Signal[string]

	// Composer state
	draft      *myui.Signal[string]
	provider   *myui.Signal[string]
	model      *myui.Signal[string]
	permission *myui.Signal[string]
	composerEl *myui.TextAreaElement

	// Layout & overlays
	sidebarOpen       *myui.Signal[bool]
	inspectorOpen     *myui.Signal[bool]
	inspectorTab      *myui.Signal[int] // 0 Diff, 1 Host
	settingsOpen      *myui.Signal[bool]
	settingsSection   *myui.Signal[int] // 0 Appearance, 1 Hosts, 2 Shortcuts
	mobileInspector   *myui.Signal[bool]
	mobileSettings    *myui.Signal[bool]
	sidebarWidth      *myui.Signal[float32]
	inspectorWidth    *myui.Signal[float32]
	router            *myui.Router
	listEl            *myui.ListElement[*transcriptRow, string]
	unseenSinceScroll *myui.Signal[int]
	bannerErr         *myui.Signal[string]

	// Popover states
	hostFilterOpen *myui.Signal[bool]
	permMenuOpen   *myui.Signal[bool]
	modelMenuOpen  *myui.Signal[bool]

	mdOpts   markdown.Options
	light    *myui.Theme
	dark     *myui.Theme
	unsubEvt func()
}

// NewApp creates a Shoal UI instance wired strictly to c.
func NewApp(c client.Client, opts Options) *App {
	a := &App{
		client:            c,
		pickDirectory:     opts.PickDirectory,
		themeMode:         myui.NewSignal(opts.Theme),
		lang:              myui.NewSignal(opts.Lang),
		hosts:             myui.NewSignalFunc[[]client.Host](nil, nil),
		hostFilter:        myui.NewSignal(""),
		workspacesByH:     myui.NewSignalFunc[map[string][]client.Workspace](nil, nil),
		sessionsByH:       myui.NewSignalFunc[map[string][]client.Session](nil, nil),
		activeHost:        myui.NewSignal(""),
		activeKey:         myui.NewSignal(client.SessionKey{}),
		activeSess:        myui.NewSignalFunc(client.Session{}, nil),
		rows:              myui.NewSignalFunc[[]*transcriptRow](nil, nil),
		rowByID:           make(map[string]*transcriptRow),
		hasMoreItems:      myui.NewSignal(false),
		diffs:             myui.NewSignalFunc[[]*diffEntry](nil, nil),
		selectedDif:       myui.NewSignal(""),
		diffLayout:        myui.NewSignal(0),
		wsPathDraft:       myui.NewSignal(""),
		remoteName:        myui.NewSignal(""),
		remoteURL:         myui.NewSignal(""),
		remoteToken:       myui.NewSignal(""),
		remoteFingerprint: myui.NewSignal(""),
		pairingBusy:       myui.NewSignal(false),
		pairingErr:        myui.NewSignal(""),
		certPinDrafts:     make(map[string]*myui.Signal[string]),
		certPinErrs:       make(map[string]*myui.Signal[string]),
		draft:             myui.NewSignal(""),
		provider:          myui.NewSignal(string(client.ProviderClaude)),
		model:             myui.NewSignal("claude-sonnet-4.6"),
		permission:        myui.NewSignal(string(client.PermAsk)),
		sidebarOpen:       myui.NewSignal(true),
		inspectorOpen:     myui.NewSignal(false),
		inspectorTab:      myui.NewSignal(0),
		settingsOpen:      myui.NewSignal(false),
		settingsSection:   myui.NewSignal(0),
		mobileInspector:   myui.NewSignal(false),
		mobileSettings:    myui.NewSignal(false),
		sidebarWidth:      myui.NewSignal[float32](252),
		inspectorWidth:    myui.NewSignal[float32](368),
		router:            myui.NewRouter("/hosts"),
		unseenSinceScroll: myui.NewSignal(0),
		bannerErr:         myui.NewSignal(""),
		hostFilterOpen:    myui.NewSignal(false),
		permMenuOpen:      myui.NewSignal(false),
		modelMenuOpen:     myui.NewSignal(false),
		light:             LightTheme(),
		dark:              DarkTheme(),
	}

	// External Markdown never auto-loads remote images (LoadImage stays nil)
	// and links are intercepted safely without auto-executing.
	a.mdOpts = markdown.Options{
		WrapCode: true,
		Reveal:   &markdown.Reveal{Unit: markdown.ByWord},
		OnLink: func(url string) {
			cp := stringsFor(a.lang.Peek())
			a.bannerErr.Set(cp.LinkBlockedNotice + url)
			if a.ctx != nil {
				a.ctx.Toast(cp.LinkBlockedNotice + url)
			}
		},
	}

	a.refreshDirectory()
	hosts := a.hosts.Peek()
	if len(hosts) > 0 {
		sMap := a.sessionsByH.Peek()
		if ss := sMap[hosts[0].ID]; len(ss) > 0 {
			a.selectSession(ss[0].Key(), false)
		} else {
			a.activeHost.Set(hosts[0].ID)
			a.syncDefaultProviderForHost(hosts[0])
		}
	}
	return a
}

func (a *App) supportsConnSimulation() bool {
	sim, ok := a.client.(client.ConnStateSimulator)
	return ok && sim.SupportsConnSimulation()
}

func (a *App) syncDefaultProviderForHost(h client.Host) {
	if len(h.Providers) == 0 {
		return
	}
	cur := client.Provider(a.provider.Peek())
	for _, p := range h.Providers {
		if p.Provider == cur && p.Available {
			if a.model.Peek() == "" && len(p.Models) > 0 {
				a.model.Set(p.Models[0])
			}
			return
		}
	}
	for _, p := range h.Providers {
		if p.Available {
			a.provider.Set(string(p.Provider))
			if len(p.Models) > 0 {
				a.model.Set(p.Models[0])
			} else {
				a.model.Set("")
			}
			return
		}
	}
}

func (a *App) refreshDirectory() {
	hosts := a.client.Hosts()
	wsMap := make(map[string][]client.Workspace, len(hosts))
	sessMap := make(map[string][]client.Session, len(hosts))
	for _, h := range hosts {
		wsMap[h.ID] = a.client.Workspaces(h.ID)
		sessMap[h.ID] = a.client.Sessions(h.ID, "")
	}
	a.hosts.Set(hosts)
	a.workspacesByH.Set(wsMap)
	a.sessionsByH.Set(sessMap)
}

func (a *App) str() copySet {
	return stringsFor(a.lang.Get())
}

func (a *App) strPeek() copySet {
	return stringsFor(a.lang.Peek())
}

func (a *App) currentHost() client.Host {
	id := a.activeHost.Get()
	for _, h := range a.hosts.Get() {
		if h.ID == id {
			return h
		}
	}
	return client.Host{}
}

func (a *App) currentHostPeek() client.Host {
	id := a.activeHost.Peek()
	for _, h := range a.hosts.Peek() {
		if h.ID == id {
			return h
		}
	}
	return client.Host{}
}

func (a *App) workspaceFor(hostID, wsID string) client.Workspace {
	for _, ws := range a.workspacesByH.Get()[hostID] {
		if ws.ID == wsID {
			return ws
		}
	}
	return client.Workspace{}
}

func (a *App) currentWorkspace() client.Workspace {
	sess := a.activeSess.Get()
	return a.workspaceFor(sess.HostID, sess.WorkspaceID)
}

func (a *App) pendingApproval() *transcriptRow {
	for _, r := range a.rows.Get() {
		if r.kind == client.ItemApproval && r.approval != nil && r.decision != nil && r.decision.Get() == client.ApprovalPending {
			return r
		}
	}
	return nil
}

func (a *App) pendingApprovalPeek() *transcriptRow {
	for _, r := range a.rows.Peek() {
		if r.kind == client.ItemApproval && r.approval != nil && r.decision != nil && r.decision.Peek() == client.ApprovalPending {
			return r
		}
	}
	return nil
}

func (a *App) setClientErr(err error) {
	if err == nil {
		a.bannerErr.Set("")
		return
	}
	a.bannerErr.Set(formatClientErr(a.strPeek(), err))
}

func (a *App) setDiffLayout(layoutIdx int) {
	layout := editor.DiffUnified
	if layoutIdx == 1 {
		layout = editor.DiffSplit
	}
	for _, e := range a.diffs.Peek() {
		if e != nil && e.state != nil {
			e.state.Layout = layout
		}
	}
	a.diffLayout.Set(layoutIdx)
}

// selectSession loads a specific (hostID, sessionID) pair while preserving the previous draft.
func (a *App) selectSession(key client.SessionKey, pushMobile bool) {
	if prev := a.activeKey.Peek(); prev.SessionID != "" && prev != key {
		a.client.SaveDraft(prev, a.draft.Peek())
	}
	sess, items, diffs, err := a.client.SessionDetail(key)
	if err != nil {
		a.setClientErr(err)
		return
	}
	a.bannerErr.Set("")
	a.settingsOpen.Set(false)
	a.activeHost.Set(key.HostID)
	a.activeKey.Set(key)
	a.activeSess.Set(sess)
	a.draft.Set(sess.Draft)
	if sess.Provider != "" {
		a.provider.Set(string(sess.Provider))
	}
	if sess.Model != "" {
		a.model.Set(sess.Model)
	} else {
		a.syncDefaultProviderForHost(a.currentHostPeek())
	}
	if sess.PermissionMode != "" {
		a.permission.Set(string(sess.PermissionMode))
	}
	a.unseenSinceScroll.Set(0)
	a.activeSeq = a.client.SessionSeq(key)
	a.hasMoreItems.Set(a.client.SessionHasMore(key))

	rows := make([]*transcriptRow, len(items))
	byID := make(map[string]*transcriptRow, len(items))
	for i, it := range items {
		r := newTranscriptRow(it)
		rows[i] = r
		byID[r.id] = r
	}
	a.rowByID = byID
	a.rows.Set(rows)

	diffEntries := make([]*diffEntry, len(diffs))
	for i, df := range diffs {
		diffEntries[i] = buildDiffEntry(df, a.diffLayout.Peek())
	}
	a.diffs.Set(diffEntries)
	if len(diffEntries) > 0 {
		a.selectedDif.Set(diffEntries[0].file.Path)
	} else {
		a.selectedDif.Set("")
	}

	target := fmt.Sprintf("/session/%s/%s", key.HostID, key.SessionID)
	if pushMobile {
		if a.router.Path() != target {
			a.router.Push(target)
		}
	} else if strings.HasPrefix(a.router.Path(), "/session/") && a.router.Path() != target {
		// Keep mobile router aligned with desktop/tablet selection so narrowing the window
		// never reverts to a stale session route.
		a.router.Replace(target)
	}
}

func buildDiffEntry(df client.DiffFile, layoutIdx int) *diffEntry {
	oldBuf := editor.NewBuffer(df.OldText)
	newBuf := editor.NewBuffer(df.NewText)
	lang := editor.LanguageForText(df.Path, df.NewText)
	if lang == nil {
		lang = editor.LanguageForText(df.Path, df.OldText)
	}
	oldBuf.SetLanguage(lang)
	newBuf.SetLanguage(lang)
	layout := editor.DiffUnified
	if layoutIdx == 1 {
		layout = editor.DiffSplit
	}
	return &diffEntry{
		file: df,
		state: &editor.DiffState{
			Old:          oldBuf,
			New:          newBuf,
			Layout:       layout,
			Wrap:         true,
			ContextLines: 3,
			Indicators:   editor.DiffBars,
		},
	}
}

func (a *App) createSession(hostID, workspaceID string, pushMobile bool) {
	if hostID == "" {
		hostID = a.activeHost.Peek()
	}
	if hostID == "" {
		if hs := a.hosts.Peek(); len(hs) > 0 {
			hostID = hs[0].ID
		}
	}
	if workspaceID == "" {
		if ws := a.workspacesByH.Peek()[hostID]; len(ws) > 0 {
			workspaceID = ws[0].ID
		}
	}
	if workspaceID == "" {
		if a.pickDirectory != nil {
			a.pickAndAddWorkspace(hostID, true, pushMobile)
			return
		}
		a.setClientErr(client.ErrWorkspaceRequired)
		return
	}
	a.syncDefaultProviderForHost(a.hostByIDPeek(hostID))
	prov := client.Provider(a.provider.Peek())
	sess, err := a.client.CreateSession(context.Background(), hostID, workspaceID, prov, a.model.Peek())
	if err != nil {
		a.setClientErr(err)
		return
	}
	a.refreshDirectory()
	a.selectSession(sess.Key(), pushMobile)
	if a.composerEl != nil && a.composerEl.Valid() {
		a.composerEl.Focus()
	}
}

func (a *App) hostByIDPeek(hostID string) client.Host {
	for _, h := range a.hosts.Peek() {
		if h.ID == hostID {
			return h
		}
	}
	return client.Host{}
}

func (a *App) pickAndAddWorkspace(hostID string, autoCreateSession, pushMobile bool) {
	if hostID == "" {
		hostID = a.activeHost.Peek()
	}
	if a.pickDirectory == nil {
		a.settingsSection.Set(1)
		a.settingsOpen.Set(true)
		return
	}
	picker := a.pickDirectory
	go func() {
		dir, err := picker()
		if err != nil || strings.TrimSpace(dir) == "" {
			return
		}
		if a.ctx != nil {
			a.ctx.Post(func() {
				a.addWorkspacePath(hostID, dir, autoCreateSession, pushMobile)
			})
		}
	}()
}

func (a *App) addWorkspacePath(hostID, rootPath string, autoCreateSession, pushMobile bool) {
	if hostID == "" {
		hostID = a.activeHost.Peek()
	}
	rootPath = strings.TrimSpace(rootPath)
	if rootPath == "" {
		return
	}
	ws, err := a.client.AddWorkspace(context.Background(), hostID, "", rootPath)
	if err != nil {
		a.setClientErr(err)
		return
	}
	a.bannerErr.Set("")
	a.wsPathDraft.Set("")
	a.refreshDirectory()
	if autoCreateSession || a.activeKey.Peek().SessionID == "" {
		a.createSession(hostID, ws.ID, pushMobile)
	}
}

func (a *App) removeWorkspace(hostID, workspaceID string) {
	if err := a.client.RemoveWorkspace(context.Background(), hostID, workspaceID); err != nil {
		a.setClientErr(err)
		return
	}
	a.bannerErr.Set("")
	a.refreshDirectory()
}

func (a *App) loadEarlierItems() {
	key := a.activeKey.Peek()
	if key.SessionID == "" {
		return
	}
	earlier, hasMore, err := a.client.LoadEarlierItems(context.Background(), key)
	if err != nil {
		a.setClientErr(err)
		return
	}
	a.hasMoreItems.Set(hasMore)
	if len(earlier) == 0 {
		return
	}
	prepended := make([]*transcriptRow, 0, len(earlier))
	for _, it := range earlier {
		if _, exists := a.rowByID[it.ID]; exists {
			continue
		}
		r := newTranscriptRow(it)
		a.rowByID[r.id] = r
		prepended = append(prepended, r)
	}
	if len(prepended) > 0 {
		a.rows.Update(func(prev []*transcriptRow) []*transcriptRow {
			out := make([]*transcriptRow, 0, len(prepended)+len(prev))
			out = append(out, prepended...)
			out = append(out, prev...)
			return out
		})
	}
}

func (a *App) sendMessage() {
	if a.composerEl != nil && a.composerEl.Valid() && a.composerEl.Composing() {
		return
	}
	text := strings.TrimSpace(a.draft.Peek())
	if text == "" {
		return
	}
	key := a.activeKey.Peek()
	if key.SessionID == "" {
		return
	}
	opts := client.SendOptions{
		Provider:       client.Provider(a.provider.Peek()),
		Model:          a.model.Peek(),
		PermissionMode: client.PermissionMode(a.permission.Peek()),
	}
	if err := a.client.SendMessage(context.Background(), key, text, opts); err != nil {
		a.setClientErr(err)
		return
	}
	a.bannerErr.Set("")
	a.draft.Set("")
	a.unseenSinceScroll.Set(0)
	if a.listEl != nil && a.listEl.Valid() {
		a.listEl.ScrollToEnd()
	}
}

func (a *App) cancelTurn() {
	key := a.activeKey.Peek()
	if key.SessionID == "" {
		return
	}
	if err := a.client.CancelTurn(context.Background(), key); err != nil {
		a.setClientErr(err)
	}
}

func (a *App) resolveApproval(approvalID string, approve bool) {
	key := a.activeKey.Peek()
	if key.SessionID == "" {
		return
	}
	if err := a.client.ResolveApproval(context.Background(), key, approvalID, approve); err != nil {
		a.setClientErr(err)
		return
	}
	a.bannerErr.Set("")
}

func (a *App) reconnectHost(hostID string) {
	if hostID == "" {
		return
	}
	if h := a.hostByIDPeek(hostID); h.ConnState == client.ConnConnecting || h.ConnState == client.ConnReconnecting {
		return
	}
	if a.supportsConnSimulation() || a.ctx == nil {
		if err := a.client.ReconnectHost(context.Background(), hostID); err != nil {
			a.setClientErr(err)
			return
		}
		a.bannerErr.Set("")
		return
	}
	// Run live network/daemon reconnect off the UI thread so the native window stays responsive.
	go func() {
		err := a.client.ReconnectHost(context.Background(), hostID)
		if a.ctx != nil {
			a.ctx.Post(func() {
				if err != nil {
					a.setClientErr(err)
					return
				}
				a.bannerErr.Set("")
			})
		}
	}()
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

func (a *App) openHostSettings(mode layoutMode) {
	if mode == layoutMobile {
		a.mobileSettings.Set(true)
		return
	}
	a.settingsSection.Set(1)
	a.settingsOpen.Set(true)
}

func (a *App) clearActiveSession() {
	a.activeKey.Set(client.SessionKey{})
	a.activeSess.Set(client.Session{})
	a.activeSeq = 0
	a.draft.Set("")
	a.rowByID = make(map[string]*transcriptRow)
	a.rows.Set(nil)
	a.hasMoreItems.Set(false)
	a.diffs.Set(nil)
	a.selectedDif.Set("")
	a.unseenSinceScroll.Set(0)
	if a.router != nil && strings.HasPrefix(a.router.Path(), "/session/") {
		a.router.Replace("/hosts")
	}
}

func normalizeUIFingerprint(fp string) string {
	s := strings.TrimSpace(strings.ToLower(fp))
	s = strings.TrimPrefix(s, "sha256:")
	return strings.ReplaceAll(s, ":", "")
}

func (a *App) addRemoteHost() {
	mgr, ok := a.client.(client.RemoteHostManager)
	if !ok || a.pairingBusy.Peek() {
		return
	}
	req := client.RemoteHostRequest{
		Name:            strings.TrimSpace(a.remoteName.Peek()),
		URL:             strings.TrimSpace(a.remoteURL.Peek()),
		Token:           strings.TrimSpace(a.remoteToken.Peek()),
		CertFingerprint: strings.TrimSpace(a.remoteFingerprint.Peek()),
	}
	if req.URL == "" || req.Token == "" {
		a.pairingErr.Set(a.strPeek().PairingFieldsRequired)
		return
	}
	a.pairingBusy.Set(true)
	a.pairingErr.Set("")
	a.bannerErr.Set("")

	finish := func(h client.Host, err error) {
		a.pairingBusy.Set(false)
		if err != nil {
			msg := formatClientErr(a.strPeek(), err)
			a.pairingErr.Set(msg)
			return
		}
		// Clear sensitive bearer token immediately from UI memory after successful pairing.
		a.remoteName.Set("")
		a.remoteURL.Set("")
		a.remoteToken.Set("")
		a.remoteFingerprint.Set("")
		a.pairingErr.Set("")
		a.bannerErr.Set("")
		a.refreshDirectory()
		if a.activeHost.Peek() == "" {
			a.activeHost.Set(h.ID)
		}
		if h.SessionOnlyToken {
			a.bannerErr.Set(a.strPeek().SessionOnlyTokenNote)
		}
	}

	if a.ctx == nil {
		h, err := mgr.AddRemoteHost(context.Background(), req)
		finish(h, err)
		return
	}
	go func() {
		h, err := mgr.AddRemoteHost(context.Background(), req)
		if a.ctx != nil {
			a.ctx.Post(func() { finish(h, err) })
		}
	}()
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
	delete(a.certPinDrafts, hostID)
	delete(a.certPinErrs, hostID)
	a.bannerErr.Set("")
	if a.hostFilter.Peek() == hostID {
		a.hostFilter.Set("")
	}
	a.refreshDirectory()

	removedActive := a.activeHost.Peek() == hostID || a.activeKey.Peek().HostID == hostID
	if a.router != nil && strings.HasPrefix(a.router.Path(), "/session/"+hostID+"/") {
		a.router.Replace("/hosts")
	}
	if !removedActive {
		return
	}
	if hs := a.hosts.Peek(); len(hs) > 0 {
		next := hs[0]
		a.activeHost.Set(next.ID)
		a.syncDefaultProviderForHost(next)
		if ss := a.sessionsByH.Peek()[next.ID]; len(ss) > 0 {
			a.selectSession(ss[0].Key(), false)
		} else {
			a.clearActiveSession()
		}
	} else {
		a.activeHost.Set("")
		a.clearActiveSession()
	}
}

// confirmHostCertPin updates a host's pinned certificate ONLY after the user enters
// an out-of-band verified fingerprint that matches the observed peer certificate.
func (a *App) confirmHostCertPin(hostID string) {
	mgr, ok := a.client.(client.RemoteHostManager)
	if !ok || hostID == "" {
		return
	}
	h := a.hostByIDPeek(hostID)
	draftSig := a.certPinDraftFor(hostID)
	errSig := a.certPinErrFor(hostID)
	typed := strings.TrimSpace(draftSig.Peek())
	if typed == "" || h.ObservedCertFingerprint == "" ||
		normalizeUIFingerprint(typed) != normalizeUIFingerprint(h.ObservedCertFingerprint) {
		errSig.Set(a.strPeek().CertPinMismatchErr)
		return
	}
	errSig.Set("")
	finish := func(err error) {
		if err != nil {
			errSig.Set(formatClientErr(a.strPeek(), err))
			return
		}
		draftSig.Set("")
		errSig.Set("")
		a.bannerErr.Set("")
	}
	if a.ctx == nil {
		finish(mgr.UpdateHostCertPin(context.Background(), hostID, typed))
		return
	}
	go func() {
		err := mgr.UpdateHostCertPin(context.Background(), hostID, typed)
		if a.ctx != nil {
			a.ctx.Post(func() { finish(err) })
		}
	}()
}

func (a *App) setHostState(hostID string, state client.ConnState, errMsg string) {
	if err := a.client.SetHostConnState(hostID, state, errMsg); err != nil {
		a.setClientErr(err)
	}
}

func (a *App) applyEvent(ev client.Event) {
	switch ev.Kind {
	case client.EventHostChanged:
		a.refreshDirectory()
		if a.activeKey.Peek().SessionID == "" {
			if ss := a.sessionsByH.Peek()[ev.HostID]; len(ss) > 0 {
				a.selectSession(ss[0].Key(), false)
			} else if ev.Host != nil && (a.activeHost.Peek() == "" || a.activeHost.Peek() == ev.HostID) {
				a.activeHost.Set(ev.HostID)
				a.syncDefaultProviderForHost(*ev.Host)
			}
		} else if ev.Host != nil && ev.HostID == a.activeHost.Peek() {
			a.syncDefaultProviderForHost(*ev.Host)
		}

	case client.EventSessionUpdated:
		a.refreshDirectory()
		if cur := a.activeKey.Peek(); ev.HostID == cur.HostID && ev.SessionID == cur.SessionID && ev.Session != nil {
			a.activeSess.Set(*ev.Session)
		}

	case client.EventSessionReloaded:
		a.refreshDirectory()
		cur := a.activeKey.Peek()
		if ev.HostID != cur.HostID || ev.SessionID != cur.SessionID {
			return
		}
		sess, items, _, err := a.client.SessionDetail(cur)
		if err != nil {
			return
		}
		a.activeSess.Set(sess)
		a.activeSeq = a.client.SessionSeq(cur)
		a.hasMoreItems.Set(a.client.SessionHasMore(cur))
		// Update existing rows in place so expanded tool panels and scroll anchors survive resync.
		rows := make([]*transcriptRow, len(items))
		byID := make(map[string]*transcriptRow, len(items))
		for i, it := range items {
			if existing, ok := a.rowByID[it.ID]; ok {
				existing.text.Set(it.Markdown)
				existing.done.Set(!it.Streaming)
				if it.Tool != nil && existing.hasTool && existing.tool != nil {
					existing.tool.Set(*it.Tool)
				}
				if it.Approval != nil && existing.decision != nil {
					existing.decision.Set(it.Approval.Decision)
				}
				rows[i] = existing
				byID[it.ID] = existing
				continue
			}
			r := newTranscriptRow(it)
			rows[i] = r
			byID[r.id] = r
		}
		a.rowByID = byID
		a.rows.Set(rows)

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
		a.rowByID[r.id] = r
		a.rows.Update(func(prev []*transcriptRow) []*transcriptRow {
			return append(prev, r)
		})
		if a.listEl != nil && a.listEl.Valid() && !a.listEl.AtEnd() {
			a.unseenSinceScroll.Update(func(n int) int { return n + 1 })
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
			r.text.Set(ev.Item.Markdown)
			r.done.Set(!ev.Item.Streaming)
			if ev.Item.Tool != nil && r.hasTool && r.tool != nil {
				r.tool.Set(*ev.Item.Tool)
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
			r.decision.Set(ev.Item.Approval.Decision)
		}
	}
}
