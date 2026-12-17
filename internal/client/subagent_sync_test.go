package client_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

func TestSubagentStateAcrossClients(t *testing.T) {
	for _, connectEarly := range []bool{false, true} {
		t.Run(fmt.Sprintf("desktop_connected_before_delegation_%t", connectEarly), func(t *testing.T) {
			started := make(chan *fakeSession, 16)
			ad := &fakeAdapter{provider: protocol.ProviderCodex, onPrompt: func(_ context.Context, s *fakeSession, _ string) { started <- s }}
			_, _, url, token := startTestEngineServer(t, ad)
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			connect := func(id string) *client.EngineClient {
				c := client.NewEngineClient(client.EngineClientOptions{DeltaCoalesce: -1})
				t.Cleanup(func() { _ = c.Close() })
				c.AddHost(client.HostConfig{ID: id, Kind: client.HostLocal, URL: url, Token: token})
				if err := c.ConnectHost(ctx, id); err != nil {
					t.Fatal(err)
				}
				return c
			}
			mobile := connect("mobile")
			ws, err := mobile.AddWorkspace(ctx, "mobile", "repo", t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			parent, err := mobile.CreateSession(ctx, "mobile", ws.ID, client.ProviderCodex, "")
			if err != nil {
				t.Fatal(err)
			}
			var desktop *client.EngineClient
			if connectEarly {
				desktop = connect("desktop")
			}

			// More children than the background subscription budget: directory state must
			// remain correct even for children the desktop never opens or subscribes to.
			children := make([]client.Session, 10)
			runtimes := make([]*fakeSession, len(children))
			for i := range children {
				children[i], err = mobile.Delegate(ctx, parent.Key(), client.DelegationOptions{Task: fmt.Sprintf("child %d", i)})
				if err != nil {
					t.Fatal(err)
				}
				select {
				case runtimes[i] = <-started:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			if !connectEarly {
				desktop = connect("desktop")
			}
			sessionState := func(v *client.EngineClient, hostID, id string) (client.SessionState, bool) {
				for _, s := range v.Sessions(hostID, "") {
					if s.ID == id {
						return s.State, true
					}
				}
				return "", false
			}
			stateIs := func(child client.Session, want client.SessionState) bool {
				st, ok := sessionState(desktop, "desktop", child.ID)
				return ok && st == want
			}
			waitFor(t, 3*time.Second, "all delegated children running on desktop", func() bool {
				for _, child := range children {
					if !stateIs(child, client.SessionRunning) {
						return false
					}
				}
				return true
			})
			for i, s := range runtimes {
				s.events <- harness.Event{Kind: harness.EventMessageCompleted, ItemID: fmt.Sprintf("reply-%d", i), Text: "done"}
				s.events <- harness.Event{Kind: harness.EventTurnCompleted}
			}
			waitFor(t, 3*time.Second, "all completed children idle on desktop", func() bool {
				for _, child := range children {
					if !stateIs(child, client.SessionIdle) {
						return false
					}
				}
				return true
			})

			// A new turn on a finished child is real live activity; it must still take
			// precedence over the first turn's completed delegation notice.
			child := children[len(children)-1]
			// SendMessage checks the sender's own session state. Each client learns turn.finished
			// through its own subscription, so the mobile's copy can land after the desktop's.
			waitFor(t, 3*time.Second, "finished child idle on mobile", func() bool {
				st, ok := sessionState(mobile, "mobile", child.ID)
				return ok && st == client.SessionIdle
			})
			if err := mobile.SendMessage(ctx, child.Key(), "follow-up", client.SendOptions{}); err != nil {
				t.Fatal(err)
			}
			var runtime *fakeSession
			select {
			case runtime = <-started:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			waitFor(t, 3*time.Second, "follow-up running on desktop", func() bool { return stateIs(child, client.SessionRunning) })
			runtime.events <- harness.Event{Kind: harness.EventTurnFailed, Error: "follow-up failed"}
			waitFor(t, 3*time.Second, "failed follow-up on desktop", func() bool {
				for _, s := range desktop.Sessions("desktop", "") {
					if s.ID == child.ID {
						return s.State == client.SessionError && strings.Contains(s.ErrorMessage, "follow-up failed")
					}
				}
				return false
			})
		})
	}
}
