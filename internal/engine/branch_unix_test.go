//go:build unix

package engine

import (
	"bytes"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

// What a checkout holds is not the Engine's to trust: a HEAD file, or a .git file
// naming one, that is a pipe, a device or too long reads as no branch, and never holds
// the listing.
func TestBranchOfUnreadableHeads(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	gitAt(t, repo, "init", "-b", "main")
	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{&captureAdapter{provider: protocol.ProviderPi}}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	head := filepath.Join(repo, ".git", "HEAD")

	// A checkout outside the tree, as a linked worktree's Git directory is.
	elsewhere := filepath.Join(t.TempDir(), "gitdir")
	outside := filepath.Join(t.TempDir(), "outside")
	gitFile := filepath.Join(outside, ".git")
	for _, dir := range []string{elsewhere, outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(gitFile, []byte("gitdir: "+elsewhere+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		dir  string
		make func()
	}{
		{"HEAD is a pipe", repo, func() {
			clear(head)
			must(syscall.Mkfifo(head, 0o644))
		}},
		{"HEAD is a device", repo, func() {
			clear(head)
			must(os.Symlink("/dev/zero", head))
		}},
		{"HEAD is too long", repo, func() {
			clear(head)
			must(os.WriteFile(head, bytes.Repeat([]byte("x"), smallFileLimit+1), 0o644))
		}},
		{"the .git file is a pipe", outside, func() {
			clear(gitFile)
			must(syscall.Mkfifo(gitFile, 0o644))
		}},
		{"HEAD is a pipe behind a .git file", outside, func() {
			must(syscall.Mkfifo(filepath.Join(elsewhere, "HEAD"), 0o644))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.make()
			// Back to what Git would know, whatever the case left.
			defer func() {
				clear(gitFile)
				clear(filepath.Join(elsewhere, "HEAD"))
				must(os.WriteFile(gitFile, []byte("gitdir: "+elsewhere+"\n"), 0o644))
			}()
			done := make(chan protocol.Session, 1)
			go func() { done <- eng.withBranch(protocol.Session{CWD: tc.dir}) }()
			select {
			case sess := <-done:
				if sess.Branch != "" {
					t.Fatalf("branch %q", sess.Branch)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("reading the branch did not return")
			}
		})
	}
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}

// clear removes path, there or not.
func clear(path string) {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		panic(err)
	}
}
