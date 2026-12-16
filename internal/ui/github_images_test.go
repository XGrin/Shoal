package ui

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui/markdown/parser"
)

const attachmentURL = "https://github.com/user-attachments/assets/12345678-abcd-4000-8000-123456789abc"

func TestGitHubImageMarkup(t *testing.T) {
	tag := `<img width="572" alt="Test" src="` + attachmentURL + `" />`
	md := "![Test](" + attachmentURL + ")"
	for _, tc := range []struct{ input, want string }{
		{tag, md},
		{"说明 ![Test][ref]\n\n[ref]: " + attachmentURL, "说明\n\n" + md + "\n\n[ref]: " + attachmentURL},
		{"- outer\n  - nested " + tag + "\n    continued", "- outer\n  - nested " + tag + "\n    continued"},
		{"> quote " + md + "\n> rest", "> quote " + md + "\n> rest"},
		{tag + "\n\n    example()", md + "\n\n    example()"},
		{"Before\n" + tag + "\nAfter", "Before\n\n" + md + "\n\nAfter"},
		{"**Text** " + tag, "**Text**\n\n" + md},
		{tag + "\n" + tag, md + "\n\n" + md},
		{md, md},
		{"~~~html\n" + tag + "\n~~~", "~~~html\n" + tag + "\n~~~"},
		{"\x60" + tag + "\x60", "\x60" + tag + "\x60"},
	} {
		if got := githubImageMarkup(tc.input); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}

type imageRoundTrip func(*http.Request) (*http.Response, error)

func (rt imageRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return rt(r) }

func TestGitHubImageRequests(t *testing.T) {
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	const storage = "https://github-production-user-asset-6210df.s3.amazonaws.com/1/image.png?signature=test"
	target := storage
	var calls int
	l := newGitHubImages(t.Context())
	l.client.Transport = imageRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("Referer") != "" {
			t.Fatal("unexpected request metadata")
		}
		if r.URL.String() == attachmentURL {
			return &http.Response{StatusCode: 302, Header: http.Header{"Location": {target}}, Body: http.NoBody}, nil
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data.Bytes()))}, nil
	})
	for _, u := range []string{"https://example.com/a.png", "http://raw.githubusercontent.com/a/b/c", "https://github.com/other", attachmentURL + "/../other", "https://user-images.githubusercontent.com.example.com/pic", "https://user@raw.githubusercontent.com/a/b/c", "https://raw.githubusercontent.com:8443/a/b", "file:///tmp/pic", storage} {
		if _, err := l.load(u); err == nil || calls != 0 {
			t.Fatalf("requested %q", u)
		}
	}
	if _, err := l.load(attachmentURL); err != nil || calls != 2 {
		t.Fatal(calls, err)
	}
	target = "https://127.0.0.1/internal"
	if _, err := l.load(attachmentURL); err == nil || calls != 3 {
		t.Fatal("unsafe redirect", calls)
	}
	for _, bad := range []string{"<svg/>", strings.Repeat("x", maxGitHubImageBytes+1)} {
		data.Reset()
		data.WriteString(bad)
		if _, err := l.load("https://user-images.githubusercontent.com/1/test.png"); err == nil {
			t.Fatal("unexpected image accepted")
		}
	}
}

func TestGitHubImageParagraphs(t *testing.T) {
	for _, raw := range []string{"![Test](" + attachmentURL + ")", `<img src="` + attachmentURL + `">`} {
		doc := parser.Parse(githubImageMarkup("Example\n" + raw + "\nMore text"))
		found := false
		for i := 0; i < doc.Len(); i++ {
			if in := doc.Inlines(i); len(in) > 0 && in[0].Kind == parser.Image && in[0].Next == len(in) && in[0].Dest == attachmentURL {
				found = true
			}
		}
		if !found {
			t.Fatal(doc.Source())
		}
	}
}

func TestGitHubImageLimits(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	l := newGitHubImages(ctx)
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 16385, 1))); err != nil {
		t.Fatal(err)
	}
	l.client.Transport = imageRoundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data.Bytes()))}, nil
	})
	if _, err := l.load(attachmentURL); err == nil {
		t.Fatal("accepted oversized dimensions")
	}
	l.client.Transport = imageRoundTrip(func(r *http.Request) (*http.Response, error) {
		cancel()
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	if _, err := l.load(attachmentURL); err == nil {
		t.Fatal("accepted canceled request")
	}
}
