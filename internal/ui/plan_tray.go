package ui

import (
	"fmt"
	"strings"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

const (
	planTrayFoldLimit = 6
	planTrayMaxHeight = 180
)

func planSignature(p *protocol.Plan) string {
	if p == nil || len(p.Steps) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(p.Explanation)
	for _, st := range p.Steps {
		b.WriteByte('\x1f')
		b.WriteString(st.Step)
		b.WriteByte('=')
		b.WriteString(string(st.Status))
	}
	return b.String()
}

func planCanDismiss(sess client.Session) bool {
	return sess.Plan != nil && len(sess.Plan.Steps) > 0 && (sess.Plan.AllDone() || planSessionStopped(sess))
}

func (a *App) isPlanDismissed(sess client.Session) bool {
	p := sess.Plan
	if p == nil || len(p.Steps) == 0 {
		return true
	}
	if !p.AllDone() && !planSessionStopped(sess) {
		return false
	}
	if a.planDismissed == nil {
		return false
	}
	return a.planDismissed[sess.Key()] == planSignature(p)
}

func (a *App) dismissPlan(key client.SessionKey, p *protocol.Plan) {
	if p == nil || len(p.Steps) == 0 {
		return
	}
	if a.planDismissed == nil {
		a.planDismissed = make(map[client.SessionKey]string)
	}
	a.planDismissed[key] = planSignature(p)
	a.planDismissRev.Set(a.planDismissRev.Peek() + 1)
}

func (a *App) activePlanVisible(sess client.Session) bool {
	if sess.Plan == nil || len(sess.Plan.Steps) == 0 {
		return false
	}
	return !a.isPlanDismissed(sess)
}

func isPlanUpdateTool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "shoal_plan_update", "todowrite", "todo_write", "updatetodos", "update_todos":
		return true
	default:
		return false
	}
}

func planVisibleSteps(steps []protocol.PlanStep, showAll bool) ([]protocol.PlanStep, int) {
	if showAll || len(steps) <= planTrayFoldLimit {
		return steps, 0
	}
	// Center the 6-item window around the active in_progress or first pending step so the
	// user always sees completed context, the current step, and upcoming steps.
	focus := -1
	for i, st := range steps {
		if st.Status == protocol.PlanStepInProgress {
			focus = i
			break
		}
	}
	if focus < 0 {
		for i, st := range steps {
			if st.Status == protocol.PlanStepPending {
				focus = i
				break
			}
		}
	}
	start := 0
	if focus >= 0 {
		start = focus - 2
		if start < 0 {
			start = 0
		}
		if start+planTrayFoldLimit > len(steps) {
			start = len(steps) - planTrayFoldLimit
		}
	}
	return steps[start : start+planTrayFoldLimit], len(steps) - planTrayFoldLimit
}

func planHeaderSummary(p *protocol.Plan, cp copySet) string {
	if p == nil || len(p.Steps) == 0 {
		return ""
	}
	if p.AllDone() {
		return cp.PlanAllDone
	}
	if active, ok := p.ActiveStep(); ok {
		return active.Step
	}
	return ""
}

func planHeaderCounter(sess client.Session, cp copySet) string {
	p := sess.Plan
	done, total := p.Counts()
	if p.AllDone() {
		return fmt.Sprintf("%d/%d %s", done, total, cp.PlanDone)
	}
	if planSessionStopped(sess) {
		if sess.State == client.SessionError {
			return fmt.Sprintf("%d/%d %s", done, total, cp.PlanFailed)
		}
		return fmt.Sprintf("%d/%d %s", done, total, cp.PlanStopped)
	}
	return fmt.Sprintf("%d/%d", done, total)
}

func planCompactCounter(p *protocol.Plan) string {
	done, total := p.Counts()
	return fmt.Sprintf("%d/%d", done, total)
}

func planSessionRunning(sess client.Session) bool {
	return sess.State == client.SessionRunning || sess.State == client.SessionWaitingSubagents
}

func planSessionStopped(sess client.Session) bool {
	return sess.State == client.SessionIdle || sess.State == client.SessionError
}

func planHasInProgress(p *protocol.Plan) bool {
	if p == nil {
		return false
	}
	for _, st := range p.Steps {
		if st.Status == protocol.PlanStepInProgress {
			return true
		}
	}
	return false
}

func planHasActiveWork(sess client.Session) bool {
	return planSessionRunning(sess) && planHasInProgress(sess.Plan)
}

func planPendingDot() {
	myui.Box().Style(
		s.Width(13), s.Height(13), s.Radius(999),
		s.BorderWidth(1.25), s.BorderColor(colHairlineFirm),
		s.NoShrink(true),
	)
}

func planHeaderStatusIcon(sess client.Session) {
	p := sess.Plan
	switch {
	case p.AllDone():
		glyph(icStatusDone, 14, s.Palette.Success)
	case planHasActiveWork(sess):
		thinkingSpinnerSized(14)
	case sess.State == client.SessionError:
		glyph(icStatusFailed, 14, s.Palette.Danger)
	default:
		planPendingDot()
	}
}

type planTrayState struct {
	expanded *myui.Signal[bool]
	showAll  *myui.Signal[bool]
	visible  func() bool
}

func (a *App) newPlanTrayState() *planTrayState {
	expanded := myui.NewSignal(false)
	showAll := myui.NewSignal(false)

	type planWatchState struct {
		key     client.SessionKey
		sig     string
		allDone bool
		hasPlan bool
		stopped bool
	}

	visible := func() bool {
		a.planDismissRev.Get()
		sess := a.activeSess.Get()
		return a.activePlanVisible(sess)
	}

	initialized := false
	myui.Watch(func() planWatchState {
		sess := a.activeSess.Get()
		p := sess.Plan
		return planWatchState{
			key:     sess.Key(),
			sig:     planSignature(p),
			allDone: p.AllDone(),
			hasPlan: p != nil && len(p.Steps) > 0,
			stopped: planSessionStopped(sess),
		}
	}, func(cur, prev planWatchState) {
		if !initialized {
			initialized = true
			return
		}
		switch {
		case cur.key != prev.key:
			showAll.Set(false)
			if !cur.hasPlan || cur.allDone {
				expanded.Set(false)
			}
		case !cur.hasPlan:
			expanded.Set(false)
			showAll.Set(false)
		case cur.allDone && !prev.allDone:
			// Auto-collapse when every checklist step finishes so the composer stays clean.
			expanded.Set(false)
			showAll.Set(false)
		case !prev.stopped && cur.stopped && !cur.allDone:
			// Auto-collapse when an active turn stops or errors with unfinished steps.
			expanded.Set(false)
			showAll.Set(false)
		}
	})

	return &planTrayState{
		expanded: expanded,
		showAll:  showAll,
		visible:  visible,
	}
}

// planCollapsedPill renders the compact floating task pill in the shared dock pill row.
func (a *App) planCollapsedPill(st *planTrayState, subagentOpen *myui.Signal[bool]) {
	canDismiss := func() bool { return planCanDismiss(a.activeSess.Get()) }
	myui.Row().Style(
		dockPillBase(),
		s.Padding(0), s.Gap(0), s.NoShrink(true), s.MaxWidth(s.Fill),
	).Children(func() {
		trigger := myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
			s.Height(s.Fill),
			s.Dynamic(func() s.Attr {
				if canDismiss() {
					return s.Of(s.Padding(0, 5, 0, 12), s.Radius(floatingPillHeight/2-1, 0, 0, floatingPillHeight/2-1))
				}
				return s.Of(s.Padding(0, 12), s.Radius(floatingPillHeight/2-1))
			}),
			s.Hover(s.Background(colSurfaceRaised)),
			s.Pressed(s.Background(colBarPressed)),
			s.Cursor(s.CursorPointer),
		).Focusable().Role(myui.RoleButton).Label(func() string {
			cp := a.str()
			p := a.activeSess.Get().Plan
			return fmt.Sprintf("%s %s", cp.PlanTasks, planCompactCounter(p))
		}).OnClick(func() {
			if subagentOpen != nil {
				subagentOpen.Set(false)
			}
			st.expanded.Set(true)
		})
		trigger.Children(func() {
			myui.Dynamic(func() {
				planHeaderStatusIcon(a.activeSess.Get())
			})
			myui.Text(func() string { return a.str().PlanTasks }).Style(
				s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text),
				s.NoWrap(true), s.NoShrink(true),
			)
			myui.Text(func() string {
				return planCompactCounter(a.activeSess.Get().Plan)
			}).Style(
				s.Font("monospace"), s.FontSize(11.5), s.NoWrap(true), s.NoShrink(true),
				s.Dynamic(func() s.Attr {
					sess := a.activeSess.Get()
					if sess.Plan.AllDone() {
						return s.TextColor(s.Palette.Success)
					}
					if sess.State == client.SessionError {
						return s.TextColor(s.Palette.Danger)
					}
					return s.TextColor(colTextSecondary)
				}),
			)
			myui.Show(func() bool { return !canDismiss() }, func() {
				glyph(icChevUp, 12, colTextSecondary)
			})
		})
		myui.Show(canDismiss, func() {
			dismissBtn := myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
				s.Width(22), s.Height(22), s.Margin(0, 4, 0, 1), s.Radius(11), s.NoShrink(true),
				s.Hover(s.Background(colBarHover)), s.Pressed(s.Background(colBarPressed)),
				s.Cursor(s.CursorPointer),
			).Focusable().Role(myui.RoleButton).
				Label(func() string { return a.str().PlanDismiss }).
				Tooltip(func() string { return a.str().PlanDismiss }).
				OnClick(func() {
					sess := a.activeSess.Peek()
					a.dismissPlan(sess.Key(), sess.Plan)
				})
			dismissBtn.Children(func() {
				glyph(icClose, 12, colTextTertiary)
			})
		})
	})
}

// planExpandedPanel renders the full live task checklist card directly above the composer when expanded.
func (a *App) planExpandedPanel(st *planTrayState, mode layoutMode) {
	padX := float32(13)
	if mode == layoutMobile {
		padX = 11
	}

	myui.Show(func() bool { return st.visible() && st.expanded.Get() }, func() {
		myui.Column().Style(
			s.Width(s.Fill),
			s.Radius(rheaRadiusPane),
			s.Background(colComposerBg),
			s.BorderWidth(1), s.BorderColor(colComposerEdge),
			s.Shadow(colPaneShadow),
			s.Overflow(s.Clip),
		).Children(func() {
			// Header bar: status icon + "Tasks" + active step + counter + collapse chevron (+ dismiss when done).
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center),
				s.Gap(6), s.Padding(0, padX, 0, padX),
			).Children(func() {
				headerBtn := myui.Row().Style(
					s.Direction(s.Horizontal), s.Grow(1), s.MinWidth(0), s.Align(s.Center),
					s.Justify(s.SpaceBetween), s.Gap(8), s.Padding(8, 0),
					s.Cursor(s.CursorPointer),
				).Focusable().Role(myui.RoleButton).Label(func() string {
					cp := a.str()
					sess := a.activeSess.Get()
					return fmt.Sprintf("%s %s", cp.PlanTasks, planHeaderCounter(sess, cp))
				}).OnClick(func() {
					st.expanded.Set(false)
				})
				headerBtn.Children(func() {
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7), s.MinWidth(0), s.Grow(1)).Children(func() {
						myui.Dynamic(func() {
							planHeaderStatusIcon(a.activeSess.Get())
						})
						myui.Text(func() string { return a.str().PlanTasks }).Style(
							s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.NoShrink(true),
						)
						myui.Text("·").Style(s.FontSize(12.5), s.TextColor(colTextTertiary), s.NoShrink(true))
						myui.Text(func() string {
							return planHeaderSummary(a.activeSess.Get().Plan, a.str())
						}).Style(
							s.FontSize(12.5), s.TextColor(colTextSecondary),
							s.MaxLines(1), s.MinWidth(0), s.Grow(1),
						)
					})
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
						myui.Text(func() string {
							return planHeaderCounter(a.activeSess.Get(), a.str())
						}).Style(
							s.Font("monospace"), s.FontSize(11.5), s.NoShrink(true),
							s.Dynamic(func() s.Attr {
								sess := a.activeSess.Get()
								if sess.Plan.AllDone() {
									return s.TextColor(s.Palette.Success)
								}
								if sess.State == client.SessionError {
									return s.TextColor(s.Palette.Danger)
								}
								return s.TextColor(colTextSecondary)
							}),
						)
						glyph(icChevDown, 14, colTextSecondary)
					})
				})
				myui.Show(func() bool { return planCanDismiss(a.activeSess.Get()) }, func() {
					dismissBtn := myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
						s.Width(22), s.Height(22), s.Radius(rheaRadiusControl), s.NoShrink(true),
						s.Hover(s.Background(colBarHover)), s.Pressed(s.Background(colBarPressed)),
						s.Cursor(s.CursorPointer),
					).Focusable().Role(myui.RoleButton).
						Label(func() string { return a.str().PlanDismiss }).
						Tooltip(func() string { return a.str().PlanDismiss }).
						OnClick(func() {
							sess := a.activeSess.Peek()
							a.dismissPlan(sess.Key(), sess.Plan)
						})
					dismissBtn.Children(func() {
						glyph(icClose, 13, colTextTertiary)
					})
				})
			})

			// Expanded scrollable checklist (max-height 180px) with folding for >6 items.
			myui.Column().Style(
				s.Width(s.Fill),
				s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
			).Children(func() {
				myui.ScrollView().Scrollbars(true).Style(
					s.Width(s.Fill), s.MaxHeight(planTrayMaxHeight),
				).Children(func() {
					myui.Dynamic(func() {
						sess := a.activeSess.Get()
						p := sess.Plan
						if p == nil || len(p.Steps) == 0 {
							return
						}
						running := planSessionRunning(sess)
						steps, _ := planVisibleSteps(p.Steps, st.showAll.Get())
						myui.Column().Style(s.Width(s.Fill)).Children(func() {
							for i, step := range steps {
								rowAttrs := []s.Attr{
									s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center),
									s.Gap(9), s.Padding(7, padX),
								}
								if i > 0 {
									rowAttrs = append(rowAttrs, s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline))
								}
								if running && step.Status == protocol.PlanStepInProgress {
									rowAttrs = append(rowAttrs, s.Background(colSurfaceSubtle))
								}
								myui.Row().Style(rowAttrs...).Children(func() {
									switch step.Status {
									case protocol.PlanStepCompleted:
										glyph(icStatusDone, 14, s.Palette.Success)
									case protocol.PlanStepInProgress:
										if running {
											thinkingSpinnerSized(14)
										} else if sess.State == client.SessionError {
											glyph(icStatusFailed, 14, s.Palette.Danger)
										} else {
											planPendingDot()
										}
									case protocol.PlanStepCancelled:
										glyph(icMinus, 14, colTextTertiary)
									default:
										planPendingDot()
									}
									textAttrs := []s.Attr{
										s.FontSize(12.5), s.MinWidth(0), s.Grow(1),
									}
									switch step.Status {
									case protocol.PlanStepInProgress:
										textAttrs = append(textAttrs, s.FontWeight(s.Medium), s.TextColor(s.Palette.Text))
									case protocol.PlanStepCompleted:
										textAttrs = append(textAttrs, s.TextColor(colTextSecondary), s.Strikethrough(true), s.DecorationColor(colHairlineFirm))
									case protocol.PlanStepCancelled:
										textAttrs = append(textAttrs, s.TextColor(colTextTertiary), s.Strikethrough(true), s.DecorationColor(colHairline))
									default:
										textAttrs = append(textAttrs, s.TextColor(colTextSecondary))
									}
									myui.Text(step.Step).Style(textAttrs...)
								})
							}
						})
					})
				})
				myui.Dynamic(func() {
					p := a.activeSess.Get().Plan
					if p == nil || len(p.Steps) <= planTrayFoldLimit {
						return
					}
					cp := a.str()
					toggleLabel := fmt.Sprintf(cp.PlanShowAll, len(p.Steps))
					if st.showAll.Get() {
						toggleLabel = cp.PlanShowFewer
					}
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center),
						s.Padding(6, padX), s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
						s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer),
					).Focusable().Role(myui.RoleButton).Label(toggleLabel).OnClick(func() {
						st.showAll.Set(!st.showAll.Peek())
					}).Children(func() {
						myui.Text(toggleLabel).Style(s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
					})
				})
			})
		})
	})
}
