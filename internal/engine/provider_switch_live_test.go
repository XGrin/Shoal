package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/harness/codex"
	"github.com/XGrin/Shoal/internal/harness/pi"
	"github.com/XGrin/Shoal/internal/protocol"
)

func TestRealProviderSwitch(t *testing.T) {
	piModel := os.Getenv("SHOAL_TEST_PI_MODEL")
	if os.Getenv("SHOAL_SMOKE_PROVIDER_SWITCH") != "1" || piModel == "" {
		t.Skip("requires configured Pi and Codex CLIs and SHOAL_TEST_PI_MODEL")
	}
	dataDir := t.TempDir()
	open := func() (*Engine, error) {
		return Open(Config{DataDir: dataDir, Adapters: []harness.Adapter{
			pi.NewAdapter(pi.Config{}), codex.NewAdapter(codex.Config{}),
		}})
	}
	eng, err := open()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if eng != nil {
			_ = eng.Close()
		}
	}()

	sess, err := eng.CreateSession(protocol.SessionCreateParams{Provider: protocol.ProviderPi, Model: piModel})
	if err != nil {
		t.Fatal(err)
	}
	run := func(provider protocol.Provider, model, text, token string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		turn, err := eng.StartTurn(ctx, "real-provider-switch", protocol.TurnStartParams{
			SessionID: sess.ID, Provider: provider, Model: model, Input: protocol.TurnInput{Text: text},
		})
		if err != nil {
			t.Fatal(err)
		}
		sub, err := eng.Subscribe(sess.ID, turn.LastSeq)
		if err != nil {
			t.Fatal(err)
		}
		defer sub.Close()
		var reply string
		for {
			select {
			case <-ctx.Done():
				t.Fatalf("%s did not complete the requested turn", provider)
			case ev, open := <-sub.Events:
				if !open {
					t.Fatal("subscription ended")
				}
				switch ev.Kind {
				case protocol.EventMessageCompleted:
					var item protocol.Item
					var message protocol.MessagePayload
					if json.Unmarshal(ev.Payload, &item) == nil && json.Unmarshal(item.Payload, &message) == nil {
						reply = message.Text
					}
				case protocol.EventTurnFinished:
					if !strings.Contains(strings.ToUpper(reply), strings.ToUpper(token)) {
						t.Fatalf("%s did not recover expected conversation context, reply: %q", provider, reply)
					}
					return
				case protocol.EventApprovalRequested:
					t.Fatalf("%s unexpectedly asked to use a tool", provider)
				case protocol.EventTurnFailed, protocol.EventTurnCancelled:
					t.Fatalf("%s stopped before finishing the turn: %s", provider, ev.Kind)
				}
			}
		}
	}

	run(protocol.ProviderPi, piModel, "Remember the marker ORCHARD-72. Reply with only ORCHARD-72. Do not use tools.", "ORCHARD-72")
	originalPiThread, _, err := eng.Store().ProviderThread(sess.ID, protocol.ProviderPi)
	if err != nil || originalPiThread == "" {
		t.Fatalf("first Pi turn did not persist its native thread: %v", err)
	}
	run(protocol.ProviderCodex, "", "Repeat the marker from the first message and then add CEDAR-61. Do not use tools.", "ORCHARD-72")
	if err := eng.Close(); err != nil {
		t.Fatal(err)
	}
	eng, err = open()
	if err != nil {
		t.Fatal(err)
	}
	run(protocol.ProviderPi, piModel, "Repeat the second marker mentioned in the previous Agent's reply. Do not use tools.", "CEDAR-61")
	if id, _, err := eng.Store().ProviderThread(sess.ID, protocol.ProviderPi); err != nil || id != originalPiThread {
		t.Fatal("returning to Pi after restart did not retain its original thread")
	}
}

func TestRealPiFullAccessTransition(t *testing.T) {
	model := os.Getenv("SHOAL_TEST_PI_MODEL")
	if os.Getenv("SHOAL_SMOKE_PI_ACCESS") != "1" || model == "" {
		t.Skip("requires a configured Pi and SHOAL_TEST_PI_MODEL")
	}
	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{pi.NewAdapter(pi.Config{})}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	sess, err := eng.CreateSession(protocol.SessionCreateParams{Provider: protocol.ProviderPi, Model: model})
	if err != nil {
		t.Fatal(err)
	}

	run := func(mode protocol.PermissionMode, filename string, expectApproval bool) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		turn, err := eng.StartTurn(ctx, "real-pi-access", protocol.TurnStartParams{
			SessionID: sess.ID, PermissionMode: mode, Input: protocol.TurnInput{
				Text: "Use the write tool exactly once to create " + filename + " with content 'shoal-test' in the current folder, then report whether it succeeded.",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		sub, err := eng.Subscribe(sess.ID, turn.LastSeq)
		if err != nil {
			t.Fatal(err)
		}
		defer sub.Close()
		approved := false
		for {
			select {
			case <-ctx.Done():
				t.Fatalf("Pi did not finish in mode %s", mode)
			case ev, open := <-sub.Events:
				if !open {
					t.Fatal("subscription ended unexpectedly")
				}
				switch ev.Kind {
				case protocol.EventApprovalRequested:
					if !expectApproval {
						t.Fatal("full access unexpectedly requested approval")
					}
					var ap protocol.Approval
					if err := json.Unmarshal(ev.Payload, &ap); err != nil {
						t.Fatal(err)
					}
					if _, err := eng.RespondApproval(ctx, "real-pi-access", protocol.ApprovalRespondParams{
						SessionID: sess.ID, ApprovalID: ap.ID, Approve: true,
					}); err != nil {
						t.Fatal(err)
					}
					approved = true
				case protocol.EventTurnFinished:
					if approved != expectApproval {
						t.Fatalf("mode %s: approval=%t, want %t", mode, approved, expectApproval)
					}
					data, err := os.ReadFile(filepath.Join(sess.CWD, filename))
					if err != nil || strings.TrimSpace(string(data)) != "shoal-test" {
						t.Fatalf("Pi did not write the expected file in mode %s: %v", mode, err)
					}
					return
				case protocol.EventTurnFailed, protocol.EventTurnCancelled:
					t.Fatalf("Pi stopped in mode %s: %s", mode, ev.Kind)
				}
			}
		}
	}
	run(protocol.PermFullAccess, "full.txt", false)
	run(protocol.PermAsk, "supervised.txt", true)
}

func TestRealPiSubagentAutoWake(t *testing.T) {
	model := os.Getenv("SHOAL_TEST_PI_MODEL")
	if os.Getenv("SHOAL_SMOKE_SUBAGENT_WAKE") != "1" || model == "" {
		t.Skip("requires a configured Pi and SHOAL_TEST_PI_MODEL")
	}
	parentAdapter := pi.NewAdapter(pi.Config{})
	childAdapter := &scriptAdapter{provider: protocol.ProviderCodex, opened: make(chan *scriptSession, 1)}
	e, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{parentAdapter, childAdapter}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	parent, err := e.CreateSession(protocol.SessionCreateParams{Provider: protocol.ProviderPi, Model: model})
	if err != nil {
		t.Fatal(err)
	}
	sub, err := e.Subscribe(parent.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 70*time.Second)
	defer cancel()
	start, err := e.StartTurn(ctx, "real-subagent-wake", protocol.TurnStartParams{
		SessionID: parent.ID, ReasoningEffort: "low", Input: protocol.TurnInput{Text: "Call shoal_subagents_start once with provider codex and task 'Return the test marker'. End your turn right after starting it. When Shoal automatically delivers the result on a new turn, reply with the marker the child supplied. Do not call any other tool."},
	})
	if err != nil {
		t.Fatal(err)
	}
	var child *scriptSession
	var reply string
	for {
		select {
		case <-ctx.Done():
			t.Fatal("timed out waiting for Pi to delegate and resume")
		case s := <-childAdapter.opened:
			child = s
		case ev, ok := <-sub.Events:
			if !ok {
				t.Fatal("parent event stream closed")
			}
			switch ev.Kind {
			case protocol.EventTurnFinished:
				if ev.TurnID == start.Turn.ID {
					if child == nil {
						select {
						case child = <-childAdapter.opened:
						case <-ctx.Done():
							t.Fatal("Pi ended without starting the child")
						}
					}
					child.events <- harness.Event{Kind: harness.EventMessageCompleted, ItemID: "real-marker", Text: "LANTERN-58"}
					child.events <- harness.Event{Kind: harness.EventTurnCompleted}
				} else {
					if !strings.Contains(reply, "LANTERN-58") {
						t.Fatalf("Pi resumed without reporting the child result: %q", reply)
					}
					return
				}
			case protocol.EventMessageCompleted:
				if ev.TurnID != start.Turn.ID {
					var item protocol.Item
					var message protocol.MessagePayload
					if json.Unmarshal(ev.Payload, &item) == nil && json.Unmarshal(item.Payload, &message) == nil {
						reply = message.Text
					}
				}
			case protocol.EventTurnFailed, protocol.EventTurnCancelled, protocol.EventApprovalRequested:
				t.Fatalf("Pi could not complete the subagent smoke test: %s", ev.Kind)
			}
		}
	}
}

func TestRealPiChildStop(t *testing.T) {
	model := os.Getenv("SHOAL_TEST_PI_CHILD_MODEL")
	if model == "" {
		t.Skip("requires configured Pi and SHOAL_TEST_PI_CHILD_MODEL")
	}
	e, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{pi.NewAdapter(pi.Config{})}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ws, err := e.AddWorkspace(protocol.WorkspaceAddParams{Name: "project", RootPath: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	parent, err := e.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi, PermissionMode: protocol.PermAsk})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	catalog, err := e.delegationTools(parent.ID).Call(ctx, "shoal_models_list", json.RawMessage(`{"provider":"pi"}`))
	if err != nil {
		t.Fatal(err)
	}
	var result struct{ Models []struct{ ID, Label string } }
	if err = json.Unmarshal([]byte(catalog), &result); err != nil {
		t.Fatal(err)
	}
	var fullID string
	for _, m := range result.Models {
		if m.Label == model {
			if fullID != "" {
				t.Fatal("duplicate model label")
			}
			fullID = m.ID
		}
	}
	if fullID == "" {
		t.Fatal("missing model in catalog")
	}
	child, err := e.Delegate(ctx, "test", protocol.DelegateParams{ParentSessionID: parent.ID, Provider: protocol.ProviderPi, Model: fullID, Task: "Use the write tool to create Test.txt containing test in the current directory. Wait for approval."})
	if err != nil {
		t.Fatal(err)
	}
	if child.PermissionMode != protocol.PermAsk || child.CWD != parent.CWD {
		t.Fatal("expected supervised project checkout")
	}
	if err = e.waitForDelegation(ctx, child); err != nil {
		t.Fatal(err)
	}
	snap, err := e.GetSessionSnapshot(protocol.SessionGetParams{SessionID: child.ID})
	if err != nil || len(snap.PendingApprovals) != 1 {
		t.Fatalf("expected approval, state=%s err=%v", snap.Session.ActiveTurnState, err)
	}
	stopping := time.Now()
	if _, err = e.CancelTurn(ctx, child.ID, snap.Session.ActiveTurnID); err != nil {
		t.Fatal(err)
	}
	if err = e.waitForDelegation(ctx, snap.Session); err != nil {
		t.Fatal(err)
	}
	snap, err = e.GetSessionSnapshot(protocol.SessionGetParams{SessionID: child.ID})
	if err != nil || snap.Session.ActiveTurnID != "" || len(snap.PendingApprovals) != 0 {
		t.Fatalf("cancel failed, state=%s err=%v", snap.Session.ActiveTurnState, err)
	}
	elapsed := time.Since(stopping)
	t.Logf("approval cancellation took %s", elapsed)
	if elapsed >= e.cancelGrace {
		t.Fatal("Pi did not stop before the cancellation watchdog")
	}
	if _, err = os.Stat(filepath.Join(child.CWD, "Test.txt")); !os.IsNotExist(err) {
		t.Fatalf("unexpected file after stop: %v", err)
	}
}

func TestLivePiSessionTitle(t *testing.T) {
	model := os.Getenv("SHOAL_TEST_PI_MODEL")
	if os.Getenv("SHOAL_SMOKE_PI_TITLE") != "1" || model == "" {
		t.Skip("requires configured Pi and SHOAL_TEST_PI_MODEL")
	}
	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{pi.NewAdapter(pi.Config{})}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	sess, err := eng.CreateSession(protocol.SessionCreateParams{Provider: protocol.ProviderPi, Model: model, PermissionMode: protocol.PermReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	const prompt = "请用一句话解释为什么海水是咸的。请直接用中文回答。"
	turn, err := eng.StartTurn(ctx, "title-smoke", protocol.TurnStartParams{SessionID: sess.ID, Input: protocol.TurnInput{Text: prompt}})
	if err != nil {
		t.Fatal(err)
	}
	sub, err := eng.Subscribe(sess.ID, turn.LastSeq)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	for {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case ev, ok := <-sub.Events:
			if !ok {
				t.Fatal("subscription ended")
			}
			switch ev.Kind {
			case protocol.EventTurnFailed, protocol.EventTurnCancelled, protocol.EventApprovalRequested:
				t.Fatalf("unexpected event: %s", ev.Kind)
			case protocol.EventTurnFinished:
				state, err := eng.Store().GetSession(sess.ID)
				if err != nil {
					t.Fatal(err)
				}
				if state.Title == prompt || state.Title == sess.Title || state.Title == "" {
					t.Fatal("no generated title")
				}
				t.Logf("generated title %q", state.Title)
				return
			}
		}
	}
}

func TestLivePiSubagentAndSideChatTitle(t *testing.T) {
	model := os.Getenv("SHOAL_TEST_PI_MODEL")
	if os.Getenv("SHOAL_SMOKE_PI_TITLE") != "1" || model == "" {
		t.Skip("requires configured Pi and SHOAL_TEST_PI_MODEL")
	}
	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{pi.NewAdapter(pi.Config{})}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	parent, err := eng.CreateSession(protocol.SessionCreateParams{Provider: protocol.ProviderPi, Model: model, PermissionMode: protocol.PermReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	// Seed parent with 1 turn so handoffPrompt injects parent history just like real usage.
	pturn, err := eng.StartTurn(ctx, "live-smoke", protocol.TurnStartParams{
		SessionID: parent.ID,
		Input:     protocol.TurnInput{Text: "请记住我正在排查 Shoal 项目的子代理与侧边对话标题问题，只需回复收到。"},
	})
	if err != nil {
		t.Fatal(err)
	}
	psub, err := eng.Subscribe(parent.ID, pturn.LastSeq)
	if err != nil {
		t.Fatal(err)
	}
	for ev := range psub.Events {
		if ev.Kind == protocol.EventTurnFinished || ev.Kind == protocol.EventTurnFailed {
			break
		}
	}
	psub.Close()

	// 1. Subagent via Delegate
	const task = "请列出当前目录里有哪些文件，用两行中文总结，不要修改任何文件。"
	child, err := eng.Delegate(ctx, "live-smoke", protocol.DelegateParams{
		ParentSessionID: parent.ID,
		Provider:        protocol.ProviderPi,
		Model:           model,
		PermissionMode:  protocol.PermReadOnly,
		Task:            task,
	})
	if err != nil {
		t.Fatalf("Delegate: %v", err)
	}
	provisionalChild := child.Title
	csub, err := eng.Subscribe(child.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for ev := range csub.Events {
		if ev.Kind == protocol.EventTurnFinished || ev.Kind == protocol.EventTurnFailed || ev.Kind == protocol.EventTurnCancelled {
			break
		}
	}
	csub.Close()
	childAfter, _ := eng.Store().GetSession(child.ID)
	t.Logf("subagent provisional=%q after=%q", provisionalChild, childAfter.Title)

	// 2. Side chat
	side, err := eng.CreateSession(protocol.SessionCreateParams{
		SideParentSessionID: parent.ID,
		Provider:            protocol.ProviderPi,
		Model:               model,
		PermissionMode:      protocol.PermReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	const sidePrompt = "请用两句话解释 Go 的 defer 执行顺序。"
	sturn, err := eng.StartTurn(ctx, "live-smoke", protocol.TurnStartParams{
		SessionID: side.ID,
		Input:     protocol.TurnInput{Text: sidePrompt},
	})
	if err != nil {
		t.Fatal(err)
	}
	sideProvisionalSess, _ := eng.Store().GetSession(side.ID)
	ssub, err := eng.Subscribe(side.ID, sturn.LastSeq)
	if err != nil {
		t.Fatal(err)
	}
	for ev := range ssub.Events {
		if ev.Kind == protocol.EventTurnFinished || ev.Kind == protocol.EventTurnFailed || ev.Kind == protocol.EventTurnCancelled {
			break
		}
	}
	ssub.Close()
	sideAfter, _ := eng.Store().GetSession(side.ID)
	t.Logf("side chat provisional=%q after=%q", sideProvisionalSess.Title, sideAfter.Title)

	if childAfter.Title == provisionalChild || childAfter.Title == "" || childAfter.Title == "New session" {
		t.Errorf("subagent did NOT auto-name: stayed %q", childAfter.Title)
	}
	if sideAfter.Title == sideProvisionalSess.Title || sideAfter.Title == "" || sideAfter.Title == "New session" {
		t.Errorf("side chat did NOT auto-name: stayed %q", sideAfter.Title)
	}
}
