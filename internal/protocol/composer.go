package protocol

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"strings"
)

const (
	MaxAttachments     = 16
	MaxAttachmentBytes = 32 << 20
	// Base64 expansion including the padding of independently encoded files.
	MaxEncodedAttachmentBytes = (MaxAttachmentBytes+2)/3*4 + 4*MaxAttachments
	// FileMIME carries every non-image attachment. The Engine stages it for the Agent to read by path.
	FileMIME = "application/octet-stream"
)

type Attachment struct {
	Name string `json:"name"`
	MIME string `json:"mime"`
	Data []byte `json:"data"`
}

// AttachmentNames lists the files of a message in order, for the journal.
func AttachmentNames(files []Attachment) []string {
	names := make([]string, len(files))
	for i, f := range files {
		names[i] = f.Name
	}
	return names
}

func ValidateAttachments(files []Attachment) error {
	if len(files) > MaxAttachments {
		return fmt.Errorf("too many attachments (maximum %d)", MaxAttachments)
	}
	remaining := MaxAttachmentBytes
	pixels := int64(40_000_000)
	for _, f := range files {
		remaining -= len(f.Data)
		if remaining < 0 {
			return fmt.Errorf("attachments exceed %d MiB", MaxAttachmentBytes>>20)
		}
		if !ValidAttachmentName(f.Name) || len(f.Data) == 0 {
			return errors.New("invalid or empty attachment")
		}
		switch f.MIME {
		case FileMIME:
			// Any bytes: the Engine stages the file and the Agent reads it by path.
		case "image/png", "image/jpeg":
			cfg, format, err := image.DecodeConfig(bytes.NewReader(f.Data))
			if err != nil || "image/"+format != f.MIME || cfg.Width <= 0 || cfg.Height <= 0 {
				return errors.New("invalid or oversized image")
			}
			pixels -= int64(cfg.Width) * int64(cfg.Height)
			if pixels < 0 {
				return errors.New("invalid or oversized image")
			}
		default:
			return fmt.Errorf("unsupported attachment type %q", f.MIME)
		}
	}
	return nil
}

type CompletionParams struct {
	WorktreePath string   `json:"worktree_path,omitempty"`
	WorkspaceID  string   `json:"workspace_id"`
	SessionID    string   `json:"session_id,omitempty"`
	Provider     Provider `json:"provider"`
	Trigger      string   `json:"trigger"`
	Query        string   `json:"query"`
}
type Completion struct {
	Value  string `json:"value"`
	Detail string `json:"detail,omitempty"`
	Skill  bool   `json:"skill,omitempty"`
}

func (p Provider) SkillPrefix() string {
	if p == ProviderPi {
		return "/skill:"
	}
	return "$"
}

func ValidAttachmentName(name string) bool {
	return !(len(name) == 0 || len(name) > 255 || name == "." || name == ".." || strings.ContainsAny(name, "/\\\r\n\x00"))
}
