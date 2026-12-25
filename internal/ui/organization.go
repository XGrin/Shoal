package ui

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
)

type organizationClient interface {
	MarkRead(context.Context, client.SessionKey, int64) error
	Organization(string) protocol.Organization
	SetOrganization(context.Context, string, protocol.Organization) (protocol.Organization, error)
}

type organizationResult struct {
	value protocol.Organization
	err   error
}
type organizationState struct {
	agents       *myui.Signal[client.AgentPrefs]
	cancel       context.CancelFunc
	pendingReads map[string]int64
	current      protocol.Organization
	done         chan organizationResult
	queued       *protocol.Organization
}

func (st *organizationState) desired() protocol.Organization {
	if st.queued != nil {
		return *st.queued
	}
	return st.current
}

func (a *App) agentsForHost(id string) client.AgentPrefs {
	shell := a.shellApp()
	if st := shell.organizations[id]; st != nil {
		if st.agents != nil {
			return st.agents.Get()
		}
		return client.AgentPrefs(st.desired().Agents)
	}
	if _, ok := shell.client.(organizationClient); ok {
		return client.AgentPrefs{}
	}
	return shell.agentPrefs.Get()
}

func (a *App) agentsForHostPeek(id string) client.AgentPrefs {
	shell := a.shellApp()
	if st := shell.organizations[id]; st != nil {
		if st.agents != nil {
			return st.agents.Peek()
		}
		return client.AgentPrefs(st.desired().Agents)
	}
	if _, ok := shell.client.(organizationClient); ok {
		return client.AgentPrefs{}
	}
	return shell.agentPrefs.Peek()
}

func deviceSidebar(p client.SidebarPrefs) client.SidebarPrefs {
	p.ArchiveAfterDays = 0
	p.Pinned = nil
	p.Archived = nil
	p.Sections = nil
	p.Snoozed = nil
	p.Unarchived = nil
	return p
}

func hostOrganization(p client.SidebarPrefs, host string) protocol.Organization {
	ids := func(keys []client.SessionKey) []string {
		var out []string
		for _, k := range keys {
			if k.HostID == host {
				out = append(out, k.SessionID)
			}
		}
		return out
	}
	o := protocol.Organization{Pinned: ids(p.Pinned), Archived: ids(p.Archived)}
	for _, g := range p.Sections {
		sessions := ids(g.Sessions)
		if g.Host == host {
			o.Groups = append(o.Groups, protocol.SessionGroup{Name: g.Name, Sessions: sessions})
		}
	}
	for _, s := range p.Snoozed {
		if s.Key.HostID == host {
			if o.Snoozed == nil {
				o.Snoozed = map[string]time.Time{}
			}
			o.Snoozed[s.Key.SessionID] = s.Until
		}
	}
	for _, s := range p.Unarchived {
		if s.Key.HostID == host {
			if o.Unarchived == nil {
				o.Unarchived = map[string]time.Time{}
			}
			o.Unarchived[s.Key.SessionID] = s.At
		}
	}
	return o
}

func addHostOrganization(p *client.SidebarPrefs, host string, o protocol.Organization) {
	key := func(id string) client.SessionKey { return client.SessionKey{HostID: host, SessionID: id} }
	for _, id := range o.Pinned {
		p.Pinned = append(p.Pinned, key(id))
	}
	for _, id := range o.Archived {
		p.Archived = append(p.Archived, key(id))
	}
	for _, g := range o.Groups {
		sec := client.SidebarSection{Name: g.Name, Host: host}
		for _, id := range g.Sessions {
			sec.Sessions = append(sec.Sessions, key(id))
		}
		p.Sections = append(p.Sections, sec)
	}
	for _, id := range slices.Sorted(maps.Keys(o.Snoozed)) {
		p.Snoozed = append(p.Snoozed, client.SidebarSnooze{Key: key(id), Until: o.Snoozed[id]})
	}
	for _, id := range slices.Sorted(maps.Keys(o.Unarchived)) {
		p.Unarchived = append(p.Unarchived, client.SidebarUnarchived{Key: key(id), At: o.Unarchived[id]})
	}
}

func (a *App) projectOrganizations() {
	p := deviceSidebar(a.sidebarPrefs.Peek())
	settings := a.settingsTargetHostPeek().ID
	prefs := client.DefaultAgentPrefs()
	for _, h := range a.hosts.Peek() {
		st := a.organizations[h.ID]
		if st == nil {
			continue
		}
		o := st.desired()
		addHostOrganization(&p, h.ID, o)
		// A composer may watch a different Engine than the settings page.
		agents := client.AgentPrefs(o.Agents)
		if st.agents == nil {
			st.agents = myui.NewSignalFunc(agents, nil)
		} else if !reflect.DeepEqual(agents, st.agents.Peek()) {
			st.agents.Set(agents)
		}
		if h.ID == settings {
			p.ArchiveAfterDays = o.ArchiveAfterDays
			prefs = agents.Clone()
		}
	}
	if !reflect.DeepEqual(prefs, a.agentPrefs.Peek()) {
		a.agentPrefs.Set(prefs)
		for prov, sig := range a.providerEnableSigs {
			sig.Set(prefs.IsProviderEnabled(prov))
		}
		for key, sig := range a.modelEnableSigs {
			sig.Set(!prefs.DisabledModels[key])
		}
	}
	if !reflect.DeepEqual(p, a.sidebarPrefs.Peek()) {
		a.setSidebarPrefs(p)
	}
}

func (a *App) syncOrganization(h client.Host) {
	c, ok := a.client.(organizationClient)
	if !ok || a.lane != nil || h.ConnState != client.ConnConnected {
		return
	}
	if a.organizations == nil {
		a.organizations = map[string]*organizationState{}
	}
	st := a.organizations[h.ID]
	o := c.Organization(h.ID)
	if st != nil && (st.done != nil || o.Revision <= st.current.Revision) {
		return
	}
	if st == nil {
		st = &organizationState{}
		a.organizations[h.ID] = st
	}
	st.current = o
	a.projectOrganizations()
}

func (a *App) writeOrganization(host string, st *organizationState, o protocol.Organization) {
	if st.done != nil {
		st.queued = &o
		return
	}
	c := a.client.(organizationClient)
	o.Revision = st.current.Revision
	st.current = o

	done := make(chan organizationResult, 1)
	st.done = done
	writeCtx, cancel := context.WithCancel(context.Background())
	st.cancel = cancel
	ctx := a.ctx
	go func() {
		defer cancel()
		result, err := c.SetOrganization(writeCtx, host, o)
		done <- organizationResult{result, err}
		ctx.Post(func() {
			if a.organizations[host] != st || st.done != done {
				return
			}
			st.done = nil
			queued := st.queued
			st.queued = nil
			latest := c.Organization(host)
			if err != nil {
				st.current = latest
				a.setClientErr(err)
			} else {
				st.current = result
				if queued != nil {
					a.writeOrganization(host, st, *queued)
				} else if latest.Revision > result.Revision {
					st.current = latest
				}
			}
			a.projectOrganizations()
		})
	}()
}

func (a *App) saveOrganizations(p client.SidebarPrefs) {
	prev := a.sidebarPrefs.Peek()
	settings := a.settingsTargetHostPeek().ID
	for host, st := range a.organizations {
		old, next := hostOrganization(prev, host), hostOrganization(p, host)
		desired := st.desired()
		old.ArchiveAfterDays = desired.ArchiveAfterDays
		next.ArchiveAfterDays = old.ArchiveAfterDays
		if host == settings && prev.ArchiveAfterDays != p.ArchiveAfterDays {
			next.ArchiveAfterDays = p.ArchiveAfterDays
		}
		if !reflect.DeepEqual(old, next) {
			next.ReadThrough = desired.ReadThrough
			next.Agents = desired.Agents
			a.writeOrganization(host, st, next)
		}
	}
}

func (a *App) markVisibleRead(key client.SessionKey, seq int64) {
	if a.ctx == nil || seq <= 0 || !a.isSessionVisible(key) {
		return
	}
	shell := a.shellApp()
	if shell.hostByIDPeek(key.HostID).ConnState != client.ConnConnected {
		return
	}
	st := shell.organizations[key.HostID]
	if st == nil {
		return
	}
	id := key.SessionID
	if st.current.ReadThrough[id] >= seq || st.pendingReads[id] >= seq {
		return
	}
	if st.pendingReads == nil {
		st.pendingReads = map[string]int64{}
	}
	busy := st.pendingReads[id] > 0
	st.pendingReads[id] = seq
	if busy {
		return
	}
	ctx := shell.ctx
	c := shell.client.(organizationClient)
	go func() {
		err := c.MarkRead(context.Background(), key, seq)
		ctx.Post(func() {
			if shell.organizations[key.HostID] != st {
				return
			}
			latest := st.pendingReads[id]
			delete(st.pendingReads, id)
			if err != nil {
				if !errors.Is(err, client.ErrHostOffline) && shell.hostByIDPeek(key.HostID).ConnState == client.ConnConnected {
					shell.setClientErr(err)
				}
				return
			}
			// A successful reply may arrive before the host broadcast.
			st.current.ReadThrough = maps.Clone(st.current.ReadThrough)
			if st.current.ReadThrough == nil {
				st.current.ReadThrough = map[string]int64{}
			}
			st.current.ReadThrough[id] = max(seq, st.current.ReadThrough[id])
			if latest > seq {
				a.markVisibleRead(key, latest)
			}
		})
	}()
}

// Flush the final coalesced edit even when the window closes before the RPC callback runs.
func (a *App) flushOrganizations() {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	for host, st := range a.organizations {
		if st.done == nil {
			continue
		}
		var r organizationResult
		select {
		case r = <-st.done:
		case <-ctx.Done():
			st.cancel()
			r.err = ctx.Err()
		}
		st.done = nil
		if r.err == nil && st.queued != nil {
			next := *st.queued
			next.Revision = r.value.Revision
			_, r.err = a.client.(organizationClient).SetOrganization(ctx, host, next)
		}
		if r.err != nil {
			slog.Warn("could not flush sidebar changes", "error", r.err)
		}
	}
}
