package ui

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

type composerToken struct {
	trigger, repo, query string
	start, end           int
}

func tokenAt(text string, caret int) composerToken {
	r := []rune(text)
	if caret < 1 || caret > len(r) {
		return composerToken{}
	}
	word := func(c rune) bool { return unicode.IsLetter(c) || unicode.IsDigit(c) || strings.ContainsRune("._:-", c) }
	isBoundary := func(c rune) bool { return unicode.IsSpace(c) || strings.ContainsRune("([{>", c) }

	// Quoted @"path with spaces..." token (used when drilling into directories
	// containing spaces or editing a quoted @ path). Only matches when no closing
	// quote or newline lies between @" and caret.
	for i := caret - 1; i >= 1 && caret-i <= 1024; i-- {
		c := r[i]
		if c == '\n' || c == '\r' {
			break
		}
		if c == '"' {
			if r[i-1] == '@' && (i-1 == 0 || isBoundary(r[i-2])) && !inCodeFence(string(r[:i-1])) {
				end := caret
				for end < len(r) && r[end] != '\n' && r[end] != '\r' {
					if r[end] == '"' {
						end++
						break
					}
					end++
				}
				// Only consume trailing text when a closing quote exists on this line;
				// otherwise stop at caret so trailing prose after an unclosed @" stays intact.
				if end > caret && r[end-1] != '"' {
					end = caret
				}
				return composerToken{trigger: "@", query: string(r[i+1 : caret]), start: i - 1, end: end}
			}
			// A non-@" quote before caret belongs to an already-closed quoted token.
			break
		}
	}

	for i := caret - 1; i >= 0 && caret-i <= 1024; i-- {
		c := r[i]
		if word(c) {
			continue
		}
		if c == '#' {
			end := caret
			for end < len(r) && word(r[end]) {
				end++
			}
			// Plain "#query" at start of text or after whitespace / opening delimiter.
			if i == 0 || isBoundary(r[i-1]) {
				if inCodeFence(string(r[:i])) {
					break
				}
				return composerToken{trigger: "#", query: string(r[i+1 : caret]), start: i, end: end}
			}
			// Cross-repo "owner/repo#query": walk back to the preceding boundary.
			prefixStart := i
			for prefixStart > 0 && !isBoundary(r[prefixStart-1]) && i-prefixStart <= 145 {
				prefixStart--
			}
			prefix := string(r[prefixStart:i])
			if owner, name, ok := protocol.ParseGitHubRepo(prefix); ok {
				if inCodeFence(string(r[:prefixStart])) {
					break
				}
				return composerToken{
					trigger: "#",
					repo:    owner + "/" + name,
					query:   string(r[i+1 : caret]),
					start:   prefixStart,
					end:     end,
				}
			}
			break
		}
		if !strings.ContainsRune("@/$", c) {
			break
		}
		if i > 0 && !isBoundary(r[i-1]) {
			if c == '/' {
				continue
			}
			break
		}
		if c == '$' && i+1 < len(r) && unicode.IsDigit(r[i+1]) {
			break
		}
		if inCodeFence(string(r[:i])) {
			break
		}
		end := caret
		for end < len(r) && (word(r[end]) || (c == '@' && r[end] == '/')) {
			end++
		}
		return composerToken{trigger: string(c), query: string(r[i+1 : caret]), start: i, end: end}
	}
	return composerToken{}
}

type completionClient interface {
	Complete(context.Context, string, protocol.CompletionParams) ([]protocol.Completion, error)
}
type sessionRenamer interface {
	RenameSession(context.Context, client.SessionKey, string) error
}
type suggestion struct {
	label, detail, insert string
	scope                 int

	// File/directory metadata for "@" completions (scope == 1).
	path      string
	name      string
	scopedDir string
	isDir     bool

	// GitHub Issue/PR metadata for "#" completions.
	ghKind   string
	ghNumber int
	ghState  string
	ghURL    string
	ghRepo   string
}

var (
	completionHintGeneric = [2]string{
		"↑↓ 移动 · ↵ 插入 · Esc 关闭",
		"↑↓ Move · ↵ Insert · Esc Close",
	}
	completionHintAt = [2]string{
		"↑↓ 移动 · Tab 切换范围 · ↵ 插入 · Esc 关闭",
		"↑↓ Move · Tab Switch scope · ↵ Insert · Esc Close",
	}
	completionHintGitHubLink = [2]string{
		"↑↓ 移动 · ↵ 插入并关联 · Esc 关闭",
		"↑↓ Move · ↵ Insert & link · Esc Close",
	}
	completionHintGitHubRefOnly = [2]string{
		"↑↓ 移动 · ↵ 仅插入引用 · Esc 关闭",
		"↑↓ Move · ↵ Insert reference · Esc Close",
	}
	completionHintEscOnly = [2]string{
		"Esc 关闭",
		"Esc Close",
	}
	completionGitHubSearching = [2]string{
		"正在查询 GitHub Issue / PR…",
		"Searching GitHub Issues & PRs…",
	}
	completionGitHubCrossRepoHint = [2]string{
		"支持 owner/repo#",
		"Supports owner/repo#",
	}
	completionGitHubCrossRepoBadge = [2]string{
		"跨仓库",
		"Cross-repo",
	}
	completionGitHubAutoLinkLabel = [2]string{
		"自动关联",
		"Auto-link",
	}
)

var localCommands = []struct {
	name        string
	description [2]string
}{
	{"model", [2]string{"选择模型与推理强度", "Choose model and reasoning"}},
	{"new", [2]string{"新建会话", "New conversation"}},
	{"resume", [2]string{"搜索会话", "Search conversations"}},
	{"settings", [2]string{"打开设置", "Open settings"}},
	{"rename", [2]string{"重命名会话", "Rename conversation"}},
	{"stop", [2]string{"停止当前任务", "Stop current turn"}},
}

func (a *App) runComposerCommand(text string) bool {
	if !strings.HasPrefix(text, "/") {
		return false
	}
	cmd, arg, _ := strings.Cut(text, " ")
	arg = strings.TrimSpace(arg)
	if cmd != "/rename" && arg != "" {
		return false
	}
	key := a.activeKey.Peek()
	mobile := a.ctx != nil && classifyWidth(a.ctx.Size().Peek().Width) == layoutMobile
	switch cmd {
	case "/model":
		a.modelSearchQuery.Set("")
		a.modelPickerTab.Set(a.provider.Peek())
		a.modelMenuOpen.Set(true)
	case "/new":
		if a.activeKey.Peek().SessionID == "" && (a.lane == nil || a.lane.splitPane != nil) {
			// The host keeps its unsent draft until cleared; /new clears all of it.
			a.compose.chats.Set(nil)
			a.compose.clearGitHubRefs()
			a.compose.clearQuotes()
			a.compose.setFiles(nil, nil)
		}
		a.draft.Set("")
		if a.lane != nil && a.lane.panel != nil {
			a.lane.panel.openDraftSideChatTab()
		} else if a.lane != nil && a.lane.splitPane != nil {
			a.createSession("", "", false)
		} else if a.lane != nil {
			a.lane.shell.createSession("", "", mobile)
		} else {
			a.createSession("", "", mobile)
		}
		return true
	case "/resume":
		a.shellApp().openSearchPalette()
	case "/settings":
		a.visitSettings(mobileSettingsIndex)
	case "/stop":
		if !myui.Untrack(a.parentRunning) {
			return false
		}
		a.cancelTurn()
	case "/rename":
		c, ok := a.client.(sessionRenamer)
		if !ok || key.SessionID == "" {
			return false
		}
		if arg == "" {
			a.draft.Set("/rename ")
			return true
		}
		a.draft.Set("")
		a.renameSession(c, key, arg)
		return true
	default:
		return false
	}
	a.draft.Set("")
	return true
}

func (a *App) suggestions(t composerToken, remote []protocol.Completion, scope int) []suggestion {
	var out []suggestion
	q := strings.ToLower(t.query)
	var counts [4]int
	add := func(v suggestion) {
		if t.trigger == "@" && scope == 0 && counts[v.scope] >= 6 {
			return
		}
		if (scope == 0 || scope == v.scope) && strings.Contains(strings.ToLower(v.label+" "+v.detail), q) {
			counts[v.scope]++
			out = append(out, v)
		}
	}
	if t.trigger == "#" {
		for _, c := range remote {
			if c.Status != "" || c.Number <= 0 || c.Detail == "" {
				continue
			}
			val := fmt.Sprintf("#%d", c.Number)
			if t.repo != "" {
				repo := c.Repo
				if repo == "" {
					repo = t.repo
				}
				val = fmt.Sprintf("%s#%d", repo, c.Number)
			}
			out = append(out, suggestion{
				label:    fmt.Sprintf("#%d %s", c.Number, c.Detail),
				detail:   c.Detail,
				insert:   val + " ",
				ghKind:   c.Kind,
				ghNumber: c.Number,
				ghState:  c.State,
				ghURL:    c.URL,
				ghRepo:   c.Repo,
			})
		}
		return out
	}
	if t.trigger == "/" {
		for _, c := range localCommands {
			if c.name == "rename" {
				if _, ok := a.client.(sessionRenamer); !ok || a.activeKey.Get().SessionID == "" {
					continue
				}
			}
			if c.name == "stop" && !a.parentRunning() {
				continue
			}
			add(suggestion{label: "/" + c.name, detail: c.description[a.lang.Get()], insert: "/" + c.name + " ", scope: 0})
		}
	}
	if t.trigger == "@" {
		if scope == 0 || scope == 1 {
			scopedDir := protocol.ResolveComposerDirScope(q, func(dirPrefix string) bool {
				for _, c := range remote {
					if c.Value != "" && strings.HasPrefix(strings.ToLower(c.Value), dirPrefix) {
						return true
					}
				}
				return false
			})
			type scoredFile struct {
				value string
				score int
			}
			var matched []scoredFile
			for _, c := range remote {
				if c.Value == "" || strings.ContainsAny(c.Value, "\r\n") {
					continue
				}
				score, ok := protocol.ScoreComposerPath(c.Value, "", q, scopedDir)
				if !ok {
					continue
				}
				matched = append(matched, scoredFile{value: c.Value, score: score})
			}
			slices.SortFunc(matched, func(x, y scoredFile) int {
				if x.score != y.score {
					if x.score > y.score {
						return -1
					}
					return 1
				}
				if len(x.value) != len(y.value) {
					if len(x.value) < len(y.value) {
						return -1
					}
					return 1
				}
				return strings.Compare(x.value, y.value)
			})
			for _, m := range matched {
				if scope == 0 && counts[1] >= 6 {
					break
				}
				parent, name, isDir := protocol.SplitComposerPath(m.value)
				v := m.value
				insert := "@" + v + " "
				switch {
				case isDir && !strings.ContainsAny(v, "\"\\"):
					// Selecting a directory inserts its prefix without a trailing space so
					// the menu immediately narrows to children inside that directory.
					// Directories with spaces stay inside an open @"..." token for drilldown.
					if strings.ContainsAny(v, " \t") {
						insert = `@"` + v
					} else {
						insert = "@" + v
					}
				case strings.ContainsAny(v, " \t\"\\"):
					insert = "@" + fmt.Sprintf("%q", v) + " "
				}
				counts[1]++
				out = append(out, suggestion{
					label:     "@" + m.value,
					detail:    parent,
					insert:    insert,
					scope:     1,
					path:      m.value,
					name:      name,
					scopedDir: scopedDir,
					isDir:     isDir,
				})
			}
		}
	} else {
		for _, c := range remote {
			if t.trigger == "$" && !c.Skill || c.Value == "" || strings.ContainsAny(c.Value, "\r\n") {
				continue
			}
			prefix := "/"
			if c.Skill {
				prefix = client.Provider(a.provider.Get()).SkillPrefix()
			}
			add(suggestion{label: prefix + c.Value, detail: c.Detail, insert: prefix + c.Value + " ", scope: 0})
		}
	}
	if t.trigger == "@" {
		key := a.activeKey.Get()
		for _, sess := range a.sessionsByH.Get()[a.chatTargetHost().ID] {
			if sess.Key() == key || sess.ParentSessionID != "" {
				continue
			}
			project := a.workspaceFor(sess.HostID, sess.WorkspaceID).Name
			if project == "" {
				project = a.str().NoProject
			}
			if elapsed := formatSessionElapsed(sess, time.Now(), a.lang.Get()); elapsed != "" {
				project += " · " + elapsed
			}
			add(suggestion{label: "@" + displaySessionTitle(a.str(), sess.Title), detail: project, insert: sess.ID, scope: 2})
		}
		for _, f := range a.compose.files.Get() {
			add(suggestion{label: "@" + f.Name, detail: [2]string{"附件", "Attachment"}[a.lang.Get()], insert: "@" + f.Name + " ", scope: 3})
		}
	}
	return out
}

func githubCompletionStatusItem(items []protocol.Completion) (protocol.Completion, bool) {
	if len(items) == 1 && items[0].Status != "" {
		return items[0], true
	}
	return protocol.Completion{}, false
}

func githubCompletionStatusCopy(status, detail string, lang Lang) (title, subtitle string, isWarn bool) {
	switch status {
	case protocol.CompletionStatusGHMissing:
		return [2]string{
				"Engine 主机未安装 GitHub CLI (gh)",
				"GitHub CLI (gh) is not installed on the Engine host",
			}[lang], [2]string{
				"请在目标主机安装并登录 gh CLI 后重试，或直接粘贴完整 GitHub 链接。",
				"Install and sign in with gh CLI on the target host, or paste a full GitHub URL.",
			}[lang], true
	case protocol.CompletionStatusGHUnauthenticated:
		return [2]string{
				"Engine 主机尚未登录 GitHub CLI (gh)",
				"GitHub CLI (gh) is not signed in on the Engine host",
			}[lang], [2]string{
				"请在目标主机运行 gh auth login 后重试，或直接粘贴完整 GitHub 链接。",
				"Run gh auth login on the target host and try again, or paste a full GitHub URL.",
			}[lang], true
	case protocol.CompletionStatusNoRemote:
		return [2]string{
				"当前工作区未检测到 GitHub 远端",
				"No GitHub remote detected in this workspace",
			}[lang], [2]string{
				"可输入 owner/repo# 搜索其他公开仓库的 Issue 或 PR。",
				"Type owner/repo# to search Issues or PRs in another repository.",
			}[lang], false
	case protocol.CompletionStatusInvalidRepo:
		return [2]string{
				"仓库格式无效",
				"Invalid repository format",
			}[lang], [2]string{
				"请使用 owner/repo# 格式，例如 egoist/mygo#32。",
				"Use owner/repo# format, such as egoist/mygo#32.",
			}[lang], true
	case protocol.CompletionStatusTimeout:
		return [2]string{
				"GitHub 查询超时",
				"GitHub search timed out",
			}[lang], [2]string{
				"请稍后重试，或输入更具体的关键词 / 编号。",
				"Try again shortly, or narrow down with a keyword or number.",
			}[lang], true
	case protocol.CompletionStatusEmpty:
		return [2]string{
				"没有匹配的 Issue 或 PR",
				"No matching Issues or PRs",
			}[lang], [2]string{
				"可更换关键词，或输入 owner/repo# 搜索其他仓库。",
				"Try another keyword, or type owner/repo# for another repository.",
			}[lang], false
	default:
		sub := strings.TrimSpace(detail)
		if sub == "" {
			sub = [2]string{
				"请检查网络连接与仓库访问权限后重试。",
				"Check network connectivity and repository permissions, then try again.",
			}[lang]
		}
		return [2]string{
			"无法查询 GitHub Issue / PR",
			"Unable to search GitHub Issues & PRs",
		}[lang], sub, true
	}
}

// compactAutoLinkSwitch renders a quiet, refined inline SwitchBase that keeps
// keyboard focus on the composer TextArea while syncing directly with
// AppPrefs.AutoLinkGitHubCompletion.
func compactAutoLinkSwitch(sig *myui.Signal[bool], lang Lang, mobile bool) {
	trackW, trackH := float32(24), float32(14)
	minH := float32(22)
	padH := float32(6)
	if mobile {
		trackW, trackH = 32, 18
		minH = mobileTouchTarget
		padH = 8
	}
	label := completionGitHubAutoLinkLabel[lang]
	sw := myui.SwitchBase(sig).KeepFocus().Label(label).FocusRing(false).Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
		s.MinWidth(minH), s.MinHeight(minH), s.Padding(0, padH), s.Radius(rheaRadiusKeycap),
		s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
		s.Cursor(s.CursorPointer), s.NoShrink(true),
	)
	sw.Children(func() {
		myui.Text(label).KeepFocus().Style(
			s.FontSize(11), s.TextColor(colTextTertiary), s.NoWrap(true),
			s.When(sig.Get, s.TextColor(colTextSecondary)),
		)
		track := myui.Box().KeepFocus().Style(s.Width(trackW), s.Height(trackH), s.NoShrink(true))
		track.Draw(func(p *myui.Painter, r myui.Rect) {
			on := sig.Peek()
			bg := s.LightDark(s.Hex("#d4d4d8"), s.Hex("#323238"))
			thumb := s.LightDark(s.RGB(255, 255, 255), s.Hex("#a1a1aa"))
			if on {
				bg = s.LightDark(s.Hex("#3f3f46"), s.Hex("#52525b"))
				thumb = s.RGB(255, 255, 255)
			}
			p.Fill(r, bg, r.H/2)
			const inset = 2
			d := r.H - 2*inset
			x := r.X + inset
			if on {
				x = r.X + r.W - inset - d
			}
			knob := myui.Rect{X: x, Y: r.Y + inset, W: d, H: d}
			p.Shadow(knob, d/2, 0, 1, 2, 0, s.RGBA(0, 0, 0, 0.22))
			p.Fill(knob, thumb, d/2)
		})
		myui.Effect(func() {
			sig.Get()
			track.Repaint()
		})
	})
}

func (a *App) completionMenu(area *myui.TextAreaElement, anchor myui.Element, centered bool) func(myui.TextKey) bool {
	ctx := myui.Current()
	shell := a.shellApp()
	autoLinkSig := shell.autoLinkGitHubSig
	myui.Watch(autoLinkSig.Get, func(on, _ bool) {
		shell.setAutoLinkGitHub(on)
	})

	type ghDisplayState struct {
		hostID    string
		scope     ghWorkspaceScope
		repoLower string // empty for implicit repo
		items     []protocol.Completion
	}
	ghDisplayMatches := func(st ghDisplayState, hostID string, scope ghWorkspaceScope, explicitRepo string) bool {
		if st.hostID == "" || st.hostID != hostID {
			return false
		}
		if explicitRepo != "" {
			return st.repoLower == strings.ToLower(explicitRepo)
		}
		return st.repoLower == "" && st.scope == scope
	}

	token := myui.NewSignal(composerToken{})
	scope := myui.NewSignal(0)
	active := myui.NewSignal(0)
	files := myui.NewSignalFunc[[]protocol.Completion](nil, nil)
	commands := myui.NewSignalFunc[[]protocol.Completion](nil, nil)
	ghDisplay := myui.NewSignalFunc(ghDisplayState{}, nil)
	ghLoading := myui.NewSignal(false)
	ghLastRepo := myui.NewSignal("")

	current := func() composerToken {
		start, end := area.TextSelection()
		if start != end || area.Composing() {
			return composerToken{}
		}
		return tokenAt(a.draft.Peek(), end)
	}
	refresh := func() {
		if area.Valid() {
			token.Set(current())
		}
	}
	myui.Watch(a.draft.Get, func(_, _ string) { refresh() })
	area.OnClick(refresh)

	type request struct {
		host   string
		params protocol.CompletionParams
	}
	hostSupportsGitHubComplete := func() bool {
		host := a.chatTargetHost()
		return host.ConnState == client.ConnConnected && slices.Contains(host.Features, protocol.FeatureComposerGitHubComplete)
	}
	target := myui.NewMemo(func() request {
		host := a.chatTargetHost()
		if host.ConnState != client.ConnConnected {
			return request{}
		}
		params := protocol.CompletionParams{SessionID: a.activeKey.Get().SessionID, WorkspaceID: a.currentWorkspace().ID, Provider: protocol.Provider(a.provider.Get()), Trigger: "/"}
		if params.SessionID == "" {
			params.WorktreePath = a.draftLocation.Get().WorktreePath
		}
		return request{host.ID, params}
	})
	ghRawItems := func() []protocol.Completion {
		t := token.Get()
		r := target.Get()
		st := ghDisplay.Get()
		if !ghDisplayMatches(st, r.host, makeGHWorkspaceScope(r.host, r.params), t.repo) {
			return nil
		}
		return st.items
	}
	choices := func() []suggestion {
		t := token.Get()
		switch t.trigger {
		case "@":
			return a.suggestions(t, files.Get(), scope.Get())
		case "#":
			return a.suggestions(t, ghRawItems(), 0)
		default:
			return a.suggestions(t, commands.Get(), 0)
		}
	}
	clampActive := func() {
		n := len(myui.Untrack(choices))
		if n == 0 {
			active.Set(0)
		} else if cur := active.Peek(); cur >= n {
			active.Set(n - 1)
		}
	}
	preserveOrClampActive := func(prevItems, nextItems []protocol.Completion) {
		curIdx := active.Peek()
		if curIdx > 0 && curIdx < len(prevItems) {
			prevKey := ghItemKey(prevItems[curIdx])
			if prevKey != "" {
				for i, it := range nextItems {
					if ghItemKey(it) == prevKey {
						active.Set(i)
						return
					}
				}
			}
		}
		clampActive()
	}
	// A watch owns its timer and response. Never cancel an in-flight write on the shared WebSocket.
	load := func(r request, dst *myui.Signal[[]protocol.Completion], delay time.Duration, clear, silent bool, onLoaded func([]protocol.Completion)) {
		if clear && len(dst.Peek()) > 0 {
			dst.Set(nil)
		}
		c, ok := a.client.(completionClient)
		if !ok || r.host == "" {
			return
		}
		mounted := true
		run := func() {
			go func() {
				call, cancel := context.WithTimeout(context.Background(), 8*time.Second)
				defer cancel()
				items, err := c.Complete(call, r.host, r.params)
				ctx.Post(func() {
					if !mounted || !area.Valid() {
						return
					}
					if err != nil {
						if errors.Is(err, client.ErrRequestSuperseded) {
							return
						}
						if !silent {
							a.setClientErr(err)
						}
						return
					}
					if onLoaded != nil {
						onLoaded(items)
					}
					dst.Set(items)
					clampActive()
				})
			}()
		}
		if delay > 0 {
			myui.OnCleanup(ctx.After(delay, run))
		} else {
			run()
		}
		myui.OnCleanup(func() { mounted = false })
	}
	// Fetch the full command catalog silently as soon as the composer has a target or session state shifts.
	// Slash and dollar searches then filter the same local snapshot without spamming toasts on startup.
	type catalogKey struct {
		request
		turn  string
		state client.SessionState
	}
	myui.Watch(func() catalogKey {
		s := a.activeSess.Get()
		return catalogKey{target.Get(), s.ActiveTurnID, s.State}
	}, func(k, prev catalogKey) {
		load(k.request, commands, 0, k.request != prev.request, true, nil)
	})
	myui.Watch(token.Get, func(t, prev composerToken) {
		if t.trigger != prev.trigger || t.start != prev.start {
			scope.Set(0)
		}
		active.Set(0)
	})

	const maxFileCompletionResults = 100
	type fileCompletionState struct {
		valid     bool
		target    request
		query     string
		truncated bool
	}
	var fileState fileCompletionState
	fileTargetOf := func(r request) request {
		r.params.Query = ""
		return r
	}
	myui.Watch(func() request {
		t := token.Get()
		if t.trigger != "@" || !area.Focused() || scope.Get() > 1 {
			return request{}
		}
		r := target.Get()
		r.params.Trigger = "@"
		r.params.Query = t.query
		return r
	}, func(r, _ request) {
		if r.host == "" {
			fileState = fileCompletionState{}
			if len(files.Peek()) > 0 {
				files.Set(nil)
			}
			return
		}
		tKey := fileTargetOf(r)
		qLower := strings.ToLower(r.params.Query)
		// Fuzzy narrowing stays local with 0 extra RPCs whenever the prior result
		// set was complete (<100), the previous query is a subsequence of the new one,
		// and no brand-new leading directory prefix was prepended before prevQuery.
		if fileState.valid && fileState.target == tKey && !fileState.truncated && canRefineAtLocally(fileState.query, qLower) {
			return
		}
		targetChanged := !fileState.valid || fileState.target != tKey
		if targetChanged {
			fileState = fileCompletionState{}
		}
		load(r, files, 140*time.Millisecond, targetChanged, false, func(items []protocol.Completion) {
			fileState = fileCompletionState{
				valid:     true,
				target:    tKey,
				query:     qLower,
				truncated: len(items) >= maxFileCompletionResults,
			}
		})
	})

	// GitHub "#" completion watch: cache-first with local filtering, debounced
	// background refresh / remote fallback, feature-gated, honest degraded states.
	const ghDebounceDelay = 250 * time.Millisecond
	var (
		ghReqGen         uint64
		lastGHBaseTarget request
		ghTimerCancel    func()
	)
	cancelGHTimer := func() {
		if ghTimerCancel != nil {
			ghTimerCancel()
			ghTimerCancel = nil
		}
	}
	menuAlive := true
	myui.OnCleanup(func() {
		menuAlive = false
		ghReqGen++
		cancelGHTimer()
	})
	myui.Watch(func() request {
		t := token.Get()
		if t.trigger != "#" || !area.Focused() || !hostSupportsGitHubComplete() {
			return request{}
		}
		r := target.Get()
		if r.host == "" {
			return request{}
		}
		r.params.Trigger = "#"
		r.params.Query = t.query
		r.params.Repo = t.repo
		return r
	}, func(r, _ request) {
		cancelGHTimer()
		ghReqGen++
		myGen := ghReqGen
		if r.host == "" {
			ghLoading.Set(false)
			if len(ghDisplay.Peek().items) > 0 {
				ghDisplay.Set(ghDisplayState{})
			}
			return
		}
		baseTarget := r
		baseTarget.params.Query = ""
		baseTarget.params.Repo = ""
		if baseTarget != lastGHBaseTarget {
			lastGHBaseTarget = baseTarget
			ghLastRepo.Set("")
			a.compose.ghLastRepo = ""
		}
		scopeKey := makeGHWorkspaceScope(r.host, r.params)
		repoLower := strings.ToLower(r.params.Repo)
		cache := a.githubCompletionCache()
		hit := cache.lookup(r.host, scopeKey, r.params.Repo, r.params.Query, a.now())
		if r.params.Repo == "" && hit.displayRepo != "" {
			ghLastRepo.Set(hit.displayRepo)
			a.compose.ghLastRepo = hit.displayRepo
		}
		ghDisplay.Set(ghDisplayState{
			hostID:    r.host,
			scope:     scopeKey,
			repoLower: repoLower,
			items:     hit.items,
		})
		clampActive()
		if !hit.needsRemote {
			ghLoading.Set(false)
			return
		}
		c, ok := a.client.(completionClient)
		if !ok {
			ghLoading.Set(false)
			return
		}
		ghLoading.Set(true)
		capturedHostGen := cache.hostGeneration(r.host)
		ghTimerCancel = ctx.After(ghDebounceDelay, func() {
			ghTimerCancel = nil
			if !menuAlive || myGen != ghReqGen || !area.Valid() {
				return
			}
			go func() {
				call, cancel := context.WithTimeout(context.Background(), 8*time.Second)
				defer cancel()
				items, err := c.Complete(call, r.host, r.params)
				ctx.Post(func() {
					if cache.hostGeneration(r.host) != capturedHostGen {
						return
					}
					if err != nil {
						if errors.Is(err, client.ErrRequestSuperseded) {
							if menuAlive && myGen == ghReqGen && area.Valid() {
								ghLoading.Set(false)
							}
							return
						}
						if !menuAlive || myGen != ghReqGen || !area.Valid() {
							return
						}
						ghLoading.Set(false)
						cur := ghDisplay.Peek()
						if ghDisplayMatches(cur, r.host, scopeKey, r.params.Repo) && hasValidGHCompletions(cur.items) {
							return
						}
						status := protocol.CompletionStatusError
						detail := err.Error()
						if errors.Is(err, context.DeadlineExceeded) {
							status = protocol.CompletionStatusTimeout
							detail = ""
						}
						ghDisplay.Set(ghDisplayState{
							hostID:    r.host,
							scope:     scopeKey,
							repoLower: repoLower,
							items: []protocol.Completion{{
								Status: status,
								Repo:   r.params.Repo,
								Detail: detail,
							}},
						})
						clampActive()
						return
					}

					// Always update this request's own host/repo/query cache bucket so
					// background fetches warm future queries without leaking across targets.
					displayItems, resolvedRepo := cache.record(r.host, scopeKey, r.params.Repo, r.params.Query, items, a.now())
					if !menuAlive || myGen != ghReqGen || !area.Valid() {
						return
					}
					ghLoading.Set(false)
					if r.params.Repo == "" && resolvedRepo != "" {
						ghLastRepo.Set(resolvedRepo)
						a.compose.ghLastRepo = resolvedRepo
					}
					cur := ghDisplay.Peek()
					if st, isStatus := githubCompletionStatusItem(displayItems); isStatus &&
						(st.Status == protocol.CompletionStatusTimeout || st.Status == protocol.CompletionStatusError) &&
						ghDisplayMatches(cur, r.host, scopeKey, r.params.Repo) &&
						hasValidGHCompletions(cur.items) {
						return
					}
					prevItems := cur.items
					ghDisplay.Set(ghDisplayState{
						hostID:    r.host,
						scope:     scopeKey,
						repoLower: repoLower,
						items:     displayItems,
					})
					preserveOrClampActive(prevItems, displayItems)
				})
			}()
		})
	})

	choose := func(t composerToken, v suggestion) {
		if t != current() {
			return
		}
		area.Focus()
		if t.trigger == "@" && v.isDir && !strings.HasSuffix(v.insert, " ") {
			// Insert directory prefix and immediately keep completion open for its children.
			area.ReplaceText(t.start, t.end, v.insert)
			refresh()
			return
		}
		token.Set(composerToken{})
		if v.scope == 2 {
			a.insertChat(area, client.SessionKey{HostID: a.chatTargetHostPeek().ID, SessionID: v.insert}, t.start, t.end)
			return
		}
		prevDraft := a.draft.Peek()
		insertRunes := utf8.RuneCountInString(v.insert)
		a.compose.suppressGitHubSync = true
		area.ReplaceText(t.start, t.end, v.insert)
		a.compose.suppressGitHubSync = false
		nextDraft := a.draft.Peek()
		a.compose.applyGitHubRefsSplice(prevDraft, nextDraft, t.start, t.end, t.start+insertRunes)
		if t.trigger == "#" && v.ghURL != "" {
			refToken := strings.TrimSpace(v.insert)
			repo := v.ghRepo
			if repo == "" {
				repo = t.repo
			}
			a.compose.addGitHubRefAt(nextDraft, t.start, t.start+utf8.RuneCountInString(refToken), refToken, repo, v.detail, v.ghURL)
			hostID := a.chatTargetHostPeek().ID
			a.seedGitHubPreview(hostID, v.ghURL, repo, v.detail, v.ghState)
			if autoLinkSig.Peek() {
				key := a.activeKey.Peek()
				if key.SessionID != "" {
					if st := a.shellApp().panelSessionFor((panelTarget{host: key.HostID, parent: key.SessionID}).scopeKey()); st != nil {
						if v.detail != "" && st.githubTitles.Peek()[v.ghURL] == "" {
							titles := maps.Clone(st.githubTitles.Peek())
							titles[v.ghURL] = v.detail
							st.githubTitles.Set(titles)
						}
						if v.ghState != "" && st.githubStates.Peek()[v.ghURL] == "" {
							states := maps.Clone(st.githubStates.Peek())
							states[v.ghURL] = v.ghState
							st.githubStates.Set(states)
						}
					}
					if !slices.Contains(a.activeSess.Peek().GitHub, v.ghURL) {
						a.applyGitHubAutoLinksAsync(key, []string{v.ghURL})
					}
				} else {
					if a.historyDraft == nil {
						a.historyDraft = &homeDraft{}
					}
					if !slices.ContainsFunc(a.historyDraft.githubLinks, func(l draftGitHubLink) bool { return l.url == v.ghURL }) {
						a.historyDraft.githubLinks = append(a.historyDraft.githubLinks, draftGitHubLink{token: refToken, url: v.ghURL})
					}
				}
			}
		}
		if t.trigger == "/" && strings.TrimSpace(a.draft.Peek()) == v.label && v.label != "/rename" {
			a.runComposerCommand(v.label)
		}
	}

	// Keep the AttachTo overlay mounted stably while open; only re-render panel contents dynamically.
	myui.Show(func() bool {
		t := token.Get()
		if t.trigger == "" || !area.Focused() || anchor.Size().Get().Width <= 0 {
			return false
		}
		if t.trigger == "#" && !hostSupportsGitHubComplete() {
			return false
		}
		return true
	}, func() {
		announcer := newStatusAnnouncer(180 * time.Millisecond)
		type completionStatusKey struct {
			trigger string
			loading bool
			status  string
			count   int
			lang    Lang
		}
		myui.Watch(func() completionStatusKey {
			t := token.Get()
			if t.trigger == "" {
				return completionStatusKey{}
			}
			if t.trigger == "#" {
				raw := ghRawItems()
				count := len(a.suggestions(t, raw, 0))
				loading := ghLoading.Get() && count == 0
				status := ""
				if !loading {
					if st, ok := githubCompletionStatusItem(raw); ok {
						status = st.Status
					}
				}
				return completionStatusKey{trigger: t.trigger, loading: loading, status: status, count: count, lang: a.lang.Get()}
			}
			return completionStatusKey{trigger: t.trigger, count: len(choices()), lang: a.lang.Get()}
		}, func(cur, _ completionStatusKey) {
			if cur.trigger == "" {
				announcer.Cancel()
				return
			}
			if cur.loading {
				announcer.SayIfChanged(completionGitHubSearching[cur.lang])
				return
			}
			if cur.status != "" {
				title, _, _ := githubCompletionStatusCopy(cur.status, "", cur.lang)
				announcer.SayIfChanged(title)
				return
			}
			if cur.count == 0 {
				announcer.SayIfChanged([2]string{"没有匹配的选项", "No matches"}[cur.lang])
				return
			}
			announcer.SayIfChanged(fmt.Sprintf([2]string{"%d 个匹配项", "%d matches"}[cur.lang], cur.count))
		})
		myui.AttachTo(anchor, myui.Placement{Side: myui.SideTop, Align: s.Start, Offset: 8, EdgeMargin: 8}, func(panel myui.Element) {
			panel.Style(
				s.Width(func() float32 { return min(float32(520), anchor.Size().Get().Width) }),
				pickerSurface(),
				s.Padding(0), s.Gap(0), s.Overflow(s.Clip),
				popoverMotionFor(myui.SideTop),
			)
			panel.KeepFocus().OnScroll(func(e myui.ScrollEvent) bool {
				items := myui.Untrack(choices)
				if len(items) == 0 || e.DY == 0 {
					return true
				}
				step := 1
				if e.DY < 0 {
					step = -1
				}
				active.Set(min(len(items)-1, max(0, active.Peek()+step)))
				return true
			})
			myui.Dynamic(func() {
				t := token.Get()
				if t.trigger == "" {
					return
				}
				lang := a.lang.Get()
				width := min(float32(520), anchor.Size().Get().Width)
				if width <= 0 {
					return
				}
				in := ctx.SafeArea().Get()
				winSize := ctx.Size().Get()
				mobile := classifyWidth(winSize.Width) == layoutMobile
				showHint := !mobile
				available := winSize.Height - in.Top - in.Bottom - anchor.Size().Get().Height - 32
				if centered || a.activeKey.Get().SessionID == "" {
					available /= 2
				}

				if t.trigger == "#" {
					raw := ghRawItems()
					renderGitHubCompletionPanel(t, raw, a.suggestions(t, raw, 0), ghLoading.Get(), ghLastRepo.Get(), active.Get(), width, available, lang, mobile, showHint, autoLinkSig, choose)
					return
				}

				items := choices()
				section := scope.Get()
				index := min(active.Get(), max(0, len(items)-1))
				if t.trigger == "@" {
					available -= 38
				}
				if showHint {
					available -= 32
				}
				rowHeight := pickerDimension(34, 44)
				visible := min(7, max(1, int(available/(rowHeight+2))))

				if t.trigger == "@" {
					myui.Row().KeepFocus().Style(
						s.Width(s.Fill), s.Align(s.Center), s.Gap(4),
						s.Padding(6, 10),
						s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
					).Children(func() {
						for i, label := range [2][]string{{"全部", "文件", "会话", "附件"}, {"All", "Files", "Chats", "Attachments"}}[lang] {
							activeTab := section == i
							tabStyle := s.Of(
								s.Padding(3, 9), s.FontSize(11.5), s.Radius(rheaRadiusKeycap),
								s.TextColor(colTextSecondary),
								s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
								s.Cursor(s.CursorPointer),
							)
							if activeTab {
								tabStyle = s.Of(
									s.Padding(3, 9), s.FontSize(11.5), s.FontWeight(s.Medium), s.Radius(rheaRadiusKeycap),
									s.TextColor(s.Palette.Text), s.Background(colTabActive),
									s.BorderWidth(1), s.BorderColor(colHairline), s.Shadow(colTabShadow),
									s.Cursor(s.CursorPointer),
								)
							}
							myui.Text(label).KeepFocus().Style(tabStyle).OnClick(func() { area.Focus(); scope.Set(i); active.Set(0) })
						}
					})
				}
				myui.Column().KeepFocus().Style(s.Width(s.Fill), s.Padding(5), s.Gap(2)).Children(func() {
					if len(items) == 0 {
						liveStatus(myui.Text([2]string{"没有匹配的选项", "No matches"}[lang])).Style(s.Padding(10, 8), s.FontSize(12), s.TextColor(colTextSecondary))
					} else {
						first := min(max(0, index-visible+1), max(0, len(items)-visible))
						for i := first; i < min(first+visible, len(items)); i++ {
							v := items[i]
							if t.trigger == "@" && v.scope == 1 {
								renderAtFileRow(t, v, i == index, rowHeight, width, choose)
								continue
							}
							myui.Row().Style(s.Width(s.Fill), s.Height(rowHeight), s.Padding(0, 10), s.Gap(9), s.Align(s.Center), s.Radius(rheaRadiusControl), selectableRow(i == index), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer)).KeepFocus().Role(myui.RoleButton).Label(v.label).OnClick(func() { choose(t, v) }).Children(func() {
								label := v.label
								if v.scope == 2 {
									glyph(icChat, 14, colTextTertiary)
									label = strings.TrimPrefix(label, "@")
								} else if v.scope == 3 {
									glyph(icFile, 14, colTextTertiary)
									label = strings.TrimPrefix(label, "@")
								}
								myui.Spans(completionSpans(label, t.query)).Style(s.MaxLines(1), s.MaxWidth(width-46), s.NoShrink(true), s.FontSize(13))
								if v.detail != "" && myui.Current().ShapeText(v.label, s.FontSize(13), 0).Width < width-92 {
									myui.Text(v.detail).Style(s.MaxLines(1), s.Width(0), s.Grow(1), s.MinWidth(0), s.FontSize(12), s.TextColor(colTextTertiary))
								}
							})
						}
					}
				})
				if showHint {
					hint := completionHintGeneric[lang]
					if t.trigger == "@" {
						hint = completionHintAt[lang]
					}
					myui.Row().KeepFocus().Style(
						s.Width(s.Fill),
						s.Padding(7, 12),
						s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
					).Children(func() {
						myui.Text(hint).KeepFocus().Style(
							s.Width(s.Fill), s.FontSize(11), s.TextColor(colTextTertiary),
						)
					})
				}
			})
		})
	})
	return func(k myui.TextKey) bool {
		if area.Composing() {
			return false
		}
		if k.Mods == myui.Cmd {
			mark := map[myui.Key]string{myui.KeyB: "**", myui.KeyI: "*"}[k.Key]
			if mark != "" {
				l, r := area.TextSelection()
				part := string([]rune(k.Text())[l:r])
				area.ReplaceText(l, r, mark+part+mark)
				area.SetTextSelection(l+len(mark), r+len(mark))
				return true
			}
		}
		if k.Key == myui.KeyLeft || k.Key == myui.KeyRight || k.Key == myui.KeyHome || k.Key == myui.KeyEnd {
			ctx.After(0, refresh)
			return false
		}
		isVerticalMove := k.Key == myui.KeyUp || k.Key == myui.KeyDown || k.Key == myui.KeyPageUp || k.Key == myui.KeyPageDown
		t := token.Peek()
		if t.trigger == "" || t != current() {
			if isVerticalMove {
				ctx.After(0, refresh)
			}
			return false
		}
		if t.trigger == "#" && !myui.Untrack(hostSupportsGitHubComplete) {
			return false
		}
		if k.Key == myui.KeyEscape {
			token.Set(composerToken{})
			return true
		}
		if k.Key == myui.KeyTab && t.trigger == "@" {
			step := 1
			if k.Mods == myui.Shift {
				step = 3
			}
			scope.Set((scope.Peek() + step) % 4)
			active.Set(0)
			return true
		}
		items := myui.Untrack(choices)
		if len(items) == 0 {
			if isVerticalMove {
				ctx.After(0, refresh)
			}
			return false
		}
		curIdx := min(active.Peek(), len(items)-1)
		switch k.Key {
		case myui.KeyDown, myui.KeyUp:
			step := 1
			if k.Key == myui.KeyUp {
				step = -1
			}
			active.Set((curIdx + step + len(items)) % len(items))
			return true
		case myui.KeyPageUp, myui.KeyPageDown:
			ctx.After(0, refresh)
			return false
		case myui.KeyEnter, myui.KeyTab:
			if k.Mods != 0 {
				return false
			}
			choose(t, items[curIdx])
			return true
		}
		return false
	}
}

func renderAtFileRow(t composerToken, v suggestion, selected bool, rowHeight, width float32, choose func(composerToken, suggestion)) {
	icon := icFile
	if v.isDir {
		icon = icFolder
	}
	iconColor := colTextTertiary
	if selected {
		iconColor = colTextSecondary
	}
	nameMaxW := width - 60
	if v.detail != "" {
		nameMaxW = max(float32(110), width*0.58)
	}
	myui.Row().Style(
		s.Width(s.Fill), s.Height(rowHeight), s.Padding(0, 10), s.Gap(9), s.Align(s.Center),
		s.Radius(rheaRadiusControl), selectableRow(selected), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer),
	).KeepFocus().Role(myui.RoleButton).Label(v.label).OnClick(func() { choose(t, v) }).Children(func() {
		glyph(icon, 14, iconColor)
		myui.Spans(completionPathNameSpans(v.path, v.name, t.query, v.scopedDir)).Style(
			s.MaxLines(1), s.MaxWidth(nameMaxW), s.NoShrink(true), s.FontSize(13),
		)
		if v.detail != "" {
			dirText := truncateDirLeft(v.detail, 40)
			myui.Row().Style(s.Grow(1), s.MinWidth(0), s.Justify(s.End), s.Align(s.Center), s.Gap(4)).Children(func() {
				myui.Text(dirText).Style(s.MaxLines(1), s.FontSize(12), s.TextColor(colTextTertiary))
				if v.isDir {
					glyph(icChevRight, 12, colTextTertiary)
				}
			})
		} else if v.isDir {
			myui.Row().Style(s.Grow(1), s.MinWidth(0), s.Justify(s.End), s.Align(s.Center)).Children(func() {
				glyph(icChevRight, 12, colTextTertiary)
			})
		}
	})
}

func renderGitHubCompletionPanel(
	t composerToken,
	raw []protocol.Completion,
	items []suggestion,
	loading bool,
	lastRepo string,
	activeIdx int,
	width, available float32,
	lang Lang,
	mobile, showHint bool,
	autoLinkSig *myui.Signal[bool],
	choose func(composerToken, suggestion),
) {
	statusItem, hasStatus := githubCompletionStatusItem(raw)
	repoLabel := t.repo
	if repoLabel == "" {
		if hasStatus && statusItem.Repo != "" {
			repoLabel = statusItem.Repo
		} else if len(items) > 0 && items[0].ghRepo != "" {
			repoLabel = items[0].ghRepo
		} else if lastRepo != "" {
			repoLabel = lastRepo
		}
	}
	hideHeader := !(loading && len(items) == 0) && hasStatus && (statusItem.Status == protocol.CompletionStatusGHMissing ||
		statusItem.Status == protocol.CompletionStatusGHUnauthenticated ||
		statusItem.Status == protocol.CompletionStatusNoRemote ||
		statusItem.Status == protocol.CompletionStatusInvalidRepo)

	if !hideHeader {
		headerRepo := repoLabel
		if headerRepo == "" {
			headerRepo = "GitHub"
		}
		headerPad := s.Padding(7, 12)
		headerMinH := float32(0)
		if mobile {
			// On mobile, let the 44 DIP SwitchBase span the full header height
			// without adding outer vertical padding that would exclude edge taps.
			headerPad = s.Padding(0, 4, 0, 12)
			headerMinH = mobileTouchTarget
		}
		myui.Row().KeepFocus().Style(
			s.Width(s.Fill), s.MinHeight(headerMinH), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8),
			headerPad,
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
		).Children(func() {
			myui.Row().KeepFocus().Style(s.Align(s.Center), s.Gap(6), s.Grow(1), s.MinWidth(0)).Children(func() {
				glyph(icRepo, 12.5, colTextTertiary)
				myui.Text(headerRepo).KeepFocus().Style(s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.MaxLines(1), s.MinWidth(0))
			})
			switch {
			case loading && showHint:
				thinkingSpinnerSized(13)
			case mobile:
				compactAutoLinkSwitch(autoLinkSig, lang, true)
			case t.repo != "":
				rheaPillBadge(completionGitHubCrossRepoBadge[lang], nil, colTextSecondary, colSurfaceSubtle, colHairline)
			default:
				myui.Text(completionGitHubCrossRepoHint[lang]).KeepFocus().Style(s.FontSize(11), s.TextColor(colTextTertiary), s.NoWrap(true), s.NoShrink(true))
			}
		})
	}

	if loading && len(items) == 0 {
		myui.Column().KeepFocus().Style(s.Width(s.Fill), s.Gap(4), s.Padding(8, 12)).Children(func() {
			barWidths := [3]float32{width * 0.56, width * 0.64, width * 0.44}
			for _, bw := range barWidths {
				myui.Row().Style(s.Width(s.Fill), s.Height(28), s.Align(s.Center), s.Gap(9)).Children(func() {
					rheaSkeletonBar(14, 14)
					myui.Row().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
						rheaSkeletonBar(min(bw, max(float32(80), width-120)), 11)
					})
					rheaSkeletonBar(34, 11)
				})
			}
		})
		if showHint {
			myui.Row().KeepFocus().Style(
				s.Width(s.Fill), s.Padding(7, 12),
				s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
			).Children(func() {
				myui.Text(completionGitHubSearching[lang]).KeepFocus().Style(s.FontSize(11), s.TextColor(colTextTertiary))
			})
		}
		return
	}

	if hasStatus || len(items) == 0 {
		st := protocol.CompletionStatusEmpty
		detail := ""
		if hasStatus {
			st = statusItem.Status
			detail = statusItem.Detail
		}
		title, sub, isWarn := githubCompletionStatusCopy(st, detail, lang)
		iconColor := colTextTertiary
		if isWarn {
			iconColor = s.Palette.Warning
		}
		myui.Row().KeepFocus().Style(s.Width(s.Fill), s.Align(s.Start), s.Gap(9), s.Padding(12, 14)).Children(func() {
			myui.Box().Style(s.Padding(1, 0, 0, 0)).Children(func() {
				glyph(icInfo, 15, iconColor)
			})
			myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
				liveStatus(myui.Text(title)).Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text))
				myui.Text(sub).Style(s.FontSize(12), s.TextColor(colTextSecondary))
			})
		})
		if showHint {
			myui.Row().KeepFocus().Style(
				s.Width(s.Fill), s.Padding(7, 12),
				s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
			).Children(func() {
				myui.Text(completionHintEscOnly[lang]).KeepFocus().Style(s.FontSize(11), s.TextColor(colTextTertiary))
			})
		}
		return
	}

	avail := available - 38
	if showHint {
		avail -= 34
	}
	rowHeight := float32(34)
	if mobile {
		rowHeight = 46
	}
	visible := min(6, max(1, int(avail/(rowHeight+2))))
	index := min(activeIdx, max(0, len(items)-1))
	first := min(max(0, index-visible+1), max(0, len(items)-visible))

	myui.Column().KeepFocus().Style(s.Width(s.Fill), s.Padding(5), s.Gap(2)).Children(func() {
		for i := first; i < min(first+visible, len(items)); i++ {
			v := items[i]
			numLabel := fmt.Sprintf("#%d", v.ghNumber)
			stateLabel := githubState(v.ghState, lang)
			icon, iconCol := githubStatusStyle(v.ghURL, v.ghState)
			accessLabel := fmt.Sprintf("%s %s · %s", numLabel, v.detail, stateLabel)

			if mobile {
				myui.Row().Style(
					s.Width(s.Fill), s.MinHeight(46), s.Padding(7, 10), s.Gap(10), s.Align(s.Center),
					s.Radius(rheaRadiusControl), selectableRow(i == index), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer),
				).KeepFocus().Role(myui.RoleButton).Label(accessLabel).OnClick(func() { choose(t, v) }).Children(func() {
					glyph(icon, 15, iconCol)
					myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						myui.Spans(completionSpans(v.detail, t.query)).Style(s.FontSize(13), s.MaxLines(1), s.TextColor(s.Palette.Text))
						myui.Spans(completionSpans(numLabel, t.query)).Style(s.FontSize(11.5), s.TextColor(colTextTertiary))
					})
				})
				continue
			}

			myui.Row().Style(
				s.Width(s.Fill), s.Height(rowHeight), s.Padding(0, 10), s.Gap(9), s.Align(s.Center),
				s.Radius(rheaRadiusControl), selectableRow(i == index), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer),
			).KeepFocus().Role(myui.RoleButton).Label(accessLabel).OnClick(func() { choose(t, v) }).Children(func() {
				glyph(icon, 14, iconCol)
				myui.Spans(completionSpans(v.detail, t.query)).Style(s.FontSize(13), s.MaxLines(1), s.Width(0), s.Grow(1), s.MinWidth(0))
				myui.Spans(completionSpans(numLabel, t.query)).Style(s.FontSize(12), s.TextColor(colTextTertiary), s.NoShrink(true))
			})
		}
	})

	if showHint {
		myui.Row().KeepFocus().Style(
			s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10),
			s.Padding(6, 12),
			s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
		).Children(func() {
			myui.Text(func() string {
				if autoLinkSig.Get() {
					return completionHintGitHubLink[lang]
				}
				return completionHintGitHubRefOnly[lang]
			}).KeepFocus().Style(s.FontSize(11), s.TextColor(colTextTertiary), s.MaxLines(1), s.Grow(1), s.MinWidth(0))
			compactAutoLinkSwitch(autoLinkSig, lang, false)
		})
	}
}

func canRefineAtLocally(prevQuery, nextQuery string) bool {
	if !protocol.IsComposerSubsequence(nextQuery, prevQuery) {
		return false
	}
	if slash := strings.LastIndexByte(nextQuery, '/'); slash >= 0 {
		prevSlash := strings.LastIndexByte(prevQuery, '/')
		if prevSlash < 0 {
			return strings.HasPrefix(nextQuery, prevQuery)
		}
		if !strings.HasPrefix(nextQuery[:slash+1], prevQuery[:prevSlash+1]) {
			return false
		}
	}
	return true
}

func completionPathNameSpans(fullPath, displayName, query, scopedDir string) []myui.Span {
	if query == "" || displayName == "" {
		return []myui.Span{{Text: displayName}}
	}
	_, ok, positions := protocol.MatchComposerPathRunes(fullPath, query, scopedDir)
	if !ok || len(positions) == 0 {
		return completionSpans(displayName, query)
	}
	trimmed := strings.TrimSuffix(fullPath, "/")
	baseRuneStart := 0
	if slash := strings.LastIndexByte(trimmed, '/'); slash >= 0 {
		baseRuneStart = len([]rune(trimmed[:slash+1]))
	}
	nameRunes := []rune(displayName)
	matched := make([]bool, len(nameRunes))
	anyHit := false
	for _, pos := range positions {
		rel := pos - baseRuneStart
		if rel >= 0 && rel < len(nameRunes) {
			matched[rel] = true
			anyHit = true
		}
	}
	if !anyHit {
		return []myui.Span{{Text: displayName}}
	}
	var spans []myui.Span
	for i := 0; i < len(nameRunes); {
		hit := matched[i]
		j := i + 1
		for j < len(nameRunes) && matched[j] == hit {
			j++
		}
		sp := myui.Span{Text: string(nameRunes[i:j])}
		if hit {
			sp.Style = s.FontWeight(s.Semibold)
		}
		spans = append(spans, sp)
		i = j
	}
	return spans
}

func truncateDirLeft(dir string, maxRunes int) string {
	r := []rune(dir)
	if len(r) <= maxRunes || maxRunes < 4 {
		return dir
	}
	tail := string(r[len(r)-(maxRunes-1):])
	if slash := strings.IndexByte(tail, '/'); slash >= 0 && slash < len(tail)-2 {
		return "…" + tail[slash:]
	}
	return "…" + tail
}

func completionSpans(label, query string) []myui.Span {
	if query != "" {
		runes := []rune(label)
		n := len([]rune(query))
		for i := 0; i+n <= len(runes); i++ {
			if strings.EqualFold(string(runes[i:i+n]), query) {
				return []myui.Span{{Text: string(runes[:i])}, {Text: string(runes[i : i+n]), Style: s.FontWeight(s.Semibold)}, {Text: string(runes[i+n:])}}
			}
		}
	}
	return []myui.Span{{Text: label}}
}

func inCodeFence(before string) bool {
	fence := ""
	for line := range strings.SplitSeq(before, "\n") {
		line = strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(line, fence) {
				fence = ""
			}
		} else if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fence = line[:3]
		}
	}
	return fence != ""
}

var listPrefix = regexp.MustCompile(`^([ \t]*)([-+*]|([0-9]+)[.)])([ \t]+)(\[[ xX]\][ \t]+)?`)

func markdownBreak(text string, start, end int) (int, int, string) {
	if start != end {
		return start, end, "\n"
	}
	r := []rune(text)
	left, right := start, end
	for left > 0 && r[left-1] != '\n' {
		left--
	}
	for right < len(r) && r[right] != '\n' {
		right++
	}
	line := string(r[left:right])
	m := listPrefix.FindStringSubmatch(line)
	if m == nil || start-left < len(m[0]) || inCodeFence(string(r[:left])) {
		return start, end, "\n"
	}
	if strings.TrimSpace(line[len(m[0]):]) == "" {
		return left, right, m[1][:max(0, len(m[1])-2)]
	}
	marker := m[2]
	if m[3] != "" {
		n, err := strconv.ParseUint(m[3], 10, 63)
		if err != nil {
			return start, end, "\n"
		}
		marker = strconv.FormatUint(n+1, 10) + marker[len(m[3]):]
	}
	next := "\n" + m[1] + marker + m[4]
	if m[5] != "" {
		next += "[ ] "
	}
	return start, end, next
}

func (a *App) renameSession(c sessionRenamer, key client.SessionKey, arg string) {
	if a.ctx == nil {
		if err := c.RenameSession(context.Background(), key, arg); err != nil {
			a.setClientErr(err)
		}
		return
	}
	go func(k client.SessionKey, title string) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := c.RenameSession(ctx, k, title); err != nil {
			a.postUI(func() { a.setClientErr(err) })
		}
	}(key, arg)
}
