package client

import (
	"context"
	"maps"
	"slices"

	"github.com/XGrin/Shoal/internal/protocol"
)

const EventOrganizationChanged EventKind = "organization_changed"

func (c *EngineClient) Organization(host string) protocol.Organization {
	c.mu.Lock()
	defer c.mu.Unlock()
	hc := c.hosts[host]
	if hc == nil {
		return protocol.Organization{}
	}
	o := hc.organization
	o.Agents = protocol.AgentPreferences(AgentPrefs(o.Agents).Clone())
	o.Pinned = slices.Clone(o.Pinned)
	o.Archived = slices.Clone(o.Archived)
	o.Groups = slices.Clone(o.Groups)
	for i, g := range o.Groups {
		o.Groups[i].Sessions = slices.Clone(g.Sessions)
	}
	o.Snoozed = maps.Clone(o.Snoozed)
	o.Unarchived = maps.Clone(o.Unarchived)
	o.ReadThrough = maps.Clone(o.ReadThrough)
	return o
}
func (c *EngineClient) SetOrganization(ctx context.Context, host string, o protocol.Organization) (protocol.Organization, error) {
	rpc, err := c.connectedRPC(host)
	if err != nil {
		return o, err
	}
	ctx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()
	var result protocol.Organization
	if err = rpc.Call(ctx, protocol.MethodOrganizationSet, o, &result); err != nil {
		return o, mapRPCError(err)
	}
	return result, nil
}

func (c *EngineClient) MarkRead(ctx context.Context, key SessionKey, seq int64) error {
	rpc, err := c.connectedRPC(key.HostID)
	if err != nil {
		return err
	}
	ctx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()
	var revision uint64
	return mapRPCError(rpc.Call(ctx, protocol.MethodOrganizationRead, protocol.ReadReceipt{SessionID: key.SessionID, Seq: seq}, &revision))
}
