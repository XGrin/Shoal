package ui

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

// Sidebar labels follow the LangZH, LangEN order.
var (
	invArchiveTitle               = [2]string{"归档此会话？", "Archive this chat?"}
	invStopsDelete                = [2]string{"删除会停止%s。", "Deleting stops %s."}
	invStopsArchive               = [2]string{"归档会停止%s。", "Archiving stops %s."}
	invRunningTurn                = [2]string{"运行中的回合", "the running turn"}
	invQueuedOne                  = [2]string{"%d 条排队消息", "%d queued message"}
	invQueuedMany                 = [2]string{"%d 条排队消息", "%d queued messages"}
	invSubagentsOne               = [2]string{"%d 个运行中的子代理", "%d running subagent"}
	invSubagentsMany              = [2]string{"%d 个运行中的子代理", "%d running subagents"}
	invTreeChecking               = [2]string{"正在清点会一起删除的子会话…", "Counting the child sessions deleted with it…"}
	invChildrenOne                = [2]string{"%d 个子会话会一起删除。", "%d child session is deleted with it."}
	invChildrenMany               = [2]string{"%d 个子会话会一起删除。", "%d child sessions are deleted with it."}
	invChildrenUnknown            = [2]string{"Shoal 没能确认会一起删除多少子会话。", "Shoal couldn't confirm how many child sessions are deleted with it."}
	invUnarchiveKeeps             = [2]string{"取消归档不会恢复它们。", "Unarchiving won't restore them."}
	invUnknownRunning             = [2]string{"Shoal 没能确认是否还有正在运行的工作。", "Shoal couldn't confirm whether work is still running."}
	invWorktreeChecking           = [2]string{"正在检查工作树 %s…", "Checking worktree %s…"}
	invWorktreeUnknown            = [2]string{"Shoal 没能确认工作树 %s 里还有没有未提交的文件。", "Shoal couldn't confirm whether worktree %s has uncommitted files."}
	invWorktreeKept               = [2]string{"%s会保留。", "%s stays."}
	invWorktreeKeptOne            = [2]string{"%s会保留；它的 1 个未提交的文件留在工作树里。", "%s stays; its 1 uncommitted file stays with it."}
	invWorktreeKeptMany           = [2]string{"%s会保留；它的 %d 个未提交的文件留在工作树里。", "%s stays; its %d uncommitted files stay with it."}
	invWorktreeKeptUnsure         = [2]string{"%s会保留；Shoal 没能确认它有没有未提交的文件。", "%s stays; Shoal couldn't confirm whether it has uncommitted files."}
	invWorktreeGoes               = [2]string{"%s会删除。", "%s is deleted."}
	invWorktreeGoesOne            = [2]string{"%s会删除，它的 1 个未提交的文件会丢失。", "%s is deleted and its 1 uncommitted file is lost."}
	invWorktreeGoesMany           = [2]string{"%s会删除，它的 %d 个未提交的文件会丢失。", "%s is deleted and its %d uncommitted files are lost."}
	invWorktreeGoesUnsure         = [2]string{"%s会删除，里面未提交的更改会丢失。", "%s is deleted with any uncommitted changes in it."}
	invBranchMerged               = [2]string{"分支已完全合并时一并删除。", " The branch goes too once fully merged."}
	invBranchStays                = [2]string{"分支保留。", " The branch stays."}
	invAlsoDeleteWorktree         = [2]string{"同时删除工作树", "Also delete the worktree"}
	invKeepBranch                 = [2]string{"保留分支", "Keep the branch"}
	invStopFailedDelete           = [2]string{"Shoal 没能停下这个会话的工作，没有删除。", "Shoal couldn't stop this chat's work; it was not deleted."}
	invStopFailedArchive          = [2]string{"Shoal 没能停下这个会话的工作，没有归档。", "Shoal couldn't stop this chat's work; it was not archived."}
	invDeleteRefused              = [2]string{"Shoal 没有删除这个会话。", "Shoal did not delete this chat."}
	invStopCauseSending           = [2]string{"一条排队消息还没发送完。", "A queued message is still being sent."}
	invStopCauseTimedOut          = [2]string{"回合没有停下。", "The turns did not stop."}
	invStopCauseChanged           = [2]string{"会话的工作树和确认时不一样了，请重新确认。", "The session's worktrees are not what they were when confirmed; confirm again."}
	invWorktreeRemoved            = [2]string{"已删除工作树 %s。", "Deleted worktree %s."}
	invWorktreeKeptChoice         = [2]string{"工作树 %s 已保留。", "Worktree %s kept."}
	invOtherWorktreesOne          = [2]string{"子代理的另外 %d 个工作树会保留。", "%d other worktree, made by a subagent, stays."}
	invOtherWorktreesMany         = [2]string{"子代理的另外 %d 个工作树会保留。", "%d other worktrees, made by subagents, stay."}
	invWorktreeSettingsOne        = [2]string{"%s有 1 个未提交的文件。", "%s has 1 uncommitted file."}
	invWorktreeSettingsMany       = [2]string{"%s有 %d 个未提交的文件。", "%s has %d uncommitted files."}
	invWorktreeSettingsClean      = [2]string{"%s是干净的。", "%s is clean."}
	invWorktreeNoChoice           = [2]string{"连接的 Engine 不支持在删除时选择工作树的去留，工作树删除后按工作树清理设置处理。", "This Engine cannot be told what to do with the worktrees when deleting; the worktree cleanup settings decide."}
	invOtherWorktreesSettingsOne  = [2]string{"子代理的另外 %d 个工作树也按工作树清理设置处理。", "%d other worktree, made by a subagent, goes by the cleanup settings too."}
	invOtherWorktreesSettingsMany = [2]string{"子代理的另外 %d 个工作树也按工作树清理设置处理。", "%d other worktrees, made by subagents, go by the cleanup settings too."}
	invWorktreeOutcomeUnknown     = [2]string{"会话已删除，但 Shoal 没能确认工作树 %s 的结果。", "The session was deleted, but Shoal couldn't confirm what became of worktree %s."}
	invWorktreeRemovedWithBranch  = [2]string{"已删除工作树 %s 和分支 %s。", "Deleted worktree %s and branch %s."}
	invWorktreeKeptShared         = [2]string{"工作树 %s 保留：还有其他会话在用它。", "Worktree %s kept: other sessions still use it."}
	invWorktreeKeptPinned         = [2]string{"工作树 %s 保留：它正被使用。", "Worktree %s kept: it is in use."}
	invWorktreeRemovalFailed      = [2]string{"工作树 %s 没能删除：%s", "Worktree %s was not deleted: %s"}
	invUnsavedFilesOne            = [2]string{"编辑器中有 %d 个未保存的文件，删除后这些修改将会丢失。", "%d unsaved file in the editor will lose its changes."}
	invUnsavedFilesMany           = [2]string{"编辑器中有 %d 个未保存的文件，删除后这些修改将会丢失。", "%d unsaved files in the editor will lose their changes."}
)

var (
	errTreeUnavailable = errors.New("session tree unavailable")
	errTreeTooLarge    = errors.New("session tree too large")
)

// maxSessionTree bounds the sessions a confirmation counts below a root.
const maxSessionTree = 256

// worktreeTimeout bounds the Git status read behind a confirmation.
const worktreeTimeout = 5 * time.Second

// sessionInventory is what deleting or archiving a session stops or leaves behind,
// read from the sidebar's own state as its confirmation opens.
type sessionInventory struct {
	running      bool               // a turn is in flight: running, or waiting on subagents or on the user
	queued       int                // messages waiting behind the turn
	subagents    int                // child sessions still working
	unsavedFiles int                // open file editor tabs with unsaved modifications
	worktree     *worktreeInventory // the session's checkout lies outside its project's root
	unknown      bool               // the host is not connected, so its running work cannot be confirmed
}

// worktreeInventory names a root session's checkout. Its uncommitted files come
// from the Engine, which fetches separately and may not answer.
type worktreeInventory struct {
	name string
}

// worktreeStatus is what the Engine said about a checkout.
type worktreeStatus struct {
	loading bool
	known   bool   // files and branch are authoritative
	files   int    // uncommitted files
	branch  string // checked-out branch, when Git names one
}

// treeStatus is what the Engine said about the sessions deleted with a root.
type treeStatus struct {
	loading bool
	known   bool
	tree    []client.Session // the root first, then every side chat and subagent below it
}

func (inv sessionInventory) stopsWork() bool {
	return inv.running || inv.queued > 0 || inv.subagents > 0
}

func (a *App) sessionInventory(sess client.Session) sessionInventory {
	key := sess.Key()
	sessions := a.sessionsByH.Peek()[key.HostID]
	_, runningByParent := partitionSidebarSessions(sessions)
	inv := sessionInventory{
		running:      sidebarBusy(sess, 0),
		queued:       len(a.compose.queues[key]),
		subagents:    runningByParent[sess.ID],
		unsavedFiles: a.dirtyFileCountForSession(key),
	}
	if a.hostByIDPeek(key.HostID).ConnState != client.ConnConnected {
		inv.unknown = true
	}
	if name := a.sessionWorktree(sess); name != "" {
		inv.worktree = &worktreeInventory{name: name}
	}
	return inv
}

// sessionWorktree names the worktree a root session works in, which is its cwd
// wherever that differs from the project's root checkout. Side chats and
// subagents share their parent's checkout, which outlives them.
func (a *App) sessionWorktree(sess client.Session) string {
	if sess.CWD == "" || sess.ParentSessionID != "" || sess.SideParentSessionID != "" {
		return ""
	}
	if a.sameCheckout(sess.HostID, sess.CWD, a.workspaceRootPath(sess)) {
		return ""
	}
	return worktreeName(sess.CWD)
}

// workspaceRootPath is the project root of sess's workspace on its host.
func (a *App) workspaceRootPath(sess client.Session) string {
	for _, ws := range a.workspacesByH.Peek()[sess.HostID] {
		if ws.ID == sess.WorkspaceID {
			return ws.RootPath
		}
	}
	return ""
}

// sameCheckout compares two checkouts of one host the way that host names them.
func (a *App) sameCheckout(hostID, aPath, bPath string) bool {
	return aPath != "" && bPath != "" && pathsFor(a.hostByIDPeek(hostID)).same(aPath, bPath)
}

// otherWorktrees counts the checkouts below root that no session was shown for:
// a subagent may be given a worktree of its own, and those are kept whichever
// choice the user makes for the root's.
func (a *App) otherWorktrees(root client.Session, tree []client.Session) []string {
	var names []string
	seen := map[string]bool{}
	projectRoot := a.workspaceRootPath(root)
	for _, sess := range tree {
		if sess.Key() == root.Key() || sess.CWD == "" {
			continue
		}
		if a.sameCheckout(sess.HostID, sess.CWD, root.CWD) || a.sameCheckout(sess.HostID, sess.CWD, projectRoot) {
			continue
		}
		name := worktreeName(sess.CWD)
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	return names
}

// worktreeChoiceSupported reports whether a delete may carry a choice for the
// worktree: the client can send one and the Engine behind the host said it takes
// one. An Engine that does not deletes by its cleanup settings alone, whatever
// the client asks, so the choice is neither offered nor sent.
func (a *App) worktreeChoiceSupported(hostID string) bool {
	if _, ok := a.client.(client.SessionTreeDeleter); !ok {
		return false
	}
	return slices.Contains(a.hostByIDPeek(hostID).Features, protocol.FeatureSessionDeleteWorktree)
}

// worktreeName is the last directory of a checkout path, local or on a Windows host.
func worktreeName(cwd string) string {
	p := strings.TrimRight(strings.ReplaceAll(cwd, `\`, "/"), "/")
	if p == "" {
		return cwd
	}
	return path.Base(p)
}

// canProbeWorktree reports whether the Engine can be asked for the checkout's Git status.
func (a *App) canProbeWorktree(sess client.Session) bool {
	_, ok := a.client.(repositoryClient)
	return ok && a.hostByIDPeek(sess.HostID).ConnState == client.ConnConnected
}

// probeWorktree asks the Engine for the checkout's uncommitted files and branch, as
// the Git panel's Changes list does. An unreachable host or a failed read leaves them
// unknown; the confirmation says so instead of guessing.
func (a *App) probeWorktree(sess client.Session, status *myui.Signal[worktreeStatus]) {
	if !a.canProbeWorktree(sess) {
		return
	}
	repo := a.client.(repositoryClient)
	a.runAsync(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
		defer cancel()
		r, err := repo.Repository(ctx, sess.HostID, protocol.RepositoryRequest{
			WorkspaceID: sess.WorkspaceID,
			Checkout:    sess.CWD,
			Action:      "status",
			Scope:       "working",
		})
		return func() {
			if err != nil {
				status.Set(worktreeStatus{})
				return
			}
			status.Set(worktreeStatus{known: true, files: len(r.Changes), branch: r.Branch})
		}
	})
}

// sessionTreeLister lists a session's children as the Engine keeps them: the side
// chats attached to it and the subagents it delegated to.
type sessionTreeLister interface {
	ListSideChats(context.Context, client.SessionKey) ([]client.Session, error)
}

// fetchSessionTree returns root and, down both parent links, every session the
// Engine deletes with it. The directory alone cannot see a side chat that was
// never opened, nor a grandchild.
func (a *App) fetchSessionTree(ctx context.Context, root client.Session) ([]client.Session, error) {
	lister, ok := a.client.(sessionTreeLister)
	if !ok {
		return nil, errTreeUnavailable
	}
	seen := map[string]bool{root.ID: true}
	tree := []client.Session{root}
	for i := 0; i < len(tree); i++ {
		if len(tree) > maxSessionTree {
			return nil, errTreeTooLarge
		}
		children, err := lister.ListSideChats(ctx, tree[i].Key())
		if err != nil {
			return nil, err
		}
		for _, child := range children {
			if child.HostID != root.HostID || seen[child.ID] {
				continue
			}
			seen[child.ID] = true
			tree = append(tree, child)
		}
	}
	return tree, nil
}

// probeSessionTree fetches the tree for a confirmation as it opens.
func (a *App) probeSessionTree(root client.Session, status *myui.Signal[treeStatus]) {
	a.runAsync(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
		defer cancel()
		tree, err := a.fetchSessionTree(ctx, root)
		return func() {
			if err != nil {
				status.Set(treeStatus{})
				return
			}
			status.Set(treeStatus{known: true, tree: tree})
		}
	})
}

// sessionActionKind is the destructive session action a confirmation is about.
type sessionActionKind uint8

const (
	sessionArchive sessionActionKind = iota
	sessionDelete
)

// sessionConfirm is what a confirmation does when the user goes ahead, with the
// tree the Engine said it covers and, for a delete, what to do with the worktree
// at worktreePath.
type sessionConfirm func(root client.Session, tree []client.Session, worktreePath string, worktree protocol.WorktreeDisposition)

// confirmSessionAction asks before a delete, or an archive that stops work, listing
// what the action stops and, for a delete, the sessions deleted with it and what
// its worktree still holds. It opens on the session snapshot its row showed.
func (a *App) confirmSessionAction(pending *myui.Signal[*client.Session], kind sessionActionKind, confirm sessionConfirm) {
	myui.DialogFor(pending, func(shown *client.Session, panel myui.Element) {
		sess := *shown
		inv := a.sessionInventory(sess)
		closeDialog := func() { pending.Set(nil) }
		var tree *myui.Signal[treeStatus]
		var checkout *myui.Signal[worktreeStatus]
		var alsoWorktree, keepBranch *myui.Signal[bool]
		choice := kind == sessionDelete && a.worktreeChoiceSupported(sess.HostID)
		if kind == sessionDelete {
			canList := false
			if lister, ok := a.client.(sessionTreeLister); ok && !inv.unknown {
				_ = lister
				canList = true
			}
			tree = myui.NewSignalFunc(treeStatus{loading: canList}, nil)
			if canList {
				a.probeSessionTree(sess, tree)
			}
			if inv.worktree != nil {
				checkout = myui.NewSignal(worktreeStatus{loading: a.canProbeWorktree(sess)})
				if choice {
					alsoWorktree = myui.NewSignal(false)
					keepBranch = myui.NewSignal(false)
				}
				a.probeWorktree(sess, checkout)
			}
		}
		panel.Style(dialogSurface(380))
		myui.Dynamic(func() {
			lang := a.lang.Get()
			cp := a.str()
			title, lead := sideDeleteThisChat[lang], invStopsDelete[lang]
			if kind == sessionArchive {
				title, lead = invArchiveTitle[lang], invStopsArchive[lang]
			}
			myui.Text(title).Style(s.FontSize(15), s.FontWeight(s.Semibold))
			if inv.unknown || inv.stopsWork() || kind == sessionDelete {
				myui.Column().Style(s.Gap(6), s.Width(s.Fill)).Children(func() {
					switch {
					case inv.unknown:
						inventoryLine(invUnknownRunning[lang], false)
					case inv.stopsWork():
						inventoryLine(fmt.Sprintf(lead, stoppedWork(inv, lang)), true)
					}
					if kind == sessionDelete {
						myui.Dynamic(func() {
							st := tree.Get()
							inventoryLine(unsavedFilesText(a.unsavedFilesForTree(sess, inv.unsavedFiles, st.tree), lang), true)
							inventoryLine(childrenText(st, lang), false)
							// The subagents' own worktrees were not shown to the user: a choice keeps
							// them, and the confirmation says so only where a choice can be made.
							if choice {
								inventoryLine(otherWorktreesText(a.otherWorktrees(sess, st.tree), lang), false)
							}
						})
						if !choice {
							// Wherever the tree has a worktree, an Engine that takes no choice
							// cleans them all by its settings; the confirmation says so first.
							myui.Dynamic(func() {
								if inv.worktree != nil || len(a.otherWorktrees(sess, tree.Get().tree)) > 0 {
									inventoryLine(invWorktreeNoChoice[lang], false)
								}
							})
						}
						if checkout != nil && choice {
							myui.Checkbox(alsoWorktree, invAlsoDeleteWorktree[lang]).Style(s.FontSize(13), s.Cursor(s.CursorPointer))
							// The plan spells out what the choice means for the files and the branch.
							myui.Dynamic(func() {
								if alsoWorktree.Get() {
									myui.Checkbox(keepBranch, invKeepBranch[lang]).Style(s.FontSize(13), s.Cursor(s.CursorPointer))
								}
								myui.Text(worktreePlanText(inv.worktree.name, checkout.Get(), alsoWorktree.Get(), keepBranch.Get(), lang)).Style(s.FontSize(13), s.TextColor(colTextSecondary))
							})
						} else if checkout != nil {
							// Without a choice to make, the confirmation still says what is at stake.
							myui.Dynamic(func() {
								myui.Text(worktreeSettingsText(inv.worktree.name, checkout.Get(), lang)).Style(s.FontSize(13), s.TextColor(colTextSecondary))
							})
						}
						if !choice {
							myui.Dynamic(func() {
								inventoryLine(otherWorktreesSettingsText(a.otherWorktrees(sess, tree.Get().tree), lang), false)
							})
						}
					}
					if kind == sessionArchive && inv.stopsWork() {
						inventoryLine(invUnarchiveKeeps[lang], false)
					}
				})
			}
			myui.Row().Style(s.Direction(s.Horizontal), s.Width(s.Fill), s.Justify(s.End), s.Align(s.Center), s.Gap(8), s.Padding(2, 0, 0, 0)).Children(func() {
				sizedActionBtn(cp.Cancel, 30, false, closeDialog)
				if kind == sessionArchive {
					sizedActionBtn(sideArchive[lang], 30, true, func() {
						closeDialog()
						confirm(sess, nil, "", "")
					})
					return
				}
				button := destructiveButton(cp.DeleteSession, func() {
					closeDialog()
					// A worktree session keeps its worktree unless the user asked otherwise,
					// and the subagents' worktrees stay as the confirmation said; both
					// take a choice, which the Engine carries out. A tree without any
					// worktree goes by the cleanup settings, as does everything on an
					// Engine that takes no choice.
					var worktree protocol.WorktreeDisposition
					worktreePath := ""
					if choice && (inv.worktree != nil || len(a.otherWorktrees(sess, tree.Peek().tree)) > 0) {
						worktree = protocol.WorktreeKeep
					}
					if choice && inv.worktree != nil {
						worktreePath = sess.CWD
					}
					if alsoWorktree != nil && alsoWorktree.Peek() {
						worktree = protocol.WorktreeRemove
						if keepBranch.Peek() {
							worktree = protocol.WorktreeRemoveKeepBranch
						}
					}
					confirm(sess, tree.Peek().tree, worktreePath, worktree)
				})
				// The counts are the point of the wait: let them land or time out first.
				button.Disabled(func() bool {
					return tree.Get().loading || checkout != nil && checkout.Get().loading
				})
			})
		})
	})
}

// sessionActionDialogs mounts the confirmations every layout's session menus reach.
func (a *App) sessionActionDialogs() {
	a.confirmSessionAction(a.archiveConfirm, sessionArchive, func(sess client.Session, _ []client.Session, _ string, _ protocol.WorktreeDisposition) {
		a.archiveStopping(sess)
	})
	a.confirmSessionAction(a.deleteConfirm, sessionDelete, a.deleteSessionTree)
}

// sessionDeleteAction is the menu entry for deleting a session from a list.
func (a *App) sessionDeleteAction(sess client.Session, lang Lang) pickerAction {
	return pickerAction{label: sideDelete[lang], icon: icTrash, danger: true, disabled: a.sessionBusyPeek(sess.Key()), run: func() { a.deleteConfirm.Set(&sess) }}
}

func inventoryLine(text string, emphasis bool) {
	if text == "" {
		return
	}
	col := colTextSecondary
	if emphasis {
		col = s.Palette.Text
	}
	myui.Text(text).Style(s.FontSize(13), s.TextColor(col))
}

func inventoryCount(n int, one, many [2]string, lang Lang) string {
	if n == 1 {
		return fmt.Sprintf(one[lang], n)
	}
	return fmt.Sprintf(many[lang], n)
}

// stoppedWork lists what a confirmation stops, as one sentence.
func stoppedWork(inv sessionInventory, lang Lang) string {
	var items []string
	if inv.running {
		items = append(items, invRunningTurn[lang])
	}
	if inv.queued > 0 {
		items = append(items, inventoryCount(inv.queued, invQueuedOne, invQueuedMany, lang))
	}
	if inv.subagents > 0 {
		items = append(items, inventoryCount(inv.subagents, invSubagentsOne, invSubagentsMany, lang))
	}
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	head, last := items[:len(items)-1], items[len(items)-1]
	if lang == LangZH {
		// A space separates the conjunction from a count, as from any Latin text.
		sep := "和"
		if last[0] >= '0' && last[0] <= '9' {
			sep = " 和 "
		}
		return strings.Join(head, "、") + sep + last
	}
	return strings.Join(head, ", ") + " and " + last
}

// childrenText counts the sessions deleted with a root, as the Engine lists them.
func childrenText(status treeStatus, lang Lang) string {
	switch {
	case status.loading:
		return invTreeChecking[lang]
	case !status.known:
		return invChildrenUnknown[lang]
	case len(status.tree) > 1:
		return inventoryCount(len(status.tree)-1, invChildrenOne, invChildrenMany, lang)
	}
	return ""
}

func (a *App) unsavedFilesForTree(root client.Session, rootCount int, tree []client.Session) int {
	if len(tree) == 0 {
		return rootCount
	}
	seen := map[client.SessionKey]bool{root.Key(): true}
	total := rootCount
	for _, s := range tree {
		k := s.Key()
		if seen[k] {
			continue
		}
		seen[k] = true
		total += a.dirtyFileCountForSession(k)
	}
	return total
}

func unsavedFilesText(n int, lang Lang) string {
	if n <= 0 {
		return ""
	}
	return inventoryCount(n, invUnsavedFilesOne, invUnsavedFilesMany, lang)
}

// otherWorktreesText names the subagents' worktrees that stay whatever the user
// chooses for the root's.
func otherWorktreesText(names []string, lang Lang) string {
	if len(names) == 0 {
		return ""
	}
	return inventoryCount(len(names), invOtherWorktreesOne, invOtherWorktreesMany, lang)
}

// otherWorktreesSettingsText says, for an Engine that takes no choice, that the
// subagents' worktrees go by the cleanup settings like every other.
func otherWorktreesSettingsText(names []string, lang Lang) string {
	if len(names) == 0 {
		return ""
	}
	return inventoryCount(len(names), invOtherWorktreesSettingsOne, invOtherWorktreesSettingsMany, lang)
}

// worktreeSettingsText states what the root's worktree holds; its fate is the
// cleanup settings' when the Engine takes no choice.
func worktreeSettingsText(name string, status worktreeStatus, lang Lang) string {
	if status.loading {
		return fmt.Sprintf(invWorktreeChecking[lang], name)
	}
	if !status.known {
		return fmt.Sprintf(invWorktreeUnknown[lang], name)
	}
	label := "Worktree " + name
	if lang == LangZH {
		label = "工作树「" + name + "」"
	}
	if status.branch != "" {
		if lang == LangZH {
			label += "（分支 " + status.branch + "）"
		} else {
			label += " (branch " + status.branch + ")"
		}
	}
	switch {
	case status.files == 1:
		return fmt.Sprintf(invWorktreeSettingsOne[lang], label)
	case status.files > 1:
		return fmt.Sprintf(invWorktreeSettingsMany[lang], label, status.files)
	}
	return fmt.Sprintf(invWorktreeSettingsClean[lang], label)
}

// worktreePlanText says what becomes of the worktree, its uncommitted files and
// its branch under the user's choice so far, so the choice is made knowing it.
func worktreePlanText(name string, status worktreeStatus, remove, keepBranch bool, lang Lang) string {
	if status.loading {
		return fmt.Sprintf(invWorktreeChecking[lang], name)
	}
	label := "Worktree " + name
	if lang == LangZH {
		label = "工作树「" + name + "」"
	}
	if status.known && status.branch != "" {
		if lang == LangZH {
			label += "（分支 " + status.branch + "）"
		} else {
			label += " (branch " + status.branch + ")"
		}
	}
	text := fmt.Sprintf(invWorktreeKept[lang], label)
	one, many := "", ""
	switch {
	case !status.known:
		text = fmt.Sprintf(invWorktreeKeptUnsure[lang], label)
		if remove {
			text = fmt.Sprintf(invWorktreeGoesUnsure[lang], label)
		}
	case remove:
		text, one, many = fmt.Sprintf(invWorktreeGoes[lang], label), invWorktreeGoesOne[lang], invWorktreeGoesMany[lang]
	default:
		one, many = invWorktreeKeptOne[lang], invWorktreeKeptMany[lang]
	}
	switch {
	case one != "" && status.files == 1:
		text = fmt.Sprintf(one, label)
	case many != "" && status.files > 1:
		text = fmt.Sprintf(many, label, status.files)
	}
	if remove && status.known && status.branch != "" {
		if keepBranch {
			return text + invBranchStays[lang]
		}
		return text + invBranchMerged[lang]
	}
	return text
}

// archiveSession archives a session outright when nothing is in flight, and asks
// first otherwise, or when the host cannot confirm it, since archiving stops the work.
func (a *App) archiveSession(sess client.Session) {
	if a.sessionStoppingPeek(sess.Key()) {
		return
	}
	inv := a.sessionInventory(sess)
	if !inv.stopsWork() && !inv.unknown {
		a.placeSession(sess.Key(), "archived")
		return
	}
	a.archiveConfirm.Set(&sess)
}
