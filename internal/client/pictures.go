package client

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/XGrin/Shoal/internal/protocol"
)

// PictureStore holds locally sent images outside the Engine journal. IDs from
// remote hosts are never used as path components.
type PictureStore struct {
	dir     string
	mu      sync.Mutex
	pending chan struct{}
}

func NewPictureStore(dir string) *PictureStore {
	if dir == "" {
		return nil
	}
	return &PictureStore{dir: PictureDir(dir)}
}

// PictureDir is the directory under dataDir where the pictures sent from this
// device are kept, by session; copies saved from the viewer go there too.
func PictureDir(dataDir string) string { return filepath.Join(dataDir, "sent-images") }

func pictureID(id string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(id))) }
func pictureSession(engine string, key SessionKey) string {
	return filepath.Join(pictureID(key.HostID), pictureID(engine), pictureID(key.SessionID))
}

// Keep the order of attachment names so mixed messages can render their non-image
// files separately. Only images have a body on disk.
func (s *PictureStore) Save(engine string, key SessionKey, turn string, files []protocol.Attachment) error {
	if s == nil || turn == "" || engine == "" || key.HostID == "" || key.SessionID == "" {
		return nil
	}
	if err := protocol.ValidateAttachments(files); err != nil {
		return err
	}
	saved := append([]protocol.Attachment(nil), files...)
	for i := range saved {
		if !strings.HasPrefix(saved[i].MIME, "image/") {
			saved[i].Data = nil
		}
	}
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	dir := pictureSession(engine, key)
	if err = root.MkdirAll(dir, 0700); err != nil {
		return err
	}
	path := filepath.Join(dir, pictureID(turn))
	temp := path + ".tmp"
	f, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(temp)
	err = json.NewEncoder(f).Encode(saved)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return root.Rename(temp, path)
}

func (s *PictureStore) Load(engine string, key SessionKey, turn string) ([]protocol.Attachment, error) {
	if s == nil || turn == "" || engine == "" || key.HostID == "" || key.SessionID == "" {
		return nil, nil
	}
	path := filepath.Join(pictureSession(engine, key), pictureID(turn))
	f, err := os.OpenInRoot(s.dir, path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var files []protocol.Attachment
	if err = json.NewDecoder(io.LimitReader(f, protocol.MaxEncodedAttachmentBytes+(64<<10))).Decode(&files); err != nil {
		return nil, err
	}
	if len(files) > protocol.MaxAttachments {
		return nil, errors.New("invalid picture count")
	}
	var images []protocol.Attachment
	for _, file := range files {
		if strings.HasPrefix(file.MIME, "image/") {
			images = append(images, file)
		} else if file.MIME != protocol.FileMIME || len(file.Data) != 0 || !protocol.ValidAttachmentName(file.Name) {
			return nil, errors.New("invalid picture metadata")
		}
	}
	if len(images) == 0 {
		return nil, errors.New("missing picture data")
	}
	if err = protocol.ValidateAttachments(images); err != nil {
		return nil, err
	}
	return files, nil
}

// SaveAsync serializes writes so deletion and shutdown can drain accepted turns.
func (s *PictureStore) SaveAsync(engine string, key SessionKey, turn string, files []protocol.Attachment, failed func(error)) {
	if s == nil {
		return
	}
	snapshot := append([]protocol.Attachment(nil), files...)
	done := make(chan struct{})
	s.mu.Lock()
	prev := s.pending
	s.pending = done
	s.mu.Unlock()
	go func() {
		if prev != nil {
			<-prev
		}
		err := s.Save(engine, key, turn, snapshot)
		close(done)
		if err != nil {
			failed(err)
		}
	}()
}

func (s *PictureStore) Flush() {
	if s == nil {
		return
	}
	s.mu.Lock()
	done := s.pending
	s.mu.Unlock()
	if done != nil {
		<-done
	}
}

func (s *PictureStore) ForgetHost(host string) error {
	if host == "" {
		return nil
	}
	return s.remove(pictureID(host))
}

func (s *PictureStore) Forget(engine string, key SessionKey) error {
	if engine == "" || key.HostID == "" || key.SessionID == "" {
		return nil
	}
	return s.remove(pictureSession(engine, key))
}

func (s *PictureStore) remove(path string) error {
	s.Flush()
	if s == nil {
		return nil
	}
	root, err := os.OpenRoot(s.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	return root.RemoveAll(path)
}
