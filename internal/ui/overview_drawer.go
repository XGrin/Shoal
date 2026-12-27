package ui

import (
	"fmt"
	"strings"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

var (
	overviewDrawerTitlePrefix = [2]string{"上下文预览", "Context preview"}
	overviewDrawerDiffTab     = [2]string{"改动 Diff", "Changes Diff"}
	overviewDrawerThreadTab   = [2]string{"近期对话", "Recent thread"}
	overviewDrawerEmptyCopy   = [2]string{"点击任意卡片的「预览 Diff」查看改动与近期对话。", "Click \"Preview Diff\" on any card to inspect diffs and recent messages."}
	overviewDrawerNoThread    = [2]string{"暂无近期对话记录。", "No recent conversation messages."}
)

func (a *App) openOverviewContextDrawer(target overviewDrawerTarget, initialTab int) {
	shell := a.shellApp()
	shell.overview.drawerTarget.Set(target)
	shell.overview.drawerTab.Set(initialTab)
	shell.overview.drawerOpen.Set(true)
	shell.overview.drawerLoading.Set(true)
	shell.overview.drawerLoadGen++
	gen := shell.overview.drawerLoadGen

	shell.runAsync(func() func() {
		_, items, diffs, err := shell.client.SessionDetail(target.sessionKey)
		return func() {
			if gen != shell.overview.drawerLoadGen {
				return
			}
			shell.overview.drawerLoading.Set(false)
			if err != nil {
				shell.overview.drawerDiffs.Set(nil)
				shell.overview.drawerItems.Set(nil)
				return
			}
			layoutIdx := shell.diffLayout.Peek()
			wrap := shell.appPrefs.Peek().DiffWrapLines
			entries := make([]*diffEntry, 0, len(diffs))
			for _, df := range diffs {
				de := buildDiffEntry(df, layoutIdx)
				if de.state != nil {
					de.state.Wrap = wrap
				}
				entries = append(entries, de)
			}
			shell.overview.drawerDiffs.Set(entries)
			if len(entries) > 0 {
				shell.overview.drawerSelectedDiff.Set(entries[0].file.Path)
			} else {
				shell.overview.drawerSelectedDiff.Set("")
			}
			shell.overview.drawerItems.Set(items)
		}
	})
}

func (a *App) toggleOverviewContextDrawer() {
	shell := a.shellApp()
	if shell.overview.drawerOpen.Peek() {
		shell.overview.drawerOpen.Set(false)
		return
	}
	if target := shell.overview.drawerTarget.Peek(); target.sessionKey.SessionID != "" {
		shell.overview.drawerOpen.Set(true)
		return
	}
	// If no card has been selected yet, auto-preview the first visible approval or delivery.
	snap := shell.overview.snapshot.Peek()
	hostFilter := shell.overview.hostFilter.Peek()
	if approvals := shell.overviewVisibleApprovals(snap, hostFilter); len(approvals) > 0 {
		it := approvals[0]
		shell.openOverviewContextDrawer(overviewDrawerTarget{
			sessionKey:   it.SessionKey,
			sessionTitle: it.SessionTitle,
			provider:     it.Provider,
			hostName:     it.Approval.HostName,
		}, 0)
		return
	}
	if deliveries := shell.overviewVisibleDeliveries(snap, hostFilter); len(deliveries) > 0 {
		d := deliveries[0]
		shell.openOverviewContextDrawer(overviewDrawerTarget{
			sessionKey:   d.SessionKey,
			sessionTitle: d.SessionTitle,
			provider:     d.Provider,
			hostName:     d.HostName,
		}, 0)
		return
	}
	shell.overview.drawerOpen.Set(true)
}

// overviewContextDrawer renders the on-demand 380px right-hand context drawer
// with "改动 Diff" and "近期对话" tabs without leaving the Overview view.
func (a *App) overviewContextDrawer() {
	myui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(colCanvasBg),
	).Children(func() {
		// Header: title + close button + 2-tab segmented switcher
		myui.Column().Style(
			s.Width(s.Fill), s.Padding(12, 14), s.Gap(10), s.NoShrink(true),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
		).Children(func() {
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8),
			).Children(func() {
				myui.Text(func() string {
					lang := a.lang.Get()
					t := a.overview.drawerTarget.Get()
					if t.sessionKey.SessionID == "" {
						return overviewDrawerTitlePrefix[lang]
					}
					parts := []string{overviewDrawerTitlePrefix[lang]}
					if p := providerDisplayName(t.provider); p != "" {
						parts = append(parts, p)
					}
					if t.hostName != "" {
						parts = append(parts, t.hostName)
					}
					return strings.Join(parts, " · ")
				}).Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.MaxLines(1), s.MinWidth(0), s.Grow(1))

				iconBtn(icClose, func() string { return [2]string{"关闭", "Close"}[a.lang.Get()] }, func() {
					a.overview.drawerOpen.Set(false)
				}).Style(s.Width(24), s.Height(24))
			})

			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center)).Children(func() {
				segmentedTrack(false, func() {
					segmentedTab(func() string { return overviewDrawerDiffTab[a.lang.Get()] }, func() bool {
						return a.overview.drawerTab.Get() == 0
					}, func() { a.overview.drawerTab.Set(0) })
					segmentedTab(func() string { return overviewDrawerThreadTab[a.lang.Get()] }, func() bool {
						return a.overview.drawerTab.Get() == 1
					}, func() { a.overview.drawerTab.Set(1) })
				})
			})
		})

		myui.Dynamic(func() {
			lang := a.lang.Get()
			target := a.overview.drawerTarget.Get()
			if target.sessionKey.SessionID == "" {
				myui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(24), s.Gap(8)).Children(func() {
					emptyMessage(icPanelRight, overviewDrawerTitlePrefix[lang], overviewDrawerEmptyCopy[lang])
				})
				return
			}
			if a.overview.drawerLoading.Get() {
				myui.Column().Style(s.Grow(1), s.Padding(16), s.Gap(10)).Children(func() {
					rheaSkeletonBar(0, 28)
					rheaSkeletonBar(0, 28)
					rheaSkeletonBar(0, 120)
				})
				return
			}
			if a.overview.drawerTab.Get() == 0 {
				a.overviewDrawerDiffBody()
			} else {
				a.overviewDrawerThreadBody(target)
			}
		})
	})
}

func (a *App) overviewDrawerDiffBody() {
	myui.Dynamic(func() {
		entries := a.overview.drawerDiffs.Get()
		selected := a.overview.drawerSelectedDiff.Get()
		cp := a.str()

		if len(entries) == 0 {
			myui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(24), s.Gap(8)).Children(func() {
				emptyMessage(icFile, cp.NoDiffs, "")
			})
			return
		}

		var current *diffEntry
		for _, e := range entries {
			if e.file.Path == selected {
				current = e
				break
			}
		}
		if current == nil {
			current = entries[0]
		}

		myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			// Changed-file list reusing inspector.go file row style
			myui.Column().Style(
				s.Padding(8, 10), s.Gap(3), s.NoShrink(true),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
			).Children(func() {
				for _, e := range entries {
					e := e
					isSel := e.file.Path == current.file.Path
					badgeCol, badgeBg := s.Palette.Warning, colWarnWash
					if e.file.Status == "A" {
						badgeCol, badgeBg = s.Palette.Success, colSuccessWash
					} else if e.file.Status == "D" {
						badgeCol, badgeBg = s.Palette.Danger, colDangerWash
					}
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
						s.Height(30), s.Padding(0, 8), s.Radius(rheaRadiusControl), s.Gap(8),
						selectableRow(isSel), s.Pressed(s.Background(colBarPressed)),
						s.Cursor(s.CursorPointer),
					).Focusable().Role(myui.RoleButton).Label(e.file.Path).
						OnClick(func() { a.overview.drawerSelectedDiff.Set(e.file.Path) }).
						Children(func() {
							myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.MinWidth(0), s.Grow(1)).Children(func() {
								myui.Row().Style(
									s.Width(18), s.Height(18), s.Radius(rheaRadiusKeycap),
									s.Align(s.Center), s.Justify(s.Center),
									s.Background(badgeBg), s.NoShrink(true),
								).Children(func() {
									myui.Text(e.file.Status).Style(
										s.Font("monospace"), s.FontSize(10.5), s.FontWeight(s.Semibold),
										s.TextColor(badgeCol), s.NoWrap(true),
									)
								})
								myui.Text(e.file.Path).Style(
									s.Font("monospace"), s.FontSize(12), s.When(isSel, s.FontWeight(s.Medium)),
									s.MaxLines(1), s.MinWidth(0), s.Grow(1),
								)
							})
							myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
								if e.file.Additions > 0 {
									myui.Text(fmt.Sprintf("+%d", e.file.Additions)).Style(
										s.Font("monospace"), s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(s.Palette.Success), s.NoWrap(true),
									)
								}
								if e.file.Deletions > 0 {
									myui.Text(fmt.Sprintf("-%d", e.file.Deletions)).Style(
										s.Font("monospace"), s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(s.Palette.Danger), s.NoWrap(true),
									)
								}
							})
						})
				}
			})

			a.renderDiffViewWithQuotePopover(current.state, current.file.Path, s.Of(s.Grow(1), s.Width(s.Fill), s.MinHeight(180)), false, nil, nil)
		})
	})
}

func (a *App) overviewDrawerThreadBody(target overviewDrawerTarget) {
	myui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		myui.Dynamic(func() {
			items := a.overview.drawerItems.Get()
			lang := a.lang.Get()
			if len(items) == 0 {
				myui.Column().Style(s.Padding(24), s.Align(s.Center), s.Gap(8)).Children(func() {
					emptyMessage(icInbox, overviewDrawerNoThread[lang], "")
				})
				return
			}
			// Show up to the latest 12 conversation entries in compact form.
			start := 0
			if len(items) > 12 {
				start = len(items) - 12
			}
			myui.Column().Style(s.Width(s.Fill), s.Padding(12), s.Gap(8)).Children(func() {
				for _, it := range items[start:] {
					roleLabel := ""
					body := ""
					bg := colSurfaceRaised
					switch it.Kind {
					case client.ItemUserMessage:
						roleLabel = [2]string{"你", "You"}[lang]
						body = strings.TrimSpace(it.Markdown)
						bg = colUserBubble
					case client.ItemAssistantMessage:
						roleLabel = providerDisplayName(target.provider)
						if roleLabel == "" {
							roleLabel = "Agent"
						}
						body = strings.TrimSpace(it.Markdown)
					case client.ItemToolCall:
						if it.Tool != nil {
							roleLabel = it.Tool.Name
							body = it.Tool.Command
							if body == "" {
								body = it.Tool.Summary
							}
							bg = colCanvasSubtle
						}
					case client.ItemApproval:
						if it.Approval != nil {
							roleLabel = a.strPeek().ApproveEyebrow
							body = it.Approval.Command
							bg = colWarnWash
						}
					default:
						continue
					}
					if body == "" {
						continue
					}
					myui.Column().Style(
						s.Width(s.Fill), s.Padding(8, 10), s.Radius(rheaRadiusField), s.Gap(3),
						s.Background(bg), s.BorderWidth(1), s.BorderColor(colHairline),
					).Children(func() {
						myui.Text(roleLabel).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
						myui.Text(body).Style(s.FontSize(12), s.TextColor(s.Palette.Text), s.MaxLines(6))
					})
				}

				myui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Padding(4, 0, 0, 0)).Children(func() {
					overviewSecondaryBtn(overviewOpenSessionCopy[lang], false, func() {
						a.jumpFromOverviewToSession(target.sessionKey)
					})
				})
			})
		})
	})
}
