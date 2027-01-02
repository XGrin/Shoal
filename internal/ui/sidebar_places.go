package ui

import (
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	myui "github.com/egoist/mygo/ui"
)

func (a *App) setSidebarPrefs(p client.SidebarPrefs) {
	a.sidebarPrefs.Set(p)
	if a.activityRecentSig != nil && a.activityRecentSig.Peek() != p.Recent {
		a.activityRecentSig.Set(p.Recent)
	}
	if a.activityWorkingSig != nil && a.activityWorkingSig.Peek() != p.WorkingShelf {
		a.activityWorkingSig.Set(p.WorkingShelf)
	}
}

func (a *App) saveSidebar(p client.SidebarPrefs) {
	if _, ok := a.client.(organizationClient); ok {
		a.saveOrganizations(p)
		if reflect.DeepEqual(deviceSidebar(p), deviceSidebar(a.sidebarPrefs.Peek())) {
			a.setSidebarPrefs(p)
			a.projectOrganizations()
			return
		}
	}
	if a.sidebarStore == nil || a.ctx == nil {
		if err := a.sidebarStore.SaveSidebar(p); err != nil {
			a.setClientErr(err)
			return
		}
		a.setSidebarPrefs(p)
		return
	}
	a.setSidebarPrefs(p)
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
				a.setSidebarPrefs(a.sidebarSaved)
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
	if workspace == "" && p.HostFilter == host {
		p.HostFilter = ""
	}
	p.Folded = slices.DeleteFunc(slices.Clone(p.Folded), matches)
	if workspace == "" {
		gone := func(k client.SessionKey) bool { return k.HostID == host }
		p.Pinned = slices.DeleteFunc(slices.Clone(p.Pinned), gone)
		p.Archived = slices.DeleteFunc(slices.Clone(p.Archived), gone)
		p.Snoozed = slices.DeleteFunc(slices.Clone(p.Snoozed), func(v client.SidebarSnooze) bool { return gone(v.Key) })
		p.Unarchived = slices.DeleteFunc(slices.Clone(p.Unarchived), func(v client.SidebarUnarchived) bool { return gone(v.Key) })
		p.ReadAt = slices.DeleteFunc(slices.Clone(p.ReadAt), func(v client.SidebarRead) bool { return gone(v.Key) })
		p.Unread = slices.DeleteFunc(slices.Clone(p.Unread), gone)
		p.Sections = slices.DeleteFunc(slices.Clone(p.Sections), func(sec client.SidebarSection) bool { return sec.Host == host })
		for i, sec := range p.Sections {
			p.Sections[i].Sessions = slices.DeleteFunc(slices.Clone(sec.Sessions), gone)
		}
	}
	a.saveSidebar(p)
}

func withoutKey[T comparable](list []T, key T) []T {
	return slices.DeleteFunc(slices.Clone(list), func(v T) bool { return v == key })
}

func withoutUnarchived(list []client.SidebarUnarchived, key client.SessionKey) []client.SidebarUnarchived {
	return slices.DeleteFunc(slices.Clone(list), func(v client.SidebarUnarchived) bool { return v.Key == key })
}

func withoutReadAt(list []client.SidebarRead, key client.SessionKey) []client.SidebarRead {
	return slices.DeleteFunc(slices.Clone(list), func(v client.SidebarRead) bool { return v.Key == key })
}

func withReadAt(list []client.SidebarRead, key client.SessionKey, at time.Time) []client.SidebarRead {
	out := slices.Clone(list)
	for i := range out {
		if out[i].Key == key {
			out[i].At = at
			return out
		}
	}
	return append(out, client.SidebarRead{Key: key, At: at})
}

func sessionLatestCompletedAt(sess client.Session) time.Time {
	var latest time.Time
	for _, tm := range sess.TurnTimings {
		if tm.CompletedAt.After(latest) {
			latest = tm.CompletedAt
		}
	}
	return latest
}

func sidebarReadAt(p client.SidebarPrefs, key client.SessionKey) time.Time {
	for _, item := range p.ReadAt {
		if item.Key == key {
			return item.At
		}
	}
	return time.Time{}
}

func sessionIsUnread(p client.SidebarPrefs, sess client.Session) bool {
	if sess.ID == "" || sess.ParentSessionID != "" {
		return false
	}
	key := sess.Key()
	if slices.Contains(p.Unread, key) {
		return true
	}
	completedAt := sessionLatestCompletedAt(sess)
	if completedAt.IsZero() {
		return false
	}
	return completedAt.After(sidebarReadAt(p, key))
}

func (a *App) isUnread(sess client.Session) bool {
	return sessionIsUnread(a.sidebarPrefs.Get(), sess)
}

func (a *App) isUnreadPeek(sess client.Session) bool {
	return sessionIsUnread(a.sidebarPrefs.Peek(), sess)
}

func (a *App) isWindowForeground() bool {
	if a.isAppActive != nil && !a.isAppActive() {
		return false
	}
	if a.ctx == nil {
		return true
	}
	return myui.Untrack(a.ctx.WindowActive().Get) && !myui.Untrack(a.ctx.WindowHidden().Get)
}

func (a *App) isSessionForegroundVisible(key client.SessionKey) bool {
	if a.lane != nil || a.ctx == nil {
		return false
	}
	return a.isSessionVisible(key) && a.isWindowForeground()
}

func (a *App) markSessionRead(key client.SessionKey, sess client.Session) {
	if a.lane != nil || key.HostID == "" || key.SessionID == "" {
		return
	}
	if sess.ParentSessionID != "" {
		return
	}
	completedAt := sessionLatestCompletedAt(sess)
	if listed, ok := findSessionInList(a.sessionsByH.Peek()[key.HostID], key.SessionID); ok {
		if listed.ParentSessionID != "" {
			return
		}
		if t := sessionLatestCompletedAt(listed); t.After(completedAt) {
			completedAt = t
		}
	}
	p := a.sidebarPrefs.Peek()
	wasUnread := slices.Contains(p.Unread, key)
	prevReadAt := sidebarReadAt(p, key)
	if !wasUnread && (completedAt.IsZero() || !completedAt.After(prevReadAt)) {
		return
	}
	at := time.Now()
	if completedAt.After(at) {
		at = completedAt
	}
	p.Unread = withoutKey(p.Unread, key)
	if !completedAt.IsZero() || at.After(prevReadAt) {
		p.ReadAt = withReadAt(p.ReadAt, key, at)
	}
	a.saveSidebar(p)
}

func (a *App) markVisibleSessionRead() {
	key := a.activeKey.Peek()
	if !a.isSessionForegroundVisible(key) {
		return
	}
	a.markSessionRead(key, a.activeSess.Peek())
}

func (a *App) markSessionUnread(key client.SessionKey) {
	if a.lane != nil || key.HostID == "" || key.SessionID == "" {
		return
	}
	p := a.sidebarPrefs.Peek()
	hasUnread := slices.Contains(p.Unread, key)
	hasReadAt := slices.ContainsFunc(p.ReadAt, func(item client.SidebarRead) bool { return item.Key == key })
	if hasUnread && !hasReadAt {
		return
	}
	if !hasUnread {
		p.Unread = append(slices.Clone(p.Unread), key)
	}
	if hasReadAt {
		p.ReadAt = withoutReadAt(p.ReadAt, key)
	}
	a.saveSidebar(p)
}

func (a *App) markAllSessionsRead() {
	p := a.sidebarPrefs.Peek()
	now := time.Now()
	count := 0
	readAt := slices.Clone(p.ReadAt)
	for _, list := range a.sessionsByH.Peek() {
		for _, sess := range list {
			if sess.ParentSessionID != "" || !sessionIsUnread(p, sess) {
				continue
			}
			count++
			at := now
			if completedAt := sessionLatestCompletedAt(sess); completedAt.After(at) {
				at = completedAt
			}
			readAt = withReadAt(readAt, sess.Key(), at)
		}
	}
	if count > 0 || len(p.Unread) > 0 {
		p.ReadAt = readAt
		p.Unread = nil
		a.saveSidebar(p)
	}
	kind := "info"
	if count > 0 {
		kind = "success"
	}
	a.notifyToast(markedAllReadToast(a.lang.Peek(), count), kind)
}

func (a *App) clearSessionReadState(key client.SessionKey) {
	p := a.sidebarPrefs.Peek()
	hasUnread := slices.Contains(p.Unread, key)
	hasReadAt := slices.ContainsFunc(p.ReadAt, func(item client.SidebarRead) bool { return item.Key == key })
	if !hasUnread && !hasReadAt {
		return
	}
	p.Unread = withoutKey(p.Unread, key)
	p.ReadAt = withoutReadAt(p.ReadAt, key)
	a.saveSidebar(p)
}

func (a *App) sessionReadAction(sess client.Session, lang Lang) pickerAction {
	key := sess.Key()
	if a.isUnreadPeek(sess) {
		return pickerAction{label: sideMarkRead[lang], icon: icDone, run: func() { a.markSessionRead(key, sess) }}
	}
	return pickerAction{label: sideMarkUnread[lang], icon: icUnreadDot, run: func() { a.markSessionUnread(key) }}
}

func (a *App) removeSidebarPlacement(key client.SessionKey) {
	p := a.sidebarPrefs.Peek()
	if slices.Contains(p.Pinned, key) || slices.Contains(p.Archived, key) || slices.ContainsFunc(p.Sections, func(sec client.SidebarSection) bool { return slices.Contains(sec.Sessions, key) }) || slices.ContainsFunc(p.Snoozed, func(v client.SidebarSnooze) bool { return v.Key == key }) || slices.ContainsFunc(p.Unarchived, func(v client.SidebarUnarchived) bool { return v.Key == key }) || slices.Contains(p.Unread, key) || slices.ContainsFunc(p.ReadAt, func(v client.SidebarRead) bool { return v.Key == key }) {
		p.Snoozed = withoutSnooze(p.Snoozed, key)
		p.Sections = detachSection(p.Sections, key)
		p.Pinned = withoutKey(p.Pinned, key)
		p.Archived = withoutKey(p.Archived, key)
		p.Unarchived = withoutUnarchived(p.Unarchived, key)
		p.Unread = withoutKey(p.Unread, key)
		p.ReadAt = withoutReadAt(p.ReadAt, key)
		a.saveSidebar(p)
	}
}

func (a *App) placeSession(key client.SessionKey, section string) {
	p := a.sidebarPrefs.Peek()
	wasArchived := slices.Contains(p.Archived, key)
	p.Snoozed = withoutSnooze(p.Snoozed, key)
	p.Sections = detachSection(p.Sections, key)
	p.Pinned = withoutKey(p.Pinned, key)
	p.Archived = withoutKey(p.Archived, key)
	p.Unarchived = withoutUnarchived(p.Unarchived, key)
	switch section {
	case "pinned":
		p.Pinned = append([]client.SessionKey{key}, p.Pinned...)
	case "archived":
		a.clearSessionRename(key)
		p.Archived = append(p.Archived, key)
	default:
		if wasArchived {
			p.Unarchived = append(p.Unarchived, client.SidebarUnarchived{Key: key, At: time.Now()})
		}
	}
	a.saveSidebar(p)
}

func sidebarNeedsUser(sess client.Session, childNeedsApproval bool) bool {
	return sess.State == client.SessionWaitingApproval || sess.State == client.SessionError || childNeedsApproval
}

func sidebarWorking(sess client.Session, subs int, childNeedsApproval bool) bool {
	return !sidebarNeedsUser(sess, childNeedsApproval) && (sess.State == client.SessionRunning || sess.State == client.SessionWaitingSubagents || subs > 0)
}

// groupCounts is what a group header summarizes: each session counts once per
// attention kind, from the same judgements its row shows.
type groupCounts struct {
	needs, working, unread, drafts int
}

// groupSummaryKeys counts a group's own sessions by reading each session's reactive signal.
func (a *App) groupSummaryKeys(keys []client.SessionKey) groupCounts {
	var c groupCounts
	for _, key := range keys {
		d := a.sidebarSessionSignal(key).Get()
		sess := d.session
		switch {
		case sidebarNeedsUser(sess, d.needsApproval):
			c.needs++
		case sidebarWorking(sess, d.subs, d.needsApproval):
			c.working++
		}
		if a.isUnread(sess) {
			c.unread++
		}
		if a.hasDraft(key) {
			c.drafts++
		}
	}
	return c
}

type sidebarSessionData struct {
	session       client.Session
	subs          int
	needsApproval bool
}

func sidebarSessionDataEqual(a, b sidebarSessionData) bool {
	return a.subs == b.subs && a.needsApproval == b.needsApproval && sessionEqual(a.session, b.session)
}

func computeSessionChildState(hostSessions []client.Session, parentID string) (subs int, needsApproval bool) {
	for _, child := range hostSessions {
		if child.ParentSessionID != parentID {
			continue
		}
		if isSubagentActive(child.State) {
			subs++
		}
		if child.State == client.SessionWaitingApproval {
			needsApproval = true
		}
	}
	return subs, needsApproval
}

func (a *App) sidebarSessionSignal(key client.SessionKey) *myui.Signal[sidebarSessionData] {
	if a.sidebarSessions == nil {
		a.sidebarSessions = make(map[client.SessionKey]*myui.Signal[sidebarSessionData])
	}
	if sig, ok := a.sidebarSessions[key]; ok {
		return sig
	}
	var initData sidebarSessionData
	hostSessions := a.sessionsByH.Peek()[key.HostID]
	if sess, ok := findSessionInList(hostSessions, key.SessionID); ok {
		subs, needsApproval := computeSessionChildState(hostSessions, sess.ID)
		initData = sidebarSessionData{session: sess, subs: subs, needsApproval: needsApproval}
	}
	sig := myui.NewSignalFunc(initData, sidebarSessionDataEqual)
	a.sidebarSessions[key] = sig
	return sig
}

func (a *App) setSidebarSessionData(key client.SessionKey, data sidebarSessionData) {
	if a.sidebarSessions == nil {
		a.sidebarSessions = make(map[client.SessionKey]*myui.Signal[sidebarSessionData])
	}
	if sig, ok := a.sidebarSessions[key]; ok {
		sig.Set(data)
		return
	}
	a.sidebarSessions[key] = myui.NewSignalFunc(data, sidebarSessionDataEqual)
}

func (a *App) updateSidebarSessionSignal(hostSessions []client.Session, sess client.Session, prevParentID string) {
	key := sess.Key()
	if sess.ParentSessionID == "" {
		var subs int
		var needsApproval bool
		if sig, ok := a.sidebarSessions[key]; ok {
			cur := sig.Peek()
			subs, needsApproval = cur.subs, cur.needsApproval
		} else {
			subs, needsApproval = computeSessionChildState(hostSessions, sess.ID)
		}
		a.setSidebarSessionData(key, sidebarSessionData{
			session:       sess,
			subs:          subs,
			needsApproval: needsApproval,
		})
	} else {
		parentKey := client.SessionKey{HostID: sess.HostID, SessionID: sess.ParentSessionID}
		if parent, ok := findSessionInList(hostSessions, sess.ParentSessionID); ok {
			subs, needsApproval := computeSessionChildState(hostSessions, parent.ID)
			a.setSidebarSessionData(parentKey, sidebarSessionData{
				session:       parent,
				subs:          subs,
				needsApproval: needsApproval,
			})
		}
	}
	if prevParentID != "" && prevParentID != sess.ParentSessionID {
		oldParentKey := client.SessionKey{HostID: sess.HostID, SessionID: prevParentID}
		if parent, ok := findSessionInList(hostSessions, prevParentID); ok {
			subs, needsApproval := computeSessionChildState(hostSessions, parent.ID)
			a.setSidebarSessionData(oldParentKey, sidebarSessionData{
				session:       parent,
				subs:          subs,
				needsApproval: needsApproval,
			})
		}
	}
}

func (a *App) syncAllSidebarSessions(sessMap map[string][]client.Session) {
	if a.sidebarSessions == nil {
		a.sidebarSessions = make(map[client.SessionKey]*myui.Signal[sidebarSessionData])
	}
	live := make(map[client.SessionKey]struct{})
	for _, list := range sessMap {
		top, counts := partitionSidebarSessions(list)
		needsApproval := parentNeedsApprovalMap(list)
		for _, sess := range top {
			key := sess.Key()
			live[key] = struct{}{}
			a.setSidebarSessionData(key, sidebarSessionData{
				session:       sess,
				subs:          counts[sess.ID],
				needsApproval: needsApproval[sess.ID],
			})
		}
	}
	for key := range a.sidebarSessions {
		if _, ok := live[key]; !ok {
			delete(a.sidebarSessions, key)
		}
	}
}

type sidebarGroupLayout struct {
	key      client.SidebarGroupKey
	name     string
	sessions []client.SessionKey
}

type sidebarLayout struct {
	slideDuration              time.Duration
	prefs                      client.SidebarPrefs
	lang                       Lang
	multiHost                  bool
	names                      map[string]string
	hostKinds                  map[string]client.HostKind
	ws                         map[client.SidebarGroupKey]client.Workspace
	topGroups                  []sidebarGroupLayout
	mainGroups                 []sidebarGroupLayout
	working, archive, sleeping []client.SessionKey
}

func sessionKeysOf(list []client.Session) []client.SessionKey {
	if len(list) == 0 {
		return nil
	}
	out := make([]client.SessionKey, len(list))
	for i, s := range list {
		out[i] = s.Key()
	}
	return out
}

func toSidebarGroupLayout(g sidebarGroup) sidebarGroupLayout {
	return sidebarGroupLayout{
		key:      g.key,
		name:     g.name,
		sessions: sessionKeysOf(g.sessions),
	}
}

func toSidebarLayout(v sidebarView) sidebarLayout {
	l := sidebarLayout{
		slideDuration: v.slideDuration,
		prefs:         v.prefs,
		lang:          v.lang,
		multiHost:     v.multiHost,
		names:         v.names,
		hostKinds:     v.hostKinds,
		ws:            v.ws,
		working:       sessionKeysOf(v.working),
		archive:       sessionKeysOf(v.archive),
		sleeping:      sessionKeysOf(v.sleeping),
	}
	i := 0
	for i < len(v.groups) && (v.groups[i].key.Section == "pinned" || strings.HasPrefix(v.groups[i].key.Section, "custom:")) {
		l.topGroups = append(l.topGroups, toSidebarGroupLayout(v.groups[i]))
		i++
	}
	if i < len(v.groups) {
		l.mainGroups = make([]sidebarGroupLayout, 0, len(v.groups)-i)
		for ; i < len(v.groups); i++ {
			l.mainGroups = append(l.mainGroups, toSidebarGroupLayout(v.groups[i]))
		}
	}
	return l
}

func sidebarGroupLayoutEqual(a, b sidebarGroupLayout) bool {
	return a.key == b.key &&
		a.name == b.name &&
		slices.Equal(a.sessions, b.sessions)
}

func sidebarLayoutEqual(a, b sidebarLayout) bool {
	return a.lang == b.lang &&
		a.multiHost == b.multiHost &&
		reflect.DeepEqual(a.prefs, b.prefs) &&
		maps.Equal(a.names, b.names) &&
		maps.Equal(a.hostKinds, b.hostKinds) &&
		maps.Equal(a.ws, b.ws) &&
		slices.EqualFunc(a.topGroups, b.topGroups, sidebarGroupLayoutEqual) &&
		slices.EqualFunc(a.mainGroups, b.mainGroups, sidebarGroupLayoutEqual) &&
		slices.Equal(a.working, b.working) &&
		slices.Equal(a.archive, b.archive) &&
		slices.Equal(a.sleeping, b.sleeping)
}

func findGroupLayout(groups []sidebarGroupLayout, key client.SidebarGroupKey) (sidebarGroupLayout, bool) {
	for _, g := range groups {
		if g.key == key {
			return g, true
		}
	}
	return sidebarGroupLayout{}, false
}

func parentNeedsApprovalMap(sessions []client.Session) map[string]bool {
	var out map[string]bool
	for _, sess := range sessions {
		if sess.ParentSessionID != "" && sess.State == client.SessionWaitingApproval {
			if out == nil {
				out = make(map[string]bool)
			}
			out[sess.ParentSessionID] = true
		}
	}
	return out
}

func sidebarBusy(sess client.Session, subs int) bool {
	return isSubagentActive(sess.State) || sess.State == client.SessionWaitingSubagents || subs > 0
}

// sweepAutoArchive moves idle non-pinned, non-open, non-working, non-snoozed, non-attention sessions
// into Archived when Activity mode and ArchiveAfterDays > 0 are enabled (matching Zeron).
func (a *App) sweepAutoArchive(now time.Time) bool {
	if _, ok := a.client.(organizationClient); ok {
		return false
	}
	p := a.sidebarPrefs.Peek()
	if !p.Recent || p.ArchiveAfterDays <= 0 {
		return false
	}
	hosts := a.hosts.Peek()
	byHost := a.sessionsByH.Peek()
	cutoff := now.AddDate(0, 0, -p.ArchiveAfterDays)

	pinned := make(map[client.SessionKey]bool, len(p.Pinned))
	for _, k := range p.Pinned {
		pinned[k] = true
	}
	archived := make(map[client.SessionKey]bool, len(p.Archived))
	for _, k := range p.Archived {
		archived[k] = true
	}
	snoozed := make(map[client.SessionKey]bool, len(p.Snoozed))
	for _, s := range p.Snoozed {
		if s.Until.After(now) {
			snoozed[s.Key] = true
		}
	}
	unarchivedAt := make(map[client.SessionKey]time.Time, len(p.Unarchived))
	for _, u := range p.Unarchived {
		if u.At.After(unarchivedAt[u.Key]) {
			unarchivedAt[u.Key] = u.At
		}
	}
	openKey := a.activeKey.Peek()
	if parentID := a.activeSess.Peek().ParentSessionID; parentID != "" && openKey.HostID != "" {
		openKey = client.SessionKey{HostID: openKey.HostID, SessionID: parentID}
	}

	present := make(map[client.SessionKey]bool)
	connectedHosts := make(map[string]bool, len(hosts))
	changed := false
	for _, h := range hosts {
		if h.ConnState == client.ConnConnected {
			connectedHosts[h.ID] = true
		}
		top, counts := partitionSidebarSessions(byHost[h.ID])
		needsApproval := parentNeedsApprovalMap(byHost[h.ID])
		for _, sess := range top {
			key := sess.Key()
			present[key] = true
			if pinned[key] || archived[key] || key == openKey || snoozed[key] {
				continue
			}
			childApproval := needsApproval[sess.ID]
			if sidebarNeedsUser(sess, childApproval) || sidebarWorking(sess, counts[sess.ID], childApproval) {
				continue
			}
			idleSince := sess.UpdatedAt
			if ua := unarchivedAt[key]; ua.After(idleSince) {
				idleSince = ua
			}
			if !idleSince.IsZero() && idleSince.Before(cutoff) {
				p.Archived = append(slices.Clone(p.Archived), key)
				p.Sections = detachSection(p.Sections, key)
				p.Unarchived = withoutUnarchived(p.Unarchived, key)
				archived[key] = true
				changed = true
			}
		}
	}
	if len(p.Unarchived) > 0 {
		pruned := slices.DeleteFunc(slices.Clone(p.Unarchived), func(u client.SidebarUnarchived) bool {
			return archived[u.Key] || (connectedHosts[u.Key.HostID] && !present[u.Key])
		})
		if len(pruned) != len(p.Unarchived) {
			p.Unarchived = pruned
			changed = true
		}
	}
	if changed {
		a.saveSidebar(p)
	}
	return changed
}

func sidebarRowStatus(sess client.Session, subs int, childNeedsApproval bool) client.SessionState {
	switch {
	case sess.State == client.SessionWaitingApproval || childNeedsApproval:
		return client.SessionWaitingApproval
	case sess.State == client.SessionError || worktreeSetupFailed(sess):
		return client.SessionError
	case sess.State == client.SessionWaitingSubagents:
		return client.SessionWaitingSubagents
	case sess.State == client.SessionRunning || worktreeSetupRunning(sess) || subs > 0:
		return client.SessionRunning
	default:
		return client.SessionIdle
	}
}

type sidebarSubtitleInput struct {
	section        string
	inProjectGroup bool
	prefs          client.SidebarPrefs
	session        client.Session
	ws             client.Workspace
	lang           Lang
}

// sidebarRowMeta holds structured, deduplicated metadata lines for a non-compact
// sidebar session row. Device origin is controlled by the sidebar device switcher
// rather than repeated as text in each row, leaving full line width for project
// and branch/worktree information.
type sidebarRowMeta struct {
	project       string
	branch        string
	worktreeSetup string
}

// computeSidebarRowMeta computes deduplicated non-compact metadata lines for a
// sidebar session row. Inside a project group, only incremental info (branch or
// worktree setup status) is returned; cross-project lists keep project on its
// own line and branch/worktree on the next line according to visibility toggles.
func computeSidebarRowMeta(in sidebarSubtitleInput) sidebarRowMeta {
	wtRunning := worktreeSetupRunning(in.session)
	if in.inProjectGroup {
		if wtRunning {
			return sidebarRowMeta{worktreeSetup: wtSetupSidebarSubtitle[in.lang]}
		}
		if !in.prefs.HideBranch && in.session.Branch != "" {
			return sidebarRowMeta{branch: in.session.Branch}
		}
		return sidebarRowMeta{}
	}
	var m sidebarRowMeta
	if in.ws.Name != "" && !in.prefs.HideProject {
		m.project = in.ws.Name
	}
	if wtRunning {
		m.worktreeSetup = wtSetupSidebarSubtitle[in.lang]
	} else if !in.prefs.HideBranch && in.session.Branch != "" {
		m.branch = in.session.Branch
	}
	return m
}

type sidebarView struct {
	slideDuration              time.Duration
	prefs                      client.SidebarPrefs
	cp                         copySet
	lang                       Lang
	multiHost                  bool
	names                      map[string]string
	hostKinds                  map[string]client.HostKind
	ws                         map[client.SidebarGroupKey]client.Workspace
	subs                       map[client.SessionKey]int
	needsApproval              map[client.SessionKey]bool
	groups                     []sidebarGroup
	working, archive, sleeping []client.Session
}

func activeSidebarHostFilter(hosts []client.Host, hostFilter string) string {
	if hostFilter == "" {
		return ""
	}
	for _, h := range hosts {
		if h.ID == hostFilter {
			return hostFilter
		}
	}
	return ""
}

func buildSidebar(hosts []client.Host, workspaces map[string][]client.Workspace, sessions map[string][]client.Session, p client.SidebarPrefs, lang Lang, now time.Time) sidebarView {
	hostFilter := activeSidebarHostFilter(hosts, p.HostFilter)
	v := sidebarView{
		prefs:         p,
		lang:          lang,
		cp:            stringsFor(lang),
		multiHost:     len(hosts) > 1 && hostFilter == "",
		names:         map[string]string{},
		hostKinds:     map[string]client.HostKind{},
		ws:            map[client.SidebarGroupKey]client.Workspace{},
		subs:          map[client.SessionKey]int{},
		needsApproval: map[client.SessionKey]bool{},
	}
	for _, h := range hosts {
		v.names[h.ID] = h.Name
		v.hostKinds[h.ID] = h.Kind
		for _, ws := range workspaces[h.ID] {
			v.ws[client.SidebarGroupKey{Host: h.ID, Workspace: ws.ID}] = ws
		}
	}
	_, valid := v.ws[p.Filter]
	filter := p.ShowFilter && valid && (hostFilter == "" || p.Filter.Host == hostFilter)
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
	if !p.Recent {
		for _, sec := range p.Sections {
			if hostFilter != "" && sec.Host != "" && sec.Host != hostFilter {
				continue
			}
			idx := len(v.groups)
			v.groups = append(v.groups, sidebarGroup{key: sectionKey(sec.Host, sec.Name), name: sec.Name})
			for _, k := range sec.Sessions {
				if (sec.Host == "" || sec.Host == k.HostID) && (hostFilter == "" || k.HostID == hostFilter) {
					sections[k] = idx
				}
			}
		}
	}
	var flat []client.Session
	for _, h := range hosts {
		if hostFilter != "" && h.ID != hostFilter {
			continue
		}
		top, counts := partitionSidebarSessions(sessions[h.ID])
		needsApproval := parentNeedsApprovalMap(sessions[h.ID])
		regular := top[:0]
		for _, sess := range top {
			if filter && (h.ID != p.Filter.Host || sess.WorkspaceID != p.Filter.Workspace) {
				continue
			}
			key := sess.Key()
			v.subs[key] = counts[sess.ID]
			childApproval := needsApproval[sess.ID]
			if childApproval {
				v.needsApproval[key] = true
			}
			needsUser := sidebarNeedsUser(sess, childApproval)
			working := sidebarWorking(sess, counts[sess.ID], childApproval)
			busy := sidebarBusy(sess, counts[sess.ID])
			idx, custom := sections[key]
			_, pinned := order[key]
			switch {
			case snoozed[key] && !busy && !needsUser:
				v.sleeping = append(v.sleeping, sess)
			case archived[key] && !busy:
				if p.Recent || p.ShowArchived {
					v.archive = append(v.archive, sess)
				}
			case pinned:
				pins.sessions = append(pins.sessions, sess)
			case p.Recent && p.WorkingShelf && working:
				v.working = append(v.working, sess)
			case custom:
				v.groups[idx].sessions = append(v.groups[idx].sessions, sess)
			case p.Recent || p.SkipProject:
				flat = append(flat, sess)
			default:
				regular = append(regular, sess)
			}
		}
		if p.Recent || p.SkipProject {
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
		if !p.Recent && p.ByCreated {
			return b.CreatedAt.Compare(a.CreatedAt)
		}
		if !p.Recent && p.ByTitle {
			return strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title))
		}
		return b.UpdatedAt.Compare(a.UpdatedAt)
	}
	for _, g := range v.groups {
		slices.SortStableFunc(g.sessions, compare)
	}
	slices.SortStableFunc(v.working, compare)
	slices.SortStableFunc(v.archive, compare)
	slices.SortStableFunc(v.sleeping, compare)
	if len(pins.sessions) > 0 {
		slices.SortStableFunc(pins.sessions, func(a, b client.Session) int { return order[a.Key()] - order[b.Key()] })
		v.groups = append([]sidebarGroup{pins}, v.groups...)
	}
	return v
}

func (a *App) sessionActions(sess client.Session, busy, needsUser bool, lang Lang) []pickerAction {
	key := sess.Key()
	p := a.sidebarPrefs.Peek()
	archived := slices.Contains(p.Archived, key)
	var actions []pickerAction
	if a.canRegenerateSessionTitle(sess) {
		regenerating := a.sessionRegeneratingTitlePeek(key)
		label := sideRegenerateTitle[lang]
		if regenerating {
			label = sideRegeneratingTitle[lang]
		}
		actions = append(actions, pickerAction{
			label:    label,
			icon:     icSparkles,
			disabled: a.regenerateTitleBlockedPeek(sess, busy),
			run:      func() { a.regenerateSessionTitle(sess) },
		})
	}
	if idx := slices.Index(p.Pinned, key); idx >= 0 {
		actions = append(actions, pickerAction{label: sideUnpin[lang], icon: icPin, run: func() { a.placeSession(key, "") }})
		for _, step := range []int{-1, 1} {
			label := sideMoveUp[lang]
			if step > 0 {
				label = sideMoveDown[lang]
			}
			for j := idx + step; j >= 0 && j < len(p.Pinned); j += step {
				if p.Pinned[j].HostID == key.HostID {
					target := p.Pinned[j]
					actions = append(actions, pickerAction{label: label, run: func() { a.movePin(key, target) }})
					break
				}
			}
		}
	} else {
		actions = append(actions, pickerAction{label: sidePin[lang], icon: icPin, shortcut: a.effectiveShortcutKeycapsPeek(shortcutPinSession), run: func() { a.placeSession(key, "pinned") }})
	}
	if !p.Recent {
		now := time.Now()
		var sectionChildren []pickerAction
		for _, sec := range p.Sections {
			if sec.Host != key.HostID {
				continue
			}
			secName := sec.Name
			inThis := activeInSidebarSection(p, key, secName, now)
			sectionChildren = append(sectionChildren, pickerAction{
				label:    secName,
				disabled: inThis,
				run:      func() { a.assignSection(key, secName) },
			})
		}
		if inSidebarSection(p, key) {
			sectionChildren = append(sectionChildren, pickerAction{
				label: sideMoveToMainList[lang],
				run:   func() { a.returnSessionToMain(key) },
			})
		}
		if len(sectionChildren) > 0 {
			actions = append(actions, pickerAction{
				label:    sideMoveToSection[lang],
				icon:     icFolder,
				children: sectionChildren,
			})
		}
	}
	actions = append(actions, a.sessionReadAction(sess, lang))
	if canForkSession(sess) {
		actions = append(actions, pickerAction{
			label:    sideForkSession[lang],
			icon:     icGitBranch,
			disabled: busy || a.forkBlockedPeek(sess),
			run:      func() { a.forkSession(sess, a.isMobileViewportPeek()) },
		})
	}
	copyText := func(text string) {
		a.ctx.Clipboard().SetText(text)
		a.notifyToast(a.strPeek().Copied, "success")
	}
	copyAction := pickerAction{label: sideCopy[lang], icon: icCopy}
	appendCopyEntry := func(zh, en, value string) {
		if value == "" {
			return
		}
		copyAction.children = append(copyAction.children, pickerAction{
			label: [2]string{zh, en}[lang],
			run:   func() { copyText(value) },
		})
	}
	appendCopyEntry("标题", "Title", sess.Title)
	appendCopyEntry("会话 ID", "Session ID", sess.ID)
	copyAction.children = append(copyAction.children, resumeCommandAction(sess, lang, copyText))
	appendCopyEntry("会话链接", "Chat link", sessionLink(key, sess.Title))
	appendCopyEntry("工作目录", "Working directory", sess.CWD)
	snooze := pickerAction{label: sideSnooze[lang], icon: icMoon, disabled: busy || archived || needsUser}
	for i, d := range []time.Duration{time.Hour, 4 * time.Hour, 24 * time.Hour, 7 * 24 * time.Hour} {
		label := [2][]string{{"1 小时", "4 小时", "1 天", "1 周"}, {"1 hour", "4 hours", "1 day", "1 week"}}[lang][i]
		snooze.children = append(snooze.children, pickerAction{label: label, run: func() { a.snooze(key, time.Now().Add(d)) }})
	}
	actions = append(actions, copyAction, snooze, pickerAction{})
	if archived {
		return append(actions, pickerAction{label: sideUnarchive[lang], icon: icArchive, run: func() { a.placeSession(key, "") }})
	}
	return append(actions, pickerAction{label: sideArchive[lang], icon: icArchive, run: func() { a.archiveSession(sess) }})
}

// resumeCommand builds the CLI command to continue a session in its provider's
// own terminal interface. Provider mapping lives here alone.
func resumeCommand(provider client.Provider, id string) (string, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", false
	}
	arg := quoteShellArg(id)
	switch provider {
	case client.ProviderCodex:
		return "codex resume " + arg, true
	case client.ProviderClaude:
		return "claude --resume " + arg, true
	case client.ProviderPi:
		return "pi --session " + arg, true
	default:
		return "", false
	}
}

func quoteShellArg(s string) string {
	safe := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '/' || c == ':' || c == '@' || c == '+' || c == '=') {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func resumeCommandAction(sess client.Session, lang Lang, copyText func(string)) pickerAction {
	act := pickerAction{label: sideResumeCommand[lang]}
	if cmd, ok := resumeCommand(sess.Provider, sess.ProviderSessionID); ok {
		act.run = func() { copyText(cmd) }
		return act
	}
	act.disabled = true
	return act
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

func inSidebarSection(p client.SidebarPrefs, key client.SessionKey) bool {
	return slices.ContainsFunc(p.Sections, func(sec client.SidebarSection) bool { return slices.Contains(sec.Sessions, key) })
}

func activeInSidebarSection(p client.SidebarPrefs, key client.SessionKey, name string, now time.Time) bool {
	idx := sectionIndex(p.Sections, key.HostID, name)
	if idx < 0 {
		return false
	}
	return slices.Contains(p.Sections[idx].Sessions, key) &&
		!slices.Contains(p.Pinned, key) &&
		!slices.Contains(p.Archived, key) &&
		!slices.ContainsFunc(p.Snoozed, func(v client.SidebarSnooze) bool { return v.Key == key && v.Until.After(now) })
}

// returnSessionToMain handles dropping a session onto the main sidebar list (or empty space below it),
// returning sectioned, pinned, archived, or snoozed sessions to their regular group and revealing them.
func (a *App) returnSessionToMain(key client.SessionKey) {
	p := a.sidebarPrefs.Peek()
	now := time.Now()
	inSection := !p.Recent && inSidebarSection(p, key)
	inPinned := slices.Contains(p.Pinned, key)
	inArchived := slices.Contains(p.Archived, key)
	inSnoozed := slices.ContainsFunc(p.Snoozed, func(v client.SidebarSnooze) bool { return v.Key == key && v.Until.After(now) })
	if !inSection && !inPinned && !inArchived && !inSnoozed {
		return
	}
	if inPinned || inArchived || inSnoozed {
		a.placeSession(key, "")
	} else {
		a.assignSection(key, "")
	}
	a.revealSessionInSidebar(key)
}

func (a *App) assignSection(key client.SessionKey, name string) {
	p := a.sidebarPrefs.Peek()
	if name != "" {
		idx := sectionIndex(p.Sections, key.HostID, name)
		if idx < 0 {
			return
		}
		if activeInSidebarSection(p, key, name, time.Now()) {
			return
		}
		p.Sections = detachSection(p.Sections, key)
		p.Snoozed = withoutSnooze(p.Snoozed, key)
		p.Sections[idx].Sessions = append(slices.Clone(p.Sections[idx].Sessions), key)
		p.Archived = withoutKey(p.Archived, key)
		p.Pinned = withoutKey(p.Pinned, key)
	} else {
		p.Sections = detachSection(p.Sections, key)
	}
	a.saveSidebar(p)
}

func withoutSnooze(list []client.SidebarSnooze, key client.SessionKey) []client.SidebarSnooze {
	return slices.DeleteFunc(slices.Clone(list), func(v client.SidebarSnooze) bool { return v.Key == key })
}

func sidebarMainHeadingID(p client.SidebarPrefs) string {
	switch {
	case p.Recent:
		return "activity"
	case p.SkipProject:
		return "sessions"
	default:
		return "projects"
	}
}

func findSessionInList(list []client.Session, id string) (client.Session, bool) {
	for _, sess := range list {
		if sess.ID == id {
			return sess, true
		}
	}
	return client.Session{}, false
}

func findSessionFoldPath(g sidebarGroup, target client.SessionKey) ([]client.SidebarGroupKey, bool) {
	if slices.ContainsFunc(g.sessions, func(s client.Session) bool { return s.Key() == target }) {
		if g.name != "" {
			return []client.SidebarGroupKey{g.key}, true
		}
		return nil, true
	}
	return nil, false
}

func (a *App) cancelSidebarScroll() {
	if a.sidebarScrollCancel != nil {
		a.sidebarScrollCancel()
		a.sidebarScrollCancel = nil
	}
}

// openAndRevealSession selects a session and ensures its containing sidebar shelf or group is unfolded.
func (a *App) openAndRevealSession(key client.SessionKey, pushMobile bool) {
	a.selectSessionWithCallback(key, pushMobile, func() {
		a.revealSessionInSidebar(key)
	})
}

// revealSessionInSidebar unfolds any collapsed shelf, heading, group, or hidden archive/filter
// containing key (or its parent top-level session) and scrolls its sidebar row into view.
func (a *App) revealSessionInSidebar(key client.SessionKey) {
	if key.HostID == "" || key.SessionID == "" {
		return
	}
	byHost := a.sessionsByH.Peek()
	sess, ok := findSessionInList(byHost[key.HostID], key.SessionID)
	if !ok {
		return
	}
	targetKey := key
	if sess.ParentSessionID != "" {
		targetKey = client.SessionKey{HostID: key.HostID, SessionID: sess.ParentSessionID}
		parent, ok := findSessionInList(byHost[targetKey.HostID], targetKey.SessionID)
		if !ok {
			return
		}
		sess = parent
	}

	p := a.sidebarPrefs.Peek()
	hosts := a.hosts.Peek()
	workspaces := a.workspacesByH.Peek()
	changed := false

	// Clear active device or project filter if it hides the navigated session.
	if activeSidebarHostFilter(hosts, p.HostFilter) != "" && p.HostFilter != sess.HostID {
		p.HostFilter = ""
		changed = true
	}
	if p.ShowFilter && p.Filter.Host != "" {
		wsValid := slices.ContainsFunc(workspaces[p.Filter.Host], func(ws client.Workspace) bool {
			return ws.ID == p.Filter.Workspace
		})
		if wsValid && (sess.HostID != p.Filter.Host || sess.WorkspaceID != p.Filter.Workspace) {
			p.Filter = client.SidebarGroupKey{}
			changed = true
		}
	}

	// Probe with ShowArchived enabled so archived sessions in non-Activity mode can be located and revealed.
	probe := p
	probe.ShowArchived = true
	v := buildSidebar(hosts, workspaces, byHost, probe, a.lang.Peek(), time.Now())

	hasTarget := func(list []client.Session) bool {
		return slices.ContainsFunc(list, func(s client.Session) bool { return s.Key() == targetKey })
	}
	openShelf := func(id string) {
		if !slices.Contains(p.OpenShelves, id) {
			p.OpenShelves = append(slices.Clone(p.OpenShelves), id)
			changed = true
		}
	}

	switch {
	case hasTarget(v.working):
		openShelf("working")
	case hasTarget(v.sleeping):
		openShelf("sleep")
	case hasTarget(v.archive):
		if !p.Recent && !p.ShowArchived {
			p.ShowArchived = true
			changed = true
		}
		openShelf("archived")
	default:
		var path []client.SidebarGroupKey
		underHeading := false
		found := false
		i := 0
		for i < len(v.groups) && (v.groups[i].key.Section == "pinned" || strings.HasPrefix(v.groups[i].key.Section, "custom:")) {
			if pth, ok := findSessionFoldPath(v.groups[i], targetKey); ok {
				path = pth
				found = true
				break
			}
			i++
		}
		if !found {
			for ; i < len(v.groups); i++ {
				if pth, ok := findSessionFoldPath(v.groups[i], targetKey); ok {
					path = pth
					underHeading = true
					found = true
					break
				}
			}
		}
		if found {
			if underHeading {
				path = append([]client.SidebarGroupKey{{Section: "heading:" + sidebarMainHeadingID(p)}}, path...)
			}
			for _, fk := range path {
				if slices.Contains(p.Folded, fk) {
					p.Folded = withoutKey(p.Folded, fk)
					changed = true
				}
			}
		}
	}

	if changed {
		a.saveSidebar(p)
	}

	a.cancelSidebarScroll()
	if !changed {
		if el, ok := a.sidebarRows[targetKey]; ok && el.Valid() {
			a.pendingSidebarScroll = client.SessionKey{}
			el.ScrollIntoView(myui.ScrollIntoViewOptions{})
			return
		}
	}
	a.pendingSidebarScroll = targetKey
	if changed && a.ctx != nil {
		// Re-ensure visibility after animatedReveal finishes its 260ms expand animation.
		a.sidebarScrollCancel = a.ctx.After(280*time.Millisecond, func() {
			a.sidebarScrollCancel = nil
			if a.pendingSidebarScroll == targetKey {
				a.pendingSidebarScroll = client.SessionKey{}
			}
			cur := a.activeKey.Peek()
			if parentID := a.activeSess.Peek().ParentSessionID; parentID != "" && cur.HostID != "" {
				cur = client.SessionKey{HostID: cur.HostID, SessionID: parentID}
			}
			if cur != targetKey {
				return
			}
			if el, ok := a.sidebarRows[targetKey]; ok && el.Valid() {
				el.ScrollIntoView(myui.ScrollIntoViewOptions{})
			}
		})
	}
}
