package ui

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

type composerToken struct {
	trigger, query string
	start, end     int
}

func tokenAt(text string, caret int) composerToken {
	r := []rune(text)
	if caret < 1 || caret > len(r) {
		return composerToken{}
	}
	word := func(c rune) bool { return unicode.IsLetter(c) || unicode.IsDigit(c) || strings.ContainsRune("._:-", c) }
	for i := caret - 1; i >= 0 && caret-i <= 1024; i-- {
		c := r[i]
		if word(c) {
			continue
		}
		if !strings.ContainsRune("@/$", c) {
			break
		}
		if i > 0 && !unicode.IsSpace(r[i-1]) && !strings.ContainsRune("([{>", r[i-1]) {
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
		return composerToken{string(c), string(r[i+1 : caret]), i, end}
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
		if a.activeKey.Peek().SessionID == "" && a.lane == nil {
			// The host keeps its unsent draft until cleared; /new clears all of it.
			a.compose.chats.Set(nil)
			a.compose.clearQuotes()
			a.compose.setFiles(nil, nil)
		}
		a.draft.Set("")
		if a.lane != nil && a.lane.panel != nil {
			a.lane.panel.openDraftSideChatTab()
		} else if a.lane != nil && a.lane.splitPane != nil {
			a.lane.splitPane.switchSession(client.SessionKey{})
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
			add(suggestion{"/" + c.name, c.description[a.lang.Get()], "/" + c.name + " ", 0})
		}
	}
	for _, c := range remote {
		if t.trigger == "$" && !c.Skill || c.Value == "" || strings.ContainsAny(c.Value, "\r\n") {
			continue
		}
		if t.trigger == "@" {
			v := c.Value
			if strings.ContainsAny(v, " \t") {
				v = fmt.Sprintf("%q", v)
			}
			add(suggestion{"@" + c.Value, "", "@" + v + " ", 1})
			continue
		}
		prefix := "/"
		if c.Skill {
			prefix = client.Provider(a.provider.Get()).SkillPrefix()
		}
		add(suggestion{prefix + c.Value, c.Detail, prefix + c.Value + " ", 0})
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
			add(suggestion{"@" + displaySessionTitle(a.str(), sess.Title), project, sess.ID, 2})
		}
		for _, f := range a.compose.files.Get() {
			add(suggestion{"@" + f.Name, [2]string{"附件", "Attachment"}[a.lang.Get()], "@" + f.Name + " ", 3})
		}
	}
	return out
}

func (a *App) completionMenu(area *myui.TextAreaElement, anchor myui.Element, centered bool) func(myui.TextKey) bool {
	ctx := myui.Current()
	token := myui.NewSignal(composerToken{})
	scope := myui.NewSignal(0)
	active := myui.NewSignal(0)
	files := myui.NewSignalFunc[[]protocol.Completion](nil, nil)
	commands := myui.NewSignalFunc[[]protocol.Completion](nil, nil)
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
	choices := func() []suggestion {
		t := token.Get()
		if t.trigger == "@" {
			return a.suggestions(t, files.Get(), scope.Get())
		}
		return a.suggestions(t, commands.Get(), 0)
	}
	clampActive := func() {
		n := len(myui.Untrack(choices))
		if n == 0 {
			active.Set(0)
		} else if cur := active.Peek(); cur >= n {
			active.Set(n - 1)
		}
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
						if !silent && !errors.Is(err, client.ErrRequestSuperseded) {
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
		if fileState.valid && fileState.target == tKey && !fileState.truncated && strings.Contains(qLower, fileState.query) {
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
	choose := func(t composerToken, v suggestion) {
		if t != current() {
			return
		}
		token.Set(composerToken{})
		area.Focus()
		if v.scope == 2 {
			a.insertChat(area, client.SessionKey{HostID: a.chatTargetHostPeek().ID, SessionID: v.insert}, t.start, t.end)
			return
		}
		area.ReplaceText(t.start, t.end, v.insert)
		if t.trigger == "/" && strings.TrimSpace(a.draft.Peek()) == v.label && v.label != "/rename" {
			a.runComposerCommand(v.label)
		}
	}
	// Keep the AttachTo overlay mounted stably while open; only re-render panel contents dynamically.
	myui.Show(func() bool {
		return token.Get().trigger != "" && area.Focused() && anchor.Size().Get().Width > 0
	}, func() {
		announcer := newStatusAnnouncer(180 * time.Millisecond)
		type completionStatusKey struct {
			trigger string
			count   int
			lang    Lang
		}
		myui.Watch(func() completionStatusKey {
			t := token.Get()
			if t.trigger == "" {
				return completionStatusKey{}
			}
			return completionStatusKey{trigger: t.trigger, count: len(choices()), lang: a.lang.Get()}
		}, func(cur, _ completionStatusKey) {
			if cur.trigger == "" {
				announcer.Cancel()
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
				s.Width(func() float32 { return min(float32(440), anchor.Size().Get().Width) }),
				pickerSurface(),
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
				items := choices()
				lang, section := a.lang.Get(), scope.Get()
				index := min(active.Get(), max(0, len(items)-1))
				width := min(float32(440), anchor.Size().Get().Width)
				if width <= 0 {
					return
				}
				// Reserve room for the input, section tabs, and keyboard hint on short windows.
				in := ctx.SafeArea().Get()
				winSize := ctx.Size().Get()
				showHint := classifyWidth(winSize.Width) != layoutMobile
				available := winSize.Height - in.Top - in.Bottom - anchor.Size().Get().Height - 32
				if centered || a.activeKey.Get().SessionID == "" {
					available /= 2
				}
				if t.trigger == "@" {
					available -= 34
				}
				if showHint {
					available -= 28
				}
				rowHeight := pickerDimension(pickerRowHeight, 44)
				visible := min(7, max(1, int(available/(rowHeight+2))))

				if t.trigger == "@" {
					myui.Row().Style(s.Gap(4), s.Padding(3)).Children(func() {
						for i, label := range [2][]string{{"全部", "文件", "会话", "附件"}, {"All", "Files", "Chats", "Attachments"}}[lang] {
							myui.Text(label).KeepFocus().Style(s.Padding(4, 8), s.FontSize(12), s.Radius(rheaRadiusKeycap), selectableRow(section == i), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer)).OnClick(func() { area.Focus(); scope.Set(i); active.Set(0) })
						}
					})
				}
				if len(items) == 0 {
					liveStatus(myui.Text([2]string{"没有匹配的选项", "No matches"}[lang])).Style(s.Padding(8), s.FontSize(12), s.TextColor(colTextSecondary))
				} else {
					first := min(max(0, index-visible+1), max(0, len(items)-visible))
					for i := first; i < min(first+visible, len(items)); i++ {
						v := items[i]
						myui.Row().Style(s.Width(s.Fill), s.Height(rowHeight), s.Padding(0, 10), s.Gap(8), s.Align(s.Center), s.Radius(rheaRadiusControl), selectableRow(i == index), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer)).KeepFocus().Role(myui.RoleButton).Label(v.label).Tooltip(v.label).OnClick(func() { choose(t, v) }).Children(func() {
							label := v.label
							if v.scope == 2 {
								glyph(icChat, 15, colTextSecondary)
								label = strings.TrimPrefix(label, "@")
							}
							myui.Spans(completionSpans(label, t.query)).Style(s.MaxLines(1), s.MaxWidth(width-30), s.NoShrink(true), s.FontSize(13))
							if v.detail != "" && myui.Current().ShapeText(v.label, s.FontSize(13), 0).Width < width-82 {
								myui.Text(v.detail).Style(s.MaxLines(1), s.Width(0), s.Grow(1), s.MinWidth(0), s.FontSize(12), s.TextColor(colTextTertiary))
							}
						})
					}
				}
				if showHint {
					hint := completionHintGeneric[lang]
					if t.trigger == "@" {
						hint = completionHintAt[lang]
					}
					myui.Row().KeepFocus().Style(
						s.Width(s.Fill),
						s.Margin(4, 0, 0, 0),
						s.Padding(6, 10, 2, 10),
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

func completionSpans(label, query string) []myui.Span {
	if query != "" {
		runes := []rune(label)
		n := len([]rune(query))
		for i := 0; i+n <= len(runes); i++ {
			if strings.EqualFold(string(runes[i:i+n]), query) {
				return []myui.Span{{Text: string(runes[:i])}, {Text: string(runes[i : i+n]), Style: s.FontWeight(s.Bold)}, {Text: string(runes[i+n:])}}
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
