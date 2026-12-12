package protocol

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/jpeg"
	"image/png"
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
		{Name: ".", MIME: "text/plain", Data: []byte("a")},
		{Name: "..", MIME: "text/plain", Data: []byte("a")},
		{Name: "../path", MIME: "text/plain", Data: []byte("a")},
		{Name: "invalid", MIME: "text/plain", Data: []byte{0xff}},
		{Name: "image", MIME: "image/png", Data: []byte("text")},
		{Name: "large", MIME: "text/plain", Data: bytes.Repeat([]byte("a"), MaxAttachmentBytes+1)},
		{Name: "bomb.png", MIME: "image/png", Data: makePNGHeaderWithDims(10000, 5000)},
		{Name: "zero.png", MIME: "image/png", Data: makePNGHeaderWithDims(0, 10)},
	} {
		if ValidateAttachments([]Attachment{file}) == nil {
			t.Errorf("accepted %q", file.Name)
		}
	}

	// Valid text, PNG, and JPEG pass cleanly.
	if err := ValidateAttachments([]Attachment{
		{Name: "note.txt", MIME: "text/plain", Data: []byte("hello")},
		{Name: "pic.png", MIME: "image/png", Data: makeValidPNG(t, 4, 4)},
		{Name: "photo.jpg", MIME: "image/jpeg", Data: makeValidJPEG(t, 4, 4)},
	}); err != nil {
		t.Fatalf("valid attachments rejected: %v", err)
	}

	// Exceeding 16 attachments is rejected.
	tooMany := make([]Attachment, 17)
	for i := range tooMany {
		tooMany[i] = Attachment{Name: "a.txt", MIME: "text/plain", Data: []byte("x")}
	}
	if ValidateAttachments(tooMany) == nil {
		t.Fatal("expected 17 attachments rejected")
	}
}
