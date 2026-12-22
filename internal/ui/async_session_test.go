package ui

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/egoist/mygo/ui/editor"
)

type gatedDetailClient struct {
	*client.MockClient

	mu             sync.Mutex
	gates          map[client.SessionKey]chan struct{}
	started        chan client.SessionKey
	finished       chan client.SessionKey
	detailErrors   map[client.SessionKey]error
	detailOverride map[client.SessionKey][]client.Item
	cachedItems    map[client.SessionKey][]client.Item
}

func newGatedDetailClient(mc *client.MockClient) *gatedDetailClient {
	return &gatedDetailClient{
		MockClient:     mc,
		gates:          make(map[client.SessionKey]chan struct{}),
		started:        make(chan client.SessionKey, 16),
		finished:       make(chan client.SessionKey, 16),
		detailErrors:   make(map[client.SessionKey]error),
		detailOverride: make(map[client.SessionKey][]client.Item),
		cachedItems:    make(map[client.SessionKey][]client.Item),
	}
}

func (c *gatedDetailClient) SessionDetail(key client.SessionKey) (client.Session, []client.Item, []client.DiffFile, error) {
	c.mu.Lock()
	gate := c.gates[key]
	errOverride := c.detailErrors[key]
	itemsOverride, hasOverride := c.detailOverride[key]
	c.mu.Unlock()

	select {
	case c.started <- key:
	default:
	}
	if gate != nil {
		<-gate
	}
	defer func() {
		select {
		case c.finished <- key:
		default:
		}
	}()
	if errOverride != nil {
		return client.Session{}, nil, nil, errOverride
	}
	sess, items, diffs, err := c.MockClient.SessionDetail(key)
	if err != nil {
		return sess, items, diffs, err
	}
	if hasOverride {
		items = append([]client.Item(nil), itemsOverride...)
	}
	return sess, items, diffs, nil
}

type gatedSnapshotClient struct {
	*gatedDetailClient
}

func (c *gatedSnapshotClient) PanelSnapshot(key client.SessionKey) (client.Session, []client.Item, []client.DiffFile, error) {
	c.mu.Lock()
	cached := c.cachedItems[key]
	c.mu.Unlock()
	sess, _, _, err := c.MockClient.SessionDetail(key)
	if err != nil {
		return client.Session{}, nil, nil, err
	}
	return sess, append([]client.Item(nil), cached...), nil, nil
}

func TestSelectSessionAsyncDoesNotBlockAndDiscardsStaleSwitch(t *testing.T) {
	for _, staleErr := range []bool{false, true} {
		name := "stale_success_discarded"
		if staleErr {
			name = "stale_error_discarded"
		}
		t.Run(name, func(t *testing.T) {
			mc := client.NewMockClient(client.MockOptions{})
			gc := newGatedDetailClient(mc)

			app := NewApp(gc, Options{Lang: LangEN})
			tt := newUITester(t, app.View, 1280, 800)
			defer tt.Close()
			settleFrames(tt)

			keyA := client.SessionKey{HostID: "nas-linux", SessionID: "sess-remote-edge"}
			keyB := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}

			gateA := make(chan struct{})
			gc.mu.Lock()
			gc.gates[keyA] = gateA
			if staleErr {
				gc.detailErrors[keyA] = errors.New("stale host timeout")
			}
			gc.mu.Unlock()

			// Drain any startup notifications.
			for len(gc.started) > 0 {
				<-gc.started
			}

			// Select slow session A -> must return immediately without blocking UI thread.
			start := time.Now()
			app.selectSession(keyA, false)
			if elapsed := time.Since(start); elapsed > 50*time.Millisecond {
				t.Fatalf("selectSession blocked UI thread for %v", elapsed)
			}
			select {
			case got := <-gc.started:
				if got != keyA {
					t.Fatalf("started key = %+v, want A (%+v)", got, keyA)
				}
			case <-time.After(time.Second):
				t.Fatal("timed out waiting for background SessionDetail(A) to start")
			}

			// Rapidly switch to fast session B while A is still in flight.
			selectSessionAndWait(t, tt, app, keyB, false)
			if app.activeKey.Peek() != keyB {
				t.Fatalf("activeKey = %+v, want B (%+v)", app.activeKey.Peek(), keyB)
			}

			// Complete delayed session A fetch -> must be discarded without mutating activeKey or bannerErr.
			for len(gc.finished) > 0 {
				<-gc.finished
			}
			close(gateA)
			select {
			case got := <-gc.finished:
				if got != keyA {
					t.Fatalf("finished key = %+v, want A (%+v)", got, keyA)
				}
			case <-time.After(time.Second):
				t.Fatal("timed out waiting for stale SessionDetail(A) to finish")
			}
			settleFrames(tt)
			if app.activeKey.Peek() != keyB {
				t.Fatalf("stale response for A overwrote B: activeKey = %+v", app.activeKey.Peek())
			}
			if got := app.bannerErr.Peek(); got != "" {
				t.Fatalf("stale error leaked into bannerErr: %q", got)
			}
		})
	}
}

func TestSelectSessionStaleWhileRevalidateMountsCachedSnapshotImmediately(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	gc := newGatedDetailClient(mc)
	sc := &gatedSnapshotClient{gatedDetailClient: gc}

	app := NewApp(sc, Options{Lang: LangEN})
	tt := newUITester(t, app.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	target := client.SessionKey{HostID: "nas-linux", SessionID: "sess-remote-edge"}
	gate := make(chan struct{})
	gc.mu.Lock()
	gc.gates[target] = gate
	gc.cachedItems[target] = []client.Item{
		{ID: "cached-1", SessionID: target.SessionID, Kind: client.ItemAssistantMessage, Markdown: "Cached snapshot reply"},
	}
	gc.detailOverride[target] = []client.Item{
		{ID: "cached-1", SessionID: target.SessionID, Kind: client.ItemAssistantMessage, Markdown: "Cached snapshot reply"},
		{ID: "fresh-2", SessionID: target.SessionID, Kind: client.ItemAssistantMessage, Markdown: "Fresh background reply"},
	}
	gc.mu.Unlock()

	app.selectSession(target, false)
	// Cached snapshot must be mounted immediately before background SessionDetail finishes.
	if app.activeKey.Peek() != target {
		t.Fatalf("expected cached target mounted immediately, got %+v", app.activeKey.Peek())
	}
	if _, ok := app.rowByID["cached-1"]; !ok {
		t.Fatal("expected cached item mounted immediately")
	}
	if _, ok := app.rowByID["fresh-2"]; ok {
		t.Fatal("fresh item should not be present before background fetch completes")
	}

	// User starts typing while revalidation is in flight; refresh must not clobber draft.
	app.draft.Set("in-progress user input")

	close(gate)
	waitForUI(t, tt, 2*time.Second, "revalidated fresh item", func() bool {
		_, ok := app.rowByID["fresh-2"]
		return ok
	})
	settleFrames(tt)
	if got := app.draft.Peek(); got != "in-progress user input" {
		t.Fatalf("background revalidation clobbered user draft: got %q", got)
	}
}

func TestSelectSessionWithoutHistoryPreservesFlagsAcrossAsyncLoad(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	gc := newGatedDetailClient(mc)

	app := NewApp(gc, Options{Lang: LangEN})
	tt := newUITester(t, app.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	app.sidebarBack = nil
	app.settingsOpen.Set(true)
	settleFrames(tt)

	target := client.SessionKey{HostID: "nas-linux", SessionID: "sess-remote-edge"}
	gate := make(chan struct{})
	gc.mu.Lock()
	gc.gates[target] = gate
	gc.mu.Unlock()

	app.selectSessionWithoutHistory(target, false)
	// Flags on App must already be restored synchronously while fetch is in flight.
	if app.sidebarStepping || app.autoSelecting {
		t.Fatalf("expected sidebarStepping/autoSelecting restored synchronously, got %v/%v", app.sidebarStepping, app.autoSelecting)
	}

	close(gate)
	waitForUI(t, tt, 2*time.Second, "auto-selected session mounted", func() bool {
		return app.activeKey.Peek() == target
	})
	settleFrames(tt)

	if len(app.sidebarBack) != 0 {
		t.Fatalf("selectSessionWithoutHistory polluted sidebarBack: %+v", app.sidebarBack)
	}
	if !app.settingsOpen.Peek() {
		t.Fatal("selectSessionWithoutHistory closed Settings instead of preserving autoSelecting")
	}
}

type localEarlierClient struct {
	*client.MockClient
	mu       sync.Mutex
	gates    map[client.SessionKey]chan struct{}
	items    map[client.SessionKey][]client.Item
	started  chan client.SessionKey
	finished chan client.SessionKey
	hasDead  chan bool
}

func (c *localEarlierClient) LoadEarlierItems(ctx context.Context, key client.SessionKey) ([]client.Item, bool, error) {
	_, ok := ctx.Deadline()
	select {
	case c.hasDead <- ok:
	default:
	}
	select {
	case c.started <- key:
	default:
	}
	c.mu.Lock()
	gate := c.gates[key]
	res := c.items[key]
	c.mu.Unlock()
	if gate != nil {
		<-gate
	}
	defer func() {
		select {
		case c.finished <- key:
		default:
		}
	}()
	return res, false, nil
}

func TestLoadEarlierItemsLocalHostRunsAsyncWithTimeoutAndGenGuard(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	keyA := client.SessionKey{HostID: "local-mac", SessionID: "sess-shoal-ui"}
	keyB := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}

	gateA := make(chan struct{})
	lc := &localEarlierClient{
		MockClient: mc,
		gates:      map[client.SessionKey]chan struct{}{keyA: gateA},
		items: map[client.SessionKey][]client.Item{
			keyA: {{ID: "local-earlier-a", SessionID: keyA.SessionID, Kind: client.ItemUserMessage, Markdown: "Old local A"}},
			keyB: {{ID: "local-earlier-b", SessionID: keyB.SessionID, Kind: client.ItemUserMessage, Markdown: "Old local B"}},
		},
		started:  make(chan client.SessionKey, 4),
		finished: make(chan client.SessionKey, 4),
		hasDead:  make(chan bool, 4),
	}

	app := NewApp(lc, Options{Lang: LangEN})
	tt := newUITester(t, app.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	selectSessionAndWait(t, tt, app, keyA, false)
	app.hasMoreItems.Set(true)
	settleFrames(tt)

	// Local host loadEarlierItems must return immediately and set loadingEarlier=true.
	start := time.Now()
	app.loadEarlierItems()
	if elapsed := time.Since(start); elapsed > 50*time.Millisecond {
		t.Fatalf("local loadEarlierItems blocked UI thread for %v", elapsed)
	}
	if !app.loadingEarlier.Peek() {
		t.Fatal("expected loadingEarlier=true while local LoadEarlierItems is in flight")
	}
	select {
	case got := <-lc.started:
		if got != keyA {
			t.Fatalf("started key = %+v, want A", got)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for local LoadEarlierItems to start")
	}
	if !<-lc.hasDead {
		t.Fatal("expected local LoadEarlierItems context to have a bounded timeout deadline")
	}

	// Switch to session B before A finishes -> resets loadingEarlier and increments loadingEarlierGen.
	selectSessionAndWait(t, tt, app, keyB, false)
	if app.loadingEarlier.Peek() {
		t.Fatal("switching sessions must reset loadingEarlier")
	}

	// Complete stale local request for A -> must not leak into B.
	close(gateA)
	select {
	case <-lc.finished:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for stale local LoadEarlierItems to finish")
	}
	settleFrames(tt)
	if _, leaked := app.rowByID["local-earlier-a"]; leaked {
		t.Fatal("stale local earlier item from A leaked into B")
	}

	// Triggering loadEarlierItems on B completes and prepends B's item.
	app.hasMoreItems.Set(true)
	app.loadEarlierItems()
	waitForUI(t, tt, 2*time.Second, "local earlier item B prepended", func() bool {
		_, ok := app.rowByID["local-earlier-b"]
		return ok && !app.loadingEarlier.Peek()
	})
}

func TestMountSessionDefersDiffBuffersUntilInspectorRendersActiveFile(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	app := NewApp(mc, Options{Lang: LangEN})
	tt := newUITester(t, app.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	diffs := []client.DiffFile{
		{Path: "internal/ui/a.go", Status: "M", Additions: 2, Deletions: 1, OldText: "package ui\nvar a = 1\n", NewText: "package ui\nvar a = 2\nvar b = 3\n"},
		{Path: "internal/ui/b.go", Status: "A", Additions: 2, OldText: "", NewText: "package ui\nvar c = 4\n"},
		{Path: "internal/ui/c.go", Status: "M", Additions: 1, Deletions: 1, OldText: "package ui\nvar d = 5\n", NewText: "package ui\nvar d = 6\n"},
	}
	sess := app.activeSess.Peek()
	app.inspectorOpen.Set(false)
	app.mountSession(sess.Key(), sess, nil, diffs, false)
	settleFrames(tt)

	entries := app.diffs.Peek()
	if len(entries) != 3 {
		t.Fatalf("expected 3 diff entries, got %d", len(entries))
	}
	for i, e := range entries {
		if e.state != nil {
			t.Fatalf("diff entry %d (%s) built eagerly while inspector was closed", i, e.file.Path)
		}
	}

	// Changing diff layout and wrap preferences with unbuilt entries must not panic and must apply lazily.
	app.setDiffLayout(1)
	prefs := app.appPrefs.Peek()
	prefs.DiffWrapLines = false
	app.applyAppPrefsSideEffects(app.appPrefs.Peek(), prefs)
	app.appPrefs.Set(prefs)
	settleFrames(tt)
	for i, e := range entries {
		if e.state != nil {
			t.Fatalf("diff entry %d (%s) should remain nil until diffInspectorTab renders it", i, e.file.Path)
		}
	}

	// Render the Changes tab: only the selected file (a.go) must build its DiffState.
	app.inspectorTab.Set(0)
	ttDiff := newUITester(t, app.diffInspectorTab, 480, 600)
	defer ttDiff.Close()
	settleFrames(ttDiff)

	if entries[0].state == nil {
		t.Fatal("expected active diff entry a.go to build state on render")
	}
	if entries[0].state.Layout != editor.DiffSplit {
		t.Fatalf("expected lazy diff state to use current Split layout, got %v", entries[0].state.Layout)
	}
	if entries[0].state.Wrap != false {
		t.Fatalf("expected lazy diff state to use current DiffWrapLines=false, got %v", entries[0].state.Wrap)
	}
	if entries[1].state != nil || entries[2].state != nil {
		t.Fatalf("expected unselected diff entries to stay nil, got b=%v c=%v", entries[1].state != nil, entries[2].state != nil)
	}

	// Selecting b.go builds only b.go while c.go stays nil.
	app.selectedDif.Set("internal/ui/b.go")
	settleFrames(ttDiff)
	if entries[1].state == nil {
		t.Fatal("expected newly selected diff entry b.go to build state on render")
	}
	if entries[2].state != nil {
		t.Fatal("expected unselected diff entry c.go to remain nil")
	}
}
