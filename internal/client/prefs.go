package client

import (
	"bytes"
	"encoding/json"
	"errors"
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
	DeviceFirst  bool            `json:"deviceFirst"`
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
