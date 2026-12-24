package ui

import (
	"context"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type panelFilesState struct {
	pending     *myui.Signal[fileTarget]
	position    *myui.Signal[editor.Pos]
	curDir      *myui.Signal[string]
	entries     *myui.Signal[[]protocol.Change]
	selected    *myui.Signal[string]
	fileContent *myui.Signal[string]
	loadingDir  *myui.Signal[bool]
	loadingFile *myui.Signal[bool]
	listHidden  *myui.Signal[bool]
	wrap        *myui.Signal[bool]
	preview     *editor.State
	dirErr      *myui.Signal[string]
	fileErr     *myui.Signal[string]
	dirSeq      uint64
	fileSeq     uint64
	loadedOnce  bool
}

func newPanelFilesState() *panelFilesState {
	return &panelFilesState{
		pending:     myui.NewSignal(fileTarget{}),
		position:    myui.NewSignal(editor.Pos{}),
		curDir:      myui.NewSignal(""),
		entries:     myui.NewSignalFunc([]protocol.Change(nil), nil),
		selected:    myui.NewSignal(""),
		fileContent: myui.NewSignal(""),
		loadingDir:  myui.NewSignal(false),
		loadingFile: myui.NewSignal(false),
		listHidden:  myui.NewSignal(false),
		wrap:        myui.NewSignal(false),
		dirErr:      myui.NewSignal(""),
		fileErr:     myui.NewSignal(""),
	}
}

type fileTarget struct {
	rel string
	pos editor.Pos
}

var fileLineSuffix = regexp.MustCompile(`:([0-9]+)(?::([0-9]+))?$`)
var fileLineAnchor = regexp.MustCompile(`^L([0-9]+)(?:C([0-9]+))?(?:-L?[0-9]+)?$`)

func filePosition(match []string) editor.Pos {
	if match == nil {
		return editor.Pos{}
	}
	line, _ := strconv.Atoi(match[1])
	col, _ := strconv.Atoi(match[2])
	return editor.Pos{Line: max(0, line-1), Col: max(0, col-1)}
}

// Paths belong to the Engine host, which can use a different OS than the UI.
func workspaceLinkTarget(raw, root string) fileTarget {
	raw = strings.ReplaceAll(raw, `\`, "/")
	root = strings.TrimRight(strings.ReplaceAll(root, `\`, "/"), "/")
	if len(raw) >= 3 && raw[1:3] == ":/" {
		raw = "/" + raw
	}
	// Strip a line suffix before URL parsing so README.md:42 is not a scheme.
	head, tail, _ := strings.Cut(raw, "#")
	suffix := fileLineSuffix.FindStringSubmatch(head)
	if suffix != nil {
		raw = strings.TrimSuffix(head, suffix[0]) + "#" + tail
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || (u.Scheme != "" && u.Scheme != "file") {
		return fileTarget{}
	}
	if u.Host != "" && (u.Scheme != "file" || !strings.EqualFold(u.Host, "localhost")) {
		return fileTarget{}
	}
	name := u.Path
	if decoded := fileLineSuffix.FindStringSubmatch(name); decoded != nil && suffix == nil {
		suffix = decoded
		name = strings.TrimSuffix(name, decoded[0])
	}
	if anchor := fileLineAnchor.FindStringSubmatch(u.Fragment); anchor != nil {
		suffix = anchor
	}
	if strings.ContainsAny(name, "\\\x00") || strings.HasPrefix(name, "//") || strings.HasSuffix(name, "/") {
		return fileTarget{}
	}
	if u.Scheme == "file" && !path.IsAbs(name) {
		return fileTarget{}
	}
	windows := len(root) >= 2 && root[1] == ':'
	if windows {
		root = "/" + root
	}
	if path.IsAbs(name) {
		prefix := root + "/"
		if len(name) <= len(prefix) {
			return fileTarget{}
		}
		if !strings.HasPrefix(name, prefix) && !(windows && strings.EqualFold(name[:len(prefix)], prefix)) {
			return fileTarget{}
		}
		name = name[len(prefix):]
	}
	name = path.Clean(name)
	if name == "." || name == ".." || strings.HasPrefix(name, "../") || path.IsAbs(name) {
		return fileTarget{}
	}
	return fileTarget{rel: name, pos: filePosition(suffix)}
}

// openWorkspaceFile opens raw, a path in the active conversation's workspace, in the
// Files tab of its panel and reports whether it was one. The host may run another OS
// than the UI, so the path is resolved the way the Files tab reads it.
func (a *App) openWorkspaceFile(raw string) bool {
	a = a.shellApp()
	target := myui.Untrack(a.currentPanelTarget)
	if !target.hasCheckout() {
		return false
	}
	file := workspaceLinkTarget(raw, target.dir)
	if file.rel == "" {
		return false
	}
	st := a.panelSessionFor(target.scopeKey())
	st.files.pending.Set(file)
	st.openFilesTab(target.lang)
	a.showInspector(classifyWidth(a.ctx.Size().Peek().Width))
	return true
}

func (a *App) openMarkdownLink(raw string) {
	raw = strings.TrimSpace(raw)
	if a.openWorkspaceFile(raw) {
		return
	}
	a.openWebLink(raw)
}

func newFilePreview(name, text string, pos editor.Pos) *editor.State {
	buf := editor.NewBuffer(text)
	buf.SetLanguage(editor.LanguageForText(name, text))
	preview := &editor.State{Buffer: buf, ReadOnly: true}
	if pos != (editor.Pos{}) {
		// Link columns count characters, MyGo columns count UTF-8 bytes.
		pos.Line = min(pos.Line, buf.LineCount()-1)
		if pos.Col > 0 {
			line := buf.Line(pos.Line)
			col := pos.Col
			pos.Col = len(line)
			for offset := range line {
				if col == 0 {
					pos.Col = offset
					break
				}
				col--
			}
		}
		preview.GoTo(pos)
	}
	return preview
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
					fs.dirErr.Set(formatClientErr(stringsFor(p.panelTarget.lang), err))
					fs.entries.Set(nil)
					return
				}
				fs.entries.Set(r.Changes)
			})
		}()
	}

	loadFile := func(file fileTarget) {
		rel := file.rel
		fs.position.Set(file.pos)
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
					fs.fileErr.Set(formatClientErr(stringsFor(p.panelTarget.lang), err))
					fs.fileContent.Set("")
					return
				}
				fs.fileContent.Set(r.After)
			})
		}()
	}

	myui.Watch(fs.pending.Get, func(file, _ fileTarget) {
		rel := file.rel
		if rel == "" {
			return
		}
		fs.pending.Set(fileTarget{})
		dir := path.Dir(rel)
		if dir == "." {
			dir = ""
		}
		fs.loadedOnce = true
		loadDir(dir)
		loadFile(file)
	})
	if !fs.loadedOnce {
		myui.OnCleanup(p.ctx.After(0, func() {
			fs.loadedOnce = true
			loadDir(fs.curDir.Peek())
		}))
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
							s.Padding(3, 6), s.Radius(rheaRadiusKeycap), s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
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
			newRefreshButton(p.tr("刷新", "Refresh"), fs.loadingDir, func() { loadDir(fs.curDir.Peek()) })()
		})
	}

	renderList := func() {
		myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			renderBreadcrumb()
			myui.ScrollView().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Children(func() {
				myui.Dynamic(func() {
					if fs.loadingDir.Get() && len(fs.entries.Get()) == 0 {
						panelLoading(p.tr("正在加载…", "Loading…"))
						return
					}
					if errMsg := fs.dirErr.Get(); errMsg != "" {
						panelErrorState(
							p.tr("无法加载目录", "Couldn't load folder"),
							errMsg,
							p.tr("重试", "Retry"),
							fs.loadingDir.Get,
							func() { loadDir(fs.curDir.Peek()) },
						)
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
							myui.Row().Style(
								s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(9),
								s.Height(30), s.Padding(0, 8), s.Radius(rheaRadiusControl),
								selectableRow(isSel), s.Pressed(s.Background(colBarPressed)),
								s.Cursor(s.CursorPointer), s.Width(s.Fill),
							).Focusable().Role(myui.RoleButton).Label(f.Path).OnClick(func() {
								if f.Status == "dir" {
									loadDir(full)
								} else {
									loadFile(fileTarget{rel: full})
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

	refreshFile := newRefreshButton(p.tr("重新加载文件", "Reload file"), fs.loadingFile, func() {
		if rel := fs.selected.Peek(); rel != "" {
			loadFile(fileTarget{rel: rel, pos: fs.position.Peek()})
		}
	})

	renderPreview := func(showBack bool) {
		myui.Column().Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
			myui.Dynamic(func() {
				sel := fs.selected.Get()
				if sel == "" {
					panelEmptyCenter(icFile, p.tr("选择一个文件以预览", "Select a file to view"))
					return
				}
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
					s.Height(36), s.Padding(0, 8), s.Gap(6), s.NoShrink(true),
					s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline),
				).Children(func() {
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.Grow(1), s.MinWidth(0)).Children(func() {
						if showBack {
							iconBtn(icArrowLeft, p.tr("返回", "Back"), func() { fs.selected.Set("") })
						} else {
							listToggle := func() string {
								if fs.listHidden.Get() {
									return p.tr("显示文件列表", "Show file list")
								}
								return p.tr("隐藏文件列表", "Hide file list")
							}
							iconBtn(icPanelLeft, listToggle, func() { fs.listHidden.Update(func(v bool) bool { return !v }) })
						}
						glyph(icFile, 14, colTextSecondary)
						myui.Text(sel).Style(s.Font("monospace"), s.FontSize(12), s.FontWeight(s.Medium), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
					})
					refreshFile()
					// Refresh keeps the open document's place; rebuilding would jump back to the linked line.
					iconBtn(icGitWrap, p.tr("自动换行", "Wrap lines"), func() {
						on := !fs.wrap.Peek()
						fs.wrap.Set(on)
						if fs.preview != nil {
							fs.preview.SoftWrap = on
							fs.preview.Refresh()
						}
					}).Style(s.Dynamic(func() s.Attr { return selectableRow(fs.wrap.Get()) }))
					copyIconBtn(
						func() string { return p.tr("复制路径", "Copy path") },
						func() string { return p.tr("已复制", "Copied") },
						func() string { return sel },
					)
					if p.local && p.revealPath != nil && p.openPath != nil {
						p.fileOpenMenu(sel)
					}
				})
				if fs.loadingFile.Get() {
					panelLoading(p.tr("正在加载…", "Loading…"))
					return
				}
				if errMsg := fs.fileErr.Get(); errMsg != "" {
					panelErrorState(
						p.tr("无法加载文件", "Couldn't load file"),
						errMsg,
						p.tr("重试", "Retry"),
						fs.loadingFile.Get,
						func() { loadFile(fileTarget{rel: sel, pos: fs.position.Peek()}) },
					)
					return
				}
				preview := newFilePreview(sel, fs.fileContent.Get(), fs.position.Get())
				preview.SoftWrap = fs.wrap.Peek()
				fs.preview = preview
				editor.View(preview).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0))
			})
		})
	}

	myui.Dynamic(func() {
		if p.isWide() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
				// The list yields its room to the preview only while a file is open;
				// an empty preview keeps the picker reachable.
				myui.Column().Style(
					s.Width(260), s.NoShrink(true), s.Height(s.Fill), s.Overflow(s.Clip),
					s.BorderWidth(0, 1, 0, 0), s.BorderColor(colHairline),
				).Hidden(func() bool { return fs.listHidden.Get() && fs.selected.Get() != "" }).Children(renderList)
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

// fileOpenMenu hands a local Engine's file to this device's file manager or
// default app; remote files exist on another machine, so it stays local only.
func (p *workspacePanel) fileOpenMenu(file string) {
	abs := filepath.Join(p.dir, filepath.FromSlash(file))
	menuTriggerRow().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
		s.Width(toolbarControl), s.Height(toolbarControl), s.Radius(rheaRadiusControl), s.NoShrink(true),
		s.Hover(s.Background(colBarHover)), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer),
	).Focusable().Role(myui.RoleButton).Label(p.tr("打开", "Open")).
		PopoverMenuButton(func(m *myui.Menu) {
			styleActionMenu(m)
			actionMenu(m, []pickerAction{
				{label: showInFileManagerLabel(p.panelTarget.lang), icon: icFolder, run: func() { p.revealPath(abs) }},
				{label: p.tr("用默认应用打开", "Open with default app"), icon: icExternal, run: func() {
					if err := p.openPath(abs); err != nil {
						p.notifyToast(p.tr("无法打开文件", "Couldn't open the file")+": "+err.Error(), "error")
					}
				}},
			})
		}, myui.PopoverMenuButtonOptions{Placement: myui.Placement{Align: s.End}}).
		Children(func() { glyph(icExternal, 15, colBarInk) })
}

func panelEmptyCenter(ic *myui.SVG, text string) {
	myui.Column().Style(
		s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center),
		s.Padding(28), s.Gap(8),
	).Children(func() {
		emptyMessage(ic, text, "")
	})
}
