package ui

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

var (
	viewerRed  = color.RGBA{R: 235, G: 25, B: 35, A: 255}
	viewerBlue = color.RGBA{R: 25, G: 90, B: 235, A: 255}
)

// viewerPictures is a message's attachment of a text file and two pictures of
// different sizes, the pictures at positions 1 and 2.
func viewerPictures(t *testing.T) []protocol.Attachment {
	t.Helper()
	return []protocol.Attachment{
		{Name: "notes.txt", MIME: protocol.FileMIME, Data: []byte("hi")},
		{Name: "a.png", MIME: "image/png", Data: solidPNGBytes(t, 8, 6, viewerRed)},
		{Name: "b.png", MIME: "image/png", Data: solidPNGBytes(t, 12, 10, viewerBlue)},
	}
}

// mountPictures mounts a user message whose pictures this device remembers, as a
// window of width × 760.
func mountPictures(t *testing.T, a *App, files []protocol.Attachment, width float32) (*myui.Tester, client.SessionKey) {
	t.Helper()
	key := client.SessionKey{HostID: "tablet", SessionID: "session"}
	a.activeKey.Set(key)
	a.compose.rememberPictures("", key, "turn", files)
	row := newTranscriptRow(client.Item{Kind: client.ItemUserMessage, TurnID: "turn", Attachments: protocol.AttachmentNames(files)})
	tt := newUITester(t, func() {
		a.ctx = myui.Current()
		a.setupToastViewport()
		myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { a.userMessageBody(row) })
	}, width, 760)
	t.Cleanup(tt.Close)
	noUntrackedReads(t, tt)
	settleFrames(tt)
	return tt, key
}

// noUntrackedReads fails the test if the view read a signal outside a binding or
// an Untrack, as a handler reading with Get does: the viewer's handlers read the
// group as it stands.
func noUntrackedReads(t *testing.T, tt *myui.Tester) {
	t.Cleanup(func() {
		if reads := slices.Compact(slices.Clone(tt.Untracked())); len(reads) > 0 {
			t.Errorf("signal reads outside a binding:\n%s", strings.Join(reads, "\n"))
		}
	})
}

// viewerPicture waits for the viewer to show the picture named name, its title
// reading dims and its position pos in its group when it has one, and returns
// the picture's box once the viewer's enter transition has settled.
func viewerPicture(t *testing.T, tt *myui.Tester, name, dims, pos string) myui.Rect {
	t.Helper()
	var info myui.AccessInfo
	waitForUI(t, tt, 3*time.Second, "viewer showing "+name, func() bool {
		if !tt.HasText(dims) || (pos != "" && !tt.HasText(pos)) {
			return false
		}
		var ok bool
		info, ok = tt.AccessByRole(myui.RoleImage, name)
		return ok && info.Bounds.W > 0
	})
	if tt.Animating() {
		tt.Advance(250 * time.Millisecond)
		settleFrames(tt)
		if settled, ok := tt.AccessByRole(myui.RoleImage, name); ok {
			info = settled
		}
	}
	return info.Bounds
}

func nearly(a, b, tolerance float32) bool {
	d := a - b
	return d < tolerance && d > -tolerance
}

func TestViewerMovesAmongAttachmentPictures(t *testing.T) {
	for _, width := range []float32{390, 1100} {
		t.Run(map[float32]string{390: "phone", 1100: "desktop"}[width], func(t *testing.T) {
			files := viewerPictures(t)
			a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
			tt, _ := mountPictures(t, a, files, width)
			for _, name := range []string{"a.png", "b.png"} {
				if r, ok := tt.Find(name); !ok || r.W != 120 || r.H != 84 {
					t.Fatalf("%s thumbnail: rect=%v ok=%v", name, r, ok)
				}
			}
			// The viewer opens fitted, at the picture tapped, among the message's two pictures.
			if err := tt.Click("a.png"); err != nil {
				t.Fatal(err)
			}
			first := viewerPicture(t, tt, "a.png", "8 × 6", "1 / 2")
			if !nearly(first.W/first.H, 8.0/6, .02) || first.W < 300 {
				t.Fatalf("a.png not fitted to the window: %v", first)
			}
			if r, ok := tt.Find("关闭查看器"); !ok || r.X < 0 || r.X+r.W > width {
				t.Fatalf("close button outside the window: %v ok=%v", r, ok)
			}
			if err := tt.Click("下一个"); err != nil {
				t.Fatal(err)
			}
			second := viewerPicture(t, tt, "b.png", "12 × 10", "2 / 2")
			if !nearly(second.W/second.H, 1.2, .02) {
				t.Fatalf("b.png not fitted: %v", second)
			}
			// The arrow keys move too, and no further than the ends.
			tt.Key(0, myui.KeyRight)
			viewerPicture(t, tt, "b.png", "12 × 10", "2 / 2")
			tt.Key(0, myui.KeyLeft)
			viewerPicture(t, tt, "a.png", "8 × 6", "1 / 2")
			// Escape closes; a picture opens at its own place.
			tt.Key(0, myui.KeyEscape)
			waitForUI(t, tt, time.Second, "viewer closed", func() bool { return !tt.HasText("关闭查看器") })
			if err := tt.Click("b.png"); err != nil {
				t.Fatal(err)
			}
			viewerPicture(t, tt, "b.png", "12 × 10", "2 / 2")
			if err := tt.Click("关闭查看器"); err != nil {
				t.Fatal(err)
			}
			waitForUI(t, tt, time.Second, "viewer closed", func() bool { return !tt.HasText("关闭查看器") })
			// An attachment has no source file to locate, and nothing saves without a data directory.
			settleFrames(tt)
			if err := tt.Click("a.png"); err != nil {
				t.Fatal(err)
			}
			viewerPicture(t, tt, "a.png", "8 × 6", "1 / 2")
			if tt.HasText("在文件面板中显示") || tt.HasText("另存为") {
				t.Fatalf("attachment offers file actions: %q", tt.Texts())
			}
		})
	}
}

func TestViewerBackdropClosesOnDesktop(t *testing.T) {
	files := viewerPictures(t)
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt, _ := mountPictures(t, a, files, 1100)
	if err := tt.Click("a.png"); err != nil {
		t.Fatal(err)
	}
	viewerPicture(t, tt, "a.png", "8 × 6", "1 / 2")
	// The panel leaves the window's corner to the backdrop, which closes on a press.
	tt.ClickAt(myui.Point{X: 4, Y: 4})
	waitForUI(t, tt, time.Second, "viewer closed by the backdrop", func() bool { return !tt.HasText("关闭查看器") })
}

// halfPNG is a w×h picture, red on the left of its middle and blue on the right.
func halfPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, image.Rect(0, 0, w/2, h), image.NewUniform(viewerRed), image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(w/2, 0, w, h), image.NewUniform(viewerBlue), image.Point{}, draw.Src)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// viewerPixel is the color at the window's point (x, y) in DIPs.
func viewerPixel(tt *myui.Tester, width float32, x, y float32) color.RGBA {
	img := tt.Image()
	scale := float32(img.Bounds().Dx()) / width
	return img.RGBAAt(int(x*scale), int(y*scale))
}

func TestViewerZoomAndPan(t *testing.T) {
	for _, tc := range []struct {
		name              string
		width, panelWidth float32
	}{
		{"phone", 390, 390},
		{"desktop", 1100, 1012},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := []protocol.Attachment{{Name: "wide.png", MIME: "image/png", Data: halfPNG(t, 2000, 1200)}}
			a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
			tt, _ := mountPictures(t, a, files, tc.width)
			if err := tt.Click("wide.png"); err != nil {
				t.Fatal(err)
			}
			fitted := viewerPicture(t, tt, "wide.png", "2000 × 1200", "")
			// Fitted, the picture fills the panel one way and keeps its shape.
			if fitted.W > tc.panelWidth || fitted.W < tc.panelWidth*0.85 || !nearly(fitted.W/fitted.H, 2000.0/1200, .01) {
				t.Fatalf("wide.png not fitted to the panel: %v", fitted)
			}
			// The actual size shows every pixel, overflowing the viewport, with the
			// picture's two halves meeting at its middle.
			if err := tt.Click("实际大小"); err != nil {
				t.Fatal(err)
			}
			waitForUI(t, tt, 2*time.Second, "actual size", func() bool { return tt.HasText("100%") })
			shown := viewerPicture(t, tt, "wide.png", "2000 × 1200", "")
			middle := myui.Point{X: shown.X + shown.W/2, Y: shown.Y + shown.H/2}
			if c := viewerPixel(tt, tc.width, middle.X-25, middle.Y); c != viewerRed {
				t.Fatalf("left of the middle at the actual size: %v", c)
			}
			if c := viewerPixel(tt, tc.width, middle.X+25, middle.Y); c != viewerBlue {
				t.Fatalf("right of the middle at the actual size: %v", c)
			}
			// Dragging pans a zoomed picture: the halves' edge moves with it.
			tt.Drag(middle, myui.Point{X: middle.X + 50, Y: middle.Y + 30})
			waitForUI(t, tt, 2*time.Second, "panned picture", func() bool { return viewerPixel(tt, tc.width, middle.X+25, middle.Y) == viewerRed })
			// The buttons, the wheel and a pinch zoom, and Fit returns to the window.
			if err := tt.Click("放大"); err != nil {
				t.Fatal(err)
			}
			if !tt.HasText("125%") {
				t.Fatalf("zoom in: %q", tt.Texts())
			}
			if err := tt.Click("缩小"); err != nil {
				t.Fatal(err)
			}
			if !tt.HasText("100%") {
				t.Fatalf("zoom out: %q", tt.Texts())
			}
			tt.Scroll(middle, 0, 40)
			if !tt.HasText("90%") {
				t.Fatalf("wheel down does not zoom out: %q", tt.Texts())
			}
			tt.Scroll(middle, 0, -40)
			if !tt.HasText("100%") {
				t.Fatalf("wheel up does not zoom in: %q", tt.Texts())
			}
			tt.Pinch(middle, 2)
			if !tt.HasText("200%") {
				t.Fatalf("pinch out does not zoom in: %q", tt.Texts())
			}
			if err := tt.Click("适合"); err != nil {
				t.Fatal(err)
			}
			if box := viewerPicture(t, tt, "wide.png", "2000 × 1200", ""); box != fitted || tt.HasText("200%") {
				t.Fatalf("fit did not return: %v want %v texts=%q", box, fitted, tt.Texts())
			}
		})
	}
}

func TestViewerCenterZoomAndSimplifiedToolbar(t *testing.T) {
	for _, tc := range []struct {
		name  string
		width float32
	}{
		{"phone", 390},
		{"desktop", 1100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := []protocol.Attachment{{Name: "wide.png", MIME: "image/png", Data: halfPNG(t, 2000, 1200)}}
			a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
			tt, _ := mountPictures(t, a, files, tc.width)
			if err := tt.Click("wide.png"); err != nil {
				t.Fatal(err)
			}
			fitted := viewerPicture(t, tt, "wide.png", "2000 × 1200", "")
			center := fitted.Center()

			// Zooming out from Fit keeps the picture centered and completely visible inside the viewport.
			for step := 1; step <= 3; step++ {
				if err := tt.Click("缩小"); err != nil {
					t.Fatalf("zoom out step %d: %v", step, err)
				}
				settleFrames(tt)
				box := viewerPicture(t, tt, "wide.png", "2000 × 1200", "")
				if !nearly(box.Center().X, center.X, 1.5) || !nearly(box.Center().Y, center.Y, 1.5) {
					t.Fatalf("zoom out step %d drifted off center: box=%v center=%v want=%v", step, box, box.Center(), center)
				}
				if box.X < fitted.X-1 || box.X+box.W > fitted.X+fitted.W+1 || box.Y < fitted.Y-1 || box.Y+box.H > fitted.Y+fitted.H+1 {
					t.Fatalf("zoom out step %d escaped fitted viewport area: box=%v fitted=%v", step, box, fitted)
				}
				if c := viewerPixel(tt, tc.width, center.X-10, center.Y); c != viewerRed {
					t.Fatalf("zoom out step %d left of center pixel = %v, want red", step, c)
				}
				if c := viewerPixel(tt, tc.width, center.X+10, center.Y); c != viewerBlue {
					t.Fatalf("zoom out step %d right of center pixel = %v, want blue", step, c)
				}
			}

			// Removed toolbar pan/center buttons never appear even when manually zoomed.
			for _, removed := range []string{"向左平移", "向上平移", "复位居中", "向下平移", "向右平移"} {
				if _, ok := tt.Find(removed); ok {
					t.Fatalf("toolbar still renders removed pan control %q", removed)
				}
			}

			// Zooming back in past Fit stays centered about the viewport center.
			for step := 1; step <= 5; step++ {
				if err := tt.Click("放大"); err != nil {
					t.Fatalf("zoom in step %d: %v", step, err)
				}
				settleFrames(tt)
				box := viewerPicture(t, tt, "wide.png", "2000 × 1200", "")
				if !nearly(box.Center().X, center.X, 1.5) || !nearly(box.Center().Y, center.Y, 1.5) {
					t.Fatalf("zoom in step %d drifted off center: box=%v center=%v want=%v", step, box, box.Center(), center)
				}
			}

			// Keyboard Shift+Arrow panning still works after zooming, and Fit restores exact centered view.
			if c := viewerPixel(tt, tc.width, center.X+25, center.Y); c != viewerBlue {
				t.Fatalf("before Shift+Left, right of center pixel = %v, want blue", c)
			}
			tt.Key(myui.Shift, myui.KeyLeft)
			waitForUI(t, tt, 2*time.Second, "keyboard panned right", func() bool {
				return viewerPixel(tt, tc.width, center.X+25, center.Y) == viewerRed
			})
			if err := tt.Click("适合"); err != nil {
				t.Fatal(err)
			}
			settleFrames(tt)
			if restored := viewerPicture(t, tt, "wide.png", "2000 × 1200", ""); !nearly(restored.Center().X, center.X, 1) || !nearly(restored.Center().Y, center.Y, 1) {
				t.Fatalf("Fit did not restore centered view: got=%v want center=%v", restored, center)
			}
		})
	}
}

func TestComposerPictureTileOpensViewer(t *testing.T) {
	files := viewerPictures(t)
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	a.compose.files.Set(files)
	tt := newUITester(t, func() {
		a.ctx = myui.Current()
		a.setupToastViewport()
		myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(a.cargoView)
	}, 700, 300)
	defer tt.Close()
	noUntrackedReads(t, tt)
	settleFrames(tt)
	// The text file is a chip; the second picture is second among the composer's pictures.
	if err := tt.Click("b.png"); err != nil {
		t.Fatal(err)
	}
	viewerPicture(t, tt, "b.png", "12 × 10", "2 / 2")
	if err := tt.Click("上一个"); err != nil {
		t.Fatal(err)
	}
	viewerPicture(t, tt, "a.png", "8 × 6", "1 / 2")
	// Each tap enters at the picture tapped, not where the last visit moved.
	if err := tt.Click("关闭查看器"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, time.Second, "viewer closed", func() bool { return !tt.HasText("关闭查看器") })
	if err := tt.Click("b.png"); err != nil {
		t.Fatal(err)
	}
	viewerPicture(t, tt, "b.png", "12 × 10", "2 / 2")
}

// gatedPicture is a remote picture read that ends as its finish closes.
func gatedPicture(t *testing.T, names []string, data [][]byte, revealed chan string) (*gatedReads, *App, *myui.Tester) {
	t.Helper()
	c := &gatedReads{Client: client.NewMockClient(client.MockOptions{}), answer: func(index int) (protocol.Attachment, error) {
		return protocol.Attachment{Name: names[index], MIME: "image/png", Data: data[index]}, nil
	}, requests: make(chan attachmentRead, 8)}
	a := NewApp(c, Options{Lang: LangZH, DataDir: t.TempDir(), RevealPath: func(p string) { revealed <- p }})
	key := client.SessionKey{HostID: "tablet", SessionID: "session"}
	a.activeKey.Set(key)
	row := newTranscriptRow(client.Item{Kind: client.ItemUserMessage, TurnID: "turn", Attachments: names})
	tt := mountUserMessage(t, a, row)
	t.Cleanup(tt.Close)
	noUntrackedReads(t, tt)
	return c, a, tt
}

// savedCopy clicks Save as and returns the path the file manager was shown and
// the copy's bytes.
func savedCopy(t *testing.T, tt *myui.Tester, revealed chan string) (string, []byte) {
	t.Helper()
	if err := tt.Click("另存为"); err != nil {
		t.Fatal(err)
	}
	var path string
	waitForUI(t, tt, 2*time.Second, "copy revealed", func() bool {
		select {
		case path = <-revealed:
			return true
		default:
			return false
		}
	})
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return path, body
}

// TestViewerKeepsThePictureShownAsItsGroupGrows opens a remote picture whose
// sibling is still loading; the sibling joining the group moves it to 2 / 2 but
// the title, the picture and a saved copy stay the one opened.
func TestViewerKeepsThePictureShownAsItsGroupGrows(t *testing.T) {
	names := []string{"a.png", "b.png"}
	data := [][]byte{solidPNGBytes(t, 8, 6, viewerRed), solidPNGBytes(t, 12, 10, viewerBlue)}
	revealed := make(chan string, 2)
	c, a, tt := gatedPicture(t, names, data, revealed)
	// Both thumbnails read at once, in any order; b.png's lands first. Its
	// placeholder has the thumbnail's shape, so wait for its pixels.
	reads := map[int]attachmentRead{}
	for len(reads) < len(names) {
		read := c.started(t, tt)
		reads[read.index] = read
	}
	close(reads[1].finish)
	waitForUI(t, tt, 3*time.Second, "b.png thumbnail", func() bool {
		r, ok := tt.Find("b.png")
		if !ok || r.W != 120 || r.H != 84 {
			return false
		}
		return viewerPixel(tt, 390, r.X+r.W/2, r.Y+r.H/2) == viewerBlue
	})
	if err := tt.Click("b.png"); err != nil {
		t.Fatal(err)
	}
	viewerPicture(t, tt, "b.png", "12 × 10", "")
	// a.png joins before it, and the one opened keeps its place after it.
	close(reads[0].finish)
	shown := viewerPicture(t, tt, "b.png", "12 × 10", "2 / 2")
	if c := viewerPixel(tt, 390, shown.X+shown.W/2, shown.Y+shown.H/2); c != viewerBlue {
		t.Fatalf("the picture shown changed to another: %v", c)
	}
	path, body := savedCopy(t, tt, revealed)
	if path != filepath.Join(a.dataDir, "sent-images", "b.png") || !bytes.Equal(body, data[1]) {
		t.Fatalf("saved %q, a picture other than the one shown", path)
	}
}

// TestViewerOpensThePictureTappedWhileLoading taps a remote picture still
// loading; its sibling's read lands first and its own after. The viewer opens
// on the one tapped, at 2 / 2, and saves it.
func TestViewerOpensThePictureTappedWhileLoading(t *testing.T) {
	names := []string{"a.png", "b.png"}
	data := [][]byte{solidPNGBytes(t, 8, 6, viewerRed), solidPNGBytes(t, 12, 10, viewerBlue)}
	revealed := make(chan string, 2)
	c, a, tt := gatedPicture(t, names, data, revealed)
	reads := map[int]attachmentRead{}
	for len(reads) < len(names) {
		read := c.started(t, tt)
		reads[read.index] = read
	}
	// A tap on the picture still loading opens its dialog on a read of its own,
	// which takes the thumbnail's place.
	tt.Click("b.png")
	own := c.started(t, tt)
	if own.index != 1 {
		t.Fatalf("the tap read picture %d", own.index)
	}
	if !tt.HasText("加载中…") {
		t.Fatalf("the dialog does not show the read: %q", tt.Texts())
	}
	// a.png lands first, behind the open dialog, and joins the remembered pictures.
	close(reads[0].finish)
	waitForUI(t, tt, 3*time.Second, "a.png remembered", func() bool {
		groups := a.compose.pictures.Peek()
		return len(groups) == 1 && bytes.Equal(groups[0].files[0].Data, data[0])
	})
	if tt.HasText("关闭查看器") {
		t.Fatalf("the viewer opened before the tapped picture read: %q", tt.Texts())
	}
	close(own.finish)
	shown := viewerPicture(t, tt, "b.png", "12 × 10", "2 / 2")
	if c := viewerPixel(tt, 390, shown.X+shown.W/2, shown.Y+shown.H/2); c != viewerBlue {
		t.Fatalf("the viewer shows a picture other than the one tapped: %v", c)
	}
	path, body := savedCopy(t, tt, revealed)
	if path != filepath.Join(a.dataDir, "sent-images", "b.png") || !bytes.Equal(body, data[1]) {
		t.Fatalf("saved %q, a picture other than the one tapped", path)
	}
}

// TestReplyPictureThatCannotShowSaysWhy renders a reply with a picture over the
// size limit, a file of a format pictures do not load, and a good one: each of
// the first two says why where it would show, and opens the viewer saying it.
func TestReplyPictureThatCannotShowSaysWhy(t *testing.T) {
	ws := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "huge.png"), bytes.Repeat([]byte("a"), maxLocalImageBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "notes.txt"), []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "ok.png"), solidPNGBytes(t, 48, 32, viewerRed), 0o600); err != nil {
		t.Fatal(err)
	}
	key := client.SessionKey{HostID: "local", SessionID: "s-local"}
	stub := &staticImageTestClient{
		Client: client.NewMockClient(client.MockOptions{}),
		hosts:  []client.Host{{ID: "local", Name: "This Mac", Kind: client.HostLocal, ConnState: client.ConnConnected}},
		workspaces: map[string][]client.Workspace{
			"local": {{ID: "ws-local", HostID: "local", Name: "Repo", RootPath: ws}},
		},
		sessions: map[string][]client.Session{
			"local": {{ID: "s-local", HostID: "local", WorkspaceID: "ws-local", Title: "Local Session", CWD: ws, State: client.SessionIdle, Provider: client.ProviderCodex, UpdatedAt: time.Now()}},
		},
		items: map[client.SessionKey][]client.Item{
			key: {{ID: "m1", Kind: client.ItemAssistantMessage, Markdown: "![Too big](huge.png)\n\n![](notes.txt)\n\n![Fine](ok.png)"}},
		},
	}
	a := NewApp(stub, Options{Lang: LangZH, DataDir: t.TempDir()})
	a.selectSession(key, false)
	tt := newUITester(t, a.View, 1400, 900)
	defer tt.Close()
	noUntrackedReads(t, tt)
	const (
		tooBig   = "Too big，文件过大，超过 8 MiB"
		noFormat = "图片，无法解码此格式，支持 PNG、JPEG、GIF 和 SVG"
	)
	waitForUI(t, tt, 3*time.Second, "reasons where the pictures would show", func() bool {
		return tt.HasText(tooBig) && tt.HasText(noFormat)
	})
	waitForUI(t, tt, 3*time.Second, "the picture that loads to show", func() bool {
		info, ok := tt.AccessByRole(myui.RoleButton, "Fine")
		return ok && info.Bounds.W > 0 && sampleImageCenter(tt, 1400, info) == viewerRed
	})
	// The viewer says it at length, with the file locatable.
	if info, ok := tt.AccessByRole(myui.RoleButton, tooBig); !ok {
		t.Fatalf("no placeholder labelled %q", tooBig)
	} else {
		tt.ClickAt(myui.Point{X: info.Bounds.X + info.Bounds.W/2, Y: info.Bounds.Y + info.Bounds.H/2})
	}
	waitForUI(t, tt, 2*time.Second, "viewer with the reason", func() bool {
		return tt.HasText("huge.png") && tt.HasText("无法显示图片") && tt.HasText("文件过大，超过 8 MiB") && tt.HasText("在文件面板中显示")
	})
}

func TestReplyImageOpensViewerAndLocatesItsFile(t *testing.T) {
	parent := t.TempDir()
	ws := filepath.Join(parent, "repo")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	aPNG, sidePNG := solidPNGBytes(t, 48, 32, viewerRed), solidPNGBytes(t, 24, 48, viewerBlue)
	if err := os.WriteFile(filepath.Join(ws, "a.png"), aPNG, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "side.png"), sidePNG, 0o600); err != nil {
		t.Fatal(err)
	}
	key := client.SessionKey{HostID: "local", SessionID: "s-local"}
	now := time.Now()
	tc := &staticImageTestClient{
		Client: client.NewMockClient(client.MockOptions{}),
		hosts:  []client.Host{{ID: "local", Name: "This Mac", Kind: client.HostLocal, ConnState: client.ConnConnected}},
		workspaces: map[string][]client.Workspace{
			"local": {{ID: "ws-local", HostID: "local", Name: "Repo", RootPath: ws}},
		},
		sessions: map[string][]client.Session{
			"local": {{ID: "s-local", HostID: "local", WorkspaceID: "ws-local", Title: "Local Session", CWD: ws, State: client.SessionIdle, Provider: client.ProviderCodex, UpdatedAt: now}},
		},
		items: map[client.SessionKey][]client.Item{
			key: {{ID: "m1", Kind: client.ItemAssistantMessage, Markdown: "![Diagram](a.png)\n\nThe ![inline](side.png) image stays text.\n\n![](side.png)"}},
		},
	}
	dataDir := t.TempDir()
	revealed := make(chan string, 2)
	a := NewApp(tc, Options{Lang: LangZH, DataDir: dataDir, RevealPath: func(p string) { revealed <- p }})
	a.selectSession(key, false)
	const winW = 1400
	tt := newUITester(t, a.View, winW, 900)
	defer tt.Close()
	noUntrackedReads(t, tt)
	settleFrames(tt)
	// A paragraph of images shows pictures that take a click; an image within
	// text keeps its description.
	if !tt.HasText("inline") {
		t.Fatalf("image within text should stay its description: %q", tt.Texts())
	}
	// The description that shows until the picture loads is an image to assistive
	// technology as well, and takes no click: wait for the picture's pixels.
	openDiagram := func() {
		t.Helper()
		var diagram myui.AccessInfo
		waitForUI(t, tt, 3*time.Second, "reply picture", func() bool {
			var ok bool
			diagram, ok = tt.AccessByRole(myui.RoleButton, "Diagram")
			return ok && diagram.Bounds.W > 0 && sampleImageCenter(tt, winW, diagram) == viewerRed
		})
		tt.ClickAt(myui.Point{X: diagram.Bounds.X + diagram.Bounds.W/2, Y: diagram.Bounds.Y + diagram.Bounds.H/2})
	}
	openDiagram()
	viewerPicture(t, tt, "a.png", "48 × 32", "1 / 2")
	// A reply's picture locates its file in the Files panel, which closes the viewer.
	if err := tt.Click("在文件面板中显示"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 3*time.Second, "file in the Files panel", func() bool {
		return !tt.HasText("关闭查看器") && a.inspectorOpen.Peek() && tt.HasText("文件")
	})
	if tab := a.panelSessionFor(a.activePanelScopePeek()).activeTabID.Peek(); tab != "files" {
		t.Fatalf("Files tab not active: %q", tab)
	}
	settlePanelAnim(tt)
	// Save as writes a copy beside the sent pictures, shown in the file manager; a
	// second copy takes the next name.
	openDiagram()
	viewerPicture(t, tt, "a.png", "48 × 32", "1 / 2")
	for i, want := range []string{"a.png", "a (2).png"} {
		if err := tt.Click("另存为"); err != nil {
			t.Fatal(err)
		}
		var path string
		waitForUI(t, tt, 2*time.Second, "copy revealed", func() bool {
			select {
			case path = <-revealed:
				return true
			default:
				return false
			}
		})
		if path != filepath.Join(dataDir, "sent-images", want) {
			t.Fatalf("copy %d at %q", i, path)
		}
		body, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(body, aPNG) {
			t.Fatalf("copy %d changed: %v", i, err)
		}
		waitForUI(t, tt, 2*time.Second, "save finished", func() bool {
			info, ok := tt.AccessByRole(myui.RoleButton, "另存为")
			return ok && !info.Disabled
		})
	}
	// The reply's other picture is next, with its own size.
	if err := tt.Click("下一个"); err != nil {
		t.Fatal(err)
	}
	viewerPicture(t, tt, "side.png", "24 × 48", "2 / 2")
	if err := tt.Click("关闭查看器"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, time.Second, "viewer closed", func() bool { return !tt.HasText("关闭查看器") })
	if tt.Animating() {
		tt.Advance(250 * time.Millisecond)
		settleFrames(tt)
	}
	// A file gone since it showed says so in the viewer.
	if err := os.Remove(filepath.Join(ws, "a.png")); err != nil {
		t.Fatal(err)
	}
	openDiagram()
	waitForUI(t, tt, 2*time.Second, "read failure", func() bool { return tt.HasText("文件不存在或无法读取") })
}

func TestViewerFailureNamesTheReason(t *testing.T) {
	for _, tc := range []struct {
		err error
		zh  string
	}{
		{errImageOversized, "文件过大，超过 8 MiB"},
		{errImageDimensions, "图片尺寸过大"},
		{errImageFormat, "无法解码此格式"},
		{errImageMissing, "文件不存在"},
		{errLocalImage, "无法读取文件"},
	} {
		if got := viewerFailure(tc.err, LangZH); !bytes.Contains([]byte(got), []byte(tc.zh)) {
			t.Errorf("%v: %q does not say %q", tc.err, got, tc.zh)
		}
		if got := viewerFailure(tc.err, LangEN); got == "" || got == viewerFailure(tc.err, LangZH) {
			t.Errorf("%v: English %q", tc.err, got)
		}
	}
}
