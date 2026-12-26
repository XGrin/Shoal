package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// inventoryClient serves a session tree the way the Engine does: the directory lists
// top-level sessions and subagents, side chats only on request, and a tree with a turn
// in flight refuses deletion. It records the order of the calls a confirmation makes.
type inventoryClient struct {
	*client.MockClient
	sessions    []client.Session            // the host's directory
	children    map[string][]client.Session // by parent: side chats and subagents
	offline     bool
	treeErr     error
	cancelErr   map[client.SessionKey]error
	stubborn    map[client.SessionKey]bool // cancels that do not stop the turn
	cancelGate  chan struct{}              // when set, cancels wait on it
	sendGate    chan struct{}              // when set, sends wait on it, as an Engine still taking a message
	noChoice    bool                       // the host's Engine takes no worktree choice, as an older one
	unreported  bool                       // a delete's answer leaves the chosen worktree unmentioned
	treeChanged bool                       // the Engine finds the tree other than as confirmed
	deleteGate  chan struct{}              // when set, the delete RPC waits on it before it is carried out
	busy        bool                       // the Engine keeps reporting the tree busy, so the delete is retried until it gives up

	mu    sync.Mutex // the directory and the tree
	recMu sync.Mutex // the recorded calls and results

	calls   []string
	results []protocol.SessionDeleteResult
}

// inventoryRepoClient adds the Git status the delete confirmation reads for a
// worktree session, and reports the dispositions it was asked for.
type inventoryRepoClient struct {
	*inventoryClient
	status      func() (protocol.RepositoryResult, error)
	disposition protocol.WorktreeDisposition
}

const (
	invHost    = "local-mac"
	invWorksep = "ws-shoal"
)

var (
	invParent = client.Session{ID: "sess-inventory", HostID: invHost, WorkspaceID: invWorksep, Title: "盘点会话", Provider: client.ProviderCodex, State: client.SessionRunning, CWD: "/Users/dev/workspace/Shoal"}
	invSub    = client.Session{ID: "sess-inventory-sub", HostID: invHost, WorkspaceID: invWorksep, Title: "盘点子代理", Provider: client.ProviderCodex, State: client.SessionRunning, ParentSessionID: invParent.ID, CWD: invParent.CWD}
	invSide   = client.Session{ID: "sess-inventory-side", HostID: invHost, WorkspaceID: invWorksep, Title: "从未打开的侧聊", Provider: client.ProviderCodex, State: client.SessionRunning, SideParentSessionID: invParent.ID, CWD: invParent.CWD}
	invGrand  = client.Session{ID: "sess-inventory-side-sub", HostID: invHost, WorkspaceID: invWorksep, Title: "侧聊的子代理", Provider: client.ProviderCodex, State: client.SessionIdle, ParentSessionID: invSide.ID, CWD: invParent.CWD}
)

// newInventoryClient replaces the local host's first session with a running parent
// that has a running subagent, a never-opened running side chat, and a grandchild.
func newInventoryClient(status func() (protocol.RepositoryResult, error)) (*inventoryRepoClient, client.Session) {
	c := &inventoryRepoClient{
		inventoryClient: &inventoryClient{
			MockClient: client.NewMockClient(client.MockOptions{}),
			children: map[string][]client.Session{
				invParent.ID: {invSub, invSide},
				invSide.ID:   {invGrand},
			},
			cancelErr: map[client.SessionKey]error{},
			stubborn:  map[client.SessionKey]bool{},
		},
		status: status,
	}
	c.sessions = slices.Clone(c.MockClient.Sessions(invHost, ""))
	c.sessions[0] = invParent
	c.sessions = append(c.sessions, invSub, invGrand)
	return c, invParent
}

func (c *inventoryClient) record(call string) {
	c.recMu.Lock()
	defer c.recMu.Unlock()
	c.calls = append(c.calls, call)
}

func (c *inventoryClient) recorded() []string {
	c.recMu.Lock()
	defer c.recMu.Unlock()
	return slices.Clone(c.calls)
}

// The directory and the tree are read on the UI thread and written by the calls
// the Engine answers on its own goroutines, so both go through the mutex.

// tree returns the root and every session below it, down both parent links.
func (c *inventoryClient) tree(root string) []client.Session {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.treeLocked(root)
}

func (c *inventoryClient) treeLocked(root string) []client.Session {
	var out []client.Session
	seen := map[string]bool{}
	var walk func(id string)
	walk = func(id string) {
		for _, sess := range c.allLocked() {
			if sess.ID == id && !seen[id] {
				seen[id] = true
				out = append(out, sess)
				for _, child := range c.children[id] {
					walk(child.ID)
				}
			}
		}
	}
	walk(root)
	return out
}

func (c *inventoryClient) allLocked() []client.Session {
	out := slices.Clone(c.sessions)
	for _, list := range c.children {
		out = append(out, list...)
	}
	return out
}

func (c *inventoryClient) all() []client.Session {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.allLocked()
}

func (c *inventoryClient) setState(id string, state client.SessionState) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.sessions {
		if c.sessions[i].ID == id {
			c.sessions[i].State = state
		}
	}
	for parent, list := range c.children {
		for i := range list {
			if list[i].ID == id {
				c.children[parent][i].State = state
			}
		}
	}
}

// setCWD moves a session, in the directory and the tree alike, to another checkout.
func (c *inventoryClient) setCWD(id, cwd string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.sessions {
		if c.sessions[i].ID == id {
			c.sessions[i].CWD = cwd
		}
	}
	for parent, list := range c.children {
		for i := range list {
			if list[i].ID == id {
				c.children[parent][i].CWD = cwd
			}
		}
	}
}

func (c *inventoryClient) session(id string) client.Session {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, sess := range c.allLocked() {
		if sess.ID == id {
			return sess
		}
	}
	return client.Session{}
}

func (c *inventoryClient) Sessions(hostID, workspaceID string) []client.Session {
	c.mu.Lock()
	defer c.mu.Unlock()
	if hostID != invHost {
		return nil
	}
	var out []client.Session
	for _, sess := range c.sessions {
		if workspaceID == "" || sess.WorkspaceID == workspaceID {
			out = append(out, sess)
		}
	}
	return out
}

func (c *inventoryClient) Hosts() []client.Host {
	hosts := c.MockClient.Hosts()
	for i := range hosts {
		if hosts[i].ID == invHost && c.offline {
			hosts[i].ConnState = client.ConnOffline
		}
		if hosts[i].ID == invHost && c.noChoice {
			hosts[i].Features = nil
		}
	}
	return hosts
}

func (c *inventoryClient) ListSideChats(_ context.Context, parent client.SessionKey) ([]client.Session, error) {
	c.record("list:" + parent.SessionID)
	if c.treeErr != nil {
		return nil, c.treeErr
	}
	return slices.Clone(c.children[parent.SessionID]), nil
}

// SendMessageAsync takes a message the way the mock does, after the send gate: the
// session's turn starts once the Engine has the message.
func (c *inventoryClient) SendMessageAsync(_ context.Context, key client.SessionKey, _ string, _ client.SendOptions, done func(error)) {
	c.record("send:" + key.SessionID)
	c.mu.Lock()
	gate := c.sendGate
	c.mu.Unlock()
	go func() {
		if gate != nil {
			<-gate
		}
		if c.session(key.SessionID).ID == "" {
			done(client.ErrSessionNotFound)
			return
		}
		c.setState(key.SessionID, client.SessionRunning)
		done(nil)
	}()
}

// setSendGate makes sends wait on gate until it is closed and set to nil.
func (c *inventoryClient) setSendGate(gate chan struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sendGate = gate
}

// setCancelGate makes cancels wait on gate until it is closed and set to nil.
func (c *inventoryClient) setCancelGate(gate chan struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cancelGate = gate
}

func (c *inventoryClient) CancelTurn(_ context.Context, key client.SessionKey) error {
	c.record("cancel:" + key.SessionID)
	c.mu.Lock()
	gate := c.cancelGate
	c.mu.Unlock()
	if gate != nil {
		<-gate
	}
	if err := c.cancelErr[key]; err != nil {
		return err
	}
	if !c.stubborn[key] {
		c.setState(key.SessionID, client.SessionIdle)
	}
	return nil
}

func (c *inventoryClient) DeleteSessionTree(_ context.Context, key client.SessionKey, worktreePath string, worktree protocol.WorktreeDisposition) (protocol.SessionDeleteResult, error) {
	c.record(fmt.Sprintf("delete:%s:%s:%s", key.SessionID, worktreePath, worktree))
	c.mu.Lock()
	tree := c.treeLocked(key.SessionID)
	for _, sess := range tree {
		if sidebarBusy(sess, 0) {
			c.mu.Unlock()
			return protocol.SessionDeleteResult{}, client.ErrSessionBusy
		}
	}
	gate := c.deleteGate
	c.mu.Unlock()
	// The RPC is in flight: the tree is still there, and the client is waiting.
	if gate != nil {
		<-gate
	}
	if c.busy {
		return protocol.SessionDeleteResult{}, client.ErrSessionBusy
	}
	if c.treeChanged {
		return protocol.SessionDeleteResult{}, client.ErrSessionTreeChanged
	}
	var chosen *protocol.WorktreeRemoval
	var others []protocol.WorktreeRemoval
	if worktree != protocol.WorktreeBySettings && !c.noChoice {
		// As the Engine answers: the chosen worktree as asked, and the tree's other
		// worktrees kept. An older Engine says nothing of either.
		chosen = client.MockWorktreeOutcome(worktreePath, worktree)
		if c.unreported {
			chosen = nil
		}
		seen := map[string]bool{}
		for _, sess := range tree {
			// Only Shoal-managed worktrees are the Engine's to keep, as with the marks it writes.
			if _, registered := seen[sess.CWD]; strings.Contains(sess.CWD, "/.worktrees/") && sess.CWD != worktreePath && !registered {
				seen[sess.CWD] = true
				others = append(others, protocol.WorktreeRemoval{Path: sess.CWD, Kept: true})
			}
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	removed := map[string]bool{}
	for _, sess := range tree {
		removed[sess.ID] = true
	}
	c.sessions = slices.DeleteFunc(c.sessions, func(sess client.Session) bool { return removed[sess.ID] })
	for parent, list := range c.children {
		c.children[parent] = slices.DeleteFunc(list, func(sess client.Session) bool { return removed[sess.ID] })
		if removed[parent] {
			delete(c.children, parent)
		}
	}
	result := protocol.SessionDeleteResult{Deleted: true, Worktree: chosen, OtherWorktrees: others}
	c.recMu.Lock()
	c.results = append(c.results, result)
	c.recMu.Unlock()
	return result, nil
}

// setDeleteGate makes the delete RPC wait on gate until it is closed and set to nil.
func (c *inventoryClient) setDeleteGate(gate chan struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deleteGate = gate
}

// deleteResults are the answers the stub gave, in order.
func (c *inventoryClient) deleteResults() []protocol.SessionDeleteResult {
	c.recMu.Lock()
	defer c.recMu.Unlock()
	return slices.Clone(c.results)
}

func (c *inventoryClient) DeleteSession(ctx context.Context, key client.SessionKey) error {
	_, err := c.DeleteSessionTree(ctx, key, "", protocol.WorktreeBySettings)
	return err
}

func (c *inventoryRepoClient) Repository(context.Context, string, protocol.RepositoryRequest) (protocol.RepositoryResult, error) {
	return c.status()
}

func twoDirtyFiles() (protocol.RepositoryResult, error) {
	return protocol.RepositoryResult{Changes: []protocol.Change{{Path: "a.go"}, {Path: "b.go"}}, Branch: "shoal/feat-x"}, nil
}

func cleanWorktree() (protocol.RepositoryResult, error) {
	return protocol.RepositoryResult{Branch: "shoal/feat-x"}, nil
}

// shortenStops makes a failing stop give up quickly for the test.
func shortenStops(t *testing.T) {
	t.Helper()
	stopTimeout, deleteRPCAttempts, sendSettleTimeout = 600*time.Millisecond, 600*time.Millisecond, 600*time.Millisecond
	t.Cleanup(func() {
		stopTimeout, deleteRPCAttempts, sendSettleTimeout = 12*time.Second, 12*time.Second, 15*time.Second
	})
}

func statusText(lang Lang, state client.SessionState) string {
	return sessionStatusText(stringsFor(lang), state)
}

func rowLabel(sess client.Session, lang Lang) string {
	return fmt.Sprintf("%s · %s · %s", sess.Title, sess.Provider, statusText(lang, sess.State))
}

func newSidebarApp(t *testing.T, c client.Client, lang Lang) (*App, *myui.Tester) {
	t.Helper()
	a := NewApp(c, Options{Lang: lang})
	// The Activity sidebar shelves a running session under "进行中"; keep it in the list.
	p := a.sidebarPrefs.Peek()
	p.WorkingShelf = false
	a.setSidebarPrefs(p)
	tt := newUITester(t, a.View, 1280, 800)
	t.Cleanup(tt.Close)
	settleFrames(tt)
	return a, tt
}

// openDeleteDialog confirms deleting sess from its sidebar row, with one message queued.
func openDeleteDialog(t *testing.T, c *inventoryRepoClient, sess client.Session, lang Lang, queued bool) (*App, *myui.Tester) {
	t.Helper()
	a, tt := newSidebarApp(t, c, lang)
	if queued {
		a.compose.setQueue(sess.Key(), []queuedMessage{{id: 1, text: "下一条"}})
	}
	settleFrames(tt)
	if err := tt.RightClick(rowLabel(sess, lang)); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	if err := tt.Click(sideDelete[lang]); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	return a, tt
}

func waitText(t *testing.T, tt *myui.Tester, what, want string) {
	t.Helper()
	waitForUI(t, tt, 3*time.Second, what, func() bool { return tt.HasText(want) })
}

func hasTexts(tt *myui.Tester, wants ...string) bool {
	for _, want := range wants {
		if !tt.HasText(want) {
			return false
		}
	}
	return true
}

func TestSessionInventoryDeleteListsStoppedWork(t *testing.T) {
	for _, tc := range []struct {
		lang     Lang
		want     string
		children string
	}{
		{LangZH, "删除会停止运行中的回合、1 条排队消息 和 1 个运行中的子代理。", "3 个子会话会一起删除。"},
		{LangEN, "Deleting stops the running turn, 1 queued message and 1 running subagent.", "3 child sessions are deleted with it."},
	} {
		c, parent := newInventoryClient(twoDirtyFiles)
		_, tt := openDeleteDialog(t, c, parent, tc.lang, true)
		waitText(t, tt, "tree", tc.children)
		if !tt.HasText(tc.want) {
			t.Fatalf("lang %d: missing %q in %q", tc.lang, tc.want, tt.Texts())
		}
		for _, absent := range []string{"工作树", "Worktree", "没能确认", "couldn't confirm"} {
			if tt.HasText(absent) {
				t.Fatalf("lang %d: unexpected %q in %q", tc.lang, absent, tt.Texts())
			}
		}
	}
}

func TestSessionInventoryDeleteOmitsStopsWhenIdle(t *testing.T) {
	c, _ := newInventoryClient(twoDirtyFiles)
	for _, sess := range c.all() {
		c.setState(sess.ID, client.SessionIdle)
	}
	parent := c.session(invParent.ID)
	_, tt := openDeleteDialog(t, c, parent, LangZH, false)
	if !tt.HasText("确定删除此会话？") || tt.HasText("删除会停止") {
		t.Fatalf("idle session should not list stopped work: %q", tt.Texts())
	}
	waitText(t, tt, "tree", "3 个子会话会一起删除。")
}

func TestSessionInventoryDeleteSaysUnknownWhenTreeCannotBeListed(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(c *inventoryRepoClient)
	}{
		{"query fails", func(c *inventoryRepoClient) { c.treeErr = errors.New("offline") }},
		{"host offline", func(c *inventoryRepoClient) { c.offline = true }},
	} {
		c, parent := newInventoryClient(twoDirtyFiles)
		tc.set(c)
		_, tt := openDeleteDialog(t, c, parent, LangZH, true)
		waitText(t, tt, tc.name, "Shoal 没能确认会一起删除多少子会话。")
		if tc.name == "host offline" && !tt.HasText("Shoal 没能确认是否还有正在运行的工作。") {
			t.Fatalf("offline host should not claim to know what stops: %q", tt.Texts())
		}
		if err := tt.Click("删除会话"); err != nil {
			t.Fatalf("%s: confirmation must still allow continuing: %v", tc.name, err)
		}
	}
}

func TestSessionInventoryDeleteCountsWorktreeFiles(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status func() (protocol.RepositoryResult, error)
		want   string
	}{
		{"dirty", twoDirtyFiles, "工作树「feat-x」（分支 shoal/feat-x）会保留；它的 2 个未提交的文件留在工作树里。"},
		{"clean", cleanWorktree, "工作树「feat-x」（分支 shoal/feat-x）会保留。"},
		{"unavailable", func() (protocol.RepositoryResult, error) {
			return protocol.RepositoryResult{}, errors.New("git: not a repository")
		}, "工作树「feat-x」会保留；Shoal 没能确认它有没有未提交的文件。"},
	} {
		c, parent := newInventoryClient(tc.status)
		parent.CWD = "/Users/dev/workspace/Shoal/.worktrees/feat-x"
		c.sessions[0] = parent
		_, tt := openDeleteDialog(t, c, parent, LangZH, true)
		waitText(t, tt, tc.name, tc.want)
		if !tt.HasText("同时删除工作树") {
			t.Fatalf("%s: missing the worktree checkbox: %q", tc.name, tt.Texts())
		}
	}
}

func TestSessionInventoryWorktreePlanFollowsTheChoice(t *testing.T) {
	c, parent := newInventoryClient(twoDirtyFiles)
	parent.CWD = "/Users/dev/workspace/Shoal/.worktrees/feat-x"
	c.sessions[0] = parent
	_, tt := openDeleteDialog(t, c, parent, LangZH, true)
	waitText(t, tt, "git status", "工作树「feat-x」（分支 shoal/feat-x）会保留；它的 2 个未提交的文件留在工作树里。")
	if err := tt.Click("同时删除工作树"); err != nil {
		t.Fatal(err)
	}
	waitText(t, tt, "remove plan", "工作树「feat-x」（分支 shoal/feat-x）会删除，它的 2 个未提交的文件会丢失。分支已完全合并时一并删除。")
	if err := tt.Click("保留分支"); err != nil {
		t.Fatal(err)
	}
	waitText(t, tt, "keep-branch plan", "工作树「feat-x」（分支 shoal/feat-x）会删除，它的 2 个未提交的文件会丢失。分支保留。")
	if err := tt.Click("同时删除工作树"); err != nil {
		t.Fatal(err)
	}
	waitText(t, tt, "kept again", "工作树「feat-x」（分支 shoal/feat-x）会保留；它的 2 个未提交的文件留在工作树里。")
}

func TestSessionInventoryDeleteSaysUnknownWithoutGitAccess(t *testing.T) {
	c, parent := newInventoryClient(twoDirtyFiles)
	parent.CWD = "/Users/dev/workspace/Shoal/.worktrees/feat-x"
	c.sessions[0] = parent
	// A client without Git access cannot say what the checkout holds.
	a, tt := newSidebarApp(t, c.inventoryClient, LangZH)
	a.compose.setQueue(parent.Key(), []queuedMessage{{id: 1, text: "下一条"}})
	settleFrames(tt)
	if err := tt.RightClick(rowLabel(parent, LangZH)); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	if err := tt.Click(sideDelete[LangZH]); err != nil {
		t.Fatal(err)
	}
	waitText(t, tt, "git unknown", "工作树「feat-x」会保留；Shoal 没能确认它有没有未提交的文件。")
}

func TestSessionInventoryDeleteStopsRunningTreeThenDeletes(t *testing.T) {
	for _, tc := range []struct {
		name       string
		worktree   protocol.WorktreeDisposition
		keepBranch bool
		wantPlan   string
	}{
		{"keep worktree", protocol.WorktreeKeep, false, "工作树「feat-x」（分支 shoal/feat-x）会保留。"},
		{"remove worktree", protocol.WorktreeRemove, false, "工作树「feat-x」（分支 shoal/feat-x）会删除。分支已完全合并时一并删除。"},
		{"remove keep branch", protocol.WorktreeRemoveKeepBranch, true, "工作树「feat-x」（分支 shoal/feat-x）会删除。分支保留。"},
	} {
		c, parent := newInventoryClient(cleanWorktree)
		parent.CWD = "/Users/dev/workspace/Shoal/.worktrees/feat-x"
		c.sessions[0] = parent
		a, tt := openDeleteDialog(t, c, parent, LangZH, true)
		waitText(t, tt, tc.name+" tree", "3 个子会话会一起删除。")
		waitText(t, tt, tc.name, "工作树「feat-x」（分支 shoal/feat-x）会保留。")
		if tc.worktree != protocol.WorktreeKeep {
			if err := tt.Click("同时删除工作树"); err != nil {
				t.Fatal(err)
			}
			if tc.keepBranch {
				if err := tt.Click("保留分支"); err != nil {
					t.Fatal(err)
				}
			}
		}
		gate := make(chan struct{})
		c.setCancelGate(gate)
		if err := tt.Click("删除会话"); err != nil {
			t.Fatal(err)
		}
		waitForUI(t, tt, 3*time.Second, tc.name+" stopping", func() bool { return tt.HasText("删除中…") })
		if !a.sessionStoppingPeek(parent.Key()) || !a.sessionDeletePending(parent.Key()) {
			t.Fatalf("%s: tree not marked while the work stops", tc.name)
		}
		c.setCancelGate(nil)
		close(gate)
		waitForUI(t, tt, 3*time.Second, tc.name+" delete", func() bool { return !tt.HasText("盘点会话") && !tt.HasText("删除中…") })
		calls := c.recorded()
		for _, want := range []string{"cancel:" + parent.ID, "cancel:" + invSub.ID, "cancel:" + invSide.ID} {
			if !slices.Contains(calls, want) {
				t.Fatalf("%s: missing %s in %v", tc.name, want, calls)
			}
		}
		deleteCall := slices.IndexFunc(calls, func(s string) bool { return strings.HasPrefix(s, "delete:") })
		if deleteCall < 0 || deleteCall < len(calls)-1 {
			t.Fatalf("%s: deletion must follow the cancels: %v", tc.name, calls)
		}
		if calls[deleteCall] != "delete:"+parent.ID+":"+parent.CWD+":"+string(tc.worktree) {
			t.Fatalf("%s: disposition = %q, want %q", tc.name, calls[deleteCall], tc.worktree)
		}
		if a.sessionStoppingPeek(parent.Key()) || a.sessionDeletePending(parent.Key()) {
			t.Fatalf("%s: marks left behind", tc.name)
		}
		if tt.HasText("没能停下") {
			t.Fatalf("%s: unexpected failure toast: %q", tc.name, tt.Texts())
		}
	}
}

func TestSessionInventoryDeleteKeepsTreeWhenWorkDoesNotStop(t *testing.T) {
	shortenStops(t)
	c, parent := newInventoryClient(twoDirtyFiles)
	c.stubborn[invSide.Key()] = true // the side chat's turn never ends
	a, tt := openDeleteDialog(t, c, parent, LangZH, true)
	waitText(t, tt, "tree", "3 个子会话会一起删除。")
	if err := tt.Click("删除会话"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 4*time.Second, "failure", func() bool { return tt.HasText("没有删除。") })
	if !tt.HasText(rowLabel(parent, LangZH)) {
		t.Fatalf("session should stay: %q", tt.Texts())
	}
	if tt.HasText("删除中…") || a.sessionDeletePending(parent.Key()) || a.sessionStoppingPeek(parent.Key()) {
		t.Fatalf("marks left behind: %q", tt.Texts())
	}
	if len(a.compose.queues[parent.Key()]) != 1 {
		t.Fatal("the held queue was not put back")
	}
	if len(c.tree(parent.ID)) != 4 {
		t.Fatal("nothing should have been deleted")
	}
}

func TestSessionInventoryDeleteReportsCancelFailure(t *testing.T) {
	c, parent := newInventoryClient(twoDirtyFiles)
	c.cancelErr[invSub.Key()] = client.ErrHostOffline
	a, tt := openDeleteDialog(t, c, parent, LangZH, true)
	waitText(t, tt, "tree", "3 个子会话会一起删除。")
	if err := tt.Click("删除会话"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 3*time.Second, "failure", func() bool { return tt.HasText("没有删除。") })
	if !tt.HasText(rowLabel(parent, LangZH)) || a.sessionDeletePending(parent.Key()) {
		t.Fatalf("session should stay unmarked: %q", tt.Texts())
	}
	if len(a.compose.queues[parent.Key()]) != 1 {
		t.Fatal("the held queue was not put back")
	}
	if slices.ContainsFunc(c.recorded(), func(s string) bool { return strings.HasPrefix(s, "delete:") }) {
		t.Fatal("deletion must not run when the stop failed")
	}
}

func TestSessionInventoryArchiveStopsBackgroundSubagentsAndQueuedSend(t *testing.T) {
	c, parent := newInventoryClient(twoDirtyFiles)
	a, tt := newSidebarApp(t, c, LangZH)
	key := parent.Key()
	a.compose.setQueue(key, []queuedMessage{{id: 1, text: "下一条"}})
	// A queued message is already leaving as the user confirms.
	a.compose.sending[key] = "req-in-flight"
	if err := tt.RightClick(rowLabel(parent, LangZH)); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	if err := tt.Click("归档"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	if !hasTexts(tt, "归档此会话？", "归档会停止运行中的回合、1 条排队消息 和 1 个运行中的子代理。", "取消归档不会恢复它们。") {
		t.Fatalf("archive dialog: %q", tt.Texts())
	}
	if tt.HasText("同时删除工作树") || tt.HasText("子会话会一起删除") {
		t.Fatalf("archive dialog shows delete-only lines: %q", tt.Texts())
	}
	if err := tt.Click("归档"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(400 * time.Millisecond)
	settleFrames(tt)
	if slices.ContainsFunc(c.recorded(), func(s string) bool { return strings.HasPrefix(s, "cancel:") }) {
		t.Fatalf("a cancel must wait for the message still being sent: %v", c.recorded())
	}
	if !a.sessionStoppingPeek(key) || containsKey(a.sidebarPrefs.Peek().Archived, key) {
		t.Fatal("archive must wait: the session should be stopping and not yet archived")
	}
	if a.dispatchMessage(key, "late", "", client.SendOptions{}, nil) {
		t.Fatal("dispatch refused while stopping")
	}
	// The send settles; the stop goes ahead.
	delete(a.compose.sending, key)
	waitForUI(t, tt, 3*time.Second, "archive", func() bool { return containsKey(a.sidebarPrefs.Peek().Archived, key) })
	calls := c.recorded()
	if !slices.Contains(calls, "cancel:"+parent.ID) || !slices.Contains(calls, "cancel:"+invSub.ID) {
		t.Fatalf("both the turn and the background subagent are cancelled: %v", calls)
	}
	if slices.Contains(calls, "cancel:"+invSide.ID) {
		t.Fatalf("archiving leaves side chats alone: %v", calls)
	}
	if len(a.compose.queues[key]) != 0 || a.sessionStoppingPeek(key) {
		t.Fatal("queue should be dropped and the mark cleared once archived")
	}
	if tt.HasText("没能停下") {
		t.Fatalf("unexpected failure toast: %q", tt.Texts())
	}
}

func TestSessionInventoryArchiveKeepsSessionWhenCancelFails(t *testing.T) {
	c, parent := newInventoryClient(twoDirtyFiles)
	c.cancelErr[invSub.Key()] = errors.New("engine says no")
	a, tt := newSidebarApp(t, c, LangZH)
	key := parent.Key()
	a.compose.setQueue(key, []queuedMessage{{id: 1, text: "下一条"}})
	if err := tt.RightClick(rowLabel(parent, LangZH)); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	if err := tt.Click("归档"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	if err := tt.Click("归档"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 3*time.Second, "failure", func() bool { return tt.HasText("没有归档。") })
	if containsKey(a.sidebarPrefs.Peek().Archived, key) || a.sessionStoppingPeek(key) {
		t.Fatalf("failed stop must leave the session unarchived and unmarked: %q", tt.Texts())
	}
	if len(a.compose.queues[key]) != 1 {
		t.Fatal("the held queue was not put back")
	}
}

func TestSessionInventoryArchiveIdleSessionDirectly(t *testing.T) {
	c, _ := newInventoryClient(twoDirtyFiles)
	for _, sess := range c.all() {
		c.setState(sess.ID, client.SessionIdle)
	}
	parent := c.session(invParent.ID)
	a, tt := newSidebarApp(t, c, LangZH)
	if err := tt.RightClick(rowLabel(parent, LangZH)); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	if err := tt.Click("归档"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	if tt.HasText("归档此会话？") {
		t.Fatalf("idle archive asked for confirmation: %q", tt.Texts())
	}
	if !containsKey(a.sidebarPrefs.Peek().Archived, parent.Key()) {
		t.Fatal("session was not archived")
	}
	if slices.ContainsFunc(c.recorded(), func(s string) bool { return strings.HasPrefix(s, "cancel:") }) {
		t.Fatal("idle archive cancelled a turn")
	}
}

func TestSessionInventoryDeleteFromMobileList(t *testing.T) {
	c, parent := newInventoryClient(twoDirtyFiles)
	parent.State = client.SessionWaitingApproval
	parent.CWD = "/Users/dev/workspace/Shoal/.worktrees/feat-x"
	c.sessions[0] = parent
	a := NewApp(c, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 390, 844)
	defer tt.Close()
	settleFrames(tt)
	if err := tt.RightClick(rowLabel(parent, LangZH)); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt)
	if err := tt.Click("删除…"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 3*time.Second, "worktree status", func() bool {
		return tt.HasText("工作树「feat-x」（分支 shoal/feat-x）会保留；它的 2 个未提交的文件留在工作树里。")
	})
	for _, want := range []string{"确定删除此会话？", "删除会停止运行中的回合 和 1 个运行中的子代理。", "同时删除工作树", "删除会话", "取消"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in %q", want, tt.Texts())
		}
	}
	dialog, _ := tt.Find("确定删除此会话？")
	if dialog.X < 0 || dialog.X+dialog.W > 390 {
		t.Fatalf("dialog overflows the narrow window: %+v", dialog)
	}
}

func queuedIDs(a *App, key client.SessionKey) []uint64 {
	var ids []uint64
	for _, m := range a.compose.queues[key] {
		ids = append(ids, m.id)
	}
	return ids
}

// A subagent may be given a worktree of its own that the confirmation never showed.
// Removing the root's worktree leaves it, changes and branch included, and says so.
func TestSessionInventoryDeleteKeepsSubagentWorktrees(t *testing.T) {
	c, parent := newInventoryClient(twoDirtyFiles)
	parent.CWD = "/Users/dev/workspace/Shoal/.worktrees/feat-x"
	c.sessions[0] = parent
	c.setCWD(invSub.ID, "/Users/dev/workspace/Shoal/.worktrees/sub-y")
	a, tt := openDeleteDialog(t, c, parent, LangZH, false)
	waitText(t, tt, "other worktrees", "子代理的另外 1 个工作树会保留。")
	waitText(t, tt, "git status", "工作树「feat-x」（分支 shoal/feat-x）会保留；它的 2 个未提交的文件留在工作树里。")
	if err := tt.Click("同时删除工作树"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("删除会话"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 3*time.Second, "deletion", func() bool { return !a.sessionDeletePending(parent.Key()) })
	calls := c.recorded()
	want := "delete:" + parent.ID + ":" + parent.CWD + ":" + string(protocol.WorktreeRemove)
	if !slices.Contains(calls, want) {
		t.Fatalf("the choice should name the worktree that was shown: %v", calls)
	}
	results := c.deleteResults()
	if len(results) != 1 || results[0].Worktree == nil || !results[0].Worktree.Removed || len(results[0].OtherWorktrees) != 1 {
		t.Fatalf("answers = %+v, want the removed worktree and the kept subagent worktree", results)
	}
	if r := results[0].OtherWorktrees[0]; !r.Kept || !strings.HasSuffix(r.Path, "/sub-y") {
		t.Fatalf("subagent worktree outcome = %+v", r)
	}
	waitText(t, tt, "kept subagent worktree", "工作树 sub-y 已保留。")
	if !tt.HasText("已删除工作树 feat-x 和分支 shoal/feat-x。") {
		t.Fatalf("missing the removal toast: %q", tt.Texts())
	}
}

// An Engine that takes no worktree choice gets none: the confirmation says what
// is at stake and that the cleanup settings decide, and a choice is refused before
// anything is stopped or deleted.
func TestSessionInventoryDeleteWithoutWorktreeChoice(t *testing.T) {
	c, parent := newInventoryClient(twoDirtyFiles)
	parent.CWD = "/Users/dev/workspace/Shoal/.worktrees/feat-x"
	c.sessions[0] = parent
	c.noChoice = true
	a, tt := openDeleteDialog(t, c, parent, LangZH, false)
	waitText(t, tt, "settings text", "工作树「feat-x」（分支 shoal/feat-x）有 2 个未提交的文件。")
	if !tt.HasText("连接的 Engine 不支持在删除时选择工作树的去留，工作树删除后按工作树清理设置处理。") || tt.HasText("同时删除工作树") || tt.HasText("会保留") {
		t.Fatalf("dialog: %q", tt.Texts())
	}
	// A choice that was asked for anyway stops nothing and deletes nothing.
	a.deleteSessionTree(parent, c.tree(parent.ID), parent.CWD, protocol.WorktreeKeep)
	settleFrames(tt)
	if calls := c.recorded(); slices.ContainsFunc(calls, func(s string) bool { return strings.HasPrefix(s, "cancel:") || strings.HasPrefix(s, "delete:") }) ||
		a.sessionDeletePending(parent.Key()) || a.sessionStoppingPeek(parent.Key()) {
		t.Fatalf("a refused choice must leave the tree alone: %v", calls)
	}
	if !tt.HasText("没有删除。") {
		t.Fatalf("missing the refusal toast: %q", tt.Texts())
	}
	// Confirming without a choice deletes by the settings, as the confirmation said.
	if err := tt.Click("删除会话"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 3*time.Second, "deletion", func() bool { return !a.sessionDeletePending(parent.Key()) })
	if want := "delete:" + parent.ID + "::"; !slices.Contains(c.recorded(), want) {
		t.Fatalf("plain delete not sent: %v", c.recorded())
	}
}

// The message leaving as the user confirms is delivered while the stop waits for
// it. When the stop then fails, it must not come back with the restored queue:
// only what was not delivered returns, held.
func TestSessionInventoryStopRestoresOnlyUndeliveredMessages(t *testing.T) {
	c, parent := newInventoryClient(twoDirtyFiles)
	c.setState(invParent.ID, client.SessionIdle)
	c.cancelErr[invSub.Key()] = errors.New("engine says no")
	a, tt := newSidebarApp(t, c, LangZH)
	key := parent.Key()
	a.compose.setQueue(key, []queuedMessage{{id: 1, text: "第一条"}, {id: 2, text: "第二条"}})
	gate := make(chan struct{})
	c.setSendGate(gate)
	a.sendQueued(key)
	if !a.compose.isSending(key) {
		t.Fatal("the first message should be leaving")
	}
	a.deleteSessionTree(parent, c.tree(parent.ID), "", "")
	settleFrames(tt)
	if !a.sessionDeletePending(key) || !a.sessionStoppingPeek(key) {
		t.Fatal("the tree should be marked deleting and stopping while a message is still leaving")
	}
	if slices.ContainsFunc(c.recorded(), func(s string) bool { return strings.HasPrefix(s, "cancel:") }) {
		t.Fatalf("the stop must wait for the message leaving: %v", c.recorded())
	}
	if a.dispatchMessage(key, "太迟", "", client.SendOptions{}, nil) {
		t.Fatal("dispatch refused while stopping")
	}
	// The Engine takes the first message: the real callback takes it out of the queue.
	c.setSendGate(nil)
	close(gate)
	waitForUI(t, tt, 3*time.Second, "stop failure", func() bool { return tt.HasText("没有删除。") })
	if ids := queuedIDs(a, key); !slices.Equal(ids, []uint64{2}) {
		t.Fatalf("restored queue = %v, want only the second message, which never left", ids)
	}
	if _, waiting := a.compose.waiting[key]; waiting {
		t.Fatal("the restored queue must be held, not waiting to send")
	}
	if a.sessionDeletePending(key) || a.sessionStoppingPeek(key) {
		t.Fatal("the marks should be cleared after the failed stop")
	}
	if !slices.Contains(c.recorded(), "cancel:"+invSub.ID) {
		t.Fatalf("the running subagent should have been cancelled after the send landed: %v", c.recorded())
	}
}

// A delete waits for a message leaving a side chat of the tree too, then stops
// every session of the tree, the side chat's new turn included.
func TestSessionInventoryDeleteWaitsForSideChatSend(t *testing.T) {
	c, parent := newInventoryClient(twoDirtyFiles)
	c.setState(invParent.ID, client.SessionIdle)
	c.setState(invSub.ID, client.SessionIdle)
	c.setState(invSide.ID, client.SessionIdle)
	a, tt := newSidebarApp(t, c, LangZH)
	side := invSide.Key()
	a.compose.setQueue(side, []queuedMessage{{id: 1, text: "侧聊的消息"}})
	gate := make(chan struct{})
	c.setSendGate(gate)
	a.sendQueued(side)
	a.deleteSessionTree(parent, c.tree(parent.ID), "", "")
	settleFrames(tt)
	if slices.ContainsFunc(c.recorded(), func(s string) bool { return strings.HasPrefix(s, "cancel:") }) {
		t.Fatalf("the stop must wait for the side chat's message: %v", c.recorded())
	}
	c.setSendGate(nil)
	close(gate)
	waitForUI(t, tt, 3*time.Second, "deletion", func() bool { return !a.sessionDeletePending(parent.Key()) })
	calls := c.recorded()
	for _, want := range []string{"cancel:" + invSide.ID, "delete:" + parent.ID + "::"} {
		if !slices.Contains(calls, want) {
			t.Fatalf("missing %s in %v", want, calls)
		}
	}
	// The parent was idle: nothing of its own to stop.
	if slices.Contains(calls, "cancel:"+invParent.ID) {
		t.Fatalf("an idle parent needs no cancel: %v", calls)
	}
	if tt.HasText("没有删除。") {
		t.Fatalf("unexpected failure toast: %q", tt.Texts())
	}
}

// Archiving is asked for while a message is still leaving, before its turn has
// started. The archive waits for it, then stops the turn it started and only then
// archives; the turn never outlives the archive.
func TestSessionInventoryArchiveWaitsForTurnToStart(t *testing.T) {
	c, parent := newInventoryClient(twoDirtyFiles)
	for _, sess := range c.all() {
		c.setState(sess.ID, client.SessionIdle)
	}
	a, tt := newSidebarApp(t, c, LangZH)
	key := parent.Key()
	a.compose.setQueue(key, []queuedMessage{{id: 1, text: "下一条"}})
	gate := make(chan struct{})
	c.setSendGate(gate)
	a.sendQueued(key)
	a.archiveStopping(parent)
	settleFrames(tt)
	if containsKey(a.sidebarPrefs.Peek().Archived, key) || slices.ContainsFunc(c.recorded(), func(s string) bool { return strings.HasPrefix(s, "cancel:") }) {
		t.Fatalf("archive must wait for the message leaving: %v", c.recorded())
	}
	c.setSendGate(nil)
	close(gate)
	waitForUI(t, tt, 3*time.Second, "archive", func() bool { return containsKey(a.sidebarPrefs.Peek().Archived, key) })
	calls := c.recorded()
	if !slices.Contains(calls, "send:"+parent.ID) || !slices.Contains(calls, "cancel:"+parent.ID) {
		t.Fatalf("the turn the message started must be cancelled before archiving: %v", calls)
	}
	if a.sessionStoppingPeek(key) || tt.HasText("没有归档。") {
		t.Fatalf("archive should have succeeded: %q", tt.Texts())
	}
}

// The root may work in the project root while a subagent was given a worktree of
// its own. The confirmation promises that worktree stays, so the delete carries a
// keep for the tree although no root worktree was shown.
func TestSessionInventoryDeleteKeepsSubagentWorktreesFromProjectRoot(t *testing.T) {
	c, parent := newInventoryClient(twoDirtyFiles)
	c.setCWD(invSub.ID, "/Users/dev/workspace/Shoal/.worktrees/sub-y")
	a, tt := openDeleteDialog(t, c, parent, LangZH, false)
	waitText(t, tt, "other worktrees", "子代理的另外 1 个工作树会保留。")
	if tt.HasText("同时删除工作树") || tt.HasText("工作树「") {
		t.Fatalf("the root has no worktree of its own: %q", tt.Texts())
	}
	if err := tt.Click("删除会话"); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 3*time.Second, "deletion", func() bool { return !a.sessionDeletePending(parent.Key()) })
	if want := "delete:" + parent.ID + "::" + string(protocol.WorktreeKeep); !slices.Contains(c.recorded(), want) {
		t.Fatalf("the delete should keep the tree's worktrees: %v", c.recorded())
	}
	results := c.deleteResults()
	if len(results) != 1 || results[0].Worktree != nil || len(results[0].OtherWorktrees) != 1 || !results[0].OtherWorktrees[0].Kept {
		t.Fatalf("answers = %+v, want the subagent worktree kept and no chosen one", results)
	}
	waitText(t, tt, "kept subagent worktree", "工作树 sub-y 已保留。")
}

// An Engine that takes no choice cleans every worktree of the tree by its
// settings, the subagents' included; the confirmation says that and promises nothing.
func TestSessionInventoryDeleteWithoutChoiceCoversSubagentWorktrees(t *testing.T) {
	c, parent := newInventoryClient(twoDirtyFiles)
	c.noChoice = true
	c.setCWD(invSub.ID, "/Users/dev/workspace/Shoal/.worktrees/sub-y")
	_, tt := openDeleteDialog(t, c, parent, LangZH, false)
	waitText(t, tt, "settings text", "子代理的另外 1 个工作树也按工作树清理设置处理。")
	if !tt.HasText("连接的 Engine 不支持在删除时选择工作树的去留，工作树删除后按工作树清理设置处理。") {
		t.Fatalf("dialog: %q", tt.Texts())
	}
	for _, absent := range []string{"会保留", "同时删除工作树", "工作树「"} {
		if tt.HasText(absent) {
			t.Fatalf("unexpected %q in %q", absent, tt.Texts())
		}
	}
}

// The Engine confirmed the deletion but said nothing of the chosen worktree. The
// session is gone either way: nothing of it is put back, and the worktree's fate
// is reported as unknown.
func TestSessionInventoryDeleteTreatsUnreportedWorktreeAsDeleted(t *testing.T) {
	c, parent := newInventoryClient(twoDirtyFiles)
	parent.CWD = "/Users/dev/workspace/Shoal/.worktrees/feat-x"
	c.sessions[0] = parent
	c.unreported = true
	a, tt := openDeleteDialog(t, c, parent, LangZH, true)
	waitText(t, tt, "tree", "3 个子会话会一起删除。")
	waitText(t, tt, "git status", "工作树「feat-x」（分支 shoal/feat-x）会保留；它的 2 个未提交的文件留在工作树里。")
	if err := tt.Click("删除会话"); err != nil {
		t.Fatal(err)
	}
	waitText(t, tt, "unknown outcome", "会话已删除，但 Shoal 没能确认工作树 feat-x 的结果。")
	key := parent.Key()
	if c.session(parent.ID).ID != "" || a.sessionDeletePending(key) || a.sessionStoppingPeek(key) {
		t.Fatalf("the session should be gone and unmarked: %v", c.recorded())
	}
	if len(a.compose.queues[key]) != 0 {
		t.Fatal("the queue of a deleted session must not be put back")
	}
	if tt.HasText("没有删除。") {
		t.Fatalf("a confirmed deletion is not a failed one: %q", tt.Texts())
	}
}

// The Engine finds the tree other than as the user confirmed it: nothing is
// deleted, the queue comes back held, and the user is asked to confirm again.
func TestSessionInventoryDeleteSaysConfirmAgainWhenTreeChanged(t *testing.T) {
	c, parent := newInventoryClient(twoDirtyFiles)
	c.treeChanged = true
	shortenStops(t)
	a, tt := openDeleteDialog(t, c, parent, LangZH, true)
	waitText(t, tt, "tree", "3 个子会话会一起删除。")
	if err := tt.Click("删除会话"); err != nil {
		t.Fatal(err)
	}
	waitText(t, tt, "refusal", "Shoal 没有删除这个会话。 会话的工作树和确认时不一样了，请重新确认。")
	key := parent.Key()
	if c.session(parent.ID).ID == "" || a.sessionDeletePending(key) || a.sessionStoppingPeek(key) {
		t.Fatal("a refused delete must leave the session and clear the marks")
	}
	if ids := queuedIDs(a, key); !slices.Equal(ids, []uint64{1}) {
		t.Fatalf("the queue should be back, %v", ids)
	}
	if tt.HasText("没能停下") {
		t.Fatalf("the work was stopped; the refusal is the Engine's: %q", tt.Texts())
	}
}

// From the confirmation to the end of the deletion, the whole tree is closed to
// new sends, the Engine's busy retries included. A failed delete opens it again,
// with what was left of the queue.
func TestSessionInventoryDeleteRefusesSendsUntilItIsOver(t *testing.T) {
	for _, tc := range []struct {
		name    string
		busy    bool
		wantErr string
	}{
		{name: "deleted"},
		{name: "busy until it gives up", busy: true, wantErr: "Shoal 没能停下这个会话的工作，没有删除。 回合没有停下。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			shortenStops(t)
			c, parent := newInventoryClient(twoDirtyFiles)
			c.busy = tc.busy
			a, tt := openDeleteDialog(t, c, parent, LangZH, true)
			root, side := parent.Key(), invSide.Key()
			a.compose.setQueue(side, []queuedMessage{{id: 7, text: "侧聊的"}})
			gate := make(chan struct{})
			c.setDeleteGate(gate)
			waitText(t, tt, "tree", "3 个子会话会一起删除。")
			if err := tt.Click("删除会话"); err != nil {
				t.Fatal(err)
			}
			waitForUI(t, tt, 3*time.Second, "delete in flight", func() bool {
				return slices.ContainsFunc(c.recorded(), func(s string) bool { return strings.HasPrefix(s, "delete:") })
			})
			// The turns were stopped; the deletion is in flight. Nothing may start anew,
			// neither in the root nor in a descendant.
			for _, key := range []client.SessionKey{root, side} {
				if a.dispatchMessage(key, "删除时的消息", "", client.SendOptions{}, nil) {
					t.Fatalf("a message was sent to %s while its tree was being deleted", key.SessionID)
				}
			}
			if slices.ContainsFunc(c.recorded(), func(s string) bool { return strings.HasPrefix(s, "send:") }) {
				t.Fatalf("the client received a send while the delete was pending: %v", c.recorded())
			}
			if !a.sessionStoppingPeek(root) || !a.sessionStoppingPeek(side) {
				t.Fatal("the tree should stay closed to sends while the deletion is in flight")
			}
			c.setDeleteGate(nil)
			close(gate)
			if tc.wantErr == "" {
				waitForUI(t, tt, 3*time.Second, "deletion", func() bool { return c.session(parent.ID).ID == "" && !a.sessionDeletePending(root) })
				if a.sessionStoppingPeek(root) {
					t.Fatal("the marks should be lifted once the deletion is over")
				}
				return
			}
			waitText(t, tt, "gave up", tc.wantErr)
			if a.sessionStoppingPeek(root) || a.sessionStoppingPeek(side) || a.sessionDeletePending(root) {
				t.Fatal("a failed delete must lift the marks")
			}
			if ids := queuedIDs(a, root); !slices.Equal(ids, []uint64{1}) || len(a.compose.queues[side]) != 1 {
				t.Fatalf("the remaining queues should be back: root %v, side %d", ids, len(a.compose.queues[side]))
			}
			// Sending works again.
			c.setState(parent.ID, client.SessionIdle)
			if !a.dispatchMessage(root, "之后的消息", "", client.SendOptions{}, nil) || !slices.Contains(c.recorded(), "send:"+parent.ID) {
				t.Fatal("sending should work again after a failed delete")
			}
		})
	}
}

// deleteSession deletes an idle session tree outright, the way tests do without
// a confirmation; the interface itself goes through deleteSessionTree.
func (a *App) deleteSession(key client.SessionKey) {
	d, ok := a.beginSessionDeletion(key, nil)
	if !ok {
		return
	}
	a.performSessionDeletion(d, "", protocol.WorktreeBySettings, nil, nil)
}

func containsKey(list []client.SessionKey, key client.SessionKey) bool {
	for _, k := range list {
		if k == key {
			return true
		}
	}
	return false
}

// Every counted line carries its own number: a one-variant without the verb would
// render Sprintf's "%!(EXTRA int=1)" in the dialog.
func TestSessionCountsRenderTheirNumber(t *testing.T) {
	cases := []struct {
		one, many         [2]string
		wantOne, wantMany [2]string
	}{
		{invQueuedOne, invQueuedMany,
			[2]string{"1 条排队消息", "1 queued message"},
			[2]string{"2 条排队消息", "2 queued messages"}},
		{invSubagentsOne, invSubagentsMany,
			[2]string{"1 个运行中的子代理", "1 running subagent"},
			[2]string{"2 个运行中的子代理", "2 running subagents"}},
		{invChildrenOne, invChildrenMany,
			[2]string{"1 个子会话会一起删除。", "1 child session is deleted with it."},
			[2]string{"2 个子会话会一起删除。", "2 child sessions are deleted with it."}},
		{invOtherWorktreesOne, invOtherWorktreesMany,
			[2]string{"子代理的另外 1 个工作树会保留。", "1 other worktree, made by a subagent, stays."},
			[2]string{"子代理的另外 2 个工作树会保留。", "2 other worktrees, made by subagents, stay."}},
		{invOtherWorktreesSettingsOne, invOtherWorktreesSettingsMany,
			[2]string{"子代理的另外 1 个工作树也按工作树清理设置处理。", "1 other worktree, made by a subagent, goes by the cleanup settings too."},
			[2]string{"子代理的另外 2 个工作树也按工作树清理设置处理。", "2 other worktrees, made by subagents, go by the cleanup settings too."}},
	}
	for _, tc := range cases {
		// Both variants take the count: a variant that spells out the number leaves
		// the count unconsumed, and Sprintf appends "%!(EXTRA int=…)" to the line.
		for _, variant := range [][2]string{tc.one, tc.many} {
			for _, text := range variant {
				if !strings.Contains(text, "%d") {
					t.Errorf("count variant %q takes no number", text)
				}
			}
		}
		for lang := range []Lang{LangZH, LangEN} {
			if got := inventoryCount(1, tc.one, tc.many, Lang(lang)); got != tc.wantOne[lang] {
				t.Errorf("lang %d, one: got %q, want %q", lang, got, tc.wantOne[lang])
			}
			if got := inventoryCount(2, tc.one, tc.many, Lang(lang)); got != tc.wantMany[lang] {
				t.Errorf("lang %d, many: got %q, want %q", lang, got, tc.wantMany[lang])
			}
		}
	}
}

func TestStoppedWorkJoinsItems(t *testing.T) {
	cases := []struct {
		inv  sessionInventory
		want [2]string
	}{
		{sessionInventory{running: true}, [2]string{"运行中的回合", "the running turn"}},
		{sessionInventory{queued: 2}, [2]string{"2 条排队消息", "2 queued messages"}},
		{sessionInventory{subagents: 1}, [2]string{"1 个运行中的子代理", "1 running subagent"}},
		{sessionInventory{running: true, queued: 1}, [2]string{"运行中的回合 和 1 条排队消息", "the running turn and 1 queued message"}},
		{sessionInventory{running: true, queued: 3, subagents: 2}, [2]string{"运行中的回合、3 条排队消息 和 2 个运行中的子代理", "the running turn, 3 queued messages and 2 running subagents"}},
	}
	for _, tc := range cases {
		if got := stoppedWork(tc.inv, LangZH); got != tc.want[0] {
			t.Errorf("zh: got %q, want %q", got, tc.want[0])
		}
		if got := stoppedWork(tc.inv, LangEN); got != tc.want[1] {
			t.Errorf("en: got %q, want %q", got, tc.want[1])
		}
	}
	if got := stoppedWork(sessionInventory{}, LangZH); got != "" {
		t.Errorf("nothing in flight: got %q", got)
	}
}

func TestWorktreeName(t *testing.T) {
	for in, want := range map[string]string{
		"/Users/dev/workspace/Shoal/.worktrees/feat-x": "feat-x",
		`C:\Users\dev\worktrees\feat-x`:                "feat-x",
		`C:\Users\dev\worktrees\feat-x\`:               "feat-x",
		"/srv/wt/":                                     "wt",
		"/":                                            "/",
	} {
		if got := worktreeName(in); got != want {
			t.Errorf("worktreeName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWorktreePlanText(t *testing.T) {
	dirty := worktreeStatus{known: true, files: 12, branch: "shoal/feat-x"}
	cases := []struct {
		status     worktreeStatus
		remove     bool
		keepBranch bool
		want       [2]string
	}{
		{worktreeStatus{loading: true}, false, false, [2]string{"正在检查工作树 feat-x…", "Checking worktree feat-x…"}},
		{worktreeStatus{}, false, false, [2]string{"工作树「feat-x」会保留；Shoal 没能确认它有没有未提交的文件。", "Worktree feat-x stays; Shoal couldn't confirm whether it has uncommitted files."}},
		{worktreeStatus{}, true, false, [2]string{"工作树「feat-x」会删除，里面未提交的更改会丢失。", "Worktree feat-x is deleted with any uncommitted changes in it."}},
		{worktreeStatus{known: true}, false, false, [2]string{"工作树「feat-x」会保留。", "Worktree feat-x stays."}},
		{worktreeStatus{known: true, files: 1}, false, false, [2]string{"工作树「feat-x」会保留；它的 1 个未提交的文件留在工作树里。", "Worktree feat-x stays; its 1 uncommitted file stays with it."}},
		{dirty, false, false, [2]string{"工作树「feat-x」（分支 shoal/feat-x）会保留；它的 12 个未提交的文件留在工作树里。", "Worktree feat-x (branch shoal/feat-x) stays; its 12 uncommitted files stay with it."}},
		{dirty, true, false, [2]string{"工作树「feat-x」（分支 shoal/feat-x）会删除，它的 12 个未提交的文件会丢失。分支已完全合并时一并删除。", "Worktree feat-x (branch shoal/feat-x) is deleted and its 12 uncommitted files are lost. The branch goes too once fully merged."}},
		{dirty, true, true, [2]string{"工作树「feat-x」（分支 shoal/feat-x）会删除，它的 12 个未提交的文件会丢失。分支保留。", "Worktree feat-x (branch shoal/feat-x) is deleted and its 12 uncommitted files are lost. The branch stays."}},
		{worktreeStatus{known: true, files: 1}, true, true, [2]string{"工作树「feat-x」会删除，它的 1 个未提交的文件会丢失。", "Worktree feat-x is deleted and its 1 uncommitted file is lost."}},
	}
	for _, tc := range cases {
		if got := worktreePlanText("feat-x", tc.status, tc.remove, tc.keepBranch, LangZH); got != tc.want[0] {
			t.Errorf("zh: got %q, want %q", got, tc.want[0])
		}
		if got := worktreePlanText("feat-x", tc.status, tc.remove, tc.keepBranch, LangEN); got != tc.want[1] {
			t.Errorf("en: got %q, want %q", got, tc.want[1])
		}
	}
}

func TestChildrenText(t *testing.T) {
	if got := childrenText(treeStatus{loading: true}, LangEN); got != "Counting the child sessions deleted with it…" {
		t.Errorf("loading: %q", got)
	}
	if got := childrenText(treeStatus{}, LangZH); got != "Shoal 没能确认会一起删除多少子会话。" {
		t.Errorf("unknown: %q", got)
	}
	if got := childrenText(treeStatus{known: true, tree: []client.Session{invParent}}, LangZH); got != "" {
		t.Errorf("no children: %q", got)
	}
	if got := childrenText(treeStatus{known: true, tree: []client.Session{invParent, invSub}}, LangEN); got != "1 child session is deleted with it." {
		t.Errorf("one: %q", got)
	}
}

func TestSessionInventoryFields(t *testing.T) {
	c, parent := newInventoryClient(twoDirtyFiles)
	parent.CWD = "/Users/dev/workspace/Shoal/.worktrees/feat-x"
	c.sessions[0] = parent
	a := NewApp(c, Options{Lang: LangZH})
	a.compose.setQueue(parent.Key(), []queuedMessage{{id: 1}, {id: 2}})
	inv := a.sessionInventory(parent)
	if !inv.running || inv.queued != 2 || inv.subagents != 1 || inv.unknown {
		t.Fatalf("parent inventory = %+v", inv)
	}
	if inv.worktree == nil || inv.worktree.name != "feat-x" {
		t.Fatalf("worktree = %+v", inv.worktree)
	}
	if sub := a.sessionInventory(invSub); sub.worktree != nil {
		t.Fatalf("subagent shares its parent's worktree, got %+v", sub.worktree)
	}
	tree, err := a.fetchSessionTree(context.Background(), parent)
	if err != nil || len(tree) != 4 || tree[0].Key() != parent.Key() {
		t.Fatalf("tree = %v, %v", tree, err)
	}
	c.offline = true
	a.refreshDirectory()
	if inv := a.sessionInventory(parent); !inv.unknown {
		t.Fatalf("offline host inventory = %+v", inv)
	}
}

func TestStopFailureText(t *testing.T) {
	if got := stopFailureText(errSendInFlight, sessionDelete, LangZH); got != "Shoal 没能停下这个会话的工作，没有删除。 一条排队消息还没发送完。" {
		t.Errorf("sending: %q", got)
	}
	if got := stopFailureText(errStopTimedOut, sessionArchive, LangEN); got != "Shoal couldn't stop this chat's work; it was not archived. The turns did not stop." {
		t.Errorf("archive: %q", got)
	}
	if got := stopFailureText(client.ErrSessionBusy, sessionDelete, LangEN); !strings.Contains(got, "it was not deleted.") || strings.Contains(got, "The turns") {
		t.Errorf("busy: %q", got)
	}
}

func seedDirtyEditorTab(a *App, key client.SessionKey, rel, content, edit string) {
	st := a.panelSessionFor("sess|" + key.HostID + "|" + key.SessionID)
	tab := newOpenFileTab(rel, editor.Pos{})
	tab.content.Set(content)
	tab.preview = newFileEditor(rel, content, editor.Pos{}, false, false)
	if edit != "" {
		editFileTabText(tab, edit)
	}
	tabs := append(slices.Clone(st.files.tabs.Peek()), tab)
	st.files.tabs.Set(tabs)
}

func TestSessionInventoryDeleteWarnsUnsavedEditorFiles(t *testing.T) {
	for _, tc := range []struct {
		lang       Lang
		wantSingle string
		wantTotal  string
	}{
		{
			lang:       LangZH,
			wantSingle: "编辑器中有 1 个未保存的文件，删除后这些修改将会丢失。",
			wantTotal:  "编辑器中有 2 个未保存的文件，删除后这些修改将会丢失。",
		},
		{
			lang:       LangEN,
			wantSingle: "1 unsaved file in the editor will lose its changes.",
			wantTotal:  "2 unsaved files in the editor will lose their changes.",
		},
	} {
		// 1. Single unsaved file on root session (plus one clean tab that must not be counted).
		c, parent := newInventoryClient(cleanWorktree)
		a, tt := newSidebarApp(t, c, tc.lang)
		seedDirtyEditorTab(a, parent.Key(), "main.go", "package main\n", "// dirty\n")
		seedDirtyEditorTab(a, parent.Key(), "clean.go", "package clean\n", "")
		if inv := a.sessionInventory(parent); inv.unsavedFiles != 1 {
			t.Fatalf("lang %d: inv.unsavedFiles = %d, want 1", tc.lang, inv.unsavedFiles)
		}
		if err := tt.RightClick(rowLabel(parent, tc.lang)); err != nil {
			t.Fatal(err)
		}
		settleFrames(tt)
		if err := tt.Click(sideDelete[tc.lang]); err != nil {
			t.Fatal(err)
		}
		waitText(t, tt, "single unsaved file warning", tc.wantSingle)

		// 2. Unsaved file on both root session and child session in the delete tree.
		c2, parent2 := newInventoryClient(cleanWorktree)
		a2, tt2 := newSidebarApp(t, c2, tc.lang)
		seedDirtyEditorTab(a2, parent2.Key(), "main.go", "package main\n", "// dirty root\n")
		seedDirtyEditorTab(a2, invSide.Key(), "side.go", "package side\n", "// dirty child\n")
		if err := tt2.RightClick(rowLabel(parent2, tc.lang)); err != nil {
			t.Fatal(err)
		}
		settleFrames(tt2)
		if err := tt2.Click(sideDelete[tc.lang]); err != nil {
			t.Fatal(err)
		}
		waitText(t, tt2, "tree unsaved files warning", tc.wantTotal)
		if u := tt2.Untracked(); len(u) > 0 {
			t.Fatalf("lang %d: untracked reads: %v", tc.lang, u)
		}
	}
}
