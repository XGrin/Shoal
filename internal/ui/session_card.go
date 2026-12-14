package ui

import (
	"time"

	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"

	"github.com/XGrin/Shoal/internal/client"
)

// sessionCard is the hover card of a session row, after Zeron's session card: the title,
// then when the session was active and where it lives, an icon and a line each.
func (a *App) sessionCard(panel myui.Element, sess client.Session, ws client.Workspace, host client.Host, now func() time.Time) {
	device := icServer
	if host.Kind == client.HostLocal {
		device = icLaptop
	}
	panel.Style(s.Of(menuSurface(), s.Width(284), s.Padding(12), s.Gap(8)),
		s.Enter(s.Opacity(0), s.Y(-3), s.Scale(.985)), s.Exit(s.Opacity(0)),
		myui.Animate(&myui.Transition{Animation: myui.Animation{Duration: 150 * time.Millisecond, Ease: myui.EaseOut}, ExitDuration: 100 * time.Millisecond})).
		Children(func() {
			myui.Text(func() string { return displaySessionTitle(a.str(), sess.Title) }).
				Style(s.FontSize(13), s.FontWeight(s.Medium), s.MaxLines(3), s.Width(s.Fill))
			myui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				cardLine(icClock, func() string { return formatSessionElapsed(sess, now(), a.lang.Get()) })
				cardLine(device, func() string { return host.Name })
				cardLine(icFolder, func() string {
					if ws.Name != "" {
						return ws.Name
					}
					return a.str().NoProject
				})
				if sess.Branch != "" {
					cardLine(icGitBranch, func() string { return sess.Branch })
				}
			})
		})
}

func cardLine(icon *myui.SVG, text func() string) {
	myui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
		glyph(icon, 12, colTextTertiary)
		myui.Text(text).Style(s.FontSize(11), s.TextColor(colTextSecondary), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
	})
}
