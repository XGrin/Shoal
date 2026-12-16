package ui

import (
	"bytes"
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
	s "github.com/egoist/mygo/style"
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
	live        bool
	createdAt   time.Time
	turnID      string
	id          string
	kind        client.ItemKind
	text        *myui.Signal[string]
	done        *myui.Signal[bool]
	attachments []string
	tool        *myui.Signal[client.ToolCall]
	expanded    *myui.Signal[bool]
	approval    *client.Approval
	decision    *myui.Signal[client.ApprovalDecision]
	notice      *myui.Signal[client.StatusNotice]
	delegation  bool
	group       *activityGroup
	delGroup    *delegationGroup
	measuredH   float32
	listRowEl   myui.Element
}

// Only the active turn still produces text. The Engine keeps a reply stopped by the
// user marked streaming, so a row settles by turn rather than by session state.
func transcriptItemDone(sess client.Session, it client.Item) bool {
	return !it.Streaming || it.TurnID != sess.ActiveTurnID
}

func newTranscriptRow(it client.Item) *transcriptRow {
	r := &transcriptRow{
		turnID: it.TurnID, createdAt: it.CreatedAt,
		id:          it.ID,
		kind:        it.Kind,
		text:        myui.NewSignal(it.Markdown),
		done:        myui.NewSignal(!it.Streaming),
		attachments: it.Attachments,
	}
	if it.Notice != nil {
		r.notice = myui.NewSignal(*it.Notice)
		r.delegation = it.Notice.ChildSessionID != ""
	}
	if it.Kind == client.ItemThinking || it.Kind == client.ItemToolCall || it.Kind == client.ItemUserMessage {
		r.expanded = myui.NewSignal(false)
	}
	if it.Tool != nil {
		r.tool = myui.NewSignal(*it.Tool)
	}
	if it.Approval != nil {
		ap := *it.Approval
		r.approval = &ap
		r.decision = myui.NewSignal(ap.Decision)
	}
	return r
}

type activityDisclosure uint8

const (
	activityAutomatic activityDisclosure = iota
	activityExpanded
	activityCollapsed
)

type activityGroup struct {
	folding      *myui.Signal[bool]
	stopFold     func()
	animateEnter bool
	stopEnter    func()
	header       *transcriptRow
	members      *myui.Signal[[]*transcriptRow]
	choice       *myui.Signal[activityDisclosure]
}

type delegationGroup struct {
	id      string
	turnID  string
	open    *myui.Signal[bool]
	members *myui.Signal[[]*transcriptRow]
	header  *transcriptRow
}

func (g *activityGroup) open(sess client.Session) bool {
	switch g.choice.Get() {
	case activityExpanded:
		return true
	case activityCollapsed:
		return false
	default:
		return g.header.belongsToActiveTurn(sess) &&
			(sess.State == client.SessionRunning || sess.State == client.SessionWaitingApproval)
	}
}

func (r *transcriptRow) belongsToActiveTurn(sess client.Session) bool {
	return r.turnID != "" && r.turnID == sess.ActiveTurnID
}

func (r *transcriptRow) isActivity() bool {
	return r.kind == client.ItemThinking || (r.kind == client.ItemToolCall && r.tool != nil)
}

// updateTool reports when a tool becomes renderable or its delegation visibility changes.
func (r *transcriptRow) updateTool(tool *client.ToolCall) bool {
	if tool == nil {
		return false
	}
	if r.tool == nil {
		r.tool = myui.NewSignal(*tool)
		return true
	}
	wasHiddenDeleg := isCompletedDelegationCall(r.tool.Peek())
	r.tool.Set(*tool)
	return wasHiddenDeleg != isCompletedDelegationCall(*tool)
}

type diffEntry struct {
	file  client.DiffFile
	state *editor.DiffState
}

// Options configures initial UI preferences and optional host platform hooks.
type Options struct {
	PictureStore *client.PictureStore
	Theme        ThemeMode
	Lang         Lang
	// Native file actions are supplied by the platform entry point.
	SaveAttachment func(protocol.Attachment) (bool, error)
	OpenAttachment func(protocol.Attachment) error
	// RevealPath selects a local path in the file manager; OpenPath opens it
	// with its default app. Both act on this device, for a local Engine's files.
	RevealPath    func(string)
	OpenPath      func(string) error
	PickFiles     func() ([]string, error)
	PickDirectory func() (string, error)
	// OnThemeChange optionally syncs OS window chrome appearance (e.g. mygo.Theme.SetSource).
	OnThemeChange func(ThemeMode)
	// GetLocalEnginePrefs / SetLocalEnginePrefs persist desktop-only local Engine lifecycle switches.
	GetLocalEnginePrefs func() client.LocalEnginePrefs
	SetLocalEnginePrefs func(client.LocalEnginePrefs) error
	// GetAgentPrefs / SetAgentPrefs persist Agent/model enablement and custom models.
	GetAgentPrefs func() client.AgentPrefs
	SetAgentPrefs func(client.AgentPrefs) error
	SidebarStore  *client.PrefsStore
	// GetInputPrefs / SetInputPrefs persist composer Enter-to-send behavior.
	GetInputPrefs func() client.InputPrefs
	SetInputPrefs func(client.InputPrefs) error
	// GetLastSession / SetLastSession persist the last opened session across restarts.
	GetLastSession func() client.SessionKey
	SetLastSession func(client.SessionKey) error
	// StartLocalEngine / StopLocalEngine control the bundled desktop local Engine on demand.
	StartLocalEngine func(context.Context) error
	StopLocalEngine  func(context.Context) error
}

// App owns the shared native UI view model backed strictly by client.Client.
type App struct {
	mainPane            myui.Element
	visibleLane         *App
	lane                *conversationLane
	pictureStore        *client.PictureStore
	client              client.Client
	compose             composerState
	pickFiles           func() ([]string, error)
	pickDirectory       func() (string, error)
	saveAttachment      func(protocol.Attachment) (bool, error)
	openAttachment      func(protocol.Attachment) error
	revealPath          func(string)
	openPath            func(string) error
	onThemeChange       func(ThemeMode)
	getLocalEnginePrefs func() client.LocalEnginePrefs
	setLocalEnginePrefs func(client.LocalEnginePrefs) error
	getAgentPrefs       func() client.AgentPrefs
	setAgentPrefs       func(client.AgentPrefs) error
	getInputPrefs       func() client.InputPrefs
	setInputPrefs       func(client.InputPrefs) error
	setLastSession      func(client.SessionKey) error
	startLocalEngine    func(context.Context) error
	stopLocalEngine     func(context.Context) error
	ctx                 *myui.Context

	// Preferences
	themeMode            *myui.Signal[ThemeMode]
	lang                 *myui.Signal[Lang]
	enterToSend          *myui.Signal[bool]
	lastSavedEnterToSend bool
	localAutoStart       *myui.Signal[bool]
	localStopOnExit      *myui.Signal[bool]
	localEngineBusy      *myui.Signal[bool]
	lastSavedEngPrefs    client.LocalEnginePrefs
	agentPrefs           *myui.Signal[client.AgentPrefs]
	providerEnableSigs   map[client.Provider]*myui.Signal[bool]
	modelEnableSigs      map[string]*myui.Signal[bool]

	// Multi-host & session state
	hosts                 *myui.Signal[[]client.Host]
	hostFilter            *myui.Signal[string] // "" = all hosts, or specific hostID
	workspacesByH         *myui.Signal[map[string][]client.Workspace]
	sessionsByH           *myui.Signal[map[string][]client.Session]
	activeHost            *myui.Signal[string]
	settingsHost          *myui.Signal[string] // independent host selector scoped strictly to Settings -> Agent / Workspaces
	draftWorkspaceID      *myui.Signal[string] // target workspace when composing an ephemeral new session
	draftLocation         *myui.Signal[client.SessionLocation]
	locationMenuOpen      *myui.Signal[bool]
	preparingLocation     *myui.Signal[bool]
	creatingSessions      map[sessionCreationTarget]bool
	creatingRevision      *myui.Signal[int]
	draftGeneration       uint64
	activeKey             *myui.Signal[client.SessionKey]
	activeSess            *myui.Signal[client.Session]
	activeSeq             int64
	rows                  *myui.Signal[[]*transcriptRow]
	rowByID               map[string]*transcriptRow
	activityGroups        map[string]*activityGroup
	delegationGroups      map[string]*delegationGroup
	locateGen             uint64
	loadEarlierRow        *transcriptRow
	pendingThinkRow       *transcriptRow
	runwayRow             *transcriptRow
	pendingRiseKey        client.SessionKey
	pendingRisePrevUserID string
	riseGlidePending      string
	riseGliding           *myui.Signal[bool]
	riseGlideCancel       func()
	risenPromptID         *myui.Signal[string]
	risenContentH         *myui.Signal[float32]
	foldTailActive        *myui.Signal[bool]
	foldTailOwner         *struct{}
	foldTailAdjust        func(delta float32, anim myui.Animation)
	foldTailConsume       func(growth float32)
	foldTailClear         func()
	holdPlaceFor          func(time.Duration)
	stopHoldPlace         func()
	lastLogicalH          float32
	turnObservedAt        *myui.Signal[time.Time]
	hasMoreItems          *myui.Signal[bool]
	loadingEarlier        *myui.Signal[bool]
	loadingEarlierGen     uint64
	diffs                 *myui.Signal[[]*diffEntry]
	selectedDif           *myui.Signal[string]
	diffLayout            *myui.Signal[int] // 0 unified, 1 split
	wsPathDraft           *myui.Signal[string]

	// Remote host pairing form & out-of-band certificate verification state
	pairingMode         *myui.Signal[int] // 0=Pairing Code, 1=Manual
	pairingCodeDraft    *myui.Signal[string]
	pairingAddrDraft    *myui.Signal[string]
	showManualPin       *myui.Signal[bool]
	remoteName          *myui.Signal[string]
	remoteURL           *myui.Signal[string]
	remoteToken         *myui.Signal[string]
	remoteFingerprint   *myui.Signal[string]
	pairingBusy         *myui.Signal[bool]
	pairingErr          *myui.Signal[string]
	certPinDrafts       map[string]*myui.Signal[string]
	certPinErrs         map[string]*myui.Signal[string]
	renamingHostID      *myui.Signal[string]
	removingHostID      *myui.Signal[string]
	renameHostDraft     *myui.Signal[string]
	projectSearch       *myui.Signal[string]
	renamingProjectKey  *myui.Signal[string]
	renameProjectDraft  *myui.Signal[string]
	removingProject     *myui.Signal[projectRemoveTarget]
	removingProjectBusy *myui.Signal[bool]
	iconPickingProject  *myui.Signal[projectIconTarget]
	projectTrustAsk     *myui.Signal[projectTrustAsk]
	seenErrorSessions   map[client.SessionKey]sessionErrorMark

	// Local host sharing & pairing code state
	sharingLoadedHost   string
	sharingBusy         *myui.Signal[bool]
	sharingEnabled      *myui.Signal[bool]
	sharingState        *myui.Signal[client.RemoteAccessState]
	sharingCode         *myui.Signal[string]
	sharingCreds        *myui.Signal[[]client.PairedCredential]
	sharingErr          *myui.Signal[string]
	pairingDialogHostID *myui.Signal[string]
	sharingDeviceLabel  *myui.Signal[string]

	// Composer state
	draft             *myui.Signal[string]
	provider          *myui.Signal[string]
	model             *myui.Signal[string]
	permission        *myui.Signal[string]
	reasoningEffort   *myui.Signal[float64] // 0=Low, 1=Medium, 2=High, 3=Max (driven by ui.SliderBase)
	modelListExpanded *myui.Signal[bool]
	modelPickerTab    *myui.Signal[string] // "favorites" or provider id ("codex", "pi", "claude")
	modelSearchQuery  *myui.Signal[string]
	composerEl        *myui.TextAreaElement

	// Settings Providers detail selection, install state & config modal state
	selectedProvider    *myui.Signal[string]
	copiedCmdNotice     *myui.Signal[string]
	installingProvider  *myui.Signal[string]
	refreshingProviders *myui.Signal[bool]
	configProviderID    *myui.Signal[string]
	configBinPath       *myui.Signal[string]
	configBinSaving     *myui.Signal[bool]
	configNewModel      *myui.Signal[string]

	// Command & Project Picker palette state
	paletteOpen       *myui.Signal[bool]
	paletteMode       *myui.Signal[int] // 0=Search/Commands, 1=Project Picker
	paletteQuery      *myui.Signal[string]
	paletteScope      *myui.Signal[int] // 0=All, 1=Sessions, 2=Projects, 3=Commands, 4=Settings
	pickerHostID      *myui.Signal[string]
	pickerAutoSession bool
	pickerPushMobile  bool
	settingsSearch    *myui.Signal[string]
	remoteAddFormOpen *myui.Signal[bool]

	// Layout & overlays
	sidebarOpen                 *myui.Signal[bool]
	sectionEditing              *myui.Signal[string]
	sectionEditName             *myui.Signal[string]
	sectionEditFresh            bool
	sessionRenaming             *myui.Signal[client.SessionKey]
	sessionRenameDraft          *myui.Signal[string]
	sessionRenameFresh          bool
	sidebarPrefs                *myui.Signal[client.SidebarPrefs]
	activityRecentSig           *myui.Signal[bool]
	activityWorkingSig          *myui.Signal[bool]
	organizations               map[string]*organizationState
	legacySidebar               client.SidebarPrefs
	githubCache                 *client.GitHubStatusCache
	sidebarStore                *client.PrefsStore
	sidebarWrite                chan error
	sidebarPending              bool
	sidebarSaved                client.SidebarPrefs
	sidebarStepping             bool
	autoSelecting               bool
	pendingRestore              client.SessionKey
	lastSessionMu               sync.Mutex
	lastSavedSession            client.SessionKey
	lastSessionTarget           client.SessionKey
	lastSessionPending          bool
	lastSessionWriting          bool
	lastSessionDone             chan struct{}
	sidebarRestoringSettings    bool
	historyDraft                *homeDraft
	sidebarRows                 map[client.SessionKey]myui.Element
	pendingSidebarScroll        client.SessionKey
	sidebarScrollCancel         func()
	inspectorOpen               *myui.Signal[bool]
	inspectorExpanded           *myui.Signal[bool]
	inspectorTab                *myui.Signal[int] // 0 Diff, 1 Host
	settingsOpen                *myui.Signal[bool]
	settingsSection             *myui.Signal[int] // 0 Appearance, 1 Hosts, 2 Shortcuts
	mobileInspector             *myui.Signal[bool]
	mobileSettings              *myui.Signal[bool]
	sidebarWidth                *myui.Signal[float32]
	sidebarBack, sidebarForward []sidebarRoute
	historyRevision             *myui.Signal[int]
	panelListenerSeq            uint64
	panelListeners              map[uint64]func(client.Event)
	panelSessions               map[string]*panelSessionState
	githubAvatars               map[string]githubBitmap
	inspectorWidth              *myui.Signal[float32]
	router                      *myui.Router
	listEl                      *myui.ListElement[*transcriptRow, string]
	unseenSinceScroll           *myui.Signal[int]
	bannerErr                   *myui.Signal[string]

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
	a := newConversationState(c, opts)
	cache, err := opts.SidebarStore.GitHubStatuses()
	a.githubCache = cache
	if err != nil {
		a.setClientErr(err)
	}
	a.refreshDirectory()
	for _, h := range a.hosts.Peek() {
		a.githubCache.Reconcile(h, a.sessionsByH.Peek()[h.ID], a.githubCacheError)
	}
	a.restoreOrBootstrapSession()
	return a
}

// Build independent conversation signals without selecting a host or activating a client subscription.
func newConversationState(c client.Client, opts Options) *App {
	initEngPrefs := client.DefaultLocalEnginePrefs()
	if opts.GetLocalEnginePrefs != nil {
		initEngPrefs = opts.GetLocalEnginePrefs()
	}
	initAgentPrefs := client.DefaultAgentPrefs()
	if opts.GetAgentPrefs != nil {
		initAgentPrefs = opts.GetAgentPrefs().Clone()
	}
	initInputPrefs := client.DefaultInputPrefs()
	if opts.GetInputPrefs != nil {
		initInputPrefs = opts.GetInputPrefs()
	}
	var initLastSession client.SessionKey
	if opts.GetLastSession != nil {
		k := opts.GetLastSession()
		if k.HostID != "" && k.SessionID != "" {
			initLastSession = k
		}
	}
	legacySidebar := opts.SidebarStore.LoadSidebar()
	initSidebarPrefs := legacySidebar
	if _, ok := c.(organizationClient); ok {
		initSidebarPrefs = deviceSidebar(initSidebarPrefs)
	}
	a := &App{
		client:               c,
		compose:              newComposerState(),
		pictureStore:         opts.PictureStore,
		pickFiles:            opts.PickFiles,
		saveAttachment:       opts.SaveAttachment,
		openAttachment:       opts.OpenAttachment,
		revealPath:           opts.RevealPath,
		openPath:             opts.OpenPath,
		pickDirectory:        opts.PickDirectory,
		onThemeChange:        opts.OnThemeChange,
		getLocalEnginePrefs:  opts.GetLocalEnginePrefs,
		setLocalEnginePrefs:  opts.SetLocalEnginePrefs,
		getAgentPrefs:        opts.GetAgentPrefs,
		setAgentPrefs:        opts.SetAgentPrefs,
		getInputPrefs:        opts.GetInputPrefs,
		setInputPrefs:        opts.SetInputPrefs,
		setLastSession:       opts.SetLastSession,
		pendingRestore:       initLastSession,
		lastSavedSession:     initLastSession,
		startLocalEngine:     opts.StartLocalEngine,
		stopLocalEngine:      opts.StopLocalEngine,
		themeMode:            myui.NewSignal(opts.Theme),
		lang:                 myui.NewSignal(opts.Lang),
		enterToSend:          myui.NewSignal(initInputPrefs.EnterToSend),
		lastSavedEnterToSend: initInputPrefs.EnterToSend,
		localAutoStart:       myui.NewSignal(initEngPrefs.AutoStartOnLaunch),
		localStopOnExit:      myui.NewSignal(initEngPrefs.StopOnExit),
		localEngineBusy:      myui.NewSignal(false),
		lastSavedEngPrefs:    initEngPrefs,
		agentPrefs:           myui.NewSignalFunc(initAgentPrefs, nil),
		providerEnableSigs:   make(map[client.Provider]*myui.Signal[bool]),
		modelEnableSigs:      make(map[string]*myui.Signal[bool]),
		hosts:                myui.NewSignalFunc[[]client.Host](nil, nil),
		hostFilter:           myui.NewSignal(""),
		workspacesByH:        myui.NewSignalFunc[map[string][]client.Workspace](nil, nil),
		sessionsByH:          myui.NewSignalFunc[map[string][]client.Session](nil, nil),
		activeHost:           myui.NewSignal(""),
		settingsHost:         myui.NewSignal(""),
		draftWorkspaceID:     myui.NewSignal(""),
		draftLocation:        myui.NewSignal(client.SessionLocation{}),
		locationMenuOpen:     myui.NewSignal(false),
		preparingLocation:    myui.NewSignal(false),
		creatingSessions:     make(map[sessionCreationTarget]bool),
		creatingRevision:     myui.NewSignal(0),
		activeKey:            myui.NewSignal(client.SessionKey{}),
		historyRevision:      myui.NewSignal(0),
		activeSess:           myui.NewSignalFunc(client.Session{}, nil),
		rows:                 myui.NewSignalFunc[[]*transcriptRow](nil, nil),
		rowByID:              make(map[string]*transcriptRow),
		loadEarlierRow:       &transcriptRow{id: "__load_earlier__"},
		pendingThinkRow:      &transcriptRow{id: "__thinking_pending__"},
		runwayRow:            &transcriptRow{id: "__send_runway__"},
		riseGliding:          myui.NewSignal(false),
		risenPromptID:        myui.NewSignal(""),
		risenContentH:        myui.NewSignal(float32(0)),
		foldTailActive:       myui.NewSignal(false),
		turnObservedAt:       myui.NewSignal(time.Time{}),
		hasMoreItems:         myui.NewSignal(false),
		loadingEarlier:       myui.NewSignal(false),
		diffs:                myui.NewSignalFunc[[]*diffEntry](nil, nil),
		selectedDif:          myui.NewSignal(""),
		diffLayout:           myui.NewSignal(0),
		wsPathDraft:          myui.NewSignal(""),
		pairingMode:          myui.NewSignal(0),
		pairingCodeDraft:     myui.NewSignal(""),
		pairingAddrDraft:     myui.NewSignal(""),
		showManualPin:        myui.NewSignal(false),
		remoteName:           myui.NewSignal(""),
		remoteURL:            myui.NewSignal(""),
		remoteToken:          myui.NewSignal(""),
		remoteFingerprint:    myui.NewSignal(""),
		pairingBusy:          myui.NewSignal(false),
		pairingErr:           myui.NewSignal(""),
		certPinDrafts:        make(map[string]*myui.Signal[string]),
		certPinErrs:          make(map[string]*myui.Signal[string]),
		renamingHostID:       myui.NewSignal(""),
		removingHostID:       myui.NewSignal(""),
		renameHostDraft:      myui.NewSignal(""),
		projectSearch:        myui.NewSignal(""),
		renamingProjectKey:   myui.NewSignal(""),
		renameProjectDraft:   myui.NewSignal(""),
		removingProject:      myui.NewSignal(projectRemoveTarget{}),
		removingProjectBusy:  myui.NewSignal(false),
		iconPickingProject:   myui.NewSignal(projectIconTarget{}),
		projectTrustAsk:      myui.NewSignal(projectTrustAsk{}),
		seenErrorSessions:    make(map[client.SessionKey]sessionErrorMark),
		sharingBusy:          myui.NewSignal(false),
		sharingEnabled:       myui.NewSignal(false),
		sharingState:         myui.NewSignal(client.RemoteAccessState{}),
		sharingCode:          myui.NewSignal(""),
		sharingCreds:         myui.NewSignalFunc[[]client.PairedCredential](nil, nil),
		sharingErr:           myui.NewSignal(""),
		pairingDialogHostID:  myui.NewSignal(""),
		sharingDeviceLabel:   myui.NewSignal(""),
		draft:                myui.NewSignal(""),
		provider:             myui.NewSignal(string(client.ProviderClaude)),
		model:                myui.NewSignal("claude-sonnet-4.6"),
		permission:           myui.NewSignal(string(client.PermAsk)),
		reasoningEffort:      myui.NewSignal(2.0), // High default matching Zeron
		modelListExpanded:    myui.NewSignal(false),
		modelPickerTab:       myui.NewSignal(""),
		modelSearchQuery:     myui.NewSignal(""),
		selectedProvider:     myui.NewSignal(string(client.ProviderCodex)),
		copiedCmdNotice:      myui.NewSignal(""),
		installingProvider:   myui.NewSignal(""),
		refreshingProviders:  myui.NewSignal(false),
		configProviderID:     myui.NewSignal(""),
		configBinPath:        myui.NewSignal(""),
		configBinSaving:      myui.NewSignal(false),
		configNewModel:       myui.NewSignal(""),
		paletteOpen:          myui.NewSignal(false),
		paletteMode:          myui.NewSignal(0),
		paletteQuery:         myui.NewSignal(""),
		paletteScope:         myui.NewSignal(0),
		pickerHostID:         myui.NewSignal(""),
		settingsSearch:       myui.NewSignal(""),
		remoteAddFormOpen:    myui.NewSignal(false),
		sidebarOpen:          myui.NewSignal(true),
		legacySidebar:        legacySidebar, sidebarStore: opts.SidebarStore,
		sectionEditing:     myui.NewSignal(""),
		sectionEditName:    myui.NewSignal(""),
		sessionRenaming:    myui.NewSignal(client.SessionKey{}),
		sessionRenameDraft: myui.NewSignal(""),
		sidebarPrefs:       myui.NewSignalFunc(initSidebarPrefs, nil),
		activityRecentSig:  myui.NewSignal(initSidebarPrefs.Recent),
		activityWorkingSig: myui.NewSignal(initSidebarPrefs.WorkingShelf),
		inspectorOpen:      myui.NewSignal(false),
		inspectorExpanded:  myui.NewSignal(false),
		inspectorTab:       myui.NewSignal(0),
		settingsOpen:       myui.NewSignal(false),
		settingsSection:    myui.NewSignal(0),
		mobileInspector:    myui.NewSignal(false),
		mobileSettings:     myui.NewSignal(false),
		sidebarWidth:       myui.NewSignal[float32](273),
		inspectorWidth:     myui.NewSignal[float32](380),
		panelListeners:     make(map[uint64]func(client.Event)),
		panelSessions:      make(map[string]*panelSessionState),
		githubAvatars:      make(map[string]githubBitmap),
		router:             myui.NewRouter("/hosts"),
		unseenSinceScroll:  myui.NewSignal(0),
		bannerErr:          myui.NewSignal(""),
		hostFilterOpen:     myui.NewSignal(false),
		permMenuOpen:       myui.NewSignal(false),
		modelMenuOpen:      myui.NewSignal(false),
		light:              LightTheme(),
		dark:               DarkTheme(),
	}

	// Chat Markdown loads no remote images. Links open only on user activation.
	a.mdOpts = markdown.Options{
		Theme:    &markdown.Theme{FontSize: 14, LineHeight: 1.45, CodeLineHeight: 1.35, CodeBlockRadius: 10, CodeBlockBackground: colSurfaceSubtle, CodeBlockBorder: colHairlineFirm, CodeBackground: colSurfaceSubtle},
		WrapCode: true,
		Reveal:   &markdown.Reveal{Unit: markdown.ByWord},
		OnLink:   a.openMarkdownLink,
	}

	return a
}

func (a *App) supportsConnSimulation() bool {
	sim, ok := a.client.(client.ConnStateSimulator)
	return ok && sim.SupportsConnSimulation()
}

func defaultModelForCap(p client.ProviderCapability) string {
	for _, m := range p.ModelCatalog {
		if m.IsDefault && m.ID != "" {
			return m.ID
		}
	}
	if len(p.ModelCatalog) > 0 && p.ModelCatalog[0].ID != "" {
		return p.ModelCatalog[0].ID
	}
	if len(p.Models) > 0 {
		return p.Models[0]
	}
	return ""
}

func capHasModel(p client.ProviderCapability, id string, custom []string) bool {
	if id == "" {
		return false
	}
	for _, m := range p.ModelCatalog {
		if m.ID == id {
			return true
		}
	}
	for _, m := range p.Models {
		if m == id {
			return true
		}
	}
	for _, m := range custom {
		if m == id {
			return true
		}
	}
	return false
}

func (a *App) syncDefaultProviderForHost(h client.Host) {
	if len(h.Providers) == 0 {
		return
	}
	prefs := a.agentPrefs.Peek()
	cur := client.Provider(a.provider.Peek())
	curMdl := a.model.Peek()
	for _, p := range h.Providers {
		if p.Provider == cur && p.Available && prefs.IsProviderEnabled(p.Provider) {
			if !capHasModel(p, curMdl, prefs.CustomModels[string(p.Provider)]) {
				if def := defaultModelForCap(p); def != "" {
					a.model.Set(def)
				}
			}
			a.normalizePermissionFor(h, p.Provider, a.activeSess.Peek())
			return
		}
	}
	for _, p := range h.Providers {
		if p.Available && prefs.IsProviderEnabled(p.Provider) {
			a.provider.Set(string(p.Provider))
			a.model.Set(defaultModelForCap(p))
			a.normalizePermissionFor(h, p.Provider, a.activeSess.Peek())
			return
		}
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
	if key.SessionID == "" || a.activeKey.Peek() != key || a.settingsOpen.Peek() || a.mobileSettings.Peek() {
		return false
	}
	if a.ctx != nil && classifyWidth(a.ctx.Size().Peek().Width) == layoutMobile {
		return strings.HasPrefix(myui.Untrack(a.router.Path), "/session/")
	}
	return true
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

func (a *App) refreshDirectory() {
	if a.lane != nil {
		return
	}
	hosts := a.client.Hosts()
	wsMap := make(map[string][]client.Workspace, len(hosts))
	sessMap := make(map[string][]client.Session, len(hosts))
	connectedLive := make(map[string]map[string]struct{}, len(hosts))
	for _, h := range hosts {
		wsMap[h.ID] = a.client.Workspaces(h.ID)
		raw := a.client.Sessions(h.ID, "")
		normalized := make([]client.Session, len(raw))
		if h.ConnState == client.ConnConnected {
			live := make(map[string]struct{}, len(raw))
			for _, ss := range raw {
				live[ss.ID] = struct{}{}
			}
			connectedLive[h.ID] = live
		}
		for i, ss := range raw {
			normalized[i] = a.normalizeVisibleSessionError(ss)
		}
		sessMap[h.ID] = normalized
	}
	for key := range a.seenErrorSessions {
		if live, ok := connectedLive[key.HostID]; ok {
			if _, exists := live[key.SessionID]; !exists {
				delete(a.seenErrorSessions, key)
			}
		}
	}
	a.hosts.Set(hosts)
	a.workspacesByH.Set(wsMap)
	a.sessionsByH.Set(sessMap)
	if a.activeKey.Peek().SessionID == "" {
		host, id := a.activeHost.Peek(), a.draftWorkspaceID.Peek()
		if id != "" && a.hostByIDPeek(host).ConnState == client.ConnConnected && !slices.ContainsFunc(wsMap[host], func(w client.Workspace) bool { return w.ID == id }) {
			a.draftWorkspaceID.Set("")
			a.draftLocation.Set(client.SessionLocation{NoProject: true})
			a.locationMenuOpen.Set(false)
		}
	}
}

func (a *App) str() copySet {
	return stringsFor(a.lang.Get())
}

func (a *App) strPeek() copySet {
	return stringsFor(a.lang.Peek())
}

func isPlaceholderTitle(title string) bool {
	t := strings.TrimSpace(title)
	return t == "" || strings.EqualFold(t, "New session") || t == "新会话"
}

func displaySessionTitle(cp copySet, title string) string {
	t := strings.TrimSpace(title)
	if t == "" || strings.EqualFold(t, "New session") {
		return cp.NewSessionDefaultTitle
	}
	return t
}

func (a *App) openSearchPalette() {
	a.paletteMode.Set(0)
	a.paletteScope.Set(0)
	a.paletteQuery.Set("")
	a.paletteOpen.Set(true)
}

func (a *App) openProjectPicker(hostID string, autoCreateSession, pushMobile bool) {
	a.pickerAutoSession = autoCreateSession
	a.pickerPushMobile = pushMobile
	a.paletteMode.Set(1)
	a.paletteQuery.Set("")

	a.pickerHostID.Set(hostID)
	a.paletteOpen.Set(true)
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

// chatTargetHost resolves the authoritative host for the composer and model selector:
// activeKey.HostID when viewing an existing session, otherwise activeHost for drafts.
func (a *App) chatTargetHost() client.Host {
	id := a.activeKey.Get().HostID
	if id == "" {
		id = a.activeHost.Get()
	}
	hosts := a.hosts.Get()
	for _, h := range hosts {
		if h.ID == id {
			return h
		}
	}
	if len(hosts) > 0 {
		return hosts[0]
	}
	return client.Host{}
}

func (a *App) chatTargetHostPeek() client.Host {
	id := a.activeKey.Peek().HostID
	if id == "" {
		id = a.activeHost.Peek()
	}
	hosts := a.hosts.Peek()
	for _, h := range hosts {
		if h.ID == id {
			return h
		}
	}
	if len(hosts) > 0 {
		return hosts[0]
	}
	return client.Host{}
}

// settingsTargetHost resolves the host being configured inside Settings -> Agent / Workspaces
// without mutating or desyncing the active chat session's host.
func (a *App) settingsTargetHost() client.Host {
	id := a.settingsHost.Get()
	if id == "" {
		id = a.activeHost.Get()
	}
	hosts := a.hosts.Get()
	for _, h := range hosts {
		if h.ID == id {
			return h
		}
	}
	if len(hosts) > 0 {
		return hosts[0]
	}
	return client.Host{}
}

func (a *App) settingsTargetHostPeek() client.Host {
	id := a.settingsHost.Peek()
	if id == "" {
		id = a.activeHost.Peek()
	}
	hosts := a.hosts.Peek()
	for _, h := range hosts {
		if h.ID == id {
			return h
		}
	}
	if len(hosts) > 0 {
		return hosts[0]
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

func (a *App) workspaceForPeek(hostID, wsID string) client.Workspace {
	for _, ws := range a.workspacesByH.Peek()[hostID] {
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
	if a.draftLocation.Get().NoProject {
		return client.Workspace{}
	}
	hostID := a.activeHost.Get()
	wsID := a.draftWorkspaceID.Get()
	if wsID != "" {
		if ws := a.workspaceFor(hostID, wsID); ws.ID != "" {
			return ws
		}
	}
	if wss := a.workspacesByH.Get()[hostID]; len(wss) > 0 {
		return wss[0]
	}
	return client.Workspace{}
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

func (a *App) notifyToast(msg, kind string) {
	if msg == "" || a.ctx == nil {
		return
	}
	a.ctx.AddToast(myui.Toast{
		ID:    msg,
		Title: msg,
		Type:  kind,
	})
}

func (a *App) setClientErr(err error) {
	if err == nil {
		a.bannerErr.Set("")
		return
	}
	msg := formatClientErr(a.strPeek(), err)
	a.bannerErr.Set(msg)
	a.notifyToast(msg, "error")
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

// selectSessionWithoutHistory loads a session for automatic startup/fallback transitions
// without pushing an unvisited pre-bootstrap draft onto sidebarBack.
func (a *App) selectSessionWithoutHistory(key client.SessionKey, pushMobile bool) {
	prevStep := a.sidebarStepping
	prevAuto := a.autoSelecting
	a.sidebarStepping = true
	a.autoSelecting = true
	defer func() {
		a.sidebarStepping = prevStep
		a.autoSelecting = prevAuto
	}()
	a.selectSession(key, pushMobile)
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
	if target := a.pendingRestore; target.HostID != "" && target.SessionID != "" {
		if _, ok := findSessionInList(sMap[target.HostID], target.SessionID); ok {
			a.pendingRestore = client.SessionKey{}
			a.selectSessionWithoutHistory(target, false)
			if a.activeKey.Peek() == target {
				a.revealSessionInSidebar(target)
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
	if len(a.compose.files.Peek()) != 0 || len(a.compose.chats.Peek()) != 0 {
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

// Flush waits for pending thread-safe background preference writes (such as last-session
// persistence) before application shutdown.
func (a *App) Flush() {
	if a == nil {
		return
	}
	a.flushLastSession()
	a.githubCache.Flush()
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
// listened: NewApp mounts a conversation before the view exists to
// subscribe to the client, and the view subscribes anew after a window
// remount. A subagent's result landing in between would otherwise leave
// it running here for good.
func (a *App) catchUpWithClient() {
	// The conversation's events move the client's sequence; one that moved
	// since the mount was missed here, and a subagent's result is one of them.
	cur := a.activeKey.Peek()
	if cur.SessionID == "" || a.client.SessionSeq(cur) == a.activeSeq {
		return
	}
	a.refreshDirectory()
	sess, items, _, err := a.conversationSnapshot(cur)
	if err != nil {
		return
	}
	a.setActiveSession(a.normalizeVisibleSessionError(sess))
	a.activeSeq = a.client.SessionSeq(cur)
	a.hasMoreItems.Set(a.client.SessionHasMore(cur))
	a.reconcileRows(sess, items)
}

func (a *App) selectSession(key client.SessionKey, pushMobile bool) {
	if a.lane != nil {
		a.lane.shell.selectSession(key, pushMobile)
		return
	}
	prev := a.activeKey.Peek()
	if prev.SessionID != "" && prev != key {
		a.client.SaveDraft(prev, a.draft.Peek())
	}
	sess, items, diffs, err := a.client.SessionDetail(key)
	if err != nil {
		a.setClientErr(err)
		return
	}
	a.mountSession(key, sess, items, diffs, pushMobile)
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
	if prev != key {
		a.draftGeneration++
		a.locateGen++
		a.resetLoadingEarlier()
		a.replaceActivityGroups(nil)
		a.delegationGroups = nil
		a.clearRise()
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
	if sess.Provider != "" {
		a.provider.Set(string(sess.Provider))
	}
	if model := a.sessionModel(sess); model != "" {
		a.model.Set(model)
	} else {
		a.syncDefaultProviderForHost(a.currentHostPeek())
	}
	if sess.PermissionMode != "" {
		a.permission.Set(string(sess.PermissionMode))
	} else {
		a.permission.Set(string(client.PermAsk))
	}
	a.normalizePermissionFor(a.currentHostPeek(), client.Provider(a.provider.Peek()), sess)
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
		rows[i] = r
		byID[r.id] = r
	}
	a.rowByID = byID
	a.setTranscriptRows(rows)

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

// createSession enters an ephemeral draft-compose state targeted at (hostID, workspaceID)
// without persisting an empty session to SQLite until the user actually sends a message.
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
		if cur := a.draftWorkspaceID.Peek(); cur != "" {
			for _, ws := range a.workspacesByH.Peek()[hostID] {
				if ws.ID == cur {
					workspaceID = cur
					break
				}
			}
		}
		if workspaceID == "" {
			if ws := a.workspacesByH.Peek()[hostID]; len(ws) > 0 {
				workspaceID = ws[0].ID
			}
		}
	}
	if workspaceID == "" {
		a.openProjectPicker(hostID, true, pushMobile)
		return
	}
	if a.activeKey.Peek().SessionID != "" || a.settingsOpen.Peek() || a.draft.Peek() != "" || len(a.compose.files.Peek()) > 0 {
		a.recordNavigation()
	}
	if prev := a.activeKey.Peek(); prev.SessionID != "" {
		a.client.SaveDraft(prev, a.draft.Peek())
	}
	a.pendingRestore = client.SessionKey{}
	a.bannerErr.Set("")
	a.settingsOpen.Set(false)
	a.activeHost.Set(hostID)
	a.draftWorkspaceID.Set(workspaceID)
	a.draftLocation.Set(client.SessionLocation{})
	a.clearActiveSession()
	a.syncDefaultProviderForHost(a.hostByIDPeek(hostID))
	if pushMobile && a.router.Path() != "/draft" {
		a.router.Push("/draft")
	}
	if !a.sidebarStepping && a.composerEl != nil && a.composerEl.Valid() {
		a.composerEl.Focus()
	}
}

func (a *App) draftWithoutProject(hostID string, pushMobile bool) {
	if a.activeKey.Peek().SessionID != "" || a.settingsOpen.Peek() || a.draft.Peek() != "" || len(a.compose.files.Peek()) > 0 {
		a.recordNavigation()
	}
	if prev := a.activeKey.Peek(); prev.SessionID != "" {
		a.client.SaveDraft(prev, a.draft.Peek())
	}
	a.pendingRestore = client.SessionKey{}
	a.settingsOpen.Set(false)
	a.activeHost.Set(hostID)
	a.draftWorkspaceID.Set("")
	a.draftLocation.Set(client.SessionLocation{NoProject: true})
	a.clearActiveSession()
	a.paletteOpen.Set(false)
	a.syncDefaultProviderForHost(a.hostByIDPeek(hostID))
	if pushMobile && a.router.Path() != "/draft" {
		a.router.Push("/draft")
	}
}

func (a *App) deleteSession(key client.SessionKey) {
	if key.HostID == "" || key.SessionID == "" {
		return
	}
	sessions := a.sessionsByH.Peek()[key.HostID]
	if err := a.client.DeleteSession(context.Background(), key); err != nil {
		a.setClientErr(err)
		return
	}
	a.clearSessionRename(key)
	delete(a.seenErrorSessions, key)
	a.compose.purgeSession(key)
	a.deletePictures(key)
	a.closePanelSession(key)
	a.pruneSessionFromPanels(key)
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
	a.bannerErr.Set("")
	a.refreshDirectory()
	deletedTree := map[client.SessionKey]bool{key: true}
	for _, ss := range sessions {
		if ss.ParentSessionID == key.SessionID || ss.SideParentSessionID == key.SessionID {
			deletedTree[ss.Key()] = true
		}
	}
	if deletedTree[a.pendingRestore] {
		a.pendingRestore = client.SessionKey{}
	}
	curKey := a.activeKey.Peek()
	curSess := a.activeSess.Peek()
	deletedActiveOrParent := curKey == key || (curKey.HostID == key.HostID && (curSess.ParentSessionID == key.SessionID || curSess.SideParentSessionID == key.SessionID))
	if deletedActiveOrParent {
		a.compose.chats.Set(nil)
		a.compose.files.Set(nil)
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
		}
	} else if deletedTree[a.lastSavedSessionSnapshot()] && a.pendingRestore.SessionID == "" {
		if curKey.SessionID != "" {
			a.saveLastSession(persistableSessionKey(curSess))
		} else {
			a.saveLastSession(client.SessionKey{})
		}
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
		a.visitSettings(settingsSecHosts)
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
		a.wsPathDraft.Set("")
		a.shellApp().refreshDirectory()
		if a.lane != nil {
			if a.hostByIDPeek(hostID).ID != "" && before == a.activeKey.Peek() && host == a.activeHost.Peek() && target == a.draftWorkspaceID.Peek() {
				a.draftWorkspaceID.Set(ws.ID)
				a.draftLocation.Set(client.SessionLocation{})
			}
			return
		}
		if a.hostByIDPeek(hostID).ID != "" && before == a.activeKey.Peek() && host == a.activeHost.Peek() && target == a.draftWorkspaceID.Peek() && (autoCreateSession || before.SessionID == "") {
			a.createSession(hostID, ws.ID, pushMobile)
		}
	}
	if h.Kind == client.HostRemote && a.ctx != nil {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			ws, err := a.client.AddWorkspace(ctx, hostID, "", rootPath)
			a.postUI(func() { finish(ws, err) })
		}()
		return
	}
	finish(a.client.AddWorkspace(context.Background(), hostID, "", rootPath))
}

func (a *App) renameWorkspace(hostID, workspaceID, name string) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return
	}
	finish := func(_ client.Workspace, err error) {
		if err != nil {
			a.setClientErr(err)
			return
		}
		a.bannerErr.Set("")
		a.refreshDirectory()
	}
	if a.ctx != nil {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			ws, err := a.client.RenameWorkspace(ctx, hostID, workspaceID, trimmed)
			a.postUI(func() { finish(ws, err) })
		}()
		return
	}
	finish(a.client.RenameWorkspace(context.Background(), hostID, workspaceID, trimmed))
}

func (a *App) setWorkspaceIcon(hostID, workspaceID, icon string, done func(error)) {
	finish := func(_ client.Workspace, err error) {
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
	if a.ctx != nil {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			ws, err := a.client.SetWorkspaceIcon(ctx, hostID, workspaceID, icon)
			a.postUI(func() { finish(ws, err) })
		}()
		return
	}
	finish(a.client.SetWorkspaceIcon(context.Background(), hostID, workspaceID, icon))
}

func (a *App) resetLoadingEarlier() {
	a.loadingEarlierGen++
	a.loadingEarlier.Set(false)
}

func (a *App) loadEarlierItems() {
	key := a.activeKey.Peek()
	if key.SessionID == "" || a.loadingEarlier.Peek() {
		return
	}
	if a.hostByIDPeek(key.HostID).Kind == client.HostRemote && a.ctx != nil {
		a.loadingEarlierGen++
		gen := a.loadingEarlierGen
		a.loadingEarlier.Set(true)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			earlier, hasMore, err := a.client.LoadEarlierItems(ctx, key)
			a.postUI(func() {
				if gen != a.loadingEarlierGen {
					return
				}
				a.loadingEarlier.Set(false)
				if a.activeKey.Peek() != key {
					return
				}
				if err != nil {
					a.setClientErr(err)
					return
				}
				a.prependEarlierItems(earlier, hasMore)
			})
		}()
		return
	}
	earlier, hasMore, err := a.client.LoadEarlierItems(context.Background(), key)
	if err != nil {
		a.setClientErr(err)
		return
	}
	a.prependEarlierItems(earlier, hasMore)
}

func (a *App) prependEarlierItems(earlier []client.Item, hasMore bool) {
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
		if transcriptItemDone(a.activeSess.Peek(), it) {
			r.done.Set(true)
		}
		a.rowByID[r.id] = r
		prepended = append(prepended, r)
	}
	if len(prepended) > 0 {
		// Record the first real visible row before prepending so we re-anchor directly to it;
		// relying on List's anchorKey would keep "__load_earlier__" (index 0) and jump to the oldest item,
		// while inspecting raw rows could pick a hidden approved ItemApproval row.
		var anchorID string
		for _, r := range myui.Untrack(a.displayRows) {
			if r != nil && r != a.loadEarlierRow && r != a.runwayRow {
				anchorID = r.id
				break
			}
		}
		if a.listEl != nil && a.listEl.Valid() {
			a.listEl.HoldPlace()
		}
		a.setTranscriptRows(append(prepended, a.rows.Peek()...))
		if anchorID != "" && a.listEl != nil && a.listEl.Valid() {
			myui.Flush()
			display := myui.Untrack(a.displayRows)
			for i, r := range display {
				if r.id == anchorID {
					a.listEl.ScrollTo(i, s.Start)
					break
				}
			}
		}
	}
}

type sessionCreationTarget struct {
	hostID, workspaceID string
	location            client.SessionLocation
	generation          uint64
}

type composerDraftSnapshot struct {
	githubURL string
	text      string
	files     []protocol.Attachment
	chats     []chatMention
}

func (a *App) creatingDraftSession() bool {
	a.creatingRevision.Get()
	if a.activeKey.Get().SessionID != "" {
		return false
	}
	hostID, workspaceID, location := a.activeHost.Get(), a.draftWorkspaceID.Get(), a.draftLocation.Get()
	return a.creatingSessions[sessionCreationTarget{hostID, workspaceID, location, a.draftGeneration}]
}

func (a *App) composerDraftSnapshot() composerDraftSnapshot {
	url := a.compose.pendingGitHub[a.activeKey.Peek()]
	if d := a.historyDraft; d != nil && d.githubURL != "" {
		url = d.githubURL
	}
	if url != "" {
		// Editing the issue number can leave the original URL as a prefix.
		if _, tail, found := strings.Cut(a.draft.Peek(), url); !found || (tail != "" && tail[0] >= '0' && tail[0] <= '9') {
			url = ""
		}
	}
	return composerDraftSnapshot{
		githubURL: url,
		text:      a.draft.Peek(),
		files:     slices.Clone(a.compose.files.Peek()),
		chats:     slices.Clone(a.compose.chats.Peek()),
	}
}

func (s composerDraftSnapshot) matches(a *App) bool {
	return s.matchesContent(a.draft.Peek(), a.compose.files.Peek(), a.compose.chats.Peek())
}

func (s composerDraftSnapshot) matchesContent(text string, files []protocol.Attachment, chats []chatMention) bool {
	return text == s.text && slices.Equal(chats, s.chats) && slices.EqualFunc(files, s.files, func(x, y protocol.Attachment) bool {
		return x.Name == y.Name && x.MIME == y.MIME && bytes.Equal(x.Data, y.Data)
	})
}

func (s composerDraftSnapshot) restore(a *App) {
	a.draft.Set(s.text)
	a.compose.files.Set(slices.Clone(s.files))
	a.compose.chats.Set(slices.Clone(s.chats))
}

func (a *App) messageSending(key client.SessionKey) bool {
	a.compose.revision.Get()
	return a.compose.isSending(key)
}

func (a *App) dispatchMessage(key client.SessionKey, text, githubURL string, opts client.SendOptions, done func(error)) bool {
	if a.compose.isSending(key) {
		return false
	}
	if opts.RequestID == "" {
		opts.RequestID = a.compose.requestID(key, text, opts)
	}
	requestID := opts.RequestID
	a.compose.sending[key] = requestID
	a.compose.revision.Set(a.compose.revision.Peek() + 1)
	if key == a.activeKey.Peek() {
		a.pendingRiseKey = key
		a.pendingRisePrevUserID = a.lastUserRowIDPeek()
	}
	var armedLane *App
	if a.lane == nil {
		if lane := a.visibleLane; lane != nil && key == lane.activeKey.Peek() {
			armedLane = lane
			lane.pendingRiseKey = key
			lane.pendingRisePrevUserID = lane.lastUserRowIDPeek()
		}
	}
	finish := func(err error) {
		if a.compose.sending[key] == requestID {
			delete(a.compose.sending, key)
			a.compose.revision.Set(a.compose.revision.Peek() + 1)
		}
		a.compose.finishRequest(key, requestID, err)
		if err != nil {
			if a.pendingRiseKey == key {
				a.pendingRiseKey = client.SessionKey{}
				a.pendingRisePrevUserID = ""
			}
			if armedLane != nil && armedLane.pendingRiseKey == key {
				armedLane.pendingRiseKey = client.SessionKey{}
				armedLane.pendingRisePrevUserID = ""
			}
		} else if slices.Contains(a.sidebarPrefs.Peek().Archived, key) {
			a.placeSession(key, "")
		}
		if done != nil {
			done(err)
		}
	}
	send := func() bool {
		delete(a.compose.pendingGitHub, key)
		if sender, ok := a.client.(client.AsyncMessageSender); ok && a.ctx != nil {
			sender.SendMessageAsync(context.Background(), key, text, opts, func(err error) {
				a.postUI(func() { finish(err) })
			})
			return true
		}
		err := a.client.SendMessage(context.Background(), key, text, opts)
		finish(err)
		return err == nil
	}
	if githubURL == "" {
		return send()
	}
	// Keep the association across retries after the draft becomes a session.
	a.compose.pendingGitHub[key] = githubURL
	link := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return a.changeGitHubLink(ctx, key, protocol.LinkChange{URL: githubURL})
	}
	if a.ctx == nil {
		if err := link(); err != nil {
			finish(err)
			return false
		}
		return send()
	}
	go func() {
		err := link()
		a.postUI(func() {
			if err != nil {
				finish(err)
				return
			}
			send()
		})
	}()
	return true
}

func (a *App) sendMessage() {
	if a.creatingDraftSession() {
		return
	}
	if a.composerEl != nil && a.composerEl.Valid() && a.composerEl.Composing() {
		return
	}
	draft := a.draft.Peek()
	files := a.compose.files.Peek()
	chats := a.compose.chats.Peek()
	text := strings.TrimSpace(draft)
	if len(files) == 0 && (text == "" || a.runComposerCommand(text)) {
		return
	}
	if a.chatTargetHostPeek().ConnState != client.ConnConnected {
		return
	}
	if a.activeSessionProjectRemovedPeek() {
		a.notifyToast(projRemovedSendToast[a.lang.Peek()], "error")
		return
	}
	key := a.activeKey.Peek()
	if a.compose.isSending(key) {
		state := a.activeSess.Peek().State
		if key.SessionID == "" || (state != client.SessionRunning && state != client.SessionWaitingApproval) {
			return
		}
	}
	if key.SessionID != "" {
		a.commitActiveSessionForInteraction()
		st := a.activeSess.Peek().State
		if st == client.SessionRunning || st == client.SessionWaitingApproval {
			a.compose.waiting[key] = true
			a.client.SaveDraft(key, "")
			a.compose.setQueue(key, append(slices.Clone(a.compose.queues[key]), queuedMessage{
				id:    a.compose.nextQueueID(),
				chats: chats,
				text:  draft,
				opts:  a.composerSendOptions(key.HostID),
			}))
			a.draft.Set("")
			a.compose.chats.Set(nil)
			a.compose.files.Set(nil)
			return
		}
	}
	if key.SessionID != "" && a.askProjectTrust(key.HostID, protocol.ProjectTrustCheckParams{SessionID: key.SessionID, Provider: protocol.Provider(a.provider.Peek())}) {
		return
	}
	snapshot := a.composerDraftSnapshot()
	if key.SessionID == "" {
		if a.preparingLocation.Peek() {
			return
		}
		hostID := a.activeHost.Peek()
		wsID := a.draftWorkspaceID.Peek()
		location := a.draftLocation.Peek()
		if a.lane != nil {
			if hostID != a.lane.panel.host {
				a.setClientErr(client.ErrHostNotFound)
				return
			}
			location.SideParentSessionID = a.lane.parent
		}
		if wsID != "" && !slices.ContainsFunc(a.workspacesByH.Peek()[hostID], func(w client.Workspace) bool { return w.ID == wsID }) {
			a.setClientErr(client.ErrWorkspaceRequired)
			return
		}
		if wsID == "" && !location.NoProject {
			if wss := a.workspacesByH.Peek()[hostID]; len(wss) > 0 {
				wsID = wss[0].ID
			}
		}
		if hostID == "" || (wsID == "" && !location.NoProject) {
			a.openProjectPicker(hostID, true, false)
			return
		}
		a.syncDefaultProviderForHost(a.hostByIDPeek(hostID))
		provider, model := client.Provider(a.provider.Peek()), a.model.Peek()
		if a.askProjectTrust(hostID, protocol.ProjectTrustCheckParams{WorkspaceID: wsID, WorktreePath: location.WorktreePath, Provider: protocol.Provider(provider)}) {
			return
		}
		permission, effort := a.permission.Peek(), a.reasoningEffort.Peek()
		if manager, ok := a.client.(client.SessionLocationManager); ok && location != (client.SessionLocation{}) && (a.lane != nil || location.NewWorktree || location.WorktreeBase != "") {
			a.sendAtLocation(manager, hostID, wsID, snapshot, location)
			return
		}
		if asyncCreator, ok := a.client.(client.AsyncSessionCreator); ok && a.ctx != nil {
			opts := a.composerSendOptions(hostID)
			text, opts := prepareChats(hostID, draft, chats, opts)
			a.createAndSendMessage(asyncCreator, hostID, wsID, provider, model, location, client.PermissionMode(permission), opts, text, snapshot, a.draftGeneration)
			return
		}
		var sess client.Session
		var err error
		if manager, ok := a.client.(client.SessionLocationManager); ok && location != (client.SessionLocation{}) {
			if a.lane != nil || location.NewWorktree || location.WorktreeBase != "" {
				a.sendAtLocation(manager, hostID, wsID, snapshot, location)
				return
			}
			sess, err = manager.CreateSessionAt(context.Background(), hostID, wsID, provider, model, location)
		} else {
			sess, err = a.client.CreateSession(context.Background(), hostID, wsID, provider, model)
		}
		if err != nil {
			a.setClientErr(err)
			return
		}
		a.refreshDirectory()
		a.replaceDraft(sess.Key())
		a.compose.chats.Set(chats)
		a.compose.files.Set(files)
		a.draft.Set(draft)
		a.permission.Set(permission)
		a.reasoningEffort.Set(effort)
		key = sess.Key()
	}
	text, opts := prepareChats(key.HostID, draft, chats, a.composerSendOptions(key.HostID))
	a.sendPreparedWithSnapshot(key, text, opts, snapshot)
}
func (a *App) createAndSendMessage(asyncCreator client.AsyncSessionCreator, hostID, workspaceID string, provider client.Provider, model string, location client.SessionLocation, permission client.PermissionMode, opts client.SendOptions, text string, snapshot composerDraftSnapshot, draftGeneration uint64) {
	target := sessionCreationTarget{hostID, workspaceID, location, draftGeneration}
	if a.creatingSessions[target] {
		return
	}
	a.creatingSessions[target] = true
	a.creatingRevision.Set(a.creatingRevision.Peek() + 1)
	done := func(sess client.Session, items []client.Item, diffs []client.DiffFile, err error) {
		a.postUI(func() {
			delete(a.creatingSessions, target)
			a.creatingRevision.Set(a.creatingRevision.Peek() + 1)
			if err != nil && sess.ID == "" {
				a.setClientErr(err)
				return
			}
			a.refreshDirectory()
			stillDraftTarget := a.draftGeneration == draftGeneration && a.activeKey.Peek().SessionID == "" &&
				a.activeHost.Peek() == hostID &&
				a.draftWorkspaceID.Peek() == workspaceID &&
				a.draftLocation.Peek() == location
			if stillDraftTarget {
				latest := a.composerDraftSnapshot()
				selectedProvider, selectedModel := a.provider.Peek(), a.model.Peek()
				selectedPermission, selectedEffort := a.permission.Peek(), a.reasoningEffort.Peek()
				a.replaceDraftWithSnapshot(sess.Key(), sess, items, diffs)
				latest.restore(a)
				a.provider.Set(selectedProvider)
				a.model.Set(selectedModel)
				a.permission.Set(selectedPermission)
				a.reasoningEffort.Set(selectedEffort)
				opts.PermissionMode = a.resolveComposerPermission(a.currentHostPeek(), opts.Provider, a.activeSess.Peek(), permission)
			}
			if a.activeKey.Peek() != sess.Key() {
				a.client.SaveDraft(sess.Key(), snapshot.text)
				a.compose.savedChats[sess.Key()] = slices.Clone(snapshot.chats)
				a.compose.saved[sess.Key()] = slices.Clone(snapshot.files)
			}
			if err != nil {
				a.setClientErr(err)
				return
			}
			a.sendPreparedWithSnapshot(sess.Key(), text, opts, snapshot)
		})
	}
	if location != (client.SessionLocation{}) {
		asyncCreator.CreateSessionAtAsync(context.Background(), hostID, workspaceID, provider, model, location, done)
		return
	}
	asyncCreator.CreateSessionAsync(context.Background(), hostID, workspaceID, provider, model, done)
}

func (a *App) sendPrepared(key client.SessionKey, text string, opts client.SendOptions) bool {
	return a.sendPreparedWithSnapshot(key, text, opts, a.composerDraftSnapshot())
}

func (a *App) sendPreparedWithSnapshot(key client.SessionKey, text string, opts client.SendOptions, snapshot composerDraftSnapshot) bool {
	// The UI owns draft cleanup so edits made during the RPC remain intact.
	opts.PreserveDraft = true
	return a.dispatchMessage(key, text, snapshot.githubURL, opts, func(err error) {
		if err != nil {
			a.setClientErr(err)
			return
		}
		if a.activeKey.Peek() != key {
			if snapshot.matchesContent(snapshot.text, a.compose.saved[key], a.compose.savedChats[key]) &&
				a.client.ClearDraftIfMatch(key, snapshot.text) {
				delete(a.compose.savedChats, key)
				delete(a.compose.saved, key)
			}
			return
		}
		a.bannerErr.Set("")
		if snapshot.matches(a) {
			a.client.ClearDraftIfMatch(key, snapshot.text)
			a.draft.Set("")
			a.compose.chats.Set(nil)
			a.compose.files.Set(nil)
		}
		a.unseenSinceScroll.Set(0)
	})
}

func (a *App) composerSendOptions(hostID string) client.SendOptions {
	host := a.hostByIDPeek(hostID)
	prov := client.Provider(a.provider.Peek())
	perm := a.resolveComposerPermission(host, prov, a.activeSess.Peek(), client.PermissionMode(a.permission.Peek()))
	opts := client.SendOptions{
		Attachments:    a.compose.files.Peek(),
		Provider:       prov,
		Model:          a.model.Peek(),
		PermissionMode: perm,
	}
	if slices.ContainsFunc(opts.Attachments, isPicture) {
		files := opts.Attachments
		opts.OnStarted = func(key client.SessionKey, turn string) {
			a.pictureStore.SaveAsync(host.EngineID, key, turn, files, func(error) {
				a.postUI(func() {
					a.notifyToast([2]string{"图片已发送，本机保存失败", "Image sent but could not be saved locally"}[a.lang.Peek()], "error")
				})
			})
			a.postUI(func() { a.compose.rememberPictures(host.EngineID, key, turn, files) })
		}
	}
	if a.modelSupportsEffort(host, opts.Provider, opts.Model) {
		levels := a.effortLevelsFor(host, opts.Provider, opts.Model)
		opts.ReasoningEffort = effortValueAt(levels, a.reasoningEffort.Peek())
	}
	return opts
}

func (a *App) sendAtLocation(manager client.SessionLocationManager, hostID, workspaceID string, snapshot composerDraftSnapshot, location client.SessionLocation) {
	draft := snapshot.text
	if a.lane == nil {
		a.pendingRestore = client.SessionKey{}
	}
	chats, files := snapshot.chats, snapshot.files
	text, opts := prepareChats(hostID, draft, chats, a.composerSendOptions(hostID))
	a.preparingLocation.Set(true)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		sess, err := manager.CreateSessionAt(ctx, hostID, workspaceID, opts.Provider, opts.Model, location)
		if a.lane != nil {
			a.postUI(func() {
				a.preparingLocation.Set(false)
				if err != nil {
					a.setClientErr(err)
					return
				}
				a.lane.created(a, sess, draft, chats, files, text, opts)
			})
			return
		}
		linkFailed := false
		if err == nil {
			if snapshot.githubURL != "" {
				err = a.changeGitHubLink(ctx, sess.Key(), protocol.LinkChange{URL: snapshot.githubURL})
				linkFailed = err != nil
			}
			if err == nil {
				err = a.client.SendMessage(ctx, sess.Key(), text, opts)
			}
			if err != nil {
				a.client.SaveDraft(sess.Key(), draft)
			}
		}
		a.postUI(func() {
			a.preparingLocation.Set(false)
			if linkFailed {
				a.compose.pendingGitHub[sess.Key()] = snapshot.githubURL
			}
			if err != nil && sess.ID != "" {
				a.compose.savedChats[sess.Key()] = chats
				a.compose.saved[sess.Key()] = files
			}
			a.refreshDirectory()
			if sess.ID != "" &&
				a.activeKey.Peek().SessionID == "" && a.activeHost.Peek() == hostID &&
				myui.Untrack(a.currentWorkspace).ID == workspaceID && a.draftLocation.Peek() == location && a.draft.Peek() == draft {
				a.replaceDraft(sess.Key())
			}
			if err != nil {
				a.setClientErr(err)
			}
		})
	}()
}

func (a *App) cancelTurn() {
	key := a.activeKey.Peek()
	if key.SessionID == "" {
		return
	}
	a.commitActiveSessionForInteraction()
	go func() {
		if err := a.client.CancelTurn(context.Background(), key); err != nil {
			a.postUI(func() {
				if a.activeKey.Peek() == key {
					a.setClientErr(err)
				}
			})
		}
	}()
}

func (a *App) resolveApproval(approvalID string, approve bool) {
	key := a.activeKey.Peek()
	if key.SessionID == "" {
		return
	}
	a.commitActiveSessionForInteraction()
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
	if a.lane != nil {
		a.lane.shell.openHostSettings(mode)
		return
	}
	if mode == layoutMobile {
		a.mobileSettings.Set(true)
		return
	}
	a.visitSettings(settingsSecHosts)
}

func (a *App) clearActiveSession() {
	a.draftGeneration++
	a.locationMenuOpen.Set(false)
	a.historyDraft = nil
	a.compose.switchDraft(a.activeKey.Peek(), client.SessionKey{})
	a.activeKey.Set(client.SessionKey{})
	a.resetLoadingEarlier()
	a.activeSess.Set(client.Session{})
	a.activeSeq = 0
	a.draft.Set("")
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
	var req client.RemoteHostRequest
	codeDraft := strings.TrimSpace(a.pairingCodeDraft.Peek())
	urlDraft := strings.TrimSpace(a.remoteURL.Peek())
	tokDraft := strings.TrimSpace(a.remoteToken.Peek())

	if a.pairingMode.Peek() == 0 && (codeDraft != "" || (urlDraft == "" && tokDraft == "")) {
		if codeDraft == "" {
			a.pairingErr.Set(a.strPeek().PairingFieldsRequired)
			return
		}
		parsed, err := client.ParsePairingCode(codeDraft, a.pairingAddrDraft.Peek())
		if err != nil {
			a.pairingErr.Set(pairingCodeErr(a.strPeek(), err))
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
			return
		}
	}
	a.pairingBusy.Set(true)
	a.pairingErr.Set("")
	a.bannerErr.Set("")

	finish := func(h client.Host, err error) {
		a.pairingBusy.Set(false)
		if err != nil {
			msg := formatClientErr(a.strPeek(), err)
			a.pairingErr.Set(msg)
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
		a.pairingErr.Set("")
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

func (a *App) saveLocalEnginePrefs(next client.LocalEnginePrefs) {
	prev := a.lastSavedEngPrefs
	if next == prev {
		return
	}
	if a.setLocalEnginePrefs != nil {
		if err := a.setLocalEnginePrefs(next); err != nil {
			a.localAutoStart.Set(prev.AutoStartOnLaunch)
			a.localStopOnExit.Set(prev.StopOnExit)
			a.setClientErr(err)
			return
		}
	}
	a.lastSavedEngPrefs = next
}

func (a *App) saveEnterToSend(v bool) {
	prev := a.lastSavedEnterToSend
	if v == prev {
		return
	}
	if a.setInputPrefs != nil {
		if err := a.setInputPrefs(client.InputPrefs{EnterToSend: v}); err != nil {
			a.enterToSend.Set(prev)
			a.setClientErr(err)
			return
		}
	}
	a.lastSavedEnterToSend = v
}

func (a *App) sessionModel(sess client.Session) string {
	if sess.Model != "" {
		return sess.Model
	}
	_, cap := a.providerStatusForHost(a.hostByIDPeek(sess.HostID), sess.Provider)
	return defaultModelForCap(cap)
}

func (a *App) setActiveSession(sess client.Session) {
	prev := a.activeSess.Peek()
	// Follow remote changes only while the composer still follows the old selection.
	if prev.Key() == sess.Key() && prev.Provider == sess.Provider && prev.Model != sess.Model && a.provider.Peek() == string(prev.Provider) && (a.model.Peek() == a.sessionModel(prev) || a.model.Peek() == "") {
		a.model.Set(a.sessionModel(sess))
	}
	if sess.ActiveTurnID != "" && (sess.ActiveTurnID != prev.ActiveTurnID || sess.Key() != prev.Key()) {
		// The local monotonic clock also works for an Engine on a different host.
		a.turnObservedAt.Set(time.Now())
	}
	if prev.Key() != sess.Key() {
		a.clearFoldTail()
	}
	if prev.Key() == sess.Key() && prev.ActiveTurnID != "" && a.ctx != nil {
		for _, g := range a.activityGroups {
			if g != nil && g.header != nil && g.header.turnID == prev.ActiveTurnID && g.open(prev) && !g.open(sess) {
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
}

// reconcileRows brings the view's rows to the client's items in place, so
// expanded tool panels and scroll anchors survive a resync.
func (a *App) reconcileRows(sess client.Session, items []client.Item) {
	cur := a.activeKey.Peek()
	rows := make([]*transcriptRow, len(items))
	byID := make(map[string]*transcriptRow, len(items))
	for i, it := range items {
		done := transcriptItemDone(sess, it)
		if existing, ok := a.rowByID[it.ID]; ok {
			existing.text.Set(it.Markdown)
			existing.done.Set(done)
			existing.updateTool(it.Tool)
			if it.Notice != nil && existing.notice != nil {
				existing.notice.Set(*it.Notice)
			}
			if it.Approval != nil && existing.decision != nil {
				existing.decision.Set(it.Approval.Decision)
			}
			rows[i] = existing
			byID[it.ID] = existing
			continue
		}
		r := newTranscriptRow(it)
		if done && !r.done.Peek() {
			r.done.Set(true)
		}
		rows[i] = r
		byID[r.id] = r
	}
	a.rowByID = byID
	a.setTranscriptRows(rows)
	if a.pendingRiseKey == cur {
		for i := len(rows) - 1; i >= 0; i-- {
			if rows[i].kind == client.ItemUserMessage {
				// Ignore stale reload snapshots sampled before sendMessage() created the new prompt.
				if rows[i].id != a.pendingRisePrevUserID {
					a.pendingRiseKey = client.SessionKey{}
					a.pendingRisePrevUserID = ""
					a.startRise(i)
				}
				break
			}
		}
	}
}

func (a *App) setTranscriptRows(rows []*transcriptRow) {
	delegationTurns := make(map[string]bool)
	for _, row := range rows {
		row.group = nil
		row.delGroup = nil
		if row.delegation && row.turnID != "" {
			delegationTurns[row.turnID] = true
		}
	}

	// Build contiguous runs so legacy items (turnID == "") can be keyed by their last
	// item (stable across loadEarlier prepends), while turn items split cleanly around
	// standalone delegation blocks without splitting around intermediate assistant messages.
	type runKind uint8
	const (
		runNone runKind = iota
		runActivity
		runDelegation
	)
	type groupedRun struct {
		kind   runKind
		turnID string
		rows   []*transcriptRow
	}
	var runs []groupedRun
	var actByTurn = make(map[string]int) // turnID -> index in runs for current segment before a delegation
	lastKind := runNone
	lastTurn := ""

	for _, row := range rows {
		if row.kind == client.ItemToolCall && row.tool != nil && row.turnID != "" &&
			delegationTurns[row.turnID] && isCompletedDelegationCall(row.tool.Peek()) {
			continue
		}
		if row.kind == client.ItemApproval && row.decision != nil && row.decision.Peek() == client.ApprovalApproved {
			continue
		}
		if row.delegation {
			if row.turnID != "" {
				// Any activity appearing after this delegation in the same turn starts a new activity block (Zeron parity).
				delete(actByTurn, row.turnID)
			}
			if lastKind == runDelegation && lastTurn == row.turnID {
				runs[len(runs)-1].rows = append(runs[len(runs)-1].rows, row)
			} else {
				runs = append(runs, groupedRun{kind: runDelegation, turnID: row.turnID, rows: []*transcriptRow{row}})
			}
			lastKind = runDelegation
			lastTurn = row.turnID
			continue
		}
		if row.isActivity() {
			if row.turnID != "" {
				if idx, ok := actByTurn[row.turnID]; ok {
					runs[idx].rows = append(runs[idx].rows, row)
				} else {
					actByTurn[row.turnID] = len(runs)
					runs = append(runs, groupedRun{kind: runActivity, turnID: row.turnID, rows: []*transcriptRow{row}})
				}
			} else if lastKind == runActivity && lastTurn == "" {
				runs[len(runs)-1].rows = append(runs[len(runs)-1].rows, row)
			} else {
				runs = append(runs, groupedRun{kind: runActivity, rows: []*transcriptRow{row}})
			}
			lastKind = runActivity
			lastTurn = row.turnID
			continue
		}
		if row.turnID == "" {
			lastKind = runNone
			lastTurn = ""
		} else if lastKind == runDelegation {
			lastKind = runNone
			lastTurn = ""
		}
	}

	groups := make(map[string]*activityGroup)
	delGroups := make(map[string]*delegationGroup)
	actSegCount := make(map[string]int)
	delSegCount := make(map[string]int)

	for _, run := range runs {
		if len(run.rows) == 0 {
			continue
		}
		switch run.kind {
		case runActivity:
			var key string
			if run.turnID != "" {
				n := actSegCount[run.turnID]
				actSegCount[run.turnID] = n + 1
				if n == 0 {
					key = "activity-turn:" + run.turnID
				} else {
					key = fmt.Sprintf("activity-turn:%s#%d", run.turnID, n)
				}
			} else {
				key = "activity:" + run.rows[len(run.rows)-1].id
			}
			group := a.activityGroups[key]
			if group == nil {
				group = &activityGroup{
					choice:  myui.NewSignal(activityAutomatic),
					folding: myui.NewSignal(false),
					members: myui.NewSignalFunc([]*transcriptRow(nil), slices.Equal),
				}
				group.header = &transcriptRow{id: key, turnID: run.turnID, group: group}
			}
			groups[key] = group
			for _, row := range run.rows {
				row.group = group
			}
			group.members.Set(run.rows)

		case runDelegation:
			var key string
			if run.turnID != "" {
				n := delSegCount[run.turnID]
				delSegCount[run.turnID] = n + 1
				if n == 0 {
					key = "delegation-turn:" + run.turnID
				} else {
					key = fmt.Sprintf("delegation-turn:%s#%d", run.turnID, n)
				}
			} else {
				key = "delegation:" + run.rows[len(run.rows)-1].id
			}
			dg := a.delegationGroups[key]
			if dg == nil {
				dg = &delegationGroup{
					id:      key,
					turnID:  run.turnID,
					open:    myui.NewSignal(true),
					members: myui.NewSignalFunc([]*transcriptRow(nil), slices.Equal),
				}
				dg.header = &transcriptRow{id: key, turnID: run.turnID, delGroup: dg}
			}
			delGroups[key] = dg
			for _, row := range run.rows {
				row.delGroup = dg
			}
			dg.members.Set(run.rows)
		}
	}

	a.replaceActivityGroups(groups)
	a.delegationGroups = delGroups
	a.rows.Set(rows)
}

func (a *App) replaceActivityGroups(groups map[string]*activityGroup) {
	for k, g := range a.activityGroups {
		if groups[k] != g {
			g.cancelEnter()
			g.cancelFold()
		}
	}
	a.activityGroups = groups
}

func (a *App) displayRows() []*transcriptRow {
	rows := a.rows.Get()
	sess := a.activeSess.Get()
	out := make([]*transcriptRow, 0, len(rows)+2)
	if a.hasMoreItems.Get() && len(rows) > 0 {
		out = append(out, a.loadEarlierRow)
	}
	for _, row := range rows {
		if dg := row.delGroup; dg != nil {
			if list := dg.members.Peek(); len(list) > 0 && row == list[0] {
				out = append(out, dg.header)
			}
			continue
		}
		if group := row.group; group != nil {
			if list := group.members.Peek(); len(list) > 0 && row == list[0] {
				out = append(out, group.header)
			}
			if !group.open(sess) && !group.folding.Get() {
				continue
			}
		} else if row.kind == client.ItemToolCall {
			// A historical record may have no decodable tool payload, or a completed delegation call superseded by a delegation block.
			continue
		} else if row.kind == client.ItemApproval && row.decision != nil && row.decision.Get() == client.ApprovalApproved {
			// Hide approved permission rows from the transcript (executed tool calls already live in the activity block), matching Zeron.
			continue
		}
		out = append(out, row)
	}
	if sess.State == client.SessionRunning {
		if len(rows) > 0 {
			last := rows[len(rows)-1]
			if last.belongsToActiveTurn(sess) && last.kind == client.ItemAssistantMessage && !last.done.Get() {
				return a.appendRunwayIfRisen(out)
			}
		}
		out = append(out, a.pendingThinkRow)
	}
	return a.appendRunwayIfRisen(out)
}

func (a *App) appendRunwayIfRisen(out []*transcriptRow) []*transcriptRow {
	if len(out) == 0 {
		return out
	}
	if a.foldTailActive.Get() {
		return append(out, a.runwayRow)
	}
	promptID := a.risenPromptID.Get()
	if promptID == "" {
		return out
	}
	for _, r := range out {
		if r.id == promptID {
			return append(out, a.runwayRow)
		}
	}
	return out
}

func (a *App) lastUserRowIDPeek() string {
	rows := a.rows.Peek()
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].kind == client.ItemUserMessage {
			return rows[i].id
		}
	}
	return ""
}

func (a *App) stopRiseGlideTimer() {
	if a.riseGlideCancel != nil {
		a.riseGlideCancel()
		a.riseGlideCancel = nil
	}
}

func (a *App) clearRise() {
	a.pendingRiseKey = client.SessionKey{}
	a.pendingRisePrevUserID = ""
	a.riseGlidePending = ""
	a.stopRiseGlideTimer()
	a.riseGliding.Set(false)
	a.risenPromptID.Set("")
	a.risenContentH.Set(0)
	a.clearFoldTail()
}

func (a *App) absorbFoldDelta(delta float32, anim myui.Animation) {
	if a.foldTailAdjust != nil {
		a.foldTailAdjust(delta, anim)
	}
}

func (a *App) clearFoldTail() {
	if a.stopHoldPlace != nil {
		a.stopHoldPlace()
	}
	if a.foldTailClear != nil {
		a.foldTailClear()
	} else {
		a.foldTailActive.Set(false)
	}
}

func (a *App) startRise(index int) {
	rows := a.rows.Peek()
	promptID := rows[index].id
	anchor := rows[index]
	if index > 0 && rows[index-1].turnID == anchor.turnID {
		if _, _, ok := rows[index-1].providerSwitch(); ok {
			anchor = rows[index-1]
			index--
		}
	}
	if promptID == "" {
		return
	}
	// Only add a tail runway when earlier messages exist above the sent prompt;
	// the very first message of a session is already positioned at the top.
	if index == 0 {
		a.clearRise()
		return
	}
	a.stopRiseGlideTimer()
	a.clearFoldTail()
	// Seed a conservative single-line user-bubble height (plus already-measured pendingThinkRow
	// if SessionRunning arrived before ItemUserMessage) so frame 1 runway does not overshoot.
	initialH := float32(52)
	if a.activeSess.Peek().State == client.SessionRunning && a.pendingThinkRow.measuredH > 0 {
		initialH += a.pendingThinkRow.measuredH
	}
	a.risenContentH.Set(initialH)
	a.risenPromptID.Set(anchor.id)
	if a.listEl == nil || !a.listEl.Valid() {
		return
	}
	if a.listEl.AtEnd() {
		// Hold the old conversation in place for 1 layout pass so List syncs the new prompt
		// and runway row, then glide smoothly to the top once the prompt row is measured.
		// Mark riseGliding so the "Jump to latest" pill does not flash during the 280ms glide.
		a.riseGlidePending = promptID
		a.riseGliding.Set(true)
		a.listEl.HoldPlace()
	} else {
		// Sending while scrolled far up in history: flush pending reactive list updates first
		// (critical inside c.Post batches so l.v.n includes the new prompt + runway row)
		// before scrolling straight to the newly risen prompt and re-engaging FollowEnd.
		a.riseGlidePending = ""
		a.riseGliding.Set(false)
		myui.Flush()
		a.listEl.ScrollToEnd()
	}
}

func (a *App) finishPendingRiseGlide(promptID string, ctx *myui.Context) {
	if a.riseGlidePending == "" || a.riseGlidePending != promptID {
		return
	}
	a.riseGlidePending = ""
	if a.listEl == nil || !a.listEl.Valid() {
		a.riseGliding.Set(false)
		return
	}
	display := myui.Untrack(a.displayRows)
	for i, r := range display {
		if r.id == a.risenPromptID.Peek() {
			a.listEl.ScrollTo(i, s.Start, myui.Animation{
				Duration: 280 * time.Millisecond,
				Ease:     myui.CubicBezier(.165, .84, .44, 1),
			})
			a.stopRiseGlideTimer()
			if ctx != nil {
				a.riseGlideCancel = ctx.After(300*time.Millisecond, func() {
					a.riseGlideCancel = nil
					a.riseGliding.Set(false)
				})
			} else {
				a.riseGliding.Set(false)
			}
			return
		}
	}
	a.riseGliding.Set(false)
}

func (a *App) isRowInRisenTurn(r *transcriptRow) bool {
	promptID := a.risenPromptID.Peek()
	if promptID == "" || r == nil || r == a.runwayRow || r == a.loadEarlierRow {
		return false
	}
	if r.id == promptID || r == a.pendingThinkRow {
		return true
	}
	rows := a.rows.Peek()
	for i := len(rows) - 1; i >= 0; i-- {
		cur := rows[i]
		if cur == r || (cur.group != nil && cur.group.header == r) || (cur.delGroup != nil && cur.delGroup.header == r) {
			return true
		}
		if cur.id == promptID {
			return false
		}
	}
	return false
}

func (a *App) risenTurnSignature() string {
	promptID := a.risenPromptID.Get()
	if promptID == "" {
		return ""
	}
	display := a.displayRows()
	var b strings.Builder
	inTurn := false
	for _, r := range display {
		if r == a.runwayRow {
			continue
		}
		if r.id == promptID {
			inTurn = true
		}
		if !inTurn {
			continue
		}
		b.WriteString(r.id)
		b.WriteByte('\n')
	}
	return b.String()
}

func (a *App) maybeClearFilledRise(sum float32) {
	if a.risenPromptID.Peek() == "" || a.riseGlidePending != "" || a.riseGliding.Peek() {
		return
	}
	if a.lastLogicalH > 0 && sum >= a.lastLogicalH && a.activeSess.Peek().State != client.SessionRunning {
		a.clearRise()
	}
}

func (a *App) syncRisenContentHeight() {
	promptID := a.risenPromptID.Peek()
	if promptID == "" {
		if a.risenContentH.Peek() != 0 {
			a.risenContentH.Set(0)
		}
		return
	}
	display := myui.Untrack(a.displayRows)
	inTurn := false
	var sum float32
	measured := 0
	for _, r := range display {
		if r == a.runwayRow {
			continue
		}
		if r.id == promptID {
			inTurn = true
		}
		if !inTurn {
			continue
		}
		if r.measuredH > 0 {
			sum += r.measuredH
			measured++
		}
	}
	if measured == 0 {
		return
	}
	if diff := sum - a.risenContentH.Peek(); diff > 0.005 || diff < -0.005 {
		a.risenContentH.Set(sum)
	}
	a.maybeClearFilledRise(sum)
}

func (a *App) startLocalEngineNow() {
	if a.startLocalEngine == nil || a.localEngineBusy.Peek() {
		return
	}
	a.localEngineBusy.Set(true)
	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
		defer cancel()
		err := a.startLocalEngine(ctx)
		finish := func() {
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
						a.selectSessionWithoutHistory(target, false)
						if a.activeKey.Peek() == target {
							a.revealSessionInSidebar(target)
						}
						break
					}
				}
				if a.activeHost.Peek() == "" {
					a.activeHost.Set(h.ID)
					a.syncDefaultProviderForHost(h)
					if target, restored, ok := a.pickBootstrapSession(h.ID); ok {
						a.selectSessionWithoutHistory(target, false)
						if restored && a.activeKey.Peek() == target {
							a.revealSessionInSidebar(target)
						}
					}
				}
				break
			}
		}
		if a.ctx != nil {
			a.ctx.Post(finish)
		} else {
			finish()
		}
	}
	if a.ctx == nil {
		run()
		return
	}
	go run()
}

func (a *App) stopLocalEngineNow() {
	if a.stopLocalEngine == nil || a.localEngineBusy.Peek() {
		return
	}
	a.localEngineBusy.Set(true)
	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		err := a.stopLocalEngine(ctx)
		finish := func() {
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
			stillPresent := false
			for _, h := range a.hosts.Peek() {
				if h.ID == curActive {
					stillPresent = true
					break
				}
			}
			if !stillPresent {
				if curActive != "" {
					a.compose.purgeHost(curActive)
					if a.pendingRestore.HostID == curActive {
						a.pendingRestore = client.SessionKey{}
					}
				}
				if hs := a.hosts.Peek(); len(hs) > 0 {
					next := hs[0]
					a.activeHost.Set(next.ID)
					a.syncDefaultProviderForHost(next)
					if target, restored, ok := a.pickBootstrapSession(next.ID); ok {
						a.selectSessionWithoutHistory(target, false)
						if restored && a.activeKey.Peek() == target {
							a.revealSessionInSidebar(target)
						}
						return
					}
				} else {
					a.activeHost.Set("")
				}
				a.compose.chats.Set(nil)
				a.compose.files.Set(nil)
				a.clearActiveSession()
				a.draftWorkspaceID.Set("")
				a.draftLocation.Set(client.SessionLocation{})
				if a.pendingRestore.SessionID == "" && curActive != "" && a.lastSavedSessionSnapshot().HostID == curActive && len(a.hosts.Peek()) > 0 {
					a.saveLastSession(client.SessionKey{})
				}
			}
		}
		if a.ctx != nil {
			a.ctx.Post(finish)
		} else {
			finish()
		}
	}
	if a.ctx == nil {
		run()
		return
	}
	go run()
}

func (a *App) ensureSharingLoaded(hostID string) {
	if hostID == "" || a.sharingLoadedHost == hostID {
		return
	}
	a.sharingLoadedHost = hostID
	if a.ctx != nil {
		a.ctx.Post(func() { a.refreshSharingState(hostID) })
		return
	}
	a.refreshSharingState(hostID)
}

func (a *App) refreshSharingState(hostID string) {
	mgr, ok := a.client.(client.HostSharingManager)
	if !ok || hostID == "" {
		return
	}
	a.sharingBusy.Set(true)
	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		st, err := mgr.RemoteAccessStatus(ctx, hostID)
		creds, _ := mgr.ListPairedCredentials(ctx, hostID)
		apply := func() {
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
		if a.ctx != nil {
			a.ctx.Post(apply)
		} else {
			apply()
		}
	}
	if a.ctx == nil {
		run()
		return
	}
	go run()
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
	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		st, err := mgr.SetRemoteAccess(ctx, hostID, enabled)
		creds, _ := mgr.ListPairedCredentials(ctx, hostID)
		apply := func() {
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
		if a.ctx != nil {
			a.ctx.Post(apply)
		} else {
			apply()
		}
	}
	if a.ctx == nil {
		run()
		return
	}
	go run()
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
	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		res, err := mgr.CreatePairingCode(ctx, hostID, cleanLabel)
		st, _ := mgr.RemoteAccessStatus(ctx, hostID)
		creds, _ := mgr.ListPairedCredentials(ctx, hostID)
		apply := func() {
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
		if a.ctx != nil {
			a.ctx.Post(apply)
		} else {
			apply()
		}
	}
	if a.ctx == nil {
		run()
		return
	}
	go run()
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

// refreshPairedDevices reloads the device list quietly, so presence updates do not disable
// the sharing controls the way a full refresh does.
func (a *App) refreshPairedDevices(hostID string) {
	mgr, ok := a.client.(client.HostSharingManager)
	if !ok || hostID == "" {
		return
	}
	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		creds, err := mgr.ListPairedCredentials(ctx, hostID)
		apply := func() {
			if err == nil && a.sharingLoadedHost == hostID {
				a.sharingCreds.Set(creds)
			}
		}
		if a.ctx != nil {
			a.ctx.Post(apply)
		} else {
			apply()
		}
	}
	if a.ctx == nil {
		run()
		return
	}
	go run()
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
	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var firstErr error
		for _, id := range ids {
			if err := mgr.RevokePairedCredential(ctx, hostID, id); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		creds, _ := mgr.ListPairedCredentials(ctx, hostID)
		apply := func() {
			a.sharingBusy.Set(false)
			if firstErr != nil {
				a.notifyToast(formatClientErr(a.strPeek(), firstErr), "error")
			}
			a.sharingCreds.Set(creds)
		}
		if a.ctx != nil {
			a.ctx.Post(apply)
		} else {
			apply()
		}
	}
	if a.ctx == nil {
		run()
		return
	}
	go run()
}

func (a *App) revokePairedCredential(hostID, credID string) {
	mgr, ok := a.client.(client.HostSharingManager)
	if !ok || hostID == "" || credID == "" || a.sharingBusy.Peek() {
		return
	}
	a.sharingBusy.Set(true)
	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := mgr.RevokePairedCredential(ctx, hostID, credID)
		creds, _ := mgr.ListPairedCredentials(ctx, hostID)
		apply := func() {
			a.sharingBusy.Set(false)
			if err != nil {
				a.sharingErr.Set(formatClientErr(a.strPeek(), err))
				return
			}
			a.sharingCreds.Set(creds)
		}
		if a.ctx != nil {
			a.ctx.Post(apply)
		} else {
			apply()
		}
	}
	if a.ctx == nil {
		run()
		return
	}
	go run()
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
	a.deletePictures(client.SessionKey{HostID: hostID})
	a.githubCache.Forget(client.SessionKey{HostID: hostID}, a.githubCacheError)
	delete(a.organizations, hostID)
	a.forgetSidebarScope(hostID, "")
	delete(a.certPinDrafts, hostID)
	delete(a.certPinErrs, hostID)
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
	a.draftWorkspaceID.Set("")
	a.draftLocation.Set(client.SessionLocation{})
	if hs := a.hosts.Peek(); len(hs) > 0 {
		next := hs[0]
		a.activeHost.Set(next.ID)
		a.syncDefaultProviderForHost(next)
		if target, restored, ok := a.pickBootstrapSession(next.ID); ok {
			a.selectSessionWithoutHistory(target, false)
			if restored && a.activeKey.Peek() == target {
				a.revealSessionInSidebar(target)
			}
		} else {
			a.clearActiveSession()
			if a.pendingRestore.SessionID == "" {
				a.saveLastSession(client.SessionKey{})
			}
		}
	} else {
		a.activeHost.Set("")
		a.clearActiveSession()
		if a.pendingRestore.SessionID == "" {
			a.saveLastSession(client.SessionKey{})
		}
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
				a.compose.files.Set(nil)
				a.activeKey.Set(client.SessionKey{})
				a.resetLoadingEarlier()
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
					a.selectSessionWithoutHistory(target, false)
					if a.activeKey.Peek() == target {
						a.revealSessionInSidebar(target)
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
			if a.draft.Peek() != "" || len(a.compose.files.Peek()) != 0 || len(a.compose.chats.Peek()) != 0 {
				return
			}
			if target, restored, ok := a.pickBootstrapSession(ev.HostID); ok {
				a.selectSessionWithoutHistory(target, false)
				if restored && a.activeKey.Peek() == target {
					a.revealSessionInSidebar(target)
				}
			} else {
				if ev.Host != nil && ev.Host.ConnState == client.ConnConnected {
					if saved := a.lastSavedSessionSnapshot(); saved.HostID == ev.HostID && !liveIDs[saved.SessionID] && a.pendingRestore.SessionID == "" {
						a.saveLastSession(client.SessionKey{})
					}
				}
				if ev.Host != nil && (a.activeHost.Peek() == "" || a.activeHost.Peek() == ev.HostID) {
					a.activeHost.Set(ev.HostID)
					a.syncDefaultProviderForHost(*ev.Host)
				}
			}
		} else if ev.Host != nil && ev.HostID == curKey.HostID {
			a.syncDefaultProviderForHost(*ev.Host)
		}

	case client.EventSessionUpdated:
		if ev.Session != nil && ev.Session.HostID == ev.HostID && ev.Session.ID == ev.SessionID {
			if a.lane == nil {
				defer a.advanceQueue(*ev.Session)
			}
			if ev.Session.State == client.SessionIdle {
				a.markVisibleRead(ev.Session.Key(), a.client.SessionSeq(ev.Session.Key()))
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
		a.refreshDirectory()
		if cur := a.activeKey.Peek(); ev.HostID == cur.HostID && ev.SessionID == cur.SessionID && ev.Session != nil {
			prev := a.activeSess.Peek()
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
			switch ev.Session.State {
			case client.SessionIdle, client.SessionError, client.SessionWaitingSubagents:
				for _, r := range a.rows.Peek() {
					if (r.kind == client.ItemThinking || r.kind == client.ItemAssistantMessage) && !r.done.Peek() {
						r.done.Set(true)
					}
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
		sess = a.normalizeVisibleSessionError(sess)
		defer a.advanceQueue(sess)
		a.setActiveSession(sess)
		a.activeSeq = a.client.SessionSeq(cur)
		a.markVisibleRead(cur, a.activeSeq)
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
		a.rowByID[r.id] = r
		a.setTranscriptRows(append(a.rows.Peek(), r))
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
			r.text.Set(ev.Item.Markdown)
			r.done.Set(!ev.Item.Streaming)
			if ev.Item.Notice != nil && r.notice != nil {
				r.notice.Set(*ev.Item.Notice)
			}
			if r.updateTool(ev.Item.Tool) {
				a.setTranscriptRows(a.rows.Peek())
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
			if ev.Item.Approval.Decision == client.ApprovalApproved {
				a.setTranscriptRows(a.rows.Peek())
			}
		}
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

func (a *App) persistAgentPrefs(next client.AgentPrefs) {
	cp := next.Clone()
	a.agentPrefs.Set(cp)
	if st := a.organizations[a.settingsTargetHostPeek().ID]; st != nil {
		o := st.desired()
		o.Agents = protocol.AgentPreferences(cp)
		a.writeOrganization(a.settingsTargetHostPeek().ID, st, o)
	} else if a.setAgentPrefs != nil {
		if err := a.setAgentPrefs(cp); err != nil {
			a.notifyToast(err.Error(), "error")
		}
	}
	a.syncActiveModelAfterPrefChange()
}

func (a *App) setProviderEnabled(p client.Provider, enabled bool) {
	prefs := a.agentPrefs.Peek().Clone()
	if enabled {
		delete(prefs.DisabledProviders, string(p))
	} else {
		prefs.DisabledProviders[string(p)] = true
	}
	if sig, ok := a.providerEnableSigs[p]; ok && sig.Peek() != enabled {
		sig.Set(enabled)
	}
	a.persistAgentPrefs(prefs)
}

func (a *App) setModelEnabled(p client.Provider, model string, enabled bool) {
	prefs := a.agentPrefs.Peek().Clone()
	key := client.ModelPrefKey(p, model)
	if enabled {
		delete(prefs.DisabledModels, key)
	} else {
		prefs.DisabledModels[key] = true
	}
	if sig, ok := a.modelEnableSigs[key]; ok && sig.Peek() != enabled {
		sig.Set(enabled)
	}
	a.persistAgentPrefs(prefs)
}

func (a *App) toggleFavoriteModel(p client.Provider, model string) {
	prefs := a.agentPrefs.Peek().Clone()
	key := client.ModelPrefKey(p, model)
	if prefs.FavoriteModels[key] {
		delete(prefs.FavoriteModels, key)
	} else {
		prefs.FavoriteModels[key] = true
	}
	a.persistAgentPrefs(prefs)
}

func (a *App) addCustomModel(p client.Provider, raw string) {
	mdl := strings.TrimSpace(raw)
	if mdl == "" {
		return
	}
	prefs := a.agentPrefs.Peek().Clone()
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
	a.persistAgentPrefs(prefs)
}

func (a *App) removeCustomModel(p client.Provider, mdl string) {
	prefs := a.agentPrefs.Peek().Clone()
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
	a.persistAgentPrefs(prefs)
}

func (a *App) syncActiveModelAfterPrefChange() {
	prefs := a.agentPrefs.Peek()
	curProv := client.Provider(a.provider.Peek())
	curMdl := a.model.Peek()
	if prefs.IsProviderEnabled(curProv) && (curMdl == "" || prefs.IsModelEnabled(curProv, curMdl)) {
		return
	}
	h := a.currentHostPeek()
	for _, spec := range supportedProvidersCatalog {
		if !prefs.IsProviderEnabled(spec.provider) {
			continue
		}
		installed, cap := a.providerStatusForHost(h, spec.provider)
		if !installed {
			continue
		}
		for _, mdl := range a.allModelsForProvider(spec, cap, prefs) {
			if prefs.IsModelEnabled(spec.provider, mdl) {
				a.provider.Set(string(spec.provider))
				a.model.Set(mdl)
				a.normalizePermissionFor(h, spec.provider, a.activeSess.Peek())
				return
			}
		}
	}
}

func (a *App) providerStatusForHost(h client.Host, prov client.Provider) (bool, client.ProviderCapability) {
	for _, cap := range h.Providers {
		if cap.Provider == prov {
			return cap.Available, cap
		}
	}
	if a.supportsConnSimulation() {
		// Prototype mock mode treats catalog providers as installed so switches and model toggles can be tested smoothly.
		for _, spec := range supportedProvidersCatalog {
			if spec.provider == prov {
				return true, client.ProviderCapability{
					Provider:        prov,
					Available:       true,
					ReasoningEffort: prov == client.ProviderCodex || prov == client.ProviderPi,
					Models:          spec.defaultModels,
				}
			}
		}
	}
	return false, client.ProviderCapability{Provider: prov}
}

func (a *App) lookupModelInfo(h client.Host, prov client.Provider, modelID string) (client.ModelInfo, bool) {
	_, cap := a.providerStatusForHost(h, prov)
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
	installed, cap := a.providerStatusForHost(h, prov)
	if !installed {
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
	_, cap := a.providerStatusForHost(h, prov)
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

func (a *App) allModelInfosForProvider(spec providerSpec, cap client.ProviderCapability, prefs client.AgentPrefs) []client.ModelInfo {
	seen := make(map[string]bool)
	var out []client.ModelInfo
	if len(cap.ModelCatalog) > 0 {
		for _, m := range cap.ModelCatalog {
			if m.ID != "" && !seen[m.ID] {
				seen[m.ID] = true
				if m.DisplayName == "" {
					m.DisplayName = m.ID
				}
				out = append(out, m)
			}
		}
	} else {
		base := cap.Models
		if len(base) == 0 && !cap.Available {
			base = spec.defaultModels
		}
		for _, id := range base {
			if id != "" && !seen[id] {
				seen[id] = true
				out = append(out, client.ModelInfo{ID: id, DisplayName: id})
			}
		}
	}
	for _, id := range prefs.CustomModels[string(spec.provider)] {
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, client.ModelInfo{ID: id, DisplayName: id})
		}
	}
	return out
}

func (a *App) allModelsForProvider(spec providerSpec, cap client.ProviderCapability, prefs client.AgentPrefs) []string {
	infos := a.allModelInfosForProvider(spec, cap, prefs)
	out := make([]string, len(infos))
	for i, m := range infos {
		out[i] = m.ID
	}
	return out
}

func (a *App) openProviderConfig(p client.Provider) {
	h := a.settingsTargetHostPeek()
	_, cap := a.providerStatusForHost(h, p)
	a.configBinPath.Set(cap.BinaryPath)
	a.configNewModel.Set("")
	a.configBinSaving.Set(false)
	a.configProviderID.Set(string(p))
}

func (a *App) closeProviderConfig() {
	a.configProviderID.Set("")
	a.configNewModel.Set("")
}

func (a *App) postUI(fn func()) {
	if a.ctx != nil {
		a.ctx.Post(fn)
	} else {
		fn()
	}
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
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cap, err := pm.ConfigureProvider(ctx, h.ID, p, binPath)
		a.postUI(func() {
			a.configBinSaving.Set(false)
			if err != nil {
				a.notifyToast(err.Error(), "error")
				return
			}
			a.configBinPath.Set(cap.BinaryPath)
			a.notifyToast(a.strPeek().PathSaved, "success")
		})
	}()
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
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		cap, err := pm.InstallProvider(ctx, h.ID, p)
		a.postUI(func() {
			a.installingProvider.Set("")
			if err != nil {
				a.notifyToast(err.Error(), "error")
				return
			}
			if a.configProviderID.Peek() == string(p) {
				a.configBinPath.Set(cap.BinaryPath)
			}
			if cap.Available {
				a.notifyToast(providerDisplayName(p)+" "+a.strPeek().ProviderInstalled, "success")
			} else {
				a.notifyToast(a.strPeek().ErrProviderUnavailable, "warning")
			}
		})
	}()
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
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := pm.RefreshProviders(ctx, hostID)
		a.postUI(func() {
			a.refreshingProviders.Set(false)
			if err != nil {
				a.reconnectHost(hostID)
			}
		})
	}()
}
