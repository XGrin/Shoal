package ui

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/engine"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/transport"
)

func TestEngineOrganizationAndMobileFeed(t *testing.T) {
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
	ts.AddHash("test", "test", transport.HashToken(token))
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
	dir := t.TempDir()
	store := client.NewPrefsStore(dir)
	key := client.SessionKey{HostID: "local", SessionID: sess.ID}
	if err := os.WriteFile(filepath.Join(dir, "prefs.json"), []byte(`{"sidebar":{"archiveAfterDays":30},"disabled_providers":{"pi":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	app := NewApp(mac, Options{SidebarStore: store, Lang: LangZH})
	desk := newUITester(t, app.View, 1194, 834)
	defer desk.Close()
	settleFrames(desk)
	if o := app.organizations["local"].desired(); o.ArchiveAfterDays != 0 || o.Agents.DisabledProviders["pi"] {
		t.Fatal(o)
	}
	app.toggleFavoriteModel(client.ProviderPi, "example")
	app.placeSession(key, "archived")
	waitForUI(t, desk, 3*time.Second, "archive and favorite", func() bool {
		return app.organizations["local"].done == nil && phone.Organization("ipad").Agents.FavoriteModels["pi:example"] && len(phone.Organization("ipad").Archived) == 1
	})
	mobile := NewApp(phone, Options{Lang: LangZH})
	tt := newUITester(t, mobile.View, 390, 844)
	defer tt.Close()
	waitForUI(t, tt, 3*time.Second, "archive shelf", func() bool { return tt.HasText("已归档") && !tt.HasText(sess.Title) })
	app.placeSession(key, "pinned")
	waitForUI(t, tt, 3*time.Second, "pinned", func() bool { return tt.HasText(sess.Title) && tt.HasText("已置顶") })
}

type receiptClient struct {
	client.Client
	archived []string
	calls    chan int64
}

func (c *receiptClient) Organization(string) protocol.Organization {
	return protocol.Organization{Revision: 1, LastEdit: 1, Archived: c.archived}
}
func (c *receiptClient) SetOrganization(_ context.Context, _ string, o protocol.Organization) (protocol.Organization, error) {
	return o, nil
}
func (c *receiptClient) MarkRead(_ context.Context, _ client.SessionKey, seq int64) error {
	c.calls <- seq
	return nil
}

func TestVisibleReadCoalescesAndSkipsOffline(t *testing.T) {
	c := &receiptClient{Client: client.NewMockClient(client.MockOptions{}), calls: make(chan int64, 10)}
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

type retryClient struct {
	*client.MockClient
	attempts int
}

func (c *retryClient) Organization(string) protocol.Organization                { return protocol.Organization{} }
func (c *retryClient) MarkRead(context.Context, client.SessionKey, int64) error { return nil }
func (c *retryClient) SetOrganization(_ context.Context, _ string, o protocol.Organization) (protocol.Organization, error) {
	c.attempts++
	if c.attempts == 1 {
		return protocol.Organization{}, client.ErrHostOffline
	}
	o.Revision = 1
	o.LastEdit = 1
	return o, nil
}

func TestOrganizationEditRollbackAndRetry(t *testing.T) {
	c := &retryClient{MockClient: client.NewMockClient(client.MockOptions{})}
	a := NewApp(c, Options{})
	tt := newUITester(t, a.View, 1194, 834)
	defer tt.Close()
	settleFrames(tt)
	key := a.activeKey.Peek()
	st := a.organizations[key.HostID]
	a.placeSession(key, "pinned")
	waitForUI(t, tt, 3*time.Second, "failed edit", func() bool { return st.done == nil })
	if len(st.current.Pinned) != 0 || len(a.sidebarPrefs.Peek().Pinned) != 0 {
		t.Fatal(st.current)
	}
	a.placeSession(key, "pinned")
	waitForUI(t, tt, 3*time.Second, "retried edit", func() bool { return st.done == nil && st.current.Revision == 1 })
	if len(st.current.Pinned) != 1 || st.current.Pinned[0] != key.SessionID {
		t.Fatal(st.current)
	}
}

func TestComposerPreferencesStayOnChatHost(t *testing.T) {
	a := NewApp(&receiptClient{Client: client.NewMockClient(client.MockOptions{})}, Options{})
	chat := a.activeKey.Peek().HostID
	const other = "nas-linux"
	if chat == "" || chat == other {
		t.Fatal(chat)
	}
	a.settingsHost.Set(other)
	// Hold pending writes so we can inspect the next changes for each Engine.
	a.organizations = map[string]*organizationState{
		chat:  {done: make(chan organizationResult)},
		other: {done: make(chan organizationResult)},
	}
	a.projectOrganizations()
	a.toggleFavoriteModel(client.ProviderCodex, "chat-model")
	key := client.ModelPrefKey(client.ProviderCodex, "chat-model")
	if !a.organizations[chat].desired().Agents.FavoriteModels[key] || a.organizations[other].queued != nil || a.agentPrefs.Peek().FavoriteModels[key] {
		t.Error("favorite went to settings host")
	}
	a.provider.Set(string(client.ProviderCodex))
	a.setProviderEnabled(client.ProviderCodex, false)
	if a.provider.Peek() != string(client.ProviderCodex) || !a.organizations[other].desired().Agents.DisabledProviders[string(client.ProviderCodex)] {
		t.Error("settings changed the chat provider")
	}

	p := a.sidebarPrefs.Peek()
	p.ArchiveAfterDays = 7
	a.saveSidebar(p)
	a.createSidebarSection()
	a.placeSession(client.SessionKey{HostID: other, SessionID: "same"}, "pinned")
	chatOrg, settingsOrg := a.organizations[chat].desired(), a.organizations[other].desired()
	if len(chatOrg.Groups) != 1 || chatOrg.ArchiveAfterDays != 0 || !chatOrg.Agents.FavoriteModels[key] || len(chatOrg.Pinned) != 0 {
		t.Errorf("chat organization: %+v", chatOrg)
	}
	if len(settingsOrg.Groups) != 0 || settingsOrg.ArchiveAfterDays != 7 || !settingsOrg.Agents.DisabledProviders[string(client.ProviderCodex)] || len(settingsOrg.Pinned) != 1 {
		t.Errorf("settings organization: %+v", settingsOrg)
	}
}
