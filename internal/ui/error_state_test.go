package ui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

type flakyErrorClient struct {
	*historyTester
	mu           sync.Mutex
	repoErrs     map[string][]error
	repoDone     map[string]int
	repoBlocks   map[string]chan struct{}
	readText     string
	folderErrs   []error
	folderResult protocol.FolderListing
	worktreeErrs []error
	worktreeDone int
	worktrees    []client.Worktree
	extraHosts   []client.Host
}

func newFlakyErrorClient() *flakyErrorClient {
	return &flakyErrorClient{
		historyTester: &historyTester{panelTester: newPanelTester(client.NewMockClient(client.MockOptions{}))},
		repoErrs:      make(map[string][]error),
		repoDone:      make(map[string]int),
		repoBlocks:    make(map[string]chan struct{}),
		readText:      "# First version\n",
	}
}

func (c *flakyErrorClient) repoDoneCount(action string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.repoDone[action]
}

func (c *flakyErrorClient) worktreeDoneCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.worktreeDone
}

func (c *flakyErrorClient) popRepoErr(action string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	q := c.repoErrs[action]
	if len(q) == 0 {
		return nil
	}
	err := q[0]
	c.repoErrs[action] = q[1:]
	return err
}

func (c *flakyErrorClient) Repository(ctx context.Context, h string, p protocol.RepositoryRequest) (protocol.RepositoryResult, error) {
	c.mu.Lock()
	block := c.repoBlocks[p.Action]
	if block != nil {
		delete(c.repoBlocks, p.Action)
	}
	c.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return protocol.RepositoryResult{}, ctx.Err()
		}
	}
	defer func() {
		c.mu.Lock()
		c.repoDone[p.Action]++
		c.mu.Unlock()
	}()
	if err := c.popRepoErr(p.Action); err != nil {
		return protocol.RepositoryResult{}, err
	}
	if p.Action == "read" {
		c.mu.Lock()
		text := c.readText
		c.mu.Unlock()
		return protocol.RepositoryResult{After: text}, nil
	}
	return c.historyTester.Repository(ctx, h, p)
}

func (c *flakyErrorClient) Hosts() []client.Host {
	hosts := c.Client.Hosts()
	c.mu.Lock()
	extra := append([]client.Host(nil), c.extraHosts...)
	c.mu.Unlock()
	return append(hosts, extra...)
}

func (c *flakyErrorClient) ProjectFolders(ctx context.Context, hostID, dir string) (protocol.FolderListing, error) {
	c.mu.Lock()
	var err error
	if len(c.folderErrs) > 0 {
		err = c.folderErrs[0]
		c.folderErrs = c.folderErrs[1:]
	}
	res := c.folderResult
	c.mu.Unlock()
	if err != nil {
		return protocol.FolderListing{}, err
	}
	if res.Path != "" || len(res.Folders) > 0 {
		return res, nil
	}
	return c.Client.ProjectFolders(ctx, hostID, dir)
}

func (c *flakyErrorClient) Worktrees(ctx context.Context, hostID, workspaceID string) ([]client.Worktree, error) {
	defer func() {
		c.mu.Lock()
		c.worktreeDone++
		c.mu.Unlock()
	}()
	c.mu.Lock()
	var err error
	if len(c.worktreeErrs) > 0 {
		err = c.worktreeErrs[0]
		c.worktreeErrs = c.worktreeErrs[1:]
	}
	wt := append([]client.Worktree(nil), c.worktrees...)
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if len(wt) > 0 {
		return wt, nil
	}
	if mgr, ok := c.Client.(client.SessionLocationManager); ok {
		return mgr.Worktrees(ctx, hostID, workspaceID)
	}
	return nil, nil
}

func TestGitHubViewAndDiffErrorStateRetry(t *testing.T) {
	c := newFlakyErrorClient()
	c.repoErrs["github.view"] = []error{client.ErrHostOffline}
	c.repoErrs["github.diff"] = []error{client.ErrHostOffline}

	a := NewApp(c, Options{Lang: LangEN})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	st := a.panelSessionFor(a.activePanelScopePeek())
	const pr = "https://github.com/a/b/pull/142"
	st.openGitHub(pr)
	d := st.findTabByID(pr).github
	a.inspectorOpen.Set(true)
	settlePanelAnim(tt)

	wantDetail := copyEN.ErrHostOffline
	waitForUI(t, tt, 2*time.Second, "github view error", func() bool {
		return tt.HasText("Couldn't load pull request") && tt.HasText(wantDetail) && tt.HasText("Retry")
	})
	if !tt.HasText("a/b #142") {
		t.Fatalf("URL header missing on error state: %v", tt.Texts())
	}
	if tt.HasText(client.ErrHostOffline.Error()) {
		t.Fatalf("raw error string leaked to UI: %v", tt.Texts())
	}

	if err := tt.Click("Retry"); err != nil {
		t.Fatalf("click Retry on PR view: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "github view recovered", func() bool {
		return d.item.Peek() != nil && tt.HasText("Review title")
	})

	// Switch to Code tab and verify no premature error flash on the first frame,
	// then diff error state + retry recovery.
	d.page.Set(1)
	tt.Frame()
	if tt.HasText("Couldn't load diff") && d.diffErr.Peek() == "" {
		t.Fatalf("Code tab flashed error state before diff request failed: %v", tt.Texts())
	}
	waitForUI(t, tt, 2*time.Second, "github diff error", func() bool {
		return tt.HasText("Couldn't load diff") && tt.HasText(wantDetail) && tt.HasText("Retry")
	})
	if err := tt.Click("Retry"); err != nil {
		t.Fatalf("click Retry on PR diff: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "github diff recovered", func() bool {
		return d.patch.Peek() != nil && !tt.HasText("Couldn't load diff")
	})

	// Switching to Code tab while a view refresh is in flight should queue pendingDiff
	// and load the diff once busy clears, without showing a false error state.
	d.page.Set(0)
	settleFrames(tt)
	releaseView := make(chan struct{})
	c.mu.Lock()
	c.repoBlocks["github.view"] = releaseView
	c.mu.Unlock()
	if err := tt.Click("Refresh"); err != nil {
		t.Fatalf("click Refresh on PR view: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "github view refresh busy", func() bool {
		return d.busy.Peek()
	})
	d.page.Set(1)
	settleFrames(tt)
	close(releaseView)
	waitForUI(t, tt, 2*time.Second, "pending github diff loaded", func() bool {
		return d.patch.Peek() != nil && !d.busy.Peek() && !tt.HasText("Couldn't load diff")
	})
}

func TestFilesPanelErrorStateRetryAndPreviewRefresh(t *testing.T) {
	c := newFlakyErrorClient()
	c.repoErrs["files"] = []error{client.ErrHostOffline}
	c.repoErrs["read"] = []error{client.ErrHostOffline}

	a := NewApp(c, Options{Lang: LangEN})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	if err := tt.Click("Right sidebar"); err != nil {
		t.Fatalf("open right sidebar: %v", err)
	}
	settlePanelAnim(tt)
	if err := tt.Click("Files"); err != nil {
		t.Fatalf("open files tab: %v", err)
	}
	settlePanelAnim(tt)

	wantDetail := copyEN.ErrHostOffline
	waitForUI(t, tt, 2*time.Second, "dir error state", func() bool {
		return tt.HasText("Couldn't load folder") && tt.HasText(wantDetail) && tt.HasText("Retry")
	})
	if tt.HasText(client.ErrHostOffline.Error()) {
		t.Fatalf("raw error leaked in files dir error: %v", tt.Texts())
	}

	if err := tt.Click("Retry"); err != nil {
		t.Fatalf("click Retry on dir error: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "dir recovered", func() bool { return tt.HasText("README.md") })

	if err := tt.Click("README.md"); err != nil {
		t.Fatalf("click README.md: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "file error state", func() bool {
		return tt.HasText("Couldn't load file") && tt.HasText(wantDetail) && tt.HasText("Retry")
	})

	if err := tt.Click("Retry"); err != nil {
		t.Fatalf("click Retry on file error: %v", err)
	}
	fs := a.panelSessionFor(a.activePanelScopePeek()).files
	waitForUI(t, tt, 2*time.Second, "file recovered", func() bool {
		return !fs.loadingFile.Peek() && fs.fileContent.Peek() == "# First version\n"
	})

	// Update file content and reload via More file actions menu.
	c.mu.Lock()
	c.readText = "# Updated version\n"
	c.mu.Unlock()
	if err := tt.Click("More file actions"); err != nil {
		t.Fatalf("click More file actions: %v\ntexts=%v", err, tt.Texts())
	}
	settlePanelAnim(tt)
	if err := tt.Click("Reload file"); err != nil {
		t.Fatalf("click Reload file: %v\ntexts=%v", err, tt.Texts())
	}
	waitForUI(t, tt, 2*time.Second, "file refreshed", func() bool {
		return !fs.loadingFile.Peek() && fs.fileContent.Peek() == "# Updated version\n"
	})
}

func TestGitPatchErrorStateRetryInlineAndFullPane(t *testing.T) {
	for _, tc := range []struct {
		name   string
		inline bool
	}{
		{name: "inline", inline: true},
		{name: "full_pane", inline: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newFlakyErrorClient()
			c.repoErrs["diff"] = []error{client.ErrHostOffline}

			a := NewApp(c, Options{Lang: LangEN})
			g := newPanelGitState(false)
			tt := newUITester(t, func() {
				a.ctx = myui.Current()
				p := &workspacePanel{App: a, panelTarget: myui.Untrack(a.currentPanelTarget)}
				myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					p.gitPatch(g, "src/demo.go", tc.inline, "1111111")
				})
			}, 560, 420)
			defer tt.Close()

			wantDetail := copyEN.ErrHostOffline
			waitForUI(t, tt, 2*time.Second, "patch error", func() bool {
				return tt.HasText("Couldn't load diff") && tt.HasText(wantDetail) && tt.HasText("Retry")
			})
			if tt.HasText(client.ErrHostOffline.Error()) {
				t.Fatalf("raw error leaked in gitPatch: %v", tt.Texts())
			}

			if err := tt.Click("Retry"); err != nil {
				t.Fatalf("click Retry in gitPatch: %v", err)
			}
			waitForUI(t, tt, 2*time.Second, "patch recovered", func() bool {
				return c.repoDoneCount("diff") >= 2 &&
					!tt.HasText("Loading diff…") &&
					!tt.HasText("Couldn't load diff") &&
					!tt.HasText("Retry")
			})
			if tt.HasText("Empty file") || tt.HasText("No textual changes") {
				t.Fatalf("expected non-empty diff view after retry, got texts=%v", tt.Texts())
			}
			assertNoFloatingOwnedWrites(t, tt)
		})
	}
}

func TestGitHistoryAndRevisionErrorStateRetry(t *testing.T) {
	c := newFlakyErrorClient()
	c.repoErrs["history"] = []error{client.ErrHostOffline}
	c.repoErrs["revision"] = []error{client.ErrHostOffline}

	a := NewApp(c, Options{Lang: LangEN})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	if err := tt.Click("Right sidebar"); err != nil {
		t.Fatalf("open right sidebar: %v", err)
	}
	settlePanelAnim(tt)
	if err := tt.Click("History"); err != nil {
		t.Fatalf("open history tab: %v", err)
	}
	settlePanelAnim(tt)

	wantDetail := copyEN.ErrHostOffline
	waitForUI(t, tt, 2*time.Second, "history error", func() bool {
		return tt.HasText("Couldn't load commit history") && tt.HasText(wantDetail) && tt.HasText("Retry")
	})
	if tt.HasText("No commits yet") {
		t.Fatalf("history failure mislabeled as empty state: %v", tt.Texts())
	}

	if err := tt.Click("Retry"); err != nil {
		t.Fatalf("click Retry on history: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "history recovered", func() bool {
		return tt.HasText("fix (#290)")
	})

	// Open revision detail tab and verify revision error state + retry.
	if err := tt.Click("fix (#290)"); err != nil {
		t.Fatalf("open commit detail: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "revision error", func() bool {
		return tt.HasText("Couldn't load commit") && tt.HasText(wantDetail) && tt.HasText("Retry")
	})
	if err := tt.Click("Retry"); err != nil {
		t.Fatalf("click Retry on revision: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "revision recovered", func() bool {
		return !tt.HasText("Couldn't load commit") && tt.HasText("src/demo.go")
	})
}

func TestProjectPickerFolderErrorStateRetry(t *testing.T) {
	c := newFlakyErrorClient()
	c.extraHosts = []client.Host{{
		ID:        "remote-linux",
		Name:      "Linux Box",
		Kind:      client.HostRemote,
		ConnState: client.ConnConnected,
	}}
	// Verify long multi-line error messages keep the Retry button clickable inside the compact container.
	c.folderErrs = []error{
		client.ErrHostOffline,
		errors.New("permission denied while scanning /home/dev/very/long/nested/workspace/directory/path/that/wraps/across/multiple/lines/in/the/picker/dialog"),
	}
	c.folderResult = protocol.FolderListing{
		Path:    "/home/dev/work",
		Folders: []protocol.ProjectFolder{{Name: "shoal-repo", Path: "/home/dev/work/shoal-repo", Repository: true}},
	}

	a := NewApp(c, Options{Lang: LangEN})
	tt := newUITester(t, a.View, 1100, 740)
	defer tt.Close()
	settleFrames(tt)

	a.openProjectPicker("remote-linux", true, false)
	wantDetail := copyEN.ErrHostOffline
	waitForUI(t, tt, 2*time.Second, "folder error", func() bool {
		return tt.HasText("Could not read folder") && tt.HasText(wantDetail) && tt.HasText("Retry")
	})
	if tt.HasText(client.ErrHostOffline.Error()) {
		t.Fatalf("raw error leaked in project picker: %v", tt.Texts())
	}

	if err := tt.Click("Retry"); err != nil {
		t.Fatalf("click Retry in project picker: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "long folder error", func() bool {
		return tt.HasText("Could not read folder") && tt.HasText("Retry") && !tt.HasText(wantDetail)
	})
	if err := tt.Click("Retry"); err != nil {
		t.Fatalf("click Retry on long folder error in project picker: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "folder recovered", func() bool {
		return tt.HasText("shoal-repo")
	})
}

func TestLocationPickerBranchErrorStateRetry(t *testing.T) {
	c := newFlakyErrorClient()
	a := NewApp(c, Options{Lang: LangEN})
	a.createSession("local-mac", "", false)
	ws := a.currentWorkspace()
	// Fail both the initial mount fetch and the auto-retry on opening the popover,
	// then succeed when the user clicks the inline Retry button inside the popover.
	c.worktreeErrs = []error{client.ErrHostOffline, client.ErrHostOffline}
	c.worktrees = []client.Worktree{{
		Path:     ws.RootPath,
		Branch:   "main",
		Branches: []string{"main", "feature/error-states"},
	}}

	tt := newUITester(t, func() {
		a.ctx = myui.Current()
		myui.Column().Style(s.Width(900), s.Height(600), s.Justify(s.End), s.Padding(12)).Children(a.composerLocationButton)
	}, 1024, 768)
	defer tt.Close()
	waitForUI(t, tt, 2*time.Second, "initial worktrees fetch completed", func() bool {
		return c.worktreeDoneCount() >= 1
	})
	settleFrames(tt)

	trigRect := locationTriggerRect(t, tt)
	tt.ClickAt(trigRect.Center())
	settleFrames(tt)

	wantDetail := copyEN.ErrHostOffline
	waitForUI(t, tt, 2*time.Second, "branch error", func() bool {
		return c.worktreeDoneCount() >= 2 &&
			tt.HasText("Couldn't read the branches") &&
			tt.HasText(wantDetail) &&
			tt.HasText("Retry")
	})
	if tt.HasText(client.ErrHostOffline.Error()) {
		t.Fatalf("raw error leaked in location picker: %v", tt.Texts())
	}

	if err := tt.Click("Retry"); err != nil {
		t.Fatalf("click Retry in location picker: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "branches recovered", func() bool {
		return tt.HasText("feature/error-states")
	})
}

type stubNetErr struct {
	msg     string
	timeout bool
}

func (e stubNetErr) Error() string   { return e.msg }
func (e stubNetErr) Timeout() bool   { return e.timeout }
func (e stubNetErr) Temporary() bool { return false }

func TestFormatClientErrCategories(t *testing.T) {
	if got := formatClientErr(copyZH, nil); got != "" {
		t.Fatalf("formatClientErr(nil) = %q, want empty", got)
	}

	cases := []struct {
		name   string
		err    error
		wantZH string
		wantEN string
	}{
		{
			name:   "host offline sentinel",
			err:    client.ErrHostOffline,
			wantZH: copyZH.ErrHostOffline,
			wantEN: copyEN.ErrHostOffline,
		},
		{
			name:   "session busy sentinel",
			err:    client.ErrSessionBusy,
			wantZH: copyZH.ErrSessionBusy,
			wantEN: copyEN.ErrSessionBusy,
		},
		{
			name:   "host not found sentinel",
			err:    client.ErrHostNotFound,
			wantZH: copyZH.ErrNotFound,
			wantEN: copyEN.ErrNotFound,
		},
		{
			name:   "session not found sentinel",
			err:    client.ErrSessionNotFound,
			wantZH: copyZH.ErrNotFound,
			wantEN: copyEN.ErrNotFound,
		},
		{
			name:   "approval missing sentinel",
			err:    client.ErrApprovalMissing,
			wantZH: copyZH.ErrNotFound,
			wantEN: copyEN.ErrNotFound,
		},
		{
			name:   "provider unavailable sentinel",
			err:    client.ErrProviderUnavailable,
			wantZH: copyZH.ErrProviderUnavailable,
			wantEN: copyEN.ErrProviderUnavailable,
		},
		{
			name:   "workspace required sentinel",
			err:    client.ErrWorkspaceRequired,
			wantZH: copyZH.ErrWorkspaceRequired,
			wantEN: copyEN.ErrWorkspaceRequired,
		},
		{
			name:   "file conflict sentinel",
			err:    client.ErrFileConflict,
			wantZH: copyZH.ErrFileConflict,
			wantEN: copyEN.ErrFileConflict,
		},
		{
			name:   "request superseded sentinel",
			err:    client.ErrRequestSuperseded,
			wantZH: copyZH.ErrCanceled,
			wantEN: copyEN.ErrCanceled,
		},
		{
			name:   "rpc unauthorized admin credentials",
			err:    &protocol.RPCError{Code: protocol.ErrCodeUnauthorized, Message: "device management requires local loopback admin credentials"},
			wantZH: copyZH.ErrPermission,
			wantEN: copyEN.ErrPermission,
		},
		{
			name:   "rpc unauthorized terminal open",
			err:    &protocol.RPCError{Code: protocol.ErrCodeUnauthorized, Message: "this device is not allowed to open terminals"},
			wantZH: copyZH.ErrPermission,
			wantEN: copyEN.ErrPermission,
		},
		{
			name:   "rpc terminal limit",
			err:    &protocol.RPCError{Code: protocol.ErrCodeTerminalLimit, Message: "terminal limit reached"},
			wantZH: copyZH.ErrTerminalUnavailable,
			wantEN: copyEN.ErrTerminalUnavailable,
		},
		{
			name:   "rpc terminal busy",
			err:    &protocol.RPCError{Code: protocol.ErrCodeTerminalBusy, Message: "terminal busy"},
			wantZH: copyZH.ErrTerminalUnavailable,
			wantEN: copyEN.ErrTerminalUnavailable,
		},
		{
			name:   "context deadline exceeded",
			err:    fmt.Errorf("rpc call failed: %w", context.DeadlineExceeded),
			wantZH: copyZH.ErrTimeout,
			wantEN: copyEN.ErrTimeout,
		},
		{
			name:   "network timeout error",
			err:    stubNetErr{msg: "dial tcp 10.0.0.2:7420: i/o timeout", timeout: true},
			wantZH: copyZH.ErrTimeout,
			wantEN: copyEN.ErrTimeout,
		},
		{
			name:   "context canceled",
			err:    fmt.Errorf("aborted: %w", context.Canceled),
			wantZH: copyZH.ErrCanceled,
			wantEN: copyEN.ErrCanceled,
		},
		{
			name:   "network non-timeout error",
			err:    stubNetErr{msg: "dial tcp 10.0.0.2:7420: connect: connection refused", timeout: false},
			wantZH: copyZH.ErrNetwork,
			wantEN: copyEN.ErrNetwork,
		},
		{
			name:   "io EOF",
			err:    fmt.Errorf("read frame: %w", io.EOF),
			wantZH: copyZH.ErrNetwork,
			wantEN: copyEN.ErrNetwork,
		},
		{
			name:   "net closed",
			err:    fmt.Errorf("write frame: %w", net.ErrClosed),
			wantZH: copyZH.ErrNetwork,
			wantEN: copyEN.ErrNetwork,
		},
		{
			name:   "connection reset message",
			err:    errors.New("read tcp 127.0.0.1:50000: connection reset by peer"),
			wantZH: copyZH.ErrNetwork,
			wantEN: copyEN.ErrNetwork,
		},
		{
			name:   "file not exist",
			err:    fmt.Errorf("stat /secret/path: %w", os.ErrNotExist),
			wantZH: copyZH.ErrFileNotFound,
			wantEN: copyEN.ErrFileNotFound,
		},
		{
			name:   "permission denied",
			err:    fmt.Errorf("open /etc/shadow: %w", os.ErrPermission),
			wantZH: copyZH.ErrPermission,
			wantEN: copyEN.ErrPermission,
		},
		{
			name:   "branch tracking conflict",
			err:    errors.New(`invalid conversation location: branch "main" already tracks "origin/main" (conflicts with "upstream/main")`),
			wantZH: copyZH.ErrBranchTrackingConflict,
			wantEN: copyEN.ErrBranchTrackingConflict,
		},
		{
			name:   "branch exists without upstream",
			err:    errors.New(`invalid conversation location: branch "demo" already exists without tracking "origin/demo"`),
			wantZH: copyZH.ErrBranchTrackingConflict,
			wantEN: copyEN.ErrBranchTrackingConflict,
		},
		{
			name:   "branch local changes overwrite",
			err:    errors.New("error: Your local changes to the following files would be overwritten by checkout"),
			wantZH: copyZH.ErrBranchLocalChanges,
			wantEN: copyEN.ErrBranchLocalChanges,
		},
		{
			name:   "branch used by worktree",
			err:    errors.New("fatal: 'main' is already used by worktree at '/tmp/wt'"),
			wantZH: copyZH.ErrBranchWorktreeInUse,
			wantEN: copyEN.ErrBranchWorktreeInUse,
		},
		{
			name:   "arbitrary unknown error",
			err:    errors.New("rpc code 500: internal sqlite constraint violation"),
			wantZH: copyZH.ErrUnexpected,
			wantEN: copyEN.ErrUnexpected,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := tc.err.Error()
			gotZH := formatClientErr(copyZH, tc.err)
			if gotZH != tc.wantZH {
				t.Fatalf("ZH = %q, want %q", gotZH, tc.wantZH)
			}
			if strings.Contains(gotZH, raw) {
				t.Fatalf("ZH output leaked raw error %q: %q", raw, gotZH)
			}
			gotEN := formatClientErr(copyEN, tc.err)
			if gotEN != tc.wantEN {
				t.Fatalf("EN = %q, want %q", gotEN, tc.wantEN)
			}
			if strings.Contains(gotEN, raw) {
				t.Fatalf("EN output leaked raw error %q: %q", raw, gotEN)
			}
		})
	}
}

type failingProviderClient struct {
	*client.MockClient
	configureErr error
	installErr   error
}

func (c *failingProviderClient) ConfigureProvider(context.Context, string, client.Provider, string) (client.ProviderCapability, error) {
	return client.ProviderCapability{}, c.configureErr
}

func (c *failingProviderClient) InstallProvider(context.Context, string, client.Provider) (client.ProviderCapability, error) {
	return client.ProviderCapability{}, c.installErr
}

func (c *failingProviderClient) RefreshProviders(context.Context, string) ([]client.ProviderCapability, error) {
	return nil, nil
}

func TestProviderConfigAndInstallErrorFormatting(t *testing.T) {
	rawConfigErr := "rpc error 500: exec /bad/path failed"
	rawInstallErr := "exit status 127: npm not found on host"
	fc := &failingProviderClient{
		MockClient:   client.NewMockClient(client.MockOptions{}),
		configureErr: errors.New(rawConfigErr),
		installErr:   fmt.Errorf("install timed out: %w", context.DeadlineExceeded),
	}
	a := NewApp(fc, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1180, 760)
	defer tt.Close()
	settleFrames(tt)

	a.configBinPath.Set("/custom/bin/codex")
	a.saveProviderBinaryPath(client.ProviderCodex)
	waitForUI(t, tt, 2*time.Second, "configure provider error toast", func() bool {
		return !a.configBinSaving.Peek() && tt.HasText(copyZH.ErrUnexpected)
	})
	if tt.HasText(rawConfigErr) {
		t.Fatalf("raw ConfigureProvider error leaked to UI: %v", tt.Texts())
	}

	a.ctx.CloseToast("")
	tt.Frame()

	a.installProviderNow(client.ProviderCodex)
	waitForUI(t, tt, 2*time.Second, "install provider timeout toast", func() bool {
		return a.installingProvider.Peek() == "" && tt.HasText(copyZH.ErrTimeout)
	})
	if tt.HasText(rawInstallErr) || tt.HasText(context.DeadlineExceeded.Error()) {
		t.Fatalf("raw InstallProvider error leaked to UI: %v", tt.Texts())
	}
}

func TestFilesPanelOpenWithDefaultAppErrorFormatting(t *testing.T) {
	cases := []struct {
		name    string
		openErr error
		want    string
	}{
		{name: "not exist", openErr: fmt.Errorf("stat /tmp/missing: %w", os.ErrNotExist), want: copyEN.ErrFileNotFound},
		{name: "permission", openErr: fmt.Errorf("open /tmp/locked: %w", os.ErrPermission), want: copyEN.ErrPermission},
		{name: "default app launch failure", openErr: errors.New("exit status 1: xdg-open failed"), want: copyEN.ErrOpenDefaultApp},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := NewApp(newPanelTester(client.NewMockClient(client.MockOptions{})), Options{
				Lang:       LangEN,
				RevealPath: func(string) {},
				OpenPath:   func(string) error { return tc.openErr },
			})
			tt := newUITester(t, a.View, 1400, 840)
			defer tt.Close()
			settleFrames(tt)

			if err := tt.Click("Right sidebar"); err != nil {
				t.Fatalf("open right sidebar: %v", err)
			}
			settlePanelAnim(tt)
			if err := tt.Click("Files"); err != nil {
				t.Fatalf("open files tab: %v", err)
			}
			settlePanelAnim(tt)
			if err := tt.Click("Expand panel"); err != nil {
				t.Fatalf("expand panel: %v", err)
			}
			settlePanelAnim(tt)
			waitForUI(t, tt, 2*time.Second, "files loaded", func() bool { return tt.HasText("README.md") })
			if err := tt.Click("README.md"); err != nil {
				t.Fatalf("click README.md: %v", err)
			}
			waitForUI(t, tt, 2*time.Second, "more menu ready", func() bool { return tt.HasExactText("More file actions") })
			if err := tt.Click("More file actions"); err != nil {
				t.Fatalf("click More file actions: %v", err)
			}
			waitForUI(t, tt, 2*time.Second, "default app option", func() bool { return tt.HasText("Open with default app") })
			if err := tt.Click("Open with default app"); err != nil {
				t.Fatalf("click Open with default app: %v", err)
			}
			waitForUI(t, tt, 2*time.Second, "open error toast", func() bool { return tt.HasText(tc.want) })
			if tt.HasText(tc.openErr.Error()) {
				t.Fatalf("raw openPath error leaked to UI: %v", tt.Texts())
			}
		})
	}
}

func TestTerminalOpenErrorFormatting(t *testing.T) {
	host := newFakeTerminalHost()
	mc := client.NewMockClient(client.MockOptions{})
	c := &hostedPanelClient{panelTester: newPanelTester(mc), host: host}
	a := NewApp(c, Options{Lang: LangEN})
	tt := newUITester(t, a.View, 1380, 860)
	defer tt.Close()
	settleFrames(tt)

	// Select the remote session so the terminal tab uses hosted OpenTerminal.
	a.selectSession(client.SessionKey{HostID: "nas-linux", SessionID: "sess-remote-edge"}, false)
	settleFrames(tt)

	rawErr := fmt.Errorf("rpc dial failed: %w", context.DeadlineExceeded)
	host.refuse(rawErr)

	if err := tt.Click("Right sidebar"); err != nil {
		t.Fatalf("open right sidebar: %v", err)
	}
	settlePanelAnim(tt)
	if err := tt.Click("Terminal"); err != nil {
		t.Fatalf("open terminal tab: %v", err)
	}
	settlePanelAnim(tt)

	waitForUI(t, tt, 3*time.Second, "terminal timeout error", func() bool {
		return tt.HasText(copyEN.ErrTimeout) && tt.HasText("Retry")
	})
	if tt.HasText(rawErr.Error()) {
		t.Fatalf("raw terminal open error leaked to UI: %v", tt.Texts())
	}
}

type failingTrustSaveClient struct {
	*client.MockClient
	saveErr error
}

func (c *failingTrustSaveClient) SetWorkspacePiTrust(context.Context, string, string, protocol.ProjectTrust) (client.Workspace, error) {
	return client.Workspace{}, c.saveErr
}

func TestProjectTrustSaveErrorFormatting(t *testing.T) {
	rawErr := errors.New("rpc status 503: trust store locked")
	fc := &failingTrustSaveClient{
		MockClient: client.NewMockClient(client.MockOptions{}),
		saveErr:    rawErr,
	}
	a := NewApp(fc, Options{Lang: LangEN})
	tt := newUITester(t, a.View, 1180, 760)
	defer tt.Close()
	settleFrames(tt)

	want := trustSaveFailed[LangEN] + ": " + copyEN.ErrUnexpected
	a.resolveProjectTrust(projectTrustAsk{HostID: "local-mac", WorkspaceID: "ws-1"}, true)
	waitForUI(t, tt, 2*time.Second, "resolveProjectTrust error toast", func() bool {
		return tt.HasText(want)
	})
	if tt.HasText(rawErr.Error()) {
		t.Fatalf("raw resolveProjectTrust error leaked to UI: %v", tt.Texts())
	}

	a.ctx.CloseToast("")
	tt.Frame()

	fc.saveErr = context.DeadlineExceeded
	wantTimeout := trustSaveFailed[LangEN] + ": " + copyEN.ErrTimeout
	a.setProjectTrust("local-mac", "ws-1", protocol.ProjectTrustTrusted)
	waitForUI(t, tt, 2*time.Second, "setProjectTrust timeout toast", func() bool {
		return tt.HasText(wantTimeout)
	})
	if tt.HasText(context.DeadlineExceeded.Error()) {
		t.Fatalf("raw setProjectTrust error leaked to UI: %v", tt.Texts())
	}
}

func TestClassifyGitErrorOtherFriendlyDetail(t *testing.T) {
	raw := "fatal: unknown git subsystem error 0xdeadbeef\nstack line 2"
	err := errors.New(raw)

	zh := classifyGitError(err, LangZH)
	if zh.kind != gitErrOther {
		t.Fatalf("ZH kind = %v, want gitErrOther", zh.kind)
	}
	if strings.Contains(zh.detail, "0xdeadbeef") || strings.Contains(zh.detail, "fatal:") {
		t.Fatalf("ZH gitErrOther detail leaked raw error: %q", zh.detail)
	}
	if strings.Contains(zh.detail, "展开查看详情") {
		t.Fatalf("ZH gitErrOther detail should not mention expand details (also shown in toasts): %q", zh.detail)
	}
	if zh.raw != raw {
		t.Fatalf("ZH gitErrOther raw = %q, want %q", zh.raw, raw)
	}

	en := classifyGitError(err, LangEN)
	if en.kind != gitErrOther {
		t.Fatalf("EN kind = %v, want gitErrOther", en.kind)
	}
	if strings.Contains(en.detail, "0xdeadbeef") || strings.Contains(en.detail, "fatal:") {
		t.Fatalf("EN gitErrOther detail leaked raw error: %q", en.detail)
	}
	if strings.Contains(en.detail, "expand details") {
		t.Fatalf("EN gitErrOther detail should not mention expand details (also shown in toasts): %q", en.detail)
	}
	if en.raw != raw {
		t.Fatalf("EN gitErrOther raw = %q, want %q", en.raw, raw)
	}
}

func TestClassifyGitErrorBranchConflicts(t *testing.T) {
	cases := []struct {
		name      string
		err       error
		wantTitle [2]string
	}{
		{
			name:      "upstream tracking mismatch",
			err:       errors.New(`invalid conversation location: branch "main" already tracks "origin/main" (conflicts with "upstream/main")`),
			wantTitle: [2]string{"分支跟踪目标冲突", "Branch tracking conflict"},
		},
		{
			name:      "local branch without upstream",
			err:       errors.New(`invalid conversation location: branch "main" already exists without tracking "upstream/main"`),
			wantTitle: [2]string{"分支跟踪目标冲突", "Branch tracking conflict"},
		},
		{
			name:      "checked out in another worktree",
			err:       errors.New("fatal: 'main' is already used by worktree at '/repo/.worktrees/wt1'"),
			wantTitle: [2]string{"分支已被其他工作树占用", "Branch in use by another worktree"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			zh := classifyGitError(tc.err, LangZH)
			if zh.kind != gitErrBranchConflict || zh.title != tc.wantTitle[0] {
				t.Fatalf("ZH = %+v, want kind=gitErrBranchConflict title=%q", zh, tc.wantTitle[0])
			}
			en := classifyGitError(tc.err, LangEN)
			if en.kind != gitErrBranchConflict || en.title != tc.wantTitle[1] {
				t.Fatalf("EN = %+v, want kind=gitErrBranchConflict title=%q", en, tc.wantTitle[1])
			}
		})
	}
}
