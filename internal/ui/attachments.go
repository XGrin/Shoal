package ui

import (
	"context"
	"fmt"
	"net/http"
	"path"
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

// Each mounted card captures its host/session/turn/index. Switching a session or
// unmounting a row cancels its read; a late result cannot populate another card.
func (a *App) messageAttachment(key client.SessionKey, turn string, index int, name string, local *protocol.Attachment, lang Lang) {
	open := myui.NewSignal(false)
	initial := attachmentView{}
	if local != nil {
		initial = attachmentView{phase: attachmentReady, file: *local}
	}
	loaded := myui.NewSignalFunc(initial, nil)
	busy := myui.NewSignal(false)
	ctx := myui.Current()
	mounted := true
	var cancel context.CancelFunc
	var generation uint64
	stop := func() {
		generation++
		if cancel != nil {
			cancel()
			cancel = nil
		}
	}
	myui.OnCleanup(func() { mounted = false; stop() })
	myui.Watch(open.Get, func(shown, _ bool) {
		if !shown {
			stop()
			loaded.Set(initial)
		}
	})
	load := func() {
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
		loaded.Set(attachmentView{phase: attachmentLoading})
		go func() {
			defer done()
			file, err := reader.ReadAttachment(readCtx, key, turn, index)
			ctx.Post(func() {
				if !mounted || seq != generation {
					return
				}
				if err != nil {
					loaded.Set(attachmentView{phase: attachmentFailed})
					a.setClientErr(err)
					return
				}
				if file.Name != name {
					loaded.Set(attachmentView{phase: attachmentFailed})
					a.notifyToast([2]string{"附件信息不一致", "Attachment metadata changed"}[lang], "error")
					return
				}
				loaded.Set(attachmentView{phase: attachmentReady, file: file})
			})
		}()
	}
	show := func() {
		open.Set(true)
		if loaded.Peek().phase != attachmentReady {
			load()
		}
	}
	if local != nil {
		if bm := a.compose.cachedThumb(local.Data); bm != nil {
			pictureButton(bm, name, 120, 84, show)
		} else {
			attachmentChip(name, chipTranscript, lang, nil).Focusable().Role(myui.RoleButton).Label(name).OnClick(show).Style(s.Cursor(s.CursorPointer))
		}
	} else {
		attachmentChip(name, chipTranscript, lang, nil).Focusable().Role(myui.RoleButton).Label(name).OnClick(show).Style(s.Cursor(s.CursorPointer))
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
		back.Style(s.Background(s.RGBA(0, 0, 0, .45)))
		panel.Style(s.Width(s.Percent(92)), s.MaxWidth(800), s.Height(s.Percent(80)), s.Radius(12), s.Background(colCanvasBg), s.Direction(s.Vertical), s.Overflow(s.Clip))
		panel.Children(func() {
			myui.Row().Style(s.Padding(12, 16), s.Gap(10), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				myui.Text(name).Style(s.FontSize(14), s.FontWeight(s.Medium), s.Grow(1), s.MinWidth(0), s.MaxLines(1))
				iconBtn(icClose, [2]string{"关闭附件", "Close attachment"}[lang], func() { open.Set(false) })
			})
			myui.Dynamic(func() {
				view := loaded.Get()
				myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(12, 16)).Children(func() {
					switch view.phase {
					case attachmentReady:
						file := view.file
						if isPicture(file) {
							if bm := a.compose.cachedThumb(file.Data); bm != nil {
								myui.Image(bm).Fit(myui.Contain).Style(s.Width(s.Fill), s.Height(s.Fill))
							}
						} else if text, ok := attachmentText(file); ok {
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
						myui.Text([2]string{"加载中…", "Loading…"}[lang]).Style(s.FontSize(13), s.TextColor(colTextSecondary))
					case attachmentFailed:
						panelButton([2]string{"重试", "Retry"}[lang], load)
					}
				})
				if view.phase == attachmentReady {
					myui.Row().Style(s.Padding(12, 16), s.Gap(8), s.Justify(s.End), s.NoShrink(true)).Children(func() {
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
