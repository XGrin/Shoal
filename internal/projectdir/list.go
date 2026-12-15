// Package projectdir enumerates project choices on the machine owning the path.
package projectdir

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/XGrin/Shoal/internal/protocol"
)

func networkPath(p string) bool {
	return len(p) >= 2 && strings.ContainsRune("/\\", rune(p[0])) && strings.ContainsRune("/\\", rune(p[1]))
}

func List(ctx context.Context, q protocol.FolderQuery) (protocol.FolderListing, error) {
	var out protocol.FolderListing
	dir := q.Path
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return out, err
		}
		dir = home
	}
	if networkPath(dir) || !filepath.IsAbs(dir) || strings.ContainsRune(dir, 0) || !utf8.ValidString(dir) || len(dir) > 32768 {
		return out, fs.ErrInvalid
	}
	dir = filepath.Clean(dir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out, err
	}
	out.Path = dir
	if parent := filepath.Dir(dir); parent != dir {
		out.Parent = parent
	}
	// ReadDir sorts names. Bound the JSON response even for long, escaped paths.
	size := 0
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		name := entry.Name()
		if name <= q.After || strings.HasPrefix(name, ".") || !utf8.ValidString(name) {
			continue
		}
		path := filepath.Join(dir, name)
		if !entry.IsDir() {
			if entry.Type()&os.ModeSymlink == 0 {
				continue
			}
			info, err := os.Stat(path)
			if err != nil || !info.IsDir() {
				continue
			}
		}
		size += len(name) + len(path)
		if len(out.Folders) == 512 || size > 384<<10 {
			out.Next = out.Folders[len(out.Folders)-1].Name
			break
		}
		out.Folders = append(out.Folders, protocol.ProjectFolder{Name: name, Path: path})
	}
	jobs := make(chan *protocol.ProjectFolder)
	var workers sync.WaitGroup
	for range min(4, len(out.Folders)) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for folder := range jobs {
				for _, meta := range []string{".git", ".jj"} {
					if _, err := os.Stat(filepath.Join(folder.Path, meta)); err == nil {
						folder.Repository = true
						break
					}
				}
			}
		}()
	}
	defer workers.Wait()
	defer close(jobs)
	for i := range out.Folders {
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case jobs <- &out.Folders[i]:
		}
	}
	return out, nil
}
