package ui

import (
	"bytes"
	"context"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

type sideClient interface {
	client.SessionLocationManager
	ListSideChats(context.Context, client.SessionKey) ([]client.Session, error)
	PanelDetail(client.SessionKey) (client.Session, []client.Item, error)
	PanelSnapshot(client.SessionKey) (client.Session, []client.Item, []client.DiffFile, error)
}

type panelSessionWatcher interface {
	WatchPanelSession(client.SessionKey) func()
}

func (p *workspacePanel) loadSideChats() {
	c, ok := p.client.(sideClient)
	if !ok || p.parent == "" || p.host == "" || p.state.sideChatsLoading {
		return
	}
	p.state.sideChatsLoading = true
	revision := p.state.sideRevision
	parentKey := client.SessionKey{HostID: p.host, SessionID: p.parent}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		list, err := c.ListSideChats(ctx, parentKey)
		p.postUI(func() {
			p.state.sideChatsLoading = false
			if err != nil {
				return
			}
			if revision != p.state.sideRevision {
				if p.mounted {
					p.loadSideChats()
				}
				return
			}
			p.state.sideChatsLoaded = true
			p.state.sideChats.Set(list)
			alive := make(map[string]client.Session, len(list))
			for _, ss := range list {
				alive[ss.ID] = ss
			}
			allHostSessions := make(map[string]client.Session)
			for _, ss := range p.sessionsByH.Peek()[p.host] {
				allHostSessions[ss.ID] = ss
				if ss.ParentSessionID == p.parent {
					alive[ss.ID] = ss
				}
			}
			connected := p.hostByIDPeek(p.host).ConnState == client.ConnConnected
			for _, tab := range slices.Clone(p.state.tabs.Peek()) {
				if tab.kind != tabSideChat || tab.sessionID == "" {
					continue
				}
				ss, exists := alive[tab.sessionID]
				if !exists {
					if hs, ok := allHostSessions[tab.sessionID]; ok {
						ss = hs
						exists = true
					}
				}
				if !exists {
					if connected {
						p.closeTab(tab.id)
					}
					continue
				}
				if tab.sideStatus != nil {
					tab.sideStatus.Set(ss.State)
				}
				if tab.workspaceID != nil {
					tab.workspaceID.Set(ss.WorkspaceID)
				}
				if t := displaySessionTitle(stringsFor(p.panelTarget.lang), ss.Title); t != "" && tab.title.Peek() != t {
					tab.title.Set(t)
				}
			}
		})
	}()
}

func (p *workspacePanel) upsertSideChat(ss client.Session) {
	p.state.sideRevision++
	cur := p.state.sideChats.Peek()
	next := make([]client.Session, 0, len(cur)+1)
	found := false
	for _, existing := range cur {
		if existing.ID == ss.ID {
			next = append(next, ss)
			found = true
		} else {
			next = append(next, existing)
		}
	}
	if !found {
		next = append([]client.Session{ss}, next...)
	}
	p.state.sideChats.Set(next)
}

// sideChat finds a side chat among those listed for the parent by its key.
func (p *workspacePanel) sideChat(key client.SessionKey) (client.Session, bool) {
	for _, ss := range p.state.sideChats.Peek() {
		if ss.Key() == key {
			return ss, true
		}
	}
	return client.Session{}, false
}

func panelChatTree(el myui.Element, pad float32, last bool) {
	el.DrawOver(func(p *myui.Painter, r myui.Rect) {
		x, y := r.X+pad-14, r.Y+r.H/2
		var line myui.Path
		line.MoveTo(x, r.Y-1).LineTo(x, y-6)
		line.QuadTo(x, y, x+6, y).LineTo(x+10, y)
		if !last {
			line.MoveTo(x, y-6).LineTo(x, r.Y+r.H+1)
		}
		p.StrokePath(&line, 1, colHairline)
	})
}

func (p *workspacePanel) sideGroup(key client.SidebarGroupKey, label func() string, pad float32, header, children func()) {
	folded := p.state.sideFolded
	open := myui.NewMemo(func() bool { return !slices.Contains(folded.Get(), key) })
	row := myui.Row().Style(s.Width(s.Fill), s.Height(30), s.Padding(0, 8, 0, pad), s.Align(s.Center), s.Gap(8), s.Radius(rheaRadiusControl), s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Expanded(open.Get).Label(label).OnClick(func() {
		if open.Peek() {
			folded.Set(append(slices.Clone(folded.Peek()), key))
		} else {
			folded.Set(withoutKey(folded.Peek(), key))
		}
	})
	if key.Section == "device" {
		panelChatTree(row, pad, true)
	}
	row.Children(header)
	animatedReveal(open.Get, false, children, nil)
}

func (p *workspacePanel) sideList() {
	expanded := p.state.sideExpanded
	type sideGroups struct {
		ids   []string
		items map[string][]client.Session
		count int
	}
	groups := myui.NewMemoFunc(func() sideGroups {
		byID := make(map[string]client.Session)
		for _, ss := range p.state.sideChats.Get() {
			byID[ss.ID] = ss
		}
		if p.parent != "" {
			for _, ss := range p.sessionsByH.Get()[p.host] {
				if ss.ParentSessionID == p.parent {
					byID[ss.ID] = ss
				}
			}
		}
		rows := make([]client.Session, 0, len(byID))
		for _, ss := range byID {
			rows = append(rows, ss)
		}
		slices.SortFunc(rows, func(a, b client.Session) int {
			if c := b.UpdatedAt.Compare(a.UpdatedAt); c != 0 {
				return c
			}
			if c := b.CreatedAt.Compare(a.CreatedAt); c != 0 {
				return c
			}
			return strings.Compare(a.ID, b.ID)
		})

		g := sideGroups{items: make(map[string][]client.Session), count: len(rows)}
		for _, ss := range rows {
			id := ss.WorkspaceID
			if _, ok := g.items[id]; !ok {
				g.ids = append(g.ids, id)
			}
			g.items[id] = append(g.items[id], ss)
		}
		return g
	}, nil)
	ids := myui.NewMemoFunc(func() []string { return groups.Get().ids }, slices.Equal[[]string])
	myui.Show(func() bool { return len(ids.Get()) > 0 }, func() {
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.Padding(20, 4, 6, 2), s.NoShrink(true),
		).Children(func() {
			myui.Row().Style(
				s.Height(24), s.Align(s.Center), s.Padding(0, 6), s.Radius(rheaRadiusKeycap), s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
				s.Cursor(s.CursorPointer), s.Grow(1),
			).Focusable().Role(myui.RoleButton).Expanded(expanded.Get).Label(p.tr("侧边对话分组", "Side chat group")).OnClick(func() {
				expanded.Set(!expanded.Peek())
			}).Children(func() {
				myui.Text(p.tr("侧边对话", "Side chats")).Style(s.Grow(1), s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(colTextTertiary))
				myui.Show(func() bool { return !expanded.Get() }, func() {
					myui.Text(func() string { return strconv.Itoa(groups.Get().count) }).Style(s.FontSize(11), s.TextColor(colTextSecondary))
				})
			})
			myui.Row().Style(
				s.Width(compactControl), s.Height(compactControl), s.Radius(rheaRadiusKeycap), s.Align(s.Center), s.Justify(s.Center),
				s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer), s.NoShrink(true),
			).Focusable().Role(myui.RoleButton).Label(p.tr("新建侧边对话", "New side chat")).OnClick(func() {
				p.openDraftSideChatTab()
			}).Children(func() {
				glyph(icPlus, 12, colTextTertiary)
			})
		})

		animatedReveal(expanded.Get, false, func() {
			myui.For(ids.Get, func(id string) string { return id }, func(id string) {
				ws := myui.NewMemo(func() client.Workspace { return p.workspaceFor(p.host, id) })
				name := func() string {
					if n := ws.Get().Name; n != "" {
						return n
					}
					return stringsFor(p.panelTarget.lang).NoProject
				}
				p.sideGroup(client.SidebarGroupKey{Workspace: id}, name, 8, func() {
					myui.DynamicOn(func() bool { return p.sidebarPrefs.Get().HideProject }, func(hidden bool) {
						myui.Dynamic(func() { sidebarProjectIcon(client.SidebarPrefs{HideProject: hidden}, ws.Get()) })
					})
					myui.Text(name).Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
				}, func() {
					p.sideGroup(client.SidebarGroupKey{Section: "device", Workspace: id, Host: p.host}, func() string { return p.name }, 28, func() {
						glyph(icLaptop, 13, colBarInk)
						myui.Text(p.name).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
					}, func() {
						items := myui.NewMemoFunc(func() []client.Session { return groups.Get().items[id] }, func(a, b []client.Session) bool { return reflect.DeepEqual(a, b) })
						myui.Dynamic(func() {
							rows := items.Get()
							for i, ss := range rows {
								p.sideSessionRow(ss, i == len(rows)-1)
							}
						})
					})
				})
			})
		}, nil)
	})
}

func (p *workspacePanel) sideSessionRow(ss client.Session, last bool) {
	cp := stringsFor(p.panelTarget.lang)
	isOpen := func() bool {
		for _, tab := range p.state.tabs.Get() {
			if tab.kind == tabSideChat && tab.sessionID == ss.ID {
				return true
			}
		}
		return false
	}
	row := menuTriggerRow().Style(
		s.Height(32), s.Align(s.Center), s.Gap(8), s.Padding(0, 8, 0, 48),
		s.When(isOpen, s.Background(colRowSelected)),
		s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)), s.Radius(rheaRadiusControl), s.Cursor(s.CursorPointer),
	).Focusable().Role(myui.RoleButton).Label(displaySessionTitle(cp, ss.Title)).OnClick(func() {
		p.openSideChatTab(ss)
	}).PopoverMenu(func(m *myui.Menu) {
		styleActionMenu(m)
		m.Item(p.tr("打开", "Open")).Icon(sidebarIcons[icPointer]).OnClick(func() { p.openSideChatTab(ss) })
		m.Item(p.tr("在主窗口打开", "Open in main")).Icon(sidebarIcons[icExternal]).OnClick(func() {
			p.inspectorExpanded.Set(false)
			p.selectSession(ss.Key(), false)
		})
		m.Separator()
		m.Item(sideDelete[p.panelTarget.lang]).Icon(sidebarIcons[icTrash]).Danger().OnClick(func() {
			p.deleteConfirm.Set(&ss)
		})
	})
	panelChatTree(row, 48, last)
	row.Children(func() {
		if ss.State == client.SessionRunning {
			thinkingSpinnerSized(13)
		} else if ss.State == client.SessionWaitingApproval || ss.State == client.SessionError {
			agentStatusIcon(ss.State, 13)
		} else {
			agentMark(ss.Provider, 13)
		}
		myui.Text(displaySessionTitle(cp, ss.Title)).Style(s.FontSize(12.5), s.Grow(1), s.MinWidth(0), s.MaxLines(1))
		myui.Text(formatSessionElapsed(ss, time.Now(), p.panelTarget.lang)).Style(s.FontSize(11), s.TextColor(colTextTertiary), s.NoShrink(true))
	})
}

// A lane owns the binding, not a second implementation of the transcript.
// Its lifetime is the tab's, so background turns and queued sends survive tab switches.
type conversationLane struct {
	shell                *App
	parent               string
	tab                  *panelTab
	panel                *workspacePanel
	splitPane            *splitPaneRuntime
	release, unsubscribe func()
	closed               bool
	loading              *myui.Signal[bool]
	ready, failed        *myui.Signal[bool]
}

func (l *conversationLane) syncTabMeta(ss client.Session) {
	if l.tab.sideStatus != nil {
		l.tab.sideStatus.Set(ss.State)
	}
	if ss.WorkspaceID != "" && l.tab.workspaceID != nil {
		l.tab.workspaceID.Set(ss.WorkspaceID)
	}
	if title := displaySessionTitle(l.shell.strPeek(), ss.Title); title != "" && l.tab.title.Peek() != title {
		l.tab.title.Set(title)
	}
}

func (l *conversationLane) laneApp() *App {
	if l.tab != nil && l.tab.conversation != nil {
		return l.tab.conversation
	}
	if l.splitPane != nil {
		return l.splitPane.app
	}
	return nil
}

func (l *conversationLane) close() {
	if l.closed {
		return
	}
	l.closed = true
	app := l.laneApp()
	if app != nil {
		app.compose.cancelAllRefills()
	}
	if l.unsubscribe != nil {
		unsub := l.unsubscribe
		l.unsubscribe = nil
		unsub()
	}
	if l.release != nil {
		rel := l.release
		l.release = nil
		rel()
	}
	if app != nil {
		app.resetFindBar()
		app.resetQuoteUI()
		app.stopRiseGlideTimer()
	}
}

func (a *App) conversationSnapshot(key client.SessionKey) (client.Session, []client.Item, []client.DiffFile, error) {
	if a.lane != nil {
		if sc, ok := a.client.(panelSnapshotter); ok {
			return sc.PanelSnapshot(key)
		}
	}
	return a.client.SessionDetail(key)
}

func (l *conversationLane) watch(key client.SessionKey) {
	if w, ok := l.shell.client.(panelSessionWatcher); ok {
		l.release = w.WatchPanelSession(key)
	}
}

func (l *conversationLane) created(a *App, ss client.Session, draft string, chats []chatMention, githubRefs []githubMention, quotes []quoteItem, files []protocol.Attachment, text string, opts client.SendOptions) {
	if l.closed {
		// Tab was closed while CreateSessionAt was in flight: clean up the unused orphan session/worktree.
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			_ = a.client.DeleteSession(ctx, ss.Key())
		}()
		return
	}
	l.tab.sessionID = ss.ID
	l.watch(ss.Key())
	l.panel.upsertSideChat(ss)
	l.syncTabMeta(ss)
	// A worktree may take seconds to create. Keep edits made after the first send.
	nextDraft, nextFiles, nextPaths, nextChats, nextGitHubRefs, nextQuotes := a.draft.Peek(), a.compose.files.Peek(), a.compose.currentFilePaths(), a.compose.chats.Peek(), a.compose.githubRefs.Peek(), a.compose.quotes.Peek()
	permission, effort := a.permission.Peek(), a.reasoningEffort.Peek()
	a.mountSession(ss.Key(), ss, nil, nil, false)
	a.permission.Set(permission)
	a.reasoningEffort.Set(effort)
	a.normalizePermissionFor(a.chatTargetHostPeek(), ss.Provider, ss)
	opts.PermissionMode = a.resolveComposerPermission(a.chatTargetHostPeek(), ss.Provider, ss, client.PermissionMode(a.permission.Peek()))
	a.draft.Set(draft)
	a.compose.chats.Set(chats)
	a.compose.setGitHubRefsForDraft(draft, githubRefs)
	a.compose.setQuotes(quotes)
	a.compose.setFiles(files, nil)
	sameFiles := slices.EqualFunc(nextFiles, files, func(x, y protocol.Attachment) bool {
		return x.Name == y.Name && x.MIME == y.MIME && bytes.Equal(x.Data, y.Data)
	})
	if a.sendPrepared(ss.Key(), text, opts) && (nextDraft != draft || !sameFiles || !slices.Equal(nextChats, chats) || !slices.Equal(nextGitHubRefs, githubRefs) || !slices.Equal(nextQuotes, quotes)) {
		a.draft.Set(nextDraft)
		a.compose.setFiles(nextFiles, nextPaths)
		a.compose.chats.Set(nextChats)
		a.compose.setGitHubRefsForDraft(nextDraft, nextGitHubRefs)
		a.compose.setQuotes(nextQuotes)
	}
}

func (p *workspacePanel) sideChatView(tab *panelTab) {
	_, ok := p.client.(sideClient)
	if !ok {
		return
	}
	if tab.conversation == nil {
		a := newConversationState(p.client, Options{Lang: p.panelTarget.lang, PictureStore: p.pictureStore, PickFiles: p.pickFiles, PickDirectory: p.pickDirectory, SaveAttachment: p.saveAttachment, OpenAttachment: p.openAttachment})
		tab.conversation = a
		l := &conversationLane{shell: p.App, parent: p.parent, tab: tab, panel: p, loading: myui.NewSignal(false), failed: myui.NewSignal(false), ready: myui.NewSignal(tab.sessionID == "")}
		a.lane = l
		a.ctx = p.ctx
		a.lang, a.themeMode, a.enterToSend = p.App.lang, p.themeMode, p.enterToSend
		a.agentPrefs = p.agentPrefs
		a.hosts, a.workspacesByH, a.sessionsByH = p.hosts, p.workspacesByH, p.sessionsByH
		a.activeHost = myui.NewSignal(p.host)
		a.draft, a.draftLocation, a.draftWorkspaceID = tab.draftText, tab.sideLocation, tab.workspaceID
		a.provider = myui.NewSignal(string(tab.provider))
		a.model = myui.NewSignal(tab.draftModel)
		a.permission = myui.NewSignal(p.permission.Peek())
		a.reasoningEffort = myui.NewSignal(p.reasoningEffort.Peek())
		a.seenErrorSessions = p.seenErrorSessions
		a.compose.shareWith(&p.compose)
		l.unsubscribe = p.subscribePanelEvents(func(ev client.Event) {
			if l.closed || ev.HostID != p.host || tab.sessionID == "" || ev.SessionID != tab.sessionID || ev.Kind == client.EventHostChanged {
				return
			}
			if !l.ready.Peek() {
				if ev.Kind == client.EventSessionReloaded {
					key := client.SessionKey{HostID: p.host, SessionID: tab.sessionID}
					if ss, items, diffs, err := a.conversationSnapshot(key); err == nil {
						a.mountSession(key, ss, items, diffs, false)
						l.syncTabMeta(ss)
						l.failed.Set(false)
						l.ready.Set(true)
					}
				}
				return
			}
			if ev.Kind == client.EventSessionUpdated && ev.Session != nil {
				l.syncTabMeta(*ev.Session)
				if l.panel != nil && (ev.Session.SideParentSessionID == l.parent || ev.Session.ParentSessionID == l.parent) {
					l.panel.upsertSideChat(*ev.Session)
				}
			}
			a.applyEvent(ev)
		})
		if tab.sessionID != "" {
			key := client.SessionKey{HostID: p.host, SessionID: tab.sessionID}
			l.watch(key)
			p.ctx.Post(l.load)
		}
	}
	a := tab.conversation
	a.lane.panel = p
	a.watchConversationDraft()
	myui.Show(func() bool { return !a.lane.ready.Get() && !a.lane.failed.Get() }, func() {
		panelLoading(p.tr("正在加载对话…", "Loading conversation…"))
	})
	myui.Show(a.lane.failed.Get, func() {
		myui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(24), s.Gap(12)).Children(func() {
			emptyMessage(icAlert, p.tr("无法加载侧边对话", "Couldn't load side chat"), "")
			sizedActionBtn(p.tr("重试", "Retry"), pickerDimension(toolbarControl, mobileTouchTarget), false, a.lane.load).Disabled(a.lane.loading.Get)
		})
	})
	myui.Show(a.lane.ready.Get, func() {
		pane := myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill))
		a.lanePane = pane
		p.App.visibleLane = a
		myui.OnCleanup(func() {
			a.lanePane = myui.Element{}
			if p.App.visibleLane == a {
				p.App.visibleLane = nil
			}
		})
		pane.Children(func() { a.transcriptPane(layoutDesktop) })
		a.paletteOverlay()
	})
}

func (a *App) shellApp() *App {
	if a.lane != nil {
		return a.lane.shell
	}
	return a
}

func (l *conversationLane) load() {
	if l.closed || l.loading.Peek() {
		return
	}
	l.loading.Set(true)
	a := l.tab.conversation
	c := a.client.(sideClient)
	key := client.SessionKey{HostID: l.panel.host, SessionID: l.tab.sessionID}
	l.failed.Set(false)
	go func() {
		_, _, err := c.PanelDetail(key)
		a.postUI(func() {
			l.loading.Set(false)
			if l.closed {
				return
			}
			if err != nil {
				l.failed.Set(true)
				a.setClientErr(err)
				return
			}
			ss, items, diffs, err := a.conversationSnapshot(key)
			if err != nil {
				l.failed.Set(true)
				a.setClientErr(err)
				return
			}
			a.mountSession(key, ss, items, diffs, false)
			l.syncTabMeta(ss)
			if l.panel != nil && (ss.SideParentSessionID == l.parent || ss.ParentSessionID == l.parent) {
				l.panel.upsertSideChat(ss)
			}
			l.ready.Set(true)
		})
	}()
}
