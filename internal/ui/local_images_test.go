package ui

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
)

func localFileURI(host, absPath string) string {
	p := filepath.ToSlash(absPath)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Host: host, Path: p}).String()
}

func solidPNGBytes(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), image.NewUniform(c), image.Point{}, draw.Src)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestLoadWorkspaceImageFormatsAndBoundaries(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "ws")
	sibling := filepath.Join(parent, "ws-evil")
	sub := filepath.Join(root, "assets")
	for _, dir := range []string{sub, sibling} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	red := color.RGBA{R: 220, G: 30, B: 40, A: 255}
	pngBytes := solidPNGBytes(t, 24, 16, red)
	if err := os.WriteFile(filepath.Join(root, "a.png"), pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "my pic.png"), pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	var jpgBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 12, 10))
	draw.Draw(img, img.Bounds(), image.NewUniform(red), image.Point{}, draw.Src)
	if err := jpeg.Encode(&jpgBuf, img, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "b.jpg"), jpgBuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	var gifBuf bytes.Buffer
	if err := gif.Encode(&gifBuf, img, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "c.gif"), gifBuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	svg := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect width="24" height="24" fill="#ff0000"/></svg>`
	if err := os.WriteFile(filepath.Join(sub, "d.svg"), []byte(svg), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parent, "outside.png"), pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sibling, "sneaky.png"), pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(parent, "outside.png"), filepath.Join(root, "escape-link.png")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(sub, "b.jpg"), filepath.Join(root, "inside-link.jpg")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "huge.png"), bytes.Repeat([]byte("a"), maxLocalImageBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	wideImg := image.NewRGBA(image.Rect(0, 0, maxLocalImageDimension+1, 1))
	var wideBuf bytes.Buffer
	if err := png.Encode(&wideBuf, wideImg); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "wide.png"), wideBuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	// Accepted local images (relative, percent-encoded, absolute, RFC 8089 file URIs, inside symlink)
	if got := localFileURI("", "C:/Users/demo/my pic.png"); got != "file:///C:/Users/demo/my%20pic.png" {
		t.Fatalf("localFileURI windows drive = %q", got)
	}
	if got := localFileURI("localhost", "C:/Users/demo/a.png"); got != "file://localhost/C:/Users/demo/a.png" {
		t.Fatalf("localFileURI windows localhost = %q", got)
	}
	absPNG := filepath.Join(root, "a.png")
	fileURI := localFileURI("", absPNG)
	localhostFileURI := localFileURI("localhost", absPNG)
	spacedFileURI := localFileURI("", filepath.Join(sub, "my pic.png"))
	for _, good := range []string{
		"a.png",
		"./assets/b.jpg",
		"assets/c.gif",
		"assets/d.svg",
		"assets/my%20pic.png",
		absPNG,
		fileURI,
		localhostFileURI,
		spacedFileURI,
		"inside-link.jpg",
	} {
		src, err := loadWorkspaceImage(root, good)
		if err != nil || src == nil {
			t.Errorf("loadWorkspaceImage(%q) failed: src=%v err=%v", good, src, err)
		}
	}

	// Rejected sources (remote, data, boundary escapes, symlinks, oversized, non-image)
	for _, bad := range []string{
		"",
		"https://example.com/a.png",
		"http://example.com/a.png",
		"HTTP://example.com/a.png",
		"data:image/png;base64,iVBORw0KGgo=",
		"DATA:image/svg+xml,<svg/>",
		"//example.com/a.png",
		"file://evil.example/a.png",
		"file://C:/ws/a.png",
		"../outside.png",
		"%2e%2e/outside.png",
		filepath.Join(parent, "outside.png"),
		filepath.Join(sibling, "sneaky.png"),
		"escape-link.png",
		"huge.png",
		"wide.png",
		"note.txt",
		"missing.png",
	} {
		if src, err := loadWorkspaceImage(root, bad); err == nil || src != nil {
			t.Errorf("loadWorkspaceImage(%q) unexpectedly succeeded: src=%v", bad, src)
		}
	}

	if src, err := loadWorkspaceImage("", "a.png"); err == nil || src != nil {
		t.Fatalf("empty root should reject all paths")
	}
}

type staticImageTestClient struct {
	client.Client
	hosts      []client.Host
	workspaces map[string][]client.Workspace
	sessions   map[string][]client.Session
	items      map[client.SessionKey][]client.Item
	sideByPar  map[client.SessionKey][]client.Session
}

func (c *staticImageTestClient) Hosts() []client.Host { return c.hosts }
func (c *staticImageTestClient) Workspaces(hostID string) []client.Workspace {
	return c.workspaces[hostID]
}
func (c *staticImageTestClient) Sessions(hostID, _ string) []client.Session {
	return c.sessions[hostID]
}
func (c *staticImageTestClient) SessionDetail(key client.SessionKey) (client.Session, []client.Item, []client.DiffFile, error) {
	for _, s := range c.sessions[key.HostID] {
		if s.ID == key.SessionID {
			return s, c.items[key], nil, nil
		}
	}
	for _, list := range c.sideByPar {
		for _, s := range list {
			if s.HostID == key.HostID && s.ID == key.SessionID {
				return s, c.items[key], nil, nil
			}
		}
	}
	return client.Session{}, nil, nil, client.ErrSessionNotFound
}
func (*staticImageTestClient) Repository(context.Context, string, protocol.RepositoryRequest) (protocol.RepositoryResult, error) {
	return protocol.RepositoryResult{}, nil
}
func (c *staticImageTestClient) ListSideChats(_ context.Context, parent client.SessionKey) ([]client.Session, error) {
	return c.sideByPar[parent], nil
}
func (c *staticImageTestClient) PanelDetail(key client.SessionKey) (client.Session, []client.Item, error) {
	ss, items, _, err := c.SessionDetail(key)
	return ss, items, err
}
func (c *staticImageTestClient) PanelSnapshot(key client.SessionKey) (client.Session, []client.Item, []client.DiffFile, error) {
	return c.SessionDetail(key)
}
func (*staticImageTestClient) Worktrees(context.Context, string, string) ([]client.Worktree, error) {
	return nil, nil
}
func (*staticImageTestClient) CreateSessionAt(context.Context, string, string, client.Provider, string, client.SessionLocation) (client.Session, error) {
	return client.Session{}, nil
}

func sampleImageCenter(tt *myui.Tester, width float32, info myui.AccessInfo) color.RGBA {
	img := tt.Image()
	scale := float32(img.Bounds().Dx()) / width
	cx := int((float32(info.Bounds.X) + float32(info.Bounds.W)/2) * scale)
	cy := int((float32(info.Bounds.Y) + float32(info.Bounds.H)/2) * scale)
	return img.RGBAAt(cx, cy)
}

func TestTranscriptRendersLocalImageAndBlocksOutsideAndRemote(t *testing.T) {
	parent := t.TempDir()
	wsDir := filepath.Join(parent, "repo")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	red := color.RGBA{R: 235, G: 25, B: 35, A: 255}
	blue := color.RGBA{R: 25, G: 90, B: 235, A: 255}
	if err := os.WriteFile(filepath.Join(wsDir, "a.png"), solidPNGBytes(t, 48, 32, red), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "side.png"), solidPNGBytes(t, 48, 32, blue), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parent, "outside.png"), solidPNGBytes(t, 48, 32, red), 0o600); err != nil {
		t.Fatal(err)
	}

	wsDir2 := filepath.Join(parent, "repo2")
	if err := os.MkdirAll(wsDir2, 0o755); err != nil {
		t.Fatal(err)
	}
	green := color.RGBA{R: 30, G: 195, B: 60, A: 255}
	if err := os.WriteFile(filepath.Join(wsDir2, "a.png"), solidPNGBytes(t, 48, 32, green), 0o600); err != nil {
		t.Fatal(err)
	}

	localKey := client.SessionKey{HostID: "local", SessionID: "s-local"}
	localKey2 := client.SessionKey{HostID: "local", SessionID: "s-local-2"}
	remoteKey := client.SessionKey{HostID: "remote", SessionID: "s-remote"}
	sideKey := client.SessionKey{HostID: "local", SessionID: "s-side"}
	now := time.Now()

	mock := client.NewMockClient(client.MockOptions{})
	tc := &staticImageTestClient{
		Client: mock,
		hosts: []client.Host{
			{ID: "local", Name: "This Mac", Kind: client.HostLocal, ConnState: client.ConnConnected},
			{ID: "remote", Name: "Remote Box", Kind: client.HostRemote, ConnState: client.ConnConnected},
		},
		workspaces: map[string][]client.Workspace{
			"local": {
				{ID: "ws-local", HostID: "local", Name: "Repo", RootPath: wsDir},
				{ID: "ws-local-2", HostID: "local", Name: "Repo2", RootPath: wsDir2},
			},
			"remote": {{ID: "ws-remote", HostID: "remote", Name: "Repo", RootPath: wsDir}},
		},
		sessions: map[string][]client.Session{
			"local": {
				{ID: "s-local", HostID: "local", WorkspaceID: "ws-local", Title: "Local Session", CWD: wsDir, State: client.SessionIdle, Provider: client.ProviderCodex, UpdatedAt: now},
				{ID: "s-local-2", HostID: "local", WorkspaceID: "ws-local-2", Title: "Second Local Session", CWD: wsDir2, State: client.SessionIdle, Provider: client.ProviderCodex, UpdatedAt: now},
			},
			"remote": {
				{ID: "s-remote", HostID: "remote", WorkspaceID: "ws-remote", Title: "Remote Session", CWD: wsDir, State: client.SessionIdle, Provider: client.ProviderCodex, UpdatedAt: now},
			},
		},
		items: map[client.SessionKey][]client.Item{
			localKey: {
				{ID: "m1", Kind: client.ItemAssistantMessage, Markdown: "![Inside Image](a.png)\n\n![](a.png)\n\n![Escaped Alt](../outside.png)\n\n![Remote Alt](https://example.com/pic.png)"},
			},
			localKey2: {
				{ID: "m2", Kind: client.ItemAssistantMessage, Markdown: "![Second Workspace Image](a.png)"},
			},
			remoteKey: {
				{ID: "r1", Kind: client.ItemAssistantMessage, Markdown: "![Remote Local Alt](a.png)"},
			},
			sideKey: {
				{ID: "sd1", Kind: client.ItemAssistantMessage, Markdown: "![Side Inside](side.png)\n\n![Side Escaped](../outside.png)"},
			},
		},
		sideByPar: map[client.SessionKey][]client.Session{
			localKey: {
				{ID: "s-side", HostID: "local", WorkspaceID: "ws-local", SideParentSessionID: "s-local", Title: "Side Chat", CWD: wsDir, State: client.SessionIdle, Provider: client.ProviderCodex, UpdatedAt: now},
			},
		},
	}

	a := NewApp(tc, Options{Lang: LangZH})
	a.selectSession(localKey, false)
	const winW = 1400
	tt := newUITester(t, a.View, winW, 900)
	defer tt.Close()

	// Local image inside workspace renders its bitmap pixels; escaped and remote images keep alt text.
	waitForUI(t, tt, 3*time.Second, "local workspace PNG rendered", func() bool {
		info, ok := tt.AccessByRole(myui.RoleButton, "Inside Image")
		if !ok || info.Bounds.W <= 0 {
			return false
		}
		return sampleImageCenter(tt, winW, info) == red
	})
	if info, ok := tt.AccessByRole(myui.RoleImage, "Escaped Alt"); !ok || sampleImageCenter(tt, winW, info) == red {
		t.Fatalf("outside image should stay alt text, not render bitmap (ok=%v)", ok)
	}
	if !tt.HasText("Escaped Alt") {
		t.Fatalf("outside image should stay alt text; texts=%v", tt.Texts())
	}
	if !tt.HasText("Remote Alt") {
		t.Fatalf("http(s) image should stay alt text; texts=%v", tt.Texts())
	}
	if a.bannerErr.Peek() != "" {
		t.Fatalf("blocked images must not raise errors: %q", a.bannerErr.Peek())
	}

	// Side chat renders its local workspace image and blocks ../outside.png.
	a.inspectorOpen.Set(true)
	a.inspectorExpanded.Set(true)
	settlePanelAnim(tt)
	waitForUI(t, tt, 2*time.Second, "side chat entry visible", func() bool {
		return tt.HasText("Side Chat")
	})
	if err := tt.Click("Side Chat"); err != nil {
		t.Fatalf("open side chat: %v\ntexts=%v", err, tt.Texts())
	}
	settlePanelAnim(tt)
	waitForUI(t, tt, 3*time.Second, "side chat PNG rendered", func() bool {
		info, ok := tt.AccessByRole(myui.RoleButton, "Side Inside")
		if !ok || info.Bounds.W <= 0 {
			return false
		}
		return sampleImageCenter(tt, winW, info) == blue
	})
	if info, ok := tt.AccessByRole(myui.RoleImage, "Side Escaped"); !ok || sampleImageCenter(tt, winW, info) == red {
		t.Fatalf("side chat outside image should stay alt text (ok=%v)", ok)
	}

	// Switching to a second local workspace with a different a.png loads the new workspace's image (no cache leak).
	a.inspectorOpen.Set(false)
	a.inspectorExpanded.Set(false)
	a.selectSession(localKey2, false)
	settleFrames(tt)
	waitForUI(t, tt, 3*time.Second, "second workspace a.png rendered", func() bool {
		info, ok := tt.AccessByRole(myui.RoleButton, "Second Workspace Image")
		if !ok || info.Bounds.W <= 0 {
			return false
		}
		return sampleImageCenter(tt, winW, info) == green
	})

	// Switching to a remote host session with the same RootPath must NOT read local disk or reuse cached a.png.
	a.selectSession(remoteKey, false)
	settleFrames(tt)
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if info, ok := tt.AccessByRole(myui.RoleImage, "Remote Local Alt"); !ok || sampleImageCenter(tt, winW, info) == red || sampleImageCenter(tt, winW, info) == green {
		t.Fatalf("remote host session must not render local a.png (ok=%v)", ok)
	}
}
