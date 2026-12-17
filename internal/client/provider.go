package client

import (
	"context"
	"slices"
)

// RefreshProviders re-probes all registered Agent adapters on hostID and updates cached host capabilities.
func (c *EngineClient) RefreshProviders(ctx context.Context, hostID string) ([]ProviderCapability, error) {
	rpc, err := c.connectedRPC(hostID)
	if err != nil {
		return nil, err
	}
	raw, err := rpc.RefreshProviders(ctx)
	if err != nil {
		return nil, err
	}
	c.applyHostProviders(hostID, cloneProviders(raw))
	return raw, nil
}

// ConfigureProvider updates a provider's executable path override on hostID, persists it on the Engine,
// and immediately updates cached host capabilities.
func (c *EngineClient) ConfigureProvider(ctx context.Context, hostID string, provider Provider, binaryPath string) (ProviderCapability, error) {
	rpc, err := c.connectedRPC(hostID)
	if err != nil {
		return ProviderCapability{}, err
	}
	raw, err := rpc.ConfigureProvider(ctx, provider, binaryPath)
	if err != nil {
		return ProviderCapability{}, err
	}
	c.upsertHostProvider(hostID, raw)
	return raw, nil
}

// InstallProvider triggers the curated runtime installer for provider on hostID and updates cached host capabilities.
func (c *EngineClient) InstallProvider(ctx context.Context, hostID string, provider Provider) (ProviderCapability, error) {
	rpc, err := c.connectedRPC(hostID)
	if err != nil {
		return ProviderCapability{}, err
	}
	raw, err := rpc.InstallProvider(ctx, provider)
	if err != nil {
		return ProviderCapability{}, err
	}
	c.upsertHostProvider(hostID, raw)
	return raw, nil
}

func (c *EngineClient) applyHostProviders(hostID string, caps []ProviderCapability) {
	c.mu.Lock()
	hc, ok := c.hosts[hostID]
	if !ok {
		c.mu.Unlock()
		return
	}
	hc.host.Providers = caps
	hCopy := cloneHost(hc.host)
	c.mu.Unlock()
	c.emit(Event{Kind: EventHostChanged, HostID: hostID, Host: &hCopy})
}

func (c *EngineClient) upsertHostProvider(hostID string, cap ProviderCapability) {
	c.mu.Lock()
	hc, ok := c.hosts[hostID]
	if !ok {
		c.mu.Unlock()
		return
	}
	updated := false
	cap.PermissionModes = slices.Clone(cap.PermissionModes)
	cap.ModelCatalog = cap.ModelCatalog.Clone()
	next := hc.host.Providers
	for i := range next {
		if next[i].Provider == cap.Provider {
			next[i] = cap
			updated = true
			break
		}
	}
	if !updated {
		next = append(next, cap)
	}
	hc.host.Providers = next
	hCopy := cloneHost(hc.host)
	c.mu.Unlock()
	c.emit(Event{Kind: EventHostChanged, HostID: hostID, Host: &hCopy})
}
