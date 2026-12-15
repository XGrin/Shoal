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
	prefs := shell.agentPrefs.Get()
	if st := shell.organizations[id]; st != nil {
		return client.AgentPrefs(st.desired().Agents)
	}
	return prefs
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
		if g.Host == host || len(sessions) > 0 || g.Host == "" && len(g.Sessions) == 0 {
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
	for _, h := range a.hosts.Peek() {
		st := a.organizations[h.ID]
		if st == nil {
			continue
		}
		o := st.desired()
		addHostOrganization(&p, h.ID, o)
		if h.ID == a.settingsTargetHostPeek().ID {
			p.ArchiveAfterDays = o.ArchiveAfterDays
			prefs := client.AgentPrefs(o.Agents).Clone()
			if !reflect.DeepEqual(prefs, a.agentPrefs.Peek()) {
				a.agentPrefs.Set(prefs)
				for prov, sig := range a.providerEnableSigs {
					sig.Set(prefs.IsProviderEnabled(prov))
				}
				for key, sig := range a.modelEnableSigs {
					sig.Set(!prefs.DisabledModels[key])
				}
			}
		}
	}
	if !reflect.DeepEqual(p, a.sidebarPrefs.Peek()) {
		a.setSidebarPrefs(p)
	}
}

func hasOrganizationSettings(o protocol.Organization) bool {
	a := o.Agents
	return o.LastEdit != 0 || o.ArchiveAfterDays != 0 ||
		len(o.Groups)+len(o.Pinned)+len(o.Archived)+len(o.Snoozed)+len(o.Unarchived) > 0 ||
		len(a.DisabledProviders)+len(a.DisabledModels)+len(a.FavoriteModels)+len(a.CustomModels) > 0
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
	if st != nil && (st.done != nil || o.Revision < st.current.Revision || o.Revision == st.current.Revision && hasOrganizationSettings(o)) {
		return
	}
	if st == nil {
		st = &organizationState{}
		a.organizations[h.ID] = st
	}
	st.current = o
	// Receipts can advance the revision before the first sidebar import.
	// Preserve an existing layout even when its edit counter is unset.
	if !hasOrganizationSettings(o) {
		legacy := hostOrganization(a.legacySidebar, h.ID)
		if h.Kind == client.HostLocal {
			legacy.ArchiveAfterDays = a.legacySidebar.ArchiveAfterDays
			if a.getAgentPrefs != nil {
				prefs := a.getAgentPrefs()
				if !reflect.DeepEqual(prefs, client.DefaultAgentPrefs()) {
					legacy.Agents = protocol.AgentPreferences(prefs)
				}
			}
		} else {
			// Only import records explicitly associated with this remote host.
			legacy.Groups = slices.DeleteFunc(legacy.Groups, func(g protocol.SessionGroup) bool {
				return len(g.Sessions) == 0 && !slices.ContainsFunc(a.legacySidebar.Sections, func(s client.SidebarSection) bool { return s.Host == h.ID && s.Name == g.Name })
			})
		}
		// Deleted sessions can still be referenced by an older device preference file.
		live := map[string]bool{}
		for _, sess := range a.client.Sessions(h.ID, "") {
			live[sess.ID] = true
		}
		gone := func(id string) bool { return !live[id] }
		legacy.Archived = slices.DeleteFunc(legacy.Archived, gone)
		legacy.Pinned = slices.DeleteFunc(legacy.Pinned, gone)
		for i, g := range legacy.Groups {
			legacy.Groups[i].Sessions = slices.DeleteFunc(g.Sessions, gone)
		}
		for id := range legacy.Snoozed {
			if gone(id) {
				delete(legacy.Snoozed, id)
			}
		}
		for id := range legacy.Unarchived {
			if gone(id) {
				delete(legacy.Unarchived, id)
			}
		}
		if hasOrganizationSettings(legacy) {
			legacy.ReadThrough = o.ReadThrough
			a.writeOrganization(h.ID, st, legacy)
		}
	}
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
	for host, st := range a.organizations {
		old, next := hostOrganization(prev, host), hostOrganization(p, host)
		old.ArchiveAfterDays = st.current.ArchiveAfterDays
		next.ArchiveAfterDays = old.ArchiveAfterDays
		if host == a.settingsTargetHostPeek().ID && prev.ArchiveAfterDays != p.ArchiveAfterDays {
			next.ArchiveAfterDays = p.ArchiveAfterDays
		}
		if !reflect.DeepEqual(old, next) {
			next.ReadThrough = st.desired().ReadThrough
			next.Agents = st.desired().Agents
			a.writeOrganization(host, st, next)
		}
	}
}

func (a *App) markVisibleRead(key client.SessionKey, seq int64) {
	if seq <= 0 || !a.isSessionVisible(key) {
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

func (a *App) saveDeviceSidebar(p client.SidebarPrefs) error {
	if _, ok := a.client.(organizationClient); ok {
		p = deviceSidebar(p)
		// Retain the original import source on disk even if a device setting is
		// changed before the local Engine completes its first connection.
		old := a.legacySidebar
		p.ArchiveAfterDays = old.ArchiveAfterDays
		p.Archived, p.Pinned, p.Sections = old.Archived, old.Pinned, old.Sections
		p.Snoozed, p.Unarchived = old.Snoozed, old.Unarchived
	}
	return a.sidebarStore.SaveSidebar(p)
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
