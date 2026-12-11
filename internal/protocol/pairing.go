package protocol

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
)

const PairingCodePrefix = "shoal-pair:"

// PairingPayload carries the self-contained connection parameters encoded into a copyable
// pairing code (analogous to T3 Code's pairing link/code). Decoded strictly in client memory
// and never sent in HTTP URLs or logs.
type PairingPayload struct {
	Name            string `json:"n,omitempty"`
	URL             string `json:"u"`
	Token           string `json:"t"`
	CertFingerprint string `json:"f,omitempty"`
}

// EncodePairingCode encodes p into a single copyable shoal-pair:<base64url> token string.
func EncodePairingCode(p PairingPayload) (string, error) {
	p.URL = strings.TrimSpace(p.URL)
	p.Token = strings.TrimSpace(p.Token)
	p.Name = strings.TrimSpace(p.Name)
	p.CertFingerprint = strings.TrimSpace(p.CertFingerprint)
	if p.URL == "" || p.Token == "" {
		return "", errors.New("pairing code requires url and token")
	}
	b, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return PairingCodePrefix + base64.RawURLEncoding.EncodeToString(b), nil
}

// DecodePairingCode parses a shoal-pair:<base64url> code without echoing secrets in errors.
func DecodePairingCode(code string) (PairingPayload, error) {
	s := strings.TrimSpace(code)
	if !strings.HasPrefix(s, PairingCodePrefix) {
		return PairingPayload{}, errors.New("invalid pairing code format")
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(strings.TrimPrefix(s, PairingCodePrefix)))
	if err != nil {
		return PairingPayload{}, errors.New("invalid pairing code encoding")
	}
	var p PairingPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return PairingPayload{}, errors.New("invalid pairing code payload")
	}
	p.Name = strings.TrimSpace(p.Name)
	p.URL = strings.TrimSpace(p.URL)
	p.Token = strings.TrimSpace(p.Token)
	p.CertFingerprint = strings.TrimSpace(p.CertFingerprint)
	if p.URL == "" || p.Token == "" {
		return PairingPayload{}, errors.New("pairing code missing url or token")
	}
	return p, nil
}
