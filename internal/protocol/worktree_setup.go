package protocol

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	MethodWorkspaceWorktreeSettingsGet = "workspace.worktree_settings.get"
	MethodWorkspaceWorktreeSettingsSet = "workspace.worktree_settings.set"
	MethodWorktreeSetupRetry           = "session.worktree_setup.retry"
	MethodWorktreeSetupSkip            = "session.worktree_setup.skip"

	// FeatureWorktreeSetup advertises per-project worktree settings, .worktreeinclude
	// file copying, setup command execution, and retry/skip RPC support.
	FeatureWorktreeSetup = "worktree.setup"

	// EventWorktreeSetupUpdated broadcasts worktree preparation progress, logs, and
	// terminal outcomes to all connected clients for a session.
	EventWorktreeSetupUpdated EventKind = "worktree.setup.updated"
)

// WorktreeDefaultMode overrides the global default workspace mode for a project.
type WorktreeDefaultMode string

const (
	WorktreeDefaultGlobal   WorktreeDefaultMode = ""
	WorktreeDefaultLocal    WorktreeDefaultMode = "local"
	WorktreeDefaultWorktree WorktreeDefaultMode = "worktree"
)

func (m WorktreeDefaultMode) Valid() bool {
	switch m {
	case WorktreeDefaultGlobal, WorktreeDefaultLocal, WorktreeDefaultWorktree:
		return true
	default:
		return false
	}
}

const (
	MaxWorktreeBranchTemplateLen = 128
	MaxWorktreeCopyFiles         = 200
	MaxWorktreeSetupCommands     = 50
	MaxWorktreeEntryLen          = 1024
	MaxWorktreeSetupOutputBytes  = 32 * 1024
)

// WorkspaceWorktreeSettings holds Engine-persisted per-project worktree defaults
// and preparation rules.
type WorkspaceWorktreeSettings struct {
	DefaultWorkspace WorktreeDefaultMode `json:"default_workspace,omitempty"`
	BranchTemplate   string              `json:"branch_template,omitempty"`
	CopyFiles        []string            `json:"copy_files,omitempty"`
	SetupCommands    []string            `json:"setup_commands,omitempty"`
	WaitForSetup     bool                `json:"wait_for_setup"`
}

// DefaultWorkspaceWorktreeSettings returns Shoal's safe defaults for a project.
func DefaultWorkspaceWorktreeSettings() WorkspaceWorktreeSettings {
	return WorkspaceWorktreeSettings{
		DefaultWorkspace: WorktreeDefaultGlobal,
		WaitForSetup:     true,
	}
}

// Normalize trims and bounds user-supplied per-project worktree settings.
func (s WorkspaceWorktreeSettings) Normalize() WorkspaceWorktreeSettings {
	if !s.DefaultWorkspace.Valid() {
		s.DefaultWorkspace = WorktreeDefaultGlobal
	}
	s.BranchTemplate = strings.TrimSpace(s.BranchTemplate)
	if len(s.BranchTemplate) > MaxWorktreeBranchTemplateLen {
		s.BranchTemplate = s.BranchTemplate[:MaxWorktreeBranchTemplateLen]
	}
	s.CopyFiles = normalizeWorktreeLines(s.CopyFiles, MaxWorktreeCopyFiles, true)
	s.SetupCommands = normalizeWorktreeLines(s.SetupCommands, MaxWorktreeSetupCommands, false)
	return s
}

func normalizeWorktreeLines(lines []string, maxCount int, dedup bool) []string {
	if len(lines) == 0 {
		return nil
	}
	out := make([]string, 0, min(len(lines), maxCount))
	seen := make(map[string]struct{}, len(lines))
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if len(line) > MaxWorktreeEntryLen {
			line = line[:MaxWorktreeEntryLen]
		}
		if dedup {
			if _, ok := seen[line]; ok {
				continue
			}
			seen[line] = struct{}{}
		}
		out = append(out, line)
		if len(out) >= maxCount {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// Equal reports whether two normalized WorkspaceWorktreeSettings are identical.
func (s WorkspaceWorktreeSettings) Equal(other WorkspaceWorktreeSettings) bool {
	return s.DefaultWorkspace == other.DefaultWorkspace &&
		s.BranchTemplate == other.BranchTemplate &&
		s.WaitForSetup == other.WaitForSetup &&
		slices.Equal(s.CopyFiles, other.CopyFiles) &&
		slices.Equal(s.SetupCommands, other.SetupCommands)
}

// Clone returns a deep copy of the settings.
func (s WorkspaceWorktreeSettings) Clone() WorkspaceWorktreeSettings {
	s.CopyFiles = slices.Clone(s.CopyFiles)
	s.SetupCommands = slices.Clone(s.SetupCommands)
	return s
}

type WorkspaceWorktreeSettingsGetParams struct {
	WorkspaceID string `json:"workspace_id"`
}

type WorkspaceWorktreeSettingsSetParams struct {
	WorkspaceID string                    `json:"workspace_id"`
	Settings    WorkspaceWorktreeSettings `json:"settings"`
}

type WorkspaceWorktreeSettingsResult struct {
	WorkspaceID        string                    `json:"workspace_id"`
	Settings           WorkspaceWorktreeSettings `json:"settings"`
	IncludeFilePresent bool                      `json:"include_file_present,omitempty"`
	IncludePatterns    []string                  `json:"include_patterns,omitempty"`
}

// WorktreeSetupStatus tracks the overall lifecycle of preparing a new worktree.
type WorktreeSetupStatus string

const (
	WorktreeSetupRunning WorktreeSetupStatus = "running"
	WorktreeSetupDone    WorktreeSetupStatus = "done"
	WorktreeSetupFailed  WorktreeSetupStatus = "failed"
	WorktreeSetupSkipped WorktreeSetupStatus = "skipped"
)

type WorktreeSetupStepKind string

const (
	WorktreeStepCreate  WorktreeSetupStepKind = "create"
	WorktreeStepCopy    WorktreeSetupStepKind = "copy"
	WorktreeStepCommand WorktreeSetupStepKind = "command"
)

type WorktreeSetupStepStatus string

const (
	WorktreeStepPending WorktreeSetupStepStatus = "pending"
	WorktreeStepRunning WorktreeSetupStepStatus = "running"
	WorktreeStepDone    WorktreeSetupStepStatus = "done"
	WorktreeStepFailed  WorktreeSetupStepStatus = "failed"
	WorktreeStepSkipped WorktreeSetupStepStatus = "skipped"
)

type WorktreeSetupStep struct {
	Kind           WorktreeSetupStepKind   `json:"kind"`
	Status         WorktreeSetupStepStatus `json:"status"`
	Detail         string                  `json:"detail,omitempty"`
	CopiedFiles    []string                `json:"copied_files,omitempty"`
	HasIncludeFile bool                    `json:"has_include_file,omitempty"`
	Command        string                  `json:"command,omitempty"`
	ExitCode       *int                    `json:"exit_code,omitempty"`
}

// WorktreeSetup represents the live or completed Engine-side preparation state of
// a session's newly created Git worktree.
type WorktreeSetup struct {
	SessionID       string              `json:"session_id"`
	Revision        int64               `json:"revision"`
	Status          WorktreeSetupStatus `json:"status"`
	Branch          string              `json:"branch,omitempty"`
	BaseRef         string              `json:"base_ref,omitempty"`
	WaitForSetup    bool                `json:"wait_for_setup"`
	Steps           []WorktreeSetupStep `json:"steps,omitempty"`
	Output          string              `json:"output,omitempty"`
	OutputTruncated bool                `json:"output_truncated,omitempty"`
	Error           string              `json:"error,omitempty"`
	ExitCode        *int                `json:"exit_code,omitempty"`
	StartedAt       time.Time           `json:"started_at"`
	FinishedAt      *time.Time          `json:"finished_at,omitempty"`
}

// Clone returns a deep copy of WorktreeSetup, or nil when w is nil.
func (w *WorktreeSetup) Clone() *WorktreeSetup {
	if w == nil {
		return nil
	}
	cp := *w
	if w.ExitCode != nil {
		n := *w.ExitCode
		cp.ExitCode = &n
	}
	if w.FinishedAt != nil {
		t := *w.FinishedAt
		cp.FinishedAt = &t
	}
	if len(w.Steps) > 0 {
		cp.Steps = make([]WorktreeSetupStep, len(w.Steps))
		for i, st := range w.Steps {
			st.CopiedFiles = slices.Clone(st.CopiedFiles)
			if st.ExitCode != nil {
				n := *st.ExitCode
				st.ExitCode = &n
			}
			cp.Steps[i] = st
		}
	}
	return &cp
}

type WorktreeSetupActionParams struct {
	SessionID string `json:"session_id"`
}

// ParseWorktreeInclude parses a .worktreeinclude file, stripping blank lines and
// '#' comment lines while deduplicating entries.
func ParseWorktreeInclude(content string) []string {
	rawLines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	filtered := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		filtered = append(filtered, trimmed)
	}
	return normalizeWorktreeLines(filtered, MaxWorktreeCopyFiles, true)
}

// ValidateCopyPattern verifies that a .worktreeinclude / copy_files entry is a
// safe project-relative pattern that cannot escape the project root or touch .git.
func ValidateCopyPattern(pattern string) error {
	p := strings.TrimSpace(pattern)
	if p == "" {
		return fmt.Errorf("empty copy pattern")
	}
	if strings.ContainsRune(p, 0) {
		return fmt.Errorf("copy pattern contains NUL byte")
	}
	slashed := strings.ReplaceAll(p, "\\", "/")
	if strings.HasPrefix(slashed, "/") || filepath.IsAbs(p) {
		return fmt.Errorf("copy pattern %q must be relative", p)
	}
	// Reject Windows drive-letter prefixes like C:foo even when running on Unix.
	if len(slashed) >= 2 && ((slashed[0] >= 'a' && slashed[0] <= 'z') || (slashed[0] >= 'A' && slashed[0] <= 'Z')) && slashed[1] == ':' {
		return fmt.Errorf("copy pattern %q must be relative", p)
	}
	for _, seg := range strings.Split(slashed, "/") {
		if seg == ".." {
			return fmt.Errorf("copy pattern %q must not contain '..'", p)
		}
		if seg == ".git" {
			return fmt.Errorf("copy pattern %q must not reference .git", p)
		}
	}
	return nil
}

var (
	reIssueURL = regexp.MustCompile(`(?i)(?:issues|pull|pulls)/(\d+)`)
	reIssueRef = regexp.MustCompile(`(?:^|[\s(/])#(\d+)\b`)
)

// PreviewBranchTemplate expands tmpl with example variables so Settings can
// show a live preview matching Engine expansion rules.
func PreviewBranchTemplate(tmpl string) string {
	trimmed := strings.TrimSpace(tmpl)
	if trimmed == "" {
		return "shoal/<id>"
	}
	expanded := expandBranchTemplateVars(trimmed, "feat", "auth-timeout", "103")
	if expanded == "" {
		return "shoal/<id>"
	}
	return expanded
}

// ExpandBranchTemplate builds a safe Git branch name from a project template and
// optional hint text (such as the session title, initial prompt, or GitHub URL).
// Falls back to "shoal/<fallbackID>" when tmpl is empty or expands to an invalid ref.
func ExpandBranchTemplate(tmpl, hint, fallbackID string) string {
	fallback := "shoal/" + sanitizeBranchSegment(fallbackID)
	if fallback == "shoal/" {
		fallback = "shoal/worktree"
	}
	trimmed := strings.TrimSpace(tmpl)
	if trimmed == "" {
		return fallback
	}
	branchType := inferBranchType(hint)
	issue := extractIssueNumber(hint)
	slug := slugifyBranchHint(hint)
	if slug == "" {
		shortID := fallbackID
		if len(shortID) > 8 {
			shortID = shortID[:8]
		}
		slug = sanitizeBranchSegment(shortID)
		if slug == "" {
			slug = "session"
		}
	}
	expanded := expandBranchTemplateVars(trimmed, branchType, slug, issue)
	if expanded == "" {
		return fallback
	}
	return expanded
}

func expandBranchTemplateVars(tmpl, branchType, slug, issue string) string {
	r := strings.NewReplacer(
		"{type}", branchType,
		"{slug}", slug,
		"{issue}", issue,
	)
	return sanitizeBranchName(r.Replace(tmpl))
}

func inferBranchType(hint string) string {
	lower := strings.ToLower(hint)
	switch {
	case strings.Contains(lower, "fix") || strings.Contains(lower, "bug") || strings.Contains(lower, "hotfix") ||
		strings.Contains(hint, "修复") || strings.Contains(hint, "错误") || strings.Contains(hint, "崩溃") || strings.Contains(hint, "超时"):
		return "fix"
	case strings.Contains(lower, "refactor") || strings.Contains(hint, "重构"):
		return "refactor"
	case strings.Contains(lower, "docs") || strings.Contains(lower, "readme") || strings.Contains(hint, "文档"):
		return "docs"
	case strings.Contains(lower, "test") || strings.Contains(hint, "测试"):
		return "test"
	case strings.Contains(lower, "chore") || strings.Contains(lower, "ci") || strings.Contains(hint, "构建"):
		return "chore"
	default:
		return "feat"
	}
}

func extractIssueNumber(hint string) string {
	if m := reIssueURL.FindStringSubmatch(hint); len(m) == 2 {
		return m[1]
	}
	if m := reIssueRef.FindStringSubmatch(hint); len(m) == 2 {
		return m[1]
	}
	return ""
}

func slugifyBranchHint(hint string) string {
	// Strip URLs and issue numbers before extracting ASCII words.
	cleaned := reIssueURL.ReplaceAllString(hint, " ")
	cleaned = reIssueRef.ReplaceAllString(cleaned, " ")
	var b strings.Builder
	lastDash := true
	for _, r := range strings.ToLower(cleaned) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			lastDash = false
		default:
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		}
		if b.Len() >= 32 {
			break
		}
	}
	return strings.Trim(b.String(), "-")
}

func sanitizeBranchSegment(seg string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(seg) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('-')
		}
	}
	out := b.String()
	for strings.Contains(out, "..") {
		out = strings.ReplaceAll(out, "..", ".")
	}
	out = strings.Trim(out, ".-_")
	if strings.HasSuffix(out, ".lock") {
		out = strings.TrimSuffix(out, ".lock")
		out = strings.Trim(out, ".-_")
	}
	return out
}

func sanitizeBranchName(raw string) string {
	raw = strings.ReplaceAll(raw, "\\", "/")
	parts := strings.Split(raw, "/")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		clean := sanitizeBranchSegment(p)
		if clean == "" {
			continue
		}
		out = append(out, clean)
	}
	if len(out) == 0 {
		return ""
	}
	joined := strings.Join(out, "/")
	if strings.EqualFold(joined, "HEAD") || strings.HasPrefix(joined, "-") {
		return ""
	}
	if len(joined) > 120 {
		joined = strings.TrimRight(joined[:120], "/.-_")
	}
	return joined
}
