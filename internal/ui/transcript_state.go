package ui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type transcriptRiseUI struct {
	pendingRiseKey        client.SessionKey
	pendingRisePrevUserID string
	riseGlidePending      string
	riseGliding           *myui.Signal[bool]
	riseGlideCancel       func()
	risenPromptID         *myui.Signal[string]
	risenContentH         *myui.Signal[float32]
	foldTailActive        *myui.Signal[bool]
	foldTailOwner         *struct{}
	foldTailAdjust        func(delta float32, anim myui.Animation)
	foldTailConsume       func(growth float32)
	foldTailClear         func()
	holdPlaceFor          func(time.Duration)
	stopHoldPlace         func()
	lastLogicalH          float32
}

func newTranscriptRiseUI() transcriptRiseUI {
	return transcriptRiseUI{
		riseGliding:    myui.NewSignal(false),
		risenPromptID:  myui.NewSignal(""),
		risenContentH:  myui.NewSignal(float32(0)),
		foldTailActive: myui.NewSignal(false),
	}
}

type transcriptRow struct {
	live               bool
	createdAt          time.Time
	turnID             string
	id                 string
	kind               client.ItemKind
	text               *myui.Signal[string]
	done               *myui.Signal[bool]
	attachments        []string
	tool               *myui.Signal[client.ToolCall]
	expanded           *myui.Signal[bool]
	quoteExpanded      map[int]*myui.Signal[bool]
	editsExpanded      *myui.Signal[bool]  // an assistant reply's edits card
	durationMS         *myui.Signal[int64] // a thought's time, set once it completes
	outputExpanded     *myui.Signal[bool]
	question           *myui.Signal[*protocol.UserQuestion]
	form               *questionForm
	approval           *client.Approval
	approvalDetail     *myui.Signal[client.Approval]
	approvalNote       *myui.Signal[string]
	approvalForm       *approvalForm
	decision           *myui.Signal[client.ApprovalDecision]
	notice             *myui.Signal[client.StatusNotice]
	compaction         *myui.Signal[protocol.CompactionPayload]
	compactionExpanded *myui.Signal[bool]
	gitEvent           *myui.Signal[protocol.GitEventPayload]
	delegation         bool
	group              *activityGroup
	delGroup           *delegationGroup
	measuredH          float32
	listRowEl          myui.Element
	bodyTruncated      myui.Reader[bool]
	expandWhenCut      bool
}

func (r *transcriptRow) quoteExpandedSignal(idx int) *myui.Signal[bool] {
	if r.quoteExpanded == nil {
		r.quoteExpanded = make(map[int]*myui.Signal[bool])
	}
	if sig, ok := r.quoteExpanded[idx]; ok {
		return sig
	}
	sig := myui.NewSignal(false)
	r.quoteExpanded[idx] = sig
	return sig
}

// Only the active turn still produces text. The Engine keeps a reply stopped by the
// user marked streaming, so a row settles by turn rather than by session state.
func transcriptItemDone(sess client.Session, it client.Item) bool {
	return !it.Streaming || it.TurnID != sess.ActiveTurnID
}

func newTranscriptRow(it client.Item) *transcriptRow {
	r := &transcriptRow{
		turnID: it.TurnID, createdAt: it.CreatedAt,
		id:          it.ID,
		kind:        it.Kind,
		text:        myui.NewSignal(it.Markdown),
		done:        myui.NewSignal(!it.Streaming),
		attachments: it.Attachments,
	}
	if it.Notice != nil {
		r.notice = myui.NewSignal(*it.Notice)
		r.delegation = it.Notice.ChildSessionID != ""
	}
	if it.Compaction != nil {
		r.compaction = myui.NewSignal(*it.Compaction.Clone())
		r.compactionExpanded = myui.NewSignal(false)
	}
	if it.GitEvent != nil {
		r.gitEvent = myui.NewSignal(*it.GitEvent.Clone())
	}
	if it.Kind == client.ItemThinking || it.Kind == client.ItemToolCall || it.Kind == client.ItemUserMessage || it.Kind == client.ItemApproval {
		r.expanded = myui.NewSignal(false)
	}
	if it.Kind == client.ItemAssistantMessage {
		r.editsExpanded = myui.NewSignal(false)
	}
	if it.Kind == client.ItemThinking {
		r.durationMS = myui.NewSignal(it.DurationMS)
	}
	if it.Kind == client.ItemToolCall {
		r.outputExpanded = myui.NewSignal(false)
	}
	if it.Tool != nil {
		r.tool = myui.NewSignal(*it.Tool)
	}
	if it.Question != nil {
		r.question = myui.NewSignal(it.Question)
		r.expanded = myui.NewSignal(false)
	}
	if it.Approval != nil {
		ap := *it.Approval
		r.approval = &ap
		r.approvalDetail = myui.NewSignal(ap)
		r.approvalNote = myui.NewSignal("")
		r.decision = myui.NewSignal(ap.Decision)
	}
	return r
}

type activityDisclosure uint8

const (
	activityAutomatic activityDisclosure = iota
	activityExpanded
	activityCollapsed
)

type displaySignal[T comparable] struct {
	sig      *myui.Signal[T]
	onChange func()
}

func newDisplaySignal[T comparable](v T, onChange func()) *displaySignal[T] {
	return &displaySignal[T]{sig: myui.NewSignal(v), onChange: onChange}
}

func (s *displaySignal[T]) Get() T  { return s.sig.Get() }
func (s *displaySignal[T]) Peek() T { return s.sig.Peek() }
func (s *displaySignal[T]) Set(v T) {
	if s.sig.Peek() == v {
		return
	}
	s.sig.Set(v)
	if s.onChange != nil {
		s.onChange()
	}
}

type activityGroup struct {
	folding      *displaySignal[bool]
	stopFold     func()
	animateEnter bool
	stopEnter    func()
	header       *transcriptRow
	members      *myui.Signal[[]*transcriptRow]
	choice       *displaySignal[activityDisclosure]
}

type delegationGroup struct {
	id      string
	turnID  string
	open    *myui.Signal[bool]
	members *myui.Signal[[]*transcriptRow]
	header  *transcriptRow
}

func (g *activityGroup) open(sess client.Session, autoCollapse bool) bool {
	switch g.choice.Get() {
	case activityExpanded:
		return true
	case activityCollapsed:
		return false
	default:
		if !autoCollapse {
			return true
		}
		return g.header.belongsToActiveTurn(sess) &&
			(sess.State == client.SessionRunning || sess.State == client.SessionWaitingApproval)
	}
}

func (g *activityGroup) openPeek(sess client.Session, autoCollapse bool) bool {
	switch g.choice.Peek() {
	case activityExpanded:
		return true
	case activityCollapsed:
		return false
	default:
		if !autoCollapse {
			return true
		}
		return g.header.belongsToActiveTurn(sess) &&
			(sess.State == client.SessionRunning || sess.State == client.SessionWaitingApproval)
	}
}

func (r *transcriptRow) belongsToActiveTurn(sess client.Session) bool {
	return r.turnID != "" && r.turnID == sess.ActiveTurnID
}

func (r *transcriptRow) isActivity() bool {
	return r.kind == client.ItemThinking || (r.kind == client.ItemToolCall && r.tool != nil)
}

// updateTool reports when a tool becomes renderable or its delegation visibility changes.
func (r *transcriptRow) updateTool(tool *client.ToolCall) bool {
	if tool == nil {
		return false
	}
	if r.tool == nil {
		r.tool = myui.NewSignal(*tool)
		return true
	}
	wasHiddenDeleg := isCompletedDelegationCall(r.tool.Peek())
	r.tool.Set(*tool)
	return wasHiddenDeleg != isCompletedDelegationCall(*tool)
}

type diffEntry struct {
	file  client.DiffFile
	state *editor.DiffState
}

type groupRunKind uint8

const (
	runNone groupRunKind = iota
	runActivity
	runDelegation
)

type displayCacheKey struct {
	activeTurnID   string
	activeTurnOpen bool
	autoCollapse   bool
	planActive     bool
}

type displayOutBuf struct {
	rows           []*transcriptRow
	rebuildGen     uint64
	hasLoadEarlier bool
	syncedBaseLen  int
}

type transcriptDisplayCache struct {
	valid          bool
	key            displayCacheKey
	base           []*transcriptRow
	baseGen        uint64
	baseRebuildGen uint64
	emittedGroups  map[*activityGroup]bool
	approvalHidden map[*transcriptRow]bool

	risenCheckedID string
	risenBaseGen   uint64
	risenPresent   bool

	outBufs    [3]displayOutBuf
	activeBuf  int
	memoBufIdx int
	outValid   bool
	outBaseGen uint64
	outPrefix  bool
	outPending bool
	outRunway  bool
}

func displayRowsEqual(a, b []*transcriptRow) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) == 0 {
		return true
	}
	if &a[0] == &b[0] {
		return true
	}
	return slices.Equal(a, b)
}

func isPlanHiddenToolRow(row *transcriptRow) bool {
	if row == nil || row.kind != client.ItemToolCall || row.tool == nil {
		return false
	}
	tc := row.tool.Peek()
	return isPlanUpdateTool(tc.Name) && tc.Status != client.ToolFailed
}

func (a *App) newActivityGroup(key, turnID string, members []*transcriptRow) *activityGroup {
	g := &activityGroup{
		choice:  newDisplaySignal(activityAutomatic, a.invalidateDisplayCache),
		folding: newDisplaySignal(false, a.invalidateDisplayCache),
		members: myui.NewSignalFunc(members, slices.Equal),
	}
	g.header = &transcriptRow{id: key, turnID: turnID, group: g}
	return g
}

func (a *App) bumpDisplayCacheRev() {
	if a.displayCacheRev != nil {
		a.displayCacheRev.Set(a.displayCacheRev.Peek() + 1)
	}
}

func (a *App) invalidateDisplayCache() {
	a.displayCache.valid = false
	a.bumpDisplayCacheRev()
}

type transcriptGroupState struct {
	delegationTurns map[string]bool
	activeActGroup  map[string]*activityGroup // turnID -> current activity group before next delegation
	actSegCount     map[string]int            // turnID -> number of activity segments created
	delSegCount     map[string]int            // turnID -> number of delegation segments created
	lastKind        groupRunKind
	lastTurn        string
	lastActGroup    *activityGroup   // non-nil when lastKind == runActivity && lastTurn == ""
	lastDelGroup    *delegationGroup // non-nil when lastKind == runDelegation
}

type turnIndexEntry struct {
	lastAssistant      *transcriptRow
	lastTerminalNotice *transcriptRow
	hasAssistant       bool
	activityRows       []*transcriptRow
	phaseRows          []*transcriptRow
}

type transcriptIndex struct {
	turns         map[string]*turnIndexEntry
	requests      []*transcriptRow
	approvals     []*transcriptRow
	noticeRows    []*transcriptRow
	lastAssistant *transcriptRow
}

func (idx *transcriptIndex) addRow(r *transcriptRow) {
	if r == nil {
		return
	}
	if r.kind == client.ItemAssistantMessage {
		idx.lastAssistant = r
	}
	if r.question != nil || r.decision != nil {
		idx.requests = append(idx.requests, r)
	}
	if r.kind == client.ItemApproval && r.approval != nil && r.decision != nil {
		idx.approvals = append(idx.approvals, r)
	}
	if r.notice != nil {
		idx.noticeRows = append(idx.noticeRows, r)
	}
	if r.turnID == "" {
		return
	}
	if idx.turns == nil {
		idx.turns = make(map[string]*turnIndexEntry)
	}
	e := idx.turns[r.turnID]
	if e == nil {
		e = &turnIndexEntry{}
		idx.turns[r.turnID] = e
	}
	if r.isActivity() {
		e.activityRows = append(e.activityRows, r)
	}
	switch r.kind {
	case client.ItemCompaction:
		if r.compaction != nil {
			e.phaseRows = append(e.phaseRows, r)
		}
	case client.ItemToolCall:
		if r.tool != nil {
			e.phaseRows = append(e.phaseRows, r)
		}
	case client.ItemAssistantMessage:
		e.hasAssistant = true
		e.lastAssistant = r
		e.phaseRows = append(e.phaseRows, r)
	case client.ItemStatusNotice:
		if !r.delegation {
			if _, _, isSwitch := r.providerSwitch(); !isSwitch {
				e.lastTerminalNotice = r
			}
		}
	}
}

func (a *App) computePendingApproval() *transcriptRow {
	a.rows.Get()
	for _, r := range a.transcriptIndex.requests {
		if r.question != nil && r.question.Get().Status == "pending" || r.decision != nil && r.decision.Get() == client.ApprovalPending {
			return r
		}
	}
	return nil
}

func (a *App) pendingApproval() *transcriptRow {
	return a.pendingApprovalMemo.Get()
}

func (a *App) pendingApprovalPeek() *transcriptRow {
	for _, r := range a.transcriptIndex.requests {
		if r.question != nil && r.question.Peek().Status == "pending" || r.decision != nil && r.decision.Peek() == client.ApprovalPending {
			return r
		}
	}
	return nil
}

func isInterruptedStatusNotice(n client.StatusNotice) bool {
	return n.Interrupted || n.Title == "Turn interrupted"
}

// pendingInterruptedNotice returns the latest undismissed interrupted-turn notice
// row when the active session is idle, connected, writable, and no higher-priority
// approval or project trust dock is shown.
func (a *App) pendingInterruptedNotice() *transcriptRow {
	key := a.activeKey.Get()
	if key.SessionID == "" {
		return nil
	}
	sess := a.activeSess.Get()
	if sess.State != client.SessionIdle || sess.ActiveTurnID != "" {
		return nil
	}
	if a.messageSending(key) || a.sessionStopping(key) {
		return nil
	}
	if a.chatTargetHost().ConnState != client.ConnConnected {
		return nil
	}
	if a.activeSessionProjectRemoved() {
		return nil
	}
	if a.projectTrustAsk.Get() != (projectTrustAsk{}) || a.pendingApproval() != nil {
		return nil
	}
	rows := a.rows.Get()
	var latestTurnID string
	for i := len(rows) - 1; i >= 0; i-- {
		r := rows[i]
		if r == nil || r.delegation || r.id == "" {
			continue
		}
		if latestTurnID == "" && r.turnID != "" {
			latestTurnID = r.turnID
		} else if latestTurnID != "" && r.turnID != "" && r.turnID != latestTurnID {
			break
		}
		if r.kind == client.ItemStatusNotice && r.notice != nil {
			n := r.notice.Get()
			if isInterruptedStatusNotice(n) {
				if n.Dismissed {
					return nil
				}
				return r
			}
		}
		if latestTurnID == "" && (r.kind == client.ItemUserMessage || r.kind == client.ItemAssistantMessage) {
			break
		}
	}
	return nil
}

func buildDiffEntry(df client.DiffFile, layoutIdx int) *diffEntry {
	oldBuf := editor.NewBuffer(df.OldText)
	newBuf := editor.NewBuffer(df.NewText)
	lang := editor.LanguageForText(df.Path, df.NewText)
	if lang == nil {
		lang = editor.LanguageForText(df.Path, df.OldText)
	}
	oldBuf.SetLanguage(lang)
	newBuf.SetLanguage(lang)
	layout := editor.DiffUnified
	if layoutIdx == 1 {
		layout = editor.DiffSplit
	}
	return &diffEntry{
		file: df,
		state: &editor.DiffState{
			Old:          oldBuf,
			New:          newBuf,
			Layout:       layout,
			Wrap:         true,
			ContextLines: 3,
			Indicators:   editor.DiffBars,
		},
	}
}

func (a *App) resetLoadingEarlier() {
	a.loadingEarlierGen++
	a.loadingEarlier.Set(false)
}

func (a *App) loadEarlierItems() {
	key := a.activeKey.Peek()
	if key.SessionID == "" || a.loadingEarlier.Peek() {
		return
	}
	a.loadingEarlierGen++
	gen := a.loadingEarlierGen
	a.loadingEarlier.Set(true)
	a.runAsync(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		earlier, hasMore, err := a.client.LoadEarlierItems(ctx, key)
		return func() {
			if gen != a.loadingEarlierGen {
				return
			}
			a.loadingEarlier.Set(false)
			if a.activeKey.Peek() != key {
				return
			}
			if err != nil {
				a.setClientErr(err)
				return
			}
			a.prependEarlierItems(earlier, hasMore)
		}
	})
}

func (a *App) prependEarlierItems(earlier []client.Item, hasMore bool) {
	a.hasMoreItems.Set(hasMore)
	if len(earlier) == 0 {
		return
	}
	prepended := make([]*transcriptRow, 0, len(earlier))
	for _, it := range earlier {
		if _, exists := a.rowByID[it.ID]; exists {
			continue
		}
		r := newTranscriptRow(it)
		if transcriptItemDone(a.activeSess.Peek(), it) {
			r.done.Set(true)
		}
		a.applyRowExpandPrefs(r)
		a.rowByID[r.id] = r
		prepended = append(prepended, r)
	}
	if len(prepended) > 0 {
		// Record the first real visible row before prepending so we re-anchor directly to it;
		// relying on List's anchorKey would keep "__load_earlier__" (index 0) and jump to the oldest item,
		// while inspecting raw rows could pick a hidden approved ItemApproval row.
		var anchorID string
		for _, r := range myui.Untrack(a.displayRows) {
			if r != nil && r != a.loadEarlierRow && r != a.runwayRow {
				anchorID = r.id
				break
			}
		}
		if a.listEl != nil && a.listEl.Valid() {
			a.listEl.HoldPlace()
		}
		a.setTranscriptRows(append(prepended, a.rows.Peek()...))
		a.onFindRowsChanged()
		if anchorID != "" && a.listEl != nil && a.listEl.Valid() {
			myui.Flush()
			display := myui.Untrack(a.displayRows)
			for i, r := range display {
				if r.id == anchorID {
					a.listEl.ScrollTo(i, s.Start)
					break
				}
			}
		}
	}
}

// expanded tool panels and scroll anchors survive a resync.
func (a *App) reconcileRows(sess client.Session, items []client.Item) {
	cur := a.activeKey.Peek()
	rows := make([]*transcriptRow, len(items))
	byID := make(map[string]*transcriptRow, len(items))
	for i, it := range items {
		done := transcriptItemDone(sess, it)
		if existing, ok := a.rowByID[it.ID]; ok {
			existing.text.Set(it.Markdown)
			existing.done.Set(done)
			existing.updateTool(it.Tool)
			if existing.durationMS != nil {
				existing.durationMS.Set(it.DurationMS)
			}
			a.applyRowExpandPrefs(existing)
			if it.Notice != nil && existing.notice != nil {
				existing.notice.Set(*it.Notice)
			}
			if it.Compaction != nil {
				if existing.compaction == nil {
					existing.compaction = myui.NewSignal(*it.Compaction.Clone())
					existing.compactionExpanded = myui.NewSignal(false)
				} else {
					existing.compaction.Set(*it.Compaction.Clone())
				}
			}
			if it.GitEvent != nil {
				if existing.gitEvent == nil {
					existing.gitEvent = myui.NewSignal(*it.GitEvent.Clone())
				} else {
					existing.gitEvent.Set(*it.GitEvent.Clone())
				}
			}
			if it.Question != nil && existing.question != nil {
				existing.question.Set(it.Question)
			}
			if it.Approval != nil && existing.decision != nil {
				if existing.approvalDetail != nil {
					existing.approvalDetail.Set(*it.Approval)
				}
				existing.decision.Set(it.Approval.Decision)
			}
			rows[i] = existing
			byID[it.ID] = existing
			continue
		}
		r := newTranscriptRow(it)
		if done && !r.done.Peek() {
			r.done.Set(true)
		}
		a.applyRowExpandPrefs(r)
		rows[i] = r
		byID[r.id] = r
	}
	a.rowByID = byID
	a.setTranscriptRows(rows)
	a.onFindRowsChanged()
	if a.pendingRiseKey == cur {
		for i := len(rows) - 1; i >= 0; i-- {
			if rows[i].kind == client.ItemUserMessage {
				// Ignore stale reload snapshots sampled before sendMessage() created the new prompt.
				if rows[i].id != a.pendingRisePrevUserID {
					a.pendingRiseKey = client.SessionKey{}
					a.pendingRisePrevUserID = ""
					a.startRise(i)
				}
				break
			}
		}
	}
}

func (a *App) setTranscriptRows(rows []*transcriptRow) {
	delegationTurns := make(map[string]bool)
	var idx transcriptIndex
	for _, row := range rows {
		row.group = nil
		row.delGroup = nil
		if row.delegation && row.turnID != "" {
			delegationTurns[row.turnID] = true
		}
		idx.addRow(row)
	}

	// Build contiguous runs so legacy items (turnID == "") can be keyed by their last
	// item (stable across loadEarlier prepends), while turn items split cleanly around
	// standalone delegation blocks without splitting around intermediate assistant messages.
	type groupedRun struct {
		kind   groupRunKind
		turnID string
		rows   []*transcriptRow
	}
	var runs []groupedRun
	var actByTurn = make(map[string]int) // turnID -> index in runs for current segment before a delegation
	lastKind := runNone
	lastTurn := ""

	for _, row := range rows {
		if row.kind == client.ItemToolCall && row.tool != nil && row.turnID != "" &&
			delegationTurns[row.turnID] && isCompletedDelegationCall(row.tool.Peek()) {
			continue
		}
		if row.kind == client.ItemApproval && row.decision != nil && row.decision.Peek() == client.ApprovalApproved && !row.scopedApproval() {
			continue
		}
		if row.delegation {
			if row.turnID != "" {
				// Any activity appearing after this delegation in the same turn starts a new activity block (Zeron parity).
				delete(actByTurn, row.turnID)
			}
			if lastKind == runDelegation && lastTurn == row.turnID {
				runs[len(runs)-1].rows = append(runs[len(runs)-1].rows, row)
			} else {
				runs = append(runs, groupedRun{kind: runDelegation, turnID: row.turnID, rows: []*transcriptRow{row}})
			}
			lastKind = runDelegation
			lastTurn = row.turnID
			continue
		}
		if row.isActivity() {
			if row.turnID != "" {
				if idx, ok := actByTurn[row.turnID]; ok {
					runs[idx].rows = append(runs[idx].rows, row)
				} else {
					actByTurn[row.turnID] = len(runs)
					runs = append(runs, groupedRun{kind: runActivity, turnID: row.turnID, rows: []*transcriptRow{row}})
				}
			} else if lastKind == runActivity && lastTurn == "" {
				runs[len(runs)-1].rows = append(runs[len(runs)-1].rows, row)
			} else {
				runs = append(runs, groupedRun{kind: runActivity, rows: []*transcriptRow{row}})
			}
			lastKind = runActivity
			lastTurn = row.turnID
			continue
		}
		if row.turnID == "" {
			lastKind = runNone
			lastTurn = ""
		} else if lastKind == runDelegation {
			lastKind = runNone
			lastTurn = ""
		}
	}

	groups := make(map[string]*activityGroup)
	delGroups := make(map[string]*delegationGroup)
	actSegCount := make(map[string]int)
	delSegCount := make(map[string]int)
	activeActGroup := make(map[string]*activityGroup, len(actByTurn))
	var lastActGroup *activityGroup
	var lastDelGroup *delegationGroup

	for i, run := range runs {
		if len(run.rows) == 0 {
			continue
		}
		switch run.kind {
		case runActivity:
			var key string
			if run.turnID != "" {
				n := actSegCount[run.turnID]
				actSegCount[run.turnID] = n + 1
				if n == 0 {
					key = "activity-turn:" + run.turnID
				} else {
					key = fmt.Sprintf("activity-turn:%s#%d", run.turnID, n)
				}
			} else {
				key = "activity:" + run.rows[len(run.rows)-1].id
			}
			group := a.activityGroups[key]
			if group == nil {
				group = a.newActivityGroup(key, run.turnID, nil)
			}
			groups[key] = group
			for _, row := range run.rows {
				row.group = group
			}
			group.members.Set(run.rows)
			if run.turnID != "" {
				if openIdx, ok := actByTurn[run.turnID]; ok && openIdx == i {
					activeActGroup[run.turnID] = group
				}
			} else if i == len(runs)-1 && lastKind == runActivity && lastTurn == "" {
				lastActGroup = group
			}

		case runDelegation:
			var key string
			if run.turnID != "" {
				n := delSegCount[run.turnID]
				delSegCount[run.turnID] = n + 1
				if n == 0 {
					key = "delegation-turn:" + run.turnID
				} else {
					key = fmt.Sprintf("delegation-turn:%s#%d", run.turnID, n)
				}
			} else {
				key = "delegation:" + run.rows[len(run.rows)-1].id
			}
			dg := a.delegationGroups[key]
			if dg == nil {
				dg = &delegationGroup{
					id:      key,
					turnID:  run.turnID,
					open:    myui.NewSignal(true),
					members: myui.NewSignalFunc([]*transcriptRow(nil), slices.Equal),
				}
				dg.header = &transcriptRow{id: key, turnID: run.turnID, delGroup: dg}
			}
			delGroups[key] = dg
			for _, row := range run.rows {
				row.delGroup = dg
			}
			dg.members.Set(run.rows)
			if i == len(runs)-1 && lastKind == runDelegation {
				lastDelGroup = dg
			}
		}
	}

	a.replaceActivityGroups(groups)
	a.delegationGroups = delGroups
	a.groupState = transcriptGroupState{
		delegationTurns: delegationTurns,
		activeActGroup:  activeActGroup,
		actSegCount:     actSegCount,
		delSegCount:     delSegCount,
		lastKind:        lastKind,
		lastTurn:        lastTurn,
		lastActGroup:    lastActGroup,
		lastDelGroup:    lastDelGroup,
	}
	a.transcriptIndex = idx
	a.rows.Set(rows)
	a.invalidateDisplayCache()
}

func (a *App) appendTranscriptRow(r *transcriptRow) {
	if r == nil {
		return
	}
	gs := &a.groupState
	// When a turn receives its first delegation notice and already contains a completed
	// delegation tool call, that earlier tool call must be removed from its activity group.
	if r.delegation && r.turnID != "" && !gs.delegationTurns[r.turnID] {
		if entry := a.transcriptIndex.turns[r.turnID]; entry != nil {
			for _, act := range entry.activityRows {
				if act.kind == client.ItemToolCall && act.tool != nil && isCompletedDelegationCall(act.tool.Peek()) {
					a.setTranscriptRows(append(a.rows.Peek(), r))
					return
				}
			}
		}
	}

	r.group = nil
	r.delGroup = nil
	if a.activityGroups == nil {
		a.activityGroups = make(map[string]*activityGroup)
	}
	if a.delegationGroups == nil {
		a.delegationGroups = make(map[string]*delegationGroup)
	}
	if gs.delegationTurns == nil {
		gs.delegationTurns = make(map[string]bool)
	}
	if gs.activeActGroup == nil {
		gs.activeActGroup = make(map[string]*activityGroup)
	}
	if gs.actSegCount == nil {
		gs.actSegCount = make(map[string]int)
	}
	if gs.delSegCount == nil {
		gs.delSegCount = make(map[string]int)
	}

	skip := (r.kind == client.ItemToolCall && r.tool != nil && r.turnID != "" &&
		gs.delegationTurns[r.turnID] && isCompletedDelegationCall(r.tool.Peek())) ||
		(r.kind == client.ItemApproval && r.decision != nil && r.decision.Peek() == client.ApprovalApproved && !r.scopedApproval())

	invalidateCache := false
	if !skip {
		switch {
		case r.delegation:
			if r.turnID != "" {
				gs.delegationTurns[r.turnID] = true
				delete(gs.activeActGroup, r.turnID)
			}
			if gs.lastKind == runDelegation && gs.lastTurn == r.turnID && gs.lastDelGroup != nil {
				if r.turnID != "" {
					dg := gs.lastDelGroup
					r.delGroup = dg
					dg.members.Set(append(slices.Clone(dg.members.Peek()), r))
				} else {
					old := gs.lastDelGroup
					nextMembers := append(slices.Clone(old.members.Peek()), r)
					delete(a.delegationGroups, old.id)
					key := "delegation:" + r.id
					dg := &delegationGroup{
						id:      key,
						turnID:  "",
						open:    myui.NewSignal(true),
						members: myui.NewSignalFunc(nextMembers, slices.Equal),
					}
					dg.header = &transcriptRow{id: key, turnID: "", delGroup: dg}
					for _, m := range nextMembers {
						m.delGroup = dg
					}
					a.delegationGroups[key] = dg
					gs.lastDelGroup = dg
					invalidateCache = true
				}
			} else {
				var key string
				if r.turnID != "" {
					n := gs.delSegCount[r.turnID]
					gs.delSegCount[r.turnID] = n + 1
					if n == 0 {
						key = "delegation-turn:" + r.turnID
					} else {
						key = fmt.Sprintf("delegation-turn:%s#%d", r.turnID, n)
					}
				} else {
					key = "delegation:" + r.id
				}
				dg := a.delegationGroups[key]
				if dg == nil {
					dg = &delegationGroup{
						id:      key,
						turnID:  r.turnID,
						open:    myui.NewSignal(true),
						members: myui.NewSignalFunc([]*transcriptRow(nil), slices.Equal),
					}
					dg.header = &transcriptRow{id: key, turnID: r.turnID, delGroup: dg}
					a.delegationGroups[key] = dg
				}
				r.delGroup = dg
				dg.members.Set([]*transcriptRow{r})
				gs.lastDelGroup = dg
			}
			gs.lastKind = runDelegation
			gs.lastTurn = r.turnID
			gs.lastActGroup = nil

		case r.isActivity():
			if r.turnID != "" {
				if g := gs.activeActGroup[r.turnID]; g != nil {
					r.group = g
					g.members.Set(append(slices.Clone(g.members.Peek()), r))
				} else {
					n := gs.actSegCount[r.turnID]
					gs.actSegCount[r.turnID] = n + 1
					var key string
					if n == 0 {
						key = "activity-turn:" + r.turnID
					} else {
						key = fmt.Sprintf("activity-turn:%s#%d", r.turnID, n)
					}
					g := a.activityGroups[key]
					if g == nil {
						g = a.newActivityGroup(key, r.turnID, nil)
						a.activityGroups[key] = g
					}
					r.group = g
					g.members.Set([]*transcriptRow{r})
					gs.activeActGroup[r.turnID] = g
				}
				gs.lastActGroup = nil
			} else if gs.lastKind == runActivity && gs.lastTurn == "" && gs.lastActGroup != nil {
				old := gs.lastActGroup
				nextMembers := append(slices.Clone(old.members.Peek()), r)
				delete(a.activityGroups, old.header.id)
				old.cancelEnter()
				old.cancelFold()
				key := "activity:" + r.id
				g := a.newActivityGroup(key, "", nextMembers)
				for _, m := range nextMembers {
					m.group = g
				}
				a.activityGroups[key] = g
				gs.lastActGroup = g
				invalidateCache = true
			} else {
				key := "activity:" + r.id
				g := a.activityGroups[key]
				if g == nil {
					g = a.newActivityGroup(key, "", nil)
					a.activityGroups[key] = g
				}
				r.group = g
				g.members.Set([]*transcriptRow{r})
				gs.lastActGroup = g
			}
			gs.lastKind = runActivity
			gs.lastTurn = r.turnID
			gs.lastDelGroup = nil

		default:
			if r.turnID == "" {
				gs.lastKind = runNone
				gs.lastTurn = ""
				gs.lastActGroup = nil
				gs.lastDelGroup = nil
			} else if gs.lastKind == runDelegation {
				gs.lastKind = runNone
				gs.lastTurn = ""
				gs.lastActGroup = nil
				gs.lastDelGroup = nil
			}
		}
	}

	wasEmpty := len(a.rows.Peek()) == 0
	a.transcriptIndex.addRow(r)
	a.rows.Set(append(a.rows.Peek(), r))
	if invalidateCache {
		a.invalidateDisplayCache()
	} else {
		a.appendRowToDisplayCache(r, wasEmpty)
	}
}

func (a *App) replaceActivityGroups(groups map[string]*activityGroup) {
	for k, g := range a.activityGroups {
		if groups[k] != g {
			g.cancelEnter()
			g.cancelFold()
		}
	}
	a.activityGroups = groups
}

func (a *App) displayCacheKeyFor(sess client.Session, autoCollapse bool) displayCacheKey {
	return displayCacheKey{
		activeTurnID:   sess.ActiveTurnID,
		activeTurnOpen: sess.State == client.SessionRunning || sess.State == client.SessionWaitingApproval,
		autoCollapse:   autoCollapse,
		planActive:     a.activePlanVisible(sess),
	}
}

func (a *App) appendRowToDisplayCache(r *transcriptRow, wasEmpty bool) {
	c := &a.displayCache
	sess := a.activeSess.Peek()
	autoCollapse := a.shellApp().appPrefs.Peek().AutoCollapseSteps
	key := a.displayCacheKeyFor(sess, autoCollapse)
	if !c.valid || c.key != key {
		c.valid = false
		a.bumpDisplayCacheRev()
		return
	}

	prevBaseGen := c.baseGen
	changed := false
	appendVisible := func(v *transcriptRow) {
		c.base = append(c.base, v)
		if c.risenCheckedID != "" && v.id == c.risenCheckedID {
			c.risenPresent = true
		}
		changed = true
	}

	if dg := r.delGroup; dg != nil {
		if list := dg.members.Peek(); len(list) > 0 && r == list[0] {
			appendVisible(dg.header)
		}
	} else if group := r.group; group != nil {
		if key.planActive && isPlanHiddenToolRow(r) {
			// Hidden plan-update tool call while live plan tray is active.
		} else {
			if !c.emittedGroups[group] {
				if c.emittedGroups == nil {
					c.emittedGroups = make(map[*activityGroup]bool)
				}
				c.emittedGroups[group] = true
				appendVisible(group.header)
			}
			if group.openPeek(sess, autoCollapse) || group.folding.Peek() {
				appendVisible(r)
			}
		}
	} else if r.kind == client.ItemToolCall {
		// Hidden tool call without payload or superseded completed delegation call.
	} else if r.kind == client.ItemApproval {
		hidden := r.decision != nil && r.decision.Peek() == client.ApprovalApproved && !r.scopedApproval()
		if c.approvalHidden == nil {
			c.approvalHidden = make(map[*transcriptRow]bool)
		}
		c.approvalHidden[r] = hidden
		if !hidden {
			appendVisible(r)
		}
	} else {
		appendVisible(r)
	}

	if changed {
		c.baseGen++
		if c.risenCheckedID != "" && c.risenBaseGen == prevBaseGen {
			c.risenBaseGen = c.baseGen
		}
		a.bumpDisplayCacheRev()
	} else if wasEmpty && a.hasMoreItems.Peek() {
		// Transitioning from 0 to 1 rows reveals loadEarlierRow when hasMoreItems is set.
		a.bumpDisplayCacheRev()
	}
}

func (a *App) removeRowsFromDisplayCache(targets ...*transcriptRow) {
	c := &a.displayCache
	if !c.valid {
		a.bumpDisplayCacheRev()
		return
	}
	removed := false
	risenRemoved := false
	out := c.base[:0]
	for _, r := range c.base {
		match := false
		for _, t := range targets {
			if t != nil && r == t {
				match = true
				break
			}
		}
		if match {
			removed = true
			if c.risenCheckedID != "" && r.id == c.risenCheckedID {
				risenRemoved = true
			}
			continue
		}
		out = append(out, r)
	}
	c.base = out
	if removed {
		c.baseGen++
		c.baseRebuildGen++
		if risenRemoved {
			c.risenBaseGen = 0
		} else if c.risenCheckedID != "" && c.risenBaseGen == c.baseGen-1 {
			c.risenBaseGen = c.baseGen
		}
		a.bumpDisplayCacheRev()
	}
}

func (a *App) applyToolCompletion(r *transcriptRow, tool *client.ToolCall) {
	if r == nil || tool == nil {
		return
	}
	wasNil := r.tool == nil
	wasPlanHidden := isPlanHiddenToolRow(r)
	delegChanged := r.updateTool(tool)
	nowPlanHidden := isPlanHiddenToolRow(r)

	if wasNil {
		a.setTranscriptRows(a.rows.Peek())
		return
	}
	if delegChanged && r.turnID != "" && a.groupState.delegationTurns[r.turnID] {
		if isCompletedDelegationCall(*tool) {
			a.hideCompletedDelegationToolRow(r)
		} else {
			a.setTranscriptRows(a.rows.Peek())
		}
		return
	}
	if wasPlanHidden != nowPlanHidden && a.activePlanVisible(a.activeSess.Peek()) {
		a.invalidateDisplayCache()
	}
}

func (a *App) hideCompletedDelegationToolRow(r *transcriptRow) {
	g := r.group
	if g == nil {
		return
	}
	oldMembers := g.members.Peek()
	wasFirst := len(oldMembers) > 0 && oldMembers[0] == r
	nextMembers := make([]*transcriptRow, 0, len(oldMembers))
	for _, m := range oldMembers {
		if m != r {
			nextMembers = append(nextMembers, m)
		}
	}
	r.group = nil
	if len(nextMembers) == 0 {
		if a.groupState.actSegCount[r.turnID] > 1 ||
			a.groupState.delSegCount[r.turnID] > 1 ||
			(a.groupState.lastKind == runActivity && a.groupState.lastTurn == r.turnID) {
			// Removing an earlier segment can shift #N keys, leave groupState.lastKind
			// pointing at the deleted run, or allow adjacent delegation runs in this turn to merge.
			a.setTranscriptRows(a.rows.Peek())
			return
		}
		delete(a.activityGroups, g.header.id)
		g.cancelEnter()
		g.cancelFold()
		if a.groupState.activeActGroup[r.turnID] == g {
			delete(a.groupState.activeActGroup, r.turnID)
		}
		if a.groupState.actSegCount[r.turnID] > 0 {
			a.groupState.actSegCount[r.turnID]--
		}
		if a.groupState.lastActGroup == g {
			a.groupState.lastActGroup = nil
		}
		delete(a.displayCache.emittedGroups, g)
		a.removeRowsFromDisplayCache(g.header, r)
		return
	}
	g.members.Set(nextMembers)
	if a.displayCache.valid && (wasFirst || a.displayCache.key.planActive) {
		// Removing the first member can shift group.header past an intermediate assistant row,
		// and under planActive the remaining members may all be hidden plan updates.
		a.invalidateDisplayCache()
		return
	}
	a.removeRowsFromDisplayCache(r)
}

func (a *App) applyApprovalUpdate(r *transcriptRow, decision client.ApprovalDecision) {
	if r == nil || r.decision == nil {
		return
	}
	wasApproved := r.decision.Peek() == client.ApprovalApproved && !r.scopedApproval()
	r.decision.Set(decision)
	nowApproved := decision == client.ApprovalApproved && !r.scopedApproval()
	if wasApproved == nowApproved {
		return
	}
	// If an approval sits between two mergeable legacy or delegation runs, hiding/unhiding it
	// can merge or split those runs; fall back to full regrouping in that rare case.
	rows := a.rows.Peek()
	idx := -1
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i] == r {
			idx = i
			break
		}
	}
	if idx >= 0 && idx+1 < len(rows) {
		if r.turnID == "" {
			a.setTranscriptRows(rows)
			return
		}
		if idx > 0 && rows[idx-1].delegation && rows[idx+1].delegation && rows[idx-1].turnID == rows[idx+1].turnID {
			a.setTranscriptRows(rows)
			return
		}
	}
	if a.displayCache.approvalHidden != nil {
		a.displayCache.approvalHidden[r] = nowApproved
	}
	if nowApproved {
		a.removeRowsFromDisplayCache(r)
	} else {
		a.invalidateDisplayCache()
	}
}

func (a *App) rebuildDisplayCache(rows []*transcriptRow, sess client.Session, autoCollapse bool, key displayCacheKey) {
	c := &a.displayCache
	if cap(c.base) < len(rows) {
		c.base = make([]*transcriptRow, 0, len(rows)+16)
	} else {
		c.base = c.base[:0]
	}
	if c.emittedGroups == nil {
		c.emittedGroups = make(map[*activityGroup]bool, len(a.activityGroups))
	} else {
		clear(c.emittedGroups)
	}
	if c.approvalHidden != nil {
		clear(c.approvalHidden)
	}

	risenID := c.risenCheckedID
	risenFound := false

	for _, row := range rows {
		if dg := row.delGroup; dg != nil {
			if list := dg.members.Peek(); len(list) > 0 && row == list[0] {
				c.base = append(c.base, dg.header)
				if risenID != "" && dg.header.id == risenID {
					risenFound = true
				}
			}
			continue
		}
		if group := row.group; group != nil {
			if key.planActive && isPlanHiddenToolRow(row) {
				continue
			}
			if !c.emittedGroups[group] {
				c.emittedGroups[group] = true
				c.base = append(c.base, group.header)
				if risenID != "" && group.header.id == risenID {
					risenFound = true
				}
			}
			if !group.openPeek(sess, autoCollapse) && !group.folding.Peek() {
				continue
			}
		} else if row.kind == client.ItemToolCall {
			// A historical record may have no decodable tool payload, or a completed delegation call superseded by a delegation block.
			continue
		} else if row.kind == client.ItemApproval {
			hidden := row.decision != nil && row.decision.Peek() == client.ApprovalApproved && !row.scopedApproval()
			if c.approvalHidden == nil {
				c.approvalHidden = make(map[*transcriptRow]bool)
			}
			c.approvalHidden[row] = hidden
			if hidden {
				// Hide approved permission rows from the transcript (executed tool calls already live in the activity block), matching Zeron.
				continue
			}
		}
		c.base = append(c.base, row)
		if risenID != "" && row.id == risenID {
			risenFound = true
		}
	}

	c.valid = true
	c.key = key
	c.baseGen++
	c.baseRebuildGen++
	if risenID != "" {
		c.risenBaseGen = c.baseGen
		c.risenPresent = risenFound
	}
}

func (a *App) hasRisenPromptInBase(promptID string) bool {
	c := &a.displayCache
	if c.risenCheckedID == promptID && c.risenBaseGen == c.baseGen {
		return c.risenPresent
	}
	found := false
	for i := len(c.base) - 1; i >= 0; i-- {
		if c.base[i].id == promptID {
			found = true
			break
		}
	}
	c.risenCheckedID = promptID
	c.risenBaseGen = c.baseGen
	c.risenPresent = found
	return found
}

func (a *App) assembleDisplayRows(hasLoadEarlier, hasPendingThink, hasRunway bool) []*transcriptRow {
	c := &a.displayCache
	if c.outValid &&
		c.outBaseGen == c.baseGen &&
		c.outPrefix == hasLoadEarlier &&
		c.outPending == hasPendingThink &&
		c.outRunway == hasRunway {
		return c.outBufs[c.activeBuf].rows
	}

	nextIdx := 0
	for i := range c.outBufs {
		if i != c.activeBuf && i != c.memoBufIdx {
			nextIdx = i
			break
		}
	}
	b := &c.outBufs[nextIdx]
	prefixLen := 0
	if hasLoadEarlier {
		prefixLen = 1
	}
	suffixLen := 0
	if hasPendingThink {
		suffixLen++
	}
	if hasRunway {
		suffixLen++
	}
	need := prefixLen + len(c.base) + suffixLen

	if b.rebuildGen != 0 && b.rebuildGen == c.baseRebuildGen && b.hasLoadEarlier == hasLoadEarlier && b.syncedBaseLen <= len(c.base) {
		out := b.rows[:prefixLen+b.syncedBaseLen]
		out = append(out, c.base[b.syncedBaseLen:]...)
		if hasPendingThink {
			out = append(out, a.pendingThinkRow)
		}
		if hasRunway {
			out = append(out, a.runwayRow)
		}
		b.rows = out
		b.syncedBaseLen = len(c.base)
	} else {
		out := b.rows[:0]
		if cap(out) < need {
			out = make([]*transcriptRow, 0, need+16)
		}
		if hasLoadEarlier {
			out = append(out, a.loadEarlierRow)
		}
		out = append(out, c.base...)
		if hasPendingThink {
			out = append(out, a.pendingThinkRow)
		}
		if hasRunway {
			out = append(out, a.runwayRow)
		}
		b.rows = out
		b.rebuildGen = c.baseRebuildGen
		b.hasLoadEarlier = hasLoadEarlier
		b.syncedBaseLen = len(c.base)
	}

	c.activeBuf = nextIdx
	c.outValid = true
	c.outBaseGen = c.baseGen
	c.outPrefix = hasLoadEarlier
	c.outPending = hasPendingThink
	c.outRunway = hasRunway
	return b.rows
}

func (a *App) displayRows() []*transcriptRow {
	if a.displayCacheRev != nil {
		a.displayCacheRev.Get()
	}
	sess := a.activeSess.Get()
	autoCollapse := a.shellApp().appPrefs.Get().AutoCollapseSteps
	hasMore := a.hasMoreItems.Get()
	rows := a.rows.Peek()

	key := a.displayCacheKeyFor(sess, autoCollapse)
	if a.displayCache.valid && len(a.displayCache.approvalHidden) > 0 {
		for r, wasHidden := range a.displayCache.approvalHidden {
			nowHidden := r.decision != nil && r.decision.Peek() == client.ApprovalApproved && !r.scopedApproval()
			if nowHidden != wasHidden {
				a.displayCache.valid = false
				break
			}
		}
	}
	if !a.displayCache.valid || a.displayCache.key != key {
		a.rebuildDisplayCache(rows, sess, autoCollapse, key)
	}

	hasLoadEarlier := hasMore && len(rows) > 0
	hasPendingThink := sess.State == client.SessionRunning && !worktreeSetupBlockingTurn(sess)
	hasAny := hasLoadEarlier || len(a.displayCache.base) > 0 || hasPendingThink
	hasRunway := false
	if hasAny {
		if a.foldTailActive.Get() {
			hasRunway = true
		} else if promptID := a.risenPromptID.Get(); promptID != "" {
			if (hasLoadEarlier && a.loadEarlierRow.id == promptID) ||
				(hasPendingThink && a.pendingThinkRow.id == promptID) ||
				a.hasRisenPromptInBase(promptID) {
				hasRunway = true
			}
		}
	}

	return a.assembleDisplayRows(hasLoadEarlier, hasPendingThink, hasRunway)
}

func (a *App) lastUserRowIDPeek() string {
	rows := a.rows.Peek()
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].kind == client.ItemUserMessage {
			return rows[i].id
		}
	}
	return ""
}

func (a *App) stopRiseGlideTimer() {
	if a.riseGlideCancel != nil {
		a.riseGlideCancel()
		a.riseGlideCancel = nil
	}
}

func (a *App) clearRise() {
	a.pendingRiseKey = client.SessionKey{}
	a.pendingRisePrevUserID = ""
	a.riseGlidePending = ""
	a.stopRiseGlideTimer()
	a.riseGliding.Set(false)
	a.risenPromptID.Set("")
	a.risenContentH.Set(0)
	a.clearFoldTail()
}

func (a *App) absorbFoldDelta(delta float32, anim myui.Animation) {
	if a.foldTailAdjust != nil {
		a.foldTailAdjust(delta, anim)
	}
}

func (a *App) clearFoldTail() {
	if a.stopHoldPlace != nil {
		a.stopHoldPlace()
	}
	if a.foldTailClear != nil {
		a.foldTailClear()
	} else {
		a.foldTailActive.Set(false)
	}
}

func (a *App) startRise(index int) {
	rows := a.rows.Peek()
	promptID := rows[index].id
	anchor := rows[index]
	if index > 0 && rows[index-1].turnID == anchor.turnID {
		if _, _, ok := rows[index-1].providerSwitch(); ok {
			anchor = rows[index-1]
			index--
		}
	}
	if promptID == "" {
		return
	}
	// Only add a tail runway when earlier messages exist above the sent prompt;
	// the very first message of a session is already positioned at the top.
	if index == 0 {
		a.clearRise()
		return
	}
	a.stopRiseGlideTimer()
	a.clearFoldTail()
	// Seed a conservative single-line user-bubble height (plus already-measured pendingThinkRow
	// if SessionRunning arrived before ItemUserMessage) so frame 1 runway does not overshoot.
	initialH := float32(52)
	if a.activeSess.Peek().State == client.SessionRunning && a.pendingThinkRow.measuredH > 0 {
		initialH += a.pendingThinkRow.measuredH
	}
	a.risenContentH.Set(initialH)
	a.risenPromptID.Set(anchor.id)
	if a.listEl == nil || !a.listEl.Valid() {
		return
	}
	if a.listEl.AtEnd() {
		// Hold the old conversation in place for 1 layout pass so List syncs the new prompt
		// and runway row, then glide smoothly to the top once the prompt row is measured.
		// Mark riseGliding so the "Jump to latest" pill does not flash during the 280ms glide.
		a.riseGlidePending = promptID
		a.riseGliding.Set(true)
		a.listEl.HoldPlace()
	} else {
		// Sending while scrolled far up in history: flush pending reactive list updates first
		// (critical inside c.Post batches so l.v.n includes the new prompt + runway row)
		// before scrolling straight to the newly risen prompt and re-engaging FollowEnd.
		a.riseGlidePending = ""
		a.riseGliding.Set(false)
		myui.Flush()
		a.listEl.ScrollToEnd()
	}
}

func (a *App) finishPendingRiseGlide(promptID string, ctx *myui.Context) {
	if a.riseGlidePending == "" || a.riseGlidePending != promptID {
		return
	}
	a.riseGlidePending = ""
	if a.listEl == nil || !a.listEl.Valid() {
		a.riseGliding.Set(false)
		return
	}
	display := myui.Untrack(a.displayRows)
	for i, r := range display {
		if r.id == a.risenPromptID.Peek() {
			a.listEl.ScrollTo(i, s.Start, myui.Animation{
				Duration: 280 * time.Millisecond,
				Ease:     myui.CubicBezier(.165, .84, .44, 1),
			})
			a.stopRiseGlideTimer()
			if ctx != nil {
				a.riseGlideCancel = ctx.After(300*time.Millisecond, func() {
					a.riseGlideCancel = nil
					a.riseGliding.Set(false)
				})
			} else {
				a.riseGliding.Set(false)
			}
			return
		}
	}
	a.riseGliding.Set(false)
}

func (a *App) isRowInRisenTurn(r *transcriptRow) bool {
	promptID := a.risenPromptID.Peek()
	if promptID == "" || r == nil || r == a.runwayRow || r == a.loadEarlierRow {
		return false
	}
	if r.id == promptID || r == a.pendingThinkRow {
		return true
	}
	rows := a.rows.Peek()
	for i := len(rows) - 1; i >= 0; i-- {
		cur := rows[i]
		if cur == r || (cur.group != nil && cur.group.header == r) || (cur.delGroup != nil && cur.delGroup.header == r) {
			return true
		}
		if cur.id == promptID {
			return false
		}
	}
	return false
}

func (a *App) risenTurnSignature() string {
	promptID := a.risenPromptID.Get()
	if promptID == "" {
		return ""
	}
	rows := a.rows.Get()
	startIdx := -1
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].id == promptID {
			startIdx = i
			break
		}
	}
	if startIdx < 0 {
		return ""
	}
	sess := a.activeSess.Get()
	var b strings.Builder
	for _, row := range rows[startIdx:] {
		if dg := row.delGroup; dg != nil {
			if list := dg.members.Peek(); len(list) > 0 && row == list[0] {
				b.WriteString(dg.header.id)
				b.WriteByte('\n')
			}
			continue
		}
		if group := row.group; group != nil {
			if list := group.members.Peek(); len(list) > 0 && row == list[0] {
				b.WriteString(group.header.id)
				b.WriteByte('\n')
			}
			if !group.open(sess, a.shellApp().appPrefs.Get().AutoCollapseSteps) && !group.folding.Get() {
				continue
			}
		} else if row.kind == client.ItemToolCall {
			continue
		} else if row.kind == client.ItemApproval && row.decision != nil && row.decision.Get() == client.ApprovalApproved && !row.scopedApproval() {
			continue
		}
		b.WriteString(row.id)
		b.WriteByte('\n')
	}
	if sess.State == client.SessionRunning {
		b.WriteString(a.pendingThinkRow.id)
		b.WriteByte('\n')
	}
	return b.String()
}

func (a *App) maybeClearFilledRise(sum float32) {
	if a.risenPromptID.Peek() == "" || a.riseGlidePending != "" || a.riseGliding.Peek() {
		return
	}
	if a.lastLogicalH > 0 && sum >= a.lastLogicalH && a.activeSess.Peek().State != client.SessionRunning {
		a.clearRise()
	}
}

func (a *App) syncRisenContentHeight() {
	promptID := a.risenPromptID.Peek()
	if promptID == "" {
		if a.risenContentH.Peek() != 0 {
			a.risenContentH.Set(0)
		}
		return
	}
	rows := a.rows.Peek()
	startIdx := -1
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].id == promptID {
			startIdx = i
			break
		}
	}
	if startIdx < 0 {
		return
	}
	sess := a.activeSess.Peek()
	autoCollapse := a.shellApp().appPrefs.Peek().AutoCollapseSteps
	var sum float32
	measured := 0
	for _, row := range rows[startIdx:] {
		if dg := row.delGroup; dg != nil {
			if list := dg.members.Peek(); len(list) > 0 && row == list[0] {
				if dg.header.measuredH > 0 {
					sum += dg.header.measuredH
					measured++
				}
			}
			continue
		}
		if group := row.group; group != nil {
			if list := group.members.Peek(); len(list) > 0 && row == list[0] {
				if group.header.measuredH > 0 {
					sum += group.header.measuredH
					measured++
				}
			}
			if !group.openPeek(sess, autoCollapse) && !group.folding.Peek() {
				continue
			}
		} else if row.kind == client.ItemToolCall {
			continue
		} else if row.kind == client.ItemApproval && row.decision != nil && row.decision.Peek() == client.ApprovalApproved && !row.scopedApproval() {
			continue
		}
		if row.measuredH > 0 {
			sum += row.measuredH
			measured++
		}
	}
	if sess.State == client.SessionRunning && a.pendingThinkRow.measuredH > 0 {
		sum += a.pendingThinkRow.measuredH
		measured++
	}
	if measured == 0 {
		return
	}
	if diff := sum - a.risenContentH.Peek(); diff > 0.005 || diff < -0.005 {
		a.risenContentH.Set(sum)
	}
	a.maybeClearFilledRise(sum)
}
