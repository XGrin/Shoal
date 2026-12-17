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
				waitForUI(t, tt, 3*time.Second, "download action", func() bool { return tt.HasText("下载") })
				if file.Name == "phone.txt" && !tt.HasText(string(file.Data)) {
					t.Fatal("remote text was not previewed")
				}
				if file.MIME == "image/png" && len(a.compose.thumbCache) == 0 {
					t.Fatal("remote image was not decoded")
				}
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
				if err := tt.Click("关闭附件"); err != nil {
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
		a.messageAttachment(key, "turn", 1, "a.txt", nil, LangZH)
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
