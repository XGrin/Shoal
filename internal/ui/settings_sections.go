package ui

import (
	"fmt"
	"runtime"
	"strings"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

var (
	// Section titles & search terms
	genPageTitle   = [2]string{"通用", "General"}
	genSearchTerms = [2]string{
		"通用 启动 退出 恢复上次会话 开机自启动 防止休眠 退出询问 数据文件夹 版本 关于 快捷键一览 更新内容 文档 报告问题",
		"general startup exit restore last session launch open at login prevent sleep confirm quit data folder version about shortcuts release notes changelog docs documentation report issue bug",
	}
	convPageTitle   = [2]string{"对话", "Conversation"}
	convSearchTerms = [2]string{
		"对话 输入框 发送快捷键 回车 运行中 加入队列 立即发送 打断 回填 # 补全 自动关联 GitHub Issue PR 会话宽度 代码块 换行 思考 工具调用 展开 折叠 默认 Agent 权限 工作区 工作树 链接 外部链接 浏览器 网站 域名 信任 清除",
		"conversation composer send key enter running queue steer interrupt restore prompt # completion auto link github issue pr width code wrap thinking tools expand collapse default agent permission workspace worktree links external browser site host domain trusted allowed clear",
	}
	notifPageTitle   = [2]string{"通知", "Notifications"}
	notifSearchTerms = [2]string{
		"通知 提醒 审批 完成 错误 提示音 角标 后台 预览 测试",
		"notifications alert approval finished error sound badge dock background preview test",
	}
	devToolsPageTitle   = [2]string{"终端与差异", "Terminal & Diff"}
	devToolsSearchTerms = [2]string{
		"终端 字体 字号 选中复制 Option Alt Diff 差异 变更 单栏 双栏 自动换行 开发工具",
		"terminal font family size copy select option alt diff layout unified split wrap developer tools",
	}
	appearanceExtraTerms = [2]string{
		"缩放 文字大小 代码字号 窗口置顶 减弱动态效果 动画",
		"zoom scale text size code size always on top reduce motion animation",
	}

	// Appearance extra copy
	appZoomTextGroup  = [2]string{"缩放与文字", "Zoom & text"}
	appZoomTitle      = [2]string{"界面缩放", "Interface zoom"}
	appZoomSub        = [2]string{"按比例缩放整个工作台界面。", "Scale the entire workbench interface."}
	appTextSizeTitle  = [2]string{"消息文字大小", "Message text size"}
	appTextSizeSub    = [2]string{"调整对话正文与思考过程的文字大小。", "Adjust the text size for replies and thinking blocks."}
	appCodeSizeTitle  = [2]string{"代码字号", "Code size"}
	appCodeSizeSub    = [2]string{"调整消息中代码块与行内代码的字号。", "Adjust code block and inline code sizing."}
	appSizeSmall      = [2]string{"小", "Small"}
	appSizeDefault    = [2]string{"默认", "Default"}
	appSizeLarge      = [2]string{"大", "Large"}
	appWindowGroup    = [2]string{"窗口与动态效果", "Window & motion"}
	appAlwaysTopTitle = [2]string{"窗口置顶", "Always on top"}
	appAlwaysTopSub   = [2]string{"让 Shoal 窗口保持在其他窗口之上。", "Keep the Shoal window above other windows."}
	appMotionTitle    = [2]string{"减弱动态效果", "Reduce motion"}
	appMotionSub      = [2]string{"减少过渡和展开动画，或跟随系统设置。", "Minimize transitions and animations, or follow system preference."}
	appMotionSystem   = [2]string{"跟随系统", "System"}
	appMotionAlways   = [2]string{"始终", "Always"}

	// General copy
	genStartupGroup      = [2]string{"启动与退出", "Startup & exit"}
	genRestoreTitle      = [2]string{"启动时恢复上次的会话", "Restore the last session on launch"}
	genRestoreSub        = [2]string{"重新打开 Shoal 时自动回到上次正在查看的对话。", "Reopen the conversation you were viewing last time."}
	genRestoreSplitTitle = [2]string{"启动时恢复分屏布局", "Restore split layout on launch"}
	genRestoreSplitSub   = [2]string{"重新打开 Shoal 时恢复上次的桌面多窗格分屏布局。", "Reopen your saved desktop split-pane layout on launch."}
	genLoginTitle        = [2]string{"开机自启动", "Open at login"}
	genLoginSub          = [2]string{"登录系统后自动启动 Shoal。", "Launch Shoal automatically when you sign in."}
	genSleepTitle        = [2]string{"防止系统空闲休眠", "Prevent idle sleep"}
	genSleepSub          = [2]string{"防止电脑在 Agent 执行长任务期间自动休眠。", "Keep this computer awake during long Agent runs."}
	genSleepOff          = [2]string{"关闭", "Off"}
	genSleepRunning      = [2]string{"运行任务时", "While running"}
	genSleepAlways       = [2]string{"始终", "Always"}
	genQuitTitle         = [2]string{"退出前先询问", "Ask before quitting"}
	genQuitSub           = [2]string{"关闭应用前弹出确认提示，避免误操作中断工作。有未保存的文件时始终询问。", "Show a confirmation dialog before quitting Shoal. Always asks when there are unsaved files."}
	genDataGroup         = [2]string{"数据与关于", "Data & about"}
	genDataFolder        = [2]string{"数据文件夹", "Data folder"}
	genOpenFolder        = [2]string{"打开文件夹", "Open folder"}
	genVersionTitle      = [2]string{"版本", "Version"}
	genVersionSub        = [2]string{"轻量原生多 Agent 工作台", "Lightweight native multi-Agent workbench"}
	genDevBuild          = [2]string{"开发构建", "Dev build"}
	genShortcutsLink     = [2]string{"快捷键一览", "Keyboard shortcuts"}
	genReleasesLink      = [2]string{"更新内容", "Release notes"}
	genDocsLink          = [2]string{"文档", "Documentation"}
	genReportIssue       = [2]string{"报告问题", "Report an issue"}

	// Conversation copy
	convComposerGroup       = [2]string{"输入框", "Composer"}
	convSendWithTitle       = [2]string{"发送快捷键", "Send with"}
	convSendWithSub         = [2]string{"选择发送消息的按键方式，另一组合用于换行。", "Choose how to submit messages; the other shortcut inserts a new line."}
	convRunningSendTitle    = [2]string{"运行中发送消息", "While a turn is running"}
	convRunningSendSub      = [2]string{"决定回复进行中再发消息时是排队等待，还是直接引导当前回合（不支持时打断并立即发送）。", "Queue follow-ups until the turn finishes, or steer the active turn (interrupts and resends when unsupported)."}
	convRunningQueue        = [2]string{"加入队列", "Queue"}
	convRunningSteer        = [2]string{"引导 / 立即发送", "Steer / Send now"}
	convRestoreTitle        = [2]string{"打断输出后回填上一条提示词", "Restore last prompt after interrupting"}
	convRestoreSub          = [2]string{"停止正在生成的回复且输入框为空时，自动填回刚发出的提示词。", "Put your interrupted prompt back in the composer when it is empty."}
	convAutoLinkGitHubTitle = [2]string{"# 补全自动关联 GitHub", "Auto-link GitHub on # completion"}
	convAutoLinkGitHubSub   = [2]string{"通过 # 补全回车插入 Issue 或 PR 时，自动将其关联到当前会话。", "Automatically link the Issue or PR to the current session when inserting via # completion."}

	convDisplayGroup   = [2]string{"消息显示", "Message display"}
	convWidthTitle     = [2]string{"会话宽度", "Conversation width"}
	convWidthSub       = [2]string{"选择对话内容与输入框的最大显示宽度。", "Choose the maximum reading width of the transcript and composer."}
	convWidthStandard  = [2]string{"标准", "Standard"}
	convWidthWide      = [2]string{"宽版", "Wide"}
	convWrapCodeTitle  = [2]string{"代码块默认自动换行", "Wrap code blocks by default"}
	convWrapCodeSub    = [2]string{"关闭时超长代码行将横向滚动。", "When off, long code lines scroll horizontally."}
	convThinkTitle     = [2]string{"思考过程默认状态", "Thinking blocks"}
	convThinkSub       = [2]string{"控制思考过程文本默认折叠还是展开显示。", "Choose whether reasoning blocks start collapsed or expanded."}
	convThinkCollapsed = [2]string{"折叠", "Collapsed"}
	convThinkExpanded  = [2]string{"展开", "Expanded"}
	convToolsTitle     = [2]string{"工具调用默认展开", "Auto-expand tool calls"}
	convToolsSub       = [2]string{"控制命令与工具输出详情的默认展开策略。", "Choose which tool call outputs expand automatically."}
	convToolsNone      = [2]string{"无", "None"}
	convToolsFailed    = [2]string{"失败项", "Failed"}
	convToolsAll       = [2]string{"全部", "All"}
	convCollapseTitle  = [2]string{"回合完成后自动折叠中间步骤", "Auto-collapse intermediate steps after turn"}
	convCollapseSub    = [2]string{"回复结束后收起思考与工具调用分组，保持对话整洁。", "Fold thinking and tool groups once a turn finishes."}

	convDefaultsGroup = [2]string{"新会话默认项", "New session defaults"}
	convDefAgentTitle = [2]string{"默认 Agent", "Default Agent"}
	convDefAgentSub   = [2]string{"新建会话时优先选用的已启用 Agent。", "Preferred enabled Agent for newly created sessions."}
	convDefAgentAuto  = [2]string{"自动", "Auto"}
	convDefPermTitle  = [2]string{"默认权限模式", "Default permission mode"}
	convDefPermSub    = [2]string{"新建会话的初始审批策略（不支持时按 Agent 能力自动调整）。", "Starting approval policy for new sessions, adjusted per Agent capability."}
	convDefWsTitle    = [2]string{"新建项目会话默认工作区", "Default workspace for new sessions"}
	convDefWsSub      = [2]string{"新建项目会话时默认在本地目录还是独立 Git 工作树中运行。", "Start new project sessions in the local folder or a new Git worktree."}
	convDefWsLocal    = [2]string{"本地目录", "Local folder"}
	convDefWsWorktree = [2]string{"新工作树", "New worktree"}
	convDefWsRemember = [2]string{"记住上次", "Remember"}

	// Notifications copy
	notifDeliveryGroup = [2]string{"提醒方式", "Delivery"}
	notifTimingTitle   = [2]string{"通知触发时机", "When to notify"}
	notifTimingSub     = [2]string{"控制何时推送系统桌面通知。", "Choose when desktop notifications are delivered."}
	notifTimingBg      = [2]string{"仅后台时", "Background"}
	notifTimingAlways  = [2]string{"始终", "Always"}
	notifTimingOff     = [2]string{"关闭", "Off"}
	notifSoundTitle    = [2]string{"播放提示音", "Play notification sound"}
	notifSoundSub      = [2]string{"系统通知送达时伴随系统默认提示音。", "Play the system sound when a notification arrives."}
	notifBadgeTitle    = [2]string{"在应用图标上显示角标", "Show badge count on app icon"}
	notifBadgeSub      = [2]string{"当有会话等待审批或出错时显示未处理计数。", "Display pending approval and error counts on the app icon."}
	notifPreviewTitle  = [2]string{"通知预览", "Test notification"}
	notifPreviewSub    = [2]string{"立即发送一条示例通知，确认系统权限与效果。", "Send a sample notification to verify permissions and sound."}
	notifPreviewBtn    = [2]string{"发送测试", "Send test"}

	notifEventsGroup = [2]string{"提醒我", "Notify me"}
	notifApproval    = [2]string{"需要审批", "Needs approval"}
	notifApprovalSub = [2]string{"当 Agent 请求执行命令或文件操作授权时提醒。", "Alert when an Agent pauses for command or edit approval."}
	notifFinished    = [2]string{"本轮对话已完成", "Turn finished"}
	notifFinishedSub = [2]string{"当运行中的会话完成回复并回到空闲状态时提醒。", "Alert when a running turn finishes."}
	notifError       = [2]string{"错误", "Errors"}
	notifErrorSub    = [2]string{"当会话运行出错或中断时提醒。", "Alert when a session encounters an error."}

	// DevTools (Terminal & Diff) copy
	devTermGroup       = [2]string{"内置终端", "Built-in terminal"}
	devTermFontTitle   = [2]string{"终端字体", "Terminal font"}
	devTermFontSub     = [2]string{"留空使用系统默认等宽字体，实时应用于已打开终端。", "Leave blank for system monospace. Applies live to open terminals."}
	devTermSizeTitle   = [2]string{"终端字号", "Terminal font size"}
	devTermSizeSub     = [2]string{"调整内置终端的文字大小（11 – 18 pt）。", "Adjust built-in terminal font size (11 – 18 pt)."}
	devTermCopyTitle   = [2]string{"选中即复制", "Copy on select"}
	devTermCopySub     = [2]string{"在终端中拖选文本后自动写入剪贴板（新开终端生效）。", "Automatically copy selected terminal text to the clipboard (new terminals)."}
	devTermOptAltTitle = [2]string{"将 Option 键作为 Alt", "Use Option as Alt"}
	devTermOptAltSub   = [2]string{"在 macOS 终端中将 Option 键作为 Meta/Alt 修饰键发送。", "Send macOS Option key combinations as Meta/Alt in the terminal."}
	devTermDecSize     = [2]string{"减小终端字号", "Decrease terminal font size"}
	devTermIncSize     = [2]string{"增大终端字号", "Increase terminal font size"}
	devDiffGroup       = [2]string{"变更对比", "Diff viewer"}
	devDiffLayoutTitle = [2]string{"默认 Diff 视图", "Default diff layout"}
	devDiffLayoutSub   = [2]string{"选择右侧变更面板的默认展示方式。", "Choose the default presentation in the Changes inspector."}
	devDiffWrapTitle   = [2]string{"Diff 自动换行", "Wrap diff lines"}
	devDiffWrapSub     = [2]string{"自动折行显示较长的差异代码行，减少横向滚动。", "Wrap long diff lines instead of scrolling horizontally."}
)

var zoomChoices = []struct {
	val   float32
	label string
}{
	{0.8, "80%"},
	{0.9, "90%"},
	{1.0, "100%"},
	{1.1, "110%"},
	{1.25, "125%"},
	{1.5, "150%"},
}

func zoomLabel(z float32) string {
	for _, c := range zoomChoices {
		if c.val == z {
			return c.label
		}
	}
	return "100%"
}

const (
	shoalReleasesURL = "https://github.com/XGrin/Shoal/releases"
	shoalDocsURL     = "https://github.com/XGrin/Shoal#readme"
	shoalIssuesURL   = "https://github.com/XGrin/Shoal/issues/new/choose"
)

func formatAppVersionBadge(version string, lang Lang) string {
	v := strings.TrimSpace(version)
	if v == "" || strings.EqualFold(v, "(devel)") || strings.EqualFold(v, "devel") {
		return genDevBuild[lang]
	}
	return "v" + strings.TrimPrefix(v, "v")
}

func settingsLinkRow(ic *myui.SVG, label func() string, trailing *myui.SVG, divider bool, onClick func()) {
	bw := float32(0)
	if divider {
		bw = 1
	}
	r := myui.Row().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
		s.MinHeight(settingsRowHeight), s.Padding(10, 16), s.Gap(12),
		s.BorderWidth(0, 0, bw, 0), s.BorderColor(colHairline),
		s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
		s.Cursor(s.CursorPointer),
	).Focusable().Role(myui.RoleButton).Label(label).OnClick(onClick)
	r.Children(func() {
		myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10), s.MinWidth(0), s.Grow(1)).Children(func() {
			glyph(ic, 15, colTextSecondary)
			myui.Text(label).Style(s.FontSize(13.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text))
		})
		glyph(trailing, 14, colTextTertiary)
	})
}

func settingsSectionHeading(label func() string) {
	myui.Text(label).Role(myui.RoleHeading).Level(2).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(colTextSecondary), s.Padding(0, 2))
}

// settingsDynamicRow keeps the row (and any Switch inside trailing) mounted across
// preference changes while still letting language changes update labels reactively.
func settingsDynamicRow(title, subtitle func() string, divider bool, trailing func()) {
	myui.Row().Style(settingsRow(subtitle != nil, divider)).Children(func() {
		myui.Column().Style(s.Grow(1), s.MinWidth(180), s.Gap(2)).Children(func() {
			myui.Text(title).Style(s.FontSize(13.5))
			if subtitle != nil {
				myui.Text(subtitle).Style(s.FontSize(12), s.TextColor(colTextSecondary))
			}
		})
		trailing()
	})
}

func settingsMenuSelect(label, value func() string, width float32, populate func(*myui.Menu)) {
	sel := menuTriggerRow().Style(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
		s.Width(width), s.Height(32), s.Padding(0, 12), s.Radius(rheaRadiusControl), s.NoShrink(true),
		s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm),
		s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)), s.Cursor(s.CursorPointer),
	).Focusable().Role(myui.RoleButton).Label(label).PopoverMenuButton(func(m *myui.Menu) {
		styleActionMenu(m)
		populate(m)
	})
	sel.Children(func() {
		myui.Text(value).Style(s.FontSize(13), s.TextColor(s.Palette.Text), s.NoWrap(true))
		glyph(icChevDown, 13, colTextSecondary)
	})
}

// settingsAppearanceExtraCards renders Kettu-inspired Zoom & Text and Window & Motion
// cards appended inside Settings -> Appearance. Switches stay mounted outside Dynamic
// scopes so their native toggle animations always play smoothly.
func (a *App) settingsAppearanceExtraCards() {
	myui.Watch(a.alwaysOnTopSig.Get, func(on, _ bool) {
		if on != a.appPrefs.Peek().AlwaysOnTop {
			a.updateAppPrefs(func(p *client.AppPrefs) { p.AlwaysOnTop = on })
		}
	})

	showZoom := runtime.GOOS != "ios" && runtime.GOOS != "android"

	// Section: Zoom & Text
	myui.Column().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
		settingsSectionHeading(func() string { return appZoomTextGroup[a.lang.Get()] })
		myui.Column().Style(groupCard()).Children(func() {
			if showZoom {
				settingsDynamicRow(
					func() string { return appZoomTitle[a.lang.Get()] },
					func() string { return appZoomSub[a.lang.Get()] },
					true,
					func() {
						settingsMenuSelect(
							func() string { return appZoomTitle[a.lang.Get()] },
							func() string { return zoomLabel(a.appPrefs.Get().Zoom) },
							120,
							func(m *myui.Menu) {
								cur := a.appPrefs.Peek().Zoom
								for _, opt := range zoomChoices {
									opt := opt
									m.Item(opt.label).Content(menuChoice(opt.label, cur == opt.val)).OnClick(func() {
										a.updateAppPrefs(func(p *client.AppPrefs) { p.Zoom = opt.val })
									})
								}
							},
						)
					},
				)
			}

			settingsDynamicRow(
				func() string { return appTextSizeTitle[a.lang.Get()] },
				func() string { return appTextSizeSub[a.lang.Get()] },
				true,
				func() {
					myui.Dynamic(func() {
						lang := a.lang.Get()
						cur := a.appPrefs.Get().TextSize
						segmentedPillTrack(func() {
							segmentedPillChoice(appSizeSmall[lang], cur == "small", func() {
								a.updateAppPrefs(func(p *client.AppPrefs) { p.TextSize = "small" })
							})
							segmentedPillChoice(appSizeDefault[lang], cur == "default", func() {
								a.updateAppPrefs(func(p *client.AppPrefs) { p.TextSize = "default" })
							})
							segmentedPillChoice(appSizeLarge[lang], cur == "large", func() {
								a.updateAppPrefs(func(p *client.AppPrefs) { p.TextSize = "large" })
							})
						})
					})
				},
			)

			settingsDynamicRow(
				func() string { return appCodeSizeTitle[a.lang.Get()] },
				func() string { return appCodeSizeSub[a.lang.Get()] },
				false,
				func() {
					myui.Dynamic(func() {
						lang := a.lang.Get()
						cur := a.appPrefs.Get().CodeSize
						segmentedPillTrack(func() {
							segmentedPillChoice(appSizeSmall[lang], cur == "small", func() {
								a.updateAppPrefs(func(p *client.AppPrefs) { p.CodeSize = "small" })
							})
							segmentedPillChoice(appSizeDefault[lang], cur == "default", func() {
								a.updateAppPrefs(func(p *client.AppPrefs) { p.CodeSize = "default" })
							})
							segmentedPillChoice(appSizeLarge[lang], cur == "large", func() {
								a.updateAppPrefs(func(p *client.AppPrefs) { p.CodeSize = "large" })
							})
						})
					})
				},
			)
		})
	})

	// Section: Window & Motion
	myui.Column().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
		settingsSectionHeading(func() string { return appWindowGroup[a.lang.Get()] })
		myui.Column().Style(groupCard()).Children(func() {
			if a.setAlwaysOnTopHook != nil {
				settingsDynamicRow(
					func() string { return appAlwaysTopTitle[a.lang.Get()] },
					func() string { return appAlwaysTopSub[a.lang.Get()] },
					true,
					func() {
						myui.Switch(a.alwaysOnTopSig, "").Label(func() string { return appAlwaysTopTitle[a.lang.Get()] })
					},
				)
			}
			settingsDynamicRow(
				func() string { return appMotionTitle[a.lang.Get()] },
				func() string { return appMotionSub[a.lang.Get()] },
				false,
				func() {
					myui.Dynamic(func() {
						lang := a.lang.Get()
						cur := a.appPrefs.Get().ReduceMotion
						segmentedPillTrack(func() {
							segmentedPillChoice(appMotionSystem[lang], cur == "system", func() {
								a.updateAppPrefs(func(p *client.AppPrefs) { p.ReduceMotion = "system" })
							})
							segmentedPillChoice(appMotionAlways[lang], cur == "always", func() {
								a.updateAppPrefs(func(p *client.AppPrefs) { p.ReduceMotion = "always" })
							})
						})
					})
				},
			)
		})
	})
}

func (a *App) settingsGeneralSection() {
	myui.Watch(a.restoreLastSessSig.Get, func(on, _ bool) {
		if on != a.appPrefs.Peek().RestoreLastSession {
			a.updateAppPrefs(func(p *client.AppPrefs) { p.RestoreLastSession = on })
		}
	})
	myui.Watch(a.restoreSplitLayoutSig.Get, func(on, _ bool) {
		if on != a.appPrefs.Peek().RestoreSplitLayout {
			a.updateAppPrefs(func(p *client.AppPrefs) { p.RestoreSplitLayout = on })
		}
	})
	myui.Watch(a.openAtLoginSig.Get, func(on, _ bool) {
		if on != a.lastSavedOpenAtLogin {
			a.setOpenAtLogin(on)
		}
	})
	myui.Watch(a.confirmQuitSig.Get, func(on, _ bool) {
		if on != a.appPrefs.Peek().ConfirmQuit {
			a.updateAppPrefs(func(p *client.AppPrefs) { p.ConfirmQuit = on })
		}
	})

	isDesktop := runtime.GOOS != "ios" && runtime.GOOS != "android"
	showLogin := a.setOpenAtLoginHook != nil
	showSleep := a.setKeepAwake != nil
	showQuit := isDesktop

	myui.Column().Style(s.Gap(20), s.Width(s.Fill)).Children(func() {
		myui.DynamicOn(a.lang.Get, func(lang Lang) { settingsTitle(genPageTitle[lang]) })

		// Startup & exit
		myui.Column().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
			settingsSectionHeading(func() string { return genStartupGroup[a.lang.Get()] })
			myui.Column().Style(groupCard()).Children(func() {
				settingsDynamicRow(
					func() string { return genRestoreTitle[a.lang.Get()] },
					func() string { return genRestoreSub[a.lang.Get()] },
					isDesktop || showLogin || showSleep || showQuit,
					func() {
						myui.Switch(a.restoreLastSessSig, "").Label(func() string { return genRestoreTitle[a.lang.Get()] })
					},
				)
				if isDesktop {
					settingsDynamicRow(
						func() string { return genRestoreSplitTitle[a.lang.Get()] },
						func() string { return genRestoreSplitSub[a.lang.Get()] },
						showLogin || showSleep || showQuit,
						func() {
							myui.Switch(a.restoreSplitLayoutSig, "").Label(func() string { return genRestoreSplitTitle[a.lang.Get()] })
						},
					)
				}
				if showLogin {
					settingsDynamicRow(
						func() string { return genLoginTitle[a.lang.Get()] },
						func() string { return genLoginSub[a.lang.Get()] },
						showSleep || showQuit,
						func() {
							myui.Switch(a.openAtLoginSig, "").Label(func() string { return genLoginTitle[a.lang.Get()] })
						},
					)
				}
				if showSleep {
					settingsDynamicRow(
						func() string { return genSleepTitle[a.lang.Get()] },
						func() string { return genSleepSub[a.lang.Get()] },
						showQuit,
						func() {
							myui.Dynamic(func() {
								lang := a.lang.Get()
								cur := a.appPrefs.Get().PreventSleep
								segmentedPillTrack(func() {
									segmentedPillChoice(genSleepOff[lang], cur == "off", func() {
										a.updateAppPrefs(func(p *client.AppPrefs) { p.PreventSleep = "off" })
									})
									segmentedPillChoice(genSleepRunning[lang], cur == "running", func() {
										a.updateAppPrefs(func(p *client.AppPrefs) { p.PreventSleep = "running" })
									})
									segmentedPillChoice(genSleepAlways[lang], cur == "always", func() {
										a.updateAppPrefs(func(p *client.AppPrefs) { p.PreventSleep = "always" })
									})
								})
							})
						},
					)
				}
				if showQuit {
					settingsDynamicRow(
						func() string { return genQuitTitle[a.lang.Get()] },
						func() string { return genQuitSub[a.lang.Get()] },
						false,
						func() {
							myui.Switch(a.confirmQuitSig, "").Label(func() string { return genQuitTitle[a.lang.Get()] })
						},
					)
				}
			})
		})

		// Data & about
		myui.Column().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
			settingsSectionHeading(func() string { return genDataGroup[a.lang.Get()] })
			myui.Column().Style(groupCard()).Children(func() {
				if a.dataDir != "" {
					settingsDynamicRow(
						func() string { return genDataFolder[a.lang.Get()] },
						func() string { return shortenHomePath(a.dataDir) },
						true,
						func() {
							if a.revealPath != nil {
								myui.DynamicOn(a.lang.Get, func(lang Lang) {
									formAction(genOpenFolder[lang], false, func() {
										a.revealPath(a.dataDir)
									})
								})
							}
						},
					)
				}
				settingsDynamicRow(
					func() string { return genVersionTitle[a.lang.Get()] },
					func() string { return genVersionSub[a.lang.Get()] },
					true,
					func() {
						rheaPillBadge(func() string {
							return formatAppVersionBadge(a.appVersion, a.lang.Get())
						}, nil, colTextSecondary, colSurfaceSubtle, colHairline)
					},
				)
				settingsLinkRow(icKeyboard, func() string { return genShortcutsLink[a.lang.Get()] }, icChevRight, true, func() {
					a.visitSettings(settingsSecShortcuts)
				})
				settingsLinkRow(icTag, func() string { return genReleasesLink[a.lang.Get()] }, icExternal, true, func() {
					a.openWebLink(shoalReleasesURL)
				})
				settingsLinkRow(icFileText, func() string { return genDocsLink[a.lang.Get()] }, icExternal, true, func() {
					a.openWebLink(shoalDocsURL)
				})
				settingsLinkRow(icAlert, func() string { return genReportIssue[a.lang.Get()] }, icExternal, false, func() {
					a.openWebLink(shoalIssuesURL)
				})
			})
		})
	})
}

func permissionChoiceLabel(cp copySet, mode string) string {
	switch client.PermissionMode(mode) {
	case client.PermReadOnly:
		return cp.PermReadOnly
	case client.PermWorkspaceWrite:
		return cp.PermWrite
	case client.PermAuto:
		return cp.PermAuto
	case client.PermFullAccess:
		return cp.PermFullAccess
	default:
		return cp.PermAsk
	}
}

func (a *App) settingsConversationSection() {
	myui.Watch(a.restoreOnCancelSig.Get, func(on, _ bool) {
		if on != a.appPrefs.Peek().RestoreOnCancel {
			a.updateAppPrefs(func(p *client.AppPrefs) { p.RestoreOnCancel = on })
		}
	})
	myui.Watch(a.autoLinkGitHubSig.Get, func(on, _ bool) {
		a.setAutoLinkGitHub(on)
	})
	myui.Watch(a.wrapCodeSig.Get, func(on, _ bool) {
		if on != a.appPrefs.Peek().WrapCodeBlocks {
			a.updateAppPrefs(func(p *client.AppPrefs) { p.WrapCodeBlocks = on })
		}
	})
	myui.Watch(a.autoCollapseStepsSig.Get, func(on, _ bool) {
		if on != a.appPrefs.Peek().AutoCollapseSteps {
			a.updateAppPrefs(func(p *client.AppPrefs) { p.AutoCollapseSteps = on })
		}
	})

	mod := primaryModKeycap()

	myui.Column().Style(s.Gap(20), s.Width(s.Fill)).Children(func() {
		myui.DynamicOn(a.lang.Get, func(lang Lang) { settingsTitle(convPageTitle[lang]) })

		// Group 1: Composer
		myui.Column().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
			settingsSectionHeading(func() string { return convComposerGroup[a.lang.Get()] })
			myui.Column().Style(groupCard()).Children(func() {
				settingsDynamicRow(
					func() string { return convSendWithTitle[a.lang.Get()] },
					func() string { return convSendWithSub[a.lang.Get()] },
					true,
					func() {
						myui.Dynamic(func() {
							enterSend := a.enterToSend.Get()
							segmentedPillTrack(func() {
								segmentedPillChoice("Enter", enterSend, func() {
									a.enterToSend.Set(true)
									a.saveEnterToSend(true)
								})
								segmentedPillChoice(mod+" Enter", !enterSend, func() {
									a.enterToSend.Set(false)
									a.saveEnterToSend(false)
								})
							})
						})
					},
				)

				settingsDynamicRow(
					func() string { return convRunningSendTitle[a.lang.Get()] },
					func() string { return convRunningSendSub[a.lang.Get()] },
					true,
					func() {
						myui.Dynamic(func() {
							lang := a.lang.Get()
							cur := a.appPrefs.Get().RunningSend
							segmentedPillTrack(func() {
								segmentedPillChoice(convRunningQueue[lang], cur == "queue", func() {
									a.updateAppPrefs(func(p *client.AppPrefs) { p.RunningSend = "queue" })
								})
								segmentedPillChoice(convRunningSteer[lang], cur == "steer", func() {
									a.updateAppPrefs(func(p *client.AppPrefs) { p.RunningSend = "steer" })
								})
							})
						})
					},
				)

				settingsDynamicRow(
					func() string { return convRestoreTitle[a.lang.Get()] },
					func() string { return convRestoreSub[a.lang.Get()] },
					true,
					func() {
						myui.Switch(a.restoreOnCancelSig, "").Label(func() string { return convRestoreTitle[a.lang.Get()] })
					},
				)

				settingsDynamicRow(
					func() string { return convAutoLinkGitHubTitle[a.lang.Get()] },
					func() string { return convAutoLinkGitHubSub[a.lang.Get()] },
					false,
					func() {
						myui.Switch(a.autoLinkGitHubSig, "").Label(func() string { return convAutoLinkGitHubTitle[a.lang.Get()] })
					},
				)
			})
		})

		// Group 2: Message display
		myui.Column().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
			settingsSectionHeading(func() string { return convDisplayGroup[a.lang.Get()] })
			myui.Column().Style(groupCard()).Children(func() {
				settingsDynamicRow(
					func() string { return convWidthTitle[a.lang.Get()] },
					func() string { return convWidthSub[a.lang.Get()] },
					true,
					func() {
						myui.Dynamic(func() {
							lang := a.lang.Get()
							cur := a.appPrefs.Get().ConversationWidth
							segmentedPillTrack(func() {
								segmentedPillChoice(convWidthStandard[lang], cur == "standard", func() {
									a.updateAppPrefs(func(p *client.AppPrefs) { p.ConversationWidth = "standard" })
								})
								segmentedPillChoice(convWidthWide[lang], cur == "wide", func() {
									a.updateAppPrefs(func(p *client.AppPrefs) { p.ConversationWidth = "wide" })
								})
							})
						})
					},
				)

				settingsDynamicRow(
					func() string { return convWrapCodeTitle[a.lang.Get()] },
					func() string { return convWrapCodeSub[a.lang.Get()] },
					true,
					func() {
						myui.Switch(a.wrapCodeSig, "").Label(func() string { return convWrapCodeTitle[a.lang.Get()] })
					},
				)

				settingsDynamicRow(
					func() string { return convThinkTitle[a.lang.Get()] },
					func() string { return convThinkSub[a.lang.Get()] },
					true,
					func() {
						myui.Dynamic(func() {
							lang := a.lang.Get()
							cur := a.appPrefs.Get().ThinkingDefault
							segmentedPillTrack(func() {
								segmentedPillChoice(convThinkCollapsed[lang], cur == "collapsed", func() {
									a.updateAppPrefs(func(p *client.AppPrefs) { p.ThinkingDefault = "collapsed" })
								})
								segmentedPillChoice(convThinkExpanded[lang], cur == "expanded", func() {
									a.updateAppPrefs(func(p *client.AppPrefs) { p.ThinkingDefault = "expanded" })
								})
							})
						})
					},
				)

				settingsDynamicRow(
					func() string { return convToolsTitle[a.lang.Get()] },
					func() string { return convToolsSub[a.lang.Get()] },
					true,
					func() {
						myui.Dynamic(func() {
							lang := a.lang.Get()
							cur := a.appPrefs.Get().AutoExpandTools
							segmentedPillTrack(func() {
								segmentedPillChoice(convToolsNone[lang], cur == "none", func() {
									a.updateAppPrefs(func(p *client.AppPrefs) { p.AutoExpandTools = "none" })
								})
								segmentedPillChoice(convToolsFailed[lang], cur == "failed", func() {
									a.updateAppPrefs(func(p *client.AppPrefs) { p.AutoExpandTools = "failed" })
								})
								segmentedPillChoice(convToolsAll[lang], cur == "all", func() {
									a.updateAppPrefs(func(p *client.AppPrefs) { p.AutoExpandTools = "all" })
								})
							})
						})
					},
				)

				settingsDynamicRow(
					func() string { return convCollapseTitle[a.lang.Get()] },
					func() string { return convCollapseSub[a.lang.Get()] },
					false,
					func() {
						myui.Switch(a.autoCollapseStepsSig, "").Label(func() string { return convCollapseTitle[a.lang.Get()] })
					},
				)
			})
		})

		// Group 3: New session defaults
		myui.Column().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
			settingsSectionHeading(func() string { return convDefaultsGroup[a.lang.Get()] })
			myui.Column().Style(groupCard()).Children(func() {
				settingsDynamicRow(
					func() string { return convDefAgentTitle[a.lang.Get()] },
					func() string { return convDefAgentSub[a.lang.Get()] },
					true,
					func() {
						settingsMenuSelect(
							func() string { return convDefAgentTitle[a.lang.Get()] },
							func() string {
								cur := a.appPrefs.Get().DefaultAgent
								if cur == "" {
									return convDefAgentAuto[a.lang.Get()]
								}
								return providerSpecFor(client.Provider(cur)).name
							},
							150,
							func(m *myui.Menu) {
								cur := a.appPrefs.Peek().DefaultAgent
								autoLbl := convDefAgentAuto[a.lang.Peek()]
								m.Item(autoLbl).Content(menuChoice(autoLbl, cur == "")).OnClick(func() {
									a.updateAppPrefs(func(p *client.AppPrefs) { p.DefaultAgent = "" })
								})
								for _, spec := range supportedProvidersCatalog {
									spec := spec
									id := string(spec.provider)
									m.Item(spec.name).Content(menuChoice(spec.name, cur == id)).OnClick(func() {
										a.updateAppPrefs(func(p *client.AppPrefs) { p.DefaultAgent = id })
									})
								}
							},
						)
					},
				)

				settingsDynamicRow(
					func() string { return convDefPermTitle[a.lang.Get()] },
					func() string { return convDefPermSub[a.lang.Get()] },
					true,
					func() {
						settingsMenuSelect(
							func() string { return convDefPermTitle[a.lang.Get()] },
							func() string { return permissionChoiceLabel(a.str(), a.appPrefs.Get().DefaultPermission) },
							160,
							func(m *myui.Menu) {
								cp := a.strPeek()
								cur := a.appPrefs.Peek().DefaultPermission
								modes := []client.PermissionMode{
									client.PermAsk,
									client.PermWorkspaceWrite,
									client.PermAuto,
									client.PermFullAccess,
								}
								for _, mode := range modes {
									modeStr := string(mode)
									lbl := permissionChoiceLabel(cp, modeStr)
									m.Item(lbl).Content(menuChoice(lbl, cur == modeStr)).OnClick(func() {
										a.updateAppPrefs(func(p *client.AppPrefs) { p.DefaultPermission = modeStr })
									})
								}
							},
						)
					},
				)

				settingsDynamicRow(
					func() string { return convDefWsTitle[a.lang.Get()] },
					func() string { return convDefWsSub[a.lang.Get()] },
					false,
					func() {
						myui.Dynamic(func() {
							lang := a.lang.Get()
							cur := a.appPrefs.Get().DefaultWorkspace
							segmentedPillTrack(func() {
								segmentedPillChoice(convDefWsLocal[lang], cur == "local", func() {
									a.updateAppPrefs(func(p *client.AppPrefs) { p.DefaultWorkspace = "local" })
								})
								segmentedPillChoice(convDefWsWorktree[lang], cur == "worktree", func() {
									a.updateAppPrefs(func(p *client.AppPrefs) { p.DefaultWorkspace = "worktree" })
								})
								segmentedPillChoice(convDefWsRemember[lang], cur == "remember", func() {
									a.updateAppPrefs(func(p *client.AppPrefs) { p.DefaultWorkspace = "remember" })
								})
							})
						})
					},
				)
			})
		})

		// Group 4: External links
		a.settingsAllowedLinksCard()
	})
}

func (a *App) settingsNotificationsSection() {
	myui.Watch(a.notifyApprovalSig.Get, func(on, _ bool) {
		if on != a.appPrefs.Peek().NotifyApproval {
			a.updateAppPrefs(func(p *client.AppPrefs) { p.NotifyApproval = on })
		}
	})
	myui.Watch(a.notifyTurnFinishedSig.Get, func(on, _ bool) {
		if on != a.appPrefs.Peek().NotifyTurnFinished {
			a.updateAppPrefs(func(p *client.AppPrefs) { p.NotifyTurnFinished = on })
		}
	})
	myui.Watch(a.notifyErrorSig.Get, func(on, _ bool) {
		if on != a.appPrefs.Peek().NotifyError {
			a.updateAppPrefs(func(p *client.AppPrefs) { p.NotifyError = on })
		}
	})
	myui.Watch(a.notifySoundSig.Get, func(on, _ bool) {
		if on != a.appPrefs.Peek().NotifySound {
			a.updateAppPrefs(func(p *client.AppPrefs) { p.NotifySound = on })
		}
	})
	myui.Watch(a.notifyDockBadgeSig.Get, func(on, _ bool) {
		if on != a.appPrefs.Peek().NotifyDockBadge {
			a.updateAppPrefs(func(p *client.AppPrefs) { p.NotifyDockBadge = on })
		}
	})

	isOff := func() bool { return a.appPrefs.Get().NotifyTiming == "off" }
	showBadge := runtime.GOOS != "ios" && runtime.GOOS != "android"

	myui.Column().Style(s.Gap(20), s.Width(s.Fill)).Children(func() {
		myui.DynamicOn(a.lang.Get, func(lang Lang) { settingsTitle(notifPageTitle[lang]) })

		// Group 1: Delivery
		myui.Column().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
			settingsSectionHeading(func() string { return notifDeliveryGroup[a.lang.Get()] })
			myui.Column().Style(groupCard()).Children(func() {
				settingsDynamicRow(
					func() string { return notifTimingTitle[a.lang.Get()] },
					func() string { return notifTimingSub[a.lang.Get()] },
					true,
					func() {
						myui.Dynamic(func() {
							lang := a.lang.Get()
							cur := a.appPrefs.Get().NotifyTiming
							segmentedPillTrack(func() {
								segmentedPillChoice(notifTimingBg[lang], cur == "background", func() {
									a.updateAppPrefs(func(p *client.AppPrefs) { p.NotifyTiming = "background" })
								})
								segmentedPillChoice(notifTimingAlways[lang], cur == "always", func() {
									a.updateAppPrefs(func(p *client.AppPrefs) { p.NotifyTiming = "always" })
								})
								segmentedPillChoice(notifTimingOff[lang], cur == "off", func() {
									a.updateAppPrefs(func(p *client.AppPrefs) { p.NotifyTiming = "off" })
								})
							})
						})
					},
				)

				settingsDynamicRow(
					func() string { return notifSoundTitle[a.lang.Get()] },
					func() string { return notifSoundSub[a.lang.Get()] },
					true,
					func() {
						myui.Switch(a.notifySoundSig, "").Label(func() string { return notifSoundTitle[a.lang.Get()] }).Disabled(isOff)
					},
				)

				if showBadge {
					settingsDynamicRow(
						func() string { return notifBadgeTitle[a.lang.Get()] },
						func() string { return notifBadgeSub[a.lang.Get()] },
						true,
						func() {
							myui.Switch(a.notifyDockBadgeSig, "").Label(func() string { return notifBadgeTitle[a.lang.Get()] })
						},
					)
				}

				settingsDynamicRow(
					func() string { return notifPreviewTitle[a.lang.Get()] },
					func() string { return notifPreviewSub[a.lang.Get()] },
					false,
					func() {
						myui.DynamicOn(a.lang.Get, func(lang Lang) {
							formAction(notifPreviewBtn[lang], false, a.sendTestNotification)
						})
					},
				)
			})
		})

		// Group 2: Notify me
		myui.Column().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
			settingsSectionHeading(func() string { return notifEventsGroup[a.lang.Get()] })
			myui.Column().Style(groupCard()).Disabled(isOff).Children(func() {
				settingsDynamicRow(
					func() string { return notifApproval[a.lang.Get()] },
					func() string { return notifApprovalSub[a.lang.Get()] },
					true,
					func() {
						myui.Switch(a.notifyApprovalSig, "").Label(func() string { return notifApproval[a.lang.Get()] })
					},
				)
				settingsDynamicRow(
					func() string { return notifFinished[a.lang.Get()] },
					func() string { return notifFinishedSub[a.lang.Get()] },
					true,
					func() {
						myui.Switch(a.notifyTurnFinishedSig, "").Label(func() string { return notifFinished[a.lang.Get()] })
					},
				)
				settingsDynamicRow(
					func() string { return notifError[a.lang.Get()] },
					func() string { return notifErrorSub[a.lang.Get()] },
					false,
					func() {
						myui.Switch(a.notifyErrorSig, "").Label(func() string { return notifError[a.lang.Get()] })
					},
				)
			})
		})
	})
}

func (a *App) settingsDevToolsSection() {
	myui.Watch(a.termCopySelectSig.Get, func(on, _ bool) {
		if on != a.appPrefs.Peek().TerminalCopySelect {
			a.updateAppPrefs(func(p *client.AppPrefs) { p.TerminalCopySelect = on })
		}
	})
	myui.Watch(a.termOptionAltSig.Get, func(on, _ bool) {
		if on != a.appPrefs.Peek().TerminalOptionAlt {
			a.updateAppPrefs(func(p *client.AppPrefs) { p.TerminalOptionAlt = on })
		}
	})
	myui.Watch(a.diffWrapSig.Get, func(on, _ bool) {
		if on != a.appPrefs.Peek().DiffWrapLines {
			a.updateAppPrefs(func(p *client.AppPrefs) { p.DiffWrapLines = on })
		}
	})

	saveTermFont := func() {
		fam := strings.TrimSpace(a.termFontDraft.Peek())
		a.termFontDraft.Set(fam)
		if fam != a.appPrefs.Peek().TerminalFontFamily {
			a.updateAppPrefs(func(p *client.AppPrefs) { p.TerminalFontFamily = fam })
		}
	}
	stepTermSize := func(delta float32) {
		cur := a.appPrefs.Peek().TerminalFontSize
		next := cur + delta
		if next < 11 {
			next = 11
		} else if next > 18 {
			next = 18
		}
		if next != cur {
			a.updateAppPrefs(func(p *client.AppPrefs) { p.TerminalFontSize = next })
		}
	}

	myui.Column().Style(s.Gap(20), s.Width(s.Fill)).Children(func() {
		myui.DynamicOn(a.lang.Get, func(lang Lang) { settingsTitle(devToolsPageTitle[lang]) })

		if terminalAvailable() {
			myui.Column().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
				settingsSectionHeading(func() string { return devTermGroup[a.lang.Get()] })
				myui.Column().Style(groupCard()).Children(func() {
					// Font family
					settingsDynamicRow(
						func() string { return devTermFontTitle[a.lang.Get()] },
						func() string { return devTermFontSub[a.lang.Get()] },
						true,
						func() {
							myui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
								in := myui.TextInput(a.termFontDraft).
									Placeholder("monospace").
									OnSubmit(saveTermFont)
								in.Label(func() string { return devTermFontTitle[a.lang.Get()] }).Style(
									s.Width(150), formField(), s.Font("monospace"), s.FontSize(12),
								)
								myui.DynamicOn(a.lang.Get, func(lang Lang) {
									formAction(stringsFor(lang).Save, false, saveTermFont)
								})
							})
						},
					)

					// Font size stepper (11 - 18 pt)
					settingsDynamicRow(
						func() string { return devTermSizeTitle[a.lang.Get()] },
						func() string { return devTermSizeSub[a.lang.Get()] },
						true,
						func() {
							myui.Row().Style(
								s.Direction(s.Horizontal), s.Align(s.Center), s.Height(30), s.Padding(0, 3), s.Radius(rheaRadiusControl),
								s.Background(colSurfaceRaised), s.BorderWidth(1), s.BorderColor(colHairlineFirm), s.NoShrink(true),
							).Children(func() {
								decBtn := myui.Row().Style(
									s.Width(compactControl), s.Height(compactControl), s.Radius(rheaRadiusKeycap),
									s.Align(s.Center), s.Justify(s.Center),
									s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
									s.Disabled(s.Opacity(0.35), s.Cursor(s.CursorDefault)), s.Cursor(s.CursorPointer),
								).Disabled(func() bool { return a.appPrefs.Get().TerminalFontSize <= 11 }).
									Focusable().Role(myui.RoleButton).Label(func() string { return devTermDecSize[a.lang.Get()] }).
									OnClick(func() { stepTermSize(-1) })
								decBtn.Children(func() { glyph(icMinus, 11, colTextSecondary) })

								myui.Text(func() string {
									return fmt.Sprintf("%.0f pt", a.appPrefs.Get().TerminalFontSize)
								}).Style(s.MinWidth(48), s.TextAlign(s.Center), s.FontSize(12.5), s.FontWeight(s.Medium), s.NoWrap(true))

								incBtn := myui.Row().Style(
									s.Width(compactControl), s.Height(compactControl), s.Radius(rheaRadiusKeycap),
									s.Align(s.Center), s.Justify(s.Center),
									s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
									s.Disabled(s.Opacity(0.35), s.Cursor(s.CursorDefault)), s.Cursor(s.CursorPointer),
								).Disabled(func() bool { return a.appPrefs.Get().TerminalFontSize >= 18 }).
									Focusable().Role(myui.RoleButton).Label(func() string { return devTermIncSize[a.lang.Get()] }).
									OnClick(func() { stepTermSize(1) })
								incBtn.Children(func() { glyph(icPlus, 11, colTextSecondary) })
							})
						},
					)

					// Copy on select
					settingsDynamicRow(
						func() string { return devTermCopyTitle[a.lang.Get()] },
						func() string { return devTermCopySub[a.lang.Get()] },
						runtime.GOOS == "darwin",
						func() {
							myui.Switch(a.termCopySelectSig, "").Label(func() string { return devTermCopyTitle[a.lang.Get()] })
						},
					)

					// Option as Alt (macOS)
					if runtime.GOOS == "darwin" {
						settingsDynamicRow(
							func() string { return devTermOptAltTitle[a.lang.Get()] },
							func() string { return devTermOptAltSub[a.lang.Get()] },
							false,
							func() {
								myui.Switch(a.termOptionAltSig, "").Label(func() string { return devTermOptAltTitle[a.lang.Get()] })
							},
						)
					}
				})
			})
		}

		// Diff viewer
		myui.Column().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
			settingsSectionHeading(func() string { return devDiffGroup[a.lang.Get()] })
			myui.Column().Style(groupCard()).Children(func() {
				settingsDynamicRow(
					func() string { return devDiffLayoutTitle[a.lang.Get()] },
					func() string { return devDiffLayoutSub[a.lang.Get()] },
					true,
					func() {
						myui.Dynamic(func() {
							cp := a.str()
							cur := a.appPrefs.Get().DefaultDiffLayout
							segmentedPillTrack(func() {
								segmentedPillChoice(cp.DiffUnified, cur == "unified", func() {
									a.updateAppPrefs(func(p *client.AppPrefs) { p.DefaultDiffLayout = "unified" })
								})
								segmentedPillChoice(cp.DiffSplit, cur == "split", func() {
									a.updateAppPrefs(func(p *client.AppPrefs) { p.DefaultDiffLayout = "split" })
								})
							})
						})
					},
				)

				settingsDynamicRow(
					func() string { return devDiffWrapTitle[a.lang.Get()] },
					func() string { return devDiffWrapSub[a.lang.Get()] },
					false,
					func() {
						myui.Switch(a.diffWrapSig, "").Label(func() string { return devDiffWrapTitle[a.lang.Get()] })
					},
				)
			})
		})
	})
}
