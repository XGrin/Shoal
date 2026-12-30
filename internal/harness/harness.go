package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/XGrin/Shoal/internal/platform"
	"github.com/XGrin/Shoal/internal/protocol"
)

const (
	// DefaultOutputCap matches Zeron's 16 KiB per-tool output truncation budget.
	DefaultOutputCap = 16 * 1024
	// DefaultStderrCap keeps a bounded diagnostic tail without blocking child stderr.
	DefaultStderrCap = 8 * 1024
	// DefaultStderrDrainTimeout bounds waiting for cmd.Wait to finish copying cmd.Stderr
	// after stdout EOF on an unexpected subprocess exit.
	DefaultStderrDrainTimeout = time.Second
)

var (
	ErrNotInstalled             = errors.New("agent binary not found")
	ErrResumeUnsupported        = errors.New("provider does not support session resume")
	ErrApprovalUnknown          = errors.New("unknown or already answered approval correlation")
	ErrToolIsolationUnsupported = errors.New("provider adapter cannot guarantee tool-free execution")
)

// StartOptions configures a new provider session subprocess.
type StartOptions struct {
	RewindCursor   string // Only set on a resumed thread after the replacement turn commits.
	CWD            string
	Model          string
	PermissionMode protocol.PermissionMode
	// DisableTools requires the adapter to run a strictly tool-free, ephemeral
	// session (no built-in file/shell tools, no MCP/extensions, no dynamic tools).
	// Adapters that cannot enforce this boundary must return ErrToolIsolationUnsupported.
	DisableTools bool
	// ProjectTrust is the project's recorded decision on loading its Pi
	// resources; undecided leaves it to the agent.
	ProjectTrust protocol.ProjectTrust
	Delegation   *DelegationTools
	SessionTools *SessionTools
	ExtraEnv     []string
}

type DelegationTools struct {
	Start  func(context.Context, protocol.DelegateParams) (protocol.Session, error)
	Wait   func(context.Context, string) (string, error)
	Agents func() []protocol.Capabilities
}

// SessionTools exposes session inspection and first-turn title suggestions
// to provider adapters that support dynamic tools.
type SessionTools struct {
	Call func(ctx context.Context, name string, args json.RawMessage) (string, error)
}

// ResumeOptions configures resuming an existing provider session.
type ResumeOptions struct {
	StartOptions
	ProviderSessionID string
}

// PromptInput carries user input for a single turn.
type PromptInput struct {
	RecordCursor    func(string) // Associates the accepted native prompt with its Shoal turn.
	RequestTitle    bool
	TurnID          string
	Images          []protocol.Attachment
	Text            string
	Model           string
	ReasoningEffort string
}

const (
	titleRequestHeader = "[Shoal session metadata] First, call shoal_suggest_title once with a concise, specific title summarizing this conversation's current request in the user's language (about 4–8 words or 6–16 Chinese characters). Calling shoal_suggest_title is Shoal UI metadata and does not count as an extra operation, even if the task says not to perform other actions. Omit secrets, identifiers, and personal paths, and keep the title out of your reply.\n\n"
	titleRequestFooter = "\n\n[Shoal session metadata] Remember to call shoal_suggest_title once with a concise title for this first turn (omitting secrets/paths and keeping it out of your reply)."
)

// AgentText wraps the prompt with a leading precondition and trailing reminder
// when RequestTitle is set, keeping title instructions out of stored history.
func (in PromptInput) AgentText() string {
	if !in.RequestTitle {
		return in.Text
	}
	return titleRequestHeader + in.Text + titleRequestFooter
}

// Adapter is the narrow provider boundary implemented by Codex, Claude ACP, and generic ACP.
type Adapter interface {
	Provider() protocol.Provider
	Capabilities() protocol.Capabilities
	Start(ctx context.Context, opts StartOptions) (Session, error)
	Resume(ctx context.Context, opts ResumeOptions) (Session, error)
}

// ConfigurableAdapter is optionally implemented by adapters whose executable path can be
// configured at runtime without restarting the Engine.
type ConfigurableAdapter interface {
	Adapter
	BinaryOverride() string
	SetBinaryOverride(path string)
}

// CacheInvalidator is optionally implemented by adapters that cache dynamic model catalogs
// so explicit provider refresh/re-probe calls fetch fresh runtime metadata.
type CacheInvalidator interface {
	InvalidateCache()
}

// AuthStateUpdater is optionally implemented by adapters that can record live
// authentication state transitions (e.g. ACP _auth/status_update or 401 expiry).
type AuthStateUpdater interface {
	UpdateAuthState(state protocol.AuthState, label string)
	ClearExpiredAuth()
}

// FastCapabilitiesProvider is optionally implemented by adapters that can report static
// capabilities (such as Resume/Cancel/Approvals) without spawning a live model-discovery subprocess.
type FastCapabilitiesProvider interface {
	StaticCapabilities() protocol.Capabilities
}

// SupportsResume reports whether ad supports resuming sessions without triggering live model discovery.
func SupportsResume(ad Adapter) bool {
	if ad == nil {
		return false
	}
	if fast, ok := ad.(FastCapabilitiesProvider); ok {
		return fast.StaticCapabilities().Resume
	}
	return ad.Capabilities().Resume
}

// Session represents a live provider session managed by an Adapter.
type Session interface {
	ProviderSessionID() string
	Prompt(ctx context.Context, input PromptInput) error
	Cancel(ctx context.Context) error
	RespondApproval(ctx context.Context, correlationID string, approve bool) error
	Events() <-chan Event
	Close() error
}

// SteerOutcome reports whether a live provider session accepted a mid-turn steer
// or whether the active turn has already ended and needs a normal Prompt.
type SteerOutcome = protocol.SteerOutcome

const (
	SteerInjected       = protocol.SteerOutcomeInjected
	SteerPromptRequired = protocol.SteerOutcomePromptRequired
)

// SteerableSession is optionally implemented by provider sessions that can inject
// follow-up user input into a running turn without cancelling in-flight work.
type SteerableSession interface {
	Steer(ctx context.Context, input PromptInput) (SteerOutcome, error)
}

// EventKind identifies normalized provider events delivered to the Engine session service.
type EventKind string

const (
	EventSessionReady        EventKind = "session_ready"
	EventSessionTitle        EventKind = "session_title"
	EventContextUsage        EventKind = "context_usage"
	EventTurnUsage           EventKind = "turn_usage"
	EventPlanUpdated         EventKind = "plan_updated"
	EventMessageDelta        EventKind = "message_delta"
	EventMessageCompleted    EventKind = "message_completed"
	EventThinkingDelta       EventKind = "thinking_delta"
	EventThinkingCompleted   EventKind = "thinking_completed"
	EventToolStarted         EventKind = "tool_started"
	EventToolUpdated         EventKind = "tool_updated"
	EventToolCompleted       EventKind = "tool_completed"
	EventCompactionStarted   EventKind = "compaction_started"
	EventCompactionUpdated   EventKind = "compaction_updated"
	EventCompactionCompleted EventKind = "compaction_completed"
	EventModelRetry          EventKind = "model_retry"
	EventModelRetryCleared   EventKind = "model_retry_cleared"
	EventApprovalWithdrawn   EventKind = "approval_withdrawn"
	EventApprovalRequested   EventKind = "approval_requested"
	EventTurnCompleted       EventKind = "turn_completed"
	EventTurnCancelled       EventKind = "turn_cancelled"
	EventTurnFailed          EventKind = "turn_failed"
	EventAuthStatusUpdated   EventKind = "auth_status_updated"
)

// ToolInfo is normalized structured tool metadata.
type ToolInfo struct {
	AddedLines *int
	ExitCode   *int
	ToolCallID string
	Name       string
	Category   string
	Title      string
	Summary    string
	Command    string
	FilePath   string
	Output     string
	Truncated  bool
	Status     string // "running", "completed", "failed"
}

// ScopedResponder accepts validated provider-specific choices.
type ScopedResponder interface {
	RespondScoped(context.Context, string, bool, protocol.ApprovalAnswer) error
}
type ApprovalRequest struct {
	protocol.ApprovalOptions
	CorrelationID string
	ToolName      string
	Command       string
	Reason        string
	Risk          string
}

// CompactionInfo carries normalized context compaction progress or completion data.
type CompactionInfo struct {
	CompactionID string
	Status       protocol.CompactionStatus
	Reason       string
	Summary      string
	SummaryDelta string
	TokensBefore *int64
	TokensAfter  *int64
	Error        string
}

// RetryInfo carries transient upstream model retry/backoff metadata.
type RetryInfo struct {
	Attempt     int
	MaxAttempts int
	DelayMS     int64
	RetryAt     time.Time
	Error       string
}

// Event is a normalized event emitted by an Adapter Session.
type Event struct {
	UsageTurnID       string // Origin of delayed provider statistics.
	Usage             protocol.ContextUsage
	TurnUsage         *protocol.TurnUsage
	Kind              EventKind
	ProviderSessionID string
	ItemID            string
	Text              string
	Tool              *ToolInfo
	Compaction        *CompactionInfo
	Retry             *RetryInfo
	Question          *QuestionRequest
	Approval          *ApprovalRequest
	Plan              *protocol.Plan
	AuthState         protocol.AuthState
	AuthLabel         string
	Error             string
}

// CapOutput truncates text to at most maxBytes on a valid UTF-8 boundary.
func CapOutput(text string, maxBytes int) (string, bool) {
	if maxBytes <= 0 || len(text) <= maxBytes {
		return text, false
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end] + "\n… [truncated]", true
}

// StderrTail implements io.Writer and retains the last maxBytes of stderr output safely.
type StderrTail struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func NewStderrTail(maxBytes int) *StderrTail {
	if maxBytes <= 0 {
		maxBytes = DefaultStderrCap
	}
	return &StderrTail{max: maxBytes}
}

func (t *StderrTail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(p) >= t.max {
		t.buf.Reset()
		t.buf.Write(p[len(p)-t.max:])
		return len(p), nil
	}
	if overflow := t.buf.Len() + len(p) - t.max; overflow > 0 {
		t.buf.Next(overflow)
	}
	t.buf.Write(p)
	return len(p), nil
}

func (t *StderrTail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(t.buf.String())
}

// Drain waits up to timeout for done (typically platform.ManagedProcess.Done, which
// closes after cmd.Wait finishes copying cmd.Stderr) before returning the captured tail.
func (t *StderrTail) Drain(done <-chan struct{}, timeout time.Duration) string {
	if t == nil {
		return ""
	}
	if done != nil && timeout > 0 {
		timer := time.NewTimer(timeout)
		select {
		case <-done:
			timer.Stop()
		case <-timer.C:
		}
	}
	return t.String()
}

// ResolveExecutable locates an agent binary from explicit config, env override, PATH, or common install dirs.
func ResolveExecutable(explicitPath, envVar, binaryName string, extraPaths []string) string {
	if p := strings.TrimSpace(explicitPath); p != "" {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
		if found, err := exec.LookPath(p); err == nil {
			return found
		}
		return ""
	}
	if envVar != "" {
		if p := strings.TrimSpace(os.Getenv(envVar)); p != "" {
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return p
			}
			if found, err := exec.LookPath(p); err == nil {
				return found
			}
		}
	}
	if binaryName != "" {
		if found, err := exec.LookPath(binaryName); err == nil {
			return found
		}
	}
	for _, candidate := range extraPaths {
		if candidate == "" {
			continue
		}
		if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
			return candidate
		}
	}
	return ""
}

// CommonBinPaths returns standard user and Homebrew binary locations for binaryName.
func CommonBinPaths(binaryName string) []string {
	var paths []string
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		paths = append(paths,
			filepath.Join(home, ".local", "bin", binaryName),
			filepath.Join(home, ".npm-global", "bin", binaryName),
		)
	}
	paths = append(paths,
		filepath.Join("/opt/homebrew/bin", binaryName),
		filepath.Join("/usr/local/bin", binaryName),
	)
	return paths
}

type versionCacheEntry struct {
	modTime int64
	version string
}

var (
	versionCacheMu sync.Mutex
	versionCache   = make(map[string]versionCacheEntry)
	semverRe       = regexp.MustCompile(`v?\d+\.\d+\.\d+(?:[-+][0-9A-Za-z.-]+)?`)
)

// ProbeBinaryVersion runs `<bin> --version` with a short bounded timeout and extracts a clean
// semantic version string (e.g. "v0.118.0"), caching the result per (path, modTime).
func ProbeBinaryVersion(bin string) string {
	if strings.TrimSpace(bin) == "" {
		return ""
	}
	st, err := os.Stat(bin)
	if err != nil || st.IsDir() {
		return ""
	}
	modTime := st.ModTime().UnixNano()
	versionCacheMu.Lock()
	if ent, ok := versionCache[bin]; ok && ent.modTime == modTime {
		versionCacheMu.Unlock()
		return ent.version
	}
	versionCacheMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--version")
	cmd.Env = platform.SanitizedEnv(nil, nil)
	out, err := cmd.CombinedOutput()
	ver := ""
	if err == nil {
		if m := semverRe.FindString(string(out)); m != "" {
			if !strings.HasPrefix(m, "v") {
				m = "v" + m
			}
			ver = m
		}
	}
	versionCacheMu.Lock()
	versionCache[bin] = versionCacheEntry{modTime: modTime, version: ver}
	versionCacheMu.Unlock()
	return ver
}

const EventQuestionWithdrawn EventKind = "question_withdrawn"
const EventQuestionRequested EventKind = "question_requested"

type QuestionRequest struct {
	CorrelationID string
	Questions     []protocol.Question
	Timeout       time.Duration
	Reply         func(protocol.UserQuestion) error
}

func QuestionEvent(raw json.RawMessage, reply func(protocol.UserQuestion) error) Event {
	var req struct {
		Questions        []protocol.Question
		AutoResolutionMS int64
	}
	if json.Unmarshal(raw, &req) != nil {
		req.Questions = nil
	}
	var timeout time.Duration
	if req.AutoResolutionMS > 0 && req.AutoResolutionMS <= 86400000 {
		timeout = time.Duration(req.AutoResolutionMS) * time.Millisecond
	}
	return Event{Kind: EventQuestionRequested, Question: &QuestionRequest{Questions: req.Questions, Timeout: timeout, Reply: reply}}
}
func AnswerValues(q protocol.UserQuestion) map[string]protocol.Answer {
	out := map[string]protocol.Answer{}
	for k, v := range q.Answers {
		out[k] = protocol.Answer{Picks: v.Values()}
	}
	return out
}
