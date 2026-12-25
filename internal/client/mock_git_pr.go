package client

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

// MockGitPRClient wraps MockClient with an in-memory workspace.repository backend
// enabled by SHOAL_MOCK_GIT_PR=1 so -mock verification can exercise the turn edits
// "Commit & PR" entry, commit/push/PR dialog, AI drafting, same-branch guard,
// merge-conflict banner, and human-readable Git failure cards without altering the
// default MockClient behavior relied on by basic-inspector tests.
type MockGitPRClient struct {
	*MockClient
	repoMu       sync.Mutex
	repoByDir    map[string]*mockRepoState
	prCounter    int
	failNextPush map[string]string
}

type mockRepoState struct {
	branch        string
	defaultBranch string
	remote        string
	upstream      string
	ahead         int
	behind        int
	changes       []protocol.Change
	branches      []string
	remoteBranch  []string
	stashes       []protocol.StashEntry
}

// NewMockGitPRClient constructs a MockClient wrapped with mock Git/PR fixtures.
func NewMockGitPRClient(opts MockOptions) *MockGitPRClient {
	opts.IncludeGitPRFixtures = true
	mc := NewMockClient(opts)
	c := &MockGitPRClient{
		MockClient: mc,
		repoByDir:  make(map[string]*mockRepoState),
		prCounter:  114,
		failNextPush: map[string]string{
			"/Users/dev/shoal/.worktrees/conflict": "To https://github.com/XGrin/Shoal.git\n ! [rejected]        feat/conflict-demo -> feat/conflict-demo (non-fast-forward)\nerror: failed to push some refs to 'https://github.com/XGrin/Shoal.git'\nhint: Updates were rejected because the tip of your current branch is behind",
		},
	}
	c.repoByDir["/Users/dev/shoal"] = &mockRepoState{
		branch:        "feat/git-pr-flow",
		defaultBranch: "main",
		remote:        "origin",
		upstream:      "origin/feat/git-pr-flow",
		ahead:         1,
		branches:      []string{"feat/git-pr-flow", "main", "release/v1"},
		remoteBranch:  []string{"origin/main", "origin/feat/git-pr-flow", "origin/release/v1"},
		changes: []protocol.Change{
			{Path: "internal/ui/panel_git.go", Status: "M", Staged: true, Added: 142, Deleted: 19},
			{Path: "internal/engine/repository.go", Status: "M", Staged: true, Added: 86, Deleted: 12},
			{Path: "internal/protocol/panel.go", Status: "M", Staged: true, Added: 18, Deleted: 2},
			{Path: "internal/ui/panel_git_dialog.go", Status: "A", Added: 264},
			{Path: "internal/ui/panel_git_errors.go", Status: "A", Added: 148},
			{Path: "internal/ui/turn_activity.go", Status: "M", Added: 34, Deleted: 8},
			{Path: "internal/engine/pr.go", Status: "A", Added: 215},
		},
		stashes: []protocol.StashEntry{
			{
				Index:     0,
				Ref:       "stash@{0}",
				OID:       "1111111111111111111111111111111111111111",
				Message:   "wip: experiment with compact diff layout",
				Branch:    "feat/git-pr-flow",
				Timestamp: time.Now().Add(-25 * time.Minute).Unix(),
			},
			{
				Index:     1,
				Ref:       "stash@{1}",
				OID:       "2222222222222222222222222222222222222222",
				Message:   "temp: debug remote host reconnect",
				Branch:    "main",
				Timestamp: time.Now().Add(-3 * time.Hour).Unix(),
			},
		},
	}
	c.repoByDir["/Users/dev/shoal/.worktrees/conflict"] = &mockRepoState{
		branch:        "feat/conflict-demo",
		defaultBranch: "main",
		remote:        "origin",
		upstream:      "origin/feat/conflict-demo",
		ahead:         2,
		behind:        1,
		branches:      []string{"feat/conflict-demo", "main"},
		remoteBranch:  []string{"origin/main", "origin/feat/conflict-demo"},
		changes: []protocol.Change{
			{Path: "internal/ui/panel_git.go", Status: "U"},
			{Path: "internal/engine/repository.go", Status: "U"},
			{Path: "internal/protocol/panel.go", Status: "M", Staged: true, Added: 18},
			{Path: "internal/ui/panel_git_errors.go", Status: "A", Added: 64},
			{Path: "internal/ui/controls.go", Status: "M", Added: 42, Deleted: 9},
		},
	}
	c.repoByDir["/Users/dev/shoal/.worktrees/main-block"] = &mockRepoState{
		branch:        "main",
		defaultBranch: "main",
		remote:        "origin",
		upstream:      "origin/main",
		ahead:         0,
		branches:      []string{"main", "release/v1"},
		remoteBranch:  []string{"origin/main", "origin/release/v1"},
		changes: []protocol.Change{
			{Path: "internal/ui/panel_git.go", Status: "M", Staged: true, Added: 24, Deleted: 6},
			{Path: "internal/ui/panel_git_errors.go", Status: "A", Staged: true, Added: 88},
			{Path: "internal/engine/pr.go", Status: "A", Staged: true, Added: 96},
			{Path: "internal/ui/turn_activity.go", Status: "M", Added: 12, Deleted: 3},
			{Path: "internal/protocol/panel.go", Status: "M", Added: 9},
			{Path: "internal/client/engine_client.go", Status: "M", Added: 4, Deleted: 1},
			{Path: "internal/ui/icons.go", Status: "M", Added: 1},
		},
	}
	return c
}

func (c *MockGitPRClient) repoStateLocked(checkout string) *mockRepoState {
	if st, ok := c.repoByDir[checkout]; ok {
		return st
	}
	return c.repoByDir["/Users/dev/shoal"]
}

func (c *MockGitPRClient) Repository(_ context.Context, _ string, p protocol.RepositoryRequest) (protocol.RepositoryResult, error) {
	c.repoMu.Lock()
	defer c.repoMu.Unlock()
	st := c.repoStateLocked(p.Checkout)

	switch p.Action {
	case "probe":
		return protocol.RepositoryResult{GitState: protocol.GitReady}, nil
	case "status":
		conflicts := 0
		for _, ch := range st.changes {
			if ch.Status == "U" {
				conflicts++
			}
		}
		return protocol.RepositoryResult{
			GitState:      protocol.GitReady,
			Branch:        st.branch,
			DefaultBranch: st.defaultBranch,
			BaseBranch:    st.remote + "/" + st.defaultBranch,
			Remote:        st.remote,
			Upstream:      st.upstream,
			Ahead:         st.ahead,
			Behind:        st.behind,
			Conflicts:     conflicts,
			Author:        "Developer",
			Changes:       slices.Clone(st.changes),
			StashCount:    len(st.stashes),
		}, nil
	case "branches":
		return protocol.RepositoryResult{
			Branch:         st.branch,
			Branches:       slices.Clone(st.branches),
			RemoteBranches: slices.Clone(st.remoteBranch),
		}, nil
	case "stage":
		for i := range st.changes {
			if st.changes[i].Status == "U" {
				continue
			}
			if p.All || st.changes[i].Path == p.Path || slices.Contains(p.Paths, st.changes[i].Path) {
				st.changes[i].Staged = true
				st.changes[i].Partial = false
			}
		}
		return protocol.RepositoryResult{}, nil
	case "unstage":
		for i := range st.changes {
			if p.All || st.changes[i].Path == p.Path || slices.Contains(p.Paths, st.changes[i].Path) {
				st.changes[i].Staged = false
				st.changes[i].Partial = false
			}
		}
		return protocol.RepositoryResult{}, nil
	case "commit":
		if strings.TrimSpace(p.Message) == "" {
			return protocol.RepositoryResult{}, errors.New("请输入有效提交信息")
		}
		remaining := st.changes[:0]
		for _, ch := range st.changes {
			if !ch.Staged {
				remaining = append(remaining, ch)
			}
		}
		st.changes = remaining
		st.ahead++
		return protocol.RepositoryResult{}, nil
	case "push":
		if msg := c.failNextPush[p.Checkout]; msg != "" {
			return protocol.RepositoryResult{}, errors.New(msg)
		}
		st.ahead = 0
		return protocol.RepositoryResult{}, nil
	case "pull":
		delete(c.failNextPush, p.Checkout)
		st.behind = 0
		return protocol.RepositoryResult{}, nil
	case "fetch":
		return protocol.RepositoryResult{}, nil
	case "switch":
		name := strings.TrimSpace(p.Branch)
		if name == "" {
			return protocol.RepositoryResult{}, errors.New("无效分支名")
		}
		st.branch = name
		if !slices.Contains(st.branches, name) {
			st.branches = append([]string{name}, st.branches...)
		}
		return protocol.RepositoryResult{Branch: name}, nil
	case "stash.list":
		return protocol.RepositoryResult{
			Stashes:    slices.Clone(st.stashes),
			StashCount: len(st.stashes),
		}, nil
	case "stash.push":
		msg := strings.TrimSpace(p.Message)
		if msg == "" {
			msg = "WIP on " + st.branch
		}
		oid := fmt.Sprintf("%040x", len(st.stashes)+100)
		entry := protocol.StashEntry{
			Index:     0,
			Ref:       "stash@{0}",
			OID:       oid,
			Message:   msg,
			Branch:    st.branch,
			Timestamp: time.Now().Unix(),
		}
		st.stashes = append([]protocol.StashEntry{entry}, st.stashes...)
		for i := range st.stashes {
			st.stashes[i].Index = i
			st.stashes[i].Ref = fmt.Sprintf("stash@{%d}", i)
		}
		st.changes = nil
		return protocol.RepositoryResult{
			Stashes:    slices.Clone(st.stashes),
			StashCount: len(st.stashes),
		}, nil
	case "stash.apply":
		return protocol.RepositoryResult{
			Stashes:    slices.Clone(st.stashes),
			StashCount: len(st.stashes),
		}, nil
	case "stash.pop", "stash.drop":
		idx := slices.IndexFunc(st.stashes, func(e protocol.StashEntry) bool { return e.OID == p.Revision })
		if idx < 0 {
			return protocol.RepositoryResult{}, errors.New("指定的 Stash 已变更或不存在，请刷新后重试")
		}
		st.stashes = slices.Delete(st.stashes, idx, idx+1)
		for i := range st.stashes {
			st.stashes[i].Index = i
			st.stashes[i].Ref = fmt.Sprintf("stash@{%d}", i)
		}
		return protocol.RepositoryResult{
			Stashes:    slices.Clone(st.stashes),
			StashCount: len(st.stashes),
		}, nil
	case "git.draft_commit":
		if p.Language == "en" {
			return protocol.RepositoryResult{
				CommitMessage: "feat(git): add native stash actions and AI commit drafting",
				DraftSource:   "ai",
			}, nil
		}
		return protocol.RepositoryResult{
			CommitMessage: "feat(git): 支持 Git Stash 管理与 AI 辅助提交/PR 起草",
			DraftSource:   "ai",
		}, nil
	case "pr.draft", "git.draft_pr":
		if p.Language == "en" {
			return protocol.RepositoryResult{
				Branch:      st.branch,
				BaseBranch:  st.defaultBranch,
				Remote:      st.remote,
				PRTitle:     "feat(git): support commit, push and AI-drafted PR flow",
				PRBody:      "- Add turn edits card Commit & PR entry and 3-mode commit dialog\n- Support AI-drafted PR title/body, target branch selection, and draft PR toggle\n- Map 7 Git/PR failure categories and add Ask Agent conflict resolution",
				DraftSource: "ai",
			}, nil
		}
		return protocol.RepositoryResult{
			Branch:      st.branch,
			BaseBranch:  st.defaultBranch,
			Remote:      st.remote,
			PRTitle:     "feat(git): 改动卡片一键提交、推送并创建 PR",
			PRBody:      "- 新增提交对话框与三档操作切换（提交 / 提交并推送 / 提交、推送并创建 PR）\n- 集成 AI 自动起草 PR 标题与描述，支持目标分支选择与草稿 PR\n- 新增合并冲突「让 Agent 解决冲突」入口与 7 类人话失败原因卡片",
			DraftSource: "ai",
		}, nil
	case "pr.create", "github.create_pr":
		base := strings.TrimSpace(p.Base)
		if base == "" {
			base = st.defaultBranch
		}
		if st.branch == base {
			return protocol.RepositoryResult{}, fmt.Errorf("源分支与目标分支均为 %s，无法直接创建 PR", st.branch)
		}
		c.prCounter++
		return protocol.RepositoryResult{
			Branch:     st.branch,
			BaseBranch: base,
			Remote:     st.remote,
			PullNumber: c.prCounter,
			PullURL:    fmt.Sprintf("https://github.com/XGrin/Shoal/pull/%d", c.prCounter),
		}, nil
	case "diff":
		return protocol.RepositoryResult{
			Before: "package ui\n\n// previous implementation\n",
			After:  "package ui\n\n// updated commit & PR workflow\n",
		}, nil
	default:
		return protocol.RepositoryResult{}, nil
	}
}
