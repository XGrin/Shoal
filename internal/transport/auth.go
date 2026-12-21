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

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/storage"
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
	id              string
	label           string
	hash            [32]byte
	localOnly       bool
	revoked         bool
	terminalEnabled bool
}

// TokenStore validates bearer tokens in constant time using SHA-256 digests and supports live revocation
// across one or more RPC listeners (local loopback + optional remote WSS).
type TokenStore struct {
	credMu      sync.Mutex // serializes SQLite+memory credential create/revoke pairs
	mu          sync.RWMutex
	entries     map[string]*tokenEntry
	nextHookID  uint64
	revokeHooks map[uint64]func(clientID string)
	// online counts authenticated connections per credential across every listener sharing
	// this store, so the loopback admin sees devices connected to the remote listener.
	online        map[string]int
	presenceHooks map[uint64]func()
}

func NewTokenStore() *TokenStore {
	return &TokenStore{
		entries:     make(map[string]*tokenEntry),
		revokeHooks: make(map[uint64]func(clientID string)),
	}
}

// CreatePersisted generates a 32-byte bearer token, persists its SHA-256 hash in st, and registers
// it in memory atomically under credMu so a concurrent revoke cannot race with creation.
func (s *TokenStore) CreatePersisted(st *storage.Store, label string) (protocol.Credential, string, error) {
	s.credMu.Lock()
	defer s.credMu.Unlock()

	plaintext, err := GenerateToken()
	if err != nil {
		return protocol.Credential{}, "", err
	}
	digest := HashToken(plaintext)
	cred, err := st.CreateCredential(label, hex.EncodeToString(digest[:]))
	if err != nil {
		return protocol.Credential{}, "", err
	}
	s.AddHash(cred.ID, cred.Label, digest)
	return cred, plaintext, nil
}

// RevokePersisted marks credentialID revoked in SQLite and immediately disconnects all active
// sessions using it across every attached listener under credMu.
func (s *TokenStore) RevokePersisted(st *storage.Store, credentialID string) error {
	s.credMu.Lock()
	defer s.credMu.Unlock()

	if err := st.RevokeCredential(credentialID); err != nil {
		return err
	}
	s.Revoke(credentialID)
	return nil
}

// AddRevokeHook registers a listener callback triggered whenever a credential is revoked
// and returns an idempotent unregister function that should be called when the listener closes.
func (s *TokenStore) AddRevokeHook(fn func(clientID string)) func() {
	if fn == nil {
		return func() {}
	}
	s.mu.Lock()
	if s.revokeHooks == nil {
		s.revokeHooks = make(map[uint64]func(clientID string))
	}
	s.nextHookID++
	id := s.nextHookID
	s.revokeHooks[id] = fn
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		delete(s.revokeHooks, id)
		s.mu.Unlock()
	}
}

// AddLocalOnlyToken registers a bearer token restricted strictly to local loopback listeners
// (e.g. shoald's local-default engine.token, which must never be accepted on remote WSS ports).
func (s *TokenStore) AddLocalOnlyToken(label, plaintext string) string {
	digest := HashToken(plaintext)
	id := "tok-" + hex.EncodeToString(digest[:8])
	s.mu.Lock()
	s.entries[id] = &tokenEntry{
		id:        id,
		label:     label,
		hash:      digest,
		localOnly: true,
	}
	s.mu.Unlock()
	return id
}

// AddHash registers an already-hashed credential under an explicit ID (e.g. loaded from SQLite)
// without the right to open terminals.
func (s *TokenStore) AddHash(id, label string, digest [32]byte) {
	s.AddCredential(id, label, digest, false)
}

// AddCredential registers an already-hashed credential under an explicit ID with whether its
// device may open terminals.
func (s *TokenStore) AddCredential(id, label string, digest [32]byte, terminalEnabled bool) {
	s.mu.Lock()
	s.entries[id] = &tokenEntry{
		id:              id,
		label:           label,
		hash:            digest,
		terminalEnabled: terminalEnabled,
	}
	s.mu.Unlock()
}

// LoadFromStore loads all active (non-revoked) persisted credentials from SQLite into TokenStore.
func (s *TokenStore) LoadFromStore(st *storage.Store) error {
	recs, err := st.ListActiveCredentialRecords()
	if err != nil {
		return err
	}
	for _, r := range recs {
		raw, err := hex.DecodeString(r.TokenHash)
		if err != nil || len(raw) != 32 {
			continue
		}
		var digest [32]byte
		copy(digest[:], raw)
		s.AddCredential(r.ID, r.Label, digest, r.TerminalEnabled)
	}
	return nil
}

// SetTerminalEnabledPersisted records whether a paired device may open terminals and applies it
// to the credential's live entries at once, so a connected device is bound by it without a
// reconnect. Returns the credential as stored.
func (s *TokenStore) SetTerminalEnabledPersisted(st *storage.Store, credentialID string, enabled bool) (protocol.Credential, error) {
	s.credMu.Lock()
	defer s.credMu.Unlock()

	cred, err := st.SetCredentialTerminalEnabled(credentialID, enabled)
	if err != nil {
		return protocol.Credential{}, err
	}
	s.mu.Lock()
	if e := s.entries[credentialID]; e != nil {
		e.terminalEnabled = enabled
	}
	s.mu.Unlock()
	return cred, nil
}

// TerminalEnabled reports whether clientID may open terminals: the local admin always may, a
// paired device only after the admin enabled it for that device.
func (s *TokenStore) TerminalEnabled(clientID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e := s.entries[clientID]
	return e != nil && (e.localOnly || e.terminalEnabled)
}

// VerifyForListener checks Authorization bearer token in constant time, rejecting local-only
// admin tokens on non-loopback remote WSS listeners. Returns (clientID, isAdmin, ok).
func (s *TokenStore) VerifyForListener(plaintext string, isLoopbackListener bool) (string, bool, bool) {
	if plaintext == "" {
		return "", false, false
	}
	got := HashToken(plaintext)
	s.mu.RLock()
	defer s.mu.RUnlock()

	var matchedID string
	var isAdmin bool
	matched := 0
	for _, e := range s.entries {
		if e.revoked || (e.localOnly && !isLoopbackListener) {
			continue
		}
		if subtle.ConstantTimeCompare(got[:], e.hash[:]) == 1 {
			matched = 1
			matchedID = e.id
			isAdmin = e.localOnly
		}
	}
	return matchedID, isAdmin, matched == 1
}

// IsActive reports whether clientID is currently registered and not revoked.
func (s *TokenStore) IsActive(clientID string) bool {
	s.mu.RLock()
	e, ok := s.entries[clientID]
	active := ok && !e.revoked
	s.mu.RUnlock()
	return active
}

// Revoke marks a client token revoked and triggers active connection termination on all attached servers.
func (s *TokenStore) Revoke(clientID string) bool {
	s.mu.Lock()
	e, ok := s.entries[clientID]
	if ok {
		e.revoked = true
	}
	hooks := make([]func(string), 0, len(s.revokeHooks))
	for _, hook := range s.revokeHooks {
		hooks = append(hooks, hook)
	}
	s.mu.Unlock()
	if ok {
		for _, hook := range hooks {
			hook(clientID)
		}
	}
	return ok
}

// Attach records an authenticated connection for clientID until the returned func is called.
// Presence hooks run when the credential goes online or offline.
func (s *TokenStore) Attach(clientID string) func() {
	s.mu.Lock()
	if s.online == nil {
		s.online = make(map[string]int)
	}
	s.online[clientID]++
	hooks := s.presenceChangedLocked(s.online[clientID] == 1)
	s.mu.Unlock()
	runHooks(hooks)
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			s.online[clientID]--
			gone := s.online[clientID] == 0
			if gone {
				delete(s.online, clientID)
			}
			hooks := s.presenceChangedLocked(gone)
			s.mu.Unlock()
			runHooks(hooks)
		})
	}
}

func (s *TokenStore) presenceChangedLocked(changed bool) []func() {
	if !changed {
		return nil
	}
	hooks := make([]func(), 0, len(s.presenceHooks))
	for _, h := range s.presenceHooks {
		hooks = append(hooks, h)
	}
	return hooks
}

func runHooks(hooks []func()) {
	for _, h := range hooks {
		h()
	}
}

// Online reports whether clientID has an authenticated connection right now.
func (s *TokenStore) Online(clientID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.online[clientID] > 0
}

// AddPresenceHook registers fn to run whenever a credential goes online or offline and returns
// an unregister function.
func (s *TokenStore) AddPresenceHook(fn func()) func() {
	s.mu.Lock()
	if s.presenceHooks == nil {
		s.presenceHooks = make(map[uint64]func())
	}
	s.nextHookID++
	id := s.nextHookID
	s.presenceHooks[id] = fn
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		delete(s.presenceHooks, id)
		s.mu.Unlock()
	}
}

// AuthRateLimiter bounds failed authentication attempts per remote IP within a sliding window.
type AuthRateLimiter struct {
	mu       sync.Mutex
	maxFails int
	window   time.Duration
	fails    map[string][]time.Time
}

func NewAuthRateLimiter(maxFails int, window time.Duration) *AuthRateLimiter {
	if maxFails <= 0 {
		maxFails = 10
	}
	if window <= 0 {
		window = time.Minute
	}
	return &AuthRateLimiter{
		maxFails: maxFails,
		window:   window,
		fails:    make(map[string][]time.Time),
	}
}

func (l *AuthRateLimiter) Allow(ip string) bool {
	if l == nil {
		return true
	}
	now := time.Now()
	cutoff := now.Add(-l.window)

	l.mu.Lock()
	defer l.mu.Unlock()
	list := l.pruneLocked(ip, cutoff)
	return len(list) < l.maxFails
}

func (l *AuthRateLimiter) RecordFailure(ip string) {
	if l == nil {
		return
	}
	now := time.Now()
	cutoff := now.Add(-l.window)

	l.mu.Lock()
	defer l.mu.Unlock()
	// Bound total tracked IP keys while preserving active rate-limited blocks.
	if len(l.fails) >= 4096 {
		for k := range l.fails {
			if len(l.pruneLocked(k, cutoff)) == 0 {
				delete(l.fails, k)
			}
		}
		// If still full, evict non-blocked entries with oldest last-failure timestamp first.
		for len(l.fails) >= 4096 {
			var victim string
			var oldest time.Time
			for k, v := range l.fails {
				if len(v) >= l.maxFails {
					continue
				}
				last := v[len(v)-1]
				if victim == "" || last.Before(oldest) {
					victim = k
					oldest = last
				}
			}
			if victim == "" {
				// All entries are actively blocked; evict single oldest block rather than wiping all.
				for k, v := range l.fails {
					last := v[len(v)-1]
					if victim == "" || last.Before(oldest) {
						victim = k
						oldest = last
					}
				}
			}
			if victim == "" {
				break
			}
			delete(l.fails, victim)
		}
	}
	list := l.pruneLocked(ip, cutoff)
	if len(list) < l.maxFails {
		l.fails[ip] = append(list, now)
	} else {
		// Keep slice bounded at maxFails while sliding the window forward.
		copy(list, list[1:])
		list[len(list)-1] = now
		l.fails[ip] = list
	}
}

func (l *AuthRateLimiter) Reset(ip string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	delete(l.fails, ip)
	l.mu.Unlock()
}

func (l *AuthRateLimiter) pruneLocked(ip string, cutoff time.Time) []time.Time {
	list := l.fails[ip]
	i := 0
	for i < len(list) && list[i].Before(cutoff) {
		i++
	}
	if i > 0 {
		list = append([]time.Time(nil), list[i:]...)
		if len(list) == 0 {
			delete(l.fails, ip)
			return nil
		}
		l.fails[ip] = list
	}
	return list
}
