package ui

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

func (p *workspacePanel) loadSideChats() {
	c, ok := p.client.(sideClient)
	if !ok || p.parent == "" || p.host == "" || p.state.sideChatsLoading {
		return
	}
	p.state.sideChatsLoading = true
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
			p.state.sideChatsLoaded = true
			p.state.sideChats.Set(list)
			// Close any open side-chat tabs whose sessions were deleted remotely.
			alive := make(map[string]bool, len(list))
			for _, ss := range list {
				alive[ss.ID] = true
			}
			for _, tab := range slices.Clone(p.state.tabs.Peek()) {
				if tab.kind == tabSideChat && tab.sessionID != "" && !alive[tab.sessionID] {
					p.state.closeTab(tab.id)
				}
			}
		})
	}()
}

func (p *workspacePanel) upsertSideChat(ss client.Session) {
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

func (p *workspacePanel) sideList() {
	expanded := myui.NewSignal(true)
	myui.Dynamic(func() {
		prefs := p.sidebarPrefs.Get()
		rows := p.state.sideChats.Get()
		if len(rows) == 0 {
			return
		}

		// Collapsible section heading
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5),
			s.Padding(20, 8, 6, 8), s.Cursor(s.CursorPointer), s.NoShrink(true),
		).Role(myui.RoleButton).Label(p.tr("侧边对话", "Side chats")).OnClick(func() {
			expanded.Set(!expanded.Peek())
		}).Children(func() {
			foldChevron(expanded.Get, 10, colTextTertiary)
			myui.Text(p.tr("侧边对话", "Side chats")).Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(colTextTertiary))
		})

		ws := p.workspaceFor(p.host, p.workspace)
		cp := stringsFor(p.panelTarget.lang)
		myui.Show(expanded.Get, func() {
			myui.Column().Style(s.Width(s.Fill), s.Gap(1)).Children(func() {
				myui.Row().Style(s.Height(30), s.Padding(0, 8), s.Align(s.Center), s.Gap(8)).Children(func() {
					if ws.ID != "" {
						projectTile(ws, 16)
					} else {
						sidebarProjectIcon(prefs, ws)
					}
					myui.Text(p.project).Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.MaxLines(1))
				})
				device := myui.Row().Style(s.Height(28), s.Padding(0, 28), s.Gap(8), s.Align(s.Center))
				sidebarTree(device, 28, true)
				device.Children(func() {
					glyph(icLaptop, 13, colBarInk)
					myui.Text(p.name).Style(s.FontSize(12), s.TextColor(colTextSecondary))
				})
				for i, ss := range rows {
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
						m.Item(p.tr("在主窗口打开", "Open in main")).OnClick(func() { p.selectSession(ss.Key(), false) })
						m.Separator()
						m.Item(p.tr("删除", "Delete")).Danger().OnClick(func() {
							go func() {
								ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
								defer cancel()
								if err := p.client.DeleteSession(ctx, ss.Key()); err != nil {
									p.postUI(func() { p.setClientErr(err) })
									return
								}
								p.postUI(func() {
									if tab := p.state.findSideChat(ss.ID); tab != nil {
										p.state.closeTab(tab.id)
									}
									cur := p.state.sideChats.Peek()
									next := make([]client.Session, 0, len(cur))
									for _, item := range cur {
										if item.ID != ss.ID {
											next = append(next, item)
										}
									}
									p.state.sideChats.Set(next)
								})
							}()
						})
					})
					sidebarTree(row, 48, i == len(rows)-1)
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
		})
	})
}

type sideClient interface {
	ListSideChats(context.Context, client.SessionKey) ([]client.Session, error)
	PanelDetail(client.SessionKey) (client.Session, []client.Item, error)
	PanelSnapshot(client.SessionKey) (client.Session, []client.Item, []client.DiffFile, error)
}

// sideChatView reuses the exact same Zeron-aligned transcript rows, permission trigger,
// model/effort picker, and capsule composer styling as the main conversation pane.
func (p *workspacePanel) sideChatView(tab *panelTab) {
	c, ok := p.client.(sideClient)
	if !ok {
		return
	}
	if tab.draftText == nil {
		tab.draftText = myui.NewSignal("")
	}
	initProv := string(tab.provider)
	if initProv == "" {
		initProv = p.provider.Peek()
	}
	initModel := tab.draftModel
	if initModel == "" {
		initModel = p.model.Peek()
	}

	sessionID := myui.NewSignal(tab.sessionID)
	provSig := myui.NewSignal(initProv)
	modelSig := myui.NewSignal(initModel)
	effortSig := myui.NewSignal(p.reasoningEffort.Peek())
	permSig := myui.NewSignal(p.permission.Peek())
	permOpen := myui.NewSignal(false)
	modelOpen := myui.NewSignal(false)
	pickerTab := myui.NewSignal(initProv)
	searchQ := myui.NewSignal("")
	draft := tab.draftText
	session := myui.NewSignalFunc(client.Session{}, sameSideSessionMeta)
	pending := myui.NewSignal(false)
	rows := myui.NewSignalFunc([]*transcriptRow{}, slices.Equal)
	byID := map[string]*transcriptRow{}
	mounted := true

	hostFn := func() client.Host {
		for _, h := range p.hosts.Get() {
			if h.ID == p.host {
				return h
			}
		}
		return p.chatTargetHost()
	}

	currentKey := func() client.SessionKey {
		return client.SessionKey{HostID: p.host, SessionID: sessionID.Peek()}
	}

	pendingApproval := func() *client.Approval {
		for _, r := range rows.Get() {
			if r.kind == client.ItemApproval && r.approval != nil && r.decision != nil && r.decision.Get() == client.ApprovalPending {
				return r.approval
			}
		}
		return nil
	}

	syncView := func() {
		key := currentKey()
		if key.SessionID == "" {
			return
		}
		ss, items, _, err := c.PanelSnapshot(key)
		if err != nil {
			p.setClientErr(err)
			return
		}
		if session.Peek().ID == "" {
			if ss.Draft != "" && draft.Peek() == "" {
				draft.Set(ss.Draft)
			}
			if ss.Provider != "" {
				provSig.Set(string(ss.Provider))
			}
			if m := p.sessionModel(ss); m != "" {
				modelSig.Set(m)
			}
			if ss.PermissionMode != "" {
				permSig.Set(string(ss.PermissionMode))
			}
		}
		session.Set(ss)
		if ss.Provider != "" {
			tab.provider = ss.Provider
		}
		if t := displaySessionTitle(stringsFor(p.panelTarget.lang), ss.Title); t != "" && tab.title.Peek() != t {
			tab.title.Set(t)
		}
		out := make([]*transcriptRow, 0, len(items))
		for _, it := range items {
			if it.Markdown == "" && it.Tool == nil && it.Approval == nil && it.Notice == nil {
				continue
			}
			r, found := byID[it.ID]
			if !found {
				r = newTranscriptRow(it)
				byID[it.ID] = r
			} else {
				if r.text.Peek() != it.Markdown {
					r.text.Set(it.Markdown)
				}
				if r.done.Peek() == it.Streaming {
					r.done.Set(!it.Streaming)
				}
				if it.Tool != nil {
					r.updateTool(it.Tool)
				}
				if it.Approval != nil && r.decision != nil {
					r.decision.Set(it.Approval.Decision)
				}
				if it.Notice != nil && r.notice != nil {
					r.notice.Set(*it.Notice)
				}
			}
			out = append(out, r)
		}
		rows.Set(out)
	}

	// Keep tab draft metadata synced when user picks provider/model before first send.
	myui.Watch(func() [2]string { return [2]string{provSig.Get(), modelSig.Get()} }, func(v, _ [2]string) {
		tab.provider = client.Provider(v[0])
		tab.draftModel = v[1]
	})

	unsub := p.subscribePanelEvents(func(ev client.Event) {
		sid := sessionID.Peek()
		if sid != "" && ev.HostID == p.host && ev.SessionID == sid {
			syncView()
		}
	})
	myui.OnCleanup(func() {
		mounted = false
		unsub()
		if key := currentKey(); key.SessionID != "" && !pending.Peek() {
			p.client.SaveDraft(key, draft.Peek())
		}
	})

	if initialKey := currentKey(); initialKey.SessionID != "" {
		go func() {
			_, _, err := c.PanelDetail(initialKey)
			p.postUI(func() {
				if !mounted {
					return
				}
				if err != nil {
					p.setClientErr(err)
					return
				}
				syncView()
			})
		}()
	}

	resolveApproval := func(approvalID string, approve bool) {
		key := currentKey()
		if key.SessionID == "" {
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if err := p.client.ResolveApproval(ctx, key, approvalID, approve); err != nil {
				p.postUI(func() { p.setClientErr(err) })
				return
			}
			p.postUI(func() {
				if mounted {
					syncView()
				}
			})
		}()
	}

	sendOptions := func(prov client.Provider, mdl string) client.SendOptions {
		h := p.hostByIDPeek(p.host)
		eff := ""
		if p.modelSupportsEffort(h, prov, mdl) {
			levels := p.effortLevelsFor(h, prov, mdl)
			eff = effortValueAt(levels, effortSig.Peek())
		}
		return client.SendOptions{
			Provider:        prov,
			Model:           mdl,
			PermissionMode:  client.PermissionMode(permSig.Peek()),
			ReasoningEffort: eff,
		}
	}

	send := func() {
		if pending.Peek() {
			return
		}
		ss := session.Peek()
		sid := sessionID.Peek()
		stop := sid != "" && ss.State == client.SessionRunning
		text := strings.TrimSpace(draft.Peek())
		if !stop && text == "" {
			return
		}
		prov := client.Provider(provSig.Peek())
		mdl := modelSig.Peek()

		if sid == "" {
			// Ephemeral draft side chat: materialize session only when the first message is actually sent.
			if p.activeSessionProjectRemovedPeek() {
				p.setClientErr(client.ErrWorkspaceRequired)
				return
			}
			manager, ok := p.client.(client.SessionLocationManager)
			if !ok {
				return
			}
			loc := client.SessionLocation{
				NoProject:           p.workspace == "",
				SideParentSessionID: p.parent,
			}
			if !loc.NoProject && p.dir != p.root {
				loc.WorktreePath = p.dir
			}
			opts := sendOptions(prov, mdl)
			pending.Set(true)
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
				defer cancel()
				created, err := manager.CreateSessionAt(ctx, p.host, p.workspace, prov, mdl, loc)
				if err != nil {
					p.postUI(func() {
						pending.Set(false)
						p.setClientErr(err)
					})
					return
				}
				opts.Provider = created.Provider
				sendErr := p.client.SendMessage(ctx, created.Key(), text, opts)
				p.postUI(func() {
					pending.Set(false)
					oldTabID := tab.id
					tab.id = "side-" + created.ID
					tab.sessionID = created.ID
					tab.provider = created.Provider
					tab.draftModel = mdl
					if p.state.activeTabID.Peek() == oldTabID {
						p.state.activeTabID.Set(tab.id)
					}
					p.state.tabs.Set(slices.Clone(p.state.tabs.Peek()))
					if sendErr == nil {
						draft.Set("")
					}
					if p.parent != "" {
						p.upsertSideChat(created)
					} else {
						p.refreshDirectory()
					}
					if mounted {
						sessionID.Set(created.ID)
						session.Set(created)
						provSig.Set(string(created.Provider))
						if sendErr != nil {
							p.setClientErr(sendErr)
						}
						go func() {
							_, _, _ = c.PanelDetail(created.Key())
							p.postUI(func() {
								if mounted {
									syncView()
								}
							})
						}()
					} else if sendErr != nil {
						p.setClientErr(sendErr)
						p.client.SaveDraft(created.Key(), text)
					}
				})
			}()
			return
		}

		key := currentKey()
		opts := sendOptions(prov, mdl)
		pending.Set(true)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			var err error
			if stop {
				err = p.client.CancelTurn(ctx, key)
			} else {
				err = p.client.SendMessage(ctx, key, text, opts)
			}
			p.postUI(func() {
				pending.Set(false)
				if err != nil {
					p.setClientErr(err)
					if !mounted && !stop {
						p.client.SaveDraft(key, text)
					}
					return
				}
				if !stop {
					draft.Set("")
				}
				if mounted {
					syncView()
				}
			})
		}()
	}

	myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Background(colCanvasBg)).Children(func() {
		// Transcript list reusing main chat's centered measure, bubbles, streaming markdown,
		// collapsible thought/tool renderers, and hover timestamp+copy action strip.
		myui.List(rows.Get, func(r *transcriptRow) string { return r.id }, func(r *transcriptRow, _ myui.ListRow) {
			myui.Column().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
				myui.Column().Style(s.Width(s.Fill), s.MaxWidth(conversationWidth)).Children(func() {
					p.renderSideTranscriptRow(r, session.Get)
				})
			})
		}).FollowEnd().
			RowStyle(s.Padding(2, 18)).
			Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(12, 0, 8, 0))

		// Subtle working indicator matching main transcript turn progress.
		myui.Show(func() bool {
			return sessionID.Get() != "" && session.Get().State == client.SessionRunning
		}, func() {
			myui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Padding(0, 18, 6, 18), s.NoShrink(true)).Children(func() {
				myui.Row().Style(s.Width(s.Fill), s.MaxWidth(conversationWidth), s.Align(s.Center), s.Gap(7)).Children(func() {
					thinkingSpinnerSized(13)
					myui.Text(p.tr("思考中…", "Thinking…")).Style(s.FontSize(12.5), s.TextColor(colTextTertiary))
				})
			})
		})

		// Composer dock identical to main composer.go:
		// optional approval dock + seamless Radius(25) capsule + quiet Permission/OpenInMain/Model footer.
		myui.Column().Style(
			s.Width(s.Fill), s.Align(s.Center), s.NoShrink(true),
			s.Padding(0, 14, 10, 14),
		).Children(func() {
			myui.Column().Style(s.Width(s.Fill), s.MaxWidth(conversationWidth), s.Gap(composerInnerGap)).Children(func() {
				// Inline approval card right above composer when waiting for approval
				myui.Show(func() bool { return pendingApproval() != nil }, func() {
					myui.Dynamic(func() {
						ap := pendingApproval()
						if ap == nil {
							return
						}
						myui.Column().Style(
							s.Width(s.Fill), s.Padding(12, 14), s.Radius(16), s.Gap(8),
							s.Background(colComposerBg), s.BorderWidth(1), s.BorderColor(colComposerEdge),
							s.Shadow(colComposerLift),
						).Children(func() {
							myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6)).Children(func() {
								glyph(icStatusApproval, 14, s.Palette.Warning)
								title := ap.ToolName
								if title == "" {
									title = p.tr("需要审批", "Approval required")
								}
								myui.Text(title).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.MaxLines(2), s.Grow(1))
							})
							if detail := strings.TrimSpace(ap.Command); detail != "" {
								myui.Text(detail).Selectable().Style(s.Font("monospace"), s.FontSize(12), s.TextColor(colTextSecondary), s.MaxLines(4))
							} else if reason := strings.TrimSpace(ap.Reason); reason != "" {
								myui.Text(reason).Selectable().Style(s.FontSize(12), s.TextColor(colTextSecondary), s.MaxLines(4))
							}
							myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.End), s.Gap(6)).Children(func() {
								quietActionPill(p.tr("拒绝", "Deny"), false, func() { resolveApproval(ap.ID, false) })
								quietActionPill(p.tr("允许", "Allow"), true, func() { resolveApproval(ap.ID, true) })
							})
						})
					})
				})

				expanded := myui.NewSignal(false)
				progress := myui.AnimateTo(func() float32 {
					if expanded.Get() {
						return 1
					}
					return 0
				}, myui.Animation{Duration: 180 * time.Millisecond, Ease: myui.EaseOut})

				card := myui.Column().Style(
					s.Width(s.Fill), s.Radius(25), s.Position(s.Relative),
					s.Background(colComposerBg), s.BorderWidth(1), s.BorderColor(colComposerEdge),
					s.Shadow(colComposerLift),
					s.Dynamic(func() s.Attr {
						v := progress.Get()
						return s.Padding(11.5+4.5*v, 45.5-29.5*v, 11.5+34.5*v, 16)
					}),
				)
				cardSize := card.Size()
				card.Children(func() {
					ta := myui.TextArea(draft).Lines(1, 12).
						Placeholder(func() string { return p.str().ComposerHint })
					ta.OnTextKey(func(k myui.TextKey) bool {
						if k.Key != myui.KeyEnter {
							return false
						}
						sendMods := myui.Cmd
						if p.enterToSend.Peek() {
							sendMods = 0
						}
						if k.Mods == sendMods || k.Mods == myui.Ctrl {
							if session.Peek().State != client.SessionRunning {
								send()
							}
							return true
						}
						if k.Mods == myui.Cmd || k.Mods == myui.Shift || k.Mods == 0 {
							start, end := ta.TextSelection()
							ta.ReplaceText(markdownBreak(k.Text(), start, end))
							return true
						}
						return false
					})
					ta.Disabled(pending.Get).Style(
						s.Width(s.Fill),
						s.MinHeight(func() float32 { return 24 + 32*progress.Get() }),
						s.MaxHeight(200),
						s.Background(s.Transparent), s.BorderWidth(0),
						s.Padding(2, 0), s.FontSize(14),
					)

					myui.Watch(func() bool {
						text := draft.Get()
						width := cardSize.Get().Width
						if strings.Contains(text, "\n") {
							return true
						}
						if width <= 0 || text == "" {
							return false
						}
						room := width - 66
						if expanded.Peek() {
							room -= 16
						}
						return myui.Current().ShapeText(text, s.FontSize(14), 0).Width > room
					}, func(v, _ bool) { expanded.Set(v) })

					// Circular Send / Stop button matching main sendCircleButton()
					myui.Row().Style(s.Position(s.Absolute), s.Right(9.5), s.Bottom(9.5), s.Align(s.Center)).Children(func() {
						myui.Dynamic(func() {
							ss := session.Get()
							isRunning := sessionID.Get() != "" && ss.State == client.SessionRunning
							canSend := !pending.Get() && (isRunning || strings.TrimSpace(draft.Get()) != "")
							bg := colPrimaryBg
							ink := colPrimaryInk
							if !canSend {
								bg = colRowSelected
								ink = colTextTertiary
							}
							lbl := p.tr("发送", "Send")
							ic := icArrowUp
							if isRunning {
								lbl = p.tr("停止", "Stop")
								ic = icStop
							}
							myui.Row().Style(
								s.Width(28), s.Height(28), s.Radius(14), s.NoShrink(true),
								s.Align(s.Center), s.Justify(s.Center),
								s.Background(bg),
								s.When(canSend, s.Hover(s.Background(colPrimaryHover)), s.Cursor(s.CursorPointer)),
							).Focusable().Role(myui.RoleButton).Label(lbl).OnClick(func() {
								if canSend {
									send()
								}
							}).Children(func() {
								glyph(ic, 14, ink)
							})
						})
					})
				})

				// Exact same quiet footer strip as main composer:
				// [🔒 Permission]  [↗ Open in main]  ..............  [✦ Model · High]
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
					s.Padding(0, 4), s.Gap(8), s.Width(s.Fill),
				).Children(func() {
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.MinWidth(0), s.Grow(1)).Children(func() {
						p.permissionTriggerWith(hostFn, provSig, permSig, permOpen, session.Get)
						myui.Show(func() bool { return sessionID.Get() != "" }, func() {
							myui.Row().Style(
								s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5),
								s.Height(26), s.Padding(0, 8), s.Radius(7), s.NoShrink(true),
								s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer),
							).Focusable().Role(myui.RoleButton).Label(p.tr("在主窗口打开", "Open in main")).OnClick(func() {
								if key := currentKey(); key.SessionID != "" {
									p.selectSession(key, false)
								}
							}).Children(func() {
								glyph(icExternal, 12.5, colTextTertiary)
								myui.Text(p.tr("在主窗口打开", "Open in main")).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.NoWrap(true))
							})
						})
					})

					// Directly reuses the full main-chat Zeron Model & Reasoning Effort picker!
					p.modelTriggerWith(composerModelBinding{
						host:       hostFn,
						provider:   provSig,
						model:      modelSig,
						effort:     effortSig,
						permission: permSig,
						menuOpen:   modelOpen,
						pickerTab:  pickerTab,
						searchQ:    searchQ,
						session:    session.Get,
						hasMsgs:    func() bool { return len(rows.Get()) > 0 },
					})
				})
			})
		})
	})
}

func sameSideSessionMeta(a, b client.Session) bool {
	return a.HostID == b.HostID &&
		a.ID == b.ID &&
		a.WorkspaceID == b.WorkspaceID &&
		a.Provider == b.Provider &&
		a.Model == b.Model &&
		a.PermissionMode == b.PermissionMode &&
		a.Title == b.Title &&
		a.State == b.State &&
		a.ActiveTurnID == b.ActiveTurnID &&
		a.ErrorMessage == b.ErrorMessage &&
		a.SideParentSessionID == b.SideParentSessionID
}

func (p *workspacePanel) renderSideTranscriptRow(r *transcriptRow, sessFn func() client.Session) {
	mode := layoutDesktop
	if p.ctx != nil && classifyWidth(p.ctx.Size().Peek().Width) == layoutMobile {
		mode = layoutMobile
	}
	switch r.kind {
	case client.ItemUserMessage:
		hovered := myui.NewSignal(false)
		myui.Column().Style(s.Width(s.Fill)).OnHover(func(inside bool) {
			hovered.Set(inside)
		}).Children(func() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Width(s.Fill), s.Padding(6, 0, 0, 0)).Children(func() {
				myui.Column().Style(
					s.MaxWidth(s.Percent(82)), s.Padding(9, 14), s.Radius(18),
					s.Background(colUserBubble),
				).Children(func() {
					myui.Text(r.text.Get).Selectable().Style(s.FontSize(14), s.LineHeight(1.45))
				})
			})
			p.renderMessageActionStrip(r, true, hovered, nil, mode)
		})

	case client.ItemAssistantMessage:
		hovered := myui.NewSignal(false)
		myui.Column().Style(s.Width(s.Fill)).OnHover(func(inside bool) {
			hovered.Set(inside)
		}).Children(func() {
			var revealed myui.Reader[bool]
			myui.Column().Style(s.Width(s.Fill), s.Padding(6, 0, 0, 0)).Children(func() {
				md := markdown.Stream(r.text, r.done, &p.mdOpts)
				revealed = md.Revealed()
			})
			p.renderMessageActionStrip(r, false, hovered, revealed, mode)
		})

	case client.ItemThinking:
		p.renderThoughtFor(r, false)

	case client.ItemToolCall:
		if r.tool != nil {
			p.renderToolActivityFor(r, sessFn, false)
		}

	case client.ItemApproval:
		p.renderApprovalRecord(r)

	case client.ItemStatusNotice:
		if from, to, ok := r.providerSwitch(); ok {
			p.renderProviderSwitch(from, to)
		} else if r.notice != nil {
			myui.Dynamic(func() {
				n := r.notice.Get()
				txt := n.Title
				if n.Detail != "" {
					if txt != "" {
						txt += " · " + n.Detail
					} else {
						txt = n.Detail
					}
				}
				col := colTextTertiary
				if n.IsError {
					col = s.Palette.Danger
				}
				myui.Text(txt).Style(s.FontSize(12), s.TextColor(col), s.Padding(4, 0))
			})
		}
	}
}
