package client

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/XGrin/Shoal/internal/protocol"
)

var mockComposerPaths = []string{
	"cmd/",
	"cmd/shoal/",
	"cmd/shoal/main.go",
	"cmd/shoald/",
	"cmd/shoald/main.go",
	"docs/",
	"docs/BUILD.md",
	"docs/DESIGN.md",
	"internal/",
	"internal/client/",
	"internal/client/engine_client.go",
	"internal/client/prefs.go",
	"internal/client/types.go",
	"internal/engine/",
	"internal/engine/composer.go",
	"internal/engine/composer_github.go",
	"internal/engine/engine.go",
	"internal/engine/github.go",
	"internal/engine/repository.go",
	"internal/protocol/",
	"internal/protocol/composer.go",
	"internal/protocol/composer_match.go",
	"internal/protocol/github.go",
	"internal/ui/",
	"internal/ui/app.go",
	"internal/ui/composer.go",
	"internal/ui/composer_completion.go",
	"internal/ui/composer_tokens.go",
	"internal/ui/controls.go",
	"internal/ui/panel_github.go",
	"internal/ui/settings_sections.go",
	"internal/ui/theme.go",
	"README.md",
}

type mockGitHubEntry struct {
	repo   string
	kind   string
	number int
	state  string
	title  string
}

var mockGitHubEntries = []mockGitHubEntry{
	{"XGrin/Shoal", "issue", 195, "OPEN", "输入框补全增强——@ 文件与 # GitHub 补全"},
	{"XGrin/Shoal", "pr", 188, "OPEN", "fix(auth): enforce token validation on remote engine"},
	{"XGrin/Shoal", "pr", 174, "MERGED", "feat(auth): remote pairing & TLS fingerprint check"},
	{"XGrin/Shoal", "pr", 192, "DRAFT", "wip(auth): passkey session refresh experiment"},
	{"XGrin/Shoal", "pr", 161, "CLOSED", "chore(auth): legacy bearer fallback cleanup"},
	{"XGrin/Shoal", "pr", 184, "MERGED", "优化工作区面板文件预览与搜索"},
	{"XGrin/Shoal", "pr", 191, "OPEN", "feat(ui): 移动端输入框触控优化"},
	{"XGrin/Shoal", "pr", 193, "DRAFT", "wip(engine): 远端补全缓存与防抖"},
	{"egoist/mygo", "pr", 3286, "MERGED", "terminal: build libghostty-vt for iOS/Android"},
	{"egoist/mygo", "issue", 3214, "OPEN", "mobile sheet detent layout alignment"},
	{"egoist/mygo", "pr", 3190, "DRAFT", "text: refine IME composition caret handling"},
}

// Complete provides deterministic fuzzy file and GitHub Issue/PR completions in -mock mode.
func (m *MockClient) Complete(_ context.Context, _ string, p protocol.CompletionParams) ([]protocol.Completion, error) {
	switch p.Trigger {
	case "@":
		qLower := strings.ToLower(p.Query)
		scopedDir := protocol.ResolveComposerDirScope(qLower, func(dirPrefix string) bool {
			for _, path := range mockComposerPaths {
				if strings.HasPrefix(strings.ToLower(path), dirPrefix) {
					return true
				}
			}
			return false
		})
		type scored struct {
			path  string
			score int
		}
		var matches []scored
		for _, path := range mockComposerPaths {
			score, ok := protocol.ScoreComposerPath(path, strings.ToLower(path), qLower, scopedDir)
			if !ok {
				continue
			}
			matches = append(matches, scored{path: path, score: score})
		}
		slices.SortFunc(matches, func(a, b scored) int {
			if a.score != b.score {
				if a.score > b.score {
					return -1
				}
				return 1
			}
			if len(a.path) != len(b.path) {
				if len(a.path) < len(b.path) {
					return -1
				}
				return 1
			}
			return strings.Compare(a.path, b.path)
		})
		out := make([]protocol.Completion, len(matches))
		for i, item := range matches {
			out[i] = protocol.Completion{Value: item.path}
		}
		return out, nil

	case "#":
		if forced := strings.TrimSpace(os.Getenv("SHOAL_MOCK_GITHUB_COMPLETE_STATE")); forced != "" {
			repo := p.Repo
			if repo == "" && forced != protocol.CompletionStatusNoRemote {
				repo = "XGrin/Shoal"
			}
			return []protocol.Completion{{Status: forced, Repo: repo}}, nil
		}
		explicitRepo := strings.TrimSpace(p.Repo) != ""
		targetRepo := "XGrin/Shoal"
		if explicitRepo {
			owner, name, ok := protocol.ParseGitHubRepo(p.Repo)
			if !ok {
				return []protocol.Completion{{Status: protocol.CompletionStatusInvalidRepo}}, nil
			}
			targetRepo = owner + "/" + name
		}
		q := strings.ToLower(strings.TrimSpace(p.Query))
		var out []protocol.Completion
		for _, e := range mockGitHubEntries {
			if !strings.EqualFold(e.repo, targetRepo) {
				continue
			}
			numStr := strconv.Itoa(e.number)
			if q != "" && !strings.Contains(numStr, q) && !strings.Contains(strings.ToLower(e.title), q) {
				continue
			}
			seg := "issues"
			if e.kind == "pr" {
				seg = "pull"
			}
			val := fmt.Sprintf("#%d", e.number)
			if explicitRepo {
				val = fmt.Sprintf("%s#%d", e.repo, e.number)
			}
			out = append(out, protocol.Completion{
				Value:  val,
				Detail: e.title,
				Kind:   e.kind,
				Number: e.number,
				State:  e.state,
				URL:    fmt.Sprintf("https://github.com/%s/%s/%d", strings.ToLower(e.repo), seg, e.number),
				Repo:   e.repo,
			})
		}
		if len(out) == 0 {
			return []protocol.Completion{{Status: protocol.CompletionStatusEmpty, Repo: targetRepo}}, nil
		}
		return out, nil

	default:
		return nil, nil
	}
}

// ChangeGitHubLink updates in-memory GitHub links on a mock session and notifies listeners.
func (m *MockClient) ChangeGitHubLink(_ context.Context, key SessionKey, change protocol.LinkChange) error {
	u, err := protocol.GitHubURL(change.URL)
	if err != nil {
		return err
	}
	m.mu.Lock()
	s, ok := m.sessions[key]
	if !ok {
		m.mu.Unlock()
		return ErrSessionNotFound
	}
	if change.Remove {
		s.GitHub = slices.DeleteFunc(slices.Clone(s.GitHub), func(v string) bool { return v == u })
	} else if !slices.Contains(s.GitHub, u) {
		s.GitHub = append(slices.Clone(s.GitHub), u)
	}
	cp := *s
	cp.GitHub = slices.Clone(s.GitHub)
	m.mu.Unlock()
	m.emit(Event{Kind: EventSessionUpdated, HostID: key.HostID, SessionID: key.SessionID, Session: &cp})
	return nil
}
