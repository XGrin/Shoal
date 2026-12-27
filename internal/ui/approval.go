package ui

import (
	"fmt"
	"strings"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

func (r *transcriptRow) scopedApproval() bool {
	return r.approval != nil && (r.approval.Risk == client.RiskSafe || r.approval.Risk == client.RiskRisky || r.approval.Risk == client.RiskDestructive)
}

func (l Lang) approvalText(zh, en string) string {
	if l == LangZH {
		return zh
	}
	return en
}

func approvalTitle(l Lang, ap *client.Approval, agent string) string {
	tr := l.approvalText
	if ap.Agent != "" {
		agent = ap.Agent
	}
	switch strings.ToLower(ap.ToolName) {
	case "run", "command", "bash", "shell", "powershell", "execute":
		return agent + tr(" 想要运行命令", " wants to run a command")
	case "file edit", "edit", "write":
		return agent + tr(" 想要编辑文件", " wants to edit a file")
	case "permissions":
		return agent + tr(" 请求权限", " requests permissions")
	}
	return agent + tr(" 想要使用 ", " wants to use ") + ap.ToolName
}

type approvalForm struct {
	scope          *myui.Signal[string]
	open, showNote *myui.Signal[bool]
}

func (a *App) scopedDock(row *transcriptRow) {
	ap := row.approval
	lang := a.lang.Get()
	tr := lang.approvalText
	cp := a.str()
	title := func() string { return approvalTitle(lang, ap, providerDisplayName(a.activeSess.Get().Provider)) }
	disabled := func() bool {
		return a.chatTargetHost().ConnState != client.ConnConnected || a.approvalResolving(a.activeKey.Get(), ap.ID)
	}
	danger := ap.Risk == client.RiskDestructive
	if row.approvalNote == nil {
		row.approvalNote = myui.NewSignal("")
	}
	note := row.approvalNote
	if row.approvalForm == nil {
		initial := ""
		if danger || ap.NoOnce || note.Peek() != "" {
			initial = "deny"
		}
		row.approvalForm = &approvalForm{scope: myui.NewSignal(initial), open: myui.NewSignal(danger), showNote: myui.NewSignal(note.Peek() != "")}
	}
	selected, open, showNote := row.approvalForm.scope, row.approvalForm.open, row.approvalForm.showNote
	type choice struct{ scope, label, help string }
	once := choice{"", tr("允许一次", "Allow once"), tr("仅限此次操作", "Only this operation")}
	if ap.Turn {
		once = choice{"", tr("本回合允许", "Allow for turn"), tr("回合结束后失效", "Expires when this turn ends")}
	}
	choices := []choice{}
	if !ap.NoOnce {
		choices = append(choices, once)
	}
	if !danger && ap.Session {
		choices = append(choices, choice{protocol.ScopeSession, tr("本会话始终允许", "Allow for session"), tr("本会话内匹配的操作不再询问", "Matching requests in this session only")})
	}
	if !danger && ap.Always {
		choices = append(choices, choice{protocol.ScopeAlways, tr("始终允许", "Always allow"), tr("今后匹配此规则时不再询问", "Remember this rule for future requests")})
	}
	deny := choice{"deny", cp.ApproveNo, tr("阻止此次操作", "Block this operation")}
	choices = append(choices, deny)
	yesKey, noKey := a.effectiveShortcutKeycaps(shortcutApproveAction), a.effectiveShortcutKeycaps(shortcutDenyAction)
	myui.Column().Style(s.Width(s.Fill), s.Padding(12), s.Gap(7), s.Background(colComposerBg), s.Radius(rheaRadiusPane), s.BorderWidth(1), s.BorderColor(colHairlineFirm), s.Shadow(colComposerLift)).OnKey(a.localApprovalKey).Children(func() {
		liveAlert(myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true))).Children(func() {
			myui.Text(title).Style(s.Grow(1), s.MinWidth(0), s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
			myui.Dynamic(func() {
				a.rows.Get()
				count := 0
				for _, r := range a.transcriptIndex.approvals {
					if row != r && row.turnID == r.turnID && r.decision.Get() == client.ApprovalPending {
						count++
					}
				}
				if count > 0 {
					myui.Text(fmt.Sprintf(tr("还有 %d 项", "%d more"), count)).Style(s.FontSize(12), s.TextColor(colTextSecondary))
				}
			})
			riskBadge(cp, ap.Risk)
		})
		myui.Row().Style(s.Width(s.Fill), s.Padding(8), s.Background(colCanvasSubtle), s.Radius(rheaRadiusField), s.Align(s.Center), s.Gap(6)).Focusable().Role(myui.RoleButton).Label(tr("涉及的内容", "Details")).Expanded(open.Get).OnClick(func() { open.Set(!open.Peek()) }).Children(func() {
			myui.Text(tr("涉及的内容", "Details")).Style(s.FontSize(12), s.TextColor(colTextSecondary))
			myui.Text(ap.Command).Style(s.Font("monospace"), s.FontSize(12), s.Grow(1), s.MinWidth(0), s.MaxLines(1), s.TextColor(s.Palette.Text))
			foldChevronDown(open.Get, 12, colTextSecondary)
		})
		myui.Show(open.Get, func() {
			myui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(100)).Children(func() {
				myui.Text(strings.TrimSpace(strings.Join([]string{ap.Command, ap.Reason, ap.Details}, "\n"))).Selectable().Style(s.Width(s.Fill), s.FontSize(12), s.Font("monospace"), s.TextColor(s.Palette.Text))
			})
		})
		myui.Column().Role(myui.RoleRadioGroup).Label(title).Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
			for _, c := range choices {
				active := func() bool { return selected.Get() == c.scope }
				btn, _ := buttonBase(buttonGhost, c.label, 46, func() {
					selected.Set(c.scope)
					if c != deny {
						showNote.Set(false)
						note.Set("")
					}
				})
				btn.Role(myui.RoleRadio).Checked(active).Disabled(disabled).Style(s.Width(s.Fill), s.Padding(0, 9), s.Gap(9), s.Justify(s.Start), s.When(active, s.Background(colBarPressed))).Children(func() {
					myui.Text(func() string {
						if active() {
							return "◉"
						}
						return "○"
					}).Style(s.FontSize(16), s.TextColor(s.Palette.Text))
					myui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
						myui.Text(c.label).Style(s.FontSize(13), s.TextColor(s.Palette.Text))
						myui.Text(c.help).Style(s.FontSize(11.5), s.TextColor(colTextSecondary), s.MaxLines(1))
					})
					if c == once {
						rheaKbd(yesKey, false)
					} else if c == deny {
						rheaKbd(noKey, false)
					}
				})
			}
		})
		add := tr("附带说明", "Add note")
		myui.Show(showNote.Get, func() {
			myui.TextInput(note).Placeholder(add).Label(add).Disabled(disabled).Style(s.Width(s.Fill), formField())
		})
		myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Wrap(true), s.Justify(s.SpaceBetween)).Children(func() {
			if ap.CanNote {
				interruptedActionButton("+ "+add, buttonGhost, func() {
					selected.Set(deny.scope)
					showNote.Set(!showNote.Peek())
					if !showNote.Peek() {
						note.Set("")
					}
				}).Disabled(disabled)
			} else {
				myui.Row()
			}
			myui.Dynamic(func() {
				scope := selected.Get()
				c := deny
				for _, option := range choices {
					if option.scope == scope {
						c = option
						break
					}
				}
				tier := buttonPrimary
				label := c.label
				answer := protocol.ApprovalAnswer{Scope: c.scope}
				if c == deny {
					tier = buttonDestructive
					answer = protocol.ApprovalAnswer{Note: strings.TrimSpace(note.Get())}
					if answer.Note != "" {
						label = tr("拒绝并发送说明", "Deny and send note")
					}
				}
				b, _ := buttonBase(tier, tr("确认", "Confirm ")+label, pickerDimension(34, mobileTouchTarget), func() { a.submitApproval(ap.ID, c != deny, answer) })
				b.Disabled(disabled).Style(s.Padding(0, 14)).Children(func() { myui.Text(label).Style(buttonTextAttr(tier, 13)) })
			})
		})
	})
}
