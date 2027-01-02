# Shoal Agent 开发约定

本文件集中维护 Shoal 的项目约束和交付标准。开工前阅读本文件与[构建说明](docs/BUILD.md)。工作区有本地设计文档时，从 `docs/README.md` 找到任务相关章节，再用源码和运行结果核对现状。使用独立工作树时，先确认根目录有这份规范。Kettu 可以通过项目的工作树文件复制列表带入本地 `AGENTS.md`。

## 项目

- Shoal 是独立开发的轻量原生多 Agent 工作台，产品界面使用 Go 和 MyGo Native UI。React、TypeScript/JavaScript、HTML/CSS 和 WebView 不进入 Shoal 产品界面。外部 Agent 的运行时按各自需要使用。
- Shoal 不提供账号、Edge、中心化业务服务、内置 VPN、NAT 穿透或中继。由用户提供网络，Agent 提供商的认证由各提供商保留。

## 架构与安全

- `cmd/shoal` 是原生客户端，`cmd/shoald` 是独立 Engine，`cmd/shoalctl` 是管理工具。`internal/ui` 负责界面与交互，`internal/client` 和 `internal/protocol` 承载客户端访问与协议，`internal/engine` 管理业务状态。
- 本地和远程使用同一套应用接口，移动端只连接 Engine。Engine 是业务状态的权威来源，每台 Engine 独立拥有数据。UI 负责展示与交互，数据和异步事件须归属正确的主机和会话。跨主机不做 CRDT 或数据库复制。
- Headless Engine 的直接及传递依赖均须避开 MyGo、图形库和移动 SDK。Client Core 不依赖 UI。移动端不打包 Engine、PTY 后端或 Agent CLI。平台差异集中在窄接口与 build tags 文件。
- 网络访问须显式启用，执行应用层认证和服务端身份验证。保持 TLS 校验、Agent 审批和沙箱边界。提交、日志和 URL 均须排除密钥、令牌及其他敏感数据。
- 当前开发阶段按现行 Engine、RPC 和数据契约演进，不为历史开发版增加兼容分支、别名和降级逻辑。生产版本的兼容策略另行制定。不可逆的数据迁移由维护者决定。

## 工程规则

- 按功能组织代码，先找现有调用链和复用点，从标准库、MyGo 现有组件和成熟的窄用途库中选择。只在真实差异边界引入接口。避免无需求的微服务、插件平台、泛化框架、复杂依赖注入和多层转发。
- 对没有真实用户需要的功能说不。开关、回退分支、后台监视器几分钟就能加上，多出的状态却是代码腐化的头号来源：不加不必要的后台开销和新的系统权限，合理的默认值够用时不加设置项。从真实用户需求出发，不从只有开发者自己觉得聪明的点子出发。
- 按 `go.mod` 使用锁定版本。使用 MyGo 或 Agent API 前查对应版本的源码和示例。框架缺陷先做最小复现，优先修上游。引入依赖前核对来源、维护状态和许可证。
  - MyGo `mobile.Sheet` 按最大 detent 排版，较低档位通过平移露出顶部。底部固定确认按钮的抽屉使用单档高度，或按可见高度布局并在初始档位验证按钮能点击。
  - MyGo 的 `PreviewCardBase` 会把触发节点的子树也视为悬停区域。同一行里需要互斥的预览卡应分别绑定到并列的目标节点，避免整行与子图标同时触发。
  - `myui.Watch` 在挂载时会立即执行一次回调且首次 `prev` 为类型零值（如 `bool` 为 `false`）；仅监听挂载后跃迁的 `Watch` 须跳过首次回调，避免与 `ctx.After(0, ...)` 等初始加载叠加触发重复请求和意外的 `busy`/禁用窗口。同理，`myui.List.AtEnd()` 在首次布局前返回零值 `false`，监听其显隐「回到底部」胶囊时须跳过首次 `!atEnd`，且在 `Justify(s.Center)` 弹性行内的条件胶囊不可带 `s.Exit`（退场节点脱离流但仍在原位绘制，会与立即重新居中的兄弟胶囊重叠）。
  - 分屏内的会话操作用本窗格的 `conversationPanelTarget()`。共享检查器的 `currentPanelTarget()` 跟随焦点，用它驱动窗格内的 `DynamicOn` 会在切焦时卸载弹窗和在途请求状态。
  - `myui.Show` 的 body 是构建回调而非绑定：其中直接读信号（如 `currentPanelTarget()`、`activeSess.Get()`）会被 `Tester.Untracked()` 报为未追踪读取。需要随变化重建的读取放进 predicate 或 `Dynamic`，body 里取同一结果用 `myui.Untrack(...)`（如 `activePanelScopePeek` 的写法）。
  - MyGo 弹性行溢出时带 `Grow` 的子元素先让出宽度（缩到自身最小），其余子元素随后才收缩；要让行尾标签先于 `Grow(1)` 的标题让位，标题在有标签时改 `NoShrink` + `MaxWidth` 上限，标签放进 `Grow(1)`、`MinWidth(0)` 的容器。
  - `Element.Disabled(true)` 作用在持有焦点的元素上时，MyGo 把焦点移到空处（没有 `Selectable` 作用域时），容器上的 `OnKey` 随即收不到按键；自身激活后会被禁用的控件（如到末尾的「下一个」）在禁用前把焦点交给持有按键的容器。
  - MyGo 的 `pointerDown` 只把 `PointerPress` 投给命中链上最内层可点击/可聚焦/输入节点（不冒泡到祖先 `OnPointer`），且非聚焦 `OnClick`（如 Markdown 链接）会沿祖先链寻找可聚焦节点。需跟随子树内任意点击切换激活态的容器（如分屏窗格卡片）应结合 `TabStop(false).FocusRing(false)` 与跳过首帧的 `myui.Watch(card.FocusWithin, ...)`，激活时不抢占子树内键盘焦点（避免破坏文本选区与按钮交互），不希望触发激活的控件（如未聚焦窗格的关闭按钮）加 `KeepFocus()`。
  - MyGo markdown 没有图片点击钩子（`Options` 只有 `LoadImage`/`SetImage`）：可点击的回复图片用 `Options.Block` 认领「仅含图片的段落」自行渲染，其余段落交回视图；被认领的段落不再经过视图的图片缓存，要自备按目标去重的缓存；加载前的 alt 占位与图片同为 `RoleImage` + alt 标签且不响应点击，测试要等图片像素而不是只按角色查找。
  - 元素的 `Children(func(){...})` 回调是一次性的 build 体，其中的 `Signal.Get()` 不被跟踪（`go tool mygo vet` 报 reads a signal in a view's body），嵌在 `myui.Dynamic` 里也一样；跟随变化的读取放进自己的 `myui.Dynamic` / `Show` / `For`，一次性快照用 `Peek`。`myui.Dynamic`/`DynamicOn` 重建时会先构建新子树再释放旧子树，旧子树的 `OnCleanup` 若清理共享状态（如 `fs.preview` 或定时高亮）须按对象身份或代次（`viewGen`）守卫，避免把刚挂载的新实例清掉。
  - 用 `Context.ShapeText` 反推 Markdown 选区矩形时，不可仅按正文字号排版再乘以 `elRect.H / lay.Height` 横向缩放：Linux 无 CJK 字体时的 Pango 缺字 hexbox、粗体字重或折行都会让字宽增长比例偏离行高比例；应按 `markdown.DefaultTheme(myui.Untrack(ctx.Theme))` 合并主题配置，匹配正文、标题（H1–H6）、代码块或脚注的实际块样式直接排版。
  - MyGo 终端视图自绘单元格，`Tester.Texts()`/`HasText` 看不到终端内容，断言用 `Terminal.Text()`；终端对象在挂载后才就绪（如远程 `terminal.open` 返回后）须 `gen.Update` 让 `DynamicOn` 重新挂上 `terminal.View`，否则视图不出现。
  - MyGo `editor.Buffer.MarkSaved` 仅更新已保存快照而不递增 `Version` 或触发 `notifyEdits`，依赖 `State.Version()` + `Buffer.Modified()` 的未保存状态绑定须同步读取并在 `MarkSaved` 后递增独立信号（如 `saveGen`）；跨 `workspacePanel` 重建复用的 `editor.State` 须在挂载时重绑 `OnInput`/`ContextMenu`，避免持有旧的已卸载面板实例。
  - MyGo 的 `Element.Size()` 在首帧 present 后才回写信号，用 `MinHeight(size.Height)` 在 `ScrollView` 内模拟垂直居中会导致首帧贴顶、次帧跳到中央；`ScrollView` 原生支持 `s.Justify(s.Center)`（首帧即居中且内容溢出时从顶部开始可滚动），需要居中且可滚动时直接把 `Justify(Center)` 写在 `ScrollView` 上。
  - MyGo `RichText` 内嵌水平 `Row`（`s.Align(s.Center)`）时，`baselineOf` 默认取首个非定位子节点的基线；图标在文字前会退化为图标底边，使芯片内文字高出同行正文 1–2 DIP，须在文字子节点（或包裹文字的内层 `Row`）上显式加 `s.AlignSelf(s.Baseline)` 让容器基线锚定到真实文字。
  - MyGo 终端插件的 libghostty-vt 在 iOS/Android 没有构建（v1.0.0-beta.13/14，上游 PR egoist/mygo#3286 跟进）：`mygo build -platform android/ios` 会按 Go 依赖图检查 `mygo-plugin.json`，只要移动端导入 `github.com/egoist/mygo/plugins/terminal` 就在构建期失败；在上游补齐移动端构建前，须用 `//go:build !ios && !android` 隔离 `plugins/terminal` 导入，移动端保持无插件 stub，且用 `GOOS=android GOARCH=arm64 CGO_ENABLED=1 go list -deps ./cmd/shoal` 确认不含该插件。
  - macOS 上 MyGo 默认系统字体（`.SFNS-Regular`）的中文回退会落到视觉偏重的 UI 标签变体 `.PingFangUITextSC-Regular`，长段中文正文易显发粗；对话正文在 `runtime.GOOS == "darwin"` 下通过 `system-ui, PingFang SC` 指定级联，可保持英文为 SF Regular 同时让中文使用常规字重 `PingFangSC-Regular`，与 Semibold 标题和加粗清晰分层。
  - `rpcclient` 的通知 channel（`Events`、`TerminalEvents`）由 `readLoop` 阻塞投递，EngineClient 每条连接都要常驻消费循环；漏消费会让 channel 填满、`readLoop` 停住，会话事件跟着停滞。Engine 在 `Start` 后即开读 PTY，`terminal.output` 可能先于 `terminal.open` 响应到达，客户端要为在途 open 缓存通知再按 id 认领，并在 `readLoop` 收到 `terminal.open` 响应帧时同步排空已入队通知并完成注册后再读后续帧（`OpenTerminalWithHook`），避免前后通知与注册控制消息乱序。
- 遵循惯用 Go 的命名、错误处理和并发方式。注释用来说明原因及调用方依赖。修改范围围绕任务，修复指向根因，检查失败时保留真实错误和验证结果。
  - Engine 的 `DeleteSession` 会以 `ErrSessionBusy` 拒绝树内任何仍有活动回合或子代理任务的会话树；回退须在取消前用 `StopHistoryTasks` 关闭派发并丢弃全部未投递结果，否则旧任务结束会唤醒父会话。父会话 `CancelTurn` 只停当前回合启动的子代理，前几回合留下的后台子代理要按 `ListSideChats` 列出的树逐个取消。UI 的停止流程先清空队列并等在途发送落地，再取消并按 busy 重试删除；侧聊不在目录列表里，盘点删除树要用 `ListSideChats` 递归查询。
  - 审批适配器按本次请求声明的可选范围生成并保存审批选项，展示与响应共用这份选项。校验通过后再从待处理表移除请求，避免非法范围消耗合法重试机会。
  - 协议版本之外的 Engine 能力在 `HelloResult.Features` 里声明（如 `session.delete_worktree`）。旧 Engine 会忽略请求里它不认识的可选字段并照常回答成功，所以带可选项的请求发送前先查主机 `Features`，并核对结果里确实带有该项的回报；客户端缺对应接口时返回错误，不要静默退回普通调用。
  - 停止会话树前先等在途发送落地、再清空并暂存队列：发送回调只从当前队列移除已送达的队首，先清空会让失败恢复时把已送达的那条也放回；该发送刚开启的回合要无条件取消（列表里的运行状态可能还没到），归档的空闲分支同样要先过这道等待。
  - 确认框承诺保留的工作树（包括子代理自建的）要随删除显式发送 `keep`：根在项目根、只有子代理有工作树时路径留空表示整棵树保留；按设置的普通删除会把这些工作树清掉。Engine 对带处置的删除先按规范化路径核对目标属于该树，并在存储事务里核对工作树快照，不匹配时什么都不删并回 `session.changed` / `worktree.not_in_tree`，UI 提示重新确认；Engine 已确认删除但没回报所选工作树时，客户端照常同步删除并单独报告工作树结果未知；带处置的删除统一以会话记录的真实路径为目标（客户端传来的符号链接别名先解析到该路径，标记写在真实工作树而不是链接上）；回报 kept 之前必须已写入保留标记；托管归属、`.git` 查看、Git 读取、标记写入任一步无法确认（只有 `os.ErrNotExist` 才算「不是工作树」，权限等探测错误一律算「未能确定」）时，在删除会话之前明确失败。依赖 POSIX 权限语义的测试要用运行时探测（`chmod` 后实际读/进/写一次），在 Windows 或 root 下只跳过该场景，跨平台的保留与清理覆盖单独保留。删除确认之后的 `stopping` 标记要持续到删除成功或失败（含 busy 重试期间），否则删除在途时仍能发出新消息。
  - 状态机的进行中标记（如 `connecting`）若仅靠 `defer` 在解锁和 `emit` 事件之后清理，响应状态变更立即重试的调用方会命中旧标记被吞掉；应在提交成功/失败状态的同一把锁内（解锁与派发事件前）清理该标记，并为每次尝试递增代次（`gen++`），确保延迟 `defer` 不会误清后续尝试的状态。同理，UI 面板的只读状态刷新（如 Git `loadStatus`、文件 `checkTabsDisk`）不可与写操作互斥锁（`busy`）共用同一信号，应拆分为独立状态并在写/重载路径通过代次（如 `refreshing` 代次或标签 `saveSeq`/`loadSeq` 快照）守卫在途刷新，避免迟到的旧响应禁用错误恢复按钮或覆盖刚检测到的保存冲突与新版本哈希。
  - `os/exec` 为 `cmd.Stderr`（`io.Writer`）启动独立拷贝协程且仅由 `cmd.Wait` 同步完成；子进程 stdout EOF 后读取 stderr 诊断尾部前须带超时等待 `ManagedProcess.Done()`（如 `StderrTail.Drain`），避免与 stderr 拷贝竞态丢掉崩溃详情。
  - Windows 上用 `exec.Command("cmd", "/C", script)` 传任意命令串会被 Go 的 `syscall.EscapeArg` 将内层 `"` 改写为 `\"`，而 `cmd.exe` 把 `\` 当字面字符导致带引号路径全部失效；执行平台 Shell 命令串统一走 `platform.ShellCommand`（Windows 通过 `SysProcAttr.CmdLine` 传 `cmd.exe /S /C "<script>"`）。
  - Engine `CreateSession` 启动会话级后台异步流程（如 worktree setup）时，须先广播 `EventSessionSummary` 再启动 goroutine，避免其他已连客户端因尚未登记该会话而丢弃抢先到达的状态事件；调用方客户端在 `rememberCreatedSession` 落缓存时亦须对未 `loaded` 的已有条目合并更新的 `WorktreeSetup` revision，防止较晚返回的 RPC 响应回退已收到的广播状态。
  - Engine 在回合终态（`EventTurnCompleted`/`EventTurnFailed`/`failTurn`）触发派生异步主机广播（如 `updateProviderAuthAsync`/`clearProviderExpiredAuthAsync`）须放在 `finishTurn`/`finishTurnByID` 提交并发布终态之后，避免异步广播抢先于 `FinishTurnTx` 到达而让监听方查快照漏掉终态条目或立即 `StartTurn` 命中旧 `ActiveTurnID`。
  - 审批和问答共享 `awaiting_user`，子代理进出等待态时须同步父会话的任务记录，客户端清空待处理队列后按 `ActiveTurnID` 区分运行与空闲。整回合过期与重启恢复共用事务内的清理逻辑，须在提交前处理两类请求，且仅在两者均已清空时恢复运行。
  - Engine 的存储事务提交（`Store.mu` 内分配单调 `seq`）与 `Engine.publish` 不在同一临界区：同一会话存在并发写路径（如 `consumeProviderEvents` 与 `shoal_plan_update` 等会话工具或并发 RPC）时，较高 `seq` 可能先于较低 `seq` 进入 `sub.live`；`Subscribe` 转发时若只按 `ev.Seq <= lastSent` 去重会永久丢弃后到的较低 `seq` 事件，须在检测到 `ev.Seq > lastSent+1` 时从 `ListEventsAfter` 回补已提交区间后再投递当前事件。
  - go-pty 托管终端的读协程须在 `Start` 前启动并持续到流结束：macOS 上会话首进程退出会卡在 exiting 直到 master 被读取，否则 `Wait` 永不返回。结束终端要向 shell 进程组发 `SIGHUP`（`platform.Hangup`）并继续读排空，超时强杀时亦须对进程组发 `SIGKILL`（`platform.KillGroup`），避免忽略 `SIGHUP` 的子进程继续持有 slave fd；另外 `creack/pty` 打开 master 时调用 `Fd()` 会把 `*os.File` 切回阻塞模式，Linux 上 `Close` 无法打断阻塞的 `Read`/`Write`，须用 `platform.PollableDup` 复制为非阻塞 `*os.File` 交回 Go netpoller 管理。go-pty 的 `Command(name, args...)` 把 `name` 作 argv[0]、`args` 作 argv[1:]：登录 shell 用 `-l` 请求（argv[0] 前缀 `-` 设不了），不要把程序名再当参数传（zsh 报 `bad option`，pwsh 当脚本运行）；ConPTY 的 `Close` 不幂等（每次都调 `ClosePseudoConsole`），Engine 侧要用 `sync.Once` 包一层。
  - macOS PTY 默认带 `IMAXBEL`：一行输入长过 tty 输入缓冲（约 1 KiB）且队列里没有完整行时，多余输入被丢弃并回响铃，写入端永不阻塞。终端输入背压类测试要先等 shell 真正忙起来再灌短完整行（如 `x\n`），不能靠一条超长行或无换行的块产生背压；就绪标记用拆开写的命令（`sh -c 'printf "AR%s\n" MED; sleep 30'`）并对累计输出做包含匹配，命令回显才不会命中，ConPTY 分帧也能匹配。跨平台终端测试中，Windows ConPTY + PowerShell（PSReadLine）须用 `\r`（而非 `\n`）提交命令且 `t.TempDir()` 返回 8.3 短路径（比对前做 `filepath.EvalSymlinks`），Linux `dash` 的 `$ ` 提示符可能紧贴命令输出，断言标记行需带前导换行或拆写标记并剥离 ANSI 转义序列；以 `t.TempDir()` 作为工作目录的终端测试须在后续 `t.Cleanup` 中关闭终端并等待 `<-term.Done()`（或让 shell 退出），否则 Windows 上仍在运行的 shell 占用目录句柄会导致 `TempDir` 清理失败。
  - 打开中的新建会话草稿以 `activeHost` 为归属，离开时的 `retainHomeDraft` 据此保留；任何绕过 `beginDraft`/`mountSession` 切换主机的回退路径（如 `selectFallbackHostAfterRemoval`）必须先清掉旧主机的编辑器内容与 `historyDraft` 再改 `activeHost`，否则旧内容会被记到下一主机名下。草稿在用户已切走后变成会话的每条发送路径（原地 `replaceDraftWithSnapshot` 之外的异步建会话、`sendAtLocation`）都要走 `retireSentDraft`，否则已发送文字会经保留项或后退重现。

### 复用外部项目代码

- 复用前核对源仓库、版本和许可证，确认拟复用的文件允许在 Shoal 中使用和分发。功能已有维护良好的依赖时，优先使用锁定版本的依赖。需要移植源码时，仅取完成任务所需的部分，保留原版权和许可证声明，并在代码旁记录源项目链接及版本或提交。许可不明确或兼容性待确认时，先交由维护者判断。

### 性能

- UI 回调及渲染路径保持简短。磁盘、网络、子进程及重计算放到后台，用 MyGo 的 `Context.Post` 将需要显示的状态发回 UI。
- Agent 输出增量呈现。会话列表、对话与 diff 的长列表优先使用 MyGo 虚拟化和稳定行标识。组件只订阅实际使用的状态，局部更新只刷新受影响的区域。
- 高频动画优先使用 MyGo 的位移、缩放和透明度，逐帧重排留给展开、折叠等尺寸确实变化的交互。以跟上设备刷新率为目标，遵循系统的「减少动态效果」设置。
- 首屏只做可交互所需的初始化。终端、复杂 diff 渲染及其他非首屏资源按需初始化。
- 性能优化须用同一环境和可复现样本测量改动前后。按问题记录启动至可交互时间、滚动帧间隔或输出更新延迟，在 PR 写明场景、指标和结果。长对话优先复用现有千条消息 mock。

### 界面

- 全部 Shoal 界面统一采用 **Shoal Linear × macOS 原生质感** 作为视觉基准（基于 shadcn/ui Rhea Neutral 调校）：遵循克制的中性表面层级（Shell → Subtle Canvas → Main Canvas → Elevated Surface）、同心圆角阶梯（`6 / 8 / 10 / 12 / 14 / 16 DIP`）、极细边环与轻量微投影；常规正文与标签优先 Regular 字重，仅主标题、当前分支、关键数字与主按钮使用 Medium/Semibold。组件使用 Go 和 MyGo Native UI 实现，通过共享主题与控件统一桌面、平板和手机端的视觉表现，移动端保持 `44–48 DIP` 最小触控目标与平台惯例。
- 全站按钮严格收口为 `internal/ui/controls.go` 的四档共享原语（**Ghost / Elevated Secondary / Primary / Destructive**）：工具栏与轻量行内动作走 Ghost，常规操作统一走白底微投影 Elevated Secondary，危险动作走克制的柔和 Destructive，**同一视口最多出现 1 个实心 Primary 按钮**（仅用于当前唯一可执行的核心确认动作，禁用时切换至独立的 `colPrimaryDisabledBg`/`colPrimaryDisabledInk` 而非整块半透明）。
- 修改前先找同类界面。颜色、排版、尺寸、间距、圆角、图标和动效优先复用现有规范。[theme.go](internal/ui/theme.go) 定义主题与语义配色，[controls.go](internal/ui/controls.go) 提供共享控件，[icons.go](internal/ui/icons.go) 管理图标。新增跨页面规则时放进相应共享位置。
- 为实际可达的状态逐一设计和验证。加载时用与最终布局对应的骨架屏（Skeleton），短暂等待可复用 `loadingMessage`。空状态复用 `emptyMessage`，在有下一步时给出动作。错误状态交代发生了什么，能恢复时提供重试或恢复入口。
- 交互控件要区分悬停、键盘焦点、按下、选中和禁用。焦点可见，禁用时无法触发操作，触控入口在没有悬停时仍可用。键鼠交互遵循平台惯例。
- 瞬态错误与反馈统一走原生右下角 Toast（`ToastViewportBase` / `AddToast`）。界面不使用顶部全宽彩色警告横幅。多主机侧边栏和移动端首页展示全部会话，主机切换放在设置页。窄窗下长文案 Toast 可能遮住弹窗底部的确认按钮，表单已显示新状态时省去重复成功提示，测试用实际点击验证下一步可达。
- 提示与占位文案只保留完成当前操作所需的信息。维持现有产品术语，例如用户界面统一使用 `Token`。
- 改动发送、补全或快捷键时，验证真实中文输入法。选词时的 Enter 只确认候选词，完成组字后才按发送设置处理。

## 命令

| 命令 | 用途 |
| --- | --- |
| `make help` | 查看当前构建入口 |
| `go test ./internal/ui` | 跑原生 UI 的行为测试 |
| `go tool mygo vet ./internal/ui` | 检查 MyGo UI 的用法 |
| `go test ./...` | 验证跨包或共享契约变更 |
| `bash scripts/ci/check-deps.sh` | 检查 Engine、Client 与 UI 的依赖边界 |
| `make engine` | 构建本机 `shoald` 和 `shoalctl` |
| `make mobile-check` | 核对 iOS SDK、MyGo 补丁和键盘回归 |

- iOS 默认用 `make ipa`（iOS 17+）。明确要求 iOS 16 时用 `make ipa-ios16`。模拟器对应 `make ios-simulator` 与 `make ios16-simulator`。
- iOS 交付采用上述入口生成的安装包和同目录构建记录。排查构建环境、修改补丁或升级 MyGo，先跑 `make mobile-check`，再按[构建说明](docs/BUILD.md)验证受影响的目标。

## 开发与验收

1. 读相关规范、源码和测试，确认问题及改动边界。按当前阶段列短计划，优先打通可运行的纵向切片。Phase 0 前只搭建当前切片需要的目录和功能。范围内的实现细节由执行者决定。
2. 格式化改动的 Go 文件，运行相关测试、构建与必要的设备验证。核心状态机、协议、数据恢复和安全行为优先用测试固定预期，重要交互保留有价值的回归用例。测试聚焦行为，避免固定实现细节或像素。记录未覆盖的平台和明确的验证结果。
   - 跨重启释放并重绑同一端口的测试避免使用 `:0` 分配系统临时端口（Linux 默认 `32768–60999`，重绑窗口内可能被 `:0` 监听、后台重连拨号/TCP self-connect 或其他进程抢占），应从非临时端口区间（如 `20000–32000`）挑选空闲 loopback 端口，并在守护进程启动时先绑显式/持久化端口再绑 `:0` 监听。
   - 涉及 `runAsync` 或其他后台 goroutine 的 UI 测试不要只用 `settleFrames`（仅推进 UI 帧，不等待异步调用落地，在慢速 CI 或 `-cpu=1` 下易读到旧值）；断言前应等待真实的完成信号（如测试 stub 的回调 channel）或带墙钟超时的条件轮询（如 `waitForUI`），再用 `settleFrames` 排空已投递的 UI 事件。`myui.Tester` 下 `postUI` 投递的回调只在 `tt.Frame()` 推进时执行：后台结果经 `postUI` 落到 UI 状态后才有副作用的（如托管终端打开后才转发输入），先用 `waitForUI` 等到 UI 侧可见结果再读副作用，`-cpu=1` 下尤其如此；多段串联的 `runAsync`（如 `forkSession` 完成后再触发 `openAndRevealSession` → `selectSession` 异步加载并挂载）须等最终 UI 状态（如 `activeKey == created.Key()`）落地，不可只等中间阶段的 RPC 计数或进行中标记清除，否则后段回调会在后续步骤意外改写状态。
   - MyGo 的 `s.Enter(s.Collapse(true))`（如 `dockRevealMotion`、`collapseRevealMotion`）在父容器已挂载的后续帧进场时，会通过 `visiblePart` 按折叠高度同时裁剪绘制与命中测试，且其 `s.Opacity(0)` 在进场结束前会让浮层呈半透明、透出底层对话文本（在 Windows DirectWrite ClearType 下引入彩边污染像素断言）；异步测试在 `waitForUI` 返回后立即 `Click` 其内部按钮（快机可能因父子同帧首挂跳过进场而侥幸通过，慢速 CI 会在进场首帧因高度裁剪报错）或触发进场后调用 `tt.Image()` 前，须先用 `tt.Advance(...)` 越过进场时长再 `settleFrames`。同理，带 `s.Exit` 退场动画的弹层（如 `dialogMotion()`）在关闭后其无障碍文本会立即消失，但退场帧仍会覆盖底层画面直至动画结束，`-race` 下软件光栅化较慢时 `waitForUI` 内的 `tt.Image()` 像素轮询容易超时，关闭后在采样底层像素（如 `sampleImageCenter`）前须检查 `tt.Animating()` 并 `tt.Advance(...)` 越过退场时长再 `settleFrames`。
   - 审批卡的选择与展开状态须跟随审批记录保存，避免外层 `Dynamic` 在请求失败或队列刷新时重建并恢复默认授权。禁用态与队列计数用局部绑定，计数同时订阅行集合与各行决策。
   - 单选项与提交按钮若显示相同文案，MyGo Tester 按标签点击或采样可能命中单选项。给提交按钮独立的操作标签（如「确认允许一次」），测试分别验证选中和提交。
   - 手机布局下 `selectSession(key, false)` 只更新会话数据，路由仍可能停在首页。测会话内控件时用 `selectSessionAndWait(t, tt, app, key, true)` 等待进入会话页。
   - 窄屏/移动端可滚动弹窗（`ScrollView`）中的中文表单在 Linux 无 CJK 字体下会因 Pango 缺字 hexbox 折行与行高差异而被推至可视底边以下（macOS 下可能侥幸露出）；点击其中靠下按钮前须先瞄准滚动区留白（避开内层 `TextArea`）滚动将其带入视口再点击。
   - `myui.Tester.Touch` 只把手指投递给 `OnTouch` 的元素，不合成指针事件；靠 `OnPointer` 跟随手指的拖动（Draggable 的方式，如图片查看器平移）在 Tester 里用 `Drag`/`PressButton` 验证，真机单指拖动另行验证；捏合用 `Tester.Pinch`。
   - 构造跨平台 `file://` URI 时不可直接拼接 `"file://" + filepath.ToSlash(abs)` 或把无前导 `/` 的路径传给 `url.URL.Path`（Windows 盘符 `C:/...` 会落入 authority `u.Host` 并在 `url.Parse` 后被拒绝），应先确保 `filepath.ToSlash` 路径以 `/` 开头再用 `(&url.URL{Scheme: "file", Path: p}).String()` 生成标准 `file:///...` URI。
   - Windows 上 `git worktree list` 等命令输出 `/` 分隔的展开路径，而原生路径与 `t.TempDir()` 使用 `\` 且可能含 8.3 短路径或大小写差异，不可直接拿原生路径对 Git 输出做 `strings.Contains`；核对 worktree 注册状态应通过 `worktrees`（`--porcelain -z` + `filepath.FromSlash`）并按 `canonicalPathKey`（`filepath.EvalSymlinks` + 大小写无关）比对。
   - SQLite 的 `EXPLAIN QUERY PLAN` 在无 `ANALYZE` 统计且查询只命中索引前缀列（如仅 `session_id`）时，可在同前缀索引间任意择一；测试若只关心走索引避免全表扫描，应断言使用前缀索引且不含 `SCAN <table>`，只在查询依赖特定排序或多列前缀时才绑定单个索引名。
   - Windows DirectWrite ClearType 3x1 RGB 次像素抗锯齿会在浅色背景文字笔画边缘产生暖色/冷色彩边，`myui.Tester` 像素颜色断言须与未高亮基准帧做差分，不可直接对原始 RGB 阈值计数；纯图标像素采样区须严格限定在图标自身宽度内（留出与相邻文本的间距），跨平台文本区域像素断言须避开悬浮层（如右上角查找栏文本更新会在重叠区引入新的 ClearType 彩边差分）且勿依赖字体度量与隐式 CJK 自动折行点，应通过前置占位、显式换行（`\n`）或明确前缀区域隔离未命中区。
   - `myui.Tester` 里触发全选/复制/粘贴/撤销等平台快捷键须用 `myui.Cmd`（macOS/iOS 为 `Super`、其余平台为 `Ctrl`），不可硬编码 `myui.Ctrl`（macOS 上 `Ctrl+A` 会走 Emacs 行首移动导致文本替换与清空测试失败）。
   - 读取 Engine `terminal.output` 的原始 WebSocket 测试客户端须显式调用 `SetReadLimit(rpcclient.MaxFrameBytes)`，因单块 32 KiB PTY 输出经 base64 封装后会超过 `coder/websocket` 默认 32 KiB 上限；此外 `rpcclient.Dial` 在 HTTP 101 写出后即返回，早于服务端 `handleRPC` 将连接登记进 `s.conns`，多连接测试中等待广播的连接在另一连接触发事件前须先完成一次同步 RPC（如 `Hello`），避免错过首批广播；原始 WebSocket 连接验证服务端主动断开时须循环 `Read` 排空此前在途的响应或分帧通知直至返回错误，不可用单次 `Read` 判定连接是否已关闭。
   - Windows Git 检出默认将文本文件换行转为 `\r\n`，导致 `//go:embed` 嵌入的文本（如 `schema.sql`）含 CRLF；测试对嵌入文本做含 `\n` 的子串匹配或替换前，须先 `strings.ReplaceAll(s, "\r\n", "\n")` 归一化换行。
   - 多 `EngineClient` 连接共享同一会话的测试中，各客户端通过独立订阅异步接收 `EventTurnFinished`，而 `SendMessage` 会按发送端本地缓存状态拒绝 `SessionRunning`；再次发送前须同时等发送端自身快照进入 `SessionIdle` 且 `ActiveTurnID == ""`（连同预期条目数/状态），不可只等待另一客户端观测到回合结束。
   - Windows 的 `time.Now().UnixNano()` 时钟分辨率较粗，快速循环里拿它拼接 `RequestID`、`Item.ID` 等唯一键会在同一 tick 撞车（触发幂等冲突或静默覆盖）；测试内生成唯一标识改用单调递增计数器（如 `atomic.Uint64`）或循环索引。
   - `Engine.Close` 会先关闭 provider session 再等待回合协程退出，测试用假 `harness.Session` 在后台 `Prompt` 协程中发送事件时，不可先解锁再写 `events` channel（会与 `Close` 里的 `close(events)` 竞态并触发 send on closed channel）；应通过持有同一互斥锁的 `emit` 辅助方法在锁内完成 `!closed` 检查与缓冲发送。
3. UI 改动运行真实应用，检查受影响场景的亮暗主题。布局变更补窄窗，移动端专属变更在对应模拟器或设备验证。用同尺寸、同测试数据制作变更前后的截图。桌面自动截图复用 `e2e` 构建的 MyGo Automation 和 `-mock`，对外截图只使用可公开的测试数据。
4. PR 按[仓库模板](.github/pull_request_template.md)记录关联 Issue、改动范围、实际命令、结果和测试覆盖。
5. 工作区已有 `docs/STATUS.md` 时，更新完成项、验证结果、风险与下一步。改变已批准的架构时记录 ADR。
6. 遇到 CI 失败、测试失败或需排查根因的 Bug 时，修复后判断是否属于下次易重犯的可复用根因（如跨平台差异、MyGo 用法、并发竞态、依赖边界、deadcode 或构建陷阱）。属于可复用根因的，用 1–2 句把「根因 + 避免方式」简短补回本文件对应章节（同类条目直接合并，避免堆砌）；偶发或一次性故障只记在 PR 或状态文档，不写入本文件。能用测试、lint 或脚本固化的约束优先进检查机制。

## 协作约定

- Jujutsu 工作区用 `jj`，普通 Git 工作区用 Git。按职责拆分提交，提交及推送遵循用户的明确授权。提交内容排除密钥、用户会话、私有日志、个人路径和生成的签名文件。
- 已确定的产品边界、权限边界、不可逆迁移和显著增加架构复杂度的变更由维护者决定。关键技术验证受阻时，给出证据、影响和可行方案，再由维护者选择。
