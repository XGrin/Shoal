package transport

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// GenerateToken returns a 32-byte cryptographically random bearer token.
func GenerateToken() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

// HashToken returns the SHA-256 digest of a high-entropy bearer token.
func HashToken(token string) [32]byte {
	return sha256.Sum256([]byte(token))
}

// LoadOrCreateTokenFile reads an existing 0600 token file or atomically generates a new one.
// Plaintext tokens are never written to logs or URLs.
func LoadOrCreateTokenFile(path string) (string, error) {
	if b, err := os.ReadFile(path); err == nil {
		if tok := strings.TrimSpace(string(b)); len(tok) >= 32 {
			return tok, nil
		}
	}
	tok, err := GenerateToken()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	if err := os.WriteFile(tmp, []byte(tok+"\n"), 0o600); err != nil {
		return "", err
	}
	var renameErr error
	for attempt := 0; attempt < 10; attempt++ {
		renameErr = os.Rename(tmp, path)
		if renameErr == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if renameErr != nil {
		_ = os.Remove(tmp)
		return "", renameErr
	}
	// Re-read after rename to confirm on-disk token matches what the daemon registers.
	if b, err := os.ReadFile(path); err == nil {
		if persisted := strings.TrimSpace(string(b)); len(persisted) >= 32 {
			return persisted, nil
		}
	}
	return tok, nil
}

type tokenEntry struct {
	id      string
	label   string
	hash    [32]byte
	revoked bool
}

// TokenStore validates bearer tokens in constant time using SHA-256 digests and supports live revocation.
type TokenStore struct {
	mu       sync.RWMutex
	entries  map[string]*tokenEntry
	onRevoke func(clientID string)
}

func NewTokenStore() *TokenStore {
	return &TokenStore{
		entries: make(map[string]*tokenEntry),
	}
}

func (s *TokenStore) SetRevokeHook(fn func(clientID string)) {
	s.mu.Lock()
	s.onRevoke = fn
	s.mu.Unlock()
}

// AddToken hashes and registers a bearer token under a deterministic client ID derived from
// its SHA-256 digest so request_dedup identity remains stable across Engine restarts.
func (s *TokenStore) AddToken(label, plaintext string) string {
	digest := HashToken(plaintext)
	id := "tok-" + hex.EncodeToString(digest[:8])
	s.mu.Lock()
	s.entries[id] = &tokenEntry{
		id:    id,
		label: label,
		hash:  digest,
	}
	s.mu.Unlock()
	return id
}

// Verify checks Authorization bearer token in constant time and returns the client ID if valid.
func (s *TokenStore) Verify(plaintext string) (string, bool) {
	if plaintext == "" {
		return "", false
	}
	got := HashToken(plaintext)
	s.mu.RLock()
	defer s.mu.RUnlock()

	var matchedID string
	matched := 0
	for _, e := range s.entries {
		if e.revoked {
			continue
		}
		if subtle.ConstantTimeCompare(got[:], e.hash[:]) == 1 {
			matched = 1
			matchedID = e.id
		}
	}
	return matchedID, matched == 1
}

// Revoke marks a client token revoked and triggers active connection termination.
func (s *TokenStore) Revoke(clientID string) bool {
	s.mu.Lock()
	e, ok := s.entries[clientID]
	if ok {
		e.revoked = true
	}
	hook := s.onRevoke
	s.mu.Unlock()
	if ok && hook != nil {
		hook(clientID)
	}
	return ok
}
