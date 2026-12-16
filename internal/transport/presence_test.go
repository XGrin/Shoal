package transport

import (
	"context"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/engine"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/rpcclient"
)

func TestTokenStorePresence(t *testing.T) {
	s := NewTokenStore()
	changes := 0
	unreg := s.AddPresenceHook(func() { changes++ })
	first := s.Attach("dev")
	second := s.Attach("dev")
	if !s.Online("dev") || changes != 1 {
		t.Fatalf("after two connections: online=%v changes=%d", s.Online("dev"), changes)
	}
	first()
	first()
	if !s.Online("dev") || changes != 1 {
		t.Fatalf("one connection left: online=%v changes=%d", s.Online("dev"), changes)
	}
	second()
	if s.Online("dev") || changes != 2 {
		t.Fatalf("all connections gone: online=%v changes=%d", s.Online("dev"), changes)
	}
	unreg()
	s.Attach("dev")()
	if changes != 2 {
		t.Fatalf("hook ran after unregister: changes=%d", changes)
	}
}

// Presence events reach only the local admin, and only for paired devices.
func TestCredentialsChangedReachesOnlyAdmin(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	eng, err := engine.Open(engine.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	adminTok, _ := GenerateToken()
	tokens := NewTokenStore()
	tokens.AddLocalOnlyToken("local-admin", adminTok)
	srv := NewServer(eng, tokens, ServerOptions{LoopbackOnly: true})
	u, err := srv.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		sctx, scancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Close(sctx)
		scancel()
	}()
	dial := func(tok string) *rpcclient.Client {
		t.Helper()
		c, err := rpcclient.Dial(ctx, u, tok)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		// A served request means the connection is registered and its presence hooks have run.
		if _, err := c.ListWorkspaces(ctx); err != nil {
			t.Fatal(err)
		}
		return c
	}
	// Notifications are read before later responses, so a round trip drains what was sent before it.
	changed := func(c *rpcclient.Client) int {
		t.Helper()
		if _, err := c.ListWorkspaces(ctx); err != nil {
			t.Fatal(err)
		}
		n := 0
		for {
			select {
			case ev := <-c.Events():
				if ev.Kind == protocol.EventCredentialsChanged {
					n++
				}
			default:
				return n
			}
		}
	}

	admin := dial(adminTok)
	devA, err := admin.CreateToken(ctx, "pad")
	if err != nil {
		t.Fatal(err)
	}
	devB, err := admin.CreateToken(ctx, "phone")
	if err != nil {
		t.Fatal(err)
	}
	dial(adminTok)
	if n := changed(admin); n != 0 {
		t.Fatalf("admin connection produced %d presence events", n)
	}
	pad := dial(devA.Token)
	if n := changed(admin); n != 1 {
		t.Fatalf("device connect: admin got %d presence events; want 1", n)
	}
	dial(devB.Token)
	if n := changed(admin); n != 1 {
		t.Fatalf("second device connect: admin got %d presence events; want 1", n)
	}
	if n := changed(pad); n != 0 {
		t.Fatalf("paired device received %d presence events", n)
	}
	if !tokens.Online(devA.Credential.ID) || tokens.Online("local-admin") {
		t.Fatal("online state should cover devices only")
	}
}
