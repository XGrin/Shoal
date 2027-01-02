package client

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

type mockShowcaseGitHubItem struct {
	url          string
	repo         string
	kind         string // "pr" or "issue"
	number       int
	state        string // OPEN, MERGED, CLOSED
	stateReason  string // COMPLETED, NOT_PLANNED, etc.
	isDraft      bool
	title        string
	body         string
	author       string
	headRef      string
	baseRef      string
	changedFiles int
	additions    int
	deletions    int
	labels       []string
	comments     int
	checksPassed int
	age          time.Duration
}

var mockShowcaseGitHubItems = []mockShowcaseGitHubItem{
	{
		url:      "https://github.com/xgrin/shoal/issues/231",
		repo:     "XGrin/Shoal",
		kind:     "issue",
		number:   231,
		state:    "OPEN",
		title:    "侧边栏信息架构与对齐网格重构",
		body:     "重构桌面与移动端侧边栏卡片层级、独立项目包裹容器、设备范围选择器与关联 PR/Issue 状态展示。",
		author:   "XGrin",
		labels:   []string{"enhancement", "ui"},
		comments: 6,
		age:      18 * time.Hour,
	},
	{
		url:          "https://github.com/xgrin/shoal/pull/119",
		repo:         "XGrin/Shoal",
		kind:         "pr",
		number:       119,
		state:        "MERGED",
		title:        "feat(ui): Codex 流式输出与取消状态同步",
		body:         "对齐 Codex 流式输出节流与取消后的状态回落，补充竞态与取消回归测试。",
		author:       "developer",
		headRef:      "feat/codex-stream-cancel",
		baseRef:      "main",
		changedFiles: 5,
		additions:    192,
		deletions:    41,
		checksPassed: 3,
		age:          26 * time.Hour,
	},
	{
		url:          "https://github.com/xgrin/shoal/pull/229",
		repo:         "XGrin/Shoal",
		kind:         "pr",
		number:       229,
		state:        "OPEN",
		title:        "feat(ui): 侧边栏分组卡片与关联 PR 徽标",
		body:         "统一侧边栏卡片前置 Agent 图标、左项目右设备布局、独立项目包裹卡片及可点击 GitHub 状态徽标。",
		author:       "developer",
		headRef:      "feat/sidebar-grid",
		baseRef:      "main",
		changedFiles: 6,
		additions:    318,
		deletions:    94,
		checksPassed: 4,
		age:          3 * time.Hour,
	},
	{
		url:          "https://github.com/xgrin/shoal/pull/214",
		repo:         "XGrin/Shoal",
		kind:         "pr",
		number:       214,
		state:        "CLOSED",
		title:        "chore(edge): 旧版 WSS 握手降级兼容清理",
		body:         "该方案已被证书热轮换重构替代，关闭本拉取请求。",
		author:       "ops-bot",
		headRef:      "chore/wss-legacy-cleanup",
		baseRef:      "release/2.4",
		changedFiles: 3,
		additions:    27,
		deletions:    112,
		age:          52 * time.Hour,
	},
	{
		url:         "https://github.com/xgrin/shoal/issues/208",
		repo:        "XGrin/Shoal",
		kind:        "issue",
		number:      208,
		state:       "CLOSED",
		stateReason: "COMPLETED",
		title:       "WSS 证书热轮换与断线事件补齐",
		body:        "在远端网关证书热加载期间保持活跃连接并在重连后通过事件序号自动回补。",
		author:      "XGrin",
		labels:      []string{"edge", "reliability"},
		comments:    4,
		age:         72 * time.Hour,
	},
}

// MockSidebarShowcaseClient wraps MockClient with deterministic GitHub status
// and detail responses for -mock sidebar showcase verification without changing
// the default MockClient interface set used by unit tests.
type MockSidebarShowcaseClient struct {
	*MockClient
}

// WithMockSidebarShowcase wraps mc with repository github.status / github.view
// responses covering OPEN, MERGED, CLOSED, and COMPLETED showcase items.
func WithMockSidebarShowcase(mc *MockClient) *MockSidebarShowcaseClient {
	return &MockSidebarShowcaseClient{MockClient: mc}
}

func (c *MockSidebarShowcaseClient) Repository(_ context.Context, _ string, p protocol.RepositoryRequest) (protocol.RepositoryResult, error) {
	switch p.Action {
	case "github.status":
		refs := make([]protocol.GitHubReference, 0, len(mockShowcaseGitHubItems)+len(mockGitHubEntries))
		seen := make(map[string]bool, len(mockShowcaseGitHubItems))
		for _, it := range mockShowcaseGitHubItems {
			seen[it.url] = true
			refs = append(refs, protocol.GitHubReference{
				URL:         it.url,
				Title:       it.title,
				State:       it.state,
				StateReason: it.stateReason,
				IsDraft:     it.isDraft,
			})
		}
		for _, e := range mockGitHubEntries {
			seg := "issues"
			if e.kind == "pr" {
				seg = "pull"
			}
			u := fmt.Sprintf("https://github.com/%s/%s/%d", strings.ToLower(e.repo), seg, e.number)
			if seen[u] {
				continue
			}
			state := e.state
			draft := state == "DRAFT"
			if draft {
				state = "OPEN"
			}
			refs = append(refs, protocol.GitHubReference{
				URL:     u,
				Title:   e.title,
				State:   state,
				IsDraft: draft,
			})
		}
		return protocol.RepositoryResult{GitHubRefs: refs}, nil

	case "github.view":
		now := time.Now().UTC()
		for _, it := range mockShowcaseGitHubItems {
			if !strings.EqualFold(it.url, p.GitHubURL) {
				continue
			}
			createdAt := now.Add(-it.age).Format(time.RFC3339)
			item := &protocol.GitHubItem{
				Title:       it.title,
				Body:        it.body,
				State:       it.state,
				StateReason: it.stateReason,
				IsDraft:     it.isDraft,
				CreatedAt:   createdAt,
				Author:      protocol.GitHubActor{Login: it.author},
			}
			if it.kind == "pr" {
				item.HeadRefName = it.headRef
				item.BaseRefName = it.baseRef
				item.ChangedFiles = it.changedFiles
				item.Additions = it.additions
				item.Deletions = it.deletions
				switch it.state {
				case "MERGED":
					item.MergedAt = now.Add(-it.age / 2).Format(time.RFC3339)
				case "CLOSED":
					item.ClosedAt = now.Add(-it.age / 2).Format(time.RFC3339)
				case "OPEN":
					for i := 0; i < it.checksPassed; i++ {
						item.StatusCheckRollup = append(item.StatusCheckRollup, protocol.GitHubCheck{
							Name:       fmt.Sprintf("ci/check-%d", i+1),
							Conclusion: "SUCCESS",
						})
					}
				}
			} else {
				if it.state == "CLOSED" {
					item.ClosedAt = now.Add(-it.age / 2).Format(time.RFC3339)
				}
				for _, lb := range it.labels {
					item.Labels = append(item.Labels, struct{ Name string }{Name: lb})
				}
				for i := 0; i < it.comments; i++ {
					item.Comments = append(item.Comments, protocol.GitHubActivity{
						Author:    protocol.GitHubActor{Login: "developer"},
						Body:      fmt.Sprintf("跟进记录 #%d：已确认视觉与交互细节。", i+1),
						CreatedAt: now.Add(-it.age + time.Duration(i+1)*time.Hour).Format(time.RFC3339),
					})
				}
			}
			return protocol.RepositoryResult{GitHub: item}, nil
		}
		for _, e := range mockGitHubEntries {
			seg := "issues"
			if e.kind == "pr" {
				seg = "pull"
			}
			u := fmt.Sprintf("https://github.com/%s/%s/%d", strings.ToLower(e.repo), seg, e.number)
			if !strings.EqualFold(u, p.GitHubURL) {
				continue
			}
			state := e.state
			draft := state == "DRAFT"
			if draft {
				state = "OPEN"
			}
			createdAt := now.Add(-24 * time.Hour).Format(time.RFC3339)
			return protocol.RepositoryResult{
				GitHub: &protocol.GitHubItem{
					Title:     e.title,
					Body:      fmt.Sprintf("Mock GitHub details for %s #%d.", e.repo, e.number),
					State:     state,
					IsDraft:   draft,
					CreatedAt: createdAt,
					Author:    protocol.GitHubActor{Login: "developer"},
				},
			}, nil
		}
		return protocol.RepositoryResult{}, errors.New("not found")

	case "status":
		return protocol.RepositoryResult{
			Branch:        "main",
			DefaultBranch: "main",
			Remote:        "origin",
			GitHubOrigin:  "https://github.com/XGrin/Shoal.git",
		}, nil
	case "branches":
		return protocol.RepositoryResult{
			Branch:   "main",
			Branches: []string{"main"},
		}, nil
	default:
		return protocol.RepositoryResult{}, nil
	}
}
