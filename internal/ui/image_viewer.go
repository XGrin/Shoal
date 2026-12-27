package ui

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

// Every picture opens in one viewer: an attachment's thumbnail, a composer tile
// or an image of a reply. It shows a picture fitted to its window, zooms it by
// wheel, pinch or buttons about a point, pans it by drag, and moves among the
// pictures of one message.

// viewerItem is one picture of a viewer's group.
type viewerItem struct {
	// key tells the picture apart in its group, where its place may change as
	// pictures join: the viewer follows the key, so the title, the picture and
	// a saved copy are always the same one.
	key  string
	name string // the title
	// path is a workspace picture's Markdown destination, which the Files panel
	// locates; a picture without a source file leaves it empty.
	path string
	// load decodes the picture off the UI thread; data gives the bytes a copy
	// is saved from.
	load func() (myui.ImageSource, error)
	data func() ([]byte, error)
}

// attachmentViewerItem shows an attachment this device has the bytes of, at key.
func attachmentViewerItem(file protocol.Attachment, key string) viewerItem {
	return viewerItem{
		key:  key,
		name: file.Name,
		load: func() (myui.ImageSource, error) {
			bm, err := myui.DecodeBitmap(file.Data)
			if err != nil {
				return nil, errImageFormat
			}
			return bm, nil
		},
		data: func() ([]byte, error) { return file.Data, nil },
	}
}

// imageDims gives a picture's size in DIPs, 0 when it has none.
func imageDims(src myui.ImageSource) (w, h float32) {
	switch pic := src.(type) {
	case *myui.Bitmap:
		iw, ih := pic.Size()
		return float32(iw), float32(ih)
	case *myui.SVG:
		return pic.Size()
	}
	return 0, 0
}

// viewerFailure says why a picture could not show.
func viewerFailure(err error, lang Lang) string {
	switch {
	case errors.Is(err, errImageOversized):
		return [2]string{"文件过大，超过 8 MiB", "The file is too large, over 8 MiB"}[lang]
	case errors.Is(err, errImageDimensions):
		return [2]string{"图片尺寸过大，最长边 16384 像素、不超过 1200 万像素", "The picture is too large, over 16384 on a side or 12 megapixels"}[lang]
	case errors.Is(err, errImageFormat):
		return [2]string{"无法解码此格式，支持 PNG、JPEG、GIF 和 SVG", "Cannot decode this format; PNG, JPEG, GIF and SVG are supported"}[lang]
	case errors.Is(err, errImageMissing):
		return [2]string{"文件不存在或无法读取", "The file is missing or cannot be read"}[lang]
	}
	return [2]string{"无法读取文件", "Could not read the file"}[lang]
}

// imageViewer shows the pictures of items one at a time, starting with the one
// whose key is start's each time it opens, and closes as open does. start is read
// as the viewer shows, so the group may have grown since the picture was tapped.
func (a *App) imageViewer(open *myui.Signal[bool], items func() []viewerItem, start func() string) {
	compact, safe := compactPicker(), myui.Current().SafeArea()
	myui.DialogBase(open, func(back, panel myui.Element) {
		lang := a.lang.Peek()
		back.Style(s.Background(colBackdrop))
		panel.Label([2]string{"图片查看器", "Image viewer"}[lang]).Style(s.Dynamic(func() s.Attr { return viewerPanel(compact(), safe.Get()) }), viewerSurface)
		panel.Children(func() { a.viewerBody(panel, items, start, open, lang) })
	})
}

// viewerSurface is the viewer panel's look: a floating card that scales in and out.
var viewerSurface = s.Of(
	s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm), s.Shadow(colMenuShadow),
	s.Direction(s.Vertical), s.Overflow(s.Clip), dialogMotion(),
)

// viewerPanel is how the viewer fills the window: all of it on a phone, keeping
// its safe areas clear, and 92% × 88% elsewhere.
func viewerPanel(compact bool, in myui.Insets) s.Attr {
	if compact {
		return s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Radius(0), s.Padding(in.Top, in.Right, in.Bottom, in.Left))
	}
	return s.Of(s.Width(s.Percent(92)), s.Height(s.Percent(88)), s.Radius(rheaRadiusPane))
}

// viewerBody is the viewer inside an open dialog's panel: the title with the
// picture's size and its place in its group, the picture, and the actions. The
// picture showing is known by its key, which keeps it as its group changes; zoom
// and pan start over with each picture, and a scale of 0 fits it to the viewport.
// The arrow keys move among the pictures, - and = zoom, 0 fits and 1 shows the
// actual size.
func (a *App) viewerBody(panel myui.Element, items func() []viewerItem, start func() string, open *myui.Signal[bool], lang Lang) {
	ctx := myui.Current()
	// The picture opened is known by its key from the tap on, wherever it is in
	// the group by now; the group may still grow while it shows.
	shown := myui.NewSignal(start())
	scale := myui.NewSignal(float32(0))
	panX, panY := myui.NewSignal(float32(0)), myui.NewSignal(float32(0))
	src := myui.NewSignal[myui.ImageSource](nil)
	failed := myui.NewSignal("")
	dragging, busy := myui.NewSignal(false), myui.NewSignal(false)
	alive := true
	myui.OnCleanup(func() { alive = false })
	gen := 0
	// index is the showing picture's place in its group, -1 once it left it.
	index := func() int {
		return slices.IndexFunc(items(), func(it viewerItem) bool { return it.key == shown.Get() })
	}
	count := func() int { return len(items()) }
	// current is the picture showing, which the title and the actions follow; its
	// key is empty once it left its group.
	current := func() viewerItem {
		if i := index(); i >= 0 {
			return items()[i]
		}
		return viewerItem{}
	}
	myui.Watch(shown.Get, func(key, _ string) {
		scale.Set(0)
		panX.Set(0)
		panY.Set(0)
		src.Set(nil)
		failed.Set("")
		item := current()
		if item.key == "" {
			failed.Set([2]string{"图片已不可用", "The picture is no longer available"}[lang])
			return
		}
		gen++
		g := gen
		go func() {
			pic, err := item.load()
			ctx.Post(func() {
				if !alive || g != gen {
					return
				}
				if err != nil {
					failed.Set(viewerFailure(err, lang))
					return
				}
				src.Set(pic)
			})
		}()
	})
	close := func() { open.Set(false) }
	zoomAnnouncer := newStatusAnnouncer(200 * time.Millisecond)
	announceZoom := func(z float32) {
		pct := int(math.Round(float64(z * 100)))
		zoomAnnouncer.Say(fmt.Sprintf([2]string{"缩放 %d%%", "Zoom %d%%"}[lang], pct))
	}
	// step moves by d among the pictures, read as they stand. Reaching an end
	// disables its button, which would leave the focus nowhere; the panel takes
	// it, keeping the keys.
	step := func(d int) {
		list := myui.Untrack(items)
		i := slices.IndexFunc(list, func(it viewerItem) bool { return it.key == shown.Peek() })
		next := min(max(i+d, 0), len(list)-1)
		if next >= 0 {
			shown.Set(list[next].key)
			if next != i {
				announceStatus(ctx, fmt.Sprintf([2]string{"第 %d / %d 张：%s", "Image %d of %d: %s"}[lang], next+1, len(list), list[next].name))
			}
		}
		if next == 0 || next == len(list)-1 {
			panel.Focus()
		}
	}

	myui.Row().Style(s.Padding(12, 16), s.Gap(10), s.Align(s.Center), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline)).Children(func() {
		myui.Show(func() bool { return count() > 1 }, func() {
			iconBtn(icChevLeft, [2]string{"上一个", "Previous"}[lang], func() { step(-1) }).Disabled(func() bool { return index() == 0 })
			myui.Text(func() string { return fmt.Sprintf("%d / %d", index()+1, count()) }).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.NoShrink(true), s.MinWidth(38), s.TextAlign(s.Center))
			iconBtn(icChevRight, [2]string{"下一个", "Next"}[lang], func() { step(1) }).Disabled(func() bool { return index() == count()-1 })
		})
		myui.Text(func() string { return current().name }).Role(myui.RoleHeading).Level(2).Style(s.FontSize(14), s.FontWeight(s.Medium), s.Grow(1), s.MinWidth(0), s.MaxLines(1))
		myui.Show(func() bool { w, h := imageDims(src.Get()); return w > 0 && h > 0 }, func() {
			myui.Text(func() string { w, h := imageDims(src.Get()); return fmt.Sprintf("%d × %d", int(w), int(h)) }).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.NoShrink(true))
		})
		iconBtn(icClose, [2]string{"关闭查看器", "Close viewer"}[lang], close)
	})
	var viewport myui.Element
	viewport = myui.Column().Busy(func() bool { return src.Get() == nil && failed.Get() == "" }).Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip), s.Align(s.Center), s.Justify(s.Center),
		s.Background(colSurfaceSubtle),
		s.Dynamic(func() s.Attr {
			if dragging.Get() {
				return s.Cursor(s.CursorGrabbing)
			}
			return s.Cursor(s.CursorGrab)
		}),
	)
	size := viewport.Size()
	// fit is the factor fitting the picture in the viewport, and the one it shows
	// at while fitted.
	fit := func() float32 {
		w, h := imageDims(src.Get())
		if w <= 0 || h <= 0 {
			return 1
		}
		return min(size.Get().Width/w, size.Get().Height/h)
	}
	factor := func() float32 {
		if z := scale.Get(); z > 0 {
			return z
		}
		return fit()
	}
	// zoomAt scales by f about the viewport's point (px, py), which keeps the
	// picture's point under it there.
	zoomAt := func(px, py, f float32) {
		w, h := imageDims(src.Get())
		if w <= 0 || h <= 0 {
			return
		}
		z, vw, vh, fitted := factor(), size.Get().Width, size.Get().Height, fit()
		next := min(max(z*f, min(0.1, fitted/10)), max(16, fitted*10))
		cx, cy := vw/2+panX.Get(), vh/2+panY.Get()
		scale.Set(next)
		panX.Set(px - (px-cx)*next/z)
		panY.Set(py - (py-cy)*next/z)
		announceZoom(next)
	}
	zoomBy := func(f float32) { zoomAt(size.Get().Width/2, size.Get().Height/2, f) }
	fitWindow := func() {
		scale.Set(0)
		panX.Set(0)
		panY.Set(0)
		announceZoom(myui.Untrack(fit))
	}
	actualSize := func() {
		scale.Set(1)
		panX.Set(0)
		panY.Set(0)
		announceZoom(1)
	}
	const panStep float32 = 64
	panBy := func(dx, dy float32) {
		if scale.Peek() <= 0 {
			return
		}
		panX.Set(panX.Peek() + dx)
		panY.Set(panY.Peek() + dy)
	}
	centerPan := func() {
		panX.Set(0)
		panY.Set(0)
	}
	panel.Focusable().OnKey(func(k myui.KeyEvent) bool {
		if k.Mods == myui.Shift && scale.Peek() > 0 {
			switch k.Key {
			case myui.KeyLeft:
				panBy(panStep, 0)
			case myui.KeyRight:
				panBy(-panStep, 0)
			case myui.KeyUp:
				panBy(0, panStep)
			case myui.KeyDown:
				panBy(0, -panStep)
			default:
				return false
			}
			return true
		}
		if k.Mods != 0 {
			return false
		}
		switch k.Key {
		case myui.KeyLeft:
			step(-1)
		case myui.KeyRight:
			step(1)
		case myui.KeyMinus:
			zoomBy(1 / 1.25)
		case myui.KeyEqual:
			zoomBy(1.25)
		case myui.Key0:
			fitWindow()
		case myui.Key1:
			actualSize()
		default:
			return false
		}
		return true
	})

	var last myui.Point
	viewport.OnScroll(func(ev myui.ScrollEvent) bool {
		zoomAt(ev.X, ev.Y, float32(math.Pow(1.0025, -float64(ev.DY))))
		return true
	}).OnPinch(func(pn myui.Pinch) { zoomAt(pn.X, pn.Y, pn.Scale) }).OnPointer(func(ev myui.PointerEvent) {
		switch ev.Kind {
		case myui.PointerPress:
			dragging.Set(true)
			last = ev.Window
		case myui.PointerMove:
			// A fitted picture has nowhere to go; zooming leaves fit first.
			if dragging.Get() && scale.Get() > 0 {
				panX.Set(panX.Get() + ev.Window.X - last.X)
				panY.Set(panY.Get() + ev.Window.Y - last.Y)
			}
			last = ev.Window
		case myui.PointerRelease, myui.PointerCancel:
			dragging.Set(false)
		}
	})
	viewport.Children(func() {
		myui.Show(func() bool { return src.Get() != nil }, func() {
			myui.Box().Style(s.Dynamic(func() s.Attr {
				w, h := imageDims(src.Get())
				z := factor()
				return s.Of(s.Width(w*z), s.Height(h*z), s.Translate(panX.Get(), panY.Get()))
			})).Children(func() {
				myui.Image(src).Fit(myui.Contain).Style(s.Width(s.Fill), s.Height(s.Fill)).Label(func() string { return current().name })
			})
		})
		myui.Show(func() bool { return src.Get() == nil && failed.Get() == "" }, func() {
			panelLoading([2]string{"加载中…", "Loading…"}[lang])
		})
		// Made as a failure shows, which resets before each load, so its reason is
		// the one shown.
		myui.Show(func() bool { return failed.Get() != "" }, func() {
			liveAlert(myui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(20), s.Gap(8))).Children(func() {
				emptyMessage(icAlert, [2]string{"无法显示图片", "Could not show the picture"}[lang], failed.Peek())
			})
		})
	})

	shell := a.shellApp()
	myui.Row().Style(s.Padding(10, 16), s.Gap(10), s.Align(s.Center), s.Justify(s.End), s.Wrap(true), s.NoShrink(true), s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline)).Children(func() {
		myui.Show(func() bool { return scale.Get() > 0 }, func() {
			myui.Row().Style(s.Gap(2), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				iconBtn(icChevLeft, [2]string{"向左平移", "Pan left"}[lang], func() { panBy(panStep, 0) })
				iconBtn(icChevUp, [2]string{"向上平移", "Pan up"}[lang], func() { panBy(0, panStep) })
				iconBtn(icRefresh, [2]string{"复位居中", "Center image"}[lang], centerPan)
				iconBtn(icChevDown, [2]string{"向下平移", "Pan down"}[lang], func() { panBy(0, -panStep) })
				iconBtn(icChevRight, [2]string{"向右平移", "Pan right"}[lang], func() { panBy(-panStep, 0) })
			})
		})
		myui.Row().Style(s.Gap(2), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			iconBtn(icMinus, [2]string{"缩小", "Zoom out"}[lang], func() { zoomBy(1 / 1.25) })
			myui.Text(func() string { return fmt.Sprintf("%d%%", int(math.Round(float64(factor()*100)))) }).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.MinWidth(42), s.TextAlign(s.Center), s.NoShrink(true))
			iconBtn(icPlus, [2]string{"放大", "Zoom in"}[lang], func() { zoomBy(1.25) })
			myui.Box().Style(s.Width(6))
			segmentedRadioTrack(false, func() {
				segmentedRadio(func() string { return [2]string{"适合", "Fit"}[lang] }, func() bool { return scale.Get() == 0 }, fitWindow)
				segmentedRadio(func() string { return [2]string{"实际大小", "Actual size"}[lang] }, func() bool { return scale.Get() == 1 }, actualSize)
			})
		})
		myui.Show(func() bool { return current().key != "" && shell.dataDir != "" }, func() {
			save := [2]string{"另存为", "Save as"}[lang]
			iconBtn(icDownload, save, func() {
				item := myui.Untrack(current)
				busy.Set(true)
				a.saveViewerPicture(ctx, item, lang, func() { busy.Set(false) })
			}).Disabled(busy.Get).Busy(busy.Get)
		})
		myui.Show(func() bool { item := current(); return item.key != "" && item.path != "" }, func() {
			panelButton([2]string{"在文件面板中显示", "Show in Files panel"}[lang], func() {
				open.Set(false)
				a.openWorkspaceFile(myui.Untrack(current).path)
			})
		})
	})
}

// saveViewerPicture saves a copy of item with the sent pictures, then shows it
// in the file manager, or says where it went where there is none to show it in.
func (a *App) saveViewerPicture(ctx *myui.Context, item viewerItem, lang Lang, done func()) {
	shell := a.shellApp()
	go func() {
		path, err := writeSavedPicture(client.PictureDir(shell.dataDir), item)
		ctx.Post(func() {
			done()
			switch {
			case err != nil:
				a.notifyToast([2]string{"另存失败", "Could not save the copy"}[lang], "error")
			case shell.revealPath != nil:
				announceStatus(ctx, fmt.Sprintf([2]string{"已另存到 %s", "Saved to %s"}[lang], filepath.Dir(path)))
				shell.revealPath(path)
			default:
				a.notifyToast(fmt.Sprintf([2]string{"已另存到 %s", "Saved to %s"}[lang], filepath.Dir(path)), "success")
			}
		})
	}()
}

// writeSavedPicture saves item's bytes under its name in dir, the one the sent
// pictures are kept in, as "name (2).ext" when the name is taken, and returns
// the copy's path.
func writeSavedPicture(dir string, item viewerItem) (string, error) {
	data, err := item.data()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	name, err := freeName(root, filepath.Base(item.name))
	if err != nil {
		return "", err
	}
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		root.Remove(name)
		return "", err
	}
	if err := f.Close(); err != nil {
		root.Remove(name)
		return "", err
	}
	return filepath.Join(dir, filepath.FromSlash(name)), nil
}

// freeName is name as it is in root, or "name (2).ext", "name (3).ext"… as the
// ones before it are taken.
func freeName(root *os.Root, name string) (string, error) {
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for n := 1; ; n++ {
		candidate := name
		if n > 1 {
			candidate = fmt.Sprintf("%s (%d)%s", base, n, ext)
		}
		_, err := root.Stat(candidate)
		if errors.Is(err, os.ErrNotExist) {
			return candidate, nil
		}
		if err != nil {
			return "", err
		}
	}
}
