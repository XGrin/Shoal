package ui

import (
	"bytes"
	"image"
	"image/png"
	"slices"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/egoist/mygo/transfer"
)

// A clipboard holding only an image, as one copied from Photos: a finger held
// on the composer offers Paste, which attaches the image as Cmd+V does on a
// desktop; a clipboard holding text still pastes the text.
func TestComposerPasteImageFromEditMenu(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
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
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 3, 3))); err != nil {
		t.Fatal(err)
	}
	pic := transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, buf.Bytes())))
	tt.SetClipboardData(pic)
	r, ok := tt.Find("Message composer")
	if !ok {
		t.Fatal("no composer")
	}
	tt.FingerDown(r.Center())
	tt.Advance(600 * time.Millisecond)
	menu, _ := tt.EditMenu()
	tt.FingerUp(r.Center())
	tt.Frame()
	if !slices.Contains(menu, "paste") {
		t.Fatalf("held on the empty composer with an image copied: menu %q", menu)
	}
	// The system's menu chooses Paste as the menu bar does.
	if !tt.Command("paste") {
		t.Fatal("the composer did not take Paste")
	}
	files := a.compose.files.Peek()
	if len(files) != 1 || files[0].Name != "clipboard.png" || files[0].MIME != "image/png" || !bytes.Equal(files[0].Data, buf.Bytes()) {
		t.Fatalf("pasted %+v", files)
	}
	if a.draft.Peek() != "" {
		t.Fatalf("pasting an image changed the draft: %q", a.draft.Peek())
	}
	tt.SetClipboard("pasted text")
	if !tt.Command("paste") || a.draft.Peek() != "pasted text" {
		t.Fatalf("pasting text: draft %q", a.draft.Peek())
	}
	if len(a.compose.files.Peek()) != 1 {
		t.Fatal("pasting text attached a file")
	}
	// Over written text too, the held finger's menu offers Paste for an image.
	tt.SetClipboardData(pic)
	a.draft.Set("hello world")
	settleFrames(tt)
	r, _ = tt.Find("Message composer")
	tt.FingerDown(r.Center())
	tt.Advance(600 * time.Millisecond)
	menu, _ = tt.EditMenu()
	tt.FingerUp(r.Center())
	tt.Frame()
	if !slices.Contains(menu, "copy") || !slices.Contains(menu, "paste") {
		t.Fatalf("held on text with an image copied: menu %q", menu)
	}
	if !tt.Command("paste") {
		t.Fatal("the composer did not take Paste over text")
	}
	files = a.compose.files.Peek()
	if len(files) != 2 || files[1].Name != "clipboard-2.png" || a.draft.Peek() != "hello world" {
		t.Fatalf("pasted over text: %+v draft %q", files, a.draft.Peek())
	}
}
