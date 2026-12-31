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
	"github.com/egoist/mygo/ui/markdown/parser"
)

const (
	maxLocalImageBytes     = 8 << 20
	maxLocalImageDimension = 16384
	maxLocalImagePixels    = 12_000_000
)

// A local picture that cannot show fails with one of these. errLocalImage is one
// left alone on purpose, as a remote address or a path outside the workspace,
// which keeps its description as before; the others say why, where the picture
// would show and in the viewer.
var (
	errLocalImage      = errors.New("local workspace image unavailable")
	errImageMissing    = errors.New("image file missing or unreadable")
	errImageOversized  = errors.New("image file too large")
	errImageDimensions = errors.New("image dimensions too large")
	errImageFormat     = errors.New("image not a decodable picture")
)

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
		return "", errImageMissing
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
		return "", errImageFormat
	}
	return realPath, nil
}

// loadWorkspaceImage loads a local image strictly confined to root.
// Remote URLs, data URIs, paths escaping root (including symlinks), and oversized
// files fail with the reason, which Markdown shows beside the image's alt text.
func loadWorkspaceImage(root, raw string) (myui.ImageSource, error) {
	realPath, err := resolveWorkspaceImagePath(root, raw)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(realPath)
	if err != nil {
		return nil, errImageMissing
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
		return nil, errImageMissing
	}
	if info.Size() > maxLocalImageBytes {
		return nil, errImageOversized
	}
	data, err := io.ReadAll(io.LimitReader(f, maxLocalImageBytes+1))
	if err != nil || len(data) == 0 {
		return nil, errImageMissing
	}
	if len(data) > maxLocalImageBytes {
		return nil, errImageOversized
	}
	if strings.EqualFold(filepath.Ext(realPath), ".svg") {
		src, err := myui.ParseSVG(data)
		if err != nil {
			return nil, errImageFormat
		}
		return src, nil
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg" && format != "gif") {
		return nil, errImageFormat
	}
	if cfg.Width <= 0 || cfg.Height <= 0 ||
		cfg.Width > maxLocalImageDimension || cfg.Height > maxLocalImageDimension ||
		int64(cfg.Width)*int64(cfg.Height) > maxLocalImagePixels {
		return nil, errImageDimensions
	}
	bm, err := myui.DecodeBitmap(data)
	if err != nil {
		return nil, errImageFormat
	}
	return bm, nil
}

func (a *App) resolveLocalImageRoot() string {
	target := myui.Untrack(a.currentPanelTarget)
	if !target.local || target.dir == "" {
		return ""
	}
	return target.dir
}

type sessionMDKey struct {
	root     string
	theme    *markdown.Theme
	fontSize float32
	codeSize float32
	wrapCode bool
	dark     bool
	mdRev    int
}

func (a *App) markdownDarkMode() bool {
	shell := a.shellApp()
	if shell.themeMode != nil {
		switch shell.themeMode.Peek() {
		case ThemeDark:
			return true
		case ThemeLight:
			return false
		}
	}
	if shell.ctx != nil {
		if th := myui.Untrack(shell.ctx.Theme); th != nil {
			return th.Dark
		}
	}
	return false
}

// chatMarkdownOpts returns a session/root-scoped markdown.Options so decoded image,
// diagram, and math caches never leak across workspaces, themes, or font settings.
func (a *App) chatMarkdownOpts() *markdown.Options {
	shell := a.shellApp()
	root := a.resolveLocalImageRoot()
	var fontSize, codeSize float32
	if shell.mdOpts.Theme != nil {
		fontSize = shell.mdOpts.Theme.FontSize
		codeSize = shell.mdOpts.Theme.CodeSize
	}
	if fontSize <= 0 {
		fontSize = baseFontSize()
	}
	var mdRev int
	if shell.mdRevision != nil {
		mdRev = shell.mdRevision.Peek()
	}
	key := sessionMDKey{
		root:     root,
		theme:    shell.mdOpts.Theme,
		fontSize: fontSize,
		codeSize: codeSize,
		wrapCode: shell.mdOpts.WrapCode,
		dark:     a.markdownDarkMode(),
		mdRev:    mdRev,
	}
	if a.sessionMDOpts == nil || a.sessionMDKey != key {
		mermaid := newChatMermaid(a)
		math := newChatMath(a, fontSize)
		ghMD := newChatGitHubMarkdown(a, math)
		opts := &markdown.Options{
			Theme:      shell.mdOpts.Theme,
			Extensions: parser.Default | parser.ExtDollarMath,
			WrapCode:   shell.mdOpts.WrapCode,
			Reveal:     shell.mdOpts.Reveal,
			OnLink:     a.openMarkdownLink,
			LinkIcon:   ghMD.linkIcon,
			Preview:    ghMD.preview,
			Code: map[string]func(*markdown.CodeBlockView){
				"mermaid": mermaid.codeBlock,
			},
			Math:       math.displayBlock,
			InlineMath: math.inlineObject,
			Block:      ghMD.block,
		}
		if root != "" {
			dir := root
			imgs := newChatImages(a, dir, fontSize)
			opts.LoadImage = func(raw string) (myui.ImageSource, error) {
				return loadWorkspaceImage(dir, raw)
			}
			opts.Block = func(d *parser.Document, i int) bool {
				if imgs.block(d, i) {
					return true
				}
				return ghMD.block(d, i)
			}
		}
		a.sessionMDOpts = opts
		a.sessionMDKey = key
	}
	return a.sessionMDOpts
}
