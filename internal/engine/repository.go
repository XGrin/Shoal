package engine

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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
	case "stage", "unstage", "discard", "pull", "commit", "push", "fetch", "switch":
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
	git := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", append([]string{"--no-pager", "--literal-pathspecs", "-C", dir, "-c", "core.hooksPath=" + hooks, "-c", "core.fsmonitor=false"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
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

	if prefix, err := git("rev-parse", "--show-prefix"); err != nil || strings.TrimRight(prefix, "\r\n") != "" {
		return r, panelError("请选择 Git 仓库根目录")
	}

	hasHead := func() bool {
		_, e := git("rev-parse", "--verify", "HEAD")
		return e == nil
	}

	resolveBaseBranch := func(curBranch string) (name, mergeBase string) {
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
		if p.All {
			if hasHead() {
				if _, e := git("checkout", "--", "."); e != nil {
					return r, e
				}
			}
			out, e := git("status", "--porcelain=v1", "--no-renames", "-z", "-uall")
			if e != nil {
				return r, e
			}
			for _, line := range strings.Split(out, "\x00") {
				if len(line) < 4 || line[:2] != "??" {
					continue
				}
				rel := line[3:]
				if validateRepoRelPath(rel) == nil && ensureNoSymlink(root, rel) == nil {
					_ = root.Remove(rel)
				}
			}
		} else {
			var tracked []string
			for _, rel := range targetPaths {
				found, e := git("ls-files", "-z", "--", rel)
				if e != nil {
					return r, e
				}
				if found != "" {
					tracked = append(tracked, rel)
				} else {
					if symErr := ensureNoSymlink(root, rel); symErr != nil {
						if os.IsNotExist(symErr) {
							continue
						}
						return r, symErr
					}
					if remErr := root.Remove(rel); remErr != nil && !os.IsNotExist(remErr) {
						return r, remErr
					}
				}
			}
			if len(tracked) > 0 {
				_, err = git(append([]string{"checkout", "--"}, tracked...)...)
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
		out, e := git("for-each-ref", "--sort=-committerdate", "--format=%(refname:short)", "refs/heads")
		if e != nil {
			return r, e
		}
		for _, line := range strings.Split(out, "\n") {
			if name := strings.TrimSpace(line); name != "" {
				r.Branches = append(r.Branches, name)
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
		if p.CreateBranch {
			_, err = git("switch", "--no-guess", "--no-overwrite-ignore", "--no-recurse-submodules", "-c", name)
		} else {
			_, err = git("switch", "--no-guess", "--no-overwrite-ignore", "--no-recurse-submodules", "--", name)
		}
	case "history":
		if !hasHead() {
			return r, nil
		}
		var out string
		out, err = git("log", "-n", "100", "-z", "--format=%H%x00%s%x00%b%x00%an%x00%as%x00%at%x00%P%x00%D")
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
	case "status", "revision":
		if p.Action == "status" {
			branch, e := git("rev-parse", "--abbrev-ref", "HEAD")
			if e != nil {
				branch, e = git("symbolic-ref", "--short", "HEAD")
				if e != nil {
					return r, e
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
				if counts, ce := git("rev-list", "--left-right", "--count", "HEAD...@{u}"); ce == nil {
					if parts := strings.Fields(counts); len(parts) == 2 {
						r.Ahead, _ = strconv.Atoi(parts[0])
						r.Behind, _ = strconv.Atoi(parts[1])
					}
				}
			}
			baseName, mergeBase := resolveBaseBranch(r.Branch)
			r.BaseBranch = baseName

			if p.Scope == "branch" {
				if mergeBase == "" {
					return r, nil
				}
				nsOut, e := git("diff", mergeBase, "--no-renames", "--name-status", "-z")
				if e != nil {
					return r, e
				}
				numOut, e := git("diff", mergeBase, "--no-renames", "--numstat", "-z")
				if e != nil {
					return r, e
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
				return r, nil
			}

			out, e := git("status", "--porcelain=v1", "--no-renames", "-z", "-uall")
			if e != nil {
				return r, e
			}
			for _, line := range strings.Split(out, "\x00") {
				if len(line) < 4 {
					continue
				}
				for i := 0; i < 2; i++ {
					if line[i] == ' ' || (i == 0 && line[i] == '?') {
						continue
					}
					rel := line[3:]
					ch := protocol.Change{Path: rel, Status: line[i : i+1], Staged: i == 0}
					if ch.Status == "?" {
						ch.Added = countLines(rel)
					}
					r.Changes = append(r.Changes, ch)
				}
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
		for _, staged := range []bool{true, false} {
			args := []string{"diff"}
			if staged {
				args = append(args, "--cached")
			}
			if p.Action == "revision" {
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
				stats[f[2]] = [2]int{a, d}
				if p.Action == "revision" {
					st := statuses[f[2]]
					if st == "" {
						st = "M"
					}
					r.Changes = append(r.Changes, protocol.Change{Path: f[2], Status: st, Added: a, Deleted: d})
				}
			}
			if p.Action == "revision" {
				break
			}
			for i, c := range r.Changes {
				if c.Staged == staged && c.Status != "?" {
					v := stats[c.Path]
					r.Changes[i].Added = v[0]
					r.Changes[i].Deleted = v[1]
				}
			}
			clear(stats)
		}
	case "diff":
		blob := func(ref string) (string, error) {
			var found string
			var e error
			if ref == "" {
				found, e = git("ls-files", "-z", "--", p.Path)
			} else {
				found, e = git("ls-tree", "-z", ref, "--", p.Path)
			}
			if e != nil || found == "" {
				return "", e
			}
			spec := ref + ":" + p.Path
			if ref == "" {
				spec = ":0:" + p.Path
			}
			return git("cat-file", "blob", spec)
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
		} else if p.Scope == "branch" {
			branch, _ := git("rev-parse", "--abbrev-ref", "HEAD")
			_, mergeBase := resolveBaseBranch(strings.TrimSpace(branch))
			if mergeBase != "" {
				r.Before, err = blob(mergeBase)
			}
			if err == nil {
				r.After, err = readFile(p.Path)
				if os.IsNotExist(err) {
					err = nil
				}
			}
		} else if p.Staged {
			if hasHead() {
				r.Before, err = blob("HEAD")
			}
			if err == nil {
				r.After, err = blob("")
			}
		} else {
			r.Before, err = blob("")
			if err == nil {
				r.After, err = readFile(p.Path)
				if os.IsNotExist(err) {
					err = nil
				}
			}
		}
	default:
		err = panelError("未知操作")
	}
	return
}
