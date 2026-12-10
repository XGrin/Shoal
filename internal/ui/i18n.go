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
	AllHosts           string
	NewSession         string
	Sessions           string
	Settings           string
	SidebarToggle      string
	InspectorToggle    string
	Connected          string
	Connecting         string
	Reconnecting       string
	Offline            string
	AuthFailed         string
	Reconnect          string
	CachedBanner       string
	OfflineComposerTip string
	EmptySessionTitle  string
	EmptySessionBody   string
	ComposerHint       string
	ComposerHintShort  string
	Send               string
	Stop               string
	ApproveEyebrow     string
	ApprovalRequired   string
	ApproveYes         string
	ApproveNo          string
	Approved           string
	Denied             string
	AwaitingDecision   string
	RiskHigh           string
	RiskMedium         string
	ToolRunning        string
	ToolFailed         string
	JumpToLatest       string
	DiffTab            string
	HostTab            string
	DiffUnified        string
	DiffSplit          string
	NoDiffs            string
	Appearance         string
	AppearanceSub      string
	ThemeSystem        string
	ThemeLight         string
	ThemeDark          string
	Language           string
	LanguageSub        string
	Devices            string
	DevicesSub         string
	Shortcuts          string
	ShortcutsSub       string
	SimulateOffline    string
	SimulateReconnect  string
	SimulateAuthErr    string
	RestoreOnline      string
	PrototypeNote      string
	Back               string
	LinkBlockedNotice  string
	StateIdle          string
	StateRunning       string
	StateApproval      string
	StateError         string
	PermAsk            string
	PermAskDesc        string
	PermWrite          string
	PermWriteDesc      string
	PermReadOnly       string
	PermReadOnlyDesc   string
	HostFilterTitle    string
	ErrHostOffline     string
	ErrSessionBusy     string
	ErrNotFound        string
}

var copyZH = copySet{
	AllHosts:           "全部主机",
	NewSession:         "新建会话",
	Sessions:           "会话",
	Settings:           "设置",
	SidebarToggle:      "切换侧栏",
	InspectorToggle:    "切换变更面板",
	Connected:          "已连接",
	Connecting:         "连接中",
	Reconnecting:       "重连中",
	Offline:            "已断开",
	AuthFailed:         "认证失效",
	Reconnect:          "重新连接",
	CachedBanner:       "显示缓存快照 · 写入与审批已暂停，草稿已保留",
	OfflineComposerTip: "主机未连接，草稿已保存在本机。",
	EmptySessionTitle:  "随时开始",
	EmptySessionBody:   "选择模型与权限策略，按 Cmd/Ctrl+Enter 发送。",
	ComposerHint:       "输入任何指令…",
	ComposerHintShort:  "发消息…",
	Send:               "发送",
	Stop:               "停止",
	ApproveEyebrow:     "命令权限确认",
	ApprovalRequired:   "等待审批",
	ApproveYes:         "允许执行",
	ApproveNo:          "拒绝",
	Approved:           "已允许",
	Denied:             "已拒绝",
	AwaitingDecision:   "等待你的确认…",
	RiskHigh:           "高风险",
	RiskMedium:         "中风险",
	ToolRunning:        "运行中",
	ToolFailed:         "失败",
	JumpToLatest:       "回到底部",
	DiffTab:            "变更",
	HostTab:            "主机",
	DiffUnified:        "单栏",
	DiffSplit:          "双栏",
	NoDiffs:            "当前会话暂无文件变更",
	Appearance:         "外观",
	AppearanceSub:      "控制主题外观与界面语言。",
	ThemeSystem:        "跟随系统",
	ThemeLight:         "浅色",
	ThemeDark:          "深色",
	Language:           "界面语言",
	LanguageSub:        "立即切换所有界面文案。",
	Devices:            "主机",
	DevicesSub:         "每台 Engine 独立拥有数据，可在此模拟断网与重连。",
	Shortcuts:          "快捷键",
	ShortcutsSub:       "键盘优先的高效操作。",
	SimulateOffline:    "模拟断网",
	SimulateReconnect:  "模拟重连",
	SimulateAuthErr:    "认证失效",
	RestoreOnline:      "恢复连接",
	PrototypeNote:      "Phase 1 原型：数据经由 client.Client 接口注入，不含真实进程执行。",
	Back:               "返回",
	LinkBlockedNotice:  "已拦截外部链接：",
	StateIdle:          "空闲",
	StateRunning:       "运行中",
	StateApproval:      "待审批",
	StateError:         "异常",
	PermAsk:            "受控审批",
	PermAskDesc:        "执行命令或修改文件前询问确认。",
	PermWrite:          "工作区写入",
	PermWriteDesc:      "自动接受工作区内编辑，危险命令仍询问。",
	PermReadOnly:       "只读",
	PermReadOnlyDesc:   "仅读取与分析，禁止写入工作区。",
	HostFilterTitle:    "筛选主机",
	ErrHostOffline:     "主机未连接，请先恢复连接后再操作。",
	ErrSessionBusy:     "当前会话正在运行或等待审批，请先完成或停止当前步骤。",
	ErrNotFound:        "未找到对应的主机、会话或审批记录。",
}

var copyEN = copySet{
	AllHosts:           "All hosts",
	NewSession:         "New session",
	Sessions:           "Sessions",
	Settings:           "Settings",
	SidebarToggle:      "Toggle sidebar",
	InspectorToggle:    "Toggle diff panel",
	Connected:          "Connected",
	Connecting:         "Connecting",
	Reconnecting:       "Reconnecting",
	Offline:            "Offline",
	AuthFailed:         "Auth failed",
	Reconnect:          "Reconnect",
	CachedBanner:       "Cached snapshot · Writes & approvals paused, drafts preserved",
	OfflineComposerTip: "Host disconnected — draft preserved locally.",
	EmptySessionTitle:  "Start a session",
	EmptySessionBody:   "Choose a model and access mode, then press Cmd/Ctrl+Enter.",
	ComposerHint:       "Do anything…",
	ComposerHintShort:  "Message",
	Send:               "Send",
	Stop:               "Stop",
	ApproveEyebrow:     "APPROVE COMMAND",
	ApprovalRequired:   "Approval",
	ApproveYes:         "Yes, allow command",
	ApproveNo:          "No, deny",
	Approved:           "Allowed",
	Denied:             "Denied",
	AwaitingDecision:   "Awaiting your answer…",
	RiskHigh:           "High risk",
	RiskMedium:         "Medium risk",
	ToolRunning:        "Running",
	ToolFailed:         "Failed",
	JumpToLatest:       "Jump to latest",
	DiffTab:            "Changes",
	HostTab:            "Host",
	DiffUnified:        "Unified",
	DiffSplit:          "Split",
	NoDiffs:            "No workspace changes in this session",
	Appearance:         "Appearance",
	AppearanceSub:      "Theme and display language.",
	ThemeSystem:        "System",
	ThemeLight:         "Light",
	ThemeDark:          "Dark",
	Language:           "Language",
	LanguageSub:        "Updates every visible label immediately.",
	Devices:            "Hosts",
	DevicesSub:         "Each Engine owns its own data. Simulate disconnect and recovery here.",
	Shortcuts:          "Shortcuts",
	ShortcutsSub:       "Keyboard-first navigation.",
	SimulateOffline:    "Offline",
	SimulateReconnect:  "Reconnecting",
	SimulateAuthErr:    "Auth error",
	RestoreOnline:      "Reconnect",
	PrototypeNote:      "Phase 1 prototype: data flows through client.Client with no subprocess execution.",
	Back:               "Back",
	LinkBlockedNotice:  "Blocked external link: ",
	StateIdle:          "Idle",
	StateRunning:       "Working",
	StateApproval:      "Approval",
	StateError:         "Error",
	PermAsk:            "Supervised",
	PermAskDesc:        "Ask before commands and file changes.",
	PermWrite:          "Auto-accept edits",
	PermWriteDesc:      "Apply workspace edits, ask before other actions.",
	PermReadOnly:       "Read only",
	PermReadOnlyDesc:   "Inspect and analyze without modifying files.",
	HostFilterTitle:    "Filter host",
	ErrHostOffline:     "Host is disconnected. Reconnect before sending or approving.",
	ErrSessionBusy:     "Session is busy or waiting for approval.",
	ErrNotFound:        "Requested host, session, or approval was not found.",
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
	default:
		return err.Error()
	}
}
