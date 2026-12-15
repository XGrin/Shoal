package client_test

import (
	"context"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
)

func TestOrganizationAcrossDevices(t *testing.T) {
	_, _, url, token := startTestEngineServer(t, &fakeAdapter{provider: protocol.ProviderPi})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	connect := func(id string) *client.EngineClient {
		c := client.NewEngineClient(client.EngineClientOptions{})
		t.Cleanup(func() { c.Close() })
		c.AddHost(client.HostConfig{ID: id, Kind: client.HostRemote, URL: url, Token: token})
		if err := c.ConnectHost(ctx, id); err != nil {
			t.Fatal(err)
		}
		return c
	}
	mac, pad := connect("mac"), connect("pad")
	ws, err := mac.AddWorkspace(ctx, "mac", "work", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s, err := mac.CreateSession(ctx, "mac", ws.ID, client.ProviderPi, "")
	if err != nil {
		t.Fatal(err)
	}
	if err = mac.RenameSession(ctx, s.Key(), "from Mac"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 3*time.Second, "inactive session title", func() bool { list := pad.Sessions("pad", ""); return len(list) == 1 && list[0].Title == "from Mac" })
	o := protocol.Organization{Pinned: []string{s.ID}, ArchiveAfterDays: 7, ReadThrough: map[string]int64{s.ID: 1}, Agents: protocol.AgentPreferences{FavoriteModels: map[string]bool{"pi:test": true}}}
	if _, err = mac.SetOrganization(ctx, "mac", o); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 3*time.Second, "organization event", func() bool { return pad.Organization("pad").Revision == 1 })
	if _, err = pad.SetOrganization(ctx, "pad", o); err == nil {
		t.Fatal("stale write accepted")
	}
	o = pad.Organization("pad")
	if len(o.Pinned) != 1 || o.Pinned[0] != s.ID {
		t.Fatal(o)
	}
	o.Pinned = nil
	o.Groups = []protocol.SessionGroup{{Name: "work", Sessions: []string{s.ID}}}
	if _, err = pad.SetOrganization(ctx, "pad", o); err != nil {
		t.Fatal(err)
	}
	other := connect("new")
	o = other.Organization("new")
	if !o.Agents.FavoriteModels["pi:test"] || o.ReadThrough[s.ID] != 1 || len(o.Groups) != 1 || o.Groups[0].Sessions[0] != s.ID || o.ArchiveAfterDays != 7 {
		t.Fatal(o)
	}
	if err = mac.RenameSession(ctx, s.Key(), "second"); err != nil {
		t.Fatal(err)
	}

	if err = mac.MarkRead(ctx, s.Key(), 2); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 3*time.Second, "read delta", func() bool { return other.Organization("new").ReadThrough[s.ID] == 2 })
	if err = pad.MarkRead(ctx, client.SessionKey{HostID: "pad", SessionID: s.ID}, 2); err != nil {
		t.Fatalf("duplicate read receipt: %v", err)
	}
	o.ArchiveAfterDays = 14
	o, err = other.SetOrganization(ctx, "new", o)
	if err != nil || o.ReadThrough[s.ID] != 2 || o.Revision != 4 {
		t.Fatalf("concurrent edit: %+v %v", o, err)
	}
	o.Archived = []string{"unknown"}
	if _, err = other.SetOrganization(ctx, "new", o); err == nil {
		t.Fatal("invalid session accepted")
	}
}
