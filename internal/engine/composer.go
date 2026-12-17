package engine

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/storage"
)

type commandSource interface {
	Commands(context.Context, string) ([]protocol.Completion, error)
}

// Resolve paths from registered Engine objects only. The client supplies a
// search term, never a directory to enumerate.
func (e *Engine) Complete(ctx context.Context, p protocol.CompletionParams) ([]protocol.Completion, error) {
	if len(p.Query) > 1024 || (p.Trigger != "@" && p.Trigger != "/" && p.Trigger != "$") {
		return nil, errors.New("invalid completion query")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var root string
	var source commandSource
	if p.SessionID != "" {
		sess, err := e.store.GetSession(p.SessionID)
		if err != nil {
			return nil, err
		}
		if sess.WorkspaceID != p.WorkspaceID {
			return nil, errors.New("workspace mismatch")
		}
		root = sess.CWD
		e.liveMu.Lock()
		ls := e.live[p.SessionID]
		e.liveMu.Unlock()
		if ls != nil {
			ls.mu.Lock()
			if ls.provider == p.Provider {
				source, _ = ls.providerSess.(commandSource)
			}
			ls.mu.Unlock()
		}
	}
	if root == "" && p.WorkspaceID != "" {
		ws, err := e.store.GetWorkspace(p.WorkspaceID)
		if err != nil {
			if p.SessionID != "" && errors.Is(err, storage.ErrNotFound) {
				ws = protocol.Workspace{}
			} else {
				return nil, err
			}
		}
		root = ws.RootPath
		if p.SessionID == "" && p.WorktreePath != "" {
			root, err = registeredCheckout(ctx, root, p.WorktreePath)
			if err != nil {
				return nil, err
			}
		}
	}
	var out []protocol.Completion
	q := strings.ToLower(p.Query)
	if p.Trigger == "@" {
		if root == "" {
			return nil, nil
		}
		visited := 0
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if path == root {
				return err
			}
			visited++
			if visited > 30000 || len(out) >= 100 {
				return fs.SkipAll
			}
			if err != nil || d.Type()&fs.ModeSymlink != 0 {
				return nil
			}
			if strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules" || d.Name() == "vendor" || d.Name() == "build" {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				rel += "/"
			}
			if strings.Contains(strings.ToLower(rel), q) && !strings.ContainsAny(rel, "\r\n") {
				out = append(out, protocol.Completion{Value: rel})
			}
			return nil
		})
		if err != nil && errors.Is(err, context.DeadlineExceeded) && len(out) > 0 {
			return out, nil
		}
		return out, err
	}
	if source == nil {
		source, _ = e.adapters[p.Provider].(commandSource)
	}
	if prefix, ok := strings.CutPrefix(p.Provider.SkillPrefix(), "/"); ok && p.Trigger == "/" {
		q = strings.TrimPrefix(q, prefix)
	}
	seen := make(map[string]bool)
	if source != nil {
		commands, err := source.Commands(ctx, root)
		if err != nil {
			return nil, err
		}
		for _, v := range commands {
			if v.Skill && seen[v.Value] {
				continue
			}
			if (p.Trigger != "$" || v.Skill) && strings.Contains(strings.ToLower(v.Value+" "+v.Detail), q) {
				if v.Skill {
					seen[v.Value] = true
				}
				out = append(out, v)
			}
		}
	}
	if root != "" {
		base, err := os.OpenRoot(root)
		if err == nil {
			defer base.Close()
			dirs := []string{".agents/skills"}
			if p.Provider == protocol.ProviderPi {
				dirs = append(dirs, ".pi/skills")
			}
			for _, dir := range dirs {
				entries, err := fs.ReadDir(base.FS(), dir)
				if err != nil {
					continue
				}
				for _, entry := range entries {
					if seen[entry.Name()] || !entry.IsDir() || !strings.Contains(strings.ToLower(entry.Name()), q) {
						continue
					}
					if info, err := base.Stat(filepath.Join(dir, entry.Name(), "SKILL.md")); err == nil && info.Mode().IsRegular() {
						seen[entry.Name()] = true
						out = append(out, protocol.Completion{Value: entry.Name(), Skill: true})
					}
				}
			}
		} else if len(out) == 0 && !os.IsNotExist(err) {
			return nil, err
		}
	}
	return out, nil
}
