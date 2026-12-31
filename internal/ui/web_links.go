package ui

import (
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

var (
	webLinkDialogTitle   = [2]string{"打开链接？", "Open link?"}
	webLinkDialogHint    = [2]string{"链接文字不一定是它要去的地方", "Link text doesn't always match where it goes."}
	webLinkOpenLabel     = [2]string{"打开", "Open"}
	webLinkCopyLabel     = [2]string{"复制链接", "Copy link"}
	webLinkAlwaysLabel   = [2]string{"始终在浏览器打开此站", "Always open this site in browser"}
	convLinksGroup       = [2]string{"外部链接", "External links"}
	convAllowedHostTitle = [2]string{"直接打开的网站", "Sites opened directly"}
	convAllowedHostEmpty = [2]string{
		"点击对话中的网页链接时默认先确认。勾选「始终在浏览器打开此站」后，网站会显示在这里。",
		"Web links in chats ask before opening by default. Sites trusted with “Always open this site in browser” appear here.",
	}
	convAllowedHostSub = [2]string{
		"点击这些网站的链接时会直接用浏览器打开。",
		"Links to these sites open directly in your browser.",
	}
	convAllowedHostClearAll = [2]string{"全部清除", "Clear all"}
	convAllowedHostRemove   = [2]string{"移除 %s", "Remove %s"}
)

type webLinkConfirm struct {
	URL         string
	Host        string
	CanRemember bool
}

func (a *App) openWebLink(raw string) {
	a = a.shellApp()
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
		a.notifyToast(stringsFor(a.lang.Peek()).InvalidWebLink, "error")
		return
	}
	if (strings.EqualFold(u.Host, "github.com") || strings.EqualFold(u.Host, "www.github.com")) &&
		u.User == nil && u.RawQuery == "" && u.Fragment == "" {
		if _, ok := a.client.(repositoryClient); ok {
			if scope := a.activePanelScopePeek(); scope != "" {
				if link, err := protocol.GitHubURL("https://github.com" + u.EscapedPath()); err == nil {
					mode := layoutDesktop
					if a.ctx != nil {
						mode = classifyWidth(a.ctx.Size().Peek().Width)
					}
					a.panelSessionFor(scope).openGitHub(link)
					a.showInspector(mode)
					return
				}
			}
		}
	}
	host := client.NormalizeLinkHost(u)
	canRemember := host != "" && u.User == nil
	if canRemember && a.isLinkHostAllowed(host) {
		a.openExternalURL(raw)
		return
	}
	a.pendingWebLink.Set(webLinkConfirm{
		URL:         raw,
		Host:        host,
		CanRemember: canRemember,
	})
}

func (a *App) openExternalURL(raw string) {
	if a.ctx == nil {
		return
	}
	a.ctx.OpenURLThen(raw, func(err error) {
		if err != nil {
			a.setClientErr(err)
		}
	})
}

func (a *App) isLinkHostAllowed(host string) bool {
	if host == "" {
		return false
	}
	return slices.Contains(a.shellApp().appPrefs.Peek().AllowedLinkHosts, host)
}

func (a *App) allowLinkHost(host string) {
	if host == "" || a.isLinkHostAllowed(host) {
		return
	}
	a.updateAppPrefs(func(p *client.AppPrefs) {
		p.AllowedLinkHosts = append(slices.Clone(p.AllowedLinkHosts), host)
	})
}

func (a *App) removeAllowedLinkHost(host string) {
	a.updateAppPrefs(func(p *client.AppPrefs) {
		p.AllowedLinkHosts = slices.DeleteFunc(slices.Clone(p.AllowedLinkHosts), func(h string) bool {
			return h == host
		})
	})
}

func (a *App) clearAllowedLinkHosts() {
	if len(a.shellApp().appPrefs.Peek().AllowedLinkHosts) == 0 {
		return
	}
	a.updateAppPrefs(func(p *client.AppPrefs) {
		p.AllowedLinkHosts = nil
	})
}

func (a *App) webLinkDialog() {
	myui.DialogFor(a.pendingWebLink, func(req webLinkConfirm, panel myui.Element) {
		always := myui.NewSignal(false)
		closeDialog := func() { a.pendingWebLink.Set(webLinkConfirm{}) }
		btnH := pickerDimension(30, 38)
		styleDialogPanel(panel, 420, func() string { return webLinkDialogTitle[a.lang.Get()] })
		myui.Dynamic(func() {
			lang := a.lang.Get()
			cp := a.str()
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
				dialogTitle(webLinkDialogTitle[lang])
				iconBtn(icClose, cp.CloseHint, closeDialog)
			})
			myui.Text(webLinkDialogHint[lang]).Style(s.FontSize(13), s.TextColor(colTextSecondary))
			myui.ScrollView().Style(
				s.Width(s.Fill), s.MaxHeight(120), s.Padding(10, 12),
				s.Radius(rheaRadiusField), s.Background(colSurfaceSubtle),
				s.BorderWidth(1), s.BorderColor(colHairline),
			).Children(func() {
				myui.Text(req.URL).Selectable().Style(s.Font("monospace"), s.FontSize(12.5), s.Width(s.Fill))
			})
			if req.CanRemember && req.Host != "" {
				myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
					myui.Checkbox(always, webLinkAlwaysLabel[lang]).Style(s.FontSize(13), s.Cursor(s.CursorPointer))
					rheaPillBadge(req.Host, nil, colTextSecondary, colSurfaceSubtle, colHairline)
				})
			}
			myui.Row().Style(s.Direction(s.Horizontal), s.Width(s.Fill), s.Justify(s.End), s.Align(s.Center), s.Gap(8), s.Wrap(true), s.Padding(2, 0, 0, 0)).Children(func() {
				sizedActionBtn(cp.Cancel, btnH, false, closeDialog)
				sizedActionBtn(webLinkCopyLabel[lang], btnH, false, func() {
					if a.ctx != nil {
						a.ctx.Clipboard().SetText(req.URL)
					}
					a.notifyToast(a.strPeek().Copied, "success")
					closeDialog()
				})
				sizedActionBtn(webLinkOpenLabel[lang], btnH, true, func() {
					if always.Peek() && req.CanRemember && req.Host != "" {
						a.allowLinkHost(req.Host)
					}
					closeDialog()
					a.openExternalURL(req.URL)
				})
			})
		})
	})
}

func (a *App) settingsAllowedLinksCard() {
	myui.Column().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
		settingsSectionHeading(func() string { return convLinksGroup[a.lang.Get()] })
		myui.Column().Style(groupCard()).Children(func() {
			myui.Dynamic(func() {
				lang := a.lang.Get()
				hosts := a.appPrefs.Get().AllowedLinkHosts
				if len(hosts) == 0 {
					settingsDynamicRow(
						func() string { return convAllowedHostTitle[lang] },
						func() string { return convAllowedHostEmpty[lang] },
						false,
						func() {},
					)
					return
				}
				settingsDynamicRow(
					func() string { return convAllowedHostTitle[lang] },
					func() string { return convAllowedHostSub[lang] },
					true,
					func() {
						sizedActionBtn(convAllowedHostClearAll[lang], 30, false, a.clearAllowedLinkHosts)
					},
				)
				for i, host := range hosts {
					host := host
					bw := float32(1)
					if i == len(hosts)-1 {
						bw = 0
					}
					myui.Row().Style(
						s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
						s.MinHeight(42), s.Padding(6, 16), s.Gap(12),
						s.BorderWidth(0, 0, bw, 0), s.BorderColor(colHairline),
					).Children(func() {
						myui.Text(host).Style(s.Font("monospace"), s.FontSize(12.5), s.TextColor(s.Palette.Text), s.Grow(1), s.MinWidth(0))
						iconBtn(icClose, fmt.Sprintf(convAllowedHostRemove[lang], host), func() {
							a.removeAllowedLinkHost(host)
						}).Style(s.Width(compactControl), s.Height(compactControl), s.Radius(rheaRadiusKeycap)).Tooltip([2]string{"移除", "Remove"}[lang])
					})
				}
			})
		})
	})
}
