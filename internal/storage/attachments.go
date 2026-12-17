package storage

import (
	"database/sql"
	"errors"

	"github.com/XGrin/Shoal/internal/protocol"
)

// Each row in attachment_chunks holds at most one part.
const attachmentPartSize = 256 << 10

// ReadAttachment reads only the requested slice of an immutable original. The
// turn/session join prevents a file reference from being used in another session.
func (s *Store) ReadAttachment(p protocol.AttachmentReadParams) (protocol.AttachmentChunk, error) {
	var chunk protocol.AttachmentChunk
	if p.SessionID == "" || p.TurnID == "" || p.Index < 0 || p.Index >= protocol.MaxAttachments || p.Offset < 0 || p.Offset > protocol.MaxAttachmentBytes || p.Limit <= 0 || p.Limit > protocol.AttachmentChunkBytes {
		return chunk, ErrInvalidInput
	}
	part, skip := p.Offset/attachmentPartSize, p.Offset%attachmentPartSize
	var first, second []byte
	err := s.db.QueryRow(`SELECT a.name,a.mime,a.size,c.data,d.data
 FROM attachments a JOIN turns t ON t.id=a.turn_id
 LEFT JOIN attachment_chunks c ON c.turn_id=a.turn_id AND c.position=a.position AND c.part=?
 LEFT JOIN attachment_chunks d ON d.turn_id=a.turn_id AND d.position=a.position AND d.part=? AND ?
 WHERE t.session_id=? AND a.turn_id=? AND a.position=?`, part, part+1, skip+p.Limit > attachmentPartSize, p.SessionID, p.TurnID, p.Index).Scan(&chunk.Name, &chunk.MIME, &chunk.Size, &first, &second)
	if errors.Is(err, sql.ErrNoRows) {
		return chunk, ErrNotFound
	}
	if err != nil {
		return chunk, err
	}
	if p.Offset > chunk.Size {
		return protocol.AttachmentChunk{}, ErrInvalidInput
	}
	n := min(p.Limit, chunk.Size-p.Offset)
	if n > 0 {
		if len(first) != min(attachmentPartSize, chunk.Size-part*attachmentPartSize) || len(first)+len(second) < skip+n {
			return protocol.AttachmentChunk{}, errors.New("incomplete attachment")
		}
		chunk.Data = append(first, second...)[skip : skip+n]
	}
	chunk.Offset = p.Offset
	return chunk, nil
}
