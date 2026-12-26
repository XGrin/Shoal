package ui

import (
	"context"
	"fmt"
	"net/http"
	"path"
	"strconv"
	"strings"

	"unicode/utf8"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

type attachmentPhase uint8

const (
	attachmentIdle attachmentPhase = iota
	attachmentLoading
	attachmentReady
	attachmentFailed
)

type attachmentView struct {
	phase attachmentPhase
	file  protocol.Attachment
}

// transcriptThumbSide bounds the longer side of a transcript thumbnail's pixels: a
// 120×84 tile at 2× shows a phone screenshot 240 px wide, which 512 leaves at 236.
const transcriptThumbSide = 512

// thumbnailReads is how many originals are read for thumbnails at once, so a list
// of pictures fills in a few at a time instead of one read per mounted card.
const thumbnailReads = 2

// Each mounted card captures its host/session/turn/index. Switching a session or
// unmounting a row cancels its read; a late result cannot populate another card.
// A picture this device has no bytes for is read for its thumbnail as the card is
// made, and what was read joins the session's remembered pictures. A picture the
// card can decode opens in the viewer, moving among the message's pictures.
func (a *App) messageAttachment(key client.SessionKey, turn string, index int, name string, local *protocol.Attachment, lang Lang, pictures func() []*protocol.Attachment) {
	open := myui.NewSignal(false)
	remote := local == nil && turn != "" && attachmentKindFor(name) == kindImage
	initial := attachmentView{}
	switch {
	case local != nil:
		initial = attachmentView{phase: attachmentReady, file: *local}
	case remote:
		initial = attachmentView{phase: attachmentLoading}
	}
	loaded := myui.NewSignalFunc(initial, nil)
	busy := myui.NewSignal(false)
	ctx := myui.Current()
	mounted := true
	var cancel context.CancelFunc
	var generation uint64
	var background bool // the read in flight is a thumbnail's, which waits for its turn
	var held *protocol.Attachment
	stop := func() {
		generation++
		if cancel != nil {
			cancel()
			cancel = nil
		}
	}
	myui.OnCleanup(func() { mounted = false; stop() })
	remember := func(file protocol.Attachment) {
		files := make([]protocol.Attachment, index+1)
		files[index] = file
		a.compose.rememberPictures(a.hostByIDPeek(key.HostID).EngineID, key, turn, files)
	}
	myui.Watch(open.Get, func(shown, _ bool) {
		if shown {
			return
		}
		if !remote {
			stop()
			loaded.Set(initial)
			return
		}
		// Remembering makes the row anew, which would close the dialog: a picture
		// read while it shows is kept until it closes.
		if held != nil {
			file := *held
			held = nil
			remember(file)
		}
	})
	load := func(thumbnail bool) {
		stop()
		reader, ok := a.client.(client.AttachmentReader)
		if !ok {
			loaded.Set(attachmentView{phase: attachmentFailed})
			a.notifyToast([2]string{"无法读取附件", "Could not load attachment"}[lang], "error")
			return
		}
		readCtx, done := context.WithCancel(context.Background())
		cancel = done
		seq := generation
		background = thumbnail
		loaded.Set(attachmentView{phase: attachmentLoading})
		go func() {
			defer done()
			if thumbnail {
				select {
				case a.thumbReads <- struct{}{}:
					defer func() { <-a.thumbReads }()
				case <-readCtx.Done():
					return
				}
			}
			file, err := reader.ReadAttachment(readCtx, key, turn, index)
			ctx.Post(func() {
				if !mounted || seq != generation {
					return
				}
				if err != nil {
					loaded.Set(attachmentView{phase: attachmentFailed})
					if thumbnail {
						a.notifyToast(formatClientErr(a.strPeek(), err), "error")
					} else {
						a.setClientErr(err)
					}
					return
				}
				if file.Name != name {
					loaded.Set(attachmentView{phase: attachmentFailed})
					a.notifyToast([2]string{"附件信息不一致", "Attachment metadata changed"}[lang], "error")
					return
				}
				loaded.Set(attachmentView{phase: attachmentReady, file: file})
				if remote && isPicture(file) {
					a.compose.cachedThumb(file.Data, transcriptThumbSide)
					if open.Peek() {
						held = &file
					} else {
						remember(file)
					}
				}
			})
		}()
	}
	if remote {
		// A view may not write signals: the thumbnail's read starts once the card is made.
		ctx.Post(func() {
			if mounted {
				load(true)
			}
		})
	}
	// viewerItems is the message's decodable pictures as they stand, this card's
	// read in its place. The viewer opens at the card's own picture, wherever it
	// is in the group by the time the viewer shows, and follows it by key.
	viewerItems := func() []viewerItem {
		var items []viewerItem
		files := pictures()
		for i := range max(len(files), index+1) {
			var f *protocol.Attachment
			if i < len(files) {
				f = files[i]
			}
			if i == index && loaded.Peek().phase == attachmentReady {
				file := loaded.Peek().file
				f = &file
			}
			if f == nil || !isPicture(*f) || a.compose.cachedThumb(f.Data, transcriptThumbSide) == nil {
				continue
			}
			items = append(items, attachmentViewerItem(*f, strconv.Itoa(i)))
		}
		return items
	}
	show := func() {
		open.Set(true)
		switch loaded.Peek().phase {
		case attachmentReady:
		case attachmentLoading:
			// A tapped picture does not wait behind other thumbnails' reads.
			if background {
				load(false)
			}
		default:
			load(false)
		}
	}
	chip := func() {
		attachmentChip(name, chipTranscript, lang, nil).Focusable().Role(myui.RoleButton).Label(name).OnClick(show).Style(s.Cursor(s.CursorPointer))
	}
	switch {
	case local != nil:
		if bm := a.compose.cachedThumb(local.Data, transcriptThumbSide); bm != nil {
			pictureButton(bm, name, 120, 84, show)
		} else {
			chip()
		}
	case remote:
		myui.Dynamic(func() {
			switch view := loaded.Get(); view.phase {
			case attachmentReady:
				if bm := a.compose.cachedThumb(view.file.Data, transcriptThumbSide); bm != nil {
					pictureButton(bm, name, 120, 84, show)
				} else {
					chip()
				}
			case attachmentFailed:
				picturePlaceholder(name, lang, true, func() { load(false) })
			default:
				picturePlaceholder(name, lang, false, show)
			}
		})
	default:
		chip()
	}
	act := func(save bool) {
		if busy.Peek() {
			return
		}
		file := loaded.Peek().file
		busy.Set(true)
		go func() {
			saved := false
			var err error
			if save {
				saved, err = a.saveAttachment(file)
			} else {
				err = a.openAttachment(file)
			}
			ctx.Post(func() {
				if !mounted {
					return
				}
				busy.Set(false)
				if err != nil {
					a.setClientErr(err)
				} else if saved {
					a.notifyToast([2]string{"附件已保存", "Attachment saved"}[lang], "success")
				}
			})
		}()
	}
	myui.DialogBase(open, func(back, panel myui.Element) {
		back.Style(s.Background(colBackdrop))
		compact, safe := compactPicker(), myui.Current().SafeArea()
		dialogLabel := name
		if dialogLabel == "" {
			dialogLabel = [2]string{"附件查看器", "Attachment viewer"}[lang]
		}
		panel.Label(dialogLabel).Style(
			s.Dynamic(func() s.Attr {
				if a.shownPicture(loaded.Get()) {
					return viewerPanel(compact(), safe.Get())
				}
				return s.Of(s.Width(s.Percent(92)), s.MaxWidth(800), s.Height(s.Percent(80)), s.Radius(rheaRadiusPane))
			}),
			s.Background(colSurfaceRaised),
			s.BorderWidth(1), s.BorderColor(colHairlineFirm), s.Shadow(colMenuShadow),
			s.Direction(s.Vertical), s.Overflow(s.Clip),
			dialogMotion(),
		)
		panel.Children(func() {
			// A picture the card can decode shows in the viewer; the rest is an
			// attachment's dialog, for what does not.
			myui.Show(func() bool { return a.shownPicture(loaded.Get()) }, func() {
				a.viewerBody(panel, viewerItems, func() string { return strconv.Itoa(index) }, open, lang)
			})
			myui.Show(func() bool { return !a.shownPicture(loaded.Get()) }, func() {
				myui.Row().Style(
					s.Padding(12, 16), s.Gap(10), s.Align(s.Center), s.NoShrink(true),
					s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
				).Children(func() {
					myui.Text(name).Role(myui.RoleHeading).Level(2).Style(s.FontSize(14), s.FontWeight(s.Medium), s.Grow(1), s.MinWidth(0), s.MaxLines(1))
					iconBtn(icClose, [2]string{"关闭附件", "Close attachment"}[lang], func() { open.Set(false) })
				})
				myui.Dynamic(func() {
					view := loaded.Get()
					myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(12, 16)).Children(func() {
						switch view.phase {
						case attachmentReady:
							file := view.file
							if text, ok := attachmentText(file); ok {
								myui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
									myui.Text(text).Selectable().Style(s.Font("monospace"), s.FontSize(13), s.Width(s.Fill))
								})
							} else {
								myui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(12)).Children(func() {
									glyph(attachmentKindFor(name).icon, 36, colTextSecondary)
									myui.Text(fmt.Sprintf("%.1f MiB", float64(len(file.Data))/(1<<20))).Style(s.FontSize(12), s.TextColor(colTextSecondary))
								})
							}
						case attachmentLoading:
							panelLoading([2]string{"加载中…", "Loading…"}[lang])
						case attachmentFailed:
							panelButton([2]string{"重试", "Retry"}[lang], func() { load(false) })
						}
					})
					if view.phase == attachmentReady {
						myui.Row().Style(
							s.Padding(12, 16), s.Gap(8), s.Justify(s.End), s.NoShrink(true),
							s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
						).Children(func() {
							if a.openAttachment != nil && nativeAttachmentPreview(name) {
								panelButton([2]string{"用其他应用打开", "Open with another app"}[lang], func() { act(false) }).Disabled(busy.Get)
							}
							if a.saveAttachment != nil {
								panelButton([2]string{"下载", "Download"}[lang], func() { act(true) }).Disabled(busy.Get)
							}
						})
					}
				})
			})
		})
	})
}

// shownPicture tells whether an attachment ready to show is a picture this device
// can decode, which shows in the viewer.
func (a *App) shownPicture(view attachmentView) bool {
	return view.phase == attachmentReady && isPicture(view.file) && a.compose.cachedThumb(view.file.Data, transcriptThumbSide) != nil
}

// picturePlaceholder holds a transcript thumbnail's place while its picture is
// read, and after the read failed, with a retry.
func picturePlaceholder(name string, lang Lang, failed bool, click func()) {
	el := myui.ButtonBase().Label(name).Style(s.Width(120), s.Height(84), s.Radius(rheaRadiusField), s.Overflow(s.Clip), s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline), s.Cursor(s.CursorPointer), s.Hover(s.Opacity(.85)), chatMotion).OnClick(click)
	el.Children(func() {
		if !failed {
			myui.Spinner().Style(s.Width(16), s.Height(16))
			return
		}
		el.Label([2]string{"重试 ", "Retry "}[lang] + name)
		myui.Column().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
			glyph(icAlert, 18, colTextSecondary)
			myui.Text([2]string{"重试", "Retry"}[lang]).Style(s.FontSize(11), s.TextColor(colTextSecondary))
		})
	})
}

func attachmentText(file protocol.Attachment) (string, bool) {
	// A small text document is displayed literally, never interpreted as markup.
	if len(file.Data) > 256<<10 || !strings.HasPrefix(http.DetectContentType(file.Data), "text/") || !utf8.Valid(file.Data) || strings.ContainsRune(string(file.Data), 0) {
		return "", false
	}
	return string(file.Data), true
}

func nativeAttachmentPreview(name string) bool {
	// Explicit native viewing is limited to document/media formats. Executables,
	// scripts and unknown file types are available through the download action.
	switch strings.ToLower(path.Ext(name)) {
	case ".pdf", ".doc", ".docx", ".rtf", ".odt", ".pages", ".xls", ".xlsx", ".numbers", ".ppt", ".pptx", ".key", ".png", ".jpg", ".jpeg", ".gif", ".webp", ".heic", ".heif", ".avif", ".bmp", ".mp3", ".wav", ".m4a", ".aac", ".flac", ".ogg", ".mp4", ".mov", ".mkv", ".avi", ".webm":
		return true
	}
	return false
}
