package ui

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

type githubLinkClient interface {
	ChangeGitHubLink(context.Context, client.SessionKey, protocol.LinkChange) error
}

func githubLabel(url string) string {
	kind := "Issue"
	if strings.Contains(url, "/pull/") {
		kind = "PR"
	}
	return kind + " #" + url[strings.LastIndex(url, "/")+1:]
}
func (st *panelSessionState) linkLabel(u string, lang Lang) string {
	if state := st.githubStates.Get()[u]; state != "" {
		return githubLabel(u) + " · " + githubState(state, lang)
	}
	return githubLabel(u)
}
func (st *panelSessionState) openGitHub(url string) {
	st.addOrFocus(&panelTab{id: url, kind: tabGitHub, title: myui.NewSignal(githubLabel(url)), githubURL: url, reviewDraft: myui.NewSignal("")})
}
func (p *workspacePanel) pullChip(c protocol.Revision) {
	n := pullNumber(c.Title)
	if c.Pull > 0 {
		n = fmt.Sprint(c.Pull)
	}
	if n != "" && p.state.history.origin != "" {
		url := p.state.history.origin + "/pull/" + n
		myui.Row().Style(s.FontSize(11), s.TextColor(colAccentTint), s.Background(colRowSelected), s.Radius(4), s.Padding(2, 4), s.Cursor(s.CursorPointer), s.NoShrink(true)).Focusable().Role(myui.RoleButton).Label("PR #" + n).OnClick(func() { p.state.openGitHub(url) }).Children(func() {
			glyph(icGitBranch, 11, colAccentTint)
			myui.Text(n).Style(s.FontSize(11), s.TextColor(colAccentTint))
		})
	}
}

func (p *workspacePanel) historyToolbar(h *panelHistoryState, reload func()) {
	refresh := newRefreshButton(p.tr("刷新", "Refresh"), h.busy, reload)

	myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Height(36), s.Padding(0, 10, 0, 12), s.NoShrink(true)).Children(func() {
		myui.Text(func() string {
			if h.allBranches.Get() {
				return p.tr("所有分支上最近的 200 个提交", "Latest 200 commits across all branches")
			}
			if r := h.branches.Get(); r != nil && r.Branch != "" {
				return fmt.Sprintf(p.tr("%s 上最近的 200 个提交", "Latest 200 commits on %s"), r.Branch)
			}
			return p.tr("提交历史", "Commit history")
		}).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.Grow(1), s.MaxLines(1), s.MinWidth(0))
		myui.Dynamic(func() {
			r := h.branches.Get()
			if r == nil || r.BaseBranch == "" || (r.Ahead == 0 && r.Behind == 0) {
				return
			}
			tip := p.tr(
				fmt.Sprintf("相对 %s：领先 %d，落后 %d", r.BaseBranch, r.Ahead, r.Behind),
				fmt.Sprintf("%d ahead, %d behind %s", r.Ahead, r.Behind, r.BaseBranch),
			)
			myui.Row().Style(s.Align(s.Center), s.Gap(3), s.Radius(12), s.Padding(3, 7), s.Background(colRowSelected), s.NoShrink(true)).Tooltip(tip).Children(func() {
				myui.Text(fmt.Sprintf("↑%d", r.Ahead)).Style(s.FontSize(11), s.TextColor(colAccentTint))
				myui.Text(fmt.Sprintf("↓%d", r.Behind)).Style(s.FontSize(11), s.TextColor(s.Palette.Warning))
			})
		})
		allBtn := iconButtonBase(p.tr("所有分支", "All branches"), func() {
			h.allBranches.Set(!h.allBranches.Peek())
			h.scroll.ScrollTo(0, 0)
			reload()
		})
		allBtn.Tooltip(p.tr("显示所有分支最近 200 条提交", "Show latest 200 commits across all branches")).
			Style(s.Dynamic(func() s.Attr { return selectableRow(h.allBranches.Get()) })).
			Children(func() {
				myui.Icon(icGitBranch).Style(
					s.Width(15), s.Height(15), s.NoShrink(true),
					s.TextColor(colBarInk),
					s.When(h.allBranches.Get, s.TextColor(colAccentTint)),
				)
			})
		refresh()
	})
}
func (st *panelSessionState) openLinkedItems() {
	st.addOrFocus(&panelTab{id: "linked", kind: tabLinked, title: myui.NewSignal("Linked items")})
}
func (p *workspacePanel) linkedItems() {
	input := myui.NewSignal("")
	myui.Row().Style(s.Align(s.Center), s.Padding(4, 8), s.Gap(4)).Children(func() {
		myui.TextInput(input).Placeholder(p.tr("GitHub 链接", "GitHub URL")).Label(p.tr("GitHub 链接", "GitHub URL")).Style(s.Grow(1), s.MinWidth(0), formField())
		open := func(link bool) {
			u, err := protocol.GitHubURL(input.Peek())
			if err != nil {
				p.setClientErr(err)
				return
			}
			if link {
				p.changeLink(u, false, false)
			} else {
				p.state.openGitHub(u)
			}
		}
		sizedActionBtn(p.tr("打开", "Open"), toolbarControl, false, func() { open(false) })
		if p.parent != "" {
			sizedActionBtn(p.tr("关联", "Link"), toolbarControl, true, func() { open(true) })
		}
	})
	myui.Dynamic(func() {
		ss := p.activeSess.Get()
		if ss.ID != p.parent || ss.HostID != p.host || len(ss.GitHub) == 0 {
			panelEmptyCenter(icGitHubLink, p.tr("暂无关联项", "No linked items"))
			return
		}
		myui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			myui.Column().Style(s.Padding(6), s.Width(s.Fill)).Children(func() {
				for _, u := range ss.GitHub {
					myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5), s.Padding(3, 6), s.Hover(s.Background(colRowHover)), s.Radius(6)).Children(func() {
						glyph(icGitHubLink, 13, colTextSecondary)
						myui.Text(githubShortURL(u)).Style(s.FontSize(13), s.Grow(1), s.MinWidth(0), s.MaxLines(1), s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Label(githubLabel(u)).OnClick(func() { p.state.openGitHub(u) })
						myui.Dynamic(func() { githubMeta(githubState(p.state.githubStates.Get()[u], p.panelTarget.lang)) })
						iconBtn(icGitHubUnlink, p.tr("解除关联", "Unlink")+" "+githubLabel(u), func() { p.changeLink(u, true, false) })
					})
				}
			})
		})
	})
}

func (p *workspacePanel) changeLink(url string, remove, create bool) {
	c, ok := p.client.(githubLinkClient)
	if !ok {
		p.setClientErr(fmt.Errorf("GitHub linking unavailable"))
		return
	}
	key := client.SessionKey{HostID: p.host, SessionID: p.parent}
	provider, model := client.Provider(p.provider.Peek()), p.model.Peek()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var err error
		if create {
			var ss client.Session
			if mgr, ok := p.client.(client.SessionLocationManager); ok && p.dir != p.root {
				ss, err = mgr.CreateSessionAt(ctx, p.host, p.workspace, provider, model, client.SessionLocation{WorktreePath: p.dir})
			} else {
				ss, err = p.client.CreateSession(ctx, p.host, p.workspace, provider, model)
			}
			key.SessionID = ss.ID
		}
		if err == nil {
			err = c.ChangeGitHubLink(ctx, key, protocol.LinkChange{URL: url, Remove: remove})
		}
		p.postUI(func() {
			if err != nil {
				p.setClientErr(err)
				return
			}
			if create && p.activePanelScopePeek() == p.panelTarget.scopeKey() {
				p.selectSession(key, false)
				if p.activeKey.Peek() == key {
					p.draft.Set(url)
				}
			}
		})
	}()
}

func (p *workspacePanel) githubView(tab *panelTab) {
	u := tab.githubURL
	pr := strings.Contains(u, "/pull/")
	item := myui.NewSignal[*protocol.GitHubItem](nil)
	page := myui.NewSignal("summary")
	busy := myui.NewSignal(false)
	note := tab.reviewDraft
	patch := myui.NewSignal("")
	var request func(string, string)
	request = func(action, scope string) {
		if busy.Peek() {
			return
		}
		busy.Set(true)
		req := protocol.RepositoryRequest{Action: "github." + action, WorkspaceID: p.workspace, GitHubURL: u, Scope: scope}
		if action == "comment" || action == "review" {
			req.Message = note.Peek()
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			r, err := p.client.(repositoryClient).Repository(ctx, p.host, req)
			p.postUI(func() {
				busy.Set(false)
				if err != nil {
					p.setClientErr(err)
					return
				}
				switch action {
				case "view":
					item.Set(r.GitHub)
					if r.GitHub != nil {
						if r.GitHub.TimelineError != "" {
							p.setClientErr(fmt.Errorf("%s", r.GitHub.TimelineError))
						}
						states := maps.Clone(p.state.githubStates.Peek())
						states[u] = githubStatus(r.GitHub)
						p.state.githubStates.Set(states)
					}
				case "diff":
					patch.Set(r.After)
					page.Set("code")
				default:
					if note.Peek() == req.Message {
						note.Set("")
					}
					request("view", "")
				}
			})
		}()
	}
	refresh := newRefreshButton(p.tr("刷新", "Refresh"), busy, func() { request("view", "") })
	myui.OnCleanup(p.ctx.After(0, func() { request("view", "") }))
	scroll := myui.NewScrollState()
	myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		myui.Dynamic(func() {
			v := item.Get()
			if page.Get() == "code" {
				myui.Row().Style(s.Align(s.Center), s.Padding(4, 12), s.Gap(6)).Children(func() {
					iconBtn(icArrowLeft, p.tr("返回", "Back"), func() { page.Set("summary") })
					myui.Text(githubLabel(u)).Style(s.FontSize(12))
					gitStats(v.Additions, v.Deletions)
				})
				githubPatch(patch.Get())
				return
			}
			myui.ScrollView().TrackScroll(scroll).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
				myui.Column().Style(s.Width(s.Fill), s.Padding(8, 16, 24, 16), s.Gap(10)).Children(func() {
					myui.Row().Style(s.Align(s.Center), s.Gap(4), s.Width(s.Fill), s.Wrap(true)).Children(func() {
						myui.Text(githubShortURL(u)).Style(s.MinWidth(0), s.Grow(1), s.MaxLines(1), s.FontSize(12), s.TextColor(colAccentTint), s.Cursor(s.CursorPointer)).Tooltip(u).Focusable().Role(myui.RoleButton).Label(u).OnClick(func() {
							p.ctx.OpenURLThen(u, func(err error) {
								if err != nil {
									p.setClientErr(err)
								}
							})
						})
						if v != nil {
							githubStatusIcon(u, githubStatus(v))
							myui.Text(githubState(githubStatus(v), p.panelTarget.lang)).Style(s.FontSize(12))
							glyph(icChat, 13, colTextSecondary)
							myui.Text(fmt.Sprint(len(v.Comments))).Style(s.FontSize(12))
						}
						if p.parent != "" {
							myui.Dynamic(func() {
								linked := slices.Contains(p.activeSess.Get().GitHub, u)
								label := p.tr("关联会话", "Link session")
								ic := icGitHubLink
								if linked {
									label = p.tr("解除关联", "Unlink")
									ic = icGitHubUnlink
								}
								iconBtn(ic, label, func() { p.changeLink(u, linked, false) })
							})
						}
						refresh()
						iconBtn(icPlus, p.tr("新建会话", "New session"), func() { p.changeLink(u, false, true) })
					})
					myui.Show(busy.Get, func() {
						loadingMessage(p.tr("正在加载…", "Loading…"))
					})
					if v == nil {
						return
					}
					myui.Text(v.Title).Style(s.FontSize(16), s.FontWeight(s.Semibold), s.Width(s.Fill))
					myui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
						if len(v.AuthorAvatar) > 0 {
							bm, err := myui.DecodeBitmap(v.AuthorAvatar)
							if err == nil {
								myui.Image(bm).Fit(myui.Cover).Style(s.Width(16), s.Height(16), s.Radius(8))
							}
							myui.Text(v.Author.Login).Style(s.FontSize(12), s.FontWeight(s.Medium))
						} else {
							githubAuthor(v.Author.Login)
						}
						if v.CreatedAt != "" {
							githubMeta(p.relativeGitHubTime(v.CreatedAt) + p.tr(" 打开", " opened"))
						}
						if v.ClosedAt != "" {
							githubMeta(p.relativeGitHubTime(v.ClosedAt) + p.tr(" 关闭", " closed"))
						}
						if v.MergedAt != "" {
							githubMeta(v.MergedBy.Login + " · " + p.relativeGitHubTime(v.MergedAt) + p.tr(" 合并", " merged"))
						}
					})
					if pr {
						myui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
							renderRefChip(v.HeadRefName, nil)
							glyph(icChevRight, 12, colTextTertiary)
							renderRefChip(v.BaseRefName, nil)
							gitStats(v.Additions, v.Deletions)
							panelButton(p.tr("代码", "Code"), func() { request("diff", "") })
						})
					}
					if v.Body != "" {
						githubSection(p.tr("描述", "Description"), true, func() { markdown.View(v.Body, &p.mdOpts) })
					}
					labels := []string{}
					for _, l := range v.Labels {
						labels = append(labels, l.Name)
					}
					users := []string{}
					for _, a := range v.Assignees {
						users = append(users, a.Login)
					}
					p.githubField(icTag, p.tr("标签", "Labels"), labels)
					p.githubField(icGitHubUser, p.tr("受理人", "Assignees"), users)
					if len(v.StatusCheckRollup) > 0 {
						passed := 0
						for _, c := range v.StatusCheckRollup {
							if c.Conclusion == "SUCCESS" || c.State == "SUCCESS" {
								passed++
							}
						}
						githubSection(fmt.Sprintf(p.tr("检查 %d/%d", "Checks %d/%d"), passed, len(v.StatusCheckRollup)), false, func() {
							for _, c := range v.StatusCheckRollup {
								githubMeta(strings.TrimSpace(c.Name+" "+c.Context) + " · " + githubState(cmp.Or(c.Conclusion, c.State, c.Status), p.panelTarget.lang))
							}
						})
					}
					if len(v.Related) > 0 {
						title := p.tr("已关联 PR", "Linked PRs")
						if pr {
							title = p.tr("已关联 Issue", "Linked issues")
						}
						githubSection(title, true, func() {
							for _, ref := range v.Related {
								myui.Row().Style(s.Align(s.Center), s.Width(s.Fill), s.Gap(7), s.Padding(6, 4), s.Radius(5), s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Label(ref.Title).OnClick(func() { p.state.openGitHub(ref.URL) }).Children(func() {
									glyph(icGitBranch, 14, githubColor(ref.State))
									myui.Text(ref.Title).Style(s.FontSize(13), s.Grow(1), s.MinWidth(0), s.MaxLines(1)).Tooltip(ref.Title)
									if ref.Closing && p.isWide() {
										githubMeta(p.tr("将关闭此 Issue", "Closes issue"))
									}
									githubMeta(githubShortURL(ref.URL))
								})
							}
						})
					}
					githubSection(fmt.Sprintf(p.tr("活动（%d）", "Activity (%d)"), len(v.Comments)+len(v.Reviews)), true, func() { p.githubActivity(v) })
					githubSection(p.tr("发表评论", "Write a comment"), false, func() {
						myui.TextArea(note).Lines(3, 8).Placeholder(p.tr("发表评论", "Write a comment")).Disabled(busy.Get)
						myui.Row().Style(s.Wrap(true), s.Gap(4)).Children(func() {
							sizedActionBtn(p.tr("评论", "Comment"), toolbarControl, true, func() { request("comment", "") }).Disabled(busy.Get)
							if pr && v.State == "OPEN" {
								sizedActionBtn(p.tr("批准", "Approve"), toolbarControl, false, func() { request("review", "approve") }).Disabled(busy.Get)
								sizedActionBtn(p.tr("要求更改", "Request changes"), toolbarControl, false, func() { request("review", "request-changes") }).Disabled(busy.Get)
							}
						})
					})
				})
			})
		})
	})
}

var (
	icGitHubLink   = parseIcon(`<path d="M10 13a5 5 0 0 0 7 .2l4-4a5 5 0 0 0-7-7l-2 2M14 11a5 5 0 0 0-7-.2l-4 4a5 5 0 0 0 7 7l2-2"/>`)
	icGitHubUnlink = parseIcon(`<path d="M3 3l18 18M9 15a4 4 0 0 1-6-6l2-2M15 9a4 4 0 0 1 6 6l-2 2M10 5h4M10 19h4"/>`)
	icGitHubUser   = parseIcon(`<circle cx="10" cy="7" r="4"/><path d="M2 21v-2a8 6 0 0 1 16 0v2M17 4q6 3 0 7M19 14q4 2 3 7"/>`)
)

func githubShortURL(u string) string {
	repo, _, n := strings.Cut(strings.TrimPrefix(u, "https://github.com/"), "/issues/")
	if !n {
		repo, _, _ = strings.Cut(repo, "/pull/")
	}
	return repo + " #" + u[strings.LastIndex(u, "/")+1:]
}

var issueDoneIcon = parseIcon(`<circle cx="12" cy="12" r="9"/><path d="m8 12 3 3 5-6"/>`)
var issueIcon = parseIcon(`<circle cx="12" cy="12" r="9"/><circle cx="12" cy="12" r="1"/>`)

func githubStatus(v *protocol.GitHubItem) string {
	if v.State == "CLOSED" && v.StateReason == "COMPLETED" {
		return "DONE"
	}
	return v.State
}
func githubStatusIcon(url, state string) {
	icon := issueIcon
	if strings.Contains(url, "/pull/") {
		icon = icGitBranch
	} else if state == "DONE" {
		icon = issueDoneIcon
	}
	glyph(icon, 13, githubColor(state))
}
func githubColor(state string) s.Color {
	switch state {
	case "OPEN":
		return s.Palette.Success
	case "CLOSED":
		return s.Palette.Danger
	}
	return colAccentTint
}

var githubStates = map[string][2]string{
	"OPEN": {"开放中", "Open"}, "CLOSED": {"已关闭", "Closed"}, "DONE": {"已完成", "Done"}, "MERGED": {"已合并", "Merged"},
	"SUCCESS": {"通过", "Passed"}, "FAILURE": {"失败", "Failed"}, "ERROR": {"错误", "Error"}, "PENDING": {"等待中", "Pending"},
	"QUEUED": {"排队中", "Queued"}, "IN_PROGRESS": {"进行中", "In progress"}, "COMPLETED": {"已完成", "Completed"},
	"SKIPPED": {"已跳过", "Skipped"}, "CANCELLED": {"已取消", "Cancelled"}, "TIMED_OUT": {"超时", "Timed out"}, "NEUTRAL": {"中立", "Neutral"},
	"ACTION_REQUIRED": {"需要操作", "Action required"}, "STALE": {"已过期", "Stale"}, "WAITING": {"等待中", "Waiting"}, "REQUESTED": {"已请求", "Requested"},
	"APPROVED": {"已批准", "Approved"}, "COMMENTED": {"已评论", "Commented"}, "DISMISSED": {"已撤销", "Dismissed"}, "CHANGES_REQUESTED": {"已要求更改", "Changes requested"},
}

func githubState(state string, lang Lang) string {
	if label, ok := githubStates[state]; ok {
		return label[lang]
	}
	return state
}

func (p *workspacePanel) relativeGitHubTime(raw string) string {
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return raw
	}
	return formatRelativeCommitTime(t.Unix(), raw, p.panelTarget.lang)
}
func authorBadge(size float32) s.Attr {
	return s.Of(s.Align(s.Center), s.Justify(s.Center), s.Width(size), s.Height(size), s.Radius(size/2), s.NoShrink(true), s.Background(colRowSelected))
}

func githubAuthor(name string) {
	if r := []rune(name); len(r) > 0 {
		myui.Row().Style(authorBadge(20)).Children(func() { myui.Text(strings.ToUpper(string(r[0]))).Style(s.FontSize(10)) })
	}
	myui.Text(name).Style(s.FontSize(12), s.FontWeight(s.Medium))
}
func githubMeta(text string) { myui.Text(text).Style(s.FontSize(12), s.TextColor(colTextSecondary)) }
func (p *workspacePanel) githubField(icon *myui.SVG, label string, values []string) {
	myui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center), s.Padding(3, 0)).Children(func() {
		glyph(icon, 13, colTextSecondary)
		myui.Text(label).Style(s.Width(74), s.FontSize(12), s.TextColor(colTextSecondary))
		if len(values) == 0 {
			githubMeta(p.tr("无", "None"))
		} else {
			myui.Text(strings.Join(values, ", ")).Style(s.Grow(1), s.MinWidth(0), s.FontSize(12.5))
		}
	})
}
func githubSection(label string, initial bool, body func()) {
	expanded := myui.NewSignal(initial)
	myui.Row().Style(s.Gap(5), s.Align(s.Center), s.Padding(5, 0), s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Label(label).OnClick(func() { expanded.Set(!expanded.Peek()) }).Children(func() {
		githubMeta(label)
		myui.DynamicOn(expanded.Get, func(open bool) {
			if open {
				glyph(icChevDown, 12, colTextTertiary)
			} else {
				glyph(icChevRight, 12, colTextTertiary)
			}
		})
	})
	myui.Show(expanded.Get, body)
}

func (p *workspacePanel) githubActivity(v *protocol.GitHubItem) {
	type row struct{ author, at, title, body string }
	var rows []row
	for _, a := range slices.Concat(v.Comments, v.Reviews) {
		at := a.CreatedAt
		if a.SubmittedAt != "" {
			at = a.SubmittedAt
		}
		rows = append(rows, row{a.Author.Login, at, githubState(a.State, p.panelTarget.lang), a.Body})
	}
	for _, e := range v.Events {
		var label string
		switch e.Kind {
		case "CrossReferencedEvent":
			label = fmt.Sprintf(p.tr("在 %s 中引用", "Referenced in %s"), githubShortURL(e.Source.URL))
		case "AssignedEvent":
			label = p.tr("分配给 ", "Assigned to ") + e.Assignee.Login
		case "UnassignedEvent":
			label = p.tr("取消分配 ", "Unassigned ") + e.Assignee.Login
		case "ClosedEvent":
			label = p.tr("已关闭", "Closed")
		case "ReopenedEvent":
			label = p.tr("重新打开", "Reopened")
		case "MergedEvent":
			label = p.tr("已合并", "Merged")
		default:
			continue
		}
		rows = append(rows, row{e.Actor.Login, e.CreatedAt, label, ""})
	}
	slices.SortStableFunc(rows, func(a, b row) int { return strings.Compare(a.at, b.at) })
	for _, r := range rows {
		myui.Column().Style(s.Gap(8), s.Width(s.Fill), s.When(r.body != "", s.Padding(10, 12), s.BorderWidth(1), s.BorderColor(colHairlineFirm), s.Radius(8))).Children(func() {
			myui.Row().Style(s.Align(s.Center), s.Wrap(true), s.Gap(6)).Children(func() {
				githubAuthor(r.author)
				if r.title != "" {
					githubMeta(r.title)
				}
				githubMeta("· " + p.relativeGitHubTime(r.at))
			})
			if r.body != "" {
				markdown.View(r.body, &p.mdOpts)
			}
		})
	}
}

func githubPatch(patch string) {
	lines := strings.Split(patch, "\n")
	indexes := make([]int, len(lines))
	for i := range indexes {
		indexes[i] = i
	}
	myui.List(indexes, func(i int) int { return i }, func(i int, _ myui.ListRow) {
		line := lines[i]
		col := colTextSecondary
		if strings.HasPrefix(line, "+") {
			col = s.Palette.Success
		} else if strings.HasPrefix(line, "-") {
			col = s.Palette.Danger
		}
		myui.Text(line).Style(s.Font("monospace"), s.FontSize(12), s.TextColor(col))
	}).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
}
