package ui

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/egoist/mygo/transfer"
	myui "github.com/egoist/mygo/ui"
)

func TestComposerTokenBoundaries(t *testing.T) {
	for text, want := range map[string]string{"看 @目录/文件.go": "@", "/mo": "/", " $review": "$", "test@example.com": "", "$123": "", "https://site/path": "", "```go\n@file": "", "```go\n```\n@file": "@"} {
		if got := tokenAt(text, utf8.RuneCountInString(text)); got.trigger != want {
			t.Errorf("%q: %+v", text, got)
		}
	}
}

func TestComposerKeyboardAndExpansion(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, app.View, 1100, 800)
	defer tt.Close()
	settleFrames(tt)
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Type("/mod")
	settleFrames(tt)
	if !tt.HasText("/model") {
		t.Fatalf("missing model command, selection %v", app.draft.Peek())
	}
	tt.Key(0, myui.KeyEscape)
	tt.Frame()
	if tt.HasText("/model") || app.draft.Peek() != "/mod" {
		t.Fatal("escape changed the draft or left menu open")
	}
	tt.Type("e")
	tt.Frame()
	tt.Key(0, myui.KeyEnter)
	tt.Frame()
	if !app.modelMenuOpen.Peek() || app.draft.Peek() != "" {
		t.Fatal("expected /model to open selector")
	}
	app.modelMenuOpen.Set(false)
	settleFrames(tt)
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Type("@")
	tt.Frame()
	if !tt.HasExactText("附件") {
		t.Fatal("missing mention sections")
	}
	tt.Key(0, myui.KeyTab)
	tt.Key(0, myui.KeyEscape)
	tt.Frame()
	app.draft.Set("")
	settleFrames(tt)
	field := func() float32 {
		r, ok := tt.Find("Message composer")
		if !ok {
			t.Fatal("no composer")
		}
		return r.H
	}
	h := field()
	tt.Type(strings.Repeat("换行", 34))
	settleFrames(tt)
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	if field() < h+25 {
		t.Fatalf("wrap did not expand %v -> %v", h, field())
	}
	if !tt.Focused("Message composer") {
		t.Fatal("lost focus on wrap")
	}
	app.draft.Set("短")
	settleFrames(tt)
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	if field() != h {
		t.Fatalf("failed to collapse %v -> %v", h, field())
	}
	tt.Key(myui.Shift, myui.KeyEnter)
	tt.Frame()
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	if field() < h+25 {
		t.Fatal("explicit line break did not expand")
	}
}

type recordingComposer struct {
	client.Client
	sendErr error
	sent    []queuedMessage
	keys    []client.SessionKey
}

func (c *recordingComposer) SendMessage(_ context.Context, key client.SessionKey, text string, opts client.SendOptions) error {
	c.sent = append(c.sent, queuedMessage{text: text, opts: opts})
	c.keys = append(c.keys, key)
	return c.sendErr
}

func TestContinueArchivedSession(t *testing.T) {
	c := &recordingComposer{Client: client.NewMockClient(client.MockOptions{}), sendErr: context.Canceled}
	a := NewApp(c, Options{})
	sess := a.activeSess.Peek()
	sess.State = client.SessionIdle
	a.setActiveSession(sess)
	key := sess.Key()
	a.placeSession(key, "archived")
	archived := func() bool { return slices.Contains(a.sidebarPrefs.Peek().Archived, key) }
	a.draft.Set("继续")
	a.sendMessage()
	if len(c.sent) != 1 || !archived() {
		t.Fatal("failed send must keep archive")
	}
	c.sendErr = nil
	a.sendMessage()
	if len(c.sent) != 2 || archived() {
		t.Fatal("accepted message must restore session")
	}
	a.placeSession(key, "archived")
	sess.State = client.SessionRunning
	a.setActiveSession(sess)
	a.draft.Set("稍后继续")
	a.sendMessage()
	if !archived() {
		t.Fatal("queued message restored session before dispatch")
	}
	sess.State = client.SessionIdle
	a.advanceQueue(sess)
	if len(c.sent) != 3 || archived() {
		t.Fatal("successful queue dispatch must restore session")
	}
}

func TestComposerQueueDispatch(t *testing.T) {
	c := &recordingComposer{Client: client.NewMockClient(client.MockOptions{})}
	a := NewApp(c, Options{})
	sess := a.activeSess.Peek()
	sess.State = client.SessionRunning
	a.setActiveSession(sess)
	a.compose.files.Set([]protocol.Attachment{{Name: "a.txt", MIME: protocol.FileMIME, Data: []byte("a")}})
	a.sendMessage()
	a.draft.Set("second")
	a.sendMessage()
	if len(c.sent) != 0 || len(a.compose.queues[sess.Key()]) != 2 {
		t.Fatal("queue did not collect")
	}
	other := sess
	other.HostID = "other"
	other.State = client.SessionIdle
	a.advanceQueue(other)
	sess.State = client.SessionIdle
	a.advanceQueue(sess)
	a.advanceQueue(sess)
	if len(c.sent) != 1 || len(c.sent[0].opts.Attachments) != 1 || c.keys[0] != sess.Key() {
		t.Fatalf("wrong dispatch: %+v", c.sent)
	}
	sess.State = client.SessionRunning
	a.advanceQueue(sess)
	sess.State = client.SessionIdle
	a.advanceQueue(sess)
	if len(c.sent) != 2 || c.sent[1].text != "second" || len(c.sent[1].opts.Attachments) > 0 {
		t.Fatal("wrong second turn")
	}
}

func TestComposerMarkdownSelection(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, app.View, 1100, 800)
	defer tt.Close()
	settleFrames(tt)
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Type("标记")
	tt.Frame()
	app.composerEl.SetTextSelection(0, 2)
	tt.Key(myui.Cmd, myui.KeyB)
	tt.Frame()
	if got := app.draft.Peek(); got != "**标记**" {
		t.Fatalf("got %q", got)
	}
}

func TestComposerClickCommand(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH, Theme: ThemeLight, PickFiles: func() ([]string, error) { return nil, nil }})
	tt := newUITester(t, a.View, 1050, 760)
	defer tt.Close()
	settleFrames(tt)
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Type("/")
	settleFrames(tt)
	if err := tt.Click("/settings"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.settingsOpen.Peek() {
		t.Error("click did not open settings")
	}
}

func TestComposerControlAlignment(t *testing.T) {
	for _, width := range []float32{320, 390, 1050} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH, PickFiles: func() ([]string, error) { return nil, nil }})
			session := a.activeSess.Peek()
			session.State = client.SessionIdle
			a.setActiveSession(session)
			tt := newUITester(t, func() {
				a.ctx = myui.Current()
				a.composerView(classifyWidth(width), false, nil)
			}, width, 844)
			defer tt.Close()
			settleFrames(tt)
			for _, text := range []string{"", "一条消息", "第一行\n第二行"} {
				a.draft.Set(text)
				settleFrames(tt)
				tt.Advance(400 * time.Millisecond)
				settleFrames(tt)
				attach, ok := tt.Find("添加附件")
				if !ok {
					t.Fatal("attachment button missing")
				}
				send, ok := tt.Find(a.strPeek().Send)
				if !ok {
					t.Fatal("send button missing")
				}
				if attach.W != send.W || attach.H != send.H || math.Abs(float64(attach.Y+attach.H/2-send.Y-send.H/2)) > 1 {
					t.Fatalf("%q: mismatched controls: attachment=%+v send=%+v", text, attach, send)
				}
				if width < 640 && (attach.W < 44 || send.H < 44) {
					t.Fatal("touch controls must be at least 44pt")
				}
				field, ok := tt.Find("Message composer")
				if !ok {
					t.Fatal("message composer missing")
				}
				if strings.Contains(text, "\n") {
					if field.Y+field.H > attach.Y-4 {
						t.Fatalf("expanded text overlaps controls: field=%+v attachment=%+v", field, attach)
					}
				} else {
					if field.X < attach.X+attach.W+4 || field.X+field.W > send.X-4 {
						t.Fatalf("%q: text overlaps controls: field=%+v attachment=%+v send=%+v", text, field, attach, send)
					}
					if math.Abs(float64(field.Y+field.H/2-attach.Y-attach.H/2)) > 1 {
						t.Fatalf("%q: text not centered with controls: field=%+v attachment=%+v", text, field, attach)
					}
				}
			}
		})
	}
}

func TestComposerAttachmentControls(t *testing.T) {
	for _, width := range []float32{390, 1050} {
		t.Run(fmt.Sprint(width), func(t *testing.T) { testComposerAttachmentControls(t, width) })
	}
}

func testComposerAttachmentControls(t *testing.T, width float32) {
	path := filepath.Join(t.TempDir(), "说明.txt")
	if err := os.WriteFile(path, []byte("example"), 0600); err != nil {
		t.Fatal(err)
	}
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH, PickFiles: func() ([]string, error) { return []string{path}, nil }})
	tt := newUITester(t, a.View, width, 760)
	defer tt.Close()
	settleFrames(tt)
	if width < 640 {
		if err := tt.Click("新建会话"); err != nil {
			t.Fatal(err)
		}
		settleFrames(tt)
	}
	if err := tt.Click("添加附件"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, time.Second, "picker", func() bool { return tt.HasText("说明.txt") })
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	if err := tt.Click("移除 说明.txt"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.compose.files.Peek()) != 0 {
		t.Fatal("not removed")
	}
	rect, _ := tt.Find("Message composer")
	if !tt.DropFiles(myui.Point{X: rect.X + 10, Y: rect.Y + 10}, path) {
		t.Fatal("drop not accepted")
	}
	waitForUI(t, tt, time.Second, "dropped attachment", func() bool { return len(a.compose.files.Peek()) == 1 })
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 3, 3))); err != nil {
		t.Fatal(err)
	}
	tt.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, buf.Bytes()))))
	tt.Key(myui.Cmd, myui.KeyV)
	settleFrames(tt)
	if files := a.compose.files.Peek(); len(files) != 2 || files[1].MIME != "image/png" {
		t.Fatalf("got %d attachments", len(files))
	}
}

type completionStub struct{ client.Client }

func (c completionStub) Complete(_ context.Context, _ string, p protocol.CompletionParams) ([]protocol.Completion, error) {
	if p.Trigger == "@" {
		return []protocol.Completion{{Value: "src/中文.go"}, {Value: "src/文件.go"}}, nil
	}
	return []protocol.Completion{{Value: "review", Skill: true}}, nil
}

func TestComposerRemoteChoices(t *testing.T) {
	a := NewApp(completionStub{client.NewMockClient(client.MockOptions{})}, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1050, 760)
	defer tt.Close()
	settleFrames(tt)
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Type("看看 @src")
	tt.Frame()
	tt.Advance(160 * time.Millisecond)
	waitForUI(t, tt, time.Second, "files", func() bool { return tt.HasText("@src/中文.go") })
	tt.Key(0, myui.KeyDown)
	tt.Key(0, myui.KeyEnter)
	tt.Frame()
	if got := a.draft.Peek(); got != "看看 @src/文件.go " {
		t.Fatalf("wrong replacement %q", got)
	}
	tt.Type("$rev")
	tt.Frame()
	tt.Advance(160 * time.Millisecond)
	waitForUI(t, tt, time.Second, "skills", func() bool { return tt.HasText("$review") })
	tt.Key(0, myui.KeyTab)
	tt.Frame()
	if !strings.HasSuffix(a.draft.Peek(), "$review ") {
		t.Fatal("failed to insert skill")
	}
}

type queueClient struct {
	client.Client
	sends    []string
	sendDone func(error)
	cancels  chan client.SessionKey
}

func (c *queueClient) SendMessageAsync(_ context.Context, _ client.SessionKey, text string, _ client.SendOptions, done func(error)) {
	c.sends = append(c.sends, text)
	c.sendDone = done
}

func (c *queueClient) CancelTurn(_ context.Context, key client.SessionKey) error {
	c.cancels <- key
	return c.Client.CancelTurn(context.Background(), key)
}

// queuedControls lists the queue panel's controls named label in queue order, so a
// row's own button is reached however many rows share its label.
func queuedControls(t *testing.T, tt *myui.Tester, label string) []myui.AccessInfo {
	t.Helper()
	var found []myui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Name == label {
			found = append(found, info)
		}
	}
	if len(found) == 0 {
		t.Fatalf("no %q in the queue panel: %v", label, tt.Texts())
	}
	return found
}

func TestComposerQueueSendNow(t *testing.T) {
	c := &queueClient{Client: client.NewMockClient(client.MockOptions{}), cancels: make(chan client.SessionKey, 4)}
	a := NewApp(c, Options{Lang: LangZH})
	sess := a.activeSess.Peek()
	sess.State = client.SessionRunning
	a.setActiveSession(sess)
	key := sess.Key()
	tt := newUITester(t, a.View, 1100, 820)
	defer tt.Close()
	settleFrames(tt)
	for _, text := range []string{"one", "two", "three"} {
		a.draft.Set(text)
		a.sendMessage()
	}
	a.draft.Set("unsent")
	settleFrames(tt)
	if q := a.compose.queues[key]; len(q) != 3 || q[0].text != "one" {
		t.Fatalf("queue did not collect in order: %+v", q)
	}

	// Send now on the second message moves it to the head and cancels the turn once.
	if buttons := queuedControls(t, tt, "立即发送"); len(buttons) != 3 || buttons[1].Disabled {
		t.Fatalf("expected an enabled Send now per queued message: %+v", buttons)
	}
	tt.ClickAt(queuedControls(t, tt, "立即发送")[1].Bounds.Center())
	settleFrames(tt)
	if q := a.compose.queues[key]; len(q) != 3 || q[0].text != "two" || q[1].text != "one" || q[2].text != "three" {
		t.Fatalf("Send now did not move the message to the head: %+v", q)
	}
	waitForUI(t, tt, time.Second, "turn cancel", func() bool { return len(c.cancels) == 1 })
	if got := <-c.cancels; got != key {
		t.Fatalf("cancelled %v, want %v", got, key)
	}
	// Until the cancel lands every Send now stays off, so a second press cancels nothing.
	for _, b := range queuedControls(t, tt, "立即发送") {
		if !b.Disabled {
			t.Fatalf("Send now stays off until the cancel completes: %+v", b)
		}
	}
	tt.ClickAt(queuedControls(t, tt, "立即发送")[2].Bounds.Center())
	tt.Frame()
	if len(c.cancels) != 0 {
		t.Fatal("a second Send now cancelled the turn again")
	}

	// The turn ends: the head goes out first and the rest keep their order.
	sess.State = client.SessionIdle
	a.applyEvent(client.Event{Kind: client.EventSessionUpdated, HostID: key.HostID, SessionID: key.SessionID, Session: &sess})
	settleFrames(tt)
	if len(c.sends) != 1 || c.sends[0] != "two" {
		t.Fatalf("wrong message sent after the cancel: %q", c.sends)
	}
	c.sendDone(nil)
	settleFrames(tt)
	if q := a.compose.queues[key]; len(q) != 2 || q[0].text != "one" || q[1].text != "three" || a.draft.Peek() != "unsent" {
		t.Fatalf("remaining queue or draft changed: %+v draft=%q", q, a.draft.Peek())
	}
	for _, b := range queuedControls(t, tt, "立即发送") {
		if !b.Disabled {
			t.Fatalf("Send now must stay off while no turn runs: %+v", b)
		}
	}
}

func TestComposerQueueSendNowOutlivesEmptyQueue(t *testing.T) {
	c := &queueClient{Client: client.NewMockClient(client.MockOptions{}), cancels: make(chan client.SessionKey, 4)}
	a := NewApp(c, Options{Lang: LangZH})
	sess := a.activeSess.Peek()
	sess.State = client.SessionRunning
	a.setActiveSession(sess)
	key := sess.Key()
	tt := newUITester(t, a.View, 1100, 820)
	defer tt.Close()
	settleFrames(tt)
	queue := func(text string) {
		t.Helper()
		a.draft.Set(text)
		a.sendMessage()
		settleFrames(tt)
	}
	sendNow := func() {
		t.Helper()
		tt.ClickAt(queuedControls(t, tt, "立即发送")[0].Bounds.Center())
		settleFrames(tt)
		waitForUI(t, tt, time.Second, "turn cancel", func() bool { return len(c.cancels) == 1 })
		<-c.cancels
	}
	idle := func() {
		t.Helper()
		sess.State = client.SessionIdle
		a.applyEvent(client.Event{Kind: client.EventSessionUpdated, HostID: key.HostID, SessionID: key.SessionID, Session: &sess})
		settleFrames(tt)
	}
	running := func() {
		t.Helper()
		sess.State = client.SessionRunning
		a.setActiveSession(sess)
		settleFrames(tt)
	}

	queue("one")
	sendNow()
	if err := tt.Click("撤回"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	if len(a.compose.queues[key]) != 0 || tt.HasText("立即发送") {
		t.Fatalf("withdrawing the message did not empty the queue: %+v", a.compose.queues[key])
	}
	// A message queued while that cancel is in flight cannot ask for another.
	queue("two")
	if buttons := queuedControls(t, tt, "立即发送"); len(buttons) != 1 || !buttons[0].Disabled {
		t.Fatalf("Send now must stay off while the earlier cancel is in flight: %+v", buttons)
	}
	tt.ClickAt(queuedControls(t, tt, "立即发送")[0].Bounds.Center())
	tt.Frame()
	if len(c.cancels) != 0 {
		t.Fatal("Send now cancelled the turn again while the first cancel was in flight")
	}
	idle()
	if len(c.sends) != 1 || c.sends[0] != "two" {
		t.Fatalf("wrong message sent after the cancel: %q", c.sends)
	}
	c.sendDone(nil)
	settleFrames(tt)

	// A cancel that lands with nothing queued leaves a later turn free to send now.
	running()
	queue("three")
	sendNow()
	if err := tt.Click("撤回"); err != nil {
		t.Fatal(err)
	}
	idle()
	running()
	queue("four")
	if buttons := queuedControls(t, tt, "立即发送"); len(buttons) != 1 || buttons[0].Disabled {
		t.Fatalf("Send now must be available again once the earlier cancel landed: %+v", buttons)
	}
}

func TestComposerQueueEditReturnsToComposer(t *testing.T) {
	c := &recordingComposer{Client: client.NewMockClient(client.MockOptions{})}
	a := NewApp(c, Options{Lang: LangZH})
	sess := a.activeSess.Peek()
	sess.State = client.SessionRunning
	a.setActiveSession(sess)
	key := sess.Key()
	mention := client.SessionKey{HostID: key.HostID, SessionID: "source"}
	token := a.compose.mention(mention, "Design notes")
	a.compose.files.Set([]protocol.Attachment{{Name: "notes.txt", MIME: protocol.FileMIME, Data: []byte("notes")}})
	a.draft.Set(token + " check the notes")
	a.sendMessage()
	a.compose.files.Set([]protocol.Attachment{{Name: "current.txt", MIME: protocol.FileMIME, Data: []byte("current")}})
	a.compose.chats.Set([]chatMention{{key: client.SessionKey{HostID: key.HostID, SessionID: "other"}, token: "@Other"}})
	a.draft.Set("unsent draft")
	tt := newUITester(t, a.View, 1100, 820)
	defer tt.Close()
	settleFrames(tt)
	if err := tt.Focus("停止"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("编辑"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	q := a.compose.queues[key]
	files, chats := a.compose.files.Peek(), a.compose.chats.Peek()
	if len(q) != 0 || a.draft.Peek() != token+" check the notes" || len(files) != 1 || files[0].Name != "notes.txt" ||
		len(chats) != 1 || chats[0].key != mention || tt.Focused("停止") || !tt.Focused("Message composer") {
		t.Fatalf("edit did not return the message to the composer: queue=%+v draft=%q files=%+v chats=%+v", q, a.draft.Peek(), files, chats)
	}
	for _, gone := range []string{"Queue editor", "保存", "取消编辑"} {
		if tt.HasText(gone) {
			t.Fatalf("in-place queue editing %q is still offered", gone)
		}
	}
	// The returned message sends again as an ordinary draft.
	sess.State = client.SessionIdle
	a.setActiveSession(sess)
	a.sendMessage()
	if len(c.sent) != 1 || c.sent[0].text != "[Design notes](shoal-chat:source) check the notes" || len(c.sent[0].opts.Attachments) != 1 {
		t.Fatalf("edited message did not send: %+v", c.sent)
	}
}

func TestComposerQueueInFlightStaysLocked(t *testing.T) {
	c := &queueClient{Client: client.NewMockClient(client.MockOptions{}), cancels: make(chan client.SessionKey, 4)}
	a := NewApp(c, Options{Lang: LangZH})
	sess := a.activeSess.Peek()
	sess.State = client.SessionIdle
	a.setActiveSession(sess)
	key := sess.Key()
	tt := newUITester(t, a.View, 1100, 820)
	defer tt.Close()
	tt.Frame()
	a.compose.setQueue(key, []queuedMessage{{id: 1, text: "first"}, {id: 2, text: "second"}})
	a.sendQueued(key)
	if !a.compose.inFlight(key, a.compose.queues[key][0]) {
		t.Fatal("the head must be in flight")
	}
	// The Engine reports the new turn before the send returns.
	sess.State = client.SessionRunning
	a.setActiveSession(sess)
	settleFrames(tt)
	buttons, edits := queuedControls(t, tt, "立即发送"), queuedControls(t, tt, "编辑")
	if !buttons[0].Disabled || buttons[1].Disabled || !edits[0].Disabled || edits[1].Disabled {
		t.Fatalf("only the in-flight message stays locked: send-now=%+v edit=%+v", buttons, edits)
	}
	tt.ClickAt(buttons[0].Bounds.Center())
	tt.ClickAt(edits[0].Bounds.Center())
	tt.Frame()
	if len(c.cancels) != 0 || len(a.compose.queues[key]) != 2 || a.draft.Peek() != "" {
		t.Fatal("the in-flight message was sent now or edited")
	}
	// Its successor still goes back to the composer.
	tt.ClickAt(edits[1].Bounds.Center())
	settleFrames(tt)
	if q := a.compose.queues[key]; len(q) != 1 || q[0].text != "first" || a.draft.Peek() != "second" {
		t.Fatalf("editing a waiting message disturbed the in-flight head: %+v draft=%q", q, a.draft.Peek())
	}
}

func TestComposerQueueControlsAbovePhoneKeyboard(t *testing.T) {
	c := &queueClient{Client: client.NewMockClient(client.MockOptions{}), cancels: make(chan client.SessionKey, 4)}
	a := NewApp(c, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 390, 844)
	defer tt.Close()
	settleFrames(tt)
	if err := tt.Click("原生界面主题与自适应布局 · claude · 待审批"); err != nil {
		t.Fatalf("open session on mobile: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "mobile session opened", func() bool {
		return a.router.Path() != "/hosts"
	})
	settleFrames(tt)
	a.setTranscriptRows(tallTranscriptRows(1, 2))
	sess := a.activeSess.Peek()
	sess.State = client.SessionRunning
	a.setActiveSession(sess)
	key := sess.Key()
	tt.SetInsets(59, 0, 336, 0)
	settleFrames(tt)
	for _, text := range []string{"one", "two"} {
		a.draft.Set(text)
		a.sendMessage()
	}
	a.draft.Set("unsent")
	settleFrames(tt)
	// Every queue control sits above the keyboard, which is the bottom inset.
	keyboardTop := float32(844 - 336)
	for _, label := range []string{"立即发送", "编辑"} {
		for _, b := range queuedControls(t, tt, label) {
			if b.Disabled || b.Bounds.Y+b.Bounds.H > keyboardTop {
				t.Fatalf("%q at %v is off or under the keyboard: %+v", label, b.Bounds, b)
			}
		}
	}
	tt.ClickAt(queuedControls(t, tt, "立即发送")[1].Bounds.Center())
	settleFrames(tt)
	waitForUI(t, tt, time.Second, "turn cancel", func() bool { return len(c.cancels) == 1 })
	if q := a.compose.queues[key]; len(q) != 2 || q[0].text != "two" {
		t.Fatalf("Send now did not move the message to the head: %+v", q)
	}
	sess.State = client.SessionIdle
	a.applyEvent(client.Event{Kind: client.EventSessionUpdated, HostID: key.HostID, SessionID: key.SessionID, Session: &sess})
	settleFrames(tt)
	if len(c.sends) != 1 || c.sends[0] != "two" {
		t.Fatalf("wrong message sent after the cancel: %q", c.sends)
	}
	c.sendDone(nil)
	settleFrames(tt)
	if err := tt.Click("编辑"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	if q := a.compose.queues[key]; len(q) != 0 || a.draft.Peek() != "one" || !tt.Focused("Message composer") {
		t.Fatalf("edit did not return the message to the composer above the keyboard: queue=%+v draft=%q", q, a.draft.Peek())
	}
	assertTextAboveComposer(t, tt, "Block 02 end")
}
func TestComposerListContinuation(t *testing.T) {
	for text, want := range map[string]string{"- [x] 发版": "- [x] 发版\n- [ ] ", "  1) 测试": "  1) 测试\n  2) ", "  * ": "", "~~~\n- a": "~~~\n- a\n"} {
		r := []rune(text)
		l, h, insert := markdownBreak(text, len(r), len(r))
		if got := string(r[:l]) + insert + string(r[h:]); got != want {
			t.Errorf("%q -> %q", text, got)
		}
	}
}

func TestComposerReferenceEditing(t *testing.T) {
	a := NewApp(completionStub{client.NewMockClient(client.MockOptions{})}, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1050, 760)
	defer tt.Close()
	settleFrames(tt)
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Type("检查 @src")
	tt.Frame()
	tt.Advance(160 * time.Millisecond)
	waitForUI(t, tt, time.Second, "file completion", func() bool { return tt.HasText("@src/中文.go") })
	tt.Key(0, myui.KeyEnter)
	tt.Frame()
	want := "检查 @src/中文.go "
	if a.draft.Peek() != want {
		t.Fatal("lost file path")
	}
	tt.Key(0, myui.KeyBackspace)
	tt.Frame()
	if a.draft.Peek() != "检查 " {
		t.Fatalf("partial chip %q", a.draft.Peek())
	}
	tt.Key(myui.Cmd, myui.KeyZ)
	tt.Frame()
	if a.draft.Peek() != want {
		t.Fatalf("undo: %q", a.draft.Peek())
	}
	if refs := referenceRanges("中文 @\"目录/有 空格.go\" $review \n~~~\n@ignored \n~~~"); len(refs) != 2 || refs[0].file != "目录/有 空格.go" || refs[0].start != 3 {
		t.Fatalf("refs: %+v", refs)
	}
}

type longCommandStub struct{ completionStub }

func (longCommandStub) Complete(context.Context, string, protocol.CompletionParams) ([]protocol.Completion, error) {
	return []protocol.Completion{{Value: "modern-web-guidance", Detail: strings.Repeat("very long description ", 20), Skill: true}}, nil
}
func TestComposerMenuPlacement(t *testing.T) {
	for _, height := range []float32{660, 480} {
		a := NewApp(longCommandStub{completionStub{client.NewMockClient(client.MockOptions{})}}, Options{Lang: LangZH})
		tt := newUITester(t, a.View, 1000, height)
		defer tt.Close()
		settleFrames(tt)
		a.createSession("", "", false)
		settleFrames(tt)
		a.provider.Set("pi")
		if err := tt.Focus("Message composer"); err != nil {
			t.Fatal(err)
		}
		tt.Type("/")
		tt.Frame()
		tt.Advance(120 * time.Millisecond)
		if height == 480 {
			tt.Type("skill:modern")
			tt.Frame()
			tt.Advance(120 * time.Millisecond)
		}
		waitForUI(t, tt, time.Second, "command", func() bool { return tt.HasText("/skill:modern-web-guidance") })
		cmd, ok := tt.Find("/skill:modern-web-guidance")
		area, _ := tt.Find("Message composer")
		if !ok || cmd.Y < 0 || cmd.Y+cmd.H > area.Y || cmd.X < area.X-2 || cmd.X > area.X+20 {
			t.Fatalf("menu %+v area %+v", cmd, area)
		}
	}
}

type matchSource struct {
	completionStub
	requests chan protocol.CompletionParams
}

func (c matchSource) Complete(_ context.Context, _ string, p protocol.CompletionParams) ([]protocol.Completion, error) {
	c.requests <- p
	if p.Trigger == "/" {
		return []protocol.Completion{{Value: "review", Skill: true}}, nil
	}
	return []protocol.Completion{{Value: "target.go"}}, nil
}

func TestComposerCatalogAndMentionSearch(t *testing.T) {
	c := matchSource{completionStub{client.NewMockClient(client.MockOptions{})}, make(chan protocol.CompletionParams, 20)}
	a := NewApp(c, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1110, 760)
	defer tt.Close()
	settleFrames(tt)
	select {
	case p := <-c.requests:
		if p.Trigger != "/" {
			t.Fatalf("not preloaded: %+v", p)
		}
	case <-time.After(time.Second):
		t.Fatal("no prefetch")
	}
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Type("/rev")
	waitForUI(t, tt, time.Second, "preloaded skill", func() bool { return tt.HasText("$review") })
	tt.Key(myui.Cmd, myui.KeyA)
	for _, v := range []string{"@", "ta", "rg", "et"} {
		tt.Type(v)
		tt.Frame()
		tt.Advance(25 * time.Millisecond)
	}
	tt.Advance(150 * time.Millisecond)
	waitForUI(t, tt, time.Second, "file search", func() bool { return tt.HasText("@target.go") })
	if len(c.requests) != 1 {
		t.Fatalf("expected one file request, got %d", len(c.requests))
	}
	if p := <-c.requests; p.Trigger != "@" || p.Query != "target" {
		t.Fatalf("unexpected request %+v", p)
	}
	field, _ := tt.Find("Message composer")
	row, ok := tt.Find("@target.go")
	if !ok || row.X < field.X-2 || row.X > field.X+20 {
		t.Fatalf("popup alignment: row=%+v field=%+v", row, field)
	}
	key := a.activeKey.Peek()
	a.sessionsByH.Set(map[string][]client.Session{key.HostID: {{HostID: key.HostID, ID: "other", Title: "跨项目记录", WorkspaceID: "source"}, {HostID: key.HostID, ID: "child", Title: "跨项目子会话", ParentSessionID: "other"}}})
	tt.Key(myui.Cmd, myui.KeyA)
	tt.Type("@")
	tt.Frame()
	tt.Key(0, myui.KeyTab)
	tt.Key(0, myui.KeyTab)
	tt.Frame()
	tt.Type("跨项目")
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	if !tt.HasText("跨项目记录") || tt.HasText("跨项目子会话") {
		t.Fatal("unexpected conversation list")
	}
	tt.Key(0, myui.KeyEnter)
	waitForUI(t, tt, time.Second, "session reference", func() bool { return a.draft.Peek() == "@「跨项目记录」 " && len(a.compose.files.Peek()) == 0 })
	if chats := a.compose.chats.Peek(); len(chats) != 1 || chats[0].key.SessionID != "other" {
		t.Fatalf("wrong chat mention: %+v", chats)
	}
	if len(c.requests) != 0 {
		t.Fatalf("redundant query: %+v", <-c.requests)
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestModelPickerLeftRailIndicatorCentered(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH, Theme: ThemeLight})
	sess := a.activeSess.Peek()
	sess.State = client.SessionIdle
	sess.ActiveTurnID = ""
	a.setActiveSession(sess)

	const winW, winH = 1160, 760
	tt := newUITester(t, a.View, winW, winH)
	defer tt.Close()
	settleFrames(tt)

	if err := tt.Click("Model"); err != nil {
		t.Fatalf("open model picker: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)

	measureIndicator := func(btn myui.Rect) (minY, maxY float32, found bool) {
		img := tt.Image()
		scale := float32(img.Bounds().Dx()) / winW
		px := int(math.Round(float64((btn.X + 1.0) * scale)))
		yStart := int(math.Floor(float64(btn.Y * scale)))
		yEnd := int(math.Ceil(float64((btn.Y + btn.H) * scale)))
		for py := yStart; py < yEnd; py++ {
			c := img.RGBAAt(px, py)
			if c.R < 100 && c.G < 100 && c.B < 100 {
				dipY := float32(py) / scale
				if !found {
					minY = dipY
					found = true
				}
				maxY = dipY
			}
		}
		return minY, maxY, found
	}

	tabs := []string{"收藏", "Codex", "Claude Code"}
	rects := make(map[string]myui.Rect, len(tabs))
	for _, label := range tabs {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing model picker rail tab %q; texts=%v", label, tt.Texts())
		}
		rects[label] = r
	}

	for _, active := range tabs {
		if err := tt.Click(active); err != nil {
			t.Fatalf("select rail tab %q: %v", active, err)
		}
		tt.Advance(200 * time.Millisecond)
		settleFrames(tt)

		btn := rects[active]
		minY, maxY, found := measureIndicator(btn)
		if !found {
			t.Fatalf("tab %q: missing active left indicator bar inside %+v", active, btn)
		}
		barH := maxY - minY
		if barH < 15 || barH > 21 {
			t.Fatalf("tab %q: indicator bar height = %.2f, want ~18 (minY=%.2f maxY=%.2f btn=%+v)", active, barH, minY, maxY, btn)
		}
		barCenter := (minY + maxY) / 2
		btnCenter := btn.Y + btn.H/2
		if diff := math.Abs(float64(barCenter - btnCenter)); diff > 1.5 {
			t.Fatalf("tab %q: indicator center %.2f not aligned with button center %.2f (minY=%.2f maxY=%.2f btn=%+v)", active, barCenter, btnCenter, minY, maxY, btn)
		}
		if minY < btn.Y+4 {
			t.Fatalf("tab %q: indicator top %.2f too close to or above selected pill top %.2f", active, minY, btn.Y+2)
		}

		for _, other := range tabs {
			if other == active {
				continue
			}
			if oMin, oMax, oFound := measureIndicator(rects[other]); oFound {
				t.Fatalf("when %q is active, inactive tab %q still shows indicator [%.2f..%.2f]", active, other, oMin, oMax)
			}
		}
	}
}
func TestChatMentionDelivery(t *testing.T) {
	c := &recordingComposer{Client: client.NewMockClient(client.MockOptions{})}
	a := NewApp(c, Options{})
	sess := a.activeSess.Peek()
	source := client.SessionKey{HostID: sess.HostID, SessionID: "source"}
	title := "设计「v2」[讨论]"
	token := a.compose.mention(source, title)
	other := source
	other.SessionID = "other"
	token2 := a.compose.mention(other, title)
	if token2 == token {
		t.Fatal("duplicate titles collided")
	}
	// Duplicate titles containing 「」 must still escape brackets so completedReference & prepareChats match cleanly.
	if text, _ := prepareChats(sess.HostID, token2+" ", a.compose.chats.Peek(), client.SendOptions{}); !strings.Contains(text, "(shoal-chat:other)") {
		t.Fatalf("duplicate title with brackets failed to convert: token=%q text=%q", token2, text)
	}
	for _, draft := range []string{"已移除", "~~~\n" + token + " \n~~~"} {
		text, opts := prepareChats(sess.HostID, draft, a.compose.chats.Peek(), client.SendOptions{})
		if len(opts.Attachments) != 0 || chatLink.MatchString(text) {
			t.Fatalf("unselected or fenced mention converted: text=%q opts=%+v", text, opts)
		}
	}
	if text, opts := prepareChats("different", token, a.compose.chats.Peek(), client.SendOptions{}); len(opts.Attachments) != 0 || chatLink.MatchString(text) {
		t.Fatalf("cross-host mention converted: text=%q opts=%+v", text, opts)
	}
	sess.State = client.SessionRunning
	a.setActiveSession(sess)
	a.draft.Set(token + " 对照 " + token + " ")
	a.sendMessage()
	sess.State = client.SessionIdle
	a.advanceQueue(sess)
	if len(c.sent) != 1 || len(c.sent[0].opts.Attachments) != 0 || strings.Contains(c.sent[0].text, ".txt") {
		t.Fatalf("expected lazy mention with zero attachments: %+v", c.sent)
	}
	links := chatLink.FindAllStringSubmatch(c.sent[0].text, -1)
	if len(links) != 2 || unescapeChat.Replace(links[0][1]) != title || links[1][2] != "source" {
		t.Fatalf("links: %v", links)
	}
}

func TestChatMentionNavigationAndCodeFenceIsolation(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{})
	here := a.activeKey.Peek()
	var target client.SessionKey
	for _, sess := range a.sessionsByH.Peek()[here.HostID] {
		if sess.Key() != here && sess.ParentSessionID == "" {
			target = sess.Key()
			break
		}
	}
	if target.SessionID == "" {
		t.Fatal("missing target")
	}
	r := &transcriptRow{text: myui.NewSignal("```\n[代码块示例](shoal-chat:" + target.SessionID + ")\n```\n[引用标题](shoal-chat:" + target.SessionID + ")")}
	tt := newUITester(t, func() { a.userText(r.text.Peek()) }, 500, 140)
	defer tt.Close()
	settleFrames(tt)
	// Link inside fenced code block must stay literal text, not a clickable button chip.
	if err := tt.Click("代码块示例"); err == nil {
		t.Fatal("fenced shoal-chat link should not be clickable")
	}
	if err := tt.Click("引用标题"); err != nil {
		t.Fatal(err)
	}
	if a.activeKey.Peek() != target {
		t.Fatal("link did not open source")
	}
	assertNoFloatingOwnedWrites(t, tt)
}

func TestDragChatToComposerDeleteAndUndo(t *testing.T) {
	c := matchSource{completionStub{client.NewMockClient(client.MockOptions{})}, make(chan protocol.CompletionParams, 20)}
	a := NewApp(c, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1110, 760)
	defer tt.Close()
	settleFrames(tt)
	here := a.activeKey.Peek()
	box, ok := tt.Find("Message composer")
	if !ok {
		t.Fatal("missing composer")
	}
	for _, sess := range a.sessionsByH.Peek()[here.HostID] {
		if sess.Key() == here || sess.ParentSessionID != "" || sess.Title == "" {
			continue
		}
		row, ok := tt.Find(sess.Title)
		if !ok {
			continue
		}
		tt.Drag(myui.Point{X: row.X + 5, Y: row.Y + row.H/2}, myui.Point{X: box.X + 10, Y: box.Y + 10})
		waitForUI(t, tt, time.Second, "dragged chat", func() bool { return len(a.compose.chats.Peek()) == 1 })
		if a.activeKey.Peek() != here || a.compose.chats.Peek()[0].key != sess.Key() {
			t.Fatal("drag changed session or referenced wrong source")
		}
		// Deleting the token removes it from the draft so sending would emit no link.
		tt.Key(0, myui.KeyBackspace)
		tt.Frame()
		if text, _ := prepareChats(here.HostID, a.draft.Peek(), a.compose.chats.Peek(), client.SendOptions{}); chatLink.MatchString(text) {
			t.Fatalf("deleted mention still converted to link: %q", text)
		}
		// Cmd+Z undo restores the token AND preserves the chat mention metadata for sending.
		tt.Key(myui.Cmd, myui.KeyZ)
		tt.Frame()
		if text, _ := prepareChats(here.HostID, a.draft.Peek(), a.compose.chats.Peek(), client.SendOptions{}); !strings.Contains(text, "(shoal-chat:"+sess.ID+")") {
			t.Fatalf("Cmd+Z undo lost chat mention: draft=%q text=%q", a.draft.Peek(), text)
		}
		assertNoFloatingOwnedWrites(t, tt)
		return
	}
	t.Fatal("missing sidebar source")
}

type failingCatalogClient struct {
	*recordingComposer
}

func (f failingCatalogClient) Complete(_ context.Context, _ string, p protocol.CompletionParams) ([]protocol.Completion, error) {
	if p.Trigger == "/" {
		return nil, context.DeadlineExceeded
	}
	return nil, nil
}

func TestCompletionMultilineNoMatchesDismissAndSilentPrefetch(t *testing.T) {
	rec := &recordingComposer{Client: client.NewMockClient(client.MockOptions{})}
	c := failingCatalogClient{rec}
	a := NewApp(c, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1110, 760)
	defer tt.Close()
	settleFrames(tt)
	tt.Advance(100 * time.Millisecond)
	settleFrames(tt)

	// Background / catalog prefetch error must NOT spam global error banner/toast.
	if a.bannerErr.Peek() != "" {
		t.Fatalf("background prefetch should fail silently, got error: %q", a.bannerErr.Peek())
	}

	// Multiline draft: moving cursor with KeyUp into "@nonexistent_xyz" opens "没有匹配的选项",
	// and pressing KeyDown back to line 2 dismisses it cleanly.
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Type("@nonexistent_xyz")
	tt.Key(myui.Shift, myui.KeyEnter)
	tt.Type("second line")
	tt.Frame()
	if tt.HasText("没有匹配的选项") {
		t.Fatal("popup should not be open while cursor is on second line")
	}
	tt.Key(0, myui.KeyUp)
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if !tt.HasText("没有匹配的选项") {
		t.Fatalf("expected '没有匹配的选项' popup after KeyUp onto token line, texts=%v", tt.Texts())
	}
	tt.Key(0, myui.KeyDown)
	tt.Advance(20 * time.Millisecond)
	settleFrames(tt)
	if tt.HasText("没有匹配的选项") {
		t.Fatal("'没有匹配的选项' popup remained stuck after KeyDown to next line")
	}

	// Prune cleans up savedChats and queues for deleted sessions.
	sess := a.activeSess.Peek()
	a.compose.savedChats[client.SessionKey{HostID: sess.HostID, SessionID: "gone"}] = []chatMention{{token: "@「x」"}}
	a.compose.pruneSessions(sess.HostID, map[string]bool{sess.ID: true})
	if _, exists := a.compose.savedChats[client.SessionKey{HostID: sess.HostID, SessionID: "gone"}]; exists {
		t.Fatal("pruneSessions failed to remove deleted session savedChats")
	}

	assertNoFloatingOwnedWrites(t, tt)
}

func TestComposerContextMeter(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH, Theme: ThemeLight})
	tt := newUITester(t, a.View, 1100, 800)
	defer tt.Close()
	settleFrames(tt)
	sess := a.activeSess.Peek()
	n := int64(14399)
	sess.Usage = protocol.ContextUsage{Tokens: &n, Window: 400000}
	a.activeSess.Set(sess)
	settleFrames(tt)
	if err := tt.Hover("上下文窗口"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(100 * time.Millisecond)
	if tt.HasText("4%") {
		t.Fatal("opened too early")
	}
	tt.Advance(100 * time.Millisecond)
	settleFrames(tt)
	for _, label := range []string{"4%", "14,399 / 400,000 Token", "剩余 385,601 Token"} {
		if !tt.HasExactText(label) {
			t.Fatalf("missing %q, session model %q selection %q", label, sess.Model, a.model.Peek())
		}
	}
	sess.Model = ""
	a.setActiveSession(sess)
	settleFrames(tt)
	if !tt.HasText("4%") {
		t.Fatal("missing default-model usage")
	}
	sess.Model = "remote"
	a.setActiveSession(sess)
	settleFrames(tt)
	if a.model.Peek() != "remote" || !tt.HasText("4%") {
		t.Fatal("remote model change lost usage")
	}
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)
	if tt.HasText("4%") {
		t.Fatal("hover card ignored Escape")
	}
	if err := tt.Click("上下文窗口"); err != nil {
		t.Fatal(err)
	}
	a.model.Set("other")
	settleFrames(tt)
	if !tt.HasText("此智能体尚未报告上下文用量") || tt.HasText("4%") {
		t.Fatal("stale usage")
	}
}

func TestContextUsagePartialReports(t *testing.T) {
	zero, used := int64(0), int64(101)
	for _, tc := range []struct {
		u                  protocol.ContextUsage
		primary, secondary string
	}{
		{protocol.ContextUsage{Tokens: &zero, Window: 100}, "0 / 100 Token", "剩余 100 Token"},
		{protocol.ContextUsage{Tokens: &used, Window: 100}, "101 / 100 Token", "剩余 0 Token"},
		{protocol.ContextUsage{Tokens: &used}, "已用 101 Token", "未报告上下文上限"},
		{protocol.ContextUsage{Window: 100}, "容量 100 Token", "正在等待上下文用量"},
	} {
		first, second := contextLines(tc.u, LangZH)
		if first != tc.primary || second != tc.secondary || contextFraction(tc.u) > 1 {
			t.Fatalf("%s %s", first, second)
		}
	}
}

func TestContextMeterDismissalAndDraft(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1100, 800)
	defer tt.Close()
	settleFrames(tt)
	const name = "上下文窗口"
	click := func() {
		t.Helper()
		if err := tt.Click(name); err != nil {
			t.Fatal(err)
		}
		settleFrames(tt)
	}
	const empty = "此智能体尚未报告上下文用量"
	if err := tt.Hover(name); err != nil {
		t.Fatal(err)
	}
	click()
	if !tt.HasText(empty) {
		t.Fatal("click did not open")
	}
	click()
	tt.Advance(300 * time.Millisecond)
	if tt.HasText(empty) {
		t.Fatal("timer reopened dismissed card")
	}
	if err := tt.Focus(name); err != nil {
		t.Fatal(err)
	}
	click()
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)
	if tt.HasText(empty) {
		t.Fatal("escape failed")
	}
	key := a.activeKey.Peek()
	a.activeKey.Set(client.SessionKey{})
	settleFrames(tt)
	if _, ok := tt.Find(name); ok {
		t.Fatal("draft shows meter")
	}
	a.activeKey.Set(key)
	settleFrames(tt)
	click()
	if !tt.HasText(empty) {
		t.Fatal("meter not restored")
	}
}

// A finger has no hover: lifting it ends hover right after the tap's click,
// so the card a tap opened must survive that and close on the next tap.
func TestContextMeterTouch(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{InstantStreaming: true}), Options{Lang: LangZH})
	tt := newUITester(t, a.View, 390, 844)
	defer tt.Close()
	settleFrames(tt)
	if err := tt.Click("原生界面主题与自适应布局 · claude · 待审批"); err != nil {
		t.Fatalf("open session on mobile: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "mobile session opened", func() bool {
		return a.router.Path() != "/hosts"
	})
	settleFrames(tt)
	n := int64(14399)
	sess := a.activeSess.Peek()
	sess.Usage = protocol.ContextUsage{Tokens: &n, Window: 400000}
	a.activeSess.Set(sess)
	settleFrames(tt)
	// The open card shows the same heading, so the ring is located before it opens.
	ring, ok := tt.Find("上下文窗口")
	if !ok {
		t.Fatalf("missing meter: %v", tt.Texts())
	}
	tap := func(p myui.Point) {
		t.Helper()
		tt.FingerDown(p)
		tt.FingerUp(p)
		tt.Advance(400 * time.Millisecond)
		settleFrames(tt)
	}
	shown := func() bool {
		settleFrames(tt)
		return tt.HasText("4%") && tt.HasExactText("14,399 / 400,000 Token") && tt.HasExactText("剩余 385,601 Token")
	}
	tap(ring.Center())
	if !shown() {
		t.Fatalf("tap did not open the card: %v", tt.Texts())
	}
	if r, ok := tt.Find("14,399 / 400,000 Token"); !ok || r.X < 0 || r.X+r.W > 390 || r.Y < 0 || r.Y > 844 {
		t.Fatalf("card is not within the phone window: ok=%v rect=%+v", ok, r)
	}
	tap(ring.Center())
	if tt.HasText("4%") {
		t.Fatal("second tap did not close the card")
	}
	// A finger resting on the ring opens the card as a hover would; lifting
	// it must keep the card rather than toggle it closed.
	tt.FingerDown(ring.Center())
	tt.Advance(400 * time.Millisecond)
	tt.FingerUp(ring.Center())
	if !shown() {
		t.Fatalf("slow tap closed the card: %v", tt.Texts())
	}
	model, ok := tt.Find("Model")
	if !ok {
		t.Fatal("missing model trigger")
	}
	tap(model.Center())
	if tt.HasText("4%") {
		t.Fatalf("tapping elsewhere left the card open: %v", tt.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
}

func TestUserMessageFold(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	text := strings.Repeat("完整消息\n", 9) + "结尾"
	row := newTranscriptRow(client.Item{Kind: client.ItemUserMessage, Markdown: text})
	tt := newUITester(t, func() { a.userMessageBody(row) }, 500, 400)
	defer tt.Close()
	settleFrames(tt)
	for _, label := range []string{a.str().ShowMoreLines, a.str().ShowFewerLines} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Advance(350 * time.Millisecond)
		settleFrames(tt)
	}
	if row.text.Peek() != text || row.expanded.Peek() {
		t.Fatal("fold changed message")
	}
}

func TestShellHighlightPreservesCommand(t *testing.T) {
	const command = "cd /tmp/Shoal && echo '=== 顶层条目数 ===' && ls -1A\r\nrg --files ./internal"
	var rendered strings.Builder
	for _, span := range commandSpans(command) {
		rendered.WriteString(span.Text)
	}
	if got := rendered.String(); got != strings.ReplaceAll(command, "\r\n", " ") {
		t.Fatalf("command changed %q", got)
	}
	if toolGlyph("Run") != icTerminal || toolGlyph("Bash") != icTerminal || toolGlyph("shoal_subagents_start") != icSubagent {
		t.Fatal("inconsistent tool glyphs")
	}
}

func TestNarrowConversationFooter(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	a.model.Set("GLM-5.3-Flash")
	tt := newUITester(t, func() { a.composerView(layoutDesktop, false, nil) }, 318, 400)
	defer tt.Close()
	settleFrames(tt)
	perm, p := tt.Find("Permission")
	model, m := tt.Find("Model")
	meter, c := tt.Find("上下文窗口")
	if !p || !m || !c || perm.Y != model.Y || perm.W > 32 || perm.X+perm.W+30 > model.X || model.X+model.W > meter.X+1 || meter.X+meter.W > 318 {
		t.Fatalf("permission %v model %v meter %v", perm, model, meter)
	}

	tt.ClickAt(perm.Center())
	settleFrames(tt)
	if !a.permMenuOpen.Peek() {
		t.Fatal("permission icon did not open menu")
	}
	a.permMenuOpen.Set(false)
	tt.Advance(450 * time.Millisecond)
	settleFrames(tt)
	loc, ok := tt.Find("macOS  ›  Shoal  ›  main")
	if !ok || loc.W > 32 || loc.X+loc.W > model.X {
		t.Fatalf("location icon %v", loc)
	}
	tt.ClickAt(loc.Center())
	settleFrames(tt)
	if !a.locationMenuOpen.Peek() {
		t.Fatal("location icon did not open menu")
	}
	a.locationMenuOpen.Set(false)
	tt.Advance(450 * time.Millisecond)
	settleFrames(tt)
	tt.Resize(780, 400)
	settleFrames(tt)
	perm, p = tt.Find("Permission")
	model, m = tt.Find("Model")
	if !p || !m || perm.Y != model.Y || perm.W <= 32 || perm.X+perm.W >= model.X {
		t.Fatalf("wide footer did not return to one row: %v %v", perm, model)
	}
}

// assertIconFooter checks that the permission and location controls are icon-only and
// share one row with the model name and the context meter, all inside width.
func assertIconFooter(t *testing.T, tt *myui.Tester, width float32) {
	t.Helper()
	perm, p := tt.Find("Permission")
	loc, l := tt.Find("macOS  ›  Shoal  ›  main")
	model, m := tt.Find("Model")
	meter, c := tt.Find("上下文窗口")
	mid := func(r myui.Rect) float32 { return r.Y + r.H/2 }
	if !p || !l || !m || !c || perm.W > 32 || loc.W > 32 || perm.X+perm.W > loc.X || loc.X+loc.W > model.X ||
		model.X+model.W > meter.X+1 || meter.X+meter.W > width ||
		math.Abs(float64(mid(perm)-mid(model))) > 1 || math.Abs(float64(mid(loc)-mid(model))) > 1 || math.Abs(float64(mid(meter)-mid(model))) > 1 {
		t.Fatalf("permission %v location %v model %v meter %v", perm, loc, model, meter)
	}
	if tt.HasExactText("需审批") {
		t.Fatalf("permission control fell back to its text label: %v", tt.Texts())
	}
}

// The phone layout follows the width rule of the wider layouts: the permission and location
// controls collapse to icons once the footer cannot hold their labels beside the model name,
// so the bar stays on one row at every phone width instead of wrapping.
func TestPhoneLayoutConversationFooter(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	a.model.Set("GLM-5.3-Flash")
	tt := newUITester(t, func() { a.composerView(layoutMobile, false, nil) }, 500, 700)
	defer tt.Close()
	settleFrames(tt)
	perm, p := tt.Find("Permission")
	loc, l := tt.Find("macOS  ›  Shoal  ›  main")
	model, m := tt.Find("Model")
	meter, c := tt.Find("上下文窗口")
	if !p || !l || !m || !c || perm.W <= 32 || loc.W <= 32 || !tt.HasExactText("需审批") ||
		perm.X+perm.W > loc.X || loc.X+loc.W > model.X || model.X+model.W > meter.X+1 || meter.X+meter.W > 500 || perm.Y != model.Y {
		t.Fatalf("labels did not fit on one row: permission %v location %v model %v meter %v", perm, loc, model, meter)
	}
	for _, width := range []float32{390, 320} {
		tt.Resize(width, 700)
		settleFrames(tt)
		assertIconFooter(t, tt, width)
		if !tt.HasExactText("GLM-5.3-Flash") {
			t.Fatalf("model name hidden at %v: %v", width, tt.Texts())
		}
	}
	perm, _ = tt.Find("Permission")
	tt.ClickAt(perm.Center())
	settleFrames(tt)
	if !a.permMenuOpen.Peek() {
		t.Fatal("permission icon did not open menu")
	}
	a.permMenuOpen.Set(false)
	tt.Advance(450 * time.Millisecond)
	settleFrames(tt)
	loc, _ = tt.Find("macOS  ›  Shoal  ›  main")
	tt.ClickAt(loc.Center())
	settleFrames(tt)
	if !a.locationMenuOpen.Peek() {
		t.Fatal("location icon did not open menu")
	}
	a.locationMenuOpen.Set(false)
	tt.Advance(450 * time.Millisecond)
	settleFrames(tt)
}

// Attachments are classified by content so any format can be sent: pictures feed the
// provider's image input and everything else is a file.
func TestReadAttachmentFiles(t *testing.T) {
	var workbook bytes.Buffer
	zw := zip.NewWriter(&workbook)
	part, err := zw.Create("[Content_Types].xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte(`<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"/>`)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	var pic bytes.Buffer
	if err := png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	utf16Text := []byte{0xFF, 0xFE}
	for _, u := range utf16.Encode([]rune("标题,数量\n报表,1\n")) {
		utf16Text = append(utf16Text, byte(u), byte(u>>8))
	}
	pdf := []byte("%PDF-1.7\n%\xff\xfe\x00\n1 0 obj<</Type/Catalog>>endobj\n%%EOF\n")

	dir := t.TempDir()
	samples := []struct {
		name string
		data []byte
		mime string
	}{
		{"文档.PDF", pdf, protocol.FileMIME},
		{"报表.xlsx", workbook.Bytes(), protocol.FileMIME},
		{"notes.txt", utf16Text, protocol.FileMIME},
		{"README.md", []byte("# 标题\n\n正文\n"), protocol.FileMIME},
		{"pic.png", pic.Bytes(), "image/png"},
	}
	paths := make([]string, len(samples))
	for i, s := range samples {
		paths[i] = filepath.Join(dir, s.name)
		if err := os.WriteFile(paths[i], s.data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	files, err := readAttachmentFiles(paths)
	if err != nil {
		t.Fatal(err)
	}
	if err := protocol.ValidateAttachments(files); err != nil {
		t.Fatal(err)
	}
	for i, want := range samples {
		if files[i].Name != want.name || files[i].MIME != want.mime || !bytes.Equal(files[i].Data, want.data) {
			t.Fatalf("%s read as %s, want %s with unchanged bytes", want.name, files[i].MIME, want.mime)
		}
	}
}

type escapeCancelClient struct {
	*panelTester
	cancels chan client.SessionKey
}

func (c *escapeCancelClient) CancelTurn(ctx context.Context, key client.SessionKey) error {
	c.cancels <- key
	return c.panelTester.CancelTurn(ctx, key)
}

func TestComposerEscapeCancelsRunningTurn(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	c := &escapeCancelClient{
		panelTester: newPanelTester(mock),
		cancels:     make(chan client.SessionKey, 8),
	}
	prefs := client.DefaultAppPrefs()
	prefs.RestoreOnCancel = true
	app := NewApp(c, Options{
		Lang:        LangZH,
		GetAppPrefs: func() client.AppPrefs { return prefs },
	})
	tt := newUITester(t, app.View, 1180, 800)
	defer tt.Close()
	settleFrames(tt)

	focusComposer := func() {
		t.Helper()
		if err := tt.Focus("Message composer"); err != nil {
			t.Fatalf("focus composer: %v", err)
		}
		settleFrames(tt)
	}
	assertNoCancel := func(step string) {
		t.Helper()
		settleFrames(tt)
		select {
		case got := <-c.cancels:
			t.Fatalf("%s: unexpected CancelTurn(%v)", step, got)
		default:
		}
	}
	waitCancel := func(step string, want client.SessionKey) {
		t.Helper()
		var got client.SessionKey
		var ok bool
		waitForUI(t, tt, 2*time.Second, step, func() bool {
			select {
			case got = <-c.cancels:
				ok = true
				return true
			default:
				return false
			}
		})
		settleFrames(tt)
		if !ok || got != want {
			t.Fatalf("%s: CancelTurn key = %v, want %v", step, got, want)
		}
		assertNoCancel(step + " extra call")
	}

	// 1. Idle session: Escape does nothing.
	sess := app.activeSess.Peek()
	sess.State = client.SessionIdle
	app.setActiveSession(sess)
	settleFrames(tt)
	focusComposer()
	tt.Key(0, myui.KeyEscape)
	assertNoCancel("idle session")

	// Switch session to running with a user prompt to verify RestoreOnCancel too.
	sess = app.activeSess.Peek()
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "turn-esc"
	app.setActiveSession(sess)
	app.setTranscriptRows([]*transcriptRow{
		newTranscriptRow(client.Item{ID: "u-esc", TurnID: "turn-esc", Kind: client.ItemUserMessage, Markdown: "上一条提示词"}),
	})
	settleFrames(tt)

	// 2. Modified or auto-repeated Escape keys are ignored.
	focusComposer()
	for _, mods := range []myui.Modifiers{myui.Shift, myui.Cmd, myui.Ctrl, myui.Alt, myui.Cmd | myui.Shift} {
		tt.Key(mods, myui.KeyEscape)
		assertNoCancel(fmt.Sprintf("modified escape mods=%v", mods))
	}
	tt.KeyRepeat(0, myui.KeyEscape)
	assertNoCancel("repeat escape")

	// 3. Focus on another control inside the composer card does not trigger cancel.
	if err := tt.Focus(app.str().Stop); err != nil {
		t.Fatalf("focus stop button: %v", err)
	}
	settleFrames(tt)
	if tt.Focused("Message composer") || !tt.Focused(app.str().Stop) {
		t.Fatal("expected focus to move from composer textarea to stop button")
	}
	tt.Key(0, myui.KeyEscape)
	assertNoCancel("non-textarea focus in composer card")

	// 4. Completion menus (/, @, $) consume Escape without canceling, including a held-key repeat right after closing.
	focusComposer()
	for _, tc := range []struct {
		name   string
		input  string
		expect string
	}{
		{"slash", "/mod", "/model"},
		{"mention", "@", "附件"},
		{"skill", "$", "没有匹配的选项"},
	} {
		app.draft.Set("")
		settleFrames(tt)
		tt.Type(tc.input)
		settleFrames(tt)
		if tc.expect != "" && !tt.HasExactText(tc.expect) {
			t.Fatalf("%s completion menu did not open for %q", tc.name, tc.input)
		}
		tt.Key(0, myui.KeyEscape)
		tt.Frame()
		if tc.expect != "" && tt.HasExactText(tc.expect) {
			t.Fatalf("%s completion menu stayed open after Escape", tc.name)
		}
		if app.draft.Peek() != tc.input {
			t.Fatalf("%s draft changed after Escape: got %q want %q", tc.name, app.draft.Peek(), tc.input)
		}
		assertNoCancel(tc.name + " completion menu escape")
		tt.KeyRepeat(0, myui.KeyEscape)
		assertNoCancel(tc.name + " repeat escape right after menu closed")
	}

	// 5. IME composition active or just ended (macOS unmarkText followed immediately
	// by doCommandBySelector: re-dispatching Escape): Escape does not cancel the turn.
	app.draft.Set("")
	settleFrames(tt)
	tt.Compose("ni", 2)
	tt.Key(0, myui.KeyEscape)
	assertNoCancel("IME composing escape")
	tt.Compose("", 0)
	tt.Key(0, myui.KeyEscape)
	assertNoCancel("IME immediate post-unmark Escape")
	// After composition ends without a re-dispatched Escape, the guard expires so a later Escape works.
	tt.Compose("ni", 2)
	tt.Compose("", 0)
	tt.Advance(imeEscapeGuardWindow + 10*time.Millisecond)
	settleFrames(tt)

	// 6. Overlay prompt/menu open while composer still holds focus: Escape dismisses overlay first.
	app.projectTrustAsk.Set(projectTrustAsk{HostID: sess.HostID, WorkspaceID: sess.WorkspaceID, Name: "Shoal"})
	settleFrames(tt)
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)
	if app.projectTrustAsk.Peek() != (projectTrustAsk{}) {
		t.Fatal("expected Escape to dismiss projectTrustAsk")
	}
	assertNoCancel("projectTrustAsk open")

	app.modelMenuOpen.Set(true)
	settleFrames(tt)
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)
	if app.modelMenuOpen.Peek() {
		t.Fatal("expected Escape to dismiss modelMenuOpen")
	}
	assertNoCancel("modelMenuOpen open")

	// 7. Running session, composer focused, no menu open: Escape calls cancelTurn once and restores last prompt.
	focusComposer()
	app.draft.Set("")
	settleFrames(tt)
	tt.Key(0, myui.KeyEscape)
	waitCancel("running composer escape", sess.Key())
	if got := app.draft.Peek(); got != "上一条提示词" {
		t.Fatalf("expected RestoreOnCancel to restore prompt, got %q", got)
	}

	// 8. Re-dispatched post-unmark Escape is consumed once, so a deliberate second Escape cancels immediately.
	sess = app.activeSess.Peek()
	sess.State = client.SessionRunning
	sess.ActiveTurnID = "turn-esc-2"
	app.setActiveSession(sess)
	app.draft.Set("")
	focusComposer()
	tt.Compose("ni", 2)
	tt.Compose("", 0)
	tt.Key(0, myui.KeyEscape)
	tt.Key(0, myui.KeyEscape)
	waitCancel("second escape after IME cancel", sess.Key())
}

func TestSideChatComposerEscapeCancelsRunningTurn(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	c := &escapeCancelClient{
		panelTester: newPanelTester(mock),
		cancels:     make(chan client.SessionKey, 8),
	}
	app := NewApp(c, Options{Lang: LangZH})
	tt := newUITester(t, app.View, 1360, 820)
	defer tt.Close()
	settleFrames(tt)

	mainKey := app.activeKey.Peek()
	wsID := app.activeSess.Peek().WorkspaceID
	side, err := c.CreateSessionAt(context.Background(), mainKey.HostID, wsID, client.ProviderCodex, "gpt-5.3-codex", client.SessionLocation{SideParentSessionID: mainKey.SessionID})
	if err != nil {
		t.Fatalf("CreateSessionAt side: %v", err)
	}
	if !app.openChildInPanel(side.Key()) {
		t.Fatal("expected openChildInPanel side")
	}
	settlePanelAnim(tt)

	st := app.panelSessionFor("sess|" + mainKey.HostID + "|" + mainKey.SessionID)
	tab := st.findSideChat(side.ID)
	if tab == nil || tab.conversation == nil || tab.conversation.lane == nil {
		t.Fatal("expected mounted side chat tab with conversationLane")
	}
	laneApp := tab.conversation
	waitForUI(t, tt, 2*time.Second, "side chat lane ready", func() bool {
		return laneApp.lane.ready.Peek() && laneApp.composerEl != nil && laneApp.composerEl.Valid()
	})
	settleFrames(tt)

	// Main session is running while side chat is idle: Escape in side chat composer must not cancel main session.
	mainSess := app.activeSess.Peek()
	mainSess.State = client.SessionRunning
	mainSess.ActiveTurnID = "turn-main"
	app.setActiveSession(mainSess)
	sideSess := laneApp.activeSess.Peek()
	sideSess.State = client.SessionIdle
	laneApp.setActiveSession(sideSess)
	laneApp.composerEl.Focus()
	settleFrames(tt)
	if !laneApp.composerEl.Focused() {
		t.Fatal("expected side chat composer to be focused")
	}
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)
	select {
	case got := <-c.cancels:
		t.Fatalf("unexpected CancelTurn(%v) when side chat is idle", got)
	default:
	}

	// Side chat running with its composer focused: Escape cancels the side chat turn once.
	sideSess = laneApp.activeSess.Peek()
	sideSess.State = client.SessionRunning
	sideSess.ActiveTurnID = "turn-side"
	laneApp.setActiveSession(sideSess)
	laneApp.composerEl.Focus()
	settleFrames(tt)

	tt.Key(0, myui.KeyEscape)
	var got client.SessionKey
	waitForUI(t, tt, 2*time.Second, "side chat escape cancel", func() bool {
		select {
		case got = <-c.cancels:
			return true
		default:
			return false
		}
	})
	settleFrames(tt)
	if got != side.Key() {
		t.Fatalf("side chat CancelTurn key = %v, want %v", got, side.Key())
	}
	select {
	case extra := <-c.cancels:
		t.Fatalf("unexpected extra CancelTurn(%v)", extra)
	default:
	}
}

type countingAtCompletionStub struct {
	client.Client
	mu      sync.Mutex
	calls   []protocol.CompletionParams
	atCount atomic.Int64
	fn      func(p protocol.CompletionParams, callNum int64) ([]protocol.Completion, error)
}

func (c *countingAtCompletionStub) Complete(_ context.Context, _ string, p protocol.CompletionParams) ([]protocol.Completion, error) {
	if p.Trigger != "@" {
		return nil, nil
	}
	n := c.atCount.Add(1)
	c.mu.Lock()
	c.calls = append(c.calls, p)
	c.mu.Unlock()
	return c.fn(p, n)
}

func TestComposerAtCompletionLocalFilterZeroRPCAndNoFlicker(t *testing.T) {
	stub := &countingAtCompletionStub{
		Client: client.NewMockClient(client.MockOptions{}),
		fn: func(_ protocol.CompletionParams, _ int64) ([]protocol.Completion, error) {
			return []protocol.Completion{
				{Value: "src/alpha.go"},
				{Value: "src/alpha_test.go"},
				{Value: "src/beta.go"},
			}, nil
		},
	}
	a := NewApp(stub, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1050, 760)
	defer tt.Close()
	settleFrames(tt)
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}

	tt.Type("@src")
	tt.Frame()
	tt.Advance(160 * time.Millisecond)
	waitForUI(t, tt, time.Second, "initial @src completions", func() bool {
		return tt.HasText("@src/alpha.go") && tt.HasText("@src/beta.go")
	})
	if got := stub.atCount.Load(); got != 1 {
		t.Fatalf("initial @src RPC count = %d, want 1", got)
	}

	// Narrowing a non-truncated (<100) result set must filter locally with 0 extra RPCs and no flicker.
	tt.Type("/alpha")
	tt.Frame()
	if !tt.HasText("@src/alpha.go") || !tt.HasText("@src/alpha_test.go") || tt.HasText("@src/beta.go") {
		t.Fatalf("local filter did not update immediately without flicker: texts=%v", tt.Texts())
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if got := stub.atCount.Load(); got != 1 {
		t.Fatalf("refining non-truncated @src/alpha triggered extra RPCs: count=%d, want 1", got)
	}

	// Case-insensitive refinement must also stay local with 0 extra RPCs.
	tt.Type("_TEST")
	tt.Frame()
	if !tt.HasText("@src/alpha_test.go") || tt.HasText("@src/alpha.go") {
		t.Fatalf("case-insensitive local filter failed: texts=%v", tt.Texts())
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if got := stub.atCount.Load(); got != 1 {
		t.Fatalf("case-insensitive refinement triggered extra RPCs: count=%d, want 1", got)
	}
}

func TestComposerAtCompletionTruncatedRequeriesWithoutFlicker(t *testing.T) {
	secondStarted := make(chan struct{}, 1)
	releaseSecond := make(chan struct{})
	hundred := make([]protocol.Completion, 100)
	for i := range hundred {
		hundred[i] = protocol.Completion{Value: fmt.Sprintf("file_%03d.go", i)}
	}
	stub := &countingAtCompletionStub{
		Client: client.NewMockClient(client.MockOptions{}),
		fn: func(_ protocol.CompletionParams, callNum int64) ([]protocol.Completion, error) {
			if callNum == 1 {
				return hundred, nil
			}
			select {
			case secondStarted <- struct{}{}:
			default:
			}
			<-releaseSecond
			return []protocol.Completion{
				{Value: "file_099.go"},
				{Value: "file_09_extra.go"},
			}, nil
		},
	}
	a := NewApp(stub, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1050, 760)
	defer tt.Close()
	settleFrames(tt)
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}

	tt.Type("@f")
	tt.Frame()
	tt.Advance(160 * time.Millisecond)
	waitForUI(t, tt, time.Second, "initial truncated @f completions", func() bool {
		return tt.HasText("@file_000.go")
	})
	if got := stub.atCount.Load(); got != 1 {
		t.Fatalf("initial @f RPC count = %d, want 1", got)
	}

	// Further typing after a 100-item truncated result must trigger a backend re-query,
	// while keeping the existing locally-matched items visible (no blank flicker) until it returns.
	tt.Type("ile_09")
	tt.Frame()
	if !tt.HasText("@file_090.go") {
		t.Fatalf("existing matches cleared before re-query returned (flicker): texts=%v", tt.Texts())
	}
	tt.Advance(160 * time.Millisecond)
	tt.Frame()
	select {
	case <-secondStarted:
	case <-time.After(time.Second):
		t.Fatal("truncated @ result did not trigger backend re-query on further typing")
	}
	if !tt.HasText("@file_090.go") {
		t.Fatalf("existing matches cleared while re-query was in-flight: texts=%v", tt.Texts())
	}

	close(releaseSecond)
	waitForUI(t, tt, time.Second, "re-queried @file_09 completions", func() bool {
		return tt.HasText("@file_09_extra.go")
	})
	if got := stub.atCount.Load(); got != 2 {
		t.Fatalf("post-requery RPC count = %d, want 2", got)
	}

	// Now that the latest response is non-truncated (2 < 100), further refinement must not RPC.
	tt.Type("_extra")
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if !tt.HasText("@file_09_extra.go") || stub.atCount.Load() != 2 {
		t.Fatalf("non-truncated follow-up triggered extra RPC: count=%d texts=%v", stub.atCount.Load(), tt.Texts())
	}
}

func TestComposerAtCompletionIgnoresSupersededError(t *testing.T) {
	var called atomic.Int64
	stub := &countingAtCompletionStub{
		Client: client.NewMockClient(client.MockOptions{}),
		fn: func(_ protocol.CompletionParams, _ int64) ([]protocol.Completion, error) {
			called.Add(1)
			return nil, client.ErrRequestSuperseded
		},
	}
	a := NewApp(stub, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1050, 760)
	defer tt.Close()
	settleFrames(tt)
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}

	tt.Type("@src")
	tt.Frame()
	tt.Advance(160 * time.Millisecond)
	waitForUI(t, tt, time.Second, "superseded @src RPC", func() bool {
		return called.Load() == 1
	})
	settleFrames(tt)
	if got := a.bannerErr.Peek(); got != "" {
		t.Fatalf("ErrRequestSuperseded surfaced as bannerErr = %q, want empty", got)
	}
}

type mobileOfflineRecoveryClient struct {
	client.Client

	mu           sync.Mutex
	hostID       string
	connState    client.ConnState
	observedCert string

	reconnectCalls chan string
	resetCalls     chan string
}

func (c *mobileOfflineRecoveryClient) setHostState(state client.ConnState, observedCert string) {
	c.mu.Lock()
	c.connState = state
	c.observedCert = observedCert
	c.mu.Unlock()
}

func (c *mobileOfflineRecoveryClient) Hosts() []client.Host {
	hosts := c.Client.Hosts()
	c.mu.Lock()
	id, st, cert := c.hostID, c.connState, c.observedCert
	c.mu.Unlock()
	for i := range hosts {
		if hosts[i].ID == id {
			hosts[i].ConnState = st
			hosts[i].ObservedCertFingerprint = cert
		}
	}
	return hosts
}

func (c *mobileOfflineRecoveryClient) ReconnectHost(_ context.Context, hostID string) error {
	c.reconnectCalls <- hostID
	return nil
}

func (c *mobileOfflineRecoveryClient) ResetHostIdentity(hostID string) {
	c.resetCalls <- hostID
}

func assertMobileOfflineFooterRow(t *testing.T, tt *myui.Tester, width float32, actionLabel string, expectModelLabel bool) myui.Rect {
	t.Helper()
	perm, p := tt.Find("Permission")
	loc, l := tt.Find("macOS  ›  Shoal  ›  main")
	act, aOK := tt.Find(actionLabel)
	model, m := tt.Find("Model")
	meter, c := tt.Find("上下文窗口")
	mid := func(r myui.Rect) float32 { return r.Y + r.H/2 }
	if !p || !l || !aOK || !m || !c {
		t.Fatalf("width=%v missing footer control: perm=%v(%v) loc=%v(%v) action=%q:%v(%v) model=%v(%v) meter=%v(%v) texts=%v",
			width, p, perm, l, loc, actionLabel, aOK, act, m, model, c, meter, tt.Texts())
	}
	if act.H < 43.5 || act.H > 44.5 {
		t.Fatalf("width=%v action %q height = %v, want 44 DIP", width, actionLabel, act.H)
	}
	if perm.X+perm.W > loc.X+1 || loc.X+loc.W > act.X+1 || act.X+act.W > model.X+1 ||
		model.X+model.W > meter.X+1 || meter.X+meter.W > width+1 ||
		math.Abs(float64(mid(perm)-mid(act))) > 1 || math.Abs(float64(mid(loc)-mid(act))) > 1 ||
		math.Abs(float64(mid(model)-mid(act))) > 1 || math.Abs(float64(mid(meter)-mid(act))) > 1 {
		t.Fatalf("width=%v footer overlap/wrap/overflow: perm=%v loc=%v act=%v model=%v meter=%v",
			width, perm, loc, act, model, meter)
	}
	if expectModelLabel {
		if !tt.HasExactText("GLM-5.3-Flash") {
			t.Fatalf("width=%v expected model label visible, texts=%v", width, tt.Texts())
		}
	} else {
		if model.W > 36 || tt.HasExactText("GLM-5.3-Flash") {
			t.Fatalf("width=%v expected model collapsed to icon while offline, model=%v texts=%v", width, model, tt.Texts())
		}
	}
	return act
}

func TestMobileComposerOfflineRecovery(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	hostID := mc.Hosts()[0].ID
	stub := &mobileOfflineRecoveryClient{
		Client:         mc,
		hostID:         hostID,
		connState:      client.ConnOffline,
		reconnectCalls: make(chan string, 4),
		resetCalls:     make(chan string, 4),
	}
	a := NewApp(stub, Options{Lang: LangZH})
	a.model.Set("GLM-5.3-Flash")
	tt := newUITester(t, func() {
		a.ctx = myui.Current()
		a.composerView(layoutMobile, false, nil)
	}, 500, 700)
	defer tt.Close()
	settleFrames(tt)

	// 1. ConnOffline: 500 / 390 / 320 DIP layout + click triggers ReconnectHost.
	for _, width := range []float32{500, 390, 320} {
		tt.Resize(width, 700)
		settleFrames(tt)
		assertMobileOfflineFooterRow(t, tt, width, "重新连接", width >= 420)
	}
	if err := tt.Click("重新连接"); err != nil {
		t.Fatalf("click 重新连接 failed: %v", err)
	}
	select {
	case got := <-stub.reconnectCalls:
		if got != hostID {
			t.Fatalf("ReconnectHost hostID = %q, want %q", got, hostID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ReconnectHost on ConnOffline")
	}
	settleFrames(tt)

	// 2. ConnAuthFailed: 500 / 390 / 320 DIP layout + click triggers repairHost (ResetHostIdentity + ReconnectHost).
	stub.setHostState(client.ConnAuthFailed, "")
	a.refreshDirectory()
	for _, width := range []float32{500, 390, 320} {
		tt.Resize(width, 700)
		settleFrames(tt)
		assertMobileOfflineFooterRow(t, tt, width, "重新配对", width >= 420)
	}
	if err := tt.Click("重新配对"); err != nil {
		t.Fatalf("click 重新配对 failed: %v", err)
	}
	select {
	case got := <-stub.resetCalls:
		if got != hostID {
			t.Fatalf("ResetHostIdentity hostID = %q, want %q", got, hostID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ResetHostIdentity on ConnAuthFailed")
	}
	select {
	case got := <-stub.reconnectCalls:
		if got != hostID {
			t.Fatalf("ReconnectHost hostID = %q, want %q", got, hostID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ReconnectHost after ResetHostIdentity")
	}
	settleFrames(tt)

	// 3. ConnTLSFailed with observed fingerprint: 500 / 390 / 320 DIP layout + click opens mobile host settings.
	stub.setHostState(client.ConnTLSFailed, "sha256:"+strings.Repeat("ab", 32))
	a.refreshDirectory()
	a.settingsSection.Set(settingsSecAppearance)
	a.mobileSettings.Set(false)
	a.settingsOpen.Set(false)
	for _, width := range []float32{500, 390, 320} {
		tt.Resize(width, 700)
		settleFrames(tt)
		assertMobileOfflineFooterRow(t, tt, width, "核对新证书", width >= 420)
	}
	if err := tt.Click("核对新证书"); err != nil {
		t.Fatalf("click 核对新证书 failed: %v", err)
	}
	settleFrames(tt)
	if !a.mobileSettings.Peek() || a.settingsOpen.Peek() || a.settingsSection.Peek() != settingsSecHosts {
		t.Fatalf("TLS recovery did not open mobile host settings: mobile=%v desktop=%v section=%d",
			a.mobileSettings.Peek(), a.settingsOpen.Peek(), a.settingsSection.Peek())
	}

	// 4. ConnReconnecting: disabled state at 500 / 390 / 320 DIP, clicking must not trigger ReconnectHost.
	stub.setHostState(client.ConnReconnecting, "")
	a.refreshDirectory()
	for _, width := range []float32{500, 390, 320} {
		tt.Resize(width, 700)
		settleFrames(tt)
		act := assertMobileOfflineFooterRow(t, tt, width, "重新连接", width >= 420)
		if !tt.HasExactText("重连中") {
			t.Fatalf("width=%v expected 重连中 label while reconnecting, texts=%v", width, tt.Texts())
		}
		tt.ClickAt(act.Center())
		settleFrames(tt)
	}
	select {
	case got := <-stub.reconnectCalls:
		t.Fatalf("disabled ConnReconnecting button unexpectedly triggered ReconnectHost(%q)", got)
	case <-time.After(150 * time.Millisecond):
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
}

func TestMobileDraftRouteShowsOfflineRecoveryAction(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	hostID := mc.Hosts()[0].ID
	stub := &mobileOfflineRecoveryClient{
		Client:         mc,
		hostID:         hostID,
		connState:      client.ConnOffline,
		reconnectCalls: make(chan string, 2),
		resetCalls:     make(chan string, 2),
	}
	a := NewApp(stub, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 390, 844)
	defer tt.Close()
	settleFrames(tt)

	wsID := mc.Workspaces(hostID)[0].ID
	a.beginDraft(a.hostByIDPeek(hostID), wsID, true)
	settleFrames(tt)

	act, ok := tt.Find("重新连接")
	if !ok {
		t.Fatalf("/draft route missing offline recovery button: texts=%v", tt.Texts())
	}
	if act.H < 43.5 || act.H > 44.5 || act.X+act.W > 390.5 {
		t.Fatalf("/draft offline button geometry = %+v, want H=44 within 390 DIP", act)
	}
	if err := tt.Click("重新连接"); err != nil {
		t.Fatalf("click 重新连接 on /draft failed: %v", err)
	}
	select {
	case got := <-stub.reconnectCalls:
		if got != hostID {
			t.Fatalf("ReconnectHost hostID = %q, want %q", got, hostID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ReconnectHost on mobile /draft")
	}
	settleFrames(tt)

	stub.setHostState(client.ConnTLSFailed, "sha256:"+strings.Repeat("cd", 32))
	a.refreshDirectory()
	settleFrames(tt)
	a.settingsSection.Set(settingsSecAppearance)
	a.mobileSettings.Set(false)
	if err := tt.Click("核对新证书"); err != nil {
		t.Fatalf("click 核对新证书 on /draft failed: %v", err)
	}
	settleFrames(tt)
	if !a.mobileSettings.Peek() || a.settingsSection.Peek() != settingsSecHosts {
		t.Fatalf("/draft TLS recovery did not open mobile host settings: mobile=%v section=%d",
			a.mobileSettings.Peek(), a.settingsSection.Peek())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
}
