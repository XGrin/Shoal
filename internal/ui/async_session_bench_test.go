package ui

import (
	"context"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
)

type delayedDetailClient struct {
	*client.MockClient
	delay time.Duration
}

func (c *delayedDetailClient) SessionDetail(key client.SessionKey) (client.Session, []client.Item, []client.DiffFile, error) {
	if c.delay > 0 {
		time.Sleep(c.delay)
	}
	return c.MockClient.SessionDetail(key)
}

func (c *delayedDetailClient) LoadEarlierItems(ctx context.Context, key client.SessionKey) ([]client.Item, bool, error) {
	if c.delay > 0 {
		time.Sleep(c.delay)
	}
	return nil, true, nil
}

func BenchmarkSelectSessionUIThread(b *testing.B) {
	mc := client.NewMockClient(client.MockOptions{})
	dc := &delayedDetailClient{MockClient: mc}
	app := NewApp(dc, Options{Lang: LangEN})
	tt := newUITester(b, app.View, 1280, 800)
	defer tt.Close()
	tt.Frame()

	hosts := mc.Hosts()
	var keys []client.SessionKey
	for _, h := range hosts {
		for _, s := range mc.Sessions(h.ID, "") {
			keys = append(keys, s.Key())
		}
	}
	if len(keys) < 2 {
		b.Fatalf("need at least 2 mock sessions, got %d", len(keys))
	}

	dc.delay = 20 * time.Millisecond
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		app.selectSession(keys[i%len(keys)], false)
	}
	b.StopTimer()
}

func BenchmarkLoadEarlierItemsLocalUIThread(b *testing.B) {
	mc := client.NewMockClient(client.MockOptions{})
	dc := &delayedDetailClient{MockClient: mc}
	app := NewApp(dc, Options{Lang: LangEN})
	tt := newUITester(b, app.View, 1280, 800)
	defer tt.Close()
	tt.Frame()

	var localKey client.SessionKey
	for _, h := range mc.Hosts() {
		if h.Kind != client.HostLocal {
			continue
		}
		if ss := mc.Sessions(h.ID, ""); len(ss) > 0 {
			localKey = ss[0].Key()
			break
		}
	}
	if localKey.SessionID == "" {
		b.Fatal("no local host session found")
	}
	app.selectSession(localKey, false)
	tt.Frame()
	app.hasMoreItems.Set(true)

	dc.delay = 20 * time.Millisecond
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		app.loadingEarlier.Set(false)
		app.loadEarlierItems()
	}
	b.StopTimer()
}
