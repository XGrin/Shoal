package storage

import (
	"bytes"
	"errors"
	"path/filepath"
	"testing"

	"github.com/XGrin/Shoal/internal/protocol"
)

func TestAttachmentsPersistWithTurnAndDeleteWithSession(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ws, err := st.AddWorkspace("files", t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	sess, err := st.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi})
	if err != nil {
		t.Fatal(err)
	}
	files := []protocol.Attachment{
		{Name: "同名.txt", MIME: protocol.FileMIME, Data: bytes.Repeat([]byte("abc"), 200000)},
		{Name: "同名.txt", MIME: protocol.FileMIME, Data: []byte("second file")},
	}
	params := protocol.TurnStartParams{SessionID: sess.ID, RequestID: "upload", Input: protocol.TurnInput{Attachments: files}}
	res, _, _, dup, err := st.StartTurnTx("phone", params)
	if err != nil || dup {
		t.Fatalf("start: %v, duplicate %v", err, dup)
	}
	if _, _, _, dup, err = st.StartTurnTx("phone", params); err != nil || !dup {
		t.Fatalf("replay: %v, duplicate %v", err, dup)
	}
	if _, err = st.FinishTurnTx(sess.ID, res.Turn.ID, protocol.TurnCompleted, "", protocol.EventTurnFinished); err != nil {
		t.Fatal(err)
	}
	if err = st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	var largest, countChunks int
	if err := st.db.QueryRow("SELECT max(length(data)), count(*) FROM attachment_chunks").Scan(&largest, &countChunks); err != nil || largest > protocol.AttachmentChunkBytes || countChunks != 4 {
		t.Fatal(largest, countChunks, err)
	}
	for index, file := range files {
		var downloaded []byte
		for offset := 0; offset < len(file.Data); {
			chunk, err := st.ReadAttachment(protocol.AttachmentReadParams{SessionID: sess.ID, TurnID: res.Turn.ID, Index: index, Offset: offset, Limit: protocol.AttachmentChunkBytes - 1})
			if err != nil {
				t.Fatal(err)
			}
			if chunk.Name != file.Name || chunk.MIME != file.MIME || chunk.Size != len(file.Data) || chunk.Offset != offset || len(chunk.Data) == 0 || len(chunk.Data) > protocol.AttachmentChunkBytes {
				t.Fatalf("invalid chunk metadata: %+v", chunk)
			}
			downloaded = append(downloaded, chunk.Data...)
			offset += len(chunk.Data)
		}
		if !bytes.Equal(downloaded, file.Data) {
			t.Fatalf("attachment %d changed", index)
		}
	}
	for _, p := range []protocol.AttachmentReadParams{
		{SessionID: "another", TurnID: res.Turn.ID, Limit: 1},
		{SessionID: sess.ID, TurnID: "../engine.db", Limit: 1},
		{SessionID: sess.ID, TurnID: res.Turn.ID, Index: 2, Limit: 1},
	} {
		if _, err := st.ReadAttachment(p); !errors.Is(err, ErrNotFound) {
			t.Fatalf("foreign reference: %v", err)
		}
	}
	for _, p := range []protocol.AttachmentReadParams{
		{SessionID: sess.ID, TurnID: res.Turn.ID, Index: -1, Limit: 1},
		{SessionID: sess.ID, TurnID: res.Turn.ID, Offset: -1, Limit: 1},
		{SessionID: sess.ID, TurnID: res.Turn.ID, Offset: len(files[0].Data) + 1, Limit: 1},
		{SessionID: sess.ID, TurnID: res.Turn.ID, Limit: 0},
		{SessionID: sess.ID, TurnID: res.Turn.ID, Limit: protocol.AttachmentChunkBytes + 1},
	} {
		if _, err := st.ReadAttachment(p); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("invalid range: %v", err)
		}
	}
	var count int
	if err := st.db.QueryRow(`SELECT count(*) FROM attachments`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("count=%d err=%v", count, err)
	}
	if err := st.DeleteSession(sess.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ReadAttachment(protocol.AttachmentReadParams{SessionID: sess.ID, TurnID: res.Turn.ID, Limit: 1}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted attachment: %v", err)
	}
	if err := st.db.QueryRow(`SELECT count(*) FROM attachments`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("after delete count=%d err=%v", count, err)
	}
}

func TestAttachmentFailureRollsBackTurn(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "engine.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ws, err := st.AddWorkspace("files", t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	sess, err := st.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.db.Exec(`CREATE TRIGGER reject_file BEFORE INSERT ON attachments BEGIN SELECT RAISE(ABORT, 'disk failure'); END`); err != nil {
		t.Fatal(err)
	}
	p := protocol.TurnStartParams{SessionID: sess.ID, RequestID: "upload", Input: protocol.TurnInput{Attachments: []protocol.Attachment{{Name: "a.txt", MIME: protocol.FileMIME, Data: []byte("secret")}}}}
	if _, _, _, _, err := st.StartTurnTx("phone", p); err == nil {
		t.Fatal("accepted attachment that failed to persist")
	}
	for _, table := range []string{"turns", "items", "events", "request_dedup", "attachments"} {
		var count int
		if err := st.db.QueryRow(`SELECT count(*) FROM ` + table).Scan(&count); err != nil || count != 0 {
			t.Fatalf("%s count=%d err=%v", table, count, err)
		}
	}
	if _, err := st.db.Exec(`DROP TRIGGER reject_file`); err != nil {
		t.Fatal(err)
	}
	if _, _, _, dup, err := st.StartTurnTx("phone", p); err != nil || dup {
		t.Fatalf("retry failed: %v, duplicate %v", err, dup)
	}
}

func TestAttachmentMigrationV13(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "engine.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ws, err := st.AddWorkspace("migration", t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	s, err := st.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi})
	if err != nil {
		t.Fatal(err)
	}
	res, _, _, _, err := st.StartTurnTx("test", protocol.TurnStartParams{SessionID: s.ID, Input: protocol.TurnInput{Text: "test"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.db.Exec(`DROP TABLE attachment_chunks; ALTER TABLE attachments DROP COLUMN size; ALTER TABLE attachments ADD COLUMN data BLOB NOT NULL; DELETE FROM schema_migrations WHERE version=14`); err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte("abc"), 200000)
	if _, err = st.db.Exec("INSERT INTO attachments VALUES(?,0,'file','text/plain',?)", res.Turn.ID, data); err != nil {
		t.Fatal(err)
	}
	if err = runMigrations(st.db); err != nil {
		t.Fatal(err)
	}
	for offset := 0; offset < len(data); offset += protocol.AttachmentChunkBytes {
		chunk, err := st.ReadAttachment(protocol.AttachmentReadParams{SessionID: s.ID, TurnID: res.Turn.ID, Offset: offset, Limit: protocol.AttachmentChunkBytes})
		if err != nil || !bytes.Equal(chunk.Data, data[offset:min(len(data), offset+protocol.AttachmentChunkBytes)]) {
			t.Fatalf("migration at %d: %v", offset, err)
		}
	}
}
