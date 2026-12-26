package ui

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

var (
	trustEyebrow     = [2]string{"信任此项目？", "Trust this project?"}
	trustFound       = [2]string{"检测到 %d 项 Pi 项目配置：%s", "Found %d Pi project items: %s"}
	trustConsequence = [2]string{"信任后 Pi 会加载它们；.pi/mcp.json 里的 MCP 服务器将以你的账户权限运行。项目扩展不会加载。此选择会记住，可在项目设置中更改。", "Trusting lets Pi load them; the MCP servers in .pi/mcp.json run with your account's permissions. Project extensions never load. This choice is remembered and can be changed in the project's settings."}
	trustAndSend     = [2]string{"信任并发送", "Trust and send"}
	trustSendWithout = [2]string{"不信任，直接发送", "Send without trusting"}
	trustSaveFailed  = [2]string{"保存项目信任决定失败", "Could not save the project trust decision"}
	trustCheckFailed = [2]string{"检查项目信任失败", "Could not check project trust"}
	projTrust        = [2]string{"信任此项目", "Trust this project"}
	projUntrust      = [2]string{"取消信任此项目", "Stop trusting this project"}
)

// projectTrustAsk is the project a conversation is waiting to be trusted for,
// with the Pi configuration found in its folder.
type projectTrustAsk struct {
	HostID      string
	HostName    string
	WorkspaceID string
	Name        string
	Path        string
	Found       string
}

// trustCheckTarget identifies an in-flight ProjectTrustCheck for either an
// existing session or a draft target.
type trustCheckTarget struct {
	session client.SessionKey
	draft   sessionCreationTarget
}

type trustCheckGuard struct {
	target   trustCheckTarget
	snapshot composerDraftSnapshot
	provider protocol.Provider
}

func (a *App) checkingProjectTrust() bool {
	a.trustCheckRevision.Get()
	key := a.activeKey.Get()
	if key.SessionID != "" {
		return a.trustChecks[trustCheckTarget{session: key}]
	}
	if a.historyDraft == nil {
		return false
	}
	hostID, workspaceID, location := a.draftTarget()
	return a.trustChecks[trustCheckTarget{draft: sessionCreationTarget{hostID, workspaceID, location, a.historyDraft}}]
}

func (a *App) checkingProjectTrustPeek() bool {
	key := a.activeKey.Peek()
	if key.SessionID != "" {
		return a.trustChecks[trustCheckTarget{session: key}]
	}
	if a.historyDraft == nil {
		return false
	}
	hostID, workspaceID, location := a.draftTargetPeek()
	return a.trustChecks[trustCheckTarget{draft: sessionCreationTarget{hostID, workspaceID, location, a.historyDraft}}]
}

func (a *App) trustCheckStillCurrent(guard trustCheckGuard) bool {
	if a.lane != nil && a.lane.closed {
		return false
	}
	if a.activeKey.Peek() != guard.target.session {
		return false
	}
	if guard.target.session.SessionID == "" {
		if guard.target.draft.draft == nil || a.historyDraft != guard.target.draft.draft {
			return false
		}
		hostID, workspaceID, location := a.draftTargetPeek()
		if hostID != guard.target.draft.hostID || workspaceID != guard.target.draft.workspaceID || location != guard.target.draft.location {
			return false
		}
	}
	if !guard.snapshot.matches(a) {
		return false
	}
	curProvider := protocol.Provider(a.provider.Peek())
	if curProvider == "" && guard.target.session.SessionID != "" {
		curProvider = protocol.Provider(a.activeSess.Peek().Provider)
	}
	return curProvider == guard.provider
}

// askProjectTrust checks asynchronously whether a Pi conversation's project
// still needs a trust decision. When trust is not required (or not applicable),
// it invokes onAllowed on the UI thread; when trust is required it opens
// projectTrustDock and keeps the draft intact. A check that fails keeps the
// draft too, with the error shown: a message sent without a decision would
// start Pi on its own trust records.
func (a *App) askProjectTrust(hostID string, params protocol.ProjectTrustCheckParams, guard trustCheckGuard, onAllowed func()) {
	provider := params.Provider
	if provider == "" && params.SessionID != "" {
		provider = protocol.Provider(a.activeSess.Peek().Provider)
	}
	if provider != protocol.ProviderPi || (params.SessionID == "" && params.WorkspaceID == "") {
		onAllowed()
		return
	}
	checker, ok := a.client.(client.ProjectTrustChecker)
	if !ok {
		onAllowed()
		return
	}
	if a.trustChecks[guard.target] {
		return
	}
	a.trustChecks[guard.target] = true
	a.trustCheckRevision.Set(a.trustCheckRevision.Peek() + 1)
	a.runAsync(func() func() {
		st, err := checker.ProjectTrustCheck(context.Background(), hostID, params)
		return func() {
			delete(a.trustChecks, guard.target)
			a.trustCheckRevision.Set(a.trustCheckRevision.Peek() + 1)
			if !a.trustCheckStillCurrent(guard) {
				return
			}
			if err != nil {
				slog.Warn("check project trust failed", "host", hostID, "error", err)
				msg := trustCheckFailed[a.lang.Peek()] + ": " + formatClientErr(a.strPeek(), err)
				a.bannerErr.Set(msg)
				a.notifyToast(msg, "error")
				return
			}
			if st.Required {
				lang := a.lang.Peek()
				a.projectTrustAsk.Set(projectTrustAsk{
					HostID:      hostID,
					HostName:    a.hostByIDPeek(hostID).Name,
					WorkspaceID: st.Workspace.ID,
					Name:        st.Workspace.Name,
					Path:        st.Workspace.RootPath,
					Found:       fmt.Sprintf(trustFound[lang], len(st.Resources), strings.Join(st.Resources, " · ")),
				})
				return
			}
			onAllowed()
		}
	})
}

// projectTrustDock asks, above the composer as an approval does, whether the
// project's Pi configuration may load before the waiting message goes out.
func (a *App) projectTrustDock() {
	myui.Dynamic(func() {
		ask := a.projectTrustAsk.Get()
		if ask == (projectTrustAsk{}) {
			return
		}
		lang := a.lang.Get()
		offline := hostByID(a.hosts.Get(), ask.HostID).ConnState != client.ConnConnected
		approveKeycaps := a.effectiveShortcutKeycaps(shortcutApproveAction)
		denyKeycaps := a.effectiveShortcutKeycaps(shortcutDenyAction)
		// Escape puts the question away; the draft stays and asking again brings it back.
		myui.Shortcut(0, myui.KeyEscape, func() { a.projectTrustAsk.Set(projectTrustAsk{}) })
		myui.Column().Style(
			s.Width(s.Fill), s.Padding(13, 15), s.Radius(rheaRadiusPane), s.Gap(10),
			s.Background(colComposerBg),
			s.BorderWidth(1), s.BorderColor(colHairlineFirm),
			s.Shadow(colComposerLift),
		).OnKey(a.localApprovalKey).Children(func() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.Wrap(true)).Children(func() {
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Wrap(true), s.MaxWidth(s.Fill)).Children(func() {
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6)).Children(func() {
						statusDot(s.Palette.Warning, 6.5)
						myui.Text(trustEyebrow[lang]).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
					})
					agentBadge("Pi")
				})
				rheaWrappingPillBadge(fmt.Sprintf("%s @ %s", ask.Name, ask.HostName), colTextSecondary, colSurfaceSubtle, colHairline)
			})

			myui.Column().Style(
				s.Width(s.Fill), s.Radius(rheaRadiusField), s.Overflow(s.Clip),
				s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
			).Children(func() {
				myui.Row().Style(s.Width(s.Fill), s.Padding(9, 12)).Children(func() {
					myui.Text(ask.Path).Selectable().Style(s.Font("monospace"), s.FontSize(12.5), s.FontWeight(s.Medium), s.MinWidth(0), s.Grow(1))
				})
				myui.ScrollView().Style(
					s.Width(s.Fill), s.MaxHeight(120), s.Padding(8, 12),
					s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
				).Children(func() {
					myui.Text(ask.Found+"\n"+trustConsequence[lang]).Selectable().Style(
						s.FontSize(12), s.TextColor(colTextSecondary),
					)
				})
			})

			myui.Column().Style(s.Gap(6)).Children(func() {
				// Focused as it appears, so the keys answer and the composer stops typing.
				approvalChoiceRow(trustAndSend[lang], approveKeycaps, true, offline, func() { a.resolveProjectTrust(ask, true) }).AutoFocus()
				approvalChoiceRow(trustSendWithout[lang], denyKeycaps, false, offline, func() { a.resolveProjectTrust(ask, false) })
			})
		})
	})
}

// agentBadge names the agent a confirmation is about, as a risk badge does.
func agentBadge(label string) {
	rheaPillBadge(label, nil, colTextSecondary, colSurfaceSubtle, colHairline)
}

// resolveProjectTrust saves the decision, closes the question and lets the
// waiting message go; a failed save keeps the question up for another try.
func (a *App) resolveProjectTrust(ask projectTrustAsk, trust bool) {
	decision := protocol.ProjectTrustDeclined
	if trust {
		decision = protocol.ProjectTrustTrusted
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_, err := a.client.SetWorkspacePiTrust(ctx, ask.HostID, ask.WorkspaceID, decision)
		a.postUI(func() {
			if err != nil {
				slog.Warn("save project trust failed", "host", ask.HostID, "workspace", ask.WorkspaceID, "error", err)
				a.notifyToast(trustSaveFailed[a.lang.Peek()]+": "+formatClientErr(a.strPeek(), err), "error")
				return
			}
			a.projectTrustAsk.Set(projectTrustAsk{})
			a.sendMessage()
		})
	}()
}

func (a *App) setProjectTrust(hostID, workspaceID string, trust protocol.ProjectTrust) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if _, err := a.client.SetWorkspacePiTrust(ctx, hostID, workspaceID, trust); err != nil {
			slog.Warn("save project trust failed", "host", hostID, "workspace", workspaceID, "error", err)
			a.postUI(func() {
				a.notifyToast(trustSaveFailed[a.lang.Peek()]+": "+formatClientErr(a.strPeek(), err), "error")
			})
		}
	}()
}
