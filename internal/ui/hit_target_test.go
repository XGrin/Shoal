package ui

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

func assertMinTarget(t *testing.T, name string, r myui.Rect) {
	t.Helper()
	if r.W < minTargetSize || r.H < minTargetSize {
		t.Fatalf("%s bounds = {X:%.1f Y:%.1f W:%.1f H:%.1f}, want at least %dx%d DIP", name, r.X, r.Y, r.W, r.H, minTargetSize, minTargetSize)
	}
}

func TestHitTargetSegmentedControlsMinimumSize(t *testing.T) {
	tab := myui.NewSignal(0)
	choice := myui.NewSignal(0)
	var trackEl myui.Element

	tt := newUITester(t, func() {
		myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Gap(12)).Children(func() {
			trackEl = myui.Row().Style(segmentedTabsTrack()).Children(func() {
				segmentedTab(func() string { return "A" }, func() bool { return tab.Get() == 0 }, func() { tab.Set(0) })
				segmentedTab(func() string { return "B" }, func() bool { return tab.Get() == 1 }, func() { tab.Set(1) })
			})
			myui.Dynamic(func() {
				cur := choice.Get()
				segmentedTrack(false, func() {
					segmentedChoice("X", cur == 0, false, func() { choice.Set(0) })
					segmentedChoice("Y", cur == 1, false, func() { choice.Set(1) })
				})
				segmentedTrack(true, func() {
					segmentedChoice("1", cur == 0, true, func() { choice.Set(0) })
					segmentedChoice("2", cur == 1, true, func() { choice.Set(1) })
				})
			})
		})
	}, 320, 240)
	defer tt.Close()
	settleFrames(tt)

	if tb := trackEl.Bounds(); tb.H != 30 {
		t.Fatalf("segmentedTabsTrack height = %.1f, want 30", tb.H)
	}
	for _, label := range []string{"A", "B", "X", "Y", "1", "2"} {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing segmented control %q", label)
		}
		assertMinTarget(t, "segmented "+label, r)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}

type hitTargetGitClient struct {
	client.Client
	mu      sync.Mutex
	actions []protocol.RepositoryRequest
}

func (c *hitTargetGitClient) Repository(_ context.Context, _ string, req protocol.RepositoryRequest) (protocol.RepositoryResult, error) {
	c.mu.Lock()
	c.actions = append(c.actions, req)
	c.mu.Unlock()
	switch req.Action {
	case "status":
		return protocol.RepositoryResult{
			GitState: protocol.GitReady,
			Branch:   "main",
			Changes: []protocol.Change{
				{Path: "main.go", Status: "M", Added: 4, Deleted: 1},
				{Path: "conflict.go", Status: "U"},
			},
		}, nil
	case "history":
		return protocol.RepositoryResult{
			GitState: protocol.GitReady,
			Branch:   "main",
			History: []protocol.Revision{
				{
					ID:      "abcdef1234567890",
					Title:   "Fix hit target sizing",
					Author:  "Alice",
					Date:    "2026-12-26",
					PullURL: "https://github.com/XGrin/Shoal/pull/42",
					Parents: []string{"1111111222222222", "3333333444444444"},
				},
			},
		}, nil
	case "revision":
		return protocol.RepositoryResult{
			GitState: protocol.GitReady,
			Revision: &protocol.Revision{
				ID:      "abcdef1234567890",
				Title:   "Fix hit target sizing",
				Author:  "Alice",
				Date:    "2026-12-26",
				PullURL: "https://github.com/XGrin/Shoal/pull/42",
				Parents: []string{"1111111222222222", "3333333444444444"},
			},
			Changes: []protocol.Change{
				{Path: "internal/ui/controls.go", Status: "M", Added: 12, Deleted: 3},
			},
		}, nil
	case "files":
		switch req.Path {
		case "":
			return protocol.RepositoryResult{Changes: []protocol.Change{{Path: "a", Status: "dir"}}}, nil
		case "a":
			return protocol.RepositoryResult{Changes: []protocol.Change{{Path: "b", Status: "dir"}}}, nil
		case "a/b":
			return protocol.RepositoryResult{Changes: []protocol.Change{{Path: "c", Status: "dir"}}}, nil
		case "a/b/c":
			return protocol.RepositoryResult{Changes: []protocol.Change{{Path: "leaf.go", Status: "file"}}}, nil
		}
		return protocol.RepositoryResult{}, nil
	case "branches":
		return protocol.RepositoryResult{Branch: "main"}, nil
	case "stashes":
		return protocol.RepositoryResult{}, nil
	default:
		return protocol.RepositoryResult{GitState: protocol.GitReady, Branch: "main"}, nil
	}
}

func (c *hitTargetGitClient) recordedActions() []protocol.RepositoryRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]protocol.RepositoryRequest, len(c.actions))
	copy(out, c.actions)
	return out
}

func TestHitTargetGitCheckboxDiscardAndConflictAlignment(t *testing.T) {
	gc := &hitTargetGitClient{Client: client.NewMockClient(client.MockOptions{})}
	a := NewApp(gc, Options{Lang: LangEN})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	if err := tt.Click("Right sidebar"); err != nil {
		t.Fatalf("open right sidebar: %v", err)
	}
	settlePanelAnim(tt)
	if err := tt.Click("Changes"); err != nil {
		t.Fatalf("open Changes tab: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "main.go", func() bool {
		_, ok := tt.Find("main.go")
		return ok
	})
	settlePanelAnim(tt)

	// 1. Stage checkbox is at least 24x24 DIP.
	cbRect, ok := tt.Find("Stage main.go")
	if !ok {
		t.Fatalf("missing Stage main.go checkbox; texts=%v", tt.Texts())
	}
	assertMinTarget(t, "gitCheckbox Stage main.go", cbRect)

	// 2. Conflict row placeholder matches checkbox width so file rows align.
	mainRow, ok := tt.Find("main.go")
	if !ok {
		t.Fatal("missing main.go row")
	}
	conflictRow, ok := tt.Find("conflict.go")
	if !ok {
		t.Fatal("missing conflict.go row")
	}
	if mainRow.X != conflictRow.X {
		t.Fatalf("conflict row X = %.1f does not align with normal row X = %.1f", conflictRow.X, mainRow.X)
	}

	// 3. Clicking the outer padding of gitCheckbox triggers stage, not opening the file row.
	beforeCount := len(gc.recordedActions())
	tt.ClickAt(myui.Point{X: cbRect.X + 1.5, Y: cbRect.Y + 1.5})
	waitForUI(t, tt, 2*time.Second, "stage action", func() bool {
		for _, act := range gc.recordedActions()[beforeCount:] {
			if act.Action == "stage" {
				return true
			}
		}
		return false
	})
	settleFrames(tt)
	for _, act := range gc.recordedActions()[beforeCount:] {
		if act.Action == "diff" {
			t.Fatalf("clicking gitCheckbox outer padding unexpectedly opened diff: %+v", act)
		}
	}

	// 4. Hovering main.go reveals 24x24 single-file discard button inside the 32 DIP row;
	// clicking its outer padding opens the discard dialog rather than opening the file.
	if err := tt.Hover("main.go"); err != nil {
		t.Fatalf("hover main.go: %v", err)
	}
	settleFrames(tt)
	discardRect, ok := tt.Find("Discard changes main.go")
	if !ok {
		t.Fatalf("missing Discard changes main.go button after hover; texts=%v", tt.Texts())
	}
	assertMinTarget(t, "Git discard button", discardRect)
	if discardRect.H > 32 {
		t.Fatalf("discard button height %.1f overflows 32 DIP Git row", discardRect.H)
	}
	tt.ClickAt(myui.Point{X: discardRect.X + 1.5, Y: discardRect.Y + 1.5})
	settleFrames(tt)
	if _, ok := tt.Find("Cancel"); !ok {
		t.Fatalf("clicking discard outer padding did not open discard confirmation dialog; texts=%v", tt.Texts())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}

func TestHitTargetPanelTabCloseOuterPadding(t *testing.T) {
	gc := &hitTargetGitClient{Client: client.NewMockClient(client.MockOptions{})}
	a := NewApp(gc, Options{Lang: LangEN})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	if err := tt.Click("Right sidebar"); err != nil {
		t.Fatalf("open right sidebar: %v", err)
	}
	settlePanelAnim(tt)
	if err := tt.Click("Changes"); err != nil {
		t.Fatalf("open Changes tab: %v", err)
	}
	settlePanelAnim(tt)

	st := a.panelSessionFor(a.activePanelScopePeek())
	st.addOrFocus(&panelTab{id: "files", kind: tabFiles, title: myui.NewSignal("Files")})
	settlePanelAnim(tt)

	if len(st.tabs.Peek()) != 2 {
		t.Fatalf("expected 2 open tabs, got %d", len(st.tabs.Peek()))
	}

	// Hover the first tab ("Changes") to reveal its close button and verify >= 24x24 inside 28 DIP pill.
	tabRect, ok := tt.Find("Changes")
	if !ok {
		t.Fatalf("missing Changes tab; texts=%v", tt.Texts())
	}
	if tabRect.H != 28 {
		t.Fatalf("tab pill height = %.1f, want 28", tabRect.H)
	}
	if err := tt.Hover("Changes"); err != nil {
		t.Fatalf("hover Changes tab: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)

	closeRect, ok := tt.Find("Close tab")
	if !ok || closeRect.Y < tabRect.Y || closeRect.Y+closeRect.H > tabRect.Y+tabRect.H ||
		closeRect.X < tabRect.X+tabRect.W || closeRect.X-(tabRect.X+tabRect.W) > 8 {
		t.Fatalf("Close tab button not adjacent inside Git tab pill: ok=%v close=%+v tab=%+v", ok, closeRect, tabRect)
	}
	assertMinTarget(t, "panel tab close button", closeRect)

	// Clicking the outer padding of the close button closes the tab (instead of only selecting it).
	tt.ClickAt(myui.Point{X: closeRect.X + 1.5, Y: closeRect.Y + 1.5})
	settlePanelAnim(tt)
	if len(st.tabs.Peek()) != 1 {
		t.Fatalf("clicking tab close outer padding did not close tab; remaining tabs=%d", len(st.tabs.Peek()))
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}

func TestHitTargetPictureAttachmentRemoveOuterPadding(t *testing.T) {
	c := client.NewMockClient(client.MockOptions{})
	a := NewApp(c, Options{Lang: LangEN})
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 16, 12))); err != nil {
		t.Fatal(err)
	}
	a.compose.files.Set([]protocol.Attachment{{Name: "shot.png", MIME: "image/png", Data: pngData.Bytes()}})

	tt := newUITester(t, a.View, 1100, 760)
	defer tt.Close()
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)

	rmRect, ok := tt.Find("Remove shot.png")
	if !ok {
		t.Fatalf("missing Remove shot.png button; texts=%v", tt.Texts())
	}
	assertMinTarget(t, "picture attachment remove button", rmRect)

	// Click outer padding of remove button: should remove attachment, not open image viewer.
	tt.ClickAt(myui.Point{X: rmRect.X + 1.5, Y: rmRect.Y + 1.5})
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)

	if len(a.compose.files.Peek()) != 0 {
		t.Fatalf("expected attachment to be removed, still have %d", len(a.compose.files.Peek()))
	}
	if tt.HasText("16 × 12") {
		t.Fatal("clicking remove outer padding unexpectedly opened image viewer")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}

func TestHitTargetToastCloseMinimumSize(t *testing.T) {
	c := client.NewMockClient(client.MockOptions{})
	a := NewApp(c, Options{Lang: LangEN})
	tt := newUITester(t, a.View, 1100, 760)
	defer tt.Close()
	settleFrames(tt)

	a.setClientErr(errors.New("hit target toast test"))
	tt.Advance(220 * time.Millisecond)
	settleFrames(tt)

	closeRect, ok := tt.Find("Dismiss notice")
	if !ok {
		t.Fatalf("missing Dismiss notice button; texts=%v", tt.Texts())
	}
	assertMinTarget(t, "toast close button", closeRect)

	tt.ClickAt(myui.Point{X: closeRect.X + 1.5, Y: closeRect.Y + 1.5})
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if _, ok := tt.Find("Dismiss notice"); ok {
		t.Fatal("expected toast to dismiss after clicking close button outer padding")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}

func TestHitTargetBreadcrumbsPullChipAndHistoryDetail(t *testing.T) {
	gc := &hitTargetGitClient{Client: client.NewMockClient(client.MockOptions{})}
	a := NewApp(gc, Options{Lang: LangEN})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	if err := tt.Click("Right sidebar"); err != nil {
		t.Fatalf("open right sidebar: %v", err)
	}
	settlePanelAnim(tt)

	// 1. File breadcrumbs (including ellipsis node "…") in nested directory a/b/c.
	if err := tt.Click("Files"); err != nil {
		t.Fatalf("open Files tab: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "dir a", func() bool { _, ok := tt.Find("a"); return ok })
	if err := tt.Click("a"); err != nil {
		t.Fatalf("open dir a: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "dir b", func() bool { _, ok := tt.Find("b"); return ok })
	if err := tt.Click("b"); err != nil {
		t.Fatalf("open dir b: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "dir c", func() bool { _, ok := tt.Find("c"); return ok })
	if err := tt.Click("c"); err != nil {
		t.Fatalf("open dir c: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "leaf.go", func() bool { _, ok := tt.Find("leaf.go"); return ok })
	settlePanelAnim(tt)

	ellipsisRect, ok := tt.Find("…")
	if !ok {
		t.Fatalf("missing breadcrumb ellipsis button; texts=%v", tt.Texts())
	}
	assertMinTarget(t, "breadcrumb ellipsis", ellipsisRect)
	leafCrumb, ok := tt.Find("c")
	if !ok {
		t.Fatalf("missing breadcrumb leaf button; texts=%v", tt.Texts())
	}
	assertMinTarget(t, "breadcrumb leaf", leafCrumb)

	// 2. History PR chip, Copy commit SHA, and Parents trigger.
	st := a.panelSessionFor(a.activePanelScopePeek())
	st.addOrFocus(&panelTab{id: "history", kind: tabHistory, title: myui.NewSignal("History")})
	waitForUI(t, tt, 2*time.Second, "history commit", func() bool {
		_, ok := tt.Find("Fix hit target sizing")
		return ok
	})
	settlePanelAnim(tt)

	prRect, ok := tt.Find("PR #42")
	if !ok {
		t.Fatalf("missing history PR #42 chip; texts=%v", tt.Texts())
	}
	assertMinTarget(t, "history PR chip", prRect)
	prBefore := tt.Image().At(int(prRect.X+2), int(prRect.Y+prRect.H/2))
	if err := tt.Hover("PR #42"); err != nil {
		t.Fatalf("hover PR #42: %v", err)
	}
	settleFrames(tt)
	prAfter := tt.Image().At(int(prRect.X+2), int(prRect.Y+prRect.H/2))
	if prBefore == prAfter {
		t.Fatalf("expected PR #42 chip interior background to change on hover, pixel stayed %v", prBefore)
	}

	if err := tt.Click("Fix hit target sizing"); err != nil {
		t.Fatalf("open revision detail: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "revision detail", func() bool {
		_, ok := tt.Find("Copy commit SHA")
		return ok
	})
	settlePanelAnim(tt)

	copySHA, ok := tt.Find("Copy commit SHA")
	if !ok {
		t.Fatalf("missing Copy commit SHA button; texts=%v", tt.Texts())
	}
	assertMinTarget(t, "history detail Copy SHA", copySHA)
	shaBefore := tt.Image().At(int(copySHA.X+3), int(copySHA.Y+copySHA.H/2))
	if err := tt.Hover("Copy commit SHA"); err != nil {
		t.Fatalf("hover Copy commit SHA: %v", err)
	}
	settleFrames(tt)
	shaAfter := tt.Image().At(int(copySHA.X+3), int(copySHA.Y+copySHA.H/2))
	if shaBefore == shaAfter {
		t.Fatalf("expected Copy commit SHA chip interior background to change on hover, pixel stayed %v", shaBefore)
	}

	parentsRect, ok := tt.Find("2 parents")
	if !ok {
		t.Fatalf("missing 2 parents trigger; texts=%v", tt.Texts())
	}
	assertMinTarget(t, "history detail Parents trigger", parentsRect)

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}

func TestHitTargetSidebarSortSegmentedMinimumSize(t *testing.T) {
	c := client.NewMockClient(client.MockOptions{})
	a := NewApp(c, Options{Lang: LangEN})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	if err := tt.Click(sideSidebarViewOptions[LangEN]); err != nil {
		t.Fatalf("open sidebar view options: %v", err)
	}
	settleFrames(tt)
	if err := tt.Click(sideGrouped[LangEN]); err != nil {
		t.Fatalf("switch to Grouped mode: %v", err)
	}
	settleFrames(tt)

	for _, label := range []string{sideLastUpdated[LangEN], sideCreated[LangEN], sideTitle[LangEN]} {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing sidebar sort option %q; texts=%v", label, tt.Texts())
		}
		assertMinTarget(t, "sidebar sort "+label, r)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}
