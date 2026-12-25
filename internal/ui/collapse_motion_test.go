package ui

import (
	"context"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

func TestGitHubSectionAndGitErrorDetailsCollapseTransitions(t *testing.T) {
	showDetails := myui.NewSignal(false)
	tt := newUITester(t, func() {
		myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Gap(12)).Children(func() {
			githubSection("Checks 2/2", false, func() {
				myui.Text("ci/test passed")
			})
			renderGitErrorCard(
				gitFriendlyError{
					title:  "Push rejected",
					detail: "Remote contains newer commits.",
					raw:    "error: failed to push some refs to origin",
				},
				LangEN,
				func() bool { return false },
				showDetails,
				gitErrorCardActions{},
			)
		})
	}, 700, 500)
	defer tt.Close()
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected idle state before toggling disclosures")
	}

	// 1. githubSection expand + collapse
	if err := tt.Click("Checks 2/2"); err != nil {
		t.Fatalf("expand githubSection: %v", err)
	}
	tt.Frame()
	if !tt.HasText("ci/test passed") {
		t.Fatalf("expected githubSection body visible; texts=%v", tt.Texts())
	}
	if !tt.Animating() {
		t.Fatal("expected githubSection to animate on expand")
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected githubSection expand to settle")
	}

	if err := tt.Click("Checks 2/2"); err != nil {
		t.Fatalf("collapse githubSection: %v", err)
	}
	tt.Frame()
	if tt.HasText("ci/test passed") {
		t.Fatal("expected collapsed githubSection body hidden")
	}
	if !tt.Animating() {
		t.Fatal("expected githubSection to animate on collapse")
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected githubSection collapse to settle")
	}

	// 2. renderGitErrorCard raw details expand + collapse
	if err := tt.Click("Show details"); err != nil {
		t.Fatalf("expand git error details: %v", err)
	}
	tt.Frame()
	if !tt.HasText("error: failed to push some refs to origin") {
		t.Fatalf("expected raw git error visible; texts=%v", tt.Texts())
	}
	if !tt.Animating() {
		t.Fatal("expected git error details to animate on expand")
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected git error details expand to settle")
	}

	if err := tt.Click("Hide details"); err != nil {
		t.Fatalf("collapse git error details: %v", err)
	}
	tt.Frame()
	if tt.HasText("error: failed to push some refs to origin") {
		t.Fatal("expected collapsed git error details hidden")
	}
	if !tt.Animating() {
		t.Fatal("expected git error details to animate on collapse")
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected git error details collapse to settle")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}

func TestCompactCommitDialogFileSelectionDoesNotReplayCollapse(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	app := NewApp(mc, Options{Lang: LangEN})
	parent := app.activeSess.Peek()
	st := newPanelSessionState(false)
	g := st.git
	g.status.Set(&protocol.RepositoryResult{
		Branch: "feat/motion",
		Changes: []protocol.Change{
			{Path: "internal/ui/controls.go", Status: "M", Added: 12, Deleted: 3},
			{Path: "internal/ui/composer.go", Status: "M", Added: 5, Deleted: 1},
		},
	})
	g.dialogSelectedPaths.Set([]string{"internal/ui/controls.go", "internal/ui/composer.go"})
	g.dialogFilesExpanded.Set(false)
	g.commitDialogOpen.Set(true)

	p := &workspacePanel{
		App:         app,
		panelTarget: panelTarget{host: parent.HostID, workspace: parent.WorkspaceID, lang: LangEN},
		state:       st,
		panelSize:   myui.NewSignal(myui.Size{Width: 390, Height: 700}),
	}

	tt := newUITester(t, func() {
		app.ctx = myui.Current()
		p.ctx = app.ctx
		myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			p.renderCommitPRDialog(g, context.Background(), func() {}, func() {})
		})
	}, 390, 700)
	defer tt.Close()
	tt.Advance(500 * time.Millisecond)
	settleFrames(tt)

	// Expand compact file list and wait for collapseRevealMotion to settle.
	if err := tt.Click("2/2 files selected"); err != nil {
		t.Fatalf("expand compact commit files: %v", err)
	}
	tt.Frame()
	if !tt.HasText("internal/ui/controls.go") {
		t.Fatalf("expected compact commit file list visible; texts=%v", tt.Texts())
	}
	if !tt.Animating() {
		t.Fatal("expected compact commit file list to animate on expand")
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected compact commit file list expand to settle")
	}

	// Regression: toggling file checkboxes must NOT replay collapseRevealMotion.
	if err := tt.Click("Select internal/ui/controls.go"); err != nil {
		t.Fatalf("toggle file checkbox: %v", err)
	}
	tt.Frame()
	if !tt.HasText("1/2 files selected") {
		t.Fatalf("expected selection count updated to 1/2; texts=%v", tt.Texts())
	}
	if tt.Animating() {
		t.Fatal("expected toggling commit file checkbox not to replay collapse animation")
	}

	// Regression: refreshing g.status with changes still present must NOT replay collapseRevealMotion.
	g.status.Set(&protocol.RepositoryResult{
		Branch: "feat/motion",
		Changes: []protocol.Change{
			{Path: "internal/ui/controls.go", Status: "M", Added: 14, Deleted: 3},
			{Path: "internal/ui/composer.go", Status: "M", Added: 5, Deleted: 1},
		},
	})
	tt.Frame()
	if tt.Animating() {
		t.Fatal("expected refreshing status in commit dialog not to replay collapse animation")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}

func TestGitHubRefreshPreservesSectionAndDoesNotReplayCollapse(t *testing.T) {
	mc := newPanelTester(client.NewMockClient(client.MockOptions{}))
	app := NewApp(mc, Options{Lang: LangEN})
	parent := app.activeSess.Peek()
	st := newPanelSessionState(false)
	const issueURL = "https://github.com/XGrin/Shoal/issues/134"
	st.githubStates.Set(map[string]string{issueURL: "OPEN"})
	gh := &githubDetail{
		item:    myui.NewSignal[*protocol.GitHubItem](nil),
		page:    myui.NewSignal(0),
		busy:    myui.NewSignal(false),
		note:    myui.NewSignal(""),
		patch:   myui.NewSignal[*string](nil),
		viewErr: myui.NewSignal(""),
		diffErr: myui.NewSignal(""),
		files:   newPanelHistoryState(),
		fetched: time.Now(),
	}
	gh.item.Set(&protocol.GitHubItem{
		Title:  "Motion polish",
		State:  "OPEN",
		Body:   "Initial description body",
		Author: protocol.GitHubActor{Login: "alice"},
	})
	tab := &panelTab{id: issueURL, kind: tabGitHub, title: myui.NewSignal("#134"), github: gh}
	st.tabs.Set([]*panelTab{tab})

	p := &workspacePanel{
		App:         app,
		panelTarget: panelTarget{host: parent.HostID, workspace: parent.WorkspaceID, lang: LangEN},
		state:       st,
		panelSize:   myui.NewSignal(myui.Size{Width: 600, Height: 700}),
	}

	tt := newUITester(t, func() {
		app.ctx = myui.Current()
		p.ctx = app.ctx
		myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			p.githubView(tab)
		})
	}, 600, 700)
	defer tt.Close()
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if !tt.HasText("Initial description body") {
		t.Fatalf("expected initial GitHub description visible; texts=%v", tt.Texts())
	}

	// Collapse Description section and let it settle.
	if err := tt.Click("Description"); err != nil {
		t.Fatalf("collapse Description: %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if tt.HasText("Initial description body") {
		t.Fatal("expected collapsed Description body hidden")
	}

	// Refresh item: Description must stay collapsed and no collapseRevealMotion may replay.
	gh.item.Set(&protocol.GitHubItem{
		Title:  "Motion polish updated",
		State:  "OPEN",
		Body:   "Updated description body",
		Author: protocol.GitHubActor{Login: "alice"},
	})
	tt.Frame()
	if tt.HasText("Updated description body") {
		t.Fatal("expected Description section to stay collapsed across item refresh")
	}
	if tt.Animating() {
		t.Fatal("expected refreshing GitHub item not to replay section collapse animation")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}

func TestHistoryChangeListAndSubagentFinishedCollapseTransitions(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	app := NewApp(mc, Options{Lang: LangEN})
	parent := app.activeSess.Peek()
	h := newPanelHistoryState()
	changes := []protocol.Change{{Path: "internal/ui/controls.go", Status: "M", Added: 10, Deleted: 2}}

	p := &workspacePanel{
		App:         app,
		panelTarget: panelTarget{host: parent.HostID, workspace: parent.WorkspaceID, lang: LangEN},
		state:       newPanelSessionState(false),
	}

	children := myui.NewMemoFunc(func() []subagentEntry {
		return []subagentEntry{
			{Session: client.Session{ID: "child-run", HostID: parent.HostID, ParentSessionID: parent.ID, Title: "Active worker", State: client.SessionRunning}},
			{Session: client.Session{ID: "child-done", HostID: parent.HostID, ParentSessionID: parent.ID, Title: "Completed worker", State: client.SessionIdle}},
		}
	}, nil)
	subSt := &subagentDockState{
		open:     myui.NewSignal(true),
		children: children,
		visible:  func() bool { return true },
	}

	tt := newUITester(t, func() {
		app.ctx = myui.Current()
		myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12), s.Gap(12)).Children(func() {
			p.changeList(h, changes, 10, 2, func(int) {
				myui.Text("diff --git a/internal/ui/controls.go")
			})
			app.subagentExpandedDrawer(subSt, layoutDesktop)
		})
	}, 800, 600)
	defer tt.Close()
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)

	// 1. History changeList file expand + filter stability + collapse
	if err := tt.Click("internal/ui/controls.go"); err != nil {
		t.Fatalf("expand history change row: %v", err)
	}
	tt.Frame()
	if !tt.HasText("diff --git a/internal/ui/controls.go") {
		t.Fatalf("expected change diff visible; texts=%v", tt.Texts())
	}
	if !tt.Animating() {
		t.Fatal("expected history changeList diff to animate on expand")
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if tt.Animating() {
		t.Fatal("expected history changeList diff expand to settle")
	}

	// Regression: typing a filter query that still matches an expanded file must NOT replay
	// collapseRevealMotion on that file's diff body.
	h.fileQuery.Set("controls")
	tt.Frame()
	if !tt.HasText("diff --git a/internal/ui/controls.go") {
		t.Fatal("expected expanded change diff to stay visible while filtering")
	}
	if tt.Animating() {
		t.Fatal("expected filtering matching changeList item not to replay collapse animation")
	}
	h.fileQuery.Set("")
	tt.Frame()

	if err := tt.Click("internal/ui/controls.go"); err != nil {
		t.Fatalf("collapse history change row: %v", err)
	}
	tt.Frame()
	if tt.HasText("diff --git a/internal/ui/controls.go") {
		t.Fatal("expected collapsed change diff hidden")
	}
	if !tt.Animating() {
		t.Fatal("expected history changeList diff to animate on collapse")
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)

	// 2. Subagent drawer finished group expand + collapse
	if err := tt.Click("Finished 1"); err != nil {
		t.Fatalf("expand subagent finished group: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Completed worker") {
		t.Fatalf("expected finished subagent visible; texts=%v", tt.Texts())
	}
	if !tt.Animating() {
		t.Fatal("expected subagent finished group to animate on expand")
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)

	if err := tt.Click("Finished 1"); err != nil {
		t.Fatalf("collapse subagent finished group: %v", err)
	}
	tt.Frame()
	if tt.HasText("Completed worker") {
		t.Fatal("expected collapsed finished subagent hidden")
	}
	if !tt.Animating() {
		t.Fatal("expected subagent finished group to animate on collapse")
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}
