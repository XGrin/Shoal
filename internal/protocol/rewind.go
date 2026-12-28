package protocol

const FeatureRewind = "session.rewind"
const EventHistoryChanged EventKind = "session.history_changed"

type RewindRequest struct {
	SessionID string `json:"session_id"`
	TurnID    string `json:"turn_id"`
	Action    string `json:"action"`
	Token     string `json:"token,omitempty"`
	Files     bool   `json:"files,omitempty"`
}
type Rewind struct {
	MayReuse bool           `json:"may_reuse,omitempty"`
	TurnID   string         `json:"turn_id"`
	Count    int            `json:"count"`
	Running  bool           `json:"running,omitempty"`
	Tasks    int            `json:"tasks,omitempty"`
	Token    string         `json:"token"`
	Files    []UndoFile     `json:"files,omitempty"`
	Reverted bool           `json:"reverted,omitempty"`
	Message  MessagePayload `json:"message"`
}
