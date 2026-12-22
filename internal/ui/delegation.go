package ui

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

func isSubagentActive(state client.SessionState) bool {
	return state == client.SessionRunning || state == client.SessionWaitingApproval
}

func splitSubagents(children []subagentEntry) (active, finished []subagentEntry) {
	for _, c := range children {
		if isSubagentActive(c.State) {
			active = append(active, c)
		} else {
			finished = append(finished, c)
		}
	}
	return active, finished
}

func collectSubagents(parent client.SessionKey, hostSessions []client.Session, rows []*transcriptRow, reactive bool) []subagentEntry {
	if parent.SessionID == "" {
		return nil
	}
	var byID map[string]subagentEntry
	for _, child := range hostSessions {
		if child.ParentSessionID == parent.SessionID {
			if byID == nil {
				byID = make(map[string]subagentEntry)
			}
			byID[child.ID] = subagentEntry{Session: child}
		}
	}
	for _, row := range rows {
		if row.notice == nil {
			continue
		}
		var notice client.StatusNotice
		if reactive {
			notice = row.notice.Get()
		} else {
			notice = row.notice.Peek()
		}
		if notice.ChildSessionID == "" {
			continue
		}
		if byID == nil {
			byID = make(map[string]subagentEntry)
		}
		child := byID[notice.ChildSessionID]
		child.ID = notice.ChildSessionID
		child.HostID = parent.HostID
		if protocol.IsPlaceholderTitle(child.Title) {
			child.Title = notice.Title
		}
		if child.Provider == "" && notice.Provider != "" {
			child.Provider = notice.Provider
		}
		child.State = subagentState(notice.Detail, child.State)
		child.started = row.createdAt
		child.notice = notice
		byID[child.ID] = child
	}
	if len(byID) == 0 {
		return nil
	}
	children := slices.Collect(maps.Values(byID))
	slices.SortFunc(children, func(left, right subagentEntry) int {
		if left.State == client.SessionWaitingApproval && right.State != client.SessionWaitingApproval {
			return -1
		}
		if right.State == client.SessionWaitingApproval && left.State != client.SessionWaitingApproval {
			return 1
		}
		if order := right.UpdatedAt.Compare(left.UpdatedAt); order != 0 {
			return order
		}
		return strings.Compare(left.ID, right.ID)
	})
	return children
}

func pendingSubagentApprovalID(children []subagentEntry) string {
	for _, c := range children {
		if c.State == client.SessionWaitingApproval {
			return c.ID
		}
	}
	return ""
}

func (a *App) hasActiveSubagentPeek() bool {
	parent := a.activeKey.Peek()
	children := collectSubagents(parent, a.sessionsByH.Peek()[parent.HostID], a.transcriptIndex.noticeRows, false)
	for _, c := range children {
		if isSubagentActive(c.State) {
			return true
		}
	}
	return false
}

func (a *App) hasPendingSubagentApproval() bool {
	parent := a.activeKey.Peek()
	children := collectSubagents(parent, a.sessionsByH.Peek()[parent.HostID], a.transcriptIndex.noticeRows, false)
	return pendingSubagentApprovalID(children) != ""
}

func (a *App) delegationDock(open *myui.Signal[bool], metrics *composerDockMetrics, mode layoutMode) {
	type dockTriggerState struct {
		parent      client.SessionKey
		hasChildren bool
		pendingID   string
	}
	children := myui.NewMemoFunc(func() []subagentEntry {
		parent := a.activeKey.Get()
		a.rows.Get()
		return collectSubagents(parent, a.sessionsByH.Get()[parent.HostID], a.transcriptIndex.noticeRows, true)
	}, func(a, b []subagentEntry) bool { return reflect.DeepEqual(a, b) })
	hasActiveChildren := func() bool {
		for _, c := range children.Get() {
			if isSubagentActive(c.State) {
				return true
			}
		}
		return false
	}
	// Align with Zeron's composer_dock.luau `present()`: show the Subagents dock only while
	// at least one subagent is active, or while the user still has the tray expanded after
	// subagents finish (collapsing it hides the pill cleanly).
	dockVisible := func() bool {
		if hasActiveChildren() {
			return true
		}
		return len(children.Get()) > 0 && open.Get()
	}
	myui.Watch(func() dockTriggerState {
		list := children.Get()
		return dockTriggerState{
			parent:      a.activeKey.Get(),
			hasChildren: len(list) > 0,
			pendingID:   pendingSubagentApprovalID(list),
		}
	}, func(cur, prev dockTriggerState) {
		switch {
		case cur.parent != prev.parent:
			open.Set(cur.pendingID != "")
		case !cur.hasChildren:
			open.Set(false)
		case cur.pendingID != "" && cur.pendingID != prev.pendingID:
			open.Set(true)
		}
	})
	if metrics != nil {
		myui.Watch(func() bool {
			return a.parentPillID() != ""
		}, func(hasParent, _ bool) {
			metrics.hasParentPill.Set(hasParent)
		})
		myui.Watch(dockVisible, func(visible, _ bool) {
			metrics.hasSubagentPill.Set(visible)
		})
	}
	pillShiftX := func() float32 {
		if _, paired := pairedDockPillWidth(mode, metrics, a.pendingApproval() != nil || a.pendingInterruptedNotice() != nil); paired {
			return (metrics.jumpWidth.Get() + composerDockGap) / 2
		}
		return 0
	}
	pillShiftAnim := myui.Animate(&myui.Transition{
		Animation: myui.Animation{Duration: 220 * time.Millisecond, Ease: myui.CubicBezier(.165, .84, .44, 1)},
		Pose:      true,
	})
	myui.DynamicOn(a.activeKey.Get, func(parent client.SessionKey) {
		if parent.SessionID == "" {
			return
		}
		showFinished := myui.NewSignal(false)
		myui.DynamicOn(a.parentPillID, func(id string) {
			if id != "" {
				myui.Row().PassThrough(true).Style(s.Width(s.Fill), s.Justify(s.Center)).Children(func() {
					btn := myui.ButtonBase().Label(func() string { return a.str().ParentConversation }).
						OnClick(func() { a.openAndRevealSession(client.SessionKey{HostID: parent.HostID, SessionID: id}, false) }).
						Style(dockPill(), s.X(pillShiftX), pillShiftAnim)
					if metrics != nil {
						bsz := btn.Size()
						myui.Watch(bsz.Get, func(sz, _ myui.Size) {
							if sz.Width > 0 {
								setFloatIfChanged(metrics.parentPillWidth, sz.Width)
							}
						})
					}
					btn.Children(func() {
						glyph(icArrowLeft, 14, colTextSecondary)
						myui.Text(func() string { return a.str().ParentConversation }).Style(s.FontSize(12), s.FontWeight(s.Medium))
					})
				})
			}
		})
		myui.Show(dockVisible, func() {
			myui.Column().PassThrough(func() bool { return !open.Get() }).Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
				co := myui.CollapsibleBase(open)
				co.Trigger.Label(func() string { return a.str().DelegatedAgents }).Style(
					dockPillBase(),
					s.When(func() bool { return !open.Get() }, s.Hover(s.Background(colSurfaceRaised))),
					s.X(pillShiftX),
					pillShiftAnim,
					s.When(open.Get, s.Width(s.Fill), s.Height(s.Auto), s.X(0), s.Padding(9, 16, 5), s.Shadow([]s.BoxShadow(nil)), s.Background(s.Transparent), s.BorderWidth(0)),
				)
				if metrics != nil {
					tsz := co.Trigger.Size()
					myui.Watch(tsz.Get, func(sz, _ myui.Size) {
						if sz.Width > 0 && !open.Peek() {
							setFloatIfChanged(metrics.subagentPillW, sz.Width)
						}
					})
				}
				co.Trigger.Children(func() {
					myui.DynamicOn(func() bool {
						return !open.Get() && pendingSubagentApprovalID(children.Get()) != ""
					}, func(needsApproval bool) {
						if needsApproval {
							glyph(icStatusApproval, 14, s.Palette.Warning)
						} else {
							glyph(icSubagent, 14, colTextSecondary)
						}
					})
					myui.Text(func() string { return a.str().DelegatedAgents }).Style(s.FontSize(12), s.FontWeight(s.Semibold))
					myui.Text(func() string {
						active, finished := splitSubagents(children.Get())
						if len(active) > 0 {
							return fmt.Sprint(len(active))
						}
						return fmt.Sprint(len(finished))
					}).Style(s.FontSize(12), s.TextColor(colTextSecondary))
					myui.DynamicOn(open.Get, func(expanded bool) {
						if expanded {
							myui.Box().Style(s.Grow(1))
							glyph(icChevDown, 12, colTextSecondary)
						} else {
							glyph(icChevUp, 12, colTextSecondary)
						}
					})
				})
				co.Panel(func(panel myui.Element) {
					panel.Style(s.Width(s.Fill), s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline), s.Padding(2, 10, 8),
						s.Enter(s.Collapse(true), s.Opacity(0), s.Y(4)), s.Exit(s.Collapse(true), s.Opacity(0), s.Y(4)),
						myui.Animate(&myui.Transition{Animation: myui.Animation{Duration: 220 * time.Millisecond, Ease: myui.CubicBezier(.165, .84, .44, 1)}}))
					myui.ScrollView().Scrollbars(false).Style(s.Width(s.Fill), s.MaxHeight(180)).Children(func() {
						myui.Dynamic(func() {
							cp := a.str()
							active, finished := splitSubagents(children.Get())
							for _, child := range active {
								a.subagentTrayRow(child, mode)
							}
							if len(finished) == 0 {
								return
							}
							if len(active) == 0 {
								for _, child := range finished {
									a.subagentTrayRow(child, mode)
								}
								return
							}
							expanded := showFinished.Get()
							toggleLabel := fmt.Sprintf("%s %d", cp.SubagentFinished, len(finished))
							myui.ButtonBase().Label(toggleLabel).OnClick(func() {
								showFinished.Update(func(v bool) bool { return !v })
							}).Style(
								s.Width(s.Fill), s.Height(26), s.Padding(0, 6), s.Radius(rheaRadiusControl),
								s.Justify(s.Start), s.Gap(6), s.Cursor(s.CursorPointer),
								s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
							).Children(func() {
								if expanded {
									glyph(icChevDown, 11, colTextTertiary)
								} else {
									glyph(icChevRight, 11, colTextTertiary)
								}
								myui.Text(toggleLabel).Style(s.FontSize(11.5), s.TextColor(colTextTertiary))
							})
							if expanded {
								for _, child := range finished {
									a.subagentTrayRow(child, mode)
								}
							}
						})
					})
				})
			})
		})
	})
}

const (
	floatingPillHeight = float32(30)
	composerDockGap    = float32(8)
	composerInnerGap   = float32(8)
)

func dockPill() s.Attr {
	return s.Of(dockPillBase(), s.Hover(s.Background(colSurfaceRaised)), s.Pressed(s.Background(colBarPressed)))
}

func dockPillBase() s.Attr {
	return s.Of(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
		s.Height(floatingPillHeight), s.Padding(0, 12), s.Radius(floatingPillHeight/2),
		s.Background(colComposerBg), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
		s.Shadow(colComposerLift), s.Cursor(s.CursorPointer),
	)
}

type subagentEntry struct {
	client.Session
	notice  client.StatusNotice
	started time.Time
}

func subagentState(detail string, current client.SessionState) client.SessionState {
	// Live child session activity (e.g. a user follow-up turn after initial delegation completed)
	// takes precedence over the older delegation notice status.
	if current == client.SessionRunning || current == client.SessionWaitingApproval {
		return current
	}
	switch detail {
	case "running":
		return client.SessionRunning
	case "awaiting_user":
		return client.SessionWaitingApproval
	case "failed":
		return client.SessionError
	case "completed", "cancelled", "interrupted":
		return client.SessionIdle
	default:
		return current
	}
}

func (a *App) openSubagent(key client.SessionKey, mode layoutMode) {
	if mode == layoutDesktop && a.openChildInPanel(key) {
		return
	}
	a.openAndRevealSession(key, false)
}

func (a *App) subagentTrayRow(child subagentEntry, mode layoutMode) {
	cp := a.str()
	open := func() { a.openSubagent(child.Key(), mode) }
	row := myui.Row().Style(
		s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center),
		s.MinHeight(30), s.Padding(0, 4, 0, 6), s.Gap(4), s.Radius(rheaRadiusControl),
		s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
	)
	rowClickArea(row, open).Children(func() {
		a.subagentLink(child, open)
		switch child.State {
		case client.SessionWaitingApproval:
			if child.notice.ChildApprovalID == "" {
				quietActionPill(cp.StateApproval, false, open)
			}
			fallthrough
		case client.SessionRunning:
			if child.State == client.SessionRunning && !child.started.IsZero() {
				now := secondClock()
				myui.Text(func() string {
					return workingElapsed(max(0, int(now.Get().Sub(child.started).Seconds())), a.lang.Get())
				}).Style(s.FontSize(11), s.TextColor(colTextTertiary), s.NoShrink(true))
			}
			iconBtn(icStop, cp.Stop, func() {
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					if err := a.client.CancelTurn(ctx, child.Key()); err != nil {
						a.postUI(func() { a.setClientErr(err) })
					}
				}()
			})
		}
	})
	// Align with Zeron ds/composer_dock.luau: indent cleanly under the row title,
	// box ONLY the command snippet with a crisp 1pt hairline border, and place
	// Deny / Allow once buttons directly on the card background underneath.
	if child.notice.ChildApprovalID != "" {
		myui.Column().Style(s.Width(s.Fill), s.Padding(2, 6, 8, 28), s.Gap(8)).Children(func() {
			if strings.TrimSpace(child.notice.ChildCommand) != "" {
				myui.Column().Style(
					s.Width(s.Fill), s.Padding(7, 10), s.Radius(rheaRadiusField),
					s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
				).Children(func() {
					myui.Text(child.notice.ChildCommand).Selectable().Style(
						s.Font("monospace"), s.FontSize(12), s.TextColor(s.Palette.Text),
					)
				})
			}
			myui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Width(s.Fill), s.Wrap(true), s.Gap(6)).Children(func() {
				quietActionPill(cp.SubagentDeny, false, func() { a.resolveSubagentApproval(child, false) })
				quietActionPill(cp.SubagentAllowOnce, true, func() { a.resolveSubagentApproval(child, true) })
			})
		})
	}
}

func (a *App) resolveSubagentApproval(child subagentEntry, approve bool) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := a.client.ResolveApproval(ctx, child.Key(), child.notice.ChildApprovalID, approve); err != nil {
			a.postUI(func() { a.setClientErr(err) })
		}
	}()
}

// Zeron ds/delegation.luau & ds/tree_line.luau geometry constants.
const (
	delTrunkX    = float32(8.5)
	delBend      = float32(6)
	delTipX      = float32(20)
	delRowH      = float32(28)
	delHeaderH   = float32(26)
	delGlyphSize = float32(16)
)

var (
	subagentFailedLabel  = [2]string{"失败", "Failed"}
	subagentStoppedLabel = [2]string{"已停止", "Stopped"}
)

type resolvedDelegationChild struct {
	key        client.SessionKey
	title      string
	provider   client.Provider
	state      client.SessionState
	detail     string
	isRunning  bool
	isApproval bool
	isFailed   bool
	isStopped  bool
}

func resolveDelegationChild(hostID string, hostSessions []client.Session, notice client.StatusNotice, lang Lang) resolvedDelegationChild {
	key := client.SessionKey{HostID: hostID, SessionID: notice.ChildSessionID}
	var live client.Session
	for _, ss := range hostSessions {
		if ss.ID == key.SessionID {
			live = ss
			break
		}
	}
	title := live.Title
	if protocol.IsPlaceholderTitle(title) {
		title = notice.Title
	}
	if title == "" {
		title = [2]string{"子代理", "Subagent"}[lang]
	}
	provider := live.Provider
	if provider == "" {
		provider = notice.Provider
	}
	state := subagentState(notice.Detail, live.State)
	isRunning := state == client.SessionRunning || state == client.SessionWaitingSubagents
	isApproval := state == client.SessionWaitingApproval
	isFailed := state == client.SessionError || notice.Detail == "failed"
	isStopped := !isRunning && !isApproval && !isFailed && (notice.Detail == "cancelled" || notice.Detail == "interrupted")
	return resolvedDelegationChild{
		key:        key,
		title:      title,
		provider:   provider,
		state:      state,
		detail:     notice.Detail,
		isRunning:  isRunning,
		isApproval: isApproval,
		isFailed:   isFailed,
		isStopped:  isStopped,
	}
}

func delegationGroupSummary(count, running, needApproval int, lang Lang) string {
	if lang == LangZH {
		base := fmt.Sprintf("已委派给 %d 个子代理", count)
		if needApproval > 0 {
			return fmt.Sprintf("%s · %d 个需要审批", base, needApproval)
		}
		if running > 0 {
			return fmt.Sprintf("%s · %d 个运行中", base, running)
		}
		return base
	}
	base := "Delegated to a subagent"
	if count > 1 {
		base = fmt.Sprintf("Delegated to %d subagents", count)
	}
	if needApproval > 0 {
		return fmt.Sprintf("%s · %d need you", base, needApproval)
	}
	if running > 0 {
		return fmt.Sprintf("%s · %d running", base, running)
	}
	return base
}

type delegationSnapshot struct {
	lang       Lang
	headerText string
	children   []resolvedDelegationChild
}

func equalDelegationSnapshot(a, b delegationSnapshot) bool {
	return a.lang == b.lang && a.headerText == b.headerText && slices.Equal(a.children, b.children)
}

func (a *App) renderDelegationGroup(group *delegationGroup, mode layoutMode) {
	snap := myui.NewMemoFunc(func() delegationSnapshot {
		members := group.members.Get()
		if len(members) == 0 {
			return delegationSnapshot{}
		}
		lang := a.lang.Get()
		hostID := a.activeKey.Get().HostID
		hostSessions := a.sessionsByH.Get()[hostID]

		resolved := make([]resolvedDelegationChild, 0, len(members))
		running, needApproval := 0, 0
		for _, row := range members {
			if row.notice == nil {
				continue
			}
			child := resolveDelegationChild(hostID, hostSessions, row.notice.Get(), lang)
			if child.isApproval {
				needApproval++
			} else if child.isRunning {
				running++
			}
			resolved = append(resolved, child)
		}
		if len(resolved) == 0 {
			return delegationSnapshot{}
		}
		return delegationSnapshot{
			lang:       lang,
			headerText: delegationGroupSummary(len(resolved), running, needApproval, lang),
			children:   resolved,
		}
	}, equalDelegationSnapshot)

	headerHovered := myui.NewSignal(false)
	myui.Column().Style(s.Width(s.Fill), s.Padding(4, 0, 6, 0)).Children(func() {
		myui.Show(func() bool { return len(snap.Get().children) > 0 }, func() {
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Height(delHeaderH), s.Cursor(s.CursorPointer),
			).Focusable().Role(myui.RoleButton).Label(func() string { return snap.Get().headerText }).
				OnHover(func(in bool) { headerHovered.Set(in) }).
				OnClick(func() { group.open.Set(!group.open.Peek()) }).
				Children(func() {
					myui.Text(func() string { return snap.Get().headerText }).Style(s.Dynamic(func() s.Attr {
						col := colTextSecondary
						if headerHovered.Get() {
							col = s.Palette.Text
						}
						return s.Of(s.FontSize(13), s.TextColor(col))
					}))
				})

			myui.Show(group.open.Get, func() {
				myui.Column().Style(
					s.Width(s.Fill),
					s.Enter(s.Opacity(0), s.Y(-3)), s.Exit(s.Opacity(0), s.Y(-3)),
					myui.Animate(&myui.Transition{Animation: myui.Animation{Duration: 180 * time.Millisecond, Ease: myui.CubicBezier(.23, 1, .32, 1)}}),
				).Children(func() {
					myui.Dynamic(func() {
						cur := snap.Get()
						lang := cur.lang
						for i, child := range cur.children {
							child := child
							below := i < len(cur.children)-1
							var status string
							var statusColor s.Color
							switch {
							case child.isApproval:
								status, statusColor = [2]string{"需要审批", "Needs approval"}[lang], s.Palette.Warning
							case child.isFailed:
								status, statusColor = subagentFailedLabel[lang], s.Palette.Danger
							case child.isStopped:
								status, statusColor = subagentStoppedLabel[lang], colTextTertiary
							}
							description := status
							if description == "" {
								description = sessionStatusText(stringsFor(lang), child.state)
							}
							provider := providerDisplayName(child.provider)
							myui.Row().Style(s.Width(s.Fill), s.Height(delRowH), s.Position(s.Relative), s.Align(s.Center)).Children(func() {
								myui.Box().PassThrough(true).Style(
									s.Position(s.Absolute), s.Left(0), s.Top(0), s.Bottom(0), s.Width(delTipX+2),
								).Draw(func(p *myui.Painter, rc myui.Rect) {
									x := rc.X + delTrunkX
									mid := rc.Y + rc.H/2
									var line myui.Path
									line.Cap(myui.RoundCap)
									if below {
										line.MoveTo(x, rc.Y).LineTo(x, rc.Y+rc.H)
										line.MoveTo(x, mid-delBend).QuadTo(x, mid, x+delBend, mid).LineTo(rc.X+delTipX, mid)
									} else {
										line.MoveTo(x, rc.Y).LineTo(x, mid-delBend).QuadTo(x, mid, x+delBend, mid).LineTo(rc.X+delTipX, mid)
									}
									p.StrokePath(&line, 1, colHairlineFirm)
								})

								row := myui.Row().Style(
									s.Direction(s.Horizontal), s.Align(s.Center),
									s.Margin(0, 0, 0, delTipX), s.Height(delRowH), s.Padding(0, 8, 0, 4),
									s.Gap(8), s.Radius(rheaRadiusControl), s.MinWidth(0), s.Grow(1),
									s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer),
								).Focusable().Role(myui.RoleButton).Label(child.title).Description(description).Description(provider).OnClick(func() {
									a.openSubagent(child.key, mode)
								})
								row.Children(func() {
									myui.Row().Style(
										s.Width(delGlyphSize), s.Height(delGlyphSize),
										s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
									).Children(func() {
										switch {
										case child.isRunning:
											thinkingSpinnerSized(delGlyphSize)
										case child.isApproval:
											glyph(icStatusApproval, delGlyphSize, s.Palette.Warning)
										case child.isFailed:
											glyph(icStatusFailed, delGlyphSize, s.Palette.Danger)
										case child.isStopped:
											glyph(icClose, 14, colTextTertiary)
										case child.provider != "":
											agentMark(child.provider, delGlyphSize)
										default:
											glyph(icSubagent, 14, colTextSecondary)
										}
									})

									titleCol := s.Palette.Text
									if child.isStopped {
										titleCol = colTextSecondary
									}
									myui.Text(child.title).Style(
										s.FontSize(13), s.TextColor(titleCol), s.MaxLines(1), s.MinWidth(0), s.Shrink(1),
									)

									if status != "" {
										myui.Text(status).Style(s.FontSize(13), s.TextColor(statusColor), s.NoShrink(true))
									}

									if provider != "" {
										myui.Text(provider).Style(
											s.FontSize(13), s.TextColor(colTextTertiary), s.NoShrink(true),
										)
									}
								})
							})
						}
					})
				})
			})
		})
	})
}

func (a *App) parentPillID() string {
	if a.lane != nil {
		return ""
	}
	return a.activeSess.Get().ParentSessionID
}

func (a *App) revealDelegation(parent client.SessionKey, childID string) {
	// Nested subagent started from a side chat: switch to that parent's panel tab instead of replacing the main chat.
	if a.lane != nil && a.lane.panel != nil && parent.SessionID != a.lane.parent {
		if tab := a.lane.panel.state.findSideChat(parent.SessionID); tab != nil {
			a.lane.panel.state.activeTabID.Set(tab.id)
			if tab.conversation != nil {
				tab.conversation.postUI(func() { tab.conversation.locateDelegation(parent, childID) })
			}
			return
		}
	}
	shell := a.shellApp()
	shell.inspectorExpanded.Set(false)
	if shell.activeKey.Peek() != parent {
		shell.openAndRevealSession(parent, false)
	}
	shell.postUI(func() { shell.locateDelegation(parent, childID) })
}

func (a *App) scrollToDelegationRow(childID string) bool {
	for _, row := range a.rows.Peek() {
		if row.notice == nil || row.notice.Peek().ChildSessionID != childID {
			continue
		}
		target := row
		if group := row.delGroup; group != nil {
			group.open.Set(true)
			target = group.header
		}
		myui.Flush()
		if a.listEl != nil && a.listEl.Valid() {
			for i, displayed := range myui.Untrack(a.displayRows) {
				if displayed == target {
					a.listEl.ScrollTo(i, s.Start)
					return true
				}
			}
		}
		return true
	}
	return false
}

const maxLocateDelegationPages = 10

func (a *App) locateDelegation(parent client.SessionKey, childID string) {
	if a.activeKey.Peek() != parent {
		return
	}
	a.locateGen++
	gen := a.locateGen
	if a.scrollToDelegationRow(childID) || !a.hasMoreItems.Peek() {
		return
	}
	a.locateDelegationStep(parent, childID, gen, maxLocateDelegationPages)
}

func (a *App) locateDelegationStep(parent client.SessionKey, childID string, gen uint64, remaining int) {
	if remaining <= 0 || a.locateGen != gen || a.activeKey.Peek() != parent || !a.hasMoreItems.Peek() {
		return
	}
	if a.ctx == nil {
		before := len(a.rows.Peek())
		a.loadEarlierItems()
		if a.locateGen != gen || a.activeKey.Peek() != parent {
			return
		}
		if a.scrollToDelegationRow(childID) || len(a.rows.Peek()) <= before {
			return
		}
		a.locateDelegationStep(parent, childID, gen, remaining-1)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		earlier, hasMore, err := a.client.LoadEarlierItems(ctx, parent)
		a.postUI(func() {
			if a.locateGen != gen || a.activeKey.Peek() != parent {
				return
			}
			if err != nil {
				a.setClientErr(err)
				return
			}
			before := len(a.rows.Peek())
			a.prependEarlierItems(earlier, hasMore)
			if a.scrollToDelegationRow(childID) || len(a.rows.Peek()) <= before || !hasMore {
				return
			}
			a.locateDelegationStep(parent, childID, gen, remaining-1)
		})
	}()
}

type parentSenderMeta struct {
	lang     Lang
	title    string
	provider client.Provider
}

func (a *App) renderDelegatedSenderCaption(sess client.Session) {
	parentKey := client.SessionKey{HostID: sess.HostID, SessionID: sess.ParentSessionID}
	meta := myui.NewMemo(func() parentSenderMeta {
		lang := a.lang.Get()
		var parent client.Session
		for _, ss := range a.sessionsByH.Get()[sess.HostID] {
			if ss.ID == sess.ParentSessionID {
				parent = ss
				break
			}
		}
		if parent.ID == "" && a.lane != nil && a.lane.panel != nil {
			for _, ss := range a.lane.panel.state.sideChats.Get() {
				if ss.ID == sess.ParentSessionID {
					parent = ss
					break
				}
			}
		}
		parentTitle := displaySessionTitle(stringsFor(lang), parent.Title)
		if parentTitle == "" {
			parentTitle = [2]string{"父对话", "Parent chat"}[lang]
		}
		return parentSenderMeta{lang: lang, title: parentTitle, provider: parent.Provider}
	})
	hovered := myui.NewSignal(false)
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Width(s.Fill), s.Justify(s.End), s.Align(s.Center),
		s.Gap(6), s.Padding(6, 0, 2, 0),
	).Children(func() {
		link := myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5), s.MinWidth(0), s.Shrink(1),
			s.Cursor(s.CursorPointer),
		).Focusable().Role(myui.RoleButton).Label(func() string { return meta.Get().title }).
			OnHover(func(in bool) { hovered.Set(in) }).
			OnClick(func() { a.revealDelegation(parentKey, sess.ID) })
		link.Children(func() {
			myui.Dynamic(func() {
				m := meta.Get()
				myui.Text([2]string{"消息来自", "Message from"}[m.lang]).Style(
					s.FontSize(13), s.TextColor(colTextSecondary), s.NoShrink(true),
				)
				if m.provider != "" {
					agentMark(m.provider, 14)
				}
				myui.Text(m.title).Style(s.Dynamic(func() s.Attr {
					col := colTextSecondary
					if hovered.Get() {
						col = s.Palette.Text
					}
					return s.Of(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(col), s.MaxLines(1), s.MinWidth(0))
				}))
			})
		})
	})
}

func (a *App) subagentLink(child subagentEntry, open func()) {
	state, detail, provider := child.State, child.notice.Detail, child.Provider
	failed := state == client.SessionError || detail == "failed"
	stopped := detail == "cancelled" || detail == "interrupted"
	status := func() string {
		lang := a.lang.Get()
		switch {
		case failed:
			return subagentFailedLabel[lang]
		case state == client.SessionIdle && stopped:
			return subagentStoppedLabel[lang]
		default:
			return sessionStatusText(stringsFor(lang), state)
		}
	}
	providerName := providerDisplayName(provider)
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Grow(1), s.MinWidth(0), s.MinHeight(28),
		s.Gap(8), s.Padding(2, 0),
	).Focusable().Role(myui.RoleButton).Label(child.Title).Description(status).Description(providerName).OnClick(open).Children(func() {
		switch state {
		case client.SessionRunning, client.SessionWaitingSubagents:
			thinkingSpinnerSized(15)
		case client.SessionWaitingApproval:
			glyph(icStatusApproval, 15, s.Palette.Warning)
		case client.SessionError:
			glyph(icStatusFailed, 15, s.Palette.Danger)
		default:
			if stopped {
				glyph(icClose, 14, colTextTertiary)
			} else if provider != "" {
				agentMark(provider, 15)
			} else {
				glyph(icSubagent, 14, colTextSecondary)
			}
		}
		myui.Text(child.Title).Style(s.MinWidth(0), s.Shrink(1), s.MaxLines(1), s.FontSize(13), s.TextColor(s.Palette.Text))
		if failed {
			myui.Text(status).Style(s.FontSize(12), s.NoShrink(true), s.TextColor(s.Palette.Danger))
		}
		if providerName != "" {
			myui.Text(providerName).Style(s.FontSize(12), s.NoShrink(true), s.TextColor(colTextTertiary))
		}
		myui.Box().Style(s.Grow(1))
	})
}
