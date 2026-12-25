# Shoal Rhea 设计规范

> **视觉基准**：[shadcn/ui Rhea](https://ui.shadcn.com/docs/changelog/2026-05-rhea) · Neutral 配色体系、柔和圆角、紧凑间距与高信息密度。\
> **技术栈**：Go + MyGo Native UI（`github.com/egoist/mygo v1.0.0-beta.13`）。\
> **适用范围**：Shoal 全量原生界面（桌面端、平板端、手机端）。

---

## 1. 视口布局与信息架构

### 1.1 三种视口布局模式（`internal/ui/state.go:classifyWidth`）

| 布局模式 | 视口宽度（DIP） | 结构与壳层 | 导航与侧边栏 | 工作区面板 / 检查器 |
| --- | --- | --- | --- | --- |
| **Desktop** | `>= 960` | 顶部统一标题栏（40 DIP）+ 左/中/右三栏，可拖拽分隔条 | 左侧直接落于外壳 `colShellBg`，可折叠滑入滑出（`210–320`，默认 `268`） | 右侧常驻内嵌画布（`320+`，默认 `380`），支持放大至全宽 |
| **Tablet** | `640–959` | 顶部统一标题栏 + 左/中双栏 | 左侧可折叠（`200–300`），同样直接落于外壳 `colShellBg` | 底部原生 Sheet 抽屉（`mobileInspector`） |
| **Mobile** | `< 640` | `myui.Router` 原生导航栈（`/hosts` → `/session/{host}/{id}` / `/draft`），边缘右滑返回 | 首页 `/hosts` 即统一多主机全部会话列表，右上角悬浮操作胶囊 `[ + \| ⚙ ]` | 底部原生 Sheet 抽屉（`mobileInspector`），支持手势展开与键盘避让 |

### 1.2 核心入口与交互边界

- **设置（Settings）**：
  - 统一路由：桌面端、平板端与手机端全部设置入口（侧边栏/首页齿轮按钮、`⌘,`、`/settings`、搜索面板「设置: …」结果项，以及模型选择器「配置 Agent…」、项目工作树配置等上下文入口）均经由视口感知的 `visitSettings` 路由；视口跨过 `640 DIP` 阈值时同步协调桌面 `settingsOpen` 与移动端 `mobileSettings` 状态，避免移动端残留 `settingsOpen`。全端覆盖个人（外观、通用、对话、通知、动态、快捷键）与设备（主机、智能体、项目、工作树、终端与差异）共 11 个分区；主机切换与管理集中在设置页。
  - Desktop / Tablet：覆盖主工作区，左侧导航栏保持与对话侧边栏一致的宽度与外壳背景（左上角「← 返回对话」），右侧内容区以 `framedSurface` 呈现。
  - Mobile：保留底部 `pickerSheet`（支持下拉关闭与安全区键盘避让），采用二级索引-详情结构：索引页提供搜索框与分组卡片，`DEVICE` 组置顶（`主机` 位于首位便于快速远程配对），`PERSONAL` 组紧随其后，全部列表项与深链/详情页返回头部均保持 `>= 48 DIP` 触控高度；深链调用直达目标分区详情视图并可一键返回索引页。
- **搜索与选择器（Palette / Pickers）**：
  - 搜索面板入口：侧边栏「搜索」行、`⌘K` 快捷键；新建项目入口：`⇧⌘N` 与「添加项目」。
  - Desktop / Tablet 为居顶浮层 Dialog（`paletteOverlay`），Mobile 或高度 `< 480 DIP` 自动切换为底部原生 Sheet（`pickerPresentation` / `pickerSheet`）。
- **工作区面板（Workspace Panel / Inspector）**：
  - 入口：标题栏右侧面板按钮、`⌘I` 快捷键、Mobile 会话顶栏右侧胶囊按钮、子代理委派入口、Markdown 工作区文件链接与 GitHub 链接。
  - 完整 Engine（实现 `repositoryClient`）呈现多标签工作区面板（面板首页、更改、历史、提交详情、GitHub PR/Issue、已关联项、文件查看器、本地终端、侧边对话、主机）；基础客户端呈现变更（Diff）与主机（Host）双标签检查器。
- **瞬态反馈与输入约定**：
  - 瞬态错误与操作提示统一走右下角原生 Toast（`ToastViewportBase` / `AddToast`），不使用顶部全宽彩色警告横幅。
  - 工具审批与项目信任弹窗支持 `1`（允许）/ `2`（拒绝）快捷键，输入框聚焦或模态打开时不抢占按键；中文 IME 组字期间 `Enter` 仅确认候选词，不触发发送。

---

## 2. Rhea 视觉原则与原生映射

1. **双层柔和画布（Sidebar-Inset Hierarchy）**：
   - 窗口外壳、标题栏、左侧会话侧边栏及桌面/平板设置左侧导航栏直接位于柔和中性底色 `colShellBg` 上，保持通透。
   - 主对话区、右侧工作区面板及设置内容区通过 `framedSurface` 以 `16 DIP` 圆角内嵌画布 `colCanvasBg` 浮于外壳之上，配 `1px` 极细边环（`colHairline`）与轻投影（`colPaneShadow`）。
2. **中性色克制与清晰对比（Official Neutral Light / Dark）**：
   - 亮色模式：纯白画布 `#ffffff` 配微暖中性外壳 `#f5f5f6` 与 `#f4f4f5` 柔灰填充，主文本 `#0a0a0a`（对比度 > 19:1）。
   - 暗色模式：深炭黑画布 `#0a0a0a` 配 `#171717` 外壳/卡片与 `#262626` 次级填充，主文本 `#fafafa`（对比度 > 19:1）。
   - 保留 Shoal 语义色：工作态旋转指示器固定为 Shoal 蓝（`#2563eb` / `#6aa6ff`，满足 WCAG >= 3:1 非文本对比度）；语义色（成功/警告/危险）仅用于状态点、风险徽章、Diff 统计和破坏性操作。
3. **紧凑控件密度与跨端触控尺度**：
   - 桌面控件遵循 Rhea 紧凑高度（`24 / 28 / 30 / 32 DIP`）与统一圆角阶梯（`6 / 10 / 12 / 14 / 16 / 20 DIP`）。
   - 手机与紧凑触控场景通过 `pickerDimension(desktop, touch)` 保证列表项与关键触发器达到 `44–48 DIP` 最小点击高度，并结合 `ctx.SafeArea()` 处理顶部刘海、底部指示条与软键盘避让。

---

## 3. 设计 Token（`internal/ui/theme.go` & `internal/ui/controls.go`）

### 3.1 颜色 Token（Light / Dark）

| Token | 语义 | Light | Dark | 用途 |
| --- | --- | --- | --- | --- |
| `colShellBg` | `--sidebar` | `#f5f5f6` | `#171717` | 窗口外壳、标题栏、左侧会话栏与设置导航栏 |
| `colCanvasBg` | `--background` | `#ffffff` | `#0a0a0a` | 内嵌主对话画布、右侧工作区画布、设置内容区、移动端页底 |
| `colSurfaceRaised` | `--card` / `--popover` | `#ffffff` | `#171717` | 分组卡片、输入框、审批卡、搜索面板、浮层菜单与 Sheet |
| `colSurfaceSubtle` | `--muted` / `--secondary` | `#f4f4f5` | `#262626` | 表单输入底、代码块、轻量图标底、空态徽标底 |
| `colTabTrack` / `colTabActive` | 分段轨道 / 活动滑块 | `#f4f4f5` / `#ffffff` | `#1b1b1d` / `#2e2e32` | 设置外观/语言/配对/项目图标/检查器/Diff 分段控件 |
| `colUserBubble` | 用户消息气泡 | `#f4f4f5` | `#262626` | 用户消息气泡、附件卡片 |
| `colRowSelected` | `--sidebar-accent` | `#e9e9ec` | `#262626` | 侧栏、列表、菜单与标签选中态 |
| `colRowHover` / `colBarHover` | 悬停态 | `rgba(10,10,10,0.045)` | `rgba(255,255,255,0.06)` | 列表行、工具栏按钮与分段未选项悬停 |
| `colBarPressed` | 按下态 | `rgba(10,10,10,0.09)` | `rgba(255,255,255,0.11)` | 所有可点击行项与按钮的按压反馈 |
| `Palette.Text` | `--foreground` | `#0a0a0a` | `#fafafa` | 主标题、正文与选中标签文字 |
| `colTextSecondary` | `--muted-foreground` | `#525252` | `#a3a3a3` | 次级描述、元数据、未选中标签 |
| `colTextTertiary` | 弱化文本 | `#737373` | `#737373` | 占位符、时间戳、分组标题 |
| `colPrimaryBg` / `colPrimaryHover` | `--primary` | `#171717` / `#2e2e2e` | `#e5e5e5` / `#ffffff` | 主操作按钮（发送、允许、保存、添加） |
| `colPrimaryInk` | `--primary-foreground` | `#fafafa` | `#171717` | 主按钮文字与图标 |
| `colHairline` | `--border` | `rgba(10,10,10,0.08)` | `rgba(255,255,255,0.10)` | 分割线、卡片内线、画布边环 |
| `colHairlineFirm` | `--input` / ring | `rgba(10,10,10,0.14)` | `rgba(255,255,255,0.16)` | 按钮描边、输入框、浮层与弹窗外环 |
| `colFocusBorder` | `--ring` | `rgba(10,10,10,0.30)` | `rgba(255,255,255,0.34)` | 聚焦输入框边环 |
| `Palette.Danger` / `colDangerWash` | `--destructive` | `#dc2626` / `9%` | `#ff6467` / `16%` | 错误、高风险审批、删除/移除 |
| `Palette.Warning` / `colWarnWash` | 审批/警告 | `#b4690e` / `10%` | `#f5b942` / `15%` | 待审批、证书不匹配、中风险 |
| `Palette.Success` / `colSuccessWash` | 成功/新增 | `#16a34a` / `10%` | `#34d399` / `15%` | 已连接、通过检查、Diff 新增 |
| `colSpinner` | Shoal 工作态蓝 | `#2563eb` | `#6aa6ff` | 运行中旋转指示器 |
| `colAccentTint` | 品牌点缀 | `#6d4aff` | `#9375ff` | GitHub 链接、子代理计数、收藏星标 |

### 3.2 圆角、尺寸与阴影 Token

| Token | 数值（DIP） | 使用位置 |
| --- | --- | --- |
| `rheaRadiusKeycap` | `6` | 快捷键徽章（`rheaKbd`）、小标签、面包屑项、紧凑辅助图标按钮 |
| `rheaRadiusControl` | `10` | 标准按钮、图标按钮、侧栏/设置/面板/选择器/移动端会话行、标签页项 |
| `rheaRadiusField` | `12` | 表单输入框、分段控件轨道、代码/命令块、附件芯片、图片缩略图、活动卡片 |
| `rheaRadiusPopover` | `14` | 分组卡片（`groupCard`）、下拉菜单、Popover、Toast、队列浮条、GitHub 摘要卡 |
| `rheaRadiusPane` | `16` | 内嵌工作区画布（`framedSurface`）、对话框（`dialogSurface`）、搜索面板、附件预览窗 |
| `rheaRadiusComposer` | `20` | 悬浮消息输入框卡片 |
| `compactControl` / `toolbarControl` / `pickerRowHeight` | `24 / 28 / 32` | 极紧凑按钮、标题栏/工具栏按钮、选择器与表单标准行高 |
| `settingsRowHeight` / `settingsDetailHeight` | `48 / 56` | 设置页单行与带副标题行最小高度 |
| `colPaneShadow` / `colTabShadow` | `Y:1 Blur:4` / `Y:1 Blur:2` | 内嵌画布轻浮影、分段活动滑块与移动端悬浮胶囊投影 |
| `colComposerLift` / `colMenuShadow` | `Y:6 Blur:20` / `Y:12 Blur:32` | 输入框/审批浮卡投影、浮层菜单/弹窗/Toast 投影 |

---

## 4. 共享控件与状态规范（`internal/ui/controls.go`）

- **画布与卡片**：`framedSurface`（`Radius(16)` 内嵌画布）、`groupCard`（`Radius(14)` 设置/历史分组卡片）、`menuSurface` / `pickerSurface`（`Radius(14)` 浮层菜单与选择器）、`dialogSurface`（`Radius(16)` 自适应模态对话框）。
- **分段控件**：`segmentedTabsTrack` + `segmentedTab`（动态标签）、`segmentedTrack` + `segmentedChoice`（通用紧凑/撑满分段切换），统一复用 `colTabTrack`、`colTabActive`、`colTabShadow`。
- **按钮与徽章**：`addButton`、`sizedActionBtn` / `actionButtonBase`、`destructiveButton`、`dangerActionBtn`、`quietActionPill`、`iconBtn` / `iconButtonBase`、`copyIconBtn`、`panelButton`、`rheaPillBadge`、`rheaKbd` / `keycapBadge`。
- **输入与搜索**：`formField`、`settingsSearchField`、`embeddedSearch`、`clearSearch`。
- **可达状态与交互反馈**：
  - 所有交互控件区分 **悬停**（`colRowHover` / `colBarHover`）、**按下**（`colBarPressed` / `Opacity`）、**键盘焦点**（`FocusRingWidth: 2`）、**选中**（`colRowSelected` / `colTabActive`）和 **禁用**（`Opacity(0.45)` + `CursorDefault` + 拦截点击）。
  - 加载态优先使用 `rheaSkeletonBar` 或 `loadingMessage` / `panelLoading`；空态统一复用 `emptyMessage` 并提供下一步动作；错误态明确说明原因并提供重试入口。
  - 无悬停触控设备通过 `ctx.Preferences().NoHover` 与 `pickerDimension` 保证关闭/删除/放弃等次级操作常驻可达。

---

## 5. 全量界面模块映射

| 模块 | 主要源码文件 | 覆盖范围 |
| --- | --- | --- |
| 主题与共享控件 | `theme.go`, `controls.go`, `icons.go`, `state.go` | Light/Dark 调色板、自适应语义 Token、Markdown 主题、共享原语 |
| 主壳层与标题栏 | `app.go`, `navigation.go` | Desktop/Tablet 标题栏、分隔条、内嵌画布、Mobile Router、Toast 视口 |
| 侧边栏与移动端首页 | `sidebar.go`, `sidebar_controls.go`, `sidebar_places.go`, `session_card.go` | 多主机分组/筛选/排序/置顶/休眠/归档、悬浮会话卡、移动端首页与操作菜单 |
| 对话流与附件 | `transcript.go`, `pictures.go`, `attachments.go`, `attachment_chip.go`, `delegation.go` | 用户气泡、Markdown 回复、工具折叠、子代理委派树与托盘、附件缩略图与预览弹窗 |
| 输入框、补全与审批 | `composer.go`, `composer_cargo.go`, `composer_completion.go`, `location.go`, `context_usage.go`, `project_trust.go` | 悬浮输入框、队列浮条、`/` `@` `$` 补全浮层、模型/位置/权限选择器、审批与项目信任卡 |
| 设置与项目管理 | `settings.go`, `settings_projects.go`, `settings_cleanup.go`, `project_icon.go` | 7 个设置分区、桌面左栏+右画布、移动底部 Sheet、远程配对、Agent 配置、项目图标、工作树清理 |
| 搜索与项目选择器 | `palette.go`, `project_picker.go`, `mobile_picker.go` | `⌘K` 全局搜索面板、`⇧⌘N` 目录浏览选择器、自适应 `pickerSheet` / `actionSheet` |
| 工作区面板与检查器 | `inspector.go`, `panel.go`, `panel_git.go`, `panel_git_empty.go`, `panel_git_patch.go`, `panel_files.go`, `panel_github.go`, `panel_chat.go`, `history_graph.go`, `history_detail.go`, `panel_terminal.go` | 多标签条、面板首页、Git 更改/差异/提交/分支、提交历史图与详情、GitHub PR/Issue/关联项、文件浏览器、本地终端、侧边对话、主机检查器 |

---

## 6. 验证入口与覆盖边界

- **行为与布局回归**：`go test ./internal/ui`（覆盖桌面/平板/手机布局、安全区、键盘避让、设置、搜索面板、审批、工作区面板、主题对比度等）。
- **静态与依赖边界检查**：`go tool mygo vet ./internal/ui`、`bash scripts/ci/check-deps.sh`、`go test ./...`、`make engine`。
- **桌面与窄窗真实截图验证**：使用 `go build -tags e2e ./cmd/shoal` 搭配 `-mock`、`-theme light|dark`、`-width` / `-height` 及 `MYGO_AUTOMATION` Unix socket 驱动窗口截图。
- **平台覆盖说明**：桌面宽窗与窄窗通过本机原生构建和截图验证；手机与平板通过 MyGo 布局/安全区/触控回归测试及桌面窄窗截图验证，真机与模拟器需在具备对应运行环境的设备上另行覆盖。
