package engine

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type turnTree struct {
	Dir, Tree      string
	Session, After string
	At             int64
}

const turnTreesKey = "git.turnTrees"

func (e *Engine) turnTrees() (map[string]turnTree, error) {
	trees := make(map[string]turnTree)
	raw, err := e.store.GetHostMeta(turnTreesKey)
	if err == nil && raw != "" {
		err = json.Unmarshal([]byte(raw), &trees)
	}
	return trees, err
}

func (e *Engine) deleteTurnTrees(ids []string) { e.pruneTurnTrees(ids, true) }
func (e *Engine) pruneTurnTrees(ids []string, history bool) {
	if len(ids) == 0 {
		return
	}
	e.turnTreeMu.Lock()
	defer e.turnTreeMu.Unlock()
	trees, err := e.turnTrees()
	if err != nil || len(trees) == 0 {
		return
	}
	changed := false
	for _, id := range ids {
		for key, t := range trees {
			if history && t.Session == id {
				delete(trees, key)
				changed = true
			}
		}
		if _, ok := trees[id]; ok {
			delete(trees, id)
			changed = true
		}
	}
	if !changed {
		return
	}
	if data, err := json.Marshal(trees); err == nil {
		_ = e.store.SetHostMeta(turnTreesKey, string(data))
	}
}

func copyFileIfExists(src, dst string) bool {
	in, err := os.Open(src)
	if err != nil {
		return false
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return false
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(dst)
		return false
	}
	return true
}

func seedTempIndex(ctx context.Context, dir, hooks, tempIndex string, extraEnv []string) error {
	idxRel := ""
	if out, err := panelGitEnv(ctx, dir, hooks, "", extraEnv, "rev-parse", "--git-path", "index"); err == nil {
		idxRel = strings.TrimSpace(out)
	}
	return seedTempIndexFromPath(ctx, dir, hooks, tempIndex, idxRel, extraEnv)
}

func seedTempIndexFromPath(ctx context.Context, dir, hooks, tempIndex, idxRel string, extraEnv []string) error {
	// Copying the existing index preserves stat cache entries so `git add -A` does not
	// re-read and re-hash every unchanged tracked file on each snapshot/status call.
	if idxPath := filepath.FromSlash(strings.TrimSpace(idxRel)); idxPath != "" {
		if !filepath.IsAbs(idxPath) {
			idxPath = filepath.Join(dir, idxPath)
		}
		if copyFileIfExists(idxPath, tempIndex) {
			return nil
		}
	}
	seed := "HEAD"
	if _, err := panelGitEnv(ctx, dir, hooks, tempIndex, extraEnv, "rev-parse", "--verify", "--quiet", "HEAD"); err != nil {
		seed = "--empty"
	}
	_, err := panelGitEnv(ctx, dir, hooks, tempIndex, extraEnv, "read-tree", seed)
	return err
}

// withEphemeralWorktreeTree builds a snapshot tree of the working directory using an isolated
// temporary index and temporary GIT_OBJECT_DIRECTORY (with the repository's objects as alternates),
// so read-only branch/turn status queries never write dangling objects into the user's .git/objects.
func (e *Engine) withEphemeralWorktreeTree(ctx context.Context, dir, hooks string, fn func(tree string, runGit func(ctx context.Context, args ...string) (string, error)) error) error {
	temp, err := os.MkdirTemp("", "shoal-index-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	pathsOut, err := panelGit(ctx, dir, hooks, "", "rev-parse", "--git-common-dir", "--git-path", "index")
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimRight(pathsOut, "\r\n"), "\n")
	commonPath := filepath.FromSlash(strings.TrimSpace(lines[0]))
	if !filepath.IsAbs(commonPath) {
		commonPath = filepath.Join(dir, commonPath)
	}
	idxRel := ""
	if len(lines) > 1 {
		idxRel = strings.TrimSpace(lines[1])
	}
	tempObjects := filepath.Join(temp, "objects")
	if err := os.Mkdir(tempObjects, 0700); err != nil {
		return err
	}
	extraEnv := []string{
		"GIT_OBJECT_DIRECTORY=" + tempObjects,
		"GIT_ALTERNATE_OBJECT_DIRECTORIES=" + filepath.Join(commonPath, "objects"),
	}
	tempIndex := filepath.Join(temp, "index")
	if err := seedTempIndexFromPath(ctx, dir, hooks, tempIndex, idxRel, extraEnv); err != nil {
		return err
	}
	if _, err := panelGitEnv(ctx, dir, hooks, tempIndex, extraEnv, "add", "-A", "--", "."); err != nil {
		return err
	}
	tree, err := panelGitEnv(ctx, dir, hooks, tempIndex, extraEnv, "write-tree")
	if err != nil {
		return err
	}
	runGit := func(callCtx context.Context, args ...string) (string, error) {
		return panelGitEnv(callCtx, dir, hooks, "", extraEnv, args...)
	}
	return fn(strings.TrimSpace(tree), runGit)
}

// A private index includes non-ignored new files without changing the user's staging area.
func (e *Engine) worktreeTree(ctx context.Context, dir, hooks string) (string, error) {
	temp, err := os.MkdirTemp("", "shoal-index-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(temp)
	tempIndex := filepath.Join(temp, "index")
	if err := seedTempIndex(ctx, dir, hooks, tempIndex, nil); err != nil {
		return "", err
	}
	if _, err := panelGit(ctx, dir, hooks, tempIndex, "add", "-A", "--", "."); err != nil {
		return "", err
	}
	tree, err := panelGit(ctx, dir, hooks, tempIndex, "write-tree")
	return strings.TrimSpace(tree), err
}

func (e *Engine) captureTurnTree(ctx context.Context, id, dir string, turn ...string) error {
	if _, err := os.Stat(filepath.Join(dir, ".git")); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	now := time.Now().Unix()
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	hooks, err := e.emptyHooksDir()
	if err != nil {
		return err
	}
	tree, captureErr := e.worktreeTree(ctx, dir, hooks)
	e.turnTreeMu.Lock()
	defer e.turnTreeMu.Unlock()
	trees, err := e.turnTrees()
	if err != nil {
		return err
	}
	// A failed capture invalidates the previous turn, so it cannot be attributed to this one.
	delete(trees, id)
	if captureErr == nil {
		for len(trees) >= 199 {
			oldest := ""
			for key, t := range trees {
				if oldest == "" || t.At < trees[oldest].At {
					oldest = key
				}
			}
			delete(trees, oldest)
		}
		trees[id] = turnTree{Dir: dir, Tree: tree, At: now}
		if len(turn) > 0 {
			trees["undo:"+turn[0]] = turnTree{Dir: dir, Tree: tree, At: now, Session: id}
		}
	}
	data, err := json.Marshal(trees)
	if err != nil {
		return err
	}
	if err = e.store.SetHostMeta(turnTreesKey, string(data)); err != nil {
		return err
	}
	return captureErr
}
