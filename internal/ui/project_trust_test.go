package ui

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
)

// Sending into a Pi project that still needs a trust decision asks first, above
// the composer as an approval does; the message waits in the draft, and the
// answer sends it. A decided project sends straight away, and the project menu
// shows and changes the decision.
func TestProjectTrustAskedBeforeSending(t *testing.T) {
	var askWorkspaceID, askName string
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true, ProjectTrustCheck: func(_ string, p protocol.ProjectTrustCheckParams) protocol.ProjectTrustStatus {
		if p.Provider == protocol.ProviderPi && p.WorkspaceID == askWorkspaceID {
			return protocol.ProjectTrustStatus{Required: true, Workspace: protocol.Workspace{ID: askWorkspaceID, Name: askName}, Resources: []string{".pi/skills", ".pi/mcp.json"}}
		}
		return protocol.ProjectTrustStatus{}
	}})
	a := NewApp(mock, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1180, 760)
	defer tt.Close()
	settleFrames(tt)
	hostID := a.activeHost.Peek()
	projects := a.workspacesByH.Peek()[hostID]
	if len(projects) < 2 {
		t.Fatalf("need two projects, got %d", len(projects))
	}
	trustOf := func(id string) protocol.ProjectTrust {
		for _, w := range a.workspacesByH.Peek()[hostID] {
			if w.ID == id {
				return w.PiTrust
			}
		}
		return protocol.ProjectTrustUndecided
	}
	newDraftIn := func(ws client.Workspace) {
		t.Helper()
		a.createSession("", "", false)
		settleFrames(tt)
		a.draftWorkspaceID.Set(ws.ID)
		a.provider.Set("pi")
		settleFrames(tt)
		if err := tt.Focus("Message composer"); err != nil {
			t.Fatal(err)
		}
	}
	typeIn := func(text string) {
		t.Helper()
		tt.Type(text)
		tt.Key(0, myui.KeyEnter)
		tt.Frame()
	}

	// An undecided project's menu says nothing about trust.
	first := projects[0]
	a.visitSettings(settingsSecWorkspaces)
	settleFrames(tt)
	tt.Click(first.Name + "的更多选项")
	settleFrames(tt)
	if tt.HasExactText("信任此项目") || tt.HasExactText("取消信任此项目") {
		t.Fatalf("undecided project offered a trust item: %v", tt.Texts())
	}
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)
	a.leaveSettings()
	settleFrames(tt)

	// The question comes before any conversation starts, and the draft waits.
	askWorkspaceID, askName = first.ID, first.Name
	newDraftIn(first)
	typeIn("信任后发送")
	waitForUI(t, tt, 2*time.Second, "first trust prompt", func() bool { return tt.HasText("信任此项目？") })
	settleFrames(tt)
	for _, want := range []string{"信任此项目？", "检测到 2 项 Pi 项目配置：.pi/skills · .pi/mcp.json", first.Name + " @ ", "信任并发送", "不信任，直接发送"} {
		if !tt.HasText(want) {
			t.Fatalf("trust question missing %q: %v", want, tt.Texts())
		}
	}
	if a.activeKey.Peek().SessionID != "" || a.draft.Peek() != "信任后发送" {
		t.Fatalf("conversation started before the answer: key=%+v draft=%q", a.activeKey.Peek(), a.draft.Peek())
	}
	if err := tt.Click("信任并发送"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 2*time.Second, "trusted send", func() bool {
		return trustOf(first.ID) == protocol.ProjectTrustTrusted && a.activeKey.Peek().SessionID != "" && a.draft.Peek() == ""
	})
	if !tt.HasText("信任后发送") {
		t.Fatalf("message not sent after trusting: %v", tt.Texts())
	}

	// A decided project sends without asking.
	newDraftIn(first)
	typeIn("第二次直接发送")
	waitForUI(t, tt, 2*time.Second, "direct send", func() bool { return a.activeKey.Peek().SessionID != "" && a.draft.Peek() == "" })
	if tt.HasText("信任并发送") || !tt.HasText("第二次直接发送") {
		t.Fatalf("decided project asked again or did not send: %v", tt.Texts())
	}

	// Declining sends too, by the question's second key, and keeps the decision Shoal's own.
	second := projects[1]
	askWorkspaceID, askName = second.ID, second.Name
	newDraftIn(second)
	typeIn("不信任也发送")
	waitForUI(t, tt, 2*time.Second, "second trust prompt", func() bool { return tt.HasText("信任此项目？") })
	settleFrames(tt)
	if !tt.HasText("信任此项目？") || !tt.HasText(second.Name+" @ ") {
		t.Fatalf("second project not asked: %v", tt.Texts())
	}
	// Escape puts the question away and keeps the draft; sending again brings it back.
	tt.Key(0, myui.KeyEscape)
	tt.Frame()
	settleFrames(tt)
	if tt.HasText("信任此项目？") || a.draft.Peek() != "不信任也发送" {
		t.Fatalf("escape did not put the question away: draft=%q texts=%v", a.draft.Peek(), tt.Texts())
	}
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, myui.KeyEnter)
	tt.Frame()
	waitForUI(t, tt, 2*time.Second, "reopened trust prompt", func() bool { return tt.HasText("信任此项目？") })
	settleFrames(tt)
	if !tt.HasText("信任此项目？") {
		t.Fatalf("sending again did not bring the question back: %v", tt.Texts())
	}
	tt.Key(0, myui.Key2)
	tt.Frame()
	waitForUI(t, tt, 2*time.Second, "declined send", func() bool {
		return trustOf(second.ID) == protocol.ProjectTrustDeclined && a.activeKey.Peek().SessionID != "" && a.draft.Peek() == ""
	})

	// The project menu offers the other decision to a decided project, and
	// nothing to an undecided one.
	a.visitSettings(settingsSecWorkspaces)
	settleFrames(tt)
	openMenu := func(ws client.Workspace) {
		t.Helper()
		tt.Click(ws.Name + "的更多选项")
		settleFrames(tt)
	}
	openMenu(first)
	if !tt.HasExactText("取消信任此项目") || tt.HasExactText("信任此项目") {
		t.Fatalf("trusted project menu: %v", tt.Texts())
	}
	tt.Click("取消信任此项目")
	waitForUI(t, tt, 2*time.Second, "menu untrust", func() bool { return trustOf(first.ID) == protocol.ProjectTrustDeclined })
	settleFrames(tt)
	openMenu(first)
	if !tt.HasExactText("信任此项目") || tt.HasExactText("取消信任此项目") {
		t.Fatalf("declined project menu: %v", tt.Texts())
	}
	tt.Click("信任此项目")
	waitForUI(t, tt, 2*time.Second, "menu trust", func() bool { return trustOf(first.ID) == protocol.ProjectTrustTrusted })
	settleFrames(tt)
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
}

// trustCheckFailingClient answers every trust check with an error.
type trustCheckFailingClient struct{ *client.MockClient }

func (trustCheckFailingClient) ProjectTrustCheck(context.Context, string, protocol.ProjectTrustCheckParams) (protocol.ProjectTrustStatus, error) {
	return protocol.ProjectTrustStatus{}, errors.New("engine offline")
}

// A trust check that fails keeps the message in the composer and shows the
// error: sent without a decision, Pi would start on its own trust records.
func TestProjectTrustCheckFailureKeepsDraft(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	a := NewApp(trustCheckFailingClient{mock}, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1180, 760)
	defer tt.Close()
	settleFrames(tt)
	first := a.workspacesByH.Peek()[a.activeHost.Peek()][0]
	a.createSession("", "", false)
	settleFrames(tt)
	a.draftWorkspaceID.Set(first.ID)
	a.provider.Set("pi")
	settleFrames(tt)
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Type("不能悄悄发送")
	tt.Key(0, myui.KeyEnter)
	tt.Frame()
	waitForUI(t, tt, 2*time.Second, "trust check error", func() bool { return tt.HasText("检查项目信任失败") })
	settleFrames(tt)
	if a.draft.Peek() != "不能悄悄发送" || a.activeKey.Peek().SessionID != "" || !tt.HasText("检查项目信任失败") {
		t.Fatalf("failed check did not keep the draft: draft=%q key=%+v texts=%v", a.draft.Peek(), a.activeKey.Peek(), tt.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatal(u)
	}
}
