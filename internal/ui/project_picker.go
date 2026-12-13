package ui

import (
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

type projectPage struct {
	parent           *projectPage
	title, host, dir string
}

type projectChoice struct {
	section, title, hint string
	icon                 *myui.SVG
	next                 *projectPage
	add                  string
	system               bool
}

type projectListing struct {
	choices []projectChoice
	failed  bool
}

func readProjectFolder(page *projectPage, section string, stop <-chan struct{}) *projectListing {
	entries, err := os.ReadDir(page.dir)
	result := &projectListing{failed: err != nil}
	for _, entry := range entries {
		select {
		case <-stop:
			return nil
		default:
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		path := filepath.Join(page.dir, name)
		if !entry.IsDir() {
			if entry.Type()&os.ModeSymlink == 0 {
				continue
			}
			if info, err := os.Stat(path); err != nil || !info.IsDir() {
				continue
			}
		}
		result.choices = append(result.choices, projectChoice{section: section, title: name, icon: icFolder, add: path, next: &projectPage{page, name, page.host, path}})
	}
	// Probe independent directories concurrently while preserving ReadDir order.
	jobs := make(chan *projectChoice)
	var workers sync.WaitGroup
	for range min(4, len(result.choices)) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for choice := range jobs {
				for _, meta := range []string{".git", ".jj"} {
					if _, err := os.Stat(filepath.Join(choice.add, meta)); err == nil {
						choice.icon = icGitBranch
						break
					}
				}
			}
		}()
	}
	defer workers.Wait()
	defer close(jobs)
	for i := range result.choices {
		select {
		case <-stop:
			return nil
		case jobs <- &result.choices[i]:
		}
	}
	return result
}

func (a *App) renderProjectPickerContent() {
	lang := a.lang.Get()
	cp := a.str()
	root := &projectPage{title: [2]string{"新建项目", "New project"}[lang]}
	start := root
	if h := a.hostByIDPeek(a.pickerHostID.Get()); h.ID != "" && h.ConnState == client.ConnConnected {
		start = &projectPage{root, h.Name, h.ID, ""}
	}
	page := myui.NewSignal(start)
	goTo := func(p *projectPage) { a.paletteQuery.Set(""); page.Set(p) }
	size := myui.Current().Size()
	myui.Watch(func() bool {
		id := page.Get().host
		if id == "" {
			return true
		}
		return slices.ContainsFunc(a.hosts.Get(), func(h client.Host) bool { return h.ID == id && h.ConnState == client.ConnConnected })
	}, func(valid, _ bool) {
		if !valid {
			goTo(root)
		}
	})
	// Keep the interpolation alive across page changes and rapid searches.
	height := myui.NewAnimated(0, myui.Animation{Duration: 140 * time.Millisecond, Ease: myui.EaseOut})
	myui.DynamicOn(page.Get, func(p *projectPage) {
		h := a.hostByIDPeek(p.host)
		remote := h.Kind == client.HostRemote
		placeholder := cp.SearchHostHint
		if p.dir != "" {
			placeholder = cp.BrowseDirHint
		} else if remote {
			placeholder = cp.RemoteDirHint
		} else if p.host != "" {
			placeholder = [2]string{"搜索位置…", "Search locations…"}[lang]
		}
		listing := myui.NewSignal[*projectListing](nil)
		if p.dir != "" {
			stop := make(chan struct{})
			myui.OnCleanup(func() { close(stop) })
			ctx := myui.Current()
			go func() {
				result := readProjectFolder(p, [2]string{"文件夹", "Folders"}[lang], stop)
				if result != nil {
					ctx.Post(func() {
						select {
						case <-stop:
							return
						default:
							listing.Set(result)
						}
					})
				}
			}()
		}
		var rows []projectChoice
		var active *myui.Signal[int]
		var reveal func(int)
		activate := func(r projectChoice, alt bool) {
			if p.host != "" && a.hostByIDPeek(p.host).ConnState != client.ConnConnected {
				goTo(root)
				return
			}
			if r.system {
				a.paletteOpen.Set(false)
				a.pickAndAddWorkspace(p.host, a.pickerAutoSession, a.pickerPushMobile)
				return
			}
			if r.next != nil && (!alt || r.add == "") {
				goTo(r.next)
				return
			}
			if r.add == "" {
				return
			}
			if !remote {
				if fi, err := os.Stat(r.add); err != nil || !fi.IsDir() {
					a.notifyToast([2]string{"找不到文件夹", "Folder not found"}[lang], "error")
					return
				}
			}
			a.paletteOpen.Set(false)
			a.addWorkspacePath(p.host, r.add, a.pickerAutoSession, a.pickerPushMobile)
		}
		var input *myui.TextInputElement
		keys := func(k myui.TextKey) bool {
			q := k.Text()
			switch k.Key {
			case myui.KeyEscape:
				if q != "" {
					k.SetText("")
					return true
				}
				if p.parent == nil {
					return false
				}
				goTo(p.parent)
				return true
			case myui.KeyLeft, myui.KeyBackspace:
				if q != "" || p.parent == nil {
					return false
				}
				goTo(p.parent)
				return true
			}
			if len(rows) == 0 {
				return k.Key == myui.KeyEnter || k.Key == myui.KeyTab
			}
			i := active.Peek()
			key := k.Key
			if k.Mods == myui.Ctrl {
				switch key {
				case myui.KeyJ, myui.KeyN:
					key = myui.KeyDown
				case myui.KeyK, myui.KeyP:
					key = myui.KeyUp
				}
			}
			switch key {
			case myui.KeyDown:
				i = (i + 1) % len(rows)
			case myui.KeyUp:
				i = (i + len(rows) - 1) % len(rows)
			case myui.KeyPageDown:
				i = min(i+8, len(rows)-1)
			case myui.KeyPageUp:
				i = max(i-8, 0)
			case myui.KeyRight, myui.KeyTab:
				if k.Mods != 0 || rows[i].next == nil {
					return k.Key == myui.KeyTab
				}
				if k.Key == myui.KeyRight {
					_, end := input.TextSelection()
					if end < utf8.RuneCountInString(q) {
						return false
					}
				}
				activate(rows[i], false)
				return true
			case myui.KeyEnter:
				activate(rows[i], k.Mods&myui.Cmd != 0 && rows[i].add != "")
				return true
			default:
				return false
			}
			active.Set(i)
			reveal(i)
			return true
		}
		myui.Row().Style(s.Width(s.Fill), s.Height(52), s.Padding(0, 14), s.Align(s.Center), s.Gap(6), s.BorderWidth(0, 0, 1, 0), s.BorderColor(colHairline)).Children(func() {
			glyph(icSearch, 16, colTextTertiary)
			if p.parent == nil {
				myui.Text(p.title).Style(s.FontSize(12), s.TextColor(colTextSecondary))
			} else {
				myui.Dynamic(func() {
					var crumbs []*projectPage
					for at := p; at != nil; at = at.parent {
						crumbs = append(crumbs, at)
					}
					limit := min(len(crumbs), max(1, int((size.Get().Width-160)/124)), 3)
					for i := limit - 1; i >= 0; i-- {
						crumb := crumbs[i]
						if crumb == p {
							myui.Text(crumb.title).Style(s.MaxWidth(116), s.MinWidth(0), s.MaxLines(1), s.FontSize(12), s.TextColor(colTextSecondary))
							continue
						}
						myui.ButtonBase().Label(crumb.title).Style(s.Height(24), s.MaxWidth(116), s.MinWidth(0), s.Padding(0, 7), s.Direction(s.Horizontal), s.Gap(4), s.Align(s.Center), s.Radius(7), s.Background(colSurfaceSubtle), s.Hover(s.Background(colRowHover)), s.Cursor(s.CursorPointer)).OnClick(func() { goTo(crumb) }).Children(func() {
							glyph(icArrowLeft, 12, colTextTertiary)
							myui.Text(crumb.title).Style(s.FontSize(12), s.MaxLines(1), s.MinWidth(0))
						})
					}
				})
			}
			input = myui.TextInput(a.paletteQuery).Placeholder(placeholder).OnTextKey(keys)
			input.Label("Project picker search").AutoFocus().Style(s.Grow(1), s.MinWidth(60), s.Height(32), s.FontSize(14), s.Background(s.Transparent), s.BorderWidth(0), s.Padding(0))
		})
		myui.Dynamic(func() {
			q := strings.TrimSpace(a.paletteQuery.Get())
			match := func(name string) bool { return strings.Contains(strings.ToLower(name), strings.ToLower(q)) }
			rows = nil
			add := func(r projectChoice) {
				if match(r.title) {
					rows = append(rows, r)
				}
			}
			empty := cp.NoMatches
			loading := false
			switch {
			case p.host == "":
				empty = [2]string{"未找到设备", "No devices found"}[lang]
				for _, local := range []bool{true, false} {
					for _, host := range a.hosts.Get() {
						if a.lane != nil && host.ID != a.lane.panel.host {
							continue
						}
						if (host.Kind == client.HostLocal) != local {
							continue
						}
						r := projectChoice{section: [2]string{"设备", "Devices"}[lang], title: host.Name, icon: icServer}
						if local {
							r.icon = icLaptop
						}
						if host.ConnState == client.ConnConnected {
							r.next = &projectPage{p, host.Name, host.ID, ""}
						} else {
							continue
						}
						add(r)
					}
				}
			case remote:
				empty = cp.RemoteDirHint
				if strings.HasPrefix(q, "/") || strings.HasPrefix(q, `\\`) || (len(q) >= 3 && q[1] == ':' && (q[2] == '/' || q[2] == '\\')) {
					add(projectChoice{section: cp.AddProject, title: q, add: q, icon: icFolder})
				}
			case filepath.IsAbs(expandUserPath(q)) || (p.dir != "" && (strings.HasPrefix(q, ".") || strings.ContainsRune(q, filepath.Separator) || strings.Contains(q, "/"))):
				path := expandUserPath(q)
				if !filepath.IsAbs(path) {
					if filepath.VolumeName(path) != "" || strings.HasPrefix(path, "/") || strings.HasPrefix(path, `\`) {
						break
					}
					path = filepath.Join(p.dir, path)
				}
				path = filepath.Clean(path)
				add(projectChoice{section: [2]string{"前往", "Go to"}[lang], title: q, icon: icFolder, add: path, next: &projectPage{p, filepath.Base(path), p.host, path}})
			case p.dir == "":
				empty = [2]string{"未找到位置", "No locations found"}[lang]
				section := [2]string{"位置", "Locations"}[lang]
				home := defaultLocalBrowseDir()
				folder := func(name, path string) {
					add(projectChoice{section: section, title: name, icon: icFolder, next: &projectPage{p, name, p.host, path}})
				}
				folder([2]string{"个人文件夹", "Home"}[lang], home)
				rootDir := filepath.VolumeName(home) + string(filepath.Separator)
				folder(rootDir, rootDir)
				if a.pickDirectory != nil {
					add(projectChoice{section: section, title: cp.UseSystemPicker, icon: icFolderPlus, system: true})
				}
			default:
				empty = [2]string{"没有匹配的文件夹", "No matching folders"}[lang]
				data := listing.Get()
				if data == nil {
					loading = true
					empty = [2]string{"正在加载文件夹…", "Loading folders…"}[lang]
				} else if data.failed {
					empty = [2]string{"无法读取文件夹", "Could not read folder"}[lang]
				} else {
					add(projectChoice{section: [2]string{"添加", "Add"}[lang], title: cp.AddCurrentDir, hint: shortenHomePath(p.dir), add: p.dir, icon: icPlus})
					for _, item := range data.choices {
						add(item)
					}
				}
			}
			active = myui.NewSignal(0)
			reveal = projectPickerRows(rows, active, empty, activate, height, loading)
			myui.Row().Style(s.Width(s.Fill), s.Height(40), s.Gap(6), s.Padding(0, 12), s.Align(s.Center), s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline)).Children(func() {
				myui.Dynamic(func() {
					if len(rows) == 0 {
						return
					}
					item := rows[active.Get()]
					verb := cp.OpenDirHint
					if item.next == nil && item.add != "" {
						verb = cp.AddProject
					}
					keycapBadge("↵")
					myui.Text(verb).Style(s.FontSize(12), s.TextColor(colTextSecondary))
					if item.add != "" && item.next != nil && size.Get().Width > 360 {
						shortcut := "Ctrl ↵"
						if runtime.GOOS == "darwin" || runtime.GOOS == "ios" {
							shortcut = "⌘ ↵"
						}
						keycapBadge(shortcut)
						myui.Text(cp.AddProject).Style(s.FontSize(12), s.TextColor(colTextSecondary))
					}
				})
				myui.Box().Style(s.Grow(1))
				myui.Show(func() bool { return size.Get().Width > 560 }, func() {
					keycapBadge("↑")
					keycapBadge("↓")
					myui.Text([2]string{"导航", "Navigate"}[lang]).Style(s.FontSize(12), s.TextColor(colTextSecondary))
				})
				keycapBadge("esc")
				myui.Text(func() string {
					if a.paletteQuery.Get() != "" {
						return [2]string{"清除", "Clear"}[lang]
					}
					if p.parent != nil {
						return [2]string{"返回", "Back"}[lang]
					}
					return cp.CloseHint
				}).Style(s.FontSize(12), s.TextColor(colTextSecondary))
			})
		})
	})
}

type pickerHighlight struct{}

var pickerSlide = myui.Animate(&myui.Transition{Match: pickerHighlight{}, Animation: myui.Animation{Duration: 140 * time.Millisecond, Ease: func(t float32) float32 {
	u := 1 - t
	return 1 - u*u*u*u*u
}}})

func pickerLoadingRows(label string) {
	myui.Text(label).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(colTextTertiary), s.Padding(10, 18, 6))
	for i, width := range []float32{168, 120, 212, 144, 96} {
		pulse := myui.NewTimeline(myui.TimelineOptions{Delay: time.Duration(i+1) * 90 * time.Millisecond, Repeat: myui.RepeatForever, Alternate: true})
		alpha := pulse.Tween(myui.Tween{From: .4, To: .9, Duration: 700 * time.Millisecond, Ease: func(t float32) float32 { return float32(.5 - .5*math.Cos(math.Pi*float64(t))) }})
		myui.Row().Style(s.Width(s.Fill), s.Height(36), s.Padding(0, 18), s.Align(s.Center), s.Gap(9), s.Opacity(alpha.Get)).Children(func() {
			myui.Box().Style(s.Width(18), s.Height(18), s.Radius(4), s.Background(colRowSelected))
			myui.Box().Style(s.Width(width), s.Height(10), s.Radius(4), s.Background(colRowSelected))
		})
	}
}

func projectPickerRows(rows []projectChoice, active *myui.Signal[int], empty string, activate func(projectChoice, bool), height *myui.Animated, loading bool) func(int) {
	type line struct {
		heading string
		index   int
	}
	var lines []line
	var indices []int
	for i, r := range rows {
		if i == 0 || r.section != rows[i-1].section {
			lines = append(lines, line{heading: r.section})
		}
		indices = append(indices, len(lines))
		lines = append(lines, line{index: i})
	}
	ctx := myui.Current()
	size := ctx.Size()
	natural := float32(len(lines)*36 + 12)
	if loading {
		natural = 218
	} else if len(rows) == 0 {
		natural = 196
	}
	myui.Watch(func() float32 { return min(natural, max(36, min(440, size.Get().Height-218))) }, func(target, _ float32) {
		if height.Peek() == 0 {
			height.Jump(target)
		} else {
			height.Set(target)
		}
	})
	if len(rows) == 0 {
		myui.Column().Style(s.Height(height.Get), s.Width(s.Fill), s.Overflow(s.Clip)).Children(func() {
			if loading {
				pickerLoadingRows(empty)
				return
			}
			myui.Box().Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() { myui.Text(empty).Style(s.FontSize(13), s.TextColor(colTextSecondary)) })
		})
		return nil
	}
	list := myui.List(lines, func(l line) line { return l }, func(l line, _ myui.ListRow) {
		if l.heading != "" {
			myui.Text(l.heading).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(colTextTertiary), s.Padding(12, 12, 4))
			return
		}
		item := rows[l.index]
		row := myui.Row().Style(s.Width(s.Fill), s.Height(36), s.Padding(0, 12), s.Gap(9), s.Align(s.Center), s.Radius(8), s.Position(s.Relative))
		if item.next != nil || item.add != "" || item.system {
			row.Role(myui.RoleButton).Label(item.title).Style(s.Cursor(s.CursorPointer)).OnPointerMove(func(x, y float32) { active.Set(l.index) }).OnClick(func() { activate(item, ctx.Modifiers()&myui.Cmd != 0) })
		} else {
			row.Style(s.Opacity(.55))
		}
		row.Children(func() {
			myui.Show(func() bool { return active.Get() == l.index }, func() {
				myui.Box().IgnoreInput(true).Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(1), s.Bottom(1), s.Radius(8), s.Background(colRowSelected), s.BorderWidth(1), s.BorderColor(colHairline), pickerSlide)
			})
			glyph(item.icon, 16, colTextSecondary)
			myui.Text(item.title).Style(s.FontSize(13), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
			if item.hint != "" {
				myui.Text(item.hint).Style(s.MaxWidth(260), s.MinWidth(0), s.MaxLines(1), s.FontSize(12), s.TextColor(colTextTertiary))
			}
			if item.next != nil {
				glyph(icChevRight, 13, colTextTertiary)
			}
		})
	}).RowHeight(36).RowStyle(s.Padding(0, 6)).Style(s.Width(s.Fill), s.Height(height.Get), s.Padding(6, 0), s.Background(s.Transparent))
	return func(i int) { list.ScrollTo(indices[i], 0) }
}
