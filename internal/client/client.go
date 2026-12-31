package client

import (
	"context"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

// Client defines the UI-facing contract of Shoal's Client Core.
// Views depend only on this interface so mock prototypes and real Engine
// transports share the exact same UI components without branching.
type Client interface {
	Hosts() []Host
	Workspaces(hostID string) []Workspace
	Sessions(hostID, workspaceID string) []Session
	SessionDetail(key SessionKey) (Session, []Item, []DiffFile, error)
	// ActivateSession selects a cached session without loading it over the network.
	ActivateSession(key SessionKey)
	SessionSeq(key SessionKey) int64
	SessionHasMore(key SessionKey) bool
	LoadEarlierItems(ctx context.Context, key SessionKey) ([]Item, bool, error)

	ProjectFolders(ctx context.Context, hostID, path string) (protocol.FolderListing, error)
	AddWorkspace(ctx context.Context, hostID, name, rootPath string) (Workspace, error)
	RenameWorkspace(ctx context.Context, hostID, workspaceID, name string) (Workspace, error)
	SetWorkspaceIcon(ctx context.Context, hostID, workspaceID, icon string) (Workspace, error)
	SetWorkspacePiTrust(ctx context.Context, hostID, workspaceID string, trust protocol.ProjectTrust) (Workspace, error)
	RemoveWorkspace(ctx context.Context, hostID, workspaceID string) error

	CreateSession(ctx context.Context, hostID, workspaceID string, provider Provider, model string) (Session, error)
	DeleteSession(ctx context.Context, key SessionKey) error
	// SendMessage submits a user turn. Real transports honor ctx for request admission/timeout;
	// running turns are stopped asynchronously via CancelTurn (MockClient starts a mock turn immediately).
	SendMessage(ctx context.Context, key SessionKey, content string, opts SendOptions) error
	CancelTurn(ctx context.Context, key SessionKey) error
	DismissInterruptedNotice(ctx context.Context, key SessionKey, itemID string) error
	ResolveApproval(ctx context.Context, key SessionKey, approvalID string, approve bool) error
	SaveDraft(key SessionKey, draft string)
	ClearDraftIfMatch(key SessionKey, expected string) bool

	ReconnectHost(ctx context.Context, hostID string) error
	RenameHost(hostID, name string) error

	Subscribe(fn func(Event)) (unsubscribe func())
}

// AsyncMessageSender runs message submission outside the UI event handler.
// done may run on a background goroutine; callers must marshal UI updates.
type AsyncMessageSender interface {
	SendMessageAsync(ctx context.Context, key SessionKey, content string, opts SendOptions, done func(error))
}

// TurnSteerer is optionally implemented by EngineClient to inject follow-up
// user input into an active turn without cancelling in-flight provider work.
// done may run on a background goroutine; callers must marshal UI updates.
type TurnSteerer interface {
	SteerTurnAsync(ctx context.Context, key SessionKey, content string, opts SendOptions, done func(protocol.TurnSteerResult, error))
}

// AsyncSessionCreator runs session creation and initial session loading outside the UI event handler.
// done may run on a background goroutine; a nonzero session with an error means creation succeeded but loading failed.
type AsyncSessionCreator interface {
	CreateSessionAsync(ctx context.Context, hostID, workspaceID string, provider Provider, model string, done func(Session, []Item, []DiffFile, error))
	CreateSessionAtAsync(ctx context.Context, hostID, workspaceID string, provider Provider, model string, location SessionLocation, done func(Session, []Item, []DiffFile, error))
}

// AttachmentReader retrieves an original from the session's Engine. Callers own
// the returned bytes; loading an attachment never changes the selected session.
type AttachmentReader interface {
	ReadAttachment(ctx context.Context, key SessionKey, turnID string, index int) (protocol.Attachment, error)
}

// ConnStateSimulator is optionally implemented by mock clients that expose
// prototype disconnect/auth-error simulation controls in the UI.
type ConnStateSimulator interface {
	SetHostConnState(hostID string, state ConnState, errMsg string) error
}

// IdentityResetter is optionally implemented by EngineClient to allow explicit re-pairing
// when a host's persisted Engine UUID changes.
type IdentityResetter interface {
	ResetHostIdentity(hostID string)
}

// RemoteHostManager is optionally implemented by EngineClient for pairing, pinning,
// removing, and resuming remote WSS Engine hosts.
type RemoteHostManager interface {
	AddRemoteHost(ctx context.Context, req RemoteHostRequest) (Host, error)
	RemoveHost(ctx context.Context, hostID string) error
	UpdateHostCertPin(ctx context.Context, hostID, newFingerprint string) error
	ResumeAllHosts(ctx context.Context)
}

// RemoteAccessState summarizes whether a local Engine's remote WSS listener is active.
type RemoteAccessState struct {
	Enabled         bool
	RemoteURL       string
	CertFingerprint string
}

// PairedCredential summarizes a revocable device token issued by the local Engine.
type PairedCredential struct {
	ID        string
	Label     string
	CreatedAt time.Time
	RevokedAt *time.Time
	// TerminalEnabled reports whether the device may open terminals on this Engine. A
	// device starts without the right; the local admin grants it per device.
	TerminalEnabled bool
	Online          bool
}

// PairingCodeResult returns a one-click copyable pairing code and its issued credential metadata.
type PairingCodeResult struct {
	Code       string
	Credential PairedCredential
}

// EventCredentialsChanged reports that a device paired with the local host connected or disconnected.
const EventCredentialsChanged EventKind = "credentials_changed"

// HostSharingManager is optionally implemented by EngineClient so desktop users can toggle
// remote access, generate one-click pairing codes, and revoke paired devices in Settings.
type HostSharingManager interface {
	RemoteAccessStatus(ctx context.Context, hostID string) (RemoteAccessState, error)
	SetRemoteAccess(ctx context.Context, hostID string, enabled bool) (RemoteAccessState, error)
	CreatePairingCode(ctx context.Context, hostID, label string) (PairingCodeResult, error)
	ListPairedCredentials(ctx context.Context, hostID string) ([]PairedCredential, error)
	RevokePairedCredential(ctx context.Context, hostID, credentialID string) error
	// SetPairedCredentialTerminal grants or withdraws a paired device's right to open
	// terminals on the host and returns the credential as stored.
	SetPairedCredentialTerminal(ctx context.Context, hostID, credentialID string, enabled bool) (PairedCredential, error)
}

// ProviderManager is optionally implemented by EngineClient so Settings -> Agent can
// re-probe installed runtimes, update custom executable paths, and trigger curated installs.
type ProviderManager interface {
	RefreshProviders(ctx context.Context, hostID string) ([]ProviderCapability, error)
	ConfigureProvider(ctx context.Context, hostID string, provider Provider, binaryPath string) (ProviderCapability, error)
	InstallProvider(ctx context.Context, hostID string, provider Provider) (ProviderCapability, error)
}

type SessionLocation struct {
	ForkFrom            string
	SideParentSessionID string
	NoProject           bool
	NewWorktree         bool
	WorktreePath        string
	WorktreeBase        string
	BranchHint          string
}

type Worktree struct {
	Head           string
	Repository     string
	Branches       []string
	RemoteBranches []string
	Path           string
	Branch         string
}

// SessionLocationManager exposes Engine-side directory and checkout selection.
type SessionLocationManager interface {
	CreateSessionAt(ctx context.Context, hostID, workspaceID string, provider Provider, model string, location SessionLocation) (Session, error)
	Worktrees(ctx context.Context, hostID, workspaceID string) ([]Worktree, error)
}

// ProjectTrustChecker reports whether a Pi conversation about to start still
// needs the project's trust decision before its project resources load.
type ProjectTrustChecker interface {
	ProjectTrustCheck(ctx context.Context, hostID string, params protocol.ProjectTrustCheckParams) (protocol.ProjectTrustStatus, error)
}

type DelegationOptions struct {
	PermissionMode PermissionMode
	Provider       Provider
	Model          string
	Task           string
	NewWorktree    bool
}

type DelegationManager interface {
	Delegate(ctx context.Context, parent SessionKey, opts DelegationOptions) (Session, error)
}

// WorktreeCleanupSettings controls Engine-side automatic cleanup of Shoal-managed Git worktrees.
type WorktreeCleanupSettings struct {
	DeleteOnSessionDelete bool
	DeleteMerged          bool
	DeleteInactive        bool
	InactiveDays          int
	KeepDirtyWorktrees    bool
}

// DefaultWorktreeCleanupSettings returns the safe default worktree cleanup policy.
func DefaultWorktreeCleanupSettings() WorktreeCleanupSettings {
	return WorktreeCleanupSettings{
		DeleteOnSessionDelete: true,
		DeleteMerged:          true,
		DeleteInactive:        true,
		InactiveDays:          8,
		KeepDirtyWorktrees:    true,
	}
}

// WorktreeCleanupResult summarizes a completed worktree cleanup sweep.
type WorktreeCleanupResult struct {
	Removed       int
	SkippedDirty  int
	SkippedActive int
}

// SessionTreeDeleter deletes a session tree with an explicit disposition for the
// worktrees its sessions worked in, and reports what became of them.
type SessionTreeDeleter interface {
	DeleteSessionTree(ctx context.Context, key SessionKey, worktreePath string, worktree protocol.WorktreeDisposition) (protocol.SessionDeleteResult, error)
}

// SessionTitleRegenerator asks an Engine to regenerate a session's title
// from its conversation messages using an isolated read-only AI turn.
type SessionTitleRegenerator interface {
	RegenerateSessionTitle(ctx context.Context, key SessionKey) (protocol.SessionRegenerateTitleResult, error)
}

// WorktreeCleanupManager configures and triggers Engine-side worktree cleanup policies.
type WorktreeCleanupManager interface {
	WorktreeCleanupSettings(ctx context.Context, hostID string) (WorktreeCleanupSettings, error)
	SetWorktreeCleanupSettings(ctx context.Context, hostID string, settings WorktreeCleanupSettings) (WorktreeCleanupSettings, error)
	RunWorktreeCleanup(ctx context.Context, hostID string) (WorktreeCleanupResult, error)
}

// WorktreeSetupManager manages per-project worktree setup configuration and
// interactive retry/skip controls for active worktree preparations.
type WorktreeSetupManager interface {
	WorkspaceWorktreeSettings(ctx context.Context, hostID, workspaceID string) (protocol.WorkspaceWorktreeSettingsResult, error)
	SetWorkspaceWorktreeSettings(ctx context.Context, hostID, workspaceID string, settings protocol.WorkspaceWorktreeSettings) (protocol.WorkspaceWorktreeSettingsResult, error)
	RetryWorktreeSetup(ctx context.Context, key SessionKey) (protocol.WorktreeSetup, error)
	SkipWorktreeSetup(ctx context.Context, key SessionKey) (protocol.WorktreeSetup, error)
}
