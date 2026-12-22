package ui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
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
	live           bool
	createdAt      time.Time
	turnID         string
	id             string
	kind           client.ItemKind
	text           *myui.Signal[string]
	done           *myui.Signal[bool]
	attachments    []string
	tool           *myui.Signal[client.ToolCall]
	expanded       *myui.Signal[bool]
	editsExpanded  *myui.Signal[bool]  // an assistant reply's edits card
	durationMS     *myui.Signal[int64] // a thought's time, set once it completes
	outputExpanded *myui.Signal[bool]
	approval       *client.Approval
	decision       *myui.Signal[client.ApprovalDecision]
	notice         *myui.Signal[client.StatusNotice]
	delegation     bool
	group          *activityGroup
	delGroup       *delegationGroup
	measuredH      float32
	listRowEl      myui.Element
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
	if it.Kind == client.ItemThinking || it.Kind == client.ItemToolCall || it.Kind == client.ItemUserMessage {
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
	if it.Approval != nil {
		ap := *it.Approval
		r.approval = &ap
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

type activityGroup struct {
	folding      *myui.Signal[bool]
	stopFold     func()
	animateEnter bool
	stopEnter    func()
	header       *transcriptRow
	members      *myui.Signal[[]*transcriptRow]
	choice       *myui.Signal[activityDisclosure]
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

func (a *App) pendingApproval() *transcriptRow {
	for _, r := range a.rows.Get() {
		if r.kind == client.ItemApproval && r.approval != nil && r.decision != nil && r.decision.Get() == client.ApprovalPending {
			return r
		}
	}
	return nil
}

func (a *App) pendingApprovalPeek() *transcriptRow {
	for _, r := range a.rows.Peek() {
		if r.kind == client.ItemApproval && r.approval != nil && r.decision != nil && r.decision.Peek() == client.ApprovalPending {
			return r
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
	if a.hostByIDPeek(key.HostID).Kind == client.HostRemote {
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
		return
	}
	earlier, hasMore, err := a.client.LoadEarlierItems(context.Background(), key)
	if err != nil {
		a.setClientErr(err)
		return
	}
	a.prependEarlierItems(earlier, hasMore)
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
			if it.Approval != nil && existing.decision != nil {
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
	for _, row := range rows {
		row.group = nil
		row.delGroup = nil
		if row.delegation && row.turnID != "" {
			delegationTurns[row.turnID] = true
		}
	}

	// Build contiguous runs so legacy items (turnID == "") can be keyed by their last
	// item (stable across loadEarlier prepends), while turn items split cleanly around
	// standalone delegation blocks without splitting around intermediate assistant messages.
	type runKind uint8
	const (
		runNone runKind = iota
		runActivity
		runDelegation
	)
	type groupedRun struct {
		kind   runKind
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
		if row.kind == client.ItemApproval && row.decision != nil && row.decision.Peek() == client.ApprovalApproved {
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

	for _, run := range runs {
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
				group = &activityGroup{
					choice:  myui.NewSignal(activityAutomatic),
					folding: myui.NewSignal(false),
					members: myui.NewSignalFunc([]*transcriptRow(nil), slices.Equal),
				}
				group.header = &transcriptRow{id: key, turnID: run.turnID, group: group}
			}
			groups[key] = group
			for _, row := range run.rows {
				row.group = group
			}
			group.members.Set(run.rows)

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
		}
	}

	a.replaceActivityGroups(groups)
	a.delegationGroups = delGroups
	a.rows.Set(rows)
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

func (a *App) displayRows() []*transcriptRow {
	rows := a.rows.Get()
	sess := a.activeSess.Get()
	out := make([]*transcriptRow, 0, len(rows)+2)
	if a.hasMoreItems.Get() && len(rows) > 0 {
		out = append(out, a.loadEarlierRow)
	}
	for _, row := range rows {
		if dg := row.delGroup; dg != nil {
			if list := dg.members.Peek(); len(list) > 0 && row == list[0] {
				out = append(out, dg.header)
			}
			continue
		}
		if group := row.group; group != nil {
			if list := group.members.Peek(); len(list) > 0 && row == list[0] {
				out = append(out, group.header)
			}
			if !group.open(sess, a.shellApp().appPrefs.Get().AutoCollapseSteps) && !group.folding.Get() {
				continue
			}
		} else if row.kind == client.ItemToolCall {
			// A historical record may have no decodable tool payload, or a completed delegation call superseded by a delegation block.
			continue
		} else if row.kind == client.ItemApproval && row.decision != nil && row.decision.Get() == client.ApprovalApproved {
			// Hide approved permission rows from the transcript (executed tool calls already live in the activity block), matching Zeron.
			continue
		}
		out = append(out, row)
	}
	if sess.State == client.SessionRunning {
		out = append(out, a.pendingThinkRow)
	}
	return a.appendRunwayIfRisen(out)
}

func (a *App) appendRunwayIfRisen(out []*transcriptRow) []*transcriptRow {
	if len(out) == 0 {
		return out
	}
	if a.foldTailActive.Get() {
		return append(out, a.runwayRow)
	}
	promptID := a.risenPromptID.Get()
	if promptID == "" {
		return out
	}
	for _, r := range out {
		if r.id == promptID {
			return append(out, a.runwayRow)
		}
	}
	return out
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
	display := a.displayRows()
	var b strings.Builder
	inTurn := false
	for _, r := range display {
		if r == a.runwayRow {
			continue
		}
		if r.id == promptID {
			inTurn = true
		}
		if !inTurn {
			continue
		}
		b.WriteString(r.id)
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
	display := myui.Untrack(a.displayRows)
	inTurn := false
	var sum float32
	measured := 0
	for _, r := range display {
		if r == a.runwayRow {
			continue
		}
		if r.id == promptID {
			inTurn = true
		}
		if !inTurn {
			continue
		}
		if r.measuredH > 0 {
			sum += r.measuredH
			measured++
		}
	}
	if measured == 0 {
		return
	}
	if diff := sum - a.risenContentH.Peek(); diff > 0.005 || diff < -0.005 {
		a.risenContentH.Set(sum)
	}
	a.maybeClearFilledRise(sum)
}
