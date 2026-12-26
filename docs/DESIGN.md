# Shoal 设计规范

> **视觉基准**：Linear × macOS 原生质感（基于 [shadcn/ui Rhea](https://ui.shadcn.com/docs/changelog/2026-05-rhea) Neutral 调色板演进）· 利落圆角、三层柔和表面层级、字重克制、紧凑间距与高信息密度。\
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

## 2. Linear × macOS 视觉原则与原生映射

1. **三层表面层级（Shell → Subtle Canvas → Canvas / Elevated Surface）**：
   - **Shell（`colShellBg`）**：窗口外壳、标题栏、左侧会话侧边栏及桌面/平板设置左侧导航栏落于安静中性外壳底色（亮色 `#f5f5f7` / 暗色 `#101012`）。
   - **Subtle Canvas（`colCanvasSubtle`）**：底部提交 Dock、表单输入凹槽、空态图标底与轻量状态条使用柔和子画布底色（亮色 `#fafafa` / 暗色 `#121214`），与卡片/主画布拉开细腻层级。
   - **Canvas & Elevated Surface（`colCanvasBg` / `colSurfaceRaised`）**：主对话区、右侧工作区面板及设置内容区经 `framedSurface` 以 `14 DIP` 圆角内嵌画布（亮色 `#ffffff` / 暗色 `#161618`）浮于外壳之上，配 `1px` 极细边环（`colHairline`）与轻投影（`colPaneShadow`）；分组卡片、浮层菜单与对话框进一步抬升至 `colSurfaceRaised`（亮色 `#ffffff` / 暗色 `#1d1d20`），配微阴影 `colCardShadow` / `colMenuShadow`。
2. **中性色克制与字重克制**：
   - 亮色模式：纯白画布 `#ffffff` 配冷中性外壳 `#f5f5f7` 与 `#fafafa` 子画布，主文本 `#0a0a0a`（对比度 > 19:1）。
   - 暗色模式：深炭黑外壳 `#101012` → 子画布 `#121214` → 内嵌画布 `#161618` → 抬升卡片 `#1d1d20`，主文本 `#fafafa`（对比度 > 17:1）。
   - **字重克制**：常规正文、设置行标签、Ghost / Elevated Secondary / Soft Destructive 按钮优先使用 `Regular`；仅主标题、当前分支、关键数字与实心主操作按钮（`Primary` / 确认弹窗 `Destructive`）使用 `Medium` / `Semibold`。
   - 保留 Shoal 语义色：工作态旋转指示器固定为 Shoal 蓝（`#2563eb` / `#6aa6ff`，满足 WCAG >= 3:1 非文本对比度）；语义色（成功/警告/危险）仅用于状态点、风险徽章、Diff 统计和破坏性操作。
3. **四档统一按钮语义与单视口主按钮约束**：
   - 全站常规与危险按钮统一收口到 `internal/ui/controls.go` 的共享原语，严格分为四类：
     1. **Ghost（`ghostButton` / `panelButton` / `iconBtn`）**：默认透明无边框，仅在悬停/按下时浮出柔和底色，用于工具栏、次级图标与行内轻量动作。
     2. **Elevated Secondary（`secondaryButton`）**：亮色纯白 `#ffffff` / 暗色 `#222226` 配 `1px` 细边（`colSecondaryBtnBorder`）与微投影（`colSecondaryBtnShadow`），作为全站常规操作按钮默认形态。
     3. **Primary（`primaryButton` / `addButton`）**：深炭黑/亮白实心（亮色 `#18181b` / 暗色 `#f4f4f5`），内置独立禁用态渲染（禁用时不再整块降透明，切换至 `colPrimaryDisabledBg` / `colPrimaryDisabledInk` / `colPrimaryDisabledBorder`）。**同一视口最多出现 1 个实心 Primary 按钮，仅用于当前唯一可执行的核心确认动作。**
     4. **Destructive（`softDestructiveButton` / `destructiveButton`）**：行内与面板危险触发采用克制的柔和红底（`colDangerWash` + `colDangerBorder` + `colDangerInk`，满足 WCAG AA >= 4.5:1）；模态删除确认弹窗的最终破坏性确认按钮采用实心 `Palette.Danger`。
4. **利落圆角密度与跨端触控尺度**：
   - 桌面控件遵循紧凑高度（`24 / 28 / 30 / 32 DIP`）与收紧后的通用圆角阶梯（`5 / 7 / 9 / 12 / 14 DIP`）；悬浮消息输入框卡片保留 `20 DIP`（`rheaRadiusComposer`）。
   - 手机与紧凑触控场景通过 `pickerDimension(desktop, touch)` 保证列表项与关键触发器达到 `44–48 DIP` 最小点击高度，并结合 `ctx.SafeArea()` 处理顶部刘海、底部指示条与软键盘避让。

---

## 3. 设计 Token（`internal/ui/theme.go` & `internal/ui/controls.go`）

### 3.1 颜色 Token（Light / Dark）

| Token | 语义 | Light | Dark | 用途 |
| --- | --- | --- | --- | --- |
| `colShellBg` | `--sidebar` | `#f5f5f7` | `#101012` | 窗口外壳、标题栏、左侧会话栏与设置导航栏 |
| `colCanvasSubtle` | 子画布底 | `#fafafa` | `#121214` | 底部提交 Dock、表单输入凹槽、空态图标底、轻量状态条 |
| `colCanvasBg` | `--background` | `#ffffff` | `#161618` | 内嵌主对话画布、右侧工作区画布、设置内容区、移动端页底 |
| `colSurfaceRaised` | `--card` / `--popover` | `#ffffff` | `#1d1d20` | 分组卡片、输入框、审批卡、搜索面板、浮层菜单与 Sheet |
| `colSurfaceSubtle` | `--muted` / `--secondary` | `#f4f4f5` | `#262626` | 代码块、轻量徽章底、骨架屏占位 |
| `colTabTrack` / `colTabActive` | 分段轨道 / 活动滑块 | `#f4f4f5` / `#ffffff` | `#141416` / `#27272b` | 设置外观/语言/配对/项目图标/检查器/Diff 分段控件 |
| `colUserBubble` | 用户消息气泡 | `#f4f4f5` | `#262626` | 用户消息气泡、附件卡片 |
| `colRowSelected` | `--sidebar-accent` | `#e9e9ec` | `#26262a` | 侧栏、列表、菜单与标签选中态 |
| `colRowHover` / `colBarHover` | 悬停态 | `rgba(10,10,14,0.055)` | `rgba(255,255,255,0.06)` | 列表行、工具栏按钮与分段未选项悬停 |
| `colBarPressed` | 按下态 | `rgba(10,10,14,0.09)` | `rgba(255,255,255,0.11)` | 所有可点击行项与 Ghost 按钮按压反馈 |
| `Palette.Text` | `--foreground` | `#0a0a0a` | `#fafafa` | 主标题、正文与选中标签文字 |
| `colTextSecondary` | `--muted-foreground` | `#525252` | `#a3a3a3` | 次级描述、元数据、未选中标签 |
| `colTextTertiary` | 弱化文本 | `#737373` | `#737373` | 占位符、时间戳、分组标题 |
| `colPrimaryBg` / `colPrimaryHover` | `--primary` | `#18181b` / `#27272a` | `#f4f4f5` / `#ffffff` | 核心主操作按钮（每视口至多 1 个） |
| `colPrimaryInk` | `--primary-foreground` | `#fafafa` | `#18181b` | 主按钮与实心危险确认按钮文字及图标 |
| `colPrimaryDisabledBg` / `Ink` / `Border` | 独立禁用态 | `#f4f4f5` / `#a1a1aa` / `8%` | `#202024` / `#52525b` / `7%` | 按钮禁用态专属表面与文字（配合 `DimDisabled(false)`） |
| `colSecondaryBtnBg` / `Hover` / `Border` | Elevated Secondary | `#ffffff` / `#f7f7f9` / `10%` | `#222226` / `#2a2a2f` / `10%` | 常规次级按钮材质，配 `colSecondaryBtnShadow` 微投影 |
| `colHairline` | `--border` | `rgba(10,10,14,0.07)` | `rgba(255,255,255,0.08)` | 分割线、卡片内线、画布边环 |
| `colHairlineFirm` | `--input` / ring | `rgba(10,10,14,0.11)` | `rgba(255,255,255,0.14)` | 浮层与弹窗外环、次级按钮悬停边环 |
| `colControlBorder` / `colFocusBorder` | 交互边环 / 聚焦边环 | `46%` / `50%` | `38%` / `42%` | 满足 WCAG 1.4.11 >= 3:1 的表单输入与聚焦边环 |
| `Palette.Danger` / `colDangerInk` / `colDangerWash` | `--destructive` | `#dc2626` / `#b91c1c` / `8%` | `#ff6467` / `#ff6467` / `14%` | 错误、高风险审批、柔和/实心破坏性操作 |
| `Palette.Warning` / `colWarnWash` | 审批/警告 | `#b4690e` / `10%` | `#f5b942` / `15%` | 待审批、证书不匹配、中风险 |
| `Palette.Success` / `colSuccessWash` | 成功/新增 | `#16a34a` / `10%` | `#34d399` / `15%` | 已连接、通过检查、Diff 新增 |
| `colSpinner` | Shoal 工作态蓝 | `#2563eb` | `#6aa6ff` | 运行中旋转指示器 |
| `colAccentTint` | 品牌点缀 | `#6d4aff` | `#9375ff` | GitHub 链接、子代理计数、收藏星标 |

### 3.2 圆角、尺寸与阴影 Token

| Token | 数值（DIP） | 使用位置 |
| --- | --- | --- |
| `rheaRadiusKeycap` | `5` | 快捷键徽章（`rheaKbd`）、极小角标、面包屑项、紧凑辅助图标按钮 |
| `rheaRadiusControl` | `7` | 标准按钮、图标按钮、分段控件活动滑块、侧栏/设置/面板/选择器/移动端会话行 |
| `rheaRadiusField` | `9` | 表单输入框、分段控件轨道、代码/命令块、空态/错误图标底、附件芯片、活动卡片 |
| `rheaRadiusPopover` | `12` | 分组卡片（`groupCard`）、下拉菜单、Popover、Toast、队列浮条、GitHub 摘要卡 |
| `rheaRadiusPane` | `14` | 内嵌工作区画布（`framedSurface`）、对话框（`dialogSurface`）、搜索面板、附件预览窗 |
| `rheaRadiusComposer` | `20` | 悬浮消息输入框卡片 |
| `compactControl` / `toolbarControl` / `pickerRowHeight` | `24 / 28 / 32` | 极紧凑按钮、标题栏/工具栏按钮、选择器与表单标准行高 |
| `settingsRowHeight` / `settingsDetailHeight` | `48 / 56` | 设置页单行与带副标题行最小高度 |
| `colSecondaryBtnShadow` / `colCardShadow` | `Y:1 Blur:2` / `Y:1 Blur:3` | Elevated Secondary 按钮轻投影、分组卡片微浮影 |
| `colPaneShadow` / `colTabShadow` | `Y:1 Blur:4` / `Y:1 Blur:2` | 内嵌画布轻浮影、分段活动滑块与移动端悬浮胶囊投影 |
| `colComposerLift` / `colMenuShadow` | `Y:6 Blur:20` / `Y:12 Blur:32` | 输入框/审批浮卡投影、浮层菜单/弹窗/Toast 投影 |

---

## 4. 共享控件与状态规范（`internal/ui/controls.go`）

- **画布与卡片**：`framedSurface`（`Radius(14)` 内嵌画布）、`groupCard`（`Radius(12)` + `colCardShadow` 设置/历史分组卡片）、`menuSurface` / `pickerSurface`（`Radius(12)` 浮层菜单与选择器）、`dialogSurface`（`Radius(14)` 自适应模态对话框）。
- **分段控件**：`segmentedTabsTrack` + `segmentedTab`（动态标签）、`segmentedTrack` + `segmentedChoice`（通用紧凑/撑满分段切换），轨道 `Radius(9)`、活动滑块 `Radius(7)`（同心圆角）并带 `colHairline` 细边与 `colTabShadow`。
- **统一按钮与徽章**：底层由 `uiButtonBase` / `uiButton` 统一收口四档按钮语义：`ghostButton`（含 `panelButton`、`iconBtn` / `iconButtonBase`、`copyIconBtn`）、`secondaryButton`（含 `sizedActionBtn(..., false)`、`quietActionPill(..., false)`、`gitErrorActionBtn(..., false)`）、`primaryButton`（含 `addButton`、`sizedActionBtn(..., true)`、`quietActionPill(..., true)`）与 `softDestructiveButton`（`dangerActionBtn`）/ `destructiveButton`；徽章统一走 `rheaPillBadge`、`rheaWrappingPillBadge`、`rheaKbd`。
- **输入与搜索**：`formField`、`settingsSearchField`（`Radius(9)` + `colCanvasSubtle` + `colControlBorder` + `colFocusBorder` 聚焦环）、`embeddedSearch`、`clearSearch`。
- **可达状态与交互反馈**：
  - 所有交互控件区分 **悬停**、**按下**、**键盘焦点**（`FocusRingWidth: 2`）、**选中**（`colRowSelected` / `colTabActive`）和 **禁用**（`uiButtonBase` 通过 `DimDisabled(false)` 切换至 `colPrimaryDisabledBg` / `colPrimaryDisabledInk` / `colPrimaryDisabledBorder` + `CursorDefault` 并拦截点击）。
  - 加载态优先使用 `rheaSkeletonBar` 或 `loadingMessage` / `panelLoading`；空态统一复用带 `colCanvasSubtle` 图标底的 `emptyMessage` 并提供下一步动作；错误态使用 `panelErrorState` / `compactErrorState` / `inlineErrorRow` 交代原因并提供 Elevated Secondary 重试入口。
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
