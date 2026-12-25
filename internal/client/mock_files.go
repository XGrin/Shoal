package client

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

type mockRepoFile struct {
	content  string
	readOnly bool
	encoding string
}

// MockRepositoryClient wraps MockClient with an in-memory workspace repository
// so -mock runs with SHOAL_MOCK_FILES=1 can exercise multi-file tabs, editing,
// saving, conflict detection, and read-only non-UTF-8 viewing.
type MockRepositoryClient struct {
	*MockClient
	repoMu            sync.Mutex
	files             map[string]*mockRepoFile
	baseline          map[string]string
	conflictFirstSave bool
	conflictedOnce    map[string]bool
}

// WithMockRepository wraps mc with an in-memory repository backend.
func WithMockRepository(mc *MockClient, conflictFirstSave bool) *MockRepositoryClient {
	files := map[string]*mockRepoFile{
		"internal/ui/panel_files.go": {
			encoding: "utf-8",
			content: strings.Join([]string{
				"package ui",
				"",
				"import (",
				"\t\"fmt\"",
				"\t\"path/filepath\"",
				"\t\"strings\"",
				")",
				"",
				"// FileTabState tracks open buffers and disk conflict status.",
				"type FileTabState struct {",
				"\tPath         string",
				"\tDirty        bool",
				"\tSaving       bool",
				"\tDiskConflict bool",
				"\tReadOnly     bool",
				"}",
				"",
				"func (p *FilesPanel) OpenFileTab(relPath string) error {",
				"\tclean := filepath.Clean(relPath)",
				"\tif strings.HasPrefix(clean, \"..\") {",
				"\t\treturn fmt.Errorf(\"invalid workspace path: %s\", relPath)",
				"\t}",
				"\tp.activeTab = clean",
				"\tp.ensureTabVisible(clean)",
				"\treturn nil",
				"}",
			}, "\n") + "\n",
		},
		"internal/ui/panel.go": {
			encoding: "utf-8",
			content: strings.Join([]string{
				"package ui",
				"",
				"// workspacePanel owns per-session tabs and file buffers.",
				"type workspacePanel struct {",
				"\tmounted bool",
				"}",
			}, "\n") + "\n",
		},
		"internal/ui/panel_git.go": {
			encoding: "utf-8",
			content: strings.Join([]string{
				"package ui",
				"",
				"// panelGitState holds changes and branch status for the active workspace.",
				"type panelGitState struct {",
				"\tneedsRefresh bool",
				"}",
			}, "\n") + "\n",
		},
		"internal/ui/controls.go": {
			encoding: "utf-8",
			content: strings.Join([]string{
				"package ui",
				"",
				"const (",
				"\ttoolbarControl = 28",
				"\trheaRadiusControl = 10",
				")",
			}, "\n") + "\n",
		},
		"internal/ui/app.go": {
			encoding: "utf-8",
			content: strings.Join([]string{
				"package ui",
				"",
				"// App coordinates conversations, panels, and shortcuts.",
				"func (a *App) Version() string {",
				"\treturn a.appVersion",
				"}",
			}, "\n") + "\n",
		},
		"internal/engine/repository.go": {
			encoding: "utf-8",
			content: strings.Join([]string{
				"package engine",
				"",
				"// Repository handles read, write, stat, files, and Git actions.",
				"const panelLimit = 1 << 20",
			}, "\n") + "\n",
		},
		"testdata/legacy_gbk.txt": {
			encoding: "gb18030",
			readOnly: true,
			content: strings.Join([]string{
				"# Shoal 编码兼容测试样例 (GBK / CP936)",
				"# 生成时间: 2026-12-25 14:32:09",
				"",
				"[system]",
				"app_name = Shoal Workspace",
				"encoding = GBK (detected, non-UTF-8)",
				"read_only = true",
				"",
				"[legacy_records]",
				"001 | 华东区节点_01 | 状态: 在线 | 延迟: 12ms",
				"002 | 华北区节点_02 | 状态: 在线 | 延迟: 18ms",
				"003 | 华南区节点_03 | 状态: 维护中 | 延迟: --",
				"",
				"说明：",
				"1. 此文件包含传统 GBK 多字节中文字符，用于验证文件查看器只读解码。",
				"2. 为防止编码损坏，编辑器已自动锁定写入权限。",
				"3. 如需修改内容，请先在外部工具中转换为 UTF-8 编码。",
				"EOF",
			}, "\n") + "\n",
		},
	}
	base := make(map[string]string, len(files))
	for k, f := range files {
		base[k] = f.content
	}
	return &MockRepositoryClient{
		MockClient:        mc,
		files:             files,
		baseline:          base,
		conflictFirstSave: conflictFirstSave,
		conflictedOnce:    make(map[string]bool),
	}
}

func mockHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func (m *MockRepositoryClient) Repository(_ context.Context, _ string, p protocol.RepositoryRequest) (protocol.RepositoryResult, error) {
	m.repoMu.Lock()
	defer m.repoMu.Unlock()

	switch p.Action {
	case "probe":
		return protocol.RepositoryResult{GitState: protocol.GitReady}, nil
	case "files":
		prefix := strings.Trim(p.Path, "/")
		dirSet := make(map[string]bool)
		var fileNames []string
		for rel := range m.files {
			var rest string
			if prefix == "" {
				rest = rel
			} else if strings.HasPrefix(rel, prefix+"/") {
				rest = strings.TrimPrefix(rel, prefix+"/")
			} else {
				continue
			}
			if idx := strings.IndexByte(rest, '/'); idx >= 0 {
				dirSet[rest[:idx]] = true
			} else {
				fileNames = append(fileNames, rest)
			}
		}
		var dirs []string
		for d := range dirSet {
			dirs = append(dirs, d)
		}
		sort.Strings(dirs)
		sort.Strings(fileNames)
		var changes []protocol.Change
		for _, d := range dirs {
			changes = append(changes, protocol.Change{Path: d, Status: "dir"})
		}
		for _, f := range fileNames {
			changes = append(changes, protocol.Change{Path: f, Status: "file"})
		}
		return protocol.RepositoryResult{Changes: changes}, nil
	case "read":
		f, ok := m.files[p.Path]
		if !ok {
			return protocol.RepositoryResult{}, fmt.Errorf("file not found: %s", p.Path)
		}
		return protocol.RepositoryResult{
			After:    f.content,
			FileHash: mockHash(f.content),
			ReadOnly: f.readOnly,
			Encoding: f.encoding,
			ModTime:  time.Now().UnixNano(),
		}, nil
	case "stat":
		hashes := make(map[string]string, len(p.Paths)+1)
		paths := p.Paths
		if p.Path != "" {
			paths = append([]string{p.Path}, paths...)
		}
		for _, rel := range paths {
			if f, ok := m.files[rel]; ok {
				hashes[rel] = mockHash(f.content)
			} else {
				hashes[rel] = ""
			}
		}
		return protocol.RepositoryResult{FileHashes: hashes}, nil
	case "write":
		f, ok := m.files[p.Path]
		if !ok {
			if !p.Force {
				return protocol.RepositoryResult{}, ErrFileConflict
			}
			f = &mockRepoFile{encoding: "utf-8"}
			m.files[p.Path] = f
		}
		if f.readOnly && !p.Force {
			return protocol.RepositoryResult{}, fmt.Errorf("非 UTF-8 文件以只读方式打开，无法保存")
		}
		if m.conflictFirstSave && !p.Force && !m.conflictedOnce[p.Path] {
			m.conflictedOnce[p.Path] = true
			f.content = "// Updated externally by Agent\n" + f.content
			return protocol.RepositoryResult{FileHash: mockHash(f.content)}, ErrFileConflict
		}
		curHash := mockHash(f.content)
		if !p.Force && p.ExpectedHash != "" && curHash != p.ExpectedHash {
			return protocol.RepositoryResult{FileHash: curHash}, ErrFileConflict
		}
		f.content = p.Content
		f.readOnly = false
		f.encoding = "utf-8"
		return protocol.RepositoryResult{
			FileHash: mockHash(f.content),
			Encoding: "utf-8",
			ModTime:  time.Now().UnixNano(),
		}, nil
	case "status":
		var changes []protocol.Change
		for rel, f := range m.files {
			if base, ok := m.baseline[rel]; !ok || base != f.content {
				changes = append(changes, protocol.Change{Path: rel, Status: "M", Added: 2, Deleted: 1})
			}
		}
		if len(changes) == 0 {
			changes = append(changes, protocol.Change{Path: "internal/ui/panel_files.go", Status: "M", Added: 4, Deleted: 1})
		}
		sort.Slice(changes, func(i, j int) bool { return changes[i].Path < changes[j].Path })
		return protocol.RepositoryResult{
			Branch:     "main",
			BaseBranch: "origin/main",
			Upstream:   "origin/main",
			Changes:    changes,
		}, nil
	case "diff":
		f, ok := m.files[p.Path]
		if !ok {
			return protocol.RepositoryResult{}, nil
		}
		before := m.baseline[p.Path]
		if before == f.content {
			before = "// previous version of " + path.Base(p.Path) + "\n" + before
		}
		return protocol.RepositoryResult{Before: before, After: f.content}, nil
	case "branches":
		return protocol.RepositoryResult{
			Branch:   "main",
			Branches: []string{"main"},
		}, nil
	case "history":
		return protocol.RepositoryResult{
			Branch: "main",
			History: []protocol.Revision{
				{ID: "1111111111111111111111111111111111111111", Title: "feat(ui): multi-file tabs and save", Author: "Dev", Date: "2026-12-25", Timestamp: time.Now().Add(-time.Hour).Unix(), Refs: []string{"HEAD -> main"}},
			},
		}, nil
	default:
		return protocol.RepositoryResult{Branch: "main"}, nil
	}
}
