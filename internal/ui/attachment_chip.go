package ui

import (
	"path"
	"strings"

	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

// attachmentKind is what a file is, for the attachment chips. Zeron colours one of
// hundreds of per-type icons; a category glyph with a label carries the same information.
type attachmentKind struct {
	icon  *myui.SVG
	label [2]string // zh, en; both empty when the type is unknown
}

var (
	kindImage       = attachmentKind{icImage, [2]string{"图片", "Image"}}
	kindPDF         = attachmentKind{icFileText, [2]string{"PDF", "PDF"}}
	kindDocument    = attachmentKind{icFileText, [2]string{"文档", "Document"}}
	kindSpreadsheet = attachmentKind{icTable, [2]string{"表格", "Spreadsheet"}}
	kindSlides      = attachmentKind{icPresentation, [2]string{"演示文稿", "Presentation"}}
	kindArchive     = attachmentKind{icFileArchive, [2]string{"压缩包", "Archive"}}
	kindAudio       = attachmentKind{icMusic, [2]string{"音频", "Audio"}}
	kindVideo       = attachmentKind{icVideo, [2]string{"视频", "Video"}}
	kindText        = attachmentKind{icFileText, [2]string{"文本", "Text"}}
	kindConfig      = attachmentKind{icFile, [2]string{"配置文件", "Config"}}
	kindCode        = attachmentKind{icCode, [2]string{"源代码", "Source code"}}
	kindFile        = attachmentKind{icon: icFile}
)

var attachmentKinds = func() map[string]attachmentKind {
	groups := []struct {
		kind attachmentKind
		exts []string
	}{
		{kindImage, []string{"png", "jpg", "jpeg", "gif", "webp", "svg", "bmp", "heic", "heif", "avif"}},
		{kindPDF, []string{"pdf"}},
		{kindDocument, []string{"doc", "docx", "rtf", "odt", "pages"}},
		{kindSpreadsheet, []string{"xls", "xlsx", "numbers", "csv", "tsv"}},
		{kindSlides, []string{"ppt", "pptx", "key"}},
		{kindArchive, []string{"zip", "tar", "gz", "tgz", "7z", "rar", "bz2", "xz"}},
		{kindAudio, []string{"mp3", "wav", "m4a", "aac", "flac", "ogg"}},
		{kindVideo, []string{"mp4", "mov", "mkv", "avi", "webm"}},
		{kindText, []string{"txt", "md", "markdown", "log"}},
		{kindConfig, []string{"json", "yaml", "yml", "toml", "ini", "cfg", "conf", "plist", "xml"}},
		{kindCode, []string{"go", "rs", "py", "js", "ts", "tsx", "jsx", "java", "kt", "swift", "c", "h", "cpp", "hpp", "cs", "rb", "php", "sh", "css", "html", "sql"}},
	}
	m := make(map[string]attachmentKind)
	for _, g := range groups {
		for _, ext := range g.exts {
			m[ext] = g.kind
		}
	}
	return m
}()

func attachmentKindFor(name string) attachmentKind {
	kind, ok := attachmentKinds[strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))]
	if !ok {
		return kindFile
	}
	return kind
}

// chipLayout takes Zeron's two sizes: a 56pt card under a message with a 36pt icon
// tile, and a 40pt row in the composer.
type chipLayout struct {
	height, maxWidth, padL, padR, gap, tile float32
	meta                                    bool
}

var (
	chipTranscript = chipLayout{height: 56, maxWidth: 260, padL: 12, padR: 16, gap: 12, tile: 36, meta: true}
	chipComposer   = chipLayout{height: 40, maxWidth: 214, padL: 10, padR: 4, gap: 8, meta: true}
)

// attachmentChip shows a file the way Zeron does: its kind glyph, its name, and its
// kind as a second line. The composer adds a remove action inside the chip.
func attachmentChip(name string, l chipLayout, lang Lang, remove func()) myui.Element {
	kind := attachmentKindFor(name)
	el := myui.Row().Style(s.NoShrink(true), s.Height(l.height), s.MaxWidth(l.maxWidth), s.MinWidth(0), s.Radius(rheaRadiusField), s.Background(colUserBubble), s.BorderWidth(1), s.BorderColor(colHairline), s.Padding(0, l.padR, 0, l.padL), s.Gap(l.gap), s.Align(s.Center)).Tooltip(name)
	el.Children(func() {
		if l.tile > 0 {
			myui.Row().Style(s.Width(l.tile), s.Height(l.tile), s.Radius(rheaRadiusControl-2), s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
				glyph(kind.icon, 18, colTextSecondary)
			})
		} else {
			glyph(kind.icon, 18, colTextSecondary)
		}
		myui.Column().Style(s.MinWidth(0), s.Grow(1)).Children(func() {
			myui.Text(name).Style(s.FontSize(13), s.FontWeight(s.Medium), s.MaxLines(1), s.MinWidth(0))
			if l.meta && kind.label[lang] != "" {
				myui.Text(kind.label[lang]).Style(s.FontSize(11), s.TextColor(colTextTertiary), s.MaxLines(1), s.MinWidth(0))
			}
		})
		if remove != nil {
			iconBtn(icClose, [2]string{"移除 ", "Remove "}[lang]+name, remove).Tooltip([2]string{"移除", "Remove"}[lang])
		}
	})
	return el
}
