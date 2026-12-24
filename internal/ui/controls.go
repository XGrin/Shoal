package ui

import (
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

const (
	pickerRowHeight      = 32
	compactControl       = 24
	toolbarControl       = 28
	settingsRowHeight    = 48
	settingsDetailHeight = 56

	// Rhea corner radius scale (DIPs), mapped from shadcn/ui style-rhea.css.
	rheaRadiusKeycap   float32 = 6
	rheaRadiusControl  float32 = 10
	rheaRadiusField    float32 = 12
	rheaRadiusPopover  float32 = 14
	rheaRadiusPane     float32 = 16
	rheaRadiusComposer float32 = 20
)

func groupCard() s.Attr {
	return s.Of(s.Width(s.Fill), s.Radius(rheaRadiusPopover), s.Overflow(s.Clip), s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairline))
}

func settingsHeader() s.Attr {
	return s.Of(s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12), s.MinHeight(32), s.Width(s.Fill), s.Wrap(true))
}

func settingsTitle(label string) {
	myui.Row().Style(s.MinHeight(32), s.Align(s.Center)).Children(func() { myui.Text(label).Style(s.FontSize(20), s.FontWeight(s.Semibold), s.MaxLines(1)) })
}

func deviceBadge(label string) {
	rheaPillBadge(label, nil, colTextSecondary, colSurfaceSubtle, colHairline)
}

func rheaPillBadge(label any, ic *myui.SVG, fg, bg, border s.Color) myui.Element {
	el := myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4),
		s.Height(20), s.Padding(0, 7.5), s.Radius(10),
		s.Background(bg), s.BorderWidth(1), s.BorderColor(border),
		s.NoShrink(true),
	)
	el.Children(func() {
		if ic != nil {
			glyph(ic, 11, fg)
		}
		switch v := label.(type) {
		case string:
			myui.Text(v).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(fg), s.NoWrap(true))
		case func() string:
			myui.Text(v).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(fg), s.NoWrap(true))
		}
	})
	return el
}

// rheaWrappingPillBadge keeps the Rhea pill styling while allowing long
// identity text (such as "project @ host") to wrap cleanly inside narrow cards.
func rheaWrappingPillBadge(label string, fg, bg, border s.Color) {
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center),
		s.MinHeight(20), s.Padding(2.5, 8), s.Radius(rheaRadiusControl),
		s.Background(bg), s.BorderWidth(1), s.BorderColor(border),
		s.MaxWidth(s.Fill), s.MinWidth(0),
	).Children(func() {
		myui.Text(label).Style(
			s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(fg),
			s.MinWidth(0), s.Shrink(1),
		)
	})
}

func rheaKbd(label string, inverted bool) {
	bg, edge, ink := colKeycapBg, colHairline, colTextSecondary
	if inverted {
		bg = colPrimaryInk.Alpha(0.14)
		edge = colPrimaryInk.Alpha(0.22)
		ink = colPrimaryInk
	}
	myui.Row().Style(
		s.MinWidth(20), s.Height(20), s.Padding(0, 5.5), s.Radius(rheaRadiusKeycap),
		s.Align(s.Center), s.Justify(s.Center),
		s.Background(bg), s.BorderWidth(1), s.BorderColor(edge),
		s.NoShrink(true),
	).Children(func() {
		myui.Text(label).Style(s.FontSize(10.5), s.FontWeight(s.Medium), s.TextColor(ink), s.NoWrap(true))
	})
}

func segmentedTabsTrack() s.Attr {
	return s.Of(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2),
		s.Height(30), s.Padding(3), s.Radius(rheaRadiusField),
		s.Background(colTabTrack), s.BorderWidth(1), s.BorderColor(colHairline), s.NoShrink(true),
	)
}

func segmentedTrack(fill bool, children func()) {
	st := segmentedTabsTrack()
	if fill {
		st = s.Of(st, s.Width(s.Fill))
	}
	myui.Row().Style(st).Children(children)
}

func segmentedChoice(label string, active, fill bool, onClick func()) {
	st := s.Of(
		s.Height(22), s.Padding(0, 10), s.Radius(rheaRadiusControl-2),
		s.Align(s.Center), s.Justify(s.Center),
		s.Cursor(s.CursorPointer),
	)
	if fill {
		st = s.Of(st, s.Grow(1), s.MinWidth(0))
	} else {
		st = s.Of(st, s.NoShrink(true))
	}
	fg := colTextSecondary
	w := s.Regular
	if active {
		st = s.Of(st, s.Background(colTabActive), s.Shadow(colTabShadow))
		fg = s.Palette.Text
		w = s.Medium
	} else {
		st = s.Of(st, s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)))
	}
	myui.Row().Style(st).Focusable().Role(myui.RoleButton).Label(label).OnClick(onClick).Children(func() {
		myui.Text(label).Style(s.FontSize(12), s.FontWeight(w), s.TextColor(fg), s.NoWrap(true))
	})
}

func rheaSkeletonBar(width, height float32) {
	st := s.Of(s.Height(height), s.Radius(min(rheaRadiusKeycap, height/2)), s.Background(colSurfaceSubtle), s.MaxWidth(s.Fill))
	if width > 0 {
		st = s.Of(st, s.Width(width))
	} else {
		st = s.Of(st, s.Width(s.Fill))
	}
	myui.Box().Style(st)
}

// segmentedTab is one choice of a segmented track, active as active says; its role
// is a tab's, which a caller with another kind of choice changes.
func segmentedTab(label func() string, active func() bool, onClick func()) myui.Element {
	el := myui.Row().Style(s.Dynamic(func() s.Attr {
		if active() {
			return s.Of(
				s.Height(22), s.Padding(0, 10), s.Radius(rheaRadiusControl-2),
				s.Align(s.Center), s.Justify(s.Center),
				s.Background(colTabActive), s.Shadow(colTabShadow),
				s.Cursor(s.CursorPointer), s.NoShrink(true),
			)
		}
		return s.Of(
			s.Height(22), s.Padding(0, 10), s.Radius(rheaRadiusControl-2),
			s.Align(s.Center), s.Justify(s.Center),
			s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
			s.Cursor(s.CursorPointer), s.NoShrink(true),
		)
	})).Focusable().Role(myui.RoleTab).Label(label).OnClick(onClick)
	el.Children(func() {
		myui.Text(label).Style(s.Dynamic(func() s.Attr {
			col := colTextSecondary
			w := s.Regular
			if active() {
				col = s.Palette.Text
				w = s.Medium
			}
			return s.Of(s.FontSize(12), s.FontWeight(w), s.TextColor(col), s.NoWrap(true))
		}))
	})
	return el
}

func addButton(label string, height float32, click func()) {
	myui.Row().Style(s.Align(s.Center), s.Gap(5), s.Height(height), s.Padding(0, 12), s.Radius(rheaRadiusControl), s.NoShrink(true),
		s.Background(colPrimaryBg), s.Hover(s.Background(colPrimaryHover)), s.Pressed(s.Opacity(.8)), s.Cursor(s.CursorPointer)).
		Focusable().Role(myui.RoleButton).Label(label).OnClick(click).Children(func() {
		glyph(icPlus, 14, colPrimaryInk)
		myui.Text(label).Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(colPrimaryInk), s.NoWrap(true))
	})
}

func dialogSurface(width float32) s.Attr {
	ctx := myui.Current()
	compact := compactPicker()
	return s.Of(s.Width(width), s.MaxWidth(width), s.Dynamic(func() s.Attr {
		size, in := ctx.Size().Get(), ctx.SafeArea().Get()
		if !compact() {
			return s.Of()
		}
		return s.Of(s.MinWidth(0), s.Width(min(width, max(1, size.Width-in.Left-in.Right-24))), s.MaxHeight(max(1, size.Height-in.Top-in.Bottom-24)), s.Overflow(s.Scroll), s.Y((in.Top-in.Bottom)/2))
	}), s.Padding(20), s.Radius(rheaRadiusPane), s.Gap(14), s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm), s.Shadow(colMenuShadow))
}

func destructiveButton(label string, click func()) myui.Element {
	button := myui.Row().Style(s.Height(30), s.Padding(0, 12), s.Radius(rheaRadiusControl), s.Align(s.Center), s.Justify(s.Center), s.Background(s.Palette.Danger), s.Hover(s.Opacity(.9)), s.Pressed(s.Opacity(.78)), s.Disabled(s.Opacity(.45), s.Cursor(s.CursorDefault)), s.Cursor(s.CursorPointer), s.NoShrink(true)).Focusable().Role(myui.RoleButton).Label(label).OnClick(click)
	button.Children(func() {
		myui.Text(label).Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(colPrimaryInk), s.NoWrap(true))
	})
	return button
}

func formField() s.Attr {
	return s.Of(s.Height(32), s.Padding(0, 10), s.Radius(rheaRadiusField), s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairlineFirm), s.FontSize(13))
}

func clearSearch(query *myui.Signal[string], lang Lang) {
	myui.Show(func() bool { return query.Get() != "" }, func() {
		iconBtn(icClose, [2]string{"清除搜索", "Clear search"}[lang], func() { query.Set("") }).Style(s.Width(compactControl), s.Height(compactControl), s.Radius(rheaRadiusKeycap))
	})
}

func (a *App) settingsSearchField(query *myui.Signal[string], label func() string, width s.Attr) {
	myui.Row().Style(width, s.Align(s.Center), s.Gap(8), s.Height(32), s.Padding(0, 4, 0, 9), s.Radius(rheaRadiusField), s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline)).Children(func() {
		glyph(icSearch, 14, colTextTertiary)
		myui.TextInputBase(query).Placeholder(label).Label(label).Style(s.Grow(1), s.MinWidth(0), s.Height(28), s.Padding(0), s.FontSize(13))
		clearSearch(query, a.lang.Peek())
	})
}

func menuSurface() s.Attr {
	return s.Of(s.Radius(rheaRadiusPopover), s.Padding(4), s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm), s.Shadow(colMenuShadow))
}
func pickerSurface() s.Attr {
	return s.Of(menuSurface(), s.Padding(5), s.Gap(2))
}
func selectableRow(selected bool) s.Attr {
	if selected {
		return s.Of(s.Background(colRowSelected), s.Hover(s.Background(colRowSelected)))
	}
	return s.Hover(s.Background(colRowHover))
}

// Let the row's padding and decoration activate its primary button. MyGo
// dispatches to the innermost control, so sibling buttons keep their actions
// and are exposed separately to assistive technology.
func rowClickArea(row myui.Element, activate func()) myui.Element {
	return row.Role(myui.RoleNone).Style(s.Cursor(s.CursorPointer)).OnClick(activate)
}

func actionRowStyle() s.Attr {
	return s.Of(s.Height(30), s.Padding(0, 9), s.Radius(rheaRadiusControl), s.FontSize(13))
}

func embeddedSearch(query *myui.Signal[string], label func() string, lang Lang, topRule bool) *myui.TextInputElement {
	var field *myui.TextInputElement
	var top float32
	if topRule {
		top = 1
	}
	myui.Row().Style(s.Align(s.Center), s.Height(pickerDimension(37, 48)), s.Width(s.Fill), s.NoShrink(true), s.Gap(8), s.Padding(0, 6, 0, 12), s.BorderWidth(top, 0, 1, 0), s.BorderColor(colHairline)).Children(func() {
		glyph(icSearch, 14, colTextTertiary)
		field = myui.TextInputBase(query).Placeholder(label)
		field.Label(label).Style(s.Grow(1), s.MinWidth(0), s.Height(pickerDimension(28, 44)), s.Padding(0), s.FontSize(13))
		clearSearch(query, lang)
	})
	if myui.Untrack(compactPicker()) {
		ctx := myui.Current()
		myui.Watch(ctx.SafeArea().Get, func(in, prev myui.Insets) {
			if in.Bottom > prev.Bottom && field.Focused() {
				field.ScrollIntoView(myui.ScrollIntoViewOptions{Align: s.Start, NearestContainer: true})
			}
		})
	}
	return field
}

func emptyMessage(icon *myui.SVG, title, detail string) {
	glyph(icon, 22, colTextTertiary)
	myui.Text(title).Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.TextAlign(s.Center))
	if detail != "" {
		myui.Text(detail).Style(s.FontSize(12), s.TextColor(colTextTertiary), s.TextAlign(s.Center))
	}
}

// loadingMessage marks a panel waiting on host data with the muted progress
// spinner; the accent spinner is the running agent's mark.
func loadingMessage(label string) {
	myui.Row().Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(8), s.Width(s.Fill)).Children(func() {
		myui.Spinner().Label(label).Style(s.Width(16), s.Height(16))
		myui.Text(label).Style(s.FontSize(12), s.TextColor(colTextSecondary))
	})
}

func panelLoading(label string) {
	myui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(20), s.Gap(14)).Children(func() {
		myui.Column().Style(s.Width(s.Fill), s.MaxWidth(260), s.MinWidth(0), s.Gap(8)).Children(func() {
			rheaSkeletonBar(120, 12)
			rheaSkeletonBar(0, 10)
			rheaSkeletonBar(180, 10)
		})
		loadingMessage(label)
	})
}

func errorIconBadge(boxSize, iconSize, radius float32) {
	myui.Row().Style(
		s.Width(boxSize), s.Height(boxSize), s.Radius(radius),
		s.Align(s.Center), s.Justify(s.Center),
		s.Background(colDangerWash), s.NoShrink(true),
	).Children(func() {
		glyph(icAlert, iconSize, s.Palette.Danger)
	})
}

func errorRetryPill(retryLabel string, busy func() bool, onRetry func()) {
	if onRetry == nil || retryLabel == "" {
		return
	}
	btn := quietActionPill(retryLabel, false, onRetry)
	if busy != nil {
		btn.Disabled(busy)
	}
}

// panelErrorState renders a centered recoverable error state with a danger-tinted
// alert badge, heading, optional detail copy, and a quietActionPill retry control.
func panelErrorState(title, detail, retryLabel string, busy func() bool, onRetry func()) {
	myui.Column().Style(
		s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center),
		s.Padding(20), s.Gap(12),
	).Children(func() {
		errorIconBadge(40, 20, rheaRadiusField)
		myui.Column().Style(s.Align(s.Center), s.Gap(4), s.MaxWidth(280)).Children(func() {
			myui.Text(title).Style(s.FontSize(13.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.TextAlign(s.Center))
			if detail != "" && detail != title {
				myui.Text(detail).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.TextAlign(s.Center))
			}
		})
		errorRetryPill(retryLabel, busy, onRetry)
	})
}

// compactErrorState renders a tighter centered error state for compact popovers
// such as the branch picker where vertical space is limited.
func compactErrorState(title, detail, retryLabel string, busy func() bool, onRetry func()) {
	myui.Column().Style(
		s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center),
		s.Padding(8, 12), s.Gap(6),
	).Children(func() {
		errorIconBadge(28, 15, rheaRadiusControl)
		myui.Column().Style(s.Align(s.Center), s.Gap(2), s.MaxWidth(246)).Children(func() {
			myui.Text(title).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.TextAlign(s.Center))
			if detail != "" && detail != title {
				myui.Text(detail).Style(s.FontSize(11.5), s.TextColor(colTextSecondary), s.TextAlign(s.Center), s.MaxLines(2)).Tooltip(detail)
			}
		})
		errorRetryPill(retryLabel, busy, onRetry)
	})
}

// inlineErrorRow renders a compact horizontal error row with a danger-tinted alert
// badge, message, and inline Retry pill for embedded contexts like inline diffs.
func inlineErrorRow(title, detail, retryLabel string, busy func() bool, onRetry func()) {
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center),
		s.Justify(s.SpaceBetween), s.Padding(10, 12), s.Gap(10),
	).Children(func() {
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Grow(1), s.MinWidth(0)).Children(func() {
			errorIconBadge(24, 14, rheaRadiusKeycap)
			myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				myui.Text(title).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.MinWidth(0))
				if detail != "" && detail != title {
					myui.Text(detail).Style(s.FontSize(11.5), s.TextColor(colTextSecondary), s.MinWidth(0))
				}
			})
		})
		errorRetryPill(retryLabel, busy, onRetry)
	})
}

// MyGo uses Accent for both keyboard selection and the open submenu's parent.
// Scope it to menu triggers so primary controls keep their own accent.
func menuTriggerRow() myui.Element {
	ctx := myui.Current()
	return myui.Themed(func() *myui.Theme {
		t := *ctx.Theme()
		t.Accent = selectionLight
		if t.Dark {
			t.Accent = selectionDark
		}
		t.AccentText = t.Text
		return &t
	}).Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Background(s.Transparent))
}
