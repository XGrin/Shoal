package ui

import (
	"bytes"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

const (
	maxLocalImageBytes     = 8 << 20
	maxLocalImageDimension = 16384
	maxLocalImagePixels    = 12_000_000
)

var errLocalImage = errors.New("local workspace image unavailable")

func isWindowsDrivePath(s string) bool {
	if len(s) < 3 {
		return false
	}
	c := s[0]
	alpha := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
	return alpha && s[1] == ':' && (s[2] == '/' || s[2] == '\\')
}

func resolveWorkspaceImagePath(root, raw string) (string, error) {
	root = strings.TrimSpace(root)
	raw = strings.TrimSpace(raw)
	if root == "" || raw == "" || strings.ContainsRune(raw, 0) || strings.HasPrefix(raw, "//") {
		return "", errLocalImage
	}

	var candidate string
	if isWindowsDrivePath(raw) {
		candidate = filepath.FromSlash(strings.ReplaceAll(raw, `\`, "/"))
	} else if u, err := url.Parse(raw); err == nil {
		switch {
		case u.Scheme != "":
			if !strings.EqualFold(u.Scheme, "file") || u.User != nil {
				return "", errLocalImage
			}
			if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
				return "", errLocalImage
			}
			p := u.Path
			if len(p) >= 4 && p[0] == '/' && isWindowsDrivePath(p[1:]) {
				p = p[1:]
			}
			candidate = filepath.FromSlash(p)
			if !filepath.IsAbs(candidate) {
				return "", errLocalImage
			}
		default:
			if u.Host != "" || u.User != nil {
				return "", errLocalImage
			}
			candidate = filepath.FromSlash(u.Path)
		}
	} else {
		if strings.Contains(raw, ":") {
			return "", errLocalImage
		}
		candidate = filepath.FromSlash(raw)
	}
	if candidate == "" || strings.ContainsRune(candidate, 0) {
		return "", errLocalImage
	}

	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", errLocalImage
	}
	realRoot, err = filepath.Abs(realRoot)
	if err != nil {
		return "", errLocalImage
	}

	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(realRoot, candidate)
	}
	realPath, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", errLocalImage
	}
	realPath, err = filepath.Abs(realPath)
	if err != nil {
		return "", errLocalImage
	}

	rel, err := filepath.Rel(realRoot, realPath)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", errLocalImage
	}

	switch strings.ToLower(filepath.Ext(realPath)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".svg":
	default:
		return "", errLocalImage
	}
	return realPath, nil
}

// loadWorkspaceImage loads a local image strictly confined to root.
// Remote URLs, data URIs, paths escaping root (including symlinks), and oversized
// files fail quietly so Markdown keeps showing the image's alt text.
func loadWorkspaceImage(root, raw string) (myui.ImageSource, error) {
	realPath, err := resolveWorkspaceImagePath(root, raw)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(realPath)
	if err != nil {
		return nil, errLocalImage
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxLocalImageBytes {
		return nil, errLocalImage
	}
	data, err := io.ReadAll(io.LimitReader(f, maxLocalImageBytes+1))
	if err != nil || len(data) == 0 || len(data) > maxLocalImageBytes {
		return nil, errLocalImage
	}
	if strings.EqualFold(filepath.Ext(realPath), ".svg") {
		return myui.ParseSVG(data)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg" && format != "gif") ||
		cfg.Width <= 0 || cfg.Height <= 0 ||
		cfg.Width > maxLocalImageDimension || cfg.Height > maxLocalImageDimension ||
		int64(cfg.Width)*int64(cfg.Height) > maxLocalImagePixels {
		return nil, errLocalImage
	}
	return myui.DecodeBitmap(data)
}

func (a *App) resolveLocalImageRoot() string {
	target := myui.Untrack(a.currentPanelTarget)
	if !target.local || target.dir == "" {
		return ""
	}
	return target.dir
}

func (a *App) syncLocalImageRoot() string {
	root := a.resolveLocalImageRoot()
	a.localImgRoot.Store(&root)
	return root
}

func (a *App) loadCurrentLocalImage(raw string) (myui.ImageSource, error) {
	p := a.localImgRoot.Load()
	if p == nil || *p == "" {
		return nil, errLocalImage
	}
	return loadWorkspaceImage(*p, raw)
}

// chatMarkdownOpts returns a session/root-scoped markdown.Options so decoded image
// caches never leak across workspaces or into remote-host conversations.
func (a *App) chatMarkdownOpts() *markdown.Options {
	shell := a.shellApp()
	root := a.syncLocalImageRoot()
	if a.sessionMDOpts == nil || a.sessionMDRoot != root ||
		a.sessionMDOpts.Theme != shell.mdOpts.Theme ||
		a.sessionMDOpts.WrapCode != shell.mdOpts.WrapCode {
		opts := &markdown.Options{
			Theme:    shell.mdOpts.Theme,
			WrapCode: shell.mdOpts.WrapCode,
			Reveal:   shell.mdOpts.Reveal,
			OnLink:   a.openMarkdownLink,
		}
		if root != "" {
			dir := root
			opts.LoadImage = func(raw string) (myui.ImageSource, error) {
				return loadWorkspaceImage(dir, raw)
			}
		}
		a.sessionMDOpts = opts
		a.sessionMDRoot = root
	}
	return a.sessionMDOpts
}
