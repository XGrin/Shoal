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

// Attachment bytes stay local to the sending client. The journal stores names in the user
// message, so a message renders its attachments from those and shows thumbnails where it
// has the picture, matched by position so same-named files stay distinct.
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

func (c *composerState) rememberPictures(engine string, key client.SessionKey, turn string, files []protocol.Attachment) {
	if turn == "" {
		return
	}
	p := pictureGroup(engine, key, turn, files)
	// Bound retained image bytes across turns, including large mixed uploads.
	remaining := protocol.MaxAttachmentBytes
	next := []*sentPictures{p}
	for _, f := range p.files {
		if isPicture(f) {
			remaining -= len(f.Data)
		}
	}
	for _, old := range c.pictures.Peek() {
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

func pictureTile(bm *myui.Bitmap, name string, w, h float32) {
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
	open := myui.NewSignal(false)
	myui.ButtonBase().Label(name).Style(s.Width(w), s.Height(h), s.Radius(10), s.Overflow(s.Clip), s.Background(colSurfaceSubtle), s.Cursor(s.CursorPointer), s.Hover(s.Opacity(.85)), chatMotion).OnClick(func() { open.Set(true) }).Children(func() {
		myui.Image(bm).Fit(myui.Cover).Style(s.Width(w), s.Height(h), s.Radius(10))
	})
	myui.DialogBase(open, func(back, panel myui.Element) {
		back.Style(s.Background(s.RGBA(0, 0, 0, .65)))
		panel.Style(s.Width(s.Percent(90)), s.Height(s.Percent(88)), s.Enter(s.Scale(.96), s.Opacity(0)), chatMotion).OnClick(func() { open.Set(false) })
		myui.Image(bm).Fit(myui.Contain).Style(s.Width(s.Fill), s.Height(s.Fill))
	})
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
	myui.Dynamic(func() {
		text := r.text.Get()
		p := match.Get()
		if p == nil {
			p = restored.Get()
		}
		lang := a.lang.Get()
		if len(r.attachments) > 0 {
			// Like Zeron: thumbnails and file chips wrap above the bubble, within its width.
			myui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Padding(10, 0, 0, 0)).Children(func() {
				myui.Row().Style(s.Width(s.Percent(80)), s.Wrap(true), s.Justify(s.End), s.Gap(8)).Children(func() {
					for i, name := range r.attachments {
						if p != nil {
							if f, ok := p.picture(i); ok {
								if bm := a.compose.cachedThumb(f.Data); bm != nil {
									pictureTile(bm, name, 120, 84)
									continue
								}
							}
						}
						attachmentChip(name, chipTranscript, lang, nil)
					}
				})
			})
		}
		if strings.TrimSpace(text) == "" {
			return
		}
		bubbleTopPad := float32(10)
		if showSender.Get() {
			a.renderDelegatedSenderCaption(a.activeSess.Peek())
			bubbleTopPad = 2
		}
		myui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Padding(bubbleTopPad, 0, 0, 0)).Children(func() {
			myui.Column().Style(s.Radius(18), s.Background(colUserBubble), s.MaxWidth(s.Percent(80)), s.MinWidth(0), foldMotion).Children(func() {
				body := a.userText(text).Style(s.Padding(9, 15), s.FontSize(14), s.MinWidth(0))
				a.foldMessage(body, r.expanded, 5, 15, 7)
			})
		})
	})
}
