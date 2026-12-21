package protocol

// An Engine-hosted terminal is a PTY on the Engine's host, driven over the RPC connection a
// client already has. The client opens one for a conversation, sends input and resizes it;
// output and the exit are notifications on the same connection. They are transient: they never
// enter the session journal, so they carry no seq and are not stored. A terminal outlives the
// connection that opened it, for the Engine's idle timeout, so a client that reconnects
// reattaches to it; once the timeout passed, the terminal is gone and opening starts a new one.
const (
	MethodTerminalOpen   = "terminal.open"
	MethodTerminalInput  = "terminal.input"
	MethodTerminalResize = "terminal.resize"
	MethodTerminalClose  = "terminal.close"

	// Server-to-client notifications about a terminal the connection opened or reattached to.
	MethodTerminalOutput = "terminal.output"
	MethodTerminalExited = "terminal.exited"
)

// ErrCodeTerminalBusy reports a terminal.open that would reattach a terminal another
// connection is attached to. A terminal has at most one attached connection.
const ErrCodeTerminalBusy = -32010

// ErrCodeTerminalLimit reports a terminal.open past the shells the Engine hosts for the
// device, or for every device together. ErrCodeTerminalInput reports terminal.input that
// arrived while the terminal's shell had more input waiting than the Engine holds for it;
// the shell reads what it has first.
const (
	ErrCodeTerminalLimit = -32011
	ErrCodeTerminalInput = -32012
)

// TerminalOpenParams opens a terminal on the Engine host. With TerminalID empty the Engine
// starts a shell in CWD, or in the conversation's directory when CWD is empty, and the
// conversation's project root when the conversation has no directory of its own. CWD is
// any existing directory on the Engine host. With TerminalID set, the calling connection
// reattaches to the terminal it opened earlier and the other fields are ignored.
type TerminalOpenParams struct {
	Cols       uint16 `json:"cols,omitempty"`
	CWD        string `json:"cwd,omitempty"`
	Rows       uint16 `json:"rows,omitempty"`
	SessionID  string `json:"session_id,omitempty"`
	TerminalID string `json:"terminal_id,omitempty"`
}

// TerminalOpenResult identifies the terminal and the size it was started with, so a client
// that reattaches lays its screen out at the size the shell already has.
type TerminalOpenResult struct {
	Cols       uint16 `json:"cols"`
	Rows       uint16 `json:"rows"`
	TerminalID string `json:"terminal_id"`
}

// TerminalInputParams forwards keystrokes to a terminal. Data is base64 on the wire.
type TerminalInputParams struct {
	Data       []byte `json:"data"`
	TerminalID string `json:"terminal_id"`
}

type TerminalResizeParams struct {
	Cols       uint16 `json:"cols"`
	Rows       uint16 `json:"rows"`
	TerminalID string `json:"terminal_id"`
}

type TerminalCloseParams struct {
	TerminalID string `json:"terminal_id"`
}

// TerminalNotification is a terminal.output or terminal.exited notification.
type TerminalNotification interface {
	TerminalID() string
	isTerminalNotification()
}

// TerminalOutput is one chunk of what the terminal wrote, base64 on the wire.
type TerminalOutput struct {
	Data []byte `json:"data"`
	ID   string `json:"terminal_id"`
}

func (n TerminalOutput) TerminalID() string    { return n.ID }
func (TerminalOutput) isTerminalNotification() {}

// TerminalExited reports that the terminal's shell has exited, after its last output.
type TerminalExited struct {
	ExitCode int    `json:"exit_code"`
	ID       string `json:"terminal_id"`
}

func (n TerminalExited) TerminalID() string    { return n.ID }
func (TerminalExited) isTerminalNotification() {}
