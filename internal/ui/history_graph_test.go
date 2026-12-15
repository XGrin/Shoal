package ui

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
)

func TestHistoryMergeGraph(t *testing.T) {
	rows, n := historyGraph([]protocol.Revision{{ID: "m", Parents: []string{"a", "b"}}, {ID: "b", Parents: []string{"c"}}, {ID: "a", Parents: []string{"c"}}, {ID: "c"}})
	if n != 2 || rows[1].lane != 1 || rows[2].lane != 0 || rows[3].lane != 1 || len(rows[3].edges) > 0 {
		t.Fatal(rows)
	}
	if pullNumber("fix (#290)") != "290" || pullNumber("Merge pull request #191 from foo") != "191" || pullNumber("Closes #123") != "" {
		t.Fatal("PR extraction")
	}
	if !isHeadCommit([]string{"HEAD"}) || !isHeadCommit([]string{"HEAD -> main"}) || isHeadCommit([]string{"main", "origin/HEAD"}) {
		t.Fatal("HEAD ref detection")
	}
}

type historyTester struct{ *panelTester }

func (c historyTester) Repository(ctx context.Context, h string, p protocol.RepositoryRequest) (protocol.RepositoryResult, error) {
	switch p.Action {
	case "github.view":
		v := &protocol.GitHubItem{Title: "Review title", State: "OPEN", HeadRefName: "fix/composer", BaseRefName: "main", Author: protocol.GitHubActor{Login: "Alice"}, CreatedAt: "2026-12-12T10:00:00Z", Body: "## Summary\n\nKeep pasted images visible when switching records.", Assignees: []protocol.GitHubActor{{Login: "bob"}}, Comments: []protocol.GitHubActivity{{Author: protocol.GitHubActor{Login: "bob"}, Body: "Looks good.", CreatedAt: "2026-12-13T11:10:00Z"}}, Related: []protocol.GitHubReference{{URL: "https://github.com/a/b/issues/2", Title: "Related issue", State: "CLOSED"}}}
		if strings.Contains(p.GitHubURL, "/issues/") {
			v.Title = "Issue details"
			v.State = "CLOSED"
			v.Related = []protocol.GitHubReference{{URL: "https://github.com/a/b/pull/290", Title: "Related PR", State: "MERGED"}}
		}
		return protocol.RepositoryResult{GitHub: v}, nil
	case "github.diff":
		return protocol.RepositoryResult{After: "+example"}, nil
	}
	r, err := c.panelTester.Repository(ctx, h, p)
	if p.Action == "history" {
		r.GitHubOrigin = "https://github.com/a/b"
		if p.Scope == "github" {
			if p.GitHubURL != r.GitHubOrigin {
				return protocol.RepositoryResult{}, fmt.Errorf("wrong GitHub origin")
			}
			var b bytes.Buffer
			if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
				return r, err
			}
			r.Avatars = map[string][]byte{"a": b.Bytes()}
			r.History[0].Avatar = "a"
		}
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
		for i := 0; i < 150 && !tt.HasText(label); i++ {
			time.Sleep(time.Millisecond)
			tt.Frame()
		}
		if !tt.HasText(label) {
			t.Fatal(label, tt.Texts())
		}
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
	for i := 0; i < 100 && requests() == 0; i++ {
		time.Sleep(time.Millisecond)
		tt.Frame()
	}
	if requests() != 1 {
		t.Fatal("expected one revision diff")
	}
	click("src/demo.go")
	click("历史")
	wait("fix (#290)")
	click("PR #290")
	wait("Review title")
	click("代码")
	wait("+example")
	click("返回")
	wait("已关联 Issue")
	click("描述")
	if tt.HasText("Summary") {
		t.Fatal("description did not collapse")
	}
	click("Related issue")
	wait("Issue details")
	wait("已关联 PR")
	wait("bob")
	click("Related PR")
	wait("Review title")
	st := a.panelSessionFor(a.activePanelScopePeek())
	if len(st.tabs.Peek()) != 4 {
		t.Fatal("expected separate history, commit, PR and issue tabs")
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
		for i := 0; i < 200 && (h.busy.Peek() || h.enriching.Peek() || len(h.commits.Peek()) == 0); i++ {
			time.Sleep(time.Millisecond)
			tt.Frame()
		}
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
	for i := 0; i < 150 && !tt.HasText("feat/ui"); i++ {
		time.Sleep(time.Millisecond)
		tt.Frame()
	}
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
				rev.Pull = 42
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
	select {
	case <-pt.batch2Started:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for second progressive batch")
	}
	for i := 0; i < 100 && len(h.avatars) == 0; i++ {
		time.Sleep(time.Millisecond)
		tt.Frame()
	}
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
	for i := 0; i < 200 && h.enriching.Peek(); i++ {
		time.Sleep(time.Millisecond)
		tt.Frame()
	}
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
	for i := 0; i < 200 && (st.history.busy.Peek() || len(st.history.commits.Peek()) == 0); i++ {
		time.Sleep(time.Millisecond)
		tt.Frame()
	}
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
	for i := 0; i < 200 && (st.history.busy.Peek() || st.history.enriching.Peek()); i++ {
		time.Sleep(time.Millisecond)
		tt.Frame()
	}
	pt.mu.Lock()
	defer pt.mu.Unlock()
	if !pt.refreshed || pt.githubCalls != callsBefore+2 || st.history.commits.Peek()[0].Pull != 0 {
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
