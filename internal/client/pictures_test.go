package client_test

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"os"
	"testing"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
)

func TestPicturesReopenIsolationAndRemoval(t *testing.T) {
	dir := t.TempDir()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 3))); err != nil {
		t.Fatal(err)
	}
	pics := client.NewPictureStore(dir)
	key := client.SessionKey{HostID: "local", SessionID: "chat"}
	files := []protocol.Attachment{{Name: "a.txt", MIME: protocol.FileMIME, Data: []byte("private")}, {Name: "b.png", MIME: "image/png", Data: buf.Bytes()}, {Name: "report.pdf", MIME: protocol.FileMIME, Data: []byte("%PDF-1.7\nprivate")}}
	for i := range 20 {
		if err := pics.Save("engine", key, fmt.Sprint(i), files); err != nil {
			t.Fatal(err)
		}
	}
	if len(files[0].Data) == 0 {
		t.Fatal("save modified input")
	}
	pics = client.NewPictureStore(dir)
	read := func(engine string, k client.SessionKey) []protocol.Attachment {
		t.Helper()
		items, err := pics.Load(engine, k, "0")
		if err != nil {
			t.Fatal(err)
		}
		return items
	}
	if got := read("engine", key); len(got) != 3 || got[2].Name != "report.pdf" || len(got[2].Data) != 0 || len(got[0].Data) != 0 || !bytes.Equal(got[1].Data, buf.Bytes()) {
		t.Fatal("mixed attachments did not round trip")
	}
	if read("other", key) != nil || read("engine", client.SessionKey{HostID: "other", SessionID: "chat"}) != nil {
		t.Fatal("cross-host cache hit")
	}
	if err := pics.Forget("engine", client.SessionKey{HostID: key.HostID}); err != nil || read("engine", key) == nil {
		t.Fatal("empty session removed host data", err)
	}
	pics.SaveAsync("engine", key, "0", files, func(err error) { t.Error(err) })
	if err := pics.Forget("engine", key); err != nil {
		t.Fatal(err)
	}
	if read("engine", key) != nil {
		t.Fatal("pictures survived deletion")
	}
}

func TestPictureDirIsWhereTheStoreKeepsPictures(t *testing.T) {
	dir := t.TempDir()
	store := client.NewPictureStore(dir)
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 3))); err != nil {
		t.Fatal(err)
	}
	if err := store.Save("engine", client.SessionKey{HostID: "local", SessionID: "chat"}, "turn", []protocol.Attachment{{Name: "a.png", MIME: "image/png", Data: buf.Bytes()}}); err != nil {
		t.Fatal(err)
	}
	// The store writes under PictureDir, where a copy saved from the viewer goes too.
	entries, err := os.ReadDir(client.PictureDir(dir))
	if err != nil || len(entries) != 1 || !entries[0].IsDir() {
		t.Fatalf("pictures not kept in PictureDir: entries=%v err=%v", entries, err)
	}
}
