package ui

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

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
	id         uint64
	chats      []chatMention
	githubRefs []githubMention
	quotes     []quoteItem
	text       string
	filePaths  []string
	opts       client.SendOptions
}

// queueWait is how the head of a session's queue waits to go out.
type queueWait uint8

const (
	queueHeld         queueWait = iota // nothing sends the head on its own: it is in flight, or its send failed
	queueAfterTurn                     // the head follows the current turn
	queueInterrupting                  // a "Send now" cancel is in flight; whatever is queued goes out at the turn boundary it brings
)

type sentTurnAttachments struct {
	key    client.SessionKey
	turnID string
	files  []protocol.Attachment
	paths  []string
}

type sentTurnQuotes struct {
	key         client.SessionKey
	turnID      string
	wireText    string
	body        string
	quotes      []quoteItem
	manualPlain bool
}

type composerShared struct {
	pictures            *myui.Signal[[]*sentPictures]
	queues              map[client.SessionKey][]queuedMessage
	revision            *myui.Signal[int]
	waiting             map[client.SessionKey]queueWait
	sending             map[client.SessionKey]string
	steering            map[client.SessionKey]string
	retrySends          map[client.SessionKey]sendRequest
	pendingGitHub       map[client.SessionKey]string
	pendingPermissions  map[client.SessionKey]client.PermissionMode
	resolvedPermissions map[client.SessionKey]client.PermissionMode
	pendingPermRev      *myui.Signal[int]
	sentAttachments     []*sentTurnAttachments
	sentQuotes          []*sentTurnQuotes
	sentQuotesRev       *myui.Signal[int]
	nextQID             uint64
	nextQuoteID         uint64
	thumbCache          map[thumbKey]*myui.Bitmap
}

// thumbKey identifies a decoded picture by its bytes and the longer side its
// bitmap was bounded to, 0 for the whole picture.
type thumbKey struct {
	sum     [32]byte
	maxSide int
}

type pendingRefill struct {
	gen     uint64
	hadText bool
	cancel  context.CancelFunc
}

type composerState struct {
	*composerShared
	chats                 *myui.Signal[[]chatMention]
	savedChats            map[client.SessionKey][]chatMention
	githubRefs            *myui.Signal[[]githubMention]
	githubRefsDraft       string
	ghLastRepo            string
	suppressGitHubSync    bool
	savedGitHubRefs       map[client.SessionKey][]githubMention
	quotes                *myui.Signal[[]quoteItem]
	savedQuotes           map[client.SessionKey][]quoteItem
	quoteTrayMode         *myui.Signal[quoteTrayDisclosure]
	editingQuoteID        *myui.Signal[uint64]
	editingQuoteDraft     *myui.Signal[string]
	editingQuoteAutoFocus bool
	files                 *myui.Signal[[]protocol.Attachment]
	filePaths             []string
	fileIDs               []uint64
	nextFileID            uint64
	saved                 map[client.SessionKey][]protocol.Attachment
	savedPaths            map[client.SessionKey][]string
	savedText             map[client.SessionKey]string
	draftRevision         *myui.Signal[int]
	refills               map[client.SessionKey]*pendingRefill
	refillNotices         map[client.SessionKey]string
	refillRev             *myui.Signal[int]
	refillSeq             uint64
}

func newComposerState() composerState {
	return composerState{
		composerShared: &composerShared{
			pictures:            myui.NewSignalFunc[[]*sentPictures](nil, nil),
			queues:              make(map[client.SessionKey][]queuedMessage),
			revision:            myui.NewSignal(0),
			waiting:             make(map[client.SessionKey]queueWait),
			sending:             make(map[client.SessionKey]string),
			steering:            make(map[client.SessionKey]string),
			retrySends:          make(map[client.SessionKey]sendRequest),
			pendingGitHub:       make(map[client.SessionKey]string),
			pendingPermissions:  make(map[client.SessionKey]client.PermissionMode),
			resolvedPermissions: make(map[client.SessionKey]client.PermissionMode),
			pendingPermRev:      myui.NewSignal(0),
			sentQuotesRev:       myui.NewSignal(0),
			thumbCache:          make(map[thumbKey]*myui.Bitmap),
		},
		chats:             myui.NewSignalFunc[[]chatMention](nil, nil),
		savedChats:        make(map[client.SessionKey][]chatMention),
		githubRefs:        myui.NewSignalFunc[[]githubMention](nil, nil),
		savedGitHubRefs:   make(map[client.SessionKey][]githubMention),
		quotes:            myui.NewSignalFunc[[]quoteItem](nil, slices.Equal),
		savedQuotes:       make(map[client.SessionKey][]quoteItem),
		quoteTrayMode:     myui.NewSignal(quoteTrayAuto),
		editingQuoteID:    myui.NewSignal(uint64(0)),
		editingQuoteDraft: myui.NewSignal(""),
		files:             myui.NewSignalFunc[[]protocol.Attachment](nil, nil),
		saved:             make(map[client.SessionKey][]protocol.Attachment),
		savedPaths:        make(map[client.SessionKey][]string),
		savedText:         make(map[client.SessionKey]string),
		draftRevision:     myui.NewSignal(0),
		refills:           make(map[client.SessionKey]*pendingRefill),
		refillNotices:     make(map[client.SessionKey]string),
		refillRev:         myui.NewSignal(0),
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

func (c *composerState) isSteering(key client.SessionKey) bool {
	return c.steering[key] != ""
}

func (c *composerState) setSteering(key client.SessionKey, requestID string) {
	if requestID == "" {
		delete(c.steering, key)
	} else {
		c.steering[key] = requestID
	}
	c.revision.Set(c.revision.Peek() + 1)
}

func (c *composerState) clearSteering(key client.SessionKey, requestID string) {
	if c.steering[key] != requestID {
		return
	}
	delete(c.steering, key)
	c.revision.Set(c.revision.Peek() + 1)
}

// inFlight reports whether m is the queued message whose send or steer the Engine
// has not accepted yet; it leaves the queue only once that request succeeds.
func (c *composerState) inFlight(key client.SessionKey, m queuedMessage) bool {
	return m.opts.RequestID != "" && (c.sending[key] == m.opts.RequestID || c.steering[key] == m.opts.RequestID)
}

func (c *composerState) nextQueueID() uint64 {
	c.nextQID++
	return c.nextQID
}

func (c *composerState) startQuoteEdit(q quoteItem) {
	c.editingQuoteDraft.Set(q.comment)
	c.editingQuoteAutoFocus = true
	c.editingQuoteID.Set(q.id)
}

func (c *composerState) clearQuoteEdit() {
	c.editingQuoteAutoFocus = false
	if c.editingQuoteDraft.Peek() != "" {
		c.editingQuoteDraft.Set("")
	}
	if c.editingQuoteID.Peek() != 0 {
		c.editingQuoteID.Set(0)
	}
}

func (c *composerState) addQuote(q quoteItem) (quoteItem, bool) {
	cur := c.quotes.Peek()
	for i, existing := range cur {
		if existing.sameTarget(q) {
			if q.comment != "" && existing.comment != q.comment {
				replaced := existing.comment != ""
				next := slices.Clone(cur)
				next[i].comment = q.comment
				if c.editingQuoteID.Peek() == existing.id {
					c.clearQuoteEdit()
				}
				c.quotes.Set(next)
				return next[i], replaced
			}
			return existing, false
		}
	}
	c.nextQuoteID++
	q.id = c.nextQuoteID
	next := append(slices.Clone(cur), q)
	c.quotes.Set(next)
	return q, false
}

func (c *composerState) updateQuoteComment(id uint64, comment string) bool {
	cur := c.quotes.Peek()
	idx := slices.IndexFunc(cur, func(q quoteItem) bool { return q.id == id })
	if idx < 0 {
		if c.editingQuoteID.Peek() == id {
			c.clearQuoteEdit()
		}
		return false
	}
	normalized := normalizeInlineComment(comment)
	if cur[idx].comment != normalized {
		next := slices.Clone(cur)
		next[idx].comment = normalized
		c.quotes.Set(next)
	}
	if c.editingQuoteID.Peek() == id {
		c.clearQuoteEdit()
	}
	return true
}

func (c *composerState) removeQuote(id uint64) {
	cur := c.quotes.Peek()
	idx := slices.IndexFunc(cur, func(q quoteItem) bool { return q.id == id })
	if idx < 0 {
		return
	}
	next := slices.Delete(slices.Clone(cur), idx, idx+1)
	if len(next) == 0 {
		c.quoteTrayMode.Set(quoteTrayAuto)
	}
	if c.editingQuoteID.Peek() == id {
		c.clearQuoteEdit()
	}
	c.quotes.Set(next)
}

func (c *composerState) clearQuotes() {
	if len(c.quotes.Peek()) > 0 {
		c.quotes.Set(nil)
	}
	if c.quoteTrayMode.Peek() != quoteTrayAuto {
		c.quoteTrayMode.Set(quoteTrayAuto)
	}
	c.clearQuoteEdit()
}

func (c *composerState) setQuotes(quotes []quoteItem) {
	c.clearQuoteEdit()
	if len(quotes) == 0 {
		c.clearQuotes()
		return
	}
	out := slices.Clone(quotes)
	for i := range out {
		if out[i].id == 0 {
			c.nextQuoteID++
			out[i].id = c.nextQuoteID
		}
	}
	c.quotes.Set(out)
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

func (c *composerState) currentFilePaths() []string {
	files := c.files.Peek()
	if len(files) == 0 {
		return nil
	}
	if len(c.filePaths) == len(files) {
		return slices.Clone(c.filePaths)
	}
	return make([]string, len(files))
}

const fallbackFileIDBit uint64 = 1 << 63

// currentFileIDs returns stable attachment IDs without mutating composerState so it is safe to call
// from reactive memos and views. Tests that bypass setFiles/appendFiles via files.Set still get
// distinct non-colliding fallback IDs.
func (c *composerState) currentFileIDs(files []protocol.Attachment) []uint64 {
	if len(files) == 0 {
		return nil
	}
	if len(c.fileIDs) == len(files) {
		return slices.Clone(c.fileIDs)
	}
	ids := make([]uint64, len(files))
	for i := range ids {
		ids[i] = fallbackFileIDBit | uint64(i)
	}
	return ids
}

func (c *composerState) allocFileIDs(n int) []uint64 {
	if n <= 0 {
		return nil
	}
	ids := make([]uint64, n)
	for i := range ids {
		c.nextFileID++
		ids[i] = c.nextFileID
	}
	return ids
}

func (c *composerState) setFiles(files []protocol.Attachment, paths []string) {
	if len(files) == 0 {
		c.filePaths = nil
		c.fileIDs = nil
		c.files.Set(nil)
		return
	}
	if len(paths) == len(files) {
		c.filePaths = slices.Clone(paths)
	} else {
		c.filePaths = make([]string, len(files))
	}
	c.fileIDs = c.allocFileIDs(len(files))
	c.files.Set(files)
}

func (c *composerState) appendFiles(added []protocol.Attachment, paths []string) error {
	if len(added) == 0 {
		return nil
	}
	curFiles := c.files.Peek()
	curPaths := c.currentFilePaths()
	curIDs := c.fileIDs
	if len(curIDs) != len(curFiles) {
		curIDs = c.allocFileIDs(len(curFiles))
	} else {
		curIDs = slices.Clone(curIDs)
	}
	nextFiles := append(slices.Clone(curFiles), added...)
	if err := protocol.ValidateAttachments(nextFiles); err != nil {
		return err
	}
	addedPaths := make([]string, len(added))
	if len(paths) == len(added) {
		copy(addedPaths, paths)
	}
	c.filePaths = append(curPaths, addedPaths...)
	c.fileIDs = append(curIDs, c.allocFileIDs(len(added))...)
	c.files.Set(nextFiles)
	return nil
}

func (c *composerState) removeFileAt(i int) {
	files := c.files.Peek()
	if i < 0 || i >= len(files) {
		return
	}
	paths := c.currentFilePaths()
	ids := c.fileIDs
	if len(ids) != len(files) {
		ids = c.allocFileIDs(len(files))
	} else {
		ids = slices.Clone(ids)
	}
	c.filePaths = slices.Delete(paths, i, i+1)
	c.fileIDs = slices.Delete(ids, i, i+1)
	c.files.Set(slices.Delete(slices.Clone(files), i, i+1))
}

func (c *composerState) removeFileByID(id uint64) {
	files := c.files.Peek()
	ids := c.currentFileIDs(files)
	if idx := slices.Index(ids, id); idx >= 0 {
		c.removeFileAt(idx)
	}
}

func (c *composerState) appendSavedFiles(key client.SessionKey, added []protocol.Attachment, paths []string) error {
	if key.SessionID == "" || len(added) == 0 {
		return nil
	}
	curFiles := c.saved[key]
	curPaths := c.savedPaths[key]
	if len(curPaths) != len(curFiles) {
		curPaths = make([]string, len(curFiles))
	} else {
		curPaths = slices.Clone(curPaths)
	}
	nextFiles := append(slices.Clone(curFiles), added...)
	if err := protocol.ValidateAttachments(nextFiles); err != nil {
		return err
	}
	addedPaths := make([]string, len(added))
	if len(paths) == len(added) {
		copy(addedPaths, paths)
	}
	c.saved[key] = nextFiles
	c.savedPaths[key] = append(curPaths, addedPaths...)
	c.bumpDraftRevision()
	return nil
}

func (c *composerState) bumpRefillRev() {
	c.refillRev.Set(c.refillRev.Peek() + 1)
}

func (c *composerState) isRefilling(key client.SessionKey) bool {
	c.refillRev.Get()
	return key.SessionID != "" && c.refills[key] != nil
}

func (c *composerState) isRefillingPeek(key client.SessionKey) bool {
	return key.SessionID != "" && c.refills[key] != nil
}

func (c *composerState) beginRefill(key client.SessionKey, hadText bool, cancel context.CancelFunc) uint64 {
	if old := c.refills[key]; old != nil && old.cancel != nil {
		old.cancel()
	}
	delete(c.refillNotices, key)
	c.refillSeq++
	gen := c.refillSeq
	c.refills[key] = &pendingRefill{gen: gen, hadText: hadText, cancel: cancel}
	c.bumpRefillRev()
	return gen
}

func (c *composerState) finishRefill(key client.SessionKey, gen uint64) bool {
	pr := c.refills[key]
	if pr == nil || pr.gen != gen {
		return false
	}
	delete(c.refills, key)
	c.bumpRefillRev()
	return true
}

func (c *composerState) cancelRefill(key client.SessionKey) {
	delete(c.refillNotices, key)
	pr := c.refills[key]
	if pr == nil {
		return
	}
	if pr.cancel != nil {
		pr.cancel()
	}
	delete(c.refills, key)
	c.bumpRefillRev()
}

func (c *composerState) cancelRefillIfCleared(key client.SessionKey, draft string, hasFilesOrChats bool) {
	pr := c.refills[key]
	if pr == nil || !pr.hadText || strings.TrimSpace(draft) != "" || hasFilesOrChats {
		return
	}
	c.cancelRefill(key)
}

func (c *composerState) cancelAllRefills() {
	clear(c.refillNotices)
	if len(c.refills) == 0 {
		return
	}
	for k, pr := range c.refills {
		if pr != nil && pr.cancel != nil {
			pr.cancel()
		}
		delete(c.refills, k)
	}
	c.bumpRefillRev()
}

func (c *composerState) takeRefillNotice(key client.SessionKey) string {
	msg := c.refillNotices[key]
	delete(c.refillNotices, key)
	return msg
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
		if ghRefs := c.githubRefs.Peek(); len(ghRefs) > 0 {
			c.savedGitHubRefs[prev] = ghRefs
			changed = true
		} else if _, ok := c.savedGitHubRefs[prev]; ok {
			delete(c.savedGitHubRefs, prev)
			changed = true
		}
		if quotes := c.quotes.Peek(); len(quotes) > 0 {
			c.savedQuotes[prev] = quotes
			changed = true
		} else if _, ok := c.savedQuotes[prev]; ok {
			delete(c.savedQuotes, prev)
			changed = true
		}
		if files := c.files.Peek(); len(files) > 0 {
			c.saved[prev] = files
			c.savedPaths[prev] = c.currentFilePaths()
			changed = true
		} else if _, ok := c.saved[prev]; ok {
			delete(c.saved, prev)
			delete(c.savedPaths, prev)
			changed = true
		}
	}
	if _, ok := c.savedChats[next]; ok {
		changed = true
	}
	if _, ok := c.savedGitHubRefs[next]; ok {
		changed = true
	}
	if _, ok := c.savedQuotes[next]; ok {
		changed = true
	}
	if _, ok := c.saved[next]; ok {
		changed = true
	}
	c.chats.Set(c.savedChats[next])
	delete(c.savedChats, next)
	c.githubRefs.Set(c.savedGitHubRefs[next])
	delete(c.savedGitHubRefs, next)
	c.quoteTrayMode.Set(quoteTrayAuto)
	c.setQuotes(c.savedQuotes[next])
	delete(c.savedQuotes, next)
	c.setFiles(c.saved[next], c.savedPaths[next])
	delete(c.saved, next)
	delete(c.savedPaths, next)
	if changed {
		c.bumpDraftRevision()
	}
}

func (c *composerState) pendingPermission(key client.SessionKey) client.PermissionMode {
	c.pendingPermRev.Get()
	return c.pendingPermissions[key]
}

func (c *composerState) pendingPermissionPeek(key client.SessionKey) client.PermissionMode {
	return c.pendingPermissions[key]
}

func (c *composerState) setPendingPermission(key client.SessionKey, mode client.PermissionMode) {
	if key.SessionID == "" {
		return
	}
	delete(c.resolvedPermissions, key)
	cur, ok := c.pendingPermissions[key]
	if mode == "" {
		if !ok {
			return
		}
		delete(c.pendingPermissions, key)
	} else {
		if ok && cur == mode {
			return
		}
		c.pendingPermissions[key] = mode
	}
	c.pendingPermRev.Set(c.pendingPermRev.Peek() + 1)
}

func (c *composerState) rememberSentAttachments(key client.SessionKey, turnID string, files []protocol.Attachment, paths []string) {
	if key.SessionID == "" || turnID == "" || len(files) == 0 {
		return
	}
	rec := &sentTurnAttachments{
		key:    key,
		turnID: turnID,
		files:  slices.Clone(files),
		paths:  slices.Clone(paths),
	}
	next := make([]*sentTurnAttachments, 0, min(len(c.sentAttachments)+1, 32))
	next = append(next, rec)
	for _, old := range c.sentAttachments {
		if old.key == key && old.turnID == turnID {
			continue
		}
		if len(next) >= 32 {
			break
		}
		next = append(next, old)
	}
	c.sentAttachments = next
}

func (c *composerState) sentAttachmentsFor(key client.SessionKey, turnID string) *sentTurnAttachments {
	for _, rec := range c.sentAttachments {
		if rec.key == key && (turnID == "" || rec.turnID == turnID) {
			return rec
		}
	}
	return nil
}

func (c *composerState) rememberSentQuotes(key client.SessionKey, turnID, wireText, body string, quotes []quoteItem, manualPlain bool) {
	if key.SessionID == "" || turnID == "" || (len(quotes) == 0 && !manualPlain) {
		return
	}
	trimmedWire := strings.TrimSpace(wireText)
	rec := &sentTurnQuotes{
		key:         key,
		turnID:      turnID,
		wireText:    trimmedWire,
		body:        body,
		quotes:      slices.Clone(quotes),
		manualPlain: manualPlain,
	}
	next := make([]*sentTurnQuotes, 0, min(len(c.sentQuotes)+1, 32))
	next = append(next, rec)
	for _, old := range c.sentQuotes {
		if old.key == key && old.turnID == turnID && old.wireText == trimmedWire {
			continue
		}
		if len(next) >= 32 {
			break
		}
		next = append(next, old)
	}
	c.sentQuotes = next
	c.sentQuotesRev.Set(c.sentQuotesRev.Peek() + 1)
}

func (c *composerState) sentQuotesFor(key client.SessionKey, turnID, rawText string) *sentTurnQuotes {
	if key.SessionID == "" || turnID == "" {
		return nil
	}
	trimmed := strings.TrimSpace(rawText)
	var turnFallback *sentTurnQuotes
	for _, rec := range c.sentQuotes {
		if rec.key != key || rec.turnID != turnID {
			continue
		}
		if trimmed != "" && rec.wireText != "" {
			if rec.wireText == trimmed {
				return rec
			}
			continue
		}
		if turnFallback == nil {
			turnFallback = rec
		}
	}
	return turnFallback
}

func (c *composerState) purgeSession(key client.SessionKey) {
	_, hadQueue := c.queues[key]
	_, hadFiles := c.saved[key]
	_, hadChats := c.savedChats[key]
	_, hadQuotes := c.savedQuotes[key]
	_, hadText := c.savedText[key]
	_, hadPendingPerm := c.pendingPermissions[key]
	delete(c.queues, key)
	delete(c.waiting, key)
	delete(c.sending, key)
	delete(c.pendingGitHub, key)
	delete(c.pendingPermissions, key)
	delete(c.resolvedPermissions, key)
	delete(c.retrySends, key)
	delete(c.saved, key)
	delete(c.savedPaths, key)
	delete(c.savedChats, key)
	delete(c.savedGitHubRefs, key)
	delete(c.savedQuotes, key)
	delete(c.savedText, key)
	c.cancelRefill(key)
	c.sentAttachments = slices.DeleteFunc(c.sentAttachments, func(r *sentTurnAttachments) bool { return r.key == key })
	beforeSentQuotes := len(c.sentQuotes)
	c.sentQuotes = slices.DeleteFunc(c.sentQuotes, func(r *sentTurnQuotes) bool { return r.key == key })
	if len(c.sentQuotes) != beforeSentQuotes {
		c.sentQuotesRev.Set(c.sentQuotesRev.Peek() + 1)
	}
	c.forgetPictures(func(k client.SessionKey) bool { return k == key })
	if hadQueue {
		c.revision.Set(c.revision.Peek() + 1)
	}
	if hadPendingPerm {
		c.pendingPermRev.Set(c.pendingPermRev.Peek() + 1)
	}
	if hadFiles || hadChats || hadQuotes || hadText {
		c.bumpDraftRevision()
	}
}

func (c *composerState) purgeHost(hostID string) {
	c.pruneSessions(hostID, nil)
}

func (c *composerState) pruneSessions(hostID string, live map[string]bool) {
	c.forgetPictures(func(k client.SessionKey) bool { return k.HostID == hostID && !live[k.SessionID] })
	c.sentAttachments = slices.DeleteFunc(c.sentAttachments, func(r *sentTurnAttachments) bool { return r.key.HostID == hostID && !live[r.key.SessionID] })
	beforeSentQuotes := len(c.sentQuotes)
	c.sentQuotes = slices.DeleteFunc(c.sentQuotes, func(r *sentTurnQuotes) bool { return r.key.HostID == hostID && !live[r.key.SessionID] })
	if len(c.sentQuotes) != beforeSentQuotes {
		c.sentQuotesRev.Set(c.sentQuotesRev.Peek() + 1)
	}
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
	pendingPermChanged := false
	for k := range c.pendingPermissions {
		if k.HostID == hostID && !live[k.SessionID] {
			delete(c.pendingPermissions, k)
			pendingPermChanged = true
		}
	}
	for k := range c.resolvedPermissions {
		if k.HostID == hostID && !live[k.SessionID] {
			delete(c.resolvedPermissions, k)
		}
	}
	refillChanged := false
	for k, pr := range c.refills {
		if k.HostID == hostID && !live[k.SessionID] {
			if pr != nil && pr.cancel != nil {
				pr.cancel()
			}
			delete(c.refills, k)
			refillChanged = true
		}
	}
	for k := range c.refillNotices {
		if k.HostID == hostID && !live[k.SessionID] {
			delete(c.refillNotices, k)
		}
	}
	if refillChanged {
		c.bumpRefillRev()
	}
	for k := range c.retrySends {
		if k.HostID == hostID && !live[k.SessionID] {
			delete(c.retrySends, k)
		}
	}
	for k := range c.saved {
		if k.HostID == hostID && !live[k.SessionID] {
			delete(c.saved, k)
			delete(c.savedPaths, k)
			draftChanged = true
		}
	}
	for k := range c.savedPaths {
		if k.HostID == hostID && !live[k.SessionID] {
			delete(c.savedPaths, k)
		}
	}
	for k := range c.savedChats {
		if k.HostID == hostID && !live[k.SessionID] {
			delete(c.savedChats, k)
			draftChanged = true
		}
	}
	for k := range c.savedGitHubRefs {
		if k.HostID == hostID && !live[k.SessionID] {
			delete(c.savedGitHubRefs, k)
		}
	}
	for k := range c.savedQuotes {
		if k.HostID == hostID && !live[k.SessionID] {
			delete(c.savedQuotes, k)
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
	if pendingPermChanged {
		c.pendingPermRev.Set(c.pendingPermRev.Peek() + 1)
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
		if err := a.compose.appendFiles(loaded, paths); err != nil {
			a.setClientErr(err)
			return
		}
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
			if err := a.compose.appendFiles(loaded, paths); err != nil {
				a.setClientErr(err)
				return
			}
		})
	}()
}

func missingAttachmentsToast(lang Lang, count int) string {
	if lang == LangEN {
		if count == 1 {
			return "1 attachment is no longer available and could not be restored"
		}
		return fmt.Sprintf("%d attachments are no longer available and could not be restored", count)
	}
	return fmt.Sprintf("有 %d 个附件已不在，未能放回", count)
}

func (a *App) activeRefilling() bool {
	return a.compose.isRefilling(a.activeKey.Get())
}

func (a *App) refillAttachments(key client.SessionKey, turnID string, names []string, hadText bool, rec *sentTurnAttachments) {
	if len(names) == 0 || key.SessionID == "" {
		return
	}
	reader, hasReader := a.client.(client.AttachmentReader)
	namesCopy := slices.Clone(names)
	refillCtx, cancel := context.WithCancel(context.Background())
	gen := a.compose.beginRefill(key, hadText, cancel)

	a.runAsync(func() func() {
		defer cancel()
		type refillEntry struct {
			path string
			file *protocol.Attachment
		}
		var entries []refillEntry
		var diskPaths []string
		missing := 0
		for i := range namesCopy {
			if refillCtx.Err() != nil {
				return nil
			}
			// Only check local files that were selected on this device for this turn;
			// transcript attachment names are never interpreted as local filesystem paths.
			if rec != nil && i < len(rec.paths) && rec.paths[i] != "" {
				path := rec.paths[i]
				info, err := os.Stat(path)
				if err != nil || !info.Mode().IsRegular() {
					missing++
					continue
				}
				diskPaths = append(diskPaths, path)
				entries = append(entries, refillEntry{path: path})
				continue
			}
			if rec != nil && i < len(rec.files) {
				f := rec.files[i]
				entries = append(entries, refillEntry{file: &f})
				continue
			}
			if hasReader && turnID != "" {
				readCtx, readCancel := context.WithTimeout(refillCtx, 10*time.Second)
				f, err := reader.ReadAttachment(readCtx, key, turnID, i)
				readCancel()
				if refillCtx.Err() != nil {
					return nil
				}
				if err != nil {
					missing++
					continue
				}
				entries = append(entries, refillEntry{file: &f})
				continue
			}
			missing++
		}

		var diskLoaded []protocol.Attachment
		var loadErr error
		if len(diskPaths) > 0 && refillCtx.Err() == nil {
			diskLoaded, loadErr = readAttachmentFiles(diskPaths)
		}

		var restored []protocol.Attachment
		var restoredPaths []string
		if loadErr == nil && len(entries) > 0 && refillCtx.Err() == nil {
			diskIdx := 0
			restored = make([]protocol.Attachment, 0, len(entries))
			restoredPaths = make([]string, 0, len(entries))
			for _, ent := range entries {
				if ent.file != nil {
					restored = append(restored, *ent.file)
					restoredPaths = append(restoredPaths, "")
				} else if diskIdx < len(diskLoaded) {
					restored = append(restored, diskLoaded[diskIdx])
					restoredPaths = append(restoredPaths, ent.path)
					diskIdx++
				}
			}
		}

		return func() {
			pr := a.compose.refills[key]
			if pr == nil || pr.gen != gen {
				return
			}
			isActive := key == a.activeKey.Peek()
			var curDraft string
			var hasFilesOrChats bool
			if isActive {
				curDraft = a.draft.Peek()
				hasFilesOrChats = len(a.compose.files.Peek()) > 0 || len(a.compose.chats.Peek()) > 0 || len(a.compose.quotes.Peek()) > 0
			} else {
				if saved, ok := a.compose.savedText[key]; ok {
					curDraft = saved
				} else if sess, ok := a.sessionSnapshot(key); ok {
					curDraft = sess.Draft
				}
				hasFilesOrChats = len(a.compose.saved[key]) > 0 || len(a.compose.savedChats[key]) > 0 || len(a.compose.savedQuotes[key]) > 0
			}
			if pr.hadText && strings.TrimSpace(curDraft) == "" && !hasFilesOrChats {
				a.compose.cancelRefill(key)
				return
			}
			if !a.compose.finishRefill(key, gen) {
				return
			}
			if loadErr != nil {
				if isActive {
					a.setClientErr(loadErr)
				} else {
					a.compose.refillNotices[key] = formatClientErr(a.strPeek(), loadErr)
				}
			} else if len(restored) > 0 {
				if isActive {
					if err := a.compose.appendFiles(restored, restoredPaths); err != nil {
						a.setClientErr(err)
					}
				} else if err := a.compose.appendSavedFiles(key, restored, restoredPaths); err != nil {
					a.compose.refillNotices[key] = formatClientErr(a.strPeek(), err)
				}
			}
			if missing > 0 {
				msg := missingAttachmentsToast(a.lang.Peek(), missing)
				if isActive {
					a.notifyToast(msg, "warning")
				} else {
					a.compose.refillNotices[key] = msg
				}
			}
		}
	})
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

type cargoEntry struct {
	id   uint64
	file protocol.Attachment
}

func (a *App) cargoView() {
	entries := myui.NewMemoFunc(func() []cargoEntry {
		files := a.compose.files.Get()
		if len(files) == 0 {
			return nil
		}
		ids := a.compose.currentFileIDs(files)
		out := make([]cargoEntry, len(files))
		for i, f := range files {
			out[i] = cargoEntry{id: ids[i], file: f}
		}
		return out
	}, nil)
	viewerItems := func() []viewerItem {
		files := a.compose.files.Peek()
		ids := a.compose.currentFileIDs(files)
		var items []viewerItem
		for i, f := range files {
			if isPicture(f) {
				items = append(items, attachmentViewerItem(f, strconv.FormatUint(ids[i], 10)))
			}
		}
		return items
	}
	myui.Show(func() bool { return len(entries.Get()) > 0 }, func() {
		myui.ScrollView().Scrollbars(false).Style(s.Width(s.Fill), s.MaxHeight(94), dockRevealMotion()).Children(func() {
			myui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(8)).Children(func() {
				myui.For(entries.Get, func(e cargoEntry) uint64 { return e.id }, func(e cargoEntry) {
					id := e.id
					f := e.file
					remove := func() { a.compose.removeFileByID(id) }
					label := func() string { return [2]string{"移除 ", "Remove "}[a.lang.Get()] + f.Name }
					tip := func() string { return [2]string{"移除", "Remove"}[a.lang.Get()] }
					if isPicture(f) {
						if bm := a.compose.cachedThumb(f.Data, 0); bm != nil {
							myui.Box().Style(s.Width(56), s.Height(40), s.Position(s.Relative), chipMotion()).Children(func() {
								a.pictureTile(bm, f, 56, 40, viewerItems, strconv.FormatUint(id, 10))
								hitTarget(label, remove, func() {
									myui.Row().Style(
										s.Width(18), s.Height(18), s.Radius(9),
										s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
										s.Background(colComposerBg), s.BorderWidth(1), s.BorderColor(colControlBorder),
									).Children(func() {
										glyph(icClose, 12, colBarInk)
									})
								}).Tooltip(tip).Style(
									s.Position(s.Absolute), s.Top(0), s.Right(0),
									s.Width(minTargetSize), s.Height(minTargetSize), s.Radius(minTargetSize/2),
								)
							})
							return
						}
					}
					myui.Box().Style(chipMotion()).Children(func() {
						myui.DynamicOn(a.lang.Get, func(lang Lang) {
							attachmentChip(f.Name, chipComposer, lang, remove)
						})
					})
				})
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
	// Apply any pending permission mode when a turn ends before dispatching the next queued message.
	if sess.ActiveTurnID == "" && a.compose.pendingPermissionPeek(key) != "" {
		if resolved, ok := a.applyPendingPermission(key, sess, key == a.activeKey.Peek()); ok {
			sess.PermissionMode = resolved
		}
	}
	if len(a.compose.queues[key]) == 0 {
		a.compose.setWaiting(key, queueHeld)
		return
	}
	if a.compose.waiting[key] == queueHeld || a.compose.isSending(key) || a.compose.isSteering(key) {
		return
	}
	a.compose.setWaiting(key, queueHeld)
	if sess.State == client.SessionIdle || sess.State == client.SessionWaitingSubagents {
		a.sendQueuedFor(key, sess)
	}
}

func (a *App) sendQueued(key client.SessionKey) {
	sess, _ := a.sessionSnapshot(key)
	a.sendQueuedFor(key, sess)
}

func (a *App) laneAppForSession(key client.SessionKey) *App {
	if key.SessionID == "" {
		return nil
	}
	shell := a.shellApp()
	if shell.splitFocusedID != nil {
		if rt, ok := shell.splitPanes[shell.splitFocusedID.Peek()]; ok && rt != nil && rt.app != nil && rt.app.activeKey.Peek() == key {
			return rt.app
		}
	}
	for _, rt := range shell.splitPanes {
		if rt != nil && rt.app != nil && rt.app.activeKey.Peek() == key {
			return rt.app
		}
	}
	for _, st := range shell.panelSessions {
		if st == nil {
			continue
		}
		for _, tab := range st.tabs.Peek() {
			if tab.conversation != nil && tab.conversation.activeKey.Peek() == key {
				return tab.conversation
			}
		}
	}
	return nil
}

func (a *App) sendQueuedFor(key client.SessionKey, sess client.Session) {
	q := a.compose.queues[key]
	if len(q) == 0 || a.compose.isSending(key) || a.compose.isSteering(key) {
		return
	}
	queuedID := q[0].id
	text, opts := prepareComposerMentions(key.HostID, q[0].text, q[0].chats, q[0].githubRefs, q[0].opts)
	text, opts = a.prepareQuotedSend(text, q[0].quotes, opts)
	host := a.hostByIDPeek(key.HostID)
	prov := opts.Provider
	if prov == "" {
		prov = sess.Provider
	}
	var rawPerm client.PermissionMode
	if key == a.activeKey.Peek() {
		rawPerm = client.PermissionMode(a.permission.Peek())
	} else if resolved, ok := a.compose.resolvedPermissions[key]; ok {
		rawPerm = resolved
	} else if lane := a.laneAppForSession(key); lane != nil {
		rawPerm = client.PermissionMode(lane.permission.Peek())
	} else if sess.PermissionMode != "" {
		rawPerm = sess.PermissionMode
	} else {
		rawPerm = opts.PermissionMode
	}
	if rawPerm != "" {
		opts.PermissionMode = a.resolveComposerPermission(host, prov, sess, rawPerm)
	}
	delete(a.compose.resolvedPermissions, key)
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
			if snap, ok := a.sessionSnapshot(key); ok {
				a.advanceQueue(snap)
			}
		}
	})
}

// canSteerSession reports whether the active client, host Engine, and provider
// all support native mid-turn steering without cancelling the running turn.
func (a *App) canSteerSession(host client.Host, prov client.Provider) bool {
	if _, ok := a.client.(client.TurnSteerer); !ok {
		return false
	}
	return slices.Contains(host.Features, protocol.FeatureTurnSteer) && host.Capability(prov).Steering
}

// sendQueuedNow steers a queued message into the running turn when both the host
// Engine and provider support native turn.steer; otherwise it moves the message
// to the head of the queue and cancels the running turn so advanceQueue sends it
// once the session is idle.
func (a *App) sendQueuedNow(id uint64) {
	key := a.activeKey.Peek()
	q := a.compose.queues[key]
	idx := slices.IndexFunc(q, func(x queuedMessage) bool { return x.id == id })
	if idx < 0 || !a.parentRunningPeek() || a.compose.waiting[key] == queueInterrupting || a.compose.isSteering(key) || a.compose.inFlight(key, q[idx]) {
		return
	}
	sess := a.activeSess.Peek()
	host := a.hostByIDPeek(key.HostID)
	if steerer, ok := a.client.(client.TurnSteerer); ok && sess.State == client.SessionRunning && a.canSteerSession(host, sess.Provider) {
		m := q[idx]
		bodyText, opts := prepareComposerMentions(key.HostID, m.text, m.chats, m.githubRefs, m.opts)
		text, opts := a.prepareQuotedSend(bodyText, m.quotes, opts)
		opts.PreserveDraft = true
		opts.RequestID = a.compose.requestID(key, text, opts)
		next := slices.Clone(q)
		next[idx].opts.RequestID = opts.RequestID
		a.compose.setQueue(key, next)
		a.compose.setSteering(key, opts.RequestID)
		steerer.SteerTurnAsync(context.Background(), key, text, opts, func(res protocol.TurnSteerResult, err error) {
			a.postUI(func() {
				a.compose.clearSteering(key, opts.RequestID)
				if err != nil {
					if errors.Is(err, client.ErrSteerUnavailable) {
						// Active turn exists in Engine store, but cannot accept a mid-turn steer
						// right now (e.g. provider subprocess initializing or turn already cancelling).
						// Fall back to cancel-and-resend so the queued message is not stuck.
						current := a.compose.queues[key]
						curIdx := slices.IndexFunc(current, func(x queuedMessage) bool { return x.id == id })
						if curIdx >= 0 && current[curIdx].opts.RequestID == opts.RequestID {
							if curIdx > 0 {
								current = slices.Insert(slices.Delete(slices.Clone(current), curIdx, curIdx+1), 0, current[curIdx])
								a.compose.setQueue(key, current)
							}
							a.compose.setWaiting(key, queueInterrupting)
							if snap, ok := a.sessionSnapshot(key); ok && !turnRunning(snap.State) {
								a.advanceQueue(snap)
							} else {
								a.cancelTurnForKey(key)
							}
						}
						return
					}
					a.setClientErr(err)
					return
				}
				if res.Outcome == protocol.SteerOutcomePromptRequired {
					// The turn finished before the steer landed; fall back to turn.start
					// with the same request_id so no prompt is dropped.
					a.dispatchMessage(key, text, "", opts, func(sendErr error) {
						if sendErr != nil {
							a.setClientErr(sendErr)
							return
						}
						current := a.compose.queues[key]
						curIdx := slices.IndexFunc(current, func(x queuedMessage) bool { return x.id == id })
						if curIdx >= 0 && current[curIdx].opts.RequestID == opts.RequestID {
							a.compose.setQueue(key, slices.Delete(slices.Clone(current), curIdx, curIdx+1))
						}
						a.bannerErr.Set("")
						if a.compose.waiting[key] != queueHeld {
							if snap, ok := a.sessionSnapshot(key); ok {
								a.advanceQueue(snap)
							}
						}
					})
					return
				}
				a.compose.finishRequest(key, opts.RequestID, nil)
				steerTurnID := res.TurnID
				if steerTurnID == "" {
					steerTurnID = sess.ActiveTurnID
				}
				a.rememberQuotedTurn(key, steerTurnID, text, bodyText, m.quotes)
				current := a.compose.queues[key]
				curIdx := slices.IndexFunc(current, func(x queuedMessage) bool { return x.id == id })
				if curIdx >= 0 && current[curIdx].opts.RequestID == opts.RequestID {
					a.compose.setQueue(key, slices.Delete(slices.Clone(current), curIdx, curIdx+1))
				}
				a.bannerErr.Set("")
			})
		})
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
	a.compose.cancelRefill(key)
	a.compose.setQueue(key, slices.Delete(slices.Clone(q), idx, idx+1))
	a.draft.Set(m.text)
	a.compose.chats.Set(m.chats)
	a.compose.setGitHubRefsForDraft(m.text, m.githubRefs)
	a.compose.setQuotes(m.quotes)
	a.compose.setFiles(m.opts.Attachments, m.filePaths)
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
		myui.ScrollView().Scrollbars(false).Style(s.Width(s.Fill), s.MaxHeight(112), s.Radius(rheaRadiusPopover), s.Background(colComposerBg), s.BorderWidth(1), s.BorderColor(colComposerEdge), s.Shadow(colPaneShadow), dockRevealMotion()).Children(func() {
			myui.For(queueItems.Get, func(m queuedMessage) uint64 { return m.id }, func(m queuedMessage) {
				id := m.id
				findIdx := func() (client.SessionKey, []queuedMessage, int) {
					key := a.activeKey.Peek()
					q := a.compose.queues[key]
					idx := slices.IndexFunc(q, func(x queuedMessage) bool { return x.id == id })
					return key, q, idx
				}
				myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Padding(3, 9), s.Gap(4), queueItemMotion()).Children(func() {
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
						myui.Text(queuedLabel(cur.text, cur.opts.Attachments, cur.quotes, lang)).Style(s.MinWidth(0), s.Grow(1), s.FontSize(13), s.MaxLines(1))
						if inFlight {
							glyph(icClock, 13, colTextTertiary)
						}
						if idx == 0 && !running && !a.messageSending(key) {
							iconBtn(icArrowUp, [2]string{"发送下一条", "Send next"}[lang], func() { a.sendQueued(key) })
						}
						sess := a.activeSess.Get()
						canSteer := sess.State == client.SessionRunning && a.canSteerSession(hostByID(a.hosts.Get(), key.HostID), sess.Provider)
						sendNowLabel := [2]string{"立即发送", "Send now"}[lang]
						if canSteer {
							sendNowLabel = [2]string{"立即引导", "Steer now"}[lang]
						}
						iconBtn(icReturn, sendNowLabel, func() { a.sendQueuedNow(id) }).
							Disabled(!running || inFlight || a.compose.waiting[key] == queueInterrupting || a.compose.isSteering(key))
						edit := [2]string{"编辑", "Edit"}[lang]
						compactTextButton(edit, func() { a.editQueued(id) }, s.NoShrink(true)).Disabled(inFlight).Children(func() {
							myui.Text(edit).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.NoWrap(true))
						})
						iconBtn(icClose, [2]string{"撤回", "Remove from queue"}[lang], func() {
							key, q, idx := findIdx()
							if idx >= 0 && !a.compose.isSending(key) && !a.compose.isSteering(key) {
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
// quote/attachment summary when it has none.
func queuedLabel(text string, files []protocol.Attachment, quotes []quoteItem, lang Lang) string {
	if strings.TrimSpace(text) != "" {
		return text
	}
	if len(quotes) == 1 {
		if c := normalizeInlineComment(quotes[0].comment); c != "" {
			return c
		}
		if loc := quotes[0].locationLabel(); loc != "" {
			return loc
		}
		if p := quotes[0].preview(); p != "" {
			return "“" + p + "”"
		}
	} else if len(quotes) > 1 {
		return quoteQueuedMultiText(quotes, lang)
	}
	if names := protocol.AttachmentNames(files); len(names) > 0 {
		return "📎 " + strings.Join(names, ", ")
	}
	return ""
}

func (a *App) attach(file protocol.Attachment) bool {
	if err := a.compose.appendFiles([]protocol.Attachment{file}, []string{""}); err != nil {
		a.setClientErr(err)
		return false
	}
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
