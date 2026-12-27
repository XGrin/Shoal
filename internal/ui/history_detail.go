package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

func historyCard() []s.Attr {
	return []s.Attr{s.Grow(1), s.MinHeight(0), groupCard()}
}

func (p *workspacePanel) revisionDetails(h *panelHistoryState, det *protocol.RepositoryResult) {
	c := *det.Revision
	history := p.state.history
	for _, row := range history.commits.Get() {
		if row.ID == c.ID {
			c.PullURL, c.Avatar = row.PullURL, row.Avatar
			break
		}
	}
	added, deleted := 0, 0
	for _, ch := range det.Changes {
		added += ch.Added
		deleted += ch.Deleted
	}

	myui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(8), s.Gap(10)).Children(func() {
		myui.ScrollView().Style(s.Width(s.Fill), s.Dynamic(func() s.Attr { return s.MaxHeight(max(160, p.panelSize.Get().Height*0.52)) })).Children(func() {
			myui.Column().Style(s.Width(s.Fill), s.Padding(4, 10), s.Gap(9)).Children(func() {
				myui.Text(c.Title).Style(s.Width(s.Fill), s.FontSize(14), s.FontWeight(s.Semibold))
				if c.Body != "" {
					myui.Text(c.Body).Style(s.Width(s.Fill), s.FontSize(12.5), s.TextColor(colTextSecondary), s.When(func() bool { return !h.full.Get() }, s.MaxLines(8)), foldMotion)
					if len([]rune(c.Body)) > 96 || strings.Count(c.Body, "\n") >= 7 {
						myui.DynamicOn(h.full.Get, func(full bool) {
							label := p.tr("显示完整信息", "Show full message")
							if full {
								label = p.tr("收起", "Collapse")
							}
							myui.Row().Style(s.Width(s.Fill), s.Justify(s.Center)).Children(func() { panelButton(label, func() { h.full.Set(!full) }) })
						})
					}
				}
				myui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
					githubAuthor(c.Author, p.historyAvatar(history, c.Avatar), 20)
					date := c.Date
					if c.Timestamp > 0 {
						date = formatMessageTimestamp(time.Unix(c.Timestamp, 0), time.Now(), p.panelTarget.lang)
					}
					githubMeta(date)
				})
				myui.Row().Style(s.Align(s.Center), s.Gap(5), s.Wrap(true), s.Width(s.Fill)).Children(func() {
					copied, copyID := newCopyFeedback(func() string { return p.tr("已复制", "Copied") })
					myui.Row().Style(
						s.Align(s.Center), s.Justify(s.Center),
						s.MinWidth(minTargetSize), s.MinHeight(minTargetSize),
						s.Padding(0, 6), s.Radius(rheaRadiusKeycap),
						s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colControlBorder),
						s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
						s.Cursor(s.CursorPointer), s.NoShrink(true),
					).Tooltip(c.ID).Focusable().Role(myui.RoleButton).Label(p.tr("复制提交 SHA", "Copy commit SHA")).OnClick(func() { copyID(c.ID) }).Children(func() {
						myui.Text(func() string {
							if copied.Get() {
								return p.tr("已复制", "Copied")
							}
							return c.ID[:min(7, len(c.ID))]
						}).Style(s.Font("monospace"), s.FontSize(11), s.NoWrap(true))
					})
					if len(c.Parents) > 0 {
						open := myui.NewSignal(false)
						label := p.tr(fmt.Sprintf("%d 个父提交", len(c.Parents)), gitPlural(len(c.Parents), "parent", "parents"))
						anchor := hitTarget(label, func() { open.Set(!open.Peek()) }, func() {
							myui.Text(label).Style(s.FontSize(11), s.TextColor(colTextSecondary), s.NoWrap(true))
						}).Style(s.Padding(0, 4))
						adaptivePicker(anchor, open, label, sheetActions, p.panelTarget.lang, func(panel myui.Element) {
							locationPanel(panel, 160)
							panel.Children(func() {
								for _, id := range c.Parents {
									short := id[:min(10, len(id))]
									panelButton(short, func() {
										open.Set(false)
										p.state.addOrFocus(&panelTab{id: "revision:" + id, kind: tabRevision, revision: id, title: myui.NewSignal(short), detail: newPanelHistoryState()})
									})
								}
							})
						}, myui.Placement{Side: myui.SideBottom, Align: s.Start, Offset: 4})
					}
					if len(c.Refs) > 0 {
						history.refChip(c.Refs[0])
						if len(c.Refs) > 1 {
							myui.Text(fmt.Sprintf("+%d", len(c.Refs)-1)).Style(s.FontSize(10)).Tooltip(strings.Join(c.Refs, "\n"))
						}
					}
					myui.Box().Style(s.Grow(1))
					gitStats(added, deleted)
					p.pullChip(c)
					if history.origin != "" {
						url := history.origin + "/commit/" + c.ID
						iconBtn(icExternal, p.tr("在 GitHub 打开", "Open on GitHub"), func() {
							p.ctx.OpenURLThen(url, func(err error) {
								if err != nil {
									p.setClientErr(err)
								}
							})
						})
					}
				})
			})
		})
		p.changeList(h, det.Changes, added, deleted, func(i int) { p.gitPatch(p.state.git, det.Changes[i].Path, true, c.ID) })
	})
}

func (p *workspacePanel) changeList(h *panelHistoryState, changes []protocol.Change, added, deleted int, show func(int)) {
	count := p.tr(fmt.Sprintf("%d 个文件", len(changes)), gitPlural(len(changes), "file", "files"))
	myui.Column().Style(historyCard()...).Children(func() {
		myui.Row().Style(s.Align(s.Center), s.Height(38), s.Gap(6), s.Padding(0, 10), s.NoShrink(true)).Children(func() {
			myui.Text(count).Style(s.FontSize(12), s.FontWeight(s.Medium), s.Grow(1))
			gitStats(added, deleted)
			myui.Dynamic(func() { p.patchControls(p.state.git) })
		})
		p.patchSearch(h.fileQuery, p.tr("筛选文件", "Filter files"))
		filtered := myui.NewMemoFunc(func() []int {
			q := strings.ToLower(strings.TrimSpace(h.fileQuery.Get()))
			var out []int
			for i, ch := range changes {
				if q == "" || strings.Contains(strings.ToLower(ch.Path), q) {
					out = append(out, i)
				}
			}
			return out
		}, nil)
		myui.ScrollView().TrackScroll(h.scroll).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			myui.For(filtered.Get, func(i int) string { return changes[i].Path }, func(i int) {
				ch := changes[i]
				open := h.expanded[ch.Path]
				if open == nil {
					open = myui.NewSignal(false)
					h.expanded[ch.Path] = open
				}
				myui.Column().Style(s.Width(s.Fill)).Children(func() {
					row := menuTriggerRow().Style(s.Width(s.Fill), s.Height(30), s.Align(s.Center), s.Padding(0, 10), s.Gap(7), s.Radius(rheaRadiusControl), s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer))
					rowClickArea(row, func() { open.Set(!open.Peek()) }).Children(func() {
						myui.Row().Style(s.Align(s.Center), s.Gap(7), s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).
							Focusable().Role(myui.RoleButton).Label(ch.Path).OnClick(func() { open.Set(!open.Peek()) }).Children(func() {
							myui.Text(ch.Status).Style(s.Font("monospace"), s.FontSize(11), s.TextColor(changeStatusColor(ch.Status)), s.Width(13))
							myui.Text(ch.Path).Style(s.FontSize(12), s.MaxLines(1), s.Grow(1), s.MinWidth(0)).Tooltip(ch.Path)
							gitStats(ch.Added, ch.Deleted)
						})
						if ch.Status != "D" {
							myui.Row().Style(
								s.Height(20), s.Width(20), s.Align(s.Center), s.Justify(s.Center),
								s.Radius(rheaRadiusKeycap), s.Hover(s.Background(colBarPressed)), s.Cursor(s.CursorPointer), s.NoShrink(true),
							).Focusable().Role(myui.RoleButton).Label(p.tr("打开文件", "Open file") + " " + ch.Path).Tooltip(p.tr("打开文件", "Open file")).OnClick(func() {
								p.openWorkspaceFile(ch.Path)
							}).Children(func() {
								glyph(icFile, 13, colBarInk)
							})
						}
						foldChevronDown(open.Get, 12, colTextSecondary)
					})
					if ch.Status != "D" {
						row.PopoverMenu(func(m *myui.Menu) {
							styleActionMenu(m)
							m.Item(p.tr("打开文件", "Open file")).Icon(sidebarIcons[icFile]).OnClick(func() {
								p.openWorkspaceFile(ch.Path)
							})
						})
					}
					myui.Show(open.Get, func() {
						myui.Column().Style(s.Width(s.Fill), collapseRevealMotion()).Children(func() {
							show(i)
						})
					})
				})
			})
			myui.Show(func() bool { return len(filtered.Get()) == 0 }, func() {
				panelEmptyCenter(icSearch, p.tr("没有匹配的文件", "No matching files"))
			})
		})
	})
}
