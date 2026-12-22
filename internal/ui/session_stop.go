package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
)

// stopTimeout bounds how long a confirmed stop waits for the turns of a session
// tree to end: the Engine force-cancels a wedged provider after 8 seconds.
var stopTimeout = 12 * time.Second

// sendSettleTimeout bounds the wait for a queued message that is already leaving
// when the user confirms; its turn would outlive a cancel sent before it lands.
var sendSettleTimeout = 15 * time.Second

var (
	errSendInFlight = errors.New("queued message still sending")
	errStopTimedOut = errors.New("turns did not stop")
)

// heldQueues are the composer queues cleared while a session tree's work stops,
// kept so a failed stop can put them back.
type heldQueues map[client.SessionKey][]queuedMessage

// stopSessionWork stops the turns in flight across targets, as the user confirmed,
// then calls done on the UI thread: with nil once the Engine reports the tree idle
// (or, for a delete, once the Engine's own busy gate lets the deletion through),
// otherwise with the error that stopped it. Until then the targets are marked
// stopping, so nothing new is sent for them. A failed stop lifts the marks itself;
// a successful one leaves them to done, which lifts them once its own part is over. A message already leaving any of
// them is waited for first, with its queue untouched: the send takes its message
// out of the queue when the Engine takes it, or leaves it there when not, so the
// queues are cleared only afterwards and hold back what was not delivered. A turn
// one of those sends started is cancelled whether or not its running state has
// reached the list yet. On failure the queues go back, held, so nothing sends
// on its own.
func (a *App) stopSessionWork(targets []client.Session, verify bool, proceed func(ctx context.Context) error, done func(err error, held heldQueues)) {
	keys := make([]client.SessionKey, 0, len(targets))
	for _, sess := range targets {
		keys = append(keys, sess.Key())
	}
	a.setStopping(keys, true)
	finish := func(err error, held heldQueues) {
		if err != nil {
			a.setStopping(keys, false)
			for key, q := range held {
				a.compose.setQueue(key, q)
			}
		}
		done(err, held)
	}
	// settling names the sessions a send was leaving when the stop began; the turn
	// it starts is the Engine's to cancel, so the list's lag does not matter.
	var settling []client.SessionKey
	deadline := time.Now().Add(sendSettleTimeout)
	var start func()
	start = func() {
		if sending := firstSending(&a.compose, keys); sending != nil {
			if !slices.Contains(settling, *sending) {
				settling = append(settling, *sending)
			}
			if a.ctx != nil && time.Now().Before(deadline) {
				a.ctx.After(150*time.Millisecond, start)
				return
			}
			finish(errSendInFlight, nil)
			return
		}
		held := heldQueues{}
		for _, key := range keys {
			held[key] = a.compose.queues[key]
			a.compose.setQueue(key, nil)
		}
		toCancel := slices.DeleteFunc(slices.Clone(targets), func(sess client.Session) bool { return !a.workToStop(sess, settling) })
		if len(toCancel) == 0 {
			// Nothing to cancel: go straight on, without a round trip through the UI thread.
			finish(nil, held)
			return
		}
		a.runAsync(func() func() {
			ctx, cancel := context.WithTimeout(context.Background(), stopTimeout)
			defer cancel()
			err := a.cancelTurns(ctx, toCancel)
			if err == nil && verify {
				err = waitSessionsIdle(ctx, a.client, targets)
			}
			if err == nil && proceed != nil {
				err = proceed(ctx)
			}
			return func() { finish(err, held) }
		})
	}
	start()
}

// sessionKeys lists the keys of sessions.
func sessionKeys(sessions []client.Session) []client.SessionKey {
	keys := make([]client.SessionKey, 0, len(sessions))
	for _, sess := range sessions {
		keys = append(keys, sess.Key())
	}
	return keys
}

// firstSending returns the first of keys with a message the Engine has not taken yet.
func firstSending(c *composerState, keys []client.SessionKey) *client.SessionKey {
	for _, key := range keys {
		if c.isSending(key) {
			return &key
		}
	}
	return nil
}

// workToStop reports whether sess has work the stop must end: a turn the list
// shows, or one the send it waited for started. The list is read live, since the
// dialog it followed may have been open a while.
func (a *App) workToStop(sess client.Session, settling []client.SessionKey) bool {
	if live, ok := a.sessionSnapshot(sess.Key()); ok {
		sess = live
	}
	return sidebarBusy(sess, 0) || slices.Contains(settling, sess.Key())
}

// cancelTurns cancels the turn of every target. The root's cancel only stops the
// subagents of its own turn, so each running subagent and side chat is cancelled
// on its own. A session the Engine has no turn for is not an error: nothing there
// is left to stop.
func (a *App) cancelTurns(ctx context.Context, targets []client.Session) error {
	var wg sync.WaitGroup
	errs := make([]error, len(targets))
	for i, sess := range targets {
		wg.Add(1)
		go func(i int, key client.SessionKey) {
			defer wg.Done()
			errs[i] = a.client.CancelTurn(ctx, key)
		}(i, sess.Key())
	}
	wg.Wait()
	errs = slices.DeleteFunc(errs, func(err error) bool { return err == nil || errors.Is(err, client.ErrSessionNotFound) })
	return errors.Join(errs...)
}

// waitSessionsIdle polls the directory until no target has a turn in flight.
func waitSessionsIdle(ctx context.Context, c client.Client, targets []client.Session) error {
	deadline := time.Now().Add(stopTimeout)
	for {
		live := map[string]client.Session{}
		for _, sess := range c.Sessions(targets[0].HostID, "") {
			live[sess.ID] = sess
		}
		busy := false
		for _, target := range targets {
			if sess, ok := live[target.ID]; ok && sidebarBusy(sess, 0) {
				busy = true
				break
			}
		}
		if !busy {
			return nil
		}
		if !time.Now().Before(deadline) {
			return errStopTimedOut
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// stopFailureText says what kept a confirmed delete or archive from happening.
func stopFailureText(err error, kind sessionActionKind, lang Lang) string {
	lead := invStopFailedDelete[lang]
	if kind == sessionArchive {
		lead = invStopFailedArchive[lang]
	}
	cause := ""
	switch {
	case errors.Is(err, errSendInFlight):
		cause = invStopCauseSending[lang]
	case errors.Is(err, errStopTimedOut), errors.Is(err, context.DeadlineExceeded):
		cause = invStopCauseTimedOut[lang]
	case errors.Is(err, client.ErrSessionTreeChanged), errors.Is(err, client.ErrWorktreeNotInTree):
		// The work was stopped; the Engine refused the delete itself.
		lead, cause = invDeleteRefused[lang], invStopCauseChanged[lang]
	case err != nil:
		cause = formatClientErr(stringsFor(lang), err)
	}
	if cause == "" {
		return lead
	}
	return fmt.Sprintf("%s %s", lead, cause)
}

// archiveStopping archives a session its confirmation described. Its queued
// messages go and the Engine cancels the turn and every running subagent with it;
// the session moves to Archived once the Engine reports them stopped, so the
// archive never covers work that outlives it. Unarchiving brings none of it back.
func (a *App) archiveStopping(sess client.Session) {
	key := sess.Key()
	if a.hostByIDPeek(key.HostID).ConnState != client.ConnConnected {
		// Nothing can be stopped while the host is away; the placement is kept for
		// when it returns, and work still running shows in the list until it ends.
		a.placeSession(key, "archived")
		return
	}
	if live, ok := a.sessionSnapshot(key); ok {
		sess = live
	}
	// The turn may have ended while the dialog was open; one may also be starting
	// from a message still leaving, which the stop waits for either way.
	targets := []client.Session{sess}
	for _, child := range a.sessionsByH.Peek()[key.HostID] {
		if child.ParentSessionID == sess.ID && isSubagentActive(child.State) {
			targets = append(targets, child)
		}
	}
	a.stopSessionWork(targets, true, nil, func(err error, _ heldQueues) {
		if err != nil {
			a.notifyToast(stopFailureText(err, sessionArchive, a.lang.Peek()), "error")
			return
		}
		a.setStopping(sessionKeys(targets), false)
		a.placeSession(key, "archived")
	})
}

// deleteSessionTree stops the work the confirmation listed, then deletes the tree
// and handles its worktrees as chosen. The tree is marked deleting from the start,
// so its rows wait and its events are held whether the stop takes a moment or fails.
func (a *App) deleteSessionTree(root client.Session, tree []client.Session, worktreePath string, worktree protocol.WorktreeDisposition) {
	key := root.Key()
	if worktree != protocol.WorktreeBySettings && !a.worktreeChoiceSupported(key.HostID) {
		// An Engine that takes no choice would delete by its cleanup settings and
		// say nothing; nothing is stopped or deleted for it.
		a.notifyToast(stopFailureText(client.ErrWorktreeChoiceUnsupported, sessionDelete, a.lang.Peek()), "error")
		return
	}
	if !slices.ContainsFunc(tree, func(sess client.Session) bool { return sess.Key() == key }) {
		tree = append([]client.Session{root}, tree...)
	}
	if len(tree) == 1 {
		// The Engine could not list the tree; the directory still knows the subagents.
		sessions := a.sessionsByH.Peek()[key.HostID]
		for deleted := range sessionDeletionTree(key, sessions) {
			if child, ok := findSessionInList(sessions, deleted.SessionID); ok && deleted != key {
				tree = append(tree, child)
			}
		}
	}
	d, ok := a.beginSessionDeletion(key, tree)
	if !ok {
		return
	}
	a.stopSessionWork(tree, false, nil, func(err error, held heldQueues) {
		if err != nil {
			a.endSessionDeletion(d)
			a.notifyToast(stopFailureText(err, sessionDelete, a.lang.Peek()), "error")
			return
		}
		a.performSessionDeletion(d, worktreePath, worktree, held, a.reportWorktreeRemovals)
	})
}

// reportWorktreeRemovals tells what became of the worktree a deletion was asked
// about and of the tree's other worktrees, as the Engine carried it out before
// answering.
func (a *App) reportWorktreeRemovals(result protocol.SessionDeleteResult) {
	removals := result.OtherWorktrees
	if result.Worktree != nil {
		removals = append([]protocol.WorktreeRemoval{*result.Worktree}, removals...)
	}
	for _, r := range removals {
		name := worktreeName(r.Path)
		var msg, kind string
		switch {
		case r.Error != "":
			msg, kind = fmt.Sprintf(invWorktreeRemovalFailed[a.lang.Peek()], name, r.Error), "error"
		case r.Skipped == protocol.WorktreeSkipShared:
			msg, kind = fmt.Sprintf(invWorktreeKeptShared[a.lang.Peek()], name), "info"
		case r.Skipped == protocol.WorktreeSkipPinned:
			msg, kind = fmt.Sprintf(invWorktreeKeptPinned[a.lang.Peek()], name), "info"
		case r.Skipped != "":
			continue
		case r.Kept:
			msg, kind = fmt.Sprintf(invWorktreeKeptChoice[a.lang.Peek()], name), "info"
		case r.Removed && r.BranchDeleted:
			msg, kind = fmt.Sprintf(invWorktreeRemovedWithBranch[a.lang.Peek()], name, r.Branch), "success"
		case r.Removed:
			msg, kind = fmt.Sprintf(invWorktreeRemoved[a.lang.Peek()], name), "success"
		default:
			continue
		}
		a.notifyToast(msg, kind)
	}
}
