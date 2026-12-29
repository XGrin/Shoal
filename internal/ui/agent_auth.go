package ui

import (
	"fmt"
	"strings"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

type loginGuideTarget struct {
	hostID   string
	provider client.Provider
	expired  bool
}

var (
	authSidebarSettingsCopy   = [2]string{"设置 ›", "Settings ›"}
	authSidebarNeedLoginZH    = " 需要登录"
	authSidebarNeedLoginEN    = " need login"
	authSidebarNeedLoginENOne = " needs login"

	authStatusNeedLogin       = [2]string{"需登录", "Sign in required"}
	authStatusNeedLoginSub    = [2]string{"需登录 · 尚未登录账号", "Sign in required · Not signed in"}
	authStatusExpiredSub      = [2]string{"需登录 · 凭据已过期", "Sign in required · Session expired"}
	authStatusUnconfigured    = [2]string{"未配置厂商", "Provider not configured"}
	authStatusUnconfiguredSub = [2]string{"未配置厂商 · 未检测到可用模型", "Provider not configured · No available models"}
	authStatusUpdateFmt       = [2]string{"可更新至 %s", "Update to %s"}
	authStatusInstallFailed   = [2]string{"安装失败", "Install failed"}

	authBtnLogin        = [2]string{"登录", "Sign in"}
	authBtnConfigure    = [2]string{"配置", "Configure"}
	authBtnUpdate       = [2]string{"更新", "Update"}
	authBtnUpdating     = [2]string{"更新中…", "Updating…"}
	authBtnRetryInstall = [2]string{"重试安装", "Retry install"}
	authBtnRecheck      = [2]string{"重新检测", "Re-check"}
	authBtnRecheckDone  = [2]string{"我已登录，重新检测", "I've signed in, re-check"}
	authBtnOpenTerminal = [2]string{"在终端中打开", "Open in terminal"}
	authBtnOpenTermFull = [2]string{"在终端中打开登录", "Open login in terminal"}
	authBtnCopyLoginCmd = [2]string{"复制登录命令", "Copy login command"}
	authBtnLoginGuide   = [2]string{"登录引导", "Sign-in guide"}
	authBtnRetryTurn    = [2]string{"重试本回合", "Retry turn"}

	authFooterHint       = [2]string{"已在终端自行安装或登录？", "Already installed or signed in from your terminal?"}
	authNoAgentsTitle    = [2]string{"还没有智能体", "No agents installed yet"}
	authNoAgentsBody     = [2]string{"装一个就能开始；在终端装好的点重新检测。", "Install one below to get started, or re-check if you already installed one in your terminal."}
	authInstalledHeading = [2]string{"已安装", "Installed"}

	authPickerLoginTitleFmt  = [2]string{"登录 %s 以开始使用", "Sign in to %s to get started"}
	authPickerConfigTitleFmt = [2]string{"配置 %s 以开始使用", "Configure %s to get started"}
	authPickerZeroCredSub    = [2]string{"Shoal 不会获取你的凭据，登录在终端由 CLI 完成。", "Shoal never accesses your credentials. Sign-in runs in your terminal via the CLI."}

	authDialogLoginTitleFmt  = [2]string{"登录 %s", "Sign in to %s"}
	authDialogConfigTitleFmt = [2]string{"配置 %s", "Configure %s"}
	authDialogZeroCredSubFmt = [2]string{"%s · Shoal 不会获取或存储你的凭据", "%s · Shoal never accesses or stores your credentials"}
	authDialogRunCmdLabel    = [2]string{"在终端执行登录命令", "Run this command in your terminal"}
	authDialogNoteBaseFmt    = [2]string{"登录完全在你的终端中由 %s CLI 完成。", "Sign-in runs entirely in your terminal via the %s CLI."}
	authDialogNoteDeviceFmt  = [2]string{"无浏览器或远程 SSH 环境可使用 %s（设备码登录）。", "In headless or remote SSH environments, run %s for device-code sign-in."}
	authDialogNoteLogoutFmt  = [2]string{"若本地凭据损坏，可先执行 %s 后重登。", "If local credentials are corrupted, run %s first and sign in again."}
	authDialogWaiting        = [2]string{"等待完成登录…", "Waiting for sign-in…"}
	authDialogChecking       = [2]string{"正在检测登录态…", "Checking sign-in status…"}
	authDialogStillUnauth    = [2]string{"仍未检测到登录，请先在终端完成登录", "Still not signed in. Finish login in your terminal first."}
	authDialogReadyToastFmt  = [2]string{"%s 已就绪", "%s is ready"}

	authMobileRemoteSubFmt   = [2]string{"%s · 远程主机", "%s · Remote host"}
	authMobileZeroCredNotice = [2]string{
		"Shoal 不会获取你的凭据。移动端不包含本地 Agent CLI，请在远程主机终端中完成登录。",
		"Shoal never accesses your credentials. Mobile does not bundle local Agent CLIs — finish sign-in in your remote host terminal.",
	}
	authMobileDeviceHintPre = [2]string{"远程无浏览器环境可使用 ", "For headless remote hosts, run "}
	authMobileDeviceHintSuf = [2]string{"（设备码登录）。", " (device-code sign-in)."}

	authExpiredTitleFmt   = [2]string{"%s 认证已失效", "%s authentication expired"}
	authExpiredBodySimple = [2]string{"登录凭据已过期或无效，请重新登录后重试。", "Your login credentials expired or are invalid. Sign in again and retry."}
	authExpiredBodyPre    = [2]string{"登录凭据已过期，请重新登录后重试；若本地凭据损坏可先在终端执行 ", "Your credentials expired. Sign in again and retry; if local credentials are damaged, run "}
	authExpiredBodySuf    = [2]string{" 清除。", " first to clear them."}
)

func providerTagline(p client.Provider, lang Lang) string {
	switch p {
	case client.ProviderCodex:
		return [2]string{"OpenAI 终端编程智能体", "OpenAI terminal coding agent"}[lang]
	case client.ProviderClaude:
		return [2]string{"Anthropic 代码协作智能体", "Anthropic coding agent"}[lang]
	case client.ProviderPi:
		return [2]string{"轻量多厂商编程智能体", "Lightweight multi-provider coding agent"}[lang]
	default:
		return ""
	}
}

func providerLoginCommand(cap client.ProviderCapability) string {
	if cmd := strings.TrimSpace(cap.LoginCommand); cmd != "" {
		return cmd
	}
	return protocol.ProviderDefaults(cap.Provider).LoginCommand
}

func providerLogoutCommand(cap client.ProviderCapability) string {
	if cmd := strings.TrimSpace(cap.LogoutCommand); cmd != "" {
		return cmd
	}
	return protocol.ProviderDefaults(cap.Provider).LogoutCommand
}

func providerDeviceLoginCommand(cap client.ProviderCapability) string {
	if cmd := strings.TrimSpace(cap.DeviceLoginCommand); cmd != "" {
		return cmd
	}
	return protocol.ProviderDefaults(cap.Provider).DeviceLoginCommand
}

func providerNeedsAuth(cap client.ProviderCapability) bool {
	return cap.Available && cap.AuthState.NeedsAuth()
}

func hostProvidersNeedingAuth(h client.Host, prefs client.AgentPrefs) []providerSpec {
	if h.ID == "" || h.ConnState != client.ConnConnected {
		return nil
	}
	var out []providerSpec
	for _, spec := range supportedProvidersCatalog {
		if !prefs.IsProviderEnabled(spec.provider) {
			continue
		}
		if providerNeedsAuth(h.Capability(spec.provider)) {
			out = append(out, spec)
		}
	}
	return out
}

func sidebarAuthReminderLabel(specs []providerSpec, lang Lang) string {
	names := make([]string, 0, len(specs))
	for _, spec := range specs {
		names = append(names, spec.name)
	}
	if lang == LangZH {
		return strings.Join(names, "、") + authSidebarNeedLoginZH
	}
	if len(names) == 1 {
		return names[0] + authSidebarNeedLoginENOne
	}
	return strings.Join(names, ", ") + authSidebarNeedLoginEN
}

type agentRowStatusView struct {
	dotCol s.Color
	text   string
	isErr  bool
}

func buildAgentRowStatus(cap client.ProviderCapability, enabled, installing bool, installErr string, cp copySet, lang Lang) agentRowStatusView {
	if !enabled {
		return agentRowStatusView{dotCol: colTextTertiary, text: cp.AgentDisabled}
	}
	if installing {
		lbl := cp.Installing
		if cap.Available {
			lbl = authBtnUpdating[lang]
		}
		return agentRowStatusView{dotCol: s.Palette.Warning, text: lbl}
	}
	if installErr != "" {
		return agentRowStatusView{
			dotCol: s.Palette.Danger,
			text:   authStatusInstallFailed[lang] + " · " + installErr,
			isErr:  true,
		}
	}
	switch cap.AuthState.Normalized() {
	case protocol.AuthUnauthenticated:
		return agentRowStatusView{dotCol: s.Palette.Warning, text: authStatusNeedLoginSub[lang]}
	case protocol.AuthExpired:
		return agentRowStatusView{dotCol: s.Palette.Warning, text: authStatusExpiredSub[lang]}
	case protocol.AuthUnconfigured:
		return agentRowStatusView{dotCol: s.Palette.Warning, text: authStatusUnconfiguredSub[lang]}
	}
	base := cp.AgentReady
	if lbl := strings.TrimSpace(cap.AuthLabel); lbl != "" {
		base = lbl
	}
	if cap.UpdateAvailable && strings.TrimSpace(cap.RecommendedVersion) != "" {
		return agentRowStatusView{
			dotCol: s.Palette.Success,
			text:   base + " · " + fmt.Sprintf(authStatusUpdateFmt[lang], cap.RecommendedVersion),
		}
	}
	return agentRowStatusView{dotCol: s.Palette.Success, text: base}
}

// sidebarAuthNotice renders Kettu's restrained single-line login reminder directly
// above the sidebar footer bar. Hidden with zero height when all enabled agents
// are ready or in unknown state.
func (a *App) sidebarAuthNotice(mobile bool) {
	type noticeKey struct {
		hostID string
		text   string
		lang   Lang
	}
	myui.DynamicOn(func() noticeKey {
		h := a.chatTargetHost()
		if h.ID == "" || h.ConnState != client.ConnConnected {
			return noticeKey{}
		}
		specs := hostProvidersNeedingAuth(h, a.agentsForHost(h.ID))
		if len(specs) == 0 {
			return noticeKey{}
		}
		lang := a.lang.Get()
		return noticeKey{
			hostID: h.ID,
			text:   sidebarAuthReminderLabel(specs, lang),
			lang:   lang,
		}
	}, func(key noticeKey) {
		if key.text == "" {
			return
		}
		h := float32(34)
		border := s.BorderWidth(1, 0, 0, 0)
		pad := s.Padding(0, 10)
		if mobile {
			h = mobileTouchTarget
			border = s.BorderWidth(0, 0, 1, 0)
			pad = s.Padding(0, 14)
		}
		row := myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.Width(s.Fill), s.Height(h), pad, s.Gap(8), s.NoShrink(true),
			border, s.BorderColor(colHairline),
			s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
			s.Cursor(s.CursorPointer),
		).Focusable().Role(myui.RoleButton).Label(key.text).OnClick(func() {
			shell := a.shellApp()
			shell.settingsHost.Set(key.hostID)
			if mobile {
				shell.openAgentSettings(layoutMobile)
			} else {
				shell.openAgentSettings(layoutDesktop)
			}
		})
		row.Children(func() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7), s.MinWidth(0), s.Grow(1)).Children(func() {
				statusDot(s.Palette.Warning, 6)
				myui.Text(key.text).Style(
					s.FontSize(11.5), s.TextColor(colTextSecondary),
					s.MaxLines(1), s.MinWidth(0), s.Grow(1),
				)
			})
			myui.Text(authSidebarSettingsCopy[key.lang]).Style(
				s.FontSize(11.5), s.TextColor(colTextTertiary), s.NoShrink(true), s.NoWrap(true),
			)
		})
	})
}

// commandCodeSlot renders a recessed single-line `$ <cmd>` box with copy action.
func commandCodeSlot(cmd string, cp copySet, showCopyLabel bool, touchHeight bool) {
	copied, copyCmd := newCopyFeedback(func() string { return cp.Copied })
	padV := float32(7)
	if touchHeight {
		padV = 10
	}
	myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
		s.Width(s.Fill), s.Padding(padV, 10, padV, 12), s.Gap(8),
		s.Radius(rheaRadiusField), s.Background(colCanvasSubtle),
		s.BorderWidth(1), s.BorderColor(colHairline),
	).Children(func() {
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.Grow(1), s.MinWidth(0)).Children(func() {
			myui.Text("$").Style(s.Font("monospace"), s.FontSize(12.5), s.TextColor(colTextTertiary), s.NoShrink(true))
			myui.Text(cmd).Selectable().Style(
				s.Font("monospace"), s.FontSize(12.5), s.TextColor(s.Palette.Text),
				s.MaxLines(1), s.MinWidth(0), s.Grow(1),
			)
		})
		if showCopyLabel {
			btn := myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4),
				s.Height(24), s.Padding(0, 7), s.Radius(rheaRadiusKeycap), s.NoShrink(true),
				s.Hover(s.Background(colBarHover)), s.Pressed(s.Background(colBarPressed)),
				s.Cursor(s.CursorPointer),
			).Focusable().Role(myui.RoleButton).Label(cp.CopyCommand).OnClick(func() { copyCmd(cmd) })
			btn.Children(func() {
				myui.DynamicOn(copied.Get, func(isCopied bool) {
					if isCopied {
						glyph(icCheck, 13, colTextSecondary)
						myui.Text(cp.Copied).Style(s.FontSize(11.5), s.TextColor(colTextSecondary), s.NoWrap(true))
					} else {
						glyph(icCopy, 13, colTextTertiary)
						myui.Text(cp.Copy).Style(s.FontSize(11.5), s.TextColor(colTextSecondary), s.NoWrap(true))
					}
				})
			})
		} else {
			size := pickerDimension(toolbarControl, mobileTouchTarget)
			btn := myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
				s.Width(size), s.Height(size), s.Radius(rheaRadiusControl), s.NoShrink(true),
				s.Hover(s.Background(colBarHover)), s.Pressed(s.Background(colBarPressed)),
				s.Cursor(s.CursorPointer),
			).Focusable().Role(myui.RoleButton).Label(cp.CopyCommand).Tooltip(func() string {
				if copied.Get() {
					return cp.Copied
				}
				return cp.CopyCommand
			}).OnClick(func() { copyCmd(cmd) })
			btn.Children(func() {
				myui.DynamicOn(copied.Get, func(isCopied bool) {
					if isCopied {
						glyph(icCheck, 14, colBarInk)
					} else {
						glyph(icCopy, 14, colBarInk)
					}
				})
			})
		}
	})
}

// renderPickerAuthGuide renders the Kettu-style centered empty/guide card inside
// the right pane of the Agent/Model picker when an unauthenticated or unconfigured
// agent is selected in the left icon rail.
func (a *App) renderPickerAuthGuide(h client.Host, spec providerSpec, cap client.ProviderCapability, cp copySet, lang Lang) {
	unconfigured := cap.AuthState.Normalized() == protocol.AuthUnconfigured
	title := fmt.Sprintf(authPickerLoginTitleFmt[lang], spec.name)
	if unconfigured {
		title = fmt.Sprintf(authPickerConfigTitleFmt[lang], spec.name)
	}
	loginCmd := providerLoginCommand(cap)
	canTerm := a.canOpenLoginTerminal(h)

	myui.Column().Style(
		s.Width(s.Fill), s.Padding(20, 16, 18, 16), s.Gap(12), s.Align(s.Center),
	).Children(func() {
		myui.Row().Style(
			s.Width(36), s.Height(36), s.Radius(rheaRadiusField),
			s.Align(s.Center), s.Justify(s.Center),
			s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
		).Children(func() {
			agentMark(spec.provider, 19)
		})
		myui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4)).Children(func() {
			myui.Text(title).Style(
				s.FontSize(13.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text),
				s.TextAlign(s.Center),
			)
			myui.Text(authPickerZeroCredSub[lang]).Style(
				s.FontSize(11.5), s.TextColor(colTextSecondary),
				s.TextAlign(s.Center),
			)
		})
		if loginCmd != "" {
			commandCodeSlot(loginCmd, cp, false, false)
		}
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
			s.Gap(8), s.Wrap(true), s.Padding(2, 0, 0, 0),
		).Children(func() {
			if canTerm && loginCmd != "" {
				sizedActionBtn(authBtnOpenTermFull[lang], pickerDimension(28, 40), false, func() {
					a.modelMenuOpen.Set(false)
					a.openLoginInTerminal(h.ID, loginCmd)
				})
			} else {
				sizedActionBtn(authBtnLoginGuide[lang], pickerDimension(28, 40), false, func() {
					a.modelMenuOpen.Set(false)
					a.openLoginGuide(h.ID, spec.provider, cap.AuthState.Normalized() == protocol.AuthExpired)
				})
			}
			recheckBtn, _ := buttonBase(buttonGhost, authBtnRecheck[lang], pickerDimension(28, 40), func() {
				a.recheckProviderAuth(h.ID, spec.provider)
			})
			recheckBtn.Disabled(a.shellApp().refreshingProviders.Get).Style(s.Padding(0, 10)).Children(func() {
				myui.Text(authBtnRecheck[lang]).Style(buttonTextAttr(buttonGhost, 12))
			})
		})
	})
}

// agentLoginGuideOverlay mounts the adaptive Login Guide overlay: a clean
// dialogSurface modal on Desktop/Tablet and a touch-friendly pickerSheet on Mobile.
func (a *App) agentLoginGuideOverlay() {
	myui.Watch(a.loginGuideOpen.Get, func(open, _ bool) {
		if !open && a.loginGuideTarget.Peek().provider != "" {
			a.loginGuideTarget.Set(loginGuideTarget{})
			a.loginGuideStatus.Set("")
		}
	})

	myui.DynamicOn(pickerPresentation(a.loginGuideOpen), func(compact bool) {
		if !compact {
			myui.Dialog(a.loginGuideOpen, func(panel myui.Element) {
				a.renderDesktopLoginGuide(panel)
			})
			return
		}
		lang := a.lang.Peek()
		pickerSheet(a.loginGuideOpen, authBtnLoginGuide[lang], sheetActions, lang, func(panel myui.Element) {
			a.renderMobileLoginGuide(panel)
		})
	})
}

func (a *App) renderDesktopLoginGuide(panel myui.Element) {
	styleDialogPanel(panel, 440, authBtnLoginGuide[a.lang.Peek()])
	myui.Dynamic(func() {
		tgt := a.loginGuideTarget.Get()
		if tgt.provider == "" {
			return
		}
		lang := a.lang.Get()
		cp := stringsFor(lang)
		h := hostByID(a.hosts.Get(), tgt.hostID)
		cap := h.Capability(tgt.provider)
		spec := providerSpecFor(tgt.provider)
		unconfigured := cap.AuthState.Normalized() == protocol.AuthUnconfigured

		title := fmt.Sprintf(authDialogLoginTitleFmt[lang], spec.name)
		if unconfigured {
			title = fmt.Sprintf(authDialogConfigTitleFmt[lang], spec.name)
		}
		hostLabel := h.Name
		if hostLabel == "" {
			hostLabel = cp.LocalEngineSection
		}
		loginCmd := providerLoginCommand(cap)
		logoutCmd := providerLogoutCommand(cap)
		deviceCmd := providerDeviceLoginCommand(cap)
		canTerm := a.canOpenLoginTerminal(h)

		// 1. Header: icon + title + inline shield zero-credential subtitle + close
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Start), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(12), s.Grow(1), s.MinWidth(0)).Children(func() {
				myui.Row().Style(
					s.Width(34), s.Height(34), s.Radius(rheaRadiusControl),
					s.Align(s.Center), s.Justify(s.Center),
					s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
					s.NoShrink(true),
				).Children(func() {
					agentMark(spec.provider, 18)
				})
				myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
					dialogTitle(title).Style(s.MaxLines(1))
					myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5), s.MinWidth(0)).Children(func() {
						glyph(icShieldCheck, 12.5, colTextTertiary)
						myui.Text(fmt.Sprintf(authDialogZeroCredSubFmt[lang], hostLabel)).Style(
							s.FontSize(12), s.TextColor(colTextSecondary), s.MaxLines(1), s.MinWidth(0), s.Grow(1),
						)
					})
				})
			})
			iconBtn(icClose, cp.CloseHint, a.closeLoginGuide)
		})

		// 2. Body: command slot + concise guidance
		myui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
			myui.Text(authDialogRunCmdLabel[lang]).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colTextSecondary))
			if loginCmd != "" {
				commandCodeSlot(loginCmd, cp, true, false)
			}
			notes := []string{fmt.Sprintf(authDialogNoteBaseFmt[lang], spec.name)}
			if deviceCmd != "" {
				notes = append(notes, fmt.Sprintf(authDialogNoteDeviceFmt[lang], "`"+deviceCmd+"`"))
			}
			if logoutCmd != "" {
				notes = append(notes, fmt.Sprintf(authDialogNoteLogoutFmt[lang], "`"+logoutCmd+"`"))
			}
			myui.Text(strings.Join(notes, " ")).Style(
				s.FontSize(12), s.TextColor(colTextSecondary),
			)
		})

		// 3. Footer: status dot + text | [Open in terminal] + [I've signed in, re-check (Primary)]
		myui.Row().Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.Width(s.Fill), s.Padding(12, 0, 0, 0), s.Gap(8), s.Wrap(true),
			s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline),
		).Children(func() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.MinWidth(0), s.Grow(1)).Children(func() {
				myui.Dynamic(func() {
					checking := a.refreshingProviders.Get()
					statusMsg := a.loginGuideStatus.Get()
					if checking {
						myui.Spinner().Style(s.Width(12), s.Height(12))
						myui.Text(authDialogChecking[lang]).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.MaxLines(1))
					} else if !providerNeedsAuth(cap) && cap.Available {
						statusDot(s.Palette.Success, 6)
						myui.Text(fmt.Sprintf(authDialogReadyToastFmt[lang], spec.name)).Style(s.FontSize(12), s.TextColor(s.Palette.Success), s.MaxLines(1))
					} else if statusMsg != "" {
						statusDot(s.Palette.Warning, 6)
						myui.Text(statusMsg).Style(s.FontSize(12), s.TextColor(colTextSecondary), s.MaxLines(2), s.MinWidth(0), s.Grow(1))
					} else {
						statusDot(s.Palette.Warning, 6)
						myui.Text(authDialogWaiting[lang]).Style(s.FontSize(12), s.TextColor(colTextTertiary), s.MaxLines(1))
					}
				})
			})

			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
				if canTerm && loginCmd != "" {
					btn, _ := buttonBase(buttonSecondary, authBtnOpenTerminal[lang], 30, func() {
						a.openLoginInTerminal(h.ID, loginCmd)
					})
					btn.Style(s.Padding(0, 10), s.Gap(5)).Children(func() {
						glyph(icTerminal, 13.5, colTextSecondary)
						myui.Text(authBtnOpenTerminal[lang]).Style(buttonTextAttr(buttonSecondary, 12.5))
					})
				}
				sizedActionBtn(authBtnRecheckDone[lang], 30, true, func() {
					a.recheckProviderAuth(h.ID, spec.provider)
				}).Disabled(a.refreshingProviders.Get).Busy(a.refreshingProviders.Get)
			})
		})
	})
}

func (a *App) renderMobileLoginGuide(panel myui.Element) {
	panel.Style(s.Padding(4, 4, 16, 4), s.Gap(14))
	myui.Dynamic(func() {
		tgt := a.loginGuideTarget.Get()
		if tgt.provider == "" {
			return
		}
		lang := a.lang.Get()
		cp := stringsFor(lang)
		h := hostByID(a.hosts.Get(), tgt.hostID)
		cap := h.Capability(tgt.provider)
		spec := providerSpecFor(tgt.provider)
		unconfigured := cap.AuthState.Normalized() == protocol.AuthUnconfigured

		title := fmt.Sprintf(authDialogLoginTitleFmt[lang], spec.name)
		if unconfigured {
			title = fmt.Sprintf(authDialogConfigTitleFmt[lang], spec.name)
		}
		hostSub := h.Name
		if h.Kind == client.HostRemote && hostSub != "" {
			hostSub = fmt.Sprintf(authMobileRemoteSubFmt[lang], hostSub)
		}
		loginCmd := providerLoginCommand(cap)
		deviceCmd := providerDeviceLoginCommand(cap)

		// Header
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(12), s.Grow(1), s.MinWidth(0)).Children(func() {
				myui.Row().Style(
					s.Width(40), s.Height(40), s.Radius(rheaRadiusField),
					s.Align(s.Center), s.Justify(s.Center),
					s.Background(colSurfaceSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
					s.NoShrink(true),
				).Children(func() {
					agentMark(spec.provider, 20)
				})
				myui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					myui.Text(title).Style(s.FontSize(17), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.MaxLines(1))
					if hostSub != "" {
						myui.Text(hostSub).Style(s.FontSize(12.5), s.TextColor(colTextSecondary), s.MaxLines(1))
					}
				})
			})
			mobileIconBtn(icClose, cp.CloseHint, a.closeLoginGuide)
		})

		// Zero-credential explanation (no heavy box)
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Start), s.Gap(8), s.Width(s.Fill)).Children(func() {
			myui.Row().Style(s.Padding(2, 0, 0, 0), s.NoShrink(true)).Children(func() {
				glyph(icShieldCheck, 16, s.Palette.Success)
			})
			myui.Text(authMobileZeroCredNotice[lang]).Style(
				s.FontSize(13), s.TextColor(colTextSecondary), s.Grow(1), s.MinWidth(0),
			)
		})

		// Recessed command box
		if loginCmd != "" {
			commandCodeSlot(loginCmd, cp, false, true)
		}

		// Device-auth hint if applicable
		if deviceCmd != "" {
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Wrap(true), s.Gap(4)).Children(func() {
				myui.Text(authMobileDeviceHintPre[lang]).Style(s.FontSize(12.5), s.TextColor(colTextSecondary))
				myui.Text(deviceCmd).Selectable().Style(
					s.Font("monospace"), s.FontSize(12), s.TextColor(s.Palette.Text),
					s.Padding(2, 6), s.Radius(rheaRadiusKeycap), s.Background(colSurfaceSubtle),
				)
				myui.Text(authMobileDeviceHintSuf[lang]).Style(s.FontSize(12.5), s.TextColor(colTextSecondary))
			})
		}

		if statusMsg := a.loginGuideStatus.Get(); statusMsg != "" {
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6)).Children(func() {
				statusDot(s.Palette.Warning, 6)
				myui.Text(statusMsg).Style(s.FontSize(12.5), s.TextColor(colTextSecondary), s.Grow(1), s.MinWidth(0))
			})
		}

		// Stacked full-width >=48 DIP touch buttons (Secondary Copy + Primary Re-check)
		copied, copyCmd := newCopyFeedback(func() string { return cp.Copied })
		myui.Column().Style(s.Width(s.Fill), s.Gap(10), s.Padding(4, 0, 0, 0)).Children(func() {
			if loginCmd != "" {
				copyBtn, _ := buttonBase(buttonSecondary, authBtnCopyLoginCmd[lang], 48, func() {
					copyCmd(loginCmd)
				})
				copyBtn.Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
					myui.DynamicOn(copied.Get, func(isCopied bool) {
						if isCopied {
							glyph(icCheck, 16, colTextSecondary)
							myui.Text(cp.Copied).Style(buttonTextAttr(buttonSecondary, 14))
						} else {
							glyph(icCopy, 16, colTextSecondary)
							myui.Text(authBtnCopyLoginCmd[lang]).Style(buttonTextAttr(buttonSecondary, 14))
						}
					})
				})
			}
			recheckBtn, _ := buttonBase(buttonPrimary, authBtnRecheckDone[lang], 48, func() {
				a.recheckProviderAuth(h.ID, spec.provider)
			})
			recheckBtn.Disabled(a.refreshingProviders.Get).Busy(a.refreshingProviders.Get).Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
				glyph(icRefresh, 16, colPrimaryInk).Style(s.Disabled(s.TextColor(colPrimaryDisabledInk)))
				myui.Text(authBtnRecheckDone[lang]).Style(buttonTextAttr(buttonPrimary, 14))
			})
		})
	})
}

// renderAuthFailureNotice renders Kettu's soft-rose inline recovery card in the
// transcript when a turn fails with an explicit 401 / auth-expired error.
func (a *App) renderAuthFailureNotice(r *transcriptRow, notice client.StatusNotice, mode layoutMode) {
	myui.Dynamic(func() {
		lang := a.lang.Get()
		sess := a.activeSess.Get()
		h := a.chatTargetHost()
		prov := notice.Provider
		if prov == "" {
			prov = sess.Provider
		}
		if prov == "" {
			prov = client.ProviderCodex
		}
		cap := h.Capability(prov)
		provName := providerDisplayName(prov)
		logoutCmd := providerLogoutCommand(cap)
		btnH := pickerDimension(28, 40)

		myui.Column().Style(
			s.Width(s.Fill), s.Margin(6, 0), s.Padding(12, 14), s.Gap(8),
			s.Radius(rheaRadiusPopover),
			s.Background(colDangerWash),
			s.BorderWidth(1), s.BorderColor(colDangerBorder),
		).Children(func() {
			myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
				glyph(icStatusFailed, 15.5, s.Palette.Danger)
				myui.Text(fmt.Sprintf(authExpiredTitleFmt[lang], provName)).Style(
					s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Danger),
				)
			})

			if logoutCmd != "" {
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Wrap(true),
					s.Gap(4), s.Padding(0, 0, 0, 23),
				).Children(func() {
					myui.Text(authExpiredBodyPre[lang]).Style(s.FontSize(12.5), s.TextColor(colTextSecondary))
					myui.Text(logoutCmd).Selectable().Style(
						s.Font("monospace"), s.FontSize(12), s.TextColor(s.Palette.Text),
						s.Padding(1, 6), s.Radius(rheaRadiusKeycap),
						s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairline),
					)
					myui.Text(authExpiredBodySuf[lang]).Style(s.FontSize(12.5), s.TextColor(colTextSecondary))
				})
			} else {
				myui.Text(authExpiredBodySimple[lang]).Style(
					s.FontSize(12.5), s.TextColor(colTextSecondary), s.Padding(0, 0, 0, 23),
				)
			}

			myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Wrap(true),
				s.Gap(8), s.Padding(2, 0, 0, 23),
			).Children(func() {
				sizedActionBtn(authBtnLoginGuide[lang], btnH, false, func() {
					a.openLoginGuide(h.ID, prov, true)
				})
				sizedActionBtn(authBtnRecheck[lang], btnH, false, func() {
					a.refreshProvidersNow(h.ID)
				}).Disabled(a.shellApp().refreshingProviders.Get)
				retryBtn, _ := buttonBase(buttonGhost, authBtnRetryTurn[lang], btnH, func() {
					a.retryAuthFailedTurn(r.turnID)
				})
				retryBtn.Disabled(func() bool {
					curH := a.chatTargetHost()
					curS := a.activeSess.Get()
					return curH.ConnState != client.ConnConnected || curS.State == client.SessionRunning || curS.State == client.SessionWaitingApproval || a.messageSending(a.activeKey.Get())
				}).Style(s.Padding(0, 10)).Children(func() {
					myui.Text(authBtnRetryTurn[lang]).Style(buttonTextAttr(buttonGhost, 12.5))
				})
			})
		})
	})
}
