package client

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

var (
	ErrHostNotFound          = errors.New("host not found")
	ErrSessionNotFound       = errors.New("session not found")
	ErrHostOffline           = errors.New("host is not connected")
	ErrSessionBusy           = errors.New("session already has an active turn")
	ErrApprovalMissing       = errors.New("approval not found or already resolved")
	ErrProviderUnavailable   = errors.New("provider adapter is not available on this host")
	ErrProviderAuth          = errors.New("selected Agent is not signed in or its login expired")
	ErrEmptyConversation     = errors.New("session has no messages to summarize")
	ErrTitleRegenerateFailed = errors.New("could not generate a valid session title")
	// ErrTitleRegenerateUnsupported: the Engine does not advertise session.regenerate_title.
	ErrTitleRegenerateUnsupported = errors.New("engine does not support regenerating session titles")
	ErrWorkspaceRequired          = errors.New("add a project workspace before creating a session")
	ErrEngineIdentityChanged      = errors.New("engine identity changed; re-pair required")
	// ErrWorktreeChoiceUnsupported: the Engine does not advertise choosing a
	// worktree's fate when deleting, so the choice was not sent; nothing was deleted.
	ErrWorktreeChoiceUnsupported = errors.New("engine does not support choosing what becomes of the worktree")
	// ErrWorktreeOutcomeUnreported: a worktree choice was sent, but the Engine's
	// answer did not say what became of the worktree. The deletion it confirmed
	// stands; only the worktree's fate is unknown.
	ErrWorktreeOutcomeUnreported = errors.New("engine did not report what became of the worktree")
	// ErrSessionTreeChanged: the Engine found the session tree other than when the
	// user confirmed, and deleted nothing; the confirmation has to be made anew.
	ErrSessionTreeChanged = errors.New("session tree changed since it was confirmed")
	// ErrWorktreeNotInTree: the worktree a delete named is not one of the session
	// tree's as the Engine sees it; nothing was deleted.
	ErrWorktreeNotInTree = errors.New("worktree is not one of the deleted session tree's")
	// ErrSteerUnavailable: the session still has an active turn, but it cannot
	// accept a mid-turn steer right now (for example, while the provider subprocess
	// is initializing or the turn is already cancelling). Callers can fall back
	// to cancel-and-resend.
	ErrSteerUnavailable = errors.New("active turn is temporarily unavailable for mid-turn steering")
	// ErrFileConflict: saving a workspace file failed because the file on disk
	// changed since the client last read or saved it.
	ErrFileConflict = errors.New("file changed on disk")
	// ErrRequestSuperseded: the request was canceled on the server because a
	// newer request superseded it.
	ErrRequestSuperseded = errors.New("request superseded")
)

// MockOptions tunes MockClient timing for interactive previews vs deterministic tests.
type MockOptions struct {
	// InstantStreaming completes streamed replies synchronously without wall-clock delays.
	InstantStreaming bool
	// StreamInterval controls the cadence of simulated token chunks when InstantStreaming is false.
	StreamInterval time.Duration
	// ProjectTrustCheck decides which Pi conversations still need a project
	// trust decision; nil asks for none. A project with a recorded decision
	// never asks, whatever the hook says.
	ProjectTrustCheck func(hostID string, params protocol.ProjectTrustCheckParams) protocol.ProjectTrustStatus
	// IncludeResumeFixtures leaves sess-remote-edge without a ProviderSessionID
	// and adds a generic ACP session so -mock verification can reach both disabled
	// resume-command menu states without altering the default mock dataset.
	IncludeResumeFixtures bool
	// IncludeWorktreeSetupFixtures adds running and failed worktree preparation
	// sessions so -mock verification can inspect both preparation card states
	// without altering the default mock dataset.
	IncludeWorktreeSetupFixtures bool
	// IncludePlanFixtures adds running, stopped-with-residual-in-progress, and
	// all-done plan sessions (plus running subagents) so -mock verification can
	// inspect collapsed plan pills, expanded checklists, and stopped indicators
	// without altering the default mock dataset.
	IncludePlanFixtures bool
	// IncludeGitPRFixtures adds sessions with turn edit cards, conflicts, and
	// same-branch setups for -mock verification of the commit/push/PR flow.
	IncludeGitPRFixtures bool
	// IncludeMilestoneFixtures adds sessions showcasing context compaction states
	// (#182), model wait/retry backoff (#183), and durable Git milestone rows (#184)
	// without altering the default mock dataset.
	IncludeMilestoneFixtures bool
	// IncludeAuthFixtures configures mock providers with mixed auth/update states
	// (Codex ready + update available, Claude Code unauthenticated, Pi unconfigured)
	// and an auth-expired session so -mock verification can inspect all #190 states
	// without altering the default mock dataset.
	IncludeAuthFixtures bool
	// IncludeSidebarShowcaseFixtures enriches mock sessions with linked GitHub
	// PR/Issue references and idle time-only sessions so -mock verification can
	// inspect all sidebar card states without altering the default mock dataset.
	IncludeSidebarShowcaseFixtures bool
}

// MockClient is an in-memory implementation of Client with realistic multi-host
// workspaces, streaming Markdown, tool events, approvals, and a 1,000-item session.
type MockClient struct {
	hidden            map[SessionKey][]*Item
	mu                sync.Mutex
	opts              MockOptions
	hosts             []Host
	workspaces        map[string][]Workspace
	sessions          map[SessionKey]*Session
	sessionOrder      []SessionKey
	items             map[SessionKey][]*Item
	diffs             map[SessionKey][]DiffFile
	activeCancel      map[SessionKey]context.CancelFunc
	activeTurnStarted map[SessionKey]time.Time
	cleanupSettings   map[string]WorktreeCleanupSettings
	worktreeSettings  map[string]protocol.WorkspaceWorktreeSettingsResult // hostID+"\x00"+workspaceID
	subs              map[uint64]func(Event)
	nextSub           uint64
	nextID            atomic.Int64
}

// NewMockClient builds a populated Phase 1 prototype data store.
func NewMockClient(opts MockOptions) *MockClient {
	if opts.StreamInterval <= 0 {
		opts.StreamInterval = 32 * time.Millisecond
	}
	m := &MockClient{hidden: make(map[SessionKey][]*Item),
		opts:              opts,
		workspaces:        make(map[string][]Workspace),
		sessions:          make(map[SessionKey]*Session),
		items:             make(map[SessionKey][]*Item),
		diffs:             make(map[SessionKey][]DiffFile),
		activeCancel:      make(map[SessionKey]context.CancelFunc),
		activeTurnStarted: make(map[SessionKey]time.Time),
		cleanupSettings:   make(map[string]WorktreeCleanupSettings),
		worktreeSettings:  make(map[string]protocol.WorkspaceWorktreeSettingsResult),
		subs:              make(map[uint64]func(Event)),
	}
	m.nextID.Store(5000)
	m.seed()
	return m
}

func (m *MockClient) WorktreeCleanupSettings(_ context.Context, hostID string) (WorktreeCleanupSettings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.requireConnectedHostLocked(hostID); err != nil {
		return WorktreeCleanupSettings{}, err
	}
	if cfg, ok := m.cleanupSettings[hostID]; ok {
		return cfg, nil
	}
	return DefaultWorktreeCleanupSettings(), nil
}

func (m *MockClient) SetWorktreeCleanupSettings(_ context.Context, hostID string, settings WorktreeCleanupSettings) (WorktreeCleanupSettings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.requireConnectedHostLocked(hostID); err != nil {
		return WorktreeCleanupSettings{}, err
	}
	if settings.InactiveDays < 1 {
		settings.InactiveDays = 1
	} else if settings.InactiveDays > 365 {
		settings.InactiveDays = 365
	}
	m.cleanupSettings[hostID] = settings
	return settings, nil
}

func (m *MockClient) RunWorktreeCleanup(_ context.Context, hostID string) (WorktreeCleanupResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.requireConnectedHostLocked(hostID); err != nil {
		return WorktreeCleanupResult{}, err
	}
	return WorktreeCleanupResult{}, nil
}

func mockWorkspaceSettingsKey(hostID, workspaceID string) string {
	return hostID + "\x00" + workspaceID
}

func (m *MockClient) WorkspaceWorktreeSettings(_ context.Context, hostID, workspaceID string) (protocol.WorkspaceWorktreeSettingsResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.requireConnectedHostLocked(hostID); err != nil {
		return protocol.WorkspaceWorktreeSettingsResult{}, err
	}
	if !m.hasWorkspaceLocked(hostID, workspaceID) {
		return protocol.WorkspaceWorktreeSettingsResult{}, ErrSessionNotFound
	}
	if res, ok := m.worktreeSettings[mockWorkspaceSettingsKey(hostID, workspaceID)]; ok {
		res.Settings = res.Settings.Clone()
		res.IncludePatterns = append([]string(nil), res.IncludePatterns...)
		return res, nil
	}
	return protocol.WorkspaceWorktreeSettingsResult{
		WorkspaceID: workspaceID,
		Settings:    protocol.DefaultWorkspaceWorktreeSettings(),
	}, nil
}

func (m *MockClient) SetWorkspaceWorktreeSettings(_ context.Context, hostID, workspaceID string, settings protocol.WorkspaceWorktreeSettings) (protocol.WorkspaceWorktreeSettingsResult, error) {
	m.mu.Lock()
	if err := m.requireConnectedHostLocked(hostID); err != nil {
		m.mu.Unlock()
		return protocol.WorkspaceWorktreeSettingsResult{}, err
	}
	if !m.hasWorkspaceLocked(hostID, workspaceID) {
		m.mu.Unlock()
		return protocol.WorkspaceWorktreeSettingsResult{}, ErrSessionNotFound
	}
	norm := settings.Normalize()
	for _, pat := range norm.CopyFiles {
		if err := protocol.ValidateCopyPattern(pat); err != nil {
			m.mu.Unlock()
			return protocol.WorkspaceWorktreeSettingsResult{}, err
		}
	}
	key := mockWorkspaceSettingsKey(hostID, workspaceID)
	res := m.worktreeSettings[key]
	res.WorkspaceID = workspaceID
	res.Settings = norm.Clone()
	m.worktreeSettings[key] = res

	list := m.workspaces[hostID]
	for i := range list {
		if list[i].ID == workspaceID {
			list[i].DefaultWorktreeMode = norm.DefaultWorkspace
			break
		}
	}
	m.workspaces[hostID] = list
	host, _ := m.hostLocked(hostID)
	out := res
	out.Settings = out.Settings.Clone()
	out.IncludePatterns = append([]string(nil), out.IncludePatterns...)
	m.mu.Unlock()

	m.emit(Event{Kind: EventHostChanged, HostID: hostID, Host: &host})
	return out, nil
}

func (m *MockClient) RetryWorktreeSetup(_ context.Context, key SessionKey) (protocol.WorktreeSetup, error) {
	m.mu.Lock()
	if err := m.requireConnectedHostLocked(key.HostID); err != nil {
		m.mu.Unlock()
		return protocol.WorktreeSetup{}, err
	}
	s, ok := m.sessions[key]
	if !ok {
		m.mu.Unlock()
		return protocol.WorktreeSetup{}, ErrSessionNotFound
	}
	now := time.Now().UTC()
	var rev int64 = 1
	branch := s.Branch
	baseRef := "main"
	waitForSetup := true
	if s.WorktreeSetup != nil {
		rev = s.WorktreeSetup.Revision + 1
		if s.WorktreeSetup.Branch != "" {
			branch = s.WorktreeSetup.Branch
		}
		if s.WorktreeSetup.BaseRef != "" {
			baseRef = s.WorktreeSetup.BaseRef
		}
		waitForSetup = s.WorktreeSetup.WaitForSetup
	}
	next := protocol.WorktreeSetup{
		SessionID:    s.ID,
		Revision:     rev,
		Status:       protocol.WorktreeSetupDone,
		Branch:       branch,
		BaseRef:      baseRef,
		WaitForSetup: waitForSetup,
		Steps: []protocol.WorktreeSetupStep{
			{Kind: protocol.WorktreeStepCreate, Status: protocol.WorktreeStepDone, Detail: baseRef},
			{Kind: protocol.WorktreeStepCopy, Status: protocol.WorktreeStepDone, HasIncludeFile: true, CopiedFiles: []string{".env.local", ".npmrc"}},
			{Kind: protocol.WorktreeStepCommand, Status: protocol.WorktreeStepDone, Command: "npm ci"},
		},
		Output:     "$ npm ci\nadded 412 packages, and audited 413 packages in 6s\nfound 0 vulnerabilities\n",
		StartedAt:  now.Add(-6 * time.Second),
		FinishedAt: &now,
	}
	s.WorktreeSetup = next.Clone()
	if s.State == SessionError {
		s.State = SessionIdle
		s.ActiveTurnID = ""
		s.ErrorMessage = ""
	}
	cp := *s
	cp.WorktreeSetup = s.WorktreeSetup.Clone()
	m.mu.Unlock()
	m.emit(Event{Kind: EventSessionUpdated, HostID: key.HostID, SessionID: key.SessionID, Session: &cp})
	return next, nil
}

func (m *MockClient) SkipWorktreeSetup(_ context.Context, key SessionKey) (protocol.WorktreeSetup, error) {
	m.mu.Lock()
	if err := m.requireConnectedHostLocked(key.HostID); err != nil {
		m.mu.Unlock()
		return protocol.WorktreeSetup{}, err
	}
	s, ok := m.sessions[key]
	if !ok {
		m.mu.Unlock()
		return protocol.WorktreeSetup{}, ErrSessionNotFound
	}
	now := time.Now().UTC()
	var next protocol.WorktreeSetup
	if s.WorktreeSetup != nil {
		next = *s.WorktreeSetup.Clone()
	} else {
		next = protocol.WorktreeSetup{SessionID: s.ID, Branch: s.Branch, BaseRef: "main", StartedAt: now}
	}
	next.Revision++
	next.Status = protocol.WorktreeSetupSkipped
	next.Error = ""
	next.ExitCode = nil
	next.FinishedAt = &now
	for i := range next.Steps {
		if next.Steps[i].Status != protocol.WorktreeStepDone {
			next.Steps[i].Status = protocol.WorktreeStepSkipped
		}
	}
	s.WorktreeSetup = next.Clone()
	if s.State == SessionError {
		s.State = SessionIdle
		s.ActiveTurnID = ""
		s.ErrorMessage = ""
	}
	cp := *s
	cp.WorktreeSetup = s.WorktreeSetup.Clone()
	m.mu.Unlock()
	m.emit(Event{Kind: EventSessionUpdated, HostID: key.HostID, SessionID: key.SessionID, Session: &cp})
	return next, nil
}

func (m *MockClient) hasWorkspaceLocked(hostID, workspaceID string) bool {
	for _, w := range m.workspaces[hostID] {
		if w.ID == workspaceID {
			return true
		}
	}
	return false
}

func (m *MockClient) requireConnectedHostLocked(hostID string) error {
	for _, h := range m.hosts {
		if h.ID == hostID {
			if h.ConnState != ConnConnected {
				return ErrHostOffline
			}
			return nil
		}
	}
	return ErrHostNotFound
}

func (m *MockClient) Hosts() []Host {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Host, len(m.hosts))
	for i, h := range m.hosts {
		out[i] = cloneHost(h)
	}
	return out
}

func (m *MockClient) Workspaces(hostID string) []Workspace {
	m.mu.Lock()
	defer m.mu.Unlock()
	ws := m.workspaces[hostID]
	out := make([]Workspace, len(ws))
	copy(out, ws)
	return out
}

func (m *MockClient) sessionHasMessagesLocked(key SessionKey) bool {
	for _, it := range m.items[key] {
		if it != nil && (it.Kind == ItemUserMessage || it.Kind == ItemAssistantMessage) {
			return true
		}
	}
	return false
}

func (m *MockClient) Sessions(hostID, workspaceID string) []Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Session
	for _, key := range m.sessionOrder {
		if key.HostID != hostID {
			continue
		}
		s := m.sessions[key]
		if s == nil {
			continue
		}
		if workspaceID != "" && s.WorkspaceID != workspaceID {
			continue
		}
		cp := *s
		cp.HasMessages = cp.HasMessages || m.sessionHasMessagesLocked(key)
		out = append(out, cp)
	}
	return out
}

func (m *MockClient) SessionDetail(key SessionKey) (Session, []Item, []DiffFile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[key]
	if !ok {
		return Session{}, nil, nil, ErrSessionNotFound
	}
	rawItems := m.items[key]
	items := make([]Item, len(rawItems))
	for i, it := range rawItems {
		items[i] = cloneItem(it)
	}
	rawDiffs := m.diffs[key]
	diffs := make([]DiffFile, len(rawDiffs))
	copy(diffs, rawDiffs)
	cp := *s
	cp.HasMessages = cp.HasMessages || m.sessionHasMessagesLocked(key)
	return cp, items, diffs, nil
}

func (m *MockClient) RegenerateSessionTitle(_ context.Context, key SessionKey) (protocol.SessionRegenerateTitleResult, error) {
	m.mu.Lock()
	if err := m.requireConnectedHostLocked(key.HostID); err != nil {
		m.mu.Unlock()
		return protocol.SessionRegenerateTitleResult{}, err
	}
	host, _ := m.hostLocked(key.HostID)
	hasFeature := false
	for _, f := range host.Features {
		if f == protocol.FeatureSessionRegenerateTitle {
			hasFeature = true
			break
		}
	}
	if !hasFeature {
		m.mu.Unlock()
		return protocol.SessionRegenerateTitleResult{}, ErrTitleRegenerateUnsupported
	}
	s, ok := m.sessions[key]
	if !ok {
		m.mu.Unlock()
		return protocol.SessionRegenerateTitleResult{}, ErrSessionNotFound
	}
	if !m.sessionHasMessagesLocked(key) {
		m.mu.Unlock()
		return protocol.SessionRegenerateTitleResult{}, ErrEmptyConversation
	}
	var lastUser string
	for i := len(m.items[key]) - 1; i >= 0; i-- {
		it := m.items[key][i]
		if it != nil && it.Kind == ItemUserMessage && strings.TrimSpace(it.Markdown) != "" {
			lastUser = strings.TrimSpace(it.Markdown)
			break
		}
	}
	newTitle := strings.TrimSpace(s.Title)
	if lastUser != "" {
		firstLine := strings.SplitN(strings.ReplaceAll(lastUser, "\r\n", "\n"), "\n", 2)[0]
		runes := []rune(strings.TrimSpace(firstLine))
		if len(runes) > 36 {
			runes = runes[:36]
		}
		if cand := strings.TrimSpace(string(runes)); cand != "" && cand != newTitle {
			newTitle = cand
		}
	}
	if newTitle == "" || newTitle == strings.TrimSpace(s.Title) {
		newTitle = strings.TrimSpace(s.Title) + "（已整理）"
		if len([]rune(newTitle)) > 64 {
			newTitle = string([]rune(newTitle)[:64])
		}
	}
	s.Title = newTitle
	s.HasMessages = true
	cp := *s
	m.mu.Unlock()
	m.emit(Event{Kind: EventSessionUpdated, HostID: key.HostID, SessionID: key.SessionID, Session: &cp})
	return protocol.SessionRegenerateTitleResult{
		Session: protocol.Session{
			ID:          cp.ID,
			WorkspaceID: cp.WorkspaceID,
			Title:       cp.Title,
			Provider:    cp.Provider,
			Model:       cp.Model,
			HasMessages: true,
		},
		Title:   cp.Title,
		Updated: true,
		Model:   cp.Model,
	}, nil
}

func (m *MockClient) ActivateSession(SessionKey) {}

func (m *MockClient) SaveDraft(key SessionKey, draft string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.sessions[key]; ok {
		s.Draft = draft
	}
}

func (m *MockClient) ClearDraftIfMatch(key SessionKey, expected string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[key]
	if !ok || s.Draft != expected {
		return false
	}
	s.Draft = ""
	return true
}

func (m *MockClient) SessionSeq(_ SessionKey) int64 { return 0 }

func (m *MockClient) SessionHasMore(_ SessionKey) bool { return false }

func (m *MockClient) LoadEarlierItems(_ context.Context, _ SessionKey) ([]Item, bool, error) {
	return nil, false, nil
}

func (m *MockClient) ProjectFolders(context.Context, string, string) (protocol.FolderListing, error) {
	return protocol.FolderListing{}, errors.ErrUnsupported
}

func (m *MockClient) AddWorkspace(_ context.Context, hostID, name, rootPath string) (Workspace, error) {
	m.mu.Lock()
	host, ok := m.hostLocked(hostID)
	if !ok {
		m.mu.Unlock()
		return Workspace{}, ErrHostNotFound
	}
	if host.ConnState != ConnConnected {
		m.mu.Unlock()
		return Workspace{}, ErrHostOffline
	}
	clean := filepath.Clean(strings.TrimSpace(rootPath))
	if clean == "" || clean == "." {
		m.mu.Unlock()
		return Workspace{}, fmt.Errorf("invalid workspace path")
	}
	if strings.TrimSpace(name) == "" {
		name = filepath.Base(clean)
	}
	for _, existing := range m.workspaces[hostID] {
		if existing.RootPath == clean {
			m.mu.Unlock()
			return existing, nil
		}
	}
	ws := Workspace{
		ID:       fmt.Sprintf("ws-%d", m.nextID.Add(1)),
		HostID:   hostID,
		Name:     strings.TrimSpace(name),
		RootPath: clean,
	}
	m.workspaces[hostID] = append([]Workspace{ws}, m.workspaces[hostID]...)
	hCopy := host
	m.mu.Unlock()
	m.emit(Event{Kind: EventHostChanged, HostID: hostID, Host: &hCopy})
	return ws, nil
}

func (m *MockClient) RenameWorkspace(_ context.Context, hostID, workspaceID, name string) (Workspace, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return Workspace{}, errors.New("workspace name is required")
	}
	return m.updateWorkspace(hostID, workspaceID, func(w *Workspace) { w.Name = trimmed })
}

func (m *MockClient) SetWorkspaceIcon(_ context.Context, hostID, workspaceID, icon string) (Workspace, error) {
	trimmed := strings.TrimSpace(icon)
	if !protocol.ValidWorkspaceIcon(trimmed) {
		return Workspace{}, errors.New("invalid workspace icon")
	}
	return m.updateWorkspace(hostID, workspaceID, func(w *Workspace) { w.Icon = trimmed })
}

func (m *MockClient) SetWorkspacePiTrust(_ context.Context, hostID, workspaceID string, trust protocol.ProjectTrust) (Workspace, error) {
	if !trust.Valid() {
		return Workspace{}, errors.New("invalid project trust decision")
	}
	return m.updateWorkspace(hostID, workspaceID, func(w *Workspace) { w.PiTrust = trust })
}

// ProjectTrustCheck consults the configured hook for projects without a
// recorded decision; without a hook no conversation needs one.
func (m *MockClient) ProjectTrustCheck(_ context.Context, hostID string, params protocol.ProjectTrustCheckParams) (protocol.ProjectTrustStatus, error) {
	m.mu.Lock()
	hook := m.opts.ProjectTrustCheck
	decided := false
	for _, w := range m.workspaces[hostID] {
		if w.ID == params.WorkspaceID && w.PiTrust != protocol.ProjectTrustUndecided {
			decided = true
		}
	}
	m.mu.Unlock()
	if hook == nil || decided {
		return protocol.ProjectTrustStatus{}, nil
	}
	return hook(hostID, params), nil
}

func (m *MockClient) updateWorkspace(hostID, workspaceID string, apply func(*Workspace)) (Workspace, error) {
	m.mu.Lock()
	host, ok := m.hostLocked(hostID)
	if !ok {
		m.mu.Unlock()
		return Workspace{}, ErrHostNotFound
	}
	if host.ConnState != ConnConnected {
		m.mu.Unlock()
		return Workspace{}, ErrHostOffline
	}
	list := m.workspaces[hostID]
	for i := range list {
		if list[i].ID == workspaceID {
			apply(&list[i])
			updated := list[i]
			m.workspaces[hostID] = list
			hCopy := host
			m.mu.Unlock()
			m.emit(Event{Kind: EventHostChanged, HostID: hostID, Host: &hCopy})
			return updated, nil
		}
	}
	m.mu.Unlock()
	return Workspace{}, ErrSessionNotFound
}

func (m *MockClient) RemoveWorkspace(_ context.Context, hostID, workspaceID string) error {
	m.mu.Lock()
	host, ok := m.hostLocked(hostID)
	if !ok {
		m.mu.Unlock()
		return ErrHostNotFound
	}
	if host.ConnState != ConnConnected {
		m.mu.Unlock()
		return ErrHostOffline
	}
	list := m.workspaces[hostID]
	next := make([]Workspace, 0, len(list))
	removed := false
	for _, ws := range list {
		if ws.ID == workspaceID {
			removed = true
			continue
		}
		next = append(next, ws)
	}
	if !removed {
		m.mu.Unlock()
		return ErrSessionNotFound
	}
	m.workspaces[hostID] = next
	hCopy := host
	m.mu.Unlock()
	m.emit(Event{Kind: EventHostChanged, HostID: hostID, Host: &hCopy})
	return nil
}

// branchLocked is the branch of a project's root, the checkout a new session gets.
func (m *MockClient) branchLocked(hostID, workspaceID string) string {
	for _, ws := range m.workspaces[hostID] {
		if ws.ID == workspaceID {
			return ws.Branch
		}
	}
	return ""
}

func (m *MockClient) CreateSession(_ context.Context, hostID, workspaceID string, provider Provider, model string) (Session, error) {
	m.mu.Lock()
	host, ok := m.hostLocked(hostID)
	if !ok {
		m.mu.Unlock()
		return Session{}, ErrHostNotFound
	}
	if host.ConnState != ConnConnected {
		m.mu.Unlock()
		return Session{}, ErrHostOffline
	}
	if provider == "" {
		provider = pickDefaultProvider(host.Providers)
	}
	if model == "" {
		model = host.Capability(provider).ModelCatalog.DefaultID()
	}
	id := fmt.Sprintf("sess-%d", m.nextID.Add(1))
	now := time.Now()
	s := &Session{
		ID:             id,
		HostID:         hostID,
		WorkspaceID:    workspaceID,
		Branch:         m.branchLocked(hostID, workspaceID),
		Title:          "新会话 / New session",
		Provider:       provider,
		Model:          model,
		PermissionMode: PermAsk,
		State:          SessionIdle,
		ElapsedLabel:   "刚刚",
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	key := s.Key()
	m.sessions[key] = s
	m.sessionOrder = append([]SessionKey{key}, m.sessionOrder...)
	m.items[key] = nil
	copySess := *s
	m.mu.Unlock()

	m.emit(Event{
		Kind:      EventSessionUpdated,
		HostID:    hostID,
		SessionID: id,
		Session:   &copySess,
	})
	return copySess, nil
}

// UpdateSession applies the composer selections an existing session keeps without a turn,
// then announces the session the way the Engine's session.updated event does.
func (m *MockClient) UpdateSession(_ context.Context, key SessionKey, params protocol.SessionUpdateParams) error {
	m.mu.Lock()
	host, ok := m.hostLocked(key.HostID)
	if !ok {
		m.mu.Unlock()
		return ErrHostNotFound
	}
	if host.ConnState != ConnConnected {
		m.mu.Unlock()
		return ErrHostOffline
	}
	s, ok := m.sessions[key]
	if !ok {
		m.mu.Unlock()
		return ErrSessionNotFound
	}
	if params.Model != nil {
		s.Model = *params.Model
	}
	if params.PermissionMode != nil {
		s.PermissionMode = *params.PermissionMode
	}
	if params.ReasoningEffort != nil {
		s.ReasoningEffort = *params.ReasoningEffort
	}
	copySess := *s
	m.mu.Unlock()

	m.emit(Event{Kind: EventSessionUpdated, HostID: key.HostID, SessionID: key.SessionID, Session: &copySess})
	return nil
}

func (m *MockClient) DeleteSession(ctx context.Context, key SessionKey) error {
	_, err := m.DeleteSessionTree(ctx, key, "", protocol.WorktreeBySettings)
	return err
}

// DeleteSessionTree mirrors the Engine: a tree with a turn in flight is refused. The
// mock has no worktrees, so the choice is echoed back as its outcome.
func (m *MockClient) DeleteSessionTree(_ context.Context, key SessionKey, worktreePath string, worktree protocol.WorktreeDisposition) (protocol.SessionDeleteResult, error) {
	m.mu.Lock()
	host, ok := m.hostLocked(key.HostID)
	if !ok {
		m.mu.Unlock()
		return protocol.SessionDeleteResult{}, ErrHostNotFound
	}
	if host.ConnState != ConnConnected {
		m.mu.Unlock()
		return protocol.SessionDeleteResult{}, ErrHostOffline
	}
	s, ok := m.sessions[key]
	if !ok {
		m.mu.Unlock()
		return protocol.SessionDeleteResult{}, ErrSessionNotFound
	}
	if s.State == SessionRunning || s.State == SessionWaitingApproval || s.State == SessionWaitingSubagents {
		m.mu.Unlock()
		return protocol.SessionDeleteResult{}, ErrSessionBusy
	}
	removed := map[SessionKey]struct{}{key: {}}
	for k, cs := range m.sessions {
		if k.HostID == key.HostID && cs.ParentSessionID == key.SessionID {
			if cs.State == SessionRunning || cs.State == SessionWaitingApproval {
				m.mu.Unlock()
				return protocol.SessionDeleteResult{}, ErrSessionBusy
			}
			removed[k] = struct{}{}
		}
	}
	for k := range removed {
		delete(m.sessions, k)
		delete(m.items, k)
		delete(m.diffs, k)
	}
	filtered := m.sessionOrder[:0]
	for _, k := range m.sessionOrder {
		if _, gone := removed[k]; !gone {
			filtered = append(filtered, k)
		}
	}
	m.sessionOrder = filtered
	hostCopy := host
	m.mu.Unlock()

	m.emit(Event{Kind: EventHostChanged, HostID: key.HostID, Host: &hostCopy})
	return protocol.SessionDeleteResult{Deleted: true, Worktree: MockWorktreeOutcome(worktreePath, worktree)}, nil
}

// MockWorktreeOutcome answers for the chosen worktree the way the Engine would
// for a Shoal-managed one whose branch is fully merged. Test clients that stand in
// for an Engine use it to answer a worktree choice the same way. It is nil when
// nothing was chosen, as with a keep for the whole tree.
func MockWorktreeOutcome(path string, worktree protocol.WorktreeDisposition) *protocol.WorktreeRemoval {
	if worktree == protocol.WorktreeBySettings || path == "" {
		return nil
	}
	outcome := protocol.WorktreeRemoval{Path: path, Branch: "shoal/" + filepath.Base(path)}
	switch worktree {
	case protocol.WorktreeKeep:
		outcome.Kept = true
	case protocol.WorktreeRemove:
		outcome.Removed, outcome.BranchDeleted = true, true
	case protocol.WorktreeRemoveKeepBranch:
		outcome.Removed = true
	}
	return &outcome
}

func (m *MockClient) SendMessage(_ context.Context, key SessionKey, content string, opts SendOptions) error {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return nil
	}

	m.mu.Lock()
	host, ok := m.hostLocked(key.HostID)
	if !ok {
		m.mu.Unlock()
		return ErrHostNotFound
	}
	if host.ConnState != ConnConnected {
		m.mu.Unlock()
		return ErrHostOffline
	}
	s, ok := m.sessions[key]
	if !ok {
		m.mu.Unlock()
		return ErrSessionNotFound
	}
	if s.State == SessionRunning || s.State == SessionWaitingApproval || m.hasPendingApprovalLocked(key) {
		m.mu.Unlock()
		return ErrSessionBusy
	}

	if opts.Provider != "" {
		if s.Provider != opts.Provider {
			s.ProviderSessionID = ""
		}
		s.Provider = opts.Provider
	}
	if s.ProviderSessionID == "" {
		s.ProviderSessionID = mockProviderSessionID(s.Provider, s.ID)
	}
	if opts.Model != "" {
		s.Model = opts.Model
	}
	if opts.PermissionMode != "" {
		s.PermissionMode = opts.PermissionMode
	}
	if opts.ReasoningEffort != "" {
		s.ReasoningEffort = opts.ReasoningEffort
	}
	if strings.HasPrefix(s.Title, "新会话") {
		runes := []rune(trimmed)
		if len(runes) > 28 {
			s.Title = string(runes[:28]) + "…"
		} else {
			s.Title = trimmed
		}
	}
	s.Rewind = nil
	delete(m.hidden, key)
	if !opts.PreserveDraft {
		s.Draft = ""
	}
	now := time.Now()
	s.HasMessages = true
	s.State = SessionRunning
	s.ElapsedLabel = "运行中"
	s.UpdatedAt = now
	s.ErrorMessage = ""

	turnID := fmt.Sprintf("turn-%d", m.nextID.Add(1))
	s.ActiveTurnID = turnID
	m.activeTurnStarted[key] = now
	userItem := &Item{
		ID:          fmt.Sprintf("item-%d", m.nextID.Add(1)),
		SessionID:   key.SessionID,
		TurnID:      turnID,
		Kind:        ItemUserMessage,
		Markdown:    trimmed,
		Attachments: protocol.AttachmentNames(opts.Attachments),
		CreatedAt:   now,
	}
	if trimmed == "演示问答" {
		return m.startMockQuestion(key, s, userItem)
	}
	toolItem := &Item{
		ID:        fmt.Sprintf("item-%d", m.nextID.Add(1)),
		SessionID: key.SessionID,
		TurnID:    turnID,
		Kind:      ItemToolCall,
		Tool: &ToolCall{
			Name:     "Inspect workspace",
			Summary:  fmt.Sprintf("Scanning symbols on %s", host.Name),
			Status:   ToolRunning,
			Duration: "0.2s",
			Command:  "rg --files internal/ui internal/client",
			Output:   "internal/client/client.go\ninternal/ui/app.go\ninternal/ui/transcript.go",
		},
		CreatedAt: now,
	}
	replyItem := &Item{
		ID:        fmt.Sprintf("item-%d", m.nextID.Add(1)),
		SessionID: key.SessionID,
		TurnID:    turnID,
		Kind:      ItemAssistantMessage,
		Markdown:  "",
		Streaming: true,
		CreatedAt: now,
	}
	var dismissed []Item
	for _, it := range m.items[key] {
		if it.Kind == ItemStatusNotice && it.Notice != nil && (it.Notice.Interrupted || it.Notice.Title == "Turn interrupted") && !it.Notice.Dismissed {
			it.Notice.Interrupted = true
			it.Notice.Dismissed = true
			dismissed = append(dismissed, cloneItem(it))
		}
	}
	m.items[key] = append(m.items[key], userItem, toolItem, replyItem)

	turnCtx, cancel := context.WithCancel(context.Background())
	m.activeCancel[key] = cancel

	sessCopy := *s
	userCopy := cloneItem(userItem)
	toolCopy := cloneItem(toolItem)
	replyCopy := cloneItem(replyItem)
	replyText := buildMockReply(host, s, trimmed)
	instant := m.opts.InstantStreaming
	interval := m.opts.StreamInterval
	m.mu.Unlock()
	if opts.OnStarted != nil {
		opts.OnStarted(key, turnID)
	}

	m.emit(Event{Kind: EventSessionUpdated, HostID: key.HostID, SessionID: key.SessionID, Session: &sessCopy})
	for i := range dismissed {
		cp := dismissed[i]
		m.emit(Event{Kind: EventItemCompleted, HostID: key.HostID, SessionID: key.SessionID, ItemID: cp.ID, Item: &cp})
	}
	m.emit(Event{Kind: EventItemAdded, HostID: key.HostID, SessionID: key.SessionID, ItemID: userCopy.ID, Item: &userCopy})
	m.emit(Event{Kind: EventItemAdded, HostID: key.HostID, SessionID: key.SessionID, ItemID: toolCopy.ID, Item: &toolCopy})
	m.emit(Event{Kind: EventItemAdded, HostID: key.HostID, SessionID: key.SessionID, ItemID: replyCopy.ID, Item: &replyCopy})

	if instant {
		m.finishStream(key, turnID, toolCopy.ID, replyCopy.ID, replyText)
		return nil
	}

	go m.runStream(turnCtx, key, turnID, toolCopy.ID, replyCopy.ID, replyText, interval)
	return nil
}

func (m *MockClient) runStream(ctx context.Context, key SessionKey, turnID, toolID, replyID, fullText string, interval time.Duration) {
	chunks := splitChunks(fullText, 18)
	toolCompleted := false

	for i, chunk := range chunks {
		select {
		case <-ctx.Done():
			m.markCancelled(key, turnID, toolID, replyID)
			return
		case <-time.After(interval):
		}

		if !toolCompleted && i >= 2 {
			toolCompleted = true
			m.completeTool(key, toolID, ToolDone, "0.6s")
		}

		m.mu.Lock()
		item := m.findItemLocked(key, replyID)
		if item == nil {
			m.mu.Unlock()
			return
		}
		item.Markdown += chunk
		copyItem := cloneItem(item)
		m.mu.Unlock()

		m.emit(Event{
			Kind:      EventItemDelta,
			HostID:    key.HostID,
			SessionID: key.SessionID,
			ItemID:    replyID,
			Delta:     chunk,
			Item:      &copyItem,
		})
	}

	if !toolCompleted {
		m.completeTool(key, toolID, ToolDone, "0.4s")
	}
	m.finishStream(key, turnID, toolID, replyID, fullText)
}

func (m *MockClient) completeTool(key SessionKey, toolID string, status ToolStatus, duration string) {
	m.mu.Lock()
	item := m.findItemLocked(key, toolID)
	if item == nil || item.Tool == nil {
		m.mu.Unlock()
		return
	}
	item.Tool.Status = status
	item.Tool.Duration = duration
	copyItem := cloneItem(item)
	m.mu.Unlock()

	m.emit(Event{
		Kind:      EventItemCompleted,
		HostID:    key.HostID,
		SessionID: key.SessionID,
		ItemID:    toolID,
		Item:      &copyItem,
	})
}

func (m *MockClient) finishStream(key SessionKey, turnID, toolID, replyID, fullText string) {
	m.mu.Lock()
	if tool := m.findItemLocked(key, toolID); tool != nil && tool.Tool != nil && tool.Tool.Status == ToolRunning {
		tool.Tool.Status = ToolDone
		tool.Tool.Duration = "0.4s"
	}
	item := m.findItemLocked(key, replyID)
	var itemCopy Item
	if item != nil {
		item.Markdown = fullText
		item.Streaming = false
		itemCopy = cloneItem(item)
	}
	doneAt := time.Now()
	startedAt := m.activeTurnStarted[key]
	if startedAt.IsZero() {
		startedAt = doneAt
	}
	delete(m.activeTurnStarted, key)
	delete(m.activeCancel, key)
	var sessCopy Session
	if s, ok := m.sessions[key]; ok {
		s.State = m.idleOrWaitingStateLocked(key)
		s.ActiveTurnID = ""
		s.TurnTimings = withTurnTiming(s.TurnTimings, protocol.Turn{
			ID:          turnID,
			State:       protocol.TurnCompleted,
			CreatedAt:   startedAt,
			CompletedAt: &doneAt,
		})
		s.ElapsedLabel = "刚刚"
		s.UpdatedAt = doneAt
		sessCopy = *s
	}
	m.mu.Unlock()

	if itemCopy.ID != "" {
		m.emit(Event{
			Kind:      EventItemCompleted,
			HostID:    key.HostID,
			SessionID: key.SessionID,
			ItemID:    replyID,
			Item:      &itemCopy,
		})
	}
	if sessCopy.ID != "" {
		m.emit(Event{
			Kind:      EventSessionUpdated,
			HostID:    key.HostID,
			SessionID: key.SessionID,
			Session:   &sessCopy,
		})
	}
}

func (m *MockClient) markCancelled(key SessionKey, turnID, toolID, replyID string) {
	m.mu.Lock()
	if tool := m.findItemLocked(key, toolID); tool != nil && tool.Tool != nil && tool.Tool.Status == ToolRunning {
		tool.Tool.Status = ToolFailed
		tool.Tool.Duration = "已取消"
	}
	var replyCopy Item
	if item := m.findItemLocked(key, replyID); item != nil {
		item.Streaming = false
		if strings.TrimSpace(item.Markdown) == "" {
			item.Markdown = "_已取消本轮输出。_"
		}
		replyCopy = cloneItem(item)
	}
	doneAt := time.Now()
	startedAt := m.activeTurnStarted[key]
	if startedAt.IsZero() {
		startedAt = doneAt
	}
	delete(m.activeTurnStarted, key)
	notice := &Item{
		ID:        fmt.Sprintf("item-%d", m.nextID.Add(1)),
		SessionID: key.SessionID,
		TurnID:    turnID,
		Kind:      ItemStatusNotice,
		Notice: &StatusNotice{
			Title:  "Turn cancelled",
			Detail: "Stopped by user before completion.",
		},
		CreatedAt: doneAt,
	}
	m.items[key] = append(m.items[key], notice)
	noticeCopy := cloneItem(notice)

	delete(m.activeCancel, key)
	var sessCopy Session
	if s, ok := m.sessions[key]; ok {
		s.State = m.idleOrWaitingStateLocked(key)
		s.ActiveTurnID = ""
		s.TurnTimings = withTurnTiming(s.TurnTimings, protocol.Turn{
			ID:          turnID,
			State:       protocol.TurnCancelled,
			CreatedAt:   startedAt,
			CompletedAt: &doneAt,
		})
		s.ElapsedLabel = "已取消"
		s.UpdatedAt = doneAt
		sessCopy = *s
	}
	m.mu.Unlock()

	if replyCopy.ID != "" {
		m.emit(Event{Kind: EventItemCompleted, HostID: key.HostID, SessionID: key.SessionID, ItemID: replyID, Item: &replyCopy})
	}
	m.emit(Event{Kind: EventItemAdded, HostID: key.HostID, SessionID: key.SessionID, ItemID: noticeCopy.ID, Item: &noticeCopy})
	if sessCopy.ID != "" {
		m.emit(Event{Kind: EventSessionUpdated, HostID: key.HostID, SessionID: key.SessionID, Session: &sessCopy})
	}
}

func (m *MockClient) CancelTurn(_ context.Context, key SessionKey) error {
	m.mu.Lock()
	for _, it := range m.items[key] {
		if it.Question != nil && it.Question.Status == "pending" {
			id := it.ID
			m.mu.Unlock()
			return m.finishQuestion(key, protocol.QuestionResponse{ID: id}, "cancelled")
		}
	}
	cancel, ok := m.activeCancel[key]
	m.mu.Unlock()
	if ok {
		cancel()
	}
	return nil
}

func (m *MockClient) DismissInterruptedNotice(_ context.Context, key SessionKey, itemID string) error {
	m.mu.Lock()
	host, ok := m.hostLocked(key.HostID)
	if !ok {
		m.mu.Unlock()
		return ErrHostNotFound
	}
	if host.ConnState != ConnConnected {
		m.mu.Unlock()
		return ErrHostOffline
	}
	if _, ok := m.sessions[key]; !ok {
		m.mu.Unlock()
		return ErrSessionNotFound
	}
	var updated []Item
	for _, it := range m.items[key] {
		if it.Kind != ItemStatusNotice || it.Notice == nil {
			continue
		}
		if itemID != "" && it.ID != itemID {
			continue
		}
		if (it.Notice.Interrupted || it.Notice.Title == "Turn interrupted") && !it.Notice.Dismissed {
			it.Notice.Interrupted = true
			it.Notice.Dismissed = true
			updated = append(updated, cloneItem(it))
		}
	}
	m.mu.Unlock()
	for i := range updated {
		cp := updated[i]
		m.emit(Event{Kind: EventItemCompleted, HostID: key.HostID, SessionID: key.SessionID, ItemID: cp.ID, Item: &cp})
	}
	return nil
}

func (m *MockClient) ResolveApproval(_ context.Context, key SessionKey, approvalID string, approve bool) error {
	return m.ResolveScoped(context.Background(), key, approvalID, approve, protocol.ApprovalAnswer{})
}
func (m *MockClient) ResolveScoped(_ context.Context, key SessionKey, approvalID string, approve bool, answer protocol.ApprovalAnswer) error {
	m.mu.Lock()
	host, ok := m.hostLocked(key.HostID)
	if !ok {
		m.mu.Unlock()
		return ErrHostNotFound
	}
	if host.ConnState != ConnConnected {
		m.mu.Unlock()
		return ErrHostOffline
	}
	s, ok := m.sessions[key]
	if !ok {
		m.mu.Unlock()
		return ErrSessionNotFound
	}

	var target *Item
	for _, it := range m.items[key] {
		if it.Kind == ItemApproval && it.Approval != nil && it.Approval.ID == approvalID && it.Approval.Decision == ApprovalPending {
			target = it
			break
		}
	}
	if target == nil {
		m.mu.Unlock()
		return ErrApprovalMissing
	}

	target.Approval.ApprovalAnswer = answer
	if answer.Note != "" {
		target.Approval.Delivery = "sent"
	}
	if approve {
		target.Approval.Decision = ApprovalApproved
	} else {
		target.Approval.Decision = ApprovalDenied
	}
	targetCopy := cloneItem(target)

	var followUp *Item
	if approve {
		followUp = &Item{
			ID:        fmt.Sprintf("item-%d", m.nextID.Add(1)),
			SessionID: key.SessionID,
			Kind:      ItemAssistantMessage,
			Markdown: fmt.Sprintf(
				"已获得批准并在 **%s** 上执行：`%s`。\n\n"+
					"测试全部通过（`internal/ui`、`internal/client` 均无回归），下一步可以整理构建产物并更新 `docs/STATUS.md`。",
				target.Approval.HostName,
				target.Approval.Command,
			),
			CreatedAt: time.Now(),
		}
	} else {
		followUp = &Item{
			ID:        fmt.Sprintf("item-%d", m.nextID.Add(1)),
			SessionID: key.SessionID,
			Kind:      ItemAssistantMessage,
			Markdown: fmt.Sprintf(
				"已按你的决定**拒绝**在 **%s** 执行 `%s`。\n\n"+
					"未改动目标工作区文件。如果需要只读检查方案，可以直接告诉我。",
				target.Approval.HostName,
				target.Approval.Command,
			),
			CreatedAt: time.Now(),
		}
	}
	m.items[key] = append(m.items[key], followUp)
	followCopy := cloneItem(followUp)

	if s.State != SessionRunning {
		s.State = m.idleOrWaitingStateLocked(key)
		if s.State == SessionIdle {
			s.ActiveTurnID = ""
		}
	}
	s.ElapsedLabel = "刚刚"
	s.UpdatedAt = time.Now()
	sessCopy := *s
	m.mu.Unlock()

	m.emit(Event{Kind: EventApprovalUpdate, HostID: key.HostID, SessionID: key.SessionID, ItemID: targetCopy.ID, Item: &targetCopy})
	m.emit(Event{Kind: EventItemAdded, HostID: key.HostID, SessionID: key.SessionID, ItemID: followCopy.ID, Item: &followCopy})
	m.emit(Event{Kind: EventSessionUpdated, HostID: key.HostID, SessionID: key.SessionID, Session: &sessCopy})
	return nil
}

func (m *MockClient) ReconnectHost(_ context.Context, hostID string) error {
	return m.SetHostConnState(hostID, ConnConnected, "")
}

func (m *MockClient) SetHostConnState(hostID string, state ConnState, errMsg string) error {
	m.mu.Lock()
	var updated *Host
	for i := range m.hosts {
		if m.hosts[i].ID == hostID {
			m.hosts[i].ConnState = state
			m.hosts[i].ErrorMessage = errMsg
			if state == ConnConnected {
				m.hosts[i].LastSyncedAt = time.Now()
			}
			cp := m.hosts[i]
			updated = &cp
			break
		}
	}
	m.mu.Unlock()
	if updated == nil {
		return ErrHostNotFound
	}
	m.emit(Event{
		Kind:   EventHostChanged,
		HostID: hostID,
		Host:   updated,
	})
	return nil
}

func (m *MockClient) RenameHost(hostID, name string) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return errors.New("host name cannot be empty")
	}
	m.mu.Lock()
	idx := -1
	for i := range m.hosts {
		if m.hosts[i].ID == hostID {
			idx = i
			break
		}
	}
	if idx < 0 {
		m.mu.Unlock()
		return ErrHostNotFound
	}
	m.hosts[idx].Name = trimmed
	hCopy := m.hosts[idx]
	m.mu.Unlock()

	m.emit(Event{
		Kind:   EventHostChanged,
		HostID: hostID,
		Host:   &hCopy,
	})
	return nil
}

func (m *MockClient) Subscribe(fn func(Event)) func() {
	m.mu.Lock()
	m.nextSub++
	id := m.nextSub
	m.subs[id] = fn
	m.mu.Unlock()
	return func() {
		m.mu.Lock()
		delete(m.subs, id)
		m.mu.Unlock()
	}
}

func (m *MockClient) emit(ev Event) {
	m.mu.Lock()
	subs := make([]func(Event), 0, len(m.subs))
	for _, fn := range m.subs {
		subs = append(subs, fn)
	}
	m.mu.Unlock()
	for _, fn := range subs {
		fn(ev)
	}
}

func (m *MockClient) hasPendingApprovalLocked(key SessionKey) bool {
	for _, it := range m.items[key] {
		if it.Question != nil && it.Question.Status == "pending" {
			return true
		}
		if it.Kind == ItemApproval && it.Approval != nil && it.Approval.Decision == ApprovalPending {
			return true
		}
	}
	return false
}

func (m *MockClient) idleOrWaitingStateLocked(key SessionKey) SessionState {
	if m.hasPendingApprovalLocked(key) {
		return SessionWaitingApproval
	}
	return SessionIdle
}

func (m *MockClient) hostLocked(hostID string) (Host, bool) {
	for _, h := range m.hosts {
		if h.ID == hostID {
			return h, true
		}
	}
	return Host{}, false
}

func (m *MockClient) findItemLocked(key SessionKey, itemID string) *Item {
	for _, it := range m.items[key] {
		if it.ID == itemID {
			return it
		}
	}
	return nil
}

func splitChunks(s string, maxRunes int) []string {
	runes := []rune(s)
	var out []string
	for len(runes) > 0 {
		n := min(len(runes), maxRunes)
		out = append(out, string(runes[:n]))
		runes = runes[n:]
	}
	return out
}

func mockProviderSessionID(provider Provider, sessionID string) string {
	switch provider {
	case ProviderCodex:
		return "thread_" + sessionID
	case ProviderClaude:
		return "claude_" + sessionID
	case ProviderPi:
		return "/tmp/pi-" + sessionID + ".jsonl"
	case ProviderACP:
		return "acp_" + sessionID
	default:
		return ""
	}
}

func buildMockReply(host Host, s *Session, prompt string) string {
	return fmt.Sprintf(
		"已在 **%s**（`%s` · `%s`）收到请求：\n\n"+
			"> %s\n\n"+
			"### 初步方案\n\n"+
			"1. 保持 UI 组件仅依赖 `client.Client`，不把任何 mock 或底层传输细节写入视图。\n"+
			"2. 按 `(hostID, sessionID)` 复合键隔离消息流与草稿，切换主机时不串数据。\n"+
			"3. 桌面使用可拖拽分栏，窄屏自动切入系统导航栈与底部 Sheet。\n\n"+
			"```go\nkey := client.SessionKey{HostID: %q, SessionID: %q}\n```\n\n"+
			"如需查看完整变更，可展开右侧 **Diff** 面板，或点击 [Shoal 设计规范](https://example.invalid/shoal-spec)（外链默认拦截不自动打开）。",
		host.Name, s.Provider, s.Model, strings.ReplaceAll(prompt, "\n", " "), host.ID, s.ID,
	)
}

func (m *MockClient) seed() {
	now := time.Now()

	codexSpec := protocol.ProviderDefaults(ProviderCodex)
	claudeSpec := protocol.ProviderDefaults(ProviderClaude)
	piSpec := protocol.ProviderDefaults(ProviderPi)

	defaultProviders := []ProviderCapability{
		{
			Provider:           ProviderCodex,
			Available:          true,
			Version:            codexSpec.RecommendedVersion,
			AuthState:          protocol.AuthAuthenticated,
			AuthLabel:          "ChatGPT",
			LoginCommand:       codexSpec.LoginCommand,
			LogoutCommand:      codexSpec.LogoutCommand,
			DeviceLoginCommand: codexSpec.DeviceLoginCommand,
			RecommendedVersion: codexSpec.RecommendedVersion,
			PermissionModes:    []PermissionMode{PermReadOnly, PermAsk, PermWorkspaceWrite, PermAuto, PermFullAccess},
			ReasoningEffort:    true,
			ModelCatalog: []ModelInfo{
				{ID: "gpt-5.4", DisplayName: "gpt-5.4", IsDefault: true, SupportedReasoningEffort: []string{"low", "medium", "high", "max"}, DefaultReasoningEffort: "high"},
				{ID: "gpt-5.4-mini", DisplayName: "gpt-5.4-mini", SupportedReasoningEffort: []string{"low", "medium", "high", "max"}, DefaultReasoningEffort: "medium"},
			},
			Detail: "codex app-server",
		},
		{
			Provider:           ProviderClaude,
			Available:          true,
			Version:            claudeSpec.RecommendedVersion,
			AuthState:          protocol.AuthAuthenticated,
			AuthLabel:          "Claude",
			LoginCommand:       claudeSpec.LoginCommand,
			LogoutCommand:      claudeSpec.LogoutCommand,
			RecommendedVersion: claudeSpec.RecommendedVersion,
			PermissionModes:    []PermissionMode{PermAsk},
			ModelCatalog:       protocol.ClaudeModels(),
			Detail:             "claude-agent-acp",
		},
		{
			Provider:           ProviderPi,
			Available:          true,
			Version:            piSpec.RecommendedVersion,
			AuthState:          protocol.AuthAuthenticated,
			LoginCommand:       piSpec.LoginCommand,
			RecommendedVersion: piSpec.RecommendedVersion,
			PermissionModes:    []PermissionMode{PermReadOnly, PermAsk, PermWorkspaceWrite, PermFullAccess},
			ReasoningEffort:    true,
			ModelCatalog: []ModelInfo{
				{ID: "magpie/nas/zhipu/glm-5.4", DisplayName: "GLM-5.4", Provider: "magpie", IsDefault: true, SupportedReasoningEffort: []string{"low", "high", "max"}, DefaultReasoningEffort: "high"},
			},
			Detail: "pi rpc",
		},
	}

	for i := range defaultProviders {
		defaultProviders[i].UserQuestions = true
	}
	localProviders := cloneProviders(defaultProviders)
	remoteProviders := cloneProviders(defaultProviders)
	if m.opts.IncludeAuthFixtures {
		localProviders[0].Version = "v0.174.0"
		localProviders[0].UpdateAvailable = true
		localProviders[0].AuthState = protocol.AuthAuthenticated
		localProviders[0].AuthLabel = "ChatGPT"

		localProviders[1].AuthState = protocol.AuthUnauthenticated
		localProviders[1].AuthLabel = ""

		localProviders[2].AuthState = protocol.AuthUnconfigured
		localProviders[2].AuthLabel = ""
		localProviders[2].ModelCatalog = nil

		remoteProviders[0].AuthState = protocol.AuthUnauthenticated
		remoteProviders[0].AuthLabel = ""
		remoteProviders[1].AuthState = protocol.AuthAuthenticated
		remoteProviders[1].AuthLabel = "Claude"
		remoteProviders[2].AuthState = protocol.AuthUnconfigured
		remoteProviders[2].AuthLabel = ""
		remoteProviders[2].ModelCatalog = nil
	}
	m.hosts = []Host{
		{
			ID:            "local-mac",
			Name:          "macOS",
			Kind:          HostLocal,
			Address:       "unix://~/Library/Application Support/Shoal/shoald.sock",
			OS:            "darwin/arm64",
			ConnState:     ConnConnected,
			EngineVersion: "0.1.0-phase1",
			Features:      []string{protocol.FeatureRewind, protocol.FeatureUserQuestions, protocol.FeatureApprovalOptions, protocol.FeatureSessionDeleteWorktree, protocol.FeatureSessionRegenerateTitle, protocol.FeatureWorktreeSetup, protocol.FeatureRepositoryWrite, protocol.FeatureRepositoryPR, protocol.FeatureRepositoryStash, protocol.FeatureRepositoryCommitDraft, protocol.FeatureCompaction, protocol.FeatureModelRetry, protocol.FeatureGitEvents, protocol.FeatureUsageBreakdown, protocol.FeatureProviderAuth, protocol.FeatureComposerGitHubComplete},
			LatencyMS:     1,
			LastSyncedAt:  now,
			Providers:     localProviders,
		},
		{
			ID:            "nas-linux",
			Name:          "homelab-nas",
			Kind:          HostRemote,
			Address:       "wss://100.64.0.18:7420",
			OS:            "linux/arm64",
			ConnState:     ConnConnected,
			EngineVersion: "0.1.0-phase1",
			Features:      []string{protocol.FeatureRewind, protocol.FeatureUserQuestions, protocol.FeatureApprovalOptions, protocol.FeatureSessionDeleteWorktree, protocol.FeatureSessionRegenerateTitle, protocol.FeatureWorktreeSetup, protocol.FeatureRepositoryWrite, protocol.FeatureRepositoryPR, protocol.FeatureRepositoryStash, protocol.FeatureRepositoryCommitDraft, protocol.FeatureCompaction, protocol.FeatureModelRetry, protocol.FeatureGitEvents, protocol.FeatureUsageBreakdown, protocol.FeatureProviderAuth, protocol.FeatureComposerGitHubComplete},
			LatencyMS:     24,
			LastSyncedAt:  now.Add(-12 * time.Second),
			Providers:     remoteProviders,
		},
	}

	m.workspaces["local-mac"] = []Workspace{
		{
			ID:            "ws-shoal",
			HostID:        "local-mac",
			Name:          "Shoal",
			RootPath:      "/Users/dev/workspace/Shoal",
			Branch:        "main",
			DirtyCount:    2,
			WorktreeCount: 2,
		},
		{
			ID:            "ws-infra",
			HostID:        "local-mac",
			Name:          "infra-tools",
			RootPath:      "/Users/dev/workspace/infra-tools",
			Branch:        "feat/wss-pinning",
			DirtyCount:    0,
			WorktreeCount: 1,
		},
	}
	m.workspaces["nas-linux"] = []Workspace{
		{
			ID:            "ws-edge",
			HostID:        "nas-linux",
			Name:          "edge-gateway",
			RootPath:      "/srv/repos/edge-gateway",
			Branch:        "release/2.4",
			DirtyCount:    1,
			WorktreeCount: 1,
		},
	}

	m.worktreeSettings[mockWorkspaceSettingsKey("local-mac", "ws-shoal")] = protocol.WorkspaceWorktreeSettingsResult{
		WorkspaceID:        "ws-shoal",
		IncludeFilePresent: true,
		IncludePatterns:    []string{".env.local", ".npmrc"},
		Settings: protocol.WorkspaceWorktreeSettings{
			DefaultWorkspace: protocol.WorktreeDefaultGlobal,
			BranchTemplate:   "{type}/{slug}/{issue}",
			CopyFiles:        []string{".env.local", ".env.test", "config/local.json"},
			SetupCommands:    []string{"npm ci", "npx prisma generate"},
			WaitForSetup:     true,
		},
	}

	addSess := func(s *Session, items []*Item, diffs []DiffFile) {
		key := s.Key()
		m.sessions[key] = s
		m.sessionOrder = append(m.sessionOrder, key)
		m.items[key] = items
		m.diffs[key] = diffs
	}

	// 1. Primary local session: Markdown + collapsible tool cards + pending approval + Diffs.
	addSess(
		&Session{
			ID:                "sess-shoal-ui",
			HostID:            "local-mac",
			WorkspaceID:       "ws-shoal",
			Branch:            "main",
			Title:             "原生界面主题与自适应布局",
			Provider:          ProviderClaude,
			ProviderSessionID: "claude-sess-shoal-ui",
			Model:             "claude-sonnet-4.6",
			PermissionMode:    PermAsk,
			State:             SessionWaitingApproval,
			ActiveTurnID:      "t-1",
			ElapsedLabel:      "2m",
			CreatedAt:         now.Add(-2 * time.Minute),
			UpdatedAt:         now.Add(-2 * time.Minute),
			Draft:             "",
		},
		[]*Item{
			{
				ID:        "it-101",
				SessionID: "sess-shoal-ui",
				TurnID:    "t-1",
				Kind:      ItemUserMessage,
				Markdown:  "按 Phase 1 规范搭一套 Shoal 原生界面原型：支持浅深主题、桌面三栏、手机原生导航，以及可折叠工具卡和审批确认。",
				CreatedAt: now.Add(-4 * time.Minute),
			},
			{
				ID:        "it-102",
				SessionID: "sess-shoal-ui",
				TurnID:    "t-1",
				Kind:      ItemToolCall,
				Tool: &ToolCall{
					Name:     "Read",
					Summary:  "docs/05-ui-ux.md · 84 lines",
					Status:   ToolDone,
					Duration: "0.14s",
					FilePath: "docs/05-ui-ux.md",
					Output:   "桌面三栏可折叠、窄屏列表到详情导航、语义 Token、审批不单靠颜色区分。",
				},
				CreatedAt: now.Add(-3*time.Minute - 50*time.Second),
			},
			{
				ID:        "it-103",
				SessionID: "sess-shoal-ui",
				TurnID:    "t-1",
				Kind:      ItemToolCall,
				Tool: &ToolCall{
					Name:     "Edit",
					Summary:  "internal/ui/theme.go (+42 -6)",
					Status:   ToolDone,
					Duration: "0.31s",
					FilePath: "internal/ui/theme.go",
					Output:   "Updated light/dark palette tokens and semantic status colors.",
				},
				CreatedAt: now.Add(-3*time.Minute - 10*time.Second),
			},
			{
				ID:        "it-104",
				SessionID: "sess-shoal-ui",
				TurnID:    "t-1",
				Kind:      ItemAssistantMessage,
				Markdown: "已完成共享主题 Token 与响应式壳层设计，核心决策如下：\n\n" +
					"| 视口宽度 | 布局模式 | 工作区检查器 |\n" +
					"|---|---|---|\n" +
					"| `>= 960 DIP` | 桌面三栏（可拖拽 `ui.Split`） | 右侧常驻 / 可折叠 |\n" +
					"| `640–959 DIP` | 平板双栏 | 底部 Sheet 抽屉 |\n" +
					"| `< 640 DIP` | 手机 `ui.Router` 原生导航栈 | 底部 Sheet 抽屉 |\n\n" +
					"接下来需要在本机工作区运行跨平台校验脚本，确认 macOS、Windows 与 iOS 16 构建通过。请先确认下方命令权限：",
				CreatedAt: now.Add(-2*time.Minute - 20*time.Second),
			},
			{
				ID:        "it-105",
				SessionID: "sess-shoal-ui",
				TurnID:    "t-1",
				Kind:      ItemApproval,
				Approval: &Approval{
					ID:            "apr-901",
					SessionID:     "sess-shoal-ui",
					HostID:        "local-mac",
					HostName:      "macOS",
					WorkspaceName: "Shoal",
					WorkspacePath: "/Users/dev/workspace/Shoal",
					ToolName:      "Edit", Command: "internal/ui/theme.go",
					Reason: "调整浅色和深色主题的审批配色。",
					Risk:   RiskRisky, ApprovalOptions: protocol.ApprovalOptions{Agent: "Claude Code", Session: true, CanNote: true},
					Decision: ApprovalPending,
				},
				CreatedAt: now.Add(-2 * time.Minute),
			},
		},
		[]DiffFile{
			{
				Path:      "internal/ui/theme.go",
				Status:    "M",
				Additions: 11,
				Deletions: 3,
				OldText:   "package ui\n\nfunc defaultAccent(dark bool) string {\n\tif dark {\n\t\treturn \"#3b82f6\"\n\t}\n\treturn \"#2563eb\"\n}\n",
				NewText:   "package ui\n\n// Shoal uses a calm maritime-indigo accent tuned for both light paper and dark surfaces.\nfunc defaultAccent(dark bool) string {\n\tif dark {\n\t\treturn \"#6898f5\"\n\t}\n\treturn \"#2c5cc5\"\n}\n\nfunc statusApprovalColor(dark bool) string {\n\tif dark {\n\t\treturn \"#f5b942\"\n\t}\n\treturn \"#b4690e\"\n}\n",
			},
			{
				Path:      "internal/client/types.go",
				Status:    "A",
				Additions: 14,
				Deletions: 0,
				OldText:   "",
				NewText:   "package client\n\n// SessionKey isolates multi-host sessions so events never bleed across Engines.\ntype SessionKey struct {\n\tHostID    string\n\tSessionID string\n}\n\ntype ConnState string\n\nconst (\n\tConnConnected    ConnState = \"connected\"\n\tConnReconnecting ConnState = \"reconnecting\"\n\tConnOffline      ConnState = \"offline\"\n)\n",
			},
		},
	)

	// 2. Codex interactive streaming session.
	exitZero := 0
	exitOne := 1
	var longCmdOut strings.Builder
	for i := 1; i <= 59; i++ {
		fmt.Fprintf(&longCmdOut, "=== PASS  TestTranscriptCase%02d (0.%02ds)\n", i, (i%9)+1)
	}
	longCmdOut.WriteString("ok  \tgithub.com/XGrin/Shoal/internal/ui\t1.42s\n")
	addSess(
		&Session{
			ID:                "sess-codex-stream",
			HostID:            "local-mac",
			WorkspaceID:       "ws-shoal",
			Branch:            "main",
			Title:             "Codex 流式输出与取消验证",
			Provider:          ProviderCodex,
			ProviderSessionID: "thread_codex_stream",
			Model:             "gpt-5.4",
			PermissionMode:    PermWorkspaceWrite,
			State:             SessionIdle,
			Usage: protocol.ContextUsage{
				Tokens: protocol.Int64Ptr(128450),
				Window: 200000,
				LastCall: &protocol.TokenBreakdown{
					Input:      protocol.Int64Ptr(12400),
					CacheRead:  protocol.Int64Ptr(108200),
					CacheWrite: protocol.Int64Ptr(5120),
					Output:     protocol.Int64Ptr(2180),
					Reasoning:  protocol.Int64Ptr(550),
					Total:      protocol.Int64Ptr(128450),
				},
				CacheTokens:    protocol.Int64Ptr(113320),
				CacheTouchedAt: func() *time.Time { t := now.Add(-14 * time.Minute); return &t }(),
				Definitions: &protocol.DefinitionsEstimate{
					EstimatedTokens: 8400,
					SkillCount:      4,
					MCPServerCount:  3,
				},
			},
			TurnTimings: map[string]TurnTiming{
				"t-2": {
					State:       protocol.TurnCompleted,
					CreatedAt:   now.Add(-16*time.Minute - 13*time.Second),
					CompletedAt: now.Add(-14 * time.Minute),
				},
			},
			TurnUsages: map[string]protocol.TurnUsage{
				"t-2": {
					Calls: 4,
					Tokens: protocol.TokenBreakdown{
						Input:      protocol.Int64Ptr(1420),
						CacheRead:  protocol.Int64Ptr(8960),
						CacheWrite: protocol.Int64Ptr(540),
						Output:     protocol.Int64Ptr(1100),
						Reasoning:  protocol.Int64Ptr(320),
						Total:      protocol.Int64Ptr(12340),
					},
					Models: []protocol.ModelUsage{
						{
							Model: "gpt-5.4",
							Role:  "primary",
							Calls: 3,
							Tokens: protocol.TokenBreakdown{
								Input:      protocol.Int64Ptr(1020),
								CacheRead:  protocol.Int64Ptr(7600),
								CacheWrite: protocol.Int64Ptr(400),
								Output:     protocol.Int64Ptr(780),
								Total:      protocol.Int64Ptr(9800),
							},
						},
						{
							Model: "gpt-5.4-mini",
							Role:  "subagent",
							Calls: 1,
							Tokens: protocol.TokenBreakdown{
								Input:      protocol.Int64Ptr(400),
								CacheRead:  protocol.Int64Ptr(1360),
								CacheWrite: protocol.Int64Ptr(140),
								Output:     protocol.Int64Ptr(320),
								Reasoning:  protocol.Int64Ptr(320),
								Total:      protocol.Int64Ptr(2540),
							},
						},
					},
				},
			},
			ElapsedLabel: "14m",
			CreatedAt:    now.Add(-14 * time.Minute),
			UpdatedAt:    now.Add(-14 * time.Minute),
			Draft:        "帮我检查列表虚拟化与中文输入法组合提交",
		},
		[]*Item{
			{
				ID:        "it-201",
				SessionID: "sess-codex-stream",
				TurnID:    "t-2",
				Kind:      ItemUserMessage,
				Markdown:  "总结一下 `ui.List` 在流式回复时的自动跟随规则。",
				CreatedAt: now.Add(-15 * time.Minute),
			},
			{
				ID:        "it-201a",
				SessionID: "sess-codex-stream",
				TurnID:    "t-2",
				Kind:      ItemToolCall,
				Tool: &ToolCall{
					Name:     "Bash",
					Summary:  "go test -v ./internal/ui",
					Status:   ToolDone,
					Duration: "1.42s",
					Command:  "go test -v ./internal/ui",
					Output:   longCmdOut.String(),
					ExitCode: &exitZero,
				},
				CreatedAt: now.Add(-14*time.Minute - 40*time.Second),
			},
			{
				ID:        "it-201b",
				SessionID: "sess-codex-stream",
				TurnID:    "t-2",
				Kind:      ItemToolCall,
				Tool: &ToolCall{
					Name:     "Bash",
					Summary:  "gofmt -l internal/ui",
					Status:   ToolDone,
					Duration: "0.04s",
					Command:  "gofmt -l internal/ui",
					Output:   "",
					ExitCode: &exitZero,
				},
				CreatedAt: now.Add(-14*time.Minute - 25*time.Second),
			},
			{
				ID:        "it-201c",
				SessionID: "sess-codex-stream",
				TurnID:    "t-2",
				Kind:      ItemToolCall,
				Tool: &ToolCall{
					Name:     "Bash",
					Summary:  "go test ./internal/ui -run TestTranscriptFollow",
					Status:   ToolFailed,
					Command:  "go test ./internal/ui -run TestTranscriptFollow",
					Output:   "--- FAIL: TestTranscriptFollow (0.01s)\n    transcript_test.go:42: expected FollowEnd to hold bottom\nFAIL\n",
					ExitCode: &exitOne,
				},
				CreatedAt: now.Add(-14*time.Minute - 10*time.Second),
			},
			{
				ID:        "it-202",
				SessionID: "sess-codex-stream",
				TurnID:    "t-2",
				Kind:      ItemAssistantMessage,
				Markdown: "在 MyGo `v1.0.0-beta.10` 中，可以直接组合 `FollowEnd()` 与 `AtEnd()`：\n\n" +
					"- 用户停留在列表底部时，新增消息或最后一条 Markdown 增高会自动平顺跟随。\n" +
					"- 用户向上手动滚离底部后，停止抢夺滚动位置，同时在右下角浮出**回到底部**按钮。\n" +
					"- 发送新消息或点击按钮时调用 `ScrollToEnd()` 重新锁定底部。\n\n" +
					"你可以直接发送下方预填草稿，观察实时流式 Markdown 和可随时中止的工具调用。",
				CreatedAt: now.Add(-14 * time.Minute),
			},
		},
		[]DiffFile{
			{
				Path:      "internal/ui/transcript.go",
				Status:    "M",
				Additions: 6,
				Deletions: 2,
				OldText:   "list := ui.List(items, keyFn, rowFn)\n",
				NewText:   "list := ui.List(items, keyFn, rowFn).\n\tFollowEnd().\n\tOverscan(4)\n",
			},
		},
	)

	// 3. 1,000-item long session in infra-tools workspace to verify virtualization.
	longItems := make([]*Item, 0, 1000)
	for i := 1; i <= 1000; i++ {
		if i%2 == 1 {
			longItems = append(longItems, &Item{
				ID:        fmt.Sprintf("long-%04d", i),
				SessionID: "sess-long-history",
				TurnID:    fmt.Sprintf("lt-%d", i),
				Kind:      ItemUserMessage,
				Markdown:  fmt.Sprintf("第 %d 条压力测试消息：核对长会话虚拟化与内存占用。", i),
				CreatedAt: now.Add(-time.Duration(1001-i) * time.Second),
			})
		} else {
			longItems = append(longItems, &Item{
				ID:        fmt.Sprintf("long-%04d", i),
				SessionID: "sess-long-history",
				TurnID:    fmt.Sprintf("lt-%d", i-1),
				Kind:      ItemAssistantMessage,
				Markdown:  fmt.Sprintf("已确认第 **%d** 条历史记录渲染正常，仅视口内节点参与布局与绘制。", i),
				CreatedAt: now.Add(-time.Duration(1001-i) * time.Second),
			})
		}
	}
	addSess(
		&Session{
			ID:                "sess-long-history",
			HostID:            "local-mac",
			WorkspaceID:       "ws-infra",
			Branch:            "feat/ui",
			Title:             "1000 条长会话虚拟化样本",
			Provider:          ProviderClaude,
			ProviderSessionID: "claude-sess-long-history",
			Model:             "claude-sonnet-4.6",
			PermissionMode:    PermReadOnly,
			State:             SessionIdle,
			TurnTimings: map[string]TurnTiming{
				"lt-999": {
					State:       protocol.TurnCompleted,
					CreatedAt:   now.Add(-46 * time.Second),
					CompletedAt: now.Add(-1 * time.Second),
				},
			},
			ElapsedLabel: "1h",
			CreatedAt:    now.Add(-1 * time.Hour),
			UpdatedAt:    now.Add(-1 * time.Hour),
		},
		longItems,
		nil,
	)

	// 4. Remote Linux Engine session (isolated under nas-linux).
	addSess(
		&Session{
			ID:                "sess-remote-edge",
			HostID:            "nas-linux",
			WorkspaceID:       "ws-edge",
			Branch:            "release/2.4",
			Title:             "WSS 证书轮换与断线补齐",
			Provider:          ProviderCodex,
			ProviderSessionID: "thread_remote_edge",
			Model:             "gpt-5.4",
			PermissionMode:    PermAsk,
			State:             SessionIdle,
			TurnTimings: map[string]TurnTiming{
				"t-4": {
					State:       protocol.TurnCompleted,
					CreatedAt:   now.Add(-8 * time.Minute),
					CompletedAt: now.Add(-6 * time.Minute),
				},
			},
			ElapsedLabel: "6m",
			CreatedAt:    now.Add(-6 * time.Minute),
			UpdatedAt:    now.Add(-6 * time.Minute),
			Draft:        "检查 systemd 服务重启后的事件游标恢复",
		},
		[]*Item{
			{
				ID:        "it-401",
				SessionID: "sess-remote-edge",
				TurnID:    "t-4",
				Kind:      ItemUserMessage,
				Markdown:  "确认 `homelab-nas` 上的 Headless Engine 在客户端断网后是否继续完成当前任务。",
				CreatedAt: now.Add(-8 * time.Minute),
			},
			{
				ID:        "it-402",
				SessionID: "sess-remote-edge",
				TurnID:    "t-4",
				Kind:      ItemToolCall,
				Tool: &ToolCall{
					Name:     "Shell",
					Summary:  "systemctl status shoald --no-pager",
					Status:   ToolDone,
					Duration: "0.09s",
					Command:  "systemctl status shoald --no-pager",
					Output:   "● shoald.service - Shoal Headless Engine\n   Active: active (running) · linux/arm64",
				},
				CreatedAt: now.Add(-7 * time.Minute),
			},
			{
				ID:        "it-403",
				SessionID: "sess-remote-edge",
				TurnID:    "t-4",
				Kind:      ItemAssistantMessage,
				Markdown: "已核对远程主机 **homelab-nas**（`linux/arm64`）：\n\n" +
					"- 任务生命周期归属 Engine，不随移动端前后台切换中止。\n" +
					"- 断网时客户端保留草稿、显示缓存提示并禁用写入类操作。\n" +
					"- 可在右上角设置或右侧面板点击**模拟断网 / 重连**验证 UI 状态反馈。",
				CreatedAt: now.Add(-6 * time.Minute),
			},
		},
		[]DiffFile{
			{
				Path:      "deploy/shoald.service",
				Status:    "M",
				Additions: 4,
				Deletions: 1,
				OldText:   "[Service]\nExecStart=/usr/local/bin/shoald\n",
				NewText:   "[Service]\nExecStart=/usr/local/bin/shoald --listen 100.64.0.18:7420\nRestart=on-failure\nRestartSec=3\n",
			},
		},
	)

	if m.opts.IncludeResumeFixtures {
		if s := m.sessions[SessionKey{HostID: "nas-linux", SessionID: "sess-remote-edge"}]; s != nil {
			s.ProviderSessionID = ""
		}
		addSess(
			&Session{
				ID:                "sess-acp-generic",
				HostID:            "local-mac",
				WorkspaceID:       "ws-shoal",
				Branch:            "main",
				Title:             "通用 ACP 会话",
				Provider:          ProviderACP,
				ProviderSessionID: "acp-99",
				PermissionMode:    PermAsk,
				State:             SessionIdle,
				ElapsedLabel:      "10m",
				CreatedAt:         now.Add(-10 * time.Minute),
				UpdatedAt:         now.Add(-10 * time.Minute),
			},
			nil,
			nil,
		)
	}

	if m.opts.IncludeWorktreeSetupFixtures {
		exitOne := 1
		failFinished := now.Add(-4 * time.Second)
		addSess(
			&Session{
				ID:                "sess-wt-setup-running",
				HostID:            "local-mac",
				WorkspaceID:       "ws-shoal",
				CWD:               "/Users/dev/.shoal/worktrees/wt-auth-timeout",
				Branch:            "feat/auth-timeout",
				Title:             "修复登录测试环境",
				Provider:          ProviderClaude,
				ProviderSessionID: "claude-wt-setup-running",
				Model:             "claude-sonnet-4.6",
				PermissionMode:    PermAuto,
				State:             SessionRunning,
				ActiveTurnID:      "t-wt-run",
				ElapsedLabel:      "刚刚",
				CreatedAt:         now.Add(-12 * time.Second),
				UpdatedAt:         now,
				WorktreeSetup: &protocol.WorktreeSetup{
					SessionID:    "sess-wt-setup-running",
					Revision:     4,
					Status:       protocol.WorktreeSetupRunning,
					Branch:       "feat/auth-timeout",
					BaseRef:      "main",
					WaitForSetup: true,
					StartedAt:    now.Add(-12 * time.Second),
					Steps: []protocol.WorktreeSetupStep{
						{Kind: protocol.WorktreeStepCreate, Status: protocol.WorktreeStepDone, Detail: "main"},
						{Kind: protocol.WorktreeStepCopy, Status: protocol.WorktreeStepDone, HasIncludeFile: true, CopiedFiles: []string{".env.local", ".npmrc"}},
						{Kind: protocol.WorktreeStepCommand, Status: protocol.WorktreeStepRunning, Command: "npm ci"},
					},
					Output: "$ npm ci\nadded 412 packages, and audited 413 packages in 11s\nrunning postinstall scripts...\n",
				},
			},
			[]*Item{
				{
					ID:        "it-wt-run-1",
					SessionID: "sess-wt-setup-running",
					TurnID:    "t-wt-run",
					Kind:      ItemUserMessage,
					Markdown:  "帮我跑一下 auth 模块的集成测试，看看 token 刷新为什么超时。",
					CreatedAt: now.Add(-12 * time.Second),
				},
			},
			nil,
		)
		addSess(
			&Session{
				ID:                "sess-wt-setup-failed",
				HostID:            "local-mac",
				WorkspaceID:       "ws-shoal",
				CWD:               "/Users/dev/.shoal/worktrees/wt-deps-fail",
				Branch:            "feat/auth-timeout",
				Title:             "工作树初始化失败排查",
				Provider:          ProviderClaude,
				ProviderSessionID: "claude-wt-setup-failed",
				Model:             "claude-sonnet-4.6",
				PermissionMode:    PermAuto,
				State:             SessionRunning,
				ActiveTurnID:      "t-wt-fail",
				ElapsedLabel:      "1m",
				CreatedAt:         now.Add(-1 * time.Minute),
				UpdatedAt:         now.Add(-4 * time.Second),
				WorktreeSetup: &protocol.WorktreeSetup{
					SessionID:    "sess-wt-setup-failed",
					Revision:     5,
					Status:       protocol.WorktreeSetupFailed,
					Branch:       "feat/auth-timeout",
					BaseRef:      "main",
					WaitForSetup: true,
					StartedAt:    now.Add(-18 * time.Second),
					FinishedAt:   &failFinished,
					ExitCode:     &exitOne,
					Error:        "exit status 1",
					Steps: []protocol.WorktreeSetupStep{
						{Kind: protocol.WorktreeStepCreate, Status: protocol.WorktreeStepDone, Detail: "main"},
						{Kind: protocol.WorktreeStepCopy, Status: protocol.WorktreeStepDone, HasIncludeFile: true, CopiedFiles: []string{".env.local", ".npmrc"}},
						{Kind: protocol.WorktreeStepCommand, Status: protocol.WorktreeStepFailed, Command: "npm ci", ExitCode: &exitOne},
					},
					Output: "$ npm ci\nnpm ERR! code ERESOLVE\nnpm ERR! Could not resolve dependency:\npeer react@\"^18.0.0\" from @acme/ui@2.1.0\n",
				},
			},
			[]*Item{
				{
					ID:        "it-wt-fail-1",
					SessionID: "sess-wt-setup-failed",
					TurnID:    "t-wt-fail",
					Kind:      ItemUserMessage,
					Markdown:  "帮我跑一下 auth 模块的集成测试，看看 token 刷新为什么超时。",
					CreatedAt: now.Add(-18 * time.Second),
				},
			},
			nil,
		)
	}

	if m.opts.IncludeMilestoneFixtures {
		before1 := int64(118000)
		after1 := int64(24000)
		before2 := int64(94000)
		after2 := int64(19000)
		pushTwo := 2
		addSess(
			&Session{
				ID:                "sess-milestone-retry",
				HostID:            "local-mac",
				WorkspaceID:       "ws-shoal",
				Branch:            "feat/fix-login",
				Title:             "修复登录鉴权竞态",
				Provider:          ProviderClaude,
				ProviderSessionID: "claude-milestone-retry",
				Model:             "claude-sonnet-4.6",
				PermissionMode:    PermAuto,
				State:             SessionRunning,
				ActiveTurnID:      "t-ms-retry",
				Usage: protocol.ContextUsage{
					Tokens: protocol.Int64Ptr(128450),
					Window: 200000,
					LastCall: &protocol.TokenBreakdown{
						Input:      protocol.Int64Ptr(12400),
						CacheRead:  protocol.Int64Ptr(108200),
						CacheWrite: protocol.Int64Ptr(5120),
						Output:     protocol.Int64Ptr(2180),
						Reasoning:  protocol.Int64Ptr(550),
						Total:      protocol.Int64Ptr(128450),
					},
					CacheTokens:    protocol.Int64Ptr(113320),
					CacheTouchedAt: func() *time.Time { t := now.Add(-25 * time.Second); return &t }(),
					Definitions: &protocol.DefinitionsEstimate{
						EstimatedTokens: 8400,
						SkillCount:      4,
						MCPServerCount:  3,
					},
				},
				TurnTimings: map[string]TurnTiming{
					"t-ms-done": {
						State:       protocol.TurnCompleted,
						CreatedAt:   now.Add(-5 * time.Minute),
						CompletedAt: now.Add(-2*time.Minute - 47*time.Second),
					},
				},
				TurnUsages: map[string]protocol.TurnUsage{
					"t-ms-done": {
						Calls: 4,
						Tokens: protocol.TokenBreakdown{
							Input:      protocol.Int64Ptr(1420),
							CacheRead:  protocol.Int64Ptr(8960),
							CacheWrite: protocol.Int64Ptr(540),
							Output:     protocol.Int64Ptr(1100),
							Reasoning:  protocol.Int64Ptr(320),
							Total:      protocol.Int64Ptr(12340),
						},
						Models: []protocol.ModelUsage{
							{
								Model: "claude-sonnet-4-6",
								Role:  "primary",
								Calls: 3,
								Tokens: protocol.TokenBreakdown{
									Input:      protocol.Int64Ptr(1020),
									CacheRead:  protocol.Int64Ptr(7600),
									CacheWrite: protocol.Int64Ptr(400),
									Output:     protocol.Int64Ptr(780),
									Total:      protocol.Int64Ptr(9800),
								},
							},
							{
								Model: "claude-haiku-4-5",
								Role:  "subagent",
								Calls: 1,
								Tokens: protocol.TokenBreakdown{
									Input:      protocol.Int64Ptr(400),
									CacheRead:  protocol.Int64Ptr(1360),
									CacheWrite: protocol.Int64Ptr(140),
									Output:     protocol.Int64Ptr(320),
									Reasoning:  protocol.Int64Ptr(320),
									Total:      protocol.Int64Ptr(2540),
								},
							},
						},
					},
				},
				ModelRetry: &protocol.ModelRetryStatus{
					SessionID:   "sess-milestone-retry",
					TurnID:      "t-ms-retry",
					Active:      true,
					Attempt:     2,
					MaxAttempts: 5,
					NextRetryAt: now.Add(45 * time.Second),
					StartedAt:   now.Add(-22 * time.Second),
					LastError:   "HTTP 429 Too Many Requests: Rate limit reached for requests per minute. Automatic exponential backoff scheduled (attempt 2/5).",
					Revision:    2,
				},
				ElapsedLabel: "刚刚",
				CreatedAt:    now.Add(-5 * time.Minute),
				UpdatedAt:    now,
			},
			[]*Item{
				{
					ID:        "it-ms-1",
					SessionID: "sess-milestone-retry",
					TurnID:    "t-ms-done",
					Kind:      ItemUserMessage,
					Markdown:  "修复登录鉴权竞态，补齐单测，提交并创建 PR",
					CreatedAt: now.Add(-5 * time.Minute),
				},
				{
					ID:        "it-ms-2",
					SessionID: "sess-milestone-retry",
					TurnID:    "t-ms-done",
					Kind:      ItemToolCall,
					Tool: &ToolCall{
						Name:     "Read",
						Category: "read",
						Summary:  "auth.go",
						FilePath: "auth.go",
						Status:   ToolDone,
					},
					CreatedAt: now.Add(-4*time.Minute - 40*time.Second),
				},
				{
					ID:        "it-ms-3",
					SessionID: "sess-milestone-retry",
					TurnID:    "t-ms-done",
					Kind:      ItemToolCall,
					Tool: &ToolCall{
						Name:     "Bash",
						Category: "execute",
						Summary:  "go test -race ./...",
						Command:  "go test -race ./...",
						Status:   ToolDone,
					},
					CreatedAt: now.Add(-4*time.Minute - 20*time.Second),
				},
				{
					ID:        "it-ms-4",
					SessionID: "sess-milestone-retry",
					TurnID:    "t-ms-done",
					Kind:      ItemGitEvent,
					GitEvent: &protocol.GitEventPayload{
						Action:        protocol.GitEventSwitch,
						Branch:        "feat/fix-login",
						CreatedBranch: true,
					},
					CreatedAt: now.Add(-4 * time.Minute),
				},
				{
					ID:        "it-ms-5",
					SessionID: "sess-milestone-retry",
					TurnID:    "t-ms-done",
					Kind:      ItemGitEvent,
					GitEvent: &protocol.GitEventPayload{
						Action:        protocol.GitEventCommit,
						CommitSHA:     "abc1234deadbeef0123456789abcdef012345678",
						ShortSHA:      "abc1234",
						CommitMessage: "修复登录鉴权竞态并补充单元测试",
						Branch:        "feat/fix-login",
					},
					CreatedAt: now.Add(-3*time.Minute - 45*time.Second),
				},
				{
					ID:        "it-ms-6",
					SessionID: "sess-milestone-retry",
					TurnID:    "t-ms-done",
					Kind:      ItemGitEvent,
					GitEvent: &protocol.GitEventPayload{
						Action:    protocol.GitEventPush,
						Remote:    "origin/feat/fix-login",
						Branch:    "feat/fix-login",
						PushCount: &pushTwo,
					},
					CreatedAt: now.Add(-3*time.Minute - 30*time.Second),
				},
				{
					ID:        "it-ms-7",
					SessionID: "sess-milestone-retry",
					TurnID:    "t-ms-done",
					Kind:      ItemGitEvent,
					GitEvent: &protocol.GitEventPayload{
						Action:   protocol.GitEventPRCreate,
						PRNumber: 182,
						PRTitle:  "fix(auth): resolve login race condition",
						PRURL:    "https://github.com/XGrin/Shoal/pull/182",
					},
					CreatedAt: now.Add(-3*time.Minute - 15*time.Second),
				},
				{
					ID:        "it-ms-8",
					SessionID: "sess-milestone-retry",
					TurnID:    "t-ms-done",
					Kind:      ItemCompaction,
					Compaction: &protocol.CompactionPayload{
						CompactionID: "cmp-1",
						Status:       protocol.CompactionCompleted,
						Reason:       "threshold",
						TokensBefore: &before1,
						TokensAfter:  &after1,
						Summary:      "- 已保留：登录态并发锁改造方案、3 处关键文件变更与单测边界条件\n- auth.go：引入基于 sync.RWMutex 的会话令牌刷新互斥保护\n- session_test.go：新增 100 并发 goroutine 竞态压测用例，已通过 go test -race",
					},
					CreatedAt: now.Add(-3 * time.Minute),
				},
				{
					ID:        "it-ms-9",
					SessionID: "sess-milestone-retry",
					TurnID:    "t-ms-done",
					Kind:      ItemAssistantMessage,
					Markdown:  "已完成登录鉴权模块的并发竞态修复：在 `auth.go` 中为令牌刷新路径添加了细粒度锁保护，避免高并发场景下的重复签发与状态覆盖；同时在 `session_test.go` 补齐了并发单元测试并验证通过，变更已提交并推送至 PR #182。",
					CreatedAt: now.Add(-2*time.Minute - 30*time.Second),
				},
				{
					ID:        "it-ms-10",
					SessionID: "sess-milestone-retry",
					TurnID:    "t-ms-retry",
					Kind:      ItemCompaction,
					Compaction: &protocol.CompactionPayload{
						CompactionID: "cmp-2",
						Status:       protocol.CompactionCompleted,
					},
					CreatedAt: now.Add(-40 * time.Second),
				},
			},
			nil,
		)
		addSess(
			&Session{
				ID:                "sess-milestone-compacting",
				HostID:            "local-mac",
				WorkspaceID:       "ws-shoal",
				Branch:            "feat/context-compact",
				Title:             "长对话架构重构",
				Provider:          ProviderPi,
				ProviderSessionID: "pi-milestone-compacting",
				Model:             "claude-sonnet-4.6",
				PermissionMode:    PermAuto,
				State:             SessionRunning,
				ActiveTurnID:      "t-ms-compact",
				Compacting:        true,
				ElapsedLabel:      "刚刚",
				CreatedAt:         now.Add(-3 * time.Minute),
				UpdatedAt:         now,
			},
			[]*Item{
				{
					ID:        "it-mc-1",
					SessionID: "sess-milestone-compacting",
					TurnID:    "t-ms-compact",
					Kind:      ItemUserMessage,
					Markdown:  "继续梳理长对话上下文压缩状态与失败回退场景",
					CreatedAt: now.Add(-2 * time.Minute),
				},
				{
					ID:        "it-mc-2",
					SessionID: "sess-milestone-compacting",
					TurnID:    "t-ms-compact",
					Kind:      ItemGitEvent,
					GitEvent: &protocol.GitEventPayload{
						Action: protocol.GitEventPush,
						Remote: "origin/main",
					},
					CreatedAt: now.Add(-90 * time.Second),
				},
				{
					ID:        "it-mc-3",
					SessionID: "sess-milestone-compacting",
					TurnID:    "t-ms-compact",
					Kind:      ItemCompaction,
					Compaction: &protocol.CompactionPayload{
						CompactionID: "cmp-ok",
						Status:       protocol.CompactionCompleted,
						TokensBefore: &before2,
						TokensAfter:  &after2,
						Summary:      "保留了存储事务约束、协议字段定义与跨平台回归列表。",
					},
					CreatedAt: now.Add(-60 * time.Second),
				},
				{
					ID:        "it-mc-4",
					SessionID: "sess-milestone-compacting",
					TurnID:    "t-ms-compact",
					Kind:      ItemCompaction,
					Compaction: &protocol.CompactionPayload{
						CompactionID: "cmp-fail",
						Status:       protocol.CompactionFailed,
						Error:        "上游摘要请求超时，已保留原上下文",
					},
					CreatedAt: now.Add(-30 * time.Second),
				},
				{
					ID:        "it-mc-5",
					SessionID: "sess-milestone-compacting",
					TurnID:    "t-ms-compact",
					Kind:      ItemCompaction,
					Compaction: &protocol.CompactionPayload{
						CompactionID: "cmp-run",
						Status:       protocol.CompactionRunning,
					},
					CreatedAt: now.Add(-8 * time.Second),
				},
			},
			nil,
		)
	}

	if m.opts.IncludeAuthFixtures {
		addSess(
			&Session{
				ID:                "sess-auth-expired",
				HostID:            "local-mac",
				WorkspaceID:       "ws-shoal",
				Branch:            "main",
				Title:             "修复 OAuth 回调竞态",
				Provider:          ProviderCodex,
				ProviderSessionID: "thread_auth_expired",
				Model:             "gpt-5.4",
				PermissionMode:    PermWorkspaceWrite,
				State:             SessionError,
				ErrorMessage:      "401 Unauthorized: token expired",
				ElapsedLabel:      "2m",
				CreatedAt:         now.Add(-2 * time.Minute),
				UpdatedAt:         now.Add(-2 * time.Minute),
			},
			[]*Item{
				{
					ID:        "it-auth-1",
					SessionID: "sess-auth-expired",
					TurnID:    "t-auth-1",
					Kind:      ItemUserMessage,
					Markdown:  "请检查 `src/auth/oauth_callback.ts` 中的状态校验逻辑，并发回调时似乎会触发两次 token exchange。",
					CreatedAt: now.Add(-2*time.Minute - 10*time.Second),
				},
				{
					ID:        "it-auth-2",
					SessionID: "sess-auth-expired",
					TurnID:    "t-auth-1",
					Kind:      ItemStatusNotice,
					Notice: &StatusNotice{
						Provider: ProviderCodex,
						Title:    "Turn failed",
						Detail:   "401 Unauthorized: token expired",
						IsError:  true,
					},
					CreatedAt: now.Add(-2 * time.Minute),
				},
			},
			nil,
		)
	}

	if m.opts.IncludePlanFixtures {
		planRunItems := make([]*Item, 0, 14)
		planRunItems = append(planRunItems, &Item{
			ID:        "it-plan-run-u1",
			SessionID: "sess-plan-running",
			TurnID:    "t-plan-run",
			Kind:      ItemUserMessage,
			Markdown:  "重构多主机连接池与任务面板布局，确保断线重连后不丢失子代理上下文，并补充单元测试。",
			CreatedAt: now.Add(-3 * time.Minute),
		})
		for i := 1; i <= 10; i++ {
			planRunItems = append(planRunItems, &Item{
				ID:        fmt.Sprintf("it-plan-run-a%02d", i),
				SessionID: "sess-plan-running",
				TurnID:    "t-plan-run",
				Kind:      ItemAssistantMessage,
				Markdown:  fmt.Sprintf("阶段 %02d 进展：已核对连接状态机与事件序列号边界，确保重连回放期间活跃子代理会话状态保持一致。", i),
				CreatedAt: now.Add(-3*time.Minute + time.Duration(i)*10*time.Second),
			})
		}
		planRunItems = append(planRunItems,
			&Item{
				ID:        "it-plan-run-sub1",
				SessionID: "sess-plan-running",
				TurnID:    "t-plan-run",
				Kind:      ItemStatusNotice,
				Notice: &StatusNotice{
					ChildSessionID: "sess-plan-sub-1",
					Title:          "连接池断线恢复回归",
					Detail:         "running",
					Provider:       ProviderCodex,
				},
				CreatedAt: now.Add(-40 * time.Second),
			},
			&Item{
				ID:        "it-plan-run-sub2",
				SessionID: "sess-plan-running",
				TurnID:    "t-plan-run",
				Kind:      ItemStatusNotice,
				Notice: &StatusNotice{
					ChildSessionID: "sess-plan-sub-2",
					Title:          "窄屏胶囊折行验证",
					Detail:         "running",
					Provider:       ProviderClaude,
				},
				CreatedAt: now.Add(-25 * time.Second),
			},
		)
		addSess(
			&Session{
				ID:                "sess-plan-running",
				HostID:            "local-mac",
				WorkspaceID:       "ws-shoal",
				Branch:            "main",
				Title:             "任务胶囊与子代理并排示例",
				Provider:          ProviderClaude,
				ProviderSessionID: "claude-plan-running",
				Model:             "claude-sonnet-4.6",
				PermissionMode:    PermAuto,
				State:             SessionRunning,
				ActiveTurnID:      "t-plan-run",
				ElapsedLabel:      "1m",
				CreatedAt:         now.Add(-3 * time.Minute),
				UpdatedAt:         now,
				Plan: &protocol.Plan{
					Steps: []protocol.PlanStep{
						{Step: "分析现有词法解析器", Status: protocol.PlanStepCompleted},
						{Step: "设计新的 AST 节点结构", Status: protocol.PlanStepCompleted},
						{Step: "实现错误恢复逻辑", Status: protocol.PlanStepInProgress},
						{Step: "补充单元测试", Status: protocol.PlanStepPending},
						{Step: "移除旧版回退逻辑", Status: protocol.PlanStepCancelled},
					},
				},
			},
			planRunItems,
			nil,
		)
		addSess(
			&Session{
				ID:                "sess-plan-sub-1",
				HostID:            "local-mac",
				WorkspaceID:       "ws-shoal",
				ParentSessionID:   "sess-plan-running",
				Branch:            "main",
				Title:             "连接池断线恢复回归",
				Provider:          ProviderCodex,
				ProviderSessionID: "codex-plan-sub-1",
				Model:             "gpt-5.4",
				PermissionMode:    PermReadOnly,
				State:             SessionRunning,
				ActiveTurnID:      "t-sub-1",
				CreatedAt:         now.Add(-40 * time.Second),
				UpdatedAt:         now,
			},
			nil,
			nil,
		)
		addSess(
			&Session{
				ID:                "sess-plan-sub-2",
				HostID:            "local-mac",
				WorkspaceID:       "ws-shoal",
				ParentSessionID:   "sess-plan-running",
				Branch:            "main",
				Title:             "窄屏胶囊折行验证",
				Provider:          ProviderClaude,
				ProviderSessionID: "claude-plan-sub-2",
				Model:             "claude-sonnet-4.6",
				PermissionMode:    PermReadOnly,
				State:             SessionRunning,
				ActiveTurnID:      "t-sub-2",
				CreatedAt:         now.Add(-25 * time.Second),
				UpdatedAt:         now,
			},
			nil,
			nil,
		)

		addSess(
			&Session{
				ID:                "sess-plan-stopped",
				HostID:            "local-mac",
				WorkspaceID:       "ws-shoal",
				Branch:            "main",
				Title:             "已停止会话的任务清单",
				Provider:          ProviderClaude,
				ProviderSessionID: "claude-plan-stopped",
				Model:             "claude-sonnet-4.6",
				PermissionMode:    PermAuto,
				State:             SessionIdle,
				ElapsedLabel:      "5m",
				CreatedAt:         now.Add(-6 * time.Minute),
				UpdatedAt:         now.Add(-5 * time.Minute),
				Plan: &protocol.Plan{
					Steps: []protocol.PlanStep{
						{Step: "分析现有词法解析器", Status: protocol.PlanStepCompleted},
						{Step: "设计新的 AST 节点结构", Status: protocol.PlanStepCompleted},
						{Step: "实现错误恢复逻辑", Status: protocol.PlanStepInProgress},
						{Step: "补充单元测试", Status: protocol.PlanStepPending},
						{Step: "移除旧版回退逻辑", Status: protocol.PlanStepCancelled},
					},
				},
			},
			[]*Item{
				{
					ID:        "it-plan-stop-u1",
					SessionID: "sess-plan-stopped",
					TurnID:    "t-plan-stop",
					Kind:      ItemUserMessage,
					Markdown:  "执行一半时被用户手动停止，任务清单中仍残留一个进行中的步骤。",
					CreatedAt: now.Add(-6 * time.Minute),
				},
				{
					ID:        "it-plan-stop-a1",
					SessionID: "sess-plan-stopped",
					TurnID:    "t-plan-stop",
					Kind:      ItemAssistantMessage,
					Markdown:  "已完成前两个步骤，当前会话已停止。任务胶囊和展开面板中的残留进行中步骤应展示为静态双环指示点，不再继续转圈。",
					CreatedAt: now.Add(-5 * time.Minute),
				},
			},
			nil,
		)

		addSess(
			&Session{
				ID:                "sess-plan-done",
				HostID:            "local-mac",
				WorkspaceID:       "ws-shoal",
				Branch:            "main",
				Title:             "全部完成的任务清单",
				Provider:          ProviderCodex,
				ProviderSessionID: "codex-plan-done",
				Model:             "gpt-5.4",
				PermissionMode:    PermAuto,
				State:             SessionIdle,
				ElapsedLabel:      "9m",
				CreatedAt:         now.Add(-10 * time.Minute),
				UpdatedAt:         now.Add(-9 * time.Minute),
				Plan: &protocol.Plan{
					Steps: []protocol.PlanStep{
						{Step: "统一悬浮胶囊行容器", Status: protocol.PlanStepCompleted},
						{Step: "接入静态双环停滞指示器", Status: protocol.PlanStepCompleted},
						{Step: "补充布局与状态回归测试", Status: protocol.PlanStepCompleted},
					},
				},
			},
			[]*Item{
				{
					ID:        "it-plan-done-u1",
					SessionID: "sess-plan-done",
					TurnID:    "t-plan-done",
					Kind:      ItemUserMessage,
					Markdown:  "所有任务均已完成时的收起胶囊形态验证。",
					CreatedAt: now.Add(-10 * time.Minute),
				},
				{
					ID:        "it-plan-done-a1",
					SessionID: "sess-plan-done",
					TurnID:    "t-plan-done",
					Kind:      ItemAssistantMessage,
					Markdown:  "全部 3 项任务均已完成，收起态胶囊显示绿色对勾、3/3 计数与一键关闭按钮，点击主体仍可展开复看。",
					CreatedAt: now.Add(-9 * time.Minute),
				},
			},
			nil,
		)
	}

	if m.opts.IncludeGitPRFixtures {
		intPtr := func(v int) *int { return &v }
		addSess(
			&Session{
				ID:                "sess-git-pr-flow",
				HostID:            "local-mac",
				WorkspaceID:       "ws-shoal",
				CWD:               "/Users/dev/shoal",
				Branch:            "feat/git-pr-flow",
				Title:             "提交与 AI 起草 PR 示例",
				Provider:          ProviderClaude,
				ProviderSessionID: "claude-git-pr-flow",
				Model:             "claude-sonnet-4.6",
				PermissionMode:    PermAuto,
				State:             SessionIdle,
				CreatedAt:         now.Add(-12 * time.Minute),
				UpdatedAt:         now.Add(-1 * time.Minute),
			},
			[]*Item{
				{
					ID:        "it-gitpr-u1",
					SessionID: "sess-git-pr-flow",
					TurnID:    "t-gitpr-1",
					Kind:      ItemUserMessage,
					Markdown:  "补齐改动卡片「提交并创建 PR」入口、三档提交对话框和 AI 起草 PR。",
					CreatedAt: now.Add(-5 * time.Minute),
				},
				{
					ID:        "it-gitpr-t1",
					SessionID: "sess-git-pr-flow",
					TurnID:    "t-gitpr-1",
					Kind:      ItemToolCall,
					Tool:      &ToolCall{Name: "Edit", FilePath: "/Users/dev/shoal/internal/ui/panel_git.go", AddedLines: intPtr(142), Status: ToolDone},
					CreatedAt: now.Add(-4 * time.Minute),
				},
				{
					ID:        "it-gitpr-t2",
					SessionID: "sess-git-pr-flow",
					TurnID:    "t-gitpr-1",
					Kind:      ItemToolCall,
					Tool:      &ToolCall{Name: "Edit", FilePath: "/Users/dev/shoal/internal/engine/repository.go", AddedLines: intPtr(86), Status: ToolDone},
					CreatedAt: now.Add(-3 * time.Minute),
				},
				{
					ID:        "it-gitpr-t3",
					SessionID: "sess-git-pr-flow",
					TurnID:    "t-gitpr-1",
					Kind:      ItemToolCall,
					Tool:      &ToolCall{Name: "Edit", FilePath: "/Users/dev/shoal/internal/protocol/panel.go", AddedLines: intPtr(18), Status: ToolDone},
					CreatedAt: now.Add(-2 * time.Minute),
				},
				{
					ID:        "it-gitpr-a1",
					SessionID: "sess-git-pr-flow",
					TurnID:    "t-gitpr-1",
					Kind:      ItemAssistantMessage,
					Markdown:  "已完成 Git 提交流程与 AI 起草 PR 实现并通过测试，可直接点击下方改动卡片的「提交并创建 PR」完成提交、推送与建 PR。",
					CreatedAt: now.Add(-1 * time.Minute),
				},
			},
			nil,
		)
		addSess(
			&Session{
				ID:                "sess-git-conflict",
				HostID:            "local-mac",
				WorkspaceID:       "ws-shoal",
				CWD:               "/Users/dev/shoal/.worktrees/conflict",
				Branch:            "feat/conflict-demo",
				Title:             "Git 冲突与推送失败示例",
				Provider:          ProviderCodex,
				ProviderSessionID: "codex-git-conflict",
				Model:             "gpt-5.4",
				PermissionMode:    PermAuto,
				State:             SessionIdle,
				CreatedAt:         now.Add(-20 * time.Minute),
				UpdatedAt:         now.Add(-2 * time.Minute),
			},
			[]*Item{
				{
					ID:        "it-gitcf-u1",
					SessionID: "sess-git-conflict",
					TurnID:    "t-gitcf-1",
					Kind:      ItemUserMessage,
					Markdown:  "检查当前分支的合并冲突与远端推送状态。",
					CreatedAt: now.Add(-6 * time.Minute),
				},
				{
					ID:        "it-gitcf-t1",
					SessionID: "sess-git-conflict",
					TurnID:    "t-gitcf-1",
					Kind:      ItemToolCall,
					Tool:      &ToolCall{Name: "Edit", FilePath: "/Users/dev/shoal/.worktrees/conflict/internal/ui/panel_git.go", AddedLines: intPtr(48), Status: ToolDone},
					CreatedAt: now.Add(-5 * time.Minute),
				},
				{
					ID:        "it-gitcf-t2",
					SessionID: "sess-git-conflict",
					TurnID:    "t-gitcf-1",
					Kind:      ItemToolCall,
					Tool:      &ToolCall{Name: "Edit", FilePath: "/Users/dev/shoal/.worktrees/conflict/internal/engine/repository.go", AddedLines: intPtr(31), Status: ToolDone},
					CreatedAt: now.Add(-4 * time.Minute),
				},
				{
					ID:        "it-gitcf-a1",
					SessionID: "sess-git-conflict",
					TurnID:    "t-gitcf-1",
					Kind:      ItemAssistantMessage,
					Markdown:  "检测到当前分支 `feat/conflict-demo` 存在 2 个合并冲突文件，且远端有新提交。请在右侧「更改」面板查看冲突文件或点击「让 Agent 解决冲突」。",
					CreatedAt: now.Add(-2 * time.Minute),
				},
			},
			nil,
		)
		addSess(
			&Session{
				ID:                "sess-git-same-branch",
				HostID:            "local-mac",
				WorkspaceID:       "ws-shoal",
				CWD:               "/Users/dev/shoal/.worktrees/main-block",
				Branch:            "main",
				Title:             "主分支同分支阻止示例",
				Provider:          ProviderClaude,
				ProviderSessionID: "claude-git-main-block",
				Model:             "claude-sonnet-4.6",
				PermissionMode:    PermAuto,
				State:             SessionIdle,
				CreatedAt:         now.Add(-25 * time.Minute),
				UpdatedAt:         now.Add(-3 * time.Minute),
			},
			[]*Item{
				{
					ID:        "it-gitmb-u1",
					SessionID: "sess-git-same-branch",
					TurnID:    "t-gitmb-1",
					Kind:      ItemUserMessage,
					Markdown:  "修复推送失败提示与冲突视图入口。",
					CreatedAt: now.Add(-7 * time.Minute),
				},
				{
					ID:        "it-gitmb-t1",
					SessionID: "sess-git-same-branch",
					TurnID:    "t-gitmb-1",
					Kind:      ItemToolCall,
					Tool:      &ToolCall{Name: "Edit", FilePath: "/Users/dev/shoal/.worktrees/main-block/internal/ui/panel_git.go", AddedLines: intPtr(24), Status: ToolDone},
					CreatedAt: now.Add(-5 * time.Minute),
				},
				{
					ID:        "it-gitmb-a1",
					SessionID: "sess-git-same-branch",
					TurnID:    "t-gitmb-1",
					Kind:      ItemAssistantMessage,
					Markdown:  "修改已完成，当前位于默认分支 `main`，打开「提交并创建 PR」时会阻止向同分支建 PR 并提示新建功能分支。",
					CreatedAt: now.Add(-3 * time.Minute),
				},
			},
			nil,
		)
		addSess(
			&Session{
				ID:                "sess-git-journey-unpushed",
				HostID:            "local-mac",
				WorkspaceID:       "ws-shoal",
				CWD:               "/Users/dev/shoal/.worktrees/journey-unpushed",
				Branch:            "feat/git-journey-bar",
				Title:             "feat/git-journey-bar",
				Provider:          ProviderClaude,
				ProviderSessionID: "claude-git-journey-unpushed",
				Model:             "claude-sonnet-4.6",
				PermissionMode:    PermAuto,
				State:             SessionIdle,
				CreatedAt:         now.Add(-18 * time.Minute),
				UpdatedAt:         now.Add(-30 * time.Second),
			},
			[]*Item{
				{
					ID:        "it-gitju-u1",
					SessionID: "sess-git-journey-unpushed",
					TurnID:    "t-gitju-1",
					Kind:      ItemUserMessage,
					Markdown:  "实现 Git 旅程条状态机与下一步建议动作。",
					CreatedAt: now.Add(-6 * time.Minute),
				},
				{
					ID:        "it-gitju-a1",
					SessionID: "sess-git-journey-unpushed",
					TurnID:    "t-gitju-1",
					Kind:      ItemAssistantMessage,
					Markdown:  "已完成 3 个本地提交并通过全部测试，请点击「推送 3 个提交到 origin」推送至远端。",
					CreatedAt: now.Add(-30 * time.Second),
				},
			},
			nil,
		)
		addSess(
			&Session{
				ID:                "sess-git-pr-failed",
				HostID:            "local-mac",
				WorkspaceID:       "ws-shoal",
				CWD:               "/Users/dev/shoal/.worktrees/pr-failed",
				Branch:            "fix/pr-check-retry",
				Title:             "fix/pr-check-retry",
				Provider:          ProviderCodex,
				ProviderSessionID: "codex-git-pr-failed",
				Model:             "gpt-5.4",
				PermissionMode:    PermAuto,
				State:             SessionIdle,
				GitHub:            []string{"https://github.com/xgrin/shoal/pull/118"},
				CreatedAt:         now.Add(-35 * time.Minute),
				UpdatedAt:         now.Add(-2 * time.Minute),
			},
			[]*Item{
				{
					ID:        "it-gitpf-u1",
					SessionID: "sess-git-pr-failed",
					TurnID:    "t-gitpf-1",
					Kind:      ItemUserMessage,
					Markdown:  "为 Git 旅程条补齐 PR 检查失败时的下一步建议与重试入口。",
					CreatedAt: now.Add(-8 * time.Minute),
				},
				{
					ID:        "it-gitpf-a1",
					SessionID: "sess-git-pr-failed",
					TurnID:    "t-gitpf-1",
					Kind:      ItemAssistantMessage,
					Markdown:  "PR #118 当前 3/4 项检查通过，`ci/lint` 检查失败。可在右侧「更改」面板点击「让 Agent 修复失败的检查」继续排查。",
					CreatedAt: now.Add(-2 * time.Minute),
				},
			},
			nil,
		)
		addSess(
			&Session{
				ID:                "sess-git-diverged",
				HostID:            "local-mac",
				WorkspaceID:       "ws-shoal",
				CWD:               "/Users/dev/shoal/.worktrees/diverged",
				Branch:            "refactor/sync-diverged",
				Title:             "refactor/sync-diverged",
				Provider:          ProviderClaude,
				ProviderSessionID: "claude-git-diverged",
				Model:             "claude-sonnet-4.6",
				PermissionMode:    PermAuto,
				State:             SessionIdle,
				CreatedAt:         now.Add(-45 * time.Minute),
				UpdatedAt:         now.Add(-3 * time.Minute),
			},
			[]*Item{
				{
					ID:        "it-gitdv-u1",
					SessionID: "sess-git-diverged",
					TurnID:    "t-gitdv-1",
					Kind:      ItemUserMessage,
					Markdown:  "整理分支与远端分叉状态并确保提交历史清晰。",
					CreatedAt: now.Add(-9 * time.Minute),
				},
				{
					ID:        "it-gitdv-a1",
					SessionID: "sess-git-diverged",
					TurnID:    "t-gitdv-1",
					Kind:      ItemAssistantMessage,
					Markdown:  "当前分支与 `origin/refactor/sync-diverged` 已分叉（2 待推、3 待拉），点击「让 Agent 变基」后才会由 Agent 协助整理。",
					CreatedAt: now.Add(-3 * time.Minute),
				},
			},
			nil,
		)
		addSess(
			&Session{
				ID:                "sess-git-mergeable",
				HostID:            "local-mac",
				WorkspaceID:       "ws-shoal",
				CWD:               "/Users/dev/shoal/.worktrees/mergeable",
				Branch:            "feat/journey-mergeable",
				Title:             "feat/journey-mergeable",
				Provider:          ProviderClaude,
				ProviderSessionID: "claude-git-mergeable",
				Model:             "claude-sonnet-4.6",
				PermissionMode:    PermAuto,
				State:             SessionIdle,
				GitHub:            []string{"https://github.com/xgrin/shoal/pull/119"},
				CreatedAt:         now.Add(-50 * time.Minute),
				UpdatedAt:         now.Add(-1 * time.Minute),
			},
			[]*Item{
				{
					ID:        "it-gitmg-u1",
					SessionID: "sess-git-mergeable",
					TurnID:    "t-gitmg-1",
					Kind:      ItemUserMessage,
					Markdown:  "确认 PR #119 的所有检查状态并准备合并。",
					CreatedAt: now.Add(-10 * time.Minute),
				},
				{
					ID:        "it-gitmg-a1",
					SessionID: "sess-git-mergeable",
					TurnID:    "t-gitmg-1",
					Kind:      ItemAssistantMessage,
					Markdown:  "PR #119 全部 4 项检查已通过且无合并冲突，可在 GitHub 上合并。",
					CreatedAt: now.Add(-1 * time.Minute),
				},
			},
			nil,
		)
		addSess(
			&Session{
				ID:                "sess-git-synced",
				HostID:            "local-mac",
				WorkspaceID:       "ws-shoal",
				CWD:               "/Users/dev/shoal/.worktrees/synced",
				Branch:            "main",
				Title:             "main (已同步)",
				Provider:          ProviderClaude,
				ProviderSessionID: "claude-git-synced",
				Model:             "claude-sonnet-4.6",
				PermissionMode:    PermAuto,
				State:             SessionIdle,
				CreatedAt:         now.Add(-40 * time.Minute),
				UpdatedAt:         now.Add(-4 * time.Minute),
			},
			[]*Item{
				{
					ID:        "it-gitsy-u1",
					SessionID: "sess-git-synced",
					TurnID:    "t-gitsy-1",
					Kind:      ItemUserMessage,
					Markdown:  "检查主分支同步状态与更改面板空态。",
					CreatedAt: now.Add(-6 * time.Minute),
				},
				{
					ID:        "it-gitsy-a1",
					SessionID: "sess-git-synced",
					TurnID:    "t-gitsy-1",
					Kind:      ItemAssistantMessage,
					Markdown:  "工作区干净且与 `origin/main` 已保持同步。",
					CreatedAt: now.Add(-4 * time.Minute),
				},
			},
			nil,
		)
		addSess(
			&Session{
				ID:                "sess-git-merged",
				HostID:            "local-mac",
				WorkspaceID:       "ws-shoal",
				CWD:               "/Users/dev/shoal/.worktrees/merged",
				Branch:            "chore/cleanup-old",
				Title:             "chore/cleanup-old",
				Provider:          ProviderCodex,
				ProviderSessionID: "codex-git-merged",
				Model:             "gpt-5.4",
				PermissionMode:    PermAuto,
				State:             SessionIdle,
				GitHub:            []string{"https://github.com/xgrin/shoal/pull/112"},
				CreatedAt:         now.Add(-90 * time.Minute),
				UpdatedAt:         now.Add(-5 * time.Minute),
			},
			[]*Item{
				{
					ID:        "it-gitmd-a1",
					SessionID: "sess-git-merged",
					TurnID:    "t-gitmd-1",
					Kind:      ItemAssistantMessage,
					Markdown:  "PR #112 已合入 `main`，可点击「切回 main」返回主分支。",
					CreatedAt: now.Add(-5 * time.Minute),
				},
			},
			nil,
		)
	}

	if m.opts.IncludeSidebarShowcaseFixtures {
		if s, ok := m.sessions[SessionKey{HostID: "local-mac", SessionID: "sess-shoal-ui"}]; ok {
			s.GitHub = []string{"https://github.com/xgrin/shoal/issues/231"}
		}
		if s, ok := m.sessions[SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}]; ok {
			s.GitHub = []string{"https://github.com/xgrin/shoal/pull/119"}
		}
		if s, ok := m.sessions[SessionKey{HostID: "nas-linux", SessionID: "sess-remote-edge"}]; ok {
			s.GitHub = []string{"https://github.com/xgrin/shoal/pull/214", "https://github.com/xgrin/shoal/issues/208"}
		}
		addSess(
			&Session{
				ID:                "sess-showcase-pr-time",
				HostID:            "local-mac",
				WorkspaceID:       "ws-shoal",
				CWD:               "/Users/dev/workspace/Shoal",
				Branch:            "feat/sidebar-grid",
				Title:             "侧边栏对齐网格与分组卡片",
				Provider:          ProviderClaude,
				ProviderSessionID: "claude-showcase-pr",
				Model:             "claude-sonnet-4.6",
				PermissionMode:    PermWorkspaceWrite,
				State:             SessionIdle,
				GitHub:            []string{"https://github.com/xgrin/shoal/pull/229"},
				CreatedAt:         now.Add(-90 * time.Minute),
				UpdatedAt:         now.Add(-35 * time.Minute),
			},
			[]*Item{
				{
					ID:        "it-show-pr-u1",
					SessionID: "sess-showcase-pr-time",
					TurnID:    "t-show-pr-1",
					Kind:      ItemUserMessage,
					Markdown:  "核对非紧凑侧边栏卡片的行高节奏、项目卡片包裹以及关联 PR 图标显示。",
					CreatedAt: now.Add(-40 * time.Minute),
				},
				{
					ID:        "it-show-pr-a1",
					SessionID: "sess-showcase-pr-time",
					TurnID:    "t-show-pr-1",
					Kind:      ItemAssistantMessage,
					Markdown:  "已完成侧边栏卡片布局与项目分组包裹容器调整，并在 PR #229 中补充了行为回归测试。",
					CreatedAt: now.Add(-35 * time.Minute),
				},
			},
			nil,
		)
		addSess(
			&Session{
				ID:                "sess-showcase-time-only",
				HostID:            "local-mac",
				WorkspaceID:       "ws-infra",
				CWD:               "/Users/dev/workspace/infra-tools",
				Branch:            "perf/list-scroll",
				Title:             "优化长列表虚拟化滚动帧率",
				Provider:          ProviderCodex,
				ProviderSessionID: "codex-showcase-time",
				Model:             "gpt-5.4",
				PermissionMode:    PermWorkspaceWrite,
				State:             SessionIdle,
				CreatedAt:         now.Add(-4 * time.Hour),
				UpdatedAt:         now.Add(-2 * time.Hour),
			},
			[]*Item{
				{
					ID:        "it-show-t-u1",
					SessionID: "sess-showcase-time-only",
					TurnID:    "t-show-t-1",
					Kind:      ItemUserMessage,
					Markdown:  "排查 1000 条消息滚动时的重排开销并记录帧间隔基线。",
					CreatedAt: now.Add(-2*time.Hour - 5*time.Minute),
				},
				{
					ID:        "it-show-t-a1",
					SessionID: "sess-showcase-time-only",
					TurnID:    "t-show-t-1",
					Kind:      ItemAssistantMessage,
					Markdown:  "已将行高测量缓存下沉并消除滚动过程中的重复文本塑形，长列表滚动稳定在 120Hz。",
					CreatedAt: now.Add(-2 * time.Hour),
				},
			},
			nil,
		)
	}
}
