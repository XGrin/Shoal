package ui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
)

// Lang identifies the active display language.
type Lang int

const (
	LangZH Lang = iota
	LangEN
)

type copySet struct {
	AllHosts                      string
	NoProject                     string
	ProjectDirectory              string
	NewWorktree                   string
	DelegatedAgents               string
	PlanTasks                     string
	PlanDone                      string
	PlanStopped                   string
	PlanFailed                    string
	PlanAllDone                   string
	PlanShowAll                   string
	PlanShowFewer                 string
	ParentConversation            string
	SubagentAllowOnce             string
	SubagentDeny                  string
	SubagentFinished              string
	NewSession                    string
	Sessions                      string
	Settings                      string
	SidebarToggle                 string
	InspectorToggle               string
	Connected                     string
	Connecting                    string
	Reconnecting                  string
	Offline                       string
	AuthFailed                    string
	TLSFailed                     string
	VersionMismatch               string
	Reconnect                     string
	CachedBanner                  string
	OfflineComposerTip            string
	ComposerHint                  string
	ComposerHintShort             string
	Send                          string
	Stop                          string
	InterruptedTitle              string
	InterruptedDetail             string
	ContinueTurn                  string
	Dismiss                       string
	ContinuePrompt                string
	ApproveEyebrow                string
	ApprovalRequired              string
	ApproveYes                    string
	ApproveNo                     string
	Approved                      string
	Denied                        string
	AwaitingDecision              string
	RiskDestructive               string
	RiskSafe                      string
	RiskHigh                      string
	RiskMedium                    string
	ToolRunning                   string
	ToolFailed                    string
	NoOutput                      string
	JumpToLatest                  string
	NewReply                      string
	ShowMoreLines                 string
	ShowFewerLines                string
	CopyOutput                    string
	RunInTerminal                 string
	RunInTerminalTip              string
	DiffTab                       string
	HostTab                       string
	DiffUnified                   string
	DiffSplit                     string
	NoDiffs                       string
	Appearance                    string
	ThemeSystem                   string
	ThemeLight                    string
	ThemeDark                     string
	SwitchToLightMode             string
	SwitchToDarkMode              string
	Language                      string
	LanguageSub                   string
	Devices                       string
	DevicesSub                    string
	Shortcuts                     string
	SimulateOffline               string
	SimulateReconnect             string
	SimulateAuthErr               string
	RestoreOnline                 string
	PrototypeNote                 string
	Back                          string
	InvalidWebLink                string
	StateIdle                     string
	StateRunning                  string
	StateApproval                 string
	StateWaitingSubagents         string
	StateError                    string
	PermAsk                       string
	PermAskDesc                   string
	PermWrite                     string
	PermWriteDesc                 string
	PermAuto                      string
	PermAutoDesc                  string
	PermReadOnly                  string
	PermReadOnlyDesc              string
	PermFullAccess                string
	PermFullAccessDesc            string
	HostFilterTitle               string
	ErrHostOffline                string
	ErrSessionBusy                string
	ErrNotFound                   string
	ErrProviderUnavailable        string
	ErrProviderAuth               string
	ErrEmptyConversation          string
	ErrTitleRegenerateFailed      string
	ErrTitleRegenerateUnsupported string
	ErrWorkspaceRequired          string
	ErrFileConflict               string
	ErrTimeout                    string
	ErrCanceled                   string
	ErrNetwork                    string
	ErrFileNotFound               string
	ErrPermission                 string
	ErrTerminalUnavailable        string
	ErrOpenDefaultApp             string
	ErrBranchTrackingConflict     string
	ErrBranchLocalChanges         string
	ErrBranchWorktreeInUse        string
	ErrBranchSwitchFailed         string
	ErrUnexpected                 string
	AddWorkspace                  string
	RemoveWorkspace               string
	Workspaces                    string
	NoWorkspacesTitle             string
	NoWorkspacesBody              string
	NoSessionsTitle               string
	NoSessionsBody                string
	Agents                        string
	Available                     string
	Unavailable                   string
	LoadEarlier                   string
	Expired                       string
	EngineRunningNote             string
	WorkspacePathHint             string
	RepairHost                    string
	AddRemoteHost                 string
	RemoveHost                    string
	HostNameHint                  string
	HostURLHint                   string
	HostTokenHint                 string
	HostFingerprintHint           string
	ConnectHost                   string
	VerifyNewCert                 string
	PinnedCertLabel               string
	ObservedCertLabel             string
	CertMismatchHint              string
	ConfirmCertPinHint            string
	ConfirmCertPin                string
	CertPinMismatchErr            string
	PairingFieldsRequired         string
	RemoteTrustNotice             string
	SessionOnlyTokenNote          string
	MobileNoHostsTitle            string
	MobileNoHostsBody             string
	MobileFilteredEmptyTitle      string
	MobileFilteredEmptyBody       string
	ResetFilters                  string
	Search                        string
	SearchPaletteHint             string
	AddProject                    string
	AddProjectTitle               string
	AddProjectBody                string

	StartChatWithoutProject string
	NoReadyAgent            string
	NoReadyAgentOnHostFmt   string

	SearchHostHint         string
	BrowseDirHint          string
	AddCurrentDir          string
	UseSystemPicker        string
	NoMatches              string
	ScopeAll               string
	ScopeCommands          string
	BackToChat             string
	SearchSettingsHint     string
	SettingsGroupPersonal  string
	SettingsGroupDevices   string
	ProvidersSectionSub    string
	ThemeModeTitle         string
	ThemeModeSub           string
	ReasoningEffort        string
	SessionProviderLocked  string
	NewSessionDefaultTitle string
	ToggleRemoteForm       string
	OpenDirHint            string
	CloseHint              string
	InstallGuide           string
	InstallCommand         string
	CopyCommand            string
	CopyMessage            string
	CopyTurnReply          string
	Copied                 string
	RecheckRuntime         string
	RuntimeEnvHint         string
	SupportedModels        string
	ProviderHostLabel      string
	ProviderInstalled      string
	ProviderNotInstalled   string

	DeleteSession         string
	SwitchHost            string
	NoSessionsYetHint     string
	RenameHost            string
	HostRenameHint        string
	Save                  string
	Cancel                string
	FieldName             string
	FieldAddress          string
	FieldToken            string
	FieldFingerprint      string
	PairingCodeTab        string
	ManualTab             string
	ShareHost             string
	RemoteAccess          string
	GeneratePairingCode   string
	PairedDevices         string
	Revoke                string
	Enable                string
	Disable               string
	LocalEngineSection    string
	LocalEngineAutoStart  string
	LocalEngineStopOnExit string
	RemoteHosts           string
	EngineRunning         string
	EngineStopped         string
	StartEngine           string
	StopEngine            string
	StartLocalEngine      string
	NoHostsConnected      string
	EngineStatus          string
	MoreAgents            string
	Install               string
	Installing            string
	AgentDisabled         string
	AgentReady            string
	Configure             string
	ExecutablePath        string
	ModelsSection         string
	AddModel              string
	AddModelHint          string
	RuntimeSection        string
	NoHostForAgent        string
	PathSaved             string
	OpenAgentSettings     string
	Copy                  string
	AuthorizedDevices     string
	ThisDevice            string
	DeviceCountFmt        string
	RevokeAccess          string
	RevokeOtherDevices    string
	CreatePairingCode     string
	DeviceName            string
	Done                  string
	LocalDeviceMeta       string
	InvalidAddress        string
	AddressRequired       string
	DeviceOnline          string
	DeviceOffline         string
	AllowTerminal         string
	EnterToSend           string
	NewLine               string
	Favorites             string
	SearchModelsFmt       string
	SearchFavModels       string
	NoFavoriteModels      string
	NoMatchingModels      string
}

var copyZH = copySet{
	NoProject:                     "无项目",
	ProjectDirectory:              "项目目录",
	NewWorktree:                   "新工作树",
	DelegatedAgents:               "子代理",
	PlanTasks:                     "任务",
	PlanDone:                      "已完成",
	PlanStopped:                   "已停止",
	PlanFailed:                    "已失败",
	PlanAllDone:                   "全部任务已完成",
	PlanShowAll:                   "显示全部 %d 项",
	PlanShowFewer:                 "收起部分任务",
	ParentConversation:            "返回主会话",
	SubagentAllowOnce:             "允许一次",
	SubagentDeny:                  "拒绝",
	SubagentFinished:              "已完成",
	AllHosts:                      "全部主机",
	NewSession:                    "新建会话",
	Sessions:                      "会话",
	Settings:                      "设置",
	SidebarToggle:                 "左侧边栏",
	InspectorToggle:               "右侧边栏",
	Connected:                     "已连接",
	Connecting:                    "连接中",
	Reconnecting:                  "重连中",
	Offline:                       "已断开",
	AuthFailed:                    "认证失效",
	TLSFailed:                     "TLS 校验失败",
	VersionMismatch:               "协议版本不兼容",
	Reconnect:                     "重新连接",
	CachedBanner:                  "显示缓存快照 · 写入与审批已暂停，草稿已保留",
	OfflineComposerTip:            "主机未连接，草稿已保存在本机。",
	ComposerHint:                  "随便问…",
	ComposerHintShort:             "发消息…",
	Send:                          "发送",
	Stop:                          "停止",
	InterruptedTitle:              "上一轮已中断",
	InterruptedDetail:             "引擎在运行期间重启，可继续恢复或忽略",
	ContinueTurn:                  "继续",
	Dismiss:                       "忽略",
	ContinuePrompt:                "请从上次中断的地方继续。",
	ApproveEyebrow:                "命令权限确认",
	ApprovalRequired:              "等待审批",
	ApproveYes:                    "允许一次",
	ApproveNo:                     "拒绝",
	Approved:                      "已允许",
	Denied:                        "已拒绝",
	AwaitingDecision:              "等待你的确认…",
	RiskSafe:                      "安全",
	RiskHigh:                      "高风险",
	RiskDestructive:               "破坏性 · 不可批量放行",
	RiskMedium:                    "需谨慎",
	ToolRunning:                   "运行中",
	ToolFailed:                    "失败",
	NoOutput:                      "没有输出",
	JumpToLatest:                  "回到底部",
	NewReply:                      "新回复",
	ShowMoreLines:                 "显示更多行",
	ShowFewerLines:                "显示更少行",
	CopyOutput:                    "复制输出",
	RunInTerminal:                 "运行",
	RunInTerminalTip:              "在该会话的终端里运行，不告诉 Agent",
	DiffTab:                       "变更",
	HostTab:                       "主机",
	DiffUnified:                   "单栏",
	DiffSplit:                     "双栏",
	NoDiffs:                       "当前会话暂无文件变更",
	Appearance:                    "外观",
	ThemeSystem:                   "跟随系统",
	ThemeLight:                    "浅色",
	ThemeDark:                     "深色",
	SwitchToLightMode:             "切换到浅色模式",
	SwitchToDarkMode:              "切换到深色模式",
	Language:                      "界面语言",
	LanguageSub:                   "立即切换所有界面文案。",
	Devices:                       "主机",
	DevicesSub:                    "管理本机与远程主机。",
	Shortcuts:                     "快捷键",
	SimulateOffline:               "模拟断网",
	SimulateReconnect:             "模拟重连",
	SimulateAuthErr:               "认证失效",
	RestoreOnline:                 "恢复连接",
	PrototypeNote:                 "Phase 1 原型：数据经由 client.Client 接口注入，不含真实进程执行。",
	Back:                          "返回",
	InvalidWebLink:                "无法打开此链接",
	StateIdle:                     "空闲",
	StateRunning:                  "运行中",
	StateApproval:                 "待审批",
	StateWaitingSubagents:         "等待子代理",
	StateError:                    "异常",
	PermAsk:                       "需审批",
	PermAskDesc:                   "执行命令和修改文件前询问。",
	PermWrite:                     "自动接受编辑",
	PermWriteDesc:                 "自动批准编辑，其他操作前询问。",
	PermAuto:                      "自动",
	PermAutoDesc:                  "沙箱内自动审核并批准常规操作。",
	PermReadOnly:                  "只读",
	PermReadOnlyDesc:              "仅读取与分析，禁止写入工作区。",
	PermFullAccess:                "完全访问",
	PermFullAccessDesc:            "允许执行命令和编辑，无需确认。",
	HostFilterTitle:               "筛选主机",
	ErrHostOffline:                "主机未连接，请先恢复连接后再操作。",
	ErrSessionBusy:                "当前会话正在运行或等待审批，请先完成或停止当前步骤。",
	ErrNotFound:                   "未找到对应的主机、会话或审批记录。",
	ErrProviderUnavailable:        "当前主机未安装所选 Agent 运行时，请切换可用模型或在设置中检查路径。",
	ErrProviderAuth:               "当前智能体未登录或登录已过期，请先完成登录后重试。",
	ErrEmptyConversation:          "该会话暂无对话内容，无法生成标题。",
	ErrTitleRegenerateFailed:      "未能生成有效标题，请稍后重试。",
	ErrTitleRegenerateUnsupported: "当前主机 Engine 版本不支持用 AI 重新生成标题。",
	ErrWorkspaceRequired:          "请先添加一个项目目录，再新建会话。",
	ErrFileConflict:               "文件已在磁盘上被更改。",
	ErrTimeout:                    "请求超时，请检查主机连接后重试。",
	ErrCanceled:                   "操作已取消。",
	ErrNetwork:                    "网络连接中断，请检查主机状态后重试。",
	ErrFileNotFound:               "未找到指定的文件或目录。",
	ErrPermission:                 "没有权限执行此操作，请检查访问权限。",
	ErrTerminalUnavailable:        "当前无法打开终端，终端可能正被占用或已达到数量上限。",
	ErrOpenDefaultApp:             "无法使用默认应用打开文件，请检查系统默认应用设置。",
	ErrBranchTrackingConflict:     "同名本地分支已存在且未跟踪所选远程分支，已保留现有分支和 upstream。",
	ErrBranchLocalChanges:         "本地未提交更改会被覆盖，无法切换分支。请先提交或暂存更改。",
	ErrBranchWorktreeInUse:        "该分支已被其他工作树占用，无法在项目目录检出。",
	ErrBranchSwitchFailed:         "无法切换分支，请检查本地未提交更改或其他工作树占用。",
	ErrUnexpected:                 "操作未能完成，请稍后重试。",
	AddWorkspace:                  "添加项目目录",
	RemoveWorkspace:               "移除",
	Workspaces:                    "项目",
	NoWorkspacesTitle:             "添加项目目录以开始",
	NoWorkspacesBody:              "本地 Engine 已就绪。选择一个本机代码目录，即可发起 Codex 或 Claude 会话。",
	NoSessionsTitle:               "还没有会话",
	NoSessionsBody:                "新建一个会话以开始协作。",
	Agents:                        "Agent",
	Available:                     "可用",
	Unavailable:                   "未安装",
	LoadEarlier:                   "加载更早消息",
	Expired:                       "已过期",
	EngineRunningNote:             "本地 Engine 独立运行：关闭窗口不会中断正在执行的 Agent 任务，重新打开将自动恢复。",
	WorkspacePathHint:             "输入本机目录路径，例如 /Users/you/project",
	RepairHost:                    "重新配对",
	AddRemoteHost:                 "添加远程主机",
	RemoveHost:                    "移除",
	HostNameHint:                  "",
	HostURLHint:                   "wss://...",
	HostTokenHint:                 "",
	HostFingerprintHint:           "sha256:...",
	ConnectHost:                   "连接",
	VerifyNewCert:                 "核对新证书",
	PinnedCertLabel:               "已固定指纹",
	ObservedCertLabel:             "对端呈现指纹",
	CertMismatchHint:              "证书已变化。请先在目标主机终端核对 shoald 输出的新指纹，再粘贴或输入确认替换。",
	ConfirmCertPinHint:            "输入主机终端核对后的 sha256:... 指纹",
	ConfirmCertPin:                "确认新指纹",
	CertPinMismatchErr:            "输入的指纹与对端当前证书不一致，已拒绝替换。",
	PairingFieldsRequired:         "请填写 WSS 地址与 Bearer Token。",
	RemoteTrustNotice:             "已配对的远程主机授予目标机器 OS 用户级 Agent 权限，仅连接你信任的主机。",
	SessionOnlyTokenNote:          "系统凭据库不可用，令牌仅保留在本次会话内存中。",
	MobileNoHostsTitle:            "连接远程 Engine",
	MobileNoHostsBody:             "在电脑或服务器运行 shoald -remote-listen 后，填入 WSS 地址、证书指纹与令牌即可接入。",
	MobileFilteredEmptyTitle:      "没有匹配的会话",
	MobileFilteredEmptyBody:       "当前筛选或归档设置隐藏了全部会话。",
	ResetFilters:                  "重置筛选",
	Search:                        "搜索",
	SearchPaletteHint:             "搜索会话、项目、命令与设置…",
	AddProject:                    "添加项目",
	AddProjectTitle:               "添加项目以开始使用",
	AddProjectBody:                "项目是你的一台设备上的文件夹。",

	StartChatWithoutProject: "无项目直接对话",
	NoReadyAgent:            "当前没有可用的编程 Agent",
	NoReadyAgentOnHostFmt:   "%s 上没有可用的编程 Agent",

	SearchHostHint:         "搜索设备…",
	BrowseDirHint:          "搜索文件夹…",
	AddCurrentDir:          "添加此文件夹",
	UseSystemPicker:        "系统选择器…",
	NoMatches:              "没有匹配的目录或项目",
	ScopeAll:               "全部",
	ScopeCommands:          "操作",
	BackToChat:             "返回对话",
	SearchSettingsHint:     "搜索设置",
	SettingsGroupPersonal:  "个人",
	SettingsGroupDevices:   "设备",
	ProvidersSectionSub:    "检测当前主机上已安装的 Agent 运行时与可用模型。",
	ThemeModeTitle:         "模式",
	ThemeModeSub:           "浅色、深色或跟随系统。",
	ReasoningEffort:        "推理强度",
	SessionProviderLocked:  "当前会话已锁定运行时，新建会话可切换",
	NewSessionDefaultTitle: "新会话",
	ToggleRemoteForm:       "配对远程主机",
	OpenDirHint:            "打开",
	CloseHint:              "关闭",
	InstallGuide:           "安装与运行环境",
	InstallCommand:         "安装命令",
	CopyCommand:            "复制命令",
	CopyMessage:            "复制消息",
	CopyTurnReply:          "复制本轮回复",
	Copied:                 "已复制",
	RecheckRuntime:         "重新检测",
	RuntimeEnvHint:         "自定义路径环境变量",
	SupportedModels:        "支持的模型",
	ProviderHostLabel:      "运行于主机",
	ProviderInstalled:      "已安装",
	ProviderNotInstalled:   "未安装",

	DeleteSession:         "删除会话",
	SwitchHost:            "切换主机",
	NoSessionsYetHint:     "暂无会话",
	RenameHost:            "重命名",
	HostRenameHint:        "输入主机名称",
	Save:                  "保存",
	Cancel:                "取消",
	FieldName:             "名称",
	FieldAddress:          "地址",
	FieldToken:            "Token",
	FieldFingerprint:      "证书指纹",
	PairingCodeTab:        "配对码",
	ManualTab:             "手动",
	ShareHost:             "共享",
	RemoteAccess:          "远程访问",
	GeneratePairingCode:   "生成配对码",
	PairedDevices:         "已配对设备",
	Revoke:                "撤销",
	Enable:                "开启",
	Disable:               "关闭",
	LocalEngineSection:    "本地 Engine",
	LocalEngineAutoStart:  "启动客户端时启动",
	LocalEngineStopOnExit: "关闭客户端时退出",
	RemoteHosts:           "远程主机",
	EngineRunning:         "运行中",
	EngineStopped:         "未启动",
	StartEngine:           "启动",
	StopEngine:            "停止",
	StartLocalEngine:      "启动本地 Engine",
	NoHostsConnected:      "未连接主机",
	EngineStatus:          "状态",
	MoreAgents:            "更多 Agent",
	Install:               "安装",
	Installing:            "安装中…",
	AgentDisabled:         "已停用",
	AgentReady:            "已就绪",
	Configure:             "配置",
	ExecutablePath:        "可执行文件路径",
	ModelsSection:         "模型",
	AddModel:              "添加",
	AddModelHint:          "模型 ID",
	RuntimeSection:        "运行环境",
	NoHostForAgent:        "请先连接主机",
	PathSaved:             "已保存",
	OpenAgentSettings:     "配置 Agent…",
	Copy:                  "复制",
	AuthorizedDevices:     "已授权设备",
	ThisDevice:            "此设备",
	DeviceCountFmt:        "%d 台设备",
	RevokeAccess:          "撤销授权",
	RevokeOtherDevices:    "撤销其他设备",
	CreatePairingCode:     "创建配对码",
	DeviceName:            "设备名称",
	Done:                  "完成",
	LocalDeviceMeta:       "本机",
	InvalidAddress:        "地址无效",
	AddressRequired:       "请填写地址",
	DeviceOnline:          "在线",
	DeviceOffline:         "离线",
	AllowTerminal:         "允许开终端",
	EnterToSend:           "回车发送",
	NewLine:               "换行",
	Favorites:             "收藏",
	SearchModelsFmt:       "搜索 %s 模型…",
	SearchFavModels:       "搜索收藏模型…",
	NoFavoriteModels:      "暂无收藏模型",
	NoMatchingModels:      "没有匹配的模型",
}

var copyEN = copySet{
	NoProject:                     "No project",
	ProjectDirectory:              "Project directory",
	NewWorktree:                   "New worktree",
	DelegatedAgents:               "Subagents",
	PlanTasks:                     "Tasks",
	PlanDone:                      "done",
	PlanStopped:                   "stopped",
	PlanFailed:                    "failed",
	PlanAllDone:                   "All tasks completed",
	PlanShowAll:                   "Show all %d tasks",
	PlanShowFewer:                 "Show fewer",
	ParentConversation:            "Return to parent chat",
	SubagentAllowOnce:             "Allow once",
	SubagentDeny:                  "Deny",
	SubagentFinished:              "Finished",
	AllHosts:                      "All hosts",
	NewSession:                    "New session",
	Sessions:                      "Sessions",
	Settings:                      "Settings",
	SidebarToggle:                 "Left sidebar",
	InspectorToggle:               "Right sidebar",
	Connected:                     "Connected",
	Connecting:                    "Connecting",
	Reconnecting:                  "Reconnecting",
	Offline:                       "Offline",
	AuthFailed:                    "Auth failed",
	TLSFailed:                     "TLS error",
	VersionMismatch:               "Version mismatch",
	Reconnect:                     "Reconnect",
	CachedBanner:                  "Cached snapshot · Writes & approvals paused, drafts preserved",
	OfflineComposerTip:            "Host disconnected — draft preserved locally.",
	ComposerHint:                  "Do anything…",
	ComposerHintShort:             "Message",
	Send:                          "Send",
	Stop:                          "Stop",
	InterruptedTitle:              "Previous turn interrupted",
	InterruptedDetail:             "Engine restarted while this turn was active.",
	ContinueTurn:                  "Continue",
	Dismiss:                       "Dismiss",
	ContinuePrompt:                "Continue from where you left off.",
	ApproveEyebrow:                "APPROVE COMMAND",
	ApprovalRequired:              "Approval",
	ApproveYes:                    "Allow once",
	ApproveNo:                     "No, deny",
	Approved:                      "Allowed",
	Denied:                        "Denied",
	AwaitingDecision:              "Awaiting your answer…",
	RiskSafe:                      "Safe",
	RiskHigh:                      "High risk",
	RiskDestructive:               "Destructive · Individual only",
	RiskMedium:                    "Caution",
	ToolRunning:                   "Running",
	ToolFailed:                    "Failed",
	NoOutput:                      "No output",
	JumpToLatest:                  "Jump to latest",
	NewReply:                      "New reply",
	ShowMoreLines:                 "Show more lines",
	ShowFewerLines:                "Show fewer lines",
	CopyOutput:                    "Copy output",
	RunInTerminal:                 "Run",
	RunInTerminalTip:              "Run it in this conversation's terminal, without telling the Agent",
	DiffTab:                       "Changes",
	HostTab:                       "Host",
	DiffUnified:                   "Unified",
	DiffSplit:                     "Split",
	NoDiffs:                       "No workspace changes in this session",
	Appearance:                    "Appearance",
	ThemeSystem:                   "System",
	ThemeLight:                    "Light",
	ThemeDark:                     "Dark",
	SwitchToLightMode:             "Switch to light mode",
	SwitchToDarkMode:              "Switch to dark mode",
	Language:                      "Language",
	LanguageSub:                   "Updates every visible label immediately.",
	Devices:                       "Hosts",
	DevicesSub:                    "Manage local and remote hosts.",
	Shortcuts:                     "Shortcuts",
	SimulateOffline:               "Offline",
	SimulateReconnect:             "Reconnecting",
	SimulateAuthErr:               "Auth error",
	RestoreOnline:                 "Reconnect",
	PrototypeNote:                 "Phase 1 prototype: data flows through client.Client with no subprocess execution.",
	Back:                          "Back",
	InvalidWebLink:                "Cannot open this link",
	StateIdle:                     "Idle",
	StateRunning:                  "Working",
	StateApproval:                 "Approval",
	StateWaitingSubagents:         "Waiting for subagents",
	StateError:                    "Error",
	PermAsk:                       "Supervised",
	PermAskDesc:                   "Ask before commands and file changes.",
	PermWrite:                     "Auto-accept edits",
	PermWriteDesc:                 "Auto-approve edits, ask before other actions.",
	PermAuto:                      "Auto",
	PermAutoDesc:                  "Auto-review and approve routine actions in the sandbox.",
	PermReadOnly:                  "Read only",
	PermReadOnlyDesc:              "Inspect and analyze without modifying files.",
	PermFullAccess:                "Full access",
	PermFullAccessDesc:            "Allow commands and edits without prompts.",
	HostFilterTitle:               "Filter host",
	ErrHostOffline:                "Host is disconnected. Reconnect before sending or approving.",
	ErrSessionBusy:                "Session is busy or waiting for approval.",
	ErrNotFound:                   "Requested host, session, or approval was not found.",
	ErrProviderUnavailable:        "Selected Agent runtime is not installed on this host.",
	ErrProviderAuth:               "This agent is not signed in or its login expired. Sign in and try again.",
	ErrEmptyConversation:          "This conversation has no messages to summarize yet.",
	ErrTitleRegenerateFailed:      "Couldn't generate a valid title. Please try again.",
	ErrTitleRegenerateUnsupported: "This host's Engine does not support regenerating titles with AI.",
	ErrWorkspaceRequired:          "Add a project workspace before creating a session.",
	ErrFileConflict:               "File was modified on disk.",
	ErrTimeout:                    "Request timed out. Check the host connection and try again.",
	ErrCanceled:                   "Operation was canceled.",
	ErrNetwork:                    "Network connection interrupted. Check the host and try again.",
	ErrFileNotFound:               "The specified file or folder was not found.",
	ErrPermission:                 "Permission denied. Check access permissions and try again.",
	ErrTerminalUnavailable:        "Unable to open terminal. It may be in use or the terminal limit has been reached.",
	ErrOpenDefaultApp:             "Couldn't open the file with the default app.",
	ErrBranchTrackingConflict:     "A local branch with that name already exists and does not track the selected remote branch. Existing branch and upstream were kept.",
	ErrBranchLocalChanges:         "Uncommitted local changes would be overwritten. Commit or stash them before switching branches.",
	ErrBranchWorktreeInUse:        "That branch is already checked out in another worktree.",
	ErrBranchSwitchFailed:         "Couldn't switch branch. Check uncommitted changes or other worktrees.",
	ErrUnexpected:                 "Something went wrong. Please try again.",
	AddWorkspace:                  "Add folder",
	RemoveWorkspace:               "Remove",
	Workspaces:                    "Projects",
	NoWorkspacesTitle:             "Add a project folder to begin",
	NoWorkspacesBody:              "Local Engine is ready. Pick a local project folder to start a Codex or Claude session.",
	NoSessionsTitle:               "No sessions yet",
	NoSessionsBody:                "Create a new session to start working.",
	Agents:                        "Agent",
	Available:                     "Available",
	Unavailable:                   "Unavailable",
	LoadEarlier:                   "Load earlier messages",
	Expired:                       "Expired",
	EngineRunningNote:             "Local Engine runs independently: closing this window never interrupts active Agent turns.",
	WorkspacePathHint:             "Enter a local folder path, e.g. /Users/you/project",
	RepairHost:                    "Re-pair",
	AddRemoteHost:                 "Add remote host",
	RemoveHost:                    "Remove",
	HostNameHint:                  "",
	HostURLHint:                   "wss://...",
	HostTokenHint:                 "",
	HostFingerprintHint:           "sha256:...",
	ConnectHost:                   "Connect",
	VerifyNewCert:                 "Verify new cert",
	PinnedCertLabel:               "Pinned",
	ObservedCertLabel:             "Observed",
	CertMismatchHint:              "Certificate changed. Verify the new fingerprint on the host console before entering it below.",
	ConfirmCertPinHint:            "Enter console-verified sha256:... fingerprint",
	ConfirmCertPin:                "Confirm new pin",
	CertPinMismatchErr:            "Entered fingerprint does not match the peer certificate; pin unchanged.",
	PairingFieldsRequired:         "Enter both WSS URL and bearer token.",
	RemoteTrustNotice:             "Paired hosts grant OS-user Agent access on that machine. Only pair hosts you trust.",
	SessionOnlyTokenNote:          "OS credential store unavailable — token kept in memory for this session only.",
	MobileNoHostsTitle:            "Connect a remote Engine",
	MobileNoHostsBody:             "Run shoald -remote-listen on your desktop or server, then pair its WSS URL, fingerprint, and token.",
	MobileFilteredEmptyTitle:      "No matching sessions",
	MobileFilteredEmptyBody:       "Current filters or archive settings hide all sessions.",
	ResetFilters:                  "Reset filters",
	Search:                        "Search",
	SearchPaletteHint:             "Search sessions, projects, commands, and settings…",
	AddProject:                    "Add project",
	AddProjectTitle:               "Add a project to begin",
	AddProjectBody:                "A project is a folder on one of your hosts.",

	StartChatWithoutProject: "Start chat without project",
	NoReadyAgent:            "No coding agent ready",
	NoReadyAgentOnHostFmt:   "No coding agent ready on %s",

	SearchHostHint:         "Search devices…",
	BrowseDirHint:          "Search folders…",
	AddCurrentDir:          "Add this folder",
	UseSystemPicker:        "System dialog…",
	NoMatches:              "No matching folders or items",
	ScopeAll:               "All",
	ScopeCommands:          "Actions",
	BackToChat:             "Back to chat",
	SearchSettingsHint:     "Search settings",
	SettingsGroupPersonal:  "PERSONAL",
	SettingsGroupDevices:   "DEVICE",
	ProvidersSectionSub:    "Detected Agent runtimes and available models on the active host.",
	ThemeModeTitle:         "Mode",
	ThemeModeSub:           "Light, dark, or match your system.",
	ReasoningEffort:        "Reasoning effort",
	SessionProviderLocked:  "Provider is fixed for this session — start a new session to switch",
	NewSessionDefaultTitle: "New session",
	ToggleRemoteForm:       "Pair remote host",
	OpenDirHint:            "Open",
	CloseHint:              "Close",
	InstallGuide:           "Installation & Runtime",
	InstallCommand:         "Install command",
	CopyCommand:            "Copy",
	CopyMessage:            "Copy message",
	CopyTurnReply:          "Copy turn reply",
	Copied:                 "Copied",
	RecheckRuntime:         "Re-check",
	RuntimeEnvHint:         "Custom binary env var",
	SupportedModels:        "Models",
	ProviderHostLabel:      "Host environment",
	ProviderInstalled:      "Installed",
	ProviderNotInstalled:   "Not installed",

	DeleteSession:         "Delete session",
	SwitchHost:            "Switch host",
	NoSessionsYetHint:     "No conversations yet",
	RenameHost:            "Rename",
	HostRenameHint:        "Enter host name",
	Save:                  "Save",
	Cancel:                "Cancel",
	FieldName:             "Name",
	FieldAddress:          "Address",
	FieldToken:            "Token",
	FieldFingerprint:      "Fingerprint",
	PairingCodeTab:        "Pairing code",
	ManualTab:             "Manual",
	ShareHost:             "Share",
	RemoteAccess:          "Remote access",
	GeneratePairingCode:   "New pairing code",
	PairedDevices:         "Paired devices",
	Revoke:                "Revoke",
	Enable:                "Enable",
	Disable:               "Disable",
	LocalEngineSection:    "Local Engine",
	LocalEngineAutoStart:  "Start on launch",
	LocalEngineStopOnExit: "Stop on quit",
	RemoteHosts:           "Remote hosts",
	EngineRunning:         "Running",
	EngineStopped:         "Stopped",
	StartEngine:           "Start",
	StopEngine:            "Stop",
	StartLocalEngine:      "Start local Engine",
	NoHostsConnected:      "No connected host",
	EngineStatus:          "Status",
	MoreAgents:            "More Agents",
	Install:               "Install",
	Installing:            "Installing…",
	AgentDisabled:         "Disabled",
	AgentReady:            "Ready",
	Configure:             "Configure",
	ExecutablePath:        "Executable path",
	ModelsSection:         "Models",
	AddModel:              "Add",
	AddModelHint:          "Model ID",
	RuntimeSection:        "Runtime",
	NoHostForAgent:        "Connect a host first",
	PathSaved:             "Saved",
	OpenAgentSettings:     "Configure Agents…",
	Copy:                  "Copy",
	AuthorizedDevices:     "Authorized devices",
	ThisDevice:            "This device",
	DeviceCountFmt:        "%d devices",
	RevokeAccess:          "Revoke",
	RevokeOtherDevices:    "Revoke others",
	CreatePairingCode:     "Create pairing code",
	DeviceName:            "Device name",
	Done:                  "Done",
	LocalDeviceMeta:       "Local",
	InvalidAddress:        "Invalid address",
	AddressRequired:       "Enter an address",
	DeviceOnline:          "Online",
	DeviceOffline:         "Offline",
	AllowTerminal:         "Allow terminal",
	EnterToSend:           "Enter to send",
	NewLine:               "New line",
	Favorites:             "Favorites",
	SearchModelsFmt:       "Search %s models…",
	SearchFavModels:       "Search favorite models…",
	NoFavoriteModels:      "No favorite models",
	NoMatchingModels:      "No matching models",
}

func stringsFor(l Lang) copySet {
	if l == LangEN {
		return copyEN
	}
	return copyZH
}

func permissionLabel(cp copySet, mode string) string {
	switch client.PermissionMode(mode) {
	case client.PermFullAccess:
		return cp.PermFullAccess
	case client.PermAuto:
		return cp.PermAuto
	case client.PermWorkspaceWrite:
		return cp.PermWrite
	case client.PermReadOnly:
		return cp.PermReadOnly
	default:
		return cp.PermAsk
	}
}

func formatClientErr(cp copySet, err error) string {
	if err == nil {
		return ""
	}
	var rpcErr *protocol.RPCError
	hasRPC := errors.As(err, &rpcErr)
	var netErr net.Error
	hasNetErr := errors.As(err, &netErr)
	lower := strings.ToLower(err.Error())

	switch {
	case errors.Is(err, client.ErrHostOffline):
		return cp.ErrHostOffline
	case errors.Is(err, client.ErrSessionBusy):
		return cp.ErrSessionBusy
	case errors.Is(err, client.ErrHostNotFound),
		errors.Is(err, client.ErrSessionNotFound),
		errors.Is(err, client.ErrApprovalMissing):
		return cp.ErrNotFound
	case errors.Is(err, client.ErrProviderUnavailable):
		return cp.ErrProviderUnavailable
	case errors.Is(err, client.ErrProviderAuth):
		return cp.ErrProviderAuth
	case errors.Is(err, client.ErrEmptyConversation):
		return cp.ErrEmptyConversation
	case errors.Is(err, client.ErrTitleRegenerateFailed):
		return cp.ErrTitleRegenerateFailed
	case errors.Is(err, client.ErrTitleRegenerateUnsupported):
		return cp.ErrTitleRegenerateUnsupported
	case errors.Is(err, client.ErrWorkspaceRequired):
		return cp.ErrWorkspaceRequired
	case errors.Is(err, client.ErrFileConflict):
		return cp.ErrFileConflict
	case errors.Is(err, client.ErrRequestSuperseded),
		hasRPC && rpcErr.Code == protocol.ErrCodeRequestSuperseded:
		return cp.ErrCanceled
	case hasRPC && rpcErr.Code == protocol.ErrCodeUnauthorized:
		return cp.ErrPermission
	case hasRPC && (rpcErr.Code == protocol.ErrCodeTerminalLimit || rpcErr.Code == protocol.ErrCodeTerminalBusy):
		return cp.ErrTerminalUnavailable
	case errors.Is(err, context.DeadlineExceeded),
		hasNetErr && netErr.Timeout(),
		containsAny(lower, "context deadline exceeded", "i/o timeout", "timed out"):
		return cp.ErrTimeout
	case errors.Is(err, context.Canceled):
		return cp.ErrCanceled
	case hasNetErr,
		errors.Is(err, io.EOF),
		errors.Is(err, io.ErrUnexpectedEOF),
		errors.Is(err, net.ErrClosed),
		containsAny(lower,
			"connection refused",
			"connection reset",
			"broken pipe",
			"network is unreachable",
			"no such host",
			"use of closed network connection",
			"unexpected eof",
		):
		return cp.ErrNetwork
	case containsAny(lower,
		"already tracks ",
		"already exists without tracking ",
	):
		return cp.ErrBranchTrackingConflict
	case containsAny(lower,
		"would be overwritten by",
		"please commit your changes or stash them",
		"overwritten by checkout",
	):
		return cp.ErrBranchLocalChanges
	case containsAny(lower,
		"already used by worktree",
		"already checked out at",
	):
		return cp.ErrBranchWorktreeInUse
	case containsAny(lower, "cannot switch branch"):
		return cp.ErrBranchSwitchFailed
	case errors.Is(err, os.ErrNotExist):
		return cp.ErrFileNotFound
	case errors.Is(err, os.ErrPermission),
		containsAny(lower, "permission denied"):
		return cp.ErrPermission
	default:
		slog.Warn("unexpected client error", "error", err)
		return cp.ErrUnexpected
	}
}

func containsAny(s string, patterns ...string) bool {
	for _, p := range patterns {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

func formatOpenPathErr(cp copySet, err error) string {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return cp.ErrFileNotFound
	case errors.Is(err, os.ErrPermission):
		return cp.ErrPermission
	default:
		return cp.ErrOpenDefaultApp
	}
}

func workingElapsed(seconds int, lang Lang) string {
	h, m, sec := seconds/3600, seconds/60%60, seconds%60
	if lang == LangEN {
		if h > 0 {
			return fmt.Sprintf("%dh %dm %ds", h, m, sec)
		}
		if m > 0 {
			return fmt.Sprintf("%dm %ds", m, sec)
		}
		return fmt.Sprintf("%ds", sec)
	}
	if h > 0 {
		return fmt.Sprintf("%d小时%d分%d秒", h, m, sec)
	}
	if m > 0 {
		return fmt.Sprintf("%d分%d秒", m, sec)
	}
	return fmt.Sprintf("%d秒", sec)
}

// stampDate returns the localized calendar date of t as the prefix of a clock, ending in a
// space: the month and day within now's year, the year in front when it differs.
func stampDate(t, now time.Time, lang Lang) string {
	lt := t.Local()
	if lang == LangZH {
		if lt.Year() != now.Local().Year() {
			return lt.Format("2006年1月2日 ")
		}
		return lt.Format("1月2日 ")
	}
	if lt.Year() != now.Local().Year() {
		return lt.Format("Jan 2, 2006, ")
	}
	return lt.Format("Jan 2, ")
}

// stampClock returns the localized wall-clock time of t: 24-hour in Chinese, 12-hour AM/PM in English.
func stampClock(t time.Time, lang Lang) string {
	if lang == LangZH {
		return t.Format("15:04")
	}
	return t.Format("3:04 PM")
}

func sameCalendarDay(a, b time.Time) bool {
	aY, aM, aD := a.Local().Date()
	bY, bM, bD := b.Local().Date()
	return aY == bY && aM == bM && aD == bD
}

// formatTurnTiming renders the Engine-authoritative turn line: the elapsed time and the
// turn's finish time. That finish time is the only absolute time on the final reply's action
// strip, so once the turn is not from today it carries its calendar date itself.
func formatTurnTiming(t client.TurnTiming, now time.Time, lang Lang) string {
	if t.CreatedAt.IsZero() || t.CompletedAt.IsZero() {
		return ""
	}
	seconds := max(0, int(t.CompletedAt.Sub(t.CreatedAt)/time.Second))
	elapsed := workingElapsed(seconds, lang)
	doneLocal := t.CompletedAt.Local()
	stamp := stampClock(doneLocal, lang)
	if !sameCalendarDay(doneLocal, now) {
		stamp = stampDate(doneLocal, now, lang) + stamp
	}
	if lang == LangZH {
		verb := "完成于"
		switch t.State {
		case protocol.TurnCancelled:
			verb = "取消于"
		case protocol.TurnFailed:
			verb = "失败于"
		case protocol.TurnInterrupted:
			verb = "中断于"
		}
		return fmt.Sprintf("%s · %s %s", elapsed, verb, stamp)
	}
	verb := "finished at"
	switch t.State {
	case protocol.TurnCancelled:
		verb = "cancelled at"
	case protocol.TurnFailed:
		verb = "failed at"
	case protocol.TurnInterrupted:
		verb = "interrupted at"
	}
	return fmt.Sprintf("%s · %s %s", elapsed, verb, stamp)
}

// Sidebar labels follow the LangZH, LangEN order.
var (
	sideActivity                            = [2]string{"动态", "Activity"}
	sideActivitySettings                    = [2]string{"动态设置…", "Activity settings…"}
	sideWorking                             = [2]string{"进行中", "Working"}
	sideAddProject                          = [2]string{"添加项目", "Add project"}
	sideAllProjects                         = [2]string{"全部项目", "All projects"}
	sideArchive                             = [2]string{"归档", "Archive"}
	sideArchived                            = [2]string{"已归档", "Archived"}
	sideBack                                = [2]string{"后退", "Back"}
	sideBranch                              = [2]string{"分支", "Branch"}
	sideByDevice                            = [2]string{"按设备", "By device"}
	sideByProject                           = [2]string{"按项目", "By project"}
	sideChats                               = [2]string{"对话", "Chats"}
	sideCompact                             = [2]string{"紧凑", "Compact"}
	sideCopy                                = [2]string{"拷贝", "Copy"}
	sideCreateSection                       = [2]string{"创建分区", "Create section"}
	sideCreated                             = [2]string{"创建时间", "Created"}
	sideDelete                              = [2]string{"删除…", "Delete…"}
	sideDeleteThisChat                      = [2]string{"确定删除此会话？", "Delete this chat?"}
	sideDeleting                            = [2]string{"删除中…", "Deleting…"}
	sideDraft                               = [2]string{"草稿", "Draft"}
	sideDropSessions                        = [2]string{"将会话拖到此处", "Drop sessions here"}
	sideEmptyProjects                       = [2]string{"空项目", "Empty projects"}
	sideForward                             = [2]string{"前进", "Forward"}
	sideGrouped                             = [2]string{"分组", "Grouped"}
	sideKeepActiveChatsVisible              = [2]string{"折叠时显示活跃会话", "Keep active chats visible"}
	sideLastUpdated                         = [2]string{"上次更新", "Last updated"}
	sideForkSession                         = [2]string{"分叉会话", "Fork session"}
	sideForkStreamingHint                   = [2]string{"请等待当前回复完成后再分叉会话", "Wait for the current response to finish before forking"}
	sideForkUnavailable                     = [2]string{"当前客户端不支持分叉会话", "Forking sessions is unavailable on this client"}
	sideRegenerateTitle                     = [2]string{"用 AI 重新生成标题", "Regenerate title with AI"}
	sideRegeneratingTitle                   = [2]string{"正在生成标题…", "Regenerating title…"}
	sideRegenTitleRunning                   = [2]string{"正在用 AI 重新生成标题…", "Regenerating title with AI…"}
	sideRegenTitleDone                      = [2]string{"已重新生成标题", "Title regenerated"}
	sideRegenTitleFallback                  = [2]string{"轻量模型不可用，已使用当前智能体重新生成标题", "Lightweight model unavailable; regenerated title with current agent"}
	sideRegenTitleFallbackWithModel         = [2]string{"轻量模型不可用，已改用 %s 重新生成标题", "Lightweight model unavailable; regenerated title with %s"}
	sideRegenTitleConfiguredFallback        = [2]string{"指定标题模型不可用，已改用 %s 重新生成标题", "Selected title model unavailable; regenerated title with %s"}
	sideRegenTitleConfiguredFallbackNoModel = [2]string{"指定标题模型不可用，已改用当前会话模型重新生成标题", "Selected title model unavailable; regenerated title with session model"}
	sideRegenTitleKeptManual                = [2]string{"标题已手动修改，已保留当前标题", "Title was edited manually; kept your title"}
	titleModelGroup                         = [2]string{"默认", "Defaults"}
	titleModelHeading                       = [2]string{"标题生成模型", "Title generation model"}
	titleModelSelectLabel                   = [2]string{"选择标题生成模型", "Select title generation model"}
	titleModelDesc                          = [2]string{"用于会话菜单里的「用 AI 重新生成标题」，不影响常规对话所选模型。", "Used by “Regenerate title with AI” in the session menu. Does not change regular conversation models."}
	titleModelUnavailableSub                = [2]string{"已选模型当前不可用，将回退至会话模型", "Selected model unavailable on this host; will fall back to session model"}
	titleModelUnavailableBadge              = [2]string{"当前主机不可用", "Unavailable on this host"}
	titleModelAuto                          = [2]string{"自动", "Auto"}
	titleModelAutoSub                       = [2]string{"优先匹配轻量模型", "Prefer a lightweight model"}
	titleModelAutoSubLong                   = [2]string{"由 Engine 优先选择轻量模型", "Engine picks a lightweight model automatically"}
	titleModelSheetHost                     = [2]string{"主机：%s", "Host: %s"}
	titleModelSheetFooter                   = [2]string{"仅用于会话菜单中的「用 AI 重新生成标题」，不影响常规对话。", "Only used for “Regenerate title with AI”; regular chats keep their own model."}
	sideLocation                            = [2]string{"设备", "Device"}
	sideMarkAllRead                         = [2]string{"全部已读", "Mark all as read"}
	sideMarkRead                            = [2]string{"标为已读", "Mark as read"}
	sideMarkUnread                          = [2]string{"标为未读", "Mark as unread"}
	sideMoveDown                            = [2]string{"下移", "Move down"}
	sideMoveToMainList                      = [2]string{"移回主列表", "Move to main list"}
	sideMoveToSection                       = [2]string{"移动到分区", "Move to section"}
	sideMoveUp                              = [2]string{"上移", "Move up"}
	sideNewChat                             = [2]string{"新建对话", "New chat"}
	sideNoUnreadChats                       = [2]string{"没有未读会话", "No unread chats"}
	sideNone                                = [2]string{"无", "None"}
	sideOrderDeviceFirst                    = [2]string{"层级顺序：先按设备", "Order: Device first"}
	sideOrderProjectFirst                   = [2]string{"层级顺序：先按项目", "Order: Project first"}
	sideOrganize                            = [2]string{"整理", "Organize"}
	sidePin                                 = [2]string{"置顶", "Pin"}
	sidePinned                              = [2]string{"已置顶", "Pinned"}
	sideProjectFilter                       = [2]string{"项目筛选", "Project filter"}
	sideProjectIcon                         = [2]string{"项目图标", "Project icon"}
	sideProjects                            = [2]string{"项目", "Projects"}
	sideProvider                            = [2]string{"提供方", "Provider"}
	sidePullRequests                        = [2]string{"拉取请求", "Pull requests"}
	sideRemoveSection                       = [2]string{"移除分区", "Remove section"}
	sideResumeCommand                       = [2]string{"继续会话的命令", "Resume command"}
	sideReviewsUnavailable                  = [2]string{"当前项目没有可用的拉取请求页面", "No pull request page available for this project"}
	sideSectionAlreadyExists                = [2]string{"分区已存在", "Section already exists"}
	sideShow                                = [2]string{"显示", "Show"}
	sideSidebarViewOptions                  = [2]string{"侧边栏显示选项", "Sidebar view options"}
	sideSnooze                              = [2]string{"休眠", "Sleep"}
	sideSnoozed                             = [2]string{"已休眠", "Asleep"}
	sideSort                                = [2]string{"排序", "Sort"}
	sideStopped                             = [2]string{"出错停止", "Stopped on an error"}
	sideSummaryDraft                        = [2]string{"个草稿", "draft"}
	sideSummaryNeeds                        = [2]string{"个等待确认", "awaiting approval"}
	sideSummaryUnread                       = [2]string{"个未读", "unread"}
	sideSummaryWorking                      = [2]string{"个运行中", "running"}
	sideTitle                               = [2]string{"标题", "Title"}
	sideUnarchive                           = [2]string{"取消归档", "Unarchive"}
	sideUnpin                               = [2]string{"取消置顶", "Unpin"}
	sideUnread                              = [2]string{"未读", "Unread"}
	sideWake                                = [2]string{"唤醒", "Wake"}

	// Activity (Feed) settings copy aligned with Zeron.
	actSettingsDesc   = [2]string{"把需要你处理的会话放在一个列表里，最新的在最上面。进行中、休眠和已归档的会话收起在列表末尾。", "One list of the chats that need you, the latest at the top. Working, asleep and archived chats fold away at its end."}
	actViewLabel      = [2]string{"动态侧边栏", "Activity sidebar"}
	actViewDesc       = [2]string{"以动态方式显示侧边栏，而不是按项目或设备分组。也可以在侧边栏的 … 菜单中开启。", "Show the sidebar as Activity instead of grouped by project or device. Also in the sidebar's … menu."}
	actWorkingLabel   = [2]string{"将进行中的会话收进“进行中”", "Fold working chats into Working"}
	actWorkingDesc    = [2]string{"代理运行时，或在等待会唤醒它的后台任务时，会话移入“进行中”；完成或需要你时，回到列表顶部。", "A chat moves into Working while its agent runs, or waits on work that will wake it, and comes back to the top when it's done or needs you."}
	actSleepLabel     = [2]string{"休眠", "Sleep"}
	actSleepDesc      = [2]string{"右键点击会话并选择“休眠”，它会进入“已休眠”直到你选的时间。如果它需要批准或失败，会提前唤醒并回到顶部。", "Right-click a chat and choose Sleep to put it in Asleep until a time you pick. It wakes early if it needs an approval or fails, and comes back to the top."}
	actArchiveSection = [2]string{"归档", "Archiving"}
	actArchiveLabel   = [2]string{"归档闲置会话", "Archive idle chats"}
	actArchiveDesc    = [2]string{"在这段时间内没有新动态的会话会移入“已归档”。已置顶、进行中、休眠以及等待你处理的会话不受影响。", "Chats with nothing new for this long move to Archived. Pinned, working and asleep chats stay, as do chats waiting on you."}
	actArchiveNever   = [2]string{"从不", "Never"}
	actSearchTerms    = [2]string{"动态 收件箱 侧边栏 进行中 休眠 稍后 归档 自动归档 闲置", "activity inbox sidebar working sleep asleep snooze archive auto-archive idle"}
)

var activityArchiveAfterOptions = []int{0, 1, 3, 7, 14, 30}

func archiveAfterLabel(lang Lang, days int) string {
	if days <= 0 {
		return actArchiveNever[lang]
	}
	if lang == LangEN {
		if days == 1 {
			return "After 1 day"
		}
		return fmt.Sprintf("After %d days", days)
	}
	return fmt.Sprintf("%d 天后", days)
}

func markedAllReadToast(lang Lang, count int) string {
	if count <= 0 {
		return sideNoUnreadChats[lang]
	}
	if lang == LangEN {
		if count == 1 {
			return "Marked 1 chat as read"
		}
		return fmt.Sprintf("Marked %d chats as read", count)
	}
	return fmt.Sprintf("已将 %d 个会话标为已读", count)
}

// groupSummaryText lists a group header's counts, non-zero items only, in a
// fixed order from what needs the user to what can wait.
func groupSummaryText(c groupCounts, lang Lang) string {
	part := func(n int, noun [2]string) string { return fmt.Sprintf("%d %s", n, noun[lang]) }
	var parts []string
	if c.needs > 0 {
		parts = append(parts, part(c.needs, sideSummaryNeeds))
	}
	if c.working > 0 {
		parts = append(parts, part(c.working, sideSummaryWorking))
	}
	if c.unread > 0 {
		parts = append(parts, part(c.unread, sideSummaryUnread))
	}
	if c.drafts > 0 {
		if lang == LangEN && c.drafts > 1 {
			parts = append(parts, fmt.Sprintf("%d drafts", c.drafts))
		} else {
			parts = append(parts, part(c.drafts, sideSummaryDraft))
		}
	}
	return strings.Join(parts, " · ")
}

var (
	branchSearchLabel     = [2]string{"搜索分支", "Search branches"}
	checkboxMixedDesc     = [2]string{"部分选中", "Partially checked"}
	resizeSidebarLabel    = [2]string{"调整侧栏宽度", "Resize sidebar"}
	resizeRightPanelLabel = [2]string{"调整右侧面板宽度", "Resize right panel"}
	sheetGrabberLabel     = [2]string{"调整抽屉高度", "Resize sheet"}
)

func formatExitCode(code int, lang Lang) string {
	if lang == LangEN {
		return fmt.Sprintf("Exit code %d", code)
	}
	return fmt.Sprintf("退出码 %d", code)
}

func formatEarlierLines(n int, lang Lang) string {
	if lang == LangEN {
		if n == 1 {
			return "1 earlier line"
		}
		return fmt.Sprintf("%d earlier lines", n)
	}
	return fmt.Sprintf("前面 %d 行", n)
}

func formatOutputLines(n int, lang Lang) string {
	if lang == LangEN {
		if n == 1 {
			return "1 line"
		}
		return fmt.Sprintf("%d lines", n)
	}
	return fmt.Sprintf("%d 行", n)
}
