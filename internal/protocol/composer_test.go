package protocol

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"image"
	"image/jpeg"
	"image/png"
	"slices"
	"testing"
)

func makeValidPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func makeValidJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h)), nil); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	return buf.Bytes()
}

func makePNGHeaderWithDims(w, h uint32) []byte {
	var buf bytes.Buffer
	buf.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	var ihdr [13]byte
	binary.BigEndian.PutUint32(ihdr[0:4], w)
	binary.BigEndian.PutUint32(ihdr[4:8], h)
	ihdr[8] = 8
	ihdr[9] = 6
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], 13)
	buf.Write(lenBuf[:])
	buf.WriteString("IHDR")
	buf.Write(ihdr[:])
	crc := crc32.ChecksumIEEE(append([]byte("IHDR"), ihdr[:]...))
	binary.BigEndian.PutUint32(lenBuf[:], crc)
	buf.Write(lenBuf[:])
	return buf.Bytes()
}

func TestRejectInvalidAttachments(t *testing.T) {
	for _, file := range []Attachment{
		{Name: ".", MIME: FileMIME, Data: []byte("a")},
		{Name: "..", MIME: FileMIME, Data: []byte("a")},
		{Name: "../path", MIME: FileMIME, Data: []byte("a")},
		{Name: "empty", MIME: FileMIME, Data: nil},
		{Name: "video", MIME: "video/mp4", Data: []byte("\x00\x00\x00\x18ftypmp42")},
		{Name: "inline", MIME: "text/plain", Data: []byte("hello")},
		{Name: "image", MIME: "image/png", Data: []byte("text")},
		{Name: "large", MIME: FileMIME, Data: bytes.Repeat([]byte("a"), MaxAttachmentBytes+1)},
		{Name: "bomb.png", MIME: "image/png", Data: makePNGHeaderWithDims(10000, 5000)},
		{Name: "zero.png", MIME: "image/png", Data: makePNGHeaderWithDims(0, 10)},
	} {
		if ValidateAttachments([]Attachment{file}) == nil {
			t.Errorf("accepted %q", file.Name)
		}
	}

	// Files, PNG, and JPEG pass cleanly.
	if err := ValidateAttachments([]Attachment{
		{Name: "note.txt", MIME: FileMIME, Data: []byte("hello")},
		{Name: "sheet.xlsx", MIME: FileMIME, Data: []byte("PK\x03\x04\xff\x00")},
		{Name: "pic.png", MIME: "image/png", Data: makeValidPNG(t, 4, 4)},
		{Name: "photo.jpg", MIME: "image/jpeg", Data: makeValidJPEG(t, 4, 4)},
	}); err != nil {
		t.Fatalf("valid attachments rejected: %v", err)
	}

	// Exceeding 16 attachments is rejected.
	tooMany := make([]Attachment, 17)
	for i := range tooMany {
		tooMany[i] = Attachment{Name: "a.txt", MIME: FileMIME, Data: []byte("x")}
	}
	if ValidateAttachments(tooMany) == nil {
		t.Fatal("expected 17 attachments rejected")
	}
}

func TestCombinedAttachmentBudget(t *testing.T) {
	files := []Attachment{{Name: "report.pdf", MIME: FileMIME, Data: make([]byte, MaxAttachmentBytes)}}
	if err := ValidateAttachments(files); err != nil {
		t.Fatal(err)
	}
	if err := ValidateAttachments(append(files, Attachment{Name: "note", MIME: FileMIME, Data: []byte("a")})); err == nil {
		t.Fatal("accepted attachments above the total limit")
	}
}

// Attachment names are journal data: whatever a name contains survives storage, and
// text that merely looks like a marker is left alone.
func TestMessagePayloadKeepsAttachmentNames(t *testing.T) {
	names := []string{"a.pdf", "Slides (draft, 2).pdf", " report.pdf ", "报表.xlsx"}
	raw, err := json.Marshal(MessagePayload{Text: "look", Attachments: names})
	if err != nil {
		t.Fatal(err)
	}
	var back MessagePayload
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if back.Text != "look" || !slices.Equal(back.Attachments, names) {
		t.Fatalf("round trip changed the message: %+v", back)
	}
	if got := AttachmentNames([]Attachment{{Name: "a.pdf"}, {Name: "b.txt"}}); !slices.Equal(got, []string{"a.pdf", "b.txt"}) {
		t.Fatalf("names %q", got)
	}
	typed := MessagePayload{Text: "📎 shopping list"}
	raw, err = json.Marshal(typed)
	if err != nil {
		t.Fatal(err)
	}
	var plain MessagePayload
	if err := json.Unmarshal(raw, &plain); err != nil || plain.Text != typed.Text || plain.Attachments != nil {
		t.Fatalf("typed text %q, attachments %q, err %v", plain.Text, plain.Attachments, err)
	}
}
