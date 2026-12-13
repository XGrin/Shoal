package ui

import (
	"bytes"
	"context"

	"slices"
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

func (p *workspacePanel) deleteSideChatSession(key client.SessionKey) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := p.client.DeleteSession(ctx, key); err != nil {
			p.postUI(func() { p.setClientErr(err) })
			return
		}
		p.postUI(func() {
			p.compose.purgeSession(key)
			p.deletePictures(key)
			p.pruneSessionFromPanels(key)
		})
	}()
}

func (p *workspacePanel) sideList() {
	expanded := myui.NewSignal(true)
	myui.Dynamic(func() {
		prefs := p.sidebarPrefs.Get()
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
		if len(byID) == 0 {
			return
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

		// Collapsible section heading with quick "+" new-side-chat button (matching Zeron panel/home.luau).
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.Padding(20, 4, 6, 8), s.NoShrink(true),
		).Children(func() {
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5),
				s.Cursor(s.CursorPointer), s.Grow(1),
			).Role(myui.RoleButton).Label(p.tr("侧边对话", "Side chats")).OnClick(func() {
				expanded.Set(!expanded.Peek())
			}).Children(func() {
				foldChevron(expanded.Get, 10, colTextTertiary)
				myui.Text(p.tr("侧边对话", "Side chats")).Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(colTextTertiary))
			})
			myui.Row().Style(
				s.Width(22), s.Height(22), s.Radius(6), s.Align(s.Center), s.Justify(s.Center),
				s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer), s.NoShrink(true),
			).Focusable().Role(myui.RoleButton).Label(p.tr("新建侧边对话", "New side chat")).OnClick(func() {
				p.openDraftSideChatTab()
			}).Children(func() {
				glyph(icPlus, 12, colTextTertiary)
			})
		})

		cp := stringsFor(p.panelTarget.lang)
		type wsGroup struct {
			wsID  string
			ws    client.Workspace
			items []client.Session
		}
		groupIdx := make(map[string]int)
		var groups []wsGroup
		for _, ss := range rows {
			idx, ok := groupIdx[ss.WorkspaceID]
			if !ok {
				idx = len(groups)
				groupIdx[ss.WorkspaceID] = idx
				groups = append(groups, wsGroup{wsID: ss.WorkspaceID, ws: p.workspaceFor(p.host, ss.WorkspaceID)})
			}
			groups[idx].items = append(groups[idx].items, ss)
		}
		myui.Show(expanded.Get, func() {
			myui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
				for _, g := range groups {
					ws := g.ws
					projName := ws.Name
					if projName == "" {
						projName = cp.NoProject
					}
					myui.Column().Style(s.Width(s.Fill), s.Gap(1)).Children(func() {
						myui.Row().Style(s.Height(30), s.Padding(0, 8), s.Align(s.Center), s.Gap(8)).Children(func() {
							if ws.ID != "" {
								projectTile(ws, 16)
							} else {
								sidebarProjectIcon(prefs, ws)
							}
							myui.Text(projName).Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.MaxLines(1))
						})
						device := myui.Row().Style(s.Height(28), s.Padding(0, 28), s.Gap(8), s.Align(s.Center))
						sidebarTree(device, 28, true)
						device.Children(func() {
							glyph(icLaptop, 13, colBarInk)
							myui.Text(p.name).Style(s.FontSize(12), s.TextColor(colTextSecondary))
						})
						for i, ss := range g.items {
							ss := ss
							isOpen := func() bool {
								for _, tab := range p.state.tabs.Get() {
									if tab.kind == tabSideChat && tab.sessionID == ss.ID {
										return true
									}
								}
								return false
							}
							row := myui.Row().Style(
								s.Height(32), s.Align(s.Center), s.Gap(8), s.Padding(0, 8, 0, 48),
								s.When(isOpen, s.Background(colSurfaceSubtle)),
								s.Hover(s.Background(colRowHover)), s.Radius(7), s.Cursor(s.CursorPointer),
							).Focusable().Role(myui.RoleButton).Label(displaySessionTitle(cp, ss.Title)).OnClick(func() {
								p.openSideChatTab(ss)
							}).ContextMenu(func(m *myui.Menu) {
								m.Item(p.tr("打开", "Open")).OnClick(func() { p.openSideChatTab(ss) })
								m.Item(p.tr("在主窗口打开", "Open in main")).OnClick(func() {
									p.inspectorExpanded.Set(false)
									p.selectSession(ss.Key(), false)
								})
								m.Separator()
								m.Item(p.tr("删除", "Delete")).Danger().OnClick(func() {
									p.deleteSideChatSession(ss.Key())
								})
							})
							sidebarTree(row, 48, i == len(g.items)-1)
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
					})
				}
			})
		})
	})
}

// A lane owns the binding, not a second implementation of the transcript.
// Its lifetime is the tab's, so background turns and queued sends survive tab switches.
type conversationLane struct {
	shell                *App
	parent               string
	tab                  *panelTab
	panel                *workspacePanel
	release, unsubscribe func()
	closed               bool
	loading              bool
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

func (l *conversationLane) close() {
	l.closed = true
	if l.unsubscribe != nil {
		l.unsubscribe()
	}
	if l.release != nil {
		l.release()
	}
	l.tab.conversation.stopRiseGlideTimer()
}

func (a *App) conversationSnapshot(key client.SessionKey) (client.Session, []client.Item, []client.DiffFile, error) {
	if a.lane != nil {
		return a.client.(sideClient).PanelSnapshot(key)
	}
	return a.client.SessionDetail(key)
}

func (l *conversationLane) watch(key client.SessionKey) {
	if w, ok := l.shell.client.(panelSessionWatcher); ok {
		l.release = w.WatchPanelSession(key)
	}
}

func (l *conversationLane) created(a *App, ss client.Session, draft string, chats []chatMention, files []protocol.Attachment, text string, opts client.SendOptions) {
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
	nextDraft, nextFiles, nextChats := a.draft.Peek(), a.compose.files.Peek(), a.compose.chats.Peek()
	permission, effort := a.permission.Peek(), a.reasoningEffort.Peek()
	a.mountSession(ss.Key(), ss, nil, nil, false)
	a.permission.Set(permission)
	a.reasoningEffort.Set(effort)
	a.normalizePermissionFor(a.currentHostPeek(), ss.Provider, ss)
	opts.PermissionMode = a.resolveComposerPermission(a.currentHostPeek(), ss.Provider, ss, client.PermissionMode(a.permission.Peek()))
	a.draft.Set(draft)
	a.compose.chats.Set(chats)
	a.compose.files.Set(files)
	sameFiles := slices.EqualFunc(nextFiles, files, func(x, y protocol.Attachment) bool {
		return x.Name == y.Name && x.MIME == y.MIME && bytes.Equal(x.Data, y.Data)
	})
	if a.sendPrepared(ss.Key(), text, opts) && (nextDraft != draft || !sameFiles || !slices.Equal(nextChats, chats)) {
		a.draft.Set(nextDraft)
		a.compose.files.Set(nextFiles)
		a.compose.chats.Set(nextChats)
	}
}

func (p *workspacePanel) sideChatView(tab *panelTab) {
	_, ok := p.client.(sideClient)
	if !ok {
		return
	}
	if tab.conversation == nil {
		a := newConversationState(p.client, Options{Lang: p.panelTarget.lang, PictureStore: p.pictureStore, PickFiles: p.pickFiles, PickDirectory: p.pickDirectory})
		tab.conversation = a
		l := &conversationLane{shell: p.App, parent: p.parent, tab: tab, panel: p, failed: myui.NewSignal(false), ready: myui.NewSignal(tab.sessionID == "")}
		a.lane = l
		a.ctx = p.ctx
		a.lang, a.themeMode, a.enterToSend = p.App.lang, p.themeMode, p.enterToSend
		a.agentPrefs, a.getAgentPrefs, a.setAgentPrefs = p.agentPrefs, p.getAgentPrefs, p.setAgentPrefs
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
			l.load()
		}
	}
	a := tab.conversation
	a.lane.panel = p
	a.watchConversationDraft()
	myui.Show(a.lane.failed.Get, func() {
		panelButton(p.tr("重新加载", "Reload"), a.lane.load)
	})
	myui.Show(a.lane.ready.Get, func() {
		pane := myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill))
		p.App.visibleLane = a
		myui.OnCleanup(func() {
			if p.App.visibleLane == a {
				p.App.visibleLane = nil
			}
		})
		pane.OnKey(func(k myui.KeyEvent) bool {
			return k.Mods == 0 && !k.Repeat && a.approvalKey(k.Key)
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
	if l.closed || l.loading {
		return
	}
	l.loading = true
	a := l.tab.conversation
	c := a.client.(sideClient)
	key := client.SessionKey{HostID: l.panel.host, SessionID: l.tab.sessionID}
	l.failed.Set(false)
	go func() {
		_, _, err := c.PanelDetail(key)
		a.postUI(func() {
			l.loading = false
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
