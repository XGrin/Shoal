package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/XGrin/Shoal/internal/protocol"
	shoalui "github.com/XGrin/Shoal/internal/ui"
	"github.com/egoist/mygo/apptest"
)

func TestMain(m *testing.M) { os.Exit(apptest.Run(m)) }

func TestNativeAttachmentPickerAndExport(t *testing.T) {
	apptest.Reset()
	tempRoot := t.TempDir()
	if runtime.GOOS == "windows" {
		t.Setenv("TMP", tempRoot)
	} else {
		t.Setenv("TMPDIR", tempRoot)
	}
	paths := []string{filepath.Join(t.TempDir(), "手机附件.txt"), filepath.Join(t.TempDir(), "photo.png")}
	apptest.AnswerOpen(paths)
	picked, err := pickAttachmentPaths()
	if err != nil || len(picked) != len(paths) || picked[0] != paths[0] || picked[1] != paths[1] {
		t.Fatalf("picked=%v err=%v", picked, err)
	}
	dialogs := apptest.Dialogs()
	if len(dialogs) != 1 || dialogs[0].Open == nil || !dialogs[0].Open.Multiple {
		t.Fatal("native multi-file picker was not used")
	}
	opts := shoalui.Options{}
	cleanup := initAttachmentActions(&opts)
	defer cleanup()
	file := protocol.Attachment{Name: "手机附件.txt", MIME: protocol.FileMIME, Data: []byte("original attachment bytes")}
	target := filepath.Join(t.TempDir(), file.Name)
	apptest.AnswerSave(target)
	saved, err := opts.SaveAttachment(file)
	if err != nil || !saved {
		t.Fatalf("saved=%v err=%v", saved, err)
	}
	data, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(data, file.Data) {
		t.Fatalf("exported bytes changed: %v", err)
	}
	dialogs = apptest.Dialogs()
	if len(dialogs) != 2 || dialogs[1].Save == nil || dialogs[1].Save.DefaultPath != file.Name {
		t.Fatal("original name was not offered to the save picker")
	}
	apptest.AnswerSave("")
	if saved, err := opts.SaveAttachment(file); err != nil || saved {
		t.Fatalf("cancel: saved=%v err=%v", saved, err)
	}
	apptest.AnswerSave(filepath.Join(t.TempDir(), "missing", "a.txt"))
	if saved, err := opts.SaveAttachment(file); err == nil || saved {
		t.Fatalf("write error: saved=%v err=%v", saved, err)
	}
	if entries, err := os.ReadDir(tempRoot); err != nil || len(entries) != 0 {
		t.Fatalf("export copies were not removed: %v", err)
	}
}

func TestNativeAttachmentViewerCopyLifetime(t *testing.T) {
	apptest.Reset()
	tempRoot := t.TempDir()
	if runtime.GOOS == "windows" {
		t.Setenv("TMP", tempRoot)
	} else {
		t.Setenv("TMPDIR", tempRoot)
	}
	opts := shoalui.Options{}
	cleanup := initAttachmentActions(&opts)
	defer cleanup()
	file := protocol.Attachment{Name: "报告.pdf", MIME: protocol.FileMIME, Data: []byte("%PDF-1.7\noriginal")}
	if err := opts.OpenAttachment(file); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(tempRoot)
	if err != nil || len(entries) != 1 {
		t.Fatalf("viewer copies=%v err=%v", entries, err)
	}
	path := filepath.Join(tempRoot, entries[0].Name(), "attachment.pdf")
	data, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(data, file.Data) {
		t.Fatalf("viewer copy changed: %v", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("private viewer copy: %v", err)
		}
	}
	cleanup()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("viewer copy outlived app: %v", err)
	}
	if err := opts.OpenAttachment(file); err == nil {
		t.Fatal("opened a copy after shutdown")
	}
}
