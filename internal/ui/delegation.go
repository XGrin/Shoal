package ui

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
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
	byID := make(map[string]subagentEntry)
	for _, child := range hostSessions {
		if child.ParentSessionID == parent.SessionID {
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
		child := byID[notice.ChildSessionID]
		child.ID = notice.ChildSessionID
		child.HostID = parent.HostID
		child.Title = notice.Title
		if notice.Provider != "" {
			child.Provider = notice.Provider
		}
		child.State = subagentState(notice.Detail, child.State)
		child.started = row.createdAt
		child.notice = notice
		byID[child.ID] = child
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
	children := collectSubagents(parent, a.sessionsByH.Peek()[parent.HostID], a.rows.Peek(), false)
	for _, c := range children {
		if isSubagentActive(c.State) {
			return true
		}
	}
	return false
}

func (a *App) hasPendingSubagentApproval() bool {
	parent := a.activeKey.Peek()
	children := collectSubagents(parent, a.sessionsByH.Peek()[parent.HostID], a.rows.Peek(), false)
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
		return collectSubagents(parent, a.sessionsByH.Get()[parent.HostID], a.rows.Get(), true)
	}, slices.Equal[[]subagentEntry])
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
			return a.activeSess.Get().ParentSessionID != ""
		}, func(hasParent, _ bool) {
			metrics.hasParentPill.Set(hasParent)
		})
		myui.Watch(dockVisible, func(visible, _ bool) {
			metrics.hasSubagentPill.Set(visible)
		})
	}
	pillShiftX := func() float32 {
		if _, paired := pairedDockPillWidth(mode, metrics, a.pendingApproval() != nil); paired {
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
		myui.DynamicOn(func() string { return a.activeSess.Get().ParentSessionID }, func(id string) {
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
					dockPill(),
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
					myui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(180)).Children(func() {
						myui.Dynamic(func() {
							cp := a.str()
							active, finished := splitSubagents(children.Get())
							for _, child := range active {
								a.subagentTrayRow(child)
							}
							if len(finished) == 0 {
								return
							}
							if len(active) == 0 {
								for _, child := range finished {
									a.subagentTrayRow(child)
								}
								return
							}
							expanded := showFinished.Get()
							toggleLabel := fmt.Sprintf("%s %d", cp.SubagentFinished, len(finished))
							myui.ButtonBase().Label(toggleLabel).OnClick(func() {
								showFinished.Update(func(v bool) bool { return !v })
							}).Style(
								s.Width(s.Fill), s.Height(26), s.Padding(0, 6), s.Radius(7),
								s.Justify(s.Start), s.Gap(6), s.Cursor(s.CursorPointer),
								s.Hover(s.Background(colRowHover)),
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
									a.subagentTrayRow(child)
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
	return s.Of(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
		s.Height(floatingPillHeight), s.Padding(0, 12), s.Radius(floatingPillHeight/2),
		s.Background(colComposerBg), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
		s.Shadow(colComposerLift), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(colSurfaceRaised)),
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

func (a *App) subagentTrayRow(child subagentEntry) {
	cp := a.str()
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center),
		s.MinHeight(30), s.Padding(0, 4, 0, 6), s.Gap(4), s.Radius(8),
		s.Hover(s.Background(colRowHover)),
	).Children(func() {
		a.subagentLink(child.Key(), child.Title, child.Provider, child.State, child.notice.Detail, true)
		switch child.State {
		case client.SessionWaitingApproval:
			if child.notice.ChildApprovalID == "" {
				quietActionPill(cp.StateApproval, false, func() { a.openAndRevealSession(child.Key(), false) })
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
					s.Width(s.Fill), s.Padding(7, 10), s.Radius(8),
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

func (a *App) renderDelegation(r *transcriptRow) {
	myui.Dynamic(func() {
		notice := r.notice.Get()
		key := client.SessionKey{HostID: a.activeKey.Get().HostID, SessionID: notice.ChildSessionID}
		state := client.SessionIdle
		for _, child := range a.sessionsByH.Get()[key.HostID] {
			if child.ID == key.SessionID {
				state = child.State
				break
			}
		}
		a.subagentLink(key, notice.Title, notice.Provider, subagentState(notice.Detail, state), notice.Detail, false)
	})
}

func (a *App) subagentLink(key client.SessionKey, title string, provider client.Provider, state client.SessionState, detail string, inTray bool) {
	linkStyle := s.Of(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Grow(1), s.MinWidth(0), s.MinHeight(30),
		s.Gap(8), s.Padding(3, 6), s.Radius(6), s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer),
	)
	if inTray {
		linkStyle = s.Of(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Grow(1), s.MinWidth(0), s.MinHeight(28),
			s.Gap(8), s.Padding(2, 0), s.Cursor(s.CursorPointer),
		)
	}
	myui.Row().Style(linkStyle).Focusable().Role(myui.RoleButton).Label(title).OnClick(func() {
		a.openAndRevealSession(key, false)
	}).Children(func() {
		switch state {
		case client.SessionRunning, client.SessionWaitingSubagents:
			thinkingSpinnerSized(14)
		case client.SessionWaitingApproval:
			glyph(icStatusApproval, 14, s.Palette.Warning)
		case client.SessionError:
			glyph(icStatusFailed, 14, s.Palette.Danger)
		default:
			if detail == "cancelled" || detail == "interrupted" {
				glyph(icClose, 14, colTextTertiary)
			} else {
				glyph(icStatusDone, 14, s.Palette.Success)
			}
		}
		myui.Text(title).Style(s.MinWidth(0), s.MaxLines(1), s.FontSize(13), s.TextColor(colTextSecondary))
		if provider != "" {
			myui.Text(providerDisplayName(provider)).Style(s.FontSize(12), s.NoShrink(true), s.TextColor(colTextTertiary))
		}
		myui.Box().Style(s.Grow(1))
		if state == client.SessionIdle && detail == "completed" {
			myui.Text(func() string { return [2]string{"完成", "done"}[a.lang.Get()] }).Style(s.FontSize(11), s.TextColor(colTextSecondary))
		}
	})
}
