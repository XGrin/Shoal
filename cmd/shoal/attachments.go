package main

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/XGrin/Shoal/internal/protocol"
	shoalui "github.com/XGrin/Shoal/internal/ui"
	"github.com/egoist/mygo"
)

func pickAttachmentPaths() ([]string, error) {
	return mygo.Dialog.Open(mygo.OpenDialogOptions{Multiple: true})
}

// Native viewers can keep reading after OpenPath returns, so keep the
// eight most recent private copies. Export copies live only until the picker ends.
func initAttachmentActions(opts *shoalui.Options) func() {
	var mu sync.Mutex
	var opened []string
	closed := false
	remove := func(dir string) {
		if err := os.RemoveAll(dir); err != nil {
			slog.Warn("could not remove attachment copy", "error", err)
		}
	}
	opts.SaveAttachment = func(file protocol.Attachment) (bool, error) {
		dir, path, err := attachmentCopy(file)
		if err != nil {
			return false, err
		}
		defer remove(dir)
		saved, err := mygo.Dialog.SaveCopy(path, file.Name)
		return saved != "", err
	}
	opts.OpenAttachment = func(file protocol.Attachment) error {
		dir, path, err := attachmentCopy(file)
		if err != nil {
			return err
		}
		mu.Lock()
		if closed {
			mu.Unlock()
			remove(dir)
			return errors.New("application is closing")
		}

		mu.Unlock()
		// Shell calls run on the native main thread; do not hold the cleanup
		// lock while waiting for that thread, which also delivers OnQuit.
		err = mygo.Shell.OpenPath(path)
		mu.Lock()
		defer mu.Unlock()
		if closed || err != nil {
			remove(dir)
			return err
		}
		opened = append(opened, dir)
		if len(opened) > 8 {
			remove(opened[0])
			opened = opened[1:]
		}
		return nil
	}
	return func() {
		mu.Lock()
		defer mu.Unlock()
		closed = true
		for _, dir := range opened {
			remove(dir)
		}
		opened = nil
	}
}

func attachmentCopy(file protocol.Attachment) (string, string, error) {
	if err := protocol.ValidateAttachments([]protocol.Attachment{file}); err != nil {
		return "", "", err
	}
	dir, err := os.MkdirTemp("", "shoal-attachment-")
	if err != nil {
		return "", "", err
	}
	// The original name is passed to the export picker. The private path needs
	// only a portable extension for a native viewer to identify the format.
	ext := strings.Map(func(c rune) rune {
		if c == '.' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
			return c
		}
		return -1
	}, filepath.Ext(file.Name))
	path := filepath.Join(dir, "attachment"+ext)
	if err := os.WriteFile(path, file.Data, 0600); err != nil {
		return "", "", errors.Join(err, os.RemoveAll(dir))
	}
	return dir, path, nil
}
