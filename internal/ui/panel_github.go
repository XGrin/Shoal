package ui

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
)

type githubLinkClient interface {
	ChangeGitHubLink(context.Context, client.SessionKey, protocol.LinkChange) error
}

func githubLabel(url string) string {
	kind := "Issue"
	if strings.Contains(url, "/pull/") {
		kind = "PR"
	}
	return kind + " #" + url[strings.LastIndex(url, "/")+1:]
}

func (a *App) showInspector(mode layoutMode) {
	if mode == layoutDesktop {
		a.inspectorOpen.Set(true)
	} else {
		a.mobileInspector.Set(true)
	}
}

func (a *App) githubTitleLinks(ss client.Session, mode layoutMode) {
	if len(ss.GitHub) == 0 {
		return
	}
	st := a.panelSessionFor((panelTarget{host: ss.HostID, parent: ss.ID}).scopeKey())
	for i, u := range ss.GitHub {
		if i == 2 {
			panelButton(fmt.Sprintf("+%d", len(ss.GitHub)-i), func() { st.openLinkedItems(); a.showInspector(mode) })
			break
		}
		state := st.githubStates.Get()[u]
		label := githubLabel(u)
		if state != "" {
			label += " · " + githubState(state, a.lang.Get())
		}
		openItem := func() { st.openGitHub(u); a.showInspector(mode) }
		pill := myui.Row().Style(s.Align(s.Center), s.Gap(4), s.NoShrink(true), s.Height(24), s.Padding(0, 7), s.Radius(rheaRadiusKeycap), s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline), s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer)).
			Focusable().Role(myui.RoleButton).Label(label).OnClick(openItem)
		pill.Children(func() {
			githubStatusIcon(u, state)
			myui.Text("#"+u[strings.LastIndex(u, "/")+1:]).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
		})
		a.attachGitHubPreviewCard(pill, githubPreviewMeta{
			hostID:      ss.HostID,
			workspaceID: ss.WorkspaceID,
			sessionID:   ss.ID,
			checkout:    ss.CWD,
			scope:       (panelTarget{host: ss.HostID, parent: ss.ID}).scopeKey(),
			url:         u,
			state:       state,
		}, myui.SideBottom, s.Start, openItem)
	}
}

const (
	githubFreshFor       = time.Minute
	githubStatusInterval = 2 * time.Minute
)

// Keep content and in-flight requests with the open tab, not its mounted view.
type githubDetail struct {
	pendingView  bool
	pendingDiff  bool
	md           *markdown.Options
	cancelImages context.CancelFunc
	item         *myui.Signal[*protocol.GitHubItem]
	busy         *myui.Signal[bool]
	page         *myui.Signal[int]
	note         *myui.Signal[string]
	patch        *myui.Signal[*string]
	viewErr      *myui.Signal[string]
	diffErr      *myui.Signal[string]
	files        *panelHistoryState
	fetched      time.Time
}

func (st *panelSessionState) openGitHub(url string) {
	if st.findTabByID(url) != nil {
		st.activeTabID.Set(url)
		return
	}
	detail := &githubDetail{
		item: myui.NewSignal[*protocol.GitHubItem](nil), busy: myui.NewSignal(false),
		page: myui.NewSignal(0), note: myui.NewSignal(""), patch: myui.NewSignal[*string](nil),
		viewErr: myui.NewSignal(""), diffErr: myui.NewSignal(""),
		files: newPanelHistoryState(),
	}
	st.addOrFocus(&panelTab{id: url, kind: tabGitHub, title: myui.NewSignal(githubLabel(url)), github: detail})
}

func (p *workspacePanel) pullChip(c protocol.Revision) {
	if url := c.PullURL; url != "" {
		n := url[strings.LastIndex(url, "/")+1:]
		openPR := func() { p.state.openGitHub(url) }
		chip := myui.Row().Style(
			s.Align(s.Center), s.Justify(s.Center), s.Gap(3),
			s.MinWidth(minTargetSize), s.MinHeight(minTargetSize),
			s.Background(colRowSelected), s.Radius(rheaRadiusKeycap), s.Padding(0, 5),
			s.Hover(s.Background(colBarPressed)), s.Pressed(s.Background(colBarPressed)),
			s.Cursor(s.CursorPointer), s.NoShrink(true),
		).Focusable().Role(myui.RoleButton).Label("PR #" + n).OnClick(openPR)
		chip.Children(func() {
			glyph(icPull, 12, colAccentTint)
			myui.Text(n).Style(s.FontSize(11), s.FontFeatures("tnum"), s.TextColor(colAccentTint))
		})
		p.attachGitHubPreviewCard(chip, githubPreviewMeta{
			hostID:      p.host,
			workspaceID: p.workspace,
			sessionID:   p.parent,
			checkout:    p.dir,
			scope:       p.panelTarget.scopeKey(),
			url:         url,
		}, myui.SideBottom, s.End, openPR)
	}
}

func (p *workspacePanel) historyToolbar(h *panelHistoryState, reload func()) {
	refresh := newRefreshButton(p.tr("刷新", "Refresh"), h.busy, reload)

	myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Height(36), s.Padding(0, 10, 0, 12), s.NoShrink(true)).Children(func() {
		myui.Text(func() string {
			if h.allBranches.Get() {
				return p.tr("所有分支上最近的 200 个提交", "Latest 200 commits across all branches")
			}
			if r := h.branches.Get(); r != nil && r.Branch != "" {
				return fmt.Sprintf(p.tr("%s 上最近的 200 个提交", "Latest 200 commits on %s"), r.Branch)
			}
			return p.tr("提交历史", "Commit history")
		}).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.Grow(1), s.MaxLines(1), s.MinWidth(0))
		myui.Dynamic(func() {
			r := h.branches.Get()
			if r == nil || r.BaseBranch == "" || (r.Ahead == 0 && r.Behind == 0) {
				return
			}
			tip := p.tr(
				fmt.Sprintf("相对 %s：领先 %d，落后 %d", r.BaseBranch, r.Ahead, r.Behind),
				fmt.Sprintf("%d ahead, %d behind %s", r.Ahead, r.Behind, r.BaseBranch),
			)
			myui.Row().Style(s.Align(s.Center), s.Gap(4), s.Height(22), s.Radius(rheaRadiusKeycap), s.Padding(0, 8), s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline), s.NoShrink(true)).Tooltip(tip).Children(func() {
				myui.Text(fmt.Sprintf("↑%d", r.Ahead)).Style(s.FontSize(11), s.FontFeatures("tnum"), s.TextColor(colAccentTint))
				myui.Text(fmt.Sprintf("↓%d", r.Behind)).Style(s.FontSize(11), s.FontFeatures("tnum"), s.TextColor(s.Palette.Warning))
			})
		})
		allBtn := iconButtonBase(p.tr("所有分支", "All branches"), func() {
			h.allBranches.Set(!h.allBranches.Peek())
			h.scroll.ScrollTo(0, 0)
			reload()
		})
		allBtn.Tooltip(p.tr("显示所有分支最近 200 条提交", "Show latest 200 commits across all branches")).
			Style(s.Dynamic(func() s.Attr { return selectableRow(h.allBranches.Get()) })).
			Children(func() {
				myui.Icon(icGitBranch).Style(
					s.Width(15), s.Height(15), s.NoShrink(true),
					s.TextColor(colBarInk),
					s.When(h.allBranches.Get, s.TextColor(colAccentTint)),
				)
			})
		refresh()
	})
}
func (st *panelSessionState) openLinkedItems() {
	st.addOrFocus(&panelTab{id: "linked", kind: tabLinked, title: myui.NewSignal("Linked items")})
}

func (a *App) githubCacheError(err error) {
	a.postUI(func() { a.setClientErr(err) })
}

func (a *App) storeGitHubStates(st *panelSessionState, key client.SessionKey, states map[string]string) {
	st.githubStates.Set(states)
	if a.githubCache == nil {
		return
	}
	var ghURLs []string
	if ss := a.activeSess.Peek(); ss.Key() == key {
		ghURLs = ss.GitHub
	} else if d, ok := a.sidebarSessions[key]; ok {
		ghURLs = d.Peek().session.GitHub
	}
	if len(ghURLs) == 0 {
		return
	}
	linked := make(map[string]string, len(ghURLs))
	for _, u := range ghURLs {
		linked[u] = states[u]
	}
	a.githubCache.Update(a.hostByIDPeek(key.HostID).EngineID, key, linked, a.githubCacheError)
}

// resolveSidebarGitHubState resolves the latest known GitHub Issue/PR state for
// a sidebar or hover-card item by checking reactive session state, shared host
// preview state, and persisted disk cache in order.
func (a *App) resolveSidebarGitHubState(sess client.Session, rawURL string) string {
	shell := a.shellApp()
	canonical := rawURL
	if c, err := protocol.GitHubURL(rawURL); err == nil {
		canonical = c
	}
	st := shell.panelSessionFor((panelTarget{host: sess.HostID, parent: sess.ID}).scopeKey())
	ghStates := st.githubStates.Get()
	state := ghStates[rawURL]
	if state == "" && canonical != rawURL {
		state = ghStates[canonical]
	}
	if (state == "" || state == "UNAVAILABLE") && sess.HostID != "" {
		if prevState := shell.githubPreviewSignal(sess.HostID, canonical).Get().state; prevState != "" && prevState != "UNAVAILABLE" {
			state = prevState
		}
	}
	if state == "" && shell.githubCache != nil {
		engine := shell.hostByIDPeek(sess.HostID).EngineID
		if cached := shell.githubCache.Lookup(engine, sess.Key(), rawURL); cached != "" {
			state = cached
		} else if canonical != rawURL {
			if cached := shell.githubCache.Lookup(engine, sess.Key(), canonical); cached != "" {
				state = cached
			}
		}
	}
	return state
}

// openSidebarGitHubItem selects the owning session (if needed) and opens the
// linked GitHub PR/Issue tab inside the workspace inspector, falling back to
// the external browser when the host backend has no repository RPC.
func (a *App) openSidebarGitHubItem(sess client.Session, rawURL string) {
	shell := a.shellApp()
	canonical, err := protocol.GitHubURL(rawURL)
	if err != nil {
		shell.openWebLink(rawURL)
		return
	}
	if _, ok := shell.client.(repositoryClient); !ok {
		shell.openWebLink(canonical)
		return
	}
	mode := layoutDesktop
	if shell.ctx != nil {
		mode = classifyWidth(shell.ctx.Size().Peek().Width)
	}
	needSelect := shell.focusedConversationPeek().activeKey.Peek() != sess.Key()
	if !needSelect && mode == layoutMobile && shell.router != nil && !strings.HasPrefix(shell.router.Path(), "/session/") {
		needSelect = true
	}
	if needSelect {
		shell.selectSessionInFocusedPane(sess.Key(), mode == layoutMobile)
	}
	scope := (panelTarget{host: sess.HostID, parent: sess.ID}).scopeKey()
	shell.panelSessionFor(scope).openGitHub(canonical)
	shell.showInspector(mode)
}

// The title bar and linked-items panel share one refresh loop for the visible session.
func (a *App) watchLinkedStatuses() {
	repo, ok := a.client.(repositoryClient)
	if !ok {
		return
	}
	active, hidden := a.ctx.WindowActive(), a.ctx.WindowHidden()
	myui.WatchFunc(func() client.Session {
		ss := a.activeSess.Get()
		if len(ss.GitHub) == 0 || ss.WorkspaceID == "" || !active.Get() || hidden.Get() || a.settingsOpen.Get() || a.mobileSettings.Get() {
			return client.Session{}
		}
		h := a.chatTargetHost()
		if h.ID != ss.HostID || h.ConnState != client.ConnConnected {
			return client.Session{}
		}
		return ss
	}, func(ss, _ client.Session) {
		if len(ss.GitHub) == 0 {
			return
		}
		st := a.panelSessionFor((panelTarget{host: ss.HostID, parent: ss.ID}).scopeKey())
		ctx, cancel := context.WithCancel(context.Background())
		var stop func()
		reportedFailure := false
		myui.OnCleanup(func() {
			cancel()
			if stop != nil {
				stop()
			}
		})
		var refresh func()
		refresh = func() {
			stop = a.ctx.After(githubStatusInterval, refresh)
			st.linkedReqGen++
			reqGen := st.linkedReqGen
			go func() {
				timed, done := context.WithTimeout(ctx, 30*time.Second)
				defer done()
				r, err := repo.Repository(timed, ss.HostID, protocol.RepositoryRequest{Action: "github.status", WorkspaceID: ss.WorkspaceID, SessionID: ss.ID})
				a.postUI(func() {
					if ctx.Err() != nil {
						return
					}
					if err != nil {
						if !reportedFailure {
							a.setClientErr(err)
							reportedFailure = true
						}
						return
					}
					if st.linkedReqGen != reqGen {
						return
					}
					reportedFailure = false
					st.linkedFailURLs, st.linkedFailAt = nil, time.Time{}
					states := maps.Clone(st.githubStates.Peek())
					titles := maps.Clone(st.githubTitles.Peek())
					for _, u := range ss.GitHub {
						states[u] = "UNAVAILABLE"
					}
					for _, ref := range r.GitHubRefs {
						stVal := githubStatus(ref.State, ref.StateReason, ref.IsDraft)
						states[ref.URL] = stVal
						if c, err := protocol.GitHubURL(ref.URL); err == nil && c != ref.URL {
							states[c] = stVal
						}
						if t := strings.TrimSpace(ref.Title); t != "" {
							titles[ref.URL] = t
						}
						a.seedGitHubPreview(ss.HostID, ref.URL, "", ref.Title, stVal)
					}
					st.githubTitles.Set(titles)
					a.storeGitHubStates(st, ss.Key(), states)
					st.linkedURLs, st.linkedAt = slices.Clone(ss.GitHub), time.Now()
				})
			}()
		}
		if slices.Equal(st.linkedURLs, ss.GitHub) && time.Since(st.linkedAt) < githubFreshFor {
			stop = a.ctx.After(time.Until(st.linkedAt.Add(githubStatusInterval)), refresh)
		} else {
			refresh()
		}
	}, func(a, b client.Session) bool {
		return a.Key() == b.Key() && a.WorkspaceID == b.WorkspaceID && slices.Equal(a.GitHub, b.GitHub)
	})
}

const sidebarLinkedBatchSize = 16

type sidebarGitHubInFlight struct {
	reqID uint64
	urls  []string
}

type sidebarLinkedTarget struct {
	key         client.SessionKey
	workspaceID string
	engineID    string
	urls        []string
}

func sidebarLinkedTargetEqual(a, b sidebarLinkedTarget) bool {
	return a.key == b.key &&
		a.workspaceID == b.workspaceID &&
		a.engineID == b.engineID &&
		slices.Equal(a.urls, b.urls)
}

func collectVisibleSidebarLinkedTargets(
	hosts []client.Host,
	wsByH map[string][]client.Workspace,
	sessByH map[string][]client.Session,
	prefs client.SidebarPrefs,
	lang Lang,
	activeKey client.SessionKey,
	now time.Time,
) []sidebarLinkedTarget {
	connByHost := make(map[string]client.Host, len(hosts))
	for _, h := range hosts {
		if h.ConnState == client.ConnConnected {
			connByHost[h.ID] = h
		}
	}
	if len(connByHost) == 0 {
		return nil
	}
	v := buildSidebar(hosts, wsByH, sessByH, prefs, lang, now)
	seen := make(map[client.SessionKey]bool)
	var out []sidebarLinkedTarget
	appendSess := func(ss client.Session) {
		key := ss.Key()
		if key == activeKey || ss.WorkspaceID == "" || len(ss.GitHub) == 0 || seen[key] {
			return
		}
		h, ok := connByHost[ss.HostID]
		if !ok {
			return
		}
		seen[key] = true
		out = append(out, sidebarLinkedTarget{
			key:         key,
			workspaceID: ss.WorkspaceID,
			engineID:    h.EngineID,
			urls:        slices.Clone(ss.GitHub),
		})
	}
	for _, g := range v.groups {
		folded := slices.Contains(prefs.Folded, g.key)
		for _, ss := range g.sessions {
			if folded {
				if prefs.HideActive {
					continue
				}
				if !sidebarBusy(ss, v.subs[ss.Key()]) && !sidebarNeedsUser(ss, v.needsApproval[ss.Key()]) {
					continue
				}
			}
			appendSess(ss)
		}
	}
	if slices.Contains(prefs.OpenShelves, "working") {
		for _, ss := range v.working {
			appendSess(ss)
		}
	}
	if slices.Contains(prefs.OpenShelves, "archived") {
		for _, ss := range v.archive {
			appendSess(ss)
		}
	}
	if slices.Contains(prefs.OpenShelves, "sleep") {
		for _, ss := range v.sleeping {
			appendSess(ss)
		}
	}
	return out
}

func (a *App) currentSessionForKeyPeek(key client.SessionKey) (client.Session, bool) {
	if ss := a.activeSess.Peek(); ss.Key() == key {
		return ss, true
	}
	for _, ss := range a.sessionsByH.Peek()[key.HostID] {
		if ss.ID == key.SessionID {
			return ss, true
		}
	}
	return client.Session{}, false
}

// watchSidebarLinkedStatuses keeps linked GitHub Issue/PR statuses warm for
// non-active visible sidebar sessions whenever expanded desktop cards or mobile
// home cards display those pills, batching across all visible targets and
// discarding stale or superseded responses.
func (a *App) watchSidebarLinkedStatuses() {
	repo, ok := a.client.(repositoryClient)
	if !ok {
		return
	}
	active, hidden := a.ctx.WindowActive(), a.ctx.WindowHidden()
	probeCtx, cancelProbes := context.WithCancel(context.Background())
	myui.OnCleanup(cancelProbes)

	var currentTargets []sidebarLinkedTarget

	var dispatchNext func()
	dispatchNext = func() {
		if probeCtx.Err() != nil {
			return
		}
		if a.sidebarGitHubLoading == nil {
			a.sidebarGitHubLoading = make(map[client.SessionKey]sidebarGitHubInFlight)
		}
		avail := sidebarLinkedBatchSize - len(a.sidebarGitHubLoading)
		if avail <= 0 {
			return
		}
		type batchReq struct {
			target       sidebarLinkedTarget
			gen          uint64
			sidebarReqID uint64
		}
		var batch []batchReq
		activeKey := a.activeKey.Peek()
		for _, t := range currentTargets {
			if t.key == activeKey {
				continue
			}
			st := a.panelSessionFor((panelTarget{host: t.key.HostID, parent: t.key.SessionID}).scopeKey())
			if a.githubCache != nil {
				states := maps.Clone(st.githubStates.Peek())
				for _, u := range t.urls {
					if states[u] == "" {
						if cached := a.githubCache.Lookup(t.engineID, t.key, u); cached != "" {
							states[u] = cached
						}
					}
				}
				if !maps.Equal(states, st.githubStates.Peek()) {
					st.githubStates.Set(states)
				}
			}
			if cur, loading := a.sidebarGitHubLoading[t.key]; loading && slices.Equal(cur.urls, t.urls) {
				continue
			}
			if slices.Equal(st.linkedURLs, t.urls) && time.Since(st.linkedAt) < githubFreshFor {
				continue
			}
			if slices.Equal(st.linkedFailURLs, t.urls) && time.Since(st.linkedFailAt) < githubPreviewFailBackoff {
				continue
			}
			a.sidebarGitHubReqSeq++
			sidebarReqID := a.sidebarGitHubReqSeq
			a.sidebarGitHubLoading[t.key] = sidebarGitHubInFlight{
				reqID: sidebarReqID,
				urls:  slices.Clone(t.urls),
			}
			st.linkedReqGen++
			batch = append(batch, batchReq{target: t, gen: st.linkedReqGen, sidebarReqID: sidebarReqID})
			if len(batch) >= avail {
				break
			}
		}
		if len(batch) == 0 {
			return
		}
		go func(reqs []batchReq) {
			for _, item := range reqs {
				if probeCtx.Err() != nil {
					break
				}
				t := item.target
				timed, done := context.WithTimeout(probeCtx, 15*time.Second)
				r, err := repo.Repository(timed, t.key.HostID, protocol.RepositoryRequest{
					Action:      "github.status",
					WorkspaceID: t.workspaceID,
					SessionID:   t.key.SessionID,
				})
				done()
				a.postUI(func() {
					if probeCtx.Err() != nil {
						return
					}
					if cur, ok := a.sidebarGitHubLoading[t.key]; ok && cur.reqID == item.sidebarReqID {
						delete(a.sidebarGitHubLoading, t.key)
					}
					st := a.panelSessionFor((panelTarget{host: t.key.HostID, parent: t.key.SessionID}).scopeKey())
					if st.linkedReqGen != item.gen {
						// Superseded by a newer request (URL change or session became active).
						dispatchNext()
						return
					}
					if err != nil {
						st.linkedFailURLs, st.linkedFailAt = slices.Clone(t.urls), time.Now()
						dispatchNext()
						return
					}
					// Discard response if session became active or its linked URLs/workspace changed in flight.
					if a.activeKey.Peek() == t.key {
						dispatchNext()
						return
					}
					cur, exists := a.currentSessionForKeyPeek(t.key)
					if !exists || cur.WorkspaceID != t.workspaceID || !slices.Equal(cur.GitHub, t.urls) {
						dispatchNext()
						return
					}
					st.linkedFailURLs, st.linkedFailAt = nil, time.Time{}
					states := maps.Clone(st.githubStates.Peek())
					titles := maps.Clone(st.githubTitles.Peek())
					for _, u := range t.urls {
						states[u] = "UNAVAILABLE"
					}
					for _, ref := range r.GitHubRefs {
						stVal := githubStatus(ref.State, ref.StateReason, ref.IsDraft)
						states[ref.URL] = stVal
						if c, err := protocol.GitHubURL(ref.URL); err == nil && c != ref.URL {
							states[c] = stVal
						}
						if title := strings.TrimSpace(ref.Title); title != "" {
							titles[ref.URL] = title
						}
						a.seedGitHubPreview(t.key.HostID, ref.URL, "", ref.Title, stVal)
					}
					st.githubTitles.Set(titles)
					a.storeGitHubStates(st, t.key, states)
					st.linkedURLs, st.linkedAt = slices.Clone(t.urls), time.Now()
					dispatchNext()
				})
			}
			a.postUI(func() {
				if probeCtx.Err() != nil {
					return
				}
				for _, item := range reqs {
					if cur, ok := a.sidebarGitHubLoading[item.target.key]; ok && cur.reqID == item.sidebarReqID {
						delete(a.sidebarGitHubLoading, item.target.key)
					}
				}
				dispatchNext()
			})
		}(batch)
	}

	myui.WatchFunc(func() []sidebarLinkedTarget {
		if !active.Get() || hidden.Get() || a.settingsOpen.Get() || a.mobileSettings.Get() {
			return nil
		}
		prefs := a.sidebarPrefs.Get()
		show := prefs.Expanded || classifyWidth(a.ctx.Size().Get().Width) == layoutMobile
		if !show {
			return nil
		}
		return collectVisibleSidebarLinkedTargets(
			a.hosts.Get(),
			a.workspacesByH.Get(),
			a.sessionsByH.Get(),
			prefs,
			a.lang.Get(),
			a.activeKey.Get(),
			time.Now(),
		)
	}, func(targets, _ []sidebarLinkedTarget) {
		currentTargets = targets
		if len(targets) == 0 {
			return
		}
		dispatchNext()
	}, func(a, b []sidebarLinkedTarget) bool {
		return slices.EqualFunc(a, b, sidebarLinkedTargetEqual)
	})
}

func (p *workspacePanel) linkedItems() {
	input := myui.NewSignal("")
	urlErr := myui.NewSignal("")
	var urlEl myui.Element
	btnH := pickerDimension(32, mobileTouchTarget)
	myui.Row().Style(
		s.Align(s.Center), s.Padding(8, 12), s.Gap(6),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
	).Children(func() {
		urlEl = bindFieldInvalid(
			myui.TextInput(input).
				Placeholder(p.tr("GitHub 链接", "GitHub URL")).
				OnChange(func() {
					if urlErr.Peek() != "" {
						urlErr.Set("")
					}
				}).
				Label(p.tr("GitHub 链接", "GitHub URL")).
				Style(s.Grow(1), s.MinWidth(0), formField()),
			func() bool { return urlErr.Get() != "" },
		)
		open := func(link bool) {
			u, err := protocol.GitHubURL(input.Peek())
			if err != nil {
				urlErr.Set(p.tr("请输入有效的 GitHub Issue 或 PR 链接", "Enter a valid GitHub issue or pull request URL"))
				return
			}
			urlErr.Set("")
			if link {
				p.changeLink(u, false)
			} else {
				p.state.openGitHub(u)
			}
		}
		sizedActionBtn(p.tr("打开", "Open"), btnH, false, func() { open(false) })
		if p.parent != "" {
			sizedActionBtn(p.tr("关联", "Link"), btnH, true, func() { open(true) })
		}
	})
	myui.Show(func() bool { return urlErr.Get() != "" }, func() {
		myui.Row().Style(s.Padding(4, 12)).Children(func() {
			bindFieldError(formErrorText(urlErr), urlEl)
		})
	})
	myui.Dynamic(func() {
		ss := p.activeSess.Get()
		if ss.ID != p.parent || ss.HostID != p.host || len(ss.GitHub) == 0 {
			panelEmptyCenter(icGitHubLink, p.tr("暂无关联项", "No linked items"))
			return
		}
		myui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			myui.Column().Style(s.Padding(6), s.Width(s.Fill)).Children(func() {
				for _, u := range ss.GitHub {
					open := func() { p.state.openGitHub(u) }
					state := func() string { return p.state.githubStates.Get()[u] }
					status := func() string { return githubState(state(), p.panelTarget.lang) }
					row := myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5), s.Padding(4, 8), s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)), s.Radius(rheaRadiusControl))
					rowClickArea(row, open).Children(func() {
						myui.Row().Style(s.Align(s.Center), s.Gap(5), s.Grow(1), s.MinWidth(0)).Focusable().Role(myui.RoleButton).Label(githubLabel(u)).Description(status).OnClick(open).Children(func() {
							myui.Dynamic(func() { githubStatusIcon(u, state()) })
							myui.Text(githubShortURL(u)).Style(s.FontSize(13), s.Grow(1), s.MinWidth(0), s.MaxLines(1))
							myui.Text(status).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.NoShrink(true))
						})
						iconBtn(icGitHubUnlink, p.tr("解除关联", "Unlink")+" "+githubLabel(u), func() { p.changeLink(u, true) }).Tooltip(p.tr("解除关联", "Unlink"))
					})
				}
			})
		})
	})
}

func (p *workspacePanel) newGitHubDraft(url string) {
	a := p.shellApp()
	a.inspectorExpanded.Set(false)
	host := a.hostByIDPeek(p.host)
	if host.ID == "" {
		a.setClientErr(client.ErrHostNotFound)
		return
	}
	// A GitHub draft starts from the link alone: the host's own unsent draft, with its
	// attachments and mentions, stays untouched for the next new session.
	a.beginDraft(host, p.workspace, false)
	if p.workspace != "" && p.dir != p.root {
		a.draftLocation.Set(client.SessionLocation{WorktreePath: p.dir})
	}
	a.historyDraft = &homeDraft{githubURL: url}
	a.draft.Set(url)
}

func (p *workspacePanel) changeLink(url string, remove bool) {
	p.updateGitHubLink(client.SessionKey{HostID: p.host, SessionID: p.parent}, protocol.LinkChange{URL: url, Remove: remove})
}

func (a *App) changeGitHubLink(ctx context.Context, key client.SessionKey, change protocol.LinkChange) error {
	c, ok := a.client.(githubLinkClient)
	if !ok {
		return fmt.Errorf("GitHub linking unavailable")
	}
	return c.ChangeGitHubLink(ctx, key, change)
}
func (a *App) updateGitHubLink(key client.SessionKey, change protocol.LinkChange) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := a.changeGitHubLink(ctx, key, change); err != nil {
			a.postUI(func() { a.setClientErr(err) })
		}
	}()
}

func (p *workspacePanel) githubView(tab *panelTab) {
	u, d := tab.id, tab.github
	pr := strings.Contains(u, "/pull/")
	item, page, busy, note, patch, viewErr, diffErr, files := d.item, d.page, d.busy, d.note, d.patch, d.viewErr, d.diffErr, d.files
	var request func(string, string)
	request = func(action, scope string) {
		if busy.Peek() {
			if action == "view" {
				d.pendingView = true
			} else if action == "diff" {
				d.pendingDiff = true
			}
			return
		}
		if action == "view" {
			d.pendingView = false
			viewErr.Set("")
		} else if action == "diff" {
			d.pendingDiff = false
			diffErr.Set("")
		}
		busy.Set(true)
		req := protocol.RepositoryRequest{Action: "github." + action, WorkspaceID: p.workspace, GitHubURL: u, Scope: scope}
		if action == "comment" || action == "review" {
			req.Message = note.Peek()
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			r, err := p.client.(repositoryClient).Repository(ctx, p.host, req)
			p.postUI(func() {
				busy.Set(false)
				defer func() {
					if p.state.findTabByID(u) != tab {
						return
					}
					if d.pendingView {
						request("view", "")
					} else if d.pendingDiff {
						d.pendingDiff = false
						if patch.Peek() == nil && diffErr.Peek() == "" && page.Peek() == 1 {
							request("diff", "")
						}
					}
				}()
				if err != nil {
					if p.state.findTabByID(u) == tab {
						msg := formatClientErr(stringsFor(p.panelTarget.lang), err)
						switch action {
						case "view":
							viewErr.Set(msg)
							if item.Peek() != nil {
								p.setClientErr(err)
							}
						case "diff":
							diffErr.Set(msg)
							if patch.Peek() != nil {
								p.setClientErr(err)
							}
						default:
							p.setClientErr(err)
						}
					} else if action == "comment" || action == "review" {
						p.setClientErr(err)
					}
					return
				}
				if p.state.findTabByID(u) != tab {
					return
				}
				switch action {
				case "view":
					if n := r.AvatarErrors + p.cacheGitHubAvatars(nil, r.Avatars); n > 0 {
						p.notifyToast(fmt.Sprintf(p.tr("%d 个头像加载失败", "%d avatars failed to load"), n), "error")
					}
					viewErr.Set("")
					diffErr.Set("")
					patch.Set(nil)
					if pr && page.Peek() == 1 {
						d.pendingDiff = true
					}
					item.Set(r.GitHub)
					if r.GitHub != nil {
						if r.GitHub.TimelineError == "" {
							d.fetched = time.Now()
						} else {
							d.fetched = time.Time{}
							p.setClientErr(fmt.Errorf("%s", r.GitHub.TimelineError))
						}
						states := maps.Clone(p.state.githubStates.Peek())
						titles := maps.Clone(p.state.githubTitles.Peek())
						v := r.GitHub
						p.storeGitHubPreviewItem(p.host, u, v)
						states[u] = githubStatus(v.State, v.StateReason, v.IsDraft)
						if t := strings.TrimSpace(v.Title); t != "" {
							titles[u] = t
						}
						for _, ref := range v.Related {
							refState := githubStatus(ref.State, ref.StateReason, ref.IsDraft)
							states[ref.URL] = refState
							if t := strings.TrimSpace(ref.Title); t != "" {
								titles[ref.URL] = t
							}
							p.seedGitHubPreview(p.host, ref.URL, "", ref.Title, refState)
						}
						p.state.githubTitles.Set(titles)
						p.storeGitHubStates(p.state, client.SessionKey{HostID: p.host, SessionID: p.parent}, states)
					}
				case "diff":
					diffErr.Set("")
					patch.Set(&r.After)
				default:
					d.fetched = time.Time{}
					if note.Peek() == req.Message {
						note.Set("")
					}
					request("view", "")
				}
			})
		}()
	}
	refresh := newRefreshButton(p.tr("刷新", "Refresh"), busy, func() { request("view", "") })
	expired := time.Since(d.fetched) >= githubFreshFor
	myui.Watch(func() string { return p.state.githubStates.Get()[u] }, func(state, _ string) {
		cached := item.Peek()
		changed := cached != nil && state != "UNAVAILABLE" && githubStatus(cached.State, cached.StateReason, cached.IsDraft) != state
		if expired || changed {
			expired = false
			myui.OnCleanup(p.ctx.After(0, func() { request("view", "") }))
		}
	})
	summaryScroll, activityScroll := myui.NewScrollState(), myui.NewScrollState()
	ensureMarkdown := func() *markdown.Options {
		if d.md == nil {
			d.md, d.cancelImages = githubMarkdown(&p.mdOpts, p.App.openWebLink)
		}
		return d.md
	}
	myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		myui.Dynamic(func() {
			v := item.Get()
			myui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(10, 16, 10, 16), s.Gap(8)).Children(func() {
				myui.Row().Style(s.Align(s.Center), s.Gap(4), s.Width(s.Fill), s.Wrap(true)).Children(func() {
					myui.Text(githubShortURL(u)).Style(s.MinWidth(0), s.Grow(1), s.MaxLines(1), s.FontSize(12), s.TextColor(colAccentTint), s.Cursor(s.CursorPointer)).Tooltip(u).Focusable().Role(myui.RoleButton).Label(u).OnClick(func() {
						p.ctx.OpenURLThen(u, func(err error) {
							if err != nil {
								p.setClientErr(err)
							}
						})
					})
					if v != nil {
						state := githubStatus(v.State, v.StateReason, v.IsDraft)
						ic, color := githubStatusStyle(u, state)
						bg := colSurfaceSubtle
						switch state {
						case "OPEN":
							bg = colSuccessWash
						case "CLOSED":
							if pr {
								bg = colDangerWash
							}
						}
						status := softStatusBadge(githubState(state, p.panelTarget.lang), ic, color, bg)
						if v.MergedAt != "" {
							status.Tooltip(v.MergedBy.Login + " · " + p.relativeGitHubTime(v.MergedAt) + p.tr(" 合并", " merged"))
						}
					}
					if p.parent != "" {
						myui.Dynamic(func() {
							linked := slices.Contains(p.activeSess.Get().GitHub, u)
							label := p.tr("关联会话", "Link session")
							ic := icGitHubLink
							if linked {
								label = p.tr("解除关联", "Unlink")
								ic = icGitHubUnlink
							}
							iconBtn(ic, label, func() { p.changeLink(u, linked) })
						})
					}
					refresh()
					iconBtn(icPlus, p.tr("新建会话", "New session"), func() { p.newGitHubDraft(u) })
				})

				if v == nil {
					return
				}
				myui.Text(v.Title).Style(s.FontSize(16), s.FontWeight(s.Semibold), s.Width(s.Fill), s.MaxLines(3)).Tooltip(v.Title)
				myui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
					githubAuthor(v.Author.Login, p.historyAvatar(nil, v.AvatarKeys[v.Author.Login]), 16)
					if v.CreatedAt != "" {
						githubMeta(p.relativeGitHubTime(v.CreatedAt) + p.tr(" 打开", " opened"))
					}
					if v.ClosedAt != "" {
						githubMeta(p.relativeGitHubTime(v.ClosedAt) + p.tr(" 关闭", " closed"))
					}
				})
				if pr {
					myui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
						branchChip(v.HeadRefName)
						glyph(icChevRight, 12, colTextTertiary)
						branchChip(v.BaseRefName)
						gitStats(v.Additions, v.Deletions)
					})
				}
			})
		})
		myui.Show(busy.Get, func() { loadingMessage(p.tr("正在加载…", "Loading…")) })
		myui.Show(func() bool { return item.Get() == nil }, func() {
			myui.Dynamic(func() {
				if busy.Get() {
					return
				}
				if errMsg := viewErr.Get(); errMsg != "" {
					title := p.tr("无法加载 Issue", "Couldn't load issue")
					if pr {
						title = p.tr("无法加载 Pull Request", "Couldn't load pull request")
					}
					panelErrorState(title, errMsg, p.tr("重试", "Retry"), busy.Get, func() { request("view", "") })
				}
			})
		})

		// Keep collapsible sections outside item.Get() Dynamics so refreshing a PR/Issue
		// preserves disclosure state and never replays collapseRevealMotion.
		myui.Show(func() bool { return item.Get() != nil }, func() {
			comment := func() {
				btnH := pickerDimension(toolbarControl, mobileTouchTarget)
				githubSection(p.tr("发表评论", "Write a comment"), false, func() {
					myui.TextArea(note).Lines(3, 8).
						Placeholder(p.tr("发表评论", "Write a comment")).
						Label(p.tr("发表评论", "Write a comment")).
						Disabled(busy.Get).
						Style(
							s.Width(s.Fill), s.Radius(rheaRadiusField),
							s.Background(colCanvasSubtle),
							s.BorderWidth(1), s.BorderColor(colControlBorder),
							s.Focused(s.BorderColor(colFocusBorder)),
						)
					myui.Dynamic(func() {
						v := item.Get()
						myui.Row().Style(s.Wrap(true), s.Gap(6)).Children(func() {
							sizedActionBtn(p.tr("评论", "Comment"), btnH, true, func() { request("comment", "") }).Disabled(busy.Get)
							if pr && v != nil && v.State == "OPEN" {
								sizedActionBtn(p.tr("批准", "Approve"), btnH, false, func() { request("review", "approve") }).Disabled(busy.Get)
								sizedActionBtn(p.tr("要求更改", "Request changes"), btnH, false, func() { request("review", "request-changes") }).Disabled(busy.Get)
							}
						})
					})
				})
			}
			summary := func() {
				myui.ScrollView().TrackScroll(summaryScroll).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
					myui.Column().Style(s.Width(s.Fill), s.Padding(10, 16, 24, 16), s.Gap(10)).Children(func() {
						p.githubChecks(item)
						myui.Show(func() bool {
							v := item.Get()
							return v != nil && v.Body != ""
						}, func() {
							githubSection(p.tr("描述", "Description"), true, func() {
								myui.Dynamic(func() {
									v := item.Get()
									if v == nil || v.Body == "" {
										return
									}
									md := ensureMarkdown()
									myui.Column().Style(s.Width(s.Fill), s.Padding(12, 14), s.Radius(rheaRadiusPopover), s.Background(colCanvasSubtle), s.BorderWidth(1), s.BorderColor(colHairline)).Children(func() { markdown.View(githubImageMarkup(v.Body), md) })
								})
							})
						})
						myui.Dynamic(func() {
							v := item.Get()
							if v == nil {
								return
							}
							labels := []string{}
							for _, l := range v.Labels {
								labels = append(labels, l.Name)
							}
							users := []string{}
							for _, a := range v.Assignees {
								users = append(users, a.Login)
							}
							p.githubField(icTag, p.tr("标签", "Labels"), labels)
							p.githubField(icGitHubUser, p.tr("受理人", "Assignees"), users)
						})
						myui.Show(func() bool {
							v := item.Get()
							return v != nil && len(v.Related) > 0
						}, func() {
							title := p.tr("已关联 PR", "Linked PRs")
							if pr {
								title = p.tr("已关联 Issue", "Linked issues")
							}
							githubSection(title, true, func() {
								myui.Dynamic(func() {
									v := item.Get()
									if v == nil {
										return
									}
									for _, ref := range v.Related {
										ref := ref
										myui.Row().Style(s.Align(s.Center), s.Width(s.Fill), s.Gap(7), s.Padding(6, 8), s.Radius(rheaRadiusControl), s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Label(ref.Title).OnClick(func() { p.state.openGitHub(ref.URL) }).Children(func() {
											myui.Dynamic(func() { githubStatusIcon(ref.URL, p.state.githubStates.Get()[ref.URL]) })
											myui.Text(ref.Title).Style(s.FontSize(13), s.Grow(1), s.MinWidth(0), s.MaxLines(1)).Tooltip(ref.Title)
											if ref.Closing {
												githubMeta(p.tr("将关闭此 Issue", "Closes issue")).Hidden(func() bool { return !p.isWide() })
											}
											githubMeta(githubShortURL(ref.URL))
										})
									}
								})
							})
						})

						if !pr {
							githubSection(func() string {
								v := item.Get()
								if v == nil {
									return p.tr("活动（0）", "Activity (0)")
								}
								return fmt.Sprintf(p.tr("活动（%d）", "Activity (%d)"), len(p.githubActivityRows(v)))
							}, true, func() {
								myui.Dynamic(func() {
									v := item.Get()
									if v == nil {
										return
									}
									p.githubActivity(v, p.githubActivityRows(v), ensureMarkdown())
								})
							})
							comment()
						}
					})
				})
			}
			if !pr {
				summary()
				return
			}
			myui.Dynamic(func() {
				v := item.Get()
				if v == nil {
					return
				}
				rows := p.githubActivityRows(v)
				tabs := myui.Tabs(page, p.tr("摘要", "Summary"), fmt.Sprintf(p.tr("代码 %d", "Code %d"), v.ChangedFiles), fmt.Sprintf(p.tr("动态 %d", "Activity %d"), len(rows)))
				tabs.Style(s.Width(s.Fill), s.Padding(0, 10), s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline))
				for i := range 3 {
					tabs.Choice(i).Style(s.FontSize(13), s.Padding(10, 8))
				}
			})
			myui.TabPanels(page, summary, func() {
				if patch.Peek() == nil && diffErr.Peek() == "" {
					myui.OnCleanup(p.ctx.After(0, func() { request("diff", "") }))
				}
				myui.Dynamic(func() {
					if data := patch.Get(); data != nil {
						p.githubPatch(files, *data)
					} else if errMsg := diffErr.Get(); errMsg != "" && !busy.Get() {
						panelErrorState(
							p.tr("无法加载代码差异", "Couldn't load diff"),
							errMsg,
							p.tr("重试", "Retry"),
							busy.Get,
							func() { request("diff", "") },
						)
					}
				})
			}, func() {
				myui.ScrollView().TrackScroll(activityScroll).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
					myui.Column().Style(s.Width(s.Fill), s.Padding(14, 16, 24, 16), s.Gap(12)).Children(func() {
						myui.Dynamic(func() {
							v := item.Get()
							if v == nil {
								return
							}
							p.githubActivity(v, p.githubActivityRows(v), ensureMarkdown())
						})
						comment()
					})
				})
			}).Style(s.Width(s.Fill))
		})
	})
}

type checkResult int

// Higher priority outcomes determine the icon for the whole group.
const (
	checkSkipped checkResult = iota
	checkPassed
	checkPending
	checkFailed
)

func checkOutcome(c protocol.GitHubCheck) checkResult {
	switch cmp.Or(c.Conclusion, c.State, c.Status) {
	case "SUCCESS":
		return checkPassed
	case "SKIPPED", "NEUTRAL":
		return checkSkipped
	case "FAILURE", "ERROR", "TIMED_OUT", "CANCELLED", "ACTION_REQUIRED", "STALE", "STARTUP_FAILURE":
		return checkFailed
	default:
		return checkPending
	}
}

func checkSummary(checks []protocol.GitHubCheck) (int, checkResult) {
	passed, result := 0, checkSkipped
	for _, c := range checks {
		outcome := checkOutcome(c)
		if outcome == checkPassed {
			passed++
		}
		result = max(result, outcome)
	}
	return passed, result
}

func (result checkResult) icon() {
	switch result {
	case checkPassed:
		glyph(issueDoneIcon, 16, s.Palette.Success)
	case checkFailed:
		glyph(icClose, 16, s.Palette.Danger)
	case checkPending:
		glyph(icClock, 16, s.Palette.Warning)
	case checkSkipped:
		glyph(icMinus, 16, colTextTertiary)
	}
}

func (p *workspacePanel) githubChecks(item *myui.Signal[*protocol.GitHubItem]) {
	myui.Show(func() bool {
		v := item.Get()
		return v != nil && len(v.StatusCheckRollup) > 0
	}, func() {
		myui.Column().Style(s.Width(s.Fill), s.Padding(6, 12), s.Background(colCanvasSubtle), s.BorderWidth(1), s.BorderColor(colHairline), s.Radius(rheaRadiusPopover)).Children(func() {
			githubSectionHeader(func() string {
				v := item.Get()
				if v == nil || len(v.StatusCheckRollup) == 0 {
					return p.tr("检查 0/0", "Checks 0/0")
				}
				passed, _ := checkSummary(v.StatusCheckRollup)
				return fmt.Sprintf(p.tr("检查 %d/%d", "Checks %d/%d"), passed, len(v.StatusCheckRollup))
			}, false, func() {
				myui.Dynamic(func() {
					v := item.Get()
					if v == nil || len(v.StatusCheckRollup) == 0 {
						return
					}
					_, result := checkSummary(v.StatusCheckRollup)
					result.icon()
				})
			}, func() {
				myui.Dynamic(func() {
					v := item.Get()
					if v == nil {
						return
					}
					for _, c := range v.StatusCheckRollup {
						state := cmp.Or(c.Conclusion, c.State, c.Status)
						myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Padding(10, 0), s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline)).Children(func() {
							checkOutcome(c).icon()
							name := cmp.Or(c.Name, c.Context)
							myui.Text(name).Style(s.Grow(1), s.MinWidth(0), s.FontSize(12), s.FontWeight(s.Medium)).Tooltip(name)
							githubMeta(githubState(state, p.panelTarget.lang))
						})
					}
				})
			})
		})
	})
}

var (
	icGitHubLink   = parseIcon(`<path d="M10 13a5 5 0 0 0 7 .2l4-4a5 5 0 0 0-7-7l-2 2M14 11a5 5 0 0 0-7-.2l-4 4a5 5 0 0 0 7 7l2-2"/>`)
	icGitHubUnlink = parseIcon(`<path d="M3 3l18 18M9 15a4 4 0 0 1-6-6l2-2M15 9a4 4 0 0 1 6 6l-2 2M10 5h4M10 19h4"/>`)
	icGitHubUser   = parseIcon(`<circle cx="10" cy="7" r="4"/><path d="M2 21v-2a8 6 0 0 1 16 0v2M17 4q6 3 0 7M19 14q4 2 3 7"/>`)
)

func githubShortURL(u string) string {
	repo, _, n := strings.Cut(strings.TrimPrefix(u, "https://github.com/"), "/issues/")
	if !n {
		repo, _, _ = strings.Cut(repo, "/pull/")
	}
	return repo + " #" + u[strings.LastIndex(u, "/")+1:]
}

var issueDoneIcon = parseIcon(`<circle cx="12" cy="12" r="9"/><path d="m8 12 3 3 5-6"/>`)
var issueIcon = parseIcon(`<circle cx="12" cy="12" r="9"/><circle cx="12" cy="12" r="1"/>`)

var (
	issueSkippedIcon = parseIcon(`<circle cx="12" cy="12" r="9"/><path d="M6 18 18 6"/>`)
	pullMergedIcon   = parseIcon(`<circle cx="5" cy="5" r="3"/><circle cx="5" cy="19" r="3"/><circle cx="19" cy="16" r="3"/><path d="M5 8v8M5 8c1 5 5 8 11 8"/>`)
	pullClosedIcon   = parseIcon(`<circle cx="5" cy="5" r="3"/><circle cx="5" cy="19" r="3"/><circle cx="19" cy="19" r="3"/><path d="M5 8v8M19 16v-3m-5-10 7 7m0-7-7 7"/>`)
	pullDraftIcon    = parseIcon(`<circle cx="5" cy="5" r="3"/><circle cx="5" cy="19" r="3"/><circle cx="19" cy="19" r="3"/><path d="M5 8v8M19 12v.2M19 8v.2M16 5h.2M12 5h.2"/>`)
)

func githubStatus(state, reason string, draft bool) string {
	if state == "OPEN" && draft {
		return "DRAFT"
	}
	if state == "CLOSED" && reason != "" {
		return reason
	}
	return state
}

func githubStatusIcon(url, state string) s.Color {
	icon, color := githubStatusStyle(url, state)
	glyph(icon, 13, color)
	return color
}

func githubStatusStyle(url, state string) (*myui.SVG, s.Color) {
	if strings.Contains(url, "/pull/") {
		switch state {
		case "MERGED":
			return pullMergedIcon, colAccentTint
		case "CLOSED":
			return pullClosedIcon, s.Palette.Danger
		case "DRAFT":
			return pullDraftIcon, colTextSecondary
		case "OPEN":
			return icPull, s.Palette.Success
		default:
			return icPull, colTextSecondary
		}
	}
	switch state {
	case "OPEN":
		return issueIcon, s.Palette.Success
	case "COMPLETED", "CLOSED":
		return issueDoneIcon, colAccentTint
	case "NOT_PLANNED", "DUPLICATE":
		return issueSkippedIcon, colTextSecondary
	default:
		return issueIcon, colTextSecondary
	}
}

var githubStates = map[string][2]string{
	"UNAVAILABLE": {"不可用", "Unavailable"},
	"OPEN":        {"开放中", "Open"}, "CLOSED": {"已关闭", "Closed"}, "DRAFT": {"草稿", "Draft"}, "NOT_PLANNED": {"不计划处理", "Not planned"}, "DUPLICATE": {"重复", "Duplicate"}, "MERGED": {"已合并", "Merged"},
	"SUCCESS": {"通过", "Passed"}, "FAILURE": {"失败", "Failed"}, "ERROR": {"错误", "Error"}, "PENDING": {"等待中", "Pending"},
	"QUEUED": {"排队中", "Queued"}, "IN_PROGRESS": {"进行中", "In progress"}, "COMPLETED": {"已完成", "Completed"},
	"SKIPPED": {"已跳过", "Skipped"}, "CANCELLED": {"已取消", "Cancelled"}, "TIMED_OUT": {"超时", "Timed out"}, "NEUTRAL": {"中立", "Neutral"},
	"ACTION_REQUIRED": {"需要操作", "Action required"}, "STALE": {"已过期", "Stale"}, "WAITING": {"等待中", "Waiting"}, "REQUESTED": {"已请求", "Requested"},
	"APPROVED": {"已批准", "Approved"}, "COMMENTED": {"已评论", "Commented"}, "DISMISSED": {"已撤销", "Dismissed"}, "CHANGES_REQUESTED": {"已要求更改", "Changes requested"},
}

func githubState(state string, lang Lang) string {
	if label, ok := githubStates[state]; ok {
		return label[lang]
	}
	return state
}

func (p *workspacePanel) relativeGitHubTime(raw string) string {
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return raw
	}
	return formatRelativeCommitTime(t.Unix(), raw, p.panelTarget.lang)
}
func authorBadge(size float32) s.Attr {
	return s.Of(s.Align(s.Center), s.Justify(s.Center), s.Width(size), s.Height(size), s.Radius(size/2), s.NoShrink(true), s.Background(colRowSelected))
}

func githubAuthor(name string, bm *myui.Bitmap, size float32) {
	if bm != nil {
		myui.Image(bm).Fit(myui.Cover).Style(s.Width(size), s.Height(size), s.Radius(size/2), s.NoShrink(true))
	} else if r := []rune(name); len(r) > 0 {
		myui.Row().Style(authorBadge(size)).Children(func() { myui.Text(strings.ToUpper(string(r[0]))).Style(s.FontSize(10)) })
	}
	myui.Text(name).Style(s.FontSize(12), s.FontWeight(s.Medium))
}
func githubMeta[T myui.StringValue](text T) myui.Element {
	return myui.Text(text).Style(s.FontSize(12), s.TextColor(colTextSecondary))
}
func (p *workspacePanel) githubField(icon *myui.SVG, label string, values []string) {
	myui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center), s.Padding(3, 0)).Children(func() {
		glyph(icon, 13, colTextSecondary)
		myui.Text(label).Style(s.Width(74), s.FontSize(12), s.TextColor(colTextSecondary))
		if len(values) == 0 {
			githubMeta(p.tr("无", "None"))
		} else {
			myui.Text(strings.Join(values, ", ")).Style(s.Grow(1), s.MinWidth(0), s.FontSize(12.5))
		}
	})
}
func githubSection[T myui.StringValue](label T, initial bool, body func()) {
	githubSectionHeader(label, initial, nil, body)
}

func githubSectionHeader[T myui.StringValue](label T, initial bool, leading, body func()) {
	expanded := myui.NewSignal(initial)
	myui.Row().Style(s.Gap(5), s.Align(s.Center), s.Padding(5, 0), s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Expanded(expanded.Get).Label(label).OnClick(func() { expanded.Set(!expanded.Peek()) }).Children(func() {
		if leading != nil {
			leading()
		}
		githubMeta(label)
		foldChevron(expanded.Get, 12, colTextTertiary)
	})
	myui.Show(expanded.Get, func() {
		myui.Column().Style(s.Width(s.Fill), s.Gap(6), collapseRevealMotion()).Children(body)
	})
}

type githubActivityRow struct{ author, at, title, body string }

func (p *workspacePanel) githubActivityRows(v *protocol.GitHubItem) []githubActivityRow {
	var rows []githubActivityRow
	for _, a := range slices.Concat(v.Comments, v.Reviews) {
		at := a.CreatedAt
		if a.SubmittedAt != "" {
			at = a.SubmittedAt
		}
		rows = append(rows, githubActivityRow{a.Author.Login, at, githubState(a.State, p.panelTarget.lang), a.Body})
	}
	for _, e := range v.Events {
		var label string
		switch e.Kind {
		case "CrossReferencedEvent":
			label = fmt.Sprintf(p.tr("在 %s 中引用", "Referenced in %s"), githubShortURL(e.Source.URL))
		case "AssignedEvent":
			label = p.tr("分配给 ", "Assigned to ") + e.Assignee.Login
		case "UnassignedEvent":
			label = p.tr("取消分配 ", "Unassigned ") + e.Assignee.Login
		case "ClosedEvent":
			label = p.tr("已关闭", "Closed")
		case "ReopenedEvent":
			label = p.tr("重新打开", "Reopened")
		case "MergedEvent":
			label = p.tr("已合并", "Merged")
		default:
			continue
		}
		rows = append(rows, githubActivityRow{e.Actor.Login, e.CreatedAt, label, ""})
	}
	slices.SortStableFunc(rows, func(a, b githubActivityRow) int { return strings.Compare(a.at, b.at) })
	return rows
}
func (p *workspacePanel) githubActivity(v *protocol.GitHubItem, rows []githubActivityRow, md *markdown.Options) {
	for _, r := range rows {
		myui.Column().Style(s.Gap(8), s.Width(s.Fill), s.When(r.body != "", s.Padding(12, 14), s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairline), s.Radius(rheaRadiusPopover), s.Shadow(colCardShadow))).Children(func() {
			myui.Row().Style(s.Align(s.Center), s.Wrap(true), s.Gap(6)).Children(func() {
				githubAuthor(r.author, p.historyAvatar(nil, v.AvatarKeys[r.author]), 20)
				if r.title != "" {
					githubMeta(r.title)
				}
				githubMeta("· " + p.relativeGitHubTime(r.at))
			})
			if r.body != "" {
				markdown.View(githubImageMarkup(r.body), md)
			}
		})
	}
}

func (p *workspacePanel) githubPatch(h *panelHistoryState, patch string) {
	files, err := editor.ParsePatch(patch)
	if err != nil {
		panelEmptyCenter(icAlert, p.tr("无法解析代码差异", "Could not parse diff"))
		return
	}
	if len(files) == 0 {
		panelEmptyCenter(icPanelChanges, p.tr("没有文件变更", "No changed files"))
		return
	}
	changes := make([]protocol.Change, len(files))
	added, deleted := 0, 0
	for i, f := range files {
		ch := protocol.Change{Path: cmp.Or(f.NewName, f.OldName), Status: "M"}
		switch {
		case f.OldName == "":
			ch.Status = "A"
		case f.NewName == "":
			ch.Status = "D"
		case f.OldName != f.NewName:
			ch.Status = "R"
		}
		for _, hunk := range f.Hunks {
			for _, line := range hunk.Lines {
				if strings.HasPrefix(line, "+") {
					ch.Added++
				} else if strings.HasPrefix(line, "-") {
					ch.Deleted++
				}
			}
		}
		changes[i] = ch
		added += ch.Added
		deleted += ch.Deleted
	}
	if len(h.expanded) == 0 {
		h.expanded[changes[0].Path] = myui.NewSignal(true)
	}
	myui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(10)).Children(func() {
		p.changeList(h, changes, added, deleted, func(i int) {
			f := files[i]
			if f.Binary {
				githubMeta(p.tr("二进制文件", "Binary file"))
				return
			}
			if f.OldName != "" && f.NewName != "" && f.OldName != f.NewName {
				githubMeta(f.OldName + " → " + f.NewName)
			}
			if f.OldMode != f.NewMode && f.OldMode != "" && f.NewMode != "" {
				githubMeta(f.OldMode + " → " + f.NewMode)
			}
			if len(f.Hunks) == 0 {
				githubMeta(p.tr("没有文本差异", "No textual changes"))
				return
			}
			myui.Dynamic(func() {
				d := &editor.DiffState{Layout: editor.DiffUnified, Wrap: p.state.git.wrap.Get(), FitContent: true, Indicators: editor.DiffBars, Theme: &editor.Theme{Background: colSurfaceRaised}}
				if p.diffLayout.Get() == 1 {
					d.Layout = editor.DiffSplit
				}
				d.SetPatch(f)
				editor.DiffView(d).Style(s.Width(s.Fill))
			})
		})
	})
}
