package protocol

// AttachmentChunkBytes bounds each authenticated download response, independently
// of the upload budget, so attachment reads fit ordinary RPC frames.
const AttachmentChunkBytes = 256 << 10

// AttachmentReadParams identifies a file by its position in the original message.
// No Engine filesystem paths cross this API.
type AttachmentReadParams struct {
	SessionID string `json:"session_id"`
	TurnID    string `json:"turn_id"`
	Index     int    `json:"index"`
	Offset    int    `json:"offset"`
	Limit     int    `json:"limit"`
}

type AttachmentChunk struct {
	Name   string `json:"name"`
	MIME   string `json:"mime"`
	Size   int    `json:"size"`
	Offset int    `json:"offset"`
	Data   []byte `json:"data"`
}
