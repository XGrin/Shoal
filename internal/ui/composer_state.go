package ui

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
)

// sessionCreationTarget identifies a draft creation in progress by the page it was sent
// from and the target it was sent to, so re-entering that very draft shows it still creating
// while an independent draft on the same target submits.
type sessionCreationTarget struct {
	hostID, workspaceID string
	location            client.SessionLocation
	draft               *homeDraft
}

type composerDraftSnapshot struct {
	githubURL   string
	githubLinks []string
	text        string
	files       []protocol.Attachment
	filePaths   []string
	chats       []chatMention
	githubRefs  []githubMention
	quotes      []quoteItem
	// draft is the new-session page the content came from, nil for a session's composer.
	draft *homeDraft
}

func (a *App) creatingDraftSession() bool {
	a.creatingRevision.Get()
	if a.activeKey.Get().SessionID != "" || a.historyDraft == nil {
		return false
	}
	hostID, workspaceID, location := a.draftTarget()
	return a.creatingSessions[sessionCreationTarget{hostID, workspaceID, location, a.historyDraft}]
}

func (a *App) composerDraftSnapshot() composerDraftSnapshot {
	url := a.compose.pendingGitHub[a.activeKey.Peek()]
	draftText := a.draft.Peek()
	var from *homeDraft
	var extraLinks []string
	if a.activeKey.Peek().SessionID == "" {
		// The page's navigation object identifies this draft once the user moves on.
		if a.historyDraft == nil {
			a.historyDraft = &homeDraft{}
		}
		from = a.historyDraft
		url = from.githubURL
		for _, l := range from.githubLinks {
			if l.url == "" || l.url == url || slices.Contains(extraLinks, l.url) {
				continue
			}
			if draftContainsGitHubToken(draftText, l.token) {
				extraLinks = append(extraLinks, l.url)
			}
		}
	}
	if url != "" {
		// Editing the issue number can leave the original URL as a prefix.
		if _, tail, found := strings.Cut(draftText, url); !found || (tail != "" && tail[0] >= '0' && tail[0] <= '9') {
			url = ""
		}
	}
	return composerDraftSnapshot{
		githubURL:   url,
		githubLinks: extraLinks,
		text:        draftText,
		files:       slices.Clone(a.compose.files.Peek()),
		filePaths:   a.compose.currentFilePaths(),
		chats:       slices.Clone(a.compose.chats.Peek()),
		githubRefs:  slices.Clone(a.compose.githubRefs.Peek()),
		quotes:      slices.Clone(a.compose.quotes.Peek()),
		draft:       from,
	}
}

func draftContainsGitHubToken(draft, token string) bool {
	if token == "" || draft == "" {
		return false
	}
	off := 0
	for off < len(draft) {
		idx := strings.Index(draft[off:], token)
		if idx < 0 {
			return false
		}
		lo := off + idx
		hi := lo + len(token)
		leftOK := lo == 0 || draft[lo-1] == ' ' || draft[lo-1] == '\t' || draft[lo-1] == '\n' || draft[lo-1] == '(' || draft[lo-1] == '[' || draft[lo-1] == '{' || draft[lo-1] == '>'
		rightOK := hi == len(draft) || draft[hi] < '0' || draft[hi] > '9'
		if leftOK && rightOK && !inCodeFence(draft[:lo]) {
			return true
		}
		off = lo + 1
	}
	return false
}

func (s composerDraftSnapshot) matches(a *App) bool {
	return s.matchesContent(a.draft.Peek(), a.compose.files.Peek(), a.compose.chats.Peek(), a.compose.githubRefs.Peek(), a.compose.quotes.Peek())
}

func (s composerDraftSnapshot) matchesContent(text string, files []protocol.Attachment, chats []chatMention, githubRefs []githubMention, quotes []quoteItem) bool {
	return text == s.text && slices.Equal(chats, s.chats) && slices.Equal(githubRefs, s.githubRefs) && slices.Equal(quotes, s.quotes) && slices.EqualFunc(files, s.files, func(x, y protocol.Attachment) bool {
		return x.Name == y.Name && x.MIME == y.MIME && bytes.Equal(x.Data, y.Data)
	})
}

func (s composerDraftSnapshot) restore(a *App) {
	a.draft.Set(s.text)
	a.compose.setFiles(slices.Clone(s.files), slices.Clone(s.filePaths))
	a.compose.chats.Set(slices.Clone(s.chats))
	a.compose.setGitHubRefsForDraft(s.text, slices.Clone(s.githubRefs))
	a.compose.setQuotes(slices.Clone(s.quotes))
}

func (a *App) saveSessionDraft(key client.SessionKey, text string) {
	if key.SessionID == "" {
		return
	}
	a.client.SaveDraft(key, text)
	a.compose.setSavedText(key, text)
}

func (a *App) clearSessionDraftIfMatch(key client.SessionKey, expected string) bool {
	if !a.client.ClearDraftIfMatch(key, expected) {
		return false
	}
	a.compose.setSavedText(key, "")
	return true
}

// hasDraft reports whether key holds an unsent text, attachment, or chat-mention
// draft. The active session reads live composer signals; inactive sessions read
// saved draft maps so typing only invalidates the active row.
func (a *App) hasDraft(key client.SessionKey) bool {
	if key.SessionID == "" {
		return false
	}
	if a.activeKey.Get() == key {
		return strings.TrimSpace(a.draft.Get()) != "" ||
			len(a.compose.files.Get()) > 0 ||
			len(a.compose.chats.Get()) > 0 ||
			len(a.compose.quotes.Get()) > 0 ||
			a.compose.isRefilling(key)
	}
	a.compose.draftRevision.Get()
	if len(a.compose.saved[key]) > 0 || len(a.compose.savedChats[key]) > 0 || len(a.compose.savedQuotes[key]) > 0 || a.compose.isRefilling(key) {
		return true
	}
	if text, ok := a.compose.savedText[key]; ok {
		return strings.TrimSpace(text) != ""
	}
	if sess, ok := findSessionInList(a.sessionsByH.Get()[key.HostID], key.SessionID); ok {
		return strings.TrimSpace(sess.Draft) != ""
	}
	return false
}

func (a *App) messageSending(key client.SessionKey) bool {
	a.compose.revision.Get()
	return a.compose.isSending(key)
}

func (a *App) dispatchMessage(key client.SessionKey, text, githubURL string, opts client.SendOptions, done func(error)) bool {
	return a.dispatchMessageWithAutoLinks(key, text, githubURL, nil, opts, done)
}

func (a *App) dispatchMessageWithAutoLinks(key client.SessionKey, text, githubURL string, autoLinks []string, opts client.SendOptions, done func(error)) bool {
	if a.compose.isSending(key) || a.sessionStoppingPeek(key) {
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
	var filteredAutoLinks []string
	for _, u := range autoLinks {
		if u != "" && u != githubURL && !slices.Contains(filteredAutoLinks, u) {
			filteredAutoLinks = append(filteredAutoLinks, u)
		}
	}
	if githubURL == "" && len(filteredAutoLinks) == 0 {
		return send()
	}
	if githubURL != "" {
		// Keep the association across retries after the draft becomes a session.
		a.compose.pendingGitHub[key] = githubURL
	}
	runLinks := func() (primaryErr error, failedAuto []string, firstAutoErr error) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if githubURL != "" {
			if err := a.changeGitHubLink(ctx, key, protocol.LinkChange{URL: githubURL}); err != nil {
				return err, nil, nil
			}
		}
		for _, u := range filteredAutoLinks {
			if err := a.changeGitHubLink(ctx, key, protocol.LinkChange{URL: u}); err != nil {
				failedAuto = append(failedAuto, u)
				if firstAutoErr == nil {
					firstAutoErr = err
				}
			}
		}
		return nil, failedAuto, firstAutoErr
	}
	if a.ctx == nil {
		primaryErr, failedAuto, firstAutoErr := runLinks()
		if primaryErr != nil {
			finish(primaryErr)
			return false
		}
		ok := send()
		if len(failedAuto) > 0 {
			a.reportGitHubAutoLinkFailures(key, failedAuto, len(filteredAutoLinks), firstAutoErr)
		}
		return ok
	}
	go func() {
		primaryErr, failedAuto, firstAutoErr := runLinks()
		a.postUI(func() {
			if primaryErr != nil {
				finish(primaryErr)
				return
			}
			send()
			if len(failedAuto) > 0 {
				a.reportGitHubAutoLinkFailures(key, failedAuto, len(filteredAutoLinks), firstAutoErr)
			}
		})
	}()
	return true
}

func (a *App) sendMessage() {
	if a.creatingDraftSession() || a.checkingProjectTrustPeek() {
		return
	}
	if a.composerEl != nil && a.composerEl.Valid() && a.composerEl.Composing() {
		return
	}
	draft := a.draft.Peek()
	key := a.activeKey.Peek()
	files := a.compose.files.Peek()
	filePaths := a.compose.currentFilePaths()
	chats := a.compose.chats.Peek()
	githubRefs := a.compose.githubRefs.Peek()
	quotes := slices.Clone(a.compose.quotes.Peek())
	if key.SessionID != "" {
		a.compose.cancelRefillIfCleared(key, draft, len(files) > 0 || len(chats) > 0 || len(quotes) > 0)
		if a.compose.isRefillingPeek(key) {
			return
		}
	}
	text := strings.TrimSpace(draft)
	if len(files) == 0 && len(quotes) == 0 && (text == "" || a.runComposerCommand(text)) {
		return
	}
	if a.chatTargetHostPeek().ConnState != client.ConnConnected {
		return
	}
	if !a.chatTargetHostHasReadyAgentPeek() {
		return
	}
	if a.activeSessionProjectRemovedPeek() {
		a.notifyToast(projRemovedSendToast[a.lang.Peek()], "error")
		return
	}
	if key.SessionID != "" && a.sessionStoppingPeek(key) {
		// Its work is being stopped for a delete or an archive; a message now would outlive it.
		return
	}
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
			// A cancel already in flight keeps the new message waiting for the boundary it brings.
			if a.compose.waiting[key] == queueHeld {
				a.compose.setWaiting(key, queueAfterTurn)
			}
			a.saveSessionDraft(key, "")
			qid := a.compose.nextQueueID()
			a.compose.setQueue(key, append(slices.Clone(a.compose.queues[key]), queuedMessage{
				id:         qid,
				chats:      chats,
				githubRefs: githubRefs,
				quotes:     quotes,
				text:       draft,
				filePaths:  filePaths,
				opts:       a.composerSendOptions(key.HostID),
			}))
			a.draft.Set("")
			a.compose.chats.Set(nil)
			a.compose.clearGitHubRefs()
			a.compose.clearQuotes()
			a.compose.setFiles(nil, nil)
			if st == client.SessionRunning && a.shellApp().appPrefs.Peek().RunningSend == "steer" {
				a.sendQueuedNow(qid)
			}
			return
		}
	}
	snapshot := a.composerDraftSnapshot()
	if key.SessionID != "" {
		provider := protocol.Provider(a.provider.Peek())
		effectiveProvider := provider
		if effectiveProvider == "" {
			effectiveProvider = protocol.Provider(a.activeSess.Peek().Provider)
		}
		a.askProjectTrust(key.HostID, protocol.ProjectTrustCheckParams{SessionID: key.SessionID, Provider: provider}, trustCheckGuard{
			target:   trustCheckTarget{session: key},
			snapshot: snapshot,
			provider: effectiveProvider,
		}, func() {
			if a.chatTargetHostPeek().ConnState != client.ConnConnected || !a.chatTargetHostHasReadyAgentPeek() || a.activeSessionProjectRemovedPeek() || a.sessionStoppingPeek(key) || a.compose.isSending(key) {
				return
			}
			st := a.activeSess.Peek().State
			if st == client.SessionRunning || st == client.SessionWaitingApproval {
				return
			}
			text, opts := prepareComposerMentions(key.HostID, draft, chats, githubRefs, a.composerSendOptions(key.HostID))
			text, opts = a.prepareQuotedSend(text, quotes, opts)
			a.sendPreparedWithSnapshot(key, text, opts, snapshot)
		})
		return
	}
	if a.preparingLocation.Peek() {
		return
	}
	hostID, wsID, location := a.draftTargetPeek()
	draftLoc := location
	if a.lane != nil && a.lane.panel != nil {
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
	if hostID == "" || (wsID == "" && !location.NoProject) {
		a.openProjectPicker(hostID, true, false)
		return
	}
	if !a.hostHasReadyAgentPeek(hostID) {
		return
	}
	a.syncDefaultProviderForHost(a.hostByIDPeek(hostID))
	provider := client.Provider(a.provider.Peek())
	a.askProjectTrust(hostID, protocol.ProjectTrustCheckParams{WorkspaceID: wsID, WorktreePath: location.WorktreePath, Provider: protocol.Provider(provider)}, trustCheckGuard{
		target:   trustCheckTarget{draft: sessionCreationTarget{hostID, wsID, draftLoc, snapshot.draft}},
		snapshot: snapshot,
		provider: protocol.Provider(provider),
	}, func() {
		if a.creatingDraftSession() || a.preparingLocation.Peek() || a.chatTargetHostPeek().ConnState != client.ConnConnected || !a.hostHasReadyAgentPeek(hostID) {
			return
		}
		a.rememberWorkspaceLocation(hostID, wsID, location)
		model := a.model.Peek()
		permission, effort := a.permission.Peek(), a.reasoningEffort.Peek()
		if manager, ok := a.client.(client.SessionLocationManager); ok && location != (client.SessionLocation{}) && ((a.lane != nil && a.lane.panel != nil) || location.NewWorktree || location.WorktreeBase != "") {
			a.sendAtLocation(manager, hostID, wsID, snapshot, location)
			return
		}
		if asyncCreator, ok := a.client.(client.AsyncSessionCreator); ok && a.ctx != nil {
			opts := a.composerSendOptions(hostID)
			text, opts := prepareComposerMentions(hostID, draft, chats, githubRefs, opts)
			text, opts = a.prepareQuotedSend(text, quotes, opts)
			a.createAndSendMessage(asyncCreator, hostID, wsID, provider, model, location, client.PermissionMode(permission), opts, text, snapshot)
			return
		}
		var sess client.Session
		var err error
		if manager, ok := a.client.(client.SessionLocationManager); ok && location != (client.SessionLocation{}) {
			if (a.lane != nil && a.lane.panel != nil) || location.NewWorktree || location.WorktreeBase != "" {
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
		a.shellApp().refreshDirectory()
		a.replaceDraft(sess.Key(), func() {
			a.compose.chats.Set(chats)
			a.compose.setGitHubRefsForDraft(draft, githubRefs)
			a.compose.setQuotes(quotes)
			a.compose.setFiles(files, filePaths)
			a.draft.Set(draft)
			a.permission.Set(permission)
			a.reasoningEffort.Set(effort)
			text, opts := prepareComposerMentions(sess.Key().HostID, draft, chats, githubRefs, a.composerSendOptions(sess.Key().HostID))
			text, opts = a.prepareQuotedSend(text, quotes, opts)
			a.sendPreparedWithSnapshot(sess.Key(), text, opts, snapshot)
		})
	})
}
func (a *App) createAndSendMessage(asyncCreator client.AsyncSessionCreator, hostID, workspaceID string, provider client.Provider, model string, location client.SessionLocation, permission client.PermissionMode, opts client.SendOptions, text string, snapshot composerDraftSnapshot) {
	target := sessionCreationTarget{hostID, workspaceID, location, snapshot.draft}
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
			a.shellApp().refreshDirectory()
			// The page still showing this very draft at the same target is the one that sent it.
			currentHost, currentWorkspace, currentLocation := a.draftTargetPeek()
			stillDraftTarget := snapshot.draft != nil && a.historyDraft == snapshot.draft && a.activeKey.Peek().SessionID == "" &&
				currentHost == hostID && currentWorkspace == workspaceID && currentLocation == location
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
				a.retireSentDraft(snapshot, sess.Key())
				a.saveSessionDraft(sess.Key(), snapshot.text)
				a.compose.savedChats[sess.Key()] = slices.Clone(snapshot.chats)
				a.compose.savedGitHubRefs[sess.Key()] = slices.Clone(snapshot.githubRefs)
				a.compose.savedQuotes[sess.Key()] = slices.Clone(snapshot.quotes)
				a.compose.saved[sess.Key()] = slices.Clone(snapshot.files)
				a.compose.savedPaths[sess.Key()] = slices.Clone(snapshot.filePaths)
				a.compose.bumpDraftRevision()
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
	return a.dispatchMessageWithAutoLinks(key, text, snapshot.githubURL, snapshot.githubLinks, opts, func(err error) {
		if err != nil {
			a.setClientErr(err)
			return
		}
		if a.activeKey.Peek() != key {
			if snapshot.matchesContent(snapshot.text, a.compose.saved[key], a.compose.savedChats[key], a.compose.savedGitHubRefs[key], a.compose.savedQuotes[key]) &&
				a.clearSessionDraftIfMatch(key, snapshot.text) {
				delete(a.compose.savedChats, key)
				delete(a.compose.savedGitHubRefs, key)
				delete(a.compose.savedQuotes, key)
				delete(a.compose.saved, key)
				delete(a.compose.savedPaths, key)
				a.compose.bumpDraftRevision()
			}
			return
		}
		a.bannerErr.Set("")
		if snapshot.matches(a) {
			a.clearSessionDraftIfMatch(key, snapshot.text)
			a.draft.Set("")
			a.compose.chats.Set(nil)
			a.compose.clearGitHubRefs()
			a.compose.clearQuotes()
			a.compose.setFiles(nil, nil)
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
	if len(opts.Attachments) > 0 {
		files := slices.Clone(opts.Attachments)
		paths := a.compose.currentFilePaths()
		hasPics := slices.ContainsFunc(files, isPicture)
		opts.OnStarted = func(key client.SessionKey, turn string) {
			if hasPics {
				a.pictureStore.SaveAsync(host.EngineID, key, turn, files, func(error) {
					a.postUI(func() {
						a.notifyToast([2]string{"图片已发送，本机保存失败", "Image sent but could not be saved locally"}[a.lang.Peek()], "error")
					})
				})
			}
			a.postUI(func() {
				a.compose.rememberSentAttachments(key, turn, files, paths)
				if hasPics {
					a.compose.rememberPictures(host.EngineID, key, turn, files)
				}
			})
		}
	}
	if a.modelSupportsEffort(host, opts.Provider, opts.Model) {
		levels := a.effortLevelsFor(host, opts.Provider, opts.Model)
		opts.ReasoningEffort = effortValueAt(levels, a.reasoningEffort.Peek())
	}
	return opts
}

// sessionSettingsClient stores the composer selections of an existing session without a turn.
type sessionSettingsClient interface {
	UpdateSession(context.Context, client.SessionKey, protocol.SessionUpdateParams) error
}

// restoreReasoningEffort shows the level the Engine holds for the session: by name when the
// composer's model offers it, otherwise at the model's declared default.
func (a *App) restoreReasoningEffort(sess client.Session) {
	h := a.hostByIDPeek(sess.HostID)
	prov, model := client.Provider(a.provider.Peek()), a.model.Peek()
	a.reasoningEffort.Set(float64(a.effortIndexForSession(h, prov, model, sess.ReasoningEffort)))
}

// effortIndexForSession resolves the slider step a session's stored level means for a model:
// by name when the model lists it, otherwise the model's default.
func (a *App) effortIndexForSession(h client.Host, prov client.Provider, model, stored string) int {
	return resolveEffortIndexForModel(a.effortLevelsFor(h, prov, model), stored, a.modelInfoFor(h, prov, model).DefaultReasoningEffort)
}

// sliderFollowsSession reports whether the composer still shows the session's own provider,
// model and level, so a change from the Engine may move the slider. A selection made locally
// since then, such as a model from another provider that the next turn saves, stays.
func (a *App) sliderFollowsSession(h client.Host, sess client.Session) bool {
	if a.provider.Peek() != string(sess.Provider) || (a.model.Peek() != a.sessionModel(sess) && a.model.Peek() != "") {
		return false
	}
	prov, model := sess.Provider, a.sessionModel(sess)
	return effortIndexForLevels(a.reasoningEffort.Peek(), a.effortLevelsFor(h, prov, model)) == a.effortIndexForSession(h, prov, model, sess.ReasoningEffort)
}

// effortValueFor names the slider's level as the given model lists it.
func (a *App) effortValueFor(h client.Host, prov client.Provider, model string) string {
	return effortValueAt(a.effortLevelsFor(h, prov, model), a.reasoningEffort.Peek())
}

// persistComposerSettings stores the model, permission mode and reasoning effort the composer
// shows for the open session, so switching sessions and other devices restore them. A draft has
// no session yet: its first turn stores the selection. A model from another provider stays local
// until a turn moves the session to that provider.
func (a *App) persistComposerSettings() {
	saver, ok := a.client.(sessionSettingsClient)
	key := a.activeKey.Peek()
	if !ok || key.SessionID == "" || client.Provider(a.provider.Peek()) != a.activeSess.Peek().Provider {
		return
	}
	h := a.chatTargetHostPeek()
	prov := client.Provider(a.provider.Peek())
	model := a.model.Peek()
	perm := a.resolveComposerPermission(h, prov, a.activeSess.Peek(), client.PermissionMode(a.permission.Peek()))
	effort := ""
	if a.modelSupportsEffort(h, prov, model) {
		effort = a.effortValueFor(h, prov, model)
	}
	params := protocol.SessionUpdateParams{Model: &model, PermissionMode: &perm, ReasoningEffort: &effort}
	a.runAsync(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := saver.UpdateSession(ctx, key, params); err != nil {
			return func() { a.setClientErr(err) }
		}
		return nil
	})
}

func (a *App) applyPendingPermission(key client.SessionKey, sess client.Session, active bool) (client.PermissionMode, bool) {
	if key.SessionID == "" {
		return "", false
	}
	pending := a.compose.pendingPermissionPeek(key)
	if pending == "" {
		return "", false
	}
	a.compose.setPendingPermission(key, "")
	h := a.hostByIDPeek(sess.HostID)
	prov := sess.Provider
	if active && a.provider.Peek() != "" {
		prov = client.Provider(a.provider.Peek())
	} else if !active {
		if lane := a.laneAppForSession(key); lane != nil && lane.provider.Peek() != "" {
			prov = client.Provider(lane.provider.Peek())
		}
	}
	resolved := a.resolveComposerPermission(h, prov, sess, pending)
	a.compose.resolvedPermissions[key] = resolved
	shell := a.shellApp()
	for _, rt := range shell.splitPanes {
		if rt != nil && rt.app != nil && rt.app != a && rt.app.activeKey.Peek() == key {
			rt.app.permission.Set(string(resolved))
		}
	}
	if active {
		a.permission.Set(string(resolved))
		a.persistComposerSettings()
	} else if saver, ok := a.client.(sessionSettingsClient); ok {
		mode := resolved
		a.runAsync(func() func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := saver.UpdateSession(ctx, key, protocol.SessionUpdateParams{PermissionMode: &mode}); err != nil {
				return func() { a.setClientErr(err) }
			}
			return nil
		})
	}
	if resolved != pending {
		lang := a.lang.Peek()
		a.notifyToast(fmt.Sprintf(permNormalizedToastFmt[lang], permissionLabel(stringsFor(lang), string(resolved))), "warning")
	}
	return resolved, true
}

func (a *App) sendAtLocation(manager client.SessionLocationManager, hostID, workspaceID string, snapshot composerDraftSnapshot, location client.SessionLocation) {
	draft := snapshot.text
	if a.lane == nil {
		a.pendingRestore = client.SessionKey{}
	}
	chats, githubRefs, files, quotes := snapshot.chats, snapshot.githubRefs, snapshot.files, snapshot.quotes
	text, opts := prepareComposerMentions(hostID, draft, chats, githubRefs, a.composerSendOptions(hostID))
	text, opts = a.prepareQuotedSend(text, quotes, opts)
	a.preparingLocation.Set(true)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		createLoc := location
		if createLoc.NewWorktree && createLoc.BranchHint == "" {
			hint := strings.TrimSpace(snapshot.githubURL)
			if firstLine, _, _ := strings.Cut(strings.TrimSpace(draft), "\n"); firstLine != "" {
				if hint != "" {
					hint += " " + firstLine
				} else {
					hint = firstLine
				}
			}
			if len(hint) > 160 {
				hint = hint[:160]
			}
			createLoc.BranchHint = hint
		}
		sess, err := manager.CreateSessionAt(ctx, hostID, workspaceID, opts.Provider, opts.Model, createLoc)
		if a.lane != nil && a.lane.panel != nil {
			a.postUI(func() {
				a.preparingLocation.Set(false)
				if err != nil {
					a.setClientErr(err)
					return
				}
				a.lane.created(a, sess, draft, chats, githubRefs, quotes, files, text, opts)
			})
			return
		}
		linkFailed := false
		var failedAutoLinks []string
		var firstAutoLinkErr error
		autoLinkTotal := 0
		if err == nil {
			if snapshot.githubURL != "" {
				err = a.changeGitHubLink(ctx, sess.Key(), protocol.LinkChange{URL: snapshot.githubURL})
				linkFailed = err != nil
			}
			if err == nil {
				for _, u := range snapshot.githubLinks {
					if u == "" || u == snapshot.githubURL {
						continue
					}
					autoLinkTotal++
					if lerr := a.changeGitHubLink(ctx, sess.Key(), protocol.LinkChange{URL: u}); lerr != nil {
						failedAutoLinks = append(failedAutoLinks, u)
						if firstAutoLinkErr == nil {
							firstAutoLinkErr = lerr
						}
					}
				}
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
				a.compose.savedText[sess.Key()] = draft
				a.compose.savedChats[sess.Key()] = chats
				a.compose.savedGitHubRefs[sess.Key()] = githubRefs
				a.compose.savedQuotes[sess.Key()] = quotes
				a.compose.saved[sess.Key()] = files
				a.compose.savedPaths[sess.Key()] = snapshot.filePaths
				a.compose.bumpDraftRevision()
			}
			a.shellApp().refreshDirectory()
			if sess.ID != "" && snapshot.draft != nil && a.historyDraft == snapshot.draft &&
				a.activeKey.Peek().SessionID == "" && a.activeHost.Peek() == hostID &&
				myui.Untrack(a.currentWorkspace).ID == workspaceID && a.draftLocation.Peek() == location {
				// Only the page that sent it becomes the session; another draft at the same
				// target stays. The first message went out with what was submitted; what was
				// added while the worktree was created stays in the composer of the session.
				latest := a.composerDraftSnapshot()
				a.replaceDraft(sess.Key(), func() {
					if !latest.matchesContent(snapshot.text, snapshot.files, snapshot.chats, snapshot.githubRefs, snapshot.quotes) {
						latest.restore(a)
					}
				})
			} else if sess.ID != "" {
				a.retireSentDraft(snapshot, sess.Key())
			}
			if err != nil {
				a.setClientErr(err)
			}
			if len(failedAutoLinks) > 0 && sess.ID != "" {
				a.reportGitHubAutoLinkFailures(sess.Key(), failedAutoLinks, autoLinkTotal, firstAutoLinkErr)
			}
		})
	}()
}

// applyGitHubAutoLinksAsync links completion-selected GitHub URLs onto targetKey
// in the background and surfaces any per-item failures with a targeted Retry
// action that only retries failed URLs on targetKey without re-sending messages.
func (a *App) applyGitHubAutoLinksAsync(targetKey client.SessionKey, urls []string) {
	if targetKey.SessionID == "" || len(urls) == 0 {
		return
	}
	list := slices.Clone(urls)
	if a.ctx == nil {
		var failed []string
		var firstErr error
		for _, u := range list {
			if err := a.changeGitHubLink(context.Background(), targetKey, protocol.LinkChange{URL: u}); err != nil {
				failed = append(failed, u)
				if firstErr == nil {
					firstErr = err
				}
			}
		}
		if len(failed) > 0 {
			a.reportGitHubAutoLinkFailures(targetKey, failed, len(list), firstErr)
		}
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var failed []string
		var firstErr error
		for _, u := range list {
			if err := a.changeGitHubLink(ctx, targetKey, protocol.LinkChange{URL: u}); err != nil {
				failed = append(failed, u)
				if firstErr == nil {
					firstErr = err
				}
			}
		}
		a.postUI(func() {
			if len(failed) > 0 {
				a.reportGitHubAutoLinkFailures(targetKey, failed, len(list), firstErr)
			} else if strings.Contains(a.bannerErr.Peek(), "GitHub") {
				a.bannerErr.Set("")
			}
		})
	}()
}

func (a *App) reportGitHubAutoLinkFailures(targetKey client.SessionKey, failedURLs []string, total int, firstErr error) {
	if len(failedURLs) == 0 || targetKey.SessionID == "" {
		return
	}
	lang := a.lang.Peek()
	refs := make([]string, 0, len(failedURLs))
	for _, u := range failedURLs {
		refs = append(refs, githubShortURL(u))
	}
	partial := total > len(failedURLs)
	title := [2]string{"GitHub 自动关联失败", "GitHub auto-link failed"}[lang]
	if partial {
		title = [2]string{"部分 GitHub 自动关联失败", "Some GitHub links failed"}[lang]
	}
	detail := strings.Join(refs, ", ")
	if firstErr != nil {
		if msg := formatClientErr(a.strPeek(), firstErr); msg != "" {
			detail += " · " + msg
		}
	}
	a.bannerErr.Set(title + ": " + detail)
	if a.ctx == nil {
		return
	}
	retryList := slices.Clone(failedURLs)
	a.ctx.AddToast(myui.Toast{
		ID:          "github-autolink-fail:" + targetKey.HostID + ":" + targetKey.SessionID,
		Title:       title,
		Description: detail,
		Type:        "warning",
		Timeout:     10 * time.Second,
		Action:      [2]string{"重试关联", "Retry link"}[lang],
		OnAction: func() {
			a.applyGitHubAutoLinksAsync(targetKey, retryList)
		},
	})
}

const imeEscapeGuardWindow = 50 * time.Millisecond

// composerEscapeKey cancels an active turn when Escape bubbles past the focused
// composer TextArea (after completion menu handling in OnTextKey), using KeyEvent
// so modifier chords and auto-repeat presses are ignored like approvalKey.
func (a *App) composerEscapeKey(k myui.KeyEvent) bool {
	if k.Key != myui.KeyEscape || k.Mods != 0 || k.Repeat {
		return false
	}
	if a.composerEl == nil || !a.composerEl.Valid() || !a.composerEl.Focused() || a.composerEl.Composing() {
		return false
	}
	shell := a.shellApp()
	if shell.settingsOpen.Peek() || shell.mobileSettings.Peek() || shell.mobileInspector.Peek() ||
		shell.remoteAddFormOpen.Peek() || shell.renamingHostID.Peek() != "" ||
		shell.iconPickingProject.Peek().WorkspaceID != "" || shell.removingProject.Peek().WorkspaceID != "" ||
		shell.pendingWebLink.Peek() != (webLinkConfirm{}) {
		return false
	}
	if a.projectTrustAsk.Peek() != (projectTrustAsk{}) {
		return false
	}
	for _, pane := range []*App{a, shell, shell.visibleLane} {
		if pane != nil && (pane.paletteOpen.Peek() || pane.locationMenuOpen.Peek() || pane.modelMenuOpen.Peek() || pane.permMenuOpen.Peek()) {
			return false
		}
	}
	if !a.parentRunningPeek() {
		return false
	}
	a.cancelTurn()
	return true
}

func (a *App) cancelTurn() {
	key := a.activeKey.Peek()
	if key.SessionID == "" {
		return
	}
	a.commitActiveSessionForInteraction()
	if a.compose.waiting[key] != queueInterrupting && a.shellApp().appPrefs.Peek().RestoreOnCancel && !a.compose.isRefillingPeek(key) && strings.TrimSpace(a.draft.Peek()) == "" && len(a.compose.files.Peek()) == 0 && len(a.compose.quotes.Peek()) == 0 {
		activeTurnID := a.activeSess.Peek().ActiveTurnID
		rows := a.rows.Peek()
		var restoredRow *transcriptRow
		restoredIdx := -1
		for i := len(rows) - 1; i >= 0; i-- {
			r := rows[i]
			if r.kind != client.ItemUserMessage {
				continue
			}
			if activeTurnID != "" && r.turnID != "" && r.turnID != activeTurnID {
				continue
			}
			if strings.TrimSpace(r.text.Peek()) != "" || len(r.attachments) > 0 {
				restoredRow = r
				restoredIdx = i
				break
			}
		}
		if restoredRow != nil {
			hadText := false
			if restored := restoredRow.text.Peek(); strings.TrimSpace(restored) != "" {
				hadText = true
				rec := a.compose.sentQuotesFor(key, restoredRow.turnID, restored)
				setRestoredDraft := func(raw string) {
					plain, ghRefs := restoreGitHubRefsFromMessage(raw)
					a.compose.setGitHubRefsForDraft(plain, ghRefs)
					a.draft.Set(plain)
					a.saveSessionDraft(key, plain)
				}
				switch {
				case rec != nil && rec.manualPlain:
					setRestoredDraft(restored)
				case rec != nil && len(rec.quotes) > 0:
					parsedQuotes, body := parseUserQuotedMessage(restored)
					if len(parsedQuotes) != len(rec.quotes) && rec.body != "" {
						body = rec.body
					}
					items := slices.Clone(rec.quotes)
					for i := range items {
						items[i].id = 0
					}
					a.compose.setQuotes(items)
					setRestoredDraft(body)
				default:
					if parsedQuotes, body := parseUserQuotedMessage(restored); len(parsedQuotes) > 0 {
						a.compose.setQuotes(restoreParsedQuoteItems(rows, restoredIdx, parsedQuotes))
						setRestoredDraft(body)
					} else {
						setRestoredDraft(restored)
					}
				}
			}
			if len(restoredRow.attachments) > 0 {
				a.refillAttachments(key, restoredRow.turnID, restoredRow.attachments, hadText, a.compose.sentAttachmentsFor(key, restoredRow.turnID))
			}
		}
	}
	a.cancelTurnForKey(key)
}

func (a *App) cancelTurnForKey(key client.SessionKey) {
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
	a.submitApproval(approvalID, approve, protocol.ApprovalAnswer{})
}
func (a *App) submitApproval(approvalID string, approve bool, answer protocol.ApprovalAnswer) {
	key := a.activeKey.Peek()
	if key.SessionID == "" {
		return
	}
	if a.approvalResolvingPeek(key, approvalID) {
		return
	}
	a.commitActiveSessionForInteraction()
	pending := pendingApprovalKey{session: key, approvalID: approvalID}
	a.resolvingApprovals[pending] = true
	a.approvalRevision.Set(a.approvalRevision.Peek() + 1)
	a.runAsync(func() func() {
		var err error
		if answer == (protocol.ApprovalAnswer{}) {
			err = a.client.ResolveApproval(context.Background(), key, approvalID, approve)
		} else if c, ok := a.client.(client.ApprovalResponder); ok {
			err = c.ResolveScoped(context.Background(), key, approvalID, approve, answer)
		} else {
			err = fmt.Errorf("scoped approvals unavailable")
		}
		return func() {
			delete(a.resolvingApprovals, pending)
			a.approvalRevision.Set(a.approvalRevision.Peek() + 1)
			if err != nil {
				if a.activeKey.Peek() == key {
					a.setClientErr(err)
				}
				return
			}
			if a.activeKey.Peek() == key {
				a.bannerErr.Set("")
			}
		}
	})
}

func (a *App) continueInterruptedTurn() {
	key := a.activeKey.Peek()
	if key.SessionID == "" {
		return
	}
	if a.chatTargetHostPeek().ConnState != client.ConnConnected {
		return
	}
	if a.activeSessionProjectRemovedPeek() {
		a.notifyToast(projRemovedSendToast[a.lang.Peek()], "error")
		return
	}
	if a.sessionStoppingPeek(key) || a.compose.isSending(key) {
		return
	}
	sess := a.activeSess.Peek()
	if sess.State != client.SessionIdle || sess.ActiveTurnID != "" {
		return
	}
	a.commitActiveSessionForInteraction()
	opts := a.composerSendOptions(key.HostID)
	// Preserve any unsent composer draft text, files, and mentions when resuming.
	opts.Attachments = nil
	opts.OnStarted = nil
	opts.PreserveDraft = true
	prompt := a.strPeek().ContinuePrompt
	a.dispatchMessage(key, prompt, "", opts, func(err error) {
		if err != nil {
			if a.activeKey.Peek() == key {
				a.setClientErr(err)
			}
			return
		}
		if a.activeKey.Peek() == key {
			a.bannerErr.Set("")
		}
		a.unseenSinceScroll.Set(0)
	})
}

func (a *App) dismissInterruptedNotice(itemID string) {
	key := a.activeKey.Peek()
	if key.SessionID == "" {
		return
	}
	if a.chatTargetHostPeek().ConnState != client.ConnConnected {
		return
	}
	if a.activeSessionProjectRemovedPeek() {
		return
	}
	a.runAsync(func() func() {
		err := a.client.DismissInterruptedNotice(context.Background(), key, itemID)
		if err == nil {
			return nil
		}
		return func() {
			if a.activeKey.Peek() == key {
				a.setClientErr(err)
			}
		}
	})
}
