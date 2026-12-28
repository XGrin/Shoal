package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/storage"
	"github.com/XGrin/Shoal/internal/toolkind"
)

func (e *Engine) finishUndoTree(id string) {
	key := "undo:" + id
	trees, err := e.turnTrees()
	if err != nil {
		return
	}
	t, ok := trees[key]
	if !ok || t.After != "" {
		return
	}
	tools, err := e.store.TurnTools(t.Session, id)
	if err != nil {
		return
	}
	if !slices.ContainsFunc(tools, func(it protocol.Item) bool {
		var tc protocol.ToolPayload
		return json.Unmarshal(it.Payload, &tc) == nil && undoToolClass(tc) == toolkind.ClassEdit
	}) {
		e.pruneTurnTrees([]string{key}, false)
		return
	}
	hooks, err := e.emptyHooksDir()
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(e.baseCtx, 45*time.Second)
	defer cancel()
	after, err := e.worktreeTree(ctx, t.Dir, hooks)
	if err != nil {
		slog.Warn("Git undo snapshot unavailable")
		return
	}
	e.turnTreeMu.Lock()
	defer e.turnTreeMu.Unlock()
	trees, err = e.turnTrees()
	if err != nil || trees[key] != t {
		return
	}
	t.After = after
	trees[key] = t
	data, err := json.Marshal(trees)
	if err == nil {
		err = e.store.SetHostMeta(turnTreesKey, string(data))
	}
	if err != nil {
		slog.Warn("Could not save undo snapshot")
	}
}

func undoToolClass(tc protocol.ToolPayload) toolkind.Class {
	if tc.Name == "" || strings.EqualFold(tc.Title, "write") {
		tc.Name = tc.Title
	}
	return toolkind.Classify(tc.Category, tc.Name, tc.Command)
}

type undoChange struct {
	protocol.UndoFile
	before, after string
	mode          os.FileMode
	temp, backup  string
	installed     bool
}

// Only resolve aliases of the checkout itself. The suffix must remain lexical
// so check can reject links inside the checkout, including links back to it.
func undoRelativePath(dir, name string) (string, bool) {
	raw := filepath.ToSlash(name)
	if name == "" || strings.ContainsRune(name, 0) {
		return raw, false
	}
	for _, part := range strings.Split(raw, "/") {
		if part == ".." || strings.EqualFold(part, ".git") {
			return raw, false
		}
	}
	rel := workspaceRelativePath(dir, name)
	if rel == "" && filepath.IsAbs(name) {
		rel = undoAliasedPath(dir, filepath.Clean(name))
	}
	if rel == "" || validateRepoRelPath(rel) != nil {
		return raw, false
	}
	return rel, true
}

func undoAliasedPath(dir, name string) string {
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return ""
	}
	if rel := workspaceRelativePath(realDir, name); rel != "" {
		return rel
	}
	// A tool can report the alias when the Engine knows only the real root.
	// Stop at the first checkout boundary, never resolving the file suffix.
	prefix := filepath.VolumeName(name) + string(filepath.Separator)
	for _, part := range strings.Split(strings.TrimPrefix(filepath.Dir(name), prefix), string(filepath.Separator)) {
		prefix = filepath.Join(prefix, part)
		resolved, err := filepath.EvalSymlinks(prefix)
		if err != nil {
			return ""
		}
		if resolved == realDir {
			return workspaceRelativePath(prefix, name)
		}
		if workspaceRelativePath(realDir, resolved) != "" {
			return ""
		}
	}
	return ""
}

func (e *Engine) undoTurn(ctx context.Context, p protocol.RepositoryRequest, dir, hooks string, root *os.Root) (r protocol.RepositoryResult, err error) {
	e.fileWriteMu.Lock()
	defer e.fileWriteMu.Unlock()
	ss, err := e.store.GetSession(p.SessionID)
	if err != nil {
		return r, err
	}
	if ok, _ := isLikelyGitRoot(root); !ok || ss.WorkspaceID != p.WorkspaceID || ss.CWD != "" && ss.CWD != dir || p.TurnID == "" {
		return r, panelError("invalid undo target")
	}
	if ss.ActiveTurnID != "" || ss.WaitingForSubagents {
		return r, storage.ErrSessionBusy
	}
	changes, edits, token, err := e.undoChanges(ctx, ss, p.TurnID, dir, hooks, root)
	if errors.Is(err, errUndone) {
		return protocol.RepositoryResult{Undone: true}, nil
	}
	if err != nil {
		return r, err
	}
	for _, c := range changes {
		r.UndoFiles = append(r.UndoFiles, c.UndoFile)
	}
	if slices.ContainsFunc(changes, func(c *undoChange) bool { return c.Conflict != "" }) {
		return r, nil
	}
	r.UndoToken = token
	if p.Action == "turn.undo_preview" {
		return r, nil
	}
	if p.ExpectedHash != r.UndoToken {
		return r, panelError("preview expired")
	}
	return e.applyUndo(ctx, root, changes, r, func(swap func() error) ([]protocol.SessionEvent, error) { return e.store.CommitUndo(ss, edits, swap) })
}

var errNoEdits = panelError("no edits")
var errUndone = errors.New("already undone")

func (e *Engine) undoChanges(ctx context.Context, ss protocol.Session, turn, dir, hooks string, root *os.Root) ([]*undoChange, []protocol.Item, string, error) {
	git := func(args ...string) (string, error) {
		return panelGitEnv(ctx, dir, hooks, "", []string{"GIT_NO_REPLACE_OBJECTS=1"}, args...)
	}
	items, err := e.store.TurnTools(ss.ID, turn)
	if err != nil {
		return nil, nil, "", err
	}
	var edits []protocol.Item
	paths := map[string]*undoChange{}
	uncertain := false
	for _, it := range items {
		var tc protocol.ToolPayload
		if err = json.Unmarshal(it.Payload, &tc); err != nil {
			return nil, nil, "", err
		}
		if tc.Undone {
			return nil, nil, "", errUndone
		}
		class := undoToolClass(tc)
		if class == toolkind.ClassCommand {
			uncertain = true
		}
		if class != toolkind.ClassEdit {
			continue
		}
		switch strings.ToLower(tc.Status) {
		case "failed", "error", "cancelled":
			continue
		case "completed", "done", "ok", "succeeded":
		default:
			uncertain = true
		}
		name := tc.FilePath
		if name == "" || strings.Contains(strings.ToLower(tc.Name), "multiedit") || strings.Contains(strings.ToLower(tc.Name), "multi_edit") {
			uncertain = true
		}
		name, valid := undoRelativePath(dir, name)
		c := &undoChange{UndoFile: protocol.UndoFile{Path: name, Conflict: "missing"}}
		if name == "" {
			c.Conflict = "unknown"
		} else if !valid {
			c.Conflict = "outside"
		}
		paths[name] = c
		edits = append(edits, it)
	}
	if len(edits) == 0 {
		return nil, nil, "", errNoEdits
	}
	trees, err := e.turnTrees()
	if err != nil {
		return nil, nil, "", err
	}
	t := trees["undo:"+turn]
	var total int
	if t.Session == ss.ID && t.Dir == dir && objectID.MatchString(t.Tree) && objectID.MatchString(t.After) {
		raw, x := git("diff-tree", "-r", "--no-commit-id", "--raw", "-z", "--no-renames", "--no-abbrev", t.Tree, t.After)
		if x == nil {
			parts := strings.Split(raw, "\x00")
			for i := 0; i+1 < len(parts); i += 2 {
				f := strings.Fields(strings.TrimPrefix(parts[i], ":"))
				name := parts[i+1]
				if len(f) != 5 || !utf8.ValidString(name) {
					uncertain = true
					continue
				}
				c := paths[name]
				if c == nil {
					paths[name] = &undoChange{UndoFile: protocol.UndoFile{Path: name, Conflict: "unknown"}}
					continue
				}
				if c.Conflict != "missing" {
					continue
				}
				c.Action = map[string]string{"M": "modify", "A": "create", "D": "delete"}[f[4]]
				c.mode = 0644
				if f[0] == "100755" {
					c.mode = 0755
				}
				c.Conflict = ""
				for j, dst := range []*string{&c.before, &c.after} {
					switch f[j] {
					case "000000":
						continue
					case "120000":
						c.Conflict = "link"
					case "100644", "100755":
					default:
						c.Conflict = "directory"
					}
					if c.Conflict != "" {
						break
					}
					size, x := git("cat-file", "-s", f[j+2])
					n, y := strconv.Atoi(strings.TrimSpace(size))
					if x != nil || y != nil {
						c.Conflict = "missing"
						break
					}
					total += n
					if n > panelLimit || total > 32*panelLimit {
						c.Conflict = "large"
						break
					}
					*dst, x = git("cat-file", "blob", f[j+2])
					if x != nil {
						c.Conflict = "missing"
						break
					}
					if !utf8.ValidString(*dst) || strings.ContainsRune(*dst, 0) {
						c.Conflict = "binary"
						break
					}
				}
				if c.Conflict == "" {
					if c.Action == "modify" && f[0] != f[1] {
						c.Conflict = "unknown"
						continue
					}
					if root != nil {
						c.Conflict = c.check(root)
					}
				}
			}
		}
	}
	names := make([]string, 0, len(paths))
	for name := range paths {
		names = append(names, name)
	}
	slices.Sort(names)

	var changes []*undoChange
	for _, name := range names {
		c := paths[name]
		if uncertain && c.Conflict == "" {
			c.Conflict = "unknown"
		}

		changes = append(changes, c)
	}
	return changes, edits, sha256Hex([]byte(ss.ID + "\x00" + turn + "\x00" + t.Tree + t.After)), nil
}

func (e *Engine) applyUndo(ctx context.Context, root *os.Root, changes []*undoChange, r protocol.RepositoryResult, commit func(func() error) ([]protocol.SessionEvent, error)) (out protocol.RepositoryResult, err error) {
	if err = ctx.Err(); err != nil {
		return r, err
	}
	defer func() {
		if r.Undone {
			return
		}
		for _, c := range slices.Backward(changes) {
			if c.installed {
				err = errors.Join(err, root.Remove(c.Path))
			}
			if c.backup != "" {
				// Do not overwrite a file created concurrently during rollback.
				if restoreErr := root.Link(c.backup, c.Path); restoreErr != nil {
					err = errors.Join(err, restoreErr)
				} else {
					err = errors.Join(err, root.Remove(c.backup))
				}
			}
			if c.temp != "" {
				err = errors.Join(err, root.Remove(c.temp))
			}
		}
	}()
	for _, c := range changes {
		if c.Action == "create" {
			continue
		}
		suffix, x := randomTempSuffix()
		if x != nil {
			return r, x
		}
		tmp := path.Join(path.Dir(c.Path), ".shoal-undo-"+suffix)
		file, x := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, c.mode)
		if x != nil {
			return r, x
		}
		c.temp = tmp
		_, x = file.WriteString(c.before)
		if x = errors.Join(x, file.Sync(), file.Close()); x != nil {
			return r, x
		}
	}
	events, err := commit(func() error {
		for _, c := range changes {
			if why := c.check(root); why != "" {
				return fmt.Errorf("undo conflict: %s", why)
			}
		}
		for _, c := range changes {
			if err := ctx.Err(); err != nil {
				return err
			}
			if c.Action != "delete" {
				suffix, x := randomTempSuffix()
				if x != nil {
					return x
				}
				backup := path.Join(path.Dir(c.Path), ".shoal-backup-"+suffix)
				if x = ensureNoParentSymlink(root, c.Path); x != nil {
					return x
				}
				if x = root.Rename(c.Path, backup); x != nil {
					return x
				}
				c.backup = backup
				// Verify the file actually moved, closing the gap after the batch check.
				moved := *c
				moved.Path = backup
				if why := moved.check(root); why != "" {
					return fmt.Errorf("undo conflict: %s", why)
				}
			}
			if c.temp != "" {
				if x := ensureNoParentSymlink(root, c.Path); x != nil {
					return x
				}
				if x := root.Link(c.temp, c.Path); x != nil {
					return x
				}
				c.installed = true
			}
		}
		return nil
	})
	if err != nil {
		return r, err
	}
	r.Undone = true
	// Subscribers refresh Git status immediately. Cleanup must precede publication,
	// and a cleanup failure cannot undo the committed journal transaction.
	for _, c := range changes {
		for _, file := range []string{c.backup, c.temp} {
			if file != "" && root.Remove(file) != nil {
				slog.Warn("Could not remove temporary undo file")
			}
		}
	}
	for _, ev := range events {
		e.publish(ev)
	}
	return r, nil
}

func (c *undoChange) check(root *os.Root) string {
	if c.Action == "" {
		return "unknown"
	}
	for dir := path.Dir(c.Path); dir != "."; dir = path.Dir(dir) {
		if err := ensureNoSymlink(root, dir); err != nil {
			if os.IsNotExist(err) {
				return "directory"
			}
			return "link"
		}
		if info, err := root.Lstat(dir); err != nil || !info.IsDir() {
			return "directory"
		}
	}
	info, err := root.Lstat(c.Path)
	if os.IsNotExist(err) && c.Action == "delete" {
		return ""
	}
	if err != nil {
		return "changed"
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "link"
	}
	if !info.Mode().IsRegular() {
		return "directory"
	}
	if c.Action == "delete" {
		return "occupied"
	}
	if info.Size() > panelLimit {
		return "large"
	}
	f, err := root.Open(c.Path)
	if err != nil {
		return "changed"
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, panelLimit+1))
	if !utf8.Valid(data) || strings.ContainsRune(string(data), 0) {
		return "binary"
	}
	if err != nil || string(data) != c.after {
		return "changed"
	}
	if c.Action == "modify" {
		c.mode = info.Mode().Perm()
	}
	return ""
}
