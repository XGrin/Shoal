package ui

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"strings"

	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"
)

// chatImages shows the images a reply shows as pictures, as the Markdown view
// does, but taking a click: a click opens the viewer. The view's own images
// take none, so Options.Block makes the paragraphs of images in their place. One
// that cannot load says why where it would show, and opens the viewer too.
type chatImages struct {
	a     *App
	root  string
	em    float32 // the Markdown body text's size, which the view spaces images by
	cache map[string]*myui.Signal[chatPicture]
}

func newChatImages(a *App, root string, em float32) *chatImages {
	return &chatImages{a: a, root: root, em: em, cache: map[string]*myui.Signal[chatPicture]{}}
}

// chatPicture is a reply's image once its load ended: the picture, or why it
// did not show.
type chatPicture struct {
	src myui.ImageSource
	err error
}

// chatImage is an image of a reply.
type chatImage struct {
	dest, alt, title string
	pending          bool // its destination is still being written
	start            int  // where it is in the source
}

// key tells the image apart among its reply's.
func (r chatImage) key() string { return fmt.Sprintf("%d@%s", r.start, r.dest) }

// block makes block i of d when it is a paragraph of images alone.
func (c *chatImages) block(d *parser.Document, i int) bool {
	refs, ok := paragraphImages(d, i)
	if !ok {
		return false
	}
	c.show(refs, messageImages(d))
	return true
}

// paragraphImages lists the images of block i when it is a paragraph of images
// alone, with the spaces between them, as the Markdown view shows pictures.
func paragraphImages(d *parser.Document, i int) ([]chatImage, bool) {
	if d.Block(i).Kind != parser.Paragraph {
		return nil, false
	}
	in := d.Inlines(i)
	var refs []chatImage
	for k := 0; k < len(in); k = in[k].Next {
		switch in[k].Kind {
		case parser.Image:
			refs = append(refs, chatImage{dest: in[k].Dest, alt: parser.PlainText(in[k+1 : in[k].Next]), title: in[k].Title, pending: in[k].Pending, start: in[k].Start})
		case parser.SoftBreak, parser.LineBreak:
		case parser.Text:
			if strings.TrimSpace(in[k].Text) != "" {
				return nil, false
			}
		default:
			return nil, false
		}
	}
	return refs, len(refs) > 0
}

// messageImages lists the images the reply shows as pictures, in its order, so
// the viewer moves among them.
func messageImages(d *parser.Document) []chatImage {
	var group []chatImage
	for j := 0; j < d.Len(); j++ {
		refs, ok := paragraphImages(d, j)
		if !ok {
			continue
		}
		for _, ref := range refs {
			if !ref.pending {
				group = append(group, ref)
			}
		}
	}
	return group
}

// show makes the paragraph's images; a click on one opens the viewer at its
// place among the reply's.
func (c *chatImages) show(refs, group []chatImage) {
	a := c.a
	lang := a.lang.Get()
	open := myui.NewSignal(false)
	startKey := ""
	items := make([]viewerItem, len(group))
	for i, ref := range group {
		items[i] = c.item(ref)
	}
	a.imageViewer(open, func() []viewerItem { return items }, func() string { return startKey })
	myui.Column().Style(s.Gap(c.em*0.5), s.Align(s.Start)).Children(func() {
		for _, ref := range refs {
			pic := c.image(ref)
			openAt := func() {
				startKey = ref.key()
				open.Set(true)
			}
			myui.Show(func() bool { return pic.Get().src != nil }, func() {
				alt := ref.alt
				if alt == "" {
					alt = [2]string{"图片", "Image"}[lang]
				}
				img := myui.Image(func() myui.ImageSource { return pic.Get().src }).Fit(myui.Contain)
				img.Style(s.MaxWidth(s.Percent(100)), s.Radius(c.em*0.3), s.Dynamic(func() s.Attr {
					if w, h := imageDims(pic.Get().src); w > 0 && h > 0 {
						// Narrowed to the view, it keeps its shape: its height
						// follows its width, as CSS's height: auto.
						return s.Of(s.Height(s.Auto), s.AspectRatio(w/h))
					}
					return s.Of()
				})).Role(myui.RoleButton).Label(alt).Focusable().OnClick(openAt)
				if ref.title != "" {
					img.Tooltip(ref.title)
				}
			}, func() {
				myui.Dynamic(func() {
					text := ref.alt
					if text == "" {
						text = [2]string{"图片", "Image"}[lang]
					}
					reason := imageFailure(pic.Get().err, lang)
					if reason == "" {
						// Its description shows until it loads.
						myui.Row().Style(s.Padding(c.em*0.5, c.em*0.75), s.Radius(c.em*0.3), s.Background(colSurfaceSubtle)).
							Role(myui.RoleImage).Label(text).Children(func() {
							myui.Text(text).Style(s.TextColor(colTextSecondary), s.FontSize(c.em*0.875))
						})
						return
					}
					// One that cannot show says why, and opens the viewer, which
					// says it at length and locates its file.
					myui.Row().Style(s.Padding(c.em*0.5, c.em*0.75), s.Radius(c.em*0.3), s.Background(colSurfaceSubtle), s.Gap(8), s.Align(s.Center), s.Cursor(s.CursorPointer), s.Hover(s.Background(colRowHover))).
						Role(myui.RoleButton).Label(text + "，" + reason).Focusable().OnClick(openAt).Children(func() {
						glyph(icAlert, 14, colTextTertiary)
						myui.Text(text+" · "+reason).Style(s.TextColor(colTextSecondary), s.FontSize(c.em*0.875))
					})
				})
			})
		}
	})
}

// image is ref's once its load ended, which every place showing it shares.
func (c *chatImages) image(ref chatImage) *myui.Signal[chatPicture] {
	if pic, ok := c.cache[ref.dest]; ok {
		return pic
	}
	pic := myui.NewSignal(chatPicture{})
	c.cache[ref.dest] = pic
	if ref.pending {
		return pic
	}
	ctx, root, dest := myui.Current(), c.root, ref.dest
	go func() {
		src, err := loadWorkspaceImage(root, dest)
		ctx.Post(func() { pic.Set(chatPicture{src: src, err: err}) })
	}()
	return pic
}

// item is ref as the viewer shows it, its file locatable in the Files panel.
func (c *chatImages) item(ref chatImage) viewerItem {
	root, dest := c.root, ref.dest
	return viewerItem{
		key:  ref.key(),
		name: workspaceImageName(dest),
		path: dest,
		load: func() (myui.ImageSource, error) { return loadWorkspaceImage(root, dest) },
		data: func() ([]byte, error) {
			real, err := resolveWorkspaceImagePath(root, dest)
			if err != nil {
				return nil, err
			}
			return os.ReadFile(real)
		},
	}
}

// workspaceImageName is the file a picture's destination names, as a title shows it.
func workspaceImageName(raw string) string {
	if isWindowsDrivePath(raw) {
		raw = strings.ReplaceAll(raw, `\`, "/")
	} else if u, err := url.Parse(raw); err == nil {
		raw = u.Path
	}
	return path.Base(raw)
}

// imageFailure says why a reply's picture could not show where it would show: ""
// while it loads, and for one left alone on purpose, as a remote address.
func imageFailure(err error, lang Lang) string {
	if err == nil || errors.Is(err, errLocalImage) {
		return ""
	}
	return viewerFailure(err, lang)
}
