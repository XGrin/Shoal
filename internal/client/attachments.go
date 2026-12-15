package client

import (
	"context"
	"errors"

	"github.com/XGrin/Shoal/internal/protocol"
)

// ReadAttachment downloads bounded chunks over the same authenticated connection
// as the conversation. Capture one RPC connection so reconnecting cannot combine
// bytes from different Engine instances.
func (c *EngineClient) ReadAttachment(ctx context.Context, key SessionKey, turnID string, index int) (protocol.Attachment, error) {
	var file protocol.Attachment
	if key.SessionID == "" || turnID == "" || index < 0 || index >= protocol.MaxAttachments {
		return file, errors.New("invalid attachment reference")
	}
	rpc, err := c.connectedRPC(key.HostID)
	if err != nil {
		return file, err
	}
	size := 0
	for offset := 0; ; {
		var chunk protocol.AttachmentChunk
		callCtx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
		err := rpc.Call(callCtx, protocol.MethodAttachmentRead, protocol.AttachmentReadParams{
			SessionID: key.SessionID, TurnID: turnID, Index: index,
			Offset: offset, Limit: protocol.AttachmentChunkBytes,
		}, &chunk)
		cancel()
		if err != nil {
			return protocol.Attachment{}, mapRPCError(err)
		}
		if offset == 0 {
			if !protocol.ValidAttachmentName(chunk.Name) || chunk.Size <= 0 || chunk.Size > protocol.MaxAttachmentBytes {
				return protocol.Attachment{}, errors.New("invalid attachment metadata")
			}
			file.Name, file.MIME = chunk.Name, chunk.MIME
			size = chunk.Size
		}
		if chunk.Name != file.Name || chunk.MIME != file.MIME || chunk.Size != size || chunk.Offset != offset || len(chunk.Data) == 0 || len(chunk.Data) > protocol.AttachmentChunkBytes || len(chunk.Data) > size-offset {
			return protocol.Attachment{}, errors.New("invalid attachment chunk")
		}
		file.Data = append(file.Data, chunk.Data...)
		offset += len(chunk.Data)
		if offset == size {
			break
		}
	}
	if err := protocol.ValidateAttachments([]protocol.Attachment{file}); err != nil {
		return protocol.Attachment{}, err
	}
	return file, nil
}
