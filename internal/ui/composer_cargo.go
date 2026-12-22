package ui

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	myui "github.com/egoist/mygo/ui"
	"github.com/google/uuid"
)

type sendRequest struct {
	id          string
	fingerprint [32]byte
}

func sendFingerprint(text string, opts client.SendOptions) [32]byte {
	h := sha256.New()
	writePart := func(value []byte) {
		var size [8]byte
		binary.LittleEndian.PutUint64(size[:], uint64(len(value)))
		_, _ = h.Write(size[:])
		_, _ = h.Write(value)
	}
	writePart([]byte(strings.TrimSpace(text)))
	writePart([]byte(opts.Provider))
	writePart([]byte(opts.Model))
	writePart([]byte(opts.PermissionMode))
	writePart([]byte(opts.ReasoningEffort))
	var count [8]byte
	binary.LittleEndian.PutUint64(count[:], uint64(len(opts.Attachments)))
	_, _ = h.Write(count[:])
	for _, file := range opts.Attachments {
		writePart([]byte(file.Name))
		writePart([]byte(file.MIME))
		writePart(file.Data)
	}
	var fingerprint [32]byte
	copy(fingerprint[:], h.Sum(nil))
	return fingerprint
}

type queuedMessage struct {
	id    uint64
	chats []chatMention
	text  string
	opts  client.SendOptions
}

// queueWait is how the head of a session's queue waits to go out.
type queueWait uint8

const (
	queueHeld         queueWait = iota // nothing sends the head on its own: it is in flight, or its send failed
	queueAfterTurn                     // the head follows the current turn
	queueInterrupting                  // a "Send now" cancel is in flight; whatever is queued goes out at the turn boundary it brings
)

type composerShared struct {
	pictures      *myui.Signal[[]*sentPictures]
	queues        map[client.SessionKey][]queuedMessage
	revision      *myui.Signal[int]
	waiting       map[client.SessionKey]queueWait
	sending       map[client.SessionKey]string
	retrySends    map[client.SessionKey]sendRequest
	pendingGitHub map[client.SessionKey]string
	nextQID       uint64
	thumbCache    map[thumbKey]*myui.Bitmap
}

// thumbKey identifies a decoded picture by its bytes and the longer side its
// bitmap was bounded to, 0 for the whole picture.
type thumbKey struct {
	sum     [32]byte
	maxSide int
}

type composerState struct {
	*composerShared
	chats         *myui.Signal[[]chatMention]
	savedChats    map[client.SessionKey][]chatMention
	files         *myui.Signal[[]protocol.Attachment]
	saved         map[client.SessionKey][]protocol.Attachment
	savedText     map[client.SessionKey]string
	draftRevision *myui.Signal[int]
}

func newComposerState() composerState {
	return composerState{
		composerShared: &composerShared{
			pictures:      myui.NewSignalFunc[[]*sentPictures](nil, nil),
			queues:        make(map[client.SessionKey][]queuedMessage),
			revision:      myui.NewSignal(0),
			waiting:       make(map[client.SessionKey]queueWait),
			sending:       make(map[client.SessionKey]string),
			retrySends:    make(map[client.SessionKey]sendRequest),
			pendingGitHub: make(map[client.SessionKey]string),
			thumbCache:    make(map[thumbKey]*myui.Bitmap),
		},
		chats:         myui.NewSignalFunc[[]chatMention](nil, nil),
		savedChats:    make(map[client.SessionKey][]chatMention),
		files:         myui.NewSignalFunc[[]protocol.Attachment](nil, nil),
		saved:         make(map[client.SessionKey][]protocol.Attachment),
		savedText:     make(map[client.SessionKey]string),
		draftRevision: myui.NewSignal(0),
	}
}

func (c *composerState) shareWith(other *composerState) {
	c.composerShared = other.composerShared
}

func (c *composerState) requestID(key client.SessionKey, text string, opts client.SendOptions) string {
	fingerprint := sendFingerprint(text, opts)
	if opts.RequestID != "" {
		c.retrySends[key] = sendRequest{id: opts.RequestID, fingerprint: fingerprint}
		return opts.RequestID
	}
	if previous, ok := c.retrySends[key]; ok && previous.fingerprint == fingerprint {
		return previous.id
	}
	id := "req-" + uuid.NewString()
	c.retrySends[key] = sendRequest{id: id, fingerprint: fingerprint}
	return id
}

func (c *composerState) finishRequest(key client.SessionKey, requestID string, err error) {
	if err != nil {
		return
	}
	if previous, ok := c.retrySends[key]; ok && previous.id == requestID {
		delete(c.retrySends, key)
	}
}

func (c *composerState) isSending(key client.SessionKey) bool {
	return c.sending[key] != ""
}

// inFlight reports whether m is the queued message whose send the Engine has not
// accepted yet; it leaves the queue only once that send does.
func (c *composerState) inFlight(key client.SessionKey, m queuedMessage) bool {
	return m.opts.RequestID != "" && c.sending[key] == m.opts.RequestID
}

func (c *composerState) nextQueueID() uint64 {
	c.nextQID++
	return c.nextQID
}

func (c *composerState) bumpDraftRevision() {
	c.draftRevision.Set(c.draftRevision.Peek() + 1)
}

func (c *composerState) setSavedText(key client.SessionKey, text string) {
	if key.SessionID == "" {
		return
	}
	if prev, ok := c.savedText[key]; ok && prev == text {
		return
	}
	c.savedText[key] = text
	c.bumpDraftRevision()
}

func (c *composerState) switchDraft(prev, next client.SessionKey) {
	if prev == next && prev.SessionID != "" {
		return
	}
	changed := false
	if prev.SessionID != "" {
		if chats := c.chats.Peek(); len(chats) > 0 {
			c.savedChats[prev] = chats
			changed = true
		} else if _, ok := c.savedChats[prev]; ok {
			delete(c.savedChats, prev)
			changed = true
		}
		if files := c.files.Peek(); len(files) > 0 {
			c.saved[prev] = files
			changed = true
		} else if _, ok := c.saved[prev]; ok {
			delete(c.saved, prev)
			changed = true
		}
	}
	if _, ok := c.savedChats[next]; ok {
		changed = true
	}
	if _, ok := c.saved[next]; ok {
		changed = true
	}
	c.chats.Set(c.savedChats[next])
	delete(c.savedChats, next)
	c.files.Set(c.saved[next])
	delete(c.saved, next)
	if changed {
		c.bumpDraftRevision()
	}
}

func (c *composerState) purgeSession(key client.SessionKey) {
	_, hadQueue := c.queues[key]
	_, hadFiles := c.saved[key]
	_, hadChats := c.savedChats[key]
	_, hadText := c.savedText[key]
	delete(c.queues, key)
	delete(c.waiting, key)
	delete(c.sending, key)
	delete(c.pendingGitHub, key)
	delete(c.retrySends, key)
	delete(c.saved, key)
	delete(c.savedChats, key)
	delete(c.savedText, key)
	c.forgetPictures(func(k client.SessionKey) bool { return k == key })
	if hadQueue {
		c.revision.Set(c.revision.Peek() + 1)
	}
	if hadFiles || hadChats || hadText {
		c.bumpDraftRevision()
	}
}

func (c *composerState) purgeHost(hostID string) {
	c.pruneSessions(hostID, nil)
}

func (c *composerState) pruneSessions(hostID string, live map[string]bool) {
	c.forgetPictures(func(k client.SessionKey) bool { return k.HostID == hostID && !live[k.SessionID] })
	changed := false
	draftChanged := false
	for k := range c.queues {
		if k.HostID == hostID && !live[k.SessionID] {
			delete(c.queues, k)
			changed = true
		}
	}
	for k := range c.waiting {
		if k.HostID == hostID && !live[k.SessionID] {
			delete(c.waiting, k)
		}
	}
	for k := range c.sending {
		if k.HostID == hostID && !live[k.SessionID] {
			delete(c.sending, k)
		}
	}
	for k := range c.pendingGitHub {
		if k.HostID == hostID && !live[k.SessionID] {
			delete(c.pendingGitHub, k)
		}
	}
	for k := range c.retrySends {
		if k.HostID == hostID && !live[k.SessionID] {
			delete(c.retrySends, k)
		}
	}
	for k := range c.saved {
		if k.HostID == hostID && !live[k.SessionID] {
			delete(c.saved, k)
			draftChanged = true
		}
	}
	for k := range c.savedChats {
		if k.HostID == hostID && !live[k.SessionID] {
			delete(c.savedChats, k)
			draftChanged = true
		}
	}
	for k := range c.savedText {
		if k.HostID == hostID && !live[k.SessionID] {
			delete(c.savedText, k)
			draftChanged = true
		}
	}
	if changed {
		c.revision.Set(c.revision.Peek() + 1)
	}
	if draftChanged {
		c.bumpDraftRevision()
	}
}

func readAttachmentFiles(paths []string) ([]protocol.Attachment, error) {
	if len(paths) > protocol.MaxAttachments {
		return nil, fmt.Errorf("too many attachments (maximum %d)", protocol.MaxAttachments)
	}
	remaining := int64(protocol.MaxAttachmentBytes)
	loaded := make([]protocol.Attachment, 0, len(paths))
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("invalid attachment: %s", filepath.Base(path))
		}
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(f, remaining+1))
		f.Close()
		if err != nil {
			return nil, err
		}
		remaining -= int64(len(data))
		if remaining < 0 {
			return nil, fmt.Errorf("attachments exceed %d MiB", protocol.MaxAttachmentBytes>>20)
		}
		// Pictures feed the provider's image input; everything else is a file the Engine
		// stages for the Agent, so no attachment needs to be text.
		mime := http.DetectContentType(data)
		if mime != "image/png" && mime != "image/jpeg" {
			mime = protocol.FileMIME
		}
		loaded = append(loaded, protocol.Attachment{Name: filepath.Base(path), MIME: mime, Data: data})
	}
	return loaded, nil
}

func (a *App) addFiles(paths []string) {
	if len(paths) == 0 {
		return
	}
	key, host, ws := a.activeKey.Peek(), a.activeHost.Peek(), a.draftWorkspaceID.Peek()
	apply := func(loaded []protocol.Attachment, err error) {
		if key != a.activeKey.Peek() || host != a.activeHost.Peek() || ws != a.draftWorkspaceID.Peek() {
			return
		}
		if err != nil {
			a.setClientErr(err)
			return
		}
		files := append(slices.Clone(a.compose.files.Peek()), loaded...)
		if err := protocol.ValidateAttachments(files); err != nil {
			a.setClientErr(err)
			return
		}
		a.compose.files.Set(files)
	}
	if a.ctx == nil {
		loaded, err := readAttachmentFiles(paths)
		apply(loaded, err)
		return
	}
	go func() {
		loaded, err := readAttachmentFiles(paths)
		a.postUI(func() { apply(loaded, err) })
	}()
}

func (a *App) pickAttachments() {
	if a.pickFiles == nil {
		return
	}
	key, host, ws := a.activeKey.Peek(), a.activeHost.Peek(), a.draftWorkspaceID.Peek()
	picker := a.pickFiles
	ctx := myui.Current()
	go func() {
		paths, err := picker()
		if err != nil || len(paths) == 0 {
			ctx.Post(func() {
				if key != a.activeKey.Peek() || host != a.activeHost.Peek() || ws != a.draftWorkspaceID.Peek() {
					return
				}
				if err != nil {
					a.setClientErr(err)
				}
			})
			return
		}
		loaded, loadErr := readAttachmentFiles(paths)
		ctx.Post(func() {
			if key != a.activeKey.Peek() || host != a.activeHost.Peek() || ws != a.draftWorkspaceID.Peek() {
				return
			}
			if loadErr != nil {
				a.setClientErr(loadErr)
				return
			}
			files := append(slices.Clone(a.compose.files.Peek()), loaded...)
			if err := protocol.ValidateAttachments(files); err != nil {
				a.setClientErr(err)
				return
			}
			a.compose.files.Set(files)
		})
	}()
}

// cachedThumb decodes data once, to a bitmap whose longer side is at most
// maxSide pixels when positive, and whole otherwise.
func (c *composerState) cachedThumb(data []byte, maxSide int) *myui.Bitmap {
	key := thumbKey{sha256.Sum256(data), maxSide}
	if bm, ok := c.thumbCache[key]; ok {
		return bm
	}
	var bm *myui.Bitmap
	var err error
	if maxSide > 0 {
		bm, err = myui.DecodeBitmapScaled(data, maxSide)
	} else {
		bm, err = myui.DecodeBitmap(data)
	}
	if err != nil {
		return nil
	}
	if len(c.thumbCache) >= 32 {
		clear(c.thumbCache)
	}
	c.thumbCache[key] = bm
	return bm
}

func (a *App) cargoView() {
	myui.Dynamic(func() {
		files := a.compose.files.Get()
		lang := a.lang.Get()
		if len(files) == 0 {
			return
		}
		myui.ScrollView().Scrollbars(false).Style(s.Width(s.Fill), s.MaxHeight(94)).Children(func() {
			myui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(8)).Children(func() {
				// The viewer moves among the composer's pictures, each known by its
				// place among them.
				var items []viewerItem
				position := make([]int, len(files))
				for i, f := range files {
					if isPicture(f) {
						position[i] = len(items)
						items = append(items, attachmentViewerItem(f, strconv.Itoa(position[i])))
					}
				}
				for i, f := range files {
					remove := func() { a.compose.files.Set(slices.Delete(slices.Clone(files), i, i+1)) }
					label := [2]string{"移除 ", "Remove "}[lang] + f.Name
					if isPicture(f) {
						if bm := a.compose.cachedThumb(f.Data, 0); bm != nil {
							myui.Box().Style(s.Width(56), s.Height(40), s.Position(s.Relative), s.Enter(s.Scale(.9), s.Opacity(0)), chatMotion).Children(func() {
								a.pictureTile(bm, f, 56, 40, items, strconv.Itoa(position[i]))
								iconBtn(icClose, label, remove).Style(s.Position(s.Absolute), s.Top(0), s.Right(0), s.Width(18), s.Height(18), s.Radius(9), s.Background(colComposerBg), s.BorderWidth(1), s.BorderColor(colHairlineFirm)).Tooltip([2]string{"移除", "Remove"}[lang])
							})
							continue
						}
					}
					attachmentChip(f.Name, chipComposer, lang, remove)
				}
			})
		})
	})
}

func (c *composerState) setQueue(key client.SessionKey, q []queuedMessage) {
	if len(q) == 0 {
		// A cancel in flight outlives the queue that asked for it: it ends at the turn boundary.
		if c.waiting[key] != queueInterrupting {
			delete(c.waiting, key)
		}
		delete(c.queues, key)
	} else {
		c.queues[key] = q
	}
	c.revision.Set(c.revision.Peek() + 1)
}

// setWaiting records how the head of key's queue waits, redrawing the queue when
// that changes.
func (c *composerState) setWaiting(key client.SessionKey, w queueWait) {
	cur, ok := c.waiting[key]
	if w == queueHeld {
		if !ok {
			return
		}
		delete(c.waiting, key)
	} else {
		if ok && cur == w {
			return
		}
		c.waiting[key] = w
	}
	c.revision.Set(c.revision.Peek() + 1)
}

// Only advance on an observed turn boundary. An idle snapshot repeated
// before the new turn starts must never dispatch the next message.
func (a *App) advanceQueue(sess client.Session) {
	key := sess.Key()
	if sess.State == client.SessionRunning || sess.State == client.SessionWaitingApproval {
		if len(a.compose.queues[key]) > 0 && a.compose.waiting[key] == queueHeld {
			a.compose.setWaiting(key, queueAfterTurn)
		}
		return
	}
	// The turn ended, by a "Send now" cancel or by itself. That cancel ends here whether
	// or not the message that asked for it is still queued.
	if a.compose.waiting[key] == queueInterrupting {
		a.compose.setWaiting(key, queueAfterTurn)
	}
	if len(a.compose.queues[key]) == 0 {
		a.compose.setWaiting(key, queueHeld)
		return
	}
	if a.compose.waiting[key] == queueHeld || a.compose.isSending(key) {
		return
	}
	a.compose.setWaiting(key, queueHeld)
	if sess.State == client.SessionIdle || sess.State == client.SessionWaitingSubagents {
		a.sendQueued(key)
	}
}

func (a *App) sendQueued(key client.SessionKey) {
	q := a.compose.queues[key]
	if len(q) == 0 || a.compose.isSending(key) {
		return
	}
	queuedID := q[0].id
	text, opts := prepareChats(key.HostID, q[0].text, q[0].chats, q[0].opts)
	opts.PreserveDraft = true
	opts.RequestID = a.compose.requestID(key, text, opts)
	next := slices.Clone(q)
	next[0].opts.RequestID = opts.RequestID
	a.compose.setQueue(key, next)
	a.dispatchMessage(key, text, "", opts, func(err error) {
		if err != nil {
			a.setClientErr(err)
			return
		}
		current := a.compose.queues[key]
		idx := slices.IndexFunc(current, func(m queuedMessage) bool { return m.id == queuedID })
		if idx >= 0 && current[idx].opts.RequestID == opts.RequestID {
			a.compose.setQueue(key, slices.Delete(slices.Clone(current), idx, idx+1))
		}
		a.bannerErr.Set("")
		if a.compose.waiting[key] != queueHeld {
			if sess, ok := a.sessionSnapshot(key); ok {
				a.advanceQueue(sess)
			}
		}
	})
}

// sendQueuedNow sends a queued message next: it moves to the head of the queue and
// the running turn is cancelled, so advanceQueue sends it once the session is idle.
func (a *App) sendQueuedNow(id uint64) {
	key := a.activeKey.Peek()
	q := a.compose.queues[key]
	idx := slices.IndexFunc(q, func(x queuedMessage) bool { return x.id == id })
	if idx < 0 || !a.parentRunningPeek() || a.compose.waiting[key] == queueInterrupting || a.compose.inFlight(key, q[idx]) {
		return
	}
	if idx > 0 {
		a.compose.setQueue(key, slices.Insert(slices.Delete(slices.Clone(q), idx, idx+1), 0, q[idx]))
	}
	a.compose.setWaiting(key, queueInterrupting)
	a.cancelTurn()
}

// editQueued takes a queued message back into the composer in place of the draft
// there, so it is changed and sent again.
func (a *App) editQueued(id uint64) {
	key := a.activeKey.Peek()
	q := a.compose.queues[key]
	idx := slices.IndexFunc(q, func(x queuedMessage) bool { return x.id == id })
	if idx < 0 || a.compose.inFlight(key, q[idx]) {
		return
	}
	m := q[idx]
	a.compose.setQueue(key, slices.Delete(slices.Clone(q), idx, idx+1))
	a.draft.Set(m.text)
	a.compose.chats.Set(m.chats)
	a.compose.files.Set(m.opts.Attachments)
	if a.composerEl != nil && a.composerEl.Valid() {
		a.composerEl.Focus()
	}
}

func (a *App) sessionSnapshot(key client.SessionKey) (client.Session, bool) {
	if a.activeKey.Peek() == key {
		return a.activeSess.Peek(), true
	}
	sess, ok := findSessionInList(a.sessionsByH.Peek()[key.HostID], key.SessionID)
	return sess, ok
}

func (a *App) queueView() {
	queueItems := myui.NewMemoFunc(func() []queuedMessage {
		key := a.activeKey.Get()
		a.compose.revision.Get()
		return slices.Clone(a.compose.queues[key])
	}, nil)
	myui.Show(func() bool { return len(queueItems.Get()) > 0 }, func() {
		myui.ScrollView().Scrollbars(false).Style(s.Width(s.Fill), s.MaxHeight(112), s.Radius(rheaRadiusPopover), s.Background(colComposerBg), s.BorderWidth(1), s.BorderColor(colComposerEdge), s.Shadow(colPaneShadow)).Children(func() {
			myui.For(queueItems.Get, func(m queuedMessage) uint64 { return m.id }, func(m queuedMessage) {
				id := m.id
				findIdx := func() (client.SessionKey, []queuedMessage, int) {
					key := a.activeKey.Peek()
					q := a.compose.queues[key]
					idx := slices.IndexFunc(q, func(x queuedMessage) bool { return x.id == id })
					return key, q, idx
				}
				myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Padding(3, 9), s.Gap(4)).Children(func() {
					myui.Text(func() string {
						key := a.activeKey.Get()
						a.compose.revision.Get()
						if idx := slices.IndexFunc(a.compose.queues[key], func(x queuedMessage) bool { return x.id == id }); idx >= 0 {
							return fmt.Sprintf("%d", idx+1)
						}
						return ""
					}).Style(s.FontSize(11), s.TextColor(colTextTertiary))
					myui.Dynamic(func() {
						key := a.activeKey.Get()
						a.compose.revision.Get()
						lang := a.lang.Get()
						running := a.parentRunning()
						q := a.compose.queues[key]
						idx := slices.IndexFunc(q, func(x queuedMessage) bool { return x.id == id })
						if idx < 0 {
							return
						}
						cur := q[idx]
						inFlight := a.compose.inFlight(key, cur)
						myui.Text(queuedLabel(cur.text, cur.opts.Attachments)).Style(s.MinWidth(0), s.Grow(1), s.FontSize(13), s.MaxLines(1))
						if inFlight {
							glyph(icClock, 13, colTextTertiary)
						}
						if idx == 0 && !running && !a.messageSending(key) {
							iconBtn(icArrowUp, [2]string{"发送下一条", "Send next"}[lang], func() { a.sendQueued(key) })
						}
						iconBtn(icReturn, [2]string{"立即发送", "Send now"}[lang], func() { a.sendQueuedNow(id) }).
							Disabled(!running || inFlight || a.compose.waiting[key] == queueInterrupting)
						edit := [2]string{"编辑", "Edit"}[lang]
						myui.Text(edit).Style(
							s.FontSize(12), s.TextColor(colTextSecondary), s.Padding(2, 6), s.Radius(rheaRadiusKeycap),
							s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
							s.Cursor(s.CursorPointer),
						).Role(myui.RoleButton).Label(edit).Disabled(inFlight).OnClick(func() { a.editQueued(id) })
						iconBtn(icClose, [2]string{"撤回", "Remove from queue"}[lang], func() {
							key, q, idx := findIdx()
							if idx >= 0 && !a.compose.isSending(key) {
								a.compose.setQueue(key, slices.Delete(slices.Clone(q), idx, idx+1))
							}
						})
					})
				})
			})
		})
	})
}

func (a *App) parentRunning() bool {
	return turnRunning(a.activeSess.Get().State)
}

func (a *App) parentRunningPeek() bool {
	return turnRunning(a.activeSess.Peek().State)
}

func turnRunning(state client.SessionState) bool {
	return state == client.SessionRunning || state == client.SessionWaitingApproval
}

// queuedLabel is what the queue panel shows for a waiting message: its text, or its
// attachment names when it has none.
func queuedLabel(text string, files []protocol.Attachment) string {
	if strings.TrimSpace(text) != "" {
		return text
	}
	if names := protocol.AttachmentNames(files); len(names) > 0 {
		return "📎 " + strings.Join(names, ", ")
	}
	return ""
}

func (a *App) attach(file protocol.Attachment) bool {
	files := append(slices.Clone(a.compose.files.Peek()), file)
	if err := protocol.ValidateAttachments(files); err != nil {
		a.setClientErr(err)
		return false
	}
	a.compose.files.Set(files)
	return true
}

// pasteClipboardImage attaches the image on the clipboard in place of a paste, as a
// chat composer takes a pasted image rather than text, and reports whether the
// clipboard held one. Without it the paste goes on as text.
func (a *App) pasteClipboardImage() bool {
	clip := a.ctx.Clipboard()
	if !slices.Contains(clip.Formats(), transfer.PNG) {
		return false
	}
	data, err := clip.Data(transfer.PNG).Read(transfer.PNG)
	if err != nil {
		a.setClientErr(err)
		return true
	}
	a.attach(protocol.Attachment{Name: a.nextClipboardImageName(), MIME: "image/png", Data: data})
	return true
}

func (a *App) nextClipboardImageName() string {
	files := a.compose.files.Peek()
	name := "clipboard.png"
	for n := 2; slices.ContainsFunc(files, func(f protocol.Attachment) bool { return f.Name == name }); n++ {
		name = fmt.Sprintf("clipboard-%d.png", n)
	}
	return name
}
