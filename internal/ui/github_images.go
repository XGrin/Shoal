package ui

import (
	"bytes"
	"context"
	"errors"
	"image"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	myui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
	"golang.org/x/net/html"
)

const maxGitHubImageBytes = 8 << 20

var attachmentPath = regexp.MustCompile(`^/user-attachments/assets/[a-fA-F0-9]{8}(-[a-fA-F0-9]{4}){3}-[a-fA-F0-9]{12}$`)
var errGitHubImage = errors.New("GitHub image unavailable")

func githubImageSource(u *url.URL) bool {
	if u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	switch u.Host {
	case "github.com":
		return attachmentPath.MatchString(u.EscapedPath())
	case "user-images.githubusercontent.com", "raw.githubusercontent.com":
		return len(u.Path) > 1
	}
	return false
}

// The signed storage URL is only trusted when returned by GitHub's attachment endpoint.
func githubImageRedirect(req *http.Request, via []*http.Request) error {
	u := req.URL
	if len(via) != 1 || via[0].URL.Host != "github.com" || u.Scheme != "https" || u.User != nil || u.Host != "github-production-user-asset-6210df.s3.amazonaws.com" {
		return errGitHubImage
	}
	req.Header.Del("Referer")
	return nil
}

// One budget per open detail, shared by the description and all activity.
type githubImages struct {
	ctx      context.Context
	client   http.Client
	slots    chan struct{}
	requests atomic.Int32
	pixels   atomic.Int64
}

func newGitHubImages(ctx context.Context) *githubImages {
	return &githubImages{
		ctx:    ctx,
		client: http.Client{Timeout: 12 * time.Second, CheckRedirect: githubImageRedirect},
		slots:  make(chan struct{}, 3),
	}
}

func (l *githubImages) load(raw string) (myui.ImageSource, error) {
	req, err := http.NewRequestWithContext(l.ctx, http.MethodGet, raw, nil)
	if err != nil || !githubImageSource(req.URL) || l.requests.Add(1) > 16 {
		return nil, errGitHubImage
	}
	select {
	case l.slots <- struct{}{}:
		defer func() { <-l.slots }()
	case <-l.ctx.Done():
		return nil, l.ctx.Err()
	}
	res, err := l.client.Do(req)
	if err != nil {
		return nil, errGitHubImage
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || res.ContentLength > maxGitHubImageBytes {
		return nil, errGitHubImage
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxGitHubImageBytes+1))
	if err != nil || len(data) > maxGitHubImageBytes {
		return nil, errGitHubImage
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg" && format != "gif") || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 16384 || cfg.Height > 16384 {
		return nil, errGitHubImage
	}
	pixels := int64(cfg.Width) * int64(cfg.Height)
	if pixels > 12_000_000 {
		return nil, errGitHubImage
	}
	if l.pixels.Add(pixels) > 16_000_000 {
		l.pixels.Add(-pixels)
		return nil, errGitHubImage
	}
	bm, err := myui.DecodeBitmap(data)
	if err != nil {
		l.pixels.Add(-pixels)
		return nil, errGitHubImage
	}
	return bm, nil
}

func githubMarkdown(base *markdown.Options, open func(string)) (*markdown.Options, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	return &markdown.Options{Theme: base.Theme, WrapCode: base.WrapCode, OnLink: open, LoadImage: newGitHubImages(ctx).load}, cancel
}

// MyGo renders images only in image-only paragraphs. Use source offsets so
// fenced examples, inline code and ordinary text remain untouched.
func githubImageMarkup(src string) string {
	if !strings.Contains(src, "<") && !strings.Contains(src, "![") {
		return src
	}
	doc := parser.Parse(src)
	var out strings.Builder
	pos := 0
	emit := func(start, end int, md string) {
		between := src[pos:start]
		if pos > 0 {
			between = strings.TrimLeft(between, "\r\n")
		}
		if text := strings.TrimRight(between, " \t\r\n"); text != "" {
			out.WriteString(text)
			out.WriteString("\n\n")
		}
		out.WriteString(md)
		if end < len(src) {
			out.WriteString("\n\n")
		}
		pos = end
	}
	scanHTML := func(start, limit int) {
		z := html.NewTokenizer(strings.NewReader(src[start:limit]))
		at := start
		for {
			typ := z.Next()
			if typ == html.ErrorToken {
				break
			}
			end := at + len(z.Raw())
			if typ == html.StartTagToken || typ == html.SelfClosingTagToken {
				if md := githubImageTag(z.Token()); md != "" {
					emit(at, end, md)
				}
			}
			at = end
		}
	}
	for i := 0; i < doc.Len(); i++ {
		b := doc.Block(i)
		if b.Parent != 0 {
			continue
		}
		if b.Kind == parser.HTMLBlock {
			scanHTML(b.Start, b.End)
			continue
		}
		if b.Kind != parser.Paragraph {
			continue
		}
		in := doc.Inlines(i)
		for k := 0; k < len(in); k = in[k].Next {
			n := in[k]
			switch n.Kind {
			case parser.HTML:
				scanHTML(n.Start, n.End)
			case parser.Image:
				u, err := url.Parse(n.Dest)
				if err != nil || !githubImageSource(u) {
					continue
				}
				raw := src[n.Start:n.End]
				if !strings.Contains(raw, "](") {
					// A reference definition can be outside the extracted paragraph.
					var alt strings.Builder
					for _, child := range in[k+1 : n.Next] {
						alt.WriteString(child.Text)
					}
					emit(n.Start, n.End, githubImageLink(u, alt.String()))
				} else if len(in) > n.Next || k > 0 {
					emit(n.Start, n.End, raw)
				}
			}
		}
	}
	if pos == 0 {
		return src
	}
	out.WriteString(strings.TrimLeft(src[pos:], "\r\n"))
	return out.String()
}

var imageAltEscape = strings.NewReplacer("\\", "\\\\", "[", "\\[", "]", "\\]", "\n", " ", "\r", " ", "<", "&lt;", ">", "&gt;")
var imagePathEscape = strings.NewReplacer("(", "%28", ")", "%29")

func githubImageTag(tag html.Token) string {
	if tag.Data != "img" {
		return ""
	}
	var raw, alt string
	for _, attr := range tag.Attr {
		switch attr.Key {
		case "src":
			raw = attr.Val
		case "alt":
			alt = attr.Val
		}
	}
	u, err := url.Parse(raw)
	if err != nil || !githubImageSource(u) {
		return ""
	}
	return githubImageLink(u, alt)
}

func githubImageLink(u *url.URL, alt string) string {
	return "![" + imageAltEscape.Replace(alt) + "](" + imagePathEscape.Replace(u.String()) + ")"
}
