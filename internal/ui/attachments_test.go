package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/engine"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/transport"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

func TestAttachmentPreviewAndDownloadAcrossDevices(t *testing.T) {
	eng, err := engine.Open(engine.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	ws, err := eng.Store().AddWorkspace("files", t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	sess, err := eng.Store().CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi})
	if err != nil {
		t.Fatal(err)
	}
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 8, 6))); err != nil {
		t.Fatal(err)
	}
	files := []protocol.Attachment{
		{Name: "phone.txt", MIME: protocol.FileMIME, Data: []byte("手机发送的附件正文")},
		{Name: "photo.png", MIME: "image/png", Data: pngData.Bytes()},
		{Name: "report.pdf", MIME: protocol.FileMIME, Data: []byte("%PDF-1.7\x00test")},
	}
	res, _, _, _, err := eng.Store().StartUserTurn("phone", protocol.TurnStartParams{SessionID: sess.ID, Input: protocol.TurnInput{Attachments: files}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Store().FinishTurnTx(sess.ID, res.Turn.ID, protocol.TurnCompleted, "", protocol.EventTurnFinished); err != nil {
		t.Fatal(err)
	}
	token, err := transport.GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	tokens := transport.NewTokenStore()
	tokens.AddHash("viewer", "viewer", transport.HashToken(token))
	srv := transport.NewServer(eng, tokens, transport.ServerOptions{LoopbackOnly: true})
	url, err := srv.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())
	for _, width := range []float32{390, 1100} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			c := client.NewEngineClient(client.EngineClientOptions{})
			defer c.Close()
			c.AddHost(client.HostConfig{ID: "viewer", Kind: client.HostLocal, URL: url, Token: token})
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := c.ConnectHost(ctx, "viewer"); err != nil {
				t.Fatal(err)
			}
			downloadDir := t.TempDir()
			saved := make(chan string, 4)
			opened := make(chan protocol.Attachment, 1)
			a := NewApp(c, Options{Lang: LangZH, SaveAttachment: func(f protocol.Attachment) (bool, error) {
				path := filepath.Join(downloadDir, f.Name)
				if err := os.WriteFile(path, f.Data, 0600); err != nil {
					return false, err
				}
				saved <- path
				return true, nil
			}, OpenAttachment: func(f protocol.Attachment) error { opened <- f; return nil }})
			a.activeKey.Set(client.SessionKey{HostID: "viewer", SessionID: sess.ID})
			_, items, _, err := c.SessionDetail(a.activeKey.Peek())
			if err != nil || len(items) != 1 {
				t.Fatalf("attachment session: %d items, err=%v", len(items), err)
			}
			row := newTranscriptRow(items[0])
			tt := newUITester(t, func() {
				a.ctx = myui.Current()
				myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { a.userMessageBody(row) })
			}, width, 760)
			defer tt.Close()
			settleFrames(tt)
			for _, file := range files {
				if err := tt.Click(file.Name); err != nil {
					t.Fatal(err)
				}
				// A picture opens in the viewer, at its size; the other attachments in
				// their dialog with its download.
				picture := isPicture(protocol.Attachment{MIME: file.MIME})
				shown, closeLabel := "下载", "关闭附件"
				if picture {
					shown, closeLabel = "8 × 6", "关闭查看器"
				}
				waitForUI(t, tt, 3*time.Second, shown, func() bool { return tt.HasText(shown) })
				if file.Name == "phone.txt" && !tt.HasText(string(file.Data)) {
					t.Fatal("remote text was not previewed")
				}
				if picture && len(a.compose.thumbCache) == 0 {
					t.Fatal("remote image was not decoded")
				}
				if !picture {
					if err := tt.Click("下载"); err != nil {
						t.Fatal(err)
					}
					var path string
					waitForUI(t, tt, 3*time.Second, "saved file", func() bool {
						select {
						case path = <-saved:
							return true
						default:
							return false
						}
					})
					body, err := os.ReadFile(path)
					if err != nil || !bytes.Equal(body, file.Data) {
						t.Fatalf("download changed: %v", err)
					}
				}
				settleFrames(tt)
				if file.Name == "report.pdf" {
					if err := tt.Click("用其他应用打开"); err != nil {
						t.Fatal(err)
					}
					waitForUI(t, tt, time.Second, "native viewer", func() bool {
						select {
						case f := <-opened:
							return bytes.Equal(f.Data, file.Data)
						default:
							return false
						}
					})
				}
				if err := tt.Click(closeLabel); err != nil {
					t.Fatal(err)
				}
				settleFrames(tt)
			}
		})
	}
}

type attachmentReadStub struct {
	client.Client
	read func(context.Context, client.SessionKey, string, int) (protocol.Attachment, error)
}

func (c attachmentReadStub) ReadAttachment(ctx context.Context, key client.SessionKey, turn string, index int) (protocol.Attachment, error) {
	return c.read(ctx, key, turn, index)
}

func TestAttachmentReadCancelledOnCloseAndRetry(t *testing.T) {
	requests := make(chan context.Context, 2)
	finish := make(chan struct{})
	defer close(finish)
	calls := 0
	c := attachmentReadStub{Client: client.NewMockClient(client.MockOptions{}), read: func(ctx context.Context, key client.SessionKey, turn string, index int) (protocol.Attachment, error) {
		if key.HostID != "original-host" || key.SessionID != "original-session" || turn != "turn" || index != 1 {
			t.Errorf("read changed target: %+v %s %d", key, turn, index)
		}
		requests <- ctx
		select {
		case <-ctx.Done():
			return protocol.Attachment{}, ctx.Err()
		case <-finish:
			return protocol.Attachment{}, errors.New("closed")
		}
	}}
	a := NewApp(c, Options{Lang: LangZH})
	key := client.SessionKey{HostID: "original-host", SessionID: "original-session"}
	tt := newUITester(t, func() {
		a.ctx = myui.Current()
		a.messageAttachment(key, "turn", 1, "a.txt", nil, LangZH, func() []*protocol.Attachment { return nil })
	}, 390, 760)
	defer tt.Close()
	for range 2 {
		settleFrames(tt)
		if err := tt.Click("a.txt"); err != nil {
			t.Fatal(err)
		}
		var request context.Context
		waitForUI(t, tt, time.Second, "read started", func() bool {
			select {
			case request = <-requests:
				calls++
				return true
			default:
				return false
			}
		})
		if err := tt.Click("关闭附件"); err != nil {
			t.Fatal(err)
		}
		waitForUI(t, tt, time.Second, "read cancelled", func() bool { return request.Err() != nil })
	}
	if calls != 2 {
		t.Fatalf("read calls=%d", calls)
	}
}

func TestAttachmentPreviewDoesNotExecuteFiles(t *testing.T) {
	for _, name := range []string{"setup.exe", "install.sh", "page.html", "app.desktop", "unknown", "script.py"} {
		if nativeAttachmentPreview(name) {
			t.Fatalf("native execution allowed for %s", name)
		}
	}
	if !nativeAttachmentPreview("报告.PDF") {
		t.Fatal("PDF viewer missing")
	}
	for _, data := range [][]byte{{0, 1, 2}, {0xff}, bytes.Repeat([]byte("x"), (256<<10)+1)} {
		if _, ok := attachmentText(protocol.Attachment{Data: data}); ok {
			t.Fatal("unsafe or oversized text preview")
		}
	}
}

// gatedReads is a client whose attachment reads each report themselves as they
// start and complete only once their finish is closed, with what answer returns
// for their index; a read cancelled first reports its context's error.
type gatedReads struct {
	client.Client
	answer   func(index int) (protocol.Attachment, error)
	requests chan attachmentRead
}

type attachmentRead struct {
	index  int
	key    client.SessionKey
	turn   string
	ctx    context.Context
	finish chan struct{}
}

func (c *gatedReads) ReadAttachment(ctx context.Context, key client.SessionKey, turn string, index int) (protocol.Attachment, error) {
	finish := make(chan struct{})
	c.requests <- attachmentRead{index, key, turn, ctx, finish}
	select {
	case <-finish:
		return c.answer(index)
	case <-ctx.Done():
		return protocol.Attachment{}, ctx.Err()
	}
}

func redPNG() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 8, 6))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+3] = 255, 255
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

func redAt(tt *myui.Tester, r myui.Rect) bool {
	p := tt.Image().RGBAAt(int(r.X+r.W/2), int(r.Y+r.H/2))
	return p.R > 200 && p.G < 50 && p.B < 50 && p.A == 255
}

// started waits for the next read to report itself.
func (c *gatedReads) started(t *testing.T, tt *myui.Tester) attachmentRead {
	t.Helper()
	var read attachmentRead
	waitForUI(t, tt, time.Second, "thumbnail read", func() bool {
		select {
		case read = <-c.requests:
			return true
		default:
			return false
		}
	})
	return read
}

// thumbnailAt reports whether name shows as a 120×84 tile painted with its picture.
func thumbnailAt(tt *myui.Tester, name string) bool {
	r, ok := tt.Find(name)
	return ok && r.W == 120 && r.H == 84 && redAt(tt, r)
}

func mountUserMessage(t *testing.T, a *App, row *transcriptRow) *myui.Tester {
	t.Helper()
	return newUITester(t, func() {
		a.ctx = myui.Current()
		a.setupToastViewport()
		myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { a.userMessageBody(row) })
	}, 390, 760)
}

func TestRemotePictureThumbnailOnMount(t *testing.T) {
	picture := protocol.Attachment{Name: "photo.png", MIME: "image/png", Data: redPNG()}
	c := &gatedReads{Client: client.NewMockClient(client.MockOptions{}), answer: func(int) (protocol.Attachment, error) { return picture, nil }, requests: make(chan attachmentRead, 4)}
	a := NewApp(c, Options{Lang: LangZH, SaveAttachment: func(protocol.Attachment) (bool, error) { return true, nil }})
	a.activeKey.Set(client.SessionKey{HostID: "tablet", SessionID: "session"})
	row := newTranscriptRow(client.Item{Kind: client.ItemUserMessage, TurnID: "turn", Attachments: []string{"photo.png"}})
	tt := mountUserMessage(t, a, row)
	defer tt.Close()
	started := func() attachmentRead {
		read := c.started(t, tt)
		if read.key != (client.SessionKey{HostID: "tablet", SessionID: "session"}) || read.turn != "turn" || read.index != 0 {
			t.Errorf("read changed target: %+v", read)
		}
		return read
	}
	// The card mounts as a thumbnail-sized placeholder and reads the picture at once.
	first := started()
	settleFrames(tt)
	if r, ok := tt.Find("photo.png"); !ok || r.W != 120 || r.H != 84 || redAt(tt, r) || tt.HasExactText("图片") {
		t.Fatalf("remote picture before its read: rect=%v ok=%v texts=%q", r, ok, tt.Texts())
	}
	// Tapping it while it loads opens the dialog on a read of its own, which
	// does not wait behind other thumbnails.
	if err := tt.Click("photo.png"); err != nil {
		t.Fatal(err)
	}
	second := started()
	if !tt.HasText("加载中…") {
		t.Fatalf("dialog did not show the read: %q", tt.Texts())
	}
	waitForUI(t, tt, time.Second, "cancelled thumbnail read", func() bool { return first.ctx.Err() != nil })
	close(second.finish)
	waitForUI(t, tt, 3*time.Second, "picture in the viewer", func() bool { return tt.HasText("8 × 6") })
	// The read is kept while the dialog shows, as remembering would make the row anew.
	if len(a.compose.pictures.Peek()) != 0 {
		t.Fatal("picture remembered while the dialog shows")
	}
	if err := tt.Click("关闭查看器"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, time.Second, "thumbnail", func() bool { return thumbnailAt(tt, "photo.png") })
	remembered := a.compose.pictures.Peek()
	if len(remembered) != 1 || len(remembered[0].files) != 1 || !bytes.Equal(remembered[0].files[0].Data, picture.Data) {
		t.Fatalf("pictures after the dialog closed: %+v", remembered)
	}
	scaled := false
	for k := range a.compose.thumbCache {
		scaled = scaled || k.maxSide == transcriptThumbSide
	}
	if !scaled || tt.HasExactText("图片") {
		t.Fatalf("thumbnail missing or chip shown: cache=%v texts=%q", a.compose.thumbCache, tt.Texts())
	}
	// Tapping the thumbnail opens the dialog from what was read, without reading again.
	if err := tt.Click("photo.png"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, time.Second, "picture in the viewer", func() bool { return tt.HasText("8 × 6") })
	if len(c.requests) != 0 {
		t.Fatal("tapping the thumbnail read the picture again")
	}
	if err := tt.Click("关闭查看器"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	if !thumbnailAt(tt, "photo.png") {
		t.Fatal("thumbnail lost after the dialog closed")
	}
}

func TestRemotePictureThumbnailRetryAfterFailure(t *testing.T) {
	picture := protocol.Attachment{Name: "photo.png", MIME: "image/png", Data: redPNG()}
	calls := 0
	c := &gatedReads{Client: client.NewMockClient(client.MockOptions{}), answer: func(int) (protocol.Attachment, error) {
		calls++
		if calls == 1 {
			return protocol.Attachment{}, errors.New("engine away")
		}
		return picture, nil
	}, requests: make(chan attachmentRead, 2)}
	a := NewApp(c, Options{Lang: LangZH})
	a.activeKey.Set(client.SessionKey{HostID: "tablet", SessionID: "session"})
	row := newTranscriptRow(client.Item{Kind: client.ItemUserMessage, TurnID: "turn", Attachments: []string{"photo.png"}})
	tt := mountUserMessage(t, a, row)
	defer tt.Close()
	close(c.started(t, tt).finish)
	waitForUI(t, tt, time.Second, "retry", func() bool { return tt.HasText("重试") })
	if !tt.HasText(copyZH.ErrUnexpected) || tt.HasText("engine away") || a.bannerErr.Peek() != "" || tt.HasExactText("图片") || len(a.compose.thumbCache) != 0 {
		t.Fatalf("failed thumbnail: texts=%q banner=%q cache=%d", tt.Texts(), a.bannerErr.Peek(), len(a.compose.thumbCache))
	}
	if err := tt.Click("重试"); err != nil {
		t.Fatal(err)
	}
	close(c.started(t, tt).finish)
	waitForUI(t, tt, 3*time.Second, "thumbnail", func() bool { return thumbnailAt(tt, "photo.png") })
	if calls != 2 || len(a.compose.pictures.Peek()) != 1 {
		t.Fatalf("calls=%d pictures=%d", calls, len(a.compose.pictures.Peek()))
	}
}

func TestRemotePictureThumbnailsReadFewAtATime(t *testing.T) {
	names := []string{"a.png", "b.png", "c.png", "d.png"}
	answer := func(index int) (protocol.Attachment, error) {
		return protocol.Attachment{Name: names[index], MIME: "image/png", Data: redPNG()}, nil
	}
	c := &gatedReads{Client: client.NewMockClient(client.MockOptions{}), answer: answer, requests: make(chan attachmentRead, 8)}
	a := NewApp(c, Options{Lang: LangZH})
	a.activeKey.Set(client.SessionKey{HostID: "tablet", SessionID: "session"})
	row := newTranscriptRow(client.Item{Kind: client.ItemUserMessage, TurnID: "turn", Attachments: names})
	tt := mountUserMessage(t, a, row)
	defer tt.Close()
	started := func() attachmentRead { return c.started(t, tt) }
	// Four mounted pictures read thumbnailReads at a time, in any order.
	running := []attachmentRead{started(), started()}
	if running[0].index == running[1].index {
		t.Fatalf("picture %d read twice", running[0].index)
	}
	settleFrames(tt)
	if queued := len(c.requests); queued != 0 {
		t.Fatalf("%d reads started beyond the limit", queued)
	}
	seen := []int{running[0].index, running[1].index}
	for _, read := range running {
		close(read.finish)
	}
	for len(seen) < len(names) {
		read := started()
		if slices.Contains(seen, read.index) {
			t.Fatalf("picture %d read twice", read.index)
		}
		seen = append(seen, read.index)
		close(read.finish)
	}
	waitForUI(t, tt, 3*time.Second, "four thumbnails", func() bool {
		for _, name := range names {
			if !thumbnailAt(tt, name) {
				return false
			}
		}
		return true
	})
	groups := a.compose.pictures.Peek()
	if len(groups) != 1 || len(groups[0].files) != len(names) {
		t.Fatalf("pictures=%+v", groups)
	}
	for i, name := range names {
		if f, ok := groups[0].picture(i); !ok || f.Name != name {
			t.Fatalf("picture %d = %+v, ok=%v", i, f, ok)
		}
	}
}

func TestAttachmentActionsDisabledWhileBusy(t *testing.T) {
	pdf := protocol.Attachment{Name: "report.pdf", MIME: protocol.FileMIME, Data: []byte("%PDF-1.7\x00test")}
	c := &gatedReads{
		Client:   client.NewMockClient(client.MockOptions{}),
		answer:   func(int) (protocol.Attachment, error) { return pdf, nil },
		requests: make(chan attachmentRead, 2),
	}
	saveStarted := make(chan struct{}, 2)
	saveRelease := make(chan struct{})
	openStarted := make(chan struct{}, 2)
	var saveCalls, openCalls atomic.Int32

	a := NewApp(c, Options{
		Lang: LangZH,
		SaveAttachment: func(protocol.Attachment) (bool, error) {
			saveCalls.Add(1)
			saveStarted <- struct{}{}
			<-saveRelease
			return true, nil
		},
		OpenAttachment: func(protocol.Attachment) error {
			openCalls.Add(1)
			openStarted <- struct{}{}
			return nil
		},
	})
	a.activeKey.Set(client.SessionKey{HostID: "local", SessionID: "session"})
	row := newTranscriptRow(client.Item{Kind: client.ItemUserMessage, TurnID: "turn", Attachments: []string{pdf.Name}})
	tt := mountUserMessage(t, a, row)
	defer tt.Close()
	settleFrames(tt)

	if err := tt.Click(pdf.Name); err != nil {
		t.Fatal(err)
	}
	close(c.started(t, tt).finish)
	waitForUI(t, tt, 2*time.Second, "attachment actions ready", func() bool {
		return tt.HasText("下载") && tt.HasText("用其他应用打开")
	})

	if err := tt.Click("下载"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 2*time.Second, "save started", func() bool {
		select {
		case <-saveStarted:
			return true
		default:
			return false
		}
	})
	settleFrames(tt)

	for _, label := range []string{"下载", "用其他应用打开"} {
		info, ok := tt.AccessNamed(label)
		if !ok || !info.Disabled {
			t.Fatalf("button %q while busy: ok=%v disabled=%v", label, ok, info.Disabled)
		}
		_ = tt.Click(label)
	}
	settleFrames(tt)
	if saveCalls.Load() != 1 || openCalls.Load() != 0 {
		t.Fatalf("busy clicks triggered actions: save=%d open=%d", saveCalls.Load(), openCalls.Load())
	}

	close(saveRelease)
	waitForUI(t, tt, 2*time.Second, "attachment actions re-enabled", func() bool {
		info, ok := tt.AccessNamed("用其他应用打开")
		return ok && !info.Disabled
	})
	if err := tt.Click("用其他应用打开"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 2*time.Second, "open started after recovery", func() bool {
		select {
		case <-openStarted:
			return true
		default:
			return false
		}
	})
	if openCalls.Load() != 1 {
		t.Fatalf("expected open action after recovery, got %d", openCalls.Load())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", u)
	}
}
