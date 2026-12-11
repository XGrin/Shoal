package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// SecretStore abstracts platform OS credential storage (macOS/iOS Keychain, Windows Credential
// Manager, Linux Secret Service, Android Keystore) without coupling internal/client to MyGo.
type SecretStore interface {
	Set(key string, value []byte) error
	Get(key string) ([]byte, error)
	Delete(key string) error
}

// SavedHost stores non-secret Engine profile metadata in <appDataDir>/hosts.json.
// Bearer tokens are NEVER stored in this file.
type SavedHost struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Local            bool   `json:"local,omitempty"`
	URL              string `json:"url,omitempty"`
	CertFingerprint  string `json:"cert_fingerprint,omitempty"`
	ExpectedEngineID string `json:"expected_engine_id,omitempty"`
}

// HostStore persists non-secret remote host profiles on disk (0600) and stores bearer tokens
// strictly in the OS SecretStore (never falling back silently to plaintext disk storage).
type HostStore struct {
	mu      sync.Mutex
	path    string
	secrets SecretStore
}

// NewHostStore creates a HostStore writing non-secret profiles to <dir>/hosts.json.
// secrets may be nil when no OS credential store is available (tokens remain session-only).
func NewHostStore(dir string, secrets SecretStore) *HostStore {
	path := ""
	if dir != "" {
		path = filepath.Join(dir, "hosts.json")
	}
	return &HostStore{
		path:    path,
		secrets: secrets,
	}
}

func secretKeyForHost(hostID string) string {
	return "shoal-host-token:" + hostID
}

// List returns all saved remote host profiles.
func (s *HostStore) List() ([]SavedHost, error) {
	if s == nil || s.path == "" {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readLocked()
}

// Upsert saves or updates a non-secret host profile on disk.
func (s *HostStore) Upsert(h SavedHost) error {
	if s == nil || s.path == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	list, err := s.readLocked()
	if err != nil {
		return err
	}
	replaced := false
	for i := range list {
		if list[i].ID == h.ID {
			list[i] = h
			replaced = true
			break
		}
	}
	if !replaced {
		list = append(list, h)
	}
	return s.writeLocked(list)
}

// Delete removes a host profile from disk and deletes its bearer token from the OS SecretStore.
func (s *HostStore) Delete(hostID string) error {
	if s == nil {
		return nil
	}
	var secErr error
	if s.secrets != nil {
		if err := s.secrets.Delete(secretKeyForHost(hostID)); err != nil &&
			!errors.Is(err, os.ErrNotExist) &&
			!errors.Is(err, errors.ErrUnsupported) {
			secErr = err
		}
	}
	if s.path == "" {
		return secErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	list, err := s.readLocked()
	if err != nil {
		return err
	}
	next := make([]SavedHost, 0, len(list))
	for _, h := range list {
		if h.ID != hostID {
			next = append(next, h)
		}
	}
	if err := s.writeLocked(next); err != nil {
		return err
	}
	return secErr
}

// SaveToken stores the host bearer token in the platform OS SecretStore.
// Returns sessionOnly=true (and nil error) when the OS has no supported secret backend so the
// caller keeps the token in memory only and warns the user rather than writing plaintext to disk.
func (s *HostStore) SaveToken(hostID, token string) (sessionOnly bool, err error) {
	if s == nil || s.secrets == nil {
		return true, nil
	}
	if err := s.secrets.Set(secretKeyForHost(hostID), []byte(token)); err != nil {
		if errors.Is(err, errors.ErrUnsupported) {
			return true, nil
		}
		return true, err
	}
	return false, nil
}

// LoadToken reads the host bearer token from the platform OS SecretStore.
func (s *HostStore) LoadToken(hostID string) (string, error) {
	if s == nil || s.secrets == nil {
		return "", errors.ErrUnsupported
	}
	b, err := s.secrets.Get(secretKeyForHost(hostID))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func (s *HostStore) readLocked() ([]SavedHost, error) {
	b, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var list []SavedHost
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, fmt.Errorf("parse hosts.json: %w", err)
	}
	return list, nil
}

func (s *HostStore) writeLocked(list []SavedHost) error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.%d.tmp", s.path, os.Getpid())
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	var renameErr error
	for attempt := 0; attempt < 10; attempt++ {
		renameErr = os.Rename(tmp, s.path)
		if renameErr == nil {
			return nil
		}
		time.Sleep(25 * time.Millisecond)
	}
	_ = os.Remove(tmp)
	return renameErr
}
