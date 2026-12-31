package ui

import (
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

var chatMotion = myui.Animate(&myui.Transition{Animation: myui.Animation{Duration: 240 * time.Millisecond, Ease: myui.CubicBezier(.19, 1, .22, 1)}})

// Locally cached pictures render immediately. Other devices read originals from
// the Engine when opening a card, using its position to distinguish equal names.
type sentPictures struct {
	key          client.SessionKey
	engine, turn string
	files        []protocol.Attachment // in message order; only pictures keep bytes
}

func isPicture(f protocol.Attachment) bool { return strings.HasPrefix(f.MIME, "image/") }

func pictureGroup(engine string, key client.SessionKey, turn string, files []protocol.Attachment) *sentPictures {
	p := sentPictures{engine: engine, key: key, turn: turn, files: slices.Clone(files)}
	for i := range p.files {
		if !isPicture(p.files[i]) {
			p.files[i].Data = nil
		}
	}
	return &p
}

// picture returns the attachment at position i when this device still has its bytes.
func (p *sentPictures) picture(i int) (protocol.Attachment, bool) {
	if i >= len(p.files) || !isPicture(p.files[i]) || len(p.files[i].Data) == 0 {
		return protocol.Attachment{}, false
	}
	return p.files[i], true
}

func (a *App) deletePictures(key client.SessionKey) {
	clear(a.compose.thumbCache)
	var err error
	if key.SessionID == "" {
		err = a.pictureStore.ForgetHost(key.HostID)
	} else {
		err = a.pictureStore.Forget(a.hostByIDPeek(key.HostID).EngineID, key)
	}
	if err != nil {
		a.notifyToast([2]string{"本机图片清理失败", "Could not remove local images"}[a.lang.Peek()], "error")
	}
}

// rememberPictures retains a turn's pictures, files in message order. A single
// file at its position, as the thumbnail of a picture read from the Engine, joins
// the pictures already remembered for that turn.
func (c *composerState) rememberPictures(engine string, key client.SessionKey, turn string, files []protocol.Attachment) {
	if turn == "" {
		return
	}
	p := pictureGroup(engine, key, turn, files)
	same := func(o *sentPictures) bool { return o.engine == engine && o.key == key && o.turn == turn }
	for _, old := range c.pictures.Peek() {
		if !same(old) {
			continue
		}
		for i := range old.files {
			if i >= len(p.files) {
				p.files = append(p.files, old.files[i:]...)
				break
			}
			if p.files[i].Name == "" {
				p.files[i] = old.files[i]
			}
		}
	}
	// Bound retained image bytes across turns, including large mixed uploads.
	remaining := protocol.MaxAttachmentBytes
	next := []*sentPictures{p}
	for _, f := range p.files {
		if isPicture(f) {
			remaining -= len(f.Data)
		}
	}
	for _, old := range c.pictures.Peek() {
		if same(old) {
			continue
		}
		for _, f := range old.files {
			if isPicture(f) {
				remaining -= len(f.Data)
			}
		}
		if remaining < 0 || len(next) >= 16 {
			break
		}
		next = append(next, old)
	}
	c.pictures.Set(next)
}

func (c *composerState) forgetPictures(remove func(client.SessionKey) bool) {
	old := c.pictures.Peek()
	next := slices.DeleteFunc(slices.Clone(old), func(p *sentPictures) bool { return remove(p.key) })
	if len(next) != len(old) {
		clear(c.thumbCache)
		c.pictures.Set(next)
	}
}

func pictureButton(bm *myui.Bitmap, name string, w, h float32, click func()) {
	// Let the GPU keep the uploaded image without pinning every decoded original.
	painted := false
	myui.OnFrame(func(myui.Frame) bool {
		if !painted {
			painted = true
			return true
		}
		bm.ReleasePixels()
		return false
	})
	myui.ButtonBase().Label(name).Style(s.Width(w), s.Height(h), s.Radius(rheaRadiusField), s.Overflow(s.Clip), s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline), s.Cursor(s.CursorPointer), s.Hover(s.Opacity(.85)), chatMotion).OnClick(click).Children(func() {
		myui.Image(bm).Fit(myui.Cover).Style(s.Width(w), s.Height(h), s.Radius(rheaRadiusField))
	})
}

// pictureTile is a picture attached in the composer: a thumbnail that opens the
// viewer at the picture keyed key, each time it is tapped.
func (a *App) pictureTile(bm *myui.Bitmap, file protocol.Attachment, w, h float32, items func() []viewerItem, key string) {
	open := myui.NewSignal(false)
	pictureButton(bm, file.Name, w, h, func() { open.Set(true) })
	a.imageViewer(open, items, func() string { return key })
}

// attachmentCardKey makes a message's attachment card anew once its picture is
// at hand, or its language changes; what the picture is never changes.
type attachmentCardKey struct {
	local bool
	lang  Lang
}

func (a *App) userMessageBody(r *transcriptRow) {
	key := a.activeKey.Peek()
	engine := a.hostByIDPeek(key.HostID).EngineID
	match := myui.NewMemo(func() *sentPictures {
		items := a.compose.pictures.Get()
		for _, p := range items {
			if p.engine == engine && p.key == key && p.turn == r.turnID {
				return p
			}
		}
		return nil
	})
	restored := myui.NewSignal[*sentPictures](nil)
	if a.pictureStore != nil && r.turnID != "" && len(r.attachments) > 0 {
		myui.DynamicOn(match.Get, func(current *sentPictures) {
			if current != nil {
				return
			}
			mounted := true
			myui.OnCleanup(func() { mounted = false })
			go func() {
				files, err := a.pictureStore.Load(engine, key, r.turnID)
				a.postUI(func() {
					if !mounted {
						return
					}
					if err != nil {
						a.notifyToast([2]string{"无法读取本机图片", "Could not load local images"}[a.lang.Peek()], "error")
						return
					}
					if len(files) > 0 {
						restored.Set(pictureGroup(engine, key, r.turnID, files))
					}
				})
			}()
		})
	}
	showSender := myui.NewMemo(func() bool {
		sess := a.activeSess.Get()
		if sess.ParentSessionID == "" || a.hasMoreItems.Get() {
			return false
		}
		for _, row := range a.rows.Get() {
			if row.kind == client.ItemUserMessage {
				return row.id == r.id
			}
		}
		return false
	})
	// pictures holds the message's attachments as this device has their pictures, in
	// its order, for the cards and the viewer's moving among them.
	pictures := func() []*protocol.Attachment {
		out := make([]*protocol.Attachment, len(r.attachments))
		p := match.Get()
		if p == nil {
			p = restored.Get()
		}
		if p == nil {
			return out
		}
		for i := range out {
			if f, ok := p.picture(i); ok {
				out[i] = &f
			}
		}
		return out
	}
	pictureAt := func(i int) *protocol.Attachment { return pictures()[i] }
	// Like Zeron: thumbnails and file chips wrap above the bubble, within its width.
	// A card is made anew only once its own picture is at hand, so the reads and
	// dialogs of its siblings go on as another picture arrives.
	myui.Dynamic(func() {
		lang := a.lang.Get()
		if len(r.attachments) == 0 {
			return
		}
		myui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Padding(10, 0, 0, 0)).Children(func() {
			myui.Row().Style(s.Width(s.Percent(80)), s.Wrap(true), s.Justify(s.End), s.Gap(8)).Children(func() {
				for i, name := range r.attachments {
					var local *protocol.Attachment
					myui.DynamicOn(func() attachmentCardKey {
						local = pictureAt(i)
						return attachmentCardKey{local != nil, lang}
					}, func(attachmentCardKey) {
						a.messageAttachment(key, r.turnID, i, name, local, lang, pictures)
					})
				}
			})
		})
	})
	myui.Dynamic(func() {
		text := r.text.Get()
		if strings.TrimSpace(text) == "" {
			return
		}
		bubbleTopPad := float32(10)
		if showSender.Get() {
			a.renderDelegatedSenderCaption(a.activeSess.Peek())
			bubbleTopPad = 2
		}
		var quotes []parsedUserQuote
		bodyText := text
		if hasLeadingQuotePrefix(text) {
			a.compose.sentQuotesRev.Get()
			if rec := a.compose.sentQuotesFor(key, r.turnID, text); rec == nil || !rec.manualPlain {
				quotes, bodyText = parseUserQuotedMessage(text)
			}
		}
		hasBody := strings.TrimSpace(bodyText) != ""
		lang := a.lang.Get()
		canJumpCode := !a.isMobileViewport()
		myui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Padding(bubbleTopPad, 0, 0, 0)).Children(func() {
			bubble := myui.Column().Style(
				s.Radius(18), s.Background(colUserBubble),
				s.BorderWidth(1), s.BorderColor(colUserBubbleBorder),
				s.MaxWidth(s.Percent(80)), s.MinWidth(0), foldMotion,
			)
			bubble.Children(func() {
				if len(quotes) > 0 {
					a.renderUserQuotedBlocks(key, r, quotes, hasBody, lang, canJumpCode)
				}
				if hasBody {
					topPad := float32(9.5)
					if len(quotes) > 0 {
						topPad = 7.5
					}
					bodyStyle := s.Of(
						s.Padding(topPad, 15, 9.5, 15),
						s.FontSize(a.messageFontSize),
						s.FontWeight(s.Regular),
						s.LineHeight(transcriptBodyLineHeight),
						s.TextColor(colTranscriptBody),
						s.MinWidth(0),
					)
					if f := transcriptBodyFont(); f != "" {
						bodyStyle = s.Of(bodyStyle, s.Font(f))
					}
					body := a.userText(bodyText).Style(bodyStyle)
					a.foldMessage(body, r.expanded, 5, 15, 7)
					cut := body.Truncated()
					r.bodyTruncated = cut
					ctx := myui.Current()
					var cancelRecenter func()
					myui.OnCleanup(func() {
						if cancelRecenter != nil {
							cancelRecenter()
							cancelRecenter = nil
						}
						if r.bodyTruncated == cut {
							r.bodyTruncated = nil
						}
					})
					myui.Watch(cut.Get, func(isCut, _ bool) {
						if isCut && r.expandWhenCut && a.find.activeRowID.Peek() == r.id {
							r.expandWhenCut = false
							if !r.expanded.Peek() {
								r.expanded.Set(true)
								if cancelRecenter != nil {
									cancelRecenter()
								}
								cancelRecenter = ctx.After(time.Millisecond, func() {
									cancelRecenter = nil
									if a.find.open.Peek() && a.find.activeRowID.Peek() == r.id {
										a.scrollToFindRow(r.id)
									}
								})
							}
						}
					})
				}
			})
			a.attachFindHighlight(bubble, r.id)
		})
	})
}
