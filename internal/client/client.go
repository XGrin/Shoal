package client

import "context"

// Client defines the UI-facing contract of Shoal's Client Core.
// Views depend only on this interface so mock prototypes and real Engine
// transports share the exact same UI components without branching.
type Client interface {
	Hosts() []Host
	Workspaces(hostID string) []Workspace
	Sessions(hostID, workspaceID string) []Session
	SessionDetail(key SessionKey) (Session, []Item, []DiffFile, error)
	SessionSeq(key SessionKey) int64
	SessionHasMore(key SessionKey) bool
	LoadEarlierItems(ctx context.Context, key SessionKey) ([]Item, bool, error)

	AddWorkspace(ctx context.Context, hostID, name, rootPath string) (Workspace, error)
	RemoveWorkspace(ctx context.Context, hostID, workspaceID string) error

	CreateSession(ctx context.Context, hostID, workspaceID string, provider Provider, model string) (Session, error)
	// SendMessage submits a user turn. Real transports honor ctx for request admission/timeout;
	// running turns are stopped asynchronously via CancelTurn (MockClient starts a mock turn immediately).
	SendMessage(ctx context.Context, key SessionKey, content string, opts SendOptions) error
	CancelTurn(ctx context.Context, key SessionKey) error
	ResolveApproval(ctx context.Context, key SessionKey, approvalID string, approve bool) error
	SaveDraft(key SessionKey, draft string)

	ReconnectHost(ctx context.Context, hostID string) error
	// SetHostConnState updates a host's connection state; used by prototype controls
	// and tests to exercise offline, reconnecting, and auth-failure UX paths.
	SetHostConnState(hostID string, state ConnState, errMsg string) error

	Subscribe(fn func(Event)) (unsubscribe func())
}

// ConnStateSimulator is optionally implemented by mock clients that expose
// prototype disconnect/auth-error simulation controls in the UI.
type ConnStateSimulator interface {
	SupportsConnSimulation() bool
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
