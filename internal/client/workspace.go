package client

import (
	"context"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

func (c *EngineClient) Workspaces(hostID string) []Workspace {
	c.mu.Lock()
	defer c.mu.Unlock()
	hc, ok := c.hosts[hostID]
	if !ok {
		return nil
	}
	out := make([]Workspace, 0, len(hc.workspaceOrder))
	for _, id := range hc.workspaceOrder {
		if ws, ok := hc.workspaces[id]; ok {
			out = append(out, ws)
		}
	}
	return out
}

func (c *EngineClient) AddWorkspace(ctx context.Context, hostID, name, rootPath string) (Workspace, error) {
	rpc, err := c.connectedRPC(hostID)
	if err != nil {
		return Workspace{}, err
	}
	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()

	pws, err := rpc.AddWorkspace(callCtx, protocol.WorkspaceAddParams{
		Name:     name,
		RootPath: rootPath,
	})
	if err != nil {
		return Workspace{}, mapRPCError(err)
	}

	wss, listErr := rpc.ListWorkspaces(callCtx)
	c.mu.Lock()
	hc, ok := c.hosts[hostID]
	var hCopy Host
	if ok {
		if listErr == nil {
			c.replaceWorkspacesLocked(hc, wss)
		} else {
			c.upsertWorkspaceLocked(hc, convertProtocolWorkspace(hostID, pws))
		}
		hCopy = cloneHost(hc.host)
	}
	c.mu.Unlock()

	if ok {
		c.emit(Event{Kind: EventHostChanged, HostID: hostID, Host: &hCopy})
	}
	return convertProtocolWorkspace(hostID, pws), nil
}

func (c *EngineClient) RenameWorkspace(ctx context.Context, hostID, workspaceID, name string) (Workspace, error) {
	return c.updateWorkspace(ctx, hostID, protocol.WorkspaceUpdateParams{
		WorkspaceID: workspaceID,
		Name:        &name,
	})
}

func (c *EngineClient) SetWorkspaceIcon(ctx context.Context, hostID, workspaceID, icon string) (Workspace, error) {
	return c.updateWorkspace(ctx, hostID, protocol.WorkspaceUpdateParams{
		WorkspaceID: workspaceID,
		Icon:        &icon,
	})
}

func (c *EngineClient) SetWorkspacePiTrust(ctx context.Context, hostID, workspaceID string, trust protocol.ProjectTrust) (Workspace, error) {
	return c.updateWorkspace(ctx, hostID, protocol.WorkspaceUpdateParams{
		WorkspaceID: workspaceID,
		PiTrust:     &trust,
	})
}

func (c *EngineClient) ProjectTrustCheck(ctx context.Context, hostID string, params protocol.ProjectTrustCheckParams) (protocol.ProjectTrustStatus, error) {
	rpc, err := c.connectedRPC(hostID)
	if err != nil {
		return protocol.ProjectTrustStatus{}, err
	}
	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()
	var st protocol.ProjectTrustStatus
	if err := rpc.Call(callCtx, protocol.MethodProjectTrustCheck, params, &st); err != nil {
		return protocol.ProjectTrustStatus{}, mapRPCError(err)
	}
	return st, nil
}

func (c *EngineClient) updateWorkspace(ctx context.Context, hostID string, params protocol.WorkspaceUpdateParams) (Workspace, error) {
	rpc, err := c.connectedRPC(hostID)
	if err != nil {
		return Workspace{}, err
	}
	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()

	pws, err := rpc.UpdateWorkspace(callCtx, params)
	if err != nil {
		return Workspace{}, mapRPCError(err)
	}
	wss, listErr := rpc.ListWorkspaces(callCtx)

	c.mu.Lock()
	hc, ok := c.hosts[hostID]
	var hCopy Host
	ws := convertProtocolWorkspace(hostID, pws)
	if ok {
		if listErr == nil {
			c.replaceWorkspacesLocked(hc, wss)
		} else if _, exists := hc.workspaces[params.WorkspaceID]; exists {
			c.upsertWorkspaceLocked(hc, ws)
		}
		hCopy = cloneHost(hc.host)
	}
	c.mu.Unlock()

	if ok {
		c.emit(Event{Kind: EventHostChanged, HostID: hostID, Host: &hCopy})
	}
	return ws, nil
}

func (c *EngineClient) RemoveWorkspace(ctx context.Context, hostID, workspaceID string) error {
	rpc, err := c.connectedRPC(hostID)
	if err != nil {
		return err
	}
	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()

	if err := rpc.RemoveWorkspace(callCtx, workspaceID); err != nil {
		return mapRPCError(err)
	}
	wss, listErr := rpc.ListWorkspaces(callCtx)

	c.mu.Lock()
	hc, ok := c.hosts[hostID]
	var hCopy Host
	if ok {
		if listErr == nil {
			c.replaceWorkspacesLocked(hc, wss)
		} else {
			c.removeWorkspaceLocked(hc, workspaceID)
		}
		hCopy = cloneHost(hc.host)
	}
	c.mu.Unlock()

	if ok {
		c.emit(Event{Kind: EventHostChanged, HostID: hostID, Host: &hCopy})
	}
	return nil
}

func (c *EngineClient) Worktrees(ctx context.Context, hostID, workspaceID string) ([]Worktree, error) {
	rpc, err := c.connectedRPC(hostID)
	if err != nil {
		return nil, err
	}
	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()
	var trees []protocol.Worktree
	if err := rpc.Call(callCtx, protocol.MethodWorkspaceWorktrees, map[string]string{"workspace_id": workspaceID}, &trees); err != nil {
		return nil, mapRPCError(err)
	}
	out := make([]Worktree, len(trees))
	for i, tree := range trees {
		out[i] = Worktree{
			Head:           tree.Head,
			Repository:     tree.Repository,
			Path:           tree.Path,
			Branch:         tree.Branch,
			Branches:       tree.Branches,
			RemoteBranches: tree.RemoteBranches,
		}
	}
	return out, nil
}

func toClientCleanupSettings(in protocol.WorktreeCleanupSettings) WorktreeCleanupSettings {
	return WorktreeCleanupSettings{
		DeleteOnSessionDelete: in.DeleteOnSessionDelete,
		DeleteMerged:          in.DeleteMerged,
		DeleteInactive:        in.DeleteInactive,
		InactiveDays:          in.InactiveDays,
		KeepDirtyWorktrees:    in.KeepDirtyWorktrees,
	}
}

func toProtocolCleanupSettings(in WorktreeCleanupSettings) protocol.WorktreeCleanupSettings {
	return protocol.WorktreeCleanupSettings{
		DeleteOnSessionDelete: in.DeleteOnSessionDelete,
		DeleteMerged:          in.DeleteMerged,
		DeleteInactive:        in.DeleteInactive,
		InactiveDays:          in.InactiveDays,
		KeepDirtyWorktrees:    in.KeepDirtyWorktrees,
	}
}

func (c *EngineClient) WorktreeCleanupSettings(ctx context.Context, hostID string) (WorktreeCleanupSettings, error) {
	rpc, err := c.connectedRPC(hostID)
	if err != nil {
		return WorktreeCleanupSettings{}, err
	}
	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()
	var out protocol.WorktreeCleanupSettings
	if err := rpc.Call(callCtx, protocol.MethodWorktreeCleanupGet, nil, &out); err != nil {
		return WorktreeCleanupSettings{}, mapRPCError(err)
	}
	return toClientCleanupSettings(out), nil
}

func (c *EngineClient) SetWorktreeCleanupSettings(ctx context.Context, hostID string, settings WorktreeCleanupSettings) (WorktreeCleanupSettings, error) {
	rpc, err := c.connectedRPC(hostID)
	if err != nil {
		return WorktreeCleanupSettings{}, err
	}
	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()
	var out protocol.WorktreeCleanupSettings
	if err := rpc.Call(callCtx, protocol.MethodWorktreeCleanupSet, toProtocolCleanupSettings(settings), &out); err != nil {
		return WorktreeCleanupSettings{}, mapRPCError(err)
	}
	return toClientCleanupSettings(out), nil
}

func (c *EngineClient) RunWorktreeCleanup(ctx context.Context, hostID string) (WorktreeCleanupResult, error) {
	rpc, err := c.connectedRPC(hostID)
	if err != nil {
		return WorktreeCleanupResult{}, err
	}
	callCtx, cancel := withDefaultTimeout(ctx, 2*time.Minute)
	defer cancel()
	var out protocol.WorktreeCleanupResult
	if err := rpc.Call(callCtx, protocol.MethodWorktreeCleanupRun, nil, &out); err != nil {
		return WorktreeCleanupResult{}, mapRPCError(err)
	}
	return WorktreeCleanupResult{
		Removed:       out.Removed,
		SkippedDirty:  out.SkippedDirty,
		SkippedActive: out.SkippedActive,
	}, nil
}

func mergeWorktreeSetup(existing, incoming *protocol.WorktreeSetup) *protocol.WorktreeSetup {
	if incoming == nil {
		return existing.Clone()
	}
	if existing != nil && incoming.Revision < existing.Revision {
		return existing.Clone()
	}
	return incoming.Clone()
}

func (c *EngineClient) WorkspaceWorktreeSettings(ctx context.Context, hostID, workspaceID string) (protocol.WorkspaceWorktreeSettingsResult, error) {
	rpc, err := c.connectedRPC(hostID)
	if err != nil {
		return protocol.WorkspaceWorktreeSettingsResult{}, err
	}
	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()
	var out protocol.WorkspaceWorktreeSettingsResult
	if err := rpc.Call(callCtx, protocol.MethodWorkspaceWorktreeSettingsGet, protocol.WorkspaceWorktreeSettingsGetParams{
		WorkspaceID: workspaceID,
	}, &out); err != nil {
		return protocol.WorkspaceWorktreeSettingsResult{}, mapRPCError(err)
	}
	return out, nil
}

func (c *EngineClient) SetWorkspaceWorktreeSettings(ctx context.Context, hostID, workspaceID string, settings protocol.WorkspaceWorktreeSettings) (protocol.WorkspaceWorktreeSettingsResult, error) {
	rpc, err := c.connectedRPC(hostID)
	if err != nil {
		return protocol.WorkspaceWorktreeSettingsResult{}, err
	}
	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()
	var out protocol.WorkspaceWorktreeSettingsResult
	if err := rpc.Call(callCtx, protocol.MethodWorkspaceWorktreeSettingsSet, protocol.WorkspaceWorktreeSettingsSetParams{
		WorkspaceID: workspaceID,
		Settings:    settings,
	}, &out); err != nil {
		return protocol.WorkspaceWorktreeSettingsResult{}, mapRPCError(err)
	}
	c.mu.Lock()
	if hc, ok := c.hosts[hostID]; ok {
		if ws, exists := hc.workspaces[workspaceID]; exists {
			ws.DefaultWorktreeMode = out.Settings.DefaultWorkspace
			hc.workspaces[workspaceID] = ws
		}
	}
	c.mu.Unlock()
	return out, nil
}

func (c *EngineClient) RetryWorktreeSetup(ctx context.Context, key SessionKey) (protocol.WorktreeSetup, error) {
	rpc, err := c.connectedRPC(key.HostID)
	if err != nil {
		return protocol.WorktreeSetup{}, err
	}
	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()
	var out protocol.WorktreeSetup
	if err := rpc.Call(callCtx, protocol.MethodWorktreeSetupRetry, protocol.WorktreeSetupActionParams{
		SessionID: key.SessionID,
	}, &out); err != nil {
		return protocol.WorktreeSetup{}, mapRPCError(err)
	}
	c.applyWorktreeSetupResult(key, out)
	return out, nil
}

func (c *EngineClient) SkipWorktreeSetup(ctx context.Context, key SessionKey) (protocol.WorktreeSetup, error) {
	rpc, err := c.connectedRPC(key.HostID)
	if err != nil {
		return protocol.WorktreeSetup{}, err
	}
	callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()
	var out protocol.WorktreeSetup
	if err := rpc.Call(callCtx, protocol.MethodWorktreeSetupSkip, protocol.WorktreeSetupActionParams{
		SessionID: key.SessionID,
	}, &out); err != nil {
		return protocol.WorktreeSetup{}, mapRPCError(err)
	}
	c.applyWorktreeSetupResult(key, out)
	return out, nil
}

func (c *EngineClient) applyWorktreeSetupResult(key SessionKey, setup protocol.WorktreeSetup) {
	c.mu.Lock()
	var sCopy *Session
	if hc, ok := c.hosts[key.HostID]; ok {
		if sc, ok := hc.sessions[key.SessionID]; ok {
			sc.session.WorktreeSetup = mergeWorktreeSetup(sc.session.WorktreeSetup, &setup)
			cp := sc.session
			cp.Plan = sc.session.Plan.Clone()
			cp.WorktreeSetup = sc.session.WorktreeSetup.Clone()
			sCopy = &cp
		}
	}
	c.mu.Unlock()
	if sCopy != nil {
		c.emit(Event{Kind: EventSessionUpdated, HostID: key.HostID, SessionID: key.SessionID, Session: sCopy})
	}
}

func (c *EngineClient) replaceWorkspacesLocked(hc *hostConn, list []protocol.Workspace) {
	hc.workspaces = make(map[string]Workspace, len(list))
	hc.workspaceOrder = make([]string, 0, len(list))
	for _, pws := range list {
		ws := convertProtocolWorkspace(hc.host.ID, pws)
		hc.workspaces[ws.ID] = ws
		hc.workspaceOrder = append(hc.workspaceOrder, ws.ID)
	}
}

// upsertWorkspaceLocked updates a workspace in place and moves it to the front
// to match ListWorkspaces' updated_at DESC ordering.
func (c *EngineClient) upsertWorkspaceLocked(hc *hostConn, ws Workspace) {
	next := make([]string, 0, len(hc.workspaceOrder)+1)
	next = append(next, ws.ID)
	for _, id := range hc.workspaceOrder {
		if id != ws.ID {
			next = append(next, id)
		}
	}
	hc.workspaceOrder = next
	hc.workspaces[ws.ID] = ws
}

func (c *EngineClient) removeWorkspaceLocked(hc *hostConn, workspaceID string) bool {
	_, existed := hc.workspaces[workspaceID]
	delete(hc.workspaces, workspaceID)
	if len(hc.workspaceOrder) > 0 {
		next := hc.workspaceOrder[:0]
		for _, id := range hc.workspaceOrder {
			if id != workspaceID {
				next = append(next, id)
			}
		}
		hc.workspaceOrder = next
	}
	return existed
}
