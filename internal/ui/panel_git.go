package ui

import (
	"context"
	"crypto/sha256"
	"fmt"
	"path"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

type panelGitState struct {
	pushing               *myui.Signal[bool]
	opFailure             *myui.Signal[*gitOpFailure]
	opFailureDetails      *myui.Signal[bool]
	remoteBranches        *myui.Signal[[]string]
	baseFilter            *myui.Signal[string]
	base                  string
	scopeMenu, baseMenu   *myui.Signal[bool]
	scope                 *myui.Signal[string] // working, branch or turn
	status                *myui.Signal[*protocol.RepositoryResult]
	filter                *myui.Signal[string]
	commitMsg             *myui.Signal[string]
	busy                  *myui.Signal[bool]
	refreshing            *myui.Signal[bool]
	selected              *myui.Signal[string]
	expanded              map[string]*myui.Signal[bool]
	branches              *myui.Signal[[]string]
	branchMenuOpen        *myui.Signal[bool]
	branchFilter          *myui.Signal[string]
	branchTags            *myui.Signal[map[string]string]
	newBranchName         *myui.Signal[string]
	moreMenuOpen          *myui.Signal[bool]
	commitMenuOpen        *myui.Signal[bool]
	discardTarget         *myui.Signal[string] // Empty selects all listed changes.
	discardOpen           *myui.Signal[bool]
	collapsedDirs         map[string]*myui.Signal[bool]
	statusSeq             uint64
	branchesSeq           uint64
	needsRefresh          bool
	refreshTrigger        *myui.Signal[uint64]
	commitDialogOpen      *myui.Signal[bool]
	commitDialogMode      *myui.Signal[commitDialogMode]
	dialogSelectedPaths   *myui.Signal[[]string]
	dialogPreselectHint   []string
	dialogSelectionInit   bool
	dialogFilesExpanded   *myui.Signal[bool]
	dialogAmend           *myui.Signal[bool]
	dialogBaseBranch      *myui.Signal[string]
	dialogBaseMenuOpen    *myui.Signal[bool]
	dialogBaseFilter      *myui.Signal[string]
	dialogPRTitle         *myui.Signal[string]
	dialogPRBody          *myui.Signal[string]
	dialogPRDraft         *myui.Signal[bool]
	dialogDrafting        *myui.Signal[bool]
	dialogDraftSource     *myui.Signal[string]
	dialogDraftSeq        uint64
	dialogPRDirty         bool
	dialogRunning         *myui.Signal[bool]
	dialogStageLabel      *myui.Signal[string]
	dialogCommitDone      *myui.Signal[bool]
	dialogPushDone        *myui.Signal[bool]
	dialogFailure         *myui.Signal[*gitOpFailure]
	dialogFailureDetails  *myui.Signal[bool]
	dialogNewBranchMode   *myui.Signal[bool]
	dialogNewBranchInput  *myui.Signal[string]
	stashMenuOpen         *myui.Signal[bool]
	stashes               *myui.Signal[[]protocol.StashEntry]
	stashLoading          *myui.Signal[bool]
	stashLoaded           bool
	stashNote             *myui.Signal[string]
	stashIncludeUntracked *myui.Signal[bool]
	stashDropTarget       *myui.Signal[*protocol.StashEntry]
	stashDropOpen         *myui.Signal[bool]
	stashSeq              uint64
	commitDrafting        *myui.Signal[bool]
	commitDraftSeq        uint64
	commitDraftCancel     context.CancelFunc

	wrap *myui.Signal[bool]
}

func newPanelGitState(wrap bool) *panelGitState {
	return &panelGitState{
		pushing:               myui.NewSignal(false),
		opFailure:             myui.NewSignal[*gitOpFailure](nil),
		opFailureDetails:      myui.NewSignal(false),
		remoteBranches:        myui.NewSignalFunc([]string(nil), slices.Equal[[]string]),
		baseFilter:            myui.NewSignal(""),
		scope:                 myui.NewSignal("working"),
		scopeMenu:             myui.NewSignal(false),
		baseMenu:              myui.NewSignal(false),
		wrap:                  myui.NewSignal(wrap),
		status:                myui.NewSignal[*protocol.RepositoryResult](nil),
		filter:                myui.NewSignal(""),
		commitMsg:             myui.NewSignal(""),
		busy:                  myui.NewSignal(false),
		refreshing:            myui.NewSignal(false),
		selected:              myui.NewSignal(""),
		expanded:              make(map[string]*myui.Signal[bool]),
		branches:              myui.NewSignalFunc([]string(nil), nil),
		branchMenuOpen:        myui.NewSignal(false),
		branchFilter:          myui.NewSignal(""),
		branchTags:            myui.NewSignalFunc(map[string]string(nil), nil),
		newBranchName:         myui.NewSignal(""),
		moreMenuOpen:          myui.NewSignal(false),
		commitMenuOpen:        myui.NewSignal(false),
		discardTarget:         myui.NewSignal(""),
		discardOpen:           myui.NewSignal(false),
		collapsedDirs:         make(map[string]*myui.Signal[bool]),
		refreshTrigger:        myui.NewSignal[uint64](0),
		commitDialogOpen:      myui.NewSignal(false),
		commitDialogMode:      myui.NewSignal(commitModeCommit),
		dialogSelectedPaths:   myui.NewSignalFunc([]string(nil), slices.Equal[[]string]),
		dialogFilesExpanded:   myui.NewSignal(false),
		dialogAmend:           myui.NewSignal(false),
		dialogBaseBranch:      myui.NewSignal(""),
		dialogBaseMenuOpen:    myui.NewSignal(false),
		dialogBaseFilter:      myui.NewSignal(""),
		dialogPRTitle:         myui.NewSignal(""),
		dialogPRBody:          myui.NewSignal(""),
		dialogPRDraft:         myui.NewSignal(false),
		dialogDrafting:        myui.NewSignal(false),
		dialogDraftSource:     myui.NewSignal(""),
		dialogRunning:         myui.NewSignal(false),
		dialogStageLabel:      myui.NewSignal(""),
		dialogCommitDone:      myui.NewSignal(false),
		dialogPushDone:        myui.NewSignal(false),
		dialogFailure:         myui.NewSignal[*gitOpFailure](nil),
		dialogFailureDetails:  myui.NewSignal(false),
		dialogNewBranchMode:   myui.NewSignal(false),
		dialogNewBranchInput:  myui.NewSignal(""),
		stashMenuOpen:         myui.NewSignal(false),
		stashes:               myui.NewSignalFunc([]protocol.StashEntry(nil), slices.Equal[[]protocol.StashEntry]),
		stashLoading:          myui.NewSignal(false),
		stashNote:             myui.NewSignal(""),
		stashIncludeUntracked: myui.NewSignal(false),
		stashDropTarget:       myui.NewSignal[*protocol.StashEntry](nil),
		stashDropOpen:         myui.NewSignal(false),
		commitDrafting:        myui.NewSignal(false),
	}
}

func (g *panelGitState) dirExpandedSignal(key string) *myui.Signal[bool] {
	sig, ok := g.collapsedDirs[key]
	if !ok {
		sig = myui.NewSignal(true)
		g.collapsedDirs[key] = sig
	}
	return sig
}

type githubBitmap struct {
	digest [sha256.Size]byte
	bitmap *myui.Bitmap
}

type panelHistoryState struct {
	scroll      *myui.ScrollState
	branch      *myui.Signal[string]
	allBranches *myui.Signal[bool]
	origin      string
	avatars     map[string]*myui.Bitmap
	branches    *myui.Signal[*protocol.RepositoryResult]
	fileQuery   *myui.Signal[string]

	commits       *myui.Signal[[]protocol.Revision]
	filter        *myui.Signal[string]
	busy          *myui.Signal[bool]
	enriching     *myui.Signal[bool]
	historyErr    *myui.Signal[string]
	selectedRev   *myui.Signal[string]
	graphFocus    *historyGraphFocus
	revDetail     *myui.Signal[*protocol.RepositoryResult]
	revLoading    *myui.Signal[bool]
	revErr        *myui.Signal[string]
	expanded      map[string]*myui.Signal[bool]
	full          *myui.Signal[bool]
	cancelHistory context.CancelFunc
	historySeq    uint64
	revSeq        uint64

	loadedOnce bool
}

func newPanelHistoryState() *panelHistoryState {
	return &panelHistoryState{
		scroll:      myui.NewScrollState(),
		branch:      myui.NewSignal(""),
		allBranches: myui.NewSignal(false),
		avatars:     make(map[string]*myui.Bitmap),
		branches:    myui.NewSignal[*protocol.RepositoryResult](nil),
		fileQuery:   myui.NewSignal(""),
		commits:     myui.NewSignalFunc([]protocol.Revision(nil), nil),
		filter:      myui.NewSignal(""),
		busy:        myui.NewSignal(false),
		enriching:   myui.NewSignal(false),
		historyErr:  myui.NewSignal(""),
		selectedRev: myui.NewSignal(""),
		graphFocus:  newHistoryGraphFocus(),
		revDetail:   myui.NewSignal[*protocol.RepositoryResult](nil),
		revLoading:  myui.NewSignal(false),
		revErr:      myui.NewSignal(""),
		expanded:    map[string]*myui.Signal[bool]{},
		full:        myui.NewSignal(false),
	}
}

func changeStatusColor(status string) s.Color {
	switch status {
	case "A":
		return s.Palette.Success
	case "D":
		return s.Palette.Danger
	case "M", "R", "U":
		return s.Palette.Warning
	default:
		return colTextSecondary
	}
}

func formatRelativeCommitTime(ts int64, fallback string, lang Lang) string {
	return relativeTimeLabel(ts, fallback, time.Now(), lang, false)
}

func relativeTimeLabel(ts int64, fallbackDate string, now time.Time, lang Lang, compact bool) string {
	if ts <= 0 {
		return fallbackDate
	}
	t := time.Unix(ts, 0)
	d := now.Sub(t)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		if lang == LangZH {
			return "刚刚"
		}
		return "now"
	case d < time.Hour:
		m := int(d / time.Minute)
		if lang == LangZH {
			if compact {
				return fmt.Sprintf("%d分", m)
			}
			return fmt.Sprintf("%d分钟前", m)
		}
		return fmt.Sprintf("%dm", m)
	case d < 24*time.Hour:
		h := int(d / time.Hour)
		if lang == LangZH {
			if compact {
				return fmt.Sprintf("%d时", h)
			}
			return fmt.Sprintf("%d小时前", h)
		}
		return fmt.Sprintf("%dh", h)
	case d < 7*24*time.Hour:
		days := int(d / (24 * time.Hour))
		if lang == LangZH {
			if compact {
				return fmt.Sprintf("%d天", days)
			}
			return fmt.Sprintf("%d天前", days)
		}
		return fmt.Sprintf("%dd", days)
	default:
		if lang == LangZH {
			if compact {
				if t.Year() != now.Year() {
					return t.Format("2006/01/02")
				}
				return t.Format("01/02")
			}
			if t.Year() == now.Year() {
				return t.Format("1月2日")
			}
			return t.Format("2006年1月2日")
		}
		if t.Year() == now.Year() {
			return t.Format("Jan 2")
		}
		if compact {
			return t.Format("01/06")
		}
		return t.Format("Jan 2, 2006")
	}
}

// gitCheckboxGlyph renders the visual 15x15 square checkbox box without button chrome
// for use inside a full-row focusable button (avoiding nested RoleButton elements).
func gitCheckboxGlyph(checked, mixed bool) {
	myui.Row().Style(
		s.Width(15), s.Height(15), s.Radius(4), s.NoShrink(true),
		s.Align(s.Center), s.Justify(s.Center),
		s.When(checked || mixed, s.Background(colPrimaryBg), s.BorderWidth(1), s.BorderColor(colPrimaryBg)),
		s.When(!checked && !mixed, s.Background(s.Transparent), s.BorderWidth(1), s.BorderColor(colControlBorder)),
	).Children(func() {
		if checked {
			glyph(icCheck, 10, colPrimaryInk)
		} else if mixed {
			glyph(icMinus, 10, colPrimaryInk)
		}
	})
}

// gitCheckbox renders a compact 15x15 square checkbox centered inside a 24x24 DIP hit target.
func gitCheckbox(checked, mixed bool, label string, onClick func()) {
	hitTarget(label, onClick, func() {
		gitCheckboxGlyph(checked, mixed)
	}).Style(s.Width(minTargetSize), s.Height(minTargetSize))
}

func stagedFiles(st *protocol.RepositoryResult) int {
	if st == nil || st.Conflicts > 0 {
		return 0
	}
	n := 0
	for _, c := range st.Changes {
		if c.Staged {
			n++
		}
	}
	return n
}

func (p *workspacePanel) gitScopePicker(g *panelGitState, choose func(string, string)) {
	type option struct {
		key          string
		icon         *myui.SVG
		label, about string
	}
	options := []option{
		{"working", icPencil, p.tr("工作区", "Working tree"), p.tr("自上次提交以来，无论是否已暂存", "Since the last commit, staged or not")},
		{"branch", icGitBranch, p.tr("分支", "Branch"), p.tr("这个分支离开基准分支以来的全部更改", "Changes since diverging from the base")},
		{"turn", icChat, p.tr("上一轮", "Last turn"), p.tr("这个对话上一轮所做的更改", "Changes made in this chat’s last turn")},
	}
	anchor := myui.Row().Style(s.Height(26), s.Padding(0, 8), s.Gap(6), s.Align(s.Center), s.Radius(rheaRadiusControl), s.Dynamic(func() s.Attr { return selectableRow(g.scopeMenu.Get()) }), s.NoShrink(true), s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)), s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Label(p.tr("更改范围", "Change scope")).Disabled(g.busy.Get).OnClick(func() { g.scopeMenu.Set(!g.scopeMenu.Peek()) })
	anchor.Children(func() {
		myui.Dynamic(func() {
			current := g.scope.Get()
			for _, o := range options {
				if current == o.key {
					glyph(o.icon, 12, colBarInk)
					myui.Text(o.label).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
				}
			}
		})
	})
	adaptivePicker(anchor, g.scopeMenu, p.tr("更改范围", "Change scope"), sheetActions, func(panel myui.Element) {
		locationPanel(panel, 280)
		panel.Children(func() {
			for _, o := range options {
				myui.Column().Style(s.Height(52), s.Width(s.Fill), s.Padding(8, 10), s.Gap(2), s.Radius(rheaRadiusControl), s.Justify(s.Center), s.Dynamic(func() s.Attr { return selectableRow(g.scope.Get() == o.key) }), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Label(o.label).OnClick(func() { g.scopeMenu.Set(false); choose(o.key, "") }).Children(func() {
					myui.Row().Style(s.Align(s.Center), s.Gap(10)).Children(func() { glyph(o.icon, 14, colBarInk); myui.Text(o.label).Style(s.FontSize(13), s.FontWeight(s.Medium)) })
					myui.Text(o.about).Style(s.Margin(0, 0, 0, 24), s.FontSize(12), s.TextColor(colTextSecondary))
				})
			}
		})
	}, myui.Placement{Side: myui.SideBottom, Align: s.Start, Offset: 4})
}

// History reuses the top bar chrome from Changes, switching only the browsed history ref.
func (p *workspacePanel) gitWorkspaceView(history *panelHistoryState, onHistoryReload func()) {
	g := p.state.git
	if history != nil {
		g = newPanelGitState(p.shellApp().appPrefs.Peek().DiffWrapLines)
	}
	viewCtx, cancelView := context.WithCancel(context.Background())

	var loadStatus func()
	loadStatus = func() {
		g.statusSeq++
		seq := g.statusSeq
		g.refreshing.Set(true)
		scope := g.scope.Peek()
		req := protocol.RepositoryRequest{
			WorkspaceID: p.workspace,
			Checkout:    p.dir,
			Action:      "status",
			Scope:       scope,
			Branch:      g.base,
			SessionID:   p.parent,
		}
		go func() {
			ctx, cancel := context.WithTimeout(viewCtx, 25*time.Second)
			defer cancel()
			r, err := p.client.(repositoryClient).Repository(ctx, p.host, req)
			p.postUI(func() {
				if seq != g.statusSeq {
					return
				}
				g.refreshing.Set(false)
				if err != nil {
					if viewCtx.Err() != nil {
						return
					}
					g.status.Set(nil)
					if p.mounted {
						p.setClientErr(err)
					}
					return
				}
				if !reflect.DeepEqual(g.status.Peek(), &r) {
					g.status.Set(&r)
				}
				if g.stashLoaded && len(g.stashes.Peek()) != r.StashCount {
					g.stashLoaded = false
				}
				if g.commitDialogOpen.Peek() {
					g.syncDialogSelection(&r)
				}
				p.App.applyRepoStatusToSessionState(p.state, client.SessionKey{HostID: p.host, SessionID: p.parent}, &r, scope == "working")
				if history == nil && p.hasRepositoryJourneyFeature() && !r.Detached && r.Branch != "" && r.Branch != r.DefaultBranch && r.GitHubOrigin != "" && r.BranchPR == nil && r.PRProbeState == "" && !p.state.prLoading.Peek() {
					p.refreshJourneyPRStatus(viewCtx, r.Branch, false)
				}

				cur := g.selected.Peek()
				if !slices.ContainsFunc(r.Changes, func(c protocol.Change) bool { return c.Path == cur }) {
					if len(r.Changes) == 0 {
						g.selected.Set("")
					} else {
						g.selected.Set(r.Changes[0].Path)
					}
				}
				if g.needsRefresh && p.mounted && !g.busy.Peek() {
					g.needsRefresh = false
					loadStatus()
				}
			})
		}()
	}

	loadBranches := func() {
		g.branchesSeq++
		seq := g.branchesSeq
		go func() {
			ctx, cancel := context.WithTimeout(viewCtx, 10*time.Second)
			defer cancel()
			r, err := p.client.(repositoryClient).Repository(ctx, p.host, protocol.RepositoryRequest{
				WorkspaceID: p.workspace,
				Checkout:    p.dir,
				Action:      "branches",
			})
			p.postUI(func() {
				if seq != g.branchesSeq || viewCtx.Err() != nil {
					return
				}
				if err != nil {
					if p.mounted {
						p.setClientErr(err)
					}
					return
				}
				g.branchTags.Set(r.BranchTags)
				g.branches.Set(r.Branches)
				g.remoteBranches.Set(r.RemoteBranches)
			})
		}()
	}

	var runActionWith func(req protocol.RepositoryRequest, after func() bool)
	runActionWith = func(req protocol.RepositoryRequest, after func() bool) {
		if g.busy.Peek() {
			return
		}
		origReq := req
		req.WorkspaceID = p.workspace
		req.Checkout = p.dir
		// Invalidate any in-flight read-only status refresh so a stale snapshot cannot
		// overwrite state after this mutation begins.
		g.statusSeq++
		g.refreshing.Set(false)
		g.opFailure.Set(nil)
		g.opFailureDetails.Set(false)
		g.pushing.Set(req.Action == "push")
		g.busy.Set(true)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			res, err := p.client.(repositoryClient).Repository(ctx, p.host, req)
			p.postUI(func() {
				g.busy.Set(false)
				g.pushing.Set(false)
				if err != nil {
					if history == nil {
						g.opFailure.Set(&gitOpFailure{
							action: origReq.Action,
							err:    err,
							retry:  func() { runActionWith(origReq, after) },
						})
					} else if p.mounted {
						p.setClientErr(err)
					}
					if p.mounted {
						loadStatus()
					}
					return
				}
				if origReq.Action == "fetch" {
					if res.LastFetchedAt > 0 {
						p.state.lastFetchedAt.Set(res.LastFetchedAt)
					} else {
						p.state.lastFetchedAt.Set(time.Now().Unix())
					}
				}
				if origReq.Action == "switch" {
					p.state.branchPR.Set(nil)
					p.state.prProbeState.Set("")
				}
				if history != nil && onHistoryReload != nil && viewCtx.Err() == nil {
					onHistoryReload()
				}
				if after != nil && after() {
					return
				}
				if p.mounted {
					loadStatus()
					if history == nil && (origReq.Action == "fetch" || origReq.Action == "push" || origReq.Action == "pull" || origReq.Action == "switch") {
						br := res.Branch
						if br == "" {
							br = p.state.branch.Peek()
						}
						if origReq.Action == "switch" && origReq.Branch != "" {
							br = origReq.Branch
						}
						p.refreshJourneyPRStatus(viewCtx, br, true)
					}
				}
			})
		}()
	}
	runAction := func(req protocol.RepositoryRequest, after func()) {
		runActionWith(req, func() bool {
			if after != nil {
				after()
			}
			return false
		})
	}

	push := func() {
		runAction(protocol.RepositoryRequest{Action: "push"}, func() {
			if p.mounted {
				p.notifyToast(p.tr("已推送到远程", "Pushed to remote"), "info")
			}
		})
	}
	doCommit := func(andPush, amend bool) {
		msg := strings.TrimSpace(g.commitMsg.Peek())
		if msg == "" {
			p.notifyToast(p.tr("请输入提交信息", "Enter a commit message"), "info")
			return
		}
		if g.scope.Peek() != "working" || stagedFiles(g.status.Peek()) == 0 {
			return
		}
		req := protocol.RepositoryRequest{
			Action:  "commit",
			Message: msg,
			Amend:   amend,
		}
		runActionWith(req, func() bool {
			if strings.TrimSpace(g.commitMsg.Peek()) == msg {
				g.commitMsg.Set("")
			}
			if p.mounted {
				p.notifyToast(p.tr("已提交更改", "Changes committed"), "info")
			}
			if andPush {
				push()
				return true
			}
			return false
		})
	}

	// Auto-refresh when the parent session's active turn finishes.
	running := p.activeSess.Peek().State == client.SessionRunning
	unsub := p.subscribePanelEvents(func(ev client.Event) {
		if ev.Kind != client.EventSessionUpdated || ev.HostID != p.host || ev.SessionID != p.parent || ev.Session == nil {
			return
		}
		was := running
		running = ev.Session.State == client.SessionRunning
		if was && !running {
			if g.busy.Peek() || g.refreshing.Peek() {
				g.needsRefresh = true
			} else {
				loadStatus()
			}
		}
	})
	// Defer the initial load outside the component render body to avoid owned writes.
	cancelInit := p.ctx.After(0, func() {
		if p.mounted && !g.busy.Peek() && !g.refreshing.Peek() {
			loadStatus()
		}
	})
	active, hidden := p.ctx.WindowActive(), p.ctx.WindowHidden()
	// Watch invokes apply on mount with prev=false; skip that initial run so
	// cancelInit owns the first load and only real visibility transitions refresh.
	watchReady := false
	myui.Watch(func() bool { return active.Get() && !hidden.Get() }, func(on, prev bool) {
		if !watchReady {
			watchReady = true
			return
		}
		if on && !prev && !g.busy.Peek() && !g.refreshing.Peek() && !g.discardOpen.Peek() {
			loadStatus()
		}
	})
	saveRefreshReady := false
	myui.Watch(g.refreshTrigger.Get, func(seq, prev uint64) {
		if !saveRefreshReady {
			saveRefreshReady = true
			return
		}
		if seq == prev {
			return
		}
		if g.busy.Peek() || g.refreshing.Peek() {
			g.needsRefresh = true
		} else {
			loadStatus()
		}
	})
	var cancelTick func()
	var refresh func()
	refresh = func() {
		if !myui.Untrack(hidden.Get) && !g.busy.Peek() && !g.refreshing.Peek() && !g.discardOpen.Peek() && !g.commitMenuOpen.Peek() && !g.commitDialogOpen.Peek() {
			loadStatus()
		}
		cancelTick = p.ctx.After(time.Minute, refresh)
	}
	cancelTick = p.ctx.After(time.Minute, refresh)
	myui.OnCleanup(func() {
		cancelView()
		cancelInit()
		cancelTick()
		unsub()
		g.statusSeq++
		g.refreshing.Set(false)
		g.branchMenuOpen.Set(false)
		g.baseMenu.Set(false)
		g.scopeMenu.Set(false)
		g.moreMenuOpen.Set(false)
		g.commitMenuOpen.Set(false)
		g.dialogBaseMenuOpen.Set(false)
		g.stashMenuOpen.Set(false)
		g.stashDropOpen.Set(false)
		p.cancelCommitDraft(g)
	})

	if history == nil {
		p.renderCommitPRDialog(g, viewCtx, loadStatus, loadBranches)
	}

	// Discard confirmation dialog (native modal, never deletes without confirmation).
	if history == nil {
		myui.Dialog(g.discardOpen, func(panel myui.Element) {
			target := g.discardTarget.Peek()
			paths := []string{target}
			if target == "" {
				paths = nil
				if st := g.status.Peek(); st != nil {
					for _, c := range st.Changes {
						if c.Status != "U" {
							paths = append(paths, c.Path)
						}
					}
				}
			}
			panel.Style(dialogSurface(360)).Children(func() {
				title := fmt.Sprintf(p.tr("放弃对 %d 个文件的更改？", "Discard changes to %d files?"), len(paths))
				if len(paths) == 1 {
					title = fmt.Sprintf(p.tr("放弃对 %s 的更改？", "Discard changes to %s?"), path.Base(paths[0]))
				}
				body := p.tr("它们会恢复到上一次提交的样子，新文件会被删除。此操作无法撤销。", "Files will be restored to the last commit and new files deleted. This cannot be undone.")
				myui.Text(title).Style(s.FontSize(15), s.FontWeight(s.Semibold))
				myui.Text(body).Style(s.FontSize(13), s.TextColor(colTextSecondary))
				myui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8), s.Padding(4, 0, 0, 0)).Children(func() {
					sizedActionBtn(p.tr("取消", "Cancel"), 30, false, func() { g.discardOpen.Set(false) })
					destructiveButton(p.tr("放弃", "Discard"), func() {
						g.discardOpen.Set(false)
						runAction(protocol.RepositoryRequest{Action: "discard", Paths: paths}, nil)
					})
				})
			})
		})
	}

	naming := myui.NewSignal(false)
	createBranch := func() {
		name := strings.TrimSpace(g.newBranchName.Peek())
		if name == "" || g.busy.Peek() {
			return
		}
		runAction(protocol.RepositoryRequest{Action: "switch", Branch: name, CreateBranch: true}, func() {
			naming.Set(false)
			g.newBranchName.Set("")
		})
	}
	if history == nil {
		pickerDialog(naming, p.tr("新建分支", "New branch"), func(panel myui.Element) {
			if myui.Untrack(compactPicker()) {
				panel.Style(s.Padding(8), s.Gap(14))
			} else {
				panel.Style(dialogSurface(360))
			}
			panel.Children(func() {
				from := "HEAD"
				if st := g.status.Peek(); st != nil && !st.Detached && st.Branch != "" {
					from = st.Branch
				}
				myui.Text(p.tr("新建分支", "New branch")).Style(s.FontSize(15), s.FontWeight(s.Semibold))
				myui.Text(fmt.Sprintf(p.tr("从 %s 新建，并带上你的更改。", "Create from %s and carry your changes over."), from)).Style(s.FontSize(13), s.TextColor(colTextSecondary))
				myui.TextInput(g.newBranchName).Placeholder("feature/name").OnSubmit(createBranch).AutoFocus().Style(s.Width(s.Fill), formField()).Label(p.tr("分支名称", "Branch name"))
				myui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8)).Children(func() {
					sizedActionBtn(p.tr("取消", "Cancel"), pickerDimension(30, 44), false, func() { naming.Set(false) })
					canCreate := func() bool { return !g.busy.Get() && strings.TrimSpace(g.newBranchName.Get()) != "" }
					sizedActionBtn(p.tr("创建并切换", "Create and switch"), pickerDimension(30, 44), true, createBranch).Disabled(func() bool { return !canCreate() })
				})
			})
		})
	}
	branchList := func(panel myui.Element, compare bool, choose func(string, string)) {
		width, filter := float32(300), g.branchFilter
		if compare {
			width, filter = 280, g.baseFilter
		}
		locationPanel(panel, width)
		panel.Style(s.Padding(0), s.Gap(0)).Children(func() {
			search := embeddedSearch(filter, func() string { return branchSearchLabel[p.panelTarget.lang] }, p.panelTarget.lang, false)
			if !myui.Untrack(compactPicker()) {
				search.AutoFocus()
			}
			myui.ScrollView().Scrollbars(false).Style(s.MaxHeight(220), s.Width(s.Fill)).Children(func() {
				myui.Dynamic(func() {
					query := strings.TrimSpace(filter.Get())
					q := strings.ToLower(query)
					cur, curBase := "", g.base
					if st := g.status.Get(); st != nil {
						if !st.Detached {
							cur = st.Branch
						}
						if curBase == "" {
							curBase = st.BaseBranch
						}
					}
					activeRef := cur
					if history != nil {
						if viewed := history.branch.Get(); viewed != "" {
							activeRef = viewed
						}
					}
					local, remote, tags := g.branches.Get(), g.remoteBranches.Get(), g.branchTags.Get()
					myui.Column().Style(s.Width(s.Fill), s.Padding(4), s.Gap(2)).Children(func() {
						count := 0
						show := func(name, ref, tag string, icon *myui.SVG) {
							if !strings.Contains(strings.ToLower(name), q) {
								return
							}
							count++
							selected := (!compare && activeRef != "" && ref == activeRef) || (compare && curBase != "" && (ref == curBase || name == curBase || strings.TrimPrefix(ref, "refs/remotes/") == curBase))
							myui.Row().Style(
								s.Width(s.Fill), s.Height(pickerDimension(pickerRowHeight, 48)), s.Align(s.Center), s.Gap(8), s.Padding(0, 10), s.Radius(rheaRadiusControl),
								selectableRow(selected), s.Pressed(s.Background(colBarPressed)),
								s.Cursor(s.CursorPointer),
							).Focusable().Role(myui.RoleButton).Label(name).OnClick(func() { choose(name, ref) }).Children(func() {
								glyph(icon, 14, colTextSecondary)
								myui.Text(name).Style(s.FontSize(13), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
								if selected {
									glyph(icCheck, 14, colBarInk)
								}
								if tag != "" {
									myui.Text(tag).Style(s.FontSize(11), s.TextColor(colTextSecondary), s.MaxLines(1), s.MaxWidth(85), s.NoShrink(true))
								}
							})
						}
						for _, br := range local {
							tag := tags[br]
							if br == cur {
								if compare {
									continue
								}
								tag = p.tr("当前", "Current")
							}
							show(br, br, tag, icGitBranch)
						}
						for _, br := range remote {
							origin, name, ok := strings.Cut(br, "/")
							if !ok {
								continue
							}
							if compare {
								name = br
								origin = ""
							} else if slices.Contains(local, name) {
								continue
							}
							show(name, "refs/remotes/"+br, origin, icCloud)
						}
						if count == 0 && query != "" {
							myui.Column().Style(s.Width(s.Fill), s.Height(branchEmptyHeight), s.Align(s.Center), s.Justify(s.Center)).Children(func() { branchEmptyMessage(branchNoMatches[p.panelTarget.lang], "") })
						}
					})
				})
			})
			if !compare && history == nil {
				myui.Column().Style(s.Width(s.Fill), s.Padding(4), s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline)).Children(func() {
					gitMenuRow(icPlus, p.tr("新建分支", "New branch"), false, func() {
						g.branchMenuOpen.Set(false)
						g.newBranchName.Set("")
						naming.Set(true)
					})
				})
			}
		})
	}
	renderBranch := func() {
		branchStyle := []s.Attr{
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5),
			s.Height(26), s.Padding(0, 8), s.Radius(rheaRadiusControl),
			s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
			s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)),
			s.Cursor(s.CursorPointer), s.MinWidth(38), s.Shrink(1),
		}
		if history == nil {
			branchStyle = append(branchStyle, s.MaxWidth(160))
		}
		branchAnchor := myui.Row().Style(branchStyle...).Disabled(g.busy.Get).Focusable().Role(myui.RoleButton).Label(p.tr("切换分支", "Switch branch"))
		onBranchActivate := suppressAutoFocusRing(branchAnchor, g.branchMenuOpen)
		branchAnchor.OnClick(func() {
			onBranchActivate()
			if g.busy.Peek() {
				return
			}
			next := !g.branchMenuOpen.Peek()
			g.branchMenuOpen.Set(next)
			if next {
				g.branchFilter.Set("")
				g.newBranchName.Set("")
				loadBranches()
			}
		})
		branchAnchor.Children(func() {
			glyph(icGitBranch, 13, colBarInk)
			myui.Text(func() string {
				if history != nil {
					if b := history.branch.Get(); b != "" {
						return strings.TrimPrefix(b, "refs/remotes/")
					}
					if r := history.branches.Get(); r != nil && r.Branch != "" {
						return r.Branch
					}
				}
				if st := g.status.Get(); st != nil && (st.Detached || st.Branch == "") {
					return p.tr("没有分支", "No branch")
				} else if st != nil {
					return st.Branch
				}
				if br := p.state.branch.Get(); br != "" {
					return br
				}
				return "…"
			}).Style(s.FontSize(12), s.FontWeight(s.Medium), s.MaxLines(1), s.MinWidth(0))
			if history != nil {
				glyph(icChevDown, 11, colTextTertiary)
			}
		})

		popoverAlign := s.End
		if history != nil {
			popoverAlign = s.Start
		}
		adaptivePicker(branchAnchor, g.branchMenuOpen, p.tr("分支", "Branch"), sheetList, func(panel myui.Element) {
			branchList(panel, false, func(name, ref string) {
				g.branchMenuOpen.Set(false)
				if history != nil {
					next := ref
					if st := g.status.Peek(); st != nil && !st.Detached && ref == st.Branch {
						next = ""
					}
					if !history.allBranches.Peek() && history.branch.Peek() == next {
						return
					}
					history.allBranches.Set(false)
					history.branch.Set(next)
					history.scroll.ScrollTo(0, 0)
					if onHistoryReload != nil {
						onHistoryReload()
					}
					return
				}
				if st := g.status.Peek(); st != nil && !st.Detached && st.Branch == name {
					return
				}
				req := protocol.RepositoryRequest{Action: "switch", Branch: name}
				if ref != name {
					req.TrackRef = ref
				}
				runAction(req, nil)
			})
		}, myui.Placement{Side: myui.SideBottom, Align: popoverAlign, Offset: 4})
	}
	changeScope := func(scope, base string) {
		if g.busy.Peek() || (g.scope.Peek() == scope && g.base == base) {
			return
		}
		g.base = base
		g.scope.Set(scope)
		g.status.Set(nil)
		g.selected.Set("")
		loadStatus()
	}
	renderTopToolbar := func() {
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.Height(48), s.Padding(0, 10, 6, 10), s.Gap(6), s.NoShrink(true),
		).Children(func() {

			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.Grow(1), s.MinWidth(0)).Children(func() {
				if history != nil {
					renderBranch()
					return
				}
				p.gitScopePicker(g, changeScope)
				myui.Show(func() bool { return g.scope.Get() == "branch" }, func() {
					myui.Text(p.tr("对比", "Against")).Style(s.FontSize(11), s.TextColor(colTextSecondary), s.NoShrink(true))
					base := myui.Row().Style(
						s.MinWidth(0), s.Height(26), s.Align(s.Center), s.Gap(4), s.Padding(0, 8), s.Radius(rheaRadiusControl),
						s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)), s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)), s.Cursor(s.CursorPointer),
					).Focusable().Role(myui.RoleButton).Label(p.tr("比较对象", "Compare against")).Disabled(g.busy.Get)
					onBaseActivate := suppressAutoFocusRing(base, g.baseMenu)
					base.OnClick(func() {
						onBaseActivate()
						next := !g.baseMenu.Peek()
						g.baseMenu.Set(next)
						if next {
							g.baseFilter.Set("")
							loadBranches()
						}
					})
					base.Children(func() {
						myui.Text(func() string {
							if st := g.status.Get(); st != nil && st.BaseBranch != "" {
								return st.BaseBranch
							}
							return p.tr("选择一个分支", "Choose branch")
						}).Style(s.FontSize(12), s.MaxLines(1), s.MinWidth(0))
						glyph(icChevDown, 11, colTextTertiary)
					})
					adaptivePicker(base, g.baseMenu, p.tr("比较对象", "Compare against"), sheetList, func(panel myui.Element) {
						branchList(panel, true, func(_, ref string) { g.baseMenu.Set(false); changeScope("branch", ref) })
					}, myui.Placement{Side: myui.SideBottom, Align: s.Start, Offset: 4})
				})
			})
			if history == nil {
				renderBranch()
				p.renderStashControl(g, viewCtx, loadStatus)
			}
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2), s.NoShrink(true)).Children(func() {
				moreAnchor := iconBtn(icMoreHoriz, p.tr("更多操作", "More actions"), func() {
					g.moreMenuOpen.Update(func(v bool) bool { return !v })
				})
				adaptivePicker(moreAnchor, g.moreMenuOpen, p.tr("更多操作", "More actions"), sheetActions, func(panel myui.Element) {
					panel.Style(
						menuSurface(), s.Width(232), s.Gap(1)).Children(func() {
						gitMenuRow(icRefresh, p.tr("获取", "Fetch"), false, func() {
							g.moreMenuOpen.Set(false)
							runAction(protocol.RepositoryRequest{Action: "fetch"}, func() { p.notifyToast(p.tr("已同步远程状态", "Fetched from remote"), "info") })
						}).Disabled(g.busy.Get)
						gitMenuRow(icArrowDown, p.tr("拉取", "Pull"), false, func() {
							g.moreMenuOpen.Set(false)
							runAction(protocol.RepositoryRequest{Action: "pull"}, func() { p.notifyToast(p.tr("已拉取最新提交", "Pulled latest changes"), "info") })
						}).Disabled(func() bool { st := g.status.Get(); return g.busy.Get() || st == nil || st.Upstream == "" })
						if history != nil {
							gitMenuRow(icUpload, p.tr("推送", "Push"), false, func() { g.moreMenuOpen.Set(false); push() }).Disabled(func() bool {
								st := g.status.Get()
								return g.busy.Get() || st == nil || st.Detached || st.Ahead == 0 && !st.CanPublish
							})
							return
						}
						gitMenuRow(icPull, p.tr("提交并创建 PR…", "Commit & create PR…"), false, func() {
							g.moreMenuOpen.Set(false)
							g.requestCommitDialog(commitModePR, nil)
						}).Disabled(func() bool {
							st := g.status.Get()
							return g.busy.Get() || st == nil || st.Conflicts > 0
						})
						gitMenuRow(icDiscard, p.tr("放弃所有更改", "Discard all changes"), true, func() {
							g.moreMenuOpen.Set(false)
							g.discardTarget.Set("")
							g.discardOpen.Set(true)
						}).Disabled(func() bool {
							st := g.status.Get()
							if g.busy.Get() || g.scope.Get() != "working" || st == nil || st.Conflicts > 0 {
								return true
							}
							for _, c := range st.Changes {
								if c.Status != "U" {
									return false
								}
							}
							return true
						})
					})
				}, myui.Placement{Side: myui.SideBottom, Align: s.End, Offset: 4})
			})
		})
	}

	if history != nil {
		renderTopToolbar()
		return
	}
	renderFileListPane := func(wide bool) {
		myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Enter(s.Opacity(0)), myui.Animate(&myui.Transition{Animation: myui.Animation{Duration: 120 * time.Millisecond, Ease: myui.EaseOut}}), groupCard()).Children(func() {
			filtered := myui.NewMemoFunc(func() []protocol.Change {
				st := g.status.Get()
				if st == nil {
					return nil
				}
				working := g.scope.Get() == "working"
				q := strings.ToLower(strings.TrimSpace(g.filter.Get()))
				var rows []protocol.Change
				for _, c := range st.Changes {
					// Conflicted files are grouped in the dedicated conflict card above in working scope,
					// so omit duplicate "U" rows from the regular change tree below.
					if working && st.Conflicts > 0 && c.Status == "U" {
						continue
					}
					if strings.Contains(strings.ToLower(c.Path), q) {
						rows = append(rows, c)
					}
				}
				return rows
			}, slices.Equal[[]protocol.Change])
			myui.Dynamic(func() {
				matched := len(filtered.Get())
				filtering := strings.TrimSpace(g.filter.Get()) != ""
				st := g.status.Get()
				if st == nil {
					return
				}
				rows := st.Changes
				working := g.scope.Get() == "working"

				dirs := map[string]bool{}
				var paths []string
				add, del, staged, partial, conflicts := 0, 0, 0, false, 0
				for _, c := range rows {
					dirs[path.Dir(c.Path)] = true
					add += c.Added
					del += c.Deleted
					if c.Status == "U" {
						conflicts++
						continue
					}
					paths = append(paths, c.Path)
					if c.Staged {
						staged++
					}
					partial = partial || c.Partial
				}
				myui.Row().Style(s.Width(s.Fill), s.Height(41), s.NoShrink(true), s.Align(s.Center), s.Padding(0, 6, 0, 12), s.Gap(7), s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline)).Children(func() {
					if working && conflicts == 0 && len(paths) > 0 {
						all := staged == len(paths) && !partial
						action, label := "stage", p.tr("全部暂存", "Stage all")
						if all {
							action, label = "unstage", p.tr("全部取消暂存", "Unstage all")
						}
						gitCheckbox(all, !all && staged > 0, label, func() { runAction(protocol.RepositoryRequest{Action: action, Paths: paths}, nil) })
					}
					summary := p.tr(fmt.Sprintf("%d 个文件", len(rows)), gitPlural(len(rows), "file", "files"))
					if len(dirs) > 1 {
						summary = p.tr(
							fmt.Sprintf("%d 个文件夹中的 %d 个文件", len(dirs), len(rows)),
							fmt.Sprintf("%s in %s", gitPlural(len(rows), "file", "files"), gitPlural(len(dirs), "folder", "folders")),
						)
					}
					if filtering {
						summary = p.tr(
							fmt.Sprintf("%d 个文件中有 %d 个匹配", len(rows), matched),
							fmt.Sprintf("%d of %s match", matched, gitPlural(len(rows), "file", "files")),
						)
					}
					// The conflict count belongs to one place in this row: the warning pill carries
					// it beside the change tree, so the summary counts what that tree holds.
					if conflicts > 0 && len(paths) > 0 {
						summary = p.tr(
							fmt.Sprintf("共 %d 个更改", len(rows)),
							gitPlural(len(rows), "change", "changes"),
						)
					} else if conflicts > 0 {
						summary = p.tr(fmt.Sprintf("%d 个文件有冲突", conflicts), gitPlural(conflicts, "conflict", "conflicts"))
					}
					myui.Text(summary).Style(s.Grow(1), s.MinWidth(0), s.MaxLines(1), s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
					if conflicts > 0 && len(paths) > 0 {
						rheaPillBadge(
							p.tr(fmt.Sprintf("%d 冲突", conflicts), gitPlural(conflicts, "conflict", "conflicts")),
							nil, s.Palette.Warning, colWarnWash, s.Palette.Warning.Alpha(0.28),
						)
					} else {
						gitStats(add, del)
					}
					p.patchControls(g)
				})
				if working && conflicts > 0 {
					p.renderConflictBanner(g, st, wide, loadStatus)
				}
			})
			hasRegular := func() bool {
				st := g.status.Get()
				if st == nil {
					return false
				}
				if g.scope.Get() != "working" || st.Conflicts == 0 {
					return true
				}
				for _, c := range st.Changes {
					if c.Status != "U" {
						return true
					}
				}
				return false
			}
			myui.Show(hasRegular, func() {
				p.patchSearch(g.filter, p.tr("筛选文件", "Filter files"))
				myui.ScrollView().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Children(func() {
					myui.DynamicOn(func() bool { return len(filtered.Get()) > 0 }, func(hasRows bool) {
						if !hasRows {
							panelEmptyCenter(icSearch, p.tr("没有匹配的文件", "No matching files"))
							return
						}
						myui.Column().Style(s.Width(s.Fill), s.Padding(2, 6, 10, 6)).Children(func() {
							p.renderChangeGroup(g, filtered, wide, func(c protocol.Change) {
								g.selected.Set(c.Path)
							}, func(c protocol.Change) {
								action := "stage"
								if c.Staged && !c.Partial {
									action = "unstage"
								}
								runAction(protocol.RepositoryRequest{Action: action, Path: c.Path}, nil)
							}, func(c protocol.Change) { g.discardTarget.Set(c.Path); g.discardOpen.Set(true) })
						})
					})
				})
			})
		})
	}
	renderDock := func() {
		myui.Column().Style(
			s.Position(s.Absolute), s.Bottom(0), s.Left(0), s.Right(0),
			s.Gap(8),
			s.Background(colCanvasSubtle),
			s.Dynamic(func() s.Attr {
				if g.opFailure.Get() != nil {
					return s.Of(s.Padding(6, 9, 10, 9), s.BorderWidth(0))
				}
				return s.Of(s.Padding(10, 12, 12, 12), s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline))
			}),
		).Children(func() {
			myui.Dynamic(func() {
				if g.pushing.Get() {
					st := g.status.Get()
					if st == nil {
						return
					}
					where := st.Upstream
					if where == "" {
						where = st.Branch
					}
					myui.Row().Style(s.Width(s.Fill), s.Height(40), s.Align(s.Center), s.Gap(8)).Children(func() {
						glyph(icUpload, 14, colTextSecondary)
						n := max(1, st.Ahead)
						myui.Text(p.tr(
							fmt.Sprintf("正在将 %d 个提交推送到 %s", n, where),
							fmt.Sprintf("Pushing %s to %s", gitPlural(n, "commit", "commits"), where),
						)).Style(s.FontSize(12), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
					})
					return
				}
				if fail := g.opFailure.Get(); fail != nil && fail.err != nil {
					fe := classifyGitError(fail.err, p.panelTarget.lang)
					retryFn := fail.retry
					if retryFn == nil {
						retryFn = push
					}
					var stashAndContinue func()
					if (fail.action == "switch" || fail.action == "pull") && p.hasRepositoryStashFeature() {
						stashAction := fail.action
						stashAndContinue = func() {
							runActionWith(protocol.RepositoryRequest{
								Action:           "stash.push",
								Message:          "Shoal: auto-stash before " + stashAction,
								IncludeUntracked: true,
							}, func() bool {
								if p.mounted {
									p.notifyToast(p.tr("已自动 Stash 本地更改，正在继续操作…", "Stashed local changes; continuing…"), "info")
								}
								retryFn()
								return true
							})
						}
					}
					renderGitErrorCard(fe, p.panelTarget.lang, g.busy.Get, g.opFailureDetails, gitErrorCardActions{
						onRetry: retryFn,
						onPullThenPush: func() {
							runActionWith(protocol.RepositoryRequest{Action: "pull"}, func() bool { push(); return true })
						},
						onAskAgent: func() {
							branch, upstream := "", ""
							if st := g.status.Peek(); st != nil {
								branch, upstream = st.Branch, st.Upstream
							}
							p.askAgentResolveDivergence(branch, upstream)
						},
						onStashAndContinue: stashAndContinue,
						onOpenCommitModal: func() {
							g.opFailure.Set(nil)
							g.requestCommitDialog(commitModeCommit, nil)
						},
						onClose: func() {
							g.opFailure.Set(nil)
							g.opFailureDetails.Set(false)
						},
					})
					return
				}
				myui.Show(func() bool { return g.scope.Get() == "working" }, func() {
					const commitLineH float32 = 18
					commitExpand := myui.AnimateTo(func() float32 {
						if g.commitMsg.Get() != "" {
							return 1
						}
						return 0
					}, myui.Animation{Duration: 180 * time.Millisecond, Ease: myui.CubicBezier(.165, .84, .44, 1)})
					var ta *myui.TextAreaElement
					myui.Column().Style(
						s.Width(s.Fill), s.Radius(rheaRadiusField), s.Padding(8, 11, 6, 11), s.Gap(6),
						s.Background(colSurfaceRaised),
						s.BorderWidth(1), s.BorderColor(colComposerEdge),
						s.Hover(s.BorderColor(colHairlineFirm)),
						s.FocusWithin(s.BorderColor(colFocusBorder)),
					).OnClick(func() {
						if ta != nil {
							ta.Focus()
						}
					}).Children(func() {
						// Smoothly expand to a fixed 3-line scrollable viewport once text is entered,
						// hiding scrollbars while preserving wheel/trackpad and caret scrolling.
						sv := myui.ScrollView().Scrollbars(false).Style(
							s.Width(s.Fill),
							s.Height(func() float32 {
								return commitLineH + commitLineH*2*commitExpand.Get()
							}),
						)
						sv.Children(func() {
							ta = myui.TextAreaBase(g.commitMsg).Lines(1, 999).Placeholder(p.tr("改了什么，为什么", "What changed and why")).OnChange(func() {
								if g.commitDrafting.Peek() {
									p.cancelCommitDraft(g)
								}
							})
							ta.Disabled(g.busy.Get).Label(p.tr("提交信息", "Commit message")).Style(
								s.Width(s.Fill),
								s.MinHeight(func() float32 {
									v := commitExpand.Get()
									if v <= 0 {
										return 0
									}
									return commitLineH + commitLineH*2*v
								}),
								s.Background(s.Transparent), s.BorderWidth(0), s.Padding(0),
								s.FontSize(13), s.LineHeight(commitLineH/13),
							)
							lines := ta.TrackLines()
							var prevStart, prevEnd int
							var revealLoop *myui.FrameLoop
							stopRevealLoop := func() {
								if revealLoop != nil {
									revealLoop.Stop()
									revealLoop = nil
								}
							}
							myui.OnCleanup(stopRevealLoop)
							revealCaret := func() {
								if ta == nil {
									return
								}
								txt := g.commitMsg.Peek()
								if txt == "" {
									prevStart, prevEnd = 0, 0
									sv.ScrollTo(0, 0)
									return
								}
								start, end := ta.TextSelection()
								// TextSelection returns ordered (min, max); infer the moving end so
								// reverse Shift+Up selections still scroll the caret into view.
								caret := end
								if start != prevStart && end == prevEnd {
									caret = start
								}
								prevStart, prevEnd = start, end
								para, col, idx := 0, 0, 0
								for _, r := range txt {
									if idx >= caret {
										break
									}
									if r == '\n' {
										para++
										col = 0
									} else {
										col++
									}
									idx++
								}
								l := lines.Peek()
								if count := l.Count(); count > 0 {
									if para >= count {
										para = count - 1
									}
									rows := l.Rows(para)
									rowIdx := 0
									for i, rowStart := range rows {
										if rowStart <= col {
											rowIdx = i
										} else {
											break
										}
									}
									rowH := commitLineH
									if paraH := l.Top(para+1) - l.Top(para); paraH > 0 && len(rows) > 0 {
										rowH = paraH / float32(len(rows))
									}
									y := l.Origin.Y + l.Top(para) + float32(rowIdx)*rowH
									ta.Reveal(myui.Rect{X: 0, Y: y, W: 1, H: rowH})
								}
							}
							scheduleReveal := func() {
								stopRevealLoop()
								revealLoop = myui.OnFrame(func(myui.Frame) bool {
									revealLoop = nil
									revealCaret()
									return false
								})
							}
							myui.Effect(func() {
								lines.Get()
								if g.commitMsg.Get() == "" {
									prevStart, prevEnd = 0, 0
									sv.ScrollTo(0, 0)
									return
								}
								revealCaret()
							})
							ta.OnKey(func(ev myui.KeyEvent) bool {
								if ev.Key == myui.KeyEnter && (ev.Mods == myui.Cmd || ev.Mods == myui.Ctrl) && !ta.Composing() {
									doCommit(false, false)
									return true
								}
								switch ev.Key {
								case myui.KeyUp, myui.KeyDown, myui.KeyLeft, myui.KeyRight, myui.KeyHome, myui.KeyEnd, myui.KeyPageUp, myui.KeyPageDown:
									scheduleReveal()
								default:
									if ev.Mods == myui.Ctrl && (ev.Key == myui.KeyA || ev.Key == myui.KeyE || ev.Key == myui.KeyP || ev.Key == myui.KeyN) {
										scheduleReveal()
									}
								}
								return false
							})
						})
						myui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.End), s.Gap(6), s.NoShrink(true)).Children(func() {
							p.renderCommitDraftButton(g, viewCtx, func() bool {
								st := g.status.Get()
								return g.busy.Get() || st == nil || st.Conflicts > 0 || len(st.Changes) == 0
							})
							myui.Show(func() bool { return g.commitMsg.Get() != "" }, func() {
								myui.Text(func() string {
									line, _, _ := strings.Cut(g.commitMsg.Get(), "\n")
									return fmt.Sprintf("%d/50", utf8.RuneCountInString(line))
								}).Style(s.FontSize(10.5), s.NoShrink(true), s.Padding(0, 0, 1, 0), s.Dynamic(func() s.Attr {
									line, _, _ := strings.Cut(g.commitMsg.Get(), "\n")
									n := utf8.RuneCountInString(line)
									if n > 72 {
										return s.TextColor(s.Palette.Danger)
									}
									if n > 50 {
										return s.TextColor(s.Palette.Warning)
									}
									return s.TextColor(colTextTertiary)
								}))
							})
						})
					})
				})

				// Keep push and commit actions adjacent to the author in working scope;
				// branch and turn scopes omit author identity and only show push actions when needed.
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Width(s.Fill),
					s.Dynamic(func() s.Attr {
						if g.scope.Get() == "working" {
							return s.Justify(s.SpaceBetween)
						}
						return s.Justify(s.End)
					}),
				).Children(func() {
					myui.Show(func() bool { return g.scope.Get() == "working" }, func() {
						authorName := func() string {
							if st := g.status.Get(); st != nil && strings.TrimSpace(st.Author) != "" {
								return strings.TrimSpace(st.Author)
							}
							return p.tr("你", "You")
						}
						authorInitial := func() string {
							r, _ := utf8.DecodeRuneInString(authorName())
							if r == utf8.RuneError || r == 0 {
								return p.tr("你", "Y")
							}
							return string(unicode.ToUpper(r))
						}
						myui.Row().Style(s.Align(s.Center), s.Gap(7), s.MinWidth(0), s.Grow(1)).Children(func() {
							myui.Row().Style(authorBadge(20)).Children(func() {
								myui.Text(authorInitial).Style(s.FontSize(10.5), s.FontWeight(s.Semibold), s.TextColor(colTextSecondary), s.NoWrap(true))
							})
							myui.Text(authorName).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.MinWidth(0), s.Grow(1), s.MaxLines(1))
						})
					})

					myui.Dynamic(func() {
						st := g.status.Get()
						if st == nil || (st.Ahead == 0 && !st.CanPublish) {
							return
						}
						lbl := p.tr("发布分支", "Publish branch")
						if st.Ahead > 0 {
							lbl = fmt.Sprintf("%s %d", p.tr("推送", "Push"), st.Ahead)
						}
						quietActionPill(lbl, false, push).Disabled(g.busy.Get)
					})

					myui.Dynamic(func() {
						st := g.status.Get()
						pr := p.state.branchPR.Get()
						if st == nil || st.Detached || st.Conflicts > 0 || !p.hasRepositoryPRFeature() {
							return
						}
						if pr != nil && (pr.State == "OPEN" || pr.State == "MERGED") {
							return
						}
						if st.Ahead == 0 && !st.CanPublish && (st.DefaultBranch == "" || st.Branch == "" || st.Branch == st.DefaultBranch) {
							return
						}
						quietActionPill(p.tr("创建 PR", "Create PR"), false, func() {
							g.requestCommitDialog(commitModePR, nil)
						}).Disabled(g.busy.Get)
					})

					myui.Show(func() bool { return g.scope.Get() == "working" }, func() {
						commitLabel := func() string {
							n := stagedFiles(g.status.Get())
							if n == 0 {
								return p.tr("提交", "Commit")
							}
							return fmt.Sprintf(p.tr("提交 %d 个文件", "Commit %d"), n)
						}
						canCommit := func() bool {
							return !g.busy.Get() && stagedFiles(g.status.Get()) > 0 && strings.TrimSpace(g.commitMsg.Get()) != ""
						}
						commitDisabled := func() bool { return !canCommit() }

						myui.Row().Style(
							s.Height(28), s.Radius(rheaRadiusControl), s.Align(s.Center), s.Overflow(s.Clip),
							s.BorderWidth(1), s.NoShrink(true),
							s.Dynamic(func() s.Attr {
								if commitDisabled() {
									return s.Of(
										s.Background(colPrimaryDisabledBg),
										s.BorderColor(colPrimaryDisabledBorder),
									)
								}
								return s.Of(
									s.Background(colPrimaryBg),
									s.BorderColor(colPrimaryBg),
								)
							}),
						).Children(func() {
							myui.Row().Style(
								s.Height(s.Fill), s.Padding(0, 11), s.Align(s.Center),
								s.TextColor(colPrimaryInk), s.FontWeight(s.Medium),
								s.Hover(s.Background(colPrimaryHover)), s.Pressed(s.Background(colPrimaryPressed)),
								s.Disabled(s.TextColor(colPrimaryDisabledInk), s.Cursor(s.CursorDefault)),
								s.Cursor(s.CursorPointer), s.NoShrink(true),
							).DimDisabled(false).Disabled(commitDisabled).Focusable().Role(myui.RoleButton).Label(commitLabel).OnClick(func() {
								doCommit(false, false)
							}).Children(func() {
								myui.Text(commitLabel).Style(s.FontSize(12), s.NoWrap(true))
							})

							myui.Box().Style(
								s.Width(1), s.Height(12), s.NoShrink(true),
								s.Dynamic(func() s.Attr {
									if commitDisabled() {
										return s.Background(colPrimaryDisabledBorder)
									}
									return s.Background(colPrimaryInk.Alpha(0.24))
								}),
							)

							menuTrigger := myui.Row().Style(
								s.Height(s.Fill), s.Width(24), s.Align(s.Center), s.Justify(s.Center),
								s.TextColor(colPrimaryInk),
								s.Hover(s.Background(colPrimaryHover)), s.Pressed(s.Background(colPrimaryPressed)),
								s.Disabled(s.TextColor(colPrimaryDisabledInk), s.Cursor(s.CursorDefault)),
								s.Cursor(s.CursorPointer), s.NoShrink(true),
							).DimDisabled(false).Disabled(commitDisabled).Focusable().Role(myui.RoleButton).Label(p.tr("提交选项", "Commit options")).OnClick(func() {
								g.commitMenuOpen.Update(func(v bool) bool { return !v })
							})
							menuTrigger.Children(func() {
								glyph(icChevDown, 12, colPrimaryInk).Style(s.Disabled(s.TextColor(colPrimaryDisabledInk)))
							})

							adaptivePicker(menuTrigger, g.commitMenuOpen, p.tr("提交", "Commit"), sheetActions, func(panel myui.Element) {
								panel.Style(
									menuSurface(), s.Width(216), s.Gap(1)).Children(func() {
									gitMenuRow(icUpload, p.tr("提交并推送", "Commit & Push"), false, func() {
										g.commitMenuOpen.Set(false)
										doCommit(true, false)
									})
									gitMenuRow(icPull, p.tr("提交、推送并创建 PR", "Commit, Push & PR"), false, func() {
										g.commitMenuOpen.Set(false)
										g.requestCommitDialog(commitModePR, nil)
									})
									gitMenuRow(icPencil, p.tr("修改上一次提交", "Amend last commit"), false, func() {
										g.commitMenuOpen.Set(false)
										doCommit(false, true)
									})
								})
							}, myui.Placement{Side: myui.SideTop, Align: s.End, Offset: 4})
						})
					})
				})
			})
		})
	}

	dockVisible := func() bool {
		st := g.status.Get()
		if st == nil {
			return false
		}
		if g.scope.Get() == "working" {
			return true
		}
		return g.pushing.Get() || g.opFailure.Get() != nil || st.Ahead > 0 || st.CanPublish
	}

	// Keep top toolbar and bottom dock mounted across layout-width and status changes
	// so popovers, filter focus, scroll position, and commit input focus are never reset.
	refreshJourney := func() {
		st := g.status.Peek()
		if st != nil && (st.Remote != "" || st.Upstream != "") {
			runAction(protocol.RepositoryRequest{Action: "fetch"}, func() {
				if p.mounted {
					p.notifyToast(p.tr("已同步远程状态", "Fetched from remote"), "info")
				}
			})
			return
		}
		loadStatus()
		if st != nil && st.Branch != "" {
			p.refreshJourneyPRStatus(viewCtx, st.Branch, true)
		}
	}
	openNewBranchDialog := func() {
		g.newBranchName.Set("")
		naming.Set(true)
	}
	myui.Column().Style(s.Width(s.Fill), s.MinHeight(0), s.Grow(1)).Children(func() {
		renderTopToolbar()
		p.renderGitJourneyBar(g, refreshJourney, runAction, push, openNewBranchDialog)
		// Dock overlays from the bottom while the body reserves only the fixed
		// resting dock height, so multi-line commit input expansion grows upward
		// without shifting or shrinking the file list, diff, or empty state above.
		myui.Box().Style(s.Width(s.Fill), s.MinHeight(0), s.Grow(1)).Children(func() {
			myui.Column().Style(
				s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0),
				s.Dynamic(func() s.Attr {
					bottom := float32(12)
					if dockVisible() {
						if g.opFailure.Get() != nil {
							bottom = 144
						} else if g.scope.Get() == "working" {
							bottom = 108
						} else {
							bottom = 64
						}
					}
					return s.Padding(0, 9, bottom, 9)
				}),
			).Children(func() {
				myui.DynamicOn(func() bool {
					st := g.status.Get()
					return st != nil && len(st.Changes) > 0
				}, func(hasChanges bool) {
					if !hasChanges {
						myui.Dynamic(func() {
							st := g.status.Get()
							pr := p.state.branchPR.Get()
							loading := st == nil && (g.refreshing.Get() || g.busy.Get())
							scope := g.scope.Get()
							myui.Column().Style(s.Width(s.Fill), s.MinHeight(0), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(7), s.Padding(20)).Children(func() {
								if st == nil {
									if loading {
										loadingMessage(p.tr("正在读取更改…", "Loading changes…"))
									} else {
										emptyMessage(icAlert, p.tr("无法读取仓库", "Cannot read repository"), "")
										quietActionPill(p.tr("重试", "Retry"), false, loadStatus).Disabled(func() bool {
											return g.busy.Get() || g.refreshing.Get()
										})
									}
									return
								}
								icon := icPanelHistory
								title := p.tr("没有要提交的内容", "Nothing to commit")
								body := fmt.Sprintf(p.tr("%s 上的一切都已提交。", "Everything on %s is committed."), st.Branch)
								if st.Ahead > 0 {
									body += p.tr(
										fmt.Sprintf("还有 %d 个提交尚未推送。", st.Ahead),
										fmt.Sprintf(" %s to push.", gitPlural(st.Ahead, "commit", "commits")),
									)
								}
								if scope == "branch" {
									icon = icGitBranch
									title = p.tr("这个分支没有更改", "No branch changes")
									body = fmt.Sprintf(p.tr("它没有 %s 之外的内容。", "No changes beyond %s."), st.BaseBranch)
									if st.BaseBranch == "" {
										title = p.tr("选择一个分支", "Choose a branch")
										body = ""
									}
								}
								if scope == "turn" {
									icon = icChat
									title = p.tr("这一轮没有更改", "No changes this turn")
									body = p.tr("对话的上一轮没有改动任何文件。", "The last turn did not change any files.")
									if st.TurnMissing {
										title = p.tr("还没有看到一轮", "No turn recorded yet")
										body = p.tr("这个对话开始下一轮后，这里会显示自那时以来的更改。", "Changes will appear here after the next turn starts.")
									}
								}
								if scope == "working" && pr != nil && (pr.State == "OPEN" || pr.State == "MERGED") && st.Ahead == 0 && st.Behind == 0 {
									defBranch := st.DefaultBranch
									if defBranch == "" && st.BaseBranch != "" {
										defBranch = normalizeBaseShortName(st.BaseBranch, st.Remote)
									}
									badgeCol, badgeBg := s.Palette.Success, colSuccessWash
									badgeIcon := icCheck
									heading := p.tr("工作区已全部提交并推送", "All changes committed and pushed")
									detail := p.tr(
										fmt.Sprintf("PR #%d（%s → %s）已就绪，可在 GitHub 合并或点击查看 PR 详情", pr.Number, st.Branch, defBranch),
										fmt.Sprintf("PR #%d (%s → %s) is ready. Merge on GitHub or view PR details.", pr.Number, st.Branch, defBranch),
									)
									if pr.State == "MERGED" {
										badgeCol, badgeBg = colAccentTint, colAccentTint.Alpha(0.14)
										badgeIcon = pullMergedIcon
										heading = p.tr(fmt.Sprintf("PR #%d 已合并", pr.Number), fmt.Sprintf("PR #%d merged", pr.Number))
										detail = p.tr(
											fmt.Sprintf("该分支的改动已合入 %s，可以切回 %s 继续开发。", defBranch, defBranch),
											fmt.Sprintf("Changes from this branch have been merged into %s.", defBranch),
										)
									} else if pr.ChecksFailed > 0 {
										badgeCol, badgeBg = s.Palette.Danger, colDangerWash
										badgeIcon = icAlert
										heading = p.tr(fmt.Sprintf("PR #%d 有 %d 项检查失败", pr.Number, pr.ChecksFailed), fmt.Sprintf("PR #%d has %d failing checks", pr.Number, pr.ChecksFailed))
										detail = p.tr("请点击上方按钮让 Agent 修复，或查看 PR 详情检查日志。", "Use the journey action above to ask the Agent, or inspect PR details.")
									}
									myui.Row().Style(
										s.Width(36), s.Height(36), s.Radius(rheaRadiusControl),
										s.Align(s.Center), s.Justify(s.Center),
										s.Background(badgeBg), s.BorderWidth(1), s.BorderColor(badgeCol.Alpha(0.28)),
									).Children(func() {
										glyph(badgeIcon, 18, badgeCol)
									})
									myui.Text(heading).Style(s.FontSize(13.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.TextAlign(s.Center))
									myui.Text(detail).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.TextAlign(s.Center), s.MaxWidth(360))
									myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center), s.Gap(8), s.Padding(6, 0, 0, 0), s.Wrap(true)).Children(func() {
										if pr.URL != "" {
											prURL := pr.URL
											quietActionPill(p.tr(fmt.Sprintf("查看 PR #%d", pr.Number), fmt.Sprintf("View PR #%d", pr.Number)), false, func() {
												p.state.openGitHub(prURL)
											})
										}
										if defBranch != "" && st.Branch != defBranch {
											target := defBranch
											quietActionPill(p.tr(fmt.Sprintf("切回 %s", target), fmt.Sprintf("Switch to %s", target)), false, func() {
												runAction(protocol.RepositoryRequest{Action: "switch", Branch: target}, func() {
													if p.mounted {
														p.notifyToast(fmt.Sprintf(p.tr("已切回 %s", "Switched to %s"), target), "info")
													}
												})
											}).Disabled(g.busy.Get)
										}
									})
									return
								}
								emptyMessage(icon, title, body)
							})
						})
						return
					}
					myui.DynamicOn(p.isWide, func(wide bool) {
						if wide {
							myui.Row().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Gap(16)).Children(func() {
								myui.Column().Style(s.Width(360), s.NoShrink(true), s.Height(s.Fill)).Children(func() { renderFileListPane(true) })
								myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), groupCard()).Children(func() {
									myui.Row().Style(s.Width(s.Fill), s.Height(41), s.Padding(0, 12), s.Gap(8), s.Align(s.Center), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline)).Children(func() {
										myui.Text(func() string { return g.selected.Get() }).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
										myui.Dynamic(func() {
											file := g.selected.Get()
											if file == "" {
												return
											}
											if st := g.status.Get(); st != nil {
												for _, c := range st.Changes {
													if c.Path == file && c.Status == "D" {
														return
													}
												}
											}
											iconBtn(icFile, p.tr("打开文件", "Open file"), func() {
												p.openWorkspaceFile(file)
											})
										})
									})
									myui.DynamicOn(g.selected.Get, func(file string) {
										if file != "" {
											p.gitPatch(g, file, false, "")
										}
									})
								})
							})
						} else {
							renderFileListPane(false)
						}
					})
				})
			})
			myui.Show(dockVisible, func() { renderDock() })
		})
	})
}

func gitPlural(n int, singular, plural string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", singular)
	}
	return fmt.Sprintf("%d %s", n, plural)
}

var (
	icGitSplit = parseIcon(`<rect x="2" y="3" width="20" height="18" rx="4"/><path d="M12 3v18"/>`)
	icGitWrap  = parseIcon(`<path d="M3 5h18M3 10h14a4 4 0 0 1 0 8h-6m3-3-3 3 3 3M3 15h4M3 20h3"/>`)
)

func gitStats(add, del int) {
	if add > 0 {
		myui.Text(fmt.Sprintf("+%d", add)).Style(s.FontSize(11), s.TextColor(s.Palette.Success), s.NoShrink(true))
	}
	if del > 0 {
		myui.Text(fmt.Sprintf("−%d", del)).Style(s.FontSize(11), s.TextColor(s.Palette.Danger), s.NoShrink(true))
	}
}

var gitChangeStatusLabels = map[string][2]string{
	"?": {"未跟踪", "Untracked"},
	"A": {"新增", "Added"},
	"C": {"复制", "Copied"},
	"D": {"删除", "Deleted"},
	"M": {"已修改", "Modified"},
	"R": {"重命名", "Renamed"},
	"T": {"文件类型已变更", "File type changed"},
	"U": {"有冲突", "Merge conflict"},
}

func (p *workspacePanel) gitChangeDescription(f protocol.Change) string {
	var parts []string
	if label := gitChangeStatusLabels[f.Status][p.panelTarget.lang]; label != "" {
		parts = append(parts, label)
	}
	if f.Added > 0 {
		parts = append(parts, p.tr(fmt.Sprintf("新增 %d 行", f.Added), gitPlural(f.Added, "line added", "lines added")))
	}
	if f.Deleted > 0 {
		parts = append(parts, p.tr(fmt.Sprintf("删除 %d 行", f.Deleted), gitPlural(f.Deleted, "line deleted", "lines deleted")))
	}
	return strings.Join(parts, p.tr("，", ", "))
}

func (p *workspacePanel) renderChangeGroup(g *panelGitState, filtered *myui.Memo[[]protocol.Change], wide bool, onSelect, onToggleStage, onDiscard func(protocol.Change)) {
	// Key directory groups and file rows by path so status updates (staging, 60s poll,
	// stats changes) keep expanded inline diffs and in-progress line comments mounted.
	dirOrder := myui.NewMemoFunc(func() []string {
		seen := map[string]bool{}
		var order []string
		for _, f := range filtered.Get() {
			dir := path.Dir(f.Path)
			if !seen[dir] {
				seen[dir] = true
				order = append(order, dir)
			}
		}
		return order
	}, slices.Equal[[]string])

	myui.For(dirOrder.Get, func(dir string) string { return dir }, func(dir string) {
		expanded := g.dirExpandedSignal(dir)
		dirPaths := myui.NewMemoFunc(func() []string {
			var list []string
			for _, f := range filtered.Get() {
				if path.Dir(f.Path) == dir {
					list = append(list, f.Path)
				}
			}
			return list
		}, slices.Equal[[]string])
		if dir != "." {
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
				s.Height(32), s.Width(s.Fill), s.NoShrink(true), s.Padding(0, 6), s.Radius(rheaRadiusControl),
				s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer),
			).Role(myui.RoleButton).Label(dir).OnClick(func() {
				expanded.Set(!expanded.Peek())
			}).Children(func() {
				foldChevron(expanded.Get, 12, colTextSecondary)
				myui.Text(dir).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
				myui.Text(func() string { return fmt.Sprintf("%d", len(dirPaths.Get())) }).Style(s.FontSize(11), s.TextColor(colTextTertiary), s.NoShrink(true))
			})
		}

		myui.Show(expanded.Get, func() {
			myui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
				myui.For(dirPaths.Get, func(filePath string) string { return filePath }, func(filePath string) {
					fileChange := myui.NewMemo(func() protocol.Change {
						for _, f := range filtered.Get() {
							if f.Path == filePath {
								return f
							}
						}
						return protocol.Change{Path: filePath}
					})
					rowExpanded := g.expanded[filePath]
					if rowExpanded == nil {
						rowExpanded = myui.NewSignal(false)
						g.expanded[filePath] = rowExpanded
					}
					open := myui.NewMemo(func() bool {
						if wide {
							return g.selected.Get() == filePath
						}
						return rowExpanded.Get()
					})
					hovered := myui.NewSignal(false)
					cardExpanded := func() bool { return !wide && open.Get() }
					// Keep constant 1px border width and row geometry across collapsed/expanded
					// states so the filename and chevron never shift by even 1px on toggle.
					myui.Column().Style(
						s.Width(s.Fill), s.Radius(rheaRadiusField), s.BorderWidth(1), s.Overflow(s.Clip),
						s.Dynamic(func() s.Attr {
							if cardExpanded() {
								return s.Of(s.Background(colSurfaceRaised), s.BorderColor(colHairline))
							}
							return s.Of(s.Background(s.Transparent), s.BorderColor(s.Transparent))
						}),
						chatMotion,
					).Children(func() {
						openFile := func() {
							if wide {
								onSelect(fileChange.Peek())
							} else {
								rowExpanded.Set(!rowExpanded.Peek())
							}
						}
						row := menuTriggerRow().Style(
							s.Height(32), s.Width(s.Fill), s.Padding(0, 8), s.Align(s.Center), s.Gap(6),
							s.Hover(s.Background(colRowHover)),
							s.Dynamic(func() s.Attr {
								if cardExpanded() {
									return s.Background(colSurfaceSubtle)
								}
								return selectableRow(open.Get())
							}),
							chatMotion,
						)
						row.OnHover(hovered.Set)
						rowClickArea(row, openFile).Children(func() {
							myui.Dynamic(func() {
								if g.scope.Get() != "working" {
									return
								}
								f := fileChange.Get()
								if f.Status == "U" {
									myui.Box().Style(s.Width(minTargetSize), s.NoShrink(true))
									return
								}
								label := p.tr("暂存", "Stage")
								if f.Staged && !f.Partial {
									label = p.tr("取消暂存", "Unstage")
								}
								gitCheckbox(f.Staged && !f.Partial, f.Partial, label+" "+f.Path, func() { onToggleStage(fileChange.Peek()) })
							})
							myui.Row().Style(s.Align(s.Center), s.Gap(6), s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).
								Focusable().Role(myui.RoleButton).Label(filePath).
								Description(func() string { return p.gitChangeDescription(fileChange.Get()) }).OnClick(openFile).Children(func() {
								myui.Dynamic(func() {
									f := fileChange.Get()
									status := f.Status
									if status == "?" {
										status = "A"
									}
									myui.Text(status).Style(s.Font("monospace"), s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(changeStatusColor(status)), s.Width(13), s.NoShrink(true))
								})
								myui.Text(path.Base(filePath)).Style(s.FontSize(12.5), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
								myui.Dynamic(func() {
									f := fileChange.Get()
									gitStats(f.Added, f.Deleted)
								})
							})
							// Keep single-file discard as a focusable sibling button (never nested inside
							// the row button) and expose it on hover or when expanded/selected on touch/wide.
							myui.Show(func() bool {
								if g.scope.Get() != "working" || fileChange.Get().Status == "U" {
									return false
								}
								return hovered.Get() || (open.Get() && (cardExpanded() || p.ctx.Preferences().NoHover))
							}, func() {
								hitTarget(p.tr("放弃更改", "Discard changes")+" "+filePath, func() {
									onDiscard(fileChange.Peek())
								}, func() {
									myui.Row().Style(
										s.Width(20), s.Height(20), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
									).Children(func() {
										glyph(icDiscard, 13, colBarInk)
									})
								}).Style(s.Width(minTargetSize), s.Height(minTargetSize), s.Hover(s.Background(colBarPressed)))
							})
							if !wide {
								glyph(icChevDown, 12, colTextSecondary).Style(s.When(open.Get, s.Rotate(180)), chatMotion)
							}
						})
						row.PopoverMenu(func(m *myui.Menu) {
							styleActionMenu(m)
							f := fileChange.Peek()
							if f.Status != "D" {
								m.Item(p.tr("打开文件", "Open file")).Icon(sidebarIcons[icFile]).OnClick(func() {
									p.openWorkspaceFile(f.Path)
								})
							}
							if g.scope.Peek() != "working" {
								return
							}
							if f.Status == "U" {
								return
							}
							if f.Status != "D" {
								m.Separator()
							}
							label := p.tr("暂存", "Stage")
							if f.Staged {
								label = p.tr("取消暂存", "Unstage")
							}
							icon := icPlus
							if f.Staged {
								icon = icMinus
							}
							m.Item(label).Icon(sidebarIcons[icon]).OnClick(func() { target := fileChange.Peek(); target.Partial = false; onToggleStage(target) })
							m.Separator()
							m.Item(p.tr("放弃更改", "Discard changes")).Icon(sidebarIcons[icTrash]).Danger().OnClick(func() { onDiscard(fileChange.Peek()) })
						})
						if !wide {
							myui.Show(open.Get, func() {
								myui.Column().Style(
									s.Width(s.Fill), s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
									s.Enter(s.Opacity(0), s.Collapse(true)), s.Exit(s.Opacity(0), s.Collapse(true)), chatMotion,
								).Children(func() {
									p.gitPatch(g, filePath, true, "")
								})
							})
						}
					})
				})
			})
		})
	})
}

func gitMenuRow(ic *myui.SVG, label string, danger bool, onClick func()) myui.Element {
	col := s.Palette.Text
	if danger {
		col = s.Palette.Danger
	}
	row := menuTriggerRow().Style(s.Disabled(s.Opacity(0.35), s.Cursor(s.CursorDefault)),
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8),
		actionRowStyle(), s.MinHeight(pickerDimension(0, 48)), s.TextColor(col), s.Hover(s.Background(s.Palette.Accent)), s.Cursor(s.CursorPointer), s.Width(s.Fill),
	).Focusable().Role(myui.RoleButton).Label(label).OnClick(onClick)
	row.Children(func() {
		myui.Icon(ic).Style(s.Width(14), s.Height(14), s.NoShrink(true))
		myui.Text(label).Style(s.MaxLines(1), s.Grow(1))
	})
	return row
}

func (p *workspacePanel) gitHistoryView(tab *panelTab) {
	h := p.state.history
	if tab.detail != nil {
		h = tab.detail
	}

	loadRevision := func(revID string) {
		h.revSeq++
		seq := h.revSeq
		h.revLoading.Set(true)
		h.revErr.Set("")
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			r, err := p.client.(repositoryClient).Repository(ctx, p.host, protocol.RepositoryRequest{
				WorkspaceID: p.workspace,
				Checkout:    p.dir,
				Action:      "revision",
				Revision:    revID,
			})
			p.postUI(func() {
				if seq != h.revSeq {
					return
				}
				h.revLoading.Set(false)
				if err != nil {
					h.revErr.Set(formatClientErr(stringsFor(p.panelTarget.lang), err))
					if h.revDetail.Peek() != nil {
						p.setClientErr(err)
					}
					return
				}
				h.revErr.Set("")
				h.revDetail.Set(&r)
			})
		}()
	}

	startEnrich := func(seq uint64, origin, branch string, all, refresh bool, missing []string) {
		if len(missing) == 0 || origin == "" {
			h.enriching.Set(false)
			return
		}
		var batches [][]string
		first := min(20, len(missing))
		batches = append(batches, missing[:first])
		for start := first; start < len(missing); start += 40 {
			batches = append(batches, missing[start:min(start+40, len(missing))])
		}
		enrichCtx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		h.cancelHistory = cancel
		h.enriching.Set(true)
		go func() {
			defer cancel()
			defer func() {
				err := enrichCtx.Err()
				if err == context.Canceled {
					return
				}
				p.postUI(func() {
					if seq == h.historySeq {
						h.enriching.Set(false)
						if err != nil {
							p.setClientErr(err)
						}
					}
				})
			}()
			for _, batch := range batches {
				if enrichCtx.Err() != nil {
					return
				}
				br, err := p.client.(repositoryClient).Repository(enrichCtx, p.host, protocol.RepositoryRequest{
					WorkspaceID:   p.workspace,
					Checkout:      p.dir,
					Action:        "history",
					GitHubURL:     origin,
					Scope:         "github",
					Branch:        branch,
					All:           all,
					Paths:         batch,
					RefreshGitHub: refresh,
				})
				if enrichCtx.Err() != nil {
					return
				}
				done := make(chan bool, 1)
				p.postUI(func() {
					if seq != h.historySeq {
						done <- false
						return
					}
					if err != nil {

						p.setClientErr(err)
						done <- false
						return
					}
					avatarErrs := br.AvatarErrors + p.cacheGitHubAvatars(h, br.Avatars)
					if avatarErrs > 0 {
						p.notifyToast(fmt.Sprintf(p.tr("%d 个头像加载失败", "%d avatars failed to load"), avatarErrs), "error")
					}
					updates := make(map[string]protocol.Revision, len(br.History))
					for _, rev := range br.History {
						updates[rev.ID] = rev
					}
					cur := slices.Clone(h.commits.Peek())
					changed := false
					for i, c := range cur {
						rev, ok := updates[c.ID]
						if !ok {
							continue
						}
						if rev.Avatar != "" && cur[i].Avatar != rev.Avatar {
							cur[i].Avatar = rev.Avatar
							changed = true
						}
						if cur[i].PullURL != rev.PullURL {
							cur[i].PullURL = rev.PullURL
							changed = true
						}
					}
					if changed {
						h.commits.Set(cur)
					}
					done <- true
				})
				select {
				case ok := <-done:
					if !ok {
						return
					}
				case <-enrichCtx.Done():
					return
				}
			}

		}()
	}

	var loadHistory func(bool)
	loadHistory = func(forceRefresh bool) {
		branch := h.branch.Peek()
		all := h.allBranches.Peek()
		if h.cancelHistory != nil {
			h.cancelHistory()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		h.cancelHistory = cancel
		h.historySeq++
		seq := h.historySeq
		h.busy.Set(true)
		h.enriching.Set(false)
		h.historyErr.Set("")
		go func() {
			defer cancel()
			r, err := p.client.(repositoryClient).Repository(ctx, p.host, protocol.RepositoryRequest{
				WorkspaceID: p.workspace,
				Checkout:    p.dir,
				Action:      "history",
				Branch:      branch,
				All:         all,
			})
			p.postUI(func() {
				if seq != h.historySeq {
					return
				}
				h.busy.Set(false)
				if err != nil {
					h.historyErr.Set(formatClientErr(stringsFor(p.panelTarget.lang), err))
					if len(h.commits.Peek()) > 0 {
						p.setClientErr(err)
					}
					return
				}
				h.historyErr.Set("")
				avatarErrs := r.AvatarErrors + p.cacheGitHubAvatars(h, r.Avatars)
				if avatarErrs > 0 {
					p.notifyToast(fmt.Sprintf(p.tr("%d 个头像加载失败", "%d avatars failed to load"), avatarErrs), "error")
				}
				r.Avatars = nil
				origin := r.GitHubOrigin
				var missing []string
				for _, c := range r.History {
					if forceRefresh || !c.GitHubCached || (c.Avatar != "" && p.historyAvatar(h, c.Avatar) == nil) {
						missing = append(missing, c.ID)
					}
				}
				h.origin = origin
				h.branches.Set(&r)
				h.commits.Set(r.History)
				if origin != "" && len(missing) > 0 {
					startEnrich(seq, origin, branch, all, forceRefresh, missing)
				}
			})
		}()
	}

	// Searching hides the graph, so a highlight left over from the full list is dropped.
	myui.Watch(h.filter.Get, func(q, _ string) {
		if strings.TrimSpace(q) != "" {
			h.graphFocus.reset()
		}
	})
	// Unmounting the list drops every row; clear the focus so the next mount
	// does not inherit a highlight with no rows left to clear it.
	myui.OnCleanup(h.graphFocus.reset)
	if !h.loadedOnce || (tab.detail == nil && !h.busy.Peek() && !h.enriching.Peek()) {
		cancelInit := p.ctx.After(0, func() {
			if !p.mounted {
				return
			}
			h.loadedOnce = true
			if tab.detail != nil {
				loadRevision(tab.revision)
			} else {
				loadHistory(false)
			}
		})
		myui.OnCleanup(cancelInit)
	}

	renderCommitList := func() {
		myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			p.gitWorkspaceView(h, func() { loadHistory(false) })
			myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(0, 9, 12, 9)).Children(func() {
				myui.Column().Style(historyCard()...).Children(func() {
					p.historyToolbar(h, func() { loadHistory(true) })
					p.patchSearch(h.filter, p.tr("搜索提交", "Search commits"))
					myui.ScrollView().TrackScroll(h.scroll).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Children(func() {
						myui.Dynamic(func() {
							commits := h.commits.Get()
							q := strings.ToLower(strings.TrimSpace(h.filter.Get()))
							selRev := h.selectedRev.Get()
							if len(commits) == 0 {
								if h.busy.Get() {
									panelLoading(p.tr("正在加载提交历史…", "Loading history…"))
								} else if errMsg := h.historyErr.Get(); errMsg != "" {
									panelErrorState(
										p.tr("无法加载提交历史", "Couldn't load commit history"),
										errMsg,
										p.tr("重试", "Retry"),
										h.busy.Get,
										func() { loadHistory(true) },
									)
								} else {
									panelEmptyCenter(icPanelHistory, p.tr("暂无提交记录", "No commits yet"))
								}
								return
							}

							var filtered []protocol.Revision
							var dates []string
							dateWidth := float32(37)
							now := time.Now()
							for _, c := range commits {
								if q == "" || strings.Contains(strings.ToLower(c.Title), q) ||
									strings.Contains(strings.ToLower(c.Author), q) ||
									strings.Contains(strings.ToLower(c.ID), q) {
									filtered = append(filtered, c)
									label := relativeTimeLabel(c.Timestamp, c.Date, now, p.panelTarget.lang, true)
									dates = append(dates, label)
									// Keep avatars aligned when the list includes full calendar dates.
									if len(label) == len("2006/01/02") {
										dateWidth = 68
									}
								}
							}
							if len(filtered) == 0 {
								panelEmptyCenter(icSearch, p.tr("没有匹配的提交", "No matching commits"))
								return
							}

							// The graph and its hover focus exist only for the full list: search
							// results are a subset, so their indexes do not match graph rows.
							var rows []graphRow
							var n int
							graphed := q == ""
							if graphed {
								rows, n = historyGraph(commits)
							}
							focus := h.graphFocus
							wide := p.isWide()
							myui.Column().Style(s.Width(s.Fill)).Children(func() {
								for i, c := range filtered {
									row := myui.Row().Style(s.Direction(s.Horizontal), s.Height(30), s.Padding(0, historyRowPad), s.Align(s.Center), s.Gap(6), s.Width(s.Fill), selectableRow(c.ID == selRev), s.Cursor(s.CursorPointer))
									content := s.Of(s.Direction(s.Horizontal), s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(6))
									if graphed {
										move, leave := historyRowPointer(focus, rows[i], n, c.ID)
										row.OnPointerMove(move).OnHover(func(inside bool) {
											if !inside {
												leave()
											}
										})
										content = s.Of(content, graphMotion(), s.Opacity(func() float32 { return rows[i].opacity(focus.active.Get(), focus.path.Get()) }))
									}
									row.Focusable().Role(myui.RoleButton).Label(c.Title).OnClick(func() {
										h.selectedRev.Set(c.ID)
										p.state.addOrFocus(&panelTab{id: "revision:" + c.ID, kind: tabRevision, title: myui.NewSignal(c.Title), revision: c.ID, detail: newPanelHistoryState()})
									}).Children(func() {
										if graphed {
											rows[i].drawHover(n, isHeadCommit(c.Refs), focus)
										} else {
											glyph(icPanelHistory, 13, colTextSecondary)
										}
										myui.Row().Style(content).Children(func() {
											myui.Text(c.Title).Tooltip(c.Title).Style(s.FontSize(12.5), s.Grow(1), s.MinWidth(0), s.MaxLines(1))
											if len(c.Refs) > 0 {
												limit := 1
												if wide {
													limit = 2
												}
												for _, ref := range c.Refs[:min(limit, len(c.Refs))] {
													h.refChip(ref)
												}
												if len(c.Refs) > limit {
													myui.Text(fmt.Sprintf("+%d", len(c.Refs)-limit)).Style(s.FontSize(10), s.NoShrink(true)).Tooltip(strings.Join(c.Refs[limit:], "\n"))
												}
											}
											p.pullChip(c)
											historyAuthor(c, p.historyAvatar(h, c.Avatar), dates[i], dateWidth)
											if wide {
												myui.Text(c.ID[:min(len(c.ID), 7)]).Style(s.Width(50), s.Font("monospace"), s.FontSize(10.5), s.TextColor(colTextSecondary), s.NoShrink(true))
											}
										})
									})
								}
							})
						})
					})
				})
			})
		})
	}
	if tab.detail == nil {
		renderCommitList()
		return
	}
	myui.Dynamic(func() {
		if h.revLoading.Get() || !h.loadedOnce {
			panelLoading(p.tr("正在加载提交详情…", "Loading commit…"))
			return
		}
		det := h.revDetail.Get()
		if det == nil || det.Revision == nil {
			panelErrorState(
				p.tr("无法加载提交详情", "Couldn't load commit"),
				h.revErr.Get(),
				p.tr("重试", "Retry"),
				h.revLoading.Get,
				func() { loadRevision(tab.revision) },
			)
			return
		}
		p.revisionDetails(h, det)
	})
}

func (p *workspacePanel) patchControls(g *panelGitState) {
	split, wrap := p.diffLayout.Get() == 1, g.wrap.Get()
	iconBtn(icGitSplit, p.str().DiffSplit, func() {
		if split {
			p.setDiffLayout(0)
		} else {
			p.setDiffLayout(1)
		}
	}).Style(selectableRow(split))
	iconBtn(icGitWrap, p.tr("自动换行", "Wrap lines"), func() { g.wrap.Set(!wrap) }).Style(selectableRow(wrap))
}
func (p *workspacePanel) patchSearch(filter *myui.Signal[string], label string) {
	embeddedSearch(filter, func() string { return label }, p.panelTarget.lang, true)
}

func isRemoteBranchRef(raw string, repo *protocol.RepositoryResult) bool {
	// Git's short decorations omit refs/heads/ even for nested local names.
	return strings.Contains(raw, "/") && (repo == nil || !slices.Contains(repo.Branches, raw))
}

func (h *panelHistoryState) refChip(raw string) {
	myui.Dynamic(func() { renderRefChip(raw, h.branches.Get()) })
}

func renderRefChip(raw string, repo *protocol.RepositoryResult) {
	label := raw
	ic := icGitBranch
	bg := colSurfaceSubtle
	fg := colTextSecondary
	if head, ok := strings.CutPrefix(raw, "HEAD -> "); ok {
		label = head
		bg = colRowSelected
		fg = s.Palette.Text
	} else if tag, ok := strings.CutPrefix(raw, "tag: "); ok {
		label = tag
		ic = icTag
		bg = colWarnWash
		fg = s.Palette.Warning
	} else if isRemoteBranchRef(raw, repo) {
		ic = icCloud
	}
	refChipLabel(label, ic, bg, fg)
}

func branchChip(name string) {
	refChipLabel(name, icGitBranch, colSurfaceSubtle, colTextSecondary)
}

func refChipLabel(label string, ic *myui.SVG, bg, fg s.Color) {
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(3),
		s.Padding(2, 6), s.Radius(rheaRadiusKeycap), s.Background(bg), s.MaxWidth(124), s.NoShrink(true),
	).Children(func() {
		glyph(ic, 10, fg)
		myui.Text(label).Style(s.FontSize(10.5), s.FontWeight(s.Medium), s.TextColor(fg), s.MaxLines(1), s.MinWidth(0)).Tooltip(label)
	})
}

func (p *workspacePanel) historyAvatar(h *panelHistoryState, key string) *myui.Bitmap {
	if key == "" {
		return nil
	}
	if h != nil {
		if bm := h.avatars[key]; bm != nil {
			return bm
		}
	}
	if p.githubAvatars != nil {
		return p.githubAvatars[key].bitmap
	}
	return nil
}

func (p *workspacePanel) cacheGitHubAvatars(h *panelHistoryState, raw map[string][]byte) int {
	if len(raw) == 0 {
		return 0
	}
	if p.githubAvatars == nil {
		p.githubAvatars = make(map[string]githubBitmap)
	}
	if h != nil && h.avatars == nil {
		h.avatars = make(map[string]*myui.Bitmap)
	}
	errs := 0
	for key, data := range raw {
		digest := sha256.Sum256(data)
		if cached := p.githubAvatars[key]; cached.bitmap != nil && cached.digest == digest {
			bm := cached.bitmap
			if h != nil {
				h.avatars[key] = bm
			}
			continue
		}
		bm, err := myui.DecodeBitmap(data)
		if err != nil {
			errs++
			continue
		}
		if len(p.githubAvatars) >= 512 {
			for k := range p.githubAvatars {
				delete(p.githubAvatars, k)
				break
			}
		}
		p.githubAvatars[key] = githubBitmap{digest: digest, bitmap: bm}
		if h != nil {
			h.avatars[key] = bm
		}
	}
	return errs
}

func historyAuthor(c protocol.Revision, bm *myui.Bitmap, label string, dateWidth float32) {
	myui.Row().Style(authorBadge(18)).Label(c.Author).Tooltip(c.Author).Children(func() {
		if bm != nil {
			myui.Image(bm).Fit(myui.Cover).Style(s.Width(18), s.Height(18), s.Radius(9))
		} else if author := []rune(strings.TrimSpace(c.Author)); len(author) > 0 {
			myui.Text(strings.ToUpper(string(author[0]))).Style(s.FontSize(10))
		}
	})
	myui.Row().Style(s.Width(dateWidth), s.NoShrink(true), s.Align(s.Center), s.Justify(s.End)).Tooltip(c.Date).Children(func() {
		myui.Text(label).Style(s.FontSize(11), s.MaxLines(1), s.TextColor(colTextTertiary))
	})
}
