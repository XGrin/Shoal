package client

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

// LocalEnginePrefs controls whether the desktop client automatically starts the bundled local
// shoald Engine on launch and whether it stops the local Engine when the client exits.
type LocalEnginePrefs struct {
	AutoStartOnLaunch bool `json:"auto_start_on_launch"`
	StopOnExit        bool `json:"stop_on_exit"`
}

// InputPrefs controls composer keyboard submission behavior.
type InputPrefs struct {
	EnterToSend bool `json:"enter_to_send"`
}

// DefaultInputPrefs enables Enter to send (with Cmd/Ctrl+Enter inserting a newline) by default.
func DefaultInputPrefs() InputPrefs {
	return InputPrefs{
		EnterToSend: true,
	}
}

// SplitAxis identifies the direction of a desktop split-pane branch.
type SplitAxis string

const (
	SplitRow SplitAxis = "row" // horizontal side-by-side (left | right)
	SplitCol SplitAxis = "col" // vertical stacked (top / bottom)
)

// MaxSplitPanes caps the number of simultaneous desktop split panes.
const MaxSplitPanes = 9

// SplitNode represents a node in the recursive desktop split-pane tree.
// A leaf node has Axis == "" and optional Session; a branch node has Axis ("row" or "col"),
// Ratio in (0, 1), and non-nil First/Second children.
type SplitNode struct {
	ID      string      `json:"id,omitempty"`
	Axis    SplitAxis   `json:"axis,omitempty"`
	Ratio   float32     `json:"ratio,omitempty"`
	First   *SplitNode  `json:"first,omitempty"`
	Second  *SplitNode  `json:"second,omitempty"`
	Session *SessionKey `json:"session,omitempty"`
}

// Clone returns a deep copy of the split node subtree.
func (n *SplitNode) Clone() *SplitNode {
	if n == nil {
		return nil
	}
	cp := *n
	if n.Session != nil {
		k := *n.Session
		cp.Session = &k
	}
	if n.First != nil {
		cp.First = n.First.Clone()
	}
	if n.Second != nil {
		cp.Second = n.Second.Clone()
	}
	return &cp
}

// SplitLayoutState stores the persisted desktop split tree and focused leaf ID.
type SplitLayoutState struct {
	Root      *SplitNode `json:"root,omitempty"`
	FocusedID string     `json:"focused_id,omitempty"`
}

// Clone returns a deep copy of the split layout state.
func (s *SplitLayoutState) Clone() *SplitLayoutState {
	if s == nil {
		return nil
	}
	return &SplitLayoutState{
		Root:      s.Root.Clone(),
		FocusedID: s.FocusedID,
	}
}

func normalizeSplitNode(n *SplitNode, leaves *int) *SplitNode {
	if n == nil {
		return nil
	}
	if n.Axis == SplitRow || n.Axis == SplitCol {
		first := normalizeSplitNode(n.First, leaves)
		second := normalizeSplitNode(n.Second, leaves)
		if first == nil {
			return second
		}
		if second == nil {
			return first
		}
		ratio := n.Ratio
		if ratio < 0.1 || ratio > 0.9 {
			ratio = 0.5
		}
		return &SplitNode{
			ID:     strings.TrimSpace(n.ID),
			Axis:   n.Axis,
			Ratio:  ratio,
			First:  first,
			Second: second,
		}
	}
	if *leaves >= MaxSplitPanes {
		return nil
	}
	*leaves++
	var sess *SessionKey
	if n.Session != nil && n.Session.HostID != "" && n.Session.SessionID != "" {
		k := *n.Session
		sess = &k
	}
	return &SplitNode{
		ID:      strings.TrimSpace(n.ID),
		Session: sess,
	}
}

func splitNodeHasLeafID(n *SplitNode, id string) bool {
	if n == nil || id == "" {
		return false
	}
	if n.Axis == SplitRow || n.Axis == SplitCol {
		return splitNodeHasLeafID(n.First, id) || splitNodeHasLeafID(n.Second, id)
	}
	return n.ID == id
}

func firstSplitLeafID(n *SplitNode) string {
	if n == nil {
		return ""
	}
	if n.Axis == SplitRow || n.Axis == SplitCol {
		if id := firstSplitLeafID(n.First); id != "" {
			return id
		}
		return firstSplitLeafID(n.Second)
	}
	return n.ID
}

// Normalized returns a sanitized copy of the split layout state (max 9 leaves, clamped ratios).
func (s *SplitLayoutState) Normalized() *SplitLayoutState {
	if s == nil || s.Root == nil {
		return nil
	}
	leaves := 0
	root := normalizeSplitNode(s.Root, &leaves)
	if root == nil {
		return nil
	}
	focused := strings.TrimSpace(s.FocusedID)
	if !splitNodeHasLeafID(root, focused) {
		focused = firstSplitLeafID(root)
	}
	return &SplitLayoutState{
		Root:      root,
		FocusedID: focused,
	}
}

// AppPrefs holds persisted client preferences across appearance, startup/exit,
// conversation behavior, notifications, and developer tools (terminal & diff).
type AppPrefs struct {
	// Appearance & General
	Theme              string            `json:"theme,omitempty"`
	Language           string            `json:"language,omitempty"`
	Zoom               float32           `json:"zoom,omitempty"`
	TextSize           string            `json:"text_size,omitempty"`
	CodeSize           string            `json:"code_size,omitempty"`
	ReduceMotion       string            `json:"reduce_motion,omitempty"`
	AlwaysOnTop        bool              `json:"always_on_top,omitempty"`
	RestoreLastSession bool              `json:"restore_last_session"`
	RestoreSplitLayout bool              `json:"restore_split_layout"`
	SplitLayout        *SplitLayoutState `json:"split_layout,omitempty"`
	ConfirmQuit        bool              `json:"confirm_quit,omitempty"`
	PreventSleep       string            `json:"prevent_sleep,omitempty"`

	// Conversation & Composer
	RunningSend              string            `json:"running_send,omitempty"`
	RestoreOnCancel          bool              `json:"restore_on_cancel,omitempty"`
	AutoLinkGitHubCompletion bool              `json:"auto_link_github_completion"`
	ConversationWidth        string            `json:"conversation_width,omitempty"`
	WrapCodeBlocks           bool              `json:"wrap_code_blocks"`
	ThinkingDefault          string            `json:"thinking_default,omitempty"`
	AutoExpandTools          string            `json:"auto_expand_tools,omitempty"`
	AutoCollapseSteps        bool              `json:"auto_collapse_steps"`
	DefaultAgent             string            `json:"default_agent,omitempty"`
	DefaultPermission        string            `json:"default_permission,omitempty"`
	DefaultWorkspace         string            `json:"default_workspace,omitempty"`
	LastWorkspaceModes       map[string]string `json:"last_workspace_modes,omitempty"`
	AllowedLinkHosts         []string          `json:"allowed_link_hosts,omitempty"`

	// Notifications
	NotifyTiming       string `json:"notify_timing,omitempty"`
	NotifyApproval     bool   `json:"notify_approval"`
	NotifyTurnFinished bool   `json:"notify_turn_finished"`
	NotifyError        bool   `json:"notify_error"`
	NotifySound        bool   `json:"notify_sound"`
	NotifyDockBadge    bool   `json:"notify_dock_badge"`

	// Developer tools (Terminal & Diff)
	TerminalFontFamily string  `json:"terminal_font_family,omitempty"`
	TerminalFontSize   float32 `json:"terminal_font_size,omitempty"`
	TerminalCopySelect bool    `json:"terminal_copy_select"`
	TerminalOptionAlt  bool    `json:"terminal_option_alt"`
	DefaultDiffLayout  string  `json:"default_diff_layout,omitempty"`
	DiffWrapLines      bool    `json:"diff_wrap_lines"`

	// Shortcuts: action ID -> canonical key combo string (e.g. "cmd+k", "cmd+shift+n").
	Keybindings map[string]string `json:"keybindings,omitempty"`
}

// DefaultAppPrefs returns Shoal's default client preferences.
func DefaultAppPrefs() AppPrefs {
	return AppPrefs{
		Theme:              "system",
		Language:           "zh",
		Zoom:               1.0,
		TextSize:           "default",
		CodeSize:           "default",
		ReduceMotion:       "system",
		AlwaysOnTop:        false,
		RestoreLastSession: true,
		RestoreSplitLayout: true,
		ConfirmQuit:        false,
		PreventSleep:       "off",

		RunningSend:              "queue",
		RestoreOnCancel:          false,
		AutoLinkGitHubCompletion: true,
		ConversationWidth:        "standard",
		WrapCodeBlocks:           true,
		ThinkingDefault:          "collapsed",
		AutoExpandTools:          "none",
		AutoCollapseSteps:        true,
		DefaultAgent:             "",
		DefaultPermission:        string(PermAsk),
		DefaultWorkspace:         "local",

		NotifyTiming:       "background",
		NotifyApproval:     true,
		NotifyTurnFinished: true,
		NotifyError:        true,
		NotifySound:        true,
		NotifyDockBadge:    true,

		TerminalFontFamily: "",
		TerminalFontSize:   13,
		TerminalCopySelect: true,
		TerminalOptionAlt:  true,
		DefaultDiffLayout:  "unified",
		DiffWrapLines:      false,
	}
}

func (p *AppPrefs) UnmarshalJSON(data []byte) error {
	type raw AppPrefs
	v := raw(DefaultAppPrefs())
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*p = AppPrefs(v).Normalized()
	return nil
}

// Clone returns a deep copy safe for immutable signal updates.
func (p AppPrefs) Clone() AppPrefs {
	if len(p.LastWorkspaceModes) > 0 {
		cp := make(map[string]string, len(p.LastWorkspaceModes))
		for k, v := range p.LastWorkspaceModes {
			cp[k] = v
		}
		p.LastWorkspaceModes = cp
	}
	if len(p.AllowedLinkHosts) > 0 {
		p.AllowedLinkHosts = slices.Clone(p.AllowedLinkHosts)
	}
	if p.SplitLayout != nil {
		p.SplitLayout = p.SplitLayout.Clone()
	}
	if len(p.Keybindings) > 0 {
		cp := make(map[string]string, len(p.Keybindings))
		for k, v := range p.Keybindings {
			cp[k] = v
		}
		p.Keybindings = cp
	}
	return p
}

// KeybindingKeyTokens lists all key tokens accepted by NormalizeKeybinding.
var KeybindingKeyTokens = []string{
	"a", "b", "c", "d", "e", "f", "g",
	"h", "i", "j", "k", "l", "m", "n",
	"o", "p", "q", "r", "s", "t", "u",
	"v", "w", "x", "y", "z",
	"0", "1", "2", "3", "4",
	"5", "6", "7", "8", "9",
	"f1", "f2", "f3", "f4", "f5", "f6",
	"f7", "f8", "f9", "f10", "f11", "f12",
	"minus", "equal", "comma", "period", "slash",
	"semicolon", "quote", "bracketleft", "bracketright",
	"backslash", "backquote",
	"enter", "backspace", "tab", "space",
	"delete", "insert", "home", "end",
	"pageup", "pagedown", "left", "right", "up", "down",
}

var validKeybindingKeys = func() map[string]bool {
	m := make(map[string]bool, len(KeybindingKeyTokens))
	for _, tok := range KeybindingKeyTokens {
		m[tok] = true
	}
	return m
}()

func isFunctionKeyToken(k string) bool {
	if len(k) < 2 || k[0] != 'f' {
		return false
	}
	switch k {
	case "f1", "f2", "f3", "f4", "f5", "f6", "f7", "f8", "f9", "f10", "f11", "f12":
		return true
	default:
		return false
	}
}

// NormalizeKeybinding validates and canonicalizes a persisted shortcut combo
// string (e.g. "Shift+Cmd+N" -> "cmd+shift+n"). A valid binding must contain
// a recognized key token and at least one primary modifier (cmd/ctrl/alt/super)
// unless it is a function key (f1..f12).
func NormalizeKeybinding(raw string) (string, bool) {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return "", false
	}
	parts := strings.Split(s, "+")
	var hasCmd, hasCtrl, hasAlt, hasShift, hasSuper bool
	var key string
	for _, part := range parts {
		tok := strings.TrimSpace(part)
		if tok == "" {
			return "", false
		}
		switch tok {
		case "cmd", "mod":
			hasCmd = true
		case "ctrl", "control":
			hasCtrl = true
		case "alt", "option":
			hasAlt = true
		case "shift":
			hasShift = true
		case "super", "meta":
			hasSuper = true
		default:
			if key != "" || !validKeybindingKeys[tok] {
				return "", false
			}
			key = tok
		}
	}
	if key == "" {
		return "", false
	}
	hasPrimary := hasCmd || hasCtrl || hasAlt || hasSuper
	if !hasPrimary && !isFunctionKeyToken(key) {
		return "", false
	}
	out := make([]string, 0, 6)
	if hasCmd {
		out = append(out, "cmd")
	}
	if hasCtrl {
		out = append(out, "ctrl")
	}
	if hasAlt {
		out = append(out, "alt")
	}
	if hasShift {
		out = append(out, "shift")
	}
	if hasSuper {
		out = append(out, "super")
	}
	out = append(out, key)
	return strings.Join(out, "+"), true
}

// NormalizeLinkHost returns the canonical host key used for AllowedLinkHosts.
// Default ports (80 for http, 443 for https) are omitted; non-default ports are preserved.
func NormalizeLinkHost(u *url.URL) string {
	if u == nil {
		return ""
	}
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(u.Hostname())), ".")
	if host == "" {
		return ""
	}
	port := u.Port()
	if port != "" && !(strings.EqualFold(u.Scheme, "http") && port == "80") && !(strings.EqualFold(u.Scheme, "https") && port == "443") {
		return net.JoinHostPort(host, port)
	}
	return host
}

func normalizeAllowedLinkHostEntry(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 255 || strings.ContainsAny(s, " \t\r\n/?#@\\") {
		return ""
	}
	if strings.Contains(s, ":") {
		if h, p, err := net.SplitHostPort(s); err == nil {
			h = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".")
			if h == "" || p == "" {
				return ""
			}
			return net.JoinHostPort(h, p)
		}
		s = strings.ToLower(strings.Trim(s, "[]"))
		if net.ParseIP(s) == nil {
			return ""
		}
		return s
	}
	return strings.TrimSuffix(strings.ToLower(s), ".")
}

// Normalized sanitizes enum and numeric bounds while keeping valid user values.
func (p AppPrefs) Normalized() AppPrefs {
	switch p.Theme {
	case "system", "light", "dark":
	default:
		p.Theme = "system"
	}
	switch p.Language {
	case "zh", "en":
	default:
		p.Language = "zh"
	}
	switch p.Zoom {
	case 0.8, 0.9, 1.0, 1.1, 1.25, 1.5:
	default:
		p.Zoom = 1.0
	}
	switch p.TextSize {
	case "small", "default", "large":
	default:
		p.TextSize = "default"
	}
	switch p.CodeSize {
	case "small", "default", "large":
	default:
		p.CodeSize = "default"
	}
	switch p.ReduceMotion {
	case "system", "always":
	default:
		p.ReduceMotion = "system"
	}
	switch p.PreventSleep {
	case "off", "running", "always":
	default:
		p.PreventSleep = "off"
	}
	switch p.RunningSend {
	case "queue", "steer":
	default:
		p.RunningSend = "queue"
	}
	switch p.ConversationWidth {
	case "standard", "wide":
	default:
		p.ConversationWidth = "standard"
	}
	switch p.ThinkingDefault {
	case "collapsed", "expanded":
	default:
		p.ThinkingDefault = "collapsed"
	}
	switch p.AutoExpandTools {
	case "none", "failed", "all":
	default:
		p.AutoExpandTools = "none"
	}
	switch p.DefaultAgent {
	case "", string(ProviderCodex), string(ProviderPi), string(ProviderClaude):
	default:
		p.DefaultAgent = ""
	}
	switch PermissionMode(p.DefaultPermission) {
	case PermAsk, PermWorkspaceWrite, PermAuto, PermFullAccess:
	default:
		p.DefaultPermission = string(PermAsk)
	}
	switch p.DefaultWorkspace {
	case "local", "worktree", "remember":
	default:
		p.DefaultWorkspace = "local"
	}
	switch p.NotifyTiming {
	case "background", "always", "off":
	default:
		p.NotifyTiming = "background"
	}
	p.TerminalFontFamily = strings.TrimSpace(p.TerminalFontFamily)
	if len(p.TerminalFontFamily) > 100 {
		p.TerminalFontFamily = p.TerminalFontFamily[:100]
	}
	if p.TerminalFontSize < 11 || p.TerminalFontSize > 18 {
		p.TerminalFontSize = 13
	}
	switch p.DefaultDiffLayout {
	case "unified", "split":
	default:
		p.DefaultDiffLayout = "unified"
	}
	if len(p.AllowedLinkHosts) > 0 {
		hosts := make([]string, 0, len(p.AllowedLinkHosts))
		for _, raw := range p.AllowedLinkHosts {
			if h := normalizeAllowedLinkHostEntry(raw); h != "" {
				hosts = append(hosts, h)
			}
		}
		if len(hosts) == 0 {
			p.AllowedLinkHosts = nil
		} else {
			slices.Sort(hosts)
			p.AllowedLinkHosts = slices.Compact(hosts)
		}
	} else {
		p.AllowedLinkHosts = nil
	}
	p.SplitLayout = p.SplitLayout.Normalized()
	if len(p.Keybindings) > 0 {
		ids := make([]string, 0, len(p.Keybindings))
		for id := range p.Keybindings {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		cleaned := make(map[string]string, len(p.Keybindings))
		seenCombos := make(map[string]bool, len(p.Keybindings))
		for _, rawID := range ids {
			id := strings.TrimSpace(rawID)
			if id == "" {
				continue
			}
			if _, exists := cleaned[id]; exists {
				continue
			}
			combo, ok := NormalizeKeybinding(p.Keybindings[rawID])
			if !ok || seenCombos[combo] {
				continue
			}
			seenCombos[combo] = true
			cleaned[id] = combo
		}
		if len(cleaned) == 0 {
			p.Keybindings = nil
		} else {
			p.Keybindings = cleaned
		}
	} else {
		p.Keybindings = nil
	}
	return p
}

// AgentPrefs holds user enable/disable toggles for Agents and individual models,
// favorite models, plus optional custom model IDs added in Settings -> Agent.
type AgentPrefs protocol.AgentPreferences

// DefaultAgentPrefs returns an initialized empty AgentPrefs (all installed Agents & models enabled).
func DefaultAgentPrefs() AgentPrefs {
	return AgentPrefs{
		DisabledProviders: map[string]bool{},
		DisabledModels:    map[string]bool{},
		FavoriteModels:    map[string]bool{},
		CustomModels:      map[string][]string{},
	}
}

func (prefs AgentPrefs) ModelsFor(cap ProviderCapability) protocol.ModelCatalog {
	seen := make(map[string]bool)
	var out []ModelInfo
	for _, m := range cap.ModelCatalog {
		if m.ID != "" && !seen[m.ID] {
			seen[m.ID] = true
			if m.DisplayName == "" {
				m.DisplayName = m.ID
			}
			out = append(out, m)
		}
	}
	for _, id := range prefs.CustomModels[string(cap.Provider)] {
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, ModelInfo{ID: id, DisplayName: id})
		}
	}
	return out
}

func (prefs AgentPrefs) EnabledModels(cap ProviderCapability) protocol.ModelCatalog {
	return slices.DeleteFunc(prefs.ModelsFor(cap), func(m ModelInfo) bool { return !prefs.IsModelEnabled(cap.Provider, m.ID) })
}

// ModelPrefKey builds the stable composite key "<provider>:<model>" used in DisabledModels.
func ModelPrefKey(prov Provider, model string) string {
	return string(prov) + ":" + strings.TrimSpace(model)
}

// IsProviderEnabled reports whether prov is enabled (default true unless explicitly disabled).
func (p AgentPrefs) IsProviderEnabled(prov Provider) bool {
	if p.DisabledProviders == nil {
		return true
	}
	return !p.DisabledProviders[string(prov)]
}

// IsModelEnabled reports whether model under prov is enabled (default true unless explicitly disabled).
func (p AgentPrefs) IsModelEnabled(prov Provider, model string) bool {
	if p.DisabledModels == nil {
		return true
	}
	return !p.DisabledModels[ModelPrefKey(prov, model)]
}

// IsModelFavorite reports whether model under prov is starred in the model picker.
func (p AgentPrefs) IsModelFavorite(prov Provider, model string) bool {
	if p.FavoriteModels == nil {
		return false
	}
	return p.FavoriteModels[ModelPrefKey(prov, model)]
}

// TitleModelChoice returns the host's configured title-generation (Provider, Model)
// pair, or ("", "") when set to Auto.
func (p AgentPrefs) TitleModelChoice() (Provider, string) {
	if p.TitleModel == nil {
		return "", ""
	}
	prov := Provider(strings.TrimSpace(p.TitleModel.Provider))
	mdl := strings.TrimSpace(p.TitleModel.Model)
	if prov == "" || mdl == "" {
		return "", ""
	}
	return prov, mdl
}

// Clone returns a deep copy safe for immutable signal updates.
func (p AgentPrefs) Clone() AgentPrefs {
	out := DefaultAgentPrefs()
	for k, v := range p.DisabledProviders {
		if v {
			out.DisabledProviders[k] = true
		}
	}
	for k, v := range p.DisabledModels {
		if v {
			out.DisabledModels[k] = true
		}
	}
	for k, v := range p.FavoriteModels {
		if v {
			out.FavoriteModels[k] = true
		}
	}
	for k, list := range p.CustomModels {
		if len(list) > 0 {
			cp := make([]string, len(list))
			copy(cp, list)
			out.CustomModels[k] = cp
		}
	}
	if prov, mdl := p.TitleModelChoice(); prov != "" && mdl != "" {
		out.TitleModel = &protocol.TitleModelChoice{Provider: string(prov), Model: mdl}
	}
	return out
}

// DefaultLocalEnginePrefs returns the default desktop lifecycle policy: start with client and stop on exit.
func DefaultLocalEnginePrefs() LocalEnginePrefs {
	return LocalEnginePrefs{
		AutoStartOnLaunch: true,
		StopOnExit:        true,
	}
}

type SidebarSnooze struct {
	Key   SessionKey `json:"key"`
	Until time.Time  `json:"until"`
}

type SidebarUnarchived struct {
	Key SessionKey `json:"key"`
	At  time.Time  `json:"at"`
}

type SidebarRead struct {
	Key SessionKey `json:"key"`
	At  time.Time  `json:"at"`
}

type SidebarGroupKey struct {
	Host      string `json:"host"`
	Workspace string `json:"workspace"`
	Section   string `json:"section"`
}

type SidebarSection struct {
	Host     string       `json:"host,omitempty"`
	Name     string       `json:"name"`
	Sessions []SessionKey `json:"sessions"`
}

type SidebarPrefs struct {
	Recent       bool `json:"recent"`
	WorkingShelf bool `json:"workingShelf"`

	ShowArchived bool            `json:"showArchived"`
	ByTitle      bool            `json:"byTitle"`
	ByCreated    bool            `json:"byCreated"`
	SkipProject  bool            `json:"skipProject"`
	ProjectFirst bool            `json:"projectFirst"`
	HideDevice   bool            `json:"hideDevice"`
	HideProvider bool            `json:"hideProvider"`
	HideProject  bool            `json:"hideProject"`
	HideActive   bool            `json:"hideActive"`
	HideBranch   bool            `json:"hideBranch"`
	HideLocation bool            `json:"hideLocation"`
	Expanded     bool            `json:"expanded"`
	ShowEmpty    bool            `json:"showEmpty"`
	ShowFilter   bool            `json:"showFilter"`
	Filter       SidebarGroupKey `json:"filter"`

	OpenShelves []string          `json:"openShelves"`
	Folded      []SidebarGroupKey `json:"folded"`
	ReadAt      []SidebarRead     `json:"readAt,omitempty"`
	Unread      []SessionKey      `json:"unread,omitempty"`

	// Projected from each Engine. Only device settings are persisted here.
	ArchiveAfterDays int                 `json:"-"`
	Sections         []SidebarSection    `json:"-"`
	Snoozed          []SidebarSnooze     `json:"-"`
	Unarchived       []SidebarUnarchived `json:"-"`
	Pinned           []SessionKey        `json:"-"`
	Archived         []SessionKey        `json:"-"`
}

func DefaultSidebarPrefs() SidebarPrefs {
	return SidebarPrefs{
		Recent:       true,
		WorkingShelf: true,
		ShowArchived: true,
	}
}

func (p *SidebarPrefs) UnmarshalJSON(data []byte) error {
	type raw SidebarPrefs
	v := raw(DefaultSidebarPrefs())
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*p = SidebarPrefs(v)
	return nil
}

type prefsFile struct {
	App               *AppPrefs     `json:"app,omitempty"`
	Sidebar           *SidebarPrefs `json:"sidebar,omitempty"`
	LastSession       *SessionKey   `json:"last_session,omitempty"`
	AutoStartOnLaunch *bool         `json:"auto_start_on_launch,omitempty"`
	StopOnExit        *bool         `json:"stop_on_exit,omitempty"`
	EnterToSend       *bool         `json:"enter_to_send,omitempty"`
}

// PrefsStore persists non-secret client preferences to <dir>/prefs.json with atomic rename.
type PrefsStore struct {
	mu   sync.Mutex
	path string
}

// NewPrefsStore creates a PrefsStore backed by <dir>/prefs.json.
func NewPrefsStore(dir string) *PrefsStore {
	p := ""
	if dir != "" {
		p = filepath.Join(dir, "prefs.json")
	}
	return &PrefsStore{path: p}
}

func (s *PrefsStore) readFileLocked() (prefsFile, error) {
	var pf prefsFile
	if s == nil || s.path == "" {
		return pf, nil
	}
	b, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return pf, nil
		}
		return pf, err
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return pf, nil
	}
	if err := json.Unmarshal(b, &pf); err != nil {
		return pf, err
	}
	return pf, nil
}

func (s *PrefsStore) writeFileLocked(pf prefsFile) error {
	if s == nil || s.path == "" {
		return nil
	}
	return writeLocalJSON(s.path, pf)
}

func writeLocalJSON(path string, value any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	var renameErr error
	for attempt := 0; attempt < 10; attempt++ {
		renameErr = os.Rename(tmp, path)
		if renameErr == nil {
			return nil
		}
		time.Sleep(25 * time.Millisecond)
	}
	_ = os.Remove(tmp)
	return renameErr
}

// Load returns persisted LocalEnginePrefs, falling back to defaults if the file does not exist.
func (s *PrefsStore) Load() LocalEnginePrefs {
	def := DefaultLocalEnginePrefs()
	if s == nil || s.path == "" {
		return def
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pf, err := s.readFileLocked()
	if err != nil {
		return def
	}
	if pf.AutoStartOnLaunch != nil {
		def.AutoStartOnLaunch = *pf.AutoStartOnLaunch
	}
	if pf.StopOnExit != nil {
		def.StopOnExit = *pf.StopOnExit
	}
	return def
}

// Save atomically persists LocalEnginePrefs while preserving other preference sections.
func (s *PrefsStore) Save(p LocalEnginePrefs) error {
	if s == nil || s.path == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pf, err := s.readFileLocked()
	if err != nil {
		return err
	}
	autoStart := p.AutoStartOnLaunch
	stopOnExit := p.StopOnExit
	pf.AutoStartOnLaunch = &autoStart
	pf.StopOnExit = &stopOnExit
	return s.writeFileLocked(pf)
}

// LoadInputPrefs returns persisted composer input preferences, defaulting to EnterToSend=true.
func (s *PrefsStore) LoadInputPrefs() InputPrefs {
	def := DefaultInputPrefs()
	if s == nil || s.path == "" {
		return def
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pf, err := s.readFileLocked()
	if err != nil {
		return def
	}
	if pf.EnterToSend != nil {
		def.EnterToSend = *pf.EnterToSend
	}
	return def
}

// SaveInputPrefs atomically persists composer input preferences while preserving other sections.
func (s *PrefsStore) SaveInputPrefs(p InputPrefs) error {
	if s == nil || s.path == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pf, err := s.readFileLocked()
	if err != nil {
		return err
	}
	v := p.EnterToSend
	pf.EnterToSend = &v
	return s.writeFileLocked(pf)
}

// LoadAppPrefs returns persisted client preferences, falling back to defaults when absent.
func (s *PrefsStore) LoadAppPrefs() AppPrefs {
	if s != nil && s.path != "" {
		s.mu.Lock()
		defer s.mu.Unlock()
		if pf, err := s.readFileLocked(); err == nil && pf.App != nil {
			return pf.App.Clone().Normalized()
		}
	}
	return DefaultAppPrefs()
}

// SaveAppPrefs atomically persists AppPrefs while preserving all other preference sections.
func (s *PrefsStore) SaveAppPrefs(p AppPrefs) error {
	if s == nil || s.path == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pf, err := s.readFileLocked()
	if err != nil {
		return err
	}
	cp := p.Clone().Normalized()
	pf.App = &cp
	return s.writeFileLocked(pf)
}

func (s *PrefsStore) LoadSidebar() SidebarPrefs {
	if s != nil && s.path != "" {
		s.mu.Lock()
		defer s.mu.Unlock()
		if pf, err := s.readFileLocked(); err == nil && pf.Sidebar != nil {
			return *pf.Sidebar
		}
	}
	return DefaultSidebarPrefs()
}

func (s *PrefsStore) SaveSidebar(p SidebarPrefs) error {
	if s == nil || s.path == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pf, err := s.readFileLocked()
	if err != nil {
		return err
	}
	pf.Sidebar = &p
	return s.writeFileLocked(pf)
}

// LoadLastSession returns the last opened SessionKey, or zero SessionKey if none was saved.
func (s *PrefsStore) LoadLastSession() SessionKey {
	if s == nil || s.path == "" {
		return SessionKey{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pf, err := s.readFileLocked()
	if err != nil || pf.LastSession == nil || pf.LastSession.HostID == "" || pf.LastSession.SessionID == "" {
		return SessionKey{}
	}
	return *pf.LastSession
}

// SaveLastSession atomically persists the last opened SessionKey while preserving other sections.
// Passing a key with an empty HostID or SessionID clears the persisted last session.
func (s *PrefsStore) SaveLastSession(key SessionKey) error {
	if s == nil || s.path == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pf, err := s.readFileLocked()
	if err != nil {
		return err
	}
	if key.HostID == "" || key.SessionID == "" {
		pf.LastSession = nil
	} else {
		k := key
		pf.LastSession = &k
	}
	return s.writeFileLocked(pf)
}
