package ui

import (
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
)

// sessionCard renders the structured hover detail card for a sidebar session row:
// top header with title, status pill, agent identity, and elapsed time; bottom subtle
// metadata panel with project, host device, git branch/worktree, PR/subagents, and draft snippet.
func (a *App) sessionCard(panel myui.Element, sess client.Session, ws client.Workspace, host client.Host, now func() time.Time) {
	sKey := sess.Key()
	deviceIcon := hostDeviceIcon(host.Kind)
	draftSnippet := strings.Join(strings.Fields(strings.TrimSpace(sess.Draft)), " ")

	panel.Style(
		s.Of(menuSurface(), s.Width(296), s.Padding(0), s.Gap(0), s.Overflow(s.Clip)),
		s.Enter(s.Opacity(0), s.Y(-3), s.Scale(.985)), s.Exit(s.Opacity(0)),
		myui.Animate(&myui.Transition{Animation: myui.Animation{Duration: 150 * time.Millisecond, Ease: myui.EaseOut}, ExitDuration: 100 * time.Millisecond}),
	).Children(func() {
		// Top section: Title + Status pill + Agent & elapsed time
		myui.Column().Style(s.Width(s.Fill), s.Padding(11, 13, 10, 13), s.Gap(7)).Children(func() {
			myui.Text(func() string { return displaySessionTitle(a.str(), sess.Title) }).
				Style(s.FontSize(13.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.MaxLines(2), s.Width(s.Fill))

			myui.Dynamic(func() {
				lang := a.lang.Get()
				cp := stringsFor(lang)
				d := a.sidebarSessionSignal(sKey).Get()
				live := sess
				if d.session.ID != "" {
					live = d.session
				}
				effState := sidebarRowStatus(live, d.subs, d.needsApproval)
				statusText, statusState := a.sidebarRowTooltipStatus(sKey, effState, cp, lang)
				unread := statusState == client.SessionIdle && a.isUnread(live)

				var pillBg, pillBorder, pillInk s.Color
				pillLabel := statusText
				switch {
				case statusState == client.SessionWaitingApproval:
					pillBg, pillBorder, pillInk = colWarnWash, s.Palette.Warning.Alpha(0.28), s.Palette.Warning
				case statusState == client.SessionError:
					pillBg, pillBorder, pillInk = colDangerWash, colDangerBorder, s.Palette.Danger
				case statusState == client.SessionRunning || statusState == client.SessionWaitingSubagents:
					pillBg, pillBorder, pillInk = colSpinner.Alpha(0.12), colSpinner.Alpha(0.25), colSpinner
				case unread:
					pillBg, pillBorder, pillInk = colUnreadDot.Alpha(0.11), colUnreadDot.Alpha(0.24), colUnreadDot
					pillLabel = [2]string{"未读", "Unread"}[lang]
				default:
					pillBg, pillBorder, pillInk = colSurfaceSubtle, colHairline, colTextSecondary
				}

				myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
					// Status pill
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4),
						s.Height(20), s.Padding(0, 7), s.Radius(rheaRadiusKeycap), s.NoShrink(true),
						s.Background(pillBg), s.BorderWidth(1), s.BorderColor(pillBorder),
					).Children(func() {
						switch {
						case statusState != client.SessionIdle:
							agentStatusIcon(statusState, 11)
						case unread:
							statusDot(colUnreadDot, 5.5)
						default:
							statusDot(colTextTertiary, 5)
						}
						myui.Text(pillLabel).Style(s.FontSize(10.5), s.FontWeight(s.Medium), s.TextColor(pillInk), s.NoWrap(true))
					})

					// Agent + elapsed time
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5), s.MinWidth(0), s.Shrink(1)).Children(func() {
						if live.Provider != "" {
							agentMark(live.Provider, 12.5)
							myui.Text(providerDisplayName(live.Provider)).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.MaxLines(1), s.Shrink(1))
						}
						myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(3), s.NoShrink(true)).Children(func() {
							glyph(icClock, 10.5, colTextTertiary)
							myui.Text(func() string { return formatSessionElapsed(live, now(), a.lang.Get()) }).
								Style(s.FontSize(11), s.TextColor(colTextTertiary), s.NoWrap(true))
						})
					})
				})
			})
		})

		// Bottom structured metadata section
		myui.Column().Style(
			s.Width(s.Fill), s.Padding(9, 13, 10, 13), s.Gap(6),
			s.Background(colCanvasSubtle),
			s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
		).Children(func() {
			// Row 1: Project (left) | Device host (right)
			myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.Grow(1), s.MinWidth(0)).Children(func() {
					if ws.ID != "" {
						projectTile(ws, 15)
					} else {
						myui.Row().Style(s.Width(15), s.Height(15), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.Background(colRowSelected), s.NoShrink(true)).Children(func() {
							glyph(icFolder, 9.5, colTextSecondary)
						})
					}
					myui.Text(func() string {
						if ws.Name != "" {
							return ws.Name
						}
						return a.str().NoProject
					}).Style(s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
				})
				if host.Name != "" {
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.NoShrink(true),
						s.Height(19), s.Padding(0, 6), s.Radius(rheaRadiusKeycap),
						s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairline),
					).Children(func() {
						glyph(deviceIcon, 10.5, colTextTertiary)
						myui.Text(host.Name).Style(s.FontSize(10.5), s.TextColor(colTextSecondary), s.NoWrap(true))
					})
				}
			})

			// Row 2: Git branch / worktree (left) | PR / Issue / subagent badges (right)
			myui.Dynamic(func() {
				d := a.sidebarSessionSignal(sKey).Get()
				live := sess
				if d.session.ID != "" {
					live = d.session
				}
				journey := a.sidebarJourneySignal(sKey).Get()
				wtRunning := worktreeSetupRunning(live)
				hasGit := live.Branch != "" || wtRunning || d.subs > 0 || journey.kind != sideMarkNone || len(live.GitHub) > 0
				if !hasGit {
					return
				}
				lang := a.lang.Get()
				type cardGitItem struct {
					url   string
					state string
					label string
					num   string
				}
				var gitItems []cardGitItem
				seenURL := ""
				if journey.kind != sideMarkNone && journey.preview.url != "" {
					seenURL = journey.preview.url
					if c, err := protocol.GitHubURL(seenURL); err == nil {
						seenURL = c
					}
					num := journey.label
					if idx := strings.LastIndex(journey.preview.url, "/"); idx >= 0 && idx+1 < len(journey.preview.url) {
						num = "#" + journey.preview.url[idx+1:]
					}
					lbl := githubLabel(journey.preview.url)
					if journey.preview.state != "" {
						lbl += " · " + githubState(journey.preview.state, lang)
					}
					gitItems = append(gitItems, cardGitItem{url: journey.preview.url, state: journey.preview.state, label: lbl, num: num})
				}
				for _, u := range live.GitHub {
					if u == "" || len(gitItems) >= 2 {
						continue
					}
					canonical := u
					if c, err := protocol.GitHubURL(u); err == nil {
						canonical = c
					}
					if canonical == seenURL {
						continue
					}
					state := a.resolveSidebarGitHubState(live, u)
					lbl := githubLabel(canonical)
					if state != "" {
						lbl += " · " + githubState(state, lang)
					}
					num := "#" + canonical[strings.LastIndex(canonical, "/")+1:]
					gitItems = append(gitItems, cardGitItem{url: canonical, state: state, label: lbl, num: num})
				}
				myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5), s.Grow(1), s.MinWidth(0)).Children(func() {
						if wtRunning {
							glyph(icWorktree, 11.5, colTextTertiary)
							myui.Text(wtSetupSidebarSubtitle[lang]).Style(s.FontSize(11), s.TextColor(colTextSecondary), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
						} else if live.Branch != "" {
							glyph(icGitBranch, 11.5, colTextTertiary)
							myui.Text(live.Branch).Style(s.FontSize(11), s.TextColor(colTextSecondary), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
						}
					})
					if d.subs > 0 || len(gitItems) > 0 {
						myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
							if d.subs > 0 {
								sidebarSubagentBadge(d.subs)
							}
							for _, it := range gitItems {
								it := it
								ic, fg := githubStatusStyle(it.url, it.state)
								myui.Row().Style(
									s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(3.5),
									s.Height(18), s.Padding(0, 5.5), s.Radius(rheaRadiusKeycap), s.NoShrink(true),
									s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
									s.Hover(s.Background(colRowHover)),
									s.Pressed(s.Background(colBarPressed)),
									s.Cursor(s.CursorPointer),
								).Focusable().Role(myui.RoleButton).Label(it.label).OnClick(func() {
									a.openSidebarGitHubItem(live, it.url)
								}).Children(func() {
									glyph(ic, 11, fg)
									myui.Text(it.num).Style(s.FontSize(10.5), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.NoWrap(true))
								})
							}
						})
					}
				})
			})

			// Row 3: Draft preview snippet (when present)
			if draftSnippet != "" {
				myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5), s.Padding(2, 0, 0, 0)).Children(func() {
					glyph(icPencil, 10.5, s.Palette.Warning)
					myui.Text(func() string {
						return fmt.Sprintf("%s: %s", sideDraft[a.lang.Get()], draftSnippet)
					}).Style(s.FontSize(11), s.TextColor(colTextTertiary), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
				})
			}
		})
	})
}
