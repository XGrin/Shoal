package ui

import (
	"context"
	"maps"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

func rowControlBoundsByRole(t *testing.T, tt *myui.Tester, role myui.AccessRole, label string) myui.Rect {
	t.Helper()
	control, ok := tt.AccessByRole(role, label)
	if !ok || control.Offscreen {
		t.Fatalf("missing visible control role=%v %q", role, label)
	}
	return control.Bounds
}

func rowControlBounds(t *testing.T, tt *myui.Tester, label string) myui.Rect {
	t.Helper()
	return rowControlBoundsByRole(t, tt, myui.RoleButton, label)
}

func assertRowButtons(t *testing.T, tt *myui.Tester, area myui.Rect, want map[string]string) {
	t.Helper()
	got := make(map[string]string)
	for _, node := range tt.AccessAll() {
		if (node.Role != myui.RoleButton && node.Role != myui.RoleCheckBox) || node.Offscreen || !area.Contains(node.Bounds.Center()) {
			continue
		}
		if _, exists := got[node.Name]; exists {
			t.Errorf("duplicate button %q in %v", node.Name, area)
		}
		got[node.Name] = node.Description
	}
	if !maps.Equal(got, want) {
		t.Errorf("accessible buttons = %q, want %q", got, want)
	}
}

type rowLinkClient struct {
	client.Client
	changes chan protocol.LinkChange
}

func (c rowLinkClient) ChangeGitHubLink(_ context.Context, _ client.SessionKey, change protocol.LinkChange) error {
	c.changes <- change
	return nil
}

func TestLinkedItemRowClickTargets(t *testing.T) {
	const url = "https://github.com/a/b/pull/290"
	c := rowLinkClient{client.NewMockClient(client.MockOptions{}), make(chan protocol.LinkChange, 4)}
	a := NewApp(c, Options{Lang: LangZH})
	p := &workspacePanel{App: a, panelTarget: panelTarget{host: "test", parent: "linked", lang: LangZH}, state: newPanelSessionState(false)}
	a.activeSess.Set(client.Session{ID: p.parent, HostID: p.host, GitHub: []string{url}})
	p.state.githubStates.Set(map[string]string{url: "MERGED"})
	tt := newUITester(t, p.linkedItems, 360, 260)
	defer tt.Close()
	settleFrames(tt)

	open := rowControlBounds(t, tt, githubLabel(url))
	unlink := rowControlBounds(t, tt, "解除关联 "+githubLabel(url))
	assertRowButtons(t, tt, myui.Rect{Y: unlink.Y, W: 360, H: unlink.H}, map[string]string{
		githubLabel(url): "已合并", "解除关联 " + githubLabel(url): "解除关联",
	})
	status, ok := tt.Find("已合并")
	if !ok {
		t.Fatal("missing linked item status")
	}
	for name, point := range map[string]myui.Point{
		"leading icon": {X: 18, Y: open.Center().Y},
		"status":       status.Center(),
		"top padding":  {X: open.Center().X, Y: unlink.Y - 2},
		"right edge":   {X: unlink.X + unlink.W + 3, Y: unlink.Center().Y},
	} {
		t.Run(name, func(t *testing.T) {
			p.state.openLinkedItems()
			tt.ClickAt(point)
			if got := p.state.activeTabID.Peek(); got != url {
				t.Fatalf("clicked %v, active tab = %q", point, got)
			}
		})
	}
	p.state.openLinkedItems()
	if err := tt.Focus(githubLabel(url)); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, myui.KeyEnter)
	if got := p.state.activeTabID.Peek(); got != url {
		t.Fatalf("keyboard activation opened %q", got)
	}
	p.state.openLinkedItems()
	tt.ClickAt(unlink.Center())
	select {
	case got := <-c.changes:
		if got.URL != url || !got.Remove || p.state.activeTabID.Peek() != "linked" {
			t.Fatalf("unlink click requested %+v, active tab %q", got, p.state.activeTabID.Peek())
		}
	case <-time.After(time.Second):
		t.Fatal("unlink click sent no request")
	}
}

func TestGitChangeRowClickTargets(t *testing.T) {
	const file = "example.go"
	g := newPanelGitState(false)
	changes := myui.NewSignalFunc([]protocol.Change{{Path: file, Status: "M", Added: 2, Deleted: 1}}, nil)
	var selected, staged, discarded int
	p := &workspacePanel{panelTarget: panelTarget{lang: LangEN}}
	tt := newUITester(t, func() {
		p.renderChangeGroup(g, myui.NewMemoFunc(changes.Get, nil), true,
			func(protocol.Change) { selected++ }, func(protocol.Change) { staged++ }, func(protocol.Change) { discarded++ })
	}, 360, 200)
	defer tt.Close()
	settleFrames(tt)

	main := rowControlBounds(t, tt, file)
	stage := rowControlBoundsByRole(t, tt, myui.RoleCheckBox, "Stage "+file)
	tt.MoveTo(main.Center())
	discard := rowControlBounds(t, tt, "Discard changes "+file)
	assertRowButtons(t, tt, myui.Rect{Y: main.Y, W: 360, H: main.H}, map[string]string{
		file: "Modified, 2 lines added, 1 line deleted", "Stage " + file: "", "Discard changes " + file: "",
	})
	tt.ClickAt(main.Center())
	tt.ClickAt(myui.Point{X: stage.X - 3, Y: main.Center().Y})
	tt.ClickAt(myui.Point{X: discard.X + discard.W + 3, Y: main.Center().Y})
	if selected != 3 || staged != 0 || discarded != 0 {
		t.Errorf("row center and edges: selected %d, staged %d, discarded %d", selected, staged, discarded)
	}
	tt.ClickAt(stage.Center())
	tt.ClickAt(discard.Center())
	if selected != 3 || staged != 1 || discarded != 1 {
		t.Errorf("action buttons: selected %d, staged %d, discarded %d", selected, staged, discarded)
	}
	changes.Set([]protocol.Change{{Path: file, Status: "?", Added: 4}})
	settleFrames(tt)
	assertRowButtons(t, tt, myui.Rect{Y: main.Y, W: 360, H: main.H}, map[string]string{
		file: "Untracked, 4 lines added", "Stage " + file: "", "Discard changes " + file: "",
	})
}

func TestGitChangeRowChevronTogglesInlineDiff(t *testing.T) {
	const file = "example.go"
	a := NewApp(newPanelTester(client.NewMockClient(client.MockOptions{})), Options{Lang: LangEN})
	g := newPanelGitState(false)
	g.scope.Set("branch")
	p := &workspacePanel{App: a, panelTarget: panelTarget{lang: LangEN}}
	tt := newUITester(t, func() {
		a.ctx = myui.Current()
		changes := myui.NewMemoFunc(func() []protocol.Change { return []protocol.Change{{Path: file, Status: "M"}} }, nil)
		p.renderChangeGroup(g, changes, false, nil, nil, nil)
	}, 360, 200)
	defer tt.Close()
	settleFrames(tt)

	main := rowControlBounds(t, tt, file)
	// The chevron is 12 DIPs wide and follows the primary button across a 6 DIP gap.
	chevron := myui.Point{X: main.X + main.W + 12, Y: main.Center().Y}
	tt.ClickAt(chevron)
	if !g.expanded[file].Peek() {
		t.Fatal("clicking the chevron did not expand the file diff")
	}
	tt.ClickAt(chevron)
	if g.expanded[file].Peek() {
		t.Fatal("clicking the chevron did not collapse the file diff")
	}
}

func TestModelRowClickTargets(t *testing.T) {
	var chosen, starred int
	tt := newUITester(t, func() {
		myui.Column().Style(s.Width(s.Fill)).Children(func() {
			compactModelRow(client.ProviderCodex, "Example model", "Example provider", false, false,
				func() { chosen++ }, func() { starred++ })
		})
	}, 360, 200)
	defer tt.Close()
	settleFrames(tt)

	main := rowControlBounds(t, tt, "Example model")
	star := rowControlBounds(t, tt, "Favorite Example model")
	assertRowButtons(t, tt, myui.Rect{Y: main.Y, W: 360, H: main.H}, map[string]string{
		"Example model": "Example provider", "Favorite Example model": "",
	})
	tt.ClickAt(myui.Point{X: main.X - 3, Y: main.Center().Y})
	point := myui.Point{X: star.X + star.W + 3, Y: star.Center().Y}
	tt.FingerDown(point)
	tt.FingerUp(point)
	settleFrames(tt)
	if chosen != 2 || starred != 0 {
		t.Errorf("row edges: chosen %d, starred %d", chosen, starred)
	}
	tt.ClickAt(star.Center())
	if chosen != 2 || starred != 1 {
		t.Errorf("favorite button: chosen %d, starred %d", chosen, starred)
	}
}

type rowSubagentClient struct {
	client.Client
	stopped chan client.SessionKey
}

func (c rowSubagentClient) CancelTurn(_ context.Context, key client.SessionKey) error {
	c.stopped <- key
	return nil
}

func TestSubagentTrayRowClickTargets(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	parent := mock.Sessions("local-mac", "")[0]
	sess, err := mock.CreateSession(context.Background(), parent.HostID, parent.WorkspaceID, client.ProviderCodex, "gpt-5.3-codex")
	if err != nil {
		t.Fatal(err)
	}
	sess.Title = "Delegated task"
	sess.State = client.SessionRunning
	c := rowSubagentClient{mock, make(chan client.SessionKey, 1)}
	a := NewApp(c, Options{Lang: LangEN})
	child := subagentEntry{Session: sess, started: time.Now().Add(-time.Minute)}
	tt := newUITester(t, func() {
		a.subagentTrayRow(child, layoutMobile)
	}, 360, 200)
	defer tt.Close()
	settleFrames(tt)

	main := rowControlBounds(t, tt, sess.Title)
	stop := rowControlBounds(t, tt, a.strPeek().Stop)
	assertRowButtons(t, tt, myui.Rect{Y: main.Y, W: 360, H: main.H}, map[string]string{
		sess.Title: "Working\nCodex", a.strPeek().Stop: a.strPeek().Stop,
	})
	for _, point := range []myui.Point{
		{X: main.X - 3, Y: main.Center().Y},
		{X: (main.X + main.W + stop.X) / 2, Y: main.Center().Y},
		{X: stop.X + stop.W + 2, Y: stop.Center().Y},
	} {
		a.activeKey.Set(parent.Key())
		tt.ClickAt(point)
		if got := a.activeKey.Peek(); got != sess.Key() {
			t.Errorf("clicked %v, active session = %v", point, got)
		}
	}
	a.activeKey.Set(parent.Key())
	tt.ClickAt(stop.Center())
	select {
	case got := <-c.stopped:
		if got != sess.Key() || a.activeKey.Peek() != parent.Key() {
			t.Fatalf("stop clicked for %v, active session = %v", got, a.activeKey.Peek())
		}
	case <-time.After(time.Second):
		t.Fatal("stop button sent no request")
	}
}
