package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/platform"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/storage"
)

const (
	defaultCancelGrace              = 8 * time.Second
	defaultApprovalTimeout          = 15 * time.Minute
	defaultWakeRetryDelay           = 2 * time.Second
	defaultStreamCheckpointInterval = 250 * time.Millisecond
	defaultStreamCheckpointBytes    = 4096
	maxWakeRetries                  = 3
	replayPageSize                  = 500
	subscriberQueueCap              = 256
	maxLiveBacklog                  = 2048
)

var (
	ErrProviderUnavailable   = errors.New("provider adapter is not available on this engine")
	ErrProviderAuth          = errors.New("selected Agent is not signed in or its login expired")
	ErrEmptyConversation     = errors.New("session has no messages to summarize")
	ErrTitleRegenerateFailed = errors.New("could not generate a valid session title")
	ErrPermissionMode        = errors.New("permission mode is unsupported by the selected Agent")
	ErrNoActiveTurn          = errors.New("session has no active turn")
	ErrSteerUnsupported      = errors.New("provider does not support mid-turn steering")
	ErrSteerUnavailable      = errors.New("active turn is temporarily unavailable for mid-turn steering")
	ErrWorkspaceRemoved      = storage.ErrWorkspaceRemoved
)

// Config configures a Headless Engine instance.
type Config struct {
	DataDir                 string
	Adapters                []harness.Adapter
	CancelGrace             time.Duration
	ApprovalTimeout         time.Duration
	WorktreeCleanupInterval time.Duration
}

// Engine is the authoritative Headless Shoal service managing SQLite state,
// Agent subprocess lifecycles, and ordered per-session event fanout.
type Engine struct {
	questionMu                  sync.Mutex
	questions                   map[string]liveQuestion
	noteMu                      sync.Mutex
	approvalNotes               map[string][]protocol.Approval
	turnTreeMu                  sync.Mutex
	fileWriteMu                 sync.Mutex
	worktreeLocks               worktreeLockTable
	cleanupSweepMu              sync.Mutex
	pinMu                       sync.Mutex
	inFlightWorktrees           map[string]int
	onCleanupWorktree           func(canonicalDir string) // test hook invoked while holding a candidate's path lock
	cleanupFullRefScans         atomic.Int64
	cleanupTargetedRefScans     atomic.Int64
	cleanupDefaultBranchLookups atomic.Int64
	githubCache                 *githubHistoryCache
	prStatusCache               *branchPRCache
	composerIndex               *composerFileIndexCache
	composerGitHub              *composerGitHubCache
	branches                    branches // what each HEAD file last said, and the branch it names
	dataDir                     string
	engineID                    string
	hostname                    string
	lock                        *platform.InstanceLock
	store                       *storage.Store
	adapters                    map[protocol.Provider]harness.Adapter
	cancelGrace                 time.Duration
	approvalTimeout             time.Duration
	wakeRetryDelay              time.Duration
	worktreeSweepInterval       time.Duration
	streamCheckpointInterval    time.Duration
	streamCheckpointBytes       int

	baseCtx      context.Context
	baseCancel   context.CancelFunc
	wg           sync.WaitGroup
	admitMu      sync.Mutex // guards closing against a StartTurn admission
	closing      bool
	admitWG      sync.WaitGroup // StartTurn calls admitted but not yet registered
	subagentWake chan struct{}

	wakeMu       sync.Mutex
	wakeFailures map[string]wakeRetryState
	wakeTurns    map[string]bool

	liveMu        sync.Mutex
	live          map[string]*liveSession
	cancelPending map[string]bool               // turnID -> cancelled before live prompt started
	turnCancels   map[string]context.CancelFunc // turnID -> cancel pre-prompt work such as turn snapshot

	setupMu        sync.Mutex
	worktreeSetups map[string]*worktreeSetupEntry

	retryMu      sync.Mutex
	retryRev     atomic.Uint64
	modelRetries map[string]*protocol.ModelRetryStatus
	compacting   map[string]bool

	installMu sync.Mutex // serializes host-wide global package installs

	termMu              sync.Mutex
	terminals           map[string]*terminal // live hosted terminals by id
	terminalIdleTimeout time.Duration        // how long a terminal lasts with no connection attached

	pubMu          sync.Mutex
	attachmentDirs map[string][]string // turn ID -> staged file directories, guarded by pubMu
	pendingTitles  map[string]string   // first turn ID -> provisional label, guarded by pubMu
	titleEditGen   map[string]uint64   // session ID -> monotonic title edit generation, guarded by pubMu
	subs           map[string]map[string]*subscriber
	organizationMu sync.Mutex
	nextHostHookID uint64
	hostHooks      map[uint64]func(protocol.SessionEvent)
}

// Open acquires the data directory instance lock, opens SQLite, runs crash recovery,
// and prepares the Engine to serve local or remote clients.
func Open(cfg Config) (*Engine, error) {
	if strings.TrimSpace(cfg.DataDir) == "" {
		return nil, fmt.Errorf("engine DataDir is required")
	}
	lock, err := platform.AcquireInstanceLock(cfg.DataDir)
	if err != nil {
		return nil, err
	}

	dbPath := filepath.Join(cfg.DataDir, "engine.db")
	st, err := storage.Open(dbPath)
	if err != nil {
		_ = lock.Release()
		return nil, err
	}

	engineID, err := st.EnsureEngineUUID()
	if err != nil {
		_ = st.Close()
		_ = lock.Release()
		return nil, err
	}
	if _, err := st.RecoverInterruptedOnStartup(); err != nil {
		_ = st.Close()
		_ = lock.Release()
		return nil, err
	}

	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "shoal-host"
	}

	adapters := make(map[protocol.Provider]harness.Adapter, len(cfg.Adapters))
	for _, ad := range cfg.Adapters {
		if ad != nil {
			// Restore persisted executable path override when no explicit CLI override was passed.
			if ca, ok := ad.(harness.ConfigurableAdapter); ok && ca.BinaryOverride() == "" {
				if savedBin, err := st.GetHostMeta(providerBinMetaKey(ad.Provider())); err == nil && strings.TrimSpace(savedBin) != "" {
					ca.SetBinaryOverride(savedBin)
				}
			}
			adapters[ad.Provider()] = ad
		}
	}

	cancelGrace := cfg.CancelGrace
	if cancelGrace <= 0 {
		cancelGrace = defaultCancelGrace
	}
	approvalTimeout := cfg.ApprovalTimeout
	if approvalTimeout <= 0 {
		approvalTimeout = defaultApprovalTimeout
	}

	baseCtx, baseCancel := context.WithCancel(context.Background())
	e := &Engine{
		inFlightWorktrees:        make(map[string]int),
		githubCache:              newGitHubHistoryCache(filepath.Join(cfg.DataDir, "cache", "github")),
		prStatusCache:            newBranchPRCache(),
		composerIndex:            newComposerFileIndexCache(),
		composerGitHub:           newComposerGitHubCache(),
		dataDir:                  cfg.DataDir,
		engineID:                 engineID,
		hostname:                 hostname,
		lock:                     lock,
		store:                    st,
		adapters:                 adapters,
		cancelGrace:              cancelGrace,
		approvalTimeout:          approvalTimeout,
		wakeRetryDelay:           defaultWakeRetryDelay,
		worktreeSweepInterval:    cfg.WorktreeCleanupInterval,
		streamCheckpointInterval: defaultStreamCheckpointInterval,
		streamCheckpointBytes:    defaultStreamCheckpointBytes,
		baseCtx:                  baseCtx,
		baseCancel:               baseCancel,
		subagentWake:             make(chan struct{}, 1),
		wakeFailures:             make(map[string]wakeRetryState),
		wakeTurns:                make(map[string]bool),
		live:                     make(map[string]*liveSession),
		attachmentDirs:           make(map[string][]string),
		pendingTitles:            make(map[string]string),
		titleEditGen:             make(map[string]uint64),
		cancelPending:            make(map[string]bool),
		turnCancels:              make(map[string]context.CancelFunc),
		worktreeSetups:           make(map[string]*worktreeSetupEntry),
		subs:                     make(map[string]map[string]*subscriber),
		hostHooks:                make(map[uint64]func(protocol.SessionEvent)),
		terminals:                make(map[string]*terminal),
		terminalIdleTimeout:      defaultTerminalIdleTimeout,
	}
	e.wg.Add(3)
	go e.runOrganizationLoop()
	go e.superviseSubagents()
	go e.runWorktreeCleanupLoop()
	e.scheduleSubagentWake()
	return e, nil
}

// EngineID returns the persistent UUID of this Engine.
func (e *Engine) EngineID() string { return e.engineID }

// Store returns the underlying SQLite store.
func (e *Engine) Store() *storage.Store { return e.store }

// Close gracefully stops all live agent subprocesses, closes subscriptions, closes SQLite,
// and releases the data directory instance lock.
func (e *Engine) Close() error {
	e.admitMu.Lock()
	e.closing = true
	e.admitMu.Unlock()
	e.admitWG.Wait()

	e.baseCancel()
	e.cancelQuestions("")
	e.cancelAllWorktreeSetups()

	e.liveMu.Lock()
	sessions := make([]*liveSession, 0, len(e.live))
	for _, ls := range e.live {
		sessions = append(sessions, ls)
	}
	e.liveMu.Unlock()

	for _, ls := range sessions {
		ls.mu.Lock()
		ps := ls.providerSess
		ls.mu.Unlock()
		if ps != nil {
			_ = ps.Close()
		}
	}

	e.closeTerminals()

	e.wg.Wait()

	e.pubMu.Lock()
	for _, group := range e.subs {
		for _, sub := range group {
			sub.stop()
		}
	}
	e.subs = make(map[string]map[string]*subscriber)
	dirs := e.attachmentDirs
	e.attachmentDirs = make(map[string][]string)
	e.pubMu.Unlock()
	for _, list := range dirs {
		for _, dir := range list {
			removeAttachmentDir(dir)
		}
	}

	errStore := e.store.Close()
	errLock := e.lock.Release()
	if errStore != nil {
		return errStore
	}
	return errLock
}

// Hello returns Engine identity, host OS metadata, protocol version, and adapter capabilities.
func (e *Engine) Hello() protocol.HelloResult {
	return protocol.HelloResult{
		EngineID:      e.engineID,
		Hostname:      e.hostname,
		OS:            runtime.GOOS,
		Arch:          runtime.GOARCH,
		PathSeparator: string(os.PathSeparator),
		ProtocolMajor: protocol.ProtocolMajor,
		ProtocolMinor: protocol.ProtocolMinor,
		Providers:     e.ListProviders(),
		Features:      []string{protocol.FeatureRewind, protocol.FeatureTurnUndo, protocol.FeatureUserQuestions, protocol.FeatureApprovalOptions, protocol.FeatureSessionDeleteWorktree, protocol.FeatureSessionRegenerateTitle, protocol.FeatureTurnSteer, protocol.FeatureWorktreeSetup, protocol.FeatureRepositoryWrite, protocol.FeatureRepositoryPR, protocol.FeatureRepositoryStash, protocol.FeatureRepositoryCommitDraft, protocol.FeatureRepositoryJourney, protocol.FeatureCompaction, protocol.FeatureModelRetry, protocol.FeatureGitEvents, protocol.FeatureUsageBreakdown, protocol.FeatureProviderAuth, protocol.FeatureComposerGitHubComplete},
	}
}

func providerBinMetaKey(p protocol.Provider) string {
	return "provider_bin:" + string(p)
}

// ListProviders probes all registered adapters in deterministic order (codex, claude, pi, others).
func (e *Engine) ListProviders() []protocol.Capabilities {
	order := func(p protocol.Provider) int {
		switch p {
		case protocol.ProviderCodex:
			return 0
		case protocol.ProviderClaude:
			return 1
		case protocol.ProviderPi:
			return 2
		default:
			return 3
		}
	}
	providers := make([]protocol.Capabilities, len(e.adapters))
	adapters := make([]harness.Adapter, 0, len(e.adapters))
	for _, ad := range e.adapters {
		adapters = append(adapters, ad)
	}
	var wg sync.WaitGroup
	for i, ad := range adapters {
		wg.Add(1)
		go func(idx int, a harness.Adapter) {
			defer wg.Done()
			providers[idx] = a.Capabilities()
		}(i, ad)
	}
	wg.Wait()
	sort.Slice(providers, func(i, j int) bool {
		oi, oj := order(providers[i].Provider), order(providers[j].Provider)
		if oi != oj {
			return oi < oj
		}
		return providers[i].Provider < providers[j].Provider
	})
	return providers
}

// RefreshProviders clears cached model catalogs across all adapters and re-probes live capabilities.
func (e *Engine) RefreshProviders() []protocol.Capabilities {
	for _, ad := range e.adapters {
		if inv, ok := ad.(harness.CacheInvalidator); ok {
			inv.InvalidateCache()
		}
	}
	list := e.ListProviders()
	e.publishProvidersUpdated(list)
	return list
}

// ConfigureProvider updates and persists a provider's executable path override, then re-probes.
func (e *Engine) ConfigureProvider(params protocol.ProviderConfigureParams) (protocol.Capabilities, error) {
	ad, ok := e.adapters[params.Provider]
	if !ok {
		return protocol.Capabilities{}, fmt.Errorf("%w: %s", ErrProviderUnavailable, params.Provider)
	}
	ca, ok := ad.(harness.ConfigurableAdapter)
	if !ok {
		return protocol.Capabilities{}, fmt.Errorf("provider %s does not support runtime path configuration", params.Provider)
	}
	cleanPath := strings.TrimSpace(params.BinaryPath)
	if strings.ContainsRune(cleanPath, 0) {
		return protocol.Capabilities{}, fmt.Errorf("invalid executable path")
	}
	if cleanPath != "" {
		resolved := harness.ResolveExecutable(cleanPath, "", "", nil)
		if resolved == "" {
			return protocol.Capabilities{}, fmt.Errorf("executable not found: %s", cleanPath)
		}
		st, err := os.Stat(resolved)
		if err != nil || st.IsDir() {
			return protocol.Capabilities{}, fmt.Errorf("invalid executable target: %s", cleanPath)
		}
		executable := st.Mode().Perm()&0o111 != 0
		if runtime.GOOS == "windows" {
			executable = slices.Contains([]string{".exe", ".com", ".bat", ".cmd"}, strings.ToLower(filepath.Ext(resolved)))
		}
		if !executable {
			return protocol.Capabilities{}, fmt.Errorf("file is not executable: %s", cleanPath)
		}
		cleanPath = resolved
	}
	if err := e.store.SetHostMeta(providerBinMetaKey(params.Provider), cleanPath); err != nil {
		return protocol.Capabilities{}, fmt.Errorf("persist provider path: %w", err)
	}
	ca.SetBinaryOverride(cleanPath)
	if inv, ok := ad.(harness.CacheInvalidator); ok {
		inv.InvalidateCache()
	}
	cap := ad.Capabilities()
	e.publishProvidersUpdated(e.ListProviders())
	return cap, nil
}

// InstallProvider executes the fixed curated, version-pinned package installer for a supported
// provider (never accepts arbitrary shell strings), serialized host-wide and bound to Engine lifecycle.
func (e *Engine) InstallProvider(ctx context.Context, provider protocol.Provider) (protocol.Capabilities, error) {
	ad, ok := e.adapters[provider]
	if !ok {
		return protocol.Capabilities{}, fmt.Errorf("%w: %s", ErrProviderUnavailable, provider)
	}
	spec := protocol.ProviderDefaults(provider)
	npmPackages := spec.NPMPackages
	if len(npmPackages) == 0 {
		return protocol.Capabilities{}, fmt.Errorf("one-click install is not supported for provider %s", provider)
	}

	if !e.installMu.TryLock() {
		return protocol.Capabilities{}, fmt.Errorf("another agent installation is already in progress")
	}
	defer e.installMu.Unlock()

	if e.baseCtx.Err() != nil {
		return protocol.Capabilities{}, fmt.Errorf("engine is shutting down")
	}

	npmBin := harness.ResolveExecutable("", "", "npm", harness.CommonBinPaths("npm"))
	if npmBin == "" {
		return protocol.Capabilities{}, fmt.Errorf("npm not found in PATH (install Node.js first)")
	}

	e.wg.Add(1)
	defer e.wg.Done()

	installCtx, cancel := context.WithTimeout(e.baseCtx, 3*time.Minute)
	defer cancel()
	stopCancel := context.AfterFunc(ctx, cancel)
	defer stopCancel()

	args := append([]string{"install", "-g"}, npmPackages...)
	cmd := exec.CommandContext(installCtx, npmBin, args...)
	env := platform.SanitizedEnv(nil, nil)
	npmDir := filepath.Dir(npmBin)
	if npmDir != "" && npmDir != "." {
		pathUpdated := false
		for i, kv := range env {
			if strings.HasPrefix(kv, "PATH=") {
				cur := strings.TrimPrefix(kv, "PATH=")
				if !strings.Contains(cur, npmDir) {
					env[i] = "PATH=" + npmDir + string(os.PathListSeparator) + cur
				}
				pathUpdated = true
				break
			}
		}
		if !pathUpdated {
			env = append(env, "PATH="+npmDir)
		}
	}
	cmd.Env = env
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		tail := strings.TrimSpace(out.String())
		if len(tail) > 320 {
			tail = tail[len(tail)-320:]
		}
		if tail != "" {
			return protocol.Capabilities{}, fmt.Errorf("install %s failed: %s", provider, tail)
		}
		return protocol.Capabilities{}, fmt.Errorf("install %s failed: %w", provider, err)
	}
	if inv, ok := ad.(harness.CacheInvalidator); ok {
		inv.InvalidateCache()
	}
	cap := ad.Capabilities()
	e.publishProvidersUpdated(e.ListProviders())
	return cap, nil
}

func (e *Engine) updateProviderAuthAsync(provider protocol.Provider, state protocol.AuthState, label string) {
	ad, ok := e.adapters[provider]
	if !ok {
		return
	}
	updater, ok := ad.(harness.AuthStateUpdater)
	if !ok {
		return
	}
	updater.UpdateAuthState(state, label)
	if e.baseCtx.Err() != nil {
		return
	}
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		if e.baseCtx.Err() != nil {
			return
		}
		e.publishProvidersUpdated(e.ListProviders())
	}()
}

func (e *Engine) clearProviderExpiredAuthAsync(provider protocol.Provider) {
	ad, ok := e.adapters[provider]
	if !ok {
		return
	}
	updater, ok := ad.(harness.AuthStateUpdater)
	if !ok {
		return
	}
	updater.ClearExpiredAuth()
	if e.baseCtx.Err() != nil {
		return
	}
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		if e.baseCtx.Err() != nil {
			return
		}
		e.publishProvidersUpdated(e.ListProviders())
	}()
}

func (e *Engine) publishProvidersUpdated(providers []protocol.Capabilities) {
	raw, err := json.Marshal(protocol.ProviderListResult{Providers: providers})
	if err != nil {
		slog.Warn("marshal providers update broadcast", "error", err)
		return
	}
	e.publishHost(protocol.SessionEvent{Kind: protocol.EventProvidersUpdated, Payload: raw, Timestamp: time.Now().UTC()})
}

// A project goes out with the branch of its root, as a session does with the branch of
// its own directory.
func (e *Engine) AddWorkspace(params protocol.WorkspaceAddParams) (protocol.Workspace, error) {
	ws, err := e.store.AddWorkspace(params.Name, params.RootPath, "")
	if err != nil {
		return protocol.Workspace{}, err
	}
	ws = e.withWorkspaceBranch(ws)
	e.publishWorkspaceUpdated(ws)
	return ws, nil
}

func (e *Engine) ListWorkspaces() ([]protocol.Workspace, error) {
	workspaces, err := e.store.ListWorkspaces()
	if err != nil {
		return nil, err
	}
	for i := range workspaces {
		workspaces[i] = e.withWorkspaceBranch(workspaces[i])
	}
	return workspaces, nil
}

func (e *Engine) UpdateWorkspace(params protocol.WorkspaceUpdateParams) (protocol.Workspace, error) {
	ws, err := e.store.UpdateWorkspace(params.WorkspaceID, params.Name, params.Icon, params.PiTrust)
	if err != nil {
		return protocol.Workspace{}, err
	}
	ws = e.withWorkspaceBranch(ws)
	e.publishWorkspaceUpdated(ws)
	return ws, nil
}

func (e *Engine) RemoveWorkspace(workspaceID string) error {
	if err := e.store.RemoveWorkspace(workspaceID); err != nil {
		return err
	}
	e.publishWorkspaceRemoved(workspaceID)
	return nil
}

func (e *Engine) publishWorkspaceUpdated(ws protocol.Workspace) {
	raw, err := json.Marshal(ws)
	if err != nil {
		slog.Warn("marshal workspace update broadcast", "workspace_id", ws.ID, "error", err)
		return
	}
	e.publishHost(protocol.SessionEvent{Kind: protocol.EventWorkspaceUpdated, Payload: raw, Timestamp: time.Now().UTC()})
}

func (e *Engine) publishWorkspaceRemoved(workspaceID string) {
	raw, err := json.Marshal(struct {
		WorkspaceID string `json:"workspace_id"`
	}{WorkspaceID: workspaceID})
	if err != nil {
		slog.Warn("marshal workspace removal broadcast", "workspace_id", workspaceID, "error", err)
		return
	}
	e.publishHost(protocol.SessionEvent{Kind: protocol.EventWorkspaceRemoved, Payload: raw, Timestamp: time.Now().UTC()})
}

func (e *Engine) providerStaticCaps(provider protocol.Provider) (protocol.Capabilities, error) {
	ad := e.adapters[provider]
	if ad == nil {
		return protocol.Capabilities{}, fmt.Errorf("%w: %s", ErrProviderUnavailable, provider)
	}
	if fast, ok := ad.(harness.FastCapabilitiesProvider); ok {
		return fast.StaticCapabilities(), nil
	}
	return ad.Capabilities(), nil
}

func (e *Engine) validatePermission(provider protocol.Provider, mode protocol.PermissionMode) error {
	if !mode.Valid() {
		return ErrPermissionMode
	}
	caps, err := e.providerStaticCaps(provider)
	if err != nil {
		return err
	}
	if caps.SupportsPermissionMode(mode) {
		return nil
	}
	return ErrPermissionMode
}
