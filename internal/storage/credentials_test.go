package storage

import (
	"encoding/hex"
	"errors"
	"path/filepath"
	"testing"
)

func TestCredentialTerminalEnabledPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	hash := hex.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	cred, err := db.CreateCredential("phone", hash)
	if err != nil {
		t.Fatal(err)
	}
	terminalEnabled := func() (listed, loaded bool) {
		t.Helper()
		list, err := db.ListCredentials()
		if err != nil || len(list) != 1 {
			t.Fatalf("ListCredentials = %+v, %v", list, err)
		}
		recs, err := db.ListActiveCredentialRecords()
		if err != nil || len(recs) != 1 {
			t.Fatalf("ListActiveCredentialRecords = %+v, %v", recs, err)
		}
		return list[0].TerminalEnabled, recs[0].TerminalEnabled
	}

	// A new device may not open terminals.
	if listed, loaded := terminalEnabled(); listed || loaded {
		t.Fatalf("a new credential has the terminal right: listed=%v loaded=%v", listed, loaded)
	}
	got, err := db.SetCredentialTerminalEnabled(cred.ID, true)
	if err != nil || got.ID != cred.ID || !got.TerminalEnabled {
		t.Fatalf("SetCredentialTerminalEnabled = %+v, %v", got, err)
	}
	if listed, loaded := terminalEnabled(); !listed || !loaded {
		t.Fatalf("the granted right is not stored: listed=%v loaded=%v", listed, loaded)
	}
	if _, err := db.SetCredentialTerminalEnabled("cred-nope", true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SetCredentialTerminalEnabled on unknown credential = %v, want ErrNotFound", err)
	}

	// Revoking keeps the record with its flag, and withdrawing is stored as well.
	if err := db.RevokeCredential(cred.ID); err != nil {
		t.Fatal(err)
	}
	if list, err := db.ListCredentials(); err != nil || len(list) != 1 || !list[0].TerminalEnabled || list[0].RevokedAt == nil {
		t.Fatalf("revoked credential = %+v, %v", list, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer db.Close()
	if list, err := db.ListCredentials(); err != nil || len(list) != 1 || !list[0].TerminalEnabled {
		t.Fatalf("the right did not survive a reopen: %+v, %v", list, err)
	}
	if got, err := db.SetCredentialTerminalEnabled(cred.ID, false); err != nil || got.TerminalEnabled {
		t.Fatalf("withdraw = %+v, %v", got, err)
	}
}
