package storage

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/google/uuid"
)

// CredentialRecord holds a persisted credential's metadata and SHA-256 token hash (never plaintext).
type CredentialRecord struct {
	ID        string
	Label     string
	TokenHash string
	CreatedAt time.Time
	RevokedAt *time.Time
}

// CreateCredential persists a new device credential hash in SQLite (plaintext token is never stored).
func (s *Store) CreateCredential(label, tokenHashHex string) (protocol.Credential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	label = strings.TrimSpace(label)
	if label == "" {
		label = "device"
	}
	now := time.Now().UTC()
	cred := protocol.Credential{
		ID:        "cred-" + uuid.NewString()[:8],
		Label:     label,
		CreatedAt: now,
	}
	if _, err := s.db.Exec(
		`INSERT INTO credentials(id, label, token_hash, created_at) VALUES (?, ?, ?, ?)`,
		cred.ID, cred.Label, tokenHashHex, now.UnixMilli(),
	); err != nil {
		return protocol.Credential{}, err
	}
	return cred, nil
}

// ListCredentials returns all stored device credentials (active and revoked) without hashes or tokens.
func (s *Store) ListCredentials() ([]protocol.Credential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rows, err := s.db.Query(`SELECT id, label, created_at, revoked_at FROM credentials ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]protocol.Credential, 0)
	for rows.Next() {
		var c protocol.Credential
		var createdMS int64
		var revokedMS sql.NullInt64
		if err := rows.Scan(&c.ID, &c.Label, &createdMS, &revokedMS); err != nil {
			return nil, err
		}
		c.CreatedAt = time.UnixMilli(createdMS).UTC()
		if revokedMS.Valid {
			rt := time.UnixMilli(revokedMS.Int64).UTC()
			c.RevokedAt = &rt
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ListActiveCredentialRecords returns all non-revoked credential hashes for loading into TokenStore on startup.
func (s *Store) ListActiveCredentialRecords() ([]CredentialRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rows, err := s.db.Query(`SELECT id, label, token_hash, created_at FROM credentials WHERE revoked_at IS NULL ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]CredentialRecord, 0)
	for rows.Next() {
		var rec CredentialRecord
		var createdMS int64
		if err := rows.Scan(&rec.ID, &rec.Label, &rec.TokenHash, &createdMS); err != nil {
			return nil, err
		}
		rec.CreatedAt = time.UnixMilli(createdMS).UTC()
		out = append(out, rec)
	}
	return out, rows.Err()
}

// RevokeCredential marks a credential revoked in SQLite. Returns ErrNotFound if missing.
func (s *Store) RevokeCredential(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	var exists int
	var revokedMS sql.NullInt64
	err := s.db.QueryRow(`SELECT 1, revoked_at FROM credentials WHERE id = ?`, id).Scan(&exists, &revokedMS)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if revokedMS.Valid {
		return nil // idempotent revoke
	}
	_, err = s.db.Exec(`UPDATE credentials SET revoked_at = ? WHERE id = ?`, time.Now().UTC().UnixMilli(), id)
	return err
}
