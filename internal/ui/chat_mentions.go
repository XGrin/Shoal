package ui

import (
	"encoding/base64"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

const chatIconSize = 12
const chatRadius = 5

// Semi-transparent chip surface keeps identical visual contrast in both the composer and user bubble.
var chatBackground = s.LightDark(s.RGBA(0, 0, 0, 0.075), s.RGBA(255, 255, 255, 0.11))

func chatLabel(title string) string {
	return "「" + strings.NewReplacer("「", "〈", "」", "〉").Replace(title) + "」"
}

var icChat = parseIcon(`<path d="M5 4h14a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H10l-6 4v-4a2 2 0 0 1-1-2V6a2 2 0 0 1 2-2Z"/>`)
var chatLink = regexp.MustCompile(`\[((?:[^\\\[\]\r\n]|\\.)+)\]\(shoal-chat:([a-zA-Z0-9_-]{1,128})(?:\?host=([a-zA-Z0-9_-]+))?\)`)
var escapeChat = strings.NewReplacer("\\", "\\\\", "[", "\\[", "]", "\\]", "`", "\\`")
var unescapeChat = strings.NewReplacer("\\\\", "\\", "\\[", "[", "\\]", "]", "\\`", "`")

type chatMention struct {
	key         client.SessionKey
	token, link string
}

func sessionLink(key client.SessionKey, title string) string {
	title = strings.Join(strings.Fields(title), " ")
	if title == "" {
		title = key.SessionID
	}
	target := key.SessionID
	if key.HostID != "" {
		target += "?host=" + base64.RawURLEncoding.EncodeToString([]byte(key.HostID))
	}
	return "[" + escapeChat.Replace(title) + "](shoal-chat:" + target + ")"
}

func (c *composerState) mention(key client.SessionKey, title string) string {
	title = strings.Join(strings.Fields(title), " ")
	if title == "" {
		title = key.SessionID
	}
	chats := c.chats.Peek()
	for _, ref := range chats {
		if ref.key == key {
			return ref.token
		}
	}
	token := "@" + chatLabel(title)
	for n := 2; slices.ContainsFunc(chats, func(ref chatMention) bool { return ref.token == token }); n++ {
		token = "@" + chatLabel(fmt.Sprintf("%s · %d", title, n))
	}
	link := sessionLink(client.SessionKey{SessionID: key.SessionID}, title)
	next := append(slices.Clone(chats), chatMention{key: key, token: token, link: link})
	const maxTrackedMentions = 64
	if len(next) > maxTrackedMentions {
		next = next[len(next)-maxTrackedMentions:]
	}
	c.chats.Set(next)
	return token
}

// Only explicit selections in this draft become shoal-chat links; history is never eagerly attached.
func prepareChats(host, draft string, refs []chatMention, opts client.SendOptions) (string, client.SendOptions) {
	files := opts.Attachments
	if len(refs) == 0 {
		return messageText(draft, files), opts
	}
	runes := []rune(draft)
	var b strings.Builder
	prev := 0
	for _, r := range referenceRanges(draft) {
		if !r.chat {
			continue
		}
		for _, ref := range refs {
			if ref.key.HostID != host || string(runes[r.start:r.end]) != ref.token {
				continue
			}
			b.WriteString(string(runes[prev:r.start]))
			b.WriteString(ref.link)
			prev = r.end
			break
		}
	}
	b.WriteString(string(runes[prev:]))
	return messageText(b.String(), files), opts
}

func (a *App) userText(r *transcriptRow) myui.Element {
	if !chatLink.MatchString(r.text.Peek()) {
		return myui.Text(r.text).Selectable()
	}
	host := a.activeKey.Peek().HostID
	return myui.RichText(func() {
		myui.Dynamic(func() {
			text := r.text.Get()
			pos := 0
			for _, m := range chatLink.FindAllStringSubmatchIndex(text, -1) {
				if inCodeFence(text[:m[0]]) {
					continue
				}
				if pos < m[0] {
					myui.Text(text[pos:m[0]])
				}
				key := client.SessionKey{HostID: host, SessionID: text[m[4]:m[5]]}
				if m[6] >= 0 {
					id, err := base64.RawURLEncoding.DecodeString(text[m[6]:m[7]])
					if err != nil {
						myui.Text(text[m[0]:m[1]])
						pos = m[1]
						continue
					}
					key.HostID = string(id)
				}
				title := unescapeChat.Replace(text[m[2]:m[3]])
				myui.Row().Focusable().Role(myui.RoleButton).Label(title).Style(s.Align(s.Center), s.Gap(2), s.Padding(1, chipPad), s.Radius(chatRadius), s.Background(chatBackground), s.Cursor(s.CursorPointer), s.MaxWidth(460)).OnClick(func() {
					if slices.ContainsFunc(a.sessionsByH.Peek()[key.HostID], func(sess client.Session) bool { return sess.Key() == key && sess.ParentSessionID == "" }) {
						a.openAndRevealSession(key, false)
					} else {
						a.notifyToast([2]string{"会话已不可用", "Conversation unavailable"}[a.lang.Peek()], "error")
					}
				}).Children(func() {
					glyph(icChat, chatIconSize, colTextSecondary)
					myui.Text(chatLabel(title)).Style(s.FontSize(14), s.MinWidth(0), s.MaxLines(1))
				})
				pos = m[1]
			}
			if pos < len(text) {
				myui.Text(text[pos:])
			}
		})
	}).Selectable()
}

func (a *App) insertChat(area *myui.TextAreaElement, key client.SessionKey, start, end int) {
	target := a.activeKey.Peek()
	if !area.Valid() || key == target || key.HostID != a.chatTargetHostPeek().ID {
		return
	}
	sessions := a.sessionsByH.Peek()[key.HostID]
	idx := slices.IndexFunc(sessions, func(sess client.Session) bool { return sess.Key() == key && sess.ParentSessionID == "" })
	if idx < 0 {
		return
	}
	title := displaySessionTitle(a.strPeek(), sessions[idx].Title)
	draft := a.draft.Peek()
	mention := a.compose.mention(key, title)
	if start > 0 && start <= len([]rune(draft)) && !unicode.IsSpace([]rune(draft)[start-1]) {
		mention = " " + mention
	}
	area.Focus()
	area.ReplaceText(start, end, mention+" ")
}
