package ui

import (
	"errors"

	"github.com/XGrin/Shoal/internal/client"
)

// Lang identifies the active display language.
type Lang int

const (
	LangZH Lang = iota
	LangEN
)

type copySet struct {
	AllHosts               string
	NewSession             string
	Sessions               string
	Settings               string
	SidebarToggle          string
	InspectorToggle        string
	Connected              string
	Connecting             string
	Reconnecting           string
	Offline                string
	AuthFailed             string
	TLSFailed              string
	VersionMismatch        string
	Reconnect              string
	CachedBanner           string
	OfflineComposerTip     string
	EmptySessionTitle      string
	EmptySessionBody       string
	ComposerHint           string
	ComposerHintShort      string
	Send                   string
	Stop                   string
	ApproveEyebrow         string
	ApprovalRequired       string
	ApproveYes             string
	ApproveNo              string
	Approved               string
	Denied                 string
	AwaitingDecision       string
	RiskHigh               string
	RiskMedium             string
	ToolRunning            string
	ToolFailed             string
	JumpToLatest           string
	DiffTab                string
	HostTab                string
	DiffUnified            string
	DiffSplit              string
	NoDiffs                string
	Appearance             string
	AppearanceSub          string
	ThemeSystem            string
	ThemeLight             string
	ThemeDark              string
	Language               string
	LanguageSub            string
	Devices                string
	DevicesSub             string
	Shortcuts              string
	ShortcutsSub           string
	SimulateOffline        string
	SimulateReconnect      string
	SimulateAuthErr        string
	RestoreOnline          string
	PrototypeNote          string
	Back                   string
	LinkBlockedNotice      string
	StateIdle              string
	StateRunning           string
	StateApproval          string
	StateError             string
	PermAsk                string
	PermAskDesc            string
	PermWrite              string
	PermWriteDesc          string
	PermReadOnly           string
	PermReadOnlyDesc       string
	HostFilterTitle        string
	ErrHostOffline         string
	ErrSessionBusy         string
	ErrNotFound            string
	ErrProviderUnavailable string
	ErrWorkspaceRequired   string
	AddWorkspace           string
	RemoveWorkspace        string
	Workspaces             string
	NoWorkspacesTitle      string
	NoWorkspacesBody       string
	NoSessionsTitle        string
	NoSessionsBody         string
	Agents                 string
	Available              string
	Unavailable            string
	LoadEarlier            string
	Expired                string
	EngineRunningNote      string
	WorkspacePathHint      string
	RepairHost             string
	AddRemoteHost          string
	RemoveHost             string
	HostNameHint           string
	HostURLHint            string
	HostTokenHint          string
	HostFingerprintHint    string
	ConnectHost            string
	VerifyNewCert          string
	PinnedCertLabel        string
	ObservedCertLabel      string
	CertMismatchHint       string
	ConfirmCertPinHint     string
	ConfirmCertPin         string
	CertPinMismatchErr     string
	PairingFieldsRequired  string
	RemoteTrustNotice      string
	SessionOnlyTokenNote   string
	MobileNoHostsTitle     string
	MobileNoHostsBody      string
}

var copyZH = copySet{
	AllHosts:               "全部主机",
	NewSession:             "新建会话",
	Sessions:               "会话",
	Settings:               "设置",
	SidebarToggle:          "切换侧栏",
	InspectorToggle:        "切换变更面板",
	Connected:              "已连接",
	Connecting:             "连接中",
	Reconnecting:           "重连中",
	Offline:                "已断开",
	AuthFailed:             "认证失效",
	TLSFailed:              "TLS 校验失败",
	VersionMismatch:        "协议版本不兼容",
	Reconnect:              "重新连接",
	CachedBanner:           "显示缓存快照 · 写入与审批已暂停，草稿已保留",
	OfflineComposerTip:     "主机未连接，草稿已保存在本机。",
	EmptySessionTitle:      "随时开始",
	EmptySessionBody:       "选择模型与权限策略，按 Cmd/Ctrl+Enter 发送。",
	ComposerHint:           "输入任何指令…",
	ComposerHintShort:      "发消息…",
	Send:                   "发送",
	Stop:                   "停止",
	ApproveEyebrow:         "命令权限确认",
	ApprovalRequired:       "等待审批",
	ApproveYes:             "允许执行",
	ApproveNo:              "拒绝",
	Approved:               "已允许",
	Denied:                 "已拒绝",
	AwaitingDecision:       "等待你的确认…",
	RiskHigh:               "高风险",
	RiskMedium:             "中风险",
	ToolRunning:            "运行中",
	ToolFailed:             "失败",
	JumpToLatest:           "回到底部",
	DiffTab:                "变更",
	HostTab:                "主机",
	DiffUnified:            "单栏",
	DiffSplit:              "双栏",
	NoDiffs:                "当前会话暂无文件变更",
	Appearance:             "外观",
	AppearanceSub:          "控制主题外观与界面语言。",
	ThemeSystem:            "跟随系统",
	ThemeLight:             "浅色",
	ThemeDark:              "深色",
	Language:               "界面语言",
	LanguageSub:            "立即切换所有界面文案。",
	Devices:                "主机",
	DevicesSub:             "管理已连接的 Engine 实例、工作区与 Agent 运行时。",
	Shortcuts:              "快捷键",
	ShortcutsSub:           "键盘优先的高效操作。",
	SimulateOffline:        "模拟断网",
	SimulateReconnect:      "模拟重连",
	SimulateAuthErr:        "认证失效",
	RestoreOnline:          "恢复连接",
	PrototypeNote:          "Phase 1 原型：数据经由 client.Client 接口注入，不含真实进程执行。",
	Back:                   "返回",
	LinkBlockedNotice:      "已拦截外部链接：",
	StateIdle:              "空闲",
	StateRunning:           "运行中",
	StateApproval:          "待审批",
	StateError:             "异常",
	PermAsk:                "受控审批",
	PermAskDesc:            "执行命令或修改文件前询问确认。",
	PermWrite:              "工作区写入",
	PermWriteDesc:          "自动接受工作区内编辑，危险命令仍询问。",
	PermReadOnly:           "只读",
	PermReadOnlyDesc:       "仅读取与分析，禁止写入工作区。",
	HostFilterTitle:        "筛选主机",
	ErrHostOffline:         "主机未连接，请先恢复连接后再操作。",
	ErrSessionBusy:         "当前会话正在运行或等待审批，请先完成或停止当前步骤。",
	ErrNotFound:            "未找到对应的主机、会话或审批记录。",
	ErrProviderUnavailable: "当前主机未安装所选 Agent 运行时，请切换可用模型或在设置中检查路径。",
	ErrWorkspaceRequired:   "请先添加一个项目目录，再新建会话。",
	AddWorkspace:           "添加项目目录",
	RemoveWorkspace:        "移除",
	Workspaces:             "工作区",
	NoWorkspacesTitle:      "添加项目目录以开始",
	NoWorkspacesBody:       "本地 Engine 已就绪。选择一个本机代码目录，即可发起 Codex 或 Claude 会话。",
	NoSessionsTitle:        "还没有会话",
	NoSessionsBody:         "在当前工作区中新建会话以开始协作。",
	Agents:                 "Agent 运行时",
	Available:              "可用",
	Unavailable:            "未安装",
	LoadEarlier:            "加载更早消息",
	Expired:                "已过期",
	EngineRunningNote:      "本地 Engine 独立运行：关闭窗口不会中断正在执行的 Agent 任务，重新打开将自动恢复。",
	WorkspacePathHint:      "输入本机目录路径，例如 /Users/you/project",
	RepairHost:             "重新配对",
	AddRemoteHost:          "添加远程主机",
	RemoveHost:             "移除主机",
	HostNameHint:           "主机名称（可选，如 homelab）",
	HostURLHint:            "wss://192.168.1.10:8443/rpc",
	HostTokenHint:          "Bearer Token（由 shoalctl token create 生成）",
	HostFingerprintHint:    "证书指纹 sha256:...（自签名证书必填）",
	ConnectHost:            "连接",
	VerifyNewCert:          "核对新证书",
	PinnedCertLabel:        "已固定指纹",
	ObservedCertLabel:      "对端呈现指纹",
	CertMismatchHint:       "证书已变化。请先在目标主机终端核对 shoald 输出的新指纹，再粘贴或输入确认替换。",
	ConfirmCertPinHint:     "输入主机终端核对后的 sha256:... 指纹",
	ConfirmCertPin:         "确认新指纹",
	CertPinMismatchErr:     "输入的指纹与对端当前证书不一致，已拒绝替换。",
	PairingFieldsRequired:  "请填写 WSS 地址与 Bearer Token。",
	RemoteTrustNotice:      "已配对的远程主机授予目标机器 OS 用户级 Agent 权限，仅连接你信任的主机。",
	SessionOnlyTokenNote:   "系统凭据库不可用，令牌仅保留在本次会话内存中。",
	MobileNoHostsTitle:     "连接远程 Engine",
	MobileNoHostsBody:      "在电脑或服务器运行 shoald -remote-listen 后，填入 WSS 地址、证书指纹与令牌即可接入。",
}

var copyEN = copySet{
	AllHosts:               "All hosts",
	NewSession:             "New session",
	Sessions:               "Sessions",
	Settings:               "Settings",
	SidebarToggle:          "Toggle sidebar",
	InspectorToggle:        "Toggle diff panel",
	Connected:              "Connected",
	Connecting:             "Connecting",
	Reconnecting:           "Reconnecting",
	Offline:                "Offline",
	AuthFailed:             "Auth failed",
	TLSFailed:              "TLS error",
	VersionMismatch:        "Version mismatch",
	Reconnect:              "Reconnect",
	CachedBanner:           "Cached snapshot · Writes & approvals paused, drafts preserved",
	OfflineComposerTip:     "Host disconnected — draft preserved locally.",
	EmptySessionTitle:      "Start a session",
	EmptySessionBody:       "Choose a model and access mode, then press Cmd/Ctrl+Enter.",
	ComposerHint:           "Do anything…",
	ComposerHintShort:      "Message",
	Send:                   "Send",
	Stop:                   "Stop",
	ApproveEyebrow:         "APPROVE COMMAND",
	ApprovalRequired:       "Approval",
	ApproveYes:             "Yes, allow command",
	ApproveNo:              "No, deny",
	Approved:               "Allowed",
	Denied:                 "Denied",
	AwaitingDecision:       "Awaiting your answer…",
	RiskHigh:               "High risk",
	RiskMedium:             "Medium risk",
	ToolRunning:            "Running",
	ToolFailed:             "Failed",
	JumpToLatest:           "Jump to latest",
	DiffTab:                "Changes",
	HostTab:                "Host",
	DiffUnified:            "Unified",
	DiffSplit:              "Split",
	NoDiffs:                "No workspace changes in this session",
	Appearance:             "Appearance",
	AppearanceSub:          "Theme and display language.",
	ThemeSystem:            "System",
	ThemeLight:             "Light",
	ThemeDark:              "Dark",
	Language:               "Language",
	LanguageSub:            "Updates every visible label immediately.",
	Devices:                "Hosts",
	DevicesSub:             "Manage connected Engines, workspaces, and Agent runtimes.",
	Shortcuts:              "Shortcuts",
	ShortcutsSub:           "Keyboard-first navigation.",
	SimulateOffline:        "Offline",
	SimulateReconnect:      "Reconnecting",
	SimulateAuthErr:        "Auth error",
	RestoreOnline:          "Reconnect",
	PrototypeNote:          "Phase 1 prototype: data flows through client.Client with no subprocess execution.",
	Back:                   "Back",
	LinkBlockedNotice:      "Blocked external link: ",
	StateIdle:              "Idle",
	StateRunning:           "Working",
	StateApproval:          "Approval",
	StateError:             "Error",
	PermAsk:                "Supervised",
	PermAskDesc:            "Ask before commands and file changes.",
	PermWrite:              "Auto-accept edits",
	PermWriteDesc:          "Apply workspace edits, ask before other actions.",
	PermReadOnly:           "Read only",
	PermReadOnlyDesc:       "Inspect and analyze without modifying files.",
	HostFilterTitle:        "Filter host",
	ErrHostOffline:         "Host is disconnected. Reconnect before sending or approving.",
	ErrSessionBusy:         "Session is busy or waiting for approval.",
	ErrNotFound:            "Requested host, session, or approval was not found.",
	ErrProviderUnavailable: "Selected Agent runtime is not installed on this host.",
	ErrWorkspaceRequired:   "Add a project workspace before creating a session.",
	AddWorkspace:           "Add folder",
	RemoveWorkspace:        "Remove",
	Workspaces:             "Workspaces",
	NoWorkspacesTitle:      "Add a project folder to begin",
	NoWorkspacesBody:       "Local Engine is ready. Pick a local project folder to start a Codex or Claude session.",
	NoSessionsTitle:        "No sessions yet",
	NoSessionsBody:         "Create a new session in this workspace to start working.",
	Agents:                 "Agent runtimes",
	Available:              "Available",
	Unavailable:            "Unavailable",
	LoadEarlier:            "Load earlier messages",
	Expired:                "Expired",
	EngineRunningNote:      "Local Engine runs independently: closing this window never interrupts active Agent turns.",
	WorkspacePathHint:      "Enter a local folder path, e.g. /Users/you/project",
	RepairHost:             "Re-pair",
	AddRemoteHost:          "Add remote host",
	RemoveHost:             "Remove",
	HostNameHint:           "Host name (optional, e.g. homelab)",
	HostURLHint:            "wss://192.168.1.10:8443/rpc",
	HostTokenHint:          "Bearer token (from shoalctl token create)",
	HostFingerprintHint:    "Cert fingerprint sha256:... (required for self-signed)",
	ConnectHost:            "Connect",
	VerifyNewCert:          "Verify new cert",
	PinnedCertLabel:        "Pinned",
	ObservedCertLabel:      "Observed",
	CertMismatchHint:       "Certificate changed. Verify the new fingerprint on the host console before entering it below.",
	ConfirmCertPinHint:     "Enter console-verified sha256:... fingerprint",
	ConfirmCertPin:         "Confirm new pin",
	CertPinMismatchErr:     "Entered fingerprint does not match the peer certificate; pin unchanged.",
	PairingFieldsRequired:  "Enter both WSS URL and bearer token.",
	RemoteTrustNotice:      "Paired hosts grant OS-user Agent access on that machine. Only pair hosts you trust.",
	SessionOnlyTokenNote:   "OS credential store unavailable — token kept in memory for this session only.",
	MobileNoHostsTitle:     "Connect a remote Engine",
	MobileNoHostsBody:      "Run shoald -remote-listen on your desktop or server, then pair its WSS URL, fingerprint, and token.",
}

func stringsFor(l Lang) copySet {
	if l == LangEN {
		return copyEN
	}
	return copyZH
}

func permissionLabel(cp copySet, mode string) string {
	switch clientPerm(mode) {
	case "workspace-write":
		return cp.PermWrite
	case "read-only":
		return cp.PermReadOnly
	default:
		return cp.PermAsk
	}
}

func clientPerm(s string) string { return s }

func formatClientErr(cp copySet, err error) string {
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
	case errors.Is(err, client.ErrWorkspaceRequired):
		return cp.ErrWorkspaceRequired
	default:
		return err.Error()
	}
}
