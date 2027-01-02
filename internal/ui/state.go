package ui

import (
	"context"
	"maps"
	"reflect"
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
	SidebarStore        *client.PrefsStore
	// GetInputPrefs / SetInputPrefs persist composer Enter-to-send behavior.
	GetInputPrefs func() client.InputPrefs
	SetInputPrefs func(client.InputPrefs) error
	// GetLastSession / SetLastSession persist the last opened session across restarts.
	GetLastSession func() client.SessionKey
	SetLastSession func(client.SessionKey) error
	// GetAppPrefs / SetAppPrefs persist client preferences across restarts.
	GetAppPrefs func() client.AppPrefs
	SetAppPrefs func(client.AppPrefs) error
	// DataDir and AppVersion supply display metadata for Settings -> General; the
	// viewer saves copies of pictures into the directory the sent pictures are
	// kept in under DataDir.
	DataDir    string
	AppVersion string
	// Desktop platform hooks (nil on platforms or modes that do not support them).
	SetAlwaysOnTop   func(bool)
	GetOpenAtLogin   func() bool
	SetOpenAtLogin   func(bool) error
	SetKeepAwake     func(bool)
	SendNotification func(title, subtitle, body string, silent bool)
	IsAppActive      func() bool
	SetBadgeCount    func(int)
	// StartLocalEngine / StopLocalEngine control the bundled desktop local Engine on demand.
	StartLocalEngine func(context.Context) error
	StopLocalEngine  func(context.Context) error
}

// App owns the shared native UI view model backed strictly by client.Client.
type App struct {
	mainPane            myui.Element
	lanePane            myui.Element
	visibleLane         *App
	lane                *conversationLane
	pictureStore        *client.PictureStore
	thumbReads          chan struct{}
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
	getInputPrefs       func() client.InputPrefs
	setInputPrefs       func(client.InputPrefs) error
	setLastSession      func(client.SessionKey) error
	getAppPrefs         func() client.AppPrefs
	setAppPrefs         func(client.AppPrefs) error
	dataDir             string
	appVersion          string
	setAlwaysOnTopHook  func(bool)
	getOpenAtLoginHook  func() bool
	setOpenAtLoginHook  func(bool) error
	setKeepAwake        func(bool)
	sendNotification    func(title, subtitle, body string, silent bool)
	isAppActive         func() bool
	setBadgeCount       func(int)
	startLocalEngine    func(context.Context) error
	stopLocalEngine     func(context.Context) error
	nowFunc             func() time.Time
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

	// Embedded independent UI sub-states
	appPrefsUI
	remotePairingUI
	hostSharingUI
	providerConfigUI
	workspaceManageUI
	transcriptRiseUI
	lastSessionSync
	find  transcriptFindUI
	quote transcriptQuoteUI

	// Multi-host & session state
	hosts                     *myui.Signal[[]client.Host]
	hostFilter                *myui.Signal[string] // "" = all hosts, or specific hostID
	workspacesByH             *myui.Signal[map[string][]client.Workspace]
	sessionsByH               *myui.Signal[map[string][]client.Session]
	activeHost                *myui.Signal[string]
	settingsHost              *myui.Signal[string] // independent host selector scoped strictly to Settings -> Agent / Workspaces
	settingsWorktreeProjectID *myui.Signal[string] // selected workspace inside Settings -> Worktrees -> Per-project settings
	worktreeProjectGuard      *worktreeProjectGuard
	draftWorkspaceID          *myui.Signal[string] // target workspace when composing an ephemeral new session
	worktreeSetupDismissed    map[client.SessionKey]string
	worktreeSetupDismissRev   *myui.Signal[int]
	draftLocation             *myui.Signal[client.SessionLocation]
	locationMenuOpen          *myui.Signal[bool]
	preparingLocation         *myui.Signal[bool]
	creatingSessions          map[sessionCreationTarget]bool
	creatingRevision          *myui.Signal[int]
	forkingSessions           map[client.SessionKey]struct{}
	forkingSignal             *myui.Signal[map[client.SessionKey]struct{}]
	regeneratingTitleSessions map[client.SessionKey]struct{}
	regeneratingTitleSignal   *myui.Signal[map[client.SessionKey]struct{}]
	resolvingApprovals        map[pendingApprovalKey]bool
	approvalRevision          *myui.Signal[int]
	activeKey                 *myui.Signal[client.SessionKey]
	rewindTarget              *myui.Signal[rewindTarget]
	activeSess                *myui.Signal[client.Session]
	activeSeq                 int64
	rows                      *myui.Signal[[]*transcriptRow]
	rowByID                   map[string]*transcriptRow
	activityGroups            map[string]*activityGroup
	delegationGroups          map[string]*delegationGroup
	groupState                transcriptGroupState
	transcriptIndex           transcriptIndex
	displayCacheRev           *myui.Signal[uint64]
	displayCache              transcriptDisplayCache
	pendingApprovalMemo       *myui.Memo[*transcriptRow]
	activeTurnPhaseMemo       *myui.Memo[turnPhaseState]
	locateGen                 uint64
	selectGen                 uint64
	selectDoneGen             uint64
	loadEarlierRow            *transcriptRow
	pendingThinkRow           *transcriptRow
	runwayRow                 *transcriptRow
	turnObservedAt            *myui.Signal[time.Time]
	lastTurnActivityAt        *myui.Signal[time.Time]
	modelSilent               *myui.Signal[bool]
	modelSilentCancel         func()
	modelSilentThreshold      time.Duration
	hasMoreItems              *myui.Signal[bool]
	loadingEarlier            *myui.Signal[bool]
	loadingEarlierGen         uint64
	diffs                     *myui.Signal[[]*diffEntry]
	selectedDif               *myui.Signal[string]
	diffLayout                *myui.Signal[int] // 0 unified, 1 split
	seenErrorSessions         map[client.SessionKey]sessionErrorMark
	deleteMu                  sync.Mutex
	deletingSessions          map[client.SessionKey]struct{}
	deletingRoots             map[client.SessionKey]struct{}
	deletingSignal            *myui.Signal[map[client.SessionKey]struct{}]
	stopMu                    sync.Mutex
	stopping                  map[client.SessionKey]struct{}
	stoppingSignal            *myui.Signal[map[client.SessionKey]struct{}]

	// Composer state
	draft                *myui.Signal[string]
	provider             *myui.Signal[string]
	model                *myui.Signal[string]
	permission           *myui.Signal[string]
	reasoningEffort      *myui.Signal[float64] // 0=Low, 1=Medium, 2=High, 3=Max (driven by ui.SliderBase)
	modelPickerTab       *myui.Signal[string]  // "favorites" or provider id ("codex", "pi", "claude")
	modelSearchQuery     *myui.Signal[string]
	composerEl           *myui.TextAreaElement
	pendingComposerFocus bool

	// Command palette & settings search
	paletteOpen    *myui.Signal[bool]
	paletteMode    *myui.Signal[int] // 0=Search/Commands, 1=Project Picker
	paletteQuery   *myui.Signal[string]
	paletteScope   *myui.Signal[int] // 0=All, 1=Sessions, 2=Projects, 3=Commands, 4=Settings
	settingsSearch *myui.Signal[string]

	// Layout & overlays
	sidebarOpen                 *myui.Signal[bool]
	sectionEditing              *myui.Signal[client.SidebarGroupKey]
	sectionEditName             *myui.Signal[string]
	sectionEditFresh            bool
	sessionRenaming             *myui.Signal[client.SessionKey]
	sessionRenameDraft          *myui.Signal[string]
	sessionRenameFresh          bool
	sidebarPrefs                *myui.Signal[client.SidebarPrefs]
	activityRecentSig           *myui.Signal[bool]
	activityWorkingSig          *myui.Signal[bool]
	organizations               map[string]*organizationState
	githubCache                 *client.GitHubStatusCache
	sidebarStore                *client.PrefsStore
	sidebarWrite                chan error
	sidebarPending              bool
	sidebarSaved                client.SidebarPrefs
	sidebarStepping             bool
	autoSelecting               bool
	sidebarRestoringSettings    bool
	historyDraft                *homeDraft
	homeDrafts                  map[string]*homeDraft // unsent new-session drafts by host, kept until sent or cleared
	sidebarRows                 map[client.SessionKey]myui.Element
	sidebarSessions             map[client.SessionKey]*myui.Signal[sidebarSessionData]
	sidebarSessionsSyncGen      uint64
	sessionJourney              map[client.SessionKey]*myui.Signal[sidebarJourneyInfo]
	journeyProbed               map[string]time.Time
	sidebarGitHubLoading        map[client.SessionKey]sidebarGitHubInFlight
	sidebarGitHubReqSeq         uint64
	pendingSidebarScroll        client.SessionKey
	sidebarScrollCancel         func()
	inspectorOpen               *myui.Signal[bool]
	inspectorExpanded           *myui.Signal[bool]
	inspectorTab                *myui.Signal[int] // 0 Diff, 1 Host
	settingsOpen                *myui.Signal[bool]
	settingsSection             *myui.Signal[int] // 0 Appearance, 1 Hosts, 2 Shortcuts
	mobileInspector             *myui.Signal[bool]
	mobileSettings              *myui.Signal[bool]
	mobileSettingsSection       *myui.Signal[int] // mobileSettingsIndex (-1) = index, >=0 = section detail
	mobileViewOptions           *myui.Signal[bool]
	desktopViewOptions          *myui.Signal[bool]
	sidebarWidth                *myui.Signal[float32]
	sidebarBack, sidebarForward []sidebarRoute
	historyRevision             *myui.Signal[int]
	panelListenerSeq            uint64
	panelListeners              map[uint64]func(client.Event)
	panelSessions               map[string]*panelSessionState
	githubAvatars               map[string]githubBitmap
	githubPreviews              map[githubPreviewKey]*myui.Signal[githubPreviewEntry]
	githubPreviewLoading        map[githubPreviewKey]bool
	githubPreviewHostGen        map[string]uint64
	ghCompletionCache           *ghCompletionCache
	inspectorWidth              *myui.Signal[float32]
	router                      *myui.Router
	listEl                      *myui.ListElement[*transcriptRow, string]
	unseenSinceScroll           *myui.Signal[int]
	bannerErr                   *myui.Signal[string]

	// Desktop recursive split-pane tree state (shell App only)
	splitRoot           *myui.Signal[*client.SplitNode]
	splitFocusedID      *myui.Signal[string]
	splitPrimaryID      string
	splitSeq            uint64
	splitPanes          map[string]*splitPaneRuntime
	splitRatios         map[string]*myui.Signal[float32]
	splitCards          map[string]myui.Element
	splitDrag           *myui.Signal[splitDragState]
	splitPendingRestore *client.SplitLayoutState
	splitRestoring      bool

	// Popover & dialog states
	hostFilterOpen *myui.Signal[bool]
	permMenuOpen   *myui.Signal[bool]
	modelMenuOpen  *myui.Signal[bool]
	pendingWebLink *myui.Signal[webLinkConfirm]
	archiveConfirm *myui.Signal[*client.Session]
	deleteConfirm  *myui.Signal[*client.Session]

	mdOpts        markdown.Options
	sessionMDOpts *markdown.Options
	sessionMDKey  sessionMDKey
	light         *myui.Theme
	dark          *myui.Theme
	unsubEvt      func()
}

// NewApp creates a Shoal UI instance wired strictly to c.
func NewApp(c client.Client, opts Options) *App {
	a := newConversationState(c, opts)
	a.initSplitState(a.appPrefs.Peek())
	cache, err := opts.SidebarStore.GitHubStatuses()
	a.githubCache = cache
	if err != nil {
		a.setClientErr(err)
	}
	a.refreshDirectory()
	for _, h := range a.hosts.Peek() {
		a.syncOrganization(h)
		a.githubCache.Reconcile(h, a.sessionsByH.Peek()[h.ID], a.githubCacheError)
	}
	a.restoreOrBootstrapSession()
	a.restoreSplitLayoutIfReady()
	return a
}

// Build independent conversation signals without selecting a host or activating a client subscription.
func newConversationState(c client.Client, opts Options) *App {
	initEngPrefs := client.DefaultLocalEnginePrefs()
	if opts.GetLocalEnginePrefs != nil {
		initEngPrefs = opts.GetLocalEnginePrefs()
	}
	initInputPrefs := client.DefaultInputPrefs()
	if opts.GetInputPrefs != nil {
		initInputPrefs = opts.GetInputPrefs()
	}
	initAppPrefs := client.DefaultAppPrefs()
	if opts.GetAppPrefs != nil {
		initAppPrefs = opts.GetAppPrefs().Clone().Normalized()
	} else {
		initAppPrefs.Theme = themeModeToString(opts.Theme)
		initAppPrefs.Language = langToString(opts.Lang)
	}
	initOpenAtLogin := false
	if opts.GetOpenAtLogin != nil {
		initOpenAtLogin = opts.GetOpenAtLogin()
	}
	var initLastSession client.SessionKey
	if initAppPrefs.RestoreLastSession && opts.GetLastSession != nil {
		k := opts.GetLastSession()
		if k.HostID != "" && k.SessionID != "" {
			initLastSession = k
		}
	}
	initDiffLayout := 0
	if initAppPrefs.DefaultDiffLayout == "split" {
		initDiffLayout = 1
	}
	initSidebarPrefs := opts.SidebarStore.LoadSidebar()
	a := &App{
		client:                    c,
		compose:                   newComposerState(),
		pictureStore:              opts.PictureStore,
		thumbReads:                make(chan struct{}, thumbnailReads),
		pickFiles:                 opts.PickFiles,
		saveAttachment:            opts.SaveAttachment,
		openAttachment:            opts.OpenAttachment,
		revealPath:                opts.RevealPath,
		openPath:                  opts.OpenPath,
		pickDirectory:             opts.PickDirectory,
		onThemeChange:             opts.OnThemeChange,
		getLocalEnginePrefs:       opts.GetLocalEnginePrefs,
		setLocalEnginePrefs:       opts.SetLocalEnginePrefs,
		getInputPrefs:             opts.GetInputPrefs,
		setInputPrefs:             opts.SetInputPrefs,
		setLastSession:            opts.SetLastSession,
		getAppPrefs:               opts.GetAppPrefs,
		setAppPrefs:               opts.SetAppPrefs,
		dataDir:                   opts.DataDir,
		appVersion:                opts.AppVersion,
		setAlwaysOnTopHook:        opts.SetAlwaysOnTop,
		getOpenAtLoginHook:        opts.GetOpenAtLogin,
		setOpenAtLoginHook:        opts.SetOpenAtLogin,
		setKeepAwake:              opts.SetKeepAwake,
		sendNotification:          opts.SendNotification,
		isAppActive:               opts.IsAppActive,
		setBadgeCount:             opts.SetBadgeCount,
		startLocalEngine:          opts.StartLocalEngine,
		stopLocalEngine:           opts.StopLocalEngine,
		themeMode:                 myui.NewSignal(opts.Theme),
		lang:                      myui.NewSignal(opts.Lang),
		enterToSend:               myui.NewSignal(initInputPrefs.EnterToSend),
		lastSavedEnterToSend:      initInputPrefs.EnterToSend,
		localAutoStart:            myui.NewSignal(initEngPrefs.AutoStartOnLaunch),
		localStopOnExit:           myui.NewSignal(initEngPrefs.StopOnExit),
		localEngineBusy:           myui.NewSignal(false),
		lastSavedEngPrefs:         initEngPrefs,
		appPrefsUI:                newAppPrefsUI(initAppPrefs, initOpenAtLogin),
		remotePairingUI:           newRemotePairingUI(),
		hostSharingUI:             newHostSharingUI(),
		providerConfigUI:          newProviderConfigUI(),
		workspaceManageUI:         newWorkspaceManageUI(),
		transcriptRiseUI:          newTranscriptRiseUI(),
		lastSessionSync:           newLastSessionSync(initLastSession),
		find:                      newTranscriptFindUI(),
		quote:                     newTranscriptQuoteUI(),
		hosts:                     myui.NewSignalFunc[[]client.Host](nil, nil),
		worktreeSetupDismissed:    make(map[client.SessionKey]string),
		worktreeSetupDismissRev:   myui.NewSignal(0),
		hostFilter:                myui.NewSignal(""),
		workspacesByH:             myui.NewSignalFunc[map[string][]client.Workspace](nil, nil),
		sessionsByH:               myui.NewSignalFunc[map[string][]client.Session](nil, nil),
		sidebarSessions:           make(map[client.SessionKey]*myui.Signal[sidebarSessionData]),
		activeHost:                myui.NewSignal(""),
		settingsHost:              myui.NewSignal(""),
		settingsWorktreeProjectID: myui.NewSignal(""),
		worktreeProjectGuard:      newWorktreeProjectGuard(),
		draftWorkspaceID:          myui.NewSignal(""),
		draftLocation:             myui.NewSignal(client.SessionLocation{}),
		locationMenuOpen:          myui.NewSignal(false),
		preparingLocation:         myui.NewSignal(false),
		creatingSessions:          make(map[sessionCreationTarget]bool),
		creatingRevision:          myui.NewSignal(0),
		forkingSessions:           make(map[client.SessionKey]struct{}),
		forkingSignal:             myui.NewSignalFunc(map[client.SessionKey]struct{}{}, nil),
		regeneratingTitleSessions: make(map[client.SessionKey]struct{}),
		regeneratingTitleSignal:   myui.NewSignalFunc(map[client.SessionKey]struct{}{}, nil),
		resolvingApprovals:        make(map[pendingApprovalKey]bool),
		approvalRevision:          myui.NewSignal(0),
		activeKey:                 myui.NewSignal(client.SessionKey{}),
		historyRevision:           myui.NewSignal(0),
		homeDrafts:                make(map[string]*homeDraft),
		rewindTarget:              myui.NewSignal(rewindTarget{}),
		activeSess:                myui.NewSignalFunc(client.Session{}, nil),
		rows:                      myui.NewSignalFunc[[]*transcriptRow](nil, nil),
		rowByID:                   make(map[string]*transcriptRow),
		displayCacheRev:           myui.NewSignal[uint64](0),
		displayCache:              transcriptDisplayCache{memoBufIdx: -1},
		loadEarlierRow:            &transcriptRow{id: "__load_earlier__"},
		pendingThinkRow:           &transcriptRow{id: "__thinking_pending__"},
		runwayRow:                 &transcriptRow{id: "__send_runway__"},
		turnObservedAt:            myui.NewSignal(time.Time{}),
		lastTurnActivityAt:        myui.NewSignal(time.Time{}),
		modelSilent:               myui.NewSignal(false),
		modelSilentThreshold:      defaultModelSilentThreshold,
		hasMoreItems:              myui.NewSignal(false),
		loadingEarlier:            myui.NewSignal(false),
		diffs:                     myui.NewSignalFunc[[]*diffEntry](nil, nil),
		selectedDif:               myui.NewSignal(""),
		diffLayout:                myui.NewSignal(initDiffLayout),
		seenErrorSessions:         make(map[client.SessionKey]sessionErrorMark),
		deletingSessions:          make(map[client.SessionKey]struct{}),
		deletingRoots:             make(map[client.SessionKey]struct{}),
		deletingSignal:            myui.NewSignalFunc(map[client.SessionKey]struct{}{}, nil),
		stopping:                  map[client.SessionKey]struct{}{},
		stoppingSignal:            myui.NewSignalFunc(map[client.SessionKey]struct{}{}, nil),
		draft:                     myui.NewSignal(""),
		provider:                  myui.NewSignal(""),
		model:                     myui.NewSignal(""),
		permission:                myui.NewSignal(initAppPrefs.DefaultPermission),
		reasoningEffort:           myui.NewSignal(2.0), // High default matching Zeron
		modelPickerTab:            myui.NewSignal(""),
		modelSearchQuery:          myui.NewSignal(""),
		paletteOpen:               myui.NewSignal(false),
		paletteMode:               myui.NewSignal(0),
		paletteQuery:              myui.NewSignal(""),
		paletteScope:              myui.NewSignal(0),
		settingsSearch:            myui.NewSignal(""),
		sidebarOpen:               myui.NewSignal(true),
		sidebarStore:              opts.SidebarStore,
		sectionEditing:            myui.NewSignal(client.SidebarGroupKey{}),
		sectionEditName:           myui.NewSignal(""),
		sessionRenaming:           myui.NewSignal(client.SessionKey{}),
		sessionRenameDraft:        myui.NewSignal(""),
		sidebarPrefs:              myui.NewSignalFunc(initSidebarPrefs, nil),
		activityRecentSig:         myui.NewSignal(initSidebarPrefs.Recent),
		activityWorkingSig:        myui.NewSignal(initSidebarPrefs.WorkingShelf),
		inspectorOpen:             myui.NewSignal(false),
		inspectorExpanded:         myui.NewSignal(false),
		inspectorTab:              myui.NewSignal(0),
		settingsOpen:              myui.NewSignal(false),
		settingsSection:           myui.NewSignal(0),
		mobileInspector:           myui.NewSignal(false),
		mobileSettings:            myui.NewSignal(false),
		mobileSettingsSection:     myui.NewSignal(mobileSettingsIndex),
		mobileViewOptions:         myui.NewSignal(false),
		desktopViewOptions:        myui.NewSignal(false),
		sidebarWidth:              myui.NewSignal(sidebarDefaultWidth),
		inspectorWidth:            myui.NewSignal[float32](380),
		panelListeners:            make(map[uint64]func(client.Event)),
		panelSessions:             make(map[string]*panelSessionState),
		githubAvatars:             make(map[string]githubBitmap),
		githubPreviews:            make(map[githubPreviewKey]*myui.Signal[githubPreviewEntry]),
		githubPreviewLoading:      make(map[githubPreviewKey]bool),
		githubPreviewHostGen:      make(map[string]uint64),
		router:                    myui.NewRouter("/hosts"),
		unseenSinceScroll:         myui.NewSignal(0),
		bannerErr:                 myui.NewSignal(""),
		hostFilterOpen:            myui.NewSignal(false),
		permMenuOpen:              myui.NewSignal(false),
		modelMenuOpen:             myui.NewSignal(false),
		pendingWebLink:            myui.NewSignal(webLinkConfirm{}),
		archiveConfirm:            myui.NewSignal[*client.Session](nil),
		deleteConfirm:             myui.NewSignal[*client.Session](nil),
		light:                     LightTheme(),
		dark:                      DarkTheme(),
	}

	a.pendingApprovalMemo = myui.NewMemo(a.computePendingApproval)
	a.activeTurnPhaseMemo = myui.NewMemo(a.computeActiveTurnPhase)

	// Chat Markdown loads only local images confined to the active workspace
	// via chatMarkdownOpts; remote/data images stay as alt text, and external links confirm before opening.
	a.mdOpts = markdown.Options{
		Theme: &markdown.Theme{
			Font:                transcriptBodyFont(),
			FontSize:            textSizeDIP(initAppPrefs.TextSize),
			CodeSize:            codeSizeEm(initAppPrefs.CodeSize),
			InlineCodeSize:      codeSizeEm(initAppPrefs.CodeSize),
			LineHeight:          transcriptBodyLineHeight,
			CodeLineHeight:      1.40,
			Text:                colTranscriptBody,
			Muted:               colTranscriptMeta,
			Strong:              s.Palette.Text,
			StrongWeight:        s.Semibold,
			Code:                s.Palette.Text,
			CodeBackground:      colInlineCodeBg,
			CodeBlockRadius:     rheaRadiusField,
			CodeBlockBackground: colSurfaceSubtle,
			CodeBlockBorder:     colHairline,
			Headings: [6]markdown.HeadingStyle{
				{Color: s.Palette.Text},
				{Color: s.Palette.Text},
				{Color: s.Palette.Text},
				{Color: s.Palette.Text},
				{Color: s.Palette.Text},
				{Color: colTextSecondary},
			},
		},
		WrapCode: initAppPrefs.WrapCodeBlocks,
		Reveal:   &markdown.Reveal{Unit: markdown.ByWord},
		OnLink:   a.openMarkdownLink,
	}

	return a
}

func (a *App) postUI(fn func()) {
	if a.ctx != nil {
		a.ctx.Post(fn)
	} else {
		fn()
	}
}

// runAsync runs work off the UI thread when mounted (or inline in headless tests)
// and posts the returned UI update callback back onto the UI thread.
func (a *App) runAsync(work func() func()) {
	ctx := a.ctx
	if ctx == nil {
		if finish := work(); finish != nil {
			finish()
		}
		return
	}
	go func() {
		if finish := work(); finish != nil {
			ctx.Post(finish)
		}
	}()
}

type pendingApprovalKey struct {
	session    client.SessionKey
	approvalID string
}

func (a *App) approvalResolving(key client.SessionKey, approvalID string) bool {
	a.approvalRevision.Get()
	return a.resolvingApprovals[pendingApprovalKey{session: key, approvalID: approvalID}]
}

func (a *App) approvalResolvingPeek(key client.SessionKey, approvalID string) bool {
	return a.resolvingApprovals[pendingApprovalKey{session: key, approvalID: approvalID}]
}

func (a *App) updateDeletingSignal() {
	a.deletingSignal.Set(a.deletionSnapshot())
}

func (a *App) deletionSnapshot() map[client.SessionKey]struct{} {
	a.deleteMu.Lock()
	defer a.deleteMu.Unlock()
	deleting := make(map[client.SessionKey]struct{}, len(a.deletingSessions))
	for pending := range a.deletingSessions {
		deleting[pending] = struct{}{}
	}
	return deleting
}

func (a *App) deletionRootsSnapshot() map[client.SessionKey]struct{} {
	a.deleteMu.Lock()
	defer a.deleteMu.Unlock()
	roots := make(map[client.SessionKey]struct{}, len(a.deletingRoots))
	for root := range a.deletingRoots {
		roots[root] = struct{}{}
	}
	return roots
}

func (a *App) activeSessionInDeletionTree(key client.SessionKey, sess client.Session) bool {
	for root := range a.deletionRootsSnapshot() {
		if sessionBelongsToDeletionRoot(key, sess, root) {
			return true
		}
	}
	return false
}

func sessionBelongsToDeletionRoot(key client.SessionKey, sess client.Session, root client.SessionKey) bool {
	return key == root || (key.HostID == root.HostID && (sess.ParentSessionID == root.SessionID || sess.SideParentSessionID == root.SessionID))
}

func (a *App) sessionDeletePending(key client.SessionKey) bool {
	_, ok := a.deletingSignal.Get()[key]
	return ok
}

func (a *App) sessionDeletePendingPeek(key client.SessionKey) bool {
	_, ok := a.deletingSignal.Peek()[key]
	return ok
}

// setStopping flags sessions whose work a confirmation is stopping before a delete
// or an archive: their rows are busy and their composer refuses messages until it is over.
func (a *App) setStopping(keys []client.SessionKey, on bool) {
	a.stopMu.Lock()
	for _, key := range keys {
		if on {
			a.stopping[key] = struct{}{}
		} else {
			delete(a.stopping, key)
		}
	}
	snapshot := maps.Clone(a.stopping)
	a.stopMu.Unlock()
	a.stoppingSignal.Set(snapshot)
}

// sessionStopping is for views; handlers and background work read sessionStoppingPeek.
func (a *App) sessionStopping(key client.SessionKey) bool {
	_, ok := a.stoppingSignal.Get()[key]
	return ok
}

func (a *App) sessionStoppingPeek(key client.SessionKey) bool {
	a.stopMu.Lock()
	defer a.stopMu.Unlock()
	_, ok := a.stopping[key]
	return ok
}

// sessionBusyPeek reports whether a delete or archive of the session is already under way.
func (a *App) sessionBusyPeek(key client.SessionKey) bool {
	_, ok := a.deletionSnapshot()[key]
	return ok || a.sessionStoppingPeek(key)
}

func hostEqual(a, b client.Host) bool {
	return a.ID == b.ID &&
		a.EngineID == b.EngineID &&
		a.Name == b.Name &&
		a.Kind == b.Kind &&
		a.Address == b.Address &&
		a.OS == b.OS &&
		a.ConnState == b.ConnState &&
		a.EngineVersion == b.EngineVersion &&
		a.LatencyMS == b.LatencyMS &&
		a.ErrorMessage == b.ErrorMessage &&
		a.LastSyncedAt.Equal(b.LastSyncedAt) &&
		a.CertFingerprint == b.CertFingerprint &&
		a.ObservedCertFingerprint == b.ObservedCertFingerprint &&
		a.SessionOnlyToken == b.SessionOnlyToken &&
		slices.Equal(a.Features, b.Features) &&
		reflect.DeepEqual(a.Providers, b.Providers)
}

func hostsEqual(a, b []client.Host) bool {
	return slices.EqualFunc(a, b, hostEqual)
}

func workspacesByHostEqual(a, b map[string][]client.Workspace) bool {
	return maps.EqualFunc(a, b, slices.Equal[[]client.Workspace])
}

func contextUsageEqual(a, b protocol.ContextUsage) bool {
	return a.Equal(b)
}

func turnUsageEqual(a, b protocol.TurnUsage) bool {
	return a.Equal(b)
}

func turnTimingEqual(a, b client.TurnTiming) bool {
	return a.State == b.State && a.CreatedAt.Equal(b.CreatedAt) && a.CompletedAt.Equal(b.CompletedAt)
}

func modelRetryEqual(a, b *protocol.ModelRetryStatus) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.SessionID == b.SessionID &&
		a.TurnID == b.TurnID &&
		a.Active == b.Active &&
		a.Attempt == b.Attempt &&
		a.MaxAttempts == b.MaxAttempts &&
		a.NextRetryAt.Equal(b.NextRetryAt) &&
		a.StartedAt.Equal(b.StartedAt) &&
		a.LastError == b.LastError &&
		a.Revision == b.Revision
}

func sessionEqual(a, b client.Session) bool {
	return a.ID == b.ID &&
		a.HostID == b.HostID &&
		a.WorkspaceID == b.WorkspaceID &&
		a.CWD == b.CWD &&
		a.Branch == b.Branch &&
		a.ParentSessionID == b.ParentSessionID &&
		a.SideParentSessionID == b.SideParentSessionID &&
		a.Title == b.Title &&
		a.Provider == b.Provider &&
		a.ProviderSessionID == b.ProviderSessionID &&
		a.Model == b.Model &&
		a.PermissionMode == b.PermissionMode &&
		a.ReasoningEffort == b.ReasoningEffort &&
		a.State == b.State &&
		a.ActiveTurnID == b.ActiveTurnID &&
		a.HasMessages == b.HasMessages &&
		a.Compacting == b.Compacting &&
		modelRetryEqual(a.ModelRetry, b.ModelRetry) &&
		a.ElapsedLabel == b.ElapsedLabel &&
		a.CreatedAt.Equal(b.CreatedAt) &&
		a.UpdatedAt.Equal(b.UpdatedAt) &&
		a.Draft == b.Draft &&
		a.ErrorMessage == b.ErrorMessage &&
		a.ErrorSeq == b.ErrorSeq &&
		contextUsageEqual(a.Usage, b.Usage) &&
		slices.Equal(a.GitHub, b.GitHub) &&
		maps.EqualFunc(a.TurnTimings, b.TurnTimings, turnTimingEqual) &&
		maps.EqualFunc(a.TurnUsages, b.TurnUsages, turnUsageEqual)
}

func (a *App) workspaceForPeek(hostID, wsID string) client.Workspace {
	for _, ws := range a.workspacesByH.Peek()[hostID] {
		if ws.ID == wsID {
			return ws
		}
	}
	return client.Workspace{}
}

func (a *App) applySessionUpdated(hostID string, sess client.Session) bool {
	if a.lane != nil || hostID == "" || sess.ID == "" {
		return false
	}
	if !slices.ContainsFunc(a.hosts.Peek(), func(h client.Host) bool { return h.ID == hostID }) {
		return false
	}
	if sess.WorkspaceID != "" && !slices.ContainsFunc(a.workspacesByH.Peek()[hostID], func(w client.Workspace) bool { return w.ID == sess.WorkspaceID }) {
		return false
	}
	norm := a.normalizeVisibleSessionError(sess)
	curMap := a.sessionsByH.Peek()
	curList := curMap[hostID]
	idx := -1
	for i := range curList {
		if curList[i].ID == norm.ID {
			idx = i
			break
		}
	}
	if idx < 0 || curList[idx].WorkspaceID != norm.WorkspaceID {
		return false
	}
	prevParentID := curList[idx].ParentSessionID
	nextList := slices.Clone(curList)
	nextList[idx] = norm
	nextMap := maps.Clone(curMap)
	if nextMap == nil {
		nextMap = make(map[string][]client.Session, 1)
	}
	nextMap[hostID] = nextList
	a.updateSidebarSessionSignal(nextList, norm, prevParentID)
	a.sidebarSessionsSyncGen++
	a.sessionsByH.Set(nextMap)
	a.syncKeepAwake()
	a.syncDockBadge()
	return true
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
	if !hostsEqual(a.hosts.Peek(), hosts) {
		a.hosts.Set(hosts)
	}
	if !workspacesByHostEqual(a.workspacesByH.Peek(), wsMap) {
		a.workspacesByH.Set(wsMap)
	}
	a.syncAllSidebarSessions(sessMap)
	a.sidebarSessionsSyncGen++
	a.sessionsByH.Set(sessMap)
	a.syncKeepAwake()
	a.syncDockBadge()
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

func displaySessionTitle(cp copySet, title string) string {
	t := strings.TrimSpace(title)
	if protocol.IsPlaceholderTitle(t) {
		return cp.NewSessionDefaultTitle
	}
	return t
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

// Flush waits for pending thread-safe background preference writes (such as last-session
// persistence) before application shutdown.
func (a *App) Flush() {
	if a == nil {
		return
	}
	a.flushLastSession()
	a.githubCache.Flush()
}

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
