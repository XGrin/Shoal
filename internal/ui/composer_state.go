package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
	"github.com/google/uuid"
)

type sessionCreationTarget struct {
	hostID, workspaceID string
	location            client.SessionLocation
	generation          uint64
}

type composerDraftSnapshot struct {
	githubURL string
	text      string
	files     []protocol.Attachment
	chats     []chatMention
}

func (a *App) creatingDraftSession() bool {
	a.creatingRevision.Get()
	if a.activeKey.Get().SessionID != "" {
		return false
	}
	hostID, workspaceID, location := a.activeHost.Get(), a.draftWorkspaceID.Get(), a.draftLocation.Get()
	return a.creatingSessions[sessionCreationTarget{hostID, workspaceID, location, a.draftGeneration}]
}

func (a *App) composerDraftSnapshot() composerDraftSnapshot {
	url := a.compose.pendingGitHub[a.activeKey.Peek()]
	if d := a.historyDraft; d != nil && d.githubURL != "" {
		url = d.githubURL
	}
	if url != "" {
		// Editing the issue number can leave the original URL as a prefix.
		if _, tail, found := strings.Cut(a.draft.Peek(), url); !found || (tail != "" && tail[0] >= '0' && tail[0] <= '9') {
			url = ""
		}
	}
	return composerDraftSnapshot{
		githubURL: url,
		text:      a.draft.Peek(),
		files:     slices.Clone(a.compose.files.Peek()),
		chats:     slices.Clone(a.compose.chats.Peek()),
	}
}

func (s composerDraftSnapshot) matches(a *App) bool {
	return s.matchesContent(a.draft.Peek(), a.compose.files.Peek(), a.compose.chats.Peek())
}

func (s composerDraftSnapshot) matchesContent(text string, files []protocol.Attachment, chats []chatMention) bool {
	return text == s.text && slices.Equal(chats, s.chats) && slices.EqualFunc(files, s.files, func(x, y protocol.Attachment) bool {
		return x.Name == y.Name && x.MIME == y.MIME && bytes.Equal(x.Data, y.Data)
	})
}

func (s composerDraftSnapshot) restore(a *App) {
	a.draft.Set(s.text)
	a.compose.files.Set(slices.Clone(s.files))
	a.compose.chats.Set(slices.Clone(s.chats))
}

func (a *App) messageSending(key client.SessionKey) bool {
	a.compose.revision.Get()
	return a.compose.isSending(key)
}

func (a *App) dispatchMessage(key client.SessionKey, text, githubURL string, opts client.SendOptions, done func(error)) bool {
	if a.compose.isSending(key) {
		return false
	}
	if opts.RequestID == "" {
		opts.RequestID = a.compose.requestID(key, text, opts)
	}
	requestID := opts.RequestID
	a.compose.sending[key] = requestID
	a.compose.revision.Set(a.compose.revision.Peek() + 1)
	if key == a.activeKey.Peek() {
		a.pendingRiseKey = key
		a.pendingRisePrevUserID = a.lastUserRowIDPeek()
	}
	var armedLane *App
	if a.lane == nil {
		if lane := a.visibleLane; lane != nil && key == lane.activeKey.Peek() {
			armedLane = lane
			lane.pendingRiseKey = key
			lane.pendingRisePrevUserID = lane.lastUserRowIDPeek()
		}
	}
	finish := func(err error) {
		if a.compose.sending[key] == requestID {
			delete(a.compose.sending, key)
			a.compose.revision.Set(a.compose.revision.Peek() + 1)
		}
		a.compose.finishRequest(key, requestID, err)
		if err != nil {
			if a.pendingRiseKey == key {
				a.pendingRiseKey = client.SessionKey{}
				a.pendingRisePrevUserID = ""
			}
			if armedLane != nil && armedLane.pendingRiseKey == key {
				armedLane.pendingRiseKey = client.SessionKey{}
				armedLane.pendingRisePrevUserID = ""
			}
		} else if slices.Contains(a.sidebarPrefs.Peek().Archived, key) {
			a.placeSession(key, "")
		}
		if done != nil {
			done(err)
		}
	}
	send := func() bool {
		delete(a.compose.pendingGitHub, key)
		if sender, ok := a.client.(client.AsyncMessageSender); ok && a.ctx != nil {
			sender.SendMessageAsync(context.Background(), key, text, opts, func(err error) {
				a.postUI(func() { finish(err) })
			})
			return true
		}
		err := a.client.SendMessage(context.Background(), key, text, opts)
		finish(err)
		return err == nil
	}
	if githubURL == "" {
		return send()
	}
	// Keep the association across retries after the draft becomes a session.
	a.compose.pendingGitHub[key] = githubURL
	link := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return a.changeGitHubLink(ctx, key, protocol.LinkChange{URL: githubURL})
	}
	if a.ctx == nil {
		if err := link(); err != nil {
			finish(err)
			return false
		}
		return send()
	}
	go func() {
		err := link()
		a.postUI(func() {
			if err != nil {
				finish(err)
				return
			}
			send()
		})
	}()
	return true
}

func (a *App) sendMessage() {
	if a.creatingDraftSession() {
		return
	}
	if a.composerEl != nil && a.composerEl.Valid() && a.composerEl.Composing() {
		return
	}
	draft := a.draft.Peek()
	files := a.compose.files.Peek()
	chats := a.compose.chats.Peek()
	text := strings.TrimSpace(draft)
	if len(files) == 0 && (text == "" || a.runComposerCommand(text)) {
		return
	}
	if a.chatTargetHostPeek().ConnState != client.ConnConnected {
		return
	}
	if a.activeSessionProjectRemovedPeek() {
		a.notifyToast(projRemovedSendToast[a.lang.Peek()], "error")
		return
	}
	key := a.activeKey.Peek()
	if a.compose.isSending(key) {
		state := a.activeSess.Peek().State
		if key.SessionID == "" || (state != client.SessionRunning && state != client.SessionWaitingApproval) {
			return
		}
	}
	if key.SessionID != "" {
		a.commitActiveSessionForInteraction()
		st := a.activeSess.Peek().State
		if st == client.SessionRunning || st == client.SessionWaitingApproval {
			if a.steerMessage(key, draft, chats) {
				return
			}
			// A cancel already in flight keeps the new message waiting for the boundary it brings.
			if a.compose.waiting[key] == queueHeld {
				a.compose.setWaiting(key, queueAfterTurn)
			}
			a.client.SaveDraft(key, "")
			a.compose.setQueue(key, append(slices.Clone(a.compose.queues[key]), queuedMessage{
				id:    a.compose.nextQueueID(),
				chats: chats,
				text:  draft,
				opts:  a.composerSendOptions(key.HostID),
			}))
			a.draft.Set("")
			a.compose.chats.Set(nil)
			a.compose.files.Set(nil)
			return
		}
	}
	if key.SessionID != "" && a.askProjectTrust(key.HostID, protocol.ProjectTrustCheckParams{SessionID: key.SessionID, Provider: protocol.Provider(a.provider.Peek())}) {
		return
	}
	snapshot := a.composerDraftSnapshot()
	if key.SessionID == "" {
		if a.preparingLocation.Peek() {
			return
		}
		hostID := a.activeHost.Peek()
		wsID := a.draftWorkspaceID.Peek()
		location := a.draftLocation.Peek()
		if a.lane != nil {
			if hostID != a.lane.panel.host {
				a.setClientErr(client.ErrHostNotFound)
				return
			}
			location.SideParentSessionID = a.lane.parent
		}
		if wsID != "" && !slices.ContainsFunc(a.workspacesByH.Peek()[hostID], func(w client.Workspace) bool { return w.ID == wsID }) {
			a.setClientErr(client.ErrWorkspaceRequired)
			return
		}
		if wsID == "" && !location.NoProject {
			if wss := a.workspacesByH.Peek()[hostID]; len(wss) > 0 {
				wsID = wss[0].ID
			}
		}
		if hostID == "" || (wsID == "" && !location.NoProject) {
			a.openProjectPicker(hostID, true, false)
			return
		}
		a.syncDefaultProviderForHost(a.hostByIDPeek(hostID))
		provider, model := client.Provider(a.provider.Peek()), a.model.Peek()
		if a.askProjectTrust(hostID, protocol.ProjectTrustCheckParams{WorkspaceID: wsID, WorktreePath: location.WorktreePath, Provider: protocol.Provider(provider)}) {
			return
		}
		permission, effort := a.permission.Peek(), a.reasoningEffort.Peek()
		if manager, ok := a.client.(client.SessionLocationManager); ok && location != (client.SessionLocation{}) && (a.lane != nil || location.NewWorktree || location.WorktreeBase != "") {
			a.sendAtLocation(manager, hostID, wsID, snapshot, location)
			return
		}
		if asyncCreator, ok := a.client.(client.AsyncSessionCreator); ok && a.ctx != nil {
			opts := a.composerSendOptions(hostID)
			text, opts := prepareChats(hostID, draft, chats, opts)
			a.createAndSendMessage(asyncCreator, hostID, wsID, provider, model, location, client.PermissionMode(permission), opts, text, snapshot, a.draftGeneration)
			return
		}
		var sess client.Session
		var err error
		if manager, ok := a.client.(client.SessionLocationManager); ok && location != (client.SessionLocation{}) {
			if a.lane != nil || location.NewWorktree || location.WorktreeBase != "" {
				a.sendAtLocation(manager, hostID, wsID, snapshot, location)
				return
			}
			sess, err = manager.CreateSessionAt(context.Background(), hostID, wsID, provider, model, location)
		} else {
			sess, err = a.client.CreateSession(context.Background(), hostID, wsID, provider, model)
		}
		if err != nil {
			a.setClientErr(err)
			return
		}
		a.refreshDirectory()
		a.replaceDraft(sess.Key())
		a.compose.chats.Set(chats)
		a.compose.files.Set(files)
		a.draft.Set(draft)
		a.permission.Set(permission)
		a.reasoningEffort.Set(effort)
		key = sess.Key()
	}
	text, opts := prepareChats(key.HostID, draft, chats, a.composerSendOptions(key.HostID))
	a.sendPreparedWithSnapshot(key, text, opts, snapshot)
}
func (a *App) createAndSendMessage(asyncCreator client.AsyncSessionCreator, hostID, workspaceID string, provider client.Provider, model string, location client.SessionLocation, permission client.PermissionMode, opts client.SendOptions, text string, snapshot composerDraftSnapshot, draftGeneration uint64) {
	target := sessionCreationTarget{hostID, workspaceID, location, draftGeneration}
	if a.creatingSessions[target] {
		return
	}
	a.creatingSessions[target] = true
	a.creatingRevision.Set(a.creatingRevision.Peek() + 1)
	done := func(sess client.Session, items []client.Item, diffs []client.DiffFile, err error) {
		a.postUI(func() {
			delete(a.creatingSessions, target)
			a.creatingRevision.Set(a.creatingRevision.Peek() + 1)
			if err != nil && sess.ID == "" {
				a.setClientErr(err)
				return
			}
			a.refreshDirectory()
			stillDraftTarget := a.draftGeneration == draftGeneration && a.activeKey.Peek().SessionID == "" &&
				a.activeHost.Peek() == hostID &&
				a.draftWorkspaceID.Peek() == workspaceID &&
				a.draftLocation.Peek() == location
			if stillDraftTarget {
				latest := a.composerDraftSnapshot()
				selectedProvider, selectedModel := a.provider.Peek(), a.model.Peek()
				selectedPermission, selectedEffort := a.permission.Peek(), a.reasoningEffort.Peek()
				a.replaceDraftWithSnapshot(sess.Key(), sess, items, diffs)
				latest.restore(a)
				a.provider.Set(selectedProvider)
				a.model.Set(selectedModel)
				a.permission.Set(selectedPermission)
				a.reasoningEffort.Set(selectedEffort)
				opts.PermissionMode = a.resolveComposerPermission(a.chatTargetHostPeek(), opts.Provider, a.activeSess.Peek(), permission)
			}
			if a.activeKey.Peek() != sess.Key() {
				a.client.SaveDraft(sess.Key(), snapshot.text)
				a.compose.savedChats[sess.Key()] = slices.Clone(snapshot.chats)
				a.compose.saved[sess.Key()] = slices.Clone(snapshot.files)
			}
			if err != nil {
				a.setClientErr(err)
				return
			}
			a.sendPreparedWithSnapshot(sess.Key(), text, opts, snapshot)
		})
	}
	if location != (client.SessionLocation{}) {
		asyncCreator.CreateSessionAtAsync(context.Background(), hostID, workspaceID, provider, model, location, done)
		return
	}
	asyncCreator.CreateSessionAsync(context.Background(), hostID, workspaceID, provider, model, done)
}

func (a *App) sendPrepared(key client.SessionKey, text string, opts client.SendOptions) bool {
	return a.sendPreparedWithSnapshot(key, text, opts, a.composerDraftSnapshot())
}

func (a *App) sendPreparedWithSnapshot(key client.SessionKey, text string, opts client.SendOptions, snapshot composerDraftSnapshot) bool {
	// The UI owns draft cleanup so edits made during the RPC remain intact.
	opts.PreserveDraft = true
	return a.dispatchMessage(key, text, snapshot.githubURL, opts, func(err error) {
		if err != nil {
			a.setClientErr(err)
			return
		}
		if a.activeKey.Peek() != key {
			if snapshot.matchesContent(snapshot.text, a.compose.saved[key], a.compose.savedChats[key]) &&
				a.client.ClearDraftIfMatch(key, snapshot.text) {
				delete(a.compose.savedChats, key)
				delete(a.compose.saved, key)
			}
			return
		}
		a.bannerErr.Set("")
		if snapshot.matches(a) {
			a.client.ClearDraftIfMatch(key, snapshot.text)
			a.draft.Set("")
			a.compose.chats.Set(nil)
			a.compose.files.Set(nil)
		}
		a.unseenSinceScroll.Set(0)
	})
}

func (a *App) composerSendOptions(hostID string) client.SendOptions {
	host := a.hostByIDPeek(hostID)
	prov := client.Provider(a.provider.Peek())
	perm := a.resolveComposerPermission(host, prov, a.activeSess.Peek(), client.PermissionMode(a.permission.Peek()))
	opts := client.SendOptions{
		Attachments:    a.compose.files.Peek(),
		Provider:       prov,
		Model:          a.model.Peek(),
		PermissionMode: perm,
	}
	if slices.ContainsFunc(opts.Attachments, isPicture) {
		files := opts.Attachments
		opts.OnStarted = func(key client.SessionKey, turn string) {
			a.pictureStore.SaveAsync(host.EngineID, key, turn, files, func(error) {
				a.postUI(func() {
					a.notifyToast([2]string{"图片已发送，本机保存失败", "Image sent but could not be saved locally"}[a.lang.Peek()], "error")
				})
			})
			a.postUI(func() { a.compose.rememberPictures(host.EngineID, key, turn, files) })
		}
	}
	if a.modelSupportsEffort(host, opts.Provider, opts.Model) {
		levels := a.effortLevelsFor(host, opts.Provider, opts.Model)
		opts.ReasoningEffort = effortValueAt(levels, a.reasoningEffort.Peek())
	}
	return opts
}

func (a *App) sendAtLocation(manager client.SessionLocationManager, hostID, workspaceID string, snapshot composerDraftSnapshot, location client.SessionLocation) {
	draft := snapshot.text
	if a.lane == nil {
		a.pendingRestore = client.SessionKey{}
	}
	chats, files := snapshot.chats, snapshot.files
	text, opts := prepareChats(hostID, draft, chats, a.composerSendOptions(hostID))
	a.preparingLocation.Set(true)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		sess, err := manager.CreateSessionAt(ctx, hostID, workspaceID, opts.Provider, opts.Model, location)
		if a.lane != nil {
			a.postUI(func() {
				a.preparingLocation.Set(false)
				if err != nil {
					a.setClientErr(err)
					return
				}
				a.lane.created(a, sess, draft, chats, files, text, opts)
			})
			return
		}
		linkFailed := false
		if err == nil {
			if snapshot.githubURL != "" {
				err = a.changeGitHubLink(ctx, sess.Key(), protocol.LinkChange{URL: snapshot.githubURL})
				linkFailed = err != nil
			}
			if err == nil {
				err = a.client.SendMessage(ctx, sess.Key(), text, opts)
			}
			if err != nil {
				a.client.SaveDraft(sess.Key(), draft)
			}
		}
		a.postUI(func() {
			a.preparingLocation.Set(false)
			if linkFailed {
				a.compose.pendingGitHub[sess.Key()] = snapshot.githubURL
			}
			if err != nil && sess.ID != "" {
				a.compose.savedChats[sess.Key()] = chats
				a.compose.saved[sess.Key()] = files
			}
			a.refreshDirectory()
			if sess.ID != "" &&
				a.activeKey.Peek().SessionID == "" && a.activeHost.Peek() == hostID &&
				myui.Untrack(a.currentWorkspace).ID == workspaceID && a.draftLocation.Peek() == location && a.draft.Peek() == draft {
				a.replaceDraft(sess.Key())
			}
			if err != nil {
				a.setClientErr(err)
			}
		})
	}()
}

var (
	steerUnsupportedToast = [2]string{"当前智能体不支持运行中引导，已排队，回合结束后发送", "This agent can't be steered mid-turn; queued for after the turn"}
	queuedAfterTurnToast  = [2]string{"已排队，当前回合结束后发送", "Queued; it goes out after the current turn"}
	steerUnconfirmedToast = [2]string{"引导消息已记录，但无法确认智能体是否收到", "Steering message recorded; whether the agent took it is unconfirmed"}
	steerLostToast        = [2]string{"无法确认引导消息是否送达，已放回输入框", "Could not confirm the steering message arrived; it is back in the composer"}
)

// steerSend reports whether a draft for sess goes into its running turn: the agent takes
// steering messages, the draft carries no attachment (which needs a turn of its own), no
// prompt is in flight, and no "Send now" cancel is on its way to end the turn.
func (a *App) steerSend(sess client.Session) bool {
	key := sess.Key()
	a.compose.revision.Get()
	return a.hostByIDPeek(key.HostID).Capability(sess.Provider).Steer &&
		len(a.compose.files.Get()) == 0 && !a.compose.isSending(key) && a.compose.waiting[key] != queueInterrupting
}

// steerMessage sends a draft straight into the running turn when steerSend says so, and
// reports whether it took the draft. Otherwise the caller queues the message as before.
func (a *App) steerMessage(key client.SessionKey, draft string, chats []chatMention) bool {
	sess := a.activeSess.Peek()
	if !a.hostByIDPeek(key.HostID).Capability(sess.Provider).Steer {
		a.notifyToast(steerUnsupportedToast[a.lang.Peek()], "info")
		return false
	}
	if !a.steerSend(sess) {
		a.notifyToast(queuedAfterTurnToast[a.lang.Peek()], "info")
		return false
	}
	text, opts := prepareChats(key.HostID, draft, chats, a.composerSendOptions(key.HostID))
	a.client.SaveDraft(key, "")
	a.draft.Set("")
	a.compose.chats.Set(nil)
	a.compose.files.Set(nil)
	a.runAsync(func() func() {
		err := a.steer(key, sess.ActiveTurnID, text, "steer-"+uuid.NewString())
		if err == nil {
			return nil
		}
		return func() {
			switch {
			case errors.Is(err, client.ErrSteerPending):
				// The transcript already shows the pending item the client added.
				a.notifyToast(steerUnconfirmedToast[a.lang.Peek()], "info")
			case errors.Is(err, client.ErrSteerUndelivered):
				a.queueUnsteered(key, draft, chats, opts)
			default:
				a.restoreUnsteered(key, draft, chats, opts)
			}
		}
	})
	return true
}

// steer delivers a steering message once, and reports how it ended: the message was not
// delivered, it is pending, or the Engine's answer was lost. An answer lost on the way is
// asked for again under the same request ID, which the Engine replays or takes as the one
// delivery of the message. Only an Engine answer settles a lost one: when the Engine cannot
// even be asked again, whether it has the message from the first request stays open, and
// that is reported rather than turned into "not delivered", which would have the message
// sent twice.
func (a *App) steer(key client.SessionKey, turnID, text, requestID string) error {
	err := a.client.SteerTurn(context.Background(), key, turnID, text, requestID)
	switch {
	case err == nil, errors.Is(err, client.ErrSteerUndelivered), errors.Is(err, client.ErrSteerPending):
		return err
	case errors.Is(err, client.ErrSteerNotSent):
		// Nothing left the client, so the message certainly did not reach the agent.
		return fmt.Errorf("%w: %w", client.ErrSteerUndelivered, err)
	}
	return a.client.SteerTurn(context.Background(), key, turnID, text, requestID)
}

// restoreUnsteered puts a steering message whose fate the Engine could not report back into
// the draft it came from, with the options it was sent with: queueing it would send it again,
// which duplicates it when the agent did take it. A message the user has since started is not
// overwritten, so the steering message is queued after all, with those same options rather
// than whatever the composer holds now.
func (a *App) restoreUnsteered(key client.SessionKey, draft string, chats []chatMention, opts client.SendOptions) {
	a.notifyToast(steerLostToast[a.lang.Peek()], "error")
	if a.draft.Peek() != "" || len(a.compose.files.Peek()) > 0 {
		a.queueUnsteered(key, draft, chats, opts)
		return
	}
	a.draft.Set(draft)
	a.compose.chats.Set(chats)
	a.client.SaveDraft(key, draft)
}

// queueUnsteered keeps a message the running turn did not take, for the turn that follows it.
func (a *App) queueUnsteered(key client.SessionKey, draft string, chats []chatMention, opts client.SendOptions) {
	a.compose.setQueue(key, append(slices.Clone(a.compose.queues[key]), queuedMessage{
		id: a.compose.nextQueueID(), chats: chats, text: draft, opts: opts,
	}))
	a.notifyToast(queuedAfterTurnToast[a.lang.Peek()], "info")
	if a.compose.waiting[key] == queueHeld {
		a.compose.setWaiting(key, queueAfterTurn)
	}
	if sess, ok := a.sessionSnapshot(key); ok {
		a.advanceQueue(sess)
	}
}

func (a *App) cancelTurn() {
	key := a.activeKey.Peek()
	if key.SessionID == "" {
		return
	}
	a.commitActiveSessionForInteraction()
	a.runAsync(func() func() {
		err := a.client.CancelTurn(context.Background(), key)
		if err == nil {
			return nil
		}
		return func() {
			// Without a cancel the queue follows the turn's natural end again.
			if a.compose.waiting[key] == queueInterrupting {
				a.compose.setWaiting(key, queueAfterTurn)
			}
			if a.activeKey.Peek() == key {
				a.setClientErr(err)
			}
		}
	})
}

func (a *App) resolveApproval(approvalID string, approve bool) {
	key := a.activeKey.Peek()
	if key.SessionID == "" {
		return
	}
	a.commitActiveSessionForInteraction()
	if err := a.client.ResolveApproval(context.Background(), key, approvalID, approve); err != nil {
		a.setClientErr(err)
		return
	}
	a.bannerErr.Set("")
}
