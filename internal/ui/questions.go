package ui

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/google/uuid"
)

type questionForm struct {
	page    *myui.Signal[int]
	busy    *myui.Signal[bool]
	picks   []*myui.Signal[[]string]
	texts   []*myui.Signal[string]
	review  bool
	request string
}

func newQuestionForm(n int) *questionForm {
	f := &questionForm{page: myui.NewSignal(0), busy: myui.NewSignal(false)}
	for range n {
		f.picks = append(f.picks, myui.NewSignalFunc[[]string](nil, slices.Equal))
		f.texts = append(f.texts, myui.NewSignal(""))
	}
	return f
}

func (f *questionForm) answers(q *protocol.UserQuestion) map[string]protocol.Answer {
	out := map[string]protocol.Answer{}
	for i, field := range q.Questions {
		a := protocol.Answer{Picks: f.picks[i].Peek(), Custom: strings.TrimSpace(f.texts[i].Peek())}
		if !field.Multi && a.Custom != "" {
			a.Picks = nil
		}
		if len(a.Values()) > 0 {
			out[field.ID] = a
		}
	}
	return out
}

func (a *App) submitQuestions(q *protocol.UserQuestion, f *questionForm) {
	if f.busy.Peek() {
		return
	}
	key := a.activeKey.Peek()
	if key.SessionID != q.SessionID {
		return
	}
	c, ok := a.client.(client.QuestionResponder)
	if !ok {
		a.setClientErr(protocol.ErrQuestion)
		return
	}
	if f.request == "" {
		f.request = uuid.NewString()
	}
	p := protocol.QuestionResponse{ID: q.ID, SessionID: key.SessionID, RequestID: f.request, Answers: f.answers(q)}
	f.busy.Set(true)
	a.runAsync(func() func() {
		err := c.RespondQuestion(context.Background(), key, p)
		return func() {
			if err != nil {
				f.busy.Set(false)
				if a.activeKey.Peek() == key {
					a.setClientErr(err)
				}
			}
		}
	})
}

func questionRows(q *protocol.UserQuestion, tr func(string, string) string, edit func(int)) {
	for i, field := range q.Questions {
		label := field.Header
		if label == "" {
			label = field.Text
		}
		value := strings.Join(q.Answers[field.ID].Values(), tr("、", ", "))
		ink := s.Palette.Text
		if value == "" {
			value = tr("已跳过", "Skipped")
			ink = colTextTertiary
		}
		if edit == nil {
			myui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Padding(4, 0, 4, 22)).Children(func() {
				myui.Text(label).Style(s.MaxWidth(124), s.MinWidth(0), s.FontSize(13), s.TextColor(colTextSecondary))
				myui.Text(value).Selectable().Style(s.Grow(1), s.MinWidth(0), s.FontSize(13), s.TextColor(ink))
			})
			continue
		}
		row := focusableButton(label, func() { edit(i) }).Style(s.Hover(s.Background(colRowHover)), s.Radius(rheaRadiusControl))
		row.Style(s.Direction(s.Horizontal), s.Width(s.Fill), s.MinHeight(44), s.Align(s.Center), s.Gap(8), s.Padding(6), s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline)).Children(func() {
			myui.Text(label).Style(s.NoShrink(true), s.MaxWidth(124), s.FontSize(13), s.TextColor(colTextSecondary))
			myui.Text(value).Style(s.Grow(1), s.MinWidth(0), s.TextAlign(s.End), s.FontSize(13), s.TextColor(ink))
			glyph(icChevRight, 13, colTextTertiary)
		})
	}
}

func (a *App) questionRecord(r *transcriptRow) {
	if r.question == nil {
		return
	}
	myui.Dynamic(func() {
		q := r.question.Get()
		tr := a.lang.Get().approvalText
		if q.Status == "pending" {
			label := tr("有 1 个问题待回答", "1 question to answer")
			if n := len(q.Questions); n > 1 {
				label = fmt.Sprintf(tr("有 %d 个问题待回答", "%d questions to answer"), n)
			}
			myui.Row().Style(s.Height(26), s.Align(s.Center), s.Gap(8)).Children(func() {
				glyph(icChat, 14, colTextSecondary)
				myui.Text(label).Style(s.FontSize(13), s.TextColor(colTextSecondary))
			})
			return
		}
		label := fmt.Sprintf(tr("已回答 %d/%d", "Answered %d/%d"), len(q.Answers), len(q.Questions))
		switch {
		case q.Status == "expired":
			label = tr("提问已失效", "Question expired")
		case q.Status == "cancelled":
			label = tr("提问已取消", "Question cancelled")
		case len(q.Answers) == 0:
			label = tr("已全部跳过", "All skipped")
		}
		myui.Column().Style(s.Width(s.Fill)).Children(func() {
			focusableButton(label, func() {
				a.holdTranscriptPlaceFor(activityFoldTime)
				r.expanded.Set(!r.expanded.Peek())
			}).Expanded(r.expanded.Get).Style(s.Width(s.Fill), s.MinHeight(pickerDimension(26, 44)), s.Align(s.Center), s.Gap(8)).Children(func() {
				foldChevron(r.expanded.Get, 14, colTextSecondary)
				myui.Text(label).Style(s.FontSize(13), s.TextColor(colTextSecondary))
			})
			myui.Show(r.expanded.Get, func() { questionRows(q, tr, nil) })
		})
	})
}

func (a *App) questionDock(r *transcriptRow) {
	q := r.question.Get()
	n := len(q.Questions)
	tr := a.lang.Get().approvalText
	if r.form == nil {
		r.form = newQuestionForm(n)
	}
	f := r.form
	disabled := func() bool { return f.busy.Get() || a.chatTargetHost().ConnState != client.ConnConnected }
	goTo := func(i int) {
		if !f.busy.Peek() {
			f.request = ""
			f.page.Set(i)
		}
	}
	reset := func(i int) { f.picks[i].Set(nil); f.texts[i].Set("") }
	myui.Dynamic(func() {
		i := f.page.Get()
		back := func() {
			if i > 0 {
				f.review = false
				goTo(i - 1)
			}
		}
		next := func() {
			if f.review {
				goTo(n)
			} else {
				goTo(i + 1)
			}
		}
		var options []myui.Element
		selected := -1
		card := myui.Column().Style(s.Width(s.Fill), s.Padding(12), s.Gap(6), s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colComposerEdge), s.Radius(rheaRadiusPane), s.Shadow(colComposerLift))
		card.OnKey(func(k myui.KeyEvent) bool {
			if k.Mods != 0 || f.busy.Peek() || a.ctx.FocusTakesText() {
				return false
			}
			switch k.Key {
			case myui.KeyEscape:
				if i == 0 {
					reset(i)
					next()
					return true
				}
				back()
			case myui.KeyUp, myui.KeyDown:
				if len(options) == 0 {
					return false
				}
				if k.Key == myui.KeyDown {
					selected = (selected + 1) % len(options)
				} else {
					if selected < 0 {
						selected = 0
					}
					selected = (selected + len(options) - 1) % len(options)
				}
				options[selected].Focus()
			default:
				return false
			}
			return true
		}).Children(func() {
			if i == n {
				summary := *q
				summary.Answers = f.answers(q)
				myui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center)).Children(func() {
					myui.Text(tr("核对回答", "Review answers")).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
					myui.Text(fmt.Sprintf(tr("%d / %d 已回答", "%d / %d answered"), len(summary.Answers), n)).Style(s.FontSize(12), s.TextColor(colTextSecondary))
				})
				myui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(220)).Children(func() { questionRows(&summary, tr, func(j int) { f.review = true; goTo(j) }) })
				myui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
					formAction(tr("上一步", "Back"), false, back).Disabled(f.busy.Get)
					formAction(tr("提交回答", "Submit answers"), true, func() { a.submitQuestions(q, f) }).Style(s.Grow(1)).Disabled(disabled)
				})
				return
			}
			field := q.Questions[i]
			empty := func() bool { return len(f.picks[i].Get()) == 0 && strings.TrimSpace(f.texts[i].Get()) == "" }
			if !field.Multi && field.Other {
				myui.Watch(f.texts[i].Get, func(text, _ string) {
					if strings.TrimSpace(text) != "" {
						f.picks[i].Set(nil)
					}
				})
			}
			skip := func() { reset(i); next() }
			ghost := func(label string, click func()) {
				compactTextButton(label, click, s.MinHeight(pickerDimension(28, 44))).Children(func() { myui.Text(label).Style(s.FontSize(12), s.TextColor(colTextSecondary)) })
			}
			myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				myui.Text(strings.TrimSpace(fmt.Sprintf("%d / %d  %s", i+1, n, field.Header))).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.MinWidth(0), s.Grow(1))
				ghost(tr("全部跳过", "Skip all"), func() {
					for j := range n {
						reset(j)
					}
					goTo(n)
				})
			})
			myui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(220)).Children(func() {
				myui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
					myui.Text(field.Text).Style(s.Width(s.Fill), s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
					for _, opt := range field.Options {
						active := func() bool { return slices.Contains(f.picks[i].Get(), opt.Label) }
						btn := focusableButton(opt.Label, func() {
							if !field.Multi {
								f.texts[i].Set("")
								f.picks[i].Set([]string{opt.Label})
								next()
								return
							}
							v := slices.Clone(f.picks[i].Peek())
							if j := slices.Index(v, opt.Label); j >= 0 {
								v = slices.Delete(v, j, j+1)
							} else {
								v = append(v, opt.Label)
							}
							f.picks[i].Set(v)
						})
						options = append(options, btn)
						role := myui.RoleRadio
						if field.Multi {
							role = myui.RoleCheckBox
						}
						btn.Role(role).Checked(active).Style(s.Width(s.Fill), s.MinHeight(46), s.Padding(6, 8), s.Gap(9), s.Align(s.Center), s.Radius(rheaRadiusControl), s.Hover(s.Background(colRowHover)), s.When(active, s.Background(colBarPressed))).Children(func() {
							radius := float32(8)
							if field.Multi {
								radius = 4
							}
							myui.Row().Style(s.Width(15), s.Height(15), s.Radius(radius), s.BorderWidth(1), s.BorderColor(colControlBorder), s.Align(s.Center), s.Justify(s.Center)).Children(func() { myui.Show(active, func() { glyph(icCheck, 12, colBarInk) }) })
							myui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
								myui.Text(opt.Label).Style(s.FontSize(13), s.TextColor(s.Palette.Text))
								if opt.Description != "" {
									myui.Text(opt.Description).Style(s.FontSize(12), s.TextColor(colTextSecondary))
								}
							})
						})
					}
					if field.Other || len(field.Options) == 0 {
						label := tr("输入回答", "Your answer")
						if len(field.Options) > 0 {
							label = tr("其他，请填写", "Other, type an answer")
						}
						myui.TextInput(f.texts[i]).OnSubmit(func() {
							if !myui.Untrack(empty) {
								next()
							}
						}).Placeholder(label).Label(label).Style(s.Width(s.Fill), formField(), s.MinHeight(44))
					}
				})
			})
			myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
				ghost(tr("跳过", "Skip"), skip)
				myui.Row().Style(s.Grow(1))
				if i > 0 {
					formAction(tr("上一步", "Back"), false, back)
				}
				if field.Multi || field.Other || len(field.Options) == 0 {
					label := tr("下一题", "Next")
					if i+1 == n || f.review {
						label = tr("核对回答", "Review")
					}
					formAction(label, false, next).Disabled(empty)
				} else {
					myui.Text(tr("选择后自动进入下一题", "Select to continue")).Style(s.FontSize(12), s.TextColor(colTextTertiary))
				}
			})
		})
	})
}
