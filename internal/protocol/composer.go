package protocol

import (
	"bytes"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"strings"
	"unicode/utf8"
)

const MaxAttachmentBytes = 2 << 20

type Attachment struct {
	Name string `json:"name"`
	MIME string `json:"mime"`
	Data []byte `json:"data"`
}

// Keep encoded inputs within the transport's 4 MiB frame budget.
func ValidateAttachments(files []Attachment) error {
	if len(files) > 16 {
		return errors.New("too many attachments (maximum 16)")
	}
	remaining := MaxAttachmentBytes
	pixels := int64(40_000_000)
	for _, f := range files {
		remaining -= len(f.Data)
		if remaining < 0 {
			return errors.New("attachments exceed 2 MiB")
		}
		if !ValidAttachmentName(f.Name) || len(f.Data) == 0 {
			return errors.New("invalid or empty attachment")
		}
		switch f.MIME {
		case "text/plain":
			if !utf8.Valid(f.Data) || bytes.IndexByte(f.Data, 0) >= 0 {
				return errors.New("expected UTF-8 text")
			}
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
			return errors.New("supported attachments: UTF-8 text, PNG, JPEG")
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

func ValidAttachmentName(name string) bool {
	return !(len(name) == 0 || len(name) > 255 || name == "." || name == ".." || strings.ContainsAny(name, "/\\\r\n\x00"))
}
