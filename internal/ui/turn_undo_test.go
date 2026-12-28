package ui

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
)

func TestTurnUndoDialog(t *testing.T) {
	for _, width := range []float32{1360, 390} {
		mc := client.NewMockGitPRClient(client.MockOptions{InstantStreaming: true})
		a := NewApp(mc, Options{Lang: LangZH})
		a.selectSession(undoTestKey, width < 640)
		tt := newUITester(t, a.View, width, 860)
		defer tt.Close()
		clickUndoControl(t, tt, "撤销更改")
		clickUndoControl(t, tt, "确认撤销")
		waitForUI(t, tt, 4*time.Second, "undone", func() bool {
			return tt.HasExactText("已撤销") && !tt.HasExactText("撤销更改") && !tt.HasExactText("提交并创建 PR")
		})
	}
}

type undoTestClient struct {
	*client.MockGitPRClient
	old, nonGit   bool
	probed        atomic.Bool
	requests      chan protocol.RepositoryRequest
	replies       chan error
	status, stats atomic.Int32
}

func (c *undoTestClient) Hosts() []client.Host {
	hosts := c.MockGitPRClient.Hosts()
	if c.old {
		for i := range hosts {
			hosts[i].Features = nil
		}
	}
	return hosts
}

func (c *undoTestClient) Repository(ctx context.Context, h string, p protocol.RepositoryRequest) (protocol.RepositoryResult, error) {
	switch p.Action {
	case "probe":
		defer c.probed.Store(true)
		if c.nonGit {
			return protocol.RepositoryResult{GitState: protocol.GitUninitialized}, nil
		}
	case "turn.undo_preview", "turn.undo_apply":
		if c.requests != nil {
			c.requests <- p
			select {
			case err := <-c.replies:
				if err != nil {
					return protocol.RepositoryResult{}, err
				}
			case <-ctx.Done():
				return protocol.RepositoryResult{}, ctx.Err()
			}
		}
	case "status":
		c.status.Add(1)
	case "read":
		return protocol.RepositoryResult{After: "package main", FileHash: "abc", Encoding: "utf-8"}, nil
	case "stat":
		c.stats.Add(1)
		return protocol.RepositoryResult{FileHashes: map[string]string{"main.go": "abc"}}, nil
	}
	return c.MockGitPRClient.Repository(ctx, h, p)
}

var undoTestKey = client.SessionKey{HostID: "local-mac", SessionID: "sess-git-pr-flow"}

func mountUndoTest(t *testing.T, c *undoTestClient) (*App, *myui.Tester) {
	t.Helper()
	c.MockGitPRClient = client.NewMockGitPRClient(client.MockOptions{InstantStreaming: true})
	a := NewApp(c, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1510, 860)
	t.Cleanup(tt.Close)
	selectSessionAndWait(t, tt, a, undoTestKey, false)
	waitForUI(t, tt, 3*time.Second, "edit card", func() bool { return tt.HasExactText("3 个文件有改动") })
	return a, tt
}

func clickUndoControl(t *testing.T, tt *myui.Tester, label string) {
	t.Helper()
	waitForUI(t, tt, 3*time.Second, label, func() bool { return tt.HasExactText(label) })
	tt.Advance(time.Second)
	settleFrames(tt)
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
}

func TestUndoReopenAndRetry(t *testing.T) {
	c := &undoTestClient{requests: make(chan protocol.RepositoryRequest, 4), replies: make(chan error, 4)}
	_, tt := mountUndoTest(t, c)
	defer close(c.replies)
	run := func(label, action, text string, err error) {
		t.Helper()
		clickUndoControl(t, tt, label)
		waitForUI(t, tt, 2*time.Second, "request", func() bool { return len(c.requests) > 0 })
		if p := <-c.requests; p.Action != action || p.SessionID != undoTestKey.SessionID {
			t.Fatal(p.Action, p.SessionID)
		}
		settleFrames(tt)
		if !tt.HasExactText(text) {
			t.Fatalf("expected %s, undoing=%v", text, tt.HasExactText("正在撤销…"))
		}
		c.replies <- err
	}
	run("撤销更改", "turn.undo_preview", "正在核对文件…", nil)
	waitForUI(t, tt, 2*time.Second, "preview", func() bool { return tt.HasExactText("确认撤销") })
	clickUndoControl(t, tt, "取消")
	run("撤销更改", "turn.undo_preview", "正在核对文件…", errors.New("offline"))
	waitForUI(t, tt, 2*time.Second, "retry", func() bool { return tt.HasExactText("操作失败，请重新检查。") })
	run("重新检查", "turn.undo_preview", "正在核对文件…", nil)
	run("确认撤销", "turn.undo_apply", "正在撤销…", nil)
	waitForUI(t, tt, 2*time.Second, "done", func() bool { return tt.HasExactText("已撤销") })
}

func TestUndoSplitPane(t *testing.T) {
	a, tt := mountUndoTest(t, &undoTestClient{})
	key := client.SessionKey{HostID: "local-mac", SessionID: "sess-git-conflict"}
	a.openSessionInSplit(key, client.SplitRow)
	waitForUI(t, tt, 3*time.Second, "split ready", func() bool {
		return a.focusedConversationPeek().activeKey.Peek() == key && tt.HasExactText("2 个文件有改动") && tt.HasExactText("撤销更改")
	})
	count := func() int {
		n := 0
		for _, b := range tt.AccessAll() {
			if b.Name == "撤销更改" {
				n++
			}
		}
		return n
	}
	waitForUI(t, tt, 2*time.Second, "both undo buttons", func() bool { return count() == 2 })
	a.focusSplitPaneByIndex(1)
	settleFrames(tt)
	clickUndoControl(t, tt, "撤销更改")
	waitForUI(t, tt, 2*time.Second, "preview", func() bool { return tt.HasExactText("确认撤销") })
	a.focusSplitPaneByIndex(2)
	settleFrames(tt)
	if a.focusedConversationPeek().activeKey.Peek() != key || !tt.HasExactText("确认撤销") {
		t.Fatal("lost preview on focus change")
	}
	clickUndoControl(t, tt, "确认撤销")
	waitForUI(t, tt, 2*time.Second, "first pane undone", func() bool { return tt.HasExactText("已撤销") && count() == 1 })
	clickUndoControl(t, tt, "撤销更改")
	waitForUI(t, tt, 2*time.Second, "conflict", func() bool { return tt.HasExactText("无法撤销") })
	if tt.HasExactText("确认撤销") || !tt.HasExactText("重新检查") || !tt.HasExactText("关闭") {
		t.Fatal("invalid conflict controls")
	}
}

func TestUndoAvailability(t *testing.T) {
	for _, tc := range []struct {
		name        string
		old, nonGit bool
	}{{"old Engine", true, false}, {"non Git", false, true}, {"busy", false, false}} {
		t.Run(tc.name, func(t *testing.T) {
			c := &undoTestClient{old: tc.old, nonGit: tc.nonGit}
			a, tt := mountUndoTest(t, c)
			if tc.nonGit {
				waitForUI(t, tt, 2*time.Second, "Git probe", func() bool { return c.probed.Load() })
			}
			if tc.old || tc.nonGit {
				settleFrames(tt)
				if tt.HasExactText("撤销更改") {
					t.Fatal("unsupported undo entry")
				}
				return
			}
			waitForUI(t, tt, 2*time.Second, "undo button", func() bool { return tt.HasExactText("撤销更改") })
			for _, state := range []client.SessionState{client.SessionRunning, client.SessionWaitingApproval, client.SessionWaitingSubagents, client.SessionIdle} {
				sess := a.activeSess.Peek()
				sess.State = state
				a.activeSess.Set(sess)
				settleFrames(tt)
				if info, ok := tt.AccessNamed("撤销更改"); !ok || info.Disabled != (state != client.SessionIdle) {
					t.Errorf("unexpected undo availability during %s", state)
				}
			}
			a.compose.sending[undoTestKey] = "in-flight"
			a.compose.revision.Set(a.compose.revision.Peek() + 1)
			settleFrames(tt)
			if info, ok := tt.AccessNamed("撤销更改"); !ok || !info.Disabled {
				t.Fatal("undo enabled during dispatch")
			}
		})
	}
}

func TestUndoRefreshesMountedPanels(t *testing.T) {
	for _, panel := range []string{"git", "files"} {
		t.Run(panel, func(t *testing.T) {
			c := &undoTestClient{}
			a, tt := mountUndoTest(t, c)
			st := a.panelSessionFor(a.activePanelScopePeek())
			if panel == "git" {
				st.openChangesTab(LangZH)
				a.inspectorOpen.Set(true)
				waitForUI(t, tt, 3*time.Second, "Git status", func() bool { return st.git.status.Peek() != nil && !st.git.refreshing.Peek() })
			} else {
				a.openWorkspaceFile("main.go")
				waitForUI(t, tt, 3*time.Second, "file tab", func() bool {
					tab := st.files.tabByPath("main.go")
					return tab != nil && tab.diskHash == "abc" && !tab.loading.Peek()
				})
			}
			settlePanelAnim(tt)
			clickUndoControl(t, tt, "撤销更改")
			waitForUI(t, tt, 3*time.Second, "preview", func() bool { return tt.HasExactText("确认撤销") })
			status, stats := c.status.Load(), c.stats.Load()
			clickUndoControl(t, tt, "确认撤销")
			waitForUI(t, tt, 3*time.Second, "refresh "+panel, func() bool {
				if !tt.HasExactText("已撤销") {
					return false
				}
				if panel == "git" {
					return c.status.Load() > status
				}
				return c.stats.Load() > stats
			})
		})
	}
}
