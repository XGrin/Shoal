package ui

import (
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	myui "github.com/egoist/mygo/ui"
)

func (a *App) saveSidebar(p client.SidebarPrefs) {
	if a.sidebarStore == nil || a.ctx == nil {
		if err := a.sidebarStore.SaveSidebar(p); err != nil {
			a.setClientErr(err)
			return
		}
		a.sidebarPrefs.Set(p)
		return
	}
	a.sidebarPrefs.Set(p)
	if a.sidebarWrite != nil {
		a.sidebarPending = true
		return
	}
	a.writeSidebar(p)
}

// Serialize disk writes and coalesce intervening UI changes into the next snapshot.
func (a *App) writeSidebar(p client.SidebarPrefs) {
	done := make(chan error, 1)
	a.sidebarWrite = done
	ctx := a.ctx
	go func() {
		done <- a.sidebarStore.SaveSidebar(p)
		ctx.Post(func() {
			if a.sidebarWrite != done {
				return
			}
			err := <-done
			a.sidebarWrite = nil
			if err == nil {
				a.sidebarSaved = p
			}
			if a.sidebarPending {
				a.sidebarPending = false
				a.writeSidebar(a.sidebarPrefs.Peek())
				return
			}
			if err != nil {
				a.sidebarPrefs.Set(a.sidebarSaved)
				a.setClientErr(err)
			}
		})
	}()
}

func (a *App) flushSidebar() {
	if a.sidebarWrite == nil {
		return
	}
	err := <-a.sidebarWrite
	a.sidebarWrite = nil
	if a.sidebarPending {
		a.sidebarPending = false
		err = a.sidebarStore.SaveSidebar(a.sidebarPrefs.Peek())
	}
	if err != nil {
		a.setClientErr(err)
	}
}

func (a *App) forgetSidebarScope(host, workspace string) {
	p := a.sidebarPrefs.Peek()
	matches := func(k client.SidebarGroupKey) bool {
		return k.Host == host && (workspace == "" || k.Workspace == workspace)
	}
	if matches(p.Filter) {
		p.Filter = client.SidebarGroupKey{}
	}
	p.Folded = slices.DeleteFunc(slices.Clone(p.Folded), matches)
	if workspace == "" {
		gone := func(k client.SessionKey) bool { return k.HostID == host }
		p.Pinned = slices.DeleteFunc(slices.Clone(p.Pinned), gone)
		p.Archived = slices.DeleteFunc(slices.Clone(p.Archived), gone)
		p.Snoozed = slices.DeleteFunc(slices.Clone(p.Snoozed), func(v client.SidebarSnooze) bool { return gone(v.Key) })
		p.Sections = slices.Clone(p.Sections)
		for i, sec := range p.Sections {
			p.Sections[i].Sessions = slices.DeleteFunc(slices.Clone(sec.Sessions), gone)
		}
	}
	a.saveSidebar(p)
}

func withoutKey[T comparable](list []T, key T) []T {
	return slices.DeleteFunc(slices.Clone(list), func(v T) bool { return v == key })
}

func (a *App) removeSidebarPlacement(key client.SessionKey) {
	p := a.sidebarPrefs.Peek()
	if slices.Contains(p.Pinned, key) || slices.Contains(p.Archived, key) || slices.ContainsFunc(p.Sections, func(sec client.SidebarSection) bool { return slices.Contains(sec.Sessions, key) }) || slices.ContainsFunc(p.Snoozed, func(v client.SidebarSnooze) bool { return v.Key == key }) {
		a.placeSession(key, "")
	}
}

func (a *App) placeSession(key client.SessionKey, section string) {
	p := a.sidebarPrefs.Peek()
	p.Snoozed = withoutSnooze(p.Snoozed, key)
	p.Sections = detachSection(p.Sections, key)
	p.Pinned = withoutKey(p.Pinned, key)
	p.Archived = withoutKey(p.Archived, key)
	switch section {
	case "pinned":
		p.Pinned = append([]client.SessionKey{key}, p.Pinned...)
	case "archived":
		p.Archived = append(p.Archived, key)
	}
	a.saveSidebar(p)
}

func sidebarBusy(sess client.Session, subs int) bool {
	return isSubagentActive(sess.State) || sess.State == client.SessionWaitingSubagents || subs > 0
}

type sidebarView struct {
	prefs             client.SidebarPrefs
	cp                copySet
	lang              Lang
	names             map[string]string
	ws                map[client.SidebarGroupKey]client.Workspace
	subs              map[client.SessionKey]int
	groups            []sidebarGroup
	archive, sleeping []client.Session
}

func buildSidebar(hosts []client.Host, workspaces map[string][]client.Workspace, sessions map[string][]client.Session, p client.SidebarPrefs, lang Lang, now time.Time) sidebarView {
	v := sidebarView{prefs: p, lang: lang, cp: stringsFor(lang), names: map[string]string{}, ws: map[client.SidebarGroupKey]client.Workspace{}, subs: map[client.SessionKey]int{}}
	for _, h := range hosts {
		v.names[h.ID] = h.Name
		for _, ws := range workspaces[h.ID] {
			v.ws[client.SidebarGroupKey{Host: h.ID, Workspace: ws.ID}] = ws
		}
	}
	_, valid := v.ws[p.Filter]
	filter := p.ShowFilter && valid
	pins := sidebarGroup{key: client.SidebarGroupKey{Section: "pinned"}, name: sidePinned[lang]}
	order := map[client.SessionKey]int{}
	for i, k := range p.Pinned {
		order[k] = i
	}
	archived := map[client.SessionKey]bool{}
	for _, k := range p.Archived {
		archived[k] = true
	}
	snoozed := map[client.SessionKey]bool{}
	for _, item := range p.Snoozed {
		if item.Until.After(now) {
			snoozed[item.Key] = true
		}
	}
	sections := map[client.SessionKey]int{}
	for i, sec := range p.Sections {
		v.groups = append(v.groups, sidebarGroup{key: client.SidebarGroupKey{Section: "custom:" + sec.Name}, name: sec.Name})
		for _, k := range sec.Sessions {
			sections[k] = i
		}
	}
	var flat []client.Session
	for _, h := range hosts {
		top, counts := partitionSidebarSessions(sessions[h.ID])
		regular := top[:0]
		for _, sess := range top {
			if filter && (h.ID != p.Filter.Host || sess.WorkspaceID != p.Filter.Workspace) {
				continue
			}
			key := sess.Key()
			v.subs[key] = counts[sess.ID]
			busy := sidebarBusy(sess, counts[sess.ID])
			idx, custom := sections[key]
			_, pinned := order[key]
			switch {
			case snoozed[key] && !busy:
				v.sleeping = append(v.sleeping, sess)
			case archived[key] && !busy:
				if p.ShowArchived {
					v.archive = append(v.archive, sess)
				}
			case pinned:
				pins.sessions = append(pins.sessions, sess)
			case custom:
				v.groups[idx].sessions = append(v.groups[idx].sessions, sess)
			case p.Recent && p.HideDevice:
				flat = append(flat, sess)
			default:
				regular = append(regular, sess)
			}
		}
		if p.Recent {
			if len(regular) > 0 {
				v.groups = append(v.groups, sidebarGroup{key: client.SidebarGroupKey{Host: h.ID}, sessions: regular})
			}
			continue
		}
		groups := sidebarGroups(h.ID, workspaces[h.ID], regular, sideChats[lang])
		if p.ShowEmpty {
			seen := map[string]bool{}
			for _, g := range groups {
				seen[g.key.Workspace] = true
			}
			for _, ws := range workspaces[h.ID] {
				k := client.SidebarGroupKey{Host: h.ID, Workspace: ws.ID}
				if !seen[ws.ID] && (!filter || p.Filter == k) {
					groups = append(groups, sidebarGroup{key: k, name: ws.Name})
				}
			}
		}
		v.groups = append(v.groups, groups...)
	}
	if len(flat) > 0 {
		v.groups = append(v.groups, sidebarGroup{sessions: flat})
	}
	compare := func(a, b client.Session) int {
		if p.ByCreated {
			return b.CreatedAt.Compare(a.CreatedAt)
		}
		if p.ByTitle {
			return strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title))
		}
		return b.UpdatedAt.Compare(a.UpdatedAt)
	}
	for _, g := range v.groups {
		slices.SortStableFunc(g.sessions, compare)
	}
	slices.SortStableFunc(v.archive, compare)
	slices.SortStableFunc(v.sleeping, compare)
	if len(pins.sessions) > 0 {
		slices.SortStableFunc(pins.sessions, func(a, b client.Session) int { return order[a.Key()] - order[b.Key()] })
		v.groups = append([]sidebarGroup{pins}, v.groups...)
	}
	return v
}

func (a *App) placementMenu(m *myui.Menu, sess client.Session, busy bool, lang Lang) {
	key := sess.Key()
	p := a.sidebarPrefs.Peek()
	archived := slices.Contains(p.Archived, key)
	if idx := slices.Index(p.Pinned, key); idx >= 0 {
		m.Item(sideUnpin[lang]).Icon(sidebarIcons[icPin]).OnClick(func() { a.placeSession(key, "") })
		for _, step := range []int{-1, 1} {
			label := sideMoveUp[lang]
			if step > 0 {
				label = sideMoveDown[lang]
			}
			for j := idx + step; j >= 0 && j < len(p.Pinned); j += step {
				if p.Pinned[j].HostID != key.HostID {
					continue
				}
				m.Item(label).OnClick(func() {
					a.movePin(key, p.Pinned[j])
				})
				break
			}
		}
	} else {
		m.Item(sidePin[lang]).Icon(sidebarIcons[icPin]).Trailing("⇧⌘P").OnClick(func() { a.placeSession(key, "pinned") })
	}
	if len(p.Sections) > 0 {
		m.Submenu(sideMoveToSection[lang], func(sub *myui.Menu) {
			for _, sec := range p.Sections {
				sub.Item(sec.Name).Checked(slices.Contains(sec.Sessions, key)).OnClick(func() { a.assignSection(key, sec.Name) })
			}
			sub.Item(sideRemoveFromSection[lang]).OnClick(func() { a.assignSection(key, "") })
		})
	}
	a.sidebarCopyMenu(m, sess, lang, busy || archived)
	m.Separator()
	if archived {
		m.Item(sideUnarchive[lang]).Icon(sidebarIcons[icArchive]).OnClick(func() { a.placeSession(key, "") })
		return
	}
	m.Item(sideArchive[lang]).Icon(sidebarIcons[icArchive]).Disabled(busy).OnClick(func() { a.placeSession(key, "archived") })
}

// Move to the target's position without changing the order of other hosts' pins.
func (a *App) movePin(source, target client.SessionKey) {
	if source == target || source.HostID != target.HostID {
		return
	}
	p := a.sidebarPrefs.Peek()
	from, at := slices.Index(p.Pinned, source), slices.Index(p.Pinned, target)
	if at < 0 {
		return
	}

	p.Snoozed = withoutSnooze(p.Snoozed, source)
	p.Sections = detachSection(p.Sections, source)
	p.Pinned = withoutKey(p.Pinned, source)
	p.Archived = withoutKey(p.Archived, source)

	after := from >= 0 && from < at
	at = slices.Index(p.Pinned, target)
	if after {
		at++
	}
	p.Pinned = slices.Insert(p.Pinned, at, source)
	a.saveSidebar(p)
}

func detachSection(sections []client.SidebarSection, key client.SessionKey) []client.SidebarSection {
	out := slices.Clone(sections)
	for i, sec := range out {
		if slices.Contains(sec.Sessions, key) {
			out[i].Sessions = withoutKey(sec.Sessions, key)
		}
	}
	return out
}

func (a *App) assignSection(key client.SessionKey, name string) {
	p := a.sidebarPrefs.Peek()
	p.Sections = detachSection(p.Sections, key)
	if name != "" {
		idx := slices.IndexFunc(p.Sections, func(s client.SidebarSection) bool { return s.Name == name })
		if idx < 0 {
			return
		}
		p.Snoozed = withoutSnooze(p.Snoozed, key)
		p.Sections[idx].Sessions = append(slices.Clone(p.Sections[idx].Sessions), key)
		p.Archived = withoutKey(p.Archived, key)
		p.Pinned = withoutKey(p.Pinned, key)
	}
	a.saveSidebar(p)
}

func withoutSnooze(list []client.SidebarSnooze, key client.SessionKey) []client.SidebarSnooze {
	return slices.DeleteFunc(slices.Clone(list), func(v client.SidebarSnooze) bool { return v.Key == key })
}
