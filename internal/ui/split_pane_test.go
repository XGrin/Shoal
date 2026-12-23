package ui

import (
	"context"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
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
		next, ok := splitSplitLeaf(root, lastID, axis, newID, branchID, client.SessionKey{HostID: "local", SessionID: fmt.Sprintf("s%d", i)})
		if !ok {
			t.Fatalf("expected split %d to succeed", i)
		}
		root = next
		lastID = newID
	}
	if splitLeafCount(root) != maxSplitPanes {
		t.Fatalf("expected %d leaves, got %d", maxSplitPanes, splitLeafCount(root))
	}
	if _, ok := splitSplitLeaf(root, lastID, client.SplitRow, "pane-10", "split-10", s1); ok {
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
	twoCol, _ := splitSplitLeaf(newSingleSplitRoot("p1", s1), "p1", client.SplitRow, "p2", "b1", s1)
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
