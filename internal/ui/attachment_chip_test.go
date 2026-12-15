package ui

import (
	"testing"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

func TestAttachmentKindFor(t *testing.T) {
	for name, want := range map[string]attachmentKind{
		"a.pdf":           kindPDF,
		"Photo.JPG":       kindImage,
		"archive.tar.gz":  kindArchive,
		"rayconfig":       kindFile,
		"notes":           kindFile,
		"报表.PDF":          kindPDF,
		"settings.plist":  kindConfig,
		"main.go":         kindCode,
		"Screenshot.png":  kindImage,
		"budget.numbers":  kindSpreadsheet,
		"talk.key":        kindSlides,
		"song.flac":       kindAudio,
		"clip.mov":        kindVideo,
		"readme.markdown": kindText,
	} {
		if got := attachmentKindFor(name); got.icon != want.icon || got.label != want.label {
			t.Errorf("%s: got %+v, want %+v", name, got, want)
		}
	}
}

// Zeron's layout: attachments wrap above the bubble as thumbnails and file chips. Names
// come from the message data, so text that merely looks like a marker stays text.
func TestUserMessageAttachmentsRenderAsChips(t *testing.T) {
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	names := []string{"report.pdf", "Raycast-X-2026-07-28 10.55.13.rayconfig"}
	rows := []*transcriptRow{
		newTranscriptRow(client.Item{ID: "with-text", Kind: client.ItemUserMessage, Markdown: "你能读取这个文件吗", Attachments: names}),
		newTranscriptRow(client.Item{ID: "only-files", Kind: client.ItemUserMessage, Attachments: names}),
		newTranscriptRow(client.Item{ID: "typed", Kind: client.ItemUserMessage, Markdown: "📎 shopping list"}),
	}
	tt := newUITester(t, func() {
		myui.List(rows, func(r *transcriptRow) string { return r.id }, func(r *transcriptRow, _ myui.ListRow) {
			app.renderTranscriptRow(r, nil, layoutDesktop)
		}).Style(s.Width(600), s.Height(500))
	}, 600, 500)
	defer tt.Close()
	settleFrames(tt)

	for _, want := range []string{"你能读取这个文件吗", "report.pdf", "PDF", "Raycast-X-2026-07-28 10.55.13.rayconfig"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q", want)
		}
	}
	if !tt.HasText("📎 shopping list") {
		t.Fatal("a typed line that merely looks like a marker was hidden")
	}
}
