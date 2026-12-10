package client

import "context"

// Client defines the UI-facing contract of Shoal's Client Core.
// Views depend only on this interface so Phase 1 mock data can be swapped for
// the real Engine transport in Phase 3 without rewriting UI components.
type Client interface {
	Hosts() []Host
	Workspaces(hostID string) []Workspace
	Sessions(hostID, workspaceID string) []Session
	SessionDetail(key SessionKey) (Session, []Item, []DiffFile, error)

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
