package ui

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestHistoryMergeGraph(t *testing.T) {
	rows, n := historyGraph([]protocol.Revision{{ID: "m", Parents: []string{"a", "b"}}, {ID: "b", Parents: []string{"c"}}, {ID: "a", Parents: []string{"c"}}, {ID: "c"}})
	if n != 2 || rows[1].lane != 1 || rows[2].lane != 0 || rows[3].lane != 0 || !slices.Equal(rows[3].edges, [][2]int{{1, 0}}) {
		t.Fatal(rows)
	}
	// The main line keeps its lane where a side branch forked from it, and the
	// lane that joined is reused by the next side branch.
	rows, n = historyGraph([]protocol.Revision{
		{ID: "tip", Parents: []string{"merge", "side"}},
		{ID: "side", Parents: []string{"fork"}},
		{ID: "merge", Parents: []string{"fix"}},
		{ID: "fix", Parents: []string{"fork"}},
		{ID: "fork", Parents: []string{"base", "next"}},
		{ID: "next", Parents: []string{"base"}},
		{ID: "base"},
	})
	join := [2]int{1, 0}
	if n != 2 || rows[3].lane != 0 || rows[4].lane != 0 || !slices.Contains(rows[4].edges, join) || rows[5].lane != 1 || rows[6].lane != 0 || !slices.Contains(rows[6].edges, join) {
		t.Fatal(rows)
	}
	// A first parent can already be awaited by another lane. The first-parent
	// line must still leave the current node and join the existing lane at the
	// parent row, rather than teleporting to it and leaving a dangling stroke.
	rows, n = historyGraph([]protocol.Revision{
		{ID: "tip", Parents: []string{"main", "side"}},
		{ID: "side", Parents: []string{"main"}},
		{ID: "main"},
	})
	if n != 2 || rows[1].lane != 1 || !slices.Contains(rows[1].edges, [2]int{1, 1}) || rows[2].lane != 0 || !slices.Contains(rows[2].edges, [2]int{1, 0}) {
		t.Fatal(rows)
	}
	if !isHeadCommit([]string{"HEAD"}) || !isHeadCommit([]string{"HEAD -> main"}) || isHeadCommit([]string{"main", "origin/HEAD"}) {
		t.Fatal("HEAD ref detection")
	}
}

// Parent relationships from the nested merges in the reported ArcMD history.
func historyDenseGraphCommits() []protocol.Revision {
	const data = `ecb79cf d668d94 8fc769a
8fc769a d668d94
d668d94 3b332a8 bc83ee5
bc83ee5 36c261e
36c261e 4e0a8ec
3b332a8 4e0a8ec 947cafa
947cafa ebc4d5b
4e0a8ec fb2b88d b7b5a0d
b7b5a0d 9d7ef66 fb2b88d
fb2b88d cec7b10 9dd2a8f
9dd2a8f ebc4d5b
cec7b10 7f33148 b33d694
b33d694 ebc4d5b
7f33148 ebc4d5b 526b968
526b968 ebc4d5b
9d7ef66 ebc4d5b
ebc4d5b 2c47430 2f9ca9f
2f9ca9f 3a540e2
2c47430 d1d9609 0b7dde8`
	var commits []protocol.Revision
	for _, line := range strings.Split(data, "\n") {
		fields := strings.Fields(line)
		commits = append(commits, protocol.Revision{ID: fields[0], Parents: fields[1:]})
	}
	return commits
}

func TestHistoryGraphNestedMergeContinuity(t *testing.T) {
	commits := historyDenseGraphCommits()
	rows, n := historyGraph(commits)
	previous := make([]bool, n)
	for i, row := range rows {
		incoming, outgoing := make([]bool, n), make([]bool, n)
		if row.incoming {
			incoming[row.lane] = true
		}
		for _, edge := range row.edges {
			switch {
			case edge[0] == row.lane:
				outgoing[edge[1]] = true
			case edge[1] == row.lane:
				incoming[edge[0]] = true
			default:
				incoming[edge[0]], outgoing[edge[1]] = true, true
			}
		}
		if !slices.Equal(previous, incoming) {
			t.Errorf("%s: previous row exits %v, current row entrances %v", commits[i].ID, previous, incoming)
		}
		previous = outgoing
		if _, err := myui.ParseSVG([]byte(row.svg(n, false, -1))); err != nil {
			t.Fatalf("%s: SVG: %v", commits[i].ID, err)
		}
	}
	// A branch merges main into itself before being merged back into main.
	// Its first-parent line stays on its own lane while its second-parent
	// line joins main; main itself stays on lane zero through every merge.
	for _, i := range []int{0, 2, 5, 7, 9, 11, 13, 16, 18} {
		if rows[i].lane != 0 {
			t.Errorf("%s: main moved to lane %d", commits[i].ID, rows[i].lane)
		}
	}
}

func historyTestAvatar() ([]byte, error) {
	var b bytes.Buffer
	err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 2, 2)))
	return b.Bytes(), err
}

type historyTester struct{ *panelTester }

func (c historyTester) Repository(ctx context.Context, h string, p protocol.RepositoryRequest) (protocol.RepositoryResult, error) {
	if strings.HasPrefix(p.Action, "github.") {
		c.mu.Lock()
		c.repoReqs = append(c.repoReqs, p)
		c.mu.Unlock()
	}
	switch p.Action {
	case "github.status":
		return protocol.RepositoryResult{GitHubRefs: []protocol.GitHubReference{{URL: "https://github.com/a/b/issues/31", State: "CLOSED", StateReason: "COMPLETED"}, {URL: "https://github.com/a/b/pull/290", State: "OPEN"}}}, nil
	case "github.view":
		v := &protocol.GitHubItem{Title: "Review title", ChangedFiles: 1, State: "OPEN", HeadRefName: "fix/composer", BaseRefName: "main", Author: protocol.GitHubActor{Login: "Alice"}, CreatedAt: "2026-12-12T10:00:00Z", Body: "## Summary\n\nKeep pasted images visible when switching records.", Assignees: []protocol.GitHubActor{{Login: "bob"}}, Comments: []protocol.GitHubActivity{{Author: protocol.GitHubActor{Login: "bob"}, Body: "Looks good.", CreatedAt: "2026-12-13T11:10:00Z"}}, Related: []protocol.GitHubReference{{URL: "https://github.com/a/b/issues/2", Title: "Related issue", State: "CLOSED", StateReason: "COMPLETED", Closing: true}}}
		v.StatusCheckRollup = []protocol.GitHubCheck{{Name: "Build", Conclusion: "SUCCESS"}, {Name: "Publish", Conclusion: "SKIPPED"}}
		actor := protocol.GitHubActor{Login: "Zoe"}
		v.Events = []protocol.GitHubEvent{{Kind: "MergedEvent", Actor: actor}, {Kind: "ClosedEvent", Actor: actor}, {Kind: "Unknown"}}
		v.AvatarKeys = map[string]string{"Zoe": "zoe-avatar"}
		if strings.Contains(p.GitHubURL, "/issues/") {
			v.Title = "Issue details"
			v.State = "CLOSED"
			v.StateReason = "COMPLETED"
			v.Related = []protocol.GitHubReference{{URL: "https://github.com/a/b/pull/290", Title: "Related PR", State: "OPEN"}}
		}
		avatar, err := historyTestAvatar()
		return protocol.RepositoryResult{GitHub: v, Avatars: map[string][]byte{"zoe-avatar": avatar}}, err
	case "github.diff":
		return protocol.RepositoryResult{After: "diff --git a/example.go b/example.go\n--- a/example.go\n+++ b/example.go\n@@ -1 +1 @@\n-old\n+example\n"}, nil
	}
	r, err := c.panelTester.Repository(ctx, h, p)
	if p.Action == "history" {
		r.GitHubOrigin = "https://github.com/fork/b"
		if p.Scope == "github" {
			if p.GitHubURL != r.GitHubOrigin {
				return protocol.RepositoryResult{}, fmt.Errorf("wrong GitHub origin")
			}
			avatar, err := historyTestAvatar()
			if err != nil {
				return r, err
			}
			r.Avatars = map[string][]byte{"a": avatar}
			r.History[0].Avatar = "a"
		}
		r.History[0].PullURL = "https://github.com/a/b/pull/290"
		r.History[0].Title = "fix (#290)"
		r.History[0].Refs = []string{"HEAD -> topic", "origin/topic", "tag: v1"}
		r.History = append(r.History, protocol.Revision{ID: "222222222222", Title: "Second", Author: "朝阳", Timestamp: time.Now().Add(-23 * time.Hour).Unix()}, protocol.Revision{ID: "333333333333", Title: "Third", Author: "Ian", Timestamp: time.Now().Add(-30 * 24 * time.Hour).Unix()})
		r.Branch = "main"
		r.Branches = []string{"main", "feat/ui"}
		r.BaseBranch = "origin/main"
		r.Ahead = 0
		r.Behind = 0
		if p.Branch != "" {
			r.Branch = strings.TrimPrefix(p.Branch, "refs/remotes/")
			r.BaseBranch = "origin/main"
			r.Ahead = 3
			r.Behind = 2
		}
		if p.All {
			r.History = append(r.History, protocol.Revision{ID: "444444444444", Title: "Cross-branch commit", Author: "Bob", Timestamp: time.Now().Add(-5 * time.Hour).Unix()})
		}
	}
	return r, err
}
func TestHistoryDetailTabs(t *testing.T) {
	a := NewApp(historyTester{newPanelTester(client.NewMockClient(client.MockOptions{}))}, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		settlePanelAnim(tt)
	}
	wait := func(label string) {
		t.Helper()
		waitForUI(t, tt, 2*time.Second, label, func() bool { return tt.HasText(label) })
	}
	click("右侧边栏")
	click("历史")
	wait("fix (#290)")
	click("fix (#290)")
	wait("src/demo.go")
	requests := func() int {
		pt := a.client.(historyTester).panelTester
		pt.mu.Lock()
		defer pt.mu.Unlock()
		n := 0
		for _, r := range pt.repoReqs {
			if r.Action == "diff" && r.Path == "src/demo.go" && r.Revision != "" {
				n++
			}
		}
		return n
	}
	if requests() != 0 {
		t.Fatal("collapsed file fetched a patch")
	}
	click("src/demo.go")
	waitForUI(t, tt, 2*time.Second, "revision diff request", func() bool { return requests() > 0 })
	if requests() != 1 {
		t.Fatal("expected one revision diff")
	}
	click("src/demo.go")
	click("历史")
	wait("fix (#290)")
	waitForUI(t, tt, 2*time.Second, "linked PR", func() bool {
		_, ok := tt.Find("PR #290")
		return ok
	})
	click("PR #290")
	wait("Review title")
	wait("动态 3")
	click("检查 1/2")
	wait("已跳过")
	click("检查 1/2")
	if tt.HasText("Zoe") {
		t.Fatal("activity visible on summary")
	}
	click("动态 3")
	wait("Zoe")
	if slices.Contains(tt.Texts(), "Z") {
		t.Fatal("activity rendered initials despite a valid avatar")
	}
	click("代码 1")
	wait("example.go")
	wait("筛选文件")
	click("自动换行")
	click("example.go")
	click("动态 3")
	wait("Zoe")
	click("代码 1")
	wait("example.go")
	click("摘要")
	wait("已关联 Issue")
	st := a.panelSessionFor(a.activePanelScopePeek())
	if status := st.githubStates.Peek()["https://github.com/a/b/issues/2"]; status != "COMPLETED" {
		t.Fatalf("linked issue status: %q", status)
	}
	click("描述")
	if tt.HasText("Summary") {
		t.Fatal("description did not collapse")
	}
	click("Related issue")
	wait("Issue details")
	wait("已完成")
	wait("已关联 PR")
	wait("bob")
	click("Related PR")
	wait("Review title")
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if len(st.tabs.Peek()) != 4 {
		t.Fatal("expected separate history, commit, PR and issue tabs")
	}
	click("新建会话")
	if a.activeKey.Peek().SessionID != "" || a.draft.Peek() != "https://github.com/a/b/pull/290" {
		t.Fatal("PR plus should open a prefilled draft")
	}
}

func TestHistoryGitHubReload(t *testing.T) {
	pt := newPanelTester(client.NewMockClient(client.MockOptions{}))
	a := NewApp(historyTester{pt}, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1400, 840)
	settleFrames(tt)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		settlePanelAnim(tt)
	}
	click("右侧边栏")
	click("更改")
	git := a.panelSessionFor(a.activePanelScopePeek()).git
	waitForUI(t, tt, 2*time.Second, "Git status", func() bool { return git.status.Peek() != nil })
	changesBranch, ok := tt.Find("切换分支")
	if !ok {
		t.Fatal("missing changes branch control")
	}
	changesMore, ok := tt.Find("更多操作")
	if !ok {
		t.Fatal("missing changes more control")
	}
	click("新建标签页")
	click("历史")
	h := a.panelSessionFor(a.activePanelScopePeek()).history
	wait := func() {
		t.Helper()
		waitForUI(t, tt, 3*time.Second, "history commits", func() bool {
			return !h.busy.Peek() && !h.enriching.Peek() && len(h.commits.Peek()) > 0
		})
		settleFrames(tt)
	}
	wait()
	if len(h.avatars) != 1 {
		t.Fatal("expected automatic avatar loading")
	}
	if !tt.HasText("topic") || !tt.HasText("+2") {
		t.Fatal("missing visible branch or incorrect remaining count")
	}
	for _, label := range []string{"切换分支", "更多操作", "所有分支"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatal("missing history control", label)
		}
	}
	if tt.HasText("↑0") || tt.HasText("↓0") {
		t.Fatal("base divergence pill should stay hidden when synced with base")
	}
	histBranch, _ := tt.Find("切换分支")
	histMore, _ := tt.Find("更多操作")
	if histBranch.Y != changesBranch.Y || histMore.X != changesMore.X || histMore.Y != changesMore.Y {
		t.Fatalf("top toolbar misaligned between Changes and History: branch=%v vs %v, more=%v vs %v", histBranch, changesBranch, histMore, changesMore)
	}
	if histBranch.X >= changesBranch.X {
		t.Fatalf("expected history branch picker left-aligned, got hist=%v changes=%v", histBranch, changesBranch)
	}
	if _, ok := tt.Find("已关联项"); ok {
		t.Fatal("unexpected linked items control")
	}
	click("更多操作")
	for _, label := range []string{"获取", "拉取", "推送"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatal("missing history more menu item", label)
		}
	}
	if _, ok := tt.Find("放弃所有更改"); ok {
		t.Fatal("unexpected discard all changes item in history")
	}
	click("获取")
	wait()

	// Toggle All branches (--all) in the card header.
	click("所有分支")
	wait()
	if !tt.HasText("所有分支上最近的 200 个提交") || !tt.HasText("Cross-branch commit") {
		t.Fatal("all branches toggle did not load commits across all branches")
	}

	// Switch viewed history branch from the top bar without running git switch.
	click("切换分支")
	waitForUI(t, tt, 2*time.Second, "history branch picker", func() bool { return tt.HasText("feat/ui") })
	if tt.HasText("新建分支") {
		t.Fatal("history browse branch picker should not offer New branch")
	}
	click("feat/ui")
	wait()
	if !tt.HasText("↑3") || !tt.HasText("↓2") || !tt.HasText("feat/ui 上最近的 200 个提交") {
		t.Fatal("history branch selection did not update title and base divergence pill")
	}
	if h.allBranches.Peek() {
		t.Fatal("selecting a specific branch should turn off all-branches mode")
	}
	pt.mu.Lock()
	var sawFetch, sawAll bool
	for _, req := range pt.repoReqs {
		if req.Action == "fetch" {
			sawFetch = true
		}
		if req.Action == "history" && req.All {
			sawAll = true
		}
		if req.Action == "switch" {
			pt.mu.Unlock()
			t.Fatal("history branch picker must not change git checkout")
		}
	}
	pt.mu.Unlock()
	if !sawFetch {
		t.Fatal("expected fetch request from history more menu")
	}
	if !sawAll {
		t.Fatal("expected history request with All=true")
	}
	first, ok := tt.Find("Alice")
	if !ok {
		t.Fatal("missing image avatar")
	}
	for _, name := range []string{"朝阳", "Ian"} {
		other, found := tt.Find(name)
		if !found || first.X != other.X || first.W != other.W || first.H != other.H {
			t.Fatalf("misaligned avatars: %v vs %v", first, other)
		}
	}
	click("刷新")
	wait()
	if len(h.avatars) != 1 {
		t.Fatal("refresh discarded enabled avatars")
	}
	assertNoFloatingOwnedWrites(t, tt)
	tt.Close()
}

type progressiveHistoryTester struct {
	*panelTester
	releaseBatch2 chan struct{}
	batch2Started chan struct{}
	githubCalls   int
	warm          bool
	refreshed     bool
}

func (c *progressiveHistoryTester) Repository(ctx context.Context, h string, p protocol.RepositoryRequest) (protocol.RepositoryResult, error) {
	if p.Action != "history" {
		return c.panelTester.Repository(ctx, h, p)
	}
	makeCommit := func(i int) protocol.Revision {
		return protocol.Revision{
			ID:        fmt.Sprintf("%040x", i+1),
			Title:     fmt.Sprintf("commit-%02d", i),
			Author:    fmt.Sprintf("Dev%d", i),
			Date:      "2026-12-13",
			Timestamp: time.Now().Add(-time.Duration(i+1) * time.Minute).Unix(),
		}
	}
	r := protocol.RepositoryResult{
		Branch:       "main",
		Branches:     []string{"main"},
		GitHubOrigin: "https://github.com/a/b",
	}
	if p.Scope == "" {
		c.mu.Lock()
		warm := c.warm
		c.mu.Unlock()
		for i := range 30 {
			rev := makeCommit(i)
			if warm {
				rev.GitHubCached = true
				rev.PullURL = "https://github.com/a/b/pull/42"
				rev.Avatar = "av-1"
				if i >= 20 {
					rev.Avatar = "av-2"
				}
			}
			r.History = append(r.History, rev)
		}
		return r, nil
	}
	if p.Scope == "github" {
		c.mu.Lock()
		c.githubCalls++
		c.refreshed = p.RefreshGitHub
		call := c.githubCalls
		c.mu.Unlock()
		if call == 2 {
			select {
			case c.batch2Started <- struct{}{}:
			default:
			}
			select {
			case <-c.releaseBatch2:
			case <-ctx.Done():
				return protocol.RepositoryResult{}, ctx.Err()
			}
		}
		var b bytes.Buffer
		_ = png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 2, 2)))
		avKey := fmt.Sprintf("av-%d", call)
		r.Avatars = map[string][]byte{avKey: b.Bytes()}
		for _, id := range p.Paths {
			r.History = append(r.History, protocol.Revision{ID: id, Avatar: avKey})
		}
		return r, nil
	}
	return r, nil
}

func TestHistoryProgressiveAndCachedAvatars(t *testing.T) {
	pt := &progressiveHistoryTester{
		panelTester:   newPanelTester(client.NewMockClient(client.MockOptions{})),
		releaseBatch2: make(chan struct{}),
		batch2Started: make(chan struct{}, 1),
	}
	a := NewApp(pt, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)

	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		settlePanelAnim(tt)
	}
	click("右侧边栏")
	click("历史")
	h := a.panelSessionFor(a.activePanelScopePeek()).history

	// Wait for batch 2 to start (meaning batch 1 already completed while batch 2 is still blocked).
	waitForUI(t, tt, 3*time.Second, "second progressive batch", func() bool {
		select {
		case <-pt.batch2Started:
			return true
		default:
			return false
		}
	})
	waitForUI(t, tt, 2*time.Second, "first avatar batch", func() bool { return len(h.avatars) > 0 })
	settleFrames(tt)
	if h.avatars["av-1"] == nil {
		t.Fatal("expected first batch avatar to appear before second batch finishes")
	}
	if h.avatars["av-2"] != nil {
		t.Fatal("second batch should still be blocked")
	}
	commits := h.commits.Peek()
	if len(commits) != 30 || commits[0].Avatar != "av-1" || commits[25].Avatar != "" {
		t.Fatalf("unexpected progressive state: first=%q late=%q", commits[0].Avatar, commits[25].Avatar)
	}

	// Release batch 2 and verify all 30 commits are populated.
	close(pt.releaseBatch2)
	waitForUI(t, tt, 2*time.Second, "avatar enrichment", func() bool { return !h.enriching.Peek() })
	settleFrames(tt)
	commits = h.commits.Peek()
	if h.avatars["av-2"] == nil || commits[25].Avatar != "av-2" {
		t.Fatalf("expected second batch avatar after release, got %q", commits[25].Avatar)
	}

	// Reopening History on a fresh panelHistoryState in the same App must reuse cached
	// commit metadata and bitmaps with zero extra GitHub RPCs.
	pt.mu.Lock()
	pt.warm = true
	callsBefore := pt.githubCalls
	pt.mu.Unlock()
	st := a.panelSessionFor(a.activePanelScopePeek())
	st.history = newPanelHistoryState()
	click("新建标签页")
	click("历史")
	waitForUI(t, tt, 3*time.Second, "reopened history", func() bool {
		return !st.history.busy.Peek() && len(st.history.commits.Peek()) > 0
	})
	settleFrames(tt)
	if st.history.commits.Peek()[0].Avatar != "av-1" || st.history.commits.Peek()[25].Avatar != "av-2" {
		t.Fatal("reopened history did not hydrate cached avatars immediately")
	}
	pt.mu.Lock()
	callsAfter := pt.githubCalls
	pt.mu.Unlock()
	if callsAfter != callsBefore {
		t.Fatalf("expected 0 extra GitHub calls on cached reopen, got %d -> %d", callsBefore, callsAfter)
	}

	if !tt.HasText("1分") {
		t.Fatal("expected compact Chinese time")
	}
	click("刷新")
	waitForUI(t, tt, 3*time.Second, "history refresh", func() bool {
		return !st.history.busy.Peek() && !st.history.enriching.Peek()
	})
	pt.mu.Lock()
	defer pt.mu.Unlock()
	if !pt.refreshed || pt.githubCalls != callsBefore+2 || st.history.commits.Peek()[0].PullURL != "" {
		t.Fatal("refresh must recheck even cached PRs and apply removed associations")
	}
}

func TestCompactCommitTime(t *testing.T) {
	for age, want := range map[time.Duration]string{time.Minute: "1分", time.Hour: "1时", 24 * time.Hour: "1天"} {
		if got := relativeTimeLabel(time.Now().Add(-age).Unix(), "", time.Now(), LangZH, true); got != want {
			t.Errorf("got %q want %q", got, want)
		}
	}
}

func TestHistoryBranchRefScope(t *testing.T) {
	repo := &protocol.RepositoryResult{Branches: []string{"main", "fix/expand-click-area", "origin/local"}}
	for name, remote := range map[string]bool{
		"main":                           false,
		"fix/expand-click-area":          false,
		"origin/local":                   false,
		"upstream/fix/expand-click-area": true,
	} {
		if got := isRemoteBranchRef(name, repo); got != remote {
			t.Errorf("%q: remote = %v, want %v", name, got, remote)
		}
	}
}

func TestHistoryRefChipTracksBranchList(t *testing.T) {
	h := newPanelHistoryState()
	const ref = "fix/sidebar"
	tt := newUITester(t, func() { h.refChip(ref) }, 160, 40)
	defer tt.Close()
	settleFrames(tt)
	remote := bytes.Clone(tt.Image().Pix)
	h.branches.Set(&protocol.RepositoryResult{Branches: []string{ref}})
	settleFrames(tt)
	if bytes.Equal(remote, tt.Image().Pix) || !tt.HasText(ref) {
		t.Fatal("adding a matching local branch should update the icon and keep the label")
	}
	h.branches.Set(&protocol.RepositoryResult{})
	settleFrames(tt)
	if !bytes.Equal(remote, tt.Image().Pix) {
		t.Fatal("removing the local branch should restore the remote icon")
	}
}

func TestGitHubStatusStyle(t *testing.T) {
	for _, tc := range []struct {
		path, state, reason string
		draft               bool
		icon                *myui.SVG
		color               s.Color
	}{
		{"issues/1", "CLOSED", "COMPLETED", false, issueDoneIcon, colAccentTint},
		{"issues/1", "CLOSED", "NOT_PLANNED", false, issueSkippedIcon, colTextSecondary},
		{"issues/1", "CLOSED", "DUPLICATE", false, issueSkippedIcon, colTextSecondary},
		{"issues/1", "OPEN", "REOPENED", false, issueIcon, s.Palette.Success},
		{"pull/1", "OPEN", "", true, pullDraftIcon, colTextSecondary},
		{"pull/1", "OPEN", "", false, icPull, s.Palette.Success},
		{"pull/1", "CLOSED", "", false, pullClosedIcon, s.Palette.Danger},
		{"pull/1", "MERGED", "", false, pullMergedIcon, colAccentTint},
	} {
		icon, color := githubStatusStyle("https://github.com/a/b/"+tc.path, githubStatus(tc.state, tc.reason, tc.draft))
		if icon != tc.icon || color != tc.color {
			t.Errorf("incorrect style for %s %s %s draft=%t", tc.path, tc.state, tc.reason, tc.draft)
		}
	}
}

func TestGitHubCheckSummary(t *testing.T) {
	success := protocol.GitHubCheck{Conclusion: "SUCCESS"}
	skip := protocol.GitHubCheck{Conclusion: "SKIPPED"}
	pending := protocol.GitHubCheck{Status: "IN_PROGRESS"}
	for _, tc := range []struct {
		checks []protocol.GitHubCheck
		passed int
		result checkResult
	}{
		{[]protocol.GitHubCheck{success, success, success, success, success, success, skip}, 6, checkPassed},
		{[]protocol.GitHubCheck{skip, {Conclusion: "NEUTRAL"}}, 0, checkSkipped},
		{[]protocol.GitHubCheck{pending, {State: "SUCCESS"}}, 1, checkPending},
		{[]protocol.GitHubCheck{{State: "ERROR"}, pending, success}, 1, checkFailed},
	} {
		if n, result := checkSummary(tc.checks); n != tc.passed || result != tc.result {
			t.Errorf("checks %v: got %d, %v", tc.checks, n, result)
		}
	}
}

type linkedHistoryTester struct {
	historyTester
	linked client.Session
}

func (c linkedHistoryTester) Sessions(host, workspace string) []client.Session {
	sessions := c.historyTester.Sessions(host, workspace)
	for i, ss := range sessions {
		if ss.Key() == c.linked.Key() {
			sessions[i] = c.linked
		}
	}
	return sessions
}

func TestLinkedGitHubStatusAndDetailCache(t *testing.T) {
	c := historyTester{newPanelTester(client.NewMockClient(client.MockOptions{}))}
	dir := t.TempDir()
	a := NewApp(c, Options{Lang: LangZH, SidebarStore: client.NewPrefsStore(dir)})
	defer a.Flush()
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)
	ss := a.activeSess.Peek()
	const issue = "https://github.com/a/b/issues/31"
	const pr = "https://github.com/a/b/pull/290"
	ss.Title = "Linked work"
	const missing = "https://github.com/a/b/issues/404"
	ss.GitHub = []string{issue, pr, missing}
	a.panelSessionFor(a.activePanelScopePeek()).githubStates.Set(map[string]string{missing: "OPEN"})
	a.setActiveSession(ss)
	st := a.panelSessionFor(a.activePanelScopePeek())
	wait := func(label string) {
		t.Helper()
		waitForUI(t, tt, 2*time.Second, label, func() bool { return tt.HasText(label) })
	}
	count := func(action string) int {
		c.mu.Lock()
		defer c.mu.Unlock()
		n := 0
		for _, r := range c.repoReqs {
			if r.Action == action {
				n++
				if action == "github.status" && r.SessionID != ss.ID {
					t.Fatal("wrong session")
				}
			}
		}
		return n
	}
	waitForUI(t, tt, 2*time.Second, "github state "+issue, func() bool { return st.githubStates.Peek()[issue] == "COMPLETED" })
	if st.githubStates.Peek()[missing] != "UNAVAILABLE" {
		t.Fatal("missing item retained stale status")
	}
	if st.githubStates.Peek()[issue] != "COMPLETED" || st.githubStates.Peek()[pr] != "OPEN" || a.inspectorOpen.Peek() {
		t.Fatal("session title must load linked states without opening the inspector")
	}
	a.Flush()
	restored := NewApp(linkedHistoryTester{c, ss}, Options{Lang: LangZH, SidebarStore: client.NewPrefsStore(dir)})
	defer restored.Flush()
	restored.setActiveSession(ss)
	cached := restored.panelSessionFor(restored.activePanelScopePeek())
	if cached.githubStates.Peek()[issue] != "COMPLETED" || cached.githubStates.Peek()[pr] != "OPEN" || !cached.linkedAt.IsZero() {
		t.Fatal("restart must restore both states before mounting the refresh loop, without delaying refresh")
	}
	for _, width := range []float32{215, 310} {
		a.sidebarWidth.Set(width)
		settleFrames(tt)
		title, ok := tt.Find(ss.Title)
		link, linked := tt.Find("Issue #31 · 已完成")
		if !ok || !linked || title.X != a.mainPane.LayoutBounds().X || link.X < title.X+title.W {
			t.Fatalf("title %v, link %v, main %v", title, link, a.mainPane.LayoutBounds())
		}
	}
	st.openLinkedItems()
	a.inspectorOpen.Set(true)
	settlePanelAnim(tt)
	wait("已完成")
	wait("开放中")
	if count("github.status") != 1 || count("github.view") != 0 {
		t.Fatal("list should batch statuses only")
	}
	st.openGitHub(pr)
	wait("Review title")
	st.openGitHub(issue)
	wait("Issue details")
	st.openGitHub(pr)
	wait("Review title")
	settleFrames(tt)
	if count("github.view") != 2 {
		t.Fatal("reopening tab fetched a fresh item again")
	}
	st.openLinkedItems()
	wait("GitHub 链接")
	if count("github.status") != 1 {
		t.Fatal("refetched fresh statuses")
	}
	md := st.findTabByID(pr).github.md
	if md == nil {
		t.Fatal("missing image cache")
	}
	st.findTabByID(pr).github.fetched = time.Now().Add(-2 * time.Minute)
	st.openGitHub(pr)
	tt.Frame()
	if !tt.HasText("Review title") {
		t.Fatal("cached detail disappeared during refresh")
	}
	waitForUI(t, tt, 2*time.Second, "github views", func() bool {
		return count("github.view") == 3 && !st.findTabByID(pr).github.busy.Peek()
	})
	if st.findTabByID(pr).github.md != md {
		t.Fatal("refresh replaced image cache")
	}
	if count("github.view") != 3 {
		t.Fatal("expired detail not refreshed")
	}
	tt.Advance(githubStatusInterval)
	waitForUI(t, tt, 2*time.Second, "github status refresh", func() bool { return count("github.status") == 2 })
	if count("github.status") != 2 {
		t.Fatal("foreground session did not refresh")
	}
	tt.SetWindowActive(false)
	settleFrames(tt)
	tt.Advance(2 * githubStatusInterval)
	settleFrames(tt)
	if count("github.status") != 2 {
		t.Fatal("background window kept polling")
	}
}

func TestMarkdownLinkRouting(t *testing.T) {
	for _, width := range []float32{1400, 390} {
		a := NewApp(historyTester{newPanelTester(client.NewMockClient(client.MockOptions{}))}, Options{Lang: LangZH})
		tt := newUITester(t, a.View, width, 840)
		settleFrames(tt)
		open := a.mdOpts.OnLink
		const external = "https://example.org/a?q=1#part"
		open(external)
		settleFrames(tt)
		if len(tt.OpenedURLs()) != 0 {
			t.Fatalf("width=%v opened external URL without confirmation: %v", width, tt.OpenedURLs())
		}
		if !tt.HasText("打开链接？") || !tt.HasText(external) {
			t.Fatalf("width=%v missing link confirmation dialog, texts=%v", width, tt.Texts())
		}
		if err := tt.Click("打开"); err != nil {
			t.Fatalf("width=%v click open: %v", width, err)
		}
		settleFrames(tt)
		open("javascript:alert(1)")
		open("file:///tmp/private")
		settleFrames(tt)
		if tt.HasText("打开链接？") {
			t.Fatalf("width=%v invalid scheme should not open link confirmation dialog", width)
		}
		st := a.panelSessionFor(a.activePanelScopePeek())
		for _, item := range []string{"issues/31", "pull/326"} {
			u := "https://github.com/a/b/" + item
			withFrag := u + "?test=1#issuecomment-123"
			open(withFrag)
			settleFrames(tt)
			if st.findTabByID(u) != nil {
				t.Fatalf("width=%v query/fragment URL %q must not be stripped into internal panel tab", width, withFrag)
			}
			if got := a.pendingWebLink.Peek().URL; got != withFrag {
				t.Fatalf("width=%v query/fragment URL = %q, want %q", width, got, withFrag)
			}
			a.pendingWebLink.Set(webLinkConfirm{})
			settleFrames(tt)

			open("https://github.com/A/B/" + item + "/")
			tab := st.findTabByID(u)
			open(u)
			if tab == nil || st.findTabByID(u) != tab || st.activeTabID.Peek() != u {
				t.Fatalf("missing or duplicated tab %s", u)
			}
		}
		if tt.HasText("打开链接？") {
			t.Fatalf("width=%v canonical github issue/PR link should bypass confirmation dialog", width)
		}
		if width == 1400 && !a.inspectorOpen.Peek() || width == 390 && !a.mobileInspector.Peek() {
			t.Fatal("inspector hidden")
		}
		if got := tt.OpenedURLs(); !slices.Equal(got, []string{external}) {
			t.Fatalf("external URLs %v", got)
		}
		tt.Close()
	}
}

func TestMarkdownWorkspaceFile(t *testing.T) {
	a := NewApp(newPanelTester(client.NewMockClient(client.MockOptions{})), Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)
	target := a.currentPanelTarget()
	st := a.panelSessionFor(target.scopeKey())
	for i, link := range []string{"./src/demo.go#L8", target.dir + "/src/demo.go:4", "file://" + target.dir + "/src/demo.go"} {
		a.mdOpts.OnLink(link)
		waitForUI(t, tt, 2*time.Second, "linked file", func() bool {
			return !st.files.loadingFile.Peek() && st.files.fileContent.Peek() == "# Shoal\n"
		})
		if got := st.files.position.Peek().Line; got != []int{7, 3, 0}[i] {
			t.Fatalf("link %s set zero-based line %d", link, got)
		}
		if !a.inspectorOpen.Peek() || st.activeTabID.Peek() != "files" || st.files.selected.Peek() != "src/demo.go" || st.files.curDir.Peek() != "src" || st.files.fileContent.Peek() != "# Shoal\n" {
			t.Fatalf("file link %q: selected %q", link, st.files.selected.Peek())
		}
	}
	for _, bad := range []string{"../private", "file:///tmp/private", "file://other/work/file", "//server/share", "%2e%2e/private", target.dir + "-other/private"} {
		a.mdOpts.OnLink(bad)
	}
	if st.files.selected.Peek() != "src/demo.go" || len(tt.OpenedURLs()) != 0 {
		t.Fatal("escaped workspace")
	}
}

func TestWorkspaceLinkPaths(t *testing.T) {
	for _, tc := range []struct{ root, link, want string }{
		{"/work", "README.md:9:3", "README.md"},
		{"/work", "file:///work/a%20b.md#L4", "a b.md"},
		{"C:/Work", `c:\work\src\main.go:42`, "src/main.go"},
		{`C:\Work`, "file:///C:/Work/src/main.go", "src/main.go"},
		{"/work", "/work/../other", ""},
		{"/work", "https://example.com/README.md", ""},
	} {
		if got := workspaceLinkTarget(tc.link, tc.root).rel; got != tc.want {
			t.Errorf("%q got %q want %q", tc.link, got, tc.want)
		}
	}
}

func TestWorkspaceLinkScroll(t *testing.T) {
	text := strings.Repeat("中文 abc\n", 400)
	for _, tc := range []struct {
		link      string
		line, col int
	}{
		{"main.go:250:3", 249, 6},
		{"src/main.go#L320-L330", 319, 0},
		{"file:///work/main.go#L121C2", 120, 3},
		{"main.go:99999", 400, 0},
		{"main.go", 0, 0},
	} {
		target := workspaceLinkTarget(tc.link, "/work")
		preview := newFileEditor(target.rel, text, target.pos, true, false)
		tt := newUITester(t, func() {
			myui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				editor.View(preview).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
			})
		}, 480, 320)
		settleFrames(tt)
		first, last := preview.VisibleLines()
		pos := preview.CursorPos()
		tt.Close()
		if first > tc.line || last < tc.line || pos.Line != tc.line || pos.Col != tc.col {
			t.Errorf("%s caret %v, visible %d..%d", tc.link, pos, first, last)
		}
	}
}

type heldGitHubDiff struct {
	historyTester
	started, release chan struct{}
}

func (c *heldGitHubDiff) Repository(ctx context.Context, h string, p protocol.RepositoryRequest) (protocol.RepositoryResult, error) {
	if p.Action == "github.diff" {
		select {
		case c.started <- struct{}{}:
		default:
		}
		select {
		case <-c.release:
		case <-ctx.Done():
			return protocol.RepositoryResult{}, ctx.Err()
		}
	}
	return c.historyTester.Repository(ctx, h, p)
}
func TestGitHubRefreshDuringDiff(t *testing.T) {
	c := &heldGitHubDiff{historyTester{newPanelTester(client.NewMockClient(client.MockOptions{}))}, make(chan struct{}, 1), make(chan struct{})}
	a := NewApp(c, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1400, 840)
	defer tt.Close()
	settleFrames(tt)
	st := a.panelSessionFor(a.activePanelScopePeek())
	const pr = "https://github.com/a/b/pull/290"
	st.openGitHub(pr)
	d := st.findTabByID(pr).github
	a.inspectorOpen.Set(true)
	wait := func(desc string, ready func() bool) {
		t.Helper()
		waitForUI(t, tt, 3*time.Second, desc, ready)
	}
	wait("delegate item", func() bool { return d.item.Peek() != nil })
	before := d.item.Peek()
	d.page.Set(1)
	wait("delegate start", func() bool { return len(c.started) > 0 })
	st.githubStates.Set(map[string]string{pr: "MERGED"})
	settleFrames(tt)
	close(c.release)
	wait("delegate item update", func() bool { return d.item.Peek() != before })
}
