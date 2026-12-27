package ui

import (
	"context"
	"fmt"
	"image/png"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	myui "github.com/egoist/mygo/ui"
)

type overviewStubClient struct {
	*client.MockClient
	mu               sync.Mutex
	hosts            []client.Host
	workspaces       map[string][]client.Workspace
	sessions         map[string][]client.Session
	items            map[client.SessionKey][]client.Item
	diffs            map[client.SessionKey][]client.DiffFile
	resolvedCalls    []string
	resolveErrByID   map[string]error
	resolvedApproval map[string]client.ApprovalDecision
}

func newOverviewStubClient() *overviewStubClient {
	now := time.Now().UTC()
	yesterday := now.Add(-26 * time.Hour)
	earlier := now.Add(-72 * time.Hour)
	resolvedToday := now.Add(-15 * time.Minute)
	resolvedYesterday := yesterday
	resolvedEarlier := earlier

	hLocal := client.Host{
		ID:        "h-local",
		Name:      "MacBook Pro",
		Kind:      client.HostLocal,
		ConnState: client.ConnConnected,
	}
	hRemote := client.Host{
		ID:        "h-remote",
		Name:      "dev-linux-01",
		Kind:      client.HostRemote,
		ConnState: client.ConnConnected,
	}
	hOffline := client.Host{
		ID:        "h-offline",
		Name:      "staging-box",
		Kind:      client.HostRemote,
		ConnState: client.ConnOffline,
	}

	s1 := client.Session{
		ID:          "s-ui",
		HostID:      hLocal.ID,
		WorkspaceID: "ws-shoal",
		Title:       "Codex · internal/ui",
		Provider:    client.ProviderCodex,
		State:       client.SessionWaitingApproval,
		UpdatedAt:   now.Add(-2 * time.Minute),
	}
	s2 := client.Session{
		ID:          "s-agent",
		HostID:      hLocal.ID,
		WorkspaceID: "ws-shoal",
		Title:       "Codex · internal/agent",
		Provider:    client.ProviderCodex,
		State:       client.SessionWaitingApproval,
		UpdatedAt:   now.Add(-2 * time.Minute),
	}
	s3 := client.Session{
		ID:          "s-cache",
		HostID:      hRemote.ID,
		WorkspaceID: "ws-api",
		Title:       "Claude · build/cache",
		Provider:    client.ProviderClaude,
		State:       client.SessionWaitingApproval,
		UpdatedAt:   now.Add(-6 * time.Minute),
	}
	s4 := client.Session{
		ID:          "s-delivery",
		HostID:      hLocal.ID,
		WorkspaceID: "ws-shoal",
		Title:       "完成侧栏分组重构",
		Provider:    client.ProviderCodex,
		State:       client.SessionIdle,
		UpdatedAt:   now.Add(-30 * time.Second),
	}
	s5 := client.Session{
		ID:           "s-error",
		HostID:       hRemote.ID,
		WorkspaceID:  "ws-api",
		Title:        "远程构建超时",
		Provider:     client.ProviderClaude,
		State:        client.SessionError,
		ErrorMessage: "SSH 连接在 120s 后无响应",
		UpdatedAt:    now.Add(-4 * time.Minute),
	}
	s6 := client.Session{
		ID:          "s-running",
		HostID:      hRemote.ID,
		WorkspaceID: "ws-api",
		Title:       "Claude · auth-middleware",
		Provider:    client.ProviderClaude,
		State:       client.SessionRunning,
		UpdatedAt:   now.Add(-1 * time.Minute),
	}
	s7 := client.Session{
		ID:          "s-offline-hist",
		HostID:      hOffline.ID,
		WorkspaceID: "ws-stage",
		Title:       "历史部署检查",
		Provider:    client.ProviderClaude,
		State:       client.SessionIdle,
		UpdatedAt:   earlier,
	}

	items := map[client.SessionKey][]client.Item{
		s1.Key(): {
			{ID: "m1", Kind: client.ItemAssistantMessage, Markdown: "准备运行 internal/ui 单元测试验证改动。"},
			{ID: "i-ap1", Kind: client.ItemApproval, Approval: &client.Approval{
				ID: "ap-safe-1", SessionID: s1.ID, HostID: hLocal.ID, HostName: hLocal.Name,
				WorkspaceName: "Shoal", ToolName: "bash", Command: "go test ./internal/ui/...",
				Risk: client.RiskSafe, Decision: client.ApprovalPending, CreatedAt: now.Add(-2 * time.Minute),
			}},
		},
		s2.Key(): {
			{ID: "m2", Kind: client.ItemAssistantMessage, Markdown: "准备运行 internal/agent 测试套件。"},
			{ID: "i-ap2", Kind: client.ItemApproval, Approval: &client.Approval{
				ID: "ap-safe-2", SessionID: s2.ID, HostID: hLocal.ID, HostName: hLocal.Name,
				WorkspaceName: "Shoal", ToolName: "bash", Command: "go test ./internal/agent/...",
				Risk: client.RiskSafe, Decision: client.ApprovalPending, CreatedAt: now.Add(-2 * time.Minute),
			}},
		},
		s3.Key(): {
			{ID: "u3", Kind: client.ItemUserMessage, Markdown: "请清理损坏的构建缓存目录。"},
			{ID: "m3", Kind: client.ItemAssistantMessage, Markdown: "缓存校验失败，需要清理 ./build/cache 后重建。"},
			{ID: "i-ap3", Kind: client.ItemApproval, Approval: &client.Approval{
				ID: "ap-destr-1", SessionID: s3.ID, HostID: hRemote.ID, HostName: hRemote.Name,
				WorkspaceName: "api-server", ToolName: "bash", Command: "rm -rf ./build/cache",
				Risk: client.RiskDestructive, Decision: client.ApprovalPending, CreatedAt: now.Add(-6 * time.Minute),
			}},
		},
		s4.Key(): {
			{ID: "m4", Kind: client.ItemAssistantMessage, Markdown: "已完成侧栏分组重构并更新了单元测试。"},
			{ID: "i-hist-today", Kind: client.ItemApproval, Approval: &client.Approval{
				ID: "ap-hist-today", SessionID: s4.ID, HostID: hLocal.ID, HostName: hLocal.Name,
				WorkspaceName: "Shoal", ToolName: "bash", Command: "go vet ./...",
				Risk: client.RiskSafe, Decision: client.ApprovalApproved, CreatedAt: resolvedToday.Add(-time.Minute), ResolvedAt: &resolvedToday,
			}},
			{ID: "i-hist-yday", Kind: client.ItemApproval, Approval: &client.Approval{
				ID: "ap-hist-yday", SessionID: s4.ID, HostID: hLocal.ID, HostName: hLocal.Name,
				WorkspaceName: "Shoal", ToolName: "bash", Command: "git push origin feature",
				Risk: client.RiskRisky, Decision: client.ApprovalDenied, CreatedAt: resolvedYesterday.Add(-time.Minute), ResolvedAt: &resolvedYesterday,
			}},
		},
		s7.Key(): {
			{ID: "i-hist-earlier", Kind: client.ItemApproval, Approval: &client.Approval{
				ID: "ap-hist-earlier", SessionID: s7.ID, HostID: hOffline.ID, HostName: hOffline.Name,
				WorkspaceName: "staging", ToolName: "bash", Command: "systemctl status shoald",
				Risk: client.RiskSafe, Decision: client.ApprovalApproved, CreatedAt: resolvedEarlier.Add(-time.Minute), ResolvedAt: &resolvedEarlier,
			}},
		},
	}

	diffs := map[client.SessionKey][]client.DiffFile{
		s3.Key(): {
			{
				Path:      "scripts/clean_cache.sh",
				Status:    "M",
				Additions: 48,
				Deletions: 12,
				OldText:   "CACHE_DIR=\"./build/cache\"\nif [ -d \"$CACHE_DIR\" ]; then\n  rm -rf \"$CACHE_DIR\"/*\nfi\n",
				NewText:   "CACHE_DIR=\"./build/cache\"\nif [ -d \"$CACHE_DIR\" ]; then\n  echo \"Purging build cache...\"\n  rm -rf ./build/cache\nfi\n",
			},
			{
				Path:      "internal/build/cache_guard.go",
				Status:    "A",
				Additions: 26,
				Deletions: 0,
				NewText:   "package build\n\nfunc GuardCachePath(p string) bool { return p == \"./build/cache\" }\n",
			},
		},
		s4.Key(): {
			{
				Path:      "internal/ui/sidebar.go",
				Status:    "M",
				Additions: 142,
				Deletions: 38,
				OldText:   "func oldSidebar() {}\n",
				NewText:   "func newSidebar() {}\n",
			},
		},
	}

	return &overviewStubClient{
		MockClient: client.NewMockClient(client.MockOptions{}),
		hosts:      []client.Host{hLocal, hRemote, hOffline},
		workspaces: map[string][]client.Workspace{
			hLocal.ID:   {{ID: "ws-shoal", HostID: hLocal.ID, Name: "Shoal", RootPath: "/repo/shoal"}},
			hRemote.ID:  {{ID: "ws-api", HostID: hRemote.ID, Name: "api-server", RootPath: "/srv/api"}},
			hOffline.ID: {{ID: "ws-stage", HostID: hOffline.ID, Name: "staging", RootPath: "/srv/staging"}},
		},
		sessions: map[string][]client.Session{
			hLocal.ID:   {s1, s2, s4},
			hRemote.ID:  {s3, s5, s6},
			hOffline.ID: {s7},
		},
		items:            items,
		diffs:            diffs,
		resolveErrByID:   make(map[string]error),
		resolvedApproval: make(map[string]client.ApprovalDecision),
	}
}

func (c *overviewStubClient) Hosts() []client.Host {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]client.Host(nil), c.hosts...)
}

func (c *overviewStubClient) Workspaces(hostID string) []client.Workspace {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]client.Workspace(nil), c.workspaces[hostID]...)
}

func (c *overviewStubClient) Sessions(hostID, workspaceID string) []client.Session {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []client.Session
	for _, s := range c.sessions[hostID] {
		if workspaceID == "" || s.WorkspaceID == workspaceID {
			out = append(out, s)
		}
	}
	return out
}

func (c *overviewStubClient) SessionDetail(key client.SessionKey) (client.Session, []client.Item, []client.DiffFile, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var sess client.Session
	for _, s := range c.sessions[key.HostID] {
		if s.ID == key.SessionID {
			sess = s
			break
		}
	}
	items := make([]client.Item, 0, len(c.items[key]))
	for _, it := range c.items[key] {
		cp := it
		if it.Approval != nil {
			ap := *it.Approval
			if dec, ok := c.resolvedApproval[ap.ID]; ok {
				ap.Decision = dec
				now := time.Now().UTC()
				ap.ResolvedAt = &now
			}
			cp.Approval = &ap
		}
		items = append(items, cp)
	}
	return sess, items, append([]client.DiffFile(nil), c.diffs[key]...), nil
}

func (c *overviewStubClient) ListInbox(_ context.Context) (client.InboxSnapshot, error) {
	return client.BuildInboxSnapshotFromCachedClient(c), nil
}

func (c *overviewStubClient) ResolveApproval(_ context.Context, _ client.SessionKey, approvalID string, approve bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resolvedCalls = append(c.resolvedCalls, approvalID)
	if err := c.resolveErrByID[approvalID]; err != nil {
		return err
	}
	if approve {
		c.resolvedApproval[approvalID] = client.ApprovalApproved
	} else {
		c.resolvedApproval[approvalID] = client.ApprovalDenied
	}
	return nil
}

func (c *overviewStubClient) calledApprovals() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.resolvedCalls...)
}

func TestOverviewRoutingHistoryAndDefaultTab(t *testing.T) {
	stub := newOverviewStubClient()
	app := NewApp(stub, Options{Lang: LangZH, Theme: ThemeLight})
	tt := newUITester(t, app.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	// Enter Overview via sidebar entry
	if err := tt.Click("总览"); err != nil {
		t.Fatalf("expected sidebar entry 总览: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "overview open with pending items", func() bool {
		return app.overviewOpen.Peek() && len(app.overview.snapshot.Peek().Approvals) == 3
	})
	settleFrames(tt)

	// Default tab should be Review (0) when pending items exist.
	if got := app.overview.tab.Peek(); got != overviewTabReview {
		t.Fatalf("expected default tab Review (0), got %d", got)
	}
	if !tt.HasText("阻塞待批 (3)") || !tt.HasText("交付与评审 (1)") || !tt.HasText("异常待决策 (1)") {
		t.Fatalf("expected 3-tier queue headings in Review view, texts=%v", tt.Texts())
	}

	// Host filter dropdown filters in real time.
	if err := tt.Click("全部主机 (3)"); err != nil {
		t.Fatalf("expected host filter dropdown trigger: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if err := tt.Click("dev-linux-01"); err != nil {
		t.Fatalf("expected remote host option dev-linux-01 in popover: %v", err)
	}
	tt.Advance(150 * time.Millisecond)
	settleFrames(tt)
	if !tt.HasText("阻塞待批 (1)") || !tt.HasText("rm -rf ./build/cache") || tt.HasText("go test ./internal/ui/...") {
		t.Fatalf("host filter did not narrow queue to dev-linux-01")
	}

	// Reset to All hosts via dropdown.
	if err := tt.Click("dev-linux-01"); err != nil {
		t.Fatalf("expected active host trigger pill dev-linux-01: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if err := tt.Click("全部主机"); err != nil {
		t.Fatalf("expected 全部主机 option in popover: %v", err)
	}
	tt.Advance(150 * time.Millisecond)
	settleFrames(tt)
	if !tt.HasText("阻塞待批 (3)") {
		t.Fatalf("expected host filter reset to restore all 3 blocking approvals")
	}

	// Navigate to Settings, then Back -> Overview, then Back -> Session, then Forward -> Overview.
	app.visitSettings(0)
	settleFrames(tt)
	if !app.settingsOpen.Peek() || app.overviewOpen.Peek() {
		t.Fatalf("expected settings open and overview closed")
	}

	app.stepSidebar(&app.sidebarBack, &app.sidebarForward)
	settleFrames(tt)
	if !app.overviewOpen.Peek() || app.settingsOpen.Peek() {
		t.Fatalf("expected Back from Settings to return to Overview")
	}

	app.stepSidebar(&app.sidebarBack, &app.sidebarForward)
	settleFrames(tt)
	if app.overviewOpen.Peek() || app.settingsOpen.Peek() {
		t.Fatalf("expected Back from Overview to return to Session")
	}

	app.stepSidebar(&app.sidebarForward, &app.sidebarBack)
	settleFrames(tt)
	if !app.overviewOpen.Peek() {
		t.Fatalf("expected Forward to return to Overview")
	}
}

func TestOverviewSafeBatchApprovalAndUndoWindow(t *testing.T) {
	stub := newOverviewStubClient()
	app := NewApp(stub, Options{Lang: LangZH, Theme: ThemeLight})
	app.overview.undoWindow = 120 * time.Millisecond
	tt := newUITester(t, app.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	app.visitOverview()
	waitForUI(t, tt, 2*time.Second, "overview snapshot loaded", func() bool {
		return len(app.overview.snapshot.Peek().Approvals) == 3
	})
	settleFrames(tt)

	// Select all safe permissions: strictly 2 safe items, excluding the 1 destructive item.
	app.selectAllSafeApprovals()
	settleFrames(tt)
	if got := len(app.overview.selectedSafe); got != 2 {
		t.Fatalf("expected exactly 2 safe approvals selected, got %d", got)
	}
	for k := range app.overview.selectedSafe {
		if k.approvalID == "ap-destr-1" {
			t.Fatalf("destructive approval must NEVER enter safe batch selection")
		}
	}

	// Trigger batch approve once, then immediately undo within the window.
	app.batchApproveSelectedSafe()
	settleFrames(tt)
	if len(app.overview.pendingCommits) != 1 {
		t.Fatalf("expected 1 pending commit in undo window")
	}
	var commitID string
	for id := range app.overview.pendingCommits {
		commitID = id
	}
	if !app.undoOverviewApprovalCommit(commitID) {
		t.Fatalf("expected undo to succeed")
	}
	time.Sleep(180 * time.Millisecond)
	settleFrames(tt)
	if calls := stub.calledApprovals(); len(calls) != 0 {
		t.Fatalf("undo should prevent ResolveApproval calls, got %v", calls)
	}

	// Select all safe again and let the window elapse -> only safe items submitted.
	app.selectAllSafeApprovals()
	app.batchApproveSelectedSafe()
	waitForUI(t, tt, 2*time.Second, "safe batch committed after undo window", func() bool {
		return len(stub.calledApprovals()) == 2
	})
	settleFrames(tt)
	calls := stub.calledApprovals()
	for _, id := range calls {
		if id == "ap-destr-1" {
			t.Fatalf("destructive approval was submitted in batch: %v", calls)
		}
	}
}

func TestOverviewContextDrawerAndResolvedView(t *testing.T) {
	stub := newOverviewStubClient()
	app := NewApp(stub, Options{Lang: LangZH, Theme: ThemeLight})
	tt := newUITester(t, app.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	app.visitOverview()
	waitForUI(t, tt, 2*time.Second, "overview loaded", func() bool {
		return len(app.overview.snapshot.Peek().Approvals) == 3
	})
	settleFrames(tt)

	// Apply host filter then open context drawer -> overview & host filter must stay intact.
	app.overview.hostFilter.Set("h-remote")
	settleFrames(tt)
	app.openOverviewContextDrawer(overviewDrawerTarget{
		sessionKey:   client.SessionKey{HostID: "h-remote", SessionID: "s-cache"},
		sessionTitle: "Claude · build/cache",
		provider:     client.ProviderClaude,
		hostName:     "dev-linux-01",
	}, 0)
	waitForUI(t, tt, 2*time.Second, "drawer diffs loaded", func() bool {
		return app.overview.drawerOpen.Peek() && !app.overview.drawerLoading.Peek() && len(app.overview.drawerDiffs.Peek()) == 2
	})
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)

	if !app.overviewOpen.Peek() || app.overview.hostFilter.Peek() != "h-remote" {
		t.Fatalf("opening drawer must not leave overview or reset host filter")
	}
	if !tt.HasText("scripts/clean_cache.sh") || !tt.HasText("internal/build/cache_guard.go") {
		t.Fatalf("expected changed files in context drawer Diff tab")
	}

	// Switch drawer to Recent Thread tab.
	app.overview.drawerTab.Set(1)
	settleFrames(tt)
	if !tt.HasText("缓存校验失败，需要清理 ./build/cache 后重建。") {
		t.Fatalf("expected recent assistant message in context drawer Thread tab")
	}

	// Clear host filter, switch to Resolved tab -> verify Today / Yesterday / Earlier buckets.
	app.overview.hostFilter.Set("")
	app.overview.tab.Set(overviewTabResolved)
	settleFrames(tt)
	if !tt.HasText("今天 (1)") || !tt.HasText("昨天 (1)") || !tt.HasText("更早 (1)") {
		t.Fatalf("expected Today/Yesterday/Earlier natural day groups in Resolved view, texts=%v", tt.Texts())
	}
	if !tt.HasText("离线只读") {
		t.Fatalf("expected offline host resolved item to show read-only badge")
	}

	// Jump to original session from Resolved view.
	targetKey := client.SessionKey{HostID: "h-remote", SessionID: "s-cache"}
	app.jumpFromOverviewToSession(targetKey)
	waitForUI(t, tt, 2*time.Second, "jumped to session", func() bool {
		return !app.overviewOpen.Peek() && app.activeKey.Peek() == targetKey
	})
}

func TestOverviewConflictConvergence(t *testing.T) {
	stub := newOverviewStubClient()
	stub.resolveErrByID["ap-safe-1"] = client.ErrApprovalMissing
	app := NewApp(stub, Options{Lang: LangZH, Theme: ThemeLight})
	app.overview.undoWindow = 50 * time.Millisecond
	tt := newUITester(t, app.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	app.visitOverview()
	waitForUI(t, tt, 2*time.Second, "overview loaded", func() bool {
		return len(app.overview.snapshot.Peek().Approvals) == 3
	})
	settleFrames(tt)

	var target client.InboxApprovalItem
	for _, it := range app.overview.snapshot.Peek().Approvals {
		if it.Approval.ID == "ap-safe-1" {
			target = it
			break
		}
	}
	app.enqueueOverviewApprovalCommit([]client.InboxApprovalItem{target}, true)
	waitForUI(t, tt, 2*time.Second, "conflict toast displayed", func() bool {
		return strings.Contains(strings.Join(tt.Texts(), "\n"), "其他设备处理")
	})
}

func TestOverviewHostFilterManyHostsSearch(t *testing.T) {
	stub := newOverviewStubClient()
	for i := 1; i <= 7; i++ {
		stub.hosts = append(stub.hosts, client.Host{
			ID:        fmt.Sprintf("h-gpu-%02d", i),
			Name:      fmt.Sprintf("gpu-node-%02d", i),
			Kind:      client.HostRemote,
			ConnState: client.ConnConnected,
		})
	}
	app := NewApp(stub, Options{Lang: LangZH, Theme: ThemeLight})
	tt := newUITester(t, app.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	app.visitOverview()
	waitForUI(t, tt, 2*time.Second, "overview loaded", func() bool {
		return app.overviewOpen.Peek() && len(app.hosts.Peek()) == 10
	})
	settleFrames(tt)

	// Compact trigger pill shows total host count instead of flooding the header with 10 pills.
	if !tt.HasText("全部主机 (10)") {
		t.Fatalf("expected compact host trigger 全部主机 (10), texts=%v", tt.Texts())
	}
	if tt.HasText("gpu-node-07") {
		t.Fatalf("did not expect unexpanded host list items in header")
	}

	// Open popover -> search bar appears when > 6 hosts.
	if err := tt.Click("全部主机 (10)"); err != nil {
		t.Fatalf("open host filter popover: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)

	// Filter via search query to narrow down to gpu-node-07.
	app.overview.hostSearch.Set("gpu-node-07")
	settleFrames(tt)
	if !tt.HasText("gpu-node-07") || tt.HasText("gpu-node-01") {
		t.Fatalf("expected search to narrow host list to gpu-node-07, texts=%v", tt.Texts())
	}
	if err := tt.Click("gpu-node-07"); err != nil {
		t.Fatalf("select filtered host gpu-node-07: %v", err)
	}
	tt.Advance(150 * time.Millisecond)
	settleFrames(tt)

	if got := app.overview.hostFilter.Peek(); got != "h-gpu-07" {
		t.Fatalf("expected hostFilter h-gpu-07, got %q", got)
	}
	if app.overview.hostMenuOpen.Peek() {
		t.Fatalf("expected host filter popover to close after selection")
	}
	if !tt.HasText("gpu-node-07") {
		t.Fatalf("expected trigger pill to display selected host gpu-node-07")
	}
}

func TestOverviewScreenshots(t *testing.T) {
	if os.Getenv("SHOAL_WRITE_OVERVIEW_SCREENSHOTS") == "" {
		t.Skip("set SHOAL_WRITE_OVERVIEW_SCREENSHOTS=1 to capture screenshots")
	}
	for _, tc := range []struct {
		name  string
		theme ThemeMode
		path  string
	}{
		{"light", ThemeLight, "/tmp/overview-light.png"},
		{"dark", ThemeDark, "/tmp/overview-dark.png"},
	} {
		stub := newOverviewStubClient()
		app := NewApp(stub, Options{Lang: LangZH, Theme: tc.theme})
		app.overview.undoWindow = 5 * time.Second
		tt := newUITester(t, app.View, 1280, 800)
		settleFrames(tt)

		app.visitOverview()
		waitForUI(t, tt, 2*time.Second, "overview loaded", func() bool {
			return len(app.overview.snapshot.Peek().Approvals) == 3
		})
		app.selectAllSafeApprovals()
		app.openOverviewContextDrawer(overviewDrawerTarget{
			sessionKey:   client.SessionKey{HostID: "h-remote", SessionID: "s-cache"},
			sessionTitle: "Claude · build/cache",
			provider:     client.ProviderClaude,
			hostName:     "dev-linux-01",
		}, 0)
		waitForUI(t, tt, 2*time.Second, "drawer loaded", func() bool {
			return app.overview.drawerOpen.Peek() && !app.overview.drawerLoading.Peek() && len(app.overview.drawerDiffs.Peek()) > 0
		})
		app.ctx.AddToast(myui.Toast{
			ID:      "preview-undo-toast",
			Title:   "已允许 1 项安全授权",
			Type:    "success",
			Action:  "撤回 (1.2s)",
			Timeout: 5 * time.Second,
		})
		tt.Advance(300 * time.Millisecond)
		settleFrames(tt)

		img := tt.Image()
		f, err := os.Create(tc.path)
		if err != nil {
			t.Fatalf("create %s: %v", tc.path, err)
		}
		if err := png.Encode(f, img); err != nil {
			f.Close()
			t.Fatalf("encode %s: %v", tc.path, err)
		}
		f.Close()
		tt.Close()
	}

	// Also capture the opened multi-host filter popover (10 hosts + search bar).
	stub := newOverviewStubClient()
	for i := 1; i <= 7; i++ {
		stub.hosts = append(stub.hosts, client.Host{
			ID:        fmt.Sprintf("h-gpu-%02d", i),
			Name:      fmt.Sprintf("gpu-node-%02d", i),
			Kind:      client.HostRemote,
			ConnState: client.ConnConnected,
		})
	}
	app := NewApp(stub, Options{Lang: LangZH, Theme: ThemeLight})
	tt := newUITester(t, app.View, 1280, 800)
	settleFrames(tt)
	app.visitOverview()
	waitForUI(t, tt, 2*time.Second, "overview loaded", func() bool {
		return app.overviewOpen.Peek() && len(app.hosts.Peek()) == 10
	})
	settleFrames(tt)
	if err := tt.Click("全部主机 (10)"); err != nil {
		t.Fatalf("open host filter popover: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)
	img := tt.Image()
	f, err := os.Create("/tmp/overview-hosts-popover.png")
	if err != nil {
		t.Fatalf("create popover screenshot: %v", err)
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		t.Fatalf("encode popover screenshot: %v", err)
	}
	f.Close()
	tt.Close()
}
