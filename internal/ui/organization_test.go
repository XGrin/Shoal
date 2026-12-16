package ui

import (
	"context"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/engine"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/transport"
)

func TestOrganizationMigrationAndMobileFeed(t *testing.T) {
	ctx := context.Background()
	eng, err := engine.Open(engine.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	ws, err := eng.Store().AddWorkspace("work", t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	sess, err := eng.Store().CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi, Title: "Archived example"})
	if err != nil {
		t.Fatal(err)
	}
	token, err := transport.GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	ts := transport.NewTokenStore()
	ts.AddToken("test", token)
	srv := transport.NewServer(eng, ts, transport.ServerOptions{LoopbackOnly: true})
	url, err := srv.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(ctx)
	connect := func(id string, kind client.HostKind) *client.EngineClient {
		c := client.NewEngineClient(client.EngineClientOptions{})
		c.AddHost(client.HostConfig{ID: id, Kind: kind, URL: url, Token: token})
		if err := c.ConnectHost(ctx, id); err != nil {
			t.Fatal(err)
		}
		return c
	}
	mac := connect("local", client.HostLocal)
	defer mac.Close()
	phone := connect("ipad", client.HostRemote)
	defer phone.Close()
	store := client.NewPrefsStore(t.TempDir())
	p := client.DefaultSidebarPrefs()
	key := client.SessionKey{HostID: "local", SessionID: sess.ID}
	p.Archived = []client.SessionKey{key}
	if err := store.SaveSidebar(p); err != nil {
		t.Fatal(err)
	}
	app := NewApp(mac, Options{SidebarStore: store, Lang: LangZH})
	desk := newUITester(t, app.View, 1194, 834)
	defer desk.Close()
	waitForUI(t, desk, 3*time.Second, "migration", func() bool {
		return app.organizations["local"].done == nil && len(phone.Organization("ipad").Archived) == 1
	})
	mobile := NewApp(phone, Options{Lang: LangZH})
	tt := newUITester(t, mobile.View, 390, 844)
	defer tt.Close()
	waitForUI(t, tt, 3*time.Second, "archive shelf", func() bool { return tt.HasText("已归档") && !tt.HasText(sess.Title) })
	app.placeSession(key, "pinned")
	waitForUI(t, tt, 3*time.Second, "pinned", func() bool { return tt.HasText(sess.Title) && tt.HasText("已置顶") })
}

type receiptClient struct {
	*client.MockClient
	calls chan int64
}

func (c *receiptClient) Organization(string) protocol.Organization {
	return protocol.Organization{Revision: 1, LastEdit: 1}
}
func (c *receiptClient) SetOrganization(_ context.Context, _ string, o protocol.Organization) (protocol.Organization, error) {
	return o, nil
}
func (c *receiptClient) MarkRead(_ context.Context, _ client.SessionKey, seq int64) error {
	c.calls <- seq
	return nil
}

func TestVisibleReadCoalescesAndSkipsOffline(t *testing.T) {
	c := &receiptClient{client.NewMockClient(client.MockOptions{}), make(chan int64, 10)}
	a := NewApp(c, Options{})
	tt := newUITester(t, a.View, 1194, 834)
	defer tt.Close()
	key := client.SessionKey{HostID: "test", SessionID: "cached"}
	a.activeKey.Set(key)
	st := &organizationState{}
	a.organizations = map[string]*organizationState{"test": st}
	a.hosts.Set([]client.Host{{ID: "test", ConnState: client.ConnOffline}})
	a.markVisibleRead(key, 10)
	if len(st.pendingReads) != 0 {
		t.Fatal("offline receipt queued")
	}
	a.hosts.Set([]client.Host{{ID: "test", ConnState: client.ConnConnected}})
	for _, seq := range []int64{10, 10, 11, 12} {
		a.markVisibleRead(key, seq)
	}
	waitForUI(t, tt, 3*time.Second, "read through", func() bool { return st.current.ReadThrough["cached"] == 12 })
	if len(c.calls) != 2 || <-c.calls != 10 || <-c.calls != 12 {
		t.Fatal("read receipts not coalesced")
	}
}

func TestOrganizationFlushSharesDeadline(t *testing.T) {
	a := &App{organizations: map[string]*organizationState{}}
	for _, host := range []string{"one", "two"} {
		a.organizations[host] = &organizationState{done: make(chan organizationResult), cancel: func() {}}
	}
	start := time.Now()
	a.flushOrganizations()
	if time.Since(start) > 2500*time.Millisecond {
		t.Fatal("shutdown budget multiplied by host count")
	}
}

type migrationClient struct {
	*client.MockClient
	attempts int
}

func (c *migrationClient) Organization(string) protocol.Organization                { return protocol.Organization{} }
func (c *migrationClient) MarkRead(context.Context, client.SessionKey, int64) error { return nil }
func (c *migrationClient) SetOrganization(_ context.Context, _ string, o protocol.Organization) (protocol.Organization, error) {
	c.attempts++
	if c.attempts == 1 {
		return protocol.Organization{}, client.ErrHostOffline
	}
	o.Revision = 1
	o.LastEdit = 1
	return o, nil
}

func TestRemoteSidebarMigrationRetry(t *testing.T) {
	c := &migrationClient{MockClient: client.NewMockClient(client.MockOptions{})}
	a := NewApp(c, Options{})
	tt := newUITester(t, a.View, 1194, 834)
	defer tt.Close()
	h := client.Host{ID: "remote", Kind: client.HostRemote, ConnState: client.ConnConnected}
	a.legacySidebar = client.SidebarPrefs{Sections: []client.SidebarSection{{Host: h.ID, Name: "work"}, {Host: "other", Name: "other"}}}
	a.syncOrganization(h)
	st := a.organizations[h.ID]
	waitForUI(t, tt, 3*time.Second, "failed import", func() bool { return st.done == nil })
	a.syncOrganization(h)
	waitForUI(t, tt, 3*time.Second, "retried import", func() bool { return st.done == nil && st.current.Revision == 1 })
	if len(st.current.Groups) != 1 || st.current.Groups[0].Name != "work" {
		t.Fatal(st.current.Groups)
	}
}
