package engine

import (
	"bytes"
	"context"
	"crypto/rand"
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
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/XGrin/Shoal/internal/protocol"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/simplifiedchinese"
	unicodeenc "golang.org/x/text/encoding/unicode"
)

const (
	panelLimit           = 1 << 20
	countLinesChunkSize  = 32 * 1024
	countLinesMaxWorkers = 8
)

// panelGitObserver is an optional test hook called whenever panelGitEnv runs a Git subprocess.
var panelGitObserver atomic.Pointer[func(dir string, args []string)]

var baseBranchRefSpecs = []string{
	"refs/remotes/origin/HEAD",
	"refs/remotes/origin/main",
	"refs/remotes/origin/master",
	"refs/heads/main",
	"refs/heads/master",
}

var statusRefSpecs = []string{
	"refs/remotes",
	"refs/heads/main",
	"refs/heads/master",
}

var objectID = regexp.MustCompile("^[a-f0-9]{40}([a-f0-9]{24})?$")

var ErrFileConflict = errors.New("file changed on disk")

func panelError(s string) error { return fmt.Errorf("%w: %s", ErrSessionLocation, s) }

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func looksLikeBinary(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	sample := b
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	ctrl := 0
	for _, c := range sample {
		if c < 0x20 && c != '\t' && c != '\n' && c != '\r' && c != '\f' && c != '\v' && c != 0x1b {
			ctrl++
		}
	}
	return ctrl*20 > len(sample)
}

func decodeReadFile(b []byte) (text, encoding string, readOnly bool, err error) {
	if len(b) > panelLimit {
		return "", "", false, panelError("仅支持 1 MB 以内的文本文件")
	}
	if len(b) >= 2 && ((b[0] == 0xFF && b[1] == 0xFE) || (b[0] == 0xFE && b[1] == 0xFF)) {
		dec := unicodeenc.UTF16(unicodeenc.LittleEndian, unicodeenc.ExpectBOM).NewDecoder()
		out, derr := dec.Bytes(b)
		if derr == nil && utf8.Valid(out) && bytes.IndexByte(out, 0) < 0 {
			return string(out), "utf-16", true, nil
		}
		return "", "", false, panelError("无法预览二进制或过大的文件")
	}
	if bytes.IndexByte(b, 0) >= 0 {
		return "", "", false, panelError("无法预览二进制或过大的文件")
	}
	if utf8.Valid(b) {
		return string(b), "utf-8", false, nil
	}
	if looksLikeBinary(b) {
		return "", "", false, panelError("无法预览二进制或过大的文件")
	}
	if out, derr := simplifiedchinese.GB18030.NewDecoder().Bytes(b); derr == nil && utf8.Valid(out) && !bytes.Contains(out, []byte("\uFFFD")) {
		return string(out), "gb18030", true, nil
	}
	if out, derr := charmap.Windows1252.NewDecoder().Bytes(b); derr == nil && utf8.Valid(out) {
		return string(out), "non-utf8", true, nil
	}
	return strings.ToValidUTF8(string(b), "\uFFFD"), "non-utf8", true, nil
}

func randomTempSuffix() (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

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
	readRawFile := func(rel string) ([]byte, os.FileInfo, error) {
		if rel == "" {
			return nil, nil, panelError("请选择文件")
		}
		if err := ensureNoSymlink(root, rel); err != nil {
			return nil, nil, err
		}
		info, err := root.Lstat(rel)
		if err != nil {
			return nil, nil, err
		}
		if !info.Mode().IsRegular() || info.Size() > panelLimit {
			return nil, nil, panelError("仅支持 1 MB 以内的文本文件")
		}
		f, err := root.Open(rel)
		if err != nil {
			return nil, nil, err
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, panelLimit+1))
		if err != nil {
			return nil, nil, err
		}
		if len(b) > panelLimit {
			return nil, nil, panelError("仅支持 1 MB 以内的文本文件")
		}
		return b, info, nil
	}
	readFile := func(rel string) (string, error) {
		b, _, err := readRawFile(rel)
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
	defer func() {
		for _, v := range []string{r.Before, r.After} {
			if (p.Action != "read" && len(v) > panelLimit) || !utf8.ValidString(v) || strings.ContainsRune(v, 0) {
				r = protocol.RepositoryResult{}
				err = panelError("无法预览二进制或过大的文件")
			}
		}
	}()

	switch p.Action {
	case "read":
		raw, info, rerr := readRawFile(p.Path)
		if rerr != nil {
			return r, rerr
		}
		text, enc, ro, derr := decodeReadFile(raw)
		if derr != nil {
			return r, derr
		}
		r.After = text
		r.FileHash = sha256Hex(raw)
		r.Encoding = enc
		r.ReadOnly = ro
		r.ModTime = info.ModTime().UnixNano()
		return r, nil
	case "stat":
		r.FileHashes = make(map[string]string, len(targetPaths))
		for _, rel := range targetPaths {
			raw, _, rerr := readRawFile(rel)
			if rerr != nil {
				r.FileHashes[rel] = ""
				continue
			}
			r.FileHashes[rel] = sha256Hex(raw)
		}
		return r, nil
	case "write":
		if p.Path == "" {
			return r, panelError("请选择文件")
		}
		if len(p.Content) > panelLimit {
			return r, panelError("仅支持 1 MB 以内的文本文件")
		}
		if !utf8.ValidString(p.Content) || strings.ContainsRune(p.Content, 0) {
			return r, panelError("仅支持保存 UTF-8 文本文件")
		}
		e.fileWriteMu.Lock()
		defer e.fileWriteMu.Unlock()

		if err := ensureNoParentSymlink(root, p.Path); err != nil {
			return r, err
		}
		var perm os.FileMode = 0o644
		info, statErr := root.Lstat(p.Path)
		switch {
		case statErr == nil:
			if info.Mode()&os.ModeSymlink != 0 {
				return r, panelError("无效路径")
			}
			if !info.Mode().IsRegular() {
				return r, panelError("仅支持保存普通文本文件")
			}
			perm = info.Mode().Perm()
			if perm == 0 {
				perm = 0o644
			}
			curRaw, _, rerr := readRawFile(p.Path)
			if rerr != nil {
				return r, rerr
			}
			curHash := sha256Hex(curRaw)
			if !p.Force {
				if p.ExpectedHash != "" && curHash != p.ExpectedHash {
					return protocol.RepositoryResult{FileHash: curHash}, ErrFileConflict
				}
				if !utf8.Valid(curRaw) || bytes.IndexByte(curRaw, 0) >= 0 {
					return r, panelError("非 UTF-8 文件以只读方式打开，无法保存")
				}
			}
		case os.IsNotExist(statErr):
			if !p.Force {
				if p.ExpectedHash != "" {
					return protocol.RepositoryResult{}, ErrFileConflict
				}
				return r, statErr
			}
		default:
			return r, statErr
		}

		suffix, serr := randomTempSuffix()
		if serr != nil {
			return r, serr
		}
		dirPart := path.Dir(p.Path)
		tmpName := ".shoal-save-" + suffix + ".tmp"
		tmpRel := tmpName
		if dirPart != "." && dirPart != "" {
			tmpRel = dirPart + "/" + tmpName
		}
		tmpFile, oerr := root.OpenFile(tmpRel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
		if oerr != nil {
			return r, oerr
		}
		data := []byte(p.Content)
		_, werr := tmpFile.Write(data)
		if werr == nil {
			werr = tmpFile.Sync()
		}
		cerr := tmpFile.Close()
		if werr != nil || cerr != nil {
			_ = root.Remove(tmpRel)
			if werr != nil {
				return r, werr
			}
			return r, cerr
		}
		if rerr := root.Rename(tmpRel, p.Path); rerr != nil {
			_ = root.Remove(tmpRel)
			return r, rerr
		}
		if afterInfo, aerr := root.Lstat(p.Path); aerr == nil {
			r.ModTime = afterInfo.ModTime().UnixNano()
		}
		r.FileHash = sha256Hex(data)
		r.Encoding = "utf-8"
		return r, nil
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
	case "turn.undo_apply", "init", "stage", "unstage", "discard", "pull", "commit", "push", "fetch", "switch", "pr.create", "stash.push", "stash.apply", "stash.pop", "stash.drop":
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

	if p.Action == "turn.undo_preview" || p.Action == "turn.undo_apply" {
		return e.undoTurn(ctx, p, dir, hooks, root)
	}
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

	if p.Action == "status" {
		likelyRoot, missingGit := isLikelyGitRoot(root)
		if missingGit {
			return r, panelError("请选择 Git 仓库根目录")
		}
		if !likelyRoot {
			if prefix, err := git("rev-parse", "--show-prefix"); err != nil || strings.TrimRight(prefix, "\r\n") != "" {
				return r, panelError("请选择 Git 仓库根目录")
			}
		}
	} else if prefix, err := git("rev-parse", "--show-prefix"); err != nil || strings.TrimRight(prefix, "\r\n") != "" {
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
					e.pruneTurnTrees([]string{p.SessionID}, false)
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

	resolveBaseBranch := func(curBranch string, headExists, needMergeBase bool, preloadedRefs string, hasPreloadedRefs bool) (name, mergeBase string) {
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
		if !headExists {
			return "", ""
		}
		refsOut := preloadedRefs
		if !hasPreloadedRefs {
			var e error
			refsOut, e = git(append([]string{"for-each-ref", "--format=%(refname)%09%(symref:short)"}, baseBranchRefSpecs...)...)
			if e != nil {
				return "", ""
			}
		}
		for _, cand := range parseBaseBranchCandidates(refsOut, curBranch) {
			if !needMergeBase {
				return cand, ""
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
		remotes, rErr := git("remote")
		if rErr != nil {
			err = rErr
			break
		}
		if len(strings.Fields(remotes)) == 0 {
			_, err = git("fetch", "--prune")
		} else {
			_, err = git("fetch", "--all", "--prune")
		}
		if err == nil {
			r.LastFetchedAt = readLastFetchedAt(dir)
			if r.LastFetchedAt == 0 {
				r.LastFetchedAt = time.Now().Unix()
			}
		}
	case "pull":
		if _, upErr := git("rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}"); upErr != nil {
			branch, bErr := git("symbolic-ref", "--short", "HEAD")
			if bErr == nil && strings.TrimSpace(branch) != "" {
				branch = strings.TrimSpace(branch)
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
						if _, refErr := git("show-ref", "--verify", "--quiet", "refs/remotes/"+remote+"/"+branch); refErr == nil {
							_, err = git("pull", "--ff-only", "--no-rebase", "--", remote, branch)
							break
						}
					}
				}
			}
		}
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
		remotes, e := git("for-each-ref", "--sort=-committerdate", "--format=%(refname:strip=2)%09%(symref)", "refs/remotes")
		if e != nil {
			return r, e
		}
		r.RemoteBranches = parseRemoteBranches(remotes, configuredGitRemotes(git))
	case "switch":
		name := strings.TrimSpace(p.Branch)
		if p.TrackRef != "" {
			if derived, dErr := localBranchForRemoteRef(git, p.TrackRef); dErr == nil {
				_, naiveBranch, _ := strings.Cut(strings.TrimPrefix(p.TrackRef, "refs/remotes/"), "/")
				if name == "" || (name == naiveBranch && derived != naiveBranch) {
					name = derived
				}
			}
			if err = switchToTrackingBranch(git, name, p.TrackRef); err == nil {
				r.Branch = name
			}
			break
		}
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
		if err == nil {
			r.Branch = name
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
	case "status":
		scope := p.Scope
		if scope == "" {
			scope = "working"
		}
		isWorking := scope == "working"
		needBaseRefs := !(scope == "branch" && p.Branch != "")

		// Phase 1: run independent read-only Git queries concurrently.
		groupCtx, groupCancel := context.WithCancel(ctx)
		defer groupCancel()
		groupGit := func(args ...string) (string, error) { return panelGit(groupCtx, dir, hooks, "", args...) }

		var (
			statusOut string
			statusErr error
			cfgOut    string
			refsOut   string
			refsErr   error
			wg        sync.WaitGroup
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			args := []string{"status", "--porcelain=v2", "--branch", "--show-stash", "--no-renames", "-z"}
			if isWorking {
				args = append(args, "-uall")
			} else {
				args = append(args, "--untracked-files=no")
			}
			statusOut, statusErr = groupGit(args...)
			if statusErr != nil {
				groupCancel()
			}
		}()
		go func() {
			defer wg.Done()
			cfgOut, _ = groupGit("config", "--null", "--get-regexp", `^(user\.name|remote\..+\.(url|vcs))$`)
		}()
		if needBaseRefs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				refsOut, refsErr = groupGit(append([]string{"for-each-ref", "--format=%(refname)%09%(symref:short)%09%(objectname)"}, statusRefSpecs...)...)
			}()
		}
		wg.Wait()
		if statusErr != nil {
			return r, statusErr
		}

		parsed := parsePorcelainV2Status(statusOut, isWorking)
		r.Branch = parsed.branch
		r.Detached = parsed.detached
		r.Upstream = parsed.upstream
		r.Ahead = parsed.ahead
		r.Behind = parsed.behind
		r.Conflicts = parsed.conflicts
		r.Changes = parsed.changes
		r.StashCount = parsed.stashCount

		author, defaultRemote, remoteURL := parseStatusConfigWithURL(cfgOut)
		r.Author = author
		if r.Upstream != "" {
			if rem, _, ok := strings.Cut(r.Upstream, "/"); ok && rem != "" {
				r.Remote = rem
			}
		}
		if r.Remote == "" {
			r.Remote = defaultRemote
		}
		if r.Remote != "" && r.Remote != defaultRemote {
			remoteURL = remoteURLFromConfig(cfgOut, r.Remote)
		}
		r.GitHubOrigin = githubOrigin(remoteURL)
		r.LastFetchedAt = readLastFetchedAt(dir)
		if r.Upstream == "" && !r.Detached && parsed.headExists && r.Branch != "" && r.Remote != "" {
			wantRef := "refs/remotes/" + r.Remote + "/" + r.Branch
			var (
				remoteOID    string
				remoteExists bool
			)
			if needBaseRefs && refsErr == nil {
				remoteOID, remoteExists = findRemoteRefOID(refsOut, wantRef)
			} else if out, e := git("rev-parse", "--verify", "--quiet", wantRef); e == nil {
				remoteOID = strings.TrimSpace(out)
				remoteExists = true
			}
			if remoteExists {
				r.CanPublish = false
				if remoteOID == "" || remoteOID != parsed.headSHA {
					if e := tracking("HEAD", wantRef); e != nil {
						return r, e
					}
				}
			} else {
				r.CanPublish = true
			}
		}

		if needBaseRefs && refsErr == nil {
			r.DefaultBranch = parseDefaultBranch(refsOut)
		}
		baseName, mergeBase := resolveBaseBranch(r.Branch, parsed.headExists, scope == "branch", refsOut, needBaseRefs && refsErr == nil)
		if scope == "branch" && p.Branch != "" && mergeBase == "" {
			return r, panelError("无法解析比较分支或共同祖先")
		}
		r.BaseBranch = baseName
		if r.DefaultBranch == "" && baseName != "" {
			r.DefaultBranch = stripRemotePrefix(baseName, r.Remote)
		}
		if r.GitHubOrigin != "" && !r.Detached && r.Branch != "" && r.Branch != r.DefaultBranch {
			if cached, state, ok := e.prStatusCache.get(r.GitHubOrigin, r.Branch, time.Now()); ok {
				r.BranchPR = cached
				r.PRProbeState = state
			}
		}

		if scope == "branch" || scope == "turn" {
			if scope == "turn" {
				mergeBase = turnTree
			}
			if mergeBase == "" {
				return r, nil
			}
			if e := e.withEphemeralWorktreeTree(ctx, dir, hooks, func(tree string, runGit func(ctx context.Context, args ...string) (string, error)) error {
				r.Tree = tree
				diffCtx, diffCancel := context.WithCancel(ctx)
				defer diffCancel()
				var (
					nsOut, numOut string
					nsErr, numErr error
					diffWG        sync.WaitGroup
				)
				diffWG.Add(2)
				go func() {
					defer diffWG.Done()
					nsOut, nsErr = runGit(diffCtx, "diff", mergeBase, tree, "--no-renames", "--name-status", "-z")
					if nsErr != nil {
						diffCancel()
					}
				}()
				go func() {
					defer diffWG.Done()
					numOut, numErr = runGit(diffCtx, "diff", mergeBase, tree, "--no-renames", "--numstat", "-z")
					if numErr != nil {
						diffCancel()
					}
				}()
				diffWG.Wait()
				if nsErr != nil {
					return nsErr
				}
				if numErr != nil {
					return numErr
				}
				stats := parseNumstat(numOut)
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

		// Working scope Phase 2: compute line stats for tracked and untracked files concurrently.
		var countIndices []int
		if parsed.headExists {
			for i, c := range r.Changes {
				if c.Status == "?" {
					countIndices = append(countIndices, i)
				}
			}
			if parsed.hasTrackedChanges {
				var (
					numOut string
					numErr error
					statWG sync.WaitGroup
				)
				statWG.Add(1)
				go func() {
					defer statWG.Done()
					numOut, numErr = git("diff", "HEAD", "--no-renames", "--numstat", "-z")
				}()
				countLinesParallel(root, r.Changes, countIndices)
				statWG.Wait()
				if numErr != nil {
					return r, numErr
				}
				stats := parseNumstat(numOut)
				for i, c := range r.Changes {
					if c.Status != "?" {
						v := stats[c.Path]
						r.Changes[i].Added = v[0]
						r.Changes[i].Deleted = v[1]
					}
				}
			} else {
				countLinesParallel(root, r.Changes, countIndices)
			}
		} else {
			// Unborn HEAD: compute line counts directly from working tree files so status
			// matches diff even for AM/AD partially staged files.
			countIndices = make([]int, len(r.Changes))
			for i := range r.Changes {
				countIndices[i] = i
				r.Changes[i].Deleted = 0
			}
			countLinesParallel(root, r.Changes, countIndices)
		}

		// Lightweight read-only fingerprint of dirty files (avoids full-repo re-hashing
		// and never writes dangling objects into .git/objects).
		if len(r.Changes) > 0 {
			h := sha256.New()
			if parsed.headExists && parsed.headSHA != "" {
				h.Write([]byte(parsed.headSHA))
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
	case "revision":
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
		statuses := map[string]string{}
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
				_, mergeBase := resolveBaseBranch(strings.TrimSpace(branch), true, true, "", false)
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
	case "stash.list":
		return e.handleStashList(git)
	case "stash.push":
		return e.handleStashPush(p, git, hasHead)
	case "stash.apply":
		return e.handleStashApply(p, git)
	case "stash.pop":
		return e.handleStashPop(p, git)
	case "stash.drop":
		return e.handleStashDrop(p, git)
	case "git.draft_commit":
		return e.handleCommitDraft(ctx, dir, p, git, hasHead)
	case "pr.draft":
		return e.handlePRDraft(ctx, dir, p, git)
	case "pr.create":
		return e.handlePRCreate(ctx, dir, p, git)
	case "pr.status":
		return e.handlePRStatus(ctx, dir, p, git)
	default:
		err = panelError("未知操作")
	}
	return
}

func panelGit(ctx context.Context, dir, hooks, index string, args ...string) (string, error) {
	return panelGitEnv(ctx, dir, hooks, index, nil, args...)
}

func panelGitEnv(ctx context.Context, dir, hooks, index string, extraEnv []string, args ...string) (string, error) {
	if obs := panelGitObserver.Load(); obs != nil {
		(*obs)(dir, args)
	}
	baseArgs := []string{"--no-pager"}
	// --literal-pathspecs breaks `git stash push --include-untracked` because git
	// internally passes magic pathspecs when archiving/cleaning untracked files.
	if len(args) == 0 || args[0] != "stash" {
		baseArgs = append(baseArgs, "--literal-pathspecs")
	}
	baseArgs = append(baseArgs, "-C", dir, "-c", "core.hooksPath="+hooks, "-c", "core.fsmonitor=false")
	cmd := exec.CommandContext(ctx, "git", append(baseArgs, args...)...)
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
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return "", panelError("operation timed out")
			}
			return "", ctx.Err()
		}
		if msg := compactGitDiagnostic(stderr.String()); msg != "" {
			return "", panelError(msg)
		}
		return "", panelError("git " + args[0] + " 执行失败")
	}
	return string(b), nil
}

func isLikelyGitRoot(root *os.Root) (likelyRoot, missing bool) {
	info, err := root.Lstat(".git")
	if err != nil {
		return false, os.IsNotExist(err)
	}
	if info.Mode().IsRegular() {
		return true, false
	}
	if info.IsDir() {
		if _, err := root.Lstat(".git/HEAD"); err == nil {
			return true, false
		}
	}
	return false, false
}

type porcelainV2Status struct {
	branch            string
	detached          bool
	upstream          string
	ahead             int
	behind            int
	stashCount        int
	headExists        bool
	headSHA           string
	conflicts         int
	changes           []protocol.Change
	hasTrackedChanges bool
}

func parsePorcelainV2Status(out string, parseEntries bool) porcelainV2Status {
	var st porcelainV2Status
	byPath := map[string]int{}
	records := strings.Split(out, "\x00")
	for i := 0; i < len(records); i++ {
		rec := records[i]
		if rec == "" {
			continue
		}
		switch {
		case strings.HasPrefix(rec, "# "):
			if oid, ok := strings.CutPrefix(rec, "# branch.oid "); ok {
				oid = strings.TrimSpace(oid)
				if oid != "" && oid != "(initial)" {
					st.headExists = true
					st.headSHA = oid
				}
			} else if head, ok := strings.CutPrefix(rec, "# branch.head "); ok {
				head = strings.TrimSpace(head)
				if head == "(detached)" {
					st.detached = true
				} else {
					st.branch = head
				}
			} else if up, ok := strings.CutPrefix(rec, "# branch.upstream "); ok {
				st.upstream = strings.TrimSpace(up)
			} else if ab, ok := strings.CutPrefix(rec, "# branch.ab "); ok {
				fields := strings.Fields(ab)
				if len(fields) >= 2 {
					if a, err := strconv.Atoi(strings.TrimPrefix(fields[0], "+")); err == nil {
						st.ahead = a
					}
					if b, err := strconv.Atoi(strings.TrimPrefix(fields[1], "-")); err == nil {
						st.behind = b
					}
				}
			} else if nStr, ok := strings.CutPrefix(rec, "# stash "); ok {
				if n, err := strconv.Atoi(strings.TrimSpace(nStr)); err == nil && n >= 0 {
					st.stashCount = n
				}
			}
		case !parseEntries:
			if strings.HasPrefix(rec, "2 ") {
				i++
			}
		case strings.HasPrefix(rec, "1 "):
			parts := strings.SplitN(rec, " ", 9)
			if len(parts) < 9 || len(parts[1]) < 2 {
				continue
			}
			xy, rel := parts[1], parts[8]
			if strings.HasSuffix(rel, "/") {
				continue
			}
			x, y := xy[0], xy[1]
			ch := protocol.Change{Path: rel, Status: string(x), Staged: x != '.'}
			if !ch.Staged {
				ch.Status = string(y)
			} else if y != '.' {
				ch.Partial = true
			}
			st.hasTrackedChanges = true
			mergeStatusChange(&st.changes, byPath, ch)
		case strings.HasPrefix(rec, "2 "):
			// --no-renames is passed, so rename/copy records should not appear;
			// skip the extra NUL-terminated origPath defensively if present.
			i++
		case strings.HasPrefix(rec, "u "):
			parts := strings.SplitN(rec, " ", 11)
			if len(parts) < 11 {
				continue
			}
			rel := parts[10]
			if strings.HasSuffix(rel, "/") {
				continue
			}
			st.conflicts++
			st.hasTrackedChanges = true
			if idx, exists := byPath[rel]; exists {
				st.changes[idx] = protocol.Change{Path: rel, Status: "U"}
			} else {
				byPath[rel] = len(st.changes)
				st.changes = append(st.changes, protocol.Change{Path: rel, Status: "U"})
			}
		case strings.HasPrefix(rec, "? "):
			rel := rec[2:]
			if rel == "" || strings.HasSuffix(rel, "/") {
				continue
			}
			mergeStatusChange(&st.changes, byPath, protocol.Change{Path: rel, Status: "?"})
		}
	}
	if st.detached {
		if len(st.headSHA) >= 7 {
			st.branch = st.headSHA[:7]
		} else if st.headSHA != "" {
			st.branch = st.headSHA
		} else {
			st.branch = "HEAD"
		}
	}
	return st
}

func mergeStatusChange(changes *[]protocol.Change, byPath map[string]int, ch protocol.Change) {
	// Merge duplicate paths (e.g. `git rm --cached` yields both `1 D. ... f` and `? f`).
	if idx, exists := byPath[ch.Path]; exists {
		prev := (*changes)[idx]
		if prev.Status != "U" {
			prev.Partial = true
			prev.Staged = prev.Staged || ch.Staged
			if ch.Added > prev.Added {
				prev.Added = ch.Added
			}
			(*changes)[idx] = prev
		}
		return
	}
	byPath[ch.Path] = len(*changes)
	*changes = append(*changes, ch)
}

func parseStatusConfig(out string) (author string, remote string) {
	author, remote, _ = parseStatusConfigWithURL(out)
	return author, remote
}

func parseStatusConfigWithURL(out string) (author string, remote string, remoteURL string) {
	var remotes []string
	urls := make(map[string]string)
	seen := make(map[string]bool)
	for _, entry := range strings.Split(out, "\x00") {
		if entry == "" {
			continue
		}
		key, val, _ := strings.Cut(entry, "\n")
		val = strings.TrimSpace(val)
		if key == "user.name" {
			author = val
		} else if strings.HasPrefix(key, "remote.") && (strings.HasSuffix(key, ".url") || strings.HasSuffix(key, ".vcs")) {
			if val != "" {
				isURL := strings.HasSuffix(key, ".url")
				name := strings.TrimPrefix(key, "remote.")
				name = strings.TrimSuffix(name, ".url")
				name = strings.TrimSuffix(name, ".vcs")
				if name != "" {
					if isURL {
						urls[name] = val
					}
					if !seen[name] {
						seen[name] = true
						remotes = append(remotes, name)
					}
				}
			}
		}
	}
	sort.Strings(remotes)
	for _, name := range remotes {
		if name == "origin" {
			return author, "origin", urls["origin"]
		}
	}
	if len(remotes) > 0 {
		return author, remotes[0], urls[remotes[0]]
	}
	return author, "", ""
}

func remoteURLFromConfig(out, remote string) string {
	if remote == "" {
		return ""
	}
	wantKey := "remote." + remote + ".url"
	for _, entry := range strings.Split(out, "\x00") {
		if entry == "" {
			continue
		}
		key, val, _ := strings.Cut(entry, "\n")
		if key == wantKey {
			return strings.TrimSpace(val)
		}
	}
	return ""
}

func findRemoteRefOID(out, wantRef string) (string, bool) {
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		ref, rest, ok := strings.Cut(line, "\t")
		if !ok || strings.TrimSpace(ref) != wantRef {
			continue
		}
		_, oid, _ := strings.Cut(rest, "\t")
		return strings.TrimSpace(oid), true
	}
	return "", false
}

func parseDefaultBranch(out string) string {
	var originHead string
	existing := make(map[string]bool, 5)
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		ref, rest, _ := strings.Cut(line, "\t")
		sym, _, _ := strings.Cut(rest, "\t")
		ref = strings.TrimSpace(ref)
		sym = strings.TrimSpace(sym)
		switch ref {
		case "refs/remotes/origin/HEAD":
			if sym != "" {
				originHead = stripRemotePrefix(sym, "origin")
			}
		case "refs/remotes/origin/main":
			existing["main"] = true
		case "refs/remotes/origin/master":
			existing["master"] = true
		case "refs/heads/main":
			existing["main"] = true
		case "refs/heads/master":
			existing["master"] = true
		}
	}
	if originHead != "" {
		return originHead
	}
	if existing["main"] {
		return "main"
	}
	if existing["master"] {
		return "master"
	}
	return ""
}

func stripRemotePrefix(ref, remote string) string {
	ref = strings.TrimSpace(ref)
	ref = strings.TrimPrefix(ref, "refs/remotes/")
	if remote != "" {
		ref = strings.TrimPrefix(ref, remote+"/")
	}
	ref = strings.TrimPrefix(ref, "origin/")
	return strings.TrimPrefix(ref, "refs/heads/")
}

func parseBaseBranchCandidates(out, curBranch string) []string {
	var originHead string
	existing := make(map[string]bool, 5)
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		ref, rest, _ := strings.Cut(line, "\t")
		sym, _, _ := strings.Cut(rest, "\t")
		ref = strings.TrimSpace(ref)
		sym = strings.TrimSpace(sym)
		switch ref {
		case "refs/remotes/origin/HEAD":
			if sym != "" {
				originHead = sym
				existing[sym] = true
			}
		case "refs/remotes/origin/main":
			existing["origin/main"] = true
		case "refs/remotes/origin/master":
			existing["origin/master"] = true
		case "refs/heads/main":
			existing["main"] = true
		case "refs/heads/master":
			existing["master"] = true
		}
	}
	ordered := make([]string, 0, 5)
	if originHead != "" {
		ordered = append(ordered, originHead)
	}
	ordered = append(ordered, "origin/main", "origin/master", "main", "master")
	seen := make(map[string]bool, len(ordered))
	candidates := make([]string, 0, len(ordered))
	for _, cand := range ordered {
		if cand == "" || cand == curBranch || seen[cand] || !existing[cand] {
			continue
		}
		seen[cand] = true
		candidates = append(candidates, cand)
	}
	return candidates
}

func parseNumstat(out string) map[string][2]int {
	stats := map[string][2]int{}
	for _, line := range strings.Split(out, "\x00") {
		f := strings.SplitN(line, "\t", 3)
		if len(f) != 3 {
			continue
		}
		a, _ := strconv.Atoi(f[0])
		d, _ := strconv.Atoi(f[1])
		stats[f[2]] = [2]int{a, d}
	}
	return stats
}

// utf8CompletePrefix returns the end offset of the longest prefix of data that
// does not end in an incomplete multi-byte UTF-8 sequence.
func utf8CompletePrefix(data []byte) int {
	n := len(data)
	if n == 0 || data[n-1] < utf8.RuneSelf {
		return n
	}
	limit := max(0, n-(utf8.UTFMax-1))
	for i := n - 1; i >= limit; i-- {
		if utf8.RuneStart(data[i]) {
			if !utf8.FullRune(data[i:]) {
				return i
			}
			return n
		}
	}
	return n
}

func countLinesWithBuf(root *os.Root, rel string, buf []byte) int {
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

	lr := io.LimitReader(f, panelLimit)
	carryLen := 0
	lines := 0
	totalRead := 0
	var lastByte byte
	for {
		n, rerr := lr.Read(buf[carryLen:])
		if n > 0 {
			totalRead += n
			lastByte = buf[carryLen+n-1]
		}
		data := buf[:carryLen+n]
		if len(data) > 0 {
			if bytes.IndexByte(data, 0) >= 0 {
				return 0
			}
			validEnd := len(data)
			if rerr == nil {
				validEnd = utf8CompletePrefix(data)
			}
			if !utf8.Valid(data[:validEnd]) {
				return 0
			}
			lines += bytes.Count(data[:validEnd], []byte{'\n'})
			carryLen = len(data) - validEnd
			if carryLen > 0 {
				copy(buf[:carryLen], data[validEnd:])
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return 0
		}
	}
	if totalRead == 0 || carryLen > 0 {
		return 0
	}
	if lastByte != '\n' {
		lines++
	}
	return lines
}

func countLinesParallel(root *os.Root, changes []protocol.Change, indices []int) {
	if len(indices) == 0 {
		return
	}
	if len(indices) == 1 {
		buf := make([]byte, countLinesChunkSize+utf8.UTFMax)
		idx := indices[0]
		changes[idx].Added = countLinesWithBuf(root, changes[idx].Path, buf)
		return
	}
	workers := min(len(indices), countLinesMaxWorkers)
	jobs := make(chan int, len(indices))
	for _, idx := range indices {
		jobs <- idx
	}
	close(jobs)
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			buf := make([]byte, countLinesChunkSize+utf8.UTFMax)
			for idx := range jobs {
				changes[idx].Added = countLinesWithBuf(root, changes[idx].Path, buf)
			}
		}()
	}
	wg.Wait()
}
