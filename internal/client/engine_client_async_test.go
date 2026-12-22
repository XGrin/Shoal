package client_test

import (
	"context"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
)

func TestAsyncCreatedSessionIsSubscribedBeforeCompletion(t *testing.T) {
	_, _, url, token := startTestEngineServer(t, &fakeAdapter{provider: protocol.ProviderPi})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c := client.NewEngineClient(client.EngineClientOptions{DeltaCoalesce: -1})
	defer c.Close()
	c.AddHost(client.HostConfig{ID: "local", Name: "Test", Kind: client.HostLocal, URL: url, Token: token})
	if err := c.ConnectHost(ctx, "local"); err != nil {
		t.Fatal(err)
	}
	ws, err := c.AddWorkspace(ctx, "local", "test", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, atLocation := range []bool{false, true} {
		t.Run(map[bool]string{false: "default", true: "no project"}[atLocation], func(t *testing.T) {
			type result struct {
				session client.Session
				err     error
			}
			completed := make(chan result, 1)
			done := func(sess client.Session, _ []client.Item, _ []client.DiffFile, err error) {
				completed <- result{sess, err}
			}
			if atLocation {
				c.CreateSessionAtAsync(ctx, "local", "", client.ProviderPi, "", client.SessionLocation{NoProject: true}, done)
			} else {
				c.CreateSessionAsync(ctx, "local", ws.ID, client.ProviderPi, "", done)
			}
			var r result
			select {
			case r = <-completed:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if r.err != nil || r.session.ID == "" {
				t.Fatalf("creation: session=%v err=%v", r.session, r.err)
			}
			key := r.session.Key()
			c.ActivateSession(key)
			c.SaveDraft(key, "new draft")
			if c.ClearDraftIfMatch(key, "sent draft") {
				t.Fatal("cleared an edited draft")
			}
			cached, _, _, err := c.PanelSnapshot(key)
			if err != nil || cached.Draft != "new draft" {
				t.Fatalf("cache lost draft: %q, %v", cached.Draft, err)
			}
			if !c.ClearDraftIfMatch(key, "new draft") {
				t.Fatal("failed to clear matching draft")
			}
			updated := make(chan struct{}, 1)
			unsubscribe := c.Subscribe(func(ev client.Event) {
				if ev.Kind == client.EventItemAdded && ev.HostID == key.HostID && ev.SessionID == key.SessionID {
					select {
					case updated <- struct{}{}:
					default:
					}
				}
			})
			defer unsubscribe()
			// Use a second client to start a turn: this client can only learn its
			// transcript through the subscription established by async creation.
			writer := client.NewEngineClient(client.EngineClientOptions{DeltaCoalesce: -1})
			defer writer.Close()
			writer.AddHost(client.HostConfig{ID: "local", Name: "Test", Kind: client.HostLocal, URL: url, Token: token})
			if err := writer.ConnectHost(ctx, "local"); err != nil {
				t.Fatal(err)
			}
			if err := writer.SendMessage(ctx, key, "external turn", client.SendOptions{}); err != nil {
				t.Fatal(err)
			}
			select {
			case <-updated:
			case <-ctx.Done():
				t.Fatal("async-created session did not receive transcript events")
			}
		})
	}
}

func TestSessionDetailSwitchesSessionsAndUnsubscribesPreviousAsync(t *testing.T) {
	_, _, url, token := startTestEngineServer(t, &fakeAdapter{provider: protocol.ProviderPi})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	c := client.NewEngineClient(client.EngineClientOptions{DeltaCoalesce: -1})
	defer c.Close()
	c.AddHost(client.HostConfig{ID: "local", Name: "Test", Kind: client.HostLocal, URL: url, Token: token})
	if err := c.ConnectHost(ctx, "local"); err != nil {
		t.Fatal(err)
	}
	ws, err := c.AddWorkspace(ctx, "local", "test", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sessA, err := c.CreateSession(ctx, "local", ws.ID, client.ProviderPi, "")
	if err != nil {
		t.Fatal(err)
	}
	sessB, err := c.CreateSession(ctx, "local", ws.ID, client.ProviderPi, "")
	if err != nil {
		t.Fatal(err)
	}

	// Open session A so it becomes active and subscribed.
	if _, _, _, err := c.SessionDetail(sessA.Key()); err != nil {
		t.Fatalf("SessionDetail(A): %v", err)
	}
	// Switching to session B dispatches prevSubID unsubscribe asynchronously and subscribes B.
	if _, _, _, err := c.SessionDetail(sessB.Key()); err != nil {
		t.Fatalf("SessionDetail(B): %v", err)
	}

	gotB := make(chan struct{}, 1)
	unsub := c.Subscribe(func(ev client.Event) {
		if ev.Kind == client.EventItemAdded && ev.SessionID == sessB.ID {
			select {
			case gotB <- struct{}{}:
			default:
			}
		}
	})
	defer unsub()

	writer := client.NewEngineClient(client.EngineClientOptions{DeltaCoalesce: -1})
	defer writer.Close()
	writer.AddHost(client.HostConfig{ID: "local", Name: "Test", Kind: client.HostLocal, URL: url, Token: token})
	if err := writer.ConnectHost(ctx, "local"); err != nil {
		t.Fatal(err)
	}
	if err := writer.SendMessage(ctx, sessB.Key(), "hello B", client.SendOptions{}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gotB:
	case <-ctx.Done():
		t.Fatal("session B did not receive live events after switching from session A")
	}
}
