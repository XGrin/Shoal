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
	return []s.Attr{s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.BorderWidth(1), s.BorderColor(colHairlineFirm), s.Radius(12), s.Background(colSurfaceRaised), s.Overflow(s.Clip)}
}

func (p *workspacePanel) revisionDetails(h *panelHistoryState, det *protocol.RepositoryResult) {
	c := *det.Revision
	history := p.state.history
	for _, row := range history.commits.Get() {
		if row.ID == c.ID {
			c.Pull, c.Avatar = row.Pull, row.Avatar
			break
		}
	}
	added, deleted := 0, 0
	for _, ch := range det.Changes {
		added += ch.Added
		deleted += ch.Deleted
	}
	count := p.tr(fmt.Sprintf("%d 个文件", len(det.Changes)), gitPlural(len(det.Changes), "file", "files"))
	myui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(8), s.Gap(10)).Children(func() {
		myui.ScrollView().Style(s.Width(s.Fill), s.Dynamic(func() s.Attr { return s.MaxHeight(max(160, p.panelSize.Get().Height*0.52)) })).Children(func() {
			myui.Column().Style(s.Width(s.Fill), s.Padding(4, 10), s.Gap(9)).Children(func() {
				myui.Text(c.Title).Style(s.Width(s.Fill), s.FontSize(14), s.FontWeight(s.Semibold))
				if c.Body != "" {
					myui.DynamicOn(h.full.Get, func(full bool) {
						myui.Text(c.Body).Style(s.Width(s.Fill), s.FontSize(12.5), s.TextColor(colTextSecondary), s.When(!full, s.MaxLines(8)))
						if len([]rune(c.Body)) > 96 || strings.Count(c.Body, "\n") >= 7 {
							label := p.tr("显示完整信息", "Show full message")
							if full {
								label = p.tr("收起", "Collapse")
							}
							myui.Row().Style(s.Width(s.Fill), s.Justify(s.Center)).Children(func() { panelButton(label, func() { h.full.Set(!full) }) })
						}
					})
				}
				myui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
					if bm := p.historyAvatar(history, c.Avatar); bm != nil {
						myui.Image(bm).Fit(myui.Cover).Style(s.Width(19), s.Height(19), s.Radius(10))
						myui.Text(c.Author).Style(s.FontSize(12), s.FontWeight(s.Medium))
					} else {
						githubAuthor(c.Author)
					}
					date := c.Date
					if c.Timestamp > 0 {
						date = time.Unix(c.Timestamp, 0).Format("2006-01-02 15:04")
					}
					githubMeta(date)
				})
				myui.Row().Style(s.Align(s.Center), s.Gap(5), s.Wrap(true), s.Width(s.Fill)).Children(func() {
					copied, copyID := newCopyFeedback()
					myui.Text(func() string {
						if copied.Get() {
							return p.tr("已复制", "Copied")
						}
						return c.ID[:min(7, len(c.ID))]
					}).Style(s.Font("monospace"), s.FontSize(11), s.Padding(2, 4), s.Radius(4), s.Background(colRowSelected), s.Cursor(s.CursorPointer)).Tooltip(c.ID).Focusable().Role(myui.RoleButton).Label(p.tr("复制提交 SHA", "Copy commit SHA")).OnClick(func() { copyID(c.ID) })
					if len(c.Parents) > 0 {
						open := myui.NewSignal(false)
						label := p.tr(fmt.Sprintf("%d 个父提交", len(c.Parents)), gitPlural(len(c.Parents), "parent", "parents"))
						anchor := myui.Text(label).Style(s.FontSize(11), s.TextColor(colTextSecondary), s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Label(label).OnClick(func() { open.Set(!open.Peek()) })
						myui.Popover(anchor, open, func(panel myui.Element) {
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
						renderRefChip(c.Refs[0])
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
		myui.Column().Style(historyCard()...).Children(func() {
			myui.Row().Style(s.Align(s.Center), s.Height(38), s.Gap(6), s.Padding(0, 10), s.NoShrink(true)).Children(func() {
				myui.Text(count).Style(s.FontSize(12), s.FontWeight(s.Medium), s.Grow(1))
				gitStats(added, deleted)
				myui.Dynamic(func() { p.patchControls(p.state.git) })
			})
			p.patchSearch(h.fileQuery, p.tr("筛选文件", "Filter files"))
			myui.ScrollView().TrackScroll(h.scroll).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
				myui.Dynamic(func() {
					q := strings.ToLower(strings.TrimSpace(h.fileQuery.Get()))
					shown := 0
					for _, ch := range det.Changes {
						if !strings.Contains(strings.ToLower(ch.Path), q) {
							continue
						}
						shown++
						open := h.expanded[ch.Path]
						if open == nil {
							open = myui.NewSignal(false)
							h.expanded[ch.Path] = open
						}
						myui.Row().Style(s.Width(s.Fill), s.Height(30), s.Align(s.Center), s.Padding(0, 12), s.Gap(7), s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Label(ch.Path).OnClick(func() { open.Set(!open.Peek()) }).Children(func() {
							myui.Text(ch.Status).Style(s.Font("monospace"), s.FontSize(11), s.TextColor(changeStatusColor(ch.Status)), s.Width(13))
							myui.Text(ch.Path).Style(s.FontSize(12), s.MaxLines(1), s.Grow(1), s.MinWidth(0)).Tooltip(ch.Path)
							gitStats(ch.Added, ch.Deleted)
							myui.DynamicOn(open.Get, func(on bool) {
								ic := icChevDown
								if on {
									ic = icChevUp
								}
								glyph(ic, 12, colTextSecondary)
							})
						})
						myui.Show(open.Get, func() { p.gitPatch(p.state.git, ch.Path, true, c.ID) })
					}
					if shown == 0 {
						panelEmptyCenter(icSearch, p.tr("没有匹配的文件", "No matching files"))
					}
				})
			})
		})
	})
}
