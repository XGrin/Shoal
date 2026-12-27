package protocol

import (
	"regexp"
	"strings"
)

const (
	FeatureApprovalOptions = "approval.options"
	RiskSafe               = "safe"
	RiskRisky              = "risky"
	RiskDestructive        = "destructive"
	ScopeSession           = "session"
	ScopeAlways            = "always"
	ScopeTurn              = "turn"
)

type ApprovalOptions struct {
	Agent      string `json:"agent,omitempty"`
	Details    string `json:"details,omitempty"`
	Session    bool   `json:"session,omitempty"`
	Always     bool   `json:"always,omitempty"`
	Turn       bool   `json:"turn,omitempty"`
	NoOnce     bool   `json:"no_once,omitempty"`
	CanNote    bool   `json:"can_note,omitempty"`
	NativeNote bool   `json:"native_note,omitempty"`
}

type ApprovalAnswer struct {
	Scope string `json:"scope,omitempty"`
	Note  string `json:"note,omitempty"`
}

var destructiveCommand = regexp.MustCompile(`(?i)\b(rm|rmdir|unlink|remove-item|del|format|mkfs|shred|truncate|drop|erase|delete|dd)\b|\breset\b.*--hard|\bpush\b.*(--force|-[a-z]*f\b|\+|--delete)|\bclean\b.*-[a-z]*f|\bcheckout\b.*--force|find\b.*-delete`)
var readCommand = regexp.MustCompile(`^(pwd|whoami|ls( -[alh]+)?|git (status|diff --stat|branch --show-current|rev-parse HEAD)|cat [a-zA-Z0-9_./-]+)$`)

func ApprovalRisk(tool, command, hint string) string {
	command = strings.TrimSpace(command)
	if hint == "high" || hint == RiskDestructive || destructiveCommand.MatchString(tool+" "+command) {
		return RiskDestructive
	}
	if hint == RiskRisky || hint == "medium" {
		return RiskRisky
	}
	switch strings.ToLower(tool) {
	case "read", "read_file", "readfile", "list", "search":
		return RiskSafe
	case "command", "execute", "bash", "shell":
		if readCommand.MatchString(command) {
			return RiskSafe
		}
	}
	if hint == RiskSafe {
		return RiskSafe
	}
	return RiskRisky
}

func (answer ApprovalAnswer) Normalized() ApprovalAnswer {
	answer.Note = strings.TrimSpace(answer.Note)
	return answer
}
func (a Approval) Allows(approve bool, answer ApprovalAnswer) bool {
	answer = answer.Normalized()
	if !approve {
		return answer.Scope == "" && (answer.Note == "" || a.CanNote && len(answer.Note) <= 4096)
	}
	if answer.Note != "" {
		return false
	}
	if answer.Scope == "" {
		return !a.NoOnce
	}
	if a.Risk == RiskDestructive || a.Risk == "high" {
		return false
	}
	return answer.Scope == ScopeSession && a.Session || answer.Scope == ScopeAlways && a.Always
}
