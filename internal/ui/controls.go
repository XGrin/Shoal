package ui

import (
	"math"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

const (
	pickerRowHeight      = 32
	minTargetSize        = 24
	compactControl       = 24
	toolbarControl       = 28
	mobileTouchTarget    = 44
	settingsRowHeight    = 48
	settingsDetailHeight = 56

	// Concentric Linear × macOS corner radius ladder (DIPs):
	// segmented track (10) - pad (2) = control (8);
	// menu/picker popover (12) - pad (4) = control (8).
	rheaRadiusKeycap   float32 = 6
	rheaRadiusControl  float32 = 8
	rheaRadiusField    float32 = 10
	rheaRadiusPopover  float32 = 12
	rheaRadiusPane     float32 = 14
	rheaRadiusComposer float32 = 16
)

// Shared Rhea overlay motion tokens. All UI transitions share one ease-out
// curve and track only paint/pose properties (plus Position on stacked toasts)
// so ReduceMotion suppresses movement/scaling while keeping fades crisp.
var rheaEaseOut = myui.CubicBezier(0.22, 1, 0.36, 1)

func dialogMotion() s.Attr {
	return s.Of(
		s.Enter(s.Opacity(0), s.Scale(.97)),
		s.Exit(s.Opacity(0), s.Scale(.97)),
		myui.Animate(&myui.Transition{
			Opacity:      true,
			Pose:         true,
			Animation:    myui.Animation{Duration: 170 * time.Millisecond, Ease: rheaEaseOut},
			ExitDuration: 110 * time.Millisecond,
		}),
	)
}

func popoverMotionFor(side myui.Side) s.Attr {
	enterShift, exitShift := s.Y(-4), s.Y(-3)
	switch side {
	case myui.SideTop:
		enterShift, exitShift = s.Y(4), s.Y(3)
	case myui.SideRight:
		enterShift, exitShift = s.X(-4), s.X(-3)
	case myui.SideLeft:
		enterShift, exitShift = s.X(4), s.X(3)
	}
	return s.Of(
		s.Enter(s.Opacity(0), enterShift, s.Scale(.98)),
		s.Exit(s.Opacity(0), exitShift, s.Scale(.98)),
		myui.Animate(&myui.Transition{
			Opacity:      true,
			Pose:         true,
			Flip:         true,
			Animation:    myui.Animation{Duration: 150 * time.Millisecond, Ease: rheaEaseOut},
			ExitDuration: 100 * time.Millisecond,
		}),
	)
}

func popoverMotion() s.Attr {
	return popoverMotionFor(myui.SideBottom)
}

func toastMotion() s.Attr {
	return s.Of(
		s.Enter(s.Opacity(0), s.Y(10), s.Scale(.97)),
		s.Exit(s.Opacity(0), s.Y(6), s.Scale(.97)),
		myui.Animate(&myui.Transition{
			Opacity:      true,
			Pose:         true,
			Position:     true,
			Animation:    myui.Animation{Duration: 180 * time.Millisecond, Ease: rheaEaseOut},
			ExitDuration: 120 * time.Millisecond,
		}),
	)
}

func tooltipMotion() s.Attr {
	return s.Of(
		s.Enter(s.Opacity(0), s.Y(3), s.Scale(.97)),
		s.Exit(s.Opacity(0)),
		myui.Animate(&myui.Transition{
			Opacity:      true,
			Pose:         true,
			Flip:         true,
			Animation:    myui.Animation{Duration: 120 * time.Millisecond, Ease: rheaEaseOut},
			ExitDuration: 80 * time.Millisecond,
		}),
	)
}

func dockRevealMotion() s.Attr {
	return s.Of(
		s.Enter(s.Collapse(true), s.Opacity(0), s.Y(4)),
		s.Exit(s.Collapse(true), s.Opacity(0), s.Y(4)),
		myui.Animate(&myui.Transition{
			Opacity:      true,
			Pose:         true,
			Animation:    myui.Animation{Duration: 200 * time.Millisecond, Ease: rheaEaseOut},
			ExitDuration: 150 * time.Millisecond,
		}),
	)
}

func collapseRevealMotion() s.Attr {
	return s.Of(
		s.Enter(s.Opacity(0), s.Collapse(true)),
		s.Exit(s.Opacity(0), s.Collapse(true)),
		myui.Animate(&myui.Transition{
			Opacity:      true,
			Animation:    myui.Animation{Duration: 220 * time.Millisecond, Ease: rheaEaseOut},
			ExitDuration: 160 * time.Millisecond,
		}),
	)
}

// pillEnterMotion animates pills appearing in a centered flex row.
// Omit s.Exit here: MyGo keeps an exiting node painting at its pre-removal rect
// while immediately re-centering sibling pills on top of it.
func pillEnterMotion() s.Attr {
	return s.Of(
		s.Enter(s.Y(6), s.Opacity(0)),
		myui.Animate(&myui.Transition{
			Opacity:   true,
			Pose:      true,
			Animation: myui.Animation{Duration: 200 * time.Millisecond, Ease: rheaEaseOut},
		}),
	)
}

func queueItemMotion() s.Attr {
	return s.Of(
		s.Enter(s.Collapse(true), s.Opacity(0), s.Y(4)),
		s.Exit(s.Collapse(true), s.Opacity(0)),
		myui.Animate(&myui.Transition{
			Opacity:      true,
			Pose:         true,
			Position:     true,
			Animation:    myui.Animation{Duration: 180 * time.Millisecond, Ease: rheaEaseOut},
			ExitDuration: 130 * time.Millisecond,
		}),
	)
}

func chipMotion() s.Attr {
	return s.Of(
		s.Enter(s.Scale(.9), s.Opacity(0)),
		s.Exit(s.Scale(.9), s.Opacity(0)),
		myui.Animate(&myui.Transition{
			Opacity:      true,
			Pose:         true,
			Position:     true,
			Animation:    myui.Animation{Duration: 180 * time.Millisecond, Ease: rheaEaseOut},
			ExitDuration: 120 * time.Millisecond,
		}),
	)
}

func viewFadeMotion() s.Attr {
	return s.Of(
		s.Enter(s.Opacity(0)),
		myui.Animate(&myui.Transition{
			Opacity:   true,
			Animation: myui.Animation{Duration: 150 * time.Millisecond, Ease: rheaEaseOut},
		}),
	)
}

func drilldownPageMotion() s.Attr {
	return s.Of(
		s.Enter(s.X(32), s.Opacity(0)),
		s.Exit(s.X(32), s.Opacity(0)),
		myui.Animate(&myui.Transition{
			Opacity:      true,
			Pose:         true,
			Animation:    myui.Animation{Duration: 220 * time.Millisecond, Ease: rheaEaseOut},
			ExitDuration: 140 * time.Millisecond,
		}),
	)
}

func hoverFadeMotion() s.Attr {
	return myui.Animate(&myui.Transition{
		Opacity:   true,
		Animation: myui.Animation{Duration: 140 * time.Millisecond, Ease: rheaEaseOut},
	})
}

func colorMotion() s.Attr {
	return myui.Animate(&myui.Transition{
		Colors:    true,
		Shadow:    true,
		Animation: myui.Animation{Duration: 150 * time.Millisecond, Ease: rheaEaseOut},
	})
}

func splitterHandleMotion() s.Attr {
	return myui.Animate(&myui.Transition{
		Colors:    true,
		Size:      true,
		Animation: myui.Animation{Duration: 140 * time.Millisecond, Ease: rheaEaseOut},
	})
}

func toolbarGroupMotion() s.Attr {
	return s.Of(
		s.Enter(s.Opacity(0), s.Scale(.95)),
		s.Exit(s.Opacity(0), s.Scale(.95)),
		myui.Animate(&myui.Transition{
			Opacity:      true,
			Pose:         true,
			Animation:    myui.Animation{Duration: 150 * time.Millisecond, Ease: rheaEaseOut},
			ExitDuration: 100 * time.Millisecond,
		}),
	)
}

func groupCard() s.Attr {
	return s.Of(
		s.Width(s.Fill), s.Radius(rheaRadiusPopover), s.Overflow(s.Clip),
		s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairline),
		s.Shadow(colCardShadow),
	)
}

func settingsHeader() s.Attr {
	return s.Of(s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12), s.MinHeight(32), s.Width(s.Fill), s.Wrap(true))
}

func settingsTitle(label string) {
	myui.Row().Style(s.MinHeight(32), s.Align(s.Center)).Children(func() {
		myui.Text(label).Role(myui.RoleHeading).Level(1).Style(s.FontSize(20), s.FontWeight(s.Semibold), s.MaxLines(1))
	})
}

func deviceBadge(label string) {
	rheaPillBadge(label, nil, colTextSecondary, colSurfaceSubtle, colHairline)
}

func softStatusBadge(label any, ic *myui.SVG, fg, bg s.Color) myui.Element {
	el := myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4),
		s.Height(20), s.Padding(0, 8), s.Radius(rheaRadiusKeycap),
		s.Background(bg),
		s.NoShrink(true),
	)
	el.Children(func() {
		if ic != nil {
			glyph(ic, 12, fg)
		}
		switch v := label.(type) {
		case string:
			myui.Text(v).Style(s.FontSize(11), s.FontWeight(s.Medium), s.FontFeatures("tnum"), s.TextColor(fg), s.NoWrap(true))
		case func() string:
			myui.Text(v).Style(s.FontSize(11), s.FontWeight(s.Medium), s.FontFeatures("tnum"), s.TextColor(fg), s.NoWrap(true))
		}
	})
	return el
}

func rheaPillBadge(label any, ic *myui.SVG, fg, bg, border s.Color) myui.Element {
	el := myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4),
		s.Height(20), s.Padding(0, 8), s.Radius(rheaRadiusKeycap),
		s.Background(bg), s.BorderWidth(1), s.BorderColor(border),
		s.NoShrink(true),
	)
	el.Children(func() {
		if ic != nil {
			glyph(ic, 12, fg)
		}
		switch v := label.(type) {
		case string:
			myui.Text(v).Style(s.FontSize(11), s.FontWeight(s.Medium), s.FontFeatures("tnum"), s.TextColor(fg), s.NoWrap(true))
		case func() string:
			myui.Text(v).Style(s.FontSize(11), s.FontWeight(s.Medium), s.FontFeatures("tnum"), s.TextColor(fg), s.NoWrap(true))
		}
	})
	return el
}

// rheaWrappingPillBadge keeps the Rhea status-badge styling while allowing long
// identity text (such as "project @ host") to wrap cleanly inside narrow cards.
func rheaWrappingPillBadge(label string, fg, bg, border s.Color) {
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center),
		s.MinHeight(20), s.Padding(2, 8), s.Radius(rheaRadiusKeycap),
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
		s.MinWidth(20), s.Height(20), s.Padding(0, 6), s.Radius(rheaRadiusKeycap),
		s.Align(s.Center), s.Justify(s.Center),
		s.Background(bg), s.BorderWidth(1), s.BorderColor(edge),
		s.NoShrink(true),
	).Children(func() {
		myui.Text(label).Style(s.FontSize(10.5), s.FontWeight(s.Medium), s.FontFeatures("tnum"), s.TextColor(ink), s.NoWrap(true))
	})
}

// hitTarget wraps a compact visual element inside a centered interactive
// container of at least minTargetSize×minTargetSize (24×24 DIP) to satisfy
// WCAG 2.2 SC 2.5.8 Target Size (Minimum) without enlarging visual chrome.
// Accessibility role, label, focusability, and hover/pressed feedback stay on
// the outer container so assistive tech and pointer hit-testing cover the full
// 24×24 DIP region.
func hitTarget(label any, onClick func(), visual func()) myui.Element {
	el := myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
		s.MinWidth(minTargetSize), s.MinHeight(minTargetSize),
		s.Radius(rheaRadiusKeycap), s.NoShrink(true),
		s.Hover(s.Background(colBarHover)),
		s.Pressed(s.Background(colBarPressed)),
		s.Cursor(s.CursorPointer),
	).Focusable().Role(myui.RoleButton).OnClick(onClick)
	switch v := label.(type) {
	case string:
		el.Label(v)
	case func() string:
		el.Label(v)
	}
	if visual != nil {
		el.Children(visual)
	}
	return el
}

func segmentedTabsTrack() s.Attr {
	return s.Of(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2),
		s.Height(30), s.Padding(2), s.Radius(rheaRadiusField),
		s.Background(colTabTrack), s.BorderWidth(1), s.BorderColor(colHairline), s.NoShrink(true),
	)
}

func segmentedTrackWithRole(fill bool, role myui.AccessRole, children func()) {
	st := segmentedTabsTrack()
	if fill {
		st = s.Of(st, s.Width(s.Fill))
	}
	myui.Row().Style(st).Role(role).Children(children)
}

func segmentedTrack(fill bool, children func()) {
	segmentedTrackWithRole(fill, myui.RoleTabList, children)
}

func segmentedRadioTrack(fill bool, children func()) {
	segmentedTrackWithRole(fill, myui.RoleRadioGroup, children)
}

func choiceState[V myui.BoolValue](el myui.Element, role myui.AccessRole, active V) myui.Element {
	el.Role(role)
	if role == myui.RoleRadio {
		return el.Checked(active)
	}
	return el.AccessSelected(active)
}

func segmentedChoiceWithRole(label string, active, fill bool, role myui.AccessRole, onClick func()) {
	st := s.Of(
		s.MinWidth(minTargetSize), s.Height(minTargetSize), s.Padding(0, 10), s.Radius(rheaRadiusControl),
		s.Align(s.Center), s.Justify(s.Center),
		s.Cursor(s.CursorPointer),
		colorMotion(),
	)
	if fill {
		st = s.Of(st, s.Grow(1))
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
	el := choiceState(myui.Row().Style(st).Focusable().Label(label).OnClick(onClick), role, active)
	el.Children(func() {
		myui.Text(label).Style(s.FontSize(12), s.FontWeight(w), s.TextColor(fg), s.NoWrap(true), colorMotion())
	})
}

func segmentedChoice(label string, active, fill bool, onClick func()) {
	segmentedChoiceWithRole(label, active, fill, myui.RoleTab, onClick)
}

func segmentedRadioChoice(label string, active, fill bool, onClick func()) {
	segmentedChoiceWithRole(label, active, fill, myui.RoleRadio, onClick)
}

func rheaSkeletonBar(width, height float32) {
	radius := min(rheaRadiusKeycap, height/2)
	st := s.Of(s.Height(height), s.MaxWidth(s.Fill))
	if width > 0 {
		st = s.Of(st, s.Width(width))
	} else {
		st = s.Of(st, s.Width(s.Fill))
	}
	myui.Box().Style(st).Draw(func(p *myui.Painter, r myui.Rect) {
		alpha := float32(1)
		if !p.ReduceMotion() {
			const period = float64(1500 * time.Millisecond)
			phase := float64(p.Now().UnixNano()%int64(period)) / period * 2 * math.Pi
			alpha = 0.55 + 0.45*float32(0.5+0.5*math.Cos(phase))
			p.RepaintAfter(33 * time.Millisecond)
		}
		p.Fill(r, colSurfaceSubtle.Alpha(alpha), radius)
	})
}

func segmentedTabWithRole(label func() string, active func() bool, role myui.AccessRole, onClick func()) myui.Element {
	el := choiceState(myui.Row().Style(colorMotion(), s.Dynamic(func() s.Attr {
		if active() {
			return s.Of(
				s.MinWidth(minTargetSize), s.Height(minTargetSize), s.Padding(0, 10), s.Radius(rheaRadiusControl),
				s.Align(s.Center), s.Justify(s.Center),
				s.Background(colTabActive), s.Shadow(colTabShadow),
				s.Cursor(s.CursorPointer), s.NoShrink(true),
			)
		}
		return s.Of(
			s.MinWidth(minTargetSize), s.Height(minTargetSize), s.Padding(0, 10), s.Radius(rheaRadiusControl),
			s.Align(s.Center), s.Justify(s.Center),
			s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
			s.Cursor(s.CursorPointer), s.NoShrink(true),
		)
	})).Focusable().Label(label).OnClick(onClick), role, active)
	el.Children(func() {
		myui.Text(label).Style(colorMotion(), s.Dynamic(func() s.Attr {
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

// segmentedTab is one choice of a segmented tab track, active as active says.
func segmentedTab(label func() string, active func() bool, onClick func()) myui.Element {
	return segmentedTabWithRole(label, active, myui.RoleTab, onClick)
}

// segmentedRadio is one radio-style choice of a segmented radio track, active as active says.
func segmentedRadio(label func() string, active func() bool, onClick func()) myui.Element {
	return segmentedTabWithRole(label, active, myui.RoleRadio, onClick)
}

// buttonTier classifies Shoal's unified 4-tier button system:
//   - buttonGhost: borderless chrome/inline lightweight actions
//   - buttonSecondary: elevated white/dark-raised default workhorse actions
//   - buttonPrimary: single solid CTA per viewport with dedicated disabled tokens
//   - buttonDestructive: restrained danger-tinted actions
type buttonTier int

const (
	buttonGhost buttonTier = iota
	buttonSecondary
	buttonPrimary
	buttonDestructive
)

func buttonInkFor(tier buttonTier) s.Color {
	switch tier {
	case buttonGhost:
		return colTextSecondary
	case buttonPrimary:
		return colPrimaryInk
	case buttonDestructive:
		return s.Palette.Danger
	default:
		return s.Palette.Text
	}
}

func buttonTextAttr(tier buttonTier, fontSize float32) s.Attr {
	fg := buttonInkFor(tier)
	if tier == buttonPrimary {
		return s.Of(
			s.FontSize(fontSize), s.FontWeight(s.Medium), s.TextColor(fg),
			s.Disabled(s.TextColor(colPrimaryDisabledInk)),
			s.NoWrap(true),
		)
	}
	return s.Of(s.FontSize(fontSize), s.FontWeight(s.Medium), s.TextColor(fg), s.NoWrap(true))
}

func buttonBase(tier buttonTier, label any, height float32, onClick func()) (myui.Element, s.Color) {
	fg := buttonInkFor(tier)
	attrs := []s.Attr{
		s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
		s.Radius(rheaRadiusControl), s.NoShrink(true),
		s.Cursor(s.CursorPointer), colorMotion(),
	}
	if height > 0 {
		attrs = append(attrs, s.Height(height), s.Padding(0, 12))
	}
	switch tier {
	case buttonGhost:
		attrs = append(attrs,
			s.Background(s.Transparent),
			s.Hover(s.Background(colRowHover)),
			s.Pressed(s.Background(colBarPressed)),
			s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)),
		)
	case buttonSecondary:
		attrs = append(attrs,
			s.Background(colSecondaryBtnBg),
			s.BorderWidth(1), s.BorderColor(colSecondaryBtnBorder),
			s.Shadow(colSecondaryBtnShadow),
			s.Hover(s.Background(colSecondaryBtnHover)),
			s.Pressed(s.Background(colSecondaryBtnPressed)),
			s.Disabled(s.Opacity(0.48), s.Shadow(s.BoxShadow{}), s.Cursor(s.CursorDefault)),
		)
	case buttonPrimary:
		// Opt out of MyGo's automatic 0.5 disabled dimming via s.Opacity(1) so
		// disabled primary actions render with crisp dedicated neutral tokens.
		attrs = append(attrs,
			s.Background(colPrimaryBg),
			s.BorderWidth(1), s.BorderColor(colPrimaryBg),
			s.Hover(s.Background(colPrimaryHover), s.BorderColor(colPrimaryHover)),
			s.Pressed(s.Opacity(0.84)),
			s.Disabled(
				s.Opacity(1),
				s.Background(colPrimaryDisabledBg),
				s.BorderColor(colPrimaryDisabledBorder),
				s.Cursor(s.CursorDefault),
			),
		)
	case buttonDestructive:
		attrs = append(attrs,
			s.Background(colDangerWash),
			s.BorderWidth(1), s.BorderColor(colDangerBorder),
			s.Hover(s.Background(colDangerWashHover), s.BorderColor(s.Palette.Danger.Alpha(0.40))),
			s.Pressed(s.Background(colDangerWashPressed)),
			s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)),
		)
	}
	b := myui.Row().Style(attrs...).Focusable().Role(myui.RoleButton).OnClick(onClick)
	switch v := label.(type) {
	case string:
		b.Label(v)
	case func() string:
		b.Label(v)
	}
	return b, fg
}

func actionButtonBase(label string, height float32, primary bool, onClick func()) (myui.Element, buttonTier) {
	tier := buttonSecondary
	if primary {
		tier = buttonPrimary
	}
	b, _ := buttonBase(tier, label, height, onClick)
	return b, tier
}

// actionBtnChildren fills an actionButtonBase row with an optional leading
// glyph/spinner followed by its 12pt medium label.
func actionBtnChildren(b myui.Element, tier buttonTier, label string, leading func()) {
	if leading != nil {
		b.Style(s.Gap(6))
	}
	b.Children(func() {
		if leading != nil {
			leading()
		}
		myui.Text(label).Style(buttonTextAttr(tier, 12))
	})
}

func sizedActionBtn(label string, height float32, primary bool, onClick func()) myui.Element {
	b, tier := actionButtonBase(label, height, primary, onClick)
	actionBtnChildren(b, tier, label, nil)
	return b
}

func formAction(label string, primary bool, click func()) myui.Element {
	return sizedActionBtn(label, pickerDimension(30, mobileTouchTarget), primary, click)
}

func addButton(label string, height float32, click func()) {
	b, fg := buttonBase(buttonSecondary, label, pickerDimension(height, mobileTouchTarget), click)
	b.Style(s.Gap(6), s.Padding(0, 12)).Children(func() {
		glyph(icPlus, 14, fg)
		myui.Text(label).Style(buttonTextAttr(buttonSecondary, 12.5))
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
	}), s.Padding(20), s.Radius(rheaRadiusPane), s.Gap(16), s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm), s.Shadow(colMenuShadow), dialogMotion())
}

// styleDialogPanel applies the shared dialog surface and accessible name
// to a DialogBase or DialogFor panel so RoleDialog always exposes a non-empty Name.
func styleDialogPanel[V myui.StringValue](panel myui.Element, width float32, label V) myui.Element {
	return panel.Style(dialogSurface(width)).Label(label)
}

// dialogTitle renders a modal dialog heading with RoleHeading (level 2).
func dialogTitle[V myui.StringValue](label V) myui.Element {
	return myui.Text(label).Role(myui.RoleHeading).Level(2).Style(s.FontSize(15), s.FontWeight(s.Semibold))
}

func destructiveButton(label string, click func()) myui.Element {
	b, _ := buttonBase(buttonDestructive, label, 30, click)
	b.Style(s.Padding(0, 12)).Children(func() {
		myui.Text(label).Style(buttonTextAttr(buttonDestructive, 12.5))
	})
	return b
}

func dangerActionBtn(label string, onClick func()) {
	b, _ := buttonBase(buttonDestructive, label, 28, onClick)
	b.Style(s.Padding(0, 12)).Children(func() {
		myui.Text(label).Style(buttonTextAttr(buttonDestructive, 12))
	})
}

func quietActionPill(label string, active bool, onClick func()) myui.Element {
	el, tier := actionButtonBase(label, 0, active, onClick)
	el.Style(s.MinHeight(28), s.Padding(4, 12)).Children(func() {
		myui.Text(label).Style(buttonTextAttr(tier, 12))
	})
	return el
}

func panelButton(label string, click func()) myui.Element {
	el, _ := buttonBase(buttonGhost, label, 0, click)
	el.Style(s.Padding(4, 8), s.MinHeight(compactControl)).Children(func() {
		myui.Text(label).Style(buttonTextAttr(buttonGhost, 12))
	})
	return el
}

// focusableButton creates a keyboard-focusable button row with pointer cursor
// and button semantics so callers inherit Tab reachability by default.
func focusableButton(label string, onClick func()) myui.Element {
	return myui.Row().Style(s.Cursor(s.CursorPointer)).
		Focusable().Role(myui.RoleButton).Label(label).OnClick(onClick)
}

// compactTextButton creates a compact Rhea-styled focusable button (e.g. breadcrumbs
// and inline queue actions) with consistent keycap radius, 24 DIP minimum target size,
// and hover/pressed feedback.
func compactTextButton(label string, onClick func(), attrs ...s.Attr) myui.Element {
	btn := focusableButton(label, onClick).Style(
		s.Align(s.Center), s.Justify(s.Center),
		s.MinWidth(minTargetSize), s.MinHeight(minTargetSize),
		s.Padding(0, 6), s.Radius(rheaRadiusKeycap),
		s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
		s.Disabled(s.Opacity(.45), s.Cursor(s.CursorDefault)),
	)
	if len(attrs) > 0 {
		btn.Style(attrs...)
	}
	return btn
}

// tristateCheckbox renders a focusable 15x15 square checkbox centered inside a
// 24x24 DIP hit target exposing RoleCheckBox, Checked, AccessMixed, and an
// optional localized mixed-state description.
func tristateCheckbox(checked, mixed bool, label, mixedDesc string, onClick func()) myui.Element {
	box := myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
		s.Width(minTargetSize), s.Height(minTargetSize),
		s.Radius(rheaRadiusKeycap), s.NoShrink(true),
		s.Hover(s.Background(colBarHover)), s.Pressed(s.Background(colBarPressed)),
		s.Cursor(s.CursorPointer),
	).Focusable().Role(myui.RoleCheckBox).Checked(checked).AccessMixed(mixed).Label(label).OnClick(onClick)
	if mixed && mixedDesc != "" {
		box.Description(mixedDesc)
	}
	box.Children(func() {
		myui.Row().Style(
			s.Width(15), s.Height(15), s.Radius(4), s.NoShrink(true),
			s.Align(s.Center), s.Justify(s.Center),
			s.When(checked || mixed, s.Background(colPrimaryBg), s.BorderWidth(1), s.BorderColor(colPrimaryBg)),
			s.When(!checked && !mixed, s.Background(s.Transparent), s.BorderWidth(1), s.BorderColor(colControlBorder)),
		).Children(func() {
			if checked {
				glyph(icCheck, 10, colPrimaryInk)
			} else if mixed {
				glyph(icMinus, 10, colPrimaryInk)
			}
		})
	})
	return box
}

// disclosureHeader renders a focusable collapsible section header exposing Expanded state.
func disclosureHeader(label string, expanded func() bool, onToggle func(), attrs ...s.Attr) myui.Element {
	el := focusableButton(label, onToggle).Expanded(expanded).Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
		s.Width(s.Fill), s.NoShrink(true), s.Radius(rheaRadiusControl),
		s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
	)
	if len(attrs) > 0 {
		el.Style(attrs...)
	}
	return el
}

type horizontalResizeDividerConfig struct {
	width    float32
	label    func() string
	visible  func() bool
	dragging *myui.Signal[bool]
	invert   bool // true when the resized pane sits to the right of the divider
	current  func() float32
	minWidth float32
	maxWidth func() float32
	defaultW float32
	clamp    func(w float32) float32
	setWidth func(w float32)
}

// horizontalResizeDivider renders a keyboard-operable and pointer-draggable horizontal
// resize splitter with RoleSplitter, Hidden visibility, and Left/Right/Home/End/Enter support.
func horizontalResizeDivider(cfg horizontalResizeDividerConfig) {
	divHovered := myui.NewSignal(false)
	divFocused := myui.NewSignal(false)
	isVisible := func() bool {
		return cfg.visible == nil || cfg.visible()
	}
	sign := float32(1)
	if cfg.invert {
		sign = -1
	}
	var dragStartX, dragStartW float32
	divider := myui.Row().Style(
		s.Width(cfg.width), s.Height(s.Fill), s.NoShrink(true),
		s.Align(s.Center), s.Justify(s.Center),
		s.Cursor(s.CursorResizeEW),
	).Hidden(func() bool { return !isVisible() }).
		Focusable().Role(myui.RoleSplitter).
		Label(cfg.label).
		OnHover(divHovered.Set).
		OnFocus(divFocused.Set).
		OnKey(func(ev myui.KeyEvent) bool {
			if ev.Mods != 0 || !myui.Untrack(isVisible) {
				return false
			}
			const step float32 = 16
			cur := cfg.clamp(cfg.current())
			switch ev.Key {
			case myui.KeyLeft:
				cfg.setWidth(cfg.clamp(cur - sign*step))
				return true
			case myui.KeyRight:
				cfg.setWidth(cfg.clamp(cur + sign*step))
				return true
			case myui.KeyHome:
				cfg.setWidth(cfg.clamp(cfg.minWidth))
				return true
			case myui.KeyEnd:
				cfg.setWidth(cfg.clamp(cfg.maxWidth()))
				return true
			case myui.KeyEnter:
				cfg.setWidth(cfg.clamp(cfg.defaultW))
				return true
			}
			return false
		}).
		OnPointer(func(ev myui.PointerEvent) {
			switch ev.Kind {
			case myui.PointerPress:
				if ev.Button != 0 || !myui.Untrack(isVisible) {
					return
				}
				if ev.Clicks >= 2 {
					cfg.setWidth(cfg.clamp(cfg.defaultW))
					return
				}
				dragStartX = ev.Window.X
				dragStartW = cfg.clamp(cfg.current())
				cfg.dragging.Set(true)
			case myui.PointerMove:
				if !cfg.dragging.Peek() || !myui.Untrack(isVisible) {
					return
				}
				cfg.setWidth(cfg.clamp(dragStartW + sign*(ev.Window.X-dragStartX)))
			case myui.PointerRelease, myui.PointerCancel:
				if cfg.dragging.Peek() {
					cfg.dragging.Set(false)
				}
			}
		})
	divider.Children(func() {
		myui.Box().Style(splitterHandleMotion(), s.Dynamic(func() s.Attr {
			if cfg.dragging.Get() {
				return s.Of(s.Width(2), s.Height(48), s.Radius(1), s.Background(s.Palette.Accent))
			}
			if divHovered.Get() || divFocused.Get() {
				return s.Of(s.Width(2), s.Height(40), s.Radius(1), s.Background(colHairlineFirm))
			}
			return s.Of(s.Width(0), s.Height(0))
		}))
	})
}

func formField() s.Attr {
	return s.Of(
		s.Height(32), s.Padding(0, 12), s.Radius(rheaRadiusField),
		s.Background(colCanvasSubtle), s.BorderWidth(1), s.BorderColor(colControlBorder),
		s.Focused(s.BorderColor(colFocusBorder)), s.FontSize(13),
	)
}

// bindFieldError links one or more form controls to a rendered formErrorText
// element via aria-errormessage (WCAG 3.3.1) so assistive technologies read the
// error reason when focused without double-announcing alongside RoleAlert.
func bindFieldError(errEl myui.Element, controls ...myui.Element) myui.Element {
	for _, el := range controls {
		el.ErrorMessage(errEl)
	}
	return errEl
}

// bindFieldInvalid marks a form control's value as invalid (WCAG 3.3.1) without
// emitting a separate announcement when a formErrorText RoleAlert is rendered.
func bindFieldInvalid[V myui.BoolValue](el myui.Element, invalid V) myui.Element {
	return el.Invalid(invalid)
}

// liveStatus marks an element as a polite status live region (WCAG 4.1.3).
func liveStatus(el myui.Element) myui.Element {
	return el.Role(myui.RoleStatus)
}

// liveAlert marks an element as an assertive alert live region (WCAG 3.3.1 / 4.1.3).
func liveAlert(el myui.Element) myui.Element {
	return el.Role(myui.RoleAlert)
}

// formErrorText renders inline form validation copy with RoleAlert and Rhea danger styling.
func formErrorText[V myui.StringValue](msg V) myui.Element {
	return liveAlert(myui.Text(msg)).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
}

// announceStatus asks assistive technologies to read a non-empty status message
// politely without moving keyboard focus (WCAG 4.1.3).
func announceStatus(ctx *myui.Context, msg string) {
	msg = strings.TrimSpace(msg)
	if ctx == nil || msg == "" {
		return
	}
	ctx.Announce(msg)
}

// statusAnnouncer coalesces rapid continuous status updates (such as zoom or
// live filtering) into a single polite screen-reader announcement after delay.
type statusAnnouncer struct {
	ctx      *myui.Context
	delay    time.Duration
	cancel   func()
	lastSent string
}

func newStatusAnnouncer(delay time.Duration) *statusAnnouncer {
	a := &statusAnnouncer{
		ctx:   myui.Current(),
		delay: delay,
	}
	myui.OnCleanup(a.Cancel)
	return a
}

// Say schedules msg to be announced after the debounce delay, replacing any
// previously queued message so rapid actions do not pile up stale announcements.
func (a *statusAnnouncer) Say(msg string) {
	if a == nil {
		return
	}
	msg = strings.TrimSpace(msg)
	if a.cancel != nil {
		a.cancel()
		a.cancel = nil
	}
	if msg == "" || a.ctx == nil {
		return
	}
	if a.delay <= 0 {
		a.lastSent = msg
		a.ctx.Announce(msg)
		return
	}
	a.cancel = a.ctx.After(a.delay, func() {
		a.cancel = nil
		a.lastSent = msg
		a.ctx.Announce(msg)
	})
}

// SayIfChanged schedules msg only when it differs from the last announced text.
func (a *statusAnnouncer) SayIfChanged(msg string) {
	if a == nil {
		return
	}
	msg = strings.TrimSpace(msg)
	if msg == "" || msg == a.lastSent {
		return
	}
	a.Say(msg)
}

// Cancel drops any pending debounced announcement and resets deduplication state.
func (a *statusAnnouncer) Cancel() {
	if a == nil {
		return
	}
	if a.cancel != nil {
		a.cancel()
		a.cancel = nil
	}
	a.lastSent = ""
}

func clearSearch(query *myui.Signal[string], lang Lang) {
	myui.Show(func() bool { return query.Get() != "" }, func() {
		iconBtn(icClose, [2]string{"清除搜索", "Clear search"}[lang], func() { query.Set("") }).Style(s.Width(compactControl), s.Height(compactControl), s.Radius(rheaRadiusKeycap))
	})
}

func (a *App) settingsSearchField(query *myui.Signal[string], label func() string, width s.Attr) {
	myui.Row().Style(
		width, s.Align(s.Center), s.Gap(8), s.Height(32), s.Padding(0, 4, 0, 8),
		s.Radius(rheaRadiusField), s.Background(colCanvasSubtle),
		s.BorderWidth(1), s.BorderColor(colControlBorder),
		s.FocusWithin(s.BorderColor(colFocusBorder)),
	).Children(func() {
		glyph(icSearch, 14, colTextTertiary)
		myui.TextInputBase(query).Placeholder(label).Label(label).Style(s.Grow(1), s.MinWidth(0), s.Height(28), s.Padding(0), s.FontSize(13))
		clearSearch(query, a.lang.Peek())
	})
}

func menuSurface() s.Attr {
	return s.Of(s.Radius(rheaRadiusPopover), s.Padding(4), s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm), s.Shadow(colMenuShadow))
}
func pickerSurface() s.Attr {
	return s.Of(menuSurface(), s.Padding(4), s.Gap(2))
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
	return s.Of(s.Height(32), s.Padding(0, 8), s.Radius(rheaRadiusControl), s.FontSize(13))
}

func embeddedSearch(query *myui.Signal[string], label func() string, lang Lang, topRule bool) *myui.TextInputElement {
	var field *myui.TextInputElement
	var top float32
	if topRule {
		top = 1
	}
	myui.Row().Style(s.Align(s.Center), s.Height(pickerDimension(36, 48)), s.Width(s.Fill), s.NoShrink(true), s.Gap(8), s.Padding(0, 8, 0, 12), s.BorderWidth(top, 0, 1, 0), s.BorderColor(colHairline)).Children(func() {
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

func emptyIconBadge(icon *myui.SVG) {
	myui.Row().Style(
		s.Width(36), s.Height(36), s.Radius(rheaRadiusField),
		s.Align(s.Center), s.Justify(s.Center),
		s.Background(colCanvasSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
		s.NoShrink(true),
	).Children(func() {
		glyph(icon, 16, colTextSecondary)
	})
}

func emptyMessage[V myui.StringValue](icon *myui.SVG, title V, detail string) {
	emptyIconBadge(icon)
	myui.Text(title).Style(s.FontSize(13.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.TextAlign(s.Center))
	if detail != "" {
		myui.Text(detail).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.TextAlign(s.Center), s.MaxWidth(320))
	}
}

// loadingMessage marks a panel waiting on host data with the muted progress
// spinner; the accent spinner is the running agent's mark.
func loadingMessage(label string) {
	liveStatus(myui.Row().Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(8), s.Width(s.Fill)).Label(label)).Busy(true).Children(func() {
		myui.Spinner().Label(label).Style(s.Width(16), s.Height(16))
		myui.Text(label).Style(s.FontSize(12), s.TextColor(colTextSecondary))
	})
}

func panelLoading(label string) {
	myui.Column().Busy(true).Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(20), s.Gap(14)).Children(func() {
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
		btn.Disabled(busy).Busy(busy)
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
		liveAlert(myui.Column().Style(s.Align(s.Center), s.Gap(4), s.MaxWidth(280))).Children(func() {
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
		liveAlert(myui.Column().Style(s.Align(s.Center), s.Gap(2), s.MaxWidth(246))).Children(func() {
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
			liveAlert(myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2))).Children(func() {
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

// hoverFocusReveal returns a reactive reader that is true when hover-gated
// controls inside container should be visible: on NoHover (touch) devices, when
// hovered, when keyboard focus is within container, or when always (if non-nil)
// returns true. It relies on Element.FocusWithin rather than OnFocus so it
// never clobbers callers' OnFocus handlers.
func hoverFocusReveal(container myui.Element, hovered func() bool, always func() bool) func() bool {
	ctx := myui.Current()
	return func() bool {
		if ctx.Preferences().NoHover {
			return true
		}
		if always != nil && always() {
			return true
		}
		if hovered != nil && hovered() {
			return true
		}
		return container.Valid() && container.FocusWithin()
	}
}

// focusRevealOpacity fades an always-mounted focusable control between 0 and 1
// according to revealed, while ensuring s.FocusVisible(s.Opacity(1)) keeps the
// control immediately visible whenever keyboard focus lands on it.
func focusRevealOpacity(revealed func() bool) s.Attr {
	return s.Of(
		hoverFadeMotion(),
		s.Opacity(func() float32 {
			if revealed() {
				return 1
			}
			return 0
		}),
		s.FocusVisible(s.Opacity(1)),
	)
}
