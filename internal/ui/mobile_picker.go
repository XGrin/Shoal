package ui

import (
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/mobile"
)

func compactPicker() func() bool {
	ctx := myui.Current()
	return func() bool {
		size, in := ctx.Size().Get(), ctx.SafeArea().Get()
		return classifyWidth(size.Width-in.Left-in.Right) == layoutMobile || size.Height-in.Top-in.Bottom < 480
	}
}

// Keep the mounted container through keyboard inset changes so modal focus
// cannot dismiss the keyboard and immediately recreate its previous container.
func pickerPresentation(open *myui.Signal[bool]) func() bool {
	compact := myui.NewSignal(false)
	var current bool
	initialized := false
	myui.Watch(compactPicker(), func(next, _ bool) {
		current = next
		if !open.Peek() || !initialized {
			compact.Set(next)
		}
		initialized = true
	})
	myui.Watch(open.Get, func(on, _ bool) {
		if !on {
			compact.Set(current)
		}
	})
	return compact.Get
}
func pickerDimension(desktop, touch float32) float32 {
	if myui.Untrack(compactPicker()) {
		return touch
	}
	return desktop
}

type sheetKind uint8

const (
	sheetList sheetKind = iota
	sheetSettings
	sheetActions
	sheetModels
	sheetInspector
)

// Short action menus fit their content. List pickers can expand by dragging the grip.
func adaptivePicker(anchor myui.Element, open *myui.Signal[bool], label string, kind sheetKind, lang Lang, body func(myui.Element), place myui.Placement) {
	myui.DynamicOn(pickerPresentation(open), func(compact bool) {
		if !compact {
			myui.Popover(anchor, open, func(panel myui.Element) {
				panel.Style(popoverMotionFor(place.Side))
				body(panel)
			}, place)
			return
		}
		pickerSheet(open, label, kind, lang, body)
	})
}

func pickerSheet(open *myui.Signal[bool], label string, kind sheetKind, lang Lang, body func(myui.Element)) {
	pickerSheetWithDismiss(open, label, kind, lang, nil, body)
}

func pickerSheetWithDismiss(open *myui.Signal[bool], label string, kind sheetKind, lang Lang, onDismiss func() bool, body func(myui.Element)) {
	ctx := myui.Current()
	size, safe := ctx.Size(), ctx.SafeArea()
	short := kind == sheetActions
	expanded := myui.NewSignal(false)
	contentHeight := myui.NewSignal[float32](0)

	sheetOpen := open
	if onDismiss != nil {
		sheetOpen = myui.NewSignal(open.Peek())
		openWatchReady := false
		myui.Watch(open.Get, func(on, _ bool) {
			if !openWatchReady {
				openWatchReady = true
				sheetOpen.Set(on)
				return
			}
			if sheetOpen.Peek() != on {
				sheetOpen.Set(on)
			}
		})
	}

	myui.Watch(open.Get, func(on, _ bool) {
		if on {
			expanded.Set(false)
		}
	})
	// MyGo translates the full-height sheet at intermediate detents. Resize
	// its single detent instead so the scroll viewport ends above the keyboard.
	bg := colSurfaceRaised
	if kind == sheetSettings {
		bg = colCanvasSubtle
	}
	mobile.Sheet(sheetOpen, mobile.SheetOptions{Label: label, Background: bg, NoGrabber: true, DetentsFunc: func() []float32 {
		h := max(1, size.Get().Height)
		in := safe.Get()
		limit := max(1, min(.92*h, h-in.Top-4))
		height := limit
		if short && contentHeight.Get() > 0 {
			height = min(limit, contentHeight.Get()+in.Bottom+52)
		} else if !expanded.Get() && h*.65-in.Bottom >= 320 {
			height = min(limit, h*.65)
		}
		return []float32{height / h}
	}}, func() {
		// A modal focuses its first focusable element. Keep search opt-in by default
		// (the search palette is an intentional exception and explicitly focuses its input on open).
		dismiss := func() {
			if onDismiss == nil || onDismiss() {
				open.Set(false)
			}
		}
		var start float32
		myui.Row().Style(s.Height(func() float32 {
			in := safe.Get()
			if size.Get().Height-in.Top-in.Bottom < 200 {
				return 24
			}
			return 44
		}), s.NoShrink(true), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center)).
			Focusable().Role(myui.RoleButton).Label(sheetGrabberLabel[lang]).Expanded(expanded.Get).
			DragAxis(s.Vertical).
			OnKey(func(ev myui.KeyEvent) bool {
				if !open.Peek() {
					return false
				}
				switch ev.Key {
				case myui.KeyUp:
					if !short {
						expanded.Set(true)
					}
					return true
				case myui.KeyDown:
					if expanded.Peek() && !short {
						expanded.Set(false)
					} else {
						dismiss()
					}
					return true
				case myui.KeyEnter, myui.KeySpace:
					if !short {
						expanded.Set(!expanded.Peek())
					} else {
						dismiss()
					}
					return true
				}
				return false
			}).
			OnPointer(func(e myui.PointerEvent) {
				switch e.Kind {
				case myui.PointerPress:
					start = e.Window.Y
				case myui.PointerRelease:
					delta := e.Window.Y - start
					if delta < -20 {
						expanded.Set(true)
					} else if delta > 20 {
						if expanded.Peek() && !short {
							expanded.Set(false)
						} else {
							dismiss()
						}
					}
				}
			}).Children(func() { myui.Box().Style(s.Width(36), s.Height(5), s.Radius(3), s.Background(colHairlineFirm)) })
		if kind == sheetInspector {
			panel := myui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Dynamic(func() s.Attr { in := safe.Get(); return s.Padding(0, in.Right, 0, in.Left) }))
			panel.Children(func() { body(panel) })
			return
		}
		scroll := myui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Dynamic(func() s.Attr {
			in := safe.Get()
			return s.Padding(0, 12+in.Right, 8, 12+in.Left)
		}))
		scroll.Children(func() {
			panel := myui.Column()
			panel.Children(func() { body(panel) })
			panel.Style(s.Width(s.Fill), s.MinWidth(0), s.MaxWidth(s.Fill), s.NoShrink(true), s.Radius(0), s.BorderWidth(0), s.Shadow([]s.BoxShadow(nil)), s.Background(s.Transparent))
			if kind == sheetModels {
				viewport := scroll.Size()
				// When the keyboard leaves less than three rows, scroll past
				// the provider tabs so search and its first result stay together.
				myui.Watch(func() bool { h := viewport.Get().Height; return h > 0 && h < 3*48 }, func(tight, _ bool) {
					if tight {
						scroll.ScrollTo(0, 48)
					} else {
						scroll.ScrollTo(0, 0)
					}
				})
				panel.Style(s.Height(func() float32 { return max(264, viewport.Get().Height-8) }))
			}
			if short {
				measure := panel.Size()
				myui.Watch(measure.Get, func(v, _ myui.Size) { contentHeight.Set(v.Height) })
			}
		})
	})

	// Register the dismiss bridge after mobile.Sheet so Sheet's own Watch(sheetOpen)
	// processes the false transition first. Otherwise a panel-level drag release
	// (which sets detent=closed before sheetOpen=false) would see sheetOpen snapped
	// back to true before Sheet recomputes, leaving detent stuck off-screen.
	if onDismiss != nil {
		sheetWatchReady := false
		myui.Watch(sheetOpen.Get, func(on, prev bool) {
			if !sheetWatchReady {
				sheetWatchReady = true
				return
			}
			if prev && !on && open.Peek() {
				if onDismiss() {
					open.Set(false)
				} else {
					sheetOpen.Set(true)
				}
			}
		})
	}
}

// Keep the parent mounted while drilling down, including query and scroll position.
type pickerPage struct {
	title   string
	content func()
}

func pickerPages(back string, root func(func(string, func()))) {
	page := myui.NewSignal[*pickerPage](nil)
	myui.Column().Style(s.Width(s.Fill)).Hidden(func() bool { return page.Get() != nil }).Children(func() {
		root(func(title string, content func()) { page.Set(&pickerPage{title, content}) })
	})
	myui.Dynamic(func() {
		p := page.Get()
		if p == nil {
			return
		}
		pop := func() { page.Set(nil) }
		myui.Column().Style(s.Width(s.Fill), drilldownPageMotion()).OverlayShortcut(0, myui.KeyEscape, pop).Children(func() {
			myui.Row().Style(s.Height(48), s.Align(s.Center), s.Gap(8), s.Padding(0, 10), s.Radius(rheaRadiusControl), s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Label(back).OnClick(pop).Children(func() {
				glyph(icChevLeft, 16, colBarInk)
				myui.Text(p.title).Style(s.FontSize(15), s.FontWeight(s.Semibold), s.MaxLines(1), s.MinWidth(0))
			})
			p.content()
		})
	})
}

func pickerDialog(open *myui.Signal[bool], label string, lang Lang, body func(myui.Element)) {
	myui.DynamicOn(pickerPresentation(open), func(compact bool) {
		if compact {
			pickerSheet(open, label, sheetActions, lang, body)
		} else {
			myui.Dialog(open, body)
		}
	})
}

// An empty action separates groups. Both presentations use the same callbacks
// and availability rules, including restrictions on busy sessions.
type pickerAction struct {
	label, shortcut  string
	icon             *myui.SVG
	disabled, danger bool
	run              func()
	children         []pickerAction
}

func actionMenu(m *myui.Menu, actions []pickerAction) {
	for _, a := range actions {
		if a.label == "" {
			m.Separator()
			continue
		}
		var item *myui.MenuItem
		if len(a.children) > 0 {
			item = m.Submenu(a.label, func(sub *myui.Menu) { actionMenu(sub, a.children) })
		} else {
			item = m.Item(a.label).OnClick(a.run)
		}
		if a.icon != nil {
			item.Icon(sidebarIcons[a.icon])
		}
		if a.danger {
			item.Danger()
		}
		if a.shortcut != "" {
			item.Trailing(a.shortcut)
		}
		item.Disabled(a.disabled)
	}
}

func (a *App) actionSheet(open *myui.Signal[bool]) func([]pickerAction) {
	var actions []pickerAction
	myui.DynamicOn(a.lang.Get, func(lang Lang) {
		pickerSheet(open, [2]string{"操作", "Actions"}[lang], sheetActions, lang, func(panel myui.Element) {
			pickerPages(stringsFor(lang).Back, func(push func(string, func())) {
				var render func([]pickerAction)
				render = func(items []pickerAction) {
					for _, a := range items {
						if a.label == "" {
							myui.Divider()
							continue
						}
						color := s.Palette.Text
						if a.danger {
							color = s.Palette.Danger
						}
						row := myui.Row().Style(s.Width(s.Fill), s.MinHeight(48), s.NoShrink(true), s.Padding(0, 12), s.Align(s.Center), s.Gap(10), s.Radius(rheaRadiusControl), s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)), s.Disabled(s.Opacity(.4)), s.Cursor(s.CursorPointer)).Focusable().Role(myui.RoleButton).Label(a.label).Disabled(a.disabled).OnClick(func() {
							// MyGo keeps the closing sheet mounted for its animation.
							if !open.Peek() {
								return
							}
							if len(a.children) > 0 {
								push(a.label, func() { render(a.children) })
								return
							}
							open.Set(false)
							a.run()
						})
						row.Children(func() {
							if a.icon != nil {
								glyph(a.icon, 16, color)
							}
							myui.Text(a.label).Style(s.Grow(1), s.MinWidth(0), s.MaxLines(1), s.FontSize(15), s.TextColor(color))
						})
						if len(a.children) > 0 {
							row.Children(func() { glyph(icChevRight, 14, colTextSecondary) })
						}
					}
				}
				render(actions)
			})
		})
	})
	return func(items []pickerAction) { actions = items; open.Set(true) }
}
