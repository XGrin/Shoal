package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

func (p *workspacePanel) hasRepositoryStashFeature() bool {
	h := p.hostByIDPeek(p.host)
	if h.ID == "" {
		return true
	}
	return slices.Contains(h.Features, protocol.FeatureRepositoryStash)
}

func (p *workspacePanel) hasRepositoryCommitDraftFeature() bool {
	h := p.hostByIDPeek(p.host)
	if h.ID == "" {
		return true
	}
	return slices.Contains(h.Features, protocol.FeatureRepositoryCommitDraft)
}

func (p *workspacePanel) cancelCommitDraft(g *panelGitState) {
	if g.commitDraftCancel != nil {
		g.commitDraftCancel()
		g.commitDraftCancel = nil
	}
	g.commitDraftSeq++
	g.commitDrafting.Set(false)
}

func (p *workspacePanel) requestCommitDraft(g *panelGitState, viewCtx context.Context) {
	if g.commitDrafting.Peek() {
		p.cancelCommitDraft(g)
		return
	}
	if !p.hasRepositoryCommitDraftFeature() {
		p.notifyToast(p.tr("当前 Engine 版本不支持 AI 生成提交信息。", "This Engine version does not support AI commit drafting."), "error")
		return
	}
	g.commitDraftSeq++
	seq := g.commitDraftSeq
	draftCtx, cancel := context.WithTimeout(viewCtx, 35*time.Second)
	g.commitDraftCancel = cancel
	g.commitDrafting.Set(true)

	langStr := "zh"
	if p.panelTarget.lang == LangEN {
		langStr = "en"
	}
	req := protocol.RepositoryRequest{
		WorkspaceID: p.workspace,
		Checkout:    p.dir,
		SessionID:   p.parent,
		Action:      "git.draft_commit",
		Language:    langStr,
	}
	go func() {
		defer cancel()
		res, err := p.client.(repositoryClient).Repository(draftCtx, p.host, req)
		p.postUI(func() {
			if seq != g.commitDraftSeq || viewCtx.Err() != nil {
				return
			}
			g.commitDraftCancel = nil
			g.commitDrafting.Set(false)
			if err != nil {
				if errors.Is(err, context.Canceled) {
					return
				}
				if p.mounted {
					p.notifyToast(classifyGitError(err, p.panelTarget.lang).detail, "error")
				}
				return
			}
			msg := strings.TrimSpace(res.CommitMessage)
			if msg == "" {
				if p.mounted {
					p.notifyToast(p.tr("AI 未能生成提交信息，请手动输入。", "AI returned an empty commit message; please type one manually."), "error")
				}
				return
			}
			g.commitMsg.Set(msg)
		})
	}()
}

func (p *workspacePanel) renderCommitDraftButton(g *panelGitState, viewCtx context.Context, disabledFn func() bool) {
	if !p.hasRepositoryCommitDraftFeature() {
		return
	}
	btnLabel := func() string {
		if g.commitDrafting.Get() {
			return p.tr("取消", "Cancel")
		}
		return p.tr("AI 生成", "AI Draft")
	}
	myui.Row().Style(
		s.Height(22), s.Padding(0, 7), s.Gap(4), s.Align(s.Center), s.Justify(s.Center),
		s.Radius(rheaRadiusKeycap+2),
		s.Background(colSurfaceSubtle),
		s.BorderWidth(1), s.BorderColor(colHairline),
		s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
		s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)),
		s.Cursor(s.CursorPointer), s.NoShrink(true),
	).Focusable().Role(myui.RoleButton).Label(btnLabel).Disabled(func() bool {
		if g.commitDrafting.Get() {
			return false
		}
		return disabledFn()
	}).OnClick(func() {
		p.requestCommitDraft(g, viewCtx)
	}).Children(func() {
		myui.Dynamic(func() {
			if g.commitDrafting.Get() {
				myui.Spinner().Style(s.Width(11), s.Height(11))
			} else {
				glyph(icSparkles, 12, colAccentTint)
			}
		})
		myui.Text(btnLabel).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.NoWrap(true))
	})
}

func (p *workspacePanel) renderStashControl(g *panelGitState, viewCtx context.Context, loadStatus func()) {
	if !p.hasRepositoryStashFeature() {
		return
	}

	loadStashes := func() {
		g.stashSeq++
		seq := g.stashSeq
		g.stashLoading.Set(true)
		go func() {
			ctx, cancel := context.WithTimeout(viewCtx, 15*time.Second)
			defer cancel()
			res, err := p.client.(repositoryClient).Repository(ctx, p.host, protocol.RepositoryRequest{
				WorkspaceID: p.workspace,
				Checkout:    p.dir,
				Action:      "stash.list",
			})
			p.postUI(func() {
				if seq != g.stashSeq || viewCtx.Err() != nil {
					return
				}
				g.stashLoading.Set(false)
				if err != nil {
					if p.mounted {
						p.notifyToast(classifyGitError(err, p.panelTarget.lang).title, "error")
					}
					return
				}
				g.stashes.Set(res.Stashes)
				g.stashLoaded = true
			})
		}()
	}

	runStashOp := func(req protocol.RepositoryRequest, okZH, okEN string, clearNote bool) {
		if g.busy.Peek() || g.stashLoading.Peek() {
			return
		}
		req.WorkspaceID = p.workspace
		req.Checkout = p.dir
		g.stashLoading.Set(true)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			res, err := p.client.(repositoryClient).Repository(ctx, p.host, req)
			p.postUI(func() {
				g.stashLoading.Set(false)
				if err != nil {
					if p.mounted {
						p.notifyToast(classifyGitError(err, p.panelTarget.lang).detail, "error")
					}
					loadStashes()
					return
				}
				g.stashes.Set(res.Stashes)
				g.stashLoaded = true
				if clearNote {
					g.stashNote.Set("")
				}
				if p.mounted {
					p.notifyToast(p.tr(okZH, okEN), "info")
					loadStatus()
				}
			})
		}()
	}

	stashCount := func() int {
		if g.stashLoaded {
			return len(g.stashes.Get())
		}
		if st := g.status.Get(); st != nil {
			return st.StashCount
		}
		return 0
	}

	anchor := myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5),
		s.Height(26), s.Padding(0, 8), s.Radius(rheaRadiusControl),
		s.Background(colSurfaceRaised),
		s.BorderWidth(1), s.BorderColor(colHairline),
		s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
		s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)),
		s.Cursor(s.CursorPointer), s.NoShrink(true),
	).Focusable().Role(myui.RoleButton).Label(p.tr("管理 Stash", "Manage stashes")).Disabled(g.busy.Get)
	onStashActivate := suppressAutoFocusRing(anchor, g.stashMenuOpen)
	anchor.OnClick(func() {
		onStashActivate()
		if g.busy.Peek() {
			return
		}
		next := !g.stashMenuOpen.Peek()
		g.stashMenuOpen.Set(next)
		if next {
			loadStashes()
		}
	})
	anchor.Children(func() {
		glyph(icArchive, 13, colBarInk)
		myui.Text("Stash").Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.NoWrap(true))
		myui.Dynamic(func() {
			n := stashCount()
			if n <= 0 {
				return
			}
			myui.Row().Style(
				s.Height(17), s.Padding(0, 5), s.Radius(4),
				s.Align(s.Center), s.Justify(s.Center),
				s.Background(colSurfaceSubtle), s.NoShrink(true),
			).Children(func() {
				myui.Text(fmt.Sprintf("%d", n)).Style(s.FontSize(10.5), s.FontWeight(s.Semibold), s.TextColor(colTextSecondary), s.NoWrap(true))
			})
		})
	})

	adaptivePicker(anchor, g.stashMenuOpen, p.tr("Stash 暂存", "Git Stash"), sheetList, func(panel myui.Element) {
		locationPanel(panel, 340)
		panel.Style(s.Padding(0), s.Gap(0)).Children(func() {
			// Header
			myui.Row().Style(
				s.Width(s.Fill), s.Height(38), s.Padding(0, 12), s.Gap(6), s.Align(s.Center),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline), s.NoShrink(true),
			).Children(func() {
				glyph(icArchive, 14, colTextSecondary)
				myui.Text(p.tr("Stash 暂存", "Git Stash")).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.Grow(1), s.MinWidth(0))
				iconBtn(icRefresh, p.tr("刷新 Stash", "Refresh stashes"), loadStashes).Disabled(g.stashLoading.Get)
			})

			// New stash form
			myui.Column().Style(
				s.Width(s.Fill), s.Padding(10, 12), s.Gap(8),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline), s.NoShrink(true),
			).Children(func() {
				pushStash := func() {
					runStashOp(protocol.RepositoryRequest{
						Action:           "stash.push",
						Message:          strings.TrimSpace(g.stashNote.Peek()),
						IncludeUntracked: g.stashIncludeUntracked.Peek(),
					}, "已暂存本地更改到 Stash", "Stashed local changes", true)
				}
				myui.TextInput(g.stashNote).Placeholder(p.tr("暂存备注（可选）", "Stash note (optional)")).OnSubmit(pushStash).Disabled(g.stashLoading.Get).Style(
					s.Width(s.Fill), formField(),
				).Label(p.tr("Stash 备注", "Stash note"))

				myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
					untrackedLabel := p.tr("包含未跟踪文件", "Include untracked")
					myui.Row().Style(
						s.Align(s.Center), s.Gap(6), s.Height(24), s.Cursor(s.CursorPointer), s.MinWidth(0), s.Shrink(1),
					).Focusable().Role(myui.RoleButton).Label(untrackedLabel).Disabled(g.stashLoading.Get).OnClick(func() {
						g.stashIncludeUntracked.Update(func(v bool) bool { return !v })
					}).Children(func() {
						myui.Dynamic(func() {
							gitCheckboxGlyph(g.stashIncludeUntracked.Get(), false)
						})
						myui.Text(untrackedLabel).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.MaxLines(1))
					})

					canStash := func() bool {
						st := g.status.Get()
						return !g.busy.Get() && !g.stashLoading.Get() && st != nil && st.Conflicts == 0 && len(st.Changes) > 0
					}
					sizedActionBtn(p.tr("暂存更改", "Stash changes"), 28, true, pushStash).Disabled(func() bool { return !canStash() })
				})
			})

			// Stash list
			myui.ScrollView().Scrollbars(false).Style(s.MaxHeight(260), s.Width(s.Fill)).Children(func() {
				myui.Dynamic(func() {
					entries := g.stashes.Get()
					loading := g.stashLoading.Get()
					if loading && len(entries) == 0 {
						myui.Column().Style(s.Width(s.Fill), s.Height(72), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
							loadingMessage(p.tr("正在读取 Stash…", "Loading stashes…"))
						})
						return
					}
					if len(entries) == 0 {
						myui.Column().Style(s.Width(s.Fill), s.Height(84), s.Align(s.Center), s.Justify(s.Center), s.Padding(12)).Children(func() {
							myui.Text(p.tr("暂无 Stash 记录", "No stashes yet")).Style(s.FontSize(12.5), s.TextColor(colTextSecondary))
						})
						return
					}
					myui.Column().Style(s.Width(s.Fill), s.Padding(6), s.Gap(4)).Children(func() {
						for _, entry := range entries {
							entry := entry
							myui.Column().Style(
								s.Width(s.Fill), s.Padding(8, 10), s.Gap(6),
								s.Radius(rheaRadiusControl),
								s.Background(colSurfaceSubtle),
								s.BorderWidth(1), s.BorderColor(colHairline),
							).Children(func() {
								title := entry.Message
								if title == "" {
									title = entry.Ref
								}
								myui.Text(title).Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.MaxLines(2))

								metaParts := []string{entry.Ref}
								if entry.Branch != "" {
									metaParts = append(metaParts, entry.Branch)
								}
								if rel := formatRelativeCommitTime(entry.Timestamp, entry.Date, p.panelTarget.lang); rel != "" {
									metaParts = append(metaParts, rel)
								}
								myui.Text(strings.Join(metaParts, " · ")).Style(s.FontSize(11), s.TextColor(colTextTertiary), s.MaxLines(1))

								myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
									stashRowBtn := func(label string, danger bool, onClick func()) {
										fg := s.Palette.Text
										if danger {
											fg = s.Palette.Danger
										}
										myui.Row().Style(
											s.Height(24), s.Padding(0, 8), s.Radius(rheaRadiusKeycap+1),
											s.Align(s.Center), s.Justify(s.Center),
											s.Background(colSurfaceRaised),
											s.BorderWidth(1), s.BorderColor(colHairline),
											s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
											s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)),
											s.Cursor(s.CursorPointer), s.NoShrink(true),
										).Focusable().Role(myui.RoleButton).Label(label + " " + entry.Ref).Disabled(func() bool { return g.busy.Get() || g.stashLoading.Get() }).OnClick(onClick).Children(func() {
											myui.Text(label).Style(s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(fg), s.NoWrap(true))
										})
									}
									stashRowBtn(p.tr("应用", "Apply"), false, func() {
										runStashOp(protocol.RepositoryRequest{Action: "stash.apply", Revision: entry.OID}, "已应用 Stash", "Applied stash", false)
									})
									stashRowBtn(p.tr("弹出", "Pop"), false, func() {
										runStashOp(protocol.RepositoryRequest{Action: "stash.pop", Revision: entry.OID}, "已弹出 Stash", "Popped stash", false)
									})
									myui.Box().Style(s.Grow(1))
									stashRowBtn(p.tr("删除", "Drop"), true, func() {
										target := entry
										g.stashDropTarget.Set(&target)
										g.stashDropOpen.Set(true)
									})
								})
							})
						}
					})
				})
			})
		})
	}, myui.Placement{Side: myui.SideBottom, Align: s.End, Offset: 4})

	// Drop confirmation dialog (native modal, matching Discard confirmation pattern).
	myui.Dialog(g.stashDropOpen, func(panel myui.Element) {
		target := g.stashDropTarget.Peek()
		if target == nil {
			return
		}
		title := target.Message
		if title == "" {
			title = target.Ref
		}
		panel.Style(dialogSurface(360)).Children(func() {
			myui.Text(p.tr("删除此 Stash 记录？", "Drop this stash?")).Style(s.FontSize(15), s.FontWeight(s.Semibold))
			body := fmt.Sprintf(
				p.tr("将永久删除 %s（%s）。此操作无法撤销。", "This will permanently drop %s (%s). This cannot be undone."),
				target.Ref, title,
			)
			myui.Text(body).Style(s.FontSize(13), s.TextColor(colTextSecondary))
			myui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8), s.Padding(4, 0, 0, 0)).Children(func() {
				sizedActionBtn(p.tr("取消", "Cancel"), 30, false, func() { g.stashDropOpen.Set(false) })
				destructiveButton(p.tr("删除", "Drop"), func() {
					if g.busy.Peek() || g.stashLoading.Peek() {
						return
					}
					g.stashDropOpen.Set(false)
					runStashOp(protocol.RepositoryRequest{Action: "stash.drop", Revision: target.OID}, "已删除 Stash", "Dropped stash", false)
				}).Disabled(func() bool { return g.busy.Get() || g.stashLoading.Get() })
			})
		})
	})
}
