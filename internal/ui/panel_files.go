package ui

import (
	"context"
	"path"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type panelFilesState struct {
	curDir      *myui.Signal[string]
	entries     *myui.Signal[[]protocol.Change]
	selected    *myui.Signal[string]
	fileContent *myui.Signal[string]
	loadingDir  *myui.Signal[bool]
	loadingFile *myui.Signal[bool]
	dirErr      *myui.Signal[string]
	fileErr     *myui.Signal[string]
	dirSeq      uint64
	fileSeq     uint64
	loadedOnce  bool
}

func newPanelFilesState() *panelFilesState {
	return &panelFilesState{
		curDir:      myui.NewSignal(""),
		entries:     myui.NewSignalFunc([]protocol.Change(nil), nil),
		selected:    myui.NewSignal(""),
		fileContent: myui.NewSignal(""),
		loadingDir:  myui.NewSignal(false),
		loadingFile: myui.NewSignal(false),
		dirErr:      myui.NewSignal(""),
		fileErr:     myui.NewSignal(""),
	}
}

func (p *workspacePanel) filesView() {
	if p.workspace == "" {
		panelEmptyCenter(icFolder, stringsFor(p.panelTarget.lang).NoProject)
		return
	}
	fs := p.state.files

	loadDir := func(dir string) {
		fs.dirSeq++
		seq := fs.dirSeq
		fs.curDir.Set(dir)
		fs.loadingDir.Set(true)
		fs.dirErr.Set("")
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			r, err := p.client.(repositoryClient).Repository(ctx, p.host, protocol.RepositoryRequest{
				WorkspaceID: p.workspace,
				Checkout:    p.dir,
				Action:      "files",
				Path:        dir,
			})
			p.postUI(func() {
				if seq != fs.dirSeq {
					return
				}
				fs.loadingDir.Set(false)
				if err != nil {
					fs.dirErr.Set(err.Error())
					fs.entries.Set(nil)
					return
				}
				fs.entries.Set(r.Changes)
			})
		}()
	}

	loadFile := func(rel string) {
		fs.fileSeq++
		seq := fs.fileSeq
		fs.selected.Set(rel)
		fs.loadingFile.Set(true)
		fs.fileErr.Set("")
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			r, err := p.client.(repositoryClient).Repository(ctx, p.host, protocol.RepositoryRequest{
				WorkspaceID: p.workspace,
				Checkout:    p.dir,
				Action:      "read",
				Path:        rel,
			})
			p.postUI(func() {
				if seq != fs.fileSeq {
					return
				}
				fs.loadingFile.Set(false)
				if err != nil {
					fs.fileErr.Set(err.Error())
					fs.fileContent.Set("")
					return
				}
				fs.fileContent.Set(r.After)
			})
		}()
	}

	if !fs.loadedOnce {
		fs.loadedOnce = true
		loadDir(fs.curDir.Peek())
	}

	renderBreadcrumb := func() {
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.Height(36), s.Padding(0, 8), s.Gap(6), s.NoShrink(true),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
			s.Overflow(s.Clip),
		).Children(func() {
			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2),
				s.Grow(1), s.MinWidth(0), s.Overflow(s.Clip),
			).Children(func() {
				myui.Dynamic(func() {
					cur := fs.curDir.Get()
					crumbBtn := func(label, target string, active, shrinkable bool) {
						col := colTextSecondary
						w := s.Regular
						if active {
							col = s.Palette.Text
							w = s.Medium
						}
						btn := myui.Row().Style(
							s.Padding(3, 5), s.Radius(5), s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
							s.Cursor(s.CursorPointer),
							s.When(shrinkable, s.MinWidth(0), s.Shrink(1), s.Overflow(s.Clip)),
							s.When(!shrinkable, s.NoShrink(true)),
						).Role(myui.RoleButton).Label(label).OnClick(func() {
							loadDir(target)
						})
						btn.Children(func() {
							myui.Text(label).Style(
								s.FontSize(12), s.FontWeight(w), s.TextColor(col),
								s.MaxLines(1), s.When(shrinkable, s.MinWidth(0)),
							)
						})
					}
					crumbBtn(p.project, "", cur == "", cur == "")
					if cur != "" {
						parts := strings.Split(cur, "/")
						if len(parts) > 2 {
							parent := path.Dir(cur)
							if parent == "." {
								parent = ""
							}
							myui.Text("/").Style(s.FontSize(11), s.TextColor(colTextTertiary), s.NoShrink(true))
							crumbBtn("…", parent, false, false)
							myui.Text("/").Style(s.FontSize(11), s.TextColor(colTextTertiary), s.NoShrink(true))
							crumbBtn(parts[len(parts)-1], cur, true, true)
						} else {
							acc := ""
							for i, part := range parts {
								if acc == "" {
									acc = part
								} else {
									acc += "/" + part
								}
								myui.Text("/").Style(s.FontSize(11), s.TextColor(colTextTertiary), s.NoShrink(true))
								crumbBtn(part, acc, i == len(parts)-1, i == len(parts)-1)
							}
						}
					}
				})
			})
			myui.DynamicOn(fs.loadingDir.Get, func(loading bool) {
				if loading {
					myui.Row().Style(s.Width(28), s.Height(28), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
						glyph(icRefresh, 14, colTextTertiary)
					})
				} else {
					iconBtn(icRefresh, p.tr("刷新", "Refresh"), func() { loadDir(fs.curDir.Peek()) })
				}
			})
		})
	}

	renderList := func() {
		myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			renderBreadcrumb()
			myui.ScrollView().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Children(func() {
				myui.Dynamic(func() {
					if fs.loadingDir.Get() && len(fs.entries.Get()) == 0 {
						panelEmptyCenter(icFolder, p.tr("正在加载…", "Loading…"))
						return
					}
					if errMsg := fs.dirErr.Get(); errMsg != "" {
						panelEmptyCenter(icAlert, errMsg)
						return
					}
					entries := fs.entries.Get()
					cur := fs.curDir.Get()
					sel := fs.selected.Get()
					myui.Column().Style(s.Padding(6), s.Gap(1), s.Width(s.Fill)).Children(func() {
						if cur != "" {
							parent := path.Dir(cur)
							if parent == "." {
								parent = ""
							}
							panelCustomRow(func() { glyph(icArrowLeft, 14, colTextSecondary) }, "..", "", "", func() {
								loadDir(parent)
							})
						}
						if len(entries) == 0 {
							panelEmptyCenter(icFolder, p.tr("空目录", "Empty folder"))
							return
						}
						for _, f := range entries {
							f := f
							full := f.Path
							if cur != "" {
								full = path.Join(cur, f.Path)
							}
							isSel := f.Status != "dir" && full == sel
							bg := s.Transparent
							if isSel {
								bg = colRowSelected
							}
							myui.Row().Style(
								s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(9),
								s.Height(30), s.Padding(0, 8), s.Radius(6),
								s.Background(bg), s.Hover(s.Background(colRowHover)),
								s.Cursor(s.CursorPointer), s.Width(s.Fill),
							).Focusable().Role(myui.RoleButton).Label(f.Path).OnClick(func() {
								if f.Status == "dir" {
									loadDir(full)
								} else {
									loadFile(full)
								}
							}).Children(func() {
								if f.Status == "dir" {
									glyph(icFolder, 14, colBarInk)
								} else {
									glyph(icFile, 14, colTextSecondary)
								}
								myui.Text(f.Path).Style(s.FontSize(12.5), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
								if f.Status == "dir" {
									glyph(icChevRight, 12, colTextTertiary)
								}
							})
						}
					})
				})
			})
		})
	}

	renderPreview := func(showBack bool) {
		myui.Column().Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
			myui.Dynamic(func() {
				sel := fs.selected.Get()
				if sel == "" {
					panelEmptyCenter(icFile, p.tr("选择一个文件以预览", "Select a file to view"))
					return
				}
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
					s.Height(36), s.Padding(0, 8), s.Gap(6), s.NoShrink(true),
					s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
				).Children(func() {
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.Grow(1), s.MinWidth(0)).Children(func() {
						if showBack {
							iconBtn(icArrowLeft, p.tr("返回", "Back"), func() { fs.selected.Set("") })
						}
						glyph(icFile, 14, colTextSecondary)
						myui.Text(sel).Style(s.Font("monospace"), s.FontSize(12), s.FontWeight(s.Medium), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
					})
					copyIconBtn(
						func() string { return p.tr("复制路径", "Copy path") },
						func() string { return p.tr("已复制", "Copied") },
						func() string { return sel },
					)
				})
				if fs.loadingFile.Get() {
					panelEmptyCenter(icFile, p.tr("正在加载…", "Loading…"))
					return
				}
				if errMsg := fs.fileErr.Get(); errMsg != "" {
					panelEmptyCenter(icAlert, errMsg)
					return
				}
				text := fs.fileContent.Get()
				buf := editor.NewBuffer(text)
				buf.SetLanguage(editor.LanguageForText(sel, text))
				editor.View(&editor.State{Buffer: buf, ReadOnly: true}).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0))
			})
		})
	}

	myui.Dynamic(func() {
		if p.isWide() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
				myui.Column().Style(
					s.Width(260), s.NoShrink(true), s.Height(s.Fill), s.Overflow(s.Clip),
					s.BorderWidth(0, 1, 0, 0), s.BorderColor(colHairline),
				).Children(renderList)
				renderPreview(false)
			})
			return
		}
		if fs.selected.Get() != "" {
			renderPreview(true)
			return
		}
		renderList()
	})
}

func panelEmptyCenter(ic *myui.SVG, text string) {
	myui.Column().Style(
		s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center),
		s.Padding(28), s.Gap(8),
	).Children(func() {
		glyph(ic, 22, colTextTertiary)
		myui.Text(text).Style(s.FontSize(12.5), s.TextColor(colTextTertiary), s.TextAlign(s.Center))
	})
}
