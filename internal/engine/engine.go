package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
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
	"unicode"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/platform"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/storage"
	"github.com/google/uuid"
)

const (
	defaultCancelGrace     = 8 * time.Second
	defaultApprovalTimeout = 15 * time.Minute
	defaultWakeRetryDelay  = 2 * time.Second
	maxWakeRetries         = 3
	replayPageSize         = 500
	subscriberQueueCap     = 256
	maxLiveBacklog         = 2048
)

var (
	ErrProviderUnavailable = errors.New("provider adapter is not available on this engine")
	ErrPermissionMode      = errors.New("permission mode is unsupported by the selected Agent")
	ErrNoActiveTurn        = errors.New("session has no active turn")
	ErrWorkspaceRemoved    = storage.ErrWorkspaceRemoved
)

// Config configures a Headless Engine instance.
type Config struct {
	DataDir                 string
	Adapters                []harness.Adapter
	CancelGrace             time.Duration
	ApprovalTimeout         time.Duration
	WorktreeCleanupInterval time.Duration
}

// Subscription delivers ordered SessionEvents to one consumer with slow-client eviction signaling.
type Subscription struct {
	ID        string
	SessionID string
	Events    <-chan protocol.SessionEvent
	evicted   *atomic.Bool
	cancel    func()
}

// Evicted reports whether the Engine dropped this subscription due to slow-consumer overflow.
func (s *Subscription) Evicted() bool {
	return s != nil && s.evicted != nil && s.evicted.Load()
}

// Close detaches the subscription from the Engine.
func (s *Subscription) Close() {
	if s != nil && s.cancel != nil {
		s.cancel()
	}
}

type subscriber struct {
	id        string
	sessionID string
	live      chan protocol.SessionEvent
	out       chan protocol.SessionEvent
	done      chan struct{}
	evicted   atomic.Bool
	once      sync.Once
}

func (s *subscriber) stop() {
	s.once.Do(func() {
		close(s.done)
	})
}

func (s *subscriber) evict() {
	s.evicted.Store(true)
	s.stop()
}

type liveSession struct {
	mu              sync.Mutex
	sessionID       string
	providerSess    harness.Session
	provider        protocol.Provider
	permissionMode  protocol.PermissionMode
	projectTrust    protocol.ProjectTrust
	cwd             string
	done            chan struct{}
	activeTurnID    string
	usageModel      string
	msgItemIDs      map[string]string
	msgBuffers      map[string]*strings.Builder
	msgCompleted    map[string]bool
	thinkItemIDs    map[string]string
	thinkBuffers    map[string]*strings.Builder
	thinkStartedAt  map[string]time.Time
	thinkCompleted  map[string]bool
	toolItemIDs     map[string]string
	approvalCorr    map[string]string // approvalID -> provider correlationID
	cancelRequested bool
}

type wakeRetryState struct {
	count     int
	nextRetry time.Time
	exhausted bool
}

// Engine is the authoritative Headless Shoal service managing SQLite state,
// Agent subprocess lifecycles, and ordered per-session event fanout.
type Engine struct {
	turnTreeMu            sync.Mutex
	cleanupMu             sync.Mutex
	pinMu                 sync.Mutex
	inFlightWorktrees     map[string]int
	githubCache           *githubHistoryCache
	branches              branches // what each HEAD file last said, and the branch it names
	dataDir               string
	engineID              string
	hostname              string
	lock                  *platform.InstanceLock
	store                 *storage.Store
	adapters              map[protocol.Provider]harness.Adapter
	cancelGrace           time.Duration
	approvalTimeout       time.Duration
	wakeRetryDelay        time.Duration
	worktreeSweepInterval time.Duration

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

	installMu sync.Mutex // serializes host-wide global package installs

	pubMu          sync.Mutex
	attachmentDirs map[string]string // turn ID -> staged file directory, guarded by pubMu
	pendingTitles  map[string]string // first turn ID -> provisional label, guarded by pubMu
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
		inFlightWorktrees:     make(map[string]int),
		githubCache:           newGitHubHistoryCache(filepath.Join(cfg.DataDir, "cache", "github")),
		dataDir:               cfg.DataDir,
		engineID:              engineID,
		hostname:              hostname,
		lock:                  lock,
		store:                 st,
		adapters:              adapters,
		cancelGrace:           cancelGrace,
		approvalTimeout:       approvalTimeout,
		wakeRetryDelay:        defaultWakeRetryDelay,
		worktreeSweepInterval: cfg.WorktreeCleanupInterval,
		baseCtx:               baseCtx,
		baseCancel:            baseCancel,
		subagentWake:          make(chan struct{}, 1),
		wakeFailures:          make(map[string]wakeRetryState),
		wakeTurns:             make(map[string]bool),
		live:                  make(map[string]*liveSession),
		attachmentDirs:        make(map[string]string),
		pendingTitles:         make(map[string]string),
		cancelPending:         make(map[string]bool),
		turnCancels:           make(map[string]context.CancelFunc),
		subs:                  make(map[string]map[string]*subscriber),
		hostHooks:             make(map[uint64]func(protocol.SessionEvent)),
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

// DataDir returns the Engine's locked data directory.
func (e *Engine) DataDir() string { return e.dataDir }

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

	e.wg.Wait()

	e.pubMu.Lock()
	for _, group := range e.subs {
		for _, sub := range group {
			sub.stop()
		}
	}
	e.subs = make(map[string]map[string]*subscriber)
	dirs := e.attachmentDirs
	e.attachmentDirs = make(map[string]string)
	e.pubMu.Unlock()
	for _, dir := range dirs {
		removeAttachmentDir(dir)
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
	return e.ListProviders()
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
	return ad.Capabilities(), nil
}

// InstallProvider executes the fixed curated, version-pinned package installer for a supported
// provider (never accepts arbitrary shell strings), serialized host-wide and bound to Engine lifecycle.
func (e *Engine) InstallProvider(ctx context.Context, provider protocol.Provider) (protocol.Capabilities, error) {
	ad, ok := e.adapters[provider]
	if !ok {
		return protocol.Capabilities{}, fmt.Errorf("%w: %s", ErrProviderUnavailable, provider)
	}
	var npmPackages []string
	switch provider {
	case protocol.ProviderCodex:
		npmPackages = []string{"@openai/codex@0.177.0"}
	case protocol.ProviderClaude:
		npmPackages = []string{"@anthropic-ai/claude-code@2.1.337", "@agentclientprotocol/claude-agent-acp@0.116.0"}
	case protocol.ProviderPi:
		npmPackages = []string{"@earendil-works/pi-coding-agent@1.9.1"}
	default:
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
	return ad.Capabilities(), nil
}

// A project goes out with the branch of its root, as a session does with the branch of
// its own directory.
func (e *Engine) AddWorkspace(params protocol.WorkspaceAddParams) (protocol.Workspace, error) {
	ws, err := e.store.AddWorkspace(params.Name, params.RootPath, "")
	return e.withWorkspaceBranch(ws), err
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

func (e *Engine) RenameWorkspace(workspaceID, name string) (protocol.Workspace, error) {
	ws, err := e.store.RenameWorkspace(workspaceID, name)
	return e.withWorkspaceBranch(ws), err
}

func (e *Engine) UpdateWorkspace(params protocol.WorkspaceUpdateParams) (protocol.Workspace, error) {
	ws, err := e.store.UpdateWorkspace(params.WorkspaceID, params.Name, params.Icon, params.PiTrust)
	return e.withWorkspaceBranch(ws), err
}

func (e *Engine) RemoveWorkspace(workspaceID string) error {
	return e.store.RemoveWorkspace(workspaceID)
}

func (e *Engine) CreateSession(params protocol.SessionCreateParams) (protocol.Session, error) {
	if _, ok := e.adapters[params.Provider]; !ok {
		return protocol.Session{}, fmt.Errorf("%w: %s", ErrProviderUnavailable, params.Provider)
	}
	if params.PermissionMode != "" {
		if err := e.validatePermission(params.Provider, params.PermissionMode); err != nil {
			return protocol.Session{}, err
		}
	}
	sess, _, err := e.createSessionAt(params, "")
	if err != nil {
		return sess, err
	}
	sess = e.withBranch(sess)
	if sess.SideParentSessionID == "" {
		raw, err := json.Marshal(sess)
		if err != nil {
			return sess, err
		}
		e.publishHost(protocol.SessionEvent{Kind: protocol.EventSessionSummary, SessionID: sess.ID, Payload: raw, Timestamp: time.Now().UTC()})
	}
	return sess, nil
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

func (e *Engine) ListSessions(params protocol.SessionListParams) ([]protocol.Session, error) {
	sessions, err := e.store.ListSessionsByParams(params)
	if err != nil {
		return nil, err
	}
	e.fillBranches(sessions)
	return sessions, nil
}

func (e *Engine) UpdateSession(params protocol.SessionUpdateParams) (protocol.Session, error) {
	var validate func(protocol.Session) error
	if params.PermissionMode != nil {
		mode := *params.PermissionMode
		validate = func(sess protocol.Session) error {
			return e.validatePermission(sess.Provider, mode)
		}
	}
	sess, events, err := e.store.UpdateSessionValidated(params, validate)
	if err != nil {
		return protocol.Session{}, err
	}
	for _, ev := range events {
		e.publish(ev)
	}
	return e.withBranch(sess), nil
}

// AddSessionDeletedHook registers a listener invoked whenever DeleteSession removes a session,
// returning an idempotent unregister callback.
func (e *Engine) AddSessionDeletedHook(fn func(sessionID string)) func() {
	return e.AddHostHook(func(ev protocol.SessionEvent) {
		if ev.Kind == protocol.EventSessionDeleted && fn != nil {
			fn(ev.SessionID)
		}
	})
}
func (e *Engine) publishHost(ev protocol.SessionEvent) {
	e.pubMu.Lock()
	hooks := slices.Collect(maps.Values(e.hostHooks))
	e.pubMu.Unlock()
	for _, fn := range hooks {
		fn(ev)
	}
}

// AddHostHook subscribes to changes that affect the directory independently of open transcripts.
func (e *Engine) AddHostHook(fn func(protocol.SessionEvent)) func() {
	if fn == nil {
		return func() {}
	}
	e.pubMu.Lock()
	if e.hostHooks == nil {
		e.hostHooks = make(map[uint64]func(protocol.SessionEvent))
	}
	e.nextHostHookID++
	id := e.nextHostHookID
	e.hostHooks[id] = fn
	e.pubMu.Unlock()
	return func() {
		e.pubMu.Lock()
		delete(e.hostHooks, id)
		e.pubMu.Unlock()
	}
}

func (e *Engine) DeleteSession(sessionID string) error {
	if strings.TrimSpace(sessionID) == "" {
		return fmt.Errorf("session_id is required")
	}
	deletedIDs, deletedCWDs, err := e.store.DeleteSessionTreeWithCWDs(sessionID)
	if err != nil {
		return err
	}
	var closedSessions []*liveSession
	e.liveMu.Lock()
	for _, id := range deletedIDs {
		if ls := e.live[id]; ls != nil {
			closedSessions = append(closedSessions, ls)
			delete(e.live, id)
		}
	}
	e.liveMu.Unlock()
	for _, ls := range closedSessions {
		if ls.providerSess != nil {
			_ = ls.providerSess.Close()
		}
	}
	e.deleteTurnTrees(deletedIDs)
	// Close all subscriptions for the deleted session tree so connection quotas are freed immediately,
	// and broadcast the deletion to all connected clients across every attached listener.
	var stoppedSubs []*subscriber
	e.pubMu.Lock()
	for _, id := range deletedIDs {
		for _, sub := range e.subs[id] {
			stoppedSubs = append(stoppedSubs, sub)
		}
		delete(e.subs, id)
	}
	e.pubMu.Unlock()
	for _, sub := range stoppedSubs {
		sub.stop()
	}
	for _, id := range deletedIDs {
		e.publishHost(protocol.SessionEvent{Kind: protocol.EventSessionDeleted, SessionID: id, Timestamp: time.Now().UTC()})
	}
	e.scheduleDeletedSessionCleanup(deletedCWDs, closedSessions)
	if err := e.sweepOrganization(time.Now(), deletedIDs); err != nil {
		slog.Warn("organization cleanup after session deletion", "error", err)
	}
	return nil
}

func (e *Engine) GetSessionSnapshot(params protocol.SessionGetParams) (protocol.SessionSnapshot, error) {
	snapshot, err := e.store.GetSessionSnapshotWithParams(params)
	if err != nil {
		return snapshot, err
	}
	snapshot.Session = e.withBranch(snapshot.Session)
	return snapshot, nil
}

// Every attachment is a local file for the Agent, the way Zeron does it: providers
// share file tools, so text and images are read by path instead of being inlined.
// Generated names keep duplicate or platform-specific filenames from colliding.
func stageFiles(files []protocol.Attachment) (string, string, error) {
	if len(files) == 0 {
		return "", "", nil
	}
	dir, err := os.MkdirTemp("", "shoal-files-")
	if err != nil {
		return "", "", fmt.Errorf("prepare file attachments: %w", err)
	}
	var note strings.Builder
	note.WriteString("\n\nAttached files (local files — open them to view):")
	for i, f := range files {
		name := stagedName(f.Name)
		path := filepath.Join(dir, fmt.Sprintf("%d-%s", i+1, name))
		if err := os.WriteFile(path, f.Data, 0600); err != nil {
			removeAttachmentDir(dir)
			return "", "", fmt.Errorf("write file attachment: %w", err)
		}
		fmt.Fprintf(&note, "\n- %s", path)
		if name != f.Name {
			fmt.Fprintf(&note, " — %q", f.Name)
		}
	}
	return dir, note.String(), nil
}

// stagedName keeps what shells and Agent tools handle safely, like Zeron's
// upload_file_name: ASCII letters, digits, dot, underscore and dash, last 80 characters.
func stagedName(name string) string {
	var b strings.Builder
	for _, c := range name {
		switch {
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-':
			b.WriteRune(c)
		default:
			b.WriteByte('_')
		}
	}
	out := []byte(b.String())
	if len(out) > 80 {
		out = out[len(out)-80:]
	}
	if len(out) == 0 {
		return "upload"
	}
	return string(out)
}

func removeAttachmentDir(dir string) {
	if dir != "" {
		if err := os.RemoveAll(dir); err != nil {
			slog.Warn("could not clean up file attachments", "error", err)
		}
	}
}

// StartTurn persists the accepted turn + user message atomically (honoring request_id idempotency),
// broadcasts the committed events, and starts execution on the Engine's lifecycle context so client
// disconnection never aborts an accepted turn.
func (e *Engine) StartTurn(_ context.Context, clientID string, params protocol.TurnStartParams) (protocol.TurnStartResult, error) {
	if err := protocol.ValidateAttachments(params.Input.Attachments); err != nil {
		return protocol.TurnStartResult{}, err
	}
	if strings.TrimSpace(params.Input.Text) == "" && len(params.Input.Attachments) == 0 {
		return protocol.TurnStartResult{}, fmt.Errorf("turn input text is empty")
	}
	// Admission covers staging, the accepted transaction and the directory registration, so
	// Close can wait for a request that already committed instead of leaking its files.
	e.admitMu.Lock()
	if e.closing {
		e.admitMu.Unlock()
		return protocol.TurnStartResult{}, errors.New("engine is shutting down")
	}
	e.admitWG.Add(1)
	e.admitMu.Unlock()
	defer e.admitWG.Done()
	sess, err := e.store.GetSession(params.SessionID)
	if err != nil {
		return protocol.TurnStartResult{}, err
	}
	if sess.WorkspaceID != "" {
		if _, err := e.store.GetWorkspace(sess.WorkspaceID); err != nil {
			if errors.Is(err, storage.ErrNotFound) {
				return protocol.TurnStartResult{}, ErrWorkspaceRemoved
			}
			return protocol.TurnStartResult{}, err
		}
	}
	provider := sess.Provider
	if params.Provider != "" {
		provider = params.Provider
	}
	if e.adapters[provider] == nil {
		return protocol.TurnStartResult{}, fmt.Errorf("%w: %s", ErrProviderUnavailable, provider)
	}
	effectivePerm := sess.PermissionMode
	if effectivePerm == "" {
		effectivePerm = protocol.PermAsk
	}
	if params.PermissionMode != "" {
		effectivePerm = params.PermissionMode
	} else if provider != sess.Provider && sess.ParentSessionID == "" {
		effectivePerm = protocol.PermAsk
	} else if provider == sess.Provider {
		// Safely downgrade legacy persisted modes that a provider no longer advertises
		// (e.g., historical Claude workspace-write -> ask) without ever escalating.
		if caps, capsErr := e.providerStaticCaps(provider); capsErr == nil && !caps.SupportsPermissionMode(effectivePerm) {
			if downgraded, ok := protocol.DowngradePermissionMode(effectivePerm, caps.EffectivePermissionModes()); ok {
				effectivePerm = downgraded
				params.PermissionMode = downgraded
			}
		}
	}
	if err := e.validatePermission(provider, effectivePerm); err != nil {
		return protocol.TurnStartResult{}, err
	}
	if sess.ParentSessionID != "" && !sess.PermissionMode.AllowsChild(effectivePerm) {
		return protocol.TurnStartResult{}, storage.ErrDelegationPermission
	}

	// Prepare private files before accepting the turn so an I/O error keeps the draft intact.
	dir, fileNote, err := stageFiles(params.Input.Attachments)
	if err != nil {
		return protocol.TurnStartResult{}, err
	}
	res, title, events, dup, err := e.store.StartUserTurn(clientID, params)
	if err != nil || dup {
		removeAttachmentDir(dir)
	}
	if err != nil {
		return protocol.TurnStartResult{}, err
	}
	if dup {
		return res, nil
	}
	e.clearWakeFailures(params.SessionID)
	prompt := harness.PromptInput{Text: params.Input.Text, Model: params.Model, ReasoningEffort: params.ReasoningEffort}
	e.pubMu.Lock()
	if dir != "" {
		e.attachmentDirs[res.Turn.ID] = dir
	}
	if title != "" {
		e.pendingTitles[res.Turn.ID] = title
		prompt.RequestTitle = supportsSessionTools(provider)
	}
	e.pubMu.Unlock()
	if supportsSessionTools(provider) {
		prompt.Text += githubLinksPrompt(sess.GitHub)
	}
	if sideNote := e.sideParentSessionPrompt(sess, provider); sideNote != "" {
		prompt.Text += sideNote
	}
	if refNote := e.referencedSessionsPrompt(params.SessionID, provider, params.Input.Text); refNote != "" {
		prompt.Text += refNote
	}
	for _, f := range params.Input.Attachments {
		if strings.HasPrefix(f.MIME, "image/") {
			prompt.Images = append(prompt.Images, f)
		}
	}
	prompt.Text += fileNote
	e.launchTurn(res, events, prompt)
	return res, nil
}

func (e *Engine) launchTurn(res protocol.TurnStartResult, events []protocol.SessionEvent, prompt harness.PromptInput) {
	for _, ev := range events {
		e.publish(ev)
	}

	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		e.executeTurn(res.Turn.SessionID, res.Turn.ID, prompt)
	}()
}

// CancelTurn requests cancellation of a session's active turn. Records early cancellation even
// before the provider subprocess finishes initializing, and arms a bounded watchdog so a wedged
// provider cannot leave the turn permanently stuck.
func (e *Engine) CancelTurn(ctx context.Context, sessionID, turnID string) (protocol.TurnCancelResult, error) {
	sess, err := e.store.GetSession(sessionID)
	if err != nil {
		return protocol.TurnCancelResult{}, err
	}
	if sess.ActiveTurnID == "" && !sess.WaitingForSubagents {
		return protocol.TurnCancelResult{}, ErrNoActiveTurn
	}
	if turnID != "" && turnID != sess.ActiveTurnID {
		return protocol.TurnCancelResult{}, storage.ErrNotFound
	}
	targetTurnID := sess.ActiveTurnID
	if sess.ParentSessionID == "" {
		stopped, err := e.store.StopSubagentsTx(sessionID, turnID)
		if err != nil {
			return protocol.TurnCancelResult{}, err
		}
		sess = stopped.Parent
		targetTurnID = sess.ActiveTurnID
		if stopped.Event.SessionID != "" {
			e.publish(stopped.Event)
		}
		e.clearWakeFailures(sessionID)
		defer func() {
			if len(stopped.ChildIDs) == 0 {
				return
			}
			childCtx, cancel := context.WithTimeout(e.baseCtx, 8*time.Second)
			defer cancel()
			var wg sync.WaitGroup
			for _, childID := range stopped.ChildIDs {
				wg.Add(1)
				go func(id string) {
					defer wg.Done()
					if _, err := e.CancelTurn(childCtx, id, ""); err != nil && !errors.Is(err, ErrNoActiveTurn) && !errors.Is(err, storage.ErrNotFound) {
						slog.Error("stop subagent", "error", err)
					}
				}(childID)
			}
			wg.Wait()
		}()
	}
	if targetTurnID == "" {
		return protocol.TurnCancelResult{State: protocol.TurnCancelled}, nil
	}

	e.liveMu.Lock()
	e.cancelPending[targetTurnID] = true
	cancelTurn := e.turnCancels[targetTurnID]
	ls := e.live[sessionID]
	e.liveMu.Unlock()
	if cancelTurn != nil {
		cancelTurn()
	}

	if ls != nil {
		ls.mu.Lock()
		var ps harness.Session
		if ls.activeTurnID == targetTurnID {
			ls.cancelRequested = true
			ps = ls.providerSess
		}
		ls.mu.Unlock()
		if ps != nil {
			// Arm watchdog BEFORE forwarding Cancel so a blocked stdin pipe still escalates cleanly.
			e.armCancelWatchdog(ls, targetTurnID, ps)
			cancelCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			_ = ps.Cancel(cancelCtx)
		}
	}
	return protocol.TurnCancelResult{
		TurnID: targetTurnID,
		State:  sess.ActiveTurnState,
	}, nil
}

func (e *Engine) armCancelWatchdog(ls *liveSession, turnID string, ps harness.Session) {
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		timer := time.NewTimer(e.cancelGrace)
		defer timer.Stop()
		select {
		case <-e.baseCtx.Done():
			return
		case <-timer.C:
		}
		ls.mu.Lock()
		stillStuck := ls.activeTurnID == turnID && ls.cancelRequested
		ls.mu.Unlock()
		if stillStuck {
			// Escalate: terminate wedged provider so consumeProviderEvents EOF finalizes turn as cancelled.
			_ = ps.Close()
		}
	}()
}

// RespondApproval commits a single-winner approval decision in SQLite (with optional request_id
// idempotency), broadcasts approval.resolved, and forwards the decision to the live provider session.
func (e *Engine) RespondApproval(ctx context.Context, clientID string, params protocol.ApprovalRespondParams) (protocol.Approval, error) {
	ap, ev, dup, err := e.store.ResolveApprovalTx(clientID, params.RequestID, params.SessionID, params.ApprovalID, params.Approve)
	if err != nil {
		return protocol.Approval{}, err
	}
	if dup {
		return ap, nil
	}
	e.publish(ev)
	e.publishSubagentApproval(ap.TurnID)

	e.liveMu.Lock()
	ls := e.live[params.SessionID]
	e.liveMu.Unlock()

	if ls != nil {
		ls.mu.Lock()
		ps := ls.providerSess
		corrID := ls.approvalCorr[ap.ID]
		delete(ls.approvalCorr, ap.ID)
		ls.mu.Unlock()
		if ps != nil && corrID != "" {
			if err := ps.RespondApproval(ctx, corrID, params.Approve); err != nil {
				return ap, fmt.Errorf("approval persisted but provider delivery failed: %w", err)
			}
		}
	}
	return ap, nil
}

// Subscribe attaches a bounded per-session subscriber and replays ALL persisted events with
// seq > afterSeq (paginated across any length) before switching seamlessly to live delivery.
// If the subscriber falls behind and overflows, it is evicted cleanly (Evicted() == true).
func (e *Engine) Subscribe(sessionID string, afterSeq int64) (*Subscription, error) {
	sub := &subscriber{
		id:        "sub-" + uuid.NewString()[:8],
		sessionID: sessionID,
		live:      make(chan protocol.SessionEvent, subscriberQueueCap),
		out:       make(chan protocol.SessionEvent, subscriberQueueCap),
		done:      make(chan struct{}),
	}

	// Register live channel BEFORE querying SQLite so any event committed during replay
	// is captured in sub.live and deduplicated by seq (zero-gap handoff).
	e.pubMu.Lock()
	if e.subs[sessionID] == nil {
		e.subs[sessionID] = make(map[string]*subscriber)
	}
	e.subs[sessionID][sub.id] = sub
	e.pubMu.Unlock()

	firstBatch, err := e.store.ListEventsAfter(sessionID, afterSeq, replayPageSize)
	if err != nil {
		e.detachSubscriber(sub)
		return nil, err
	}

	go func() {
		defer close(sub.out)
		defer e.detachSubscriber(sub)

		lastSent := afterSeq
		var liveBacklog []protocol.SessionEvent

		// Helper that emits ev to sub.out while continuously draining sub.live into liveBacklog
		// so a burst during paginated replay never fills sub.live and triggers premature eviction.
		emitWithDrain := func(ev protocol.SessionEvent) bool {
			if ev.Seq <= lastSent {
				return true
			}
			ev = e.withEventBranch(ev)
			for {
				select {
				case sub.out <- ev:
					lastSent = ev.Seq
					return true
				case liveEv := <-sub.live:
					if len(liveBacklog) >= maxLiveBacklog {
						sub.evict()
						return false
					}
					liveBacklog = append(liveBacklog, liveEv)
				case <-sub.done:
					return false
				}
			}
		}

		// 1. Emit paginated historical replay until caught up with SQLite.
		batch := firstBatch
		for {
			for _, ev := range batch {
				if !emitWithDrain(ev) {
					return
				}
			}
			if len(batch) < replayPageSize {
				break
			}
			nextBatch, err := e.store.ListEventsAfter(sessionID, lastSent, replayPageSize)
			if err != nil {
				sub.evict()
				return
			}
			batch = nextBatch
		}

		// 2. Drain any live events buffered during replay in strict seq order.
		for i := 0; i < len(liveBacklog); i++ {
			if !emitWithDrain(liveBacklog[i]) {
				return
			}
		}
		liveBacklog = nil

		// 3. Steady-state live forwarding (non-blocking eviction if consumer stops reading sub.out).
		for {
			select {
			case ev := <-sub.live:
				if ev.Seq <= lastSent {
					continue
				}
				select {
				case sub.out <- ev:
					lastSent = ev.Seq
				case <-sub.done:
					return
				default:
					sub.evict()
					return
				}
			case <-sub.done:
				return
			}
		}
	}()

	return &Subscription{
		ID:        sub.id,
		SessionID: sessionID,
		Events:    sub.out,
		evicted:   &sub.evicted,
		cancel:    sub.stop,
	}, nil
}

func (e *Engine) detachSubscriber(sub *subscriber) {
	sub.stop()
	e.pubMu.Lock()
	if group, ok := e.subs[sub.sessionID]; ok {
		delete(group, sub.id)
		if len(group) == 0 {
			delete(e.subs, sub.sessionID)
		}
	}
	e.pubMu.Unlock()
}

func (e *Engine) publish(ev protocol.SessionEvent) {
	ev = e.withEventBranch(ev)
	if ev.Kind == protocol.EventSessionUpdated && ev.ItemID == "" {
		summary := ev
		summary.Kind = protocol.EventSessionSummary
		e.publishHost(summary)
	}
	// Lifecycle changes must reach clients that never opened this conversation
	// or exhausted their background subscription budget. Transcript streaming
	// remains subscription-scoped; sequence gaps use the normal snapshot resync.
	switch ev.Kind {
	case protocol.EventTurnAccepted, protocol.EventTurnStarted,
		protocol.EventTurnFinished, protocol.EventTurnCancelled,
		protocol.EventTurnFailed, protocol.EventTurnInterrupted,
		protocol.EventApprovalRequested, protocol.EventApprovalResolved, protocol.EventApprovalExpired:
		sess, err := e.store.GetSession(ev.SessionID)
		if err != nil {
			slog.Error("broadcast session lifecycle", "session_id", ev.SessionID, "error", err)
		} else if sess.SideParentSessionID == "" {
			e.publishHost(ev)
		}
	}
	var dir string
	e.pubMu.Lock()
	switch ev.Kind {
	case protocol.EventTurnFinished, protocol.EventTurnCancelled, protocol.EventTurnFailed, protocol.EventTurnInterrupted:
		delete(e.pendingTitles, ev.TurnID)
		dir = e.attachmentDirs[ev.TurnID]
		delete(e.attachmentDirs, ev.TurnID)
	}
	group := e.subs[ev.SessionID]
	targets := make([]*subscriber, 0, len(group))
	for _, sub := range group {
		targets = append(targets, sub)
	}
	e.pubMu.Unlock()
	removeAttachmentDir(dir)

	for _, sub := range targets {
		select {
		case <-sub.done:
			continue
		default:
		}
		select {
		case sub.live <- ev:
		default:
			sub.evict()
			e.detachSubscriber(sub)
		}
	}
}

func (e *Engine) consumeCancelPending(turnID string) bool {
	e.liveMu.Lock()
	cancelled := e.cancelPending[turnID]
	delete(e.cancelPending, turnID)
	e.liveMu.Unlock()
	return cancelled
}

func (e *Engine) clearCancelPending(turnID string) {
	e.liveMu.Lock()
	delete(e.cancelPending, turnID)
	e.liveMu.Unlock()
}

func (e *Engine) executeTurn(sessionID, turnID string, prompt harness.PromptInput) {
	text := prompt.Text
	if e.consumeCancelPending(turnID) {
		e.finishTurnByID(sessionID, turnID, protocol.TurnCancelled, "", protocol.EventTurnCancelled)
		return
	}

	sess, err := e.store.GetSession(sessionID)
	if err != nil {
		return
	}
	if sess.PermissionMode == "" {
		sess.PermissionMode = protocol.PermAsk
	}
	if err := e.validatePermission(sess.Provider, sess.PermissionMode); err != nil {
		// Legacy persisted sessions (e.g., Claude workspace-write woken by subagent completion)
		// safely downgrade to a narrower supported mode; read-only still fails closed.
		if caps, capsErr := e.providerStaticCaps(sess.Provider); capsErr == nil {
			if downgraded, ok := protocol.DowngradePermissionMode(sess.PermissionMode, caps.EffectivePermissionModes()); ok && caps.SupportsPermissionMode(downgraded) {
				sess.PermissionMode = downgraded
			} else {
				e.failTurn(nil, sessionID, turnID, err.Error())
				return
			}
		} else {
			e.failTurn(nil, sessionID, turnID, err.Error())
			return
		}
	}
	cwd := sess.CWD
	unpinWorktree := func() {}
	defer func() { unpinWorktree() }()
	if sess.WorkspaceID != "" {
		ws, err := e.store.GetWorkspace(sess.WorkspaceID)
		if err != nil {
			if errors.Is(err, storage.ErrNotFound) {
				e.failTurn(nil, sessionID, turnID, ErrWorkspaceRemoved.Error())
				return
			}
			e.failTurn(nil, sessionID, turnID, "workspace lookup failed: "+err.Error())
			return
		}
		if cwd == "" {
			cwd = ws.RootPath
		} else if cwd != ws.RootPath {
			unpinWorktree = e.pinWorktreePath(cwd)
			wtCtx, cancelWT := context.WithTimeout(e.baseCtx, 30*time.Second)
			e.liveMu.Lock()
			cancelled := e.cancelPending[turnID]
			if !cancelled {
				e.turnCancels[turnID] = cancelWT
			}
			e.liveMu.Unlock()
			if cancelled {
				cancelWT()
				e.consumeCancelPending(turnID)
				e.finishTurnByID(sessionID, turnID, protocol.TurnCancelled, "", protocol.EventTurnCancelled)
				return
			}
			wtErr := e.ensureManagedWorktreeReady(wtCtx, ws.RootPath, sess)
			e.liveMu.Lock()
			delete(e.turnCancels, turnID)
			e.liveMu.Unlock()
			cancelWT()
			if wtErr != nil {
				if e.consumeCancelPending(turnID) || wtCtx.Err() == context.Canceled {
					e.finishTurnByID(sessionID, turnID, protocol.TurnCancelled, "", protocol.EventTurnCancelled)
					return
				}
				e.failTurn(nil, sessionID, turnID, wtErr.Error())
				return
			}
		}
	} else {
		// Genuine no-project session: ensure its scratch directory exists on disk.
		if cwd == "" {
			dir, err := e.ensureSessionScratchDir(sessionID)
			if err != nil {
				e.failTurn(nil, sessionID, turnID, "prepare scratch directory: "+err.Error())
				return
			}
			cwd = dir
			sess.CWD = dir
		} else if err := e.ensureExistingScratchDir(cwd); err != nil {
			e.failTurn(nil, sessionID, turnID, "prepare scratch directory: "+err.Error())
			return
		}
	}

	if sess.WorkspaceID != "" {
		snapCtx, cancelSnap := context.WithCancel(e.baseCtx)
		e.liveMu.Lock()
		cancelled := e.cancelPending[turnID]
		if !cancelled {
			e.turnCancels[turnID] = cancelSnap
		}
		e.liveMu.Unlock()
		if cancelled {
			cancelSnap()
			e.consumeCancelPending(turnID)
			e.finishTurnByID(sessionID, turnID, protocol.TurnCancelled, "", protocol.EventTurnCancelled)
			return
		}
		if err := e.captureTurnTree(snapCtx, sess.ID, cwd); err != nil && snapCtx.Err() == nil {
			slog.Warn("Git turn snapshot unavailable")
		}
		e.liveMu.Lock()
		delete(e.turnCancels, turnID)
		e.liveMu.Unlock()
		cancelSnap()
	}
	if e.baseCtx.Err() != nil {
		return
	}
	if e.consumeCancelPending(turnID) {
		e.finishTurnByID(sessionID, turnID, protocol.TurnCancelled, "", protocol.EventTurnCancelled)
		return
	}
	ls, err := e.ensureLiveSession(sess, cwd)
	if err != nil {
		if e.consumeCancelPending(turnID) {
			e.finishTurnByID(sessionID, turnID, protocol.TurnCancelled, "", protocol.EventTurnCancelled)
			return
		}
		e.failTurn(nil, sessionID, turnID, err.Error())
		return
	}
	_, seenOrder, err := e.store.ProviderThread(sessionID, sess.Provider)
	if err == nil {
		text, err = e.handoffPrompt(sess, turnID, cwd, text, seenOrder)
	}
	if err != nil {
		e.failTurn(nil, sessionID, turnID, fmt.Sprintf("prepare conversation context: %v", err))
		return
	}

	// Check again in case CancelTurn arrived while the provider subprocess was initializing.
	if e.consumeCancelPending(turnID) {
		e.finishTurn(ls, turnID, protocol.TurnCancelled, "", protocol.EventTurnCancelled)
		return
	}

	ls.mu.Lock()
	ls.activeTurnID = turnID
	ls.usageModel = sess.Model
	ls.cancelRequested = false
	ls.msgItemIDs = make(map[string]string)
	ls.msgBuffers = make(map[string]*strings.Builder)
	ls.msgCompleted = make(map[string]bool)
	ls.thinkItemIDs = make(map[string]string)
	ls.thinkBuffers = make(map[string]*strings.Builder)
	ls.thinkStartedAt = make(map[string]time.Time)
	ls.thinkCompleted = make(map[string]bool)
	ls.toolItemIDs = make(map[string]string)
	ps := ls.providerSess
	ls.mu.Unlock()

	if ev, err := e.store.TransitionTurnTx(sessionID, turnID, protocol.TurnRunning, "", protocol.EventTurnStarted); err == nil {
		e.publish(ev)
	}

	prompt.TurnID = turnID
	prompt.Text = text
	if err := ps.Prompt(e.baseCtx, prompt); err != nil {
		if e.isWakeTurn(turnID) {
			_ = e.store.ReleaseSubagentDelivery(turnID)
		}
		e.failTurn(ls, sessionID, turnID, err.Error())
		// Close provider subprocess so consumeProviderEvents exits cleanly (no orphan or Close() hang).
		_ = ps.Close()
		return
	}

	// If CancelTurn arrived concurrently during synchronous Prompt admission, forward Cancel now.
	if e.consumeCancelPending(turnID) {
		ls.mu.Lock()
		if ls.activeTurnID == turnID {
			ls.cancelRequested = true
		}
		ls.mu.Unlock()
		e.armCancelWatchdog(ls, turnID, ps)
		cancelCtx, cancel := context.WithTimeout(e.baseCtx, 5*time.Second)
		_ = ps.Cancel(cancelCtx)
		cancel()
	}
}

func (e *Engine) ensureLiveSession(sess protocol.Session, cwd string) (*liveSession, error) {
	trust, err := e.sessionProjectTrust(sess)
	if err != nil {
		return nil, err
	}
	e.liveMu.Lock()
	existing := e.live[sess.ID]
	e.liveMu.Unlock()
	if existing != nil {
		if existing.provider == sess.Provider && existing.permissionMode == sess.PermissionMode && existing.cwd == cwd && existing.projectTrust == trust {
			return existing, nil
		}
		if err := existing.providerSess.Close(); err != nil {
			return nil, fmt.Errorf("stop previous Agent runtime: %w", err)
		}
		select {
		case <-existing.done:
		case <-e.baseCtx.Done():
			return nil, e.baseCtx.Err()
		case <-time.After(5 * time.Second):
			return nil, fmt.Errorf("previous Agent runtime did not stop")
		}
	}

	ad, ok := e.adapters[sess.Provider]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrProviderUnavailable, sess.Provider)
	}

	startOpts := harness.StartOptions{
		CWD:            cwd,
		Model:          sess.Model,
		PermissionMode: sess.PermissionMode,
		ProjectTrust:   trust,
		SessionTools:   e.sessionTools(sess.ID),
	}
	if sess.ParentSessionID == "" {
		startOpts.Delegation = e.delegationTools(sess.ID)
	}
	var (
		ps             harness.Session
		resumeFallback string
		fresh          bool
	)
	nativeID, _, err := e.store.ProviderThread(sess.ID, sess.Provider)
	if err != nil {
		return nil, err
	}
	if nativeID != "" && harness.SupportsResume(ad) {
		ps, err = ad.Resume(e.baseCtx, harness.ResumeOptions{
			StartOptions:      startOpts,
			ProviderSessionID: nativeID,
		})
		if err != nil {
			resumeFallback = err.Error()
			fresh = true
			ps, err = ad.Start(e.baseCtx, startOpts)
		}
	} else {
		fresh = true
		ps, err = ad.Start(e.baseCtx, startOpts)
	}
	if err != nil {
		return nil, err
	}

	if pid := ps.ProviderSessionID(); fresh || (pid != "" && pid != nativeID) {
		if err := e.store.RecordProviderThread(sess.ID, sess.Provider, pid, fresh); err != nil {
			_ = ps.Close()
			return nil, fmt.Errorf("record Agent thread: %w", err)
		}
	}

	if fresh && sess.Usage.Valid() {
		reset, err := e.store.RecordContextUsage(sess.ID, sess.ActiveTurnID, sess.Model, protocol.ContextUsage{})
		if err != nil {
			_ = ps.Close()
			return nil, fmt.Errorf("reset context usage: %w", err)
		}
		e.publish(reset)
	}
	if resumeFallback != "" {
		// Explicitly inform clients whenever provider resume failed and a fresh context started.
		noticePayload, _ := json.Marshal(protocol.NoticePayload{
			Title:  "Started fresh provider session",
			Detail: "Previous provider session could not be resumed: " + resumeFallback,
		})
		if ev, nerr := e.store.UpsertItemAndEventTx(protocol.Item{
			ID:        "item-" + uuid.NewString()[:8],
			SessionID: sess.ID,
			Kind:      protocol.ItemStatusNotice,
			Status:    "info",
			Payload:   noticePayload,
		}, protocol.EventSessionUpdated, nil); nerr == nil {
			e.publish(ev)
		}
	}

	ls := &liveSession{
		sessionID:      sess.ID,
		providerSess:   ps,
		provider:       sess.Provider,
		permissionMode: sess.PermissionMode,
		projectTrust:   trust,
		cwd:            cwd,
		done:           make(chan struct{}),
		msgItemIDs:     make(map[string]string),
		msgBuffers:     make(map[string]*strings.Builder),
		msgCompleted:   make(map[string]bool),
		thinkItemIDs:   make(map[string]string),
		thinkBuffers:   make(map[string]*strings.Builder),
		thinkStartedAt: make(map[string]time.Time),
		thinkCompleted: make(map[string]bool),
		toolItemIDs:    make(map[string]string),
		approvalCorr:   make(map[string]string),
	}

	e.liveMu.Lock()
	// Close snapshots the registry under this same lock after cancelling baseCtx.
	if err := e.baseCtx.Err(); err != nil {
		e.liveMu.Unlock()
		_ = ps.Close()
		return nil, err
	}
	if existing, ok := e.live[sess.ID]; ok {
		e.liveMu.Unlock()
		_ = ps.Close()
		return existing, nil
	}
	e.live[sess.ID] = ls
	e.liveMu.Unlock()

	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		e.consumeProviderEvents(ls, ps)
	}()
	return ls, nil
}

func (e *Engine) consumeProviderEvents(ls *liveSession, ps harness.Session) {
	defer close(ls.done)
	defer e.dropLiveSession(ls.sessionID, ls)

	for ev := range ps.Events() {
		ls.mu.Lock()
		turnID := ls.activeTurnID
		model := ls.usageModel
		ls.mu.Unlock()

		switch ev.Kind {
		case harness.EventSessionReady:
			if ev.ProviderSessionID != "" {
				if err := e.store.RecordProviderThread(ls.sessionID, ls.provider, ev.ProviderSessionID, false); err != nil && turnID != "" {
					e.failTurn(ls, ls.sessionID, turnID, fmt.Sprintf("record Agent thread: %v", err))
				}
			}

		case harness.EventSessionTitle:
			if turnID != "" {
				title := []rune(strings.Join(strings.FieldsFunc(ev.Text, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " "))
				if len(title) == 0 {
					continue
				}
				if _, err := e.applySuggestedTitle(ls.sessionID, string(title[:min(len(title), 64)])); err != nil {
					slog.Error("save session title", "error", err)
				}
			}
		case harness.EventContextUsage:
			if ev.UsageTurnID != "" {
				turnID = ev.UsageTurnID
			}
			if turnID == "" || !ev.Usage.Valid() {
				continue
			}
			committed, err := e.store.RecordContextUsage(ls.sessionID, turnID, model, ev.Usage)
			if errors.Is(err, storage.ErrNotFound) {
				continue
			}
			if err != nil {
				slog.Error("save context usage", "error", err)
				continue
			}
			e.publish(committed)

		case harness.EventThinkingDelta:
			if turnID == "" || ev.Text == "" {
				continue
			}
			key := ev.ItemID
			if key == "" {
				key = turnID + "-think"
			}
			ls.mu.Lock()
			if ls.thinkCompleted[key] {
				ls.mu.Unlock()
				continue
			}
			itemID, ok := ls.thinkItemIDs[key]
			if !ok {
				itemID = "item-" + uuid.NewString()[:8]
				ls.thinkItemIDs[key] = itemID
				ls.thinkStartedAt[key] = time.Now()
			}
			buf := ls.thinkBuffers[key]
			if buf == nil {
				buf = &strings.Builder{}
				ls.thinkBuffers[key] = buf
			}
			buf.WriteString(ev.Text)
			fullText := buf.String()
			ls.mu.Unlock()

			payload, _ := json.Marshal(protocol.MessagePayload{Text: fullText})
			deltaPayload, _ := json.Marshal(map[string]any{"delta": ev.Text, "text": fullText})
			if committed, err := e.store.UpsertItemAndEventTx(protocol.Item{
				ID:        itemID,
				SessionID: ls.sessionID,
				TurnID:    turnID,
				Kind:      protocol.ItemThinking,
				Status:    "streaming",
				Payload:   payload,
			}, protocol.EventThinkingDelta, deltaPayload); err == nil {
				e.publish(committed)
			}

		case harness.EventThinkingCompleted:
			if turnID == "" {
				continue
			}
			key := ev.ItemID
			if key == "" {
				key = turnID + "-think"
			}
			ls.mu.Lock()
			if ls.thinkCompleted[key] {
				ls.mu.Unlock()
				continue
			}
			itemID, ok := ls.thinkItemIDs[key]
			if !ok {
				itemID = "item-" + uuid.NewString()[:8]
				ls.thinkItemIDs[key] = itemID
			}
			finalText := ev.Text
			if finalText == "" {
				if buf, ok := ls.thinkBuffers[key]; ok && buf != nil {
					finalText = buf.String()
				}
			}
			var durMS int64
			if st, ok := ls.thinkStartedAt[key]; ok && !st.IsZero() {
				durMS = time.Since(st).Milliseconds()
			}
			ls.thinkCompleted[key] = true
			ls.mu.Unlock()

			payload, _ := json.Marshal(protocol.MessagePayload{Text: finalText, DurationMS: durMS})
			if committed, err := e.store.UpsertItemAndEventTx(protocol.Item{
				ID:        itemID,
				SessionID: ls.sessionID,
				TurnID:    turnID,
				Kind:      protocol.ItemThinking,
				Status:    "completed",
				Payload:   payload,
			}, protocol.EventThinkingCompleted, nil); err == nil {
				e.publish(committed)
			}

		case harness.EventMessageDelta:
			if turnID == "" || ev.Text == "" {
				continue
			}
			key := ev.ItemID
			if key == "" {
				key = turnID + "-msg"
			}
			ls.mu.Lock()
			if ls.msgCompleted[key] {
				ls.mu.Unlock()
				continue
			}
			itemID, ok := ls.msgItemIDs[key]
			if !ok {
				itemID = "item-" + uuid.NewString()[:8]
				ls.msgItemIDs[key] = itemID
			}
			buf := ls.msgBuffers[key]
			if buf == nil {
				buf = &strings.Builder{}
				ls.msgBuffers[key] = buf
			}
			buf.WriteString(ev.Text)
			fullText := buf.String()
			ls.mu.Unlock()

			payload, _ := json.Marshal(protocol.MessagePayload{Text: fullText})
			deltaPayload, _ := json.Marshal(map[string]any{"delta": ev.Text, "text": fullText})
			if committed, err := e.store.UpsertItemAndEventTx(protocol.Item{
				ID:        itemID,
				SessionID: ls.sessionID,
				TurnID:    turnID,
				Kind:      protocol.ItemAssistantMessage,
				Status:    "streaming",
				Payload:   payload,
			}, protocol.EventMessageDelta, deltaPayload); err == nil {
				e.publish(committed)
			}

		case harness.EventMessageCompleted:
			if turnID == "" {
				continue
			}
			key := ev.ItemID
			if key == "" {
				key = turnID + "-msg"
			}
			ls.mu.Lock()
			if ls.msgCompleted[key] {
				ls.mu.Unlock()
				continue
			}
			itemID, ok := ls.msgItemIDs[key]
			if !ok {
				itemID = "item-" + uuid.NewString()[:8]
				ls.msgItemIDs[key] = itemID
			}
			finalText := ev.Text
			if finalText == "" {
				if buf, ok := ls.msgBuffers[key]; ok && buf != nil {
					finalText = buf.String()
				}
			}
			ls.msgCompleted[key] = true
			ls.mu.Unlock()

			payload, _ := json.Marshal(protocol.MessagePayload{Text: finalText})
			if committed, err := e.store.UpsertItemAndEventTx(protocol.Item{
				ID:        itemID,
				SessionID: ls.sessionID,
				TurnID:    turnID,
				Kind:      protocol.ItemAssistantMessage,
				Status:    "completed",
				Payload:   payload,
			}, protocol.EventMessageCompleted, nil); err == nil {
				e.publish(committed)
			}

		case harness.EventToolStarted, harness.EventToolUpdated, harness.EventToolCompleted:
			if turnID == "" || ev.Tool == nil || ev.Tool.Name == "shoal_suggest_title" {
				continue
			}
			key := ev.Tool.ToolCallID
			if key == "" {
				key = ev.ItemID
			}
			if key == "" {
				key = uuid.NewString()[:8]
			}
			ls.mu.Lock()
			itemID, ok := ls.toolItemIDs[key]
			if !ok {
				itemID = "item-" + uuid.NewString()[:8]
				ls.toolItemIDs[key] = itemID
			}
			ls.mu.Unlock()

			tp := protocol.ToolPayload{
				AddedLines: ev.Tool.AddedLines,
				ToolCallID: ev.Tool.ToolCallID,
				Name:       ev.Tool.Name,
				Category:   ev.Tool.Category,
				Title:      ev.Tool.Title,
				Summary:    ev.Tool.Summary,
				Command:    ev.Tool.Command,
				FilePath:   ev.Tool.FilePath,
				Output:     ev.Tool.Output,
				Truncated:  ev.Tool.Truncated,
				Status:     ev.Tool.Status,
			}
			payload, _ := json.Marshal(tp)
			evKind := protocol.EventToolUpdated
			if ev.Kind == harness.EventToolStarted {
				evKind = protocol.EventToolStarted
			} else if ev.Kind == harness.EventToolCompleted {
				evKind = protocol.EventToolFinished
			}
			if committed, err := e.store.UpsertItemAndEventTx(protocol.Item{
				ID:        itemID,
				SessionID: ls.sessionID,
				TurnID:    turnID,
				Kind:      protocol.ItemToolCall,
				Status:    tp.Status,
				Payload:   payload,
			}, evKind, nil); err == nil {
				e.publish(committed)
			}

		case harness.EventApprovalRequested:
			if turnID == "" || ev.Approval == nil {
				continue
			}
			ap, committed, err := e.store.CreateApprovalTx(protocol.Approval{
				SessionID:           ls.sessionID,
				TurnID:              turnID,
				ProviderCorrelation: ev.Approval.CorrelationID,
				ToolName:            ev.Approval.ToolName,
				Command:             ev.Approval.Command,
				Reason:              ev.Approval.Reason,
				Risk:                ev.Approval.Risk,
			})
			if err == nil {
				ls.mu.Lock()
				ls.approvalCorr[ap.ID] = ev.Approval.CorrelationID
				ls.mu.Unlock()
				e.publish(committed)
				e.publishSubagentApproval(turnID)
				e.armApprovalDeadline(ls, ps, turnID, ap.ID, ev.Approval.CorrelationID)
			}

		case harness.EventTurnCompleted:
			if turnID == "" {
				continue
			}
			e.finishTurn(ls, turnID, protocol.TurnCompleted, "", protocol.EventTurnFinished)

		case harness.EventTurnCancelled:
			if turnID == "" {
				continue
			}
			e.finishTurn(ls, turnID, protocol.TurnCancelled, "", protocol.EventTurnCancelled)

		case harness.EventTurnFailed:
			if turnID == "" {
				continue
			}
			e.finishTurn(ls, turnID, protocol.TurnFailed, ev.Error, protocol.EventTurnFailed)
		}
	}

	// If provider exited while a turn was still open, finalize any streaming thinking items and
	// transition the turn cleanly rather than leaving it stuck.
	ls.mu.Lock()
	leftoverTurn := ls.activeTurnID
	cancelReq := ls.cancelRequested
	ls.mu.Unlock()
	if leftoverTurn != "" {
		e.finalizeOpenThinking(ls, leftoverTurn)
		ls.mu.Lock()
		if ls.activeTurnID == leftoverTurn {
			ls.activeTurnID = ""
		}
		ls.mu.Unlock()
		if cancelReq || e.consumeCancelPending(leftoverTurn) {
			e.finishTurnByID(ls.sessionID, leftoverTurn, protocol.TurnCancelled, "", protocol.EventTurnCancelled)
		} else if e.baseCtx.Err() != nil {
			e.finishTurnByID(ls.sessionID, leftoverTurn, protocol.TurnInterrupted, "engine shutting down", protocol.EventTurnInterrupted)
		} else {
			e.finishTurnByID(ls.sessionID, leftoverTurn, protocol.TurnFailed, "agent process exited unexpectedly", protocol.EventTurnFailed)
		}
	}
}

func (e *Engine) armApprovalDeadline(ls *liveSession, ps harness.Session, turnID, approvalID, corrID string) {
	if e.approvalTimeout <= 0 {
		return
	}
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		timer := time.NewTimer(e.approvalTimeout)
		defer timer.Stop()
		select {
		case <-e.baseCtx.Done():
			return
		case <-timer.C:
		}
		ls.mu.Lock()
		_, stillPending := ls.approvalCorr[approvalID]
		ls.mu.Unlock()
		if !stillPending {
			return
		}
		events, err := e.store.ExpireApprovalTx(ls.sessionID, turnID, approvalID)
		if err != nil {
			slog.Error("expire approval", "error", err)
			return
		}
		if len(events) == 0 {
			return
		}
		ls.mu.Lock()
		delete(ls.approvalCorr, approvalID)
		ls.mu.Unlock()
		for _, ev := range events {
			e.publish(ev)
		}
		e.publishSubagentApproval(turnID)
		// Only the transaction winner delivers a decision to the provider.
		ctx, cancel := context.WithTimeout(e.baseCtx, 5*time.Second)
		defer cancel()
		if err := ps.RespondApproval(ctx, corrID, false); err != nil {
			slog.Error("deliver expired approval", "error", err)
			ls.mu.Lock()
			active := ls.activeTurnID == turnID
			ls.mu.Unlock()
			if active {
				if err := ps.Close(); err != nil {
					slog.Error("close provider after approval delivery failed", "error", err)
				}
			}
		}
	}()
}

func (e *Engine) finalizeOpenThinking(ls *liveSession, turnID string) {
	if ls == nil || turnID == "" {
		return
	}
	type pendingThink struct {
		itemID string
		text   string
		durMS  int64
	}
	var pending []pendingThink
	ls.mu.Lock()
	if ls.activeTurnID != turnID {
		ls.mu.Unlock()
		return
	}
	for key, itemID := range ls.thinkItemIDs {
		if ls.thinkCompleted[key] {
			continue
		}
		ls.thinkCompleted[key] = true
		var txt string
		if buf, ok := ls.thinkBuffers[key]; ok && buf != nil {
			txt = buf.String()
		}
		var durMS int64
		if st, ok := ls.thinkStartedAt[key]; ok && !st.IsZero() {
			durMS = time.Since(st).Milliseconds()
		}
		pending = append(pending, pendingThink{itemID: itemID, text: txt, durMS: durMS})
	}
	ls.mu.Unlock()
	for _, pt := range pending {
		payload, _ := json.Marshal(protocol.MessagePayload{Text: pt.text, DurationMS: pt.durMS})
		if committed, err := e.store.UpsertItemAndEventTx(protocol.Item{
			ID:        pt.itemID,
			SessionID: ls.sessionID,
			TurnID:    turnID,
			Kind:      protocol.ItemThinking,
			Status:    "completed",
			Payload:   payload,
		}, protocol.EventThinkingCompleted, nil); err == nil {
			e.publish(committed)
		}
	}
}

func (e *Engine) finishTurn(ls *liveSession, turnID string, state protocol.TurnState, errMsg string, kind protocol.EventKind) {
	sessionID := ""
	if ls != nil {
		e.finalizeOpenThinking(ls, turnID)
		sessionID = ls.sessionID
		ls.mu.Lock()
		if ls.activeTurnID == turnID {
			ls.activeTurnID = ""
		}
		ls.mu.Unlock()
	}
	e.finishTurnByID(sessionID, turnID, state, errMsg, kind)
}

func (e *Engine) finishTurnByID(sessionID, turnID string, state protocol.TurnState, errMsg string, kind protocol.EventKind) {
	e.clearCancelPending(turnID)
	isWake := e.takeWakeTurn(turnID)
	if sessionID == "" {
		return
	}
	if expEvs, err := e.store.ExpireTurnApprovalsTx(sessionID, turnID); err == nil {
		for _, ev := range expEvs {
			e.publish(ev)
		}
	}
	if events, err := e.store.FinishTurnTx(sessionID, turnID, state, errMsg, kind); err == nil {
		for _, ev := range events {
			e.publish(ev)
			if ev.SessionID != sessionID {
				e.clearWakeFailures(ev.SessionID)
			}
		}
		if isWake {
			switch state {
			case protocol.TurnCompleted:
				e.clearWakeFailures(sessionID)
				e.scheduleSubagentWake()
			case protocol.TurnFailed:
				e.recordWakeFailure(sessionID)
			default:
				e.scheduleSubagentWake()
			}
		} else {
			e.scheduleSubagentWake()
		}
	}
}

func (e *Engine) markWakeTurn(turnID string) {
	e.wakeMu.Lock()
	e.wakeTurns[turnID] = true
	e.wakeMu.Unlock()
}

func (e *Engine) isWakeTurn(turnID string) bool {
	e.wakeMu.Lock()
	defer e.wakeMu.Unlock()
	return e.wakeTurns[turnID]
}

func (e *Engine) takeWakeTurn(turnID string) bool {
	e.wakeMu.Lock()
	defer e.wakeMu.Unlock()
	v := e.wakeTurns[turnID]
	delete(e.wakeTurns, turnID)
	return v
}

func (e *Engine) canWakeParent(parentID string) bool {
	e.wakeMu.Lock()
	defer e.wakeMu.Unlock()
	st, ok := e.wakeFailures[parentID]
	if !ok {
		return true
	}
	if st.exhausted {
		return false
	}
	return !time.Now().Before(st.nextRetry)
}

func (e *Engine) clearWakeFailures(parentID string) {
	e.wakeMu.Lock()
	delete(e.wakeFailures, parentID)
	e.wakeMu.Unlock()
}

func (e *Engine) recordWakeFailure(parentID string) {
	e.wakeMu.Lock()
	st := e.wakeFailures[parentID]
	st.count++
	if st.count >= maxWakeRetries {
		st.exhausted = true
		e.wakeFailures[parentID] = st
		e.wakeMu.Unlock()
		return
	}
	delay := e.wakeRetryDelay * time.Duration(1<<(st.count-1))
	st.nextRetry = time.Now().Add(delay)
	e.wakeFailures[parentID] = st
	e.wakeMu.Unlock()

	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-e.baseCtx.Done():
			return
		case <-timer.C:
			e.scheduleSubagentWake()
		}
	}()
}

func (e *Engine) failTurn(ls *liveSession, sessionID, turnID, errMsg string) {
	if ls != nil {
		e.finalizeOpenThinking(ls, turnID)
		ls.mu.Lock()
		if ls.activeTurnID == turnID {
			ls.activeTurnID = ""
		}
		ls.mu.Unlock()
	}
	e.finishTurnByID(sessionID, turnID, protocol.TurnFailed, errMsg, protocol.EventTurnFailed)
}

func (e *Engine) dropLiveSession(sessionID string, ls *liveSession) {
	e.liveMu.Lock()
	if cur, ok := e.live[sessionID]; ok && cur == ls {
		delete(e.live, sessionID)
	}
	e.liveMu.Unlock()
}
