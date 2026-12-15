package client_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XGrin/Shoal/internal/client"
)

func TestProjectFoldersAcrossPages(t *testing.T) {
	ctx := context.Background()
	_, _, url, token := startTestEngineServer(t)
	c := client.NewEngineClient(client.EngineClientOptions{})
	defer c.Close()
	c.AddHost(client.HostConfig{ID: "target", Kind: client.HostRemote, URL: url, Token: token})
	if err := c.ConnectHost(ctx, "target"); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	for i := range 515 {
		dir := filepath.Join(root, fmt.Sprintf("project-%03d", i))
		if i == 0 {
			dir = filepath.Join(dir, ".git")
		}
		if i == 514 {
			dir = filepath.Join(dir, ".jj")
		}
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	result, err := c.ProjectFolders(ctx, "target", root)
	if err != nil {
		t.Fatal(err)
	}
	if result.Path != root || result.Parent != filepath.Dir(root) || len(result.Folders) != 515 {
		t.Fatalf("unexpected directory or count: %d", len(result.Folders))
	}
	for i, f := range result.Folders {
		name := fmt.Sprintf("project-%03d", i)
		if f.Name != name || f.Path != filepath.Join(root, name) || f.Repository != (i == 0 || i == 514) {
			t.Fatalf("bad folder at %d: %+v", i, f)
		}
	}
	for _, dir := range []string{"relative", filepath.Join(root, "missing")} {
		if _, err := c.ProjectFolders(ctx, "target", dir); err == nil || strings.Contains(err.Error(), dir) {
			t.Fatalf("invalid path not rejected cleanly: %v", err)
		}
	}
	if _, err := c.ProjectFolders(ctx, "other", root); err == nil {
		t.Fatal("unknown host accepted")
	}
}
