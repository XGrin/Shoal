package ui

import (
	"bytes"
	"container/list"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"os"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

type projectIconTarget struct {
	HostID      string
	WorkspaceID string
	Name        string
	RootPath    string
	Icon        string
}

type projectColorPreset struct {
	key    string
	solid  s.Color
	tint   s.Color
	ink    s.Color
	border s.Color
}

var projectColorPresets = [...]projectColorPreset{
	{key: "orange", solid: s.RGB(217, 119, 6), tint: s.LightDark(s.RGBA(217, 119, 6, 0.11), s.RGBA(251, 146, 60, 0.15)), ink: s.LightDark(s.Hex("#b45309"), s.Hex("#fdba74")), border: s.LightDark(s.RGBA(217, 119, 6, 0.18), s.RGBA(251, 146, 60, 0.24))},
	{key: "blue", solid: s.RGB(37, 99, 235), tint: s.LightDark(s.RGBA(37, 99, 235, 0.10), s.RGBA(96, 165, 250, 0.15)), ink: s.LightDark(s.Hex("#1d4ed8"), s.Hex("#93c5fd")), border: s.LightDark(s.RGBA(37, 99, 235, 0.17), s.RGBA(96, 165, 250, 0.24))},
	{key: "sky", solid: s.RGB(14, 165, 233), tint: s.LightDark(s.RGBA(2, 132, 199, 0.10), s.RGBA(56, 189, 248, 0.15)), ink: s.LightDark(s.Hex("#0369a1"), s.Hex("#7dd3fc")), border: s.LightDark(s.RGBA(2, 132, 199, 0.17), s.RGBA(56, 189, 248, 0.24))},
	{key: "indigo", solid: s.RGB(79, 70, 229), tint: s.LightDark(s.RGBA(79, 70, 229, 0.10), s.RGBA(129, 140, 248, 0.16)), ink: s.LightDark(s.Hex("#4338ca"), s.Hex("#a5b4fc")), border: s.LightDark(s.RGBA(79, 70, 229, 0.17), s.RGBA(129, 140, 248, 0.24))},
	{key: "violet", solid: s.RGB(124, 58, 237), tint: s.LightDark(s.RGBA(124, 58, 237, 0.10), s.RGBA(167, 139, 250, 0.16)), ink: s.LightDark(s.Hex("#6d28d9"), s.Hex("#c4b5fd")), border: s.LightDark(s.RGBA(124, 58, 237, 0.17), s.RGBA(167, 139, 250, 0.24))},
	{key: "rose", solid: s.RGB(225, 29, 72), tint: s.LightDark(s.RGBA(225, 29, 72, 0.10), s.RGBA(251, 113, 133, 0.15)), ink: s.LightDark(s.Hex("#be123c"), s.Hex("#fda4af")), border: s.LightDark(s.RGBA(225, 29, 72, 0.17), s.RGBA(251, 113, 133, 0.24))},
	{key: "emerald", solid: s.RGB(5, 150, 105), tint: s.LightDark(s.RGBA(5, 150, 105, 0.10), s.RGBA(52, 211, 153, 0.15)), ink: s.LightDark(s.Hex("#047857"), s.Hex("#6ee7b7")), border: s.LightDark(s.RGBA(5, 150, 105, 0.18), s.RGBA(52, 211, 153, 0.24))},
	{key: "teal", solid: s.RGB(13, 148, 136), tint: s.LightDark(s.RGBA(13, 148, 136, 0.10), s.RGBA(45, 212, 191, 0.15)), ink: s.LightDark(s.Hex("#0f766e"), s.Hex("#5eead4")), border: s.LightDark(s.RGBA(13, 148, 136, 0.18), s.RGBA(45, 212, 191, 0.24))},
	{key: "amber", solid: s.RGB(202, 138, 4), tint: s.LightDark(s.RGBA(202, 138, 4, 0.11), s.RGBA(250, 204, 21, 0.15)), ink: s.LightDark(s.Hex("#a16207"), s.Hex("#fde047")), border: s.LightDark(s.RGBA(202, 138, 4, 0.19), s.RGBA(250, 204, 21, 0.24))},
	{key: "slate", solid: s.RGB(71, 85, 105), tint: s.LightDark(s.RGBA(71, 85, 105, 0.10), s.RGBA(148, 163, 184, 0.15)), ink: s.LightDark(s.Hex("#334155"), s.Hex("#cbd5e1")), border: s.LightDark(s.RGBA(71, 85, 105, 0.17), s.RGBA(148, 163, 184, 0.24))},
}

type projectGlyphPreset struct {
	key string
	svg *myui.SVG
}

var (
	icProjCode       = parseIcon(`<polyline points="16 18 22 12 16 6"/><polyline points="8 6 2 12 8 18"/>`)
	icProjDatabase   = parseIcon(`<ellipse cx="12" cy="5" rx="9" ry="3"/><path d="M3 5v14a9 3 0 0 0 18 0V5"/><path d="M3 12a9 3 0 0 0 18 0"/>`)
	icProjLayers     = parseIcon(`<polygon points="12 2 2 7 12 12 22 7 12 2"/><polyline points="2 17 12 22 22 17"/><polyline points="2 12 12 17 22 12"/>`)
	icProjBox        = parseIcon(`<path d="M21 8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16Z"/><polyline points="3.27 6.96 12 12.01 20.73 6.96"/><line x1="12" y1="22.08" x2="12" y2="12"/>`)
	icProjRocket     = parseIcon(`<path d="M4.5 16.5c-1.5 1.26-2 5-2 5s3.74-.5 5-2c.71-.84.7-2.13-.09-2.91a2.18 2.18 0 0 0-2.91-.09z"/><path d="m12 15-3-3a22 22 0 0 1 2-3.95A12.88 12.88 0 0 1 22 2c0 2.72-.78 7.5-6 11a22.35 22.35 0 0 1-4 2z"/><path d="M9 12H4s.55-3.03 2-4c1.62-1.08 5 0 5 0"/><path d="M12 15v5s3.03-.55 4-2c1.08-1.62 0-5 0-5"/>`)
	icProjSparkles   = parseIcon(`<path d="m12 3-1.9 5.8a2 2 0 0 1-1.3 1.3L3 12l5.8 1.9a2 2 0 0 1 1.3 1.3L12 21l1.9-5.8a2 2 0 0 1 1.3-1.3L21 12l-5.8-1.9a2 2 0 0 1-1.3-1.3Z"/>`)
	icProjBook       = parseIcon(`<path d="M4 19.5v-15A2.5 2.5 0 0 1 6.5 2H20v20H6.5a2.5 2.5 0 0 1 0-5H20"/>`)
	icProjSmartphone = parseIcon(`<rect x="5" y="2" width="14" height="20" rx="2"/><line x1="12" y1="18" x2="12.01" y2="18"/>`)
	icProjFlask      = parseIcon(`<path d="M10 2v7.31"/><path d="M14 9.3V1.99"/><path d="M8.5 2h7"/><path d="M14 9.3a6.5 6.5 0 1 1-4 0"/>`)
	icProjWrench     = parseIcon(`<path d="M14.7 6.3a1 1 0 0 0 0 1.4l1.6 1.6a1 1 0 0 0 1.4 0l3.77-3.77a6 6 0 0 1-7.94 7.94l-6.91 6.91a2.12 2.12 0 0 1-3-3l6.91-6.91a6 6 0 0 1 7.94-7.94l-3.76 3.76z"/>`)
	icProjCloud      = parseIcon(`<path d="M17.5 19H9a7 7 0 1 1 6.71-9h1.79a4.5 4.5 0 1 1 0 9Z"/>`)
	icProjCompass    = parseIcon(`<circle cx="12" cy="12" r="10"/><polygon points="16.24 7.76 14.12 14.12 7.76 16.24 9.88 9.88 16.24 7.76"/>`)
	icProjHeart      = parseIcon(`<path d="M19 14c1.49-1.46 3-3.21 3-5.5A5.5 5.5 0 0 0 16.5 3c-1.76 0-3 .5-4.5 2-1.5-1.5-2.74-2-4.5-2A5.5 5.5 0 0 0 2 8.5c0 2.3 1.5 4.05 3 5.5l7 7Z"/>`)
	icProjPalette    = parseIcon(`<circle cx="13.5" cy="6.5" r=".5" fill="currentColor"/><circle cx="17.5" cy="10.5" r=".5" fill="currentColor"/><circle cx="8.5" cy="7.5" r=".5" fill="currentColor"/><circle cx="6.5" cy="12.5" r=".5" fill="currentColor"/><path d="M12 2C6.5 2 2 6.5 2 12s4.5 10 10 10c.93 0 1.65-.75 1.65-1.69 0-.43-.18-.83-.44-1.12-.29-.29-.44-.65-.44-1.13a1.64 1.64 0 0 1 1.67-1.67h2c3.05 0 5.55-2.5 5.55-5.55C21.97 6.01 17.46 2 12 2Z"/>`)
)

var projectGlyphPresets = [...]projectGlyphPreset{
	{key: "code", svg: icProjCode},
	{key: "terminal", svg: icTerminal},
	{key: "folder", svg: icFolder},
	{key: "globe", svg: icGlobe},
	{key: "database", svg: icProjDatabase},
	{key: "cpu", svg: icCpu},
	{key: "layers", svg: icProjLayers},
	{key: "box", svg: icProjBox},
	{key: "rocket", svg: icProjRocket},
	{key: "sparkles", svg: icProjSparkles},
	{key: "bolt", svg: icBolt},
	{key: "book", svg: icProjBook},
	{key: "shield", svg: icShield},
	{key: "smartphone", svg: icProjSmartphone},
	{key: "laptop", svg: icLaptop},
	{key: "flask", svg: icProjFlask},
	{key: "wrench", svg: icProjWrench},
	{key: "cloud", svg: icProjCloud},
	{key: "compass", svg: icProjCompass},
	{key: "heart", svg: icProjHeart},
}

var projectEmojiPresets = [...]string{
	"🐟", "🚀", "⚡", "🔥", "📦", "🛠️",
	"🧠", "🌐", "📱", "💻", "🎨", "📚",
	"🔒", "🧪", "🌊", "🦊", "🐙", "🦀",
	"🐹", "🐍", "🐳", "🌱", "⭐", "🎯",
}

var (
	projChangeIcon      = [2]string{"更改图标", "Change icon"}
	projIconDialogTitle = [2]string{"项目图标", "Project icon"}
	projIconTabInitial  = [2]string{"首字母", "Initial"}
	projIconTabVector   = [2]string{"图标", "Icon"}
	projIconTabEmoji    = [2]string{"表情", "Emoji"}
	projIconTabImage    = [2]string{"图片", "Image"}
	projIconCustomEmoji = [2]string{"输入任意表情", "Enter any emoji"}
	projIconPickImage   = [2]string{"选择图片…", "Choose image…"}
	projIconReset       = [2]string{"恢复默认", "Reset"}
	projIconImageFailed = [2]string{"无法读取该图片", "Could not read image"}
)

type parsedProjectIcon struct {
	kind     string // "", "color", "icon", "emoji", "image"
	colorKey string
	value    string // glyph key, emoji text, or data URI
}

func parseProjectIcon(raw string) parsedProjectIcon {
	raw = strings.TrimSpace(raw)
	switch {
	case raw == "":
		return parsedProjectIcon{}
	case strings.HasPrefix(raw, "color:"):
		return parsedProjectIcon{kind: "color", colorKey: strings.TrimPrefix(raw, "color:")}
	case strings.HasPrefix(raw, "icon:"):
		c, v, ok := strings.Cut(strings.TrimPrefix(raw, "icon:"), ":")
		if ok && v != "" {
			return parsedProjectIcon{kind: "icon", colorKey: c, value: v}
		}
	case strings.HasPrefix(raw, "emoji:"):
		c, v, ok := strings.Cut(strings.TrimPrefix(raw, "emoji:"), ":")
		if ok && strings.TrimSpace(v) != "" {
			return parsedProjectIcon{kind: "emoji", colorKey: c, value: strings.TrimSpace(v)}
		}
	case strings.HasPrefix(raw, "data:image/png;base64,"):
		return parsedProjectIcon{kind: "image", value: raw}
	}
	return parsedProjectIcon{}
}

func projectDefaultColorPreset(ws client.Workspace) projectColorPreset {
	key := ws.RootPath
	if key == "" {
		key = ws.ID
	}
	if key == "" {
		key = ws.Name
	}
	n := 0
	for i := 0; i < len(key); i++ {
		n = (n*31 + int(key[i])) % 9973
	}
	return projectColorPresets[n%len(projectColorPresets)]
}

func projectColorByKey(key string, fallback projectColorPreset) projectColorPreset {
	for _, p := range projectColorPresets {
		if p.key == key {
			return p
		}
	}
	return fallback
}

func projectGlyphByKey(key string) *myui.SVG {
	for _, p := range projectGlyphPresets {
		if p.key == key {
			return p.svg
		}
	}
	return nil
}

func projectTileInitial(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "?"
	}
	r, _ := utf8.DecodeRuneInString(trimmed)
	return string(unicode.ToUpper(r))
}

const (
	projectIconCacheCap      = 64
	maxProjectIconUploadSize = 10 << 20 // 10 MiB
	maxProjectIconUploadPix  = 4096 * 4096
)

type projectIconCacheEntry struct {
	key [sha256.Size]byte
	bm  *myui.Bitmap
}

var projectIconCache = struct {
	mu    sync.Mutex
	order *list.List
	items map[[sha256.Size]byte]*list.Element
}{
	order: list.New(),
	items: make(map[[sha256.Size]byte]*list.Element),
}

func projectIconBitmap(dataURI string) *myui.Bitmap {
	const prefix = "data:image/png;base64,"
	if len(dataURI) > protocol.MaxWorkspaceIconBytes || !strings.HasPrefix(dataURI, prefix) {
		return nil
	}
	sum := sha256.Sum256([]byte(dataURI))
	projectIconCache.mu.Lock()
	if el, ok := projectIconCache.items[sum]; ok {
		projectIconCache.order.MoveToFront(el)
		bm := el.Value.(*projectIconCacheEntry).bm
		projectIconCache.mu.Unlock()
		return bm
	}
	projectIconCache.mu.Unlock()

	img := protocol.DecodeWorkspaceIconPNG(dataURI)
	if img == nil {
		return nil
	}
	bm := myui.NewBitmap(img)

	projectIconCache.mu.Lock()
	defer projectIconCache.mu.Unlock()
	if el, ok := projectIconCache.items[sum]; ok {
		bm.ReleasePixels()
		projectIconCache.order.MoveToFront(el)
		return el.Value.(*projectIconCacheEntry).bm
	}
	el := projectIconCache.order.PushFront(&projectIconCacheEntry{key: sum, bm: bm})
	projectIconCache.items[sum] = el
	for projectIconCache.order.Len() > projectIconCacheCap {
		back := projectIconCache.order.Back()
		if back == nil {
			break
		}
		evicted := projectIconCache.order.Remove(back).(*projectIconCacheEntry)
		delete(projectIconCache.items, evicted.key)
		evicted.bm.ReleasePixels()
	}
	return bm
}

// projectTile renders a workspace's configured icon (custom image, emoji, preset
// vector glyph, or colored initial) scaled cleanly for sidebar (16px), settings (28px),
// and picker preview (40px).
func projectTile(ws client.Workspace, size float32) {
	rad := max(4, min(11, size*0.28))
	defColor := projectDefaultColorPreset(ws)
	spec := parseProjectIcon(ws.Icon)

	switch spec.kind {
	case "image":
		if bm := projectIconBitmap(spec.value); bm != nil {
			myui.Box().Style(
				s.Width(size), s.Height(size), s.Radius(rad),
				s.Overflow(s.Clip), s.NoShrink(true),
				s.Background(colSurfaceSubtle),
			).Children(func() {
				myui.Image(bm).Fit(myui.Cover).Style(s.Width(size), s.Height(size), s.Radius(rad))
			})
			return
		}
	case "emoji":
		col := projectColorByKey(spec.colorKey, defColor)
		fontSz := max(10, size*0.60)
		myui.Row().Style(
			s.Width(size), s.Height(size), s.Radius(rad),
			s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			s.Background(col.tint),
		).Children(func() {
			myui.Text(spec.value).Style(s.FontSize(fontSz), s.NoWrap(true))
		})
		return
	case "icon":
		if svg := projectGlyphByKey(spec.value); svg != nil {
			col := projectColorByKey(spec.colorKey, defColor)
			glyphSz := max(10, size*0.56)
			myui.Row().Style(
				s.Width(size), s.Height(size), s.Radius(rad),
				s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				s.Background(col.tint), s.BorderWidth(1), s.BorderColor(col.border),
			).Children(func() {
				glyph(svg, glyphSz, col.ink)
			})
			return
		}
	}

	col := projectColorByKey(spec.colorKey, defColor)
	fontSz := max(9, size*0.54)
	myui.Row().Style(
		s.Width(size), s.Height(size), s.Radius(rad),
		s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		s.Background(col.tint), s.BorderWidth(1), s.BorderColor(col.border),
	).Children(func() {
		myui.Text(projectTileInitial(ws.Name)).Style(
			s.FontSize(fontSz), s.FontWeight(s.Semibold), s.TextColor(col.ink), s.NoWrap(true),
		)
	})
}

// encodeProjectIconImage reads an image file, center-crops to square, scales to
// 64x64 RGBA, and returns a compact PNG data URI suitable for workspace.update.
func encodeProjectIconImage(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if info.IsDir() || info.Size() <= 0 || info.Size() > maxProjectIconUploadSize {
		return "", fmt.Errorf("image file size out of bounds")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxProjectIconUploadSize+1))
	if err != nil {
		return "", err
	}
	if int64(len(raw)) > maxProjectIconUploadSize {
		return "", fmt.Errorf("image file too large")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > maxProjectIconUploadPix {
		return "", fmt.Errorf("image dimensions out of bounds")
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if sw <= 0 || sh <= 0 {
		return "", fmt.Errorf("empty image")
	}
	side := min(sw, sh)
	ox := sb.Min.X + (sw-side)/2
	oy := sb.Min.Y + (sh-side)/2

	const dstSize = 64
	// src.At().RGBA() returns alpha-premultiplied 16-bit channels; store into image.RGBA
	// (premultiplied) so png.Encoder un-premultiplies semi-transparent pixels accurately.
	dst := image.NewRGBA(image.Rect(0, 0, dstSize, dstSize))
	for y := 0; y < dstSize; y++ {
		sy := float64(oy) + (float64(y)+0.5)*float64(side)/float64(dstSize) - 0.5
		y0 := int(sy)
		if y0 < oy {
			y0 = oy
		}
		y1 := min(y0+1, oy+side-1)
		wy := sy - float64(y0)
		if wy < 0 {
			wy = 0
		}
		for x := 0; x < dstSize; x++ {
			sx := float64(ox) + (float64(x)+0.5)*float64(side)/float64(dstSize) - 0.5
			x0 := int(sx)
			if x0 < ox {
				x0 = ox
			}
			x1 := min(x0+1, ox+side-1)
			wx := sx - float64(x0)
			if wx < 0 {
				wx = 0
			}
			r00, g00, b00, a00 := src.At(x0, y0).RGBA()
			r10, g10, b10, a10 := src.At(x1, y0).RGBA()
			r01, g01, b01, a01 := src.At(x0, y1).RGBA()
			r11, g11, b11, a11 := src.At(x1, y1).RGBA()

			blend := func(c00, c10, c01, c11 uint32) uint8 {
				top := float64(c00)*(1-wx) + float64(c10)*wx
				bot := float64(c01)*(1-wx) + float64(c11)*wx
				v := (top*(1-wy) + bot*wy) / 257.0
				if v < 0 {
					return 0
				}
				if v > 255 {
					return 255
				}
				return uint8(v + 0.5)
			}
			i := dst.PixOffset(x, y)
			dst.Pix[i+0] = blend(r00, r10, r01, r11)
			dst.Pix[i+1] = blend(g00, g10, g01, g11)
			dst.Pix[i+2] = blend(b00, b10, b01, b11)
			dst.Pix[i+3] = blend(a00, a10, a01, a11)
		}
	}

	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, dst); err != nil {
		return "", err
	}
	uri := "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
	if !protocol.ValidWorkspaceIcon(uri) {
		return "", fmt.Errorf("image exceeds size limit")
	}
	return uri, nil
}

func (a *App) openProjectIconPicker(hostID string, ws client.Workspace) {
	a.iconPickingProject.Set(projectIconTarget{
		HostID:      hostID,
		WorkspaceID: ws.ID,
		Name:        ws.Name,
		RootPath:    ws.RootPath,
		Icon:        ws.Icon,
	})
}

func (a *App) projectIconDialog() {
	myui.DialogFor(a.iconPickingProject, func(target projectIconTarget, panel myui.Element) {
		wsBase := client.Workspace{
			ID:       target.WorkspaceID,
			HostID:   target.HostID,
			Name:     target.Name,
			RootPath: target.RootPath,
			Icon:     target.Icon,
		}
		defColor := projectDefaultColorPreset(wsBase).key
		initialSpec := parseProjectIcon(target.Icon)

		initMode := 0
		initColor := defColor
		initGlyph := "code"
		initEmoji := ""
		initImage := ""
		if initialSpec.colorKey != "" {
			initColor = initialSpec.colorKey
		}
		switch initialSpec.kind {
		case "icon":
			initMode = 1
			initGlyph = initialSpec.value
		case "emoji":
			initMode = 2
			initEmoji = initialSpec.value
		case "image":
			initMode = 3
			initImage = initialSpec.value
		}

		modeSig := myui.NewSignal(initMode)
		colorSig := myui.NewSignal(initColor)
		glyphSig := myui.NewSignal(initGlyph)
		emojiSig := myui.NewSignal(initEmoji)
		imageSig := myui.NewSignal(initImage)
		busySig := myui.NewSignal(false)

		buildDraftIcon := func() string {
			c := colorSig.Get()
			switch modeSig.Get() {
			case 1:
				return "icon:" + c + ":" + glyphSig.Get()
			case 2:
				em := strings.TrimSpace(emojiSig.Get())
				if em == "" {
					if c == defColor {
						return ""
					}
					return "color:" + c
				}
				return "emoji:" + c + ":" + em
			case 3:
				return imageSig.Get()
			default:
				if c == defColor {
					return ""
				}
				return "color:" + c
			}
		}

		buildDraftIconPeek := func() string {
			c := colorSig.Peek()
			switch modeSig.Peek() {
			case 1:
				return "icon:" + c + ":" + glyphSig.Peek()
			case 2:
				em := strings.TrimSpace(emojiSig.Peek())
				if em == "" {
					if c == defColor {
						return ""
					}
					return "color:" + c
				}
				return "emoji:" + c + ":" + em
			case 3:
				return imageSig.Peek()
			default:
				if c == defColor {
					return ""
				}
				return "color:" + c
			}
		}

		mounted := true
		myui.OnCleanup(func() { mounted = false })

		closeDialog := func() {
			if !busySig.Peek() && a.iconPickingProject.Peek() == target {
				a.iconPickingProject.Set(projectIconTarget{})
			}
		}

		saveIcon := func(icon string) {
			if busySig.Peek() || !protocol.ValidWorkspaceIcon(icon) {
				return
			}
			if icon == target.Icon {
				if a.iconPickingProject.Peek() == target {
					a.iconPickingProject.Set(projectIconTarget{})
				}
				return
			}
			busySig.Set(true)
			a.setWorkspaceIcon(target.HostID, target.WorkspaceID, icon, func(err error) {
				if mounted {
					busySig.Set(false)
				}
				if mounted && err == nil && a.iconPickingProject.Peek() == target {
					a.iconPickingProject.Set(projectIconTarget{})
				}
			})
		}

		styleDialogPanel(panel, 368, func() string { return projIconDialogTitle[a.lang.Get()] })
		// Header with live preview tile
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10), s.Grow(1), s.MinWidth(0)).Children(func() {
				myui.Dynamic(func() {
					preview := wsBase
					preview.Icon = buildDraftIcon()
					projectTile(preview, 36)
				})
				myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
					dialogTitle(func() string { return projIconDialogTitle[a.lang.Get()] })
					myui.Text(target.Name).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.MaxLines(1))
				})
			})
			iconBtn(icClose, func() string { return a.str().CloseHint }, closeDialog)
		})

		// Mode selector tabs
		myui.Dynamic(func() {
			lang := a.lang.Get()
			curMode := modeSig.Get()
			tabs := []struct {
				id    int
				label string
			}{
				{0, projIconTabInitial[lang]},
				{1, projIconTabVector[lang]},
				{2, projIconTabEmoji[lang]},
			}
			if a.pickFiles != nil || imageSig.Get() != "" {
				tabs = append(tabs, struct {
					id    int
					label string
				}{3, projIconTabImage[lang]})
			}
			segmentedTrack(true, func() {
				for _, tab := range tabs {
					tab := tab
					segmentedChoice(tab.label, curMode == tab.id, true, func() {
						modeSig.Set(tab.id)
					})
				}
			})
		})

		// Color swatch row (for Initial / Icon / Emoji modes)
		myui.Show(func() bool { return modeSig.Get() != 3 }, func() {
			myui.Dynamic(func() {
				curColor := colorSig.Get()
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Width(s.Fill),
				).Children(func() {
					for _, preset := range projectColorPresets {
						preset := preset
						selected := curColor == preset.key
						ringCol := s.Transparent
						if selected {
							ringCol = s.Palette.Text
						}
						sw := myui.Row().Style(
							s.Width(24), s.Height(24), s.Radius(12),
							s.Align(s.Center), s.Justify(s.Center),
							s.BorderWidth(1.5), s.BorderColor(ringCol),
							s.Hover(s.Opacity(0.85)), s.Pressed(s.Opacity(0.72)), s.Cursor(s.CursorPointer),
						).Focusable().Role(myui.RoleButton).Label("Color " + preset.key).OnClick(func() {
							colorSig.Set(preset.key)
						})
						sw.Children(func() {
							myui.Box().Style(s.Width(17), s.Height(17), s.Radius(8.5), s.Background(preset.solid))
						})
					}
				})
			})
		})

		// Tab-specific picker body
		myui.DynamicOn(func() int { return modeSig.Get() }, func(mode int) {
			switch mode {
			case 1:
				// Vector icon grid (5 columns x 4 rows)
				myui.Dynamic(func() {
					cur := glyphSig.Get()
					myui.Column().Style(s.Gap(6), s.Width(s.Fill)).Children(func() {
						const cols = 5
						for r := 0; r < len(projectGlyphPresets); r += cols {
							myui.Row().Style(s.Direction(s.Horizontal), s.Gap(6), s.Width(s.Fill)).Children(func() {
								for c := 0; c < cols && r+c < len(projectGlyphPresets); c++ {
									p := projectGlyphPresets[r+c]
									active := cur == p.key
									bg := colSurfaceSubtle
									border := colHairline
									ink := colTextSecondary
									if active {
										bg = colRowSelected
										border = colHairlineFirm
										ink = s.Palette.Text
									}
									btn := myui.Row().Style(
										s.Grow(1), s.Height(36), s.Radius(rheaRadiusControl),
										s.Align(s.Center), s.Justify(s.Center),
										s.Background(bg), s.BorderWidth(1), s.BorderColor(border),
										s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer),
									).Focusable().Role(myui.RoleButton).Label("Icon " + p.key).OnClick(func() {
										glyphSig.Set(p.key)
									})
									btn.Children(func() {
										glyph(p.svg, 16, ink)
									})
								}
							})
						}
					})
				})

			case 2:
				// Emoji input + curated grid (6 columns x 4 rows)
				emojiErr := func() string {
					cur := strings.TrimSpace(emojiSig.Get())
					if cur == "" {
						return ""
					}
					if !protocol.ValidWorkspaceIcon(buildDraftIcon()) {
						return [2]string{"请输入单个有效表情符号", "Enter a single valid emoji"}[a.lang.Get()]
					}
					return ""
				}
				myui.Column().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
					inp := myui.TextInput(emojiSig).Placeholder(func() string {
						return projIconCustomEmoji[a.lang.Get()]
					})
					emojiEl := bindFieldInvalid(
						inp.Label(func() string { return projIconCustomEmoji[a.lang.Get()] }).Style(
							s.Width(s.Fill), formField(), s.FontSize(13.5),
						),
						func() bool { return emojiErr() != "" },
					)
					myui.Show(func() bool { return emojiErr() != "" }, func() {
						bindFieldError(formErrorText(emojiErr), emojiEl)
					})
					myui.Dynamic(func() {
						cur := strings.TrimSpace(emojiSig.Get())
						myui.Column().Style(s.Gap(5), s.Width(s.Fill)).Children(func() {
							const cols = 6
							for r := 0; r < len(projectEmojiPresets); r += cols {
								myui.Row().Style(s.Direction(s.Horizontal), s.Gap(5), s.Width(s.Fill)).Children(func() {
									for c := 0; c < cols && r+c < len(projectEmojiPresets); c++ {
										em := projectEmojiPresets[r+c]
										active := cur == em
										bg := colSurfaceSubtle
										border := colHairline
										if active {
											bg = colRowSelected
											border = colHairlineFirm
										}
										btn := myui.Row().Style(
											s.Grow(1), s.Height(34), s.Radius(rheaRadiusControl),
											s.Align(s.Center), s.Justify(s.Center),
											s.Background(bg), s.BorderWidth(1), s.BorderColor(border),
											s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer),
										).Focusable().Role(myui.RoleButton).Label("Emoji " + em).OnClick(func() {
											emojiSig.Set(em)
										})
										btn.Children(func() {
											myui.Text(em).Style(s.FontSize(17), s.NoWrap(true))
										})
									}
								})
							}
						})
					})
				})

			case 3:
				// Custom image picker
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
					s.Width(s.Fill), s.Padding(16, 12), s.Radius(rheaRadiusField),
					s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
				).Children(func() {
					pickLabel := projIconPickImage[a.lang.Peek()]
					btn, _ := buttonBase(buttonSecondary, pickLabel, pickerDimension(32, 44), func() {
						if a.pickFiles == nil {
							return
						}
						picker := a.pickFiles
						go func() {
							paths, err := picker()
							if err != nil || len(paths) == 0 {
								return
							}
							uri, encErr := encodeProjectIconImage(paths[0])
							post := func() {
								if !mounted {
									return
								}
								if encErr != nil {
									a.notifyToast(projIconImageFailed[a.lang.Peek()], "error")
									return
								}
								imageSig.Set(uri)
							}
							a.postUI(post)
						}()
					})
					btn.Disabled(a.pickFiles == nil).Children(func() {
						myui.Text(func() string { return projIconPickImage[a.lang.Get()] }).Style(s.FontSize(12.5), s.FontWeight(s.Medium))
					})
				})
			}
		})

		// Footer: Reset on left, Cancel + Save on right
		myui.Dynamic(func() {
			lang := a.lang.Get()
			cp := a.str()
			busy := busySig.Get()
			draft := buildDraftIcon()
			canSave := !busy && protocol.ValidWorkspaceIcon(draft) && (modeSig.Get() != 3 || draft != "")
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Width(s.Fill), s.Wrap(true), s.Gap(8)).Children(func() {
				if target.Icon != "" || draft != "" {
					formAction(projIconReset[lang], false, func() { saveIcon("") }).Disabled(busy)
				} else {
					myui.Box()
				}
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
					formAction(cp.Cancel, false, closeDialog)
					formAction(cp.Save, true, func() {
						saveIcon(buildDraftIconPeek())
					}).Disabled(!canSave)
				})
			})
		})
	})
}
