package client_test

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

func TestAttachmentsAcrossClients(t *testing.T) {
	adapter := &fakeAdapter{provider: protocol.ProviderPi, onPrompt: func(_ context.Context, s *fakeSession, _ string) {
		s.events <- harness.Event{Kind: harness.EventTurnCompleted}
	}}
	eng, _, url, token := startTestEngineServer(t, adapter)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	phone := client.NewEngineClient(client.EngineClientOptions{})
	defer phone.Close()
	phone.AddHost(client.HostConfig{ID: "phone-host", Kind: client.HostRemote, URL: url, Token: token})
	if err := phone.ConnectHost(ctx, "phone-host"); err != nil {
		t.Fatal(err)
	}
	ws, err := phone.AddWorkspace(ctx, "phone-host", "files", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, err := phone.CreateSession(ctx, "phone-host", ws.ID, client.ProviderPi, "")
	if err != nil {
		t.Fatal(err)
	}
	files := []protocol.Attachment{
		{Name: "同名.bin", MIME: protocol.FileMIME, Data: bytes.Repeat([]byte("private attachment bytes"), 210000)},
		{Name: "同名.bin", MIME: protocol.FileMIME, Data: []byte("second file")},
	}
	var turn string
	if err := phone.SendMessage(ctx, sess.Key(), "inspect", client.SendOptions{Attachments: files, OnStarted: func(_ client.SessionKey, id string) { turn = id }}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, "completed attachment turn", func() bool {
		snap, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID})
		return err == nil && snap.Session.ActiveTurnID == ""
	})
	// The second device starts with no local image/file cache and a different host ID.
	mac := client.NewEngineClient(client.EngineClientOptions{})
	defer mac.Close()
	mac.AddHost(client.HostConfig{ID: "mac-host", Kind: client.HostLocal, URL: url, Token: token})
	if err := mac.ConnectHost(ctx, "mac-host"); err != nil {
		t.Fatal(err)
	}
	key := client.SessionKey{HostID: "mac-host", SessionID: sess.ID}
	for i, original := range files {
		file, err := mac.ReadAttachment(ctx, key, turn, i)
		if err != nil || file.Name != original.Name || file.MIME != original.MIME || !bytes.Equal(file.Data, original.Data) {
			t.Fatalf("file %d did not cross devices: %v", i, err)
		}
	}
	snap, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range snap.Items {
		if bytes.Contains(item.Payload, []byte("private attachment bytes")) {
			t.Fatal("file body leaked into snapshot")
		}
		if item.Kind == protocol.ItemUserMessage {
			var msg protocol.MessagePayload
			if err := json.Unmarshal(item.Payload, &msg); err != nil || len(msg.Attachments) != 2 {
				t.Fatalf("attachment names: %v", err)
			}
		}
	}
	if _, err := mac.ReadAttachment(ctx, client.SessionKey{HostID: key.HostID, SessionID: "another"}, turn, 0); err == nil {
		t.Fatal("cross-session read succeeded")
	}
	_, _, otherURL, otherToken := startTestEngineServer(t)
	mac.AddHost(client.HostConfig{ID: "other", Kind: client.HostLocal, URL: otherURL, Token: otherToken})
	if err := mac.ConnectHost(ctx, "other"); err != nil {
		t.Fatal(err)
	}
	if _, err := mac.ReadAttachment(ctx, client.SessionKey{HostID: "other", SessionID: sess.ID}, turn, 0); err == nil {
		t.Fatal("cross-host read succeeded")
	}
	if err := mac.DeleteSession(ctx, key); err != nil {
		t.Fatal(err)
	}
	if _, err := phone.ReadAttachment(ctx, sess.Key(), turn, 0); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("deleted original still readable: %v", err)
	}
}
