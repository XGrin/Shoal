package ui

import (
	"context"
	"fmt"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
)

type watchCountingClient struct {
	*panelTester
	watchMu       sync.Mutex
	watchCount    map[client.SessionKey]int
	releaseCount  map[client.SessionKey]int
	activeWatches map[client.SessionKey]int
}

func newWatchCountingClient(base *client.MockClient) *watchCountingClient {
	return &watchCountingClient{
		panelTester:   newPanelTester(base),
		watchCount:    make(map[client.SessionKey]int),
		releaseCount:  make(map[client.SessionKey]int),
		activeWatches: make(map[client.SessionKey]int),
	}
}

func (c *watchCountingClient) WatchPanelSession(key client.SessionKey) func() {
	c.watchMu.Lock()
	c.watchCount[key]++
	c.activeWatches[key]++
	c.watchMu.Unlock()
	released := false
	return func() {
		c.watchMu.Lock()
		defer c.watchMu.Unlock()
		if released {
			return
		}
		released = true
		c.releaseCount[key]++
		c.activeWatches[key]--
	}
}

func (c *watchCountingClient) activeWatchTotal() int {
	c.watchMu.Lock()
	defer c.watchMu.Unlock()
	total := 0
	for _, n := range c.activeWatches {
		total += n
	}
	return total
}

func (c *watchCountingClient) releasedFor(key client.SessionKey) int {
	c.watchMu.Lock()
	defer c.watchMu.Unlock()
	return c.releaseCount[key]
}

func TestSplitTreePureOperationsAndCap(t *testing.T) {
	s1 := client.SessionKey{HostID: "local", SessionID: "s1"}
	root := newSingleSplitRoot("pane-1", s1)
	if splitLeafCount(root) != 1 {
		t.Fatalf("expected 1 leaf, got %d", splitLeafCount(root))
	}

	// Split up to 9 panes; 10th split must be rejected.
	lastID := "pane-1"
	for i := 2; i <= maxSplitPanes; i++ {
		axis := client.SplitRow
		if i%2 == 1 {
			axis = client.SplitCol
		}
		newID := fmt.Sprintf("pane-%d", i)
		branchID := fmt.Sprintf("split-%d", i)
		next, ok := splitSplitLeaf(root, lastID, axis, false, newID, branchID, client.SessionKey{HostID: "local", SessionID: fmt.Sprintf("s%d", i)})
		if !ok {
			t.Fatalf("expected split %d to succeed", i)
		}
		root = next
		lastID = newID
	}
	if splitLeafCount(root) != maxSplitPanes {
		t.Fatalf("expected %d leaves, got %d", maxSplitPanes, splitLeafCount(root))
	}
	if _, ok := splitSplitLeaf(root, lastID, client.SplitRow, false, "pane-10", "split-10", s1); ok {
		t.Fatalf("expected 10th split to be rejected")
	}

	// Closing a nested leaf promotes its sibling cleanly and returns a valid fallback focus ID.
	next, fallback, closed := splitCloseLeaf(root, "pane-9")
	if !closed {
		t.Fatalf("expected closing pane-9 to succeed")
	}
	if splitLeafCount(next) != maxSplitPanes-1 {
		t.Fatalf("expected %d leaves after close, got %d", maxSplitPanes-1, splitLeafCount(next))
	}
	if fallback != "pane-8" {
		t.Fatalf("expected fallback focus pane-8, got %q", fallback)
	}

	// Minimum size & ratio clamping (320x220 DIP per leaf).
	twoCol, _ := splitSplitLeaf(newSingleSplitRoot("p1", s1), "p1", client.SplitRow, false, "p2", "b1", s1)
	minW, minH := splitMinSize(twoCol)
	if minW != splitPaneMinWidth*2+splitDividerSize || minH != splitPaneMinHeight {
		t.Fatalf("unexpected 2-col minSize: (%v, %v)", minW, minH)
	}
	clampedLow := clampSplitRatio(0.05, 1000, splitPaneMinWidth, splitPaneMinWidth)
	if clampedLow*(1000-splitDividerSize) < splitPaneMinWidth-0.5 {
		t.Fatalf("clampedLow %v violated min width", clampedLow)
	}
	clampedHigh := clampSplitRatio(0.95, 1000, splitPaneMinWidth, splitPaneMinWidth)
	if (1-clampedHigh)*(1000-splitDividerSize) < splitPaneMinWidth-0.5 {
		t.Fatalf("clampedHigh %v violated min width", clampedHigh)
	}
}

func TestSplitPaneSidebarOpenPreservesDraftAndWatchCleanup(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	wc := newWatchCountingClient(mock)
	hostID := mock.Hosts()[0].ID
	sessions := mock.Sessions(hostID, "")
	if len(sessions) < 2 {
		t.Fatalf("expected at least 2 mock sessions on %q, got %d", hostID, len(sessions))
	}
	s1, s2 := sessions[0], sessions[1]

	a := NewApp(wc, Options{Lang: LangEN})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	// Select s1 and type a composer draft.
	a.selectSession(s1.Key(), false)
	waitForUI(t, tt, 2*time.Second, "s1 mounted", func() bool { return a.activeKey.Peek() == s1.Key() })
	a.draft.Set("keep my unsent draft intact")
	settleFrames(tt)

	// Open s2 in split right via openSessionInSplit (the sidebar menu handler).
	if !a.openSessionInSplit(s2.Key(), client.SplitRow) {
		t.Fatalf("openSessionInSplit(s2, SplitRow) returned false")
	}
	waitForUI(t, tt, 2*time.Second, "pane 2 ready", func() bool {
		rt := a.splitPanes[a.splitFocusedID.Peek()]
		return rt != nil && rt.ready.Peek() && rt.app.activeKey.Peek() == s2.Key()
	})
	settleFrames(tt)

	// First pane draft must be preserved untouched.
	if got := a.draft.Peek(); got != "keep my unsent draft intact" {
		t.Fatalf("primary pane draft was reset: got %q", got)
	}
	// Multi-pane headers should show numbered titles "1 · ..." and "2 · ...".
	if !tt.HasText("1 · "+s1.Title) || !tt.HasText("2 · "+s2.Title) {
		t.Fatalf("expected numbered pane headers for %q and %q; texts=%v", s1.Title, s2.Title, tt.Texts())
	}
	// WatchPanelSession must have been acquired for s2.
	if wc.activeWatchTotal() != 1 {
		t.Fatalf("expected 1 active WatchPanelSession, got %d", wc.activeWatchTotal())
	}

	// Switch focused pane (pane 2) to a third session (or s1) and verify old watch is released immediately.
	s3, err := mock.CreateSession(context.Background(), hostID, s1.WorkspaceID, client.ProviderClaude, "claude-sonnet-4")
	if err != nil {
		t.Fatalf("CreateSession s3: %v", err)
	}
	a.selectSessionInFocusedPane(s3.Key(), false)
	waitForUI(t, tt, 2*time.Second, "pane 2 switched to s3", func() bool {
		rt := a.splitPanes[a.splitFocusedID.Peek()]
		return rt != nil && rt.app.activeKey.Peek() == s3.Key()
	})
	if wc.releasedFor(s2.Key()) != 1 {
		t.Fatalf("expected WatchPanelSession for s2 to be released on switch, got %d", wc.releasedFor(s2.Key()))
	}
	if wc.activeWatchTotal() != 1 {
		t.Fatalf("expected 1 active WatchPanelSession after switch, got %d", wc.activeWatchTotal())
	}

	// Closing pane 2 must release s3's watch immediately and return to 1 pane.
	if !a.closeFocusedSplitPane() {
		t.Fatalf("expected closeFocusedSplitPane to succeed")
	}
	settleFrames(tt)
	if wc.releasedFor(s3.Key()) != 1 || wc.activeWatchTotal() != 0 {
		t.Fatalf("expected s3 watch released on close (released=%d, active=%d)", wc.releasedFor(s3.Key()), wc.activeWatchTotal())
	}
	if splitLeafCount(a.splitRoot.Peek()) != 1 {
		t.Fatalf("expected 1 pane after close, got %d", splitLeafCount(a.splitRoot.Peek()))
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", u)
	}
}

func TestSplitPaneShortcutsFocusInspectorAndDividerResize(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	wc := newWatchCountingClient(mock)
	hostID := mock.Hosts()[0].ID
	sessions := mock.Sessions(hostID, "")
	s1, s2 := sessions[0], sessions[1]
	s3, err := mock.CreateSession(context.Background(), hostID, s1.WorkspaceID, client.ProviderClaude, "claude-sonnet-4")
	if err != nil {
		t.Fatalf("CreateSession s3: %v", err)
	}

	a := NewApp(wc, Options{Lang: LangEN})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	a.selectSession(s1.Key(), false)
	waitForUI(t, tt, 2*time.Second, "s1 mounted", func() bool { return a.activeKey.Peek() == s1.Key() })

	// Create 3-pane nested layout: left (s1) | right-top (s2) / right-bottom (s3).
	a.openSessionInSplit(s2.Key(), client.SplitRow)
	a.openSessionInSplit(s3.Key(), client.SplitCol)
	waitForUI(t, tt, 2*time.Second, "3 panes ready", func() bool {
		return splitLeafCount(a.splitRoot.Peek()) == 3 && a.focusedConversationPeek().activeKey.Peek() == s3.Key()
	})
	settleFrames(tt)

	// Cmd+1 focuses pane 1 (s1) and retargets inspector currentPanelTarget to s1.
	tt.Key(myui.Cmd, myui.Key1)
	settleFrames(tt)
	if got := a.focusedConversationPeek().activeKey.Peek(); got != s1.Key() {
		t.Fatalf("Cmd+1 focused %v, want %v", got, s1.Key())
	}
	if target := myui.Untrack(a.currentPanelTarget); target.parent != s1.ID {
		t.Fatalf("inspector target after Cmd+1 = %q, want %q", target.parent, s1.ID)
	}

	// Cmd+2 focuses pane 2 (s2) and retargets inspector currentPanelTarget to s2.
	tt.Key(myui.Cmd, myui.Key2)
	settleFrames(tt)
	if got := a.focusedConversationPeek().activeKey.Peek(); got != s2.Key() {
		t.Fatalf("Cmd+2 focused %v, want %v", got, s2.Key())
	}
	if target := myui.Untrack(a.currentPanelTarget); target.parent != s2.ID {
		t.Fatalf("inspector target after Cmd+2 = %q, want %q", target.parent, s2.ID)
	}

	// Drag horizontal split divider and verify ratio changes, then double-click to reset to 0.5.
	divRect, ok := tt.Find(splitResizeHorizLabel[LangEN])
	if !ok {
		t.Fatalf("horizontal split divider not found")
	}
	rootBranchID := a.splitRoot.Peek().ID
	ratioSig := a.splitRatios[rootBranchID]
	if ratioSig == nil {
		t.Fatalf("missing ratio signal for root branch %q", rootBranchID)
	}
	startPt := divRect.Center()
	tt.Drag(startPt, myui.Point{X: startPt.X + 80, Y: startPt.Y})
	settleFrames(tt)
	if ratioSig.Peek() <= 0.51 {
		t.Fatalf("expected ratio > 0.51 after dragging right, got %v", ratioSig.Peek())
	}

	// Double-click divider resets ratio back to 0.5.
	divRect2, _ := tt.Find(splitResizeHorizLabel[LangEN])
	pt := divRect2.Center()
	tt.ClickCount(pt, 2)
	settleFrames(tt)
	if ratioSig.Peek() != splitDefaultRatio {
		t.Fatalf("expected double-click reset to %v, got %v", splitDefaultRatio, ratioSig.Peek())
	}

	// Cmd+D splits focused pane right (4 panes), Cmd+W closes it back to 3 panes.
	tt.Key(myui.Cmd, myui.KeyD)
	settleFrames(tt)
	if splitLeafCount(a.splitRoot.Peek()) != 4 {
		t.Fatalf("expected 4 panes after Cmd+D, got %d", splitLeafCount(a.splitRoot.Peek()))
	}
	tt.Key(myui.Cmd, myui.KeyW)
	settleFrames(tt)
	if splitLeafCount(a.splitRoot.Peek()) != 3 {
		t.Fatalf("expected 3 panes after Cmd+W, got %d", splitLeafCount(a.splitRoot.Peek()))
	}

	// Cmd+Shift+D splits focused pane below (4 panes).
	tt.Key(myui.Cmd|myui.Shift, myui.KeyD)
	settleFrames(tt)
	if splitLeafCount(a.splitRoot.Peek()) != 4 {
		t.Fatalf("expected 4 panes after Cmd+Shift+D, got %d", splitLeafCount(a.splitRoot.Peek()))
	}

	// Collapse to tablet width (<960 DIP): renders only the focused pane without split headers.
	tt.Resize(820, 840)
	settleFrames(tt)
	if tt.HasText(splitResizeHorizLabel[LangEN]) {
		t.Fatalf("expected split divider hidden on tablet width")
	}
}

func TestSplitPaneVisualRenderAndScreenshots(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	wc := newWatchCountingClient(mock)
	hostID := mock.Hosts()[0].ID
	sessions := mock.Sessions(hostID, "")
	s1, s2 := sessions[0], sessions[1]
	s3 := sessions[len(sessions)-1]
	if len(sessions) < 3 {
		var err error
		s3, err = mock.CreateSession(context.Background(), hostID, s1.WorkspaceID, client.ProviderClaude, "claude-sonnet-4")
		if err != nil {
			t.Fatalf("CreateSession s3: %v", err)
		}
	}

	a := NewApp(wc, Options{Lang: LangEN, Theme: ThemeLight})
	tt := newUITester(t, a.View, 1440, 900)
	defer tt.Close()
	settleFrames(tt)

	a.selectSession(s1.Key(), false)
	waitForUI(t, tt, 2*time.Second, "s1 mounted", func() bool { return a.activeKey.Peek() == s1.Key() })
	a.openSessionInSplit(s2.Key(), client.SplitRow)
	a.openSessionInSplit(s3.Key(), client.SplitCol)
	waitForUI(t, tt, 2*time.Second, "3 panes mounted", func() bool {
		return splitLeafCount(a.splitRoot.Peek()) == 3 && a.focusedConversationPeek().activeKey.Peek() == s3.Key()
	})
	a.focusSplitPaneByIndex(1)
	settleFrames(tt)

	if dir := os.Getenv("SHOAL_SPLIT_SCREENSHOT_DIR"); dir != "" {
		savePNG := func(name string) {
			f, err := os.Create(filepath.Join(dir, name))
			if err != nil {
				t.Fatalf("create %s: %v", name, err)
			}
			defer f.Close()
			if err := png.Encode(f, tt.Image()); err != nil {
				t.Fatalf("encode %s: %v", name, err)
			}
		}
		savePNG("split-workspace-light.png")
		a.setThemeMode(ThemeDark)
		settleFrames(tt)
		savePNG("split-workspace-dark.png")
	}
}

func TestSplitPaneLayoutPersistenceAndRestartRestoration(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	wc := newWatchCountingClient(mock)
	hostID := mock.Hosts()[0].ID
	sessions := mock.Sessions(hostID, "")
	s1, s2 := sessions[0], sessions[1]

	dir := t.TempDir()
	store := client.NewPrefsStore(dir)

	// Session 1: build a 2-pane split layout and let it persist to PrefsStore.
	a1 := NewApp(wc, Options{
		Lang:        LangEN,
		GetAppPrefs: store.LoadAppPrefs,
		SetAppPrefs: store.SaveAppPrefs,
	})
	a1.selectSession(s1.Key(), false)
	if !a1.openSessionInSplit(s2.Key(), client.SplitRow) {
		t.Fatalf("openSessionInSplit failed")
	}

	saved := store.LoadAppPrefs()
	if saved.SplitLayout == nil || splitLeafCount(saved.SplitLayout.Root) != 2 {
		t.Fatalf("expected persisted 2-pane SplitLayout, got %+v", saved.SplitLayout)
	}

	// Session 2: restart with RestoreSplitLayout=true -> restores both panes.
	a2 := NewApp(wc, Options{
		Lang:        LangEN,
		GetAppPrefs: store.LoadAppPrefs,
		SetAppPrefs: store.SaveAppPrefs,
	})
	if splitLeafCount(a2.splitRoot.Peek()) != 2 {
		t.Fatalf("expected restored 2-pane layout, got %d", splitLeafCount(a2.splitRoot.Peek()))
	}

	// Session 3: inject a deleted/missing 3rd session into saved layout -> skips missing session safely.
	saved.SplitLayout.Root = &client.SplitNode{
		ID:    "b-root",
		Axis:  client.SplitRow,
		Ratio: 0.5,
		First: &client.SplitNode{ID: "p1", Session: &client.SessionKey{HostID: s1.HostID, SessionID: s1.ID}},
		Second: &client.SplitNode{
			ID:     "b-sub",
			Axis:   client.SplitCol,
			Ratio:  0.5,
			First:  &client.SplitNode{ID: "p2", Session: &client.SessionKey{HostID: hostID, SessionID: "deleted-session-id"}},
			Second: &client.SplitNode{ID: "p3", Session: &client.SessionKey{HostID: s2.HostID, SessionID: s2.ID}},
		},
	}
	if err := store.SaveAppPrefs(saved); err != nil {
		t.Fatalf("SaveAppPrefs: %v", err)
	}
	a3 := NewApp(wc, Options{
		Lang:        LangEN,
		GetAppPrefs: store.LoadAppPrefs,
		SetAppPrefs: store.SaveAppPrefs,
	})
	if splitLeafCount(a3.splitRoot.Peek()) != 2 {
		t.Fatalf("expected deleted session pruned to 2 panes, got %d", splitLeafCount(a3.splitRoot.Peek()))
	}

	// Session 4: RestoreSplitLayout=false -> starts with single pane.
	saved.RestoreSplitLayout = false
	if err := store.SaveAppPrefs(saved); err != nil {
		t.Fatalf("SaveAppPrefs: %v", err)
	}
	a4 := NewApp(wc, Options{
		Lang:        LangEN,
		GetAppPrefs: store.LoadAppPrefs,
		SetAppPrefs: store.SaveAppPrefs,
	})
	if splitLeafCount(a4.splitRoot.Peek()) != 1 {
		t.Fatalf("expected 1 pane when RestoreSplitLayout=false, got %d", splitLeafCount(a4.splitRoot.Peek()))
	}
}

func TestSplitPaneRestoreThenSplitNoIDCollision(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	wc := newWatchCountingClient(mock)
	hostID := mock.Hosts()[0].ID
	sessions := mock.Sessions(hostID, "")
	s1, s2, s3 := sessions[0], sessions[1], sessions[2]
	store := client.NewPrefsStore(t.TempDir())

	a1 := NewApp(wc, Options{Lang: LangEN, GetAppPrefs: store.LoadAppPrefs, SetAppPrefs: store.SaveAppPrefs})
	a1.selectSession(s1.Key(), false)
	if !a1.openSessionInSplit(s2.Key(), client.SplitRow) {
		t.Fatal("first split failed")
	}

	a2 := NewApp(wc, Options{Lang: LangEN, GetAppPrefs: store.LoadAppPrefs, SetAppPrefs: store.SaveAppPrefs})
	oldPane2 := a2.splitPanes["pane-2"]
	if oldPane2 == nil {
		t.Fatal("expected restored pane-2 runtime")
	}
	a2.focusSplitPane("pane-1")
	if !a2.openSessionInSplit(s3.Key(), client.SplitRow) {
		t.Fatal("second split failed")
	}
	seen := map[string]int{}
	for _, lf := range splitLeaves(a2.splitRoot.Peek()) {
		seen[lf.ID]++
	}
	for id, n := range seen {
		if n > 1 {
			t.Errorf("duplicate leaf id %q x%d", id, n)
		}
	}
	if len(a2.splitPanes) != 2 {
		t.Errorf("expected 2 live runtimes, got %d", len(a2.splitPanes))
	}
	if a2.splitPanes["pane-2"] != oldPane2 {
		t.Errorf("restored pane-2 runtime was overwritten; its subscriptions are never released")
	}
	if len(a2.splitRatios) != 2 {
		t.Errorf("expected 2 distinct branch ratio signals, got %d", len(a2.splitRatios))
	}
}

func TestSplitPaneClosePrimaryPromotesSibling(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	wc := newWatchCountingClient(mock)
	hostID := mock.Hosts()[0].ID
	sessions := mock.Sessions(hostID, "")
	s1, s2, s3 := sessions[0], sessions[1], sessions[2]

	a := NewApp(wc, Options{Lang: LangEN})
	a.selectSession(s1.Key(), false)
	if !a.openSessionInSplit(s2.Key(), client.SplitRow) {
		t.Fatal("split failed")
	}
	if !a.closeSplitPane(a.splitPrimaryID) {
		t.Fatal("closing primary failed")
	}
	if a.splitPrimaryID == "" {
		t.Fatalf("splitPrimaryID must not be empty after closing primary pane")
	}
	if wc.activeWatchTotal() != 0 {
		t.Fatalf("expected promoted pane's secondary watch to be released, got %d active", wc.activeWatchTotal())
	}
	if got := a.focusedConversationPeek().activeKey.Peek(); got != s2.Key() {
		t.Fatalf("expected promoted primary to show s2, got %v", got)
	}
	a.selectSessionInFocusedPane(s3.Key(), false)
	if got := a.focusedConversationPeek().activeKey.Peek(); got != s3.Key() {
		t.Errorf("sidebar click went to the hidden shell conversation; the visible pane still shows %v", got)
	}
}

func TestSplitPaneEmptySecondaryNewSessionRebindsRuntime(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	wc := newWatchCountingClient(mock)
	hostID := mock.Hosts()[0].ID
	sessions := mock.Sessions(hostID, "")
	s1, s2 := sessions[0], sessions[1]
	store := client.NewPrefsStore(t.TempDir())

	a := NewApp(wc, Options{Lang: LangEN, GetAppPrefs: store.LoadAppPrefs, SetAppPrefs: store.SaveAppPrefs})
	a.selectSession(s1.Key(), false)
	if !a.openSessionInSplit(client.SessionKey{}, client.SplitRow) {
		t.Fatal("split failed")
	}
	rt := a.splitPanes[a.splitFocusedID.Peek()]
	ss, items, diffs, err := rt.app.conversationSnapshot(s2.Key())
	if err != nil {
		t.Fatal(err)
	}
	rt.app.mountSession(s2.Key(), ss, items, diffs, false)
	if rt.sessionKey.SessionID != s2.ID {
		t.Errorf("runtime not rebound to the new session: got %v, want %v", rt.sessionKey, s2.Key())
	}
	if wc.activeWatchTotal() == 0 {
		t.Errorf("no WatchPanelSession acquired for the pane's new session")
	}
	a.persistSplitLayout()
	if lf := splitFindLeaf(store.LoadAppPrefs().SplitLayout.Root, rt.paneID); lf == nil || lf.Session == nil || lf.Session.SessionID != s2.ID {
		t.Errorf("persisted leaf does not record the new session; got %+v", lf)
	}

	// /new in secondary pane resets the secondary pane rather than shell.
	if !rt.app.runComposerCommand("/new") {
		t.Fatal("/new command in secondary pane returned false")
	}
	if rt.sessionKey.SessionID != "" || rt.app.activeKey.Peek().SessionID != "" {
		t.Errorf("expected /new to clear secondary pane, got rt=%v active=%v", rt.sessionKey, rt.app.activeKey.Peek())
	}
	if a.activeKey.Peek() != s1.Key() {
		t.Errorf("/new in secondary pane should not disturb primary session; got %v", a.activeKey.Peek())
	}
	if wc.activeWatchTotal() != 0 {
		t.Errorf("expected watch released after /new in secondary pane, got %d", wc.activeWatchTotal())
	}

	// Re-mount s2 and verify Cmd+N (newSessionInFocusedPane) resets secondary pane cleanly.
	rt.app.mountSession(s2.Key(), ss, items, diffs, false)
	a.newSessionInFocusedPane(false)
	if rt.sessionKey.SessionID != "" || rt.app.activeKey.Peek().SessionID != "" {
		t.Errorf("expected Cmd+N to clear focused secondary pane, got rt=%v active=%v", rt.sessionKey, rt.app.activeKey.Peek())
	}
	if a.activeKey.Peek() != s1.Key() {
		t.Errorf("Cmd+N in secondary pane should not disturb primary session; got %v", a.activeKey.Peek())
	}
}

func assertSwitchKeepsComposer(t *testing.T, w, h float32) {
	t.Helper()
	mock := client.NewMockClient(client.MockOptions{})
	hostID := mock.Hosts()[0].ID
	sessions := mock.Sessions(hostID, "")
	s1, s2 := sessions[0], sessions[1]
	a := NewApp(mock, Options{Lang: LangEN})
	tt := newUITester(t, a.View, w, h)
	defer tt.Close()
	settleFrames(tt)
	a.selectSession(s1.Key(), false)
	waitForUI(t, tt, 2*time.Second, "s1 mounted", func() bool { return a.activeKey.Peek() == s1.Key() })
	settleFrames(tt)
	before := a.composerEl
	a.selectSession(s2.Key(), false)
	waitForUI(t, tt, 2*time.Second, "s2 mounted", func() bool { return a.activeKey.Peek() == s2.Key() })
	settleFrames(tt)
	if before == nil || a.composerEl == nil {
		t.Fatalf("composer element not captured")
	}
	if before != a.composerEl {
		t.Errorf("%vx%v: composer editor element recreated on session switch", w, h)
	}
}

func TestSplitPaneSinglePaneSessionSwitchKeepsComposer(t *testing.T) {
	assertSwitchKeepsComposer(t, 1400, 840)
}

func TestSplitPaneTabletSessionSwitchKeepsComposer(t *testing.T) {
	assertSwitchKeepsComposer(t, 820, 1180)
}

func TestSplitPaneDividerKeyboardResize(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	wc := newWatchCountingClient(mock)
	hostID := mock.Hosts()[0].ID
	sessions := mock.Sessions(hostID, "")
	s1, s2 := sessions[0], sessions[1]

	a := NewApp(wc, Options{Lang: LangEN})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	a.selectSession(s1.Key(), false)
	waitForUI(t, tt, 2*time.Second, "s1 mounted", func() bool { return a.activeKey.Peek() == s1.Key() })
	a.openSessionInSplit(s2.Key(), client.SplitRow)
	waitForUI(t, tt, 2*time.Second, "2 panes", func() bool { return splitLeafCount(a.splitRoot.Peek()) == 2 })
	settleFrames(tt)

	rootBranchID := a.splitRoot.Peek().ID
	ratioSig := a.splitRatios[rootBranchID]
	if _, ok := tt.Find(splitResizeHorizLabel[LangEN]); !ok {
		t.Fatalf("horizontal split divider not found")
	}
	tt.Click(splitResizeHorizLabel[LangEN])
	settleFrames(tt)
	tt.Key(0, myui.KeyRight)
	settleFrames(tt)
	if ratioSig.Peek() <= splitDefaultRatio {
		t.Fatalf("expected KeyRight on horizontal splitter to increase ratio above 0.5, got %v", ratioSig.Peek())
	}
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if ratioSig.Peek() != splitDefaultRatio {
		t.Fatalf("expected KeyEnter on splitter to reset ratio to 0.5, got %v", ratioSig.Peek())
	}
}

type gatedSplitDetailClient struct {
	*client.MockClient
	target client.SessionKey
	gate   chan struct{}
}

func (c *gatedSplitDetailClient) PanelSnapshot(key client.SessionKey) (client.Session, []client.Item, []client.DiffFile, error) {
	if key == c.target {
		select {
		case <-c.gate:
		default:
			return client.Session{}, nil, nil, client.ErrSessionNotFound
		}
	}
	return c.MockClient.SessionDetail(key)
}

func (c *gatedSplitDetailClient) SessionDetail(key client.SessionKey) (client.Session, []client.Item, []client.DiffFile, error) {
	if key == c.target {
		<-c.gate
	}
	return c.MockClient.SessionDetail(key)
}

func TestSplitPaneTitleBarControlsAndCap(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	wc := newWatchCountingClient(mock)
	hostID := mock.Hosts()[0].ID
	sessions := mock.Sessions(hostID, "")
	s1 := sessions[0]

	a := NewApp(wc, Options{Lang: LangEN})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	a.selectSession(s1.Key(), false)
	waitForUI(t, tt, 2*time.Second, "s1 mounted", func() bool { return a.activeKey.Peek() == s1.Key() })
	settleFrames(tt)

	// Single-pane desktop mode shows Split right and Split below in the title bar without a pane header.
	if _, ok := tt.Find(splitRightActionCopy[LangEN]); !ok {
		t.Fatalf("expected title bar %q button in single-pane mode", splitRightActionCopy[LangEN])
	}
	if _, ok := tt.Find(splitBelowActionCopy[LangEN]); !ok {
		t.Fatalf("expected title bar %q button in single-pane mode", splitBelowActionCopy[LangEN])
	}
	if tt.HasText("1 · " + s1.Title) {
		t.Fatalf("single-pane mode should not render split pane header")
	}

	// Clicking title bar Split right splits into 2 panes and focuses the new pane's composer.
	tt.Click(splitRightActionCopy[LangEN])
	waitForUI(t, tt, 2*time.Second, "2 panes after title bar split right", func() bool {
		if splitLeafCount(a.splitRoot.Peek()) != 2 {
			return false
		}
		rt := a.splitPanes[a.splitFocusedID.Peek()]
		return rt != nil && rt.ready.Peek() && rt.app.composerEl != nil && rt.app.composerEl.Focused()
	})

	// Settings open hides the title bar split buttons.
	a.visitSettings(settingsSecAppearance)
	settleFrames(tt)
	if _, ok := tt.Find(splitRightActionCopy[LangEN]); ok {
		t.Fatalf("expected title bar split buttons hidden while Settings is open")
	}
	a.leaveSettings()
	settleFrames(tt)
	if _, ok := tt.Find(splitRightActionCopy[LangEN]); !ok {
		t.Fatalf("expected title bar split buttons visible after leaving Settings")
	}

	// Fill up to maxSplitPanes and verify clicking title bar split buttons does not exceed maxSplitPanes.
	for splitLeafCount(a.splitRoot.Peek()) < maxSplitPanes {
		if !a.splitFocusedPane(client.SplitRow) {
			t.Fatalf("expected split up to %d panes to succeed", maxSplitPanes)
		}
	}
	settleFrames(tt)
	tt.Click(splitRightActionCopy[LangEN])
	tt.Click(splitBelowActionCopy[LangEN])
	settleFrames(tt)
	if got := splitLeafCount(a.splitRoot.Peek()); got != maxSplitPanes {
		t.Fatalf("expected pane count to stay capped at %d, got %d", maxSplitPanes, got)
	}

	// Tablet width (<960 DIP) omits title bar split buttons.
	tt.Resize(820, 840)
	settleFrames(tt)
	if _, ok := tt.Find(splitRightActionCopy[LangEN]); ok {
		t.Fatalf("expected title bar split buttons hidden on tablet width")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", u)
	}
}

func TestSplitPaneComposerFocusHandoffAndDelayedReady(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	wc := newWatchCountingClient(mock)
	hostID := mock.Hosts()[0].ID
	sessions := mock.Sessions(hostID, "")
	s1, s2 := sessions[0], sessions[1]

	a := NewApp(wc, Options{Lang: LangEN})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	a.selectSession(s1.Key(), false)
	waitForUI(t, tt, 2*time.Second, "s1 mounted", func() bool { return a.activeKey.Peek() == s1.Key() })
	settleFrames(tt)

	// Cmd+D splits right and moves focus to pane 2's composer.
	tt.Key(myui.Cmd, myui.KeyD)
	waitForUI(t, tt, 2*time.Second, "pane 2 composer focused after Cmd+D", func() bool {
		rt := a.splitPanes[a.splitFocusedID.Peek()]
		return rt != nil && rt.ready.Peek() && rt.app.composerEl != nil && rt.app.composerEl.Focused()
	})
	pane2ID := a.splitFocusedID.Peek()
	pane2 := a.splitPanes[pane2ID]

	// Cmd+1 focuses pane 1's composer.
	tt.Key(myui.Cmd, myui.Key1)
	settleFrames(tt)
	if a.composerEl == nil || !a.composerEl.Focused() {
		t.Fatalf("expected pane 1 composer focused after Cmd+1")
	}

	// Cmd+2 focuses pane 2's composer.
	tt.Key(myui.Cmd, myui.Key2)
	settleFrames(tt)
	if pane2.app.composerEl == nil || !pane2.app.composerEl.Focused() {
		t.Fatalf("expected pane 2 composer focused after Cmd+2")
	}

	// Cmd+Shift+D splits below and focuses pane 3's composer.
	tt.Key(myui.Cmd|myui.Shift, myui.KeyD)
	waitForUI(t, tt, 2*time.Second, "pane 3 composer focused after Cmd+Shift+D", func() bool {
		rt := a.splitPanes[a.splitFocusedID.Peek()]
		return splitLeafCount(a.splitRoot.Peek()) == 3 && rt != nil && rt.ready.Peek() && rt.app.composerEl != nil && rt.app.composerEl.Focused()
	})

	// Cmd+W closes pane 3 and focuses pane 2's composer; second Cmd+W returns to single-pane and focuses pane 1's composer.
	tt.Key(myui.Cmd, myui.KeyW)
	waitForUI(t, tt, 2*time.Second, "pane 2 composer focused after Cmd+W", func() bool {
		return splitLeafCount(a.splitRoot.Peek()) == 2 && pane2.app.composerEl != nil && pane2.app.composerEl.Focused() && !pane2.app.pendingComposerFocus
	})
	tt.Key(myui.Cmd, myui.KeyW)
	waitForUI(t, tt, 2*time.Second, "pane 1 composer focused after returning to single pane", func() bool {
		return splitLeafCount(a.splitRoot.Peek()) == 1 && a.composerEl != nil && a.composerEl.Focused() && !a.pendingComposerFocus
	})

	// Delayed ready: open a secondary pane whose PanelDetail is gated until released.
	gatedMock := client.NewMockClient(client.MockOptions{})
	gSessions := gatedMock.Sessions(gatedMock.Hosts()[0].ID, "")
	gs1, gs2 := gSessions[0], gSessions[1]
	gate := make(chan struct{})
	gc := &gatedSplitDetailClient{MockClient: gatedMock, target: gs2.Key(), gate: gate}
	gApp := NewApp(gc, Options{Lang: LangEN})
	gTT := newUITester(t, gApp.View, 1400, 840)
	defer gTT.Close()
	settleFrames(gTT)

	gApp.selectSession(gs1.Key(), false)
	waitForUI(t, gTT, 2*time.Second, "gs1 mounted", func() bool { return gApp.activeKey.Peek() == gs1.Key() })
	settleFrames(gTT)

	if !gApp.openSessionInSplit(gs2.Key(), client.SplitRow) {
		t.Fatalf("openSessionInSplit(gs2) returned false")
	}
	settleFrames(gTT)
	delayedRT := gApp.splitPanes[gApp.splitFocusedID.Peek()]
	if delayedRT == nil || delayedRT.ready.Peek() {
		t.Fatalf("expected delayed split pane to start not ready while PanelDetail is blocked")
	}

	close(gate)
	waitForUI(t, gTT, 2*time.Second, "delayed pane composer focused once ready", func() bool {
		return delayedRT.ready.Peek() && delayedRT.app.composerEl != nil && delayedRT.app.composerEl.Focused()
	})
	_ = s2
}

func TestSplitPaneShortcutsBlockedByOverlays(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	wc := newWatchCountingClient(mock)
	hostID := mock.Hosts()[0].ID
	sessions := mock.Sessions(hostID, "")
	s1, s2 := sessions[0], sessions[1]

	a := NewApp(wc, Options{Lang: LangEN})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	a.selectSession(s1.Key(), false)
	waitForUI(t, tt, 2*time.Second, "s1 mounted", func() bool { return a.activeKey.Peek() == s1.Key() })
	if !a.openSessionInSplit(s2.Key(), client.SplitRow) {
		t.Fatalf("openSessionInSplit failed")
	}
	waitForUI(t, tt, 2*time.Second, "2 panes ready", func() bool { return splitLeafCount(a.splitRoot.Peek()) == 2 })
	settleFrames(tt)
	pane2ID := a.splitFocusedID.Peek()

	overlays := []struct {
		name  string
		open  func()
		close func()
	}{
		{"paletteOpen", func() { a.paletteOpen.Set(true) }, func() { a.paletteOpen.Set(false) }},
		{"remoteAddFormOpen", func() { a.remoteAddFormOpen.Set(true) }, func() { a.remoteAddFormOpen.Set(false) }},
		{"renamingHostID", func() { a.renamingHostID.Set(hostID) }, func() { a.renamingHostID.Set("") }},
		{"archiveConfirm", func() { s := s1; a.archiveConfirm.Set(&s) }, func() { a.archiveConfirm.Set(nil) }},
		{"deleteConfirm", func() { s := s1; a.deleteConfirm.Set(&s) }, func() { a.deleteConfirm.Set(nil) }},
		{"hostFilterOpen", func() { a.hostFilterOpen.Set(true) }, func() { a.hostFilterOpen.Set(false) }},
	}

	for _, ov := range overlays {
		ov.open()
		settleFrames(tt)

		tt.Key(myui.Cmd, myui.KeyD)
		tt.Key(myui.Cmd|myui.Shift, myui.KeyD)
		tt.Key(myui.Cmd, myui.Key1)
		tt.Key(myui.Cmd, myui.KeyW)
		settleFrames(tt)

		if got := splitLeafCount(a.splitRoot.Peek()); got != 2 {
			t.Fatalf("%s: split shortcuts modified pane count to %d, want 2", ov.name, got)
		}
		if got := a.splitFocusedID.Peek(); got != pane2ID {
			t.Fatalf("%s: Cmd+1 changed focused pane to %q, want %q", ov.name, got, pane2ID)
		}

		ov.close()
		settleFrames(tt)
	}
}

func TestSplitPanePaletteCommandsAndFocusedRouting(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	wc := newWatchCountingClient(mock)
	hosts := mock.Hosts()
	hostID := hosts[0].ID
	workspaces := mock.Workspaces(hostID)
	sessions := mock.Sessions(hostID, "")
	if len(sessions) < 3 || len(workspaces) < 1 {
		t.Fatalf("expected at least 3 mock sessions and 1 workspace")
	}
	s1, s2, s3 := sessions[0], sessions[1], sessions[2]
	ws := workspaces[0]

	a := NewApp(wc, Options{Lang: LangEN})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	a.selectSession(s1.Key(), false)
	waitForUI(t, tt, 2*time.Second, "s1 mounted", func() bool { return a.activeKey.Peek() == s1.Key() })
	settleFrames(tt)

	// Single-pane palette includes Split right and Split below, but omits Close pane.
	cmds, _, _, _ := a.buildPaletteLists("", a.strPeek(), LangEN, a.appPrefs.Peek(), a.hosts.Peek(), a.workspacesByH.Peek(), a.sessionsByH.Peek(), a.isDesktopLayoutPeek(), a.isSplitMultiPanePeek())
	findCmd := func(list []paletteItem, title string) *paletteItem {
		for i := range list {
			if list[i].title == title {
				return &list[i]
			}
		}
		return nil
	}
	splitRightCmd := findCmd(cmds, splitRightActionCopy[LangEN])
	if splitRightCmd == nil {
		t.Fatalf("expected %q command in single-pane palette", splitRightActionCopy[LangEN])
	}
	if findCmd(cmds, splitBelowActionCopy[LangEN]) == nil {
		t.Fatalf("expected %q command in single-pane palette", splitBelowActionCopy[LangEN])
	}
	if findCmd(cmds, splitClosePaneCopy[LangEN]) != nil {
		t.Fatalf("did not expect %q command in single-pane palette", splitClosePaneCopy[LangEN])
	}

	// Execute Split right from palette -> 2 panes, pane 2 focused.
	splitRightCmd.run()
	waitForUI(t, tt, 2*time.Second, "pane 2 ready after palette split", func() bool {
		rt := a.splitPanes[a.splitFocusedID.Peek()]
		return splitLeafCount(a.splitRoot.Peek()) == 2 && rt != nil && rt.ready.Peek()
	})
	pane2 := a.splitPanes[a.splitFocusedID.Peek()]

	// Multi-pane palette includes Close pane.
	cmds2, palSessions, palProjects, _ := a.buildPaletteLists("", a.strPeek(), LangEN, a.appPrefs.Peek(), a.hosts.Peek(), a.workspacesByH.Peek(), a.sessionsByH.Peek(), a.isDesktopLayoutPeek(), a.isSplitMultiPanePeek())
	closeCmd := findCmd(cmds2, splitClosePaneCopy[LangEN])
	if closeCmd == nil {
		t.Fatalf("expected %q command in multi-pane palette", splitClosePaneCopy[LangEN])
	}

	// Selecting a session from the palette updates pane 2, leaving pane 1 on s1.
	var pickS3 *paletteItem
	for i := range palSessions {
		if palSessions[i].title == displaySessionTitle(a.strPeek(), s3.Title) {
			pickS3 = &palSessions[i]
			break
		}
	}
	if pickS3 == nil {
		t.Fatalf("session %q not found in palette", s3.Title)
	}
	pickS3.run()
	waitForUI(t, tt, 2*time.Second, "pane 2 switched to s3 via palette", func() bool {
		return pane2.app.activeKey.Peek() == s3.Key()
	})
	if got := a.activeKey.Peek(); got != s1.Key() {
		t.Fatalf("primary pane session changed to %v, want %v", got, s1.Key())
	}

	// Write an unsent draft in pane 2 for s3, then select a project from the palette.
	// Pane 2 switches to a new draft for that workspace without clobbering s3's saved draft or disturbing pane 1.
	const s3Draft = "unsent draft in pane 2 before project switch"
	pane2.app.draft.Set(s3Draft)
	settleFrames(tt)
	var pickWS *paletteItem
	for i := range palProjects {
		if palProjects[i].workspace != nil && palProjects[i].workspace.ID == ws.ID {
			pickWS = &palProjects[i]
			break
		}
	}
	if pickWS == nil {
		t.Fatalf("workspace %q not found in palette", ws.Name)
	}
	pickWS.run()
	settleFrames(tt)
	if pane2.app.activeKey.Peek().SessionID != "" {
		t.Fatalf("expected pane 2 cleared to draft after project selection, got %v", pane2.app.activeKey.Peek())
	}
	if got := pane2.app.draft.Peek(); got != "" {
		t.Fatalf("expected pane 2 composer draft cleared for new project draft, got %q", got)
	}
	if s3After, _, _, err := mock.SessionDetail(s3.Key()); err != nil || s3After.Draft != s3Draft {
		t.Fatalf("expected s3 saved draft preserved as %q, got %q (err=%v)", s3Draft, s3After.Draft, err)
	}
	if pane2.app.draftWorkspaceID.Peek() != ws.ID || pane2.app.activeHost.Peek() != hostID {
		t.Fatalf("expected pane 2 draft at (%q, %q), got (%q, %q)", hostID, ws.ID, pane2.app.activeHost.Peek(), pane2.app.draftWorkspaceID.Peek())
	}
	if got := a.activeKey.Peek(); got != s1.Key() {
		t.Fatalf("primary pane disturbed by project selection: got %v, want %v", got, s1.Key())
	}

	// Mount s2 in pane 2, write an unsent draft, then run New session from palette -> clears pane 2 without clobbering s2's draft or disturbing pane 1.
	a.selectSessionInFocusedPane(s2.Key(), false)
	waitForUI(t, tt, 2*time.Second, "pane 2 switched to s2", func() bool { return pane2.app.activeKey.Peek() == s2.Key() })
	const s2Draft = "unsent draft in pane 2 before new session"
	pane2.app.draft.Set(s2Draft)
	settleFrames(tt)
	newSessCmd := findCmd(cmds2, a.strPeek().NewSession)
	if newSessCmd == nil {
		t.Fatalf("New session command not found in palette")
	}
	newSessCmd.run()
	settleFrames(tt)
	if pane2.app.activeKey.Peek().SessionID != "" {
		t.Fatalf("expected pane 2 cleared by palette New session, got %v", pane2.app.activeKey.Peek())
	}
	if got := pane2.app.draft.Peek(); got != "" {
		t.Fatalf("expected pane 2 composer draft cleared for new session, got %q", got)
	}
	if s2After, _, _, err := mock.SessionDetail(s2.Key()); err != nil || s2After.Draft != s2Draft {
		t.Fatalf("expected s2 saved draft preserved as %q, got %q (err=%v)", s2Draft, s2After.Draft, err)
	}
	if got := a.activeKey.Peek(); got != s1.Key() {
		t.Fatalf("primary pane disturbed by palette New session: got %v, want %v", got, s1.Key())
	}

	// Run Close pane from palette -> back to 1 pane.
	closeCmd.run()
	settleFrames(tt)
	if got := splitLeafCount(a.splitRoot.Peek()); got != 1 {
		t.Fatalf("expected 1 pane after palette Close pane, got %d", got)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads on desktop: %v", u)
	}

	// Tablet width (900x700): command palette must omit split commands and splitFocusedPane must be a no-op.
	tabletMock := client.NewMockClient(client.MockOptions{})
	tabletApp := NewApp(tabletMock, Options{Lang: LangEN})
	tabletTT := newUITester(t, tabletApp.View, 900, 700)
	defer tabletTT.Close()
	settleFrames(tabletTT)

	tabletCmds, _, _, _ := tabletApp.buildPaletteLists("", tabletApp.strPeek(), LangEN, tabletApp.appPrefs.Peek(), tabletApp.hosts.Peek(), tabletApp.workspacesByH.Peek(), tabletApp.sessionsByH.Peek(), tabletApp.isDesktopLayoutPeek(), tabletApp.isSplitMultiPanePeek())
	if findCmd(tabletCmds, splitRightActionCopy[LangEN]) != nil {
		t.Fatalf("did not expect %q command in tablet palette", splitRightActionCopy[LangEN])
	}
	if findCmd(tabletCmds, splitBelowActionCopy[LangEN]) != nil {
		t.Fatalf("did not expect %q command in tablet palette", splitBelowActionCopy[LangEN])
	}
	if findCmd(tabletCmds, splitClosePaneCopy[LangEN]) != nil {
		t.Fatalf("did not expect %q command in tablet palette", splitClosePaneCopy[LangEN])
	}
	if tabletApp.splitFocusedPane(client.SplitRow) {
		t.Fatalf("expected splitFocusedPane to return false on tablet width")
	}
	if got := splitLeafCount(tabletApp.splitRoot.Peek()); got != 1 {
		t.Fatalf("expected 1 pane on tablet width, got %d", got)
	}
	if tabletApp.appPrefs.Peek().SplitLayout != nil {
		t.Fatalf("expected no persisted SplitLayout on tablet width, got %+v", tabletApp.appPrefs.Peek().SplitLayout)
	}
	if u := tabletTT.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads on tablet: %v", u)
	}
}

func TestSplitPaneSecondaryPendingPermissionAndQueueSync(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	spy := &spySendMockClient{MockClient: mock}
	hostID := mock.Hosts()[0].ID
	sessions := mock.Sessions(hostID, "")
	s1, s2 := sessions[0], sessions[1]

	a := NewApp(spy, Options{Lang: LangEN})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	a.selectSession(s1.Key(), false)
	waitForUI(t, tt, 2*time.Second, "s1 mounted", func() bool { return a.activeKey.Peek() == s1.Key() })
	a.permission.Set(string(client.PermAsk))

	if !a.openSessionInSplit(s2.Key(), client.SplitRow) {
		t.Fatalf("openSessionInSplit(s2) failed")
	}
	waitForUI(t, tt, 2*time.Second, "pane 2 mounted", func() bool {
		rt := a.splitPanes[a.splitFocusedID.Peek()]
		return rt != nil && rt.ready.Peek() && rt.app.activeKey.Peek() == s2.Key()
	})
	rt := a.splitPanes[a.splitFocusedID.Peek()]

	// laneAppForSession must find secondary split pane apps.
	if got := a.laneAppForSession(s2.Key()); got != rt.app {
		t.Fatalf("laneAppForSession(s2) = %p, want %p", got, rt.app)
	}

	// Put pane 2's session into a running turn with PermAsk, queue a pending switch to PermAuto + follow-up message.
	running := rt.app.activeSess.Peek()
	running.State = client.SessionRunning
	running.ActiveTurnID = "split-turn-1"
	running.PermissionMode = client.PermAsk
	rt.app.mountSession(s2.Key(), running, nil, nil, false)
	rt.app.permission.Set(string(client.PermAsk))
	rt.app.compose.setPendingPermission(s2.Key(), client.PermAuto)
	rt.app.draft.Set("pane 2 queued follow-up")
	rt.app.sendMessage()
	if len(a.compose.queues[s2.Key()]) != 1 {
		t.Fatalf("expected 1 queued message for pane 2, got %d", len(a.compose.queues[s2.Key()]))
	}

	// Emit turn-finished EventSessionUpdated with the OLD PermAsk snapshot.
	before := spy.sentCount()
	done := running
	done.State = client.SessionIdle
	done.ActiveTurnID = ""
	a.applyEvent(client.Event{
		Kind:      client.EventSessionUpdated,
		HostID:    s2.HostID,
		SessionID: s2.ID,
		Session:   &done,
	})
	waitForUI(t, tt, 2*time.Second, "pane 2 queued message dispatched", func() bool {
		return spy.sentCount() > before && len(a.compose.queues[s2.Key()]) == 0
	})
	settleFrames(tt)

	if got := rt.app.permission.Peek(); got != string(client.PermAuto) {
		t.Fatalf("pane 2 permission signal = %q, want %q", got, client.PermAuto)
	}
	if got := spy.lastSent().PermissionMode; got != client.PermAuto {
		t.Fatalf("pane 2 queued message PermissionMode = %q, want %q", got, client.PermAuto)
	}
	if got := a.permission.Peek(); got != string(client.PermAsk) {
		t.Fatalf("pane 1 permission signal changed to %q, want %q", got, client.PermAsk)
	}

	// Cancel the newly started mock turn and test pending permission sync WITHOUT a queued message (with provider normalization).
	_ = spy.CancelTurn(context.Background(), s2.Key())
	waitForUI(t, tt, 2*time.Second, "s2 idle after cancel", func() bool {
		s, _, _, err := spy.SessionDetail(s2.Key())
		return err == nil && s.ActiveTurnID == ""
	})

	piRunning := running
	piRunning.Provider = client.ProviderPi
	piRunning.State = client.SessionRunning
	piRunning.ActiveTurnID = "split-turn-pi"
	piRunning.PermissionMode = client.PermAsk
	rt.app.mountSession(s2.Key(), piRunning, nil, nil, false)
	rt.app.provider.Set(string(client.ProviderPi))
	rt.app.permission.Set(string(client.PermAsk))
	rt.app.compose.setPendingPermission(s2.Key(), client.PermAuto)

	wantNorm := rt.app.resolveComposerPermission(a.hostByIDPeek(hostID), client.ProviderPi, piRunning, client.PermAuto)
	piDone := piRunning
	piDone.State = client.SessionIdle
	piDone.ActiveTurnID = ""
	a.applyEvent(client.Event{
		Kind:      client.EventSessionUpdated,
		HostID:    s2.HostID,
		SessionID: s2.ID,
		Session:   &piDone,
	})
	settleFrames(tt)

	if got := rt.app.permission.Peek(); got != string(wantNorm) {
		t.Fatalf("pane 2 normalized permission signal = %q, want %q", got, wantNorm)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", u)
	}
}

func TestSplitPaneClickComposerTextLinkAndEmptyAreaFocus(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	wc := newWatchCountingClient(mock)
	hostID := mock.Hosts()[0].ID
	sessions := mock.Sessions(hostID, "")
	if len(sessions) < 2 {
		t.Fatalf("expected at least 2 mock sessions, got %d", len(sessions))
	}
	s1, s2 := sessions[0], sessions[1]

	a := NewApp(wc, Options{Lang: LangEN})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	a.selectSession(s1.Key(), false)
	waitForUI(t, tt, 2*time.Second, "s1 mounted", func() bool {
		return a.activeKey.Peek() == s1.Key() && a.selectDoneGen == a.selectGen
	})
	if !a.openSessionInSplit(s2.Key(), client.SplitRow) {
		t.Fatalf("openSessionInSplit(s2) failed")
	}
	waitForUI(t, tt, 2*time.Second, "pane 2 ready", func() bool {
		rt := a.splitPanes[a.splitFocusedID.Peek()]
		return rt != nil && rt.ready.Peek() && !rt.loading.Peek() && rt.app.activeKey.Peek() == s2.Key()
	})
	pane1ID := a.splitPrimaryID
	pane2ID := a.splitFocusedID.Peek()
	pane2 := a.splitPanes[pane2ID]

	const (
		pane1UserText = "Pane one user prompt for selectable focus test"
		pane1Reply    = "Pane one assistant reply body for focus checks."
		pane2UserText = "Pane two user prompt for selectable focus test"
		pane2Reply    = "Pane two assistant reply body for focus checks.\n\n[docs link](https://example.com/docs)"
	)
	a.mountSession(s1.Key(), a.activeSess.Peek(), []client.Item{
		{ID: "p1-u1", TurnID: "t1", Kind: client.ItemUserMessage, Markdown: pane1UserText},
		{ID: "p1-a1", TurnID: "t1", Kind: client.ItemAssistantMessage, Markdown: pane1Reply},
	}, nil, false)
	pane2.app.mountSession(s2.Key(), pane2.app.activeSess.Peek(), []client.Item{
		{ID: "p2-u1", TurnID: "t2", Kind: client.ItemUserMessage, Markdown: pane2UserText},
		{ID: "p2-a1", TurnID: "t2", Kind: client.ItemAssistantMessage, Markdown: pane2Reply},
	}, nil, false)
	a.draft.Set("")
	pane2.app.draft.Set("")
	a.focusSplitPaneByIndex(1)
	settleFrames(tt)

	if got := a.splitFocusedID.Peek(); got != pane1ID {
		t.Fatalf("initial focused pane = %q, want %q", got, pane1ID)
	}

	// 1. Click composer in unfocused pane 2: focuses pane 2, keeps composer focused, and accepts typing.
	tt.ClickAt(pane2.app.composerEl.LayoutBounds().Center())
	settleFrames(tt)
	if got := a.splitFocusedID.Peek(); got != pane2ID {
		t.Fatalf("after clicking pane 2 composer: focused pane = %q, want %q", got, pane2ID)
	}
	if !pane2.app.composerEl.Focused() {
		t.Fatalf("expected pane 2 composer focused after clicking it")
	}
	if target := myui.Untrack(a.currentPanelTarget); target.parent != s2.ID {
		t.Fatalf("inspector target after clicking pane 2 composer = %q, want %q", target.parent, s2.ID)
	}
	tt.Type("pane2-input")
	settleFrames(tt)
	if got := pane2.app.draft.Peek(); got != "pane2-input" {
		t.Fatalf("pane 2 draft = %q, want %q", got, "pane2-input")
	}
	if got := a.draft.Peek(); got != "" {
		t.Fatalf("pane 1 draft unexpectedly modified: %q", got)
	}

	// 2. Click composer in unfocused pane 1: focuses pane 1 and its composer.
	tt.ClickAt(a.composerEl.LayoutBounds().Center())
	settleFrames(tt)
	if got := a.splitFocusedID.Peek(); got != pane1ID {
		t.Fatalf("after clicking pane 1 composer: focused pane = %q, want %q", got, pane1ID)
	}
	if !a.composerEl.Focused() {
		t.Fatalf("expected pane 1 composer focused after clicking it")
	}

	// 3. Click assistant Markdown text in unfocused pane 2: focuses pane 2 without stealing focus to composer.
	p2ReplyRect, ok := tt.Find("Pane two assistant reply body for focus checks.")
	if !ok {
		t.Fatalf("pane 2 assistant reply not found; texts=%v", tt.Texts())
	}
	tt.ClickAt(myui.Point{X: p2ReplyRect.X + 12, Y: p2ReplyRect.Y + p2ReplyRect.H/2})
	settleFrames(tt)
	if got := a.splitFocusedID.Peek(); got != pane2ID {
		t.Fatalf("after clicking pane 2 assistant text: focused pane = %q, want %q", got, pane2ID)
	}
	if pane2.app.composerEl.Focused() {
		t.Fatalf("clicking pane 2 assistant text should not steal keyboard focus to composer")
	}

	// 4. Click user message selectable text in unfocused pane 1: focuses pane 1 without stealing focus to composer.
	p1UserRect, ok := tt.Find(pane1UserText)
	if !ok {
		t.Fatalf("pane 1 user message not found; texts=%v", tt.Texts())
	}
	tt.ClickAt(p1UserRect.Center())
	settleFrames(tt)
	if got := a.splitFocusedID.Peek(); got != pane1ID {
		t.Fatalf("after clicking pane 1 user text: focused pane = %q, want %q", got, pane1ID)
	}
	if a.composerEl.Focused() {
		t.Fatalf("clicking pane 1 user text should not steal keyboard focus to composer")
	}

	// 5. Drag-select assistant Markdown text in unfocused pane 2: focuses pane 2 and preserves text selection.
	p2ReplyRect, ok = tt.Find("Pane two assistant reply body for focus checks.")
	if !ok {
		t.Fatalf("pane 2 assistant reply not found before drag")
	}
	dragFrom := myui.Point{X: p2ReplyRect.X + 4, Y: p2ReplyRect.Y + p2ReplyRect.H/2}
	dragTo := myui.Point{X: p2ReplyRect.X + min(p2ReplyRect.W-4, 160), Y: p2ReplyRect.Y + p2ReplyRect.H/2}
	tt.Drag(dragFrom, dragTo)
	settleFrames(tt)
	if got := a.splitFocusedID.Peek(); got != pane2ID {
		t.Fatalf("after drag-selecting pane 2 text: focused pane = %q, want %q", got, pane2ID)
	}
	if pane2.app.composerEl.Focused() {
		t.Fatalf("drag-selecting pane 2 text should not steal keyboard focus to composer")
	}
	waitForUI(t, tt, 2*time.Second, "pane 2 quote selection registered", func() bool {
		return pane2.app.quote.selection.Peek().rowID == "p2-a1" && pane2.app.quote.selection.Peek().text != ""
	})

	// 6. Click empty area in unfocused pane 1 (header title): focuses pane 1 AND focuses its composer.
	p1HeaderRect, ok := tt.Find("1 · " + s1.Title)
	if !ok {
		t.Fatalf("pane 1 header title not found; texts=%v", tt.Texts())
	}
	tt.ClickAt(p1HeaderRect.Center())
	settleFrames(tt)
	if got := a.splitFocusedID.Peek(); got != pane1ID {
		t.Fatalf("after clicking pane 1 header empty area: focused pane = %q, want %q", got, pane1ID)
	}
	if !a.composerEl.Focused() {
		t.Fatalf("clicking empty area in pane 1 should focus pane 1 composer")
	}

	// 7. Click Markdown link in unfocused pane 2: focuses pane 2 AND activates the link.
	linkRect, ok := tt.Find("docs link")
	if !ok {
		t.Fatalf("markdown link in pane 2 not found; texts=%v", tt.Texts())
	}
	tt.ClickAt(myui.Point{X: linkRect.X + 12, Y: linkRect.Y + linkRect.H/2})
	settleFrames(tt)
	if got := a.splitFocusedID.Peek(); got != pane2ID {
		t.Fatalf("after clicking markdown link in pane 2: focused pane = %q, want %q", got, pane2ID)
	}
	if got := a.pendingWebLink.Peek().URL; got != "https://example.com/docs" {
		t.Fatalf("expected clicking markdown link to open link confirm for https://example.com/docs, got %q", got)
	}
	a.pendingWebLink.Set(webLinkConfirm{})
	settleFrames(tt)

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected static effects: %v", se)
	}
}

func TestSplitPaneCloseUnfocusedPreservesFocusAndLoadingSwitchBack(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	wc := newWatchCountingClient(mock)
	hostID := mock.Hosts()[0].ID
	sessions := mock.Sessions(hostID, "")
	s1, s2 := sessions[0], sessions[1]
	s3, err := mock.CreateSession(context.Background(), hostID, s1.WorkspaceID, client.ProviderClaude, "claude-sonnet-4")
	if err != nil {
		t.Fatalf("CreateSession s3: %v", err)
	}

	a := NewApp(wc, Options{Lang: LangEN})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	a.selectSession(s1.Key(), false)
	waitForUI(t, tt, 2*time.Second, "s1 mounted", func() bool { return a.activeKey.Peek() == s1.Key() })
	a.openSessionInSplit(s2.Key(), client.SplitRow)
	a.openSessionInSplit(s3.Key(), client.SplitCol)
	waitForUI(t, tt, 2*time.Second, "3 panes ready", func() bool {
		return splitLeafCount(a.splitRoot.Peek()) == 3 && a.focusedConversationPeek().activeKey.Peek() == s3.Key()
	})
	pane1ID := a.splitPrimaryID
	pane3ID := a.splitFocusedID.Peek()

	// Focus pane 1, then click the Close button on unfocused pane 3.
	a.focusSplitPaneByIndex(1)
	settleFrames(tt)
	pane3Card := a.splitCards[pane3ID]
	if !pane3Card.Valid() {
		t.Fatalf("expected valid split card for %q", pane3ID)
	}
	pane3Bounds := pane3Card.LayoutBounds()
	// Close button is the rightmost 24x24 button in the 36px header bar (10px right padding).
	closeBtnPt := myui.Point{X: pane3Bounds.X + pane3Bounds.W - 22, Y: pane3Bounds.Y + 18}
	tt.ClickAt(closeBtnPt)
	settleFrames(tt)

	if got := splitLeafCount(a.splitRoot.Peek()); got != 2 {
		t.Fatalf("expected 2 panes after closing pane 3, got %d", got)
	}
	if got := a.splitFocusedID.Peek(); got != pane1ID {
		t.Fatalf("closing unfocused pane 3 changed focused pane to %q, want %q", got, pane1ID)
	}
	if a.composerEl == nil || !a.composerEl.Focused() {
		t.Fatalf("expected pane 1 composer to remain focused after closing unfocused pane 3")
	}

	// Switching via Cmd+2 to a still-loading pane (no composer yet) and clicking back on pane 1's composer
	// must move focus cleanly back to pane 1, and finishing pane 2's load must not steal focus back.
	gatedMock := client.NewMockClient(client.MockOptions{})
	gSessions := gatedMock.Sessions(gatedMock.Hosts()[0].ID, "")
	gs1, gs2 := gSessions[0], gSessions[1]
	gate := make(chan struct{})
	gc := &gatedSplitDetailClient{MockClient: gatedMock, target: gs2.Key(), gate: gate}
	gApp := NewApp(gc, Options{Lang: LangEN})
	gTT := newUITester(t, gApp.View, 1400, 840)
	defer gTT.Close()
	settleFrames(gTT)

	gApp.selectSession(gs1.Key(), false)
	waitForUI(t, gTT, 2*time.Second, "gs1 mounted", func() bool { return gApp.activeKey.Peek() == gs1.Key() })
	if !gApp.openSessionInSplit(gs2.Key(), client.SplitRow) {
		t.Fatalf("openSessionInSplit(gs2) failed")
	}
	settleFrames(gTT)
	gPane1ID := gApp.splitPrimaryID
	gPane2ID := gApp.splitFocusedID.Peek()
	gPane2 := gApp.splitPanes[gPane2ID]

	gTT.Key(myui.Cmd, myui.Key1)
	settleFrames(gTT)
	if !gApp.composerEl.Focused() {
		t.Fatalf("expected pane 1 composer focused after Cmd+1")
	}
	gTT.Key(myui.Cmd, myui.Key2)
	settleFrames(gTT)
	if got := gApp.splitFocusedID.Peek(); got != gPane2ID {
		t.Fatalf("after Cmd+2 to loading pane: focused = %q, want %q", got, gPane2ID)
	}
	if gApp.composerEl.Focused() {
		t.Fatalf("expected keyboard focus to leave pane 1 composer after Cmd+2 to loading pane")
	}

	// Click pane 1 composer while pane 2 is still loading.
	gTT.ClickAt(gApp.composerEl.LayoutBounds().Center())
	settleFrames(gTT)
	if got := gApp.splitFocusedID.Peek(); got != gPane1ID {
		t.Fatalf("clicking pane 1 composer while pane 2 loading: focused = %q, want %q", got, gPane1ID)
	}
	if !gApp.composerEl.Focused() {
		t.Fatalf("expected pane 1 composer focused after clicking it")
	}

	// Release pane 2 load: pane 2 becomes ready without stealing focus from pane 1.
	close(gate)
	waitForUI(t, gTT, 2*time.Second, "pane 2 ready", func() bool { return gPane2.ready.Peek() })
	settleFrames(gTT)
	if got := gApp.splitFocusedID.Peek(); got != gPane1ID {
		t.Fatalf("pane 2 finishing load stole focused pane to %q, want %q", got, gPane1ID)
	}
	if !gApp.composerEl.Focused() {
		t.Fatalf("pane 2 finishing load stole keyboard focus from pane 1 composer")
	}
	if u := gTT.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", u)
	}
}

func TestSplitPaneTabFocusSyncAndShortcutRouting(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	wc := newWatchCountingClient(mock)
	hostID := mock.Hosts()[0].ID
	sessions := mock.Sessions(hostID, "")
	if len(sessions) < 2 {
		t.Fatalf("expected at least 2 mock sessions, got %d", len(sessions))
	}
	s1, s2 := sessions[0], sessions[1]

	a := NewApp(wc, Options{Lang: LangEN})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	a.selectSession(s1.Key(), false)
	waitForUI(t, tt, 2*time.Second, "s1 mounted", func() bool { return a.activeKey.Peek() == s1.Key() })
	if !a.openSessionInSplit(s2.Key(), client.SplitRow) {
		t.Fatalf("openSessionInSplit(s2) failed")
	}
	waitForUI(t, tt, 2*time.Second, "pane 2 ready", func() bool {
		rt := a.splitPanes[a.splitFocusedID.Peek()]
		return rt != nil && rt.ready.Peek() && rt.app.activeKey.Peek() == s2.Key()
	})
	pane1ID := a.splitPrimaryID
	pane2ID := a.splitFocusedID.Peek()
	pane2 := a.splitPanes[pane2ID]

	// Mount messages in both panes so Find (Cmd+F) is enabled.
	a.mountSession(s1.Key(), a.activeSess.Peek(), []client.Item{
		{ID: "tab-p1-u1", TurnID: "t1", Kind: client.ItemUserMessage, Markdown: "Pane one message"},
	}, nil, false)
	pane2.app.mountSession(s2.Key(), pane2.app.activeSess.Peek(), []client.Item{
		{ID: "tab-p2-u1", TurnID: "t2", Kind: client.ItemUserMessage, Markdown: "Pane two message"},
	}, nil, false)
	a.focusSplitPaneByIndex(1)
	settleFrames(tt)
	if got := a.splitFocusedID.Peek(); got != pane1ID {
		t.Fatalf("initial focused pane = %q, want %q", got, pane1ID)
	}

	// Tab forward from pane 1 until keyboard focus enters pane 2.
	enteredPane2 := false
	for i := 0; i < 40; i++ {
		tt.Key(0, myui.KeyTab)
		settleFrames(tt)
		if a.splitFocusedID.Peek() == pane2ID {
			enteredPane2 = true
			break
		}
	}
	if !enteredPane2 {
		t.Fatalf("expected Tab navigation to enter pane 2 (%q), stayed on %q", pane2ID, a.splitFocusedID.Peek())
	}
	if pane2.app.composerEl != nil && pane2.app.composerEl.Focused() {
		t.Fatalf("Tab entering pane 2 should keep focus on the reached control instead of stealing focus to composer")
	}
	if target := myui.Untrack(a.currentPanelTarget); target.parent != s2.ID {
		t.Fatalf("inspector target after Tab into pane 2 = %q, want %q", target.parent, s2.ID)
	}

	// Cmd+F must target pane 2 (not pane 1).
	tt.Key(myui.Cmd, myui.KeyF)
	settleFrames(tt)
	if !pane2.app.find.open.Peek() {
		t.Fatalf("expected Cmd+F to open find bar in pane 2")
	}
	if a.find.open.Peek() {
		t.Fatalf("did not expect Cmd+F to open find bar in pane 1")
	}
	pane2.app.closeFindBar(false)
	settleFrames(tt)

	// Shift+Tab back into pane 1 updates splitFocusedID without stealing focus to pane 1's composer.
	enteredPane1 := false
	for i := 0; i < 40; i++ {
		tt.Key(myui.Shift, myui.KeyTab)
		settleFrames(tt)
		if a.splitFocusedID.Peek() == pane1ID {
			enteredPane1 = true
			break
		}
	}
	if !enteredPane1 {
		t.Fatalf("expected Shift+Tab navigation to return to pane 1 (%q), stayed on %q", pane1ID, a.splitFocusedID.Peek())
	}

	// Tab back into pane 2, then verify Cmd+D splits pane 2 and Cmd+W closes the focused pane.
	for i := 0; i < 40 && a.splitFocusedID.Peek() != pane2ID; i++ {
		tt.Key(0, myui.KeyTab)
		settleFrames(tt)
	}
	if got := a.splitFocusedID.Peek(); got != pane2ID {
		t.Fatalf("expected Tab to re-enter pane 2, got %q", got)
	}
	tt.Key(myui.Cmd, myui.KeyD)
	settleFrames(tt)
	if got := splitLeafCount(a.splitRoot.Peek()); got != 3 {
		t.Fatalf("expected Cmd+D to split pane 2 to 3 panes, got %d", got)
	}
	if got := a.focusedConversationPeek().activeKey.Peek(); got != s2.Key() {
		t.Fatalf("expected Cmd+D to clone pane 2's session %v, got %v", s2.Key(), got)
	}
	tt.Key(myui.Cmd, myui.KeyW)
	settleFrames(tt)
	if got := splitLeafCount(a.splitRoot.Peek()); got != 2 {
		t.Fatalf("expected Cmd+W to close focused pane back to 2 panes, got %d", got)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected static effects: %v", se)
	}
}

func TestSplitPaneAnnouncementsBilingualAndNilContextSafe(t *testing.T) {
	// 1. Nil-context safety: all split lifecycle and focus methods must not panic when shell.ctx == nil.
	nilMock := client.NewMockClient(client.MockOptions{})
	nilSessions := nilMock.Sessions(nilMock.Hosts()[0].ID, "")
	nilApp := NewApp(nilMock, Options{Lang: LangEN})
	nilApp.selectSession(nilSessions[0].Key(), false)
	if !nilApp.openSessionInSplit(nilSessions[1].Key(), client.SplitRow) {
		t.Fatalf("openSessionInSplit with nil ctx failed")
	}
	nilApp.activateSplitPane(nilApp.splitPrimaryID)
	nilApp.focusSplitPane(nilApp.splitPrimaryID)
	nilApp.focusSplitPaneByIndex(2)
	if !nilApp.closeFocusedSplitPane() {
		t.Fatalf("closeFocusedSplitPane with nil ctx failed")
	}

	// 2. Bilingual screen-reader announcements via ctx.Announce.
	for _, lang := range []Lang{LangEN, LangZH} {
		name := "EN"
		if lang == LangZH {
			name = "ZH"
		}
		t.Run(name, func(t *testing.T) {
			mock := client.NewMockClient(client.MockOptions{})
			wc := newWatchCountingClient(mock)
			hostID := mock.Hosts()[0].ID
			sessions := mock.Sessions(hostID, "")
			s1, s2 := sessions[0], sessions[1]

			a := NewApp(wc, Options{Lang: lang})
			tt := newUITester(t, a.View, 1400, 840)
			defer tt.Close()
			tt.UseScreenReader()
			settleFrames(tt)

			a.selectSession(s1.Key(), false)
			waitForUI(t, tt, 2*time.Second, "s1 mounted", func() bool { return a.activeKey.Peek() == s1.Key() })
			settleFrames(tt)
			_ = tt.Announcements() // clear any initial announcements

			// Opening pane 2 announces opened pane index + title.
			if !a.openSessionInSplit(s2.Key(), client.SplitRow) {
				t.Fatalf("openSessionInSplit(s2) failed")
			}
			waitForUI(t, tt, 2*time.Second, "pane 2 ready", func() bool {
				rt := a.splitPanes[a.splitFocusedID.Peek()]
				return rt != nil && rt.ready.Peek() && rt.app.activeKey.Peek() == s2.Key()
			})
			settleFrames(tt)
			wantOpen := fmt.Sprintf(splitPaneOpenedAnnounce[lang], 2, displaySessionTitle(a.strPeek(), s2.Title))
			if got := tt.Announcements(); !slices.Contains(got, wantOpen) {
				t.Fatalf("expected open announcement %q, got %v", wantOpen, got)
			}

			// Cmd+1 switches to pane 1 and announces pane 1.
			tt.Key(myui.Cmd, myui.Key1)
			settleFrames(tt)
			wantFocus1 := fmt.Sprintf(splitPaneFocusedAnnounce[lang], 1, displaySessionTitle(a.strPeek(), s1.Title))
			if got := tt.Announcements(); !slices.Contains(got, wantFocus1) {
				t.Fatalf("expected focus announcement %q, got %v", wantFocus1, got)
			}

			// Repeating Cmd+1 on already-focused pane 1 must not produce redundant announcements.
			tt.Key(myui.Cmd, myui.Key1)
			settleFrames(tt)
			if got := tt.Announcements(); len(got) != 0 {
				t.Fatalf("expected no redundant announcement on re-focusing active pane, got %v", got)
			}

			// Tab into pane 2 announces pane 2.
			pane2ID := splitLeaves(a.splitRoot.Peek())[1].ID
			for i := 0; i < 40 && a.splitFocusedID.Peek() != pane2ID; i++ {
				tt.Key(0, myui.KeyTab)
				settleFrames(tt)
			}
			if a.splitFocusedID.Peek() != pane2ID {
				t.Fatalf("failed to Tab into pane 2")
			}
			wantFocus2 := fmt.Sprintf(splitPaneFocusedAnnounce[lang], 2, displaySessionTitle(a.strPeek(), s2.Title))
			if got := tt.Announcements(); !slices.Contains(got, wantFocus2) {
				t.Fatalf("expected Tab focus announcement %q, got %v", wantFocus2, got)
			}

			// Closing pane 2 announces fallback to pane 1.
			if !a.closeFocusedSplitPane() {
				t.Fatalf("closeFocusedSplitPane failed")
			}
			settleFrames(tt)
			wantClose := fmt.Sprintf(splitPaneClosedAnnounce[lang], 1, displaySessionTitle(a.strPeek(), s1.Title))
			if got := tt.Announcements(); !slices.Contains(got, wantClose) {
				t.Fatalf("expected close announcement %q, got %v", wantClose, got)
			}
		})
	}
}

func TestSplitPaneSplitterRangeSemanticsHomeEndAndHeadings(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	wc := newWatchCountingClient(mock)
	hostID := mock.Hosts()[0].ID
	sessions := mock.Sessions(hostID, "")
	if len(sessions) < 3 {
		t.Fatalf("expected at least 3 mock sessions, got %d", len(sessions))
	}
	s1, s2, s3 := sessions[0], sessions[1], sessions[2]
	store := client.NewPrefsStore(t.TempDir())

	a := NewApp(wc, Options{
		Lang:        LangEN,
		GetAppPrefs: store.LoadAppPrefs,
		SetAppPrefs: store.SaveAppPrefs,
	})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	a.selectSession(s1.Key(), false)
	waitForUI(t, tt, 2*time.Second, "s1 mounted", func() bool { return a.activeKey.Peek() == s1.Key() })
	a.openSessionInSplit(s2.Key(), client.SplitRow)
	a.openSessionInSplit(s3.Key(), client.SplitCol)
	waitForUI(t, tt, 2*time.Second, "3 panes ready", func() bool {
		return splitLeafCount(a.splitRoot.Peek()) == 3 && a.focusedConversationPeek().activeKey.Peek() == s3.Key()
	})
	settleFrames(tt)

	// Verify each split pane title is exposed as RoleHeading with Level 2.
	for i, sess := range []client.Session{s1, s2, s3} {
		headingName := fmt.Sprintf("%d · %s", i+1, displaySessionTitle(a.strPeek(), sess.Title))
		info, ok := tt.AccessByRole(myui.RoleHeading, headingName)
		if !ok {
			t.Fatalf("expected RoleHeading for %q; access=%+v", headingName, tt.AccessAll())
		}
		if info.Level != 2 {
			t.Fatalf("heading %q Level = %d, want 2", headingName, info.Level)
		}
	}

	// Verify horizontal splitter Range/Step/Value and Home/End shortcuts + persistence.
	rootBranch := a.splitRoot.Peek()
	hRatioSig := a.splitRatios[rootBranch.ID]
	hInfo, ok := tt.AccessByRole(myui.RoleSplitter, splitResizeHorizLabel[LangEN])
	if !ok {
		t.Fatalf("horizontal splitter not found in accessibility tree")
	}
	if hInfo.Min != 0 || hInfo.Max != 100 || hInfo.Step != 5 || hInfo.Now != 50 || hInfo.Value != "50%" {
		t.Fatalf("unexpected initial horizontal splitter semantics: min=%v max=%v step=%v now=%v value=%q",
			hInfo.Min, hInfo.Max, hInfo.Step, hInfo.Now, hInfo.Value)
	}

	tt.Click(splitResizeHorizLabel[LangEN])
	settleFrames(tt)
	tt.Key(0, myui.KeyRight)
	settleFrames(tt)
	hAfterRight, _ := tt.AccessByRole(myui.RoleSplitter, splitResizeHorizLabel[LangEN])
	if want := hInfo.Now + hInfo.Step; hAfterRight.Now != want || hAfterRight.Value != fmt.Sprintf("%.0f%%", want) {
		t.Fatalf("horizontal splitter after KeyRight: now=%v value=%q, want %v / %q (step=%v)",
			hAfterRight.Now, hAfterRight.Value, want, fmt.Sprintf("%.0f%%", want), hInfo.Step)
	}
	tt.Key(0, myui.KeyLeft)
	settleFrames(tt)
	hAfterLeft, _ := tt.AccessByRole(myui.RoleSplitter, splitResizeHorizLabel[LangEN])
	if hAfterLeft.Now != hInfo.Now || hAfterLeft.Value != hInfo.Value {
		t.Fatalf("horizontal splitter after KeyLeft: now=%v value=%q, want %v / %q",
			hAfterLeft.Now, hAfterLeft.Value, hInfo.Now, hInfo.Value)
	}

	tt.Key(0, myui.KeyHome)
	settleFrames(tt)
	homeRatio := hRatioSig.Peek()
	if homeRatio >= splitDefaultRatio {
		t.Fatalf("expected KeyHome on horizontal splitter to shrink ratio below 0.5, got %v", homeRatio)
	}
	hInfo, _ = tt.AccessByRole(myui.RoleSplitter, splitResizeHorizLabel[LangEN])
	wantHomePct := math.Round(float64(homeRatio) * 100)
	if hInfo.Now != wantHomePct || hInfo.Value != fmt.Sprintf("%.0f%%", wantHomePct) {
		t.Fatalf("horizontal splitter after KeyHome: now=%v value=%q, want %v / %q",
			hInfo.Now, hInfo.Value, wantHomePct, fmt.Sprintf("%.0f%%", wantHomePct))
	}
	if saved := store.LoadAppPrefs().SplitLayout; saved == nil || saved.Root == nil || math.Abs(float64(saved.Root.Ratio-homeRatio)) > 1e-4 {
		t.Fatalf("expected persisted root ratio %v after KeyHome, got %+v", homeRatio, saved)
	}

	tt.Key(0, myui.KeyEnd)
	settleFrames(tt)
	endRatio := hRatioSig.Peek()
	if endRatio <= splitDefaultRatio {
		t.Fatalf("expected KeyEnd on horizontal splitter to expand ratio above 0.5, got %v", endRatio)
	}
	hInfo, _ = tt.AccessByRole(myui.RoleSplitter, splitResizeHorizLabel[LangEN])
	wantEndPct := math.Round(float64(endRatio) * 100)
	if hInfo.Now != wantEndPct || hInfo.Value != fmt.Sprintf("%.0f%%", wantEndPct) {
		t.Fatalf("horizontal splitter after KeyEnd: now=%v value=%q, want %v / %q",
			hInfo.Now, hInfo.Value, wantEndPct, fmt.Sprintf("%.0f%%", wantEndPct))
	}
	if saved := store.LoadAppPrefs().SplitLayout; saved == nil || saved.Root == nil || math.Abs(float64(saved.Root.Ratio-endRatio)) > 1e-4 {
		t.Fatalf("expected persisted root ratio %v after KeyEnd, got %+v", endRatio, saved)
	}

	// Verify vertical splitter Range/Step/Value and Home/End shortcuts.
	subBranch := rootBranch.Second
	vRatioSig := a.splitRatios[subBranch.ID]
	vInfo, ok := tt.AccessByRole(myui.RoleSplitter, splitResizeVertLabel[LangEN])
	if !ok {
		t.Fatalf("vertical splitter not found in accessibility tree")
	}
	if vInfo.Min != 0 || vInfo.Max != 100 || vInfo.Step != 5 || vInfo.Now != 50 || vInfo.Value != "50%" {
		t.Fatalf("unexpected initial vertical splitter semantics: min=%v max=%v step=%v now=%v value=%q",
			vInfo.Min, vInfo.Max, vInfo.Step, vInfo.Now, vInfo.Value)
	}
	tt.Click(splitResizeVertLabel[LangEN])
	settleFrames(tt)
	tt.Key(0, myui.KeyDown)
	settleFrames(tt)
	vAfterDown, _ := tt.AccessByRole(myui.RoleSplitter, splitResizeVertLabel[LangEN])
	if want := vInfo.Now + vInfo.Step; vAfterDown.Now != want || vAfterDown.Value != fmt.Sprintf("%.0f%%", want) {
		t.Fatalf("vertical splitter after KeyDown: now=%v value=%q, want %v / %q (step=%v)",
			vAfterDown.Now, vAfterDown.Value, want, fmt.Sprintf("%.0f%%", want), vInfo.Step)
	}
	tt.Key(0, myui.KeyUp)
	settleFrames(tt)
	vAfterUp, _ := tt.AccessByRole(myui.RoleSplitter, splitResizeVertLabel[LangEN])
	if vAfterUp.Now != vInfo.Now || vAfterUp.Value != vInfo.Value {
		t.Fatalf("vertical splitter after KeyUp: now=%v value=%q, want %v / %q",
			vAfterUp.Now, vAfterUp.Value, vInfo.Now, vInfo.Value)
	}

	tt.Key(0, myui.KeyHome)
	settleFrames(tt)
	if vRatioSig.Peek() >= splitDefaultRatio {
		t.Fatalf("expected KeyHome on vertical splitter to shrink ratio below 0.5, got %v", vRatioSig.Peek())
	}
	tt.Key(0, myui.KeyEnd)
	settleFrames(tt)
	if vRatioSig.Peek() <= splitDefaultRatio {
		t.Fatalf("expected KeyEnd on vertical splitter to expand ratio above 0.5, got %v", vRatioSig.Peek())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected static effects: %v", se)
	}
}

func TestSplitTreeSideInsertSwapLeavesAndDropZone(t *testing.T) {
	s1 := client.SessionKey{HostID: "h1", SessionID: "s1"}
	s2 := client.SessionKey{HostID: "h1", SessionID: "s2"}
	s3 := client.SessionKey{HostID: "h1", SessionID: "s3"}

	root := newSingleSplitRoot("pane-1", s1)

	// Left insert puts new leaf in First.
	leftRoot, ok := splitSplitLeaf(root, "pane-1", client.SplitRow, true, "pane-2", "split-1", s2)
	if !ok || leftRoot.Axis != client.SplitRow || leftRoot.First.ID != "pane-2" || leftRoot.Second.ID != "pane-1" {
		t.Fatalf("unexpected left insert tree: ok=%v root=%+v", ok, leftRoot)
	}

	// Top insert on pane-1 puts pane-3 above pane-1.
	topRoot, ok := splitSplitLeaf(leftRoot, "pane-1", client.SplitCol, true, "pane-3", "split-2", s3)
	if !ok || topRoot.Second.Axis != client.SplitCol || topRoot.Second.First.ID != "pane-3" || topRoot.Second.Second.ID != "pane-1" {
		t.Fatalf("unexpected top insert tree: ok=%v root=%+v", ok, topRoot)
	}
	topRoot.Ratio = 0.35
	topRoot.Second.Ratio = 0.65

	// Swap pane-2 and pane-1 across nested branches; ratios and branch IDs stay intact.
	swapped, ok := splitSwapLeaves(topRoot, "pane-2", "pane-1")
	if !ok {
		t.Fatalf("expected splitSwapLeaves to succeed")
	}
	if swapped.ID != "split-1" || swapped.Ratio != 0.35 || swapped.Second.ID != "split-2" || swapped.Second.Ratio != 0.65 {
		t.Fatalf("expected branch IDs and ratios preserved after swap: %+v", swapped)
	}
	leaves := splitLeaves(swapped)
	if len(leaves) != 3 || leaves[0].ID != "pane-1" || leaves[1].ID != "pane-3" || leaves[2].ID != "pane-2" {
		t.Fatalf("unexpected leaf order after swap: %v, %v, %v", leaves[0].ID, leaves[1].ID, leaves[2].ID)
	}
	if leaves[0].Session == nil || *leaves[0].Session != s1 || leaves[2].Session == nil || *leaves[2].Session != s2 {
		t.Fatalf("expected leaf session bindings to follow swapped panes")
	}

	// Invalid swaps return false.
	if _, ok := splitSwapLeaves(swapped, "pane-1", "pane-1"); ok {
		t.Fatalf("self swap must fail")
	}
	if _, ok := splitSwapLeaves(swapped, "pane-1", "missing"); ok {
		t.Fatalf("swap with missing pane must fail")
	}

	// Drop zone geometry mapping.
	box := myui.Rect{X: 300, Y: 40, W: 800, H: 600}
	cases := []struct {
		name string
		pt   myui.Point
		want splitDropZone
	}{
		{"right", myui.Point{X: 1020, Y: 340}, splitDropRight},
		{"left", myui.Point{X: 360, Y: 340}, splitDropLeft},
		{"bottom", myui.Point{X: 700, Y: 590}, splitDropBottom},
		{"top", myui.Point{X: 700, Y: 80}, splitDropTop},
		{"center tie -> right", myui.Point{X: 700, Y: 340}, splitDropRight},
		{"bottom-right bottom", myui.Point{X: 980, Y: 620}, splitDropBottom},
		{"bottom-right right", myui.Point{X: 1080, Y: 540}, splitDropRight},
	}
	for _, tc := range cases {
		if got := splitDropZoneForPoint(box, tc.pt); got != tc.want {
			t.Errorf("%s: splitDropZoneForPoint(%+v) = %v, want %v", tc.name, tc.pt, got, tc.want)
		}
	}
	if got := splitDropZoneForPoint(myui.Rect{}, myui.Point{X: 10, Y: 10}); got != splitDropNone {
		t.Fatalf("degenerate bounds should return splitDropNone, got %v", got)
	}
}

func TestSplitPaneSidebarDragToSplitPreviewAndDrop(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	wc := newWatchCountingClient(mock)
	hostID := mock.Hosts()[0].ID
	sessions := mock.Sessions(hostID, "")
	if len(sessions) < 3 {
		t.Fatalf("expected at least 3 mock sessions, got %d", len(sessions))
	}
	s1, s2, s3 := sessions[0], sessions[1], sessions[2]
	workspaces := mock.Workspaces(hostID)
	s4, err := mock.CreateSession(context.Background(), hostID, workspaces[0].ID, client.ProviderClaude, "")
	if err != nil {
		t.Fatalf("create 4th session: %v", err)
	}

	a := NewApp(wc, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	a.selectSession(s1.Key(), false)
	waitForUI(t, tt, 2*time.Second, "s1 mounted", func() bool { return a.activeKey.Peek() == s1.Key() })
	settleFrames(tt)

	rowCenter := func(key client.SessionKey) myui.Point {
		el, ok := a.sidebarRows[key]
		if !ok || !el.Valid() {
			t.Fatalf("sidebar row not found for %v", key)
		}
		return el.LayoutBounds().Center()
	}

	// 1. From single pane, drag s2 across all 4 edges to verify preview zones, then drop on right edge.
	pane1Rect := a.splitCards[a.splitPrimaryID].LayoutBounds()
	if pane1Rect.W <= 0 || pane1Rect.H <= 0 {
		t.Fatalf("invalid primary pane rect: %+v", pane1Rect)
	}
	fromS2 := rowCenter(s2.Key())
	tt.Press(fromS2, 0)
	tt.MoveTo(myui.Point{X: fromS2.X + 12, Y: fromS2.Y})
	settleFrames(tt)

	rightPt := myui.Point{X: pane1Rect.X + pane1Rect.W*0.86, Y: pane1Rect.Y + pane1Rect.H*0.50}
	tt.MoveTo(rightPt)
	settleFrames(tt)
	if st := a.splitDrag.Peek(); st.kind != splitDragSidebar || st.zone != splitDropRight || st.targetPaneID != a.splitPrimaryID {
		t.Fatalf("expected right drop preview state, got %+v", st)
	}
	if tt.HasText(splitOpenRightCopy[LangZH]) {
		t.Fatalf("unexpected text badge %q in drop preview overlay", splitOpenRightCopy[LangZH])
	}

	bottomPt := myui.Point{X: pane1Rect.X + pane1Rect.W*0.50, Y: pane1Rect.Y + pane1Rect.H*0.88}
	tt.MoveTo(bottomPt)
	settleFrames(tt)
	if st := a.splitDrag.Peek(); st.zone != splitDropBottom || st.targetPaneID != a.splitPrimaryID {
		t.Fatalf("expected bottom drop preview state, got %+v", st)
	}

	leftPt := myui.Point{X: pane1Rect.X + pane1Rect.W*0.12, Y: pane1Rect.Y + pane1Rect.H*0.50}
	tt.MoveTo(leftPt)
	settleFrames(tt)
	if st := a.splitDrag.Peek(); st.zone != splitDropLeft || st.targetPaneID != a.splitPrimaryID {
		t.Fatalf("expected left drop preview state, got %+v", st)
	}

	topPt := myui.Point{X: pane1Rect.X + pane1Rect.W*0.50, Y: pane1Rect.Y + pane1Rect.H*0.12}
	tt.MoveTo(topPt)
	settleFrames(tt)
	if st := a.splitDrag.Peek(); st.zone != splitDropTop || st.targetPaneID != a.splitPrimaryID {
		t.Fatalf("expected top drop preview state, got %+v", st)
	}

	// Release on right edge -> 2 panes: [s1 | s2].
	tt.MoveTo(rightPt)
	settleFrames(tt)
	tt.Release(rightPt)
	waitForUI(t, tt, 2*time.Second, "s2 opened on right split", func() bool {
		if splitLeafCount(a.splitRoot.Peek()) != 2 {
			return false
		}
		rt := a.splitPanes[a.splitFocusedID.Peek()]
		return rt != nil && rt.ready.Peek() && rt.app.activeKey.Peek() == s2.Key()
	})
	settleFrames(tt)
	if st := a.splitDrag.Peek(); st.kind != splitDragIdle {
		t.Fatalf("expected drag state reset to idle after drop, got %+v", st)
	}
	if a.activeKey.Peek() != s1.Key() {
		t.Fatalf("expected primary pane to keep s1, got %v", a.activeKey.Peek())
	}
	root := a.splitRoot.Peek()
	if root.Axis != client.SplitRow || root.First.ID != a.splitPrimaryID {
		t.Fatalf("expected horizontal split with primary pane on left, got %+v", root)
	}
	pane2ID := root.Second.ID

	// 2. Drag s3 to the bottom edge of pane 2 -> pane 2 splits vertically into [s2 / s3].
	pane2Rect := a.splitCards[pane2ID].LayoutBounds()
	fromS3 := rowCenter(s3.Key())
	tt.Press(fromS3, 0)
	tt.MoveTo(myui.Point{X: fromS3.X + 12, Y: fromS3.Y})
	dropBelow := myui.Point{X: pane2Rect.X + pane2Rect.W*0.50, Y: pane2Rect.Y + pane2Rect.H*0.86}
	tt.MoveTo(dropBelow)
	settleFrames(tt)
	if st := a.splitDrag.Peek(); st.targetPaneID != pane2ID || st.zone != splitDropBottom {
		t.Fatalf("expected bottom drop preview on pane 2, got %+v", st)
	}
	tt.Release(dropBelow)
	waitForUI(t, tt, 2*time.Second, "s3 opened below pane 2", func() bool {
		if splitLeafCount(a.splitRoot.Peek()) != 3 {
			return false
		}
		rt := a.splitPanes[a.splitFocusedID.Peek()]
		return rt != nil && rt.ready.Peek() && rt.app.activeKey.Peek() == s3.Key()
	})
	settleFrames(tt)
	root = a.splitRoot.Peek()
	if root.Second == nil || root.Second.Axis != client.SplitCol || root.Second.First.ID != pane2ID {
		t.Fatalf("expected vertical split on right branch with pane2 above pane3, got %+v", root.Second)
	}

	// 3. Drag s4 to left edge of primary pane -> insertFirst puts s4 to the left of primary pane.
	pane1Rect = a.splitCards[a.splitPrimaryID].LayoutBounds()
	fromS4 := rowCenter(s4.Key())
	dropLeft := myui.Point{X: pane1Rect.X + pane1Rect.W*0.12, Y: pane1Rect.Y + pane1Rect.H*0.50}
	tt.Drag(fromS4, dropLeft)
	waitForUI(t, tt, 2*time.Second, "s4 opened left of pane 1", func() bool {
		if splitLeafCount(a.splitRoot.Peek()) != 4 {
			return false
		}
		rt := a.splitPanes[a.splitFocusedID.Peek()]
		return rt != nil && rt.ready.Peek() && rt.app.activeKey.Peek() == s4.Key()
	})
	settleFrames(tt)
	leaves := splitLeaves(a.splitRoot.Peek())
	if leaves[0].Session == nil || *leaves[0].Session != s4.Key() || leaves[1].ID != a.splitPrimaryID {
		t.Fatalf("expected s4 placed left of primary pane, got leaves=%v", leaves)
	}

	// 4. At 9-pane cap, dragging sidebar session shows no preview and dropping caps at 9 panes with toast.
	for splitLeafCount(a.splitRoot.Peek()) < maxSplitPanes {
		if !a.splitFocusedPane(client.SplitRow) {
			t.Fatalf("failed to fill up to %d panes", maxSplitPanes)
		}
	}
	settleFrames(tt)
	pane1Rect = a.splitCards[a.splitPrimaryID].LayoutBounds()
	fromS2 = rowCenter(s2.Key())
	tt.Press(fromS2, 0)
	tt.MoveTo(myui.Point{X: fromS2.X + 12, Y: fromS2.Y})
	dropCap := myui.Point{X: pane1Rect.X + pane1Rect.W*0.85, Y: pane1Rect.Y + pane1Rect.H*0.50}
	tt.MoveTo(dropCap)
	settleFrames(tt)
	if st := a.splitDrag.Peek(); st.zone != splitDropNone {
		t.Fatalf("expected no drop preview when at 9-pane cap, got %+v", st)
	}
	tt.Release(dropCap)
	settleFrames(tt)
	if got := splitLeafCount(a.splitRoot.Peek()); got != maxSplitPanes {
		t.Fatalf("expected pane count capped at %d, got %d", maxSplitPanes, got)
	}
	if !tt.HasText(splitMaxPanesToast[LangZH]) {
		t.Fatalf("expected %q toast when dropping at 9-pane cap", splitMaxPanesToast[LangZH])
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected static effects: %v", se)
	}
}

func TestSplitPaneHeaderDragSwapPreservesStateAndCancelsCleanly(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	wc := newWatchCountingClient(mock)
	hostID := mock.Hosts()[0].ID
	sessions := mock.Sessions(hostID, "")
	if len(sessions) < 2 {
		t.Fatalf("expected at least 2 mock sessions, got %d", len(sessions))
	}
	s1, s2 := sessions[0], sessions[1]
	store := client.NewPrefsStore(t.TempDir())

	a := NewApp(wc, Options{Lang: LangZH, GetAppPrefs: store.LoadAppPrefs, SetAppPrefs: store.SaveAppPrefs})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	a.selectSession(s1.Key(), false)
	waitForUI(t, tt, 2*time.Second, "s1 mounted", func() bool { return a.activeKey.Peek() == s1.Key() })
	a.openSessionInSplit(s2.Key(), client.SplitRow)
	waitForUI(t, tt, 2*time.Second, "pane 2 ready", func() bool {
		rt := a.splitPanes[a.splitFocusedID.Peek()]
		return splitLeafCount(a.splitRoot.Peek()) == 2 && rt != nil && rt.ready.Peek() && rt.app.activeKey.Peek() == s2.Key()
	})
	pane2ID := a.splitFocusedID.Peek()
	pane2 := a.splitPanes[pane2ID]

	// Add a 3rd pane in new-session draft mode so we verify draft-pane preservation too.
	a.openSessionInSplit(client.SessionKey{}, client.SplitCol)
	waitForUI(t, tt, 2*time.Second, "pane 3 draft ready", func() bool {
		return splitLeafCount(a.splitRoot.Peek()) == 3
	})
	pane3ID := a.splitFocusedID.Peek()
	pane3 := a.splitPanes[pane3ID]
	settleFrames(tt)

	const (
		draft1 = "primary unsent draft"
		draft2 = "secondary unsent draft"
		draft3 = "new-session pane draft"
	)
	a.draft.Set(draft1)
	pane2.app.draft.Set(draft2)
	pane3.app.draft.Set(draft3)
	rootBranchID := a.splitRoot.Peek().ID
	a.splitRatios[rootBranchID].Set(0.62)
	settleFrames(tt)

	// 1. Drag pane 2 header over pane 1 -> shows swap preview -> Escape cancels cleanly without swapping.
	pane2Heading := fmt.Sprintf("2 · %s", displaySessionTitle(a.strPeek(), s2.Title))
	h2Rect, ok := tt.Find(pane2Heading)
	if !ok {
		t.Fatalf("expected heading %q in pane 2 header", pane2Heading)
	}
	pane1Rect := a.splitCards[a.splitPrimaryID].LayoutBounds()

	tt.Press(h2Rect.Center(), 0)
	tt.MoveTo(myui.Point{X: h2Rect.Center().X - 12, Y: h2Rect.Center().Y})
	tt.MoveTo(pane1Rect.Center())
	settleFrames(tt)
	if st := a.splitDrag.Peek(); st.kind != splitDragPane || st.sourcePaneID != pane2ID || st.targetPaneID != a.splitPrimaryID || st.zone != splitDropSwap {
		t.Fatalf("expected swap preview state, got %+v", st)
	}
	tt.Key(0, myui.KeyEscape)
	tt.Release(pane1Rect.Center())
	settleFrames(tt)
	if st := a.splitDrag.Peek(); st.kind != splitDragIdle {
		t.Fatalf("expected drag state idle after Escape, got %+v", st)
	}
	if splitLeaves(a.splitRoot.Peek())[0].ID != a.splitPrimaryID {
		t.Fatalf("Escape cancel must not swap panes")
	}

	// 2. Window blur mid-drag clears drag state cleanly.
	h2Rect, _ = tt.Find(pane2Heading)
	tt.Press(h2Rect.Center(), 0)
	tt.MoveTo(myui.Point{X: h2Rect.Center().X - 12, Y: h2Rect.Center().Y})
	tt.MoveTo(pane1Rect.Center())
	settleFrames(tt)
	if a.splitDrag.Peek().kind != splitDragPane {
		t.Fatalf("expected active pane drag before blur")
	}
	tt.SetWindowActive(false)
	settleFrames(tt)
	if st := a.splitDrag.Peek(); st.kind != splitDragIdle {
		t.Fatalf("expected drag state cleared on window blur, got %+v", st)
	}
	tt.SetWindowActive(true)
	tt.Release(pane1Rect.Center())
	settleFrames(tt)

	// 3. Complete pane 2 -> pane 1 swap by dropping on pane 1.
	h2Rect, _ = tt.Find(pane2Heading)
	pane1Rect = a.splitCards[a.splitPrimaryID].LayoutBounds()
	tt.Press(h2Rect.Center(), 0)
	tt.MoveTo(myui.Point{X: h2Rect.Center().X - 12, Y: h2Rect.Center().Y})
	tt.MoveTo(pane1Rect.Center())
	settleFrames(tt)
	tt.Release(pane1Rect.Center())
	settleFrames(tt)

	leaves := splitLeaves(a.splitRoot.Peek())
	if len(leaves) != 3 || leaves[0].ID != pane2ID || leaves[1].ID != a.splitPrimaryID || leaves[2].ID != pane3ID {
		t.Fatalf("unexpected leaf order after swap: got [%s, %s, %s]", leaves[0].ID, leaves[1].ID, leaves[2].ID)
	}
	if a.activeKey.Peek() != s1.Key() || a.draft.Peek() != draft1 {
		t.Fatalf("primary pane state altered after swap: key=%v draft=%q", a.activeKey.Peek(), a.draft.Peek())
	}
	if pane2.app.activeKey.Peek() != s2.Key() || pane2.app.draft.Peek() != draft2 {
		t.Fatalf("pane 2 state altered after swap: key=%v draft=%q", pane2.app.activeKey.Peek(), pane2.app.draft.Peek())
	}
	if pane3.app.activeKey.Peek().SessionID != "" || pane3.app.draft.Peek() != draft3 {
		t.Fatalf("pane 3 draft state altered after swap: key=%v draft=%q", pane3.app.activeKey.Peek(), pane3.app.draft.Peek())
	}
	if got := a.splitRatios[rootBranchID].Peek(); math.Abs(float64(got-0.62)) > 1e-4 {
		t.Fatalf("expected root ratio 0.62 preserved after swap, got %v", got)
	}
	if a.splitFocusedID.Peek() != pane2ID {
		t.Fatalf("expected focus to follow dragged pane %q, got %q", pane2ID, a.splitFocusedID.Peek())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected static effects: %v", se)
	}
}

func TestSplitPaneDividerPointerDragHorizontalAndVertical(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	wc := newWatchCountingClient(mock)
	hostID := mock.Hosts()[0].ID
	sessions := mock.Sessions(hostID, "")
	if len(sessions) < 3 {
		t.Fatalf("expected at least 3 mock sessions, got %d", len(sessions))
	}
	s1, s2, s3 := sessions[0], sessions[1], sessions[2]
	store := client.NewPrefsStore(t.TempDir())

	a := NewApp(wc, Options{Lang: LangEN, GetAppPrefs: store.LoadAppPrefs, SetAppPrefs: store.SaveAppPrefs})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	a.selectSession(s1.Key(), false)
	waitForUI(t, tt, 2*time.Second, "s1 mounted", func() bool { return a.activeKey.Peek() == s1.Key() })
	a.openSessionInSplit(s2.Key(), client.SplitRow)
	a.openSessionInSplit(s3.Key(), client.SplitCol)
	waitForUI(t, tt, 2*time.Second, "3 panes ready", func() bool {
		return splitLeafCount(a.splitRoot.Peek()) == 3 && a.focusedConversationPeek().activeKey.Peek() == s3.Key()
	})
	settleFrames(tt)

	rootBranch := a.splitRoot.Peek()
	hRatio := a.splitRatios[rootBranch.ID]
	vRatio := a.splitRatios[rootBranch.Second.ID]

	// Drag horizontal divider right -> ratio increases above 0.5 and persists.
	hRect, ok := tt.Find(splitResizeHorizLabel[LangEN])
	if !ok {
		t.Fatalf("horizontal splitter not found")
	}
	hCenter := hRect.Center()
	tt.Drag(hCenter, myui.Point{X: hCenter.X + 90, Y: hCenter.Y})
	settleFrames(tt)
	if got := hRatio.Peek(); got <= splitDefaultRatio {
		t.Fatalf("expected horizontal divider drag right to increase ratio > 0.5, got %v", got)
	}
	if saved := store.LoadAppPrefs().SplitLayout; saved == nil || math.Abs(float64(saved.Root.Ratio-hRatio.Peek())) > 1e-4 {
		t.Fatalf("expected persisted horizontal ratio %v, got %+v", hRatio.Peek(), saved)
	}

	// Drag vertical divider down -> ratio increases above 0.5 and persists.
	vRect, ok := tt.Find(splitResizeVertLabel[LangEN])
	if !ok {
		t.Fatalf("vertical splitter not found")
	}
	vCenter := vRect.Center()
	tt.Drag(vCenter, myui.Point{X: vCenter.X, Y: vCenter.Y + 70})
	settleFrames(tt)
	if got := vRatio.Peek(); got <= splitDefaultRatio {
		t.Fatalf("expected vertical divider drag down to increase ratio > 0.5, got %v", got)
	}
	if saved := store.LoadAppPrefs().SplitLayout; saved == nil || saved.Root.Second == nil || math.Abs(float64(saved.Root.Second.Ratio-vRatio.Peek())) > 1e-4 {
		t.Fatalf("expected persisted vertical ratio %v, got %+v", vRatio.Peek(), saved)
	}

	// Drag vertical divider up -> ratio decreases below 0.5.
	vRect, _ = tt.Find(splitResizeVertLabel[LangEN])
	vCenter = vRect.Center()
	tt.Drag(vCenter, myui.Point{X: vCenter.X, Y: vCenter.Y - 140})
	settleFrames(tt)
	if got := vRatio.Peek(); got >= splitDefaultRatio {
		t.Fatalf("expected vertical divider drag up to decrease ratio < 0.5, got %v", got)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected static effects: %v", se)
	}
}

func TestSplitPaneSidebarNewSessionInFocusedPaneAndFirstMessage(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	wc := newWatchCountingClient(mock)
	hostID := mock.Hosts()[0].ID
	sessions := mock.Sessions(hostID, "")
	if len(sessions) < 2 {
		t.Fatalf("expected at least 2 mock sessions, got %d", len(sessions))
	}
	s1, s2 := sessions[0], sessions[1]

	a := NewApp(wc, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	a.selectSession(s1.Key(), false)
	waitForUI(t, tt, 2*time.Second, "s1 mounted", func() bool { return a.activeKey.Peek() == s1.Key() })
	a.openSessionInSplit(s2.Key(), client.SplitRow)
	waitForUI(t, tt, 2*time.Second, "pane 2 mounted with s2", func() bool {
		rt := a.splitPanes[a.splitFocusedID.Peek()]
		return splitLeafCount(a.splitRoot.Peek()) == 2 && rt != nil && rt.ready.Peek() && rt.app.activeKey.Peek() == s2.Key()
	})
	pane2ID := a.splitFocusedID.Peek()
	pane2 := a.splitPanes[pane2ID]
	settleFrames(tt)

	// 1. Click pane 2 to activate it, then click sidebar "新建会话" -> draft opens in pane 2; pane 1 keeps s1.
	a.activateSplitPane(a.splitPrimaryID)
	settleFrames(tt)
	pane2Rect := a.splitCards[pane2ID].LayoutBounds()
	tt.ClickAt(myui.Point{X: pane2Rect.X + pane2Rect.W*0.5, Y: pane2Rect.Y + pane2Rect.H*0.5})
	settleFrames(tt)
	if a.splitFocusedID.Peek() != pane2ID {
		t.Fatalf("clicking pane 2 should activate pane 2, got %q", a.splitFocusedID.Peek())
	}
	tt.Click(sideNewChat[LangZH])
	settleFrames(tt)
	if pane2.app.activeKey.Peek().SessionID != "" {
		t.Fatalf("expected pane 2 to open new-session draft, got %v", pane2.app.activeKey.Peek())
	}
	if a.activeKey.Peek() != s1.Key() {
		t.Fatalf("expected pane 1 to stay on s1, got %v", a.activeKey.Peek())
	}

	// Send first message from pane 2's draft -> new session stays in pane 2, pane 1 keeps s1.
	const msg2 = "hello from focused pane 2"
	pane2.app.draft.Set(msg2)
	settleFrames(tt)
	pane2.app.sendMessage()
	waitForUI(t, tt, 3*time.Second, "new session created and mounted in pane 2", func() bool {
		k := pane2.app.activeKey.Peek()
		return k.SessionID != "" && k != s1.Key() && k != s2.Key() && len(pane2.app.rows.Peek()) > 0
	})
	settleFrames(tt)
	created2 := pane2.app.activeKey.Peek()
	if a.activeKey.Peek() != s1.Key() {
		t.Fatalf("sending first message in pane 2 disturbed pane 1: got %v, want %v", a.activeKey.Peek(), s1.Key())
	}
	if pane2.sessionKey != created2 {
		t.Fatalf("expected pane 2 runtime bound to %v, got %v", created2, pane2.sessionKey)
	}
	if _, ok := findSessionInList(a.sessionsByH.Peek()[created2.HostID], created2.SessionID); !ok {
		t.Fatalf("expected newly created session %v in sidebar directory", created2)
	}

	// 2. Click pane 1 to activate it, then click sidebar "新建会话" -> draft opens in pane 1; pane 2 keeps created2.
	pane1Rect := a.splitCards[a.splitPrimaryID].LayoutBounds()
	tt.ClickAt(myui.Point{X: pane1Rect.X + pane1Rect.W*0.5, Y: pane1Rect.Y + pane1Rect.H*0.5})
	settleFrames(tt)
	if a.splitFocusedID.Peek() != a.splitPrimaryID {
		t.Fatalf("clicking pane 1 should activate pane 1, got %q", a.splitFocusedID.Peek())
	}
	tt.Click(sideNewChat[LangZH])
	settleFrames(tt)
	if a.activeKey.Peek().SessionID != "" {
		t.Fatalf("expected pane 1 to open new-session draft, got %v", a.activeKey.Peek())
	}
	if pane2.app.activeKey.Peek() != created2 {
		t.Fatalf("expected pane 2 to stay on %v, got %v", created2, pane2.app.activeKey.Peek())
	}

	// Send first message from pane 1's draft -> new session stays in pane 1, pane 2 keeps created2.
	const msg1 = "hello from focused pane 1"
	a.draft.Set(msg1)
	settleFrames(tt)
	a.sendMessage()
	waitForUI(t, tt, 3*time.Second, "new session created and mounted in pane 1", func() bool {
		k := a.activeKey.Peek()
		return k.SessionID != "" && k != s1.Key() && k != s2.Key() && k != created2 && len(a.rows.Peek()) > 0
	})
	settleFrames(tt)
	created1 := a.activeKey.Peek()
	if pane2.app.activeKey.Peek() != created2 {
		t.Fatalf("sending first message in pane 1 disturbed pane 2: got %v, want %v", pane2.app.activeKey.Peek(), created2)
	}

	// 3. Activate pane 2 and click project header '+' button -> opens draft in pane 2 without disturbing pane 1.
	a.activateSplitPane(pane2ID)
	settleFrames(tt)
	workspaces := mock.Workspaces(hostID)
	if len(workspaces) > 0 {
		projPlusLabel := a.strPeek().NewSession + " · " + workspaces[0].Name
		if _, ok := tt.Find(projPlusLabel); ok {
			tt.Click(projPlusLabel)
			settleFrames(tt)
			if pane2.app.activeKey.Peek().SessionID != "" || pane2.app.draftWorkspaceID.Peek() != workspaces[0].ID {
				t.Fatalf("expected project '+' to open draft for %q in pane 2, got key=%v ws=%q", workspaces[0].ID, pane2.app.activeKey.Peek(), pane2.app.draftWorkspaceID.Peek())
			}
			if a.activeKey.Peek() != created1 {
				t.Fatalf("expected project '+' in pane 2 not to disturb pane 1 (%v), got %v", created1, a.activeKey.Peek())
			}
		}
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected static effects: %v", se)
	}
}

func TestSplitPaneSecondaryNewSessionDraftRetentionAndRecovery(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	wc := newWatchCountingClient(mock)
	hosts := mock.Hosts()
	if len(hosts) < 2 {
		t.Fatalf("expected at least 2 mock hosts, got %d", len(hosts))
	}
	localHost, remoteHost := hosts[0].ID, hosts[1].ID
	localWS := mock.Workspaces(localHost)
	remoteWS := mock.Workspaces(remoteHost)
	if len(localWS) < 2 || len(remoteWS) < 1 {
		t.Fatalf("expected >=2 local workspaces and >=1 remote workspace, got %d and %d", len(localWS), len(remoteWS))
	}
	sessions := mock.Sessions(localHost, "")
	if len(sessions) < 2 {
		t.Fatalf("expected at least 2 mock sessions, got %d", len(sessions))
	}
	s1, s2 := sessions[0], sessions[1]

	a := NewApp(wc, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	a.selectSession(s1.Key(), false)
	waitForUI(t, tt, 2*time.Second, "s1 mounted", func() bool { return a.activeKey.Peek() == s1.Key() })
	a.openSessionInSplit(s2.Key(), client.SplitRow)
	waitForUI(t, tt, 2*time.Second, "pane 2 mounted with s2", func() bool {
		rt := a.splitPanes[a.splitFocusedID.Peek()]
		return splitLeafCount(a.splitRoot.Peek()) == 2 && rt != nil && rt.ready.Peek() && rt.app.activeKey.Peek() == s2.Key()
	})
	pane2ID := a.splitFocusedID.Peek()
	pane2 := a.splitPanes[pane2ID]
	settleFrames(tt)

	// Give pane 1 its own distinct draft for localHost, then return pane 1 to s1 so we verify pane isolation.
	a.activateSplitPane(a.splitPrimaryID)
	settleFrames(tt)
	a.createSession(localHost, localWS[0].ID, false)
	a.draft.Set("pane 1 private draft")
	a.selectSession(s1.Key(), false)
	waitForUI(t, tt, 2*time.Second, "pane 1 back on s1", func() bool { return a.activeKey.Peek() == s1.Key() })
	settleFrames(tt)

	// 1. Activate pane 2, click sidebar "新建对话", populate text/attachments/chats/quotes/location,
	//    then click sidebar "新建对话" repeatedly -> all draft state and target must survive intact.
	a.activateSplitPane(pane2ID)
	settleFrames(tt)
	tt.Click(sideNewChat[LangZH])
	settleFrames(tt)

	const (
		localText = "hello from focused pane 2"
		wtPath    = "/tmp/pane2-wt"
	)
	att := []protocol.Attachment{{Name: "note.txt", MIME: protocol.FileMIME, Data: []byte("abc")}}
	chats := []chatMention{{key: s2.Key(), token: "@s2"}}
	quotes := []quoteItem{{id: 1, text: "quoted snippet"}}
	pane2.app.draftWorkspaceID.Set(localWS[0].ID)
	pane2.app.draftLocation.Set(client.SessionLocation{WorktreePath: wtPath})
	pane2.app.draft.Set(localText)
	pane2.app.compose.setFiles(att, []string{"/tmp/note.txt"})
	pane2.app.compose.chats.Set(chats)
	pane2.app.compose.setQuotes(quotes)
	settleFrames(tt)

	assertPane2LocalDraft := func(stage, wantWS string, wantLoc client.SessionLocation) {
		t.Helper()
		if pane2.app.activeKey.Peek().SessionID != "" {
			t.Fatalf("%s: expected pane 2 in draft mode, got %v", stage, pane2.app.activeKey.Peek())
		}
		if got := pane2.app.draft.Peek(); got != localText {
			t.Fatalf("%s: draft text = %q, want %q", stage, got, localText)
		}
		if files := pane2.app.compose.files.Peek(); len(files) != 1 || files[0].Name != "note.txt" {
			t.Fatalf("%s: attachments = %+v, want note.txt", stage, files)
		}
		if gotChats := pane2.app.compose.chats.Peek(); len(gotChats) != 1 || gotChats[0].token != "@s2" {
			t.Fatalf("%s: chats = %+v, want @s2", stage, gotChats)
		}
		if gotQuotes := pane2.app.compose.quotes.Peek(); len(gotQuotes) != 1 || gotQuotes[0].text != "quoted snippet" {
			t.Fatalf("%s: quotes = %+v, want quoted snippet", stage, gotQuotes)
		}
		if gotHost := pane2.app.activeHost.Peek(); gotHost != localHost {
			t.Fatalf("%s: activeHost = %q, want %q", stage, gotHost, localHost)
		}
		if gotWS := pane2.app.draftWorkspaceID.Peek(); gotWS != wantWS {
			t.Fatalf("%s: workspace = %q, want %q", stage, gotWS, wantWS)
		}
		if gotLoc := pane2.app.draftLocation.Peek(); gotLoc != wantLoc {
			t.Fatalf("%s: location = %+v, want %+v", stage, gotLoc, wantLoc)
		}
		if a.activeKey.Peek() != s1.Key() {
			t.Fatalf("%s: pane 1 disturbed: got %v, want %v", stage, a.activeKey.Peek(), s1.Key())
		}
	}

	// Repeated click on sidebar "新建对话".
	tt.Click(sideNewChat[LangZH])
	settleFrames(tt)
	assertPane2LocalDraft("repeated sidebar new chat", localWS[0].ID, client.SessionLocation{WorktreePath: wtPath})

	// Same project '+' keeps text, attachments, quotes, and custom location.
	a.createSessionInFocusedPane(localHost, localWS[0].ID, false)
	settleFrames(tt)
	assertPane2LocalDraft("same project '+'", localWS[0].ID, client.SessionLocation{WorktreePath: wtPath})

	// Different project '+' retargets workspace while keeping host's unsent draft.
	a.createSessionInFocusedPane(localHost, localWS[1].ID, false)
	settleFrames(tt)
	assertPane2LocalDraft("other project '+'", localWS[1].ID, pane2.app.defaultLocationForWorkspace(localHost, localWS[1].ID))

	// No-project entry retargets to NoProject while keeping unsent draft; repeated no-project click keeps it too.
	a.draftWithoutProjectInFocusedPane(localHost, false)
	settleFrames(tt)
	assertPane2LocalDraft("no-project entry", "", client.SessionLocation{NoProject: true})
	a.draftWithoutProjectInFocusedPane(localHost, false)
	settleFrames(tt)
	assertPane2LocalDraft("repeated no-project entry", "", client.SessionLocation{NoProject: true})

	// 2. Switching pane 2 to a different host saves localHost draft under localHost and opens a separate remoteHost draft.
	a.createSessionInFocusedPane(remoteHost, remoteWS[0].ID, false)
	settleFrames(tt)
	if pane2.app.activeHost.Peek() != remoteHost || pane2.app.draft.Peek() != "" || len(pane2.app.compose.files.Peek()) != 0 {
		t.Fatalf("remote host draft leaked local draft: host=%q text=%q files=%d", pane2.app.activeHost.Peek(), pane2.app.draft.Peek(), len(pane2.app.compose.files.Peek()))
	}
	const remoteText = "remote host draft in pane 2"
	pane2.app.draft.Set(remoteText)
	settleFrames(tt)

	// Return pane 2 to localHost (generic entry restores its saved no-project target + content).
	a.createSessionInFocusedPane(localHost, "", false)
	settleFrames(tt)
	assertPane2LocalDraft("return to localHost after remoteHost", "", client.SessionLocation{NoProject: true})

	// Switch pane 2 back to remoteHost -> remote draft is still preserved.
	a.createSessionInFocusedPane(remoteHost, "", false)
	settleFrames(tt)
	if pane2.app.activeHost.Peek() != remoteHost || pane2.app.draft.Peek() != remoteText {
		t.Fatalf("expected remote host draft restored as %q, got host=%q text=%q", remoteText, pane2.app.activeHost.Peek(), pane2.app.draft.Peek())
	}

	// 3. Switch pane 2 from draft to existing session s2, then back via sidebar "新建对话" -> restores pane 2's kept local draft.
	a.createSessionInFocusedPane(localHost, localWS[0].ID, false)
	settleFrames(tt)
	a.selectSessionInFocusedPane(s2.Key(), false)
	waitForUI(t, tt, 2*time.Second, "pane 2 switched to s2", func() bool { return pane2.app.activeKey.Peek() == s2.Key() })
	settleFrames(tt)
	tt.Click(sideNewChat[LangZH])
	settleFrames(tt)
	assertPane2LocalDraft("restore after visiting s2", localWS[0].ID, pane2.app.defaultLocationForWorkspace(localHost, localWS[0].ID))

	// Pane 1's kept draft for localHost must remain untouched by pane 2's edits.
	if got := a.homeDrafts[localHost]; got == nil || got.text != "pane 1 private draft" {
		t.Fatalf("pane 1 homeDraft disturbed by pane 2: got %+v", got)
	}

	// 4. Send the first message from pane 2 -> new session mounts in pane 2, pane 1 keeps s1,
	//    and clicking "新建对话" again does NOT resurrect the sent draft content.
	pane2.app.sendMessage()
	waitForUI(t, tt, 3*time.Second, "new session mounted in pane 2", func() bool {
		k := pane2.app.activeKey.Peek()
		return k.SessionID != "" && k != s1.Key() && k != s2.Key() && len(pane2.app.rows.Peek()) > 0
	})
	settleFrames(tt)
	if a.activeKey.Peek() != s1.Key() {
		t.Fatalf("sending in pane 2 disturbed pane 1: got %v, want %v", a.activeKey.Peek(), s1.Key())
	}
	tt.Click(sideNewChat[LangZH])
	settleFrames(tt)
	if pane2.app.activeKey.Peek().SessionID != "" {
		t.Fatalf("expected fresh draft in pane 2 after sending, got %v", pane2.app.activeKey.Peek())
	}
	if pane2.app.draft.Peek() != "" || len(pane2.app.compose.files.Peek()) != 0 || len(pane2.app.compose.chats.Peek()) != 0 || len(pane2.app.compose.quotes.Peek()) != 0 {
		t.Fatalf("sent draft content resurrected in pane 2: text=%q files=%d chats=%d quotes=%d",
			pane2.app.draft.Peek(), len(pane2.app.compose.files.Peek()), len(pane2.app.compose.chats.Peek()), len(pane2.app.compose.quotes.Peek()))
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected static effects: %v", se)
	}
}

type gatedAddWorkspaceClient struct {
	*watchCountingClient
	mu      sync.Mutex
	started chan struct{}
	release chan struct{}
}

func (c *gatedAddWorkspaceClient) AddWorkspace(ctx context.Context, hostID, name, rootPath string) (client.Workspace, error) {
	c.mu.Lock()
	started, release := c.started, c.release
	c.mu.Unlock()
	if started != nil {
		select {
		case <-started:
		default:
			close(started)
		}
	}
	if release != nil {
		<-release
	}
	return c.watchCountingClient.AddWorkspace(ctx, hostID, name, rootPath)
}

func TestSplitPaneSecondaryNewSessionProjectPickerRouting(t *testing.T) {
	// 1. Local host with zero projects: pane-2 clicks sidebar "新建对话", adds project via picker,
	//    draft binds to new project in pane-2, pane-1 keeps s1, and first message stays in pane-2.
	t.Run("local sync add keeps target on secondary pane", func(t *testing.T) {
		mock := client.NewMockClient(client.MockOptions{})
		wc := newWatchCountingClient(mock)
		hostID := mock.Hosts()[0].ID
		sessions := mock.Sessions(hostID, "")
		if len(sessions) < 2 {
			t.Fatalf("expected at least 2 mock sessions, got %d", len(sessions))
		}
		s1, s2 := sessions[0], sessions[1]

		a := NewApp(wc, Options{Lang: LangZH})
		tt := newUITester(t, a.View, 1400, 840)
		defer tt.Close()
		settleFrames(tt)

		a.selectSession(s1.Key(), false)
		waitForUI(t, tt, 2*time.Second, "s1 mounted", func() bool { return a.activeKey.Peek() == s1.Key() })
		a.openSessionInSplit(s2.Key(), client.SplitRow)
		waitForUI(t, tt, 2*time.Second, "pane 2 mounted", func() bool {
			rt := a.splitPanes[a.splitFocusedID.Peek()]
			return splitLeafCount(a.splitRoot.Peek()) == 2 && rt != nil && rt.ready.Peek() && rt.app.activeKey.Peek() == s2.Key()
		})
		pane2ID := a.splitFocusedID.Peek()
		pane2 := a.splitPanes[pane2ID]

		for _, ws := range mock.Workspaces(hostID) {
			if err := mock.RemoveWorkspace(context.Background(), hostID, ws.ID); err != nil {
				t.Fatalf("RemoveWorkspace(%q): %v", ws.ID, err)
			}
		}
		a.refreshDirectory()
		waitForUI(t, tt, 2*time.Second, "workspaces cleared", func() bool {
			return len(a.workspacesByH.Peek()[hostID]) == 0
		})
		settleFrames(tt)

		a.activateSplitPane(pane2ID)
		settleFrames(tt)
		tt.Click(sideNewChat[LangZH])
		settleFrames(tt)

		if !a.paletteOpen.Peek() || a.paletteMode.Peek() != 1 || a.pickerHostID.Peek() != hostID || !a.pickerAutoSession {
			t.Fatalf("expected project picker open on shell for %q with autoSession: open=%v mode=%d host=%q auto=%v",
				hostID, a.paletteOpen.Peek(), a.paletteMode.Peek(), a.pickerHostID.Peek(), a.pickerAutoSession)
		}

		// Simulate project picker selection -> addWorkspacePath.
		newDir := t.TempDir()
		a.paletteOpen.Set(false)
		a.addWorkspacePath(hostID, newDir, a.pickerAutoSession, a.pickerPushMobile)
		settleFrames(tt)

		addedWS := a.workspacesByH.Peek()[hostID]
		if len(addedWS) != 1 {
			t.Fatalf("expected 1 newly added workspace, got %+v", addedWS)
		}
		if a.activeKey.Peek() != s1.Key() {
			t.Fatalf("pane 1 session overwritten after project add: got %v, want %v", a.activeKey.Peek(), s1.Key())
		}
		if pane2.app.activeKey.Peek().SessionID != "" || pane2.app.draftWorkspaceID.Peek() != addedWS[0].ID {
			t.Fatalf("expected pane 2 draft bound to %q, got key=%v ws=%q", addedWS[0].ID, pane2.app.activeKey.Peek(), pane2.app.draftWorkspaceID.Peek())
		}
		if a.splitFocusedID.Peek() != pane2ID {
			t.Fatalf("expected focus to remain on %q, got %q", pane2ID, a.splitFocusedID.Peek())
		}

		// First message stays in pane 2 and leaves pane 1 untouched.
		pane2.app.draft.Set("first message after adding project in pane 2")
		settleFrames(tt)
		pane2.app.sendMessage()
		waitForUI(t, tt, 3*time.Second, "new session in pane 2", func() bool {
			k := pane2.app.activeKey.Peek()
			return k.SessionID != "" && k != s1.Key() && k != s2.Key() && len(pane2.app.rows.Peek()) > 0
		})
		settleFrames(tt)
		if a.activeKey.Peek() != s1.Key() {
			t.Fatalf("sending first message in pane 2 disturbed pane 1: got %v, want %v", a.activeKey.Peek(), s1.Key())
		}
		if gotWS := pane2.app.activeSess.Peek().WorkspaceID; gotWS != addedWS[0].ID {
			t.Fatalf("new session workspace = %q, want %q", gotWS, addedWS[0].ID)
		}

		if u := tt.Untracked(); len(u) > 0 {
			t.Fatalf("unexpected untracked signal reads: %v", u)
		}
		if se := tt.StaticEffects(); len(se) > 0 {
			t.Fatalf("unexpected static effects: %v", se)
		}
	})

	// 2. Remote host async AddWorkspace:
	//    (a) completes normally -> opens draft in pane-2, pane-1 untouched;
	//    (b) pane-2 closed while async add in flight -> must not overwrite pane-1;
	//    (c) pane-2 switched to another session while async add in flight -> must not overwrite pane-2 or pane-1.
	for _, tc := range []struct {
		name      string
		midFlight func(a *App, tt *myui.Tester, pane2ID string, other client.SessionKey)
		verify    func(t *testing.T, a *App, pane2 *splitPaneRuntime, s1, other client.SessionKey, addedWSID string)
	}{
		{
			name: "remote async completes on originating secondary pane",
			verify: func(t *testing.T, a *App, pane2 *splitPaneRuntime, s1, _ client.SessionKey, addedWSID string) {
				if a.activeKey.Peek() != s1 {
					t.Fatalf("pane 1 disturbed: got %v, want %v", a.activeKey.Peek(), s1)
				}
				if pane2.app.activeKey.Peek().SessionID != "" || pane2.app.draftWorkspaceID.Peek() != addedWSID {
					t.Fatalf("expected pane 2 draft bound to %q, got key=%v ws=%q", addedWSID, pane2.app.activeKey.Peek(), pane2.app.draftWorkspaceID.Peek())
				}
			},
		},
		{
			name: "remote async does not overwrite primary pane if secondary pane closes",
			midFlight: func(a *App, tt *myui.Tester, pane2ID string, _ client.SessionKey) {
				a.closeSplitPane(pane2ID)
				settleFrames(tt)
			},
			verify: func(t *testing.T, a *App, _ *splitPaneRuntime, s1, _ client.SessionKey, _ string) {
				if a.activeKey.Peek() != s1 {
					t.Fatalf("closing pane 2 mid-add overwrote pane 1: got %v, want %v", a.activeKey.Peek(), s1)
				}
			},
		},
		{
			name: "remote async does not overwrite secondary pane if it switched sessions",
			midFlight: func(a *App, tt *myui.Tester, pane2ID string, other client.SessionKey) {
				a.activateSplitPane(pane2ID)
				a.selectSessionInFocusedPane(other, false)
				waitForUI(t, tt, 2*time.Second, "pane 2 switched to other session", func() bool {
					return a.splitPanes[pane2ID].app.activeKey.Peek() == other
				})
				settleFrames(tt)
			},
			verify: func(t *testing.T, a *App, pane2 *splitPaneRuntime, s1, other client.SessionKey, _ string) {
				if a.activeKey.Peek() != s1 {
					t.Fatalf("pane 1 disturbed: got %v, want %v", a.activeKey.Peek(), s1)
				}
				if pane2.app.activeKey.Peek() != other {
					t.Fatalf("pane 2 switched session overwritten: got %v, want %v", pane2.app.activeKey.Peek(), other)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock := client.NewMockClient(client.MockOptions{})
			gc := &gatedAddWorkspaceClient{
				watchCountingClient: newWatchCountingClient(mock),
				started:             make(chan struct{}),
				release:             make(chan struct{}),
			}
			hosts := mock.Hosts()
			if len(hosts) < 2 {
				t.Fatalf("expected >=2 mock hosts")
			}
			localHost, remoteHost := hosts[0].ID, hosts[1].ID
			localSessions := mock.Sessions(localHost, "")
			remoteSessions := mock.Sessions(remoteHost, "")
			if len(localSessions) < 2 || len(remoteSessions) < 1 {
				t.Fatalf("expected local and remote mock sessions")
			}
			s1, otherLocal, sRemote := localSessions[0], localSessions[1], remoteSessions[0]

			a := NewApp(gc, Options{Lang: LangZH})
			tt := newUITester(t, a.View, 1400, 840)
			defer tt.Close()
			settleFrames(tt)

			a.selectSession(s1.Key(), false)
			waitForUI(t, tt, 2*time.Second, "s1 mounted", func() bool { return a.activeKey.Peek() == s1.Key() })
			a.openSessionInSplit(sRemote.Key(), client.SplitRow)
			waitForUI(t, tt, 2*time.Second, "pane 2 mounted remote session", func() bool {
				rt := a.splitPanes[a.splitFocusedID.Peek()]
				return splitLeafCount(a.splitRoot.Peek()) == 2 && rt != nil && rt.ready.Peek() && rt.app.activeKey.Peek() == sRemote.Key()
			})
			pane2ID := a.splitFocusedID.Peek()
			pane2 := a.splitPanes[pane2ID]

			for _, ws := range mock.Workspaces(remoteHost) {
				if err := mock.RemoveWorkspace(context.Background(), remoteHost, ws.ID); err != nil {
					t.Fatalf("RemoveWorkspace(%q): %v", ws.ID, err)
				}
			}
			a.refreshDirectory()
			waitForUI(t, tt, 2*time.Second, "remote workspaces cleared", func() bool {
				return len(a.workspacesByH.Peek()[remoteHost]) == 0
			})
			settleFrames(tt)

			a.activateSplitPane(pane2ID)
			settleFrames(tt)
			tt.Click(sideNewChat[LangZH])
			settleFrames(tt)

			if !a.paletteOpen.Peek() || a.pickerHostID.Peek() != remoteHost || !a.pickerAutoSession {
				t.Fatalf("expected remote project picker open for %q, got open=%v host=%q auto=%v",
					remoteHost, a.paletteOpen.Peek(), a.pickerHostID.Peek(), a.pickerAutoSession)
			}

			a.paletteOpen.Set(false)
			a.addWorkspacePath(remoteHost, "/srv/new-remote-repo", a.pickerAutoSession, a.pickerPushMobile)
			select {
			case <-gc.started:
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for async AddWorkspace to start")
			}

			if tc.midFlight != nil {
				tc.midFlight(a, tt, pane2ID, otherLocal.Key())
			}

			close(gc.release)
			waitForUI(t, tt, 2*time.Second, "remote workspace added", func() bool {
				return len(a.workspacesByH.Peek()[remoteHost]) == 1
			})
			settleFrames(tt)

			addedWSID := a.workspacesByH.Peek()[remoteHost][0].ID
			tc.verify(t, a, pane2, s1.Key(), otherLocal.Key(), addedWSID)

			if u := tt.Untracked(); len(u) > 0 {
				t.Fatalf("unexpected untracked signal reads: %v", u)
			}
			if se := tt.StaticEffects(); len(se) > 0 {
				t.Fatalf("unexpected static effects: %v", se)
			}
		})
	}
}

func TestSplitPaneHeaderOmitsIdleAgentBadgeAndKeepsStatusBadges(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	wc := newWatchCountingClient(mock)
	hostID := mock.Hosts()[0].ID
	workspaces := mock.Workspaces(hostID)
	if len(workspaces) == 0 {
		t.Fatal("expected at least 1 mock workspace")
	}
	wsID := workspaces[0].ID
	sCodex, err := mock.CreateSession(context.Background(), hostID, wsID, client.ProviderCodex, "gpt-5-codex")
	if err != nil {
		t.Fatalf("create codex session: %v", err)
	}
	sClaude, err := mock.CreateSession(context.Background(), hostID, wsID, client.ProviderClaude, "claude-sonnet-4")
	if err != nil {
		t.Fatalf("create claude session: %v", err)
	}

	a := NewApp(wc, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1360, 820)
	defer tt.Close()
	settleFrames(tt)

	a.selectSession(sCodex.Key(), false)
	waitForUI(t, tt, 2*time.Second, "codex session mounted", func() bool {
		return a.activeKey.Peek() == sCodex.Key()
	})
	a.openSessionInSplit(sClaude.Key(), client.SplitRow)
	waitForUI(t, tt, 2*time.Second, "claude pane mounted", func() bool {
		rt := a.splitPanes[a.splitFocusedID.Peek()]
		return splitLeafCount(a.splitRoot.Peek()) == 2 && rt != nil && rt.ready.Peek() && rt.app.activeKey.Peek() == sClaude.Key()
	})
	pane2ID := a.splitFocusedID.Peek()
	pane2 := a.splitPanes[pane2ID]

	sess1 := a.activeSess.Peek()
	sess1.Title = "排查分屏窗格标题被冗余标签挤压的长标题会话"
	a.setActiveSession(sess1)
	sess2 := pane2.app.activeSess.Peek()
	sess2.Title = "核对窄窗格标题完整空间展示的长标题会话"
	pane2.app.setActiveSession(sess2)
	settleFrames(tt)

	// Idle panes must not render provider name pills ("Codex" / "Claude") in the 36px header bar.
	headerBottom := a.splitCards[a.splitPrimaryID].LayoutBounds().Y + 40
	for _, label := range []string{providerDisplayName(client.ProviderCodex), providerDisplayName(client.ProviderClaude)} {
		for _, node := range tt.AccessAll() {
			if node.Name == label && node.Bounds.W > 0 && node.Bounds.Y < headerBottom {
				t.Fatalf("unexpected idle agent badge %q inside split pane header at %+v (headerBottom=%.1f)", label, node.Bounds, headerBottom)
			}
		}
	}

	// Narrowing the window keeps both headings inside their headers with reclaimed width.
	tt.Resize(980, 760)
	settleFrames(tt)
	h1Text := fmt.Sprintf("1 · %s", a.activeSess.Peek().Title)
	h1Rect, ok := tt.Find(h1Text)
	if !ok {
		t.Fatalf("expected primary heading %q in narrowed split view", h1Text)
	}
	pane1Rect := a.splitCards[a.splitPrimaryID].LayoutBounds()
	if h1Rect.W < 100 || h1Rect.X+h1Rect.W > pane1Rect.X+pane1Rect.W {
		t.Fatalf("unexpected narrowed heading geometry: h1=%+v pane1=%+v", h1Rect, pane1Rect)
	}

	// Active/attention status badges remain visible in the header when session state changes.
	for _, tc := range []struct {
		state client.SessionState
		badge string
	}{
		{client.SessionRunning, splitRunningBadge[LangZH]},
		{client.SessionWaitingApproval, splitApprovalBadge[LangZH]},
		{client.SessionError, splitErrorBadge[LangZH]},
	} {
		sess := pane2.app.activeSess.Peek()
		sess.State = tc.state
		pane2.app.setActiveSession(sess)
		settleFrames(tt)
		if !tt.HasText(tc.badge) {
			t.Fatalf("expected header status badge %q for state %v; texts=%v", tc.badge, tc.state, tt.Texts())
		}
	}

	// Returning to idle clears the status pill without re-introducing any agent pill.
	sess := pane2.app.activeSess.Peek()
	sess.State = client.SessionIdle
	pane2.app.setActiveSession(sess)
	settleFrames(tt)
	for _, badge := range []string{splitRunningBadge[LangZH], splitApprovalBadge[LangZH], splitErrorBadge[LangZH]} {
		if tt.HasText(badge) {
			t.Fatalf("expected status badge %q cleared on idle", badge)
		}
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected static effects: %v", se)
	}
}

func TestSplitTreeMoveLeafAndPaneDropZone(t *testing.T) {
	s1 := client.SessionKey{HostID: "h1", SessionID: "s1"}
	s2 := client.SessionKey{HostID: "h1", SessionID: "s2"}
	s3 := client.SessionKey{HostID: "h1", SessionID: "s3"}

	// Drop zone geometry for existing-pane drags: center swaps, edges split directionally.
	box := myui.Rect{X: 200, Y: 40, W: 800, H: 600}
	for _, tc := range []struct {
		name string
		pt   myui.Point
		want splitDropZone
	}{
		{"center -> swap", box.Center(), splitDropSwap},
		{"inner top-left -> swap", myui.Point{X: box.X + box.W*0.35, Y: box.Y + box.H*0.35}, splitDropSwap},
		{"inner bottom-right -> swap", myui.Point{X: box.X + box.W*0.65, Y: box.Y + box.H*0.65}, splitDropSwap},
		{"right edge -> right", myui.Point{X: box.X + box.W*0.88, Y: box.Y + box.H*0.50}, splitDropRight},
		{"left edge -> left", myui.Point{X: box.X + box.W*0.10, Y: box.Y + box.H*0.50}, splitDropLeft},
		{"top edge -> top", myui.Point{X: box.X + box.W*0.50, Y: box.Y + box.H*0.10}, splitDropTop},
		{"bottom edge -> bottom", myui.Point{X: box.X + box.W*0.50, Y: box.Y + box.H*0.90}, splitDropBottom},
	} {
		if got := splitPaneDropZoneForPoint(box, tc.pt); got != tc.want {
			t.Errorf("%s: splitPaneDropZoneForPoint(%+v) = %v, want %v", tc.name, tc.pt, got, tc.want)
		}
	}
	if got := splitPaneDropZoneForPoint(myui.Rect{}, myui.Point{X: 10, Y: 10}); got != splitDropNone {
		t.Fatalf("degenerate bounds should return splitDropNone, got %v", got)
	}

	// Start vertical [pane-1 / pane-2].
	root := newSingleSplitRoot("pane-1", s1)
	colRoot, ok := splitSplitLeaf(root, "pane-1", client.SplitCol, false, "pane-2", "split-1", s2)
	if !ok {
		t.Fatal("failed to build initial vertical split")
	}

	// Move pane-2 to the right of pane-1 -> horizontal [pane-1 | pane-2].
	rowRoot, ok := splitMoveLeaf(colRoot, "pane-2", "pane-1", client.SplitRow, false, "split-2")
	if !ok || rowRoot.Axis != client.SplitRow || rowRoot.First.ID != "pane-1" || rowRoot.Second.ID != "pane-2" {
		t.Fatalf("expected [pane-1 | pane-2], got ok=%v root=%+v", ok, rowRoot)
	}
	if *rowRoot.First.Session != s1 || *rowRoot.Second.Session != s2 {
		t.Fatalf("sessions not preserved after col->row move")
	}

	// Dropping pane-2 on the right edge of pane-1 again is a clean no-op preserving ratio.
	rowRoot.Ratio = 0.63
	if same, moved := splitMoveLeaf(rowRoot, "pane-2", "pane-1", client.SplitRow, false, "split-noop"); moved || same.Ratio != 0.63 {
		t.Fatalf("expected no-op when already direct siblings in target order, got moved=%v ratio=%v", moved, same.Ratio)
	}

	// Move pane-2 to the left of pane-1 -> horizontal [pane-2 | pane-1].
	flipped, ok := splitMoveLeaf(rowRoot, "pane-2", "pane-1", client.SplitRow, true, "split-3")
	if !ok || flipped.Axis != client.SplitRow || flipped.First.ID != "pane-2" || flipped.Second.ID != "pane-1" {
		t.Fatalf("expected [pane-2 | pane-1], got ok=%v root=%+v", ok, flipped)
	}

	// Move pane-2 below pane-1 -> back to vertical [pane-1 / pane-2].
	backCol, ok := splitMoveLeaf(rowRoot, "pane-2", "pane-1", client.SplitCol, false, "split-4")
	if !ok || backCol.Axis != client.SplitCol || backCol.First.ID != "pane-1" || backCol.Second.ID != "pane-2" {
		t.Fatalf("expected [pane-1 / pane-2], got ok=%v root=%+v", ok, backCol)
	}

	// 3-pane nested move: [pane-1 | [pane-2 / pane-3]] -> move pane-3 below pane-1 -> [[pane-1 / pane-3] | pane-2].
	three, ok := splitSplitLeaf(rowRoot, "pane-2", client.SplitCol, false, "pane-3", "split-5", s3)
	if !ok {
		t.Fatal("failed to build 3-pane tree")
	}
	three.Ratio = 0.42
	rearranged, ok := splitMoveLeaf(three, "pane-3", "pane-1", client.SplitCol, false, "split-6")
	if !ok || rearranged.Axis != client.SplitRow || rearranged.Ratio != 0.42 {
		t.Fatalf("expected preserved root SplitRow ratio 0.42, got ok=%v root=%+v", ok, rearranged)
	}
	if rearranged.First.Axis != client.SplitCol || rearranged.First.First.ID != "pane-1" || rearranged.First.Second.ID != "pane-3" || rearranged.Second.ID != "pane-2" {
		t.Fatalf("unexpected 3-pane rearranged topology: %+v", rearranged)
	}

	// Moving an existing leaf still succeeds at the 9-pane cap without changing leaf count.
	full := newSingleSplitRoot("pane-1", s1)
	for i := 2; i <= maxSplitPanes; i++ {
		var splitOK bool
		full, splitOK = splitSplitLeaf(full, fmt.Sprintf("pane-%d", i-1), client.SplitRow, false, fmt.Sprintf("pane-%d", i), fmt.Sprintf("s-%d", i), s2)
		if !splitOK {
			t.Fatalf("failed building full tree at %d", i)
		}
	}
	movedFull, ok := splitMoveLeaf(full, fmt.Sprintf("pane-%d", maxSplitPanes), "pane-1", client.SplitCol, false, "s-move-full")
	if !ok || splitLeafCount(movedFull) != maxSplitPanes {
		t.Fatalf("expected move at %d-pane cap to succeed and keep count, got ok=%v count=%d", maxSplitPanes, ok, splitLeafCount(movedFull))
	}

	// Invalid moves return false.
	if _, ok := splitMoveLeaf(rowRoot, "pane-1", "pane-1", client.SplitCol, false, "s-self"); ok {
		t.Fatal("self move must fail")
	}
	if _, ok := splitMoveLeaf(rowRoot, "missing", "pane-1", client.SplitCol, false, "s-missing"); ok {
		t.Fatal("missing source move must fail")
	}
}

func TestSplitPaneHeaderDragRearrangesDirectionAndPreservesDrafts(t *testing.T) {
	mock := client.NewMockClient(client.MockOptions{})
	wc := newWatchCountingClient(mock)
	hostID := mock.Hosts()[0].ID
	sessions := mock.Sessions(hostID, "")
	if len(sessions) < 2 {
		t.Fatalf("expected at least 2 mock sessions, got %d", len(sessions))
	}
	s1, s2 := sessions[0], sessions[1]
	store := client.NewPrefsStore(t.TempDir())

	a := NewApp(wc, Options{Lang: LangZH, GetAppPrefs: store.LoadAppPrefs, SetAppPrefs: store.SaveAppPrefs})
	tt := newUITester(t, a.View, 1400, 860)
	defer tt.Close()
	settleFrames(tt)

	// Start with two vertically stacked panes: s1 on top, s2 on bottom.
	a.selectSession(s1.Key(), false)
	waitForUI(t, tt, 2*time.Second, "s1 mounted", func() bool { return a.activeKey.Peek() == s1.Key() })
	a.openSessionInSplit(s2.Key(), client.SplitCol)
	waitForUI(t, tt, 2*time.Second, "pane 2 ready below pane 1", func() bool {
		rt := a.splitPanes[a.splitFocusedID.Peek()]
		return splitLeafCount(a.splitRoot.Peek()) == 2 && rt != nil && rt.ready.Peek() && rt.app.activeKey.Peek() == s2.Key()
	})
	pane1ID := a.splitPrimaryID
	pane2ID := a.splitFocusedID.Peek()
	pane2 := a.splitPanes[pane2ID]
	settleFrames(tt)

	const (
		draft1 = "上方窗格未发送草稿"
		draft2 = "下方窗格未发送草稿"
	)
	a.draft.Set(draft1)
	pane2.app.draft.Set(draft2)
	settleFrames(tt)

	// 1. Drag bottom pane (pane 2) to the right edge of top pane (pane 1) -> preview Right, drop -> horizontal [pane1 | pane2].
	pane2Heading := fmt.Sprintf("2 · %s", displaySessionTitle(a.strPeek(), s2.Title))
	h2Rect, ok := tt.Find(pane2Heading)
	if !ok {
		t.Fatalf("missing pane 2 heading %q", pane2Heading)
	}
	pane1Rect := a.splitCards[pane1ID].LayoutBounds()
	rightPt := myui.Point{X: pane1Rect.X + pane1Rect.W*0.88, Y: pane1Rect.Y + pane1Rect.H*0.50}

	tt.Press(h2Rect.Center(), 0)
	tt.MoveTo(myui.Point{X: h2Rect.Center().X + 12, Y: h2Rect.Center().Y})
	tt.MoveTo(rightPt)
	settleFrames(tt)
	if st := a.splitDrag.Peek(); st.kind != splitDragPane || st.sourcePaneID != pane2ID || st.targetPaneID != pane1ID || st.zone != splitDropRight {
		t.Fatalf("expected right-split drag preview on pane 1, got %+v", st)
	}
	tt.Release(rightPt)
	settleFrames(tt)

	root := a.splitRoot.Peek()
	if root.Axis != client.SplitRow || root.First.ID != pane1ID || root.Second.ID != pane2ID || splitLeafCount(root) != 2 {
		t.Fatalf("expected horizontal [pane1 | pane2] after dragging bottom pane to right edge, got %+v", root)
	}
	if a.activeKey.Peek() != s1.Key() || a.draft.Peek() != draft1 {
		t.Fatalf("pane 1 session/draft changed after col->row rearrange: key=%v draft=%q", a.activeKey.Peek(), a.draft.Peek())
	}
	if pane2.app.activeKey.Peek() != s2.Key() || pane2.app.draft.Peek() != draft2 {
		t.Fatalf("pane 2 session/draft changed after col->row rearrange: key=%v draft=%q", pane2.app.activeKey.Peek(), pane2.app.draft.Peek())
	}
	if saved := store.LoadAppPrefs().SplitLayout; saved == nil || saved.Root.Axis != client.SplitRow {
		t.Fatalf("expected persisted split layout to record SplitRow, got %+v", saved)
	}

	// 2. Drag right pane (pane 2) to the bottom edge of left pane (pane 1) -> preview Bottom, drop -> vertical [pane1 / pane2].
	h2Rect, ok = tt.Find(pane2Heading)
	if !ok {
		t.Fatalf("missing pane 2 heading %q after horizontal move", pane2Heading)
	}
	pane1Rect = a.splitCards[pane1ID].LayoutBounds()
	bottomPt := myui.Point{X: pane1Rect.X + pane1Rect.W*0.50, Y: pane1Rect.Y + pane1Rect.H*0.88}

	tt.Press(h2Rect.Center(), 0)
	tt.MoveTo(myui.Point{X: h2Rect.Center().X - 12, Y: h2Rect.Center().Y})
	tt.MoveTo(bottomPt)
	settleFrames(tt)
	if st := a.splitDrag.Peek(); st.kind != splitDragPane || st.sourcePaneID != pane2ID || st.targetPaneID != pane1ID || st.zone != splitDropBottom {
		t.Fatalf("expected bottom-split drag preview on pane 1, got %+v", st)
	}
	tt.Release(bottomPt)
	settleFrames(tt)

	root = a.splitRoot.Peek()
	if root.Axis != client.SplitCol || root.First.ID != pane1ID || root.Second.ID != pane2ID || splitLeafCount(root) != 2 {
		t.Fatalf("expected vertical [pane1 / pane2] after dragging right pane to bottom edge, got %+v", root)
	}
	if a.activeKey.Peek() != s1.Key() || a.draft.Peek() != draft1 {
		t.Fatalf("pane 1 session/draft changed after row->col rearrange: key=%v draft=%q", a.activeKey.Peek(), a.draft.Peek())
	}
	if pane2.app.activeKey.Peek() != s2.Key() || pane2.app.draft.Peek() != draft2 {
		t.Fatalf("pane 2 session/draft changed after row->col rearrange: key=%v draft=%q", pane2.app.activeKey.Peek(), pane2.app.draft.Peek())
	}

	// 3. Drag bottom pane (pane 2) to the center of top pane (pane 1) -> preview Swap, drop -> swaps within vertical split.
	h2Rect, ok = tt.Find(pane2Heading)
	if !ok {
		t.Fatalf("missing pane 2 heading %q before center swap", pane2Heading)
	}
	pane1Rect = a.splitCards[pane1ID].LayoutBounds()
	tt.Press(h2Rect.Center(), 0)
	tt.MoveTo(myui.Point{X: h2Rect.Center().X + 12, Y: h2Rect.Center().Y})
	tt.MoveTo(pane1Rect.Center())
	settleFrames(tt)
	if st := a.splitDrag.Peek(); st.kind != splitDragPane || st.sourcePaneID != pane2ID || st.targetPaneID != pane1ID || st.zone != splitDropSwap {
		t.Fatalf("expected center swap preview on pane 1, got %+v", st)
	}
	tt.Release(pane1Rect.Center())
	settleFrames(tt)

	root = a.splitRoot.Peek()
	if root.Axis != client.SplitCol || root.First.ID != pane2ID || root.Second.ID != pane1ID {
		t.Fatalf("expected swapped vertical [pane2 / pane1] after center drop, got %+v", root)
	}
	if a.draft.Peek() != draft1 || pane2.app.draft.Peek() != draft2 {
		t.Fatalf("drafts lost after center swap: d1=%q d2=%q", a.draft.Peek(), pane2.app.draft.Peek())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected static effects: %v", se)
	}
}
