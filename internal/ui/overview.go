package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

const (
	overviewTabReview   = 0
	overviewTabPanorama = 1
	overviewTabResolved = 2

	defaultApprovalUndoWindow = 1200 * time.Millisecond
)

var (
	overviewTitleCopy           = [2]string{"总览", "Overview"}
	overviewTabReviewCopy       = [2]string{"待评审", "Review"}
	overviewTabPanoramaCopy     = [2]string{"全景", "Panorama"}
	overviewTabResolvedCopy     = [2]string{"已处理", "Resolved"}
	overviewAllHostsCopy        = [2]string{"全部主机", "All hosts"}
	overviewAllHostsCountFmt    = [2]string{"全部主机 (%d)", "All hosts (%d)"}
	overviewHostFilterCopy      = [2]string{"筛选主机", "Filter host"}
	overviewHostSearchCopy      = [2]string{"搜索主机…", "Search hosts…"}
	overviewHostNoMatchCopy     = [2]string{"未找到匹配的主机", "No matching hosts"}
	overviewOnlineSummaryFmt    = [2]string{"%d/%d 在线", "%d/%d online"}
	overviewLocalCopy           = [2]string{"本地", "Local"}
	overviewRemoteCopy          = [2]string{"远程", "Remote"}
	overviewBlockingCopy        = [2]string{"阻塞待批", "Blocking approvals"}
	overviewDeliveryCopy        = [2]string{"交付与评审", "Delivery & review"}
	overviewFailureCopy         = [2]string{"异常待决策", "Failures & exceptions"}
	overviewSelectAllSafeCopy   = [2]string{"选择所有安全授权", "Select all safe permissions"}
	overviewSelectedSafeFmt     = [2]string{"已选 %d 项安全授权", "%d safe selected"}
	overviewBatchAllowFmt       = [2]string{"批量允许一次 (%d)", "Allow once (%d)"}
	overviewBatchGuardHintCopy  = [2]string{"风险与破坏性操作需逐条审阅", "Risky & destructive actions require individual review"}
	overviewLockTooltipCopy     = [2]string{"风险或破坏性操作不可批量勾选", "Risky or destructive actions cannot be batch-selected"}
	overviewPreviewDiffCopy     = [2]string{"预览 Diff", "Preview Diff"}
	overviewAllowOnceCopy       = [2]string{"允许一次", "Allow once"}
	overviewDenyCopy            = [2]string{"拒绝", "Deny"}
	overviewUndoCopy            = [2]string{"撤回", "Undo"}
	overviewUndoToastActionCopy = [2]string{"撤回 (1.2s)", "Undo (1.2s)"}
	overviewMarkAcceptedCopy    = [2]string{"标记已验收", "Mark accepted"}
	overviewOpenSessionCopy     = [2]string{"打开会话", "Open session"}
	overviewReopenCopy          = [2]string{"重新打开", "Reopen"}
	overviewRetryCopy           = [2]string{"重试", "Retry"}
	overviewPendingPillFmt      = [2]string{"%d 项待处理", "%d pending"}
	overviewAllClearCopy        = [2]string{"当前没有待处理项", "All clear — nothing waiting for review"}
	overviewAllClearSubCopy     = [2]string{"所有主机的阻塞审批、交付验收与运行异常都会汇集在这里。", "Blocking approvals, completed deliveries, and failures across hosts appear here."}
	overviewOnlineHostsCopy     = [2]string{"在线主机", "Online hosts"}
	overviewRunningSessCopy     = [2]string{"运行中会话", "Running sessions"}
	overviewPendingItemsCopy    = [2]string{"待处理项", "Pending items"}
	overviewRecentDelivCopy     = [2]string{"近 24h 交付", "24h deliveries"}
	overviewScheduledTasksCopy  = [2]string{"定时任务", "Scheduled tasks"}
	overviewScheduledEmptyCopy  = [2]string{"当前 Engine 暂未上报定时任务指标。", "No scheduled task metrics reported by Engine yet."}
	overviewQuotaCopy           = [2]string{"额度水位", "Quota & usage"}
	overviewQuotaEmptyCopy      = [2]string{"当前 Engine 暂未上报额度水位指标。", "No quota usage metrics reported by Engine yet."}
	overviewDayTodayCopy        = [2]string{"今天", "Today"}
	overviewDayYesterdayCopy    = [2]string{"昨天", "Yesterday"}
	overviewDayEarlierCopy      = [2]string{"更早", "Earlier"}
	overviewNoResolvedCopy      = [2]string{"暂无已处理记录", "No resolved items yet"}
	overviewAcceptedBadgeCopy   = [2]string{"已验收", "Accepted"}
	overviewReadOnlyOfflineCopy = [2]string{"离线只读", "Offline · read-only"}
	overviewConflictToastCopy   = [2]string{"该审批已在其他设备处理，已同步最新状态", "Already resolved on another device; synced latest state"}
	overviewOfflineErrCopy      = [2]string{"主机离线，无法提交远程审批", "Host is offline; remote approval submission is disabled"}
	overviewSubmittingCopy      = [2]string{"即将提交…", "Submitting…"}
)

type overviewApprovalKey struct {
	session    client.SessionKey
	approvalID string
}

type overviewPendingCommit struct {
	id        string
	items     []client.InboxApprovalItem
	approve   bool
	toastID   string
	timer     *time.Timer
	cancelled bool
	mu        sync.Mutex
}

type overviewAcceptedDelivery struct {
	item       client.InboxDeliveryItem
	acceptedAt time.Time
}

type overviewDrawerTarget struct {
	sessionKey   client.SessionKey
	sessionTitle string
	provider     client.Provider
	hostName     string
}

type overviewUI struct {
	tab          *myui.Signal[int]
	hostFilter   *myui.Signal[string]
	hostMenuOpen *myui.Signal[bool]
	hostSearch   *myui.Signal[string]
	snapshot     *myui.Signal[client.InboxSnapshot]
	loading      *myui.Signal[bool]
	refreshGen   uint64

	// Safe-only batch selection state.
	selectedSafe map[overviewApprovalKey]bool
	selectedRev  *myui.Signal[int]

	// 1.2s undo buffer queue.
	undoWindow        time.Duration
	pendingCommits    map[string]*overviewPendingCommit
	pendingByApproval map[overviewApprovalKey]string
	pendingRev        *myui.Signal[int]
	commitSeq         uint64

	// Local resolved overlays (accepted deliveries & locally committed approvals).
	acceptedDeliveries map[client.SessionKey]overviewAcceptedDelivery
	reopenedDeliveries map[client.SessionKey]bool
	localResolved      []client.InboxResolvedItem
	resolvedRev        *myui.Signal[int]

	// Right-hand on-demand 380px context drawer state.
	drawerOpen         *myui.Signal[bool]
	drawerTab          *myui.Signal[int] // 0 = Diff, 1 = Recent thread
	drawerTarget       *myui.Signal[overviewDrawerTarget]
	drawerLoading      *myui.Signal[bool]
	drawerDiffs        *myui.Signal[[]*diffEntry]
	drawerSelectedDiff *myui.Signal[string]
	drawerItems        *myui.Signal[[]client.Item]
	drawerLoadGen      uint64
}

func newOverviewUI() overviewUI {
	return overviewUI{
		tab:                myui.NewSignal(overviewTabReview),
		hostFilter:         myui.NewSignal(""),
		hostMenuOpen:       myui.NewSignal(false),
		hostSearch:         myui.NewSignal(""),
		snapshot:           myui.NewSignalFunc(client.InboxSnapshot{}, nil),
		loading:            myui.NewSignal(false),
		selectedSafe:       make(map[overviewApprovalKey]bool),
		selectedRev:        myui.NewSignal(0),
		undoWindow:         defaultApprovalUndoWindow,
		pendingCommits:     make(map[string]*overviewPendingCommit),
		pendingByApproval:  make(map[overviewApprovalKey]string),
		pendingRev:         myui.NewSignal(0),
		acceptedDeliveries: make(map[client.SessionKey]overviewAcceptedDelivery),
		reopenedDeliveries: make(map[client.SessionKey]bool),
		resolvedRev:        myui.NewSignal(0),
		drawerOpen:         myui.NewSignal(false),
		drawerTab:          myui.NewSignal(0),
		drawerTarget:       myui.NewSignal(overviewDrawerTarget{}),
		drawerLoading:      myui.NewSignal(false),
		drawerDiffs:        myui.NewSignalFunc[[]*diffEntry](nil, nil),
		drawerSelectedDiff: myui.NewSignal(""),
		drawerItems:        myui.NewSignalFunc[[]client.Item](nil, nil),
	}
}

func (a *App) cancelAllOverviewPendingCommits() {
	shell := a.shellApp()
	for id, pc := range shell.overview.pendingCommits {
		pc.mu.Lock()
		pc.cancelled = true
		if pc.timer != nil {
			pc.timer.Stop()
		}
		pc.mu.Unlock()
		delete(shell.overview.pendingCommits, id)
	}
	clear(shell.overview.pendingByApproval)
}

func (a *App) overviewPendingCount() int {
	shell := a.shellApp()
	snap := shell.overview.snapshot.Get()
	_ = shell.overview.resolvedRev.Get()
	count := len(snap.Approvals) + len(snap.Failures)
	for _, d := range snap.Deliveries {
		if _, accepted := shell.overview.acceptedDeliveries[d.SessionKey]; !accepted || shell.overview.reopenedDeliveries[d.SessionKey] {
			count++
		}
	}
	return count
}

func (a *App) resolveDefaultOverviewTab(snap client.InboxSnapshot) int {
	pending := len(snap.Approvals) + len(snap.Failures)
	for _, d := range snap.Deliveries {
		if _, accepted := a.overview.acceptedDeliveries[d.SessionKey]; !accepted || a.overview.reopenedDeliveries[d.SessionKey] {
			pending++
		}
	}
	if pending > 0 {
		return overviewTabReview
	}
	return overviewTabPanorama
}

func (a *App) refreshOverviewInbox(pickDefaultTab bool) {
	shell := a.shellApp()
	shell.overview.refreshGen++
	gen := shell.overview.refreshGen
	shell.overview.loading.Set(true)
	shell.runAsync(func() func() {
		snap, err := client.BuildInboxSnapshot(context.Background(), shell.client)
		return func() {
			if gen != shell.overview.refreshGen {
				return
			}
			shell.overview.loading.Set(false)
			if err != nil {
				return
			}
			shell.overview.snapshot.Set(snap)
			shell.pruneSafeSelection(snap)
			if pickDefaultTab {
				shell.overview.tab.Set(shell.resolveDefaultOverviewTab(snap))
			}
		}
	})
}

func (a *App) pruneSafeSelection(snap client.InboxSnapshot) {
	valid := make(map[overviewApprovalKey]bool, len(snap.Approvals))
	for _, item := range snap.Approvals {
		if client.IsBatchEligible(item.Approval) {
			valid[overviewApprovalKey{session: item.SessionKey, approvalID: item.Approval.ID}] = true
		}
	}
	changed := false
	for k := range a.overview.selectedSafe {
		if !valid[k] {
			delete(a.overview.selectedSafe, k)
			changed = true
		}
	}
	if changed {
		a.overview.selectedRev.Set(a.overview.selectedRev.Peek() + 1)
	}
}

func (a *App) overviewVisibleApprovals(snap client.InboxSnapshot, hostFilter string) []client.InboxApprovalItem {
	if hostFilter == "" {
		return snap.Approvals
	}
	out := make([]client.InboxApprovalItem, 0, len(snap.Approvals))
	for _, item := range snap.Approvals {
		if item.SessionKey.HostID == hostFilter {
			out = append(out, item)
		}
	}
	return out
}

func (a *App) overviewVisibleDeliveries(snap client.InboxSnapshot, hostFilter string) []client.InboxDeliveryItem {
	out := make([]client.InboxDeliveryItem, 0, len(snap.Deliveries))
	for _, d := range snap.Deliveries {
		if hostFilter != "" && d.SessionKey.HostID != hostFilter {
			continue
		}
		if _, accepted := a.overview.acceptedDeliveries[d.SessionKey]; accepted && !a.overview.reopenedDeliveries[d.SessionKey] {
			continue
		}
		out = append(out, d)
	}
	return out
}

func (a *App) overviewVisibleFailures(snap client.InboxSnapshot, hostFilter string) []client.InboxFailureItem {
	if hostFilter == "" {
		return snap.Failures
	}
	out := make([]client.InboxFailureItem, 0, len(snap.Failures))
	for _, f := range snap.Failures {
		if f.SessionKey.HostID == hostFilter {
			out = append(out, f)
		}
	}
	return out
}

func (a *App) toggleSafeApprovalSelection(item client.InboxApprovalItem) {
	// Guardrail: strictly forbid risky/destructive/non-pending items from entering batch selection.
	if !client.IsBatchEligible(item.Approval) {
		return
	}
	key := overviewApprovalKey{session: item.SessionKey, approvalID: item.Approval.ID}
	if _, pending := a.overview.pendingByApproval[key]; pending {
		return
	}
	if a.overview.selectedSafe[key] {
		delete(a.overview.selectedSafe, key)
	} else {
		a.overview.selectedSafe[key] = true
	}
	a.overview.selectedRev.Set(a.overview.selectedRev.Peek() + 1)
}

func (a *App) selectAllSafeApprovals() {
	snap := a.overview.snapshot.Peek()
	hostFilter := a.overview.hostFilter.Peek()
	visible := a.overviewVisibleApprovals(snap, hostFilter)

	eligible := make([]overviewApprovalKey, 0)
	allSelected := true
	for _, item := range visible {
		if !client.IsBatchEligible(item.Approval) {
			continue
		}
		key := overviewApprovalKey{session: item.SessionKey, approvalID: item.Approval.ID}
		if _, pending := a.overview.pendingByApproval[key]; pending {
			continue
		}
		eligible = append(eligible, key)
		if !a.overview.selectedSafe[key] {
			allSelected = false
		}
	}
	if len(eligible) == 0 {
		return
	}
	if allSelected {
		for _, k := range eligible {
			delete(a.overview.selectedSafe, k)
		}
	} else {
		for _, k := range eligible {
			a.overview.selectedSafe[k] = true
		}
	}
	a.overview.selectedRev.Set(a.overview.selectedRev.Peek() + 1)
}

func (a *App) batchApproveSelectedSafe() {
	snap := a.overview.snapshot.Peek()
	hostFilter := a.overview.hostFilter.Peek()
	visible := a.overviewVisibleApprovals(snap, hostFilter)

	var batch []client.InboxApprovalItem
	for _, item := range visible {
		// Defense-in-depth guardrail: never allow non-safe approvals into batch execution.
		if !client.IsBatchEligible(item.Approval) {
			continue
		}
		key := overviewApprovalKey{session: item.SessionKey, approvalID: item.Approval.ID}
		if !a.overview.selectedSafe[key] {
			continue
		}
		if _, pending := a.overview.pendingByApproval[key]; pending {
			continue
		}
		if a.hostByIDPeek(item.SessionKey.HostID).ConnState != client.ConnConnected {
			continue
		}
		batch = append(batch, item)
	}
	if len(batch) == 0 {
		return
	}
	for _, item := range batch {
		delete(a.overview.selectedSafe, overviewApprovalKey{session: item.SessionKey, approvalID: item.Approval.ID})
	}
	a.overview.selectedRev.Set(a.overview.selectedRev.Peek() + 1)
	a.enqueueOverviewApprovalCommit(batch, true)
}

func (a *App) enqueueOverviewApprovalCommit(items []client.InboxApprovalItem, approve bool) {
	if len(items) == 0 {
		return
	}
	lang := a.lang.Peek()
	// Filter out offline hosts; offline hosts are strictly read-only.
	connected := make([]client.InboxApprovalItem, 0, len(items))
	for _, it := range items {
		if a.hostByIDPeek(it.SessionKey.HostID).ConnState != client.ConnConnected {
			a.notifyToast(overviewOfflineErrCopy[lang], "warning")
			continue
		}
		key := overviewApprovalKey{session: it.SessionKey, approvalID: it.Approval.ID}
		if _, already := a.overview.pendingByApproval[key]; already {
			continue
		}
		connected = append(connected, it)
	}
	if len(connected) == 0 {
		return
	}

	a.overview.commitSeq++
	commitID := fmt.Sprintf("ovc-%d", a.overview.commitSeq)
	toastID := "overview-undo-" + commitID
	pc := &overviewPendingCommit{
		id:      commitID,
		items:   connected,
		approve: approve,
		toastID: toastID,
	}
	a.overview.pendingCommits[commitID] = pc
	for _, it := range connected {
		a.overview.pendingByApproval[overviewApprovalKey{session: it.SessionKey, approvalID: it.Approval.ID}] = commitID
	}
	a.overview.pendingRev.Set(a.overview.pendingRev.Peek() + 1)

	window := a.overview.undoWindow
	if window <= 0 {
		window = defaultApprovalUndoWindow
	}
	pc.timer = time.AfterFunc(window, func() {
		a.postUI(func() {
			a.flushOverviewApprovalCommit(commitID)
		})
	})

	if a.ctx != nil {
		title := overviewUndoToastTitle(lang, len(connected), approve)
		kind := "success"
		if !approve {
			kind = "warning"
		}
		a.ctx.AddToast(myui.Toast{
			ID:      toastID,
			Title:   title,
			Type:    kind,
			Timeout: window + 300*time.Millisecond,
			Action:  overviewUndoToastActionCopy[lang],
			OnAction: func() {
				a.undoOverviewApprovalCommit(commitID)
			},
		})
	}
}

func overviewUndoToastTitle(lang Lang, count int, approve bool) string {
	if lang == LangZH {
		if approve {
			return fmt.Sprintf("已允许 %d 项授权", count)
		}
		return fmt.Sprintf("已拒绝 %d 项授权", count)
	}
	if approve {
		if count == 1 {
			return "Allowed 1 permission"
		}
		return fmt.Sprintf("Allowed %d permissions", count)
	}
	if count == 1 {
		return "Denied 1 permission"
	}
	return fmt.Sprintf("Denied %d permissions", count)
}

func (a *App) undoOverviewApprovalCommit(commitID string) bool {
	pc, ok := a.overview.pendingCommits[commitID]
	if !ok {
		return false
	}
	pc.mu.Lock()
	if pc.cancelled {
		pc.mu.Unlock()
		return false
	}
	pc.cancelled = true
	if pc.timer != nil {
		pc.timer.Stop()
	}
	pc.mu.Unlock()

	delete(a.overview.pendingCommits, commitID)
	for _, it := range pc.items {
		delete(a.overview.pendingByApproval, overviewApprovalKey{session: it.SessionKey, approvalID: it.Approval.ID})
	}
	a.overview.pendingRev.Set(a.overview.pendingRev.Peek() + 1)
	return true
}

func (a *App) flushOverviewApprovalCommit(commitID string) {
	pc, ok := a.overview.pendingCommits[commitID]
	if !ok {
		return
	}
	pc.mu.Lock()
	if pc.cancelled {
		pc.mu.Unlock()
		return
	}
	pc.cancelled = true
	pc.mu.Unlock()

	delete(a.overview.pendingCommits, commitID)
	for _, it := range pc.items {
		delete(a.overview.pendingByApproval, overviewApprovalKey{session: it.SessionKey, approvalID: it.Approval.ID})
	}
	a.overview.pendingRev.Set(a.overview.pendingRev.Peek() + 1)

	items := pc.items
	approve := pc.approve
	a.runAsync(func() func() {
		var conflict bool
		var firstErr error
		resolvedNow := make([]client.InboxResolvedItem, 0, len(items))
		now := time.Now().UTC()
		dec := client.ApprovalDenied
		if approve {
			dec = client.ApprovalApproved
		}
		for _, it := range items {
			err := a.client.ResolveApproval(context.Background(), it.SessionKey, it.Approval.ID, approve)
			if err != nil {
				if errors.Is(err, client.ErrApprovalMissing) {
					conflict = true
				} else if firstErr == nil {
					firstErr = err
				}
				continue
			}
			resolvedNow = append(resolvedNow, client.InboxResolvedItem{
				ID:            it.Approval.ID,
				SessionKey:    it.SessionKey,
				SessionTitle:  it.SessionTitle,
				Provider:      it.Provider,
				HostName:      it.Approval.HostName,
				HostKind:      it.HostKind,
				WorkspaceName: it.Approval.WorkspaceName,
				ToolName:      it.Approval.ToolName,
				Command:       it.Approval.Command,
				RiskTier:      it.RiskTier,
				Decision:      dec,
				ResolvedAt:    now,
			})
		}
		return func() {
			if len(resolvedNow) > 0 {
				a.overview.localResolved = append(resolvedNow, a.overview.localResolved...)
				a.overview.resolvedRev.Set(a.overview.resolvedRev.Peek() + 1)
			}
			if conflict {
				a.notifyToast(overviewConflictToastCopy[a.lang.Peek()], "warning")
			} else if firstErr != nil {
				a.setClientErr(firstErr)
			}
			a.refreshOverviewInbox(false)
		}
	})
}

func (a *App) markDeliveryAccepted(d client.InboxDeliveryItem) {
	delete(a.overview.reopenedDeliveries, d.SessionKey)
	a.overview.acceptedDeliveries[d.SessionKey] = overviewAcceptedDelivery{
		item:       d,
		acceptedAt: time.Now().UTC(),
	}
	a.overview.resolvedRev.Set(a.overview.resolvedRev.Peek() + 1)
}

func (a *App) reopenAcceptedDelivery(key client.SessionKey) {
	delete(a.overview.acceptedDeliveries, key)
	a.overview.reopenedDeliveries[key] = true
	a.overview.resolvedRev.Set(a.overview.resolvedRev.Peek() + 1)
}

func (a *App) jumpFromOverviewToSession(key client.SessionKey) {
	if key.HostID == "" || key.SessionID == "" {
		return
	}
	a.overview.drawerOpen.Set(false)
	a.selectSessionInFocusedPane(key, a.isMobileViewportPeek())
}

func (a *App) retryFailedSessionFromOverview(f client.InboxFailureItem) {
	if a.hostByIDPeek(f.SessionKey.HostID).ConnState != client.ConnConnected {
		a.notifyToast(overviewOfflineErrCopy[a.lang.Peek()], "warning")
		return
	}
	a.jumpFromOverviewToSession(f.SessionKey)
}

// overviewWorkbench renders the center inset Overview & Inbox pane matching the Rhea Neutral design.
func (a *App) overviewWorkbench() {
	myui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(colCanvasBg),
	).Children(func() {
		a.overviewHeaderRow()
		myui.Dynamic(func() {
			switch a.overview.tab.Get() {
			case overviewTabPanorama:
				a.overviewPanoramaBody()
			case overviewTabResolved:
				a.overviewResolvedBody()
			default:
				a.overviewReviewBody()
			}
		})
	})
}

func (a *App) overviewHeaderRow() {
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
		s.Width(s.Fill), s.MinHeight(46), s.Padding(8, 16), s.Gap(10), s.Wrap(true), s.NoShrink(true),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
	).Children(func() {
		// Left: Segmented 3-perspective tabs (待评审 / 全景 / 已处理)
		segmentedTrack(false, func() {
			segmentedTab(func() string { return overviewTabReviewCopy[a.lang.Get()] }, func() bool {
				return a.overview.tab.Get() == overviewTabReview
			}, func() { a.overview.tab.Set(overviewTabReview) })
			segmentedTab(func() string { return overviewTabPanoramaCopy[a.lang.Get()] }, func() bool {
				return a.overview.tab.Get() == overviewTabPanorama
			}, func() { a.overview.tab.Set(overviewTabPanorama) })
			segmentedTab(func() string { return overviewTabResolvedCopy[a.lang.Get()] }, func() bool {
				return a.overview.tab.Get() == overviewTabResolved
			}, func() { a.overview.tab.Set(overviewTabResolved) })
		})

		// Right: Compact host filter selector (scales cleanly to many hosts via popover/sheet + search)
		a.overviewHostFilterPicker()
	})
}

const overviewHostSearchThreshold = 6

func (a *App) overviewHostPendingCounts(snap client.InboxSnapshot) map[string]int {
	counts := make(map[string]int)
	for _, ap := range snap.Approvals {
		counts[ap.SessionKey.HostID]++
	}
	for _, d := range snap.Deliveries {
		if _, accepted := a.overview.acceptedDeliveries[d.SessionKey]; !accepted || a.overview.reopenedDeliveries[d.SessionKey] {
			counts[d.SessionKey.HostID]++
		}
	}
	for _, f := range snap.Failures {
		counts[f.SessionKey.HostID]++
	}
	return counts
}

func (a *App) overviewHostFilterPicker() {
	myui.Dynamic(func() {
		hosts := a.hosts.Get()
		curFilter := a.overview.hostFilter.Get()
		lang := a.lang.Get()
		if len(hosts) == 0 {
			return
		}

		var selectedHost *client.Host
		for i := range hosts {
			if hosts[i].ID == curFilter {
				selectedHost = &hosts[i]
				break
			}
		}

		// Single host: show a quiet static badge instead of a redundant dropdown.
		if len(hosts) == 1 {
			h := hosts[0]
			hostIcon := icLaptop
			if h.Kind == client.HostRemote {
				hostIcon = icServer
			}
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
				s.Height(28), s.Padding(0, 10), s.Radius(rheaRadiusControl),
				s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
				s.NoShrink(true),
			).Children(func() {
				glyph(hostIcon, 12.5, colTextSecondary)
				myui.Text(h.Name).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.MaxLines(1))
			})
			return
		}

		active := selectedHost != nil
		triggerIcon := icServer
		triggerLabel := fmt.Sprintf(overviewAllHostsCountFmt[lang], len(hosts))
		if active {
			triggerLabel = selectedHost.Name
			if selectedHost.Kind == client.HostLocal {
				triggerIcon = icLaptop
			}
		}

		bg, border, iconCol := colSurfaceSubtle, colControlBorder, colTextSecondary
		if active {
			bg, border, iconCol = colRowSelected, colHairlineFirm, s.Palette.Text
		}
		pill := myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
			s.Height(28), s.Padding(0, 10), s.Radius(rheaRadiusControl),
			s.Background(bg), s.BorderWidth(1), s.BorderColor(border),
			s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
			s.Cursor(s.CursorPointer), s.NoShrink(true), colorMotion(),
		).Focusable().Role(myui.RoleButton).Label(triggerLabel).Expanded(a.overview.hostMenuOpen.Get).
			OnClick(func() {
				next := !a.overview.hostMenuOpen.Peek()
				if next {
					a.overview.hostSearch.Set("")
				}
				a.overview.hostMenuOpen.Set(next)
			})
		pill.Children(func() {
			glyph(triggerIcon, 12.5, iconCol)
			myui.Text(triggerLabel).Style(
				s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text),
				s.MaxLines(1), s.MaxWidth(160), s.NoWrap(true),
			)
			glyph(icChevDown, 12, colTextTertiary)
		})

		kind := sheetActions
		showSearch := len(hosts) > overviewHostSearchThreshold
		if showSearch {
			kind = sheetList
		}
		adaptivePicker(pill, a.overview.hostMenuOpen, overviewHostFilterCopy[lang], kind, lang, func(panel myui.Element) {
			panel.Style(pickerSurface(), s.MinWidth(240), s.MaxWidth(320))
			if showSearch {
				embeddedSearch(a.overview.hostSearch, func() string { return overviewHostSearchCopy[a.lang.Get()] }, lang, false)
			}
			myui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(280)).Children(func() {
				myui.Dynamic(func() {
					allHosts := a.hosts.Get()
					activeID := a.overview.hostFilter.Get()
					snap := a.overview.snapshot.Get()
					_ = a.overview.resolvedRev.Get()
					curLang := a.lang.Get()
					cp := a.str()
					q := strings.ToLower(strings.TrimSpace(a.overview.hostSearch.Get()))

					pendingByHost := a.overviewHostPendingCounts(snap)
					onlineCount := 0
					for _, h := range allHosts {
						if h.ConnState == client.ConnConnected {
							onlineCount++
						}
					}

					myui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
						if q == "" {
							allSub := fmt.Sprintf(overviewOnlineSummaryFmt[curLang], onlineCount, len(allHosts))
							popOptionRow(overviewAllHostsCopy[curLang], allSub, activeID == "", func() {
								a.overview.hostFilter.Set("")
								a.overview.hostMenuOpen.Set(false)
							})
							myui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(colHairline), s.Margin(2, 6))
						}

						matched := 0
						for _, h := range allHosts {
							h := h
							kindTag := overviewLocalCopy[curLang]
							if h.Kind == client.HostRemote {
								kindTag = overviewRemoteCopy[curLang]
							}
							conn := connLabel(cp, h.ConnState)
							if q != "" {
								hay := strings.ToLower(h.Name + " " + h.OS + " " + kindTag + " " + conn)
								if !strings.Contains(hay, q) {
									continue
								}
							}
							matched++
							sub := kindTag + " · " + conn
							if n := pendingByHost[h.ID]; n > 0 {
								sub += " · " + fmt.Sprintf(overviewPendingPillFmt[curLang], n)
							}
							popOptionRow(h.Name, sub, activeID == h.ID, func() {
								a.overview.hostFilter.Set(h.ID)
								a.overview.hostMenuOpen.Set(false)
							})
						}
						if matched == 0 && q != "" {
							myui.Row().Style(s.Width(s.Fill), s.Padding(12, 10), s.Justify(s.Center)).Children(func() {
								myui.Text(overviewHostNoMatchCopy[curLang]).Style(s.FontSize(12), s.TextColor(colTextTertiary))
							})
						}
					})
				})
			})
		}, myui.Placement{Side: myui.SideBottom, Align: s.End, Offset: 4})
	})
}

func (a *App) overviewReviewBody() {
	myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		a.overviewBatchBar()
		myui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			myui.Dynamic(func() {
				snap := a.overview.snapshot.Get()
				hostFilter := a.overview.hostFilter.Get()
				_ = a.overview.selectedRev.Get()
				_ = a.overview.pendingRev.Get()
				_ = a.overview.resolvedRev.Get()
				_ = a.overview.drawerTarget.Get()
				_ = a.overview.drawerOpen.Get()
				lang := a.lang.Get()
				cp := a.str()

				approvals := a.overviewVisibleApprovals(snap, hostFilter)
				deliveries := a.overviewVisibleDeliveries(snap, hostFilter)
				failures := a.overviewVisibleFailures(snap, hostFilter)

				if len(approvals) == 0 && len(deliveries) == 0 && len(failures) == 0 {
					myui.Column().Style(
						s.Width(s.Fill), s.Padding(48, 24), s.Align(s.Center), s.Justify(s.Center), s.Gap(8),
					).Children(func() {
						emptyMessage(icDone, overviewAllClearCopy[lang], overviewAllClearSubCopy[lang])
					})
					return
				}

				myui.Column().Style(s.Width(s.Fill), s.Padding(16), s.Gap(20)).Children(func() {
					if len(approvals) > 0 {
						a.overviewSectionHeading(fmt.Sprintf("%s (%d)", overviewBlockingCopy[lang], len(approvals)))
						myui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
							for _, item := range approvals {
								a.overviewApprovalCard(cp, lang, item)
							}
						})
					}
					if len(deliveries) > 0 {
						a.overviewSectionHeading(fmt.Sprintf("%s (%d)", overviewDeliveryCopy[lang], len(deliveries)))
						myui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
							for _, d := range deliveries {
								a.overviewDeliveryCard(lang, d)
							}
						})
					}
					if len(failures) > 0 {
						a.overviewSectionHeading(fmt.Sprintf("%s (%d)", overviewFailureCopy[lang], len(failures)))
						myui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
							for _, f := range failures {
								a.overviewFailureCard(lang, f)
							}
						})
					}
				})
			})
		})
	})
}

func (a *App) overviewBatchBar() {
	myui.Dynamic(func() {
		snap := a.overview.snapshot.Get()
		hostFilter := a.overview.hostFilter.Get()
		_ = a.overview.selectedRev.Get()
		_ = a.overview.pendingRev.Get()
		lang := a.lang.Get()

		visible := a.overviewVisibleApprovals(snap, hostFilter)
		if len(visible) == 0 {
			return
		}
		safeCount := 0
		selectedCount := 0
		for _, item := range visible {
			if !client.IsBatchEligible(item.Approval) {
				continue
			}
			key := overviewApprovalKey{session: item.SessionKey, approvalID: item.Approval.ID}
			if _, pending := a.overview.pendingByApproval[key]; pending {
				continue
			}
			safeCount++
			if a.overview.selectedSafe[key] {
				selectedCount++
			}
		}

		allSafeSelected := safeCount > 0 && selectedCount == safeCount
		mixedSafeSelected := selectedCount > 0 && selectedCount < safeCount
		selectLabel := overviewSelectAllSafeCopy[lang]
		if selectedCount > 0 {
			selectLabel = fmt.Sprintf(overviewSelectedSafeFmt[lang], selectedCount)
		}

		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.Width(s.Fill), s.Padding(8, 16), s.Gap(10), s.Wrap(true), s.NoShrink(true),
			s.Background(colCanvasSubtle),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
		).Children(func() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10)).Children(func() {
				selectRow := myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4),
					s.When(safeCount == 0, s.Opacity(0.5)),
				)
				if safeCount > 0 {
					rowClickArea(selectRow, func() { a.selectAllSafeApprovals() })
				}
				selectRow.Children(func() {
					tristateCheckbox(allSafeSelected, mixedSafeSelected, selectLabel, "", func() {
						a.selectAllSafeApprovals()
					}).Disabled(safeCount == 0)
					myui.Text(selectLabel).Style(s.FontSize(12), s.FontWeight(s.Regular), s.TextColor(s.Palette.Text), s.NoWrap(true))
				})

				batchLabel := fmt.Sprintf(overviewBatchAllowFmt[lang], selectedCount)
				overviewPrimaryBtn(batchLabel, selectedCount == 0, func() {
					a.batchApproveSelectedSafe()
				})
			})
			myui.Text(overviewBatchGuardHintCopy[lang]).Style(s.FontSize(11.5), s.TextColor(colTextTertiary))
		})
	})
}

func (a *App) overviewSectionHeading(title string) {
	myui.Text(title).Role(myui.RoleHeading).Level(2).Style(
		s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary),
	)
}

func (a *App) overviewApprovalCard(cp copySet, lang Lang, item client.InboxApprovalItem) {
	key := overviewApprovalKey{session: item.SessionKey, approvalID: item.Approval.ID}
	eligible := client.IsBatchEligible(item.Approval)
	checked := eligible && a.overview.selectedSafe[key]
	commitID, isPendingCommit := a.overview.pendingByApproval[key]
	isPreviewed := a.overview.drawerOpen.Peek() && a.overview.drawerTarget.Peek().sessionKey == item.SessionKey

	borderCol := colHairline
	cardBg := colSurfaceRaised
	if isPendingCommit {
		borderCol = s.Palette.Warning.Alpha(0.28)
		cardBg = colWarnWash
	} else if isPreviewed {
		borderCol = colFocusBorder
		cardBg = colCanvasSubtle
	}

	myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Start), s.Gap(10),
		s.Width(s.Fill), s.Padding(12, 14), s.Radius(rheaRadiusPopover),
		s.Background(cardBg), s.BorderWidth(1), s.BorderColor(borderCol),
		s.Shadow(colCardShadow),
	).Children(func() {
		// Left: Checkbox (only for safe eligible approvals) OR Lock badge (for risky/destructive).
		if eligible {
			tristateCheckbox(
				checked, false,
				fmt.Sprintf("%s %s", overviewSelectAllSafeCopy[lang], item.Approval.Command),
				"",
				func() { a.toggleSafeApprovalSelection(item) },
			).Disabled(isPendingCommit)
		} else {
			myui.Row().Style(
				s.Width(minTargetSize), s.Height(minTargetSize),
				s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			).Tooltip(overviewLockTooltipCopy[lang]).Children(func() {
				myui.Row().Style(
					s.Width(18), s.Height(18), s.Radius(rheaRadiusKeycap),
					s.Align(s.Center), s.Justify(s.Center),
					s.Background(colCanvasSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
					s.NoShrink(true),
				).Children(func() {
					glyph(icLock, 11, colTextTertiary)
				})
			})
		}

		// Right: Content + metadata + actions
		myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(8)).Children(func() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Wrap(true), s.Width(s.Fill)).Children(func() {
				riskBadge(cp, item.RiskTier)
				actor := providerDisplayName(item.Provider)
				if actor == "" {
					actor = item.Approval.ToolName
				}
				actionPrefix := fmt.Sprintf("%s 想要运行命令 ·", actor)
				if lang == LangEN {
					actionPrefix = fmt.Sprintf("%s wants to run ·", actor)
				}
				myui.Text(actionPrefix).Style(s.FontSize(12.5), s.FontWeight(s.Regular), s.TextColor(colTextSecondary), s.NoWrap(true))

				cmdCol := s.Palette.Text
				if item.RiskTier == client.RiskDestructive {
					cmdCol = s.Palette.Danger
				}
				cmd := strings.TrimSpace(item.Approval.Command)
				if cmd == "" {
					cmd = item.Approval.ToolName
				}
				myui.Row().Style(
					s.Padding(2, 7), s.Radius(rheaRadiusKeycap),
					s.Background(colCanvasSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
					s.MinWidth(0), s.Shrink(1),
				).Children(func() {
					myui.Text(cmd).Style(s.Font("monospace"), s.FontSize(12), s.TextColor(cmdCol), s.MaxLines(1))
				})
			})

			if item.LastAssistant != "" {
				myui.Text(item.LastAssistant).Style(
					s.FontSize(12), s.TextColor(colTextSecondary), s.MaxLines(1),
				)
			}

			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
				s.Width(s.Fill), s.Gap(8), s.Wrap(true),
			).Children(func() {
				// Metadata: host + wait duration
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10)).Children(func() {
					hostIcon := icLaptop
					if item.HostKind == client.HostRemote {
						hostIcon = icServer
					}
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4)).Children(func() {
						glyph(hostIcon, 12.5, colTextTertiary)
						myui.Text(item.Approval.HostName).Style(s.FontSize(11.5), s.TextColor(colTextTertiary), s.NoWrap(true))
					})
					if waitText := formatWaitDuration(lang, item.Approval.CreatedAt); waitText != "" {
						myui.Text(waitText).Style(s.FontSize(11.5), s.TextColor(colTextTertiary), s.NoWrap(true))
					}
				})

				// Actions: Ghost for inspect, Elevated Secondary for approve, restrained Destructive for deny.
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6)).Children(func() {
					overviewGhostBtn(overviewPreviewDiffCopy[lang], false, func() {
						a.openOverviewContextDrawer(overviewDrawerTarget{
							sessionKey:   item.SessionKey,
							sessionTitle: item.SessionTitle,
							provider:     item.Provider,
							hostName:     item.Approval.HostName,
						}, 0)
					})
					if isPendingCommit {
						myui.Text(overviewSubmittingCopy[lang]).Style(s.FontSize(11.5), s.TextColor(s.Palette.Warning), s.NoWrap(true))
						overviewSecondaryBtn(overviewUndoCopy[lang], false, func() {
							a.undoOverviewApprovalCommit(commitID)
						})
					} else {
						overviewSecondaryBtn(overviewAllowOnceCopy[lang], item.HostOffline, func() {
							a.enqueueOverviewApprovalCommit([]client.InboxApprovalItem{item}, true)
						})
						overviewDangerBtn(overviewDenyCopy[lang], item.HostOffline, func() {
							a.enqueueOverviewApprovalCommit([]client.InboxApprovalItem{item}, false)
						})
					}
				})
			})
		})
	})
}

func (a *App) overviewDeliveryCard(lang Lang, d client.InboxDeliveryItem) {
	isPreviewed := a.overview.drawerOpen.Peek() && a.overview.drawerTarget.Peek().sessionKey == d.SessionKey
	borderCol := colHairline
	cardBg := colSurfaceRaised
	if isPreviewed {
		borderCol = colFocusBorder
		cardBg = colCanvasSubtle
	}
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
		s.Width(s.Fill), s.Padding(12, 14), s.Radius(rheaRadiusPopover), s.Gap(12), s.Wrap(true),
		s.Background(cardBg), s.BorderWidth(1), s.BorderColor(borderCol),
		s.Shadow(colCardShadow),
	).Children(func() {
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10), s.MinWidth(0), s.Grow(1)).Children(func() {
			myui.Row().Style(
				s.Width(28), s.Height(28), s.Radius(rheaRadiusControl),
				s.Align(s.Center), s.Justify(s.Center),
				s.Background(colSuccessWash), s.NoShrink(true),
			).Children(func() {
				glyph(icDone, 15, s.Palette.Success)
			})
			myui.Column().Style(s.MinWidth(0), s.Grow(1), s.Gap(3)).Children(func() {
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
					myui.Text(displaySessionTitle(a.strPeek(), d.SessionTitle)).Style(
						s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.MaxLines(1),
					)
					if d.DiffFiles > 0 {
						myui.Text(fmt.Sprintf("+%d", d.Additions)).Style(s.Font("monospace"), s.FontSize(11.5), s.TextColor(s.Palette.Success), s.NoWrap(true))
						myui.Text(fmt.Sprintf("-%d", d.Deletions)).Style(s.Font("monospace"), s.FontSize(11.5), s.TextColor(s.Palette.Danger), s.NoWrap(true))
						filesTxt := fmt.Sprintf("· %d 个文件", d.DiffFiles)
						if lang == LangEN {
							filesTxt = fmt.Sprintf("· %d files", d.DiffFiles)
						}
						myui.Text(filesTxt).Style(s.FontSize(11.5), s.TextColor(colTextSecondary), s.NoWrap(true))
					}
				})
				meta := fmt.Sprintf("%s · %s · %s", providerDisplayName(d.Provider), d.HostName, formatRelativeAgo(lang, d.UpdatedAt))
				if d.WorkspaceName != "" {
					meta = fmt.Sprintf("%s · %s · %s · %s", providerDisplayName(d.Provider), d.WorkspaceName, d.HostName, formatRelativeAgo(lang, d.UpdatedAt))
				}
				myui.Text(meta).Style(s.FontSize(11.5), s.TextColor(colTextTertiary), s.MaxLines(1))
			})
		})
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
			overviewGhostBtn(overviewPreviewDiffCopy[lang], false, func() {
				a.openOverviewContextDrawer(overviewDrawerTarget{
					sessionKey:   d.SessionKey,
					sessionTitle: d.SessionTitle,
					provider:     d.Provider,
					hostName:     d.HostName,
				}, 0)
			})
			overviewSecondaryBtn(overviewMarkAcceptedCopy[lang], false, func() {
				a.markDeliveryAccepted(d)
			})
			overviewGhostBtn(overviewOpenSessionCopy[lang], false, func() {
				a.jumpFromOverviewToSession(d.SessionKey)
			})
		})
	})
}

func (a *App) overviewFailureCard(lang Lang, f client.InboxFailureItem) {
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
		s.Width(s.Fill), s.Padding(12, 14), s.Radius(rheaRadiusPopover), s.Gap(12), s.Wrap(true),
		s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairline),
		s.Shadow(colCardShadow),
	).Children(func() {
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10), s.MinWidth(0), s.Grow(1)).Children(func() {
			myui.Row().Style(
				s.Width(28), s.Height(28), s.Radius(rheaRadiusControl),
				s.Align(s.Center), s.Justify(s.Center),
				s.Background(colWarnWash), s.NoShrink(true),
			).Children(func() {
				glyph(icAlert, 15, s.Palette.Warning)
			})
			myui.Column().Style(s.MinWidth(0), s.Grow(1), s.Gap(3)).Children(func() {
				title := displaySessionTitle(a.strPeek(), f.SessionTitle)
				myui.Text(fmt.Sprintf("%s · %s", title, f.HostName)).Style(
					s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.MaxLines(1),
				)
				errMsg := strings.TrimSpace(f.ErrorMessage)
				if errMsg == "" {
					errMsg = a.strPeek().StateError
				}
				myui.Text(fmt.Sprintf("%s · %s", errMsg, formatRelativeAgo(lang, f.UpdatedAt))).Style(
					s.FontSize(11.5), s.TextColor(colTextTertiary), s.MaxLines(1),
				)
			})
		})
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
			overviewSecondaryBtn(overviewRetryCopy[lang], f.HostOffline, func() {
				a.retryFailedSessionFromOverview(f)
			})
			overviewGhostBtn(overviewOpenSessionCopy[lang], false, func() {
				a.jumpFromOverviewToSession(f.SessionKey)
			})
		})
	})
}

func (a *App) overviewPanoramaBody() {
	myui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		myui.Dynamic(func() {
			hosts := a.hosts.Get()
			sessionsByH := a.sessionsByH.Get()
			snap := a.overview.snapshot.Get()
			hostFilter := a.overview.hostFilter.Get()
			_ = a.overview.resolvedRev.Get()
			lang := a.lang.Get()
			cp := a.str()

			onlineHosts := 0
			var disconnected []client.Host
			for _, h := range hosts {
				if h.ConnState == client.ConnConnected {
					onlineHosts++
				} else {
					disconnected = append(disconnected, h)
				}
			}

			var running []client.Session
			hostNames := make(map[string]string, len(hosts))
			for _, h := range hosts {
				hostNames[h.ID] = h.Name
				if hostFilter != "" && h.ID != hostFilter {
					continue
				}
				for _, sess := range sessionsByH[h.ID] {
					if sess.ParentSessionID != "" || sess.SideParentSessionID != "" {
						continue
					}
					if sess.State == client.SessionRunning || sess.State == client.SessionWaitingSubagents {
						running = append(running, sess)
					}
				}
			}

			deliveries := a.overviewVisibleDeliveries(snap, hostFilter)
			pendingCount := len(a.overviewVisibleApprovals(snap, hostFilter)) + len(deliveries) + len(a.overviewVisibleFailures(snap, hostFilter))

			myui.Column().Style(s.Width(s.Fill), s.Padding(16), s.Gap(18)).Children(func() {
				// Disconnected host alert rows (restrained raised card, avoiding full-width colored banners)
				for _, h := range disconnected {
					h := h
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
						s.Width(s.Fill), s.Padding(10, 14), s.Radius(rheaRadiusPopover), s.Gap(10),
						s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colDangerBorder),
						s.Shadow(colCardShadow),
					).Children(func() {
						myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.MinWidth(0), s.Grow(1)).Children(func() {
							errorIconBadge(24, 14, rheaRadiusKeycap)
							myui.Text(fmt.Sprintf("%s · %s", h.Name, connLabel(cp, h.ConnState))).Style(
								s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.MaxLines(1),
							)
						})
						overviewSecondaryBtn(cp.Reconnect, false, func() {
							a.reconnectHost(h.ID)
						})
					})
				}

				// KPI summary cards
				myui.Row().Style(s.Direction(s.Horizontal), s.Width(s.Fill), s.Gap(10), s.Wrap(true)).Children(func() {
					overviewStatCard(overviewOnlineHostsCopy[lang], fmt.Sprintf("%d / %d", onlineHosts, len(hosts)), s.Palette.Success)
					overviewStatCard(overviewRunningSessCopy[lang], fmt.Sprintf("%d", len(running)), colSpinner)
					overviewStatCard(overviewPendingItemsCopy[lang], fmt.Sprintf("%d", pendingCount), s.Palette.Warning)
					overviewStatCard(overviewRecentDelivCopy[lang], fmt.Sprintf("%d", len(deliveries)), s.Palette.Text)
				})

				// Running sessions list
				a.overviewSectionHeading(fmt.Sprintf("%s (%d)", overviewRunningSessCopy[lang], len(running)))
				if len(running) == 0 {
					myui.Text([2]string{"当前没有正在运行的会话。", "No sessions currently running."}[lang]).Style(s.FontSize(12), s.TextColor(colTextTertiary))
				} else {
					myui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
						for _, sess := range running {
							sess := sess
							myui.Row().Style(
								s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
								s.Width(s.Fill), s.Padding(10, 14), s.Radius(rheaRadiusPopover), s.Gap(10),
								s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairline),
								s.Shadow(colCardShadow),
							).Children(func() {
								myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.MinWidth(0), s.Grow(1)).Children(func() {
									statusDot(colSpinner, 7)
									myui.Text(displaySessionTitle(cp, sess.Title)).Style(s.FontSize(13), s.FontWeight(s.Medium), s.MaxLines(1))
									myui.Text(fmt.Sprintf("· %s · %s", providerDisplayName(sess.Provider), hostNames[sess.HostID])).Style(s.FontSize(11.5), s.TextColor(colTextTertiary), s.NoWrap(true))
								})
								overviewSecondaryBtn(overviewOpenSessionCopy[lang], false, func() {
									a.jumpFromOverviewToSession(sess.Key())
								})
							})
						}
					})
				}

				// 24h Deliveries list
				a.overviewSectionHeading(fmt.Sprintf("%s (%d)", overviewRecentDelivCopy[lang], len(deliveries)))
				if len(deliveries) == 0 {
					myui.Text([2]string{"近 24 小时暂无交付记录。", "No deliveries in the last 24 hours."}[lang]).Style(s.FontSize(12), s.TextColor(colTextTertiary))
				} else {
					myui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
						for _, d := range deliveries {
							a.overviewDeliveryCard(lang, d)
						}
					})
				}

				// Graceful degraded placeholders for scheduled tasks & quota watermark
				myui.Row().Style(s.Direction(s.Horizontal), s.Width(s.Fill), s.Gap(10), s.Wrap(true)).Children(func() {
					overviewDegradedCard(overviewScheduledTasksCopy[lang], overviewScheduledEmptyCopy[lang])
					overviewDegradedCard(overviewQuotaCopy[lang], overviewQuotaEmptyCopy[lang])
				})
			})
		})
	})
}

func overviewStatCard(label, value string, accent s.Color) {
	myui.Column().Style(
		s.Grow(1), s.MinWidth(130), s.Padding(12, 14), s.Radius(rheaRadiusPopover), s.Gap(4),
		s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairline),
		s.Shadow(colCardShadow),
	).Children(func() {
		myui.Text(label).Style(s.FontSize(11.5), s.TextColor(colTextTertiary))
		myui.Text(value).Style(s.FontSize(18), s.FontWeight(s.Semibold), s.TextColor(accent))
	})
}

func overviewDegradedCard(title, subtitle string) {
	myui.Column().Style(
		s.Grow(1), s.MinWidth(220), s.Padding(12, 14), s.Radius(rheaRadiusPopover), s.Gap(4),
		s.Background(colCanvasSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
	).Children(func() {
		myui.Text(title).Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text))
		myui.Text(subtitle).Style(s.FontSize(11.5), s.TextColor(colTextTertiary))
	})
}

type overviewResolvedEntry struct {
	id           string
	isDelivery   bool
	sessionKey   client.SessionKey
	sessionTitle string
	provider     client.Provider
	hostName     string
	hostOffline  bool
	command      string
	decision     client.ApprovalDecision
	resolvedAt   time.Time
}

func (a *App) mergedResolvedEntries(snap client.InboxSnapshot, hostFilter string) []overviewResolvedEntry {
	seen := make(map[string]bool)
	out := make([]overviewResolvedEntry, 0, len(snap.Resolved)+len(a.overview.localResolved)+len(a.overview.acceptedDeliveries))

	addApproval := func(r client.InboxResolvedItem) {
		if hostFilter != "" && r.SessionKey.HostID != hostFilter {
			return
		}
		k := r.SessionKey.HostID + "\x00" + r.ID
		if seen[k] {
			return
		}
		seen[k] = true
		out = append(out, overviewResolvedEntry{
			id:           r.ID,
			sessionKey:   r.SessionKey,
			sessionTitle: r.SessionTitle,
			provider:     r.Provider,
			hostName:     r.HostName,
			hostOffline:  r.HostOffline,
			command:      r.Command,
			decision:     r.Decision,
			resolvedAt:   r.ResolvedAt,
		})
	}
	for _, r := range a.overview.localResolved {
		addApproval(r)
	}
	for _, r := range snap.Resolved {
		addApproval(r)
	}
	for _, acc := range a.overview.acceptedDeliveries {
		if hostFilter != "" && acc.item.SessionKey.HostID != hostFilter {
			continue
		}
		out = append(out, overviewResolvedEntry{
			id:           "delivery-" + acc.item.SessionKey.SessionID,
			isDelivery:   true,
			sessionKey:   acc.item.SessionKey,
			sessionTitle: acc.item.SessionTitle,
			provider:     acc.item.Provider,
			hostName:     acc.item.HostName,
			hostOffline:  acc.item.HostOffline,
			resolvedAt:   acc.acceptedAt,
		})
	}
	slices.SortStableFunc(out, func(x, y overviewResolvedEntry) int {
		return y.resolvedAt.Compare(x.resolvedAt)
	})
	return out
}

func classifyNaturalDayBucket(now, t time.Time) int {
	if t.IsZero() {
		return 2
	}
	ny, nm, nd := now.Local().Date()
	todayStart := time.Date(ny, nm, nd, 0, 0, 0, 0, now.Local().Location())
	yesterdayStart := todayStart.AddDate(0, 0, -1)
	lt := t.Local()
	if !lt.Before(todayStart) {
		return 0 // Today
	}
	if !lt.Before(yesterdayStart) {
		return 1 // Yesterday
	}
	return 2 // Earlier
}

func (a *App) overviewResolvedBody() {
	myui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		myui.Dynamic(func() {
			snap := a.overview.snapshot.Get()
			hostFilter := a.overview.hostFilter.Get()
			_ = a.overview.resolvedRev.Get()
			lang := a.lang.Get()
			cp := a.str()

			entries := a.mergedResolvedEntries(snap, hostFilter)
			if len(entries) == 0 {
				myui.Column().Style(
					s.Width(s.Fill), s.Padding(48, 24), s.Align(s.Center), s.Justify(s.Center), s.Gap(8),
				).Children(func() {
					emptyMessage(icInbox, overviewNoResolvedCopy[lang], "")
				})
				return
			}

			now := time.Now()
			var buckets [3][]overviewResolvedEntry
			for _, e := range entries {
				b := classifyNaturalDayBucket(now, e.resolvedAt)
				buckets[b] = append(buckets[b], e)
			}
			labels := [3]string{overviewDayTodayCopy[lang], overviewDayYesterdayCopy[lang], overviewDayEarlierCopy[lang]}

			myui.Column().Style(s.Width(s.Fill), s.Padding(16), s.Gap(18)).Children(func() {
				for idx := range buckets {
					if len(buckets[idx]) == 0 {
						continue
					}
					a.overviewSectionHeading(fmt.Sprintf("%s (%d)", labels[idx], len(buckets[idx])))
					myui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
						for _, e := range buckets[idx] {
							a.overviewResolvedRow(cp, lang, e)
						}
					})
				}
			})
		})
	})
}

func (a *App) overviewResolvedRow(cp copySet, lang Lang, e overviewResolvedEntry) {
	fg, bg, border := colTextSecondary, colSurfaceSubtle, colHairline
	badgeLabel := cp.Approved
	if e.isDelivery {
		fg, bg, border = s.Palette.Success, colSuccessWash, s.Palette.Success.Alpha(0.25)
		badgeLabel = overviewAcceptedBadgeCopy[lang]
	} else {
		switch e.decision {
		case client.ApprovalApproved:
			fg, bg, border = s.Palette.Success, colSuccessWash, s.Palette.Success.Alpha(0.25)
			badgeLabel = cp.Approved
		case client.ApprovalDenied:
			fg, bg, border = s.Palette.Danger, colDangerWash, s.Palette.Danger.Alpha(0.25)
			badgeLabel = cp.Denied
		case client.ApprovalExpired:
			fg, bg, border = s.Palette.Warning, colWarnWash, s.Palette.Warning.Alpha(0.28)
			badgeLabel = cp.Expired
		}
	}

	myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
		s.Width(s.Fill), s.Padding(10, 14), s.Radius(rheaRadiusPopover), s.Gap(10), s.Wrap(true),
		s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairline),
		s.Shadow(colCardShadow),
	).Children(func() {
		myui.Column().Style(s.MinWidth(0), s.Grow(1), s.Gap(4)).Children(func() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
				rheaPillBadge(badgeLabel, nil, fg, bg, border)
				title := displaySessionTitle(cp, e.sessionTitle)
				if !e.isDelivery && strings.TrimSpace(e.command) != "" {
					title = e.command
				}
				myui.Text(title).Style(
					s.When(!e.isDelivery && e.command != "", s.Font("monospace")),
					s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.MaxLines(1),
				)
				if e.hostOffline {
					rheaPillBadge(overviewReadOnlyOfflineCopy[lang], nil, colTextTertiary, colCanvasSubtle, colHairline)
				}
			})
			timeStr := ""
			if !e.resolvedAt.IsZero() {
				timeStr = e.resolvedAt.Local().Format("15:04")
			}
			myui.Text(fmt.Sprintf("%s · %s · %s", providerDisplayName(e.provider), e.hostName, timeStr)).Style(
				s.FontSize(11.5), s.TextColor(colTextTertiary), s.MaxLines(1),
			)
		})
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
			if e.isDelivery {
				overviewGhostBtn(overviewReopenCopy[lang], false, func() {
					a.reopenAcceptedDelivery(e.sessionKey)
				})
			}
			overviewSecondaryBtn(overviewOpenSessionCopy[lang], false, func() {
				a.jumpFromOverviewToSession(e.sessionKey)
			})
		})
	})
}

func overviewTierBtn(tier buttonTier, label string, disabled bool, onClick func()) {
	b, _ := buttonBase(tier, label, toolbarControl, onClick)
	b.Style(s.Padding(0, 10)).Disabled(disabled).Children(func() {
		myui.Text(label).Style(buttonTextAttr(tier, 12))
	})
}

func overviewPrimaryBtn(label string, disabled bool, onClick func()) {
	overviewTierBtn(buttonPrimary, label, disabled, onClick)
}

func overviewSecondaryBtn(label string, disabled bool, onClick func()) {
	overviewTierBtn(buttonSecondary, label, disabled, onClick)
}

func overviewGhostBtn(label string, disabled bool, onClick func()) {
	overviewTierBtn(buttonGhost, label, disabled, onClick)
}

func overviewDangerBtn(label string, disabled bool, onClick func()) {
	overviewTierBtn(buttonDestructive, label, disabled, onClick)
}

func formatWaitDuration(lang Lang, createdAt time.Time) string {
	if createdAt.IsZero() {
		return ""
	}
	d := time.Since(createdAt)
	if d < time.Minute {
		if lang == LangZH {
			return "刚刚发起"
		}
		return "Waiting <1m"
	}
	if d < time.Hour {
		mins := int(d.Minutes())
		if lang == LangZH {
			return fmt.Sprintf("等了 %d 分钟", mins)
		}
		return fmt.Sprintf("Waiting %dm", mins)
	}
	hrs := int(d.Hours())
	if lang == LangZH {
		return fmt.Sprintf("等了 %d 小时", hrs)
	}
	return fmt.Sprintf("Waiting %dh", hrs)
}

func formatRelativeAgo(lang Lang, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	if d < time.Minute {
		if lang == LangZH {
			return "刚刚"
		}
		return "just now"
	}
	if d < time.Hour {
		mins := int(d.Minutes())
		if lang == LangZH {
			return fmt.Sprintf("%d 分钟前", mins)
		}
		return fmt.Sprintf("%dm ago", mins)
	}
	hrs := int(d.Hours())
	if lang == LangZH {
		return fmt.Sprintf("%d 小时前", hrs)
	}
	return fmt.Sprintf("%dh ago", hrs)
}
