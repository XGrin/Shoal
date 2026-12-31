package protocol

import "time"

const (
	MethodOrganizationRead                = "organization.readThrough"
	ErrCodeOrganizationConflict           = -32009
	EventReadThrough            EventKind = "organization.readThrough"
	EventSessionSummary         EventKind = "session.summary"
	MethodOrganizationGet                 = "organization.get"
	MethodOrganizationSet                 = "organization.set"
	EventOrganizationUpdated    EventKind = "organization.updated"
)

type SessionGroup struct {
	Name     string   `json:"name"`
	Sessions []string `json:"sessions"`
}

// Organization is scoped to one Engine. Device-local host aliases never travel on the wire.
type Organization struct {
	LastEdit         uint64               `json:"last_edit"`
	Agents           AgentPreferences     `json:"agents"`
	Revision         uint64               `json:"revision"`
	ArchiveAfterDays int                  `json:"archive_after_days"`
	Pinned           []string             `json:"pinned,omitempty"`
	Archived         []string             `json:"archived,omitempty"`
	Groups           []SessionGroup       `json:"groups,omitempty"`
	Snoozed          map[string]time.Time `json:"snoozed,omitempty"`
	Unarchived       map[string]time.Time `json:"unarchived,omitempty"`
	ReadThrough      map[string]int64     `json:"read_through,omitempty"`
}

type TitleModelChoice struct {
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
}

type AgentPreferences struct {
	DisabledProviders map[string]bool     `json:"disabled_providers,omitempty"`
	DisabledModels    map[string]bool     `json:"disabled_models,omitempty"`
	FavoriteModels    map[string]bool     `json:"favorite_models,omitempty"`
	CustomModels      map[string][]string `json:"custom_models,omitempty"`
	TitleModel        *TitleModelChoice   `json:"title_model,omitempty"`
}

type ReadUpdate struct {
	Revision uint64 `json:"revision"`
	ReadReceipt
}
type ReadReceipt struct {
	SessionID string `json:"session_id"`
	Seq       int64  `json:"seq"`
}
