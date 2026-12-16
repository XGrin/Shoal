package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/XGrin/Shoal/internal/protocol"
)

const panelLimit = 1 << 20

var objectID = regexp.MustCompile("^[a-f0-9]{40}([a-f0-9]{24})?$")

func panelError(s string) error { return fmt.Errorf("%w: %s", ErrSessionLocation, s) }

func validateRepoRelPath(rel string) error {
	if rel == "" {
		return nil
	}
	if !filepath.IsLocal(rel) || filepath.ToSlash(filepath.Clean(rel)) != rel || rel == "." || strings.Contains(rel, "\\") {
		return panelError("无效路径")
	}
	for _, part := range strings.Split(rel, "/") {
		if strings.EqualFold(part, ".git") {
			return panelError("无效路径")
		}
	}
	return nil
}

// ensureNoSymlink rejects any symlink component along rel inside root so a
// relative symlink inside the workspace (e.g. link -> .git) cannot bypass .git isolation.
func ensureNoSymlink(root *os.Root, rel string) error {
	if rel == "" || rel == "." {
		return nil
	}
	parts := strings.Split(rel, "/")
	cur := ""
	for _, part := range parts {
		if cur == "" {
			cur = part
		} else {
			cur += "/" + part
		}
		info, err := root.Lstat(cur)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return panelError("无效路径")
		}
	}
	return nil
}

// ensureNoParentSymlink checks every parent directory component of rel inside root while
// allowing the leaf itself to be a symlink (so tracked symlinks or files replaced by symlinks
// can still be safely discarded by Git without risking .git directory traversal).
func ensureNoParentSymlink(root *os.Root, rel string) error {
	dir := path.Dir(rel)
	if dir == "." || dir == "" {
		return nil
	}
	return ensureNoSymlink(root, dir)
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}

func (e *Engine) Repository(ctx context.Context, p protocol.RepositoryRequest) (r protocol.RepositoryResult, err error) {
	w, err := e.store.GetWorkspace(p.WorkspaceID)
	if err != nil {
		return r, err
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if p.Action == "github.status" {
		ss, err := e.store.GetSession(p.SessionID)
		if err != nil {
			return r, err
		}
		if ss.WorkspaceID != w.ID {
			return r, panelError("会话与项目不匹配")
		}
		r.GitHubRefs, err = githubLinkedStatuses(ctx, ss.GitHub)
		return r, err
	}
	if strings.HasPrefix(p.Action, "github.") {
		return e.githubCache.githubRequest(ctx, p)
	}
	dir := w.RootPath
	if p.Checkout != "" && p.Checkout != dir {
		dir, err = registeredCheckout(ctx, dir, p.Checkout)
		if err != nil {
			return r, err
		}
	}
	if p.Revision != "" && !objectID.MatchString(p.Revision) {
		return r, panelError("无效提交")
	}
	if err := validateRepoRelPath(p.Path); err != nil {
		return r, err
	}
	targetPaths := make([]string, 0, len(p.Paths)+1)
	if p.Path != "" {
		targetPaths = append(targetPaths, p.Path)
	}
	for _, rel := range p.Paths {
		if rel == "" {
			continue
		}
		if err := validateRepoRelPath(rel); err != nil {
			return r, err
		}
		targetPaths = append(targetPaths, rel)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return r, err
	}
	defer root.Close()
	readFile := func(rel string) (string, error) {
		if rel == "" {
			return "", panelError("请选择文件")
		}
		if err := ensureNoSymlink(root, rel); err != nil {
			return "", err
		}
		info, err := root.Lstat(rel)
		if err != nil {
			return "", err
		}
		if !info.Mode().IsRegular() || info.Size() > panelLimit {
			return "", panelError("仅支持 1 MB 以内的文本文件")
		}
		f, err := root.Open(rel)
		if err != nil {
			return "", err
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, panelLimit+1))
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
	countLines := func(rel string) int {
		if err := ensureNoSymlink(root, rel); err != nil {
			return 0
		}
		info, err := root.Lstat(rel)
		if err != nil || !info.Mode().IsRegular() || info.Size() > panelLimit || info.Size() == 0 {
			return 0
		}
		f, err := root.Open(rel)
		if err != nil {
			return 0
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, panelLimit))
		if err != nil || len(b) == 0 || !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
			return 0
		}
		n := bytes.Count(b, []byte{'\n'})
		if b[len(b)-1] != '\n' {
			n++
		}
		return n
	}

	defer func() {
		for _, v := range []string{r.Before, r.After} {
			if len(v) > panelLimit || !utf8.ValidString(v) || strings.ContainsRune(v, 0) {
				r = protocol.RepositoryResult{}
				err = panelError("无法预览二进制或过大的文件")
			}
		}
	}()

	switch p.Action {
	case "read":
		r.After, err = readFile(p.Path)
		return
	case "files":
		path := p.Path
		if path == "" {
			path = "."
		} else if err := ensureNoSymlink(root, path); err != nil {
			return r, err
		}
		entries, err := fs.ReadDir(root.FS(), path)
		if err != nil {
			return r, err
		}
		var dirs, files []protocol.Change
		for _, f := range entries {
			if strings.EqualFold(f.Name(), ".git") || f.Type()&os.ModeSymlink != 0 {
				continue
			}
			if f.IsDir() {
				dirs = append(dirs, protocol.Change{Path: f.Name(), Status: "dir"})
			} else {
				files = append(files, protocol.Change{Path: f.Name(), Status: "file"})
			}
		}
		sort.Slice(dirs, func(i, j int) bool { return strings.ToLower(dirs[i].Path) < strings.ToLower(dirs[j].Path) })
		sort.Slice(files, func(i, j int) bool { return strings.ToLower(files[i].Path) < strings.ToLower(files[j].Path) })
		r.Changes = append(dirs, files...)
		return r, nil
	}

	switch p.Action {
	case "init", "stage", "unstage", "discard", "pull", "commit", "push", "fetch", "switch":
		release, e := e.store.BeginCheckoutAt(p.WorkspaceID, dir)
		if e != nil {
			return r, e
		}
		defer release()
	}

	hooks, err := e.emptyHooksDir()
	if err != nil {
		return r, err
	}
	git := func(args ...string) (string, error) { return panelGit(ctx, dir, hooks, "", args...) }

	if p.Action == "probe" || p.Action == "init" {
		// Git reports ordinary folders in the C locale set by panelGitEnv.
		top, probeErr := git("rev-parse", "--show-toplevel")
		switch {
		case errors.Is(probeErr, exec.ErrNotFound):
			r.GitState = protocol.GitUnavailable
		case probeErr != nil:
			if !strings.Contains(probeErr.Error(), "fatal: not a git repository (or any") {
				return r, probeErr
			}
			// Never initialize over a damaged repository or a linked .git file.
			if _, statErr := root.Lstat(".git"); !os.IsNotExist(statErr) {
				return r, probeErr
			}
			r.GitState = protocol.GitUninitialized
			if p.Action == "init" {
				if _, err = git("init", "--quiet", "--template="); err != nil {
					return r, err
				}
				r.GitState = protocol.GitReady
			}
		default:
			top = strings.TrimRight(top, "\r\n")
			base, e := os.Stat(top)
			if e != nil {
				return r, e
			}
			current, e := root.Stat(".")
			if e != nil {
				return r, e
			}
			if os.SameFile(base, current) {
				r.GitState = protocol.GitReady
			} else {
				r.GitState = protocol.GitSubdirectory
				r.GitRoot = top
			}
		}
		return r, nil
	}

	if prefix, err := git("rev-parse", "--show-prefix"); err != nil || strings.TrimRight(prefix, "\r\n") != "" {
		return r, panelError("请选择 Git 仓库根目录")
	}

	var turnTree string
	if p.Scope == "turn" && (p.Action == "status" || p.Action == "diff") {
		if p.SessionID != "" {
			sess, err := e.store.GetSession(p.SessionID)
			if err != nil {
				return r, err
			}
			if sess.WorkspaceID != p.WorkspaceID || (sess.CWD != "" && sess.CWD != dir) {
				return r, panelError("会话与工作目录不匹配")
			}
			trees, err := e.turnTrees()
			if err != nil {
				return r, err
			}
			t := trees[p.SessionID]
			if t.Dir == dir && objectID.MatchString(t.Tree) {
				if _, ce := git("cat-file", "-e", t.Tree+"^{tree}"); ce == nil {
					turnTree = t.Tree
				} else {
					// Prune stale turn snapshot after git gc so the UI gracefully shows TurnMissing.
					e.deleteTurnTrees([]string{p.SessionID})
				}
			}
		}
		if turnTree == "" {
			if p.Action == "diff" {
				return r, panelError("尚无本轮快照")
			}
			r.TurnMissing = true
		}
	}
	hasHead := func() bool {
		_, e := git("rev-parse", "--verify", "HEAD")
		return e == nil
	}

	resolveBaseBranch := func(curBranch string) (name, mergeBase string) {
		if p.Scope == "branch" && p.Branch != "" {
			ref := "refs/heads/" + p.Branch
			if strings.HasPrefix(p.Branch, "refs/remotes/") {
				ref = p.Branch
			}
			if _, e := git("check-ref-format", ref); e != nil {
				return "", ""
			}
			mb, e := git("merge-base", ref, "HEAD")
			if e != nil {
				return "", ""
			}
			return strings.TrimPrefix(p.Branch, "refs/remotes/"), strings.TrimSpace(mb)
		}
		candidates := []string{}
		if ref, e := git("symbolic-ref", "--short", "refs/remotes/origin/HEAD"); e == nil {
			if trimmed := strings.TrimSpace(ref); trimmed != "" {
				candidates = append(candidates, trimmed)
			}
		}
		candidates = append(candidates, "origin/main", "origin/master", "main", "master")
		for _, cand := range candidates {
			if cand == curBranch || cand == "origin/"+curBranch {
				// Still allow merge-base against origin/<cur> if different from local HEAD? Prefer base branches.
				if cand == curBranch {
					continue
				}
			}
			if _, e := git("rev-parse", "--verify", "--quiet", cand); e != nil {
				continue
			}
			if mb, e := git("merge-base", cand, "HEAD"); e == nil {
				return cand, strings.TrimSpace(mb)
			}
		}
		return "", ""
	}

	tracking := func(ref, upstream string) error {
		counts, e := git("rev-list", "--left-right", "--count", ref+"..."+upstream, "--")
		if e != nil {
			return e
		}
		if _, e = fmt.Sscan(counts, &r.Ahead, &r.Behind); e != nil {
			return fmt.Errorf("parse git tracking counts: %w", e)
		}
		return nil
	}
	parseRefs := func(raw string) []string {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return nil
		}
		parts := strings.Split(raw, ",")
		out := make([]string, 0, len(parts))
		for _, item := range parts {
			item = strings.TrimSpace(item)
			if item != "" {
				out = append(out, item)
			}
		}
		return out
	}

	if p.Action == "diff" && p.Path == "" {
		return r, panelError("请选择文件")
	}
	if !p.All && len(targetPaths) == 0 && (p.Action == "stage" || p.Action == "unstage" || p.Action == "discard") {
		return r, panelError("请选择文件")
	}

	switch p.Action {
	case "stage":
		if p.All {
			_, err = git("add", "-A")
		} else {
			_, err = git(append([]string{"add", "--"}, targetPaths...)...)
		}
	case "unstage":
		if p.All {
			if hasHead() {
				_, err = git("reset", "-q", "HEAD")
			} else {
				_, err = git("rm", "--cached", "-r", "-q", "--", ".")
			}
		} else if hasHead() {
			_, err = git(append([]string{"reset", "-q", "HEAD", "--"}, targetPaths...)...)
		} else {
			_, err = git(append([]string{"rm", "--cached", "-q", "--"}, targetPaths...)...)
		}
	case "discard":
		// Restrict restore to exact changed files, never a directory or a pathspec expansion.
		out, err := git("status", "--porcelain=v1", "--no-renames", "-z", "-uall")
		if err != nil {
			return r, err
		}
		wanted := make(map[string]bool)
		for _, rel := range targetPaths {
			if err := ensureNoParentSymlink(root, rel); err != nil && !os.IsNotExist(err) {
				return r, err
			}
			wanted[rel] = true
		}
		var restore, added, untracked []string
		for _, line := range strings.Split(out, "\x00") {
			if len(line) < 4 {
				continue
			}
			rel := line[3:]
			// Nested untracked git repositories are reported with a trailing slash; skip cleanly
			// so they do not fail discarding unrelated files.
			if strings.HasSuffix(rel, "/") {
				continue
			}
			if !p.All && !wanted[rel] {
				continue
			}
			if err := validateRepoRelPath(rel); err != nil {
				return r, err
			}
			if err := ensureNoParentSymlink(root, rel); err != nil && !os.IsNotExist(err) {
				return r, err
			}
			if strings.Contains(line[:2], "U") || line[:2] == "AA" || line[:2] == "DD" {
				continue
			}
			switch line[0] {
			case '?':
				untracked = append(untracked, rel)
			case 'A':
				added = append(added, rel)
			default:
				restore = append(restore, rel)
			}
		}
		if len(restore) > 0 {
			if _, err = git(append([]string{"restore", "--source=HEAD", "--staged", "--worktree", "--"}, restore...)...); err != nil {
				return r, err
			}
		}
		if len(added) > 0 {
			if _, err = git(append([]string{"rm", "-f", "-q", "--"}, added...)...); err != nil {
				return r, err
			}
		}
		if len(untracked) > 0 {
			if _, err = git(append([]string{"clean", "-f", "-q", "--"}, untracked...)...); err != nil {
				return r, err
			}
		}
	case "commit":
		if strings.TrimSpace(p.Message) == "" || len(p.Message) > 8192 {
			return r, panelError("请输入有效提交信息")
		}
		if p.All {
			if _, err = git("add", "-A"); err != nil {
				return r, err
			}
		}
		args := []string{"commit"}
		if p.Amend {
			args = append(args, "--amend")
		}
		args = append(args, "-m", p.Message)
		_, err = git(args...)
	case "fetch":
		_, err = git("fetch", "--prune")
	case "pull":
		_, err = git("pull", "--ff-only", "--no-rebase")
	case "push":
		if _, upErr := git("rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}"); upErr != nil {
			branch, bErr := git("symbolic-ref", "--short", "HEAD")
			if bErr == nil && strings.TrimSpace(branch) != "" {
				if remotes, rErr := git("remote"); rErr == nil {
					remList := strings.Fields(remotes)
					if len(remList) > 0 {
						remote := remList[0]
						for _, cand := range remList {
							if cand == "origin" {
								remote = cand
								break
							}
						}
						_, err = git("-c", "push.default=simple", "push", "--no-force", "-u", "--", remote, strings.TrimSpace(branch))
						break
					}
				}
			}
		}
		_, err = git("-c", "push.default=simple", "push", "--no-force")
	case "branches":
		branch, e := git("rev-parse", "--abbrev-ref", "HEAD")
		if e != nil {
			branch, _ = git("symbolic-ref", "--short", "HEAD")
		}
		r.Branch = strings.TrimSpace(branch)
		if r.Branch == "HEAD" {
			r.Detached = true
		}
		out, e := git("for-each-ref", "--sort=-committerdate", "--format=%(refname:strip=2)%09%(upstream:track,nobracket)", "refs/heads")
		if e != nil {
			return r, e
		}
		for _, line := range strings.Split(out, "\n") {
			if name, tracking, _ := strings.Cut(line, "\t"); name != "" {
				if tracking != "" {
					var tag string
					for _, part := range strings.Split(tracking, ", ") {
						dir, n, _ := strings.Cut(part, " ")
						if dir == "ahead" {
							tag = "↑" + n
						}
						if dir == "behind" {
							tag = strings.TrimSpace(tag + " ↓" + n)
						}
					}
					if tag != "" {
						if r.BranchTags == nil {
							r.BranchTags = map[string]string{}
						}
						r.BranchTags[name] = tag
					}
				}
				r.Branches = append(r.Branches, name)
			}
		}
		remotes, e := git("for-each-ref", "--sort=-committerdate", "--format=%(refname:strip=2)", "refs/remotes")
		if e != nil {
			return r, e
		}
		for _, name := range strings.Fields(remotes) {
			if !strings.HasSuffix(name, "/HEAD") {
				r.RemoteBranches = append(r.RemoteBranches, name)
			}
		}
	case "switch":
		name := strings.TrimSpace(p.Branch)
		if name == "" || strings.HasPrefix(name, "-") || name == "@" || name == "HEAD" {
			return r, panelError("无效分支名")
		}
		if _, e := git("check-ref-format", "refs/heads/"+name); e != nil {
			return r, panelError("无效分支名")
		}
		if p.TrackRef != "" {
			if !strings.HasPrefix(p.TrackRef, "refs/remotes/") {
				return r, panelError("无效远程分支")
			}
			if _, e := git("show-ref", "--verify", "--quiet", p.TrackRef); e != nil {
				return r, panelError("远程分支不存在")
			}
			_, err = git("switch", "--no-overwrite-ignore", "--no-recurse-submodules", "--track", "-c", name, p.TrackRef)
		} else if p.CreateBranch {
			_, err = git("switch", "--no-guess", "--no-overwrite-ignore", "--no-recurse-submodules", "-c", name)
		} else {
			_, err = git("switch", "--no-guess", "--no-overwrite-ignore", "--no-recurse-submodules", "--", name)
		}
	case "history":
		if p.Scope == "github" && len(p.Paths) > 0 {
			if remote, e := git("remote", "get-url", "origin"); e == nil {
				r.GitHubOrigin = githubOrigin(remote)
			}
			if p.GitHubURL == "" || p.GitHubURL != r.GitHubOrigin {
				return protocol.RepositoryResult{}, panelError("GitHub 仓库已更改，请刷新历史")
			}
			seen := make(map[string]struct{}, min(len(p.Paths), 50))
			for _, id := range p.Paths {
				id = strings.TrimSpace(id)
				if !objectID.MatchString(id) {
					continue
				}
				if _, dup := seen[id]; dup {
					continue
				}
				seen[id] = struct{}{}
				r.History = append(r.History, protocol.Revision{ID: id})
				if len(r.History) >= 50 {
					break
				}
			}
			if len(r.History) == 0 {
				return r, nil
			}
			if err = e.githubCache.enrich(ctx, &r, p.RefreshGitHub); err != nil {
				return protocol.RepositoryResult{}, err
			}
			return r, nil
		}
		if !hasHead() {
			return r, nil
		}
		var out string
		ref := "HEAD"
		if p.Branch != "" {
			if strings.HasPrefix(p.Branch, "refs/remotes/") {
				ref = p.Branch
				r.Branch = strings.TrimPrefix(p.Branch, "refs/remotes/")
			} else {
				ref = "refs/heads/" + p.Branch
				r.Branch = p.Branch
			}
			if _, err = git("check-ref-format", ref); err != nil {
				return r, panelError("无效分支")
			}
			if _, err = git("rev-parse", "--verify", "--quiet", ref); err != nil {
				return r, panelError("分支不存在")
			}
		} else if name, e := git("symbolic-ref", "--short", "HEAD"); e == nil {
			r.Branch = strings.TrimSpace(name)
		} else {
			r.Branch = "HEAD"
		}
		if remote, e := git("remote", "get-url", "origin"); e == nil {
			r.GitHubOrigin = githubOrigin(remote)
		}
		out, err = git("for-each-ref", "--sort=-committerdate", "--format=%(refname:strip=2)", "refs/heads")
		if err != nil {
			return r, err
		}
		r.Branches = strings.Fields(out)

		baseCandidates := []string{}
		if sym, e := git("symbolic-ref", "--short", "refs/remotes/origin/HEAD"); e == nil {
			if trimmed := strings.TrimSpace(sym); trimmed != "" {
				baseCandidates = append(baseCandidates, trimmed)
			}
		}
		baseCandidates = append(baseCandidates, "origin/main", "origin/master", "main", "master")
		for _, cand := range baseCandidates {
			if _, e := git("rev-parse", "--verify", "--quiet", cand); e == nil {
				r.BaseBranch = cand
				if e := tracking(ref, cand); e != nil {
					return r, e
				}
				break
			}
		}

		logArgs := []string{
			"log", "--topo-order", "-n", "200", "-z",
			"--format=%H%x00%s%x00%b%x00%an%x00%as%x00%at%x00%P%x00%D",
			"--decorate-refs=refs/heads", "--decorate-refs=refs/remotes", "--decorate-refs=refs/tags", "--decorate-refs=HEAD",
		}
		if p.All {
			logArgs = append(logArgs, "--branches", "--remotes", "--tags", "HEAD", "--")
		} else {
			logArgs = append(logArgs, ref, "--")
		}
		out, err = git(logArgs...)
		if err != nil {
			return r, err
		}
		fields := strings.Split(out, "\x00")
		for len(fields) >= 8 {
			ts, _ := strconv.ParseInt(strings.TrimSpace(fields[5]), 10, 64)
			var parents []string
			if ps := strings.Fields(fields[6]); len(ps) > 0 {
				parents = ps
			}
			r.History = append(r.History, protocol.Revision{
				ID:        strings.TrimSpace(fields[0]),
				Title:     fields[1],
				Body:      strings.TrimSpace(fields[2]),
				Author:    fields[3],
				Date:      fields[4],
				Timestamp: ts,
				Parents:   parents,
				Refs:      parseRefs(fields[7]),
			})
			fields = fields[8:]
		}
		if p.Scope == "github" {
			if p.GitHubURL == "" || p.GitHubURL != r.GitHubOrigin {
				return protocol.RepositoryResult{}, panelError("GitHub 仓库已更改，请刷新历史")
			}
			if err = e.githubCache.enrich(ctx, &r, p.RefreshGitHub); err != nil {
				return protocol.RepositoryResult{}, err
			}
		} else {
			e.githubCache.hydrate(&r)
		}
	case "status", "revision":
		if p.Action == "status" {
			branch, branchErr := git("rev-parse", "--abbrev-ref", "HEAD")
			if branchErr != nil {
				branch, branchErr = git("symbolic-ref", "--short", "HEAD")
				if branchErr != nil {
					return r, branchErr
				}
			}
			r.Branch = strings.TrimSpace(branch)
			if r.Branch == "HEAD" {
				r.Detached = true
				if sha, se := git("rev-parse", "--short", "HEAD"); se == nil {
					r.Branch = strings.TrimSpace(sha)
				}
			}
			if author, ae := git("config", "user.name"); ae == nil {
				r.Author = strings.TrimSpace(author)
			}
			if up, ue := git("rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}"); ue == nil {
				r.Upstream = strings.TrimSpace(up)
				if hasHead() {
					if e := tracking("HEAD", "@{u}"); e != nil {
						return r, e
					}
				}
			}
			if r.Upstream == "" && !r.Detached && hasHead() {
				remotes, e := git("remote")
				if e != nil {
					return r, e
				}
				r.CanPublish = strings.TrimSpace(remotes) != ""
			}
			baseName, mergeBase := resolveBaseBranch(r.Branch)
			if p.Scope == "branch" && p.Branch != "" && mergeBase == "" {
				return r, panelError("无法解析比较分支或共同祖先")
			}
			r.BaseBranch = baseName

			scope := p.Scope
			if scope == "" {
				scope = "working"
			}
			if scope == "branch" || scope == "turn" {
				if scope == "turn" {
					mergeBase = turnTree
				}
				if mergeBase == "" {
					return r, nil
				}
				if e := e.withEphemeralWorktreeTree(ctx, dir, hooks, func(tree string, runGit func(args ...string) (string, error)) error {
					r.Tree = tree
					nsOut, e := runGit("diff", mergeBase, tree, "--no-renames", "--name-status", "-z")
					if e != nil {
						return e
					}
					numOut, e := runGit("diff", mergeBase, tree, "--no-renames", "--numstat", "-z")
					if e != nil {
						return e
					}
					stats := map[string][2]int{}
					for _, line := range strings.Split(numOut, "\x00") {
						f := strings.SplitN(line, "\t", 3)
						if len(f) != 3 {
							continue
						}
						a, _ := strconv.Atoi(f[0])
						d, _ := strconv.Atoi(f[1])
						stats[f[2]] = [2]int{a, d}
					}
					parts := strings.Split(nsOut, "\x00")
					for i := 0; i+1 < len(parts); i += 2 {
						st := strings.TrimSpace(parts[i])
						rel := parts[i+1]
						if st == "" || rel == "" {
							continue
						}
						v := stats[rel]
						r.Changes = append(r.Changes, protocol.Change{Path: rel, Status: st[:1], Added: v[0], Deleted: v[1]})
					}
					return nil
				}); e != nil {
					return r, e
				}
				return r, nil
			}

			out, e := git("status", "--porcelain=v1", "--no-renames", "-z", "-uall")
			if e != nil {
				return r, e
			}
			byPath := map[string]int{}
			for _, line := range strings.Split(out, "\x00") {
				if len(line) < 4 {
					continue
				}
				rel := line[3:]
				if strings.HasSuffix(rel, "/") {
					continue
				}
				switch line[:2] {
				case "DD", "AU", "UD", "UA", "DU", "AA", "UU":
					r.Conflicts++
					if idx, exists := byPath[rel]; exists {
						r.Changes[idx] = protocol.Change{Path: rel, Status: "U"}
					} else {
						byPath[rel] = len(r.Changes)
						r.Changes = append(r.Changes, protocol.Change{Path: rel, Status: "U"})
					}
					continue
				}
				ch := protocol.Change{Path: rel, Status: line[:1], Staged: line[0] != ' ' && line[0] != '?'}
				if !ch.Staged {
					ch.Status = line[1:2]
				} else if line[1] != ' ' {
					ch.Partial = true
				}
				if ch.Status == "?" {
					ch.Added = countLines(ch.Path)
				}
				// Merge duplicate paths (e.g. `git rm --cached` yields both `D  f` and `?? f`).
				if idx, exists := byPath[rel]; exists {
					prev := r.Changes[idx]
					if prev.Status != "U" {
						prev.Partial = true
						prev.Staged = prev.Staged || ch.Staged
						if ch.Added > prev.Added {
							prev.Added = ch.Added
						}
						r.Changes[idx] = prev
					}
					continue
				}
				byPath[rel] = len(r.Changes)
				r.Changes = append(r.Changes, ch)
			}
		} else {
			if p.Revision == "" {
				return r, panelError("请选择提交")
			}
			if meta, me := git("log", "-1", "-z", "--format=%H%x00%s%x00%b%x00%an%x00%as%x00%at%x00%P%x00%D", p.Revision); me == nil {
				fields := strings.Split(meta, "\x00")
				if len(fields) >= 8 {
					ts, _ := strconv.ParseInt(strings.TrimSpace(fields[5]), 10, 64)
					r.Revision = &protocol.Revision{
						ID:        strings.TrimSpace(fields[0]),
						Title:     fields[1],
						Body:      strings.TrimSpace(fields[2]),
						Author:    fields[3],
						Date:      fields[4],
						Timestamp: ts,
						Parents:   strings.Fields(fields[6]),
						Refs:      parseRefs(fields[7]),
					}
				}
			}
		}

		stats := map[string][2]int{}
		statuses := map[string]string{}
		headExists := hasHead()
		if p.Action == "revision" {
			args := []string{"diff"}
			parents, e := git("rev-list", "--parents", "-1", p.Revision)
			if e != nil {
				return r, e
			}
			if ids := strings.Fields(parents); len(ids) > 1 {
				args = []string{"diff", ids[1], p.Revision}
			} else {
				args = []string{"diff-tree", "-r", "--root", "--no-commit-id", p.Revision}
			}
			if nsOut, ne := git(append(append([]string{}, args...), "--no-renames", "--name-status", "-z")...); ne == nil {
				parts := strings.Split(nsOut, "\x00")
				for i := 0; i+1 < len(parts); i += 2 {
					st := strings.TrimSpace(parts[i])
					if st != "" && parts[i+1] != "" {
						statuses[parts[i+1]] = st[:1]
					}
				}
			}
			out, e := git(append(args, "--no-renames", "--numstat", "-z")...)
			if e != nil {
				return r, e
			}
			for _, line := range strings.Split(out, "\x00") {
				f := strings.SplitN(line, "\t", 3)
				if len(f) != 3 {
					continue
				}
				a, _ := strconv.Atoi(f[0])
				d, _ := strconv.Atoi(f[1])
				st := statuses[f[2]]
				if st == "" {
					st = "M"
				}
				r.Changes = append(r.Changes, protocol.Change{Path: f[2], Status: st, Added: a, Deleted: d})
			}
		} else {
			if headExists {
				out, e := git("diff", "HEAD", "--no-renames", "--numstat", "-z")
				if e != nil {
					return r, e
				}
				for _, line := range strings.Split(out, "\x00") {
					f := strings.SplitN(line, "\t", 3)
					if len(f) != 3 {
						continue
					}
					a, _ := strconv.Atoi(f[0])
					d, _ := strconv.Atoi(f[1])
					stats[f[2]] = [2]int{a, d}
				}
				for i, c := range r.Changes {
					if c.Status != "?" {
						v := stats[c.Path]
						r.Changes[i].Added = v[0]
						r.Changes[i].Deleted = v[1]
					}
				}
			} else {
				// Unborn HEAD: compute line counts directly from working tree files so status
				// matches diff even for AM/AD partially staged files.
				for i, c := range r.Changes {
					if c.Status != "?" {
						r.Changes[i].Added = countLines(c.Path)
						r.Changes[i].Deleted = 0
					}
				}
			}
			// Lightweight read-only fingerprint of dirty files (avoids full-repo re-hashing
			// and never writes dangling objects into .git/objects).
			if len(r.Changes) > 0 {
				h := sha256.New()
				if headSHA, he := git("rev-parse", "--verify", "--quiet", "HEAD"); he == nil {
					h.Write([]byte(strings.TrimSpace(headSHA)))
				}
				for _, c := range r.Changes {
					fmt.Fprintf(h, "\x00%s|%s|%t|%t|%d|%d", c.Path, c.Status, c.Staged, c.Partial, c.Added, c.Deleted)
					if err := ensureNoParentSymlink(root, c.Path); err == nil {
						if info, se := root.Lstat(c.Path); se == nil {
							fmt.Fprintf(h, "|%d|%d|%d", info.Mode(), info.Size(), info.ModTime().UnixNano())
						}
					}
				}
				r.Tree = hex.EncodeToString(h.Sum(nil))
			}
		}
	case "diff":
		blob := func(ref string) (string, error) {
			found, e := git("ls-tree", "-z", ref, "--", p.Path)
			if e != nil || found == "" {
				return "", e
			}
			// Skip non-blob entries such as gitlinks/submodules (mode 160000 commit).
			header, _, _ := strings.Cut(found, "\t")
			fields := strings.Fields(header)
			if len(fields) < 2 || fields[1] != "blob" {
				return "", nil
			}
			return git("cat-file", "blob", ref+":"+p.Path)
		}
		if p.Revision != "" {
			parents, e := git("rev-list", "--parents", "-1", p.Revision)
			if e != nil {
				return r, e
			}
			if ids := strings.Fields(parents); len(ids) > 1 {
				r.Before, err = blob(ids[1])
			}
			if err == nil {
				r.After, err = blob(p.Revision)
			}
		} else {
			switch p.Scope {
			case "turn":
				r.Before, err = blob(turnTree)
			case "branch":
				branch, e := git("rev-parse", "--abbrev-ref", "HEAD")
				if e != nil {
					return r, e
				}
				_, mergeBase := resolveBaseBranch(strings.TrimSpace(branch))
				if mergeBase == "" {
					return r, panelError("无法解析比较分支或共同祖先")
				}
				r.Before, err = blob(mergeBase)
			default:
				if hasHead() {
					r.Before, err = blob("HEAD")
				}
			}
			if err != nil {
				return r, err
			}
			r.After, err = readFile(p.Path)
			if os.IsNotExist(err) {
				err = nil
			}
		}
	default:
		err = panelError("未知操作")
	}
	return
}

func panelGit(ctx context.Context, dir, hooks, index string, args ...string) (string, error) {
	return panelGitEnv(ctx, dir, hooks, index, nil, args...)
}

func panelGitEnv(ctx context.Context, dir, hooks, index string, extraEnv []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-pager", "--literal-pathspecs", "-C", dir, "-c", "core.hooksPath=" + hooks, "-c", "core.fsmonitor=false"}, args...)...)
	// Resolve the checkout from -C, independent of the Git process that
	// launched the Engine. Apply our own index and object paths below.
	env := slices.DeleteFunc(os.Environ(), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(key) {
		case "GIT_CEILING_DIRECTORIES", "GIT_DISCOVERY_ACROSS_FILESYSTEM",
			"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE",
			"GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE":
			return true
		}
		return false
	})
	cmd.Env = append(env, "LC_ALL=C", "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	if index != "" {
		cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+index)
	}
	if len(extraEnv) > 0 {
		cmd.Env = append(cmd.Env, extraEnv...)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err = cmd.Start(); err != nil {
		return "", err
	}
	b, err := io.ReadAll(io.LimitReader(pipe, panelLimit+1))
	pipe.Close()
	wait := cmd.Wait()
	if err != nil {
		return "", err
	}
	if len(b) > panelLimit {
		return "", panelError("结果超过 1 MB")
	}
	if wait != nil {
		if msg := firstLine(stderr.String()); msg != "" {
			return "", panelError(msg)
		}
		return "", panelError("git " + args[0] + " 执行失败")
	}
	return string(b), nil
}
