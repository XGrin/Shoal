package ui

import (
	"context"
	"slices"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
)

const (
	gitAutoFetchInterval    = 5 * time.Minute
	gitJourneyClockInterval = time.Minute
	sidebarJourneyProbeTTL  = 2 * time.Minute
	sidebarJourneyProbeCap  = 12
)

func (a *App) hostHasJourneyFeature(hostID string) bool {
	h := a.hostByIDPeek(hostID)
	if h.ID == "" {
		return false
	}
	return slices.Contains(h.Features, protocol.FeatureRepositoryJourney)
}

func (a *App) applyRepoStatusToSessionState(st *panelSessionState, key client.SessionKey, r *protocol.RepositoryResult, workingScope bool) {
	if st == nil || r == nil {
		return
	}
	st.summaryStatus.Set(r)
	st.branch.Set(r.Branch)
	if workingScope {
		st.branchFetched = true
		st.dirtyCount.Set(len(r.Changes))
	}
	st.ahead.Set(r.Ahead)
	st.behind.Set(r.Behind)
	if r.LastFetchedAt > st.lastFetchedAt.Peek() {
		st.lastFetchedAt.Set(r.LastFetchedAt)
	}
	if r.BranchPR != nil || r.PRProbeState != "" {
		st.branchPR.Set(r.BranchPR)
		st.prProbeState.Set(r.PRProbeState)
	}
	a.updateSessionJourneyBadge(key, r, st.branchPR.Peek(), st.prProbeState.Peek())
}

func (a *App) fetchSessionPRStatus(
	ctx context.Context,
	repo repositoryClient,
	st *panelSessionState,
	key client.SessionKey,
	workspaceID, checkoutDir, branch string,
	forceRefresh bool,
) {
	if !a.hostHasJourneyFeature(key.HostID) {
		return
	}
	st.prSeq++
	seq := st.prSeq
	st.prLoading.Set(true)
	go func() {
		timed, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		r, err := repo.Repository(timed, key.HostID, protocol.RepositoryRequest{
			WorkspaceID:   workspaceID,
			Checkout:      checkoutDir,
			Action:        "pr.status",
			Branch:        branch,
			RefreshGitHub: forceRefresh,
		})
		a.postUI(func() {
			if seq != st.prSeq {
				return
			}
			st.prLoading.Set(false)
			if err != nil || ctx.Err() != nil {
				return
			}
			st.branchPR.Set(r.BranchPR)
			st.prProbeState.Set(r.PRProbeState)
			if r.LastFetchedAt > st.lastFetchedAt.Peek() {
				st.lastFetchedAt.Set(r.LastFetchedAt)
			}
			repoSt := st.git.status.Peek()
			if repoSt == nil {
				repoSt = st.summaryStatus.Peek()
			}
			a.updateSessionJourneyBadge(key, repoSt, r.BranchPR, r.PRProbeState)
		})
	}()
}

// watchGitJourneySync keeps the active session's Git status and PR summary
// populated without duplicating panel home's summary probe, and performs a
// read-only background `git fetch` every 5 minutes while visible and idle.
func (a *App) watchGitJourneySync() {
	repo, ok := a.client.(repositoryClient)
	if !ok {
		return
	}
	active, hidden := a.ctx.WindowActive(), a.ctx.WindowHidden()
	type journeyWatchKey struct {
		hostID, sessID, wsID, dir string
	}
	myui.Watch(func() journeyWatchKey {
		if !active.Get() || hidden.Get() || a.settingsOpen.Get() || a.mobileSettings.Get() {
			return journeyWatchKey{}
		}
		focused := a.focusedConversation()
		ss := focused.activeSess.Get()
		if ss.ID == "" || ss.WorkspaceID == "" {
			return journeyWatchKey{}
		}
		h := focused.chatTargetHost()
		if h.ID != ss.HostID || h.ConnState != client.ConnConnected || !slices.Contains(h.Features, protocol.FeatureRepositoryJourney) {
			return journeyWatchKey{}
		}
		dir := ss.CWD
		if dir == "" {
			dir = focused.currentWorkspace().RootPath
		}
		if dir == "" {
			return journeyWatchKey{}
		}
		return journeyWatchKey{hostID: ss.HostID, sessID: ss.ID, wsID: ss.WorkspaceID, dir: dir}
	}, func(wk, _ journeyWatchKey) {
		if wk.sessID == "" {
			return
		}
		key := client.SessionKey{HostID: wk.hostID, SessionID: wk.sessID}
		st := a.panelSessionFor((panelTarget{host: wk.hostID, parent: wk.sessID}).scopeKey())
		ctx, cancel := context.WithCancel(context.Background())
		var stopFetch, stopClock func()
		myui.OnCleanup(func() {
			cancel()
			if stopFetch != nil {
				stopFetch()
			}
			if stopClock != nil {
				stopClock()
			}
		})

		refreshSummary := func(forceStatus, forcePR bool) {
			if !forceStatus && (st.branchFetched || st.branchLoading) {
				return
			}
			st.branchLoading = true
			go func() {
				timed, done := context.WithTimeout(ctx, 15*time.Second)
				defer done()
				r, err := repo.Repository(timed, wk.hostID, protocol.RepositoryRequest{
					WorkspaceID: wk.wsID,
					Checkout:    wk.dir,
					Action:      "status",
					Scope:       "working",
				})
				a.postUI(func() {
					st.branchLoading = false
					if err != nil || ctx.Err() != nil {
						return
					}
					a.applyRepoStatusToSessionState(st, key, &r, true)
					if st.git.scope.Peek() == "working" && !st.git.busy.Peek() && st.git.status.Peek() != nil {
						st.git.status.Set(&r)
					}
					if a.hostHasJourneyFeature(wk.hostID) && !r.Detached && r.Branch != "" && r.Branch != r.DefaultBranch && r.GitHubOrigin != "" {
						if forcePR || (r.BranchPR == nil && r.PRProbeState == "") {
							a.fetchSessionPRStatus(ctx, repo, st, key, wk.wsID, wk.dir, r.Branch, forcePR)
						}
					}
				})
			}()
		}

		// Populate the session Git status once per session, sharing branchLoading/branchFetched
		// with panel home's probeRepoSummary so only one status call is ever issued.
		if !st.branchFetched && !st.branchLoading {
			refreshSummary(false, false)
		}

		var tickClock func()
		tickClock = func() {
			stopClock = a.ctx.After(gitJourneyClockInterval, tickClock)
			st.journeyClock.Update(func(v uint64) uint64 { return v + 1 })
		}
		stopClock = a.ctx.After(gitJourneyClockInterval, tickClock)

		var autoFetch func()
		autoFetch = func() {
			stopFetch = a.ctx.After(gitAutoFetchInterval, autoFetch)
			if myui.Untrack(hidden.Get) || st.git.busy.Peek() || st.autoFetching {
				return
			}
			cur := st.git.status.Peek()
			if cur == nil {
				cur = st.summaryStatus.Peek()
			}
			if cur != nil && cur.Remote == "" && cur.Upstream == "" {
				return
			}
			if last := st.lastFetchedAt.Peek(); last > 0 && time.Since(time.Unix(last, 0)) < gitAutoFetchInterval-10*time.Second {
				return
			}
			st.autoFetching = true
			go func() {
				timed, done := context.WithTimeout(ctx, 30*time.Second)
				defer done()
				r, err := repo.Repository(timed, wk.hostID, protocol.RepositoryRequest{
					WorkspaceID: wk.wsID,
					Checkout:    wk.dir,
					Action:      "fetch",
				})
				a.postUI(func() {
					st.autoFetching = false
					if err != nil || ctx.Err() != nil {
						return
					}
					if r.LastFetchedAt > 0 {
						st.lastFetchedAt.Set(r.LastFetchedAt)
					} else {
						st.lastFetchedAt.Set(time.Now().Unix())
					}
					refreshSummary(true, true)
				})
			}()
		}
		stopFetch = a.ctx.After(gitAutoFetchInterval, autoFetch)
	})
}

// watchSidebarJourneyProbes performs a low-concurrency, deduplicated read-only
// status probe for distinct worktree sessions (CWD != workspace root) so
// worktree journey badges appear in the sidebar on startup without clicking each.
func (a *App) watchSidebarJourneyProbes() {
	repo, ok := a.client.(repositoryClient)
	if !ok {
		return
	}
	type probeTarget struct {
		key  client.SessionKey
		wsID string
		dir  string
	}
	type probeSig struct {
		connectedHosts int
		totalSessions  int
	}
	probeCtx, cancelProbes := context.WithCancel(context.Background())
	myui.OnCleanup(cancelProbes)
	myui.Watch(func() probeSig {
		conn := 0
		for _, h := range a.hosts.Get() {
			if h.ConnState == client.ConnConnected {
				conn++
			}
		}
		total := 0
		for _, list := range a.sessionsByH.Get() {
			for _, ss := range list {
				if ss.ParentSessionID == "" && ss.WorkspaceID != "" {
					total++
				}
			}
		}
		_ = a.workspacesByH.Get()
		return probeSig{connectedHosts: conn, totalSessions: total}
	}, func(_, _ probeSig) {
		ctx := probeCtx

		hosts := a.hosts.Peek()
		connByHost := make(map[string]client.Host, len(hosts))
		for _, h := range hosts {
			connByHost[h.ID] = h
		}
		archived := a.sidebarPrefs.Peek().Archived
		activeKey := a.focusedConversationPeek().activeKey.Peek()
		if a.journeyProbed == nil {
			a.journeyProbed = make(map[string]time.Time)
		}
		now := time.Now()
		seenDir := make(map[string]bool)
		var targets []probeTarget

		for hostID, list := range a.sessionsByH.Peek() {
			h, ok := connByHost[hostID]
			if !ok || h.ConnState != client.ConnConnected || !slices.Contains(h.Features, protocol.FeatureRepositoryJourney) {
				continue
			}
			for _, ss := range list {
				if ss.ParentSessionID != "" || ss.WorkspaceID == "" {
					continue
				}
				key := ss.Key()
				if key == activeKey || slices.Contains(archived, key) {
					continue
				}
				wsRoot := a.workspaceFor(hostID, ss.WorkspaceID).RootPath
				if ss.CWD == "" || wsRoot == "" || ss.CWD == wsRoot {
					continue
				}
				dir := ss.CWD
				dedup := hostID + "|" + ss.WorkspaceID + "|" + dir
				if seenDir[dedup] {
					continue
				}
				if last, probed := a.journeyProbed[dedup]; probed && now.Sub(last) < sidebarJourneyProbeTTL {
					continue
				}
				st := a.panelSessionFor((panelTarget{host: key.HostID, parent: key.SessionID}).scopeKey())
				if st.branchFetched || st.branchLoading {
					continue
				}
				seenDir[dedup] = true
				a.journeyProbed[dedup] = now
				st.branchLoading = true
				targets = append(targets, probeTarget{key: key, wsID: ss.WorkspaceID, dir: dir})
				if len(targets) >= sidebarJourneyProbeCap {
					break
				}
			}
			if len(targets) >= sidebarJourneyProbeCap {
				break
			}
		}
		if len(targets) == 0 {
			return
		}
		go func() {
			for _, t := range targets {
				if ctx.Err() != nil {
					return
				}
				timed, done := context.WithTimeout(ctx, 10*time.Second)
				r, err := repo.Repository(timed, t.key.HostID, protocol.RepositoryRequest{
					WorkspaceID: t.wsID,
					Checkout:    t.dir,
					Action:      "status",
					Scope:       "working",
				})
				done()
				if err != nil || ctx.Err() != nil {
					tCopy := t
					a.postUI(func() {
						st := a.panelSessionFor((panelTarget{host: tCopy.key.HostID, parent: tCopy.key.SessionID}).scopeKey())
						st.branchLoading = false
					})
					continue
				}
				var pr *protocol.BranchPRSummary
				var prProbe string
				if r.BranchPR != nil || r.PRProbeState != "" {
					pr = r.BranchPR
					prProbe = r.PRProbeState
				} else if a.hostHasJourneyFeature(t.key.HostID) && !r.Detached && r.Branch != "" && r.Branch != r.DefaultBranch && r.GitHubOrigin != "" {
					prCtx, prDone := context.WithTimeout(ctx, 15*time.Second)
					prRes, prErr := repo.Repository(prCtx, t.key.HostID, protocol.RepositoryRequest{
						WorkspaceID: t.wsID,
						Checkout:    t.dir,
						Action:      "pr.status",
						Branch:      r.Branch,
					})
					prDone()
					if prErr == nil && ctx.Err() == nil {
						pr = prRes.BranchPR
						prProbe = prRes.PRProbeState
					}
				}
				tCopy := t
				rCopy := r
				prCopy := pr
				probeCopy := prProbe
				a.postUI(func() {
					st := a.panelSessionFor((panelTarget{host: tCopy.key.HostID, parent: tCopy.key.SessionID}).scopeKey())
					st.branchLoading = false
					if ctx.Err() != nil {
						return
					}
					if prCopy != nil || probeCopy != "" {
						st.branchPR.Set(prCopy)
						st.prProbeState.Set(probeCopy)
					}
					a.applyRepoStatusToSessionState(st, tCopy.key, &rCopy, true)
				})
			}
		}()
	})
}

func (p *workspacePanel) refreshJourneyPRStatus(viewCtx context.Context, branch string, force bool) {
	if !p.hasRepositoryJourneyFeature() || p.workspace == "" {
		return
	}
	repo, ok := p.client.(repositoryClient)
	if !ok {
		return
	}
	p.App.fetchSessionPRStatus(
		viewCtx,
		repo,
		p.state,
		client.SessionKey{HostID: p.host, SessionID: p.parent},
		p.workspace,
		p.dir,
		branch,
		force,
	)
}
