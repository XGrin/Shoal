package ui

import (
	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

const (
	pickerRowHeight      = 32
	compactControl       = 24
	toolbarControl       = 28
	settingsRowHeight    = 48
	settingsDetailHeight = 56
)

func groupCard() s.Attr {
	return s.Of(s.Width(s.Fill), s.Radius(12), s.Overflow(s.Clip), s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairline))
}

func settingsHeader() s.Attr {
	return s.Of(s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12), s.MinHeight(32), s.Width(s.Fill), s.Wrap(true))
}

func settingsTitle(label string) {
	myui.Row().Style(s.MinHeight(32), s.Align(s.Center)).Children(func() { myui.Text(label).Style(s.FontSize(20), s.FontWeight(s.Semibold), s.MaxLines(1)) })
}

func deviceBadge(label string) {
	myui.Row().Style(s.Padding(2, 6), s.Radius(5), s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline), s.NoShrink(true)).Children(func() {
		myui.Text(label).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(colTextSecondary), s.NoWrap(true))
	})
}

func addButton(label string, height float32, click func()) {
	myui.Row().Style(s.Align(s.Center), s.Gap(5), s.Height(height), s.Padding(0, 12), s.Radius(8), s.NoShrink(true),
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
	}), s.Padding(20), s.Radius(14), s.Gap(14), s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm), s.Shadow(colMenuShadow))
}

func destructiveButton(label string, click func()) myui.Element {
	button := myui.Row().Style(s.Height(30), s.Padding(0, 12), s.Radius(8), s.Align(s.Center), s.Justify(s.Center), s.Background(s.Palette.Danger), s.Hover(s.Opacity(.9)), s.Pressed(s.Opacity(.78)), s.Disabled(s.Opacity(.45)), s.Cursor(s.CursorPointer), s.NoShrink(true)).Focusable().Role(myui.RoleButton).Label(label).OnClick(click)
	button.Children(func() {
		myui.Text(label).Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(colPrimaryInk), s.NoWrap(true))
	})
	return button
}

func (a *App) confirmChatDeletion(pending *myui.Signal[client.SessionKey], remove func(client.SessionKey)) {
	myui.DialogFor(pending, func(key client.SessionKey, panel myui.Element) {
		cp := a.strPeek()
		closeDialog := func() { pending.Set(client.SessionKey{}) }
		panel.Style(dialogSurface(340))
		myui.Text(sideDeleteThisChat[a.lang.Peek()]).Style(s.FontSize(15), s.FontWeight(s.Semibold))
		myui.Row().Style(s.Justify(s.End), s.Gap(8)).Children(func() {
			sizedActionBtn(cp.Cancel, 30, false, closeDialog)
			destructiveButton(cp.DeleteSession, func() { closeDialog(); remove(key) })
		})
	})
}

func formField() s.Attr {
	return s.Of(s.Height(32), s.Padding(0, 10), s.Radius(8), s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairlineFirm), s.FontSize(13))
}

func clearSearch(query *myui.Signal[string], lang Lang) {
	myui.Show(func() bool { return query.Get() != "" }, func() {
		iconBtn(icClose, [2]string{"清除搜索", "Clear search"}[lang], func() { query.Set("") }).Style(s.Width(compactControl), s.Height(compactControl), s.Radius(6))
	})
}

func (a *App) settingsSearchField(query *myui.Signal[string], label func() string, width s.Attr) {
	myui.Row().Style(width, s.Align(s.Center), s.Gap(8), s.Height(32), s.Padding(0, 4, 0, 9), s.Radius(8), s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline)).Children(func() {
		glyph(icSearch, 14, colTextTertiary)
		myui.TextInputBase(query).Placeholder(label).Label(label).Style(s.Grow(1), s.MinWidth(0), s.Height(28), s.Padding(0), s.FontSize(13))
		clearSearch(query, a.lang.Peek())
	})
}

func menuSurface() s.Attr {
	return s.Of(s.Radius(10), s.Padding(4), s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm), s.Shadow(colMenuShadow))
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
	return s.Of(s.Height(30), s.Padding(0, 9), s.Radius(6), s.FontSize(13))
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
	myui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Justify(s.Center), s.Padding(20)).Children(func() { loadingMessage(label) })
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
