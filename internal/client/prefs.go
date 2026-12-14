package client

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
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

// AgentPrefs persists user enable/disable toggles for Agents and individual models,
// favorite models, plus optional custom model IDs added in Settings -> Agent.
type AgentPrefs struct {
	DisabledProviders map[string]bool     `json:"disabled_providers,omitempty"`
	DisabledModels    map[string]bool     `json:"disabled_models,omitempty"`
	FavoriteModels    map[string]bool     `json:"favorite_models,omitempty"`
	CustomModels      map[string][]string `json:"custom_models,omitempty"`
}

// DefaultAgentPrefs returns an initialized empty AgentPrefs (all installed Agents & models enabled).
func DefaultAgentPrefs() AgentPrefs {
	return AgentPrefs{
		DisabledProviders: map[string]bool{},
		DisabledModels:    map[string]bool{},
		FavoriteModels:    map[string]bool{},
		CustomModels:      map[string][]string{},
	}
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

type SidebarGroupKey struct {
	Host      string `json:"host"`
	Workspace string `json:"workspace"`
	Section   string `json:"section"`
}

type SidebarSection struct {
	Name     string       `json:"name"`
	Sessions []SessionKey `json:"sessions"`
}

type SidebarPrefs struct {
	Recent           bool                `json:"recent"`
	WorkingShelf     bool                `json:"workingShelf"`
	ArchiveAfterDays int                 `json:"archiveAfterDays"`
	ShowArchived     bool                `json:"showArchived"`
	ByTitle          bool                `json:"byTitle"`
	ByCreated        bool                `json:"byCreated"`
	SkipProject      bool                `json:"skipProject"`
	DeviceFirst      bool                `json:"deviceFirst"`
	HideDevice       bool                `json:"hideDevice"`
	HideProvider     bool                `json:"hideProvider"`
	HideProject      bool                `json:"hideProject"`
	HideActive       bool                `json:"hideActive"`
	HideBranch       bool                `json:"hideBranch"`
	HideLocation     bool                `json:"hideLocation"`
	Expanded         bool                `json:"expanded"`
	ShowEmpty        bool                `json:"showEmpty"`
	ShowFilter       bool                `json:"showFilter"`
	Filter           SidebarGroupKey     `json:"filter"`
	Sections         []SidebarSection    `json:"sections"`
	Snoozed          []SidebarSnooze     `json:"snoozed"`
	Unarchived       []SidebarUnarchived `json:"unarchived,omitempty"`
	OpenShelves      []string            `json:"openShelves"`
	Folded           []SidebarGroupKey   `json:"folded"`
	Pinned           []SessionKey        `json:"pinned"`
	Archived         []SessionKey        `json:"archived"`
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
	if v.ArchiveAfterDays < 0 {
		v.ArchiveAfterDays = 0
	} else if v.ArchiveAfterDays > 3650 {
		v.ArchiveAfterDays = 3650
	}
	// Earlier sidebar builds encoded open drawers inside folded project keys.
	groups := v.Folded[:0]
	for _, k := range v.Folded {
		if k.Host == "" && (k.Section == "sleep" || k.Section == "archived") {
			v.OpenShelves = append(v.OpenShelves, k.Section)
		} else {
			groups = append(groups, k)
		}
	}
	v.Folded = groups
	*p = SidebarPrefs(v)
	return nil
}

type prefsFile struct {
	Sidebar           *SidebarPrefs       `json:"sidebar,omitempty"`
	LastSession       *SessionKey         `json:"last_session,omitempty"`
	AutoStartOnLaunch *bool               `json:"auto_start_on_launch,omitempty"`
	StopOnExit        *bool               `json:"stop_on_exit,omitempty"`
	EnterToSend       *bool               `json:"enter_to_send,omitempty"`
	DisabledProviders map[string]bool     `json:"disabled_providers,omitempty"`
	DisabledModels    map[string]bool     `json:"disabled_models,omitempty"`
	FavoriteModels    map[string]bool     `json:"favorite_models,omitempty"`
	CustomModels      map[string][]string `json:"custom_models,omitempty"`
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
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(pf, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	var renameErr error
	for attempt := 0; attempt < 10; attempt++ {
		renameErr = os.Rename(tmp, s.path)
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

// LoadAgentPrefs returns persisted AgentPrefs, falling back to empty defaults.
func (s *PrefsStore) LoadAgentPrefs() AgentPrefs {
	def := DefaultAgentPrefs()
	if s == nil || s.path == "" {
		return def
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pf, err := s.readFileLocked()
	if err != nil {
		return def
	}
	return AgentPrefs{
		DisabledProviders: pf.DisabledProviders,
		DisabledModels:    pf.DisabledModels,
		FavoriteModels:    pf.FavoriteModels,
		CustomModels:      pf.CustomModels,
	}.Clone()
}

// SaveAgentPrefs atomically persists AgentPrefs while preserving LocalEnginePrefs.
func (s *PrefsStore) SaveAgentPrefs(p AgentPrefs) error {
	if s == nil || s.path == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pf, err := s.readFileLocked()
	if err != nil {
		return err
	}
	cp := p.Clone()
	pf.DisabledProviders = cp.DisabledProviders
	pf.DisabledModels = cp.DisabledModels
	pf.FavoriteModels = cp.FavoriteModels
	pf.CustomModels = cp.CustomModels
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
